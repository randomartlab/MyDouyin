import Foundation

/// One timed caption. A bilingual cue shows `primaryText` on top and `secondaryText` below it.
struct SubtitleCue: Hashable, Sendable {
    let startSec: Double
    let endSec: Double
    let primaryText: String
    let secondaryText: String?
}

/// WebVTT and SRT cues sorted by start, with a lookup by playback position.
struct SubtitleTrack: Sendable {
    let cues: [SubtitleCue]

    /// The cue on screen at `seconds`: the latest one that has started and not ended.
    func cue(at seconds: Double) -> SubtitleCue? {
        var lo = 0
        var hi = cues.count
        while lo < hi {
            let mid = (lo + hi) / 2
            if cues[mid].startSec <= seconds { lo = mid + 1 } else { hi = mid }
        }
        // `lo` is the first cue starting after `seconds`; an earlier long cue may still be showing.
        var index = lo - 1
        var scanned = 0
        while index >= 0, scanned < 8 {
            if seconds < cues[index].endSec { return cues[index] }
            index -= 1
            scanned += 1
        }
        return nil
    }
}

/// Parses the WebVTT and SRT text the core serves (contract `/api/v1/subtitle`).
enum SubtitleParser {
    private static let timing = try! NSRegularExpression(
        pattern: #"((?:\d+:)?\d{1,2}:\d{2}[.,]\d{1,3})\s*-->\s*((?:\d+:)?\d{1,2}:\d{2}[.,]\d{1,3})"#
    )
    private static let tag = try! NSRegularExpression(pattern: #"<[^>]+>|\{\\[^}]*\}"#)

    /// A bilingual track splits each cue into its first line and the rest; otherwise every line is primary.
    static func parse(_ text: String, bilingual: Bool) -> SubtitleTrack {
        let normalized = text
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
            .trimmingCharacters(in: CharacterSet(charactersIn: "\u{FEFF}"))
        var blocks: [[String]] = [[]]
        for line in normalized.components(separatedBy: "\n") {
            if line.trimmingCharacters(in: .whitespaces).isEmpty {
                if !(blocks.last?.isEmpty ?? true) { blocks.append([]) }
            } else {
                blocks[blocks.count - 1].append(line)
            }
        }
        var cues: [SubtitleCue] = []
        for lines in blocks {
            guard let timingAt = lines.firstIndex(where: { timingMatch($0) != nil }),
                  let times = timingMatch(lines[timingAt]) else { continue }
            let start = times.start
            let end = times.end
            let body = lines[(timingAt + 1)...].map(clean).filter { !$0.isEmpty }
            guard !body.isEmpty else { continue }
            if bilingual, body.count > 1 {
                cues.append(SubtitleCue(startSec: start, endSec: end, primaryText: body[0], secondaryText: body.dropFirst().joined(separator: " ")))
            } else {
                cues.append(SubtitleCue(startSec: start, endSec: end, primaryText: body.joined(separator: "\n"), secondaryText: nil))
            }
        }
        return SubtitleTrack(cues: cues.enumerated().sorted {
            $0.element.startSec == $1.element.startSec ? $0.offset < $1.offset : $0.element.startSec < $1.element.startSec
        }.map(\.element))
    }

    /// `hh:mm:ss.mmm`, `mm:ss.mmm` or SRT's `hh:mm:ss,mmm`, in seconds.
    static func timestamp(_ text: String) -> Double {
        let parts = text.replacingOccurrences(of: ",", with: ".").split(separator: ".", maxSplits: 1)
        let clock = parts.first.map(String.init) ?? ""
        let fraction = parts.count > 1 ? String(parts[1]) : "0"
        let seconds = clock.split(separator: ":").reduce(0) { $0 * 60 + (Int($1) ?? 0) }
        let millis = Int(String(fraction.prefix(3)).padding(toLength: 3, withPad: "0", startingAt: 0)) ?? 0
        return Double(seconds) + Double(millis) / 1000
    }

    private static func timingMatch(_ line: String) -> (start: Double, end: Double)? {
        let range = NSRange(line.startIndex..., in: line)
        guard let match = timing.firstMatch(in: line, range: range),
              let startRange = Range(match.range(at: 1), in: line),
              let endRange = Range(match.range(at: 2), in: line) else { return nil }
        return (timestamp(String(line[startRange])), timestamp(String(line[endRange])))
    }

    private static func clean(_ line: String) -> String {
        let stripped = tag.stringByReplacingMatches(in: line, range: NSRange(line.startIndex..., in: line), withTemplate: "")
        return stripped
            .replacingOccurrences(of: "&nbsp;", with: " ")
            .replacingOccurrences(of: "&lt;", with: "<")
            .replacingOccurrences(of: "&gt;", with: ">")
            .replacingOccurrences(of: "&amp;", with: "&")
            .trimmingCharacters(in: .whitespaces)
    }
}

/// Picks and loads the session's subtitle track through the core.
enum SubtitleLoader {
    /// The track matching the bilingual setting, else the first one.
    static func preferredTrack(in tracks: [SubtitleTrackItem], bilingual: Bool) -> SubtitleTrackItem? {
        tracks.first { $0.bilingual == bilingual } ?? tracks.first
    }

    static func load(_ item: SubtitleTrackItem, client: CoreClient) async throws -> SubtitleTrack {
        guard let url = item.url else { throw CoreClientError.invalidURL(item.id) }
        return SubtitleParser.parse(try await client.subtitleText(url: url.absoluteString), bilingual: item.bilingual)
    }
}
