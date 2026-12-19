package dev.margbug.mydouyin.tv.ui

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.gestures.LocalBringIntoViewSpec
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.GridItemSpan
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.itemsIndexed
import androidx.compose.foundation.lazy.grid.rememberLazyGridState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.focusRestorer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.KeyPhase
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.ui.phone.PhoneCreatorScreen
import dev.margbug.mydouyin.tv.ui.theme.TvColors
import dev.margbug.mydouyin.tv.ui.theme.TvDims
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonPrimitive

/** Creator profile header and paginated works grid (e.g. Douyin author page). */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun CreatorScreen(vm: AppViewModel, blocked: Boolean) {
    val ui = vm.creator ?: return
    val isTv = LocalIsTv.current
    if (!isTv) {
        // A phone keeps the phone page in landscape too; only a tablet gets the wide layout.
        if (LocalTouchLayout.current == TouchLayout.Phone) {
            PhoneCreatorScreen(vm = vm, ui = ui, blocked = blocked)
        } else {
            WideCreatorScreen(vm = vm, ui = ui, blocked = blocked, isTv = false)
        }
        return
    }
    WideCreatorScreen(vm = vm, ui = ui, blocked = blocked, isTv = true)
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun WideCreatorScreen(vm: AppViewModel, ui: CreatorUi, blocked: Boolean, isTv: Boolean) {
    val key = vm.feedKey(ui.source, ui.channel)
    val state = vm.feeds[key] ?: FeedState(Load.Loading)
    val page = state.load.valueOrNull
    val hero = page?.hero
    val liveCard = page?.shelves?.firstOrNull { it.id == "live" }?.items?.firstOrNull()
    val items = page?.items.orEmpty()
    val firstFocus = remember(key) { FocusRequester() }

    val name = hero?.title?.ifEmpty { null } ?: ui.initialName.ifEmpty { "创作者" }
    val avatarUrl = hero?.let { LocalCoverUrl.current(it) }?.ifEmpty { null }
        ?: ui.initialAvatar.takeIf { it.isNotEmpty() }?.let { vm.client?.imageUrl(it, ui.source) ?: it }.orEmpty()
    val handle = hero?.extra?.get("handle")?.jsonPrimitive?.contentOrNull.orEmpty()
    val place = hero?.extra?.get("place")?.jsonPrimitive?.contentOrNull.orEmpty()
    val signature = hero?.extra?.get("signature")?.jsonPrimitive?.contentOrNull.orEmpty()
    val followers = hero?.extra?.get("followers")?.jsonPrimitive?.intOrNull ?: 0
    val liked = hero?.extra?.get("liked")?.jsonPrimitive?.intOrNull ?: 0
    val works = hero?.extra?.get("works")?.jsonPrimitive?.intOrNull ?: 0
    val canFollow = hero?.extra?.get("canFollow")?.jsonPrimitive?.booleanOrNull == true
    val followed = ui.followedOverride ?: hero?.extra?.get("followed")?.jsonPrimitive?.booleanOrNull ?: false

    val statLine = formatCreatorStats(followers, liked, works).ifEmpty { ui.initialSubtitle }
    val identityLine = listOfNotNull(
        handle.takeIf { it.isNotEmpty() }?.let { "抖音号 $it" },
        place.takeIf { it.isNotEmpty() }?.let { "IP属地：$it" },
    ).joinToString("  ·  ")

    val aspect = if (ui.source.vertical) Aspect.VERTICAL else Aspect.LANDSCAPE

    Box(
        Modifier.fillMaxSize().background(TvColors.ground)
            .focusProperties { onEnter = { if (blocked) cancelFocusChange() } }
            .focusGroup(),
    ) {
        BoxWithConstraints(
            if (isTv) Modifier.fillMaxSize().padding(horizontal = TvDims.overscanH, vertical = TvDims.overscanV)
            else Modifier.fillMaxSize().safeDrawingPadding().padding(horizontal = 16.dp),
        ) {
            val columns = if (isTv) {
                if (aspect == Aspect.LANDSCAPE) 4 else 6
            } else {
                tabletColumns(maxWidth - 12.dp, cardWidth(aspect), 14.dp).coerceAtLeast(3)
            }
            val grid = rememberLazyGridState()
            if (page != null && page.hasMore && items.size < 6) {
                LaunchedEffect(key, page.nextCursor) { vm.loadMore(ui.source, ui.channel) }
            }
            if (!isTv && page != null && page.hasMore) {
                LaunchedEffect(grid, key, page.nextCursor, columns, items.size) {
                    snapshotFlow {
                        val layout = grid.layoutInfo
                        val lastItemIndex = layout.visibleItemsInfo.lastOrNull()?.index
                        val offset = 1 // header span item
                        val cardIndex = lastItemIndex?.let { it - offset }
                        nearGridEnd(cardIndex, items.size, columns)
                    }.collect { nearEnd ->
                        if (nearEnd) vm.loadMore(ui.source, ui.channel)
                    }
                }
            }
            CompositionLocalProvider(LocalBringIntoViewSpec provides PivotSpec(0.38f)) {
                LazyVerticalGrid(
                    columns = GridCells.Fixed(columns),
                    state = grid,
                    modifier = Modifier.fillMaxSize().focusRestorer(),
                    contentPadding = PaddingValues(top = if (isTv) 12.dp else 8.dp, bottom = if (isTv) 120.dp else 28.dp),
                    horizontalArrangement = Arrangement.spacedBy(if (isTv) 16.dp else 12.dp),
                    verticalArrangement = Arrangement.spacedBy(16.dp),
                ) {
                    item(key = "creator-header", span = { GridItemSpan(maxLineSpan) }) {
                        CreatorHeader(
                            isTv = isTv,
                            name = name,
                            avatarUrl = avatarUrl,
                            identityLine = identityLine,
                            statLine = statLine,
                            signature = signature,
                            canFollow = canFollow,
                            followed = followed,
                            followBusy = ui.followBusy,
                            liveCard = liveCard,
                            worksCount = items.size,
                            hasMore = page?.hasMore == true,
                            firstFocus = if (items.isEmpty()) firstFocus else null,
                            onBack = { vm.onKey(KeyInput(RemoteKey.BACK, KeyPhase.DOWN)) },
                            onToggleFollow = vm::toggleCreatorFollow,
                            onOpenLive = { card -> vm.openCard(card, listOf(card)) },
                        )
                    }
                    when (val load = state.load) {
                        Load.Loading -> item(key = "creator-loading", span = { GridItemSpan(maxLineSpan) }) {
                            StatusMessage("正在加载创作者作品…")
                        }
                        is Load.Failed -> item(key = "creator-error", span = { GridItemSpan(maxLineSpan) }) {
                            ErrorPane(vm, load.error, autoFocus = isTv, retry = vm::reloadCreator)
                        }
                        is Load.Ready -> {
                            if (items.isEmpty()) {
                                item(key = "creator-empty", span = { GridItemSpan(maxLineSpan) }) {
                                    StatusMessage("该用户暂无可播放的视频作品")
                                }
                            } else {
                                itemsIndexed(items, key = { _, c -> "${c.source.id}:${c.id}" }) { i, card ->
                                    val focusKey = "$key/creator/${card.id}/$i"
                                    MediaCardView(
                                        card = card,
                                        aspect = aspect,
                                        width = null,
                                        modifier = if (isTv && i == 0) Modifier.focusRequester(firstFocus) else Modifier,
                                        onClick = { vm.openCard(card, items, key) },
                                        onLongClick = { vm.openCardMenu(card, focusKey, items, key) },
                                        onFocused = {
                                            vm.onCardFocused(card, focusKey, items, key)
                                            if (isTv && nearGridEnd(i, items.size, columns)) vm.loadMore(ui.source, ui.channel)
                                        },
                                        restoreFocus = vm.restoreFocusKey == focusKey,
                                        onRestored = { vm.restoreFocusKey = null },
                                    )
                                }
                                if (load.value.hasMore || state.loadingMore) {
                                    item(key = "creator-more", span = { GridItemSpan(maxLineSpan) }) {
                                        Box(Modifier.fillMaxWidth().padding(vertical = 12.dp), contentAlignment = Alignment.Center) {
                                            if (state.loadingMore) {
                                                Text("正在加载更多作品…", style = MaterialTheme.typography.bodyMedium, color = TvColors.textDim)
                                            } else {
                                                PillButton("加载更多作品", { vm.loadMore(ui.source, ui.channel) })
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    if (isTv) LaunchedEffect(key, items.isNotEmpty(), blocked) {
        if (!blocked && vm.restoreFocusKey == null) {
            withFrameNanos { }
            runCatching { firstFocus.requestFocus() }
        }
    }
}

@Composable
private fun CreatorHeader(
    isTv: Boolean,
    name: String,
    avatarUrl: String,
    identityLine: String,
    statLine: String,
    signature: String,
    canFollow: Boolean,
    followed: Boolean,
    followBusy: Boolean,
    liveCard: MediaCard?,
    worksCount: Int,
    hasMore: Boolean,
    firstFocus: FocusRequester?,
    onBack: () -> Unit,
    onToggleFollow: () -> Unit,
    onOpenLive: (MediaCard) -> Unit,
) {
    Column(Modifier.fillMaxWidth().padding(bottom = 8.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        if (!isTv) {
            PillButton("返回", onBack, leading = "‹")
        }
        Row(
            Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(16.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Cover(
                avatarUrl,
                Modifier.size(if (isTv) 76.dp else 64.dp).clip(CircleShape),
            )
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(name, style = MaterialTheme.typography.headlineSmall, color = TvColors.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (identityLine.isNotEmpty()) {
                    Text(identityLine, style = MaterialTheme.typography.bodySmall, color = TvColors.textFaint, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                if (statLine.isNotEmpty()) {
                    Text(statLine, style = MaterialTheme.typography.bodyMedium, color = TvColors.textDim, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                if (signature.isNotEmpty()) {
                    Text(signature, style = MaterialTheme.typography.bodySmall, color = TvColors.textDim, maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
            }
        }
        val hasActions = canFollow || liveCard != null
        if (hasActions) {
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = if (isTv) Modifier.focusRestorer() else Modifier) {
                if (liveCard != null) {
                    val liveMod = if (firstFocus != null) Modifier.focusRequester(firstFocus) else Modifier
                    PillButton("● 正在直播 · 进入直播间", { onOpenLive(liveCard) }, liveMod, selected = true)
                }
                if (canFollow) {
                    val followMod = if (firstFocus != null && liveCard == null) Modifier.focusRequester(firstFocus) else Modifier
                    val label = when {
                        followBusy -> "处理中…"
                        followed -> "已关注"
                        else -> "+ 关注"
                    }
                    PillButton(label, onToggleFollow, followMod, selected = followed)
                }
            }
        }
        if (worksCount > 0) {
            val suffix = if (hasMore) "+" else ""
            SectionTitle("作品 · $worksCount$suffix", Modifier.padding(top = 4.dp))
        }
    }
}

internal fun formatCreatorStats(followers: Int, liked: Int, works: Int): String = listOfNotNull(
    followers.takeIf { it > 0 }?.let { "${formatCountCN(it)} 粉丝" },
    liked.takeIf { it > 0 }?.let { "${formatCountCN(it)} 获赞" },
    works.takeIf { it > 0 }?.let { "$it 作品" },
).joinToString("  ·  ")

internal fun formatCountCN(n: Int): String = when {
    n >= 100_000_000 -> String.format(java.util.Locale.US, "%.1f亿", n / 100_000_000.0)
    n >= 10_000 -> String.format(java.util.Locale.US, "%.1f万", n / 10_000.0)
    else -> n.toString()
}
