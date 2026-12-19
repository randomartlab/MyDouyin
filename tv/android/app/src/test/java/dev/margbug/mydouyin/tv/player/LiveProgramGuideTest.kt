package dev.margbug.mydouyin.tv.player

import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class LiveProgramGuideTest {
    @Test
    fun channelGuideAndCoverAreAvailableDuringPlayback() {
        val live = PlaySession(
            sessionId = "live", source = Mode.of("cctv"), id = "channel",
            streamUrl = "https://example.org/live.m3u8", isLive = true,
            cover = "https://example.org/cover.jpg", description = "Today's schedule",
        )
        for (touch in listOf(false, true)) {
            val tabs = drawerTabs(live, touch)
            assertTrue(DrawerTab.INTRO in tabs)
            assertTrue(DrawerTab.INTERACT in tabs)
            assertFalse(DrawerTab.INTRO in drawerTabs(live.copy(description = ""), touch))
        }
        assertFalse(DrawerTab.INTRO in drawerTabs(live.copy(isLive = false)))
    }
}
