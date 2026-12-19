package dev.margbug.mydouyin.tv.ui.phone

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.Detail
import dev.margbug.mydouyin.tv.core.InteractAction
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.authorAvatarUrl
import dev.margbug.mydouyin.tv.player.LiveGridMode
import dev.margbug.mydouyin.tv.player.activeChapterIndex
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.LocalCoverUrl
import dev.margbug.mydouyin.tv.ui.designsystem.AvatarBadgeView
import dev.margbug.mydouyin.tv.ui.designsystem.MediaArtworkView
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSegmentedControl
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSwitch
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.formatTime
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.longOrNull

/** The 简介 tab's layout per site, as iOS `LongPlayerViewController.rebuildInfoTab` picks it. */
internal enum class OverviewKind { BILI, YOUTUBE, CINEMA, LIVE, GENERIC }

internal fun overviewKindFor(s: PlaySession): OverviewKind = when {
    s.isLive -> OverviewKind.LIVE
    s.source == Mode.BILI -> OverviewKind.BILI
    s.source == Mode.YOUTUBE -> OverviewKind.YOUTUBE
    s.source == Mode.RENREN || s.source == Mode.DONGPIAN || s.source == Mode.TVBOX -> OverviewKind.CINEMA
    else -> OverviewKind.GENERIC
}

/** One cell of the filled 5-column action bar. */
internal data class OverviewAction(
    val label: String,
    val icon: ImageVector,
    val active: Boolean = false,
    val onClick: () -> Unit,
)

/** What the overview asks of the player screen: sheets it owns and the live grid. */
internal class OverviewHost(
    val share: () -> Unit,
    val openPicker: (LongPickerTab) -> Unit,
    val openSubtitles: () -> Unit,
    val openChannels: (() -> Unit)?,
    val gridMode: LiveGridMode,
    /** Null where the live grid cannot run (TV, a low-RAM phone, not live). */
    val setGridMode: ((LiveGridMode) -> Unit)?,
)

internal const val OVERVIEW_TAG = "phone_long_overview"

private fun MediaCard?.extraText(key: String): String {
    val p = this?.extra?.get(key) as? JsonPrimitive ?: return ""
    return p.contentOrNull?.takeIf { it.isNotBlank() && it != "null" }.orEmpty()
}

private fun MediaCard?.extraCount(key: String): Long = (this?.extra?.get(key) as? JsonPrimitive)?.longOrNull ?: 0L

/** A count as the action bar shows it, or the bare caption while there is none. */
internal fun actionCaption(count: Long, caption: String): String = if (count > 0) compactCount(count) else caption

@Composable
internal fun PhoneLongOverviewTab(
    vm: AppViewModel,
    session: PlaySession,
    detail: Detail?,
    card: MediaCard?,
    host: OverviewHost,
    positionMs: () -> Long,
    modifier: Modifier = Modifier,
) {
    val kind = overviewKindFor(session)
    // The detail's card carries counts and the author's profile the play card may lack.
    val info = detail?.card ?: card
    val list = rememberLazyListState()
    LazyColumn(
        modifier.fillMaxWidth().testTag(OVERVIEW_TAG),
        state = list,
        contentPadding = PaddingValues(bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        when (kind) {
            OverviewKind.LIVE -> {
                item("live-header") { LiveHeader(vm, session, info) }
                if (host.setGridMode != null) item("live-grid") { LiveLayoutSwitcher(host.gridMode, host.setGridMode) }
                item("live-actions") {
                    Row(Modifier.padding(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        host.openChannels?.let { PhoneSecondaryButton("频道列表", it, leadingIcon = PhoneIcons.ListIcon) }
                        PhoneSecondaryButton("刷新重连", vm::reconnectLive, leadingIcon = PhoneIcons.Refresh)
                        PhoneSecondaryButton("分享", host.share, leadingIcon = PhoneIcons.Share)
                    }
                }
            }
            OverviewKind.CINEMA -> {
                item("cinema-header") { CinemaHeader(vm, session, detail, info) }
                detail?.description?.takeIf { it.isNotBlank() }?.let { desc -> item("desc") { ExpandableText(desc, collapsedLines = 3) } }
                item("actions") { ActionBar(cinemaActions(vm, session, host)) }
                val seasons = info?.let { parseDetailSeasons(it, detail?.related.orEmpty()) }.orEmpty()
                if (seasons.size >= 2) item("seasons") {
                    StripHeader("选季")
                    LazyRow(horizontalArrangement = Arrangement.spacedBy(8.dp), contentPadding = PaddingValues(horizontal = 16.dp)) {
                        items(seasons, key = { it.id }) { sn ->
                            PhoneChip(sn.label, sn.current, { if (!sn.current) vm.openCardForPhone(sn.card) })
                        }
                    }
                }
                if (session.routes.size > 1) item("routes") {
                    StripHeader("线路")
                    LazyRow(horizontalArrangement = Arrangement.spacedBy(8.dp), contentPadding = PaddingValues(horizontal = 16.dp)) {
                        items(session.routes, key = { it.id }) { r -> PhoneChip(r.name, r.active, { if (!r.active) vm.switchRoute(r.id) }) }
                    }
                }
                if (session.episodes.size > 1) item("episodes") { EpisodeStrip(vm, session, numbered = true) { host.openPicker(LongPickerTab.EPISODES) } }
                if (session.skipIntroSec > 0 || session.skipOutroSec > 0) item("skip") { SkipRow(vm, session) }
            }
            else -> {
                item("creator") { CreatorRow(vm, session, info, youtube = kind == OverviewKind.YOUTUBE) }
                item("title") { TitleBlock(vm, session, detail, info) }
                item("actions") {
                    ActionBar(
                        when (kind) {
                            OverviewKind.BILI -> biliActions(vm, session, info, host)
                            OverviewKind.YOUTUBE -> youtubeActions(vm, session, host)
                            else -> genericActions(vm, session, host)
                        },
                    )
                }
                biliCollectionRoute(session)?.let { coll ->
                    val eps = if (coll.active) session.episodes else coll.episodes
                    if (eps.size > 1) {
                        val cur = eps.indexOfFirst { it.id == session.id || (coll.active && it.index == session.currentEpisodeIndex) }
                        val titleLabel = if (cur >= 0) "合集 ${cur + 1}/${eps.size}" else "合集"
                        item("collection") {
                            CollectionBar(titleLabel, coll.name, coll.active) { host.openPicker(LongPickerTab.COLLECTION) }
                        }
                    }
                }
                if (session.chapters.isNotEmpty()) item("chapters") { ChapterStrip(vm, session, positionMs) }
                if (session.episodes.size > 1) item("episodes") { EpisodeStrip(vm, session, numbered = false) { host.openPicker(LongPickerTab.EPISODES) } }
                detail?.tags?.takeIf { it.isNotEmpty() }?.let { tags -> item("tags") { TagChips(tags) } }
            }
        }
        val related = detail?.related.orEmpty()
        if (related.isNotEmpty()) {
            item("related-header") { StripHeader(if (kind == OverviewKind.CINEMA) "相关推荐" else "相关视频") }
            items(related, key = { "rel:${it.source.id}:${it.id}" }) { rel ->
                RelatedRow(rel) { vm.openCardForPhone(rel, related) }
            }
        }
    }
}

// ---------------------------------------------------------------- headers

@Composable
private fun CreatorRow(vm: AppViewModel, s: PlaySession, info: MediaCard?, youtube: Boolean) {
    val tokens = MyDouyinColors.current
    val name = s.author.ifBlank { info?.author.orEmpty() }
    if (name.isBlank()) return
    val avatar = s.authorAvatar.ifBlank { info?.authorAvatarUrl.orEmpty() }
    val meta = listOf(info.extraText("authorFans"), info.extraText("authorVideos")).filter { it.isNotEmpty() }.joinToString(" · ")
    val canOpen = vm.authorIdOf(s).isNotEmpty()
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            Modifier.weight(1f).clip(RoundedCornerShape(MyDouyinRadius.control))
                .clickable(enabled = canOpen) { vm.openCurrentPlayerCreator() }
                .semantics { contentDescription = "作者主页 $name" },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            AvatarBadgeView(name, url = vm.client?.imageUrl(avatar, s.source) ?: avatar, size = 38.dp)
            Column(Modifier.weight(1f)) {
                PhoneText(name, style = PhoneTypography.label.copy(fontWeight = FontWeight.SemiBold), maxLines = 1)
                if (meta.isNotEmpty()) PhoneText(meta, style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
            }
        }
        if (s.actions.canFollow) {
            val followed = s.actions.followed
            val label = when {
                youtube -> if (followed) "已订阅" else "订阅"
                else -> if (followed) "已关注" else "+ 关注"
            }
            if (followed) PhoneSecondaryButton(label, { vm.interact(InteractAction.FOLLOW) }, height = 32.dp)
            else PhonePrimaryButton(label, { vm.interact(InteractAction.FOLLOW) }, height = 32.dp)
        }
    }
}

@Composable
private fun TitleBlock(vm: AppViewModel, s: PlaySession, detail: Detail?, info: MediaCard?) {
    val tokens = MyDouyinColors.current
    val context = LocalContext.current
    val desc = s.description.ifBlank { detail?.description.orEmpty() }
    var expanded by remember(s.id) { mutableStateOf(s.description.isNotBlank()) }
    Column(
        Modifier.fillMaxWidth().animateContentSize().clickable { expanded = !expanded }.padding(horizontal = 16.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(verticalAlignment = Alignment.Top, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            val badge = info?.badge.orEmpty()
            if (badge.isNotBlank()) {
                PhoneText(
                    badge, style = PhoneTypography.badge, color = Color.White, maxLines = 1,
                    modifier = Modifier.padding(top = 2.dp).background(Color(0xFFFF6699), RoundedCornerShape(4.dp)).padding(horizontal = 5.dp, vertical = 1.dp),
                )
            }
            PhoneText(
                s.title.ifBlank { info?.title.orEmpty() },
                Modifier.weight(1f),
                style = PhoneTypography.sectionTitle.copy(fontSize = 16.sp, lineHeight = 22.sp),
                maxLines = if (expanded) Int.MAX_VALUE else 2,
            )
            PhoneIcon(PhoneIcons.ChevronDown, null, Modifier.padding(top = 3.dp).size(16.dp), tint = tokens.textTertiary)
        }
        val stats = listOf(
            info.extraText("viewCount").let { if (it.isNotEmpty()) "▶ $it" else "" },
            info.extraText("danmakuCount").let { if (it.isNotEmpty()) "弹 $it" else "" },
            info.extraText("pubTime").ifEmpty { detail?.year.orEmpty() },
        ).filter { it.isNotEmpty() }
        if (stats.isNotEmpty()) PhoneText(stats.joinToString("   "), style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
        if (expanded && desc.isNotBlank()) {
            PhoneText(desc, style = PhoneTypography.caption, color = tokens.textSecondary)
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                PhoneChip(
                    label = "全部复制",
                    selected = false,
                    onClick = {
                        val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                        cm.setPrimaryClip(ClipData.newPlainText("简介", desc))
                        vm.showToast("已复制简介")
                    },
                )
            }
        }
    }
}

@Composable
private fun CinemaHeader(vm: AppViewModel, s: PlaySession, detail: Detail?, info: MediaCard?) {
    val tokens = MyDouyinColors.current
    val coverOf = LocalCoverUrl.current
    val poster = info?.let(coverOf) ?: vm.sessionCoverUrl(s)
    Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        MediaArtworkView(
            url = poster,
            seed = s.id,
            title = s.title,
            modifier = Modifier.width(92.dp).aspectRatio(2f / 3f),
        )
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            PhoneText(s.title.ifBlank { info?.title.orEmpty() }, style = PhoneTypography.sectionTitle.copy(fontSize = 17.sp), maxLines = 2)
            val facts = listOf(
                vm.modeInfo(s.source).name,
                detail?.year.orEmpty(),
                detail?.area.orEmpty(),
                if (s.episodes.size > 1) "共${s.episodes.size}集" else "",
            ).filter { it.isNotBlank() }
            PhoneText(facts.joinToString(" · "), style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1)
            val cast = detail?.actors.orEmpty()
            if (cast.isNotEmpty()) PhoneText("主演：" + cast.take(4).joinToString(" / "), style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 2)
            Spacer(Modifier.height(4.dp))
            if (s.actions.canCollect) {
                val collected = s.actions.collected
                val label = if (collected) "已追剧" else "+ 追剧"
                if (collected) PhoneSecondaryButton(label, { vm.interact(InteractAction.COLLECT) }, height = 32.dp)
                else PhonePrimaryButton(label, { vm.interact(InteractAction.COLLECT) }, height = 32.dp)
            }
        }
    }
}

@Composable
private fun LiveHeader(vm: AppViewModel, s: PlaySession, info: MediaCard?) {
    val tokens = MyDouyinColors.current
    val name = s.author.ifBlank { info?.author.orEmpty() }.ifBlank { s.title }
    val avatar = s.authorAvatar.ifBlank { info?.authorAvatarUrl.orEmpty() }
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        AvatarBadgeView(name, url = vm.client?.imageUrl(avatar, s.source) ?: avatar, size = 46.dp, live = true, ringColor = LocalAccent.current)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            PhoneText(name, style = PhoneTypography.label.copy(fontWeight = FontWeight.SemiBold), maxLines = 1)
            if (s.title.isNotBlank() && s.title != name) PhoneText(s.title, style = PhoneTypography.caption, color = tokens.textSecondary, maxLines = 2)
            val meta = listOf("● 直播中", info?.subtitle.orEmpty()).filter { it.isNotBlank() }.joinToString(" · ")
            PhoneText(meta, style = PhoneTypography.meta, color = tokens.positive, maxLines = 1)
        }
        if (s.actions.canFollow) {
            val followed = s.actions.followed
            if (followed) PhoneSecondaryButton("已关注", { vm.interact(InteractAction.FOLLOW) }, height = 32.dp)
            else PhonePrimaryButton("+ 关注", { vm.interact(InteractAction.FOLLOW) }, height = 32.dp)
        }
    }
}

@Composable
private fun LiveLayoutSwitcher(mode: LiveGridMode, onSelect: (LiveGridMode) -> Unit) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        PhoneText("多屏同看", style = PhoneTypography.label, color = MyDouyinColors.current.textSecondary)
        PhoneSegmentedControl(LiveGridMode.entries, mode, { it.label }, onSelect)
    }
}

// ---------------------------------------------------------------- action bar

private fun biliActions(vm: AppViewModel, s: PlaySession, info: MediaCard?, host: OverviewHost): List<OverviewAction> {
    val a = s.actions
    return listOf(
        OverviewAction(actionCaption(a.likeCount.takeIf { it > 0 } ?: info.extraCount("likeCount"), "点赞"), if (a.liked) PhoneIcons.HeartFilled else PhoneIcons.Heart, a.liked) {
            vm.interact(InteractAction.LIKE)
        },
        OverviewAction(actionCaption(a.coinCount.takeIf { it > 0 } ?: info.extraCount("coinCount"), "投币"), PhoneIcons.Check, a.coined) {
            vm.interact(InteractAction.COIN)
        },
        OverviewAction(actionCaption(a.favoriteCount.takeIf { it > 0 } ?: info.extraCount("favoriteCount"), "收藏"), if (a.collected) PhoneIcons.StarFilled else PhoneIcons.Star, a.collected) {
            vm.interact(InteractAction.COLLECT)
        },
        OverviewAction("三连", PhoneIcons.ShieldCheck, a.liked && a.coined && a.collected) { vm.interact(InteractAction.TRIPLE) },
        OverviewAction(actionCaption(a.shareCount.takeIf { it > 0 } ?: info.extraCount("shareCount"), "分享"), PhoneIcons.Share, onClick = host.share),
    )
}

private fun youtubeActions(vm: AppViewModel, s: PlaySession, host: OverviewHost): List<OverviewAction> = buildList {
    val a = s.actions
    add(OverviewAction(actionCaption(a.likeCount, "点赞"), if (a.liked) PhoneIcons.HeartFilled else PhoneIcons.Heart, a.liked) { vm.interact(InteractAction.LIKE) })
    // 收藏 picks 稍后观看 or one of the account's playlists (#758).
    add(OverviewAction(if (a.collected) "已收藏" else "收藏", if (a.collected) PhoneIcons.StarFilled else PhoneIcons.Star, a.collected) { vm.collectFromPlayer() })
    add(OverviewAction(s.qualities.firstOrNull { it.active }?.label ?: "画质", PhoneIcons.Sliders) { host.openPicker(LongPickerTab.QUALITY) })
    val bilingual = vm.settings.subtitlesBilingual
    add(OverviewAction(if (bilingual) "双语字幕" else "单语字幕", PhoneIcons.Subtitles, bilingual && s.subtitles.isNotEmpty()) {
        if (s.subtitles.isEmpty()) host.openSubtitles() else vm.updateSettings { it.copy(subtitlesBilingual = !it.subtitlesBilingual) }
    })
    add(OverviewAction("分享", PhoneIcons.Share, onClick = host.share))
}

private fun cinemaActions(vm: AppViewModel, s: PlaySession, host: OverviewHost): List<OverviewAction> = buildList {
    if (s.actions.canCollect) add(OverviewAction(if (s.actions.collected) "已追剧" else "追剧", if (s.actions.collected) PhoneIcons.StarFilled else PhoneIcons.Star, s.actions.collected) { vm.interact(InteractAction.COLLECT) })
    add(OverviewAction(s.routes.firstOrNull { it.active }?.name ?: "线路", PhoneIcons.Globe) { host.openPicker(LongPickerTab.QUALITY) })
    add(OverviewAction("字幕", PhoneIcons.Subtitles, vm.settings.subtitlesEnabled && s.subtitles.isNotEmpty(), host.openSubtitles))
    add(OverviewAction("分享", PhoneIcons.Share, onClick = host.share))
}

private fun genericActions(vm: AppViewModel, s: PlaySession, host: OverviewHost): List<OverviewAction> = buildList {
    if (s.actions.canLike) add(OverviewAction(actionCaption(s.actions.likeCount, "点赞"), if (s.actions.liked) PhoneIcons.HeartFilled else PhoneIcons.Heart, s.actions.liked) { vm.interact(InteractAction.LIKE) })
    if (s.actions.canCollect) add(OverviewAction(if (s.actions.collected) "已收藏" else "收藏", if (s.actions.collected) PhoneIcons.StarFilled else PhoneIcons.Star, s.actions.collected) { vm.interact(InteractAction.COLLECT) })
    if (s.qualities.isNotEmpty() || s.routes.size > 1) add(OverviewAction("画质", PhoneIcons.Sliders) { host.openPicker(LongPickerTab.QUALITY) })
    add(OverviewAction("分享", PhoneIcons.Share, onClick = host.share))
}

@Composable
private fun ActionBar(actions: List<OverviewAction>) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    Row(Modifier.fillMaxWidth().padding(horizontal = 8.dp)) {
        actions.forEach { action ->
            Column(
                Modifier.weight(1f).clip(RoundedCornerShape(MyDouyinRadius.control))
                    .clickable(onClick = action.onClick)
                    .semantics { selected = action.active }
                    .padding(vertical = 6.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                PhoneIcon(action.icon, null, Modifier.size(24.dp), tint = if (action.active) accent else tokens.textSecondary)
                PhoneText(action.label, style = PhoneTypography.meta, color = if (action.active) accent else tokens.textSecondary, maxLines = 1)
            }
        }
    }
}

// ---------------------------------------------------------------- strips

@Composable
private fun StripHeader(title: String, trailing: (@Composable () -> Unit)? = null) {
    Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, bottom = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        PhoneText(title, Modifier.weight(1f), style = PhoneTypography.label.copy(fontWeight = FontWeight.SemiBold))
        trailing?.invoke()
    }
}

@Composable
private fun CollectionBar(label: String, name: String, active: Boolean, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp).clip(RoundedCornerShape(MyDouyinRadius.control))
            .background(tokens.surfaceElevated).clickable(onClick = onClick).padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PhoneText(label, style = PhoneTypography.label.copy(fontWeight = FontWeight.SemiBold))
        PhoneText(" · ${name.ifBlank { "播放全部" }}", Modifier.weight(1f), style = PhoneTypography.caption, color = tokens.textSecondary, maxLines = 1)
        PhoneText(if (active) "选集 ›" else "播放合集 ›", style = PhoneTypography.meta, color = tokens.textTertiary)
    }
}

@Composable
private fun ChapterStrip(vm: AppViewModel, s: PlaySession, positionMs: () -> Long) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val active = s.chapters.activeChapterIndex(positionMs())
    StripHeader("章节 (${s.chapters.size})")
    LazyRow(horizontalArrangement = Arrangement.spacedBy(8.dp), contentPadding = PaddingValues(horizontal = 16.dp)) {
        itemsIndexed(s.chapters) { i, ch ->
            val current = i == active
            Column(
                Modifier.widthIn(max = 180.dp).clip(RoundedCornerShape(MyDouyinRadius.control))
                    .background(if (current) accent.copy(alpha = 0.14f) else tokens.surfaceElevated)
                    .border(1.dp, if (current) accent else tokens.hairline, RoundedCornerShape(MyDouyinRadius.control))
                    .semantics { selected = current }
                    .clickable { vm.playback.seekTo(ch.startSec * 1000L) }
                    .padding(horizontal = 10.dp, vertical = 8.dp),
            ) {
                PhoneText(formatTime(ch.startSec.toLong()), style = PhoneTypography.meta, color = if (current) accent else tokens.textTertiary)
                PhoneText(ch.title, style = PhoneTypography.caption, maxLines = 1)
            }
        }
    }
}

/** The inline 选集 row, kept centred on the playing episode; 全部 opens the picker sheet. */
@Composable
private fun EpisodeStrip(vm: AppViewModel, s: PlaySession, numbered: Boolean, openAll: () -> Unit) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val currentPos = s.episodes.indexOfFirst { it.index == s.currentEpisodeIndex }.coerceAtLeast(0)
    val state = rememberLazyListState(initialFirstVisibleItemIndex = (currentPos - 2).coerceAtLeast(0))
    LaunchedEffect(s.sessionId, currentPos) { state.animateScrollToItem((currentPos - 2).coerceAtLeast(0)) }
    StripHeader("选集 (${s.episodes.size})") {
        PhoneText(
            "全部 ›", style = PhoneTypography.caption, color = tokens.textSecondary,
            modifier = Modifier.clip(CircleShape).clickable(onClick = openAll).padding(horizontal = 8.dp, vertical = 4.dp),
        )
    }
    LazyRow(state = state, horizontalArrangement = Arrangement.spacedBy(8.dp), contentPadding = PaddingValues(horizontal = 16.dp)) {
        itemsIndexed(s.episodes, key = { i, ep -> "${ep.index}:$i" }) { pos, ep ->
            val current = ep.index == s.currentEpisodeIndex
            val shape = RoundedCornerShape(MyDouyinRadius.control)
            Box(
                Modifier.height(if (numbered) 44.dp else 56.dp).widthIn(min = 52.dp, max = if (numbered) 64.dp else 150.dp).clip(shape)
                    .background(if (current) accent.copy(alpha = 0.14f) else tokens.surfaceElevated)
                    .border(1.dp, if (current) accent else tokens.hairline, shape)
                    .semantics { selected = current }
                    .clickable { if (!current) vm.playEpisode(ep.index) }
                    .padding(horizontal = 10.dp),
                contentAlignment = if (numbered) Alignment.Center else Alignment.CenterStart,
            ) {
                if (numbered) {
                    PhoneText((pos + 1).toString(), style = PhoneTypography.label, color = if (current) accent else tokens.textPrimary)
                } else {
                    Column {
                        PhoneText("P${pos + 1}", style = PhoneTypography.meta, color = if (current) accent else tokens.textTertiary)
                        PhoneText(ep.title.ifBlank { "第${pos + 1}集" }, style = PhoneTypography.caption, color = if (current) accent else tokens.textPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun TagChips(tags: List<String>) {
    val tokens = MyDouyinColors.current
    FlowRow(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        tags.take(12).forEach { tag ->
            PhoneText(
                tag, style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1,
                modifier = Modifier.background(tokens.surfaceElevated, CircleShape).padding(horizontal = 10.dp, vertical = 4.dp),
            )
        }
    }
}

@Composable
private fun SkipRow(vm: AppViewModel, s: PlaySession) {
    Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            PhoneText("跳过片头片尾", style = PhoneTypography.label)
            PhoneText("片头 ${s.skipIntroSec}s · 片尾 ${s.skipOutroSec}s", style = PhoneTypography.meta, color = MyDouyinColors.current.textTertiary)
        }
        PhoneSwitch(vm.settings.skipIntroOutro, { on -> vm.updateSettings { it.copy(skipIntroOutro = on) } })
    }
}

@Composable
private fun ExpandableText(text: String, collapsedLines: Int) {
    var expanded by remember(text) { mutableStateOf(false) }
    PhoneText(
        text,
        Modifier.fillMaxWidth().animateContentSize().clickable { expanded = !expanded }.padding(horizontal = 16.dp),
        style = PhoneTypography.caption,
        color = MyDouyinColors.current.textSecondary,
        maxLines = if (expanded) Int.MAX_VALUE else collapsedLines,
    )
}

@Composable
private fun RelatedRow(card: MediaCard, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    val coverOf = LocalCoverUrl.current
    Row(
        Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 16.dp, vertical = 2.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        MediaArtworkView(
            url = coverOf(card), seed = card.id, title = card.title,
            modifier = Modifier.width(136.dp).aspectRatio(16f / 9f),
            bottomEnd = if (card.durationSec > 0) ({ dev.margbug.mydouyin.tv.ui.designsystem.ArtworkBadge(formatTime(card.durationSec.toLong())) }) else null,
        )
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            PhoneText(card.title, style = PhoneTypography.cardTitleCompact, maxLines = 2)
            if (card.author.isNotBlank()) PhoneText(card.author, style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
            val meta = card.extraText("viewCount").let { if (it.isNotEmpty()) "▶ $it" else card.subtitle }
            if (meta.isNotBlank()) PhoneText(meta, style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
        }
    }
}
