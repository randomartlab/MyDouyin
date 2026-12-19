package dev.margbug.mydouyin.tv.ui

import androidx.compose.ui.unit.dp
import dev.margbug.mydouyin.tv.ui.phone.shortRailMetrics
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ShortRailMetricsTest {
    @Test
    fun portraitPhoneUsesIosSizes() {
        val m = shortRailMetrics(915)
        assertEquals(32.dp, m.icon)
        assertEquals(48.dp, m.avatar)
        assertEquals(14.dp, m.spacing)
    }

    @Test
    fun shortScreensTightenSoTheRailFits() {
        val landscapePhone = shortRailMetrics(412)
        val splitWindow = shortRailMetrics(560)
        val portrait = shortRailMetrics(915)
        assertTrue(landscapePhone.icon < splitWindow.icon && splitWindow.icon < portrait.icon)
        assertTrue(landscapePhone.spacing < splitWindow.spacing && splitWindow.spacing < portrait.spacing)
        // Avatar, five items (icon + ~16 dp count + 8 dp padding) and the listen badge, with gaps.
        val m = landscapePhone
        val railHeight = m.avatar + 6.dp + (m.icon + 25.dp) * 5 + m.listen + m.spacing * 6
        // 412 dp less the time line and scrubber under the rail (~50 dp).
        assertTrue("rail $railHeight must fit a 412 dp landscape phone with chrome", railHeight < 360.dp)
    }

    @Test
    fun unknownHeightKeepsFullSize() {
        assertEquals(shortRailMetrics(915), shortRailMetrics(0))
    }
}
