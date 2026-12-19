package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import dev.margbug.mydouyin.tv.remote.UiIntent
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.ModeGroup
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneCard
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.modeAccentFor
import dev.margbug.mydouyin.tv.ui.designsystem.onModeAccentInkFor

@Composable
internal fun PhoneModeDeckSheet(
    vm: AppViewModel,
    onDismiss: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val groups = ModeGroup.visibleGroups(vm.hiddenModes, vm.modes)

    // iOS presents the deck at min(78% of the window, 620pt).
    PhoneBottomSheet(onDismiss = onDismiss, detent = 0.78f, maxDetentHeight = 620.dp) {
        val sheet = this
        fun pickMode(mode: Mode) = sheet.dismiss {
            vm.chooseMode(mode)
            vm.intent(UiIntent.ModeChosen)
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 18.dp, end = 14.dp, top = 4.dp, bottom = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text(
                    text = "切换平台",
                    style = MaterialTheme.typography.titleLarge.copy(
                        fontSize = 20.sp,
                        fontWeight = FontWeight.Bold,
                    ),
                    color = tokens.textPrimary,
                    maxLines = 1,
                )
                Text(
                    text = "6 组内置平台与插件 · 记住各自浏览位置",
                    style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.sp),
                    color = tokens.textSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            PhoneIconButton(
                icon = PhoneIcons.Close,
                contentDescription = "关闭",
                onClick = { sheet.dismiss() },
                size = 34.dp,
                iconSize = 16.dp,
                containerColor = tokens.surfaceElevated,
                borderColor = Color.Transparent,
                tint = tokens.textSecondary,
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp)
                .padding(bottom = 12.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            listOf(ShellTab.SEARCH, ShellTab.LIBRARY, ShellTab.SETTINGS).forEach { tab ->
                QuickNavCapsule(
                    label = tab.label,
                    icon = tab.icon,
                    modifier = Modifier.weight(1f),
                    onClick = { sheet.dismiss { vm.selectShellTab(tab) } },
                )
            }
        }

        PhoneHairlineDivider(Modifier)

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .weight(1f, fill = false)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            groups.chunked(2).forEach { rowGroups ->
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    rowGroups.forEach { group ->
                        ModeDeckGroupCard(
                            vm = vm,
                            group = group,
                            modifier = Modifier.weight(1f),
                            onPick = { pickMode(it) },
                        )
                    }
                    if (rowGroups.size == 1) {
                        Spacer(Modifier.weight(1f))
                    }
                }
            }
        }
    }
}

@Composable
private fun QuickNavCapsule(
    label: String,
    icon: ImageVector,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    Row(
        modifier = modifier
            .height(36.dp)
            .clip(CircleShape)
            .background(tokens.surfaceElevated)
            .border(1.dp, tokens.hairline, CircleShape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
    ) {
        PhoneIcon(
            icon = icon,
            contentDescription = null,
            modifier = Modifier.size(14.dp),
            tint = tokens.textPrimary,
        )
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(
                fontSize = 13.sp,
                fontWeight = FontWeight.Medium,
            ),
            color = tokens.textPrimary,
            maxLines = 1,
        )
    }
}

@Composable
private fun ModeDeckGroupCard(
    vm: AppViewModel,
    group: ModeGroup,
    modifier: Modifier = Modifier,
    onPick: (Mode) -> Unit,
) {
    val tokens = MyDouyinColors.current
    val visibleModes = group.visibleModes(vm.hiddenModes, vm.modes).ifEmpty { group.modes(vm.modes) }
    val primary = vm.primaryMode(group)
    val primaryInfo = vm.modeInfo(primary)
    val apiBaseUrl = vm.client?.endpoint?.apiBaseUrl
    val isActiveGroup = vm.mode in visibleModes
    val accent = modeAccentFor(primary, primaryInfo, tokens.isDark)
    val signedIn = vm.isSignedIn(primary)
    val statusText = deckModeStatusText(primaryInfo, signedIn)
    val statusColor = when {
        !primaryInfo.ready -> tokens.textTertiary
        primaryInfo.needsProxy -> tokens.warning
        signedIn -> tokens.positive
        primaryInfo.needsLogin -> tokens.warning
        else -> tokens.positive
    }

    PhoneCard(
        modifier = modifier,
        shape = RoundedCornerShape(MyDouyinRadius.group),
        containerColor = if (isActiveGroup) accent.copy(alpha = 0.13f) else tokens.surface,
        borderColor = if (isActiveGroup) accent.copy(alpha = 0.40f) else tokens.hairline,
        onClick = { onPick(primary) },
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(12.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.Top,
            ) {
                Box(
                    modifier = Modifier
                        .size(38.dp)
                        .clip(RoundedCornerShape(MyDouyinRadius.tile))
                        .background(tokens.surfaceElevated),
                    contentAlignment = Alignment.Center,
                ) {
                    ModeIcon(
                        mode = primary,
                        info = primaryInfo,
                        apiBaseUrl = apiBaseUrl,
                        modifier = Modifier
                            .size(34.dp)
                            .clip(RoundedCornerShape(8.dp)),
                    )
                }
                if (isActiveGroup) {
                    Box(
                        modifier = Modifier
                            .padding(top = 2.dp)
                            .size(8.dp)
                            .clip(CircleShape)
                            .background(accent),
                    )
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    text = if (visibleModes.size > 1) group.title else primaryInfo.label,
                    style = MaterialTheme.typography.titleSmall.copy(
                        fontSize = 15.sp,
                        fontWeight = FontWeight.SemiBold,
                    ),
                    color = tokens.textPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .size(6.dp)
                            .clip(CircleShape)
                            .background(statusColor),
                    )
                    Text(
                        text = statusText,
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.5.sp),
                        color = tokens.textSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }

            if (visibleModes.size > 1) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(30.dp)
                        .clip(RoundedCornerShape(MyDouyinRadius.tile))
                        .background(tokens.surfaceElevated)
                        .padding(2.5.dp),
                    horizontalArrangement = Arrangement.spacedBy(2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    visibleModes.forEach { m ->
                        val subInfo = vm.modeInfo(m)
                        val subSelected = m == primary
                        val subAccent = modeAccentFor(m, subInfo, tokens.isDark)
                        val subOnAccent = onModeAccentInkFor(m, tokens.isDark)
                        val pillBg = when {
                            subSelected && isActiveGroup -> subAccent
                            subSelected -> tokens.surface
                            else -> Color.Transparent
                        }
                        val pillFg = when {
                            subSelected && isActiveGroup -> subOnAccent
                            subSelected -> tokens.textPrimary
                            else -> tokens.textSecondary
                        }
                        Box(
                            modifier = Modifier
                                .weight(1f)
                                .fillMaxHeight()
                                .clip(RoundedCornerShape(7.5.dp))
                                .background(pillBg)
                                .semantics { selected = subSelected && isActiveGroup }
                                .clickable(role = Role.Button) { onPick(m) },
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = compactSubModeLabel(m, subInfo),
                                style = MaterialTheme.typography.labelSmall.copy(
                                    fontSize = if (visibleModes.size >= 3) 10.5.sp else 11.5.sp,
                                    fontWeight = if (subSelected) FontWeight.SemiBold else FontWeight.Medium,
                                ),
                                color = pillFg,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }
            } else {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(30.dp),
                    contentAlignment = Alignment.CenterStart,
                ) {
                    Text(
                        text = singleModeTagline(primary, primaryInfo),
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.5.sp),
                        color = tokens.textTertiary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}

private fun deckModeStatusText(info: ModeInfo, signedIn: Boolean): String = when {
    !info.ready -> "未就绪"
    info.needsProxy -> "需要代理"
    signedIn -> "已登录"
    info.needsLogin -> "需要登录"
    else -> "免登录"
}

private fun compactSubModeLabel(mode: Mode, info: ModeInfo): String = when (mode) {
    Mode.BILI -> "B站"
    Mode.RENREN -> "人人"
    Mode.TVBOX -> "TVBox"
    Mode.DONGPIAN -> "懂片帝"
    Mode.FANQIE -> "番茄"
    Mode.XIMALAYA -> "喜马拉雅"
    else -> info.label
}

private fun singleModeTagline(mode: Mode, info: ModeInfo): String = when (mode) {
    Mode.HONGGUO -> "热门竖屏短剧 · 云端追剧"
    Mode.LIVE -> "虎牙 · 斗鱼 · B站 · 抖音直播"
    else -> info.name
}
