package dev.margbug.mydouyin.tv.ui

import android.content.pm.ActivityInfo
import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.click
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithContentDescription
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTouchInput
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.ui.phone.PhoneAccountsProxyPage
import kotlinx.serialization.encodeToString
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.SocketPolicy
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
import org.robolectric.shadows.ShadowLooper

/**
 * #1080: Douyin turned to landscape on a phone starts on the picture alone, a tap brings the author and a play/pause
 * key and another puts them away, 横屏进入时自动隐藏作者信息 off keeps them up, and portrait is as it was.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "sw390dp-w844dp-h390dp-land-xhdpi")
class DouyinLandscapeInfo1080Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()

    private fun card(i: Int) = MediaCard(Mode.DOUYIN, "d$i", "抖音短片$i", author = "作者$i", aspect = Aspect.VERTICAL, isVertical = true, durationSec = 15)

    @Before fun setUp() {
        core.start()
        core.route = { req, body ->
            val url = req.requestUrl!!
            when (url.encodedPath) {
                "/api/v1/modes/douyin/channels" -> PhoneTestCore.json("""{"channels":[{"id":"recommend","title":"推荐","kind":"short_feed"}]}""")
                "/api/v1/modes/douyin/feed" -> PhoneTestCore.json(CoreJson.encodeToString(FeedPage(items = (0 until 3).map(::card))))
                "/api/v1/play" -> {
                    val id = CoreJson.decodeFromString(PlayRequest.serializer(), body).id
                    PhoneTestCore.json(CoreJson.encodeToString(PlaySession("s-$id", Mode.DOUYIN, id, streamUrl = core.server.url("/$id.mp4").toString(), durationSec = 15)))
                }
                "/api/v1/settings" -> if (req.method == "PUT") PhoneTestCore.json(body) else null
                // The first video's stream never answers, so play and pause act on the player rather than retry a
                // failed stream; the warm pool's neighbours fail at once.
                "/d0.mp4" -> MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE)
                else -> if (url.encodedPath.endsWith(".mp4")) PhoneTestCore.json("", 404) else null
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

    private fun open(hidesInfo: Boolean = true): AppViewModel {
        val vm = core.readyVm(Mode.DOUYIN).also { vms += it }
        compose.runOnIdle {
            vm.updateSettings { it.copy(danmakuEnabled = false) }
            vm.updateDouyinLandscapeHidesInfo(hidesInfo)
            compose.activity.requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_USER_PORTRAIT
        }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        core.await { vm.embeddedFeedKey == "douyin/recommend" && vm.playback.session?.id == "d0" }
        compose.waitForIdle()
        return vm
    }

    /** A tap on the picture, off the middle where the play/pause key sits, once the double-tap window has passed. */
    private fun tapPicture() {
        compose.onRoot().performTouchInput { click(Offset(width * 0.3f, height * 0.35f)) }
        compose.mainClock.advanceTimeBy(500L)
        compose.waitForIdle()
    }

    private fun playWhenReady(vm: AppViewModel) = compose.runOnIdle { vm.playback.player?.playWhenReady }

    private fun keys() = compose.onAllNodesWithContentDescription("暂停").fetchSemanticsNodes() +
        compose.onAllNodesWithContentDescription("继续播放").fetchSemanticsNodes()

    @Test fun landscapeStartsOnThePictureAndATapBringsTheAuthorAndAPlayPauseKey() {
        val vm = open()
        assertTrue(vm.cleanScreenChromeHidden)
        compose.onNodeWithText("@作者0").assertDoesNotExist()
        assertTrue("no key over the clean picture", keys().isEmpty())
        // 竖屏 and 锁定横屏 stay a tap away (#1021).
        compose.onNodeWithText("竖屏").assertExists()
        compose.onNodeWithText("锁定横屏").assertExists()

        tapPicture()
        compose.onNodeWithText("@作者0").assertExists()
        assertEquals("a tap shows the controls, it does not pause", true, playWhenReady(vm))

        compose.onNodeWithContentDescription("暂停").performClick()
        assertEquals(false, playWhenReady(vm))
        compose.onNodeWithContentDescription("继续播放").assertExists()
        compose.onNodeWithText("@作者0").assertExists()

        compose.onNodeWithContentDescription("继续播放").performClick()
        assertEquals(true, playWhenReady(vm))
        compose.onNodeWithContentDescription("暂停").assertExists()

        tapPicture()
        compose.onNodeWithText("@作者0").assertDoesNotExist()
        assertEquals(true, playWhenReady(vm))
        compose.onNodeWithText("竖屏").assertExists()

        // 竖屏 from the picture alone turns the feed upright (#1021).
        compose.onNodeWithText("竖屏").performClick()
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, compose.runOnIdle { compose.activity.requestedOrientation })
    }

    @Test fun withTheSwitchOffLandscapeKeepsTheAuthorUp() {
        val vm = open(hidesInfo = false)
        compose.onNodeWithText("@作者0").assertExists()
        compose.onNodeWithContentDescription("暂停").assertExists()
        compose.onNodeWithText("锁定横屏").assertExists()
        tapPicture()
        compose.onNodeWithText("@作者0").assertDoesNotExist()
        assertEquals(true, playWhenReady(vm))
    }

    @Test
    @Config(qualifiers = "sw390dp-w390dp-h844dp-port-xhdpi")
    fun uprightTheFeedKeepsItsAuthorAndNoKeyComesUp() {
        val vm = open()
        compose.onNodeWithText("@作者0").assertExists()
        assertTrue(keys().isEmpty())
        compose.onNodeWithText("横屏").assertExists()
        tapPicture()
        assertTrue("portrait taps are as they were", keys().isEmpty())
        assertTrue(vm.douyinLandscapeHidesInfo)
    }

    @Test fun theSwitchIsOnByDefaultAndOutlivesTheViewModel() {
        val vm = core.readyVm(Mode.DOUYIN).also { vms += it }
        assertTrue("on by default", vm.douyinLandscapeHidesInfo)
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { PhoneAccountsProxyPage(vm, {}, {}) } }
        compose.onNode(hasScrollToIndexAction()).performScrollToNode(hasText("横屏进入时自动隐藏作者信息"))
        compose.onNodeWithText("横屏进入时自动隐藏作者信息").performClick()
        core.await { !vm.douyinLandscapeHidesInfo }
        assertFalse(core.readyVm(Mode.DOUYIN).also { vms += it }.douyinLandscapeHidesInfo)
        compose.onNodeWithText("横屏进入时自动隐藏作者信息").performClick()
        core.await { vm.douyinLandscapeHidesInfo }
        assertTrue(core.readyVm(Mode.DOUYIN).also { vms += it }.douyinLandscapeHidesInfo)
    }
}
