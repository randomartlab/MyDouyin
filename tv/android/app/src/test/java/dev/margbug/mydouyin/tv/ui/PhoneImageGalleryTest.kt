package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.test.doubleClick
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeDown
import androidx.compose.ui.test.swipeLeft
import dev.margbug.mydouyin.tv.ui.phone.PhoneImageGallery
import dev.margbug.mydouyin.tv.ui.phone.clampGalleryOffset
import dev.margbug.mydouyin.tv.ui.phone.doubleTapZoomTarget
import dev.margbug.mydouyin.tv.ui.phone.dynamicImageGridColumns
import dev.margbug.mydouyin.tv.ui.phone.galleryDismissProgress
import dev.margbug.mydouyin.tv.ui.phone.galleryDismissScale
import dev.margbug.mydouyin.tv.ui.phone.isGalleryDismissDrag
import dev.margbug.mydouyin.tv.ui.phone.shareableImageUrl
import dev.margbug.mydouyin.tv.ui.phone.shouldCommitGalleryDismiss
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w412dp-h840dp-port-xhdpi")
class PhoneGalleryGestureTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()

    @Test
    fun swipePagesAndVerticalDragDismissesOnlyAfterZoomResets() {
        var index = 0
        var closes = 0
        compose.setContent {
            PhoneImageGallery(listOf("one", "two"), 0, null, { closes++ }, { index = it })
        }
        val gallery = compose.onRoot()
        gallery.performTouchInput { swipeLeft() }
        compose.runOnIdle { assertEquals(1, index) }
        gallery.performTouchInput { doubleClick(center) }
        compose.waitForIdle()
        gallery.performTouchInput { swipeDown() }
        compose.runOnIdle { assertEquals(0, closes) }
        gallery.performTouchInput { doubleClick(center) }
        compose.waitForIdle()
        gallery.performTouchInput { swipeDown() }
        compose.runOnIdle { assertEquals(1, closes) }
    }
}

class PhoneImageGalleryTest {
    private val screen = Size(400f, 800f)

    @Test
    fun doubleTapKeepsTappedPointFixedThenResets() {
        val point = Offset(300f, 200f)
        val (scale, offset) = doubleTapZoomTarget(point, screen, screen, 1f)
        assertEquals(2.5f, scale)
        assertEquals(Offset(-150f, 300f), offset)
        assertEquals(1f to Offset.Zero, doubleTapZoomTarget(point, screen, screen, scale))
    }

    @Test
    fun fittedLandscapeImageNeverPansIntoLetterboxing() {
        val wide = Size(2000f, 1000f)
        val drag = Offset(-900f, 1200f)
        assertEquals(Offset.Zero, clampGalleryOffset(drag, screen, wide, 1f))
        assertEquals(Offset(-600f, 0f), clampGalleryOffset(drag, screen, wide, 4f))
        assertEquals(Offset(-200f, 400f), clampGalleryOffset(drag, screen, screen, 2f))
    }

    @Test
    fun onlyVerticalTravelOrFlingCommitsDismissal() {
        assertFalse(isGalleryDismissDrag(100f, 140f))
        assertTrue(isGalleryDismissDrag(100f, -141f))
        assertFalse(shouldCommitGalleryDismiss(240f, 1800f, 240f, 1800f))
        assertTrue(shouldCommitGalleryDismiss(-241f, 0f, 240f, 1800f))
        assertTrue(shouldCommitGalleryDismiss(24f, 1801f, 240f, 1800f))
        assertEquals(1f, galleryDismissScale(galleryDismissProgress(0f, 800f)))
        assertEquals(0.9f, galleryDismissScale(galleryDismissProgress(-200f, 800f)), 0.001f)
        assertEquals(0.8f, galleryDismissScale(galleryDismissProgress(900f, 800f)))
    }

    @Test
    fun gridUsesPairsForFourAndSharesOriginalImageAddress() {
        assertEquals(listOf(1, 2, 3, 2, 3), listOf(1, 2, 3, 4, 9).map(::dynamicImageGridColumns))
        val original = "https://example.org/p.jpg?url=other"
        assertEquals(original, shareableImageUrl(original))
        assertEquals(original, shareableImageUrl("http://127.0.0.1/api/v1/image?url=https%3A%2F%2Fexample.org%2Fp.jpg%3Furl%3Dother"))
    }
}
