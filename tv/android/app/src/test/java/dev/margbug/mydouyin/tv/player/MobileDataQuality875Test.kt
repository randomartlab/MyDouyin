package dev.margbug.mydouyin.tv.player

import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.CoreEndpoint
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/** #875: on mobile data a play asks the core to cap the quality a video starts in. */
@RunWith(RobolectricTestRunner::class)
class MobileDataQuality875Test {
    @Test
    fun theCapAppliesOnlyOnMobileDataWithOneChosen() {
        assertEquals(720, mobileDataCap(720, onMobileData = true))
        assertEquals(0, mobileDataCap(720, onMobileData = false))
        assertEquals(0, mobileDataCap(0, onMobileData = true))
        assertEquals("不限制", mobileDataQualityLabel(0))
        assertEquals("480P", mobileDataQualityLabel(480))
    }

    @Test
    fun playSendsTheCapUnlessAQualityIsPicked() = runBlocking {
        val server = MockWebServer()
        repeat(3) { server.enqueue(MockResponse().setBody("""{"sessionId":"s1","source":"bili","id":"BV1","streamUrl":"https://example.com/v"}""")) }
        server.start()
        try {
            val client = CoreClient(CoreEndpoint(apiBaseUrl = server.url("/").toString(), token = "t"))
            var cap = 720
            client.playMaxHeight = { cap }

            client.play(PlayRequest(Mode.BILI, "BV1"))
            val capped = CoreJson.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
            assertEquals("720", capped["maxHeight"]!!.jsonPrimitive.content)

            client.play(PlayRequest(Mode.BILI, "BV1", quality = "80"))
            val picked = CoreJson.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
            assertFalse("a picked quality is played as picked", "maxHeight" in picked)

            cap = 0
            client.play(PlayRequest(Mode.BILI, "BV1"))
            val wifi = CoreJson.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
            assertFalse("no cap off mobile data", "maxHeight" in wifi)
        } finally {
            server.shutdown()
        }
    }
}
