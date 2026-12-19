package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.RouteOption
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSegmentedControl
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent

/** The picker sheet's segments (iOS `LongPlayerPickerSheet` + Bili 合集 #699). */
internal enum class LongPickerTab(val label: String) { QUALITY("画质与线路"), EPISODES("选集"), COLLECTION("合集") }

internal fun biliCollectionRoute(s: PlaySession): RouteOption? =
    s.routes.firstOrNull { (it.id == "season" || it.id == "collection") && (it.episodes.size > 1 || (it.active && s.episodes.size > 1)) }

/** Which segments [s] has anything to pick in. */
internal fun longPickerTabs(s: PlaySession): List<LongPickerTab> = buildList {
    val regularRoutes = s.routes.filterNot { s.source == Mode.BILI && it.id == "season" }
    if (s.qualities.isNotEmpty() || s.audioQualities.isNotEmpty() || s.audioTracks.size > 1 || regularRoutes.size > 1) add(LongPickerTab.QUALITY)
    if (s.episodes.size > 1) add(LongPickerTab.EPISODES)
    if (biliCollectionRoute(s) != null) add(LongPickerTab.COLLECTION)
}

/**
 * The 65% sheet behind the player's 画质 and 选集 buttons: video quality, Bilibili's audio quality and
 * routes in one segment; 30-episode ranges, 正序/倒序 and a 5-column grid in the other.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PhoneLongPickerSheet(vm: AppViewModel, session: PlaySession, initialTab: LongPickerTab, onDismiss: () -> Unit) {
    val tabs = longPickerTabs(session)
    if (tabs.isEmpty()) {
        LaunchedEffect(Unit) { onDismiss() }
        return
    }
    var tab by remember { mutableStateOf(initialTab.takeIf { it in tabs } ?: tabs.first()) }
    PhoneBottomSheet(onDismiss = onDismiss, detent = 0.65f) {
        val close: () -> Unit = { dismiss() }
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            if (tabs.size > 1) {
                PhoneSegmentedControl(tabs, tab, { it.label }, { tab = it })
            } else {
                PhoneText(tab.label, style = PhoneTypography.sheetTitle)
            }
        }
        Box(Modifier.weight(1f).fillMaxWidth().padding(top = 12.dp)) {
            when (tab) {
                LongPickerTab.QUALITY -> Column(
                    Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 4.dp),
                    verticalArrangement = Arrangement.spacedBy(16.dp),
                ) {
                    if (session.qualities.isNotEmpty()) PickerSection("画质") {
                        session.qualities.forEach { q ->
                            PhoneChip(q.label, q.active, { if (!q.active) vm.switchQuality(q.id); close() })
                        }
                    }
                    if (session.audioQualities.isNotEmpty()) PickerSection("音质") {
                        session.audioQualities.forEach { q ->
                            PhoneChip(q.label, q.active, { if (!q.active) vm.switchAudioQuality(q.id); close() })
                        }
                    }
                    if (session.audioTracks.size > 1) PickerSection("音轨") {
                        session.audioTracks.forEach { t ->
                            PhoneChip(t.label, t.active, { if (!t.active) vm.switchAudioTrack(t.id); close() })
                        }
                    }
                    val regularRoutes = session.routes.filterNot { session.source == Mode.BILI && it.id == "season" }
                    if (regularRoutes.size > 1) PickerSection("线路") {
                        regularRoutes.forEach { r ->
                            PhoneChip(r.name, r.active, { if (!r.active) vm.switchRoute(r.id); close() })
                        }
                    }
                }
                LongPickerTab.EPISODES -> EpisodeGrid(session.episodes, session.currentEpisodeIndex) { ep ->
                    if (ep.index != session.currentEpisodeIndex) vm.playEpisode(ep.index)
                    close()
                }
                LongPickerTab.COLLECTION -> {
                    val coll = biliCollectionRoute(session)
                    val eps = if (coll?.active == true) session.episodes else coll?.episodes.orEmpty()
                    val tokens = MyDouyinColors.current
                    val accent = LocalAccent.current
                    LazyColumn(
                        Modifier.fillMaxWidth().padding(horizontal = 16.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        itemsIndexed(eps, key = { i, ep -> "${ep.id}:$i" }) { i, ep ->
                            val current = ep.id == session.id || (coll?.active == true && ep.index == session.currentEpisodeIndex)
                            val shape = RoundedCornerShape(MyDouyinRadius.control)
                            Row(
                                Modifier.fillMaxWidth().clip(shape)
                                    .background(if (current) accent.copy(alpha = 0.14f) else tokens.surfaceElevated)
                                    .border(1.dp, if (current) accent else tokens.hairline, shape)
                                    .semantics { selected = current }
                                    .clickable {
                                        if (coll != null) {
                                            if (coll.active) vm.playEpisode(ep.index) else vm.playRouteEpisode(coll.id, ep)
                                        }
                                        close()
                                    }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                PhoneText("${i + 1}", style = PhoneTypography.meta, color = if (current) accent else tokens.textTertiary)
                                PhoneText(
                                    ep.title.ifBlank { "第 ${i + 1} 个" },
                                    Modifier.weight(1f),
                                    style = PhoneTypography.body.copy(fontWeight = if (current) FontWeight.SemiBold else FontWeight.Normal),
                                    color = if (current) accent else tokens.textPrimary,
                                    maxLines = 2,
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PickerSection(title: String, content: @Composable () -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        PhoneText(title, style = PhoneTypography.label, color = MyDouyinColors.current.textSecondary)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) { content() }
    }
}

@Composable
private fun EpisodeGrid(episodes: List<Episode>, current: Int, onPick: (Episode) -> Unit) {
    val currentPos = episodes.indexOfFirst { it.index == current }.coerceAtLeast(0)
    var range by remember(episodes.size) { mutableIntStateOf(currentPos / EPISODE_RANGE_SIZE) }
    var descending by remember { mutableStateOf(false) }
    val ranges = remember(episodes.size) { episodeRanges(episodes.size) }
    val slice = ranges.getOrNull(range)?.let { r -> episodes.withIndex().toList().slice(r) }.orEmpty()
    val shown = if (descending) slice.reversed() else slice
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalAlignment = Alignment.CenterVertically) {
            PhoneText("共 ${episodes.size} 集", style = PhoneTypography.caption, color = MyDouyinColors.current.textSecondary)
            Spacer(Modifier.weight(1f))
            PhoneChip(if (descending) "倒序" else "正序", false, { descending = !descending })
        }
        if (ranges.size > 1) {
            LazyRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                contentPadding = androidx.compose.foundation.layout.PaddingValues(horizontal = 16.dp),
            ) {
                itemsIndexed(ranges) { i, r -> PhoneChip("${r.first + 1}-${r.last + 1}", i == range, { range = i }) }
            }
        }
        LazyVerticalGrid(
            GridCells.Fixed(5),
            Modifier.fillMaxWidth().weight(1f).padding(horizontal = 16.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            items(shown, key = { (pos, ep) -> "${ep.index}:$pos" }) { (pos, ep) ->
                EpisodeNumberCell(pos + 1, ep.index == current) { onPick(ep) }
            }
        }
    }
}

@Composable
internal fun EpisodeNumberCell(number: Int, current: Boolean, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val shape = RoundedCornerShape(MyDouyinRadius.control)
    Box(
        Modifier.height(44.dp).fillMaxWidth().clip(shape)
            .background(if (current) accent.copy(alpha = 0.14f) else tokens.surfaceElevated)
            .border(1.dp, if (current) accent else tokens.hairline, shape)
            .semantics { selected = current }
            .clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        PhoneText(
            number.toString(),
            style = PhoneTypography.label.copy(fontWeight = if (current) FontWeight.Bold else FontWeight.Medium),
            color = if (current) accent else tokens.textPrimary,
        )
    }
}
