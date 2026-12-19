package dev.margbug.mydouyin.tv.ui

import android.app.UiModeManager
import android.content.Context
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.graphics.Bitmap
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.basicMarquee
import androidx.compose.foundation.border
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.BringIntoViewSpec
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.waitForUpOrCancellation
import androidx.compose.foundation.hoverable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.input.pointer.PointerEventTimeoutCancellationException
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.input.pointer.isPrimaryPressed
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.coerceAtMost
import androidx.compose.ui.unit.dp
import androidx.tv.material3.Border
import androidx.tv.material3.ClickableSurfaceDefaults
import androidx.tv.material3.Glow
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Surface
import androidx.tv.material3.Text
import coil3.ImageLoader
import coil3.compose.AsyncImage
import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.qrcode.QRCodeWriter
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import dev.margbug.mydouyin.tv.core.isDynamicPostCard
import dev.margbug.mydouyin.tv.ui.designsystem.progressFillFor
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import dev.margbug.mydouyin.tv.ui.theme.TvColors
import dev.margbug.mydouyin.tv.ui.theme.TvDims
import dev.margbug.mydouyin.tv.ui.theme.accentOf
import kotlinx.coroutines.delay

val LocalIsTv = staticCompositionLocalOf { true }

internal fun Context.hasTouchscreen(): Boolean = packageManager.hasSystemFeature(PackageManager.FEATURE_TOUCHSCREEN)

/** Both APKs run on tablets. AOSP boxes advertising a touchscreen switch on the first remote key (#489). */
internal fun detectIsTvDevice(
    uiModeType: Int?,
    hasTouchscreen: Boolean,
    hasLeanback: Boolean,
    hasTelevisionFeature: Boolean,
): Boolean =
    uiModeType == Configuration.UI_MODE_TYPE_TELEVISION ||
        hasLeanback ||
        hasTelevisionFeature ||
        !hasTouchscreen

@Suppress("DEPRECATION")
internal fun detectIsTvDevice(context: Context): Boolean {
    val pm = context.packageManager
    val mode = (context.getSystemService(Context.UI_MODE_SERVICE) as? UiModeManager)?.currentModeType
    return detectIsTvDevice(
        uiModeType = mode,
        hasTouchscreen = context.hasTouchscreen(),
        hasLeanback = pm.hasSystemFeature(PackageManager.FEATURE_LEANBACK),
        hasTelevisionFeature = pm.hasSystemFeature(PackageManager.FEATURE_TELEVISION),
    )
}

/** Coil loader bound to the running core; null until the core is up. */
val LocalImageLoader = staticCompositionLocalOf<ImageLoader?> { null }

/** Turns a card's cover into the URL to load (through the core's image proxy). */
val LocalCoverUrl = staticCompositionLocalOf<(MediaCard) -> String> { { it.cover } }

/**
 * TV pivot scrolling: the focused child is anchored [fraction] into the viewport
 * instead of hugging the edge, so the next items stay visible.
 */
@OptIn(ExperimentalFoundationApi::class)
class PivotSpec(private val fraction: Float) : BringIntoViewSpec {
    override fun calculateScrollDistance(offset: Float, size: Float, containerSize: Float): Float {
        val target = containerSize * fraction - size / 2f
        val wanted = offset - target.coerceAtLeast(0f)
        // Small items near the start stay put rather than jittering.
        return if (offset >= 0 && offset + size <= containerSize && kotlin.math.abs(wanted) < size / 4) 0f else wanted
    }
}

/** The standard focusable TV surface: focused, it scales, lightens and wears an unclipped white focus ring. */
@Composable
fun TvSurface(
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    onLongClick: (() -> Unit)? = null,
    shape: RoundedCornerShape = RoundedCornerShape(10.dp),
    container: Color = TvColors.surface,
    focusedContainer: Color = TvColors.focusFill,
    onFocus: ((Boolean) -> Unit)? = null,
    onPointerClick: (() -> Unit)? = null,
    focusScale: Float = TvDims.FOCUS_SCALE,
    content: @Composable BoxScope.() -> Unit,
) {
    if (!LocalIsTv.current) {
        var focused by remember { mutableStateOf(false) }
        Box(
            modifier
                .clip(shape)
                .background(if (focused) focusedContainer else container)
                .then(if (focused) Modifier.border(TvDims.focusBorder, TvColors.focusRing, shape) else Modifier)
                .onFocusChanged {
                    focused = it.isFocused
                    onFocus?.invoke(it.isFocused)
                }
                .combinedClickable(role = Role.Button, onClick = onClick, onLongClick = onLongClick),
            content = content,
        )
        return
    }
    val accent = LocalAccent.current
    val pointer = remember { MutableInteractionSource() }
    val hovered by pointer.collectIsHoveredAsState()
    val focus = remember { FocusRequester() }
    var focused by remember { mutableStateOf(false) }
    val isDark = TvColors.isDark
    val hoverContainer = if ((isDark && focusedContainer.luminance() > 0.5f) || (!isDark && focusedContainer.luminance() < 0.35f)) {
        TvColors.focusFill
    } else {
        focusedContainer
    }
    fun activate(action: () -> Unit) {
        runCatching { focus.requestFocus() }
        action()
    }
    Surface(
        onClick = onClick,
        onLongClick = onLongClick,
        modifier = modifier
            .focusRequester(focus)
            .onFocusChanged {
                focused = it.isFocused
                onFocus?.invoke(it.isFocused)
            }
            .hoverable(pointer)
            .tvPointerClick(
                onClick = onPointerClick ?: { activate(onClick) },
                onLongClick = onLongClick?.let { action -> { activate(action) } },
            ),
        shape = ClickableSurfaceDefaults.shape(shape),
        colors = ClickableSurfaceDefaults.colors(
            containerColor = if (hovered) hoverContainer else container,
            focusedContainerColor = focusedContainer,
            pressedContainerColor = if (focused) focusedContainer else hoverContainer,
        ),
        scale = ClickableSurfaceDefaults.scale(focusedScale = focusScale),
        border = ClickableSurfaceDefaults.border(
            border = if (hovered) Border(BorderStroke(2.dp, accent.copy(alpha = 0.75f)), shape = shape) else Border.None,
            focusedBorder = Border(BorderStroke(TvDims.focusBorder, TvColors.focusRing), inset = 0.dp, shape = shape),
        ),
        glow = ClickableSurfaceDefaults.glow(focusedGlow = Glow(TvColors.focusRing.copy(alpha = 0.4f), 10.dp)),
        content = content,
    )
}

// TV Material handles D-pad activation itself. This adds only pointer gestures.
@Composable
internal fun Modifier.tvPointerClick(onClick: () -> Unit, onLongClick: (() -> Unit)? = null): Modifier {
    val click by rememberUpdatedState(onClick)
    val longClick by rememberUpdatedState(onLongClick)
    return pointerInput(onLongClick != null) {
        awaitEachGesture {
            val down = awaitFirstDown()
            if (down.type == PointerType.Mouse && !currentEvent.buttons.isPrimaryPressed) return@awaitEachGesture
            down.consume()
            val up = try {
                if (longClick == null) waitForUpOrCancellation()
                else withTimeout(viewConfiguration.longPressTimeoutMillis) { waitForUpOrCancellation() }
            } catch (_: PointerEventTimeoutCancellationException) {
                longClick?.invoke()
                do {
                    val event = awaitPointerEvent()
                    event.changes.forEach { it.consume() }
                } while (event.changes.any { it.pressed })
                null
            }
            if (up != null) {
                up.consume()
                click()
            }
        }
    }
}

internal fun jpegFallbackCoverUrl(url: String): String? {
    val base = url.substringBefore('#')
    if (!base.substringBefore('?').endsWith("/api/v1/image") || '?' !in base) return null
    val query = base.substringAfter('?')
    if (query.split('&').any { it.equals("format=jpeg", true) || it.equals("format=jpg", true) }) return null
    return base + "&format=jpeg" + url.substring(base.length)
}

@Composable
fun Cover(url: String, modifier: Modifier = Modifier, contentScale: ContentScale = ContentScale.Crop, alpha: Float = 1f) {
    val loader = LocalImageLoader.current
    if (url.isBlank() || loader == null) {
        Box(modifier.background(TvColors.surfaceHigh))
        return
    }
    var activeUrl by remember(url) { mutableStateOf(url) }
    var loaded by remember(url) { mutableStateOf(false) }
    AsyncImage(
        model = activeUrl,
        imageLoader = loader,
        onSuccess = { loaded = true },
        onError = {
            loaded = false
            jpegFallbackCoverUrl(activeUrl)?.let { activeUrl = it }
        },
        contentDescription = null,
        contentScale = contentScale,
        alpha = alpha,
        filterQuality = FilterQuality.Low,
        modifier = if (loaded) modifier else modifier.background(TvColors.surfaceHigh),
    )
}

/**
 * Renders a built-in drawable icon when `mode.icon != 0`, or a monogram badge overlaid with
 * Coil [AsyncImage] from `info.iconUrl` for runtime-installed plugins (`mode.icon == 0`).
 */
@Composable
fun ModeIcon(
    mode: Mode,
    info: ModeInfo,
    apiBaseUrl: String? = null,
    modifier: Modifier = Modifier,
) {
    if (mode.icon != 0) {
        Image(
            painter = painterResource(mode.icon),
            contentDescription = null,
            modifier = modifier,
        )
        return
    }
    val accent = accentOf(mode, info)
    val monogram = info.label.trim().take(1).ifEmpty { mode.id.take(1).uppercase() }
    val resolvedUrl = remember(info.iconUrl, apiBaseUrl) {
        val raw = info.iconUrl.trim()
        when {
            raw.isEmpty() -> ""
            raw.startsWith("http://") || raw.startsWith("https://") -> raw
            !apiBaseUrl.isNullOrBlank() -> "${apiBaseUrl.trimEnd('/')}/${raw.trimStart('/')}"
            else -> ""
        }
    }
    val loader = LocalImageLoader.current
    Box(
        modifier = modifier
            .clip(RoundedCornerShape(8.dp))
            .background(accent.copy(alpha = 0.28f)),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = monogram,
            style = MaterialTheme.typography.labelMedium,
            fontWeight = FontWeight.Bold,
            color = TvColors.text,
            maxLines = 1,
        )
        if (resolvedUrl.isNotEmpty() && loader != null) {
            AsyncImage(
                model = resolvedUrl,
                imageLoader = loader,
                contentDescription = null,
                contentScale = ContentScale.Fit,
                filterQuality = FilterQuality.Low,
                modifier = Modifier.fillMaxSize(),
            )
        }
    }
}

/**
 * A card's byline: its author (a YouTube channel, a UP主) and its subtitle (views · time), naming the author
 * once (#758). A subtitle that already names the author, or an author that is the card's title, stays as it was.
 */
internal fun cardMeta(card: MediaCard): String {
    val author = card.author.trim()
    val subtitle = card.subtitle.trim()
    return when {
        author.isEmpty() || author == card.title.trim() || subtitle.contains(author) -> subtitle.ifEmpty { author }
        subtitle.isEmpty() -> author
        else -> "$author · $subtitle"
    }
}

/** Width from which a list row puts its cover beside the text rather than above it. */
internal val ListRowSideBySideWidth = 560.dp

/** Card widths that give 4 landscape or 6 portrait cards per row inside the safe area. */
fun cardWidth(aspect: Aspect): Dp = when (aspect) {
    Aspect.LANDSCAPE -> 180.dp
    else -> 116.dp
}

/**
 * A poster/thumbnail card. [restoreFocus] asks it to take focus once it is composed again,
 * which is how focus survives the browse layer leaving composition under a player.
 */
@Composable
fun MediaCardView(
    card: MediaCard,
    aspect: Aspect,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    /** Null fills the parent (grid cells). */
    width: Dp? = cardWidth(aspect),
    compactRow: Boolean = false,
    /** YouTube's list view (#758): a full-width row with a large cover and the whole title. */
    listRow: Boolean = false,
    onLongClick: (() -> Unit)? = null,
    onFocused: (() -> Unit)? = null,
    restoreFocus: Boolean = false,
    onRestored: () -> Unit = {},
    /** Non-null while picking cards (#887): a check mark on the cover, filled when picked. */
    picked: Boolean? = null,
) {
    var focused by remember { mutableStateOf(false) }
    val requester = remember { FocusRequester() }
    val coverUrl = LocalCoverUrl.current(card)
    val isTv = LocalIsTv.current
    LaunchedEffect(isTv, restoreFocus) {
        if (isTv && restoreFocus) {
            if (!runCatching { requester.requestFocus() }.getOrDefault(false)) {
                withFrameNanos { }
                runCatching { requester.requestFocus() }
            }
            onRestored()
        }
    }
    val onFocus: (Boolean) -> Unit = {
        focused = it
        if (it) onFocused?.invoke()
    }
    if (compactRow) {
        TvSurface(
            onClick = onClick,
            onLongClick = onLongClick,
            modifier = modifier.fillMaxWidth().focusRequester(requester),
            onFocus = onFocus,
            focusScale = 1.02f,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Cover(coverUrl, Modifier.width(if (isTv) 78.dp else 66.dp).aspectRatio(aspect.ratio))
                Column(Modifier.weight(1f).padding(horizontal = 12.dp, vertical = 6.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    val color = if (focused) TvColors.focusText else TvColors.text
                    Text(card.title, style = MaterialTheme.typography.titleSmall, color = color,
                        maxLines = 2, overflow = TextOverflow.Ellipsis)
                    val details = listOf(card.badge, cardMeta(card), card.score)
                        .filter { it.isNotBlank() }.joinToString(" · ")
                    if (details.isNotEmpty()) {
                        Text(details, style = MaterialTheme.typography.bodySmall, color = if (focused) color else TvColors.textDim,
                            maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                }
            }
        }
        return
    }
    if (listRow) {
        TvSurface(
            onClick = onClick,
            onLongClick = onLongClick,
            modifier = modifier.fillMaxWidth().focusRequester(requester),
            onFocus = onFocus,
            focusScale = 1.02f,
        ) {
            BoxWithConstraints {
                val sideBySide = maxWidth >= ListRowSideBySideWidth
                val sideCoverWidth = (maxWidth * 0.4f).coerceAtMost(360.dp)
                val cover: @Composable (Modifier) -> Unit = { m ->
                    Box(m.aspectRatio(aspect.ratio).clip(RoundedCornerShape(10.dp))) {
                        Cover(coverUrl, Modifier.fillMaxSize())
                        CardCoverOverlays(card)
                    }
                }
                val text: @Composable (Modifier) -> Unit = { m ->
                    Column(m, verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(card.title, style = MaterialTheme.typography.titleMedium, color = if (focused) TvColors.focusText else TvColors.text,
                            maxLines = 3, overflow = TextOverflow.Ellipsis)
                        val meta = cardMeta(card)
                        if (meta.isNotEmpty()) {
                            Text(meta, style = MaterialTheme.typography.bodyMedium, color = TvColors.textDim, maxLines = 2, overflow = TextOverflow.Ellipsis)
                        }
                    }
                }
                if (sideBySide) {
                    Row {
                        cover(Modifier.width(sideCoverWidth))
                        text(Modifier.weight(1f).padding(horizontal = 16.dp, vertical = 8.dp))
                    }
                } else {
                    Column {
                        cover(Modifier.fillMaxWidth())
                        text(Modifier.padding(horizontal = 4.dp, vertical = 10.dp))
                    }
                }
            }
        }
        return
    }
    Column(if (width != null) modifier.width(width) else modifier.fillMaxWidth()) {
        TvSurface(
            onClick = onClick,
            onLongClick = onLongClick,
            modifier = Modifier.fillMaxWidth().aspectRatio(aspect.ratio).focusRequester(requester),
            onFocus = onFocus,
        ) {
            if (card.isDynamicPostCard && coverUrl.isBlank()) {
                DynamicTextCardSurface(card, Modifier.fillMaxSize())
            } else {
                Cover(coverUrl, Modifier.fillMaxSize())
            }
            CardCoverOverlays(card)
            if (picked != null) PickMark(picked)
            if (focused) {
                Box(
                    Modifier
                        .fillMaxSize()
                        .padding(TvDims.focusBorder)
                        .border(1.5.dp, TvColors.focusInnerScrim, RoundedCornerShape(7.dp)),
                )
            }
        }
        val titleStyle = MaterialTheme.typography.titleSmall.let { if (focused) it.copy(fontWeight = FontWeight.Bold) else it }
        val marquee = isTv && focused
        val titleLines = if (isTv) 1 else 2
        val measurer = rememberTextMeasurer()
        val title = if (marquee) remember(card.title, titleStyle, measurer) { marqueeText(card.title, titleStyle, measurer) } else card.title
        Text(
            title,
            modifier = Modifier.padding(top = 8.dp, start = 2.dp, end = 2.dp)
                .then(if (marquee) Modifier.basicMarquee(iterations = Int.MAX_VALUE, initialDelayMillis = TvDims.MARQUEE_DELAY_MS) else Modifier),
            style = titleStyle,
            color = if (focused) TvColors.focusText else TvColors.text,
            minLines = titleLines,
            maxLines = titleLines,
            overflow = if (marquee) TextOverflow.Clip else TextOverflow.Ellipsis,
        )
        val meta = cardMeta(card)
        if (meta.isNotEmpty()) {
            Text(meta, style = MaterialTheme.typography.bodySmall, color = TvColors.textDim, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(horizontal = 2.dp))
        }
    }
}

/**
 * Widest line [Modifier.basicMarquee] may scroll. It draws the whole line into one offscreen layer,
 * and old TV GPUs refuse a layer past their texture limit (4096 px, 2048 px on some boxes): a long
 * Douyin caption crashed with "Layer exceeds max. dimensions (4136x38)" (#770).
 */
internal const val MAX_MARQUEE_WIDTH_PX = 2048

/** [text] cut to fit [MAX_MARQUEE_WIDTH_PX] on one line in [style], ending in "…" when cut. */
internal fun marqueeText(text: String, style: TextStyle, measurer: TextMeasurer): String {
    if (measurer.measure(text, style, softWrap = false, maxLines = 1).size.width <= MAX_MARQUEE_WIDTH_PX) return text
    val room = MAX_MARQUEE_WIDTH_PX - measurer.measure("…", style).size.width
    val fit = measurer.measure(text, style, maxLines = 1, constraints = Constraints(maxWidth = room))
    return text.take(fit.getLineEnd(0, visibleEnd = true)).trimEnd() + "…"
}

@Composable
private fun BoxScope.PickMark(picked: Boolean) {
    if (picked) Box(Modifier.matchParentSize().background(Color(0x66000000)))
    Text(
        if (picked) "✓" else "",
        style = MaterialTheme.typography.labelLarge,
        color = Color.White,
        textAlign = TextAlign.Center,
        modifier = Modifier.align(Alignment.TopStart).padding(8.dp).size(26.dp)
            .background(if (picked) LocalAccent.current else Color(0x66000000), CircleShape)
            .border(2.dp, Color.White, CircleShape),
    )
}

/** The badge (duration, 直播), score and watch progress drawn over a card's cover. */
@Composable
private fun BoxScope.CardCoverOverlays(card: MediaCard) {
    if (card.badge.isNotEmpty() || card.isLive) {
        Text(
            if (card.isLive) "● 直播" else card.badge,
            style = MaterialTheme.typography.labelSmall,
            color = Color.White,
            modifier = Modifier.align(Alignment.TopEnd).padding(6.dp)
                .background(if (card.isLive) TvColors.danger else Color(0xAA000000), RoundedCornerShape(4.dp))
                .padding(horizontal = 6.dp, vertical = 2.dp),
        )
    }
    if (card.score.isNotEmpty()) {
        Text(
            card.score,
            style = MaterialTheme.typography.labelMedium,
            color = Color(0xFFFFC53D),
            modifier = Modifier.align(Alignment.BottomEnd).padding(6.dp),
        )
    }
    val progress = card.progressSec.toFloat() / card.durationSec.coerceAtLeast(1)
    if (card.progressSec > 0 && card.durationSec > 0) {
        Box(Modifier.align(Alignment.BottomStart).fillMaxWidth().height(3.dp).background(Color(0x55FFFFFF))) {
            Box(Modifier.fillMaxWidth(progress.coerceIn(0f, 1f)).height(3.dp).background(progressFillFor(card.source, LocalAccent.current)))
        }
    }
}

/** What an episode played through reads as, beside its title (#773). */
internal const val WATCHED_LABEL = "已看"

/** Pill-shaped text button; [selected] keeps the accent fill when not focused (tabs, toggles). */
@Composable
fun PillButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    selected: Boolean = false,
    leading: String? = null,
    onFocus: ((Boolean) -> Unit)? = null,
    /** An episode played through: tinted and lettered in the accent, as desktop's 选集 (#773). */
    watched: Boolean = false,
) {
    val accent = LocalAccent.current
    var focused by remember { mutableStateOf(false) }
    val labelStyle = MaterialTheme.typography.labelLarge
    TvSurface(
        onClick = onClick,
        modifier = if (watched) modifier.semantics { stateDescription = WATCHED_LABEL } else modifier,
        shape = RoundedCornerShape(50),
        container = when {
            selected -> accent.copy(alpha = 0.28f)
            watched -> accent.copy(alpha = 0.12f)
            else -> TvColors.surface
        },
        focusedContainer = TvColors.focusPillFill,
        onFocus = {
            focused = it
            onFocus?.invoke(it)
        },
    ) {
        Text(
            listOfNotNull(leading, text).joinToString(" "),
            style = if (focused) labelStyle.copy(fontWeight = FontWeight.Bold) else labelStyle,
            color = when {
                focused -> TvColors.focusPillText
                watched && !selected -> accent
                else -> TvColors.text
            },
            maxLines = 1,
            modifier = Modifier.padding(horizontal = 18.dp, vertical = 9.dp),
        )
    }
}

@Composable
fun SectionTitle(text: String, modifier: Modifier = Modifier) {
    Text(text, style = MaterialTheme.typography.titleLarge, color = TvColors.text, modifier = modifier.padding(bottom = 10.dp))
}

/** Loading / empty / error placeholder; errors may offer one action. */
@Composable
fun StatusMessage(
    text: String,
    modifier: Modifier = Modifier,
    actionLabel: String? = null,
    onAction: () -> Unit = {},
    focusAction: Boolean = false,
    secondLabel: String? = null,
    onSecond: () -> Unit = {},
) {
    val requester = remember { FocusRequester() }
    Column(modifier.fillMaxWidth().padding(32.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(16.dp)) {
        Text(text, style = MaterialTheme.typography.bodyLarge, color = TvColors.textDim)
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            if (actionLabel != null) PillButton(actionLabel, onAction, Modifier.focusRequester(requester))
            if (secondLabel != null) PillButton(secondLabel, onSecond)
        }
    }
    if (actionLabel != null && focusAction) LaunchedEffect(Unit) { runCatching { requester.requestFocus() } }
}

@Composable
fun KeyHint(keys: String, label: String, onClick: (() -> Unit)? = null) {
    if (!LocalIsTv.current) return
    if (onClick == null) {
        KeyHintLabel(keys, label)
    } else {
        TvSurface(
            onClick = onClick,
            modifier = Modifier.focusProperties { canFocus = false },
            shape = RoundedCornerShape(4.dp),
            container = Color.Transparent,
        ) { KeyHintLabel(keys, label) }
    }
}

@Composable
private fun KeyHintLabel(keys: String, label: String) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(
            keys,
            style = MaterialTheme.typography.labelSmall,
            color = TvColors.text,
            modifier = Modifier.background(TvColors.keycapBg, RoundedCornerShape(4.dp)).padding(horizontal = 6.dp, vertical = 2.dp),
        )
        Text(" $label", style = MaterialTheme.typography.labelSmall, color = TvColors.textDim)
    }
}

/**
 * A QR code drawn with ZXing; dark modules on white so phones scan it from across the room.
 */
@Composable
fun QrCode(content: String, size: Dp, modifier: Modifier = Modifier) {
    val bitmap = remember(content) {
        if (content.startsWith("data:image/")) dataImage(content) else qrBitmap(content, 480)
    }
    Box(modifier.size(size).clip(RoundedCornerShape(12.dp)).background(Color.White).padding(10.dp)) {
        if (bitmap != null) Image(bitmap, null, Modifier.fillMaxSize(), filterQuality = FilterQuality.None)
    }
}

internal fun decodeDataImageBase64(content: String): String? {
    if (!content.startsWith("data:image/")) return null
    val comma = content.indexOf(',')
    if (comma < 0) return null
    return content.substring(comma + 1).trim().replace('-', '+').replace('_', '/').takeIf { it.isNotEmpty() }
}

private fun dataImage(content: String): ImageBitmap? {
    val b64 = decodeDataImageBase64(content) ?: return null
    val bytes = runCatching { android.util.Base64.decode(b64, android.util.Base64.DEFAULT) }.getOrNull() ?: return null
    return android.graphics.BitmapFactory.decodeByteArray(bytes, 0, bytes.size)?.asImageBitmap()
}

fun qrBitmap(content: String, sizePx: Int): ImageBitmap? {
    if (content.isBlank()) return null
    val matrix = runCatching {
        QRCodeWriter().encode(
            content, BarcodeFormat.QR_CODE, sizePx, sizePx,
            mapOf(EncodeHintType.MARGIN to 0, EncodeHintType.CHARACTER_SET to "UTF-8", EncodeHintType.ERROR_CORRECTION to ErrorCorrectionLevel.M),
        )
    }.getOrNull() ?: return null
    val pixels = IntArray(matrix.width * matrix.height) { i ->
        if (matrix.get(i % matrix.width, i / matrix.width)) 0xFF000000.toInt() else 0xFFFFFFFF.toInt()
    }
    return Bitmap.createBitmap(pixels, matrix.width, matrix.height, Bitmap.Config.ARGB_8888).asImageBitmap()
}

/** Bottom scrim used behind hero text and player chrome. */
val BottomScrim = Brush.verticalGradient(listOf(Color.Transparent, Color(0xE6000000)))

fun formatTime(sec: Long): String {
    val s = sec.coerceAtLeast(0)
    val h = s / 3600
    val m = (s % 3600) / 60
    val ss = s % 60
    return if (h > 0) "%d:%02d:%02d".format(h, m, ss) else "%02d:%02d".format(m, ss)
}

/**
 * An irreversible action asked for twice (#758: 清空 YouTube 观看记录): the first tap arms it and [content]
 * shows [armedLabel]; a second within a few seconds runs [action], and otherwise it disarms.
 */
@Composable
internal fun ConfirmTwice(
    label: String,
    armedLabel: String,
    action: () -> Unit,
    content: @Composable (label: String, armed: Boolean, tap: () -> Unit) -> Unit,
) {
    var armed by remember { mutableStateOf(false) }
    LaunchedEffect(armed) {
        if (armed) {
            delay(4_000)
            armed = false
        }
    }
    content(if (armed) armedLabel else label, armed) {
        if (armed) {
            armed = false
            action()
        } else armed = true
    }
}
