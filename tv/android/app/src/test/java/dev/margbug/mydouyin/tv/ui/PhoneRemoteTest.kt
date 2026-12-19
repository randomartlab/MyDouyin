package dev.margbug.mydouyin.tv.ui

import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.ui.theme.MyDouyinTvTheme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w360dp-h740dp-port-xhdpi")
class PhoneRemoteActionsTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()

    private val lan = "http://192.168.1.8:39279/remote?k=a%2Bb%3D"
    private val local = "http://127.0.0.1:39279/remote?k=a%2Bb%3D"

    private fun show(url: String, isTv: Boolean = false) {
        compose.setContent {
            MyDouyinTvTheme(Color.Cyan) {
                CompositionLocalProvider(LocalIsTv provides isTv) {
                    Column { PhoneRemoteContent(url, null) {} }
                }
            }
        }
    }

    @Test fun touchOpensAndCopiesTheSameLocalUrl() {
        show(lan)
        compose.onNodeWithText("也可以用另一台手机扫码").assertIsDisplayed()
        compose.onNodeWithText("在本机浏览器打开").assertIsDisplayed().performClick()
        val intent = shadowOf(compose.activity).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, intent.action)
        assertEquals(local, intent.dataString)
        compose.onNodeWithText("复制链接").assertIsDisplayed().performClick()
        val clipboard = compose.activity.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        assertEquals(local, clipboard.primaryClip?.getItemAt(0)?.text?.toString())
    }

    @Test fun loopbackOnlyStillWorksOnTouchWithoutOfferingQr() {
        show(local)
        compose.onNodeWithText("在本机浏览器打开").assertIsDisplayed()
        compose.onNodeWithText("也可以用另一台手机扫码").assertDoesNotExist()
        assertEquals(local, localPhoneRemoteUrl(local))
        assertNull(localPhoneRemoteUrl(""))
    }

    @Config(sdk = [35], qualifiers = "w960dp-h540dp-land-television-xhdpi")
    @Test fun tvOnlyOffersScanning() {
        show(lan, isTv = true)
        compose.onNodeWithText("在本机浏览器打开").assertDoesNotExist()
        compose.onNodeWithText("复制链接").assertDoesNotExist()
        compose.onNodeWithText(lan).assertExists()
    }
}

/** #306: a QR code naming loopback sends the phone to itself, so the modal asks for a LAN address instead. */
class PhoneRemoteTest {
    @Test
    fun onlyALanAddressIsReachableFromThePhone() {
        assertTrue(phoneCanReach("http://192.168.1.23:39279/remote?k=abc"))
        assertTrue(phoneCanReach("http://10.0.2.16:39279/remote?k=abc"))
        assertFalse(phoneCanReach("http://127.0.0.1:39279/remote?k=abc"))
        assertFalse(phoneCanReach("http://localhost:39279/remote?k=abc"))
        assertFalse(phoneCanReach(""))
    }

    @Test
    fun dataImageQrExtractsAndNormalizesBase64Payloads() {
        assertEquals(
            "iVBORw0KGgo+/",
            decodeDataImageBase64("data:image/png;base64, iVBORw0KGgo-_ "),
        )
        assertNull(decodeDataImageBase64("https://passport.ximalaya.com/qr"))
        assertNull(decodeDataImageBase64("data:image/png;base64,"))
    }

    @Test
    fun fanqieAccountEntryAppearsAndRoutesNonQrModesToPhoneOrCompanion() {
        val modes = accountSettingsModes()
        assertTrue(Mode.FANQIE in modes)
        assertFalse(Mode.TVBOX in modes)
        assertFalse(modeSupportsQrLogin(Mode.FANQIE))
        assertFalse(modeSupportsQrLogin(Mode.TIKTOK))
        assertFalse(modeSupportsQrLogin(Mode.LIVE))
        assertTrue(modeSupportsQrLogin(Mode.BILI))
        assertTrue(modeSupportsQrLogin(Mode.DOUYIN))
        assertTrue(modeSupportsQrLogin(Mode.XIMALAYA))
    }
}
