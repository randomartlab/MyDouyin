package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.input.InputMode
import androidx.compose.ui.input.InputModeManager
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.platform.LocalInputModeManager
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isFocused
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performKeyInput
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.pressKey
import android.content.pm.PackageManager
import dev.margbug.mydouyin.tv.core.Mode
import org.robolectric.Shadows
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** #1029: a TV switched to 触屏模式 by mistake gets back to TV 遥控模式 with its remote. */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w960dp-h540dp-land-television-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class InterfaceModeRemote1029Test {
    @get:Rule
    val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private lateinit var vm: AppViewModel

    @Before fun setUp() {
        Shadows.shadowOf(compose.activity.application.packageManager).setSystemFeature(PackageManager.FEATURE_LEANBACK, true)
        core.start()
        vm = core.readyVm(Mode.TVBOX)
    }

    @After fun tearDown() {
        compose.runOnIdle { vm.playback.close() }
        core.stop()
    }

    private fun press(key: Key) {
        compose.onRoot().performKeyInput { pressKey(key) }
        compose.waitForIdle()
    }

    private fun focused(): SemanticsNodeInteraction = compose.onNode(isFocused())

    @Test fun aTvToldItIsInTouchModeSaysHowTheRemoteTurnsItBack() {
        compose.runOnIdle { vm.chooseInterfaceMode(InterfaceMode.TOUCH) }
        assertTrue(vm.toast?.message.orEmpty().contains("遥控器"))
        assertTrue(vm.toast?.message.orEmpty().contains("TV 遥控模式"))
    }

    @Test fun theRemoteMovesInsideTheInterfaceModePickerAndPicksTvAgain() {
        compose.runOnIdle { vm.chooseInterfaceMode(InterfaceMode.TOUCH) }
        var inputMode: InputModeManager? = null
        compose.setContent {
            inputMode = LocalInputModeManager.current
            CompositionLocalProvider(LocalIsTv provides vm.interfaceMode.isTv(detected = true)) { AppRoot(vm) }
        }
        compose.runOnIdle { vm.showPage(Page.SETTINGS) }
        compose.onNode(hasScrollToIndexAction()).performScrollToNode(hasText("界面模式"))
        // The remote is on the 界面模式 row and presses OK. A remote puts Compose in key input, where rows take focus.
        compose.runOnIdle { inputMode!!.requestInputMode(InputMode.Keyboard) }
        compose.onNode(hasText("界面模式") and hasClickAction()).performSemanticsAction(SemanticsActions.RequestFocus)
        focused().assert(hasText("界面模式"))
        press(Key.DirectionCenter)

        // Focus starts on the current mode, in the sheet, not on the list under it.
        focused().assert(hasText(InterfaceMode.TOUCH.hint))
        press(Key.DirectionDown)
        focused().assert(hasText(InterfaceMode.TV.hint))
        // At the sheet's last option the remote stays in the sheet.
        press(Key.DirectionDown)
        focused().assert(hasText(InterfaceMode.TV.hint))
        repeat(3) { press(Key.DirectionUp) }
        focused().assert(hasText(InterfaceMode.AUTO.hint))
        repeat(2) { press(Key.DirectionDown) }
        press(Key.DirectionCenter)
        core.await { vm.interfaceMode == InterfaceMode.TV }
        assertEquals(InterfaceMode.TV, vm.interfaceMode)
    }
}
