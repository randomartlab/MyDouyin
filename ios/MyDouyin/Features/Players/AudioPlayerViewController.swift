import UIKit

@MainActor
final class AudioPlayerViewController: UIViewController {

    private let store: AppStore
    private var activeSegment: Int = 0
    private var isScrubbing: Bool = false
    /// What the transcript tab shows now, so the per-second store update does not rebuild it.
    private var renderedTranscript: (lines: [String], active: Int)?

    // MARK: - Ambient Background

    private let ambientLayer = CAGradientLayer()

    // MARK: - Top Header

    private let topBar = UIView()
    private let modeBadge = UIView()
    private let modeIconView = UIImageView()
    private let modeBadgeLabel = UILabel()
    private let dismissButton = UIButton(type: .system)
    private let segmentedControl = UISegmentedControl(items: ["正在播放", "逐字文稿", "选集列表"])

    // MARK: - Now Playing Container

    private let nowPlayingContainer = UIView()
    private let artworkShadowBox = UIView()
    private let artworkView = MediaArtworkView()
    private let trackTitleLabel = UILabel()
    private let albumSubtitleLabel = UILabel()

    private let scrubber = UISlider()
    private let elapsedLabel = UILabel()
    private let remainingLabel = UILabel()

    private let skipBackButton = UIButton(type: .system)
    private let prevTrackButton = UIButton(type: .system)
    private let playPauseButton = UIButton(type: .system)
    private let nextTrackButton = UIButton(type: .system)
    private let skipForwardButton = UIButton(type: .system)

    private let speedButton = UIButton(type: .system)
    private let sleepTimerButton = UIButton(type: .system)
    private let downloadButton = UIButton(type: .system)
    private let shareButton = UIButton(type: .system)
    /// The offline download could not start (its file is gone); said once the sheet is up.
    private var offlineStartFailed = false

    // MARK: - Transcript Container

    private let transcriptScrollView = UIScrollView()
    private let transcriptStack = UIStackView()

    // MARK: - Playlist Table

    private let playlistTableView = UITableView(frame: .zero, style: .plain)

    /// The mode of the track on air: 喜马拉雅, a radio plugin, or any plugin declaring `audio`.
    private var audioSource: ModeID { store.activeAudio?.card.source ?? .ximalaya }
    private var accentColor: UIColor { Theme.accent(for: audioSource) }

    // MARK: - Init

    /// `offlineDownload` plays a finished audio download from disk instead of the current track.
    init(store: AppStore, offlineDownload: CoreDownloadItem? = nil) {
        self.store = store
        super.init(nibName: nil, bundle: nil)
        let manager = AudioPlaybackManager.shared
        manager.install()
        if let offlineDownload {
            offlineStartFailed = !store.startOfflineAudio(offlineDownload)
        } else if let track = store.activeAudio {
            // Started before the manager was installed: hand the track to the real player.
            if store.coreRepository != nil, !manager.isActive, store.audioPlaybackDelegate === manager {
                manager.start(card: track.card, episodeIndex: track.currentIndex)
            }
        } else if let first = store.repository.feed(mode: .ximalaya, channelId: "featured", filterChip: nil).gridItems.first {
            store.startAudio(from: first)
        }
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    // MARK: - Lifecycle

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = Theme.surfacePopover

        ambientLayer.startPoint = CGPoint(x: 0.5, y: 0.0)
        ambientLayer.endPoint = CGPoint(x: 0.5, y: 0.65)
        view.layer.insertSublayer(ambientLayer, at: 0)

        setupHeader()
        setupNowPlayingView()
        setupTranscriptView()
        setupPlaylistView()
        updateActiveTabVisibility()
        syncFromStore(animateArtwork: false)

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: AudioPlayerViewController, _) in
            self.updateAmbientColors()
            self.updateUtilityButtonBorders()
        }

        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleAudioDidChange),
            name: .myDouyinAudioDidChange,
            object: store
        )
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        if offlineStartFailed {
            offlineStartFailed = false
            ToastPresenter.show("离线文件已不存在，请重新下载", in: self)
        }
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        ambientLayer.frame = view.bounds
    }

    // MARK: - Setup

    private func setupHeader() {
        topBar.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(topBar)

        modeBadge.backgroundColor = Theme.surfaceElevated
        modeBadge.applyContinuousCorners(16)
        modeBadge.layer.borderWidth = 1.0 / max(traitCollection.displayScale, 1)
        modeBadge.translatesAutoresizingMaskIntoConstraints = false

        ModeIcon.apply(audioSource, to: modeIconView)
        modeIconView.contentMode = .scaleAspectFit
        modeIconView.applyContinuousCorners(5)
        modeIconView.clipsToBounds = true
        modeIconView.translatesAutoresizingMaskIntoConstraints = false

        modeBadgeLabel.text = Self.badgeText(for: audioSource)
        modeBadgeLabel.font = .systemFont(ofSize: 12, weight: .semibold)
        modeBadgeLabel.textColor = Theme.textPrimary
        modeBadgeLabel.translatesAutoresizingMaskIntoConstraints = false

        modeBadge.addSubview(modeIconView)
        modeBadge.addSubview(modeBadgeLabel)

        var dismissCfg = UIButton.Configuration.filled()
        dismissCfg.baseBackgroundColor = Theme.surfaceElevated
        dismissCfg.baseForegroundColor = Theme.textSecondary
        dismissCfg.cornerStyle = .capsule
        dismissCfg.image = UIImage(
            systemName: "chevron.down",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 14, weight: .bold)
        )
        dismissButton.configuration = dismissCfg
        dismissButton.accessibilityLabel = "收起播放器"
        dismissButton.translatesAutoresizingMaskIntoConstraints = false
        dismissButton.addTarget(self, action: #selector(didTapDismiss), for: .touchUpInside)

        topBar.addSubview(modeBadge)
        topBar.addSubview(dismissButton)

        segmentedControl.selectedSegmentIndex = 0
        segmentedControl.translatesAutoresizingMaskIntoConstraints = false
        segmentedControl.addTarget(self, action: #selector(didChangeSegment), for: .valueChanged)
        view.addSubview(segmentedControl)

        NSLayoutConstraint.activate([
            topBar.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor, constant: 14),
            topBar.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: Theme.Space.xl),
            topBar.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -Theme.Space.xl),
            topBar.heightAnchor.constraint(equalToConstant: 44),

            modeBadge.leadingAnchor.constraint(equalTo: topBar.leadingAnchor),
            modeBadge.centerYAnchor.constraint(equalTo: topBar.centerYAnchor),
            modeBadge.heightAnchor.constraint(equalToConstant: 32),

            modeIconView.leadingAnchor.constraint(equalTo: modeBadge.leadingAnchor, constant: 5),
            modeIconView.centerYAnchor.constraint(equalTo: modeBadge.centerYAnchor),
            modeIconView.widthAnchor.constraint(equalToConstant: 22),
            modeIconView.heightAnchor.constraint(equalToConstant: 22),

            modeBadgeLabel.leadingAnchor.constraint(equalTo: modeIconView.trailingAnchor, constant: 7),
            modeBadgeLabel.trailingAnchor.constraint(equalTo: modeBadge.trailingAnchor, constant: -11),
            modeBadgeLabel.centerYAnchor.constraint(equalTo: modeBadge.centerYAnchor),

            dismissButton.trailingAnchor.constraint(equalTo: topBar.trailingAnchor),
            dismissButton.centerYAnchor.constraint(equalTo: topBar.centerYAnchor),
            dismissButton.widthAnchor.constraint(equalToConstant: 44),
            dismissButton.heightAnchor.constraint(equalToConstant: 44),

            segmentedControl.topAnchor.constraint(equalTo: topBar.bottomAnchor, constant: Theme.Space.md),
            segmentedControl.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: Theme.Space.xl),
            segmentedControl.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -Theme.Space.xl),
        ])
    }

    private func setupNowPlayingView() {
        nowPlayingContainer.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(nowPlayingContainer)

        artworkShadowBox.translatesAutoresizingMaskIntoConstraints = false
        artworkShadowBox.layer.shadowColor = UIColor.black.cgColor
        artworkShadowBox.layer.shadowOpacity = 0.28
        artworkShadowBox.layer.shadowRadius = 26
        artworkShadowBox.layer.shadowOffset = CGSize(width: 0, height: 14)

        artworkView.applyContinuousCorners(22)
        artworkView.translatesAutoresizingMaskIntoConstraints = false
        artworkShadowBox.addSubview(artworkView)

        let preferredWidth = artworkShadowBox.widthAnchor.constraint(equalToConstant: 260)
        preferredWidth.priority = .defaultHigh
        let preferredTop = artworkShadowBox.topAnchor.constraint(equalTo: nowPlayingContainer.topAnchor, constant: 16)
        preferredTop.priority = .defaultLow

        trackTitleLabel.font = .systemFont(ofSize: 20, weight: .bold)
        trackTitleLabel.textColor = Theme.textPrimary
        trackTitleLabel.textAlignment = .center
        trackTitleLabel.numberOfLines = 2
        trackTitleLabel.translatesAutoresizingMaskIntoConstraints = false

        albumSubtitleLabel.font = Theme.Font.body()
        albumSubtitleLabel.textColor = Theme.textSecondary
        albumSubtitleLabel.textAlignment = .center
        albumSubtitleLabel.numberOfLines = 1
        albumSubtitleLabel.translatesAutoresizingMaskIntoConstraints = false

        scrubber.minimumTrackTintColor = accentColor
        scrubber.maximumTrackTintColor = Theme.hairlineStrong
        scrubber.translatesAutoresizingMaskIntoConstraints = false
        scrubber.addTarget(self, action: #selector(scrubberBegin), for: .touchDown)
        scrubber.addTarget(self, action: #selector(scrubberChanged), for: .valueChanged)
        scrubber.addTarget(self, action: #selector(scrubberEnd), for: [.touchUpInside, .touchUpOutside, .touchCancel])

        elapsedLabel.font = Theme.Font.tabularMeta(size: 12, weight: .medium)
        elapsedLabel.textColor = Theme.textTertiary
        elapsedLabel.translatesAutoresizingMaskIntoConstraints = false

        remainingLabel.font = Theme.Font.tabularMeta(size: 12, weight: .medium)
        remainingLabel.textColor = Theme.textTertiary
        remainingLabel.textAlignment = .right
        remainingLabel.translatesAutoresizingMaskIntoConstraints = false

        // Transport row
        configureTransportIcon(skipBackButton, symbol: "gobackward.15", size: 22, action: #selector(didTapSkipBack))
        configureTransportIcon(prevTrackButton, symbol: "backward.end.fill", size: 22, action: #selector(didTapPrevTrack))
        configureTransportIcon(nextTrackButton, symbol: "forward.end.fill", size: 22, action: #selector(didTapNextTrack))
        configureTransportIcon(skipForwardButton, symbol: "goforward.30", size: 22, action: #selector(didTapSkipForward))

        var playCfg = UIButton.Configuration.filled()
        playCfg.baseBackgroundColor = accentColor
        playCfg.baseForegroundColor = .white
        playCfg.cornerStyle = .capsule
        playCfg.image = UIImage(
            systemName: "pause.fill",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 26, weight: .bold)
        )
        playPauseButton.configuration = playCfg
        playPauseButton.translatesAutoresizingMaskIntoConstraints = false
        playPauseButton.addTarget(self, action: #selector(didTapPlayPause), for: .touchUpInside)

        let transportStack = UIStackView(arrangedSubviews: [
            skipBackButton,
            prevTrackButton,
            playPauseButton,
            nextTrackButton,
            skipForwardButton,
        ])
        transportStack.axis = .horizontal
        transportStack.alignment = .center
        transportStack.distribution = .equalCentering
        transportStack.translatesAutoresizingMaskIntoConstraints = false

        // Bottom utility bar
        configureUtilityButton(speedButton, symbol: "gauge.with.needle", title: "1.0x")
        speedButton.addTarget(self, action: #selector(didTapSpeedCycle), for: .touchUpInside)

        configureUtilityButton(sleepTimerButton, symbol: "moon.zzz", title: "定时")
        sleepTimerButton.showsMenuAsPrimaryAction = true
        rebuildSleepTimerMenu()

        configureUtilityButton(downloadButton, symbol: "arrow.down.circle", title: "下载")
        downloadButton.addTarget(self, action: #selector(didTapDownload), for: .touchUpInside)

        configureUtilityButton(shareButton, symbol: "square.and.arrow.up", title: "分享")
        shareButton.addTarget(self, action: #selector(didTapShare), for: .touchUpInside)

        let utilityStack = UIStackView(arrangedSubviews: [speedButton, sleepTimerButton, downloadButton, shareButton])
        utilityStack.axis = .horizontal
        utilityStack.distribution = .fillEqually
        utilityStack.spacing = Theme.Space.md
        utilityStack.translatesAutoresizingMaskIntoConstraints = false

        nowPlayingContainer.addSubview(artworkShadowBox)
        nowPlayingContainer.addSubview(trackTitleLabel)
        nowPlayingContainer.addSubview(albumSubtitleLabel)
        nowPlayingContainer.addSubview(scrubber)
        nowPlayingContainer.addSubview(elapsedLabel)
        nowPlayingContainer.addSubview(remainingLabel)
        nowPlayingContainer.addSubview(transportStack)
        nowPlayingContainer.addSubview(utilityStack)

        NSLayoutConstraint.activate([
            nowPlayingContainer.topAnchor.constraint(equalTo: segmentedControl.bottomAnchor, constant: Theme.Space.lg),
            nowPlayingContainer.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            nowPlayingContainer.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            nowPlayingContainer.bottomAnchor.constraint(equalTo: view.safeAreaLayoutGuide.bottomAnchor),

            artworkShadowBox.topAnchor.constraint(greaterThanOrEqualTo: nowPlayingContainer.topAnchor, constant: 8),
            preferredTop,
            artworkShadowBox.centerXAnchor.constraint(equalTo: nowPlayingContainer.centerXAnchor),
            preferredWidth,
            artworkShadowBox.widthAnchor.constraint(greaterThanOrEqualToConstant: 140),
            artworkShadowBox.widthAnchor.constraint(lessThanOrEqualToConstant: 260),
            artworkShadowBox.widthAnchor.constraint(lessThanOrEqualTo: nowPlayingContainer.widthAnchor, multiplier: 0.72),
            artworkShadowBox.heightAnchor.constraint(equalTo: artworkShadowBox.widthAnchor),

            artworkView.topAnchor.constraint(equalTo: artworkShadowBox.topAnchor),
            artworkView.leadingAnchor.constraint(equalTo: artworkShadowBox.leadingAnchor),
            artworkView.trailingAnchor.constraint(equalTo: artworkShadowBox.trailingAnchor),
            artworkView.bottomAnchor.constraint(equalTo: artworkShadowBox.bottomAnchor),

            trackTitleLabel.topAnchor.constraint(equalTo: artworkShadowBox.bottomAnchor, constant: 24),
            trackTitleLabel.leadingAnchor.constraint(equalTo: nowPlayingContainer.leadingAnchor, constant: 24),
            trackTitleLabel.trailingAnchor.constraint(equalTo: nowPlayingContainer.trailingAnchor, constant: -24),

            albumSubtitleLabel.topAnchor.constraint(equalTo: trackTitleLabel.bottomAnchor, constant: 6),
            albumSubtitleLabel.leadingAnchor.constraint(equalTo: trackTitleLabel.leadingAnchor),
            albumSubtitleLabel.trailingAnchor.constraint(equalTo: trackTitleLabel.trailingAnchor),

            scrubber.topAnchor.constraint(equalTo: albumSubtitleLabel.bottomAnchor, constant: 24),
            scrubber.leadingAnchor.constraint(equalTo: nowPlayingContainer.leadingAnchor, constant: 24),
            scrubber.trailingAnchor.constraint(equalTo: nowPlayingContainer.trailingAnchor, constant: -24),

            elapsedLabel.topAnchor.constraint(equalTo: scrubber.bottomAnchor, constant: 4),
            elapsedLabel.leadingAnchor.constraint(equalTo: scrubber.leadingAnchor),

            remainingLabel.topAnchor.constraint(equalTo: scrubber.bottomAnchor, constant: 4),
            remainingLabel.trailingAnchor.constraint(equalTo: scrubber.trailingAnchor),

            playPauseButton.widthAnchor.constraint(equalToConstant: 64),
            playPauseButton.heightAnchor.constraint(equalToConstant: 64),

            transportStack.topAnchor.constraint(equalTo: elapsedLabel.bottomAnchor, constant: 18),
            transportStack.leadingAnchor.constraint(equalTo: nowPlayingContainer.leadingAnchor, constant: 28),
            transportStack.trailingAnchor.constraint(equalTo: nowPlayingContainer.trailingAnchor, constant: -28),

            utilityStack.topAnchor.constraint(greaterThanOrEqualTo: transportStack.bottomAnchor, constant: 20),
            utilityStack.leadingAnchor.constraint(equalTo: nowPlayingContainer.leadingAnchor, constant: 24),
            utilityStack.trailingAnchor.constraint(equalTo: nowPlayingContainer.trailingAnchor, constant: -24),
            utilityStack.bottomAnchor.constraint(equalTo: nowPlayingContainer.bottomAnchor, constant: -16),
            utilityStack.heightAnchor.constraint(equalToConstant: 46),
        ])
    }

    private func setupTranscriptView() {
        transcriptScrollView.showsVerticalScrollIndicator = false
        transcriptScrollView.alwaysBounceVertical = true
        transcriptScrollView.contentInset = UIEdgeInsets(top: 12, left: 0, bottom: 36, right: 0)
        transcriptScrollView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(transcriptScrollView)

        transcriptStack.axis = .vertical
        transcriptStack.spacing = Theme.Space.md
        transcriptStack.translatesAutoresizingMaskIntoConstraints = false
        transcriptScrollView.addSubview(transcriptStack)

        NSLayoutConstraint.activate([
            transcriptScrollView.topAnchor.constraint(equalTo: segmentedControl.bottomAnchor, constant: Theme.Space.md),
            transcriptScrollView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            transcriptScrollView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            transcriptScrollView.bottomAnchor.constraint(equalTo: view.bottomAnchor),

            transcriptStack.topAnchor.constraint(equalTo: transcriptScrollView.contentLayoutGuide.topAnchor),
            transcriptStack.leadingAnchor.constraint(equalTo: transcriptScrollView.frameLayoutGuide.leadingAnchor, constant: Theme.Space.xl),
            transcriptStack.trailingAnchor.constraint(equalTo: transcriptScrollView.frameLayoutGuide.trailingAnchor, constant: -Theme.Space.xl),
            transcriptStack.bottomAnchor.constraint(equalTo: transcriptScrollView.contentLayoutGuide.bottomAnchor),
        ])
    }

    private func setupPlaylistView() {
        playlistTableView.backgroundColor = .clear
        playlistTableView.separatorColor = Theme.hairline
        playlistTableView.rowHeight = 60
        playlistTableView.translatesAutoresizingMaskIntoConstraints = false
        playlistTableView.dataSource = self
        playlistTableView.delegate = self
        playlistTableView.register(AudioPlaylistCell.self, forCellReuseIdentifier: AudioPlaylistCell.reuseId)
        view.addSubview(playlistTableView)

        NSLayoutConstraint.activate([
            playlistTableView.topAnchor.constraint(equalTo: segmentedControl.bottomAnchor, constant: Theme.Space.md),
            playlistTableView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            playlistTableView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            playlistTableView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
    }

    private func configureTransportIcon(_ button: UIButton, symbol: String, size: CGFloat, action: Selector) {
        var cfg = UIButton.Configuration.plain()
        cfg.baseForegroundColor = Theme.textPrimary
        cfg.image = UIImage(
            systemName: symbol,
            withConfiguration: UIImage.SymbolConfiguration(pointSize: size, weight: .semibold)
        )
        button.configuration = cfg
        button.translatesAutoresizingMaskIntoConstraints = false
        button.addTarget(self, action: action, for: .touchUpInside)
        NSLayoutConstraint.activate([
            button.widthAnchor.constraint(equalToConstant: 46),
            button.heightAnchor.constraint(equalToConstant: 46),
        ])
    }

    private func configureUtilityButton(_ button: UIButton, symbol: String, title: String) {
        var cfg = UIButton.Configuration.filled()
        cfg.baseBackgroundColor = Theme.surface
        cfg.baseForegroundColor = Theme.textPrimary
        cfg.cornerStyle = .fixed
        cfg.background.cornerRadius = Theme.Radius.control
        cfg.image = UIImage(
            systemName: symbol,
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 13, weight: .semibold)
        )
        cfg.imagePadding = 6
        cfg.attributedTitle = AttributedString(
            title,
            attributes: AttributeContainer([.font: Theme.Font.tabularMeta(size: 13, weight: .semibold)])
        )
        button.configuration = cfg
        button.applyContinuousCorners(Theme.Radius.control)
        button.layer.borderWidth = 1.0 / max(traitCollection.displayScale, 1)
    }

    private func updateUtilityButtonBorders() {
        let border = Theme.hairline.resolvedColor(with: traitCollection).cgColor
        modeBadge.layer.borderColor = border
        speedButton.layer.borderColor = border
        sleepTimerButton.layer.borderColor = border
        downloadButton.layer.borderColor = border
        shareButton.layer.borderColor = border
    }

    private func updateAmbientColors() {
        let mood = store.activeAudio?.card.artworkMood ?? .obsidianEmber
        let palette = MediaArtworkView.palette(for: mood)
        let isDark = traitCollection.userInterfaceStyle == .dark
        let base = Theme.surfacePopover.resolvedColor(with: traitCollection)
        ambientLayer.colors = [
            palette.1.withAlphaComponent(isDark ? 0.34 : 0.14).cgColor,
            base.cgColor,
        ]
    }

    private func updateActiveTabVisibility() {
        nowPlayingContainer.isHidden = activeSegment != 0
        transcriptScrollView.isHidden = activeSegment != 1
        playlistTableView.isHidden = activeSegment != 2
    }

    // MARK: - Sync & Transcript

    private static func badgeText(for mode: ModeID) -> String {
        mode == .ximalaya ? "喜马拉雅 · nyx 云同步" : "\(mode.label) · 收听"
    }

    private func syncFromStore(animateArtwork: Bool) {
        updateAmbientColors()
        updateUtilityButtonBorders()

        guard let track = store.activeAudio else { return }
        downloadButton.isHidden = store.usesMockData || track.card.extra["offlineJobId"] != nil || track.card.isLive
        ModeIcon.apply(track.card.source, to: modeIconView)
        modeBadgeLabel.text = Self.badgeText(for: track.card.source)

        artworkView.configure(
            mood: track.card.artworkMood,
            monogram: "",
            topLeftText: nil,
            showBottomScrim: false,
            coverURL: track.card.coverURL
        )

        trackTitleLabel.text = track.trackTitle
        albumSubtitleLabel.text = "\(track.albumTitle) · \(track.anchor)"

        // A live station has no length to scrub: it says so and keeps the scrubber still.
        let isLiveStream = track.card.isLive && track.durationSec <= 0
        scrubber.isEnabled = !isLiveStream
        if isLiveStream {
            scrubber.value = 0
            elapsedLabel.text = MediaFormat.clock(track.currentSec)
            remainingLabel.text = "直播"
        } else if !isScrubbing {
            scrubber.minimumValue = 0
            scrubber.maximumValue = Float(max(track.durationSec, 1))
            scrubber.value = Float(min(track.currentSec, track.durationSec))
            elapsedLabel.text = MediaFormat.clock(track.currentSec)
            let left = max(0, track.durationSec - track.currentSec)
            remainingLabel.text = "-\(MediaFormat.clock(left))"
        }

        var playCfg = playPauseButton.configuration
        playCfg?.image = UIImage(
            systemName: track.isPlaying ? "pause.fill" : "play.fill",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 26, weight: .bold)
        )
        playPauseButton.configuration = playCfg

        let targetTransform = track.isPlaying ? CGAffineTransform.identity : CGAffineTransform(scaleX: 0.86, y: 0.86)
        let targetOpacity: Float = track.isPlaying ? 0.28 : 0.12
        if animateArtwork {
            UIView.animate(withDuration: 0.38, delay: 0, usingSpringWithDamping: 0.72, initialSpringVelocity: 0.4) {
                self.artworkShadowBox.transform = targetTransform
                self.artworkShadowBox.layer.shadowOpacity = targetOpacity
            }
        } else {
            artworkShadowBox.transform = targetTransform
            artworkShadowBox.layer.shadowOpacity = targetOpacity
        }

        var spCfg = speedButton.configuration
        spCfg?.attributedTitle = AttributedString(
            formatSpeed(track.speed),
            attributes: AttributeContainer([.font: Theme.Font.tabularMeta(size: 13, weight: .semibold)])
        )
        speedButton.configuration = spCfg

        refreshSleepButtonTitle()
        rebuildTranscript(for: track)
        playlistTableView.reloadData()
    }

    private func rebuildTranscript(for track: AudioTrackState) {
        guard !track.transcriptLines.isEmpty else {
            guard renderedTranscript?.lines != [] else { return }
            renderedTranscript = ([], 0)
            transcriptStack.arrangedSubviews.forEach { $0.removeFromSuperview() }
            let empty = UILabel()
            empty.text = "当前节目暂无逐字文稿"
            empty.font = Theme.Font.body()
            empty.textColor = Theme.textTertiary
            empty.textAlignment = .center
            empty.heightAnchor.constraint(greaterThanOrEqualToConstant: 160).isActive = true
            transcriptStack.addArrangedSubview(empty)
            return
        }

        let parsed: [(seconds: Int, stamp: String, text: String)] = track.transcriptLines.map { line in
            let parts = line.split(separator: " ", maxSplits: 1, omittingEmptySubsequences: true)
            if parts.count == 2 {
                let stamp = String(parts[0])
                let sec = parseTimestamp(stamp)
                return (sec, stamp, String(parts[1]).trimmingCharacters(in: .whitespaces))
            }
            return (0, "00:00", line)
        }

        var activeIndex = 0
        for (idx, row) in parsed.enumerated() {
            if track.currentSec >= row.seconds {
                activeIndex = idx
            }
        }
        if let rendered = renderedTranscript, rendered.lines == track.transcriptLines, rendered.active == activeIndex { return }
        renderedTranscript = (track.transcriptLines, activeIndex)
        transcriptStack.arrangedSubviews.forEach { $0.removeFromSuperview() }

        for (idx, row) in parsed.enumerated() {
            let isActive = idx == activeIndex
            let card = UIControl()
            card.backgroundColor = isActive ? accentColor.withAlphaComponent(0.12) : Theme.surface
            card.applyContinuousCorners(14)
            card.layer.borderWidth = isActive ? 1.5 : 1.0 / max(traitCollection.displayScale, 1)
            card.layer.borderColor = (isActive ? accentColor : Theme.hairline)
                .resolvedColor(with: traitCollection).cgColor
            card.tag = row.seconds
            card.addTarget(self, action: #selector(didTapTranscriptLine(_:)), for: .touchUpInside)

            let stampPill = PillBadgeView()
            stampPill.isUserInteractionEnabled = false
            stampPill.configure(
                text: row.stamp,
                fill: isActive ? accentColor : Theme.surfaceElevated,
                ink: isActive ? .white : Theme.textSecondary
            )
            stampPill.translatesAutoresizingMaskIntoConstraints = false

            let textLabel = UILabel()
            textLabel.text = row.text
            textLabel.font = isActive ? .systemFont(ofSize: 16, weight: .semibold) : Theme.Font.body()
            textLabel.textColor = isActive ? Theme.textPrimary : Theme.textSecondary
            textLabel.numberOfLines = 0
            textLabel.isUserInteractionEnabled = false
            textLabel.translatesAutoresizingMaskIntoConstraints = false

            card.addSubview(stampPill)
            card.addSubview(textLabel)

            NSLayoutConstraint.activate([
                stampPill.topAnchor.constraint(equalTo: card.topAnchor, constant: 14),
                stampPill.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 14),

                textLabel.topAnchor.constraint(equalTo: stampPill.bottomAnchor, constant: 8),
                textLabel.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 14),
                textLabel.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -14),
                textLabel.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -14),
            ])
            transcriptStack.addArrangedSubview(card)
        }
    }

    private func parseTimestamp(_ text: String) -> Int {
        let comps = text.split(separator: ":").compactMap { Int($0) }
        if comps.count == 2 {
            return comps[0] * 60 + comps[1]
        }
        if comps.count == 3 {
            return comps[0] * 3600 + comps[1] * 60 + comps[2]
        }
        return 0
    }

    private func rebuildSleepTimerMenu() {
        let options: [(title: String, minutes: Int?)] = [
            ("关闭定时", nil),
            ("15 分钟后停止", 15),
            ("30 分钟后停止", 30),
            ("45 分钟后停止", 45),
            ("60 分钟后停止", 60),
        ]
        let actions = options.map { item in
            UIAction(
                title: item.title,
                state: store.settings.sleepTimerMinutes == item.minutes ? .on : .off
            ) { [weak self] _ in
                guard let self else { return }
                self.store.settings.sleepTimerMinutes = item.minutes
                self.refreshSleepButtonTitle()
                self.rebuildSleepTimerMenu()
                if let m = item.minutes {
                    ToastPresenter.show("已设定 \(m) 分钟后自动暂停", in: self)
                } else {
                    ToastPresenter.show("已关闭定时停止", in: self)
                }
            }
        }
        sleepTimerButton.menu = UIMenu(title: "定时关闭", children: actions)
    }

    private func refreshSleepButtonTitle() {
        var cfg = sleepTimerButton.configuration
        if let mins = store.settings.sleepTimerMinutes {
            cfg?.attributedTitle = AttributedString(
                "\(mins)分",
                attributes: AttributeContainer([.font: Theme.Font.tabularMeta(size: 13, weight: .semibold)])
            )
            cfg?.baseForegroundColor = accentColor
        } else {
            cfg?.attributedTitle = AttributedString(
                "定时",
                attributes: AttributeContainer([.font: Theme.Font.tabularMeta(size: 13, weight: .semibold)])
            )
            cfg?.baseForegroundColor = Theme.textPrimary
        }
        sleepTimerButton.configuration = cfg
    }

    private func formatSpeed(_ value: Float) -> String {
        if abs(value - 1.0) < 0.01 { return "1.0x" }
        if abs(value - 2.0) < 0.01 { return "2.0x" }
        return String(format: "%.2gx", value)
    }

    // MARK: - Actions

    @objc private func handleAudioDidChange() {
        syncFromStore(animateArtwork: true)
    }

    @objc private func didTapDismiss() {
        dismiss(animated: true)
    }

    @objc private func didChangeSegment() {
        activeSegment = segmentedControl.selectedSegmentIndex
        updateActiveTabVisibility()
    }

    @objc private func didTapPlayPause() {
        store.toggleAudioPlayPause()
    }

    @objc private func didTapSkipBack() {
        guard let track = store.activeAudio else { return }
        store.updateAudioProgress(seconds: max(0, track.currentSec - 15))
    }

    @objc private func didTapSkipForward() {
        guard let track = store.activeAudio else { return }
        store.updateAudioProgress(seconds: min(track.durationSec, track.currentSec + 30))
    }

    @objc private func didTapPrevTrack() {
        guard let track = store.activeAudio else { return }
        let prev = max(0, track.currentIndex - 1)
        store.selectAudioEpisode(index: prev)
    }

    @objc private func didTapNextTrack() {
        guard let track = store.activeAudio else { return }
        let next = min(track.playlist.count - 1, track.currentIndex + 1)
        store.selectAudioEpisode(index: next)
    }

    @objc private func didTapSpeedCycle() {
        guard let track = store.activeAudio else { return }
        let speeds: [Float] = [0.8, 1.0, 1.25, 1.5, 2.0]
        let idx = speeds.firstIndex(where: { abs($0 - track.speed) < 0.05 }) ?? 1
        let nextSpeed = speeds[(idx + 1) % speeds.count]
        store.updateAudioSpeed(nextSpeed)
        ToastPresenter.show("音频倍速：\(formatSpeed(nextSpeed))", in: self)
    }

    /// Queues the episode playing now (POST /api/v1/downloads).
    @objc private func didTapDownload() {
        guard let track = store.activeAudio else { return }
        let episode = track.playlist.indices.contains(track.currentIndex) ? track.playlist[track.currentIndex] : nil
        Task { [weak self] in
            do {
                try await self?.store.enqueueDownload(
                    for: track.card, episodeIndex: episode?.index ?? track.currentIndex, episodeId: episode?.id ?? ""
                )
                guard let self else { return }
                ToastPresenter.show("已加入离线下载", in: self)
            } catch {
                guard let self else { return }
                ToastPresenter.show("下载失败：\(PlaybackEngine.message(for: error))", in: self)
            }
        }
    }

    @objc private func didTapShare() {
        guard let track = store.activeAudio else { return }
        let text = "正在收听《\(track.albumTitle)》\(track.trackTitle) · \(track.anchor)"
        let activity = UIActivityViewController(activityItems: [text], applicationActivities: nil)
        activity.popoverPresentationController?.sourceView = shareButton
        activity.popoverPresentationController?.sourceRect = shareButton.bounds
        present(activity, animated: true)
    }

    @objc private func didTapTranscriptLine(_ sender: UIControl) {
        store.updateAudioProgress(seconds: sender.tag)
        ToastPresenter.show("已定位至 \(MediaFormat.clock(sender.tag))", in: self)
    }

    @objc private func scrubberBegin() {
        isScrubbing = true
    }

    @objc private func scrubberChanged() {
        guard let track = store.activeAudio else { return }
        let sec = Int(scrubber.value)
        elapsedLabel.text = MediaFormat.clock(sec)
        remainingLabel.text = "-\(MediaFormat.clock(max(0, track.durationSec - sec)))"
    }

    @objc private func scrubberEnd() {
        isScrubbing = false
        store.updateAudioProgress(seconds: Int(scrubber.value))
    }
}

// MARK: - Playlist TableView

extension AudioPlayerViewController: UITableViewDataSource, UITableViewDelegate {

    func tableView(_ tableView: UITableView, numberOfRowsInSection section: Int) -> Int {
        store.activeAudio?.playlist.count ?? 0
    }

    func tableView(_ tableView: UITableView, cellForRowAt indexPath: IndexPath) -> UITableViewCell {
        let cell = tableView.dequeueReusableCell(withIdentifier: AudioPlaylistCell.reuseId, for: indexPath) as! AudioPlaylistCell
        if let track = store.activeAudio, track.playlist.indices.contains(indexPath.row) {
            let item = track.playlist[indexPath.row]
            cell.configure(
                item: item,
                isCurrent: indexPath.row == track.currentIndex,
                isPlaying: track.isPlaying,
                accent: accentColor
            )
        }
        return cell
    }

    func tableView(_ tableView: UITableView, didSelectRowAt indexPath: IndexPath) {
        tableView.deselectRow(at: indexPath, animated: true)
        store.selectAudioEpisode(index: indexPath.row)
    }
}

@MainActor
private final class AudioPlaylistCell: UITableViewCell {
    static let reuseId = "AudioPlaylistCell"

    private let indexLabel = UILabel()
    private let playingIcon = UIImageView()
    private let titleLabel = UILabel()
    private let badgePill = PillBadgeView()
    private let durationLabel = UILabel()

    override init(style: UITableViewCell.CellStyle, reuseIdentifier: String?) {
        super.init(style: style, reuseIdentifier: reuseIdentifier)
        backgroundColor = .clear
        selectionStyle = .default

        indexLabel.font = Theme.Font.tabularMeta(size: 13, weight: .semibold)
        indexLabel.textColor = Theme.textTertiary
        indexLabel.textAlignment = .center
        indexLabel.translatesAutoresizingMaskIntoConstraints = false

        playingIcon.image = UIImage(
            systemName: "waveform",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 14, weight: .bold)
        )
        playingIcon.isHidden = true
        playingIcon.translatesAutoresizingMaskIntoConstraints = false

        titleLabel.font = .systemFont(ofSize: 15, weight: .medium)
        titleLabel.textColor = Theme.textPrimary
        titleLabel.numberOfLines = 1
        titleLabel.translatesAutoresizingMaskIntoConstraints = false

        badgePill.translatesAutoresizingMaskIntoConstraints = false
        badgePill.isHidden = true

        durationLabel.font = Theme.Font.tabularMeta(size: 12, weight: .regular)
        durationLabel.textColor = Theme.textTertiary
        durationLabel.translatesAutoresizingMaskIntoConstraints = false

        contentView.addSubview(indexLabel)
        contentView.addSubview(playingIcon)
        contentView.addSubview(titleLabel)
        contentView.addSubview(badgePill)
        contentView.addSubview(durationLabel)

        NSLayoutConstraint.activate([
            indexLabel.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: 20),
            indexLabel.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
            indexLabel.widthAnchor.constraint(equalToConstant: 26),

            playingIcon.centerXAnchor.constraint(equalTo: indexLabel.centerXAnchor),
            playingIcon.centerYAnchor.constraint(equalTo: indexLabel.centerYAnchor),

            titleLabel.leadingAnchor.constraint(equalTo: indexLabel.trailingAnchor, constant: 10),
            titleLabel.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
            titleLabel.trailingAnchor.constraint(lessThanOrEqualTo: badgePill.leadingAnchor, constant: -8),

            badgePill.trailingAnchor.constraint(equalTo: durationLabel.leadingAnchor, constant: -8),
            badgePill.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            durationLabel.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -20),
            durationLabel.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(item: EpisodeItem, isCurrent: Bool, isPlaying: Bool, accent: UIColor) {
        indexLabel.text = String(format: "%02d", item.index + 1)
        indexLabel.isHidden = isCurrent
        playingIcon.isHidden = !isCurrent
        playingIcon.tintColor = accent
        playingIcon.image = UIImage(
            systemName: isPlaying ? "waveform" : "pause.fill",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 13, weight: .bold)
        )

        titleLabel.text = item.title
        titleLabel.textColor = isCurrent ? accent : Theme.textPrimary
        titleLabel.font = .systemFont(ofSize: 15, weight: isCurrent ? .semibold : .medium)

        if !item.badge.isEmpty {
            badgePill.isHidden = false
            badgePill.configure(text: item.badge, fill: accent.withAlphaComponent(0.14), ink: accent)
        } else {
            badgePill.isHidden = true
        }

        durationLabel.text = MediaFormat.clock(item.durationSec)
    }
}
