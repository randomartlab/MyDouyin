package dev.margbug.mydouyin.tv.core

import android.annotation.SuppressLint
import android.content.Context
import android.content.MutableContextWrapper
import android.graphics.Bitmap
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.ProxyInfo
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.view.View
import android.webkit.CookieManager
import android.webkit.JavascriptInterface
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.annotation.RequiresApi
import java.util.concurrent.ConcurrentHashMap
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException
import kotlinx.coroutines.CancellableContinuation
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener

internal enum class WebLoginSite(
    val mode: Mode,
    val domain: String,
    val loginUrl: String,
    private val sessionCookies: Set<String>,
    val cookieUrl: String = "https://www.$domain/",
) {
    DOUYIN(Mode.DOUYIN, "douyin.com", "https://www.douyin.com/user/self", setOf("sessionid")),
    TIKTOK(Mode.TIKTOK, "tiktok.com", "https://www.tiktok.com/login", setOf("sessionid", "sessionid_ss", "sid_tt")),
    FANQIE(
        Mode.FANQIE,
        "fanqienovel.com",
        "https://fanqienovel.com/main/writer/login",
        setOf(
            "sessionid",
            "sessionid_ss",
            "sid_tt",
            "sid_guard",
            "sid_ucp_v1",
            "ssid_ucp_v1",
            "tt_sessionid",
            "uid_tt",
            "uid_tt_ss",
        ),
        cookieUrl = "https://fanqienovel.com/",
    ),
    XIMALAYA(Mode.XIMALAYA, "ximalaya.com", "https://passport.ximalaya.com/page/web/login", setOf("1&_token", "1%26_token", "_token"));

    // Douyin normally requires desktop Chrome 70+ for its volume-balancing AudioWorklet.
    // Advertising 131 on WebView 66 bypasses that check even without media playback (#846).
    fun desktopUserAgent(systemUserAgent: String, blank: Boolean = false): String {
        val chrome = if (this == DOUYIN && !blank) NativeReverseBridge.chromeMajor(systemUserAgent) else null
        val major = chrome?.takeIf { it in NativeReverseBridge.MIN_WEBVIEW_CHROME until 70 } ?: 131
        return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) " +
            "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/$major.0.0.0 Safari/537.36"
    }

    fun allowsNavigation(url: String): Boolean {
        val target = url.toHttpUrlOrNull() ?: return false
        return target.isHttps && target.port == 443 && target.username.isEmpty() && target.password.isEmpty() &&
            (target.host == domain || target.host.endsWith(".$domain"))
    }

    fun cookiesForImport(header: String?): List<WebAuthCookie>? {
        val cookies = header.orEmpty().split(';').mapNotNull { pair ->
            val separator = pair.indexOf('=')
            if (separator < 0) return@mapNotNull null
            val name = pair.substring(0, separator).trim()
            val value = pair.substring(separator + 1).trim()
            val localWeb = if (this == DOUYIN && name == "sessionid") true else null
            if (name.isEmpty() || value.isEmpty()) null else WebAuthCookie(name, value, localWeb)
        }
        return cookies.takeIf { it.any { cookie -> cookie.name in sessionCookies } }
    }

    /**
     * The signed-in session [header] carries, or null without one: only the session cookies, since the
     * page rotates the others (msToken, ttwid, s_v_web_id…) on every load and they say nothing about a login.
     */
    fun sessionKey(header: String?): String? =
        cookiesForImport(header)?.filter { it.name in sessionCookies }?.sortedBy { it.name }?.joinToString("; ") { "${it.name}=${it.value}" }

    companion object {
        fun forMode(mode: Mode): WebLoginSite? = entries.firstOrNull { it.mode == mode }
    }
}

/**
 * Android capabilities the Go core asks for (contract §4.1 "Reverse Bridge"):
 * the system HTTP proxy, pushed to `POST /api/v1/native/proxy` at startup and on changes on API 24+, and
 * `webview.eval` requests arriving on `WS /api/v1/native/bridge`.
 */
class NativeReverseBridge(
    private val context: Context,
    private val client: CoreClient,
    private val scope: CoroutineScope,
) {
    private val connectivity = context.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
    @Volatile private var spider: SpiderConnection? = null

    @Synchronized fun setLocalT3(enabled: Boolean) {
        if (enabled && spider == null) spider = SpiderConnection(context.applicationContext)
        if (!enabled) {
            val old = spider
            spider = null
            old?.close()
        }
    }

    private var lastProxy: String? = null
    private var bridgeJob: Job? = null
    private val proxyCallback = object : ConnectivityManager.NetworkCallback() {
        override fun onLinkPropertiesChanged(network: Network, linkProperties: LinkProperties) {
            publishProxy(proxyUrl(linkProperties.httpProxy))
        }
        override fun onLost(network: Network) {
            publishProxy(currentProxy(context))
        }
    }

    fun start() {
        publishProxy(currentProxy(context))
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
            runCatching { connectivity?.registerDefaultNetworkCallback(proxyCallback) }
        }
        bridgeJob = scope.launch { runBridge() }
    }

    fun stop() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
            runCatching { connectivity?.unregisterNetworkCallback(proxyCallback) }
        }
        setLocalT3(false)
        bridgeJob?.cancel()
        Handler(Looper.getMainLooper()).post {
            discardDouyinLogin()
            webView?.destroy()
            webView = null
            pageUrl = null
        }
    }

    private fun publishProxy(proxy: String) {
        if (proxy == lastProxy) return
        lastProxy = proxy
        scope.launch { runCatching { client.reportProxy(proxy) } }
    }

    private suspend fun runBridge() {
        var attempt = 0
        while (scope.isActive) {
            val closed = CompletableDeferred<Unit>()
            val socket = client.bridgeSocket(object : WebSocketListener() {
                override fun onOpen(webSocket: WebSocket, response: Response) { attempt = 0 }
                override fun onMessage(webSocket: WebSocket, text: String) {
                    scope.launch(Dispatchers.IO) { webSocket.send(handle(text)) }
                }
                override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                    webSocket.close(1000, null)
                    closed.complete(Unit)
                }
                override fun onClosed(webSocket: WebSocket, code: Int, reason: String) { closed.complete(Unit) }
                override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) { closed.complete(Unit) }
            })
            try {
                closed.await()
            } finally {
                socket.cancel()
            }
            delay((1000L shl attempt++.coerceAtMost(4)).coerceAtMost(15_000L))
        }
    }

    /** Answers one bridge frame; failures become the reply's `error`, never a dropped request. */
    internal suspend fun handle(frame: String): String {
        val request = runCatching { CoreJson.decodeFromString(BridgeRequest.serializer(), frame) }
            .getOrElse { return CoreJson.encodeToString(BridgeResponse.serializer(), BridgeResponse("", error = "bad request frame")) }
        val response = when (request.method) {
            "/health", "/spider/call", "/spider/cancel", "/spider/reset" -> {
                val runtime = spider
                if (runtime == null) BridgeResponse(request.id, error = "local T3 disabled")
                else runCatching { BridgeResponse(request.id, runtime.handle(request)) }
                    .getOrElse { BridgeResponse(request.id, error = "T3 service: ${it.javaClass.simpleName}") }
            }
            "webview.eval" -> runCatching {
                val params = CoreJson.decodeFromJsonElement<WebEvalParams>(request.params)
                val seeds = request.params["seedCookies"]?.let { CoreJson.decodeFromJsonElement<List<SeedCookie>>(it) }.orEmpty()
                BridgeResponse(request.id, CoreJson.encodeToJsonElement(evalInWebView(params, seeds)))
            }.getOrElse { BridgeResponse(request.id, error = it.message ?: it.toString()) }
            else -> BridgeResponse(request.id, error = "unsupported method: ${request.method}")
        }
        return CoreJson.encodeToString(BridgeResponse.serializer(), response)
    }

    // One hidden WebView, kept across calls: YouTube's BotGuard and base.js signing keep state in the
    // page, so a call for the URL already loaded runs in it again instead of reloading it.
    // Touched on the main thread only, except [pending], which the JS interface thread also reads.
    @Volatile private var webView: WebView? = null
    private var verifiedLogin: WebView? = null
    private var pageUrl: String? = null
    private var pageReady: CompletableDeferred<Unit>? = null
    private val pending = ConcurrentHashMap<String, CancellableContinuation<String>>()
    private val evalLock = Mutex()
    private var seq = 0L

    private val systemUserAgent by lazy {
        runCatching { WebSettings.getDefaultUserAgent(context) }.getOrDefault("")
    }

    /**
     * Why this WebView cannot run the core's scripts, or null. They are async functions using `catch {}`
     * (internal/core/web.go bridgeEval, mode_youtube_sign.go): an engine before Chrome 66, such as
     * Android 5.1's stock Chrome 39, cannot parse them, and evaluateJavascript then never answers, so a
     * YouTube play waited out the 45s signing timeout with nothing to tell (#221).
     */
    private val oldWebView: String? by lazy {
        oldWebViewMessage(chromeMajor(systemUserAgent) ?: webViewPackageChromeMajor(context))
    }

    private class PageReloadedException : IllegalStateException("页面正在跳转刷新")

    private fun installCallback(view: WebView) {
        view.addJavascriptInterface(object {
            @JavascriptInterface fun done(id: String, value: String?) {
                if (webView === view) pending.remove(id)?.resume(value.orEmpty())
            }
            @JavascriptInterface fun fail(id: String, message: String?) {
                if (webView === view) pending.remove(id)?.resumeWithException(IllegalStateException(message ?: "script failed"))
            }
        }, JS_CALLBACK)
    }

    private fun isDouyinPage(view: WebView): Boolean {
        val url = view.url ?: return false
        return WebLoginSite.DOUYIN.allowsNavigation(url) && url.toHttpUrlOrNull()?.host == "www.douyin.com"
    }

    // Install before the first navigation. WebView exposes new JS interfaces only
    // after a reload, which would lose the signing state established during login.
    internal fun prepareDouyinLogin(view: WebView): () -> Boolean {
        installCallback(view)
        return {
            discardDouyinLogin()
            if (!isDouyinPage(view)) false else {
                view.webViewClient = WebViewClient()
                (view.context as? MutableContextWrapper)?.baseContext = context.applicationContext
                verifiedLogin = view
                true
            }
        }
    }

    /**
     * Forgets the Douyin login the app's WebViews hold, so the next web or QR login signs another account in
     * rather than showing the one in use (#787). The core keeps that one, and seeds it again on the next call.
     */
    internal fun forgetDouyinWebLogin() {
        discardDouyinLogin()
        if (pageUrl != null && WebLoginSite.DOUYIN.allowsNavigation(pageUrl.orEmpty().removePrefix("blank:"))) pageUrl = null
        if (pageUrl == VERIFIED_DOUYIN) pageUrl = null
        runCatching { clearDouyinCookies(CookieManager.getInstance()) }
    }

    /**
     * Loads the Douyin page the core reads through afresh on its next call, in the same view. A read Douyin held
     * back for its verification leaves its captcha in that page, at the hidden view's size, and every read asked
     * there later answers held back again (internal/dy pageGet sees the captcha, or waits it out), however the
     * user passed the verification in the app's visible page (#761).
     */
    internal fun reloadDouyinPage() {
        val current = pageUrl ?: return
        if (current == VERIFIED_DOUYIN || WebLoginSite.DOUYIN.allowsNavigation(current)) pageUrl = null
    }

    internal fun discardDouyinLogin() {
        verifiedLogin?.destroy()
        verifiedLogin = null
        if (pageUrl == WebLoginSite.DOUYIN.loginUrl || pageUrl == VERIFIED_DOUYIN) pageUrl = null
    }

    /**
     * Runs [WebEvalParams.js] (an expression whose value may be a Promise resolving to a JSON string,
     * internal/core/web.go bridgeEval) in the page at [WebEvalParams.url]. `evaluateJavascript` does not
     * await Promises, so the settled value comes back through a JS interface keyed by call id.
     */
    private suspend fun evalInWebView(params: WebEvalParams, seeds: List<SeedCookie>): WebEvalResult = evalLock.withLock {
        withContext(Dispatchers.Main) {
            oldWebView?.let { throw IllegalStateException(it) }
            withTimeout(params.timeoutMs) {
                if (seeds.isNotEmpty() && !params.blank) {
                    val manager = CookieManager.getInstance()
                    val changedLogin = withContext(Dispatchers.IO) { seedWebCookies(manager, params.url, seeds) }
                    if (changedLogin) {
                        pageUrl = null
                        if (WebLoginSite.DOUYIN.allowsNavigation(params.url)) discardDouyinLogin()
                    }
                }
                val localLogin = seeds.any { it.name == "sessionid" && it.localWeb }
                var value: String? = null
                for (attempt in 0..1) {
                    val view = page(params.url, params.blank, localLogin)
                    try {
                        value = suspendCancellableCoroutine { cont ->
                            val id = "e${++seq}"
                            pending[id] = cont
                            cont.invokeOnCancellation { pending.remove(id) }
                            view.evaluateJavascript(awaitScript(id, params.js), null)
                        }
                        break
                    } catch (e: PageReloadedException) {
                        // WAF or redirect reloaded the page mid-eval: await the new navigation and retry once (#574).
                        if (attempt == 1) throw e
                    }
                }
                val cookies = collectCookiesForUrl(params.url)
                WebEvalResult(value.orEmpty(), cookies)
            }
        }
    }

    /** The WebView with [url] loaded, or a blank page at its origin, loading it only when it is not the page already open. */
    @SuppressLint("SetJavaScriptEnabled", "JavascriptInterface")
    internal suspend fun page(url: String, blank: Boolean, localLogin: Boolean): WebView {
        // CookieManager is shared, so a successful login can leave an already
        // loaded guest page looking current. Swap views only under evalLock.
        val login = !blank && url == WebLoginSite.DOUYIN.loginUrl && localLogin
        val key = when {
            blank -> "blank:$url"
            login -> VERIFIED_DOUYIN
            else -> url
        }
        val verified = if (login) verifiedLogin?.takeIf(::isDouyinPage) else null
        if (verified != null) {
            verifiedLogin = null
            webView?.webViewClient = WebViewClient()
            webView?.destroy()
            webView = null
            pageUrl = key
            pageReady = CompletableDeferred(Unit)
        } else if (verifiedLogin != null && WebLoginSite.DOUYIN.allowsNavigation(url)) {
            discardDouyinLogin()
        }
        val view = webView ?: try {
            (verified ?: WebView(context)).also { v ->
                if (verified == null) {
                    configureReverseWebView(v)
                    v.webChromeClient = WebChromeClient()
                    installCallback(v)
                }
                v.webViewClient = object : WebViewClient() {
                    override fun onPageStarted(view: WebView, startedUrl: String?, favicon: Bitmap?) {
                        // A WAF challenge or redirect navigating the page invalidates any in-flight
                        // evaluateJavascript promise; fail it immediately instead of waiting out the
                        // full timeout, and make subsequent evals await the new page load (#574).
                        if (pageReady?.isCompleted == true) {
                            pageReady = CompletableDeferred()
                        }
                        cancelPendingEvals(PageReloadedException())
                    }

                    override fun onPageFinished(view: WebView, finished: String?) {
                        runCatching { CookieManager.getInstance().flush() }
                        pageReady?.complete(Unit)
                    }
                    @RequiresApi(Build.VERSION_CODES.M)
                    override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                        if (request.isForMainFrame) failPage(error.description.toString())
                    }

                    @Suppress("OVERRIDE_DEPRECATION")
                    override fun onReceivedError(view: WebView, code: Int, description: String?, failingUrl: String?) {
                        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.M) failPage(description.orEmpty())
                    }

                    @RequiresApi(Build.VERSION_CODES.O)
                    override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
                        if (webView === view) {
                            webView = null
                            pageUrl = null
                            pageReady?.completeExceptionally(IllegalStateException("WebView 渲染进程已重启"))
                            pageReady = null
                            cancelPendingEvals(IllegalStateException("WebView 渲染进程已重启"))
                        }
                        runCatching { view.destroy() }
                        return true
                    }

                    private fun failPage(description: String) {
                        pageUrl = null // load it again next time
                        val err = IllegalStateException("页面打不开：$description")
                        pageReady?.completeExceptionally(err)
                        cancelPendingEvals(err)
                    }
                }
                webView = v
            }
        } catch (t: Throwable) {
            // Many TV ROMs ship without a WebView provider.
            throw IllegalStateException("此电视系统没有可用的 WebView：${t.message}")
        }
        if (pageUrl != key) {
            val site = WebLoginSite.entries.firstOrNull { it.allowsNavigation(url) }
            val userAgent = site?.desktopUserAgent(systemUserAgent, blank) ?: systemUserAgent
            if (view.settings.userAgentString != userAgent) view.settings.userAgentString = userAgent
            if (!blank && site == WebLoginSite.DOUYIN) {
                // A detached WebView otherwise has a 0px viewport, hiding the centered login prompt.
                view.measure(
                    View.MeasureSpec.makeMeasureSpec(1280, View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY),
                )
                view.layout(0, 0, view.measuredWidth, view.measuredHeight)
            }
            pageUrl = key
            pageReady = CompletableDeferred()
            if (blank) {
                view.loadDataWithBaseURL(url, "<!doctype html><html><head></head><body></body></html>", "text/html", "utf-8", null)
            } else {
                view.loadUrl(url)
            }
        }
        pageReady?.await()
        if (login && !isDouyinPage(view)) {
            pageUrl = null
            throw IllegalStateException("抖音登录页已跳转，请在本机重新完成网页验证")
        }
        return view
    }

    private fun cancelPendingEvals(cause: Throwable) {
        val keys = pending.keys.toList()
        for (k in keys) {
            pending.remove(k)?.resumeWithException(cause)
        }
    }

    companion object {
        fun currentProxy(context: Context): String {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                val connectivity = context.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
                return proxyUrl(connectivity?.defaultProxy)
            }
            val host = System.getProperty("http.proxyHost")?.takeIf { it.isNotBlank() } ?: return ""
            val port = System.getProperty("http.proxyPort")?.toIntOrNull() ?: return ""
            return if (port > 0) "http://$host:$port" else ""
        }

        fun proxyUrl(info: ProxyInfo?): String {
            val host = info?.host?.takeIf { it.isNotBlank() } ?: return ""
            return if (info.port > 0) "http://$host:${info.port}" else ""
        }

        private const val VERIFIED_DOUYIN = "verified:douyin"
        private const val JS_CALLBACK = "__mydouyinBridge"

        /** The first Chrome whose JavaScript has both async functions (55) and `catch {}` (66). */
        const val MIN_WEBVIEW_CHROME = 66

        /** The Chrome major version in a WebView's default user agent, or null when it names none. */
        fun chromeMajor(userAgent: String): Int? = Regex("""\bChrome/(\d+)\.""").find(userAgent)?.groupValues?.get(1)?.toIntOrNull()

        /**
         * The Chrome major version of the WebView provider package, for a ROM whose user agent names no
         * Chrome (#221). Before Android 8 there is no getCurrentWebViewPackage, so it is the first
         * provider installed: the Google or AOSP WebView, or Chrome, which provides it on Android 7.
         */
        internal fun webViewPackageChromeMajor(context: Context): Int? {
            val version = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                runCatching { WebView.getCurrentWebViewPackage()?.versionName }.getOrNull()
            } else {
                val providers = listOf("com.google.android.webview", "com.android.webview") +
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) listOf("com.android.chrome") else emptyList()
                providers.firstNotNullOfOrNull { runCatching { context.packageManager.getPackageInfo(it, 0).versionName }.getOrNull() }
            }
            return version?.substringBefore('.')?.toIntOrNull()
        }

        /** What to tell a user whose WebView is Chrome [chrome]; null when it is new enough or unknown. */
        internal fun oldWebViewMessage(chrome: Int?): String? =
            if (chrome == null || chrome >= MIN_WEBVIEW_CHROME) null
            else "当前设备系统 WebView 版本过低（Chrome $chrome，需要 $MIN_WEBVIEW_CHROME 以上），无法播放 YouTube 等需要网页签名的内容：" +
                "建议升级 Android System WebView，或在电脑上打开 MyDouyin 的「客厅伴侣服务」并配对后播放"

        /**
         * Settles [js], an expression whose value may be a Promise, and reports it to [JS_CALLBACK] under
         * [id]. The expression is inlined rather than passed to `eval`, which a page's CSP may forbid.
         */
        fun awaitScript(id: String, js: String): String {
            val expr = js.trim().trimEnd(';')
            val key = JsonPrimitive(id)
            return "Promise.resolve().then(function(){ return (\n$expr\n); }).then(" +
                "function(v){ $JS_CALLBACK.done($key, typeof v === 'string' ? v : JSON.stringify(v === undefined ? null : v)); }," +
                "function(e){ $JS_CALLBACK.fail($key, String(e && e.message || e)); });"
        }
    }
}

@Serializable
internal class SeedCookie(
    val name: String,
    val value: String,
    val domain: String = "",
    val path: String = "/",
    val httpOnly: Boolean = false,
    val expires: Long = 0,
    val localWeb: Boolean = false,
)

private val douyinWriteCookies = setOf("sessionid", "sessionid_ss", "sid_tt", "sid_guard", "passport_csrf_token", "passport_csrf_token_default")

/** Douyin's origins whose cookies hold its login: the site, its write host, the live rooms, and the login and creator pages. */
private val douyinCookieOrigins = listOf(
    "https://www.douyin.com/", "https://douyin.com/", "https://www-hj.douyin.com/", "https://live.douyin.com/",
    "https://sso.douyin.com/", "https://creator.douyin.com/", "https://passport.douyin.com/",
)

/** Expires every douyin.com cookie [manager] holds, leaving other sites' logins alone. */
internal fun clearDouyinCookies(manager: CookieManager) {
    for (origin in douyinCookieOrigins) {
        val host = origin.toHttpUrlOrNull()?.host ?: continue
        val names = manager.getCookie(origin).orEmpty().split(';').map { it.substringBefore('=').trim() }.filter { it.isNotEmpty() }
        for (name in names.distinct()) {
            manager.setCookie(origin, "$name=; Max-Age=0; Path=/")
            manager.setCookie(origin, "$name=; Max-Age=0; Domain=.douyin.com; Path=/")
            manager.setCookie(origin, "$name=; Max-Age=0; Domain=$host; Path=/")
        }
    }
    manager.flush()
}

/** Returns true when the page must reload under a different login. Called under evalLock, before page(). */
internal fun seedWebCookies(manager: CookieManager, url: String, seeds: List<SeedCookie>): Boolean {
    val site = WebLoginSite.entries.firstOrNull { it.allowsNavigation(url) } ?: return false
    if (site != WebLoginSite.DOUYIN && site != WebLoginSite.TIKTOK) return false
    val now = System.currentTimeMillis() / 1000
    val valid = seeds.filter { cookie ->
        val domain = cookie.domain.trimStart('.').lowercase()
        (domain.isEmpty() || domain == site.domain ||
            (domain.endsWith(".${site.domain}") && domain.all { it.isLetterOrDigit() || it in "-." })) &&
            cookie.name.isNotBlank() && '=' !in cookie.name && cookie.value.isNotEmpty() &&
            (cookie.expires <= 0 || cookie.expires > now) && (cookie.path.isEmpty() || cookie.path.startsWith('/')) &&
            listOf(cookie.name, cookie.value, cookie.path).none { it.any { ch -> ch == ';' || ch.isISOControl() } }
    }
    val session = valid.firstOrNull { it.name == "sessionid" }
        ?: valid.firstOrNull { it.name == "sid_tt" || it.name == "sessionid_ss" } ?: return false
    manager.setAcceptCookie(true)
    val headers = mutableMapOf<String, Map<String, String>>()
    fun current(origin: String) = headers.getOrPut(origin) {
        manager.getCookie(origin).orEmpty().split(';').associate { part ->
            part.substringBefore('=').trim() to part.substringAfter('=', "").trim()
        }
    }
    val changedLogin = current(site.cookieUrl)[session.name] != session.value
    // Besides www, Douyin's login has to reach the write host and the page being seeded: a live room's chat
    // reads it on live.douyin.com (#864).
    val loginHosts = if (site != WebLoginSite.DOUYIN) emptyList() else {
        val page = url.toHttpUrlOrNull()?.host?.let { "https://$it/" }
        listOfNotNull("https://www-hj.douyin.com/", page?.takeIf { it != site.cookieUrl }).distinct()
    }
    val writeLoginChanged = loginHosts.any { current(it)[session.name] != session.value }
    var wrote = false
    for (cookie in valid) {
        val domain = cookie.domain.trimStart('.').lowercase().ifEmpty { site.domain }
        val path = cookie.path.ifEmpty { "/" }
        val origin = if (domain == site.domain) site.cookieUrl.removeSuffix("/") + path else "https://$domain$path"
        val existing = current(origin)[cookie.name]
        val sharedLogin = site == WebLoginSite.DOUYIN && path == "/" && cookie.name in douyinWriteCookies &&
            (domain == site.domain || domain == "www.douyin.com")
        val repair = sharedLogin && (changedLogin || writeLoginChanged || loginHosts.any { current(it)[cookie.name].isNullOrEmpty() })
        if (!changedLogin && !repair && !existing.isNullOrEmpty()) continue
        val value = if (!changedLogin && !existing.isNullOrEmpty()) existing else cookie.value
        fun header(scoped: Boolean) = buildString {
            append("${cookie.name}=$value")
            if (scoped) append("; Domain=.$domain")
            append("; Path=$path; Secure")
            if (cookie.httpOnly || (sharedLogin && !cookie.name.startsWith("passport_csrf"))) append("; HttpOnly")
        }
        if (changedLogin || existing.isNullOrEmpty() || domain == site.domain) {
            manager.setCookie(origin, header(scoped = true))
        }
        // An explicitly www-scoped export stays scoped. Only the login hosts need a second copy.
        if (repair && domain != site.domain) loginHosts.forEach { manager.setCookie(it, header(scoped = false)) }
        wrote = true
    }
    if (wrote) manager.flush()
    return changedLogin
}

/**
 * Configures the hidden reverse-bridge WebView with storage and third-party cookie support so
 * cross-origin QR sessions (e.g. creator.douyin.com <-> sso.douyin.com) work on Android 9 TV (#477).
 */
@SuppressLint("SetJavaScriptEnabled")
@Suppress("DEPRECATION")
internal fun configureReverseWebView(
    view: WebView,
    cookieManager: CookieManager? = runCatching { CookieManager.getInstance() }.getOrNull(),
) {
    view.settings.javaScriptEnabled = true
    view.settings.domStorageEnabled = true
    view.settings.databaseEnabled = true
    view.settings.useWideViewPort = true
    view.settings.loadWithOverviewMode = true
    view.settings.javaScriptCanOpenWindowsAutomatically = false
    runCatching {
        cookieManager?.setAcceptCookie(true)
        cookieManager?.setAcceptThirdPartyCookies(view, true)
    }
}

/**
 * Reads cookies for [url] plus the site's primary cookie origin when [url] is a subdomain
 * (e.g. creator.douyin.com / sso.douyin.com -> https://www.douyin.com/) so cross-subdomain
 * login cookies like `sessionid` are never missed on Android 9/10 WebViews (#574).
 */
internal fun collectCookiesForUrl(
    url: String,
    cookieManager: CookieManager? = runCatching { CookieManager.getInstance() }.getOrNull(),
): List<String> {
    if (cookieManager == null) return emptyList()
    runCatching { cookieManager.flush() }
    val urls = buildList {
        add(url)
        val site = WebLoginSite.entries.firstOrNull { it.allowsNavigation(url) }
        if (site != null && site.cookieUrl != url) add(site.cookieUrl)
    }
    val merged = LinkedHashMap<String, String>()
    for (u in urls) {
        val raw = runCatching { cookieManager.getCookie(u) }.getOrNull().orEmpty()
        for (part in raw.split(';')) {
            val trimmed = part.trim()
            val eq = trimmed.indexOf('=')
            if (eq > 0) {
                val name = trimmed.substring(0, eq).trim()
                if (name.isNotEmpty()) merged[name] = trimmed
            }
        }
    }
    return merged.values.toList()
}
