package dev.margbug.mydouyin.tv.ui.phone

import dev.margbug.mydouyin.tv.core.CoreJson
import java.net.URI
import java.net.URLDecoder
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

/** What a desktop's pairing QR carries. A bare code has no host: the caller picks the peer. */
internal data class CompanionPairQR(
    val host: String,
    val port: Int,
    val code: String,
    val name: String = "",
) {
    val isCodeOnly: Boolean get() = host.isEmpty()
}

/**
 * Reads the pairing QR's text in any form a desktop or a screenshot may show (iOS
 * `CompanionPairQRParser`): `mydouyin://pair?host=&port=&code=&name=`, an http(s) URL with those
 * query items (or its own host and port), a JSON object with `host`/`port` or `addr` plus `code`,
 * `host[:port]` followed by `/code`, `#code`, `?code=` or a space and the code (IPv4, a hostname or
 * `[ipv6]`), or the bare 6-digit code. The port defaults to [DEFAULT_PORT].
 */
internal object CompanionPairQRParser {
    const val DEFAULT_PORT = 43220

    fun parse(raw: String): CompanionPairQR? {
        val text = raw.trim()
        return when {
            text.isEmpty() -> null
            isCode(text) -> CompanionPairQR(host = "", port = DEFAULT_PORT, code = text)
            text.startsWith("{") -> parseJson(text)
            "://" in text -> parseUrl(text)
            else -> parseCompact(text)
        }
    }

    /** Exactly six ASCII digits: full-width digits are not a code. */
    fun isCode(text: String): Boolean = text.length == 6 && text.all { it in '0'..'9' }

    private fun payload(host: String?, port: Int?, code: String?, name: String? = null): CompanionPairQR? {
        val h = host.orEmpty().trim('[', ']', ' ')
        val p = port ?: DEFAULT_PORT
        if (code == null || !isCode(code) || p !in 1..65_535) return null
        if (h.isNotEmpty() && !isHost(h)) return null
        return CompanionPairQR(host = h, port = p, code = code, name = name.orEmpty())
    }

    /** An IPv4 address or hostname (letters, digits, `.`, `-`), or an IPv6 address (hex digits and `:`). */
    private fun isHost(host: String): Boolean =
        if (':' in host) {
            host.all { it.isAsciiHexDigit() || it == ':' || it == '.' }
        } else {
            host.all { it in 'a'..'z' || it in 'A'..'Z' || it in '0'..'9' || it == '.' || it == '-' }
        }

    private fun Char.isAsciiHexDigit() = this in '0'..'9' || this in 'a'..'f' || this in 'A'..'F'

    private fun parseJson(text: String): CompanionPairQR? {
        val obj = runCatching { CoreJson.parseToJsonElement(text) as? JsonObject }.getOrNull() ?: return null
        fun str(key: String): String? = (obj[key] as? JsonPrimitive)?.contentOrNull
        val code = str("code")
        val name = str("name")
        str("host")?.takeIf { it.isNotEmpty() }?.let { host ->
            return payload(host, str("port")?.let { it.toIntOrNull() ?: return null }, code, name)
        }
        val addr = str("addr")?.takeIf { it.isNotEmpty() } ?: return null
        val (host, port) = splitHostPort(addr) ?: return null
        return payload(host, port, code, name)
    }

    private fun parseUrl(text: String): CompanionPairQR? {
        val uri = runCatching { URI(text) }.getOrNull() ?: return null
        val query = queryItems(uri.rawQuery)
        val code = query["code"] ?: uri.fragment
        val port = query["port"]?.let { it.toIntOrNull() ?: return null }
        return when (uri.scheme?.lowercase()) {
            "mydouyin" -> payload(query["host"]?.takeIf { it.isNotEmpty() } ?: return null, port, code, query["name"])
            "http", "https" -> {
                val host = query["host"] ?: uri.host
                if (host.isNullOrEmpty()) return null
                payload(host, port ?: uri.port.takeIf { it > 0 }, code, query["name"])
            }
            else -> null
        }
    }

    /** `host[:port]` followed by `/code`, `#code`, `?code=…` or whitespace and the code. */
    private fun parseCompact(text: String): CompanionPairQR? {
        val (host, afterHost) = splitHost(text) ?: return null
        var rest = afterHost
        var port: Int? = null
        if (rest.startsWith(":")) {
            val digits = rest.drop(1).takeWhile { it in '0'..'9' }
            port = digits.toIntOrNull() ?: return null
            rest = rest.drop(1 + digits.length)
        }
        val code = when {
            rest.startsWith("/") || rest.startsWith("#") -> rest.drop(1).trim('/')
            rest.startsWith("?") -> queryItems(rest.drop(1))["code"]
            rest.isNotEmpty() && rest.first().isWhitespace() -> rest.trim()
            else -> return null
        }
        if (host.isEmpty()) return null
        return payload(host, port, code)
    }

    /** `host:port`, `[ipv6]:port` or a host alone. */
    private fun splitHostPort(addr: String): Pair<String, Int?>? {
        val (host, rest) = splitHost(addr.trim()) ?: return null
        if (rest.isEmpty()) return host to null
        if (!rest.startsWith(":")) return null
        return host to (rest.drop(1).toIntOrNull() ?: return null)
    }

    private fun splitHost(text: String): Pair<String, String>? {
        if (text.startsWith("[")) {
            val close = text.indexOf(']').takeIf { it > 0 } ?: return null
            return text.substring(1, close) to text.substring(close + 1)
        }
        val end = text.indexOfFirst { it in ":/?#" || it.isWhitespace() }.takeIf { it >= 0 } ?: text.length
        return text.substring(0, end) to text.substring(end)
    }

    private fun queryItems(rawQuery: String?): Map<String, String> {
        if (rawQuery.isNullOrEmpty()) return emptyMap()
        val out = LinkedHashMap<String, String>()
        for (part in rawQuery.split('&')) {
            val eq = part.indexOf('=')
            if (eq <= 0) continue
            val key = decode(part.substring(0, eq)) ?: continue
            val value = decode(part.substring(eq + 1)) ?: continue
            out.putIfAbsent(key, value)
        }
        return out
    }

    private fun decode(s: String): String? = runCatching { URLDecoder.decode(s, "UTF-8") }.getOrNull()
}
