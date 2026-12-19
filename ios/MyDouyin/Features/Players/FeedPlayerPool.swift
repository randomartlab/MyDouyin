import AVFoundation
import UIKit

/// Stable identity for a page in a short-video or drama feed.
struct FeedPageKey: Hashable, Sendable {
    let source: ModeID
    let id: String
    let episodeId: String
}

/// Snapshot of everything `FeedPlayerPool` needs to play, pre-warm, and prefetch images for a page.
struct FeedPoolEntry: Sendable {
    let key: FeedPageKey
    let request: PlaybackRequest
    let startAt: Int?
    let isLive: Bool
    let isVertical: Bool
    let coverURL: URL?
    let avatarURL: URL?
}

/// 3-slot warm ring pool of `PlaybackEngine` instances for 0ms short-video and drama swiping:
/// keeps `[index - 1, index, index + 1]` resident so the next video decodes frame 0 ahead of the
/// swipe and swiping back resumes immediately from the warm frame.
@MainActor
final class FeedPlayerPool {

    @MainActor
    private final class Slot {
        let engine: PlaybackEngine
        var pageIndex: Int?
        var key: FeedPageKey?
        var isVertical: Bool = true

        init(store: AppStore) {
            let engine = PlaybackEngine(store: store)
            engine.isShortForm = true
            engine.allowsAutomaticPiP = false
            self.engine = engine
        }
    }

    private let store: AppStore
    private let slots: [Slot]
    private var activeSlot: Slot?
    private var continuesInBackground = false
    private var prefetchedURLs: Set<URL> = []

    /// Current playback rate applied across all short-feed slots (separate from temporary 2x hold boost).
    private(set) var playbackRate: Float

    /// Updated by the owning feed controller on layout/rotation for aspect-fill vs aspect-fit gravity.
    var viewportIsPortrait: Bool = true {
        didSet {
            guard viewportIsPortrait != oldValue else { return }
            applyVideoGravityToAllSlots()
        }
    }

    var activeEngine: PlaybackEngine? { activeSlot?.engine }
    var activePageIndex: Int? { activeSlot?.pageIndex }

    var onActiveStateChange: ((Int, PlaybackState) -> Void)?
    var onActiveEnded: ((Int) -> Void)?
    /// Fired when a non-active warm slot updates (e.g. decodes frame 0) so its cell can expose the frame early.
    var onWarmStateChange: ((Int, PlaybackState) -> Void)?
    /// Fired when a slot is assigned to warm `index` so an already-instantiated cell can mount its `videoView`.
    var onWarmSlotAssigned: ((Int, PlaybackEngine) -> Void)?

    init(store: AppStore) {
        self.store = store
        self.playbackRate = PlaybackMath.clampedRate(store.settings.defaultSpeed)
        self.slots = (0..<3).map { _ in Slot(store: store) }
        bindSlotCallbacks()
    }

    private func bindSlotCallbacks() {
        for slot in slots {
            slot.engine.onStateChange = { [weak self, weak slot] state in
                guard let self, let slot, let index = slot.pageIndex else { return }
                if state.videoSize.width > 0, state.videoSize.height > 0 {
                    self.applyVideoGravity(to: slot, videoSize: state.videoSize)
                }
                if slot === self.activeSlot {
                    self.onActiveStateChange?(index, state)
                } else {
                    self.onWarmStateChange?(index, state)
                }
            }
            slot.engine.onEnded = { [weak self, weak slot] in
                guard let self, let slot, slot === self.activeSlot, let index = slot.pageIndex else { return }
                self.onActiveEnded?(index)
            }
        }
    }

    /// Returns the engine currently holding `index` (active, `index + 1` warm, or `index - 1` warm), if any.
    func engine(for index: Int) -> PlaybackEngine? {
        slots.first(where: { $0.pageIndex == index })?.engine
    }

    /// Activates `index`, parks `index - 1` warm for instant swipe-back, warms `index + 1` (if non-live),
    /// and prefetches cover & avatar artwork for `index + 1 ... index + 3`.
    func activate(index: Int, pages: [FeedPoolEntry], autoplay: Bool) {
        guard pages.indices.contains(index) else { return }
        let entry = pages[index]

        // Park every other playing slot before claiming audio on the new active slot.
        for slot in slots {
            guard slot.pageIndex != index || slot.key != entry.key else { continue }
            slot.engine.setTemporaryBoostRate(nil)
            slot.engine.continuesInBackground = false
            if slot.pageIndex != nil, slot.engine.state.isPlaying {
                slot.engine.pauseForPool()
            }
        }

        // 1. Activate target index (warm hit or cold open on recycled slot).
        let targetSlot: Slot
        if let warmHit = slots.first(where: {
            $0.pageIndex == index && $0.key == entry.key && $0.engine.state.errorMessage == nil
        }) {
            targetSlot = warmHit
            targetSlot.isVertical = entry.isVertical
            activeSlot = targetSlot
            applyVideoGravity(to: targetSlot)
            targetSlot.engine.setRate(playbackRate)
            targetSlot.engine.applyVolume()
            targetSlot.engine.continuesInBackground = continuesInBackground
            targetSlot.engine.isMuted = false
            if !entry.isLive,
               targetSlot.engine.state.durationSec > 2,
               targetSlot.engine.state.currentSec >= targetSlot.engine.state.durationSec - 1.0 {
                targetSlot.engine.seek(to: 0, exact: true)
            }
            if autoplay {
                targetSlot.engine.activatePrepared()
            } else {
                targetSlot.engine.pauseForPool()
            }
            onActiveStateChange?(index, targetSlot.engine.state)
        } else {
            let slot = pickSlotToRecycle(for: index, protectedIndices: Set([index - 1, index + 1]))
            targetSlot = slot
            slot.pageIndex = index
            slot.key = entry.key
            slot.isVertical = entry.isVertical
            activeSlot = slot
            applyVideoGravity(to: slot)
            slot.engine.setRate(playbackRate)
            slot.engine.setTemporaryBoostRate(nil)
            slot.engine.continuesInBackground = continuesInBackground
            slot.engine.isMuted = false
            slot.engine.open(entry.request, startAt: entry.startAt, autoplay: autoplay)
            onActiveStateChange?(index, slot.engine.state)
        }

        // 2. Keep `index - 1` warm (if non-live, valid, and matching); close live rooms & anything outside `[index - 1, index + 1]`.
        let prevEntry: FeedPoolEntry? = pages.indices.contains(index - 1) ? pages[index - 1] : nil
        let nextEntry: FeedPoolEntry? = pages.indices.contains(index + 1) ? pages[index + 1] : nil
        for slot in slots where slot !== targetSlot {
            guard let slotIndex = slot.pageIndex else { continue }
            let keepAsPrev = (slotIndex == index - 1 && prevEntry?.isLive == false && slot.key == prevEntry?.key && slot.engine.state.errorMessage == nil)
            let keepAsNext = (slotIndex == index + 1 && nextEntry?.isLive == false && slot.key == nextEntry?.key && slot.engine.state.errorMessage == nil)
            if keepAsPrev || keepAsNext {
                if slot.engine.state.isPlaying {
                    slot.engine.pauseForPool()
                }
            } else {
                releaseSlot(slot)
            }
        }

        // 3. Warm `index + 1` on the 3rd slot so its stream resolves & decodes frame 0 ahead of swiping.
        warmNextIfNeeded(activeIndex: index, pages: pages)
    }

    /// Warms `activeIndex + 1` (if not live and not already warm) and prefetches artwork for `+1 ... +3`.
    func warmNextIfNeeded(activeIndex: Int, pages: [FeedPoolEntry]) {
        prefetchUpcomingArtwork(after: activeIndex, pages: pages)

        let nextIndex = activeIndex + 1
        guard pages.indices.contains(nextIndex) else { return }
        let nextEntry = pages[nextIndex]
        guard !nextEntry.isLive else { return }

        if let existing = slots.first(where: {
            $0.pageIndex == nextIndex && $0.key == nextEntry.key && $0.engine.state.errorMessage == nil
        }) {
            if existing !== activeSlot {
                if existing.engine.state.isPlaying {
                    existing.engine.pauseForPool()
                }
                onWarmSlotAssigned?(nextIndex, existing.engine)
            }
            return
        }

        let protected: Set<Int> = [activeIndex, activeIndex - 1]
        guard let warmSlot = pickWarmSlot(for: nextIndex, protectedIndices: protected) else { return }
        warmSlot.pageIndex = nextIndex
        warmSlot.key = nextEntry.key
        warmSlot.isVertical = nextEntry.isVertical
        warmSlot.engine.continuesInBackground = false
        warmSlot.engine.setTemporaryBoostRate(nil)
        warmSlot.engine.setRate(playbackRate)
        applyVideoGravity(to: warmSlot)
        warmSlot.engine.prepareWarm(nextEntry.request, startAt: nextEntry.startAt)
        onWarmSlotAssigned?(nextIndex, warmSlot.engine)
    }

    func pauseAll() {
        for slot in slots {
            slot.engine.setTemporaryBoostRate(nil)
            if slot === activeSlot {
                slot.engine.pause()
            } else if slot.pageIndex != nil {
                slot.engine.pauseForPool()
            }
        }
    }

    func resumeActive() {
        guard let slot = activeSlot else { return }
        slot.engine.isMuted = false
        slot.engine.setRate(playbackRate)
        slot.engine.continuesInBackground = continuesInBackground
        slot.engine.activatePrepared()
    }

    func closeAll() {
        for slot in slots {
            releaseSlot(slot)
        }
        activeSlot = nil
        continuesInBackground = false
        cancelAllPrefetchedArtwork()
    }

    func applySettings() {
        playbackRate = PlaybackMath.clampedRate(store.settings.defaultSpeed)
        for slot in slots {
            slot.engine.applyVolume()
            slot.engine.setRate(playbackRate)
            applyVideoGravity(to: slot)
        }
    }

    func setPlaybackRate(_ newRate: Float) {
        playbackRate = PlaybackMath.clampedRate(newRate)
        for slot in slots {
            slot.engine.setRate(playbackRate)
        }
    }

    func setContinuesInBackground(_ on: Bool) {
        continuesInBackground = on
        for slot in slots {
            slot.engine.continuesInBackground = (slot === activeSlot) ? on : false
        }
    }

    func shiftAfterDrop(at droppedIndex: Int) {
        for slot in slots {
            guard let idx = slot.pageIndex else { continue }
            if idx == droppedIndex {
                if slot === activeSlot {
                    activeSlot = nil
                }
                releaseSlot(slot)
            } else if idx > droppedIndex {
                slot.pageIndex = idx - 1
            }
        }
    }

    // MARK: - Slot Selection & Helpers

    private func pickSlotToRecycle(for targetIndex: Int, protectedIndices: Set<Int>) -> Slot {
        if let sameIndex = slots.first(where: { $0.pageIndex == targetIndex }) {
            return sameIndex
        }
        if let empty = slots.first(where: { $0.pageIndex == nil }) {
            return empty
        }
        let nonProtected = slots.filter { slot in
            guard let idx = slot.pageIndex else { return true }
            return !protectedIndices.contains(idx)
        }
        let candidates = nonProtected.isEmpty ? slots : nonProtected
        return candidates.max { lhs, rhs in
            let ld = lhs.pageIndex.map { abs($0 - targetIndex) } ?? Int.max
            let rd = rhs.pageIndex.map { abs($0 - targetIndex) } ?? Int.max
            return ld < rd
        } ?? slots[0]
    }

    private func pickWarmSlot(for nextIndex: Int, protectedIndices: Set<Int>) -> Slot? {
        let available = slots.filter { $0 !== activeSlot }
        guard !available.isEmpty else { return nil }
        if let sameIndex = available.first(where: { $0.pageIndex == nextIndex }) {
            return sameIndex
        }
        if let empty = available.first(where: { $0.pageIndex == nil }) {
            return empty
        }
        let nonProtected = available.filter { slot in
            guard let idx = slot.pageIndex else { return true }
            return !protectedIndices.contains(idx)
        }
        let candidates = nonProtected.isEmpty ? available : nonProtected
        return candidates.max { lhs, rhs in
            let ld = lhs.pageIndex.map { abs($0 - nextIndex) } ?? Int.max
            let rd = rhs.pageIndex.map { abs($0 - nextIndex) } ?? Int.max
            return ld < rd
        }
    }

    private func releaseSlot(_ slot: Slot) {
        slot.engine.setTemporaryBoostRate(nil)
        slot.engine.continuesInBackground = false
        slot.engine.close()
        slot.pageIndex = nil
        slot.key = nil
    }

    private func applyVideoGravityToAllSlots() {
        for slot in slots {
            applyVideoGravity(to: slot)
        }
    }

    private func applyVideoGravity(to slot: Slot, videoSize: CGSize? = nil) {
        switch store.settings.shortVideoScale {
        case .cropZoom:
            slot.engine.setVideoGravity(.resizeAspectFill)
        case .stretchFill:
            slot.engine.setVideoGravity(.resize)
        case .fitCenter, .fitTop:
            let size = videoSize ?? slot.engine.state.videoSize
            let isVerticalVideo: Bool
            if size.width > 0 && size.height > 0 {
                isVerticalVideo = size.height > size.width
            } else {
                isVerticalVideo = slot.isVertical
            }
            slot.engine.setVideoGravity(viewportIsPortrait && isVerticalVideo ? .resizeAspectFill : .resizeAspect)
        }
    }

    private func prefetchUpcomingArtwork(after activeIndex: Int, pages: [FeedPoolEntry]) {
        var nextURLs: [URL] = []
        var nextSet: Set<URL> = []
        for offset in 1...3 {
            let idx = activeIndex + offset
            guard pages.indices.contains(idx) else { break }
            let entry = pages[idx]
            if let cover = entry.coverURL, nextSet.insert(cover).inserted {
                nextURLs.append(cover)
            }
            if let avatar = entry.avatarURL, nextSet.insert(avatar).inserted {
                nextURLs.append(avatar)
            }
        }
        let stale = Array(prefetchedURLs.subtracting(nextSet))
        let fresh = nextURLs.filter { !prefetchedURLs.contains($0) }
        prefetchedURLs = nextSet
        if !stale.isEmpty {
            Task {
                await ImagePipeline.shared.cancelPrefetch(urls: stale)
            }
        }
        if !fresh.isEmpty {
            Task {
                await ImagePipeline.shared.prefetch(urls: fresh)
            }
        }
    }

    private func cancelAllPrefetchedArtwork() {
        let urls = Array(prefetchedURLs)
        prefetchedURLs.removeAll()
        guard !urls.isEmpty else { return }
        Task {
            await ImagePipeline.shared.cancelPrefetch(urls: urls)
        }
    }
}
