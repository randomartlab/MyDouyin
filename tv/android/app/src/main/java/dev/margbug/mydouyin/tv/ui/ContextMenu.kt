package dev.margbug.mydouyin.tv.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.focusRestorer
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.InteractAction
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.creatorAuthorId
import dev.margbug.mydouyin.tv.core.hongguoReservationOnline
import dev.margbug.mydouyin.tv.core.isDouyinShortVideo
import dev.margbug.mydouyin.tv.core.isDynamicPostCard
import dev.margbug.mydouyin.tv.core.isHongguoReservation
import dev.margbug.mydouyin.tv.core.isUserCard
import dev.margbug.mydouyin.tv.image.downloadCover
import dev.margbug.mydouyin.tv.remote.OpenAction
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.remote.UiIntent
import dev.margbug.mydouyin.tv.remote.openActionFor
import dev.margbug.mydouyin.tv.ui.phone.PhoneContextMenuSheet
import dev.margbug.mydouyin.tv.ui.theme.TvColors
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.jsonPrimitive

/** Tracks what currently holds focus in the browse layer for RemoteKey.MENU (#466). */
internal sealed interface FocusedTarget {
    data class Rail(val item: RailFocusItem = RailFocusItem.OTHER) : FocusedTarget
    data class Card(
        val card: MediaCard,
        val list: List<MediaCard>,
        val feedKey: String?,
        val focusKey: String,
        val fromPage: Page,
    ) : FocusedTarget
    data object ContentOther : FocusedTarget
}

internal enum class RailFocusItem {
    SEARCH, HISTORY, MODE, CHANNEL, ACCOUNT, PHONE_REMOTE, COMPANION, SETTINGS, OTHER
}

internal data class ContextMenuAction(
    val id: String,
    val label: String,
    val leading: String? = null,
    val primary: Boolean = false,
    val destructive: Boolean = false,
    val onSelect: () -> Unit,
)

internal data class ContextMenuUi(
    val title: String,
    val subtitle: String = "",
    val actions: List<ContextMenuAction>,
)

internal fun cardSupportsDetailMenu(card: MediaCard): Boolean =
    !card.isDynamicPostCard && !card.isUserCard && !card.isLive && card.source != Mode.LIVE && (
        openActionFor(card) == OpenAction.DETAIL ||
            card.totalEpisodes > 1 ||
            card.source == Mode.HONGGUO ||
            card.source == Mode.BILI ||
            card.source == Mode.TVBOX ||
            card.source == Mode.RENREN ||
            card.source == Mode.FANQIE ||
            card.source == Mode.XIMALAYA ||
            card.source == Mode.DONGPIAN
        )

internal fun cardSupportsCreatorMenu(card: MediaCard): Boolean =
    !card.isDynamicPostCard && card.creatorAuthorId.isNotEmpty() && (
        card.isUserCard ||
            card.source == Mode.DOUYIN ||
            card.source == Mode.BILI ||
            card.source == Mode.YOUTUBE
        )

internal fun AppViewModel.canShowDouyinDislike(feedKey: String?): Boolean =
    page != Page.HISTORY && feedKey != this.feedKey(Mode.DOUYIN, "mine") && feedKey != this.feedKey(Mode.DOUYIN, "history")

private fun dislikeAction(vm: AppViewModel, card: MediaCard? = null) =
    ContextMenuAction(id = "dislike", label = "不感兴趣", leading = "✕") {
        vm.closeModal()
        vm.dislikeDouyinVideo(card)
    }

private fun coverAction(vm: AppViewModel, url: String) =
    ContextMenuAction("download_cover", "下载封面", "↓") {
        vm.closeModal()
        vm.downloadCover(url)
    }

/** [historyPicks] offers 继续观看's 批量删除, which only the TV pane has (#887). */
internal fun buildContextMenu(vm: AppViewModel, returnTo: RemoteState, historyPicks: Boolean = false): ContextMenuUi {
    if (returnTo is RemoteState.ShortFeed && vm.playback.session?.isDouyinShortVideo == true) {
        return ContextMenuUi(
            title = vm.playback.session?.title.orEmpty().ifBlank { "抖音 · 快捷菜单" },
            actions = buildList {
                add(ContextMenuAction("refresh", "刷新推荐", "↻", primary = true) {
                    vm.closeModal()
                    vm.refreshDouyinRecommend()
                })
                vm.sessionCoverUrl(vm.playback.session).takeIf { it.isNotBlank() }?.let { add(coverAction(vm, it)) }
                if (vm.canShowDouyinDislike(vm.playbackQueue?.feedKey)) add(dislikeAction(vm))
            },
        )
    }

    val modeInfo = vm.modeInfo()
    val searchable = modeSupportsSearch(vm.mode, modeInfo)
    val siblings = ModeGroup.of(vm.mode, vm.modes).siblingsOf(vm.mode, vm.hiddenModes, vm.modes)

    if (returnTo == RemoteState.BrowseRail) {
        val subtitle = when (vm.page) {
            Page.FEED -> vm.currentChannel()?.title?.let { "当前频道：$it" }.orEmpty()
            Page.SEARCH -> "搜索"
            Page.HISTORY -> "继续观看"
            Page.SETTINGS -> "设置"
            Page.COMPANION -> "桌面伴侣"
        }
        val actions = buildList {
            add(
                ContextMenuAction(
                    id = "refresh",
                    label = "刷新当前内容",
                    leading = "↻",
                    primary = true,
                ) {
                    vm.closeModal()
                    vm.refreshCurrentBrowseList()
                },
            )
            if (searchable) {
                add(
                    ContextMenuAction(
                        id = "search_mode",
                        label = modeSearchButtonLabel(modeInfo),
                        leading = "⌕",
                    ) {
                        vm.dismissContextMenuForAction()
                        vm.openModeSearch()
                    },
                )
            }
            siblings.forEach { sibling ->
                val siblingInfo = vm.modeInfo(sibling)
                add(
                    ContextMenuAction(
                        id = "switch_sibling:${sibling.id}",
                        label = "切换同组平台：${siblingInfo.label}",
                    ) {
                        vm.dismissContextMenuForAction()
                        vm.chooseMode(sibling)
                        vm.intent(UiIntent.EnterContent)
                    },
                )
            }
            add(
                ContextMenuAction(
                    id = "manage_platforms",
                    label = "平台显隐管理",
                ) {
                    vm.dismissContextMenuForAction()
                    vm.openSettingsCategory(SettingsCategory.PLATFORMS)
                },
            )
            add(
                ContextMenuAction(
                    id = "switch_mode",
                    label = "切换平台（全部模式）",
                ) {
                    vm.openModePickerFromContextMenu()
                },
            )
        }
        return ContextMenuUi(
            title = "${modeInfo.label} · 快捷菜单",
            subtitle = subtitle,
            actions = actions,
        )
    }

    if (returnTo == RemoteState.DetailSheet) {
        val detailUi = vm.detail
        val det = detailUi?.load?.valueOrNull
        val related = (vm.focusedTarget as? FocusedTarget.Card)?.takeIf { it.list === det?.related }?.card
        if (related != null) {
            return ContextMenuUi(related.title, actions = buildList {
                add(ContextMenuAction("detail", "查看详情", primary = true) {
                    vm.dismissContextMenuForAction()
                    vm.openDetail(related)
                })
                if (related.cover.isNotBlank()) add(coverAction(vm, vm.coverUrl(related)))
            })
        }
        val card = det?.card ?: detailUi?.card
        val detailModeInfo = card?.let { vm.modeInfo(it.source) } ?: modeInfo
        val title = card?.title?.ifBlank { detailModeInfo.label } ?: "${detailModeInfo.label} · 详情菜单"
        val actions = buildList {
            if (card != null && det != null) {
                val route = det.routes.firstOrNull { it.id == detailUi.routeId } ?: det.routes.firstOrNull()
                val episodes = route?.episodes.orEmpty()
                val resumeEp = episodes.firstOrNull { it.index == det.resumeEpisodeIndex }
                val book = card.source == Mode.FANQIE
                val canResume = resumeEp != null && if (book) det.resumeRouteId.isNotEmpty() else det.resumePositionSec > 0
                add(
                    ContextMenuAction(
                        id = "play",
                        label = if (book) "立即阅读" else "立即播放",
                        leading = "▶",
                        primary = true,
                    ) {
                        vm.dismissContextMenuForAction()
                        vm.playFromDetail(resumeEp?.index ?: episodes.firstOrNull()?.index ?: 0, resume = canResume)
                    },
                )
                if (det.canCollect) {
                    val label = when {
                        book -> if (det.collected) "移出书架" else "加入书架"
                        card.source == Mode.XIMALAYA -> if (det.collected) "取消订阅" else "订阅"
                        card.source == Mode.YOUTUBE -> if (det.collected) "从稍后观看移除" else "稍后观看"
                        else -> if (det.collected) "取消收藏" else "收藏"
                    }
                    add(
                        ContextMenuAction(id = "collect", label = label, leading = if (det.collected) "★" else "☆") {
                            vm.closeModal()
                            vm.toggleDetailAction(InteractAction.COLLECT)
                        },
                    )
                }
                if (det.canFollow) {
                    val label = if (card.source == Mode.LIVE) {
                        if (det.followed) "取消关注" else "关注主播"
                    } else {
                        if (det.followed) "取消追剧" else "追剧"
                    }
                    add(
                        ContextMenuAction(id = "follow", label = label) {
                            vm.closeModal()
                            vm.toggleDetailAction(InteractAction.FOLLOW)
                        },
                    )
                }
            }
            if (card != null && card.cover.isNotBlank()) add(coverAction(vm, vm.coverUrl(card)))
            add(
                ContextMenuAction(id = "refresh", label = "刷新详情", leading = "↻") {
                    vm.closeModal()
                    vm.refreshCurrentBrowseList()
                },
            )
            if (searchable) {
                add(
                    ContextMenuAction(id = "search_mode", label = modeSearchButtonLabel(modeInfo), leading = "⌕") {
                        vm.dismissContextMenuForAction()
                        vm.openModeSearch()
                    },
                )
            }
            add(
                ContextMenuAction(id = "switch_mode", label = "切换平台") {
                    vm.openModePickerFromContextMenu()
                },
            )
        }
        return ContextMenuUi(title = title, subtitle = detailModeInfo.label, actions = actions)
    }

    val focusedCard = (vm.focusedTarget as? FocusedTarget.Card)?.takeIf {
        returnTo == RemoteState.CreatorSheet || it.fromPage == vm.page
    }
    if (focusedCard != null && (returnTo == RemoteState.BrowseContent || returnTo == RemoteState.CreatorSheet)) {
        val card = focusedCard.card
        val cardModeInfo = vm.modeInfo(card.source)
        val title = card.title.ifBlank { card.author.ifBlank { cardModeInfo.label } }
        val subtitle = listOf(cardModeInfo.label, card.author, card.badge)
            .filter { it.isNotEmpty() }
            .distinct()
            .joinToString(" · ")
        val actions = buildList {
            if (card.isDynamicPostCard) {
                add(
                    ContextMenuAction(
                        id = "dynamic_post",
                        label = "查看动态",
                        primary = true,
                    ) {
                        vm.dismissContextMenuForAction()
                        vm.openDynamicPost(card)
                    },
                )
            } else if (!card.isUserCard && !card.reservationOnly()) {
                add(
                    ContextMenuAction(
                        id = "play",
                        label = if (card.source == Mode.FANQIE) "立即阅读" else "立即播放",
                        leading = "▶",
                        primary = true,
                    ) {
                        vm.dismissContextMenuForAction()
                        vm.playCardImmediately(card, focusedCard.list, focusedCard.feedKey)
                    },
                )
            }
            if (cardSupportsDetailMenu(card) && !card.reservationOnly()) {
                add(
                    ContextMenuAction(id = "detail", label = "查看详情") {
                        vm.dismissContextMenuForAction()
                        vm.openDetail(card)
                    },
                )
            }
            if (card.cover.isNotBlank()) add(coverAction(vm, vm.coverUrl(card)))
            if (cardSupportsCreatorMenu(card) && returnTo != RemoteState.CreatorSheet) {
                add(
                    ContextMenuAction(
                        id = "creator",
                        label = "进入作者主页",
                        leading = "👤",
                        primary = card.isUserCard,
                    ) {
                        vm.dismissContextMenuForAction()
                        vm.openCreator(card)
                    },
                )
            }
            if (card.source == Mode.DOUYIN && openActionFor(card) == OpenAction.SHORT_FEED &&
                vm.canShowDouyinDislike(focusedCard.feedKey)
            ) {
                add(dislikeAction(vm, card))
            }
            if (focusedCard.fromPage != Page.HISTORY && vm.canHideYouTube(card, focusedCard.feedKey)) {
                add(
                    ContextMenuAction(id = "youtube_not_interested", label = "不感兴趣", leading = "✕") {
                        vm.closeModal()
                        vm.hideYouTube(card, channel = false)
                    },
                )
                if (card.authorId.isNotEmpty()) {
                    add(
                        ContextMenuAction(id = "youtube_block_channel", label = "不看此频道", leading = "⊘") {
                            vm.closeModal()
                            vm.hideYouTube(card, channel = true)
                        },
                    )
                }
            }
            if (card.isHongguoReservation && returnTo == RemoteState.BrowseContent) {
                add(
                    ContextMenuAction(
                        id = "delete_hongguo_reservation",
                        label = if (card.hongguoReservationOnline) "从「已上线」移除" else "取消预约",
                        destructive = true,
                    ) {
                        vm.closeModal()
                        vm.deleteHongguoReservation(card)
                    },
                )
            }
            if (card.source == Mode.YOUTUBE && returnTo == RemoteState.BrowseContent && vm.isYouTubeHistory(focusedCard.list)) {
                add(
                    ContextMenuAction(id = "remove_youtube_history", label = "删除这条记录", destructive = true) {
                        vm.closeModal()
                        vm.removeYouTubeHistory(card)
                    },
                )
            }
            if (card.source == Mode.YOUTUBE && returnTo == RemoteState.BrowseContent && vm.isYouTubeWatchLater(focusedCard.list)) {
                add(
                    ContextMenuAction(id = "remove_watch_later", label = "从稍后观看移除", destructive = true) {
                        vm.closeModal()
                        vm.removeFromWatchLater(card)
                    },
                )
            }
            val inHongguoRecent = card.source == Mode.HONGGUO &&
                focusedCard.feedKey == vm.feedKey(Mode.HONGGUO, "track") &&
                vm.feeds[focusedCard.feedKey]?.filter?.get("track") == "recent"
            if ((focusedCard.fromPage == Page.HISTORY || inHongguoRecent) && returnTo == RemoteState.BrowseContent) {
                add(
                    ContextMenuAction(
                        id = "remove_history",
                        label = "从历史记录移除",
                        destructive = true,
                    ) {
                        vm.closeModal()
                        vm.deleteHistory(card)
                    },
                )
                if (historyPicks && focusedCard.fromPage == Page.HISTORY) {
                    add(
                        ContextMenuAction(id = "pick_history", label = "批量删除记录") {
                            vm.closeModal()
                            vm.startHistoryPicks(card)
                        },
                    )
                }
            }
            if (searchable) {
                add(
                    ContextMenuAction(
                        id = "search_mode",
                        label = modeSearchButtonLabel(modeInfo),
                        leading = "⌕",
                    ) {
                        vm.dismissContextMenuForAction()
                        vm.openModeSearch()
                    },
                )
            }
            add(
                ContextMenuAction(
                    id = "refresh",
                    label = "刷新当前列表",
                    leading = "↻",
                ) {
                    vm.closeModal()
                    vm.refreshCurrentBrowseList()
                },
            )
            add(
                ContextMenuAction(
                    id = "switch_mode",
                    label = "切换平台",
                ) {
                    vm.openModePickerFromContextMenu()
                },
            )
        }
        return ContextMenuUi(title = title, subtitle = subtitle, actions = actions)
    }

    if (returnTo == RemoteState.CreatorSheet) {
        val ui = vm.creator
        val hero = ui?.let { vm.feeds[vm.feedKey(it.source, it.channel)]?.load?.valueOrNull?.hero }
        val name = hero?.title?.ifBlank { null } ?: ui?.initialName?.ifBlank { null } ?: "创作者"
        val canFollow = hero?.extra?.get("canFollow")?.jsonPrimitive?.booleanOrNull == true
        val followed = ui?.followedOverride ?: hero?.extra?.get("followed")?.jsonPrimitive?.booleanOrNull ?: false
        val actions = buildList {
            if (canFollow) {
                add(
                    ContextMenuAction(
                        id = "follow",
                        label = if (followed) "取消关注" else "关注作者",
                        primary = true,
                    ) {
                        vm.closeModal()
                        vm.toggleCreatorFollow()
                    },
                )
            }
            add(
                ContextMenuAction(id = "refresh", label = "刷新当前列表", leading = "↻", primary = !canFollow) {
                    vm.closeModal()
                    vm.refreshCurrentBrowseList()
                },
            )
            if (searchable) {
                add(
                    ContextMenuAction(id = "search_mode", label = modeSearchButtonLabel(modeInfo), leading = "⌕") {
                        vm.dismissContextMenuForAction()
                        vm.openModeSearch()
                    },
                )
            }
            add(
                ContextMenuAction(id = "switch_mode", label = "切换平台") {
                    vm.openModePickerFromContextMenu()
                },
            )
        }
        return ContextMenuUi(title = name, subtitle = modeInfo.label, actions = actions)
    }

    val pageTitle = when (vm.page) {
        Page.FEED -> "${modeInfo.label} · 快捷菜单"
        Page.SEARCH -> "搜索 · 快捷菜单"
        Page.HISTORY -> "继续观看 · 快捷菜单"
        Page.SETTINGS -> "设置 · 快捷菜单"
        Page.COMPANION -> "桌面伴侣 · 快捷菜单"
    }
    val actions = buildList {
        if (vm.page != Page.SETTINGS) {
            add(
                ContextMenuAction(id = "refresh", label = "刷新当前列表", leading = "↻", primary = true) {
                    vm.closeModal()
                    vm.refreshCurrentBrowseList()
                },
            )
        }
        if (vm.page != Page.SEARCH && searchable) {
            add(
                ContextMenuAction(
                    id = "search_mode",
                    label = modeSearchButtonLabel(modeInfo),
                    leading = "⌕",
                    primary = vm.page == Page.SETTINGS,
                ) {
                    vm.dismissContextMenuForAction()
                    vm.openModeSearch()
                },
            )
        }
        siblings.forEach { sibling ->
            val siblingInfo = vm.modeInfo(sibling)
            add(
                ContextMenuAction(
                    id = "switch_sibling:${sibling.id}",
                    label = "切换同组平台：${siblingInfo.label}",
                ) {
                    vm.dismissContextMenuForAction()
                    vm.chooseMode(sibling)
                    vm.intent(UiIntent.EnterContent)
                },
            )
        }
        if (vm.page != Page.SETTINGS) {
            add(
                ContextMenuAction(id = "manage_platforms", label = "平台显隐管理") {
                    vm.dismissContextMenuForAction()
                    vm.openSettingsCategory(SettingsCategory.PLATFORMS)
                },
            )
        }
        add(
            ContextMenuAction(id = "switch_mode", label = "切换平台") {
                vm.openModePickerFromContextMenu()
            },
        )
    }
    return ContextMenuUi(title = pageTitle, actions = actions)
}

@Composable
internal fun ContextMenuModal(vm: AppViewModel, returnTo: RemoteState) {
    val isTv = LocalIsTv.current
    // Touch browse, detail and creator menus are a phone action sheet; a menu raised inside a player keeps this modal.
    if (!isTv && returnTo !is RemoteState.ShortFeed && returnTo !is RemoteState.LongPlayer) return PhoneContextMenuSheet(vm, returnTo)
    val menu = buildContextMenu(vm, returnTo, historyPicks = isTv)
    val firstFocus = remember { FocusRequester() }
    OverlayFrame(TvColors.scrim, vm::closeModal) {
        Column(
            Modifier
                .widthIn(min = 320.dp, max = 460.dp)
                .background(TvColors.surface, RoundedCornerShape(20.dp))
                .border(1.dp, TvColors.border, RoundedCornerShape(20.dp))
                .pointerInput(Unit) { detectTapGestures {} }
                .onPreviewKeyEvent { e ->
                    if (e.type == KeyEventType.KeyDown && e.key == Key.Menu) {
                        vm.closeModal()
                        true
                    } else {
                        false
                    }
                }
                .verticalScroll(rememberScrollState())
                .padding(if (isTv) 24.dp else 20.dp)
                .focusRestorer(firstFocus),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(
                text = menu.title,
                style = MaterialTheme.typography.titleLarge,
                color = TvColors.text,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                textAlign = TextAlign.Center,
            )
            if (menu.subtitle.isNotEmpty()) {
                Text(
                    text = menu.subtitle,
                    style = MaterialTheme.typography.bodySmall,
                    color = TvColors.textDim,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    textAlign = TextAlign.Center,
                )
            }
            menu.actions.forEachIndexed { index, action ->
                val mod = Modifier
                    .fillMaxWidth()
                    .then(if (isTv && index == 0) Modifier.focusRequester(firstFocus) else Modifier)
                if (action.destructive) {
                    TvSurface(
                        onClick = action.onSelect,
                        modifier = mod,
                        shape = RoundedCornerShape(50),
                        container = TvColors.danger.copy(alpha = 0.22f),
                        focusedContainer = TvColors.danger.copy(alpha = 0.65f),
                        focusScale = 1.02f,
                    ) {
                        Text(
                            text = listOfNotNull(action.leading, action.label).joinToString(" "),
                            style = MaterialTheme.typography.labelLarge,
                            color = TvColors.text,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.padding(horizontal = 18.dp, vertical = 10.dp),
                        )
                    }
                } else {
                    PillButton(
                        text = action.label,
                        onClick = action.onSelect,
                        modifier = mod,
                        selected = action.primary,
                        leading = action.leading,
                    )
                }
            }
            PillButton(
                text = "取消",
                onClick = vm::closeModal,
                modifier = Modifier
                    .fillMaxWidth()
                    .then(if (isTv && menu.actions.isEmpty()) Modifier.focusRequester(firstFocus) else Modifier),
            )
        }
    }
    if (isTv) LaunchedEffect(Unit) {
        repeat(3) {
            withFrameNanos { }
            if (runCatching { firstFocus.requestFocus() }.getOrDefault(false)) return@LaunchedEffect
        }
    }
}
