package dev.margbug.mydouyin.tv.core

import java.util.concurrent.TimeUnit
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class WebLoginTest {
    @Test
    fun loginNavigationStaysOnTheSelectedPlatformsHttpsHosts() {
        for (site in WebLoginSite.entries) {
            assertTrue(site.allowsNavigation(site.loginUrl))
            assertTrue(site.allowsNavigation(site.cookieUrl))
        }
        assertTrue(WebLoginSite.DOUYIN.allowsNavigation("https://sso.douyin.com/verify"))
        assertTrue(WebLoginSite.FANQIE.allowsNavigation("https://fanqienovel.com/main/writer/login"))
        assertTrue(WebLoginSite.FANQIE.allowsNavigation("https://www.fanqienovel.com/"))
        assertTrue(WebLoginSite.FANQIE.allowsNavigation("https://sso.fanqienovel.com/verify"))
        assertEquals("https://fanqienovel.com/", WebLoginSite.FANQIE.cookieUrl)
        assertTrue(WebLoginSite.XIMALAYA.allowsNavigation("https://passport.ximalaya.com/page/web/login"))
        assertTrue(WebLoginSite.XIMALAYA.allowsNavigation("https://www.ximalaya.com/my/subscribed"))
        assertFalse(WebLoginSite.DOUYIN.allowsNavigation("https://www.tiktok.com/login"))
        assertFalse(WebLoginSite.DOUYIN.allowsNavigation("https://www.douyin.com.example.test/"))
        assertFalse(WebLoginSite.TIKTOK.allowsNavigation("https://faketiktok.com/"))
        assertFalse(WebLoginSite.TIKTOK.allowsNavigation("https://example.test@www.tiktok.com/"))
        assertFalse(WebLoginSite.TIKTOK.allowsNavigation("http://www.tiktok.com/"))
        assertFalse(WebLoginSite.FANQIE.allowsNavigation("https://fanqienovel.com.example.test/"))
        assertFalse(WebLoginSite.FANQIE.allowsNavigation("https://fakefanqienovel.com/"))
        assertFalse(WebLoginSite.FANQIE.allowsNavigation("http://fanqienovel.com/main/writer/login"))
        assertFalse(WebLoginSite.XIMALAYA.allowsNavigation("https://ximalaya.com.example.test/"))
        assertFalse(WebLoginSite.XIMALAYA.allowsNavigation("http://www.ximalaya.com/"))
        assertEquals(WebLoginSite.FANQIE, WebLoginSite.forMode(Mode.FANQIE))
        assertEquals(WebLoginSite.XIMALAYA, WebLoginSite.forMode(Mode.XIMALAYA))
        assertNull(WebLoginSite.forMode(Mode.BILI))
    }

    @Test
    fun importRequiresThePlatformsSignedInCookie() {
        val guestCookies = "ttwid=guest; sessionid=; 1&_token=; broken; =empty"
        assertNull(WebLoginSite.DOUYIN.cookiesForImport(guestCookies))
        assertNull(WebLoginSite.TIKTOK.cookiesForImport(guestCookies))
        assertNull(WebLoginSite.FANQIE.cookiesForImport(guestCookies))
        assertNull(WebLoginSite.XIMALAYA.cookiesForImport(guestCookies))
        assertNull(WebLoginSite.DOUYIN.cookiesForImport("sid_tt=session"))
        assertNotNull(WebLoginSite.DOUYIN.cookiesForImport("sessionid=session"))
        for (name in listOf("sessionid", "sessionid_ss", "sid_tt")) {
            assertNotNull(WebLoginSite.TIKTOK.cookiesForImport("$name=session"))
        }
        for (name in listOf("sessionid", "sessionid_ss", "sid_tt", "sid_guard", "sid_ucp_v1", "ssid_ucp_v1", "tt_sessionid", "uid_tt", "uid_tt_ss")) {
            assertNotNull(WebLoginSite.FANQIE.cookiesForImport("$name=session"))
        }
        for (name in listOf("1&_token", "1%26_token", "_token")) {
            assertNotNull(WebLoginSite.XIMALAYA.cookiesForImport("$name=334455%26secret"))
        }
    }

    @Test
    fun importPostsBrowserCookiesAsTheAuthenticatedCoreContractArray() = runBlocking {
        MockWebServer().use { server ->
            server.start()
            val client = CoreClient(CoreEndpoint(apiBaseUrl = server.url("/").toString(), token = "core-token"))
            for ((site, session) in listOf(
                WebLoginSite.DOUYIN to "sessionid",
                WebLoginSite.TIKTOK to "sessionid_ss",
                WebLoginSite.FANQIE to "sid_tt",
                WebLoginSite.XIMALAYA to "1&_token",
            )) {
                server.enqueue(MockResponse().setBody("""{"signedIn":true,"account":"test account","canImport":true}"""))
                val cookies = requireNotNull(site.cookiesForImport("ttwid=browser; $session=abc==; invalid; blank="))
                val result = client.importAuth(site.mode, cookies)
                assertTrue(result.signedIn)
                assertEquals("test account", result.account)

                val request = requireNotNull(server.takeRequest(1, TimeUnit.SECONDS))
                assertEquals("POST", request.method)
                assertEquals("/api/v1/auth/${site.mode.id}/import", request.path)
                assertEquals("Bearer core-token", request.getHeader("Authorization"))
                assertTrue(request.getHeader("Content-Type").orEmpty().startsWith("application/json"))
                val source = if (site == WebLoginSite.DOUYIN) ",\"localWeb\":true" else ""
                val expected = CoreJson.parseToJsonElement("""[{"name":"ttwid","value":"browser"},{"name":"$session","value":"abc=="$source}]""")
                assertEquals(expected, CoreJson.parseToJsonElement(request.body.readUtf8()))
            }
        }
    }

    @Test
    fun importNeverFollowsARedirectToAnotherServer() = runBlocking {
        MockWebServer().use { server ->
            MockWebServer().use { other ->
                server.start()
                other.start()
                other.enqueue(MockResponse().setBody("""{"signedIn":true}"""))
                server.enqueue(MockResponse().setResponseCode(307).setHeader("Location", other.url("/collect")))
                val client = CoreClient(CoreEndpoint(apiBaseUrl = server.url("/").toString(), token = "core-token"))
                val cookies = requireNotNull(WebLoginSite.DOUYIN.cookiesForImport("sessionid=test"))
                val error = runCatching { client.importAuth(Mode.DOUYIN, cookies) }.exceptionOrNull()

                assertEquals(307, (error as? CoreException)?.status)
                assertEquals(0, other.requestCount)
            }
        }
    }
}
