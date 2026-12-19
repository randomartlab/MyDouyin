package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeLeft
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.Shelf
import kotlinx.serialization.encodeToString
import org.junit.After
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** #895: opening 人人视频 crashed with `IndexOutOfBoundsException: Index: 1, Size: 1`. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class RenrenBrowse895Test {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)

    @Before fun setUp() = core.start()

    @After fun tearDown() = core.stop()

    /** 精选 page 1 as the core sends it: one banner, shelves, no flow items yet. */
    private val renrenHome = FeedPage(
        hero = MediaCard(Mode.RENREN, "banner", "人人横幅剧", aspect = Aspect.LANDSCAPE),
        shelves = listOf(
            Shelf("hot", "热播推荐", Aspect.POSTER, List(6) { MediaCard(Mode.RENREN, "r$it", "人人剧$it", aspect = Aspect.POSTER) }),
        ),
        nextCursor = "p:2",
        hasMore = true,
    )

    /** The 猜你喜欢 flow that page 1 pages into: the first cards the channel lists. */
    private val renrenFlow = FeedPage(items = List(12) { MediaCard(Mode.RENREN, "f$it", "猜你喜欢$it", aspect = Aspect.POSTER) })

    @Test
    fun renrenHomeWithASingleBannerOpensWithoutCrashing() {
        core.route = { req, _ ->
            when (req.requestUrl!!.encodedPath) {
                "/api/v1/modes/renren/channels" -> PhoneTestCore.json(
                    """{"channels":[{"id":"home","title":"精选","kind":"shelves"},{"id":"filter","title":"片库","kind":"grid"}]}""",
                )
                "/api/v1/modes/renren/feed" -> PhoneTestCore.json(
                    CoreJson.encodeToString(if (req.requestUrl!!.queryParameter("cursor").isNullOrEmpty()) renrenHome else renrenFlow),
                )
                else -> null
            }
        }
        val vm = core.readyVm(Mode.RENREN)
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        core.await { vm.feeds[vm.feedKey(Mode.RENREN, "home")]?.load is Load.Ready }

        // Page 1 has no cards, so the list pages into the flow at once and the banner grows to four.
        core.await { vm.feeds[vm.feedKey(Mode.RENREN, "home")]?.load?.valueOrNull?.items?.isNotEmpty() == true }

        compose.onAllNodesWithText("人人横幅剧").onFirst().assertIsDisplayed()
        compose.onAllNodesWithText("热播推荐").onFirst().assertIsDisplayed()

        // Off the first banner page, a refresh brings back the single-banner page 1 and the banner shrinks.
        compose.onAllNodesWithText("人人横幅剧").onFirst().performTouchInput { swipeLeft() }
        compose.onAllNodesWithText("猜你喜欢0").onFirst().assertIsDisplayed()
        val before = core.requests.size
        compose.runOnIdle { vm.refreshCurrentBrowseList() }
        core.await { core.requests.size > before && vm.feeds[vm.feedKey(Mode.RENREN, "home")]?.refreshing == false }
        compose.onAllNodesWithText("人人横幅剧").onFirst().assertExists()
    }
}
