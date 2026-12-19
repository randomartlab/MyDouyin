package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.ui.phone.PhoneSettingsScreen
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import org.junit.After
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** #1062: with a dozen calls hanging on the core, 内核桥接状态, 检查更新, a page switch and 重置内核连接 still answer. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
class CoreBridgeSettings1062Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val release = CountDownLatch(1)
    private val vms = mutableListOf<AppViewModel>()

    @Before fun start() {
        core.start()
        core.route = { req, _ ->
            when (val path = req.requestUrl!!.encodedPath) {
                "/api/v1/health" -> PhoneTestCore.json("""{"ok":true,"version":"0.4.4"}""")
                "/api/v1/update" -> PhoneTestCore.json("""{"current":"0.4.4","latest":"0.4.4"}""")
                else -> {
                    if (path == "/api/v1/modes/tiktok/channels" || path.startsWith("/api/v1/image")) release.await(30, TimeUnit.SECONDS)
                    null
                }
            }
        }
    }

    @After fun stop() {
        release.countDown()
        compose.runOnIdle { vms.forEach { it.playback.close() } }
        core.stop()
    }

    private fun hung() = core.paths().count { it == "/api/v1/modes/tiktok/channels" }

    @Test fun bridgeStatusUpdateCheckPageSwitchAndResetAnswerWhileCallsHang() {
        val vm = core.readyVm(Mode.DOUYIN).also { vms += it }
        val c = checkNotNull(vm.client)
        val io = CoroutineScope(Dispatchers.IO)
        repeat(12) { io.launch { runCatching { c.channels(Mode.TIKTOK) } } }
        // All twelve reach the core: none waits behind the others in the app.
        core.await { hung() == 12 }

        compose.setContent { PhoneSettingsScreen(vm) }
        compose.onNode(hasScrollToIndexAction()).performScrollToNode(hasText("内核桥接状态"))
        core.await { compose.onAllNodes(hasText("正常")).fetchSemanticsNodes().isNotEmpty() }

        compose.onNodeWithText("检查更新").performClick()
        core.await { vm.update is UpdateUi.Latest }

        compose.runOnIdle { vm.selectMode(Mode.BILI) }
        core.await { "/api/v1/modes/bili/channels" in core.paths() && vm.channels !is Load.Loading }

        compose.onNode(hasScrollToIndexAction()).performScrollToNode(hasText("重置内核连接"))
        compose.onNodeWithText("重置内核连接").performClick()
        core.await { vm.toast?.message == "内核连接已重置并恢复正常" }
        assertTrue("the hung calls are still the core's to finish", hung() == 12)
    }
}
