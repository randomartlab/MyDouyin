import UIKit

/// 设置 → 插件市场: the core's market (GET /api/v1/plugins/market) with install, update, open and
/// uninstall. Every installed plugin opens on its own mode page.
@MainActor
final class PluginMarketViewController: UIViewController {

    private enum Content {
        case loading
        case failed(String)
        case loaded([PluginMarketEntry])
    }

    private let store: AppStore
    private let router: AppRouting
    private let tableView = UITableView(frame: .zero, style: .insetGrouped)
    private var content: Content = .loading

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
        title = "插件市场"
        navigationItem.largeTitleDisplayMode = .never
        view.backgroundColor = Theme.canvas

        tableView.backgroundColor = Theme.canvas
        tableView.dataSource = self
        tableView.delegate = self
        tableView.register(PluginMarketCell.self, forCellReuseIdentifier: PluginMarketCell.reuseId)
        tableView.register(UITableViewCell.self, forCellReuseIdentifier: "status")
        tableView.refreshControl = UIRefreshControl()
        tableView.refreshControl?.addTarget(self, action: #selector(handleRefresh), for: .valueChanged)
        tableView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(tableView)
        NSLayoutConstraint.activate([
            tableView.topAnchor.constraint(equalTo: view.topAnchor),
            tableView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            tableView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            tableView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
        reload()
    }

    private var entries: [PluginMarketEntry] {
        if case .loaded(let entries) = content { return entries }
        return []
    }

    private func reload() {
        Task { [weak self] in
            guard let self else { return }
            do {
                self.content = .loaded(try await self.store.pluginMarket())
            } catch {
                self.content = .failed(error.localizedDescription)
            }
            self.tableView.refreshControl?.endRefreshing()
            self.tableView.reloadData()
        }
    }

    @objc private func handleRefresh() {
        reload()
    }

    private func setState(_ state: PluginInstallState, for id: String) {
        guard case .loaded(var list) = content, let index = list.firstIndex(where: { $0.id == id }) else { return }
        list[index].state = state
        content = .loaded(list)
        tableView.reloadRows(at: [IndexPath(row: index, section: 0)], with: .none)
    }

    private func install(_ entry: PluginMarketEntry) {
        let previous = entry.state
        setState(.installing, for: entry.id)
        Task { [weak self] in
            guard let self else { return }
            do {
                try await self.store.installPlugin(id: entry.id)
                let verb = if case .updateAvailable = previous { "已更新" } else { "已安装" }
                ToastPresenter.show("\(verb)「\(entry.label)」，可在模式切换面板打开", in: self)
                self.reload()
            } catch {
                self.setState(previous, for: entry.id)
                ToastPresenter.show("安装失败：\(error.localizedDescription)", in: self)
            }
        }
    }

    private func confirmUninstall(_ entry: PluginMarketEntry) {
        let alert = UIAlertController(
            title: "卸载「\(entry.label)」？",
            message: "它的模式会从切换面板消失，可以随时从插件市场重新安装。",
            preferredStyle: .alert
        )
        alert.addAction(UIAlertAction(title: "取消", style: .cancel))
        alert.addAction(UIAlertAction(title: "卸载", style: .destructive) { [weak self] _ in
            self?.uninstall(entry)
        })
        present(alert, animated: true)
    }

    /// Leaves settings for the plugin's mode page on 发现.
    private func open(_ entry: PluginMarketEntry) {
        guard store.openPluginMode(entry.mode) else {
            ToastPresenter.show("「\(entry.label)」还在加载，请稍后再试", in: self)
            return
        }
        navigationController?.popToRootViewController(animated: false)
        router.switchToTab(.discover)
    }

    private func uninstall(_ entry: PluginMarketEntry) {
        Task { [weak self] in
            guard let self else { return }
            do {
                try await self.store.uninstallPlugin(id: entry.id)
                ToastPresenter.show("已卸载「\(entry.label)」", in: self)
            } catch {
                ToastPresenter.show("卸载失败：\(error.localizedDescription)", in: self)
            }
            self.reload()
        }
    }
}

extension PluginMarketViewController: UITableViewDataSource, UITableViewDelegate {
    func numberOfSections(in tableView: UITableView) -> Int { 1 }

    func tableView(_ tableView: UITableView, numberOfRowsInSection section: Int) -> Int {
        if case .loaded(let entries) = content { return entries.count }
        return 1
    }

    func tableView(_ tableView: UITableView, titleForFooterInSection section: Int) -> String? {
        "插件在内核里运行，安装后出现在模式切换面板对应的分组里，点「打开」直达它的页面；左滑可卸载。声明 AI 找片的插件（如懂片帝）在搜索页可选「AI 找片」。"
    }

    func tableView(_ tableView: UITableView, cellForRowAt indexPath: IndexPath) -> UITableViewCell {
        switch content {
        case .loading, .failed:
            let cell = tableView.dequeueReusableCell(withIdentifier: "status", for: indexPath)
            var config = cell.defaultContentConfiguration()
            if case .failed(let message) = content {
                config.text = "插件市场加载失败"
                config.secondaryText = message
            } else {
                config.text = "正在加载插件市场…"
            }
            config.textProperties.color = Theme.textSecondary
            cell.contentConfiguration = config
            applyNativeSettingsCellChrome(cell, selectable: false)
            return cell
        case .loaded(let entries):
            let cell = tableView.dequeueReusableCell(withIdentifier: PluginMarketCell.reuseId, for: indexPath) as! PluginMarketCell
            let entry = entries[indexPath.row]
            cell.configure(entry) { [weak self] in
                guard let self else { return }
                switch entry.state {
                case .notInstalled, .updateAvailable: self.install(entry)
                case .installed: self.open(entry)
                case .installing: break
                }
            }
            return cell
        }
    }

    func tableView(_ tableView: UITableView, didSelectRowAt indexPath: IndexPath) {
        tableView.deselectRow(at: indexPath, animated: true)
        guard entries.indices.contains(indexPath.row) else { return }
        let entry = entries[indexPath.row]
        if entry.isInstalled { open(entry) }
    }

    func tableView(
        _ tableView: UITableView,
        trailingSwipeActionsConfigurationForRowAt indexPath: IndexPath
    ) -> UISwipeActionsConfiguration? {
        guard entries.indices.contains(indexPath.row) else { return nil }
        let entry = entries[indexPath.row]
        switch entry.state {
        case .installed, .updateAvailable:
            let action = UIContextualAction(style: .destructive, title: "卸载") { [weak self] _, _, done in
                self?.confirmUninstall(entry)
                done(true)
            }
            return UISwipeActionsConfiguration(actions: [action])
        case .notInstalled, .installing:
            return nil
        }
    }
}

@MainActor
final class PluginMarketCell: UITableViewCell {
    static let reuseId = "PluginMarketCell"

    private let iconView = UIImageView()
    private let titleLabel = UILabel()
    private let statusLabel = UILabel()
    private let summaryLabel = UILabel()
    private let metaLabel = UILabel()
    private let actionButton = UIButton(type: .system)
    private let spinner = UIActivityIndicatorView(style: .medium)
    private var onAction: (() -> Void)?

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: false)

        iconView.contentMode = .scaleAspectFit
        iconView.applyContinuousCorners(9)
        iconView.clipsToBounds = true

        titleLabel.font = Theme.Font.cardTitle()
        titleLabel.textColor = Theme.textPrimary
        statusLabel.font = Theme.Font.badge()
        summaryLabel.font = Theme.Font.caption()
        summaryLabel.textColor = Theme.textSecondary
        summaryLabel.numberOfLines = 2
        metaLabel.font = Theme.Font.meta()
        metaLabel.textColor = Theme.textTertiary
        metaLabel.numberOfLines = 2

        var buttonConfig = UIButton.Configuration.filled()
        buttonConfig.cornerStyle = .capsule
        buttonConfig.buttonSize = .small
        actionButton.configuration = buttonConfig
        actionButton.addTarget(self, action: #selector(didTapAction), for: .touchUpInside)
        actionButton.setContentCompressionResistancePriority(.required, for: .horizontal)
        actionButton.setContentHuggingPriority(.required, for: .horizontal)
        spinner.hidesWhenStopped = true

        let text = UIStackView(arrangedSubviews: [titleLabel, statusLabel, summaryLabel, metaLabel])
        text.axis = .vertical
        text.spacing = 3
        text.alignment = .leading
        let trailing = UIStackView(arrangedSubviews: [actionButton, spinner])
        trailing.axis = .vertical
        trailing.alignment = .center
        let row = UIStackView(arrangedSubviews: [iconView, text, trailing])
        row.spacing = Theme.Space.md
        row.alignment = .center
        row.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(row)

        NSLayoutConstraint.activate([
            iconView.widthAnchor.constraint(equalToConstant: 40),
            iconView.heightAnchor.constraint(equalToConstant: 40),
            row.topAnchor.constraint(equalTo: contentView.topAnchor, constant: Theme.Space.md),
            row.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -Theme.Space.md),
            row.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            row.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(_ entry: PluginMarketEntry, onAction: @escaping () -> Void) {
        self.onAction = onAction
        let accent = UIColor(coreHex: entry.accentHex) ?? Theme.accent(for: entry.mode)
        ModeIcon.apply(entry, to: iconView)
        selectionStyle = entry.isInstalled ? .default : .none
        titleLabel.text = entry.official ? "\(entry.label) · 官方" : entry.label
        summaryLabel.text = entry.summary
        summaryLabel.isHidden = entry.summary.isEmpty

        metaLabel.text = Self.metaText(for: entry)

        let status: (String, UIColor)
        let actionTitle: String?
        switch entry.state {
        case .notInstalled:
            status = ("v\(entry.version)", Theme.textTertiary)
            actionTitle = "安装"
        case .installed(let version):
            status = ("已安装 v\(version)", Theme.textSecondary)
            actionTitle = "打开"
        case .updateAvailable(let installed, let latest):
            status = ("可更新 v\(installed) → v\(latest)", accent)
            actionTitle = "更新"
        case .installing:
            status = ("安装中…", accent)
            actionTitle = nil
        }
        statusLabel.text = status.0
        statusLabel.textColor = status.1

        if let actionTitle {
            spinner.stopAnimating()
            actionButton.isHidden = false
            var config = actionButton.configuration ?? .filled()
            config.title = actionTitle
            if case .installed = entry.state {
                config.baseBackgroundColor = Theme.surfaceElevated
                config.baseForegroundColor = accent
            } else {
                config.baseBackgroundColor = accent
                config.baseForegroundColor = .white
            }
            actionButton.configuration = config
        } else {
            actionButton.isHidden = true
            spinner.startAnimating()
        }
    }

    /// The author, then what the plugin does: the market's capability chips in display order.
    static func metaText(for entry: PluginMarketEntry) -> String {
        ([entry.author].filter { !$0.isEmpty } + PluginCapability.marketLabels(entry.capabilities)).joined(separator: " · ")
    }

    @objc private func didTapAction() {
        onAction?()
    }
}
