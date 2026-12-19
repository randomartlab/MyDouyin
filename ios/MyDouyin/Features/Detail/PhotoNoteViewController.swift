import UIKit

/// A community's photo note (小红书, and any plugin whose cards are `contentKind` gallery) as the
/// site's own app shows it: author and follow in the bar, the pictures edge to edge, the text with
/// its topics, the comments right under it, and a bar to comment, like and collect.
@MainActor
final class PhotoNoteViewController: UIViewController {

    private struct ReplyTarget {
        let parentId: String
        let replyId: String?
        let name: String
    }

    private struct CommentsState {
        var items: [CommentItem] = []
        var nextCursor = ""
        var hasMore = false
        var isLoading = false
        var loadedOnce = false
        var error: String?
        var replyCursor: [String: String] = [:]
        var replyHasMore: [String: Bool] = [:]
        var loadingReplies: Set<String> = []
    }

    // MARK: - State

    private let card: MediaCard
    private let store: AppStore
    private let router: AppRouting
    private var detail: MediaDetailData?
    private var social: NoteSocial
    private var comments = CommentsState()
    /// The first comment page's `canPost`; nil until it arrives.
    private var serverCanPost: Bool?
    private var emotePackages: [EmotePackageItem] = []
    private var emoteTable: [String: URL] = [:]
    private var replyTarget: ReplyTarget?
    private var isPosting = false
    /// Actions waiting on the core; a second tap waits for the first answer.
    private var pendingActions: Set<PlayAction> = []
    private var detailTask: Task<Void, Never>?
    private weak var previousPopDelegate: UIGestureRecognizerDelegate?

    /// The detail's card once loaded: it carries the author the site names.
    private var noteCard: MediaCard { detail?.card ?? card }
    private var accent: UIColor { Theme.accent(for: card.source) }
    private var commentTotal: Int { max(social.commentCount, comments.items.count) }
    private var canCompose: Bool {
        serverCanPost ?? (store.usesMockData || card.source.capabilities.contains(.commentPost))
    }

    // MARK: - Views

    private let scrollView = UIScrollView()
    private let contentStack = UIStackView()
    private let gallery = NoteGalleryView()
    private let titleLabel = UILabel()
    private let bodyLabel = CommentBodyLabel()
    private let topicsStack = UIStackView()
    private let metaLabel = UILabel()
    private let detailRetryButton = UIButton(type: .system)
    private let commentsHeader = UILabel()
    private let commentsStack = UIStackView()
    private let commentsFooter = UIButton(type: .system)

    private let backButton = UIButton(type: .system)
    private let authorControl = NoteAuthorControl()
    private let followButton = UIButton(type: .system)
    private let shareButton = UIButton(type: .system)

    private let bottomBar = UIView()
    private let composePill = UIButton(type: .system)
    private let likeButton = NoteActionButton()
    private let collectButton = NoteActionButton()
    private let commentButton = NoteActionButton()

    private let composerScrim = UIControl()
    private let composerBar = UIView()
    private let inputField = UITextField()
    private let emoteButton = UIButton(type: .system)
    private let sendButton = UIButton(type: .system)

    // MARK: - Init

    /// `detail` is what a screen that already loaded it hands over; nil loads it here.
    init(card: MediaCard, detail: MediaDetailData? = nil, store: AppStore, router: AppRouting) {
        self.card = card
        self.store = store
        self.router = router
        self.detail = detail
        social = NoteSocial(card: card, detail: detail)
        super.init(nibName: nil, bundle: nil)
        hidesBottomBarWhenPushed = true
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    // MARK: - Lifecycle

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = Theme.canvas
        buildNavigationBar()
        buildContent()
        buildBottomBar()
        buildComposer()
        renderNote()
        refreshBars()
        refreshComments()
        if detail == nil { loadDetail() }
        loadComments(reset: true)
        loadEmotes()
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        navigationController?.setNavigationBarHidden(false, animated: animated)
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        // The custom back button would switch off the edge swipe; this page answers for it.
        if let pop = navigationController?.interactivePopGestureRecognizer, pop.delegate !== self {
            previousPopDelegate = pop.delegate
            pop.delegate = self
        }
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        endCompose()
        if let pop = navigationController?.interactivePopGestureRecognizer, pop.delegate === self {
            pop.delegate = previousPopDelegate
        }
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        gallery.setImageHeight(noteGalleryHeight(width: view.bounds.width, ratio: galleryRatio))
    }

    // MARK: - Navigation bar

    private func buildNavigationBar() {
        let appearance = UINavigationBarAppearance()
        appearance.configureWithDefaultBackground()
        appearance.shadowColor = Theme.hairline
        navigationItem.standardAppearance = appearance
        navigationItem.scrollEdgeAppearance = appearance
        navigationItem.compactAppearance = appearance
        navigationItem.title = ""

        let isModalRoot = navigationController?.viewControllers.first === self && presentingViewController != nil
        var backConfig = UIButton.Configuration.plain()
        backConfig.image = UIImage(
            systemName: isModalRoot ? "xmark" : "chevron.left",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 18, weight: .semibold)
        )
        backConfig.baseForegroundColor = Theme.textPrimary
        backConfig.contentInsets = NSDirectionalEdgeInsets(top: 6, leading: 0, bottom: 6, trailing: 4)
        backButton.configuration = backConfig
        backButton.accessibilityLabel = isModalRoot ? "关闭" : "返回"
        backButton.addAction(UIAction { [weak self] _ in self?.close() }, for: .touchUpInside)

        authorControl.accessibilityIdentifier = "note.author"
        authorControl.addAction(UIAction { [weak self] _ in self?.openAuthor() }, for: .touchUpInside)

        followButton.accessibilityIdentifier = "note.follow"
        followButton.addAction(UIAction { [weak self] _ in self?.toggleFollow() }, for: .touchUpInside)

        var shareConfig = UIButton.Configuration.plain()
        shareConfig.image = UIImage(
            systemName: "square.and.arrow.up",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 17, weight: .regular)
        )
        shareConfig.baseForegroundColor = Theme.textPrimary
        shareConfig.contentInsets = NSDirectionalEdgeInsets(top: 6, leading: 6, bottom: 6, trailing: 0)
        shareButton.configuration = shareConfig
        shareButton.accessibilityLabel = "分享"
        shareButton.addAction(UIAction { [weak self] _ in self?.share() }, for: .touchUpInside)

        navigationItem.hidesBackButton = true
        navigationItem.leftBarButtonItems = [UIBarButtonItem(customView: backButton), UIBarButtonItem(customView: authorControl)]
        navigationItem.rightBarButtonItems = [UIBarButtonItem(customView: shareButton), UIBarButtonItem(customView: followButton)]
    }

    private func close() {
        if let nav = navigationController, nav.viewControllers.first !== self {
            nav.popViewController(animated: true)
        } else {
            dismiss(animated: true)
        }
    }

    private func openAuthor() {
        let author = noteCard
        guard !author.creatorId.isEmpty || !author.author.isEmpty else { return }
        router.openCreator(of: author, from: self)
    }

    private func share() {
        let shareCard = noteCard
        var items: [Any] = [noteTitle(postTitle, body: "") ?? shareCard.title]
        let link = ["shareUrl", "url", "webUrl"].lazy.compactMap { shareCard.extra[$0]?.stringValue }.first
        if let link, let url = URL(string: link) { items.append(url) }
        let sheet = UIActivityViewController(activityItems: items, applicationActivities: nil)
        sheet.popoverPresentationController?.sourceView = shareButton
        present(sheet, animated: true)
    }

    // MARK: - Content

    private func buildContent() {
        scrollView.alwaysBounceVertical = true
        scrollView.keyboardDismissMode = .interactive
        scrollView.delegate = self
        scrollView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(scrollView)

        contentStack.axis = .vertical
        contentStack.alignment = .fill
        contentStack.translatesAutoresizingMaskIntoConstraints = false
        scrollView.addSubview(contentStack)

        gallery.accessibilityIdentifier = "note.gallery"
        gallery.onOpen = { [weak self] index in
            guard let self else { return }
            self.present(ImageGalleryViewController(urls: self.gallery.urls, startIndex: index), animated: true)
        }
        contentStack.addArrangedSubview(gallery)

        let textStack = UIStackView()
        textStack.axis = .vertical
        textStack.alignment = .fill
        textStack.spacing = 10
        textStack.isLayoutMarginsRelativeArrangement = true
        textStack.directionalLayoutMargins = NSDirectionalEdgeInsets(top: 14, leading: 16, bottom: 0, trailing: 16)

        titleLabel.font = .systemFont(ofSize: 18, weight: .semibold)
        titleLabel.textColor = Theme.textPrimary
        titleLabel.numberOfLines = 0
        titleLabel.accessibilityIdentifier = "note.title"

        bodyLabel.numberOfLines = 0
        bodyLabel.isUserInteractionEnabled = true
        bodyLabel.accessibilityIdentifier = "note.body"
        bodyLabel.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(didTapBody(_:))))

        topicsStack.axis = .horizontal
        topicsStack.alignment = .center
        topicsStack.spacing = 8
        let topicsScroll = UIScrollView()
        topicsScroll.showsHorizontalScrollIndicator = false
        topicsStack.translatesAutoresizingMaskIntoConstraints = false
        topicsScroll.addSubview(topicsStack)
        NSLayoutConstraint.activate([
            topicsStack.topAnchor.constraint(equalTo: topicsScroll.contentLayoutGuide.topAnchor),
            topicsStack.leadingAnchor.constraint(equalTo: topicsScroll.contentLayoutGuide.leadingAnchor),
            topicsStack.trailingAnchor.constraint(equalTo: topicsScroll.contentLayoutGuide.trailingAnchor),
            topicsStack.bottomAnchor.constraint(equalTo: topicsScroll.contentLayoutGuide.bottomAnchor),
            topicsStack.heightAnchor.constraint(equalTo: topicsScroll.frameLayoutGuide.heightAnchor),
            topicsScroll.heightAnchor.constraint(equalToConstant: 28),
        ])

        metaLabel.font = .systemFont(ofSize: 12, weight: .regular)
        metaLabel.textColor = Theme.textTertiary
        metaLabel.accessibilityIdentifier = "note.meta"

        var retryConfig = UIButton.Configuration.plain()
        retryConfig.baseForegroundColor = Theme.textSecondary
        retryConfig.title = "笔记加载失败，点击重试"
        detailRetryButton.configuration = retryConfig
        detailRetryButton.isHidden = true
        detailRetryButton.addAction(UIAction { [weak self] _ in self?.loadDetail() }, for: .touchUpInside)

        let separator = UIView()
        separator.backgroundColor = Theme.hairline
        separator.heightAnchor.constraint(equalToConstant: 0.5).isActive = true

        textStack.addArrangedSubview(titleLabel)
        textStack.addArrangedSubview(bodyLabel)
        textStack.addArrangedSubview(topicsScroll)
        textStack.addArrangedSubview(metaLabel)
        textStack.addArrangedSubview(detailRetryButton)
        textStack.setCustomSpacing(14, after: metaLabel)
        textStack.addArrangedSubview(separator)
        textStack.setCustomSpacing(14, after: separator)

        commentsHeader.font = .systemFont(ofSize: 14, weight: .regular)
        commentsHeader.textColor = Theme.textSecondary
        commentsHeader.accessibilityIdentifier = "note.comments.header"
        textStack.addArrangedSubview(commentsHeader)

        commentsStack.axis = .vertical
        commentsStack.alignment = .fill
        commentsStack.accessibilityIdentifier = "note.comments"
        textStack.addArrangedSubview(commentsStack)

        var footerConfig = UIButton.Configuration.plain()
        footerConfig.baseForegroundColor = Theme.textTertiary
        commentsFooter.configuration = footerConfig
        commentsFooter.accessibilityIdentifier = "note.comments.footer"
        commentsFooter.heightAnchor.constraint(greaterThanOrEqualToConstant: 56).isActive = true
        commentsFooter.addAction(UIAction { [weak self] _ in self?.didTapCommentsFooter() }, for: .touchUpInside)
        textStack.addArrangedSubview(commentsFooter)

        contentStack.addArrangedSubview(textStack)

        NSLayoutConstraint.activate([
            scrollView.topAnchor.constraint(equalTo: view.topAnchor),
            scrollView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            scrollView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            contentStack.topAnchor.constraint(equalTo: scrollView.contentLayoutGuide.topAnchor),
            contentStack.leadingAnchor.constraint(equalTo: scrollView.contentLayoutGuide.leadingAnchor),
            contentStack.trailingAnchor.constraint(equalTo: scrollView.contentLayoutGuide.trailingAnchor),
            contentStack.bottomAnchor.constraint(equalTo: scrollView.contentLayoutGuide.bottomAnchor),
            contentStack.widthAnchor.constraint(equalTo: scrollView.frameLayoutGuide.widthAnchor),
        ])
    }

    private var postBody: MediaPostBody? { detail?.postBody }
    private var postTitle: String { postBody?.title ?? card.title }

    private var galleryRatio: Double {
        if let body = postBody, !body.images.isEmpty { return body.leadRatio }
        return Double(card.coverRatio)
    }

    /// The note's text: its text blocks in order, the site's topic markup cleaned.
    private var noteText: String {
        let lines = (postBody?.blocks ?? []).compactMap { block -> String? in
            if case .text(_, let text) = block { return text }
            return nil
        }
        return cleanNoteBody(lines.joined(separator: "\n"))
    }

    /// Fills the page from the detail, or from the card while it loads.
    private func renderNote() {
        let author = noteCard
        authorControl.configure(name: author.author, avatarURL: author.authorAvatarURL, mood: author.artworkMood)

        if let body = postBody, !body.images.isEmpty {
            gallery.configure(urls: body.images)
        } else if detail == nil, let cover = card.coverURL {
            gallery.configure(urls: [cover])
        } else {
            gallery.configure(urls: [])
        }
        gallery.isHidden = gallery.urls.isEmpty
        view.setNeedsLayout()

        let text = noteText
        let title = noteTitle(postTitle, body: text)
        titleLabel.text = title
        titleLabel.isHidden = title == nil
        renderBody(text)

        let shown = noteTopics(in: text).map(\.name)
        topicsStack.arrangedSubviews.forEach { $0.removeFromSuperview() }
        let extra = extraNoteTopics(detail?.tags ?? [], shown: shown)
        for topic in extra {
            topicsStack.addArrangedSubview(makeTopicChip(topic))
        }
        topicsStack.superview?.isHidden = extra.isEmpty

        let location = author.extra["location"]?.stringValue ?? ""
        let time = author.publishedText.isEmpty ? "" : MediaFormat.douyinCommentTime(author.publishedText)
        metaLabel.text = [time, location].filter { !$0.isEmpty }.joined(separator: " ")
        metaLabel.isHidden = metaLabel.text?.isEmpty ?? true
    }

    private func renderBody(_ text: String) {
        bodyLabel.isHidden = text.isEmpty
        guard !text.isEmpty else { return }
        let link = PlayerPalette.linkBlue
        let rich = CommentRichText.make(
            text: text,
            segments: noteSegments(text, emotes: emoteTable),
            font: .systemFont(ofSize: 15.5, weight: .regular),
            color: Theme.textPrimary,
            linkColor: link,
            onEmotesLoaded: { [weak self] in
                guard let self else { return }
                self.renderBody(self.noteText)
            }
        )
        let out = NSMutableAttributedString(attributedString: rich)
        for topic in noteTopics(in: out.string) {
            if let url = Self.searchURL(topic.name) {
                out.addAttributes([.foregroundColor: link, .commentLink: url], range: topic.range)
            }
        }
        bodyLabel.attributedText = out
    }

    private func makeTopicChip(_ topic: String) -> UIButton {
        var config = UIButton.Configuration.plain()
        config.title = "#\(topic)"
        config.baseForegroundColor = PlayerPalette.linkBlue
        config.contentInsets = NSDirectionalEdgeInsets(top: 4, leading: 0, bottom: 4, trailing: 4)
        let chip = UIButton(configuration: config)
        chip.addAction(UIAction { [weak self] _ in self?.searchTopic(topic) }, for: .touchUpInside)
        return chip
    }

    /// The deep link that opens search on `topic`.
    static func searchURL(_ topic: String) -> URL? {
        var components = URLComponents()
        components.scheme = "mydouyin"
        components.host = "search"
        components.queryItems = [URLQueryItem(name: "q", value: topic)]
        return components.url
    }

    private func searchTopic(_ topic: String) {
        if let url = Self.searchURL(topic) { router.handleIncomingURL(url) }
    }

    @objc private func didTapBody(_ tap: UITapGestureRecognizer) {
        guard let url = bodyLabel.link(at: tap.location(in: bodyLabel)) else { return }
        openLink(url)
    }

    private func openLink(_ url: URL) {
        if url.scheme == "mydouyin" {
            router.handleIncomingURL(url)
        } else {
            UIApplication.shared.open(url)
        }
    }

    /// GET /api/v1/modes/{mode}/detail; the card's cover and title stay up while it loads.
    private func loadDetail() {
        detailTask?.cancel()
        detailRetryButton.isHidden = true
        detailTask = Task { [weak self] in
            guard let self else { return }
            do {
                let loaded = try await self.store.media().detail(for: self.card)
                guard !Task.isCancelled else { return }
                self.apply(loaded)
            } catch {
                guard !Task.isCancelled else { return }
                self.detailRetryButton.isHidden = false
                ToastPresenter.show("笔记加载失败：\(PlaybackEngine.message(for: error))", in: self)
            }
        }
    }

    private func apply(_ loaded: MediaDetailData) {
        detail = loaded
        let fresh = NoteSocial(card: card, detail: loaded)
        // A tap already on its way keeps its own answer.
        if !pendingActions.contains(.like) { social.liked = fresh.liked; social.likeCount = fresh.likeCount }
        if !pendingActions.contains(.collect) { social.collected = fresh.collected; social.collectCount = fresh.collectCount }
        if !pendingActions.contains(.follow) { social.followed = fresh.followed }
        social.commentCount = max(social.commentCount, fresh.commentCount)
        if !store.usesMockData { store.setCollected(social.collected, card: card) }
        renderNote()
        refreshBars()
        refreshComments()
    }

    // MARK: - Bars

    private func buildBottomBar() {
        bottomBar.backgroundColor = Theme.canvas
        bottomBar.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(bottomBar)
        let hairline = UIView()
        hairline.backgroundColor = Theme.hairline
        hairline.translatesAutoresizingMaskIntoConstraints = false
        bottomBar.addSubview(hairline)

        var pillConfig = UIButton.Configuration.filled()
        pillConfig.baseBackgroundColor = Theme.well
        pillConfig.baseForegroundColor = Theme.textTertiary
        pillConfig.cornerStyle = .capsule
        pillConfig.image = UIImage(systemName: "pencil", withConfiguration: UIImage.SymbolConfiguration(pointSize: 13, weight: .regular))
        pillConfig.imagePadding = 6
        pillConfig.title = "说点什么…"
        pillConfig.contentInsets = NSDirectionalEdgeInsets(top: 0, leading: 14, bottom: 0, trailing: 14)
        composePill.configuration = pillConfig
        composePill.contentHorizontalAlignment = .leading
        composePill.accessibilityIdentifier = "note.compose"
        composePill.addAction(UIAction { [weak self] _ in self?.beginCompose(nil) }, for: .touchUpInside)

        likeButton.accessibilityIdentifier = "note.like"
        likeButton.addAction(UIAction { [weak self] _ in self?.toggleLike() }, for: .touchUpInside)
        collectButton.accessibilityIdentifier = "note.collect"
        collectButton.addAction(UIAction { [weak self] _ in self?.toggleCollect() }, for: .touchUpInside)
        commentButton.accessibilityIdentifier = "note.commentButton"
        commentButton.addAction(UIAction { [weak self] _ in self?.didTapCommentButton() }, for: .touchUpInside)

        let row = UIStackView(arrangedSubviews: [composePill, likeButton, collectButton, commentButton])
        row.axis = .horizontal
        row.alignment = .center
        row.spacing = 14
        row.setCustomSpacing(18, after: composePill)
        row.translatesAutoresizingMaskIntoConstraints = false
        bottomBar.addSubview(row)
        composePill.setContentHuggingPriority(.defaultLow, for: .horizontal)
        composePill.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)

        NSLayoutConstraint.activate([
            bottomBar.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            bottomBar.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            bottomBar.bottomAnchor.constraint(equalTo: view.bottomAnchor),
            scrollView.bottomAnchor.constraint(equalTo: bottomBar.topAnchor),
            hairline.topAnchor.constraint(equalTo: bottomBar.topAnchor),
            hairline.leadingAnchor.constraint(equalTo: bottomBar.leadingAnchor),
            hairline.trailingAnchor.constraint(equalTo: bottomBar.trailingAnchor),
            hairline.heightAnchor.constraint(equalToConstant: 0.5),
            row.topAnchor.constraint(equalTo: bottomBar.topAnchor, constant: 8),
            row.leadingAnchor.constraint(equalTo: bottomBar.leadingAnchor, constant: 16),
            row.trailingAnchor.constraint(equalTo: bottomBar.trailingAnchor, constant: -16),
            row.bottomAnchor.constraint(equalTo: view.safeAreaLayoutGuide.bottomAnchor, constant: -8),
            composePill.heightAnchor.constraint(equalToConstant: 36),
        ])
    }

    private func refreshBars() {
        likeButton.configure(
            symbol: social.liked ? "heart.fill" : "heart",
            tint: social.liked ? UIColor(hex: 0xFF2442) : Theme.textPrimary,
            count: social.likeCount, label: social.liked ? "取消点赞" : "点赞"
        )
        collectButton.configure(
            symbol: social.collected ? "star.fill" : "star",
            tint: social.collected ? UIColor(hex: 0xFFB800) : Theme.textPrimary,
            count: social.collectCount, label: social.collected ? "取消收藏" : "收藏"
        )
        commentButton.configure(symbol: "ellipsis.bubble", tint: Theme.textPrimary, count: commentTotal, label: "评论")

        let author = noteCard
        followButton.isHidden = author.creatorId.isEmpty && !social.followed
        var config = UIButton.Configuration.plain()
        config.cornerStyle = .capsule
        config.contentInsets = NSDirectionalEdgeInsets(top: 5, leading: 14, bottom: 5, trailing: 14)
        config.attributedTitle = AttributedString(
            social.followed ? "已关注" : "关注",
            attributes: AttributeContainer([.font: UIFont.systemFont(ofSize: 13.5, weight: .medium)])
        )
        config.background.strokeWidth = social.followed ? 0 : 1
        config.background.strokeColor = accent
        config.background.backgroundColor = social.followed ? Theme.well : .clear
        config.baseForegroundColor = social.followed ? Theme.textSecondary : accent
        followButton.configuration = config
        followButton.accessibilityLabel = social.followed ? "已关注 \(author.author)" : "关注 \(author.author)"
    }

    // MARK: - Like, collect, follow

    /// Likes at once, then shows what the core says; a refusal flips back with a toast.
    private func toggleLike() {
        guard pendingActions.insert(.like).inserted else { return }
        let was = (social.liked, social.likeCount)
        let wanted = !was.0
        social.liked = wanted
        social.likeCount = max(0, was.1 + (wanted ? 1 : -1))
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        refreshBars()
        Task { [weak self] in
            guard let self else { return }
            do {
                let answer = try await self.store.setLiked(wanted, card: self.noteCard)
                self.social.liked = answer.liked
                if answer.likeCount > 0 { self.social.likeCount = Int(clamping: answer.likeCount) }
            } catch {
                (self.social.liked, self.social.likeCount) = was
                ToastPresenter.show(PlaybackEngine.interactionFailure(error, source: self.card.source), in: self)
            }
            self.pendingActions.remove(.like)
            self.refreshBars()
        }
    }

    private func toggleCollect() {
        guard pendingActions.insert(.collect).inserted else { return }
        let was = (social.collected, social.collectCount)
        let wanted = !was.0
        social.collected = wanted
        social.collectCount = max(0, was.1 + (wanted ? 1 : -1))
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        refreshBars()
        Task { [weak self] in
            guard let self else { return }
            do {
                let count = try await self.store.setCollectedRemotely(wanted, card: self.noteCard)
                if count > 0 { self.social.collectCount = Int(clamping: count) }
            } catch {
                (self.social.collected, self.social.collectCount) = was
                ToastPresenter.show(PlaybackEngine.interactionFailure(error, source: self.card.source), in: self)
            }
            self.pendingActions.remove(.collect)
            self.refreshBars()
        }
    }

    private func toggleFollow() {
        guard pendingActions.insert(.follow).inserted else { return }
        let author = noteCard
        let wanted = !social.followed
        social.followed = wanted
        refreshBars()
        Task { [weak self] in
            guard let self else { return }
            do {
                self.social.followed = try await self.store.setFollowing(
                    wanted, source: author.source, id: author.id, authorId: author.creatorId
                )
                ToastPresenter.show(wanted ? "已关注 \(author.author)" : "已取消关注", in: self)
            } catch {
                self.social.followed = !wanted
                ToastPresenter.show(PlaybackEngine.interactionFailure(error, source: author.source), in: self)
            }
            self.pendingActions.remove(.follow)
            self.refreshBars()
        }
    }

    // MARK: - Comments

    /// GET /api/v1/modes/{mode}/comments: the first page as the page opens, the next ones as the
    /// reader nears the end.
    private func loadComments(reset: Bool) {
        guard !comments.isLoading, reset || comments.hasMore else { return }
        comments.isLoading = true
        comments.error = nil
        let cursor = reset ? "" : comments.nextCursor
        refreshCommentsChrome()
        Task { [weak self] in
            guard let self else { return }
            do {
                let page = try await self.store.media().comments(for: self.card, cursor: cursor)
                let known = Set(self.comments.items.map(\.id))
                let fresh = page.items.filter { !known.contains($0.id) }
                self.comments.items = reset ? page.items : self.comments.items + fresh
                self.comments.nextCursor = page.nextCursor
                self.comments.hasMore = page.hasMore && !page.nextCursor.isEmpty
                if page.totalCount > 0 { self.social.commentCount = page.totalCount }
                if reset { self.serverCanPost = page.canPost }
                self.comments.isLoading = false
                self.comments.loadedOnce = true
                if reset {
                    self.refreshComments()
                } else {
                    fresh.forEach { self.commentsStack.addArrangedSubview(self.makeRow($0)) }
                }
            } catch {
                self.comments.isLoading = false
                self.comments.error = PlaybackEngine.message(for: error)
            }
            self.refreshCommentsChrome()
            self.refreshBars()
        }
    }

    private func refreshComments() {
        commentsStack.arrangedSubviews.forEach { $0.removeFromSuperview() }
        comments.items.forEach { commentsStack.addArrangedSubview(makeRow($0)) }
        refreshCommentsChrome()
    }

    private func refreshCommentsChrome() {
        let total = commentTotal
        commentsHeader.text = total > 0 ? "共 \(total) 条评论" : "评论"
        let footer: String
        if let error = comments.error {
            footer = "评论加载失败，点击重试（\(error)）"
        } else if comments.isLoading {
            footer = "加载中…"
        } else if !comments.loadedOnce {
            footer = ""
        } else if comments.items.isEmpty {
            footer = "还没有评论，快来抢沙发"
        } else if comments.hasMore {
            footer = "上滑加载更多"
        } else {
            footer = "— 到底了 —"
        }
        commentsFooter.configuration?.attributedTitle = AttributedString(
            footer, attributes: AttributeContainer([.font: UIFont.systemFont(ofSize: 13, weight: .regular)])
        )
        commentsFooter.configuration?.showsActivityIndicator = comments.isLoading
    }

    private func didTapCommentsFooter() {
        if comments.error != nil {
            loadComments(reset: !comments.loadedOnce)
        } else if comments.loadedOnce, comments.items.isEmpty {
            beginCompose(nil)
        } else if comments.hasMore {
            loadComments(reset: false)
        }
    }

    /// A comment with the site's emotes drawn as pictures when the site sent plain text.
    private func withEmotes(_ text: String, _ segments: [CommentSegment]) -> [CommentSegment] {
        segments.isEmpty ? noteSegments(text, emotes: emoteTable) : segments
    }

    private func makeRow(_ item: CommentItem) -> UIView {
        var content = CommentContent(item)
        content.segments = withEmotes(item.text, item.segments)
        let ink = Theme.accentOnFillInk(for: card.source)
        let row = CommentRowView(content: content, accent: accent, accentInk: ink, canReply: true)
        row.accessibilityIdentifier = "note.comment.\(item.id)"
        let target = ReplyTarget(parentId: item.id, replyId: nil, name: item.author)
        row.onReply = { [weak self] in self?.beginCompose(target) }
        row.onTap = { [weak self] in self?.beginCompose(target) }
        row.onLike = { [weak self] in self?.toggleCommentLike(item.id, replyId: nil) }
        row.onOpenImage = { [weak self] index in
            self?.present(ImageGalleryViewController(urls: item.imageURLs, startIndex: index), animated: true)
        }
        row.onOpenLink = { [weak self] url in self?.openLink(url) }

        for reply in item.replies {
            var replyContent = CommentContent(reply)
            replyContent.segments = withEmotes(reply.text, reply.segments)
            let replyRow = CommentRowView(content: replyContent, accent: accent, accentInk: ink, avatarSize: 22, canReply: true, compact: true)
            let replyTarget = ReplyTarget(parentId: item.id, replyId: reply.id, name: reply.author)
            replyRow.onReply = { [weak self] in self?.beginCompose(replyTarget) }
            replyRow.onTap = { [weak self] in self?.beginCompose(replyTarget) }
            replyRow.onLike = { [weak self] in self?.toggleCommentLike(item.id, replyId: reply.id) }
            replyRow.onOpenImage = { [weak self] index in
                self?.present(ImageGalleryViewController(urls: reply.imageURLs, startIndex: index), animated: true)
            }
            replyRow.onOpenLink = { [weak self] url in self?.openLink(url) }
            row.footerStack.addArrangedSubview(replyRow)
        }

        let loading = comments.loadingReplies.contains(item.id)
        let more = comments.replyHasMore[item.id] ?? (item.replyCount > item.replies.count)
        if more || loading {
            let remaining = max(0, item.replyCount - item.replies.count)
            var config = UIButton.Configuration.plain()
            config.contentInsets = NSDirectionalEdgeInsets(top: 2, leading: 0, bottom: 2, trailing: 0)
            config.baseForegroundColor = PlayerPalette.linkBlue
            config.showsActivityIndicator = loading
            config.attributedTitle = AttributedString(
                loading ? "加载中…" : (item.replies.isEmpty && remaining > 0 ? "展开 \(remaining) 条回复" : "展开更多回复"),
                attributes: AttributeContainer([.font: UIFont.systemFont(ofSize: 13, weight: .medium)])
            )
            let expand = UIButton(configuration: config)
            expand.contentHorizontalAlignment = .leading
            expand.isEnabled = !loading
            expand.accessibilityIdentifier = "note.comment.\(item.id).more"
            expand.addAction(UIAction { [weak self] _ in self?.loadReplies(for: item.id) }, for: .touchUpInside)
            row.footerStack.addArrangedSubview(expand)
        }
        return row
    }

    private func reloadRow(_ commentId: String) {
        guard let item = comments.items.first(where: { $0.id == commentId }),
              let old = commentsStack.arrangedSubviews.first(where: { $0.accessibilityIdentifier == "note.comment.\(commentId)" }),
              let index = commentsStack.arrangedSubviews.firstIndex(of: old) else { return }
        old.removeFromSuperview()
        commentsStack.insertArrangedSubview(makeRow(item), at: index)
    }

    /// The next page of replies under a comment, right below it.
    private func loadReplies(for commentId: String) {
        guard !comments.loadingReplies.contains(commentId) else { return }
        comments.loadingReplies.insert(commentId)
        reloadRow(commentId)
        let cursor = comments.replyCursor[commentId] ?? ""
        Task { [weak self] in
            guard let self else { return }
            do {
                let page = try await self.store.media().commentReplies(for: self.card, parentId: commentId, cursor: cursor)
                if let index = self.comments.items.firstIndex(where: { $0.id == commentId }) {
                    let known = Set(self.comments.items[index].replies.map(\.id))
                    let fresh = page.items.map(\.asReply).filter { !known.contains($0.id) }
                    self.comments.items[index].replies.append(contentsOf: fresh)
                    let count = self.comments.items[index].replies.count
                    self.comments.items[index].replyCount = max(self.comments.items[index].replyCount, count)
                }
                self.comments.replyCursor[commentId] = page.nextCursor
                self.comments.replyHasMore[commentId] = page.hasMore && !page.nextCursor.isEmpty
            } catch {
                ToastPresenter.show(PlaybackEngine.message(for: error), in: self)
            }
            self.comments.loadingReplies.remove(commentId)
            self.reloadRow(commentId)
        }
    }

    /// A comment's heart flips at once; the site's refusal flips it back.
    private func toggleCommentLike(_ commentId: String, replyId: String?) {
        guard let index = comments.items.firstIndex(where: { $0.id == commentId }) else { return }
        let before = comments.items[index]
        let targetId: String
        let liked: Bool
        if let replyId, let r = before.replies.firstIndex(where: { $0.id == replyId }) {
            liked = !before.replies[r].liked
            comments.items[index].replies[r].liked = liked
            comments.items[index].replies[r].likeCount = max(0, before.replies[r].likeCount + (liked ? 1 : -1))
            targetId = replyId
        } else {
            liked = !before.liked
            comments.items[index].liked = liked
            comments.items[index].likeCount = max(0, before.likeCount + (liked ? 1 : -1))
            targetId = commentId
        }
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        reloadRow(commentId)
        guard let repository = store.coreRepository else { return }
        let note = card
        Task { [weak self] in
            do {
                try await repository.likeComment(on: note, episodeId: nil, commentId: targetId, like: liked)
            } catch {
                guard let self, let i = self.comments.items.firstIndex(where: { $0.id == commentId }) else { return }
                self.comments.items[i] = before
                self.reloadRow(commentId)
                ToastPresenter.show(PlaybackEngine.interactionFailure(error, source: note.source), in: self)
            }
        }
    }

    private func didTapCommentButton() {
        let inset = scrollView.adjustedContentInset
        let header = commentsHeader.convert(commentsHeader.bounds, to: scrollView).minY - 8
        let maxOffset = max(-inset.top, scrollView.contentSize.height - scrollView.bounds.height + inset.bottom)
        let target = min(header - inset.top, maxOffset)
        if scrollView.contentOffset.y >= target - 24 {
            beginCompose(nil)
        } else {
            scrollView.setContentOffset(CGPoint(x: 0, y: target), animated: true)
        }
    }

    // MARK: - Composer

    private func buildComposer() {
        composerScrim.backgroundColor = UIColor(white: 0, alpha: 0.25)
        composerScrim.isHidden = true
        composerScrim.translatesAutoresizingMaskIntoConstraints = false
        composerScrim.addAction(UIAction { [weak self] _ in self?.endCompose() }, for: .touchUpInside)
        view.addSubview(composerScrim)

        composerBar.backgroundColor = Theme.canvas
        composerBar.isHidden = true
        composerBar.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(composerBar)

        inputField.backgroundColor = Theme.well
        inputField.layer.cornerRadius = 18
        inputField.font = .systemFont(ofSize: 15)
        inputField.textColor = Theme.textPrimary
        inputField.returnKeyType = .send
        inputField.delegate = self
        inputField.accessibilityIdentifier = "note.input"
        inputField.leftView = UIView(frame: CGRect(x: 0, y: 0, width: 14, height: 1))
        inputField.leftViewMode = .always
        inputField.addAction(UIAction { [weak self] _ in self?.refreshSendButton() }, for: .editingChanged)

        var emoteConfig = UIButton.Configuration.plain()
        emoteConfig.baseForegroundColor = Theme.textSecondary
        emoteButton.configuration = emoteConfig
        emoteButton.accessibilityLabel = "表情"
        emoteButton.addAction(UIAction { [weak self] _ in self?.toggleEmotes() }, for: .touchUpInside)

        var sendConfig = UIButton.Configuration.filled()
        sendConfig.cornerStyle = .capsule
        sendConfig.baseBackgroundColor = UIColor(hex: 0xFF2442)
        sendConfig.baseForegroundColor = .white
        sendConfig.title = "发送"
        sendButton.configuration = sendConfig
        sendButton.accessibilityIdentifier = "note.send"
        sendButton.addAction(UIAction { [weak self] _ in self?.postComment() }, for: .touchUpInside)

        let row = UIStackView(arrangedSubviews: [inputField, emoteButton, sendButton])
        row.axis = .horizontal
        row.alignment = .center
        row.spacing = 8
        row.translatesAutoresizingMaskIntoConstraints = false
        composerBar.addSubview(row)
        sendButton.setContentHuggingPriority(.required, for: .horizontal)
        emoteButton.setContentHuggingPriority(.required, for: .horizontal)

        NSLayoutConstraint.activate([
            composerScrim.topAnchor.constraint(equalTo: view.topAnchor),
            composerScrim.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            composerScrim.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            composerScrim.bottomAnchor.constraint(equalTo: composerBar.topAnchor),
            composerBar.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            composerBar.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            composerBar.bottomAnchor.constraint(equalTo: view.keyboardLayoutGuide.topAnchor),
            row.topAnchor.constraint(equalTo: composerBar.topAnchor, constant: 8),
            row.bottomAnchor.constraint(equalTo: composerBar.bottomAnchor, constant: -8),
            row.leadingAnchor.constraint(equalTo: composerBar.leadingAnchor, constant: 12),
            row.trailingAnchor.constraint(equalTo: composerBar.trailingAnchor, constant: -12),
            inputField.heightAnchor.constraint(equalToConstant: 36),
        ])
        refreshSendButton()
        refreshEmoteButton()
    }

    /// Opens the comment field on the note, or on `target` to reply there.
    private func beginCompose(_ target: ReplyTarget?) {
        guard canCompose else {
            ToastPresenter.show("\(card.source.label)暂不支持发表评论", in: self)
            return
        }
        replyTarget = target
        inputField.placeholder = target.map { "回复 @\($0.name)" } ?? "说点什么…"
        composerScrim.isHidden = false
        composerBar.isHidden = false
        inputField.becomeFirstResponder()
        refreshSendButton()
    }

    private func endCompose() {
        inputField.inputView = nil
        inputField.resignFirstResponder()
        composerScrim.isHidden = true
        composerBar.isHidden = true
        refreshEmoteButton()
    }

    private var draft: String { (inputField.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines) }

    private func refreshSendButton() {
        sendButton.isEnabled = !draft.isEmpty && !isPosting
        sendButton.configuration?.title = isPosting ? "发送中" : "发送"
    }

    private func refreshEmoteButton() {
        emoteButton.isHidden = emotePackages.isEmpty
        emoteButton.configuration?.image = UIImage(
            systemName: inputField.inputView == nil ? "face.smiling" : "keyboard",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 20, weight: .regular)
        )
    }

    private func loadEmotes() {
        Task { [weak self] in
            guard let self else { return }
            let packages = await EmotePanelCache.packages(for: self.card, store: self.store)
            guard !packages.isEmpty else { return }
            self.emotePackages = packages
            self.emoteTable = noteEmoteTable(packages)
            self.refreshEmoteButton()
            self.renderBody(self.noteText)
            self.refreshComments()
        }
    }

    private func toggleEmotes() {
        guard !emotePackages.isEmpty else { return }
        inputField.toggleEmoteKeyboard(EmoteKeyboardView(
            packages: emotePackages,
            onInsert: { [weak self] text in self?.inputField.insertEmote(text) },
            onDelete: { [weak self] in self?.inputField.deleteEmoteBackward() }
        ))
        refreshEmoteButton()
    }

    /// POST /api/v1/modes/{mode}/comments; the posted comment goes in at once.
    private func postComment() {
        let text = draft
        guard !text.isEmpty, !isPosting else { return }
        let target = replyTarget
        isPosting = true
        refreshSendButton()
        Task { [weak self] in
            guard let self else { return }
            do {
                let posted = try await self.store.media().postComment(
                    on: self.card, episodeId: nil, text: text, replyId: target?.parentId, replyToReplyId: target?.replyId
                )
                self.inputField.text = ""
                self.replyTarget = nil
                self.insertPosted(posted, under: target)
                self.endCompose()
                UIImpactFeedbackGenerator(style: .light).impactOccurred()
                ToastPresenter.show("评论已发布", in: self)
            } catch {
                ToastPresenter.show(PlaybackEngine.interactionFailure(error, source: self.card.source), in: self)
            }
            self.isPosting = false
            self.refreshSendButton()
        }
    }

    private func insertPosted(_ posted: CommentItem, under target: ReplyTarget?) {
        if let target, let index = comments.items.firstIndex(where: { $0.id == target.parentId }) {
            var reply = posted.asReply
            if reply.replyTo.isEmpty, target.replyId != nil { reply.replyTo = target.name }
            if reply.timeText.isEmpty { reply = CommentReplyItem(
                id: reply.id, author: reply.author, text: reply.text, timeText: "刚刚", avatarURL: reply.avatarURL,
                avatarMood: reply.avatarMood, replyTo: reply.replyTo, location: reply.location, imageURLs: reply.imageURLs,
                segments: reply.segments
            ) }
            comments.items[index].replies.append(reply)
            comments.items[index].replyCount += 1
            reloadRow(target.parentId)
            return
        }
        comments.items.insert(posted, at: 0)
        comments.loadedOnce = true
        social.commentCount = max(social.commentCount + 1, comments.items.count)
        commentsStack.insertArrangedSubview(makeRow(posted), at: 0)
        refreshCommentsChrome()
        refreshBars()
    }
}

// MARK: - Delegates

extension PhotoNoteViewController: UIScrollViewDelegate, UITextFieldDelegate, UIGestureRecognizerDelegate {
    func scrollViewDidScroll(_ scrollView: UIScrollView) {
        guard scrollView === self.scrollView, comments.hasMore, !comments.isLoading, comments.error == nil else { return }
        if scrollView.contentOffset.y + scrollView.bounds.height > scrollView.contentSize.height - 480 {
            loadComments(reset: false)
        }
    }

    func textFieldShouldReturn(_ textField: UITextField) -> Bool {
        postComment()
        return false
    }

    func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        guard let nav = navigationController, gestureRecognizer === nav.interactivePopGestureRecognizer else { return true }
        return nav.viewControllers.count > 1 && nav.topViewController === self && nav.transitionCoordinator == nil
    }
}

// MARK: - Pieces

/// The note's pictures side by side at full width: swipe between them, `1/N` and dots say
/// which, a tap opens the zoomable viewer there.
@MainActor
private final class NoteGalleryView: UIStackView, UICollectionViewDataSource, UICollectionViewDelegateFlowLayout {
    var onOpen: ((Int) -> Void)?
    private(set) var urls: [URL] = []
    private let collectionView: UICollectionView
    private let pager = UIView()
    private let counter = UILabel()
    private let pageControl = UIPageControl()
    private var imageHeight: NSLayoutConstraint!
    private var laidOutSize: CGSize = .zero

    init() {
        let layout = UICollectionViewFlowLayout()
        layout.scrollDirection = .horizontal
        layout.minimumLineSpacing = 0
        layout.minimumInteritemSpacing = 0
        collectionView = UICollectionView(frame: .zero, collectionViewLayout: layout)
        super.init(frame: .zero)
        axis = .vertical
        alignment = .fill
        spacing = 8

        collectionView.isPagingEnabled = true
        collectionView.showsHorizontalScrollIndicator = false
        collectionView.backgroundColor = Theme.well
        collectionView.dataSource = self
        collectionView.delegate = self
        collectionView.register(NotePictureCell.self, forCellWithReuseIdentifier: "picture")
        collectionView.translatesAutoresizingMaskIntoConstraints = false
        pager.addSubview(collectionView)

        counter.font = .monospacedDigitSystemFont(ofSize: 12, weight: .medium)
        counter.textColor = .white
        counter.backgroundColor = UIColor(white: 0, alpha: 0.45)
        counter.textAlignment = .center
        counter.layer.cornerRadius = 11
        counter.clipsToBounds = true
        counter.accessibilityIdentifier = "note.gallery.counter"
        counter.translatesAutoresizingMaskIntoConstraints = false
        pager.addSubview(counter)

        pageControl.currentPageIndicatorTintColor = UIColor(hex: 0xFF2442)
        pageControl.pageIndicatorTintColor = Theme.hairlineStrong
        pageControl.hidesForSinglePage = true
        pageControl.isUserInteractionEnabled = false
        pageControl.accessibilityIdentifier = "note.gallery.dots"

        imageHeight = pager.heightAnchor.constraint(equalToConstant: 300)
        NSLayoutConstraint.activate([
            imageHeight,
            collectionView.topAnchor.constraint(equalTo: pager.topAnchor),
            collectionView.leadingAnchor.constraint(equalTo: pager.leadingAnchor),
            collectionView.trailingAnchor.constraint(equalTo: pager.trailingAnchor),
            collectionView.bottomAnchor.constraint(equalTo: pager.bottomAnchor),
            counter.topAnchor.constraint(equalTo: pager.topAnchor, constant: 12),
            counter.trailingAnchor.constraint(equalTo: pager.trailingAnchor, constant: -12),
            counter.heightAnchor.constraint(equalToConstant: 22),
            counter.widthAnchor.constraint(greaterThanOrEqualToConstant: 40),
            pageControl.heightAnchor.constraint(equalToConstant: 14),
        ])
        addArrangedSubview(pager)
        addArrangedSubview(pageControl)
    }

    required init(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(urls: [URL]) {
        guard urls != self.urls else { return }
        self.urls = urls
        collectionView.reloadData()
        collectionView.setContentOffset(.zero, animated: false)
        pageControl.numberOfPages = urls.count
        pageControl.isHidden = urls.count < 2
        counter.isHidden = urls.count < 2
        show(page: 0)
    }

    func setImageHeight(_ height: CGFloat) {
        guard abs(imageHeight.constant - height) > 0.5 else { return }
        imageHeight.constant = height
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        if collectionView.bounds.size != laidOutSize {
            laidOutSize = collectionView.bounds.size
            collectionView.collectionViewLayout.invalidateLayout()
        }
    }

    private func show(page: Int) {
        pageControl.currentPage = page
        counter.text = urls.isEmpty ? "" : "\(page + 1)/\(urls.count)"
    }

    func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int { urls.count }

    func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell {
        let cell = collectionView.dequeueReusableCell(withReuseIdentifier: "picture", for: indexPath)
        (cell as? NotePictureCell)?.configure(urls[indexPath.item], label: "图片 \(indexPath.item + 1)/\(urls.count)")
        return cell
    }

    func collectionView(_ collectionView: UICollectionView, layout: UICollectionViewLayout, sizeForItemAt indexPath: IndexPath) -> CGSize {
        collectionView.bounds.size.width > 0 ? collectionView.bounds.size : CGSize(width: 1, height: 1)
    }

    func collectionView(_ collectionView: UICollectionView, didSelectItemAt indexPath: IndexPath) {
        onOpen?(indexPath.item)
    }

    func scrollViewDidScroll(_ scrollView: UIScrollView) {
        let width = max(scrollView.bounds.width, 1)
        show(page: min(max(Int((scrollView.contentOffset.x / width).rounded()), 0), max(urls.count - 1, 0)))
    }
}

/// One picture of the strip, whole (never cropped) on the strip's soft backing.
private final class NotePictureCell: UICollectionViewCell {
    private let imageView = UIImageView()
    private let loader = RemoteImageLoader()

    override init(frame: CGRect) {
        super.init(frame: frame)
        isAccessibilityElement = true
        accessibilityTraits = [.image, .button]
        imageView.contentMode = .scaleAspectFit
        imageView.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(imageView)
        NSLayoutConstraint.activate([
            imageView.topAnchor.constraint(equalTo: contentView.topAnchor),
            imageView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            imageView.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            imageView.bottomAnchor.constraint(equalTo: contentView.bottomAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(_ url: URL, label: String) {
        accessibilityLabel = label
        loader.load(url) { [weak self] image, _ in self?.imageView.image = image }
    }
}

/// The note's author in the top bar: round 30pt avatar and name; a tap opens their page.
private final class NoteAuthorControl: UIControl {
    private let avatar = AvatarBadgeView()
    private let nameLabel = UILabel()

    override init(frame: CGRect) {
        super.init(frame: frame)
        avatar.isUserInteractionEnabled = false
        avatar.translatesAutoresizingMaskIntoConstraints = false
        addSubview(avatar)
        nameLabel.font = .systemFont(ofSize: 15, weight: .medium)
        nameLabel.textColor = Theme.textPrimary
        nameLabel.lineBreakMode = .byTruncatingTail
        nameLabel.translatesAutoresizingMaskIntoConstraints = false
        addSubview(nameLabel)
        NSLayoutConstraint.activate([
            avatar.leadingAnchor.constraint(equalTo: leadingAnchor),
            avatar.centerYAnchor.constraint(equalTo: centerYAnchor),
            avatar.widthAnchor.constraint(equalToConstant: 30),
            avatar.heightAnchor.constraint(equalToConstant: 30),
            nameLabel.leadingAnchor.constraint(equalTo: avatar.trailingAnchor, constant: 8),
            nameLabel.trailingAnchor.constraint(equalTo: trailingAnchor),
            nameLabel.centerYAnchor.constraint(equalTo: centerYAnchor),
            nameLabel.widthAnchor.constraint(lessThanOrEqualToConstant: 150),
            heightAnchor.constraint(equalToConstant: 36),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(name: String, avatarURL: URL?, mood: ArtworkMood) {
        avatar.configure(name: name, mood: mood, fontSize: 12, avatarURL: avatarURL)
        nameLabel.text = name
        accessibilityLabel = "\(name) 的主页"
        isHidden = name.isEmpty
        invalidateIntrinsicContentSize()
    }
}

/// An icon over-and-beside its count in the bottom bar (♡ 1.2万).
private final class NoteActionButton: UIButton {
    func configure(symbol: String, tint: UIColor, count: Int, label: String) {
        let countText = NoteSocial.countText(count)
        var config = UIButton.Configuration.plain()
        config.image = UIImage(systemName: symbol, withConfiguration: UIImage.SymbolConfiguration(pointSize: 20, weight: .regular))
        config.baseForegroundColor = tint
        config.imagePadding = 4
        config.contentInsets = NSDirectionalEdgeInsets(top: 4, leading: 0, bottom: 4, trailing: 0)
        config.attributedTitle = AttributedString(countText, attributes: AttributeContainer([
            .font: Theme.Font.tabularMeta(size: 13, weight: .medium), .foregroundColor: Theme.textPrimary,
        ]))
        configuration = config
        accessibilityLabel = label
        accessibilityValue = countText.isEmpty ? "0" : countText
    }
}
