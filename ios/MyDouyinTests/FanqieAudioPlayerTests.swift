import os
import XCTest
@testable import MyDouyin

@MainActor
final class FanqieAudioPlayerTests: XCTestCase {

    override func tearDown() {
        MockURLProtocol.reset()
        super.tearDown()
    }

    // MARK: - Wire models & CoreClient endpoints

    func testFanqieAudioWireModelsDecodeAndDefaultNulls() throws {
        let tones = try CoreJSON.decoder().decode(CoreFanqieAudioTones.self, from: Data("""
        {"bookId":"7143038691944959011","defaultToneId":80,"ttsStatus":"ok","tones":[
          {"id":80,"title":"多角色","displayName":"多角色升级版","description":null,"badge":"热门","multiTone":true,"gender":0},
          {"id":51,"title":"经典多角色"}
        ]}
        """.utf8))
        XCTAssertEqual(tones.bookId, "7143038691944959011")
        XCTAssertEqual(tones.defaultToneId, 80)
        XCTAssertEqual(tones.tones.count, 2)
        XCTAssertEqual(tones.tones[0].displayLabel, "多角色升级版")
        XCTAssertEqual(tones.tones[0].description, "")
        XCTAssertEqual(tones.tones[0].badge, "热门")
        XCTAssertTrue(tones.tones[0].multiTone)
        XCTAssertEqual(tones.tones[1].displayLabel, "经典多角色")

        let play = try CoreJSON.decoder().decode(CoreFanqieAudioPlay.self, from: Data("""
        {"sessionId":"s-1","bookId":"b1","itemId":"i1","toneId":80,"toneTitle":"多角色升级版",
         "streamUrl":"http://127.0.0.1:43211/media/1","durationMs":496000,"codec":"opus","bitrate":64000,"size":1024,"expiresAt":null}
        """.utf8))
        XCTAssertEqual(play.sessionId, "s-1")
        XCTAssertEqual(play.durationMs, 496_000)
        XCTAssertEqual(play.codec, "opus")
        XCTAssertNil(play.expiresAt)

        let stream = try CoreJSON.decoder().decode(CoreFanqieAudioStream.self, from: Data("""
        {"sessionId":"s-2","bookId":"b1","itemId":"i1","toneId":80,"toneTitle":"多角色升级版",
         "offAudio":null,"taskId":"t-1","segments":[
           {"partNo":1,"sentenceIndex":0,"durationMs":3200,"streamUrl":"http://127.0.0.1:43211/seg/1","paraIndex":2,"hasParaIndex":true,"startOffset":0,"endOffset":12,"text":"第一句"}
         ],"isEnd":false,"reqGapMs":800,"predictDurationMs":64000}
        """.utf8))
        XCTAssertNil(stream.offAudio)
        XCTAssertEqual(stream.taskId, "t-1")
        XCTAssertEqual(stream.segments.count, 1)
        XCTAssertEqual(stream.segments[0].paraIndex, 2)
        XCTAssertTrue(stream.segments[0].hasParaIndex)
        XCTAssertEqual(stream.reqGapMs, 800)

        let emptyNulls = try CoreJSON.decoder().decode(CoreFanqieAudioStream.self, from: Data(#"{"segments":null}"#.utf8))
        XCTAssertEqual(emptyNulls.segments, [])
        XCTAssertFalse(emptyNulls.isEnd)
    }

    func testCoreClientFanqieAudioEndpoints() async throws {
        let client = try makeClient()

        MockURLProtocol.respond(200, Data(#"{"bookId":"b1","defaultToneId":80,"tones":[{"id":80,"title":"多角色升级版","displayName":"多角色升级版"}]}"#.utf8))
        let tones = try await client.fanqieAudioTones(book: "b1")
        XCTAssertEqual(tones.tones.map(\.id), [80])
        var captured = try XCTUnwrap(MockURLProtocol.last)
        XCTAssertEqual(captured.request.httpMethod, "GET")
        XCTAssertEqual(captured.request.url?.path(), "/api/v1/fanqie/audio/tones")
        XCTAssertEqual(try queryItems(captured.request.url), ["book": "b1"])
        XCTAssertEqual(captured.request.value(forHTTPHeaderField: "Authorization"), "Bearer test-token")

        MockURLProtocol.respond(200, Data(#"{"sessionId":"sess-p1","bookId":"b1","itemId":"i1","toneId":51,"toneTitle":"经典多角色","streamUrl":"http://127.0.0.1:43211/p1","durationMs":120000}"#.utf8))
        let playWithTone = try await client.fanqieAudioPlay(book: "b1", item: "i1", tone: 51)
        XCTAssertEqual(playWithTone.sessionId, "sess-p1")
        captured = try XCTUnwrap(MockURLProtocol.last)
        XCTAssertEqual(captured.request.httpMethod, "GET")
        XCTAssertEqual(captured.request.url?.path(), "/api/v1/fanqie/audio/play")
        XCTAssertEqual(try queryItems(captured.request.url), ["book": "b1", "item": "i1", "tone": "51"])

        _ = try await client.fanqieAudioPlay(book: "b1", item: "i1")
        captured = try XCTUnwrap(MockURLProtocol.last)
        XCTAssertEqual(try queryItems(captured.request.url), ["book": "b1", "item": "i1"], "default tone=0 omits the tone query parameter")

        MockURLProtocol.respond(200, Data(#"{"sessionId":"sess-s1","bookId":"b1","itemId":"i1","toneId":80,"taskId":"task-9","segments":[],"isEnd":true}"#.utf8))
        let req = CoreFanqieAudioStreamRequest(
            sessionId: "sess-s1",
            bookId: "b1",
            itemId: "i1",
            toneId: 80,
            taskId: "task-9",
            isLocalBook: false,
            blockReaderSentencePart: true
        )
        let stream = try await client.fanqieAudioStream(req)
        XCTAssertEqual(stream.taskId, "task-9")
        captured = try XCTUnwrap(MockURLProtocol.last)
        XCTAssertEqual(captured.request.httpMethod, "POST")
        XCTAssertEqual(captured.request.url?.path(), "/api/v1/fanqie/audio/stream")
        let body = try XCTUnwrap(JSONSerialization.jsonObject(with: captured.body) as? [String: Any])
        XCTAssertEqual(body["sessionId"] as? String, "sess-s1")
        XCTAssertEqual(body["bookId"] as? String, "b1")
        XCTAssertEqual(body["itemId"] as? String, "i1")
        XCTAssertEqual(body["toneId"] as? Int, 80)
        XCTAssertEqual(body["taskId"] as? String, "task-9")
        XCTAssertEqual(body["isLocalBook"] as? Bool, false)
        XCTAssertEqual(body["blockReaderSentencePart"] as? Bool, true)

        MockURLProtocol.respond(401, Data(#"{"error":{"code":"need_login","message":"请先登录番茄小说账号后再使用逐句流式合成","action":"login"}}"#.utf8))
        do {
            _ = try await client.fanqieAudioStream(CoreFanqieAudioStreamRequest(bookId: "b1", itemId: "i1", toneId: 80))
            XCTFail("expected HTTP 401")
        } catch let CoreClientError.server(status, detail) {
            XCTAssertEqual(status, 401)
            XCTAssertEqual(detail.code, "need_login")
            XCTAssertEqual(detail.action, .login)
        }
    }

    // MARK: - FanqieAudioTimeline

    func testTimelineMapsWeightedParagraphsAndSkipsBlanks() {
        // Weights (scalar count + 4): p1=10 (25%), p3=20 (50%), p4=10 (25%); blank p0 and p2 skipped.
        let paragraphs = [
            "   ",
            "一二三四五六",
            "\u{3000}\n",
            "一二三四五六七八九十甲乙丙丁戊己",
            "天地玄黄宇宙",
        ]
        let timeline = FanqieAudioTimeline(paragraphs: paragraphs, durationMs: 100_000)
        XCTAssertEqual(timeline.entries.map(\.paragraphIndex), [1, 3, 4])
        XCTAssertEqual(timeline.startMs(forParagraph: 0), 0)
        XCTAssertEqual(timeline.startMs(forParagraph: 1), 0)
        XCTAssertEqual(timeline.startMs(forParagraph: 2), 25_000, "midpoint blank paragraph picks next speakable paragraph like Go ChapterTimeline")
        XCTAssertEqual(timeline.startMs(forParagraph: 3), 25_000)
        XCTAssertEqual(timeline.startMs(forParagraph: 4), 75_000)
        XCTAssertEqual(timeline.startMs(forParagraph: 99), 75_000)

        XCTAssertEqual(timeline.paragraph(atMs: -100), 1)
        XCTAssertEqual(timeline.paragraph(atMs: 0), 1)
        XCTAssertEqual(timeline.paragraph(atMs: 24_999), 1)
        XCTAssertEqual(timeline.paragraph(atMs: 25_000), 3)
        XCTAssertEqual(timeline.paragraph(atMs: 74_999), 3)
        XCTAssertEqual(timeline.paragraph(atMs: 75_000), 4)
        XCTAssertEqual(timeline.paragraph(atMs: 200_000), 4)

        let empty = FanqieAudioTimeline(paragraphs: ["", "  "], durationMs: 10_000)
        XCTAssertTrue(empty.isEmpty)
        XCTAssertEqual(empty.startMs(forParagraph: 0), 0)
        XCTAssertEqual(empty.paragraph(atMs: 5_000), 0)
    }

    // MARK: - Whole-chapter playback, seek, stepParagraph, tone switch & cleanup

    func testWholeChapterPlaySeekStepToneSwitchAndClosePlay() async {
        let backend = FakeFanqieAudioBackend()
        backend.tonesHandler = { book in
            CoreFanqieAudioTones(bookId: book, defaultToneId: 80, tones: [
                CoreFanqieAudioTone(id: 80, title: "多角色", displayName: "多角色升级版", multiTone: true),
                CoreFanqieAudioTone(id: 51, title: "经典", displayName: "经典多角色", multiTone: true),
            ])
        }
        backend.playHandler = { book, item, tone in
            CoreFanqieAudioPlay(
                sessionId: "sess-\(tone)",
                bookId: book,
                itemId: item,
                toneId: tone,
                toneTitle: tone == 51 ? "经典多角色" : "多角色升级版",
                streamUrl: "http://127.0.0.1:43211/audio/\(tone)",
                durationMs: 496_000
            )
        }

        let streamPlayer = FakeStreamPlayback()
        let systemPlayer = FakeSystemSpeech()
        let defaults = makeDefaults()
        let player = FanqieAudioPlayer(
            backend: backend,
            streamPlayer: streamPlayer,
            systemPlayer: systemPlayer,
            defaults: defaults
        )

        var highlighted: [Int] = []
        player.onParagraphChanged = { highlighted.append($0) }

        await player.loadTones(bookId: "b1").value
        await player.loadTones(bookId: "b1").value
        XCTAssertEqual(backend.tonesCalls, ["b1"], "loadTones caches per book")
        XCTAssertEqual(player.tones.map(\.id), [80, 51])

        let paragraphs = ["第一段正文内容。", "第二段正文内容。", "第三段正文内容。"]
        player.start(bookId: "b1", itemId: "c1", paragraphs: paragraphs, fromParagraph: 1)
        await waitUntil { player.activeMode == .officialChapter(toneTitle: "多角色升级版") }

        let timeline = FanqieAudioTimeline(paragraphs: paragraphs, durationMs: 496_000)
        XCTAssertEqual(streamPlayer.playedURLs.last?.absoluteString, "http://127.0.0.1:43211/audio/80")
        XCTAssertEqual(streamPlayer.playedStartMs.last, timeline.startMs(forParagraph: 1))
        XCTAssertEqual(highlighted.last, 1)

        // Periodic time update refreshes position, paragraph, and banner text.
        streamPlayer.emitTime(posMs: 84_000, durMs: 496_000)
        XCTAssertEqual(player.bannerText, "♪ 多角色升级版 · 01:24/08:16 · 1.0x")

        player.pause()
        XCTAssertTrue(player.isPaused)
        XCTAssertEqual(player.bannerText, "‖ 已暂停 · 多角色升级版")

        player.resume()
        XCTAssertFalse(player.isPaused)
        XCTAssertEqual(streamPlayer.resumeRates.last, 1.0)

        player.setSpeed(1.25)
        XCTAssertEqual(player.speed, 1.25)
        XCTAssertEqual(streamPlayer.lastSetRate?.rate, 1.25)
        XCTAssertEqual(player.bannerText, "♪ 多角色升级版 · 01:24/08:16 · 1.25x")

        // stepParagraph seeks to target paragraph ms.
        let beforeStep = player.spokenParagraph
        player.stepParagraph(1)
        let expectedTarget = min(paragraphs.count - 1, beforeStep + 1)
        XCTAssertEqual(player.spokenParagraph, expectedTarget)
        XCTAssertEqual(streamPlayer.seeksMs.last, timeline.startMs(forParagraph: expectedTarget))

        // selectTone closes previous session and restarts at current paragraph.
        player.selectTone(51)
        await waitUntil { player.activeMode == .officialChapter(toneTitle: "经典多角色") }
        await waitUntil { backend.closedSessions.contains("sess-80") }
        XCTAssertEqual(streamPlayer.playedURLs.last?.absoluteString, "http://127.0.0.1:43211/audio/51")
        XCTAssertEqual(streamPlayer.playedStartMs.last, timeline.startMs(forParagraph: expectedTarget))

        // stop closes active session.
        player.stop()
        await waitUntil { backend.closedSessions.contains("sess-51") }
        XCTAssertFalse(player.isActive)
        XCTAssertEqual(player.bannerText, "")
    }

    // MARK: - Stream TTS polling, deduplication, native paraIndex & finish

    func testStreamTTSPollingDeduplicationNativeParaIndexAndFinish() async {
        let backend = FakeFanqieAudioBackend()
        let sleepRecorder = SleepRecorder()
        let pageCounter = OSAllocatedUnfairLock(initialState: 0)

        backend.streamHandler = { req in
            let call = pageCounter.withLock { count -> Int in
                count += 1
                return count
            }
            if call == 1 {
                return CoreFanqieAudioStream(
                    sessionId: "sess-stream-1",
                    bookId: req.bookId,
                    itemId: req.itemId,
                    toneId: 80,
                    toneTitle: "多角色升级版",
                    taskId: "task-abc",
                    segments: [
                        CoreFanqieAudioStreamSegment(
                            partNo: 1, sentenceIndex: 1, durationMs: 3200,
                            streamUrl: "http://127.0.0.1:43211/seg/1",
                            paraIndex: 0, hasParaIndex: true
                        ),
                        CoreFanqieAudioStreamSegment(
                            partNo: 2, sentenceIndex: 2, durationMs: 1000,
                            streamUrl: "",
                            paraIndex: 1, hasParaIndex: true
                        ),
                    ],
                    isEnd: false,
                    reqGapMs: 100, // below minimum: must clamp to 300ms
                    predictDurationMs: 12_000
                )
            }
            return CoreFanqieAudioStream(
                sessionId: req.sessionId,
                bookId: req.bookId,
                itemId: req.itemId,
                toneId: 80,
                toneTitle: "多角色升级版",
                taskId: req.taskId,
                segments: [
                    // Duplicate of seg 1 with a fresh proxy URL: must be deduplicated by partNo+sentenceIndex.
                    CoreFanqieAudioStreamSegment(
                        partNo: 1, sentenceIndex: 1, durationMs: 3200,
                        streamUrl: "http://127.0.0.1:43211/seg/1-dup",
                        paraIndex: 0, hasParaIndex: true
                    ),
                    CoreFanqieAudioStreamSegment(
                        partNo: 2, sentenceIndex: 2, durationMs: 4100,
                        streamUrl: "http://127.0.0.1:43211/seg/2",
                        paraIndex: 2, hasParaIndex: true
                    ),
                ],
                isEnd: true,
                reqGapMs: 9000
            )
        }

        let streamPlayer = FakeStreamPlayback()
        let systemPlayer = FakeSystemSpeech()
        let player = FanqieAudioPlayer(
            backend: backend,
            streamPlayer: streamPlayer,
            systemPlayer: systemPlayer,
            defaults: makeDefaults(),
            pollSleep: { ms in sleepRecorder.record(ms) }
        )

        var highlighted: [Int] = []
        var chapterFinished = 0
        player.onParagraphChanged = { highlighted.append($0) }
        player.onChapterFinished = { chapterFinished += 1 }
        player.setPreferStreamTTS(true)

        player.start(bookId: "b1", itemId: "c1", paragraphs: ["段零", "段一", "段二"], fromParagraph: 0)
        await waitUntil { backend.streamRequests.count == 2 }

        XCTAssertEqual(sleepRecorder.recordedMs, [300], "reqGapMs below 300ms clamps to 300ms")
        XCTAssertEqual(backend.streamRequests[1].sessionId, "sess-stream-1", "poll reuses sessionId")
        XCTAssertEqual(backend.streamRequests[1].taskId, "task-abc", "poll reuses taskId")
        XCTAssertEqual(player.bannerText, "♪ 流式 · 多角色升级版 · 1.0x")
        XCTAssertEqual(streamPlayer.playedURLs.map(\.absoluteString), ["http://127.0.0.1:43211/seg/1"])
        XCTAssertEqual(highlighted, [0])

        // Finish seg 1 -> advances directly to seg 2 (skipping duplicate seg 1) and highlights native paraIndex 2.
        streamPlayer.emitEnded()
        XCTAssertEqual(streamPlayer.playedURLs.map(\.absoluteString), [
            "http://127.0.0.1:43211/seg/1",
            "http://127.0.0.1:43211/seg/2",
        ])
        XCTAssertEqual(highlighted, [0, 2])

        // Finish seg 2 (isEnd == true) -> closes session and fires onChapterFinished.
        streamPlayer.emitEnded()
        await waitUntil { backend.closedSessions.contains("sess-stream-1") }
        XCTAssertEqual(chapterFinished, 1)
        XCTAssertFalse(player.isActive)
    }

    // MARK: - offAudio handoff

    func testStreamTTSOffAudioHandoffUsesWholeChapterAndKeepsSession() async {
        let backend = FakeFanqieAudioBackend()
        backend.streamHandler = { req in
            CoreFanqieAudioStream(
                sessionId: "sess-off",
                bookId: req.bookId,
                itemId: req.itemId,
                toneId: 80,
                toneTitle: "多角色升级版",
                offAudio: CoreFanqieAudioPlay(
                    sessionId: "sess-off",
                    bookId: req.bookId,
                    itemId: req.itemId,
                    toneId: 80,
                    toneTitle: "多角色升级版",
                    streamUrl: "http://127.0.0.1:43211/off/chapter",
                    durationMs: 60_000
                ),
                isEnd: true
            )
        }
        backend.playHandler = { _, _, _ in
            XCTFail("audioPlay must not be called when offAudio is returned")
            return CoreFanqieAudioPlay()
        }

        let streamPlayer = FakeStreamPlayback()
        let player = FanqieAudioPlayer(
            backend: backend,
            streamPlayer: streamPlayer,
            systemPlayer: FakeSystemSpeech(),
            defaults: makeDefaults()
        )
        player.setPreferStreamTTS(true)
        player.start(bookId: "b1", itemId: "c1", paragraphs: ["甲", "乙"], fromParagraph: 0)

        await waitUntil { player.activeMode == .officialChapter(toneTitle: "多角色升级版") }
        XCTAssertEqual(streamPlayer.playedURLs.map(\.absoluteString), ["http://127.0.0.1:43211/off/chapter"])
        XCTAssertEqual(backend.playCalls.count, 0)

        player.stop()
        await waitUntil { backend.closedSessions.contains("sess-off") }
    }

    // MARK: - 3-tier fallback & exclusivity

    func testThreeTierFallbackStreamToPlayToSystemAndExclusivity() async {
        let backend = FakeFanqieAudioBackend()
        backend.streamHandler = { _ in
            throw CoreClientError.server(
                status: 401,
                detail: CoreErrorDetail(code: "need_login", message: "当前番茄账号暂未开放逐句流式合成，请使用整章官方朗读", action: .login)
            )
        }
        backend.playHandler = { _, _, _ in
            throw CoreClientError.server(
                status: 502,
                detail: CoreErrorDetail(code: "upstream", message: "upstream unavailable", action: .retry)
            )
        }

        let streamPlayer = FakeStreamPlayback()
        let systemPlayer = FakeSystemSpeech()
        let player = FanqieAudioPlayer(
            backend: backend,
            streamPlayer: streamPlayer,
            systemPlayer: systemPlayer,
            defaults: makeDefaults()
        )

        var notices: [String] = []
        player.onNotice = { notices.append($0) }
        player.setPreferStreamTTS(true)

        player.start(bookId: "b1", itemId: "c1", paragraphs: ["第一段", "第二段"], fromParagraph: 1)
        await waitUntil { player.activeMode == .system }

        XCTAssertEqual(backend.streamRequests.count, 1)
        XCTAssertEqual(backend.playCalls.count, 1)
        XCTAssertEqual(systemPlayer.spokenFrom, [1])
        XCTAssertFalse(player.isPaused, "internal NativeTTSPlayer posting playbackWillStart must not self-pause")
        XCTAssertEqual(player.bannerText, "♪ 系统语音 · 1.0x")
        XCTAssertEqual(notices.count, 2)
        XCTAssertTrue(notices[0].contains("整章"))
        XCTAssertEqual(notices[1], "官方朗读暂不可用，已切换系统离线语音")

        // An external player starting pauses FanqieAudioPlayer.
        let externalPoster = NSObject()
        NotificationCenter.default.post(name: .myDouyinPlaybackWillStart, object: externalPoster)
        await waitUntil { player.isPaused }
        XCTAssertTrue(systemPlayer.isPaused)
        XCTAssertEqual(player.bannerText, "‖ 已暂停 · 系统语音")
    }

    func testEmptyStreamClosesPartialSessionAndFallsBackToWholeChapter() async {
        let backend = FakeFanqieAudioBackend()
        backend.streamHandler = { req in
            CoreFanqieAudioStream(
                sessionId: "sess-empty-stream",
                bookId: req.bookId,
                itemId: req.itemId,
                toneId: 80,
                segments: [],
                isEnd: true
            )
        }
        backend.playHandler = { book, item, tone in
            CoreFanqieAudioPlay(
                sessionId: "sess-whole",
                bookId: book,
                itemId: item,
                toneId: tone,
                toneTitle: "多角色升级版",
                streamUrl: "http://127.0.0.1:43211/whole",
                durationMs: 30_000
            )
        }

        let streamPlayer = FakeStreamPlayback()
        let player = FanqieAudioPlayer(
            backend: backend,
            streamPlayer: streamPlayer,
            systemPlayer: FakeSystemSpeech(),
            defaults: makeDefaults()
        )

        var notices: [String] = []
        player.onNotice = { notices.append($0) }
        player.setPreferStreamTTS(true)
        player.start(bookId: "b1", itemId: "c1", paragraphs: ["正文"], fromParagraph: 0)

        await waitUntil { player.activeMode == .officialChapter(toneTitle: "多角色升级版") }
        await waitUntil { backend.closedSessions.contains("sess-empty-stream") }
        XCTAssertEqual(streamPlayer.playedURLs.map(\.absoluteString), ["http://127.0.0.1:43211/whole"])
        XCTAssertFalse(notices.isEmpty)

        player.stop()
        await waitUntil { backend.closedSessions.contains("sess-whole") }
    }

    func testPreferencesPersistAcrossInstances() {
        let defaults = makeDefaults()
        let first = FanqieAudioPlayer(backend: nil, streamPlayer: FakeStreamPlayback(), systemPlayer: FakeSystemSpeech(), defaults: defaults)
        XCTAssertEqual(first.provider, .official)
        XCTAssertEqual(first.toneId, 80)
        XCTAssertFalse(first.preferStreamTTS)
        XCTAssertEqual(first.speed, 1.0)

        first.selectTone(51)
        first.setPreferStreamTTS(true)
        first.setProvider(.system)
        first.setSpeed(1.5)

        let second = FanqieAudioPlayer(backend: nil, streamPlayer: FakeStreamPlayback(), systemPlayer: FakeSystemSpeech(), defaults: defaults)
        XCTAssertEqual(second.provider, .system)
        XCTAssertEqual(second.toneId, 51)
        XCTAssertTrue(second.preferStreamTTS)
        XCTAssertEqual(second.speed, 1.5)
    }

    // MARK: - Helpers

    private func makeClient() throws -> CoreClient {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [MockURLProtocol.self]
        return try CoreClient(
            endpoint: CoreEndpoint(apiBaseUrl: "http://127.0.0.1:43210", token: "test-token"),
            configuration: configuration
        )
    }

    private func makeDefaults() -> UserDefaults {
        let suite = "FanqieAudioPlayerTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        addTeardownBlock { defaults.removePersistentDomain(forName: suite) }
        return defaults
    }

    private func queryItems(_ url: URL?) throws -> [String: String] {
        let components = try XCTUnwrap(URLComponents(url: try XCTUnwrap(url), resolvingAgainstBaseURL: false))
        return Dictionary(uniqueKeysWithValues: (components.queryItems ?? []).map { ($0.name, $0.value ?? "") })
    }

    private func waitUntil(timeout: TimeInterval = 2.0, _ predicate: @escaping @MainActor () -> Bool) async {
        let deadline = Date().addingTimeInterval(timeout)
        while !predicate(), Date() < deadline {
            try? await Task.sleep(for: .milliseconds(10))
        }
        XCTAssertTrue(predicate(), "condition was not satisfied within \(timeout)s")
    }
}

// MARK: - Test Doubles

private final class SleepRecorder: @unchecked Sendable {
    private let lock = OSAllocatedUnfairLock(initialState: [Int]())

    var recordedMs: [Int] {
        lock.withLock { $0 }
    }

    func record(_ ms: Int) {
        lock.withLock { $0.append(ms) }
    }
}

private final class FakeFanqieAudioBackend: FanqieAudioBackend, @unchecked Sendable {
    private struct State {
        var tonesCalls: [String] = []
        var playCalls: [(book: String, item: String, tone: Int64)] = []
        var streamRequests: [CoreFanqieAudioStreamRequest] = []
        var closedSessions: [String] = []
        var tonesHandler: (@Sendable (String) async throws -> CoreFanqieAudioTones)?
        var playHandler: (@Sendable (String, String, Int64) async throws -> CoreFanqieAudioPlay)?
        var streamHandler: (@Sendable (CoreFanqieAudioStreamRequest) async throws -> CoreFanqieAudioStream)?
    }

    private let state = OSAllocatedUnfairLock(initialState: State())

    var tonesCalls: [String] { state.withLock { $0.tonesCalls } }
    var playCalls: [(book: String, item: String, tone: Int64)] { state.withLock { $0.playCalls } }
    var streamRequests: [CoreFanqieAudioStreamRequest] { state.withLock { $0.streamRequests } }
    var closedSessions: [String] { state.withLock { $0.closedSessions } }

    var tonesHandler: (@Sendable (String) async throws -> CoreFanqieAudioTones)? {
        get { state.withLock { $0.tonesHandler } }
        set { state.withLock { $0.tonesHandler = newValue } }
    }

    var playHandler: (@Sendable (String, String, Int64) async throws -> CoreFanqieAudioPlay)? {
        get { state.withLock { $0.playHandler } }
        set { state.withLock { $0.playHandler = newValue } }
    }

    var streamHandler: (@Sendable (CoreFanqieAudioStreamRequest) async throws -> CoreFanqieAudioStream)? {
        get { state.withLock { $0.streamHandler } }
        set { state.withLock { $0.streamHandler = newValue } }
    }

    func fanqieAudioTones(book: String) async throws -> CoreFanqieAudioTones {
        let handler = state.withLock { st -> (@Sendable (String) async throws -> CoreFanqieAudioTones)? in
            st.tonesCalls.append(book)
            return st.tonesHandler
        }
        guard let handler else { return CoreFanqieAudioTones(bookId: book) }
        return try await handler(book)
    }

    func fanqieAudioPlay(book: String, item: String, tone: Int64) async throws -> CoreFanqieAudioPlay {
        let handler = state.withLock { st -> (@Sendable (String, String, Int64) async throws -> CoreFanqieAudioPlay)? in
            st.playCalls.append((book, item, tone))
            return st.playHandler
        }
        guard let handler else { throw CoreClientError.invalidResponse }
        return try await handler(book, item, tone)
    }

    func fanqieAudioStream(_ request: CoreFanqieAudioStreamRequest) async throws -> CoreFanqieAudioStream {
        let handler = state.withLock { st -> (@Sendable (CoreFanqieAudioStreamRequest) async throws -> CoreFanqieAudioStream)? in
            st.streamRequests.append(request)
            return st.streamHandler
        }
        guard let handler else { throw CoreClientError.invalidResponse }
        return try await handler(request)
    }

    func closePlay(sessionId: String) async throws {
        state.withLock { $0.closedSessions.append(sessionId) }
    }
}

@MainActor
private final class FakeStreamPlayback: FanqieAudioStreamPlayback {
    var onTimeUpdate: ((Int64, Int64) -> Void)?
    var onEnded: (() -> Void)?
    var onFailed: ((Error?) -> Void)?

    private(set) var playedURLs: [URL] = []
    private(set) var playedRates: [Float] = []
    private(set) var playedStartMs: [Int64] = []
    private(set) var seeksMs: [Int64] = []
    private(set) var resumeRates: [Float] = []
    private(set) var lastSetRate: (rate: Float, isPlaying: Bool)?
    private(set) var pauseCount = 0
    private(set) var stopCount = 0

    func play(url: URL, rate: Float, startAtMs: Int64) {
        playedURLs.append(url)
        playedRates.append(rate)
        playedStartMs.append(startAtMs)
    }

    func pause() { pauseCount += 1 }
    func resume(rate: Float) { resumeRates.append(rate) }
    func seek(toMs: Int64) { seeksMs.append(toMs) }
    func setRate(_ rate: Float, isPlaying: Bool) { lastSetRate = (rate, isPlaying) }
    func stop() { stopCount += 1 }

    func emitTime(posMs: Int64, durMs: Int64) { onTimeUpdate?(posMs, durMs) }
    func emitEnded() { onEnded?() }
    func emitFailed(_ error: Error? = nil) { onFailed?(error) }
}

@MainActor
private final class FakeSystemSpeech: FanqieSystemSpeechPlaying {
    var onParagraphChanged: ((Int) -> Void)?
    var onChapterFinished: (() -> Void)?

    private(set) var isSpeaking = false
    private(set) var isPaused = false
    private(set) var currentParagraphIndex = 0
    private(set) var spokenFrom: [Int] = []
    private(set) var lastRate: Float = 0

    func speak(_ paragraphs: [String], from index: Int) {
        isSpeaking = true
        isPaused = false
        currentParagraphIndex = index
        spokenFrom.append(index)
        // Mirror NativeTTSPlayer posting exclusivity notification with self as poster.
        NotificationCenter.default.post(name: .myDouyinPlaybackWillStart, object: self)
        onParagraphChanged?(index)
    }

    func pause() {
        guard isSpeaking, !isPaused else { return }
        isPaused = true
    }

    func resume() {
        guard isSpeaking, isPaused else { return }
        isPaused = false
        NotificationCenter.default.post(name: .myDouyinPlaybackWillStart, object: self)
    }

    func stop() {
        isSpeaking = false
        isPaused = false
    }

    func setRate(_ newRate: Float) {
        lastRate = newRate
    }
}
