package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.click
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeDown
import androidx.compose.ui.test.swipeLeft
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ReadChapter
import dev.margbug.mydouyin.tv.player.NativeTtsController
import dev.margbug.mydouyin.tv.player.SpeechOutput
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.remote.UiIntent
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w412dp-h840dp-port-xhdpi")
class PhoneReaderInteractionTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()

    @Test
    fun pageSwipesUpdateTheAnchorAndCenterOpensHudWithBookmarksAndToc() {
        val app = compose.activity.application
        if (app.applicationInfo.nativeLibraryDir == null) app.applicationInfo.nativeLibraryDir = app.cacheDir.absolutePath
        val vm = AppViewModel(app)
        val book = MediaCard(Mode.FANQIE, "test-book", title = "测试小说")
        val chapter = ReadChapter(book.id, itemId = "0", title = "开篇", total = 120,
            paragraphs = List(100) { "第${it + 1}段的内容" })
        val toc = ReaderTocUi(book.id, Load.Ready(List(120) { Episode(index = it, id = "$it", title = "章节 $it") }))
        AppViewModel::class.java.getDeclaredMethod("setReader", ReaderUi::class.java).apply {
            isAccessible = true
            invoke(vm, ReaderUi(book, Load.Ready(chapter)))
        }
        AppViewModel::class.java.getDeclaredMethod("setReaderToc", ReaderTocUi::class.java).apply {
            isAccessible = true
            invoke(vm, toc)
        }
        vm.selectReaderAntiMistouch(false)
        vm.intent(UiIntent.OpenReader)
        compose.setContent {
            CompositionLocalProvider(LocalIsTv provides false) { ReaderScreen(vm, vm.remote as RemoteState.Reader) }
        }
        compose.onRoot().performTouchInput { swipeLeft() }
        compose.runOnIdle { assertTrue(vm.readerAnchor.paragraphIndex > 0) }
        compose.onRoot().performTouchInput { swipeDown() }
        compose.runOnIdle { assertEquals(0, vm.readerAnchor.paragraphIndex) }
        compose.onRoot().performTouchInput { click(center) }
        compose.onNodeWithContentDescription("听书").assertIsDisplayed()
        compose.onNodeWithContentDescription("屏幕亮度").assertIsDisplayed()
        compose.onNodeWithContentDescription("添加本章书签").performClick()
        compose.onNodeWithContentDescription("移除本章书签").assertIsDisplayed()
        compose.onNodeWithText("目录").performClick()
        compose.onNodeWithText("★ 章节 0").assertIsDisplayed()
        compose.onNodeWithText("101-120").performClick()
        compose.onNodeWithText("章节 100").assertIsDisplayed()
        compose.onNodeWithText("定位当前").performClick()
        compose.onNodeWithText("正在读").assertIsDisplayed()
    }
}

class PhoneReaderTtsTest {
    private class Voice : SpeechOutput {
        override var listener: SpeechOutput.Listener? = null
        val spoken = mutableListOf<String>()
        var id = ""
        var speed = 0f
        var focus = false
        var grant = true
        var released = false
        override fun speak(text: String, utteranceId: String, rate: Float) {
            check(focus)
            id = utteranceId
            speed = rate
            spoken += text
        }
        fun finish() = listener?.onUtteranceDone(id)
        override fun requestFocus(): Boolean { focus = grant; return grant }
        override fun abandonFocus() { focus = false }
        override fun stop() = Unit
        override fun shutdown() { released = true }
    }

    private val voice = Voice()
    private val tts = NativeTtsController(voice)

    @Test
    fun startsAtVisibleParagraphSkipsBlanksAndContinuesIntoNextChapterOnce() {
        var chapters = 0
        tts.onChapterFinished = {
            if (++chapters == 1) tts.speak(listOf("第二章"), 0)
        }
        tts.speak(listOf("前页", "当前页", "　", "下页"), 1)
        assertEquals(1, tts.state.paragraphIndex)
        val old = voice.id
        voice.finish()
        assertEquals(3, tts.state.paragraphIndex)
        voice.listener?.onUtteranceDone(old)
        assertEquals(0, chapters)
        voice.finish()
        assertEquals(1, chapters)
        assertEquals(0, tts.state.paragraphIndex)
        assertEquals(listOf("当前页", "下页", "第二章"), voice.spoken)
        voice.finish()
        assertEquals(2, chapters)
        assertFalse(tts.state.isSpeaking)
        assertFalse(voice.focus)
    }

    @Test
    fun changingRateRestartsOnlyCurrentParagraphAndStopInvalidatesCallbacks() {
        tts.speak(listOf("一", "二"), 0)
        for (rate in listOf(1.25f, 1.5f, 0.8f, 1f)) {
            val cancelled = voice.id
            tts.cycleRate()
            voice.listener?.onUtteranceDone(cancelled)
            assertEquals(rate, voice.speed)
            assertEquals(0, tts.state.paragraphIndex)
        }
        tts.stop()
        voice.finish()
        assertFalse(voice.focus)
        assertEquals(-1, tts.state.paragraphIndex)
        assertTrue(voice.spoken.all { it == "一" })
    }

    @Test
    fun focusDenialInterruptionAndReleaseDoNotAdvance() {
        voice.grant = false
        tts.speak(listOf("一"), 0)
        assertTrue(voice.spoken.isEmpty())
        voice.grant = true
        tts.speak(listOf("一", "二"), 0)
        voice.listener?.onInterrupted()
        voice.finish()
        assertEquals(listOf("一"), voice.spoken)
        assertFalse(voice.focus)
        tts.release()
        assertNull(voice.listener)
        assertTrue(voice.released)
    }

    @Test
    fun longParagraphKeepsItsHighlightAndDoesNotSplitSurrogatePair() {
        val paragraph = "字".repeat(3999) + "📖结尾"
        tts.speak(listOf(paragraph, "下一段"), 0)
        assertEquals(3999, voice.spoken.single().length)
        voice.finish()
        assertEquals(0, tts.state.paragraphIndex)
        assertEquals(paragraph, voice.spoken.joinToString(""))
        voice.finish()
        assertEquals(1, tts.state.paragraphIndex)
    }
}
