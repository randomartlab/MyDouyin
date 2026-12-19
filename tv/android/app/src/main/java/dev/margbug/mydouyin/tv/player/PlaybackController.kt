package dev.margbug.mydouyin.tv.player

import android.content.Context
import android.os.SystemClock
import android.util.Log
import androidx.annotation.OptIn
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.Format
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.VideoSize
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.DefaultLoadControl
import androidx.media3.exoplayer.DefaultRenderersFactory
import androidx.media3.exoplayer.ExoPlaybackException
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.audio.DefaultAudioSink
import androidx.media3.exoplayer.dash.DashMediaSource
import androidx.media3.exoplayer.hls.HlsMediaSource
import androidx.media3.exoplayer.mediacodec.MediaCodecSelector
import androidx.media3.exoplayer.source.MediaSource
import androidx.media3.exoplayer.source.MergingMediaSource
import androidx.media3.exoplayer.source.ProgressiveMediaSource
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.DanmakuItem
import dev.margbug.mydouyin.tv.core.DanmakuMode
import dev.margbug.mydouyin.tv.core.DanmakuPage
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.ProgressReport
import dev.margbug.mydouyin.tv.core.StreamType
import dev.margbug.mydouyin.tv.core.SubtitleTrack
import dev.margbug.mydouyin.tv.core.TvSettings
import dev.margbug.mydouyin.tv.core.isDouyinShortVideo
import dev.margbug.mydouyin.tv.core.legacyAmlogic
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import okhttp3.WebSocket
import okhttp3.WebSocketListener

/** [this] with the episodes whose ids are in [ids] marked played through (#773). */
internal fun List<Episode>.withWatched(ids: Set<String>): List<Episode> =
    if (none { !it.watched && it.id in ids }) this
    else map { if (!it.watched && it.id in ids) it.copy(watched = true) else it }

internal val PlaySession.watchedEpisodeIds: Set<String>
    get() = episodes.filter { it.watched }.mapTo(HashSet()) { it.id }

/**
 * [this], resolved after [previous] of the same series, keeping the episodes [previous] saw played
 * through: a prefetched next episode was resolved before its predecessor ended (#773).
 */
internal fun PlaySession.keepingWatchedFrom(previous: PlaySession?): PlaySession =
    if (previous == null || previous.source != source || previous.id != id) this
    else copy(episodes = episodes.withWatched(previous.watchedEpisodeIds))

internal val PlaySession?.needsAmlogicHevcWorkaround: Boolean
    get() = this != null && source == Mode.HONGGUO && legacyAmlogic &&
        when (videoCodec.trim().lowercase().replace("h.265", "h265").substringBefore('.')) {
            "bytevc1", "hevc", "h265", "hvc1", "hev1" -> true
            else -> false
        }

// This decoder can start successfully and still output corrupt frames (#734).
// Keep it as a last resort for firmware without a second HEVC decoder.
@OptIn(UnstableApi::class)
internal fun amlogicCodecSelector(delegate: MediaCodecSelector) = MediaCodecSelector { mime, secure, tunneling ->
    val codecs = delegate.getDecoderInfos(mime, secure, tunneling)
    if (mime != MimeTypes.VIDEO_H265 || secure || tunneling) codecs
    else codecs.sortedBy { it.name.equals("OMX.amlogic.hevc.decoder.awesome", ignoreCase = true) }
}

/**
 * Owns the single ExoPlayer. TV SoCs allow one or two hardware decoders, so [suspend] (Activity
 * onStop) releases the player and its MediaCodecs outright, and [resume] (onStart) rebuilds it at
 * the saved position without the user noticing.
 */
@OptIn(UnstableApi::class)
class PlaybackController(
    private val context: Context,
    private val scope: CoroutineScope,
    private val client: () -> CoreClient?,
    private val settings: () -> TvSettings,
    /** Playback reached the end (or the outro to skip): the owner picks what plays next. */
    private val onEnded: () -> Unit,
    /** Live stream hit a playback error: return true if the owner took over recovery (downgrade/reconnect). */
    private val onLiveError: (PlaybackException) -> Boolean = { false },
    /** Live stream suffered chronic buffering stalls after rendering frames: return true if the owner downgraded. */
    private val onLiveStall: () -> Boolean = { false },
    private val clockMs: () -> Long = { SystemClock.uptimeMillis() },
    /** The notification's 上一个 (-1) / 下一个 (+1) during background video: the owner steps the feed or episodes. */
    private val onSkip: (Int) -> Unit = {},
    /**
     * An on-demand stream failed to decode again after a rebuild, or at once when it is beyond every
     * decoder (#930): return true if the owner switched to a quality the device can decode (#763).
     * The argument is the failed video's lines (its short side) when known, for a 智能 pick that
     * names none.
     */
    private val onVodDecodeFailure: (failedLines: Int?) -> Boolean = { false },
    /** YouTube 空降助手 (#758): whether playing into a sponsor, intro or outro SponsorBlock marked skips it. */
    private val youtubeSponsorBlock: () -> Boolean = { false },
    /** Whether this is a TV, whose old MediaTek decoders garble portrait 1080P without failing (#1030). */
    private val isTv: Boolean = false,
) {
    var player: ExoPlayer? by mutableStateOf(null)
        private set
    var session: PlaySession? by mutableStateOf(null)
        private set
    var request: PlayRequest? by mutableStateOf(null)
        private set
    var isPlaying by mutableStateOf(false)
        private set
    var buffering by mutableStateOf(false)
        private set
    /** True between starting a video/episode switch and [open] receiving the resolved session (#265). */
    var switching by mutableStateOf(false)
        private set
    /** True once the active session has rendered its first video frame, or playback has advanced past it (#265). */
    var renderedFirstFrame by mutableStateOf(false)
        private set
    /**
     * True during an in-series episode handoff after a frame of that series has rendered (#492).
     * Holds the previous episode's frame on the surface without flashing the series poster cover.
     */
    var preserveSeriesFrame by mutableStateOf(false)
        private set
    var error: String? by mutableStateOf(null)
        private set
    /** A manual pick lasts for this title, including episode and quality changes. */
    private var speedOverride by mutableStateOf<Float?>(null)
    val speed: Float
        get() = if (session?.isLive == true) 1f else speedOverride ?: normalizeDefaultSpeed(settings().defaultSpeed)
    /** A held 2× (long press, held →) plays over [speed] and hands back to it on release. */
    var boosted by mutableStateOf(false)
        private set
    internal val rate: Float get() = if (boosted) BOOST_SPEED else speed
    private var placeholderAspect by mutableFloatStateOf(16f / 9f)
    internal var measuredAspect by mutableStateOf<Float?>(null)
        private set
    val videoAspect: Float get() = measuredAspect ?: placeholderAspect
    internal var manualLandscape by mutableStateOf<Boolean?>(null)
    /** 锁定横屏 (#1021): a turn to landscape by hand outlives the swipe to the next video, until 竖屏 or the player closes. */
    internal var landscapeLocked by mutableStateOf(false)
        private set

    /** Turns the touch player by hand; leaving landscape also lifts [landscapeLocked]. */
    internal fun turnLandscape(on: Boolean) {
        manualLandscape = on
        if (!on) landscapeLocked = false
    }

    /** Holds landscape across videos, or lets the next one choose again. */
    internal fun lockLandscape(on: Boolean) {
        landscapeLocked = on
        if (on) manualLandscape = true
    }
    var cues: CueTrack? by mutableStateOf(null)
        private set
    var subtitleId: String? by mutableStateOf(null)
        private set

    val danmaku = DanmakuScheduler()
    /** The live room's newest chat lines (at most [MAX_LIVE_CHAT]) for the phone player's 弹幕 tab. */
    var liveChatItems by mutableStateOf<List<DanmakuItem>>(emptyList())
        private set
    /** The VOD danmaku fetched so far, for the short feed's 弹幕 tab (#1019). */
    var vodDanmaku by mutableStateOf(VodDanmaku())
        private set
    /** Texts of live comments sent here, whose echo from the room is left out once (#864). */
    private val liveEchoes = ArrayDeque<String>()
    /**
     * 后台听视频: the phone player keeps a video's sound playing after the app leaves the screen.
     * Only the phone sets it; TV keeps tearing down its hardware decoders on onStop.
     */
    var backgroundVideoAudio: Boolean
        get() = backgroundVideoAudioState
        set(on) {
            backgroundVideoAudioState = on
            // The CPU and Wi-Fi must stay awake to keep streaming with the screen off.
            session?.let { s -> player?.setWakeMode(wakeModeFor(s)) }
        }
    private var backgroundVideoAudioState by mutableStateOf(false)
    private var appliedBlockRules: List<String>? = null
    private var resumeAtMs = 0L
    private var resumePlaying = true
    private var firstFrameAnchorMs = 0L
    private var progressJob: Job? = null
    private var firstFrameJob: Job? = null
    private var liveSocket: WebSocket? = null
    private val loadedSegments = HashSet<Int>()
    private var endedFired = false
    /** True while paused by the sleep timer, so [suspend] tears down instead of keeping audio alive. */
    private var pausedForSleep = false
    /** True while [MainActivity.onStop] left pure-audio Ximalaya playback running in the background. */
    private var suspendedInBackground = false
    private var audioServiceRunning = false
    private var lastAudioNotifTitle = ""
    private var lastAudioNotifSubtitle = ""
    private var lastAudioNotifPlaying = false
    /** Core session ID that has not yet been torn down with `DELETE /api/v1/play/{id}` (#468). */
    private var activeCoreSessionId: String? = null
    private val liveStallTracker = LiveStallTracker()
    private var behindLiveWindowRecoveries = 0
    private var lastBehindLiveWindowAtMs = Long.MIN_VALUE

    private val serviceBridge = object : AudioPlaybackService.ControlBridge {
        override fun togglePlayPause() = this@PlaybackController.togglePlayPause()
        override fun stopFromNotification() = this@PlaybackController.stopFromNotification()
        override fun skip(step: Int) = onSkip(step)
    }

    private val listener = object : Player.Listener {
        override fun onIsPlayingChanged(playing: Boolean) {
            if (!switching) isPlaying = playing
            syncAudioService()
        }
        override fun onPlayWhenReadyChanged(playWhenReady: Boolean, reason: Int) {
            if (!switching && !playWhenReady) isPlaying = false
            // The end of an episode with the next one queued behind it ([queueNext]).
            if (!switching && reason == Player.PLAY_WHEN_READY_CHANGE_REASON_END_OF_MEDIA_ITEM) fireEnded()
            syncAudioService()
        }
        override fun onPlaybackStateChanged(state: Int) {
            if (switching) return
            buffering = state == Player.STATE_BUFFERING
            if (state == Player.STATE_ENDED) fireEnded()
            checkLiveStall(state, player?.playWhenReady == true)
            syncAudioService()
        }
        override fun onRenderedFirstFrame() {
            onFirstFrameRendered()
        }
        override fun onPlayerError(e: PlaybackException) {
            handlePlayerError(e)
        }
        override fun onVideoSizeChanged(size: VideoSize) = onVideoSize(size)
    }

    /** Takes [listener]'s place on a player being released, whose errors belong to no session. */
    private val releaseWatch = object : Player.Listener {
        override fun onPlayerError(e: PlaybackException) = diagnostics.record(e)
    }

    /** The card the user opened; its author id and badge go into progress reports. */
    private var origin: MediaCard? = null

    /** Stops the current stream at once while the next video or episode is being resolved (#265). */
    fun prepareSwitch(targetCard: MediaCard? = null) {
        val keepAudioService = audioServiceRunning && (suspendedInBackground ||
            session?.source == Mode.XIMALAYA && (targetCard == null || targetCard.source == Mode.XIMALAYA))
        if (!switching && !endedFired) reportProgress(flush = true)
        progressJob?.cancel()
        firstFrameJob?.cancel()
        firstFrameJob = null
        closeLive()
        closeCoreSession()
        danmaku.clear()
        vodDanmaku = VodDanmaku()
        liveChatItems = emptyList()
        liveEchoes.clear()
        loadedSegments.clear()
        switching = true
        pausedForSleep = false
        renderedFirstFrame = false
        preserveSeriesFrame = false
        buffering = true
        error = null
        endedFired = false
        resetLiveRecovery()
        placeholderAspect = targetCard?.let { expectedAspectFor(it) } ?: videoAspect
        // A queued card can repeat the same video ID. Restore orientation before it resolves.
        if (targetCard != null && session?.isDouyinShortVideo == true && !landscapeLocked) manualLandscape = null
        measuredAspect = null
        player?.let { p ->
            p.playWhenReady = false
            p.stop()
            p.clearMediaItems()
            p.pauseAtEndOfMediaItems = false
        }
        queuedSessionId = null
        isPlaying = false
        if (!keepAudioService) stopAudioService()
    }

    /** True when switching episodes within the currently visible multi-episode video series (#492). */
    internal fun canSeamlessEpisodeSwitch(): Boolean {
        val s = session ?: return false
        return s.episodes.size > 1 &&
            s.source != Mode.XIMALAYA &&
            (renderedFirstFrame || preserveSeriesFrame)
    }

    /**
     * Stop loading and decoding while keeping the surface and last series frame (#492).
     */
    fun prepareEpisodeSwitch() {
        if (!canSeamlessEpisodeSwitch()) {
            prepareSwitch()
            return
        }
        if (!switching && !endedFired) reportProgress(flush = true)
        progressJob?.cancel()
        firstFrameJob?.cancel()
        firstFrameJob = null
        closeLive()
        danmaku.clear()
        vodDanmaku = VodDanmaku()
        loadedSegments.clear()
        switching = true
        preserveSeriesFrame = true
        pausedForSleep = false
        renderedFirstFrame = false
        buffering = true
        error = null
        endedFired = false
        resetLiveRecovery()
        player?.let { p ->
            p.playWhenReady = false
            if (p.isCommandAvailable(Player.COMMAND_STOP)) p.stop()
        }
        closeCoreSession()
        isPlaying = false
    }

    /** Ends a pending switch when resolving the next stream fails, keeping the error visible on stage. */
    fun failSwitch(message: String) {
        if (!switching) return
        switching = false
        buffering = false
        error = message
        stopAudioService()
    }

    /** Starts [session]. [startAtSec] overrides the session's resume point (handoff, route/quality switch). */
    fun open(session: PlaySession, request: PlayRequest, startAtSec: Int? = null, origin: MediaCard? = null) {
        if (!switching && !endedFired) reportProgress(flush = true)
        // Media3 fixes the codec selector when the player is built.
        if (this.session.needsAmlogicHevcWorkaround != session.needsAmlogicHevcWorkaround ||
            builtSoftwareVideo != session.decodesInSoftware
        ) {
            player?.let(::releasePlayer)
            player = null
        }
        applyOpenedState(session, request, startAtSec, origin)
        val p = player ?: build()
        prepare(p, session)
        loadOverlays(session)
        startProgressLoop()
        if (!renderedFirstFrame) startFirstFrameFallback(session.sessionId)
        syncAudioService()
    }

    internal fun applyOpenedState(session: PlaySession, request: PlayRequest, startAtSec: Int? = null, origin: MediaCard? = null) {
        val previous = this.session
        val previousCoreId = activeCoreSessionId
        val nextCoreId = session.sessionId.takeIf { it.isNotBlank() }
        activeCoreSessionId = nextCoreId
        if (previousCoreId != null && previousCoreId != nextCoreId) {
            closeCoreSession(previousCoreId)
        }
        val sameItem = previous != null &&
            previous.source == session.source &&
            previous.id == session.id
        val sameEpisode = sameItem && previous.currentEpisodeIndex == session.currentEpisodeIndex
        val keepRendered = !switching &&
            renderedFirstFrame &&
            sameEpisode &&
            (!session.isLive || previous.streamUrl == session.streamUrl)
        val keepSeriesFrame = sameItem &&
            previous.episodes.size > 1 &&
            session.episodes.size > 1 &&
            session.source != Mode.XIMALAYA &&
            !keepRendered &&
            (renderedFirstFrame || preserveSeriesFrame)
        if (!sameItem || session.isLive) {
            speedOverride = null
            boosted = false
        }
        if (!sameItem) {
            sponsorDone.clear()
            sponsorSkip = null
        }
        val sameHongguoDrama = sameItem && session.source == Mode.HONGGUO
        if (!sameEpisode && !sameHongguoDrama && !landscapeLocked) manualLandscape = null
        measuredAspect = null
        this.session = session.keepingWatchedFrom(previous)
        this.request = request
        if (origin != null && origin.source == session.source && origin.id == session.id) this.origin = origin
        else if (this.origin?.id != session.id) this.origin = null
        switching = false
        pausedForSleep = false
        renderedFirstFrame = keepRendered
        preserveSeriesFrame = keepSeriesFrame
        error = null
        endedFired = false
        behindLiveWindowRecoveries = 0
        lastBehindLiveWindowAtMs = Long.MIN_VALUE
        liveStallTracker.reset(clearCooldown = !sameItem)
        placeholderAspect = session.aspectRatio.takeIf { it > 0f }
            ?: this.origin?.let { expectedAspectFor(it) }
            ?: if (session.isVertical) Aspect.VERTICAL.ratio else Aspect.LANDSCAPE.ratio
        var start = if (session.isLive) 0 else (startAtSec ?: session.resumePositionSec)
        if (!session.isLive && settings().skipIntroOutro && session.skipIntroSec > 0 && start < session.skipIntroSec) start = session.skipIntroSec
        resumeAtMs = start * 1000L
        firstFrameAnchorMs = resumeAtMs
        resumePlaying = true
    }

    fun close() {
        if (!switching && !endedFired) reportProgress(flush = true)
        backgroundHold?.cancel()
        backgroundHold = null
        progressJob?.cancel()
        firstFrameJob?.cancel()
        firstFrameJob = null
        closeLive()
        closeCoreSession()
        stopAudioService()
        AudioPlaybackService.detach(serviceBridge)
        player?.let(::releasePlayer)
        player = null
        queuedSessionId = null
        session = null
        measuredAspect = null
        manualLandscape = null
        landscapeLocked = false
        request = null
        origin = null
        switching = false
        pausedForSleep = false
        suspendedInBackground = false
        renderedFirstFrame = false
        preserveSeriesFrame = false
        firstFrameAnchorMs = 0L
        isPlaying = false
        buffering = false
        error = null
        cues = null
        danmaku.clear()
        vodDanmaku = VodDanmaku()
        liveChatItems = emptyList()
        liveEchoes.clear()
        speedOverride = null
        boosted = false
        resetLiveRecovery()
    }

    internal fun resetLiveRecovery() {
        behindLiveWindowRecoveries = 0
        lastBehindLiveWindowAtMs = Long.MIN_VALUE
        liveStallTracker.reset(clearCooldown = true)
    }

    internal val diagnostics = PlaybackDiagnostics { session }
    private var recoveredSessionId: String? = null
    private var timeoutRecoveredSessionId: String? = null

    private fun onVodCodecOrFreezeError(
        s: PlaySession,
        reason: String,
        failed: Format? = player?.videoFormat,
        beyondDevice: Boolean = false,
    ): Boolean {
        if (player == null || s.isLive || s.source == Mode.XIMALAYA) return false
        // Software decoding was the way to keep the quality (#1030); failing too, the quality goes.
        if (builtSoftwareVideo && s.decodesInSoftware) return softwareDecodeFailed(s, reason, failed)
        // A format past every decoder's declared profile or level fails the same way on a fresh
        // player, as High@5.2 AVC on MTK tablets (#930): step down at once instead.
        if (!beyondDevice && recoveredSessionId != s.sessionId) {
            recoveredSessionId = s.sessionId
            return rebuildPlayer(s, "codec_recovery $reason")
        }
        // Media3 already tried every decoder for this format, so the rebuild failing too means the
        // stream is beyond this device, as 1080P High@5.1 AVC on old Amlogic boxes (#763).
        if (!onVodDecodeFailure(failed?.lines())) return false
        diagnostics.record("quality_fallback $reason")
        return true
    }

    /**
     * The decoder took a stream at a size it does not declare, or is the Sony BRAVIA's MTK AVC decoder on
     * portrait 1080P, and garbles it rather than failing (#1030). The same quality goes to a software
     * decoder, which lays the frame out right, as other TV clients' software decoding does. Only when
     * that fails, falls behind or is not there does it step down, as for a stream beyond every decoder,
     * to the finest quality below ([softwareDecodeFailed]). Each step goes into the diagnostics with why.
     */
    internal fun onDecoderSizeUnsupported(decoderName: String, format: Format, reason: String) {
        val s = session ?: return
        if (switching) return
        val what = "$decoderName ${format.width}×${format.height}"
        diagnostics.record("decoder_size_unsupported $what ($reason)")
        if (s.isLive || s.source == Mode.XIMALAYA) return
        if (!s.decodesInSoftware) {
            // It stays for the title's later episodes; the next title starts on hardware again.
            softwareVideoTitle = s.titleKey
            rebuildPlayer(s, "decoder_software_fallback $what")
            return
        }
        // The software player is still being built: this is the old player's last word.
        if (!builtSoftwareVideo) return
        // Built software-first and still on this decoder: no software decoder takes the stream.
        softwareDecodeFailed(s, "SOFTWARE_DECODER_UNAVAILABLE", format)
    }

    /**
     * Software decoding of [s] failed, fell behind or is not there (#1030): back to hardware at the finest
     * lower quality, which later titles from the source start at. With nothing lower, software stays, the
     * best this device does, and false says nothing changed.
     */
    private fun softwareDecodeFailed(s: PlaySession, reason: String, failed: Format?): Boolean {
        diagnostics.record("software_decode_failed $reason")
        softwareVideoTitle = null
        if (onVodDecodeFailure(failed?.lines())) {
            diagnostics.record("quality_fallback $reason")
            return true
        }
        softwareVideoTitle = s.titleKey
        return false
    }

    private val softwareLag = SoftwareDecodeLag()

    /** The title ([titleKey]) whose video decodes in software because hardware garbles it (#1030). */
    private var softwareVideoTitle: String? = null
    /** Whether the player was built with software video decoders first. */
    private var builtSoftwareVideo = false
    internal val PlaySession?.decodesInSoftware: Boolean get() = this != null && softwareVideoTitle == titleKey
    private val PlaySession.titleKey: String get() = "${source.id}|$id"

    /** Releases the player and its codecs and starts [s] again where it stopped. */
    private fun rebuildPlayer(s: PlaySession, event: String, play: Boolean? = null): Boolean {
        val p = player ?: return false
        buffering = true
        error = null
        // Finish dispatching Media3's error/idle callbacks before releasing the old player.
        scope.launch(Dispatchers.Main) {
            if (switching || player !== p || session?.sessionId != s.sessionId) return@launch
            resumeAtMs = p.currentPosition.coerceAtLeast(0)
            resumePlaying = play ?: p.playWhenReady
            diagnostics.record("$event @${resumeAtMs}ms")
            // A rebuild while the next episode of the series loads keeps the series' frame state: the
            // stage stays dark with its loading pill instead of flashing the series poster (#1028).
            val seriesFrame = preserveSeriesFrame
            releasePlayer(p)
            player = null
            resume()
            preserveSeriesFrame = seriesFrame
        }
        return true
    }

    /**
     * Every player goes through here, before the next one is built. A release that outlasts its
     * timeout reports ERROR_CODE_TIMEOUT to the listeners still on the player: that is the old
     * player going away, not the session on stage failing (#1054). The old codec lets go of the
     * surface first, so a new player on the same view does not find it still connected (#930).
     */
    private fun releasePlayer(p: ExoPlayer) {
        p.removeListener(listener)
        p.addListener(releaseWatch)
        p.clearVideoSurface()
        p.release()
    }

    internal fun handlePlayerError(e: PlaybackException) {
        if (switching) return
        player?.let(diagnostics::sample)
        diagnostics.record(e)
        val s = session
        // A codec that took too long to let go of a surface stopped the player (#1054): a fresh one
        // starts the stream again once, and a second timeout leaves a retryable error.
        if (s != null && e.errorCode == PlaybackException.ERROR_CODE_TIMEOUT && timeoutRecoveredSessionId != s.sessionId) {
            timeoutRecoveredSessionId = s.sessionId
            if (rebuildPlayer(s, "timeout_recovery")) return
        }
        if (s != null && !s.isLive) {
            when (e.errorCode) {
                PlaybackException.ERROR_CODE_DECODING_FAILED,
                PlaybackException.ERROR_CODE_DECODER_INIT_FAILED,
                PlaybackException.ERROR_CODE_DECODING_RESOURCES_RECLAIMED -> {
                    val video = (e as? ExoPlaybackException)
                        ?.takeIf { it.type == ExoPlaybackException.TYPE_RENDERER && MimeTypes.isVideo(it.rendererFormat?.sampleMimeType) }
                    val failed = video?.rendererFormat ?: player?.videoFormat
                    val beyondDevice = video?.rendererFormatSupport == C.FORMAT_EXCEEDS_CAPABILITIES
                    if (onVodCodecOrFreezeError(s, e.errorCodeName, failed, beyondDevice)) return
                }
            }
        }
        if (s?.isLive == true) {
            if (e.errorCode == PlaybackException.ERROR_CODE_BEHIND_LIVE_WINDOW) {
                val now = clockMs()
                if (lastBehindLiveWindowAtMs != Long.MIN_VALUE && now - lastBehindLiveWindowAtMs > BEHIND_LIVE_WINDOW_RESET_MS) {
                    behindLiveWindowRecoveries = 0
                }
                if (behindLiveWindowRecoveries < MAX_BEHIND_LIVE_WINDOW_RECOVERIES) {
                    behindLiveWindowRecoveries++
                    diagnostics.record("live_recovery ${e.errorCodeName}")
                    lastBehindLiveWindowAtMs = now
                    error = null
                    buffering = true
                    player?.let { p ->
                        p.seekToDefaultPosition()
                        p.prepare()
                        p.play()
                    }
                    syncAudioService()
                    return
                }
            }
            if (onLiveError(e)) {
                diagnostics.record("live_recovery ${e.errorCodeName}")
                error = null
                buffering = true
                syncAudioService()
                return
            }
        }
        error = "播放失败：${e.errorCodeName}"
        syncAudioService()
    }

    internal fun checkLiveStall(playbackState: Int, playWhenReady: Boolean, nowMs: Long = clockMs()): Boolean {
        val triggered = liveStallTracker.observe(
            state = playbackState,
            isLive = session?.isLive == true,
            playWhenReady = playWhenReady,
            switching = switching,
            hasRenderedFirstFrame = renderedFirstFrame,
            nowMs = nowMs,
        )
        if (!triggered) return false
        return onLiveStall()
    }

    /**
     * Pure-audio Ximalaya uses no hardware video decoder, so it stays alive across onStop (#463);
     * a video does too when 后台播放 (#752) is on while playing or while the phone's
     * [backgroundVideoAudio] toggle is active.
     */
    internal fun shouldKeepAliveOnSuspend(): Boolean {
        val p = player ?: return false
        val s = session ?: return false
        if (error != null || pausedForSleep) return false
        return s.source == Mode.XIMALAYA || backgroundVideoAudio || (settings().backgroundPlayback && p.playWhenReady)
    }

    /** A video playing on with the app off screen decodes no frames and keeps the network awake (#752). */
    private fun applyBackgroundState(p: ExoPlayer, s: PlaySession) {
        val soundOnly = suspendedInBackground && s.source != Mode.XIMALAYA
        val params = p.trackSelectionParameters
        if ((C.TRACK_TYPE_VIDEO in params.disabledTrackTypes) != soundOnly) {
            p.trackSelectionParameters = params.buildUpon().setTrackTypeDisabled(C.TRACK_TYPE_VIDEO, soundOnly).build()
        }
        p.setWakeMode(if (s.source == Mode.XIMALAYA || soundOnly || backgroundVideoAudio) C.WAKE_MODE_NETWORK else C.WAKE_MODE_NONE)
    }

    private fun wakeModeFor(s: PlaySession) =
        if (s.source == Mode.XIMALAYA || backgroundVideoAudio) C.WAKE_MODE_NETWORK else C.WAKE_MODE_NONE

    /**
     * Activity onStop: free video decoders, keep pure-audio Ximalaya running in the background, or
     * hold an on-demand video paused for [backgroundHoldMs] when the caller allows it (#1067).
     */
    fun suspend(backgroundHoldMs: Long = 0L) {
        val p = player
        if (shouldKeepAliveOnSuspend()) {
            suspendedInBackground = true
            if (p != null) {
                resumeAtMs = p.currentPosition
                resumePlaying = p.playWhenReady
                if (!switching) reportProgress(flush = true)
                session?.let { applyBackgroundState(p, it) }
            }
            syncAudioService()
            return
        }
        suspendedInBackground = false
        stopAudioService()
        if (p != null) {
            resumeAtMs = p.currentPosition
            resumePlaying = p.playWhenReady
            if (!switching) reportProgress(flush = true)
            if (backgroundHoldMs > 0 && shouldHoldOnSuspend()) return holdInBackground(p, backgroundHoldMs)
        }
        releaseForBackground()
    }

    /** Frees the player, its decoders and the core session, for [resume] to open the title again. */
    private fun releaseForBackground() {
        player?.let { p ->
            releasePlayer(p)
            player = null
            renderedFirstFrame = false
            preserveSeriesFrame = false
        }
        progressJob?.cancel()
        firstFrameJob?.cancel()
        firstFrameJob = null
        closeLive()
        closeCoreSession()
    }

    /**
     * The background hold (#1067): a phone leaving an on-demand video for a moment keeps its player,
     * buffer and core session, paused, so coming back plays on at once instead of a
     * fresh `POST /api/v1/play`, a new buffer and seconds of spinner. The view model asks for it on a
     * phone only: a TV frees its one or two hardware decoders at once as before and a low-RAM phone
     * keeps its memory. A live room never holds a stream that would be stale. Paused, the player
     * loads at most up to its buffer target (30 s, 32 MB) and then nothing until the hold ends.
     */
    private var backgroundHold: Job? = null
    internal val heldInBackground: Boolean get() = backgroundHold != null

    internal fun shouldHoldOnSuspend(): Boolean {
        val s = session ?: return false
        return player != null && !s.isLive && s.source != Mode.XIMALAYA && error == null && !pausedForSleep && !switching
    }

    private fun holdInBackground(p: ExoPlayer, holdMs: Long) {
        p.playWhenReady = false
        isPlaying = false
        progressJob?.cancel()
        firstFrameJob?.cancel()
        firstFrameJob = null
        diagnostics.record("background_hold @${resumeAtMs}ms")
        backgroundHold?.cancel()
        backgroundHold = scope.launch(Dispatchers.Main) {
            delay(holdMs)
            backgroundHold = null
            diagnostics.record("background_hold_expired")
            releaseForBackground()
        }
    }

    /** Ends the hold now, as the system runs short of memory: the title opens again on [resume]. */
    fun releaseBackgroundHold() {
        val hold = backgroundHold ?: return
        hold.cancel()
        backgroundHold = null
        diagnostics.record("background_hold_released")
        releaseForBackground()
    }

    /**
     * When [suspend] tore down the core's PlayScope on `onStop`, returning to the foreground needs
     * a fresh `POST /api/v1/play` rather than re-preparing the closed session's stream URL.
     */
    internal fun reopenRequestAfterSuspend(): Pair<PlayRequest, Int?>? {
        val s = session ?: return null
        val r = request ?: return null
        if (player != null || activeCoreSessionId != null) return null
        val startAtSec = if (s.isLive) null else (resumeAtMs / 1000).toInt()
        return r to startAtSec
    }

    /** Activity onStart: rebuild the player if a session was torn down, or keep background audio running. */
    fun resume() {
        suspendedInBackground = false
        val s = session ?: return
        val held = backgroundHold?.also { it.cancel() } != null
        backgroundHold = null
        player?.let { p ->
            applyBackgroundState(p, s)
            if (held) {
                diagnostics.record("background_hold_resumed")
                p.playWhenReady = resumePlaying
                startProgressLoop()
                if (!renderedFirstFrame) startFirstFrameFallback(s.sessionId)
            }
            syncAudioService()
            return
        }
        renderedFirstFrame = false
        preserveSeriesFrame = false
        firstFrameAnchorMs = resumeAtMs
        prepare(build(), s)
        if (s.danmaku.mode == DanmakuMode.LIVE) openLiveDanmaku(s)
        startProgressLoop()
        startFirstFrameFallback(s.sessionId)
        syncAudioService()
    }

    internal fun onVideoSize(size: VideoSize) {
        if (switching || session == null) return
        resolveMeasuredVideoAspect(size, session)?.let { measuredAspect = it }
    }

    internal fun onFirstFrameRendered() {
        if (switching || session == null) return
        // Two consecutive items can have identical dimensions and no size-change callback.
        if (measuredAspect == null) player?.videoSize?.let(::onVideoSize)
        renderedFirstFrame = true
        preserveSeriesFrame = false
        firstFrameJob?.cancel()
        firstFrameJob = null
    }

    internal fun checkFirstFrameFallback(isPlayingNow: Boolean, playbackState: Int, currentPositionMs: Long): Boolean {
        if (renderedFirstFrame || switching || session == null) return renderedFirstFrame
        if (!isPlayingNow || playbackState != Player.STATE_READY) return false
        if (currentPositionMs < firstFrameAnchorMs) firstFrameAnchorMs = currentPositionMs
        if (currentPositionMs - firstFrameAnchorMs >= FIRST_FRAME_FALLBACK_ADVANCE_MS) {
            onFirstFrameRendered()
            return true
        }
        return false
    }

    /** Reflects a like/collect/follow result in the open session. */
    fun updateActions(actions: dev.margbug.mydouyin.tv.core.PlayActions) {
        session = session?.copy(actions = actions)
    }

    fun togglePlayPause() {
        val p = player ?: return
        val s = session
        // Play on a failed or stalled on-demand stream starts it again instead of toggling a dead
        // player (#735). A switch that failed to resolve leaves the old player stopped: not that one.
        val playerFailed = p.playerError != null || p.playbackState != Player.STATE_IDLE
        if (error != null && playerFailed && s != null && !s.isLive && rebuildPlayer(s, "manual_retry", play = true)) return
        val next = !p.playWhenReady
        if (next) pausedForSleep = false
        p.playWhenReady = next
        if (!next) {
            isPlaying = false
            if (!switching && !endedFired) reportProgress(flush = true)
        }
        syncAudioService()
    }

    fun playWhenReady(playing: Boolean) {
        if (playing) pausedForSleep = false
        player?.playWhenReady = playing
        if (!playing) {
            isPlaying = false
            if (!switching && !endedFired) reportProgress(flush = true)
        }
        syncAudioService()
    }

    /** Pauses playback for the sleep timer and prevents lifecycle resume from restarting audio. */
    fun pauseForSleep() {
        pausedForSleep = true
        resumePlaying = false
        boosted = false
        player?.let {
            it.setPlaybackSpeed(speed)
            it.playWhenReady = false
        }
        isPlaying = false
        if (!switching && !endedFired) reportProgress(flush = true)
        stopAudioService()
    }

    /** Resumes playback if a stream was paused mid-play by the sleep timer (not after episode end). */
    fun resumeFromSleep() {
        if (session == null || endedFired) return
        pausedForSleep = false
        resumePlaying = true
        player?.playWhenReady = true
        syncAudioService()
    }

    /** Handles the Stop button in [AudioPlaybackService]'s notification. */
    internal fun stopFromNotification() {
        val p = player
        resumePlaying = false
        boosted = false
        isPlaying = false
        buffering = false
        if (p != null) {
            resumeAtMs = p.currentPosition
            if (!switching) reportProgress(flush = true)
            p.playWhenReady = false
            if (suspendedInBackground) {
                releasePlayer(p)
                player = null
                renderedFirstFrame = false
                preserveSeriesFrame = false
                progressJob?.cancel()
                firstFrameJob?.cancel()
                firstFrameJob = null
                closeLive()
                closeCoreSession()
            }
        }
        stopAudioService()
    }

    internal fun shouldRunAudioService(): Boolean {
        val s = session ?: return false
        if (error != null || pausedForSleep) return false
        if (s.source != Mode.XIMALAYA && !suspendedInBackground) return false
        if (switching) return audioServiceRunning
        val p = player ?: return false
        if (endedFired) return false
        return isPlaying || (p.playWhenReady && p.playbackState != Player.STATE_ENDED && p.playbackState != Player.STATE_IDLE)
    }

    private fun syncAudioService() {
        val s = session
        if (s == null || !shouldRunAudioService()) {
            stopAudioService()
            return
        }
        if (switching && audioServiceRunning) return
        val audio = s.source == Mode.XIMALAYA
        val title = s.title.ifBlank { origin?.title.orEmpty() }.ifBlank { if (audio) "喜马拉雅" else "后台播放" }
        val subtitle = if (audio) s.subtitle.ifBlank { s.author } else s.author.ifBlank { s.subtitle }
        val subtitleShown = subtitle.ifBlank { origin?.author.orEmpty() }.ifBlank { "正在后台播放" }
        val playing = isPlaying || (player?.playWhenReady == true && !switching)
        if (audioServiceRunning &&
            title == lastAudioNotifTitle &&
            subtitleShown == lastAudioNotifSubtitle &&
            playing == lastAudioNotifPlaying
        ) {
            return
        }
        AudioPlaybackService.attach(serviceBridge)
        if (AudioPlaybackService.startOrUpdate(context, title, subtitleShown, playing, canSkip = !audio)) {
            audioServiceRunning = true
            lastAudioNotifTitle = title
            lastAudioNotifSubtitle = subtitleShown
            lastAudioNotifPlaying = playing
        }
    }

    private fun stopAudioService() {
        if (!audioServiceRunning) return
        audioServiceRunning = false
        lastAudioNotifTitle = ""
        lastAudioNotifSubtitle = ""
        lastAudioNotifPlaying = false
        AudioPlaybackService.stop(context)
    }

    fun seekBy(seconds: Int) {
        val p = player ?: return
        val dur = p.duration.takeIf { it != C.TIME_UNSET } ?: Long.MAX_VALUE
        p.seekTo((p.currentPosition + seconds * 1000L).coerceIn(0, dur))
        if (!switching && session?.source == Mode.HONGGUO) reportProgress(flush = true)
    }

    fun seekTo(positionMs: Long) {
        if (session?.isLive != false) return
        val duration = durationMs()
        if (duration > 0) {
            player?.seekTo(positionMs.coerceIn(0, duration)) ?: return
            if (!switching && session?.source == Mode.HONGGUO) reportProgress(flush = true)
        }
    }

    fun setPlaybackSpeed(value: Float) {
        if (session?.isLive == true) return
        speedOverride = value
        player?.setPlaybackSpeed(rate)
    }

    fun boost(on: Boolean) {
        boosted = on && session?.isLive != true
        player?.setPlaybackSpeed(rate)
    }

    fun positionMs(): Long = player?.currentPosition ?: resumeAtMs
    fun durationMs(): Long = player?.duration?.takeIf { it != C.TIME_UNSET && it > 0 } ?: ((session?.durationSec ?: 0) * 1000L)

    fun selectSubtitle(track: SubtitleTrack?) {
        subtitleId = track?.id
        cues = null
        if (track == null) return
        scope.launch {
            val text = runCatching { client()?.subtitleText(track.url) }.getOrNull() ?: return@launch
            if (subtitleId == track.id) cues = CueTrack(SubtitleParser.parse(text), track.bilingual)
        }
    }

    private var loudnessProcessor: LoudnessAudioProcessor? = null

    private fun buildRenderersFactory() = object : DefaultRenderersFactory(context) {
        override fun buildAudioSink(context: Context, enableFloatOutput: Boolean, enablePlaybackParams: Boolean): DefaultAudioSink {
            // A previous player can still reset its sink after release times out.
            val processor = LoudnessAudioProcessor()
            loudnessProcessor = processor
            return DefaultAudioSink.Builder(context)
                .setAudioProcessors(arrayOf(processor))
                .build()
        }
    }.setEnableDecoderFallback(true)

    private fun syncAudioGain(s: PlaySession, prefs: TvSettings) {
        loudnessProcessor?.targetGain = if (prefs.loudnessNorm && !s.isLive && s.volumeGain > 0f) s.volumeGain else 1f
    }

    private fun build(): ExoPlayer {
        val renderers = buildRenderersFactory()
        var selector = MediaCodecSelector.DEFAULT
        if (session.needsAmlogicHevcWorkaround) selector = amlogicCodecSelector(selector)
        builtSoftwareVideo = session.decodesInSoftware
        softwareLag.reset()
        if (builtSoftwareVideo) selector = softwareFirstVideoCodecSelector(selector)
        if (selector !== MediaCodecSelector.DEFAULT) renderers.setMediaCodecSelector(selector)
        val load = DefaultLoadControl.Builder()
            // Interleaved audio can fill the byte target before the video track can resume.
            .setBufferDurationsMs(15_000, 30_000, 1_000, 2_000)
            .setTargetBufferBytes(targetBufferBytes(context.isLowRamDevice()))
            .setPrioritizeTimeOverSizeThresholds(true)
            .build()
        return ExoPlayer.Builder(context, renderers)
            .setLoadControl(load)
            .setAudioAttributes(AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_MOVIE).build(), true)
            .setHandleAudioBecomingNoisy(true)
            .setSeekBackIncrementMs(10_000)
            .setSeekForwardIncrementMs(10_000)
            .waitForSlowCodecRelease(context)
            .build()
            .also {
                it.addListener(listener)
                diagnostics.attach(it)
                it.addAnalyticsListener(DecoderSizeWatch(isTv, ::onDecoderSizeUnsupported))
                it.videoScalingMode = C.VIDEO_SCALING_MODE_SCALE_TO_FIT
                player = it
                queuedSessionId = null
            }
    }

    /** The core session of the episode loaded behind the one playing ([queueNext]), if any. */
    private var queuedSessionId: String? = null

    /**
     * Loads [next], the episode auto-play goes on to, behind the one playing (#1028). The player
     * buffers it before this one ends and pauses at the end instead of moving on; [open] on [next]
     * then plays it from that buffer on the same player. Opening it the usual way started its stream
     * from nothing at the end of each episode, holding its first frame for seconds on a TV.
     */
    fun queueNext(next: PlaySession) {
        val p = player ?: return
        val s = session ?: return
        if (switching || s.isLive || next.source != s.source || next.id != s.id || next.sessionId == s.sessionId) return
        if (queuedSessionId == next.sessionId) return
        dropQueued()
        p.addMediaSource(mediaSource(next))
        p.pauseAtEndOfMediaItems = true
        queuedSessionId = next.sessionId
    }

    /** Takes the queued episode out of the player, or only the one of [sessionId] when it is given. */
    fun dropQueued(sessionId: String? = null) {
        val queued = queuedSessionId ?: return
        if (sessionId != null && sessionId != queued) return
        queuedSessionId = null
        val p = player ?: return
        p.pauseAtEndOfMediaItems = false
        if (p.mediaItemCount > p.currentMediaItemIndex + 1) p.removeMediaItems(p.currentMediaItemIndex + 1, p.mediaItemCount)
    }

    private fun prepare(p: ExoPlayer, s: PlaySession) {
        syncAudioGain(s, settings())
        applyBackgroundState(p, s)
        val queued = queuedSessionId == s.sessionId && p.mediaItemCount > p.currentMediaItemIndex + 1
        queuedSessionId = null
        p.pauseAtEndOfMediaItems = false
        if (queued) {
            // Into what the player has buffered of it already; the episode that ended goes.
            val next = p.currentMediaItemIndex + 1
            p.seekTo(next, resumeAtMs)
            p.removeMediaItems(0, next)
        } else if (s.isLive) p.setMediaSource(mediaSource(s)) else p.setMediaSource(mediaSource(s), resumeAtMs)
        p.setPlaybackSpeed(rate)
        p.playWhenReady = resumePlaying
        p.prepare()
    }

    private fun mediaSource(s: PlaySession): MediaSource = buildMediaSource(checkNotNull(client()) { "core stopped" }, s)

    private fun loadOverlays(s: PlaySession) {
        danmaku.clear()
        vodDanmaku = VodDanmaku()
        liveChatItems = emptyList()
        liveEchoes.clear()
        loadedSegments.clear()
        closeLive()
        val prefs = settings()
        applyDanmakuPrefs(prefs)
        if (s.danmaku.supported && prefs.danmakuEnabled) {
            when (s.danmaku.mode) {
                DanmakuMode.VOD -> loadSegmentFor(resumeAtMs)
                DanmakuMode.LIVE -> openLiveDanmaku(s)
                DanmakuMode.NONE -> Unit
            }
        }
        val track = if (prefs.subtitlesEnabled) {
            s.subtitles.firstOrNull { it.bilingual == prefs.subtitlesBilingual } ?: s.subtitles.firstOrNull()
        } else {
            null
        }
        selectSubtitle(track)
    }

    /** VOD danmaku come in 6-minute segments (`seg` = position / 360 s). */
    private fun loadSegmentFor(positionMs: Long) {
        val s = session ?: return
        val seg = (positionMs / SEGMENT_MS).toInt()
        for (i in seg..seg + 1) {
            if (!loadedSegments.add(i)) continue
            vodDanmaku = vodDanmaku.of(s.sessionId).let { it.copy(pending = it.pending + i) }
            scope.launch {
                val items = runCatching { client()?.danmaku(s.danmaku.endpoint, i) }.getOrNull()
                val current = vodDanmaku.takeIf { it.sessionId == s.sessionId }
                if (current != null) vodDanmaku = current.copy(pending = current.pending - i)
                if (items == null) {
                    loadedSegments.remove(i)
                    return@launch
                }
                if (session?.sessionId == s.sessionId) {
                    danmaku.add(items)
                    vodDanmaku = vodDanmaku.of(s.sessionId).copy(items = danmaku.loaded())
                }
            }
        }
    }

    private fun openLiveDanmaku(s: PlaySession) {
        val c = client() ?: return
        if (s.danmaku.wsEndpoint.isEmpty() || !settings().danmakuEnabled) return
        liveSocket = runCatching {
            c.danmakuSocket(s.danmaku.wsEndpoint, object : WebSocketListener() {
                override fun onMessage(webSocket: WebSocket, text: String) {
                    val items = parseLiveFrame(text)
                    if (items.isEmpty()) return
                    scope.launch(Dispatchers.Main) { onLiveFrame(s.sessionId, items) }
                }
            })
        }.getOrNull()
    }

    /** A live room's lines fly over the picture and join the chat list, blocked words left out of the chat. */
    internal fun onLiveFrame(sessionId: String, items: List<DanmakuItem>, nowMs: Long = SystemClock.uptimeMillis()) {
        if (session?.sessionId != sessionId) return
        val fresh = if (liveEchoes.isEmpty()) items else items.filterNot { liveEchoes.remove(it.text.trim()) }
        fresh.forEach { danmaku.pushLive(it, nowMs) }
        val chat = fresh.filterNot { danmaku.isBlocked(it.text) }
        if (chat.isNotEmpty()) liveChatItems = (liveChatItems + chat).takeLast(MAX_LIVE_CHAT)
    }

    /** The user's own live comment, shown at once in the chat and over the picture; the room's echo of it is left out (#864). */
    fun echoLiveComment(sessionId: String, item: DanmakuItem, nowMs: Long = SystemClock.uptimeMillis()) {
        if (session?.sessionId != sessionId) return
        liveEchoes.addLast(item.text.trim())
        while (liveEchoes.size > MAX_LIVE_ECHOES) liveEchoes.removeFirst()
        danmaku.pushLive(item, nowMs)
        liveChatItems = (liveChatItems + item).takeLast(MAX_LIVE_CHAT)
    }

    private fun closeLive() {
        liveSocket?.cancel()
        liveSocket = null
    }

    /** Density and the core's `danmakuBlock` words, which also clear blocked lines already on screen. */
    private fun applyDanmakuPrefs(prefs: TvSettings) {
        danmaku.density = prefs.danmakuDensity
        if (prefs.danmakuBlock == appliedBlockRules) return
        appliedBlockRules = prefs.danmakuBlock
        danmaku.setBlockRules(prefs.danmakuBlock)
        liveChatItems = liveChatItems.filterNot { danmaku.isBlocked(it.text) }
    }

    private fun closeCoreSession(sessionId: String? = activeCoreSessionId) {
        val id = sessionId?.takeIf { it.isNotBlank() } ?: return
        if (id == activeCoreSessionId) activeCoreSessionId = null
        val c = client() ?: return
        scope.launch {
            runCatching { c.closePlay(id) }.onFailure { Log.w("Playback", "closePlay($id) failed: ${it.message}") }
        }
    }

    private fun startFirstFrameFallback(sessionId: String) {
        firstFrameJob?.cancel()
        firstFrameJob = scope.launch(Dispatchers.Main.immediate) {
            while (isActive && !renderedFirstFrame && session?.sessionId == sessionId) {
                delay(FIRST_FRAME_POLL_MS)
                val p = player ?: continue
                if (session?.sessionId != sessionId) break
                if (checkFirstFrameFallback(p.isPlaying, p.playbackState, p.currentPosition)) break
            }
        }
    }

    private fun startProgressLoop() {
        progressJob?.cancel()
        progressJob = scope.launch(Dispatchers.Main.immediate) {
            launch {
                snapshotFlow { settings() }.collect { prefs ->
                    val s = session ?: return@collect
                    syncAudioGain(s, prefs)
                    applyDanmakuPrefs(prefs)
                    // Turning danmaku on mid-stream joins the live room; off leaves it.
                    if (s.danmaku.mode == DanmakuMode.LIVE && s.danmaku.supported && !switching) {
                        if (prefs.danmakuEnabled && liveSocket == null && player != null) openLiveDanmaku(s)
                        else if (!prefs.danmakuEnabled) closeLive()
                    }
                    val p = player ?: return@collect
                    if (p.playbackParameters.speed != rate) p.setPlaybackSpeed(rate)
                }
            }
            var ticks = 0
            val freeze = VodFreezeTracker()
            val stall = VodStallTracker()
            while (isActive) {
                delay(1_000)
                val p = player ?: continue
                val s = session ?: continue
                if (s.danmaku.mode == DanmakuMode.VOD && s.danmaku.supported) loadSegmentFor(p.currentPosition)
                diagnostics.sample(p)
                if (s.isLive) {
                    if (checkLiveStall(p.playbackState, p.playWhenReady)) diagnostics.record("live_stall_recovery")
                } else if (s.source != Mode.XIMALAYA && error == null) {
                    val frames = if (p.isPlaying && p.audioFormat != null && p.videoFormat != null) {
                        p.videoDecoderCounters?.run {
                            ensureUpdated()
                            renderedOutputBufferCount
                        }
                    } else null
                    val now = clockMs()
                    val failure = when {
                        freeze.observe(now, p.currentPosition, frames) -> "video_freeze" to "视频画面冻结"
                        stall.observe(now, p.playWhenReady && p.playbackState == Player.STATE_BUFFERING, p.bufferedPosition - p.currentPosition) ->
                            "buffering_stall" to "已缓冲但解码器没有输出"
                        else -> null
                    }
                    if (failure != null) {
                        diagnostics.record(failure.first)
                        if (!onVodCodecOrFreezeError(s, failure.first)) {
                            p.pause()
                            error = "播放失败：${failure.second}"
                        }
                        continue
                    }
                    val lag = if (builtSoftwareVideo && s.decodesInSoftware && p.isPlaying) {
                        p.videoDecoderCounters?.run {
                            ensureUpdated()
                            softwareLag.observe(now, renderedOutputBufferCount, droppedBufferCount)
                        }
                    } else null
                    if (lag != null) {
                        diagnostics.record("software_decode_lag dropped=${lag.first} rendered=${lag.second} in ${SoftwareDecodeLag.WINDOW_MS / 1000}s")
                        if (softwareDecodeFailed(s, "SOFTWARE_DECODE_LAG", p.videoFormat)) continue
                    }
                }
                sponsorTick(p.currentPosition)
                // Skip the outro: treat reaching it like the end.
                val dur = durationMs()
                if (!s.isLive && settings().skipIntroOutro && s.skipOutroSec > 0 && dur > 0 &&
                    p.currentPosition >= dur - s.skipOutroSec * 1000L
                ) fireEnded()
                if (!s.isLive && dur > 0 && p.currentPosition >= dur - EPISODE_TAIL_MS) markEpisodeWatched()
                if (++ticks % 15 == 0 && p.isPlaying) reportProgress()
            }
        }
    }

    /** The skip just made by 空降助手, offering 撤销 for [SPONSOR_UNDO_MS]; null when none is. */
    var sponsorSkip: SponsorSkip? by mutableStateOf(null)
        private set

    /** The segments of this video skipped already, or gone back into by 撤销: each skips once. */
    private val sponsorDone = mutableSetOf<String>()

    /**
     * Skips the SponsorBlock segment [positionMs] has played into, when 空降助手 is on, and lets the
     * 撤销 offer lapse; the position it seeks to, or null.
     */
    internal fun sponsorTick(positionMs: Long): Long? {
        sponsorSkip?.let { if (clockMs() - it.atMs > SPONSOR_UNDO_MS) sponsorSkip = null }
        val s = session ?: return null
        if (s.isLive || s.source != Mode.YOUTUBE || switching || !youtubeSponsorBlock()) return null
        val seg = s.skipSegments.skipAt(positionMs, sponsorDone) ?: return null
        sponsorDone += seg.id
        val to = (seg.endSec * 1000).toLong()
        sponsorSkip = SponsorSkip(SponsorCategory.of(seg.category)?.label ?: seg.category, positionMs, clockMs())
        seekTo(to)
        return to
    }

    /** 撤销: back to where the last skip left, which stays done. */
    fun undoSponsorSkip() {
        val skip = sponsorSkip ?: return
        sponsorSkip = null
        seekTo(skip.backMs)
    }

    private fun fireEnded() {
        if (endedFired) return
        endedFired = true
        markEpisodeWatched()
        reportProgress(finished = true, flush = true)
        onEnded()
        // Not going on to the queued episode (the sleep timer, 自动连播 off): play must not reach it.
        dropQueued()
        syncAudioService()
    }

    /**
     * Shows the episode playing as played through in 选集 at once (#773). Only 红果 counts
     * episodes watched; core records the same from the progress reports.
     */
    internal fun markEpisodeWatched() {
        val s = session ?: return
        if (s.source != Mode.HONGGUO) return
        val ep = s.episodes.firstOrNull { it.index == s.currentEpisodeIndex } ?: return
        if (!ep.watched) session = s.copy(episodes = s.episodes.withWatched(setOf(ep.id)))
    }

    /** The last progress report sent; each waits for the one before, so they land in order. */
    internal var lastReport: Job? = null
        private set

    private fun reportProgress(finished: Boolean = false, flush: Boolean = false) {
        val s = session ?: return
        val r = request ?: return
        if (s.isLive) return
        val c = client() ?: return
        val pos = (positionMs() / 1000).toInt()
        val dur = (durationMs() / 1000).toInt()
        val base = origin ?: MediaCard(source = s.source, id = s.id)
        val card = base.copy(
            title = s.title.ifEmpty { base.title },
            subtitle = s.subtitle.ifEmpty { base.subtitle },
            author = s.author.ifEmpty { base.author },
            cover = s.cover.ifEmpty { base.cover },
            isLive = s.isLive,
            isVertical = s.isVertical || base.isVertical,
            durationSec = dur,
            progressSec = pos,
            episode = if (s.episodes.isNotEmpty()) s.currentEpisodeIndex + 1 else base.episode,
            totalEpisodes = s.episodes.size.takeIf { it > 0 } ?: base.totalEpisodes,
        )
        val episode = s.episodes.firstOrNull { it.index == s.currentEpisodeIndex }
        val report = ProgressReport(
            sessionId = s.sessionId,
            source = s.source,
            id = s.id,
            episodeIndex = r.episodeIndex.takeIf { s.episodes.isEmpty() } ?: s.currentEpisodeIndex,
            episodeId = if (s.source == Mode.HONGGUO) episode?.id.orEmpty() else "",
            ref = episode?.ref ?: 0,
            positionSec = pos,
            durationSec = dur,
            finished = finished,
            flush = flush,
            card = card,
        )
        // Keep a periodic report from landing after a later seek, switch or close.
        val previous = lastReport
        lastReport = scope.launch {
            previous?.join()
            runCatching { c.reportProgress(report) }.onFailure { Log.w("Playback", "progress report failed: ${it.message}") }
        }
    }

    companion object {
        const val SEGMENT_MS = 360_000L
        const val BOOST_SPEED = 2f
        const val FIRST_FRAME_POLL_MS = 100L
        const val FIRST_FRAME_FALLBACK_ADVANCE_MS = 150L
        /** How near its end an episode counts as played through, as core's hg.EpisodeTail (#745). */
        const val EPISODE_TAIL_MS = 5_000L
        const val LOW_RAM_TARGET_BUFFER_BYTES = 16 * 1024 * 1024
        const val DEFAULT_TARGET_BUFFER_BYTES = 32 * 1024 * 1024
        const val MAX_BEHIND_LIVE_WINDOW_RECOVERIES = 3
        const val BEHIND_LIVE_WINDOW_RESET_MS = 30_000L
        const val MAX_LIVE_CHAT = 80
        /** Long enough to answer a message and come back; short enough to give the memory back (#1067). */
        const val BACKGROUND_HOLD_MS = 90_000L
        private const val MAX_LIVE_ECHOES = 8

        internal fun targetBufferBytes(isLowRamDevice: Boolean): Int =
            if (isLowRamDevice) LOW_RAM_TARGET_BUFFER_BYTES else DEFAULT_TARGET_BUFFER_BYTES

        /** The rates the speed pickers offer. */
        val SPEEDS = listOf(0.5f, 0.75f, 1f, 1.25f, 1.5f, 2f, 2.5f, 3f)

        internal fun normalizeDefaultSpeed(value: Float): Float = if (value in SPEEDS) value else 1f

        /** Best-guess stage aspect while a card is resolving, before the stream reports its dimensions. */
        internal fun expectedAspectFor(card: MediaCard): Float =
            if (card.isVertical && card.aspect == Aspect.LANDSCAPE) Aspect.VERTICAL.ratio else card.aspect.ratio

        /** A live frame is one danmaku object or a `{items:[...]}` batch. */
        fun parseLiveFrame(text: String): List<DanmakuItem> =
            runCatching { listOf(CoreJson.decodeFromString(DanmakuItem.serializer(), text)) }.getOrNull()
                ?: runCatching { CoreJson.decodeFromString(DanmakuPage.serializer(), text).items }.getOrDefault(emptyList())
    }
}

/** The Media3 source for [s]: the main player and the live grid's extra rooms open streams alike. */
@OptIn(UnstableApi::class)
internal fun buildMediaSource(core: CoreClient, s: PlaySession): MediaSource {
    // Streams come from the core's loopback media server: its client skips the system proxy.
    val http = OkHttpDataSource.Factory(core.http).setDefaultRequestProperties(s.headers)
    val item = MediaItem.Builder().setUri(s.streamUrl).apply {
        when (s.streamKind) {
            StreamType.HLS -> setMimeType(MimeTypes.APPLICATION_M3U8)
            StreamType.DASH -> setMimeType(MimeTypes.APPLICATION_MPD)
            StreamType.PROGRESSIVE -> Unit
        }
        if (s.isLive) setLiveConfiguration(MediaItem.LiveConfiguration.Builder().setTargetOffsetMs(4_000).build())
    }.build()
    val video = when (s.streamKind) {
        StreamType.HLS -> HlsMediaSource.Factory(http).setAllowChunklessPreparation(true).createMediaSource(item)
        StreamType.DASH -> DashMediaSource.Factory(http).createMediaSource(item)
        StreamType.PROGRESSIVE -> ProgressiveMediaSource.Factory(http).createMediaSource(item)
    }
    if (s.audioUrl.isEmpty()) return video
    val audio = ProgressiveMediaSource.Factory(http).createMediaSource(MediaItem.fromUri(s.audioUrl))
    return MergingMediaSource(true, video, audio)
}

/**
 * Tracks live buffering stalls after initial frames have rendered and triggers a one-step
 * quality downgrade when buffering lasts >= 12 s continuously or >= 3 separate stalls occur
 * within a 25 s rolling window, with a cooldown to prevent cascading downgrades.
 */
internal class LiveStallTracker(
    private val continuousBufferingMs: Long = CONTINUOUS_BUFFERING_MS,
    private val stallWindowMs: Long = STALL_WINDOW_MS,
    private val stallCountThreshold: Int = STALL_COUNT_THRESHOLD,
    private val cooldownMs: Long = COOLDOWN_MS,
) {
    private var bufferingStartedAtMs: Long? = null
    private val stallTimestampsMs = ArrayDeque<Long>()
    private var lastTriggerAtMs: Long = Long.MIN_VALUE

    fun reset(clearCooldown: Boolean = true) {
        bufferingStartedAtMs = null
        stallTimestampsMs.clear()
        if (clearCooldown) lastTriggerAtMs = Long.MIN_VALUE
    }

    fun observe(
        state: Int,
        isLive: Boolean,
        playWhenReady: Boolean,
        switching: Boolean,
        hasRenderedFirstFrame: Boolean,
        nowMs: Long,
    ): Boolean {
        if (!isLive || !playWhenReady || switching || !hasRenderedFirstFrame) {
            bufferingStartedAtMs = null
            return false
        }
        if (state != Player.STATE_BUFFERING) {
            bufferingStartedAtMs = null
            return false
        }
        if (bufferingStartedAtMs == null) {
            bufferingStartedAtMs = nowMs
            while (stallTimestampsMs.isNotEmpty() && nowMs - stallTimestampsMs.first() > stallWindowMs) {
                stallTimestampsMs.removeFirst()
            }
            stallTimestampsMs.addLast(nowMs)
        }
        if (lastTriggerAtMs != Long.MIN_VALUE && nowMs - lastTriggerAtMs < cooldownMs) {
            return false
        }
        val continuousElapsed = nowMs - (bufferingStartedAtMs ?: nowMs)
        if (continuousElapsed >= continuousBufferingMs || stallTimestampsMs.size >= stallCountThreshold) {
            lastTriggerAtMs = nowMs
            bufferingStartedAtMs = null
            stallTimestampsMs.clear()
            return true
        }
        return false
    }

    companion object {
        const val CONTINUOUS_BUFFERING_MS = 12_000L
        const val STALL_WINDOW_MS = 25_000L
        const val STALL_COUNT_THRESHOLD = 3
        const val COOLDOWN_MS = 20_000L
    }
}

/** A video format's lines (its short side: 1080 for 1922×1080), or null when it has no size. */
private fun Format.lines(): Int? = minOf(width, height).takeIf { it > 0 }
