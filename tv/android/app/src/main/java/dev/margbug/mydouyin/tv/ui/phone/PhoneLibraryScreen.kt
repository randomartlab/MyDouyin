package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.clickable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.CoreException
import dev.margbug.mydouyin.tv.core.DownloadItem
import dev.margbug.mydouyin.tv.core.ErrorAction
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.Cover
import dev.margbug.mydouyin.tv.ui.cardMeta
import dev.margbug.mydouyin.tv.ui.ErrorPane
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.LocalCoverUrl
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.StatusMessage
import dev.margbug.mydouyin.tv.ui.collectKey
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneCard
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePullToRefreshBox
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSearchBar
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSegmentedControl
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.modeAccentFor
import dev.margbug.mydouyin.tv.ui.designsystem.progressFillFor
import dev.margbug.mydouyin.tv.ui.ConfirmTwice
import dev.margbug.mydouyin.tv.ui.formatTime
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.launch

internal enum class PhoneLibraryTab(val label: String) {
    HISTORY("继续观看"),
    COLLECTIONS("收藏追剧"),
    BOOKSHELF("书架订阅"),
    SOURCES("影视源"),
    DOWNLOADS("离线下载"),
}

/** One platform shelf a library tab gathers from the core's `mine`-style channel (iOS `RemoteShelf`). */
internal data class LibraryShelfSpec(val mode: Mode, val channel: String, val title: String, val style: PhoneCardStyle)

internal enum class LibraryShelfGroup(val shelves: List<LibraryShelfSpec>) {
    COLLECTIONS(
        listOf(
            LibraryShelfSpec(Mode.HONGGUO, "track", "红果 · 我的追剧", PhoneCardStyle.DRAMA_POSTER),
            LibraryShelfSpec(Mode.BILI, "mine", "B 站 · 我的收藏", PhoneCardStyle.LANDSCAPE),
            LibraryShelfSpec(Mode.RENREN, "mine", "人人视频 · 追剧", PhoneCardStyle.DRAMA_POSTER),
        ),
    ),
    BOOKSHELF(
        listOf(
            LibraryShelfSpec(Mode.FANQIE, "shelf", "番茄小说 · 云书架", PhoneCardStyle.BOOK_ROW),
            LibraryShelfSpec(Mode.XIMALAYA, "mine", "喜马拉雅 · 订阅", PhoneCardStyle.AUDIO_ROW),
        ),
    ),
}

/** What one platform shelf brought: its cards, or a hint to sign in or retry instead. */
internal sealed interface LibraryShelfResult {
    data class Ready(val items: List<MediaCard>) : LibraryShelfResult
    data class Hint(val message: String, val login: Boolean) : LibraryShelfResult
}

/** First page of the shelf's channel, deduplicated; a signed-out platform becomes a login hint. */
internal suspend fun fetchLibraryShelf(client: CoreClient, spec: LibraryShelfSpec, label: String): LibraryShelfResult = try {
    val page = client.feed(spec.mode, spec.channel)
    val seen = HashSet<String>()
    LibraryShelfResult.Ready((page.items + page.shelves.flatMap { it.items }).filter { seen.add(it.id) })
} catch (e: CancellationException) {
    throw e
} catch (e: Exception) {
    val detail = (e as? CoreException)?.detail
    if (detail?.action == ErrorAction.LOGIN || detail?.code == "need_login") {
        LibraryShelfResult.Hint("$label 未登录，登录后显示${spec.title.substringAfter(" · ")}", login = true)
    } else {
        LibraryShelfResult.Hint("$label：${detail?.message ?: e.message.orEmpty()}", login = false)
    }
}

/** The library's platform shelves for this visit: fetched in parallel per group, seeding the collect marks. */
private class LibraryShelves(private val vm: AppViewModel, private val scope: CoroutineScope) {
    val results = mutableStateMapOf<Mode, LibraryShelfResult>()
    val loading = mutableStateMapOf<LibraryShelfGroup, Boolean>()

    fun visible(group: LibraryShelfGroup) = group.shelves.filter { it.mode !in vm.hiddenModes }

    fun loaded(group: LibraryShelfGroup) = visible(group).all { it.mode in results }

    fun load(group: LibraryShelfGroup) {
        val c = vm.client ?: return
        if (loading[group] == true) return
        loading[group] = true
        scope.launch {
            val fetched = visible(group).map { spec -> async { spec to fetchLibraryShelf(c, spec, vm.modeInfo(spec.mode).label) } }.awaitAll()
            fetched.forEach { (spec, result) ->
                results[spec.mode] = result
                if (result is LibraryShelfResult.Ready) result.items.forEach { vm.collectedCards.putIfAbsent(collectKey(it), true) }
            }
            loading[group] = false
        }
    }

    /** A shelf's cards minus those un-collected since it loaded. */
    fun items(spec: LibraryShelfSpec): List<MediaCard> =
        (results[spec.mode] as? LibraryShelfResult.Ready)?.items.orEmpty().filter { vm.collectedCards[collectKey(it)] != false }
}

private fun LibraryShelfGroup.forTab(tab: PhoneLibraryTab): Boolean =
    (this == LibraryShelfGroup.COLLECTIONS && tab == PhoneLibraryTab.COLLECTIONS) || (this == LibraryShelfGroup.BOOKSHELF && tab == PhoneLibraryTab.BOOKSHELF)

private fun MediaCard.matches(q: String) =
    title.contains(q, ignoreCase = true) || subtitle.contains(q, ignoreCase = true) || author.contains(q, ignoreCase = true)

private fun DownloadItem.matches(q: String) =
    title.contains(q, ignoreCase = true) || subtitle.contains(q, ignoreCase = true) || author.contains(q, ignoreCase = true)

@Composable
internal fun PhoneLibraryScreen(vm: AppViewModel) {
    val tokens = MyDouyinColors.current
    var selectedTab by rememberSaveable { mutableStateOf(PhoneLibraryTab.HISTORY) }
    var query by rememberSaveable { mutableStateOf("") }
    val scope = rememberCoroutineScope()
    val shelves = remember(vm) { LibraryShelves(vm, scope) }
    var menu by remember { mutableStateOf<CardMenuTarget?>(null) }
    var deleting by remember { mutableStateOf<DownloadItem?>(null) }
    val context = LocalContext.current
    val trimmed = query.trim()

    fun refresh(tab: PhoneLibraryTab) = when (tab) {
        PhoneLibraryTab.HISTORY -> vm.refreshHistory()
        PhoneLibraryTab.COLLECTIONS -> shelves.load(LibraryShelfGroup.COLLECTIONS)
        PhoneLibraryTab.BOOKSHELF -> shelves.load(LibraryShelfGroup.BOOKSHELF)
        PhoneLibraryTab.SOURCES -> vm.refreshSources()
        PhoneLibraryTab.DOWNLOADS -> vm.downloads.refresh()
    }
    LaunchedEffect(selectedTab) { if (selectedTab != PhoneLibraryTab.HISTORY) refresh(selectedTab) }
    // Searching the library looks through every shelf: the ones not opened yet load now.
    LaunchedEffect(trimmed.isNotEmpty()) {
        if (trimmed.isEmpty()) return@LaunchedEffect
        LibraryShelfGroup.entries.filterNot(shelves::loaded).forEach(shelves::load)
        if (vm.downloads.items.isEmpty()) vm.downloads.refresh()
    }

    Column(Modifier.fillMaxSize().imePadding()) {
        Column(
            Modifier.fillMaxWidth().background(tokens.canvas).padding(horizontal = 16.dp).padding(top = 8.dp, bottom = 12.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                PhoneText("片库", style = PhoneTypography.pageTitle.copy(fontSize = 24.sp, fontWeight = FontWeight.Bold), maxLines = 1)
                Row(
                    Modifier.clip(CircleShape).background(tokens.surfaceElevated).padding(horizontal = 9.dp, vertical = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Box(Modifier.size(6.dp).clip(CircleShape).background(tokens.positive))
                    PhoneText("七端同步", style = PhoneTypography.meta.copy(fontWeight = FontWeight.Medium), color = tokens.textSecondary, maxLines = 1)
                }
            }
            PhoneSearchBar(query, { query = it }, placeholder = "搜索片库：片名、作者、来源", modifier = Modifier.fillMaxWidth())
            if (trimmed.isEmpty()) {
                PhoneSegmentedControl(PhoneLibraryTab.entries, selectedTab, { it.label }, { selectedTab = it }, Modifier.fillMaxWidth())
            }
        }
        PhoneHairlineDivider(Modifier)

        val refreshing = when {
            trimmed.isNotEmpty() -> shelves.loading.values.any { it }
            selectedTab == PhoneLibraryTab.HISTORY -> vm.history is Load.Loading
            selectedTab == PhoneLibraryTab.COLLECTIONS -> shelves.loading[LibraryShelfGroup.COLLECTIONS] == true
            selectedTab == PhoneLibraryTab.BOOKSHELF -> shelves.loading[LibraryShelfGroup.BOOKSHELF] == true
            selectedTab == PhoneLibraryTab.SOURCES -> vm.sources is Load.Loading
            else -> vm.downloads.loading
        }
        PhonePullToRefreshBox(
            refreshing = refreshing,
            onRefresh = { if (trimmed.isEmpty()) refresh(selectedTab) else PhoneLibraryTab.entries.forEach(::refresh) },
            modifier = Modifier.weight(1f).fillMaxWidth(),
        ) {
            BoxWithConstraints(Modifier.fillMaxSize()) {
                val contentWidth = maxWidth - 32.dp
                val bottom = phoneListBottomPadding()
                val onLong: (MediaCard, List<MediaCard>) -> Unit = { card, list -> menu = CardMenuTarget(card, list, null) }
                when {
                    trimmed.isNotEmpty() -> LibrarySearchResults(vm, shelves, trimmed, contentWidth, bottom, onLong, { deleting = it }) {
                        if (!exportDownload(context, it)) vm.showToast("文件已不在本机")
                    }
                    selectedTab == PhoneLibraryTab.HISTORY -> LibraryHistoryTab(vm, bottom, onLong)
                    selectedTab == PhoneLibraryTab.SOURCES -> PhoneSourcesList(vm, inBrowse = false, bottomPadding = bottom)
                    selectedTab == PhoneLibraryTab.DOWNLOADS -> LibraryList(bottom) {
                        val groups = downloadGroups(vm.downloads.items)
                        if (groups.isEmpty()) {
                            item(key = "downloads-empty") {
                                LibraryEmpty(
                                    if (vm.downloads.loading) "正在读取离线下载…" else vm.downloads.error ?: "暂无离线下载",
                                    "在详情页、播放器或短视频的「下载」里加入，下载完成后没有网络也能在这里播放",
                                )
                            }
                        }
                        phoneDownloadItems(vm, groups, onExport = { if (!exportDownload(context, it)) vm.showToast("文件已不在本机") }, onDelete = { deleting = it })
                    }
                    else -> {
                        val group = LibraryShelfGroup.entries.first { it.forTab(selectedTab) }
                        LibraryList(bottom) { libraryShelfItems(vm, shelves, group, contentWidth, onLong, showEmpty = true) }
                    }
                }
            }
        }
    }
    menu?.let { PhoneCardActionSheet(vm, it) { menu = null } }
    deleting?.let { item ->
        PhoneConfirmSheet(
            title = "删除「${item.title}」？",
            message = if (item.phase == DownloadPhase.COMPLETED) "下载的文件会从本机删除" else "",
            onConfirm = { vm.downloads.delete(item) },
        ) { deleting = null }
    }
}

@Composable
private fun LibraryList(bottom: Dp, content: LazyListScope.() -> Unit) {
    LazyColumn(
        Modifier.fillMaxSize(),
        contentPadding = PaddingValues(top = 12.dp, bottom = bottom),
        verticalArrangement = Arrangement.spacedBy(12.dp),
        content = content,
    )
}

@Composable
private fun LibraryEmpty(title: String, subtitle: String) {
    Column(
        Modifier.fillMaxWidth().padding(horizontal = 32.dp, vertical = 48.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        PhoneText(title, style = PhoneTypography.sectionTitle)
        PhoneText(subtitle, style = PhoneTypography.caption, color = MyDouyinColors.current.textSecondary)
    }
}

/** A collection or bookshelf tab: each platform's cards under its own heading, then sign-in and retry hints. */
private fun LazyListScope.libraryShelfItems(
    vm: AppViewModel,
    shelves: LibraryShelves,
    group: LibraryShelfGroup,
    contentWidth: Dp,
    onLong: (MediaCard, List<MediaCard>) -> Unit,
    showEmpty: Boolean,
    query: String = "",
) {
    val hints = mutableListOf<Pair<Mode, LibraryShelfResult.Hint>>()
    var any = false
    shelves.visible(group).forEach { spec ->
        val result = shelves.results[spec.mode]
        if (result is LibraryShelfResult.Hint && query.isEmpty()) hints += spec.mode to result
        val items = shelves.items(spec).filter { query.isEmpty() || it.matches(query) }
        if (items.isEmpty()) return@forEach
        any = true
        item(key = "shelf-head:${spec.mode.id}") { ModeShelfHeader(vm, spec.mode, spec.title, items.size) }
        val style = if (spec.mode == Mode.HONGGUO && vm.hongguoList) PhoneCardStyle.HONGGUO_ROW else spec.style
        phoneCardRows(vm, "shelf:${spec.mode.id}", style, items, phoneGridColumns(style, contentWidth), { vm.openCard(it, items) }) { onLong(it, items) }
    }
    when {
        shelves.loading[group] == true -> item(key = "shelf-loading:${group.name}") {
            LibraryHintCard(vm, null, if (query.isEmpty()) "正在同步各平台的收藏…" else "正在同步各平台的收藏，结果还会增加…", login = false) {}
        }
        hints.isNotEmpty() -> hints.forEach { (mode, hint) ->
            item(key = "shelf-hint:${mode.id}") {
                LibraryHintCard(vm, mode, hint.message, hint.login) { shelves.load(group) }
            }
        }
        !any && showEmpty -> item(key = "shelf-empty:${group.name}") {
            if (group == LibraryShelfGroup.COLLECTIONS) {
                LibraryEmpty("暂无收藏追剧", "在红果、B 站、人人视频里追剧或收藏后，会集中显示在这里")
            } else {
                LibraryEmpty("书架与订阅为空", "在番茄小说加入书架、在喜马拉雅订阅节目后，会显示在这里")
            }
        }
    }
}

@Composable
private fun ModeShelfHeader(vm: AppViewModel, mode: Mode, title: String, count: Int) {
    PhoneSectionHeader(
        "$title · $count",
        leading = {
            ModeIcon(mode, vm.modeInfo(mode), vm.client?.endpoint?.apiBaseUrl, Modifier.size(20.dp).clip(RoundedCornerShape(5.dp)))
        },
    )
}

/** A signed-out platform (opens its login methods), a failed fetch (retries), or a progress note ([mode] null). */
@Composable
private fun LibraryHintCard(vm: AppViewModel, mode: Mode?, message: String, login: Boolean, onRetry: () -> Unit) {
    val tokens = MyDouyinColors.current
    PhoneCard(Modifier.fillMaxWidth().padding(horizontal = 16.dp)) {
        Row(Modifier.padding(12.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            if (mode != null) ModeIcon(mode, vm.modeInfo(mode), vm.client?.endpoint?.apiBaseUrl, Modifier.size(28.dp).clip(RoundedCornerShape(7.dp)))
            PhoneText(message, Modifier.weight(1f), style = PhoneTypography.caption, color = tokens.textSecondary, maxLines = 3)
            if (mode != null) {
                if (login) {
                    PhonePrimaryButton("登录", { vm.openAccount(mode) }, height = 32.dp, accent = modeAccentFor(mode, vm.modeInfo(mode), tokens.isDark))
                } else {
                    PhoneSecondaryButton("重试", onRetry, height = 32.dp)
                }
            }
        }
    }
}

/** Library search: history, every platform shelf and the downloads that match, each under its own heading. */
@Composable
private fun LibrarySearchResults(
    vm: AppViewModel,
    shelves: LibraryShelves,
    query: String,
    contentWidth: Dp,
    bottom: Dp,
    onLong: (MediaCard, List<MediaCard>) -> Unit,
    onDelete: (DownloadItem) -> Unit,
    onExport: (DownloadItem) -> Unit,
) {
    val history = vm.history.let { (it as? Load.Ready)?.value.orEmpty() }.filter {
        it.matches(query) || vm.modeInfo(it.source).label.contains(query, ignoreCase = true)
    }
    val downloads = vm.downloads.items.filter { it.matches(query) }
    val shelfHits = LibraryShelfGroup.entries.flatMap { g -> shelves.visible(g).flatMap { shelves.items(it) } }.any { it.matches(query) }
    val loading = shelves.loading.values.any { it }
    LibraryList(bottom) {
        if (history.isNotEmpty()) {
            item(key = "q-history-head") { PhoneSectionHeader("继续观看 · ${history.size}") }
            historyRows(vm, history, onLong)
        }
        LibraryShelfGroup.entries.forEach { libraryShelfItems(vm, shelves, it, contentWidth, onLong, showEmpty = false, query = query) }
        if (downloads.isNotEmpty()) {
            phoneDownloadItems(vm, listOf(DownloadGroup("离线下载", "${downloads.size} 个", null, downloads)), onExport, onDelete)
        }
        if (history.isEmpty() && downloads.isEmpty() && !shelfHits && !loading) {
            item(key = "q-empty") {
                LibraryEmpty("片库里没有「$query」", "搜的是继续观看、收藏追剧、书架订阅和离线下载；想找新内容请用「搜索」页")
            }
        }
    }
}

private fun LazyListScope.historyRows(vm: AppViewModel, cards: List<MediaCard>, onLong: (MediaCard, List<MediaCard>) -> Unit) {
    itemsIndexed(cards, key = { i, c -> "h:${c.source.id}:${c.id}:$i" }) { _, card ->
        Box(Modifier.padding(horizontal = 16.dp)) {
            LibraryHistoryRow(vm, card, onClick = { vm.openCard(card) }, onLongClick = { onLong(card, cards) })
        }
    }
}

@Composable
private fun LibraryHistoryTab(vm: AppViewModel, bottom: Dp, onLong: (MediaCard, List<MediaCard>) -> Unit) {
    val tokens = MyDouyinColors.current
    when (val h = vm.history) {
        Load.Loading -> StatusMessage("加载中…")
        is Load.Failed -> ErrorPane(vm, h.error, retry = vm::refreshHistory)
        is Load.Ready -> LibraryList(bottom) {
            if (h.value.isEmpty()) {
                item(key = "history-empty") { LibraryEmpty("暂无观看记录", "在发现页播放视频、阅读小说或听书后，进度会自动同步到这里") }
                return@LibraryList
            }
            item(key = "history-meta") {
                Row(Modifier.fillMaxWidth().padding(horizontal = 20.dp), horizontalArrangement = Arrangement.SpaceBetween) {
                    PhoneText("共 ${h.value.size} 条记录", style = PhoneTypography.meta, color = tokens.textTertiary)
                    PhoneText("长按卡片可删除", style = PhoneTypography.meta, color = tokens.textTertiary)
                }
            }
            if (h.value.any { it.source == Mode.YOUTUBE }) item(key = "history-youtube-clear") {
                ConfirmTwice("清空 YouTube 观看记录", "再点一次，清空本机的 YouTube 记录", vm::clearYouTubeHistory) { label, armed, tap ->
                    PhoneText(
                        label, style = PhoneTypography.meta, color = if (armed) tokens.danger else tokens.textSecondary, maxLines = 1,
                        modifier = Modifier.padding(horizontal = 12.dp).clip(CircleShape).clickable(role = Role.Button, onClick = tap).padding(8.dp),
                    )
                }
            }
            historyRows(vm, h.value, onLong)
        }
    }
}

@Composable
private fun LibraryHistoryRow(
    vm: AppViewModel,
    card: MediaCard,
    onClick: () -> Unit,
    onLongClick: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val modeInfo = vm.modeInfo(card.source)
    val apiBaseUrl = vm.client?.endpoint?.apiBaseUrl
    val modeAccent = modeAccentFor(card.source, modeInfo, tokens.isDark)
    val progress = if (card.progressSec > 0 && card.durationSec > 0) {
        (card.progressSec.toFloat() / card.durationSec.toFloat()).coerceIn(0.02f, 1f)
    } else {
        0f
    }
    val subtitle = cardMeta(card)
    val progressLabel = buildString {
        if (card.progressSec > 0) {
            val verb = when (card.source) {
                Mode.XIMALAYA -> "听到"
                Mode.FANQIE -> "读到"
                else -> "看到"
            }
            append("$verb ${formatTime(card.progressSec.toLong())}")
        }
        if (card.episode > 0 && card.totalEpisodes > 0) {
            if (isNotEmpty()) append(" · ")
            append("第 ${card.episode}/${card.totalEpisodes} 集")
        } else if (card.badge.isNotEmpty() && isEmpty()) {
            append(card.badge)
        }
    }

    PhoneCard(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(MyDouyinRadius.card),
        onClick = onClick,
        onLongClick = onLongClick,
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(10.dp),
            horizontalArrangement = Arrangement.spacedBy(12.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                modifier = Modifier
                    .size(width = 116.dp, height = 68.dp)
                    .clip(RoundedCornerShape(MyDouyinRadius.tile)),
            ) {
                Cover(
                    url = LocalCoverUrl.current(card),
                    modifier = Modifier.fillMaxSize(),
                )
                Row(
                    modifier = Modifier
                        .align(Alignment.TopStart)
                        .padding(5.dp)
                        .clip(RoundedCornerShape(MyDouyinRadius.badge))
                        .background(Color(0xB3000000))
                        .padding(horizontal = 5.dp, vertical = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    ModeIcon(
                        mode = card.source,
                        info = modeInfo,
                        apiBaseUrl = apiBaseUrl,
                        modifier = Modifier
                            .size(12.dp)
                            .clip(RoundedCornerShape(3.dp)),
                    )
                    Text(
                        text = card.badge.ifBlank { modeInfo.label },
                        style = MaterialTheme.typography.labelSmall.copy(
                            fontSize = 10.sp,
                            fontWeight = FontWeight.Medium,
                        ),
                        color = Color.White,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                if (progress > 0f) {
                    Box(
                        modifier = Modifier
                            .align(Alignment.BottomStart)
                            .fillMaxWidth()
                            .height(3.dp)
                            .background(Color(0x66FFFFFF)),
                    ) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth(progress)
                                .fillMaxHeight()
                                .background(progressFillFor(card.source, modeAccent)),
                        )
                    }
                }
            }

            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Text(
                    text = card.title.ifBlank { modeInfo.label },
                    style = MaterialTheme.typography.titleSmall.copy(
                        fontSize = 14.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        lineHeight = 19.sp,
                    ),
                    color = tokens.textPrimary,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                if (subtitle.isNotEmpty()) {
                    Text(
                        text = subtitle,
                        style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.sp),
                        color = tokens.textSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                if (progressLabel.isNotEmpty()) {
                    Text(
                        text = progressLabel,
                        style = MaterialTheme.typography.labelSmall.copy(
                            fontSize = 11.5.sp,
                            fontWeight = FontWeight.Medium,
                        ),
                        color = if (progress > 0f) modeAccent else tokens.textTertiary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}
