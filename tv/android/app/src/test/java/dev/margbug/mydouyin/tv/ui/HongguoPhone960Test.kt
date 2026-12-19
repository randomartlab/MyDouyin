package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.getBoundsInRoot
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.semantics.SemanticsActions
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.QualityOption
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.ui.phone.PhoneSettingsScreen
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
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

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class HongguoPhone960Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()
    private val drama = MediaCard(Mode.HONGGUO, "1001", "短剧甲", isVertical = true, totalEpisodes = 2)

    @Before fun start() {
        core.start()
        core.route = { req, body ->
            val url = req.requestUrl!!
            when (url.encodedPath) {
                "/api/v1/modes/hongguo/channels" -> PhoneTestCore.json("""{"channels":[
                    {"id":"recommend","title":"刷剧","kind":"short_feed"},{"id":"discover","title":"推荐","kind":"grid"},
                    {"id":"rank","title":"榜单","kind":"grid"},{"id":"track","title":"追剧","kind":"mine"}]}""")
                "/api/v1/modes/hongguo/feed" -> {
                    val cards = if (url.queryParameter("channel") == "rank") listOf(
                        drama.copy(score = "88万热度", extra = buildJsonObject { put("rating", "9.2") }),
                        drama.copy(id = "1002", score = "77万热度", extra = buildJsonObject { put("rating", "0") }),
                    ) else listOf(drama)
                    PhoneTestCore.json(CoreJson.encodeToString(FeedPage(items = cards)))
                }
                "/api/v1/play" -> {
                    val r = CoreJson.decodeFromString<PlayRequest>(body)
                    val session = PlaySession(
                        sessionId = "s-${r.episodeIndex}-${r.quality}", source = r.source, id = r.id, title = drama.title,
                        streamUrl = core.server.url("/video.mp4").toString(), isVertical = true,
                        episodes = List(2) { Episode(index = it, id = "ep$it", title = "第${it + 1}集") },
                        currentEpisodeIndex = r.episodeIndex,
                        qualities = listOf("720p", "1080p").map { QualityOption(it, it, it == r.quality.ifEmpty { "720p" }) },
                    )
                    PhoneTestCore.json(CoreJson.encodeToString(session))
                }
                "/api/v1/settings" -> if (req.method == "PUT") PhoneTestCore.json(body) else null
                "/video.mp4" -> PhoneTestCore.json("", 404)
                else -> null
            }
        }
    }

    @After fun stop() {
        compose.runOnIdle { vms.forEach { it.playback.close() } }
        core.stop()
    }

    private fun ready(mode: Mode) = core.readyVm(mode).also { vms += it }

    private fun openFeed(): AppViewModel {
        val vm = ready(Mode.HONGGUO)
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        core.await { vm.playback.session?.id == drama.id }
        return vm
    }

    @Test fun swipeKeepsTheDockBelowControlsAndOpensSettings() {
        val vm = openFeed()
        for (tab in listOf("发现", "搜索", "片库", "设置")) compose.onNodeWithText(tab).assertIsDisplayed()
        assertTrue(compose.onNodeWithText("详情 ›").getBoundsInRoot().bottom < compose.onNodeWithText("设置").getBoundsInRoot().top)
        compose.onNodeWithText("设置").performClick()
        core.await { vm.page == Page.SETTINGS }
    }

    @Test fun allFourSettingsSurviveRecreationAndModeSwitch() {
        val vm = ready(Mode.DOUYIN)
        compose.setContent { PhoneSettingsScreen(vm) }
        for ((label, channel) in listOf("榜单" to "rank", "最近观看" to "track", "推荐" to "discover", "刷剧" to "recommend")) {
            compose.onNode(hasScrollToIndexAction()).performScrollToNode(hasText("红果默认进入页"))
            compose.onNodeWithText("红果默认进入页").performSemanticsAction(SemanticsActions.OnClick)
            compose.onNodeWithText(label, useUnmergedTree = true).performClick()
            core.await { vm.hongguoStart.label == label }
            val restored = ready(Mode.HONGGUO)
            core.await { restored.channelId == channel }
            compose.runOnIdle { vm.selectMode(Mode.HONGGUO) }
            core.await { vm.channelId == channel }
            if (channel == "track") {
                for (model in listOf(restored, vm)) assertEquals("recent", model.feeds["hongguo/track"]?.filter?.get("track"))
            }
            compose.runOnIdle { vm.selectMode(Mode.DOUYIN) }
        }
    }

    @Test fun bingeAutoplayCanBeStoppedAndResumed() {
        val vm = openFeed()
        compose.onNodeWithText("选集 · 全2集").performClick()
        core.await { vm.remote is RemoteState.ShortFeed }
        for (enabled in listOf(false, true)) {
            compose.onNodeWithText("播放设置").performClick()
            compose.onNodeWithText("自动连播下一集").performClick()
            core.await { vm.settings.autoplayNext == enabled }
            compose.runOnIdle { vm.onPlaybackEnded() }
            if (enabled) core.await { vm.playback.session?.currentEpisodeIndex == 1 }
            else compose.onNodeWithText("第 1 / 2 集").assertIsDisplayed()
        }
    }

    @Test fun speedQualityAndCurrentDramaDetailAreReachable() {
        val vm = openFeed()
        compose.onNodeWithText("播放设置").performClick()
        compose.onNodeWithText("1.5×").performClick()
        core.await { vm.playback.speed == 1.5f }
        compose.onNodeWithText("选集 · 全2集").performClick()
        core.await { vm.remote is RemoteState.ShortFeed }
        compose.onNodeWithText("播放设置").performClick()
        compose.onNodeWithText("1080p").performClick()
        core.await { vm.playback.session?.qualities?.any { it.id == "1080p" && it.active } == true }
        compose.onNodeWithText("详情 ›").performClick()
        core.await { vm.remote == RemoteState.DetailSheet && vm.detail?.card?.id == drama.id }
    }

    @Test fun rankShowsHeatWithRatingAndOmitsZeroOnPostersAndRows() {
        val vm = openFeed()
        compose.onNodeWithText("榜单").performClick()
        core.await { vm.feeds["hongguo/rank"]?.load is Load.Ready }
        compose.onNodeWithText("88万热度").assertIsDisplayed()
        compose.onNodeWithText("★ 9.2 分").assertIsDisplayed()
        compose.onNodeWithText("77万热度").assertIsDisplayed()
        compose.onNodeWithText("0 分", substring = true).assertDoesNotExist()
        compose.onNodeWithText("列表视图").performClick()
        compose.onNodeWithText("88万热度 · 9.2 分").assertIsDisplayed()
        compose.onNodeWithText("77万热度").assertIsDisplayed()
    }
}
