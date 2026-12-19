package dev.margbug.mydouyin.tv.ui.phone

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.res.Configuration
import android.view.WindowManager
import androidx.activity.compose.BackHandler
import androidx.activity.compose.LocalActivity
import androidx.annotation.OptIn
import androidx.core.view.WindowInsetsControllerCompat
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.awaitTouchSlopOrCancellation
import androidx.compose.foundation.gestures.drag
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.State
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.setProgress
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupProperties
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.ui.AspectRatioFrameLayout
import androidx.media3.ui.PlayerView
import dev.margbug.mydouyin.tv.LocalPipController
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.Detail
import dev.margbug.mydouyin.tv.core.DownloadRequest
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.SeekPreview
import dev.margbug.mydouyin.tv.core.SkipSegment
import dev.margbug.mydouyin.tv.core.TapToPause
import dev.margbug.mydouyin.tv.image.downloadCover
import dev.margbug.mydouyin.tv.player.DanmakuLayer
import dev.margbug.mydouyin.tv.player.LiveGridMode
import dev.margbug.mydouyin.tv.player.LiveTile
import dev.margbug.mydouyin.tv.player.MultiLivePlayerPool
import dev.margbug.mydouyin.tv.player.PipButton
import dev.margbug.mydouyin.tv.player.PlaybackController
import dev.margbug.mydouyin.tv.player.SpeedBoostBadge
import dev.margbug.mydouyin.tv.player.StageTap
import dev.margbug.mydouyin.tv.player.SubtitleLayer
import dev.margbug.mydouyin.tv.player.TouchLock
import dev.margbug.mydouyin.tv.player.TouchLockLayer
import dev.margbug.mydouyin.tv.player.TouchPlayerOrientation
import dev.margbug.mydouyin.tv.player.TouchPlayerSurface
import dev.margbug.mydouyin.tv.player.activeChapterIndex
import dev.margbug.mydouyin.tv.player.drawChapterMarks
import dev.margbug.mydouyin.tv.player.longStageTap
import dev.margbug.mydouyin.tv.player.playerWheel
import dev.margbug.mydouyin.tv.player.SeekPreviewThumb
import dev.margbug.mydouyin.tv.player.SponsorSkip
import dev.margbug.mydouyin.tv.player.drawSkipSegments
import dev.margbug.mydouyin.tv.player.rememberSeekPreview
import dev.margbug.mydouyin.tv.player.seekBarInput
import dev.margbug.mydouyin.tv.player.touchSeekPosition
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.KeyPhase
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.LocalFillsScreen
import dev.margbug.mydouyin.tv.ui.LocalInMultiWindow
import dev.margbug.mydouyin.tv.ui.SleepTimerPreset
import dev.margbug.mydouyin.tv.ui.TouchScreenOrientation
import dev.margbug.mydouyin.tv.ui.sleepTimerButtonLabel
import dev.margbug.mydouyin.tv.ui.designsystem.LocalOnAccent
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSwipeBackRulesEffect
import dev.margbug.mydouyin.tv.ui.designsystem.MediaArtworkView
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSwitch
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.rememberPhoneHaptics
import dev.margbug.mydouyin.tv.ui.formatTime
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import dev.margbug.mydouyin.tv.ui.theme.MyDouyinTvTheme
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlin.math.abs
import kotlin.math.roundToLong

// ---------------------------------------------------------------- layout rules (iOS LongPlayerViewController)

/** Sites whose long videos show the 评论 tab: the core serves Bilibili, YouTube and Renren comments. */
internal fun phoneLongCommentsEnabled(s: PlaySession): Boolean =
    !s.isLive && (s.source == Mode.BILI || s.source == Mode.YOUTUBE || s.source == Mode.RENREN)

internal enum class LongPanelTab(val label: String) { OVERVIEW("简介"), COMMENTS("评论"), CHAT("弹幕") }

internal fun phoneLongTabs(s: PlaySession?): List<LongPanelTab> = buildList {
    add(LongPanelTab.OVERVIEW)
    when {
        s == null -> Unit
        s.isLive -> add(LongPanelTab.CHAT)
        phoneLongCommentsEnabled(s) -> add(LongPanelTab.COMMENTS)
    }
}

/**
 * Portrait stage height: an exact 16:9 for landscape video, growing for square or vertical video up
 * to 56% of the screen, and the grid's 16:9 plus a strip for its tiles' labels.
 */
internal fun phoneLongStageHeight(width: Dp, screenHeight: Dp, videoAspect: Float, grid: Boolean): Dp {
    val height = if (grid) {
        width * (9f / 16f) + 96.dp
    } else {
        val aspect = videoAspect.takeIf { it.isFinite() && it > 0f } ?: (16f / 9f)
        val ratio = 1f / aspect
        if (ratio > 0.72f) minOf(screenHeight * 0.56f, maxOf(280.dp, width * minOf(ratio, 1.25f)))
        else maxOf(210.dp, width * (9f / 16f))
    }
    return height.coerceAtMost(screenHeight * 0.62f)
}

/** Fullscreen turns a phone for landscape video; vertical or square video, and tablets, fill in place. */
internal fun phoneLongFullscreenRotates(videoAspect: Float, smallestWidthDp: Int): Boolean =
    videoAspect > 1.05f && smallestWidthDp in 1..599

/** Only AUTO needs an explicit portrait request to leave sensor-driven landscape. */
internal fun phoneLongExitRotation(pref: TouchScreenOrientation): Boolean? =
    if (pref == TouchScreenOrientation.AUTO) false else null

/** How far a full-width horizontal pan scrubs: the whole of a short video, a quarter (2 min or more) of a long one. */
internal fun stageScrubSpanMs(durationMs: Long): Long = when {
    durationMs <= 0 -> 0
    durationMs <= 180_000L -> durationMs
    else -> minOf(durationMs, maxOf(120_000L, durationMs / 4))
}

/** A double tap in the left or right 35% seeks back or forward 10 s; the middle does not. */
internal fun doubleTapSeekDelta(xFraction: Float): Int = when {
    xFraction < 0.35f -> -10
    xFraction > 0.65f -> 10
    else -> 0
}

internal enum class StagePan { SCRUB, BRIGHTNESS, VOLUME, VERTICAL, NONE }

/** The first movement past slop decides: horizontal scrubs, vertical is brightness (left 40%), volume (right 40%) or the middle's swipe. */
internal fun classifyStagePan(dx: Float, dy: Float, startXFraction: Float, live: Boolean): StagePan = when {
    abs(dx) > abs(dy) * 1.15f -> if (live) StagePan.NONE else StagePan.SCRUB
    else -> when (stageMeterAt(startXFraction)) {
        MeterKind.BRIGHTNESS -> StagePan.BRIGHTNESS
        MeterKind.VOLUME -> StagePan.VOLUME
        null -> StagePan.VERTICAL
    }
}

internal enum class StageSwipe { ENTER_FULLSCREEN, EXIT_FULLSCREEN, DISMISS, NONE }

/** The middle's vertical swipe: down leaves fullscreen; in portrait, up enters it and down closes. */
internal fun stageSwipeFor(fullscreen: Boolean, dyDp: Float): StageSwipe = when {
    fullscreen -> if (dyDp > 60f) StageSwipe.EXIT_FULLSCREEN else StageSwipe.NONE
    dyDp < -52f -> StageSwipe.ENTER_FULLSCREEN
    dyDp > 72f -> StageSwipe.DISMISS
    else -> StageSwipe.NONE
}

internal const val LONG_STAGE_TAG = "phone_long_stage"
internal const val LONG_PANEL_TAG = "phone_long_panel"
internal const val LONG_PRESS_BOOST_MS = 300L

private sealed interface LongSheet {
    data object More : LongSheet
    data class Picker(val tab: LongPickerTab) : LongSheet
    data class Settings(val section: SettingsSection) : LongSheet
    data class Channels(val addToGrid: Boolean) : LongSheet
    data object Comments : LongSheet
}

private enum class SettingsSection { SPEED, SUBTITLES, DANMAKU }

private data class ScrubState(val startMs: Long, val targetMs: Long, val durationMs: Long, val chapter: String?)

// ---------------------------------------------------------------- screen

/**
 * The phone and tablet long-video player (iOS `LongPlayerViewController`): a dark video stage on
 * top, opening in portrait, over a 简介 / 评论 (or live 弹幕) pager in the app's own light or dark
 * theme. Fullscreen turns the phone for landscape video and fills the screen in place otherwise.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun PhoneLongPlayerScreen(vm: AppViewModel, state: RemoteState.LongPlayer) {
    val pb = vm.playback
    val session = pb.session
    val context = LocalContext.current
    val activity = LocalActivity.current
    val config = LocalConfiguration.current
    val pip = LocalPipController.current
    val fills = LocalFillsScreen.current
    val scope = rememberCoroutineScope()
    val haptics = rememberPhoneHaptics()
    val appDark = vm.themeMode.isDark(isSystemInDarkTheme())

    TouchPlayerOrientation(pb, autoLandscape = false, orientationPref = vm.touchOrientation)

    val tablet = config.smallestScreenWidthDp >= 600
    val landscape = config.orientation == Configuration.ORIENTATION_LANDSCAPE
    // Locked phones start fullscreen but toggle the details panel in place, like tablets.
    val lockedLandscape = vm.touchOrientation == TouchScreenOrientation.LANDSCAPE
    // A floating or split window cannot turn either: fullscreen fills it in place (#969).
    val multiWindow = LocalInMultiWindow.current
    val turns = !lockedLandscape && !multiWindow
    var inPlaceFullscreen by rememberSaveable(lockedLandscape) { mutableStateOf(lockedLandscape && !tablet) }
    val fullscreen = inPlaceFullscreen || landscape && !tablet && turns
    LaunchedEffect(inPlaceFullscreen) { fills.value = inPlaceFullscreen }
    DisposableEffect(activity, fullscreen, appDark) {
        val window = activity?.window
        val controller = window?.let { WindowInsetsControllerCompat(it, it.decorView) }
        val previousLightNav = controller?.isAppearanceLightNavigationBars
        if (controller != null) {
            controller.isAppearanceLightNavigationBars = !fullscreen && !appDark
        }
        onDispose {
            if (controller != null && previousLightNav != null) {
                controller.isAppearanceLightNavigationBars = previousLightNav
            }
        }
    }
    DisposableEffect(activity) {
        onDispose {
            fills.value = false
            activity?.setScreenBrightness(WindowManager.LayoutParams.BRIGHTNESS_OVERRIDE_NONE)
        }
    }

    var sheet by remember { mutableStateOf<LongSheet?>(null) }
    var lock by remember { mutableStateOf(TouchLock.OPEN) }
    LaunchedEffect(fullscreen) { if (!fullscreen) lock = TouchLock.OPEN }
    var hud by remember { mutableStateOf(true) }
    var hudTick by remember { mutableIntStateOf(0) }
    var scrub by remember { mutableStateOf<ScrubState?>(null) }
    var barPreviewMs by remember { mutableStateOf<Long?>(null) }
    val seekPreview by rememberSeekPreview(vm.client, session?.seekPreviewEndpoint)
    LaunchedEffect(hud, pb.isPlaying, hudTick, scrub != null, barPreviewMs != null, sheet) {
        if (hud && pb.isPlaying && scrub == null && barPreviewMs == null && sheet == null) {
            delay(4_000)
            hud = false
        }
    }
    fun pokeHud() {
        hud = true
        hudTick++
    }

    // Several live rooms at once (iOS LiveGridLayout).
    val gridSupported = state.live && remember(context) { MultiLivePlayerPool.isSupported(context, isTv = false) }
    val pool = remember {
        MultiLivePlayerPool(
            scope = vm.viewModelScope,
            core = { vm.client },
            requestFor = vm::liveRequestFor,
            playerFor = MultiLivePlayerPool.exoPlayerFor(context.applicationContext),
            mainPlayer = { pb.player },
        )
    }
    DisposableEffect(pool) { onDispose { pool.release() } }
    LaunchedEffect(state.live) { if (!state.live) pool.release() }
    LaunchedEffect(pb.player, pool.activeIndex) { pool.applyVolumes() }
    val grid = pool.mode != LiveGridMode.SINGLE
    DisposableEffect(pip, grid) {
        pip?.blocked = grid
        onDispose { pip?.blocked = false }
    }
    fun gridCandidates(): List<MediaCard> {
        val main = session?.id ?: vm.playOrigin?.id
        return vm.liveList?.flat.orEmpty().filter { it.id != main }
    }
    fun setGrid(mode: LiveGridMode) {
        pool.setMode(mode, gridCandidates())
        vm.showToast("直播布局：${mode.label}")
    }

    // The detail carries what the play session does not: description, tags, related, the author's profile.
    val card = vm.currentPlayerCard()
    val station = card.isAudioStation()
    var detail by remember(session?.source, session?.id) { mutableStateOf<Detail?>(null) }
    LaunchedEffect(session?.source, session?.id) {
        val c = vm.client ?: return@LaunchedEffect
        if (session == null || session.isLive) return@LaunchedEffect
        val target = card?.takeIf { it.source == session.source && it.id == session.id } ?: return@LaunchedEffect
        detail = try {
            withContext(Dispatchers.IO) { c.detail(target) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            null
        }
    }

    val core = vm.client
    val commentTarget = session?.takeIf(::phoneLongCommentsEnabled)?.let { commentTargetFor(it) }
    val comments = remember(commentTarget, core) {
        if (commentTarget != null && core != null) CommentsController(core, scope, commentTarget, onMessage = { vm.showToast(it) }) else null
    }

    fun close() {
        vm.onKey(KeyInput(RemoteKey.BACK, KeyPhase.DOWN))
        vm.onKey(KeyInput(RemoteKey.BACK, KeyPhase.UP))
    }
    fun enterFullscreen() {
        haptics.tap()
        if (turns && phoneLongFullscreenRotates(pb.videoAspect, config.smallestScreenWidthDp) && !grid) pb.manualLandscape = true
        else inPlaceFullscreen = true
    }
    fun exitFullscreen() {
        haptics.tap()
        inPlaceFullscreen = false
        if (landscape && !tablet && !multiWindow) pb.manualLandscape = phoneLongExitRotation(vm.touchOrientation)
    }
    BackHandler(enabled = fullscreen && sheet == null) { exitFullscreen() }
    // iOS: no swipe back in landscape or full screen, nor under a sheet.
    PhoneSwipeBackRulesEffect(blocked = fullscreen || landscape || sheet != null || pip?.inPip == true)

    if (pip?.inPip == true) {
        Box(Modifier.fillMaxSize().background(Color.Black)) { TouchPlayerSurface(pb, Modifier.fillMaxSize()) }
        return
    }

    val position = rememberPositionState(pb, session?.sessionId)
    val share = { shareSession(context, session, card) }
    val host = OverviewHost(
        share = share,
        openPicker = { sheet = LongSheet.Picker(it) },
        openSubtitles = { sheet = LongSheet.Settings(SettingsSection.SUBTITLES) },
        openChannels = if (vm.liveList != null) ({ sheet = LongSheet.Channels(addToGrid = false) }) else null,
        gridMode = pool.mode,
        setGridMode = if (gridSupported) ::setGrid else null,
    )

    BoxWithConstraints(Modifier.fillMaxSize().background(Color.Black)) {
        val stageHeight by animateDpAsState(phoneLongStageHeight(maxWidth, maxHeight, pb.videoAspect, grid), label = "stageHeight")
        Column(Modifier.fillMaxSize()) {
            val stageMod = if (fullscreen) {
                Modifier.fillMaxSize()
            } else {
                Modifier.fillMaxWidth().background(Color.Black)
                    .windowInsetsPadding(WindowInsets.statusBars.only(WindowInsetsSides.Top))
                    .height(stageHeight)
            }
            // A mouse wheel steps episodes or the queue, as on every player, unless something holds the stage.
            Box(stageMod.clipToBounds().testTag(LONG_STAGE_TAG).playerWheel(vm) { lock.locked || scrub != null || barPreviewMs != null || sheet != null || grid }) {
                if (grid) {
                    LiveGrid(vm, pool, onAdd = { sheet = LongSheet.Channels(addToGrid = true) }, onActiveTap = { if (hud) hud = false else pokeHud() })
                } else {
                    TouchPlayerSurface(pb, Modifier.fillMaxSize())
                    if (station) {
                        val cover = vm.sessionCoverUrl(session).ifBlank { card?.cover.orEmpty() }
                        RadioStage(
                            radioStageInfo(session, card, cover, pb.isPlaying, pb.buffering),
                            LocalAccent.current, vm.settings.oledPureBlack, Modifier.matchParentSize(),
                        )
                    } else StageCover(vm, session, card)
                    DanmakuLayer(
                        pb, vm.settings, state.live,
                        Modifier.align(Alignment.TopCenter).padding(top = if (fullscreen) 12.dp else 4.dp),
                        baseSp = 14.5f, paused = !pb.isPlaying,
                    )
                    SubtitleLayer(
                        pb, vm.settings,
                        Modifier.align(Alignment.BottomCenter)
                            .padding(bottom = if (hud) (if (fullscreen) 104.dp else 52.dp) else 12.dp, start = 16.dp, end = 16.dp),
                        primarySp = 13f, secondarySp = 11f, pillBackdrop = true,
                    )
                    if (session != null && !lock.locked) {
                        StageGestureLayer(
                            pb = pb,
                            live = state.live,
                            fullscreen = fullscreen,
                            tapToPause = vm.settings.tapToPause,
                            onTap = { action ->
                                when (action) {
                                    // iOS: pausing brings the controls up, playing hides them.
                                    StageTap.PLAY_PAUSE -> {
                                        pb.togglePlayPause()
                                        hud = pb.player?.playWhenReady != true
                                        if (hud) hudTick++
                                    }
                                    StageTap.TOGGLE_CONTROLS -> if (hud) hud = false else pokeHud()
                                    else -> Unit
                                }
                            },
                            onSwipe = { swipe ->
                                when (swipe) {
                                    StageSwipe.ENTER_FULLSCREEN -> enterFullscreen()
                                    StageSwipe.EXIT_FULLSCREEN -> exitFullscreen()
                                    StageSwipe.DISMISS -> { haptics.tap(); close() }
                                    StageSwipe.NONE -> Unit
                                }
                            },
                            onScrub = { scrub = it },
                            onTick = haptics::tick,
                            onLongPress = haptics::longPress,
                        )
                    }
                    // A station's card already says it is connecting or buffering; only an error covers it.
                    if (!station || pb.error != null) StageStatus(vm, pb, state.live, Modifier.align(Alignment.Center))
                    if (pb.boosted) {
                        SpeedBoostBadge(Modifier.align(Alignment.TopCenter).padding(top = if (fullscreen) 56.dp else 44.dp))
                    }
                    pb.sponsorSkip?.let { skip ->
                        SponsorSkipPill(skip, pb::undoSponsorSkip, Modifier.align(Alignment.BottomEnd).padding(end = 12.dp, bottom = if (fullscreen) 96.dp else 52.dp))
                    }
                    (scrub ?: barPreviewMs?.let { ms -> ScrubState(position.value, ms, pb.durationMs(), session?.chapters?.let { ch -> ch.getOrNull(ch.activeChapterIndex(ms))?.title }) })?.let {
                        ScrubPill(it, seekPreview, if (fullscreen) 176.dp else 120.dp, Modifier.align(Alignment.Center))
                    }
                }
                HudFade(hud && !lock.locked) {
                    Box(Modifier.fillMaxSize()) {
                        StageTopBar(
                            vm, session, card, state.live, fullscreen,
                            showGridToggle = gridSupported,
                            grid = pool.mode,
                            showPip = pip?.supported == true && !grid && session != null,
                            onBack = { if (fullscreen) exitFullscreen() else close() },
                            onGrid = { setGrid(LiveGridMode.entries[(pool.mode.ordinal + 1) % LiveGridMode.entries.size]) },
                            onPip = { if (pip?.enter() != true) vm.showToast("当前设备暂不支持画中画") },
                            onMore = { sheet = LongSheet.More },
                            modifier = Modifier.align(Alignment.TopCenter),
                        )
                        if (session != null && !(grid && !fullscreen)) {
                            StageBottomBar(
                                vm, session, position, fullscreen,
                                onPreview = { barPreviewMs = it },
                                onFullscreen = { if (fullscreen) exitFullscreen() else enterFullscreen() },
                                onPicker = { sheet = LongSheet.Picker(it) },
                                onSpeed = { sheet = LongSheet.Settings(SettingsSection.SPEED) },
                                onPoke = ::pokeHud,
                                modifier = Modifier.align(Alignment.BottomCenter),
                            )
                        }
                    }
                }
                if (fullscreen) {
                    TouchLockLayer(lock, controlsShown = hud && session != null && !grid) { next ->
                        if (next.locked != lock.locked) {
                            haptics.tap()
                            hud = !next.locked
                            vm.showToast(if (next.locked) "已锁定屏幕" else "已解锁屏幕")
                        }
                        lock = next
                    }
                }
            }
            if (!fullscreen) {
                MyDouyinTvTheme(LocalAccent.current, darkTheme = appDark, onAccent = LocalOnAccent.current) {
                    LowerPanel(
                        vm, session, detail, card, host, comments, position,
                        onDanmakuSettings = { sheet = LongSheet.Settings(SettingsSection.DANMAKU) },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
        MyDouyinTvTheme(LocalAccent.current, darkTheme = appDark, onAccent = LocalOnAccent.current) {
            // A sheet about the session closes with it (a failed switch, the player closing).
            if (session == null && sheet != null && sheet !is LongSheet.Channels) LaunchedEffect(Unit) { sheet = null }
            when (val open = sheet) {
                null -> Unit
                LongSheet.More -> session?.let { MoreSheet(vm, it, card, onOpen = { next -> sheet = next }) { sheet = null } }
                is LongSheet.Picker -> session?.let { PhoneLongPickerSheet(vm, it, open.tab) { sheet = null } }
                is LongSheet.Settings -> session?.let { SettingsSheet(vm, it, open.section) { sheet = null } }
                is LongSheet.Channels -> ChannelsSheet(vm, open.addToGrid, onAddRoom = { pool.addRoom(it) }) { sheet = null }
                LongSheet.Comments -> comments?.let { PhoneCommentsSheet(it, core, vm::startVerification) { sheet = null } }
            }
        }
    }
}

/** Outside any Row/Column scope, so the plain [AnimatedVisibility] applies. */
@Composable
private fun HudFade(visible: Boolean, content: @Composable () -> Unit) {
    AnimatedVisibility(visible, Modifier.fillMaxSize(), enter = fadeIn(), exit = fadeOut()) { content() }
}

@Composable
private fun rememberPositionState(pb: PlaybackController, sessionId: String?): State<Long> {
    val pos = remember { mutableLongStateOf(pb.positionMs()) }
    LaunchedEffect(sessionId) {
        while (true) {
            pos.longValue = pb.positionMs()
            delay(250)
        }
    }
    return pos
}

// ---------------------------------------------------------------- stage

/** The cover until the first frame, so a resolving or switching video never shows a black hole. */
@Composable
private fun BoxScope.StageCover(vm: AppViewModel, session: PlaySession?, card: MediaCard?) {
    val pb = vm.playback
    if (session != null && pb.renderedFirstFrame && !pb.switching) return
    if (pb.preserveSeriesFrame) return
    val url = vm.sessionCoverUrl(session).ifBlank { card?.cover.orEmpty() }
    MediaArtworkView(
        url = url, seed = session?.id ?: card?.id.orEmpty(), title = session?.title ?: card?.title.orEmpty(),
        modifier = Modifier.matchParentSize(), shape = RoundedCornerShape(0.dp),
    )
    Box(Modifier.matchParentSize().background(Color(0x66000000)))
}

@Composable
private fun StageStatus(vm: AppViewModel, pb: PlaybackController, live: Boolean, modifier: Modifier) {
    val error = pb.error
    when {
        pb.session == null -> StagePill("正在解析播放地址…", modifier)
        error != null -> Column(
            modifier.background(Color(0xD9141414), RoundedCornerShape(14.dp)).padding(horizontal = 18.dp, vertical = 12.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            PhoneText(error, style = PhoneTypography.caption, color = Color(0xFFFF6B6B))
            if (live) PhoneText(
                "重新连接", style = PhoneTypography.label, color = Color.White,
                modifier = Modifier.clip(CircleShape).background(Color(0x33FFFFFF)).clickable(onClick = vm::reconnectLive).padding(horizontal = 14.dp, vertical = 6.dp),
            )
        }
        pb.buffering -> StagePill("缓冲中…", modifier)
    }
}

/** 空降助手's skip just made, with 撤销 to go back (#758). */
@Composable
private fun SponsorSkipPill(skip: SponsorSkip, onUndo: () -> Unit, modifier: Modifier) {
    Row(
        modifier.background(Color(0xB3000000), CircleShape).padding(start = 14.dp, end = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PhoneText("已跳过「${skip.label}」", style = PhoneTypography.label, color = Color.White, maxLines = 1)
        StageTextButton("撤销", onUndo, active = true)
    }
}

@Composable
private fun StagePill(text: String, modifier: Modifier) {
    PhoneText(
        text, style = PhoneTypography.label, color = Color.White, maxLines = 1,
        modifier = modifier.background(Color(0xB3000000), CircleShape).padding(horizontal = 14.dp, vertical = 7.dp),
    )
}

@Composable
private fun ScrubPill(s: ScrubState, preview: SeekPreview?, frameWidth: Dp, modifier: Modifier) {
    val diff = ((s.targetMs - s.startMs) / 1000.0).roundToLong()
    Column(
        modifier.background(Color(0xCC000000), RoundedCornerShape(14.dp)).padding(horizontal = 18.dp, vertical = 10.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        // B站's frame at the target, as its app shows over the scrubber (#861).
        SeekPreviewThumb(preview, s.targetMs, Modifier.padding(bottom = 8.dp), frameWidth)
        PhoneText("${formatTime(s.targetMs / 1000)} / ${formatTime(s.durationMs / 1000)}", style = PhoneTypography.sectionTitle.copy(fontSize = 17.sp), color = Color.White)
        PhoneText((if (diff >= 0) "+" else "-") + formatTime(abs(diff)), style = PhoneTypography.meta, color = LocalAccent.current)
        s.chapter?.let { PhoneText(it, style = PhoneTypography.meta, color = Color(0xCCFFFFFF), maxLines = 1) }
    }
}

/**
 * Every stage gesture of the iOS player: taps follow [longStageTap] (the 暂停手势 tap plays or pauses, a double
 * tap at either side seeks 10 s), a press held 300 ms plays 2×, a horizontal pan scrubs, the left and right edges' vertical
 * pans set brightness and volume, and the middle's vertical swipe enters, leaves or closes.
 */
@Composable
private fun BoxScope.StageGestureLayer(
    pb: PlaybackController,
    live: Boolean,
    fullscreen: Boolean,
    tapToPause: TapToPause,
    onTap: (StageTap) -> Unit,
    onSwipe: (StageSwipe) -> Unit,
    onScrub: (ScrubState?) -> Unit,
    onTick: () -> Unit,
    onLongPress: () -> Unit,
) {
    val density = LocalDensity.current
    val tap by rememberUpdatedState(onTap)
    val mode by rememberUpdatedState(tapToPause)
    val swipe by rememberUpdatedState(onSwipe)
    val scrubTo by rememberUpdatedState(onScrub)
    val tick by rememberUpdatedState(onTick)
    val press by rememberUpdatedState(onLongPress)
    val isFullscreen by rememberUpdatedState(fullscreen)
    var ripple by remember { mutableStateOf<Pair<Int, Int>?>(null) } // (delta, serial)
    val meters = rememberStageMeters()
    val sessionId = pb.session?.sessionId
    Box(
        Modifier.matchParentSize().pointerInput(sessionId, live) {
            awaitEachGesture {
                val down = awaitFirstDown(requireUnconsumed = false)
                val w = size.width.toFloat().coerceAtLeast(1f)
                val h = size.height.toFloat().coerceAtLeast(1f)
                val xf = down.position.x / w
                var outcome = 0 // 0 = held, 1 = moved, 2 = lifted
                val moved = withTimeoutOrNull(LONG_PRESS_BOOST_MS) {
                    awaitTouchSlopOrCancellation(down.id) { change, _ -> change.consume() }.also { outcome = if (it != null) 1 else 2 }
                }
                when (outcome) {
                    0 -> {
                        // Held still: a temporary 2× on video, nothing on live.
                        val boost = !live && pb.session?.isLive == false
                        if (boost) {
                            press()
                            pb.boost(true)
                        }
                        try {
                            do {
                                val event = awaitPointerEvent()
                                event.changes.forEach { it.consume() }
                            } while (event.changes.any { it.pressed })
                        } finally {
                            if (boost) pb.boost(false)
                        }
                    }
                    2 -> {
                        val delta = if (live) 0 else doubleTapSeekDelta(xf)
                        val single = longStageTap(double = false, mode, delta)
                        val double = longStageTap(double = true, mode, delta)
                        if (double == StageTap.NONE) {
                            tap(single)
                            return@awaitEachGesture
                        }
                        val second = withTimeoutOrNull(viewConfiguration.doubleTapTimeoutMillis) { awaitFirstDown(requireUnconsumed = false) }
                        if (second == null) {
                            tap(single)
                            return@awaitEachGesture
                        }
                        second.consume()
                        if (double != StageTap.SEEK) {
                            tap(double)
                            return@awaitEachGesture
                        }
                        pb.seekBy(delta)
                        ripple = delta to ((ripple?.second ?: 0) + 1)
                        tick()
                    }
                    else -> {
                        val first = moved ?: return@awaitEachGesture
                        val start = first.position - down.position
                        when (classifyStagePan(start.x, start.y, xf, live || pb.session?.isLive != false)) {
                            StagePan.SCRUB -> {
                                val duration = pb.durationMs()
                                if (duration <= 0) return@awaitEachGesture
                                val startMs = pb.positionMs()
                                val span = stageScrubSpanMs(duration)
                                val chapters = pb.session?.chapters.orEmpty()
                                var lastChapter = chapters.activeChapterIndex(startMs)
                                fun stateAt(dx: Float): ScrubState {
                                    val target = (startMs + (dx / w * span).toLong()).coerceIn(0L, duration)
                                    val idx = chapters.activeChapterIndex(target)
                                    if (idx != lastChapter) {
                                        lastChapter = idx
                                        if (idx >= 0) tick()
                                    }
                                    return ScrubState(startMs, target, duration, chapters.getOrNull(idx)?.title)
                                }
                                var current = stateAt(start.x)
                                scrubTo(current)
                                try {
                                    val done = drag(first.id) {
                                        current = stateAt(it.position.x - down.position.x)
                                        scrubTo(current)
                                        it.consume()
                                    }
                                    if (done) pb.seekTo(current.targetMs)
                                } finally {
                                    scrubTo(null)
                                }
                            }
                            StagePan.BRIGHTNESS, StagePan.VOLUME -> {
                                val pan = meters.begin(if (xf < 0.5f) MeterKind.BRIGHTNESS else MeterKind.VOLUME, h)
                                pan.move(start.y)
                                try {
                                    drag(first.id) {
                                        pan.move(it.position.y - down.position.y)
                                        it.consume()
                                    }
                                } finally {
                                    pan.end()
                                }
                            }
                            StagePan.VERTICAL -> {
                                var dy = start.y
                                val done = drag(first.id) {
                                    dy = it.position.y - down.position.y
                                    it.consume()
                                }
                                if (done) swipe(stageSwipeFor(isFullscreen, with(density) { dy.toDp().value }))
                            }
                            StagePan.NONE -> drag(first.id) { it.consume() }
                        }
                    }
                }
            }
        },
    )
    ripple?.let { (delta, serial) ->
        LaunchedEffect(serial) {
            delay(650)
            ripple = null
        }
        Box(
            Modifier.align(if (delta < 0) Alignment.CenterStart else Alignment.CenterEnd)
                .padding(horizontal = 28.dp)
                .size(84.dp).clip(CircleShape).background(Color(0x40FFFFFF)),
            contentAlignment = Alignment.Center,
        ) {
            PhoneText(if (delta < 0) "« ${-delta}s" else "${delta}s »", style = PhoneTypography.label, color = Color.White)
        }
    }
    meters.shown?.let { (kind, value) -> MeterPill(kind, value, Modifier.align(Alignment.TopCenter).padding(top = 40.dp)) }
}

// ---------------------------------------------------------------- HUD

@Composable
private fun StageIconButton(icon: ImageVector, description: String, onClick: () -> Unit, modifier: Modifier = Modifier) {
    Box(
        modifier.size(40.dp).clip(CircleShape).clickable(onClick = onClick).semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        PhoneIcon(icon, null, Modifier.size(20.dp), tint = Color.White)
    }
}

@Composable
private fun StageTextButton(label: String, onClick: () -> Unit, active: Boolean = false) {
    PhoneText(
        label, style = PhoneTypography.label, color = if (active) LocalAccent.current else Color.White, maxLines = 1,
        modifier = Modifier.clip(CircleShape).clickable(onClick = onClick).padding(horizontal = 10.dp, vertical = 8.dp),
    )
}

@Composable
private fun StageTopBar(
    vm: AppViewModel,
    session: PlaySession?,
    card: MediaCard?,
    live: Boolean,
    fullscreen: Boolean,
    showGridToggle: Boolean,
    grid: LiveGridMode,
    showPip: Boolean,
    onBack: () -> Unit,
    onGrid: () -> Unit,
    onPip: () -> Unit,
    onMore: () -> Unit,
    modifier: Modifier,
) {
    val insets = if (fullscreen) Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal)) else Modifier
    Row(
        modifier.fillMaxWidth()
            .background(Brush.verticalGradient(listOf(Color(0x99000000), Color.Transparent)))
            .then(insets)
            .padding(horizontal = 4.dp, vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        StageIconButton(PhoneIcons.ArrowLeft, if (fullscreen) "退出全屏" else "返回", onBack)
        val title = session?.title ?: card?.title.orEmpty()
        PhoneText(
            title, Modifier.weight(1f).padding(horizontal = 4.dp),
            style = PhoneTypography.label.copy(fontWeight = FontWeight.SemiBold, fontSize = if (fullscreen) 15.sp else 13.sp),
            color = Color.White, maxLines = 1,
        )
        if (fullscreen && session != null) {
            val pill = when {
                live -> "LIVE"
                session.episodes.size > 1 -> session.episodes.firstOrNull { it.index == session.currentEpisodeIndex }?.title?.ifBlank { null }
                    ?: "第${session.currentEpisodeIndex + 1}集"
                else -> null
            }
            pill?.let {
                PhoneText(
                    it, style = PhoneTypography.badge, color = Color.White, maxLines = 1,
                    modifier = Modifier.padding(end = 6.dp).background(if (live) Color(0xFF30D158) else Color(0x2EFFFFFF), CircleShape).padding(horizontal = 8.dp, vertical = 3.dp),
                )
            }
        }
        if (showGridToggle) StageIconButton(PhoneIcons.Grid, "多屏直播：${grid.label}", onGrid)
        if (showPip) PipButton(onPip)
        StageIconButton(PhoneIcons.More, "更多", onMore)
    }
}

@Composable
private fun StageBottomBar(
    vm: AppViewModel,
    s: PlaySession,
    position: State<Long>,
    fullscreen: Boolean,
    onPreview: (Long?) -> Unit,
    onFullscreen: () -> Unit,
    onPicker: (LongPickerTab) -> Unit,
    onSpeed: () -> Unit,
    onPoke: () -> Unit,
    modifier: Modifier,
) {
    val pb = vm.playback
    val insets = if (fullscreen) Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal)) else Modifier
    var preview by remember { mutableStateOf<Long?>(null) }
    val shown = preview ?: position.value
    val duration = pb.durationMs()
    val time = if (s.isLive) "LIVE · 实时直连" else "${formatTime(shown / 1000)}/${formatTime(duration / 1000)}"
    val playIcon = if (pb.isPlaying) PhoneIcons.Pause else PhoneIcons.Play
    val play = { pb.togglePlayPause(); onPoke() }
    val scrubber: @Composable (Modifier) -> Unit = { mod ->
        val segments = if (vm.youtubeSponsorBlock) s.skipSegments else emptyList()
        if (s.isLive) Spacer(mod) else StageScrubber(shown, duration, s, segments, { preview = it; onPreview(it) }, { pb.seekTo(it); onPoke() }, mod)
    }
    Column(
        modifier.fillMaxWidth()
            .background(Brush.verticalGradient(listOf(Color.Transparent, Color(0xB3000000))))
            .then(insets)
            .padding(horizontal = 4.dp, vertical = 2.dp),
    ) {
        if (!fullscreen) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                StageIconButton(playIcon, if (pb.isPlaying) "暂停" else "播放", play)
                scrubber(Modifier.weight(1f))
                PhoneText(time, style = PhoneTypography.meta.copy(fontFeatureSettings = "tnum"), color = Color.White, maxLines = 1, modifier = Modifier.padding(horizontal = 4.dp))
                StageIconButton(PhoneIcons.Maximize, "全屏", onFullscreen)
            }
            return@Column
        }
        Row(Modifier.padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            scrubber(Modifier.weight(1f))
            PhoneText(time, style = PhoneTypography.meta.copy(fontFeatureSettings = "tnum"), color = Color.White, maxLines = 1, modifier = Modifier.padding(start = 8.dp))
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            StageIconButton(playIcon, if (pb.isPlaying) "暂停" else "播放", play)
            if (s.episodes.size > 1) StageIconButton(PhoneIcons.SkipForward, "下一集", { playNextEpisode(vm, s); onPoke() })
            Spacer(Modifier.weight(1f))
            if (s.danmaku.supported) {
                StageTextButton(if (vm.settings.danmakuEnabled) "弹 开" else "弹 关", { vm.updateSettings { it.copy(danmakuEnabled = !it.danmakuEnabled) }; onPoke() }, vm.settings.danmakuEnabled)
            }
            if (s.qualities.isNotEmpty() || s.routes.size > 1) {
                StageTextButton(s.qualities.firstOrNull { it.active }?.label ?: "画质", { onPicker(LongPickerTab.QUALITY) })
            }
            if (!s.isLive) StageTextButton(if (pb.speed == 1f) "倍速" else "${pb.speed}x", onSpeed, pb.speed != 1f)
            if (s.episodes.size > 1) StageTextButton("选集", { onPicker(LongPickerTab.EPISODES) })
            StageIconButton(PhoneIcons.Maximize, "退出全屏", onFullscreen)
        }
    }
}

/** The HUD's seek bar with chapter ticks: a press jumps, a drag previews, lifting seeks. */
@Composable
private fun StageScrubber(
    positionMs: Long, durationMs: Long, s: PlaySession, segments: List<SkipSegment>,
    onPreview: (Long?) -> Unit, onSeek: (Long) -> Unit, modifier: Modifier,
) {
    val accent = LocalAccent.current
    val fraction = (positionMs.toFloat() / durationMs.coerceAtLeast(1)).coerceIn(0f, 1f)
    Canvas(
        modifier.height(36.dp)
            .semantics {
                contentDescription = "播放进度"
                progressBarRangeInfo = ProgressBarRangeInfo(fraction, 0f..1f)
                if (durationMs > 0) setProgress {
                    onSeek(touchSeekPosition(it, durationMs))
                    true
                }
            }
            .seekBarInput(durationMs, 8.dp, onPreview, onSeek),
    ) {
        val inset = 8.dp.toPx()
        val thick = 3.dp.toPx()
        val top = center.y - thick / 2
        val track = size.width - inset * 2
        drawRoundRect(Color(0x55FFFFFF), Offset(inset, top), Size(track, thick), CornerRadius(thick / 2))
        drawRoundRect(accent, Offset(inset, top), Size(track * fraction, thick), CornerRadius(thick / 2))
        drawSkipSegments(segments, durationMs, thick, inset)
        drawChapterMarks(s.chapters, durationMs, inset)
        drawCircle(accent, 6.dp.toPx(), Offset(inset + track * fraction, center.y))
    }
}

private fun playNextEpisode(vm: AppViewModel, s: PlaySession) {
    val pos = s.episodes.indexOfFirst { it.index == s.currentEpisodeIndex }
    val next = s.episodes.getOrNull(pos + 1) ?: return vm.showToast("已是最后一集")
    vm.playEpisode(next.index)
    vm.showToast("已切换至 ${next.title.ifBlank { "第${pos + 2}集" }}")
}

// ---------------------------------------------------------------- live grid

@Composable
private fun LiveGrid(vm: AppViewModel, pool: MultiLivePlayerPool, onAdd: () -> Unit, onActiveTap: () -> Unit) {
    val pb = vm.playback
    val main = pb.session
    val slots = pool.mode.rooms
    @Composable
    fun cell(index: Int, modifier: Modifier) {
        val active = pool.activeIndex == index
        val accent = LocalAccent.current
        val tile = pool.tiles.getOrNull(index - 1)
        Box(
            modifier.fillMaxSize().background(Color.Black)
                .border(if (active) 2.dp else 0.dp, if (active) accent else Color.Transparent)
                .clickable {
                    when {
                        index == 0 || tile != null -> if (active) onActiveTap() else {
                            pool.focus(index)
                            val name = if (index == 0) main?.author?.ifBlank { main.title } else tile?.card?.let { it.author.ifBlank { it.title } }
                            vm.showToast("主声道已切换：${name.orEmpty()}")
                        }
                        else -> onAdd()
                    }
                }
                .semantics { selected = active },
        ) {
            when {
                index == 0 -> TouchPlayerSurface(pb, Modifier.fillMaxSize())
                tile != null -> TileContent(pool, tile)
                else -> PhoneText("+ 添加直播间", Modifier.align(Alignment.Center), style = PhoneTypography.caption, color = Color(0xCCFFFFFF))
            }
            val label = if (index == 0) main?.let { it.author.ifBlank { it.title } } else tile?.card?.let { it.author.ifBlank { it.title } }
            label?.takeIf { it.isNotBlank() }?.let {
                PhoneText(
                    it, style = PhoneTypography.badge, color = Color.White, maxLines = 1,
                    modifier = Modifier.align(Alignment.BottomStart).padding(4.dp).background(Color(0x99000000), RoundedCornerShape(4.dp)).padding(horizontal = 5.dp, vertical = 1.dp),
                )
            }
        }
    }
    if (pool.mode == LiveGridMode.QUAD_2X2) {
        Column(Modifier.fillMaxSize(), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            for (r in 0 until 2) Row(Modifier.weight(1f).fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                for (c in 0 until 2) cell(r * 2 + c, Modifier.weight(1f))
            }
        }
    } else {
        Row(Modifier.fillMaxSize(), horizontalArrangement = Arrangement.spacedBy(2.dp)) {
            cell(0, Modifier.weight(0.65f))
            Column(Modifier.weight(0.35f).fillMaxHeight(), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                for (i in 1 until slots) cell(i, Modifier.weight(1f))
            }
        }
    }
}

@Composable
private fun BoxScope.TileContent(pool: MultiLivePlayerPool, tile: LiveTile) {
    TilePlayerSurface(tile.player, Modifier.fillMaxSize())
    when {
        tile.error != null -> PhoneText(
            tile.error.orEmpty(), style = PhoneTypography.meta, color = Color.White,
            modifier = Modifier.align(Alignment.Center).clip(CircleShape).background(Color(0x99000000)).clickable { pool.retry(tile) }.padding(horizontal = 10.dp, vertical = 4.dp),
        )
        tile.player == null -> PhoneText("连接中…", Modifier.align(Alignment.Center), style = PhoneTypography.meta, color = Color(0xCCFFFFFF))
    }
}

@OptIn(UnstableApi::class)
@Composable
private fun TilePlayerSurface(player: Player?, modifier: Modifier) {
    AndroidView(
        factory = { ctx ->
            PlayerView(ctx).apply {
                useController = false
                resizeMode = AspectRatioFrameLayout.RESIZE_MODE_FIT
                setShutterBackgroundColor(android.graphics.Color.TRANSPARENT)
            }
        },
        modifier = modifier,
        onRelease = { it.player = null },
        update = { if (it.player !== player) it.player = player },
    )
}

// ---------------------------------------------------------------- lower panel

@Composable
private fun LowerPanel(
    vm: AppViewModel,
    session: PlaySession?,
    detail: Detail?,
    card: MediaCard?,
    host: OverviewHost,
    comments: CommentsController?,
    position: State<Long>,
    onDanmakuSettings: () -> Unit,
    modifier: Modifier,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val panelBg = if (tokens.isDark) tokens.canvas else tokens.surface
    val tabs = phoneLongTabs(session)
    val pager = rememberPagerState { tabs.size }
    val scope = rememberCoroutineScope()
    Column(modifier.fillMaxWidth().background(panelBg).navigationBarsPadding().testTag(LONG_PANEL_TAG)) {
        Row(
            Modifier.fillMaxWidth().height(44.dp).padding(start = 16.dp, end = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(Modifier.fillMaxHeight(), horizontalArrangement = Arrangement.spacedBy(24.dp), verticalAlignment = Alignment.CenterVertically) {
                tabs.forEachIndexed { i, tab ->
                    val selected = pager.currentPage == i
                    val count = if (tab == LongPanelTab.COMMENTS) {
                        maxOf(comments?.countFor(comments.activeScope) ?: 0L, session?.actions?.commentCount ?: 0L)
                    } else 0L
                    val color = if (selected) accent else tokens.textSecondary
                    val weight = if (selected) FontWeight.SemiBold else FontWeight.Medium
                    Box(
                        Modifier.fillMaxHeight()
                            .clickable { scope.launch { pager.animateScrollToPage(i) } }
                            .semantics { this.selected = selected },
                        contentAlignment = Alignment.Center,
                    ) {
                        if (tab == LongPanelTab.COMMENTS && count > 0) {
                            val text = buildAnnotatedString {
                                withStyle(SpanStyle(color = color, fontSize = 15.sp, fontWeight = weight)) {
                                    append("评论")
                                }
                                withStyle(SpanStyle(color = color.copy(alpha = if (selected) 0.9f else 0.75f), fontSize = 12.5.sp, fontWeight = FontWeight.Medium)) {
                                    append(" ${compactCount(count)}")
                                }
                            }
                            androidx.compose.foundation.text.BasicText(
                                text = text,
                                style = PhoneTypography.label.copy(fontFeatureSettings = "tnum"),
                                maxLines = 1,
                            )
                        } else {
                            PhoneText(
                                tab.label,
                                maxLines = 1,
                                style = PhoneTypography.label.copy(fontSize = 15.sp, fontWeight = weight),
                                color = color,
                            )
                        }
                        if (selected) {
                            Box(
                                Modifier.align(Alignment.BottomCenter)
                                    .padding(bottom = 1.dp)
                                    .size(width = 24.dp, height = 2.5.dp)
                                    .clip(CircleShape)
                                    .background(accent),
                            )
                        }
                    }
                }
            }
            Spacer(Modifier.weight(1f))
            if (session?.danmaku?.supported == true) DanmakuPill(vm, onDanmakuSettings)
        }
        PhoneHairlineDivider(Modifier)
        HorizontalPager(pager, Modifier.weight(1f).fillMaxWidth(), key = { tabs[it] }) { page ->
            when (tabs[page]) {
                LongPanelTab.OVERVIEW -> if (session != null) {
                    PhoneLongOverviewTab(vm, session, detail, card, host, { position.value }, Modifier.fillMaxSize().padding(top = 12.dp))
                } else {
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        PhoneText("正在加载…", style = PhoneTypography.caption, color = tokens.textTertiary)
                    }
                }
                LongPanelTab.COMMENTS -> comments?.let { PhoneCommentsInlineContent(it, vm.client, Modifier.fillMaxSize(), vm::startVerification) }
                LongPanelTab.CHAT -> Column(Modifier.fillMaxSize()) {
                    Box(Modifier.weight(1f).fillMaxWidth()) { LiveChat(vm) }
                    if (session != null) {
                        LiveCommentBar(
                            vm, session, onVideo = false,
                            onSent = { vm.playback.echoLiveComment(session.sessionId, it) },
                            modifier = Modifier.fillMaxWidth().imePadding().padding(horizontal = 12.dp, vertical = 8.dp),
                        )
                    }
                }
            }
        }
    }
}

/** Bilibili's 弹幕 pill beside the tabs: the words toggle danmaku, the badge opens its settings. */
@Composable
private fun DanmakuPill(vm: AppViewModel, onSettings: () -> Unit) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val on = vm.settings.danmakuEnabled
    Row(
        Modifier.height(28.dp).clip(RoundedCornerShape(14.dp)).background(tokens.well).border(0.5.dp, tokens.hairline, RoundedCornerShape(14.dp)),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PhoneText(
            if (on) "弹幕已开" else "弹幕已关", style = PhoneTypography.meta.copy(fontSize = 12.sp), color = if (on) tokens.textSecondary else tokens.textTertiary,
            modifier = Modifier.clickable { vm.updateSettings { it.copy(danmakuEnabled = !it.danmakuEnabled) } }
                .semantics { contentDescription = if (on) "弹幕已开启，点击关闭" else "弹幕已关闭，点击开启" }
                .padding(start = 12.dp, end = 8.dp, top = 4.dp, bottom = 4.dp),
        )
        Box(Modifier.width(0.5.dp).height(13.dp).background(tokens.hairlineStrong))
        Box(
            Modifier.clickable(onClick = onSettings).semantics { contentDescription = "弹幕设置" }.padding(start = 8.dp, end = 10.dp),
            contentAlignment = Alignment.Center,
        ) {
            Box(
                Modifier.border(1.2.dp, if (on) tokens.textPrimary else tokens.textTertiary, RoundedCornerShape(4.dp))
                    .padding(horizontal = 3.dp, vertical = 0.5.dp),
                contentAlignment = Alignment.Center,
            ) {
                PhoneText("弹", style = PhoneTypography.badge.copy(fontSize = 10.sp), color = if (on) tokens.textPrimary else tokens.textTertiary)
            }
            if (on) {
                Box(
                    Modifier.align(Alignment.BottomEnd)
                        .offset(x = 2.dp, y = 2.dp)
                        .size(7.dp)
                        .clip(CircleShape)
                        .background(accent),
                )
            }
        }
    }
}

/** The live room's chat, newest at the bottom; it follows new lines unless scrolled up to read. */
@Composable
private fun LiveChat(vm: AppViewModel) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val items = vm.playback.liveChatItems
    val list = rememberLazyListState()
    LaunchedEffect(items.size) {
        val last = list.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: -1
        if (items.isNotEmpty() && last >= list.layoutInfo.totalItemsCount - 3) list.animateScrollToItem(items.lastIndex)
    }
    if (items.isEmpty()) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            PhoneText(
                if (vm.settings.danmakuEnabled) "还没有新弹幕，直播间的聊天会实时出现在这里" else "弹幕已关闭，打开后显示直播间实时弹幕",
                style = PhoneTypography.caption, color = tokens.textTertiary, modifier = Modifier.padding(24.dp),
            )
        }
        return
    }
    LazyColumn(Modifier.fillMaxSize(), state = list, contentPadding = PaddingValues(12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        itemsIndexed(items) { _, item ->
            Row(
                Modifier.clip(RoundedCornerShape(MyDouyinRadius.control)).background(tokens.surfaceElevated).padding(horizontal = 10.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                if (item.badge.isNotBlank()) {
                    PhoneText(item.badge, style = PhoneTypography.badge, color = Color.White, maxLines = 1, modifier = Modifier.background(accent, RoundedCornerShape(4.dp)).padding(horizontal = 4.dp))
                }
                if (item.user.isNotBlank()) PhoneText("${item.user}：", style = PhoneTypography.caption, color = accent, maxLines = 1)
                PhoneText(item.text, style = PhoneTypography.caption, color = tokens.textPrimary)
            }
        }
    }
}

// ---------------------------------------------------------------- sheets

/** The ⋯ sheet: every playback setting, plus download, share and the cover. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun MoreSheet(vm: AppViewModel, s: PlaySession, card: MediaCard?, onOpen: (LongSheet) -> Unit, onDismiss: () -> Unit) {
    val context = LocalContext.current
    PhoneBottomSheet(onDismiss = onDismiss) {
        val close: () -> Unit = { dismiss() }
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 4.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            PhoneText("播放设置", style = PhoneTypography.sheetTitle)
            val pickers = longPickerTabs(s)
            if (pickers.isNotEmpty()) FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (LongPickerTab.QUALITY in pickers) PhoneSecondaryButton(
                    listOfNotNull(s.qualities.firstOrNull { it.active }?.label, s.routes.firstOrNull { it.active }?.name).joinToString(" · ").ifBlank { "画质与线路" },
                    { onOpen(LongSheet.Picker(LongPickerTab.QUALITY)) }, leadingIcon = PhoneIcons.Sliders,
                )
                if (LongPickerTab.EPISODES in pickers) PhoneSecondaryButton("选集 (${s.episodes.size})", { onOpen(LongSheet.Picker(LongPickerTab.EPISODES)) }, leadingIcon = PhoneIcons.ListIcon)
            }
            if (!s.isLive) SpeedSection(vm)
            if (s.subtitles.isNotEmpty()) SubtitleSection(vm, s)
            if (s.danmaku.supported) DanmakuSection(vm)
            if (!s.isLive) SwitchRow("自动连播", "播完自动播放下一集", vm.settings.autoplayNext) { on -> vm.updateSettings { it.copy(autoplayNext = on) } }
            if (s.skipIntroSec > 0 || s.skipOutroSec > 0) SwitchRow("跳过片头片尾", "片头 ${s.skipIntroSec}s · 片尾 ${s.skipOutroSec}s", vm.settings.skipIntroOutro) { on ->
                vm.updateSettings { it.copy(skipIntroOutro = on) }
            }
            SwitchRow("后台听视频", "锁屏或切到后台时继续播放声音", vm.playback.backgroundVideoAudio) { on ->
                vm.playback.backgroundVideoAudio = on
                vm.showToast(if (on) "已开启后台听视频（锁屏/切后台继续播放声音）" else "已关闭后台听视频")
            }
            SectionLabel(if (vm.sleepTimer.state.isActive) sleepTimerButtonLabel(vm.sleepTimer.state) else "定时关闭")
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                SleepTimerPreset.entries.forEach { preset ->
                    PhoneChip(preset.label, vm.sleepTimer.state.activePreset == preset, { vm.selectSleepTimer(preset) })
                }
            }
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (!s.isLive) PhoneSecondaryButton("离线下载", { enqueueLongDownload(vm, s, card); close() }, leadingIcon = PhoneIcons.Download)
                PhoneSecondaryButton("分享", { shareSession(context, s, card); close() }, leadingIcon = PhoneIcons.Share)
                if (s.cover.isNotBlank()) PhoneSecondaryButton("下载封面", { vm.downloadCover(vm.sessionCoverUrl(s)); close() }, leadingIcon = PhoneIcons.Download)
            }
            Spacer(Modifier.height(8.dp))
        }
    }
}

@Composable
private fun SettingsSheet(vm: AppViewModel, s: PlaySession, section: SettingsSection, onDismiss: () -> Unit) {
    PhoneBottomSheet(onDismiss = onDismiss) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            when (section) {
                SettingsSection.SPEED -> SpeedSection(vm)
                SettingsSection.SUBTITLES -> if (s.subtitles.isEmpty()) {
                    PhoneText("这个视频没有字幕", style = PhoneTypography.caption, color = MyDouyinColors.current.textSecondary)
                } else SubtitleSection(vm, s)
                SettingsSection.DANMAKU -> DanmakuSection(vm)
            }
            Spacer(Modifier.height(8.dp))
        }
    }
}

@Composable
private fun SectionLabel(text: String) {
    PhoneText(text, style = PhoneTypography.label.copy(fontWeight = FontWeight.SemiBold))
}

@Composable
private fun SwitchRow(title: String, subtitle: String, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            PhoneText(title, style = PhoneTypography.label)
            PhoneText(subtitle, style = PhoneTypography.meta, color = MyDouyinColors.current.textTertiary)
        }
        PhoneSwitch(checked, onChange)
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SpeedSection(vm: AppViewModel) {
    val pb = vm.playback
    SectionLabel("倍速")
    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        PlaybackController.SPEEDS.forEach { sp -> PhoneChip("${sp}x", pb.speed == sp, { pb.setPlaybackSpeed(sp) }) }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SubtitleSection(vm: AppViewModel, s: PlaySession) {
    val pb = vm.playback
    SectionLabel("字幕")
    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        PhoneChip("关闭", pb.subtitleId == null, { vm.updateSettings { it.copy(subtitlesEnabled = false) }; pb.selectSubtitle(null) })
        s.subtitles.forEach { t ->
            PhoneChip(t.label, pb.subtitleId == t.id, { vm.updateSettings { it.copy(subtitlesEnabled = true) }; pb.selectSubtitle(t) })
        }
    }
    SwitchRow("双语字幕", "有译文的字幕同时显示原文与译文", vm.settings.subtitlesBilingual) { on -> vm.updateSettings { it.copy(subtitlesBilingual = on) } }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun DanmakuSection(vm: AppViewModel) {
    val settings = vm.settings
    SwitchRow("弹幕", if (settings.danmakuBlock.isEmpty()) "显示视频弹幕" else "已屏蔽 ${settings.danmakuBlock.size} 个关键词", settings.danmakuEnabled) { on ->
        vm.updateSettings { it.copy(danmakuEnabled = on) }
    }
    if (!settings.danmakuEnabled) return
    @Composable
    fun row(label: String, options: List<Pair<Float, String>>, current: Float, set: (Float) -> Unit) {
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            PhoneText(label, style = PhoneTypography.meta, color = MyDouyinColors.current.textSecondary)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                options.forEach { (v, l) -> PhoneChip(l, current == v, { set(v) }) }
            }
        }
    }
    row("密度", listOf(0.3f to "稀疏", 0.6f to "适中", 1f to "密集"), settings.danmakuDensity) { d -> vm.updateSettings { it.copy(danmakuDensity = d) } }
    row("显示区域", listOf(0.25f to "1/4", 0.35f to "1/3", 0.5f to "半屏", 1f to "全屏"), settings.danmakuArea) { a -> vm.updateSettings { it.copy(danmakuArea = a) } }
    row("字号", listOf(0.8f to "小", 1f to "标准", 1.2f to "大"), settings.danmakuFontScale) { f -> vm.updateSettings { it.copy(danmakuFontScale = f) } }
    row("不透明度", listOf(0.5f to "50%", 0.85f to "85%", 1f to "100%"), settings.danmakuOpacity) { o -> vm.updateSettings { it.copy(danmakuOpacity = o) } }
}

/** Live channels: switches the main room, or with [addToGrid] adds one beside it. */
@Composable
private fun ChannelsSheet(vm: AppViewModel, addToGrid: Boolean, onAddRoom: (MediaCard) -> Boolean, onDismiss: () -> Unit) {
    val tokens = MyDouyinColors.current
    val live = vm.liveList
    PhoneBottomSheet(onDismiss = onDismiss, detent = 0.65f) {
        val close: () -> Unit = { dismiss() }
        PhoneText(if (addToGrid) "添加直播间" else "频道列表", Modifier.padding(horizontal = 16.dp, vertical = 4.dp), style = PhoneTypography.sheetTitle)
        if (live == null || live.flat.isEmpty()) {
            PhoneText("没有可切换的直播间", Modifier.padding(16.dp), style = PhoneTypography.caption, color = tokens.textSecondary)
            return@PhoneBottomSheet
        }
        val currentId = vm.playback.session?.id
        LazyColumn(Modifier.weight(1f).fillMaxWidth(), contentPadding = PaddingValues(bottom = 16.dp)) {
            var flat = 0
            live.groups.forEach { (group, cards) ->
                val offset = flat
                flat += cards.size
                if (live.groups.size > 1) item("g:$group:$offset") {
                    PhoneText(group.ifBlank { "全部" }, Modifier.padding(start = 16.dp, top = 12.dp, bottom = 4.dp), style = PhoneTypography.meta, color = tokens.textTertiary)
                }
                itemsIndexed(cards, key = { i, c -> "c:${offset + i}:${c.id}" }) { i, ch ->
                    val index = offset + i
                    val current = ch.id == currentId
                    Row(
                        Modifier.fillMaxWidth().clickable(enabled = !(addToGrid && current)) {
                            if (addToGrid) {
                                if (!onAddRoom(ch)) vm.showToast("这个直播间已在屏上或没有空位")
                            } else if (!current) {
                                vm.playLiveChannel(index)
                            }
                            close()
                        }.padding(horizontal = 16.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        PhoneText("${index + 1}", Modifier.width(28.dp), style = PhoneTypography.meta, color = tokens.textTertiary)
                        PhoneText(
                            listOf(ch.author, ch.title).filter { it.isNotBlank() }.distinct().joinToString(" · "),
                            Modifier.weight(1f), style = PhoneTypography.caption, maxLines = 1,
                            color = if (current) LocalAccent.current else tokens.textPrimary,
                        )
                        if (current) PhoneText("播放中", style = PhoneTypography.meta, color = LocalAccent.current)
                    }
                }
            }
        }
    }
}

// ---------------------------------------------------------------- actions

private fun shareSession(context: Context, s: PlaySession?, card: MediaCard?) {
    val source = s?.source ?: card?.source ?: return
    val id = card?.takeIf { it.source == source }?.id ?: s?.id ?: return
    val title = s?.title?.ifBlank { null } ?: card?.title.orEmpty()
    val link = when (source) {
        Mode.BILI -> if (s?.isLive == true) "" else "https://www.bilibili.com/video/$id"
        Mode.YOUTUBE -> "https://www.youtube.com/watch?v=$id"
        else -> ""
    }
    sharePlainText(context, listOf(title, link).filter { it.isNotBlank() }.joinToString("\n"))
}

private fun enqueueLongDownload(vm: AppViewModel, s: PlaySession, card: MediaCard?) {
    val core = vm.client ?: return vm.showToast("离线下载暂不可用")
    val r = vm.playback.request
    val request = DownloadRequest(
        source = s.source,
        id = r?.id ?: s.id,
        title = s.title.ifBlank { card?.title.orEmpty() },
        author = s.author.ifBlank { card?.author.orEmpty() },
        cover = s.cover.ifBlank { card?.cover.orEmpty() },
        aspect = if (s.isVertical) "9:16" else "16:9",
        routeId = r?.routeId.orEmpty(),
        episodeIndex = s.currentEpisodeIndex,
        episodeId = s.episodes.firstOrNull { it.index == s.currentEpisodeIndex }?.id.orEmpty(),
        quality = s.qualities.firstOrNull { it.active }?.id.orEmpty(),
    )
    vm.viewModelScope.launch {
        try {
            withContext(Dispatchers.IO) { core.enqueueDownload(request) }
            vm.showToast("已加入离线下载")
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            vm.showToast("加入离线下载失败，请稍后重试")
        }
    }
}
