package dev.margbug.mydouyin.tv.player

import dev.margbug.mydouyin.tv.core.SeekFrame
import dev.margbug.mydouyin.tv.core.SeekPreview
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** #861: the B站 seek preview frame for a moment, and its box in the decoded sprite sheet. */
class SeekPreview861Test {
    // Two 2×2 sheets of 160×90 frames, B站-style times (s): 0, 5, 10, 15 | 20, 25.
    private val bili = SeekPreview(
        sheets = listOf("s0", "s1"), count = 6, cols = 2, rows = 2, width = 160, height = 90,
        timesMs = listOf(0, 5_000, 10_000, 15_000, 20_000, 25_000),
    )

    @Test
    fun timesPickTheLastFrameAtOrBefore() {
        assertEquals(SeekFrame("s0", 0, 0, 160, 90, 320), bili.frameAt(0))
        assertEquals(SeekFrame("s0", 160, 0, 160, 90, 320), bili.frameAt(9_999))
        assertEquals(SeekFrame("s0", 0, 90, 160, 90, 320), bili.frameAt(10_000))
        assertEquals(SeekFrame("s0", 160, 90, 160, 90, 320), bili.frameAt(19_000))
        assertEquals(SeekFrame("s1", 0, 0, 160, 90, 320), bili.frameAt(20_000))
        // Past the end stays on the last frame; before the start on the first.
        assertEquals(SeekFrame("s1", 160, 0, 160, 90, 320), bili.frameAt(3_600_000))
        assertEquals(SeekFrame("s0", 0, 0, 160, 90, 320), bili.frameAt(-1))
    }

    @Test
    fun intervalFramesAndMissingData() {
        val every2s = SeekPreview(sheets = listOf("a"), count = 4, cols = 2, rows = 2, width = 10, height = 20, intervalMs = 2_000)
        assertEquals(SeekFrame("a", 10, 20, 10, 20, 20), every2s.frameAt(7_000))
        assertNull(SeekPreview().frameAt(0))
        assertNull(every2s.copy(intervalMs = 0).frameAt(0))
        assertNull(bili.copy(sheets = listOf("s0")).frameAt(20_000)) // its sheet is missing
    }

    @Test
    fun cropScalesWithTheDecodedSheet() {
        val frame = SeekFrame("s", 160, 90, 160, 90, 320)
        assertEquals(SeekCrop(160, 90, 160, 90), frame.cropIn(320, 180))
        // A sheet decoded at half size: the box halves with it.
        assertEquals(SeekCrop(80, 45, 80, 45), frame.cropIn(160, 90))
        // A short last sheet cuts the box at its edge, or has no such frame.
        assertEquals(SeekCrop(160, 90, 160, 10), frame.cropIn(320, 100))
        assertNull(frame.cropIn(320, 90))
        assertNull(frame.cropIn(0, 0))
    }
}
