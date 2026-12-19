package dev.margbug.mydouyin.tv.player

import android.content.Context
import androidx.annotation.OptIn
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.ProgressiveMediaSource
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.CoreException
import dev.margbug.mydouyin.tv.core.FanqieAudioPlay
import dev.margbug.mydouyin.tv.core.FanqieAudioStream
import dev.margbug.mydouyin.tv.core.FanqieAudioStreamRequest
import dev.margbug.mydouyin.tv.core.FanqieAudioStreamSegment
import dev.margbug.mydouyin.tv.core.FanqieAudioTone
import dev.margbug.mydouyin.tv.core.FanqieAudioTones
import java.util.Locale
import kotlin.math.abs
import kotlin.math.roundToLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

const val READER_AUDIO_DEFAULT_TONE_ID = 80L

val READER_AUDIO_SPEEDS = listOf(0.75f, 1.0f, 1.25f, 1.5f, 1.75f, 2.0f)

val DEFAULT_READER_AUDIO_TONES = listOf(
    FanqieAudioTone(
        id = 80L,
        title = "多角色升级版",
        displayName = "多角色升级版",
        multiTone = true,
    ),
    FanqieAudioTone(
        id = 51L,
        title = "经典多角色",
        displayName = "经典多角色",
        multiTone = true,
    ),
)

internal fun normalizeReaderAudioSpeed(value: Float): Float {
    if (!value.isFinite()) return 1.0f
    return READER_AUDIO_SPEEDS.firstOrNull { abs(it - value) < 0.01f } ?: 1.0f
}

internal fun formatReaderAudioSpeed(speed: Float): String {
    val s = normalizeReaderAudioSpeed(speed)
    return when {
        abs(s - 0.75f) < 0.01f -> "0.75×"
        abs(s - 1.25f) < 0.01f -> "1.25×"
        abs(s - 1.75f) < 0.01f -> "1.75×"
        else -> String.format(Locale.US, "%.1f×", s)
    }
}

internal fun formatReaderAudioTime(ms: Long): String {
    val totalSec = ms.coerceAtLeast(0L) / 1_000L
    val hours = totalSec / 3_600L
    val mins = (totalSec % 3_600L) / 60L
    val secs = totalSec % 60L
    return if (hours > 0L) {
        String.format(Locale.US, "%d:%02d:%02d", hours, mins, secs)
    } else {
        String.format(Locale.US, "%02d:%02d", mins, secs)
    }
}

internal fun streamSegmentKey(seg: FanqieAudioStreamSegment): String? {
    val url = seg.streamUrl.trim()
    if (url.isEmpty()) return null
    return if (seg.partNo > 0 || seg.sentenceIndex > 0) {
        "p:${seg.partNo}:${seg.sentenceIndex}"
    } else {
        "u:$url"
    }
}

/**
 * Pure code-point weighted paragraph <-> audio timestamp mapper matching Go's `ChapterTimeline`.
 */
class ReaderAudioTimeline private constructor(
    val entries: List<Entry>,
    val durationMs: Long,
) {
    data class Entry(val paraIndex: Int, val startMs: Long)

    fun startMsFor(paragraph: Int): Long {
        if (entries.isEmpty()) return 0L
        val idx = lowerBoundByPara(paragraph)
        if (idx == 0) return entries[0].startMs
        if (idx >= entries.size) return entries.last().startMs
        if (entries[idx].paraIndex == paragraph) return entries[idx].startMs
        val prev = entries[idx - 1]
        val next = entries[idx]
        return if (next.paraIndex - paragraph <= paragraph - prev.paraIndex) next.startMs else prev.startMs
    }

    fun paragraphAt(positionMs: Long): Int {
        if (entries.isEmpty()) return 0
        if (positionMs <= entries[0].startMs) return entries[0].paraIndex
        var lo = 0
        var hi = entries.size
        while (lo < hi) {
            val mid = (lo + hi) ushr 1
            if (entries[mid].startMs > positionMs) hi = mid else lo = mid + 1
        }
        val idx = (lo - 1).coerceIn(0, entries.lastIndex)
        return entries[idx].paraIndex
    }

    fun stepSpeakableParagraph(current: Int, delta: Int, totalParagraphs: Int): Int {
        if (entries.isEmpty()) {
            return (current + delta).coerceIn(0, (totalParagraphs - 1).coerceAtLeast(0))
        }
        val pos = nearestEntryIndex(current)
        return entries[(pos + delta).coerceIn(0, entries.lastIndex)].paraIndex
    }

    private fun lowerBoundByPara(paragraph: Int): Int {
        var lo = 0
        var hi = entries.size
        while (lo < hi) {
            val mid = (lo + hi) ushr 1
            if (entries[mid].paraIndex >= paragraph) hi = mid else lo = mid + 1
        }
        return lo
    }

    private fun nearestEntryIndex(paragraph: Int): Int {
        val idx = lowerBoundByPara(paragraph)
        if (idx == 0) return 0
        if (idx >= entries.size) return entries.lastIndex
        if (entries[idx].paraIndex == paragraph) return idx
        val prev = entries[idx - 1]
        val next = entries[idx]
        return if (next.paraIndex - paragraph <= paragraph - prev.paraIndex) idx else idx - 1
    }

    companion object {
        private const val RUNE_WEIGHT_BIAS = 4
        private val WHITESPACE_REGEX = Regex("[\\s\\u3000]+")

        fun build(paragraphs: List<String>, durationMs: Long): ReaderAudioTimeline {
            val safeDuration = durationMs.coerceAtLeast(0L)
            data class WeightedPara(val idx: Int, val weight: Double)

            val speakable = ArrayList<WeightedPara>(paragraphs.size)
            var totalWeight = 0.0
            for (i in paragraphs.indices) {
                val norm = paragraphs[i].replace('\u3000', ' ').trim().replace(WHITESPACE_REGEX, " ")
                if (norm.isEmpty()) continue
                val cp = norm.codePointCount(0, norm.length)
                val w = (cp + RUNE_WEIGHT_BIAS).toDouble()
                speakable += WeightedPara(i, w)
                totalWeight += w
            }
            if (speakable.isEmpty()) {
                return ReaderAudioTimeline(emptyList(), safeDuration)
            }
            val entries = ArrayList<Entry>(speakable.size)
            var cum = 0.0
            for (k in speakable.indices) {
                val sp = speakable[k]
                val startMs = if (k > 0 && safeDuration > 0L && totalWeight > 0.0) {
                    (safeDuration.toDouble() * cum / totalWeight).roundToLong().coerceIn(0L, safeDuration)
                } else {
                    0L
                }
                entries += Entry(sp.idx, startMs)
                cum += sp.weight
            }
            return ReaderAudioTimeline(entries, safeDuration)
        }
    }
}

interface ReaderAudioApi {
    suspend fun audioTones(bookId: String): FanqieAudioTones
    suspend fun audioPlay(bookId: String, itemId: String, toneId: Long = 0L): FanqieAudioPlay
    suspend fun audioStream(request: FanqieAudioStreamRequest): FanqieAudioStream
    suspend fun closePlay(sessionId: String)
}

internal class CoreReaderAudioApi(private val client: () -> CoreClient?) : ReaderAudioApi {
    private fun requireCore(): CoreClient = checkNotNull(client()) { "核心服务尚未就绪" }

    override suspend fun audioTones(bookId: String): FanqieAudioTones =
        requireCore().fanqieAudioTones(bookId)

    override suspend fun audioPlay(bookId: String, itemId: String, toneId: Long): FanqieAudioPlay =
        requireCore().fanqieAudioPlay(bookId, itemId, toneId)

    override suspend fun audioStream(request: FanqieAudioStreamRequest): FanqieAudioStream =
        requireCore().fanqieAudioStream(request)

    override suspend fun closePlay(sessionId: String) {
        if (sessionId.isNotBlank()) client()?.closePlay(sessionId)
    }
}

interface ReaderAudioSinkListener {
    fun onPlayingChanged(isPlaying: Boolean)
    fun onBufferingChanged(isBuffering: Boolean)
    fun onEnded()
    fun onError(message: String)
}

interface ReaderAudioSink {
    fun open(url: String, startPositionMs: Long = 0L, speed: Float = 1.0f, playWhenReady: Boolean = true)
    fun play()
    fun pause()
    fun seekTo(positionMs: Long)
    fun setSpeed(speed: Float)
    fun positionMs(): Long
    fun durationMs(): Long
    fun stop()
    fun release()
    fun setListener(listener: ReaderAudioSinkListener?)
}

@OptIn(UnstableApi::class)
internal class ExoReaderAudioSink(
    private val context: Context,
    private val client: () -> CoreClient?,
) : ReaderAudioSink {
    private var player: ExoPlayer? = null
    private var listener: ReaderAudioSinkListener? = null

    private val playerListener = object : Player.Listener {
        override fun onIsPlayingChanged(isPlaying: Boolean) {
            listener?.onPlayingChanged(isPlaying)
        }

        override fun onPlaybackStateChanged(playbackState: Int) {
            listener?.onBufferingChanged(playbackState == Player.STATE_BUFFERING)
            if (playbackState == Player.STATE_ENDED) {
                listener?.onEnded()
            }
        }

        override fun onPlayerError(error: PlaybackException) {
            listener?.onError(error.message?.takeIf { it.isNotBlank() } ?: error.errorCodeName)
        }
    }

    private fun ensurePlayer(): ExoPlayer = player ?: ExoPlayer.Builder(context)
        .setAudioAttributes(
            AudioAttributes.Builder()
                .setUsage(C.USAGE_MEDIA)
                .setContentType(C.AUDIO_CONTENT_TYPE_SPEECH)
                .build(),
            true,
        )
        .setHandleAudioBecomingNoisy(true)
        .setWakeMode(C.WAKE_MODE_NETWORK)
        .waitForSlowCodecRelease(context)
        .build()
        .also {
            it.addListener(playerListener)
            player = it
        }

    override fun open(url: String, startPositionMs: Long, speed: Float, playWhenReady: Boolean) {
        val core = checkNotNull(client()) { "核心服务尚未就绪" }
        val http = OkHttpDataSource.Factory(core.http)
        val source = ProgressiveMediaSource.Factory(http).createMediaSource(MediaItem.fromUri(url))
        val p = ensurePlayer()
        if (startPositionMs > 0L) {
            p.setMediaSource(source, startPositionMs)
        } else {
            p.setMediaSource(source)
        }
        p.setPlaybackSpeed(speed)
        p.playWhenReady = playWhenReady
        p.prepare()
    }

    override fun play() {
        player?.play()
    }

    override fun pause() {
        player?.pause()
    }

    override fun seekTo(positionMs: Long) {
        player?.seekTo(positionMs.coerceAtLeast(0L))
    }

    override fun setSpeed(speed: Float) {
        player?.setPlaybackSpeed(speed)
    }

    override fun positionMs(): Long = player?.currentPosition?.coerceAtLeast(0L) ?: 0L

    override fun durationMs(): Long {
        val d = player?.duration ?: C.TIME_UNSET
        return if (d == C.TIME_UNSET || d < 0L) 0L else d
    }

    override fun stop() {
        player?.stop()
        player?.clearMediaItems()
    }

    override fun release() {
        player?.let {
            it.removeListener(playerListener)
            it.release()
        }
        player = null
    }

    override fun setListener(listener: ReaderAudioSinkListener?) {
        this.listener = listener
    }
}

/**
 * Drives Fanqie official AI reading (whole-chapter `/fanqie/audio/play` and logged-in
 * sentence-by-sentence `/fanqie/audio/stream` with automatic fallback) for both TV and Phone readers.
 */
class ReaderAudioController(
    private val scope: CoroutineScope,
    private val api: ReaderAudioApi,
    private val sink: ReaderAudioSink,
    private val onChapterFinished: () -> Unit = {},
    private val onNotice: (String) -> Unit = {},
    private val onError: (String) -> Unit = {},
    private val pollIntervalMs: Long = PROGRESS_POLL_INTERVAL_MS,
) {
    constructor(
        context: Context,
        scope: CoroutineScope,
        client: () -> CoreClient?,
        onChapterFinished: () -> Unit = {},
        onNotice: (String) -> Unit = {},
        onError: (String) -> Unit = {},
    ) : this(
        scope = scope,
        api = CoreReaderAudioApi(client),
        sink = ExoReaderAudioSink(context, client),
        onChapterFinished = onChapterFinished,
        onNotice = onNotice,
        onError = onError,
    )

    var active by mutableStateOf(false)
        private set
    var loading by mutableStateOf(false)
        private set
    var playing by mutableStateOf(false)
        private set
    var paused by mutableStateOf(false)
        private set
    var streaming by mutableStateOf(false)
        private set
    var toneId by mutableLongStateOf(READER_AUDIO_DEFAULT_TONE_ID)
        private set
    var toneTitle by mutableStateOf("")
        private set
    var speed by mutableFloatStateOf(1.0f)
        private set
    var positionMs by mutableLongStateOf(0L)
        private set
    var durationMs by mutableLongStateOf(0L)
        private set
    var spokenParagraph by mutableStateOf<Int?>(null)
        private set
    var totalParagraphs by mutableIntStateOf(0)
        private set
    var tones by mutableStateOf<List<FanqieAudioTone>>(emptyList())
        private set
    var error by mutableStateOf<String?>(null)
        private set

    private sealed interface PlaybackMode {
        data object Idle : PlaybackMode
        class WholeChapter(var timeline: ReaderAudioTimeline) : PlaybackMode
        class Streaming(
            val sessionId: String,
            val bookId: String,
            val itemId: String,
            var toneId: Long,
            var taskId: String,
            var fallbackTimeline: ReaderAudioTimeline,
        ) : PlaybackMode {
            val segments = ArrayList<FanqieAudioStreamSegment>()
            private val seenKeys = HashSet<String>()
            var currentIndex: Int = -1
            var waitingForIndex: Int? = null
            var isEnd: Boolean = false
            var pollError: String? = null
            var predictTotalMs: Long = 0L

            fun enqueue(batch: FanqieAudioStream): Int {
                if (batch.taskId.isNotBlank() && taskId.isBlank()) taskId = batch.taskId
                if (batch.toneId > 0L && toneId <= 0L) toneId = batch.toneId
                if (batch.predictDurationMs > predictTotalMs) predictTotalMs = batch.predictDurationMs
                var added = 0
                for (raw in batch.segments) {
                    val key = streamSegmentKey(raw) ?: continue
                    if (!seenKeys.add(key)) continue
                    val clean = raw.copy(
                        streamUrl = raw.streamUrl.trim(),
                        durationMs = raw.durationMs.coerceAtLeast(0L),
                    )
                    segments += clean
                    added++
                }
                if (batch.isEnd || taskId.isBlank()) {
                    isEnd = true
                }
                return added
            }

            fun segmentDurationMs(seg: FanqieAudioStreamSegment): Long =
                when {
                    seg.durationMs > 0L -> seg.durationMs
                    seg.predictDurationMs > 0L -> seg.predictDurationMs
                    else -> 0L
                }

            fun updateSegmentDuration(index: Int, durationMs: Long) {
                if (durationMs <= 0L || index !in segments.indices) return
                if (segments[index].durationMs <= 0L) {
                    segments[index] = segments[index].copy(durationMs = durationMs)
                }
            }

            fun prefixDurationMs(index: Int): Long {
                val limit = index.coerceIn(0, segments.size)
                var sum = 0L
                for (i in 0 until limit) {
                    sum += segmentDurationMs(segments[i])
                }
                return sum
            }

            fun totalDurationMs(): Long {
                var sum = 0L
                for (seg in segments) {
                    sum += segmentDurationMs(seg)
                }
                return maxOf(predictTotalMs, sum)
            }

            fun findStartIndex(startSentenceIndex: Int, startParagraph: Int): Int {
                if (segments.isEmpty()) return 0
                if (startSentenceIndex > 0) {
                    val bySentence = segments.indexOfFirst { it.sentenceIndex >= startSentenceIndex }
                    if (bySentence >= 0) return bySentence
                }
                if (startParagraph > 0) {
                    val byPara = segments.indexOfFirst { it.hasParaIndex && it.paraIndex >= startParagraph }
                    if (byPara >= 0) return byPara
                }
                return 0
            }

            fun findStepTarget(currentPara: Int, delta: Int): Int? {
                if (segments.isEmpty()) return null
                val hasPara = segments.any { it.hasParaIndex }
                if (!hasPara) {
                    return (currentIndex + delta).coerceIn(0, segments.lastIndex)
                }
                if (delta > 0) {
                    val nextParaIdx = segments.indexOfFirst {
                        it.hasParaIndex && it.paraIndex > currentPara
                    }
                    if (nextParaIdx >= 0) return nextParaIdx
                    return (currentIndex + 1).coerceAtMost(segments.lastIndex)
                }
                var targetIdx = -1
                var targetPara = -1
                for (i in segments.indices) {
                    val seg = segments[i]
                    if (seg.hasParaIndex && seg.paraIndex < currentPara) {
                        if (seg.paraIndex != targetPara) {
                            targetPara = seg.paraIndex
                            targetIdx = i
                        }
                    }
                }
                return if (targetIdx >= 0) targetIdx else (currentIndex - 1).coerceAtLeast(0)
            }
        }
    }

    private var generation = 0
    private var tonesGeneration = 0
    private var loadedTonesBookId = ""
    private var tonesJob: Job? = null
    private var playJob: Job? = null
    private var pollJob: Job? = null
    private var progressJob: Job? = null
    private var activeSessionId = ""
    private var currentParagraphs: List<String> = emptyList()
    private var mode: PlaybackMode = PlaybackMode.Idle

    private val sinkListener = object : ReaderAudioSinkListener {
        override fun onPlayingChanged(isPlaying: Boolean) {
            if (!active) return
            playing = isPlaying
            if (isPlaying) {
                loading = false
                paused = false
                error = null
            }
        }

        override fun onBufferingChanged(isBuffering: Boolean) {
            if (!active || paused) return
            val waiting = (mode as? PlaybackMode.Streaming)?.waitingForIndex != null
            loading = isBuffering || waiting
        }

        override fun onEnded() {
            handleSinkEnded(generation)
        }

        override fun onError(message: String) {
            if (!active) return
            failPlayback(generation, message.ifBlank { "朗读音频播放失败" })
        }
    }

    init {
        sink.setListener(sinkListener)
    }

    fun initPreferences(toneId: Long, speed: Float) {
        this.toneId = if (toneId > 0L) toneId else READER_AUDIO_DEFAULT_TONE_ID
        this.speed = normalizeReaderAudioSpeed(speed)
        if (this.toneTitle.isEmpty()) {
            this.toneTitle = resolveToneTitle(this.toneId, "")
        }
    }

    fun updateToneId(newToneId: Long) {
        val safe = if (newToneId > 0L) newToneId else READER_AUDIO_DEFAULT_TONE_ID
        toneId = safe
        toneTitle = resolveToneTitle(safe, "")
    }

    fun updateSpeed(newSpeed: Float) {
        val safe = normalizeReaderAudioSpeed(newSpeed)
        speed = safe
        if (active) {
            sink.setSpeed(safe)
        }
    }

    fun loadTones(bookId: String) {
        val clean = bookId.trim()
        if (clean.isEmpty()) return
        if (clean == loadedTonesBookId && tones.isNotEmpty()) return
        val tGen = ++tonesGeneration
        tonesJob?.cancel()
        tonesJob = scope.launch {
            val res = runCatching { api.audioTones(clean) }.getOrNull() ?: return@launch
            if (tGen != tonesGeneration) return@launch
            loadedTonesBookId = clean
            tones = res.tones
            if (toneTitle.isEmpty() || !active) {
                toneTitle = resolveToneTitle(toneId, "")
            }
        }
    }

    fun start(
        bookId: String,
        itemId: String,
        paragraphs: List<String>,
        startParagraph: Int = 0,
        toneId: Long = this.toneId,
        speed: Float = this.speed,
        preferStreamTts: Boolean = false,
    ) {
        val gen = resetForStart()
        val effectiveTone = if (toneId > 0L) toneId else READER_AUDIO_DEFAULT_TONE_ID
        val effectiveSpeed = normalizeReaderAudioSpeed(speed)
        currentParagraphs = paragraphs

        active = true
        loading = true
        playing = false
        paused = false
        streaming = false
        error = null
        this.toneId = effectiveTone
        this.speed = effectiveSpeed
        this.toneTitle = resolveToneTitle(effectiveTone, "")
        positionMs = 0L
        durationMs = 0L
        totalParagraphs = paragraphs.size
        spokenParagraph = if (paragraphs.isNotEmpty()) startParagraph.coerceIn(0, paragraphs.lastIndex) else null

        playJob = scope.launch {
            if (preferStreamTts) {
                startStream(gen, bookId, itemId, paragraphs, startParagraph, effectiveTone)
            } else {
                startWholeChapter(gen, bookId, itemId, paragraphs, startParagraph, effectiveTone)
            }
        }
    }

    fun pause() {
        if (!active || paused) return
        paused = true
        playing = false
        loading = false
        sink.pause()
    }

    fun resume() {
        if (!active || !paused) return
        paused = false
        val waiting = (mode as? PlaybackMode.Streaming)?.waitingForIndex != null
        if (!waiting) {
            sink.play()
        } else {
            loading = true
        }
    }

    fun togglePlayPause() {
        if (!active) return
        if (paused) resume() else pause()
    }

    fun stepParagraph(delta: Int) {
        if (!active || delta == 0 || currentParagraphs.isEmpty()) return
        when (val m = mode) {
            is PlaybackMode.WholeChapter -> {
                val cur = spokenParagraph ?: 0
                val targetPara = m.timeline.stepSpeakableParagraph(cur, delta, currentParagraphs.size)
                val targetMs = m.timeline.startMsFor(targetPara)
                sink.seekTo(targetMs)
                positionMs = targetMs
                spokenParagraph = targetPara
            }
            is PlaybackMode.Streaming -> {
                val cur = spokenParagraph ?: 0
                val targetSeg = m.findStepTarget(cur, delta) ?: return
                m.waitingForIndex = null
                playStreamSegment(generation, m, targetSeg)
            }
            PlaybackMode.Idle -> Unit
        }
    }

    fun stop() {
        generation++
        cancelActiveJobs()
        releaseActiveSession()
        sink.stop()
        mode = PlaybackMode.Idle
        active = false
        loading = false
        playing = false
        paused = false
        streaming = false
        positionMs = 0L
        durationMs = 0L
        spokenParagraph = null
        error = null
    }

    fun release() {
        stop()
        tonesGeneration++
        tonesJob?.cancel()
        tonesJob = null
        sink.setListener(null)
        sink.release()
    }

    private fun resetForStart(): Int {
        val gen = ++generation
        cancelActiveJobs()
        releaseActiveSession()
        sink.stop()
        mode = PlaybackMode.Idle
        return gen
    }

    private fun cancelActiveJobs() {
        playJob?.cancel()
        playJob = null
        pollJob?.cancel()
        pollJob = null
        progressJob?.cancel()
        progressJob = null
    }

    private fun releaseActiveSession() {
        val sid = activeSessionId
        activeSessionId = ""
        closeSessionAsync(sid)
    }

    private fun closeSessionAsync(sessionId: String) {
        if (sessionId.isBlank()) return
        scope.launch { runCatching { api.closePlay(sessionId) } }
    }

    private suspend fun startWholeChapter(
        gen: Int,
        bookId: String,
        itemId: String,
        paragraphs: List<String>,
        startParagraph: Int,
        requestedToneId: Long,
    ) {
        val play = try {
            api.audioPlay(bookId, itemId, requestedToneId)
        } catch (e: CancellationException) {
            throw e
        } catch (e: CoreException) {
            if (e.detail.code == "no_chapter_audio") {
                // Fanqie streams a chapter it never rendered in this tone.
                startStream(gen, bookId, itemId, paragraphs, startParagraph, requestedToneId, wholeChapterAvailable = false)
            } else {
                failPlayback(gen, formatError(e))
            }
            return
        } catch (e: Exception) {
            failPlayback(gen, formatError(e))
            return
        }
        if (gen != generation) {
            closeSessionAsync(play.sessionId)
            return
        }
        if (play.streamUrl.isBlank()) {
            closeSessionAsync(play.sessionId)
            failPlayback(gen, "未获取到官方朗读音频流")
            return
        }
        beginWholeChapterPlayback(gen, play, paragraphs, startParagraph, requestedToneId)
    }

    private fun beginWholeChapterPlayback(
        gen: Int,
        play: FanqieAudioPlay,
        paragraphs: List<String>,
        startParagraph: Int,
        requestedToneId: Long,
    ) {
        if (gen != generation) {
            closeSessionAsync(play.sessionId)
            return
        }
        activeSessionId = play.sessionId
        streaming = false
        val effectiveToneId = if (play.toneId > 0L) play.toneId else requestedToneId
        toneId = effectiveToneId
        toneTitle = resolveToneTitle(effectiveToneId, play.toneTitle)

        val safeDuration = play.durationMs.coerceAtLeast(0L)
        val timeline = ReaderAudioTimeline.build(paragraphs, safeDuration)
        val startMs = if (startParagraph > 0) timeline.startMsFor(startParagraph) else 0L

        durationMs = safeDuration
        positionMs = startMs
        spokenParagraph = if (paragraphs.isNotEmpty()) {
            timeline.paragraphAt(startMs).coerceIn(0, paragraphs.lastIndex)
        } else {
            null
        }
        mode = PlaybackMode.WholeChapter(timeline)
        loading = false

        try {
            sink.open(play.streamUrl, startPositionMs = startMs, speed = speed, playWhenReady = !paused)
        } catch (e: Exception) {
            failPlayback(gen, e.message?.takeIf { it.isNotBlank() } ?: "无法打开朗读音频")
            return
        }
        startProgressPolling(gen)
    }

    private suspend fun startStream(
        gen: Int,
        bookId: String,
        itemId: String,
        paragraphs: List<String>,
        startParagraph: Int,
        requestedToneId: Long,
        wholeChapterAvailable: Boolean = true,
    ) {
        val first = try {
            api.audioStream(
                FanqieAudioStreamRequest(
                    bookId = bookId,
                    itemId = itemId,
                    toneId = requestedToneId,
                ),
            )
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (gen != generation) return
            fallbackToWholeChapter(
                gen = gen,
                bookId = bookId,
                itemId = itemId,
                paragraphs = paragraphs,
                startParagraph = startParagraph,
                requestedToneId = requestedToneId,
                notice = streamFallbackNotice(e),
                wholeChapterAvailable = wholeChapterAvailable,
                error = e,
            )
            return
        }

        if (gen != generation) {
            closeSessionAsync(first.sessionId)
            return
        }

        activeSessionId = first.sessionId

        val offAudio = first.offAudio
        if (offAudio != null && offAudio.streamUrl.isNotBlank()) {
            val reused = if (offAudio.sessionId.isNotBlank()) offAudio else offAudio.copy(sessionId = first.sessionId)
            beginWholeChapterPlayback(gen, reused, paragraphs, startParagraph, requestedToneId)
            return
        }

        val streamToneId = if (first.toneId > 0L) first.toneId else requestedToneId
        val streamState = PlaybackMode.Streaming(
            sessionId = first.sessionId,
            bookId = bookId,
            itemId = itemId,
            toneId = streamToneId,
            taskId = first.taskId,
            fallbackTimeline = ReaderAudioTimeline.build(paragraphs, first.predictDurationMs),
        )
        streamState.enqueue(first)
        var latestGapMs = normalizePollGapMs(first.reqGapMs)

        // Tolerate brief initial synthesis warmup if the server has not emitted the first segment yet.
        var emptyPolls = 0
        // Without a whole chapter to fall back to, wait out Fanqie rendering the first sentences.
        val maxEmptyPolls = if (wholeChapterAvailable) MAX_INITIAL_EMPTY_POLLS else MAX_INITIAL_EMPTY_POLLS_NO_CHAPTER
        while (streamState.segments.isEmpty() && !streamState.isEnd && streamState.taskId.isNotBlank() && emptyPolls < maxEmptyPolls) {
            delay(latestGapMs)
            if (gen != generation) return
            val next = try {
                api.audioStream(
                    FanqieAudioStreamRequest(
                        sessionId = streamState.sessionId,
                        bookId = bookId,
                        itemId = itemId,
                        toneId = streamState.toneId,
                        taskId = streamState.taskId,
                    ),
                )
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (gen != generation) return
                fallbackToWholeChapter(
                    gen = gen,
                    bookId = bookId,
                    itemId = itemId,
                    paragraphs = paragraphs,
                    startParagraph = startParagraph,
                    requestedToneId = requestedToneId,
                    notice = streamFallbackNotice(e),
                    wholeChapterAvailable = wholeChapterAvailable,
                    error = e,
                )
                return
            }
            if (gen != generation) return
            val nextOff = next.offAudio
            if (nextOff != null && nextOff.streamUrl.isNotBlank()) {
                val reused = if (nextOff.sessionId.isNotBlank()) nextOff else nextOff.copy(sessionId = first.sessionId)
                beginWholeChapterPlayback(gen, reused, paragraphs, startParagraph, requestedToneId)
                return
            }
            streamState.enqueue(next)
            latestGapMs = normalizePollGapMs(next.reqGapMs)
            emptyPolls++
        }

        if (streamState.segments.isEmpty()) {
            fallbackToWholeChapter(
                gen = gen,
                bookId = bookId,
                itemId = itemId,
                paragraphs = paragraphs,
                startParagraph = startParagraph,
                requestedToneId = requestedToneId,
                notice = "逐句流式未返回音频片段，已切换整章官方朗读",
                wholeChapterAvailable = wholeChapterAvailable,
                error = null,
            )
            return
        }

        streaming = true
        toneId = streamState.toneId
        toneTitle = resolveToneTitle(streamState.toneId, first.toneTitle)
        durationMs = streamState.totalDurationMs()
        mode = streamState

        val startIdx = streamState.findStartIndex(first.startSentenceIndex, startParagraph)
        playStreamSegment(gen, streamState, startIdx)
        startProgressPolling(gen)

        if (!streamState.isEnd && streamState.taskId.isNotBlank()) {
            startStreamPoller(gen, streamState, latestGapMs)
        }
    }

    private suspend fun fallbackToWholeChapter(
        gen: Int,
        bookId: String,
        itemId: String,
        paragraphs: List<String>,
        startParagraph: Int,
        requestedToneId: Long,
        notice: String,
        wholeChapterAvailable: Boolean,
        error: Exception?,
    ) {
        if (gen != generation) return
        if (!wholeChapterAvailable) {
            failPlayback(gen, error?.let(::formatError) ?: "这一章暂无该音色的官方朗读")
            return
        }
        releaseActiveSession()
        onNotice(notice)
        startWholeChapter(gen, bookId, itemId, paragraphs, startParagraph, requestedToneId)
    }

    private fun startStreamPoller(gen: Int, s: PlaybackMode.Streaming, initialGapMs: Long) {
        pollJob?.cancel()
        pollJob = scope.launch {
            var gapMs = initialGapMs
            while (isActive && gen == generation && !s.isEnd) {
                delay(gapMs)
                if (gen != generation) return@launch
                val batch = try {
                    api.audioStream(
                        FanqieAudioStreamRequest(
                            sessionId = s.sessionId,
                            bookId = s.bookId,
                            itemId = s.itemId,
                            toneId = s.toneId,
                            taskId = s.taskId,
                        ),
                    )
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    if (gen != generation) return@launch
                    s.pollError = formatError(e)
                    s.isEnd = true
                    if (s.waitingForIndex != null) {
                        s.waitingForIndex = null
                        failPlayback(gen, s.pollError ?: "逐句流式拉取失败")
                    }
                    return@launch
                }
                if (gen != generation) return@launch
                s.enqueue(batch)
                durationMs = s.totalDurationMs()
                if (batch.reqGapMs > 0) {
                    gapMs = normalizePollGapMs(batch.reqGapMs)
                }
                val waiting = s.waitingForIndex
                if (waiting != null) {
                    if (waiting < s.segments.size) {
                        s.waitingForIndex = null
                        playStreamSegment(gen, s, waiting)
                    } else if (s.isEnd) {
                        s.waitingForIndex = null
                        finishChapter(gen)
                    }
                }
            }
        }
    }

    private fun playStreamSegment(gen: Int, s: PlaybackMode.Streaming, index: Int) {
        if (gen != generation || index !in s.segments.indices) return
        val seg = s.segments[index]
        s.currentIndex = index
        s.waitingForIndex = null

        val prefixMs = s.prefixDurationMs(index)
        val totalDur = s.totalDurationMs()
        positionMs = prefixMs
        durationMs = totalDur
        updateStreamingSpokenParagraph(s, seg, prefixMs, totalDur)
        loading = false

        try {
            sink.open(seg.streamUrl, startPositionMs = 0L, speed = speed, playWhenReady = !paused)
        } catch (e: Exception) {
            failPlayback(gen, e.message?.takeIf { it.isNotBlank() } ?: "无法播放流式朗读片段")
        }
    }

    private fun updateStreamingSpokenParagraph(
        s: PlaybackMode.Streaming,
        seg: FanqieAudioStreamSegment,
        absPositionMs: Long,
        totalDurationMs: Long,
    ) {
        if (currentParagraphs.isEmpty()) {
            spokenParagraph = null
            return
        }
        spokenParagraph = if (seg.hasParaIndex) {
            seg.paraIndex.coerceIn(0, currentParagraphs.lastIndex)
        } else {
            if (totalDurationMs > 0L && totalDurationMs != s.fallbackTimeline.durationMs) {
                s.fallbackTimeline = ReaderAudioTimeline.build(currentParagraphs, totalDurationMs)
            }
            s.fallbackTimeline.paragraphAt(absPositionMs).coerceIn(0, currentParagraphs.lastIndex)
        }
    }

    private fun startProgressPolling(gen: Int) {
        progressJob?.cancel()
        progressJob = scope.launch {
            while (isActive && gen == generation && active) {
                delay(pollIntervalMs)
                if (gen != generation || !active) return@launch
                syncProgressFromSink()
            }
        }
    }

    private fun syncProgressFromSink() {
        when (val m = mode) {
            is PlaybackMode.WholeChapter -> {
                val pos = sink.positionMs().coerceAtLeast(0L)
                val sinkDur = sink.durationMs().coerceAtLeast(0L)
                val effectiveDur = if (sinkDur > 0L) sinkDur else durationMs
                if (effectiveDur > 0L && effectiveDur != m.timeline.durationMs) {
                    m.timeline = ReaderAudioTimeline.build(currentParagraphs, effectiveDur)
                }
                positionMs = pos
                if (effectiveDur > 0L) durationMs = effectiveDur
                if (currentParagraphs.isNotEmpty()) {
                    spokenParagraph = m.timeline.paragraphAt(pos).coerceIn(0, currentParagraphs.lastIndex)
                }
            }
            is PlaybackMode.Streaming -> {
                if (m.waitingForIndex != null || m.currentIndex !in m.segments.indices) return
                val seg = m.segments[m.currentIndex]
                val segPos = sink.positionMs().coerceAtLeast(0L)
                val segDur = sink.durationMs().coerceAtLeast(0L)
                if (segDur > 0L) {
                    m.updateSegmentDuration(m.currentIndex, segDur)
                }
                val totalDur = m.totalDurationMs()
                val absPos = (m.prefixDurationMs(m.currentIndex) + segPos).coerceAtLeast(0L)
                positionMs = absPos
                durationMs = totalDur
                updateStreamingSpokenParagraph(m, seg, absPos, totalDur)
            }
            PlaybackMode.Idle -> Unit
        }
    }

    private fun handleSinkEnded(gen: Int) {
        if (gen != generation || !active) return
        when (val m = mode) {
            is PlaybackMode.WholeChapter -> finishChapter(gen)
            is PlaybackMode.Streaming -> {
                val segDur = sink.durationMs().coerceAtLeast(0L)
                if (segDur > 0L) m.updateSegmentDuration(m.currentIndex, segDur)
                val nextIdx = m.currentIndex + 1
                when {
                    nextIdx < m.segments.size -> playStreamSegment(gen, m, nextIdx)
                    m.isEnd -> {
                        if (m.pollError != null) {
                            failPlayback(gen, m.pollError ?: "逐句流式拉取失败")
                        } else {
                            finishChapter(gen)
                        }
                    }
                    else -> {
                        m.waitingForIndex = nextIdx
                        playing = false
                        loading = true
                    }
                }
            }
            PlaybackMode.Idle -> Unit
        }
    }

    private fun finishChapter(gen: Int) {
        if (gen != generation) return
        generation++
        cancelActiveJobs()
        releaseActiveSession()
        sink.stop()
        mode = PlaybackMode.Idle
        active = false
        loading = false
        playing = false
        paused = false
        streaming = false
        spokenParagraph = null
        onChapterFinished()
    }

    private fun failPlayback(gen: Int, message: String) {
        if (gen != generation) return
        generation++
        cancelActiveJobs()
        releaseActiveSession()
        sink.stop()
        mode = PlaybackMode.Idle
        active = false
        loading = false
        playing = false
        paused = false
        streaming = false
        spokenParagraph = null
        error = message
        onError(message)
    }

    private fun resolveToneTitle(id: Long, serverTitle: String): String {
        val clean = serverTitle.trim()
        if (clean.isNotEmpty()) return clean
        tones.firstOrNull { it.id == id }?.let { return it.label }
        DEFAULT_READER_AUDIO_TONES.firstOrNull { it.id == id }?.let { return it.label }
        return "官方朗读"
    }

    private fun normalizePollGapMs(reqGapMs: Int): Long {
        val raw = if (reqGapMs > 0) reqGapMs else DEFAULT_STREAM_POLL_GAP_MS
        return raw.coerceIn(MIN_STREAM_POLL_GAP_MS, MAX_STREAM_POLL_GAP_MS).toLong()
    }

    private fun streamFallbackNotice(e: Throwable): String {
        if (e is CoreException) {
            val msg = e.detail.message.trim()
            val needLogin = e.status == 401 || e.detail.code == "need_login"
            if (needLogin) {
                return when {
                    msg.contains("暂未开放") || msg.contains("102049") ->
                        "当前账号暂未开放逐句流式，已切换整章官方朗读"
                    msg.contains("登录") ->
                        "未登录番茄账号，已切换整章官方朗读"
                    msg.isNotEmpty() ->
                        "${msg}，已切换整章官方朗读"
                    else ->
                        "需登录番茄账号使用逐句流式，已切换整章官方朗读"
                }
            }
        }
        return "逐句流式暂不可用，已切换整章官方朗读"
    }

    private fun formatError(e: Throwable): String = when (e) {
        is CoreException -> e.detail.message.ifBlank { "朗读请求失败 (HTTP ${e.status})" }
        else -> e.message?.takeIf { it.isNotBlank() } ?: "朗读请求失败"
    }

    companion object {
        const val PROGRESS_POLL_INTERVAL_MS = 250L
        const val DEFAULT_STREAM_POLL_GAP_MS = 800
        const val MIN_STREAM_POLL_GAP_MS = 300
        const val MAX_STREAM_POLL_GAP_MS = 3_000
        private const val MAX_INITIAL_EMPTY_POLLS = 2
        private const val MAX_INITIAL_EMPTY_POLLS_NO_CHAPTER = 10
    }
}
