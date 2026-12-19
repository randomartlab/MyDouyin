package dev.margbug.mydouyin.tv.ui.phone

import androidx.activity.compose.BackHandler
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
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.SearchResponse
import dev.margbug.mydouyin.tv.core.SearchSection
import dev.margbug.mydouyin.tv.core.isUserCard
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.NEED_LOCAL_T3
import dev.margbug.mydouyin.tv.ui.Cover
import dev.margbug.mydouyin.tv.ui.ErrorPane
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.LocalCoverUrl
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.ModeGroup
import dev.margbug.mydouyin.tv.ui.SearchSubmission
import dev.margbug.mydouyin.tv.ui.StatusMessage
import dev.margbug.mydouyin.tv.ui.T3Diagnostics
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneCard
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSearchBar
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSectionGroup
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSegmentedControl
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.modeAccentFor
import dev.margbug.mydouyin.tv.ui.designsystem.onModeAccentInkFor
import dev.margbug.mydouyin.tv.ui.modeSupportsSearch
import dev.margbug.mydouyin.tv.ui.nearRowEnd
import dev.margbug.mydouyin.tv.ui.searchQueueFeedKey
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import dev.margbug.mydouyin.tv.ui.valueOrNull
import kotlinx.coroutines.launch

private fun SearchSection.phoneRenderAsGrid(singleMode: Boolean): Boolean =
    singleMode && kind != "user" && kind != "live"

@Composable
internal fun PhoneSearchScreen(vm: AppViewModel) {
    val tokens = MyDouyinColors.current
    val state = vm.search
    val locked = state.lockedMode
    val lockedInfo = locked?.let { vm.modeInfo(it) }
    val keyboard = LocalSoftwareKeyboardController.current
    val focus = LocalFocusManager.current
    val activeAccent = locked?.let { modeAccentFor(it, lockedInfo, tokens.isDark) } ?: LocalAccent.current
    val activeOnAccent = locked?.let { onModeAccentInkFor(it, tokens.isDark) } ?: MyDouyinColors.onAccent
    val visibleModes = remember(vm.hiddenModes, vm.modes) {
        ModeGroup.visibleModes(vm.hiddenModes, vm.modes).filter { modeSupportsSearch(it, vm.modeInfo(it)) }
    }

    // A plugin declaring `ai_search` also answers plain-words questions (iOS 「搜索 / AI 找片」).
    val aiCapable = locked != null && lockedInfo?.capabilities?.any { it.equals("ai_search", ignoreCase = true) } == true
    var aiMode by rememberSaveable(locked?.id) { mutableStateOf(false) }
    val aiActive = aiCapable && aiMode
    var menu by remember { mutableStateOf<CardMenuTarget?>(null) }
    val hotModes = remember(visibleModes) { HotSearchModes.filter { it in visibleModes } }
    val hotByMode = remember { mutableStateMapOf<Mode, List<String>>() }
    LaunchedEffect(locked == null, hotModes) {
        if (locked != null) return@LaunchedEffect
        val c = vm.client ?: return@LaunchedEffect
        hotModes.filter { it !in hotByMode }.forEach { m ->
            launch { hotByMode[m] = runCatching { c.suggest("", m).hot }.getOrDefault(emptyList()) }
        }
    }

    BackHandler(enabled = locked != null) { vm.exitModeSearch() }

    fun submit(word: String, allSources: Boolean = locked == null) {
        val trimmed = word.trim()
        if (trimmed.isEmpty()) return
        if (trimmed != state.text) vm.setSearchText(trimmed)
        if (aiActive) vm.aiSearch(locked, trimmed) else vm.submitSearch(trimmed, allSources = allSources)
        keyboard?.hide()
        focus.clearFocus()
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .imePadding(),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .background(tokens.canvas),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            // Header row: title + optional back/scope badge when locked to a single platform
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 16.dp, end = 16.dp, top = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                if (lockedInfo != null) {
                    PhoneIconButton(
                        icon = PhoneIcons.ArrowLeft,
                        contentDescription = "返回",
                        onClick = { vm.exitModeSearch() },
                        size = 34.dp,
                        iconSize = 16.dp,
                    )
                }
                Text(
                    text = "搜索",
                    style = MaterialTheme.typography.headlineSmall.copy(
                        fontSize = 24.sp,
                        fontWeight = FontWeight.Bold,
                    ),
                    color = tokens.textPrimary,
                    maxLines = 1,
                )
                val scopeBadgeText = lockedInfo?.label ?: "全平台"
                val scopeBadgeBg = if (lockedInfo != null) {
                    activeAccent.copy(alpha = if (tokens.isDark) 0.20f else 0.13f)
                } else {
                    tokens.surfaceElevated
                }
                val scopeBadgeFg = if (lockedInfo != null) activeAccent else tokens.textSecondary
                Box(
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(scopeBadgeBg)
                        .padding(horizontal = 10.dp, vertical = 4.dp),
                ) {
                    Text(
                        text = scopeBadgeText,
                        style = MaterialTheme.typography.labelSmall.copy(
                            fontSize = 11.5.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = scopeBadgeFg,
                        maxLines = 1,
                    )
                }
            }

            // Search bar with inline primary submit pill
            PhoneSearchBar(
                value = state.text,
                onValueChange = vm::setSearchText,
                placeholder = if (lockedInfo != null) "搜索 ${lockedInfo.label}" else "搜索所有平台",
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp),
                accent = activeAccent,
                onSearch = { submit(state.text) },
                trailing = {
                    PhonePrimaryButton(
                        label = "搜索",
                        onClick = { submit(state.text) },
                        accent = activeAccent,
                        onAccent = activeOnAccent,
                        height = 32.dp,
                    )
                },
            )

            // Horizontal platform scope chip strip
            val chipRowState = rememberLazyListState()
            LaunchedEffect(locked, visibleModes) {
                val targetIndex = if (locked == null) 0 else {
                    val idx = visibleModes.indexOf(locked)
                    if (idx >= 0) idx + 1 else 0
                }
                val layout = chipRowState.layoutInfo
                val item = layout.visibleItemsInfo.firstOrNull { it.index == targetIndex }
                if (item == null || item.offset < 0 || item.offset + item.size > layout.viewportEndOffset) {
                    chipRowState.scrollToItem(targetIndex)
                }
            }
            LazyRow(
                state = chipRowState,
                contentPadding = PaddingValues(horizontal = 16.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                modifier = Modifier.padding(bottom = 10.dp),
            ) {
                item(key = "scope-all") {
                    PhoneChip(
                        label = "全部",
                        selected = locked == null,
                        accent = LocalAccent.current,
                        onClick = {
                            val query = state.text.trim().ifEmpty { state.submission?.query.orEmpty() }
                            val alreadyGlobal = locked == null && (
                                query.isEmpty() ||
                                    (state.submission?.mode == null && state.submission?.query == query)
                                )
                            if (!alreadyGlobal) {
                                vm.openGlobalSearch()
                                if (query.isNotEmpty()) {
                                    if (vm.search.text != query) vm.setSearchText(query)
                                    vm.submitSearch(query, allSources = true)
                                    keyboard?.hide()
                                    focus.clearFocus()
                                }
                            }
                        },
                    )
                }
                items(visibleModes, key = { it.id }) { m ->
                    val info = vm.modeInfo(m)
                    val chipAccent = modeAccentFor(m, info, tokens.isDark)
                    PhoneChip(
                        label = info.label,
                        selected = locked == m,
                        accent = chipAccent,
                        onClick = {
                            if (locked != m) {
                                val prevQuery = state.text.trim().ifEmpty { state.submission?.query.orEmpty() }
                                val hadSubmission = state.submission != null
                                vm.openModeSearch(m)
                                if (prevQuery.isNotEmpty()) {
                                    vm.setSearchText(prevQuery)
                                    if (hadSubmission) {
                                        vm.submitSearch(prevQuery, allSources = false)
                                        keyboard?.hide()
                                        focus.clearFocus()
                                    }
                                }
                            }
                        },
                    )
                }
            }

            if (aiCapable) {
                PhoneSegmentedControl(
                    items = listOf(false, true),
                    selected = aiMode,
                    label = { if (it) "AI 找片" else "搜索" },
                    onSelect = {
                        aiMode = it
                        if (!it) vm.clearAiSearch()
                    },
                    modifier = Modifier.padding(start = 16.dp, end = 16.dp, bottom = 10.dp),
                )
            }

            PhoneHairlineDivider(Modifier)
        }

        BoxWithConstraints(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth(),
        ) {
            val availableWidth = maxWidth
            val listState = rememberLazyListState()
            val submission = state.submission
            val ready = submission?.load?.valueOrNull
            val primaryGridSection = remember(submission?.mode, ready) {
                if (submission?.mode == null) null
                else ready?.sections?.lastOrNull { it.phoneRenderAsGrid(singleMode = true) && it.nextCursor.isNotEmpty() }
            }
            if (primaryGridSection != null) {
                LaunchedEffect(
                    listState,
                    primaryGridSection.sectionKey,
                    primaryGridSection.nextCursor,
                    primaryGridSection.items.size,
                ) {
                    snapshotFlow {
                        val layout = listState.layoutInfo
                        val total = layout.totalItemsCount
                        val last = layout.visibleItemsInfo.lastOrNull()?.index
                        last != null && total > 0 && last >= total - 3
                    }.collect { nearEnd ->
                        if (nearEnd) vm.loadMoreSearch(primaryGridSection)
                    }
                }
            }

            LazyColumn(
                state = listState,
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(top = 12.dp, bottom = phoneListBottomPadding()),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                if (aiActive) {
                    phoneAiSearchItems(vm, locked, activeAccent, availableWidth) { menu = it }
                } else if (submission == null) {
                    if (state.text.isBlank()) {
                        val recent = state.suggest.recent.distinct()
                        // 全部 shows each hot-search platform's top five; one platform shows its whole list.
                        val previews = if (locked == null) hotModes.mapNotNull { m -> hotByMode[m]?.takeIf { it.isNotEmpty() }?.let { m to it.take(5) } } else emptyList()
                        val hot = if (locked == null) emptyList() else state.suggest.hot.distinct()
                        previews.forEach { (m, words) ->
                            item(key = "idle-hot:${m.id}") {
                                HotTrendsSection(
                                    title = "${vm.modeInfo(m).label}热搜",
                                    words = words,
                                    accent = modeAccentFor(m, vm.modeInfo(m), tokens.isDark),
                                    onPick = { word ->
                                        vm.openModeSearch(m)
                                        vm.setSearchText(word)
                                        vm.submitSearch(word, allSources = false)
                                        keyboard?.hide()
                                        focus.clearFocus()
                                    },
                                    actionLabel = "查看全部",
                                    onAction = { vm.openModeSearch(m) },
                                )
                            }
                        }
                        if (recent.isNotEmpty()) {
                            item(key = "idle-recent") {
                                RecentSearchSection(
                                    words = recent,
                                    onPick = { submit(it) },
                                    onDelete = vm::deleteRecent,
                                    onClearAll = { vm.deleteRecent("") },
                                )
                            }
                        }
                        if (hot.isNotEmpty()) {
                            item(key = "idle-hot") {
                                HotTrendsSection(
                                    title = "${lockedInfo?.label.orEmpty()}热搜榜",
                                    words = hot,
                                    accent = activeAccent,
                                    onPick = { submit(it) },
                                )
                            }
                        }
                        if (recent.isEmpty() && hot.isEmpty() && previews.isEmpty()) {
                            item(key = "idle-empty") {
                                StatusMessage(
                                    if (lockedInfo != null) "输入关键词搜索 ${lockedInfo.label}" else "输入关键词搜索全平台内容",
                                )
                            }
                        }
                    } else {
                        val suggestions = state.suggest.suggestions.distinct()
                        if (suggestions.isNotEmpty()) {
                            item(key = "typing-suggestions") {
                                SuggestionsSection(
                                    words = suggestions,
                                    onPick = { submit(it) },
                                )
                            }
                        } else {
                            item(key = "typing-direct") {
                                PhoneSectionGroup(
                                    modifier = Modifier.padding(horizontal = 16.dp),
                                ) {
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clickable(role = Role.Button) { submit(state.text) }
                                            .padding(horizontal = 14.dp, vertical = 13.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                                    ) {
                                        PhoneIcon(
                                            icon = PhoneIcons.Search,
                                            contentDescription = null,
                                            modifier = Modifier.size(16.dp),
                                            tint = activeAccent,
                                        )
                                        Text(
                                            text = "搜索「${state.text.trim()}」",
                                            style = MaterialTheme.typography.bodyMedium.copy(
                                                fontSize = 14.5.sp,
                                                fontWeight = FontWeight.Medium,
                                            ),
                                            color = tokens.textPrimary,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.weight(1f),
                                        )
                                        PhoneIcon(
                                            icon = PhoneIcons.ArrowUpRight,
                                            contentDescription = null,
                                            modifier = Modifier.size(16.dp),
                                            tint = tokens.textTertiary,
                                        )
                                    }
                                }
                            }
                        }
                    }
                } else {
                    val filterGroups = submission.filterGroups
                    if (submission.mode != null && filterGroups.isNotEmpty()) item(key = "res-filters") {
                        FilterChipBar(filterGroups, submission.filter, expanded = true, onToggle = {}, onSelect = vm::setSearchFilter, collapsible = false)
                    }
                    when (val result = submission.load) {
                        Load.Loading -> item(key = "res-loading") {
                            StatusMessage("正在搜索「${submission.query}」…")
                        }
                        is Load.Failed -> item(key = "res-error") {
                            ErrorPane(vm, result.error, retry = vm::retrySearch)
                        }
                        is Load.Ready -> phoneSearchResultItems(
                            vm = vm,
                            submission = submission,
                            result = result.value,
                            availableWidth = availableWidth,
                        ) { menu = it }
                    }
                }
            }
        }
    }
    menu?.let { PhoneCardActionSheet(vm, it) { menu = null } }
}

/** Built-in platforms whose core adapter has a hot-search list (`Hot` in internal/core). */
private val HotSearchModes = listOf(Mode.DOUYIN, Mode.BILI, Mode.HONGGUO, Mode.RENREN, Mode.XIMALAYA)

@Composable
private fun RecentSearchSection(
    words: List<String>,
    onPick: (String) -> Unit,
    onDelete: (String) -> Unit,
    onClearAll: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 4.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = "最近搜索",
                style = MaterialTheme.typography.labelLarge.copy(
                    fontSize = 13.sp,
                    fontWeight = FontWeight.SemiBold,
                ),
                color = tokens.textSecondary,
            )
            Row(
                modifier = Modifier
                    .clip(CircleShape)
                    .clickable(role = Role.Button, onClick = onClearAll)
                    .padding(horizontal = 6.dp, vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                PhoneIcon(
                    icon = PhoneIcons.Trash,
                    contentDescription = null,
                    modifier = Modifier.size(13.dp),
                    tint = tokens.textTertiary,
                )
                Text(
                    text = "清空",
                    style = MaterialTheme.typography.labelMedium.copy(fontSize = 12.5.sp),
                    color = tokens.textTertiary,
                )
            }
        }

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            words.forEach { word ->
                Row(
                    modifier = Modifier
                        .height(32.dp)
                        .clip(CircleShape)
                        .background(tokens.surface)
                        .border(1.dp, tokens.hairline, CircleShape)
                        .clickable(role = Role.Button) { onPick(word) }
                        .padding(start = 12.dp, end = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Text(
                        text = word,
                        style = MaterialTheme.typography.labelMedium.copy(fontSize = 13.sp),
                        color = tokens.textPrimary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    Box(
                        modifier = Modifier
                            .size(22.dp)
                            .clip(CircleShape)
                            .semantics { contentDescription = "删除最近搜索 $word" }
                            .clickable(role = Role.Button) { onDelete(word) },
                        contentAlignment = Alignment.Center,
                    ) {
                        PhoneIcon(
                            icon = PhoneIcons.Close,
                            contentDescription = null,
                            modifier = Modifier.size(12.dp),
                            tint = tokens.textTertiary,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun HotTrendsSection(
    title: String,
    words: List<String>,
    accent: Color,
    onPick: (String) -> Unit,
    actionLabel: String? = null,
    onAction: () -> Unit = {},
) {
    val tokens = MyDouyinColors.current
    PhoneSectionGroup(
        title = title,
        modifier = Modifier.padding(horizontal = 16.dp),
        trailingHeader = actionLabel?.let {
            {
                PhoneText(
                    it,
                    Modifier.clip(CircleShape).clickable(role = Role.Button, onClick = onAction).padding(horizontal = 6.dp, vertical = 2.dp),
                    style = PhoneTypography.meta.copy(fontWeight = FontWeight.Medium),
                    color = accent,
                    maxLines = 1,
                )
            }
        },
    ) {
        words.forEachIndexed { index, word ->
            val topRank = index < 3
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clickable(role = Role.Button) { onPick(word) }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Text(
                    text = "${index + 1}",
                    style = MaterialTheme.typography.labelLarge.copy(
                        fontSize = 14.sp,
                        fontWeight = if (topRank) FontWeight.Bold else FontWeight.Medium,
                        fontFeatureSettings = "tnum",
                    ),
                    color = if (topRank) accent else tokens.textTertiary,
                    modifier = Modifier.width(24.dp),
                )
                Text(
                    text = word,
                    style = MaterialTheme.typography.bodyMedium.copy(
                        fontSize = 14.5.sp,
                        fontWeight = if (topRank) FontWeight.Medium else FontWeight.Normal,
                    ),
                    color = tokens.textPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                PhoneIcon(
                    icon = PhoneIcons.ArrowUpRight,
                    contentDescription = null,
                    modifier = Modifier.size(15.dp),
                    tint = tokens.textTertiary,
                )
            }
            if (index < words.lastIndex) {
                PhoneHairlineDivider(Modifier.padding(start = 48.dp))
            }
        }
    }
}

@Composable
private fun SuggestionsSection(
    words: List<String>,
    onPick: (String) -> Unit,
) {
    val tokens = MyDouyinColors.current
    PhoneSectionGroup(
        title = "猜你想搜",
        modifier = Modifier.padding(horizontal = 16.dp),
    ) {
        words.forEachIndexed { index, word ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clickable(role = Role.Button) { onPick(word) }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                PhoneIcon(
                    icon = PhoneIcons.Search,
                    contentDescription = null,
                    modifier = Modifier.size(15.dp),
                    tint = tokens.textTertiary,
                )
                Text(
                    text = word,
                    style = MaterialTheme.typography.bodyMedium.copy(fontSize = 14.5.sp),
                    color = tokens.textPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                PhoneIcon(
                    icon = PhoneIcons.ArrowUpRight,
                    contentDescription = null,
                    modifier = Modifier.size(15.dp),
                    tint = tokens.textTertiary,
                )
            }
            if (index < words.lastIndex) {
                PhoneHairlineDivider(Modifier.padding(start = 39.dp))
            }
        }
    }
}

private fun LazyListScope.phoneSearchResultItems(
    vm: AppViewModel,
    submission: SearchSubmission,
    result: SearchResponse,
    availableWidth: Dp,
    onLongPress: (CardMenuTarget) -> Unit,
) {
    val scope = submission.mode?.let { vm.modeInfo(it).label } ?: "全部平台"
    val singleMode = submission.mode != null
    val hongguo = submission.mode == Mode.HONGGUO
    val totalCount = result.sections.sumOf { it.items.size }
    val hasMoreAny = result.sections.any { it.nextCursor.isNotEmpty() }
    val contentWidth = (availableWidth - 32.dp).coerceAtLeast(240.dp)

    item(key = "phone-search-header") {
        Row(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            PhoneText(
                "「${submission.query}」· $scope · $totalCount${if (hasMoreAny) "+" else ""} 条结果",
                Modifier.weight(1f),
                style = PhoneTypography.label,
                color = MyDouyinColors.current.textSecondary,
                maxLines = 1,
            )
            if (hongguo) HongguoViewToggle(vm)
        }
    }

    if (result.sections.isEmpty()) {
        item(key = "phone-search-empty") { StatusMessage("没有找到「${submission.query}」的相关结果") }
        return
    }

    result.sections.forEach { section ->
        val secKey = section.sectionKey
        val loadingMore = secKey in submission.loadingMoreKeys
        val qKey = searchQueueFeedKey(submission.query, secKey)
        val style = phoneCardStyleFor(section.source, vm.hongguoList, section.items.firstOrNull())
        val open: (MediaCard) -> Unit = { vm.openCard(it, section.items, qKey) }
        val longPress: (MediaCard) -> Unit = { onLongPress(CardMenuTarget(it, section.items, qKey)) }
        // In the 全部 overview a list-style platform shows its first few rows; 查看全部 narrows the search to it.
        val preview = !singleMode && style.isRow && section.kind != "user"

        item(key = "phone-sec-title:$secKey") {
            val countSuffix = if (section.nextCursor.isNotEmpty()) "+" else ""
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                PhoneSectionHeader(
                    "${section.label} · ${section.items.size}$countSuffix",
                    leading = {
                        ModeIcon(
                            section.source, vm.modeInfo(section.source), vm.client?.endpoint?.apiBaseUrl,
                            Modifier.size(20.dp).clip(RoundedCornerShape(5.dp)),
                        )
                    },
                    actionLabel = if (!singleMode && section.items.isNotEmpty()) "查看全部" else null,
                    onAction = {
                        vm.openModeSearch(section.source)
                        vm.setSearchText(submission.query)
                        vm.submitSearch(submission.query, allSources = false)
                    },
                )
                if (section.source == Mode.TVBOX && vm.settings.tvboxLocalT3) {
                    Box(Modifier.padding(horizontal = 16.dp)) { T3Diagnostics(section.localType3, section.skippedType3) }
                }
            }
        }

        when {
            section.items.isEmpty() -> if (singleMode && section.error.isEmpty()) item(key = "phone-sec-empty:$secKey") {
                PhoneText("没有找到相关结果", Modifier.padding(horizontal = 16.dp), style = PhoneTypography.caption, color = MyDouyinColors.current.textSecondary)
            }
            section.kind == "user" -> item(key = "phone-sec-users:$secKey") {
                LazyRow(horizontalArrangement = Arrangement.spacedBy(10.dp), contentPadding = PaddingValues(horizontal = 16.dp, vertical = 2.dp)) {
                    itemsIndexed(section.items, key = { i, c -> "${c.source.id}:${c.id}:$i" }) { _, card ->
                        PhoneUserCardView(card = card, onClick = { vm.openCard(card, section.items) })
                    }
                }
            }
            preview -> phoneCardRows(vm, "phone-sec-preview:$secKey", style, section.items.take(3), 1, open, onLongClick = longPress)
            section.phoneRenderAsGrid(singleMode) -> {
                phoneCardRows(vm, "phone-sec-grid:$secKey", style, section.items, phoneGridColumns(style, contentWidth), open, onLongClick = longPress)
                if (section.error.isEmpty() && (section.nextCursor.isNotEmpty() || loadingMore)) item(key = "phone-sec-more:$secKey") {
                    Box(Modifier.fillMaxWidth().padding(vertical = 6.dp), contentAlignment = Alignment.Center) {
                        if (loadingMore) {
                            PhoneText("正在加载更多…", style = PhoneTypography.meta, color = MyDouyinColors.current.textSecondary)
                        } else {
                            PhoneSecondaryButton(label = "加载更多", onClick = { vm.loadMoreSearch(section) }, height = 36.dp)
                        }
                    }
                }
            }
            else -> item(key = "phone-sec-row:$secKey") {
                PhoneSearchHorizontalRow(vm, section, style.inRail(), loadingMore, open, longPress)
            }
        }

        if (section.error.isNotEmpty()) {
            item(key = "phone-sec-err:$secKey") {
                PhoneSectionErrorCard(vm = vm, submission = submission, section = section, loadingMore = loadingMore)
            }
        }
    }
}

@Composable
private fun PhoneSearchHorizontalRow(
    vm: AppViewModel,
    section: SearchSection,
    style: PhoneCardStyle,
    loadingMore: Boolean,
    open: (MediaCard) -> Unit,
    longPress: (MediaCard) -> Unit,
) {
    val rowState = rememberLazyListState()
    if (section.nextCursor.isNotEmpty()) {
        LaunchedEffect(rowState, section.sectionKey, section.nextCursor, section.items.size) {
            snapshotFlow {
                nearRowEnd(rowState.layoutInfo.visibleItemsInfo.lastOrNull()?.index, section.items.size)
            }.collect { nearEnd ->
                if (nearEnd) vm.loadMoreSearch(section)
            }
        }
    }
    LazyRow(
        state = rowState,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 2.dp),
        verticalAlignment = Alignment.Top,
    ) {
        itemsIndexed(section.items, key = { i, c -> "${c.source.id}:${c.id}:$i" }) { _, card ->
            if (card.isUserCard) {
                PhoneUserCardView(card = card, onClick = { vm.openCard(card, section.items) })
            } else {
                PhoneEditorialCard(
                    vm, style, card,
                    onClick = { open(card) },
                    onLongClick = { longPress(card) },
                    modifier = Modifier.width(style.railWidth),
                    list = section.items,
                )
            }
        }
        if (section.error.isEmpty() && (section.nextCursor.isNotEmpty() || loadingMore)) {
            item(key = "phone-row-more:${section.sectionKey}") {
                Box(Modifier.padding(top = 42.dp, end = 6.dp), contentAlignment = Alignment.Center) {
                    if (loadingMore) {
                        PhoneText("加载中…", style = PhoneTypography.meta, color = MyDouyinColors.current.textSecondary)
                    } else {
                        PhoneSecondaryButton(label = "更多", onClick = { vm.loadMoreSearch(section) }, height = 34.dp)
                    }
                }
            }
        }
    }
}

/** The plugin's AI answer above the titles it found (iOS `SearchAIAnswerCell`). */
@Composable
private fun SearchAIAnswerCell(answer: String, label: String, accent: Color) {
    PhoneCard(Modifier.fillMaxWidth().padding(horizontal = 16.dp), shape = RoundedCornerShape(MyDouyinRadius.control)) {
        Column(Modifier.padding(horizontal = 16.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            PhoneText("AI 找片 · $label", style = PhoneTypography.badge, color = accent)
            PhoneText(answer, style = PhoneTypography.body)
        }
    }
}

/** 「AI 找片」 results: the question's state, the answer, and the titles as the platform's cards. */
private fun LazyListScope.phoneAiSearchItems(
    vm: AppViewModel,
    mode: Mode,
    accent: Color,
    availableWidth: Dp,
    onLongPress: (CardMenuTarget) -> Unit,
) {
    val ui = vm.aiSearchUi?.takeIf { it.mode == mode }
    val label = vm.modeInfo(mode).label
    when (val load = ui?.load) {
        null -> item(key = "ai-idle") { StatusMessage("用一句话描述想看的内容，$label 帮你找片") }
        Load.Loading -> item(key = "ai-loading") { StatusMessage("AI 正在找「${ui.prompt}」…") }
        is Load.Failed -> item(key = "ai-error") { ErrorPane(vm, load.error) { vm.aiSearch(mode, ui.prompt) } }
        is Load.Ready -> {
            val found = load.value
            if (found.answer.isNotBlank()) item(key = "ai-answer") { SearchAIAnswerCell(found.answer, label, accent) }
            if (found.items.isEmpty() && found.answer.isBlank()) {
                item(key = "ai-empty") { StatusMessage("没有找到「${ui.prompt}」相关内容") }
            }
            val style = phoneCardStyleFor(mode, vm.hongguoList, found.items.firstOrNull())
            val contentWidth = (availableWidth - 32.dp).coerceAtLeast(240.dp)
            phoneCardRows(
                vm, "ai-items", style, found.items, phoneGridColumns(style, contentWidth),
                { vm.openCard(it, found.items) },
            ) { onLongPress(CardMenuTarget(it, found.items, null)) }
        }
    }
}

@Composable
private fun PhoneUserCardView(
    card: MediaCard,
    onClick: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val coverUrl = LocalCoverUrl.current(card)
    PhoneCard(
        modifier = Modifier.width(172.dp),
        shape = RoundedCornerShape(MyDouyinRadius.card),
        onClick = onClick,
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 10.dp, vertical = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(modifier = Modifier.size(44.dp)) {
                Cover(
                    url = coverUrl,
                    modifier = Modifier
                        .fillMaxSize()
                        .clip(CircleShape),
                )
                if (card.badge.isNotEmpty()) {
                    Text(
                        text = card.badge,
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 9.5.sp),
                        color = Color.White,
                        maxLines = 1,
                        modifier = Modifier
                            .align(Alignment.BottomCenter)
                            .background(tokens.danger, RoundedCornerShape(4.dp))
                            .padding(horizontal = 4.dp, vertical = 1.dp),
                    )
                }
            }
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text(
                    text = card.title,
                    style = MaterialTheme.typography.titleSmall.copy(
                        fontSize = 14.sp,
                        fontWeight = FontWeight.SemiBold,
                    ),
                    color = tokens.textPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (card.subtitle.isNotEmpty()) {
                    Text(
                        text = card.subtitle,
                        style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.sp),
                        color = tokens.textSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}

@Composable
private fun PhoneSectionErrorCard(
    vm: AppViewModel,
    submission: SearchSubmission,
    section: SearchSection,
    loadingMore: Boolean,
) {
    val tokens = MyDouyinColors.current
    val verify = section.source == Mode.DOUYIN && section.errorCode == "need_companion"
    PhoneCard(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp),
        shape = RoundedCornerShape(MyDouyinRadius.card),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(12.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(
                text = if (verify) "请在抖音网页完成验证，点「已完成验证」后重试。" else section.error,
                style = MaterialTheme.typography.bodySmall.copy(fontSize = 13.sp),
                color = tokens.textSecondary,
            )
            Row(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (verify) {
                    PhonePrimaryButton(
                        label = "去抖音验证",
                        onClick = { vm.startLogin(Mode.DOUYIN, preferWeb = true, searchQuery = submission.query) },
                        height = 34.dp,
                    )
                } else if (section.errorCode == "need_login") {
                    PhonePrimaryButton(
                        label = "登录",
                        onClick = { vm.startLogin(section.source, preferWeb = true) },
                        height = 34.dp,
                    )
                } else if (section.errorCode == NEED_LOCAL_T3) {
                    PhonePrimaryButton(
                        label = "本机解析 T3",
                        onClick = { vm.enableLocalT3(vm::retrySearch) },
                        height = 34.dp,
                    )
                }
                if (loadingMore) {
                    Text(
                        text = "正在加载更多…",
                        style = MaterialTheme.typography.bodySmall,
                        color = tokens.textSecondary,
                    )
                } else {
                    PhoneSecondaryButton(
                        label = "重试加载",
                        onClick = {
                            if (section.nextCursor.isEmpty() || section.errorCode == "cursor_expired") {
                                vm.retrySearch()
                            } else {
                                vm.loadMoreSearch(section, retry = true)
                            }
                        },
                        height = 34.dp,
                    )
                }
            }
        }
    }
}
