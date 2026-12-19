import UIKit

/// Floating translucent mini audio bar docked bottom-trailing on regular widths (iPad / Mac Catalyst)
/// while background audio is active. Compact iPhone widths use `UnifiedBottomDockView` so the bottom
/// chrome stays a single unified capsule with zero vertical stacking.
@MainActor
final class MiniAudioBarView: UIView {

    var onTap: (() -> Void)?
    var onTogglePlayPause: (() -> Void)?
    var onDismiss: (() -> Void)?

    private let blurView = UIVisualEffectView(effect: UIBlurEffect(style: .systemChromeMaterial))
    private let artworkView = MediaArtworkView()
    private let titleLabel = UILabel()
    private let subtitleLabel = UILabel()
    private let textStack = UIStackView()
    private let playPauseButton = UIButton(type: .system)
    private let closeButton = UIButton(type: .system)
    private let progressTrack = UIView()
    private let progressFill = UIView()
    private var progressFillWidth: NSLayoutConstraint?

    override init(frame: CGRect) {
        super.init(frame: frame)
        setup()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func setup() {
        backgroundColor = .clear
        layer.shadowOffset = CGSize(width: 0, height: 6)
        layer.shadowRadius = 18

        blurView.applyContinuousCorners(18)
        blurView.clipsToBounds = true
        blurView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(blurView)

        artworkView.applyContinuousCorners(10)
        artworkView.isUserInteractionEnabled = false
        artworkView.translatesAutoresizingMaskIntoConstraints = false
        blurView.contentView.addSubview(artworkView)

        titleLabel.font = .systemFont(ofSize: 14, weight: .semibold)
        titleLabel.textColor = Theme.textPrimary
        titleLabel.lineBreakMode = .byTruncatingTail

        subtitleLabel.font = Theme.Font.meta()
        subtitleLabel.textColor = Theme.textSecondary
        subtitleLabel.lineBreakMode = .byTruncatingTail

        textStack.axis = .vertical
        textStack.spacing = 2
        textStack.alignment = .fill
        textStack.isUserInteractionEnabled = false
        textStack.addArrangedSubview(titleLabel)
        textStack.addArrangedSubview(subtitleLabel)
        textStack.translatesAutoresizingMaskIntoConstraints = false
        blurView.contentView.addSubview(textStack)

        playPauseButton.translatesAutoresizingMaskIntoConstraints = false
        playPauseButton.addTarget(self, action: #selector(didTapPlayPause), for: .touchUpInside)
        playPauseButton.accessibilityLabel = "播放或暂停"
        blurView.contentView.addSubview(playPauseButton)

        let closeConfig = UIImage.SymbolConfiguration(pointSize: 13, weight: .semibold)
        closeButton.setImage(UIImage(systemName: "xmark", withConfiguration: closeConfig), for: .normal)
        closeButton.tintColor = Theme.textSecondary
        closeButton.translatesAutoresizingMaskIntoConstraints = false
        closeButton.addTarget(self, action: #selector(didTapClose), for: .touchUpInside)
        closeButton.accessibilityLabel = "关闭迷你音频条"
        blurView.contentView.addSubview(closeButton)

        progressTrack.backgroundColor = Theme.hairline
        progressTrack.isUserInteractionEnabled = false
        progressTrack.translatesAutoresizingMaskIntoConstraints = false
        blurView.contentView.addSubview(progressTrack)

        progressFill.backgroundColor = Theme.accent(for: .ximalaya)
        progressFill.isUserInteractionEnabled = false
        progressFill.translatesAutoresizingMaskIntoConstraints = false
        progressTrack.addSubview(progressFill)

        let initialWidth = progressFill.widthAnchor.constraint(equalTo: progressTrack.widthAnchor, multiplier: 0.001)
        progressFillWidth = initialWidth

        let tapGesture = UITapGestureRecognizer(target: self, action: #selector(didTapBar))
        tapGesture.cancelsTouchesInView = false
        blurView.contentView.addGestureRecognizer(tapGesture)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 60),

            blurView.topAnchor.constraint(equalTo: topAnchor),
            blurView.leadingAnchor.constraint(equalTo: leadingAnchor),
            blurView.trailingAnchor.constraint(equalTo: trailingAnchor),
            blurView.bottomAnchor.constraint(equalTo: bottomAnchor),

            artworkView.leadingAnchor.constraint(equalTo: blurView.contentView.leadingAnchor, constant: 10),
            artworkView.centerYAnchor.constraint(equalTo: blurView.contentView.centerYAnchor, constant: -1),
            artworkView.widthAnchor.constraint(equalToConstant: 40),
            artworkView.heightAnchor.constraint(equalToConstant: 40),

            textStack.leadingAnchor.constraint(equalTo: artworkView.trailingAnchor, constant: 10),
            textStack.centerYAnchor.constraint(equalTo: blurView.contentView.centerYAnchor, constant: -1),
            textStack.trailingAnchor.constraint(lessThanOrEqualTo: playPauseButton.leadingAnchor, constant: -6),

            playPauseButton.trailingAnchor.constraint(equalTo: closeButton.leadingAnchor),
            playPauseButton.centerYAnchor.constraint(equalTo: blurView.contentView.centerYAnchor, constant: -1),
            playPauseButton.widthAnchor.constraint(equalToConstant: 44),
            playPauseButton.heightAnchor.constraint(equalToConstant: 44),

            closeButton.trailingAnchor.constraint(equalTo: blurView.contentView.trailingAnchor, constant: -4),
            closeButton.centerYAnchor.constraint(equalTo: blurView.contentView.centerYAnchor, constant: -1),
            closeButton.widthAnchor.constraint(equalToConstant: 44),
            closeButton.heightAnchor.constraint(equalToConstant: 44),

            progressTrack.leadingAnchor.constraint(equalTo: blurView.contentView.leadingAnchor),
            progressTrack.trailingAnchor.constraint(equalTo: blurView.contentView.trailingAnchor),
            progressTrack.bottomAnchor.constraint(equalTo: blurView.contentView.bottomAnchor),
            progressTrack.heightAnchor.constraint(equalToConstant: 2),

            progressFill.leadingAnchor.constraint(equalTo: progressTrack.leadingAnchor),
            progressFill.topAnchor.constraint(equalTo: progressTrack.topAnchor),
            progressFill.bottomAnchor.constraint(equalTo: progressTrack.bottomAnchor),
            initialWidth,
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: MiniAudioBarView, _) in
            self.updateChrome()
        }
        updateChrome()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        layer.shadowPath = UIBezierPath(roundedRect: bounds, cornerRadius: 18).cgPath
    }

    private func updateChrome() {
        let scale = max(traitCollection.displayScale, 2.0)
        blurView.layer.borderWidth = 1.0 / scale
        blurView.layer.borderColor = Theme.hairlineStrong.resolvedColor(with: traitCollection).cgColor

        if traitCollection.userInterfaceStyle == .light {
            layer.shadowColor = UIColor(red: 15 / 255, green: 23 / 255, blue: 42 / 255, alpha: 0.14).cgColor
            layer.shadowOpacity = 1
        } else {
            layer.shadowColor = UIColor.black.cgColor
            layer.shadowOpacity = 0.45
        }
    }

    func configure(with track: AudioTrackState) {
        let accent = Theme.accent(for: track.card.source)
        artworkView.configure(
            mood: track.card.artworkMood,
            monogram: "",
            bookStyle: false,
            showBottomScrim: false,
            coverURL: track.card.coverURL
        )
        titleLabel.text = track.trackTitle
        subtitleLabel.text = "\(track.anchor) · \(track.albumTitle)"

        let symbolName = track.isPlaying ? "pause.fill" : "play.fill"
        let playConfig = UIImage.SymbolConfiguration(pointSize: 17, weight: .semibold)
        playPauseButton.setImage(UIImage(systemName: symbolName, withConfiguration: playConfig), for: .normal)
        playPauseButton.tintColor = accent
        playPauseButton.accessibilityLabel = track.isPlaying ? "暂停播放" : "继续播放"

        progressFill.backgroundColor = accent
        let ratio = min(max(track.progress, 0.01), 1.0)
        progressFillWidth?.isActive = false
        progressFillWidth = progressFill.widthAnchor.constraint(equalTo: progressTrack.widthAnchor, multiplier: ratio)
        progressFillWidth?.isActive = true

        accessibilityLabel = "正在播放 \(track.trackTitle)，\(track.anchor)"
    }

    @objc private func didTapBar(_ gesture: UITapGestureRecognizer) {
        let point = gesture.location(in: blurView.contentView)
        if playPauseButton.frame.contains(point) || closeButton.frame.contains(point) {
            return
        }
        onTap?()
    }

    @objc private func didTapPlayPause() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        onTogglePlayPause?()
    }

    @objc private func didTapClose() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        onDismiss?()
    }
}

// MARK: - Unified 2-in-1 Compact Floating Glass Dock (Tabs + Now Playing in ONE Row)

/// Single-row floating glass capsule merging the 4 navigation tabs with an embedded
/// circular now-playing orb and play/pause toggle on compact widths, eliminating
/// double vertical bar stacking when background audio is active.
@MainActor
final class UnifiedBottomDockView: UIView {

    var onSelectTab: ((AppTab) -> Void)?
    var onTapAudio: (() -> Void)?
    var onTogglePlayPause: (() -> Void)?
    var onDismissAudio: (() -> Void)?

    private let blurView = UIVisualEffectView(effect: UIBlurEffect(style: .systemChromeMaterial))
    private let tintOverlay = UIView()
    private let tabsStack = UIStackView()
    private var tabButtons: [AppTab: UnifiedDockTabButton] = [:]

    private let dividerView = UIView()
    private let audioControlButton = AudioOrbControl()
    private let playPauseButton = UIButton(type: .system)

    private var currentTab: AppTab = .discover
    private var currentAccent: UIColor = Theme.accent(for: .ximalaya)
    private var currentTrack: AudioTrackState?

    override init(frame: CGRect) {
        super.init(frame: frame)
        setup()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func setup() {
        backgroundColor = .clear
        layer.shadowOffset = CGSize(width: 0, height: 8)
        layer.shadowRadius = 22

        blurView.layer.cornerRadius = 31
        blurView.layer.cornerCurve = .continuous
        blurView.clipsToBounds = true
        blurView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(blurView)

        tintOverlay.isUserInteractionEnabled = false
        tintOverlay.translatesAutoresizingMaskIntoConstraints = false
        blurView.contentView.addSubview(tintOverlay)

        tabsStack.axis = .horizontal
        tabsStack.alignment = .fill
        tabsStack.distribution = .fillEqually
        tabsStack.spacing = 2
        tabsStack.translatesAutoresizingMaskIntoConstraints = false
        blurView.contentView.addSubview(tabsStack)

        for tab in AppTab.allCases {
            let btn = UnifiedDockTabButton(tab: tab)
            btn.onTap = { [weak self] in
                UIImpactFeedbackGenerator(style: .light).impactOccurred()
                self?.onSelectTab?(tab)
            }
            tabButtons[tab] = btn
            tabsStack.addArrangedSubview(btn)
        }

        dividerView.isUserInteractionEnabled = false
        dividerView.translatesAutoresizingMaskIntoConstraints = false
        blurView.contentView.addSubview(dividerView)

        audioControlButton.translatesAutoresizingMaskIntoConstraints = false
        audioControlButton.addTarget(self, action: #selector(didTapAudioOrb), for: .touchUpInside)
        let contextMenu = UIContextMenuInteraction(delegate: self)
        audioControlButton.addInteraction(contextMenu)
        blurView.contentView.addSubview(audioControlButton)

        playPauseButton.translatesAutoresizingMaskIntoConstraints = false
        playPauseButton.addTarget(self, action: #selector(didTapPlayPause), for: .touchUpInside)
        playPauseButton.accessibilityLabel = "播放或暂停"
        blurView.contentView.addSubview(playPauseButton)

        let scale = max(traitCollection.displayScale, 2.0)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 62),

            blurView.topAnchor.constraint(equalTo: topAnchor),
            blurView.leadingAnchor.constraint(equalTo: leadingAnchor),
            blurView.trailingAnchor.constraint(equalTo: trailingAnchor),
            blurView.bottomAnchor.constraint(equalTo: bottomAnchor),

            tintOverlay.topAnchor.constraint(equalTo: blurView.contentView.topAnchor),
            tintOverlay.leadingAnchor.constraint(equalTo: blurView.contentView.leadingAnchor),
            tintOverlay.trailingAnchor.constraint(equalTo: blurView.contentView.trailingAnchor),
            tintOverlay.bottomAnchor.constraint(equalTo: blurView.contentView.bottomAnchor),

            tabsStack.leadingAnchor.constraint(equalTo: blurView.contentView.leadingAnchor, constant: 6),
            tabsStack.topAnchor.constraint(equalTo: blurView.contentView.topAnchor, constant: 5),
            tabsStack.bottomAnchor.constraint(equalTo: blurView.contentView.bottomAnchor, constant: -5),

            dividerView.leadingAnchor.constraint(equalTo: tabsStack.trailingAnchor, constant: 6),
            dividerView.centerYAnchor.constraint(equalTo: blurView.contentView.centerYAnchor),
            dividerView.widthAnchor.constraint(equalToConstant: 1.0 / scale),
            dividerView.heightAnchor.constraint(equalToConstant: 26),

            audioControlButton.leadingAnchor.constraint(equalTo: dividerView.trailingAnchor, constant: 10),
            audioControlButton.centerYAnchor.constraint(equalTo: blurView.contentView.centerYAnchor),
            audioControlButton.widthAnchor.constraint(equalToConstant: 40),
            audioControlButton.heightAnchor.constraint(equalToConstant: 40),

            playPauseButton.leadingAnchor.constraint(equalTo: audioControlButton.trailingAnchor, constant: 4),
            playPauseButton.trailingAnchor.constraint(equalTo: blurView.contentView.trailingAnchor, constant: -8),
            playPauseButton.centerYAnchor.constraint(equalTo: blurView.contentView.centerYAnchor),
            playPauseButton.widthAnchor.constraint(equalToConstant: 36),
            playPauseButton.heightAnchor.constraint(equalToConstant: 44),
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: UnifiedBottomDockView, _) in
            self.updateChrome()
        }
        updateChrome()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        layer.shadowPath = UIBezierPath(roundedRect: bounds, cornerRadius: 31).cgPath
    }

    func updateSelection(tab: AppTab, accent: UIColor) {
        currentTab = tab
        currentAccent = accent
        for (item, button) in tabButtons {
            button.configure(selected: item == tab, accent: accent)
        }
    }

    func configureAudio(with track: AudioTrackState) {
        currentTrack = track
        let accent = Theme.accent(for: track.card.source)
        audioControlButton.configure(
            mood: track.card.artworkMood,
            coverURL: track.card.coverURL,
            progress: track.progress,
            accent: accent,
            accessibilityLabel: "展开播放器：\(track.trackTitle)"
        )

        let symbolName = track.isPlaying ? "pause.fill" : "play.fill"
        let cfg = UIImage.SymbolConfiguration(pointSize: 17, weight: .bold)
        playPauseButton.setImage(UIImage(systemName: symbolName, withConfiguration: cfg), for: .normal)
        playPauseButton.tintColor = accent
        playPauseButton.accessibilityLabel = track.isPlaying ? "暂停播放" : "继续播放"
    }

    private func updateChrome() {
        let isDark = traitCollection.userInterfaceStyle == .dark
        let scale = max(traitCollection.displayScale, 2.0)

        tintOverlay.backgroundColor = isDark
            ? UIColor(white: 1.0, alpha: 0.04)
            : UIColor(white: 1.0, alpha: 0.34)
        blurView.layer.borderWidth = 1.0 / scale
        blurView.layer.borderColor = isDark
            ? UIColor(white: 1.0, alpha: 0.16).cgColor
            : UIColor(white: 1.0, alpha: 0.72).cgColor
        dividerView.backgroundColor = isDark
            ? UIColor(white: 1.0, alpha: 0.14)
            : UIColor(white: 0.0, alpha: 0.10)

        if isDark {
            layer.shadowColor = UIColor.black.cgColor
            layer.shadowOpacity = 0.50
        } else {
            layer.shadowColor = UIColor(red: 15 / 255, green: 23 / 255, blue: 42 / 255, alpha: 0.14).cgColor
            layer.shadowOpacity = 1.0
        }

        for (item, button) in tabButtons {
            button.configure(selected: item == currentTab, accent: currentAccent)
        }
    }

    @objc private func didTapAudioOrb() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        onTapAudio?()
    }

    @objc private func didTapPlayPause() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        UIView.animate(withDuration: 0.08, animations: {
            self.playPauseButton.transform = CGAffineTransform(scaleX: 0.86, y: 0.86)
        }, completion: { _ in
            UIView.animate(withDuration: 0.16) {
                self.playPauseButton.transform = .identity
            }
        })
        onTogglePlayPause?()
    }
}

extension UnifiedBottomDockView: UIContextMenuInteractionDelegate {
    func contextMenuInteraction(
        _ interaction: UIContextMenuInteraction,
        configurationForMenuAtLocation location: CGPoint
    ) -> UIContextMenuConfiguration? {
        UIContextMenuConfiguration(identifier: nil, previewProvider: nil) { [weak self] _ in
            guard let self else { return nil }
            let isPlaying = self.currentTrack?.isPlaying ?? false
            let title = self.currentTrack?.trackTitle ?? "后台听书"
            return UIMenu(title: title, children: [
                UIAction(title: "打开全屏播放器", image: UIImage(systemName: "arrow.up.left.and.arrow.down.right")) { [weak self] _ in
                    self?.onTapAudio?()
                },
                UIAction(
                    title: isPlaying ? "暂停播放" : "继续播放",
                    image: UIImage(systemName: isPlaying ? "pause.fill" : "play.fill")
                ) { [weak self] _ in
                    self?.onTogglePlayPause?()
                },
                UIAction(
                    title: "关闭后台听书",
                    image: UIImage(systemName: "xmark.circle"),
                    attributes: .destructive
                ) { [weak self] _ in
                    self?.onDismissAudio?()
                },
            ])
        }
    }
}

// MARK: - Unified Dock Subcontrols

@MainActor
private final class UnifiedDockTabButton: UIControl {
    var onTap: (() -> Void)?

    private let tab: AppTab
    private let pillBackdrop = UIView()
    private let iconView = UIImageView()
    private let titleLabel = UILabel()
    private var isSelectedTab = false
    private var accentColor: UIColor = Theme.accent(for: .ximalaya)

    init(tab: AppTab) {
        self.tab = tab
        super.init(frame: .zero)
        accessibilityLabel = tab.title

        pillBackdrop.layer.cornerRadius = 26
        pillBackdrop.layer.cornerCurve = .continuous
        pillBackdrop.isUserInteractionEnabled = false
        pillBackdrop.translatesAutoresizingMaskIntoConstraints = false
        addSubview(pillBackdrop)

        iconView.contentMode = .scaleAspectFit
        iconView.isUserInteractionEnabled = false
        iconView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(iconView)

        titleLabel.text = tab.title
        titleLabel.font = .systemFont(ofSize: 10, weight: .medium)
        titleLabel.textAlignment = .center
        titleLabel.isUserInteractionEnabled = false
        titleLabel.translatesAutoresizingMaskIntoConstraints = false
        addSubview(titleLabel)

        NSLayoutConstraint.activate([
            pillBackdrop.topAnchor.constraint(equalTo: topAnchor),
            pillBackdrop.leadingAnchor.constraint(equalTo: leadingAnchor),
            pillBackdrop.trailingAnchor.constraint(equalTo: trailingAnchor),
            pillBackdrop.bottomAnchor.constraint(equalTo: bottomAnchor),

            iconView.centerXAnchor.constraint(equalTo: centerXAnchor),
            iconView.topAnchor.constraint(equalTo: topAnchor, constant: 8),
            iconView.widthAnchor.constraint(equalToConstant: 21),
            iconView.heightAnchor.constraint(equalToConstant: 21),

            titleLabel.centerXAnchor.constraint(equalTo: centerXAnchor),
            titleLabel.topAnchor.constraint(equalTo: iconView.bottomAnchor, constant: 2),
            titleLabel.leadingAnchor.constraint(greaterThanOrEqualTo: leadingAnchor, constant: 2),
            titleLabel.trailingAnchor.constraint(lessThanOrEqualTo: trailingAnchor, constant: -2),
        ])

        addTarget(self, action: #selector(handleTap), for: .touchUpInside)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override var isHighlighted: Bool {
        didSet {
            UIView.animate(withDuration: 0.12) {
                self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.94, y: 0.94) : .identity
            }
        }
    }

    func configure(selected: Bool, accent: UIColor) {
        isSelectedTab = selected
        accentColor = accent

        let isDark = traitCollection.userInterfaceStyle == .dark
        let cfg = UIImage.SymbolConfiguration(pointSize: 17, weight: selected ? .semibold : .medium)
        iconView.image = UIImage(systemName: selected ? tab.selectedSymbolName : tab.symbolName, withConfiguration: cfg)

        if selected {
            pillBackdrop.backgroundColor = isDark
                ? UIColor(white: 1.0, alpha: 0.12)
                : UIColor(white: 0.0, alpha: 0.07)
            iconView.tintColor = accent
            titleLabel.textColor = accent
            titleLabel.font = .systemFont(ofSize: 10, weight: .semibold)
        } else {
            pillBackdrop.backgroundColor = .clear
            let inactive = Theme.textPrimary.resolvedColor(with: traitCollection).withAlphaComponent(0.74)
            iconView.tintColor = inactive
            titleLabel.textColor = inactive
            titleLabel.font = .systemFont(ofSize: 10, weight: .medium)
        }
    }

    @objc private func handleTap() {
        onTap?()
    }
}

@MainActor
private final class AudioOrbControl: UIControl {
    private let artworkView = MediaArtworkView()
    private let trackLayer = CAShapeLayer()
    private let progressLayer = CAShapeLayer()

    private var currentProgress: CGFloat = 0.0
    private var currentAccent: UIColor = Theme.accent(for: .ximalaya)

    override init(frame: CGRect) {
        super.init(frame: frame)

        trackLayer.fillColor = UIColor.clear.cgColor
        trackLayer.lineWidth = 2.2
        layer.addSublayer(trackLayer)

        progressLayer.fillColor = UIColor.clear.cgColor
        progressLayer.lineWidth = 2.2
        progressLayer.lineCap = .round
        layer.addSublayer(progressLayer)

        artworkView.clipsToBounds = true
        artworkView.isUserInteractionEnabled = false
        artworkView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(artworkView)

        NSLayoutConstraint.activate([
            artworkView.centerXAnchor.constraint(equalTo: centerXAnchor),
            artworkView.centerYAnchor.constraint(equalTo: centerYAnchor),
            artworkView.widthAnchor.constraint(equalToConstant: 32),
            artworkView.heightAnchor.constraint(equalToConstant: 32),
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: AudioOrbControl, _) in
            self.updateRingColors()
        }
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override var isHighlighted: Bool {
        didSet {
            UIView.animate(withDuration: 0.12) {
                self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.90, y: 0.90) : .identity
            }
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        artworkView.layer.cornerRadius = 16
        artworkView.layer.cornerCurve = .circular

        let center = CGPoint(x: bounds.midX, y: bounds.midY)
        let radius = min(bounds.width, bounds.height) / 2 - 1.5
        let path = UIBezierPath(
            arcCenter: center,
            radius: radius,
            startAngle: -.pi / 2,
            endAngle: .pi * 1.5,
            clockwise: true
        )
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        trackLayer.frame = bounds
        trackLayer.path = path.cgPath
        progressLayer.frame = bounds
        progressLayer.path = path.cgPath
        progressLayer.strokeEnd = currentProgress
        CATransaction.commit()
    }

    func configure(mood: ArtworkMood, coverURL: URL?, progress: Double, accent: UIColor, accessibilityLabel: String) {
        currentProgress = min(max(CGFloat(progress), 0.04), 1.0)
        currentAccent = accent
        self.accessibilityLabel = accessibilityLabel

        artworkView.configure(
            mood: mood,
            monogram: "",
            bookStyle: false,
            showBottomScrim: false,
            coverURL: coverURL
        )
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        progressLayer.strokeEnd = currentProgress
        CATransaction.commit()
        updateRingColors()
    }

    private func updateRingColors() {
        let isDark = traitCollection.userInterfaceStyle == .dark
        trackLayer.strokeColor = (isDark ? UIColor(white: 1.0, alpha: 0.16) : UIColor(white: 0.0, alpha: 0.10)).cgColor
        progressLayer.strokeColor = currentAccent.resolvedColor(with: traitCollection).cgColor
    }
}
