package dev.margbug.mydouyin.tv.player

import androidx.compose.runtime.MutableState
import dev.margbug.mydouyin.tv.core.TapToPause
import dev.margbug.mydouyin.tv.core.TvSettings
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.phone.doubleTapSeekDelta
import org.junit.Assert.assertEquals
import org.junit.Test

/** Sets 暂停手势 the way a saved setting would, without a round trip through the core. */
internal fun AppViewModel.pinTapToPause(mode: TapToPause) {
    @Suppress("UNCHECKED_CAST")
    val state = AppViewModel::class.java.getDeclaredField("settings\$delegate")
        .apply { isAccessible = true }.get(this) as MutableState<TvSettings>
    state.value = state.value.copy(tapToPause = mode)
}

/** #868: the phone players' taps follow 设置 › 暂停手势. */
class TapToPause868Test {
    /** Videos without likes (红果 and others); one with likes taps as Douyin's whatever the setting (#988, below). */
    @Test fun shortFeedDoubleTapPauseTapsTheControlsAndDoubleTapPauses() {
        assertEquals(StageTap.TOGGLE_CONTROLS, shortFeedTap(double = false, TapToPause.DOUBLE, live = false, canLike = false))
        assertEquals(StageTap.PLAY_PAUSE, shortFeedTap(double = true, TapToPause.DOUBLE, live = false, canLike = false))
    }

    /** #988: on a video with likes the tap pauses and the double tap likes, under 双击暂停 too. */
    @Test fun shortFeedVideoWithLikesPausesOnATapAndLikesOnADoubleTapWhateverTheSetting() {
        for (mode in TapToPause.entries) {
            assertEquals(StageTap.PLAY_PAUSE, shortFeedTap(double = false, mode, live = false, canLike = true))
            assertEquals(StageTap.LIKE, shortFeedTap(double = true, mode, live = false, canLike = true))
        }
    }

    @Test fun shortFeedSingleTapPausePausesOnATapAndLikesOrTogglesOnADoubleTap() {
        assertEquals(StageTap.PLAY_PAUSE, shortFeedTap(double = false, TapToPause.SINGLE, live = false, canLike = true))
        assertEquals(StageTap.LIKE, shortFeedTap(double = true, TapToPause.SINGLE, live = false, canLike = true))
        // 红果 and others without likes: the double tap is the controls' tap.
        assertEquals(StageTap.TOGGLE_CONTROLS, shortFeedTap(double = true, TapToPause.SINGLE, live = false, canLike = false))
    }

    @Test fun shortFeedLiveNeverPauses() {
        for (mode in TapToPause.entries) {
            assertEquals(StageTap.TOGGLE_CONTROLS, shortFeedTap(double = false, mode, live = true, canLike = false))
            assertEquals(StageTap.LIKE, shortFeedTap(double = true, mode, live = true, canLike = false))
        }
    }

    @Test fun longPlayerDoubleTapPauseTapsTheControlsPausesInTheMiddleAndSeeksAtTheSides() {
        val middle = doubleTapSeekDelta(0.5f)
        assertEquals(StageTap.TOGGLE_CONTROLS, longStageTap(double = false, TapToPause.DOUBLE, middle))
        assertEquals(StageTap.PLAY_PAUSE, longStageTap(double = true, TapToPause.DOUBLE, middle))
        for (side in listOf(doubleTapSeekDelta(0.1f), doubleTapSeekDelta(0.9f))) {
            assertEquals(StageTap.TOGGLE_CONTROLS, longStageTap(double = false, TapToPause.DOUBLE, side))
            assertEquals(StageTap.SEEK, longStageTap(double = true, TapToPause.DOUBLE, side))
        }
        // Live cannot seek (delta 0): a double tap anywhere pauses.
        assertEquals(StageTap.PLAY_PAUSE, longStageTap(double = true, TapToPause.DOUBLE, seekDelta = 0))
    }

    @Test fun longPlayerSingleTapPausePausesAtOnceInTheMiddleAndSeeksAtTheSides() {
        val middle = doubleTapSeekDelta(0.5f)
        assertEquals(StageTap.PLAY_PAUSE, longStageTap(double = false, TapToPause.SINGLE, middle))
        assertEquals("no double tap to wait for, so the tap pauses at once", StageTap.NONE, longStageTap(double = true, TapToPause.SINGLE, middle))
        val side = doubleTapSeekDelta(0.9f)
        assertEquals(StageTap.PLAY_PAUSE, longStageTap(double = false, TapToPause.SINGLE, side))
        assertEquals(StageTap.SEEK, longStageTap(double = true, TapToPause.SINGLE, side))
    }
}
