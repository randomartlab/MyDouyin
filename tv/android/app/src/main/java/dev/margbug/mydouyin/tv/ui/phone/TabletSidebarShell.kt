package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.remote.UiIntent
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.ModeGroup
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.Page
import dev.margbug.mydouyin.tv.ui.designsystem.MediaArtworkView
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.modeAccentFor
import dev.margbug.mydouyin.tv.ui.designsystem.rememberPhoneHaptics
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent

internal val TabletSidebarWidth = 240.dp

/**
 * Tablet shell matching iOS `MainShellController.setupRegularChrome`: a 240dp frosted sidebar
 * (brand and active-mode pill, the four destinations, the built-in platform groups and the
 * 「展开平台面板」 deck row) beside the content, with a floating mini audio bar while
 * background audio plays. The sidebar folds away from its header; a handle on the left edge
 * brings it back (#894).
 */
@Composable
internal fun TabletSidebarShell(vm: AppViewModel, content: @Composable () -> Unit) {
    val tokens = MyDouyinColors.current
    var audioMenuOpen by remember { mutableStateOf(false) }
    val session = vm.backgroundAudio.session
    // Clean screen in the embedded swipe feed takes the whole screen: no sidebar, no gutters (#866).
    val fullScreen = vm.cleanScreenChromeHidden && vm.immersiveBrowseChrome && vm.page == Page.FEED
    Box(Modifier.fillMaxSize().background(if (fullScreen) Color.Black else tokens.canvas)) {
        Row(Modifier.fillMaxSize()) {
            AnimatedVisibility(visible = !fullScreen && !vm.tabletSidebarCollapsed) { TabletSidebar(vm) }
            Box(
                // The feed must not draw under the translucent sidebar (#898).
                Modifier
                    .weight(1f)
                    .fillMaxHeight()
                    .clipToBounds()
                    .then(
                        if (fullScreen) Modifier
                        else Modifier.statusBarsPadding().navigationBarsPadding().padding(start = 12.dp, end = 12.dp, top = 8.dp),
                    ),
            ) { content() }
        }
        if (vm.tabletSidebarCollapsed && !fullScreen) SidebarExpandHandle(vm::toggleTabletSidebar, Modifier.align(Alignment.CenterStart))
        AnimatedVisibility(
            visible = vm.hasMinimizedAudio && session != null,
            modifier = Modifier.align(Alignment.BottomEnd).navigationBarsPadding().padding(20.dp),
            enter = slideInVertically { it } + fadeIn(),
            exit = slideOutVertically { it } + fadeOut(),
        ) {
            if (session != null) MiniAudioBar(vm, session) { audioMenuOpen = true }
        }
        if (audioMenuOpen && session != null) AudioMenuSheet(vm) { audioMenuOpen = false }
    }
}

@Composable
private fun TabletSidebar(vm: AppViewModel) {
    val tokens = MyDouyinColors.current
    val haptics = rememberPhoneHaptics()
    val active = vm.activeShellTab()
    val info = vm.modeInfo()
    Box(
        Modifier
            .width(TabletSidebarWidth)
            .fillMaxHeight()
            .background(tokens.surface.copy(alpha = 0.84f)),
    ) {
        Column(
            Modifier
                .fillMaxSize()
                .statusBarsPadding()
                .navigationBarsPadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 12.dp, vertical = 16.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Row(Modifier.fillMaxWidth().padding(start = 10.dp, bottom = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                PhoneText("MyDouyin", style = PhoneTypography.sectionTitle, modifier = Modifier.weight(1f))
                PhoneIconButton(PhoneIcons.PanelLeft, "收起侧边栏", vm::toggleTabletSidebar, size = 32.dp, iconSize = 17.dp)
            }
            PhoneModePill(
                mode = vm.mode,
                label = info.label,
                apiBaseUrl = vm.client?.endpoint?.apiBaseUrl,
                info = info,
                accent = LocalAccent.current,
                onClick = { vm.intent(UiIntent.OpenModePicker) },
                modifier = Modifier.padding(bottom = 10.dp),
            )
            ShellTab.entries.forEach { tab ->
                SidebarRow(
                    label = tab.label,
                    icon = tab.icon,
                    selected = tab == active,
                    onClick = {
                        if (tab != active) haptics.tap()
                        vm.selectShellTab(tab)
                    },
                )
            }
            PhoneHairlineDivider(Modifier.padding(vertical = 8.dp))
            Row(Modifier.fillMaxWidth().padding(horizontal = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                PhoneText("内置平台", style = PhoneTypography.meta.copy(fontWeight = FontWeight.SemiBold), color = tokens.textTertiary)
            }
            ModeGroup.visibleGroups(vm.hiddenModes, vm.modes).forEach { group -> SidebarModeRow(vm, group) }
            Spacer(Modifier.height(8.dp))
            SidebarRow(
                label = "展开平台面板",
                icon = PhoneIcons.Grid,
                selected = false,
                onClick = { vm.intent(UiIntent.OpenModePicker) },
            )
        }
        Box(Modifier.align(Alignment.CenterEnd).width(1.dp).fillMaxHeight().background(tokens.hairline))
    }
}

/** The folded sidebar's way back: a slim tab on the left edge, clear of every page's header and the video. */
@Composable
private fun SidebarExpandHandle(onClick: () -> Unit, modifier: Modifier = Modifier) {
    val tokens = MyDouyinColors.current
    val shape = RoundedCornerShape(topEnd = 14.dp, bottomEnd = 14.dp)
    Box(
        modifier
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Start))
            .size(width = 32.dp, height = 64.dp)
            .clip(shape)
            .background(tokens.surface.copy(alpha = 0.9f))
            .border(1.dp, tokens.hairline, shape)
            .semantics { contentDescription = "展开侧边栏" }
            .clickable(role = Role.Button, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        PhoneIcon(PhoneIcons.PanelLeft, null, Modifier.size(16.dp), tint = tokens.textSecondary)
    }
}

@Composable
private fun SidebarRow(label: String, icon: ImageVector, selected: Boolean, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    Row(
        Modifier
            .fillMaxWidth()
            .height(42.dp)
            .clip(RoundedCornerShape(MyDouyinRadius.control))
            .background(if (selected) accent.copy(alpha = if (tokens.isDark) 0.18f else 0.12f) else Color.Transparent)
            .semantics { this.selected = selected }
            .clickable(role = Role.Tab, onClick = onClick)
            .padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        PhoneIcon(icon, null, Modifier.size(19.dp), tint = if (selected) accent else tokens.textSecondary)
        PhoneText(
            label,
            style = PhoneTypography.label.copy(fontSize = 15.sp, fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium),
            color = if (selected) accent else tokens.textPrimary,
            maxLines = 1,
        )
    }
}

@Composable
private fun SidebarModeRow(vm: AppViewModel, group: ModeGroup) {
    val tokens = MyDouyinColors.current
    val visible = group.visibleModes(vm.hiddenModes, vm.modes).ifEmpty { group.modes(vm.modes) }
    val primary = vm.primaryMode(group)
    val primaryInfo = vm.modeInfo(primary)
    val activeGroup = vm.mode in visible
    val accent = modeAccentFor(primary, primaryInfo, tokens.isDark)
    Row(
        Modifier
            .fillMaxWidth()
            .height(40.dp)
            .clip(RoundedCornerShape(MyDouyinRadius.control))
            .background(if (activeGroup) tokens.surfaceElevated else Color.Transparent)
            .semantics { selected = activeGroup }
            .clickable(role = Role.Button) {
                vm.chooseMode(primary)
                vm.intent(UiIntent.ModeChosen)
                vm.showPage(Page.FEED)
            }
            .padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        ModeIcon(primary, primaryInfo, vm.client?.endpoint?.apiBaseUrl, Modifier.size(24.dp).clip(RoundedCornerShape(6.dp)))
        PhoneText(
            if (visible.size > 1) group.title else primaryInfo.label,
            style = PhoneTypography.label,
            color = tokens.textPrimary,
            maxLines = 1,
            modifier = Modifier.weight(1f),
        )
        if (activeGroup) Box(Modifier.size(7.dp).background(accent, CircleShape))
    }
}

/** The tablet's floating background-audio bar (iOS `MiniAudioBarView`, 368×60). */
@Composable
private fun MiniAudioBar(vm: AppViewModel, session: PlaySession, onLongPress: () -> Unit) {
    val tokens = MyDouyinColors.current
    val haptics = rememberPhoneHaptics()
    val audioAccent = modeAccentFor(Mode.XIMALAYA, null, tokens.isDark)
    val playing = vm.backgroundAudio.isPlaying
    val progress = rememberAudioProgress(vm, session)
    val shape = RoundedCornerShape(MyDouyinRadius.group)
    Box(
        Modifier
            .size(width = 368.dp, height = 60.dp)
            .shadow(12.dp, shape, ambientColor = tokens.cardShadow, spotColor = tokens.cardShadow)
            .clip(shape)
            .background(tokens.dockSurface)
            .border(1.dp, tokens.dockBorder, shape)
            .semantics { contentDescription = "展开播放器：${session.title.ifBlank { "后台听书" }}，长按更多" }
            .combinedClickable(
                role = Role.Button,
                onClick = vm::reopenAudioPlayer,
                onLongClick = {
                    haptics.longPress()
                    onLongPress()
                },
            ),
    ) {
        Row(
            Modifier.fillMaxSize().padding(horizontal = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            MediaArtworkView(
                url = sessionCover(vm, session),
                seed = session.id,
                title = session.title,
                modifier = Modifier.size(42.dp),
            )
            Column(Modifier.weight(1f)) {
                PhoneText(session.title.ifBlank { "后台听书" }, style = PhoneTypography.cardTitleCompact, maxLines = 1)
                PhoneText("喜马拉雅 · 后台播放", style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1)
            }
            Box(
                Modifier
                    .size(36.dp)
                    .clip(CircleShape)
                    .background(audioAccent.copy(alpha = if (tokens.isDark) 0.22f else 0.14f))
                    .semantics { contentDescription = if (playing) "暂停播放" else "继续播放" }
                    .clickable(role = Role.Button) { vm.backgroundAudio.toggle() },
                contentAlignment = Alignment.Center,
            ) {
                PhoneIcon(if (playing) PhoneIcons.Pause else PhoneIcons.Play, null, Modifier.size(16.dp), tint = audioAccent)
            }
            Box(
                Modifier
                    .size(32.dp)
                    .clip(CircleShape)
                    .semantics { contentDescription = "关闭音频" }
                    .clickable(role = Role.Button, onClick = vm::stopBackgroundAudio),
                contentAlignment = Alignment.Center,
            ) {
                PhoneIcon(PhoneIcons.Close, null, Modifier.size(15.dp), tint = tokens.textSecondary)
            }
        }
        Box(Modifier.align(Alignment.BottomStart).fillMaxWidth(progress).height(2.dp).background(audioAccent))
    }
}
