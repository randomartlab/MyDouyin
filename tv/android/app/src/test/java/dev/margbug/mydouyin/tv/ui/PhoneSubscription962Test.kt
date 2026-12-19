package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.getBoundsInRoot
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextInput
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.ErrorBody
import dev.margbug.mydouyin.tv.core.ErrorDetail
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.ui.phone.AddSourceSheet
import kotlinx.serialization.encodeToString
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w640dp-h320dp-land-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class PhoneSubscription962Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private lateinit var vm: AppViewModel
    private val longError = "连接订阅站点超时。" + "请检查网络或代理设置后重试。\n".repeat(30)
    private val legacy = "Get https://mirror.example/private?token=fixture: x509: certificate is valid for another host"
    private val path = "/api/v1/tvbox/sources"

    @Before fun open() {
        core.start()
        core.route = { request, _ ->
            if (request.method == "POST" && request.requestUrl?.encodedPath == path) {
                val msg = if (attempts() == 1) longError else legacy
                PhoneTestCore.json(CoreJson.encodeToString(ErrorBody(ErrorDetail(code = "upstream", message = msg))), 502)
            } else null
        }
        vm = core.readyVm(Mode.TVBOX)
        compose.setContent { AddSourceSheet(vm) {} }
    }

    private fun attempts() = core.requests.count { (r, _) -> r.method == "POST" && r.requestUrl?.encodedPath == path }

    @After fun stop() {
        compose.runOnIdle { vm.playback.close() }
        core.stop()
    }

    @Test fun longFailureScrollsWithTheFormAndCanRetryWithoutLeakingLegacyUrls() {
        compose.onNodeWithText("TVBox 订阅").performClick()
        val url = compose.onAllNodes(hasSetTextAction())[1]
        url.performScrollTo().performTextInput("https://mirror.example/list.json")
        val add = compose.onNodeWithText("添加")
        val back = compose.onNodeWithText("返回")
        add.performClick()
        core.await { compose.onAllNodes(hasText(longError)).fetchSemanticsNodes().isNotEmpty() }
        compose.onNodeWithText(longError).assertIsDisplayed()
        val before = add.assertIsDisplayed().getBoundsInRoot()
        back.assertIsDisplayed()
        url.performScrollTo().assertIsDisplayed()
        assertEquals(before, add.getBoundsInRoot())
        add.performClick()
        core.await { compose.onAllNodes(hasText("HTTPS 证书异常", substring = true)).fetchSemanticsNodes().isNotEmpty() }
        assertEquals(2, attempts())
        compose.onNodeWithText("fixture", substring = true).assertDoesNotExist()
        compose.onNodeWithText("x509:", substring = true).assertDoesNotExist()
        back.assertIsDisplayed().performClick()
        compose.onNodeWithText("TVBox 订阅").assertIsDisplayed()
    }
}
