package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.blur
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.ui.designsystem.MediaArtworkView
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive

internal const val RADIO_STAGE_TAG = "phone_radio_stage"
internal const val RADIO_BACKDROP_TAG = "phone_radio_backdrop"

/** Cards whose stream is sound alone, as the desktop's `isAudioCard`: a station has no picture to show. */
private val AUDIO_KINDS = setOf("radio", "audio", "podcast", "music")

internal fun MediaCard?.isAudioStation(): Boolean =
    this?.extra?.get("contentKind")?.jsonPrimitive?.contentOrNull?.trim()?.lowercase() in AUDIO_KINDS

internal enum class RadioStatus(val label: String, val onAir: Boolean) {
    CONNECTING("连接中", false), BUFFERING("缓冲中", true), LIVE("直播中", true), PLAYING("播放中", true), PAUSED("已暂停", false),
}

internal data class RadioStageInfo(
    val title: String,
    /** The playing line and programme, as the desktop's `主线路 · HLS`. */
    val meta: String,
    /** Area and genres from the catalog card, as chips. */
    val tags: List<String>,
    val coverUrl: String,
    val seed: String,
    val status: RadioStatus,
)

internal fun radioStageInfo(session: PlaySession?, card: MediaCard?, coverUrl: String, isPlaying: Boolean, buffering: Boolean): RadioStageInfo {
    val title = session?.title?.ifBlank { null } ?: card?.title.orEmpty()
    val line = session?.routes?.firstOrNull { it.active }?.name?.trim().orEmpty().takeIf { it.isNotEmpty() && it != "线路" }
    val programme = session?.subtitle?.trim()?.takeIf { it.isNotEmpty() && it != title }
    val tags = card?.subtitle.orEmpty().split(" · ", "/").map { it.trim() }.filter { it.isNotEmpty() }.distinct().take(4)
    val status = when {
        session == null -> RadioStatus.CONNECTING
        buffering -> RadioStatus.BUFFERING
        !isPlaying -> RadioStatus.PAUSED
        session.isLive -> RadioStatus.LIVE
        else -> RadioStatus.PLAYING
    }
    return RadioStageInfo(
        title = title,
        meta = listOfNotNull(line ?: card?.badge?.trim()?.takeIf { it.isNotEmpty() }, programme).joinToString(" · "),
        tags = tags,
        coverUrl = coverUrl,
        seed = session?.id ?: card?.id.orEmpty(),
        status = status,
    )
}

/**
 * The stage of a radio station (#1011): a night-sky gradient lit by the mode's accent and the blurred station
 * artwork, a vignette that keeps the top and bottom bars legible, and the station card in the middle.
 */
@Composable
internal fun RadioStage(info: RadioStageInfo, accent: Color, oledPureBlack: Boolean, modifier: Modifier = Modifier) {
    BoxWithConstraints(modifier.testTag(RADIO_STAGE_TAG)) {
        RadioBackdrop(info.coverUrl, accent, oledPureBlack, Modifier.matchParentSize())
        // Portrait's 16:9 stage is short: art beside the text there; full screen stacks them like the desktop card.
        val stacked = maxHeight >= 300.dp && maxWidth >= 280.dp
        RadioCard(info, accent, stacked, Modifier.align(Alignment.Center).padding(horizontal = 20.dp, vertical = 44.dp))
    }
}

@Composable
private fun RadioBackdrop(coverUrl: String, accent: Color, oledPureBlack: Boolean, modifier: Modifier) {
    val top = if (oledPureBlack) Color.Black else lerp(Color(0xFF0B1324), accent, 0.10f)
    val bottom = if (oledPureBlack) Color(0xFF05070C) else lerp(Color(0xFF13263E), accent, 0.06f)
    Box(modifier.testTag(RADIO_BACKDROP_TAG).background(Brush.linearGradient(listOf(top, bottom)))) {
        if (!oledPureBlack && coverUrl.isNotBlank()) {
            MediaArtworkView(
                url = coverUrl, seed = coverUrl,
                modifier = Modifier.matchParentSize().blur(48.dp).alpha(0.26f), shape = RoundedCornerShape(0.dp),
            )
        }
        val glow = if (oledPureBlack) 0.16f else 0.30f
        Canvas(Modifier.matchParentSize()) {
            val reach = size.maxDimension.coerceAtLeast(1f)
            // A warm accent glow behind the card and a cool one from the far corner.
            drawRect(Brush.radialGradient(
                listOf(accent.copy(alpha = glow), accent.copy(alpha = glow * 0.35f), Color.Transparent),
                center = Offset(size.width * 0.5f, size.height * 0.46f), radius = reach * 0.55f,
            ))
            drawRect(Brush.radialGradient(
                listOf(Color(0xFF38BDF8).copy(alpha = glow * 0.45f), Color.Transparent),
                center = Offset(size.width * 0.92f, size.height * 0.95f), radius = reach * 0.5f,
            ))
            drawRect(Brush.verticalGradient(
                0f to Color.Black.copy(alpha = 0.55f), 0.28f to Color.Transparent,
                0.70f to Color.Transparent, 1f to Color.Black.copy(alpha = 0.62f),
            ))
            drawRect(Brush.radialGradient(
                0.55f to Color.Transparent, 1f to Color.Black.copy(alpha = 0.45f),
                center = center, radius = reach * 0.75f,
            ))
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RadioCard(info: RadioStageInfo, accent: Color, stacked: Boolean, modifier: Modifier) {
    val shape = RoundedCornerShape(18.dp)
    val card = modifier.widthIn(max = 440.dp)
        .background(Color(0xB80F172A), shape)
        .border(1.dp, Color(0x38A3B3C8), shape)
    val text: @Composable (TextAlign) -> Unit = { align ->
        PhoneText(info.title, style = PhoneTypography.label.copy(fontSize = if (stacked) 19.sp else 16.sp, lineHeight = 24.sp, fontWeight = FontWeight.Bold),
            color = Color.White, maxLines = 2, textAlign = align)
        if (info.meta.isNotEmpty()) PhoneText(info.meta, style = PhoneTypography.meta, color = Color(0xCCE2E8F0), maxLines = 1, textAlign = align)
    }
    val tags: @Composable () -> Unit = {
        if (info.tags.isNotEmpty()) FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp, if (stacked) Alignment.CenterHorizontally else Alignment.Start),
            verticalArrangement = Arrangement.spacedBy(6.dp)) {
            info.tags.forEach { tag ->
                PhoneText(tag, Modifier.background(Color(0x17FFFFFF), RoundedCornerShape(6.dp)).padding(horizontal = 8.dp, vertical = 3.dp),
                    style = PhoneTypography.meta.copy(fontSize = 11.sp), color = Color(0xE0E2E8F0), maxLines = 1)
            }
        }
    }
    if (stacked) {
        Column(card.padding(horizontal = 30.dp, vertical = 24.dp), horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(10.dp)) {
            StationArt(info, accent, 84.dp)
            StatusPill(info.status)
            text(TextAlign.Center)
            tags()
        }
    } else {
        Row(card.padding(14.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
            StationArt(info, accent, 68.dp)
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                StatusPill(info.status)
                text(TextAlign.Start)
                tags()
            }
        }
    }
}

/** The station's artwork in a halo that breathes while it is on air. */
@Composable
private fun StationArt(info: RadioStageInfo, accent: Color, artSize: Dp) {
    val onAir = info.status.onAir
    val pulse by rememberInfiniteTransition(label = "radioHalo").animateFloat(
        0f, 1f, infiniteRepeatable(tween(1_800, easing = LinearEasing), RepeatMode.Restart), label = "radioHaloPulse",
    )
    Box(Modifier.size(artSize + 20.dp), contentAlignment = Alignment.Center) {
        Canvas(Modifier.matchParentSize()) {
            val base = artSize.toPx() / 2f
            drawCircle(accent.copy(alpha = 0.16f), radius = base + 6.dp.toPx())
            if (onAir) drawCircle(
                accent.copy(alpha = 0.55f * (1f - pulse)), radius = base + 2.dp.toPx() + 8.dp.toPx() * pulse,
                style = Stroke(1.5.dp.toPx()),
            )
        }
        MediaArtworkView(
            url = info.coverUrl, seed = info.seed, title = info.title,
            modifier = Modifier.size(artSize).border(1.dp, accent.copy(alpha = 0.45f), RoundedCornerShape(20.dp)),
            shape = RoundedCornerShape(20.dp),
        )
    }
}

@Composable
private fun StatusPill(status: RadioStatus) {
    val dot = if (status.onAir) Color(0xFFEF4444) else Color(0xE694A3B8)
    val tint = if (status.onAir) Color(0xFFEF4444) else Color(0xFF94A3B8)
    Row(
        Modifier.background(tint.copy(alpha = 0.18f), CircleShape).border(1.dp, tint.copy(alpha = 0.42f), CircleShape)
            .padding(horizontal = 10.dp, vertical = 3.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Box(Modifier.size(7.dp).background(dot, CircleShape))
        PhoneText(status.label, style = PhoneTypography.meta.copy(fontSize = 11.5.sp, fontWeight = FontWeight.Bold), color = Color.White, maxLines = 1)
    }
}
