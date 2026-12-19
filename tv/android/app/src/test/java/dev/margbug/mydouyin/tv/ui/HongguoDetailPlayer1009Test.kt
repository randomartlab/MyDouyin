package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import dev.margbug.mydouyin.tv.LocalPipController
import dev.margbug.mydouyin.tv.PipController
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.Detail
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.Route
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.remote.RemoteState
import kotlinx.serialization.encodeToString
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * #1009: on a phone, a Hongguo drama played from its detail page opens the same vertical player as from the tabs,
 * at the episode and start picked there, with picture-in-picture in its top bar; long videos keep the long player.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class HongguoDetailPlayer1009Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()
    private val drama = MediaCard(Mode.HONGGUO, "7001", "短剧乙", isVertical = true, totalEpisodes = 3)
    private val episodes = List(3) { Episode(index = it, id = "ep$it", title = "第${it + 1}集") }
    private val longModes = listOf(Mode.BILI, Mode.YOUTUBE, Mode.TVBOX)

    private class FakePip : PipController {
        override val supported = true
        override var inPip by mutableStateOf(false)
        override var blocked = false
        var entered = 0
        override fun enter(): Boolean {
            entered++
            inPip = true
            return true
        }
    }

    @Before fun start() {
        core.start()
        core.route = { req, body ->
            val path = req.requestUrl!!.encodedPath
            when {
                path == "/api/v1/play" -> {
                    val r = CoreJson.decodeFromString<PlayRequest>(body)
                    val session = PlaySession(
                        sessionId = "s-${r.source.id}-${r.episodeIndex}", source = r.source, id = r.id, title = "${r.id} 播放",
                        streamUrl = core.server.url("/video.mp4").toString(), isVertical = r.source == Mode.HONGGUO,
                        episodes = if (r.source == Mode.HONGGUO) episodes else emptyList(),
                        currentEpisodeIndex = r.episodeIndex, durationSec = 90,
                        resumePositionSec = if (r.episodeIndex == 1) 28 else 12,
                    )
                    PhoneTestCore.json(CoreJson.encodeToString(session))
                }
                path == "/api/v1/modes/hongguo/detail" -> PhoneTestCore.json(CoreJson.encodeToString(Detail(
                    card = drama, routes = listOf(Route("r0", episodes = episodes)), resumeEpisodeIndex = 1, resumePositionSec = 28,
                )))
                path.endsWith("/detail") -> {
                    val source = path.removePrefix("/api/v1/modes/").removeSuffix("/detail")
                    PhoneTestCore.json(CoreJson.encodeToString(Detail(
                        card = MediaCard(longModes.first { it.id == source }, "long-$source", "长视频"),
                        routes = listOf(Route("r0", episodes = listOf(Episode(0, "e0")))),
                    )))
                }
                path == "/video.mp4" -> PhoneTestCore.json("", 404)
                else -> null
            }
        }
    }

    @After fun stop() {
        compose.runOnIdle { vms.forEach { it.playback.close() } }
        core.stop()
    }

    private fun phone(pip: PipController? = null, multiWindow: Boolean = false): AppViewModel {
        val vm = core.readyVm(Mode.HONGGUO).also { vms += it }
        compose.setContent {
            CompositionLocalProvider(LocalIsTv provides false, LocalPipController provides pip, LocalInMultiWindow provides multiWindow) {
                AppRoot(vm)
            }
        }
        core.await { vm.touchRouting }
        return vm
    }

    private fun openDramaDetail(vm: AppViewModel) {
        compose.runOnIdle { vm.openDetail(drama) }
        core.await { vm.remote == RemoteState.DetailSheet && vm.detail?.load is Load.Ready }
    }

    private fun plays(): List<PlayRequest> = core.requests
        .filter { it.first.requestUrl!!.encodedPath == "/api/v1/play" }
        .map { CoreJson.decodeFromString<PlayRequest>(it.second) }

    /** Runs [tap] and waits for the vertical player on [episode]; the first play it asks for is that episode. */
    private fun playFromDetail(vm: AppViewModel, episode: Int, tap: () -> Unit) {
        val before = plays().size
        tap()
        core.await { vm.remote is RemoteState.ShortFeed && vm.playback.session?.currentEpisodeIndex == episode }
        compose.onNodeWithText("第 ${episode + 1} / 3 集").assertIsDisplayed()
        compose.onNodeWithText("详情 ›").assertIsDisplayed()
        val asked = plays()[before]
        assertEquals(episode, asked.episodeIndex)
        assertEquals("ep$episode", asked.episodeId)
    }

    private fun resume(vm: AppViewModel) = playFromDetail(vm, 1) { compose.onNodeWithText("续播 第2集").performClick() }

    private fun scrollDetailTo(node: androidx.compose.ui.test.SemanticsMatcher) =
        compose.onNode(hasScrollToIndexAction()).performScrollToNode(node)

    @Test fun resumeOpensTheShortFeedAtTheResumeEpisodeAndPosition() {
        val vm = phone()
        openDramaDetail(vm)
        resume(vm)
        core.await { vm.playback.positionMs() == 28_000L }
    }

    @Test fun restartAndAnEpisodeTileOpenTheShortFeedFromTheirStart() {
        val vm = phone()
        openDramaDetail(vm)
        scrollDetailTo(hasText("从头播放"))
        playFromDetail(vm, 0) { compose.onNodeWithText("从头播放").performClick() }
        core.await { vm.playback.session?.sessionId == "s-hongguo-0" }
        assertEquals(0L, vm.playback.positionMs())

        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.BACK)) }
        core.await { vm.remote == RemoteState.DetailSheet }
        scrollDetailTo(hasContentDescription("第3集"))
        playFromDetail(vm, 2) { compose.onNodeWithContentDescription("第3集").performClick() }
    }

    @Test fun detailFromThePlayerReturnsToTheSamePageWithoutStacking() {
        val vm = phone()
        openDramaDetail(vm)
        repeat(2) {
            resume(vm)
            compose.onNodeWithText("详情 ›").performClick()
            core.await { vm.remote == RemoteState.DetailSheet && vm.playback.session == null }
            assertEquals(1, vm.phoneNav.depth)
            core.await { vm.detail?.load is Load.Ready }
        }
        resume(vm)
        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.BACK)) }
        core.await { vm.remote == RemoteState.DetailSheet }
        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.BACK)) }
        core.await { vm.remote is RemoteState.Browse }
    }

    @Test fun theShortFeedTopBarFloatsIntoPictureInPictureAndBack() {
        val pip = FakePip()
        val vm = phone(pip)
        openDramaDetail(vm)
        resume(vm)
        compose.onNodeWithText("横屏").assertIsDisplayed()
        compose.onNodeWithContentDescription("画中画").assertIsDisplayed().performClick()
        assertEquals(1, pip.entered)
        compose.waitForIdle()
        compose.onNodeWithText("详情 ›").assertDoesNotExist()
        compose.onNodeWithContentDescription("画中画").assertDoesNotExist()
        assertTrue(vm.remote is RemoteState.ShortFeed)

        compose.runOnIdle { pip.inPip = false }
        compose.onNodeWithText("详情 ›").assertIsDisplayed()
        compose.onNodeWithContentDescription("画中画").assertIsDisplayed()
    }

    @Test fun aSharedWindowOrNoPipSupportHidesTheButton() {
        val vm = phone(FakePip(), multiWindow = true)
        openDramaDetail(vm)
        resume(vm)
        compose.onNodeWithText("全屏").assertIsDisplayed()
        compose.onNodeWithContentDescription("画中画").assertDoesNotExist()
    }

    @Test fun longVideoDetailsKeepTheLongPlayer() {
        val vm = phone()
        for (mode in longModes) {
            compose.runOnIdle { vm.openDetail(MediaCard(mode, "long-${mode.id}", "长视频")) }
            core.await { vm.remote == RemoteState.DetailSheet && vm.detail?.load is Load.Ready }
            compose.runOnIdle { vm.playFromDetail(0, resume = false) }
            core.await { vm.remote is RemoteState.LongPlayer && vm.playback.session?.source == mode }
            compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.BACK)) }
            core.await { vm.remote == RemoteState.DetailSheet }
        }
    }

    @Test fun tvKeepsPlayingHongguoFromTheDetailInTheLongPlayer() {
        val vm = core.readyVm(Mode.HONGGUO).also { vms += it }
        compose.runOnIdle { vm.openDetail(drama) }
        core.await { vm.detail?.load is Load.Ready }
        compose.runOnIdle { vm.playFromDetail(1, resume = true) }
        core.await { vm.remote is RemoteState.LongPlayer && vm.playback.session?.currentEpisodeIndex == 1 }
    }
}
