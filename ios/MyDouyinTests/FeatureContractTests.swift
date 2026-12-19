import XCTest
@testable import MyDouyin

/// Comment posting, offline downloads and companion QR pairing: the wire shapes shared with the
/// Go core, where offline playback reads its file from, and every QR form a desktop may show.
final class FeatureContractTests: XCTestCase {

    // MARK: - Companion pairing QR

    func testPairQRParsesEveryForm() {
        let full = CompanionPairQRPayload(host: "192.168.1.10", port: 43220, code: "123456", name: "书房电脑")
        XCTAssertEqual(CompanionPairQRParser.parse("mydouyin://pair?host=192.168.1.10&port=43220&code=123456&name=%E4%B9%A6%E6%88%BF%E7%94%B5%E8%84%91"), full)
        XCTAssertEqual(CompanionPairQRParser.parse(#"{"host":"192.168.1.10","port":43220,"code":"123456","name":"书房电脑"}"#), full)
        XCTAssertEqual(CompanionPairQRParser.parse(#" {"host":"192.168.1.10","port":"43220","code":123456,"name":"书房电脑"} "#), full)

        let plain = CompanionPairQRPayload(host: "192.168.1.10", port: 43221, code: "654321")
        XCTAssertEqual(CompanionPairQRParser.parse("http://192.168.1.10:43221/pair?code=654321"), plain)
        XCTAssertEqual(CompanionPairQRParser.parse("https://example.com/pair?host=192.168.1.10&port=43221&code=654321"), plain)
        XCTAssertEqual(CompanionPairQRParser.parse("192.168.1.10:43221/654321"), plain)
        XCTAssertEqual(CompanionPairQRParser.parse("192.168.1.10:43221?code=654321"), plain)
        XCTAssertEqual(CompanionPairQRParser.parse("192.168.1.10:43221#654321"), plain)

        XCTAssertEqual(CompanionPairQRParser.parse("[fd7a:115c::1]:43221/654321"), CompanionPairQRPayload(host: "fd7a:115c::1", port: 43221, code: "654321"))
        XCTAssertEqual(CompanionPairQRParser.parse("nas.local/654321"), CompanionPairQRPayload(host: "nas.local", port: 43220, code: "654321"), "the port defaults to 43220")
        XCTAssertEqual(CompanionPairQRParser.parse("mydouyin://pair?host=nas.local&code=654321")?.port, 43220)
    }

    func testPairQRBareCodeLeavesThePeerOpen() throws {
        let payload = try XCTUnwrap(CompanionPairQRParser.parse("\n012345 "))
        XCTAssertTrue(payload.isCodeOnly)
        XCTAssertEqual(payload.code, "012345")
        XCTAssertEqual(payload.port, 43220)
        XCTAssertFalse(try XCTUnwrap(CompanionPairQRParser.parse("10.0.0.2:43220/012345")).isCodeOnly)
    }

    func testPairQRRejectsWhatIsNotAPairingCode() {
        for raw in [
            "", "12345", "1234567", "12345a", "１２３４５６",
            "https://www.douyin.com/video/7300000000000000000",
            "mydouyin://pair?host=10.0.0.2&code=12345",
            "mydouyin://pair?code=123456",
            "ftp://10.0.0.2/123456",
            "10.0.0.2:99999/123456",
            "10.0.0.2:43220",
            #"{"host":"10.0.0.2","port":43220}"#,
            #"{"code":"123456"}"#,
            "bad host!:43220/123456",
        ] {
            XCTAssertNil(CompanionPairQRParser.parse(raw), raw)
        }
    }

    // MARK: - Opening a card

    func testTappedCardsPlayAtOnce() {
        XCTAssertEqual(card(.bili).destination, .player(.longPlayer))
        XCTAssertEqual(card(.bili, id: "ugc_season:42", totalEpisodes: 30).destination, .player(.longPlayer), "a collection plays its first video")
        XCTAssertEqual(card(.renren, totalEpisodes: 24).destination, .player(.longPlayer))
        XCTAssertEqual(card(.tvbox).destination, .player(.longPlayer))
        XCTAssertEqual(card(.hongguo, totalEpisodes: 80).destination, .player(.dramaBinge))
        XCTAssertEqual(card(.douyin).destination, .player(.shortFeed))
        XCTAssertEqual(card(.fanqie).destination, .player(.reader))
        XCTAssertEqual(card(.ximalaya).destination, .player(.audio))
    }

    func testCardsWithNothingToPlayGoElsewhere() {
        let user = card(.douyin, id: "user:MS4w")
        XCTAssertEqual(user.destination, .creator)
        XCTAssertEqual(user.creatorId, "MS4w")
        XCTAssertEqual(card(.bili, extra: ["kind": .string("user")]).destination, .creator)
        XCTAssertEqual(card(.bili, id: "dyn:9").destination, .post)
        let note = card(.dongpian, extra: ["contentKind": .string("gallery"), "authorToken": .string("tk")])
        XCTAssertEqual(note.destination, .post, "a plugin's photo note opens its post, not a player")
        XCTAssertEqual(note.authorToken, "tk")
        XCTAssertEqual(card(.dongpian, extra: ["contentKind": .string("video")]).destination, .player(.longPlayer))
        XCTAssertEqual(card(.hongguo, extra: ["reservationOnly": .bool(true)]).destination, .upcoming)
    }

    func testStartEpisodeLeavesASeriesToItsResumePoint() {
        XCTAssertEqual(card(.bili).startEpisodeIndex, 0, "a single video starts at once")
        XCTAssertNil(card(.renren, totalEpisodes: 24).startEpisodeIndex, "the detail names the episode left off at")
        XCTAssertEqual(card(.renren, episode: 5, totalEpisodes: 24).startEpisodeIndex, 4, "a history card knows its episode")
    }

    func testSeasonCardPlaysThatSeason() {
        let show = card(.renren, id: "s1", totalEpisodes: 10)
        let detail = MediaDetailData(
            card: show, seriesTitle: "", seriesMeta: "", studioName: "", description: "", year: "", area: "",
            tags: [], actors: [], castMembers: [], seasons: [], activeSeasonIndex: 0, originalNovelCard: nil,
            routes: [], resumeRouteId: "", resumeEpisodeIndex: 0, resumePositionSec: 0,
            collected: false, followed: false, related: [], comments: []
        )
        let second = SeasonItem(
            seasonNumber: 2, label: "第 2 季", title: "", episodeCount: 12, score: "", ratingCountText: "",
            heatValueText: "", heatLabel: "", collectCountText: "", description: "", mood: .inkPorcelain,
            monogram: "", episodes: [], seriesId: "s2"
        )
        XCTAssertEqual(detail.card(for: second).id, "s2")
        XCTAssertEqual(detail.card(for: second).totalEpisodes, 12)
        var first = second
        first.seriesId = "s1"
        XCTAssertEqual(detail.card(for: first), show, "the detail's own season is its own card")
    }

    private func card(
        _ source: ModeID, id: String = "1", episode: Int = 0, totalEpisodes: Int = 0, extra: [String: JSONValue] = [:]
    ) -> MediaCard {
        MediaCard(
            id: id, source: source, title: "标题", subtitle: "", author: "", authorId: "", aspect: .landscape,
            badge: "", categoryTag: "", score: "", durationSec: 0, progressSec: 0, episode: episode,
            totalEpisodes: totalEpisodes, isLive: false, isVertical: false, viewerCountText: "", likeCountText: "",
            commentCountText: "", publishedText: "", artworkMood: .inkPorcelain, artworkMonogram: "", coverURL: nil,
            extra: extra
        )
    }

    // MARK: - Reader pages

    @MainActor
    func testChapterPagesCoverTheTextOnceInOrder() {
        let font = UIFont.systemFont(ofSize: 18)
        let paragraphs = (0..<40).map { "第\($0)段" + String(repeating: "这是一段用来分页的正文。", count: 6) }
        var starts: [Int] = []
        let text = NSMutableAttributedString()
        for paragraph in paragraphs {
            if text.length > 0 { text.append(NSAttributedString(string: "\n")) }
            starts.append(text.length)
            text.append(NSAttributedString(string: paragraph, attributes: [.font: font]))
        }
        let pages = ChapterPages(text: text, paragraphStarts: starts, pageSize: CGSize(width: 340, height: 600), background: .white)

        XCTAssertGreaterThan(pages.count, 3, "40 long paragraphs do not fit one phone page")
        var next = 0
        for page in 0..<pages.count {
            let range = pages.characterRange(of: page)
            XCTAssertEqual(range.location, next, "page \(page) starts where page \(page - 1) stopped")
            XCTAssertGreaterThan(range.length, 0)
            next = NSMaxRange(range)
        }
        XCTAssertEqual(next, text.length, "the pages end on the chapter's last character")

        let middle = pages.characterRange(of: 2).location + 3
        XCTAssertEqual(pages.index(for: .character(middle)), 2)
        XCTAssertEqual(pages.index(for: .last), pages.count - 1)
        let resumePage = pages.index(for: .paragraph(30))
        XCTAssertTrue(NSLocationInRange(starts[30], pages.characterRange(of: resumePage)), "a resume paragraph opens on its page")
        XCTAssertEqual(pages.paragraph(containing: starts[30] + 5), 30)
    }

    // MARK: - Comments

    func testCommentPageCanPostDefaultsToReadOnly() throws {
        let open = try CoreJSON.decoder().decode(CoreCommentPage.self, from: Data(#"{"items":null,"canPost":true}"#.utf8))
        XCTAssertTrue(open.canPost)
        XCTAssertEqual(open.items, [])
        let old = try CoreJSON.decoder().decode(CoreCommentPage.self, from: Data(#"{"items":[],"nextCursor":"c","hasMore":true}"#.utf8))
        XCTAssertFalse(old.canPost, "a core without canPost reads as read-only")
    }

    func testPostCommentSendsTheReplyTargetOnly() async throws {
        let client = try makeClient()
        MockURLProtocol.respond(200, Data(#"{"id":"c9","author":"我","text":"好看","replies":null}"#.utf8))
        let posted = try await client.postComment(mode: "douyin", id: "7300", text: "好看", replyId: "c1")
        XCTAssertEqual(posted.id, "c9")
        XCTAssertEqual(posted.replies, [])

        let captured = try XCTUnwrap(MockURLProtocol.last)
        XCTAssertEqual(captured.request.httpMethod, "POST")
        XCTAssertEqual(captured.request.url?.path(), "/api/v1/modes/douyin/comments")
        let body = try XCTUnwrap(JSONSerialization.jsonObject(with: captured.body) as? [String: Any])
        XCTAssertEqual(body["id"] as? String, "7300")
        XCTAssertEqual(body["text"] as? String, "好看")
        XCTAssertEqual(body["replyId"] as? String, "c1")
        XCTAssertNil(body["replyToReplyId"], "an unset reply target is left out")
    }

    // MARK: - Downloads

    func testDownloadItemDecodesAndDefaultsMissingFields() throws {
        let items = try CoreJSON.decoder().decode(CoreDownloadsResponse.self, from: Data("""
        {"items":[
          {"jobId":"j1","source":"bili","id":"BV1","title":"第一集","episodeIndex":2,"episodeId":"ep3",
           "mediaType":"video","streamType":"hls","status":"downloading","progress":0.42,
           "bytesDone":4200,"bytesTotal":10000,"filePath":"","fileUrl":"/api/v1/downloads/j1/index.m3u8",
           "error":null,"createdAt":"2026-12-14T10:00:00Z","updatedAt":"2026-12-14T10:01:00Z"},
          {"jobId":"j2","status":"completed"},
          {"jobId":"j3","status":"canceled"},
          {"jobId":"j4","status":"failed","error":"403"}
        ]}
        """.utf8)).items
        let first = items[0]
        XCTAssertEqual(first.source.rawValue, "bili")
        XCTAssertEqual(first.episodeIndex, 2)
        XCTAssertEqual(first.progress, 0.42)
        XCTAssertEqual(first.bytesTotal, 10000)
        XCTAssertEqual(first.error, "", "null reads as empty")
        XCTAssertEqual(items[1].title, "", "missing fields read as empty")
        XCTAssertEqual(items.map(\.phase), [.active, .completed, .failed, .failed])
    }

    func testDownloadRoutes() async throws {
        let client = try makeClient()
        MockURLProtocol.respond(200, Data(#"{"jobId":"j1","status":"queued"}"#.utf8))
        let queued = try await client.enqueueDownload(CoreDownloadRequest(source: "youtube", id: "v1", episodeIndex: 1, quality: "1080"))
        XCTAssertEqual(queued.jobId, "j1")
        var captured = try XCTUnwrap(MockURLProtocol.last)
        XCTAssertEqual(captured.request.httpMethod, "POST")
        XCTAssertEqual(captured.request.url?.path(), "/api/v1/downloads")
        let body = try XCTUnwrap(JSONSerialization.jsonObject(with: captured.body) as? [String: Any])
        XCTAssertEqual(body["source"] as? String, "youtube")
        XCTAssertEqual(body["episodeIndex"] as? Int, 1)
        XCTAssertEqual(body["quality"] as? String, "1080")

        MockURLProtocol.respond(200, Data(#"{"items":null}"#.utf8))
        let listed = try await client.downloads()
        XCTAssertEqual(listed, [])
        XCTAssertEqual(MockURLProtocol.last?.request.url?.path(), "/api/v1/downloads")

        MockURLProtocol.respond(200, Data())
        try await client.cancelDownload(jobId: "j1")
        captured = try XCTUnwrap(MockURLProtocol.last)
        XCTAssertEqual("\(captured.request.httpMethod ?? "") \(captured.request.url?.path() ?? "")", "POST /api/v1/downloads/j1/cancel")
        try await client.retryDownload(jobId: "j1")
        captured = try XCTUnwrap(MockURLProtocol.last)
        XCTAssertEqual("\(captured.request.httpMethod ?? "") \(captured.request.url?.path() ?? "")", "POST /api/v1/downloads/j1/retry")
        try await client.deleteDownload(jobId: "j1")
        captured = try XCTUnwrap(MockURLProtocol.last)
        XCTAssertEqual("\(captured.request.httpMethod ?? "") \(captured.request.url?.path() ?? "")", "DELETE /api/v1/downloads/j1")
    }

    func testDownloadSendsTheSiteCoverNotTheCoreProxy() throws {
        let client = try makeClient()
        let site = "https://p3.douyinpic.com/a.heic?x=1&y=2"
        XCTAssertEqual(client.rawImageURL(client.imageURL(for: site, source: "douyin")), site)
        XCTAssertEqual(client.rawImageURL(URL(string: site)), site)
        XCTAssertEqual(client.rawImageURL(nil), "")
    }

    // MARK: - Offline playback

    func testOfflinePlaybackPrefersTheFileOnDisk() throws {
        let file = FileManager.default.temporaryDirectory.appending(path: "offline-\(UUID().uuidString).mp4")
        try Data("mp4".utf8).write(to: file)
        defer { try? FileManager.default.removeItem(at: file) }
        let repository = CoreMediaRepository(client: try makeClient())

        var item = CoreDownloadItem(jobId: "j1", source: "bili", id: "BV1", title: "第一集", mediaType: "video",
                                    streamType: "progressive", status: "completed", filePath: file.path,
                                    fileUrl: "/api/v1/downloads/j1/file")
        let session = try XCTUnwrap(repository.offlineSession(item))
        XCTAssertEqual(session.streamURL, file)
        XCTAssertEqual(session.streamKind, .progressive)
        XCTAssertEqual(session.sessionId, "", "no core play session to close")
        XCTAssertEqual(session.card.extra["offlineJobId"], .string("j1"))
        XCTAssertNotNil(item.localFile(), "a progressive file on disk can be exported")

        item.filePath = file.path + ".gone"
        let fallback = try XCTUnwrap(repository.offlineSession(item)?.streamURL)
        XCTAssertEqual(fallback.path(), "/api/v1/downloads/j1/file", "a missing file falls back to the core's copy")
        XCTAssertEqual(fallback.host(), "127.0.0.1")
        XCTAssertTrue(fallback.query()?.contains("token=test-token") ?? false)
        XCTAssertNil(item.localFile(), "nothing to export once the file is gone")
    }

    func testOfflinePlaybackOfAnHLSBundleUsesTheCoreURL() throws {
        let repository = CoreMediaRepository(client: try makeClient())
        let hls = CoreDownloadItem(jobId: "j2", source: "youtube", id: "v1", mediaType: "video", streamType: "hls",
                                   status: "completed", fileUrl: "/api/v1/downloads/j2/index.m3u8")
        let session = try XCTUnwrap(repository.offlineSession(hls))
        XCTAssertEqual(session.streamURL?.path(), "/api/v1/downloads/j2/index.m3u8")
        XCTAssertEqual(session.streamKind, .hls)

        XCTAssertNil(repository.offlineSession(CoreDownloadItem(jobId: "j3", streamType: "hls", status: "downloading", fileUrl: "/x.m3u8")),
                     "an unfinished job does not play")
        XCTAssertNil(repository.offlineSession(CoreDownloadItem(jobId: "j4", streamType: "progressive", status: "completed", filePath: "/nope.mp4")),
                     "nothing on disk and no core copy")
    }

    // MARK: - Helpers

    override func tearDown() {
        MockURLProtocol.reset()
        super.tearDown()
    }

    private func makeClient() throws -> CoreClient {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [MockURLProtocol.self]
        return try CoreClient(
            endpoint: CoreEndpoint(apiBaseUrl: "http://127.0.0.1:43210", token: "test-token"),
            configuration: configuration
        )
    }
}
