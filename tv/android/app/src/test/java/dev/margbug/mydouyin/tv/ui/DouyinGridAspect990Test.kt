package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.unit.dp
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.ui.phone.DouyinGridAspect
import dev.margbug.mydouyin.tv.ui.phone.PhoneCardStyle
import dev.margbug.mydouyin.tv.ui.phone.SHORT_CARD_COVER_TAG
import dev.margbug.mydouyin.tv.ui.phone.douyinGridColumns
import dev.margbug.mydouyin.tv.ui.phone.phoneGridColumns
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
import org.robolectric.shadows.ShadowLooper

/**
 * #990: Douyin 推荐's grid keeps its upright 3:4 cards by default; the top bar chip or 设置 switches them to
 * wide 16:9 (or 4:3), two to a row on a phone, and the choice outlives the view model.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class DouyinGridAspect990Test {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()

    private fun card(i: Int) = MediaCard(Mode.DOUYIN, "d$i", "抖音短片$i", author = "作者$i", aspect = Aspect.VERTICAL, isVertical = true, durationSec = 15)

    @Before fun setUp() {
        core.start()
        core.route = { req, _ ->
            when (req.requestUrl!!.encodedPath) {
                "/api/v1/modes/douyin/channels" -> PhoneTestCore.json("""{"channels":[{"id":"recommend","title":"推荐","kind":"short_feed"}]}""")
                "/api/v1/modes/douyin/feed" -> PhoneTestCore.json(CoreJson.encodeToString(FeedPage(items = (0 until 8).map(::card))))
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

    private fun openGrid(): AppViewModel {
        val vm = core.readyVm(Mode.DOUYIN).also { vms += it }
        compose.runOnIdle { vm.toggleDouyinRecommendGrid() }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        core.await { vm.feeds["douyin/recommend"]?.load is Load.Ready }
        compose.onNodeWithText("抖音短片0").assertExists()
        return vm
    }

    /** Width over height of each laid-out card cover (unclipped by the viewport), with its top and width. */
    private fun covers() = compose.onAllNodesWithTag(SHORT_CARD_COVER_TAG, useUnmergedTree = true).fetchSemanticsNodes().map {
        Triple(it.size.width.toFloat() / it.size.height, it.positionInRoot.y, it.size.width.toFloat())
    }

    private fun assertCovers(ratio: Float) {
        val shown = covers()
        assertTrue("covers on screen", shown.size >= 2)
        shown.forEach { (r, _, _) -> assertEquals(ratio, r, 0.03f) }
        // Two cards to a row on a phone: the first two covers share a top, each under half the width.
        assertEquals(shown[0].second, shown[1].second, 0.5f)
        val half = compose.activity.resources.displayMetrics.widthPixels / 2f
        assertTrue(shown[0].third < half && shown[1].third < half)
    }

    @Test fun portraitIsTheDefaultAndTheTopBarChipSwitchesToWideCardsThatOutliveTheViewModel() {
        val vm = openGrid()
        assertEquals(DouyinGridAspect.PORTRAIT, vm.douyinGridAspect)
        assertCovers(3f / 4f)

        compose.onNodeWithContentDescription("卡片比例 竖屏 3:4，点按切换到 横屏 16:9").performClick()
        core.await { vm.douyinGridAspect == DouyinGridAspect.WIDE }
        assertCovers(16f / 9f)
        compose.onNodeWithText("16:9").assertExists()

        assertEquals(DouyinGridAspect.WIDE, core.readyVm(Mode.DOUYIN).also { vms += it }.douyinGridAspect)

        compose.onNodeWithContentDescription("卡片比例 横屏 16:9，点按切换到 横屏 4:3").performClick()
        core.await { vm.douyinGridAspect == DouyinGridAspect.STANDARD }
        assertCovers(4f / 3f)
    }

    @Test fun settingsPicksTheCardShapeBesideTheGridSwitch() {
        val vm = openGrid()
        compose.runOnIdle { vm.showPage(Page.SETTINGS) }
        fun tapRow(text: String) {
            compose.onNode(hasScrollToIndexAction()).performScrollToNode(hasText(text))
            compose.onNodeWithText(text).performSemanticsAction(SemanticsActions.OnClick)
            compose.waitForIdle()
        }
        tapRow("平台账号与代理")
        tapRow("推荐网格卡片比例")
        compose.onNodeWithText("横屏 16:9", useUnmergedTree = true).performClick()
        core.await { vm.douyinGridAspect == DouyinGridAspect.WIDE }
        assertEquals(DouyinGridAspect.WIDE, core.readyVm(Mode.DOUYIN).also { vms += it }.douyinGridAspect)
    }

    @Test fun tabletsFitFewerWideCardsAndKeepTheUprightGridAsBefore() {
        for (width in listOf(390.dp, 560.dp)) DouyinGridAspect.entries.forEach { assertEquals(2, douyinGridColumns(it, width)) }
        for (width in listOf(700.dp, 1000.dp, 1400.dp)) {
            assertEquals(phoneGridColumns(PhoneCardStyle.SHORT_VIDEO, width), douyinGridColumns(DouyinGridAspect.PORTRAIT, width))
        }
        assertEquals(5, douyinGridColumns(DouyinGridAspect.PORTRAIT, 1000.dp))
        assertEquals(4, douyinGridColumns(DouyinGridAspect.WIDE, 1000.dp))
        assertEquals(DouyinGridAspect.PORTRAIT, DouyinGridAspect.of(null))
        assertEquals(DouyinGridAspect.PORTRAIT, DouyinGridAspect.of("bogus"))
    }
}
