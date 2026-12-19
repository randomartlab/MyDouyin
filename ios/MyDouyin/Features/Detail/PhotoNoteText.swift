import Foundation

// A photo note's text as a community writes it, turned into what its page reads.

/// Xiaohongshu marks a topic as `#话题名[话题]#`; the reader sees `#话题名`. A topic glued to the
/// next word keeps a space after it, so the topic ends where its name does.
func cleanNoteBody(_ text: String) -> String {
    let source = text as NSString
    let out = NSMutableString()
    var cursor = 0
    for match in topicMarkup.matches(in: text, range: NSRange(location: 0, length: source.length)) {
        out.append(source.substring(with: NSRange(location: cursor, length: match.range.location - cursor)))
        out.append("#" + source.substring(with: match.range(at: 1)).trimmingCharacters(in: .whitespaces))
        let end = NSMaxRange(match.range)
        if end < source.length, let next = Unicode.Scalar(source.character(at: end)),
           !CharacterSet.whitespacesAndNewlines.contains(next) {
            out.append(" ")
        }
        cursor = end
    }
    out.append(source.substring(from: cursor))
    return (out as String).trimmingCharacters(in: .whitespacesAndNewlines)
}

/// A `#topic` in cleaned note text: its name without `#`, and where `#name` sits (UTF-16).
struct NoteTopic: Equatable {
    let name: String
    let range: NSRange
}

/// The topics cleaned text shows, in order. `C#` is no topic: a `#` right after a Latin letter or
/// digit stays text.
func noteTopics(in text: String) -> [NoteTopic] {
    let source = text as NSString
    return topicRun.matches(in: text, range: NSRange(location: 0, length: source.length)).map {
        NoteTopic(name: source.substring(with: $0.range(at: 1)), range: $0.range)
    }
}

/// The detail's tags the text does not already show as topics, once each, in their order.
func extraNoteTopics(_ tags: [String], shown: [String]) -> [String] {
    var seen = Set(shown)
    var out: [String] = []
    for tag in tags {
        var name = tag.trimmingCharacters(in: .whitespacesAndNewlines)
        if name.hasSuffix("[话题]#") { name.removeLast(5) }
        name = String(name.drop { $0 == "#" }).trimmingCharacters(in: .whitespaces)
        if !name.isEmpty, seen.insert(name).inserted { out.append(name) }
    }
    return out
}

/// The title the page heads the note with: nil when there is none or the text opens with it.
func noteTitle(_ title: String, body: String) -> String? {
    let title = title.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !title.isEmpty else { return nil }
    let firstLine = body.split(separator: "\n", maxSplits: 1).first.map(String.init) ?? ""
    return firstLine.trimmingCharacters(in: .whitespaces).hasPrefix(title) ? nil : title
}

/// Text as comment runs: a site emote (`[笑哭R]`) the emote panel has a picture for becomes an
/// emote run. Empty when the text has none, which draws it as plain text.
func noteSegments(_ text: String, emotes: [String: URL]) -> [CommentSegment] {
    guard !emotes.isEmpty else { return [] }
    let source = text as NSString
    var runs: [CommentSegment] = []
    var cursor = 0
    var found = false
    for match in emoteToken.matches(in: text, range: NSRange(location: 0, length: source.length)) {
        let token = source.substring(with: match.range)
        guard let url = emotes[token] else { continue }
        if match.range.location > cursor {
            runs.append(CommentSegment(kind: .text, text: source.substring(with: NSRange(location: cursor, length: match.range.location - cursor))))
        }
        runs.append(CommentSegment(kind: .emote, text: token, url: url, size: 1))
        cursor = NSMaxRange(match.range)
        found = true
    }
    guard found else { return [] }
    if cursor < source.length {
        runs.append(CommentSegment(kind: .text, text: source.substring(from: cursor)))
    }
    return runs
}

/// The emote panel's pictures by the text a note writes them as (`[name]`).
func noteEmoteTable(_ packages: [EmotePackageItem]) -> [String: URL] {
    var table: [String: URL] = [:]
    for package in packages where !package.isText {
        for emote in package.emotes {
            guard let url = emote.url else { continue }
            let key = emote.text.hasPrefix("[") ? emote.text : "[\(emote.text)]"
            table[key] = url
        }
    }
    return table
}

private let topicMarkup = try! NSRegularExpression(pattern: #"#([^#\[\]\n]+?)\[话题\]#"#)
private let topicRun = try! NSRegularExpression(
    pattern: #"(?<![A-Za-z0-9_&])#([^\s#\[\]\x{FFFC}，。！？、,.!?；;：:（）()【】「」“”"'@]+)"#
)
private let emoteToken = try! NSRegularExpression(pattern: #"\[[^\[\]\n]{1,16}\]"#)

/// A note's like, collect and follow marks and the counts its bars show.
struct NoteSocial: Equatable {
    var liked = false
    var likeCount = 0
    var collected = false
    var collectCount = 0
    var followed = false
    var commentCount = 0

    init(liked: Bool = false, likeCount: Int = 0, collected: Bool = false, collectCount: Int = 0, followed: Bool = false, commentCount: Int = 0) {
        self.liked = liked
        self.likeCount = likeCount
        self.collected = collected
        self.collectCount = collectCount
        self.followed = followed
        self.commentCount = commentCount
    }

    /// What the core's detail (or, before it loads, the card) says.
    init(card: MediaCard, detail: MediaDetailData?) {
        let extra = detail?.card.extra ?? card.extra
        liked = extra["liked"]?.boolValue ?? false
        likeCount = max(0, extra["likeCount"]?.intValue ?? extra["likes"]?.intValue ?? 0)
        collectCount = max(0, extra["collectCount"]?.intValue ?? 0)
        commentCount = max(0, extra["commentCount"]?.intValue ?? extra["comments"]?.intValue ?? 0)
        collected = detail?.collected ?? false
        followed = detail?.followed ?? false
    }

    /// A count as the bar shows it: `1.2万`, nothing for none.
    static func countText(_ value: Int) -> String {
        value > 0 ? MediaFormat.compactCount(value) : ""
    }
}

/// The height a note's picture strip takes at `width`: the first picture's shape, between a
/// wide 0.62 and a tall 1.35 of the width, 3:4 when the shape is unknown.
func noteGalleryHeight(width: CGFloat, ratio: Double) -> CGFloat {
    let shape = ratio > 0 ? CGFloat(ratio) : 0.75
    return min(max(width / shape, width * 0.62), width * 1.35)
}
