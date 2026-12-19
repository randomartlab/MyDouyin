package dev.margbug.mydouyin.tv.ui

import android.content.pm.PackageManager
import android.view.KeyEvent
import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.assertIsNotFocused
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performKeyInput
import androidx.compose.ui.test.pressKey
import androidx.compose.ui.unit.dp
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.MainActivity
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.ui.theme.MyDouyinTvTheme
import dev.margbug.mydouyin.tv.ui.theme.TvColors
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

/** Behavioral focus-frame and D-pad promotion tests for #489. */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [26, 35], qualifiers = "w960dp-h540dp-land-xhdpi")
class TvFocusVisibilityTest {

    @get:Rule
    val composeRule = createAndroidComposeRule<ComponentActivity>()

    @Test
    fun nonTvFallbackSurfaceDrawsFocusBorderAndFiresOnFocusUnderDpad() {
        val firstRequester = FocusRequester()
        val focusedEvents = mutableListOf<String>()
        var clickedPill = false

        composeRule.setContent {
            MyDouyinTvTheme(accentOf(Mode.TVBOX, null)) {
                CompositionLocalProvider(LocalIsTv provides false) {
                    Column(
                        modifier = Modifier.padding(16.dp),
                        verticalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        TvSurface(
                            onClick = {},
                            modifier = Modifier.focusRequester(firstRequester),
                            onFocus = { if (it) focusedEvents += "surface" },
                        ) {
                            Text("第一项", color = TvColors.text, modifier = Modifier.padding(12.dp))
                        }
                        PillButton(
                            text = "确认按钮",
                            onClick = { clickedPill = true },
                            onFocus = { if (it) focusedEvents += "pill" },
                        )
                    }
                }
            }
        }

        // Before focus, neither item has the focus border modifier.
        assertFalse(hasBorderModifier("第一项"))
        assertFalse(hasBorderModifier("确认按钮"))

        composeRule.runOnIdle { firstRequester.requestFocus() }
        composeRule.waitForIdle()

        composeRule.onNodeWithText("第一项").assertIsFocused()
        assertTrue("focused TvSurface must draw focus border even when LocalIsTv=false", hasBorderModifier("第一项"))
        assertFalse(hasBorderModifier("确认按钮"))

        // Move focus down with D-pad to the PillButton and press OK.
        composeRule.onNodeWithText("第一项").performKeyInput { pressKey(Key.DirectionDown) }
        composeRule.waitForIdle()

        composeRule.onNodeWithText("第一项").assertIsNotFocused()
        composeRule.onNodeWithText("确认按钮").assertIsFocused()
        assertFalse("unfocused TvSurface must drop focus border", hasBorderModifier("第一项"))
        assertTrue("focused PillButton must draw focus border even when LocalIsTv=false", hasBorderModifier("确认按钮"))

        composeRule.onNodeWithText("确认按钮").performKeyInput { pressKey(Key.DirectionCenter) }
        composeRule.waitForIdle()

        assertEquals(listOf("surface", "pill"), focusedEvents)
        assertTrue("D-pad center must activate focused PillButton", clickedPill)
    }

    @Test
    fun tvModePillButtonMovesFocusAndActivatesWithDpad() {
        val firstRequester = FocusRequester()
        var active = "none"
        var clicked = ""

        composeRule.setContent {
            MyDouyinTvTheme(accentOf(Mode.DOUYIN, null)) {
                CompositionLocalProvider(LocalIsTv provides true) {
                    Column(
                        modifier = Modifier.padding(16.dp),
                        verticalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        PillButton(
                            text = "选项一",
                            onClick = { clicked = "one" },
                            modifier = Modifier.focusRequester(firstRequester),
                            selected = true,
                            onFocus = { if (it) active = "one" },
                        )
                        PillButton(
                            text = "选项二",
                            onClick = { clicked = "two" },
                            onFocus = { if (it) active = "two" },
                        )
                    }
                }
            }
        }

        composeRule.runOnIdle { firstRequester.requestFocus() }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("选项一").assertIsFocused()
        assertEquals("one", active)

        composeRule.onNodeWithText("选项一").performKeyInput { pressKey(Key.DirectionDown) }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("选项二").assertIsFocused()
        assertEquals("two", active)

        composeRule.onNodeWithText("选项二").performKeyInput { pressKey(Key.DirectionCenter) }
        composeRule.waitForIdle()
        assertEquals("two", clicked)
    }

    @Test
    fun mainActivityPromotesAospBoxWithTouchscreenOnFirstDpadKey() {
        val app = RuntimeEnvironment.getApplication()
        if (app.applicationInfo.nativeLibraryDir == null) {
            app.applicationInfo.nativeLibraryDir = app.cacheDir.absolutePath
        }
        val pm = Shadows.shadowOf(app.packageManager)
        pm.setSystemFeature(PackageManager.FEATURE_TOUCHSCREEN, true)
        pm.setSystemFeature(PackageManager.FEATURE_LEANBACK, false)
        @Suppress("DEPRECATION")
        pm.setSystemFeature(PackageManager.FEATURE_TELEVISION, false)

        val controller = Robolectric.buildActivity(MainActivity::class.java).create()
        val activity = controller.get()
        try {
            val isTvField = MainActivity::class.java.getDeclaredField("detectedTv\$delegate").apply {
                isAccessible = true
            }
            @Suppress("UNCHECKED_CAST")
            fun readIsTv(): Boolean = (isTvField.get(activity) as androidx.compose.runtime.State<Boolean>).value

            assertFalse("AOSP box claiming touchscreen starts with isTv=false on non-api22 build", readIsTv())

            // Non-remote key (volume) must not falsely promote touch devices.
            activity.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_VOLUME_UP))
            assertFalse(readIsTv())

            // First D-pad press promotes the activity into full TV mode.
            activity.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DPAD_DOWN))
            assertTrue("D-pad key must promote undetected AOSP box to TV mode", readIsTv())
        } finally {
            controller.destroy()
        }
    }

    private fun hasBorderModifier(label: String): Boolean {
        val node = composeRule.onNodeWithText(label).fetchSemanticsNode()
        return node.layoutInfo.getModifierInfo().any { info ->
            info.modifier.toString().contains("Border", ignoreCase = true)
        }
    }
}
