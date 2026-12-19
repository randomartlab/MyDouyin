package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isFocused
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performKeyInput
import androidx.compose.ui.test.pressKey
import androidx.compose.ui.test.requestFocus
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.FilterGroup
import dev.margbug.mydouyin.tv.core.FilterOption
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import kotlinx.serialization.encodeToString
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class HongguoTheme1052Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private lateinit var vm: AppViewModel
    private val themes = listOf("古装", "战神", "甜宠", "都市", "逆袭", "重生", "家庭", "职场", "历史", "喜剧", "玄幻", "武侠", "奇幻", "悬疑")
    private val options = listOf(FilterOption("all", "全部")) + themes.mapIndexed { i, name ->
        FilterOption("category_dim_theme:cate_${152 + i}", name)
    }
    private val all = "theme=all"
    private val suspense = "theme=category_dim_theme%3Acate_165"

    private fun open(tv: Boolean) {
        core.start()
        core.route = { request, _ ->
            val url = request.requestUrl!!
            when (url.encodedPath) {
                "/api/v1/modes/hongguo/channels" -> PhoneTestCore.json(
                    """{"channels":[{"id":"recommend","title":"刷剧","kind":"short_feed"},{"id":"discover","title":"推荐","kind":"grid"},{"id":"rank","title":"榜单","kind":"grid"}]}""",
                )
                "/api/v1/modes/hongguo/feed" -> {
                    val query = Triple(url.queryParameter("channel"), url.queryParameter("filter"), url.queryParameter("cursor"))
                    val page = when (query) {
                        Triple("discover", all, "") -> FeedPage(
                            items = listOf(MediaCard(Mode.HONGGUO, "rec", "推荐新剧")),
                            filters = listOf(FilterGroup("theme", "题材", options)),
                        )
                        Triple("discover", suspense, "") -> FeedPage(
                            items = List(15) { MediaCard(Mode.HONGGUO, "s$it", "谜案$it", badge = if (it < 5) "首行" else "悬疑剧") },
                            nextCursor = "next", hasMore = true,
                        )
                        Triple("discover", suspense, "next") -> FeedPage(items = List(5) { MediaCard(Mode.HONGGUO, "p$it", "续页$it", badge = "第二页") })
                        Triple("discover", "", "") -> FeedPage(items = listOf(MediaCard(Mode.HONGGUO, "plain", "普通推荐")))
                        else -> FeedPage()
                    }
                    PhoneTestCore.json(CoreJson.encodeToString(page))
                }
                else -> null
            }
        }
        vm = core.readyVm(Mode.HONGGUO)
        compose.setContent { CompositionLocalProvider(LocalIsTv provides tv) { AppRoot(vm) } }
        core.await { vm.feeds["hongguo/recommend"]?.load is Load.Ready }
    }

    @After fun tearDown() {
        compose.runOnIdle { vm.playback.close() }
        core.stop()
    }

    private fun requests() = core.requests.mapNotNull { (request, _) ->
        val url = request.requestUrl!!
        if (url.queryParameter("channel") == "discover") url.queryParameter("filter") to url.queryParameter("cursor") else null
    }

    private fun press(key: Key) {
        compose.onRoot().performKeyInput { pressKey(key) }
        compose.waitForIdle()
    }

    @Config(sdk = [35], qualifiers = "w960dp-h540dp-land-television-mdpi")
    @Test fun remoteBrowsesThemesPagesTheSelectedGridAndRestoresRecommendations() {
        open(tv = true)
        compose.onNodeWithText("推荐").requestFocus().assertIsFocused()
        press(Key.DirectionCenter)
        core.await { vm.feeds["hongguo/discover"]?.load is Load.Ready }
        compose.onNodeWithText("题材").assertIsDisplayed()
        compose.onNodeWithText("推荐新剧").assertIsDisplayed()
        compose.onNode(isFocused()).assert(hasText("推荐"))
        press(Key.DirectionDown)
        compose.onNodeWithText("全部").assertIsFocused().assertIsSelected()
        press(Key.DirectionRight)
        compose.onNodeWithText("古装").assertIsFocused()
        press(Key.DirectionUp)
        compose.onNodeWithText("推荐").assertIsFocused()
        press(Key.DirectionDown)
        compose.onNodeWithText("古装").assertIsFocused()
        press(Key.DirectionLeft)
        compose.onNodeWithText("全部").assertIsFocused()
        repeat(themes.size) { press(Key.DirectionRight) }
        compose.onNodeWithText("悬疑").assertIsFocused().assertIsDisplayed()
        assertEquals(listOf(all to ""), requests())

        press(Key.DirectionCenter)
        core.await { vm.feeds["hongguo/discover"]?.load?.valueOrNull?.items?.firstOrNull()?.id == "s0" }
        compose.onNodeWithText("悬疑").assertIsSelected().assertIsFocused()
        compose.onNodeWithText("谜案0").assertIsDisplayed()
        compose.onNodeWithText("推荐新剧").assertDoesNotExist()
        press(Key.DirectionDown)
        compose.onNode(isFocused() and hasText("首行")).assertIsDisplayed()
        assertEquals(listOf(all to "", suspense to ""), requests())
        press(Key.DirectionDown)
        core.await { vm.feeds["hongguo/discover"]?.load?.valueOrNull?.items?.size == 20 }
        repeat(2) { press(Key.DirectionDown) }
        compose.onNode(isFocused() and hasText("第二页")).assertIsDisplayed()
        compose.onNodeWithText("续页0").assertIsDisplayed()

        repeat(3) { press(Key.DirectionUp) }
        compose.onNode(isFocused()).assert(hasText("首行"))
        press(Key.DirectionUp)
        compose.onNode(isFocused()).assert(hasText("悬疑"))
        repeat(themes.size) { press(Key.DirectionLeft) }
        compose.onNodeWithText("全部").assertIsFocused().assertIsDisplayed()
        press(Key.DirectionCenter)
        core.await { vm.feeds["hongguo/discover"]?.load?.valueOrNull?.items?.singleOrNull()?.id == "rec" }
        compose.onNodeWithText("全部").assertIsSelected()
        compose.onNodeWithText("推荐新剧").assertIsDisplayed()
        compose.onNodeWithText("谜案0").assertDoesNotExist()
        assertEquals(listOf(all to "", suspense to "", suspense to "next", all to ""), requests())
    }

    @Config(sdk = [35], qualifiers = "w390dp-h844dp-port-mdpi")
    @Test fun phoneKeepsItsOriginalDiscoverRequestAndLayout() {
        open(tv = false)
        compose.runOnIdle { vm.selectChannel(vm.channels.valueOrNull!!.first { it.id == "discover" }) }
        core.await { vm.feeds["hongguo/discover"]?.load is Load.Ready }
        assertEquals(listOf("" to ""), requests())
        compose.onNodeWithText("题材").assertDoesNotExist()
        compose.onNodeWithText("普通推荐").assertIsDisplayed()
    }
}
