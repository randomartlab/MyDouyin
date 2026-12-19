package dev.margbug.mydouyin.tv.core

import java.io.DataInputStream
import java.io.File
import java.io.FileOutputStream
import java.security.MessageDigest
import java.util.concurrent.TimeUnit
import java.util.zip.CRC32
import java.util.zip.ZipFile
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request
import okio.ByteString.Companion.encodeUtf8
import okio.ByteString.Companion.toByteString

/** Go resolves subscription-relative paths before sending the companion RPC. */
internal class SpiderJar(private val directory: File) {
    private val client = OkHttpClient.Builder().callTimeout(15, TimeUnit.SECONDS).build()
    private val locks = Array(16) { Any() }
    private val publish = Any()

    fun load(ref: String): File {
        val parts = ref.split(';')
        val url = parts.first().trim().toHttpUrl()
        require(url.username.isEmpty() && url.password.isEmpty())
        val md5 = if (parts.size == 1) null else {
            require(parts.size == 3 && parts[1].equals("md5", true) && parts[2].matches(Regex("[a-fA-F0-9]{32}")))
            parts[2].lowercase()
        }
        val name = ref.encodeUtf8().sha256().hex() + ".jar"
        val target = File(directory, name)
        synchronized(locks[name.hashCode() and 15]) {
            check(directory.isDirectory || directory.mkdirs() || directory.isDirectory)
            if (target.isFile && !target.canWrite() && target.length() in 1..MAX_JAR &&
                (md5 != null || System.currentTimeMillis() - target.lastModified() in 0..CACHE_MS) &&
                runCatching { validate(target, md5) }.isSuccess
            ) return target
            val tmp = File.createTempFile("download-", ".tmp", directory)
            try {
                client.newCall(Request.Builder().url(url).build()).execute().use { response ->
                    check(response.isSuccessful)
                    val body = checkNotNull(response.body)
                    require(body.contentLength() <= MAX_JAR)
                    FileOutputStream(tmp).use { out ->
                        // Android 14 requires the file to be read-only before any DEX bytes are written.
                        check(tmp.setReadOnly())
                        val input = body.byteStream()
                        val buffer = ByteArray(32 * 1024)
                        var size = 0L
                        while (true) {
                            check(!Thread.currentThread().isInterrupted)
                            val n = input.read(buffer)
                            if (n == -1) break
                            size += n
                            require(size <= MAX_JAR)
                            out.write(buffer, 0, n)
                        }
                    }
                }
                validate(tmp, md5)
                synchronized(publish) {
                    check(!Thread.currentThread().isInterrupted)
                    var remaining = MAX_CACHE - tmp.length()
                    val others = directory.listFiles().orEmpty().filter { it != target && it.extension == "jar" }
                    for (old in others.sortedByDescending { it.lastModified() }) {
                        if (old.length() <= remaining) remaining -= old.length() else check(old.delete())
                    }
                    check(tmp.renameTo(target))
                }
                return target
            } finally {
                tmp.delete()
            }
        }
    }

    private fun validate(file: File, md5: String?) {
        val buffer = ByteArray(32 * 1024)
        if (md5 != null) {
            val hash = MessageDigest.getInstance("MD5")
            file.inputStream().use { input ->
                while (true) {
                    val n = input.read(buffer)
                    if (n == -1) break
                    hash.update(buffer, 0, n)
                }
            }
            require(hash.digest().toByteString().hex() == md5)
        }
        ZipFile(file).use { zip ->
            var total = 0L
            var primary = false
            for (entry in zip.entries()) {
                val path = entry.name
                require(!path.startsWith('/') && '\\' !in path && ".." !in path.split('/'))
                require(entry.size in 0..MAX_DEX)
                total += entry.size
                require(total <= MAX_DEX)
                if (!path.matches(DEX_NAME)) continue
                if (path == "classes.dex") {
                    require(!primary)
                    primary = true
                }
                val crc = CRC32()
                DataInputStream(zip.getInputStream(entry)).use { input ->
                    val magic = ByteArray(DEX_MAGIC.size)
                    input.readFully(magic)
                    require(entry.size >= 112 && magic.contentEquals(DEX_MAGIC))
                    crc.update(magic)
                    var bytes = magic.size.toLong()
                    while (true) {
                        check(!Thread.currentThread().isInterrupted)
                        val n = input.read(buffer)
                        if (n == -1) break
                        bytes += n
                        require(bytes <= entry.size)
                        crc.update(buffer, 0, n)
                    }
                    require(bytes == entry.size && crc.value == entry.crc)
                }
            }
            require(primary) { "missing classes.dex" }
        }
    }

    private companion object {
        const val MAX_JAR = 32L * 1024 * 1024
        const val MAX_DEX = 96L * 1024 * 1024
        const val MAX_CACHE = 96L * 1024 * 1024
        const val CACHE_MS = 24 * 60 * 60 * 1000L
        val DEX_MAGIC = "dex\n".toByteArray()
        val DEX_NAME = Regex("classes[0-9]*\\.dex")
    }
}
