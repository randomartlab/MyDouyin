import UIKit

enum DanmakuKind: Sendable {
    case scroll
    case top
    case bottom

    /// Bilibili modes 4/5 are bottom/top fixed lines; everything else scrolls.
    init(mode: Int) {
        switch mode {
        case 4: self = .bottom
        case 5: self = .top
        default: self = .scroll
        }
    }
}

/// A danmaku on screen: `lane` is its row inside the danmaku area, `startSec` when it entered.
struct DanmakuBullet: Hashable, Sendable {
    let id: Int
    let text: String
    let colorRGB: UInt32
    let kind: DanmakuKind
    let lane: Int
    let startSec: Double
}

/// Drops danmaku whose text contains a blocked word (case-insensitive, the core's `danmakuBlock`).
enum DanmakuFilter {
    static func apply(_ items: [CoreDanmakuItem], blocklist: [String]) -> [CoreDanmakuItem] {
        let words = blocklist.map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
        return items.filter { item in
            !item.text.isEmpty && !words.contains { item.text.range(of: $0, options: .caseInsensitive) != nil }
        }
    }

    /// `16777215`, `#ffffff` or `ffffff` as 0xRRGGBB; anything else is white.
    static func rgb(_ color: String) -> UInt32 {
        let c = color.trimmingCharacters(in: .whitespaces)
        let parsed: UInt32?
        if c.isEmpty {
            parsed = nil
        } else if c.hasPrefix("#") {
            parsed = UInt32(c.dropFirst(), radix: 16)
        } else if c.allSatisfy(\.isNumber) {
            parsed = UInt32(c)
        } else {
            parsed = UInt32(c, radix: 16)
        }
        return (parsed ?? 0xFFFFFF) & 0xFFFFFF
    }
}

/// Decides which danmaku are on screen at a playback position (ported from the TV app's
/// `DanmakuScheduler`). Lanes never overlap: a scrolling line keeps its lane until its tail has
/// entered and a faster follower cannot catch it, and `density` caps how many are on screen.
struct DanmakuScheduler {
    private struct Entry {
        let timeSec: Double
        let item: CoreDanmakuItem
    }

    static let catchUpSec = 1.0
    /// Tolerates tiny clock pull-backs (e.g. pausing after sub-frame smoothing lead) without clearing visible bullets.
    static let backwardResetThresholdSec = 0.15

    let scrollSec: Double
    let fixedSec: Double
    /// One character's width as a fraction of the overlay width.
    let charFraction: Double
    var density: Double = 0.6

    private var entries: [Entry] = []
    private var seen = Set<String>()
    private var cursor = 0
    private var lastPos: Double?
    private var active: [DanmakuBullet] = []
    private var laneStart: [Double?]
    private var laneChars: [Int]
    private var fixedFreeAt: [Double]
    private var nextId = 0

    init(laneCount: Int = 8, scrollSec: Double = 8, fixedSec: Double = 4, charFraction: Double = 0.022) {
        self.scrollSec = scrollSec
        self.fixedSec = fixedSec
        self.charFraction = charFraction
        let lanes = max(1, laneCount)
        laneStart = Array(repeating: nil, count: lanes)
        laneChars = Array(repeating: 0, count: lanes)
        fixedFreeAt = Array(repeating: -.infinity, count: lanes)
    }

    var laneCount: Int {
        get { laneStart.count }
        set {
            let lanes = max(1, newValue)
            guard lanes != laneStart.count else { return }
            laneStart = Array(repeating: nil, count: lanes)
            laneChars = Array(repeating: 0, count: lanes)
            fixedFreeAt = Array(repeating: -.infinity, count: lanes)
            active.removeAll { $0.lane >= lanes }
        }
    }

    private var maxOnScreen: Int { max(1, Int(Double(laneCount * 4) * density)) }

    /// Adds VOD danmaku; repeats of the same (time, text) are dropped.
    mutating func add(_ items: [CoreDanmakuItem]) {
        let fresh = items.filter { seen.insert("\(Int($0.timeSec * 1000))|\($0.text)").inserted }
        guard !fresh.isEmpty else { return }
        entries = (entries + fresh.map { Entry(timeSec: $0.timeSec, item: $0) }).sorted { $0.timeSec < $1.timeSec }
        if let lastPos { cursor = firstIndex(atOrAfter: lastPos + 0.001) }
    }

    /// Live danmaku have no media time: they enter at `nowSec` on the caller's clock.
    mutating func pushLive(_ item: CoreDanmakuItem, nowSec: Double) {
        if cursor > 512 {
            entries.removeFirst(cursor)
            cursor = 0
        }
        entries.append(Entry(timeSec: nowSec, item: item))
    }

    mutating func clear() {
        entries.removeAll()
        seen.removeAll()
        reset(nil)
    }

    /// Bullets on screen at `posSec`. Going backwards reschedules from there; jumping forwards
    /// skips whatever is more than `catchUpSec` old, so a seek never floods the screen.
    mutating func tick(_ posSec: Double) -> [DanmakuBullet] {
        if let lastPos {
            if posSec < lastPos - Self.backwardResetThresholdSec { reset(posSec) }
        } else {
            reset(posSec)
        }
        while cursor < entries.count, entries[cursor].timeSec <= posSec {
            let entry = entries[cursor]
            cursor += 1
            if posSec - entry.timeSec >= Self.catchUpSec { continue }
            place(entry)
        }
        active.removeAll { posSec - $0.startSec > ($0.kind == .scroll ? scrollSec : fixedSec) }
        lastPos = max(lastPos ?? posSec, posSec)
        return active
    }

    /// Time for a line of `chars` characters to fully enter the screen, plus a small gap.
    func laneHoldSec(_ chars: Int) -> Double {
        let width = Double(chars) * charFraction
        return scrollSec * width / (1 + width) + 0.3
    }

    private mutating func place(_ entry: Entry) {
        guard active.count < maxOnScreen else { return }
        let kind = DanmakuKind(mode: entry.item.mode)
        let chars = entry.item.text.count
        let lane: Int?
        if kind == .scroll {
            lane = laneStart.indices.first { scrollLaneFree($0, at: entry.timeSec, chars: chars) }
            if let lane {
                laneStart[lane] = entry.timeSec
                laneChars[lane] = chars
            }
        } else {
            let order = kind == .bottom ? Array(fixedFreeAt.indices.reversed()) : Array(fixedFreeAt.indices)
            lane = order.first { fixedFreeAt[$0] <= entry.timeSec }
            if let lane { fixedFreeAt[lane] = entry.timeSec + fixedSec }
        }
        guard let lane else { return }
        nextId += 1
        active.append(DanmakuBullet(
            id: nextId, text: entry.item.text, colorRGB: DanmakuFilter.rgb(entry.item.color),
            kind: kind, lane: lane, startSec: entry.timeSec
        ))
    }

    private func scrollLaneFree(_ lane: Int, at timeSec: Double, chars: Int) -> Bool {
        guard let start = laneStart[lane] else { return true }
        return timeSec - start >= max(laneHoldSec(laneChars[lane]), laneHoldSec(chars))
    }

    private mutating func reset(_ posSec: Double?) {
        active.removeAll()
        laneStart = Array(repeating: nil, count: laneStart.count)
        fixedFreeAt = Array(repeating: -.infinity, count: fixedFreeAt.count)
        cursor = posSec.map { firstIndex(atOrAfter: $0 - Self.catchUpSec + 0.001) } ?? 0
        lastPos = posSec
    }

    private func firstIndex(atOrAfter sec: Double) -> Int {
        var lo = 0
        var hi = entries.count
        while lo < hi {
            let mid = (lo + hi) / 2
            if entries[mid].timeSec < sec { lo = mid + 1 } else { hi = mid }
        }
        return lo
    }
}

/// Smooths discrete or jittery media clock readings into a monotonic 120Hz presentation clock
/// between player updates, clamping lead during silent stalls and snapping on pauses or seeks.
struct DanmakuClockSmoother: Sendable {
    static let maxStallLeadSec: Double = 0.12
    static let backwardSeekThresholdSec: Double = 0.08
    static let forwardSeekThresholdSec: Double = 0.30

    private var lastOutput: Double?
    private var lastMediaTime: Double = 0
    private var lastHostTime: Double = 0

    mutating func reset() {
        lastOutput = nil
        lastMediaTime = 0
        lastHostTime = 0
    }

    mutating func sample(mediaTime: Double, rate: Float, hostTime: Double) -> Double {
        guard mediaTime.isFinite else {
            reset()
            return 0
        }
        guard rate.isFinite, rate > 0 else {
            reset()
            return mediaTime
        }
        guard let prevOutput = lastOutput, hostTime.isFinite else {
            lastOutput = mediaTime
            lastMediaTime = mediaTime
            lastHostTime = hostTime
            return mediaTime
        }

        let dt = max(0, hostTime - lastHostTime)
        let predicted = prevOutput + dt * Double(rate)

        if mediaTime < lastMediaTime - Self.backwardSeekThresholdSec
            || mediaTime > predicted + Self.forwardSeekThresholdSec
        {
            lastOutput = mediaTime
            lastMediaTime = mediaTime
            lastHostTime = hostTime
            return mediaTime
        }

        let mediaAdvanced = mediaTime > lastMediaTime + 0.0005
        if mediaTime > lastMediaTime {
            lastMediaTime = mediaTime
        }

        var candidate = predicted
        let error = mediaTime - predicted
        if error > 0.001 || (mediaAdvanced && error < -0.001) {
            candidate = predicted + error * 0.25
        }

        let ceiling = mediaTime + Self.maxStallLeadSec
        let output = max(prevOutput, min(candidate, ceiling))

        lastOutput = output
        lastHostTime = hostTime
        return output
    }
}

/// Draws the scheduler's bullets with a reused `UILabel` pool. Positions follow the media clock
/// on every display frame (up to 120Hz), so pausing freezes the danmaku and seeking reschedules them.
@MainActor
final class DanmakuOverlayView: UIView {
    /// The media time in seconds; the overlay holds still while it holds still.
    var clock: (() -> Double)? {
        didSet {
            clockSmoother.reset()
            updateDisplayLinkPausedState()
        }
    }
    /// Current playback rate (0 when paused/buffering, > 0 while playing). Nil uses `clock` directly.
    var playbackRate: (() -> Float)? {
        didSet {
            clockSmoother.reset()
        }
    }
    var fontScale: CGFloat = 1 {
        didSet {
            guard fontScale != oldValue else { return }
            bulletFont = .systemFont(ofSize: 15 * fontScale, weight: .semibold)
            removeAllBullets()
            setNeedsLayout()
        }
    }
    override var isHidden: Bool {
        didSet {
            updateDisplayLinkPausedState()
        }
    }

    var scheduler = DanmakuScheduler()
    private var clockSmoother = DanmakuClockSmoother()
    private var labels: [Int: UILabel] = [:]
    private var pool: [UILabel] = []
    private var displayLink: CADisplayLink?
    private let laneHeight: CGFloat = 26
    private var bulletFont: UIFont = .systemFont(ofSize: 15, weight: .semibold)
    private let textShadow: NSShadow = {
        let shadow = NSShadow()
        shadow.shadowColor = UIColor.black.withAlphaComponent(0.9)
        shadow.shadowBlurRadius = 1.8
        shadow.shadowOffset = CGSize(width: 0, height: 1)
        return shadow
    }()

    override init(frame: CGRect) {
        super.init(frame: frame)
        isUserInteractionEnabled = false
        clipsToBounds = true
        backgroundColor = .clear
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window == nil {
            displayLink?.invalidate()
            displayLink = nil
            clockSmoother.reset()
        } else if displayLink == nil {
            let link = CADisplayLink(target: DisplayLinkProxy(self), selector: #selector(DisplayLinkProxy.step(_:)))
            link.preferredFrameRateRange = CAFrameRateRange(minimum: 60, maximum: 120, preferred: 120)
            link.add(to: .main, forMode: .common)
            displayLink = link
            updateDisplayLinkPausedState()
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        scheduler.laneCount = max(1, Int(bounds.height / (laneHeight * fontScale)))
    }

    func resetClock() {
        clockSmoother.reset()
    }

    func removeAllBullets() {
        for label in labels.values { recycle(label) }
        labels.removeAll()
    }

    func step(hostTime: Double) {
        guard !isHidden, bounds.width > 0, let rawNow = clock?() else {
            clockSmoother.reset()
            return
        }
        let now: Double
        if let playbackRate {
            now = clockSmoother.sample(mediaTime: rawNow, rate: playbackRate(), hostTime: hostTime)
        } else {
            clockSmoother.reset()
            now = rawNow
        }
        let bullets = scheduler.tick(now)
        var live = Set<Int>(minimumCapacity: bullets.count)
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        for bullet in bullets {
            live.insert(bullet.id)
            let label = labels[bullet.id] ?? makeLabel(for: bullet)
            position(label, bullet: bullet, now: now)
        }
        for (id, label) in labels where !live.contains(id) {
            recycle(label)
            labels[id] = nil
        }
        CATransaction.commit()
    }

    private func updateDisplayLinkPausedState() {
        let shouldPause = isHidden || clock == nil
        displayLink?.isPaused = shouldPause
        if shouldPause {
            clockSmoother.reset()
        }
    }

    private func makeLabel(for bullet: DanmakuBullet) -> UILabel {
        let label = pool.popLast() ?? UILabel()
        label.transform = .identity
        label.textAlignment = .center
        label.layer.shadowOpacity = 0
        let rgb = bullet.colorRGB
        let color = UIColor(
            red: CGFloat((rgb >> 16) & 0xFF) / 255,
            green: CGFloat((rgb >> 8) & 0xFF) / 255,
            blue: CGFloat(rgb & 0xFF) / 255,
            alpha: 1
        )
        label.attributedText = NSAttributedString(
            string: bullet.text,
            attributes: [
                .font: bulletFont,
                .foregroundColor: color,
                .shadow: textShadow,
            ]
        )
        let fitted = label.sizeThatFits(CGSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude))
        label.frame = CGRect(
            origin: .zero,
            size: CGSize(width: ceil(fitted.width) + 4, height: ceil(fitted.height) + 4)
        )
        addSubview(label)
        labels[bullet.id] = label
        return label
    }

    private func position(_ label: UILabel, bullet: DanmakuBullet, now: Double) {
        let y = CGFloat(bullet.lane) * laneHeight * fontScale
        switch bullet.kind {
        case .scroll:
            let progress = CGFloat(min(max((now - bullet.startSec) / scheduler.scrollSec, 0), 1))
            let x = bounds.width - (bounds.width + label.bounds.width) * progress
            label.transform = CGAffineTransform(translationX: x, y: y)
        case .top, .bottom:
            let x = (bounds.width - label.bounds.width) / 2
            label.transform = CGAffineTransform(translationX: x, y: y)
        }
    }

    private func recycle(_ label: UILabel) {
        label.removeFromSuperview()
        label.transform = .identity
        label.attributedText = nil
        label.text = nil
        if pool.count < 64 { pool.append(label) }
    }
}

/// Breaks the display link's strong reference to the overlay.
@MainActor
private final class DisplayLinkProxy: NSObject {
    weak var target: DanmakuOverlayView?

    init(_ target: DanmakuOverlayView) {
        self.target = target
    }

    @objc func step(_ link: CADisplayLink) {
        guard let target else {
            link.invalidate()
            return
        }
        let hostTime = link.targetTimestamp > 0 ? link.targetTimestamp : CACurrentMediaTime()
        target.step(hostTime: hostTime)
    }
}

/// Feeds the overlay from the core: 6-minute VOD segments over HTTP, or the live WebSocket.
@MainActor
final class DanmakuEngine {
    /// The core's danmaku segment length (internal/core adaptDanmakuSeg).
    static let segmentSec = 360

    /// The 0-based segment the core serves for `positionSec`.
    static func segment(for positionSec: Double) -> Int {
        max(0, Int(positionSec) / segmentSec)
    }

    let overlay = DanmakuOverlayView()
    /// Optional hook for vertical live rooms that render live messages as bottom-left chat bubbles.
    var onReceiveLiveItem: ((CoreDanmakuItem) -> Void)?
    private let store: AppStore
    private var session: PlaySessionData?
    private var loadedSegments = Set<Int>()
    /// The core's danmaku block words, read once before the first danmaku is shown.
    private var blocklist: [String]?
    private var socket: URLSessionWebSocketTask?
    private var tasks: [Task<Void, Never>] = []

    init(store: AppStore) {
        self.store = store
        applySettings()
    }

    /// Starts feeding `session`'s danmaku. `mediaClock` is the player's position in seconds; live
    /// danmaku run on the wall clock instead.
    func start(
        session: PlaySessionData,
        mediaClock: @escaping () -> Double,
        playbackRate: (() -> Float)? = nil
    ) {
        stop()
        self.session = session
        guard session.danmaku.supported, store.settings.danmakuEnabled, let client = store.coreClient else { return }
        overlay.clock = session.danmaku.isLive ? { CACurrentMediaTime() } : mediaClock
        overlay.playbackRate = session.danmaku.isLive ? nil : playbackRate
        let begin = { [weak self] in
            guard let self, self.session?.sessionId == session.sessionId else { return }
            if session.danmaku.isLive {
                self.openLiveSocket(session, client: client)
            } else {
                self.loadSegments(around: mediaClock())
            }
        }
        guard blocklist == nil else {
            begin()
            return
        }
        tasks.append(Task { [weak self] in
            let block = (try? await client.settings().danmakuBlock) ?? []
            guard let self, !Task.isCancelled else { return }
            self.blocklist = block
            begin()
        })
    }

    /// Called from the player's periodic tick: prefetches the segment at and after `positionSec`.
    func positionDidChange(_ positionSec: Double) {
        guard let session, !session.danmaku.isLive else { return }
        loadSegments(around: positionSec)
    }

    func stop() {
        tasks.forEach { $0.cancel() }
        tasks.removeAll()
        socket?.cancel(with: .goingAway, reason: nil)
        socket = nil
        session = nil
        loadedSegments.removeAll()
        overlay.scheduler.clear()
        overlay.removeAllBullets()
        overlay.clock = nil
        overlay.playbackRate = nil
        overlay.resetClock()
    }

    /// Re-reads enabled, density, size, opacity and area from the settings.
    func applySettings() {
        let settings = store.settings
        overlay.isHidden = !settings.danmakuEnabled
        overlay.alpha = CGFloat(settings.danmakuOpacity)
        overlay.fontScale = CGFloat(max(0.5, settings.danmakuFontScale))
        overlay.scheduler.density = Double(max(0.05, settings.danmakuDensity))
        if !settings.danmakuEnabled {
            overlay.removeAllBullets()
            overlay.resetClock()
        }
    }

    private func loadSegments(around positionSec: Double) {
        guard let session, let client = store.coreClient, let blocklist, !session.danmaku.endpoint.isEmpty else { return }
        let first = Self.segment(for: positionSec)
        for segment in first...(first + 1) where loadedSegments.insert(segment).inserted {
            let endpoint = session.danmaku.endpoint
            let sessionId = session.sessionId
            tasks.append(Task { [weak self] in
                do {
                    let items = try await client.danmaku(endpoint: endpoint, segment: segment)
                    guard let self, self.session?.sessionId == sessionId else { return }
                    self.overlay.scheduler.add(DanmakuFilter.apply(items, blocklist: blocklist))
                } catch {
                    guard let self, self.session?.sessionId == sessionId else { return }
                    self.loadedSegments.remove(segment)
                }
            })
        }
    }

    /// A live frame is one `CoreDanmakuItem` or a `{"items": [...]}` batch.
    static func liveFrame(_ data: Data) -> [CoreDanmakuItem] {
        let decoder = CoreJSON.decoder()
        if let item = try? decoder.decode(CoreDanmakuItem.self, from: data), !item.text.isEmpty { return [item] }
        return (try? decoder.decode(CoreDanmakuPage.self, from: data).items) ?? []
    }

    private func openLiveSocket(_ session: PlaySessionData, client: CoreClient) {
        guard !session.danmaku.wsEndpoint.isEmpty, let task = try? client.danmakuWebSocket(wsEndpoint: session.danmaku.wsEndpoint) else { return }
        socket = task
        tasks.append(Task { [weak self] in
            while !Task.isCancelled {
                guard let message = try? await task.receive() else { return }
                let data: Data
                switch message {
                case .data(let bytes): data = bytes
                case .string(let text): data = Data(text.utf8)
                @unknown default: continue
                }
                guard let self else { return }
                let kept = DanmakuFilter.apply(Self.liveFrame(data), blocklist: self.blocklist ?? [])
                for entry in kept {
                    if let onReceiveLiveItem = self.onReceiveLiveItem {
                        onReceiveLiveItem(entry)
                    } else {
                        self.overlay.scheduler.pushLive(entry, nowSec: CACurrentMediaTime())
                    }
                }
            }
        })
    }
}
