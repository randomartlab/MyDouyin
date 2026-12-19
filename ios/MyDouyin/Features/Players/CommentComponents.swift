import UIKit

// MARK: - Content

/// What a comment row draws: a top-level comment, or a reply in its thread.
struct CommentContent {
    let id: String
    let author: String
    var avatarURL: URL?
    var avatarMood: ArtworkMood
    var level = 0
    var isVIP = false
    var isAuthor = false
    var isPinned = false
    var timeText = ""
    var location = ""
    /// Whom a reply answers; drawn as 「回复 @name :」 before the text.
    var replyTo = ""
    let text: String
    var segments: [CommentSegment] = []
    var imageURLs: [URL] = []
    var likeCount = 0
    var liked = false

    init(_ item: CommentItem) {
        id = item.id
        author = item.author
        avatarURL = item.avatarURL
        avatarMood = item.avatarMood
        level = item.level
        isVIP = item.isVIP
        isAuthor = item.isAuthor
        isPinned = item.isPinned
        timeText = item.timeText
        location = item.location
        replyTo = item.replyTo
        text = item.text
        segments = item.segments
        imageURLs = item.imageURLs
        likeCount = item.likeCount
        liked = item.liked
    }

    init(_ reply: CommentReplyItem) {
        id = reply.id
        author = reply.author
        avatarURL = reply.avatarURL
        avatarMood = reply.avatarMood
        timeText = reply.timeText
        location = reply.location
        replyTo = reply.replyTo
        text = reply.text
        segments = reply.segments
        imageURLs = reply.imageURLs
        likeCount = reply.likeCount
        liked = reply.liked
    }
}

extension CommentItem {
    /// The preview a thread keeps of one of its replies.
    var asReply: CommentReplyItem {
        CommentReplyItem(
            id: id, author: author, text: text, timeText: timeText,
            avatarURL: avatarURL, avatarMood: avatarMood, replyTo: replyTo, location: location,
            likeCount: likeCount, liked: liked, imageURLs: imageURLs, segments: segments
        )
    }
}

// MARK: - Rich text

extension NSAttributedString.Key {
    /// The address a link run opens.
    static let commentLink = NSAttributedString.Key("MyDouyin.commentLink")
}

/// Turns a comment's segments into text: emotes as inline pictures, mentions and links in the link color.
@MainActor
enum CommentRichText {
    static func make(
        text: String,
        segments: [CommentSegment],
        replyTo: String = "",
        font: UIFont,
        color: UIColor,
        linkColor: UIColor,
        onEmotesLoaded: @escaping @MainActor () -> Void
    ) -> NSAttributedString {
        let paragraph = NSMutableParagraphStyle()
        paragraph.lineSpacing = 4
        let base: [NSAttributedString.Key: Any] = [.font: font, .foregroundColor: color, .paragraphStyle: paragraph]
        var link = base
        link[.foregroundColor] = linkColor

        let out = NSMutableAttributedString()
        if !replyTo.isEmpty {
            out.append(NSAttributedString(string: "回复 ", attributes: base))
            out.append(NSAttributedString(string: "@\(replyTo)", attributes: link))
            out.append(NSAttributedString(string: " : ", attributes: base))
        }

        let runs = segments.isEmpty ? [CommentSegment(kind: .text, text: text)] : segments
        let regularSide = ceil(font.lineHeight * 1.3)
        let largeSide = max(ceil(font.lineHeight * 2.2), 40)
        var missing = Set<URL>()
        for run in runs {
            switch run.kind {
            case .text:
                out.append(NSAttributedString(string: run.text, attributes: base))
            case .mention:
                out.append(NSAttributedString(string: run.text, attributes: link))
            case .emote:
                guard let url = run.url, !EmoteImages.isTemporarilyFailed(url) else {
                    out.append(NSAttributedString(string: run.text, attributes: base))
                    continue
                }
                let isLarge = run.size >= 2 || (run.size == 0 && run.text.contains("_"))
                let emoteSide = isLarge ? largeSide : regularSide
                let attachment = NSTextAttachment()
                if let image = ImagePipeline.shared.cachedImage(for: url) {
                    attachment.image = image.images?.first ?? image
                } else {
                    attachment.image = UIImage()
                    missing.insert(url)
                }
                let yOffset = isLarge ? -6.0 : (font.capHeight - emoteSide) / 2
                attachment.bounds = CGRect(x: 0, y: yOffset, width: emoteSide, height: emoteSide)
                let piece = NSMutableAttributedString(attachment: attachment)
                piece.addAttributes(base, range: NSRange(location: 0, length: piece.length))
                out.append(piece)
            case .url:
                var attrs = link
                if let url = run.url { attrs[.commentLink] = url }
                out.append(symbol("link", font: font, color: linkColor, attributes: attrs))
                out.append(NSAttributedString(string: run.text, attributes: attrs))
            case .search:
                out.append(NSAttributedString(string: run.text, attributes: link))
                out.append(symbol("magnifyingglass", font: font, color: linkColor, attributes: link))
            }
        }
        if !missing.isEmpty {
            EmoteImages.whenLoaded(missing, onEmotesLoaded)
        }
        return out
    }

    private static func symbol(_ name: String, font: UIFont, color: UIColor, attributes: [NSAttributedString.Key: Any]) -> NSAttributedString {
        let config = UIImage.SymbolConfiguration(font: font.withSize(font.pointSize * 0.8))
        guard let image = UIImage(systemName: name, withConfiguration: config)?.withTintColor(color, renderingMode: .alwaysOriginal) else {
            return NSAttributedString()
        }
        let piece = NSMutableAttributedString(attachment: NSTextAttachment(image: image))
        piece.addAttributes(attributes, range: NSRange(location: 0, length: piece.length))
        return piece
    }
}

/// Emote pictures in flight: every label waiting on one hears when it lands; transient failures
/// back off briefly (15s) instead of blacklisting an emote permanently.
@MainActor
enum EmoteImages {
    private static var failedUntil: [URL: TimeInterval] = [:]
    private static var waiting: [URL: [@MainActor () -> Void]] = [:]

    static func isTemporarilyFailed(_ url: URL) -> Bool {
        guard let until = failedUntil[url] else { return false }
        if CACurrentMediaTime() < until { return true }
        failedUntil.removeValue(forKey: url)
        return false
    }

    static func whenLoaded(_ urls: Set<URL>, _ done: @escaping @MainActor () -> Void) {
        var remaining = urls.count
        let landed: @MainActor () -> Void = {
            remaining -= 1
            if remaining == 0 { done() }
        }
        for url in urls {
            if waiting[url] != nil {
                waiting[url]?.append(landed)
                continue
            }
            waiting[url] = [landed]
            Task { @MainActor in
                if (try? await ImagePipeline.shared.image(for: url)) == nil {
                    failedUntil[url] = CACurrentMediaTime() + 15
                } else {
                    failedUntil.removeValue(forKey: url)
                }
                for callback in waiting.removeValue(forKey: url) ?? [] { callback() }
            }
        }
    }
}

/// A label that tells which link run a point falls on.
@MainActor
final class CommentBodyLabel: UILabel {
    func link(at point: CGPoint) -> URL? {
        guard let attributed = attributedText, attributed.length > 0 else { return nil }
        let storage = NSTextStorage(attributedString: attributed)
        let layout = NSLayoutManager()
        storage.addLayoutManager(layout)
        let container = NSTextContainer(size: bounds.size)
        container.lineFragmentPadding = 0
        container.maximumNumberOfLines = numberOfLines
        container.lineBreakMode = lineBreakMode
        layout.addTextContainer(container)
        let index = layout.characterIndex(for: point, in: container, fractionOfDistanceBetweenInsertionPoints: nil)
        guard index < attributed.length else { return nil }
        let glyphs = layout.glyphRange(forCharacterRange: NSRange(location: index, length: 1), actualCharacterRange: nil)
        guard layout.boundingRect(forGlyphRange: glyphs, in: container).insetBy(dx: -4, dy: -4).contains(point) else { return nil }
        return attributed.attribute(.commentLink, at: index, effectiveRange: nil) as? URL
    }
}

// MARK: - Row

/// Sleek Douyin-style heart like button with forgiving touch hit target.
@MainActor
private final class CommentHeartButton: UIButton {
    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
        bounds.insetBy(dx: -10, dy: -10).contains(point)
    }
}

/// Sleek Douyin-style text "回复" action button with forgiving touch hit target.
@MainActor
private final class CommentTextActionButton: UIButton {
    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
        bounds.insetBy(dx: -6, dy: -10).contains(point)
    }
}

/// Unified Douyin-style threaded comment row used across Bilibili, YouTube, VOD, and all long players:
/// circular avatar, author header (or `author ▶ replyTo` for nested replies), rich text with emotes/links,
/// rounded image/sticker strip, single-line `time · location   回复     ♡ count` row, and flat indented footer.
@MainActor
final class CommentRowView: UIView, UIGestureRecognizerDelegate {
    var onReply: (() -> Void)?
    var onLike: (() -> Void)?
    var onOpenImage: ((Int) -> Void)?
    var onOpenLink: ((URL) -> Void)?
    /// A tap on the comment itself, off its links and buttons.
    var onTap: (() -> Void)?
    /// Flat indented inline replies & expand/collapse controls under the meta row.
    let footerStack = UIStackView()

    private let content: CommentContent
    private let accent: UIColor
    private let accentInk: UIColor
    private let compact: Bool
    private let bodyLabel = CommentBodyLabel()
    private let likeButton = CommentHeartButton(type: .custom)
    private var imageLoaders: [RemoteImageLoader] = []

    init(content: CommentContent, accent: UIColor, accentInk: UIColor, avatarSize: CGFloat = 36, canReply: Bool, compact: Bool = false) {
        self.content = content
        self.accent = accent
        self.accentInk = accentInk
        self.compact = compact
        super.init(frame: .zero)
        build(avatarSize: avatarSize, canReply: canReply)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func setLiked(_ liked: Bool, count: Int) {
        let iconSize: CGFloat = compact ? 12 : 13
        let activeRed = UIColor(hex: 0xFE2C55)
        let ink = liked ? activeRed : Theme.textTertiary.resolvedColor(with: traitCollection)
        let attr = NSMutableAttributedString()
        if let heart = UIImage(
            systemName: liked ? "heart.fill" : "heart",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: iconSize, weight: .regular, scale: .small)
        )?.withTintColor(ink, renderingMode: .alwaysOriginal) {
            let attach = NSTextAttachment()
            attach.image = heart
            attach.bounds = CGRect(x: 0, y: -2, width: iconSize + 0.5, height: iconSize)
            attr.append(NSAttributedString(attachment: attach))
        }
        if count > 0 {
            attr.append(NSAttributedString(
                string: " \(MediaFormat.compactCount(count))",
                attributes: [
                    .font: Theme.Font.tabularMeta(size: 12, weight: .regular),
                    .foregroundColor: liked ? activeRed : Theme.textSecondary.resolvedColor(with: traitCollection),
                ]
            ))
        }
        likeButton.setAttributedTitle(attr, for: .normal)
        likeButton.accessibilityLabel = liked ? "取消点赞" : "点赞"
        likeButton.accessibilityValue = "\(count)"
    }

    private func build(avatarSize: CGFloat, canReply: Bool) {
        let avatar = AvatarBadgeView()
        avatar.configure(
            name: content.author,
            mood: content.avatarMood,
            fontSize: compact ? 10 : 14,
            avatarURL: content.avatarURL
        )
        avatar.translatesAutoresizingMaskIntoConstraints = false
        addSubview(avatar)

        let column = UIStackView()
        column.axis = .vertical
        column.alignment = .fill
        column.spacing = compact ? 4 : 6
        column.translatesAutoresizingMaskIntoConstraints = false
        addSubview(column)

        let header = makeHeader()
        column.addArrangedSubview(header)
        column.setCustomSpacing(compact ? 3 : 3.5, after: header)

        if !content.text.isEmpty || !content.segments.isEmpty {
            bodyLabel.numberOfLines = 0
            renderBody()
            column.addArrangedSubview(bodyLabel)
        }

        if !content.imageURLs.isEmpty {
            column.addArrangedSubview(makePictures())
        }

        let metaActionRow = makeMetaActionRow(canReply: canReply)
        column.addArrangedSubview(metaActionRow)
        column.setCustomSpacing(compact ? 6 : 10, after: metaActionRow)

        footerStack.axis = .vertical
        footerStack.spacing = 10
        column.addArrangedSubview(footerStack)

        NSLayoutConstraint.activate([
            avatar.topAnchor.constraint(equalTo: topAnchor, constant: compact ? 1 : 14),
            avatar.leadingAnchor.constraint(equalTo: leadingAnchor),
            avatar.widthAnchor.constraint(equalToConstant: avatarSize),
            avatar.heightAnchor.constraint(equalToConstant: avatarSize),

            column.topAnchor.constraint(equalTo: topAnchor, constant: compact ? 0 : 12),
            column.leadingAnchor.constraint(equalTo: avatar.trailingAnchor, constant: compact ? 8 : 10),
            column.trailingAnchor.constraint(equalTo: trailingAnchor),
            column.bottomAnchor.constraint(equalTo: bottomAnchor, constant: compact ? 0 : -12),
        ])

        let tap = UITapGestureRecognizer(target: self, action: #selector(handleTap(_:)))
        tap.delegate = self
        addGestureRecognizer(tap)
        bodyLabel.isUserInteractionEnabled = true
        bodyLabel.addInteraction(UIContextMenuInteraction(delegate: self))
    }

    private func renderBody() {
        bodyLabel.attributedText = CommentRichText.make(
            text: content.text,
            segments: content.segments,
            replyTo: "",
            font: .systemFont(ofSize: compact ? 14.5 : 15, weight: .regular),
            color: Theme.textPrimary.resolvedColor(with: traitCollection),
            linkColor: PlayerPalette.linkBlue.resolvedColor(with: traitCollection),
            onEmotesLoaded: { [weak self] in
                guard let self else { return }
                self.renderBody()
                self.bodyLabel.invalidateIntrinsicContentSize()
                self.setNeedsLayout()
            }
        )
    }

    private func makeHeader() -> UIView {
        if compact {
            let nameLabel = UILabel()
            let nameInk = Theme.textSecondary.resolvedColor(with: traitCollection)
            let nameAttr = NSMutableAttributedString(
                string: content.author,
                attributes: [
                    .font: UIFont.systemFont(ofSize: 12.5, weight: .medium),
                    .foregroundColor: nameInk,
                ]
            )
            if !content.replyTo.isEmpty {
                let triInk = Theme.textTertiary.resolvedColor(with: traitCollection)
                if let tri = UIImage(
                    systemName: "play.fill",
                    withConfiguration: UIImage.SymbolConfiguration(pointSize: 7.5, weight: .bold)
                )?.withTintColor(triInk, renderingMode: .alwaysOriginal) {
                    let attach = NSTextAttachment()
                    attach.image = tri
                    attach.bounds = CGRect(x: 0, y: 0.5, width: 7, height: 7.5)
                    nameAttr.append(NSAttributedString(string: "  "))
                    nameAttr.append(NSAttributedString(attachment: attach))
                    nameAttr.append(NSAttributedString(string: "  "))
                } else {
                    nameAttr.append(NSAttributedString(string: " ▶ ", attributes: [.foregroundColor: triInk]))
                }
                nameAttr.append(NSAttributedString(
                    string: content.replyTo,
                    attributes: [
                        .font: UIFont.systemFont(ofSize: 12.5, weight: .medium),
                        .foregroundColor: nameInk,
                    ]
                ))
            }
            nameLabel.attributedText = nameAttr
            nameLabel.numberOfLines = 1
            return nameLabel
        }

        let authorRow = UIStackView()
        authorRow.axis = .horizontal
        authorRow.alignment = .center
        authorRow.spacing = 6

        let name = UILabel()
        name.text = content.author
        name.font = .systemFont(ofSize: 13, weight: .medium)
        name.textColor = Theme.textSecondary
        name.lineBreakMode = .byTruncatingTail
        name.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        authorRow.addArrangedSubview(name)

        if content.isAuthor {
            let badge = PillBadgeView()
            badge.configure(text: "作者", fill: UIColor(hex: 0xFE2C55), ink: .white)
            authorRow.addArrangedSubview(badge)
        } else if content.isPinned {
            let badge = PillBadgeView()
            badge.configure(text: "置顶", fill: accent.withAlphaComponent(0.14), ink: accent)
            authorRow.addArrangedSubview(badge)
        }
        authorRow.addArrangedSubview(UIView())
        return authorRow
    }

    private func makeMetaActionRow(canReply: Bool) -> UIView {
        let row = UIView()
        row.translatesAutoresizingMaskIntoConstraints = false

        let metaLabel = UILabel()
        let timeStr = MediaFormat.douyinCommentTime(content.timeText)
        let metaText = [timeStr, content.location].filter { !$0.isEmpty }.joined(separator: " · ")
        metaLabel.text = metaText
        metaLabel.font = .systemFont(ofSize: 12, weight: .regular)
        metaLabel.textColor = Theme.textTertiary
        metaLabel.translatesAutoresizingMaskIntoConstraints = false

        let replyButton = CommentTextActionButton(type: .custom)
        replyButton.setTitle("回复", for: .normal)
        replyButton.titleLabel?.font = .systemFont(ofSize: 12, weight: .medium)
        replyButton.setTitleColor(Theme.textSecondary, for: .normal)
        replyButton.contentEdgeInsets = UIEdgeInsets(top: 2, left: 6, bottom: 2, right: 6)
        replyButton.isHidden = !canReply
        replyButton.accessibilityLabel = "回复 \(content.author)"
        replyButton.translatesAutoresizingMaskIntoConstraints = false
        replyButton.addAction(UIAction { [weak self] _ in self?.onReply?() }, for: .touchUpInside)

        likeButton.contentEdgeInsets = UIEdgeInsets(top: 2, left: 6, bottom: 2, right: 0)
        likeButton.translatesAutoresizingMaskIntoConstraints = false
        setLiked(content.liked, count: content.likeCount)
        likeButton.addAction(UIAction { [weak self] _ in self?.onLike?() }, for: .touchUpInside)

        row.addSubview(metaLabel)
        row.addSubview(replyButton)
        row.addSubview(likeButton)

        let replyLeading: NSLayoutConstraint
        if metaText.isEmpty {
            replyLeading = replyButton.leadingAnchor.constraint(equalTo: row.leadingAnchor, constant: -6)
        } else {
            replyLeading = replyButton.leadingAnchor.constraint(equalTo: metaLabel.trailingAnchor, constant: 6)
        }

        NSLayoutConstraint.activate([
            row.heightAnchor.constraint(greaterThanOrEqualToConstant: compact ? 22 : 24),
            metaLabel.leadingAnchor.constraint(equalTo: row.leadingAnchor),
            metaLabel.centerYAnchor.constraint(equalTo: row.centerYAnchor),
            replyLeading,
            replyButton.centerYAnchor.constraint(equalTo: row.centerYAnchor),
            replyButton.trailingAnchor.constraint(lessThanOrEqualTo: likeButton.leadingAnchor, constant: -8),
            likeButton.trailingAnchor.constraint(equalTo: row.trailingAnchor),
            likeButton.centerYAnchor.constraint(equalTo: row.centerYAnchor),
            likeButton.topAnchor.constraint(greaterThanOrEqualTo: row.topAnchor),
            likeButton.bottomAnchor.constraint(lessThanOrEqualTo: row.bottomAnchor),
        ])
        return row
    }

    /// Rounded horizontal thumbnail strip matching Douyin's clean photo/sticker layout.
    private func makePictures() -> UIView {
        let urls = content.imageURLs
        let side: CGFloat = compact ? 72 : 84
        let grid = UIStackView()
        grid.axis = .vertical
        grid.spacing = 6
        grid.alignment = .leading
        let shown = Array(urls.prefix(9))
        for rowStart in stride(from: 0, to: shown.count, by: 3) {
            let row = UIStackView()
            row.axis = .horizontal
            row.spacing = 6
            for index in rowStart..<min(rowStart + 3, shown.count) {
                let cell = PlayerPressControl()
                cell.backgroundColor = Theme.surfaceElevated
                cell.applyContinuousCorners(8)
                cell.clipsToBounds = true
                cell.accessibilityLabel = "图片 \(index + 1)"
                cell.translatesAutoresizingMaskIntoConstraints = false
                NSLayoutConstraint.activate([
                    cell.widthAnchor.constraint(equalToConstant: side),
                    cell.heightAnchor.constraint(equalToConstant: side),
                ])
                let imageView = UIImageView()
                imageView.contentMode = .scaleAspectFill
                imageView.isUserInteractionEnabled = false
                imageView.translatesAutoresizingMaskIntoConstraints = false
                cell.addSubview(imageView)
                NSLayoutConstraint.activate([
                    imageView.topAnchor.constraint(equalTo: cell.topAnchor),
                    imageView.leadingAnchor.constraint(equalTo: cell.leadingAnchor),
                    imageView.trailingAnchor.constraint(equalTo: cell.trailingAnchor),
                    imageView.bottomAnchor.constraint(equalTo: cell.bottomAnchor),
                ])
                let loader = RemoteImageLoader()
                loader.load(shown[index]) { image, _ in imageView.image = image }
                imageLoaders.append(loader)
                if index == 8, urls.count > 9 {
                    let more = UILabel()
                    more.text = "+\(urls.count - 9)"
                    more.font = .systemFont(ofSize: 18, weight: .semibold)
                    more.textColor = .white
                    more.textAlignment = .center
                    more.backgroundColor = UIColor(white: 0, alpha: 0.45)
                    more.translatesAutoresizingMaskIntoConstraints = false
                    cell.addSubview(more)
                    NSLayoutConstraint.activate([
                        more.topAnchor.constraint(equalTo: cell.topAnchor),
                        more.leadingAnchor.constraint(equalTo: cell.leadingAnchor),
                        more.trailingAnchor.constraint(equalTo: cell.trailingAnchor),
                        more.bottomAnchor.constraint(equalTo: cell.bottomAnchor),
                    ])
                }
                cell.addAction(UIAction { [weak self] _ in self?.onOpenImage?(index) }, for: .touchUpInside)
                row.addArrangedSubview(cell)
            }
            grid.addArrangedSubview(row)
        }
        return grid
    }

    @objc private func handleTap(_ gesture: UITapGestureRecognizer) {
        if let url = bodyLabel.link(at: gesture.location(in: bodyLabel)) {
            onOpenLink?(url)
        } else {
            onTap?()
        }
    }

    /// Buttons, pictures, nested reply rows, and inline footer controls keep their own taps.
    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        var view = touch.view
        while let current = view, current !== self {
            if current is UIControl || current === footerStack || current is CommentRowView { return false }
            view = current.superview
        }
        return true
    }
}

extension CommentRowView: UIContextMenuInteractionDelegate {
    func contextMenuInteraction(_ interaction: UIContextMenuInteraction, configurationForMenuAtLocation location: CGPoint) -> UIContextMenuConfiguration? {
        UIContextMenuConfiguration(identifier: nil, previewProvider: nil) { [weak self] _ in
            guard let self else { return nil }
            var actions: [UIMenuElement] = [
                UIAction(title: "复制", image: UIImage(systemName: "doc.on.doc")) { [weak self] _ in
                    UIPasteboard.general.string = self?.content.text
                },
            ]
            if self.onReply != nil {
                actions.append(UIAction(title: "回复", image: UIImage(systemName: "arrowshape.turn.up.left")) { [weak self] _ in
                    self?.onReply?()
                })
            }
            return UIMenu(children: actions)
        }
    }
}

// MARK: - Emote panel

/// Each site's emote panel, fetched once; a site without one stays empty.
@MainActor
enum EmotePanelCache {
    private static var panels: [String: [EmotePackageItem]] = [:]

    static func packages(for card: MediaCard, store: AppStore) async -> [EmotePackageItem] {
        let key = card.source.rawValue
        if let cached = panels[key] { return cached }
        guard let repository = store.coreRepository else { return [] }
        do {
            let packages = try await repository.emotePanel(for: card)
            panels[key] = packages
            return packages
        } catch CoreClientError.server(_, let detail) where detail.code == "unsupported" {
            panels[key] = []
            return []
        } catch {
            return []
        }
    }
}

/// The keyboard a comment field switches to for emotes: a grid of the open tab, the tabs below,
/// and a delete key. Picture emotes go in as their text ([doge]), which the site draws.
@MainActor
final class EmoteKeyboardView: UIInputView, UICollectionViewDataSource, UICollectionViewDelegateFlowLayout {
    private let packages: [EmotePackageItem]
    private let onInsert: (String) -> Void
    private let onDelete: () -> Void
    private var selected = 0
    private var lastLaidOutWidth: CGFloat = 0
    private let grid: UICollectionView
    private let tabs = UIStackView()

    init(packages: [EmotePackageItem], onInsert: @escaping (String) -> Void, onDelete: @escaping () -> Void) {
        self.packages = packages
        self.onInsert = onInsert
        self.onDelete = onDelete
        let layout = UICollectionViewFlowLayout()
        layout.minimumInteritemSpacing = 0
        layout.minimumLineSpacing = 4
        grid = UICollectionView(frame: .zero, collectionViewLayout: layout)
        super.init(frame: CGRect(x: 0, y: 0, width: 390, height: 280), inputViewStyle: .keyboard)
        allowsSelfSizing = true
        backgroundColor = Theme.canvas
        build()
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override var intrinsicContentSize: CGSize { CGSize(width: UIView.noIntrinsicMetric, height: 280) }

    override func layoutSubviews() {
        super.layoutSubviews()
        let currentWidth = grid.bounds.width
        if currentWidth > 0 && abs(currentWidth - lastLaidOutWidth) > 0.5 {
            lastLaidOutWidth = currentWidth
            grid.collectionViewLayout.invalidateLayout()
        }
    }

    private func build() {
        grid.backgroundColor = .clear
        grid.dataSource = self
        grid.delegate = self
        grid.contentInset = UIEdgeInsets(top: 8, left: 10, bottom: 8, right: 10)
        grid.register(EmoteCell.self, forCellWithReuseIdentifier: "emote")
        grid.translatesAutoresizingMaskIntoConstraints = false
        addSubview(grid)

        let bar = UIView()
        bar.backgroundColor = Theme.surface
        bar.translatesAutoresizingMaskIntoConstraints = false
        addSubview(bar)

        let tabScroll = UIScrollView()
        tabScroll.showsHorizontalScrollIndicator = false
        tabScroll.translatesAutoresizingMaskIntoConstraints = false
        bar.addSubview(tabScroll)
        tabs.axis = .horizontal
        tabs.spacing = 4
        tabs.translatesAutoresizingMaskIntoConstraints = false
        tabScroll.addSubview(tabs)
        for (index, pkg) in packages.enumerated() {
            let button = UIButton(type: .system)
            var config = UIButton.Configuration.plain()
            config.contentInsets = NSDirectionalEdgeInsets(top: 4, leading: 8, bottom: 4, trailing: 8)
            if pkg.isText || pkg.iconURL == nil {
                config.title = pkg.title
            }
            button.configuration = config
            button.accessibilityLabel = pkg.title
            if !pkg.isText, let icon = pkg.iconURL {
                let iconView = UIImageView()
                iconView.contentMode = .scaleAspectFit
                iconView.isUserInteractionEnabled = false
                iconView.translatesAutoresizingMaskIntoConstraints = false
                button.addSubview(iconView)
                NSLayoutConstraint.activate([
                    iconView.centerXAnchor.constraint(equalTo: button.centerXAnchor),
                    iconView.centerYAnchor.constraint(equalTo: button.centerYAnchor),
                    iconView.widthAnchor.constraint(equalToConstant: 26),
                    iconView.heightAnchor.constraint(equalToConstant: 26),
                    button.widthAnchor.constraint(equalToConstant: 44),
                ])
                Task { iconView.image = try? await ImagePipeline.shared.image(for: icon) }
            }
            button.addAction(UIAction { [weak self] _ in self?.select(index) }, for: .touchUpInside)
            tabs.addArrangedSubview(button)
        }

        let delete = UIButton(type: .system)
        var deleteConfig = UIButton.Configuration.plain()
        deleteConfig.image = UIImage(systemName: "delete.left", withConfiguration: UIImage.SymbolConfiguration(pointSize: 18, weight: .regular))
        deleteConfig.baseForegroundColor = Theme.textSecondary
        delete.configuration = deleteConfig
        delete.accessibilityLabel = "删除"
        delete.addAction(UIAction { [weak self] _ in self?.onDelete() }, for: .touchUpInside)
        delete.translatesAutoresizingMaskIntoConstraints = false
        bar.addSubview(delete)

        let empty = UILabel()
        empty.text = "暂无表情"
        empty.font = Theme.Font.meta()
        empty.textColor = Theme.textTertiary
        empty.isHidden = !packages.isEmpty
        empty.translatesAutoresizingMaskIntoConstraints = false
        addSubview(empty)

        NSLayoutConstraint.activate([
            grid.topAnchor.constraint(equalTo: topAnchor),
            grid.leadingAnchor.constraint(equalTo: leadingAnchor),
            grid.trailingAnchor.constraint(equalTo: trailingAnchor),
            grid.bottomAnchor.constraint(equalTo: bar.topAnchor),

            bar.leadingAnchor.constraint(equalTo: leadingAnchor),
            bar.trailingAnchor.constraint(equalTo: trailingAnchor),
            bar.bottomAnchor.constraint(equalTo: safeAreaLayoutGuide.bottomAnchor),
            bar.heightAnchor.constraint(equalToConstant: 44),

            tabScroll.leadingAnchor.constraint(equalTo: bar.leadingAnchor, constant: 6),
            tabScroll.topAnchor.constraint(equalTo: bar.topAnchor),
            tabScroll.bottomAnchor.constraint(equalTo: bar.bottomAnchor),
            tabScroll.trailingAnchor.constraint(equalTo: delete.leadingAnchor, constant: -4),
            tabs.topAnchor.constraint(equalTo: tabScroll.contentLayoutGuide.topAnchor),
            tabs.bottomAnchor.constraint(equalTo: tabScroll.contentLayoutGuide.bottomAnchor),
            tabs.leadingAnchor.constraint(equalTo: tabScroll.contentLayoutGuide.leadingAnchor),
            tabs.trailingAnchor.constraint(equalTo: tabScroll.contentLayoutGuide.trailingAnchor),
            tabs.heightAnchor.constraint(equalTo: tabScroll.frameLayoutGuide.heightAnchor),

            delete.trailingAnchor.constraint(equalTo: bar.trailingAnchor, constant: -8),
            delete.centerYAnchor.constraint(equalTo: bar.centerYAnchor),
            delete.widthAnchor.constraint(equalToConstant: 48),

            empty.centerXAnchor.constraint(equalTo: grid.centerXAnchor),
            empty.centerYAnchor.constraint(equalTo: grid.centerYAnchor),
        ])
        select(0)
    }

    private func select(_ index: Int) {
        guard packages.indices.contains(index) else { return }
        selected = index
        for (i, view) in tabs.arrangedSubviews.enumerated() {
            view.backgroundColor = i == index ? Theme.textTertiary.withAlphaComponent(0.18) : .clear
            view.layer.cornerRadius = 8
        }
        grid.reloadData()
        grid.setContentOffset(CGPoint(x: -grid.contentInset.left, y: -grid.contentInset.top), animated: false)
    }

    private func isLargeStickerPackage(_ pkg: EmotePackageItem) -> Bool {
        guard !pkg.isText, !pkg.emotes.isEmpty else { return false }
        let sample = pkg.emotes.prefix(8)
        let underscoreCount = sample.filter { $0.text.contains("_") }.count
        return underscoreCount * 2 >= sample.count
    }

    func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int {
        packages.indices.contains(selected) ? packages[selected].emotes.count : 0
    }

    func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell {
        let cell = collectionView.dequeueReusableCell(withReuseIdentifier: "emote", for: indexPath) as! EmoteCell
        let pkg = packages[selected]
        cell.configure(pkg.emotes[indexPath.item], large: isLargeStickerPackage(pkg))
        return cell
    }

    func collectionView(_ collectionView: UICollectionView, layout: UICollectionViewLayout, sizeForItemAt indexPath: IndexPath) -> CGSize {
        let rawWidth = collectionView.bounds.width - collectionView.contentInset.left - collectionView.contentInset.right
        let width = rawWidth > 40 ? rawWidth : max(bounds.width - 20, 320)
        let pkg = packages[selected]
        if pkg.isText {
            return CGSize(width: max(floor(width / 3), 44), height: 38)
        }
        if isLargeStickerPackage(pkg) {
            return CGSize(width: max(floor(width / 5), 52), height: 56)
        }
        return CGSize(width: max(floor(width / 7), 40), height: 46)
    }

    func collectionView(_ collectionView: UICollectionView, didSelectItemAt indexPath: IndexPath) {
        UIDevice.current.playInputClick()
        onInsert(packages[selected].emotes[indexPath.item].text)
    }
}

extension EmoteKeyboardView: UIInputViewAudioFeedback {
    var enableInputClicksWhenVisible: Bool { true }
}

@MainActor
private final class EmoteCell: UICollectionViewCell {
    private let imageView = UIImageView()
    private let label = UILabel()
    private let loader = RemoteImageLoader()
    private var imageWidthConstraint: NSLayoutConstraint!
    private var imageHeightConstraint: NSLayoutConstraint!

    override init(frame: CGRect) {
        super.init(frame: frame)
        imageView.contentMode = .scaleAspectFit
        imageView.translatesAutoresizingMaskIntoConstraints = false
        label.font = .systemFont(ofSize: 13)
        label.textColor = Theme.textPrimary
        label.textAlignment = .center
        label.adjustsFontSizeToFitWidth = true
        label.minimumScaleFactor = 0.6
        label.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(imageView)
        contentView.addSubview(label)
        imageWidthConstraint = imageView.widthAnchor.constraint(equalToConstant: 32)
        imageHeightConstraint = imageView.heightAnchor.constraint(equalToConstant: 32)
        NSLayoutConstraint.activate([
            imageView.centerXAnchor.constraint(equalTo: contentView.centerXAnchor),
            imageView.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
            imageWidthConstraint,
            imageHeightConstraint,
            label.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: 2),
            label.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -2),
            label.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func prepareForReuse() {
        super.prepareForReuse()
        loader.cancel()
        imageView.image = nil
        label.text = nil
    }

    func configure(_ emote: EmoteItem, large: Bool = false) {
        accessibilityLabel = emote.text
        isAccessibilityElement = true
        let side: CGFloat = large ? 42 : 30
        imageWidthConstraint.constant = side
        imageHeightConstraint.constant = side
        if let url = emote.url {
            label.isHidden = true
            imageView.isHidden = false
            imageView.image = nil
            loader.load(url) { [weak self] image, _ in self?.imageView.image = image }
        } else {
            loader.cancel()
            imageView.isHidden = true
            label.isHidden = false
            label.text = emote.text
        }
    }
}

extension UITextField {
    /// Switches between the system keyboard and `emotes`, keeping the field focused.
    func toggleEmoteKeyboard(_ emotes: @autoclosure () -> EmoteKeyboardView) {
        inputView = inputView == nil ? emotes() : nil
        if isFirstResponder {
            reloadInputViews()
        } else {
            becomeFirstResponder()
        }
    }

    /// Inserts at the caret, as typing would.
    func insertEmote(_ text: String) {
        insertText(text)
        sendActions(for: .editingChanged)
    }

    /// Deletes back over the character, or the whole [emote], before the caret.
    func deleteEmoteBackward() {
        if let range = selectedTextRange, range.isEmpty,
           let before = textRange(from: beginningOfDocument, to: range.start), let head = text(in: before),
           head.hasSuffix("]"), let open = head.lastIndex(of: "["),
           let start = position(from: range.start, offset: -head[open...].count),
           let emote = textRange(from: start, to: range.start) {
            replace(emote, withText: "")
        } else {
            deleteBackward()
        }
        sendActions(for: .editingChanged)
    }
}
