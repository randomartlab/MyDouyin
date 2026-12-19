package dev.margbug.mydouyin.tv.ui.phone

import android.content.SharedPreferences
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.player.SlidePage
import dev.margbug.mydouyin.tv.player.slidePage
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.Cover
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import kotlinx.coroutines.delay

internal const val EPISODE_SLIDE_CARD_TAG = "episode-slide-card"
internal const val EPISODE_HINT_TAG = "episode-landing-hint"
internal const val EPISODE_HINT_MS = 1_400L
internal const val PREF_EPISODE_HAPTICS = "episodeSwitchHaptics"

/** One episode switch asked for by [AppViewModel.playEpisode]: drama [id]'s episode [index]. Each switch is its own hop. */
internal class EpisodeHop(val id: String, val index: Int)

/**
 * The 红果 binge's episode switches (#1069): the hop under way, which the stage slides to before its stream
 * resolves, and 切集触感反馈, on by default.
 */
@Stable
internal class EpisodeSwitchCue(private val prefs: SharedPreferences) {
    var hop by mutableStateOf<EpisodeHop?>(null)
        private set

    var haptics by mutableStateOf(prefs.getBoolean(PREF_EPISODE_HAPTICS, true))
        private set

    fun begin(id: String, index: Int) {
        hop = EpisodeHop(id, index)
    }

    /** Resolving anything but the hop's episode ends the hop: another title, or a retry of the episode it left. */
    fun resolving(request: PlayRequest) {
        val h = hop ?: return
        if (request.id != h.id || request.episodeIndex != h.index) hop = null
    }

    fun updateHaptics(on: Boolean) {
        haptics = on
        prefs.edit().putBoolean(PREF_EPISODE_HAPTICS, on).apply()
    }
}

/** The episode a hop is still loading, another one of the drama on screen; null once it opens or fails. */
internal fun pendingEpisode(session: PlaySession, hop: EpisodeHop?, switching: Boolean): Episode? {
    if (hop == null || !switching || hop.id != session.id || hop.index == session.currentEpisodeIndex) return null
    return session.episodes.firstOrNull { it.index == hop.index }
}

/** A drama's episodes as the stage's pages, on the one loading or else the one playing. */
internal fun episodeSlidePage(session: PlaySession, pending: Episode?): SlidePage? {
    val episodes = session.episodes
    val target = pending?.index ?: session.currentEpisodeIndex
    val at = episodes.indexOfFirst { it.index == target }
    if (at < 0) return null
    fun key(position: Int): String? = episodes.getOrNull(position)?.let { "${session.id}#${it.index}" }
    return SlidePage(at, key(at), ::key)
}

/** The short feed's pages: a drama opened on its own swipes through its episodes, any other feed through its queue. */
internal fun shortSlidePage(vm: AppViewModel): SlidePage? {
    val pb = vm.playback
    val session = pb.session
    if (vm.swipeStepsEpisodes && session != null) {
        return episodeSlidePage(session, pendingEpisode(session, vm.episodeSwitch.hop, pb.switching))
    }
    return vm.playbackQueue?.slidePage()
}

/**
 * An episode's page while it has no picture of its own (#1069): the drama's poster, cropped and dimmed so it
 * never stretches, with the episode's number, or 正在加载第 N 集 while it resolves.
 */
@Composable
internal fun EpisodeSlideCard(coverUrl: String, number: Int, loading: Boolean, modifier: Modifier) {
    Box(modifier.testTag(EPISODE_SLIDE_CARD_TAG).background(Color.Black), contentAlignment = Alignment.Center) {
        Cover(coverUrl, Modifier.fillMaxSize(), contentScale = ContentScale.Crop, alpha = 0.45f)
        if (loading) {
            TopPill("正在加载第 $number 集")
        } else {
            PhoneText(
                "第 $number 集",
                style = onVideo(PhoneTypography.label.copy(fontSize = 22.sp, fontWeight = FontWeight.Bold)),
            )
        }
    }
}

/**
 * Covers the stage from an episode hop until that episode draws its first frame, so a slide lands on the
 * episode asked for rather than on the last frame of the one before, then fades into the picture.
 */
@Composable
internal fun EpisodeLoadingCover(vm: AppViewModel, coverUrl: String, modifier: Modifier) {
    val pb = vm.playback
    val session = pb.session ?: return
    val hop = vm.episodeSwitch.hop
    val landed = hop != null && session.id == hop.id && session.currentEpisodeIndex == hop.index && pb.renderedFirstFrame
    var awaiting by remember(hop) { mutableStateOf(hop != null && !landed) }
    val done = hop == null || hop.id != session.id || landed || pb.error != null
    LaunchedEffect(hop, done) { if (done) awaiting = false }
    val number = hop?.let { h -> session.episodes.indexOfFirst { it.index == h.index } + 1 } ?: 0
    AnimatedVisibility(
        visible = awaiting && number > 0 && vm.swipeStepsEpisodes,
        modifier = modifier,
        enter = EnterTransition.None,
        exit = fadeOut(tween(EPISODE_COVER_FADE_MS)),
    ) {
        EpisodeSlideCard(coverUrl, number, loading = true, modifier = Modifier.fillMaxSize())
    }
}

private const val EPISODE_COVER_FADE_MS = 220

/**
 * 第 N 集 at the top edge as the binge lands on another episode, by a swipe, a pick or auto-play (#1069), with a
 * light tick unless 切集触感反馈 is off.
 */
@Composable
internal fun EpisodeLandingHint(vm: AppViewModel, modifier: Modifier) {
    val pb = vm.playback
    val session = pb.session
    val page = session?.takeIf { vm.swipeStepsEpisodes }?.let { episodeSlidePage(it, pendingEpisode(it, vm.episodeSwitch.hop, pb.switching)) }
    val seriesId = session?.id
    val number = page?.index?.plus(1)
    val haptics = LocalHapticFeedback.current
    var last by remember { mutableStateOf<Pair<String, Int>?>(null) }
    var label by remember { mutableIntStateOf(0) }
    var showing by remember { mutableStateOf(false) }
    var landings by remember { mutableIntStateOf(0) }
    LaunchedEffect(seriesId, number) {
        if (seriesId == null || number == null) {
            last = null
            return@LaunchedEffect
        }
        val previous = last
        last = seriesId to number
        if (previous == null || previous.first != seriesId || previous.second == number) return@LaunchedEffect
        label = number
        showing = true
        landings++
        if (vm.episodeSwitch.haptics) haptics.performHapticFeedback(HapticFeedbackType.SegmentTick)
    }
    LaunchedEffect(landings) {
        if (landings == 0) return@LaunchedEffect
        delay(EPISODE_HINT_MS)
        showing = false
    }
    AnimatedVisibility(
        visible = showing,
        modifier = modifier,
        enter = fadeIn(tween(160)) + slideInVertically(tween(160)) { -it / 2 },
        exit = fadeOut(tween(260)),
    ) {
        TopPill("第 $label 集", Modifier.testTag(EPISODE_HINT_TAG))
    }
}
