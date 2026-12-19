package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.CoreException
import dev.margbug.mydouyin.tv.core.ErrorAction
import dev.margbug.mydouyin.tv.core.ErrorDetail
import dev.margbug.mydouyin.tv.core.PluginMarketItem
import dev.margbug.mydouyin.tv.ui.Load
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch

/** A market entry's install state, from the core's `state` string. */
internal enum class PluginState { NOT_INSTALLED, INSTALLED, UPDATE_AVAILABLE }

internal val PluginMarketItem.pluginState: PluginState
    get() = when (state) {
        "installed" -> PluginState.INSTALLED
        "update_available" -> PluginState.UPDATE_AVAILABLE
        else -> PluginState.NOT_INSTALLED
    }

/** The button under an entry: install a new plugin, update an outdated one, or uninstall. */
internal enum class PluginAction(val label: String) { INSTALL("安装"), UPDATE("更新"), UNINSTALL("卸载") }

internal val PluginMarketItem.primaryAction: PluginAction
    get() = when (pluginState) {
        PluginState.NOT_INSTALLED -> PluginAction.INSTALL
        PluginState.UPDATE_AVAILABLE -> PluginAction.UPDATE
        PluginState.INSTALLED -> PluginAction.UNINSTALL
    }

/** The status line under the name: the version on offer, the installed one, or the update path. */
internal val PluginMarketItem.statusLabel: String
    get() = when (pluginState) {
        PluginState.NOT_INSTALLED -> "v$version"
        PluginState.INSTALLED -> "已安装 v${installedVersion.ifEmpty { version }}"
        PluginState.UPDATE_AVAILABLE -> "可更新 v$installedVersion → v$version"
    }

/** Chips for what a plugin declares (internal/plugin Cap* names); what every plugin has gets none. */
internal fun pluginCapabilityLabels(capabilities: List<String>): List<String> =
    capabilities.mapNotNull { cap ->
        when (cap.lowercase()) {
            "ai_search" -> "AI 找片"
            "search" -> "搜索"
            "short_drama" -> "短剧"
            "calendar" -> "追剧表"
            "danmaku" -> "弹幕"
            "cookie_auth" -> "账号登录"
            "live" -> "直播"
            "vod" -> "点播"
            else -> null
        }
    }.distinct().sorted()

/** The market's filter chips. */
internal enum class PluginFilter(val label: String) {
    ALL("全部"),
    INSTALLED("已安装"),
    UPDATES("可更新"),
    NOT_INSTALLED("未安装"),
}

/** Entries matching [filter] whose name, id, author or description contains [query]. */
internal fun filterPlugins(items: List<PluginMarketItem>, query: String, filter: PluginFilter): List<PluginMarketItem> {
    val q = query.trim()
    return items.filter { item ->
        val stateOk = when (filter) {
            PluginFilter.ALL -> true
            PluginFilter.INSTALLED -> item.pluginState != PluginState.NOT_INSTALLED
            PluginFilter.UPDATES -> item.pluginState == PluginState.UPDATE_AVAILABLE
            PluginFilter.NOT_INSTALLED -> item.pluginState == PluginState.NOT_INSTALLED
        }
        stateOk && (
            q.isEmpty() ||
                listOf(item.label, item.id, item.author, item.description).any { it.contains(q, ignoreCase = true) }
            )
    }
}

/**
 * 设置 → 插件市场 (iOS `PluginMarketViewController`): loads `GET /api/v1/plugins/market`, installs,
 * updates and uninstalls one entry at a time per id, and reloads the market after each change.
 * [notify] shows the outcome as a toast.
 */
internal class PluginMarketStore(
    private val client: CoreClient?,
    private val scope: CoroutineScope,
    private val notify: (String) -> Unit,
    private val onModesChanged: () -> Unit = {},
) {
    var load by mutableStateOf<Load<List<PluginMarketItem>>>(Load.Loading)
        private set
    var refreshing by mutableStateOf(false)
        private set
    /** Ids with an install, update or uninstall in flight. */
    var busy by mutableStateOf<Set<String>>(emptySet())
        private set

    fun refresh() {
        val c = client ?: run {
            load = Load.Failed(ErrorDetail(code = "core", message = "内核未就绪", action = ErrorAction.RETRY))
            return
        }
        if (load is Load.Ready) refreshing = true else load = Load.Loading
        scope.launch {
            load = runCatching { c.pluginMarket() }.fold({ Load.Ready(it) }, { Load.Failed(errorOf(it)) })
            refreshing = false
        }
    }

    fun install(item: PluginMarketItem) {
        val c = client ?: return
        if (item.id in busy) return
        val verb = if (item.pluginState == PluginState.UPDATE_AVAILABLE) "已更新" else "已安装"
        run(item.id) {
            runCatching { c.installPlugin(item.id) }
                .onSuccess {
                    notify("$verb「${item.label}」")
                    onModesChanged()
                }
                .onFailure { notify("安装失败：${errorOf(it).message}") }
        }
    }

    fun uninstall(item: PluginMarketItem) {
        val c = client ?: return
        if (item.id in busy) return
        run(item.id) {
            runCatching { c.uninstallPlugin(item.id) }
                .onSuccess {
                    notify("已卸载「${item.label}」")
                    onModesChanged()
                }
                .onFailure { notify("卸载失败：${errorOf(it).message}") }
        }
    }

    private fun run(id: String, block: suspend () -> Unit) {
        busy = busy + id
        scope.launch {
            try {
                block()
                client?.let { c -> runCatching { c.pluginMarket() }.onSuccess { load = Load.Ready(it) } }
            } finally {
                busy = busy - id
            }
        }
    }

    private fun errorOf(e: Throwable): ErrorDetail =
        (e as? CoreException)?.detail ?: ErrorDetail(code = "io", message = e.message ?: "网络错误", action = ErrorAction.RETRY)
}
