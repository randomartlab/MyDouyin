package dev.margbug.mydouyin.tv.ui.phone

import android.app.Activity
import android.content.Context
import android.media.AudioManager
import android.provider.Settings
import android.view.WindowManager
import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import dev.margbug.mydouyin.tv.player.VerticalPan
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent

/** What a vertical pan at a phone player's side sets: the window's brightness, or the media volume. */
internal enum class MeterKind(val label: String) { BRIGHTNESS("亮度"), VOLUME("音量") }

/** A vertical pan from the left 40% of the stage sets brightness, from the right 40% volume; the middle sets neither. */
internal fun stageMeterAt(xFraction: Float): MeterKind? = when {
    xFraction < 0.40f -> MeterKind.BRIGHTNESS
    xFraction > 0.60f -> MeterKind.VOLUME
    else -> null
}

/**
 * The brightness and volume a phone player's side pans set, the long player's since iOS and the landscape
 * short feed's again (#1081), and the one moving now for [MeterPill]. A pan over 72% of the stage's height
 * (160 dp at least) covers the whole range, up raising it.
 */
@Stable
internal class StageMeters(private val activity: Activity?, private val audio: AudioManager?, private val minSpanPx: Float) {
    var shown by mutableStateOf<Pair<MeterKind, Float>?>(null)
        private set
    private var setBrightness = false

    fun begin(kind: MeterKind, stageHeightPx: Float): VerticalPan {
        val span = maxOf(stageHeightPx * 0.72f, minSpanPx)
        val start = when (kind) {
            MeterKind.BRIGHTNESS -> activity?.currentScreenBrightness() ?: 0.5f
            MeterKind.VOLUME -> audio?.musicVolumeFraction() ?: 0.5f
        }
        return object : VerticalPan {
            override fun move(dy: Float) {
                val next = (start - dy / span).coerceIn(0f, 1f)
                when (kind) {
                    MeterKind.BRIGHTNESS -> activity?.let {
                        it.setScreenBrightness(next.coerceAtLeast(0.01f))
                        setBrightness = true
                    }
                    MeterKind.VOLUME -> audio?.setMusicVolumeFraction(next)
                }
                shown = kind to next
            }

            override fun end() {
                shown = null
            }
        }
    }

    /** Hands the window's brightness back to the system, if a pan here took it. */
    fun restoreBrightness() {
        if (!setBrightness) return
        setBrightness = false
        activity?.setScreenBrightness(WindowManager.LayoutParams.BRIGHTNESS_OVERRIDE_NONE)
    }
}

@Composable
internal fun rememberStageMeters(): StageMeters {
    val activity = LocalActivity.current
    val context = LocalContext.current
    val minSpan = with(LocalDensity.current) { 160.dp.toPx() }
    return remember(activity, context, minSpan) {
        StageMeters(activity, context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager, minSpan)
    }
}

/** The level a side pan is setting, as "亮度 62%" to accessibility. */
@Composable
internal fun MeterPill(kind: MeterKind, value: Float, modifier: Modifier) {
    val accent = LocalAccent.current
    val percent = (value * 100).toInt()
    Row(
        modifier.background(Color(0xCC000000), CircleShape).padding(horizontal = 14.dp, vertical = 8.dp)
            .semantics { contentDescription = "${kind.label} $percent%" },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        PhoneText(if (kind == MeterKind.BRIGHTNESS) "☀" else if (value <= 0.01f) "🔇" else "🔊", style = PhoneTypography.label, color = Color.White)
        Canvas(Modifier.width(120.dp).height(4.dp)) {
            drawRoundRect(Color(0x55FFFFFF), cornerRadius = CornerRadius(size.height / 2))
            drawRoundRect(accent, size = Size(size.width * value, size.height), cornerRadius = CornerRadius(size.height / 2))
        }
        PhoneText("$percent%", style = PhoneTypography.meta, color = Color.White)
    }
}

private fun Activity.currentScreenBrightness(): Float {
    val own = window.attributes.screenBrightness
    if (own >= 0f) return own
    return runCatching { Settings.System.getInt(contentResolver, Settings.System.SCREEN_BRIGHTNESS) / 255f }.getOrDefault(0.5f)
}

internal fun Activity.setScreenBrightness(value: Float) {
    window.attributes = window.attributes.apply { screenBrightness = value }
}

private fun AudioManager.musicVolumeFraction(): Float {
    val max = getStreamMaxVolume(AudioManager.STREAM_MUSIC).coerceAtLeast(1)
    return getStreamVolume(AudioManager.STREAM_MUSIC).toFloat() / max
}

private fun AudioManager.setMusicVolumeFraction(fraction: Float) {
    val max = getStreamMaxVolume(AudioManager.STREAM_MUSIC)
    runCatching { setStreamVolume(AudioManager.STREAM_MUSIC, (fraction * max).toInt().coerceIn(0, max), 0) }
}
