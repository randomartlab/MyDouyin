package dev.margbug.mydouyin.tv.player

import android.app.ActivityManager
import android.os.Handler
import androidx.compose.runtime.snapshots.Snapshot
import androidx.media3.common.PlaybackException
import androidx.media3.exoplayer.ExoPlaybackException
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.ExoTimeoutException
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.CoreEndpoint
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.TvSettings
import java.time.Duration
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okhttp3.mockwebserver.SocketPolicy
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotSame
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowLooper
import org.robolectric.shadows.ShadowSystemClock

/**
 * Releases [p] through [release] the way a slow hardware codec does on a hi3751 (#1054): its
 * playback thread is still busy when the release timeout runs out, and Media3 reports
 * ERROR_CODE_TIMEOUT to the listeners still on the player.
 */
internal fun releaseTimingOut(p: ExoPlayer, release: () -> Unit) {
    val busy = CountDownLatch(1)
    val gate = CountDownLatch(1)
    Handler(p.playbackLooper).post {
        busy.countDown()
        gate.await(10, TimeUnit.SECONDS)
    }
    check(busy.await(5, TimeUnit.SECONDS)) { "playback thread never ran" }
    // Media3 measures the timeout on SystemClock, which Robolectric only moves by hand.
    val clock = thread {
        Thread.sleep(100)
        ShadowSystemClock.advanceBy(Duration.ofSeconds(10))
    }
    try {
        release()
    } finally {
        gate.countDown()
        clock.join()
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [28])
class PlayerReleaseTimeout1054Test {
    private lateinit var server: MockWebServer
    private lateinit var core: CoreClient
    private lateinit var scope: CoroutineScope
    private val app get() = RuntimeEnvironment.getApplication()

    @Before fun setUp() {
        server = MockWebServer()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse =
                // A stream that never answers keeps load errors out of the error state under test.
                if (request.path.orEmpty().startsWith("/stream/")) MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE)
                else MockResponse().setBody("{}")
        }
        server.start()
        core = CoreClient(CoreEndpoint(apiBaseUrl = server.url("/").toString().trimEnd('/'), token = "t"))
        scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    }

    @After fun tearDown() {
        scope.cancel()
        core.http.dispatcher.executorService.shutdown()
        server.shutdown()
        ShadowLooper.idleMainLooper()
    }

    private fun video(id: String) = PlaySession(
        sessionId = "sid-$id",
        source = Mode.BILI,
        id = id,
        streamUrl = server.url("/stream/$id.mp4").toString(),
        streamType = "mp4",
        durationSec = 300,
    )

    private fun controller() = PlaybackController(app, scope, { core }, { TvSettings() }, {})

    private fun Any.field(name: String): Any =
        javaClass.getDeclaredField(name).apply { isAccessible = true }.get(this)!!

    /** Media3 keeps the release timeout on its internal player and the surface one on the player. */
    private fun ExoPlayer.timeoutMs(name: String): Long =
        (if (name == "releaseTimeoutMs") field("internalPlayer").field(name) else field(name)) as Long

    private fun detachTimeout() = ExoPlaybackException.createForUnexpected(
        ExoTimeoutException(ExoTimeoutException.TIMEOUT_OPERATION_DETACH_SURFACE),
        PlaybackException.ERROR_CODE_TIMEOUT,
    )

    @Test fun androidSixAndOlderOrLowRamPlayersWaitForTheirCodecs() {
        assertTrue(slowCodecRelease(sdkInt = 22, lowRam = false))
        assertTrue(slowCodecRelease(sdkInt = 23, lowRam = false))
        assertTrue(slowCodecRelease(sdkInt = 34, lowRam = true))
        assertFalse(slowCodecRelease(sdkInt = 24, lowRam = false))

        val api22 = ExoPlayer.Builder(app).waitForSlowCodecRelease(app, sdkInt = 22).build()
        val modern = ExoPlayer.Builder(app).waitForSlowCodecRelease(app, sdkInt = 28).build()
        try {
            assertEquals(SLOW_CODEC_RELEASE_TIMEOUT_MS, api22.timeoutMs("releaseTimeoutMs"))
            assertEquals(SLOW_CODEC_RELEASE_TIMEOUT_MS, api22.timeoutMs("detachSurfaceTimeoutMs"))
            assertEquals(ExoPlayer.DEFAULT_RELEASE_TIMEOUT_MS, modern.timeoutMs("releaseTimeoutMs"))
            assertEquals(ExoPlayer.DEFAULT_DETACH_SURFACE_TIMEOUT_MS, modern.timeoutMs("detachSurfaceTimeoutMs"))
        } finally {
            api22.release()
            modern.release()
        }
    }

    @Test fun theTvPlayerOnALowRamDeviceWaitsForItsCodecs() {
        Shadows.shadowOf(app.getSystemService(ActivityManager::class.java)).setIsLowRamDevice(true)
        val pb = controller()
        try {
            pb.open(video("a"), PlayRequest(Mode.BILI, "a"))
            val p = checkNotNull(pb.player)
            assertEquals(SLOW_CODEC_RELEASE_TIMEOUT_MS, p.timeoutMs("releaseTimeoutMs"))
            assertEquals(SLOW_CODEC_RELEASE_TIMEOUT_MS, p.timeoutMs("detachSurfaceTimeoutMs"))
        } finally {
            pb.close()
        }
    }

    @Test fun aReleaseThatTimesOutLeavesNoErrorAndTheNextVideoOpensOnAFreshPlayer() {
        val pb = controller()
        try {
            pb.open(video("a"), PlayRequest(Mode.BILI, "a"))
            val first = checkNotNull(pb.player)
            // Activity onStop on a TV: the player goes and its codecs with it.
            releaseTimingOut(first) { pb.suspend() }
            assertTrue(first.isReleased)
            assertNull(pb.player)
            assertNull("a release timeout is not the session failing", pb.error)
            val report = pb.diagnostics.report(app)
            assertEquals(1, report.lines().count { "ERROR_CODE_TIMEOUT (1003)" in it && "Player release timed out" in it })

            pb.resume()
            val second = checkNotNull(pb.player)
            assertNotSame(first, second)
            assertNull(pb.error)

            // Leaving the player, then opening another video.
            releaseTimingOut(second) { pb.close() }
            assertTrue(second.isReleased)
            pb.prepareSwitch()
            pb.open(video("b"), PlayRequest(Mode.BILI, "b"))
            assertNull(pb.error)
            assertEquals("sid-b", pb.session?.sessionId)
            val third = checkNotNull(pb.player)
            assertNotSame(second, third)
            assertFalse(third.isReleased)
        } finally {
            pb.close()
        }
    }

    @Test fun switchingVideosKeepsTheOnePlayer() {
        val pb = controller()
        try {
            pb.open(video("a"), PlayRequest(Mode.BILI, "a"))
            val p = checkNotNull(pb.player)
            pb.prepareSwitch()
            pb.open(video("b"), PlayRequest(Mode.BILI, "b"))
            assertSame("a second decoder never starts beside the first", p, pb.player)
            assertFalse(p.isReleased)
        } finally {
            pb.close()
        }
    }

    @Test fun aSurfaceTimeoutOnStageRebuildsOnceAfterTheOldPlayerIsGoneThenLeavesARetryableError() {
        val pb = controller()
        val overlaps = mutableListOf<ExoPlayer>()
        var replaced: ExoPlayer? = null
        val watch = Snapshot.registerGlobalWriteObserver {
            val old = replaced ?: return@registerGlobalWriteObserver
            val now = pb.player
            if (now != null && now !== old && !old.isReleased) overlaps += now
        }
        try {
            pb.open(video("a"), PlayRequest(Mode.BILI, "a"))
            val first = checkNotNull(pb.player)
            replaced = first
            pb.handlePlayerError(detachTimeout())
            ShadowLooper.idleMainLooper()
            val second = checkNotNull(pb.player)
            assertNotSame(first, second)
            assertTrue(first.isReleased)
            assertNull(pb.error)
            assertTrue(pb.diagnostics.report(app).contains("timeout_recovery"))

            replaced = second
            pb.handlePlayerError(detachTimeout())
            ShadowLooper.idleMainLooper()
            assertSame("one rebuild per session", second, pb.player)
            assertEquals("播放失败：ERROR_CODE_TIMEOUT", pb.error)

            // Play on the failed stream starts it again on a clean player.
            pb.togglePlayPause()
            ShadowLooper.idleMainLooper()
            val third = checkNotNull(pb.player)
            assertNotSame(second, third)
            assertTrue(second.isReleased)
            assertNull(pb.error)
            assertTrue("a new player was built while the old one still held its codec", overlaps.isEmpty())
        } finally {
            watch.dispose()
            pb.close()
        }
    }
}
