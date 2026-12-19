package dev.margbug.mydouyin.tv.core

import android.content.MutableContextWrapper
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.os.Looper
import android.webkit.CookieManager
import android.webkit.ValueCallback
import android.webkit.WebView
import dev.margbug.mydouyin.tv.ui.toastDurationMs
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import okhttp3.Cookie
import okhttp3.HttpUrl.Companion.toHttpUrl
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowWebSettings
import org.robolectric.shadows.ShadowWebView

/** Verifies Android 9+ WebView cookie and storage setup in NativeReverseBridge (#477). */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [28, 35])
class NativeReverseBridgeTest {

    private class RecordingCookieManager(
        private val cookiesByUrl: Map<String, String> = emptyMap(),
    ) : CookieManager() {
        var acceptedCookie = false
        var thirdPartyWebView: WebView? = null
        var thirdPartyAccepted = false
        var flushCalls = 0

        override fun setAcceptCookie(accept: Boolean) {
            acceptedCookie = accept
        }

        override fun acceptCookie(): Boolean = acceptedCookie

        override fun setAcceptThirdPartyCookies(webview: WebView?, accept: Boolean) {
            thirdPartyWebView = webview
            thirdPartyAccepted = accept
        }

        override fun acceptThirdPartyCookies(webview: WebView?): Boolean =
            thirdPartyAccepted && thirdPartyWebView === webview

        val writes = mutableListOf<Pair<String?, String?>>()
        override fun setCookie(url: String?, value: String?) { writes.add(url to value) }
        override fun setCookie(url: String?, value: String?, callback: ValueCallback<Boolean>?) = Unit
        override fun getCookie(url: String?): String = cookiesByUrl[url].orEmpty()
        @Deprecated("Deprecated in Java")
        override fun removeSessionCookie() = Unit
        override fun removeSessionCookies(callback: ValueCallback<Boolean>?) = Unit
        @Deprecated("Deprecated in Java")
        override fun removeAllCookie() = Unit
        override fun removeAllCookies(callback: ValueCallback<Boolean>?) = Unit
        override fun hasCookies(): Boolean = cookiesByUrl.isNotEmpty()
        @Deprecated("Deprecated in Java")
        override fun removeExpiredCookie() = Unit
        override fun flush() { flushCalls++ }
    }

    @Test
    fun importedLoginSeedsAnEmptyViewAndReplacesAnotherAccount() {
        val site = WebLoginSite.DOUYIN
        val seeds = CoreJson.decodeFromString<List<SeedCookie>>(
            """[{"name":"sessionid","value":"new","domain":".douyin.com","path":"/","httpOnly":true},
                {"name":"ttwid","value":"new-device"}]""",
        )
        for (header in listOf("", "sessionid=old; ttwid=old-device")) {
            val manager = RecordingCookieManager(mapOf(site.cookieUrl to header))
            assertTrue(seedWebCookies(manager, "https://www-hj.douyin.com/", seeds))
            assertEquals(1, manager.flushCalls)
            assertEquals(2, manager.writes.size)
            for (host in listOf("www.douyin.com", "www-hj.douyin.com")) {
                val target = "https://$host/".toHttpUrl()
                val parsed = manager.writes.map { (origin, header) -> Cookie.parse(origin!!.toHttpUrl(), header!!)!! }
                assertTrue(parsed.all { it.secure && it.matches(target) })
                assertTrue(parsed.first().httpOnly)
                assertEquals(listOf("new", "new-device"), parsed.map { it.value })
            }
        }
    }

    @Test
    fun sameLoginOnlyFillsMissingCookiesAndPreservesRenewedValues() {
        val url = WebLoginSite.DOUYIN.cookieUrl
        val header = "sessionid=same; msToken=fresh=="
        val manager = RecordingCookieManager(mapOf(url to header, "https://www-hj.douyin.com/" to header))
        val seeds = listOf(SeedCookie("sessionid", "same"), SeedCookie("msToken", "stale"))
        assertFalse(seedWebCookies(manager, url, seeds))
        assertEquals(0, manager.flushCalls)
        assertFalse(seedWebCookies(manager, url, seeds + SeedCookie("ttwid", "missing")))
        assertEquals(listOf(url to "ttwid=missing; Domain=.douyin.com; Path=/; Secure"), manager.writes)
        assertEquals(1, manager.flushCalls)

        val wwwOnly = RecordingCookieManager(mapOf(url to header))
        assertFalse(seedWebCookies(wwwOnly, url, seeds))
        assertEquals(listOf(url to "sessionid=same; Domain=.douyin.com; Path=/; Secure; HttpOnly"), wwwOnly.writes)
    }

    @Test
    fun sameLoginRepairsMissingWriteCookiesWithoutReplacingFreshTokens() {
        val url = WebLoginSite.DOUYIN.cookieUrl
        val write = "https://www-hj.douyin.com/"
        val manager = RecordingCookieManager(mapOf(
            url to "sessionid=same; sessionid_ss=same; sid_tt=same; passport_csrf_token=fresh; msToken=device",
            write to "sessionid=same; sid_tt=same",
        ))
        val seeds = listOf(
            SeedCookie("sessionid", "same"), SeedCookie("sessionid_ss", "same", "www.douyin.com", httpOnly = true),
            SeedCookie("sid_tt", "same"), SeedCookie("passport_csrf_token", "old"), SeedCookie("msToken", "old"),
        )
        assertFalse(seedWebCookies(manager, url, seeds))
        val parsed = manager.writes.map { (origin, header) -> Cookie.parse(origin!!.toHttpUrl(), header!!)!! }
        assertEquals(listOf("sessionid_ss", "passport_csrf_token"), parsed.map { it.name })
        assertTrue(parsed.all { it.secure && it.matches(write.toHttpUrl()) })
        assertTrue(parsed.first().httpOnly)
        assertEquals("fresh", parsed.last().value)
    }

    @Test
    fun sameLoginIsRepairedOnTheLiveRoomHostItSeeds() {
        // #864: the login is on www and the write host, but the room's own host does not see it.
        val www = WebLoginSite.DOUYIN.cookieUrl
        val live = "https://live.douyin.com/"
        val login = "sessionid=same; sessionid_ss=same; sid_tt=same"
        val manager = RecordingCookieManager(mapOf(www to login, "https://www-hj.douyin.com/" to login, live to "ttwid=device"))
        val seeds = listOf(
            SeedCookie("sessionid", "same", ".douyin.com", httpOnly = true),
            SeedCookie("sessionid_ss", "same", "www.douyin.com", httpOnly = true),
            SeedCookie("sid_tt", "same"),
        )
        assertFalse("the same login does not reload the page", seedWebCookies(manager, "https://live.douyin.com/123456", seeds))
        val parsed = manager.writes.map { (origin, header) -> Cookie.parse(origin!!.toHttpUrl(), header!!)!! }
        val room = "https://live.douyin.com/123456".toHttpUrl()
        assertEquals(setOf("sessionid", "sessionid_ss", "sid_tt"), parsed.filter { it.matches(room) }.map { it.name }.toSet())
        assertTrue(parsed.filter { it.matches(room) }.all { it.value == "same" && it.secure })

        // Once the room's host sees the login, seeding it again writes nothing.
        val healthy = RecordingCookieManager(mapOf(www to login, "https://www-hj.douyin.com/" to login, live to login))
        assertFalse(seedWebCookies(healthy, "https://live.douyin.com/123456", seeds))
        assertTrue(healthy.writes.isEmpty())
    }

    @Test
    fun clearingTheDouyinLoginAlsoClearsTheLiveRoomHost() {
        val manager = RecordingCookieManager(mapOf("https://live.douyin.com/" to "sessionid=old"))
        clearDouyinCookies(manager)
        assertTrue(manager.writes.any { (origin, header) -> origin == "https://live.douyin.com/" && header!!.startsWith("sessionid=; Max-Age=0") })
    }

    @Test
    fun tiktokSidAndUntrustedCookieScopesStayIsolated() {
        val url = WebLoginSite.TIKTOK.cookieUrl
        val manager = RecordingCookieManager()
        val seeds = listOf(
            SeedCookie("sid_tt", "login", ".tiktok.com"), SeedCookie("other", "x", ".douyin.com"),
            SeedCookie("bad", "x; Domain=example.org"), SeedCookie("expired", "x", expires = 1),
        )
        assertFalse(seedWebCookies(manager, "https://www.tiktok.com.example.org/", seeds))
        assertFalse(seedWebCookies(manager, WebLoginSite.DOUYIN.cookieUrl, seeds))
        assertTrue(manager.writes.isEmpty())
        assertTrue(seedWebCookies(manager, url, seeds))
        assertEquals(listOf(url to "sid_tt=login; Domain=.tiktok.com; Path=/; Secure"), manager.writes)
    }

    @Test
    @Suppress("DEPRECATION")
    fun configureReverseWebViewEnablesDatabaseAndThirdPartyCookies() {
        val context = RuntimeEnvironment.getApplication()
        val webView = WebView(context)
        val recorder = RecordingCookieManager()

        configureReverseWebView(webView, recorder)

        assertTrue("JavaScript must be enabled", webView.settings.javaScriptEnabled)
        assertTrue("DOM storage must be enabled", webView.settings.domStorageEnabled)
        assertTrue("Database storage must be enabled for Android 9 WebView", webView.settings.databaseEnabled)
        assertTrue("Wide viewport must be enabled for desktop login layouts", webView.settings.useWideViewPort)
        assertTrue("Overview mode must be enabled for desktop login layouts", webView.settings.loadWithOverviewMode)
        assertTrue("Cookies must be accepted", recorder.acceptedCookie)
        assertSame("Third-party cookies must target the created WebView", webView, recorder.thirdPartyWebView)
        assertTrue(
            "Third-party cookies must be enabled for cross-origin QR sessions (creator.douyin.com <-> sso.douyin.com)",
            recorder.thirdPartyAccepted,
        )

        // Default CookieManager path must also succeed without throwing on Robolectric SDK 28 and 35.
        configureReverseWebView(webView)
        assertTrue(CookieManager.getInstance().acceptCookie())
    }

    @Implements(WebView::class)
    class LoadingWebView : ShadowWebView() {
        init { performSuccessfulPageLoadClientCallbacks() }
    }

    @Test
    @Config(sdk = [28], shadows = [CountingWebView::class])
    fun aPassedVerificationLoadsTheDouyinPageAfreshInTheSameView() = runBlocking {
        CountingWebView.loads.clear()
        val bridge = NativeReverseBridge(RuntimeEnvironment.getApplication(), CoreClient(CoreEndpoint("http://localhost/", "")), this)
        val feed = "https://www.douyin.com/?recommend=1"
        val first = bridge.loadedPage(feed)
        assertSame(first, bridge.loadedPage(feed))
        assertEquals("a read runs again in the page already open", listOf(feed), CountingWebView.loads.toList())

        bridge.reloadDouyinPage()
        assertSame(first, bridge.loadedPage(feed))
        assertEquals(listOf(feed, feed), CountingWebView.loads.toList())
        assertSame(first, bridge.loadedPage(feed))
        assertEquals(listOf(feed, feed), CountingWebView.loads.toList())
        bridge.stop()
        shadowOf(Looper.getMainLooper()).idle()
    }

    @Test
    @Config(sdk = [23], shadows = [LoadingWebView::class])
    fun douyinDoesNotAdvertiseAudioWorkletToOldWebViews() = runBlocking {
        val context = RuntimeEnvironment.getApplication()
        val desktop = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko)"
        val usual = "$desktop Chrome/131.0.0.0 Safari/537.36"
        val feed = "https://www.douyin.com/?recommend=1"
        for ((version, expected) in listOf("66.0.3359.158" to 66, "69.0.3497.100" to 69, "70.0.3538.110" to 131)) {
            val system = "Mozilla/5.0 (Linux; Android 6.0.1; MiTV4-ANSM0; wv) Version/4.0 Chrome/$version Mobile Safari/537.36"
            ShadowWebSettings.setDefaultUserAgent(system)
            val bridge = NativeReverseBridge(context, CoreClient(CoreEndpoint("http://localhost/", "")), this)
            suspend fun navigate(url: String, blank: Boolean = false): String {
                val page = async(start = CoroutineStart.UNDISPATCHED) { bridge.page(url, blank, localLogin = true) }
                shadowOf(Looper.getMainLooper()).idle()
                return withTimeout(2000) { page.await() }.settings.userAgentString
            }
            val douyin = "$desktop Chrome/$expected.0.0.0 Safari/537.36"
            assertEquals(douyin, navigate(feed))
            assertEquals(usual, navigate(feed, blank = true))
            assertEquals(usual, navigate(WebLoginSite.TIKTOK.loginUrl))
            assertEquals(douyin, navigate(WebLoginSite.DOUYIN.loginUrl))
            assertEquals(system, navigate("https://www.youtube.com/robots.txt", blank = true))
            bridge.stop()
            shadowOf(Looper.getMainLooper()).idle()
        }
    }

    @Test
    @Config(sdk = [28], shadows = [CountingWebView::class])
    fun reloadingLeavesOtherSitesPagesAlone() = runBlocking {
        CountingWebView.loads.clear()
        val bridge = NativeReverseBridge(RuntimeEnvironment.getApplication(), CoreClient(CoreEndpoint("http://localhost/", "")), this)
        val tiktok = WebLoginSite.TIKTOK.loginUrl
        bridge.loadedPage(tiktok)
        bridge.reloadDouyinPage()
        bridge.loadedPage(tiktok)
        assertEquals(listOf(tiktok), CountingWebView.loads.toList())
        bridge.stop()
        shadowOf(Looper.getMainLooper()).idle()
    }

    @Test
    fun verifiedLoginReplacesTheCachedPageEvenWhenCookiesAlreadyMatch() = runBlocking {
        val context = RuntimeEnvironment.getApplication()
        val bridge = NativeReverseBridge(context, CoreClient(CoreEndpoint("http://localhost/", "")), this)
        val site = WebLoginSite.DOUYIN
        val manager = RecordingCookieManager(mapOf(site.cookieUrl to "sessionid=phone"))
        val session = CoreJson.decodeFromString<SeedCookie>("""{"name":"sessionid","value":"phone","localWeb":true}""")
        assertFalse(seedWebCookies(manager, site.loginUrl, listOf(session)))
        suspend fun current() = withTimeout(2000) { bridge.page(site.loginUrl, blank = false, localLogin = session.localWeb) }
        fun login(path: String): WebView {
            val view = WebView(MutableContextWrapper(context))
            val retain = bridge.prepareDouyinLogin(view)
            assertTrue(shadowOf(view).getJavascriptInterface("__mydouyinBridge") != null)
            view.loadUrl(site.cookieUrl + path)
            assertTrue(retain())
            return view
        }
        val old = login("user/old")
        assertSame(old, current())
        val verified = login("user/new")
        repeat(3) { assertSame(verified, current()) }
        assertTrue(shadowOf(old).wasDestroyCalled())
        assertEquals(site.cookieUrl + "user/new", shadowOf(verified).lastLoadedUrl)
        val pending = login("user/pending")
        bridge.discardDouyinLogin()
        assertTrue(shadowOf(pending).wasDestroyCalled())
        verified.destroy()
    }

    @Test
    fun loginRedirectsCannotSupplyTheSigningPage() = runBlocking {
        val context = RuntimeEnvironment.getApplication()
        val bridge = NativeReverseBridge(context, CoreClient(CoreEndpoint("http://localhost/", "")), this)
        for (url in listOf("https://sso.douyin.com/", "https://m.douyin.com/", "https://www.douyin.com.example.org/")) {
            val view = WebView(context)
            val retain = bridge.prepareDouyinLogin(view)
            view.loadUrl(url)
            assertFalse(retain())
            view.destroy()
        }
    }

    @Test
    fun collectCookiesForUrlMergesDouyinSubdomainAndPrimaryCookies() {
        val recorder = RecordingCookieManager(
            mapOf(
                "https://creator.douyin.com/?tv_login=abc" to "ttwid=t1; passport_csrf_token=csrf1",
                "https://www.douyin.com/" to "sessionid=sid-main; ttwid=t2",
            ),
        )

        val cookies = collectCookiesForUrl("https://creator.douyin.com/?tv_login=abc", recorder)

        assertTrue("CookieManager.flush() should be invoked", recorder.flushCalls >= 1)
        assertEquals(listOf("ttwid=t2", "passport_csrf_token=csrf1", "sessionid=sid-main"), cookies)
    }

    /** The YouTube signing call the core sends; its scripts need Chrome 66 (#221). */
    @OptIn(ExperimentalCoroutinesApi::class)
    private fun youtubeSignReply(): BridgeResponse {
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Unconfined)
        val bridge = NativeReverseBridge(RuntimeEnvironment.getApplication(), CoreClient(CoreEndpoint("http://localhost/", "")), scope)
        val frame = """{"id":"yt-1","method":"webview.eval","params":{"url":"https://www.youtube.com/robots.txt","js":"(async () => { return 1\n})()","timeoutMs":45000,"blank":true}}"""
        val reply = scope.async { bridge.handle(frame) }
        val deadline = System.currentTimeMillis() + 2_000
        while (!reply.isCompleted && System.currentTimeMillis() < deadline) {
            shadowOf(Looper.getMainLooper()).idle()
            Thread.sleep(10)
        }
        scope.cancel()
        assertTrue("answered at once, not after the 45 s signing timeout", reply.isCompleted)
        return CoreJson.decodeFromString(BridgeResponse.serializer(), reply.getCompleted())
    }

    private val chrome39Guide = NativeReverseBridge.oldWebViewMessage(39)!!

    // Android 5.1 and 6.0 read the WebView alike; the standard build's minSdk 23 keeps Robolectric at 23.
    @Test
    @Config(sdk = [23])
    fun preOreoStockChrome39WebViewGetsTheUpgradeGuide() {
        ShadowWebSettings.setDefaultUserAgent(
            "Mozilla/5.0 (Linux; Android 5.1.1; HisenseTV Build/LMY47V; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/39.0.0.0 Safari/537.36",
        )
        assertEquals(chrome39Guide, youtubeSignReply().error)
        assertTrue(chrome39Guide.contains("Android System WebView"))
        assertTrue(chrome39Guide.contains("客厅伴侣"))
    }

    /** A ROM whose user agent names no Chrome went on to a script Chrome 39 cannot parse, and waited. */
    @Test
    @Config(sdk = [23])
    fun preOreoWebViewPackageNamesTheVersionWhenTheUserAgentDoesNot() {
        ShadowWebSettings.setDefaultUserAgent("Mozilla/5.0 (Linux; U; Android 5.1.1; zh-cn; HisenseTV Build/LMY47V) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Safari/537.36")
        val webView = "com.google.android.webview"
        shadowOf(RuntimeEnvironment.getApplication().packageManager).installPackage(
            PackageInfo().apply {
                packageName = webView
                versionName = "39.0.2171.59"
                applicationInfo = ApplicationInfo().apply { packageName = webView }
            },
        )
        assertEquals(chrome39Guide, youtubeSignReply().error)
    }

    @Test
    fun currentWebViewPackageNamesTheVersionWhenTheUserAgentDoesNot() {
        ShadowWebSettings.setDefaultUserAgent("Mozilla/5.0 (Linux; Android 9; TV) AppleWebKit/537.36 (KHTML, like Gecko) Safari/537.36")
        ShadowWebView.setCurrentWebViewPackage(PackageInfo().apply { packageName = "com.google.android.webview"; versionName = "39.0.2171.59" })
        assertEquals(chrome39Guide, youtubeSignReply().error)
    }

    /** The play fails with the guide as a toast: it stays long enough to read, a short one does not linger. */
    @Test
    fun theGuideToastStaysUpLongEnoughToRead() {
        val asPlayFails = "生成播放凭据失败：$chrome39Guide"
        assertTrue(toastDurationMs(asPlayFails) >= 8_000L)
        assertEquals(3_000L, toastDurationMs("已切换片源"))
    }
}
