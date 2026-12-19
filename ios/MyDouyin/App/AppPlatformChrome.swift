import UIKit
#if targetEnvironment(macCatalyst)
import AppKit
#endif

/// Platform chrome bridge configuring native navigation/tab bar appearances,
/// iPadOS & Mac Catalyst window geometry/titlebar chrome, and keyboard/menu bar commands.
@MainActor
enum AppPlatformChrome {

    static func configureGlobalAppearances() {
        let navStandard = UINavigationBarAppearance()
        navStandard.configureWithDefaultBackground()
        navStandard.backgroundColor = Theme.canvas.withAlphaComponent(0.92)
        navStandard.shadowColor = Theme.hairline
        navStandard.titleTextAttributes = [
            .foregroundColor: Theme.textPrimary,
            .font: UIFont.systemFont(ofSize: 17, weight: .semibold),
        ]
        navStandard.largeTitleTextAttributes = [
            .foregroundColor: Theme.textPrimary,
            .font: UIFont.systemFont(ofSize: 32, weight: .bold),
        ]

        let navScrollEdge = UINavigationBarAppearance()
        navScrollEdge.configureWithTransparentBackground()
        navScrollEdge.backgroundColor = Theme.canvas
        navScrollEdge.shadowColor = .clear
        navScrollEdge.titleTextAttributes = navStandard.titleTextAttributes
        navScrollEdge.largeTitleTextAttributes = navStandard.largeTitleTextAttributes

        let navBar = UINavigationBar.appearance()
        navBar.standardAppearance = navStandard
        navBar.compactAppearance = navStandard
        navBar.scrollEdgeAppearance = navScrollEdge

        let tabAppearance = UITabBarAppearance()
        tabAppearance.configureWithDefaultBackground()
        tabAppearance.backgroundColor = Theme.surface.withAlphaComponent(0.94)
        tabAppearance.shadowColor = Theme.hairline

        let normalAttrs: [NSAttributedString.Key: Any] = [
            .foregroundColor: Theme.textSecondary,
        ]
        for layout in [
            tabAppearance.stackedLayoutAppearance,
            tabAppearance.inlineLayoutAppearance,
            tabAppearance.compactInlineLayoutAppearance,
        ] {
            layout.normal.iconColor = Theme.textSecondary
            layout.normal.titleTextAttributes = normalAttrs
        }

        let tabBar = UITabBar.appearance()
        tabBar.standardAppearance = tabAppearance
        tabBar.scrollEdgeAppearance = tabAppearance
    }

    static func configureWindowScene(_ windowScene: UIWindowScene) {
        #if targetEnvironment(macCatalyst)
        windowScene.sizeRestrictions?.minimumSize = CGSize(width: 960, height: 680)
        if let titlebar = windowScene.titlebar {
            titlebar.titleVisibility = .hidden
            titlebar.toolbarStyle = .unified
            titlebar.separatorStyle = .automatic
            let toolbar = NSToolbar(identifier: NSToolbar.Identifier("dev.margbug.mydouyin.mainToolbar"))
            titlebar.toolbar = toolbar
        }
        #else
        if UIDevice.current.userInterfaceIdiom == .pad {
            windowScene.sizeRestrictions?.minimumSize = CGSize(width: 420, height: 640)
        }
        #endif
    }

    static func buildMenus(with builder: any UIMenuBuilder) {
        guard builder.system == .main else { return }

        builder.remove(menu: .format)

        // Quick Search (⌘K) inside File menu
        let quickSearchCommand = UIKeyCommand(
            title: "快速搜索",
            image: UIImage(systemName: "magnifyingglass"),
            action: #selector(AppDelegate.myDouyinQuickSearch(_:)),
            input: "k",
            modifierFlags: .command
        )
        quickSearchCommand.discoverabilityTitle = "跨平台快速搜索"
        let searchMenu = UIMenu(
            title: "",
            identifier: UIMenu.Identifier("dev.margbug.mydouyin.menu.search"),
            options: .displayInline,
            children: [quickSearchCommand]
        )
        builder.insertChild(searchMenu, atStartOfMenu: .file)

        // Toggle Light/Dark Theme (⌘⇧D) + System Appearance inside View menu
        let toggleThemeCommand = UIKeyCommand(
            title: "切换亮暗外观",
            image: UIImage(systemName: "circle.lefthalf.filled"),
            action: #selector(AppDelegate.myDouyinToggleAppearance(_:)),
            input: "d",
            modifierFlags: [.command, .shift]
        )
        toggleThemeCommand.discoverabilityTitle = "切换极净瓷白 / 纯黑黑洞外观"

        let followSystemCommand = UICommand(
            title: "外观跟随系统",
            image: UIImage(systemName: "sparkles"),
            action: #selector(AppDelegate.myDouyinFollowSystemAppearance(_:))
        )
        let appearanceMenu = UIMenu(
            title: "",
            identifier: UIMenu.Identifier("dev.margbug.mydouyin.menu.appearance"),
            options: .displayInline,
            children: [toggleThemeCommand, followSystemCommand]
        )
        builder.insertChild(appearanceMenu, atStartOfMenu: .view)

        // 6 Mode Groups (⌘1 – ⌘6)
        let groupCommands: [UIKeyCommand] = ModeGroup.allCases.map { group in
            let command = UIKeyCommand(
                title: group.title,
                image: UIImage(systemName: symbolName(for: group)),
                action: #selector(AppDelegate.myDouyinSelectModeGroup(_:)),
                input: "\(group.shortcutNumber)",
                modifierFlags: .command,
                propertyList: group.rawValue
            )
            command.discoverabilityTitle = "切换到\(group.title)"
            return command
        }

        let platformMenu = UIMenu(
            title: "平台模式",
            identifier: UIMenu.Identifier("dev.margbug.mydouyin.menu.modeGroups"),
            children: groupCommands
        )
        builder.insertSibling(platformMenu, afterMenu: .view)
    }

    private static func symbolName(for group: ModeGroup) -> String {
        switch group {
        case .shortVideo: return "play.rectangle.on.rectangle"
        case .hongguo: return "flame"
        case .videoCommunity: return "tv"
        case .vodDrama: return "film"
        case .liveHub: return "dot.radiowaves.left.and.right"
        case .readListen: return "book"
        }
    }
}

// MARK: - AppDelegate Menu Bar & Keyboard Command Routing

@MainActor
extension AppDelegate {

    @objc func myDouyinSelectModeGroup(_ sender: Any?) {
        guard let command = sender as? UICommand,
              let rawValue = command.propertyList as? String,
              let group = ModeGroup(rawValue: rawValue) else {
            return
        }
        AppStore.shared.selectOrCycleGroup(group)
        activeMainShell()?.selectTab(.discover)
    }

    @objc func myDouyinQuickSearch(_ sender: Any?) {
        activeMainShell()?.selectTab(.search)
    }

    @objc func myDouyinToggleAppearance(_ sender: Any?) {
        let store = AppStore.shared
        switch store.settings.appearance {
        case .light:
            store.settings.appearance = .dark
        case .dark:
            store.settings.appearance = .light
        case .system:
            let effectiveStyle = activeKeyWindow()?.traitCollection.userInterfaceStyle ?? .light
            store.settings.appearance = effectiveStyle == .dark ? .light : .dark
        }
    }

    @objc func myDouyinFollowSystemAppearance(_ sender: Any?) {
        AppStore.shared.settings.appearance = .system
    }

    private func activeKeyWindow() -> UIWindow? {
        for scene in UIApplication.shared.connectedScenes {
            guard let windowScene = scene as? UIWindowScene else { continue }
            if let keyWindow = windowScene.windows.first(where: \.isKeyWindow) {
                return keyWindow
            }
        }
        return (UIApplication.shared.connectedScenes.first as? UIWindowScene)?.windows.first
    }

    private func activeMainShell() -> MainShellController? {
        activeKeyWindow()?.rootViewController as? MainShellController
    }
}
