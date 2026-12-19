package dev.margbug.mydouyin.tv.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.PluginMarketItem
import dev.margbug.mydouyin.tv.ui.phone.PluginAction
import dev.margbug.mydouyin.tv.ui.phone.PluginFilter
import dev.margbug.mydouyin.tv.ui.phone.PluginMarketStore
import dev.margbug.mydouyin.tv.ui.phone.filterPlugins
import dev.margbug.mydouyin.tv.ui.phone.primaryAction
import dev.margbug.mydouyin.tv.ui.phone.statusLabel
import dev.margbug.mydouyin.tv.ui.theme.TvColors

@Composable
internal fun TvPluginMarketDialog(vm: AppViewModel, onDismiss: () -> Unit) {
    val scope = rememberCoroutineScope()
    val store = remember(vm.client) {
        PluginMarketStore(vm.client, scope, notify = { vm.showToast(it) }, onModesChanged = vm::reloadModes)
    }
    LaunchedEffect(store) { store.refresh() }
    var filter by remember { mutableStateOf(PluginFilter.ALL) }
    val filters = remember { PluginFilter.entries.associateWith { FocusRequester() } }
    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        LaunchedEffect(Unit) { filters.getValue(filter).requestFocus() }
        Box(
            Modifier.fillMaxSize(0.9f).background(TvColors.ground, RoundedCornerShape(20.dp))
                .onPreviewKeyEvent {
                    if (it.key != Key.Back) return@onPreviewKeyEvent false
                    if (it.type == KeyEventType.KeyUp) onDismiss()
                    true
                },
        ) {
            Column(Modifier.padding(24.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                Text("插件市场", style = MaterialTheme.typography.headlineSmall, color = TvColors.text)
                Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    PluginFilter.entries.forEach { tab ->
                        PillButton(tab.label, { filter = tab }, Modifier.focusRequester(filters.getValue(tab)), selected = filter == tab)
                    }
                    PillButton(if (store.refreshing) "刷新中…" else "刷新", {
                        if (!store.refreshing && store.busy.isEmpty() && store.load !is Load.Loading) store.refresh()
                    })
                }
                when (val load = store.load) {
                    Load.Loading -> Text("正在加载插件…", color = TvColors.textDim)
                    is Load.Failed -> SettingRow(load.error.message, "重试") {
                        filters.getValue(filter).requestFocus()
                        store.refresh()
                    }
                    is Load.Ready -> {
                        val shown = filterPlugins(load.value, "", filter)
                        if (shown.isEmpty()) Text("暂无符合条件的插件", color = TvColors.textDim)
                        LazyColumn(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            items(shown, key = { it.id }) { item ->
                                TvPluginRow(item, store) {
                                    // A successful action can remove the focused row from this filter.
                                    if (filter != PluginFilter.ALL) filters.getValue(filter).requestFocus()
                                }
                            }
                        }
                    }
                }
            }
            ToastHost(vm.toast, Modifier.align(Alignment.BottomCenter))
        }
    }
}

@Composable
private fun TvPluginRow(item: PluginMarketItem, store: PluginMarketStore, onAction: () -> Unit) {
    var focused by remember { mutableStateOf(false) }
    var confirming by remember(item) { mutableStateOf(false) }
    val busy = item.id in store.busy
    val uninstall = item.primaryAction == PluginAction.UNINSTALL
    TvSurface(
        modifier = Modifier.fillMaxWidth(),
        focusScale = 1f,
        onFocus = {
            focused = it
            if (!it) confirming = false
        },
        onClick = {
            if (busy || store.refreshing) return@TvSurface
            if (uninstall && !confirming) {
                confirming = true
                return@TvSurface
            }
            confirming = false
            onAction()
            if (uninstall) store.uninstall(item) else store.install(item)
        },
    ) {
        val color = if (focused) TvColors.focusText else TvColors.text
        Row(
            Modifier.fillMaxWidth().padding(16.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Column(Modifier.weight(1f)) {
                Text(item.label, color = color, style = MaterialTheme.typography.titleMedium)
                Text(
                    listOf(item.statusLabel, item.author, item.description).filter { it.isNotBlank() }.joinToString(" · "),
                    color = if (focused) color else TvColors.textDim, maxLines = 2, overflow = TextOverflow.Ellipsis,
                )
            }
            Text(when {
                busy -> "处理中…"
                confirming -> "再次按确定卸载"
                else -> item.primaryAction.label
            }, color = color)
        }
    }
}
