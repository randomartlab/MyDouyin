package dev.margbug.mydouyin.tv.player

import android.os.Build
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.view.TextureView
import android.view.View
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.DpSize
import androidx.compose.ui.viewinterop.AndroidView
import androidx.media3.common.Player
import androidx.media3.common.VideoSize
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.VideoScaleMode

// Pre-N TV overlays can keep the decoder buffer width when the portrait view shrinks (#615).
internal fun shouldUseTextureViewForTv(sdkInt: Int = Build.VERSION.SDK_INT): Boolean =
    sdkInt <= Build.VERSION_CODES.M

internal fun resolveMeasuredVideoAspect(size: VideoSize, session: PlaySession?): Float? {
    if (size.width <= 0 || size.height <= 0) return null
    val rawRatio = size.width.toFloat() / size.height
    val sar = size.pixelWidthHeightRatio
    // Some TV decoders report a wide SAR for HD portrait streams. Require both portrait signals.
    val portrait = size.height > size.width && session?.isVertical == true && session.aspectRatio < 1f
    if (!sar.isFinite() || sar <= 0f || (portrait && sar > 1.05f)) return rawRatio
    return (rawRatio * sar).takeIf { it.isFinite() && it > 0f }
}

internal fun tvVideoSurfaceSize(width: Dp, height: Dp, aspect: Float, mode: VideoScaleMode): DpSize =
    when (mode) {
        VideoScaleMode.FIT_CENTER, VideoScaleMode.FIT_TOP -> fittedVideoSize(width, height, aspect)
        VideoScaleMode.CROP_ZOOM -> DpSize(maxOf(width, height * aspect), maxOf(height, width / aspect))
        VideoScaleMode.STRETCH_FILL -> DpSize(width, height)
    }

@Composable
fun PlayerSurface(pb: PlaybackController, modifier: Modifier = Modifier) {
    // Keep Hongguo HEVC on the direct video surface on legacy Amlogic (#734).
    val texture = shouldUseTextureViewForTv() && !pb.session.needsAmlogicHevcWorkaround
    key(texture) { VideoOutput(pb, modifier, texture) }
}

@Composable
private fun VideoOutput(pb: PlaybackController, modifier: Modifier, texture: Boolean) {
    val player = pb.player
    val frameReady = pb.renderedFirstFrame
    val sessionId = pb.session?.sessionId
    AndroidView<View>(
        factory = { context ->
            if (texture) TextureView(context) else SurfaceView(context).apply {
                holder.addCallback(object : SurfaceHolder.Callback {
                    override fun surfaceCreated(holder: SurfaceHolder) = refreshHole()
                    override fun surfaceChanged(holder: SurfaceHolder, format: Int, width: Int, height: Int) = refreshHole()
                    override fun surfaceDestroyed(holder: SurfaceHolder) = Unit
                })
            }
        },
        modifier = modifier,
        onRelease = { it.bindPlayer(null) },
        update = { view ->
            view.bindPlayer(player)
            // Refresh the hole even when clean-screen mode hides the controls (#265).
            if (view is SurfaceView && frameReady && sessionId != null) view.refreshHole()
        },
    )
}

private fun SurfaceView.refreshHole() {
    parent?.requestTransparentRegion(this)
    invalidate()
}

private fun View.bindPlayer(player: Player?) {
    val previous = tag as? Player
    if (previous === player) return
    // The controller may already own a different player when this view is released.
    when (this) {
        is TextureView -> {
            previous?.clearVideoTextureView(this)
            player?.setVideoTextureView(this)
        }
        is SurfaceView -> {
            previous?.clearVideoSurfaceView(this)
            player?.setVideoSurfaceView(this)
        }
    }
    tag = player
}
