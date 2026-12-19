package dev.margbug.mydouyin.tv.ui

import android.content.pm.ActivityInfo
import android.content.pm.PackageManager
import android.view.InputDevice
import android.view.MotionEvent
import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.graphics.vector.PathParser
import androidx.compose.ui.graphics.vector.VectorPath
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performSemanticsAction
import dev.margbug.mydouyin.tv.MainActivity
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import kotlinx.serialization.encodeToString
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowLooper

/**
 * #898: an upright tablet squeezed Hongguo's feed beside the 240dp sidebar, the rail's 评论 glyph
 * spilled onto its label, and a tablet had no way to pick the TV interface (or a box the touch one).
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w800dp-h1280dp-port-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class TabletLayout898Test {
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
                path == "/api/v1/modes/hongguo/channels" ->
                    PhoneTestCore.json("""{"channels":[{"id":"recommend","title":"推荐","kind":"grid"},{"id":"rank","title":"榜单","kind":"grid"}]}""")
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

    /** AppRoot under the interface MainActivity would show on a touch tablet. */
    private fun hongguoFeed(): AppViewModel {
        val vm = core.readyVm(Mode.HONGGUO).also { vms += it }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides vm.interfaceMode.isTv(detected = false)) { AppRoot(vm) } }
        core.await { vm.playback.session?.id == "h0" }
        return vm
    }

    @Test
    fun anUprightTabletPlaysHongguoFullWidthWithoutTheSidebar() {
        hongguoFeed()
        compose.onNodeWithText("展开平台面板").assertDoesNotExist()
        compose.onNodeWithContentDescription("收起侧边栏").assertDoesNotExist()
        compose.onNodeWithContentDescription("评论").assertIsDisplayed()
        val tab = compose.onAllNodesWithText("推荐").onFirst().fetchSemanticsNode().boundsInRoot
        assertTrue("the channel header starts at the screen edge, not after a sidebar: $tab", tab.left < 200f)
    }

    @Test
    @Config(qualifiers = "w1024dp-h600dp-land-mdpi")
    fun aLandscapeTabletKeepsTheFoldingSidebarAndFullScreen() {
        hongguoFeed()
        compose.onNodeWithContentDescription("收起侧边栏").assertIsDisplayed()
        compose.onNodeWithContentDescription("全屏观看").performClick()
        compose.waitForIdle()
        compose.onNodeWithContentDescription("收起侧边栏").assertDoesNotExist()
        compose.onNodeWithContentDescription("退出全屏").performClick()
        compose.waitForIdle()
        compose.onNodeWithContentDescription("收起侧边栏").assertIsDisplayed()
    }

    @Test
    fun railGlyphsStayInsideTheirIconBox() {
        val glyphs = mapOf(
            "Comment" to PhoneIcons.Comment, "Heart" to PhoneIcons.Heart, "ListIcon" to PhoneIcons.ListIcon,
            "Share" to PhoneIcons.Share, "Star" to PhoneIcons.Star, "Headphones" to PhoneIcons.Headphones,
        )
        for ((name, icon) in glyphs) {
            icon.root.filterIsInstance<VectorPath>().forEach { path ->
                val b = PathParser().addPathNodes(path.pathData).toPath().getBounds()
                val inside = b.left >= 0f && b.top >= 0f && b.right <= icon.viewportWidth && b.bottom <= icon.viewportHeight
                assertTrue("$name draws outside its ${icon.viewportWidth}x${icon.viewportHeight} box: $b", inside)
            }
        }
    }

    @Test
    fun interfaceModeSwitchesBothWaysFromTouchAndTvSettingsAndPersists() {
        val vm = hongguoFeed()
        assertEquals(InterfaceMode.AUTO, vm.interfaceMode)
        assertTrue(vm.touchRouting)

        // Touch settings: 界面模式 opens a picker with all three modes.
        compose.runOnIdle { vm.showPage(Page.SETTINGS) }
        compose.onNode(hasScrollToIndexAction()).performScrollToNode(hasText("界面模式"))
        compose.onNodeWithText("界面模式").performSemanticsAction(SemanticsActions.OnClick)
        compose.waitForIdle()
        InterfaceMode.entries.forEach { compose.onNodeWithText(it.hint, useUnmergedTree = true).assertExists() }
        compose.onNodeWithText(InterfaceMode.TV.label, useUnmergedTree = true).performClick()
        core.await { vm.interfaceMode == InterfaceMode.TV }
        assertFalse("the TV interface routes like a remote", vm.touchRouting)

        // The TV settings pane offers the way back.
        val list = compose.onNode(hasScrollToIndexAction() and hasAnyDescendant(hasText("默认启动平台")))
        list.performScrollToNode(hasText("界面模式"))
        compose.onNodeWithText(InterfaceMode.TV.label).assertExists()
        compose.onNodeWithText("界面模式").performSemanticsAction(SemanticsActions.OnClick)
        core.await { vm.interfaceMode == InterfaceMode.AUTO }
        assertTrue(vm.touchRouting)

        compose.runOnIdle { vm.chooseInterfaceMode(InterfaceMode.TOUCH) }
        assertEquals(InterfaceMode.TOUCH, AppViewModel(compose.activity.application).also { vms += it }.interfaceMode)
    }

    @Test
    fun aForcedModeHoldsInMainActivityWhateverTheInput() {
        val app = compose.activity.application
        Shadows.shadowOf(app.packageManager).setSystemFeature(PackageManager.FEATURE_TOUCHSCREEN, true)
        val controller = Robolectric.buildActivity(MainActivity::class.java).setup()
        val activity = controller.get()
        val vm = MainActivity::class.java.getDeclaredMethod("getVm").apply { isAccessible = true }.invoke(activity) as AppViewModel
        fun touch() = compose.runOnIdle {
            for (action in listOf(MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP)) {
                val event = MotionEvent.obtain(0, 1, action, 50f, 50f, 0)
                event.source = InputDevice.SOURCE_TOUCHSCREEN
                activity.dispatchTouchEvent(event)
                event.recycle()
            }
        }
        try {
            compose.waitForIdle()
            assertTrue(vm.touchRouting)

            compose.runOnIdle { vm.chooseInterfaceMode(InterfaceMode.TV) }
            compose.waitForIdle()
            assertFalse(vm.touchRouting)
            assertEquals(ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE, activity.requestedOrientation)
            touch()
            compose.waitForIdle()
            assertFalse("a finger does not leave a forced TV interface", vm.touchRouting)

            compose.runOnIdle { vm.chooseInterfaceMode(InterfaceMode.TOUCH) }
            compose.waitForIdle()
            assertTrue(vm.touchRouting)
        } finally {
            compose.runOnIdle { vm.chooseInterfaceMode(InterfaceMode.AUTO) }
            controller.pause().stop().destroy()
        }
    }
}
