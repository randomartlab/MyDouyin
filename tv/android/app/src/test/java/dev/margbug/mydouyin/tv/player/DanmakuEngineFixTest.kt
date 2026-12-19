package dev.margbug.mydouyin.tv.player

import dev.margbug.mydouyin.tv.core.DanmakuItem
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class DanmakuEngineFixTest {
    private fun dm(t: Double, text: String) = DanmakuItem(timeSec = t, text = text)

    @Test
    fun blockWordsDropMatchingDanmakuIgnoringCase() {
        val filter = DanmakuFilter(listOf(" 剧透 ", "SPOILER", "/第\\d+集死了/", "", "/[unclosed/"))
        assertTrue(filter.isBlocked("前方剧透预警"))
        assertTrue(filter.isBlocked("big spoiler ahead"))
        assertTrue(filter.isBlocked("男主第12集死了"))
        assertTrue(filter.isBlocked("   "))
        assertFalse(filter.isBlocked("好看"))
        assertFalse("an invalid pattern is ignored, not matched literally", filter.isBlocked("[unclosed"))

        val s = DanmakuScheduler(laneCount = 8)
        s.setBlockRules("剧透\n/abc[0-9]+/")
        assertTrue(s.isBlocked("abc12"))
        s.add(listOf(dm(1.0, "剧透：凶手是他"), dm(1.0, "前排")))
        assertEquals(listOf("前排"), s.tick(1_000).map { it.text })
        s.pushLive(dm(0.0, "别剧透"), 1_100)
        s.pushLive(dm(0.0, "主播好"), 1_100)
        assertEquals(listOf("前排", "主播好"), s.tick(1_200).map { it.text })
    }

    @Test
    fun liveRoomKeepsAtMostTheNewest512Entries() {
        val s = DanmakuScheduler(laneCount = 4)
        s.density = 1f
        s.tick(0)
        // An hour-long room, read only now and then, must not grow without bound.
        for (i in 0 until 5_000) s.pushLive(dm(0.0, "l$i"), i.toLong())
        assertEquals(DanmakuScheduler.MAX_LIVE_ENTRIES, s.entryCount)
        // Only the recent ones are still due, so the first bullets after catching up are the newest.
        val shown = s.tick(5_000).map { it.text }
        assertTrue(shown.isNotEmpty())
        assertTrue(shown.all { it.removePrefix("l").toInt() >= 4_000 })
        // Ticking keeps working after the trim and new lines still appear.
        assertTrue(s.tick(15_000).isEmpty())
        s.pushLive(dm(0.0, "最新"), 15_000)
        assertEquals(listOf("最新"), s.tick(15_010).map { it.text })
        assertEquals(DanmakuScheduler.MAX_LIVE_ENTRIES, s.entryCount)
    }

    @Test
    fun smallBackwardClockCorrectionsKeepBulletsOnScreen() {
        val s = DanmakuScheduler(laneCount = 8)
        s.add(listOf(dm(1.0, "a"), dm(2.0, "b")))
        s.tick(1_000)
        assertEquals(listOf("a", "b"), s.tick(2_200).map { it.text })
        // ExoPlayer pulls its clock back by up to ~100 ms when it resyncs audio.
        assertEquals(listOf("a", "b"), s.tick(2_080).map { it.text })
        assertEquals(listOf("a", "b"), s.tick(2_300).map { it.text })
        // A real seek back still reschedules from there.
        assertTrue(s.tick(1_500).map { it.text }.none { it == "b" })
    }

    @Test
    fun bilingualCueSplitsIntoPrimaryAndSecondaryForThePhonePill() {
        val vtt = "WEBVTT\n\n00:01.000 --> 00:03.000\n你好\nHello\n\n00:04.000 --> 00:05.000\n单语\n"
        val track = CueTrack(SubtitleParser.parse(vtt), bilingual = true)
        assertEquals(SubtitleDisplayCue("你好", "Hello"), track.displayAt(2_000, showBoth = true))
        assertEquals(SubtitleDisplayCue("你好", null), track.displayAt(2_000, showBoth = false))
        assertEquals(SubtitleDisplayCue("单语", null), track.displayAt(4_500, showBoth = true))
        assertEquals(null, track.displayAt(3_500, showBoth = true))
    }

    @Test
    fun aPausedClockFreezesTheScreen() {
        val s = DanmakuScheduler(laneCount = 8)
        s.add(listOf(dm(1.0, "a"), dm(1.2, "b")))
        val first = s.tick(1_300)
        assertEquals(first, s.tick(12_000, paused = true))
        assertTrue(s.tick(12_000).isEmpty())
    }
}
