package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.remote.UiIntent
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.LocalCoverUrl
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.Page
import dev.margbug.mydouyin.tv.ui.designsystem.BlackHoleDarkTokens
import dev.margbug.mydouyin.tv.ui.designsystem.LocalMyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MediaArtworkView
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePullToRefreshBox
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.modeAccentFor
import dev.margbug.mydouyin.tv.ui.designsystem.rememberPhoneHaptics
import dev.margbug.mydouyin.tv.ui.modeSupportsSearch
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import dev.margbug.mydouyin.tv.ui.valueOrNull
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive

internal val PhoneDockBottomClearance = 104.dp

/** The four touch destinations, shared by the phone dock and the tablet sidebar (iOS `AppTab`). */
internal enum class ShellTab(val label: String, val icon: ImageVector) {
    DISCOVER("发现", PhoneIcons.Discover),
    SEARCH("搜索", PhoneIcons.Search),
    LIBRARY("片库", PhoneIcons.Library),
    SETTINGS("设置", PhoneIcons.Settings),
}

internal fun AppViewModel.activeShellTab(): ShellTab = when (page) {
    Page.FEED -> ShellTab.DISCOVER
    Page.SEARCH -> ShellTab.SEARCH
    Page.HISTORY -> ShellTab.LIBRARY
    Page.SETTINGS, Page.COMPANION -> ShellTab.SETTINGS
}

/** Selecting a tab. The 搜索 tab keeps the query and results and never locks search to a mode. */
internal fun AppViewModel.selectShellTab(tab: ShellTab) = when (tab) {
    ShellTab.DISCOVER -> showPage(Page.FEED)
    ShellTab.SEARCH -> openSearchTab()
    ShellTab.LIBRARY -> showPage(Page.HISTORY)
    ShellTab.SETTINGS -> showPage(Page.SETTINGS)
}

/** True while the current channel's list is reloading, for the pull-to-refresh spinner. */
private fun AppViewModel.browseListRefreshing(): Boolean =
    page == Page.FEED && (browseRefreshing || channelId?.let { feeds[feedKey(mode, it)]?.load is Load.Loading } == true)

@Composable
internal fun PhoneShell(
    vm: AppViewModel,
    content: @Composable () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val immersive = vm.immersiveBrowseChrome && vm.page == Page.FEED
    var audioMenuOpen by remember { mutableStateOf(false) }
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(if (immersive) Color.Black else tokens.canvas),
    ) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .then(if (immersive) Modifier else Modifier.statusBarsPadding()),
        ) {
            if (vm.page == Page.FEED && !immersive) {
                PhoneBrowseHeader(vm)
            }
            PhonePullToRefreshBox(
                refreshing = vm.browseListRefreshing(),
                onRefresh = vm::refreshCurrentBrowseList,
                enabled = vm.page == Page.FEED && !immersive,
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth(),
            ) {
                content()
            }
        }

        if (immersive && !vm.cleanScreenChromeHidden) {
            // Floating dark header over the full-bleed swipe feed (iOS immersive 推荐 / For You / 刷剧).
            CompositionLocalProvider(LocalMyDouyinColors provides ImmersiveHeaderTokens) {
                PhoneBrowseHeader(
                    vm,
                    Modifier
                        .align(Alignment.TopCenter)
                        .background(Brush.verticalGradient(listOf(Color(0x99000000), Color.Transparent)))
                        .statusBarsPadding(),
                )
            }
        }

        AnimatedVisibility(
            visible = !immersive || (vm.mode == Mode.HONGGUO && !vm.cleanScreenChromeHidden),
            modifier = Modifier.align(Alignment.BottomCenter),
            enter = slideInVertically { it } + fadeIn(),
            exit = slideOutVertically { it } + fadeOut(),
        ) {
            Box(Modifier.fillMaxWidth()) {
                // Subtle bottom gradient veil extending through the navigation bar inset so scrolled feeds fade cleanly behind the dock.
                Box(
                    modifier = Modifier
                        .align(Alignment.BottomCenter)
                        .fillMaxWidth()
                        .background(
                            Brush.verticalGradient(
                                colors = listOf(
                                    Color.Transparent,
                                    tokens.canvas.copy(alpha = 0.72f),
                                    tokens.canvas.copy(alpha = 0.96f),
                                ),
                            ),
                        )
                        .navigationBarsPadding()
                        .height(84.dp),
                )
                PhoneFloatingDock(
                    vm = vm,
                    onAudioMenu = { audioMenuOpen = true },
                    modifier = Modifier
                        .align(Alignment.BottomCenter)
                        .navigationBarsPadding()
                        .padding(horizontal = 14.dp, vertical = 8.dp),
                )
            }
        }

        if (audioMenuOpen && vm.backgroundAudio.session != null) {
            AudioMenuSheet(vm) { audioMenuOpen = false }
        }

        vm.dm?.let { PhoneDmScreen(vm, it) }
    }
}

private val ImmersiveHeaderTokens = BlackHoleDarkTokens.copy(
    headerFrosted = Color.Transparent,
    surface = Color(0x29FFFFFF),
    hairline = Color(0x1FFFFFFF),
)

@Composable
private fun PhoneBrowseHeader(vm: AppViewModel, modifier: Modifier = Modifier) {
    val tokens = MyDouyinColors.current
    val info = vm.modeInfo()
    val accent = LocalAccent.current
    val channels = vm.channels.valueOrNull.orEmpty()
    val apiBaseUrl = vm.client?.endpoint?.apiBaseUrl

    Column(
        modifier = modifier
            .fillMaxWidth()
            .background(tokens.headerFrosted),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(52.dp)
                .padding(horizontal = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            PhoneModePill(
                mode = vm.mode,
                label = info.label,
                apiBaseUrl = apiBaseUrl,
                info = info,
                accent = accent,
                onClick = { vm.intent(UiIntent.OpenModePicker) },
            )

            Box(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxHeight(),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (channels.size > 1) {
                    val listState = rememberLazyListState()
                    LaunchedEffect(vm.mode, vm.channelId, channels) {
                        val index = channels.indexOfFirst { it.id == vm.channelId }
                        val layout = listState.layoutInfo
                        val item = layout.visibleItemsInfo.firstOrNull { it.index == index }
                        if (index >= 0 && (item == null || item.offset < 0 || item.offset + item.size > layout.viewportEndOffset)) {
                            listState.scrollToItem(index)
                        }
                    }
                    LazyRow(
                        state = listState,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        itemsIndexed(channels, key = { i, tab -> "${tab.id}:$i" }) { _, tab ->
                            val active = vm.channelId == tab.id
                            Column(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .semantics { selected = active }
                                    .clickable(role = Role.Tab) { vm.selectChannel(tab) }
                                    .padding(horizontal = 8.dp, vertical = 6.dp),
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.Center,
                            ) {
                                PhoneText(
                                    text = tab.title,
                                    style = PhoneTypography.label.copy(fontWeight = if (active) FontWeight.SemiBold else FontWeight.Medium),
                                    color = if (active) tokens.textPrimary else tokens.textSecondary,
                                    maxLines = 1,
                                )
                                Spacer(Modifier.height(3.dp))
                                Box(
                                    modifier = Modifier
                                        .size(width = 18.dp, height = 2.5.dp)
                                        .clip(CircleShape)
                                        .background(if (active) accent else Color.Transparent),
                                )
                            }
                        }
                    }
                }
            }

            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (vm.mode == Mode.HONGGUO) {
                    val target = if (vm.hongguoList) "网格" else "列表"
                    Box(
                        modifier = Modifier
                            .height(34.dp)
                            .clip(CircleShape)
                            .background(tokens.surface)
                            .border(1.dp, tokens.hairline, CircleShape)
                            .semantics { contentDescription = "切换到$target" }
                            .clickable(role = Role.Button, onClick = vm::toggleHongguoLayout)
                            .padding(horizontal = 10.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        PhoneText(
                            text = target,
                            style = PhoneTypography.meta.copy(fontWeight = FontWeight.SemiBold),
                            maxLines = 1,
                        )
                    }
                }
                DouyinRecommendViewToggle(vm)
                if (vm.mode == Mode.DOUYIN) {
                    PhoneIconButton(
                        icon = PhoneIcons.Message,
                        contentDescription = "私信",
                        onClick = vm::openDms,
                        size = 34.dp,
                        iconSize = 16.dp,
                    )
                }
                PhoneIconButton(
                    icon = PhoneIcons.Refresh,
                    contentDescription = "刷新",
                    onClick = vm::refreshCurrentBrowseList,
                    size = 34.dp,
                    iconSize = 16.dp,
                    containerColor = tokens.surface,
                    borderColor = tokens.hairline,
                    tint = tokens.textPrimary,
                )
                PhoneIconButton(
                    icon = PhoneIcons.Search,
                    contentDescription = "搜索",
                    onClick = {
                        if (modeSupportsSearch(vm.mode, info)) vm.openModeSearch() else vm.openGlobalSearch()
                    },
                    size = 34.dp,
                    iconSize = 16.dp,
                    containerColor = tokens.surface,
                    borderColor = tokens.hairline,
                    tint = tokens.textPrimary,
                )
            }
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(1.dp)
                .background(tokens.hairline),
        )
    }
}

/** The active-mode capsule (icon, label, accent dot, chevron) that opens the mode deck; the tablet sidebar reuses it. */
@Composable
internal fun PhoneModePill(
    mode: Mode,
    label: String,
    apiBaseUrl: String?,
    info: ModeInfo,
    accent: Color,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MyDouyinColors.current
    Row(
        modifier = modifier
            .height(36.dp)
            .clip(CircleShape)
            .background(tokens.surface)
            .border(1.dp, tokens.hairline, CircleShape)
            .semantics { contentDescription = "切换平台，当前$label" }
            .clickable(role = Role.Button, onClick = onClick)
            .padding(start = 7.dp, end = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        ModeIcon(
            mode = mode,
            info = info,
            apiBaseUrl = apiBaseUrl,
            modifier = Modifier
                .size(22.dp)
                .clip(RoundedCornerShape(6.dp)),
        )
        PhoneText(
            text = label,
            style = PhoneTypography.label.copy(fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold),
            maxLines = 1,
            modifier = Modifier.widthIn(max = 84.dp),
        )
        Box(
            modifier = Modifier
                .size(5.dp)
                .clip(CircleShape)
                .background(accent),
        )
        PhoneIcon(
            icon = PhoneIcons.ChevronDown,
            contentDescription = null,
            modifier = Modifier.size(14.dp),
            tint = tokens.textSecondary,
        )
    }
}

@Composable
private fun PhoneFloatingDock(
    vm: AppViewModel,
    onAudioMenu: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val haptics = rememberPhoneHaptics()
    val dockShape = RoundedCornerShape(MyDouyinRadius.dock)
    val shadowTint = if (tokens.isDark) Color(0xA6000000) else tokens.cardShadow
    val audioSession = vm.backgroundAudio.session
    val active = vm.activeShellTab()

    Box(
        modifier = modifier
            .fillMaxWidth()
            .height(62.dp)
            .shadow(
                elevation = 10.dp,
                shape = dockShape,
                ambientColor = shadowTint,
                spotColor = shadowTint,
            )
            .clip(dockShape)
            .background(tokens.dockSurface)
            .border(1.dp, tokens.dockBorder, dockShape)
            .pointerInput(Unit) { detectTapGestures {} },
    ) {
        // Subtle specular top edge sheen matching frosted iOS glass dock.
        Box(
            modifier = Modifier
                .align(Alignment.TopCenter)
                .fillMaxWidth()
                .height(1.dp)
                .background(tokens.dockTopSpecular.copy(alpha = if (tokens.isDark) 0.25f else 0.70f)),
        )

        Row(
            modifier = Modifier
                .fillMaxSize()
                .padding(horizontal = 6.dp, vertical = 5.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxHeight(),
                horizontalArrangement = Arrangement.spacedBy(2.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                ShellTab.entries.forEach { tab ->
                    DockTabItem(
                        tab = tab,
                        active = tab == active,
                        accent = accent,
                        modifier = Modifier
                            .weight(1f)
                            .fillMaxHeight(),
                        onClick = {
                            if (tab != active) haptics.tap()
                            // Tapping 发现 again at its root refreshes the list, like iOS scroll-to-top.
                            if (tab == ShellTab.DISCOVER && active == ShellTab.DISCOVER) vm.refreshCurrentBrowseList() else vm.selectShellTab(tab)
                        },
                        onLongClick = if (tab == ShellTab.DISCOVER) {
                            {
                                haptics.longPress()
                                vm.intent(UiIntent.OpenModePicker)
                            }
                        } else null,
                    )
                }
            }

            if (audioSession != null && vm.hasMinimizedAudio) {
                Spacer(Modifier.width(4.dp))
                Box(
                    modifier = Modifier
                        .width(1.dp)
                        .height(26.dp)
                        .background(tokens.hairlineStrong),
                )
                Spacer(Modifier.width(8.dp))
                DockAudioControls(
                    vm = vm,
                    session = audioSession,
                    onLongPress = {
                        haptics.longPress()
                        onAudioMenu()
                    },
                )
            }
        }
    }
}

@Composable
private fun DockTabItem(
    tab: ShellTab,
    active: Boolean,
    accent: Color,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
    onLongClick: (() -> Unit)? = null,
) {
    val tokens = MyDouyinColors.current
    val capsuleShape = RoundedCornerShape(26.dp)
    val bgColor by animateColorAsState(
        targetValue = if (active) tokens.dockHighlight else Color.Transparent,
        animationSpec = tween(160),
        label = "dockTabBg",
    )
    val contentColor by animateColorAsState(
        targetValue = if (active) accent else tokens.textSecondary,
        animationSpec = tween(160),
        label = "dockTabFg",
    )
    Column(
        modifier = modifier
            .clip(capsuleShape)
            .background(bgColor)
            .semantics {
                selected = active
            }
            .combinedClickable(role = Role.Tab, onClick = onClick, onLongClick = onLongClick),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        PhoneIcon(
            icon = tab.icon,
            contentDescription = null,
            modifier = Modifier.size(20.dp),
            tint = contentColor,
        )
        Spacer(Modifier.height(2.dp))
        PhoneText(
            text = tab.label,
            style = PhoneTypography.dockLabel.copy(fontWeight = if (active) FontWeight.SemiBold else FontWeight.Medium),
            color = contentColor,
            maxLines = 1,
        )
    }
}

/** Samples the background audio position once a second while it plays, as a 0–1 fraction. */
@Composable
internal fun rememberAudioProgress(vm: AppViewModel, session: PlaySession): Float {
    val audio = vm.backgroundAudio
    val playing = audio.isPlaying
    var progress by remember(session.sessionId) { mutableFloatStateOf(0.04f) }
    LaunchedEffect(session.sessionId, playing) {
        fun sample(): Float {
            val dur = audio.durationMs()
            val pos = audio.positionMs()
            return if (dur > 0L) (pos.toFloat() / dur.toFloat()).coerceIn(0.04f, 1f) else 0.04f
        }
        progress = sample()
        while (isActive && playing) {
            delay(1_000)
            progress = sample()
        }
    }
    return progress
}

@Composable
private fun DockAudioControls(
    vm: AppViewModel,
    session: PlaySession,
    onLongPress: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val audioAccent = modeAccentFor(Mode.XIMALAYA, null, tokens.isDark)
    val playing = vm.backgroundAudio.isPlaying
    val progress = rememberAudioProgress(vm, session)
    val trackColor = if (tokens.isDark) Color(0x29FFFFFF) else Color(0x1A000000)

    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        modifier = Modifier.padding(end = 2.dp),
    ) {
        Box(
            modifier = Modifier
                .size(40.dp)
                .clip(CircleShape)
                .semantics {
                    contentDescription = "展开播放器：${session.title.ifBlank { "后台听书" }}，长按更多"
                }
                .combinedClickable(
                    role = Role.Button,
                    onClick = vm::reopenAudioPlayer,
                    onLongClick = onLongPress,
                ),
            contentAlignment = Alignment.Center,
        ) {
            Canvas(modifier = Modifier.fillMaxSize()) {
                val strokePx = 2.2.dp.toPx()
                val inset = strokePx / 2f
                val arcSize = Size(size.width - strokePx, size.height - strokePx)
                val topLeft = Offset(inset, inset)
                val stroke = Stroke(width = strokePx, cap = StrokeCap.Round)
                drawArc(trackColor, -90f, 360f, false, topLeft, arcSize, style = stroke)
                drawArc(audioAccent, -90f, 360f * progress, false, topLeft, arcSize, style = stroke)
            }
            MediaArtworkView(
                url = sessionCover(vm, session),
                seed = session.id,
                title = session.title,
                shape = CircleShape,
                modifier = Modifier.size(32.dp),
            )
        }

        Box(
            modifier = Modifier
                .size(34.dp)
                .clip(CircleShape)
                .background(audioAccent.copy(alpha = if (tokens.isDark) 0.22f else 0.14f))
                .semantics { contentDescription = if (playing) "暂停播放" else "继续播放" }
                .clickable(role = Role.Button) { vm.backgroundAudio.toggle() },
            contentAlignment = Alignment.Center,
        ) {
            PhoneIcon(
                icon = if (playing) PhoneIcons.Pause else PhoneIcons.Play,
                contentDescription = null,
                modifier = Modifier.size(16.dp),
                tint = audioAccent,
            )
        }
    }
}

@Composable
internal fun sessionCover(vm: AppViewModel, session: PlaySession): String =
    LocalCoverUrl.current(MediaCard(source = session.source, id = session.id, title = session.title, cover = session.cover))
        .ifBlank { vm.sessionCoverUrl(session) }

/** Long-press menu of the background-audio orb or mini bar: open the player, play or pause, or stop. */
@Composable
internal fun AudioMenuSheet(vm: AppViewModel, onDismiss: () -> Unit) {
    val tokens = MyDouyinColors.current
    val audio = vm.backgroundAudio
    val session = audio.session
    PhoneBottomSheet(onDismiss = onDismiss) {
        PhoneText(
            text = session?.title?.ifBlank { null } ?: "后台听书",
            style = PhoneTypography.sectionTitle.copy(fontSize = 16.sp),
            maxLines = 1,
            modifier = Modifier.padding(horizontal = 18.dp, vertical = 8.dp),
        )
        listOf(
            Triple("打开播放器", PhoneIcons.Maximize) { vm.reopenAudioPlayer() },
            Triple(if (audio.isPlaying) "暂停" else "播放", if (audio.isPlaying) PhoneIcons.Pause else PhoneIcons.Play) { audio.toggle() },
            Triple("关闭音频", PhoneIcons.Close) { vm.stopBackgroundAudio() },
        ).forEach { (label, icon, action) ->
            Row(
                Modifier
                    .fillMaxWidth()
                    .height(52.dp)
                    .clickable(role = Role.Button) { dismiss(action) }
                    .padding(horizontal = 18.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(14.dp),
            ) {
                val tint = if (label == "关闭音频") tokens.danger else tokens.textPrimary
                PhoneIcon(icon, null, Modifier.size(20.dp), tint = tint)
                PhoneText(label, style = PhoneTypography.label.copy(fontSize = 15.sp), color = tint)
            }
        }
        Spacer(Modifier.height(10.dp))
    }
}
