package dev.margbug.mydouyin.tv.ui

import android.content.Context
import android.media.AudioManager
import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithContentDescription
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performTouchInput
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.remote.RemoteState
import kotlinx.serialization.encodeToString
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowLooper

/**
 * #1081: a 红果 drama turned to landscape on a phone sets brightness with a vertical pan on the left and volume on the
 * right, as the long player did before 0.4.4 put 红果 in the vertical player (#1009), with the level in the middle of
 * the screen; upright, the same pans still step episodes.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w844dp-h390dp-land-xhdpi")
class HongguoLandscapeMeters1081Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()
    private val drama = MediaCard(Mode.HONGGUO, "1081", "亮度音量测试剧", cover = "", isVertical = true, totalEpisodes = 3)

    @Before fun start() {
        core.start()
        core.route = { req, body ->
            when (req.requestUrl!!.encodedPath) {
                "/api/v1/play" -> {
                    val r = CoreJson.decodeFromString<PlayRequest>(body)
                    val session = PlaySession(
                        sessionId = "s-${r.episodeIndex}", source = r.source, id = r.id, title = drama.title,
                        streamUrl = core.server.url("/video.mp4").toString(), isVertical = true, aspectRatio = 9f / 16f,
                        episodes = List(3) { Episode(index = it, id = "ep$it", title = "第${it + 1}集") },
                        currentEpisodeIndex = r.episodeIndex,
                    )
                    PhoneTestCore.json(CoreJson.encodeToString(session))
                }
                // The stream fails at once: the pans need no picture, and nothing is left waiting on the server.
                "/video.mp4" -> PhoneTestCore.json("", 404)
                else -> null
            }
        }
    }

    @After fun stop() {
        compose.runOnIdle { vms.forEach { it.playback.close() } }
        repeat(20) {
            ShadowLooper.idleMainLooper()
            Thread.sleep(10)
        }
        core.stop()
    }

    private val audio get() = compose.activity.getSystemService(Context.AUDIO_SERVICE) as AudioManager
    private fun volume() = audio.getStreamVolume(AudioManager.STREAM_MUSIC)
    private fun brightness() = compose.runOnIdle { compose.activity.window.attributes.screenBrightness }

    private fun openBinge(): AppViewModel {
        val vm = core.readyVm(Mode.HONGGUO).also { vms += it }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        compose.runOnIdle { vm.openCard(drama, listOf(drama), null) }
        core.await { vm.remote is RemoteState.ShortFeed && vm.playback.session?.currentEpisodeIndex == 0 }
        compose.runOnIdle {
            vm.playback.onFirstFrameRendered()
            compose.activity.window.attributes = compose.activity.window.attributes.apply { screenBrightness = 0.3f }
            audio.setStreamVolume(AudioManager.STREAM_MUSIC, 5, 0)
        }
        compose.waitForIdle()
        assertTrue(vm.swipeStepsEpisodes)
        return vm
    }

    /** Presses at [xFraction] across, low on the stage, and drags up a third of its height without lifting. */
    private fun holdUp(xFraction: Float) {
        compose.onRoot().performTouchInput {
            down(Offset(width * xFraction, height * 0.75f))
            moveBy(Offset(0f, -height / 12f))
            moveBy(Offset(0f, -height / 4f))
        }
        compose.waitForIdle()
    }

    private fun lift() {
        compose.onRoot().performTouchInput { up() }
        compose.waitForIdle()
    }

    private fun meters() = compose.onAllNodesWithContentDescription("亮度", substring = true).fetchSemanticsNodes() +
        compose.onAllNodesWithContentDescription("音量", substring = true).fetchSemanticsNodes()

    @Test fun landscapeLeftPanSetsBrightnessAndRightPanSetsVolumeWithoutSteppingTheEpisode() {
        val vm = openBinge()

        holdUp(0.2f)
        assertTrue("brightness rose from 0.3 to ${brightness()}", brightness() > 0.3f)
        compose.onNodeWithContentDescription("亮度", substring = true).assertExists()
        lift()
        assertTrue("the level leaves with the finger", meters().isEmpty())

        holdUp(0.8f)
        assertTrue("volume rose from 5 to ${volume()}", volume() > 5)
        compose.onNodeWithContentDescription("音量", substring = true).assertExists()
        lift()
        assertTrue(meters().isEmpty())

        assertNull("neither pan steps an episode", vm.episodeSwitch.hop)
        assertEquals(0, vm.playback.session?.currentEpisodeIndex)

        // The middle still steps, as landscape did before.
        holdUp(0.5f)
        assertTrue(meters().isEmpty())
        lift()
        assertEquals(1, vm.episodeSwitch.hop?.index)

        // Leaving the player hands brightness back to the system, as the long player does.
        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.BACK)) }
        core.await { vm.remote !is RemoteState.ShortFeed }
        assertTrue("brightness ${brightness()} is the system's again", brightness() < 0f)
    }

    @Test
    @Config(qualifiers = "w390dp-h844dp-port-xhdpi")
    fun uprightTheSidePansStillStepEpisodesAndLeaveBrightnessAndVolume() {
        val vm = openBinge()
        holdUp(0.2f)
        assertTrue(meters().isEmpty())
        lift()
        assertEquals(1, vm.episodeSwitch.hop?.index)
        core.await { vm.playback.session?.currentEpisodeIndex == 1 }
        compose.runOnIdle { vm.playback.onFirstFrameRendered() }
        compose.waitForIdle()

        holdUp(0.8f)
        assertTrue(meters().isEmpty())
        lift()
        assertEquals(2, vm.episodeSwitch.hop?.index)

        assertEquals(0.3f, brightness())
        assertEquals(5, volume())
    }
}
