import MediaPlayer
import UIKit

/// The one player the lock screen speaks for: the 喜马拉雅 audio player, or a short feed in
/// 听抖音. The last to start playing owns Now Playing; the others' remote commands stand down.
@MainActor
enum NowPlayingOwner {
    private static weak var current: AnyObject?

    static func claim(_ owner: AnyObject) {
        current = owner
    }

    static func owns(_ owner: AnyObject) -> Bool {
        current === owner
    }

    static func release(_ owner: AnyObject) {
        guard current === owner else { return }
        current = nil
        MPNowPlayingInfoCenter.default().nowPlayingInfo = nil
    }
}

/// 听抖音 on the lock screen: Now Playing for the feed's current video, and remote commands that
/// pause, resume and swipe the feed. Lives while the feed listens and is on screen.
@MainActor
final class FeedListenSession {
    struct Commands {
        var play: @MainActor () -> Void
        var pause: @MainActor () -> Void
        var next: @MainActor () -> Bool
        var previous: @MainActor () -> Bool
    }

    private var targets: [(MPRemoteCommand, Any)] = []
    private var skipWasEnabled: (forward: Bool, backward: Bool)
    private var artworkURL: URL?
    private var artwork: MPMediaItemArtwork?
    private var lastInfo: [String: Any] = [:]

    init(commands: Commands) {
        let center = MPRemoteCommandCenter.shared()
        skipWasEnabled = (center.skipForwardCommand.isEnabled, center.skipBackwardCommand.isEnabled)
        center.skipForwardCommand.isEnabled = false
        center.skipBackwardCommand.isEnabled = false
        func on(_ command: MPRemoteCommand, _ action: @escaping @MainActor () -> Bool) {
            command.isEnabled = true
            let token = command.addTarget { [weak self] _ in
                MainActor.assumeIsolated {
                    guard let self, NowPlayingOwner.owns(self) else { return .noActionableNowPlayingItem }
                    return action() ? .success : .commandFailed
                }
            }
            targets.append((command, token))
        }
        on(center.playCommand) { commands.play(); return true }
        on(center.pauseCommand) { commands.pause(); return true }
        on(center.togglePlayPauseCommand) { [weak self] in
            guard let self else { return false }
            (self.lastInfo[MPNowPlayingInfoPropertyPlaybackRate] as? Double ?? 0) > 0 ? commands.pause() : commands.play()
            return true
        }
        on(center.nextTrackCommand, commands.next)
        on(center.previousTrackCommand, commands.previous)
    }

    /// Takes the lock screen back from the 喜马拉雅 player, as the feed's video starts.
    func claim() {
        NowPlayingOwner.claim(self)
        publish()
    }

    func update(card: MediaCard, durationSec: Double, elapsedSec: Double, isPlaying: Bool) {
        let title = card.subtitle.isEmpty ? card.title : card.subtitle
        lastInfo = [
            MPMediaItemPropertyTitle: title.isEmpty ? card.author : title,
            MPMediaItemPropertyArtist: card.author,
            MPMediaItemPropertyAlbumTitle: card.source.label,
            MPMediaItemPropertyPlaybackDuration: durationSec,
            MPNowPlayingInfoPropertyElapsedPlaybackTime: elapsedSec,
            MPNowPlayingInfoPropertyPlaybackRate: isPlaying ? 1.0 : 0.0,
            MPNowPlayingInfoPropertyDefaultPlaybackRate: 1.0,
            MPNowPlayingInfoPropertyMediaType: MPNowPlayingInfoMediaType.audio.rawValue,
        ]
        if card.coverURL != artworkURL { loadArtwork(card.coverURL) }
        publish()
    }

    func end() {
        let center = MPRemoteCommandCenter.shared()
        for (command, token) in targets { command.removeTarget(token) }
        targets.removeAll()
        center.skipForwardCommand.isEnabled = skipWasEnabled.forward
        center.skipBackwardCommand.isEnabled = skipWasEnabled.backward
        NowPlayingOwner.release(self)
    }

    private func publish() {
        guard NowPlayingOwner.owns(self), !lastInfo.isEmpty else { return }
        var info = lastInfo
        if let artwork { info[MPMediaItemPropertyArtwork] = artwork }
        MPNowPlayingInfoCenter.default().nowPlayingInfo = info
    }

    private func loadArtwork(_ url: URL?) {
        artworkURL = url
        artwork = nil
        guard let url else { return }
        Task { [weak self] in
            guard let image = try? await ImagePipeline.shared.image(for: url), let self, self.artworkURL == url else { return }
            self.artwork = Self.artwork(image)
            self.publish()
        }
    }

    /// MediaPlayer calls the image handler on its own queue: built outside the main actor.
    nonisolated private static func artwork(_ image: UIImage) -> MPMediaItemArtwork {
        MPMediaItemArtwork(boundsSize: image.size) { _ in image }
    }
}
