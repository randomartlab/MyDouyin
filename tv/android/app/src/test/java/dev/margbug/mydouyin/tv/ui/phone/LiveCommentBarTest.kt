package dev.margbug.mydouyin.tv.ui.phone

import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class LiveCommentBarTest {
    private fun live(source: Mode, id: String, isLive: Boolean = true) = PlaySession("s", source, id, streamUrl = "", isLive = isLive)

    @Test fun onlyDouyinRoomsTakeComments() {
        assertTrue(isDouyinLiveRoom(live(Mode.DOUYIN, "live:123456")))
        assertTrue(isDouyinLiveRoom(live(Mode.LIVE, "douyin:123456")))
        assertFalse(isDouyinLiveRoom(live(Mode.LIVE, "huya:660000")))
        assertFalse(isDouyinLiveRoom(live(Mode.TIKTOK, "live:abc")))
        assertFalse(isDouyinLiveRoom(live(Mode.DOUYIN, "7400000000000000001")))
        assertFalse(isDouyinLiveRoom(live(Mode.DOUYIN, "live:123456", isLive = false)))
    }

    @Test fun eachSentCommentSwallowsOneEcho() {
        val echoes = LiveCommentEchoes()
        echoes.add(" 主播好")
        assertFalse(echoes.consume("欢迎"))
        assertTrue(echoes.consume("主播好 "))
        assertFalse(echoes.consume("主播好"))
        repeat(10) { echoes.add("刷$it") }
        assertFalse("only the newest eight are kept", echoes.consume("刷0"))
        assertTrue(echoes.consume("刷9"))
    }
}
