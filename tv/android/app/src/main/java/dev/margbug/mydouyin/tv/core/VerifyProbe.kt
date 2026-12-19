package dev.margbug.mydouyin.tv.core

import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

/**
 * Whether a probe of a [VerifyChallenge] came back with a real answer, as the desktop judges it
 * (internal/app/web.go verifyProbePassed): HTTP 200, no `x-vc-bdturing-parameters`, and a JSON body with
 * status_code 0 that carries no verify_data nor a `verify` nil type. Douyin's held-back answers are often
 * HTTP 200 with a body that still asks for verification (#421, #761).
 */
fun verifyProbePassed(status: Int, verifyHeader: String, body: String): Boolean {
    if (status != 200 || verifyHeader.isNotBlank() || body.isBlank()) return false
    val root = runCatching { CoreJson.parseToJsonElement(body).jsonObject }.getOrNull() ?: return false
    if (root["status_code"]?.jsonPrimitive?.intOrNull != 0) return false
    if (root["verify_data"].present()) return false
    return listOf("search_nil_info" to "search_nil_type", "nil_info" to "search_nil_type", "filter_detail" to "filter_type")
        .none { (obj, key) -> (root[obj] as? JsonObject)?.get(key)?.jsonPrimitive?.contentOrNull.orEmpty().contains("verify", ignoreCase = true) }
}

private fun JsonElement?.present(): Boolean =
    this != null && this != JsonNull && toString().trim() !in setOf("", "\"\"", "false", "0", "{}", "[]")
