package dev.margbug.mydouyin.tv.core

import android.app.Application
import android.content.Context
import com.github.catvod.spider.Init
import com.github.catvod.spider.LocalFixture
import java.io.ByteArrayOutputStream
import java.io.File
import java.net.URLClassLoader
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okio.Buffer
import okio.ByteString.Companion.encodeUtf8
import okio.ByteString.Companion.toByteString
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class LocalSpiderTest {
    private val context = RuntimeEnvironment.getApplication()
    private val server = MockWebServer().apply { start() }
    private val loaders = mutableListOf<URLClassLoader>()
    private val fixture = LocalFixture::class.java
    private val jarUrl = server.url("/fixture.jar").toString()
    private var pluginInit: Class<*>? = null
    private val runtime = LocalSpider(context) { file ->
        check(!file.canWrite() && file.name.matches(Regex("[0-9a-f]{64}\\.jar")))
        // Robolectric runs on a JVM. Load the fixture bytecode from the downloaded archive.
        object : URLClassLoader(arrayOf(file.toURI().toURL()), fixture.classLoader) {
            override fun loadClass(name: String, resolve: Boolean): Class<*> =
                when (name) {
                    Init::class.java.name -> pluginInit ?: super.loadClass(name, resolve)
                    fixture.name -> findLoadedClass(name) ?: findClass(name)
                    else -> super.loadClass(name, resolve)
                }
        }.also { loaders.add(it) }
    }

    @After fun close() {
        runtime.close()
        loaders.forEach { it.close() }
        server.shutdown()
    }

    private fun jar(dex: ByteArray? = "dex\n035\u0000".toByteArray().copyOf(112), traversal: Boolean = false): ByteArray {
        val bytes = ByteArrayOutputStream()
        ZipOutputStream(bytes).use { zip ->
            val path = fixture.name.replace('.', '/') + ".class"
            zip.putNextEntry(ZipEntry(path))
            fixture.getResourceAsStream("/$path")!!.use { it.copyTo(zip) }
            if (dex != null) {
                zip.putNextEntry(ZipEntry("classes.dex"))
                zip.write(dex)
            }
            if (traversal) zip.putNextEntry(ZipEntry("../escape"))
        }
        return bytes.toByteArray()
    }

    private fun serve(bytes: ByteArray) = server.enqueue(MockResponse().setBody(Buffer().write(bytes)))

    private fun params(method: String = "homeContent", ext: String = "site", jar: String = jarUrl, wd: String = "电影") = buildJsonObject {
        put("rpcId", "call1"); put("jar", jar); put("siteKey", "fixture"); put("ext", ext)
        put("api", "csp_LocalFixture"); put("method", method); put("timeoutMs", "60000")
        put("wd", wd); put("pg", "2"); put("tid", "tv"); put("extend", """{"year":"2026"}"""); put("id", "42")
    }

    private suspend fun call(args: JsonObject) = runtime.handle("/spider/call", args)
    private fun JsonObject.field(key: String) = getValue(key).jsonPrimitive.content

    @Test fun bridgeRequiresOptInAndAbiSurvivesMinification() = runBlocking {
        val bridge = NativeReverseBridge(context, CoreClient(CoreEndpoint(apiBaseUrl = jarUrl, token = "")), this)
        suspend fun request(method: String) = bridge.handle("""{"id":"1","method":"$method","params":${params()}}""")
        assertTrue(request("/spider/call").contains("disabled"))
        bridge.setLocalT3(true)
        assertTrue(request("/health").contains("android-dex"))
        bridge.setLocalT3(false)
        assertTrue(request("/spider/call").contains("disabled"))
        assertEquals(0, server.requestCount)
        assertTrue(File("proguard-rules.pro").readLines().contains("-keep class com.github.catvod.** { *; }"))
    }

    object ApplicationInit {
        var app: Application? = null
        @JvmStatic fun init(application: Application) { app = application }
        @JvmStatic fun get(): Application? = app
    }

    object BrokenInit {
        @JvmStatic fun init(context: Context) { check(context is Application) }
        @JvmStatic fun context(): Context? = null
    }

    @Test fun pluginContextMustBeReadyBeforeConstruction() = runBlocking {
        serve(jar())
        pluginInit = BrokenInit::class.java
        assertEquals("init", call(params()).field("stage"))
        pluginInit = ApplicationInit::class.java
        assertEquals("0", call(params()).field("code"))
        assertTrue(ApplicationInit.get() === context)
    }

    @Test fun interruptedPluginIsSkippedAcrossRestartButUpdatedJarCanRun() = runBlocking {
        val dir = context.codeCacheDir.resolve("tvbox-dex").apply { mkdirs() }
        val marker = dir.resolve("$jarUrl\nLocalFixture".encodeUtf8().sha256().hex() + ".running")
        marker.createNewFile()
        assertEquals("quarantine", call(params()).field("stage"))
        assertEquals(0, server.requestCount)
        serve(jar())
        assertEquals("0", call(params(jar = "$jarUrl?v=2")).field("code"))
        assertEquals(listOf(marker), dir.listFiles()!!.filter { it.extension == "running" })
    }

    @Test fun invokesDownloadedFixtureAndResetsInstancesButKeepsReadOnlyCache() = runBlocking {
        val bytes = jar()
        serve(bytes)
        val ref = "$jarUrl;md5;${bytes.toByteString().md5().hex()}"
        suspend fun data(method: String) = call(params(method, jar = ref)).field("data")
        assertTrue(data("homeContent").contains("site-1"))
        assertTrue(data("homeContent").contains("site-2"))
        assertTrue(data("categoryContent").contains("tv22026"))
        assertTrue(data("searchContent").contains("电影"))
        assertTrue(data("detailContent").contains("42"))
        assertTrue(data("playerContent").contains("42.mp4"))
        assertEquals("0", runtime.handle("/spider/reset", params()).field("code"))
        assertTrue(data("homeContent").contains("site-1"))
        assertEquals(2, loaders.size)
        assertEquals(1, server.requestCount)
    }

    @Test fun rejectsJvmCorruptionTraversalAndWrongDigestBeforeLoading() = runBlocking {
        for (bad in listOf(jar(null), byteArrayOf(1, 2), jar(ByteArray(120)), jar(traversal = true))) {
            serve(bad)
            assertEquals("init", call(params()).field("stage"))
        }
        serve(jar())
        assertEquals("init", call(params(jar = "$jarUrl;md5;${"0".repeat(32)}")).field("stage"))
        assertEquals("init", call(params(jar = "file:///tmp/test.jar")).field("stage"))
        assertEquals(5, server.requestCount)
        assertTrue(loaders.isEmpty())
    }

    @Test fun failedSpidersAreIsolatedWithinOneJar() = runBlocking {
        serve(jar())
        for ((ext, error) in mapOf("native" to "UnsatisfiedLinkError", "signature" to "SecurityException", "missing" to "NoClassDefFoundError")) {
            val reply = call(params(ext = ext))
            assertEquals("init", reply.field("stage"))
            assertEquals("java.lang.$error", reply.field("error"))
        }
        assertEquals("proxy", call(params("playerContent", ext = "proxy")).field("stage"))
        assertEquals("java.lang.LinkageError", call(params("searchContent", wd = "throw")).field("error"))
        assertEquals("0", call(params()).field("code"))
        assertEquals(1, server.requestCount)
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test fun cancelAndFifteenSecondDeadlineReleaseTheCaller() {
        serve(jar())
        runBlocking { assertEquals("0", call(params()).field("code")) }
        runTest {
            val slow = params("searchContent", wd = "wait")
            val first = async(start = CoroutineStart.UNDISPATCHED) { call(slow) }
            runtime.handle("/spider/cancel", slow)
            assertEquals("cancel", first.await().field("stage"))
            val second = async(start = CoroutineStart.UNDISPATCHED) { call(slow) }
            advanceTimeBy(14_999)
            assertFalse(second.isCompleted)
            advanceTimeBy(2)
            assertEquals("timeout", second.await().field("stage"))
        }
        runBlocking { assertEquals("0", call(params()).field("code")) }
    }
}
