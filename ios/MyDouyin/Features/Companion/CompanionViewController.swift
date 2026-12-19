import UIKit

/// Desktop / NAS companion pairing and sync, on the core's companion API
/// (status, discover, pair, sync, activate, unpair, saved).
@MainActor
final class CompanionViewController: UIViewController {

    private let store: AppStore
    private let tableView = UITableView(frame: .zero, style: .insetGrouped)

    private var isSyncing = false
    private var isScanning = false
    /// Peers the last LAN scan found that are not saved yet; nil before any scan.
    private var discovered: [CompanionDevice]?
    private var syncTask: Task<Void, Never>?
    private var scanTask: Task<Void, Never>?

    private enum Section: Int, CaseIterable {
        case activeStatus
        case discovered
        case savedPeers
        case addCompanion
        case explanation

        var headerTitle: String? {
            switch self {
            case .activeStatus: return nil
            case .discovered: return "局域网发现"
            case .savedPeers: return "已保存的伴侣"
            case .addCompanion: return "添加新伴侣"
            case .explanation: return "伴侣说明"
            }
        }
    }

    private enum AddRow: Int, CaseIterable {
        case scanLAN
        case scanQR
        case manualPair
    }

    private static let defaultPort = CompanionPairQRParser.defaultPort

    init(store: AppStore) {
        self.store = store
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        title = "桌面 / NAS 伴侣"
        navigationItem.largeTitleDisplayMode = .never
        view.backgroundColor = Theme.canvas

        setupTableView()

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
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        Task { await store.refreshCompanion() }
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        scanTask?.cancel()
    }

    private func setupTableView() {
        tableView.translatesAutoresizingMaskIntoConstraints = false
        tableView.backgroundColor = Theme.canvas
        tableView.separatorColor = Theme.hairline
        tableView.rowHeight = UITableView.automaticDimension
        tableView.estimatedRowHeight = 64
        tableView.cellLayoutMarginsFollowReadableWidth = true
        tableView.dataSource = self
        tableView.delegate = self

        tableView.register(CompanionActiveCardCell.self, forCellReuseIdentifier: CompanionActiveCardCell.reuseId)
        tableView.register(CompanionPeerCell.self, forCellReuseIdentifier: CompanionPeerCell.reuseId)
        tableView.register(CompanionActionCell.self, forCellReuseIdentifier: CompanionActionCell.reuseId)

        view.addSubview(tableView)
        NSLayoutConstraint.activate([
            tableView.topAnchor.constraint(equalTo: view.topAnchor),
            tableView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            tableView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            tableView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
    }

    @objc private func handleStoreUpdate() {
        guard isViewLoaded else { return }
        if let discovered {
            let saved = Set(store.companions.map(\.id))
            self.discovered = discovered.filter { !saved.contains($0.id) }
        }
        tableView.reloadData()
    }

    private var activeCompanion: CompanionDevice? {
        store.companions.first(where: \.active)
    }

    // MARK: - Actions

    /// POST /api/v1/companion/sync: pulls the desktop's accounts, history and MyTV setup.
    private func triggerSyncNow() {
        guard !isSyncing else { return }
        guard let peer = activeCompanion else {
            ToastPresenter.show("请先配对并选择一台伴侣设备", in: self)
            return
        }
        isSyncing = true
        tableView.reloadSections(IndexSet(integer: Section.activeStatus.rawValue), with: .none)
        syncTask = Task { [weak self] in
            guard let self else { return }
            do {
                let result = try await self.store.syncCompanion()
                UINotificationFeedbackGenerator().notificationOccurred(.success)
                ToastPresenter.show("已与 \(peer.name) 同步：\(result.files) 个文件、\(result.history) 条历史", in: self)
            } catch {
                UINotificationFeedbackGenerator().notificationOccurred(.error)
                ToastPresenter.show("同步失败：\(error.localizedDescription)", in: self)
            }
            self.isSyncing = false
            self.tableView.reloadData()
        }
    }

    /// GET /api/v1/companion/discover: the desktops answering the LAN UDP probe.
    private func triggerLANScan() {
        guard !isScanning else { return }
        isScanning = true
        tableView.reloadData()
        scanTask?.cancel()
        scanTask = Task { [weak self] in
            guard let self else { return }
            do {
                let peers = try await self.store.client().discoverCompanions()
                guard !Task.isCancelled else { return }
                let saved = Set(self.store.companions.map(\.id))
                self.discovered = peers.filter { !saved.contains($0.id) }.map { peer in
                    CompanionDevice(
                        id: peer.id, name: peer.name.isEmpty ? peer.host : peer.name, host: peer.host,
                        port: peer.port > 0 ? peer.port : Self.defaultPort, version: peer.version,
                        online: true, active: false, capabilities: [], lastSyncText: "点按输入配对码"
                    )
                }
                ToastPresenter.show(peers.isEmpty ? "局域网里没有发现伴侣" : "发现 \(peers.count) 台伴侣", in: self)
            } catch {
                guard !Task.isCancelled else { return }
                self.discovered = []
                ToastPresenter.show("扫描失败：\(error.localizedDescription)", in: self)
            }
            self.isScanning = false
            self.tableView.reloadData()
        }
    }

    /// The desktop's pairing QR: a full address pairs at once; a bare code pairs with the one peer
    /// the LAN scan found, else fills the code into the manual form.
    private func presentQRScanner() {
        let scanner = CompanionQRScannerViewController(
            onScan: { [weak self] payload in self?.handleScanned(payload) },
            onManualEntry: { [weak self] in self?.presentPairingAlert() }
        )
        present(scanner, animated: true)
    }

    private func handleScanned(_ payload: CompanionPairQRPayload) {
        if !payload.isCodeOnly {
            pair(host: payload.host, port: payload.port, code: payload.code)
        } else if let peers = discovered, peers.count == 1 {
            pair(host: peers[0].host, port: peers[0].port, code: payload.code)
        } else {
            presentPairingAlert(code: payload.code)
        }
    }

    /// Host, port and the 6-digit code the desktop shows; a discovered peer fills in its address.
    private func presentPairingAlert(prefill: CompanionDevice? = nil, code: String? = nil) {
        let alert = UIAlertController(
            title: prefill.map { "配对 \($0.name)" } ?? "手动配对桌面 / NAS 伴侣",
            message: "输入桌面端「客厅伴侣」里显示的 6 位配对码",
            preferredStyle: .alert
        )
        alert.addTextField { field in
            field.placeholder = "主机 IP 或域名（例如：192.168.1.30）"
            field.text = prefill?.host
            field.keyboardType = .URL
            field.autocapitalizationType = .none
            field.autocorrectionType = .no
            field.clearButtonMode = .whileEditing
        }
        alert.addTextField { field in
            field.placeholder = "端口（默认 \(Self.defaultPort)）"
            field.text = String(prefill?.port ?? Self.defaultPort)
            field.keyboardType = .numberPad
        }
        alert.addTextField { field in
            field.placeholder = "6 位配对码"
            field.text = code
            field.keyboardType = .numberPad
        }
        alert.addAction(UIAlertAction(title: "配对并连接", style: .default) { [weak self, weak alert] _ in
            guard let self else { return }
            let fields = (alert?.textFields ?? []).map { ($0.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines) }
            guard fields.count == 3, !fields[0].isEmpty else {
                ToastPresenter.show("请输入伴侣主机 IP 或域名", in: self)
                return
            }
            guard fields[2].count == 6, fields[2].allSatisfy(\.isNumber) else {
                ToastPresenter.show("配对码是 6 位数字", in: self)
                return
            }
            self.pair(host: fields[0], port: Int(fields[1]) ?? Self.defaultPort, code: fields[2])
        })
        alert.addAction(UIAlertAction(title: "取消", style: .cancel))
        present(alert, animated: true)
    }

    private func pair(host: String, port: Int, code: String) {
        Task { [weak self] in
            guard let self else { return }
            do {
                let result = try await self.store.pairCompanion(host: host, port: port, code: code)
                self.discovered = self.discovered?.filter { $0.id != result.peerId }
                UINotificationFeedbackGenerator().notificationOccurred(.success)
                ToastPresenter.show("已配对 \(result.peerName.isEmpty ? host : result.peerName)", in: self)
                self.tableView.reloadData()
            } catch {
                UINotificationFeedbackGenerator().notificationOccurred(.error)
                ToastPresenter.show("配对失败：\(error.localizedDescription)", in: self)
            }
        }
    }

    private func activate(_ peer: CompanionDevice) {
        Task { [weak self] in
            guard let self else { return }
            do {
                try await self.store.activateCompanion(id: peer.id)
                ToastPresenter.show("已切换活跃伴侣为 \(peer.name)", in: self)
            } catch {
                ToastPresenter.show("切换失败：\(error.localizedDescription)", in: self)
            }
        }
    }

    /// The active peer is unpaired (DELETE /api/v1/companion/pair); another saved one is forgotten.
    private func remove(_ peer: CompanionDevice) {
        Task { [weak self] in
            guard let self else { return }
            do {
                if peer.active {
                    try await self.store.unpairCompanion()
                } else {
                    try await self.store.removeSavedCompanion(id: peer.id)
                }
                ToastPresenter.show(peer.active ? "已取消与 \(peer.name) 的配对" : "已删除 \(peer.name)", in: self)
            } catch {
                ToastPresenter.show("操作失败：\(error.localizedDescription)", in: self)
            }
        }
    }
}

// MARK: - UITableViewDataSource & UITableViewDelegate

extension CompanionViewController: UITableViewDataSource, UITableViewDelegate {

    func numberOfSections(in tableView: UITableView) -> Int {
        Section.allCases.count
    }

    func tableView(_ tableView: UITableView, titleForHeaderInSection section: Int) -> String? {
        guard let sec = Section(rawValue: section) else { return nil }
        if sec == .discovered, discovered == nil { return nil }
        if sec == .savedPeers, store.companions.isEmpty { return nil }
        return sec.headerTitle
    }

    func tableView(_ tableView: UITableView, titleForFooterInSection section: Int) -> String? {
        guard let sec = Section(rawValue: section) else { return nil }
        switch sec {
        case .discovered where discovered?.isEmpty == true:
            return "没有发现伴侣。iOS 应用没有局域网多播权限时扫描会是空的：用「手动输入地址与配对码」，填桌面的 IP、端口 \(Self.defaultPort) 和 6 位配对码，同一局域网或 Tailscale 都能连上。"
        case .explanation:
            return "伴侣（桌面端或 Docker NAS 上的 MyDouyin）把多平台账号、观看历史和 MyTV 片源同步到本机，并为 TVBox 提供安卓源引擎。默认同步端口 \(Self.defaultPort)。"
        default:
            return nil
        }
    }

    func tableView(_ tableView: UITableView, numberOfRowsInSection section: Int) -> Int {
        guard let sec = Section(rawValue: section) else { return 0 }
        switch sec {
        case .activeStatus: return 1
        case .discovered: return discovered?.count ?? 0
        case .savedPeers: return store.companions.count
        case .addCompanion: return AddRow.allCases.count
        case .explanation: return 0
        }
    }

    func tableView(_ tableView: UITableView, cellForRowAt indexPath: IndexPath) -> UITableViewCell {
        guard let sec = Section(rawValue: indexPath.section) else { return UITableViewCell() }
        let accent = Theme.accent(for: store.activeMode)
        let inkOnAccent = Theme.accentOnFillInk(for: store.activeMode)

        switch sec {
        case .activeStatus:
            let cell = tableView.dequeueReusableCell(
                withIdentifier: CompanionActiveCardCell.reuseId,
                for: indexPath
            ) as! CompanionActiveCardCell
            cell.configure(
                peer: activeCompanion,
                accent: accent,
                inkOnAccent: inkOnAccent,
                isSyncing: isSyncing
            ) { [weak self] in
                self?.triggerSyncNow()
            }
            return cell

        case .discovered, .savedPeers:
            let peer = sec == .discovered ? discovered![indexPath.row] : store.companions[indexPath.row]
            let cell = tableView.dequeueReusableCell(
                withIdentifier: CompanionPeerCell.reuseId,
                for: indexPath
            ) as! CompanionPeerCell
            cell.configure(peer: peer, accent: accent)
            return cell

        case .addCompanion:
            guard let row = AddRow(rawValue: indexPath.row) else { return UITableViewCell() }
            let cell = tableView.dequeueReusableCell(
                withIdentifier: CompanionActionCell.reuseId,
                for: indexPath
            ) as! CompanionActionCell
            switch row {
            case .scanLAN:
                cell.configure(
                    symbol: "dot.radiowaves.left.and.right",
                    badgeColor: SettingsPalette.teal,
                    title: isScanning ? "正在扫描局域网伴侣…" : "扫描局域网伴侣",
                    subtitle: "UDP 广播发现同一网段的桌面与 NAS",
                    showsSpinner: isScanning,
                    showsDisclosure: false
                )
            case .scanQR:
                cell.configure(
                    symbol: "qrcode.viewfinder",
                    badgeColor: SettingsPalette.teal,
                    title: "扫码配对",
                    subtitle: "扫描电脑「客厅伴侣」里的配对二维码，也能从相册选截图",
                    showsSpinner: false,
                    showsDisclosure: true
                )
            case .manualPair:
                cell.configure(
                    symbol: "plus.square.on.square",
                    badgeColor: SettingsPalette.cobalt,
                    title: "手动输入地址与配对码",
                    subtitle: "支持跨网段 IP、Tailscale 与 Docker NAS",
                    showsSpinner: false,
                    showsDisclosure: true
                )
            }
            return cell

        case .explanation:
            return UITableViewCell()
        }
    }

    func tableView(_ tableView: UITableView, didSelectRowAt indexPath: IndexPath) {
        tableView.deselectRow(at: indexPath, animated: true)
        guard let sec = Section(rawValue: indexPath.section) else { return }

        switch sec {
        case .discovered:
            presentPairingAlert(prefill: discovered?[indexPath.row])

        case .savedPeers:
            let peer = store.companions[indexPath.row]
            if !peer.active {
                activate(peer)
            }

        case .addCompanion:
            guard let row = AddRow(rawValue: indexPath.row) else { return }
            switch row {
            case .scanLAN:
                triggerLANScan()
            case .scanQR:
                presentQRScanner()
            case .manualPair:
                presentPairingAlert()
            }

        case .activeStatus, .explanation:
            break
        }
    }

    func tableView(_ tableView: UITableView, trailingSwipeActionsConfigurationForRowAt indexPath: IndexPath) -> UISwipeActionsConfiguration? {
        guard Section(rawValue: indexPath.section) == .savedPeers, store.companions.indices.contains(indexPath.row) else { return nil }
        let peer = store.companions[indexPath.row]
        let action = UIContextualAction(style: .destructive, title: peer.active ? "取消配对" : "删除") { [weak self] _, _, done in
            self?.remove(peer)
            done(true)
        }
        return UISwipeActionsConfiguration(actions: [action])
    }
}

// MARK: - Companion Cells & Wrapping Chip Flow

@MainActor
private final class CompanionActiveCardCell: UITableViewCell {
    static let reuseId = "CompanionActiveCardCell"

    private let statusHalo = UIView()
    private let statusDot = UIView()
    private let nameLabel = UILabel()
    private let versionBadge = PillBadgeView()
    private let endpointLabel = UILabel()
    private let syncTimeLabel = UILabel()
    private let capabilityChips = CompanionChipFlowView()
    private let syncButton = UIButton(type: .system)

    private var onSyncTap: (() -> Void)?

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: false)

        statusHalo.layer.cornerRadius = 7
        statusHalo.translatesAutoresizingMaskIntoConstraints = false

        statusDot.layer.cornerRadius = 4
        statusDot.translatesAutoresizingMaskIntoConstraints = false
        statusHalo.addSubview(statusDot)

        nameLabel.font = .systemFont(ofSize: 17, weight: .semibold)
        nameLabel.textColor = Theme.textPrimary
        nameLabel.numberOfLines = 2
        nameLabel.translatesAutoresizingMaskIntoConstraints = false

        versionBadge.translatesAutoresizingMaskIntoConstraints = false
        versionBadge.setContentHuggingPriority(.required, for: .horizontal)
        versionBadge.setContentCompressionResistancePriority(.required, for: .horizontal)

        let headerRow = UIStackView(arrangedSubviews: [statusHalo, nameLabel, versionBadge])
        headerRow.axis = .horizontal
        headerRow.alignment = .center
        headerRow.spacing = 8
        headerRow.translatesAutoresizingMaskIntoConstraints = false

        endpointLabel.font = .monospacedSystemFont(ofSize: 13, weight: .medium)
        endpointLabel.textColor = Theme.textSecondary
        endpointLabel.translatesAutoresizingMaskIntoConstraints = false

        syncTimeLabel.font = Theme.Font.caption()
        syncTimeLabel.textColor = Theme.textTertiary
        syncTimeLabel.textAlignment = .right
        syncTimeLabel.translatesAutoresizingMaskIntoConstraints = false
        syncTimeLabel.setContentHuggingPriority(.required, for: .horizontal)

        let metaRow = UIStackView(arrangedSubviews: [endpointLabel, syncTimeLabel])
        metaRow.axis = .horizontal
        metaRow.alignment = .center
        metaRow.spacing = 8
        metaRow.translatesAutoresizingMaskIntoConstraints = false

        capabilityChips.translatesAutoresizingMaskIntoConstraints = false

        syncButton.translatesAutoresizingMaskIntoConstraints = false
        syncButton.addTarget(self, action: #selector(syncTapped), for: .touchUpInside)

        contentView.addSubview(headerRow)
        contentView.addSubview(metaRow)
        contentView.addSubview(capabilityChips)
        contentView.addSubview(syncButton)

        NSLayoutConstraint.activate([
            statusHalo.widthAnchor.constraint(equalToConstant: 14),
            statusHalo.heightAnchor.constraint(equalToConstant: 14),
            statusDot.centerXAnchor.constraint(equalTo: statusHalo.centerXAnchor),
            statusDot.centerYAnchor.constraint(equalTo: statusHalo.centerYAnchor),
            statusDot.widthAnchor.constraint(equalToConstant: 8),
            statusDot.heightAnchor.constraint(equalToConstant: 8),

            headerRow.topAnchor.constraint(equalTo: contentView.topAnchor, constant: Theme.Space.lg),
            headerRow.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            headerRow.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),

            metaRow.topAnchor.constraint(equalTo: headerRow.bottomAnchor, constant: 6),
            metaRow.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            metaRow.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),

            capabilityChips.topAnchor.constraint(equalTo: metaRow.bottomAnchor, constant: Theme.Space.md),
            capabilityChips.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            capabilityChips.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),

            syncButton.topAnchor.constraint(equalTo: capabilityChips.bottomAnchor, constant: Theme.Space.lg),
            syncButton.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            syncButton.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
            syncButton.heightAnchor.constraint(equalToConstant: 44),
            syncButton.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -Theme.Space.lg),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(
        peer: CompanionDevice?,
        accent: UIColor,
        inkOnAccent: UIColor,
        isSyncing: Bool,
        onSyncTap: @escaping () -> Void
    ) {
        self.onSyncTap = onSyncTap

        if let peer {
            let statusColor = peer.online ? Theme.positive : Theme.warning
            statusDot.backgroundColor = statusColor
            statusHalo.backgroundColor = statusColor.withAlphaComponent(0.20)
            nameLabel.text = peer.name
            versionBadge.isHidden = peer.version.isEmpty
            versionBadge.configure(text: peer.version, fill: Theme.surfaceElevated, ink: Theme.textSecondary)
            endpointLabel.text = "\(peer.host):\(peer.port)"
            syncTimeLabel.text = peer.lastSyncText
            capabilityChips.configure(chips: peer.capabilities)
        } else {
            statusDot.backgroundColor = Theme.warning
            statusHalo.backgroundColor = Theme.warning.withAlphaComponent(0.20)
            nameLabel.text = "未连接活跃伴侣"
            versionBadge.isHidden = true
            endpointLabel.text = "—"
            syncTimeLabel.text = "尚未同步"
            capabilityChips.configure(chips: [])
        }

        var config = UIButton.Configuration.filled()
        config.cornerStyle = .large
        config.baseBackgroundColor = accent
        config.baseForegroundColor = inkOnAccent
        config.title = isSyncing ? "正在加密同步…" : "立即同步"
        config.image = isSyncing ? nil : UIImage(
            systemName: "arrow.triangle.2.circlepath",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 13, weight: .semibold)
        )
        config.imagePadding = 6
        config.showsActivityIndicator = isSyncing
        config.titleTextAttributesTransformer = UIConfigurationTextAttributesTransformer { incoming in
            var out = incoming
            out.font = .systemFont(ofSize: 15, weight: .semibold)
            return out
        }
        syncButton.configuration = config
        syncButton.isEnabled = !isSyncing && peer != nil
    }

    @objc private func syncTapped() {
        onSyncTap?()
    }
}

/// Self-sizing wrapping chip strip for capability tags on narrow and wide widths alike.
@MainActor
private final class CompanionChipFlowView: UIView {
    private var chipLabels: [UILabel] = []
    private let horizontalSpacing: CGFloat = 6
    private let verticalSpacing: CGFloat = 6
    private var lastLayoutWidth: CGFloat = 0

    func configure(chips: [String]) {
        chipLabels.forEach { $0.removeFromSuperview() }
        chipLabels.removeAll()

        for text in chips {
            let label = InsetChipLabel()
            label.text = text
            label.font = Theme.Font.meta()
            label.textColor = Theme.textSecondary
            label.backgroundColor = Theme.surfaceElevated
            label.applyContinuousCorners(Theme.Radius.badge)
            label.clipsToBounds = true
            addSubview(label)
            chipLabels.append(label)
        }
        setNeedsLayout()
        invalidateIntrinsicContentSize()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        guard width > 0 else { return }

        var x: CGFloat = 0
        var y: CGFloat = 0
        var rowHeight: CGFloat = 0

        for label in chipLabels {
            let size = label.intrinsicContentSize
            let clampedWidth = min(size.width, width)
            if x > 0 && x + clampedWidth > width {
                x = 0
                y += rowHeight + verticalSpacing
                rowHeight = 0
            }
            label.frame = CGRect(x: x, y: y, width: clampedWidth, height: size.height)
            x += clampedWidth + horizontalSpacing
            rowHeight = max(rowHeight, size.height)
        }

        if abs(width - lastLayoutWidth) > 0.5 {
            lastLayoutWidth = width
            invalidateIntrinsicContentSize()
        }
    }

    override func sizeThatFits(_ size: CGSize) -> CGSize {
        let targetWidth = size.width > 0 ? size.width : (bounds.width > 0 ? bounds.width : 310)
        return CGSize(width: targetWidth, height: computedHeight(forWidth: targetWidth))
    }

    override var intrinsicContentSize: CGSize {
        let width = bounds.width > 0 ? bounds.width : 310
        return CGSize(width: UIView.noIntrinsicMetric, height: computedHeight(forWidth: width))
    }

    private func computedHeight(forWidth width: CGFloat) -> CGFloat {
        var x: CGFloat = 0
        var y: CGFloat = 0
        var rowHeight: CGFloat = 0

        for label in chipLabels {
            let size = label.intrinsicContentSize
            let clampedWidth = min(size.width, width)
            if x > 0 && x + clampedWidth > width {
                x = 0
                y += rowHeight + verticalSpacing
                rowHeight = 0
            }
            x += clampedWidth + horizontalSpacing
            rowHeight = max(rowHeight, size.height)
        }
        return chipLabels.isEmpty ? 0 : y + rowHeight
    }
}

@MainActor
private final class InsetChipLabel: UILabel {
    private let insets = UIEdgeInsets(top: 4, left: 8, bottom: 4, right: 8)

    override func drawText(in rect: CGRect) {
        super.drawText(in: rect.inset(by: insets))
    }

    override var intrinsicContentSize: CGSize {
        let base = super.intrinsicContentSize
        return CGSize(
            width: base.width + insets.left + insets.right,
            height: base.height + insets.top + insets.bottom
        )
    }
}

@MainActor
private final class CompanionPeerCell: UITableViewCell {
    static let reuseId = "CompanionPeerCell"

    private let badge = SettingsIconBadgeView()
    private let nameLabel = UILabel()
    private let statusDot = UIView()
    private let metaLabel = UILabel()

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: true)

        nameLabel.font = .systemFont(ofSize: 15, weight: .medium)
        nameLabel.textColor = Theme.textPrimary

        statusDot.layer.cornerRadius = 3
        statusDot.translatesAutoresizingMaskIntoConstraints = false

        metaLabel.font = Theme.Font.tabularMeta(size: 12, weight: .regular)
        metaLabel.textColor = Theme.textSecondary

        let metaRow = UIStackView(arrangedSubviews: [statusDot, metaLabel])
        metaRow.axis = .horizontal
        metaRow.alignment = .center
        metaRow.spacing = 6

        let stack = UIStackView(arrangedSubviews: [nameLabel, metaRow])
        stack.axis = .vertical
        stack.spacing = 3
        stack.translatesAutoresizingMaskIntoConstraints = false

        contentView.addSubview(badge)
        contentView.addSubview(stack)

        NSLayoutConstraint.activate([
            statusDot.widthAnchor.constraint(equalToConstant: 6),
            statusDot.heightAnchor.constraint(equalToConstant: 6),

            badge.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            badge.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            stack.leadingAnchor.constraint(equalTo: badge.trailingAnchor, constant: Theme.Space.md),
            stack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 11),
            stack.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -11),
            stack.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.md),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(peer: CompanionDevice, accent: UIColor) {
        let isNAS = peer.name.localizedCaseInsensitiveContains("nas") || peer.name.localizedCaseInsensitiveContains("docker")
        badge.configure(
            symbol: isNAS ? "externaldrive.connected.to.line.below.fill" : "desktopcomputer",
            color: isNAS ? SettingsPalette.indigo : SettingsPalette.cobalt
        )
        nameLabel.text = peer.name
        statusDot.backgroundColor = peer.online ? Theme.positive : Theme.warning
        metaLabel.text = "\(peer.host):\(peer.port) · \(peer.lastSyncText)"
        accessoryType = peer.active ? .checkmark : .none
        tintColor = accent
    }
}

@MainActor
private final class CompanionActionCell: UITableViewCell {
    static let reuseId = "CompanionActionCell"

    private let badge = SettingsIconBadgeView()
    private let titleLabel = UILabel()
    private let subtitleLabel = UILabel()
    private let spinner = UIActivityIndicatorView(style: .medium)

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: true)

        titleLabel.font = Theme.Font.body()
        titleLabel.textColor = Theme.textPrimary

        subtitleLabel.font = Theme.Font.meta()
        subtitleLabel.textColor = Theme.textSecondary

        let stack = UIStackView(arrangedSubviews: [titleLabel, subtitleLabel])
        stack.axis = .vertical
        stack.spacing = 2
        stack.translatesAutoresizingMaskIntoConstraints = false

        spinner.hidesWhenStopped = true
        spinner.translatesAutoresizingMaskIntoConstraints = false

        contentView.addSubview(badge)
        contentView.addSubview(stack)
        contentView.addSubview(spinner)

        NSLayoutConstraint.activate([
            badge.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            badge.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            stack.leadingAnchor.constraint(equalTo: badge.trailingAnchor, constant: Theme.Space.md),
            stack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 10),
            stack.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -10),
            stack.trailingAnchor.constraint(lessThanOrEqualTo: spinner.leadingAnchor, constant: -Theme.Space.sm),

            spinner.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
            spinner.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(
        symbol: String,
        badgeColor: UIColor,
        title: String,
        subtitle: String,
        showsSpinner: Bool,
        showsDisclosure: Bool
    ) {
        badge.configure(symbol: symbol, color: badgeColor)
        titleLabel.text = title
        subtitleLabel.text = subtitle
        if showsSpinner {
            spinner.startAnimating()
            accessoryType = .none
        } else {
            spinner.stopAnimating()
            accessoryType = showsDisclosure ? .disclosureIndicator : .none
        }
    }
}
