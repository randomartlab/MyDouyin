package dev.margbug.mydouyin.tv.player

import dev.margbug.mydouyin.tv.core.CoreRuntime
import dev.margbug.mydouyin.tv.core.NativeCrash
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment

@RunWith(RobolectricTestRunner::class)
class PlaybackDiagnosticsTest {

    /** #864: the refused live comment's log line was gone from 诊断信息 once the core logged a few more lines. */
    @Test
    fun aRefusedCommentStaysInTheReportBehindLaterCoreLogs() = runBlocking {
        val context = RuntimeEnvironment.getApplication()
        val later = (1..20).map { "2026/12/17 12:00:%02d dy: feed page loaded".format(it) }
        CoreRuntime.dataDir(context).resolve(NativeCrash.STDERR_LOG).writeText(
            (listOf("2026/12/17 11:59:59 dy: live comment unconfirmed: room/chat HTTP 403") + later).joinToString("\n"),
        )

        val summary = PlaybackDiagnostics { null }.nativeSummary(context)

        assertTrue(summary, "dy: live comment unconfirmed: room/chat HTTP 403" in summary)
        assertTrue(summary, "12:00:20 dy: feed page loaded" in summary)
    }
}
