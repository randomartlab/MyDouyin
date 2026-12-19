package dev.margbug.mydouyin.tv.ui

import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.tv.material3.MaterialTheme
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** A focused card's marquee never asks old TV GPUs for a layer past their texture limit (#770). */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [28], qualifiers = "w960dp-h540dp-land-television-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class MarqueeTitleTest {
    @get:Rule val compose = createComposeRule()

    @Test fun focusedCardWithLongCaptionScrollsALineWithinTheLayerLimit() {
        val caption = "关注的博主发布了新作品，记录生活里的每一个瞬间 #抖音热门 #日常vlog ".repeat(12)
        val short = "短标题"
        lateinit var measurer: TextMeasurer
        lateinit var style: TextStyle
        compose.setContent {
            CompositionLocalProvider(LocalIsTv provides true) {
                measurer = rememberTextMeasurer()
                style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.Bold)
                MediaCardView(MediaCard(Mode.DOUYIN, "v1", title = caption), Aspect.VERTICAL, onClick = {}, restoreFocus = true)
            }
        }
        compose.waitForIdle()
        fun width(text: String) = measurer.measure(text, style, softWrap = false, maxLines = 1).size.width
        val shown = compose.onAllNodes(hasText(caption.take(8), substring = true)).fetchSemanticsNodes()
            .single().config[SemanticsProperties.Text].single().text
        assertTrue(caption.length > 400 && width(caption) > 4096)
        assertTrue(shown, shown.endsWith("…") && caption.startsWith(shown.dropLast(1)))
        assertTrue(width(shown) <= MAX_MARQUEE_WIDTH_PX)
        assertEquals(short, marqueeText(short, style, measurer))
    }
}
