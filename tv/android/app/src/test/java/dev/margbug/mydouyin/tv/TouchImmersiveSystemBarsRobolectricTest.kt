package dev.margbug.mydouyin.tv

import android.content.pm.ActivityInfo
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.view.InputDevice
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.View
import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.core.view.WindowCompat
import androidx.lifecycle.lifecycleScope
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.TvSettings
import dev.margbug.mydouyin.tv.player.PlaybackController
import dev.margbug.mydouyin.tv.player.TOUCH_STATUS_BAR_SCRIM_TAG
import dev.margbug.mydouyin.tv.player.TouchPlayerHeader
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.remote.ShortPhase
import dev.margbug.mydouyin.tv.remote.UiIntent
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.TouchScreenOrientation
import dev.margbug.mydouyin.tv.ui.theme.MyDouyinTvTheme
import dev.margbug.mydouyin.tv.ui.theme.accentOf
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows
import org.robolectric.annotation.Config

/** Robolectric window-insets & header tests for landscape immersive playback (#568). */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [26], qualifiers = "w412dp-h915dp-port-xhdpi")
@Suppress("DEPRECATION")
class TouchImmersiveSystemBarsRobolectricTest {

    @get:Rule
    val composeRule = createAndroidComposeRule<ComponentActivity>()

    @Test
    fun applyTouchSystemBarsHidesAndRestoresStatusAndNavigationBars() {
        val window = composeRule.activity.window
        val decorView = window.decorView
        val controller = WindowCompat.getInsetsController(window, decorView)

        composeRule.runOnIdle {
            applyTouchSystemBars(controller, hideSystemBars = true, systemBarsDark = true)
        }
        val hiddenFlags = decorView.systemUiVisibility
        assertTrue(
            "status bar must be hidden",
            (hiddenFlags and View.SYSTEM_UI_FLAG_FULLSCREEN) != 0,
        )
        assertTrue(
            "navigation bar must be hidden",
            (hiddenFlags and View.SYSTEM_UI_FLAG_HIDE_NAVIGATION) != 0,
        )
        assertTrue(
            "immersive sticky behavior must be set for transient swipe reveal",
            (hiddenFlags and View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY) != 0,
        )
        assertFalse(controller.isAppearanceLightStatusBars)
        assertFalse(controller.isAppearanceLightNavigationBars)

        composeRule.runOnIdle {
            applyTouchSystemBars(controller, hideSystemBars = false, systemBarsDark = false)
        }
        val restoredFlags = decorView.systemUiVisibility
        assertEquals(0, restoredFlags and View.SYSTEM_UI_FLAG_FULLSCREEN)
        assertEquals(0, restoredFlags and View.SYSTEM_UI_FLAG_HIDE_NAVIGATION)
        assertTrue(controller.isAppearanceLightStatusBars)
        assertTrue(controller.isAppearanceLightNavigationBars)
    }

    @Test
    fun mainActivityHidesBarsInLandscapePlaybackReappliesOnFocusAndRestoresOnExitOrPortrait() {
        val controller = Robolectric.buildActivity(MainActivity::class.java).setup()
        val activity = controller.get()
        val vm = MainActivity::class.java.getDeclaredMethod("getVm").apply { isAccessible = true }.invoke(activity) as AppViewModel
        val decorView = activity.window.decorView

        fun isSystemBarsHidden(): Boolean {
            val flags = decorView.systemUiVisibility
            return (flags and View.SYSTEM_UI_FLAG_FULLSCREEN) != 0 &&
                (flags and View.SYSTEM_UI_FLAG_HIDE_NAVIGATION) != 0
        }

        fun rotateTo(orientation: Int) {
            composeRule.runOnIdle {
                val updated = Configuration(activity.resources.configuration).apply {
                    this.orientation = orientation
                }
                activity.resources.updateConfiguration(updated, activity.resources.displayMetrics)
                decorView.dispatchConfigurationChanged(updated)
                activity.onConfigurationChanged(updated)
            }
            composeRule.waitForIdle()
        }

        // Startup in portrait browse: bars visible.
        composeRule.waitForIdle()
        assertFalse("portrait browse keeps system bars visible", isSystemBarsHidden())

        // Rotate to landscape while still browsing: bars remain visible.
        rotateTo(Configuration.ORIENTATION_LANDSCAPE)
        assertFalse("landscape browse keeps system bars visible", isSystemBarsHidden())

        // Enter Bilibili video in portrait: bars stay visible.
        rotateTo(Configuration.ORIENTATION_PORTRAIT)
        composeRule.runOnIdle { vm.intent(UiIntent.PlayLong(live = false)) }
        composeRule.waitForIdle()
        assertFalse("portrait video keeps system bars visible", isSystemBarsHidden())

        // Rotate to landscape during Bilibili video: status & nav bars hide.
        rotateTo(Configuration.ORIENTATION_LANDSCAPE)
        assertTrue("landscape video hides system bars", isSystemBarsHidden())
        assertTrue(
            "transient bars by swipe enabled",
            (decorView.systemUiVisibility and View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY) != 0,
        )

        // Simulate a system dialog / notification shade clearing flags, then focus returning.
        composeRule.runOnIdle {
            decorView.systemUiVisibility = decorView.systemUiVisibility and
                View.SYSTEM_UI_FLAG_FULLSCREEN.inv() and
                View.SYSTEM_UI_FLAG_HIDE_NAVIGATION.inv()
            assertFalse(isSystemBarsHidden())
            activity.onWindowFocusChanged(true)
        }
        assertTrue("window focus return re-hides system bars in landscape playback", isSystemBarsHidden())

        // Close player while still in landscape: LaunchedEffect restores system bars immediately.
        composeRule.runOnIdle { vm.intent(UiIntent.ClosePlayer) }
        composeRule.waitForIdle()
        assertFalse("closing player in landscape restores system bars", isSystemBarsHidden())

        // Enter Bilibili live directly in landscape: LaunchedEffect hides system bars immediately.
        composeRule.runOnIdle { vm.intent(UiIntent.PlayLong(live = true)) }
        composeRule.waitForIdle()
        assertTrue("landscape live playback hides system bars", isSystemBarsHidden())

        // Rotate back to portrait while playing live: bars immediately restore.
        rotateTo(Configuration.ORIENTATION_PORTRAIT)
        assertFalse("rotating live playback to portrait restores system bars", isSystemBarsHidden())

        // Short feed in landscape also hides bars and restores on close.
        composeRule.runOnIdle { vm.intent(UiIntent.PlayShort) }
        rotateTo(Configuration.ORIENTATION_LANDSCAPE)
        assertTrue("landscape short feed hides system bars", isSystemBarsHidden())

        composeRule.runOnIdle { vm.intent(UiIntent.ClosePlayer) }
        composeRule.waitForIdle()
        assertFalse("closing short feed in landscape restores system bars", isSystemBarsHidden())

        controller.pause().stop().destroy()
    }

    private fun MainActivity.pressScreen(source: Int) {
        for (action in listOf(MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP)) {
            val event = MotionEvent.obtain(0, 1, action, 50f, 50f, 0)
            event.source = source
            dispatchTouchEvent(event)
            event.recycle()
        }
    }

    @Test
    @Config(qualifiers = "sw800dp-w1280dp-h800dp-land-xhdpi")
    fun tabletDpadDockReturnsToTouchPlaybackOnFingerButNotMouse() {
        val pm = Shadows.shadowOf(RuntimeEnvironment.getApplication().packageManager)
        pm.setSystemFeature(PackageManager.FEATURE_TOUCHSCREEN, true)
        val controller = Robolectric.buildActivity(MainActivity::class.java).setup()
        val activity = controller.get()
        val vm = MainActivity::class.java.getDeclaredMethod("getVm").apply { isAccessible = true }.invoke(activity) as AppViewModel
        composeRule.runOnIdle { vm.chooseTouchOrientation(TouchScreenOrientation.PORTRAIT) }
        composeRule.runOnIdle {
            assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, activity.requestedOrientation)
            vm.intent(UiIntent.PlayShort)
            activity.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DPAD_LEFT))
            activity.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_UP, KeyEvent.KEYCODE_DPAD_LEFT))
        }
        composeRule.runOnIdle {
            activity.pressScreen(InputDevice.SOURCE_MOUSE)
            assertEquals(ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE, activity.requestedOrientation)
            assertEquals(ShortPhase.ACTION_DOCK, (vm.remote as RemoteState.ShortFeed).phase)
            activity.window.decorView.systemUiVisibility = 0
            activity.pressScreen(InputDevice.SOURCE_TOUCHSCREEN)
            assertEquals(ShortPhase.FEED_PLAYING, (vm.remote as RemoteState.ShortFeed).phase)
            assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, activity.requestedOrientation)
            assertTrue(activity.window.decorView.systemUiVisibility and View.SYSTEM_UI_FLAG_HIDE_NAVIGATION != 0)
        }
        controller.pause().stop().destroy()
    }

    @Test
    fun leanbackTabletReturnsToTouchAndStillAcceptsRemoteKeys() {
        val pm = Shadows.shadowOf(RuntimeEnvironment.getApplication().packageManager)
        pm.setSystemFeature(PackageManager.FEATURE_TOUCHSCREEN, true)
        pm.setSystemFeature(PackageManager.FEATURE_LEANBACK, true)
        val controller = Robolectric.buildActivity(MainActivity::class.java).setup()
        val activity = controller.get()
        val vm = MainActivity::class.java.getDeclaredMethod("getVm").apply { isAccessible = true }.invoke(activity) as AppViewModel
        try {
            composeRule.runOnIdle {
                vm.chooseTouchOrientation(TouchScreenOrientation.PORTRAIT)
                vm.intent(UiIntent.PlayShort)
            }
            composeRule.runOnIdle {
                assertEquals(ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE, activity.requestedOrientation)
                activity.pressScreen(InputDevice.SOURCE_TOUCHSCREEN)
                assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, activity.requestedOrientation)
            }
            composeRule.runOnIdle {
                activity.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DPAD_LEFT))
                activity.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_UP, KeyEvent.KEYCODE_DPAD_LEFT))
            }
            composeRule.runOnIdle {
                assertEquals(ShortPhase.ACTION_DOCK, (vm.remote as RemoteState.ShortFeed).phase)
                assertEquals(ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE, activity.requestedOrientation)
                activity.pressScreen(InputDevice.SOURCE_TOUCHSCREEN)
                assertEquals(ShortPhase.FEED_PLAYING, (vm.remote as RemoteState.ShortFeed).phase)
            }
        } finally {
            controller.pause().stop().destroy()
        }
    }

    @Test
    fun mainActivityLeavesTvModeSystemBarsUntouched() {
        val pm = Shadows.shadowOf(RuntimeEnvironment.getApplication().packageManager)
        pm.setSystemFeature(PackageManager.FEATURE_TOUCHSCREEN, false)
        pm.setSystemFeature(PackageManager.FEATURE_LEANBACK, true)
        val controller = Robolectric.buildActivity(MainActivity::class.java).setup()
        val activity = controller.get()
        val vm = MainActivity::class.java.getDeclaredMethod("getVm").apply { isAccessible = true }.invoke(activity) as AppViewModel
        val decorView = activity.window.decorView

        composeRule.waitForIdle()
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE, activity.requestedOrientation)
        val initialFlags = decorView.systemUiVisibility

        composeRule.runOnIdle { vm.intent(UiIntent.PlayLong(live = false)) }
        composeRule.waitForIdle()
        composeRule.runOnIdle { activity.pressScreen(InputDevice.SOURCE_TOUCHSCREEN) }
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE, activity.requestedOrientation)
        assertEquals("TV playback must not modify touch system UI flags", initialFlags, decorView.systemUiVisibility)

        composeRule.runOnIdle { vm.intent(UiIntent.ClosePlayer) }
        composeRule.waitForIdle()
        assertEquals("exiting TV playback must not modify touch system UI flags", initialFlags, decorView.systemUiVisibility)

        controller.pause().stop().destroy()
    }

    @Test
    fun touchPlayerHeaderOmitsHiddenStatusBarScrimInLandscapeAndKeepsItInPortrait() {
        var orientation by mutableStateOf(Configuration.ORIENTATION_PORTRAIT)
        var visible by mutableStateOf(false)
        val activity = composeRule.activity
        val pb = PlaybackController(activity, activity.lifecycleScope, { null }, { TvSettings() }, {})

        composeRule.setContent {
            val config = Configuration(LocalConfiguration.current).apply {
                this.orientation = orientation
            }
            CompositionLocalProvider(LocalConfiguration provides config) {
                MyDouyinTvTheme(accentOf(Mode.BILI, null), darkTheme = true) {
                    Box(Modifier.fillMaxSize()) {
                        TouchPlayerHeader(
                            pb = pb,
                            title = "哔哩哔哩测试视频",
                            visible = visible,
                            modifier = Modifier.align(Alignment.TopCenter),
                            onBack = {},
                        )
                    }
                }
            }
        }

        // Portrait + controls hidden: status-bar legibility scrim exists.
        composeRule.waitForIdle()
        composeRule.onNodeWithTag(TOUCH_STATUS_BAR_SCRIM_TAG).assertExists()

        // Landscape + controls hidden: status bar is hidden so scrim is omitted.
        composeRule.runOnIdle { orientation = Configuration.ORIENTATION_LANDSCAPE }
        composeRule.waitForIdle()
        composeRule.onNodeWithTag(TOUCH_STATUS_BAR_SCRIM_TAG).assertDoesNotExist()

        // Landscape + controls visible: header renders back button, title, and portrait toggle.
        composeRule.runOnIdle { visible = true }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("‹ 返回").assertIsDisplayed()
        composeRule.onNodeWithText("哔哩哔哩测试视频").assertIsDisplayed()
        composeRule.onNodeWithText("竖屏").assertIsDisplayed()

        // Portrait + controls visible: toggle switches back to landscape label.
        composeRule.runOnIdle { orientation = Configuration.ORIENTATION_PORTRAIT }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("横屏").assertIsDisplayed()
    }
}
