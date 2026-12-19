package dev.margbug.mydouyin.tv.player

import android.content.ComponentName
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

/**
 * Android crashes the app (ForegroundServiceDidNotStartInTimeException) when a service begun with
 * startForegroundService is stopped before it calls startForeground (#864): a pause, a switch or a
 * return to the app right after the notification started did that.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [26, 34])
class AudioPlaybackServiceStartTest {

    private fun updateIntent() = Intent(RuntimeEnvironment.getApplication(), AudioPlaybackService::class.java)
        .setAction(AudioPlaybackService.ACTION_UPDATE)
        .putExtra(AudioPlaybackService.EXTRA_TITLE, "第1集")

    /** Runs the start the system still holds for the service, as it would. */
    private fun deliverPendingStart(): AudioPlaybackService =
        Robolectric.buildService(AudioPlaybackService::class.java, updateIntent()).create().startCommand(0, 1).get()

    @After
    fun deliverAnyPendingStart() {
        deliverPendingStart()
    }

    private class RecordingContext(base: Context, private val refuseBackgroundStart: Boolean) : ContextWrapper(base) {
        val calls = mutableListOf<String>()

        override fun startService(service: Intent): ComponentName? {
            if (refuseBackgroundStart) throw IllegalStateException("Not allowed to start service: app is in background")
            calls += "startService"
            return service.component
        }

        override fun startForegroundService(service: Intent): ComponentName? {
            calls += "startForegroundService"
            return service.component
        }

        override fun stopService(name: Intent): Boolean {
            calls += "stopService"
            return true
        }
    }

    @Test
    fun stoppingRightAfterAStartNeverLeavesAForegroundStartPending() {
        val context = RecordingContext(RuntimeEnvironment.getApplication(), refuseBackgroundStart = false)

        assertTrue(AudioPlaybackService.startOrUpdate(context, "测试视频", "抖音作者", isPlaying = true, canSkip = true))
        AudioPlaybackService.stop(context)

        assertEquals(listOf("startService", "stopService"), context.calls)
    }

    @Test
    fun aBackgroundStartTheSystemRefusesStillStartsInTheForeground() {
        val context = RecordingContext(RuntimeEnvironment.getApplication(), refuseBackgroundStart = true)

        assertTrue(AudioPlaybackService.startOrUpdate(context, "第1集", "有声书", isPlaying = true))

        assertEquals(listOf("startForegroundService"), context.calls)
    }

    /** #974: a stop right after a background start ran stopService before the service reached startForeground. */
    @Test
    fun aStopUnderABackgroundStartWaitsForTheForegroundThenStops() {
        val context = RecordingContext(RuntimeEnvironment.getApplication(), refuseBackgroundStart = true)

        assertTrue(AudioPlaybackService.startOrUpdate(context, "第1集", "有声书", isPlaying = true))
        AudioPlaybackService.stop(context)
        assertEquals(listOf("startForegroundService"), context.calls)

        val service = shadowOf(deliverPendingStart())
        assertEquals("startForeground comes first", AudioPlaybackService.NOTIFICATION_ID, service.lastForegroundNotificationId)
        assertTrue(service.isForegroundStopped)
        assertTrue(service.isStoppedBySelf)

        // Once that start has run, a stop is a plain stopService again.
        AudioPlaybackService.stop(context)
        assertEquals(listOf("startForegroundService", "stopService"), context.calls)
    }

    @Test
    fun aNewStartCancelsTheStopThatWaitedForTheForeground() {
        val background = RecordingContext(RuntimeEnvironment.getApplication(), refuseBackgroundStart = true)
        assertTrue(AudioPlaybackService.startOrUpdate(background, "第1集", "有声书", isPlaying = true))
        AudioPlaybackService.stop(background)
        assertTrue(AudioPlaybackService.startOrUpdate(background, "第2集", "有声书", isPlaying = true))

        val service = shadowOf(deliverPendingStart())
        assertNotNull(service.lastForegroundNotification)
        assertFalse(service.isStoppedBySelf)
    }
}
