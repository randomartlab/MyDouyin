package dev.margbug.mydouyin.tv.player

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class DanmakuClockSmootherTest {
    private val frameNs = 8_333_333L // 120 Hz

    @Test
    fun steppedPlayerPositionBecomesMonotonicPerFrame() {
        val s = DanmakuClockSmoother()
        // The player reports its position in 40 ms steps while frames come every ~8.3 ms.
        var last = Long.MIN_VALUE
        var advancedFrames = 0
        for (frame in 0 until 240) {
            val hostNs = frame * frameNs
            val mediaMs = 1_000L + (hostNs / 1_000_000L) / 40L * 40L
            val out = s.sample(mediaMs, 1f, hostNs)
            assertTrue("frame $frame went backwards: $out < $last", out >= last)
            if (out > last) advancedFrames++
            // Never leads the player by more than the stall cap.
            assertTrue(out <= mediaMs + DanmakuClockSmoother.MAX_STALL_LEAD_MS.toLong())
            last = out
        }
        // Moves on most frames instead of only every 40 ms step (about 1 frame in 5).
        assertTrue("advanced on $advancedFrames frames", advancedFrames > 180)
    }

    @Test
    fun stalledPlayerIsLedByAtMostTheCap() {
        val s = DanmakuClockSmoother()
        s.sample(5_000, 1f, 0)
        var out = 0L
        for (frame in 1..120) out = s.sample(5_000, 1f, frame * frameNs)
        assertEquals(5_000L + DanmakuClockSmoother.MAX_STALL_LEAD_MS.toLong(), out)
    }

    @Test
    fun seeksSnapAndPauseReturnsTheRawPosition() {
        val s = DanmakuClockSmoother()
        s.sample(10_000, 1f, 0)
        s.sample(10_010, 1f, frameNs)
        assertEquals(60_000L, s.sample(60_000, 1f, 2 * frameNs))
        assertEquals(2_000L, s.sample(2_000, 1f, 3 * frameNs))
        assertEquals(2_000L, s.sample(2_000, 0f, 4 * frameNs))
    }

    @Test
    fun followsDoubleSpeed() {
        val s = DanmakuClockSmoother()
        var out = 0L
        for (frame in 0..120) {
            val hostNs = frame * frameNs
            out = s.sample(hostNs / 1_000_000L * 2, 2f, hostNs)
        }
        // One second of host time at 2x is about two seconds of media.
        assertTrue("out=$out", out in 1_900L..2_100L)
    }
}
