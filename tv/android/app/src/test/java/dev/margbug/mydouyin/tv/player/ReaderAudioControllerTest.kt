package dev.margbug.mydouyin.tv.player

import dev.margbug.mydouyin.tv.core.CoreException
import dev.margbug.mydouyin.tv.core.ErrorDetail
import dev.margbug.mydouyin.tv.core.FanqieAudioPlay
import dev.margbug.mydouyin.tv.core.FanqieAudioStream
import dev.margbug.mydouyin.tv.core.FanqieAudioStreamRequest
import dev.margbug.mydouyin.tv.core.FanqieAudioStreamSegment
import dev.margbug.mydouyin.tv.core.FanqieAudioTone
import dev.margbug.mydouyin.tv.core.FanqieAudioTones
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withContext
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class ReaderAudioControllerTest {

    @Test
    fun timelineMapsWeightedParagraphsAndSkipsBlankLines() {
        // Weights with +4 bias:
        // p0 ("你好") = 2 + 4 = 6
        // p1 ("   ")  = skipped
        // p2 ("这是一段稍微长一点的正文") = 12 + 4 = 16
        // p3 ("结尾") = 2 + 4 = 6
        // Total = 28 -> p0=0ms, p2=round(28_000 * 6 / 28)=6_000ms, p3=round(28_000 * 22 / 28)=22_000ms
        val paragraphs = listOf("你好", "　　  ", "这是一段稍微长一点的正文", "结尾")
        val timeline = ReaderAudioTimeline.build(paragraphs, durationMs = 28_000L)

        assertEquals(listOf(0, 2, 3), timeline.entries.map { it.paraIndex })
        assertEquals(0L, timeline.startMsFor(0))
        assertEquals(6_000L, timeline.startMsFor(2))
        assertEquals(22_000L, timeline.startMsFor(3))
        // Blank paragraph resolves to nearest speakable neighbor (tie breaks toward next = p2).
        assertEquals(6_000L, timeline.startMsFor(1))
        assertEquals(0L, timeline.startMsFor(-3))
        assertEquals(22_000L, timeline.startMsFor(99))

        assertEquals(0, timeline.paragraphAt(0L))
        assertEquals(0, timeline.paragraphAt(5_999L))
        assertEquals(2, timeline.paragraphAt(6_000L))
        assertEquals(2, timeline.paragraphAt(21_999L))
        assertEquals(3, timeline.paragraphAt(22_000L))
        assertEquals(3, timeline.paragraphAt(40_000L))

        assertEquals(2, timeline.stepSpeakableParagraph(0, +1, paragraphs.size))
        assertEquals(0, timeline.stepSpeakableParagraph(2, -1, paragraphs.size))
        assertEquals(3, timeline.stepSpeakableParagraph(3, +1, paragraphs.size))
    }

    @Test
    fun wholeChapterPlaySeeksTracksProgressStepsParagraphAndFinishes() = runTest {
        val api = FakeReaderAudioApi()
        api.tonesResponse = FanqieAudioTones(
            bookId = "b1",
            defaultToneId = 80L,
            tones = listOf(
                FanqieAudioTone(id = 80L, title = "多角色升级版", displayName = "多角色升级版", multiTone = true),
                FanqieAudioTone(id = 51L, title = "经典多角色", displayName = "经典多角色", multiTone = true),
            ),
        )
        api.playHandler = { bookId, itemId, toneId ->
            FanqieAudioPlay(
                sessionId = "sess-whole-1",
                bookId = bookId,
                itemId = itemId,
                toneId = toneId,
                toneTitle = "经典多角色",
                streamUrl = "http://127.0.0.1:43210/stream/whole-1",
                durationMs = 30_000L,
            )
        }
        val sink = FakeReaderAudioSink()
        var finished = 0
        val controller = ReaderAudioController(
            scope = backgroundScope,
            api = api,
            sink = sink,
            onChapterFinished = { finished++ },
        )

        controller.loadTones("b1")
        runCurrent()
        assertEquals(listOf(80L, 51L), controller.tones.map { it.id })

        val paragraphs = listOf("第一段内容。", "第二段内容。", "第三段内容。")
        controller.start(
            bookId = "b1",
            itemId = "c1",
            paragraphs = paragraphs,
            startParagraph = 1,
            toneId = 51L,
            speed = 1.25f,
            preferStreamTts = false,
        )
        runCurrent()

        assertTrue(controller.active)
        assertTrue(controller.playing)
        assertFalse(controller.streaming)
        assertEquals(51L, controller.toneId)
        assertEquals("经典多角色", controller.toneTitle)
        assertEquals(1.25f, controller.speed, 0.001f)
        assertEquals(3, controller.totalParagraphs)
        assertEquals(1, controller.spokenParagraph)
        assertEquals(10_000L, sink.lastOpenedStartMs)
        assertEquals(1.25f, sink.lastSpeed, 0.001f)
        assertEquals("http://127.0.0.1:43210/stream/whole-1", sink.openedUrls.single())

        // Progress polling updates spokenParagraph as audio advances.
        sink.currentPositionMs = 21_500L
        advanceTimeBy(ReaderAudioController.PROGRESS_POLL_INTERVAL_MS)
        runCurrent()
        assertEquals(21_500L, controller.positionMs)
        assertEquals(2, controller.spokenParagraph)

        // Step backward / forward seeks via timeline.
        controller.stepParagraph(-1)
        assertEquals(1, controller.spokenParagraph)
        assertEquals(10_000L, sink.currentPositionMs)

        controller.stepParagraph(+1)
        assertEquals(2, controller.spokenParagraph)
        assertEquals(20_000L, sink.currentPositionMs)

        // Pause / resume and live speed update.
        controller.togglePlayPause()
        assertTrue(controller.paused)
        assertFalse(controller.playing)
        controller.updateSpeed(1.5f)
        assertEquals(1.5f, sink.lastSpeed, 0.001f)
        controller.togglePlayPause()
        assertFalse(controller.paused)
        assertTrue(controller.playing)

        // End of stream triggers chapter finished callback and releases Core session.
        sink.finishCurrent()
        runCurrent()
        assertEquals(1, finished)
        assertFalse(controller.active)
        assertNull(controller.spokenParagraph)
        assertEquals(listOf("sess-whole-1"), api.closedSessions)
    }

    @Test
    fun streamingPollsTwoPagesDeduplicatesHighlightsNativeParaIndexAndFinishes() = runTest {
        val api = FakeReaderAudioApi()
        val streamBatches = ArrayDeque(
            listOf(
                FanqieAudioStream(
                    sessionId = "sess-stream-1",
                    bookId = "b1",
                    itemId = "c2",
                    toneId = 80L,
                    toneTitle = "多角色升级版",
                    taskId = "task-99",
                    segments = listOf(
                        FanqieAudioStreamSegment(
                            partNo = 1,
                            sentenceIndex = 1,
                            durationMs = 3_000L,
                            streamUrl = "http://127.0.0.1:43210/s/seg1",
                            paraIndex = 0,
                            hasParaIndex = true,
                        ),
                        FanqieAudioStreamSegment(
                            partNo = 2,
                            sentenceIndex = 2,
                            durationMs = 4_000L,
                            streamUrl = "http://127.0.0.1:43210/s/seg2-a",
                            paraIndex = 1,
                            hasParaIndex = true,
                        ),
                    ),
                    isEnd = false,
                    reqGapMs = 500,
                    predictDurationMs = 12_000L,
                ),
                FanqieAudioStream(
                    sessionId = "sess-stream-1",
                    bookId = "b1",
                    itemId = "c2",
                    toneId = 80L,
                    toneTitle = "多角色升级版",
                    taskId = "task-99",
                    segments = listOf(
                        // Duplicate partNo/sentenceIndex with a freshly proxied URL must be skipped.
                        FanqieAudioStreamSegment(
                            partNo = 2,
                            sentenceIndex = 2,
                            durationMs = 4_000L,
                            streamUrl = "http://127.0.0.1:43210/s/seg2-dup",
                            paraIndex = 1,
                            hasParaIndex = true,
                        ),
                        FanqieAudioStreamSegment(
                            partNo = 3,
                            sentenceIndex = 3,
                            durationMs = 5_000L,
                            streamUrl = "http://127.0.0.1:43210/s/seg3",
                            paraIndex = 99, // out of range -> must clamp to paragraphs.lastIndex (2)
                            hasParaIndex = true,
                        ),
                    ),
                    isEnd = true,
                    reqGapMs = 500,
                    predictDurationMs = 12_000L,
                ),
            ),
        )
        api.streamHandler = { streamBatches.removeFirst() }

        val sink = FakeReaderAudioSink()
        var finished = 0
        val controller = ReaderAudioController(
            scope = backgroundScope,
            api = api,
            sink = sink,
            onChapterFinished = { finished++ },
        )

        val paragraphs = listOf("首句落雪。", "次句风起。", "末句天明。")
        controller.start(
            bookId = "b1",
            itemId = "c2",
            paragraphs = paragraphs,
            startParagraph = 0,
            toneId = 80L,
            speed = 1.0f,
            preferStreamTts = true,
        )
        runCurrent()

        assertTrue(controller.active)
        assertTrue(controller.streaming)
        assertEquals(0, controller.spokenParagraph)
        assertEquals(listOf("http://127.0.0.1:43210/s/seg1"), sink.openedUrls)

        // Advance segment 1 -> segment 2 before poll 2 runs.
        sink.finishCurrent()
        runCurrent()
        assertEquals(1, controller.spokenParagraph)
        assertEquals(3_000L, controller.positionMs)
        assertEquals(listOf("http://127.0.0.1:43210/s/seg1", "http://127.0.0.1:43210/s/seg2-a"), sink.openedUrls)

        // Finish segment 2 while poll 2 is still pending -> controller enters waiting state without finishing chapter.
        sink.finishCurrent()
        runCurrent()
        assertTrue(controller.loading)
        assertEquals(0, finished)

        // Advance 500ms so background poller fetches page 2 with the same sessionId & taskId.
        advanceTimeBy(500L)
        runCurrent()
        assertEquals(2, api.streamRequests.size)
        assertEquals("sess-stream-1", api.streamRequests[1].sessionId)
        assertEquals("task-99", api.streamRequests[1].taskId)

        // Deduplicated segment 3 starts immediately and clamps paraIndex=99 to 2.
        assertFalse(controller.loading)
        assertEquals(2, controller.spokenParagraph)
        assertEquals(
            listOf(
                "http://127.0.0.1:43210/s/seg1",
                "http://127.0.0.1:43210/s/seg2-a",
                "http://127.0.0.1:43210/s/seg3",
            ),
            sink.openedUrls,
        )

        // Finishing the last segment after isEnd fires chapter end and closes the Core session.
        sink.finishCurrent()
        runCurrent()
        assertEquals(1, finished)
        assertFalse(controller.active)
        assertEquals(listOf("sess-stream-1"), api.closedSessions)
    }

    @Test
    fun streamingFallsBackToTimelineWhenSegmentOmitsParaIndex() = runTest {
        val api = FakeReaderAudioApi()
        api.streamHandler = {
            FanqieAudioStream(
                sessionId = "sess-nopara",
                bookId = "b1",
                itemId = "c3",
                toneId = 80L,
                toneTitle = "多角色升级版",
                segments = listOf(
                    FanqieAudioStreamSegment(
                        partNo = 1,
                        sentenceIndex = 1,
                        durationMs = 10_000L,
                        streamUrl = "http://127.0.0.1:43210/s/np1",
                        hasParaIndex = false,
                    ),
                ),
                isEnd = true,
            )
        }
        val sink = FakeReaderAudioSink()
        val controller = ReaderAudioController(scope = backgroundScope, api = api, sink = sink)

        controller.start(
            bookId = "b1",
            itemId = "c3",
            paragraphs = listOf("第一段。", "第二段。"),
            preferStreamTts = true,
        )
        runCurrent()
        assertEquals(0, controller.spokenParagraph)

        sink.currentPositionMs = 6_000L
        advanceTimeBy(ReaderAudioController.PROGRESS_POLL_INTERVAL_MS)
        runCurrent()
        assertEquals(1, controller.spokenParagraph)

        controller.stop()
        runCurrent()
        assertEquals(listOf("sess-nopara"), api.closedSessions)
    }

    @Test
    fun streamingOffAudioHandoffReusesSessionAsWholeChapter() = runTest {
        val api = FakeReaderAudioApi()
        var playCalls = 0
        api.playHandler = { _, _, _ ->
            playCalls++
            error("audioPlay should not be called on offAudio handoff")
        }
        api.streamHandler = {
            FanqieAudioStream(
                sessionId = "sess-off-1",
                bookId = "b1",
                itemId = "c4",
                toneId = 80L,
                toneTitle = "多角色升级版",
                offAudio = FanqieAudioPlay(
                    sessionId = "sess-off-1",
                    bookId = "b1",
                    itemId = "c4",
                    toneId = 80L,
                    toneTitle = "多角色升级版",
                    streamUrl = "http://127.0.0.1:43210/s/off-chapter",
                    durationMs = 20_000L,
                ),
                segments = emptyList(),
                isEnd = true,
            )
        }
        val sink = FakeReaderAudioSink()
        val notices = mutableListOf<String>()
        val controller = ReaderAudioController(
            scope = backgroundScope,
            api = api,
            sink = sink,
            onNotice = { notices += it },
        )

        controller.start(
            bookId = "b1",
            itemId = "c4",
            paragraphs = listOf("第一段。", "第二段。"),
            startParagraph = 1,
            preferStreamTts = true,
        )
        runCurrent()

        assertTrue(controller.active)
        assertFalse(controller.streaming)
        assertEquals(0, playCalls)
        assertTrue(notices.isEmpty())
        assertTrue(api.closedSessions.isEmpty())
        assertEquals("http://127.0.0.1:43210/s/off-chapter", sink.openedUrls.single())
        assertEquals(10_000L, sink.lastOpenedStartMs)

        controller.stop()
        runCurrent()
        assertEquals(listOf("sess-off-1"), api.closedSessions)
    }

    @Test
    fun streamingAuthErrorAndEmptySegmentsFallBackToWholeChapterWithNotice() = runTest {
        val api = FakeReaderAudioApi()
        api.streamHandler = {
            throw CoreException(
                401,
                ErrorDetail(
                    code = "need_login",
                    message = "当前番茄账号暂未开放逐句流式合成，请使用整章官方朗读",
                ),
            )
        }
        api.playHandler = { bookId, itemId, toneId ->
            FanqieAudioPlay(
                sessionId = "sess-fallback-1",
                bookId = bookId,
                itemId = itemId,
                toneId = toneId,
                toneTitle = "多角色升级版",
                streamUrl = "http://127.0.0.1:43210/s/fallback-1",
                durationMs = 16_000L,
            )
        }
        val sink = FakeReaderAudioSink()
        val notices = mutableListOf<String>()
        val controller = ReaderAudioController(
            scope = backgroundScope,
            api = api,
            sink = sink,
            onNotice = { notices += it },
        )

        controller.start(
            bookId = "b1",
            itemId = "c5",
            paragraphs = listOf("段落一", "段落二"),
            preferStreamTts = true,
        )
        runCurrent()

        assertTrue(controller.active)
        assertFalse(controller.streaming)
        assertEquals("http://127.0.0.1:43210/s/fallback-1", sink.openedUrls.single())
        assertEquals(1, notices.size)
        assertTrue(notices.single().contains("整章官方朗读"))

        // Empty segments from stream must close the partial stream session before falling back.
        api.streamHandler = {
            FanqieAudioStream(
                sessionId = "sess-empty-partial",
                bookId = "b1",
                itemId = "c6",
                toneId = 80L,
                segments = emptyList(),
                isEnd = true,
            )
        }
        api.playHandler = { bookId, itemId, toneId ->
            FanqieAudioPlay(
                sessionId = "sess-fallback-2",
                bookId = bookId,
                itemId = itemId,
                toneId = toneId,
                toneTitle = "多角色升级版",
                streamUrl = "http://127.0.0.1:43210/s/fallback-2",
                durationMs = 16_000L,
            )
        }
        controller.start(
            bookId = "b1",
            itemId = "c6",
            paragraphs = listOf("段落一", "段落二"),
            preferStreamTts = true,
        )
        runCurrent()

        assertEquals(listOf("sess-fallback-1", "sess-empty-partial"), api.closedSessions)
        assertTrue(controller.active)
        assertFalse(controller.streaming)
        assertEquals("http://127.0.0.1:43210/s/fallback-2", sink.openedUrls.last())
        assertEquals(2, notices.size)

        controller.stop()
        runCurrent()
        assertEquals(listOf("sess-fallback-1", "sess-empty-partial", "sess-fallback-2"), api.closedSessions)
    }

    @Test
    fun chapterWithoutWholeChapterAudioStreamsInsteadAndFailsWithoutLooping() = runTest {
        // Fanqie renders 成熟大叔音 only for a book's first chapters and streams the rest.
        var playCalls = 0
        val api = FakeReaderAudioApi()
        api.playHandler = { _, _, _ ->
            playCalls++
            throw CoreException(404, ErrorDetail(code = "no_chapter_audio", message = "这一章暂无该音色的整章音频"))
        }
        api.streamHandler = { req ->
            FanqieAudioStream(
                sessionId = "sess-stream-1",
                bookId = req.bookId,
                itemId = req.itemId,
                toneId = req.toneId,
                taskId = "task-1",
                isEnd = true,
                segments = listOf(
                    FanqieAudioStreamSegment(partNo = 0, sentenceIndex = 1, durationMs = 3_000L, streamUrl = "http://127.0.0.1:43210/s/seg-1", paraIndex = 0, hasParaIndex = true),
                ),
            )
        }
        val sink = FakeReaderAudioSink()
        val controller = ReaderAudioController(scope = backgroundScope, api = api, sink = sink)

        controller.start(bookId = "b1", itemId = "c450", paragraphs = listOf("段落一", "段落二"), toneId = 4L)
        runCurrent()

        assertTrue(controller.active)
        assertTrue(controller.streaming)
        assertEquals("http://127.0.0.1:43210/s/seg-1", sink.openedUrls.single())
        assertEquals(1, playCalls)

        api.streamHandler = {
            throw CoreException(404, ErrorDetail(code = "not_found", message = "audio tone not available"))
        }
        controller.start(bookId = "b1", itemId = "c451", paragraphs = listOf("段落一"), toneId = 4L)
        runCurrent()

        assertFalse(controller.active)
        assertEquals("audio tone not available", controller.error)
        assertEquals(2, playCalls)
    }

    @Test
    fun staleStartResponseIsIgnoredAndItsSessionIsClosed() = runTest {
        val gate = CompletableDeferred<FanqieAudioPlay>()
        val api = FakeReaderAudioApi()
        api.playHandler = { _, itemId, _ ->
            if (itemId == "c-slow") {
                withContext(NonCancellable) { gate.await() }
            } else {
                FanqieAudioPlay(
                    sessionId = "sess-fast",
                    bookId = "b1",
                    itemId = itemId,
                    toneId = 80L,
                    toneTitle = "多角色升级版",
                    streamUrl = "http://127.0.0.1:43210/s/fast",
                    durationMs = 10_000L,
                )
            }
        }
        val sink = FakeReaderAudioSink()
        val controller = ReaderAudioController(scope = backgroundScope, api = api, sink = sink)

        controller.start(bookId = "b1", itemId = "c-slow", paragraphs = listOf("旧章"))
        runCurrent()
        controller.start(bookId = "b1", itemId = "c-fast", paragraphs = listOf("新章"))
        runCurrent()

        gate.complete(
            FanqieAudioPlay(
                sessionId = "sess-stale",
                bookId = "b1",
                itemId = "c-slow",
                toneId = 80L,
                streamUrl = "http://127.0.0.1:43210/s/stale",
                durationMs = 10_000L,
            ),
        )
        runCurrent()

        assertTrue(controller.active)
        assertEquals(listOf("http://127.0.0.1:43210/s/fast"), sink.openedUrls)
        assertEquals(listOf("sess-stale"), api.closedSessions)

        controller.release()
        runCurrent()
        assertEquals(listOf("sess-stale", "sess-fast"), api.closedSessions)
        assertTrue(sink.released)
    }
}

private class FakeReaderAudioApi : ReaderAudioApi {
    var tonesResponse: FanqieAudioTones = FanqieAudioTones()
    var playHandler: suspend (bookId: String, itemId: String, toneId: Long) -> FanqieAudioPlay = { _, _, _ ->
        FanqieAudioPlay()
    }
    var streamHandler: suspend (FanqieAudioStreamRequest) -> FanqieAudioStream = { FanqieAudioStream() }
    val streamRequests = mutableListOf<FanqieAudioStreamRequest>()
    val closedSessions = mutableListOf<String>()

    override suspend fun audioTones(bookId: String): FanqieAudioTones = tonesResponse

    override suspend fun audioPlay(bookId: String, itemId: String, toneId: Long): FanqieAudioPlay =
        playHandler(bookId, itemId, toneId)

    override suspend fun audioStream(request: FanqieAudioStreamRequest): FanqieAudioStream {
        streamRequests += request
        return streamHandler(request)
    }

    override suspend fun closePlay(sessionId: String) {
        closedSessions += sessionId
    }
}

private class FakeReaderAudioSink : ReaderAudioSink {
    private var listener: ReaderAudioSinkListener? = null
    val openedUrls = mutableListOf<String>()
    var lastOpenedStartMs: Long = 0L
    var lastSpeed: Float = 1.0f
    var currentPositionMs: Long = 0L
    var currentDurationMs: Long = 0L
    var released: Boolean = false

    override fun open(url: String, startPositionMs: Long, speed: Float, playWhenReady: Boolean) {
        openedUrls += url
        lastOpenedStartMs = startPositionMs
        currentPositionMs = startPositionMs
        lastSpeed = speed
        if (playWhenReady) {
            listener?.onPlayingChanged(true)
        }
    }

    override fun play() {
        listener?.onPlayingChanged(true)
    }

    override fun pause() {
        listener?.onPlayingChanged(false)
    }

    override fun seekTo(positionMs: Long) {
        currentPositionMs = positionMs
    }

    override fun setSpeed(speed: Float) {
        lastSpeed = speed
    }

    override fun positionMs(): Long = currentPositionMs

    override fun durationMs(): Long = currentDurationMs

    override fun stop() {
        listener?.onPlayingChanged(false)
    }

    override fun release() {
        released = true
    }

    override fun setListener(listener: ReaderAudioSinkListener?) {
        this.listener = listener
    }

    fun finishCurrent() {
        listener?.onPlayingChanged(false)
        listener?.onEnded()
    }
}
