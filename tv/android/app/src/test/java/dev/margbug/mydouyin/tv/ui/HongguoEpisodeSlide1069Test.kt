package dev.margbug.mydouyin.tv.ui

import android.content.Context
import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTouchInput
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.player.SHORT_SLIDE_MS
import dev.margbug.mydouyin.tv.player.SHORT_SLIDE_NEIGHBOR_TAG
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.ui.phone.EPISODE_HINT_MS
import dev.margbug.mydouyin.tv.ui.phone.EPISODE_HINT_TAG
import dev.margbug.mydouyin.tv.ui.phone.EpisodeSwitchCue
import dev.margbug.mydouyin.tv.ui.phone.PhoneSettingsScreen
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.serialization.encodeToString
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.SocketPolicy
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** #1069: a 红果 drama opened on its own slides between episodes, says 第 N 集 as one lands, and ticks unless told not to. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
class HongguoEpisodeSlide1069Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()
    private val haptics = Ticks()
    private val drama = MediaCard(Mode.HONGGUO, "1069", "切集测试剧", cover = "", isVertical = true, totalEpisodes = 3)

    /** Holds episode 2's play reply (index 1) until released, as a slow resolve. */
    @Volatile private var hold: CountDownLatch? = null

    private class Ticks : HapticFeedback {
        val types = mutableListOf<HapticFeedbackType>()
        override fun performHapticFeedback(hapticFeedbackType: HapticFeedbackType) {
            types += hapticFeedbackType
        }
        val ticks get() = types.count { it == HapticFeedbackType.SegmentTick }
    }

    @Before fun start() {
        core.start()
        core.route = { req, body ->
            when (req.requestUrl!!.encodedPath) {
                "/api/v1/play" -> {
                    val r = CoreJson.decodeFromString<PlayRequest>(body)
                    if (r.episodeIndex == 1) hold?.await(5, TimeUnit.SECONDS)
                    val session = PlaySession(
                        sessionId = "s-${r.episodeIndex}", source = r.source, id = r.id, title = drama.title,
                        streamUrl = core.server.url("/video.mp4").toString(), isVertical = true, aspectRatio = 9f / 16f,
                        episodes = List(3) { Episode(index = it, id = "ep$it", title = "第${it + 1}集") },
                        currentEpisodeIndex = r.episodeIndex,
                    )
                    PhoneTestCore.json(CoreJson.encodeToString(session))
                }
                // The stream never answers: no player error lands in the middle of a test.
                "/video.mp4" -> MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE)
                else -> null
            }
        }
    }

    @After fun stop() {
        hold?.countDown()
        compose.runOnIdle { vms.forEach { it.playback.close() } }
        core.stop()
    }

    private fun openBinge(episode: Int): AppViewModel {
        val vm = core.readyVm(Mode.HONGGUO).also { vms += it }
        compose.setContent {
            CompositionLocalProvider(LocalIsTv provides false, LocalHapticFeedback provides haptics) { AppRoot(vm) }
        }
        val card = drama.copy(episode = episode + 1)
        compose.runOnIdle { vm.openCard(card, listOf(card), null) }
        core.await { vm.remote is RemoteState.ShortFeed && vm.playback.session?.currentEpisodeIndex == episode }
        compose.runOnIdle { vm.playback.onFirstFrameRendered() }
        compose.waitForIdle()
        assertTrue(vm.swipeStepsEpisodes)
        compose.mainClock.autoAdvance = false
        return vm
    }

    private fun neighbors() = compose.onAllNodesWithTag(SHORT_SLIDE_NEIGHBOR_TAG).fetchSemanticsNodes()

    private fun rootHeight() = compose.onRoot().fetchSemanticsNode().size.height.toFloat()

    /** Holds a vertical drag of [dy] px from the middle, past the touch slop, without lifting. */
    private fun holdDrag(dy: Float) {
        compose.onRoot().performTouchInput {
            down(center)
            moveBy(Offset(0f, dy / 4))
            moveBy(Offset(0f, dy * 3 / 4))
        }
        compose.mainClock.advanceTimeByFrame()
    }

    private fun lift() {
        compose.onRoot().performTouchInput { up() }
        compose.mainClock.advanceTimeByFrame()
    }

    private fun frames(ms: Long) {
        compose.mainClock.advanceTimeBy(ms)
        compose.waitForIdle()
    }

    private fun hint() = compose.onAllNodesWithTag(EPISODE_HINT_TAG).fetchSemanticsNodes()

    @Test fun dragUpMovesTheWholePageWithTheNextEpisodeBelowInsteadOfRubberBanding() {
        val vm = openBinge(0)
        holdDrag(-300f)
        val next = neighbors().single()
        // The page follows the finger 1:1; the old rubber band moved it about 0.3 of the drag (#1069).
        assertTrue("next episode's top ${next.boundsInRoot.top} follows the finger", next.boundsInRoot.top < rootHeight() - 240f)
        compose.onNodeWithText("第 2 集").assertExists()
        assertEquals("nothing steps before the finger lifts", 0, vm.playback.session?.currentEpisodeIndex)
        assertNull(vm.episodeSwitch.hop)

        lift()
        assertEquals(1, vm.episodeSwitch.hop?.index)
        frames(SHORT_SLIDE_MS / 3L)
        assertTrue("the page slides on to episode 2", neighbors().isNotEmpty())
        assertEquals("第 2 集 lands at the top edge", 1, hint().size)
        compose.onNodeWithTag(EPISODE_HINT_TAG).assertExists()
        frames(SHORT_SLIDE_MS * 2L)
        assertTrue(neighbors().isEmpty())
        core.await { vm.playback.session?.currentEpisodeIndex == 1 }
        assertEquals(1, haptics.ticks)
        frames(EPISODE_HINT_MS + 400L)
        assertTrue("the hint fades away", hint().isEmpty())
    }

    @Test fun aSlowEpisodeSlidesInAsItsOwnLoadingPageAndGivesWayToItsFirstFrame() {
        hold = CountDownLatch(1)
        val vm = openBinge(0)
        holdDrag(-300f)
        lift()
        frames(SHORT_SLIDE_MS * 2L)
        assertTrue("still resolving", vm.playback.switching)
        compose.onNodeWithText("正在加载第 2 集").assertExists()
        assertEquals(1, hint().size)

        hold?.countDown()
        core.await { vm.playback.session?.currentEpisodeIndex == 1 && !vm.playback.switching }
        compose.onNodeWithText("正在加载第 2 集").assertExists()
        compose.runOnIdle { vm.playback.onFirstFrameRendered() }
        frames(400L)
        compose.onNodeWithText("正在加载第 2 集").assertDoesNotExist()
        assertEquals("one landing, one tick", 1, haptics.ticks)
    }

    @Test fun autoplaySlidesUpToTheNextEpisodeWithTheSameHint() {
        val vm = openBinge(0)
        compose.runOnIdle { vm.onPlaybackEnded() }
        compose.mainClock.advanceTimeByFrame()
        assertEquals(1, vm.episodeSwitch.hop?.index)
        frames(SHORT_SLIDE_MS / 3L)
        // Episode 1 leaves upward as episode 2 comes up from below: the page above is still partly on screen.
        val onScreen = neighbors().filter { it.boundsInRoot.bottom > 0f && it.boundsInRoot.top < rootHeight() }
        assertEquals(1, onScreen.size)
        assertTrue(onScreen.single().boundsInRoot.top < 0f)
        assertEquals(1, hint().size)
        frames(SHORT_SLIDE_MS * 2L)
        assertTrue(neighbors().isEmpty())
        core.await { vm.playback.session?.currentEpisodeIndex == 1 }
        assertEquals(1, haptics.ticks)
    }

    @Test fun theLastAndFirstEpisodesStillRubberBandAndStayPut() {
        val vm = openBinge(2)
        holdDrag(-300f)
        val before = neighbors().single()
        assertTrue("past the last episode the page only gives a little", before.boundsInRoot.bottom > -160f)
        lift()
        frames(SHORT_SLIDE_MS * 2L)
        assertNull(vm.episodeSwitch.hop)
        assertEquals(2, vm.playback.session?.currentEpisodeIndex)
        assertEquals("已经是最后一集", vm.toast?.message)
        assertTrue(hint().isEmpty())

        // One step back to the first episode, then past it.
        compose.runOnIdle { vm.playEpisode(0) }
        core.await { vm.playback.session?.currentEpisodeIndex == 0 }
        compose.runOnIdle { vm.playback.onFirstFrameRendered() }
        frames(EPISODE_HINT_MS + 400L)
        holdDrag(300f)
        assertTrue("before the first episode the page only gives a little", neighbors().single().boundsInRoot.top < rootHeight() + 160f)
        lift()
        frames(SHORT_SLIDE_MS * 2L)
        assertEquals(0, vm.episodeSwitch.hop?.index)
        assertEquals(0, vm.playback.session?.currentEpisodeIndex)
        assertEquals("已经是第一集", vm.toast?.message)
    }

    @Test fun switchingTheTickOffKeepsTheHintAndPersists() {
        val vm = openBinge(0)
        compose.runOnIdle { vm.episodeSwitch.updateHaptics(false) }
        val prefs = compose.activity.getSharedPreferences("browsing", Context.MODE_PRIVATE)
        assertFalse(EpisodeSwitchCue(prefs).haptics)
        holdDrag(-300f)
        lift()
        frames(SHORT_SLIDE_MS.toLong())
        assertEquals(1, hint().size)
        core.await { vm.playback.session?.currentEpisodeIndex == 1 }
        frames(EPISODE_HINT_MS + 400L)
        assertEquals(0, haptics.ticks)
    }

    @Test fun settingsTurnTheEpisodeTickOffAndOnAgain() {
        val vm = core.readyVm(Mode.HONGGUO).also { vms += it }
        assertTrue("on by default", vm.episodeSwitch.haptics)
        compose.setContent { PhoneSettingsScreen(vm) }
        val prefs = compose.activity.getSharedPreferences("browsing", Context.MODE_PRIVATE)
        for (on in listOf(false, true)) {
            compose.onNode(hasScrollToIndexAction()).performScrollToNode(hasText("切集触感反馈"))
            compose.onNodeWithText("切集触感反馈").performClick()
            core.await { vm.episodeSwitch.haptics == on }
            assertEquals(on, EpisodeSwitchCue(prefs).haptics)
        }
    }
}
