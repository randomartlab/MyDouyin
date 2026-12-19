package dev.margbug.mydouyin.tv.core

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement

/** A frame of `WS /api/v1/events` (contract §6), parsed into one case per event type. */
sealed interface CoreEvent {
    @Serializable data class RemoteSearch(val query: String, val mode: String = "all") : CoreEvent
    @Serializable data class RemoteOpen(val source: Mode, val id: String, val url: String = "") : CoreEvent
    @Serializable data class SourceAdded(val kind: String = "", val name: String = "") : CoreEvent
    @Serializable data class ProxyUpdated(val proxyUrl: String = "") : CoreEvent
    @Serializable data class RemoteKeyPressed(val key: String) : CoreEvent
    @Serializable data class Handoff(val card: MediaCard, val positionSec: Int = 0, val episode: Int = 0) : CoreEvent
    @Serializable data class CompanionChanged(val paired: Boolean = false, val online: Boolean = false, val peerName: String = "") : CoreEvent
    @Serializable data class AuthUpdated(val mode: Mode, val signedIn: Boolean = false, val account: String = "") : CoreEvent
    @Serializable data class Toast(val message: String, val level: ToastLevel = ToastLevel.INFO) : CoreEvent
    /** The payload is the [DownloadItem] itself. */
    data class DownloadUpdated(val download: DownloadItem) : CoreEvent
    data class Unknown(val type: String) : CoreEvent

    companion object {
        /** Parses one frame; a frame that does not match its type's payload becomes [Unknown]. */
        fun parse(text: String): CoreEvent {
            val frame = runCatching { CoreJson.decodeFromString(EventFrame.serializer(), text) }
                .getOrElse { return Unknown("malformed") }
            val p = frame.payload
            return runCatching {
                when (frame.type) {
                    "remote.search" -> CoreJson.decodeFromJsonElement<RemoteSearch>(p)
                    "remote.open" -> CoreJson.decodeFromJsonElement<RemoteOpen>(p)
                    "remote.source_added" -> CoreJson.decodeFromJsonElement<SourceAdded>(p)
                    "remote.proxy_updated" -> CoreJson.decodeFromJsonElement<ProxyUpdated>(p)
                    "remote.key" -> CoreJson.decodeFromJsonElement<RemoteKeyPressed>(p)
                    "companion.handoff" -> CoreJson.decodeFromJsonElement<Handoff>(p)
                    "companion.status" -> CoreJson.decodeFromJsonElement<CompanionChanged>(p)
                    "auth.updated" -> CoreJson.decodeFromJsonElement<AuthUpdated>(p)
                    "toast" -> CoreJson.decodeFromJsonElement<Toast>(p)
                    "download.updated" -> CoreJson.decodeFromJsonElement<DownloadItem>(p).let(::DownloadUpdated)
                    else -> Unknown(frame.type)
                }
            }.getOrElse { Unknown(frame.type) }
        }
    }
}

@Serializable
enum class ToastLevel {
    @kotlinx.serialization.SerialName("info") INFO,
    @kotlinx.serialization.SerialName("warn") WARN,
    @kotlinx.serialization.SerialName("error") ERROR,
}

@Serializable
private data class EventFrame(val type: String, val payload: JsonObject = JsonObject(emptyMap()))

/** Go → Android request on `WS /api/v1/native/bridge`. */
@Serializable
data class BridgeRequest(val id: String, val method: String, val params: JsonObject = JsonObject(emptyMap()))

/** Android → Go reply. `error` is empty on success. */
@Serializable
data class BridgeResponse(val id: String, val result: JsonElement? = null, val error: String = "")

@Serializable
data class WebEvalParams(
    val url: String = "about:blank",
    val js: String,
    val timeoutMs: Long = 15_000,
    /** An empty document at [url]'s origin, fetched from nowhere: the WebView has no route to the core's proxy. */
    val blank: Boolean = false,
)

@Serializable
data class WebEvalResult(val value: String = "", val cookies: List<String> = emptyList())
