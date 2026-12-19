import UIKit

/// Mode-aware primary discover & browse screen pairing a full-screen inline swipe engine
/// (`抖音 推荐`, `TikTok For You`, `红果 刷剧`) with a Netflix & Apple TV inspired cinematic
/// browse showcase across all 11 platforms.
@MainActor
final class BrowseViewController: UIViewController {

    private enum BrowseSection {
        case cinematicHero(items: [MediaCard])
        /// The page's server filter groups, one chip row each; folded, only the first row shows.
        case filterBar(groups: [FilterGroupItem], expanded: Bool)
        case status(BrowseStatus)
        case diskRows([DiskRow])
        case multiLiveCallout
        case continueResume(card: MediaCard)
        case rankedTop10(title: String, items: [MediaCard])
        case shelf(MediaShelf)
        case shortGrid(title: String?, items: [MediaCard])
        case posterGrid(title: String?, items: [MediaCard], aspect: MediaAspect)
        case hongguoCompactRows(title: String?, items: [MediaCard])
        case landscapeGrid(title: String?, items: [MediaCard])
        case liveGrid(title: String?, items: [MediaCard])
        case bookRows(title: String?, items: [MediaCard])
        case audioRows(title: String?, items: [MediaCard])
        /// A note community's two columns, each card at its cover's own shape.
        case waterfall(title: String?, items: [MediaCard])
        case tvboxSources(items: [TvboxSourceItem])

        var itemCount: Int {
            switch self {
            case .cinematicHero(let items): return items.count
            case .filterBar(let groups, let expanded): return expanded ? groups.count : min(groups.count, 1)
            case .status: return 1
            case .diskRows(let rows): return rows.count
            case .multiLiveCallout: return 1
            case .continueResume: return 1
            case .rankedTop10(_, let items): return items.count
            case .shelf(let shelf): return shelf.items.count
            case .shortGrid(_, let items): return items.count
            case .posterGrid(_, let items, _): return items.count
            case .hongguoCompactRows(_, let items): return items.count
            case .landscapeGrid(_, let items): return items.count
            case .liveGrid(_, let items): return items.count
            case .bookRows(_, let items): return items.count
            case .audioRows(_, let items): return items.count
            case .waterfall(_, let items): return items.count
            case .tvboxSources(let items): return items.count
            }
        }

        var headerInfo: (title: String, subtitle: String)? {
            switch self {
            case .rankedTop10(let title, _):
                return (title, "")
            case .shelf(let shelf):
                return (shelf.title, "")
            case .shortGrid(let title, _),
                 .posterGrid(let title, _, _),
                 .hongguoCompactRows(let title, _),
                 .landscapeGrid(let title, _),
                 .liveGrid(let title, _),
                 .bookRows(let title, _),
                 .audioRows(let title, _),
                 .waterfall(let title, _):
                guard let title, !title.isEmpty else { return nil }
                return (title, "")
            case .tvboxSources:
                return ("已挂载片源与网盘", "")
            case .diskRows:
                return ("网盘", "")
            case .cinematicHero, .filterBar, .status, .multiLiveCallout, .continueResume:
                return nil
            }
        }

        func card(at index: Int) -> MediaCard? {
            switch self {
            case .cinematicHero(let items),
                 .rankedTop10(_, let items),
                 .shortGrid(_, let items),
                 .posterGrid(_, let items, _),
                 .hongguoCompactRows(_, let items),
                 .landscapeGrid(_, let items),
                 .liveGrid(_, let items),
                 .bookRows(_, let items),
                 .audioRows(_, let items),
                 .waterfall(_, let items):
                return items.indices.contains(index) ? items[index] : nil
            case .continueResume(let card):
                return index == 0 ? card : nil
            case .shelf(let shelf):
                return shelf.items.indices.contains(index) ? shelf.items[index] : nil
            case .filterBar, .status, .diskRows, .multiLiveCallout, .tvboxSources:
                return nil
            }
        }

        var playlist: [MediaCard] {
            switch self {
            case .cinematicHero(let items),
                 .rankedTop10(_, let items),
                 .shortGrid(_, let items),
                 .posterGrid(_, let items, _),
                 .hongguoCompactRows(_, let items),
                 .landscapeGrid(_, let items),
                 .liveGrid(_, let items),
                 .bookRows(_, let items),
                 .audioRows(_, let items),
                 .waterfall(_, let items):
                return items
            case .continueResume(let card):
                return [card]
            case .shelf(let shelf):
                return shelf.items
            case .filterBar, .status, .diskRows, .multiLiveCallout, .tvboxSources:
                return []
            }
        }

        var isHorizontallyScrollable: Bool {
            switch self {
            case .cinematicHero, .filterBar, .rankedTop10, .shelf:
                return true
            default:
                return false
            }
        }
    }

    /// Height under a note's cover: two title lines, the author row and their spacing.
    static let waterfallTextHeight: CGFloat = 66

    /// One group holding every card of a waterfall: each goes under the shortest column, as tall
    /// as its cover's shape at the column's width plus its text.
    static func waterfallGroup(ratios: [CGFloat], columns: Int, width: CGFloat, gutter: CGFloat) -> NSCollectionLayoutGroup {
        let frames = waterfallFrames(ratios: ratios, columns: columns, width: width, gutter: gutter)
        let height = max(frames.map(\.maxY).max() ?? 1, 1)
        return NSCollectionLayoutGroup.custom(
            layoutSize: NSCollectionLayoutSize(widthDimension: .absolute(width), heightDimension: .absolute(height))
        ) { _ in frames.map { NSCollectionLayoutGroupCustomItem(frame: $0) } }
    }

    static func waterfallFrames(ratios: [CGFloat], columns: Int, width: CGFloat, gutter: CGFloat) -> [CGRect] {
        let count = max(columns, 1)
        let columnWidth = max((width - gutter * CGFloat(count - 1)) / CGFloat(count), 1)
        var heights = Array(repeating: CGFloat(0), count: count)
        return ratios.map { ratio in
            let column = heights.indices.min { heights[$0] < heights[$1] } ?? 0
            let itemHeight = columnWidth / max(ratio, 0.01) + waterfallTextHeight
            let frame = CGRect(x: CGFloat(column) * (columnWidth + gutter), y: heights[column], width: columnWidth, height: itemHeight)
            heights[column] += itemHeight + gutter * 1.5
            return frame
        }
    }

    /// How a mode's browse page is composed, from what the mode serves and how it lays out.
    enum BrowseStyle: Equatable {
        case hongguo, liveHub, shortVideo, landscape, poster, waterfall, books, audio

        static func of(_ mode: ModeID, firstAspect: MediaAspect?) -> BrowseStyle {
            // 红果 and 聚合直播 keep their own pages (compact rows, multi-room grid).
            if mode == .hongguo { return .hongguo }
            if mode == .live { return .liveHub }
            if mode.isWaterfallLayout { return .waterfall }
            switch mode.content {
            case .shortVideo: return .shortVideo
            case .reader: return .books
            case .audio: return .audio
            case .drama: return .poster
            case .video: return mode.group == .videoCommunity || firstAspect == .landscape ? .landscape : .poster
            }
        }
    }

    /// What the feed area says when it has no cards to show, or below the cards while the next page loads.
    fileprivate enum BrowseStatus {
        case loading
        case loadingMore
        case empty(String)
        case failed(message: String, action: CoreErrorAction)
    }

    private enum DiskRow {
        case up(title: String)
        case disk(MediaCard)
        case entry(DiskEntryItem)
    }

    /// One page sequence of a channel under one filter.
    private struct FeedKey: Hashable {
        let mode: ModeID
        let channelId: String
        let filter: [String: String]
    }

    private struct FeedState {
        var hero: MediaCard?
        var shelves: [MediaShelf] = []
        var items: [MediaCard] = []
        /// How many cards the first page brought: what a Top 10 rail is decided on, so loading
        /// more never makes one appear over the grid.
        var firstPageCount = 0
        var filters: [FilterGroupItem] = []
        var nextCursor = ""
        var hasMore = false
        var isLoading = false
        var error: (any Error)?

        func snapshot(for key: FeedKey) -> FeedSnapshot {
            FeedSnapshot(mode: key.mode, channelId: key.channelId, hero: hero, filterChips: [], shelves: shelves, gridItems: items)
        }
    }

    /// A cloud drive folder being browsed in MyTV's 网盘 channel.
    private struct DiskLocation {
        let sourceId: String
        let name: String
        let path: String
        var entries: [DiskEntryItem] = []
        var isLoading = true
        var error: (any Error)?
    }

    private let store: AppStore
    private let router: AppRouting

    private var channels: [ChannelTab] = []
    private var channelsError: (any Error)?
    private var channelsTask: Task<Void, Never>?
    private var sections: [BrowseSection] = []
    /// The chosen value per filter group key; reset when the channel changes.
    private var selectedFilter: [String: String] = [:]
    /// The filter rows past the first are open; reset with `selectedFilter`.
    private var filtersExpanded = false
    private var feedStates: [FeedKey: FeedState] = [:]
    private var feedTasks: [FeedKey: Task<Void, Never>] = [:]
    private var diskStack: [DiskLocation] = []
    private var diskTask: Task<Void, Never>?
    private var renderedMode: ModeID?
    private var renderedChannelId: String?
    private var isViewVisible = false
    private var needsLibraryRefreshOnAppear = false
    private var lastImmersiveTopWidth: CGFloat = 0
    /// Modes whose compact resume strip the user dismissed for this session.
    private var dismissedResumeModes: Set<ModeID> = []

    // Scroll-driven Apple TV browse top bar state (0 = transparent over full-bleed Hero, 1 = frosted canvas)
    private var headerSolidProgress: CGFloat = 0
    private var lastAppliedStatusBarLight = true

    // Presentation B: Unified transparent-to-frosted floating browse header
    private let browseHeaderView = UIView()
    private let browseHeaderTopScrim = TopGradientScrimView()
    private let browseHeaderBlurView = UIVisualEffectView(effect: UIBlurEffect(style: .systemChromeMaterial))
    private let browseHeaderCanvasTint = UIView()
    private let browseHeaderHairline = UIView()
    private let browseTopRow = UIView()
    private let browseModePill = FloatingModePillButton()
    private let browseRightActionsStack = UIStackView()
    private let browseQuickActionButton = FloatingHeaderActionButton()
    private let browseSearchButton = FloatingHeaderActionButton()
    private var channelCollectionView: UICollectionView!

    private var collectionView: UICollectionView!
    private let refreshControl = UIRefreshControl()
    private let bottomTabVeilView = BottomTabVeilView()

    // Presentation A: Immersive full-screen swipe mode chrome & embedded child
    private let immersiveContainerView = UIView()
    /// Covers the swipe area while its first page loads or after it failed.
    private let immersiveStatusView = BrowseStatusView()
    private var embeddedSwipeVC: ShortFeedViewController?
    private var embeddedPageIndexByKey: [FeedKey: Int] = [:]
    private var embeddedKey: FeedKey?
    private var embeddedLeadingItemKey: String?
    private var pendingEmbeddedResetKey: FeedKey?
    private var isEmbeddedCleanScreen = false
    private let immersiveTopScrim = TopGradientScrimView()
    private let immersiveTopBar = UIView()
    private let immersiveModePill = ImmersiveModePillButton()
    private var immersiveChannelCollectionView: UICollectionView!
    private let immersiveSearchButton = UIButton(type: .system)

    // Horizontal browse channel-switch swipe gestures (disabled on orthogonal shelves)
    private var channelSwipeLeftGesture: UISwipeGestureRecognizer!
    private var channelSwipeRightGesture: UISwipeGestureRecognizer!

    private var activeChannel: ChannelTab? {
        let activeId = store.activeChannelId(for: store.activeMode)
        return channels.first(where: { $0.id == activeId }) ?? channels.first
    }

    private var isShowingImmersiveSwipe: Bool {
        activeChannel?.kind.isImmersiveSwipe == true
    }

    private var hasCinematicHero: Bool {
        guard case .cinematicHero(let items) = sections.first else { return false }
        return !items.isEmpty
    }

    private var mainShell: MainShellController? {
        var current: UIViewController? = parent
        while let candidate = current {
            if let shell = candidate as? MainShellController {
                return shell
            }
            current = candidate.parent
        }
        return view.window?.rootViewController as? MainShellController
    }

    override var preferredStatusBarStyle: UIStatusBarStyle {
        if isShowingImmersiveSwipe {
            return .lightContent
        }
        if hasCinematicHero && headerSolidProgress < 0.55 {
            return .lightContent
        }
        return .default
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
        view.backgroundColor = Theme.canvas
        navigationItem.largeTitleDisplayMode = .never

        setupFeedCollectionView()
        setupBottomTabVeil()
        setupFloatingBrowseHeader()
        setupImmersiveSwipeChrome()
        reloadForActiveMode(scrollToTop: false)

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: BrowseViewController, _) in
            self.updateBrowseHeaderActions()
            self.updateBrowseHeaderAppearance(progress: self.headerSolidProgress, force: true)
            self.bottomTabVeilView.updateColors()
        }
        registerForTraitChanges([UITraitHorizontalSizeClass.self]) { (self: BrowseViewController, _) in
            self.updateBottomTabVeilVisibility()
        }

        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleModeDidChange),
            name: .myDouyinModeDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleSettingsDidChange),
            name: .myDouyinSettingsDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleAudioDidChange),
            name: .myDouyinAudioDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleLibraryDidChange),
            name: .myDouyinLibraryDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleAuthDidChange),
            name: .myDouyinAuthDidChange,
            object: store
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleHongguoDidSync),
            name: .myDouyinHongguoDidSync,
            object: store
        )
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        isViewVisible = true
        syncWithStoreIfNeeded()
        if needsLibraryRefreshOnAppear {
            needsLibraryRefreshOnAppear = false
            if !isShowingImmersiveSwipe {
                reloadFeedContent(scrollToTop: false)
            }
        } else {
            refreshVisibleHeroCollectionStates()
        }
        syncPresentationChrome(animated: animated)
        refreshBottomOverlayInset()
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        syncPresentationChrome(animated: false)
        updateCollectionViewInsets()
        refreshBottomOverlayInset()
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        isViewVisible = false
        mainShell?.setCleanScreenChromeHidden(false, animated: false)
        mainShell?.setImmersiveDarkChrome(false)
        if let nav = navigationController, nav.topViewController !== self {
            nav.setNavigationBarHidden(false, animated: animated)
        }
    }

    override func viewSafeAreaInsetsDidChange() {
        super.viewSafeAreaInsetsDidChange()
        updateCollectionViewInsets()
        refreshBottomOverlayInset()
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        let topWidth = immersiveChannelCollectionView.bounds.width
        if topWidth > 0 && abs(topWidth - lastImmersiveTopWidth) > 0.5 {
            lastImmersiveTopWidth = topWidth
            immersiveChannelCollectionView.collectionViewLayout.invalidateLayout()
        }
        updateCollectionViewInsets()
        refreshBottomOverlayInset()
        updateEdgeFade(channelCollectionView)
        updateEdgeFade(immersiveChannelCollectionView)
    }

    /// Fades a tab strip's edge where titles run on past it, so a cut title reads as "more this way".
    private func updateEdgeFade(_ strip: UICollectionView) {
        let mask: CAGradientLayer
        if let existing = strip.layer.mask as? CAGradientLayer {
            mask = existing
        } else {
            mask = CAGradientLayer()
            mask.startPoint = CGPoint(x: 0, y: 0.5)
            mask.endPoint = CGPoint(x: 1, y: 0.5)
            strip.layer.mask = mask
        }
        let width = max(strip.bounds.width, 1)
        let fade = min(18 / width, 0.25)
        let clippedLeft = strip.contentOffset.x > 1
        let clippedRight = strip.contentOffset.x + width < strip.contentSize.width - 1
        let solid = UIColor.black.cgColor
        mask.colors = [clippedLeft ? UIColor.clear.cgColor : solid, solid, solid, clippedRight ? UIColor.clear.cgColor : solid]
        mask.locations = [0, NSNumber(value: fade), NSNumber(value: 1 - fade), 1]
        // The mask lives in the scroll view's bounds, which move as it scrolls.
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        mask.frame = strip.bounds
        CATransaction.commit()
    }

    /// Synchronizes active mode/channel from `AppStore` when switched externally (e.g. shortcuts / deep links).
    func syncWithStoreIfNeeded() {
        let currentMode = store.activeMode
        let currentChannelId = store.activeChannelId(for: currentMode)
        if renderedMode != currentMode || renderedChannelId != currentChannelId {
            reloadForActiveMode(scrollToTop: false)
        } else {
            syncPresentationChrome(animated: false)
        }
    }

    private var embeddedBottomOverlayClearance: CGFloat {
        if isShowingImmersiveSwipe && traitCollection.horizontalSizeClass != .regular {
            return 0
        }
        return mainShell?.compactTabBarClearance ?? 0
    }

    /// Updates the embedded swipe stream's bottom overlay clearance (Tab Bar / Mini Audio Bar).
    func refreshBottomOverlayInset() {
        if let swipeVC = embeddedSwipeVC {
            let clearance = embeddedBottomOverlayClearance
            if abs(swipeVC.bottomOverlayInset - clearance) > 0.5 {
                swipeVC.bottomOverlayInset = clearance
            }
        }
        updateCollectionViewInsets()
    }

    /// Called by `MainShellController` when the user taps the already-selected Discover tab:
    /// refreshes at index 0 or scrolls back to the first item in embedded swipe feeds, and scrolls
    /// to top or refreshes in browse grids.
    func scrollToTopOrRefreshActiveFeed() {
        guard isViewLoaded else { return }
        if isShowingImmersiveSwipe {
            guard let swipeVC = embeddedSwipeVC else {
                if let key = currentFeedKey {
                    pendingEmbeddedResetKey = key
                    loadFeed(key, reset: true)
                }
                return
            }
            if swipeVC.currentPageIndex == 0 {
                if let key = currentFeedKey {
                    UIImpactFeedbackGenerator(style: .medium).impactOccurred()
                    pendingEmbeddedResetKey = key
                    swipeVC.beginPullToRefreshVisual()
                    loadFeed(key, reset: true)
                }
            } else {
                UIImpactFeedbackGenerator(style: .light).impactOccurred()
                swipeVC.scrollToPage(0, animated: true)
            }
        } else {
            let topOffsetY = -collectionView.contentInset.top
            if collectionView.contentOffset.y > topOffsetY + 20 {
                UIImpactFeedbackGenerator(style: .light).impactOccurred()
                collectionView.setContentOffset(CGPoint(x: 0, y: topOffsetY), animated: true)
            } else {
                if !refreshControl.isRefreshing {
                    refreshControl.beginRefreshing()
                    let refreshOffset = CGPoint(x: 0, y: topOffsetY - refreshControl.bounds.height)
                    collectionView.setContentOffset(refreshOffset, animated: true)
                }
                handlePullToRefresh()
            }
        }
    }

    // MARK: - Presentation B: Floating Transparent-to-Frosted Top Bar

    private func setupFloatingBrowseHeader() {
        browseHeaderView.backgroundColor = .clear
        browseHeaderView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(browseHeaderView)

        browseHeaderTopScrim.isUserInteractionEnabled = false
        browseHeaderTopScrim.translatesAutoresizingMaskIntoConstraints = false
        browseHeaderView.addSubview(browseHeaderTopScrim)

        browseHeaderBlurView.alpha = 0
        browseHeaderBlurView.isUserInteractionEnabled = false
        browseHeaderBlurView.translatesAutoresizingMaskIntoConstraints = false
        browseHeaderView.addSubview(browseHeaderBlurView)

        browseHeaderCanvasTint.backgroundColor = Theme.canvas.withAlphaComponent(0.76)
        browseHeaderCanvasTint.alpha = 0
        browseHeaderCanvasTint.isUserInteractionEnabled = false
        browseHeaderCanvasTint.translatesAutoresizingMaskIntoConstraints = false
        browseHeaderView.addSubview(browseHeaderCanvasTint)

        browseHeaderHairline.backgroundColor = Theme.hairline
        browseHeaderHairline.alpha = 0
        browseHeaderHairline.isUserInteractionEnabled = false
        browseHeaderHairline.translatesAutoresizingMaskIntoConstraints = false
        browseHeaderView.addSubview(browseHeaderHairline)

        browseTopRow.backgroundColor = .clear
        browseTopRow.translatesAutoresizingMaskIntoConstraints = false
        browseHeaderView.addSubview(browseTopRow)

        browseModePill.addTarget(self, action: #selector(didTapModeSwitcher), for: .touchUpInside)
        browseModePill.setContentHuggingPriority(.required, for: .horizontal)
        browseModePill.setContentCompressionResistancePriority(.defaultHigh, for: .horizontal)
        browseModePill.translatesAutoresizingMaskIntoConstraints = false
        browseTopRow.addSubview(browseModePill)

        browseQuickActionButton.addTarget(self, action: #selector(didTapModeQuickAction), for: .touchUpInside)
        browseSearchButton.addTarget(self, action: #selector(didTapSearch), for: .touchUpInside)

        browseSearchButton.configure(symbolName: "magnifyingglass", title: nil)
        browseSearchButton.accessibilityLabel = "搜索"

        browseRightActionsStack.axis = .horizontal
        browseRightActionsStack.alignment = .center
        browseRightActionsStack.spacing = 8
        browseRightActionsStack.addArrangedSubview(browseQuickActionButton)
        browseRightActionsStack.addArrangedSubview(browseSearchButton)
        browseRightActionsStack.setContentHuggingPriority(.required, for: .horizontal)
        browseRightActionsStack.setContentCompressionResistancePriority(.required, for: .horizontal)
        browseRightActionsStack.translatesAutoresizingMaskIntoConstraints = false
        browseTopRow.addSubview(browseRightActionsStack)

        let channelLayout = UICollectionViewFlowLayout()
        channelLayout.scrollDirection = .horizontal
        channelLayout.minimumInteritemSpacing = 12
        channelLayout.minimumLineSpacing = 12

        channelCollectionView = UICollectionView(frame: .zero, collectionViewLayout: channelLayout)
        channelCollectionView.backgroundColor = .clear
        channelCollectionView.showsHorizontalScrollIndicator = false
        channelCollectionView.dataSource = self
        channelCollectionView.delegate = self
        channelCollectionView.register(ChannelTabCell.self, forCellWithReuseIdentifier: ChannelTabCell.reuseId)
        channelCollectionView.translatesAutoresizingMaskIntoConstraints = false
        browseHeaderView.addSubview(channelCollectionView)

        let scale = max(traitCollection.displayScale, 2.0)

        NSLayoutConstraint.activate([
            browseHeaderView.topAnchor.constraint(equalTo: view.topAnchor),
            browseHeaderView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            browseHeaderView.trailingAnchor.constraint(equalTo: view.trailingAnchor),

            browseHeaderTopScrim.topAnchor.constraint(equalTo: browseHeaderView.topAnchor),
            browseHeaderTopScrim.leadingAnchor.constraint(equalTo: browseHeaderView.leadingAnchor),
            browseHeaderTopScrim.trailingAnchor.constraint(equalTo: browseHeaderView.trailingAnchor),
            browseHeaderTopScrim.bottomAnchor.constraint(equalTo: browseHeaderView.bottomAnchor, constant: 28),

            browseHeaderBlurView.topAnchor.constraint(equalTo: browseHeaderView.topAnchor),
            browseHeaderBlurView.leadingAnchor.constraint(equalTo: browseHeaderView.leadingAnchor),
            browseHeaderBlurView.trailingAnchor.constraint(equalTo: browseHeaderView.trailingAnchor),
            browseHeaderBlurView.bottomAnchor.constraint(equalTo: browseHeaderView.bottomAnchor),

            browseHeaderCanvasTint.topAnchor.constraint(equalTo: browseHeaderView.topAnchor),
            browseHeaderCanvasTint.leadingAnchor.constraint(equalTo: browseHeaderView.leadingAnchor),
            browseHeaderCanvasTint.trailingAnchor.constraint(equalTo: browseHeaderView.trailingAnchor),
            browseHeaderCanvasTint.bottomAnchor.constraint(equalTo: browseHeaderView.bottomAnchor),

            browseTopRow.topAnchor.constraint(equalTo: browseHeaderView.safeAreaLayoutGuide.topAnchor),
            browseTopRow.leadingAnchor.constraint(equalTo: browseHeaderView.safeAreaLayoutGuide.leadingAnchor, constant: Theme.Space.lg),
            browseTopRow.trailingAnchor.constraint(equalTo: browseHeaderView.safeAreaLayoutGuide.trailingAnchor, constant: -Theme.Space.lg),
            browseTopRow.heightAnchor.constraint(equalToConstant: 44),

            browseTopRow.bottomAnchor.constraint(equalTo: browseHeaderView.bottomAnchor),

            browseModePill.leadingAnchor.constraint(equalTo: browseTopRow.leadingAnchor),
            browseModePill.centerYAnchor.constraint(equalTo: browseTopRow.centerYAnchor),

            browseRightActionsStack.trailingAnchor.constraint(equalTo: browseTopRow.trailingAnchor),
            browseRightActionsStack.centerYAnchor.constraint(equalTo: browseTopRow.centerYAnchor),

            // One row, as on the swipe feed: mode, its tabs, then the actions.
            channelCollectionView.leadingAnchor.constraint(equalTo: browseModePill.trailingAnchor, constant: 8),
            channelCollectionView.trailingAnchor.constraint(equalTo: browseRightActionsStack.leadingAnchor, constant: -4),
            channelCollectionView.topAnchor.constraint(equalTo: browseTopRow.topAnchor),
            channelCollectionView.bottomAnchor.constraint(equalTo: browseTopRow.bottomAnchor),

            browseHeaderHairline.leadingAnchor.constraint(equalTo: browseHeaderView.leadingAnchor),
            browseHeaderHairline.trailingAnchor.constraint(equalTo: browseHeaderView.trailingAnchor),
            browseHeaderHairline.bottomAnchor.constraint(equalTo: browseHeaderView.bottomAnchor),
            browseHeaderHairline.heightAnchor.constraint(equalToConstant: 1.0 / scale),
        ])

        updateBrowseHeaderActions()
    }

    private func setupBottomTabVeil() {
        bottomTabVeilView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(bottomTabVeilView)

        NSLayoutConstraint.activate([
            bottomTabVeilView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            bottomTabVeilView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            bottomTabVeilView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
            bottomTabVeilView.heightAnchor.constraint(equalToConstant: 104),
        ])
        updateBottomTabVeilVisibility()
    }

    private func updateBottomTabVeilVisibility() {
        bottomTabVeilView.isHidden = isShowingImmersiveSwipe || traitCollection.horizontalSizeClass != .compact
    }

    private func updateBrowseHeaderActions() {
        switch store.activeMode {
        case .live:
            browseQuickActionButton.isHidden = false
            browseQuickActionButton.configure(symbolName: "square.grid.2x2", title: "2×2")
            browseQuickActionButton.accessibilityLabel = "开启 2×2 多宫格同播"
        default:
            browseQuickActionButton.isHidden = true
        }
    }

    private func syncBrowseHeaderWithScroll(force: Bool = false) {
        guard !isShowingImmersiveSwipe else { return }
        if !hasCinematicHero {
            updateBrowseHeaderAppearance(progress: 1.0, force: force)
            return
        }
        let offsetY = collectionView.contentOffset.y
        let progress = min(max((offsetY - 110.0) / 100.0, 0.0), 1.0)
        updateBrowseHeaderAppearance(progress: progress, force: force)
    }

    private func updateBrowseHeaderAppearance(progress: CGFloat, force: Bool = false) {
        let clamped = min(max(progress, 0), 1)
        if !force && abs(clamped - headerSolidProgress) < 0.005 {
            return
        }
        headerSolidProgress = clamped

        browseHeaderView.backgroundColor = .clear
        browseHeaderTopScrim.alpha = 1.0 - clamped
        browseHeaderBlurView.alpha = clamped
        browseHeaderCanvasTint.alpha = clamped
        browseHeaderHairline.alpha = clamped

        browseModePill.updateOverlayProgress(clamped)
        browseQuickActionButton.updateOverlayProgress(clamped)
        browseSearchButton.updateOverlayProgress(clamped)
        refreshControl.tintColor = (hasCinematicHero && clamped < 0.5) ? .white : Theme.textSecondary

        for cell in channelCollectionView.visibleCells {
            if let tabCell = cell as? ChannelTabCell {
                tabCell.updateOverlayProgress(clamped)
            }
        }

        let wantsLightStatusBar = hasCinematicHero && clamped < 0.55
        if force || wantsLightStatusBar != lastAppliedStatusBarLight {
            lastAppliedStatusBarLight = wantsLightStatusBar
            setNeedsStatusBarAppearanceUpdate()
        }
    }

    private func updateCollectionViewInsets() {
        guard collectionView != nil else { return }
        let headerHeight = browseHeaderView.bounds.height > 0
            ? browseHeaderView.bounds.height
            : (view.safeAreaInsets.top + 44)

        let topInset: CGFloat = hasCinematicHero ? 0 : headerHeight
        let bottomInset = max(view.safeAreaInsets.bottom, mainShell?.compactTabBarClearance ?? 0) + 20

        if abs(collectionView.contentInset.top - topInset) > 0.5 || abs(collectionView.contentInset.bottom - bottomInset) > 0.5 {
            let wasAtTop = collectionView.contentOffset.y <= -collectionView.contentInset.top + 1
            collectionView.contentInset = UIEdgeInsets(top: topInset, left: 0, bottom: bottomInset, right: 0)
            if wasAtTop && !hasCinematicHero {
                collectionView.setContentOffset(CGPoint(x: 0, y: -topInset), animated: false)
            }
        }

        collectionView.verticalScrollIndicatorInsets = UIEdgeInsets(
            top: headerHeight,
            left: 0,
            bottom: bottomInset,
            right: 0
        )
    }

    // MARK: - Presentation A: Immersive Full-Screen Swipe Chrome

    private func setupImmersiveSwipeChrome() {
        immersiveContainerView.backgroundColor = .black
        immersiveContainerView.isHidden = true
        immersiveContainerView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(immersiveContainerView)

        immersiveStatusView.lightContent = true
        immersiveStatusView.isHidden = true
        immersiveStatusView.translatesAutoresizingMaskIntoConstraints = false
        immersiveContainerView.addSubview(immersiveStatusView)
        NSLayoutConstraint.activate([
            immersiveStatusView.topAnchor.constraint(equalTo: immersiveContainerView.topAnchor),
            immersiveStatusView.leadingAnchor.constraint(equalTo: immersiveContainerView.leadingAnchor),
            immersiveStatusView.trailingAnchor.constraint(equalTo: immersiveContainerView.trailingAnchor),
            immersiveStatusView.bottomAnchor.constraint(equalTo: immersiveContainerView.bottomAnchor),
        ])

        immersiveTopScrim.isHidden = true
        immersiveTopScrim.isUserInteractionEnabled = false
        immersiveTopScrim.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(immersiveTopScrim)

        immersiveTopBar.backgroundColor = .clear
        immersiveTopBar.isHidden = true
        immersiveTopBar.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(immersiveTopBar)

        immersiveModePill.addTarget(self, action: #selector(didTapModeSwitcher), for: .touchUpInside)
        immersiveModePill.setContentHuggingPriority(.required, for: .horizontal)
        immersiveModePill.setContentCompressionResistancePriority(.required, for: .horizontal)
        immersiveModePill.translatesAutoresizingMaskIntoConstraints = false
        immersiveTopBar.addSubview(immersiveModePill)

        let immersiveTabLayout = UICollectionViewFlowLayout()
        immersiveTabLayout.scrollDirection = .horizontal
        immersiveTabLayout.minimumInteritemSpacing = 12
        immersiveTabLayout.minimumLineSpacing = 12

        immersiveChannelCollectionView = UICollectionView(frame: .zero, collectionViewLayout: immersiveTabLayout)
        immersiveChannelCollectionView.backgroundColor = .clear
        immersiveChannelCollectionView.showsHorizontalScrollIndicator = false
        immersiveChannelCollectionView.alwaysBounceHorizontal = false
        immersiveChannelCollectionView.dataSource = self
        immersiveChannelCollectionView.delegate = self
        immersiveChannelCollectionView.register(ChannelTabCell.self, forCellWithReuseIdentifier: ChannelTabCell.reuseId)
        immersiveChannelCollectionView.translatesAutoresizingMaskIntoConstraints = false
        immersiveTopBar.addSubview(immersiveChannelCollectionView)

        let searchCfg = UIImage.SymbolConfiguration(pointSize: 18, weight: .semibold)
        immersiveSearchButton.setImage(UIImage(systemName: "magnifyingglass", withConfiguration: searchCfg), for: .normal)
        immersiveSearchButton.tintColor = .white
        immersiveSearchButton.accessibilityLabel = "搜索"
        immersiveSearchButton.layer.shadowColor = UIColor.black.cgColor
        immersiveSearchButton.layer.shadowOpacity = 0.45
        immersiveSearchButton.layer.shadowRadius = 3
        immersiveSearchButton.layer.shadowOffset = CGSize(width: 0, height: 1)
        immersiveSearchButton.addTarget(self, action: #selector(didTapSearch), for: .touchUpInside)
        immersiveSearchButton.translatesAutoresizingMaskIntoConstraints = false
        immersiveTopBar.addSubview(immersiveSearchButton)

        NSLayoutConstraint.activate([
            immersiveContainerView.topAnchor.constraint(equalTo: view.topAnchor),
            immersiveContainerView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            immersiveContainerView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            immersiveContainerView.bottomAnchor.constraint(equalTo: view.bottomAnchor),

            immersiveTopBar.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor),
            immersiveTopBar.leadingAnchor.constraint(equalTo: view.safeAreaLayoutGuide.leadingAnchor, constant: 12),
            immersiveTopBar.trailingAnchor.constraint(equalTo: view.safeAreaLayoutGuide.trailingAnchor, constant: -6),
            immersiveTopBar.heightAnchor.constraint(equalToConstant: 44),

            immersiveTopScrim.topAnchor.constraint(equalTo: view.topAnchor),
            immersiveTopScrim.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            immersiveTopScrim.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            immersiveTopScrim.bottomAnchor.constraint(equalTo: immersiveTopBar.bottomAnchor, constant: 22),

            immersiveModePill.leadingAnchor.constraint(equalTo: immersiveTopBar.leadingAnchor),
            immersiveModePill.centerYAnchor.constraint(equalTo: immersiveTopBar.centerYAnchor),

            immersiveSearchButton.trailingAnchor.constraint(equalTo: immersiveTopBar.trailingAnchor),
            immersiveSearchButton.centerYAnchor.constraint(equalTo: immersiveTopBar.centerYAnchor),
            immersiveSearchButton.widthAnchor.constraint(equalToConstant: 44),
            immersiveSearchButton.heightAnchor.constraint(equalToConstant: 44),

            immersiveChannelCollectionView.leadingAnchor.constraint(equalTo: immersiveModePill.trailingAnchor, constant: 8),
            immersiveChannelCollectionView.trailingAnchor.constraint(equalTo: immersiveSearchButton.leadingAnchor, constant: -4),
            immersiveChannelCollectionView.topAnchor.constraint(equalTo: immersiveTopBar.topAnchor),
            immersiveChannelCollectionView.bottomAnchor.constraint(equalTo: immersiveTopBar.bottomAnchor),
        ])
    }

    // MARK: - Main Feed Collection View

    private func setupFeedCollectionView() {
        let layout = UICollectionViewCompositionalLayout { [weak self] sectionIndex, environment in
            guard let self, self.sections.indices.contains(sectionIndex) else {
                return Self.fallbackSectionLayout()
            }
            return self.makeLayout(for: self.sections[sectionIndex], environment: environment)
        }

        collectionView = UICollectionView(frame: .zero, collectionViewLayout: layout)
        collectionView.backgroundColor = Theme.canvas
        collectionView.contentInsetAdjustmentBehavior = .never
        collectionView.alwaysBounceVertical = true
        collectionView.dataSource = self
        collectionView.delegate = self
        collectionView.prefetchDataSource = self

        channelSwipeLeftGesture = UISwipeGestureRecognizer(target: self, action: #selector(handleBrowseChannelSwipe(_:)))
        channelSwipeLeftGesture.direction = .left
        channelSwipeLeftGesture.delegate = self
        collectionView.addGestureRecognizer(channelSwipeLeftGesture)

        channelSwipeRightGesture = UISwipeGestureRecognizer(target: self, action: #selector(handleBrowseChannelSwipe(_:)))
        channelSwipeRightGesture.direction = .right
        channelSwipeRightGesture.delegate = self
        collectionView.addGestureRecognizer(channelSwipeRightGesture)

        collectionView.register(CinematicHeroCell.self, forCellWithReuseIdentifier: CinematicHeroCell.reuseId)
        collectionView.register(RankedPosterCardCell.self, forCellWithReuseIdentifier: RankedPosterCardCell.reuseId)
        collectionView.register(HeroSpotlightCell.self, forCellWithReuseIdentifier: HeroSpotlightCell.reuseId)
        collectionView.register(ShortVideoCardCell.self, forCellWithReuseIdentifier: ShortVideoCardCell.reuseId)
        collectionView.register(DramaPosterCardCell.self, forCellWithReuseIdentifier: DramaPosterCardCell.reuseId)
        collectionView.register(LandscapeVideoCardCell.self, forCellWithReuseIdentifier: LandscapeVideoCardCell.reuseId)
        collectionView.register(LiveRoomCardCell.self, forCellWithReuseIdentifier: LiveRoomCardCell.reuseId)
        collectionView.register(BookListRowCell.self, forCellWithReuseIdentifier: BookListRowCell.reuseId)
        collectionView.register(AudioRowCell.self, forCellWithReuseIdentifier: AudioRowCell.reuseId)
        collectionView.register(HongguoCompactRowCell.self, forCellWithReuseIdentifier: HongguoCompactRowCell.reuseId)
        collectionView.register(FilterChipBarCell.self, forCellWithReuseIdentifier: FilterChipBarCell.reuseId)
        collectionView.register(ContinueResumeStripCell.self, forCellWithReuseIdentifier: ContinueResumeStripCell.reuseId)
        collectionView.register(BrowseStatusCell.self, forCellWithReuseIdentifier: BrowseStatusCell.reuseId)
        collectionView.register(MultiLiveCalloutCell.self, forCellWithReuseIdentifier: MultiLiveCalloutCell.reuseId)
        collectionView.register(BrowseSourceRowCell.self, forCellWithReuseIdentifier: BrowseSourceRowCell.reuseId)
        collectionView.register(
            ShelfSectionHeaderView.self,
            forSupplementaryViewOfKind: UICollectionView.elementKindSectionHeader,
            withReuseIdentifier: ShelfSectionHeaderView.reuseId
        )

        refreshControl.addTarget(self, action: #selector(handlePullToRefresh), for: .valueChanged)
        collectionView.refreshControl = refreshControl

        collectionView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(collectionView)

        NSLayoutConstraint.activate([
            collectionView.topAnchor.constraint(equalTo: view.topAnchor),
            collectionView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            collectionView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            collectionView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
    }

    private func makeLayout(
        for section: BrowseSection,
        environment: any NSCollectionLayoutEnvironment
    ) -> NSCollectionLayoutSection {
        let width = environment.container.effectiveContentSize.width
        let horizontalInset = Theme.Space.lg

        switch section {
        case .cinematicHero:
            // A banner, not a page: the header it sits under plus a 16:9-ish band, so the
            // first row of the feed shows below it.
            let heroHeight: CGFloat = width >= 700 ? 420 : min(360, max(300, width * 0.84))
            let itemSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .absolute(heroHeight))
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: itemSize, subitems: [item])
            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.orthogonalScrollingBehavior = .groupPaging
            layoutSection.interGroupSpacing = 0
            layoutSection.contentInsets = NSDirectionalEdgeInsets(top: 0, leading: 0, bottom: 12, trailing: 0)
            return layoutSection

        case .filterBar:
            let itemSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .absolute(40))
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: itemSize, subitems: [item])
            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.contentInsets = NSDirectionalEdgeInsets(top: 0, leading: 0, bottom: Theme.Space.md, trailing: 0)
            return layoutSection

        case .status(let status):
            let height: CGFloat
            if case .loadingMore = status { height = 56 } else { height = 220 }
            let itemSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .absolute(height))
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: itemSize, subitems: [item])
            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.contentInsets = NSDirectionalEdgeInsets(top: 0, leading: horizontalInset, bottom: Theme.Space.xxl, trailing: horizontalInset)
            return layoutSection

        case .multiLiveCallout:
            let itemSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .absolute(54))
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: itemSize, subitems: [item])
            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.contentInsets = NSDirectionalEdgeInsets(top: 0, leading: 0, bottom: Theme.Space.sm, trailing: 0)
            return layoutSection

        case .continueResume:
            let itemSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .absolute(58))
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: itemSize, subitems: [item])
            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: 0,
                leading: horizontalInset,
                bottom: 14,
                trailing: horizontalInset
            )
            return layoutSection

        case .rankedTop10:
            let itemWidth: CGFloat = width >= 600 ? 168 : 154
            let itemSize = NSCollectionLayoutSize(widthDimension: .absolute(itemWidth), heightDimension: .estimated(216))
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: itemSize, subitems: [item])

            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.orthogonalScrollingBehavior = .continuousGroupLeadingBoundary
            layoutSection.interGroupSpacing = Theme.Space.md
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: horizontalInset,
                bottom: Theme.Space.xl,
                trailing: horizontalInset
            )
            layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            return layoutSection

        case .shelf(let shelf):
            let itemWidth: CGFloat
            let estHeight: CGFloat
            switch shelf.aspect {
            case .landscape:
                itemWidth = width >= 600 ? 304 : min(268, width * 0.70)
                estHeight = 216
            case .square:
                itemWidth = width >= 600 ? 156 : 138
                estHeight = 194
            default:
                itemWidth = width >= 600 ? 148 : 128
                estHeight = 236
            }

            let itemSize = NSCollectionLayoutSize(widthDimension: .absolute(itemWidth), heightDimension: .estimated(estHeight))
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: itemSize, subitems: [item])

            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.orthogonalScrollingBehavior = .continuousGroupLeadingBoundary
            layoutSection.interGroupSpacing = Theme.Space.md
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: horizontalInset,
                bottom: Theme.Space.xl,
                trailing: horizontalInset
            )
            layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            return layoutSection

        case .shortGrid(let title, _):
            let columns = width >= 960 ? 4 : (width >= 600 ? 3 : 2)
            let itemSize = NSCollectionLayoutSize(
                widthDimension: .fractionalWidth(1.0 / CGFloat(columns)),
                heightDimension: .estimated(280)
            )
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let groupSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(280))
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: groupSize, repeatingSubitem: item, count: columns)
            group.interItemSpacing = .fixed(Theme.Space.md)

            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.interGroupSpacing = Theme.Space.lg
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: horizontalInset,
                bottom: Theme.Space.xxl,
                trailing: horizontalInset
            )
            if title != nil {
                layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            }
            return layoutSection

        case .waterfall(let title, let items):
            let columns = width >= 960 ? 4 : (width >= 600 ? 3 : 2)
            let gutter: CGFloat = 8
            let group = Self.waterfallGroup(
                ratios: items.map(\.coverRatio), columns: columns,
                width: width - (gutter + 2) * 2, gutter: gutter
            )
            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: gutter + 2,
                bottom: Theme.Space.xxl,
                trailing: gutter + 2
            )
            if title != nil {
                layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            }
            return layoutSection

        case .posterGrid(let title, _, _):
            let columns = width >= 960 ? 5 : (width >= 600 ? 4 : 3)
            let itemSize = NSCollectionLayoutSize(
                widthDimension: .fractionalWidth(1.0 / CGFloat(columns)),
                heightDimension: .estimated(210)
            )
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let groupSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(210))
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: groupSize, repeatingSubitem: item, count: columns)
            group.interItemSpacing = .fixed(10)

            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.interGroupSpacing = Theme.Space.lg
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: horizontalInset,
                bottom: Theme.Space.xxl,
                trailing: horizontalInset
            )
            if title != nil {
                layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            }
            return layoutSection

        case .hongguoCompactRows(let title, _):
            let columns = width >= 760 ? 2 : 1
            let itemSize = NSCollectionLayoutSize(
                widthDimension: .fractionalWidth(1.0 / CGFloat(columns)),
                heightDimension: .estimated(96)
            )
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let groupSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(96))
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: groupSize, repeatingSubitem: item, count: columns)
            group.interItemSpacing = .fixed(Theme.Space.md)

            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.interGroupSpacing = 10
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: horizontalInset,
                bottom: Theme.Space.xxl,
                trailing: horizontalInset
            )
            if title != nil {
                layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            }
            return layoutSection

        case .landscapeGrid(let title, _), .liveGrid(let title, _):
            // Bilibili-app density: narrow gutters so the two columns of video get the width.
            let columns = width >= 960 ? 3 : 2
            let gutter: CGFloat = 8
            let itemSize = NSCollectionLayoutSize(
                widthDimension: .fractionalWidth(1.0 / CGFloat(columns)),
                heightDimension: .estimated(200)
            )
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let groupSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(200))
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: groupSize, repeatingSubitem: item, count: columns)
            group.interItemSpacing = .fixed(gutter)

            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.interGroupSpacing = gutter
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: gutter + 2,
                bottom: Theme.Space.xxl,
                trailing: gutter + 2
            )
            if title != nil {
                layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            }
            return layoutSection

        case .bookRows(let title, _):
            let columns = width >= 760 ? 2 : 1
            let itemSize = NSCollectionLayoutSize(
                widthDimension: .fractionalWidth(1.0 / CGFloat(columns)),
                heightDimension: .estimated(122)
            )
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let groupSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(122))
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: groupSize, repeatingSubitem: item, count: columns)
            group.interItemSpacing = .fixed(Theme.Space.md)

            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.interGroupSpacing = Theme.Space.md
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: horizontalInset,
                bottom: Theme.Space.xxl,
                trailing: horizontalInset
            )
            if title != nil {
                layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            }
            return layoutSection

        case .audioRows(let title, _):
            let columns = width >= 760 ? 2 : 1
            let itemSize = NSCollectionLayoutSize(
                widthDimension: .fractionalWidth(1.0 / CGFloat(columns)),
                heightDimension: .estimated(90)
            )
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let groupSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(90))
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: groupSize, repeatingSubitem: item, count: columns)
            group.interItemSpacing = .fixed(Theme.Space.md)

            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.interGroupSpacing = 10
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: horizontalInset,
                bottom: Theme.Space.xxl,
                trailing: horizontalInset
            )
            if title != nil {
                layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            }
            return layoutSection

        case .tvboxSources, .diskRows:
            let itemSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(74))
            let item = NSCollectionLayoutItem(layoutSize: itemSize)
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: itemSize, subitems: [item])
            let layoutSection = NSCollectionLayoutSection(group: group)
            layoutSection.interGroupSpacing = 10
            layoutSection.contentInsets = NSDirectionalEdgeInsets(
                top: Theme.Space.sm,
                leading: horizontalInset,
                bottom: Theme.Space.xxl,
                trailing: horizontalInset
            )
            layoutSection.boundarySupplementaryItems = [makeSectionHeaderItem()]
            return layoutSection
        }
    }

    private func makeSectionHeaderItem() -> NSCollectionLayoutBoundarySupplementaryItem {
        let headerSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(36))
        return NSCollectionLayoutBoundarySupplementaryItem(
            layoutSize: headerSize,
            elementKind: UICollectionView.elementKindSectionHeader,
            alignment: .top
        )
    }

    private static func fallbackSectionLayout() -> NSCollectionLayoutSection {
        let size = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .absolute(60))
        let item = NSCollectionLayoutItem(layoutSize: size)
        let group = NSCollectionLayoutGroup.horizontal(layoutSize: size, subitems: [item])
        return NSCollectionLayoutSection(group: group)
    }

    // MARK: - Data & State Synchronization

    private func reloadForActiveMode(scrollToTop: Bool) {
        let mode = store.activeMode
        browseModePill.configure(mode: mode)
        immersiveModePill.configure(mode: mode)
        updateBrowseHeaderActions()

        channels = store.channels(for: mode)
        channelsError = nil
        selectedFilter = [:]
        filtersExpanded = false
        diskStack = []
        loadChannels(for: mode)

        reloadFeedContent(scrollToTop: scrollToTop)
    }

    /// Refetches the mode's tabs; a changed list re-renders, and keeps the chosen tab when it still exists.
    private func loadChannels(for mode: ModeID) {
        channelsTask?.cancel()
        channelsTask = Task { [weak self] in
            guard let self else { return }
            do {
                let tabs = try await self.store.loadChannels(for: mode)
                guard !Task.isCancelled, self.store.activeMode == mode else { return }
                self.channelsError = nil
                if tabs != self.channels {
                    self.channels = tabs
                    self.reloadFeedContent(scrollToTop: false)
                }
            } catch {
                guard !Task.isCancelled, self.store.activeMode == mode, self.channels.isEmpty else { return }
                self.channelsError = error
                self.reloadFeedContent(scrollToTop: false)
            }
        }
    }

    private var currentFeedKey: FeedKey? {
        guard let channel = activeChannel else { return nil }
        return FeedKey(mode: store.activeMode, channelId: channel.id, filter: selectedFilter)
    }

    private func reloadFeedContent(scrollToTop: Bool, forceEmbeddedReload: Bool = false) {
        let mode = store.activeMode
        let currentChannel = activeChannel
        let immersive = currentChannel?.kind.isImmersiveSwipe == true

        if renderedMode != mode || renderedChannelId != currentChannel?.id {
            selectedFilter = [:]
            filtersExpanded = false
            diskStack = []
        }
        renderedMode = mode
        renderedChannelId = currentChannel?.id ?? store.activeChannelId(for: mode)

        channelCollectionView.reloadData()
        immersiveChannelCollectionView.reloadData()
        immersiveChannelCollectionView.collectionViewLayout.invalidateLayout()

        if let currentChannel, let activeIdx = channels.firstIndex(where: { $0.id == currentChannel.id }) {
            let indexPath = IndexPath(item: activeIdx, section: 0)
            channelCollectionView.scrollToItem(at: indexPath, at: .centeredHorizontally, animated: false)
            immersiveChannelCollectionView.scrollToItem(at: indexPath, at: .centeredHorizontally, animated: false)
        }

        if let key = currentFeedKey, feedStates[key] == nil {
            loadFeed(key, reset: true)
        }

        if immersive, let currentChannel, let key = currentFeedKey {
            let state = feedStates[key] ?? FeedState()
            if state.items.isEmpty {
                detachEmbeddedSwipe()
                immersiveStatusView.configure(status: immersiveStatus(for: state), accent: Theme.accent(for: mode)) { [weak self] action in
                    self?.performStatusAction(action)
                }
                immersiveStatusView.isHidden = false
            } else {
                immersiveStatusView.isHidden = true
                let swipeKind: SwipeFeedKind = currentChannel.kind == .dramaFeed ? .dramaRecommend : .shortVideo
                mountOrReloadEmbeddedSwipe(key: key, items: state.items, kind: swipeKind, forceReload: forceEmbeddedReload)
            }

            browseHeaderView.isHidden = true
            collectionView.isHidden = true
            immersiveContainerView.isHidden = false
            immersiveTopScrim.isHidden = false
            immersiveTopBar.isHidden = false
            immersiveTopScrim.alpha = isEmbeddedCleanScreen ? 0 : 1
            immersiveTopBar.alpha = isEmbeddedCleanScreen ? 0 : 1
            view.backgroundColor = .black
        } else {
            detachEmbeddedSwipe()
            immersiveStatusView.isHidden = true

            immersiveContainerView.isHidden = true
            immersiveTopScrim.isHidden = true
            immersiveTopBar.isHidden = true
            browseHeaderView.isHidden = false
            collectionView.isHidden = false
            view.backgroundColor = Theme.canvas

            sections = buildSections(mode: mode, channel: currentChannel)

            collectionView.reloadData()
            updateCollectionViewInsets()
            if scrollToTop {
                collectionView.setContentOffset(CGPoint(x: 0, y: -collectionView.contentInset.top), animated: false)
            }
            syncBrowseHeaderWithScroll(force: true)
        }

        syncPresentationChrome(animated: false)
    }

    /// Loads the first page (`reset`) or the next one, then re-renders if `key` is still on screen.
    private func loadFeed(_ key: FeedKey, reset: Bool) {
        var state = feedStates[key] ?? FeedState()
        if reset {
            feedTasks[key]?.cancel()
        } else {
            guard state.hasMore, !state.isLoading, state.error == nil, !state.nextCursor.isEmpty else { return }
        }
        state.isLoading = true
        state.error = nil
        feedStates[key] = state
        let cursor = reset ? "" : state.nextCursor
        feedTasks[key] = Task { [weak self] in
            guard let self else { return }
            var appendedItems: [MediaCard] = []
            var loadError: (any Error)?
            do {
                let page = try await self.store.media().feed(
                    mode: key.mode, channelId: key.channelId, cursor: cursor, filter: key.filter
                )
                guard !Task.isCancelled else { return }
                var next = reset ? FeedState() : (self.feedStates[key] ?? FeedState())
                if reset {
                    next.hero = page.snapshot.hero
                    next.shelves = page.snapshot.shelves
                    next.filters = page.filters
                    next.items = page.snapshot.gridItems
                    next.firstPageCount = page.snapshot.gridItems.count
                } else {
                    let seen = Set(next.items.map { "\($0.source.rawValue)/\($0.id)" })
                    appendedItems = page.snapshot.gridItems.filter { !seen.contains("\($0.source.rawValue)/\($0.id)") }
                    next.items += appendedItems
                }
                next.nextCursor = page.nextCursor
                next.hasMore = page.hasMore && !page.nextCursor.isEmpty
                next.isLoading = false
                self.feedStates[key] = next
            } catch {
                guard !Task.isCancelled else { return }
                loadError = error
                var failed = self.feedStates[key] ?? FeedState()
                failed.isLoading = false
                failed.error = error
                self.feedStates[key] = failed
            }
            self.feedTasks[key] = nil
            if self.refreshControl.isRefreshing, key == self.currentFeedKey {
                self.refreshControl.endRefreshing()
            }
            if key == self.currentFeedKey {
                let wasExplicitReset = self.pendingEmbeddedResetKey == key
                if wasExplicitReset {
                    self.pendingEmbeddedResetKey = nil
                }
                if let loadError, self.isShowingImmersiveSwipe, let swipeVC = self.embeddedSwipeVC,
                   !(self.feedStates[key]?.items.isEmpty ?? true) {
                    swipeVC.endPullToRefresh()
                    ToastPresenter.show("刷新失败：\(PlaybackEngine.message(for: loadError))", in: self)
                } else if !reset, self.isShowingImmersiveSwipe, let swipeVC = self.embeddedSwipeVC {
                    swipeVC.appendItems(appendedItems)
                } else {
                    self.reloadFeedContent(scrollToTop: false, forceEmbeddedReload: reset && wasExplicitReset)
                }
            }
        }
    }

    private func isDiskChannel(_ channel: ChannelTab?) -> Bool {
        store.activeMode == .tvbox && channel?.id == "disk"
    }

    private func immersiveStatus(for state: FeedState) -> BrowseStatus {
        if let channelsError, channels.isEmpty {
            return Self.failure(channelsError)
        }
        if let error = state.error {
            return Self.failure(error)
        }
        if state.isLoading || channels.isEmpty {
            return .loading
        }
        return .empty("这里还没有内容")
    }

    private static func failure(_ error: any Error) -> BrowseStatus {
        if case .server(_, let detail)? = error as? CoreClientError {
            return .failed(message: detail.message, action: detail.action)
        }
        return .failed(message: error.localizedDescription, action: .retry)
    }

    /// The status row's button: sign in, set the proxy, pair the desktop, or try again.
    private func performStatusAction(_ action: CoreErrorAction) {
        switch action {
        case .login:
            router.openAccounts(highlighting: store.activeMode, from: self)
        case .proxy:
            router.openAccounts(highlighting: nil, from: self)
        case .companion:
            router.openCompanion(from: self)
        default:
            if channels.isEmpty {
                loadChannels(for: store.activeMode)
            }
            if let key = currentFeedKey {
                loadFeed(key, reset: true)
            }
            reloadFeedContent(scrollToTop: false)
        }
    }

    /// Tapping a subscription makes it MyTV's active one (POST /api/v1/tvbox/sources/{id}/activate).
    private func activateSource(_ source: TvboxSourceItem) {
        guard source.kindLabel == "订阅源" else {
            ToastPresenter.show("「\(source.name)」在「网盘」或「直播」频道里浏览", in: self)
            return
        }
        guard !source.active else { return }
        Task { [weak self] in
            do {
                try await self?.store.client().activateTvboxSource(id: source.id)
                await self?.store.refreshTvboxSources()
                guard let self else { return }
                self.feedStates = self.feedStates.filter { $0.key.mode != .tvbox || $0.key.channelId == "sources" }
                ToastPresenter.show("已切换影视源「\(source.name)」", in: self)
            } catch {
                guard let self else { return }
                ToastPresenter.show("切换失败：\(error.localizedDescription)", in: self)
            }
        }
    }

    private func selectFilter(_ value: String, for group: FilterGroupItem) {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        selectedFilter[group.key] = value
        reloadFeedContent(scrollToTop: false)
    }

    private func mountOrReloadEmbeddedSwipe(
        key: FeedKey,
        items: [MediaCard],
        kind: SwipeFeedKind,
        forceReload: Bool = false
    ) {
        let clearance = embeddedBottomOverlayClearance
        let leadingKey = items.first.map { "\($0.source.rawValue)/\($0.id)" }

        let requestMore: () -> Void = { [weak self] in
            guard let self, let activeKey = self.currentFeedKey else { return }
            let state = self.feedStates[activeKey] ?? FeedState()
            guard state.hasMore, !state.isLoading else { return }
            self.loadFeed(activeKey, reset: false)
        }
        let dropItem: (MediaCard) -> Void = { [weak self] card in
            guard let self, let activeKey = self.currentFeedKey else { return }
            self.feedStates[activeKey]?.items.removeAll { $0.id == card.id && $0.source == card.source }
            if self.embeddedKey == activeKey {
                self.embeddedLeadingItemKey = self.feedStates[activeKey]?.items.first.map { "\($0.source.rawValue)/\($0.id)" }
            }
        }
        let pageChanged: (Int) -> Void = { [weak self] pageIndex in
            self?.embeddedPageIndexByKey[key] = pageIndex
        }
        let refreshRequested: () -> Void = { [weak self] in
            guard let self, let activeKey = self.currentFeedKey else { return }
            self.pendingEmbeddedResetKey = activeKey
            self.loadFeed(activeKey, reset: true)
        }
        let cleanScreenChanged: (Bool) -> Void = { [weak self] clean in
            self?.applyEmbeddedCleanScreen(clean, animated: true)
        }

        if let existing = embeddedSwipeVC {
            existing.onNeedMoreItems = requestMore
            existing.onDropItem = dropItem
            existing.onPageChanged = pageChanged
            existing.onRefreshRequested = refreshRequested
            existing.onCleanScreenChanged = cleanScreenChanged
            existing.bottomOverlayInset = clearance

            // Preserve current position when returning to or updating the exact same feed without reset.
            if embeddedKey == key, !forceReload, leadingKey == embeddedLeadingItemKey {
                if existing.parent !== self {
                    attachEmbeddedSwipe(existing)
                }
                existing.appendItems(items)
                existing.endPullToRefresh()
                return
            }

            if let previousKey = embeddedKey, previousKey != key {
                embeddedPageIndexByKey[previousKey] = existing.currentPageIndex
            }
            let targetStart = forceReload ? 0 : min(embeddedPageIndexByKey[key] ?? 0, max(0, items.count - 1))
            embeddedKey = key
            embeddedLeadingItemKey = leadingKey
            embeddedPageIndexByKey[key] = targetStart
            existing.reload(items: items, kind: kind, startIndex: targetStart)
            if existing.parent !== self {
                attachEmbeddedSwipe(existing)
            }
        } else {
            let targetStart = forceReload ? 0 : min(embeddedPageIndexByKey[key] ?? 0, max(0, items.count - 1))
            embeddedKey = key
            embeddedLeadingItemKey = leadingKey
            embeddedPageIndexByKey[key] = targetStart
            let swipeVC = ShortFeedViewController(
                items: items,
                startIndex: targetStart,
                kind: kind,
                embedded: true,
                store: store,
                router: router
            )
            swipeVC.onNeedMoreItems = requestMore
            swipeVC.onDropItem = dropItem
            swipeVC.onPageChanged = pageChanged
            swipeVC.onRefreshRequested = refreshRequested
            swipeVC.onCleanScreenChanged = cleanScreenChanged
            swipeVC.bottomOverlayInset = clearance
            embeddedSwipeVC = swipeVC
            attachEmbeddedSwipe(swipeVC)
        }
    }

    private func applyEmbeddedCleanScreen(_ clean: Bool, animated: Bool) {
        isEmbeddedCleanScreen = clean
        mainShell?.setCleanScreenChromeHidden(clean && isShowingImmersiveSwipe, animated: animated)
        let updates = {
            self.immersiveTopBar.alpha = clean ? 0 : 1
            self.immersiveTopScrim.alpha = clean ? 0 : 1
        }
        if animated {
            UIView.animate(withDuration: 0.22, animations: updates)
        } else {
            updates()
        }
        refreshBottomOverlayInset()
    }

    private func attachEmbeddedSwipe(_ swipeVC: ShortFeedViewController) {
        addChild(swipeVC)
        swipeVC.view.translatesAutoresizingMaskIntoConstraints = false
        immersiveContainerView.addSubview(swipeVC.view)
        NSLayoutConstraint.activate([
            swipeVC.view.topAnchor.constraint(equalTo: immersiveContainerView.topAnchor),
            swipeVC.view.leadingAnchor.constraint(equalTo: immersiveContainerView.leadingAnchor),
            swipeVC.view.trailingAnchor.constraint(equalTo: immersiveContainerView.trailingAnchor),
            swipeVC.view.bottomAnchor.constraint(equalTo: immersiveContainerView.bottomAnchor),
        ])
        swipeVC.didMove(toParent: self)
    }

    private func detachEmbeddedSwipe() {
        guard let existing = embeddedSwipeVC else { return }
        if let key = embeddedKey {
            embeddedPageIndexByKey[key] = existing.currentPageIndex
        }
        if isEmbeddedCleanScreen {
            existing.setCleanScreen(false, showToast: false)
            applyEmbeddedCleanScreen(false, animated: false)
        }
        guard existing.parent === self else { return }
        existing.willMove(toParent: nil)
        existing.view.removeFromSuperview()
        existing.removeFromParent()
    }

    private func syncPresentationChrome(animated: Bool) {
        let immersive = isShowingImmersiveSwipe
        let isTopOfNav = navigationController == nil || navigationController?.topViewController === self
        if isTopOfNav {
            navigationController?.setNavigationBarHidden(true, animated: animated)
        }
        if isViewVisible || isTopOfNav {
            let showImmersive = immersive && isTopOfNav
            mainShell?.setImmersiveDarkChrome(showImmersive)
            mainShell?.setCleanScreenChromeHidden(showImmersive && isEmbeddedCleanScreen, animated: animated)
        }
        updateBottomTabVeilVisibility()
        refreshBottomOverlayInset()
        setNeedsStatusBarAppearanceUpdate()
    }

    // MARK: - Editorial Netflix & Apple TV Section Composition

    private func buildSections(mode: ModeID, channel: ChannelTab?) -> [BrowseSection] {
        guard let channel, let key = currentFeedKey else {
            return [.status(channelsError.map(Self.failure) ?? .loading)]
        }
        let state = feedStates[key] ?? FeedState()
        if isDiskChannel(channel) {
            return diskSections(disks: state)
        }
        if channel.kind == .sources {
            let sources = store.tvboxSources
            return sources.isEmpty
                ? [.status(.empty("还没有片源：在「片库 › 影视源」添加订阅、网盘或直播源"))]
                : [.tvboxSources(items: sources)]
        }

        let feed = state.snapshot(for: key)
        var result = editorialSections(mode: mode, channel: channel, feed: feed, firstPageCount: state.firstPageCount)

        if !state.filters.isEmpty {
            let heroCount = hasHero(result) ? 1 : 0
            result.insert(.filterBar(groups: state.filters, expanded: filtersExpanded), at: heroCount)
        }

        let hasCards = !feed.gridItems.isEmpty || !feed.shelves.isEmpty || feed.hero != nil
        if let error = state.error {
            result.append(.status(Self.failure(error)))
        } else if !hasCards {
            result.append(.status(state.isLoading ? .loading : .empty("这里还没有内容")))
        } else if state.isLoading || state.hasMore {
            result.append(.status(.loadingMore))
        }
        return result
    }

    private func hasHero(_ sections: [BrowseSection]) -> Bool {
        if case .cinematicHero = sections.first { return true }
        return false
    }

    /// MyTV 网盘: the mounted drives, then the folder being browsed.
    private func diskSections(disks: FeedState) -> [BrowseSection] {
        guard let location = diskStack.last else {
            if let error = disks.error { return [.status(Self.failure(error))] }
            if disks.items.isEmpty {
                return [.status(disks.isLoading ? .loading : .empty("还没有网盘：在「片库 › 影视源」添加 WebDAV 或 OpenList"))]
            }
            return [.diskRows(disks.items.map(DiskRow.disk))]
        }
        let up = DiskRow.up(title: diskStack.count > 1 || location.path != "/" ? "返回上一级" : "返回网盘列表")
        var result: [BrowseSection] = [.diskRows([up] + location.entries.map(DiskRow.entry))]
        if let error = location.error {
            result.append(.status(Self.failure(error)))
        } else if location.isLoading {
            result.append(.status(.loading))
        } else if location.entries.isEmpty {
            result.append(.status(.empty("这个文件夹是空的")))
        }
        return result
    }

    private func openDiskFolder(sourceId: String, name: String, path: String) {
        diskStack.append(DiskLocation(sourceId: sourceId, name: name, path: path))
        loadDiskFolder()
        reloadFeedContent(scrollToTop: true)
    }

    /// Lists the folder on top of `diskStack` (GET /api/v1/tvbox/disk/list).
    private func loadDiskFolder() {
        guard let location = diskStack.last else { return }
        let depth = diskStack.count
        diskTask?.cancel()
        diskTask = Task { [weak self] in
            guard let self else { return }
            do {
                let entries = try await self.store.media().diskList(sourceId: location.sourceId, path: location.path)
                guard !Task.isCancelled, self.diskStack.count == depth else { return }
                self.diskStack[depth - 1].entries = entries
                self.diskStack[depth - 1].isLoading = false
            } catch {
                guard !Task.isCancelled, self.diskStack.count == depth else { return }
                self.diskStack[depth - 1].isLoading = false
                self.diskStack[depth - 1].error = error
            }
            self.reloadFeedContent(scrollToTop: false)
        }
    }

    private func didSelectDiskRow(_ row: DiskRow) {
        switch row {
        case .up:
            diskTask?.cancel()
            diskStack.removeLast()
            reloadFeedContent(scrollToTop: true)
        case .disk(let card):
            openDiskFolder(sourceId: card.extra["sourceId"]?.stringValue ?? card.id, name: card.title, path: "/")
        case .entry(let entry):
            guard let location = diskStack.last else { return }
            if entry.isDirectory {
                openDiskFolder(sourceId: location.sourceId, name: entry.name, path: entry.path)
            } else if entry.isVideo {
                router.openLongPlayer(card: Self.diskCard(entry), episodeIndex: 0, multiLive: false, from: self)
            } else {
                ToastPresenter.show("「\(entry.name)」不是视频文件", in: self)
            }
        }
    }

    /// A playable MyTV card for a drive file: its id is the core's `remote:<disk>` path.
    private static func diskCard(_ entry: DiskEntryItem) -> MediaCard {
        MediaCard(
            id: entry.id, source: .tvbox, title: entry.name, subtitle: entry.path, author: "", authorId: "",
            aspect: .landscape, badge: "", categoryTag: "", score: "", durationSec: 0, progressSec: 0,
            episode: 1, totalEpisodes: 1, isLive: false, isVertical: false, viewerCountText: "",
            likeCountText: "", commentCountText: "", publishedText: "",
            artworkMood: CoreMediaRepository.mood(seed: "tvbox/" + entry.id),
            artworkMonogram: CoreMediaRepository.monogram(entry.name), coverURL: entry.coverURL
        )
    }

    /// Netflix-style composition of one feed page per mode.
    private func editorialSections(mode: ModeID, channel: ChannelTab, feed: FeedSnapshot, firstPageCount: Int) -> [BrowseSection] {
        var result: [BrowseSection] = []
        var items = feed.gridItems
        let channelId = channel.id

        /// Only a mode's first tab opens on a banner; every other tab is its videos. The
        /// banner's cards leave the grid below, so nothing shows twice.
        func appendHero(limit: Int) {
            guard channel.id == channels.first?.id else { return }
            let heroCards = heroShowcaseItems(hero: feed.hero, pool: items, limit: limit)
            guard !heroCards.isEmpty else { return }
            result.append(.cinematicHero(items: heroCards))
            let shown = Set(heroCards.map(\.id))
            items.removeAll { shown.contains($0.id) }
        }
        func appendResume() {
            guard isPrimaryBrowseChannel(channel),
                  !dismissedResumeModes.contains(mode),
                  let resumeCard = currentModeResumeItem(for: mode, pool: items) else {
                return
            }
            result.append(.continueResume(card: resumeCard))
        }
        func appendShelves() {
            result.append(contentsOf: feed.shelves.filter { !$0.items.isEmpty }.map(BrowseSection.shelf))
        }
        /// A Top 10 rail over the grid: only when the first page leaves a rest after it (and after
        /// the banner's cards), and its ten leave the grid, which carries on from number 11.
        /// `order` ranks the first page's cards; later pages never reshuffle the rail.
        func appendTop10(title: String, order: ([MediaCard]) -> [MediaCard] = { $0 }) {
            let firstPage = firstPageCount - (feed.gridItems.count - items.count)
            guard firstPage > 10 else { return }
            let top = Array(order(Array(items.prefix(firstPage))).prefix(10))
            result.append(.rankedTop10(title: title, items: top))
            let shown = Set(top.map(\.id))
            items.removeAll { shown.contains($0.id) }
        }

        if channel.kind == .live {
            appendHero(limit: 3)
            result.append(.multiLiveCallout)
            appendShelves()
            if !items.isEmpty {
                result.append(.liveGrid(title: "全部直播间", items: items))
            }
            return result
        }

        switch BrowseStyle.of(mode, firstAspect: items.first?.aspect ?? feed.shelves.first?.aspect) {
        case .hongguo:
            appendHero(limit: 4)
            appendResume()
            if channelId != "track" {
                appendTop10(title: channelId == "rank" ? "Top 10 飙升热榜" : "Top 10 热播榜")
            }
            appendShelves()
            if !items.isEmpty {
                let gridTitle: String
                switch channelId {
                case "rank": gridTitle = "完整榜单"
                case "track": gridTitle = "我的追剧单"
                default: gridTitle = "全部剧场"
                }
                if store.hongguoCompactList {
                    result.append(.hongguoCompactRows(title: gridTitle, items: items))
                } else {
                    result.append(.posterGrid(title: gridTitle, items: items, aspect: .portrait))
                }
            }

        case .landscape:
            appendHero(limit: 4)
            appendResume()
            appendShelves()
            if !items.isEmpty {
                result.append(.landscapeGrid(title: nil, items: items))
            }

        case .waterfall:
            appendShelves()
            if !items.isEmpty {
                result.append(.waterfall(title: nil, items: items))
            }

        case .poster:
            appendHero(limit: 4)
            appendResume()
            if channelId != "mine" {
                appendTop10(title: mode == .renren ? "Top 10 口碑热播" : "Top 10 热播片单", order: sortedByScore)
            }
            appendShelves()
            if !items.isEmpty {
                result.append(.posterGrid(title: "全部片单", items: items, aspect: .poster))
            }

        case .shortVideo:
            appendHero(limit: 4)
            appendResume()
            appendShelves()
            if !items.isEmpty {
                result.append(.shortGrid(title: channel.title, items: items))
            }

        case .liveHub:
            appendHero(limit: 4)
            result.append(.multiLiveCallout)
            appendShelves()
            if !items.isEmpty {
                result.append(.liveGrid(title: "全部直播间", items: items))
            }

        case .books:
            appendHero(limit: 4)
            appendResume()
            appendShelves()
            if !items.isEmpty {
                result.append(.bookRows(title: channel.title, items: items))
            }

        case .audio:
            appendHero(limit: 4)
            appendResume()
            appendShelves()
            if !items.isEmpty {
                result.append(.audioRows(title: channel.title, items: items))
            }
        }

        return result
    }

    private func heroShowcaseItems(hero: MediaCard?, pool: [MediaCard], limit: Int) -> [MediaCard] {
        var result: [MediaCard] = []
        var seen = Set<String>()
        if let hero {
            seen.insert("\(hero.source.rawValue)-\(hero.id)")
            result.append(hero)
        }
        for card in pool {
            let key = "\(card.source.rawValue)-\(card.id)"
            if seen.insert(key).inserted {
                result.append(card)
            }
            if result.count >= limit {
                break
            }
        }
        return result
    }

    /// Only the first non-swipe browse tab of a mode shows the compact resume strip so secondary
    /// tabs (榜单, 追剧, 分类等) stay focused on discovery.
    private func isPrimaryBrowseChannel(_ channel: ChannelTab) -> Bool {
        guard channel.kind != .live, channel.id != "rank", channel.id != "track" else { return false }
        let firstBrowse = channels.first(where: { !$0.kind.isImmersiveSwipe })
        return firstBrowse?.id == channel.id
    }

    /// Strict same-mode resume item: full cross-platform history lives in 片库 → 继续观看.
    private func currentModeResumeItem(for mode: ModeID, pool: [MediaCard]) -> MediaCard? {
        if let hit = store.watchHistory.first(where: { $0.source == mode }) {
            return hit
        }
        return pool.first(where: { $0.source == mode && $0.progressFraction > 0.01 })
    }

    private func sortedByScore(_ items: [MediaCard]) -> [MediaCard] {
        items.sorted { lhs, rhs in
            let l = Double(lhs.score) ?? 0
            let r = Double(rhs.score) ?? 0
            if abs(l - r) > 0.001 {
                return l > r
            }
            return lhs.id < rhs.id
        }
    }

    // MARK: - Hero Actions & Live Collection Sync

    /// Collects in the card's platform account; the mark shows at once and rolls back on a refusal.
    private func toggleCollection(_ card: MediaCard) {
        let wanted = !store.isCollected(card)
        let actionVerb: String
        if card.source.isReaderMode {
            actionVerb = wanted ? "已加入书架" : "已移出书架"
        } else if card.source.group == .vodDrama || card.source.content == .drama {
            actionVerb = wanted ? "已加入追剧" : "已取消追剧"
        } else {
            actionVerb = wanted ? "已加入收藏" : "已移出收藏"
        }
        Task { [weak self] in
            do {
                try await self?.store.setCollectedRemotely(wanted, card: card)
                guard let self else { return }
                ToastPresenter.show("\(actionVerb)「\(card.title)」", in: self)
            } catch {
                guard let self else { return }
                ToastPresenter.show("操作失败：\(error.localizedDescription)", in: self)
            }
            self?.refreshVisibleHeroCollectionStates()
        }
    }

    private func refreshVisibleHeroCollectionStates() {
        guard collectionView != nil,
              case .cinematicHero(let heroItems) = sections.first else {
            return
        }
        for indexPath in collectionView.indexPathsForVisibleItems where indexPath.section == 0 {
            guard heroItems.indices.contains(indexPath.item),
                  let cell = collectionView.cellForItem(at: indexPath) as? CinematicHeroCell else {
                continue
            }
            let card = heroItems[indexPath.item]
            cell.updateCollected(store.isCollected(card), source: card.source)
        }
    }

    // MARK: - Actions & Observers

    @objc private func didTapModeSwitcher() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        router.presentModeDeck(from: self)
    }

    @objc private func didTapSearch() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        router.switchToSearchTab()
    }

    @objc private func didTapModeQuickAction() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        switch store.activeMode {
        case .live:
            didTapMultiLive()
        default:
            break
        }
    }

    private func toggleHongguoLayout() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        store.toggleHongguoLayout()
        reloadFeedContent(scrollToTop: false)
    }

    /// Opens the 2×2 grid on the first live room on screen.
    @objc private func didTapMultiLive() {
        let onScreen = sections.flatMap(\.playlist).first(where: \.isLive)
        guard let first = onScreen else {
            ToastPresenter.show("暂无开播的直播间", in: self)
            return
        }
        router.openLongPlayer(card: first, episodeIndex: 0, multiLive: true, from: self)
    }

    @objc private func handlePullToRefresh() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        loadChannels(for: store.activeMode)
        if isDiskChannel(activeChannel), !diskStack.isEmpty {
            loadDiskFolder()
            refreshControl.endRefreshing()
        } else if activeChannel?.kind == .sources {
            Task { [weak self] in
                await self?.store.refreshTvboxSources()
                self?.refreshControl.endRefreshing()
            }
        } else if let key = currentFeedKey {
            loadFeed(key, reset: true)
        } else {
            refreshControl.endRefreshing()
        }
        reloadFeedContent(scrollToTop: false)
    }

    @objc private func handleModeDidChange() {
        reloadForActiveMode(scrollToTop: true)
    }

    /// A login or logout changes which channels a mode has and what they show.
    @objc private func handleAuthDidChange() {
        feedTasks.values.forEach { $0.cancel() }
        feedTasks.removeAll()
        feedStates.removeAll()
        embeddedPageIndexByKey.removeAll()
        embeddedKey = nil
        embeddedLeadingItemKey = nil
        pendingEmbeddedResetKey = nil
        reloadForActiveMode(scrollToTop: false)
    }

    @objc private func handleBrowseChannelSwipe(_ gesture: UISwipeGestureRecognizer) {
        guard !isShowingImmersiveSwipe,
              channels.count > 1,
              let current = activeChannel,
              let activeIdx = channels.firstIndex(where: { $0.id == current.id }) else {
            return
        }
        if collectionView.isDragging {
            let v = collectionView.panGestureRecognizer.velocity(in: collectionView)
            guard abs(v.x) > abs(v.y) * 1.25 else { return }
        }
        let targetIdx = gesture.direction == .left ? activeIdx + 1 : activeIdx - 1
        guard channels.indices.contains(targetIdx) else { return }
        let chosen = channels[targetIdx]
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        store.selectChannel(chosen.id, for: store.activeMode)
        reloadFeedContent(scrollToTop: true)
    }

    @objc private func handleSettingsDidChange() {
        updateBrowseHeaderActions()
        let tabs = store.channels(for: store.activeMode)
        if !tabs.isEmpty, tabs != channels {
            channels = tabs
            reloadFeedContent(scrollToTop: false)
        }
    }

    @objc private func handleHongguoDidSync() {
        for key in feedStates.keys where Self.isHongguoTrack(key) {
            feedTasks.removeValue(forKey: key)?.cancel()
            feedStates[key] = nil
        }
        if let key = currentFeedKey, Self.isHongguoTrack(key) {
            reloadFeedContent(scrollToTop: false)
        }
    }

    private static func isHongguoTrack(_ key: FeedKey) -> Bool {
        key.mode == .hongguo && key.channelId == "track"
    }

    private func deleteHongguoReservation(_ card: MediaCard) {
        let online = card.extra["reservationOnline"]?.boolValue == true
        let itemId = card.extra["subscribeItemId"]?.stringValue ?? card.id
        Task { [weak self] in
            guard let self else { return }
            do {
                try await self.store.client().deleteHongguoReservation(itemId: itemId, seriesId: card.id, online: online)
                for key in self.feedStates.keys where Self.isHongguoTrack(key) {
                    self.feedStates[key]?.items.removeAll { $0.id == card.id }
                }
                self.reloadFeedContent(scrollToTop: false)
                ToastPresenter.show(online ? "已从「已上线」移除「\(card.title)」" : "已取消预约「\(card.title)」", in: self)
            } catch {
                ToastPresenter.show("删除预约失败：\(PlaybackEngine.message(for: error))", in: self)
            }
        }
    }

    @objc private func handleAudioDidChange() {
        refreshBottomOverlayInset()
        if store.activeMode.isAudioMode && !isShowingImmersiveSwipe {
            collectionView.reloadData()
        }
    }

    @objc private func handleLibraryDidChange() {
        if isViewVisible {
            if activeChannel?.kind == .sources {
                reloadFeedContent(scrollToTop: false)
            }
            refreshVisibleHeroCollectionStates()
        } else {
            needsLibraryRefreshOnAppear = true
        }
    }

    private func handleAudioPlayAction(for card: MediaCard) {
        if let active = store.activeAudio, active.card.id == card.id {
            store.toggleAudioPlayPause()
        } else {
            store.startAudio(from: card)
            ToastPresenter.show("正在播放《\(card.title)》", in: self)
        }
    }
}

// MARK: - UICollectionViewDataSource & Delegate

extension BrowseViewController: UICollectionViewDataSource, UICollectionViewDelegate, UICollectionViewDelegateFlowLayout {
    func scrollViewDidScroll(_ scrollView: UIScrollView) {
        if scrollView === channelCollectionView || scrollView === immersiveChannelCollectionView,
           let strip = scrollView as? UICollectionView {
            updateEdgeFade(strip)
            return
        }
        guard scrollView === collectionView else { return }
        syncBrowseHeaderWithScroll()
        let remaining = scrollView.contentSize.height - scrollView.contentOffset.y - scrollView.bounds.height
        if remaining < scrollView.bounds.height, let key = currentFeedKey, feedStates[key]?.hasMore == true {
            loadFeed(key, reset: false)
        }
    }

    func numberOfSections(in collectionView: UICollectionView) -> Int {
        if collectionView === channelCollectionView || collectionView === immersiveChannelCollectionView {
            return 1
        }
        return sections.count
    }

    func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int {
        if collectionView === channelCollectionView || collectionView === immersiveChannelCollectionView {
            return channels.count
        }
        return sections[section].itemCount
    }

    func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell {
        if collectionView === channelCollectionView || collectionView === immersiveChannelCollectionView {
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: ChannelTabCell.reuseId,
                for: indexPath
            ) as? ChannelTabCell else {
                return UICollectionViewCell()
            }
            let tab = channels[indexPath.item]
            let isSelected = tab.id == (activeChannel?.id ?? store.activeChannelId(for: store.activeMode))
            let style: ChannelTabCell.Style = collectionView === immersiveChannelCollectionView
                ? .immersive
                : .browseAdaptive(overlayProgress: hasCinematicHero ? headerSolidProgress : 1.0)
            cell.configure(
                title: tab.title,
                selected: isSelected,
                accent: Theme.accent(for: store.activeMode),
                style: style
            )
            return cell
        }

        let section = sections[indexPath.section]
        switch section {
        case .cinematicHero(let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: CinematicHeroCell.reuseId,
                for: indexPath
            ) as? CinematicHeroCell else { return UICollectionViewCell() }
            let card = items[indexPath.item]
            cell.configure(
                with: card,
                isCollected: store.isCollected(card),
                pageIndex: indexPath.item,
                pageCount: items.count,
                onPlay: { [weak self] in
                    guard let self else { return }
                    self.router.openCard(card, playlist: items, from: self)
                },
                onCollect: { [weak self] in
                    self?.toggleCollection(card)
                }
            )
            return cell

        case .filterBar(let groups, let expanded):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: FilterChipBarCell.reuseId,
                for: indexPath
            ) as? FilterChipBarCell else { return UICollectionViewCell() }
            let group = groups.indices.contains(indexPath.item) ? groups[indexPath.item] : nil
            // The first row carries the fold toggle, with how many folded rows are set.
            var toggle: FilterChipBarCell.Toggle?
            if indexPath.item == 0, groups.count > 1 {
                let setCount = groups.dropFirst().filter { group in
                    let chosen = selectedFilter[group.key] ?? ""
                    return !chosen.isEmpty && chosen != group.options.first?.value
                }.count
                toggle = FilterChipBarCell.Toggle(expanded: expanded, activeCount: setCount) { [weak self] in
                    guard let self else { return }
                    UIImpactFeedbackGenerator(style: .light).impactOccurred()
                    self.filtersExpanded.toggle()
                    self.reloadFeedContent(scrollToTop: false)
                }
            }
            cell.configure(
                group: group,
                selectedValue: group.map { selectedFilter[$0.key] ?? $0.options.first?.value ?? "" } ?? "",
                accent: Theme.accent(for: store.activeMode),
                toggle: toggle,
                onSelect: { [weak self] value in
                    guard let self, let group else { return }
                    self.selectFilter(value, for: group)
                }
            )
            return cell

        case .status(let status):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: BrowseStatusCell.reuseId,
                for: indexPath
            ) as? BrowseStatusCell else { return UICollectionViewCell() }
            cell.statusView.configure(status: status, accent: Theme.accent(for: store.activeMode)) { [weak self] action in
                self?.performStatusAction(action)
            }
            return cell

        case .diskRows(let rows):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: BrowseSourceRowCell.reuseId,
                for: indexPath
            ) as? BrowseSourceRowCell else { return UICollectionViewCell() }
            switch rows[indexPath.item] {
            case .up(let title):
                cell.configure(symbol: "arrow.uturn.backward", title: title, subtitle: diskStack.last.map { "\($0.name) · \($0.path)" } ?? "", status: nil)
            case .disk(let card):
                cell.configure(symbol: "externaldrive.connected.to.line.below", title: card.title, subtitle: card.subtitle, status: nil)
            case .entry(let entry):
                let symbol = entry.isDirectory ? "folder.fill" : (entry.isVideo ? "play.rectangle.fill" : "doc")
                let size = entry.isDirectory ? "文件夹" : ByteCountFormatter.string(fromByteCount: entry.sizeBytes, countStyle: .file)
                cell.configure(symbol: symbol, title: entry.name, subtitle: size, status: nil)
            }
            return cell

        case .multiLiveCallout:
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: MultiLiveCalloutCell.reuseId,
                for: indexPath
            ) as? MultiLiveCalloutCell else { return UICollectionViewCell() }
            cell.configure(accent: Theme.accent(for: .live)) { [weak self] in
                self?.didTapMultiLive()
            }
            return cell

        case .continueResume(let card):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: ContinueResumeStripCell.reuseId,
                for: indexPath
            ) as? ContinueResumeStripCell else { return UICollectionViewCell() }
            cell.configure(
                with: card,
                accent: Theme.accent(for: store.activeMode),
                onDismiss: { [weak self] in
                    guard let self else { return }
                    self.dismissedResumeModes.insert(self.store.activeMode)
                    self.reloadFeedContent(scrollToTop: false)
                }
            )
            return cell

        case .rankedTop10(_, let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: RankedPosterCardCell.reuseId,
                for: indexPath
            ) as? RankedPosterCardCell else { return UICollectionViewCell() }
            cell.configure(with: items[indexPath.item], rank: indexPath.item + 1)
            return cell

        case .shelf(let shelf):
            let card = shelf.items[indexPath.item]
            if card.isLive {
                guard let cell = collectionView.dequeueReusableCell(
                    withReuseIdentifier: LiveRoomCardCell.reuseId,
                    for: indexPath
                ) as? LiveRoomCardCell else { return UICollectionViewCell() }
                cell.configure(with: card)
                return cell
            } else if shelf.aspect == .landscape {
                guard let cell = collectionView.dequeueReusableCell(
                    withReuseIdentifier: LandscapeVideoCardCell.reuseId,
                    for: indexPath
                ) as? LandscapeVideoCardCell else { return UICollectionViewCell() }
                cell.configure(with: card)
                return cell
            } else {
                guard let cell = collectionView.dequeueReusableCell(
                    withReuseIdentifier: DramaPosterCardCell.reuseId,
                    for: indexPath
                ) as? DramaPosterCardCell else { return UICollectionViewCell() }
                cell.configure(with: card, aspectOverride: shelf.aspect)
                return cell
            }

        case .shortGrid(_, let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: ShortVideoCardCell.reuseId,
                for: indexPath
            ) as? ShortVideoCardCell else { return UICollectionViewCell() }
            cell.configure(with: items[indexPath.item])
            return cell

        case .waterfall(_, let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: ShortVideoCardCell.reuseId,
                for: indexPath
            ) as? ShortVideoCardCell else { return UICollectionViewCell() }
            let card = items[indexPath.item]
            cell.configure(with: card, coverRatio: card.coverRatio)
            return cell

        case .posterGrid(_, let items, let aspect):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: DramaPosterCardCell.reuseId,
                for: indexPath
            ) as? DramaPosterCardCell else { return UICollectionViewCell() }
            cell.configure(with: items[indexPath.item], aspectOverride: aspect)
            return cell

        case .hongguoCompactRows(_, let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: HongguoCompactRowCell.reuseId,
                for: indexPath
            ) as? HongguoCompactRowCell else { return UICollectionViewCell() }
            cell.configure(with: items[indexPath.item])
            return cell

        case .landscapeGrid(_, let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: LandscapeVideoCardCell.reuseId,
                for: indexPath
            ) as? LandscapeVideoCardCell else { return UICollectionViewCell() }
            cell.configure(with: items[indexPath.item])
            return cell

        case .liveGrid(_, let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: LiveRoomCardCell.reuseId,
                for: indexPath
            ) as? LiveRoomCardCell else { return UICollectionViewCell() }
            cell.configure(with: items[indexPath.item])
            return cell

        case .bookRows(_, let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: BookListRowCell.reuseId,
                for: indexPath
            ) as? BookListRowCell else { return UICollectionViewCell() }
            cell.configure(with: items[indexPath.item])
            return cell

        case .audioRows(_, let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: AudioRowCell.reuseId,
                for: indexPath
            ) as? AudioRowCell else { return UICollectionViewCell() }
            let card = items[indexPath.item]
            let isPlaying = store.activeAudio?.card.id == card.id && store.activeAudio?.isPlaying == true
            cell.configure(with: card, isPlaying: isPlaying) { [weak self] in
                self?.handleAudioPlayAction(for: card)
            }
            return cell

        case .tvboxSources(let items):
            guard let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: BrowseSourceRowCell.reuseId,
                for: indexPath
            ) as? BrowseSourceRowCell else { return UICollectionViewCell() }
            cell.configure(with: items[indexPath.item])
            return cell
        }
    }

    func collectionView(
        _ collectionView: UICollectionView,
        viewForSupplementaryElementOfKind kind: String,
        at indexPath: IndexPath
    ) -> UICollectionReusableView {
        guard collectionView === self.collectionView,
              kind == UICollectionView.elementKindSectionHeader,
              let header = collectionView.dequeueReusableSupplementaryView(
                  ofKind: kind,
                  withReuseIdentifier: ShelfSectionHeaderView.reuseId,
                  for: indexPath
              ) as? ShelfSectionHeaderView,
              sections.indices.contains(indexPath.section),
              let info = sections[indexPath.section].headerInfo else {
            return UICollectionReusableView()
        }
        let section = sections[indexPath.section]
        switch section {
        case .posterGrid, .hongguoCompactRows:
            if store.activeMode == .hongguo {
                header.configure(
                    title: info.title,
                    subtitle: info.subtitle,
                    actionTitle: store.hongguoCompactList ? "海报视图" : "列表视图",
                    accent: Theme.textSecondary,
                    onAction: { [weak self] in
                        self?.toggleHongguoLayout()
                    }
                )
            } else {
                header.configure(title: info.title, subtitle: info.subtitle)
            }
        default:
            header.configure(title: info.title, subtitle: info.subtitle)
        }
        return header
    }

    func collectionView(_ collectionView: UICollectionView, didSelectItemAt indexPath: IndexPath) {
        if collectionView === channelCollectionView || collectionView === immersiveChannelCollectionView {
            guard channels.indices.contains(indexPath.item) else { return }
            let chosen = channels[indexPath.item]
            UIImpactFeedbackGenerator(style: .light).impactOccurred()
            store.selectChannel(chosen.id, for: store.activeMode)
            reloadFeedContent(scrollToTop: true)
            return
        }

        guard sections.indices.contains(indexPath.section) else { return }
        let section = sections[indexPath.section]

        switch section {
        case .filterBar, .status, .multiLiveCallout:
            return
        case .diskRows(let rows):
            if rows.indices.contains(indexPath.item) {
                didSelectDiskRow(rows[indexPath.item])
            }
            return
        case .tvboxSources(let sources):
            if sources.indices.contains(indexPath.item) {
                activateSource(sources[indexPath.item])
            }
            return
        case .cinematicHero(let items):
            guard items.indices.contains(indexPath.item) else { return }
            router.openCard(items[indexPath.item], playlist: items, from: self)
            return
        case .continueResume(let card):
            router.openCard(card, playlist: [card], from: self)
            return
        default:
            guard let card = section.card(at: indexPath.item) else { return }
            router.openCard(card, playlist: section.playlist, from: self)
        }
    }

    func collectionView(
        _ collectionView: UICollectionView,
        contextMenuConfigurationForItemAt indexPath: IndexPath,
        point: CGPoint
    ) -> UIContextMenuConfiguration? {
        guard collectionView === self.collectionView,
              sections.indices.contains(indexPath.section),
              let card = sections[indexPath.section].card(at: indexPath.item) else {
            return nil
        }

        return UIContextMenuConfiguration(identifier: nil, previewProvider: nil) { [weak self] _ in
            guard let self else { return nil }
            let collected = self.store.isCollected(card)

            let detailAction = UIAction(title: "查看详情", image: UIImage(systemName: "info.circle")) { [weak self] _ in
                guard let self else { return }
                self.router.openDetail(for: card, from: self)
            }

            let collectAction = UIAction(
                title: collected ? "移出收藏" : "加入收藏",
                image: UIImage(systemName: collected ? "bookmark.slash" : "bookmark")
            ) { [weak self] _ in
                self?.toggleCollection(card)
            }

            let creatorAction = UIAction(
                title: "查看创作者 · \(card.author)",
                image: UIImage(systemName: "person.crop.circle")
            ) { [weak self] _ in
                guard let self else { return }
                self.router.openCreator(of: card, from: self)
            }

            var children = [detailAction, collectAction, creatorAction]
            if card.source == .hongguo, card.extra["isReservation"]?.boolValue == true {
                let online = card.extra["reservationOnline"]?.boolValue == true
                children.append(UIAction(
                    title: online ? "从「已上线」移除" : "取消预约",
                    image: UIImage(systemName: "calendar.badge.minus"),
                    attributes: .destructive
                ) { [weak self] _ in
                    self?.deleteHongguoReservation(card)
                })
            }
            return UIMenu(title: card.title, children: children)
        }
    }

    func collectionView(
        _ collectionView: UICollectionView,
        layout collectionViewLayout: UICollectionViewLayout,
        sizeForItemAt indexPath: IndexPath
    ) -> CGSize {
        guard channels.indices.contains(indexPath.item) else { return .zero }
        let title = channels[indexPath.item].title as NSString
        if collectionView === immersiveChannelCollectionView {
            let width = ceil(title.size(withAttributes: [.font: UIFont.systemFont(ofSize: 16, weight: .semibold)]).width)
            return CGSize(width: width + 8, height: 44)
        }
        let width = ceil(title.size(withAttributes: [.font: UIFont.systemFont(ofSize: 15, weight: .semibold)]).width)
        return CGSize(width: width + 10, height: 44)
    }

    func collectionView(
        _ collectionView: UICollectionView,
        layout collectionViewLayout: UICollectionViewLayout,
        insetForSectionAt section: Int
    ) -> UIEdgeInsets {
        if collectionView === immersiveChannelCollectionView {
            let spacing: CGFloat = 12
            let totalWidth = channels.enumerated().reduce(CGFloat(0)) { partial, entry in
                let w = ceil((entry.element.title as NSString).size(
                    withAttributes: [.font: UIFont.systemFont(ofSize: 16, weight: .semibold)]
                ).width) + 8
                return partial + w + (entry.offset > 0 ? spacing : 0)
            }
            let available = collectionView.bounds.width
            if available > totalWidth + 12 {
                let side = floor((available - totalWidth) / 2.0)
                return UIEdgeInsets(top: 0, left: side, bottom: 0, right: side)
            }
            return UIEdgeInsets(top: 0, left: 6, bottom: 0, right: 6)
        }
        return UIEdgeInsets(top: 0, left: 2, bottom: 0, right: 6)
    }
}

// MARK: - UICollectionViewDataSourcePrefetching

extension BrowseViewController: UICollectionViewDataSourcePrefetching {
    private func prefetchURLGroups(for indexPaths: [IndexPath]) -> (hero: [URL], cards: [URL]) {
        var heroURLs: [URL] = []
        var cardURLs: [URL] = []
        var seen = Set<URL>()

        func appendURL(_ url: URL?, isHero: Bool) {
            guard let url, seen.insert(url).inserted else { return }
            if isHero {
                heroURLs.append(url)
            } else {
                cardURLs.append(url)
            }
        }

        for indexPath in indexPaths {
            guard sections.indices.contains(indexPath.section) else { continue }
            let section = sections[indexPath.section]
            if case .cinematicHero = section {
                if let card = section.card(at: indexPath.item) {
                    appendURL(card.coverURL, isHero: true)
                    appendURL(card.authorAvatarURL, isHero: false)
                }
            } else if let card = section.card(at: indexPath.item) {
                appendURL(card.coverURL, isHero: false)
                appendURL(card.authorAvatarURL, isHero: false)
            } else if case .diskRows(let rows) = section, rows.indices.contains(indexPath.item) {
                switch rows[indexPath.item] {
                case .disk(let card):
                    appendURL(card.coverURL, isHero: false)
                case .entry(let entry):
                    appendURL(entry.coverURL, isHero: false)
                case .up:
                    break
                }
            }
        }
        return (heroURLs, cardURLs)
    }

    func collectionView(_ collectionView: UICollectionView, prefetchItemsAt indexPaths: [IndexPath]) {
        guard collectionView === self.collectionView else { return }
        let groups = prefetchURLGroups(for: indexPaths)
        let scale = max(traitCollection.displayScale, 2.0)
        let cardPixelSize = CGSize(width: 220 * scale, height: 300 * scale)
        if !groups.hero.isEmpty {
            let hero = groups.hero
            Task {
                await ImagePipeline.shared.prefetch(urls: hero, targetPixelSize: nil)
            }
        }
        if !groups.cards.isEmpty {
            let cards = groups.cards
            Task {
                await ImagePipeline.shared.prefetch(urls: cards, targetPixelSize: cardPixelSize)
            }
        }
    }

    func collectionView(_ collectionView: UICollectionView, cancelPrefetchingForItemsAt indexPaths: [IndexPath]) {
        guard collectionView === self.collectionView else { return }
        let groups = prefetchURLGroups(for: indexPaths)
        let allURLs = groups.hero + groups.cards
        guard !allURLs.isEmpty else { return }
        Task {
            await ImagePipeline.shared.cancelPrefetch(urls: allURLs)
        }
    }
}

// MARK: - UIGestureRecognizerDelegate (Browse Horizontal Channel Switching)

extension BrowseViewController: UIGestureRecognizerDelegate {
    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        guard gestureRecognizer === channelSwipeLeftGesture || gestureRecognizer === channelSwipeRightGesture else {
            return true
        }
        guard !isShowingImmersiveSwipe, channels.count > 1 else { return false }

        if gestureRecognizer === channelSwipeRightGesture,
           (navigationController?.viewControllers.count ?? 0) > 1,
           touch.location(in: view).x <= 32 {
            return false
        }

        // Ignore touches inside any orthogonal compositional shelf or nested horizontal scroll view (e.g. filter chips).
        var cursor: UIView? = touch.view
        while let current = cursor, current !== collectionView {
            if current is UIScrollView {
                return false
            }
            cursor = current.superview
        }

        let pointInCollection = touch.location(in: collectionView)
        if let indexPath = collectionView.indexPathForItem(at: pointInCollection),
           sections.indices.contains(indexPath.section),
           sections[indexPath.section].isHorizontallyScrollable {
            return false
        }

        return true
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        guard gestureRecognizer === channelSwipeLeftGesture || gestureRecognizer === channelSwipeRightGesture else {
            return false
        }
        return otherGestureRecognizer === collectionView.panGestureRecognizer
    }
}

// MARK: - Color Blending Helper for Scroll-Driven Floating Chrome

private extension UIColor {
    static func blended(from start: UIColor, to end: UIColor, progress: CGFloat, traits: UITraitCollection) -> UIColor {
        let t = min(max(progress, 0), 1)
        var r1: CGFloat = 0, g1: CGFloat = 0, b1: CGFloat = 0, a1: CGFloat = 0
        var r2: CGFloat = 0, g2: CGFloat = 0, b2: CGFloat = 0, a2: CGFloat = 0
        start.resolvedColor(with: traits).getRed(&r1, green: &g1, blue: &b1, alpha: &a1)
        end.resolvedColor(with: traits).getRed(&r2, green: &g2, blue: &b2, alpha: &a2)
        return UIColor(
            red: r1 + (r2 - r1) * t,
            green: g1 + (g2 - g1) * t,
            blue: b1 + (b2 - b1) * t,
            alpha: a1 + (a2 - a1) * t
        )
    }
}

// MARK: - Clean Text-Underline Channel Tab Cell (Browse Hero-Adaptive & Immersive Overlay)

@MainActor
private final class ChannelTabCell: UICollectionViewCell {
    static let reuseId = "ChannelTabCell"

    enum Style {
        case browseAdaptive(overlayProgress: CGFloat)
        case immersive
    }

    private let titleLabel = UILabel()
    private let indicatorBar = UIView()
    private var indicatorWidthConstraint: NSLayoutConstraint!
    private var indicatorBottomConstraint: NSLayoutConstraint!

    private var currentSelected = false
    private var currentAccent = Theme.accent(for: .douyin)
    private var currentStyle: Style = .browseAdaptive(overlayProgress: 0)

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        contentView.backgroundColor = .clear

        titleLabel.textAlignment = .center
        titleLabel.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(titleLabel)

        indicatorBar.layer.cornerRadius = 1.25
        indicatorBar.layer.cornerCurve = .continuous
        indicatorBar.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(indicatorBar)

        indicatorWidthConstraint = indicatorBar.widthAnchor.constraint(equalToConstant: 18)
        indicatorBottomConstraint = indicatorBar.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -3)

        NSLayoutConstraint.activate([
            titleLabel.centerXAnchor.constraint(equalTo: contentView.centerXAnchor),
            titleLabel.centerYAnchor.constraint(equalTo: contentView.centerYAnchor, constant: -1),

            indicatorBar.centerXAnchor.constraint(equalTo: contentView.centerXAnchor),
            indicatorWidthConstraint,
            indicatorBar.heightAnchor.constraint(equalToConstant: 2.5),
            indicatorBottomConstraint,
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: ChannelTabCell, _) in
            self.applyStyle()
        }
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(title: String, selected: Bool, accent: UIColor, style: Style) {
        titleLabel.text = title
        currentSelected = selected
        currentAccent = accent
        currentStyle = style
        applyStyle()
    }

    func updateOverlayProgress(_ progress: CGFloat) {
        guard case .browseAdaptive = currentStyle else { return }
        currentStyle = .browseAdaptive(overlayProgress: progress)
        applyStyle()
    }

    private func applyStyle() {
        switch currentStyle {
        case .browseAdaptive(let progress):
            let p = min(max(progress, 0), 1)
            titleLabel.font = .systemFont(ofSize: currentSelected ? 15 : 14.5, weight: currentSelected ? .semibold : .medium)
            if currentSelected {
                titleLabel.textColor = .blended(from: .white, to: Theme.textPrimary, progress: p, traits: traitCollection)
            } else {
                titleLabel.textColor = .blended(
                    from: UIColor(white: 1.0, alpha: 0.72),
                    to: Theme.textSecondary,
                    progress: p,
                    traits: traitCollection
                )
            }

            let shadowAlpha = Float(0.42 * (1.0 - p))
            titleLabel.layer.shadowColor = UIColor.black.cgColor
            titleLabel.layer.shadowOpacity = shadowAlpha
            titleLabel.layer.shadowRadius = 3
            titleLabel.layer.shadowOffset = CGSize(width: 0, height: 1)

            indicatorBar.isHidden = !currentSelected
            indicatorBar.backgroundColor = .blended(from: .white, to: currentAccent, progress: p, traits: traitCollection)
            indicatorBar.layer.shadowColor = UIColor.black.cgColor
            indicatorBar.layer.shadowOpacity = Float(0.32 * (1.0 - p))
            indicatorBar.layer.shadowRadius = 2
            indicatorBar.layer.shadowOffset = CGSize(width: 0, height: 1)
            indicatorWidthConstraint.constant = 18
            indicatorBottomConstraint.constant = -2

        case .immersive:
            titleLabel.font = .systemFont(ofSize: currentSelected ? 16.5 : 15.5, weight: currentSelected ? .bold : .medium)
            titleLabel.textColor = currentSelected ? .white : UIColor(white: 1.0, alpha: 0.74)
            titleLabel.layer.shadowColor = UIColor.black.cgColor
            titleLabel.layer.shadowOpacity = 0.52
            titleLabel.layer.shadowRadius = 3
            titleLabel.layer.shadowOffset = CGSize(width: 0, height: 1)
            indicatorBar.backgroundColor = .white
            indicatorBar.isHidden = !currentSelected
            indicatorBar.layer.shadowColor = UIColor.black.cgColor
            indicatorBar.layer.shadowOpacity = 0.40
            indicatorBar.layer.shadowRadius = 2
            indicatorBar.layer.shadowOffset = CGSize(width: 0, height: 1)
            indicatorWidthConstraint.constant = 20
            indicatorBottomConstraint.constant = -4
        }
    }
}

// MARK: - Floating Mode Pill & Header Action Buttons (Scroll-Adaptive)

@MainActor
private final class FloatingModePillButton: UIControl {
    private let pillBackground = UIView()
    private let iconView = UIImageView()
    private let titleLabel = UILabel()
    private let accentDot = UIView()
    private let chevronView = UIImageView()

    private var overlayProgress: CGFloat = 0

    override init(frame: CGRect) {
        super.init(frame: frame)

        pillBackground.applyContinuousCorners(17)
        pillBackground.layer.borderWidth = 0.5
        pillBackground.layer.shadowColor = UIColor.black.cgColor
        pillBackground.layer.shadowRadius = 6
        pillBackground.layer.shadowOffset = CGSize(width: 0, height: 2)
        pillBackground.isUserInteractionEnabled = false
        pillBackground.translatesAutoresizingMaskIntoConstraints = false
        addSubview(pillBackground)

        iconView.contentMode = .scaleAspectFit
        iconView.applyContinuousCorners(5.5)
        iconView.clipsToBounds = true
        iconView.translatesAutoresizingMaskIntoConstraints = false

        titleLabel.font = .systemFont(ofSize: 14, weight: .semibold)
        titleLabel.lineBreakMode = .byTruncatingTail
        titleLabel.translatesAutoresizingMaskIntoConstraints = false

        accentDot.layer.cornerRadius = 2.5
        accentDot.translatesAutoresizingMaskIntoConstraints = false

        let chevCfg = UIImage.SymbolConfiguration(pointSize: 9.5, weight: .bold)
        chevronView.image = UIImage(systemName: "chevron.down", withConfiguration: chevCfg)
        chevronView.translatesAutoresizingMaskIntoConstraints = false

        pillBackground.addSubview(iconView)
        pillBackground.addSubview(titleLabel)
        pillBackground.addSubview(accentDot)
        pillBackground.addSubview(chevronView)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 34),

            pillBackground.topAnchor.constraint(equalTo: topAnchor),
            pillBackground.leadingAnchor.constraint(equalTo: leadingAnchor),
            pillBackground.trailingAnchor.constraint(equalTo: trailingAnchor),
            pillBackground.bottomAnchor.constraint(equalTo: bottomAnchor),

            iconView.leadingAnchor.constraint(equalTo: pillBackground.leadingAnchor, constant: 6),
            iconView.centerYAnchor.constraint(equalTo: pillBackground.centerYAnchor),
            iconView.widthAnchor.constraint(equalToConstant: 22),
            iconView.heightAnchor.constraint(equalToConstant: 22),

            titleLabel.leadingAnchor.constraint(equalTo: iconView.trailingAnchor, constant: 7),
            titleLabel.centerYAnchor.constraint(equalTo: pillBackground.centerYAnchor),

            accentDot.leadingAnchor.constraint(equalTo: titleLabel.trailingAnchor, constant: 5),
            accentDot.centerYAnchor.constraint(equalTo: pillBackground.centerYAnchor),
            accentDot.widthAnchor.constraint(equalToConstant: 5),
            accentDot.heightAnchor.constraint(equalToConstant: 5),

            chevronView.leadingAnchor.constraint(equalTo: accentDot.trailingAnchor, constant: 4),
            chevronView.trailingAnchor.constraint(equalTo: pillBackground.trailingAnchor, constant: -10),
            chevronView.centerYAnchor.constraint(equalTo: pillBackground.centerYAnchor),
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: FloatingModePillButton, _) in
            self.applyColors()
        }
        applyColors()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
        bounds.insetBy(dx: -4, dy: -5).contains(point)
    }

    override var isHighlighted: Bool {
        didSet {
            UIView.animate(withDuration: 0.14) {
                self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.96, y: 0.96) : .identity
                self.alpha = self.isHighlighted ? 0.82 : 1.0
            }
        }
    }

    func configure(mode: ModeID) {
        ModeIcon.apply(mode, to: iconView)
        titleLabel.text = mode.label
        accentDot.backgroundColor = Theme.accent(for: mode)
        accessibilityLabel = "当前平台 \(mode.label)，点击切换"
    }

    func updateOverlayProgress(_ progress: CGFloat) {
        overlayProgress = min(max(progress, 0), 1)
        applyColors()
    }

    private func applyColors() {
        let p = overlayProgress
        let solidFill: UIColor = traitCollection.userInterfaceStyle == .dark ? Theme.surfaceElevated : Theme.surface
        pillBackground.backgroundColor = .blended(
            from: UIColor(white: 0.06, alpha: 0.28),
            to: solidFill,
            progress: p,
            traits: traitCollection
        )
        pillBackground.layer.borderColor = UIColor.blended(
            from: UIColor(white: 1.0, alpha: 0.16),
            to: Theme.hairline,
            progress: p,
            traits: traitCollection
        ).cgColor
        pillBackground.layer.shadowOpacity = Float(0.16 * (1.0 - p))
        titleLabel.textColor = .blended(from: .white, to: Theme.textPrimary, progress: p, traits: traitCollection)
        chevronView.tintColor = .blended(
            from: UIColor(white: 1.0, alpha: 0.80),
            to: Theme.textSecondary,
            progress: p,
            traits: traitCollection
        )
    }
}

@MainActor
private final class FloatingHeaderActionButton: UIControl {
    private let bgView = UIView()
    private let iconView = UIImageView()
    private let titleLabel = UILabel()
    private let stack = UIStackView()

    private var leadingConstraint: NSLayoutConstraint!
    private var trailingConstraint: NSLayoutConstraint!
    private var minWidthConstraint: NSLayoutConstraint!
    private var overlayProgress: CGFloat = 0

    override init(frame: CGRect) {
        super.init(frame: frame)

        bgView.applyContinuousCorners(17)
        bgView.layer.borderWidth = 0.5
        bgView.layer.shadowColor = UIColor.black.cgColor
        bgView.layer.shadowRadius = 6
        bgView.layer.shadowOffset = CGSize(width: 0, height: 2)
        bgView.isUserInteractionEnabled = false
        bgView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(bgView)

        iconView.contentMode = .scaleAspectFit
        iconView.translatesAutoresizingMaskIntoConstraints = false

        titleLabel.font = .systemFont(ofSize: 12.5, weight: .semibold)
        titleLabel.isHidden = true
        titleLabel.setContentCompressionResistancePriority(.required, for: .horizontal)

        stack.axis = .horizontal
        stack.alignment = .center
        stack.spacing = 4
        stack.isUserInteractionEnabled = false
        stack.addArrangedSubview(iconView)
        stack.addArrangedSubview(titleLabel)
        stack.translatesAutoresizingMaskIntoConstraints = false
        bgView.addSubview(stack)

        leadingConstraint = stack.leadingAnchor.constraint(equalTo: bgView.leadingAnchor, constant: 8)
        trailingConstraint = stack.trailingAnchor.constraint(equalTo: bgView.trailingAnchor, constant: -8)
        minWidthConstraint = widthAnchor.constraint(greaterThanOrEqualToConstant: 34)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 34),
            minWidthConstraint,

            bgView.topAnchor.constraint(equalTo: topAnchor),
            bgView.leadingAnchor.constraint(equalTo: leadingAnchor),
            bgView.trailingAnchor.constraint(equalTo: trailingAnchor),
            bgView.bottomAnchor.constraint(equalTo: bottomAnchor),

            stack.centerXAnchor.constraint(equalTo: bgView.centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: bgView.centerYAnchor),
            leadingConstraint,
            trailingConstraint,
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: FloatingHeaderActionButton, _) in
            self.applyColors()
        }
        applyColors()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
        bounds.insetBy(dx: -4, dy: -5).contains(point)
    }

    override var isHighlighted: Bool {
        didSet {
            UIView.animate(withDuration: 0.14) {
                self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.94, y: 0.94) : .identity
                self.alpha = self.isHighlighted ? 0.78 : 1.0
            }
        }
    }

    func configure(symbolName: String, title: String?) {
        let cfg = UIImage.SymbolConfiguration(pointSize: title == nil ? 15 : 13, weight: .semibold)
        iconView.image = UIImage(systemName: symbolName, withConfiguration: cfg)
        if let title, !title.isEmpty {
            titleLabel.isHidden = false
            titleLabel.text = title
            leadingConstraint.constant = 11
            trailingConstraint.constant = -11
        } else {
            titleLabel.isHidden = true
            titleLabel.text = nil
            leadingConstraint.constant = 8
            trailingConstraint.constant = -8
        }
    }

    func updateOverlayProgress(_ progress: CGFloat) {
        overlayProgress = min(max(progress, 0), 1)
        applyColors()
    }

    private func applyColors() {
        let p = overlayProgress
        let solidFill: UIColor = traitCollection.userInterfaceStyle == .dark ? Theme.surfaceElevated : Theme.surface
        bgView.backgroundColor = .blended(
            from: UIColor(white: 0.06, alpha: 0.28),
            to: solidFill,
            progress: p,
            traits: traitCollection
        )
        bgView.layer.borderColor = UIColor.blended(
            from: UIColor(white: 1.0, alpha: 0.16),
            to: Theme.hairline,
            progress: p,
            traits: traitCollection
        ).cgColor
        bgView.layer.shadowOpacity = Float(0.16 * (1.0 - p))
        let ink = UIColor.blended(from: .white, to: Theme.textPrimary, progress: p, traits: traitCollection)
        iconView.tintColor = ink
        titleLabel.textColor = ink
    }
}

// MARK: - Immersive Overlay Mode Pill & Top Legibility Scrim

@MainActor
private final class ImmersiveModePillButton: UIControl {
    private let pillBackground = UIView()
    private let iconView = UIImageView()
    private let titleLabel = UILabel()
    private let chevronView = UIImageView()

    override init(frame: CGRect) {
        super.init(frame: frame)

        pillBackground.backgroundColor = UIColor(white: 0.06, alpha: 0.46)
        pillBackground.applyContinuousCorners(17)
        pillBackground.layer.borderWidth = 1.0 / max(traitCollection.displayScale, 2.0)
        pillBackground.layer.borderColor = UIColor(white: 1.0, alpha: 0.16).cgColor
        pillBackground.isUserInteractionEnabled = false
        pillBackground.translatesAutoresizingMaskIntoConstraints = false
        addSubview(pillBackground)

        iconView.contentMode = .scaleAspectFit
        iconView.applyContinuousCorners(5.5)
        iconView.clipsToBounds = true
        iconView.translatesAutoresizingMaskIntoConstraints = false

        titleLabel.font = .systemFont(ofSize: 13.5, weight: .semibold)
        titleLabel.textColor = .white
        titleLabel.setContentCompressionResistancePriority(.required, for: .horizontal)
        titleLabel.translatesAutoresizingMaskIntoConstraints = false

        let chevCfg = UIImage.SymbolConfiguration(pointSize: 9.5, weight: .bold)
        chevronView.image = UIImage(systemName: "chevron.down", withConfiguration: chevCfg)
        chevronView.tintColor = UIColor(white: 1.0, alpha: 0.78)
        chevronView.translatesAutoresizingMaskIntoConstraints = false

        pillBackground.addSubview(iconView)
        pillBackground.addSubview(titleLabel)
        pillBackground.addSubview(chevronView)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 34),

            pillBackground.topAnchor.constraint(equalTo: topAnchor),
            pillBackground.leadingAnchor.constraint(equalTo: leadingAnchor),
            pillBackground.trailingAnchor.constraint(equalTo: trailingAnchor),
            pillBackground.bottomAnchor.constraint(equalTo: bottomAnchor),

            iconView.leadingAnchor.constraint(equalTo: pillBackground.leadingAnchor, constant: 6),
            iconView.centerYAnchor.constraint(equalTo: pillBackground.centerYAnchor),
            iconView.widthAnchor.constraint(equalToConstant: 22),
            iconView.heightAnchor.constraint(equalToConstant: 22),

            titleLabel.leadingAnchor.constraint(equalTo: iconView.trailingAnchor, constant: 6),
            titleLabel.centerYAnchor.constraint(equalTo: pillBackground.centerYAnchor),

            chevronView.leadingAnchor.constraint(equalTo: titleLabel.trailingAnchor, constant: 4),
            chevronView.trailingAnchor.constraint(equalTo: pillBackground.trailingAnchor, constant: -9),
            chevronView.centerYAnchor.constraint(equalTo: pillBackground.centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
        bounds.insetBy(dx: -4, dy: -6).contains(point)
    }

    override var isHighlighted: Bool {
        didSet {
            UIView.animate(withDuration: 0.14) {
                self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.96, y: 0.96) : .identity
                self.alpha = self.isHighlighted ? 0.80 : 1.0
            }
        }
    }

    func configure(mode: ModeID) {
        ModeIcon.apply(mode, to: iconView)
        titleLabel.text = mode.shortLabel
        accessibilityLabel = "当前平台 \(mode.label)，点击切换"
    }
}

@MainActor
private final class TopGradientScrimView: UIView {
    private let gradientLayer = CAGradientLayer()

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        gradientLayer.colors = [
            UIColor.black.withAlphaComponent(0.64).cgColor,
            UIColor.black.withAlphaComponent(0.32).cgColor,
            UIColor.clear.cgColor,
        ]
        gradientLayer.locations = [0.0, 0.56, 1.0]
        layer.addSublayer(gradientLayer)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        gradientLayer.frame = bounds
    }
}

@MainActor
private final class BottomTabVeilView: UIView {
    private let gradientLayer = CAGradientLayer()

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isUserInteractionEnabled = false
        layer.addSublayer(gradientLayer)
        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: BottomTabVeilView, _) in
            self.updateColors()
        }
        updateColors()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        gradientLayer.frame = bounds
        CATransaction.commit()
    }

    func updateColors() {
        let resolved = Theme.canvas.resolvedColor(with: traitCollection)
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        gradientLayer.colors = [
            resolved.withAlphaComponent(0.0).cgColor,
            resolved.withAlphaComponent(0.32).cgColor,
            resolved.withAlphaComponent(0.68).cgColor,
            resolved.withAlphaComponent(0.86).cgColor,
        ]
        gradientLayer.locations = [0.0, 0.38, 0.72, 1.0]
        CATransaction.commit()
    }
}

// MARK: - Inline Contextual Cells (Server Filter Chips, Compact Resume Strip & Multi-Live Callout)

/// One server filter group as a horizontal chip row.
@MainActor
private final class FilterChipBarCell: UICollectionViewCell {
    static let reuseId = "FilterChipBarCell"

    /// The 筛选 button that folds the rows below the first.
    struct Toggle {
        let expanded: Bool
        /// Folded rows set to something other than their first option.
        let activeCount: Int
        let action: () -> Void
    }

    private let scrollView = UIScrollView()
    private let chipStack = UIStackView()
    private let toggleButton = UIButton(type: .system)
    private var scrollTrailingToToggle: NSLayoutConstraint!
    private var scrollTrailingToEdge: NSLayoutConstraint!
    private var options: [FilterOptionItem] = []
    private var onSelect: ((String) -> Void)?
    private var onToggle: (() -> Void)?

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        contentView.backgroundColor = .clear

        scrollView.showsHorizontalScrollIndicator = false
        scrollView.alwaysBounceHorizontal = true
        scrollView.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(scrollView)

        chipStack.axis = .horizontal
        chipStack.spacing = 6
        chipStack.alignment = .center
        chipStack.translatesAutoresizingMaskIntoConstraints = false
        scrollView.addSubview(chipStack)

        toggleButton.isHidden = true
        toggleButton.setContentHuggingPriority(.required, for: .horizontal)
        toggleButton.setContentCompressionResistancePriority(.required, for: .horizontal)
        toggleButton.addTarget(self, action: #selector(didTapToggle), for: .touchUpInside)
        toggleButton.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(toggleButton)

        scrollTrailingToToggle = scrollView.trailingAnchor.constraint(equalTo: toggleButton.leadingAnchor)
        scrollTrailingToEdge = scrollView.trailingAnchor.constraint(equalTo: contentView.trailingAnchor)

        NSLayoutConstraint.activate([
            scrollView.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 4),
            scrollView.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -4),
            scrollView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            scrollTrailingToEdge,

            toggleButton.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.md),
            toggleButton.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),

            chipStack.topAnchor.constraint(equalTo: scrollView.contentLayoutGuide.topAnchor),
            chipStack.bottomAnchor.constraint(equalTo: scrollView.contentLayoutGuide.bottomAnchor),
            chipStack.leadingAnchor.constraint(equalTo: scrollView.contentLayoutGuide.leadingAnchor, constant: Theme.Space.lg),
            chipStack.trailingAnchor.constraint(equalTo: scrollView.contentLayoutGuide.trailingAnchor, constant: -Theme.Space.lg),
            chipStack.heightAnchor.constraint(equalTo: scrollView.frameLayoutGuide.heightAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(
        group: FilterGroupItem?,
        selectedValue: String,
        accent: UIColor,
        toggle: Toggle?,
        onSelect: @escaping (String) -> Void
    ) {
        self.onSelect = onSelect
        onToggle = toggle?.action
        toggleButton.isHidden = toggle == nil
        // Off before on, so the two trailing pins never hold at once.
        let pin = toggle == nil ? scrollTrailingToEdge! : scrollTrailingToToggle!
        let unpin = toggle == nil ? scrollTrailingToToggle! : scrollTrailingToEdge!
        unpin.isActive = false
        pin.isActive = true
        if let toggle {
            var cfg = UIButton.Configuration.plain()
            cfg.contentInsets = NSDirectionalEdgeInsets(top: 4, leading: 8, bottom: 4, trailing: 0)
            cfg.imagePlacement = .trailing
            cfg.imagePadding = 2
            cfg.image = UIImage(
                systemName: toggle.expanded ? "chevron.up" : "chevron.down",
                withConfiguration: UIImage.SymbolConfiguration(pointSize: 10, weight: .semibold)
            )
            let title = toggle.activeCount > 0 && !toggle.expanded ? "筛选·\(toggle.activeCount)" : "筛选"
            cfg.attributedTitle = AttributedString(title, attributes: AttributeContainer([
                .font: UIFont.systemFont(ofSize: 12.5, weight: .medium),
            ]))
            cfg.baseForegroundColor = toggle.activeCount > 0 || toggle.expanded ? accent : Theme.textSecondary
            toggleButton.configuration = cfg
        }

        let newOptions = group?.options ?? []
        if newOptions != options {
            options = newOptions
            chipStack.arrangedSubviews.forEach { $0.removeFromSuperview() }
            for (index, option) in options.enumerated() {
                let button = InlineFilterButton(title: option.label.isEmpty ? "全部" : option.label, dotColor: nil)
                button.tag = index
                button.addTarget(self, action: #selector(didTapOption(_:)), for: .touchUpInside)
                chipStack.addArrangedSubview(button)
            }
        }
        for case let button as InlineFilterButton in chipStack.arrangedSubviews {
            button.configure(selected: options[button.tag].value == selectedValue, accent: accent)
        }
    }

    @objc private func didTapOption(_ sender: UIControl) {
        guard options.indices.contains(sender.tag) else { return }
        onSelect?(options[sender.tag].value)
    }

    @objc private func didTapToggle() {
        onToggle?()
    }
}

/// Quiet 58pt single-row resume strip for the current mode's most recent item; dismissible per session.
@MainActor
private final class ContinueResumeStripCell: UICollectionViewCell {
    static let reuseId = "ContinueResumeStripCell"

    private let cardContainer = UIView()
    private let thumbView = MediaArtworkView()
    private var thumbWidthConstraint: NSLayoutConstraint!
    private var thumbHeightConstraint: NSLayoutConstraint!
    private let progressTrack = UIView()
    private let progressFill = UIView()
    private var progressFillWidth: NSLayoutConstraint!

    private let textStack = UIStackView()
    private let eyebrowLabel = UILabel()
    private let titleLabel = UILabel()
    private let playBadge = UIImageView()
    private let dismissButton = UIButton(type: .system)
    private var onDismiss: (() -> Void)?

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        contentView.backgroundColor = .clear

        cardContainer.applyCardChrome(cornerRadius: 14)
        cardContainer.clipsToBounds = true
        cardContainer.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(cardContainer)

        thumbView.applyContinuousCorners(7)
        thumbView.clipsToBounds = true
        thumbView.translatesAutoresizingMaskIntoConstraints = false
        cardContainer.addSubview(thumbView)

        progressTrack.backgroundColor = Theme.hairline
        progressTrack.translatesAutoresizingMaskIntoConstraints = false
        cardContainer.addSubview(progressTrack)

        progressFill.translatesAutoresizingMaskIntoConstraints = false
        progressTrack.addSubview(progressFill)

        eyebrowLabel.font = Theme.Font.tabularMeta(size: 11, weight: .semibold)
        eyebrowLabel.numberOfLines = 1
        eyebrowLabel.lineBreakMode = .byTruncatingTail

        titleLabel.font = .systemFont(ofSize: 13.5, weight: .semibold)
        titleLabel.textColor = Theme.textPrimary
        titleLabel.numberOfLines = 1
        titleLabel.lineBreakMode = .byTruncatingTail

        textStack.axis = .vertical
        textStack.alignment = .leading
        textStack.spacing = 2
        textStack.addArrangedSubview(eyebrowLabel)
        textStack.addArrangedSubview(titleLabel)
        textStack.translatesAutoresizingMaskIntoConstraints = false
        cardContainer.addSubview(textStack)

        playBadge.contentMode = .center
        playBadge.layer.cornerRadius = 14
        playBadge.clipsToBounds = true
        playBadge.translatesAutoresizingMaskIntoConstraints = false
        cardContainer.addSubview(playBadge)

        let closeCfg = UIImage.SymbolConfiguration(pointSize: 11, weight: .semibold)
        dismissButton.setImage(UIImage(systemName: "xmark", withConfiguration: closeCfg), for: .normal)
        dismissButton.tintColor = Theme.textTertiary
        dismissButton.accessibilityLabel = "隐藏继续观看"
        dismissButton.addTarget(self, action: #selector(didTapDismiss), for: .touchUpInside)
        dismissButton.translatesAutoresizingMaskIntoConstraints = false
        cardContainer.addSubview(dismissButton)

        thumbWidthConstraint = thumbView.widthAnchor.constraint(equalToConstant: 44)
        thumbHeightConstraint = thumbView.heightAnchor.constraint(equalToConstant: 34)
        progressFillWidth = progressFill.widthAnchor.constraint(equalTo: progressTrack.widthAnchor, multiplier: 0.01)

        NSLayoutConstraint.activate([
            cardContainer.topAnchor.constraint(equalTo: contentView.topAnchor),
            cardContainer.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            cardContainer.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            cardContainer.bottomAnchor.constraint(equalTo: contentView.bottomAnchor),

            thumbView.leadingAnchor.constraint(equalTo: cardContainer.leadingAnchor, constant: 10),
            thumbView.centerYAnchor.constraint(equalTo: cardContainer.centerYAnchor, constant: -1),
            thumbWidthConstraint,
            thumbHeightConstraint,

            textStack.leadingAnchor.constraint(equalTo: thumbView.trailingAnchor, constant: 10),
            textStack.trailingAnchor.constraint(lessThanOrEqualTo: playBadge.leadingAnchor, constant: -10),
            textStack.centerYAnchor.constraint(equalTo: cardContainer.centerYAnchor, constant: -1),

            playBadge.trailingAnchor.constraint(equalTo: dismissButton.leadingAnchor, constant: -4),
            playBadge.centerYAnchor.constraint(equalTo: cardContainer.centerYAnchor),
            playBadge.widthAnchor.constraint(equalToConstant: 28),
            playBadge.heightAnchor.constraint(equalToConstant: 28),

            dismissButton.trailingAnchor.constraint(equalTo: cardContainer.trailingAnchor, constant: -6),
            dismissButton.centerYAnchor.constraint(equalTo: cardContainer.centerYAnchor),
            dismissButton.widthAnchor.constraint(equalToConstant: 30),
            dismissButton.heightAnchor.constraint(equalToConstant: 30),

            progressTrack.leadingAnchor.constraint(equalTo: cardContainer.leadingAnchor),
            progressTrack.trailingAnchor.constraint(equalTo: cardContainer.trailingAnchor),
            progressTrack.bottomAnchor.constraint(equalTo: cardContainer.bottomAnchor),
            progressTrack.heightAnchor.constraint(equalToConstant: 2),

            progressFill.leadingAnchor.constraint(equalTo: progressTrack.leadingAnchor),
            progressFill.topAnchor.constraint(equalTo: progressTrack.topAnchor),
            progressFill.bottomAnchor.constraint(equalTo: progressTrack.bottomAnchor),
            progressFillWidth,
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: ContinueResumeStripCell, _) in
            self.cardContainer.applyCardChrome(cornerRadius: 14)
        }
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override var isHighlighted: Bool {
        didSet {
            UIView.animate(withDuration: 0.14) {
                self.cardContainer.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.985, y: 0.985) : .identity
            }
        }
    }

    func configure(with card: MediaCard, accent: UIColor, onDismiss: @escaping () -> Void) {
        self.onDismiss = onDismiss

        if card.aspect == .landscape {
            thumbWidthConstraint.constant = 52
            thumbHeightConstraint.constant = 32
        } else if card.aspect == .square {
            thumbWidthConstraint.constant = 36
            thumbHeightConstraint.constant = 36
        } else {
            thumbWidthConstraint.constant = 30
            thumbHeightConstraint.constant = 40
        }

        thumbView.configure(
            mood: card.artworkMood,
            monogram: card.artworkMonogram,
            showBottomScrim: false,
            coverURL: card.coverURL
        )

        var metaParts: [String] = ["继续观看"]
        if card.source.isReaderMode {
            metaParts = ["继续阅读", "第 \(max(1, card.episode)) 章"]
        } else if card.source.isAudioMode {
            metaParts = ["继续收听", "第 \(max(1, card.episode)) 期"]
        } else {
            if card.totalEpisodes > 1 || card.episode > 1 {
                metaParts.append("第 \(max(1, card.episode)) 集")
            }
            if card.progressSec > 0 {
                metaParts.append(MediaFormat.clock(card.progressSec))
            }
        }
        eyebrowLabel.text = metaParts.joined(separator: " · ")
        eyebrowLabel.textColor = accent
        titleLabel.text = card.title

        let symbol = card.source.isReaderMode ? "book.fill" : (card.source.isAudioMode ? "headphones" : "play.fill")
        let cfg = UIImage.SymbolConfiguration(pointSize: 11, weight: .bold)
        playBadge.image = UIImage(systemName: symbol, withConfiguration: cfg)
        playBadge.tintColor = accent
        playBadge.backgroundColor = accent.withAlphaComponent(0.14)

        let fraction = max(0.04, min(1.0, card.progressFraction))
        progressTrack.isHidden = card.progressFraction <= 0.005
        progressFill.backgroundColor = accent
        progressFillWidth.isActive = false
        progressFillWidth = progressFill.widthAnchor.constraint(equalTo: progressTrack.widthAnchor, multiplier: fraction)
        progressFillWidth.isActive = true
    }

    @objc private func didTapDismiss() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        onDismiss?()
    }
}

/// Loading, empty or failed: a message and, for a failure, the button that fixes it.
@MainActor
private final class BrowseStatusView: UIView {
    private let spinner = UIActivityIndicatorView(style: .medium)
    private let messageLabel = UILabel()
    private let actionButton = UIButton(type: .system)
    private var action: CoreErrorAction = .retry
    private var onAction: ((CoreErrorAction) -> Void)?

    var lightContent = false {
        didSet { messageLabel.textColor = lightContent ? UIColor(white: 1, alpha: 0.78) : Theme.textSecondary }
    }

    override init(frame: CGRect) {
        super.init(frame: frame)
        messageLabel.font = .systemFont(ofSize: 14, weight: .medium)
        messageLabel.textColor = Theme.textSecondary
        messageLabel.textAlignment = .center
        messageLabel.numberOfLines = 0

        var config = UIButton.Configuration.filled()
        config.cornerStyle = .capsule
        config.contentInsets = NSDirectionalEdgeInsets(top: 8, leading: 18, bottom: 8, trailing: 18)
        actionButton.configuration = config
        actionButton.addTarget(self, action: #selector(didTapAction), for: .touchUpInside)

        let stack = UIStackView(arrangedSubviews: [spinner, messageLabel, actionButton])
        stack.axis = .vertical
        stack.alignment = .center
        stack.spacing = 12
        stack.translatesAutoresizingMaskIntoConstraints = false
        addSubview(stack)
        NSLayoutConstraint.activate([
            stack.centerXAnchor.constraint(equalTo: centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: centerYAnchor),
            stack.leadingAnchor.constraint(greaterThanOrEqualTo: leadingAnchor, constant: 24),
            stack.trailingAnchor.constraint(lessThanOrEqualTo: trailingAnchor, constant: -24),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(status: BrowseViewController.BrowseStatus, accent: UIColor, onAction: @escaping (CoreErrorAction) -> Void) {
        self.onAction = onAction
        let spinning: Bool
        let message: String
        var actionTitle: String?
        switch status {
        case .loading:
            (spinning, message) = (true, "正在加载…")
        case .loadingMore:
            (spinning, message) = (true, "")
        case .empty(let text):
            (spinning, message, action, actionTitle) = (false, text, .retry, "刷新")
        case .failed(let text, let failureAction):
            (spinning, message, action) = (false, text, failureAction)
            switch failureAction {
            case .login: actionTitle = "去登录"
            case .proxy: actionTitle = "配置代理"
            case .companion: actionTitle = "连接伴侣"
            default: actionTitle = "重试"
            }
        }
        spinner.isHidden = !spinning
        if spinning { spinner.startAnimating() } else { spinner.stopAnimating() }
        spinner.color = lightContent ? .white : Theme.textSecondary
        messageLabel.text = message
        messageLabel.isHidden = message.isEmpty
        actionButton.isHidden = actionTitle == nil
        if let actionTitle {
            actionButton.configuration?.title = actionTitle
            actionButton.configuration?.baseBackgroundColor = accent
            actionButton.configuration?.baseForegroundColor = .white
        }
    }

    @objc private func didTapAction() {
        onAction?(action)
    }
}

@MainActor
private final class BrowseStatusCell: UICollectionViewCell {
    static let reuseId = "BrowseStatusCell"
    let statusView = BrowseStatusView()

    override init(frame: CGRect) {
        super.init(frame: frame)
        statusView.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(statusView)
        NSLayoutConstraint.activate([
            statusView.topAnchor.constraint(equalTo: contentView.topAnchor),
            statusView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            statusView.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            statusView.bottomAnchor.constraint(equalTo: contentView.bottomAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }
}

@MainActor
private final class MultiLiveCalloutCell: UICollectionViewCell {
    static let reuseId = "MultiLiveCalloutCell"

    private let banner = MultiLiveBannerControl()
    private var tapHandler: (() -> Void)?

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        contentView.backgroundColor = .clear

        banner.translatesAutoresizingMaskIntoConstraints = false
        banner.addTarget(self, action: #selector(didTapBanner), for: .touchUpInside)
        contentView.addSubview(banner)

        NSLayoutConstraint.activate([
            banner.topAnchor.constraint(equalTo: contentView.topAnchor),
            banner.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            banner.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            banner.bottomAnchor.constraint(equalTo: contentView.bottomAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(accent: UIColor, onTap: @escaping () -> Void) {
        tapHandler = onTap
        banner.configure(accent: accent)
    }

    @objc private func didTapBanner() {
        tapHandler?()
    }
}

@MainActor
private final class InlineFilterButton: UIControl {
    private let dotView = UIView()
    private let titleLabel = UILabel()
    private let dotColor: UIColor?
    private var isActiveOption = false
    private var optionAccent = Theme.accent(for: .hongguo)

    init(title: String, dotColor: UIColor?) {
        self.dotColor = dotColor
        super.init(frame: .zero)
        applyContinuousCorners(13)

        dotView.layer.cornerRadius = 3
        dotView.isHidden = dotColor == nil
        dotView.backgroundColor = dotColor
        dotView.translatesAutoresizingMaskIntoConstraints = false

        titleLabel.text = title
        titleLabel.font = .systemFont(ofSize: 12.5, weight: .medium)
        titleLabel.textColor = Theme.textSecondary

        let stack = UIStackView(arrangedSubviews: [dotView, titleLabel])
        stack.axis = .horizontal
        stack.alignment = .center
        stack.spacing = 5
        stack.isUserInteractionEnabled = false
        stack.translatesAutoresizingMaskIntoConstraints = false
        addSubview(stack)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 26),
            dotView.widthAnchor.constraint(equalToConstant: 6),
            dotView.heightAnchor.constraint(equalToConstant: 6),

            stack.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 10),
            stack.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -10),
            stack.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: InlineFilterButton, _) in
            self.updateAppearance()
        }
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override var isHighlighted: Bool {
        didSet {
            alpha = isHighlighted ? 0.72 : 1.0
        }
    }

    func configure(selected: Bool, accent: UIColor) {
        isActiveOption = selected
        optionAccent = accent
        updateAppearance()
    }

    private func updateAppearance() {
        layer.borderWidth = 0
        if isActiveOption {
            let resolved = optionAccent.resolvedColor(with: traitCollection)
            backgroundColor = resolved.withAlphaComponent(0.12)
            titleLabel.textColor = optionAccent
            titleLabel.font = .systemFont(ofSize: 12.5, weight: .semibold)
        } else {
            backgroundColor = .clear
            titleLabel.textColor = Theme.textSecondary
            titleLabel.font = .systemFont(ofSize: 12.5, weight: .medium)
        }
    }
}

// MARK: - MyLive Quick 2x2 Banner Pill

@MainActor
private final class MultiLiveBannerControl: UIControl {
    private let pillContainer = UIView()
    private let iconView = UIImageView()
    private let titleLabel = UILabel()
    private let subtitleLabel = UILabel()
    private let chevronView = UIImageView()
    private var currentAccent = Theme.accent(for: .live)

    override init(frame: CGRect) {
        super.init(frame: frame)

        pillContainer.isUserInteractionEnabled = false
        pillContainer.applyContinuousCorners(13)
        pillContainer.translatesAutoresizingMaskIntoConstraints = false
        addSubview(pillContainer)

        let cfg = UIImage.SymbolConfiguration(pointSize: 15, weight: .semibold)
        iconView.image = UIImage(systemName: "square.grid.2x2.fill", withConfiguration: cfg)
        iconView.translatesAutoresizingMaskIntoConstraints = false

        titleLabel.text = "2×2 多宫格同播"
        titleLabel.font = .systemFont(ofSize: 13.5, weight: .semibold)
        titleLabel.textColor = Theme.textPrimary
        titleLabel.setContentHuggingPriority(.required, for: .horizontal)
        titleLabel.setContentCompressionResistancePriority(.required, for: .horizontal)

        subtitleLabel.text = "四路直播同屏 · 点击任意格一键切音轨"
        subtitleLabel.font = Theme.Font.meta()
        subtitleLabel.textColor = Theme.textSecondary
        subtitleLabel.lineBreakMode = .byTruncatingTail
        subtitleLabel.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)

        let textStack = UIStackView(arrangedSubviews: [titleLabel, subtitleLabel])
        textStack.axis = .horizontal
        textStack.spacing = 8
        textStack.alignment = .center
        textStack.translatesAutoresizingMaskIntoConstraints = false

        let chevCfg = UIImage.SymbolConfiguration(pointSize: 11.5, weight: .semibold)
        chevronView.image = UIImage(systemName: "chevron.right", withConfiguration: chevCfg)
        chevronView.translatesAutoresizingMaskIntoConstraints = false

        pillContainer.addSubview(iconView)
        pillContainer.addSubview(textStack)
        pillContainer.addSubview(chevronView)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: 52),

            pillContainer.topAnchor.constraint(equalTo: topAnchor, constant: 4),
            pillContainer.leadingAnchor.constraint(equalTo: leadingAnchor, constant: Theme.Space.lg),
            pillContainer.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -Theme.Space.lg),
            pillContainer.bottomAnchor.constraint(equalTo: bottomAnchor, constant: -4),

            iconView.leadingAnchor.constraint(equalTo: pillContainer.leadingAnchor, constant: 12),
            iconView.centerYAnchor.constraint(equalTo: pillContainer.centerYAnchor),

            textStack.leadingAnchor.constraint(equalTo: iconView.trailingAnchor, constant: 8),
            textStack.centerYAnchor.constraint(equalTo: pillContainer.centerYAnchor),
            textStack.trailingAnchor.constraint(lessThanOrEqualTo: chevronView.leadingAnchor, constant: -8),

            chevronView.trailingAnchor.constraint(equalTo: pillContainer.trailingAnchor, constant: -12),
            chevronView.centerYAnchor.constraint(equalTo: pillContainer.centerYAnchor),
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: MultiLiveBannerControl, _) in
            self.updateAppearance()
        }
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override var isHighlighted: Bool {
        didSet {
            UIView.animate(withDuration: 0.14) {
                self.pillContainer.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.985, y: 0.985) : .identity
            }
        }
    }

    func configure(accent: UIColor) {
        currentAccent = accent
        updateAppearance()
    }

    private func updateAppearance() {
        let resolved = currentAccent.resolvedColor(with: traitCollection)
        let scale = max(traitCollection.displayScale, 2.0)
        pillContainer.backgroundColor = resolved.withAlphaComponent(0.11)
        pillContainer.layer.borderWidth = 1.0 / scale
        pillContainer.layer.borderColor = resolved.withAlphaComponent(0.28).cgColor
        iconView.tintColor = currentAccent
        titleLabel.textColor = currentAccent
        chevronView.tintColor = currentAccent
    }
}

// MARK: - TVBox Inline Source Row Cell (when TVBox "网盘" channel is selected)

@MainActor
private final class BrowseSourceRowCell: UICollectionViewCell {
    static let reuseId = "BrowseSourceRowCell"

    private let cardContainer = UIView()
    private let iconBadge = UIView()
    private let iconView = UIImageView()
    private let titleLabel = UILabel()
    private let urlLabel = UILabel()
    private let statusDot = UIView()
    private let statusLabel = UILabel()

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        contentView.backgroundColor = .clear

        cardContainer.backgroundColor = Theme.surface
        cardContainer.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(cardContainer)

        iconBadge.backgroundColor = Theme.accent(for: .tvbox).withAlphaComponent(0.12)
        iconBadge.applyContinuousCorners(10)
        iconBadge.translatesAutoresizingMaskIntoConstraints = false
        cardContainer.addSubview(iconBadge)

        let cfg = UIImage.SymbolConfiguration(pointSize: 16, weight: .semibold)
        iconView.image = UIImage(systemName: "externaldrive.connected.to.line.below", withConfiguration: cfg)
        iconView.tintColor = Theme.accent(for: .tvbox)
        iconView.translatesAutoresizingMaskIntoConstraints = false
        iconBadge.addSubview(iconView)

        titleLabel.font = .systemFont(ofSize: 15, weight: .semibold)
        titleLabel.textColor = Theme.textPrimary

        urlLabel.font = Theme.Font.tabularMeta(size: 12, weight: .regular)
        urlLabel.textColor = Theme.textSecondary
        urlLabel.lineBreakMode = .byTruncatingMiddle

        let textStack = UIStackView(arrangedSubviews: [titleLabel, urlLabel])
        textStack.axis = .vertical
        textStack.spacing = 3
        textStack.translatesAutoresizingMaskIntoConstraints = false
        cardContainer.addSubview(textStack)

        statusDot.layer.cornerRadius = 3.5
        statusDot.translatesAutoresizingMaskIntoConstraints = false

        statusLabel.font = Theme.Font.meta()
        statusLabel.setContentHuggingPriority(.required, for: .horizontal)

        let statusStack = UIStackView(arrangedSubviews: [statusDot, statusLabel])
        statusStack.axis = .horizontal
        statusStack.alignment = .center
        statusStack.spacing = 5
        statusStack.translatesAutoresizingMaskIntoConstraints = false
        cardContainer.addSubview(statusStack)

        NSLayoutConstraint.activate([
            cardContainer.topAnchor.constraint(equalTo: contentView.topAnchor),
            cardContainer.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            cardContainer.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            cardContainer.bottomAnchor.constraint(equalTo: contentView.bottomAnchor),

            iconBadge.leadingAnchor.constraint(equalTo: cardContainer.leadingAnchor, constant: 12),
            iconBadge.centerYAnchor.constraint(equalTo: cardContainer.centerYAnchor),
            iconBadge.widthAnchor.constraint(equalToConstant: 38),
            iconBadge.heightAnchor.constraint(equalToConstant: 38),

            iconView.centerXAnchor.constraint(equalTo: iconBadge.centerXAnchor),
            iconView.centerYAnchor.constraint(equalTo: iconBadge.centerYAnchor),

            textStack.topAnchor.constraint(equalTo: cardContainer.topAnchor, constant: 14),
            textStack.bottomAnchor.constraint(equalTo: cardContainer.bottomAnchor, constant: -14),
            textStack.leadingAnchor.constraint(equalTo: iconBadge.trailingAnchor, constant: 12),
            textStack.trailingAnchor.constraint(lessThanOrEqualTo: statusStack.leadingAnchor, constant: -10),

            statusDot.widthAnchor.constraint(equalToConstant: 7),
            statusDot.heightAnchor.constraint(equalToConstant: 7),

            statusStack.trailingAnchor.constraint(equalTo: cardContainer.trailingAnchor, constant: -14),
            statusStack.centerYAnchor.constraint(equalTo: cardContainer.centerYAnchor),
        ])

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: BrowseSourceRowCell, _) in
            self.cardContainer.applyCardChrome(cornerRadius: Theme.Radius.card)
        }
        cardContainer.applyCardChrome(cornerRadius: Theme.Radius.card)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(with source: TvboxSourceItem) {
        let symbol: String
        if source.kindLabel.contains("直播") || source.kindLabel.contains("M3U") {
            symbol = "antenna.radiowaves.left.and.right"
        } else if source.kindLabel.contains("网盘") || source.kindLabel.contains("WebDAV") {
            symbol = "externaldrive.connected.to.line.below"
        } else {
            symbol = "tv.and.mediabox"
        }
        configure(symbol: symbol, title: "\(source.name) · \(source.kindLabel)", subtitle: source.url, status: source.active)
    }

    /// `status` nil hides the dot: true reads 在用, false 备用.
    func configure(symbol: String, title: String, subtitle: String, status: Bool?) {
        let cfg = UIImage.SymbolConfiguration(pointSize: 16, weight: .semibold)
        iconView.image = UIImage(systemName: symbol, withConfiguration: cfg)
        titleLabel.text = title
        urlLabel.text = subtitle
        statusDot.superview?.isHidden = status == nil
        let active = status == true
        statusDot.backgroundColor = active ? Theme.positive : Theme.textTertiary
        statusLabel.text = active ? "在用" : "备用"
        statusLabel.textColor = active ? Theme.positive : Theme.textTertiary
    }
}
