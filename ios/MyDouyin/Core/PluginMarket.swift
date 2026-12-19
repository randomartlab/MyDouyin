import Foundation

// MARK: - Wire (internal/core/plugin_market.go and modeAISearch)

struct CorePluginMarketItem: Codable, Sendable, Hashable {
    var id: String
    @Lenient var label: String = ""
    @Lenient var description: String = ""
    @Lenient var author: String = ""
    @Lenient var version: String = ""
    @Lenient var installedVersion: String = ""
    /// "not_installed", "installed" or "update_available".
    @Lenient var state: String = ""
    @Lenient var group: String = ""
    @Lenient var accentColor: String = ""
    @Lenient var capabilities: [String] = []
    @Lenient var tags: [String] = []
    @Lenient var official: Bool = false
    /// The market's icon, or the installed plugin's `/api/v1/modes/{id}/icon`.
    @Lenient var iconUrl: String = ""
}

struct CorePluginMarketResponse: Codable, Sendable, Hashable {
    @Lenient var plugins: [CorePluginMarketItem] = []
}

struct CoreAISearchRequest: Codable, Sendable, Hashable {
    var prompt: String
}

struct CoreAISearchResponse: Codable, Sendable, Hashable {
    @Lenient var answer: String = ""
    @Lenient var items: [CoreMediaCard] = []
}

// MARK: - Domain

/// What a plugin declares it can do (internal/plugin Cap* names). Names the app does not know are dropped.
enum PluginCapability: String, Hashable, Sendable {
    case home
    case catalog
    case shortDrama = "short_drama"
    case calendar
    case detail
    case search
    case suggest
    case danmaku
    case aiSearch = "ai_search"
    case cookieAuth = "cookie_auth"
    case webLogin = "web_login"
    case qrLogin = "qr_login"
    case comments
    case commentPost = "comment_post"
    case interact
    case reader
    case audio

    static func parse(_ names: [String]) -> Set<PluginCapability> {
        Set(names.compactMap { PluginCapability(rawValue: $0.lowercased()) })
    }

    /// The order chips and taglines list capabilities in: what the plugin is, then what it adds.
    static let displayOrder: [PluginCapability] = [
        .reader, .audio, .aiSearch, .search, .shortDrama, .calendar, .danmaku,
        .comments, .interact, .qrLogin, .cookieAuth, .webLogin,
    ]

    /// The chip the market shows; nil for what every plugin has or another chip covers.
    var marketLabel: String? {
        switch self {
        case .reader: return "阅读"
        case .audio: return "收听"
        case .aiSearch: return "AI 找片"
        case .search: return "搜索"
        case .shortDrama: return "短剧"
        case .calendar: return "追剧表"
        case .danmaku: return "弹幕"
        case .comments: return "评论"
        case .interact: return "互动"
        case .qrLogin: return "扫码登录"
        case .cookieAuth, .webLogin: return "账号登录"
        case .home, .catalog, .detail, .suggest, .commentPost: return nil
        }
    }

    /// The market's chips for `caps`, in display order and without repeats.
    static func marketLabels(_ caps: Set<PluginCapability>) -> [String] {
        var seen = Set<String>()
        return displayOrder.filter(caps.contains).compactMap(\.marketLabel).filter { seen.insert($0).inserted }
    }
}

enum PluginInstallState: Hashable, Sendable {
    case notInstalled
    case installed(version: String)
    case updateAvailable(installed: String, latest: String)
    case installing
}

struct PluginMarketEntry: Hashable, Sendable {
    let id: String
    let label: String
    let summary: String
    let author: String
    let version: String
    let accentHex: String
    let capabilities: Set<PluginCapability>
    let official: Bool
    var state: PluginInstallState
    /// The plugin's icon (the market's, or the installed plugin's through the core); nil when it has none.
    var iconURL: URL? = nil

    /// The plugin's mode: every plugin opens on its own mode page once installed.
    var mode: ModeID { ModeID(rawValue: id) }

    var isInstalled: Bool {
        switch state {
        case .installed, .updateAvailable: return true
        case .notInstalled, .installing: return false
        }
    }

    init?(wire: CorePluginMarketItem) {
        switch wire.state {
        case "not_installed": state = .notInstalled
        case "installed": state = .installed(version: wire.installedVersion)
        case "update_available": state = .updateAvailable(installed: wire.installedVersion, latest: wire.version)
        default: return nil
        }
        id = wire.id
        label = wire.label.isEmpty ? wire.id : wire.label
        summary = wire.description
        author = wire.author
        version = wire.version
        accentHex = wire.accentColor
        capabilities = PluginCapability.parse(wire.capabilities)
        official = wire.official
    }
}

/// POST /api/v1/modes/{mode}/ai_search: the plugin's answer and the titles it found.
struct PluginAISearchResult: Sendable {
    let answer: String
    let section: SearchSectionData
}

extension CoreMediaRepository {
    func aiSearch(prompt: String, mode: ModeID) async throws -> PluginAISearchResult {
        let response = try await client.aiSearch(mode: mode, prompt: prompt)
        return PluginAISearchResult(
            answer: response.answer,
            section: SearchSectionData(
                id: "ai_search:\(mode.rawValue)", source: mode, title: "AI 找片 · \(mode.label)",
                items: response.items.map(card)
            )
        )
    }
}

extension AppStore {
    /// A plugin mode is only shown once the core has it installed; built-in modes always are.
    func isInstalled(_ mode: ModeID) -> Bool {
        ModeRegistry.shared.isInstalled(mode)
    }

    func pluginMarket() async throws -> [PluginMarketEntry] {
        let client = try await client()
        return try await client.pluginMarket().compactMap { item in
            var entry = PluginMarketEntry(wire: item)
            entry?.iconURL = client.iconURL(item.iconUrl)
            return entry
        }
    }

    /// Installs or updates the market's plugin, then reloads the modes it adds.
    func installPlugin(id: String) async throws {
        try await client().installMarketPlugin(id: id)
        await reloadPlugins()
    }

    /// Removes the plugin; if its mode page is showing, `refreshModeStatuses` moves the app off it.
    func uninstallPlugin(id: String) async throws {
        try await client().removePlugin(id: id)
        await reloadPlugins()
    }

    /// Shows an installed plugin's mode page; false when the core does not list it.
    @discardableResult
    func openPluginMode(_ mode: ModeID) -> Bool {
        guard isInstalled(mode) else { return false }
        if settings.hiddenModes.contains(mode) {
            settings.hiddenModes.remove(mode)
        }
        selectMode(mode)
        return true
    }

    func aiSearch(prompt: String, in mode: ModeID) async throws -> PluginAISearchResult {
        _ = try await client()
        guard let coreRepository else { throw AppStoreError.coreUnavailable(coreStateDescription) }
        return try await coreRepository.aiSearch(prompt: prompt, mode: mode)
    }
}
