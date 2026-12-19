package dev.margbug.mydouyin.tv.ui.phone

import android.content.Context
import android.content.Intent
import androidx.activity.compose.BackHandler
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.spring
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.viewModelScope
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.DownloadRequest
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.player.Cue
import dev.margbug.mydouyin.tv.player.SubtitleParser
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.remote.UiIntent
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.Cover
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.designsystem.ArtworkMood
import dev.margbug.mydouyin.tv.ui.designsystem.CinemaColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSegmentedControl
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSlider
import dev.margbug.mydouyin.tv.ui.formatTime
import dev.margbug.mydouyin.tv.ui.sleepTimerSettingsSummary
import dev.margbug.mydouyin.tv.ui.theme.MyDouyinTvTheme
import dev.margbug.mydouyin.tv.ui.theme.accentOf
import dev.margbug.mydouyin.tv.ui.theme.onAccentInkOf
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** The audio player's three pages (iOS `AudioPlayerViewController`'s segmented control). */
internal enum class AudioPlayerTab(val label: String) { NOW_PLAYING("正在播放"), TRANSCRIPT("逐字文稿"), EPISODES("选集列表") }

/** The speeds the audio player offers (iOS: 0.75–2.0×). */
internal val AudioSpeeds = listOf(0.75f, 1f, 1.25f, 1.5f, 2f)

/** One transcript card: where it starts and what is said. */
internal data class TranscriptLine(val startMs: Long, val text: String)

/** Subtitle cues as transcript cards; blank cues are dropped. */
internal fun transcriptOf(cues: List<Cue>): List<TranscriptLine> =
    cues.mapNotNull { cue -> cue.lines.joinToString(" ").trim().takeIf { it.isNotEmpty() }?.let { TranscriptLine(cue.startMs, it) } }

/** The card being spoken at [positionMs]: the last one already started, or none before the first. */
internal fun activeTranscriptLine(lines: List<TranscriptLine>, positionMs: Long): Int =
    lines.indexOfLast { it.startMs <= positionMs }

/** Episodes whose title or number contains [query]; all of them for a blank query. */
internal fun filterEpisodes(episodes: List<Episode>, query: String): List<Episode> {
    val q = query.trim()
    if (q.isEmpty()) return episodes
    return episodes.filter { it.title.contains(q, ignoreCase = true) || (it.index + 1).toString() == q }
}

/**
 * Full-screen Ximalaya player on phones (iOS `AudioPlayerViewController`): a segmented 正在播放 |
 * 逐字文稿 | 选集列表 switcher over an ambient wash tinted by the album's artwork mood. 正在播放 has
 * the artwork springing between 0.86× (paused) and full size (playing), the scrubber, the 5-button
 * transport and speed / sleep timer / offline download / share; 逐字文稿 lists timestamped cards from
 * the episode's subtitles (a tap jumps there); 选集列表 searches the episodes. A failed stream shows
 * an error with 重试 over everything.
 */
@Composable
internal fun PhoneAudioPlayerScreen(
    vm: AppViewModel,
    session: PlaySession,
) {
    val pb = vm.playback
    val modeInfo = vm.modeInfo(Mode.XIMALAYA)
    val accent = accentOf(Mode.XIMALAYA, modeInfo, darkTheme = true)
    val onAccent = onAccentInkOf(Mode.XIMALAYA, darkTheme = true)
    val baseBg = CinemaColors.surface // #15161C
    val mood = remember(session.id) { ArtworkMood.of(session.id) }

    MyDouyinTvTheme(accent = accent, darkTheme = true, onAccent = onAccent) {
        var tab by rememberSaveable { mutableStateOf(AudioPlayerTab.NOW_PLAYING) }
        var speedSheet by remember { mutableStateOf(false) }
        var positionMs by remember(session.sessionId) { mutableLongStateOf(pb.positionMs()) }
        var durationMs by remember(session.sessionId) { mutableLongStateOf(pb.durationMs()) }
        var seekRevision by remember(session.sessionId) { mutableIntStateOf(0) }
        LaunchedEffect(session.sessionId, seekRevision) {
            while (true) {
                positionMs = pb.positionMs()
                durationMs = pb.durationMs()
                delay(250)
            }
        }
        fun seekTo(target: Long) {
            positionMs = target
            pb.seekTo(target)
            seekRevision++
        }
        // Back on another page returns to 正在播放 first, as the segmented control's root.
        BackHandler(enabled = tab != AudioPlayerTab.NOW_PLAYING) { tab = AudioPlayerTab.NOW_PLAYING }

        Box(Modifier.fillMaxSize().background(baseBg)) {
            Box(
                Modifier.fillMaxWidth().height(420.dp).background(
                    Brush.verticalGradient(
                        0.00f to mood.middle.copy(alpha = 0.85f),
                        0.45f to mood.start.copy(alpha = 0.55f),
                        1.00f to baseBg,
                    ),
                ),
            )
            Column(Modifier.fillMaxSize().statusBarsPadding().navigationBarsPadding()) {
                AudioTopBar(vm)
                PhoneSegmentedControl(
                    AudioPlayerTab.entries, tab, { it.label }, { tab = it },
                    Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 8.dp),
                )
                Box(Modifier.weight(1f).fillMaxWidth()) {
                    when (tab) {
                        AudioPlayerTab.NOW_PLAYING -> NowPlayingPane(
                            vm, session, accent, onAccent, positionMs, durationMs,
                            onSeek = ::seekTo,
                            onSpeed = { speedSheet = true },
                            onEpisodes = { tab = AudioPlayerTab.EPISODES },
                        )
                        AudioPlayerTab.TRANSCRIPT -> TranscriptPane(vm, session, accent, positionMs, onSeek = ::seekTo)
                        AudioPlayerTab.EPISODES -> EpisodesPane(vm, session, accent)
                    }
                }
            }
            pb.error?.let { message -> AudioErrorOverlay(message, accent, onAccent, vm::retryPlayback) }
            if (speedSheet) AudioSpeedSheet(pb.speed, accent, { pb.setPlaybackSpeed(it) }) { speedSheet = false }
        }
    }
}

@Composable
private fun AudioTopBar(vm: AppViewModel) {
    val tokens = MyDouyinColors.current
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        PhoneIconButton(
            icon = PhoneIcons.ChevronDown,
            contentDescription = "收起播放",
            onClick = vm::minimizeAudioPlayer,
            size = 40.dp,
            iconSize = 20.dp,
            containerColor = Color(0x1EFFFFFF),
            borderColor = Color(0x2BFFFFFF),
            tint = Color.White,
        )
        Row(
            Modifier.weight(1f, fill = false).padding(horizontal = 10.dp).clip(CircleShape)
                .background(Color(0x1AFFFFFF)).border(1.dp, Color(0x28FFFFFF), CircleShape)
                .padding(horizontal = 10.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            ModeIcon(
                mode = Mode.XIMALAYA,
                info = vm.modeInfo(Mode.XIMALAYA),
                apiBaseUrl = vm.client?.endpoint?.apiBaseUrl,
                modifier = Modifier.size(18.dp).clip(RoundedCornerShape(4.dp)),
            )
            Text(
                text = "喜马拉雅 · 后台播放中",
                style = MaterialTheme.typography.labelMedium.copy(fontSize = 12.sp, fontWeight = FontWeight.SemiBold),
                color = tokens.textPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        PhoneIconButton(
            icon = PhoneIcons.Close,
            contentDescription = "关闭播放",
            onClick = {
                vm.stopBackgroundAudio()
                if (vm.remote is RemoteState.LongPlayer) vm.intent(UiIntent.ClosePlayer)
            },
            size = 40.dp,
            iconSize = 18.dp,
            containerColor = Color(0x1EFFFFFF),
            borderColor = Color(0x2BFFFFFF),
            tint = Color.White,
        )
    }
}

@Composable
private fun NowPlayingPane(
    vm: AppViewModel,
    session: PlaySession,
    accent: Color,
    onAccent: Color,
    positionMs: Long,
    durationMs: Long,
    onSeek: (Long) -> Unit,
    onSpeed: () -> Unit,
    onEpisodes: () -> Unit,
) {
    val pb = vm.playback
    val tokens = MyDouyinColors.current
    val context = LocalContext.current
    val episodes = session.episodes
    val currentListPos = episodes.indexOfFirst { it.index == session.currentEpisodeIndex }
    val currentEp = episodes.getOrNull(currentListPos)
    val prevEp = if (currentListPos > 0) episodes[currentListPos - 1] else null
    val nextEp = if (currentListPos >= 0 && currentListPos < episodes.lastIndex) episodes[currentListPos + 1] else null
    val coverUrl = vm.sessionCoverUrl(session)
    val albumTitle = session.title.ifBlank { vm.playOrigin?.title.orEmpty() }.ifBlank { "喜马拉雅" }
    val episodeTitle = session.subtitle.ifBlank { currentEp?.title.orEmpty() }.takeIf { it != albumTitle }.orEmpty()
    val subtitleLine = listOf(session.author, episodeTitle).filter { it.isNotBlank() }.joinToString(" · ")
    val artScale by animateFloatAsState(
        if (pb.isPlaying) 1f else 0.86f,
        spring(dampingRatio = 0.62f, stiffness = 260f),
        label = "audioArtScale",
    )

    BoxWithConstraints(Modifier.fillMaxSize()) {
        val artSize = minOf(236.dp, (maxWidth - 72.dp).coerceAtLeast(156.dp), (maxHeight * 0.4f).coerceAtLeast(156.dp))
        Column(
            Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp, vertical = 10.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Spacer(Modifier.height(8.dp))
            val artShape = RoundedCornerShape(20.dp)
            Box(
                Modifier.size(artSize)
                    .graphicsLayer {
                        scaleX = artScale
                        scaleY = artScale
                    }
                    .shadow(20.dp, artShape, ambientColor = Color.Black, spotColor = Color.Black)
                    .clip(artShape)
                    .background(Brush.linearGradient(listOf(Color(0xFF3A1B14), Color(0xFF1A1214))))
                    .border(1.dp, Color(0x30FFFFFF), artShape),
                contentAlignment = Alignment.Center,
            ) {
                PhoneIcon(icon = PhoneIcons.Headphones, contentDescription = null, modifier = Modifier.size(56.dp), tint = accent.copy(alpha = 0.72f))
                if (coverUrl.isNotBlank()) Cover(url = coverUrl, modifier = Modifier.fillMaxSize())
            }
            Spacer(Modifier.height(22.dp))
            Text(
                text = albumTitle,
                style = MaterialTheme.typography.titleLarge.copy(fontSize = 20.sp, lineHeight = 26.sp, fontWeight = FontWeight.Bold),
                color = tokens.textPrimary,
                textAlign = TextAlign.Center,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp),
            )
            if (subtitleLine.isNotEmpty()) {
                Spacer(Modifier.height(6.dp))
                Text(
                    text = subtitleLine,
                    style = MaterialTheme.typography.bodyMedium.copy(fontSize = 13.5.sp),
                    color = tokens.textSecondary,
                    textAlign = TextAlign.Center,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp),
                )
            }
            Text(
                text = "专辑详情 ›",
                style = MaterialTheme.typography.labelMedium.copy(fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold),
                color = accent,
                modifier = Modifier.padding(top = 6.dp).clip(CircleShape)
                    .semantics { contentDescription = "查看专辑详情" }
                    .clickable(role = Role.Button, onClick = vm::openCurrentPlayerDetail)
                    .padding(horizontal = 10.dp, vertical = 4.dp),
            )
            if (pb.buffering) {
                Text(text = "缓冲中…", style = MaterialTheme.typography.labelSmall.copy(fontSize = 12.sp), color = accent)
            }
            Spacer(Modifier.height(16.dp))
            val fraction = if (durationMs > 0L) (positionMs.toFloat() / durationMs.toFloat()).coerceIn(0f, 1f) else 0f
            PhoneSlider(
                value = fraction,
                onValueChange = { next -> if (durationMs > 0L) onSeek((next * durationMs).toLong()) },
                accent = accent,
                trackColor = Color(0x33FFFFFF),
            )
            Row(Modifier.fillMaxWidth().padding(top = 2.dp), horizontalArrangement = Arrangement.SpaceBetween) {
                listOf(positionMs, durationMs).forEach { ms ->
                    Text(
                        text = formatTime(ms / 1000L),
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 12.sp, fontWeight = FontWeight.Medium, fontFeatureSettings = "tnum"),
                        color = tokens.textTertiary,
                    )
                }
            }
            Spacer(Modifier.height(18.dp))
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceEvenly, verticalAlignment = Alignment.CenterVertically) {
                AudioSeekTextButton("-15s", "快退 15 秒") { onSeek((positionMs - 15_000).coerceAtLeast(0)) }
                PhoneIconButton(
                    icon = PhoneIcons.SkipBack, contentDescription = "上一期",
                    onClick = { prevEp?.let { vm.playEpisode(it.index) } },
                    size = 44.dp, iconSize = 22.dp, containerColor = Color.Transparent, borderColor = Color.Transparent,
                    tint = if (prevEp != null) Color.White else Color(0x4DFFFFFF),
                )
                PhoneIconButton(
                    icon = if (pb.isPlaying) PhoneIcons.Pause else PhoneIcons.Play,
                    contentDescription = if (pb.isPlaying) "暂停" else "播放",
                    onClick = pb::togglePlayPause,
                    size = 64.dp, iconSize = 28.dp, containerColor = accent, borderColor = Color.Transparent, tint = onAccent,
                )
                PhoneIconButton(
                    icon = PhoneIcons.SkipForward, contentDescription = "下一期",
                    onClick = { nextEp?.let { vm.playEpisode(it.index) } },
                    size = 44.dp, iconSize = 22.dp, containerColor = Color.Transparent, borderColor = Color.Transparent,
                    tint = if (nextEp != null) Color.White else Color(0x4DFFFFFF),
                )
                AudioSeekTextButton("+30s", "快进 30 秒") {
                    onSeek(if (durationMs > 0) (positionMs + 30_000).coerceAtMost(durationMs) else positionMs + 30_000)
                }
            }
            Spacer(Modifier.height(24.dp))
            val sleepState = vm.sleepTimer.state
            val sleepSummary = sleepTimerSettingsSummary(sleepState, vm.sleepSettings)
            val timerOn = sleepState.isActive || vm.sleepSettings.daily
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                AudioUtilityPill(PhoneIcons.Sliders, "${pb.speed}x", pb.speed != 1f, accent, "播放倍速 ${pb.speed}x", onSpeed, Modifier.weight(1f))
                AudioUtilityPill(
                    PhoneIcons.Timer, if (sleepState.isActive) sleepSummary else "定时", timerOn, accent,
                    "定时关闭：$sleepSummary", vm::openSleepTimerModal, Modifier.weight(1f),
                )
                AudioUtilityPill(PhoneIcons.Download, "下载", false, accent, "离线下载这一期", { enqueueAudioDownload(vm, session) }, Modifier.weight(1f))
                AudioUtilityPill(PhoneIcons.Share, "分享", false, accent, "分享", { shareAudio(context, session, episodeTitle) }, Modifier.weight(1f))
            }
            if (episodes.isNotEmpty()) {
                Text(
                    text = "选集 · 共 ${episodes.size} 期 ›",
                    style = MaterialTheme.typography.labelMedium.copy(fontSize = 12.5.sp, fontFeatureSettings = "tnum"),
                    color = tokens.textSecondary,
                    modifier = Modifier.padding(top = 14.dp).clip(CircleShape)
                        .clickable(role = Role.Button, onClick = onEpisodes)
                        .padding(horizontal = 10.dp, vertical = 4.dp),
                )
            }
            Spacer(Modifier.height(12.dp))
        }
    }
}

/** The episode's subtitles as timestamped cards; a tap jumps playback there. */
@Composable
private fun TranscriptPane(vm: AppViewModel, session: PlaySession, accent: Color, positionMs: Long, onSeek: (Long) -> Unit) {
    val tokens = MyDouyinColors.current
    val track = session.subtitles.firstOrNull()
    var lines by remember(session.sessionId) { mutableStateOf<List<TranscriptLine>?>(if (track == null) emptyList() else null) }
    LaunchedEffect(session.sessionId, track?.url) {
        val core = vm.client
        if (track == null || core == null) {
            lines = emptyList()
            return@LaunchedEffect
        }
        lines = try {
            transcriptOf(SubtitleParser.parse(withContext(Dispatchers.IO) { core.subtitleText(track.url) }))
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            emptyList()
        }
    }
    val shown = lines
    when {
        shown == null -> CenteredHint("逐字文稿加载中…")
        shown.isEmpty() -> CenteredHint("当前节目暂无逐字文稿")
        else -> {
            val active = activeTranscriptLine(shown, positionMs)
            val listState = rememberLazyListState()
            LaunchedEffect(active) { if (active >= 0) listState.animateScrollToItem((active - 1).coerceAtLeast(0)) }
            LazyColumn(
                state = listState,
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(horizontal = 20.dp, vertical = 12.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                itemsIndexed(shown, key = { i, line -> "${line.startMs}:$i" }) { i, line ->
                    val isActive = i == active
                    val shape = RoundedCornerShape(14.dp)
                    Column(
                        Modifier.fillMaxWidth().clip(shape)
                            .background(if (isActive) accent.copy(alpha = 0.12f) else Color(0x10FFFFFF))
                            .border(if (isActive) 1.5.dp else 0.5.dp, if (isActive) accent else Color(0x22FFFFFF), shape)
                            .semantics { selected = isActive }
                            .clickable(role = Role.Button) { onSeek(line.startMs) }
                            .padding(14.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Text(
                            text = formatTime(line.startMs / 1000),
                            style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.sp, fontWeight = FontWeight.SemiBold, fontFeatureSettings = "tnum"),
                            color = if (isActive) Color.White else tokens.textSecondary,
                            modifier = Modifier.clip(CircleShape).background(if (isActive) accent else Color(0x1FFFFFFF)).padding(horizontal = 8.dp, vertical = 2.dp),
                        )
                        Text(
                            text = line.text,
                            style = MaterialTheme.typography.bodyMedium.copy(
                                fontSize = if (isActive) 16.sp else 14.5.sp,
                                fontWeight = if (isActive) FontWeight.SemiBold else FontWeight.Normal,
                            ),
                            color = if (isActive) tokens.textPrimary else tokens.textSecondary,
                        )
                    }
                }
            }
        }
    }
}

/** The album's episodes with a search box, its routes, and the one on air marked. */
@Composable
private fun EpisodesPane(vm: AppViewModel, session: PlaySession, accent: Color) {
    val tokens = MyDouyinColors.current
    val episodes = session.episodes
    if (episodes.isEmpty()) return CenteredHint("当前没有可切换的选集")
    var query by rememberSaveable(session.id) { mutableStateOf("") }
    val shown = remember(episodes, query) { filterEpisodes(episodes, query) }
    val currentPos = shown.indexOfFirst { it.index == session.currentEpisodeIndex }
    val listState = rememberLazyListState(initialFirstVisibleItemIndex = currentPos.coerceAtLeast(0))
    Column(Modifier.fillMaxSize()) {
        Row(
            Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 6.dp).clip(RoundedCornerShape(MyDouyinRadius.control))
                .background(Color(0x14FFFFFF)).border(1.dp, Color(0x22FFFFFF), RoundedCornerShape(MyDouyinRadius.control))
                .padding(horizontal = 12.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            PhoneIcon(PhoneIcons.Search, null, Modifier.size(16.dp), tint = tokens.textTertiary)
            Box(Modifier.weight(1f)) {
                if (query.isEmpty()) Text("搜索选集标题或集数", style = MaterialTheme.typography.bodyMedium.copy(fontSize = 14.sp), color = tokens.textTertiary)
                BasicTextField(
                    value = query,
                    onValueChange = { query = it },
                    singleLine = true,
                    textStyle = MaterialTheme.typography.bodyMedium.copy(fontSize = 14.sp, color = tokens.textPrimary),
                    cursorBrush = SolidColor(accent),
                    modifier = Modifier.fillMaxWidth().semantics { contentDescription = "搜索选集" },
                )
            }
            Text(
                text = "${shown.size}/${episodes.size}",
                style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.sp, fontFeatureSettings = "tnum"),
                color = tokens.textTertiary,
            )
        }
        if (session.routes.size > 1) {
            LazyRow(horizontalArrangement = Arrangement.spacedBy(8.dp), contentPadding = PaddingValues(horizontal = 20.dp, vertical = 6.dp)) {
                itemsIndexed(session.routes, key = { i, r -> "${r.id}:$i" }) { _, route ->
                    PhoneChip(label = route.name.ifEmpty { route.id }, selected = route.active, onClick = { vm.switchRoute(route.id) }, accent = accent)
                }
            }
        }
        PhoneHairlineDivider(Modifier)
        if (shown.isEmpty()) return@Column CenteredHint("没有找到匹配的选集")
        LazyColumn(
            state = listState,
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(horizontal = 20.dp, vertical = 10.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            itemsIndexed(shown, key = { i, ep -> "${ep.index}:${ep.id}:$i" }) { _, ep ->
                EpisodeRow(ep, ep.index == session.currentEpisodeIndex, accent) { vm.playEpisode(ep.index) }
            }
        }
    }
}

@Composable
private fun EpisodeRow(ep: Episode, isCurrent: Boolean, accent: Color, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    val shape = RoundedCornerShape(MyDouyinRadius.tile)
    Row(
        Modifier.fillMaxWidth().clip(shape)
            .background(if (isCurrent) accent.copy(alpha = 0.20f) else Color(0x12FFFFFF))
            .border(1.dp, if (isCurrent) accent.copy(alpha = 0.50f) else Color(0x18FFFFFF), shape)
            .semantics { selected = isCurrent }
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text(
            text = "${ep.index + 1}",
            style = MaterialTheme.typography.labelMedium.copy(fontSize = 12.5.sp, fontFeatureSettings = "tnum"),
            color = if (isCurrent) accent else tokens.textTertiary,
            maxLines = 1,
        )
        Text(
            text = ep.title.ifEmpty { "第 ${ep.index + 1} 期" },
            style = MaterialTheme.typography.bodyMedium.copy(fontSize = 14.sp, fontWeight = if (isCurrent) FontWeight.SemiBold else FontWeight.Normal),
            color = if (isCurrent) Color.White else tokens.textPrimary,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        if (isCurrent) {
            Text("播放中", style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.sp, fontWeight = FontWeight.SemiBold), color = accent, maxLines = 1)
        } else if (ep.durationSec > 0) {
            Text(
                formatTime(ep.durationSec.toLong()),
                style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.5.sp, fontFeatureSettings = "tnum"),
                color = tokens.textTertiary,
                maxLines = 1,
            )
        }
    }
}

@Composable
private fun CenteredHint(text: String) {
    Box(Modifier.fillMaxWidth().heightIn(min = 160.dp), contentAlignment = Alignment.Center) {
        Text(text, style = MaterialTheme.typography.bodyMedium, color = MyDouyinColors.current.textTertiary, textAlign = TextAlign.Center)
    }
}

/** A failed stream: what went wrong, and 重试 asking the core again at the same spot. */
@Composable
private fun AudioErrorOverlay(message: String, accent: Color, onAccent: Color, onRetry: () -> Unit) {
    Box(Modifier.fillMaxSize().background(Color(0xB3000000)).clickable(enabled = false) {}, contentAlignment = Alignment.Center) {
        Column(
            Modifier.padding(32.dp).clip(RoundedCornerShape(18.dp)).background(CinemaColors.surface)
                .border(1.dp, Color(0x22FFFFFF), RoundedCornerShape(18.dp)).padding(24.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Text("播放出错了", style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold), color = Color.White)
            Text(message, style = MaterialTheme.typography.bodyMedium, color = MyDouyinColors.current.textSecondary, textAlign = TextAlign.Center, maxLines = 4)
            Text(
                "重试",
                style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                color = onAccent,
                modifier = Modifier.clip(CircleShape).background(accent).clickable(role = Role.Button, onClick = onRetry)
                    .padding(horizontal = 28.dp, vertical = 10.dp),
            )
        }
    }
}

@Composable
private fun AudioSpeedSheet(current: Float, accent: Color, onPick: (Float) -> Unit, onDismiss: () -> Unit) {
    PhoneBottomSheet(onDismiss = onDismiss, containerColor = CinemaColors.surface) {
        val sheet = this
        Column(Modifier.fillMaxWidth().padding(horizontal = 18.dp).padding(bottom = 16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text("播放倍速", style = MaterialTheme.typography.titleMedium.copy(fontSize = 16.sp, fontWeight = FontWeight.SemiBold), color = Color.White)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                AudioSpeeds.forEach { s ->
                    PhoneChip(label = "${s}x", selected = s == current, onClick = { sheet.dismiss { onPick(s) } }, accent = accent)
                }
            }
        }
    }
}

private fun enqueueAudioDownload(vm: AppViewModel, session: PlaySession) {
    val core = vm.client ?: return vm.showToast("离线下载暂不可用")
    val ep = session.episodes.firstOrNull { it.index == session.currentEpisodeIndex }
    val request = DownloadRequest(
        source = session.source,
        id = vm.playOrigin?.id ?: session.id,
        title = session.title,
        author = session.author,
        cover = session.cover,
        aspect = "16:9",
        episodeIndex = session.currentEpisodeIndex,
        episodeId = ep?.id.orEmpty(),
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

private fun shareAudio(context: Context, session: PlaySession, episodeTitle: String) {
    val link = session.id.takeIf { id -> id.isNotEmpty() && id.all(Char::isDigit) }?.let { "https://www.ximalaya.com/album/$it" }.orEmpty()
    val text = listOf(listOf(session.title, episodeTitle).filter { it.isNotBlank() }.joinToString(" · "), link)
        .filter { it.isNotBlank() }.joinToString("\n")
    val send = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, text)
    runCatching { context.startActivity(Intent.createChooser(send, "分享").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
}

@Composable
private fun AudioSeekTextButton(label: String, contentDescription: String, onClick: () -> Unit) {
    Box(
        Modifier.size(46.dp).clip(CircleShape).background(Color(0x16FFFFFF)).border(1.dp, Color(0x22FFFFFF), CircleShape)
            .semantics { this.contentDescription = contentDescription }
            .clickable(role = Role.Button, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(fontSize = 12.sp, fontWeight = FontWeight.SemiBold, fontFeatureSettings = "tnum"),
            color = Color.White,
            maxLines = 1,
        )
    }
}

@Composable
private fun AudioUtilityPill(
    icon: ImageVector,
    label: String,
    active: Boolean,
    accent: Color,
    contentDescription: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MyDouyinColors.current
    val shape = RoundedCornerShape(MyDouyinRadius.control)
    val fg = if (active) accent else tokens.textPrimary
    Column(
        modifier.clip(shape)
            .background(if (active) accent.copy(alpha = 0.20f) else Color(0x16FFFFFF))
            .border(1.dp, if (active) accent.copy(alpha = 0.50f) else Color(0x22FFFFFF), shape)
            .semantics {
                this.contentDescription = contentDescription
                this.selected = active
            }
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 6.dp, vertical = 10.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        PhoneIcon(icon = icon, contentDescription = null, modifier = Modifier.size(18.dp), tint = fg)
        Text(
            text = label,
            style = MaterialTheme.typography.labelSmall.copy(
                fontSize = 11.5.sp,
                fontWeight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                fontFeatureSettings = "tnum",
            ),
            color = fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
