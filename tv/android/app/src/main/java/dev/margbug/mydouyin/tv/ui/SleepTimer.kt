package dev.margbug.mydouyin.tv.ui

import android.app.TimePickerDialog
import android.os.SystemClock
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.phone.PhoneSleepTimerSheet
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import dev.margbug.mydouyin.tv.ui.theme.TvColors
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** Global sleep timer presets shared across Settings and in-player pickers. */
enum class SleepTimerPreset(val label: String, val durationMinutes: Int? = null) {
    OFF("关闭"),
    END_OF_EPISODE("播完本集"),
    MIN_15("15 分钟", 15),
    MIN_30("30 分钟", 30),
    MIN_45("45 分钟", 45),
    MIN_60("60 分钟", 60),
    MIN_90("90 分钟", 90),
    MIN_120("120 分钟", 120),
}

/**
 * Single source of truth for sleep-timer state so an active countdown/end-of-episode
 * target and the post-expiration prompt can never coexist.
 */
sealed interface SleepTimerState {
    data object Off : SleepTimerState
    data object EndOfEpisode : SleepTimerState
    data class Countdown(val preset: SleepTimerPreset, val remainingSeconds: Int) : SleepTimerState
    data object Expired : SleepTimerState
    data class Exiting(val seconds: Int) : SleepTimerState

    val activePreset: SleepTimerPreset
        get() = when (this) {
            Off, Expired, is Exiting -> SleepTimerPreset.OFF
            EndOfEpisode -> SleepTimerPreset.END_OF_EPISODE
            is Countdown -> preset
        }

    val remainingSecondsOrNull: Int?
        get() = (this as? Countdown)?.remainingSeconds

    val isActive: Boolean
        get() = this is EndOfEpisode || this is Countdown

    val isExpired: Boolean
        get() = this is Expired || this is Exiting
}

/**
 * Drives the sleep timer against an injectable monotonic clock so tests advance virtual time
 * deterministically without real sleeps.
 */
class SleepTimerController(
    private val scope: CoroutineScope,
    private val nowMs: () -> Long = SystemClock::elapsedRealtime,
    private val onExpired: () -> Unit,
    private val autoExit: () -> Boolean = { false },
    private val onExit: () -> Unit = {},
) {
    var state by mutableStateOf<SleepTimerState>(SleepTimerState.Off)
        private set

    private var tickerJob: Job? = null

    fun select(preset: SleepTimerPreset) {
        tickerJob?.cancel()
        tickerJob = null
        val minutes = preset.durationMinutes
        when {
            preset == SleepTimerPreset.OFF -> state = SleepTimerState.Off
            preset == SleepTimerPreset.END_OF_EPISODE -> state = SleepTimerState.EndOfEpisode
            minutes != null -> {
                countdown(minutes * 60, { SleepTimerState.Countdown(preset, it) }, ::expire)
            }
        }
    }

    /**
     * Called when the current episode or video reaches its end.
     * Returns true when the sleep timer intercepts completion to stop playback instead of auto-advancing.
     */
    fun onMediaEnded(): Boolean {
        if (state != SleepTimerState.EndOfEpisode) return false
        expire()
        return true
    }

    fun dismissExpired() {
        if (state.isExpired) clear()
    }

    private fun countdown(seconds: Int, display: (Int) -> SleepTimerState, done: () -> Unit) {
        val deadline = nowMs() + seconds * 1000L
        state = display(seconds)
        tickerJob = scope.launch {
            while (true) {
                val left = deadline - nowMs()
                if (left <= 0) break
                state = display(((left + 999) / 1000).toInt())
                delay((left - 1) % 1000 + 1)
            }
            done()
        }
    }

    fun clear() {
        tickerJob?.cancel()
        tickerJob = null
        state = SleepTimerState.Off
    }

    internal fun expire() {
        if (state.isExpired) return
        tickerJob?.cancel()
        tickerJob = null
        if (autoExit()) countdown(15, SleepTimerState::Exiting, onExit)
        else state = SleepTimerState.Expired
        onExpired()
    }
}

/** Compact label for player overlay controls and drawer tabs. */
internal fun sleepTimerButtonLabel(state: SleepTimerState): String = when (state) {
    SleepTimerState.Off, SleepTimerState.Expired, is SleepTimerState.Exiting -> "定时"
    SleepTimerState.EndOfEpisode -> "定时 · 播完本集"
    is SleepTimerState.Countdown -> "定时 · ${formatTime(state.remainingSeconds.toLong())}"
}

/** Descriptive status shown in Settings. */
internal fun sleepTimerSettingsSummary(state: SleepTimerState, settings: SleepSettings = SleepSettings()): String {
    val daily = if (settings.daily) "每天 ${settings.timeLabel}" else ""
    if (!state.isActive) return daily.ifEmpty { "已关闭" }
    val single = when (state) {
        is SleepTimerState.Countdown -> "剩余 ${formatTime(state.remainingSeconds.toLong())}"
        else -> if (settings.autoExit) "播完本集后退出" else "播完本集后暂停"
    }
    return if (settings.daily) "$single · $daily" else single
}

/** Confirmation toast shown when the user picks a preset. */
internal fun sleepTimerSelectedToast(preset: SleepTimerPreset): String = when (preset) {
    SleepTimerPreset.OFF -> "已关闭定时关闭"
    SleepTimerPreset.END_OF_EPISODE -> "已设置：播完本集后暂停"
    else -> "已设置：${preset.label}后暂停播放"
}

/** Keep the cancellation prompt visible. Release the screen only for the indefinite pause. */
internal fun shouldKeepScreenOn(state: SleepTimerState): Boolean = state != SleepTimerState.Expired

internal val SleepSettings.description: String
    get() = if (autoExit) "到点暂停播放，15 秒内可取消退出" else "到时间后自动暂停播放，屏幕将按系统设定熄灭"

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun SleepOptions(vm: AppViewModel) {
    val settings = vm.sleepSettings
    val tv = LocalIsTv.current
    var picking by remember { mutableStateOf(false) }
    @Composable
    fun Option(label: String, enabled: Boolean, toggle: () -> Unit) {
        val text = "$label · ${if (enabled) "开" else "关"}"
        if (tv) PillButton(text, toggle, selected = enabled)
        else PhoneChip(text, enabled, toggle)
    }
    Option("到点自动退出应用", settings.autoExit) {
        vm.updateSleepSettings(settings.copy(autoExit = !settings.autoExit))
    }
    FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Option("每日固定时间", settings.daily) {
            vm.updateSleepSettings(settings.copy(daily = !settings.daily))
        }
        if (tv) PillButton(settings.timeLabel, { picking = true })
        else PhoneChip(settings.timeLabel, false, { picking = true })
    }
    if (picking) {
        val context = LocalContext.current
        DisposableEffect(context) {
            // The spinner supports D-pad input on TVs without a touchscreen.
            val dialog = TimePickerDialog(
                context, if (tv) android.R.style.Theme_Holo_Dialog else 0,
                { _, hour, minute -> vm.updateSleepSettings(settings.copy(minuteOfDay = hour * 60 + minute)) },
                settings.minuteOfDay / 60, settings.minuteOfDay % 60, true,
            )
            dialog.setOnDismissListener { picking = false }
            dialog.show()
            onDispose { dialog.dismiss() }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun SleepTimerModal(vm: AppViewModel) {
    val isTv = LocalIsTv.current
    if (!isTv) return PhoneSleepTimerSheet(vm)
    val state = vm.sleepTimer.state
    val currentPreset = state.activePreset
    val requesters = remember { SleepTimerPreset.entries.associateWith { FocusRequester() } }
    val targetFocus = requesters[currentPreset] ?: requesters.getValue(SleepTimerPreset.OFF)
    val subtitle = when (state) {
        SleepTimerState.Off, SleepTimerState.Expired, is SleepTimerState.Exiting -> vm.sleepSettings.description
        SleepTimerState.EndOfEpisode -> sleepTimerSettingsSummary(state, vm.sleepSettings)
        is SleepTimerState.Countdown -> "当前剩余：${formatTime(state.remainingSeconds.toLong())}"
    }
    OverlayFrame(TvColors.scrim, vm::closeModal) {
        Column(
            Modifier
                .widthIn(min = 300.dp, max = 560.dp)
                .background(TvColors.surface, RoundedCornerShape(20.dp))
                .border(1.dp, TvColors.border, RoundedCornerShape(20.dp))
                .pointerInput(Unit) { detectTapGestures {} }
                .verticalScroll(rememberScrollState())
                .padding(if (isTv) 28.dp else 20.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Text("定时关闭", style = MaterialTheme.typography.headlineSmall, color = TvColors.text)
            Text(
                subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = if (state.isActive) LocalAccent.current else TvColors.textDim,
                textAlign = TextAlign.Center,
            )
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.CenterHorizontally),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                SleepTimerPreset.entries.forEach { preset ->
                    PillButton(
                        text = preset.label,
                        onClick = {
                            vm.selectSleepTimer(preset)
                            vm.closeModal()
                        },
                        modifier = if (isTv) Modifier.focusRequester(requesters.getValue(preset)) else Modifier,
                        selected = preset == currentPreset,
                    )
                }
            }
            SleepOptions(vm)
            PillButton("返回", vm::closeModal)
        }
    }
    if (isTv) LaunchedEffect(Unit) {
        repeat(3) {
            withFrameNanos { }
            if (runCatching { targetFocus.requestFocus() }.getOrDefault(false)) return@LaunchedEffect
        }
    }
}

/**
 * Calm, low-luminance dark overlay shown when the sleep timer expires so a sleepy viewer is not
 * blinded while playback stays paused and the display is free to turn off.
 */
@Composable
internal fun SleepExpiredOverlay(
    seconds: Int?,
    onContinue: () -> Unit,
    onExit: () -> Unit,
) {
    val isTv = LocalIsTv.current
    val continueFocus = remember { FocusRequester() }
    val exitFocus = remember { FocusRequester() }
    OverlayFrame(Color(0xF2060608), onContinue, dismissOnBackdropClick = false) {
        Column(
            Modifier
                .widthIn(min = 280.dp, max = 500.dp)
                .background(Color(0xFF141418), RoundedCornerShape(20.dp))
                .border(1.dp, Color(0x22FFFFFF), RoundedCornerShape(20.dp))
                .padding(horizontal = if (isTv) 32.dp else 24.dp, vertical = if (isTv) 28.dp else 22.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Text("定时关闭", style = MaterialTheme.typography.labelLarge, color = TvColors.textDim)
            Text(
                if (seconds != null) "将在 $seconds 秒后自动退出应用" else "定时关闭时间已到，已暂停播放",
                style = if (isTv) MaterialTheme.typography.headlineSmall else MaterialTheme.typography.titleLarge,
                color = Color(0xFFD8D8DE),
                textAlign = TextAlign.Center,
            )
            Text(
                if (seconds != null) "已暂停播放" else "屏幕将按系统设定自动熄灭",
                style = MaterialTheme.typography.bodySmall,
                color = TvColors.textFaint,
                textAlign = TextAlign.Center,
            )
            Row(
                Modifier.padding(top = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(14.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PillButton(
                    text = if (seconds != null) "取消本次退出" else "继续观看",
                    onClick = onContinue,
                    modifier = if (isTv) {
                        Modifier
                            .focusRequester(continueFocus)
                            .focusProperties {
                                up = FocusRequester.Cancel
                                down = FocusRequester.Cancel
                                left = FocusRequester.Cancel
                                right = exitFocus
                            }
                    } else {
                        Modifier
                    },
                    selected = true,
                )
                PillButton(
                    text = if (seconds != null) "立即退出" else "退出应用",
                    onClick = onExit,
                    modifier = if (isTv) {
                        Modifier
                            .focusRequester(exitFocus)
                            .focusProperties {
                                up = FocusRequester.Cancel
                                down = FocusRequester.Cancel
                                left = continueFocus
                                right = FocusRequester.Cancel
                            }
                    } else {
                        Modifier
                    },
                )
            }
        }
    }
    if (isTv) LaunchedEffect(Unit) {
        repeat(3) {
            withFrameNanos { }
            if (runCatching { continueFocus.requestFocus() }.getOrDefault(false)) return@LaunchedEffect
        }
    }
}
