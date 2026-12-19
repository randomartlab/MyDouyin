package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.KeyPhase
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.remote.ShortPhase
import kotlinx.serialization.encodeToString
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowLooper

/**
 * #935: Hongguo's 刷剧 is its own swipe channel next to 推荐's posters. On TV, a drama opened from 刷剧
 * plays full screen where ↑/↓ step dramas and → opens its episodes; one opened from 推荐 steps episodes.
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class HongguoBinge935Test {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()
    private val cards = List(3) {
        MediaCard(Mode.HONGGUO, "h$it", "短剧$it", aspect = Aspect.VERTICAL, isVertical = true, totalEpisodes = 3)
    }

    @Before fun setUp() {
        core.start()
        core.route = { req, body ->
            val path = req.requestUrl!!.encodedPath
            when {
                path == "/api/v1/play" && req.method == "POST" -> {
                    val r = CoreJson.decodeFromString(PlayRequest.serializer(), body)
                    PhoneTestCore.json(CoreJson.encodeToString(drama(r.id, r.episodeIndex)))
                }
                // The core's channel list (internal/core hongguoMode.Channels).
                path == "/api/v1/modes/hongguo/channels" -> PhoneTestCore.json(
                    """{"channels":[{"id":"recommend","title":"刷剧","kind":"short_feed"},{"id":"discover","title":"推荐","kind":"grid"},{"id":"track","title":"追剧","kind":"mine"}]}""",
                )
                path == "/api/v1/modes/hongguo/feed" -> PhoneTestCore.json(CoreJson.encodeToString(FeedPage(items = cards)))
                path.endsWith(".mp4") -> PhoneTestCore.json("", code = 404)
                else -> null
            }
        }
    }

    @After fun tearDown() {
        compose.runOnIdle { vms.forEach { it.playback.close() } }
        repeat(20) {
            ShadowLooper.idleMainLooper()
            Thread.sleep(10)
        }
        core.stop()
    }

    private fun drama(id: String, episode: Int) = PlaySession(
        sessionId = "s-$id-$episode", source = Mode.HONGGUO, id = id, title = "短剧 $id",
        streamUrl = core.server.url("/$id-$episode.mp4").toString(), isVertical = true, durationSec = 60,
        episodes = List(3) { Episode(index = it, id = "$id-ep$it", title = "第${it + 1}集") },
        currentEpisodeIndex = episode,
    )

    private fun open(isTv: Boolean): AppViewModel {
        val vm = core.readyVm(Mode.HONGGUO).also { vms += it }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides isTv) { AppRoot(vm) } }
        core.await { vm.channels.valueOrNull?.size == 3 }
        return vm
    }

    private fun playing(vm: AppViewModel) = vm.playback.session?.let { it.id to it.currentEpisodeIndex }

    @Config(sdk = [35], qualifiers = "w960dp-h540dp-land-television-xhdpi")
    @Test fun tvBingeStepsDramasAndRightOpensTheEpisodes() {
        val vm = open(isTv = true)
        assertEquals("recommend", vm.channelId)
        compose.onNodeWithText("刷剧").assertExists()
        compose.onNodeWithText("推荐").assertExists()
        core.await { vm.feeds["hongguo/recommend"]?.load is Load.Ready }

        compose.runOnIdle { vm.openCard(cards[0], cards, "hongguo/recommend") }
        core.await { vm.remote is RemoteState.ShortFeed && playing(vm) == ("h0" to 0) }
        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.DOWN)) }
        core.await { playing(vm) == ("h1" to 0) }
        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.UP)) }
        core.await { playing(vm) == ("h0" to 0) }

        compose.runOnIdle {
            vm.onKey(KeyInput(RemoteKey.RIGHT))
            vm.onKey(KeyInput(RemoteKey.RIGHT, KeyPhase.UP))
        }
        core.await { (vm.remote as? RemoteState.ShortFeed)?.phase == ShortPhase.SIDE_DRAWER }
        assertEquals(ShortDrawerTab.EPISODES, vm.shortDrawerTab)
    }

    @Config(sdk = [35], qualifiers = "w960dp-h540dp-land-television-xhdpi")
    @Test fun tvDramaFromRecommendPostersStillStepsItsEpisodes() {
        val vm = open(isTv = true)
        compose.runOnIdle { vm.openCard(cards[0], cards, "hongguo/discover") }
        core.await { vm.remote is RemoteState.ShortFeed && playing(vm) == ("h0" to 0) }
        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.DOWN)) }
        core.await { playing(vm) == ("h0" to 1) }
    }

    @Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
    @Test fun phoneSwipesBingeAndShowsRecommendAsPosters() {
        val vm = open(isTv = false)
        core.await { vm.embeddedFeedKey == "hongguo/recommend" && vm.playback.session?.id == "h0" }
        compose.onNodeWithText("刷剧").assertExists()

        val discover = checkNotNull(vm.channels.valueOrNull?.first { it.id == "discover" })
        compose.runOnIdle { vm.selectChannel(discover) }
        core.await { vm.channelId == "discover" && vm.embeddedFeedKey == null && !vm.immersiveBrowseChrome }
    }
}
