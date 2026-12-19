import UIKit

// MARK: - 1. Danmaku & Bilingual Subtitle Settings

@MainActor
final class DanmakuSubtitleSettingsViewController: UIViewController {

    private let store: AppStore
    private let previewContainer = UIView()
    private let cinemaPreview = DanmakuCinemaPreviewView()
    private let tableView = UITableView(frame: .zero, style: .insetGrouped)
    private var isUpdatingSlider = false

    private enum Section: Int, CaseIterable {
        case danmaku
        case subtitle

        var title: String {
            switch self {
            case .danmaku: return "弹幕"
            case .subtitle: return "字幕"
            }
        }
    }

    private enum DanmakuRow: Int, CaseIterable {
        case enabled
        case density
        case fontScale
        case opacity
        case area
    }

    private enum SubtitleRow: Int, CaseIterable {
        case enabled
        case bilingual
        case fontScale
    }

    init(store: AppStore) {
        self.store = store
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        title = "弹幕与双语字幕"
        navigationItem.largeTitleDisplayMode = .never
        view.backgroundColor = Theme.canvas

        setupLayout()
        cinemaPreview.apply(settings: store.settings)

        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleSettingsDidChange),
            name: .myDouyinSettingsDidChange,
            object: store
        )
    }

    private func setupLayout() {
        previewContainer.backgroundColor = Theme.canvas
        previewContainer.translatesAutoresizingMaskIntoConstraints = false

        cinemaPreview.translatesAutoresizingMaskIntoConstraints = false
        previewContainer.addSubview(cinemaPreview)

        tableView.translatesAutoresizingMaskIntoConstraints = false
        tableView.backgroundColor = Theme.canvas
        tableView.separatorColor = Theme.hairline
        tableView.rowHeight = UITableView.automaticDimension
        tableView.estimatedRowHeight = 56
        tableView.cellLayoutMarginsFollowReadableWidth = true
        tableView.dataSource = self
        tableView.delegate = self

        tableView.register(SettingsSwitchCell.self, forCellReuseIdentifier: SettingsSwitchCell.reuseId)
        tableView.register(SettingsSliderCell.self, forCellReuseIdentifier: SettingsSliderCell.reuseId)
        tableView.register(SettingsValueCell.self, forCellReuseIdentifier: SettingsValueCell.reuseId)

        view.addSubview(previewContainer)
        view.addSubview(tableView)

        let previewMaxWidth = cinemaPreview.widthAnchor.constraint(lessThanOrEqualToConstant: 640)
        let previewLeading = cinemaPreview.leadingAnchor.constraint(equalTo: previewContainer.leadingAnchor, constant: Theme.Space.lg)
        previewLeading.priority = .defaultHigh
        let previewTrailing = cinemaPreview.trailingAnchor.constraint(equalTo: previewContainer.trailingAnchor, constant: -Theme.Space.lg)
        previewTrailing.priority = .defaultHigh

        NSLayoutConstraint.activate([
            previewContainer.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor),
            previewContainer.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            previewContainer.trailingAnchor.constraint(equalTo: view.trailingAnchor),

            cinemaPreview.topAnchor.constraint(equalTo: previewContainer.topAnchor, constant: Theme.Space.sm),
            cinemaPreview.bottomAnchor.constraint(equalTo: previewContainer.bottomAnchor, constant: -Theme.Space.sm),
            cinemaPreview.centerXAnchor.constraint(equalTo: previewContainer.centerXAnchor),
            cinemaPreview.heightAnchor.constraint(equalToConstant: 164),
            previewLeading,
            previewTrailing,
            previewMaxWidth,

            tableView.topAnchor.constraint(equalTo: previewContainer.bottomAnchor),
            tableView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            tableView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            tableView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
    }

    @objc private func handleSettingsDidChange() {
        cinemaPreview.apply(settings: store.settings)
        guard !isUpdatingSlider else { return }
        tableView.reloadData()
    }

    private func areaLabel(for area: Float) -> String {
        if area <= 0.28 { return "顶部 25%" }
        if area <= 0.40 { return "顶部 35%" }
        if area <= 0.65 { return "顶部 50%" }
        return "全屏"
    }

    private func presentAreaPicker(from indexPath: IndexPath) {
        let options: [(title: String, value: Float)] = [
            ("顶部 25%", 0.25),
            ("顶部 35%", 0.35),
            ("顶部 50%", 0.50),
            ("全屏", 1.0),
        ]
        let sheet = UIAlertController(
            title: "弹幕显示区域",
            message: "限制弹幕占据画面的纵向范围，避免遮挡字幕",
            preferredStyle: .actionSheet
        )
        for option in options {
            let isSelected = abs(store.settings.danmakuArea - option.value) < 0.04
            let title = isSelected ? "\(option.title) ✓" : option.title
            sheet.addAction(UIAlertAction(title: title, style: .default) { [weak self] _ in
                self?.store.settings.danmakuArea = option.value
            })
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        if let popover = sheet.popoverPresentationController {
            if let cell = tableView.cellForRow(at: indexPath) {
                popover.sourceView = cell
                popover.sourceRect = cell.bounds
            } else {
                popover.sourceView = view
                popover.sourceRect = CGRect(x: view.bounds.midX, y: view.bounds.midY, width: 1, height: 1)
            }
        }
        present(sheet, animated: true)
    }
}

extension DanmakuSubtitleSettingsViewController: UITableViewDataSource, UITableViewDelegate {

    func numberOfSections(in tableView: UITableView) -> Int {
        Section.allCases.count
    }

    func tableView(_ tableView: UITableView, titleForHeaderInSection section: Int) -> String? {
        Section(rawValue: section)?.title
    }

    func tableView(_ tableView: UITableView, numberOfRowsInSection section: Int) -> Int {
        guard let sec = Section(rawValue: section) else { return 0 }
        switch sec {
        case .danmaku: return DanmakuRow.allCases.count
        case .subtitle: return SubtitleRow.allCases.count
        }
    }

    func tableView(_ tableView: UITableView, cellForRowAt indexPath: IndexPath) -> UITableViewCell {
        guard let section = Section(rawValue: indexPath.section) else { return UITableViewCell() }
        let s = store.settings
        let accent = Theme.accent(for: store.activeMode)

        switch section {
        case .danmaku:
            guard let row = DanmakuRow(rawValue: indexPath.row) else { return UITableViewCell() }
            switch row {
            case .enabled:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSwitchCell.reuseId, for: indexPath) as! SettingsSwitchCell
                cell.configure(
                    symbol: "text.bubble.fill",
                    badgeColor: SettingsPalette.rose,
                    title: "开启弹幕",
                    subtitle: "B 站、人人与懂片帝播放时默认叠加弹幕",
                    isOn: s.danmakuEnabled
                ) { [weak self] isOn in
                    guard let self else { return }
                    self.isUpdatingSlider = true
                    self.store.settings.danmakuEnabled = isOn
                    self.isUpdatingSlider = false
                    let dependent = [
                        IndexPath(row: DanmakuRow.density.rawValue, section: Section.danmaku.rawValue),
                        IndexPath(row: DanmakuRow.fontScale.rawValue, section: Section.danmaku.rawValue),
                        IndexPath(row: DanmakuRow.opacity.rawValue, section: Section.danmaku.rawValue),
                        IndexPath(row: DanmakuRow.area.rawValue, section: Section.danmaku.rawValue),
                    ]
                    self.tableView.reloadRows(at: dependent, with: .none)
                }
                return cell

            case .density:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSliderCell.reuseId, for: indexPath) as! SettingsSliderCell
                cell.configure(
                    symbol: "line.3.horizontal.decrease",
                    badgeColor: SettingsPalette.cobalt,
                    title: "弹幕密度",
                    value: s.danmakuDensity,
                    range: 0.3...1.0,
                    accent: accent,
                    isEnabled: s.danmakuEnabled,
                    formatValue: { "\(Int(round($0 * 100)))%" }
                ) { [weak self] val in
                    guard let self else { return }
                    self.isUpdatingSlider = true
                    self.store.settings.danmakuDensity = val
                    self.isUpdatingSlider = false
                }
                return cell

            case .fontScale:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSliderCell.reuseId, for: indexPath) as! SettingsSliderCell
                cell.configure(
                    symbol: "textformat.size",
                    badgeColor: SettingsPalette.indigo,
                    title: "弹幕字号",
                    value: s.danmakuFontScale,
                    range: 0.75...1.45,
                    accent: accent,
                    isEnabled: s.danmakuEnabled,
                    formatValue: { "\(Int(round($0 * 100)))%" }
                ) { [weak self] val in
                    guard let self else { return }
                    self.isUpdatingSlider = true
                    self.store.settings.danmakuFontScale = val
                    self.isUpdatingSlider = false
                }
                return cell

            case .opacity:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSliderCell.reuseId, for: indexPath) as! SettingsSliderCell
                cell.configure(
                    symbol: "circle.dotted.circle",
                    badgeColor: SettingsPalette.teal,
                    title: "不透明度",
                    value: s.danmakuOpacity,
                    range: 0.25...1.0,
                    accent: accent,
                    isEnabled: s.danmakuEnabled,
                    formatValue: { "\(Int(round($0 * 100)))%" }
                ) { [weak self] val in
                    guard let self else { return }
                    self.isUpdatingSlider = true
                    self.store.settings.danmakuOpacity = val
                    self.isUpdatingSlider = false
                }
                return cell

            case .area:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsValueCell.reuseId, for: indexPath) as! SettingsValueCell
                cell.configure(
                    symbol: "rectangle.topthird.inset.filled",
                    badgeColor: SettingsPalette.violet,
                    title: "显示区域",
                    value: areaLabel(for: s.danmakuArea),
                    showsDisclosure: true,
                    tabularValue: true,
                    isDimmed: !s.danmakuEnabled
                )
                return cell
            }

        case .subtitle:
            guard let row = SubtitleRow(rawValue: indexPath.row) else { return UITableViewCell() }
            switch row {
            case .enabled:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSwitchCell.reuseId, for: indexPath) as! SettingsSwitchCell
                cell.configure(
                    symbol: "captions.bubble.fill",
                    badgeColor: SettingsPalette.emerald,
                    title: "开启字幕",
                    subtitle: nil,
                    isOn: s.subtitlesEnabled
                ) { [weak self] isOn in
                    guard let self else { return }
                    self.isUpdatingSlider = true
                    self.store.settings.subtitlesEnabled = isOn
                    self.isUpdatingSlider = false
                    let dependent = [
                        IndexPath(row: SubtitleRow.bilingual.rawValue, section: Section.subtitle.rawValue),
                        IndexPath(row: SubtitleRow.fontScale.rawValue, section: Section.subtitle.rawValue),
                    ]
                    self.tableView.reloadRows(at: dependent, with: .none)
                }
                return cell

            case .bilingual:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSwitchCell.reuseId, for: indexPath) as! SettingsSwitchCell
                cell.configure(
                    symbol: "character.bubble.fill",
                    badgeColor: SettingsPalette.amber,
                    title: "中英双语字幕",
                    subtitle: "YouTube 与 TikTok 自动双行对照",
                    isOn: s.subtitlesBilingual,
                    isEnabled: s.subtitlesEnabled
                ) { [weak self] isOn in
                    guard let self else { return }
                    self.isUpdatingSlider = true
                    self.store.settings.subtitlesBilingual = isOn
                    self.isUpdatingSlider = false
                }
                return cell

            case .fontScale:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSliderCell.reuseId, for: indexPath) as! SettingsSliderCell
                cell.configure(
                    symbol: "textformat.size.larger",
                    badgeColor: SettingsPalette.cobalt,
                    title: "字幕字号",
                    value: s.subtitleFontScale,
                    range: 0.75...1.45,
                    accent: accent,
                    isEnabled: s.subtitlesEnabled,
                    formatValue: { "\(Int(round($0 * 100)))%" }
                ) { [weak self] val in
                    guard let self else { return }
                    self.isUpdatingSlider = true
                    self.store.settings.subtitleFontScale = val
                    self.isUpdatingSlider = false
                }
                return cell
            }
        }
    }

    func tableView(_ tableView: UITableView, didSelectRowAt indexPath: IndexPath) {
        tableView.deselectRow(at: indexPath, animated: true)
        if indexPath.section == Section.danmaku.rawValue,
           indexPath.row == DanmakuRow.area.rawValue,
           store.settings.danmakuEnabled {
            presentAreaPicker(from: indexPath)
        }
    }
}

/// Live dark cinema stage preview reflecting danmaku density/size/opacity/area and bilingual subtitle settings.
@MainActor
private final class DanmakuCinemaPreviewView: UIView {
    private let backdropLayer = CAGradientLayer()
    private let areaGuideView = UIView()
    private let areaBadge = PillBadgeView()
    private let danmakuStack = UIStackView()
    private var danmakuRows: [UILabel] = []

    private let subtitleContainer = UIView()
    private let enSubtitleLabel = UILabel()
    private let zhSubtitleLabel = UILabel()
    private let offHintLabel = UILabel()

    private var areaHeightConstraint: NSLayoutConstraint?

    private let sampleDanmaku: [(text: String, alignment: NSTextAlignment, tint: UIColor)] = [
        ("原生硬解开 4K 真的丝滑，完全不掉帧", .left, .white),
        ("       前方高能名场面！弹幕护体       ", .center, UIColor(hex: 0x7DD3FC)),
        ("这个转场构图太高级了", .right, .white),
        ("黑洞暗色模式配字幕太舒服了", .left, UIColor(hex: 0xFDE68A)),
        ("已一键三连，下期继续！", .right, .white),
    ]

    override init(frame: CGRect) {
        super.init(frame: frame)
        applyContinuousCorners(Theme.Radius.card)
        clipsToBounds = true
        layer.borderWidth = 1.0 / UIScreen.main.scale

        backdropLayer.colors = [
            UIColor(hex: 0x0B0F1A).cgColor,
            UIColor(hex: 0x131B2E).cgColor,
            UIColor(hex: 0x06070B).cgColor,
        ]
        backdropLayer.startPoint = CGPoint(x: 0.1, y: 0.0)
        backdropLayer.endPoint = CGPoint(x: 0.9, y: 1.0)
        layer.addSublayer(backdropLayer)

        areaGuideView.backgroundColor = UIColor(white: 1.0, alpha: 0.04)
        areaGuideView.layer.borderColor = UIColor(white: 1.0, alpha: 0.14).cgColor
        areaGuideView.layer.borderWidth = 1.0 / UIScreen.main.scale
        areaGuideView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(areaGuideView)

        areaBadge.translatesAutoresizingMaskIntoConstraints = false
        addSubview(areaBadge)

        danmakuStack.axis = .vertical
        danmakuStack.distribution = .equalSpacing
        danmakuStack.spacing = 4
        danmakuStack.translatesAutoresizingMaskIntoConstraints = false
        addSubview(danmakuStack)

        for item in sampleDanmaku {
            let label = UILabel()
            label.text = item.text
            label.textAlignment = item.alignment
            label.textColor = item.tint
            label.layer.shadowColor = UIColor.black.cgColor
            label.layer.shadowOpacity = 0.85
            label.layer.shadowRadius = 2
            label.layer.shadowOffset = CGSize(width: 0, height: 1)
            danmakuRows.append(label)
            danmakuStack.addArrangedSubview(label)
        }

        offHintLabel.text = "实时预览 · 弹幕与字幕已关闭"
        offHintLabel.font = Theme.Font.caption()
        offHintLabel.textColor = UIColor(white: 1.0, alpha: 0.45)
        offHintLabel.textAlignment = .center
        offHintLabel.isHidden = true
        offHintLabel.translatesAutoresizingMaskIntoConstraints = false
        addSubview(offHintLabel)

        subtitleContainer.backgroundColor = UIColor(white: 0.0, alpha: 0.56)
        subtitleContainer.applyContinuousCorners(8)
        subtitleContainer.translatesAutoresizingMaskIntoConstraints = false
        addSubview(subtitleContainer)

        enSubtitleLabel.text = "Hardware media engine keeps 4K playback effortless."
        enSubtitleLabel.textColor = UIColor(white: 0.86, alpha: 0.92)
        enSubtitleLabel.textAlignment = .center
        enSubtitleLabel.numberOfLines = 1
        enSubtitleLabel.adjustsFontSizeToFitWidth = true
        enSubtitleLabel.minimumScaleFactor = 0.72

        zhSubtitleLabel.text = "原生硬件解码让 4K 播放保持极低功耗与丝滑帧率"
        zhSubtitleLabel.textColor = .white
        zhSubtitleLabel.textAlignment = .center
        zhSubtitleLabel.numberOfLines = 1
        zhSubtitleLabel.adjustsFontSizeToFitWidth = true
        zhSubtitleLabel.minimumScaleFactor = 0.72

        let subtitleStack = UIStackView(arrangedSubviews: [enSubtitleLabel, zhSubtitleLabel])
        subtitleStack.axis = .vertical
        subtitleStack.spacing = 2
        subtitleStack.translatesAutoresizingMaskIntoConstraints = false
        subtitleContainer.addSubview(subtitleStack)

        areaHeightConstraint = areaGuideView.heightAnchor.constraint(equalTo: heightAnchor, multiplier: 0.35)

        NSLayoutConstraint.activate([
            areaGuideView.topAnchor.constraint(equalTo: topAnchor),
            areaGuideView.leadingAnchor.constraint(equalTo: leadingAnchor),
            areaGuideView.trailingAnchor.constraint(equalTo: trailingAnchor),
            areaHeightConstraint!,

            areaBadge.topAnchor.constraint(equalTo: topAnchor, constant: Theme.Space.sm),
            areaBadge.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -Theme.Space.sm),

            danmakuStack.topAnchor.constraint(equalTo: topAnchor, constant: 10),
            danmakuStack.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 12),
            danmakuStack.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -12),
            danmakuStack.bottomAnchor.constraint(lessThanOrEqualTo: areaGuideView.bottomAnchor, constant: -6),

            offHintLabel.centerXAnchor.constraint(equalTo: centerXAnchor),
            offHintLabel.centerYAnchor.constraint(equalTo: centerYAnchor),

            subtitleContainer.centerXAnchor.constraint(equalTo: centerXAnchor),
            subtitleContainer.leadingAnchor.constraint(greaterThanOrEqualTo: leadingAnchor, constant: 12),
            subtitleContainer.trailingAnchor.constraint(lessThanOrEqualTo: trailingAnchor, constant: -12),
            subtitleContainer.bottomAnchor.constraint(equalTo: bottomAnchor, constant: -10),

            subtitleStack.topAnchor.constraint(equalTo: subtitleContainer.topAnchor, constant: 5),
            subtitleStack.bottomAnchor.constraint(equalTo: subtitleContainer.bottomAnchor, constant: -5),
            subtitleStack.leadingAnchor.constraint(equalTo: subtitleContainer.leadingAnchor, constant: 10),
            subtitleStack.trailingAnchor.constraint(equalTo: subtitleContainer.trailingAnchor, constant: -10),
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: DanmakuCinemaPreviewView, _) in
            self.updateBorder()
        }
        updateBorder()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        backdropLayer.frame = bounds
    }

    private func updateBorder() {
        layer.borderColor = Theme.hairlineStrong.resolvedColor(with: traitCollection).cgColor
    }

    func apply(settings: AppSettings) {
        let clampedArea = CGFloat(min(max(settings.danmakuArea, 0.25), 1.0))
        areaHeightConstraint?.isActive = false
        areaHeightConstraint = areaGuideView.heightAnchor.constraint(equalTo: heightAnchor, multiplier: clampedArea)
        areaHeightConstraint?.isActive = true

        areaGuideView.isHidden = !settings.danmakuEnabled
        danmakuStack.isHidden = !settings.danmakuEnabled

        let visibleTracks: Int
        switch settings.danmakuArea {
        case ..<0.30: visibleTracks = 2
        case ..<0.45: visibleTracks = 3
        case ..<0.75: visibleTracks = 4
        default: visibleTracks = 5
        }
        let densityTarget = max(1, Int(round(Float(visibleTracks) * settings.danmakuDensity)))
        let danmakuFontSize = CGFloat(12.5 * settings.danmakuFontScale)

        for (index, label) in danmakuRows.enumerated() {
            label.isHidden = index >= densityTarget
            label.font = .systemFont(ofSize: danmakuFontSize, weight: .medium)
            label.alpha = CGFloat(settings.danmakuOpacity)
        }

        let badgeText = settings.danmakuEnabled
            ? "预览 · 弹幕 \(Int(round(settings.danmakuArea * 100)))%"
            : "预览 · 影院画幅"
        areaBadge.configure(text: badgeText, fill: UIColor(white: 0.0, alpha: 0.52), ink: UIColor(white: 1.0, alpha: 0.85))

        subtitleContainer.isHidden = !settings.subtitlesEnabled
        enSubtitleLabel.isHidden = !settings.subtitlesBilingual
        enSubtitleLabel.font = .systemFont(ofSize: CGFloat(11 * settings.subtitleFontScale), weight: .regular)
        zhSubtitleLabel.font = .systemFont(ofSize: CGFloat(13 * settings.subtitleFontScale), weight: .semibold)

        offHintLabel.isHidden = settings.danmakuEnabled || settings.subtitlesEnabled
    }
}

@MainActor
private final class SettingsSliderCell: UITableViewCell {
    static let reuseId = "SettingsSliderCell"

    private let badge = SettingsIconBadgeView()
    private let titleLabel = UILabel()
    private let valueLabel = UILabel()
    private let slider = UISlider()
    private var formatter: ((Float) -> String)?
    private var onChange: ((Float) -> Void)?

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: false)

        titleLabel.font = Theme.Font.body()
        titleLabel.textColor = Theme.textPrimary
        titleLabel.translatesAutoresizingMaskIntoConstraints = false

        valueLabel.font = Theme.Font.tabularMeta(size: 13.5, weight: .medium)
        valueLabel.textColor = Theme.textSecondary
        valueLabel.textAlignment = .right
        valueLabel.translatesAutoresizingMaskIntoConstraints = false

        slider.translatesAutoresizingMaskIntoConstraints = false
        slider.addTarget(self, action: #selector(sliderChanged), for: .valueChanged)

        contentView.addSubview(badge)
        contentView.addSubview(titleLabel)
        contentView.addSubview(valueLabel)
        contentView.addSubview(slider)

        NSLayoutConstraint.activate([
            badge.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            badge.topAnchor.constraint(equalTo: contentView.topAnchor, constant: Theme.Space.md),

            titleLabel.leadingAnchor.constraint(equalTo: badge.trailingAnchor, constant: Theme.Space.md),
            titleLabel.centerYAnchor.constraint(equalTo: badge.centerYAnchor),

            valueLabel.leadingAnchor.constraint(greaterThanOrEqualTo: titleLabel.trailingAnchor, constant: Theme.Space.sm),
            valueLabel.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
            valueLabel.centerYAnchor.constraint(equalTo: badge.centerYAnchor),

            slider.topAnchor.constraint(equalTo: badge.bottomAnchor, constant: Theme.Space.sm),
            slider.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            slider.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
            slider.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -Theme.Space.md),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(
        symbol: String,
        badgeColor: UIColor,
        title: String,
        value: Float,
        range: ClosedRange<Float>,
        accent: UIColor,
        isEnabled: Bool,
        formatValue: @escaping (Float) -> String,
        onChange: @escaping (Float) -> Void
    ) {
        badge.configure(symbol: symbol, color: badgeColor)
        titleLabel.text = title
        slider.minimumValue = range.lowerBound
        slider.maximumValue = range.upperBound
        slider.value = min(max(value, range.lowerBound), range.upperBound)
        slider.minimumTrackTintColor = accent
        slider.isEnabled = isEnabled
        formatter = formatValue
        self.onChange = onChange
        valueLabel.text = formatValue(slider.value)
        contentView.alpha = isEnabled ? 1.0 : 0.45
    }

    @objc private func sliderChanged() {
        valueLabel.text = formatter?(slider.value)
        onChange?(slider.value)
    }
}

// MARK: - 2. Platform Visibility & Group Management

@MainActor
final class PlatformManagementViewController: UIViewController {

    private let store: AppStore
    private let tableView = UITableView(frame: .zero, style: .insetGrouped)
    private let groups = ModeGroup.allCases

    init(store: AppStore) {
        self.store = store
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        title = "平台显隐与分组"
        navigationItem.largeTitleDisplayMode = .never
        view.backgroundColor = Theme.canvas

        tableView.translatesAutoresizingMaskIntoConstraints = false
        tableView.backgroundColor = Theme.canvas
        tableView.separatorColor = Theme.hairline
        tableView.rowHeight = UITableView.automaticDimension
        tableView.estimatedRowHeight = 60
        tableView.cellLayoutMarginsFollowReadableWidth = true
        tableView.dataSource = self
        tableView.delegate = self

        tableView.register(SettingsSwitchCell.self, forCellReuseIdentifier: SettingsSwitchCell.reuseId)
        tableView.register(PlatformToggleCell.self, forCellReuseIdentifier: PlatformToggleCell.reuseId)

        view.addSubview(tableView)
        NSLayoutConstraint.activate([
            tableView.topAnchor.constraint(equalTo: view.topAnchor),
            tableView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            tableView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            tableView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
    }
}

extension PlatformManagementViewController: UITableViewDataSource, UITableViewDelegate {

    func numberOfSections(in tableView: UITableView) -> Int {
        1 + groups.count
    }

    func tableView(_ tableView: UITableView, titleForHeaderInSection section: Int) -> String? {
        if section == 0 { return "策略" }
        let group = groups[section - 1]
        return "\(group.title)  ·  ⌘\(group.shortcutNumber)"
    }

    func tableView(_ tableView: UITableView, titleForFooterInSection section: Int) -> String? {
        if section == 0 {
            return "隐藏后的平台将从首页模式切换与底栏中移除，至少保留 1 个可见平台。"
        }
        return nil
    }

    func tableView(_ tableView: UITableView, numberOfRowsInSection section: Int) -> Int {
        if section == 0 { return 1 }
        return groups[section - 1].modes.filter(store.isInstalled).count
    }

    func tableView(_ tableView: UITableView, cellForRowAt indexPath: IndexPath) -> UITableViewCell {
        if indexPath.section == 0 {
            let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSwitchCell.reuseId, for: indexPath) as! SettingsSwitchCell
            cell.configure(
                symbol: "eye.slash.fill",
                badgeColor: SettingsPalette.slate,
                title: "后续新增平台默认隐藏",
                subtitle: "版本升级新增平台时保持现有桌面整洁",
                isOn: store.settings.newModesDisabled
            ) { [weak self] isOn in
                self?.store.settings.newModesDisabled = isOn
            }
            return cell
        }

        let group = groups[indexPath.section - 1]
        let mode = group.modes.filter(store.isInstalled)[indexPath.row]
        let isVisible = !store.settings.hiddenModes.contains(mode)
        let cell = tableView.dequeueReusableCell(withIdentifier: PlatformToggleCell.reuseId, for: indexPath) as! PlatformToggleCell
        cell.configure(mode: mode, isVisible: isVisible) { [weak self] toggleControl in
            guard let self else { return }
            let changed = self.store.toggleModeVisibility(mode)
            if !changed {
                toggleControl.setOn(true, animated: true)
                UINotificationFeedbackGenerator().notificationOccurred(.warning)
                ToastPresenter.show("至少保留一个可见平台", in: self)
            }
        }
        return cell
    }
}

@MainActor
private final class PlatformToggleCell: UITableViewCell {
    static let reuseId = "PlatformToggleCell"

    private let iconView = SettingsModeIconView(size: 32)
    private let titleLabel = UILabel()
    private let tagPill = PillBadgeView()
    private let taglineLabel = UILabel()
    private let toggle = UISwitch()
    private var onToggle: ((UISwitch) -> Void)?

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: false)

        titleLabel.font = .systemFont(ofSize: 15, weight: .medium)
        titleLabel.textColor = Theme.textPrimary

        tagPill.isHidden = true
        tagPill.setContentHuggingPriority(.required, for: .horizontal)

        let titleRow = UIStackView(arrangedSubviews: [titleLabel, tagPill])
        titleRow.axis = .horizontal
        titleRow.alignment = .center
        titleRow.spacing = 6

        taglineLabel.font = Theme.Font.meta()
        taglineLabel.textColor = Theme.textSecondary
        taglineLabel.numberOfLines = 2

        let textStack = UIStackView(arrangedSubviews: [titleRow, taglineLabel])
        textStack.axis = .vertical
        textStack.spacing = 3
        textStack.translatesAutoresizingMaskIntoConstraints = false

        toggle.onTintColor = Theme.positive
        toggle.translatesAutoresizingMaskIntoConstraints = false
        toggle.addTarget(self, action: #selector(switchTapped), for: .valueChanged)

        contentView.addSubview(iconView)
        contentView.addSubview(textStack)
        contentView.addSubview(toggle)

        NSLayoutConstraint.activate([
            iconView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            iconView.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            textStack.leadingAnchor.constraint(equalTo: iconView.trailingAnchor, constant: Theme.Space.md),
            textStack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 11),
            textStack.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -11),
            textStack.trailingAnchor.constraint(lessThanOrEqualTo: toggle.leadingAnchor, constant: -Theme.Space.md),

            toggle.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
            toggle.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(mode: ModeID, isVisible: Bool, onToggle: @escaping (UISwitch) -> Void) {
        iconView.configure(mode: mode)
        titleLabel.text = mode.label
        taglineLabel.text = mode.tagline
        if mode.needsProxy {
            tagPill.isHidden = false
            tagPill.configure(text: "海外代理", fill: SettingsPalette.indigo.withAlphaComponent(0.14), ink: SettingsPalette.indigo)
        } else if mode.isPlugin {
            tagPill.isHidden = false
            tagPill.configure(text: "插件", fill: SettingsPalette.violet.withAlphaComponent(0.14), ink: SettingsPalette.violet)
        } else {
            tagPill.isHidden = true
        }
        self.onToggle = onToggle
        toggle.setOn(isVisible, animated: false)
    }

    @objc private func switchTapped() {
        onToggle?(toggle)
    }
}

// MARK: - 3. Platform Accounts & Proxy Settings

@MainActor
final class AccountAndProxyViewController: UIViewController {

    private let store: AppStore
    private let tableView = UITableView(frame: .zero, style: .insetGrouped)
    /// Every installed mode that signs in, built-ins and plugins alike.
    private var accountModes: [ModeID] { ModeRegistry.shared.allModes.filter(\.supportsAccount) }
    private var suppressNextReload = false

    private enum Section: Int, CaseIterable {
        case network
        case douyin
        case accounts

        var title: String {
            switch self {
            case .network: return "海外代理与网络"
            case .douyin: return "抖音"
            case .accounts: return "平台账号状态"
            }
        }
    }

    private enum NetworkRow: Int, CaseIterable {
        case proxyURL
        case tvboxProxy
        case tiktokRegion
        case preferredQuality
        case biliAudioTier
    }

    /// A mode whose login methods open as soon as the page shows (a feed's “去登录”).
    private var pendingLoginMode: ModeID?

    init(store: AppStore, loginMode: ModeID? = nil) {
        self.store = store
        self.pendingLoginMode = loginMode
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        guard let mode = pendingLoginMode, let row = accountModes.firstIndex(of: mode) else { return }
        pendingLoginMode = nil
        let indexPath = IndexPath(row: row, section: Section.accounts.rawValue)
        tableView.scrollToRow(at: indexPath, at: .middle, animated: false)
        AuthLoginFlow.presentLoginMethods(for: mode, store: store, from: self, anchor: tableView.cellForRow(at: indexPath))
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        title = "平台账号与代理"
        navigationItem.largeTitleDisplayMode = .never
        view.backgroundColor = Theme.canvas

        tableView.translatesAutoresizingMaskIntoConstraints = false
        tableView.backgroundColor = Theme.canvas
        tableView.separatorColor = Theme.hairline
        tableView.rowHeight = UITableView.automaticDimension
        tableView.estimatedRowHeight = 56
        tableView.cellLayoutMarginsFollowReadableWidth = true
        tableView.dataSource = self
        tableView.delegate = self

        tableView.register(SettingsValueCell.self, forCellReuseIdentifier: SettingsValueCell.reuseId)
        tableView.register(SettingsSwitchCell.self, forCellReuseIdentifier: SettingsSwitchCell.reuseId)
        tableView.register(AccountStatusCell.self, forCellReuseIdentifier: AccountStatusCell.reuseId)

        view.addSubview(tableView)
        NSLayoutConstraint.activate([
            tableView.topAnchor.constraint(equalTo: view.topAnchor),
            tableView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            tableView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            tableView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])

        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleSettingsDidChange),
            name: .myDouyinSettingsDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleSettingsDidChange),
            name: .myDouyinCoreStateDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleSettingsDidChange),
            name: .myDouyinCoreDidRecover,
            object: store
        )
    }

    @objc private func handleSettingsDidChange() {
        guard isViewLoaded, !suppressNextReload else { return }
        tableView.reloadData()
    }

    // MARK: - Prompts & Pickers

    private func presentProxyEditor() {
        let alert = UIAlertController(
            title: "海外代理地址",
            message: "仅用于 TikTok、YouTube 及开启代理的 TVBox 源，支持 HTTP / SOCKS5",
            preferredStyle: .alert
        )
        alert.addTextField { [weak self] field in
            field.placeholder = "http://127.0.0.1:7890"
            field.text = self?.store.settings.overseasProxyURL
            field.keyboardType = .URL
            field.autocapitalizationType = .none
            field.autocorrectionType = .no
            field.clearButtonMode = .whileEditing
        }
        alert.addAction(UIAlertAction(title: "保存", style: .default) { [weak self, weak alert] _ in
            let trimmed = (alert?.textFields?.first?.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            self?.saveProxy(trimmed)
        })
        alert.addAction(UIAlertAction(title: "清空", style: .destructive) { [weak self] _ in
            self?.saveProxy("")
        })
        alert.addAction(UIAlertAction(title: "取消", style: .cancel))
        present(alert, animated: true)
    }

    /// Saves at once so the core's verdict on the URL shows here; a refused URL rolls back.
    private func saveProxy(_ url: String) {
        store.settings.overseasProxyURL = url
        Task { [weak self] in
            do {
                try await self?.store.saveSettingsToCore()
                guard let self else { return }
                ToastPresenter.show(url.isEmpty ? "已清空海外代理地址" : "海外代理已更新", in: self)
            } catch {
                guard let self else { return }
                ToastPresenter.show("代理地址未保存：\(error.localizedDescription)", in: self)
            }
        }
    }

    private func presentTikTokRegionPicker(from indexPath: IndexPath) {
        let regions: [(code: String, label: String)] = [
            ("US", "US · 美国"),
            ("JP", "JP · 日本"),
            ("GB", "GB · 英国"),
            ("SG", "SG · 新加坡"),
            ("TW", "TW · 中国台湾"),
            ("KR", "KR · 韩国"),
            ("DE", "DE · 德国"),
        ]
        let sheet = UIAlertController(
            title: "TikTok 地区",
            message: "切换推荐流与趋势内容区域",
            preferredStyle: .actionSheet
        )
        for region in regions {
            let isSelected = store.settings.tiktokRegion == region.code
            let title = isSelected ? "\(region.label) ✓" : region.label
            sheet.addAction(UIAlertAction(title: title, style: .default) { [weak self] _ in
                self?.store.settings.tiktokRegion = region.code
            })
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        anchorPopover(sheet, to: indexPath)
        present(sheet, animated: true)
    }

    private func presentQualityPicker(from indexPath: IndexPath) {
        let qualities = ["智能", "4K", "2K", "1080P", "720P"]
        let sheet = UIAlertController(
            title: "短视频偏好清晰度",
            message: "优先请求目标档位码率",
            preferredStyle: .actionSheet
        )
        for quality in qualities {
            let isSelected = store.settings.preferredQuality == quality
            sheet.addAction(UIAlertAction(title: isSelected ? "\(quality) ✓" : quality, style: .default) { [weak self] _ in
                self?.store.settings.preferredQuality = quality
            })
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        anchorPopover(sheet, to: indexPath)
        present(sheet, animated: true)
    }

    private func presentBiliAudioTierPicker(from indexPath: IndexPath) {
        let tiers = CoreMediaRepository.biliAudioTiers.map(\.label)
        let sheet = UIAlertController(
            title: "B 站默认音质",
            message: "按硬件与耳机能力选择默认音轨策略",
            preferredStyle: .actionSheet
        )
        for tier in tiers {
            let isSelected = store.settings.biliAudioTier == tier
            sheet.addAction(UIAlertAction(title: isSelected ? "\(tier) ✓" : tier, style: .default) { [weak self] _ in
                self?.store.settings.biliAudioTier = tier
            })
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        anchorPopover(sheet, to: indexPath)
        present(sheet, animated: true)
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

extension AccountAndProxyViewController: UITableViewDataSource, UITableViewDelegate {

    func numberOfSections(in tableView: UITableView) -> Int {
        Section.allCases.count
    }

    func tableView(_ tableView: UITableView, titleForHeaderInSection section: Int) -> String? {
        Section(rawValue: section)?.title
    }

    func tableView(_ tableView: UITableView, titleForFooterInSection section: Int) -> String? {
        guard let sec = Section(rawValue: section) else { return nil }
        switch sec {
        case .network:
            if store.loopbackProxyIntercepted {
                return "代理配置仅作用于海外平台，国内平台始终直连。已检测到系统代理（如 Shadowrocket）拦截本机环回，自动启用原生环回绕过。"
            }
            return "代理配置仅作用于海外平台，国内平台始终直连以保证低延迟。"
        case .douyin:
            return nil
        case .accounts:
            return "账号凭证仅保存在本机钥匙串或通过局域网客厅伴侣加密同步。"
        }
    }

    func tableView(_ tableView: UITableView, numberOfRowsInSection section: Int) -> Int {
        guard let sec = Section(rawValue: section) else { return 0 }
        switch sec {
        case .network: return NetworkRow.allCases.count
        case .douyin: return 1
        case .accounts: return accountModes.count
        }
    }

    func tableView(_ tableView: UITableView, cellForRowAt indexPath: IndexPath) -> UITableViewCell {
        guard let sec = Section(rawValue: indexPath.section) else { return UITableViewCell() }

        switch sec {
        case .network:
            guard let row = NetworkRow(rawValue: indexPath.row) else { return UITableViewCell() }
            let s = store.settings
            switch row {
            case .proxyURL:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsValueCell.reuseId, for: indexPath) as! SettingsValueCell
                cell.configure(
                    symbol: "network",
                    badgeColor: SettingsPalette.indigo,
                    title: "海外代理地址",
                    value: s.overseasProxyURL.isEmpty ? "未配置" : s.overseasProxyURL,
                    showsDisclosure: true,
                    tabularValue: true
                )
                return cell

            case .tvboxProxy:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSwitchCell.reuseId, for: indexPath) as! SettingsSwitchCell
                cell.configure(
                    symbol: "tv.and.mediabox",
                    badgeColor: SettingsPalette.violet,
                    title: "TVBox 使用代理",
                    subtitle: "用于海外订阅源及网盘接口解析",
                    isOn: s.tvboxUseProxy
                ) { [weak self] isOn in
                    guard let self else { return }
                    self.suppressNextReload = true
                    self.store.settings.tvboxUseProxy = isOn
                    self.suppressNextReload = false
                }
                return cell

            case .tiktokRegion:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsValueCell.reuseId, for: indexPath) as! SettingsValueCell
                cell.configure(
                    symbol: "globe",
                    badgeColor: SettingsPalette.teal,
                    title: "TikTok 地区",
                    value: s.tiktokRegion,
                    showsDisclosure: true,
                    tabularValue: true
                )
                return cell

            case .preferredQuality:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsValueCell.reuseId, for: indexPath) as! SettingsValueCell
                cell.configure(
                    symbol: "sparkles.tv.fill",
                    badgeColor: SettingsPalette.cobalt,
                    title: "短视频偏好清晰度",
                    value: s.preferredQuality,
                    showsDisclosure: true
                )
                return cell

            case .biliAudioTier:
                let cell = tableView.dequeueReusableCell(withIdentifier: SettingsValueCell.reuseId, for: indexPath) as! SettingsValueCell
                cell.configure(
                    symbol: "hifispeaker.fill",
                    badgeColor: Theme.accent(for: .bili),
                    title: "B 站默认音质",
                    value: s.biliAudioTier,
                    showsDisclosure: true
                )
                return cell
            }

        case .douyin:
            let cell = tableView.dequeueReusableCell(withIdentifier: SettingsSwitchCell.reuseId, for: indexPath) as! SettingsSwitchCell
            cell.configure(
                symbol: "eye.slash",
                badgeColor: Theme.accent(for: .douyin),
                title: "隐藏「精选」栏目",
                subtitle: "抖音顶部频道不再显示精选",
                isOn: store.settings.hideDouyinPicks
            ) { [weak self] isOn in
                guard let self else { return }
                self.suppressNextReload = true
                self.store.settings.hideDouyinPicks = isOn
                self.suppressNextReload = false
            }
            return cell

        case .accounts:
            let mode = accountModes[indexPath.row]
            let status = store.modeStatuses[mode] ?? ModeStatusInfo(mode: mode, signedIn: false, accountName: "", proxyReady: true)
            let cell = tableView.dequeueReusableCell(withIdentifier: AccountStatusCell.reuseId, for: indexPath) as! AccountStatusCell
            cell.configure(mode: mode, status: status)
            return cell
        }
    }

    func tableView(_ tableView: UITableView, didSelectRowAt indexPath: IndexPath) {
        tableView.deselectRow(at: indexPath, animated: true)
        guard let sec = Section(rawValue: indexPath.section) else { return }

        switch sec {
        case .network:
            guard let row = NetworkRow(rawValue: indexPath.row) else { return }
            switch row {
            case .proxyURL:
                presentProxyEditor()
            case .tiktokRegion:
                presentTikTokRegionPicker(from: indexPath)
            case .preferredQuality:
                presentQualityPicker(from: indexPath)
            case .biliAudioTier:
                presentBiliAudioTierPicker(from: indexPath)
            case .tvboxProxy:
                break
            }

        case .douyin:
            break

        case .accounts:
            AuthLoginFlow.presentAccountActions(
                for: accountModes[indexPath.row], store: store, from: self, anchor: tableView.cellForRow(at: indexPath)
            )
        }
    }
}

@MainActor
private final class AccountStatusCell: UITableViewCell {
    static let reuseId = "AccountStatusCell"

    private let iconView = SettingsModeIconView(size: 30)
    private let titleLabel = UILabel()
    private let subtitleLabel = UILabel()
    private let statusBadge = PillBadgeView()

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        applyNativeSettingsCellChrome(self, selectable: true)
        accessoryType = .disclosureIndicator

        titleLabel.font = .systemFont(ofSize: 15, weight: .medium)
        titleLabel.textColor = Theme.textPrimary

        subtitleLabel.font = Theme.Font.meta()
        subtitleLabel.textColor = Theme.textSecondary
        subtitleLabel.numberOfLines = 1

        let stack = UIStackView(arrangedSubviews: [titleLabel, subtitleLabel])
        stack.axis = .vertical
        stack.spacing = 2
        stack.translatesAutoresizingMaskIntoConstraints = false

        statusBadge.translatesAutoresizingMaskIntoConstraints = false
        statusBadge.setContentHuggingPriority(.required, for: .horizontal)
        statusBadge.setContentCompressionResistancePriority(.required, for: .horizontal)

        contentView.addSubview(iconView)
        contentView.addSubview(stack)
        contentView.addSubview(statusBadge)

        NSLayoutConstraint.activate([
            iconView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            iconView.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            stack.leadingAnchor.constraint(equalTo: iconView.trailingAnchor, constant: Theme.Space.md),
            stack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 10),
            stack.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -10),
            stack.trailingAnchor.constraint(lessThanOrEqualTo: statusBadge.leadingAnchor, constant: -Theme.Space.sm),

            statusBadge.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.sm),
            statusBadge.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(mode: ModeID, status: ModeStatusInfo) {
        iconView.configure(mode: mode)
        titleLabel.text = mode.label

        if status.signedIn {
            subtitleLabel.text = status.accountName.isEmpty ? "已同步凭证" : status.accountName
            statusBadge.configure(
                text: "已登录",
                fill: Theme.positive.withAlphaComponent(0.14),
                ink: Theme.positive
            )
        } else if mode == .hongguo || mode == .fanqie {
            subtitleLabel.text = "支持免登录直接浏览，登录可同步云端记录"
            statusBadge.configure(
                text: "免登录可用",
                fill: SettingsPalette.cobalt.withAlphaComponent(0.12),
                ink: SettingsPalette.cobalt
            )
        } else {
            subtitleLabel.text = mode.needsProxy ? "支持伴侣同步 · 需海外代理" : "点击模拟登录或查看 Cookie 导入指引"
            statusBadge.configure(
                text: "未登录",
                fill: Theme.surfaceElevated,
                ink: Theme.textSecondary
            )
        }
    }
}
