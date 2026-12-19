package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.platform.ViewRootForTest
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.core.view.drawToBitmap
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayActions
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.ui.theme.AppThemeMode
import kotlinx.serialization.encodeToString
import org.junit.After
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * #1022: with the app in the light theme, the text drawn on the black short-video stage (author,
 * 展开, the clock and the rail's counts) stays bright instead of taking the light theme's dark ink,
 * and the comment sheet over the video is solid enough for the light ink to read.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class ShortStageLightTheme1022Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()

    private val caption = "十年！我等了十年！！雪中悍刀行终于开播了。#雪中悍刀行动画 #深度解析雪中动画 #国漫 #经典 #动画推荐 #热门 #好看"
    private val counts = PlayActions(
        canLike = true, canCollect = true, canFollow = true,
        likeCount = 327, commentCount = 564, favoriteCount = 1961, shareCount = 5881,
    )
    private val clip = MediaCard(Mode.DOUYIN, "d1", caption, author = "夺命先生", isVertical = true, durationSec = 209)
    private val drama = MediaCard(Mode.HONGGUO, "h1", caption, author = "红果剧场", isVertical = true, totalEpisodes = 2, durationSec = 209)

    @Before fun start() {
        core.start()
        core.route = { req, body ->
            val url = req.requestUrl!!
            when (url.encodedPath) {
                "/api/v1/modes/douyin/channels" -> PhoneTestCore.json("""{"channels":[{"id":"recommend","title":"推荐","kind":"short_feed"}]}""")
                "/api/v1/modes/hongguo/channels" -> PhoneTestCore.json("""{"channels":[{"id":"recommend","title":"刷剧","kind":"short_feed"}]}""")
                "/api/v1/modes/douyin/feed" -> PhoneTestCore.json(CoreJson.encodeToString(FeedPage(items = listOf(clip))))
                "/api/v1/modes/hongguo/feed" -> PhoneTestCore.json(CoreJson.encodeToString(FeedPage(items = listOf(drama))))
                "/api/v1/play" -> {
                    val r = CoreJson.decodeFromString<PlayRequest>(body)
                    val card = if (r.source == Mode.HONGGUO) drama else clip
                    val session = PlaySession(
                        sessionId = "s-${r.id}", source = r.source, id = r.id, title = card.title, author = card.author,
                        streamUrl = core.server.url("/video.mp4").toString(), isVertical = true, durationSec = 209,
                        episodes = if (r.source == Mode.HONGGUO) List(2) { Episode(index = it, id = "ep$it", title = "第${it + 1}集") } else emptyList(),
                        actions = counts,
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

    private fun openLight(mode: Mode, card: MediaCard): AppViewModel {
        val vm = core.readyVm(mode).also { vms += it }
        compose.runOnIdle {
            vm.chooseThemeMode(AppThemeMode.LIGHT)
            vm.updateSettings { it.copy(danmakuEnabled = false) }
        }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        core.await { vm.playback.session?.id == card.id }
        compose.waitForIdle()
        return vm
    }

    @Test fun douyinStageTextStaysWhiteInTheLightTheme() {
        openLight(Mode.DOUYIN, clip)
        for (text in listOf("@夺命先生", "展开 ⌄", "00:00 / 03:29", "564", "1961", "5881")) assertBright(text)
    }

    @Test fun hongguoStageTextStaysWhiteInTheLightTheme() {
        openLight(Mode.HONGGUO, drama)
        for (text in listOf("红果剧场", "展开 ⌄", "00:00 / 03:29", "564", "追剧", "选集")) assertBright(text)
    }

    @Test fun commentSheetOverTheVideoIsSolidInTheLightTheme() {
        openLight(Mode.DOUYIN, clip)
        compose.onNodeWithContentDescription("评论").performClick()
        compose.waitForIdle()
        val sheet = compose.onNodeWithText("按热度", useUnmergedTree = true).pixels()
        // The sheet's own fill is the most common pixel around its sort label; over a black video an
        // 85% white sheet comes out #D9D9D9 grey, where the light theme's tertiary ink falls below AA.
        val fill = sheet.groupingBy { it }.eachCount().maxBy { it.value }.key
        assertTrue("comment sheet fill $fill is not solid white", fill.luminance() > 0.95f)
    }

    /** The brightest pixel drawn inside [text]'s box: white glyphs reach it, the light theme's dark ink does not. */
    private fun assertBright(text: String) {
        val brightest = compose.onNodeWithText(text, useUnmergedTree = true).pixels().maxOf { it.luminance() }
        assertTrue("\"$text\" on the black stage peaks at luminance $brightest", brightest > 0.8f)
    }

    private fun SemanticsNodeInteraction.pixels(): List<Color> {
        val node = fetchSemanticsNode()
        val bitmap = (node.root as ViewRootForTest).view.drawToBitmap()
        val b = node.boundsInRoot
        val xs = b.left.toInt().coerceAtLeast(0) until b.right.toInt().coerceAtMost(bitmap.width)
        val ys = b.top.toInt().coerceAtLeast(0) until b.bottom.toInt().coerceAtMost(bitmap.height)
        return ys.flatMap { y -> xs.map { x -> Color(bitmap.getPixel(x, y)) } }
    }
}
