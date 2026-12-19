package dev.margbug.mydouyin.tv.player

import android.content.Context
import android.net.Uri
import androidx.annotation.OptIn
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.ForwardingPlayer
import androidx.media3.common.MediaMetadata
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.ProgressReport
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** What the phone's audio lane plays: a Ximalaya album's episodes, or a short feed's videos as sound (听抖音). */
internal enum class AudioLaneKind { ALBUM, FEED }

/** One thing the lane can play, with what the lock screen shows for it. */
internal data class AudioTrack(
    val request: PlayRequest,
    val title: String,
    val artist: String = "",
    val album: String = "",
    val artworkUrl: String = "",
    val card: MediaCard? = null,
)

/** The lane's play list and the track on air. A feed queue's index follows the video feed it came from. */
internal data class AudioLaneQueue(
    val kind: AudioLaneKind,
    val tracks: List<AudioTrack>,
    val index: Int,
    val feedKey: String? = null,
) {
    val current: AudioTrack get() = tracks[index]
    fun step(delta: Int): AudioLaneQueue? = (index + delta).takeIf { it in tracks.indices }?.let { copy(index = it) }
}

/** Where the lane stood when it was stopped: enough for the video player to take over at the same spot. */
internal data class AudioLaneHandBack(val queue: AudioLaneQueue, val positionMs: Long)

/**
 * The phone's audio lane (iOS `AudioPlaybackManager`): its own audio-only ExoPlayer next to the
 * video [PlaybackController], so a Ximalaya album left playing in the background, or a short feed
 * being listened to (听抖音 / 听音频), survives while videos play, tabs change and the screen locks.
 * It resolves every track through the core and closes its sessions itself, steps to the next track
 * at the end, holds audio focus, and publishes a [Player] for [AudioPlaybackService]'s MediaSession
 * whose next/previous move through [queue]. [onStartedPlaying] lets the video player step aside.
 */
@OptIn(UnstableApi::class)
internal class PhoneAudioManager(
    private val context: Context,
    private val scope: CoroutineScope,
    private val client: () -> CoreClient?,
    /** Resolves a track; the session returned is the lane's to close. */
    private val resolve: suspend (PlayRequest) -> PlaySession,
    /** Whether an album moves on to the next episode by itself (feeds always do). */
    private val autoplayNext: () -> Boolean = { true },
    /** True when the sleep timer wants playback to stop at this track's end. */
    private val stopAtTrackEnd: () -> Boolean = { false },
    private val onStartedPlaying: () -> Unit = {},
    private val newPlayer: (Context) -> ExoPlayer = ::lanePlayer,
) {
    var queue by mutableStateOf<AudioLaneQueue?>(null)
        private set

    /** The current track's resolved core session; null while parked or resolving. */
    var session by mutableStateOf<PlaySession?>(null)
        private set

    /** What a parked queue shows until it resolves: the session it was handed over from. */
    private var parked by mutableStateOf<PlaySession?>(null)

    /** The session the orb, the mini bar and the lock screen describe. */
    val nowPlaying: PlaySession? get() = session ?: parked
    var isPlaying by mutableStateOf(false)
        private set
    var buffering by mutableStateOf(false)
        private set
    var error by mutableStateOf<String?>(null)
        private set
    var player by mutableStateOf<ExoPlayer?>(null)
        private set

    /** Where the next resolve starts, and whether it plays at once. */
    private var startAtMs = 0L
    private var playWhenResolved = false
    private var resolveJob: Job? = null
    private var progressJob: Job? = null

    private val bridge = object : AudioPlaybackService.ControlBridge {
        override fun togglePlayPause() = toggle()
        override fun stopFromNotification() {
            stop()
        }
    }

    private val listener = object : Player.Listener {
        override fun onIsPlayingChanged(playing: Boolean) {
            isPlaying = playing
            if (playing) onStartedPlaying()
            syncService()
        }

        override fun onPlaybackStateChanged(state: Int) {
            buffering = state == Player.STATE_BUFFERING
            if (state == Player.STATE_ENDED) trackEnded()
        }

        override fun onPlayerError(e: PlaybackException) {
            error = "音频播放失败，请重试"
            isPlaying = false
            syncService()
        }
    }

    /** The lane's player as the MediaSession sees it: next/previous walk the queue, ±15/30s skip. */
    val sessionPlayer: Player? get() = player?.let { p -> lanePlayers.getOrPut(p) { LaneSessionPlayer(p) } }
    private val lanePlayers = HashMap<ExoPlayer, Player>()

    val canStepBack: Boolean get() = queue?.step(-1) != null
    val canStepForward: Boolean get() = queue?.step(1) != null

    val active: Boolean get() = queue != null

    /**
     * Holds [queue] without asking the core yet: the orb shows [display] paused, and [play] resolves
     * the track at [positionMs].
     */
    fun park(queue: AudioLaneQueue, positionMs: Long, display: PlaySession) {
        closeCurrent()
        this.queue = queue
        parked = display
        startAtMs = positionMs.coerceAtLeast(0)
        playWhenResolved = false
        error = null
    }

    /** Plays [queue] from its current track at [positionMs]. */
    fun start(queue: AudioLaneQueue, positionMs: Long = 0L) {
        closeCurrent()
        this.queue = queue
        parked = null
        startAtMs = positionMs.coerceAtLeast(0)
        open(playing = true)
    }

    fun play() {
        if (queue == null) return
        val p = player
        if (session == null || p == null) {
            if (resolveJob?.isActive != true) open(playing = true)
            return
        }
        if (p.playbackState == Player.STATE_ENDED) p.seekTo(0)
        p.playWhenReady = true
    }

    fun pause() {
        playWhenResolved = false
        val p = player ?: return
        if (!p.playWhenReady) return
        p.playWhenReady = false
        reportProgress(flush = true)
    }

    fun toggle() = if (player?.playWhenReady == true) pause() else play()

    /** Moves [delta] tracks along the queue; false at either end. */
    fun skip(delta: Int): Boolean {
        val next = queue?.step(delta) ?: return false
        moveTo(next)
        return true
    }

    /** Asks the core again for the track that failed, where it stopped. */
    fun retry() {
        if (queue == null) return
        startAtMs = positionMs()
        closeCurrent(keepPosition = true)
        open(playing = true)
    }

    fun positionMs(): Long = player?.currentPosition?.takeIf { session != null } ?: startAtMs
    fun durationMs(): Long =
        player?.duration?.takeIf { it != C.TIME_UNSET && it > 0 } ?: ((session?.durationSec ?: 0) * 1000L)

    /** Ends the lane and gives back where it was, for the video player to carry on from. */
    fun stop(): AudioLaneHandBack? {
        val q = queue ?: return null
        val handBack = AudioLaneHandBack(q, positionMs())
        reportProgress(flush = true)
        closeCurrent()
        player?.let {
            it.removeListener(listener)
            it.release()
            lanePlayers.remove(it)
        }
        player = null
        queue = null
        parked = null
        error = null
        AudioPlaybackService.detach(bridge)
        AudioPlaybackService.stop(context)
        return handBack
    }

    private fun moveTo(next: AudioLaneQueue) {
        reportProgress(flush = true)
        closeCurrent()
        queue = next
        startAtMs = 0
        open(playing = true)
    }

    private fun open(playing: Boolean) {
        val q = queue ?: return
        val track = q.current
        playWhenResolved = playing
        error = null
        buffering = true
        resolveJob?.cancel()
        // ExoPlayer is bound to the main looper: resume there after the network call.
        resolveJob = scope.launch(Dispatchers.Main.immediate) {
            val s = try {
                resolve(track.request)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                buffering = false
                error = "音频加载失败，请重试"
                return@launch
            }
            if (queue?.current != track) {
                closeSession(s.sessionId)
                return@launch
            }
            attach(s, track)
        }
    }

    private fun attach(s: PlaySession, track: AudioTrack) {
        val core = client() ?: return
        session = s
        parked = null
        val p = player ?: newPlayer(context).also {
            it.addListener(listener)
            player = it
        }
        p.setMediaSource(coreMediaSource(core, s, track.metadata(s)), startAtMs)
        p.playWhenReady = playWhenResolved
        p.prepare()
        startProgressLoop()
        syncService()
    }

    private fun trackEnded() {
        reportProgress(finished = true, flush = true)
        val q = queue ?: return
        val moveOn = q.kind == AudioLaneKind.FEED || autoplayNext()
        val next = q.step(1)
        if (stopAtTrackEnd() || !moveOn || next == null) {
            player?.playWhenReady = false
            isPlaying = false
            syncService()
            return
        }
        moveTo(next)
    }

    private fun closeCurrent(keepPosition: Boolean = false) {
        resolveJob?.cancel()
        resolveJob = null
        progressJob?.cancel()
        progressJob = null
        session?.let { closeSession(it.sessionId) }
        session = null
        player?.let {
            it.playWhenReady = false
            it.stop()
            it.clearMediaItems()
        }
        if (!keepPosition) startAtMs = 0
        isPlaying = false
        buffering = false
    }

    private fun closeSession(id: String) {
        val core = client() ?: return
        if (id.isBlank()) return
        scope.launch { runCatching { core.closePlay(id) } }
    }

    private fun startProgressLoop() {
        progressJob?.cancel()
        progressJob = scope.launch {
            var ticks = 0
            while (isActive) {
                delay(1_000)
                if (++ticks % 15 == 0 && isPlaying) reportProgress()
            }
        }
    }

    /** Albums keep their place in the core's history, as the video player does; a listened feed does not. */
    private fun reportProgress(finished: Boolean = false, flush: Boolean = false) {
        val q = queue ?: return
        val s = session ?: return
        if (q.kind != AudioLaneKind.ALBUM) return
        val core = client() ?: return
        val pos = (positionMs() / 1000).toInt()
        val dur = (durationMs() / 1000).toInt()
        val base = q.current.card ?: MediaCard(source = s.source, id = s.id)
        val report = ProgressReport(
            sessionId = s.sessionId,
            source = s.source,
            id = s.id,
            episodeIndex = s.currentEpisodeIndex,
            ref = s.episodes.firstOrNull { it.index == s.currentEpisodeIndex }?.ref ?: 0,
            positionSec = pos,
            durationSec = dur,
            finished = finished,
            flush = flush,
            card = base.copy(
                title = s.title.ifEmpty { base.title },
                author = s.author.ifEmpty { base.author },
                cover = s.cover.ifEmpty { base.cover },
                durationSec = dur,
                progressSec = pos,
                episode = s.currentEpisodeIndex + 1,
                totalEpisodes = s.episodes.size.takeIf { it > 0 } ?: base.totalEpisodes,
            ),
        )
        scope.launch { runCatching { withContext(Dispatchers.IO) { core.reportProgress(report) } } }
    }

    /** The foreground service (and its MediaSession) runs while a track is loaded. */
    private fun syncService() {
        val q = queue ?: return
        if (session == null) return
        val track = q.current
        AudioPlaybackService.attach(bridge)
        AudioPlaybackService.startOrUpdate(
            context,
            track.title.ifBlank { session?.title.orEmpty() }.ifBlank { DEFAULT_TITLE },
            track.artist.ifBlank { track.album }.ifBlank { DEFAULT_SUBTITLE },
            player?.playWhenReady == true,
        )
    }

    /** Play and pause go through the lane, which resolves a parked track and reports progress. */
    private inner class LaneSessionPlayer(player: ExoPlayer) : StepSessionPlayer(player, { (queue?.step(it) != null) }, { skip(it) }) {
        override fun play() = this@PhoneAudioManager.play()
        override fun pause() = this@PhoneAudioManager.pause()
        override fun setPlayWhenReady(playWhenReady: Boolean) = if (playWhenReady) play() else pause()
        override fun stop() {
            this@PhoneAudioManager.stop()
        }
    }

    companion object {
        const val SEEK_BACK_MS = 15_000L
        const val SEEK_FORWARD_MS = 30_000L
        private const val DEFAULT_TITLE = "正在播放"
        private const val DEFAULT_SUBTITLE = "后台播放"
    }
}

/**
 * A player as the MediaSession sees it: next/previous step through a list of tracks or episodes
 * ([canStep] / [step]), seek back/forward are the wrapped player's increments, and [metadata],
 * when given, names what plays (a stream whose own media item carries none).
 */
@OptIn(UnstableApi::class)
internal open class StepSessionPlayer(
    player: Player,
    private val canStep: (Int) -> Boolean,
    private val step: (Int) -> Unit,
    private val metadata: (() -> MediaMetadata)? = null,
) : ForwardingPlayer(player) {
    override fun getAvailableCommands(): Player.Commands = super.getAvailableCommands().buildUpon()
        .add(Player.COMMAND_SEEK_TO_NEXT)
        .add(Player.COMMAND_SEEK_TO_NEXT_MEDIA_ITEM)
        .add(Player.COMMAND_SEEK_TO_PREVIOUS)
        .add(Player.COMMAND_SEEK_TO_PREVIOUS_MEDIA_ITEM)
        .add(Player.COMMAND_SEEK_BACK)
        .add(Player.COMMAND_SEEK_FORWARD)
        .build()

    override fun isCommandAvailable(command: Int): Boolean = availableCommands.contains(command)
    override fun hasNextMediaItem(): Boolean = canStep(1)
    override fun hasPreviousMediaItem(): Boolean = canStep(-1)
    override fun seekToNext() { if (canStep(1)) step(1) }
    override fun seekToNextMediaItem() { if (canStep(1)) step(1) }
    override fun seekToPrevious() { if (canStep(-1)) step(-1) else seekTo(0) }
    override fun seekToPreviousMediaItem() { if (canStep(-1)) step(-1) }
    override fun getMediaMetadata(): MediaMetadata = metadata?.invoke() ?: super.getMediaMetadata()
}

internal fun AudioTrack.metadata(s: PlaySession): MediaMetadata = MediaMetadata.Builder()
    .setTitle(title.ifBlank { s.subtitle.ifBlank { s.title } })
    .setArtist(artist.ifBlank { s.author })
    .setAlbumTitle(album.ifBlank { s.title })
    .apply { artworkUrl.takeIf { it.isNotBlank() }?.let { setArtworkUri(Uri.parse(it)) } }
    .build()

/** Ximalaya album episodes as lane tracks, from the session that is playing one of them. */
internal fun albumQueue(session: PlaySession, request: PlayRequest, origin: MediaCard?, artworkUrl: String): AudioLaneQueue {
    val album = session.title.ifBlank { origin?.title.orEmpty() }
    val artist = session.author.ifBlank { origin?.author.orEmpty() }
    if (session.episodes.isEmpty()) {
        return AudioLaneQueue(
            AudioLaneKind.ALBUM,
            listOf(AudioTrack(request, session.subtitle.ifBlank { album }, artist, album, artworkUrl, origin)),
            0,
        )
    }
    val tracks = session.episodes.map { ep ->
        AudioTrack(
            request.copy(episodeIndex = ep.index, episodeId = ep.id),
            ep.title.ifBlank { "第 ${ep.index + 1} 集" },
            artist,
            album,
            artworkUrl,
            origin,
        )
    }
    val at = session.episodes.indexOfFirst { it.index == session.currentEpisodeIndex }.coerceAtLeast(0)
    return AudioLaneQueue(AudioLaneKind.ALBUM, tracks, at)
}

/** A short feed's videos as lane tracks (听抖音 / 听音频): live rooms and dramas are left out. */
internal fun feedQueue(
    cards: List<MediaCard>,
    index: Int,
    feedKey: String?,
    request: (MediaCard) -> PlayRequest,
    artwork: (MediaCard) -> String,
): AudioLaneQueue? {
    val playable = cards.filter { listenTitleFor(it) != null }
    val current = cards.getOrNull(index) ?: return null
    val at = playable.indexOf(current).takeIf { it >= 0 } ?: return null
    val label = listenTitleFor(current).orEmpty()
    val tracks = playable.map { AudioTrack(request(it), it.title.ifBlank { label }, it.author, label, artwork(it), it) }
    return AudioLaneQueue(AudioLaneKind.FEED, tracks, at, feedKey)
}

/** 听抖音 for Douyin, 听音频 for TikTok; nothing for live rooms or other sources (iOS `listenTitle(for:)`). */
internal fun listenTitleFor(card: MediaCard): String? = when {
    card.isLive -> null
    card.source == Mode.DOUYIN -> "听抖音"
    card.source == Mode.TIKTOK -> "听音频"
    else -> null
}

@OptIn(UnstableApi::class)
private fun lanePlayer(context: Context): ExoPlayer = ExoPlayer.Builder(context)
    .setAudioAttributes(
        AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_SPEECH).build(),
        true,
    )
    .setHandleAudioBecomingNoisy(true)
    .setWakeMode(C.WAKE_MODE_NETWORK)
    .setSeekBackIncrementMs(PhoneAudioManager.SEEK_BACK_MS)
    .setSeekForwardIncrementMs(PhoneAudioManager.SEEK_FORWARD_MS)
    .waitForSlowCodecRelease(context)
    .build()
    .also {
        // Sound only: no video decoder for a listened short video.
        it.trackSelectionParameters = it.trackSelectionParameters.buildUpon().setTrackTypeDisabled(C.TRACK_TYPE_VIDEO, true).build()
    }
