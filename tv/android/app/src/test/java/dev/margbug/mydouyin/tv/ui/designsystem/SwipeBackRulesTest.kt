package dev.margbug.mydouyin.tv.ui.designsystem

import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** iOS `InteractiveSwipeBack` thresholds and the fixed sheet detent cap, as ported. */
class SwipeBackRulesTest {
    @Test
    fun commitsPastThirtyPercentUnlessFlungBack() {
        assertTrue(swipeBackCommits(0.31f, 0f))
        assertTrue(swipeBackCommits(0.31f, -299f))
        assertFalse(swipeBackCommits(0.31f, -301f))
        assertFalse(swipeBackCommits(0.29f, 0f))
    }

    @Test
    fun aFastRightwardFlingCommitsFromAnywhere() {
        assertTrue(swipeBackCommits(0.05f, 651f))
        assertFalse(swipeBackCommits(0.05f, 649f))
    }

    @Test
    fun claimsOnlyAMostlySidewaysRightwardDrag() {
        assertTrue(swipeBackClaims(dx = 20f, dy = 10f, slop = 8f))
        assertFalse(swipeBackClaims(dx = 20f, dy = 18f, slop = 8f)) // not past 1.15·|dy|
        assertFalse(swipeBackClaims(dx = 6f, dy = 0f, slop = 8f)) // within the slop
        assertFalse(swipeBackClaims(dx = -20f, dy = 0f, slop = 8f)) // leftward
    }

    @Test
    fun detentHeightIsCappedOnlyWhenACapIsGiven() {
        assertEquals(620.dp, sheetDetentHeight(1000.dp, 0.75f, 620.dp))
        assertEquals(450.dp, sheetDetentHeight(600.dp, 0.75f, 620.dp))
        assertEquals(750.dp, sheetDetentHeight(1000.dp, 0.75f, Dp.Unspecified))
    }
}
