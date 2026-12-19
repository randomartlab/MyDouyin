package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performImeAction
import androidx.compose.ui.test.performTextInput
import dev.margbug.mydouyin.tv.core.AISearchResponse
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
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

@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class PhoneSearchAiTest {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val plugin = Mode.of("filmai")

    @Before
    fun setUp() {
        core.route = { req, _ ->
            val url = req.requestUrl!!
            when (url.encodedPath) {
                "/api/v1/modes/bili/channels" -> PhoneTestCore.json("""{"channels":[{"id":"home","title":"推荐","kind":"grid"}]}""")
                "/api/v1/search/suggest" -> when (url.queryParameter("mode")) {
                    "douyin" -> PhoneTestCore.json("""{"hot":["抖热1","抖热2","抖热3","抖热4","抖热5","抖热6"]}""")
                    "bili" -> PhoneTestCore.json("""{"hot":["B热1","B热2"]}""")
                    else -> PhoneTestCore.json("""{"hot":[]}""")
                }
                "/api/v1/modes/filmai/ai_search" -> PhoneTestCore.json(
                    CoreJson.encodeToString(
                        AISearchResponse(
                            answer = "推荐两部讲时间循环的电影。",
                            items = listOf(MediaCard(plugin, "m1", "恐怖游轮"), MediaCard(plugin, "m2", "源代码")),
                        ),
                    ),
                )
                else -> null
            }
        }
        core.start()
    }

    @After fun tearDown() = core.stop()

    private fun openSearch(): AppViewModel {
        val vm = core.readyVm(Mode.BILI)
        core.setState(vm, "modes", vm.modes + ModeInfo(plugin, name = "FilmAI", label = "AI片库", isPlugin = true, capabilities = listOf("search", "ai_search")))
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        core.await { vm.channels is Load.Ready }
        compose.onAllNodesWithText("搜索").onFirst().performClick()
        compose.waitForIdle()
        return vm
    }

    @Test
    fun allScopeShowsEachPlatformsTopFiveAndSeeAllNarrowsToIt() {
        val vm = openSearch()
        core.await { compose.onAllNodes(hasText("抖音热搜")).fetchSemanticsNodes().isNotEmpty() }
        compose.onNodeWithText("抖音热搜").assertIsDisplayed()
        compose.onNodeWithText("抖热5").assertExists()
        compose.onNodeWithText("抖热6").assertDoesNotExist()
        compose.onNodeWithText("B热2").assertExists()

        compose.onAllNodesWithText("查看全部").onFirst().performClick()
        compose.waitForIdle()
        assertEquals(Mode.DOUYIN, vm.search.lockedMode)
    }

    @Test
    fun aiPluginOffersAiSearchAndShowsTheAnswerAboveItsTitles() {
        val vm = openSearch()
        compose.runOnIdle { vm.openModeSearch(plugin) }
        compose.onNodeWithText("AI 找片").performClick()
        compose.onNode(hasSetTextAction()).performTextInput("时间循环的电影")
        compose.onNode(hasSetTextAction()).performImeAction()

        core.await { vm.aiSearchUi?.load is Load.Ready }
        val ask = core.requests.single { it.first.requestUrl!!.encodedPath == "/api/v1/modes/filmai/ai_search" }.second
        assertTrue(ask, ask.contains("时间循环的电影"))
        compose.onNodeWithText("AI 找片 · AI片库").assertIsDisplayed()
        compose.onNodeWithText("推荐两部讲时间循环的电影。").assertIsDisplayed()
        compose.onNodeWithText("源代码").assertIsDisplayed()
        // An AI question is not a platform search.
        assertTrue(core.paths().none { it == "/api/v1/search" })
    }

    @Test
    fun platformsWithoutAiSearchKeepThePlainSearchBar() {
        val vm = openSearch()
        compose.runOnIdle { vm.openModeSearch(Mode.BILI) }
        compose.waitForIdle()
        compose.onNodeWithText("AI 找片").assertDoesNotExist()
    }
}
