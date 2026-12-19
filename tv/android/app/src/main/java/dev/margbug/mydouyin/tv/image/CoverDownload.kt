package dev.margbug.mydouyin.tv.image

import android.app.Application
import android.content.ContentValues
import android.content.Context
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import androidx.lifecycle.viewModelScope
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.ToastLevel
import dev.margbug.mydouyin.tv.ui.AppViewModel
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.Request
import okio.ByteString.Companion.decodeHex

internal fun AppViewModel.downloadCover(url: String) {
    val core = client
    if (core == null || url.isBlank()) {
        showToast("封面暂不可用，请刷新后重试", ToastLevel.ERROR)
        return
    }
    viewModelScope.launch {
        val location = try {
            withContext(Dispatchers.IO) { saveImage(getApplication<Application>(), core, url) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            showToast("下载封面失败，请检查网络和存储空间后重试", ToastLevel.ERROR)
            return@launch
        }
        showToast("已保存封面：$location")
    }
}

/** What a batch save tells the user: everything, part, or none of [total] pictures landed. */
internal fun imageSaveSummary(saved: Int, total: Int): Pair<String, ToastLevel> = when {
    saved == 0 -> "保存图片失败，请检查网络和存储空间后重试" to ToastLevel.ERROR
    saved == total -> "已保存 $saved/$total 张图片到相册" to ToastLevel.INFO
    else -> "已保存 $saved/$total 张图片，${total - saved} 张失败" to ToastLevel.WARN
}

/**
 * Saves the pictures of a post (#737) one after another, in order, numbered under one name so they sort as
 * they were posted; one that fails does not stop the rest.
 */
internal fun AppViewModel.downloadImages(urls: List<String>) {
    val core = client
    val wanted = urls.filter { it.isNotBlank() }
    if (core == null || wanted.isEmpty()) {
        showToast("图片暂不可用，请刷新后重试", ToastLevel.ERROR)
        return
    }
    if (wanted.size > 1) showToast("正在保存 ${wanted.size} 张图片…")
    viewModelScope.launch {
        val stamp = System.currentTimeMillis()
        val app = getApplication<Application>()
        var saved = 0
        wanted.forEachIndexed { i, url ->
            val ok = try {
                withContext(Dispatchers.IO) { saveImage(app, core, url, "MyDouyin_${stamp}_${i + 1}") }
                true
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                false
            }
            if (ok) saved++
        }
        val (message, level) = imageSaveSummary(saved, wanted.size)
        showToast(message, level)
    }
}

// coverUrl/sessionCoverUrl already proxy remote images. Some core responses use a relative path.
internal fun CoreClient.resolveCoverUrl(url: String): HttpUrl {
    val resolved = requireNotNull(endpoint.apiBaseUrl.toHttpUrl().resolve(url))
    require(isCoreUrl(resolved) && resolved.encodedPath == "/api/v1/image")
    return resolved
}

private const val MAX_COVER_BYTES = 12L * 1024 * 1024

internal fun saveImage(context: Context, core: CoreClient, url: String, name: String = "MyDouyin_${System.currentTimeMillis()}"): String {
    val request = Request.Builder().url(core.resolveCoverUrl(url))
        .header("Accept", "image/webp,image/jpeg,image/png,image/gif")
        .build()
    core.http.newCall(request).execute().use { response ->
        check(response.isSuccessful)
        val source = checkNotNull(response.body).source()
        val mime = when {
            source.rangeEquals(0, "ffd8ff".decodeHex()) -> "image/jpeg"
            source.rangeEquals(0, "89504e470d0a1a0a".decodeHex()) -> "image/png"
            source.rangeEquals(0, "52494646".decodeHex()) && source.rangeEquals(8, "57454250565038".decodeHex()) -> "image/webp"
            // GIF87a / GIF89a: animated stickers save as-is.
            source.rangeEquals(0, "474946383761".decodeHex()) || source.rangeEquals(0, "474946383961".decodeHex()) -> "image/gif"
            else -> error("Invalid cover image")
        }
        check(!source.request(MAX_COVER_BYTES + 1))
        val ext = if (mime == "image/jpeg") "jpg" else mime.substringAfter('/')
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) {
            val dir = context.getExternalFilesDir(Environment.DIRECTORY_PICTURES) ?: context.filesDir
            val file = File.createTempFile("${name}_", ".$ext", dir)
            try {
                file.outputStream().use { source.inputStream().copyTo(it) }
            } catch (e: Exception) {
                file.delete()
                throw e
            }
            return file.absolutePath
        }

        val resolver = context.contentResolver
        val folder = "${Environment.DIRECTORY_PICTURES}/MyDouyin"
        val values = ContentValues().apply {
            put(MediaStore.Images.Media.DISPLAY_NAME, "$name.$ext")
            put(MediaStore.Images.Media.MIME_TYPE, mime)
            put(MediaStore.Images.Media.RELATIVE_PATH, folder)
            put(MediaStore.Images.Media.IS_PENDING, 1)
        }
        val uri = checkNotNull(resolver.insert(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, values))
        try {
            checkNotNull(resolver.openOutputStream(uri)).use { source.inputStream().copyTo(it) }
            val publish = ContentValues().apply { put(MediaStore.Images.Media.IS_PENDING, 0) }
            check(resolver.update(uri, publish, null, null) == 1)
        } catch (e: Exception) {
            resolver.delete(uri, null, null)
            throw e
        }
        return "$folder/$name.$ext"
    }
}
