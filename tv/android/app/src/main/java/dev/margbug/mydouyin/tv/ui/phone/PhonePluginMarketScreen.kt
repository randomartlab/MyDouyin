package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PluginMarketItem
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneCard
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePullToRefreshBox
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSearchBar
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent

private fun parseAccent(hex: String): Color? =
    runCatching { Color(android.graphics.Color.parseColor(if (hex.startsWith("#")) hex else "#$hex")) }.getOrNull()

/** 设置 → 插件市场 (iOS `PluginMarketViewController`). */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PhonePluginMarketScreen(vm: AppViewModel, onBack: () -> Unit) {
    val tokens = MyDouyinColors.current
    val scope = rememberCoroutineScope()
    val store = remember { PluginMarketStore(vm.client, scope, notify = { vm.showToast(it) }, onModesChanged = vm::reloadModes) }
    var query by rememberSaveable { mutableStateOf("") }
    var filter by rememberSaveable { mutableStateOf(PluginFilter.ALL) }
    var confirmUninstall by remember { mutableStateOf<PluginMarketItem?>(null) }

    LaunchedEffect(store) { store.refresh() }

    Column(Modifier.fillMaxSize().background(tokens.canvas)) {
        SettingsSubpageHeader(title = "插件市场", onBack = onBack)
        PhonePullToRefreshBox(
            refreshing = store.refreshing,
            onRefresh = store::refresh,
            modifier = Modifier.fillMaxSize(),
        ) {
            LazyColumn(
                modifier = Modifier.fillMaxSize().padding(bottom = phoneListBottomPadding()),
                contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 24.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                item(key = "search") {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        PhoneSearchBar(value = query, onValueChange = { query = it }, placeholder = "搜索插件名称、作者或功能")
                        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            PluginFilter.entries.forEach { f ->
                                PhoneChip(label = f.label, selected = filter == f, onClick = { filter = f })
                            }
                        }
                    }
                }
                when (val load = store.load) {
                    Load.Loading -> item(key = "loading") { MarketStatus("正在加载插件市场…") }
                    is Load.Failed -> item(key = "failed") {
                        MarketStatus("插件市场加载失败", load.error.message) {
                            PhonePrimaryButton(label = "重试", onClick = store::refresh, height = 38.dp)
                        }
                    }
                    is Load.Ready -> {
                        val shown = filterPlugins(load.value, query, filter)
                        if (shown.isEmpty()) {
                            item(key = "empty") {
                                MarketStatus(
                                    if (load.value.isEmpty()) "插件市场暂时没有插件" else "没有符合条件的插件",
                                    if (load.value.isEmpty()) "下拉可重新加载" else "换个关键词或筛选试试",
                                )
                            }
                        }
                        items(shown, key = { it.id }) { item ->
                            PluginMarketCard(
                                vm = vm,
                                item = item,
                                busy = item.id in store.busy,
                                onInstall = { store.install(item) },
                                onUninstall = { confirmUninstall = item },
                            )
                        }
                    }
                }
                item(key = "footer") {
                    PhoneText(
                        "插件在内核里运行，安装后出现在模式切换面板里。切到支持 AI 找片的插件（如懂片帝）后，搜索页可选「AI 找片」。",
                        style = PhoneTypography.meta,
                        color = tokens.textTertiary,
                        modifier = Modifier.padding(horizontal = 4.dp),
                    )
                }
            }
        }
    }

    confirmUninstall?.let { item ->
        PhoneRootSheet {
            PhoneBottomSheet(onDismiss = { confirmUninstall = null }) {
                val sheet = this
                Column(
                    Modifier.fillMaxWidth().padding(start = 20.dp, end = 20.dp, top = 6.dp, bottom = 20.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    PhoneText("卸载「${item.label}」？", style = PhoneTypography.sheetTitle)
                    PhoneText(
                        "它的模式会从切换面板消失，可以随时从插件市场重新安装。",
                        style = PhoneTypography.caption,
                        color = tokens.textSecondary,
                    )
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        PhoneSecondaryButton(label = "取消", onClick = { sheet.dismiss() }, modifier = Modifier.weight(1f), height = 44.dp)
                        PhonePrimaryButton(
                            label = "卸载",
                            onClick = { sheet.dismiss { store.uninstall(item) } },
                            modifier = Modifier.weight(1f),
                            accent = tokens.danger,
                            onAccent = Color.White,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun MarketStatus(title: String, detail: String? = null, action: (@Composable () -> Unit)? = null) {
    val tokens = MyDouyinColors.current
    Column(
        Modifier.fillMaxWidth().padding(vertical = 28.dp, horizontal = 12.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        PhoneText(title, style = PhoneTypography.label, color = tokens.textSecondary)
        if (!detail.isNullOrEmpty()) PhoneText(detail, style = PhoneTypography.meta, color = tokens.textTertiary)
        action?.invoke()
    }
}

/** One entry: icon, full name (never truncated), status, description, author and capability chips, then its action. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PluginMarketCard(
    vm: AppViewModel,
    item: PluginMarketItem,
    busy: Boolean,
    onInstall: () -> Unit,
    onUninstall: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val accent = parseAccent(item.accentColor) ?: LocalAccent.current
    val mode = Mode.fromId(item.id)?.takeIf { m -> vm.modes.any { it.id == m } }
    val state = item.pluginState
    val statusColor = when (state) {
        PluginState.NOT_INSTALLED -> tokens.textTertiary
        PluginState.INSTALLED -> tokens.positive
        PluginState.UPDATE_AVAILABLE -> accent
    }
    PhoneCard(modifier = Modifier.fillMaxWidth(), shape = RoundedCornerShape(MyDouyinRadius.group)) {
        Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                if (mode != null) {
                    ModeIcon(mode, vm.modeInfo(mode), vm.client?.endpoint?.apiBaseUrl, Modifier.size(40.dp).clip(RoundedCornerShape(10.dp)))
                } else {
                    Box(
                        Modifier.size(40.dp).clip(RoundedCornerShape(10.dp)).background(accent),
                        contentAlignment = Alignment.Center,
                    ) {
                        PhoneText(item.label.take(1), style = PhoneTypography.sectionTitle, color = Color.White)
                    }
                }
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    PhoneText(item.label, style = PhoneTypography.label.copy(fontSize = 16.sp, fontWeight = FontWeight.SemiBold))
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                        MarketPill(item.statusLabel, statusColor)
                        if (item.official) MarketPill("官方", accent)
                    }
                }
            }
            if (item.description.isNotEmpty()) {
                PhoneText(item.description, style = PhoneTypography.caption, color = tokens.textSecondary)
            }
            val chips = pluginCapabilityLabels(item.capabilities)
            if (item.author.isNotEmpty() || chips.isNotEmpty()) {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    if (item.author.isNotEmpty()) {
                        PhoneText("作者 ${item.author}", style = PhoneTypography.meta, color = tokens.textTertiary, modifier = Modifier.padding(vertical = 3.dp))
                    }
                    chips.forEach { MarketPill(it, tokens.textSecondary, outlined = true) }
                }
            }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
                when {
                    busy -> {
                        MarketSpinner(accent, 18.dp)
                        PhoneText(
                            if (state == PluginState.NOT_INSTALLED) "正在安装…" else "处理中…",
                            style = PhoneTypography.label,
                            color = accent,
                        )
                    }
                    state == PluginState.NOT_INSTALLED ->
                        PhonePrimaryButton(label = PluginAction.INSTALL.label, onClick = onInstall, accent = accent, height = 36.dp)
                    state == PluginState.UPDATE_AVAILABLE -> {
                        PhonePrimaryButton(label = PluginAction.UPDATE.label, onClick = onInstall, accent = accent, height = 36.dp)
                        PhoneSecondaryButton(label = PluginAction.UNINSTALL.label, onClick = onUninstall, height = 36.dp, contentColor = tokens.danger)
                    }
                    else -> {
                        PhoneText("已安装", style = PhoneTypography.label, color = tokens.positive, modifier = Modifier.weight(1f))
                        PhoneSecondaryButton(label = PluginAction.UNINSTALL.label, onClick = onUninstall, height = 36.dp, contentColor = tokens.danger)
                    }
                }
            }
        }
    }
}

@Composable
private fun MarketPill(text: String, color: Color, outlined: Boolean = false) {
    val tokens = MyDouyinColors.current
    val shape = RoundedCornerShape(MyDouyinRadius.badge)
    PhoneText(
        text,
        style = PhoneTypography.badge,
        color = color,
        modifier = Modifier
            .clip(shape)
            .then(
                if (outlined) Modifier.background(tokens.surfaceElevated).border(1.dp, tokens.hairline, shape)
                else Modifier.background(color.copy(alpha = if (tokens.isDark) 0.18f else 0.12f)),
            )
            .padding(horizontal = 7.dp, vertical = 3.dp),
    )
}

@Composable
private fun MarketSpinner(color: Color, size: Dp) {
    val spin = rememberInfiniteTransition(label = "pluginBusy")
    val angle by spin.animateFloat(0f, 360f, infiniteRepeatable(tween(900, easing = LinearEasing)), label = "pluginBusyAngle")
    Canvas(Modifier.size(size).graphicsLayer { rotationZ = angle }.semantics { contentDescription = "处理中" }) {
        drawArc(color, startAngle = -90f, sweepAngle = 280f, useCenter = false, style = Stroke(width = 2.2.dp.toPx(), cap = StrokeCap.Round))
    }
}
