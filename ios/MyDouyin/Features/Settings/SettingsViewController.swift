import UIKit

/// Native iOS Settings screen built with `.insetGrouped` UIKit chrome,
/// supporting Porcelain Light and Black Hole Dark seamlessly.
@MainActor
final class SettingsViewController: UIViewController {

    private let store: AppStore
    private let router: AppRouting
    private let tableView = UITableView(frame: .zero, style: .insetGrouped)
    private var suppressNextReload = false
    private var coreHealth: CoreHealth?
    private var imageCacheBytes: Int?
    private var isRecoveringCore = false
    private var isClearingCache = false

    private enum Section: Int, CaseIterable {
        case companion
        case appearance
        case playback
        case platforms
        case about

        var headerTitle: String {
            switch self {
            case .companion: return "客厅伴侣与同步"
            case .appearance: return "外观与体验"
            case .playback: return "播放与弹幕"
            case .platforms: return "平台与账号"
            case .about: return "关于与诊断"
            }
        }
    }

    private enum AppearanceRow: Int, CaseIterable {
        case theme
        case defaultMode
        case ambientGlow
        case shortVideoScale
    }

    private enum PlaybackRow: Int, CaseIterable {
        case defaultSpeed
        case autoplayNext
        case skipIntroOutro
        case loudnessNorm
        case sleepTimer
        case danmakuAndSubtitles
    }

    private enum PlatformRow: Int, CaseIterable {
        case visibilityAndGroups
        case accountsAndProxy
        case pluginMarket
    }

    private enum AboutRow: Int, CaseIterable {
        case version
        case coreBridge
        case resetCoreConnection
        case clearImageCache
        case copyDiagnostics
    }

    init(store: AppStore, router: AppRouting) {
        self.store = store
        self.router = router
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        title = "设置"
        navigationItem.largeTitleDisplayMode = .never
        view.backgroundColor = Theme.canvas

        setupTableView()
        observeStoreChanges()
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        navigationController?.navigationBar.prefersLargeTitles = false
        tableView.reloadData()
        refreshCoreHealth()
        refreshImageCacheSize()
    }

    private func refreshImageCacheSize() {
        Task { [weak self] in
            let bytes = await ImagePipeline.shared.diskCacheSizeBytes()
            guard let self else { return }
            self.imageCacheBytes = bytes
            if self.isViewLoaded {
                self.tableView.reloadSections(IndexSet(integer: Section.about.rawValue), with: .none)
            }
        }
    }

    private var formattedImageCacheSize: String {
        if isClearingCache { return "清理中…" }
        guard let bytes = imageCacheBytes else { return "计算中…" }
        if bytes <= 0 { return "0 KB" }
        return ByteCountFormatter.string(fromByteCount: Int64(bytes), countStyle: .file)
    }

    /// GET /api/v1/health, for the 内核桥接 row and the diagnostics report.
    private func refreshCoreHealth() {
        guard let client = store.coreClient else {
            coreHealth = nil
            return
        }
        Task { [weak self] in
            let health = try? await client.health()
            guard let self else { return }
            self.coreHealth = health
            self.tableView.reloadData()
        }
    }

    private var appVersion: String {
        Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "?"
    }

    /// The Go core's state in one line: running with its address and version, not linked, or why it failed.
    private var coreBridgeSummary: String {
        let bypassSuffix = store.loopbackProxyIntercepted ? " · 环回绕过已启" : ""
        switch store.coreState {
        case .running(let endpoint):
            let host = URL(string: endpoint.apiBaseUrl).map { "\($0.host ?? ""):\($0.port ?? 0)" } ?? endpoint.apiBaseUrl
            guard let coreHealth else { return "运行中 · \(host)\(bypassSuffix)" }
            let version = coreHealth.version.isEmpty ? "" : " · v\(coreHealth.version)"
            return (coreHealth.ok ? "运行中 · " : "无响应 · ") + host + version + bypassSuffix
        default:
            return store.coreStateDescription + bypassSuffix
        }
    }

    private func setupTableView() {
        tableView.translatesAutoresizingMaskIntoConstraints = false
        tableView.backgroundColor = Theme.canvas
        tableView.separatorColor = Theme.hairline
        tableView.rowHeight = UITableView.automaticDimension
        tableView.estimatedRowHeight = 50
        tableView.sectionHeaderTopPadding = 8
        tableView.tableHeaderView = UIView(frame: CGRect(x: 0, y: 0, width: 0, height: 4))
        tableView.cellLayoutMarginsFollowReadableWidth = true
        tableView.dataSource = self
        tableView.delegate = self

        tableView.register(SettingsCompanionSummaryCell.self, forCellReuseIdentifier: SettingsCompanionSummaryCell.reuseId)
        tableView.register(SettingsAppearanceCell.self, forCellReuseIdentifier: SettingsAppearanceCell.reuseId)
        tableView.register(SettingsValueCell.self, forCellReuseIdentifier: SettingsValueCell.reuseId)
        tableView.register(SettingsSwitchCell.self, forCellReuseIdentifier: SettingsSwitchCell.reuseId)

        view.addSubview(tableView)
        NSLayoutConstraint.activate([
            tableView.topAnchor.constraint(equalTo: view.topAnchor),
            tableView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            tableView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            tableView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
    }

    private func observeStoreChanges() {
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleStoreUpdate),
            name: .myDouyinSettingsDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleStoreUpdate),
            name: .myDouyinCompanionDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleStoreUpdate),
            name: .myDouyinModeDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleCoreStateDidChange),
            name: .myDouyinCoreStateDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleCoreStateDidChange),
            name: .myDouyinCoreDidRecover,
            object: store
        )
    }

    @objc private func handleCoreStateDidChange() {
        guard isViewLoaded else { return }
        refreshCoreHealth()
        tableView.reloadData()
    }

    @objc private func handleStoreUpdate() {
        guard isViewLoaded, !suppressNextReload else { return }
        tableView.reloadData()
    }

    private func mutateSettingsWithoutReload(_ mutate: () -> Void) {
        suppressNextReload = true
        mutate()
        suppressNextReload = false
    }

    // MARK: - Formatting Helpers

    private func formattedSpeed(_ speed: Float) -> String {
        if abs(speed - 1.0) < 0.01 { return "1.0x" }
        if abs(speed - 1.5) < 0.01 { return "1.5x" }
        if abs(speed - 2.0) < 0.01 { return "2.0x" }
        return String(format: "%.2gx", speed)
    }

    private func formattedSleepTimer(_ minutes: Int?) -> String {
        guard let minutes else { return "关闭" }
        if minutes == 0 { return "播完当前集" }
        return "\(minutes) 分钟"
    }

    private func danmakuSummaryText() -> String {
        let s = store.settings
        switch (s.danmakuEnabled, s.subtitlesEnabled) {
        case (true, true):
            return s.subtitlesBilingual ? "弹幕开 · 双语字幕" : "弹幕开 · 字幕开"
        case (true, false):
            return "仅弹幕开启"
        case (false, true):
            return s.subtitlesBilingual ? "仅双语字幕" : "仅字幕开启"
        case (false, false):
            return "已关闭"
        }
    }

    private func visibleModesCountText() -> String {
        let all = ModeRegistry.shared.allModes
        let total = all.count
        let visible = all.filter { !store.settings.hiddenModes.contains($0) }.count
        return "\(visible)/\(total)"
    }

    private func signedInCountText() -> String {
        let accountModes = ModeRegistry.shared.allModes.filter(\.supportsAccount)
        let count = accountModes.filter { store.modeStatuses[$0]?.signedIn == true }.count
        return "\(count) 已登录"
    }

    // MARK: - Action Sheets & Diagnostics

    private func presentAppearancePicker(from indexPath: IndexPath) {
        let sheet = UIAlertController(
            title: "外观主题",
            message: "选择应用外观风格",
            preferredStyle: .actionSheet
        )
        for option in AppAppearanceMode.allCases {
            let isSelected = store.settings.appearance == option
            let title = isSelected ? "\(option.label) ✓" : option.label
            sheet.addAction(UIAlertAction(title: title, style: .default) { [weak self] _ in
                self?.store.settings.appearance = option
            })
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        anchorPopover(sheet, to: indexPath)
        present(sheet, animated: true)
    }

    private func presentDefaultModePicker(from indexPath: IndexPath) {
        let visibleModes = ModeRegistry.shared.allModes.filter { !store.settings.hiddenModes.contains($0) }
        let sheet = UIAlertController(
            title: "默认启动平台",
            message: "选择打开 MyDouyin 时默认进入的内容平台",
            preferredStyle: .actionSheet
        )
        for mode in visibleModes {
            let isSelected = store.settings.defaultMode == mode
            let title = isSelected ? "\(mode.label) ✓" : mode.label
            sheet.addAction(UIAlertAction(title: title, style: .default) { [weak self] _ in
                self?.store.settings.defaultMode = mode
                ToastPresenter.show("默认启动平台已设为 \(mode.label)", in: self)
            })
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        anchorPopover(sheet, to: indexPath)
        present(sheet, animated: true)
    }

    private func presentVideoScalePicker(from indexPath: IndexPath) {
        let sheet = UIAlertController(
            title: "短视频画面缩放",
            message: "调整抖音与 TikTok 竖屏视频的默认填充方式",
            preferredStyle: .actionSheet
        )
        for option in VideoScaleOption.allCases {
            let isSelected = store.settings.shortVideoScale == option
            let title = isSelected ? "\(option.rawValue) ✓" : option.rawValue
            sheet.addAction(UIAlertAction(title: title, style: .default) { [weak self] _ in
                self?.store.settings.shortVideoScale = option
            })
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        anchorPopover(sheet, to: indexPath)
        present(sheet, animated: true)
    }

    private func presentSpeedPicker(from indexPath: IndexPath) {
        let options: [Float] = [0.75, 1.0, 1.25, 1.5, 2.0]
        let sheet = UIAlertController(
            title: "默认播放倍速",
            message: "应用于长视频、短剧与剧集播放",
            preferredStyle: .actionSheet
        )
        for speed in options {
            let label = formattedSpeed(speed)
            let isSelected = abs(store.settings.defaultSpeed - speed) < 0.01
            sheet.addAction(UIAlertAction(title: isSelected ? "\(label) ✓" : label, style: .default) { [weak self] _ in
                self?.store.settings.defaultSpeed = speed
            })
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        anchorPopover(sheet, to: indexPath)
        present(sheet, animated: true)
    }

    private func presentSleepTimerPicker(from indexPath: IndexPath) {
        let options: [(title: String, value: Int?)] = [
            ("关闭", nil),
            ("15 分钟", 15),
            ("30 分钟", 30),
            ("45 分钟", 45),
            ("60 分钟", 60),
            ("播完当前集", 0),
        ]
        let sheet = UIAlertController(
            title: "定时关闭",
            message: "到达设定时间后自动暂停播放",
            preferredStyle: .actionSheet
        )
        for option in options {
            let isSelected = store.settings.sleepTimerMinutes == option.value
            let title = isSelected ? "\(option.title) ✓" : option.title
            sheet.addAction(UIAlertAction(title: title, style: .default) { [weak self] _ in
                self?.store.settings.sleepTimerMinutes = option.value
                if let minutes = option.value {
                    let msg = minutes == 0 ? "已设为播完当前集自动暂停" : "已设定 \(minutes) 分钟后自动暂停"
                    ToastPresenter.show(msg, in: self)
                } else {
                    ToastPresenter.show("已关闭定时关闭", in: self)
                }
            })
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        anchorPopover(sheet, to: indexPath)
        present(sheet, animated: true)
    }

    private func copyDiagnosticsToPasteboard() {
        let s = store.settings
        let activePeer = store.companions.first(where: \.active) ?? store.companions.first
        let allModes = ModeRegistry.shared.allModes
        let visibleCount = allModes.filter { !s.hiddenModes.contains($0) }.count
        let signedInModes = allModes
            .filter { $0.supportsAccount && store.modeStatuses[$0]?.signedIn == true }
            .map(\.rawValue)
            .joined(separator: ", ")

        #if targetEnvironment(macCatalyst)
        let platformName = "Mac Catalyst"
        #else
        let platformName = UIDevice.current.userInterfaceIdiom == .pad ? "iPadOS" : "iOS"
        #endif

        let report = """
        [MyDouyin 诊断信息]
        版本: v\(appVersion)
        内核桥接: \(coreBridgeSummary)
        内核接口: \(store.coreClient?.apiBaseURL.absoluteString ?? "无") | 伴侣在线: \(coreHealth?.companionOnline == true ? "是" : "否")
        环回代理绕过: \(store.loopbackProxyIntercepted ? "已启用（检测到代理拦截 127.0.0.1）" : "未触发（直连环回）")
        图片缓存: \(formattedImageCacheSize)
        运行环境: \(platformName) \(UIDevice.current.systemVersion) (\(UIDevice.current.model))
        外观主题: \(s.appearance.label) | 竖屏氛围光: \(s.oledAmbientGlow ? "开" : "关")
        当前平台: \(store.activeMode.label) (\(store.activeMode.rawValue)) | 默认启动: \(s.defaultMode.label)
        平台可见: \(visibleCount)/\(allModes.count) | 新增默认隐藏: \(s.newModesDisabled ? "是" : "否")
        播放偏好: \(formattedSpeed(s.defaultSpeed)) | 连播:\(s.autoplayNext ? "开" : "关") | 跳片头:\(s.skipIntroOutro ? "开" : "关") | 响度均衡:\(s.loudnessNorm ? "开" : "关") | 定时:\(formattedSleepTimer(s.sleepTimerMinutes))
        弹幕字幕: 弹幕\(s.danmakuEnabled ? "开" : "关")(密度\(Int(s.danmakuDensity * 100))%/字号\(Int(s.danmakuFontScale * 100))%/透明\(Int(s.danmakuOpacity * 100))%/区域\(Int(s.danmakuArea * 100))%) | 字幕\(s.subtitlesEnabled ? "开" : "关")(双语:\(s.subtitlesBilingual ? "开" : "关"))
        网络代理: \(s.overseasProxyURL.isEmpty ? "未配置" : s.overseasProxyURL) | TVBox代理:\(s.tvboxUseProxy ? "开" : "关") | TikTok地区:\(s.tiktokRegion)
        已登录平台: \(signedInModes.isEmpty ? "无" : signedInModes)
        活跃伴侣: \(activePeer.map { "\($0.name) (\($0.host):\($0.port), \($0.online ? "在线" : "离线"), \($0.lastSyncText))" } ?? "未配对")
        """

        UIPasteboard.general.string = report
        UINotificationFeedbackGenerator().notificationOccurred(.success)
        ToastPresenter.show("已复制诊断信息到剪贴板", in: self)
    }

    private func resetCoreConnection() {
        guard !isRecoveringCore else { return }
        isRecoveringCore = true
        UIImpactFeedbackGenerator(style: .medium).impactOccurred()
        tableView.reloadSections(IndexSet(integer: Section.about.rawValue), with: .none)
        Task { [weak self] in
            guard let self else { return }
            let ok = await self.store.recoverCoreIfNeeded(force: true)
            self.isRecoveringCore = false
            self.refreshCoreHealth()
            self.tableView.reloadSections(IndexSet(integer: Section.about.rawValue), with: .none)
            UINotificationFeedbackGenerator().notificationOccurred(ok ? .success : .warning)
            ToastPresenter.show(ok ? "内核连接已重置并恢复正常" : "内核重置未就绪，请稍后重试", in: self)
        }
    }

    private func clearImageCache() {
        guard !isClearingCache else { return }
        isClearingCache = true
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        tableView.reloadSections(IndexSet(integer: Section.about.rawValue), with: .none)
        Task { [weak self] in
            guard let self else { return }
            await ImagePipeline.shared.clearCache()
            let remaining = await ImagePipeline.shared.diskCacheSizeBytes()
            self.imageCacheBytes = remaining
            self.isClearingCache = false
            self.tableView.reloadSections(IndexSet(integer: Section.about.rawValue), with: .none)
            UINotificationFeedbackGenerator().notificationOccurred(.success)
            ToastPresenter.show("已清理图片缓存", in: self)
        }
    }

    private func anchorPopover(_ alert: UIAlertController, to indexPath: IndexPath) {
        guard let popover = alert.popoverPresentationController else { return }
        if let cell = tableView.cellForRow(at: indexPath) {
            popover.sourceView = cell
            popover.sourceRect = cell.bounds
        } else {
            popover.sourceView = view
            popover.sourceRect = CGRect(x: view.bounds.midX, y: view.bounds.midY, width: 1, height: 1)
        }
    }
}

// MARK: - UITableViewDataSource & UITableViewDelegate

extension SettingsViewController: UITableViewDataSource, UITableViewDelegate {

    func numberOfSections(in tableView: UITableView) -> Int {
        Section.allCases.count
    }

    func tableView(_ tableView: UITableView, titleForHeaderInSection section: Int) -> String? {
        Section(rawValue: section)?.headerTitle
    }

    func tableView(_ tableView: UITableView, numberOfRowsInSection section: Int) -> Int {
        guard let sec = Section(rawValue: section) else { return 0 }
        switch sec {
        case .companion: return 1
        case .appearance: return AppearanceRow.allCases.count
        case .playback: return PlaybackRow.allCases.count
        case .platforms: return PlatformRow.allCases.count
        case .about: return AboutRow.allCases.count
        }
    }

    func tableView(_ tableView: UITableView, cellForRowAt indexPath: IndexPath) -> UITableViewCell {
        guard let section = Section(rawValue: indexPath.section) else { return UITableViewCell() }

        switch section {
        case .companion:
            let cell = tableView.dequeueReusableCell(
                withIdentifier: SettingsCompanionSummaryCell.reuseId,
                for: indexPath
            ) as! SettingsCompanionSummaryCell
            let activePeer = store.companions.first(where: \.active) ?? store.companions.first
            cell.configure(peer: activePeer, accent: Theme.accent(for: store.activeMode))
            return cell

        case .appearance:
            guard let row = AppearanceRow(rawValue: indexPath.row) else { return UITableViewCell() }
            switch row {
            case .theme:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsAppearanceCell.reuseId,
                    for: indexPath
                ) as! SettingsAppearanceCell
                cell.configure(selected: store.settings.appearance) { [weak self] mode in
                    self?.mutateSettingsWithoutReload {
                        self?.store.settings.appearance = mode
                    }
                }
                return cell

            case .defaultMode:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsValueCell.reuseId,
                    for: indexPath
                ) as! SettingsValueCell
                cell.configure(
                    symbol: "sparkles",
                    badgeColor: Theme.accent(for: store.settings.defaultMode),
                    title: "默认启动平台",
                    value: store.settings.defaultMode.label,
                    showsDisclosure: true
                )
                return cell

            case .ambientGlow:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsSwitchCell.reuseId,
                    for: indexPath
                ) as! SettingsSwitchCell
                cell.configure(
                    symbol: "sun.max",
                    badgeColor: SettingsPalette.amber,
                    title: "竖屏氛围光",
                    subtitle: "暗部边缘柔和取色微光",
                    isOn: store.settings.oledAmbientGlow
                ) { [weak self] isOn in
                    self?.mutateSettingsWithoutReload {
                        self?.store.settings.oledAmbientGlow = isOn
                    }
                }
                return cell

            case .shortVideoScale:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsValueCell.reuseId,
                    for: indexPath
                ) as! SettingsValueCell
                cell.configure(
                    symbol: "aspectratio",
                    badgeColor: SettingsPalette.indigo,
                    title: "短视频画面缩放",
                    value: store.settings.shortVideoScale.rawValue,
                    showsDisclosure: true
                )
                return cell
            }

        case .playback:
            guard let row = PlaybackRow(rawValue: indexPath.row) else { return UITableViewCell() }
            switch row {
            case .defaultSpeed:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsValueCell.reuseId,
                    for: indexPath
                ) as! SettingsValueCell
                cell.configure(
                    symbol: "gauge.with.needle",
                    badgeColor: SettingsPalette.cobalt,
                    title: "默认播放倍速",
                    value: formattedSpeed(store.settings.defaultSpeed),
                    showsDisclosure: true,
                    tabularValue: true
                )
                return cell

            case .autoplayNext:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsSwitchCell.reuseId,
                    for: indexPath
                ) as! SettingsSwitchCell
                cell.configure(
                    symbol: "forward.end",
                    badgeColor: SettingsPalette.emerald,
                    title: "自动连播下一集",
                    subtitle: nil,
                    isOn: store.settings.autoplayNext
                ) { [weak self] isOn in
                    self?.mutateSettingsWithoutReload {
                        self?.store.settings.autoplayNext = isOn
                    }
                }
                return cell

            case .skipIntroOutro:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsSwitchCell.reuseId,
                    for: indexPath
                ) as! SettingsSwitchCell
                cell.configure(
                    symbol: "forward.frame",
                    badgeColor: SettingsPalette.teal,
                    title: "跳过片头片尾",
                    subtitle: nil,
                    isOn: store.settings.skipIntroOutro
                ) { [weak self] isOn in
                    self?.mutateSettingsWithoutReload {
                        self?.store.settings.skipIntroOutro = isOn
                    }
                }
                return cell

            case .loudnessNorm:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsSwitchCell.reuseId,
                    for: indexPath
                ) as! SettingsSwitchCell
                cell.configure(
                    symbol: "waveform",
                    badgeColor: SettingsPalette.violet,
                    title: "响度均衡",
                    subtitle: "平滑不同平台之间的音量差异",
                    isOn: store.settings.loudnessNorm
                ) { [weak self] isOn in
                    self?.mutateSettingsWithoutReload {
                        self?.store.settings.loudnessNorm = isOn
                    }
                }
                return cell

            case .sleepTimer:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsValueCell.reuseId,
                    for: indexPath
                ) as! SettingsValueCell
                cell.configure(
                    symbol: "moon.zzz",
                    badgeColor: SettingsPalette.indigo,
                    title: "定时关闭",
                    value: formattedSleepTimer(store.settings.sleepTimerMinutes),
                    showsDisclosure: true,
                    tabularValue: true
                )
                return cell

            case .danmakuAndSubtitles:
                let cell = tableView.dequeueReusableCell(
                    withIdentifier: SettingsValueCell.reuseId,
                    for: indexPath
                ) as! SettingsValueCell
                cell.configure(
                    symbol: "captions.bubble",
                    badgeColor: SettingsPalette.rose,
                    title: "弹幕与双语字幕",
                    value: danmakuSummaryText(),
                    showsDisclosure: true
                )
                return cell
            }

        case .platforms:
            guard let row = PlatformRow(rawValue: indexPath.row) else { return UITableViewCell() }
            let cell = tableView.dequeueReusableCell(
                withIdentifier: SettingsValueCell.reuseId,
                for: indexPath
            ) as! SettingsValueCell
            switch row {
            case .visibilityAndGroups:
                cell.configure(
                    symbol: "square.grid.2x2",
                    badgeColor: SettingsPalette.cobalt,
                    title: "平台显隐与分组",
                    value: visibleModesCountText(),
                    showsDisclosure: true,
                    tabularValue: true
                )
            case .accountsAndProxy:
                cell.configure(
                    symbol: "person.crop.circle",
                    badgeColor: SettingsPalette.emerald,
                    title: "平台账号与代理",
                    value: signedInCountText(),
                    showsDisclosure: true,
                    tabularValue: true
                )
            case .pluginMarket:
                cell.configure(
                    symbol: "puzzlepiece.extension",
                    badgeColor: SettingsPalette.cobalt,
                    title: "插件市场",
                    value: ModeRegistry.shared.installedPlugins.map { "\($0.count) 已安装" },
                    showsDisclosure: true,
                    tabularValue: true
                )
            }
            return cell

        case .about:
            guard let row = AboutRow(rawValue: indexPath.row) else { return UITableViewCell() }
            let cell = tableView.dequeueReusableCell(
                withIdentifier: SettingsValueCell.reuseId,
                for: indexPath
            ) as! SettingsValueCell
            switch row {
            case .version:
                cell.configure(
                    symbol: "info.circle",
                    badgeColor: SettingsPalette.slate,
                    title: "当前版本",
                    value: "v\(appVersion)",
                    showsDisclosure: false,
                    selectable: false
                )
            case .coreBridge:
                cell.configure(
                    symbol: "cpu",
                    badgeColor: SettingsPalette.graphite,
                    title: "内核桥接状态",
                    subtitle: store.loopbackProxyIntercepted ? "已检测到系统代理拦截环回，自动启用原生绕过" : nil,
                    value: coreBridgeSummary,
                    showsDisclosure: false,
                    selectable: false
                )
            case .resetCoreConnection:
                cell.configure(
                    symbol: "arrow.triangle.2.circlepath",
                    badgeColor: SettingsPalette.cobalt,
                    title: "重置内核连接",
                    subtitle: "切后台断流或无法加载时手动重建连接",
                    value: isRecoveringCore ? "重置中…" : nil,
                    showsDisclosure: false,
                    selectable: !isRecoveringCore
                )
            case .clearImageCache:
                cell.configure(
                    symbol: "trash",
                    badgeColor: SettingsPalette.amber,
                    title: "清理图片缓存",
                    value: formattedImageCacheSize,
                    showsDisclosure: false,
                    selectable: !isClearingCache,
                    tabularValue: true
                )
            case .copyDiagnostics:
                cell.configure(
                    symbol: "doc.on.doc",
                    badgeColor: Theme.accent(for: store.activeMode),
                    title: "复制诊断信息",
                    value: nil,
                    showsDisclosure: false,
                    selectable: true,
                    titleColor: Theme.accent(for: store.activeMode)
                )
            }
            return cell
        }
    }

    func tableView(_ tableView: UITableView, didSelectRowAt indexPath: IndexPath) {
        tableView.deselectRow(at: indexPath, animated: true)
        guard let section = Section(rawValue: indexPath.section) else { return }

        switch section {
        case .companion:
            router.openCompanion(from: self)

        case .appearance:
            guard let row = AppearanceRow(rawValue: indexPath.row) else { return }
            switch row {
            case .theme:
                presentAppearancePicker(from: indexPath)
            case .defaultMode:
                presentDefaultModePicker(from: indexPath)
            case .shortVideoScale:
                presentVideoScalePicker(from: indexPath)
            case .ambientGlow:
                break
            }

        case .playback:
            guard let row = PlaybackRow(rawValue: indexPath.row) else { return }
            switch row {
            case .defaultSpeed:
                presentSpeedPicker(from: indexPath)
            case .sleepTimer:
                presentSleepTimerPicker(from: indexPath)
            case .danmakuAndSubtitles:
                let vc = DanmakuSubtitleSettingsViewController(store: store)
                navigationController?.pushViewController(vc, animated: true)
            case .autoplayNext, .skipIntroOutro, .loudnessNorm:
                break
            }

        case .platforms:
            guard let row = PlatformRow(rawValue: indexPath.row) else { return }
            switch row {
            case .visibilityAndGroups:
                let vc = PlatformManagementViewController(store: store)
                navigationController?.pushViewController(vc, animated: true)
            case .accountsAndProxy:
                router.openAccounts(highlighting: nil, from: self)
            case .pluginMarket:
                navigationController?.pushViewController(PluginMarketViewController(store: store, router: router), animated: true)
            }

        case .about:
            guard let row = AboutRow(rawValue: indexPath.row) else { return }
            switch row {
            case .resetCoreConnection:
                resetCoreConnection()
            case .clearImageCache:
                clearImageCache()
            case .copyDiagnostics:
                copyDiagnosticsToPasteboard()
            case .version, .coreBridge:
                break
            }
        }
    }
}

// MARK: - Shared Native Settings Palette & Reusable Controls

enum SettingsPalette {
    static let cobalt = Theme.dynamic(light: UIColor(hex: 0x006CE0), dark: UIColor(hex: 0x0A84FF))
    static let indigo = Theme.dynamic(light: UIColor(hex: 0x4F46E5), dark: UIColor(hex: 0x6D6BFF))
    static let violet = Theme.dynamic(light: UIColor(hex: 0x7C3AED), dark: UIColor(hex: 0xA26BFF))
    static let rose = Theme.dynamic(light: UIColor(hex: 0xE11D48), dark: UIColor(hex: 0xFB4E6E))
    static let emerald = Theme.dynamic(light: UIColor(hex: 0x16A34A), dark: UIColor(hex: 0x30D158))
    static let teal = Theme.dynamic(light: UIColor(hex: 0x0D9488), dark: UIColor(hex: 0x2DD4BF))
    static let amber = Theme.dynamic(light: UIColor(hex: 0xD97706), dark: UIColor(hex: 0xFF9F0A))
    static let slate = Theme.dynamic(light: UIColor(hex: 0x475569), dark: UIColor(hex: 0x64748B))
    static let graphite = Theme.dynamic(light: UIColor(hex: 0x334155), dark: UIColor(hex: 0x525B6B))
}

/// Clean borderless monochrome SF Symbol leading icon (no colored square background).
@MainActor
final class SettingsIconBadgeView: UIView {
    private let iconView = UIImageView()

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        translatesAutoresizingMaskIntoConstraints = false

        iconView.contentMode = .scaleAspectFit
        iconView.tintColor = Theme.textSecondary
        iconView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(iconView)

        NSLayoutConstraint.activate([
            widthAnchor.constraint(equalToConstant: 24),
            heightAnchor.constraint(equalToConstant: 24),
            iconView.centerXAnchor.constraint(equalTo: centerXAnchor),
            iconView.centerYAnchor.constraint(equalTo: centerYAnchor),
            iconView.widthAnchor.constraint(lessThanOrEqualToConstant: 22),
            iconView.heightAnchor.constraint(lessThanOrEqualToConstant: 22),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(symbol: String, color: UIColor, pointSize: CGFloat = 18) {
        backgroundColor = .clear
        iconView.tintColor = Theme.textPrimary.withAlphaComponent(0.76)
        let config = UIImage.SymbolConfiguration(pointSize: pointSize, weight: .regular)
        iconView.image = UIImage(systemName: symbol, withConfiguration: config)
    }
}

/// Framed official porcelain platform icon with dynamic hairline border for Light & Dark cells.
@MainActor
final class SettingsModeIconView: UIView {
    private let imageView = UIImageView()

    init(size: CGFloat = 30) {
        super.init(frame: .zero)
        translatesAutoresizingMaskIntoConstraints = false
        backgroundColor = Theme.surfaceElevated
        applyContinuousCorners(size * 0.25)
        clipsToBounds = true
        layer.borderWidth = 1.0 / UIScreen.main.scale

        imageView.contentMode = .scaleAspectFill
        imageView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(imageView)

        NSLayoutConstraint.activate([
            widthAnchor.constraint(equalToConstant: size),
            heightAnchor.constraint(equalToConstant: size),
            imageView.topAnchor.constraint(equalTo: topAnchor),
            imageView.leadingAnchor.constraint(equalTo: leadingAnchor),
            imageView.trailingAnchor.constraint(equalTo: trailingAnchor),
            imageView.bottomAnchor.constraint(equalTo: bottomAnchor),
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: SettingsModeIconView, _) in
            self.updateBorder()
        }
        updateBorder()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func updateBorder() {
        layer.borderColor = Theme.hairline.resolvedColor(with: traitCollection).cgColor
    }

    func configure(mode: ModeID) {
        ModeIcon.apply(mode, to: imageView)
    }
}

/// Helper to give every `.insetGrouped` cell consistent Porcelain/Black Hole surfaces and press highlights.
@MainActor
func applyNativeSettingsCellChrome(_ cell: UITableViewCell, selectable: Bool = true) {
    cell.backgroundColor = Theme.surface
    cell.selectionStyle = selectable ? .default : .none
    if selectable {
        let selectedBG = UIView()
        selectedBG.backgroundColor = Theme.surfaceElevated
        cell.selectedBackgroundView = selectedBG
    } else {
        cell.selectedBackgroundView = nil
    }
}

// MARK: - Settings Cells

@MainActor
private final class SettingsCompanionSummaryCell: UITableViewCell {
    static let reuseId = "SettingsCompanionSummaryCell"

    private let iconContainer = UIView()
    private let iconView = UIImageView()
    private let statusHalo = UIView()
    private let statusDot = UIView()
    private let nameLabel = UILabel()
    private let metaLabel = UILabel()
    private let statusPill = PillBadgeView()

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: true)
        accessoryType = .disclosureIndicator

        iconContainer.backgroundColor = .clear
        iconContainer.layer.borderWidth = 0
        iconContainer.translatesAutoresizingMaskIntoConstraints = false

        let symbolConfig = UIImage.SymbolConfiguration(pointSize: 22, weight: .regular)
        iconView.image = UIImage(systemName: "desktopcomputer", withConfiguration: symbolConfig)
        iconView.contentMode = .scaleAspectFit
        iconView.translatesAutoresizingMaskIntoConstraints = false
        iconContainer.addSubview(iconView)

        statusHalo.layer.cornerRadius = 6
        statusHalo.translatesAutoresizingMaskIntoConstraints = false

        statusDot.layer.cornerRadius = 3.5
        statusDot.translatesAutoresizingMaskIntoConstraints = false
        statusHalo.addSubview(statusDot)

        nameLabel.font = .systemFont(ofSize: 16, weight: .semibold)
        nameLabel.textColor = Theme.textPrimary
        nameLabel.numberOfLines = 1
        nameLabel.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        nameLabel.translatesAutoresizingMaskIntoConstraints = false

        metaLabel.font = Theme.Font.tabularMeta(size: 12.5, weight: .regular)
        metaLabel.textColor = Theme.textSecondary
        metaLabel.numberOfLines = 1
        metaLabel.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        metaLabel.translatesAutoresizingMaskIntoConstraints = false

        statusPill.translatesAutoresizingMaskIntoConstraints = false
        statusPill.setContentCompressionResistancePriority(.required, for: .horizontal)
        statusPill.setContentHuggingPriority(.required, for: .horizontal)

        let titleRow = UIStackView(arrangedSubviews: [statusHalo, nameLabel])
        titleRow.axis = .horizontal
        titleRow.alignment = .center
        titleRow.spacing = 6
        titleRow.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        titleRow.translatesAutoresizingMaskIntoConstraints = false

        let textStack = UIStackView(arrangedSubviews: [titleRow, metaLabel])
        textStack.axis = .vertical
        textStack.spacing = 4
        textStack.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        textStack.translatesAutoresizingMaskIntoConstraints = false

        contentView.addSubview(iconContainer)
        contentView.addSubview(textStack)
        contentView.addSubview(statusPill)

        NSLayoutConstraint.activate([
            iconContainer.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            iconContainer.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
            iconContainer.widthAnchor.constraint(equalToConstant: 24),
            iconContainer.heightAnchor.constraint(equalToConstant: 24),

            iconView.centerXAnchor.constraint(equalTo: iconContainer.centerXAnchor),
            iconView.centerYAnchor.constraint(equalTo: iconContainer.centerYAnchor),

            statusHalo.widthAnchor.constraint(equalToConstant: 12),
            statusHalo.heightAnchor.constraint(equalToConstant: 12),
            statusDot.centerXAnchor.constraint(equalTo: statusHalo.centerXAnchor),
            statusDot.centerYAnchor.constraint(equalTo: statusHalo.centerYAnchor),
            statusDot.widthAnchor.constraint(equalToConstant: 7),
            statusDot.heightAnchor.constraint(equalToConstant: 7),

            textStack.leadingAnchor.constraint(equalTo: iconContainer.trailingAnchor, constant: Theme.Space.md),
            textStack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 14),
            textStack.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -14),
            textStack.trailingAnchor.constraint(lessThanOrEqualTo: statusPill.leadingAnchor, constant: -Theme.Space.sm),

            statusPill.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.sm),
            statusPill.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: SettingsCompanionSummaryCell, _) in
            self.updateBorder()
        }
        updateBorder()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func updateBorder() {
        iconContainer.layer.borderColor = Theme.hairline.resolvedColor(with: traitCollection).cgColor
    }

    func configure(peer: CompanionDevice?, accent: UIColor) {
        iconView.tintColor = Theme.textPrimary.withAlphaComponent(0.82)
        if let peer {
            let dotColor = peer.online ? Theme.positive : Theme.warning
            statusDot.backgroundColor = dotColor
            statusHalo.backgroundColor = dotColor.withAlphaComponent(0.20)
            nameLabel.text = peer.name
            metaLabel.text = "\(peer.host):\(peer.port) · \(peer.lastSyncText)"
            statusPill.configure(
                text: peer.online ? "已连接" : "离线",
                fill: dotColor.withAlphaComponent(0.14),
                ink: dotColor
            )
        } else {
            statusDot.backgroundColor = Theme.warning
            statusHalo.backgroundColor = Theme.warning.withAlphaComponent(0.20)
            nameLabel.text = "尚未连接客厅伴侣"
            metaLabel.text = "配对桌面或 NAS 同步账号与历史"
            statusPill.configure(
                text: "去配对",
                fill: Theme.surfaceElevated,
                ink: Theme.textSecondary
            )
        }
    }
}

@MainActor
private final class SettingsAppearanceCell: UITableViewCell {
    static let reuseId = "SettingsAppearanceCell"

    private let badge = SettingsIconBadgeView()
    private let titleLabel = UILabel()
    private let pickerButton = UIButton(type: .system)
    private var onSelect: ((AppAppearanceMode) -> Void)?

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: true)

        badge.configure(symbol: "circle.lefthalf.filled", color: SettingsPalette.indigo)

        titleLabel.text = "外观主题"
        titleLabel.font = Theme.Font.body()
        titleLabel.textColor = Theme.textPrimary
        titleLabel.setContentCompressionResistancePriority(.defaultHigh, for: .horizontal)
        titleLabel.translatesAutoresizingMaskIntoConstraints = false

        var config = UIButton.Configuration.plain()
        config.baseForegroundColor = Theme.textSecondary
        config.contentInsets = NSDirectionalEdgeInsets(top: 6, leading: 8, bottom: 6, trailing: 0)
        config.indicator = .popup
        config.titleTextAttributesTransformer = UIConfigurationTextAttributesTransformer { incoming in
            var out = incoming
            out.font = UIFont.systemFont(ofSize: 14, weight: .regular)
            out.foregroundColor = Theme.textSecondary
            return out
        }
        pickerButton.configuration = config
        pickerButton.showsMenuAsPrimaryAction = true
        pickerButton.changesSelectionAsPrimaryAction = true
        pickerButton.setContentHuggingPriority(.required, for: .horizontal)
        pickerButton.setContentCompressionResistancePriority(.required, for: .horizontal)
        pickerButton.translatesAutoresizingMaskIntoConstraints = false

        contentView.addSubview(badge)
        contentView.addSubview(titleLabel)
        contentView.addSubview(pickerButton)

        let minHeight = contentView.heightAnchor.constraint(greaterThanOrEqualToConstant: 48)
        minHeight.priority = .defaultHigh

        NSLayoutConstraint.activate([
            minHeight,
            badge.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            badge.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            titleLabel.leadingAnchor.constraint(equalTo: badge.trailingAnchor, constant: Theme.Space.md),
            titleLabel.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            pickerButton.leadingAnchor.constraint(greaterThanOrEqualTo: titleLabel.trailingAnchor, constant: Theme.Space.md),
            pickerButton.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
            pickerButton.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(selected: AppAppearanceMode, onSelect: @escaping (AppAppearanceMode) -> Void) {
        self.onSelect = onSelect

        let actions = AppAppearanceMode.allCases.map { mode in
            let symbolName: String
            switch mode {
            case .system: symbolName = "circle.lefthalf.filled"
            case .light: symbolName = "sun.max"
            case .dark: symbolName = "moon.stars"
            }
            return UIAction(
                title: mode.label,
                image: UIImage(systemName: symbolName),
                state: mode == selected ? .on : .off
            ) { [weak self] _ in
                UIImpactFeedbackGenerator(style: .light).impactOccurred()
                self?.onSelect?(mode)
            }
        }
        pickerButton.menu = UIMenu(children: actions)
    }
}

@MainActor
final class SettingsValueCell: UITableViewCell {
    static let reuseId = "SettingsValueCell"

    private let badge = SettingsIconBadgeView()
    private let titleLabel = UILabel()
    private let subtitleLabel = UILabel()
    private let valueLabel = UILabel()
    private let textStack = UIStackView()

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: true)

        titleLabel.font = Theme.Font.body()
        titleLabel.textColor = Theme.textPrimary
        titleLabel.setContentCompressionResistancePriority(.defaultHigh, for: .horizontal)

        subtitleLabel.font = Theme.Font.meta()
        subtitleLabel.textColor = Theme.textSecondary
        subtitleLabel.numberOfLines = 2
        subtitleLabel.isHidden = true

        textStack.axis = .vertical
        textStack.spacing = 2
        textStack.translatesAutoresizingMaskIntoConstraints = false
        textStack.addArrangedSubview(titleLabel)
        textStack.addArrangedSubview(subtitleLabel)

        valueLabel.font = Theme.Font.body()
        valueLabel.textColor = Theme.textSecondary
        valueLabel.textAlignment = .right
        valueLabel.lineBreakMode = .byTruncatingMiddle
        valueLabel.translatesAutoresizingMaskIntoConstraints = false
        valueLabel.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        valueLabel.setContentHuggingPriority(.required, for: .horizontal)

        contentView.addSubview(badge)
        contentView.addSubview(textStack)
        contentView.addSubview(valueLabel)

        let minHeight = contentView.heightAnchor.constraint(greaterThanOrEqualToConstant: 48)
        minHeight.priority = .defaultHigh

        NSLayoutConstraint.activate([
            minHeight,
            badge.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            badge.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            textStack.leadingAnchor.constraint(equalTo: badge.trailingAnchor, constant: Theme.Space.md),
            textStack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 10),
            textStack.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -10),
            textStack.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            valueLabel.leadingAnchor.constraint(greaterThanOrEqualTo: textStack.trailingAnchor, constant: Theme.Space.md),
            valueLabel.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.md),
            valueLabel.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(
        symbol: String,
        badgeColor: UIColor,
        title: String,
        subtitle: String? = nil,
        value: String?,
        showsDisclosure: Bool,
        selectable: Bool = true,
        tabularValue: Bool = false,
        titleColor: UIColor = Theme.textPrimary,
        isDimmed: Bool = false
    ) {
        badge.configure(symbol: symbol, color: badgeColor)
        titleLabel.text = title
        titleLabel.textColor = titleColor
        if let subtitle, !subtitle.isEmpty {
            subtitleLabel.text = subtitle
            subtitleLabel.isHidden = false
        } else {
            subtitleLabel.isHidden = true
        }
        valueLabel.text = value
        valueLabel.isHidden = (value == nil)
        valueLabel.font = tabularValue
            ? Theme.Font.tabularMeta(size: 14, weight: .regular)
            : .systemFont(ofSize: 14, weight: .regular)
        accessoryType = showsDisclosure ? .disclosureIndicator : .none
        applyNativeSettingsCellChrome(self, selectable: selectable && !isDimmed)
        contentView.alpha = isDimmed ? 0.45 : 1.0
    }
}

@MainActor
final class SettingsSwitchCell: UITableViewCell {
    static let reuseId = "SettingsSwitchCell"

    private let badge = SettingsIconBadgeView()
    private let titleLabel = UILabel()
    private let subtitleLabel = UILabel()
    private let textStack = UIStackView()
    private let toggle = UISwitch()
    private var onToggle: ((Bool) -> Void)?

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: false)

        titleLabel.font = Theme.Font.body()
        titleLabel.textColor = Theme.textPrimary

        subtitleLabel.font = Theme.Font.meta()
        subtitleLabel.textColor = Theme.textSecondary
        subtitleLabel.numberOfLines = 2
        subtitleLabel.isHidden = true

        textStack.axis = .vertical
        textStack.spacing = 2
        textStack.translatesAutoresizingMaskIntoConstraints = false
        textStack.addArrangedSubview(titleLabel)
        textStack.addArrangedSubview(subtitleLabel)

        toggle.onTintColor = Theme.positive
        toggle.translatesAutoresizingMaskIntoConstraints = false
        toggle.addTarget(self, action: #selector(toggleChanged), for: .valueChanged)

        contentView.addSubview(badge)
        contentView.addSubview(textStack)
        contentView.addSubview(toggle)

        let minHeight = contentView.heightAnchor.constraint(greaterThanOrEqualToConstant: 48)
        minHeight.priority = .defaultHigh

        NSLayoutConstraint.activate([
            minHeight,
            badge.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            badge.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            textStack.leadingAnchor.constraint(equalTo: badge.trailingAnchor, constant: Theme.Space.md),
            textStack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 10),
            textStack.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -10),
            textStack.trailingAnchor.constraint(lessThanOrEqualTo: toggle.leadingAnchor, constant: -Theme.Space.md),

            toggle.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
            toggle.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(
        symbol: String,
        badgeColor: UIColor,
        title: String,
        subtitle: String?,
        isOn: Bool,
        isEnabled: Bool = true,
        onToggle: @escaping (Bool) -> Void
    ) {
        badge.configure(symbol: symbol, color: badgeColor)
        titleLabel.text = title
        if let subtitle, !subtitle.isEmpty {
            subtitleLabel.text = subtitle
            subtitleLabel.isHidden = false
        } else {
            subtitleLabel.isHidden = true
        }
        self.onToggle = onToggle
        toggle.setOn(isOn, animated: false)
        toggle.isEnabled = isEnabled
        contentView.alpha = isEnabled ? 1.0 : 0.45
    }

    @objc private func toggleChanged() {
        onToggle?(toggle.isOn)
    }
}
