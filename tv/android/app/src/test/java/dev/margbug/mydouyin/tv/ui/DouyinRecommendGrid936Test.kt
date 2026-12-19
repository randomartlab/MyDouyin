package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasScrollToNodeAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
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
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.remote.RemoteState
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
import org.robolectric.shadows.ShadowLooper

/**
 * #936: Douyin 推荐 on a phone switches between the single-video swipe feed (default) and a grid of its
 * videos; a card plays at itself and back keeps the grid where it was; long press offers 不感兴趣.
 */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class DouyinRecommendGrid936Test {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()

    private fun card(i: Int) = MediaCard(Mode.DOUYIN, "d$i", "抖音短片$i", author = "作者$i", aspect = Aspect.VERTICAL, isVertical = true, durationSec = 15)

    private fun feedCursors() = core.requests.filter { it.first.requestUrl!!.encodedPath == "/api/v1/modes/douyin/feed" }
        .map { it.first.requestUrl!!.queryParameter("cursor").orEmpty() }

    private fun interactions() = core.requests.filter { it.first.requestUrl!!.encodedPath == "/api/v1/play/interact" }.map { it.second }

    @Before fun setUp() {
        core.start()
        core.route = { req, body ->
            val url = req.requestUrl!!
            when (url.encodedPath) {
                "/api/v1/modes/douyin/channels" -> PhoneTestCore.json("""{"channels":[{"id":"recommend","title":"推荐","kind":"short_feed"},{"id":"hot","title":"热门","kind":"grid"}]}""")
                "/api/v1/modes/douyin/feed" -> {
                    val page = if (url.queryParameter("cursor") == "p2") FeedPage(items = (12 until 18).map(::card))
                    else FeedPage(items = (0 until 12).map(::card), nextCursor = "p2", hasMore = true)
                    PhoneTestCore.json(CoreJson.encodeToString(page))
                }
                "/api/v1/play" -> {
                    val id = CoreJson.decodeFromString(PlayRequest.serializer(), body).id
                    val s = PlaySession("s-$id", Mode.DOUYIN, id, streamUrl = core.server.url("/$id.mp4").toString(), isVertical = true, durationSec = 15)
                    PhoneTestCore.json(CoreJson.encodeToString(s))
                }
                "/api/v1/play/interact" -> PhoneTestCore.json("{}")
                else -> if (url.encodedPath.endsWith(".mp4")) PhoneTestCore.json("", code = 404) else null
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

    private fun open(grid: Boolean = false): AppViewModel {
        val vm = core.readyVm(Mode.DOUYIN).also { vms += it }
        if (grid) compose.runOnIdle { vm.toggleDouyinRecommendGrid() }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        core.await { vm.feeds["douyin/recommend"]?.load is Load.Ready }
        return vm
    }

    private fun grid() = compose.onNode(hasScrollToNodeAction() and SemanticsMatcher.keyIsDefined(SemanticsProperties.VerticalScrollAxisRange))

    @Test fun swipeFeedIsTheDefaultAndTheGridChoiceOutlivesTheViewModel() {
        val vm = open()
        core.await { vm.embeddedFeedKey == "douyin/recommend" }
        assertFalse(vm.douyinRecommendGrid)

        compose.onNodeWithContentDescription("切换到多视频网格").performClick()
        core.await { vm.embeddedFeedKey == null && !vm.immersiveBrowseChrome }
        compose.onNodeWithText("抖音短片0").assertExists()
        compose.onNodeWithContentDescription("切换到单视频").assertExists()

        val next = core.readyVm(Mode.DOUYIN).also { vms += it }
        assertTrue(next.douyinRecommendGrid)
        assertTrue(next.showsDouyinRecommendGrid("recommend"))
        assertFalse("other channels are untouched", next.showsDouyinRecommendGrid("hot"))
    }

    @Test fun gridPagesRefreshesAndPlaysTheTappedVideoThenBackKeepsItsPlace() {
        val vm = open(grid = true)
        assertEquals(null, vm.embeddedFeedKey)
        grid().performScrollToNode(hasText("抖音短片11"))
        core.await { "p2" in feedCursors() }
        grid().performScrollToNode(hasText("抖音短片15"))

        compose.onNodeWithText("抖音短片15").performClick()
        core.await { vm.remote is RemoteState.ShortFeed && vm.playback.session?.id == "d15" }
        assertEquals("douyin/recommend", vm.playbackQueue?.feedKey)
        assertEquals(15, vm.playbackQueue?.index)
        assertEquals(18, vm.playbackQueue?.cards?.size)
        compose.runOnIdle { vm.stepShortFeed(1) }
        core.await { vm.playback.session?.id == "d16" }

        compose.runOnIdle { vm.onKey(KeyInput(RemoteKey.BACK)) }
        core.await { vm.remote is RemoteState.Browse }
        compose.onNodeWithText("抖音短片15").assertExists()
        compose.onNodeWithText("抖音短片0").assertDoesNotExist()

        val loads = feedCursors().size
        compose.onNodeWithContentDescription("刷新").performClick()
        core.await { feedCursors().size > loads && vm.feeds["douyin/recommend"]?.load is Load.Ready }
        assertTrue("refresh reloads the first page", "" in feedCursors().drop(loads))
    }

    @Test fun longPressNotInterestedRemovesTheCard() {
        open(grid = true)
        compose.onNodeWithText("抖音短片2").performTouchInput { longClick() }
        compose.onNodeWithText("不感兴趣").performClick()
        core.await { interactions().isNotEmpty() }
        val sent = CoreJson.parseToJsonElement(interactions().single()).toString()
        assertTrue(sent, "\"d2\"" in sent)
        compose.onNodeWithText("抖音短片2").assertDoesNotExist()
        compose.onNodeWithText("抖音短片3").assertExists()
    }
}
