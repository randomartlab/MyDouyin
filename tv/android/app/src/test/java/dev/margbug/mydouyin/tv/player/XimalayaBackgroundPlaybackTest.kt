package dev.margbug.mydouyin.tv.player

import android.app.Notification
import android.content.Intent
import androidx.media3.common.C
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.CoreEndpoint
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.TvSettings
import java.util.concurrent.CopyOnWriteArrayList
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowLooper

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [26])
class XimalayaBackgroundPlaybackTest {

    private lateinit var server: MockWebServer
    private lateinit var core: CoreClient
    private lateinit var scope: CoroutineScope
    private val deletedSessionIds = CopyOnWriteArrayList<String>()

    @Before
    fun setUp() {
        deletedSessionIds.clear()
        server = MockWebServer()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val path = request.path.orEmpty()
                if (request.method == "DELETE" && path.startsWith("/api/v1/play/")) {
                    deletedSessionIds += path.removePrefix("/api/v1/play/")
                    return MockResponse().setResponseCode(200).setBody("{}")
                }
                if (path == "/api/v1/play/progress") {
                    return MockResponse().setResponseCode(200).setBody("{}")
                }
                return MockResponse().setResponseCode(200).setBody("")
            }
        }
        server.start()
        val base = server.url("/").toString().trimEnd('/')
        core = CoreClient(CoreEndpoint(apiBaseUrl = base, token = "test-token"))
        scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    }

    @After
    fun tearDown() {
        scope.cancel()
        core.http.dispatcher.executorService.shutdown()
        server.shutdown()
        // Drain Compose snapshot dispatches queued by PlaybackController state writes before Robolectric resets the looper.
        ShadowLooper.idleMainLooper()
    }

    private fun ximalayaSession(
        sessionId: String = "xm-sess-1",
        id: String = "album-1001",
        title: String = "第1集 宇宙闪烁",
        subtitle: String = "三体全集有声剧",
        episodeIndex: Int = 0,
    ) = PlaySession(
        sessionId = sessionId,
        source = Mode.XIMALAYA,
        id = id,
        title = title,
        subtitle = subtitle,
        author = "喜马演播团",
        streamUrl = server.url("/stream/$sessionId.m4a").toString(),
        streamType = "m4a",
        durationSec = 600,
        currentEpisodeIndex = episodeIndex,
    )

    private fun videoSession(
        source: Mode = Mode.BILI,
        sessionId: String = "vid-sess-1",
        id: String = "BV1xx",
    ) = PlaySession(
        sessionId = sessionId,
        source = source,
        id = id,
        title = "测试视频",
        streamUrl = server.url("/stream/$sessionId.mp4").toString(),
        streamType = "mp4",
        durationSec = 300,
    )

    private fun waitForDelete(expectedId: String, timeoutMs: Long = 2_000L): Boolean {
        val deadline = System.currentTimeMillis() + timeoutMs
        while (System.currentTimeMillis() < deadline) {
            if (expectedId in deletedSessionIds) return true
            Thread.sleep(15)
        }
        return expectedId in deletedSessionIds
    }

    @Test
    fun ximalayaSurvivesSuspendAndResumeWithoutReleasingPlayerOrClosingCoreSession() {
        val app = RuntimeEnvironment.getApplication()
        val shadowApp = Shadows.shadowOf(app)
        val pb = PlaybackController(app, scope, { core }, { TvSettings() }, {})
        try {
            val s = ximalayaSession(sessionId = "xm-bg-1")
            val r = PlayRequest(Mode.XIMALAYA, s.id)
            pb.open(s, r)

            val initialPlayer = pb.player
            assertNotNull("ExoPlayer should be built on open", initialPlayer)
            assertTrue("Ximalaya should stay alive on suspend", pb.shouldKeepAliveOnSuspend())

            val started = shadowApp.nextStartedService
            assertNotNull("AudioPlaybackService should start when Ximalaya opens", started)
            assertEquals(AudioPlaybackService::class.java.name, started.component?.className)
            assertEquals("第1集 宇宙闪烁", started.getStringExtra(AudioPlaybackService.EXTRA_TITLE))
            assertEquals("三体全集有声剧", started.getStringExtra(AudioPlaybackService.EXTRA_SUBTITLE))
            assertTrue(started.getBooleanExtra(AudioPlaybackService.EXTRA_IS_PLAYING, false))

            // Simulate screen-off / Home button (Activity.onStop -> PlaybackController.suspend).
            pb.suspend()

            assertSame("ExoPlayer must stay alive across onStop for Ximalaya", initialPlayer, pb.player)
            assertNull("reopenRequestAfterSuspend must be null when Ximalaya stays alive", pb.reopenRequestAfterSuspend())
            assertNull("AudioPlaybackService must not stop on suspend while playing", shadowApp.nextStoppedService)
            assertFalse("Core PlayScope must not be closed on suspend", waitForDelete("xm-bg-1", timeoutMs = 150L))

            // Returning to foreground (Activity.onStart -> resume) keeps the uninterrupted player.
            pb.resume()
            assertSame("ExoPlayer must remain the exact uninterrupted instance on resume", initialPlayer, pb.player)
        } finally {
            pb.close()
        }
        assertTrue("close() must still close the core PlayScope", waitForDelete("xm-bg-1"))
    }

    @Test
    fun videoModeStillReleasesPlayerAndClosesCoreSessionOnSuspend() {
        val app = RuntimeEnvironment.getApplication()
        val shadowApp = Shadows.shadowOf(app)
        val pb = PlaybackController(app, scope, { core }, { TvSettings() }, {})
        try {
            val s = videoSession(source = Mode.BILI, sessionId = "bili-1")
            val r = PlayRequest(Mode.BILI, s.id)
            pb.open(s, r)

            assertNotNull(pb.player)
            assertNull("Video playback must not start AudioPlaybackService", shadowApp.nextStartedService)
            assertFalse("Non-Ximalaya session must not stay alive on suspend", pb.shouldKeepAliveOnSuspend())

            pb.suspend()

            assertNull("Video ExoPlayer must be released on suspend to free MediaCodec", pb.player)
            assertNotNull("Video session must return reopen request after suspend", pb.reopenRequestAfterSuspend())
            assertTrue("Video suspend must DELETE /api/v1/play/{id}", waitForDelete("bili-1"))
        } finally {
            pb.close()
        }
    }

    @Test
    fun backgroundPlaybackKeepsAPlayingVideoAsSoundOnlyWithSkipControls() {
        val app = RuntimeEnvironment.getApplication()
        val shadowApp = Shadows.shadowOf(app)
        val skips = mutableListOf<Int>()
        val pb = PlaybackController(app, scope, { core }, { TvSettings(backgroundPlayback = true) }, {}, onSkip = skips::add)
        fun videoDisabled() = C.TRACK_TYPE_VIDEO in pb.player!!.trackSelectionParameters.disabledTrackTypes
        try {
            val s = videoSession(source = Mode.DOUYIN, sessionId = "dy-bg-1").copy(author = "抖音作者")
            pb.open(s, PlayRequest(Mode.DOUYIN, s.id))
            assertNull("On screen, a video starts no notification", shadowApp.nextStartedService)
            val player = pb.player

            pb.suspend()
            assertSame("后台播放 keeps the same player across onStop", player, pb.player)
            assertTrue("Off screen the video track is off", videoDisabled())
            assertNull(pb.reopenRequestAfterSuspend())
            assertFalse(waitForDelete("dy-bg-1", timeoutMs = 150L))
            val started = shadowApp.nextStartedService
            assertEquals("测试视频", started.getStringExtra(AudioPlaybackService.EXTRA_TITLE))
            assertEquals("抖音作者", started.getStringExtra(AudioPlaybackService.EXTRA_SUBTITLE))
            assertTrue(started.getBooleanExtra(AudioPlaybackService.EXTRA_CAN_SKIP, false))

            val service = Robolectric.buildService(AudioPlaybackService::class.java).create().get()
            service.onStartCommand(Intent(service, AudioPlaybackService::class.java).setAction(AudioPlaybackService.ACTION_NEXT), 0, 1)
            service.onStartCommand(Intent(service, AudioPlaybackService::class.java).setAction(AudioPlaybackService.ACTION_PREVIOUS), 0, 2)
            assertEquals(listOf(1, -1), skips)

            pb.resume()
            assertSame(player, pb.player)
            assertFalse("Back on screen the video track returns", videoDisabled())
            assertNotNull("Back on screen the notification goes", shadowApp.nextStoppedService)

            pb.playWhenReady(false)
            pb.suspend()
            assertNull("A paused video still frees its decoders on onStop", pb.player)
        } finally {
            pb.close()
        }
    }

    @Test
    fun pauseSleepSwitchAndCloseStopForegroundServiceAndCleanup() {
        val app = RuntimeEnvironment.getApplication()
        val shadowApp = Shadows.shadowOf(app)
        val pb = PlaybackController(app, scope, { core }, { TvSettings() }, {})
        try {
            val s = ximalayaSession(sessionId = "xm-ctrl-1")
            val r = PlayRequest(Mode.XIMALAYA, s.id)
            pb.open(s, r)
            assertNotNull(shadowApp.nextStartedService)

            // User pause stops the foreground service right away, but paused-in-session still survives onStop.
            pb.playWhenReady(false)
            val stoppedOnPause = shadowApp.nextStoppedService
            assertNotNull("Pausing must stop AudioPlaybackService immediately", stoppedOnPause)
            assertEquals(AudioPlaybackService::class.java.name, stoppedOnPause.component?.className)
            assertTrue("Paused-in-session Ximalaya without error keeps player alive on suspend", pb.shouldKeepAliveOnSuspend())
            val pausedPlayer = pb.player
            pb.suspend()
            assertSame(pausedPlayer, pb.player)
            assertNull(pb.reopenRequestAfterSuspend())
            pb.resume()

            // Resuming restarts the foreground service.
            pb.playWhenReady(true)
            assertNotNull("Resuming Ximalaya must restart AudioPlaybackService", shadowApp.nextStartedService)

            // Sleep timer pause stops service AND lets suspend() tear down cleanly.
            pb.pauseForSleep()
            assertNotNull("pauseForSleep must stop AudioPlaybackService", shadowApp.nextStoppedService)
            assertFalse("Sleep-paused Ximalaya must not stay alive on suspend", pb.shouldKeepAliveOnSuspend())
            pb.suspend()
            assertNull("Sleep-paused suspend releases player", pb.player)
            assertTrue("Sleep-paused suspend closes core session", waitForDelete("xm-ctrl-1"))

            // Switching from Ximalaya to a video card stops foreground service and closes core session.
            val s2 = ximalayaSession(sessionId = "xm-ctrl-2")
            pb.open(s2, r)
            assertNotNull(shadowApp.nextStartedService)
            pb.prepareSwitch(MediaCard(source = Mode.DOUYIN, id = "dy-1", title = "抖音视频"))
            assertNotNull("Switching to non-Ximalaya must stop AudioPlaybackService", shadowApp.nextStoppedService)
            assertTrue("prepareSwitch must close outgoing Ximalaya core session", waitForDelete("xm-ctrl-2"))
        } finally {
            pb.close()
        }
    }

    @Test
    fun backgroundEpisodeSwitchKeepsForegroundServiceAliveAndUpdatesNotification() {
        val app = RuntimeEnvironment.getApplication()
        val shadowApp = Shadows.shadowOf(app)
        val pb = PlaybackController(app, scope, { core }, { TvSettings() }, {})
        try {
            val ep1 = ximalayaSession(sessionId = "xm-ep-1", title = "第1集", episodeIndex = 0)
            val req1 = PlayRequest(Mode.XIMALAYA, ep1.id, episodeIndex = 0)
            pb.open(ep1, req1)
            assertNotNull(shadowApp.nextStartedService)

            // Move to background.
            pb.suspend()
            assertNull(shadowApp.nextStoppedService)

            // Auto-advance from onEnded calls prepareSwitch() with null targetCard before resolving ep2.
            pb.prepareSwitch()
            assertNull("In-mode Ximalaya episode switch must keep AudioPlaybackService alive", shadowApp.nextStoppedService)
            assertTrue("Old episode core session closes on prepareSwitch", waitForDelete("xm-ep-1"))

            val ep2 = ximalayaSession(sessionId = "xm-ep-2", title = "第2集 黑暗森林", episodeIndex = 1)
            val req2 = PlayRequest(Mode.XIMALAYA, ep2.id, episodeIndex = 1)
            pb.open(ep2, req2)

            val updated = shadowApp.nextStartedService
            assertNotNull("Opening next episode must update AudioPlaybackService notification", updated)
            assertEquals("第2集 黑暗森林", updated.getStringExtra(AudioPlaybackService.EXTRA_TITLE))
        } finally {
            pb.close()
        }
    }

    @Test
    fun stopFromNotificationReleasesBackgroundAudioAndPausesForegroundAudio() {
        val app = RuntimeEnvironment.getApplication()
        val shadowApp = Shadows.shadowOf(app)
        val pb = PlaybackController(app, scope, { core }, { TvSettings() }, {})
        try {
            val fgSession = ximalayaSession(sessionId = "xm-notif-fg")
            val req = PlayRequest(Mode.XIMALAYA, fgSession.id)
            pb.open(fgSession, req)
            assertNotNull(shadowApp.nextStartedService)

            // Foreground Stop pauses playback & removes notification without breaking on-screen replay.
            pb.stopFromNotification()
            assertNotNull(shadowApp.nextStoppedService)
            assertNotNull("Foreground stop keeps player instance ready for on-screen resume", pb.player)
            assertFalse(pb.player!!.playWhenReady)

            // Background Stop tears down ExoPlayer, closes core session, and stops the service.
            val bgSession = ximalayaSession(sessionId = "xm-notif-bg")
            pb.open(bgSession, req)
            assertNotNull(shadowApp.nextStartedService)
            pb.suspend()
            pb.stopFromNotification()
            assertNotNull(shadowApp.nextStoppedService)
            assertNull("Background stop releases ExoPlayer", pb.player)
            assertTrue("Background stop closes core session", waitForDelete("xm-notif-bg"))
        } finally {
            pb.close()
        }
    }

    @Test
    @Config(sdk = [23, 26, 35])
    fun audioPlaybackServiceBuildsOngoingNotificationAndRoutesMediaActions() {
        var toggled = 0
        var stopped = 0
        val bridge = object : AudioPlaybackService.ControlBridge {
            override fun togglePlayPause() {
                toggled++
            }
            override fun stopFromNotification() {
                stopped++
            }
            override fun skip(step: Int) = Unit
        }
        AudioPlaybackService.attach(bridge)
        try {
            val controller = Robolectric.buildService(AudioPlaybackService::class.java).create()
            val service = controller.get()
            val shadowService = Shadows.shadowOf(service)

            val startIntent = Intent(service, AudioPlaybackService::class.java).apply {
                action = AudioPlaybackService.ACTION_UPDATE
                putExtra(AudioPlaybackService.EXTRA_TITLE, "第5集 面壁者")
                putExtra(AudioPlaybackService.EXTRA_SUBTITLE, "三体全集有声剧")
                putExtra(AudioPlaybackService.EXTRA_IS_PLAYING, true)
            }
            service.onStartCommand(startIntent, 0, 1)

            val notif = shadowService.lastForegroundNotification
            assertNotNull("Service must enter foreground with a notification", notif)
            assertEquals(AudioPlaybackService.NOTIFICATION_ID, shadowService.lastForegroundNotificationId)
            assertTrue("Notification must be ongoing", (notif.flags and Notification.FLAG_ONGOING_EVENT) != 0)
            assertEquals("第5集 面壁者", notif.extras.getString(Notification.EXTRA_TITLE))
            assertEquals("三体全集有声剧", notif.extras.getString(Notification.EXTRA_TEXT))
            assertNotNull("ContentIntent must bring MainActivity to front", notif.contentIntent)
            assertEquals(2, notif.actions.size)
            assertEquals("暂停", notif.actions[0].title.toString())
            assertEquals("停止", notif.actions[1].title.toString())
            val video = service.buildNotification("视频", "作者", isPlaying = true, canSkip = true)
            assertEquals(listOf("上一个", "暂停", "下一个"), video.actions.map { it.title.toString() })

            service.onStartCommand(
                Intent(service, AudioPlaybackService::class.java).setAction(AudioPlaybackService.ACTION_TOGGLE_PLAY_PAUSE),
                0,
                2,
            )
            assertEquals(1, toggled)

            service.onStartCommand(
                Intent(service, AudioPlaybackService::class.java).setAction(AudioPlaybackService.ACTION_STOP),
                0,
                3,
            )
            assertEquals(1, stopped)
            assertTrue("ACTION_STOP must stop the service", shadowService.isStoppedBySelf)
        } finally {
            AudioPlaybackService.detach(bridge)
        }
    }
}
