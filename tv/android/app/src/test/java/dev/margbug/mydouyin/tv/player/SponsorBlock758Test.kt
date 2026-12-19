package dev.margbug.mydouyin.tv.player

import dev.margbug.mydouyin.tv.core.SkipSegment
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** #758: which SponsorBlock segments YouTube 空降助手 skips, and which it only colors. */
class SponsorBlock758Test {
    private val segments = listOf(
        SkipSegment("intro", "intro", "skip", 0.0, 30.0),
        SkipSegment("ad", "sponsor", "skip", 60.0, 90.0),
        SkipSegment("promo", "selfpromo", "skip", 120.0, 150.0),
        SkipSegment("outro", "outro", "skip", 580.0, 600.0),
        SkipSegment("hush", "sponsor", "mute", 200.0, 210.0),
        SkipSegment("best", "poi_highlight", "poi", 300.0, 300.0),
        SkipSegment("all", "exclusive_access", "full", 0.0, 0.0),
    )

    @Test fun sponsorsIntrosAndOutrosSkipAndTheRestDoNot() {
        assertEquals("intro", segments.skipAt(1_000, emptySet())?.id)
        assertEquals("ad", segments.skipAt(60_000, emptySet())?.id)
        assertEquals("outro", segments.skipAt(590_000, emptySet())?.id)
        assertNull("自我推广 is only colored", segments.skipAt(130_000, emptySet()))
        assertNull("a mute is not a skip", segments.skipAt(205_000, emptySet()))
        assertNull("between segments", segments.skipAt(100_000, emptySet()))
    }

    @Test fun aSegmentSkipsOnceAndNotInItsLastHalfSecond() {
        assertNull("done, or gone back into by 撤销", segments.skipAt(65_000, setOf("ad")))
        assertNull("too close to its end to be worth a seek", segments.skipAt(89_600, emptySet()))
        assertEquals("ad", segments.skipAt(89_400, emptySet())?.id)
    }

    @Test fun theBarColorsEveryTimedStretchOfAKnownCategory() {
        assertEquals(listOf("intro", "ad", "promo", "outro", "hush"), segments.barSpans().map { it.first.id })
        assertEquals(SponsorCategory.SPONSOR.color, segments.barSpans()[1].second)
    }
}
