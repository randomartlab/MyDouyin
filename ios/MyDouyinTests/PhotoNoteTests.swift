import XCTest
@testable import MyDouyin

/// A community's photo note opens its own page, laid out as the site's app does it: author and
/// follow on top, the pictures edge to edge, clean text with topics, the comments under it, and a
/// bar to comment, like and collect. None of the series page's sections show on it.
@MainActor
final class PhotoNoteTests: XCTestCase {

    private let xhs = ModeID(rawValue: "xhs")
    private var windows: [UIWindow] = []

    override func setUp() {
        super.setUp()
        MockURLProtocol.reset()
        ModeRegistry.shared.update(plugins: [CoreModeInfo(
            id: xhs, name: "MyXHS", label: "小红书", group: "video_community", accentColor: "#FF2442", ready: true,
            capabilities: ["home", "catalog", "search", "comments", "comment_post", "interact"], isPlugin: true, layout: "waterfall"
        )]) { URL(string: "http://127.0.0.1:43210" + $0) }
    }

    override func tearDown() {
        windows.forEach { $0.isHidden = true }
        windows = []
        ModeRegistry.shared.reset()
        MockURLProtocol.reset()
        super.tearDown()
    }

    // MARK: - Opening

    func testGalleryNoteOpensTheNotePageNotTheSeriesPage() {
        let store = AppStore(repository: MockMediaRepository.shared)
        store.attachCore(state: .unavailable, client: nil, repository: nil)
        let router = AppRouter(store: store)
        func opened(_ open: (UIViewController) -> Void) -> [UIViewController] {
            let nav = UINavigationController(rootViewController: UIViewController())
            show(nav)
            open(nav.viewControllers[0])
            return nav.viewControllers
        }

        let tapped = opened { router.openCard(note(), playlist: [], from: $0) }
        XCTAssertTrue(tapped.last is PhotoNoteViewController, "a tap on a photo note opens the note page")
        XCTAssertFalse(tapped.contains { $0 is MediaDetailViewController })
        XCTAssertTrue(opened { router.openDetail(for: note(), from: $0) }.last is PhotoNoteViewController, "its 详情 menu item too")
        XCTAssertTrue(opened { router.openDetail(for: card(.bili, id: "BV1"), from: $0) }.last is MediaDetailViewController,
                      "a video keeps the series page")
    }

    func testPostThatTurnsOutAPhotoNoteHandsOverToTheNotePage() throws {
        let store = try coreStore()
        MockURLProtocol.route("/api/v1/modes/bili/detail", 200, Data("""
        {"card":{"source":"bili","id":"dyn:5","title":"图文动态","author":"UP"},
         "postBody":{"images":["https://i0.hdslb.com/a.jpg"],"blocks":[{"kind":"image","imageIndex":0},{"kind":"paragraph","runs":[{"text":"今天"}]}]}}
        """.utf8))
        let nav = UINavigationController(rootViewController: UIViewController())
        show(nav)
        AppRouter(store: store).openCard(card(.bili, id: "dyn:5"), playlist: [], from: nav.viewControllers[0])
        XCTAssertTrue(nav.viewControllers.last is MediaDetailViewController, "a Bilibili post opens its page")
        XCTAssertTrue(waitUntil { nav.viewControllers.last is PhotoNoteViewController },
                      "its pictures-then-text body reads as a note")
        XCTAssertEqual(nav.viewControllers.count, 2, "the note page takes the post page's place")
    }

    // MARK: - Text

    func testCleanNoteBodyDropsTopicMarkupAndKeepsTopics() {
        XCTAssertEqual(cleanNoteBody("今天去了#上海美食[话题]# #探店[话题]#"), "今天去了#上海美食 #探店")
        XCTAssertEqual(cleanNoteBody("#穿搭[话题]#好看"), "#穿搭 好看", "a glued topic ends at its name")
        XCTAssertEqual(cleanNoteBody("第一行\n#春天[话题]#\n"), "第一行\n#春天")
        XCTAssertEqual(cleanNoteBody("没有话题的正文"), "没有话题的正文")

        let text = cleanNoteBody("今天去了#上海美食[话题]# #探店[话题]#，C# 入门")
        XCTAssertFalse(text.contains("[话题]"))
        XCTAssertEqual(noteTopics(in: text).map(\.name), ["上海美食", "探店"], "C# is no topic; punctuation ends one")
        let first = noteTopics(in: text)[0]
        XCTAssertEqual((text as NSString).substring(with: first.range), "#上海美食")

        XCTAssertEqual(extraNoteTopics(["上海美食", "#春天", "探店[话题]#", "春天", " "], shown: ["上海美食", "探店"]), ["春天"],
                       "only tags the text does not show, once")
        XCTAssertNil(noteTitle("春日穿搭", body: "春日穿搭\n今天"), "a title the text opens with shows once")
        XCTAssertEqual(noteTitle("春日穿搭", body: "今天"), "春日穿搭")
    }

    func testSiteEmotesInTextBecomePictures() throws {
        let url = try XCTUnwrap(URL(string: "https://example.com/cry.png"))
        let table = noteEmoteTable([EmotePackageItem(id: "xhs", title: "小红书", emotes: [EmoteItem(text: "[哭惹R]", url: url)])])
        let runs = noteSegments("好看[哭惹R]！[不认识]", emotes: table)
        XCTAssertEqual(runs.map(\.kind), [.text, .emote, .text])
        XCTAssertEqual(runs[1].url, url)
        XCTAssertEqual(runs.map(\.text).joined(), "好看[哭惹R]！[不认识]")
        XCTAssertTrue(noteSegments("没有表情", emotes: table).isEmpty)
    }

    // MARK: - The page

    func testNotePageShowsAuthorPicturesTextCommentsAndBar() throws {
        let store = try coreStore()
        serveNote()
        let (nav, page) = openNote(store)

        XCTAssertTrue(waitUntil { self.texts(in: nav, page).contains("共 25 条评论") }, "\(texts(in: nav, page))")
        XCTAssertEqual(MockURLProtocol.captured(path: "/api/v1/modes/xhs/comments").count, 1, "the first comment page loads as the page opens")

        let all = texts(in: nav, page)
        XCTAssertTrue(all.contains("小红"), "the author is in the top bar")
        XCTAssertTrue(all.contains("关注"))
        XCTAssertTrue(all.contains("春日穿搭"), "the title")
        let body = try XCTUnwrap(view("note.body", in: page) as? UILabel).text ?? ""
        XCTAssertEqual(body, "今天的穿搭 #春日穿搭 #OOTD")
        XCTAssertEqual(all.filter { $0.contains("#OOTD") }.count, 1, "a topic the text shows is not printed again")
        XCTAssertTrue(all.contains("#上海"), "a tag the text lacks is a topic chip")
        XCTAssertTrue(all.contains("3天前 上海"), "publish time and place")
        XCTAssertEqual((view("note.gallery.counter", in: page) as? UILabel)?.text, "1/3")
        XCTAssertEqual((view("note.gallery.dots", in: page) as? UIPageControl)?.numberOfPages, 3)
        XCTAssertNotNil(view("note.comment.c1", in: page))
        XCTAssertNotNil(view("note.comment.c2", in: page))
        XCTAssertTrue(all.contains("谢谢"), "a comment's replies show under it")
        XCTAssertTrue(all.contains("说点什么…"))
        XCTAssertEqual(view("note.like", in: page)?.accessibilityValue, "9")
        XCTAssertEqual(view("note.collect", in: page)?.accessibilityValue, "3")
        XCTAssertEqual(view("note.commentButton", in: page)?.accessibilityValue, "25")
        for series in ["选集", "演员", "查看全部剧评", "剧评", "正序"] {
            XCTAssertFalse(all.contains { $0.contains(series) }, "\(series) is the series page's, not a note's")
        }

        page.view.layoutIfNeeded()
        let gallery = try XCTUnwrap(view("note.gallery", in: page))
        XCTAssertEqual(gallery.bounds.width, page.view.bounds.width, accuracy: 0.5, "the pictures run edge to edge")
    }

    func testSinglePictureShowsNoCounter() throws {
        let store = try coreStore()
        serveNote(images: 1)
        let (nav, page) = openNote(store)
        XCTAssertTrue(waitUntil { self.texts(in: nav, page).contains("共 25 条评论") })
        XCTAssertTrue(try XCTUnwrap(view("note.gallery.counter", in: page)).isHidden)
        XCTAssertTrue(try XCTUnwrap(view("note.gallery.dots", in: page)).isHidden)
    }

    func testLikeCollectAndFollowFlipAtOnceAndBackOnRefusal() throws {
        let store = try coreStore()
        serveNote()
        let (nav, page) = openNote(store)
        XCTAssertTrue(waitUntil { self.texts(in: nav, page).contains("共 25 条评论") })
        let interact = "/api/v1/play/interact"

        MockURLProtocol.route(interact, 200, Data(#"{"canLike":true,"liked":true,"likeCount":42}"#.utf8))
        let like = try XCTUnwrap(view("note.like", in: page) as? UIControl)
        like.sendActions(for: .touchUpInside)
        XCTAssertEqual(like.accessibilityValue, "10", "the heart counts at once")
        XCTAssertEqual(like.accessibilityLabel, "取消点赞")
        XCTAssertTrue(waitUntil { like.accessibilityValue == "42" }, "then shows the site's count")
        let sent = try body(of: XCTUnwrap(MockURLProtocol.captured(path: interact).last))
        XCTAssertEqual(sent["action"] as? String, "like")
        XCTAssertEqual(sent["on"] as? Bool, true)
        XCTAssertEqual(sent["id"] as? String, "n1")
        XCTAssertEqual(sent["source"] as? String, "xhs")

        MockURLProtocol.route(interact, 401, try fixture("errorBody"))
        let collect = try XCTUnwrap(view("note.collect", in: page) as? UIControl)
        collect.sendActions(for: .touchUpInside)
        XCTAssertEqual(collect.accessibilityLabel, "取消收藏", "the star fills at once")
        XCTAssertEqual(collect.accessibilityValue, "4")
        XCTAssertTrue(waitUntil { collect.accessibilityLabel == "收藏" }, "a refusal empties it again")
        XCTAssertEqual(collect.accessibilityValue, "3")
        XCTAssertEqual(try body(of: XCTUnwrap(MockURLProtocol.captured(path: interact).last))["action"] as? String, "collect")

        let follow = try XCTUnwrap(page.navigationItem.rightBarButtonItems?.compactMap { $0.customView as? UIButton }
            .first { $0.accessibilityIdentifier == "note.follow" })
        MockURLProtocol.route(interact, 200, Data(#"{"canFollow":true,"followed":true}"#.utf8))
        follow.sendActions(for: .touchUpInside)
        XCTAssertEqual(title(of: follow), "已关注", "following shows at once")
        XCTAssertTrue(waitUntil { MockURLProtocol.captured(path: interact).count == 3 })
        let followSent = try body(of: XCTUnwrap(MockURLProtocol.captured(path: interact).last))
        XCTAssertEqual(followSent["action"] as? String, "follow")
        XCTAssertEqual(followSent["authorId"] as? String, "u1")
        spin(0.3)
        XCTAssertEqual(title(of: follow), "已关注")

        MockURLProtocol.route(interact, 401, try fixture("errorBody"))
        follow.sendActions(for: .touchUpInside)
        XCTAssertEqual(title(of: follow), "关注")
        XCTAssertTrue(waitUntil { self.title(of: follow) == "已关注" }, "a refused unfollow keeps following")
    }

    func testCommentsPostInPlaceAndRepliesUnfoldUnderTheirComment() throws {
        let store = try coreStore()
        serveNote()
        let (nav, page) = openNote(store)
        XCTAssertTrue(waitUntil { self.texts(in: nav, page).contains("共 25 条评论") })
        let comments = "/api/v1/modes/xhs/comments"

        MockURLProtocol.route(comments, 200, Data("""
        {"items":[{"id":"r2","author":"阿木","text":"同问","replyTo":"阿花"}],"nextCursor":"","hasMore":false}
        """.utf8))
        let more = try XCTUnwrap(view("note.comment.c1.more", in: page) as? UIControl)
        more.sendActions(for: .touchUpInside)
        XCTAssertTrue(waitUntil { self.texts(in: nav, page).contains("同问") }, "the next replies unfold under 阿花's comment")
        let query = URLComponents(url: try XCTUnwrap(MockURLProtocol.captured(path: comments).last?.request.url), resolvingAgainstBaseURL: false)?
            .queryItems ?? []
        XCTAssertTrue(query.contains(URLQueryItem(name: "replyId", value: "c1")))
        XCTAssertTrue(texts(in: nav, page).contains("谢谢"), "the replies it had stay")

        MockURLProtocol.route(comments, 200, Data(#"{"id":"c9","author":"我","text":"真好看","timeText":"刚刚"}"#.utf8))
        try XCTUnwrap(view("note.compose", in: page) as? UIControl).sendActions(for: .touchUpInside)
        let field = try XCTUnwrap(view("note.input", in: page) as? UITextField)
        XCTAssertFalse(try XCTUnwrap(field.superview?.superview).isHidden, "说点什么… opens the comment field")
        field.text = "真好看"
        field.sendActions(for: .editingChanged)
        try XCTUnwrap(view("note.send", in: page) as? UIControl).sendActions(for: .touchUpInside)
        XCTAssertTrue(waitUntil { self.texts(in: nav, page).contains("共 26 条评论") }, "\(texts(in: nav, page))")
        let posted = try body(of: XCTUnwrap(MockURLProtocol.captured(path: comments).last))
        XCTAssertEqual(posted["text"] as? String, "真好看")
        XCTAssertEqual(posted["id"] as? String, "n1")
        XCTAssertNil(posted["replyId"] as? String, "a comment on the note answers no one")
        let stack = try XCTUnwrap(view("note.comments", in: page) as? UIStackView)
        XCTAssertEqual(stack.arrangedSubviews.first?.accessibilityIdentifier, "note.comment.c9", "the new comment heads the list")
        XCTAssertEqual(view("note.commentButton", in: page)?.accessibilityValue, "26")
    }

    func testNoCommentsInvitesTheFirstOne() throws {
        let store = try coreStore()
        serveNote(commentsJSON: #"{"items":[],"nextCursor":"","hasMore":false,"canPost":true}"#, commentCount: 0)
        let (nav, page) = openNote(store)
        XCTAssertTrue(waitUntil { self.texts(in: nav, page).contains("还没有评论，快来抢沙发") }, "\(texts(in: nav, page))")
        XCTAssertTrue(texts(in: nav, page).contains("评论"))
    }

    // MARK: - Helpers

    private func coreStore() throws -> AppStore {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [MockURLProtocol.self]
        let client = try CoreClient(
            endpoint: CoreEndpoint(apiBaseUrl: "http://127.0.0.1:43210", token: "test-token"),
            configuration: configuration
        )
        let store = AppStore(repository: MockMediaRepository.shared)
        store.attachCore(state: .stopped, client: client, repository: CoreMediaRepository(client: client))
        return store
    }

    /// The core's detail of note n1 (with the series fields a plugin also sends) and its first comment page.
    private func serveNote(images: Int = 3, commentsJSON: String? = nil, commentCount: Int = 25) {
        let urls = (0..<images).map { "\"https://ci.example/\($0).jpg\"" }.joined(separator: ",")
        let blocks = (0..<images).map { #"{"kind":"image","imageIndex":\#($0),"ratio":0.75}"# }.joined(separator: ",")
        MockURLProtocol.route("/api/v1/modes/xhs/detail", 200, Data("""
        {"card":{"source":"xhs","id":"n1","title":"春日穿搭","author":"小红","authorId":"u1","aspect":"3:4",
          "extra":{"contentKind":"gallery","authorToken":"tk","likeCount":9,"collectCount":3,"commentCount":\(commentCount),
                   "liked":false,"pubTime":"3天前","location":"上海"}},
         "postBody":{"title":"春日穿搭","images":[\(urls)],
           "blocks":[\(blocks),{"kind":"paragraph","runs":[{"text":"今天的穿搭 #春日穿搭[话题]# #OOTD[话题]#"}]}]},
         "tags":["春日穿搭","OOTD","上海"],"actors":["小红"],
         "routes":[{"id":"r","name":"线路","episodes":[{"id":"n1","title":"1"}]}],
         "canCollect":true,"collected":false,"canFollow":true,"followed":false}
        """.utf8))
        MockURLProtocol.route("/api/v1/modes/xhs/comments", 200, Data((commentsJSON ?? """
        {"items":[{"id":"c1","author":"阿花","text":"好看","timeText":"2026-12-02 10:00","location":"北京","likeCount":5,"replyCount":3,
                   "replies":[{"id":"r1","author":"小红","text":"谢谢","timeText":"2026-12-02 11:00"}]},
                  {"id":"c2","author":"阿草","text":"求链接"}],
         "nextCursor":"","hasMore":false,"canPost":true,"total":25}
        """).utf8))
    }

    private func openNote(_ store: AppStore) -> (UINavigationController, PhotoNoteViewController) {
        let nav = UINavigationController(rootViewController: UIViewController())
        show(nav)
        AppRouter(store: store).openCard(note(), playlist: [], from: nav.viewControllers[0])
        let page = nav.viewControllers.last as! PhotoNoteViewController
        spin(0.6)
        return (nav, page)
    }

    private func show(_ root: UIViewController) {
        // A window joins the host app's scene, or UIKit never puts it on screen nor runs a push.
        let window: UIWindow
        if let scene = UIApplication.shared.connectedScenes.compactMap({ $0 as? UIWindowScene }).first {
            window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 402, height: 874)
        } else {
            window = UIWindow(frame: CGRect(x: 0, y: 0, width: 402, height: 874))
        }
        window.rootViewController = root
        window.makeKeyAndVisible()
        windows.append(window)
        spin(0.2) // on screen before anything is tapped, as a reader's tap would be
    }

    private func note() -> MediaCard {
        card(xhs, id: "n1", title: "春日穿搭", author: "小红", authorId: "u1",
             extra: ["contentKind": .string("gallery"), "authorToken": .string("tk"), "likeCount": .int(9)])
    }

    private func card(
        _ source: ModeID, id: String, title: String = "标题", author: String = "", authorId: String = "", extra: [String: JSONValue] = [:]
    ) -> MediaCard {
        MediaCard(
            id: id, source: source, title: title, subtitle: "", author: author, authorId: authorId, aspect: .portrait,
            badge: "", categoryTag: "", score: "", durationSec: 0, progressSec: 0, episode: 0, totalEpisodes: 0,
            isLive: false, isVertical: false, viewerCountText: "", likeCountText: "", commentCountText: "",
            publishedText: "", artworkMood: .inkPorcelain, artworkMonogram: "", coverURL: URL(string: "https://ci.example/cover.jpg"),
            extra: extra
        )
    }

    private func spin(_ seconds: TimeInterval) {
        RunLoop.main.run(until: Date().addingTimeInterval(seconds))
    }

    private func waitUntil(timeout: TimeInterval = 5, _ condition: () -> Bool) -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while !condition(), Date() < deadline { spin(0.02) }
        return condition()
    }

    private func view(_ identifier: String, in page: UIViewController) -> UIView? {
        func search(_ view: UIView) -> UIView? {
            if view.accessibilityIdentifier == identifier { return view }
            for sub in view.subviews { if let hit = search(sub) { return hit } }
            return nil
        }
        return search(page.view)
    }

    /// Every visible text on the page and its bars, as the reader sees it.
    private func texts(in nav: UINavigationController, _ page: PhotoNoteViewController) -> [String] {
        var out: [String] = []
        func collect(_ view: UIView) {
            guard !view.isHidden else { return }
            if let label = view as? UILabel, let text = label.text, !text.isEmpty { out.append(text) }
            if let field = view as? UITextField, let placeholder = field.placeholder { out.append(placeholder) }
            if let button = view as? UIButton, let text = title(of: button), !text.isEmpty { out.append(text) }
            view.subviews.forEach(collect)
        }
        collect(page.view)
        let items = (page.navigationItem.leftBarButtonItems ?? []) + (page.navigationItem.rightBarButtonItems ?? [])
        items.compactMap(\.customView).forEach(collect)
        return out
    }

    private func title(of button: UIButton) -> String? {
        if let attributed = button.configuration?.attributedTitle { return String(attributed.characters) }
        return button.configuration?.title ?? button.title(for: .normal)
    }

    private func body(of captured: MockURLProtocol.Captured) throws -> [String: Any] {
        try XCTUnwrap(JSONSerialization.jsonObject(with: captured.body) as? [String: Any])
    }

    private func fixture(_ key: String) throws -> Data {
        let url = try XCTUnwrap(Bundle(for: Self.self).url(forResource: "contract_fixtures", withExtension: "json"))
        let root = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(contentsOf: url)) as? [String: Any])
        return try JSONSerialization.data(withJSONObject: try XCTUnwrap(root[key]))
    }
}
