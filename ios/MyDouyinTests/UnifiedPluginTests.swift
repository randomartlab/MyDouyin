import XCTest
@testable import MyDouyin

/// Every installed plugin, official or from the community, works like a built-in mode: it keeps
/// its own id, sits in the group the core names, routes its cards by what it serves, and shows up
/// in search, the library, accounts and the market.
@MainActor
final class UnifiedPluginTests: XCTestCase {

    /// GET /api/v1/modes as a core with the five official plugins and one community plugin lists them.
    private static let installedPlugins: [CoreModeInfo] = [
        plugin("dongpian", label: "懂片帝", group: "vod_drama", caps: ["home", "catalog", "search", "danmaku", "ai_search", "cookie_auth"]),
        plugin("cctv", label: "央视直播", group: "live_hub", caps: ["home", "catalog", "detail", "search", "suggest"]),
        plugin("radio", label: "网络电台", group: "read_listen", caps: ["home", "catalog", "detail", "search", "audio"]),
        plugin("weread", label: "微信读书", group: "read_listen", caps: ["home", "detail", "search", "reader", "comments", "cookie_auth", "qr_login"]),
        plugin("xhs", label: "小红书", group: "video_community", caps: ["home", "catalog", "search", "cookie_auth", "qr_login", "comments", "comment_post", "interact"], layout: "waterfall"),
        plugin("community.plugin", label: "社区书城", group: "not_a_group", caps: ["home", "reader"]),
    ]

    private static func plugin(_ id: String, label: String, group: String, caps: [String], layout: String = "") -> CoreModeInfo {
        CoreModeInfo(
            id: ModeID(rawValue: id), name: "My\(id)", label: label, group: group, accentColor: "#FF2442",
            ready: true, capabilities: caps, iconUrl: "/api/v1/modes/\(id)/icon", isPlugin: true, layout: layout
        )
    }

    private let dongpian = ModeID.dongpian
    private let cctv = ModeID(rawValue: "cctv")
    private let radio = ModeID(rawValue: "radio")
    private let weread = ModeID(rawValue: "weread")
    private let xhs = ModeID(rawValue: "xhs")
    private let community = ModeID(rawValue: "community.plugin")

    override func setUp() {
        super.setUp()
        ModeRegistry.shared.update(plugins: Self.installedPlugins) { URL(string: "http://127.0.0.1:43210" + $0) }
    }

    override func tearDown() {
        ModeRegistry.shared.reset()
        MockURLProtocol.reset()
        super.tearDown()
    }

    // MARK: - Open ModeID

    func testPluginCardsKeepTheirOwnModeIdThroughTheCore() throws {
        let repository = CoreMediaRepository(client: try makeClient())
        for id in ["cctv", "radio", "xhs", "weread", "community.plugin"] {
            let card = repository.card(CoreMediaCard(source: ModeID(rawValue: id), id: "w1", title: "作品"))
            XCTAssertEqual(card.source.rawValue, id, "\(id) is not folded into another mode")
            XCTAssertNotEqual(card.source, .dongpian)
            XCTAssertEqual(repository.wireCard(card).source.rawValue, id, "detail and play go back to \(id)")
        }
        let decoded = try CoreJSON.decoder().decode(CoreMediaCard.self, from: Data(#"{"source":"community.plugin","id":"b1"}"#.utf8))
        XCTAssertEqual(decoded.source, community)
    }

    func testPluginsTakeTheirNameIconAccountAndSearchFromTheCore() {
        XCTAssertEqual(weread.label, "微信读书")
        XCTAssertTrue(weread.isPlugin)
        XCTAssertEqual(weread.iconURL?.path(), "/api/v1/modes/weread/icon")
        XCTAssertTrue(weread.supportsAccount, "qr_login and cookie_auth sign in")
        XCTAssertTrue(xhs.supportsAccount)
        XCTAssertTrue(dongpian.supportsAccount, "cookie_auth signs in")
        XCTAssertFalse(cctv.supportsAccount, "no login capability")
        XCTAssertFalse(radio.supportsAccount)
        XCTAssertTrue(ModeID.bili.supportsAccount)
        XCTAssertFalse(ModeID.tvbox.supportsAccount)

        XCTAssertTrue(cctv.supportsSearch)
        XCTAssertFalse(community.supportsSearch, "a plugin without search is not a search scope")
        XCTAssertTrue(dongpian.capabilities.contains(.aiSearch))
        XCTAssertFalse(xhs.capabilities.contains(.aiSearch), "AI 找片 only where the plugin declares it")
    }

    // MARK: - Mode deck groups

    func testModeDeckPutsEachPluginInItsCoreGroupAndDropsItOnUninstall() {
        let store = AppStore(repository: MockMediaRepository.shared)
        XCTAssertEqual(store.visibleModes(in: .liveHub), [.live, cctv])
        XCTAssertEqual(store.visibleModes(in: .readListen), [.fanqie, .ximalaya, radio, weread, community],
                       "an unknown group falls back by content: a reader reads and listens")
        XCTAssertEqual(store.visibleModes(in: .videoCommunity), [.bili, .youtube, xhs])
        XCTAssertEqual(store.visibleModes(in: .vodDrama), [.renren, .tvbox, dongpian])

        ModeRegistry.shared.update(plugins: Self.installedPlugins.filter { $0.id != xhs }) { _ in nil }
        XCTAssertEqual(store.visibleModes(in: .videoCommunity), [.bili, .youtube])
        XCTAssertFalse(store.isInstalled(xhs))
    }

    func testUninstallingTheActivePluginReturnsToTheDefaultMode() async throws {
        let client = try makeClient()
        let store = AppStore(repository: MockMediaRepository.shared)
        store.attachCore(state: .stopped, client: client, repository: CoreMediaRepository(client: client))
        store.selectMode(xhs)
        let remaining = Self.installedPlugins.filter { $0.id != xhs }
        MockURLProtocol.route("/api/v1/modes", 200, try CoreJSON.encoder().encode(CoreModesResponse(modes: remaining)))
        MockURLProtocol.route("/api/v1/auth/status", 200, Data(#"{"modes":{}}"#.utf8))

        await store.refreshModeStatuses()

        XCTAssertEqual(store.activeMode, store.settings.defaultMode)
        XCTAssertFalse(store.visibleModes(in: .videoCommunity).contains(xhs))
    }

    // MARK: - Plugin market

    func testMarketOpensEveryInstalledPluginAndListsWhatItDoes() throws {
        var item = CorePluginMarketItem(id: "weread", label: "微信读书", state: "installed", capabilities: Self.installedPlugins[3].capabilities)
        item.installedVersion = "1.0.0"
        let entry = try XCTUnwrap(PluginMarketEntry(wire: item))
        XCTAssertEqual(entry.mode, weread)
        XCTAssertTrue(entry.isInstalled)

        let meta = PluginMarketCell.metaText(for: entry)
        XCTAssertFalse(meta.contains("暂无"), "no plugin is shown as missing a mode page")
        for chip in ["阅读", "搜索", "评论", "扫码登录", "账号登录"] {
            XCTAssertTrue(meta.contains(chip), "\(chip) in \(meta)")
        }

        let store = AppStore(repository: MockMediaRepository.shared)
        XCTAssertTrue(store.openPluginMode(entry.mode))
        XCTAssertEqual(store.activeMode, weread)
        XCTAssertFalse(store.openPluginMode(ModeID(rawValue: "not.installed")))
    }

    // MARK: - Routing by content

    func testCardsOpenThePlayerOrPageForWhatTheirPluginServes() {
        XCTAssertEqual(card(dongpian, aspect: .poster).destination, .player(.longPlayer), "film and drama")
        XCTAssertEqual(card(cctv, aspect: .landscape, live: true).destination, .player(.longPlayer), "a live channel plays at once")
        XCTAssertEqual(card(radio, aspect: .square, live: true).destination, .player(.audio), "a station plays in the audio player")
        XCTAssertEqual(card(weread, aspect: .poster).destination, .player(.reader), "a book opens in the reader")
        XCTAssertEqual(card(community, aspect: .poster).destination, .player(.reader))
        XCTAssertEqual(card(xhs, aspect: .portrait, extra: ["contentKind": .string("gallery")]).destination, .post,
                       "a photo note opens its page")
        XCTAssertEqual(card(xhs, aspect: .portrait).destination, .player(.longPlayer), "a video note plays")
        XCTAssertEqual(card(ModeID(rawValue: "uninstalled.plugin"), aspect: .poster).destination, .player(.longPlayer),
                       "a stale history card of a removed plugin still opens")
    }

    func testBrowseAndSearchDrawPluginCardsLikeBuiltInsOfTheSameKind() {
        typealias Style = BrowseViewController.BrowseStyle
        XCTAssertEqual(Style.of(xhs, firstAspect: .portrait), .waterfall)
        XCTAssertEqual(Style.of(cctv, firstAspect: .landscape), .landscape)
        XCTAssertEqual(Style.of(radio, firstAspect: .square), .audio)
        XCTAssertEqual(Style.of(weread, firstAspect: .poster), .books)
        XCTAssertEqual(Style.of(dongpian, firstAspect: .poster), .poster)
        XCTAssertEqual(Style.of(.bili, firstAspect: .landscape), .landscape)

        XCTAssertEqual(card(radio, aspect: .square).presentation, .audioRow)
        XCTAssertEqual(card(weread, aspect: .poster).presentation, .bookRow)
        XCTAssertEqual(card(cctv, aspect: .landscape, live: true).presentation, .landscape)
        XCTAssertEqual(card(xhs, aspect: .portrait).presentation, .poster)
        XCTAssertEqual(card(.live, aspect: .landscape, live: true).presentation, .liveRoom)
    }

    func testWaterfallStacksEachNoteUnderTheShorterColumnAtItsCoverShape() {
        let frames = BrowseViewController.waterfallFrames(ratios: [0.5, 1, 1, 0.75], columns: 2, width: 208, gutter: 8)
        let text = BrowseViewController.waterfallTextHeight
        XCTAssertEqual(frames.map(\.minX), [0, 108, 108, 0], "the tall first note leaves the right column shorter twice")
        XCTAssertEqual(frames[0].height, 200 + text, accuracy: 0.01)
        XCTAssertEqual(frames[1].height, 100 + text, accuracy: 0.01)
        XCTAssertEqual(frames[2].minY, frames[1].maxY + 12, accuracy: 0.01)

        var note = card(xhs, aspect: .portrait)
        XCTAssertEqual(note.coverRatio, 0.75, accuracy: 0.001, "no measured shape: the card's 3:4")
        note.extra["posterAspect"] = .double(0.6)
        XCTAssertEqual(note.coverRatio, 0.6, accuracy: 0.001)
    }

    func testPhotoNoteReadsAsPicturesThenTextAndAuthorPagesCarryTheToken() throws {
        let repository = CoreMediaRepository(client: try makeClient())
        let wire = try CoreJSON.decoder().decode(CoreDetail.self, from: Data("""
        {"card":{"source":"xhs","id":"n1","title":"春日穿搭","authorId":"u1","extra":{"contentKind":"gallery","authorToken":"tk"}},
         "postBody":{"images":["https://ci.xiaohongshu.com/a.jpg","https://ci.xiaohongshu.com/b.jpg"],
           "blocks":[{"kind":"image","imageIndex":0,"ratio":0.75},{"kind":"image","imageIndex":1,"ratio":0.75},
                     {"kind":"paragraph","runs":[{"text":"今天的穿搭"}]}]},
         "tags":["穿搭"],"collected":true,"followed":false}
        """.utf8))
        let detail = repository.detail(wire)
        let body = try XCTUnwrap(detail.postBody)
        XCTAssertEqual(body.images.count, 2)
        XCTAssertTrue(body.isPhotoNote)
        XCTAssertEqual(body.leadRatio, 0.75)
        XCTAssertEqual(detail.card.source, xhs)
        XCTAssertEqual(detail.card.authorToken, "tk")
        XCTAssertEqual(CoreMediaRepository.authorChannel(authorId: detail.card.creatorId, token: detail.card.authorToken), "author:u1:tk")

        let article = MediaPostBody(title: "", images: [], blocks: [.text(kind: "paragraph", text: "a"), .image(index: 0, ratio: 1)])
        XCTAssertFalse(article.isPhotoNote, "an article with pictures between paragraphs keeps them inline")
    }

    func testLikingANoteAsksThePluginAndShowsItsAnswer() async throws {
        let client = try makeClient()
        let store = AppStore(repository: MockMediaRepository.shared)
        store.attachCore(state: .stopped, client: client, repository: CoreMediaRepository(client: client))
        MockURLProtocol.route("/api/v1/play/interact", 200, Data(#"{"canLike":true,"liked":true,"likeCount":1235}"#.utf8))

        let state = try await store.setLiked(true, card: card(xhs, aspect: .portrait))

        XCTAssertEqual(state.liked, true)
        XCTAssertEqual(state.likeCount, 1235)
        let sent = try XCTUnwrap(MockURLProtocol.captured(path: "/api/v1/play/interact").last)
        let body = try XCTUnwrap(JSONSerialization.jsonObject(with: sent.body) as? [String: Any])
        XCTAssertEqual(body["source"] as? String, "xhs")
        XCTAssertEqual(body["action"] as? String, "like")
        XCTAssertEqual(body["on"] as? Bool, true)
    }

    // MARK: - Reader, library, accounts

    func testReaderPluginsReadAndSaveChaptersThroughTheirOwnMode() async throws {
        let client = try makeClient()
        MockURLProtocol.respond(200, Data(#"{"bookId":"b1","itemId":"c1","title":"第一章","paragraphs":["正文"]}"#.utf8))
        let chapter = try await CoreMediaRepository(client: client).chapter(mode: weread, bookId: "b1", itemId: "")
        XCTAssertEqual(chapter.paragraphs, ["正文"])
        XCTAssertEqual(MockURLProtocol.last?.request.url?.path(), "/api/v1/modes/weread/chapter")

        MockURLProtocol.respond(200, Data(#"{"ok":true}"#.utf8))
        try await client.saveReadProgress(mode: weread, CoreReadProgress(bookId: "b1", itemId: "c1", paragraph: 3))
        XCTAssertEqual(MockURLProtocol.last?.request.httpMethod, "POST")
        XCTAssertEqual(MockURLProtocol.last?.request.url?.path(), "/api/v1/modes/weread/progress")

        _ = try await client.readChapter(mode: .fanqie, book: "fq1")
        XCTAssertEqual(MockURLProtocol.last?.request.url?.path(), "/api/v1/modes/fanqie/chapter", "番茄 reads through the same route")
    }

    func testLibraryGathersEachPluginsOwnShelf() {
        let channels: [ModeID: [ChannelTab]] = [
            weread: [ChannelTab(id: "shelf", title: "书架", kind: .books)],
            radio: [ChannelTab(id: "home", title: "推荐", kind: .audio)],
            ModeID(rawValue: "films"): [ChannelTab(id: "home", title: "首页", kind: .shelves), ChannelTab(id: "mine", title: "我的追剧", kind: .grid)],
        ]
        ModeRegistry.shared.update(plugins: Self.installedPlugins + [Self.plugin("films", label: "片单", group: "vod_drama", caps: ["home"])]) { _ in nil }
        let plugins = ModeRegistry.shared.installedPlugins ?? []

        let bookshelf = LibraryViewController.remoteShelves(for: .bookshelf, plugins: plugins) { channels[$0] ?? [] }
        XCTAssertEqual(bookshelf.map(\.mode), [.fanqie, .ximalaya, weread], "radio has no shelf of its own")
        XCTAssertEqual(bookshelf.last, .init(mode: weread, channelId: "shelf", title: "微信读书 · 书架", style: .books))

        let collections = LibraryViewController.remoteShelves(for: .collections, plugins: plugins) { channels[$0] ?? [] }
        XCTAssertEqual(collections.last?.mode, ModeID(rawValue: "films"))
        XCTAssertEqual(collections.last?.channelId, "mine")
    }

    func testAccountsListEveryPluginThatSignsIn() {
        let accountModes = ModeRegistry.shared.allModes.filter(\.supportsAccount)
        XCTAssertTrue(accountModes.contains(weread))
        XCTAssertTrue(accountModes.contains(xhs))
        XCTAssertTrue(accountModes.contains(dongpian))
        XCTAssertFalse(accountModes.contains(cctv))
        XCTAssertFalse(accountModes.contains(radio))
    }

    // MARK: - Helpers

    private func card(_ source: ModeID, aspect: MediaAspect, live: Bool = false, extra: [String: JSONValue] = [:]) -> MediaCard {
        MediaCard(
            id: "w1", source: source, title: "作品", subtitle: "", author: "作者", authorId: "u1", aspect: aspect,
            badge: "", categoryTag: "", score: "", durationSec: 0, progressSec: 0, episode: 0, totalEpisodes: 0,
            isLive: live, isVertical: false, viewerCountText: "", likeCountText: "", commentCountText: "",
            publishedText: "", artworkMood: .inkPorcelain, artworkMonogram: "作", coverURL: nil, extra: extra
        )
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
