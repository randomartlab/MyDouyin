package dev.margbug.mydouyin.tv.player

import android.content.pm.ActivityInfo
import android.content.res.Configuration
import androidx.activity.compose.LocalActivity
import androidx.annotation.OptIn
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.awaitTouchSlopOrCancellation
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.drag
import androidx.compose.foundation.gestures.horizontalDrag
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import dev.margbug.mydouyin.tv.ui.theme.TvIcons
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.tween
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.input.pointer.isPrimaryPressed
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.setProgress
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.DpSize
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.media3.common.C
import androidx.media3.common.util.UnstableApi
import androidx.media3.ui.AspectRatioFrameLayout
import androidx.media3.ui.PlayerView
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.LocalPipController
import dev.margbug.mydouyin.tv.core.Chapter
import dev.margbug.mydouyin.tv.core.TapToPause
import dev.margbug.mydouyin.tv.core.VideoScaleMode
import dev.margbug.mydouyin.tv.ui.DeviceStatus
import dev.margbug.mydouyin.tv.ui.LocalInMultiWindow
import dev.margbug.mydouyin.tv.ui.rememberDeviceStatus
import dev.margbug.mydouyin.tv.ui.TouchScreenOrientation
import dev.margbug.mydouyin.tv.ui.formatTime
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import dev.margbug.mydouyin.tv.ui.PlaybackQueue
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlin.math.abs
import kotlin.math.roundToLong

/**
 * The PlayerView resize mode for a touch stage. 铺满裁切 keeps the view at the stage's size
 * (RESIZE_MODE_FILL) and lets the decoder crop ([videoScalingMode]): RESIZE_MODE_ZOOM grows the
 * SurfaceView past the stage, and a SurfaceView ignores Compose clipping, so on a tablet the
 * overflow covered the sidebar and the header (#866).
 */
@OptIn(UnstableApi::class)
internal fun VideoScaleMode.playerResizeMode(): Int = when (this) {
    VideoScaleMode.FIT_CENTER, VideoScaleMode.FIT_TOP -> AspectRatioFrameLayout.RESIZE_MODE_FIT
    VideoScaleMode.CROP_ZOOM, VideoScaleMode.STRETCH_FILL -> AspectRatioFrameLayout.RESIZE_MODE_FILL
}

/** The decoder scaling for a touch stage: 铺满裁切 crops the frame to the view, keeping its aspect (#866). */
internal fun VideoScaleMode.videoScalingMode(): Int = when (this) {
    VideoScaleMode.CROP_ZOOM -> C.VIDEO_SCALING_MODE_SCALE_TO_FIT_WITH_CROPPING
    else -> C.VIDEO_SCALING_MODE_SCALE_TO_FIT
}

internal fun VideoScaleMode.coverContentScale(): ContentScale = when (this) {
    VideoScaleMode.FIT_CENTER, VideoScaleMode.FIT_TOP -> ContentScale.Fit
    VideoScaleMode.CROP_ZOOM -> ContentScale.Crop
    VideoScaleMode.STRETCH_FILL -> ContentScale.FillBounds
}

internal data class TouchStageLayout(
    val mode: VideoScaleMode,
    val resizeMode: Int,
    val coverScale: ContentScale,
    val alignment: Alignment,
    val topPadding: Dp,
    val stageSize: DpSize?,
) {
    val fillsParent: Boolean get() = stageSize == null
}

/**
 * Resolves the mobile short-video stage geometry and Media3 resize mode for a user-selected
 * [VideoScaleMode] (#519).
 */
@OptIn(UnstableApi::class)
internal fun resolveTouchStageLayout(
    mode: VideoScaleMode,
    stageWidth: Dp,
    stageHeight: Dp,
    videoAspect: Float,
    topSafeInset: Dp = 0.dp,
): TouchStageLayout {
    val safeW = stageWidth.coerceAtLeast(0.dp)
    val safeH = stageHeight.coerceAtLeast(0.dp)
    val safeTop = topSafeInset.coerceIn(0.dp, safeH)
    val portrait = safeH >= safeW
    return when (mode) {
        VideoScaleMode.FIT_CENTER -> TouchStageLayout(
            mode = mode,
            resizeMode = mode.playerResizeMode(),
            coverScale = mode.coverContentScale(),
            alignment = Alignment.Center,
            topPadding = 0.dp,
            stageSize = if (safeW > 0.dp && safeH > 0.dp) fittedVideoSize(safeW, safeH, videoAspect) else null,
        )
        VideoScaleMode.FIT_TOP -> {
            val topPad = if (portrait) safeTop else 0.dp
            val availH = (safeH - topPad).coerceAtLeast(0.dp)
            TouchStageLayout(
                mode = mode,
                resizeMode = mode.playerResizeMode(),
                coverScale = mode.coverContentScale(),
                alignment = Alignment.TopCenter,
                topPadding = topPad,
                stageSize = if (safeW > 0.dp && availH > 0.dp) fittedVideoSize(safeW, availH, videoAspect) else null,
            )
        }
        VideoScaleMode.CROP_ZOOM, VideoScaleMode.STRETCH_FILL -> TouchStageLayout(
            mode = mode,
            resizeMode = mode.playerResizeMode(),
            coverScale = mode.coverContentScale(),
            alignment = Alignment.Center,
            topPadding = 0.dp,
            stageSize = null,
        )
    }
}

@OptIn(UnstableApi::class)
@Composable
internal fun TouchPlayerSurface(
    pb: PlaybackController,
    modifier: Modifier,
    scale: VideoScaleMode = VideoScaleMode.FIT_CENTER,
    keepContentOnReset: Boolean = false,
) {
    val targetResizeMode = scale.playerResizeMode()
    val targetScaling = scale.videoScalingMode()
    AndroidView(
        factory = { context -> PlayerView(context).apply {
            useController = false
            resizeMode = targetResizeMode
            setShutterBackgroundColor(android.graphics.Color.TRANSPARENT)
            setKeepContentOnPlayerReset(keepContentOnReset)
            setEnableComposeSurfaceSyncWorkaround(true)
        } },
        modifier = modifier,
        onRelease = { it.player = null },
        update = { view ->
            if (view.resizeMode != targetResizeMode) view.resizeMode = targetResizeMode
            view.setKeepContentOnPlayerReset(keepContentOnReset)
            if (view.player !== pb.player) view.player = pb.player
            pb.player?.let { if (it.videoScalingMode != targetScaling) it.videoScalingMode = targetScaling }
        },
    )
}

internal const val TOUCH_STATUS_BAR_SCRIM_TAG = "touch_status_bar_scrim"

/**
 * Whether the subtle top status-bar legibility scrim should render when touch player controls are
 * hidden. In portrait the status bar stays visible over video; in landscape it is hidden (#568).
 */
internal fun shouldShowTouchStatusBarScrim(landscape: Boolean): Boolean = !landscape

internal fun touchPlayerOrientation(
    smallestWidthDp: Int,
    measuredAspect: Float?,
    manualLandscape: Boolean?,
    original: Int,
    autoLandscape: Boolean = true,
    orientationPref: TouchScreenOrientation = TouchScreenOrientation.AUTO,
): Int? = when {
    manualLandscape == true -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
    manualLandscape == false -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
    orientationPref != TouchScreenOrientation.AUTO -> orientationPref.baseActivityOrientation()
    !autoLandscape || smallestWidthDp !in 1..599 -> original
    measuredAspect == null -> null // Keep the current orientation while resolving the next item.
    measuredAspect > 1f -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
    else -> original
}

/**
 * Drives the activity's orientation while a touch player shows and gives the user's base back when
 * it leaves. With [autoLandscape] a landscape video turns the phone on entry (the short feed); the
 * phone long player passes false, opening in portrait and turning only for its fullscreen button
 * ([PlaybackController.manualLandscape]).
 *
 * In a shared window ([LocalInMultiWindow]) it requests nothing: each request reshapes a floating window,
 * which re-hosts this player, whose leave-and-enter writes portrait then landscape again, forever (#969).
 */
@Composable
internal fun TouchPlayerOrientation(
    pb: PlaybackController,
    autoLandscape: Boolean,
    orientationPref: TouchScreenOrientation,
) {
    val activity = LocalActivity.current
    val config = LocalConfiguration.current
    val multiWindow = LocalInMultiWindow.current
    var original by remember(activity) { mutableStateOf<Int?>(null) }
    val currentPref by rememberUpdatedState(orientationPref)
    val currentMultiWindow by rememberUpdatedState(multiWindow)
    DisposableEffect(activity) {
        // Returning to AUTO must not retain a fixed orientation captured on entry.
        val autoOrientation = when (orientationPref) {
            TouchScreenOrientation.AUTO -> activity?.requestedOrientation
            else -> TouchScreenOrientation.AUTO.baseActivityOrientation()
        }
        original = autoOrientation
        onDispose {
            val restore = if (currentPref == TouchScreenOrientation.AUTO) autoOrientation else currentPref.baseActivityOrientation()
            if (activity != null && restore != null && !currentMultiWindow && activity.requestedOrientation != restore) {
                activity.requestedOrientation = restore
            }
        }
    }
    val target = original?.takeUnless { multiWindow }?.let {
        touchPlayerOrientation(
            config.smallestScreenWidthDp, pb.measuredAspect, pb.manualLandscape, it, autoLandscape, orientationPref,
        )
    }
    LaunchedEffect(activity, target) {
        if (activity != null && target != null && activity.requestedOrientation != target) {
            activity.requestedOrientation = target
        }
    }
}

@Composable
internal fun TouchPlayerHeader(
    pb: PlaybackController,
    title: String,
    visible: Boolean,
    modifier: Modifier,
    autoLandscape: Boolean = true,
    orientationPref: TouchScreenOrientation = TouchScreenOrientation.AUTO,
    onFullScreen: (() -> Unit)? = null,
    onPip: (() -> Unit)? = null,
    onBack: () -> Unit,
) {
    val activity = LocalActivity.current
    val config = LocalConfiguration.current
    val multiWindow = LocalInMultiWindow.current
    TouchPlayerOrientation(pb, autoLandscape, orientationPref)
    val landscape = config.orientation == Configuration.ORIENTATION_LANDSCAPE
    if (!visible) {
        if (shouldShowTouchStatusBarScrim(landscape) && LocalPipController.current?.inPip != true) {
            Box(
                modifier.fillMaxWidth()
                    .testTag(TOUCH_STATUS_BAR_SCRIM_TAG)
                    .background(Brush.verticalGradient(listOf(Color(0x40000000), Color.Transparent)))
                    .windowInsetsPadding(WindowInsets.statusBars.only(WindowInsetsSides.Top))
                    .height(12.dp),
            )
        }
        return
    }
    Row(
        modifier.fillMaxWidth()
            .background(Brush.verticalGradient(listOf(Color(0xA6000000), Color(0x4D000000), Color.Transparent)))
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))
            .padding(horizontal = 16.dp, vertical = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        HeaderChip("‹ 返回", onBack)
        Box(Modifier.weight(1f)) {
            if (title.isNotEmpty()) {
                Text(title, style = MaterialTheme.typography.titleMedium, color = Color.White, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        // Landscape hides the status bar, so the controls bring its clock and battery (#882).
        if (landscape) {
            Text(
                playerStatusText(rememberDeviceStatus()), style = MaterialTheme.typography.labelLarge.copy(fontFeatureSettings = "tnum"),
                color = Color.White, maxLines = 1, modifier = Modifier.testTag(PLAYER_STATUS_TAG),
            )
        }
        if (onPip != null && !multiWindow) PipButton(onPip)
        if (multiWindow) {
            // A floating window cannot turn: 全屏 fills it with the picture instead (#969).
            onFullScreen?.let { HeaderChip("全屏", it) }
        } else if (activity != null) {
            HeaderChip(if (landscape) "竖屏" else "横屏") { pb.turnLandscape(!landscape) }
        }
    }
}

internal const val PLAYER_STATUS_TAG = "player_status"

/** A rounded window with a smaller one in its corner, the platform's picture-in-picture glyph. */
@Composable
internal fun PipButton(onClick: () -> Unit) {
    Box(
        Modifier.size(40.dp).clip(CircleShape).clickable(onClick = onClick).semantics { contentDescription = "画中画" },
        contentAlignment = Alignment.Center,
    ) {
        Canvas(Modifier.size(20.dp)) {
            val stroke = 1.8.dp.toPx()
            drawRoundRect(Color.White, topLeft = Offset(stroke / 2, size.height * 0.15f), size = Size(size.width - stroke, size.height * 0.7f), cornerRadius = CornerRadius(3.dp.toPx()), style = Stroke(stroke))
            drawRoundRect(Color.White, topLeft = Offset(size.width * 0.5f, size.height * 0.48f), size = Size(size.width * 0.36f, size.height * 0.26f), cornerRadius = CornerRadius(1.5.dp.toPx()))
        }
    }
}

/** "21:05 · 电量 85%", or 充电中 while charging; the clock alone when the battery is unknown. */
internal fun playerStatusText(s: DeviceStatus): String = buildString {
    append(s.clock)
    if (s.level in 0..100) {
        if (isNotEmpty()) append(" · ")
        append(if (s.charging) "充电中 " else "电量 ")
        append("${s.level}%")
    }
}

/** A light chip over the picture: a faint fill and hairline, so it never hides the video behind it (#882). */
@Composable
private fun HeaderChip(text: String, onClick: () -> Unit) {
    Text(
        text, style = MaterialTheme.typography.labelLarge, color = Color.White, maxLines = 1,
        modifier = Modifier.clip(CircleShape).background(Color(0x33000000)).border(0.5.dp, Color(0x4DFFFFFF), CircleShape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 6.dp),
    )
}

internal const val SHORT_SEEK_STEP_SEC = 10

internal fun shortSeekTarget(positionMs: Long, durationMs: Long, deltaSec: Int): Long =
    (positionMs + deltaSec * 1000L).coerceIn(0L, durationMs.coerceAtLeast(0L))

internal fun touchSeekPosition(fraction: Float, durationMs: Long): Long =
    (fraction.coerceIn(0f, 1f).toDouble() * durationMs.coerceAtLeast(0)).roundToLong()

/** Where a press [x] px across a seek bar [width] px wide lands, its track [inset] px in from each end. */
internal fun seekBarPosition(x: Float, width: Float, inset: Float, durationMs: Long): Long =
    touchSeekPosition((x - inset) / (width - 2 * inset).coerceAtLeast(1f), durationMs)

/**
 * A seek bar under a finger or a pointer (#365): a press anywhere jumps there, and a drag follows
 * it. [onPreview] gets where the press is until it lifts, then null; [onSeek] gets where it lifted.
 * The press is taken even with no duration to seek in, so it never reaches the picture behind; a
 * mouse's other buttons pass through, as [dev.margbug.mydouyin.tv.ui.tvPointerClick] lets them.
 */
@Composable
internal fun Modifier.seekBarInput(durationMs: Long, inset: Dp, onPreview: (Long?) -> Unit, onSeek: (Long) -> Unit): Modifier {
    val preview by rememberUpdatedState(onPreview)
    val seek by rememberUpdatedState(onSeek)
    return pointerInput(durationMs) {
        awaitEachGesture {
            val down = awaitFirstDown()
            if (down.type == PointerType.Mouse && !currentEvent.buttons.isPrimaryPressed) return@awaitEachGesture
            down.consume()
            if (durationMs <= 0) return@awaitEachGesture
            fun positionAt(x: Float) = seekBarPosition(x, size.width.toFloat(), inset.toPx(), durationMs)
            var at = positionAt(down.position.x)
            preview(at)
            try {
                if (horizontalDrag(down.id) { change ->
                        at = positionAt(change.position.x)
                        preview(at)
                        change.consume()
                    }
                ) seek(at)
            } finally {
                preview(null)
            }
        }
    }
}

internal fun List<Chapter>.activeChapterIndex(positionMs: Long): Int = indexOfLast {
    positionMs >= it.startSec * 1000L && (it.endSec == 0 || positionMs < it.endSec * 1000L)
}

internal fun DrawScope.drawChapterMarks(chapters: List<Chapter>, durationMs: Long, inset: Float = 0f) {
    for (chapter in chapters) {
        val start = chapter.startSec * 1000L
        if (start <= 0 || start >= durationMs) continue
        val x = inset + (size.width - 2 * inset) * start / durationMs
        val half = 4.dp.toPx()
        drawLine(Color.White, Offset(x, center.y - half), Offset(x, center.y + half), 2.dp.toPx())
    }
}

/** Compact single-row seek bar + inline timestamp for the mobile short-feed controls. */
@Composable
internal fun TouchShortSeekBar(positionMs: Long, durationMs: Long, preview: MutableState<Long?>, onSeek: (Long) -> Unit, modifier: Modifier = Modifier) {
    var previewMs by preview
    val displayMs = previewMs ?: positionMs
    val fraction = (displayMs.toFloat() / durationMs.coerceAtLeast(1)).coerceIn(0f, 1f)
    val accent = LocalAccent.current
    val dragging = previewMs != null
    Row(
        modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Canvas(
            Modifier.weight(1f).height(36.dp)
                .semantics {
                    contentDescription = "播放进度"
                    progressBarRangeInfo = ProgressBarRangeInfo(fraction, 0f..1f)
                    if (durationMs > 0) setProgress {
                        onSeek(touchSeekPosition(it, durationMs))
                        true
                    }
                }
                .seekBarInput(durationMs, 8.dp, { previewMs = it }, onSeek),
        ) {
            val inset = 8.dp.toPx()
            val stroke = (if (dragging) 5.dp else 3.dp).toPx()
            val thumbRadius = (if (dragging) 8.dp else 6.dp).toPx()
            val start = Offset(inset, center.y)
            val end = Offset(size.width - inset, center.y)
            val thumb = Offset(inset + (end.x - inset) * fraction, center.y)
            drawLine(Color(0x66FFFFFF), start, end, stroke, StrokeCap.Round)
            drawLine(accent, start, thumb, stroke, StrokeCap.Round)
            drawCircle(accent, thumbRadius, thumb)
        }
        Text(
            "${formatTime(displayMs / 1000)} / ${formatTime(durationMs / 1000)}",
            style = MaterialTheme.typography.labelMedium,
            color = if (dragging) accent else Color.White,
            maxLines = 1,
        )
    }
}

/** Non-interactive Douyin-style bottom progress hairline shown while short-feed controls are hidden. */
@Composable
internal fun AmbientProgressBar(positionMs: Long, durationMs: Long, modifier: Modifier = Modifier) {
    val fraction = (positionMs.toFloat() / durationMs.coerceAtLeast(1)).coerceIn(0f, 1f)
    val accent = LocalAccent.current
    Canvas(
        modifier.fillMaxWidth().height(2.5.dp)
            .semantics {
                contentDescription = "播放进度条"
                progressBarRangeInfo = ProgressBarRangeInfo(fraction, 0f..1f)
            },
    ) {
        drawRect(Color(0x38FFFFFF))
        drawRect(accent, size = Size(size.width * fraction, size.height))
    }
}

/**
 * The touch players' lock against stray touches (#164). Locked, a tap on the picture only brings the
 * lock icon up; the icon unlocks. The state lives in the player screen, so leaving it unlocks.
 */
internal enum class TouchLock {
    OPEN, LOCKED, LOCKED_ICON;

    val locked get() = this != OPEN
    fun screenTapped() = if (locked) LOCKED_ICON else OPEN
    fun iconTapped() = if (locked) OPEN else LOCKED_ICON
    fun iconTimedOut() = if (this == LOCKED_ICON) LOCKED else this

    companion object {
        const val ICON_MS = 3_000L
    }
}

/**
 * The lock button, shown with the player's controls. Locked, a layer over the whole player takes every
 * touch (taps, double taps, long presses, swipes) and only shows the icon for [TouchLock.ICON_MS].
 */
@Composable
internal fun BoxScope.TouchLockLayer(lock: TouchLock, controlsShown: Boolean, onChange: (TouchLock) -> Unit) {
    val current by rememberUpdatedState(lock)
    val change by rememberUpdatedState(onChange)
    var taps by remember { mutableIntStateOf(0) }
    if (lock.locked) {
        Box(Modifier.matchParentSize().pointerInput(Unit) {
            detectTapGestures {
                taps++
                change(current.screenTapped())
            }
        })
    }
    LaunchedEffect(lock, taps) {
        if (lock == TouchLock.LOCKED_ICON) {
            delay(TouchLock.ICON_MS)
            change(current.iconTimedOut())
        }
    }
    if (lock == TouchLock.LOCKED_ICON || (lock == TouchLock.OPEN && controlsShown)) {
        Row(
            Modifier.align(Alignment.CenterStart)
                .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Start))
                .padding(start = 16.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Box(
                Modifier.size(48.dp).clip(CircleShape).background(Color(0x99000000))
                    .clickable { change(current.iconTapped()) }
                    .semantics { contentDescription = if (lock.locked) "解锁屏幕" else "锁定屏幕" },
                contentAlignment = Alignment.Center,
            ) {
                Image(
                    if (lock.locked) TvIcons.Lock else TvIcons.LockOpen, null,
                    colorFilter = ColorFilter.tint(Color.White), modifier = Modifier.size(24.dp),
                )
            }
            if (lock.locked) {
                Text(
                    "已锁屏，点锁头解锁", style = MaterialTheme.typography.labelLarge, color = Color.White,
                    modifier = Modifier.background(Color(0x99000000), RoundedCornerShape(16.dp)).padding(horizontal = 12.dp, vertical = 6.dp),
                )
            }
        }
    }
}

/** A swipe up of [thresholdPx] or more is the next item (+1), down the one before (-1). */
internal fun swipeStep(dragPx: Float, thresholdPx: Float): Int? = when {
    dragPx <= -thresholdPx -> 1
    dragPx >= thresholdPx -> -1
    else -> null
}

internal const val SHORT_SLIDE_MS = 280

/**
 * Where the vertical stage is: page [index] of a list whose page at any index is [keyAt], with [key] the one on
 * screen. A feed's pages are its queue's cards; a drama played on its own pages through its episodes (#1069).
 */
internal class SlidePage(val index: Int, val key: Any?, val keyAt: (Int) -> Any?)

/** The queue's cards as pages. */
internal fun PlaybackQueue.slidePage(): SlidePage = SlidePage(index, current) { cards.getOrNull(it) }

/**
 * The vertical feed's slide between pages (#792). One player surface stays bound, so the stage itself moves: it
 * follows the finger with the neighbor page in the gap, and after any one-page step (swipe, key, autoplay)
 * the new stage slides in from the side it came from. The step is never held back for the animation, so the next
 * video starts loading the moment the finger lifts.
 */
@Stable
internal class ShortSlide(
    private val scope: CoroutineScope,
    private val page: () -> SlidePage?,
    /** Whether a step that way lands on another page, not past the end. */
    private val slidesTo: (Int) -> Boolean,
) {
    private val settled = Animatable(0f)
    private var drag by mutableFloatStateOf(0f)
    private var shownIndex = -1
    private var shownKey: Any? = null

    /** The stage's height in px, the distance of one card. */
    var height = 0f

    /** The stage's vertical offset in px, negative is up. Read it in layout, not composition. */
    val offset: Float get() = settled.value + drag
    val moving by derivedStateOf { offset != 0f }

    fun dragTo(dy: Float) {
        drag = if (slidesTo(if (dy < 0) 1 else -1)) dy.coerceIn(-height, height) else dy * RUBBER_BAND
    }

    /** Ends a drag: [dir] steps (and the new card slides in) or, when null, the stage settles back. */
    fun release(dir: Int?, step: (Int) -> Unit) {
        scope.launch {
            settled.snapTo(offset)
            drag = 0f
            if (dir != null) step(dir)
            if (!follow()) settled.animateTo(0f, tween(SHORT_SLIDE_MS, easing = FastOutSlowInEasing))
        }
    }

    /** Slides the new page in after a one-page step; another change of page (a new list) lands at once. */
    suspend fun follow(): Boolean {
        val p = page()
        val index = p?.index ?: -1
        val key = p?.key
        if (index == shownIndex && key == shownKey) return false
        val wasShown = shownKey != null
        val d = if (p != null && shownKey != null && p.keyAt(shownIndex) == shownKey) index - shownIndex else 0
        shownIndex = index
        shownKey = key
        if (!wasShown) return false
        if (abs(d) != 1) {
            settled.snapTo(0f)
            return true
        }
        settled.snapTo((settled.value + d * height).coerceIn(-height, height))
        settled.animateTo(0f, tween(SHORT_SLIDE_MS, easing = FastOutSlowInEasing))
        return true
    }

    private companion object {
        const val RUBBER_BAND = 0.3f
    }
}

internal fun stageSeekTarget(startMs: Long, durationMs: Long, width: Int, dx: Float): Long {
    val spanMs = minOf(durationMs, 60_000L)
    return (startMs + (dx / width.coerceAtLeast(1) * spanMs).roundToLong()).coerceIn(0L, durationMs)
}

private data class SeekPreview(val startMs: Long, val targetMs: Long, val durationMs: Long)

/** Which quarter of the phone feed's stage a sideways drag starts in decides what it does (#987). */
internal enum class SidewaysZone { TOP, MIDDLE, BOTTOM }

internal fun sidewaysZone(y: Float, height: Float): SidewaysZone = when {
    y < height * 0.25f -> SidewaysZone.TOP
    y > height * 0.75f -> SidewaysZone.BOTTOM
    else -> SidewaysZone.MIDDLE
}

/** How far a sideways swipe above the bottom quarter must travel before it counts. */
private val SidewaysSwipe = 56.dp

/** A vertical drag a stage takes for itself instead of a step (#1081): [move] gets its dy in px from the press, [end] its lift. */
internal interface VerticalPan {
    fun move(dy: Float)
    fun end()
}

/** What a tap or a double tap on a phone player's picture does (#868). */
internal enum class StageTap { PLAY_PAUSE, TOGGLE_CONTROLS, LIKE, SEEK, NONE }

/**
 * The short feed: a video with likes taps as Douyin's, whichever [TapToPause] is set: the tap plays or pauses
 * and the double tap likes (#988). Elsewhere the [TapToPause] tap plays or pauses and the other one shows or hides
 * the controls. Live never pauses in the feed, so its tap shows or hides the controls and its double tap likes.
 */
internal fun shortFeedTap(double: Boolean, mode: TapToPause, live: Boolean, canLike: Boolean): StageTap = when {
    live -> if (double) StageTap.LIKE else StageTap.TOGGLE_CONTROLS
    canLike -> if (double) StageTap.LIKE else StageTap.PLAY_PAUSE
    (mode == TapToPause.SINGLE) != double -> StageTap.PLAY_PAUSE
    else -> StageTap.TOGGLE_CONTROLS
}

/**
 * The long player: a double tap on a side of a seekable video seeks ([seekDelta] from `doubleTapSeekDelta`, 0 in
 * the middle and on live). Elsewhere the [TapToPause] tap plays or pauses; under double-tap pause the single tap
 * shows or hides the controls, and under single-tap pause the middle's double tap is no gesture, so a tap there
 * pauses at once.
 */
internal fun longStageTap(double: Boolean, mode: TapToPause, seekDelta: Int): StageTap = when {
    double && seekDelta != 0 -> StageTap.SEEK
    (mode == TapToPause.SINGLE) != double -> StageTap.PLAY_PAUSE
    double -> StageTap.NONE
    else -> StageTap.TOGGLE_CONTROLS
}

@Composable
internal fun TouchStageGestures(
    pb: PlaybackController,
    shortFeed: Boolean,
    live: Boolean,
    /** With [onTap], which tap pauses; the other one runs [onTap]. */
    tapToPause: TapToPause,
    onTap: (() -> Unit)? = null,
    onStep: (Int) -> Unit,
    onSeek: (Long) -> Unit = pb::seekTo,
    acceptsDown: (PointerType) -> Boolean = { true },
    /** Whether a vertical swipe starting at this point steps the feed. */
    stepsFrom: (Offset) -> Boolean = { true },
    /** The vertical feed's stage, moved by a vertical drag (#792). */
    slide: ShortSlide? = null,
    /**
     * The phone feed's sideways swipes (#987): a horizontal drag from the bottom quarter still seeks, one from
     * above it gets this on release past [SidewaysSwipe] with its zone and whether it went leftward. Null seeks
     * from anywhere.
     */
    onSideways: ((zone: SidewaysZone, leftward: Boolean) -> Unit)? = null,
    /**
     * The pan a vertical drag from this point of a stage this size takes instead of stepping, or null to step:
     * the landscape phone feed's brightness and volume at its sides (#1081).
     */
    verticalPan: ((at: Offset, stage: IntSize) -> VerticalPan?)? = null,
    content: @Composable () -> Unit = {},
) {
    val sessionId = pb.session?.sessionId
    val sideways by rememberUpdatedState(onSideways)
    val panFrom by rememberUpdatedState(verticalPan)
    val tap by rememberUpdatedState(onTap)
    val accepts by rememberUpdatedState(acceptsDown)
    val stepsAt by rememberUpdatedState(stepsFrom)
    val step by rememberUpdatedState(onStep)
    val seek by rememberUpdatedState(onSeek)
    var preview by remember(sessionId) { mutableStateOf<SeekPreview?>(null) }
    val gestures = Modifier.fillMaxSize().pointerInput(pb, sessionId, live, pb.switching) {
        awaitEachGesture {
            // The tap detector takes down. Claim movement only once, on the first axis past slop.
            val down = awaitFirstDown(requireUnconsumed = false)
            if (!accepts(down.type)) return@awaitEachGesture
            val first = awaitTouchSlopOrCancellation(down.id) { change, _ -> change.consume() }
                ?: return@awaitEachGesture
            val delta = first.position - down.position
            if (abs(delta.y) >= abs(delta.x)) {
                if (!shortFeed && !live || !stepsAt(down.position)) return@awaitEachGesture
                panFrom?.invoke(down.position, size)?.let { pan ->
                    pan.move(delta.y)
                    try {
                        drag(first.id) {
                            pan.move(it.position.y - down.position.y)
                            it.consume()
                        }
                    } finally {
                        pan.end()
                    }
                    return@awaitEachGesture
                }
                var dy = delta.y
                slide?.dragTo(dy)
                val released = drag(first.id) {
                    dy = it.position.y - down.position.y
                    slide?.dragTo(dy)
                    it.consume()
                }
                val dir = if (released) swipeStep(dy, 40.dp.toPx()) else null
                if (slide != null) slide.release(dir, step) else dir?.let(step)
                return@awaitEachGesture
            }
            val swipe = sideways
            val zone = sidewaysZone(down.position.y, size.height.toFloat())
            if (swipe != null && zone != SidewaysZone.BOTTOM) {
                var dx = delta.x
                val released = drag(first.id) {
                    dx = it.position.x - down.position.x
                    it.consume()
                }
                if (released && abs(dx) >= SidewaysSwipe.toPx()) swipe(zone, dx < 0)
                return@awaitEachGesture
            }
            if (live || pb.switching || pb.session?.isLive != false) return@awaitEachGesture
            val duration = pb.durationMs()
            if (duration <= 0) return@awaitEachGesture
            val start = pb.positionMs()
            fun previewAt(dx: Float) = SeekPreview(start, stageSeekTarget(start, duration, size.width, dx), duration)
            preview = previewAt(delta.x)
            try {
                val released = drag(first.id) {
                    preview = previewAt(it.position.x - down.position.x)
                    it.consume()
                }
                if (released && pb.session?.sessionId == sessionId && !pb.switching) preview?.let { seek(it.targetMs) }
            } finally {
                preview = null
            }
        }
    }
    val taps = if (onTap == null) Modifier else Modifier.pointerInput(pb, sessionId, tapToPause) {
        var boosted = false
        val singlePauses = tapToPause == TapToPause.SINGLE
        detectTapGestures(
            onTap = { if (singlePauses) pb.togglePlayPause() else tap?.invoke() },
            onDoubleTap = { if (singlePauses) tap?.invoke() else pb.togglePlayPause() },
            onLongPress = if (shortFeed && sessionId != null) {
                {
                    boosted = true
                    pb.boost(true)
                }
            } else null,
            onPress = {
                try {
                    tryAwaitRelease()
                } finally {
                    if (boosted) {
                        boosted = false
                        pb.boost(false)
                    }
                }
            },
        )
    }
    Box(gestures.then(taps), contentAlignment = Alignment.Center) {
        content()
        preview?.let {
            val seconds = ((it.targetMs - it.startMs) / 1000.0).roundToLong()
            val offset = if (seconds > 0) "+$seconds" else seconds.toString()
            Text(
                "${formatTime(it.targetMs / 1000)} / ${formatTime(it.durationMs / 1000)} (${offset}s)",
                style = MaterialTheme.typography.titleMedium, color = Color.White,
                modifier = Modifier.background(Color(0xFF202026), RoundedCornerShape(24.dp))
                    .padding(horizontal = 20.dp, vertical = 12.dp),
            )
        }
    }
}
