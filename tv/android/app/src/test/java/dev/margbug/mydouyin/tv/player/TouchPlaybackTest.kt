package dev.margbug.mydouyin.tv.player

import android.content.ContextWrapper
import android.content.pm.ActivityInfo
import androidx.annotation.OptIn
import androidx.compose.ui.Alignment
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.unit.DpSize
import androidx.compose.ui.unit.dp
import androidx.media3.common.C
import androidx.media3.common.util.UnstableApi
import androidx.media3.ui.AspectRatioFrameLayout
import dev.margbug.mydouyin.tv.core.InteractAction
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayActions
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.QualityOption
import dev.margbug.mydouyin.tv.core.TvSettings
import dev.margbug.mydouyin.tv.core.VideoScaleMode
import dev.margbug.mydouyin.tv.ui.SleepTimerPreset
import dev.margbug.mydouyin.tv.ui.SleepTimerState
import dev.margbug.mydouyin.tv.ui.TouchScreenOrientation
import dev.margbug.mydouyin.tv.ui.phone.phoneLongExitRotation
import dev.margbug.mydouyin.tv.ui.TvPlayerClockMode
import java.time.Instant
import java.time.ZoneId
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TouchPlaybackTest {
    private fun session(actions: PlayActions = PlayActions(), qualities: List<QualityOption> = emptyList(), live: Boolean = false) =
        PlaySession(sessionId = "s", source = Mode.DOUYIN, id = "1", streamUrl = "", isLive = live, qualities = qualities, actions = actions)

    @Test
    fun automaticRotationRequiresAPhoneAndKnownAspectAndYieldsToManualRotation() {
        val original = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
        val landscape = ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
        val portrait = ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
        assertNull(touchPlayerOrientation(412, null, null, original))
        assertEquals(landscape, touchPlayerOrientation(412, 16f / 9f, null, original))
        assertEquals(original, touchPlayerOrientation(412, 9f / 16f, null, original))
        assertEquals(original, touchPlayerOrientation(412, 1f, null, original))
        assertEquals(portrait, touchPlayerOrientation(412, 16f / 9f, false, original))
        assertEquals(original, touchPlayerOrientation(600, 16f / 9f, null, original))
        assertEquals(landscape, touchPlayerOrientation(800, 9f / 16f, true, original))
    }

    @Test
    fun shortFeedOnlyRotatesManuallyAndRestoresBeforeTheNextVideoIsMeasured() {
        val original = ActivityInfo.SCREEN_ORIENTATION_USER_PORTRAIT
        fun orientation(manual: Boolean?, aspect: Float? = 16f / 9f) =
            touchPlayerOrientation(412, aspect, manual, original, autoLandscape = false)

        assertEquals(original, orientation(null))
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE, orientation(true))
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, orientation(false))
        assertEquals(original, orientation(null, aspect = null))
        assertEquals(original, orientation(null, aspect = 9f / 16f))
    }

    @Test
    fun longPlayerExitRespectsLocksWhileAutoLeavesLandscape() {
        fun afterExit(pref: TouchScreenOrientation) = touchPlayerOrientation(
            412, 1.77f, phoneLongExitRotation(pref), ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED,
            autoLandscape = false, orientationPref = pref,
        )
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE, afterExit(TouchScreenOrientation.LANDSCAPE))
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, afterExit(TouchScreenOrientation.PORTRAIT))
        assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT, afterExit(TouchScreenOrientation.AUTO))
    }

    @Test
    fun mixedVideoSizesRespectTheDevicePreferenceUntilManuallyRotated() {
        val original = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
        val portrait = ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
        val landscape = ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
        assertEquals(original, TouchScreenOrientation.AUTO.baseActivityOrientation())
        assertEquals(portrait, TouchScreenOrientation.PORTRAIT.baseActivityOrientation())
        assertEquals(landscape, TouchScreenOrientation.LANDSCAPE.baseActivityOrientation())
        for (width in listOf(390, 720)) {
            for (aspect in listOf(1.77f, 0.56f, null)) {
                for (auto in listOf(true, false)) {
                    fun target(pref: TouchScreenOrientation, manual: Boolean? = null) =
                        touchPlayerOrientation(width, aspect, manual, original, auto, pref)
                    val expectedAuto = when {
                        !auto || width == 720 -> original
                        aspect == null -> null
                        aspect == 1.77f -> landscape
                        else -> original
                    }
                    assertEquals(expectedAuto, target(TouchScreenOrientation.AUTO))
                    assertEquals(portrait, target(TouchScreenOrientation.PORTRAIT))
                    assertEquals(landscape, target(TouchScreenOrientation.LANDSCAPE))
                    assertEquals(landscape, target(TouchScreenOrientation.PORTRAIT, true))
                    assertEquals(portrait, target(TouchScreenOrientation.LANDSCAPE, false))
                }
            }
        }
    }

    @Test
    fun tvClockFollowsControlsUnlessHiddenByCleanScreenOrRightPanel() {
        for (chrome in listOf(false, true)) {
            assertFalse(shouldShowTvPlayerClock(TvPlayerClockMode.OFF, chrome))
            assertEquals(chrome, shouldShowTvPlayerClock(TvPlayerClockMode.WITH_CONTROLS, chrome))
            assertTrue(shouldShowTvPlayerClock(TvPlayerClockMode.ALWAYS, chrome))
            for (mode in TvPlayerClockMode.entries) {
                assertFalse(shouldShowTvPlayerClock(mode, chrome, cleanScreen = true))
                assertFalse(shouldShowTvPlayerClock(mode, chrome, rightDrawerOpen = true))
            }
        }
    }

    @Test
    fun clockUsesLocal24HourTimeAcrossMidnightAndNoon() {
        val zone = ZoneId.of("Asia/Shanghai")
        val midnight = Instant.parse("2026-12-12T16:00:00Z").toEpochMilli()
        assertEquals("23:59", formatWallClockHm(midnight - 1, zone))
        assertEquals("00:00", formatWallClockHm(midnight, zone))
        assertEquals("12:05", formatWallClockHm(midnight + 725 * 60_000L, zone))
    }

    @Test
    fun videoFitsBothScreenOrientationsWithoutCropping() {
        val wide = 16f / 9f
        val tall = 9f / 16f
        assertEquals(DpSize(360.dp, 202.5.dp), fittedVideoSize(360.dp, 700.dp, wide))
        assertEquals(DpSize(360.dp, 640.dp), fittedVideoSize(360.dp, 700.dp, tall))
        assertEquals(DpSize(640.dp, 360.dp), fittedVideoSize(700.dp, 360.dp, wide))
        assertEquals(DpSize(202.5.dp, 360.dp), fittedVideoSize(700.dp, 360.dp, tall))
        assertEquals(DpSize(1920.dp, 1080.dp), fittedVideoSize(1920.dp, 1080.dp, wide))
    }

    @OptIn(UnstableApi::class)
    @Test
    fun videoScaleModesMapToExpectedResizeModeAndCoverScale() {
        assertEquals(AspectRatioFrameLayout.RESIZE_MODE_FIT, VideoScaleMode.FIT_CENTER.playerResizeMode())
        assertEquals(AspectRatioFrameLayout.RESIZE_MODE_FIT, VideoScaleMode.FIT_TOP.playerResizeMode())
        // 铺满裁切 keeps the view inside the stage and crops in the decoder (#866).
        assertEquals(AspectRatioFrameLayout.RESIZE_MODE_FILL, VideoScaleMode.CROP_ZOOM.playerResizeMode())
        assertEquals(C.VIDEO_SCALING_MODE_SCALE_TO_FIT_WITH_CROPPING, VideoScaleMode.CROP_ZOOM.videoScalingMode())
        assertEquals(C.VIDEO_SCALING_MODE_SCALE_TO_FIT, VideoScaleMode.FIT_CENTER.videoScalingMode())
        assertEquals(C.VIDEO_SCALING_MODE_SCALE_TO_FIT, VideoScaleMode.FIT_TOP.videoScalingMode())
        assertEquals(C.VIDEO_SCALING_MODE_SCALE_TO_FIT, VideoScaleMode.STRETCH_FILL.videoScalingMode())
        assertEquals(AspectRatioFrameLayout.RESIZE_MODE_FILL, VideoScaleMode.STRETCH_FILL.playerResizeMode())

        assertEquals(ContentScale.Fit, VideoScaleMode.FIT_CENTER.coverContentScale())
        assertEquals(ContentScale.Fit, VideoScaleMode.FIT_TOP.coverContentScale())
        assertEquals(ContentScale.Crop, VideoScaleMode.CROP_ZOOM.coverContentScale())
        assertEquals(ContentScale.FillBounds, VideoScaleMode.STRETCH_FILL.coverContentScale())
    }

    @OptIn(UnstableApi::class)
    @Test
    fun resolveTouchStageLayoutCoversPortraitLandscapeClampingAndDegenerateInputs() {
        val vertical = 9f / 16f

        // 9:20 portrait phone (412x915dp, 36dp top cutout/status inset) with 9:16 short drama.
        val pFitCenter = resolveTouchStageLayout(VideoScaleMode.FIT_CENTER, 412.dp, 915.dp, vertical, topSafeInset = 36.dp)
        assertEquals(AspectRatioFrameLayout.RESIZE_MODE_FIT, pFitCenter.resizeMode)
        assertEquals(ContentScale.Fit, pFitCenter.coverScale)
        assertEquals(Alignment.Center, pFitCenter.alignment)
        assertEquals(0.dp, pFitCenter.topPadding)
        assertEquals(fittedVideoSize(412.dp, 915.dp, vertical), pFitCenter.stageSize)
        assertFalse(pFitCenter.fillsParent)

        val pFitTop = resolveTouchStageLayout(VideoScaleMode.FIT_TOP, 412.dp, 915.dp, vertical, topSafeInset = 36.dp)
        assertEquals(AspectRatioFrameLayout.RESIZE_MODE_FIT, pFitTop.resizeMode)
        assertEquals(ContentScale.Fit, pFitTop.coverScale)
        assertEquals(Alignment.TopCenter, pFitTop.alignment)
        assertEquals(36.dp, pFitTop.topPadding)
        assertEquals(fittedVideoSize(412.dp, 879.dp, vertical), pFitTop.stageSize)
        assertFalse(pFitTop.fillsParent)

        val pCrop = resolveTouchStageLayout(VideoScaleMode.CROP_ZOOM, 412.dp, 915.dp, vertical, topSafeInset = 36.dp)
        assertEquals(AspectRatioFrameLayout.RESIZE_MODE_FILL, pCrop.resizeMode)
        assertEquals(ContentScale.Crop, pCrop.coverScale)
        assertEquals(Alignment.Center, pCrop.alignment)
        assertEquals(0.dp, pCrop.topPadding)
        assertNull(pCrop.stageSize)
        assertTrue(pCrop.fillsParent)

        val pStretch = resolveTouchStageLayout(VideoScaleMode.STRETCH_FILL, 412.dp, 915.dp, vertical, topSafeInset = 36.dp)
        assertEquals(AspectRatioFrameLayout.RESIZE_MODE_FILL, pStretch.resizeMode)
        assertEquals(ContentScale.FillBounds, pStretch.coverScale)
        assertEquals(Alignment.Center, pStretch.alignment)
        assertEquals(0.dp, pStretch.topPadding)
        assertNull(pStretch.stageSize)
        assertTrue(pStretch.fillsParent)

        // 20:9 landscape phone (915x412dp, 24dp top inset): FIT_TOP drops portrait top inset.
        val lFitCenter = resolveTouchStageLayout(VideoScaleMode.FIT_CENTER, 915.dp, 412.dp, vertical, topSafeInset = 24.dp)
        assertEquals(Alignment.Center, lFitCenter.alignment)
        assertEquals(0.dp, lFitCenter.topPadding)
        assertEquals(fittedVideoSize(915.dp, 412.dp, vertical), lFitCenter.stageSize)
        assertFalse(lFitCenter.fillsParent)

        val lFitTop = resolveTouchStageLayout(VideoScaleMode.FIT_TOP, 915.dp, 412.dp, vertical, topSafeInset = 24.dp)
        assertEquals(Alignment.TopCenter, lFitTop.alignment)
        assertEquals(0.dp, lFitTop.topPadding)
        assertEquals(fittedVideoSize(915.dp, 412.dp, vertical), lFitTop.stageSize)
        assertFalse(lFitTop.fillsParent)

        val lCrop = resolveTouchStageLayout(VideoScaleMode.CROP_ZOOM, 915.dp, 412.dp, vertical, topSafeInset = 24.dp)
        assertNull(lCrop.stageSize)
        assertTrue(lCrop.fillsParent)

        val lStretch = resolveTouchStageLayout(VideoScaleMode.STRETCH_FILL, 915.dp, 412.dp, vertical, topSafeInset = 24.dp)
        assertNull(lStretch.stageSize)
        assertTrue(lStretch.fillsParent)

        // Short portrait clamping: FIT_TOP fits inside remaining height below topSafeInset without overflowing.
        val shortFitTop = resolveTouchStageLayout(VideoScaleMode.FIT_TOP, 412.dp, 700.dp, vertical, topSafeInset = 100.dp)
        assertEquals(100.dp, shortFitTop.topPadding)
        assertEquals(fittedVideoSize(412.dp, 600.dp, vertical), shortFitTop.stageSize)

        // Top inset exceeding stage height clamps safely without negative size.
        val clampedInset = resolveTouchStageLayout(VideoScaleMode.FIT_TOP, 412.dp, 700.dp, vertical, topSafeInset = 900.dp)
        assertEquals(700.dp, clampedInset.topPadding)
        assertNull(clampedInset.stageSize)

        // Degenerate dimensions or aspects degrade safely.
        assertNull(resolveTouchStageLayout(VideoScaleMode.FIT_CENTER, 0.dp, 915.dp, vertical).stageSize)
        assertNull(resolveTouchStageLayout(VideoScaleMode.FIT_CENTER, 412.dp, 0.dp, vertical).stageSize)
        assertNull(resolveTouchStageLayout(VideoScaleMode.FIT_TOP, -10.dp, 915.dp, vertical, topSafeInset = (-5).dp).stageSize)
        val badAspect = resolveTouchStageLayout(VideoScaleMode.FIT_CENTER, 412.dp, 915.dp, Float.NaN)
        assertEquals(fittedVideoSize(412.dp, 915.dp, 16f / 9f), badAspect.stageSize)
        val zeroAspect = resolveTouchStageLayout(VideoScaleMode.FIT_CENTER, 412.dp, 915.dp, 0f)
        assertEquals(fittedVideoSize(412.dp, 915.dp, 16f / 9f), zeroAspect.stageSize)
    }

    @Test
    fun swipeUpAdvancesAndSwipeDownGoesBack() {
        assertEquals(1, swipeStep(-92f, 40f))
        assertEquals(-1, swipeStep(92f, 40f))
        assertNull(swipeStep(-21f, 40f))
        assertNull(swipeStep(21f, 40f))
    }

    @Test
    fun seekingPreservesMillisecondsAndClampsToMediaBounds() {
        assertEquals(15_251L, touchSeekPosition(0.25f, 61_004L))
        assertEquals(0L, touchSeekPosition(-0.1f, 61_004L))
        assertEquals(61_004L, touchSeekPosition(1.1f, 61_004L))
    }

    @Test
    fun stageSwipesSpanOneMinuteOrTheWholeClipAndClampAtEitherEnd() {
        assertEquals(60_000L, stageSeekTarget(45_000L, 180_000L, 800, 200f))
        assertEquals(5_000L, stageSeekTarget(10_000L, 20_000L, 800, -200f))
        assertEquals(0L, stageSeekTarget(2_000L, 180_000L, 800, -200f))
        assertEquals(180_000L, stageSeekTarget(175_000L, 180_000L, 800, 200f))
    }

    @Test
    fun shortSeekTargetStepsAndClampsToDuration() {
        assertEquals(70_000L, shortSeekTarget(60_000L, 180_000L, 10))
        assertEquals(50_000L, shortSeekTarget(60_000L, 180_000L, -10))
        assertEquals(0L, shortSeekTarget(4_000L, 180_000L, -10))
        assertEquals(180_000L, shortSeekTarget(175_000L, 180_000L, 10))
        assertEquals(0L, shortSeekTarget(10_000L, 0L, 10))
    }

    @Test
    fun aPressOnTheSeekBarLandsWhereItIsAlongTheTrack() {
        // The TV bar has no inset: a press a quarter across is a quarter in (#365).
        assertEquals(15_251L, seekBarPosition(250f, 1_000f, 0f, 61_004L))
        assertEquals(0L, seekBarPosition(-12f, 1_000f, 0f, 61_004L))
        assertEquals(61_004L, seekBarPosition(1_030f, 1_000f, 0f, 61_004L))
        // The touch bar's track starts and ends 16 px in, under its thumb.
        assertEquals(0L, seekBarPosition(10f, 1_032f, 16f, 60_000L))
        assertEquals(30_000L, seekBarPosition(516f, 1_032f, 16f, 60_000L))
        assertEquals(60_000L, seekBarPosition(1_020f, 1_032f, 16f, 60_000L))
        // A stream with no length, or a bar not laid out yet, seeks nowhere and never divides by zero.
        assertEquals(0L, seekBarPosition(500f, 1_000f, 0f, 0L))
        assertEquals(0L, seekBarPosition(500f, 1_000f, 0f, -1L))
        assertEquals(0L, seekBarPosition(0f, 0f, 0f, 60_000L))
    }

    @Test
    fun cleanScreenAndSleepTimerControlsAreAlwaysThere() {
        assertEquals(listOf("定时", "清屏"), shortFeedButtons(null, clean = false).map { it.label })
        assertEquals(listOf("定时", "显示信息"), shortFeedButtons(null, clean = true).map { it.label })
        val countdown = shortFeedButtons(
            null,
            clean = false,
            sleepState = SleepTimerState.Countdown(SleepTimerPreset.MIN_30, 1799),
        ).single { it.action == DockAction.SleepTimer }
        assertEquals("定时 · 29:59", countdown.text)
        assertEquals(true, countdown.selected)
        val endOfEp = shortFeedButtons(
            null,
            clean = false,
            sleepState = SleepTimerState.EndOfEpisode,
        ).single { it.action == DockAction.SleepTimer }
        assertEquals("定时 · 播完本集", endOfEp.text)
        assertEquals(true, endOfEp.selected)
    }

    @Test
    fun shortFeedShowsOnlySupportedInteractionsAndRetainsTheirSelection() {
        val actions = PlayActions(canLike = true, liked = true, likeCount = 27, canFollow = true)
        val buttons = shortFeedButtons(session(actions), clean = false).filter { it.action is DockAction.Interact }
        assertEquals(listOf(InteractAction.FOLLOW, InteractAction.LIKE), buttons.map { (it.action as DockAction.Interact).action })
        assertEquals(listOf("关注", "点赞 27"), buttons.map { it.text })
        assertEquals(listOf(false, true), buttons.map { it.selected })
    }

    @Test
    fun followPrecedesLikeAndCollectEvenWhenAlreadyFollowing() {
        val actions = PlayActions(canFollow = true, followed = true, canLike = true, canCollect = true)
        val buttons = shortFeedButtons(session(actions), clean = false)
        assertEquals(DockAction.Interact(InteractAction.FOLLOW), buttons.first().action)
        assertEquals(listOf("已关注", "点赞", "收藏"), buttons.take(3).map { it.text })
        assertTrue(buttons.first().selected)
    }

    @Test
    fun shortFeedOffersQualityAndSpeedWithWhatIsInUse() {
        val qualities = listOf(QualityOption("", "智能"), QualityOption("1080p", active = true), QualityOption("720p"))
        val picker = shortFeedButtons(session(qualities = qualities), clean = false, speed = 1.5f).single { it.action == DockAction.PlaybackOptions }
        assertEquals("画质 1080p · 倍速 1.5×", picker.text)
        assertEquals("倍速 1.0×", playbackOptionsText(session(), 1f))
        assertEquals("live has no speed", "画质 1080p", playbackOptionsText(session(qualities = qualities, live = true), 1f))
        assertEquals(listOf("定时", "清屏"), shortFeedButtons(session(live = true), clean = false).map { it.label })

        // Touch mode includes video scale and keeps the picker available even on live streams without qualities.
        assertEquals(
            "画质 1080p · 倍速 1.5× · 置顶自适应",
            playbackOptionsText(session(qualities = qualities), 1.5f, VideoScaleMode.FIT_TOP),
        )
        assertEquals(
            "倍速 1.0× · 自适应居中",
            playbackOptionsText(session(), 1f, VideoScaleMode.FIT_CENTER),
        )
        assertEquals(
            "画质 1080p · 铺满裁剪",
            playbackOptionsText(session(qualities = qualities, live = true), 1f, VideoScaleMode.CROP_ZOOM),
        )
        assertEquals(
            "画面 拉伸填满",
            playbackOptionsText(session(live = true), 1f, VideoScaleMode.STRETCH_FILL),
        )
        val liveTouchPicker = shortFeedButtons(
            session(live = true),
            clean = false,
            videoScale = VideoScaleMode.STRETCH_FILL,
        ).single { it.action == DockAction.PlaybackOptions }
        assertEquals("画面 拉伸填满", liveTouchPicker.text)
    }

    @Test
    fun lockedScreenOnlyShowsTheLockIconAndTheIconUnlocks() {
        val locked = TouchLock.OPEN.iconTapped()
        assertEquals("locking shows the icon with its hint", TouchLock.LOCKED_ICON, locked)
        val hidden = locked.iconTimedOut()
        assertEquals(TouchLock.LOCKED, hidden)
        assertEquals("a tap brings the icon back, it does not unlock", TouchLock.LOCKED_ICON, hidden.screenTapped())
        assertEquals(TouchLock.OPEN, hidden.screenTapped().iconTapped())
        assertEquals("taps reach the player when open", TouchLock.OPEN, TouchLock.OPEN.screenTapped())
    }

    @Test
    fun releasingAHeldBoostReturnsToThePickedSpeed() {
        val pb = PlaybackController(ContextWrapper(null), CoroutineScope(Dispatchers.Unconfined), { null }, { TvSettings() }, {})
        pb.setPlaybackSpeed(1.5f)
        pb.boost(true)
        assertEquals(2f, pb.rate)
        pb.boost(false)
        assertEquals(1.5f, pb.rate)
        pb.close()
        assertEquals(1f, pb.rate)
    }
}
