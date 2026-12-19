import UIKit

final class SceneDelegate: UIResponder, UIWindowSceneDelegate {

    var window: UIWindow?
    private var router: AppRouter?
    private var settingsObserver: NSObjectProtocol?

    func scene(
        _ scene: UIScene,
        willConnectTo session: UISceneSession,
        options connectionOptions: UIScene.ConnectionOptions
    ) {
        guard let windowScene = scene as? UIWindowScene else { return }

        AppPlatformChrome.configureWindowScene(windowScene)

        let store = AppStore.shared
        AudioPlaybackManager.shared.install()
        store.bootstrapCore()
        let router = AppRouter(store: store)
        self.router = router

        let shell = MainShellController(store: store, router: router)
        router.shell = shell

        let window = UIWindow(windowScene: windowScene)
        window.rootViewController = shell
        window.tintColor = Theme.accent(for: store.activeMode)
        window.overrideUserInterfaceStyle = store.settings.appearance.interfaceStyle
        window.makeKeyAndVisible()
        self.window = window

        settingsObserver = NotificationCenter.default.addObserver(
            forName: .myDouyinSettingsDidChange,
            object: store,
            queue: .main
        ) { [weak window] _ in
            Task { @MainActor in
                window?.overrideUserInterfaceStyle = store.settings.appearance.interfaceStyle
            }
        }

        NotificationCenter.default.addObserver(
            forName: .myDouyinModeDidChange,
            object: store,
            queue: .main
        ) { [weak window] _ in
            Task { @MainActor in
                window?.tintColor = Theme.accent(for: store.activeMode)
            }
        }

        applyLaunchArgumentsIfPresent(store: store, router: router, shell: shell, window: window)
        if let incomingURL = connectionOptions.urlContexts.first?.url {
            _ = router.handleIncomingURL(incomingURL)
        }
    }

    func scene(_ scene: UIScene, openURLContexts URLContexts: Set<UIOpenURLContext>) {
        for context in URLContexts {
            if router?.handleIncomingURL(context.url) == true {
                break
            }
        }
    }

    func sceneDidEnterBackground(_ scene: UIScene) {
        AppStore.shared.handleDidEnterBackground()
    }

    func sceneWillEnterForeground(_ scene: UIScene) {
        AppStore.shared.handleWillEnterForeground()
    }

    /// Supports deterministic preview / screenshot launches (`-appearance light|dark -screen <name>`).
    private func applyLaunchArgumentsIfPresent(
        store: AppStore,
        router: AppRouter,
        shell: MainShellController,
        window: UIWindow
    ) {
        let args = ProcessInfo.processInfo.arguments
        if let idx = args.firstIndex(of: "-appearance"), idx + 1 < args.count {
            switch args[idx + 1].lowercased() {
            case "light":
                store.settings.appearance = .light
                window.overrideUserInterfaceStyle = .light
            case "dark":
                store.settings.appearance = .dark
                window.overrideUserInterfaceStyle = .dark
            default:
                break
            }
        }

        guard let screenIdx = args.firstIndex(of: "-screen"), screenIdx + 1 < args.count else { return }
        let target = args[screenIdx + 1].lowercased()

        Task { @MainActor in
            try? await Task.sleep(for: .milliseconds(350))
            let activeVC = shell.activeNavigationController.topViewController ?? shell
            switch target {
            case "browse", "douyin":
                store.selectMode(.douyin)
                store.selectChannel("recommend", for: .douyin)
                shell.selectTab(.discover)
            case "douyinpicks":
                store.selectMode(.douyin)
                store.selectChannel("picks", for: .douyin)
                shell.selectTab(.discover)
            case "douyin:comments":
                store.selectMode(.douyin)
                store.selectChannel("recommend", for: .douyin)
                shell.selectTab(.discover)
                if let card = await Self.firstCard(of: .douyin, store: store) {
                    try? await Task.sleep(for: .milliseconds(250))
                    router.openComments(for: card, from: shell)
                }
            case "douyin:live":
                store.selectMode(.douyin)
                if let media = try? await store.media(),
                   let page = try? await media.feed(mode: .douyin, channelId: "live", cursor: "", filter: [:]),
                   let liveCard = page.snapshot.gridItems.first {
                    router.openShortFeed(items: [liveCard], startIndex: 0, from: shell)
                } else if let liveCard = store.repository.feed(mode: .douyin, channelId: "live", filterChip: nil).gridItems.first {
                    router.openShortFeed(items: [liveCard], startIndex: 0, from: shell)
                }
            case "hongguo":
                store.selectMode(.hongguo)
                store.selectChannel("recommend", for: .hongguo)
                shell.selectTab(.discover)
            case "hongguo:comments":
                store.selectMode(.hongguo)
                store.selectChannel("recommend", for: .hongguo)
                shell.selectTab(.discover)
                if let card = await Self.firstCard(of: .hongguo, store: store) {
                    try? await Task.sleep(for: .milliseconds(250))
                    let ep = EpisodeItem(index: 0, id: "ep-0", title: "第1集", durationSec: max(card.durationSec, 60), isCurrent: true, badge: "")
                    router.openComments(for: card, episode: ep, defaultToEpisode: false, from: shell)
                }
            case "hongguo:bingecomments":
                store.selectMode(.hongguo)
                if let card = await Self.firstCard(of: .hongguo, store: store) {
                    let detail = (try? await store.media().detail(for: card)) ?? store.repository.detail(for: card)
                    router.openDramaBinge(card: card, detail: detail, episodeIndex: 11, from: shell)
                    try? await Task.sleep(for: .milliseconds(700))
                    if let presenter = shell.presentedViewController {
                        let ep = detail.routes.first?.episodes.first(where: { $0.index == 11 })
                            ?? EpisodeItem(index: 11, id: "ep-11", title: "第12集", durationSec: max(card.durationSec, 60), isCurrent: true, badge: "")
                        router.openComments(for: card, episode: ep, defaultToEpisode: true, from: presenter)
                    }
                }
            case "hongguo:episodes":
                store.selectMode(.hongguo)
                if let card = await Self.firstCard(of: .hongguo, store: store) {
                    let detail = (try? await store.media().detail(for: card)) ?? store.repository.detail(for: card)
                    router.openDramaBinge(card: card, detail: detail, episodeIndex: 11, from: shell)
                    try? await Task.sleep(for: .milliseconds(700))
                    if let presenter = shell.presentedViewController {
                        let sheetVC = DramaEpisodeSheetController(
                            card: card,
                            detail: detail,
                            currentEpisodeIndex: 11,
                            accent: Theme.accent(for: card.source),
                            interfaceStyle: store.settings.appearance.resolvedInterfaceStyle,
                            onSelectEpisode: { _ in }
                        )
                        if let sheet = sheetVC.sheetPresentationController {
                            let detent = UISheetPresentationController.Detent.custom(identifier: .init("dramaEpisodeSheet")) { $0.maximumDetentValue * 0.68 }
                            sheet.detents = [detent]
                            sheet.selectedDetentIdentifier = detent.identifier
                            sheet.prefersGrabberVisible = false
                            sheet.preferredCornerRadius = 16
                            sheet.prefersScrollingExpandsWhenScrolledToEdge = false
                        }
                        presenter.present(sheetVC, animated: true)
                    }
                }
            case "hongguogrid":
                store.selectMode(.hongguo)
                store.selectChannel("theater", for: .hongguo)
                shell.selectTab(.discover)
            case "dramabinge":
                store.selectMode(.hongguo)
                if let card = await Self.firstCard(of: .hongguo, store: store) {
                    router.openDramaBinge(card: card, episodeIndex: 11, from: shell)
                }
            case "bili":
                store.selectMode(.bili)
                shell.selectTab(.discover)
            case "live":
                store.selectMode(.live)
                shell.selectTab(.discover)
            case "fanqie":
                store.selectMode(.fanqie)
                shell.selectTab(.discover)
            case "ximalaya":
                store.selectMode(.ximalaya)
                if let track = await Self.firstCard(of: .ximalaya, store: store) {
                    store.startAudio(from: track)
                }
                shell.selectTab(.discover)
            case "modedeck":
                store.selectMode(.douyin)
                router.presentModeDeck(from: shell)
            case "search":
                shell.selectTab(.search)
            case "library":
                shell.selectTab(.library)
            case "settings":
                shell.selectTab(.settings)
            case "companion":
                shell.selectTab(.settings)
                router.openCompanion(from: shell.activeNavigationController.topViewController ?? shell)
            case "detail":
                store.selectMode(.hongguo)
                if let card = await Self.firstCard(of: .hongguo, store: store) {
                    router.openDetail(for: card, from: activeVC)
                }
            case "creator":
                if let card = await Self.firstCard(of: .douyin, store: store) {
                    router.openCreator(authorId: card.authorId, name: card.author, source: .douyin, from: activeVC)
                }
            case "shortplayer":
                if let feed = await Self.firstFeed(of: .douyin, store: store) {
                    router.openShortFeed(items: feed.gridItems, startIndex: 0, from: shell)
                }
            case "longplayer":
                if let card = await Self.firstCard(of: .bili, store: store) {
                    router.openLongPlayer(card: card, episodeIndex: 0, multiLive: false, from: shell)
                }
            case "longplayer:comments":
                if let card = await Self.firstCard(of: .bili, store: store) {
                    let vc = LongPlayerViewController(card: card, episodeIndex: 0, multiLive: false, store: store, router: router, initialTab: 1)
                    vc.modalPresentationStyle = .fullScreen
                    vc.modalTransitionStyle = .crossDissolve
                    shell.present(vc, animated: true)
                }
            case "youtube:comments":
                if let card = await Self.firstCard(of: .youtube, store: store) {
                    let vc = LongPlayerViewController(card: card, episodeIndex: 0, multiLive: false, store: store, router: router, initialTab: 1)
                    vc.modalPresentationStyle = .fullScreen
                    vc.modalTransitionStyle = .crossDissolve
                    shell.present(vc, animated: true)
                }
            case "renren:comments":
                if let card = await Self.firstCard(of: .renren, store: store) {
                    let vc = LongPlayerViewController(card: card, episodeIndex: 0, multiLive: false, store: store, router: router, initialTab: 1)
                    vc.modalPresentationStyle = .fullScreen
                    vc.modalTransitionStyle = .crossDissolve
                    shell.present(vc, animated: true)
                }
            case "live:chat":
                if let card = await Self.firstCard(of: .live, store: store) {
                    let vc = LongPlayerViewController(card: card, episodeIndex: 0, multiLive: false, store: store, router: router, initialTab: 1)
                    vc.modalPresentationStyle = .fullScreen
                    vc.modalTransitionStyle = .crossDissolve
                    shell.present(vc, animated: true)
                }
            case "livequad":
                if let card = await Self.firstCard(of: .live, store: store) {
                    router.openLongPlayer(card: card, episodeIndex: 0, multiLive: true, from: shell)
                }
            case "reader":
                if let book = await Self.firstCard(of: .fanqie, store: store) {
                    router.openNovelReader(book: book, chapterIndex: 17, from: shell)
                }
            case "audioplayer":
                if let track = await Self.firstCard(of: .ximalaya, store: store) {
                    store.startAudio(from: track)
                    router.openAudioPlayer(from: shell)
                }
            default:
                // "browse:<mode>[:<channel>]" shows a tab; "tap:<mode>" opens the mode's first card
                // the way a tap on it does.
                let parts = target.split(separator: ":").map(String.init)
                guard parts.count >= 2, !parts[1].isEmpty else { break }
                let mode = ModeID(rawValue: parts[1])
                store.selectMode(mode)
                if parts[0] == "browse", parts.count > 2 { store.selectChannel(parts[2], for: mode) }
                shell.selectTab(.discover)
                if parts[0] == "tap", let card = await Self.firstCard(of: mode, store: store) {
                    router.openCard(card, playlist: [card], from: shell)
                }
            }
        }
    }

    /// The first page of the mode's first channel, from the core or the demo data.
    private static func firstFeed(of mode: ModeID, store: AppStore) async -> FeedSnapshot? {
        guard let media = try? await store.media(),
              let channel = try? await store.loadChannels(for: mode).first,
              let page = try? await media.feed(mode: mode, channelId: channel.id, cursor: "", filter: [:]) else { return nil }
        return page.snapshot
    }

    private static func firstCard(of mode: ModeID, store: AppStore) async -> MediaCard? {
        guard let feed = await firstFeed(of: mode, store: store) else { return nil }
        return feed.gridItems.first ?? feed.shelves.first?.items.first ?? feed.hero
    }
}
