package dev.margbug.mydouyin.tv.ui.phone

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.GridItemSpan
import androidx.compose.foundation.lazy.grid.LazyGridScope
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.itemsIndexed
import androidx.compose.foundation.lazy.grid.rememberLazyGridState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.text
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.ErrorAction
import dev.margbug.mydouyin.tv.core.ErrorDetail
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.KeyPhase
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.CreatorUi
import dev.margbug.mydouyin.tv.ui.ErrorPane
import dev.margbug.mydouyin.tv.ui.FeedState
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.LocalCoverUrl
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.StatusMessage
import dev.margbug.mydouyin.tv.ui.formatTime
import dev.margbug.mydouyin.tv.ui.nearGridEnd
import dev.margbug.mydouyin.tv.ui.valueOrNull
import dev.margbug.mydouyin.tv.ui.designsystem.ArtworkBadge
import dev.margbug.mydouyin.tv.ui.designsystem.ArtworkMood
import dev.margbug.mydouyin.tv.ui.designsystem.AvatarBadgeView
import dev.margbug.mydouyin.tv.ui.designsystem.MediaArtworkView
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneCard
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.progressFillFor
import dev.margbug.mydouyin.tv.ui.theme.MyDouyinTvTheme
import dev.margbug.mydouyin.tv.ui.theme.accentOf
import dev.margbug.mydouyin.tv.ui.theme.onAccentInkOf
import java.util.Locale
import kotlin.coroutines.cancellation.CancellationException
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.longOrNull

/** Modes with an `author:<id>` creator feed and a follow (iOS `creatorFeedSources`); a creator elsewhere searches their name. */
internal val CreatorFeedModes: Set<Mode> = setOf(Mode.DOUYIN, Mode.BILI, Mode.YOUTUBE, Mode.TIKTOK)

/** A cast member tapped on a detail page, or any creator outside [CreatorFeedModes], lists works by a name search. */
internal fun creatorUsesNameSearch(ui: CreatorUi): Boolean =
    ui.source !in CreatorFeedModes || ui.authorId.startsWith(CAST_AUTHOR_PREFIX)

private val DouyinRed = Color(0xFFFE2C55)
private val Emerald = Color(0xFF10B981)

internal fun formatCreatorCount(n: Long): String = when {
    n >= 100_000_000L -> String.format(Locale.US, "%.1f亿", n / 100_000_000.0)
    n >= 10_000L -> String.format(Locale.US, "%.1f万", n / 10_000.0)
    else -> n.toString()
}

/**
 * A count the core sends under either name (Android's `liked`/`works`, iOS's `likes`/`worksCount`),
 * as an integer, a double or preformatted text ("1.2M subscribers"). Null when no key is present.
 */
internal fun creatorStatText(extra: JsonObject?, vararg keys: String): String? {
    if (extra == null) return null
    for (key in keys) {
        val p = extra[key] as? JsonPrimitive ?: continue
        if (p is JsonNull) continue
        if (p.isString) {
            p.content.trim().takeIf { it.isNotEmpty() }?.let { return it }
            continue
        }
        val n = p.longOrNull ?: p.doubleOrNull?.takeIf { it.isFinite() }?.toLong() ?: continue
        return formatCreatorCount(n)
    }
    return null
}

/** What the creator feed's `hero` card says about the creator. */
internal data class CreatorHeroInfo(
    val handle: String,
    val place: String,
    val signature: String,
    val followers: String?,
    val following: String?,
    val likes: String?,
    val works: String?,
    val canFollow: Boolean,
    val followed: Boolean?,
)

internal fun creatorHeroInfo(hero: MediaCard?): CreatorHeroInfo {
    val extra = hero?.extra
    fun text(key: String) = (extra?.get(key) as? JsonPrimitive)?.contentOrNull?.trim().orEmpty()
    return CreatorHeroInfo(
        handle = text("handle"),
        place = text("place").removePrefix("IP属地：").removePrefix("IP：").trim(),
        signature = text("signature"),
        followers = creatorStatText(extra, "followers"),
        following = creatorStatText(extra, "following"),
        likes = creatorStatText(extra, "likes", "liked"),
        works = creatorStatText(extra, "worksCount", "works"),
        canFollow = (extra?.get("canFollow") as? JsonPrimitive)?.booleanOrNull == true,
        followed = (extra?.get("followed") as? JsonPrimitive)?.booleanOrNull,
    )
}

/** Everything both profile layouts draw, resolved once from the feed (or the name search). */
private class CreatorPage(
    val ui: CreatorUi,
    val modeInfo: ModeInfo,
    val name: String,
    val avatarUrl: String,
    val info: CreatorHeroInfo,
    val followed: Boolean,
    val liveCard: MediaCard?,
    val works: List<MediaCard>,
    val load: Load<*>,
    val hasMore: Boolean,
    val loadingMore: Boolean,
    val nextCursor: String,
    val nameSearch: Boolean,
    val feedKey: String,
    val accent: Color,
    val onAccent: Color,
    val retry: () -> Unit,
) {
    val worksCountText: String
        get() = info.works ?: if (works.isEmpty()) "" else if (hasMore) "${works.size}+" else "${works.size}"
}

/**
 * Creator profile matching iOS `CreatorProfileViewController`: Douyin and TikTok get the official
 * layout (edge-to-edge banner, overlapping sheet, red follow, full-bleed 3:4 grid), other modes a
 * banner, stats card and rounded work cards. Both keep their nav bar above the scrolling grid.
 */
@Composable
internal fun PhoneCreatorScreen(
    vm: AppViewModel,
    ui: CreatorUi,
    blocked: Boolean,
) {
    val outerTokens = MyDouyinColors.current
    val modeInfo = vm.modeInfo(ui.source)
    val accent = accentOf(ui.source, modeInfo, darkTheme = outerTokens.isDark)
    val onAccent = onAccentInkOf(ui.source, darkTheme = outerTokens.isDark)
    val context = LocalContext.current

    MyDouyinTvTheme(accent = accent, darkTheme = outerTokens.isDark, onAccent = onAccent) {
        val key = vm.feedKey(ui.source, ui.channel)
        val nameSearch = creatorUsesNameSearch(ui)
        val feed = vm.feeds[key] ?: FeedState(Load.Loading)
        var searchAttempt by remember(key) { mutableIntStateOf(0) }
        val searchLoad by produceState<Load<List<MediaCard>>>(Load.Loading, nameSearch, ui.source, ui.initialName, searchAttempt) {
            if (!nameSearch) return@produceState
            value = Load.Loading
            val client = vm.client
            val query = ui.initialName.trim()
            value = when {
                query.isEmpty() -> Load.Ready(emptyList())
                client == null -> Load.Failed(ErrorDetail(code = "io", message = "核心尚未就绪", action = ErrorAction.RETRY))
                else -> runCatching { client.search(query, ui.source) }.fold(
                    { r -> Load.Ready((r.sections.firstOrNull { it.source == ui.source } ?: r.sections.firstOrNull())?.items.orEmpty()) },
                    { e ->
                        if (e is CancellationException) throw e
                        Load.Failed(ErrorDetail(code = "io", message = e.message ?: "搜索失败", action = ErrorAction.RETRY))
                    },
                )
            }
        }
        val page = if (nameSearch) null else feed.load.valueOrNull
        val hero = page?.hero
        val works = if (nameSearch) searchLoad.valueOrNull.orEmpty() else page?.items.orEmpty()
        val info = creatorHeroInfo(hero)
        val coverUrl = LocalCoverUrl.current
        val p = CreatorPage(
            ui = ui,
            modeInfo = modeInfo,
            name = hero?.title?.ifEmpty { null } ?: hero?.author?.ifEmpty { null } ?: ui.initialName.ifEmpty { "创作者" },
            avatarUrl = hero?.let(coverUrl)?.ifEmpty { null }
                ?: ui.initialAvatar.takeIf { it.isNotEmpty() }?.let { vm.imageUrl(it, ui.source) }.orEmpty(),
            info = info,
            followed = ui.followedOverride ?: info.followed ?: false,
            liveCard = page?.shelves?.firstOrNull { it.id == "live" }?.items?.firstOrNull() ?: works.firstOrNull { it.isLive },
            works = works,
            load = if (nameSearch) searchLoad else feed.load,
            hasMore = page?.hasMore == true,
            loadingMore = !nameSearch && feed.loadingMore,
            nextCursor = page?.nextCursor.orEmpty(),
            nameSearch = nameSearch,
            feedKey = key,
            accent = accent,
            onAccent = onAccent,
            retry = if (nameSearch) ({ searchAttempt += 1 }) else vm::reloadCreator,
        )
        val actions = CreatorActions(
            back = { vm.onKey(KeyInput(RemoteKey.BACK, KeyPhase.DOWN)) },
            share = {
                val handlePart = when {
                    p.info.handle.isEmpty() -> ""
                    ui.source == Mode.DOUYIN -> "（抖音号：${p.info.handle}）"
                    else -> "（@${p.info.handle}）"
                }
                sharePlainText(context, "${p.name}$handlePart · ${modeInfo.label}", "分享创作者")
            },
            copyHandle = {
                if (p.info.handle.isNotEmpty()) {
                    copyToClipboard(context, p.info.handle)
                    vm.showToast("已复制${if (ui.source == Mode.DOUYIN) "抖音号" else "账号"}：${p.info.handle}")
                }
            },
            toggleFollow = vm::toggleCreatorFollow,
            openLive = { p.liveCard?.let { vm.openCard(it, listOf(it)) } },
            openWork = { card -> vm.openCard(card, p.works, if (p.nameSearch) null else key) },
            workMenu = { card, i -> vm.openCardMenu(card, "$key/creator/${card.id}/$i", p.works, if (p.nameSearch) null else key) },
            loadMore = { vm.loadMore(ui.source, ui.channel) },
        )
        val rootModifier = Modifier
            .fillMaxSize()
            .background(MyDouyinColors.current.canvas)
            .focusProperties { onEnter = { if (blocked) cancelFocusChange() } }
        if (ui.source == Mode.DOUYIN || ui.source == Mode.TIKTOK) {
            DouyinCreatorProfile(vm, p, actions, rootModifier)
        } else {
            StandardCreatorProfile(vm, p, actions, rootModifier)
        }
    }
}

private class CreatorActions(
    val back: () -> Unit,
    val share: () -> Unit,
    val copyHandle: () -> Unit,
    val toggleFollow: () -> Unit,
    val openLive: () -> Unit,
    val openWork: (MediaCard) -> Unit,
    val workMenu: (MediaCard, Int) -> Unit,
    val loadMore: () -> Unit,
)

private fun copyToClipboard(context: Context, text: String) {
    val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
    clipboard.setPrimaryClip(ClipData.newPlainText("账号", text))
}

/** Pages the creator feed while the grid nears its end, and tops up a short first page. */
@Composable
private fun CreatorPagination(p: CreatorPage, grid: LazyGridState, columns: Int, headerItems: Int, loadMore: () -> Unit) {
    if (p.nameSearch || !p.hasMore) return
    val count = p.works.size
    if (count < 6) LaunchedEffect(p.feedKey, p.nextCursor) { loadMore() }
    LaunchedEffect(grid, p.feedKey, p.nextCursor, columns, count) {
        snapshotFlow {
            val last = grid.layoutInfo.visibleItemsInfo.lastOrNull()?.index
            nearGridEnd(last?.let { it - headerItems }, count, columns)
        }.collect { near -> if (near) loadMore() }
    }
}

/** Loading, error, empty and load-more rows shared by both grids. */
private fun LazyGridScope.creatorStatusItems(vm: AppViewModel, p: CreatorPage, loadMore: () -> Unit) {
    when (val load = p.load) {
        Load.Loading -> item(key = "creator_loading", span = { GridItemSpan(maxLineSpan) }) {
            StatusMessage(if (p.nameSearch) "正在搜索「${p.name}」的作品…" else "正在加载创作者作品…")
        }
        is Load.Failed -> item(key = "creator_error", span = { GridItemSpan(maxLineSpan) }) {
            ErrorPane(vm, load.error, autoFocus = false, retry = p.retry)
        }
        is Load.Ready<*> -> {
            if (p.works.isEmpty()) {
                item(key = "creator_empty", span = { GridItemSpan(maxLineSpan) }) {
                    StatusMessage(if (p.nameSearch) "没有找到「${p.name}」的作品" else "该用户暂无可播放的视频作品")
                }
            } else if (p.hasMore || p.loadingMore) {
                item(key = "creator_more", span = { GridItemSpan(maxLineSpan) }) {
                    Box(Modifier.fillMaxWidth().padding(vertical = 12.dp), contentAlignment = Alignment.Center) {
                        if (p.loadingMore) {
                            PhoneText("正在加载更多作品…", style = PhoneTypography.caption, color = MyDouyinColors.current.textSecondary)
                        } else {
                            PhoneSecondaryButton(label = "加载更多作品", onClick = loadMore)
                        }
                    }
                }
            }
        }
    }
    item(key = "creator_bottom", span = { GridItemSpan(maxLineSpan) }) {
        Spacer(Modifier.fillMaxWidth().navigationBarsPadding().height(24.dp))
    }
}

private fun navProgressOf(grid: LazyGridState, density: Float, start: Float, span: Float): Float =
    if (grid.firstVisibleItemIndex > 0) 1f
    else ((grid.firstVisibleItemScrollOffset / density - start) / span).coerceIn(0f, 1f)

/**
 * The nav bar above the grid: clear with circular Back and Share at rest, a solid canvas bar with a
 * hairline and the centred name once the banner has scrolled away. [overBanner] starts white on a
 * dark banner (Douyin) instead of in the theme's ink.
 */
@Composable
private fun CreatorNavBar(progress: Float, title: String, overBanner: Boolean, onBack: () -> Unit, onShare: () -> Unit) {
    val tokens = MyDouyinColors.current
    val tint = if (overBanner) lerp(Color.White, tokens.textPrimary, progress) else tokens.textPrimary
    val circle = if (overBanner) Color.Black.copy(alpha = 0.34f * (1f - progress)) else tokens.surface.copy(alpha = 0.78f * (1f - progress))
    Box(Modifier.fillMaxWidth()) {
        Box(Modifier.matchParentSize().graphicsLayer { alpha = progress }.background(tokens.canvas))
        Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(0.5.dp).graphicsLayer { alpha = progress }.background(tokens.hairline))
        Box(Modifier.fillMaxWidth().statusBarsPadding().height(48.dp).padding(horizontal = 14.dp)) {
            PhoneIconButton(
                icon = PhoneIcons.ArrowLeft,
                contentDescription = "返回",
                onClick = onBack,
                modifier = Modifier.align(Alignment.CenterStart),
                size = 34.dp,
                iconSize = 17.dp,
                containerColor = circle,
                borderColor = Color.Transparent,
                tint = tint,
            )
            if (progress > 0.01f) {
                PhoneText(
                    text = title,
                    modifier = Modifier.align(Alignment.Center).padding(horizontal = 52.dp).graphicsLayer { alpha = progress },
                    style = PhoneTypography.label.copy(fontSize = 16.5.sp, fontWeight = FontWeight.SemiBold),
                    color = tokens.textPrimary,
                    maxLines = 1,
                    textAlign = TextAlign.Center,
                )
            }
            PhoneIconButton(
                icon = PhoneIcons.Share,
                contentDescription = "分享创作者",
                onClick = onShare,
                modifier = Modifier.align(Alignment.CenterEnd),
                size = 34.dp,
                iconSize = 16.dp,
                containerColor = circle,
                borderColor = Color.Transparent,
                tint = tint,
            )
        }
    }
}

// ------------------------------------------------------------------ Douyin / TikTok official layout

@Composable
private fun DouyinCreatorProfile(vm: AppViewModel, p: CreatorPage, actions: CreatorActions, modifier: Modifier) {
    val grid = rememberLazyGridState()
    val density = LocalDensity.current.density
    val progress by remember(grid) { derivedStateOf { navProgressOf(grid, density, 96f, 68f) } }
    BoxWithConstraints(modifier) {
        val columns = if (maxWidth >= 680.dp) 4 else 3
        CreatorPagination(p, grid, columns, headerItems = 2, loadMore = actions.loadMore)
        LazyVerticalGrid(
            columns = GridCells.Fixed(columns),
            state = grid,
            modifier = Modifier.fillMaxSize(),
            horizontalArrangement = Arrangement.spacedBy(1.5.dp),
            verticalArrangement = Arrangement.spacedBy(1.5.dp),
        ) {
            item(key = "dy_header", span = { GridItemSpan(maxLineSpan) }) { DouyinCreatorHeader(p, actions) }
            item(key = "dy_tab", span = { GridItemSpan(maxLineSpan) }) {
                val status = when {
                    p.load is Load.Loading && p.works.isEmpty() -> "加载中…"
                    p.load is Load.Failed -> "加载失败"
                    p.load is Load.Ready<*> && p.works.isEmpty() -> "暂无公开作品"
                    else -> null
                }
                DouyinWorksTab(p.worksCountText, status)
            }
            itemsIndexed(p.works, key = { i, c -> "${c.source.id}:${c.id}:$i" }) { i, card ->
                DouyinWorkTile(card, onClick = { actions.openWork(card) }, onLongClick = { actions.workMenu(card, i) })
            }
            creatorStatusItems(vm, p, actions.loadMore)
        }
        CreatorNavBar(progress, p.name, overBanner = true, onBack = actions.back, onShare = actions.share)
    }
}

@Composable
private fun DouyinCreatorHeader(p: CreatorPage, actions: CreatorActions) {
    val tokens = MyDouyinColors.current
    val top = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
    val bannerHeight = top + 174.dp
    val mood = remember(p.ui.source, p.name) { ArtworkMood.of("${p.ui.source.id}/${p.name}") }
    val live = p.liveCard != null
    Box(Modifier.fillMaxWidth()) {
        DouyinBanner(mood, Modifier.fillMaxWidth().height(bannerHeight))
        Row(
            modifier = Modifier.padding(top = bannerHeight - 116.dp, start = 16.dp, end = 16.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            DouyinAvatar(p, live, actions.openLive)
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                PhoneText(p.name, style = PhoneTypography.pageTitle.copy(fontSize = 22.sp, lineHeight = 27.sp, fontWeight = FontWeight.Bold), color = Color.White, maxLines = 2)
                if (p.info.handle.isNotEmpty()) {
                    Row(
                        modifier = Modifier
                            .semantics(mergeDescendants = true) { contentDescription = "复制账号 ${p.info.handle}" }
                            .clickable(role = Role.Button, onClick = actions.copyHandle)
                            .padding(vertical = 2.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        val prefix = if (p.ui.source == Mode.DOUYIN) "抖音号：" else "@"
                        PhoneText("$prefix${p.info.handle}", style = PhoneTypography.tabularMeta(12.5.sp, FontWeight.Normal), color = Color(0xDBFFFFFF), maxLines = 1)
                        PhoneIcon(CopyGlyph, null, Modifier.size(12.dp), tint = Color(0xC7FFFFFF))
                    }
                }
            }
        }
        Column(
            modifier = Modifier
                .padding(top = bannerHeight - 14.dp)
                .fillMaxWidth()
                .clip(RoundedCornerShape(topStart = 16.dp, topEnd = 16.dp))
                .background(tokens.canvas)
                .padding(start = 16.dp, end = 16.dp, top = 16.dp, bottom = 12.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(20.dp)) {
                InlineStat(p.info.likes ?: "—", "获赞")
                p.info.following?.let { InlineStat(it, "关注") }
                InlineStat(p.info.followers ?: "—", "粉丝")
            }
            if (p.info.signature.isNotBlank()) {
                ExpandableBio(p.info.signature, PhoneTypography.body.copy(fontSize = 14.sp, lineHeight = 21.sp), tokens.textPrimary, "展开更多")
            }
            if (p.info.place.isNotEmpty()) {
                PhoneText(
                    text = "IP：${p.info.place}",
                    modifier = Modifier.background(tokens.surfaceElevated, RoundedCornerShape(4.dp)).padding(horizontal = 7.dp, vertical = 3.5.dp),
                    style = PhoneTypography.meta.copy(fontSize = 11.5.sp),
                    color = tokens.textSecondary,
                    maxLines = 1,
                )
            }
            Row(Modifier.fillMaxWidth().padding(top = 4.dp).height(40.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (p.info.canFollow) {
                    val busy = p.ui.followBusy
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .fillMaxHeight()
                            .clip(RoundedCornerShape(8.dp))
                            .background(if (p.followed) tokens.surfaceElevated else DouyinRed)
                            .clickable(role = Role.Button, onClick = actions.toggleFollow),
                        contentAlignment = Alignment.Center,
                    ) {
                        PhoneText(
                            text = when {
                                busy -> "处理中…"
                                p.followed -> "已关注"
                                else -> "+ 关注"
                            },
                            style = PhoneTypography.label.copy(fontSize = 15.sp, fontWeight = FontWeight.SemiBold),
                            color = if (p.followed) tokens.textPrimary else Color.White,
                            maxLines = 1,
                        )
                    }
                }
                PhoneIconButton(
                    icon = PhoneIcons.Share,
                    contentDescription = "分享",
                    onClick = actions.share,
                    modifier = Modifier.clip(RoundedCornerShape(8.dp)),
                    size = 40.dp,
                    iconSize = 16.dp,
                    containerColor = tokens.surfaceElevated,
                    borderColor = Color.Transparent,
                    tint = tokens.textPrimary,
                )
            }
        }
    }
}

@Composable
private fun DouyinBanner(mood: ArtworkMood, modifier: Modifier) {
    val top = lerp(Color(0xFF6AA3DE), mood.start, 0.30f)
    val bottom = lerp(Color(0xFF2A60B0), mood.middle, 0.35f)
    Box(
        modifier
            .background(Brush.linearGradient(listOf(top, bottom)))
            .drawBehind {
                drawRect(
                    Brush.radialGradient(
                        colors = listOf(Color(0xFFA8D5FA).copy(alpha = 0.46f), Color.Transparent),
                        center = Offset(size.width * 0.78f, size.height * 0.18f),
                        radius = size.maxDimension * 0.8f,
                    ),
                )
                drawRect(Brush.verticalGradient(0f to Color(0x2E000000), 0.45f to Color.Transparent, 1f to Color(0x52000000)))
            },
    )
}

@Composable
private fun DouyinAvatar(p: CreatorPage, live: Boolean, onOpenLive: () -> Unit) {
    val ring = if (live) {
        val pulse = rememberInfiniteTransition(label = "liveAvatar")
        val alpha by pulse.animateFloat(0.45f, 1f, infiniteRepeatable(tween(900), RepeatMode.Reverse), label = "liveAvatarAlpha")
        DouyinRed.copy(alpha = alpha)
    } else Color.White
    Box(contentAlignment = Alignment.BottomCenter) {
        Box(
            Modifier
                .size(88.dp)
                .border(2.5.dp, ring, CircleShape)
                .padding(2.5.dp)
                .then(
                    if (live) Modifier.semantics { contentDescription = "进入直播间" }.clickable(role = Role.Button, onClick = onOpenLive)
                    else Modifier,
                ),
        ) {
            AvatarBadgeView(name = p.name, url = p.avatarUrl, size = 83.dp)
        }
        if (live) {
            PhoneText(
                text = "直播中",
                modifier = Modifier
                    .offset(y = 6.dp)
                    .border(1.5.dp, Color.White, RoundedCornerShape(8.dp))
                    .background(DouyinRed, RoundedCornerShape(8.dp))
                    .clickable(role = Role.Button, onClick = onOpenLive)
                    .padding(horizontal = 7.dp, vertical = 1.dp),
                style = PhoneTypography.badge.copy(fontSize = 10.sp, fontWeight = FontWeight.Bold),
                color = Color.White,
                maxLines = 1,
            )
        }
    }
}

@Composable
private fun InlineStat(value: String, caption: String) {
    val tokens = MyDouyinColors.current
    Row {
        PhoneText(value, Modifier.alignByBaseline(), style = PhoneTypography.tabularMeta(17.5.sp, FontWeight.Bold), color = tokens.textPrimary, maxLines = 1)
        PhoneText(" $caption", Modifier.alignByBaseline(), style = PhoneTypography.meta.copy(fontSize = 12.5.sp), color = tokens.textSecondary, maxLines = 1)
    }
}

@Composable
private fun ExpandableBio(text: String, style: androidx.compose.ui.text.TextStyle, color: Color, expandLabel: String) {
    var expanded by remember(text) { mutableStateOf(false) }
    var overflow by remember(text) { mutableStateOf(false) }
    val tokens = MyDouyinColors.current
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        BasicText(
            text = text.trim(),
            modifier = Modifier.clickable(role = Role.Button) { expanded = !expanded },
            style = style.copy(color = color),
            maxLines = if (expanded) Int.MAX_VALUE else 3,
            overflow = TextOverflow.Ellipsis,
            onTextLayout = { if (!expanded) overflow = it.hasVisualOverflow },
        )
        if (overflow || expanded) {
            PhoneText(
                text = if (expanded) "收起" else expandLabel,
                modifier = Modifier.clickable(role = Role.Button) { expanded = !expanded },
                style = PhoneTypography.meta.copy(fontSize = 12.5.sp, fontWeight = FontWeight.Medium),
                color = tokens.textTertiary,
            )
        }
    }
}

@Composable
private fun DouyinWorksTab(count: String, status: String?) {
    val tokens = MyDouyinColors.current
    Box(Modifier.fillMaxWidth().height(44.dp).background(tokens.canvas)) {
        Column(Modifier.align(Alignment.BottomStart).padding(start = 16.dp)) {
            Row {
                PhoneText("作品", Modifier.alignByBaseline(), style = PhoneTypography.label.copy(fontSize = 16.sp, fontWeight = FontWeight.SemiBold), color = tokens.textPrimary)
                if (count.isNotEmpty()) {
                    PhoneText(" $count", Modifier.alignByBaseline(), style = PhoneTypography.tabularMeta(14.5.sp), color = tokens.textSecondary, maxLines = 1)
                }
            }
            Spacer(Modifier.height(8.dp))
            Box(Modifier.width(32.dp).height(2.5.dp).background(tokens.textPrimary, RoundedCornerShape(1.25.dp)))
        }
        if (status != null) {
            PhoneText(status, Modifier.align(Alignment.CenterEnd).padding(end = 16.dp), style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
        }
        Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(0.5.dp).background(tokens.hairline))
    }
}

@Composable
private fun DouyinWorkTile(card: MediaCard, onClick: () -> Unit, onLongClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    val pinned = (card.extra["pinned"] as? JsonPrimitive)?.booleanOrNull == true
    val stat = creatorStatText(card.extra, "likes", "viewers")?.takeIf { it != "0" }
    Box(
        Modifier
            .fillMaxWidth()
            .aspectRatio(3f / 4f)
            .background(tokens.surfaceElevated)
            // The tile shows only artwork; its title is what TalkBack reads and what finds it.
            .semantics(mergeDescendants = true) { text = AnnotatedString(card.title) }
            .combinedClickable(role = Role.Button, onClick = onClick, onLongClick = onLongClick),
    ) {
        MediaArtworkView(url = LocalCoverUrl.current(card), seed = "${card.source.id}/${card.id}", title = card.title, modifier = Modifier.fillMaxSize(), shape = RectangleShape)
        Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth().fillMaxHeight(0.38f).background(Brush.verticalGradient(listOf(Color.Transparent, Color(0x85000000)))))
        val badge = when {
            card.isLive -> "直播" to DouyinRed
            pinned -> "置顶" to Color(0xFFFACC15)
            else -> null
        }
        if (badge != null) {
            PhoneText(
                text = badge.first,
                modifier = Modifier.align(Alignment.TopStart).padding(6.dp).background(badge.second, RoundedCornerShape(3.dp)).padding(horizontal = 5.dp, vertical = 1.5.dp),
                style = PhoneTypography.badge.copy(fontSize = 10.5.sp, fontWeight = FontWeight.Bold),
                color = if (card.isLive) Color.White else Color(0xFF1C1917),
                maxLines = 1,
            )
        }
        if (stat != null) {
            Row(Modifier.align(Alignment.BottomStart).padding(6.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(3.5.dp)) {
                PhoneIcon(PhoneIcons.Heart, null, Modifier.size(12.dp), tint = Color.White)
                PhoneText(stat, style = PhoneTypography.tabularMeta(12.sp, FontWeight.SemiBold), color = Color.White, maxLines = 1)
            }
        }
    }
}

// ------------------------------------------------------------------ Bilibili / YouTube / other modes

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun StandardCreatorProfile(vm: AppViewModel, p: CreatorPage, actions: CreatorActions, modifier: Modifier) {
    val grid = rememberLazyGridState()
    val density = LocalDensity.current.density
    val progress by remember(grid) { derivedStateOf { navProgressOf(grid, density, 40f, 60f) } }
    val landscape = if (!p.nameSearch && (p.ui.source == Mode.BILI || p.ui.source == Mode.YOUTUBE)) true
    else p.works.firstOrNull()?.aspect == Aspect.LANDSCAPE
    BoxWithConstraints(modifier) {
        val wide = maxWidth >= 680.dp
        val columns = if (landscape) (if (wide) 3 else 2) else (if (wide) 4 else 3)
        CreatorPagination(p, grid, columns, headerItems = 1, loadMore = actions.loadMore)
        LazyVerticalGrid(
            columns = GridCells.Fixed(columns),
            state = grid,
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, bottom = 12.dp),
            horizontalArrangement = Arrangement.spacedBy(if (landscape) 12.dp else 10.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            item(key = "creator_header", span = { GridItemSpan(maxLineSpan) }) { StandardCreatorHeader(vm, p, actions) }
            itemsIndexed(p.works, key = { i, c -> "${c.source.id}:${c.id}:$i" }) { i, card ->
                StandardWorkTile(card, landscape, onClick = { actions.openWork(card) }, onLongClick = { actions.workMenu(card, i) })
            }
            creatorStatusItems(vm, p, actions.loadMore)
        }
        CreatorNavBar(progress, p.name, overBanner = false, onBack = actions.back, onShare = actions.share)
    }
}

/** Widens a grid header past the grid's horizontal content padding, so a banner runs edge to edge. */
private fun Modifier.bleedHorizontal(bleed: Dp): Modifier = layout { measurable, constraints ->
    val px = bleed.roundToPx()
    val placeable = measurable.measure(
        constraints.copy(
            minWidth = constraints.minWidth + 2 * px,
            maxWidth = if (constraints.hasBoundedWidth) constraints.maxWidth + 2 * px else constraints.maxWidth,
        ),
    )
    layout((placeable.width - 2 * px).coerceAtLeast(0), placeable.height) { placeable.place(-px, 0) }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun StandardCreatorHeader(vm: AppViewModel, p: CreatorPage, actions: CreatorActions) {
    val tokens = MyDouyinColors.current
    val top = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
    val mood = remember(p.ui.source, p.name) { ArtworkMood.of("${p.ui.source.id}/${p.name}") }
    Box(Modifier.fillMaxWidth()) {
        Box(
            Modifier
                .bleedHorizontal(16.dp)
                .fillMaxWidth()
                .height(top + 156.dp)
                .background(Brush.linearGradient(listOf(mood.start, mood.middle)))
                .background(
                    Brush.verticalGradient(
                        0f to tokens.canvas.copy(alpha = if (tokens.isDark) 0.25f else 0.50f),
                        0.7f to tokens.canvas.copy(alpha = 0.88f),
                        1f to tokens.canvas,
                    ),
                ),
        )
        Column(Modifier.fillMaxWidth().padding(top = top + 60.dp, bottom = 4.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(16.dp)) {
                AvatarBadgeView(
                    name = p.name,
                    url = p.avatarUrl,
                    size = 72.dp,
                    modifier = Modifier.border(2.5.dp, Color.White.copy(alpha = 0.35f), CircleShape),
                )
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        PhoneText(
                            text = p.name,
                            modifier = Modifier.weight(1f, fill = false),
                            style = PhoneTypography.pageTitle.copy(fontSize = 22.sp, lineHeight = 27.sp, fontWeight = FontWeight.Bold),
                            color = tokens.textPrimary,
                            maxLines = 2,
                        )
                        Row(
                            modifier = Modifier
                                .height(22.dp)
                                .background(tokens.surface, RoundedCornerShape(11.dp))
                                .border(0.5.dp, tokens.hairline, RoundedCornerShape(11.dp))
                                .padding(start = 4.dp, end = 7.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            ModeIcon(mode = p.ui.source, info = p.modeInfo, apiBaseUrl = vm.client?.endpoint?.apiBaseUrl, modifier = Modifier.size(14.dp).clip(RoundedCornerShape(4.dp)))
                            PhoneText(p.modeInfo.label, style = PhoneTypography.badge, color = tokens.textSecondary, maxLines = 1)
                        }
                    }
                    val meta = listOfNotNull(p.info.handle.ifEmpty { null }?.let { "@$it" }, p.info.place.ifEmpty { null })
                        .joinToString(" · ")
                        .ifEmpty { p.ui.initialSubtitle.ifEmpty { p.modeInfo.label } }
                    PhoneText(meta, style = PhoneTypography.caption, color = tokens.textSecondary, maxLines = 1)
                }
            }

            if (!p.nameSearch) {
                PhoneCard(modifier = Modifier.fillMaxWidth(), shape = RoundedCornerShape(MyDouyinRadius.card)) {
                    Row(Modifier.fillMaxWidth().padding(vertical = 14.dp, horizontal = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                        CreatorStatColumn(p.info.followers ?: "—", if (p.ui.source == Mode.YOUTUBE) "订阅者" else "粉丝", Modifier.weight(1f))
                        Box(Modifier.width(1.dp).height(26.dp).background(tokens.hairline))
                        CreatorStatColumn(p.info.likes ?: "—", "获赞", Modifier.weight(1f))
                        Box(Modifier.width(1.dp).height(26.dp).background(tokens.hairline))
                        CreatorStatColumn(p.worksCountText.ifEmpty { "—" }, "作品", Modifier.weight(1f))
                    }
                }
            }

            if (p.info.signature.isNotBlank()) {
                ExpandableBio(p.info.signature, PhoneTypography.body.copy(fontSize = 14.sp, lineHeight = 20.sp), tokens.textSecondary, "展开")
            }

            if (p.info.canFollow || p.liveCard != null) {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (p.info.canFollow) {
                        val verb = if (p.ui.source == Mode.YOUTUBE) "订阅" else "关注"
                        Row(
                            modifier = Modifier
                                .height(40.dp)
                                .clip(CircleShape)
                                .background(if (p.followed) tokens.surfaceElevated else p.accent)
                                .clickable(role = Role.Button, onClick = actions.toggleFollow)
                                .padding(horizontal = 20.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            val ink = if (p.followed) tokens.textSecondary else p.onAccent
                            if (!p.ui.followBusy) PhoneIcon(if (p.followed) PhoneIcons.Check else PhoneIcons.Plus, null, Modifier.size(13.dp), tint = ink)
                            PhoneText(
                                text = when {
                                    p.ui.followBusy -> "处理中…"
                                    p.followed -> "已$verb"
                                    else -> verb
                                },
                                style = PhoneTypography.label.copy(fontWeight = FontWeight.SemiBold),
                                color = ink,
                                maxLines = 1,
                            )
                        }
                    }
                    if (p.liveCard != null) {
                        val pulse = rememberInfiniteTransition(label = "livePill")
                        val dot by pulse.animateFloat(1f, 0.25f, infiniteRepeatable(tween(900), RepeatMode.Reverse), label = "livePillDot")
                        Row(
                            modifier = Modifier
                                .height(40.dp)
                                .clip(CircleShape)
                                .background(Emerald)
                                .clickable(role = Role.Button, onClick = actions.openLive)
                                .padding(horizontal = 16.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(7.dp),
                        ) {
                            Box(Modifier.size(7.dp).graphicsLayer { alpha = dot }.background(Color.White, CircleShape))
                            PhoneText("LIVE 直播中 · 进入直播间", style = PhoneTypography.label.copy(fontSize = 13.5.sp, fontWeight = FontWeight.Bold), color = Color.White, maxLines = 1)
                        }
                    }
                }
            }

            Row(Modifier.padding(top = 4.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                PhoneText("全部作品", style = PhoneTypography.sectionTitle.copy(fontSize = 16.sp), color = tokens.textPrimary)
                val subtitle = when {
                    p.load is Load.Failed -> ""
                    p.works.isEmpty() -> ""
                    else -> "${p.worksCountText} 部 · ${p.modeInfo.label}${if (p.nameSearch) "搜索" else ""}"
                }
                if (subtitle.isNotEmpty()) PhoneText(subtitle, style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
            }
        }
    }
}

@Composable
private fun CreatorStatColumn(value: String, label: String, modifier: Modifier = Modifier) {
    val tokens = MyDouyinColors.current
    Column(modifier = modifier, horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(2.dp)) {
        PhoneText(value, style = PhoneTypography.tabularMeta(16.sp, FontWeight.Bold), color = tokens.textPrimary, maxLines = 1)
        PhoneText(label, style = PhoneTypography.meta.copy(fontSize = 11.5.sp), color = tokens.textTertiary, maxLines = 1)
    }
}

@Composable
private fun StandardWorkTile(card: MediaCard, landscape: Boolean, onClick: () -> Unit, onLongClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    val progress = if (card.progressSec > 0 && card.durationSec > 0) card.progressSec.toFloat() / card.durationSec else null
    val likes = creatorStatText(card.extra, "likes")?.takeIf { it != "0" }?.let { "♥ $it" }
    val published = (card.extra["pubTime"] as? JsonPrimitive)?.contentOrNull.orEmpty()
    val meta = listOfNotNull(likes, published.ifEmpty { null }).joinToString(" · ").ifEmpty { card.subtitle.ifEmpty { card.author } }
    val badge = when {
        card.isLive -> "LIVE"
        card.badge.isNotEmpty() -> card.badge
        else -> null
    }
    Column(Modifier.fillMaxWidth().combinedClickable(role = Role.Button, onClick = onClick, onLongClick = onLongClick)) {
        MediaArtworkView(
            url = LocalCoverUrl.current(card),
            seed = "${card.source.id}/${card.id}",
            title = card.title,
            modifier = Modifier.fillMaxWidth().aspectRatio(if (landscape) 16f / 9f else 3f / 4f),
            showBookSpine = card.source == Mode.FANQIE,
            progress = progress,
            progressColor = progressFillFor(card.source, Color.White.copy(alpha = 0.92f)),
            topStart = badge?.let { b -> { ArtworkBadge(b, fill = if (card.isLive) tokens.positive else Color(0xAD0F0F10)) } },
            bottomEnd = card.durationSec.takeIf { it > 0 && !card.isLive }?.let { d -> { ArtworkBadge(formatTime(d.toLong())) } },
        )
        Spacer(Modifier.height(7.dp))
        PhoneText(card.title, style = PhoneTypography.cardTitleCompact, color = tokens.textPrimary, maxLines = 2)
        if (meta.isNotEmpty()) {
            Spacer(Modifier.height(3.dp))
            PhoneText(meta, style = PhoneTypography.tabularMeta(11.sp, FontWeight.Normal), color = tokens.textTertiary, maxLines = 1)
        }
    }
}

/** iOS `doc.on.doc`: two offset rounded squares. */
private val CopyGlyph: ImageVector by lazy {
    ImageVector.Builder("Copy", 24.dp, 24.dp, 24f, 24f).path(
        stroke = SolidColor(Color.Black),
        strokeLineWidth = 2f,
        strokeLineCap = StrokeCap.Round,
        strokeLineJoin = StrokeJoin.Round,
    ) {
        moveTo(9f, 9f)
        lineTo(20f, 9f)
        lineTo(20f, 20f)
        lineTo(9f, 20f)
        close()
        moveTo(5f, 15f)
        lineTo(4f, 15f)
        lineTo(4f, 4f)
        lineTo(15f, 4f)
        lineTo(15f, 5f)
    }.build()
}
