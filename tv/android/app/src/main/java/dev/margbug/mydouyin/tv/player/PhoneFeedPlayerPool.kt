package dev.margbug.mydouyin.tv.player

import android.app.ActivityManager
import android.content.Context
import android.view.TextureView
import androidx.annotation.OptIn
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.requiredSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.unit.DpSize
import androidx.compose.ui.viewinterop.AndroidView
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.VideoSize
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.DefaultLoadControl
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.dash.DashMediaSource
import androidx.media3.exoplayer.hls.HlsMediaSource
import androidx.media3.exoplayer.source.MediaSource
import androidx.media3.exoplayer.source.MergingMediaSource
import androidx.media3.exoplayer.source.ProgressiveMediaSource
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.StreamType
import dev.margbug.mydouyin.tv.core.VideoScaleMode
import dev.margbug.mydouyin.tv.image.CoverImages
import dev.margbug.mydouyin.tv.ui.prefetchKey
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/** One page of the short feed as the pool sees it: what to resolve, and the art to prefetch. */
internal data class FeedPoolEntry(
    val request: PlayRequest,
    val isLive: Boolean,
    val coverUrl: String = "",
    val avatarUrl: String = "",
) {
    val key: String get() = prefetchKey(request)
}

/** How many warm players a device keeps: three on phones and tablets, one on low-RAM devices. */
internal fun feedPoolCapacity(isTv: Boolean, lowRam: Boolean): Int = when {
    isTv -> 0
    lowRam -> 1
    else -> 3
}

internal fun Context.isLowRamDevice(): Boolean =
    (getSystemService(Context.ACTIVITY_SERVICE) as? ActivityManager)?.isLowRamDevice == true

/**
 * The pages the pool should hold around [index]: the page before and the one after stay (the
 * active one too, as the still frame shown until the main player draws), and only the page after
 * is resolved anew. A single-slot pool keeps just the page after. Live rooms are never warmed: the
 * core keeps one live puller and a second would end the one on screen.
 */
internal data class PoolPlan(val keep: Set<Int>, val warm: Int?)

internal fun planFeedPool(index: Int, pages: List<FeedPoolEntry>, capacity: Int): PoolPlan {
    if (capacity <= 0 || index !in pages.indices) return PoolPlan(emptySet(), null)
    val next = (index + 1).takeIf { it in pages.indices && !pages[it].isLive }
    if (capacity == 1) return PoolPlan(setOfNotNull(next), next)
    val keep = listOf(index - 1, index, index + 1).filter { it in pages.indices && !pages[it].isLive }.toSet()
    return PoolPlan(keep, next)
}

/**
 * The phone short feed's warm ring (iOS `FeedPlayerPool`): next to the main player, which keeps
 * playing the active video, up to three muted, paused ExoPlayers hold frame 0 of the pages around
 * it, so a swipe lands on a picture instead of cover and spinner. The next page's stream is the
 * session the view model prefetches for that page anyway ([sharedSession]): one `/api/v1/play` per
 * swipe, and the main player takes that same session over when the page becomes active. The pool
 * never closes a session; the view model owns them.
 */
@OptIn(UnstableApi::class)
internal class PhoneFeedPlayerPool(
    private val context: Context,
    private val scope: CoroutineScope,
    private val client: () -> CoreClient?,
    val capacity: Int,
    /** The view model's prefetched session for a page, started if it is not in flight; null when it has none. */
    private val sharedSession: suspend (PlayRequest) -> PlaySession?,
    private val newPlayer: (Context) -> ExoPlayer = ::warmPlayer,
) {
    inner class Slot {
        var index by mutableStateOf<Int?>(null)
            internal set
        var key: String? = null
            internal set
        var player by mutableStateOf<ExoPlayer?>(null)
            internal set
        internal var job: Job? = null
        /** True once frame 0 is on the slot's surface. */
        var ready by mutableStateOf(false)
            internal set
        var aspect by mutableFloatStateOf(9f / 16f)
            internal set

        internal val listener = object : Player.Listener {
            override fun onRenderedFirstFrame() {
                ready = true
            }

            override fun onVideoSizeChanged(videoSize: VideoSize) {
                if (videoSize.width > 0 && videoSize.height > 0) {
                    aspect = videoSize.width * videoSize.pixelWidthHeightRatio / videoSize.height
                }
            }

            override fun onPlayerError(error: PlaybackException) {
                if (!ready) release(this@Slot)
            }
        }
    }

    val slots: List<Slot> = List(capacity.coerceAtLeast(0)) { Slot() }
    private var prefetched: Set<String> = emptySet()
    private var released = false

    fun slotFor(index: Int): Slot? = slots.firstOrNull { it.index == index }

    /** The page [index] is on screen: keep its neighbours, warm the next one, prefetch art for +1…+3. */
    fun activate(index: Int, pages: List<FeedPoolEntry>) {
        if (released) return
        prefetchArtwork(index, pages)
        val plan = planFeedPool(index, pages, capacity)
        for (slot in slots) {
            val i = slot.index ?: continue
            val stillMatches = i in pages.indices && slot.key == pages[i].key
            if (i !in plan.keep || !stillMatches) {
                release(slot)
                continue
            }
            slot.player?.playWhenReady = false
        }
        val next = plan.warm ?: return
        val entry = pages[next]
        if (slots.any { it.index == next && it.key == entry.key }) return
        val slot = slots.firstOrNull { it.index == null }
            ?: slots.filter { it.index != index }.maxByOrNull { kotlin.math.abs((it.index ?: 0) - next) }
            ?: return
        release(slot)
        warm(slot, next, entry)
    }

    private fun warm(slot: Slot, index: Int, entry: FeedPoolEntry) {
        val core = client() ?: return
        slot.index = index
        slot.key = entry.key
        slot.ready = false
        // ExoPlayer is bound to the main looper: resume there after the network call, whatever the caller's dispatcher.
        slot.job = scope.launch(Dispatchers.Main.immediate) {
            val session = try {
                sharedSession(entry.request)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                null
            }
            if (session == null) {
                if (slot.key == entry.key) slot.index = null
                return@launch
            }
            if (released || slot.key != entry.key) return@launch
            val player = slot.player ?: newPlayer(context).also {
                it.addListener(slot.listener)
                slot.player = it
            }
            player.volume = 0f
            player.playWhenReady = false
            player.repeatMode = Player.REPEAT_MODE_OFF
            player.setMediaSource(coreMediaSource(core, session))
            player.prepare()
        }
    }

    private fun release(slot: Slot) {
        slot.job?.cancel()
        slot.job = null
        slot.player?.let {
            it.removeListener(slot.listener)
            it.release()
        }
        slot.player = null
        slot.index = null
        slot.key = null
        slot.ready = false
    }

    private fun prefetchArtwork(index: Int, pages: List<FeedPoolEntry>) {
        val urls = (index + 1..index + 3).mapNotNull { pages.getOrNull(it) }
            .flatMap { listOf(it.coverUrl, it.avatarUrl) }
            .filter { it.isNotBlank() }
            .toSet()
        val fresh = urls - prefetched
        prefetched = urls
        if (fresh.isNotEmpty()) CoverImages.prefetch(context, fresh.toList())
    }

    /** Releases every player; the pool is done. */
    fun releaseAll() {
        released = true
        slots.forEach(::release)
        prefetched = emptySet()
    }
}

@OptIn(UnstableApi::class)
private fun warmPlayer(context: Context): ExoPlayer {
    // A warm page needs frame 0, not a buffer: keep its download small next to the main player.
    val load = DefaultLoadControl.Builder()
        .setBufferDurationsMs(1_000, 2_500, 500, 500)
        .setPrioritizeTimeOverSizeThresholds(true)
        .build()
    return ExoPlayer.Builder(context).setLoadControl(load).waitForSlowCodecRelease(context).build().also {
        it.videoScalingMode = C.VIDEO_SCALING_MODE_SCALE_TO_FIT
    }
}

/** A core session's stream (plus its separate audio track, if any) through the core's loopback client. */
@OptIn(UnstableApi::class)
internal fun coreMediaSource(core: CoreClient, s: PlaySession, metadata: MediaMetadata? = null): MediaSource {
    val http = OkHttpDataSource.Factory(core.http).setDefaultRequestProperties(s.headers)
    val item = MediaItem.Builder().setUri(s.streamUrl).apply {
        when (s.streamKind) {
            StreamType.HLS -> setMimeType(MimeTypes.APPLICATION_M3U8)
            StreamType.DASH -> setMimeType(MimeTypes.APPLICATION_MPD)
            StreamType.PROGRESSIVE -> Unit
        }
        metadata?.let(::setMediaMetadata)
    }.build()
    val video = when (s.streamKind) {
        StreamType.HLS -> HlsMediaSource.Factory(http).setAllowChunklessPreparation(true).createMediaSource(item)
        StreamType.DASH -> DashMediaSource.Factory(http).createMediaSource(item)
        StreamType.PROGRESSIVE -> ProgressiveMediaSource.Factory(http).createMediaSource(item)
    }
    if (s.audioUrl.isEmpty()) return video
    return MergingMediaSource(true, video, ProgressiveMediaSource.Factory(http).createMediaSource(MediaItem.fromUri(s.audioUrl)))
}

/**
 * A warm slot's frame 0 on a TextureView: it draws in the window, over the main player's
 * SurfaceView, so the active page can show it until the main player has its own first frame.
 */
@Composable
internal fun WarmSlotFrame(slot: PhoneFeedPlayerPool.Slot, scale: VideoScaleMode, modifier: Modifier = Modifier) {
    val player = slot.player ?: return
    BoxWithConstraints(modifier.fillMaxSize().clipToBounds()) {
        val fit = fittedVideoSize(maxWidth, maxHeight, slot.aspect)
        val size = when (scale) {
            VideoScaleMode.FIT_CENTER, VideoScaleMode.FIT_TOP -> fit
            VideoScaleMode.STRETCH_FILL -> DpSize(maxWidth, maxHeight)
            VideoScaleMode.CROP_ZOOM -> {
                val grow = maxOf(maxWidth / fit.width, maxHeight / fit.height)
                DpSize(fit.width * grow, fit.height * grow)
            }
        }
        val align = if (scale == VideoScaleMode.FIT_TOP) Alignment.TopCenter else Alignment.Center
        Box(Modifier.fillMaxSize(), contentAlignment = align) {
            AndroidView(
                factory = { TextureView(it) },
                modifier = Modifier.requiredSize(size),
                update = { view -> player.setVideoTextureView(view) },
                onRelease = { view -> player.clearVideoTextureView(view) },
            )
        }
    }
}
