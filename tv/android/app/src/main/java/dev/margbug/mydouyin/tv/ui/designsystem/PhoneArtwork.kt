package dev.margbug.mydouyin.tv.ui.designsystem

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import coil3.compose.AsyncImage
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ToastLevel
import dev.margbug.mydouyin.tv.ui.LocalImageLoader
import dev.margbug.mydouyin.tv.ui.jpegFallbackCoverUrl

/** YouTube's red, for the watch progress on a YouTube card (#758). */
val YouTubeProgressRed = Color(0xFFFF0033)

/** The fill of a card's watch-progress bar: YouTube red on a YouTube card, [default] on every other. */
fun progressFillFor(source: Mode, default: Color): Color = if (source == Mode.YOUTUBE) YouTubeProgressRed else default

/** The ten atmospheric palettes of iOS `ArtworkView.palette(for:)`: gradient start, middle, end and sheen. */
enum class ArtworkMood(val start: Color, val middle: Color, val end: Color, val sheen: Color) {
    CRIMSON_GOLD(Color(0xFF3D141C), Color(0xFF7A2430), Color(0xFF1E1216), Color(0xFFE6A15C)),
    MIDNIGHT_CYAN(Color(0xFF0C1E2C), Color(0xFF143D52), Color(0xFF09131B), Color(0xFF38D9D2)),
    OBSIDIAN_EMBER(Color(0xFF1E1818), Color(0xFF4A251B), Color(0xFF121011), Color(0xFFFF6B4A)),
    SLATE_COBALT(Color(0xFF131D30), Color(0xFF1E3A63), Color(0xFF0D1320), Color(0xFF4DA3FF)),
    FOREST_JADE(Color(0xFF0F2620), Color(0xFF1B4D3E), Color(0xFF0A1814), Color(0xFF34D399)),
    VIOLET_NOIR(Color(0xFF1D1633), Color(0xFF3A2766), Color(0xFF110E1F), Color(0xFFA78BFA)),
    WARM_OCHRE(Color(0xFF2F2214), Color(0xFF614424), Color(0xFF1B140C), Color(0xFFF5B971)),
    INK_PORCELAIN(Color(0xFF252B36), Color(0xFF3D4657), Color(0xFF171B22), Color(0xFFB8C4D9)),
    CORAL_ROSE(Color(0xFF351727), Color(0xFF732A4E), Color(0xFF1A0D14), Color(0xFFFB7299)),
    INDIGO_MIST(Color(0xFF171B36), Color(0xFF2B336B), Color(0xFF0D1021), Color(0xFF818CF8));

    companion object {
        /** The same seed (a card or author id) always picks the same mood. */
        fun of(seed: String): ArtworkMood = entries[Math.floorMod(seed.hashCode(), entries.size)]
    }
}

private fun monogramOf(text: String): String =
    text.trim().firstOrNull { !it.isWhitespace() }?.uppercaseChar()?.toString().orEmpty()

/**
 * Cover artwork matching iOS `ArtworkView`: a seeded gradient with a radial sheen and monogram
 * shows until the remote image loads, then the image fades in over it. Optional book-spine edge,
 * three badge slots and a progress bar over a bottom scrim.
 */
@Composable
fun MediaArtworkView(
    url: String,
    seed: String,
    modifier: Modifier = Modifier,
    title: String = "",
    shape: Shape = RoundedCornerShape(MyDouyinRadius.tile),
    showBookSpine: Boolean = false,
    progress: Float? = null,
    progressColor: Color = Color.White.copy(alpha = 0.92f),
    topStart: (@Composable BoxScope.() -> Unit)? = null,
    topEnd: (@Composable BoxScope.() -> Unit)? = null,
    bottomEnd: (@Composable BoxScope.() -> Unit)? = null,
) {
    val mood = remember(seed) { ArtworkMood.of(seed) }
    val loader = LocalImageLoader.current
    var activeUrl by remember(url) { mutableStateOf(url) }
    var loaded by remember(url) { mutableStateOf(false) }
    val imageAlpha by animateFloatAsState(if (loaded) 1f else 0f, tween(280), label = "artworkFade")
    Box(
        modifier
            .clip(shape)
            .background(Brush.linearGradient(listOf(mood.start, mood.middle, mood.end)))
            .drawBehind {
                drawRect(
                    Brush.radialGradient(
                        colors = listOf(mood.sheen.copy(alpha = 0.42f), Color.Transparent),
                        center = Offset(size.width * 0.82f, size.height * 0.12f),
                        radius = size.maxDimension * 0.7f,
                    ),
                )
            },
    ) {
        if (imageAlpha < 1f) {
            PhoneText(
                text = monogramOf(title),
                modifier = Modifier.align(Alignment.Center),
                style = PhoneTypography.pageTitle.copy(fontSize = 34.sp, fontWeight = FontWeight.Bold),
                color = Color.White.copy(alpha = 0.20f),
                maxLines = 1,
            )
        }
        if (activeUrl.isNotBlank() && loader != null) {
            AsyncImage(
                model = activeUrl,
                imageLoader = loader,
                contentDescription = null,
                contentScale = ContentScale.Crop,
                filterQuality = FilterQuality.Low,
                onSuccess = { loaded = true },
                onError = {
                    loaded = false
                    jpegFallbackCoverUrl(activeUrl)?.let { activeUrl = it }
                },
                modifier = Modifier.fillMaxSize().graphicsLayer { alpha = imageAlpha },
            )
        }
        if (showBookSpine) {
            Box(Modifier.align(Alignment.CenterStart).fillMaxHeight().width(4.dp).background(Color.White.copy(alpha = 0.14f)))
        }
        if (progress != null || bottomEnd != null) {
            Box(
                Modifier
                    .align(Alignment.BottomCenter)
                    .fillMaxWidth()
                    .fillMaxHeight(0.5f)
                    .background(Brush.verticalGradient(listOf(Color.Transparent, Color(0x2E000000), Color(0xAD000000)))),
            )
        }
        if (progress != null) {
            Box(
                Modifier
                    .align(Alignment.BottomStart)
                    .padding(horizontal = 6.dp, vertical = 5.dp)
                    .fillMaxWidth()
                    .height(3.dp)
                    .clip(CircleShape)
                    .background(Color.White.copy(alpha = 0.22f)),
            ) {
                Box(Modifier.fillMaxWidth(progress.coerceIn(0f, 1f)).fillMaxHeight().background(progressColor))
            }
        }
        topStart?.let { Box(Modifier.align(Alignment.TopStart).padding(6.dp), content = it) }
        topEnd?.let { Box(Modifier.align(Alignment.TopEnd).padding(6.dp), content = it) }
        bottomEnd?.let { Box(Modifier.align(Alignment.BottomEnd).padding(6.dp), content = it) }
    }
}

/** Small translucent capsule for the [MediaArtworkView] badge slots. */
@Composable
fun ArtworkBadge(text: String, modifier: Modifier = Modifier, fill: Color = Color(0xAD0F0F10)) {
    PhoneText(
        text = text,
        modifier = modifier.background(fill, RoundedCornerShape(MyDouyinRadius.badge)).padding(horizontal = 6.dp, vertical = 2.dp),
        style = PhoneTypography.badge,
        color = Color.White,
        maxLines = 1,
    )
}

/**
 * Circular avatar matching iOS `AvatarBadgeView`: a seeded gradient monogram until the image
 * loads, then a crossfade; [live] adds a pulsing accent ring.
 */
@Composable
fun AvatarBadgeView(
    name: String,
    modifier: Modifier = Modifier,
    url: String = "",
    size: Dp = 36.dp,
    live: Boolean = false,
    ringColor: Color = Color(0xFFFE2C55),
) {
    val mood = remember(name) { ArtworkMood.of(name) }
    val loader = LocalImageLoader.current
    var loaded by remember(url) { mutableStateOf(false) }
    val imageAlpha by animateFloatAsState(if (loaded) 1f else 0f, tween(240), label = "avatarFade")
    val pulse = if (live) {
        val transition = rememberInfiniteTransition(label = "liveRing")
        transition.animateFloat(0.45f, 1f, infiniteRepeatable(tween(900), RepeatMode.Reverse), label = "liveRingAlpha").value
    } else 0f
    Box(
        modifier
            .width(size)
            .height(size)
            .then(if (live) Modifier.border(2.dp, ringColor.copy(alpha = pulse), CircleShape).padding(3.dp) else Modifier)
            .clip(CircleShape)
            .background(Brush.linearGradient(listOf(mood.middle, mood.sheen))),
        contentAlignment = Alignment.Center,
    ) {
        if (imageAlpha < 1f) {
            PhoneText(
                text = monogramOf(name),
                style = PhoneTypography.label.copy(fontSize = (size.value * 0.4f).sp, fontWeight = FontWeight.SemiBold),
                color = Color.White.copy(alpha = 0.92f),
                maxLines = 1,
                textAlign = TextAlign.Center,
            )
        }
        if (url.isNotBlank() && loader != null) {
            AsyncImage(
                model = url,
                imageLoader = loader,
                contentDescription = null,
                contentScale = ContentScale.Crop,
                onSuccess = { loaded = true },
                modifier = Modifier.fillMaxSize().graphicsLayer { alpha = imageAlpha },
            )
        }
    }
}

/** Translucent frosted capsule toast for phones; warnings and errors keep a tinted capsule. */
@Composable
fun PhoneFrostedToast(message: String, level: ToastLevel, modifier: Modifier = Modifier) {
    val tokens = MyDouyinColors.current
    val (fill, ink) = when (level) {
        ToastLevel.ERROR -> tokens.danger.copy(alpha = 0.92f) to Color.White
        ToastLevel.WARN -> tokens.warning.copy(alpha = 0.92f) to Color.White
        ToastLevel.INFO -> if (tokens.isDark) Color(0xD92A2B33) to tokens.textPrimary else Color(0xE6FFFFFF) to tokens.textPrimary
    }
    PhoneText(
        text = message,
        modifier = modifier
            .border(1.dp, tokens.hairlineStrong, CircleShape)
            .background(fill, CircleShape)
            .padding(horizontal = 20.dp, vertical = 11.dp),
        style = PhoneTypography.label,
        color = ink,
        textAlign = TextAlign.Center,
    )
}

/** Light haptic cues used by the phone shell, sheets and gestures. */
class PhoneHaptics(private val feedback: HapticFeedback) {
    /** A committed tap or gesture (dock tab, dismissing a sheet, swipe-back). */
    fun tap() = feedback.performHapticFeedback(HapticFeedbackType.VirtualKey)

    /** A detent crossing, such as pull-to-refresh arming. */
    fun tick() = feedback.performHapticFeedback(HapticFeedbackType.SegmentTick)

    /** A long press opening a menu or deck. */
    fun longPress() = feedback.performHapticFeedback(HapticFeedbackType.LongPress)
}

@Composable
fun rememberPhoneHaptics(): PhoneHaptics {
    val feedback = LocalHapticFeedback.current
    return remember(feedback) { PhoneHaptics(feedback) }
}
