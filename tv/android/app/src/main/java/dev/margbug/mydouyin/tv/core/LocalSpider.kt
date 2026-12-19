package dev.margbug.mydouyin.tv.core

import android.app.Application
import android.content.Context
import android.util.Log
import com.github.catvod.crawler.Spider
import com.github.catvod.spider.Init
import dalvik.system.DexClassLoader
import java.io.File
import java.lang.reflect.Modifier
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okio.ByteString.Companion.encodeUtf8
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.CancellationException
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.FutureTask
import java.util.concurrent.RejectedExecutionException
import java.util.concurrent.ThreadPoolExecutor
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put

/** Only the core's authenticated reverse bridge can submit these companion RPCs. */
internal class LocalSpider(
    private val context: Application,
    private val loader: (File) -> ClassLoader = { file ->
        object : DexClassLoader(file.path, context.codeCacheDir.path, null, Spider::class.java.classLoader) {
            // Some JARs include their own Init with plugin-specific helpers. Keep Spider parent-first.
            override fun loadClass(name: String, resolve: Boolean): Class<*> {
                if (name != Init::class.java.name) return super.loadClass(name, resolve)
                return synchronized(this) {
                    findLoadedClass(name) ?: try { findClass(name) } catch (_: ClassNotFoundException) {
                        super.loadClass(name, resolve)
                    }
                }
            }
        }
    },
) {
    private val workers = ThreadPoolExecutor(6, 6, 30, TimeUnit.SECONDS, ArrayBlockingQueue(12)) { runnable ->
        Thread(runnable, "tvbox-dex").apply { isDaemon = true }
    }.apply { allowCoreThreadTimeOut(true) }
    private val directory = context.codeCacheDir.resolve("tvbox-dex")
    private val jars = SpiderJar(directory)
    private val active = mutableMapOf<File, Int>()
    private val calls = ConcurrentHashMap<String, FutureTask<JsonObject>>()
    @Volatile private var session = Session()

    private class Session {
        val loaders = LinkedHashMap<String, Lazy<ClassLoader>>()
        val spiders = LinkedHashMap<List<String>, Lazy<Spider>>()

        // Never run plugin code while holding a cache lock. A blocked init only affects its own JAR.
        fun <K, V> entry(cache: LinkedHashMap<K, Lazy<V>>, key: K, limit: Int, create: () -> V): Lazy<V> =
            synchronized(cache) {
                cache.getOrPut(key) {
                    if (cache.size >= limit) cache.remove(cache.keys.first())
                    lazy(create)
                }
            }
    }

    fun reset() {
        session = Session()
        calls.values.forEach { it.cancel(true) }
        workers.purge()
    }

    fun close() {
        reset()
        workers.shutdownNow()
    }

    suspend fun handle(path: String, params: JsonObject): JsonObject = try {
        val id = params["rpcId"]?.jsonPrimitive?.content.orEmpty()
        when (path) {
            "/health" -> buildJsonObject { put("status", "ok"); put("version", "android-dex") }
            "/spider/reset" -> { reset(); success() }
            "/spider/cancel" -> { calls[id]?.cancel(true); success() }
            "/spider/call" -> {
                require(id.isNotBlank())
                val timeout = params["timeoutMs"]?.jsonPrimitive?.content?.toLongOrNull() ?: LIMIT_MS
                val state = session
                withTimeoutOrNull(timeout.coerceIn(1, LIMIT_MS)) {
                    suspendCancellableCoroutine { cont ->
                        val task = object : FutureTask<JsonObject>({ invoke(state, params) }) {
                            fun reject() = set(failure("busy"))
                            override fun done() {
                                calls.remove(id, this)
                                val reply = try { get() } catch (_: CancellationException) {
                                    failure("cancel")
                                } catch (t: Throwable) { failure("call", t.cause ?: t) }
                                cont.resume(reply)
                            }
                        }
                        if (calls.putIfAbsent(id, task) != null) {
                            cont.resume(failure("busy"))
                        } else {
                            cont.invokeOnCancellation { task.cancel(true) }
                            try { workers.execute(task) } catch (_: RejectedExecutionException) {
                                task.reject()
                            }
                        }
                    }
                } ?: failure("timeout")
            }
            else -> failure("unsupported")
        }
    } catch (t: Throwable) { failure("request", t) }

    private fun invoke(state: Session, request: JsonObject): JsonObject {
        fun arg(key: String) = request[key]?.jsonPrimitive?.content.orEmpty()
        val api = arg("api").removePrefix("csp_").removePrefix("com.github.catvod.spider.")
        require(api.matches(CLASS_NAME))
        val jar = arg("jar")
        val marker = directory.resolve((jar + "\n" + api).encodeUtf8().sha256().hex() + ".running")
        val source = arg("siteKey").take(64).substringBefore('?').filterNot { it.isISOControl() }
        val url = jar.substringBefore(';').toHttpUrlOrNull()?.redact()
        val label = "site=$source jar=$url class=$api method=${arg("method")}"
        synchronized(active) {
            val count = active[marker] ?: 0
            if (count == 0) {
                if (marker.exists() && System.currentTimeMillis() - marker.lastModified() < TimeUnit.DAYS.toMillis(1)) {
                    Log.w("LocalSpider", "quarantined $label")
                    return failure("quarantine")
                }
                check(directory.isDirectory || directory.mkdirs() || directory.isDirectory)
                marker.writeText("")
            }
            active[marker] = count + 1
        }
        try {
            Log.d("LocalSpider", label)
            return call(state, request, api, jar).also { result ->
                if (result["stage"] != null) Log.w("LocalSpider", "$label ${result["stage"]} ${result["error"]}")
            }
        } catch (t: Throwable) {
            Log.w("LocalSpider", "$label ${t.javaClass.name}")
            throw t
        } finally {
            synchronized(active) {
                val left = active.getValue(marker) - 1
                if (left == 0) {
                    active.remove(marker)
                    marker.delete()
                } else active[marker] = left
            }
        }
    }

    private fun call(state: Session, request: JsonObject, api: String, jar: String): JsonObject {
        fun arg(key: String) = request[key]?.jsonPrimitive?.content.orEmpty()
        val ext = arg("ext")
        val key = listOf(jar, api, arg("siteKey"), ext)
        val entry = state.entry(state.spiders, key, 32) {
            val classes = state.entry(state.loaders, jar, 8) { classes(state, jar) }.value
            val type = classes.loadClass("com.github.catvod.spider.$api").asSubclass(Spider::class.java)
            type.getDeclaredConstructor().newInstance().also { it.init(context, ext) }
        }
        synchronized(entry) {
            check(state === session && !Thread.currentThread().isInterrupted)
            val spider = try { entry.value } catch (t: Throwable) { return failure("init", t) }
            check(state === session && !Thread.currentThread().isInterrupted)
            val method = arg("method")
            val result = when (method) {
                "homeContent" -> spider.homeContent(arg("filter").toBoolean())
                "homeVideoContent" -> spider.homeVideoContent()
                "categoryContent" -> spider.categoryContent(
                    arg("tid"), arg("pg"), arg("filter").toBoolean(),
                    CoreJson.decodeFromString<HashMap<String, String>>(arg("extend").ifBlank { "{}" }),
                )
                "detailContent" -> spider.detailContent(listOf(arg("id")))
                "searchContent" -> spider.searchContent(arg("wd"), arg("quick").toBoolean(), arg("pg"))
                "playerContent" -> spider.playerContent(arg("flag"), arg("id"), emptyList())
                "action" -> spider.action(arg("action"))
                else -> return failure("unsupported")
            }.orEmpty().ifBlank { "{}" }
            require(result.length <= 2 * 1024 * 1024)
            if (method != "action") {
                val parsed = CoreJson.parseToJsonElement(result) as JsonObject
                if (method == "playerContent") {
                    val url = (parsed["url"] as? JsonPrimitive)?.content.orEmpty().trim()
                    if (PROXY_URL.containsMatchIn(url)) return failure("proxy")
                }
            }
            return success(result)
        }
    }

    private fun classes(state: Session, jar: String): ClassLoader {
        val file = jars.load(jar)
        check(state === session && !Thread.currentThread().isInterrupted)
        Init.init(context)
        val classes = loader(file)
        val init = classes.loadClass(Init::class.java.name)
        if (init != Init::class.java) {
            val start = try {
                init.getMethod("init", Context::class.java)
            } catch (_: NoSuchMethodException) {
                init.getMethod("init", Application::class.java)
            }
            start.invoke(null, context)
            // Guard constructors may enter JNI before Spider.init is called.
            for (name in listOf("context", "get")) {
                val getter = try { init.getMethod(name) } catch (_: NoSuchMethodException) { continue }
                if (Modifier.isStatic(getter.modifiers) && Context::class.java.isAssignableFrom(getter.returnType)) {
                    check(getter.invoke(null) != null) { "Init.$name returned null" }
                }
            }
        }
        return classes
    }

    private fun success(data: String = "{}") = buildJsonObject { put("code", 0); put("data", data) }
    private fun failure(stage: String, cause: Throwable? = null) = buildJsonObject {
        put("code", 1)
        put("stage", stage)
        put("error", (cause?.cause ?: cause)?.javaClass?.name ?: stage)
    }

    private companion object {
        const val LIMIT_MS = 15_000L
        val CLASS_NAME = Regex("[a-zA-Z_$][a-zA-Z0-9_$]*")
        val PROXY_URL = Regex("""^(proxy://|https?://(127\.0\.0\.1|localhost|\[::1])(:\d+)?/proxy\b)""", RegexOption.IGNORE_CASE)
    }
}
