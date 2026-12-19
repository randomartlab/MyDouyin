import UIKit

@MainActor
final class CreatorProfileViewController: UIViewController {

    private let authorId: String
    private let initialName: String
    private let source: ModeID
    /// A plugin's token for this creator, which its author page needs (`author:<id>:<token>`).
    private let authorToken: String
    private let store: AppStore
    private let router: AppRouting

    private var profile: CreatorProfile
    private var isFollowed: Bool
    private var avatarURL: URL?
    /// The creator feed's first-page `hero`: name, stats, signature and follow state.
    private var hero: CreatorHero?
    /// Modes with a creator feed (`author:<id>`) and a follow, plus a plugin creator that came with
    /// an author token; the others show a name search.
    private static let creatorFeedSources: Set<ModeID> = [.douyin, .bili, .youtube, .tiktok]
    private var hasCreatorFeed: Bool {
        (Self.creatorFeedSources.contains(source) || !authorToken.isEmpty) && !store.usesMockData && !authorId.isEmpty
    }
    private var isDouyinStyle: Bool { source == .douyin || source == .tiktok }
    /// Bilibili and YouTube creators post 16:9 videos; Douyin and TikTok post portrait ones.
    private var isLandscapeWorks: Bool {
        if isDouyinStyle { return false }
        return hasCreatorFeed ? [.bili, .youtube].contains(source) : profile.works.first?.aspect == .landscape
    }
    private var nextCursor = ""
    private var hasMore = false
    private var isLoading = false
    private var loadError: String?
    private var liveRoomFromShelves: MediaCard?

    private var collectionView: UICollectionView!

    // Floating Douyin-style header bar over edge-to-edge hero banner
    private let floatingNavBar = UIView()
    private let floatingNavBackdrop = UIView()
    private let floatingNavHairline = UIView()
    private let floatingBackButton = UIButton(type: .system)
    private let floatingTitleLabel = UILabel()
    private let floatingShareButton = UIButton(type: .system)
    private var navSolidProgress: CGFloat = 0
    private var previousNavBarHidden = false
    private var capturedNavBarHidden = false
    private weak var previousPopGestureDelegate: UIGestureRecognizerDelegate?

    private var accentColor: UIColor { Theme.accent(for: source) }
    private var accentOnFill: UIColor { Theme.accentOnFillInk(for: source) }

    override var preferredStatusBarStyle: UIStatusBarStyle {
        if isDouyinStyle && navSolidProgress < 0.55 {
            return .lightContent
        }
        return .default
    }

    // MARK: - Init

    init(
        authorId: String, initialName: String, source: ModeID, authorToken: String = "",
        store: AppStore, router: AppRouting
    ) {
        self.authorId = authorId
        self.initialName = initialName
        self.source = source
        self.authorToken = authorToken
        self.store = store
        self.router = router
        self.profile = CreatorProfile(
            id: authorId, source: source, name: initialName, handle: "", location: "", signature: "",
            followersText: "", likesText: "", worksCountText: "", followed: false, liveRoomCard: nil,
            artworkMood: CoreMediaRepository.mood(seed: source.rawValue + "/" + initialName), works: [],
            followingText: ""
        )
        self.isFollowed = false
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    // MARK: - Lifecycle

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = Theme.canvas
        navigationItem.largeTitleDisplayMode = .never
        navigationItem.title = profile.name

        if !isDouyinStyle, navigationController?.viewControllers.first === self, presentingViewController != nil {
            navigationItem.leftBarButtonItem = UIBarButtonItem(
                image: UIImage(systemName: "xmark"),
                style: .plain,
                target: self,
                action: #selector(didTapClose)
            )
        }

        setupCollectionView()
        if isDouyinStyle {
            setupFloatingNavBar()
        }
        loadWorks(reset: true)

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: CreatorProfileViewController, _) in
            self.collectionView.reloadData()
            if self.isDouyinStyle {
                self.applyFloatingNavAppearance(progress: self.navSolidProgress, force: true)
            }
        }
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        if isDouyinStyle, let nav = navigationController {
            if !capturedNavBarHidden {
                previousNavBarHidden = nav.isNavigationBarHidden
                capturedNavBarHidden = true
            }
            nav.setNavigationBarHidden(true, animated: animated)
        }
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        if let nav = navigationController, nav.viewControllers.count > 1,
           let pop = nav.interactivePopGestureRecognizer {
            pop.isEnabled = true
            if pop.delegate !== self {
                previousPopGestureDelegate = pop.delegate
                pop.delegate = self
            }
        }
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        guard let nav = navigationController else { return }
        let pop = nav.interactivePopGestureRecognizer
        let shouldRestorePop = pop?.delegate === self
        let savedDelegate = previousPopGestureDelegate
        let leavingTop = nav.topViewController !== self
        let restoreNavBar = isDouyinStyle && leavingTop
        let prevHidden = previousNavBarHidden

        let finishLeaving: () -> Void = { [weak self, weak nav, weak pop, weak savedDelegate] in
            guard let nav else { return }
            if nav.topViewController !== self {
                if shouldRestorePop, pop?.delegate === self {
                    pop?.delegate = savedDelegate
                    self?.previousPopGestureDelegate = nil
                }
                if restoreNavBar {
                    nav.setNavigationBarHidden(prevHidden, animated: false)
                    self?.capturedNavBarHidden = false
                }
            }
        }

        if let coordinator = transitionCoordinator {
            if restoreNavBar {
                nav.setNavigationBarHidden(prevHidden, animated: animated)
            }
            coordinator.animate(alongsideTransition: nil) { [weak self, weak nav] context in
                if context.isCancelled {
                    if let self, self.isDouyinStyle {
                        nav?.setNavigationBarHidden(true, animated: false)
                    }
                } else {
                    finishLeaving()
                }
            }
        } else {
            if restoreNavBar {
                nav.setNavigationBarHidden(prevHidden, animated: animated)
            }
            finishLeaving()
        }
    }

    override func viewSafeAreaInsetsDidChange() {
        super.viewSafeAreaInsetsDidChange()
        guard isDouyinStyle, collectionView != nil else { return }
        if let cell = collectionView.cellForItem(at: IndexPath(item: 0, section: 0)) as? DouyinCreatorHeaderCell {
            configureDouyinHeader(cell)
            collectionView.collectionViewLayout.invalidateLayout()
        }
    }

    // MARK: - Floating Douyin Nav Bar

    private func setupFloatingNavBar() {
        floatingNavBar.backgroundColor = .clear
        floatingNavBar.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(floatingNavBar)

        floatingNavBackdrop.backgroundColor = Theme.canvas
        floatingNavBackdrop.alpha = 0
        floatingNavBackdrop.isUserInteractionEnabled = false
        floatingNavBackdrop.translatesAutoresizingMaskIntoConstraints = false
        floatingNavBar.addSubview(floatingNavBackdrop)

        floatingNavHairline.backgroundColor = Theme.hairline
        floatingNavHairline.alpha = 0
        floatingNavHairline.isUserInteractionEnabled = false
        floatingNavHairline.translatesAutoresizingMaskIntoConstraints = false
        floatingNavBar.addSubview(floatingNavHairline)

        let isModalRoot = navigationController?.viewControllers.first === self && presentingViewController != nil
        let backSymbol = isModalRoot ? "xmark" : "chevron.left"
        floatingBackButton.setImage(
            UIImage(systemName: backSymbol, withConfiguration: UIImage.SymbolConfiguration(pointSize: 15, weight: .semibold)),
            for: .normal
        )
        floatingBackButton.layer.cornerRadius = 17
        floatingBackButton.clipsToBounds = true
        floatingBackButton.accessibilityLabel = isModalRoot ? "关闭" : "返回"
        floatingBackButton.translatesAutoresizingMaskIntoConstraints = false
        floatingBackButton.addTarget(self, action: #selector(didTapFloatingBack), for: .touchUpInside)

        floatingTitleLabel.text = profile.name
        floatingTitleLabel.font = .systemFont(ofSize: 16.5, weight: .semibold)
        floatingTitleLabel.textColor = Theme.textPrimary
        floatingTitleLabel.textAlignment = .center
        floatingTitleLabel.alpha = 0
        floatingTitleLabel.translatesAutoresizingMaskIntoConstraints = false

        floatingShareButton.setImage(
            UIImage(systemName: "ellipsis", withConfiguration: UIImage.SymbolConfiguration(pointSize: 15, weight: .semibold)),
            for: .normal
        )
        floatingShareButton.layer.cornerRadius = 17
        floatingShareButton.clipsToBounds = true
        floatingShareButton.accessibilityLabel = "分享创作者"
        floatingShareButton.translatesAutoresizingMaskIntoConstraints = false
        floatingShareButton.addTarget(self, action: #selector(didTapShareCreator), for: .touchUpInside)

        floatingNavBar.addSubview(floatingBackButton)
        floatingNavBar.addSubview(floatingTitleLabel)
        floatingNavBar.addSubview(floatingShareButton)

        let hairline = 1.0 / max(traitCollection.displayScale, 2.0)
        NSLayoutConstraint.activate([
            floatingNavBar.topAnchor.constraint(equalTo: view.topAnchor),
            floatingNavBar.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            floatingNavBar.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            floatingNavBar.bottomAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor, constant: 48),

            floatingNavBackdrop.topAnchor.constraint(equalTo: floatingNavBar.topAnchor),
            floatingNavBackdrop.leadingAnchor.constraint(equalTo: floatingNavBar.leadingAnchor),
            floatingNavBackdrop.trailingAnchor.constraint(equalTo: floatingNavBar.trailingAnchor),
            floatingNavBackdrop.bottomAnchor.constraint(equalTo: floatingNavBar.bottomAnchor),

            floatingNavHairline.leadingAnchor.constraint(equalTo: floatingNavBar.leadingAnchor),
            floatingNavHairline.trailingAnchor.constraint(equalTo: floatingNavBar.trailingAnchor),
            floatingNavHairline.bottomAnchor.constraint(equalTo: floatingNavBar.bottomAnchor),
            floatingNavHairline.heightAnchor.constraint(equalToConstant: hairline),

            floatingBackButton.leadingAnchor.constraint(equalTo: floatingNavBar.leadingAnchor, constant: 14),
            floatingBackButton.bottomAnchor.constraint(equalTo: floatingNavBar.bottomAnchor, constant: -7),
            floatingBackButton.widthAnchor.constraint(equalToConstant: 34),
            floatingBackButton.heightAnchor.constraint(equalToConstant: 34),

            floatingShareButton.trailingAnchor.constraint(equalTo: floatingNavBar.trailingAnchor, constant: -14),
            floatingShareButton.centerYAnchor.constraint(equalTo: floatingBackButton.centerYAnchor),
            floatingShareButton.widthAnchor.constraint(equalToConstant: 34),
            floatingShareButton.heightAnchor.constraint(equalToConstant: 34),

            floatingTitleLabel.centerYAnchor.constraint(equalTo: floatingBackButton.centerYAnchor),
            floatingTitleLabel.leadingAnchor.constraint(greaterThanOrEqualTo: floatingBackButton.trailingAnchor, constant: 12),
            floatingTitleLabel.trailingAnchor.constraint(lessThanOrEqualTo: floatingShareButton.leadingAnchor, constant: -12),
            floatingTitleLabel.centerXAnchor.constraint(equalTo: floatingNavBar.centerXAnchor),
        ])
        applyFloatingNavAppearance(progress: 0, force: true)
    }

    private func applyFloatingNavAppearance(progress: CGFloat, force: Bool = false) {
        let clamped = min(max(progress, 0), 1)
        if !force && abs(clamped - navSolidProgress) < 0.01 { return }
        let statusChanged = (clamped < 0.55) != (navSolidProgress < 0.55)
        navSolidProgress = clamped

        floatingNavBackdrop.alpha = clamped
        floatingNavHairline.alpha = clamped
        floatingTitleLabel.alpha = clamped

        let circleAlpha = 0.34 * (1.0 - clamped)
        let circleBg = UIColor.black.withAlphaComponent(circleAlpha)
        floatingBackButton.backgroundColor = circleBg
        floatingShareButton.backgroundColor = circleBg

        let tint = UIColor.white.mixed(with: Theme.textPrimary.resolvedColor(with: traitCollection), amount: clamped)
        floatingBackButton.tintColor = tint
        floatingShareButton.tintColor = tint

        if force || statusChanged {
            setNeedsStatusBarAppearanceUpdate()
        }
    }

    // MARK: - Collection View

    private func setupCollectionView() {
        collectionView = UICollectionView(frame: .zero, collectionViewLayout: makeLayout())
        collectionView.backgroundColor = Theme.canvas
        collectionView.alwaysBounceVertical = true
        collectionView.showsVerticalScrollIndicator = false
        if isDouyinStyle {
            collectionView.contentInsetAdjustmentBehavior = .never
        }
        collectionView.translatesAutoresizingMaskIntoConstraints = false
        collectionView.dataSource = self
        collectionView.delegate = self

        collectionView.register(CreatorHeaderCell.self, forCellWithReuseIdentifier: CreatorHeaderCell.reuseId)
        collectionView.register(DouyinCreatorHeaderCell.self, forCellWithReuseIdentifier: DouyinCreatorHeaderCell.reuseId)
        collectionView.register(CreatorWorkCell.self, forCellWithReuseIdentifier: CreatorWorkCell.reuseId)
        collectionView.register(DouyinCreatorWorkCell.self, forCellWithReuseIdentifier: DouyinCreatorWorkCell.reuseId)
        collectionView.register(
            ShelfSectionHeaderView.self,
            forSupplementaryViewOfKind: UICollectionView.elementKindSectionHeader,
            withReuseIdentifier: ShelfSectionHeaderView.reuseId
        )
        collectionView.register(
            DouyinWorksTabHeaderView.self,
            forSupplementaryViewOfKind: UICollectionView.elementKindSectionHeader,
            withReuseIdentifier: DouyinWorksTabHeaderView.reuseId
        )

        view.addSubview(collectionView)
        NSLayoutConstraint.activate([
            collectionView.topAnchor.constraint(equalTo: view.topAnchor),
            collectionView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            collectionView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            collectionView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
    }

    private func makeLayout() -> UICollectionViewCompositionalLayout {
        UICollectionViewCompositionalLayout { [weak self] sectionIndex, env in
            guard let self else {
                let item = NSCollectionLayoutItem(layoutSize: NSCollectionLayoutSize(widthDimension: .fractionalWidth(1), heightDimension: .absolute(1)))
                return NSCollectionLayoutSection(group: NSCollectionLayoutGroup.vertical(layoutSize: item.layoutSize, subitems: [item]))
            }
            if sectionIndex == 0 {
                let itemSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(self.isDouyinStyle ? 410 : 280))
                let item = NSCollectionLayoutItem(layoutSize: itemSize)
                let group = NSCollectionLayoutGroup.vertical(layoutSize: itemSize, subitems: [item])
                return NSCollectionLayoutSection(group: group)
            }

            let containerWidth = env.container.effectiveContentSize.width
            if self.isDouyinStyle {
                // Official Douyin edge-to-edge 3-column 3:4 full-bleed cover grid with 1.5pt hairline gaps.
                let columns = containerWidth > 680 ? 4 : 3
                let gap: CGFloat = 1.5
                let colWidth = floor(max(60, (containerWidth - gap * CGFloat(columns - 1)) / CGFloat(columns)))
                let tileHeight = floor(colWidth * (4.0 / 3.0))

                let itemSize = NSCollectionLayoutSize(
                    widthDimension: .absolute(colWidth),
                    heightDimension: .absolute(tileHeight)
                )
                let item = NSCollectionLayoutItem(layoutSize: itemSize)

                let groupSize = NSCollectionLayoutSize(
                    widthDimension: .fractionalWidth(1.0),
                    heightDimension: .absolute(tileHeight)
                )
                let group = NSCollectionLayoutGroup.horizontal(layoutSize: groupSize, subitems: Array(repeating: item, count: columns))
                group.interItemSpacing = .fixed(gap)

                let section = NSCollectionLayoutSection(group: group)
                section.interGroupSpacing = gap
                section.contentInsets = NSDirectionalEdgeInsets(top: 0, leading: 0, bottom: 48, trailing: 0)

                let headerSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .absolute(44))
                let header = NSCollectionLayoutBoundarySupplementaryItem(
                    layoutSize: headerSize,
                    elementKind: UICollectionView.elementKindSectionHeader,
                    alignment: .top
                )
                section.boundarySupplementaryItems = [header]
                return section
            }

            let landscape = self.isLandscapeWorks
            let columns: Int = landscape ? (containerWidth > 680 ? 3 : 2) : (containerWidth > 680 ? 4 : 3)
            let spacing: CGFloat = landscape ? 12 : 10
            let inset: CGFloat = Theme.Space.lg
            let available = max(200, containerWidth - inset * 2 - spacing * CGFloat(columns - 1))
            let colWidth = available / CGFloat(columns)
            let artRatio: CGFloat = landscape ? (9.0 / 16.0) : (4.0 / 3.0)
            let estHeight = colWidth * artRatio + 58

            let itemSize = NSCollectionLayoutSize(
                widthDimension: .fractionalWidth(1.0 / CGFloat(columns)),
                heightDimension: .estimated(estHeight)
            )
            let item = NSCollectionLayoutItem(layoutSize: itemSize)

            let groupSize = NSCollectionLayoutSize(
                widthDimension: .fractionalWidth(1.0),
                heightDimension: .estimated(estHeight)
            )
            let group = NSCollectionLayoutGroup.horizontal(layoutSize: groupSize, repeatingSubitem: item, count: columns)
            group.interItemSpacing = .fixed(spacing)

            let section = NSCollectionLayoutSection(group: group)
            section.interGroupSpacing = Theme.Space.md
            section.contentInsets = NSDirectionalEdgeInsets(top: Theme.Space.sm, leading: inset, bottom: 40, trailing: inset)

            let headerSize = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1.0), heightDimension: .estimated(38))
            let header = NSCollectionLayoutBoundarySupplementaryItem(
                layoutSize: headerSize,
                elementKind: UICollectionView.elementKindSectionHeader,
                alignment: .top
            )
            section.boundarySupplementaryItems = [header]
            return section
        }
    }

    // MARK: - Actions

    @objc private func didTapClose() {
        dismiss(animated: true)
    }

    @objc private func didTapFloatingBack() {
        if let nav = navigationController, nav.viewControllers.first !== self {
            nav.popViewController(animated: true)
        } else {
            dismiss(animated: true)
        }
    }

    @objc private func didTapShareCreator() {
        let handlePart = profile.handle.isEmpty ? "" : "（抖音号：\(profile.handle)）"
        let text = "\(profile.name)\(handlePart) · \(profile.source.label)"
        let activity = UIActivityViewController(activityItems: [text], applicationActivities: nil)
        activity.popoverPresentationController?.sourceView = isDouyinStyle ? floatingShareButton : view
        present(activity, animated: true)
    }

    private func copyHandle() {
        guard !profile.handle.isEmpty else { return }
        UIPasteboard.general.string = profile.handle
        ToastPresenter.show("已复制\(source == .douyin ? "抖音号" : "账号")：\(profile.handle)", in: self)
    }

    /// Demo data: the mock profile. Douyin, Bilibili, YouTube, TikTok: a page of the creator's feed
    /// (GET /api/v1/modes/{mode}/feed?channel=author:<id>). Others: a search for the name.
    private func loadWorks(reset: Bool) {
        if store.usesMockData {
            guard reset else { return }
            profile = store.repository.creatorProfile(authorId: authorId, name: initialName, source: source)
            isFollowed = profile.followed
            navigationItem.title = profile.name
            floatingTitleLabel.text = profile.name
            collectionView.reloadData()
            return
        }
        guard !isLoading, reset || hasMore else { return }
        isLoading = true
        loadError = nil
        let cursor = reset ? "" : nextCursor
        Task { [weak self] in
            guard let self else { return }
            do {
                let media = try await self.store.media()
                let works: [MediaCard]
                if self.hasCreatorFeed {
                    let channel = CoreMediaRepository.authorChannel(authorId: self.authorId, token: self.authorToken)
                    let page = try await media.feed(mode: self.source, channelId: channel, cursor: cursor, filter: [:])
                    works = page.snapshot.gridItems
                    self.nextCursor = page.nextCursor
                    self.hasMore = page.hasMore && !page.nextCursor.isEmpty
                    if reset {
                        self.liveRoomFromShelves = page.snapshot.shelves.first(where: { $0.id == "live" })?.items.first
                    }
                    if let hero = page.snapshot.hero {
                        self.hero = CreatorHero(hero)
                        self.isFollowed = self.hero?.followed ?? self.isFollowed
                    }
                } else {
                    let sections = try await media.search(query: self.initialName, mode: self.source, cursor: "")
                    works = sections.first { $0.source == self.source }?.items ?? sections.first?.items ?? []
                    self.hasMore = false
                }
                let before = reset ? 0 : self.profile.works.count
                self.apply(works: works, reset: reset)
                self.isLoading = false
                if reset {
                    self.collectionView.collectionViewLayout.invalidateLayout()
                    self.collectionView.reloadData()
                } else {
                    self.appendWorks(from: before)
                }
            } catch {
                self.loadError = error.localizedDescription
                self.isLoading = false
                self.collectionView.reloadData()
            }
        }
        if reset {
            collectionView.reloadData()
        }
    }

    /// Inserts the page's new cells under the ones on screen, so the scroll position stays.
    private func appendWorks(from start: Int) {
        let added = (start..<profile.works.count).map { IndexPath(item: $0, section: 1) }
        if !added.isEmpty {
            collectionView.performBatchUpdates { self.collectionView.insertItems(at: added) }
        }
        if isDouyinStyle {
            if let header = collectionView.visibleSupplementaryViews(ofKind: UICollectionView.elementKindSectionHeader)
                .compactMap({ $0 as? DouyinWorksTabHeaderView }).first {
                header.configure(countText: douyinWorksCountText, statusText: douyinWorksStatusText)
            }
            if let cell = collectionView.cellForItem(at: IndexPath(item: 0, section: 0)) as? DouyinCreatorHeaderCell {
                configureDouyinHeader(cell)
            }
        } else {
            if let header = collectionView.visibleSupplementaryViews(ofKind: UICollectionView.elementKindSectionHeader)
                .compactMap({ $0 as? ShelfSectionHeaderView }).first {
                header.configure(title: "全部作品", subtitle: worksSubtitle)
            }
            if let cell = collectionView.cellForItem(at: IndexPath(item: 0, section: 0)) as? CreatorHeaderCell {
                configure(cell)
            }
        }
    }

    private func apply(works newWorks: [MediaCard], reset: Bool) {
        let seen = Set(reset ? [] : profile.works.map(\.id))
        let works = (reset ? [] : profile.works) + newWorks.filter { !seen.contains($0.id) }
        let first = works.first { !$0.author.isEmpty }
        avatarURL = hero?.avatarURL ?? avatarURL ?? first?.authorAvatarURL
        let countText = hasMore ? "\(works.count)+" : "\(works.count)"
        profile = CreatorProfile(
            id: profile.id, source: source, name: hero?.name ?? first?.author ?? profile.name,
            handle: hero?.handle ?? profile.handle, location: hero?.location ?? profile.location,
            signature: hero?.signature ?? profile.signature, followersText: hero?.followers ?? profile.followersText,
            likesText: hero?.likes ?? profile.likesText, worksCountText: hero?.worksCount ?? countText,
            followed: isFollowed, liveRoomCard: liveRoomFromShelves ?? works.first(where: \.isLive),
            artworkMood: profile.artworkMood, works: works,
            followingText: hero?.following ?? profile.followingText
        )
        navigationItem.title = profile.name
        floatingTitleLabel.text = profile.name
    }

    /// Follow or subscribe (POST /api/v1/play/interact `follow` with the creator's id): TikTok and
    /// Bilibili resolve the creator through one of their works; flips back with a toast on a refusal.
    private func toggleFollow() {
        let wanted = !isFollowed
        isFollowed = wanted
        collectionView.reloadSections(IndexSet(integer: 0))
        let workId = profile.works.first(where: { !$0.isLive })?.id ?? (source == .douyin ? "user:\(authorId)" : "")
        let verb = source == .youtube ? "订阅" : "关注"
        Task { [weak self] in
            guard let self else { return }
            do {
                self.isFollowed = try await self.store.setFollowing(
                    wanted, source: self.source, id: workId, authorId: self.authorId
                )
                ToastPresenter.show(wanted ? "已\(verb) \(self.profile.name)" : "已取消\(verb)", in: self)
            } catch {
                self.isFollowed = !wanted
                ToastPresenter.show(PlaybackEngine.interactionFailure(error, source: self.source), in: self)
            }
            self.collectionView.reloadSections(IndexSet(integer: 0))
        }
    }

    private var worksSubtitle: String {
        if let loadError { return loadError }
        if isLoading && profile.works.isEmpty { return "加载中…" }
        if profile.works.isEmpty { return "没有找到作品" }
        return "\(profile.works.count) 部 · \(hasCreatorFeed || store.usesMockData ? source.label : "\(source.label)搜索")"
    }

    private var douyinWorksCountText: String {
        if !profile.worksCountText.isEmpty { return profile.worksCountText }
        if profile.works.isEmpty { return "" }
        return hasMore ? "\(profile.works.count)+" : "\(profile.works.count)"
    }

    private var douyinWorksStatusText: String? {
        if let loadError { return loadError }
        if isLoading && profile.works.isEmpty { return "加载中…" }
        if !isLoading && profile.works.isEmpty { return "暂无公开作品" }
        return nil
    }

    private func configure(_ cell: CreatorHeaderCell) {
        cell.configure(
            profile: profile,
            avatarURL: avatarURL,
            canFollow: hasCreatorFeed || store.usesMockData,
            followed: isFollowed,
            followVerb: source == .youtube ? "订阅" : "关注",
            accent: accentColor,
            onFillInk: accentOnFill,
            onToggleFollow: { [weak self] in self?.toggleFollow() },
            onTapLive: { [weak self] in self?.openLiveRoom() }
        )
    }

    private func configureDouyinHeader(_ cell: DouyinCreatorHeaderCell) {
        cell.configure(
            profile: profile,
            avatarURL: avatarURL,
            topSafeInset: view.safeAreaInsets.top,
            canFollow: hasCreatorFeed || store.usesMockData,
            followed: isFollowed,
            onToggleFollow: { [weak self] in self?.toggleFollow() },
            onShare: { [weak self] in self?.didTapShareCreator() },
            onCopyHandle: { [weak self] in self?.copyHandle() },
            onTapLive: { [weak self] in self?.openLiveRoom() },
            onToggleBioExpand: { [weak self] in
                self?.collectionView.collectionViewLayout.invalidateLayout()
            }
        )
    }

    private func openLiveRoom() {
        guard let liveCard = profile.liveRoomCard else { return }
        if liveCard.source == .douyin || liveCard.source == .tiktok {
            router.openShortFeed(items: [liveCard], startIndex: 0, from: self)
        } else {
            router.openLongPlayer(card: liveCard, episodeIndex: 0, multiLive: false, from: self)
        }
    }
}

// MARK: - UICollectionViewDataSource & Delegate

extension CreatorProfileViewController: UICollectionViewDataSource, UICollectionViewDelegate {

    func numberOfSections(in collectionView: UICollectionView) -> Int {
        2
    }

    func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int {
        section == 0 ? 1 : profile.works.count
    }

    func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell {
        if indexPath.section == 0 {
            if isDouyinStyle {
                let cell = collectionView.dequeueReusableCell(
                    withReuseIdentifier: DouyinCreatorHeaderCell.reuseId,
                    for: indexPath
                ) as! DouyinCreatorHeaderCell
                configureDouyinHeader(cell)
                return cell
            }
            let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: CreatorHeaderCell.reuseId,
                for: indexPath
            ) as! CreatorHeaderCell
            configure(cell)
            return cell
        }

        if isDouyinStyle {
            let cell = collectionView.dequeueReusableCell(
                withReuseIdentifier: DouyinCreatorWorkCell.reuseId,
                for: indexPath
            ) as! DouyinCreatorWorkCell
            cell.configure(card: profile.works[indexPath.item])
            return cell
        }

        let cell = collectionView.dequeueReusableCell(
            withReuseIdentifier: CreatorWorkCell.reuseId,
            for: indexPath
        ) as! CreatorWorkCell
        cell.configure(card: profile.works[indexPath.item], landscape: isLandscapeWorks)
        return cell
    }

    func collectionView(
        _ collectionView: UICollectionView,
        viewForSupplementaryElementOfKind kind: String,
        at indexPath: IndexPath
    ) -> UICollectionReusableView {
        if isDouyinStyle {
            let header = collectionView.dequeueReusableSupplementaryView(
                ofKind: kind,
                withReuseIdentifier: DouyinWorksTabHeaderView.reuseId,
                for: indexPath
            ) as! DouyinWorksTabHeaderView
            header.configure(countText: douyinWorksCountText, statusText: douyinWorksStatusText)
            return header
        }
        let header = collectionView.dequeueReusableSupplementaryView(
            ofKind: kind,
            withReuseIdentifier: ShelfSectionHeaderView.reuseId,
            for: indexPath
        ) as! ShelfSectionHeaderView
        header.configure(title: "全部作品", subtitle: worksSubtitle)
        return header
    }

    func collectionView(_ collectionView: UICollectionView, willDisplay cell: UICollectionViewCell, forItemAt indexPath: IndexPath) {
        if indexPath.section == 1, hasMore, !isLoading, !store.usesMockData, indexPath.item >= profile.works.count - 6 {
            loadWorks(reset: false)
        }
    }

    func collectionView(_ collectionView: UICollectionView, didSelectItemAt indexPath: IndexPath) {
        guard indexPath.section == 1, profile.works.indices.contains(indexPath.item) else { return }
        let card = profile.works[indexPath.item]
        router.openCard(card, playlist: profile.works, from: self)
    }

    func scrollViewDidScroll(_ scrollView: UIScrollView) {
        guard isDouyinStyle else { return }
        let progress = (scrollView.contentOffset.y - 96) / 68
        applyFloatingNavAppearance(progress: progress)
    }
}

// MARK: - UIGestureRecognizerDelegate

extension CreatorProfileViewController: UIGestureRecognizerDelegate {
    func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        guard let nav = navigationController,
              gestureRecognizer === nav.interactivePopGestureRecognizer else {
            return true
        }
        return nav.viewControllers.count > 1
            && nav.topViewController === self
            && nav.transitionCoordinator == nil
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldBeRequiredToFailBy otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        guard let pop = navigationController?.interactivePopGestureRecognizer,
              gestureRecognizer === pop else {
            return false
        }
        guard let otherPan = otherGestureRecognizer as? UIPanGestureRecognizer,
              let scrollView = otherPan.view as? UIScrollView,
              otherPan === scrollView.panGestureRecognizer else {
            return false
        }
        return scrollView.isDescendant(of: view)
    }
}

// MARK: - Creator Hero

/// The creator feed's `hero` card: `author` or `title` is the name, the cover or author avatar the
/// avatar, and `extra` carries followed, signature, followers, following, likes, worksCount, place and handle.
/// Counts come as numbers or preformatted strings ("12.3万").
private struct CreatorHero {
    let name: String?
    let handle: String?
    let location: String?
    let signature: String?
    let followers: String?
    let following: String?
    let likes: String?
    let worksCount: String?
    let followed: Bool?
    let avatarURL: URL?

    init(_ card: MediaCard) {
        func text(_ value: String?) -> String? { value.flatMap { $0.isEmpty ? nil : $0 } }
        func count(_ key: String) -> String? {
            switch card.extra[key] {
            case .int(let value)?: return MediaFormat.compactCount(value)
            case .double(let value)? where value.isFinite: return MediaFormat.compactCount(Int(value))
            case .string(let value)?: return text(value)
            default: return nil
            }
        }
        name = text(card.author) ?? text(card.title)
        handle = text(card.extra["handle"]?.stringValue)
        let rawPlace = text(card.extra["place"]?.stringValue)
        location = rawPlace?.replacingOccurrences(of: "IP属地：", with: "")
        signature = text(card.extra["signature"]?.stringValue) ?? text(card.subtitle)
        followers = count("followers")
        following = count("following")
        likes = count("likes")
        worksCount = count("worksCount")
        followed = card.extra["followed"]?.boolValue
        avatarURL = card.authorAvatarURL ?? card.coverURL
    }
}

// MARK: - Douyin Creator Header Cell (Official Layout)

@MainActor
private final class CreatorBannerGradientView: UIView {
    private let gradientLayer = CAGradientLayer()
    private let radialGlowLayer = CAGradientLayer()
    private let scrimLayer = CAGradientLayer()

    override init(frame: CGRect) {
        super.init(frame: frame)
        clipsToBounds = true
        backgroundColor = UIColor(hex: 0x3D78C4)

        gradientLayer.startPoint = CGPoint(x: 0.1, y: 0.0)
        gradientLayer.endPoint = CGPoint(x: 0.9, y: 1.0)
        layer.addSublayer(gradientLayer)

        radialGlowLayer.type = .radial
        radialGlowLayer.startPoint = CGPoint(x: 0.78, y: 0.18)
        radialGlowLayer.endPoint = CGPoint(x: 0.12, y: 0.96)
        layer.addSublayer(radialGlowLayer)

        scrimLayer.colors = [
            UIColor.black.withAlphaComponent(0.18).cgColor,
            UIColor.clear.cgColor,
            UIColor.black.withAlphaComponent(0.32).cgColor,
        ]
        scrimLayer.locations = [0.0, 0.45, 1.0]
        layer.addSublayer(scrimLayer)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        gradientLayer.frame = bounds
        radialGlowLayer.frame = bounds
        scrimLayer.frame = bounds
        CATransaction.commit()
    }

    func apply(mood: ArtworkMood) {
        let palette = MediaArtworkView.palette(for: mood)
        let topColor = UIColor(hex: 0x6AA3DE).mixed(with: palette.0, amount: 0.30)
        let bottomColor = UIColor(hex: 0x2A60B0).mixed(with: palette.1, amount: 0.35)
        backgroundColor = bottomColor
        gradientLayer.colors = [topColor.cgColor, bottomColor.cgColor]
        radialGlowLayer.colors = [
            UIColor(hex: 0xA8D5FA).withAlphaComponent(0.46).cgColor,
            UIColor.clear.cgColor,
        ]
    }
}

@MainActor
private final class DouyinCreatorHeaderCell: UICollectionViewCell {
    static let reuseId = "DouyinCreatorHeaderCell"

    private let bannerView = CreatorBannerGradientView()

    private let avatarRingView = UIView()
    private let avatarView = AvatarBadgeView()
    private let avatarLiveTag = UILabel()
    private let nameLabel = UILabel()
    private let handleButton = UIButton(type: .custom)

    private let sheetView = UIView()
    private let statsStack = UIStackView()
    private let signatureLabel = UILabel()
    private let bioExpandButton = UIButton(type: .custom)
    private let chipsWrap = UIView()
    private let chipsStack = UIStackView()

    private let actionRow = UIStackView()
    private let followButton = UIButton(type: .custom)
    private let shareSquareButton = UIButton(type: .system)

    private var bannerHeightConstraint: NSLayoutConstraint!
    private var isBioExpanded = false
    private var currentSignature = ""

    private var onToggleFollow: (() -> Void)?
    private var onShare: (() -> Void)?
    private var onCopyHandle: (() -> Void)?
    private var onTapLive: (() -> Void)?
    private var onToggleBioExpand: (() -> Void)?

    override init(frame: CGRect) {
        super.init(frame: frame)
        setup()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func setup() {
        contentView.backgroundColor = Theme.canvas

        bannerView.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(bannerView)

        // Hero identity row resting near bottom of banner
        avatarRingView.layer.cornerRadius = 44
        avatarRingView.layer.borderWidth = 2.5
        avatarRingView.layer.borderColor = UIColor.white.cgColor
        avatarRingView.clipsToBounds = true
        avatarRingView.isUserInteractionEnabled = true
        avatarRingView.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(handleTapAvatar)))
        avatarRingView.translatesAutoresizingMaskIntoConstraints = false

        avatarView.isUserInteractionEnabled = false
        avatarView.translatesAutoresizingMaskIntoConstraints = false
        avatarRingView.addSubview(avatarView)

        avatarLiveTag.text = "直播中"
        avatarLiveTag.font = .systemFont(ofSize: 10, weight: .bold)
        avatarLiveTag.textColor = .white
        avatarLiveTag.textAlignment = .center
        avatarLiveTag.backgroundColor = UIColor(hex: 0xFE2C55)
        avatarLiveTag.layer.cornerRadius = 8
        avatarLiveTag.layer.borderWidth = 1.5
        avatarLiveTag.layer.borderColor = UIColor.white.cgColor
        avatarLiveTag.clipsToBounds = true
        avatarLiveTag.isHidden = true
        avatarLiveTag.isUserInteractionEnabled = true
        avatarLiveTag.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(handleTapAvatar)))
        avatarLiveTag.translatesAutoresizingMaskIntoConstraints = false

        nameLabel.font = .systemFont(ofSize: 22, weight: .bold)
        nameLabel.textColor = .white
        nameLabel.numberOfLines = 2
        nameLabel.layer.shadowColor = UIColor.black.cgColor
        nameLabel.layer.shadowOpacity = 0.28
        nameLabel.layer.shadowRadius = 4
        nameLabel.layer.shadowOffset = CGSize(width: 0, height: 1)

        handleButton.contentHorizontalAlignment = .leading
        handleButton.addTarget(self, action: #selector(handleCopyHandle), for: .touchUpInside)

        let nameStack = UIStackView(arrangedSubviews: [nameLabel, handleButton])
        nameStack.axis = .vertical
        nameStack.alignment = .leading
        nameStack.spacing = 4
        nameStack.translatesAutoresizingMaskIntoConstraints = false

        bannerView.addSubview(avatarRingView)
        bannerView.addSubview(avatarLiveTag)
        bannerView.addSubview(nameStack)

        // Overlapping rounded-top content sheet
        sheetView.backgroundColor = Theme.canvas
        sheetView.layer.cornerRadius = 16
        sheetView.layer.cornerCurve = .continuous
        sheetView.layer.maskedCorners = [.layerMinXMinYCorner, .layerMaxXMinYCorner]
        sheetView.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(sheetView)

        statsStack.axis = .horizontal
        statsStack.alignment = .firstBaseline
        statsStack.spacing = 20
        statsStack.translatesAutoresizingMaskIntoConstraints = false

        let statsWrap = UIView()
        statsWrap.addSubview(statsStack)
        NSLayoutConstraint.activate([
            statsStack.topAnchor.constraint(equalTo: statsWrap.topAnchor),
            statsStack.leadingAnchor.constraint(equalTo: statsWrap.leadingAnchor),
            statsStack.bottomAnchor.constraint(equalTo: statsWrap.bottomAnchor),
            statsStack.trailingAnchor.constraint(lessThanOrEqualTo: statsWrap.trailingAnchor),
        ])

        signatureLabel.font = .systemFont(ofSize: 14, weight: .regular)
        signatureLabel.textColor = Theme.textPrimary
        signatureLabel.numberOfLines = 3
        signatureLabel.setContentCompressionResistancePriority(.required, for: .vertical)
        signatureLabel.isUserInteractionEnabled = true
        signatureLabel.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(handleToggleBio)))

        bioExpandButton.setTitle("展开更多", for: .normal)
        bioExpandButton.titleLabel?.font = .systemFont(ofSize: 12.5, weight: .medium)
        bioExpandButton.setTitleColor(Theme.textTertiary, for: .normal)
        bioExpandButton.contentHorizontalAlignment = .leading
        bioExpandButton.isHidden = true
        bioExpandButton.addTarget(self, action: #selector(handleToggleBio), for: .touchUpInside)

        chipsStack.axis = .horizontal
        chipsStack.alignment = .center
        chipsStack.spacing = 6
        chipsStack.translatesAutoresizingMaskIntoConstraints = false
        chipsWrap.addSubview(chipsStack)
        NSLayoutConstraint.activate([
            chipsStack.topAnchor.constraint(equalTo: chipsWrap.topAnchor),
            chipsStack.leadingAnchor.constraint(equalTo: chipsWrap.leadingAnchor),
            chipsStack.bottomAnchor.constraint(equalTo: chipsWrap.bottomAnchor),
            chipsStack.trailingAnchor.constraint(lessThanOrEqualTo: chipsWrap.trailingAnchor),
        ])

        // Action row: full-width Douyin red CTA + square share button
        actionRow.axis = .horizontal
        actionRow.alignment = .fill
        actionRow.spacing = 8

        followButton.layer.cornerRadius = 8
        followButton.layer.cornerCurve = .continuous
        followButton.clipsToBounds = true
        followButton.titleLabel?.font = .systemFont(ofSize: 15, weight: .semibold)
        followButton.addTarget(self, action: #selector(handleFollow), for: .touchUpInside)

        shareSquareButton.layer.cornerRadius = 8
        shareSquareButton.layer.cornerCurve = .continuous
        shareSquareButton.clipsToBounds = true
        shareSquareButton.setImage(
            UIImage(systemName: "paperplane.fill", withConfiguration: UIImage.SymbolConfiguration(pointSize: 14, weight: .medium)),
            for: .normal
        )
        shareSquareButton.accessibilityLabel = "分享创作者"
        shareSquareButton.addTarget(self, action: #selector(handleShare), for: .touchUpInside)

        actionRow.addArrangedSubview(followButton)
        actionRow.addArrangedSubview(shareSquareButton)

        let bodyStack = UIStackView(arrangedSubviews: [
            statsWrap,
            signatureLabel,
            bioExpandButton,
            chipsWrap,
            actionRow,
        ])
        bodyStack.axis = .vertical
        bodyStack.alignment = .fill
        bodyStack.spacing = 10
        bodyStack.setCustomSpacing(4, after: signatureLabel)
        bodyStack.setCustomSpacing(14, after: chipsWrap)
        bodyStack.translatesAutoresizingMaskIntoConstraints = false
        sheetView.addSubview(bodyStack)

        bannerHeightConstraint = bannerView.heightAnchor.constraint(equalToConstant: 228)

        NSLayoutConstraint.activate([
            bannerView.topAnchor.constraint(equalTo: contentView.topAnchor),
            bannerView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            bannerView.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            bannerHeightConstraint,

            avatarRingView.leadingAnchor.constraint(equalTo: bannerView.leadingAnchor, constant: 16),
            avatarRingView.bottomAnchor.constraint(equalTo: bannerView.bottomAnchor, constant: -28),
            avatarRingView.widthAnchor.constraint(equalToConstant: 88),
            avatarRingView.heightAnchor.constraint(equalToConstant: 88),

            avatarView.topAnchor.constraint(equalTo: avatarRingView.topAnchor),
            avatarView.leadingAnchor.constraint(equalTo: avatarRingView.leadingAnchor),
            avatarView.trailingAnchor.constraint(equalTo: avatarRingView.trailingAnchor),
            avatarView.bottomAnchor.constraint(equalTo: avatarRingView.bottomAnchor),

            avatarLiveTag.centerXAnchor.constraint(equalTo: avatarRingView.centerXAnchor),
            avatarLiveTag.bottomAnchor.constraint(equalTo: avatarRingView.bottomAnchor, constant: 4),
            avatarLiveTag.widthAnchor.constraint(equalToConstant: 44),
            avatarLiveTag.heightAnchor.constraint(equalToConstant: 16),

            nameStack.leadingAnchor.constraint(equalTo: avatarRingView.trailingAnchor, constant: 14),
            nameStack.trailingAnchor.constraint(lessThanOrEqualTo: bannerView.trailingAnchor, constant: -16),
            nameStack.centerYAnchor.constraint(equalTo: avatarRingView.centerYAnchor, constant: 2),

            sheetView.topAnchor.constraint(equalTo: bannerView.bottomAnchor, constant: -14),
            sheetView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            sheetView.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            sheetView.bottomAnchor.constraint(equalTo: contentView.bottomAnchor),

            bodyStack.topAnchor.constraint(equalTo: sheetView.topAnchor, constant: 16),
            bodyStack.leadingAnchor.constraint(equalTo: sheetView.leadingAnchor, constant: 16),
            bodyStack.trailingAnchor.constraint(equalTo: sheetView.trailingAnchor, constant: -16),
            bodyStack.bottomAnchor.constraint(equalTo: sheetView.bottomAnchor, constant: -10),

            followButton.heightAnchor.constraint(equalToConstant: 40),
            shareSquareButton.widthAnchor.constraint(equalToConstant: 40),
            shareSquareButton.heightAnchor.constraint(equalToConstant: 40),
        ])
    }

    func configure(
        profile: CreatorProfile,
        avatarURL: URL?,
        topSafeInset: CGFloat,
        canFollow: Bool,
        followed: Bool,
        onToggleFollow: @escaping () -> Void,
        onShare: @escaping () -> Void,
        onCopyHandle: @escaping () -> Void,
        onTapLive: @escaping () -> Void,
        onToggleBioExpand: @escaping () -> Void
    ) {
        self.onToggleFollow = onToggleFollow
        self.onShare = onShare
        self.onCopyHandle = onCopyHandle
        self.onTapLive = onTapLive
        self.onToggleBioExpand = onToggleBioExpand

        let safeTop = max(topSafeInset, 54)
        bannerHeightConstraint.constant = safeTop + 174
        bannerView.apply(mood: profile.artworkMood)

        let hasLive = profile.liveRoomCard != nil
        avatarView.configure(name: profile.name, mood: profile.artworkMood, fontSize: 32, avatarURL: avatarURL)
        avatarRingView.layer.borderColor = (hasLive ? UIColor(hex: 0xFE2C55) : UIColor.white).cgColor
        avatarLiveTag.isHidden = !hasLive

        nameLabel.text = profile.name

        if !profile.handle.isEmpty {
            let prefix = profile.source == .douyin ? "抖音号：" : "@"
            let attr = NSMutableAttributedString(
                string: "\(prefix)\(profile.handle) ",
                attributes: [
                    .font: Theme.Font.tabularMeta(size: 12.5, weight: .regular),
                    .foregroundColor: UIColor.white.withAlphaComponent(0.86),
                ]
            )
            if let copyImg = UIImage(systemName: "doc.on.doc", withConfiguration: UIImage.SymbolConfiguration(pointSize: 10.5, weight: .medium))?
                .withTintColor(UIColor.white.withAlphaComponent(0.78), renderingMode: .alwaysOriginal) {
                let attach = NSTextAttachment()
                attach.image = copyImg
                attach.bounds = CGRect(x: 0, y: -1.5, width: 11.5, height: 12.5)
                attr.append(NSAttributedString(attachment: attach))
            }
            handleButton.setAttributedTitle(attr, for: .normal)
            handleButton.isHidden = false
        } else {
            handleButton.isHidden = true
        }

        // Inline borderless stats: 460.8万 获赞   0 关注   71.7万 粉丝
        statsStack.arrangedSubviews.forEach { $0.removeFromSuperview() }
        var statPairs: [(String, String)] = []
        statPairs.append((profile.likesText.isEmpty ? "—" : profile.likesText, "获赞"))
        if !profile.followingText.isEmpty {
            statPairs.append((profile.followingText, "关注"))
        }
        statPairs.append((profile.followersText.isEmpty ? "—" : profile.followersText, "粉丝"))
        for (value, caption) in statPairs {
            statsStack.addArrangedSubview(makeInlineStatLabel(value: value, caption: caption))
        }

        // Bio
        if currentSignature != profile.signature {
            currentSignature = profile.signature
            isBioExpanded = false
        }
        let trimmedSig = profile.signature.trimmingCharacters(in: .whitespacesAndNewlines)
        signatureLabel.isHidden = trimmedSig.isEmpty
        if !trimmedSig.isEmpty {
            let para = NSMutableParagraphStyle()
            para.lineSpacing = 3.5
            signatureLabel.attributedText = NSAttributedString(
                string: trimmedSig,
                attributes: [
                    .font: UIFont.systemFont(ofSize: 14, weight: .regular),
                    .foregroundColor: Theme.textPrimary,
                    .paragraphStyle: para,
                ]
            )
            signatureLabel.numberOfLines = isBioExpanded ? 0 : 3
            let isLong = trimmedSig.count > 66 || trimmedSig.components(separatedBy: "\n").count > 3
            bioExpandButton.isHidden = !isLong
            bioExpandButton.setTitle(isBioExpanded ? "收起" : "展开更多", for: .normal)
        } else {
            bioExpandButton.isHidden = true
        }

        // Compact rectangular micro-chips (IP / region)
        chipsStack.arrangedSubviews.forEach { $0.removeFromSuperview() }
        if !profile.location.isEmpty {
            let cleanLoc = profile.location.replacingOccurrences(of: "IP：", with: "").replacingOccurrences(of: "IP属地：", with: "")
            chipsStack.addArrangedSubview(makeMicroChip("IP：\(cleanLoc)"))
        }
        chipsWrap.isHidden = chipsStack.arrangedSubviews.isEmpty

        // Action row
        followButton.isHidden = !canFollow
        if followed {
            followButton.backgroundColor = Theme.surfaceElevated
            followButton.setTitleColor(Theme.textPrimary, for: .normal)
            followButton.setTitle("已关注", for: .normal)
        } else {
            followButton.backgroundColor = UIColor(hex: 0xFE2C55)
            followButton.setTitleColor(.white, for: .normal)
            followButton.setTitle("+ 关注", for: .normal)
        }
        shareSquareButton.backgroundColor = Theme.surfaceElevated
        shareSquareButton.tintColor = Theme.textPrimary
    }

    private func makeInlineStatLabel(value: String, caption: String) -> UILabel {
        let label = UILabel()
        let attr = NSMutableAttributedString(
            string: value,
            attributes: [
                .font: Theme.Font.tabularMeta(size: 17.5, weight: .bold),
                .foregroundColor: Theme.textPrimary,
            ]
        )
        attr.append(NSAttributedString(
            string: " \(caption)",
            attributes: [
                .font: UIFont.systemFont(ofSize: 12.5, weight: .regular),
                .foregroundColor: Theme.textSecondary,
            ]
        ))
        label.attributedText = attr
        return label
    }

    private func makeMicroChip(_ text: String) -> UIView {
        let pill = UIView()
        pill.translatesAutoresizingMaskIntoConstraints = false
        pill.backgroundColor = Theme.surfaceElevated
        pill.layer.cornerRadius = 4
        pill.layer.cornerCurve = .continuous

        let label = UILabel()
        label.text = text
        label.font = .systemFont(ofSize: 11.5, weight: .regular)
        label.textColor = Theme.textSecondary
        label.setContentCompressionResistancePriority(.required, for: .vertical)
        label.setContentHuggingPriority(.required, for: .horizontal)
        label.translatesAutoresizingMaskIntoConstraints = false
        pill.addSubview(label)
        NSLayoutConstraint.activate([
            pill.heightAnchor.constraint(greaterThanOrEqualToConstant: 22),
            label.topAnchor.constraint(equalTo: pill.topAnchor, constant: 3.5),
            label.bottomAnchor.constraint(equalTo: pill.bottomAnchor, constant: -3.5),
            label.leadingAnchor.constraint(equalTo: pill.leadingAnchor, constant: 7),
            label.trailingAnchor.constraint(equalTo: pill.trailingAnchor, constant: -7),
        ])
        return pill
    }

    @objc private func handleFollow() { onToggleFollow?() }
    @objc private func handleShare() { onShare?() }
    @objc private func handleCopyHandle() { onCopyHandle?() }
    @objc private func handleTapAvatar() {
        if !avatarLiveTag.isHidden { onTapLive?() }
    }
    @objc private func handleToggleBio() {
        isBioExpanded.toggle()
        signatureLabel.numberOfLines = isBioExpanded ? 0 : 3
        bioExpandButton.setTitle(isBioExpanded ? "收起" : "展开更多", for: .normal)
        onToggleBioExpand?()
    }
}

// MARK: - Douyin Works Tab Header

@MainActor
private final class DouyinWorksTabHeaderView: UICollectionReusableView {
    static let reuseId = "DouyinWorksTabHeaderView"

    private let titleLabel = UILabel()
    private let countLabel = UILabel()
    private let statusLabel = UILabel()
    private let underlineView = UIView()
    private let hairline = UIView()

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = Theme.canvas

        titleLabel.text = "作品"
        titleLabel.font = .systemFont(ofSize: 16, weight: .semibold)
        titleLabel.textColor = Theme.textPrimary
        titleLabel.translatesAutoresizingMaskIntoConstraints = false

        countLabel.font = Theme.Font.tabularMeta(size: 14.5, weight: .medium)
        countLabel.textColor = Theme.textSecondary
        countLabel.translatesAutoresizingMaskIntoConstraints = false

        statusLabel.font = Theme.Font.meta()
        statusLabel.textColor = Theme.textTertiary
        statusLabel.translatesAutoresizingMaskIntoConstraints = false

        underlineView.backgroundColor = Theme.textPrimary
        underlineView.layer.cornerRadius = 1.25
        underlineView.translatesAutoresizingMaskIntoConstraints = false

        hairline.backgroundColor = Theme.hairline
        hairline.translatesAutoresizingMaskIntoConstraints = false

        addSubview(titleLabel)
        addSubview(countLabel)
        addSubview(statusLabel)
        addSubview(underlineView)
        addSubview(hairline)

        let px = 1.0 / max(traitCollection.displayScale, 2.0)
        NSLayoutConstraint.activate([
            titleLabel.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 16),
            titleLabel.centerYAnchor.constraint(equalTo: centerYAnchor),

            countLabel.leadingAnchor.constraint(equalTo: titleLabel.trailingAnchor, constant: 5),
            countLabel.firstBaselineAnchor.constraint(equalTo: titleLabel.firstBaselineAnchor),

            statusLabel.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -16),
            statusLabel.centerYAnchor.constraint(equalTo: centerYAnchor),

            underlineView.leadingAnchor.constraint(equalTo: titleLabel.leadingAnchor),
            underlineView.trailingAnchor.constraint(equalTo: titleLabel.trailingAnchor),
            underlineView.bottomAnchor.constraint(equalTo: bottomAnchor, constant: -1),
            underlineView.heightAnchor.constraint(equalToConstant: 2.5),

            hairline.leadingAnchor.constraint(equalTo: leadingAnchor),
            hairline.trailingAnchor.constraint(equalTo: trailingAnchor),
            hairline.bottomAnchor.constraint(equalTo: bottomAnchor),
            hairline.heightAnchor.constraint(equalToConstant: px),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(countText: String, statusText: String?) {
        countLabel.text = countText
        countLabel.isHidden = countText.isEmpty
        statusLabel.text = statusText
        statusLabel.isHidden = statusText == nil
    }
}

// MARK: - Douyin Edge-to-Edge Full-Bleed Work Tile

@MainActor
private final class DouyinCreatorWorkCell: UICollectionViewCell {
    static let reuseId = "DouyinCreatorWorkCell"

    private let artworkView = MediaArtworkView()
    private let bottomScrim = CAGradientLayer()
    private let pinnedBadge = UILabel()
    private let liveBadge = UILabel()
    private let heartIcon = UIImageView()
    private let likeLabel = UILabel()

    override init(frame: CGRect) {
        super.init(frame: frame)
        contentView.clipsToBounds = true
        contentView.backgroundColor = Theme.surfaceElevated

        artworkView.applyContinuousCorners(0)
        artworkView.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(artworkView)

        bottomScrim.colors = [
            UIColor.clear.cgColor,
            UIColor.black.withAlphaComponent(0.52).cgColor,
        ]
        bottomScrim.locations = [0.0, 1.0]
        contentView.layer.addSublayer(bottomScrim)

        // Official Douyin golden-yellow "置顶" pill
        pinnedBadge.text = "置顶"
        pinnedBadge.font = .systemFont(ofSize: 10.5, weight: .bold)
        pinnedBadge.textColor = UIColor(hex: 0x1C1917)
        pinnedBadge.textAlignment = .center
        pinnedBadge.backgroundColor = UIColor(hex: 0xFACC15)
        pinnedBadge.layer.cornerRadius = 3
        pinnedBadge.layer.cornerCurve = .continuous
        pinnedBadge.clipsToBounds = true
        pinnedBadge.isHidden = true
        pinnedBadge.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(pinnedBadge)

        liveBadge.text = "直播"
        liveBadge.font = .systemFont(ofSize: 10.5, weight: .bold)
        liveBadge.textColor = .white
        liveBadge.textAlignment = .center
        liveBadge.backgroundColor = UIColor(hex: 0xFE2C55)
        liveBadge.layer.cornerRadius = 3
        liveBadge.clipsToBounds = true
        liveBadge.isHidden = true
        liveBadge.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(liveBadge)

        heartIcon.image = UIImage(
            systemName: "heart",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 11.5, weight: .semibold)
        )
        heartIcon.tintColor = .white
        heartIcon.translatesAutoresizingMaskIntoConstraints = false

        likeLabel.font = Theme.Font.tabularMeta(size: 12, weight: .semibold)
        likeLabel.textColor = .white
        likeLabel.layer.shadowColor = UIColor.black.cgColor
        likeLabel.layer.shadowOpacity = 0.45
        likeLabel.layer.shadowRadius = 2
        likeLabel.layer.shadowOffset = CGSize(width: 0, height: 1)

        let likeRow = UIStackView(arrangedSubviews: [heartIcon, likeLabel])
        likeRow.axis = .horizontal
        likeRow.alignment = .center
        likeRow.spacing = 3.5
        likeRow.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(likeRow)

        NSLayoutConstraint.activate([
            artworkView.topAnchor.constraint(equalTo: contentView.topAnchor),
            artworkView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            artworkView.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            artworkView.bottomAnchor.constraint(equalTo: contentView.bottomAnchor),

            pinnedBadge.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 6),
            pinnedBadge.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: 6),
            pinnedBadge.widthAnchor.constraint(equalToConstant: 32),
            pinnedBadge.heightAnchor.constraint(equalToConstant: 18),

            liveBadge.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 6),
            liveBadge.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: 6),
            liveBadge.widthAnchor.constraint(equalToConstant: 32),
            liveBadge.heightAnchor.constraint(equalToConstant: 18),

            likeRow.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: 6),
            likeRow.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -6),
            likeRow.trailingAnchor.constraint(lessThanOrEqualTo: contentView.trailingAnchor, constant: -6),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let h = contentView.bounds.height
        bottomScrim.frame = CGRect(x: 0, y: h * 0.62, width: contentView.bounds.width, height: h * 0.38)
    }

    func configure(card: MediaCard) {
        artworkView.configure(
            mood: card.artworkMood,
            monogram: card.artworkMonogram,
            showBottomScrim: false,
            coverURL: card.coverURL
        )
        let isPinned = card.extra["pinned"]?.boolValue == true
        pinnedBadge.isHidden = !isPinned || card.isLive
        liveBadge.isHidden = !card.isLive

        let statText = !card.likeCountText.isEmpty ? card.likeCountText : card.viewerCountText
        heartIcon.isHidden = statText.isEmpty
        likeLabel.text = statText
    }
}

// MARK: - Non-Douyin Creator Header Cell (Bilibili / YouTube / Other)

@MainActor
private final class CreatorHeaderCell: UICollectionViewCell {
    static let reuseId = "CreatorHeaderCell"

    private let bannerView = UIView()
    private let bannerGradient = GradientView()
    private let bannerFade = GradientView(locations: [0.0, 0.65, 1.0])

    private let avatarView = AvatarBadgeView()
    private let nameLabel = UILabel()
    private let modeChip = UIView()
    private let modeIconView = UIImageView()
    private let modeLabel = UILabel()
    private let metaLabel = UILabel()

    private let statsCard = UIView()
    private let followersValue = UILabel()
    private let likesValue = UILabel()
    private let worksValue = UILabel()

    private let signatureLabel = UILabel()
    private let followButton = UIButton(type: .system)
    private let livePillButton = UIButton(type: .system)
    private let livePulseDot = UIView()

    private var onToggleFollow: (() -> Void)?
    private var onTapLive: (() -> Void)?

    override init(frame: CGRect) {
        super.init(frame: frame)
        setup()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func setup() {
        bannerView.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(bannerView)
        bannerGradient.gradientLayer.startPoint = CGPoint(x: 0.0, y: 0.0)
        bannerGradient.gradientLayer.endPoint = CGPoint(x: 1.0, y: 1.0)
        bannerView.addSubview(bannerGradient)
        bannerGradient.pin(to: bannerView)
        bannerView.addSubview(bannerFade)
        bannerFade.pin(to: bannerView)

        let mainStack = UIStackView()
        mainStack.axis = .vertical
        mainStack.spacing = Theme.Space.md
        mainStack.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(mainStack)

        let identityRow = UIStackView()
        identityRow.axis = .horizontal
        identityRow.alignment = .center
        identityRow.spacing = Theme.Space.lg

        avatarView.translatesAutoresizingMaskIntoConstraints = false
        avatarView.layer.borderWidth = 2.5
        avatarView.layer.borderColor = UIColor.white.withAlphaComponent(0.35).cgColor
        NSLayoutConstraint.activate([
            avatarView.widthAnchor.constraint(equalToConstant: 72),
            avatarView.heightAnchor.constraint(equalToConstant: 72),
        ])

        let nameStack = UIStackView()
        nameStack.axis = .vertical
        nameStack.alignment = .leading
        nameStack.spacing = 6

        let nameLine = UIStackView()
        nameLine.axis = .horizontal
        nameLine.alignment = .center
        nameLine.spacing = 8

        nameLabel.font = .systemFont(ofSize: 22, weight: .bold)
        nameLabel.textColor = Theme.textPrimary

        modeChip.backgroundColor = Theme.surface
        modeChip.applyContinuousCorners(11)
        modeChip.layer.borderWidth = 1.0 / max(traitCollection.displayScale, 1)
        modeChip.translatesAutoresizingMaskIntoConstraints = false

        modeIconView.contentMode = .scaleAspectFit
        modeIconView.applyContinuousCorners(4)
        modeIconView.clipsToBounds = true
        modeIconView.translatesAutoresizingMaskIntoConstraints = false

        modeLabel.font = .systemFont(ofSize: 11, weight: .semibold)
        modeLabel.textColor = Theme.textSecondary
        modeLabel.translatesAutoresizingMaskIntoConstraints = false

        modeChip.addSubview(modeIconView)
        modeChip.addSubview(modeLabel)
        NSLayoutConstraint.activate([
            modeChip.heightAnchor.constraint(equalToConstant: 22),
            modeIconView.leadingAnchor.constraint(equalTo: modeChip.leadingAnchor, constant: 4),
            modeIconView.centerYAnchor.constraint(equalTo: modeChip.centerYAnchor),
            modeIconView.widthAnchor.constraint(equalToConstant: 14),
            modeIconView.heightAnchor.constraint(equalToConstant: 14),
            modeLabel.leadingAnchor.constraint(equalTo: modeIconView.trailingAnchor, constant: 4),
            modeLabel.trailingAnchor.constraint(equalTo: modeChip.trailingAnchor, constant: -7),
            modeLabel.centerYAnchor.constraint(equalTo: modeChip.centerYAnchor),
        ])

        nameLine.addArrangedSubview(nameLabel)
        nameLine.addArrangedSubview(modeChip)

        metaLabel.font = Theme.Font.caption()
        metaLabel.textColor = Theme.textSecondary

        nameStack.addArrangedSubview(nameLine)
        nameStack.addArrangedSubview(metaLabel)

        identityRow.addArrangedSubview(avatarView)
        identityRow.addArrangedSubview(nameStack)

        statsCard.backgroundColor = Theme.surface
        statsCard.applyContinuousCorners(Theme.Radius.card)
        statsCard.layer.borderWidth = 1.0 / max(traitCollection.displayScale, 1)

        let statsRow = UIStackView(arrangedSubviews: [
            makeStatColumn(valueLabel: followersValue, caption: "粉丝"),
            makeVerticalDivider(),
            makeStatColumn(valueLabel: likesValue, caption: "获赞"),
            makeVerticalDivider(),
            makeStatColumn(valueLabel: worksValue, caption: "作品"),
        ])
        statsRow.axis = .horizontal
        statsRow.alignment = .center
        statsRow.distribution = .fill
        statsRow.translatesAutoresizingMaskIntoConstraints = false
        statsCard.addSubview(statsRow)

        let col1 = statsRow.arrangedSubviews[0]
        let col2 = statsRow.arrangedSubviews[2]
        let col3 = statsRow.arrangedSubviews[4]

        NSLayoutConstraint.activate([
            statsRow.topAnchor.constraint(equalTo: statsCard.topAnchor, constant: 14),
            statsRow.bottomAnchor.constraint(equalTo: statsCard.bottomAnchor, constant: -14),
            statsRow.leadingAnchor.constraint(equalTo: statsCard.leadingAnchor, constant: 8),
            statsRow.trailingAnchor.constraint(equalTo: statsCard.trailingAnchor, constant: -8),
            col2.widthAnchor.constraint(equalTo: col1.widthAnchor),
            col3.widthAnchor.constraint(equalTo: col1.widthAnchor),
        ])

        signatureLabel.font = Theme.Font.body()
        signatureLabel.textColor = Theme.textSecondary
        signatureLabel.numberOfLines = 0

        let buttonsRow = UIStackView()
        buttonsRow.axis = .horizontal
        buttonsRow.spacing = Theme.Space.sm
        buttonsRow.alignment = .fill

        followButton.heightAnchor.constraint(greaterThanOrEqualToConstant: 44).isActive = true
        followButton.setContentCompressionResistancePriority(.required, for: .horizontal)
        followButton.addTarget(self, action: #selector(handleFollow), for: .touchUpInside)

        var liveConfig = UIButton.Configuration.filled()
        liveConfig.baseBackgroundColor = Theme.positive
        liveConfig.baseForegroundColor = .white
        liveConfig.cornerStyle = .capsule
        liveConfig.contentInsets = NSDirectionalEdgeInsets(top: 10, leading: 26, bottom: 10, trailing: 16)
        liveConfig.attributedTitle = AttributedString(
            "LIVE 直播中 · 进入直播间",
            attributes: AttributeContainer([.font: UIFont.systemFont(ofSize: 13, weight: .semibold)])
        )
        livePillButton.configuration = liveConfig
        livePillButton.heightAnchor.constraint(greaterThanOrEqualToConstant: 44).isActive = true
        livePillButton.addTarget(self, action: #selector(handleLive), for: .touchUpInside)

        livePulseDot.backgroundColor = .white
        livePulseDot.layer.cornerRadius = 3.5
        livePulseDot.translatesAutoresizingMaskIntoConstraints = false
        livePillButton.addSubview(livePulseDot)
        NSLayoutConstraint.activate([
            livePulseDot.leadingAnchor.constraint(equalTo: livePillButton.leadingAnchor, constant: 13),
            livePulseDot.centerYAnchor.constraint(equalTo: livePillButton.centerYAnchor),
            livePulseDot.widthAnchor.constraint(equalToConstant: 7),
            livePulseDot.heightAnchor.constraint(equalToConstant: 7),
        ])

        buttonsRow.addArrangedSubview(followButton)
        buttonsRow.addArrangedSubview(livePillButton)

        mainStack.addArrangedSubview(identityRow)
        mainStack.addArrangedSubview(statsCard)
        mainStack.addArrangedSubview(signatureLabel)
        mainStack.addArrangedSubview(buttonsRow)

        NSLayoutConstraint.activate([
            bannerView.topAnchor.constraint(equalTo: contentView.topAnchor),
            bannerView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            bannerView.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            bannerView.heightAnchor.constraint(equalToConstant: 156),

            mainStack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: Theme.Space.lg),
            mainStack.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            mainStack.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
            mainStack.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -Theme.Space.lg),
        ])
    }

    private func makeStatColumn(valueLabel: UILabel, caption: String) -> UIView {
        let stack = UIStackView()
        stack.axis = .vertical
        stack.alignment = .center
        stack.spacing = 3

        valueLabel.font = Theme.Font.tabularMeta(size: 18, weight: .bold)
        valueLabel.textColor = Theme.textPrimary

        let cap = UILabel()
        cap.text = caption
        cap.font = Theme.Font.meta()
        cap.textColor = Theme.textTertiary

        stack.addArrangedSubview(valueLabel)
        stack.addArrangedSubview(cap)
        return stack
    }

    private func makeVerticalDivider() -> UIView {
        let line = UIView()
        line.backgroundColor = Theme.hairline
        line.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([
            line.widthAnchor.constraint(equalToConstant: 1.0 / max(traitCollection.displayScale, 1)),
            line.heightAnchor.constraint(equalToConstant: 26),
        ])
        return line
    }

    func configure(
        profile: CreatorProfile,
        avatarURL: URL?,
        canFollow: Bool,
        followed: Bool,
        followVerb: String,
        accent: UIColor,
        onFillInk: UIColor,
        onToggleFollow: @escaping () -> Void,
        onTapLive: @escaping () -> Void
    ) {
        self.onToggleFollow = onToggleFollow
        self.onTapLive = onTapLive

        let palette = MediaArtworkView.palette(for: profile.artworkMood)
        bannerGradient.gradientLayer.colors = [palette.0.cgColor, palette.1.cgColor]

        let canvas = Theme.canvas.resolvedColor(with: traitCollection)
        let isDark = traitCollection.userInterfaceStyle == .dark
        bannerFade.gradientLayer.colors = [
            canvas.withAlphaComponent(isDark ? 0.25 : 0.50).cgColor,
            canvas.withAlphaComponent(0.88).cgColor,
            canvas.cgColor,
        ]

        let border = Theme.hairline.resolvedColor(with: traitCollection).cgColor
        statsCard.layer.borderColor = border
        modeChip.layer.borderColor = border

        avatarView.configure(name: profile.name, mood: profile.artworkMood, fontSize: 28, avatarURL: avatarURL)
        nameLabel.text = profile.name
        ModeIcon.apply(profile.source, to: modeIconView)
        modeLabel.text = profile.source.shortLabel
        let meta = [profile.handle.isEmpty ? "" : "@\(profile.handle)", profile.location].filter { !$0.isEmpty }
        metaLabel.text = meta.isEmpty ? profile.source.label : meta.joined(separator: " · ")

        followersValue.text = profile.followersText.isEmpty ? "—" : profile.followersText
        likesValue.text = profile.likesText.isEmpty ? "—" : profile.likesText
        worksValue.text = profile.worksCountText.isEmpty ? "—" : profile.worksCountText
        signatureLabel.text = profile.signature
        signatureLabel.isHidden = profile.signature.isEmpty
        followButton.isHidden = !canFollow

        var fConfig = UIButton.Configuration.filled()
        fConfig.cornerStyle = .capsule
        fConfig.imagePadding = 6
        fConfig.contentInsets = NSDirectionalEdgeInsets(top: 10, leading: 20, bottom: 10, trailing: 20)
        if followed {
            fConfig.baseBackgroundColor = Theme.surfaceElevated
            fConfig.baseForegroundColor = Theme.textSecondary
            fConfig.image = UIImage(
                systemName: "checkmark",
                withConfiguration: UIImage.SymbolConfiguration(pointSize: 12, weight: .bold)
            )
            fConfig.attributedTitle = AttributedString(
                "已\(followVerb)",
                attributes: AttributeContainer([.font: UIFont.systemFont(ofSize: 14, weight: .semibold)])
            )
        } else {
            fConfig.baseBackgroundColor = accent
            fConfig.baseForegroundColor = onFillInk
            fConfig.image = UIImage(
                systemName: "plus",
                withConfiguration: UIImage.SymbolConfiguration(pointSize: 12, weight: .bold)
            )
            fConfig.attributedTitle = AttributedString(
                followVerb,
                attributes: AttributeContainer([.font: UIFont.systemFont(ofSize: 14, weight: .semibold)])
            )
        }
        followButton.configuration = fConfig

        livePillButton.isHidden = profile.liveRoomCard == nil
        if !livePillButton.isHidden {
            livePulseDot.layer.removeAllAnimations()
            let pulse = CABasicAnimation(keyPath: "opacity")
            pulse.fromValue = 1.0
            pulse.toValue = 0.25
            pulse.duration = 0.9
            pulse.autoreverses = true
            pulse.repeatCount = .infinity
            livePulseDot.layer.add(pulse, forKey: "livePulse")
        }
    }

    @objc private func handleFollow() { onToggleFollow?() }
    @objc private func handleLive() { onTapLive?() }
}

// MARK: - Non-Douyin Creator Work Cell

@MainActor
private final class CreatorWorkCell: UICollectionViewCell {
    static let reuseId = "CreatorWorkCell"

    private let artworkView = MediaArtworkView()
    private let titleLabel = UILabel()
    private let metaLabel = UILabel()
    private var aspectConstraint: NSLayoutConstraint?

    override init(frame: CGRect) {
        super.init(frame: frame)

        artworkView.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(artworkView)

        titleLabel.font = Theme.Font.cardTitleCompact()
        titleLabel.textColor = Theme.textPrimary
        titleLabel.numberOfLines = 2
        titleLabel.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(titleLabel)

        metaLabel.font = Theme.Font.tabularMeta(size: 11, weight: .regular)
        metaLabel.textColor = Theme.textTertiary
        metaLabel.numberOfLines = 1
        metaLabel.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(metaLabel)

        let ratio = artworkView.heightAnchor.constraint(equalTo: artworkView.widthAnchor, multiplier: 4.0 / 3.0)
        ratio.priority = .defaultHigh
        aspectConstraint = ratio

        NSLayoutConstraint.activate([
            artworkView.topAnchor.constraint(equalTo: contentView.topAnchor),
            artworkView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            artworkView.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            ratio,

            titleLabel.topAnchor.constraint(equalTo: artworkView.bottomAnchor, constant: 7),
            titleLabel.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            titleLabel.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),

            metaLabel.topAnchor.constraint(equalTo: titleLabel.bottomAnchor, constant: 3),
            metaLabel.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            metaLabel.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            metaLabel.bottomAnchor.constraint(equalTo: contentView.bottomAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    /// `landscape` is the grid's shape (16:9), else portrait (3:4).
    func configure(card: MediaCard, landscape: Bool) {
        let multiplier: CGFloat = landscape ? (9.0 / 16.0) : (4.0 / 3.0)
        if let old = aspectConstraint, abs(old.multiplier - multiplier) > 0.01 {
            old.isActive = false
            let updated = artworkView.heightAnchor.constraint(equalTo: artworkView.widthAnchor, multiplier: multiplier)
            updated.priority = .defaultHigh
            updated.isActive = true
            aspectConstraint = updated
        }

        artworkView.configure(
            mood: card.artworkMood,
            monogram: card.artworkMonogram,
            topLeftText: card.isLive ? "LIVE" : (card.badge.isEmpty ? nil : card.badge),
            topLeftAccent: card.isLive ? Theme.positive : nil,
            bottomRightText: card.durationSec > 0 ? card.formattedDuration : nil,
            progress: card.progressFraction,
            progressAccent: Theme.accent(for: card.source),
            bookStyle: card.source.isReaderMode,
            coverURL: card.coverURL
        )

        titleLabel.text = card.title
        let stat = !card.likeCountText.isEmpty ? "♥ \(card.likeCountText)" : card.viewerCountText
        metaLabel.text = [stat, card.publishedText].filter { !$0.isEmpty }.joined(separator: " · ")
    }
}

private extension UIColor {
    func mixed(with other: UIColor, amount: CGFloat) -> UIColor {
        let t = min(max(amount, 0), 1)
        var r1: CGFloat = 0, g1: CGFloat = 0, b1: CGFloat = 0, a1: CGFloat = 0
        var r2: CGFloat = 0, g2: CGFloat = 0, b2: CGFloat = 0, a2: CGFloat = 0
        getRed(&r1, green: &g1, blue: &b1, alpha: &a1)
        other.getRed(&r2, green: &g2, blue: &b2, alpha: &a2)
        return UIColor(
            red: r1 + (r2 - r1) * t,
            green: g1 + (g2 - g1) * t,
            blue: b1 + (b2 - b1) * t,
            alpha: a1 + (a2 - a1) * t
        )
    }
}
