package dev.margbug.mydouyin.tv.player

import android.os.SystemClock
import android.view.InputDevice
import android.view.MotionEvent
import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performMouseInput
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.KeyPhase
import dev.margbug.mydouyin.tv.remote.LongPhase
import dev.margbug.mydouyin.tv.remote.ModalKind
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.remote.ShortPhase
import dev.margbug.mydouyin.tv.remote.UiIntent
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.LocalIsTv
import dev.margbug.mydouyin.tv.ui.SleepTimerPreset
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [28], qualifiers = "w960dp-h540dp-land-xhdpi")
class PlayerWheelTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private lateinit var vm: AppViewModel
    private var consumed: Boolean? = null

    @After fun close() {
        if (::vm.isInitialized) vm.playback.close()
    }

    private fun open(source: Mode, tv: Boolean) {
        val app = compose.activity.application
        if (app.applicationInfo.nativeLibraryDir == null) app.applicationInfo.nativeLibraryDir = app.cacheDir.absolutePath
        vm = AppViewModel(app)
        val cards = (0..4).map { MediaCard(source, "$it") }
        vm.openCard(cards[1], cards)
        vm.playback.applyOpenedState(PlaySession("s", source, "1", streamUrl = "", durationSec = 120), PlayRequest(source, "1"))
        compose.setContent {
            CompositionLocalProvider(LocalIsTv provides tv) {
                Box(Modifier.pointerInput(Unit) {
                    awaitPointerEventScope {
                        while (true) {
                            val event = awaitPointerEvent(PointerEventPass.Final)
                            if (event.type == PointerEventType.Scroll) consumed = event.changes.any { it.isConsumed }
                        }
                    }
                }) {
                    val state = vm.remote
                    when (val page = (state as? RemoteState.Modal)?.returnTo ?: state) {
                        is RemoteState.LongPlayer -> LongPlayerScreen(vm, page)
                        is RemoteState.ShortFeed -> ShortFeedScreen(vm, page)
                        else -> error("Expected player, got $page")
                    }
                }
            }
        }
    }

    private fun wheel(vertical: Float, horizontal: Float = 0f, time: Long = SystemClock.uptimeMillis()) {
        compose.runOnIdle {
            val view = compose.activity.window.decorView
            val coords = MotionEvent.PointerCoords().apply {
                x = view.width / 2f
                y = view.height / 2f
                setAxisValue(MotionEvent.AXIS_VSCROLL, vertical)
                setAxisValue(MotionEvent.AXIS_HSCROLL, horizontal)
            }
            val mouse = MotionEvent.PointerProperties().apply { id = 0; toolType = MotionEvent.TOOL_TYPE_MOUSE }
            val event = MotionEvent.obtain(time, time, MotionEvent.ACTION_SCROLL, 1, arrayOf(mouse), arrayOf(coords),
                0, 0, 1f, 1f, 0, 0, InputDevice.SOURCE_MOUSE, 0)
            try {
                consumed = null
                view.dispatchGenericMotionEvent(event)
            } finally {
                event.recycle()
            }
        }
    }

    private fun assertIndex(expected: Int) = compose.runOnIdle { assertEquals(expected, vm.playbackQueue?.index) }

    private fun directions(source: Mode, tv: Boolean) {
        open(source, tv)
        wheel(-1f)
        assertEquals(true, consumed)
        assertIndex(2)
        wheel(1f)
        assertIndex(1)
        compose.onRoot().performMouseInput { moveTo(center); scroll(1f) }
        assertIndex(2)
        compose.onRoot().performMouseInput { scroll(-1f) }
        assertIndex(1)
    }

    @Test fun touchDouyin() = directions(Mode.DOUYIN, false)
    @Test fun touchBili() = directions(Mode.BILI, false)
    @Test fun tvDouyin() = directions(Mode.DOUYIN, true)
    @Test fun tvBili() = directions(Mode.BILI, true)

    @Test fun filtersNoiseAndHorizontalScrollAndLimitsSameDirectionToOneStepPer200ms() {
        open(Mode.DOUYIN, false)
        val start = SystemClock.uptimeMillis()
        wheel(-0.04f, time = start)
        wheel(-1f, horizontal = 2f, time = start + 1)
        assertIndex(1)
        wheel(-1f, time = start + 2)
        assertIndex(2)
        compose.runOnIdle {
            val next = vm.playback.session!!.copy(sessionId = "s2", id = "2")
            vm.playback.applyOpenedState(next, PlayRequest(Mode.DOUYIN, "2"))
        }
        wheel(-1f, time = start + 40)
        wheel(-1f, time = start + 201)
        assertIndex(2)
        wheel(-1f, time = start + 202)
        assertIndex(3)
    }

    @Test fun episodesTakePriorityOverTheBiliQueue() {
        open(Mode.BILI, true)
        compose.runOnIdle {
            val session = vm.playback.session!!.copy(episodes = listOf(Episode(0), Episode(1)), currentEpisodeIndex = 0)
            vm.playback.applyOpenedState(session, PlayRequest(Mode.BILI, "1"))
        }
        wheel(1f)
        assertEquals("已经是第一集", vm.toast?.message)
        wheel(-1f)
        assertEquals(true, vm.playback.switching)
        assertIndex(1)
    }

    @Test fun touchShortSeekBlocksWheel() = checkSeek(Mode.DOUYIN, false)
    @Test fun touchLongSeekBlocksWheel() = checkSeek(Mode.BILI, false)
    @Test fun tvShortSeekBlocksWheel() = checkSeek(Mode.DOUYIN, true)

    private fun checkSeek(source: Mode, tv: Boolean) {
        open(source, tv)
        val bar = compose.onNodeWithContentDescription("播放进度")
        bar.performMouseInput { moveTo(center); press(); scroll(1f) }
        assertIndex(1)
        bar.performMouseInput { release(); scroll(1f) }
        assertIndex(2)
    }

    private fun assertWheelPassesThrough() {
        wheel(-1f)
        assertEquals(false, consumed)
        assertIndex(1)
    }

    @Test fun tvDrawerModalAndSleepOverlayKeepTheWheel() {
        open(Mode.DOUYIN, true)
        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.MENU)) }
        assertEquals(ShortPhase.ACTION_DOCK, (vm.remote as RemoteState.ShortFeed).phase)
        assertWheelPassesThrough()
        compose.runOnIdle { vm.intent(UiIntent.OpenPlaybackOptions) }
        assertEquals(ShortPhase.OPTIONS, (vm.remote as RemoteState.ShortFeed).phase)
        assertWheelPassesThrough()
        compose.runOnIdle {
            vm.intent(UiIntent.PickedFromList)
            vm.onKey(KeyInput(RemoteKey.RIGHT, KeyPhase.UP))
        }
        assertEquals(ShortPhase.SIDE_DRAWER, (vm.remote as RemoteState.ShortFeed).phase)
        assertWheelPassesThrough()
        compose.runOnIdle {
            vm.intent(UiIntent.PickedFromList)
            vm.intent(UiIntent.OpenModal(ModalKind.CONTEXT_MENU))
        }
        assertWheelPassesThrough()
        compose.runOnIdle {
            vm.intent(UiIntent.CloseModal)
            vm.sleepTimer.select(SleepTimerPreset.END_OF_EPISODE)
            vm.sleepTimer.onMediaEnded()
        }
        assertWheelPassesThrough()
        compose.runOnIdle { vm.sleepTimer.dismissExpired() }
        wheel(-1f)
        assertIndex(2)
    }

    @Test fun touchBottomDrawerAndLockBlockVideoSwitching() {
        open(Mode.BILI, false)
        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.RIGHT)) }
        assertWheelPassesThrough()
        compose.runOnIdle {
            vm.onKey(KeyInput(RemoteKey.RIGHT, KeyPhase.UP))
            vm.onKey(KeyInput(RemoteKey.MENU))
        }
        assertEquals(LongPhase.BottomDrawer, (vm.remote as RemoteState.LongPlayer).phase)
        assertWheelPassesThrough()
        compose.runOnIdle { vm.intent(UiIntent.PickedFromList) }
        compose.onNodeWithContentDescription("锁定屏幕").performClick()
        assertWheelPassesThrough()
        compose.onNodeWithContentDescription("解锁屏幕").performClick()
        wheel(-1f)
        assertIndex(2)
    }
}
