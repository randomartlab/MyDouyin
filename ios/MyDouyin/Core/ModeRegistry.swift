import Foundation

// MARK: - Mode & Grouping (aligned with internal/core Mode & ModeGroup)

/// A mode as the core names it (internal/core Mode): a built-in site or any installed plugin.
/// The id is open, so a plugin from the market keeps its own id; what a mode is called, where it
/// sits and what it can do comes from `ModeRegistry`.
struct ModeID: RawRepresentable, Hashable, Sendable, Codable, WireDefaultable, ExpressibleByStringLiteral, CustomStringConvertible {
    let rawValue: String

    init(rawValue: String) { self.rawValue = rawValue }
    init() { self.init(rawValue: "") }
    init(stringLiteral value: String) { self.init(rawValue: value) }

    var description: String { rawValue }

    static let douyin: ModeID = "douyin"
    static let tiktok: ModeID = "tiktok"
    static let hongguo: ModeID = "hongguo"
    static let bili: ModeID = "bili"
    static let youtube: ModeID = "youtube"
    static let renren: ModeID = "renren"
    static let tvbox: ModeID = "tvbox"
    static let live: ModeID = "live"
    static let fanqie: ModeID = "fanqie"
    static let ximalaya: ModeID = "ximalaya"
    /// The preinstalled 懂片帝 plugin. Named for tests and samples only: it is a plugin like any other.
    static let dongpian: ModeID = "dongpian"

    /// The sites compiled into the core, in the app's default order.
    static let builtins: [ModeID] = [.douyin, .tiktok, .hongguo, .bili, .youtube, .renren, .tvbox, .live, .fanqie, .ximalaya]

    private var info: ModeDescriptor { ModeRegistry.shared.descriptor(for: self) }

    var brandName: String { info.brandName }
    var label: String { info.label }
    var shortLabel: String { info.shortLabel }
    var tagline: String { info.tagline }
    var group: ModeGroup { info.group }
    var content: ModeContent { info.content }
    var layout: ModeLayout { info.layout }
    var capabilities: Set<PluginCapability> { info.capabilities }
    var isPlugin: Bool { info.isPlugin }
    var needsProxy: Bool { info.needsProxy }
    var iconURL: URL? { info.iconURL }
    var accentHex: String { info.accentHex }
    /// The bundled icon, built-in modes and the preinstalled plugin have one.
    var iconAssetName: String { "mode_\(rawValue)" }

    var isVerticalFeed: Bool { content == .shortVideo }
    var isReaderMode: Bool { content == .reader }
    var isAudioMode: Bool { content == .audio }
    var isWaterfallLayout: Bool { layout == .waterfall }
    /// Whether works are creators' uploads (short video, video and note communities) rather than
    /// productions with a cast.
    var isCreatorCommunity: Bool { content == .shortVideo || group == .videoCommunity }
    /// Whether the mode signs in: a built-in with an account, or a plugin declaring a login method.
    var supportsAccount: Bool { info.supportsAccount }
    /// Whether the mode's search answers (built-ins always; a plugin when it declares `search`).
    var supportsSearch: Bool { !isPlugin || capabilities.contains(.search) }
}

/// What a mode's works are, which decides the page a card of it opens.
enum ModeContent: Hashable, Sendable {
    /// A vertical swipe feed (Douyin, TikTok).
    case shortVideo
    /// A drama binged episode after episode in the vertical player (红果).
    case drama
    /// Videos and live channels in the long player.
    case video
    /// Books read chapter by chapter (`reader`).
    case reader
    /// Albums and stations in the audio player (`audio`).
    case audio
}

/// How a mode's browse grid lays out cards (internal/plugin Manifest.Layout).
enum ModeLayout: String, Hashable, Sendable {
    case standard = ""
    /// A two-column note community whose cards keep their cover's shape (MyXHS).
    case waterfall
}

enum ModeGroup: String, CaseIterable, Hashable, Sendable {
    case shortVideo = "short_video"
    case hongguo = "hongguo"
    case videoCommunity = "video_community"
    case vodDrama = "vod_drama"
    case liveHub = "live_hub"
    case readListen = "read_listen"

    var title: String {
        switch self {
        case .shortVideo: return "短视频"
        case .hongguo: return "红果短剧"
        case .videoCommunity: return "视频社区"
        case .vodDrama: return "影视剧集"
        case .liveHub: return "聚合直播"
        case .readListen: return "阅读听书"
        }
    }

    var shortcutNumber: Int {
        switch self {
        case .shortVideo: return 1
        case .hongguo: return 2
        case .videoCommunity: return 3
        case .vodDrama: return 4
        case .liveHub: return 5
        case .readListen: return 6
        }
    }

    /// Every known mode of the group, built-ins first, then installed plugins in the core's order.
    var modes: [ModeID] { ModeRegistry.shared.allModes.filter { $0.group == self } }
}

/// What the app knows about one mode: compiled in for built-ins, from GET /api/v1/modes for plugins.
struct ModeDescriptor: Hashable, Sendable {
    let id: ModeID
    var brandName: String
    var label: String
    var shortLabel: String
    var tagline: String
    var group: ModeGroup
    var content: ModeContent
    var layout: ModeLayout = .standard
    var capabilities: Set<PluginCapability> = []
    var isPlugin: Bool = false
    var needsProxy: Bool = false
    var supportsAccount: Bool = true
    /// "#RRGGBB" from the core; empty for a built-in, whose accent is tuned in `Theme`.
    var accentHex: String = ""
    var iconURL: URL? = nil

    /// The capabilities that sign a plugin in.
    static let loginCapabilities: Set<PluginCapability> = [.qrLogin, .cookieAuth, .webLogin]

    /// A plugin as GET /api/v1/modes lists it. `iconURL` is the icon after the client resolved it.
    init(plugin info: CoreModeInfo, iconURL: URL?) {
        let caps = PluginCapability.parse(info.capabilities)
        let layout = ModeLayout(rawValue: info.layout.lowercased()) ?? .standard
        let content: ModeContent = caps.contains(.reader) ? .reader : caps.contains(.audio) ? .audio : .video
        let label = info.label.isEmpty ? (info.name.isEmpty ? info.id.rawValue : info.name) : info.label
        self.id = info.id
        self.brandName = info.name.isEmpty ? label : info.name
        self.label = label
        self.shortLabel = label
        self.tagline = Self.pluginTagline(caps)
        self.group = ModeGroup(rawValue: info.group) ?? Self.fallbackGroup(content: content, layout: layout)
        self.content = content
        self.layout = layout
        self.capabilities = caps
        self.isPlugin = true
        self.needsProxy = info.needsProxy
        self.supportsAccount = !caps.isDisjoint(with: Self.loginCapabilities)
        self.accentHex = info.accentColor
        self.iconURL = iconURL
    }

    init(
        id: ModeID, brandName: String, label: String, shortLabel: String? = nil, tagline: String,
        group: ModeGroup, content: ModeContent = .video, needsProxy: Bool = false, supportsAccount: Bool = true
    ) {
        self.id = id
        self.brandName = brandName
        self.label = label
        self.shortLabel = shortLabel ?? label
        self.tagline = tagline
        self.group = group
        self.content = content
        self.needsProxy = needsProxy
        self.supportsAccount = supportsAccount
    }

    /// A group for a plugin whose group the app does not know: books and audio read and listen,
    /// note communities are video communities, anything else is film and drama.
    static func fallbackGroup(content: ModeContent, layout: ModeLayout) -> ModeGroup {
        switch content {
        case .reader, .audio: return .readListen
        case .shortVideo, .drama, .video: return layout == .waterfall ? .videoCommunity : .vodDrama
        }
    }

    private static func pluginTagline(_ caps: Set<PluginCapability>) -> String {
        let labels = PluginCapability.displayOrder.filter(caps.contains).compactMap(\.marketLabel)
        return labels.isEmpty ? "插件" : "插件 · " + labels.prefix(3).joined(separator: " · ")
    }

    /// The modes compiled into the core.
    static let builtins: [ModeID: ModeDescriptor] = Dictionary(uniqueKeysWithValues: [
        ModeDescriptor(id: .douyin, brandName: "MyDouyin", label: "抖音", tagline: "短视频、精选长视频与直播", group: .shortVideo, content: .shortVideo),
        ModeDescriptor(id: .tiktok, brandName: "MyTikTok", label: "TikTok", tagline: "For You · 字幕译中 · 海外代理隔离", group: .shortVideo, content: .shortVideo, needsProxy: true),
        ModeDescriptor(id: .hongguo, brandName: "MyHongguo", label: "红果短剧", shortLabel: "红果", tagline: "免登录看真人短剧与漫剧", group: .hongguo, content: .drama),
        ModeDescriptor(id: .bili, brandName: "MyBili", label: "哔哩哔哩", shortLabel: "B 站", tagline: "App / 网页双推荐 · 分段弹幕", group: .videoCommunity),
        ModeDescriptor(id: .youtube, brandName: "MyYouTube", label: "YouTube", tagline: "纯原生硬解 · 双语字幕与章节", group: .videoCommunity, needsProxy: true),
        ModeDescriptor(id: .renren, brandName: "MyRenren", label: "人人视频", tagline: "美剧、韩剧、日剧、电影与动漫", group: .vodDrama),
        ModeDescriptor(id: .tvbox, brandName: "MyTV", label: "TVBox 影视", shortLabel: "影视", tagline: "订阅源、网盘与 M3U 直播", group: .vodDrama, supportsAccount: false),
        ModeDescriptor(id: .live, brandName: "MyLive", label: "聚合直播", tagline: "虎牙、斗鱼、B 站、抖音四平台同播", group: .liveHub),
        ModeDescriptor(id: .fanqie, brandName: "MyFanqie", label: "番茄小说", shortLabel: "番茄", tagline: "免登录直读免费章节与听书", group: .readListen, content: .reader),
        ModeDescriptor(id: .ximalaya, brandName: "MyXimalaya", label: "喜马拉雅", tagline: "有声书与播客 · 后台常驻续播", group: .readListen, content: .audio),
    ].map { ($0.id, $0) })

    /// A mode the app has not heard of yet (a stale history card of an uninstalled plugin).
    static func unknown(_ id: ModeID) -> ModeDescriptor {
        var d = ModeDescriptor(id: id, brandName: id.rawValue, label: id.rawValue, tagline: "插件", group: .vodDrama, supportsAccount: false)
        d.isPlugin = true
        return d
    }
}

/// The modes this app can show: the built-ins, plus the plugins the core has installed, as GET
/// /api/v1/modes last listed them. `AppStore` refreshes it on launch and after every install or
/// uninstall; views read it from any thread through `ModeID`'s properties.
final class ModeRegistry: @unchecked Sendable {
    static let shared = ModeRegistry()

    private let lock = NSLock()
    private var plugins: [ModeID: ModeDescriptor] = [:]
    private var pluginOrder: [ModeID] = []
    private var loaded = false

    func descriptor(for id: ModeID) -> ModeDescriptor {
        if let builtin = ModeDescriptor.builtins[id] { return builtin }
        return lock.withLock { plugins[id] } ?? .unknown(id)
    }

    /// Built-ins, then installed plugins in the core's order.
    var allModes: [ModeID] {
        ModeID.builtins + lock.withLock { pluginOrder }
    }

    /// Installed plugins in the core's order; nil until the core first answers.
    var installedPlugins: [ModeID]? {
        lock.withLock { loaded ? pluginOrder : nil }
    }

    /// A built-in always is; a plugin only once the core lists it.
    func isInstalled(_ id: ModeID) -> Bool {
        ModeDescriptor.builtins[id] != nil || lock.withLock { plugins[id] != nil }
    }

    /// Replaces the plugins with GET /api/v1/modes' `isPlugin` entries.
    func update(plugins infos: [CoreModeInfo], iconURL: (String) -> URL?) {
        var next: [ModeID: ModeDescriptor] = [:]
        var order: [ModeID] = []
        for info in infos where info.isPlugin && !info.id.rawValue.isEmpty && ModeDescriptor.builtins[info.id] == nil {
            guard next[info.id] == nil else { continue }
            next[info.id] = ModeDescriptor(plugin: info, iconURL: info.iconUrl.isEmpty ? nil : iconURL(info.iconUrl))
            order.append(info.id)
        }
        lock.withLock {
            plugins = next
            pluginOrder = order
            loaded = true
        }
    }

    /// Forgets every plugin (tests, and a core that went away).
    func reset() {
        lock.withLock {
            plugins = [:]
            pluginOrder = []
            loaded = false
        }
    }
}

struct ModeStatusInfo: Hashable, Sendable {
    let mode: ModeID
    var signedIn: Bool
    var accountName: String
    var proxyReady: Bool

    var statusLabel: String {
        if mode.needsProxy && !proxyReady {
            return "需配置代理"
        }
        if signedIn {
            return accountName.isEmpty ? "已登录" : accountName
        }
        // A plugin works signed out; its login (if any) only adds to it.
        if mode.isPlugin {
            return "插件就绪"
        }
        if !mode.supportsAccount {
            return "本地配置"
        }
        if mode == .hongguo || mode == .fanqie {
            return "免登录可用"
        }
        return "未登录"
    }
}
