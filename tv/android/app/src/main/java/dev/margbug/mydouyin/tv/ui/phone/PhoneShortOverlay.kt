package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.horizontalDrag
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shadow
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.setProgress
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayActions
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.QualityOption
import dev.margbug.mydouyin.tv.core.VideoScaleMode
import dev.margbug.mydouyin.tv.core.isDouyinShortVideo
import dev.margbug.mydouyin.tv.player.PlaybackController
import dev.margbug.mydouyin.tv.ui.designsystem.AvatarBadgeView
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.overVideoSheetColor
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.formatTime
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import kotlin.math.roundToInt
import kotlin.math.roundToLong

internal val ShortLikeRed = Color(0xFFFE2C55)
private val CollectAmber = Color(0xFFFBBF24)
private val FollowGreen = Color(0xFF22C55E)

private val VideoTextShadow = Shadow(color = Color(0xB3000000), offset = Offset(0f, 1f), blurRadius = 4f)

/** White text over video, with the shadow baked in so it reads on bright frames. */
internal fun onVideo(style: TextStyle): TextStyle = style.copy(color = Color.White, shadow = VideoTextShadow)

/** What a short-feed page shows around the video, as the iOS feed's four cell kinds. */
internal enum class ShortCellMode { SHORT_VIDEO, DRAMA_RECOMMEND, DRAMA_BINGE, LIVE }

/** Live rooms get the live cell; a Hongguo drama embedded in a channel recommends, opened alone it binges. */
internal fun shortCellMode(session: PlaySession?, card: MediaCard?, embedded: Boolean): ShortCellMode {
    val source = session?.source ?: card?.source
    return when {
        session?.isLive == true || (session == null && card?.isLive == true) -> ShortCellMode.LIVE
        source == Mode.HONGGUO -> if (embedded) ShortCellMode.DRAMA_RECOMMEND else ShortCellMode.DRAMA_BINGE
        else -> ShortCellMode.SHORT_VIDEO
    }
}

/** "01:00 / 03:00 +15s" while scrubbing. */
internal fun scrubClockText(targetMs: Long, durationMs: Long, startMs: Long): String {
    val delta = ((targetMs - startMs) / 1000.0).roundToLong()
    val sign = if (delta >= 0) "+" else "-"
    return "${formatTime(targetMs / 1000)} / ${formatTime(durationMs / 1000)} $sign${kotlin.math.abs(delta)}s"
}

/** The rail's icon with its count under it, a baked shadow keeping both crisp over video. */
@Composable
private fun RailButton(
    icon: ImageVector,
    label: String,
    description: String,
    metrics: ShortRailMetrics,
    tint: Color = Color.White,
    selected: Boolean = false,
    onClick: () -> Unit,
) {
    Column(
        // The whole item, icon and count, is one generous target (iOS ShortRailActionButton).
        Modifier.widthIn(min = 56.dp).clip(RoundedCornerShape(12.dp))
            .semantics {
                contentDescription = description
                if (selected) this.selected = true
            }
            .clickable(role = Role.Button, onClick = onClick)
            .padding(vertical = 4.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(1.dp),
    ) {
        Box(contentAlignment = Alignment.Center) {
            PhoneIcon(icon, null, Modifier.size(metrics.icon).offset(0.dp, 1.dp), tint = Color(0x59000000))
            PhoneIcon(icon, null, Modifier.size(metrics.icon), tint = tint)
        }
        PhoneText(label, style = onVideo(PhoneTypography.meta.copy(fontSize = 12.sp, fontWeight = FontWeight.SemiBold, fontFeatureSettings = "tnum")), maxLines = 1)
    }
}

/** Rail sizes: iOS's 32 dp glyphs beside a 48 dp avatar, tightened where the screen is short. */
internal data class ShortRailMetrics(val icon: Dp, val avatar: Dp, val spacing: Dp, val listen: Dp)

/**
 * The rail for a screen [heightDp] tall. Six items at full size need about 470 dp, so a landscape
 * phone (or a short split-screen window) gets the compact set instead of pushing the avatar off the top.
 */
internal fun shortRailMetrics(heightDp: Int): ShortRailMetrics = when {
    heightDp in 1 until 480 -> ShortRailMetrics(icon = 24.dp, avatar = 36.dp, spacing = 2.dp, listen = 32.dp)
    heightDp in 1 until 640 -> ShortRailMetrics(icon = 30.dp, avatar = 44.dp, spacing = 8.dp, listen = 40.dp)
    else -> ShortRailMetrics(icon = 32.dp, avatar = 48.dp, spacing = 14.dp, listen = 44.dp)
}

/**
 * The short feed's right rail: the creator's avatar with a follow dot, then like, comment,
 * collect (or 追剧, 选集 for dramas), share, and the listen badge.
 */
@Composable
internal fun PhoneShortRail(
    mode: ShortCellMode,
    session: PlaySession,
    authorName: String,
    avatarUrl: String,
    onAvatar: (() -> Unit)?,
    onFollow: () -> Unit,
    onLike: () -> Unit,
    onComments: () -> Unit,
    onCollect: () -> Unit,
    onEpisodes: () -> Unit,
    onShare: () -> Unit,
    onListen: (() -> Unit)?,
    modifier: Modifier = Modifier,
) {
    val a: PlayActions = session.actions
    val m = shortRailMetrics(LocalConfiguration.current.screenHeightDp)
    Column(modifier, horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(m.spacing)) {
        val drama = mode == ShortCellMode.DRAMA_BINGE || mode == ShortCellMode.DRAMA_RECOMMEND
        if (!drama) {
            Box(Modifier.padding(bottom = 6.dp), contentAlignment = Alignment.BottomCenter) {
                AvatarBadgeView(
                    authorName,
                    Modifier.border(1.5.dp, Color.White, CircleShape)
                        .semantics { contentDescription = "作者主页" }
                        .then(if (onAvatar != null) Modifier.clickable(role = Role.Button, onClick = onAvatar) else Modifier),
                    url = avatarUrl,
                    size = m.avatar,
                )
                if (a.canFollow) {
                    Box(
                        Modifier.offset(y = 10.dp).size(20.dp).clip(CircleShape)
                            .background(if (a.followed) FollowGreen else ShortLikeRed)
                            .semantics {
                                contentDescription = if (a.followed) "已关注" else "关注"
                                selected = a.followed
                            }
                            .clickable(role = Role.Button, onClick = onFollow),
                        contentAlignment = Alignment.Center,
                    ) {
                        PhoneIcon(if (a.followed) PhoneIcons.Check else PhoneIcons.Plus, null, Modifier.size(12.dp), tint = Color.White)
                    }
                }
            }
        }
        if (drama && a.canFollow) {
            RailButton(
                if (a.followed) PhoneIcons.HeartFilled else PhoneIcons.Heart,
                if (a.followed) "已追" else "追剧",
                if (a.followed) "取消追剧" else "追剧",
                m,
                tint = if (a.followed) ShortLikeRed else Color.White,
                selected = a.followed,
                onClick = onFollow,
            )
        }
        if (!drama && a.canLike) {
            RailButton(
                if (a.liked) PhoneIcons.HeartFilled else PhoneIcons.Heart,
                if (a.likeCount > 0) compactCount(a.likeCount) else "点赞",
                if (a.liked) "取消点赞" else "点赞",
                m,
                tint = if (a.liked) ShortLikeRed else Color.White,
                selected = a.liked,
                onClick = onLike,
            )
        }
        RailButton(PhoneIcons.Comment, if (a.commentCount > 0) compactCount(a.commentCount) else "评论", "评论", m, onClick = onComments)
        if (drama) {
            if (session.episodes.size > 1) RailButton(PhoneIcons.ListIcon, "选集", "选集", m, onClick = onEpisodes)
        } else if (a.canCollect) {
            RailButton(
                if (a.collected) PhoneIcons.StarFilled else PhoneIcons.Star,
                if (a.favoriteCount > 0) compactCount(a.favoriteCount) else if (a.collected) "已藏" else "收藏",
                if (a.collected) "取消收藏" else "收藏",
                m,
                tint = if (a.collected) CollectAmber else Color.White,
                selected = a.collected,
                onClick = onCollect,
            )
        }
        RailButton(PhoneIcons.Share, if (a.shareCount > 0) compactCount(a.shareCount) else "分享", "分享和更多", m, onClick = onShare)
        if (onListen != null && !drama) {
            val label = if (session.source == Mode.TIKTOK) "听音频" else "听抖音"
            Box(
                Modifier.size(m.listen).clip(CircleShape).background(Color(0x66000000)).border(1.dp, Color(0x47FFFFFF), CircleShape)
                    .semantics { contentDescription = label }
                    .clickable(role = Role.Button, onClick = onListen),
                contentAlignment = Alignment.Center,
            ) {
                PhoneIcon(PhoneIcons.Headphones, null, Modifier.size(22.dp), tint = Color.White)
            }
        }
    }
}

/** The caption under the author: two lines with 展开 ⌄, the whole text with 收起 ⌃. */
@Composable
internal fun ExpandableCaption(text: String, modifier: Modifier = Modifier) {
    if (text.isBlank()) return
    var expanded by remember(text) { mutableStateOf(false) }
    var overflows by remember(text) { mutableStateOf(false) }
    Column(modifier) {
        androidx.compose.foundation.text.BasicText(
            text,
            style = onVideo(PhoneTypography.body.copy(fontSize = 14.5.sp, lineHeight = 20.sp)),
            maxLines = if (expanded) 12 else 2,
            overflow = TextOverflow.Ellipsis,
            onTextLayout = { if (!expanded) overflows = it.hasVisualOverflow },
        )
        if (overflows || expanded) {
            PhoneText(
                if (expanded) "收起 ⌃" else "展开 ⌄",
                Modifier.padding(top = 2.dp).clickable(role = Role.Button) { expanded = !expanded },
                style = onVideo(PhoneTypography.meta.copy(fontWeight = FontWeight.SemiBold)),
            )
        }
    }
}

/**
 * The hairline progress at the bottom: 2dp, 4dp under a finger. A press jumps, a drag seeks as it
 * goes; [onScrub] gets the target while dragging (null on release) for the clock pill.
 */
@Composable
internal fun HairlineScrubber(
    positionMs: Long,
    durationMs: Long,
    scrubMs: Long?,
    onScrub: (Long?) -> Unit,
    onSeek: (Long) -> Unit,
    modifier: Modifier = Modifier,
) {
    val accent = LocalAccent.current
    val scrub by rememberUpdatedState(onScrub)
    val seek by rememberUpdatedState(onSeek)
    val shown = scrubMs ?: positionMs
    val fraction = (shown.toFloat() / durationMs.coerceAtLeast(1)).coerceIn(0f, 1f)
    val dragging = scrubMs != null
    Canvas(
        modifier.fillMaxWidth().height(22.dp)
            .semantics {
                contentDescription = "播放进度"
                progressBarRangeInfo = ProgressBarRangeInfo(fraction, 0f..1f)
                setProgress {
                    onSeek((it.coerceIn(0f, 1f) * durationMs).roundToLong())
                    true
                }
            }
            .pointerInput(durationMs) {
                awaitEachGesture {
                    val down = awaitFirstDown()
                    down.consume()
                    if (durationMs <= 0) return@awaitEachGesture
                    fun at(x: Float) = (x / size.width.coerceAtLeast(1)).coerceIn(0f, 1f).let { (it * durationMs).roundToLong() }
                    var target = at(down.position.x)
                    var lastSeekAt = 0L
                    scrub(target)
                    try {
                        val released = horizontalDrag(down.id) { change ->
                            target = at(change.position.x)
                            scrub(target)
                            if (change.uptimeMillis - lastSeekAt > 120) {
                                lastSeekAt = change.uptimeMillis
                                seek(target)
                            }
                            change.consume()
                        }
                        if (released) seek(target)
                    } finally {
                        scrub(null)
                    }
                }
            },
    ) {
        val h = (if (dragging) 4.dp else 2.dp).toPx()
        val y = size.height - h
        drawRect(Color(0x40FFFFFF), topLeft = Offset(0f, y), size = Size(size.width, h))
        drawRect(if (dragging) accent else Color(0xE6FFFFFF), topLeft = Offset(0f, y), size = Size(size.width * fraction, h))
        if (dragging) drawCircle(Color.White, 6.dp.toPx(), Offset(size.width * fraction, y + h / 2))
    }
}

@Composable
internal fun ScrubClockPill(text: String, modifier: Modifier = Modifier) {
    PhoneText(
        text,
        modifier.clip(RoundedCornerShape(16.dp)).background(Color(0xA8000000)).padding(horizontal = 14.dp, vertical = 7.dp),
        style = PhoneTypography.label.copy(fontSize = 16.sp, fontWeight = FontWeight.SemiBold, fontFeatureSettings = "tnum"),
        color = Color.White,
        maxLines = 1,
    )
}

/** Floating bottom-right pill so clean-screen mode can always be left. */
@Composable
internal fun ExitCleanPill(onClick: () -> Unit, modifier: Modifier = Modifier) {
    Row(
        modifier.clip(CircleShape).background(Color(0x8C000000)).border(1.dp, Color(0x33FFFFFF), CircleShape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        PhoneIcon(PhoneIcons.EyeOff, null, Modifier.size(14.dp), tint = Color.White)
        PhoneText("退出清屏", style = PhoneTypography.meta.copy(fontWeight = FontWeight.SemiBold), color = Color.White)
    }
}

@Composable
internal fun TopPill(text: String, modifier: Modifier = Modifier) {
    PhoneText(
        text,
        modifier.clip(CircleShape).background(Color(0x8C000000)).padding(horizontal = 14.dp, vertical = 6.dp),
        style = PhoneTypography.label.copy(fontWeight = FontWeight.SemiBold),
        color = Color.White,
        maxLines = 1,
    )
}

internal const val HEART_BURST_TAG = "short_heart_burst"

/** A heart popped at a tap, tilted, rising and fading out. */
internal data class HeartBurst(val id: Long, val at: Offset, val tilt: Float)

@Composable
internal fun HeartBurstView(burst: HeartBurst, onDone: () -> Unit) {
    val progress = remember(burst.id) { Animatable(0f) }
    val done by rememberUpdatedState(onDone)
    LaunchedEffect(burst.id) {
        progress.animateTo(1f, tween(720))
        done()
    }
    val density = LocalDensity.current
    val side = 96.dp
    val half = with(density) { side.toPx() / 2 }
    val p = progress.value
    val scale = if (p < 0.2f) 0.6f + p * 3f else 1.2f + (p - 0.2f) * 0.3f
    Box(
        Modifier.offset { IntOffset((burst.at.x - half).roundToInt(), (burst.at.y - half - p * half).roundToInt()) }
            .size(side)
            .testTag(HEART_BURST_TAG)
            .graphicsLayer {
                scaleX = scale
                scaleY = scale
                alpha = if (p < 0.6f) 1f else (1f - (p - 0.6f) / 0.4f).coerceIn(0f, 1f)
            }
            .rotate(burst.tilt),
    ) {
        PhoneIcon(PhoneIcons.HeartFilled, null, Modifier.size(side), tint = ShortLikeRed)
    }
}

/** The swipe feed opens the drama, the standalone player opens its episodes. */
@Composable
internal fun DramaBar(
    session: PlaySession,
    embedded: Boolean,
    onEpisodes: () -> Unit,
    onOptions: () -> Unit,
    onDetail: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val total = session.episodes.size
    Row(
        modifier.fillMaxWidth().height(36.dp).clip(RoundedCornerShape(10.dp)).background(Color(0x21FFFFFF))
            .border(0.5.dp, Color(0x1FFFFFFF), RoundedCornerShape(10.dp)),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        val style = PhoneTypography.label.copy(fontSize = 13.sp)
        if (embedded || total > 1) {
            val label = when {
                !embedded -> "第 ${session.currentEpisodeIndex + 1} / $total 集"
                total > 0 -> "选集 · 全${total}集"
                else -> "看剧"
            }
            PhoneText(
                label,
                Modifier.weight(1f).clickable(role = Role.Button, onClick = onEpisodes).padding(horizontal = 8.dp, vertical = 8.dp),
                style = style, color = Color.White, maxLines = 1,
            )
            Box(Modifier.width(0.5.dp).height(16.dp).background(Color(0x29FFFFFF)))
        }
        // It opens quality, speed, danmaku, sleep timer, share and download, so it is named for all of them (#1019).
        PhoneText(
            "播放设置",
            Modifier.clickable(role = Role.Button, onClick = onOptions).padding(8.dp),
            style = style, color = Color.White, maxLines = 1,
        )
        Box(Modifier.width(0.5.dp).height(16.dp).background(Color(0x29FFFFFF)))
        PhoneText(
            "详情 ›",
            Modifier.clickable(role = Role.Button, onClick = onDetail).padding(8.dp),
            style = style, color = Color.White, maxLines = 1,
        )
    }
}

/** The live room's streamer pill: avatar, name, likes and a follow button. */
@Composable
internal fun LiveStreamerPill(
    name: String,
    avatarUrl: String,
    likes: Long,
    canFollow: Boolean,
    followed: Boolean,
    onFollow: () -> Unit,
    onOpen: (() -> Unit)?,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier.clip(CircleShape).background(Color(0x59000000))
            .then(if (onOpen != null) Modifier.clickable(role = Role.Button, onClick = onOpen) else Modifier)
            .padding(start = 3.dp, end = 4.dp, top = 3.dp, bottom = 3.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        AvatarBadgeView(name, url = avatarUrl, size = 32.dp, live = true)
        Column(Modifier.widthIn(max = 120.dp)) {
            PhoneText(name, style = PhoneTypography.label.copy(fontSize = 13.sp), color = Color.White, maxLines = 1)
            if (likes > 0) PhoneText("${compactCount(likes)} 本场点赞", style = PhoneTypography.meta.copy(fontSize = 10.sp), color = Color(0xB3FFFFFF), maxLines = 1)
        }
        if (canFollow) {
            PhoneText(
                if (followed) "已关注" else "关注",
                Modifier.clip(CircleShape).background(if (followed) Color(0x33FFFFFF) else ShortLikeRed)
                    .clickable(role = Role.Button, onClick = onFollow)
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                style = PhoneTypography.meta.copy(fontWeight = FontWeight.SemiBold),
                color = Color.White,
            )
        }
    }
}

/** What the share/more sheet can do with the page on screen. */
internal class ShortMoreActions(
    val onQuality: (QualityOption) -> Unit,
    val onSpeed: (Float) -> Unit,
    val onScale: (VideoScaleMode) -> Unit,
    val onToggleClean: () -> Unit,
    val autoplayNext: Boolean?,
    val onAutoplayNext: (Boolean) -> Unit,
    val onDownload: (() -> Unit)?,
    val onDownloadCover: (() -> Unit)?,
    val onShare: () -> Unit,
    val onRefresh: (() -> Unit)?,
    val onDislike: (() -> Unit)?,
    val onSleepTimer: () -> Unit,
    /** 定时 when off, else the running timer (定时 · 播完本集 / 定时 · 12:00). */
    val sleepLabel: String = "定时",
    /** The 弹幕 switch and its settings, where the video has danmaku (#1019). */
    val danmaku: (@Composable () -> Unit)? = null,
)

private class SheetActionItem(val icon: ImageVector, val label: String, val onClick: () -> Unit)

/**
 * Share / more: quality, speed, danmaku, picture, clean screen, offline download, cover, system share, 不感兴趣.
 * Portrait packs the actions four to a row; a short (landscape) screen puts them all on one smaller row,
 * and the body scrolls so 画质 and 倍速 are never cut off (#882).
 */
@Composable
internal fun PhoneShortMoreSheet(
    session: PlaySession,
    speed: Float,
    scale: VideoScaleMode,
    clean: Boolean,
    actions: ShortMoreActions,
    onDismiss: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val compact = LocalConfiguration.current.screenHeightDp in 1 until 480
    PhoneBottomSheet(onDismiss = onDismiss, containerColor = overVideoSheetColor()) {
        val sheet = this
        val items = listOfNotNull(
            SheetActionItem(PhoneIcons.Share, "分享", actions.onShare),
            actions.onDownload?.let { SheetActionItem(PhoneIcons.Download, "离线下载", it) },
            actions.onDownloadCover?.let { SheetActionItem(PhoneIcons.Download, "下载封面", it) },
            SheetActionItem(PhoneIcons.EyeOff, if (clean) "退出清屏" else "清屏", actions.onToggleClean),
            actions.onDislike?.let { SheetActionItem(PhoneIcons.Close, "不感兴趣", it) },
            actions.onRefresh?.let { SheetActionItem(PhoneIcons.Refresh, "刷新推荐", it) },
            SheetActionItem(PhoneIcons.Timer, if (actions.sleepLabel == "定时") "定时关闭" else actions.sleepLabel, actions.onSleepTimer),
        )
        val perRow = if (compact) items.size else 4
        Column(
            Modifier.fillMaxWidth().weight(1f, fill = false).verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp).padding(bottom = 12.dp),
            verticalArrangement = Arrangement.spacedBy(if (compact) 6.dp else 10.dp),
        ) {
            items.chunked(perRow).forEach { row ->
                Row(horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.fillMaxWidth()) {
                    row.forEach { item -> SheetAction(item.icon, item.label, compact, Modifier.weight(1f)) { sheet.dismiss(item.onClick) } }
                    repeat(perRow - row.size) { Spacer(Modifier.weight(1f)) }
                }
            }
            if (session.qualities.isNotEmpty()) {
                SheetSection("画质")
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    session.qualities.forEach { q -> PhoneChip(q.label, q.active, { sheet.dismiss { if (!q.active) actions.onQuality(q) } }) }
                }
            }
            if (!session.isLive) {
                SheetSection("倍速")
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    PlaybackController.SPEEDS.forEach { s -> PhoneChip("${s}×", s == speed, { sheet.dismiss { actions.onSpeed(s) } }) }
                }
            }
            actions.autoplayNext?.let { enabled ->
                PhoneChip("自动连播下一集", enabled, { sheet.dismiss { actions.onAutoplayNext(!enabled) } })
            }
            actions.danmaku?.invoke()
            SheetSection("画面缩放")
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                VideoScaleMode.entries.forEach { m -> PhoneChip(m.label, m == scale, { sheet.dismiss { actions.onScale(m) } }) }
            }
            PhoneText(
                listOf(session.title, session.author).filter { it.isNotBlank() }.joinToString(" · "),
                style = PhoneTypography.meta,
                color = tokens.textTertiary,
                maxLines = 1,
            )
        }
    }
}

@Composable
private fun ColumnScope.SheetSection(title: String) {
    PhoneText(title, Modifier.padding(top = 4.dp), style = PhoneTypography.label, color = MyDouyinColors.current.textSecondary)
}

@Composable
private fun SheetAction(icon: ImageVector, label: String, compact: Boolean, modifier: Modifier, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    Column(
        modifier.clip(RoundedCornerShape(12.dp)).clickable(role = Role.Button, onClick = onClick).padding(vertical = if (compact) 2.dp else 6.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(if (compact) 4.dp else 6.dp),
    ) {
        Box(Modifier.size(if (compact) 40.dp else 48.dp).clip(CircleShape).background(tokens.well), contentAlignment = Alignment.Center) {
            PhoneIcon(icon, null, Modifier.size(22.dp), tint = tokens.textPrimary)
        }
        PhoneText(label, style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1)
    }
}

/** True when the 不感兴趣 / 刷新推荐 pair applies: a Douyin short video in its feed. */
internal fun canDislike(session: PlaySession?): Boolean = session?.isDouyinShortVideo == true
