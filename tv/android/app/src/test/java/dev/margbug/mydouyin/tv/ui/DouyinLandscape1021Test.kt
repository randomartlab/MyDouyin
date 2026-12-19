package dev.margbug.mydouyin.tv.ui

import android.content.pm.ActivityInfo
import android.content.res.Configuration
import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.media3.common.VideoSize
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.ui.phone.PhoneAccountsProxyPage
import kotlinx.serialization.encodeToString
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * #1021: Douyin 推荐 on a phone turns to landscape with its 横屏 pill and back with 竖屏, can hold landscape
 * across videos, and with 横屏视频自动横屏播放 turns for a wide video and back for a tall one, while a shared
 * window (#969) never asks to turn.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "sw390dp-w390dp-h844dp-port-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class DouyinLandscape1021Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()

    /** The orientation the user's phone was in before the feed, which turning back restores. */
    private val original = ActivityInfo.SCREEN_ORIENTATION_USER_PORTRAIT

    /** The configuration's orientation, turned by hand as the system would after a request. */
    private var orientation by mutableStateOf(Configuration.ORIENTATION_PORTRAIT)
    private var multiWindow by mutableStateOf(false)

    private fun card(i: Int) = MediaCard(Mode.DOUYIN, "d$i", "抖音短片$i", author = "作者$i", aspect = Aspect.VERTICAL, isVertical = true, durationSec = 15)

    @Before fun setUp() {
        core.start()
        core.route = { req, body ->
            val url = req.requestUrl!!
            when (url.encodedPath) {
                "/api/v1/modes/douyin/channels" -> PhoneTestCore.json("""{"channels":[{"id":"recommend","title":"推荐","kind":"short_feed"},{"id":"hot","title":"热门","kind":"grid"}]}""")
                "/api/v1/modes/douyin/feed" -> PhoneTestCore.json(CoreJson.encodeToString(FeedPage(items = (0 until 6).map(::card))))
                "/api/v1/play" -> {
                    val id = CoreJson.decodeFromString(PlayRequest.serializer(), body).id
                    PhoneTestCore.json(CoreJson.encodeToString(PlaySession("s-$id", Mode.DOUYIN, id, streamUrl = core.server.url("/$id.mp4").toString(), durationSec = 15)))
                }
                "/api/v1/settings" -> if (req.method == "PUT") PhoneTestCore.json(body) else null
                else -> if (url.encodedPath.endsWith(".mp4")) PhoneTestCore.json("", code = 404) else null
            }
        }
    }

    @After fun tearDown() {
        compose.runOnIdle { vms.forEach { it.playback.close() } }
        core.stop()
    }

    private fun open(grid: Boolean = false, autoLandscape: Boolean = false): AppViewModel {
        val vm = core.readyVm(Mode.DOUYIN).also { vms += it }
        compose.runOnIdle {
            // Danmaku draw every frame; without them the clock idles on its own.
            vm.updateSettings { it.copy(danmakuEnabled = false) }
            vm.updateDouyinAutoLandscape(autoLandscape)
            if (grid) vm.toggleDouyinRecommendGrid()
            compose.activity.requestedOrientation = original
        }
        compose.setContent {
            val config = Configuration(LocalConfiguration.current).also { it.orientation = orientation }
            CompositionLocalProvider(LocalIsTv provides false, LocalConfiguration provides config, LocalInMultiWindow provides multiWindow) {
                AppRoot(vm)
            }
        }
        core.await { vm.feeds["douyin/recommend"]?.load is Load.Ready }
        if (!grid) core.await { vm.embeddedFeedKey == "douyin/recommend" && vm.playback.session?.id == "d0" }
        return vm
    }

    private fun requested() = compose.runOnIdle { compose.activity.requestedOrientation }

    /** The feed moves on and the new video reports its size. */
    private fun swipeTo(vm: AppViewModel, id: String, width: Int, height: Int) {
        compose.runOnIdle { vm.stepShortFeed(1) }
        core.await { vm.playback.session?.id == id }
        compose.runOnIdle { vm.playback.onVideoSize(VideoSize(width, height)) }
        compose.waitForIdle()
    }

    @Test fun theHengPingPillTurnsTheFeedToLandscapeAndShuPingTurnsItBack() {
        val vm = open()
        compose.runOnIdle { vm.playback.onVideoSize(VideoSize(1080, 1920)) }
        assertEquals(original, requested())

        compose.onNodeWithText("横屏").performClick()
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE, requested())
        compose.runOnIdle { orientation = Configuration.ORIENTATION_LANDSCAPE }
        // Landscape fills the screen: the shell's header steps aside.
        core.await { vm.cleanScreenChromeHidden }
        compose.onNodeWithText("锁定横屏").assertExists()

        compose.onNodeWithText("竖屏").performClick()
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, requested())
        compose.runOnIdle { orientation = Configuration.ORIENTATION_PORTRAIT }
        core.await { !vm.cleanScreenChromeHidden }
        compose.onNodeWithText("横屏").assertExists()
        compose.onNodeWithText("锁定横屏").assertDoesNotExist()
    }

    @Test fun aHandTurnLastsOneVideoUnlessLandscapeIsLocked() {
        val vm = open()
        compose.onNodeWithText("横屏").performClick()
        compose.runOnIdle { orientation = Configuration.ORIENTATION_LANDSCAPE }
        swipeTo(vm, "d1", 1080, 1920)
        assertEquals("as #633 left it, the next video chooses again", original, requested())

        compose.runOnIdle { orientation = Configuration.ORIENTATION_PORTRAIT }
        compose.onNodeWithText("横屏").performClick()
        compose.runOnIdle { orientation = Configuration.ORIENTATION_LANDSCAPE }
        compose.onNodeWithText("锁定横屏").performClick()
        compose.onNodeWithText("已锁定横屏").assertExists()
        swipeTo(vm, "d2", 1080, 1920)
        swipeTo(vm, "d3", 1080, 1920)
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE, requested())

        compose.onNodeWithText("竖屏").performClick()
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, requested())
        assertFalse("竖屏 lifts the lock", vm.playback.landscapeLocked)
    }

    @Test fun autoLandscapeTurnsForAWideVideoAndBackForATallOne() {
        val vm = open(autoLandscape = true)
        compose.runOnIdle { vm.playback.onVideoSize(VideoSize(1920, 1080)) }
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE, requested())
        swipeTo(vm, "d1", 1080, 1920)
        assertEquals(original, requested())
        swipeTo(vm, "d2", 1920, 1080)
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE, requested())

        // Off, a wide video keeps the feed as it is.
        compose.runOnIdle { vm.updateDouyinAutoLandscape(false) }
        assertEquals(original, requested())
        swipeTo(vm, "d3", 1920, 1080)
        assertEquals(original, requested())
    }

    @Test fun aVideoOpenedFromTheGridTurnsForItsWidthWithAutoLandscape() {
        val vm = open(grid = true, autoLandscape = true)
        compose.onNodeWithText("抖音短片3").performClick()
        core.await { vm.remote is RemoteState.ShortFeed && vm.playback.session?.id == "d3" }
        compose.runOnIdle { vm.playback.onVideoSize(VideoSize(1920, 1080)) }
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE, requested())
        compose.runOnIdle { orientation = Configuration.ORIENTATION_LANDSCAPE }
        // The header keeps its 竖屏; landscape adds the lock beside 弹.
        compose.onNodeWithText("锁定横屏").performClick()
        assertTrue(vm.playback.landscapeLocked)
        compose.onNodeWithText("竖屏").performClick()
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, requested())
        assertFalse(vm.playback.landscapeLocked)
    }

    @Test fun aSharedWindowNeverAsksToTurn() {
        multiWindow = true
        val vm = open(autoLandscape = true)
        compose.runOnIdle { vm.playback.onVideoSize(VideoSize(1920, 1080)) }
        compose.waitForIdle()
        assertEquals(original, requested())
        compose.onNodeWithText("横屏").assertDoesNotExist()
        swipeTo(vm, "d1", 1920, 1080)
        assertEquals(original, requested())
    }

    @Test fun theSwitchInSettingsOutlivesTheViewModel() {
        val vm = core.readyVm(Mode.DOUYIN).also { vms += it }
        assertFalse("off by default, as the feed stayed upright before", vm.douyinAutoLandscape)
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { PhoneAccountsProxyPage(vm, {}, {}) } }
        compose.onNode(hasScrollToIndexAction()).performScrollToNode(hasText("横屏视频自动横屏播放"))
        compose.onNodeWithText("横屏视频自动横屏播放").performClick()
        core.await { vm.douyinAutoLandscape }
        assertTrue(core.readyVm(Mode.DOUYIN).also { vms += it }.douyinAutoLandscape)
        compose.onNodeWithText("横屏视频自动横屏播放").performClick()
        core.await { !vm.douyinAutoLandscape }
        assertFalse(core.readyVm(Mode.DOUYIN).also { vms += it }.douyinAutoLandscape)
    }
}
