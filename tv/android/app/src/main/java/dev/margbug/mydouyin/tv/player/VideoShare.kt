package dev.margbug.mydouyin.tv.player

import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.StreamType
import dev.margbug.mydouyin.tv.ui.VideoDownload
import dev.margbug.mydouyin.tv.ui.commentTargetId
import java.io.File
import java.io.OutputStream
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import okhttp3.Request

private val BVID = Regex("BV[0-9A-Za-z]{10}")
private val YOUTUBE_ID = Regex("[0-9A-Za-z_-]{11}")
private val DIGITS = Regex("\\d+")

/** The public web page of a video or live room (#742), or null where the platform has no stable link for it. */
internal fun shareUrl(source: Mode, id: String): String? {
    val live = id.removePrefix("live:").takeIf { id.startsWith("live:") }
    return when (source) {
        Mode.DOUYIN -> when {
            live != null -> live.takeIf { it.isNotBlank() }?.let { "https://live.douyin.com/$it" }
            DIGITS.matches(id) -> "https://www.douyin.com/video/$id"
            else -> null
        }
        Mode.TIKTOK -> if (DIGITS.matches(id)) "https://www.tiktok.com/@/video/$id" else null
        Mode.BILI -> when {
            live != null -> live.takeIf { DIGITS.matches(it) }?.let { "https://live.bilibili.com/$it" }
            id.startsWith("ss") || id.startsWith("ep") -> id.takeIf { DIGITS.matches(it.drop(2)) }?.let { "https://www.bilibili.com/bangumi/play/$it" }
            else -> BVID.find(id)?.value?.let { "https://www.bilibili.com/video/$it" }
        }
        Mode.YOUTUBE -> if (YOUTUBE_ID.matches(id)) "https://youtu.be/$id" else null
        else -> null
    }
}

/** The playing item's link: the episode on screen (a Douyin mix or Bili 合集 video) before the series. */
internal fun sessionShareUrl(s: PlaySession): String? = shareUrl(s.source, commentTargetId(s)) ?: shareUrl(s.source, s.id)

/** The system share sheet with the title and link as plain text. */
internal fun shareIntent(title: String, url: String): Intent {
    val send = Intent(Intent.ACTION_SEND)
        .setType("text/plain")
        .putExtra(Intent.EXTRA_SUBJECT, title)
        .putExtra(Intent.EXTRA_TEXT, listOf(title.trim(), url).filter { it.isNotEmpty() }.joinToString("\n"))
    return Intent.createChooser(send, "分享到").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
}

/** Why [s] cannot be saved as one file, or null when it can: one progressive stream holding both picture and sound. */
internal fun videoDownloadRefusal(s: PlaySession): String? = when {
    s.isLive -> "直播不能下载"
    s.source == Mode.XIMALAYA -> "音频节目不能下载"
    s.streamKind != StreamType.PROGRESSIVE || s.audioUrl.isNotEmpty() -> "这个视频是分段或音画分离的流，暂不支持下载"
    s.streamUrl.isBlank() -> "播放地址暂不可用，请稍后重试"
    else -> null
}

/** The download button's words: start one, or how far the running one is and that a tap cancels it. */
internal fun videoDownloadLabel(d: VideoDownload?): String = when {
    d == null -> "下载视频"
    d.progress < 0f -> "下载中 · 点按取消"
    else -> "下载中 ${(d.progress * 100).toInt()}% · 取消"
}

/** A title made safe as a file name, or [fallback] when nothing is left. */
internal fun videoFileName(title: String, fallback: String): String =
    title.replace(Regex("[\\\\/:*?\"<>|\\p{Cntrl}#]"), " ").replace(Regex("\\s+"), " ").trim().take(60).ifEmpty { fallback }

/**
 * Streams [s] from the core's loopback media server into Movies/MyDouyin (app Movies before Android 10), reporting
 * [onProgress] 0..1 or -1 while the size is unknown. A failure or cancellation leaves no partial file behind.
 */
internal suspend fun saveVideo(context: Context, core: CoreClient, s: PlaySession, name: String, onProgress: suspend (Float) -> Unit): String {
    val request = Request.Builder().url(s.streamUrl).apply { s.headers.forEach { (k, v) -> header(k, v) } }.build()
    core.http.newCall(request).execute().use { response ->
        check(response.isSuccessful) { "HTTP ${response.code}" }
        val body = checkNotNull(response.body)
        val type = body.contentType()?.let { "${it.type}/${it.subtype}" }?.takeIf { it.startsWith("video/") } ?: "video/mp4"
        val ext = when (type) {
            "video/x-flv" -> "flv"
            "video/webm" -> "webm"
            else -> "mp4"
        }
        val total = body.contentLength()
        suspend fun copy(out: OutputStream) {
            val buf = ByteArray(64 * 1024)
            var done = 0L
            var shown = -1
            body.byteStream().use { input ->
                while (true) {
                    currentCoroutineContext().ensureActive()
                    val n = input.read(buf)
                    if (n < 0) break
                    out.write(buf, 0, n)
                    done += n
                    val pct = if (total > 0) (done * 100 / total).toInt() else -1
                    if (pct != shown) {
                        shown = pct
                        onProgress(if (pct < 0) -1f else pct / 100f)
                    }
                }
            }
        }
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) {
            val dir = context.getExternalFilesDir(Environment.DIRECTORY_MOVIES) ?: context.filesDir
            val file = File(dir, "$name.$ext")
            try {
                file.outputStream().use { copy(it) }
            } catch (e: Throwable) {
                file.delete()
                throw e
            }
            return file.absolutePath
        }
        val resolver = context.contentResolver
        val folder = "${Environment.DIRECTORY_MOVIES}/MyDouyin"
        val values = ContentValues().apply {
            put(MediaStore.Video.Media.DISPLAY_NAME, "$name.$ext")
            put(MediaStore.Video.Media.MIME_TYPE, type)
            put(MediaStore.Video.Media.RELATIVE_PATH, folder)
            put(MediaStore.Video.Media.IS_PENDING, 1)
        }
        val uri = checkNotNull(resolver.insert(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, values))
        try {
            checkNotNull(resolver.openOutputStream(uri)).use { copy(it) }
            check(resolver.update(uri, ContentValues().apply { put(MediaStore.Video.Media.IS_PENDING, 0) }, null, null) == 1)
        } catch (e: Throwable) {
            resolver.delete(uri, null, null)
            throw e
        }
        return "$folder/$name.$ext"
    }
}
