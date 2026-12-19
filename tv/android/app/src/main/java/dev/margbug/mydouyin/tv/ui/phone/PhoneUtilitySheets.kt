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
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.authorAvatarUrl
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.ContextMenuAction
import dev.margbug.mydouyin.tv.ui.FocusedTarget
import dev.margbug.mydouyin.tv.ui.SleepOptions
import dev.margbug.mydouyin.tv.ui.SleepTimerPreset
import dev.margbug.mydouyin.tv.ui.SleepTimerState
import dev.margbug.mydouyin.tv.ui.buildContextMenu
import dev.margbug.mydouyin.tv.ui.description
import dev.margbug.mydouyin.tv.ui.designsystem.ArtworkBadge
import dev.margbug.mydouyin.tv.ui.designsystem.AvatarBadgeView
import dev.margbug.mydouyin.tv.ui.designsystem.MediaArtworkView
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.progressFillFor
import dev.margbug.mydouyin.tv.ui.formatTime
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import dev.margbug.mydouyin.tv.ui.valueOrNull

/** The card a context menu over [returnTo] is about, for the sheet's artwork header. */
private fun menuCard(vm: AppViewModel, returnTo: RemoteState): MediaCard? = when (returnTo) {
    RemoteState.DetailSheet -> vm.detail?.let { it.load.valueOrNull?.card ?: it.card }
    RemoteState.BrowseContent, RemoteState.CreatorSheet -> (vm.focusedTarget as? FocusedTarget.Card)?.card
    else -> null
}

private fun menuIcon(id: String, label: String): ImageVector = when {
    id == "play" -> if (label.contains("阅读")) PhoneIcons.BookOpen else PhoneIcons.Play
    id == "detail" || id == "dynamic_post" -> PhoneIcons.ListIcon
    id == "collect" -> if (label.startsWith("取消") || label.startsWith("移出")) PhoneIcons.StarFilled else PhoneIcons.Star
    id == "follow" -> PhoneIcons.Heart
    id == "download_cover" -> PhoneIcons.Download
    id == "creator" -> PhoneIcons.User
    id == "dislike" -> PhoneIcons.EyeOff
    id == "remove_history" || id == "delete_hongguo_reservation" -> PhoneIcons.Trash
    id == "refresh" -> PhoneIcons.Refresh
    id == "search_mode" -> PhoneIcons.Search
    id == "manage_platforms" -> PhoneIcons.Sliders
    else -> PhoneIcons.Grid
}

/** The context menu as a phone action sheet: artwork header, then icon + label rows. */
@Composable
internal fun PhoneContextMenuSheet(vm: AppViewModel, returnTo: RemoteState) {
    val menu = buildContextMenu(vm, returnTo)
    val card = menuCard(vm, returnTo)?.takeIf { it.title.isNotBlank() && it.title == menu.title }
    val tokens = MyDouyinColors.current
    PhoneBottomSheet(onDismiss = vm::closeModal) {
        val sheet = this
        Row(
            Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 4.dp, bottom = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (card != null) {
                val progress = if (card.durationSec > 0 && card.progressSec > 0) card.progressSec.toFloat() / card.durationSec else null
                val book = card.source == Mode.FANQIE
                MediaArtworkView(
                    url = vm.coverUrl(card),
                    seed = card.id,
                    title = card.title,
                    progress = progress,
                    progressColor = progressFillFor(card.source, Color.White.copy(alpha = 0.92f)),
                    showBookSpine = book,
                    modifier = if (book) Modifier.size(width = 44.dp, height = 60.dp) else Modifier.size(width = 76.dp, height = 56.dp),
                    topStart = if (card.isLive) ({ ArtworkBadge("直播", fill = tokens.danger) }) else null,
                    topEnd = card.score.takeIf { it.isNotBlank() }?.let { score -> { ArtworkBadge(score) } },
                    bottomEnd = card.badge.takeIf { it.isNotBlank() }?.let { badge -> { ArtworkBadge(badge) } },
                )
            }
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                PhoneText(menu.title, style = PhoneTypography.sectionTitle.copy(fontSize = 16.sp), maxLines = 2)
                if (menu.subtitle.isNotEmpty()) {
                    PhoneText(menu.subtitle, style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1)
                }
            }
        }
        PhoneHairlineDivider(Modifier)
        Column(
            Modifier.fillMaxWidth().weight(1f, fill = false).verticalScroll(rememberScrollState()).padding(vertical = 6.dp),
        ) {
            menu.actions.forEach { action -> ContextMenuRow(action, card) { sheet.dismiss(action.onSelect) } }
        }
        PhoneHairlineDivider(Modifier)
        SheetRow(label = "取消", icon = PhoneIcons.Close, tint = tokens.textSecondary, onClick = { dismiss() })
    }
}

@Composable
private fun ContextMenuRow(action: ContextMenuAction, card: MediaCard?, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    val tint = when {
        action.destructive -> tokens.danger
        action.primary -> LocalAccent.current
        else -> tokens.textPrimary
    }
    val author = card?.author?.takeIf { action.id == "creator" && it.isNotBlank() }
    SheetRow(
        label = action.label,
        icon = menuIcon(action.id, action.label),
        tint = tint,
        detail = author,
        leading = author?.let { name -> { AvatarBadgeView(name = name, url = card.authorAvatarUrl, size = 32.dp, live = card.isLive) } },
        onClick = onClick,
    )
}

@Composable
private fun SheetRow(
    label: String,
    icon: ImageVector,
    tint: Color,
    onClick: () -> Unit,
    detail: String? = null,
    leading: (@Composable () -> Unit)? = null,
) {
    val tokens = MyDouyinColors.current
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = 52.dp)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 18.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        if (leading != null) {
            leading()
        } else {
            Box(
                Modifier.size(32.dp).background(tint.copy(alpha = if (tokens.isDark) 0.16f else 0.10f), CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                PhoneIcon(icon, null, Modifier.size(17.dp), tint = tint)
            }
        }
        Column(Modifier.weight(1f)) {
            PhoneText(label, style = PhoneTypography.label.copy(fontSize = 15.sp), color = tint, maxLines = 1)
            if (detail != null) PhoneText(detail, style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1)
        }
    }
}

/** Sleep timer presets as a phone sheet, with the live countdown in tabular digits. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PhoneSleepTimerSheet(vm: AppViewModel) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val state = vm.sleepTimer.state
    val current = state.activePreset
    PhoneBottomSheet(onDismiss = vm::closeModal) {
        val sheet = this
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 18.dp).padding(top = 4.dp, bottom = 18.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                PhoneIcon(PhoneIcons.Timer, null, Modifier.size(22.dp), tint = accent)
                PhoneText("定时关闭", style = PhoneTypography.sheetTitle, modifier = Modifier.weight(1f))
                when (state) {
                    is SleepTimerState.Countdown -> PhoneText(
                        formatTime(state.remainingSeconds.toLong()),
                        style = PhoneTypography.tabularMeta(size = 20.sp, weight = FontWeight.SemiBold),
                        color = accent,
                    )
                    SleepTimerState.EndOfEpisode -> PhoneText("播完本集", style = PhoneTypography.label, color = accent)
                    else -> Unit
                }
            }
            PhoneText(
                vm.sleepSettings.description,
                style = PhoneTypography.caption,
                color = tokens.textSecondary,
            )
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                SleepTimerPreset.entries.forEach { preset ->
                    PhoneChip(
                        label = preset.label,
                        selected = preset == current,
                        onClick = { sheet.dismiss { vm.selectSleepTimer(preset) } },
                        modifier = Modifier.height(38.dp),
                    )
                }
            }
            SleepOptions(vm)
        }
    }
}

/** Diagnostics as a phone sheet: a summary card, one-tap copy, the GitHub 「一键反馈」 link and the full report. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PhoneDiagnosticsSheet(
    report: String,
    summary: List<Pair<String, String>>,
    onCopy: () -> Unit,
    onFeedback: () -> Unit,
    onRefresh: () -> Unit,
    onDismiss: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    PhoneBottomSheet(onDismiss = onDismiss, detent = 0.86f) {
        val sheet = this
        Column(Modifier.fillMaxWidth().weight(1f).padding(horizontal = 18.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                PhoneText("诊断信息", style = PhoneTypography.sheetTitle, modifier = Modifier.weight(1f))
                PhoneText(
                    "关闭",
                    style = PhoneTypography.label.copy(fontSize = 15.sp),
                    color = LocalAccent.current,
                    modifier = Modifier.clickable(role = Role.Button) { sheet.dismiss() }.padding(8.dp),
                )
            }
            Column(
                Modifier
                    .fillMaxWidth()
                    .background(tokens.surface, RoundedCornerShape(MyDouyinRadius.group))
                    .border(1.dp, tokens.hairline, RoundedCornerShape(MyDouyinRadius.group))
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                summary.forEach { (key, value) ->
                    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        PhoneText(key, style = PhoneTypography.meta, color = tokens.textSecondary, modifier = Modifier.width(56.dp))
                        PhoneText(value, style = PhoneTypography.tabularMeta(), maxLines = 2)
                    }
                }
            }
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                PhonePrimaryButton("复制诊断信息", onCopy, leadingIcon = PhoneIcons.Check, height = 40.dp)
                PhoneSecondaryButton("一键反馈", onFeedback, leadingIcon = PhoneIcons.ArrowUpRight, height = 40.dp)
                PhoneSecondaryButton("刷新", onRefresh, leadingIcon = PhoneIcons.Refresh, height = 40.dp)
            }
            PhoneText(
                report,
                style = PhoneTypography.meta.copy(fontFamily = FontFamily.Monospace, lineHeight = 17.sp),
                color = tokens.textSecondary,
                modifier = Modifier
                    .fillMaxWidth()
                    .weight(1f)
                    .background(tokens.well, RoundedCornerShape(MyDouyinRadius.control))
                    .verticalScroll(rememberScrollState())
                    .padding(12.dp)
                    .padding(bottom = 12.dp),
            )
        }
    }
}
