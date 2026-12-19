package dev.margbug.mydouyin.tv.player

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.State
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import coil3.request.ImageRequest
import coil3.request.SuccessResult
import coil3.size.Size
import coil3.toBitmap
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.SeekFrame
import dev.margbug.mydouyin.tv.core.SeekPreview
import dev.margbug.mydouyin.tv.ui.LocalImageLoader
import kotlinx.coroutines.CancellationException
import kotlin.math.roundToInt

/** A frame's box in a decoded sheet's pixels: x, y, width, height. */
internal data class SeekCrop(val x: Int, val y: Int, val width: Int, val height: Int)

/**
 * Where [this] frame is in a decoded sheet [bitmapWidth]×[bitmapHeight] pixels big, which may be
 * scaled from the sheet's own size; null when the frame falls outside it.
 */
internal fun SeekFrame.cropIn(bitmapWidth: Int, bitmapHeight: Int): SeekCrop? {
    if (bitmapWidth <= 0 || bitmapHeight <= 0 || sheetWidth <= 0) return null
    val scale = bitmapWidth.toFloat() / sheetWidth
    val left = (x * scale).roundToInt()
    val top = (y * scale).roundToInt()
    if (left >= bitmapWidth || top >= bitmapHeight) return null
    val w = (width * scale).roundToInt().coerceAtMost(bitmapWidth - left)
    val h = (height * scale).roundToInt().coerceAtMost(bitmapHeight - top)
    if (w <= 0 || h <= 0) return null
    return SeekCrop(left, top, w, h)
}

internal const val SEEK_PREVIEW_TAG = "seek_preview"

/**
 * The seek preview a session's [endpoint] names (Bilibili's, YouTube's storyboards, #758): null while it
 * loads, and for good when there is none or it failed, the time then showing alone.
 */
@Composable
internal fun rememberSeekPreview(client: CoreClient?, endpoint: String?): State<SeekPreview?> =
    produceState<SeekPreview?>(null, endpoint, client) {
        value = null
        if (endpoint.isNullOrEmpty() || client == null) return@produceState
        value = try {
            client.seekPreview(endpoint).takeIf { it.count > 0 }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            null
        }
    }

/**
 * The seek preview frame for [positionMs], [frameWidth] wide, cut from its sprite sheet as the
 * core's image proxy serves it (through the cover cache). Nothing when there is no frame there;
 * a dark box while its sheet loads.
 */
@Composable
internal fun SeekPreviewThumb(preview: SeekPreview?, positionMs: Long, modifier: Modifier = Modifier, frameWidth: Dp = 160.dp) {
    val frame = preview?.frameAt(positionMs) ?: return
    val loader = LocalImageLoader.current ?: return
    val context = LocalContext.current
    val sheet by produceState<Pair<String, ImageBitmap?>?>(null, frame.url, loader) {
        val result = loader.execute(ImageRequest.Builder(context).data(frame.url).size(Size.ORIGINAL).build())
        value = frame.url to (result as? SuccessResult)?.image?.toBitmap()?.asImageBitmap()
    }
    val height = frameWidth * (frame.height.toFloat() / frame.width)
    Box(modifier.testTag(SEEK_PREVIEW_TAG).size(frameWidth, height).clip(RoundedCornerShape(8.dp)).background(Color(0xFF1A1A1A))) {
        val bitmap = sheet?.takeIf { it.first == frame.url }?.second ?: return@Box
        val crop = frame.cropIn(bitmap.width, bitmap.height) ?: return@Box
        Canvas(Modifier.size(frameWidth, height)) {
            drawImage(
                bitmap,
                srcOffset = IntOffset(crop.x, crop.y),
                srcSize = IntSize(crop.width, crop.height),
                dstSize = IntSize(size.width.roundToInt(), size.height.roundToInt()),
            )
        }
    }
}
