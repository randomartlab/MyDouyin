package dev.margbug.mydouyin.tv.ui

import androidx.compose.animation.Crossfade
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.gestures.LocalBringIntoViewSpec
import androidx.compose.foundation.horizontalScroll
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
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.itemsIndexed
import androidx.compose.foundation.lazy.grid.rememberLazyGridState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusDirection
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.focusRestorer
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.ChannelKind
import dev.margbug.mydouyin.tv.core.ChannelTab
import dev.margbug.mydouyin.tv.core.FeedPage
import dev.margbug.mydouyin.tv.core.FilterGroup
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import dev.margbug.mydouyin.tv.core.Shelf
import dev.margbug.mydouyin.tv.core.WebLoginSite
import dev.margbug.mydouyin.tv.core.isHongguoReservation
import dev.margbug.mydouyin.tv.remote.UiIntent
import dev.margbug.mydouyin.tv.ui.phone.LoadMoreNearEnd
import dev.margbug.mydouyin.tv.ui.phone.PhoneContinueResumeStrip
import dev.margbug.mydouyin.tv.ui.phone.PhoneDockBottomClearance
import dev.margbug.mydouyin.tv.ui.theme.TvColors

@OptIn(ExperimentalFoundationApi::class)
private val ColumnPivot = PivotSpec(0.42f)

@OptIn(ExperimentalFoundationApi::class)
private val RowPivot = PivotSpec(0.2f)

/** What a channel shows depends on its kind (contract §5 ChannelTab). */
@Composable
fun ChannelPane(vm: AppViewModel, tab: ChannelTab) {
    val info = vm.modeInfo()
    val searchable = modeSupportsSearch(vm.mode, info)
    val tvDiscovery = LocalIsTv.current && vm.mode == Mode.HONGGUO && tab.id == "discover"
    val discovery = if (tvDiscovery) vm.feeds[vm.feedKey(vm.mode, tab.id)] else null
    val channelFocus = if (tvDiscovery) remember { FocusRequester() } else null
    val themeFocus = remember { FocusRequester() }
    Column(Modifier.fillMaxSize()) {
        if (searchable && !LocalCompactTouch.current) {
            ModeSearchBar(vm, info, tab, channelFocus)
        }
        if (discovery?.hongguoThemes != null && channelFocus != null) {
            GridFilters(
                listOf(discovery.hongguoThemes), discovery.filter, filtersExpanded = false, toggleFilters = {},
                modifier = Modifier.focusRequester(themeFocus),
                optionModifier = Modifier.focusProperties { up = channelFocus }
                    .onFocusChanged { if (it.isFocused) vm.onNonCardContentFocused() },
                onSelect = { key, value -> if (discovery.filter[key] != value) vm.setFilter(key, value) },
            )
        }
        if (vm.mode == Mode.BILI && tab.id == "mine") {
            val collections = vm.feeds[vm.feedKey(vm.mode, tab.id)]?.filter?.get("tab") == "collections"
            Row(Modifier.padding(bottom = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                PillButton("概览", { vm.setFilter("tab", "") }, selected = !collections,
                    onFocus = { if (it) vm.onNonCardContentFocused() })
                PillButton("合集与订阅", { vm.setFilter("tab", "collections") }, selected = collections,
                    onFocus = { if (it) vm.onNonCardContentFocused() })
            }
        }
        val feedFocus = if (discovery?.hongguoThemes == null) Modifier else Modifier.focusProperties {
            onExit = { if (requestedFocusDirection == FocusDirection.Up) themeFocus.requestFocus() }
        }.focusGroup()
        Box(Modifier.weight(1f).fillMaxSize().then(feedFocus)) {
            when {
                tab.kind == ChannelKind.SOURCES -> SourcesPane(vm)
                tab.kind == ChannelKind.DISK -> DiskPane(vm)
                tab.kind == ChannelKind.LIVE && vm.mode == Mode.TVBOX -> LivePane(vm)
                else -> FeedPane(vm, tab)
            }
        }
    }
}

/** Compact right-pane top bar offering direct single-platform search (#469). */
@Composable
internal fun ModeSearchBar(vm: AppViewModel, info: ModeInfo, tab: ChannelTab, channelFocus: FocusRequester? = null) {
    val isTv = LocalIsTv.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = 4.dp, end = 4.dp, bottom = if (isTv) 4.dp else 8.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (channelFocus != null) {
            Row(
                Modifier.weight(1f).padding(end = 8.dp).horizontalScroll(rememberScrollState()).padding(4.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                vm.channels.valueOrNull.orEmpty().sortedByDescending { it.id == tab.id }.forEach { channel ->
                    val current = channel.id == tab.id
                    PillButton(
                        channel.title,
                        onClick = {
                            vm.selectChannel(channel)
                            vm.intent(UiIntent.EnterContent)
                        },
                        modifier = if (current) Modifier.focusRequester(channelFocus) else Modifier,
                        selected = current,
                        onFocus = { if (it) vm.onNonCardContentFocused() },
                    )
                }
            }
        } else {
            Text(
                text = "${info.label} · ${tab.title}",
                style = if (isTv) MaterialTheme.typography.titleMedium else MaterialTheme.typography.titleSmall,
                color = TvColors.textDim,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f).padding(end = 12.dp),
            )
        }
        if (vm.mode == Mode.HONGGUO) HongguoLayoutButton(vm, Modifier.padding(end = 8.dp))
        if (vm.mode == Mode.YOUTUBE) YouTubeLayoutButton(vm, Modifier.padding(end = 8.dp))
        PillButton(
            text = modeSearchButtonLabel(info),
            onClick = { vm.openModeSearch() },
            leading = "⌕",
            onFocus = { if (it) vm.onNonCardContentFocused() },
        )
    }
}

@Composable
internal fun HongguoLayoutButton(vm: AppViewModel, modifier: Modifier = Modifier) {
    PillButton(
        text = if (vm.hongguoList) "网格" else "列表",
        onClick = vm::toggleHongguoLayout,
        modifier = modifier,
        onFocus = { if (it) vm.onNonCardContentFocused() },
    )
}

@Composable
internal fun YouTubeLayoutButton(vm: AppViewModel, modifier: Modifier = Modifier) {
    PillButton(
        text = if (vm.youtubeList) "网格" else "列表",
        onClick = vm::toggleYouTubeLayout,
        modifier = modifier,
        onFocus = { if (it) vm.onNonCardContentFocused() },
    )
}

@Composable
private fun FeedPane(vm: AppViewModel, tab: ChannelTab) {
    val key = vm.feedKey(vm.mode, tab.id)
    var filtersExpanded by rememberSaveable(key) { mutableStateOf(false) }
    val state = vm.feeds[key] ?: return StatusMessage("加载中…")
    when (val load = state.load) {
        Load.Loading -> StatusMessage("加载中…")
        is Load.Failed -> ErrorPane(vm, load.error) { vm.reloadFeed() }
        is Load.Ready -> {
            val page = load.value
            val asGrid = tab.kind == ChannelKind.GRID || tab.kind == ChannelKind.SHORT_FEED || tab.kind == ChannelKind.LIVE ||
                page.shelves.isEmpty()
            if (asGrid) {
                GridFeed(vm, key, tab, page, state, filtersExpanded) { filtersExpanded = !filtersExpanded }
            } else ShelvesFeed(vm, key, tab.id, page)
        }
    }
}

/** Faded poster behind the hero header; it follows the debounced focused card. */
@Composable
fun HeroBackdrop(vm: AppViewModel) {
    val hero = vm.hero ?: return
    Crossfade(hero, label = "backdrop") { card ->
        val ground = TvColors.ground
        Box(Modifier.fillMaxSize()) {
            Cover(LocalCoverUrl.current(card), Modifier.fillMaxWidth(0.68f).fillMaxHeight(0.62f).align(Alignment.TopEnd), alpha = if (TvColors.isDark) 0.55f else 0.28f)
            Box(Modifier.fillMaxSize().background(Brush.horizontalGradient(0.25f to ground, 0.6f to ground.copy(alpha = 0.6f), 1f to Color.Transparent)))
            Box(Modifier.fillMaxSize().background(Brush.verticalGradient(0.3f to Color.Transparent, 0.62f to ground)))
        }
    }
}

@Composable
private fun HeroHeader(card: MediaCard?, compact: Boolean = false) {
    Column(Modifier.fillMaxWidth().height(if (compact) 136.dp else 176.dp).padding(top = 4.dp, end = 280.dp), verticalArrangement = Arrangement.Bottom) {
        if (card == null) return@Column
        Text(card.title, style = MaterialTheme.typography.headlineMedium, color = TvColors.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
        val meta = listOf(card.score.takeIf { it.isNotEmpty() }?.let { "★ $it" }, card.badge, card.author, card.subtitle)
            .filter { !it.isNullOrEmpty() }.joinToString("  ·  ")
        if (meta.isNotEmpty()) Text(meta, style = MaterialTheme.typography.bodyMedium, color = TvColors.textDim, maxLines = 2, modifier = Modifier.padding(top = 6.dp))
        if (card.progressSec > 0) {
            val verb = if (card.source == Mode.XIMALAYA) "听到" else "看到"
            Text(
                "$verb ${formatTime(card.progressSec.toLong())}" + if (card.totalEpisodes > 0) " · 第 ${card.episode.coerceAtLeast(1)}/${card.totalEpisodes} 集" else "",
                style = MaterialTheme.typography.labelMedium,
                color = TvColors.text,
                modifier = Modifier.padding(top = 8.dp),
            )
        }
    }
}

/** Horizontal modes: hero header plus rows; vertical modes: rows of 9:16 covers. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun ShelvesFeed(vm: AppViewModel, key: String, channel: String, page: FeedPage) {
    val isTv = LocalIsTv.current
    val horizontal = !vm.modeInfo().isVertical
    val continueRow = vm.history.valueOrNull?.filter { it.source == vm.mode && it.progressSec > 0 }.orEmpty()
    val shelves = buildList {
        if (horizontal && continueRow.isNotEmpty()) add(Shelf("continue", "继续观看", Aspect.LANDSCAPE, continueRow.take(20)))
        addAll(page.shelves.filter { it.items.isNotEmpty() })
        if (page.items.isNotEmpty()) add(Shelf("all", "全部", page.items.first().aspect, page.items))
    }
    if (shelves.isEmpty()) {
        StatusMessage("这里还没有内容")
        return
    }
    val compact = LocalCompactTouch.current
    Column(Modifier.fillMaxSize()) {
        if (compact) {
            PhoneContinueResumeStrip(vm, Modifier.padding(horizontal = 12.dp, vertical = 6.dp))
        }
        if (isTv && horizontal) {
            HeroHeader(
                card = vm.hero ?: page.hero ?: shelves.firstOrNull()?.items?.firstOrNull(),
                compact = modeSupportsSearch(vm.mode, vm.modeInfo()),
            )
        }
        CompositionLocalProvider(LocalBringIntoViewSpec provides ColumnPivot) {
            LazyColumn(
                Modifier.fillMaxSize().focusRestorer(),
                contentPadding = PaddingValues(
                    top = 12.dp,
                    bottom = if (isTv) 120.dp else if (compact) PhoneDockBottomClearance else 20.dp,
                    start = if (compact) 12.dp else 0.dp,
                    end = if (compact) 12.dp else 0.dp,
                ),
                verticalArrangement = Arrangement.spacedBy(20.dp),
            ) {
                itemsIndexed(shelves, key = { i, s -> "${s.id}:$i" }) { row, shelf -> ShelfRow(vm, key, channel, shelf, first = row == 0) }
            }
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun ShelfRow(vm: AppViewModel, key: String, channel: String, shelf: Shelf, first: Boolean) {
    val aspect = if (vm.modeInfo().isVertical && shelf.aspect == Aspect.LANDSCAPE) Aspect.VERTICAL else shelf.aspect
    val rowState = rememberLazyListState()
    if (shelf.hasMore) LoadMoreNearEnd(rowState, "$key/${shelf.id}", shelf.cursor) { vm.loadMoreShelf(vm.mode, channel, shelf.id) }
    Column {
        SectionTitle(shelf.title)
        CompositionLocalProvider(LocalBringIntoViewSpec provides RowPivot) {
            LazyRow(
                Modifier.focusRestorer(),
                state = rowState,
                horizontalArrangement = Arrangement.spacedBy(16.dp),
                contentPadding = PaddingValues(vertical = 10.dp, horizontal = 6.dp),
            ) {
                itemsIndexed(shelf.items, key = { i, c -> "${c.source.id}:${c.id}:$i" }) { i, card ->
                    val focusKey = "$key/${shelf.id}/${card.id}/$i"
                    MediaCardView(
                        card = card,
                        aspect = aspect,
                        onClick = { vm.openCard(card, shelf.items, if (shelf.id == "all") key else null) },
                        onLongClick = { vm.openCardMenu(card, focusKey, shelf.items, if (shelf.id == "all") key else null) },
                        onFocused = { vm.onCardFocused(card, focusKey, shelf.items, if (shelf.id == "all") key else null) },
                        restoreFocus = vm.restoreFocusKey == focusKey || (first && i == 0 && vm.restoreFocusKey == FOCUS_FIRST),
                        onRestored = { vm.restoreFocusKey = null },
                    )
                }
            }
        }
    }
}

internal fun gridFeedAspect(
    mode: Mode,
    isVerticalMode: Boolean,
    tab: ChannelTab,
    items: List<MediaCard>,
): Aspect = when {
    // Hongguo's 3:4 posters differ from the 9:16 episodes they open.
    mode == Mode.HONGGUO -> Aspect.PORTRAIT
    mode == Mode.DOUYIN && tab.id == "picks" -> Aspect.LANDSCAPE
    items.isNotEmpty() && items.all { it.aspect == Aspect.LANDSCAPE } -> Aspect.LANDSCAPE
    isVerticalMode -> Aspect.VERTICAL
    items.isNotEmpty() -> items.first().aspect
    else -> Aspect.LANDSCAPE
}

internal fun hongguoColumns(width: Dp, isTv: Boolean, list: Boolean): Int {
    val minWidth = when {
        list -> if (isTv) 320.dp else 272.dp
        isTv -> 120.dp
        else -> 90.dp
    }
    return tabletColumns(width, minWidth, 12.dp)
}

/**
 * How many columns a channel's grid has: one in YouTube's list view (#758). A phone's 9:16 grid has three
 * unless [shortCoversLarge]: Douyin's feed covers are 330 px on their short side, which two columns blew up
 * past twice their size (#813).
 */
internal fun feedGridColumns(
    mode: Mode, width: Dp, inset: Dp, aspect: Aspect, isTv: Boolean, hongguoList: Boolean, youtubeList: Boolean, spacing: Dp,
    shortCoversLarge: Boolean = false,
): Int = when {
    mode == Mode.HONGGUO -> hongguoColumns(width - inset * 2, isTv, hongguoList)
    mode == Mode.YOUTUBE && youtubeList -> 1
    isTv -> if (aspect == Aspect.LANDSCAPE) 4 else 6
    aspect == Aspect.VERTICAL && !shortCoversLarge && width >= DenseShortGridMinWidth && width < CompactTouchWidth -> 3
    else -> touchGridColumns(width, aspect, spacing)
}

/** Below this a phone keeps two columns of 9:16 covers: three would leave a title too few characters a line. */
internal val DenseShortGridMinWidth = 300.dp

internal fun touchGridColumns(availableWidth: Dp, aspect: Aspect, spacing: Dp): Int = when {
    availableWidth < 240.dp -> 1
    availableWidth < CompactTouchWidth -> 2
    else -> tabletColumns(availableWidth - 12.dp, cardWidth(aspect), spacing)
}

internal fun activeExtraFilterCount(groups: List<FilterGroup>, filter: Map<String, String>) =
    groups.drop(2).count { group ->
        val value = filter[group.key]
        !value.isNullOrEmpty() && value != "-1" && value != group.options.firstOrNull()?.value
    }

@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun GridFilters(
    groups: List<FilterGroup>,
    filter: Map<String, String>,
    filtersExpanded: Boolean,
    toggleFilters: () -> Unit,
    sideBySide: Boolean = false,
    /** Every group in its own row, with no toggle (a YouTube search's three, #758). */
    allRows: Boolean = false,
    modifier: Modifier = Modifier,
    optionModifier: Modifier = Modifier,
    onSelect: (String, String) -> Unit,
) {
    if (groups.isEmpty()) return
    Column(modifier.padding(bottom = 8.dp).focusRestorer(), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        @Composable
        fun FilterRow(group: FilterGroup, showToggle: Boolean = false) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(group.label, style = MaterialTheme.typography.labelMedium, color = TvColors.textDim, modifier = Modifier.width(56.dp))
                if (showToggle) {
                    val count = activeExtraFilterCount(groups, filter)
                    val label = when {
                        filtersExpanded -> "收起筛选"
                        count > 0 -> "筛选 · $count"
                        else -> "筛选"
                    }
                    PillButton(label, toggleFilters, selected = filtersExpanded || count > 0)
                }
                LazyRow(horizontalArrangement = Arrangement.spacedBy(8.dp), contentPadding = PaddingValues(vertical = 4.dp, horizontal = 4.dp)) {
                    itemsIndexed(group.options, key = { i, opt -> "${opt.value}:$i" }) { _, opt ->
                        val selected = (filter[group.key] ?: group.options.first().value) == opt.value
                        PillButton(
                            opt.label, { onSelect(group.key, opt.value) },
                            modifier = optionModifier.semantics { this.selected = selected },
                            selected = selected,
                        )
                    }
                }
            }
        }
        if (allRows) {
            groups.forEach { FilterRow(it) }
        } else if (sideBySide && groups.size == 2) {
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                groups.forEach { group -> Box(Modifier.weight(1f)) { FilterRow(group) } }
            }
        } else {
            groups.take(2).forEachIndexed { i, group -> FilterRow(group, i == 1 && groups.size > 2) }
        }
        if (!allRows && filtersExpanded && groups.size > 2) {
            Column(Modifier.heightIn(max = 210.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                groups.drop(2).forEach { FilterRow(it) }
            }
        }
    }
}

/** Filterable, paging grid. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun GridFeed(
    vm: AppViewModel, key: String, tab: ChannelTab, page: FeedPage, state: FeedState,
    filtersExpanded: Boolean, toggleFilters: () -> Unit,
) {
    val items = page.items.ifEmpty { page.shelves.flatMap { it.items } }
    val isTv = LocalIsTv.current
    val mode = vm.mode
    val aspect = gridFeedAspect(mode, vm.modeInfo().isVertical, tab, items)
    val hongguo = mode == Mode.HONGGUO
    val shortLandscape = hongguo && !isTv && !LocalCompactTouch.current && LocalConfiguration.current.screenHeightDp < 480
    val compact = LocalCompactTouch.current
    val youtubeList = mode == Mode.YOUTUBE && vm.youtubeList
    Column(Modifier.fillMaxSize()) {
        if (compact) {
            PhoneContinueResumeStrip(vm, Modifier.padding(horizontal = 12.dp, vertical = 6.dp))
        }
        // The phone's top bar is PhoneShell's; YouTube's grid/list switch sits over its grid instead.
        if (compact && mode == Mode.YOUTUBE) {
            Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp), horizontalArrangement = Arrangement.End) {
                YouTubeLayoutButton(vm)
            }
        }
        if (!isTv || state.hongguoThemes == null) {
            GridFilters(page.filters, state.filter, filtersExpanded, toggleFilters, sideBySide = shortLandscape, onSelect = vm::setFilter)
        }
        if (mode == Mode.HONGGUO && tab.id == "track" && state.filter["track"] == "reservations" && items.isNotEmpty()) {
            Text(
                text = if (isTv) "按菜单键或长按确定键可移除「已上线」或取消预约" else "长按卡片可移除「已上线」或取消预约",
                style = MaterialTheme.typography.labelMedium,
                color = TvColors.textDim,
                modifier = Modifier.padding(start = 6.dp, bottom = 4.dp),
            )
        }
        // A page left with less than a row once live rooms and 图文 are dropped fetches the next
        // at once: a TV loads more only as focus nears the end, which one card never asks for (#377).
        if (page.hasMore && items.size < 6) LaunchedEffect(key, page.nextCursor) { vm.loadMore(mode, tab.id) }
        if (items.isEmpty()) {
            val empty = gridEmptyState(mode, tab.id, state.filter, vm.isSignedIn(Mode.FANQIE))
            if (empty.showFanqieLoginActions) {
                StatusMessage(
                    empty.message,
                    actionLabel = if (!isTv && WebLoginSite.forMode(Mode.FANQIE) != null) "网页登录" else "登录番茄小说",
                    onAction = { vm.startLogin(Mode.FANQIE, preferWeb = !isTv) },
                    secondLabel = "桌面伴侣同步",
                    onSecond = { vm.showPage(Page.COMPANION) },
                )
            } else {
                StatusMessage(empty.message)
            }
            return@Column
        }
        BoxWithConstraints(Modifier.fillMaxSize()) {
            val inset = if (LocalCompactTouch.current) 0.dp else 6.dp
            val list = hongguo && vm.hongguoList
            val columns = feedGridColumns(mode, maxWidth, inset, aspect, isTv, vm.hongguoList, vm.youtubeList, if (hongguo) 12.dp else 16.dp, vm.shortCoversLarge)
            val dense = !isTv && aspect == Aspect.VERTICAL && columns >= 3 && maxWidth < CompactTouchWidth
            val spacing = if (hongguo) 12.dp else if (dense) 8.dp else 16.dp
            val grid = rememberLazyGridState()
            if (!isTv && page.hasMore) {
                LaunchedEffect(grid, key, page.nextCursor, columns, items.size) {
                    snapshotFlow {
                        val layout = grid.layoutInfo
                        layout.totalItemsCount == items.size && nearGridEnd(layout.visibleItemsInfo.lastOrNull()?.index, items.size, columns)
                    }.collect { nearEnd ->
                        if (nearEnd) vm.loadMore(mode, tab.id)
                    }
                }
            }
            CompositionLocalProvider(LocalBringIntoViewSpec provides ColumnPivot) {
                LazyVerticalGrid(
                    columns = GridCells.Fixed(columns),
                    modifier = Modifier.fillMaxSize().focusRestorer(),
                    state = grid,
                    contentPadding = PaddingValues(
                        top = 10.dp,
                        bottom = if (isTv) 120.dp else if (compact) PhoneDockBottomClearance else 20.dp,
                        start = if (compact) 12.dp else inset,
                        end = if (compact) 12.dp else inset,
                    ),
                    horizontalArrangement = Arrangement.spacedBy(spacing),
                    verticalArrangement = Arrangement.spacedBy(if (hongguo || dense) 12.dp else 18.dp),
                ) {
                    itemsIndexed(items, key = { i, c -> "${c.source.id}:${c.id}:$i" }) { i, card ->
                        val focusKey = "$key/grid/${card.id}/$i"
                        val cardLongClick: (() -> Unit)? = when {
                            card.cover.isNotBlank() || card.isHongguoReservation -> ({ vm.openCardMenu(card, focusKey, items, key) })
                            mode == Mode.HONGGUO && tab.id == "track" && state.filter["track"] == "recent" -> ({
                                vm.openCardMenu(card, focusKey, items, key)
                            })
                            mode == Mode.DOUYIN && (tab.id == "recommend" || tab.id == "picks") &&
                                !card.isLive && !card.isCollection -> ({
                                vm.openCardMenu(card, focusKey, items, key)
                            })
                            else -> null
                        }
                        MediaCardView(
                            card = card,
                            aspect = if (youtubeList) Aspect.LANDSCAPE else aspect,
                            width = null,
                            compactRow = list,
                            listRow = youtubeList,
                            onClick = { vm.openCard(card, items, key) },
                            onLongClick = cardLongClick,
                            onFocused = {
                                vm.onCardFocused(card, focusKey, items, key)
                                if (isTv && nearGridEnd(i, items.size, columns)) vm.loadMore(mode, tab.id)
                            },
                            restoreFocus = vm.restoreFocusKey == focusKey || (i == 0 && vm.restoreFocusKey == FOCUS_FIRST),
                            onRestored = { vm.restoreFocusKey = null },
                        )
                    }
                }
            }
        }
    }
}

internal data class GridEmptyState(
    val message: String,
    val showFanqieLoginActions: Boolean = false,
)

internal fun gridEmptyState(
    mode: Mode,
    tabId: String,
    filter: Map<String, String>,
    fanqieSignedIn: Boolean,
): GridEmptyState {
    if (mode == Mode.FANQIE && tabId == "shelf") {
        val comic = filter["kind"] == "comic"
        return when {
            comic && !fanqieSignedIn -> GridEmptyState(
                message = "还没有同步番茄漫剧收藏。登录番茄小说账号可同步云端漫剧收藏。",
                showFanqieLoginActions = true,
            )
            comic -> GridEmptyState(message = "暂无番茄漫剧收藏")
            !fanqieSignedIn -> GridEmptyState(
                message = "书架还是空的。登录番茄小说账号可同步云端书架与阅读进度。",
                showFanqieLoginActions = true,
            )
            else -> GridEmptyState(message = "这里还没有内容")
        }
    }
    if (mode == Mode.BILI && tabId == "mine" && filter["tab"] == "collections") {
        return GridEmptyState("还没有收藏的合集或订阅夹")
    }
    if (mode == Mode.BILI && tabId == "dynamic") {
        return GridEmptyState(
            message = if (filter["type"] == "video") "暂无关注 UP 主的新视频" else "暂无关注 UP 主的新动态",
        )
    }
    if (mode == Mode.DOUYIN && tabId == "mine") {
        return GridEmptyState(
            message = when (filter["tab"].orEmpty()) {
                "", "following" -> "还没有关注的创作者"
                "likes" -> "还没有喜欢的视频"
                "collect" -> "还没有收藏的视频"
                "mix" -> "还没有收藏的合集"
                "watch_later" -> "稍后再看还是空的"
                "public_posts" -> "没有标记为公开的作品"
                "posts" -> "还没有发布作品"
                else -> "这里还没有内容"
            },
        )
    }
    return GridEmptyState(message = "这里还没有内容")
}

internal fun tabletColumns(width: Dp, cardWidth: Dp, spacing: Dp): Int =
    ((width + spacing) / (cardWidth + spacing)).toInt().coerceAtLeast(1)

internal fun nearGridEnd(lastVisible: Int?, total: Int, columns: Int): Boolean =
    lastVisible != null && total > 0 && lastVisible >= total - columns * 2
