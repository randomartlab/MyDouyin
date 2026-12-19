package dev.margbug.mydouyin.tv.ui.phone

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.view.View
import android.view.Window
import android.widget.Toast
import androidx.activity.compose.BackHandler
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.VectorConverter
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateCentroid
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import coil3.compose.AsyncImage
import coil3.compose.AsyncImagePainter
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.image.saveImage
import dev.margbug.mydouyin.tv.ui.LocalImageLoader
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import kotlin.math.abs
import kotlin.math.max
import kotlin.math.min
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

internal const val GALLERY_MAX_SCALE = 4f
internal const val GALLERY_DOUBLE_TAP_SCALE = 2.5f
internal const val GALLERY_DISMISS_MIN_SCALE = 0.8f
private const val GALLERY_DISMISS_DISTANCE_DP = 120f
private const val GALLERY_DISMISS_VELOCITY_DP = 900f

/** A drag that starts this much more vertical than horizontal pulls the picture down to close. */
internal fun isGalleryDismissDrag(dx: Float, dy: Float): Boolean = abs(dy) > abs(dx) * 1.4f

/** Letting go closes the gallery past [distancePx] of travel or a fast vertical fling. */
internal fun shouldCommitGalleryDismiss(dy: Float, velocityY: Float, distancePx: Float, velocityPx: Float): Boolean =
    abs(dy) > distancePx || abs(velocityY) > velocityPx

/** How far a dismiss drag has gone, 0 at rest and 1 half a screen down. */
internal fun galleryDismissProgress(dy: Float, height: Float): Float =
    if (height <= 0f) 0f else (abs(dy) / (height / 2f)).coerceIn(0f, 1f)

internal fun galleryDismissScale(progress: Float): Float = 1f - (1f - GALLERY_DISMISS_MIN_SCALE) * progress

/** The picture fitted inside [container] keeping its aspect ratio; unknown sizes fill the container. */
internal fun fittedSize(container: Size, content: Size): Size {
    if (content.width <= 0f || content.height <= 0f || !content.width.isFinite() || !content.height.isFinite()) return container
    val ratio = min(container.width / content.width, container.height / content.height)
    return Size(content.width * ratio, content.height * ratio)
}

/** Keeps a zoomed picture's edges from coming inside the screen; a side smaller than the screen stays centered. */
internal fun clampGalleryOffset(offset: Offset, container: Size, content: Size, scale: Float): Offset {
    val fitted = fittedSize(container, content)
    val maxX = max(0f, (fitted.width * scale - container.width) / 2f)
    val maxY = max(0f, (fitted.height * scale - container.height) / 2f)
    return Offset(
        if (maxX > 0f) offset.x.coerceIn(-maxX, maxX) else 0f,
        if (maxY > 0f) offset.y.coerceIn(-maxY, maxY) else 0f,
    )
}

/**
 * A double tap zooms to [GALLERY_DOUBLE_TAP_SCALE] keeping the tapped point under the finger, or back to
 * fit when already zoomed. [tap] is relative to the container's top-left corner.
 */
internal fun doubleTapZoomTarget(tap: Offset, container: Size, content: Size, scale: Float): Pair<Float, Offset> {
    if (scale > 1.01f) return 1f to Offset.Zero
    val target = GALLERY_DOUBLE_TAP_SCALE
    val fromCenter = tap - Offset(container.width / 2f, container.height / 2f)
    val offset = fromCenter * (1f - target)
    return target to clampGalleryOffset(offset, container, content, target)
}

/**
 * Full-screen pictures: swipe between them, pinch or double-tap to zoom, tap or drag down to close.
 * Save uses the same authenticated image proxy as the cover downloader.
 */
@Composable
internal fun PhoneImageGallery(
    images: List<String>,
    initialIndex: Int,
    core: CoreClient?,
    onDismiss: () -> Unit,
    onPageChange: (Int) -> Unit = {},
    returnLabel: String? = null,
    onSaveImages: ((List<String>) -> Unit)? = null,
) {
    if (images.isEmpty()) return
    val density = LocalDensity.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val pager = rememberPagerState(initialPage = initialIndex.coerceIn(0, images.lastIndex), pageCount = { images.size })
    val dismissDrag = remember { Animatable(Offset.Zero, Offset.VectorConverter) }
    var heightPx by remember { mutableFloatStateOf(1f) }
    val currentOnPageChange by rememberUpdatedState(onPageChange)

    BackHandler(onBack = onDismiss)
    HideStatusBarWhileShown()
    LaunchedEffect(initialIndex, images.size) {
        val target = initialIndex.coerceIn(0, images.lastIndex)
        if (pager.currentPage != target) pager.scrollToPage(target)
    }
    LaunchedEffect(pager.currentPage) { currentOnPageChange(pager.currentPage) }

    val progress = galleryDismissProgress(dismissDrag.value.y, heightPx)
    val distancePx = with(density) { GALLERY_DISMISS_DISTANCE_DP.dp.toPx() }
    val velocityPx = with(density) { GALLERY_DISMISS_VELOCITY_DP.dp.toPx() }

    Box(
        Modifier
            .fillMaxSize()
            .onSizeChanged { heightPx = it.height.toFloat().coerceAtLeast(1f) }
            .background(Color.Black.copy(alpha = 1f - progress))
            .semantics { contentDescription = "图片浏览 ${pager.currentPage + 1}/${images.size}" },
    ) {
        HorizontalPager(
            state = pager,
            modifier = Modifier.fillMaxSize(),
            beyondViewportPageCount = 1,
            key = { "$it:${images[it]}" },
        ) { page ->
            ZoomablePhoto(
                url = images[page],
                active = page == pager.currentPage,
                dismissOffset = if (page == pager.currentPage) dismissDrag.value else Offset.Zero,
                dismissScale = if (page == pager.currentPage) galleryDismissScale(progress) else 1f,
                onTap = onDismiss,
                onDismissDrag = { delta -> scope.launch { dismissDrag.snapTo(dismissDrag.value + delta) } },
                onDismissEnd = { velocityY ->
                    if (shouldCommitGalleryDismiss(dismissDrag.value.y, velocityY, distancePx, velocityPx)) {
                        onDismiss()
                    } else {
                        scope.launch { dismissDrag.animateTo(Offset.Zero, spring(dampingRatio = 0.8f, stiffness = 500f)) }
                    }
                },
            )
        }

        val saveCurrent: (() -> Unit)? = when {
            onSaveImages != null -> {
                { onSaveImages(listOf(images[pager.currentPage])) }
            }
            core != null -> {
                {
                    val url = images[pager.currentPage]
                    scope.launch {
                        val message = withContext(Dispatchers.IO) {
                            runCatching { saveImage(context, core, core.imageUrl(url, Mode.BILI)) }
                                .fold({ "图片已保存：$it" }, { "图片保存失败，请检查网络或存储空间" })
                        }
                        Toast.makeText(context, message, Toast.LENGTH_SHORT).show()
                    }
                }
            }
            else -> null
        }
        val saveAll: (() -> Unit)? = if (onSaveImages != null && images.size > 1) {
            { onSaveImages(images) }
        } else {
            null
        }
        GalleryChrome(
            index = pager.currentPage,
            count = images.size,
            alpha = (1f - progress * 2f).coerceIn(0f, 1f),
            onClose = onDismiss,
            returnLabel = returnLabel,
            onStep = { step -> scope.launch { pager.animateScrollToPage(pager.currentPage + step) } },
            onSave = saveCurrent,
            onSaveAll = saveAll,
            onShare = { shareImage(context, images[pager.currentPage]) },
        )
    }
}

@Composable
private fun GalleryChrome(
    index: Int,
    count: Int,
    alpha: Float,
    onClose: () -> Unit,
    returnLabel: String?,
    onStep: (Int) -> Unit,
    onSave: (() -> Unit)?,
    onSaveAll: (() -> Unit)?,
    onShare: () -> Unit,
) {
    val frost = Color(0x8C1C1C1E)
    val hairline = Color(0x33FFFFFF)
    Box(
        Modifier
            .fillMaxSize()
            .graphicsLayer { this.alpha = alpha }
            .safeDrawingPadding()
            .padding(horizontal = 16.dp, vertical = 12.dp),
    ) {
        Box(
            Modifier
                .align(Alignment.TopStart)
                .size(40.dp)
                .clip(CircleShape)
                .background(frost)
                .border(1.dp, hairline, CircleShape)
                .semantics { contentDescription = "关闭图片" }
                .clickable(role = Role.Button, onClick = onClose),
            contentAlignment = Alignment.Center,
        ) {
            PhoneIcon(PhoneIcons.Close, null, Modifier.size(18.dp), tint = Color.White)
        }
        if (returnLabel != null) {
            Text(returnLabel, color = Color.White, fontSize = 12.sp,
                modifier = Modifier.align(Alignment.TopStart).padding(start = 44.dp, top = 4.dp)
                    .background(frost, CircleShape).clickable(onClick = onClose).padding(8.dp))
            if (count > 1) Row(Modifier.align(Alignment.BottomStart).background(frost, CircleShape)) {
                if (index > 0) Text("上一张", color = Color.White, fontSize = 13.sp,
                    modifier = Modifier.clickable { onStep(-1) }.padding(10.dp))
                if (index < count - 1) Text("下一张", color = Color.White, fontSize = 13.sp,
                    modifier = Modifier.clickable { onStep(1) }.padding(10.dp))
            }
        }
        if (count > 1) {
            Text(
                "${index + 1} / $count",
                style = MaterialTheme.typography.labelLarge.copy(fontSize = 14.sp, fontWeight = FontWeight.SemiBold, fontFeatureSettings = "tnum"),
                color = Color.White,
                modifier = Modifier
                    .align(Alignment.TopCenter)
                    .padding(top = 8.dp)
                    .clip(CircleShape)
                    .background(frost)
                    .padding(horizontal = 12.dp, vertical = 4.dp),
            )
        }
        Row(
            Modifier
                .align(Alignment.BottomEnd)
                .height(40.dp)
                .clip(CircleShape)
                .background(frost)
                .border(1.dp, hairline, CircleShape),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (onSave != null) GalleryAction(PhoneIcons.Download, "保存图片", "保存图片", onSave)
            if (onSaveAll != null) GalleryAction(PhoneIcons.Download, "保存全部", "保存全部图片", onSaveAll)
            GalleryAction(PhoneIcons.Share, "分享", "分享图片", onShare)
        }
    }
}

@Composable
private fun GalleryAction(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    label: String,
    description: String,
    onClick: () -> Unit,
) {
    Row(
        Modifier
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { contentDescription = description }
            .padding(horizontal = 14.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PhoneIcon(icon, null, Modifier.size(16.dp), tint = Color.White)
        Text(label, style = MaterialTheme.typography.labelMedium.copy(fontSize = 13.sp), color = Color.White)
    }
}

private enum class PhotoDrag { UNDECIDED, ZOOM, PAN, DISMISS, PAGER }

/**
 * One page: pinch and double-tap zoom, panning inside the picture's edges while zoomed. At fit, or
 * at a zoomed picture's side edge, horizontal drags are left unconsumed so the pager turns the page.
 */
@Composable
private fun ZoomablePhoto(
    url: String,
    active: Boolean,
    dismissOffset: Offset,
    dismissScale: Float,
    onTap: () -> Unit,
    onDismissDrag: (Offset) -> Unit,
    onDismissEnd: (velocityY: Float) -> Unit,
) {
    val loader = LocalImageLoader.current
    val scope = rememberCoroutineScope()
    var container by remember { mutableStateOf(Size.Zero) }
    var content by remember(url) { mutableStateOf(Size.Zero) }
    var loading by remember(url, loader) { mutableStateOf(loader != null && url.isNotBlank()) }
    val scale = remember(url) { Animatable(1f) }
    val offset = remember(url) { Animatable(Offset.Zero, Offset.VectorConverter) }
    val currentTap by rememberUpdatedState(onTap)
    val currentDismissDrag by rememberUpdatedState(onDismissDrag)
    val currentDismissEnd by rememberUpdatedState(onDismissEnd)

    // Paging away resets the zoom, so coming back shows the whole picture.
    LaunchedEffect(active) {
        if (!active && scale.value != 1f) {
            scale.snapTo(1f)
            offset.snapTo(Offset.Zero)
        }
    }

    Box(
        Modifier
            .fillMaxSize()
            .onSizeChanged { container = Size(it.width.toFloat(), it.height.toFloat()) }
            .pointerInput(url) {
                detectTapGestures(
                    onTap = { currentTap() },
                    onDoubleTap = { tap ->
                        val (targetScale, targetOffset) = doubleTapZoomTarget(tap, container, content, scale.value)
                        scope.launch { scale.animateTo(targetScale, tween(260)) }
                        scope.launch { offset.animateTo(targetOffset, tween(260)) }
                    },
                )
            }
            .pointerInput(url) {
                awaitEachGesture {
                    val down = awaitFirstDown(requireUnconsumed = false)
                    val velocity = VelocityTracker()
                    velocity.addPosition(down.uptimeMillis, down.position)
                    var mode = PhotoDrag.UNDECIDED
                    var travel = Offset.Zero
                    do {
                        val event = awaitPointerEvent()
                        val pressed = event.changes.count { it.pressed }
                        if (pressed >= 2 && mode != PhotoDrag.DISMISS) {
                            mode = PhotoDrag.ZOOM
                            val zoom = event.calculateZoom()
                            val pan = event.calculatePan()
                            val centroid = event.calculateCentroid(useCurrent = false) - Offset(container.width / 2f, container.height / 2f)
                            val newScale = (scale.value * zoom).coerceIn(1f, GALLERY_MAX_SCALE)
                            val applied = if (scale.value > 0f) newScale / scale.value else 1f
                            val newOffset = centroid - (centroid - offset.value) * applied + pan
                            scope.launch {
                                scale.snapTo(newScale)
                                offset.snapTo(clampGalleryOffset(newOffset, container, content, newScale))
                            }
                            event.changes.forEach { it.consume() }
                            continue
                        }
                        val change = event.changes.firstOrNull { it.id == down.id } ?: event.changes.first()
                        if (!change.pressed) break
                        val delta = change.positionChange()
                        travel += delta
                        velocity.addPosition(change.uptimeMillis, change.position)
                        if (mode == PhotoDrag.UNDECIDED && travel.getDistance() > viewConfiguration.touchSlop) {
                            mode = when {
                                scale.value > 1.01f -> PhotoDrag.PAN
                                isGalleryDismissDrag(travel.x, travel.y) -> PhotoDrag.DISMISS
                                else -> PhotoDrag.PAGER
                            }
                        }
                        when (mode) {
                            PhotoDrag.PAN -> {
                                val target = offset.value + delta
                                val clamped = clampGalleryOffset(target, container, content, scale.value)
                                val pinnedSideways = clamped.x == offset.value.x && abs(delta.x) > abs(delta.y)
                                if (pinnedSideways) {
                                    mode = PhotoDrag.PAGER
                                } else {
                                    scope.launch { offset.snapTo(clamped) }
                                    change.consume()
                                }
                            }
                            PhotoDrag.DISMISS -> {
                                currentDismissDrag(delta)
                                change.consume()
                            }
                            else -> Unit
                        }
                    } while (event.changes.any { it.pressed })
                    when (mode) {
                        PhotoDrag.DISMISS -> currentDismissEnd(velocity.calculateVelocity().y)
                        PhotoDrag.ZOOM -> if (scale.value < 1.01f) scope.launch {
                            scale.animateTo(1f)
                            offset.animateTo(Offset.Zero)
                        }
                        else -> Unit
                    }
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        if (url.isNotBlank() && loader != null) {
            AsyncImage(
                model = url,
                imageLoader = loader,
                contentDescription = null,
                contentScale = ContentScale.Fit,
                filterQuality = FilterQuality.High,
                onState = { state ->
                    loading = state is AsyncImagePainter.State.Loading
                    if (state is AsyncImagePainter.State.Success) {
                        val image = state.result.image
                        content = Size(image.width.toFloat(), image.height.toFloat())
                    }
                },
                modifier = Modifier
                    .fillMaxSize()
                    .graphicsLayer {
                        val s = scale.value * dismissScale
                        scaleX = s
                        scaleY = s
                        translationX = offset.value.x + dismissOffset.x
                        translationY = offset.value.y + dismissOffset.y
                    },
            )
        }
        if (loading) GallerySpinner()
    }
}

@Composable
private fun GallerySpinner() {
    val turn = rememberInfiniteTransition(label = "gallerySpinner")
    val angle by turn.animateFloat(0f, 360f, infiniteRepeatable(tween(900, easing = LinearEasing)), label = "angle")
    Canvas(Modifier.size(34.dp).semantics { contentDescription = "图片加载中" }) {
        drawArc(
            color = Color.White.copy(alpha = 0.85f),
            startAngle = angle,
            sweepAngle = 270f,
            useCenter = false,
            style = Stroke(width = 3.dp.toPx(), cap = StrokeCap.Round),
        )
    }
}

/** Hides the status bar while shown and brings it back afterwards, unless it was hidden already. */
@Composable
private fun HideStatusBarWhileShown() {
    val view = LocalView.current
    DisposableEffect(view) {
        val window = view.hostWindow() ?: return@DisposableEffect onDispose {}
        val controller = WindowCompat.getInsetsController(window, view)
        val wasVisible = ViewCompat.getRootWindowInsets(view)?.isVisible(WindowInsetsCompat.Type.statusBars()) ?: true
        val originalBehavior = controller.systemBarsBehavior
        controller.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        controller.hide(WindowInsetsCompat.Type.statusBars())
        onDispose {
            controller.systemBarsBehavior = originalBehavior
            if (wasVisible) controller.show(WindowInsetsCompat.Type.statusBars())
        }
    }
}

internal fun View.hostWindow(): Window? =
    (parent as? DialogWindowProvider)?.window ?: context.findActivity()?.window

internal fun Context.findActivity(): Activity? {
    var c: Context? = this
    while (c is ContextWrapper) {
        if (c is Activity) return c
        c = c.baseContext
    }
    return null
}

/** Images on screen go through the core's proxy; sharing hands out the picture's own address. */
internal fun shareableImageUrl(url: String): String =
    url.toHttpUrlOrNull()?.takeIf { it.encodedPath == "/api/v1/image" }?.queryParameter("url") ?: url

private fun shareImage(context: Context, url: String) {
    val send = Intent(Intent.ACTION_SEND).apply {
        type = "text/plain"
        putExtra(Intent.EXTRA_TEXT, shareableImageUrl(url))
    }
    runCatching { context.startActivity(Intent.createChooser(send, "分享图片").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
}
