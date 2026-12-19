package dev.margbug.mydouyin.tv.ui

import android.annotation.SuppressLint
import android.view.View
import android.view.ViewGroup
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.WebLoginSite
import dev.margbug.mydouyin.tv.core.configureReverseWebView
import dev.margbug.mydouyin.tv.core.verifyProbePassed
import dev.margbug.mydouyin.tv.ui.theme.TvColors
import kotlin.coroutines.resume
import kotlinx.coroutines.delay
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonPrimitive

/**
 * Douyin's verification of a read it held back (#761), shown where the user can pass it: the page loads
 * [dev.margbug.mydouyin.tv.core.VerifyChallenge.pageUrl] and asks the held read itself, so Douyin's scripts bring
 * up the captcha in this visible page, as the desktop's verification panel does. Once the read is answered the
 * core is told and what failed is retried. The page shares its cookies with the app's hidden signing page.
 */
@SuppressLint("SetJavaScriptEnabled")
@Composable
fun VerifyDialog(vm: AppViewModel) {
    val verification = vm.verification ?: return
    key(verification.challenge) {
        var page by remember { mutableStateOf<WebView?>(null) }
        var loaded by remember { mutableStateOf(false) }
        var pageError by remember { mutableStateOf("") }
        Dialog(onDismissRequest = vm::closeVerification, properties = DialogProperties(usePlatformDefaultWidth = false)) {
            Column(
                Modifier.widthIn(max = 1000.dp).fillMaxWidth(0.95f).fillMaxHeight(0.94f)
                    .background(TvColors.surface, RoundedCornerShape(20.dp)).padding(16.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text("完成抖音验证", style = MaterialTheme.typography.titleLarge, color = TvColors.text)
                Text(
                    "按页面里的提示完成验证，通过后会自动关闭并重新加载。",
                    style = MaterialTheme.typography.bodyMedium,
                    color = TvColors.textDim,
                )
                AndroidView<View>(
                    factory = { context ->
                        val view = runCatching { WebView(context) }.getOrElse {
                            pageError = "此设备没有可用的 WebView。"
                            null
                        }
                        view?.apply {
                            layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
                            configureReverseWebView(this)
                            settings.userAgentString = WebLoginSite.DOUYIN.desktopUserAgent(settings.userAgentString)
                            settings.allowFileAccess = false
                            settings.allowContentAccess = false
                            webChromeClient = WebChromeClient()
                            webViewClient = object : WebViewClient() {
                                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean =
                                    request.isForMainFrame && !WebLoginSite.DOUYIN.allowsNavigation(request.url.toString())

                                override fun onPageFinished(view: WebView, url: String?) {
                                    loaded = true
                                }

                                override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                                    if (request.isForMainFrame) pageError = "验证页打不开，请关闭后重试。"
                                }
                            }
                            loadUrl(verification.challenge.pageUrl)
                            page = this
                        } ?: View(context)
                    },
                    modifier = Modifier.fillMaxWidth().weight(1f),
                    onRelease = { view ->
                        if (view is WebView) {
                            view.stopLoading()
                            view.webViewClient = WebViewClient()
                            view.destroy()
                        }
                    },
                )
                if (pageError.isNotEmpty()) Text(pageError, style = MaterialTheme.typography.bodyMedium, color = TvColors.danger)
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End, verticalAlignment = Alignment.CenterVertically) {
                    if (verification.passing) {
                        Text("验证已通过，正在重新加载…", style = MaterialTheme.typography.bodyMedium, color = TvColors.textDim)
                    } else {
                        PillButton("关闭", vm::closeVerification)
                    }
                }
            }
        }
        LaunchedEffect(loaded) {
            val view = page?.takeIf { loaded } ?: return@LaunchedEffect
            val start = startProbeScript(verification.challenge.probeUrl)
            while (true) {
                when (val probe = readProbe(view.eval(PROBE_RESULT))) {
                    null -> view.eval(start) // none asked yet, or the page navigated and lost it
                    is Probe.Pending -> Unit // held by the captcha until it is passed
                    is Probe.Done -> {
                        if (verifyProbePassed(probe.status, probe.verifyHeader, probe.text)) {
                            vm.verificationPassed()
                            return@LaunchedEffect
                        }
                        delay(PROBE_RETRY_MS)
                        view.eval(start)
                    }
                }
                delay(PROBE_POLL_MS)
            }
        }
    }
}

private const val PROBE_POLL_MS = 1_000L
private const val PROBE_RETRY_MS = 2_000L
private const val PROBE_RESULT = "JSON.stringify(window.__mdVerifyProbe || null)"

internal sealed interface Probe {
    data object Pending : Probe
    data class Done(val status: Int, val verifyHeader: String, val text: String) : Probe
}

/** Starts one fetch of [probeUrl] in the page, its answer left in `window.__mdVerifyProbe`. */
internal fun startProbeScript(probeUrl: String): String {
    val url = JsonPrimitive(probeUrl)
    return "(function(){ window.__mdVerifyProbe = {pending: true};" +
        " fetch($url, {credentials: 'include'}).then(async function(r){" +
        " window.__mdVerifyProbe = {status: r.status, verifyHeader: r.headers.get('x-vc-bdturing-parameters') || '', text: await r.text()}; }," +
        " function(){ window.__mdVerifyProbe = {status: 0, verifyHeader: '', text: ''}; }); })();"
}

/** What [PROBE_RESULT] evaluated to: a JSON string literal holding the probe's state, or `null`. */
internal fun readProbe(evaluated: String): Probe? {
    val inner = runCatching { CoreJson.parseToJsonElement(evaluated).jsonPrimitive.contentOrNull }.getOrNull() ?: return null
    val o = runCatching { CoreJson.parseToJsonElement(inner) as? JsonObject }.getOrNull() ?: return null
    if (o["pending"]?.jsonPrimitive?.contentOrNull == "true") return Probe.Pending
    return Probe.Done(
        o["status"]?.jsonPrimitive?.intOrNull ?: 0,
        o["verifyHeader"]?.jsonPrimitive?.contentOrNull.orEmpty(),
        o["text"]?.jsonPrimitive?.contentOrNull.orEmpty(),
    )
}

private suspend fun WebView.eval(js: String): String = suspendCancellableCoroutine { cont ->
    evaluateJavascript(js) { cont.resume(it ?: "null") }
}
