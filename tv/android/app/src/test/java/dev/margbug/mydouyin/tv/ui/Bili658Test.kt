package dev.margbug.mydouyin.tv.ui

import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import dev.margbug.mydouyin.tv.core.FilterGroup
import dev.margbug.mydouyin.tv.core.FilterOption
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.QualityOption
import dev.margbug.mydouyin.tv.player.DrawerTab
import dev.margbug.mydouyin.tv.player.drawerTabs
import dev.margbug.mydouyin.tv.player.playbackOptionsText
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

class Bili658Test {
    @Test fun audioFollowsVideoQualityOnlyForSplitTracks() {
        val video = PlaySession("s", Mode.BILI, "BV1", streamUrl = "stream", qualities = listOf(QualityOption("80", "1080P", true)))
        assertFalse(DrawerTab.AUDIO_QUALITY in drawerTabs(video))
        val dash = video.copy(audioQualities = listOf(QualityOption("30250", "杜比全景声"), QualityOption("30280", "高音质 192K", true)))
        val tabs = drawerTabs(dash)
        assertEquals(tabs.indexOf(DrawerTab.QUALITY) + 1, tabs.indexOf(DrawerTab.AUDIO_QUALITY))
        assertTrue(playbackOptionsText(dash, 1f)!!.contains("画质 1080P · 音质 高音质 192K"))
        val request = PlayRequest(Mode.BILI, "BV1")
        assertNotEquals(prefetchKey(request), prefetchKey(request.copy(audioQuality = "30280")))
    }

    @Test fun ceilingCyclesBackToHighest() {
        var tier = ""
        for ((id, label) in listOf("" to "最高（含杜比）", "flac" to "无损（跳过杜比）", "192k" to "高音质 192K", "132k" to "标准 132K", "64k" to "流畅 64K")) {
            assertEquals(id, tier)
            assertEquals(label, biliAudioTierLabel(tier))
            tier = nextBiliAudioTier(tier)
        }
        assertEquals("", tier)
    }

    @Test fun countOnlyAppliedHiddenFiltersIncludingZero() {
        val groups = listOf("type", "order", "is_finish", "area", "year").map {
            FilterGroup(it, it, listOf(FilterOption("", "全部")))
        }
        val selected = mapOf("type" to "1", "order" to "0", "is_finish" to "0", "area" to "-1", "year" to "[2026,2027)")
        assertEquals(2, activeExtraFilterCount(groups, selected))
        assertEquals(0, activeExtraFilterCount(groups.take(2), selected))
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [26], qualifiers = "w960dp-h540dp-land-xhdpi")
class BiliCatalogUiTest {
    @get:Rule val compose = createComposeRule()

    @Test fun sortStaysVisibleAndCollapseKeepsSelections() {
        val groups = listOf(
            FilterGroup("type", "类型", listOf(FilterOption("1", "番剧"))),
            FilterGroup("order", "排序", listOf(FilterOption("3", "追番人数"), FilterOption("0", "更新时间"))),
            FilterGroup("is_finish", "状态", listOf(FilterOption("", "全部"), FilterOption("0", "连载"))),
        )
        val expanded = mutableStateOf(false)
        val filter = mutableStateOf(emptyMap<String, String>())
        compose.setContent {
            GridFilters(groups, filter.value, expanded.value, { expanded.value = !expanded.value }) { k, v ->
                filter.value = filter.value + (k to v)
            }
        }
        compose.onNodeWithText("连载").assertDoesNotExist()
        compose.onNodeWithText("更新时间").assertIsDisplayed().performClick()
        compose.onNodeWithText("筛选").performClick()
        compose.onNodeWithText("连载").assertIsDisplayed().performClick()
        compose.onNodeWithText("收起筛选").performClick()
        compose.onNodeWithText("筛选 · 1").assertIsDisplayed()
        compose.onNodeWithText("连载").assertDoesNotExist()
        assertEquals(mapOf("order" to "0", "is_finish" to "0"), filter.value)
    }
}
