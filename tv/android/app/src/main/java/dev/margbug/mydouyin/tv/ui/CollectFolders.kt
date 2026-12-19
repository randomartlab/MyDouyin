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
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.CollectFolder
import dev.margbug.mydouyin.tv.core.ErrorAction
import dev.margbug.mydouyin.tv.core.ErrorDetail
import dev.margbug.mydouyin.tv.core.InteractAction
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.ui.phone.PhoneCollectFoldersSheet
import dev.margbug.mydouyin.tv.ui.theme.TvColors

/**
 * The 加入播放列表 picker for one video (#758): the folders it can go into as loaded, the ones with a
 * change on its way to the core, and whether a new one is being made.
 */
internal data class CollectFolderPicker(
    val source: Mode,
    val videoId: String,
    val folders: Load<List<CollectFolder>> = Load.Loading,
    val pending: Set<String> = emptySet(),
    val creating: Boolean = false,
) {
    fun withFolder(id: String, contains: Boolean): CollectFolderPicker =
        copy(folders = folders.valueOrNull?.let { list -> Load.Ready(list.map { if (it.id == id) it.copy(contains = contains) else it }) } ?: folders)
}

/** Why the playlists did not load: sign in first, or what the core said. */
internal fun collectFoldersError(e: ErrorDetail): String =
    if (e.action == ErrorAction.LOGIN) "${e.message.ifEmpty { "登录 YouTube 后选择播放列表" }}（设置 → 平台与账号 扫码登录）"
    else "播放列表加载失败：${e.message.ifEmpty { "网络错误" }}"

/** The picker as a TV dialog; a phone gets its bottom sheet. */
@Composable
internal fun CollectFoldersModal(vm: AppViewModel) {
    if (!LocalIsTv.current) return PhoneCollectFoldersSheet(vm)
    val picker = vm.collectFolderPicker ?: return
    var name by remember { mutableStateOf("") }
    val first = remember { FocusRequester() }
    val back = remember { FocusRequester() }
    OverlayFrame(TvColors.scrim, vm::closeModal) {
        Column(
            Modifier
                .widthIn(min = 360.dp, max = 560.dp)
                .background(TvColors.surface, RoundedCornerShape(20.dp))
                .border(1.dp, TvColors.border, RoundedCornerShape(20.dp))
                .pointerInput(Unit) { detectTapGestures {} }
                .verticalScroll(rememberScrollState())
                .padding(28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text("加入播放列表", style = MaterialTheme.typography.headlineSmall, color = TvColors.text)
            when (val load = picker.folders) {
                Load.Loading -> Text("正在加载播放列表…", style = MaterialTheme.typography.bodySmall, color = TvColors.textDim)
                is Load.Failed -> {
                    Text(collectFoldersError(load.error), style = MaterialTheme.typography.bodySmall, color = TvColors.danger)
                    // 稍后观看 still works as a plain collect.
                    val collected = vm.playback.session?.actions?.collected == true
                    PillButton(
                        if (collected) "已在稍后观看" else "稍后观看",
                        { vm.interact(InteractAction.COLLECT) },
                        Modifier.fillMaxWidth().focusRequester(first),
                        selected = collected,
                        leading = if (collected) "✓" else "+",
                    )
                }
                is Load.Ready -> {
                    load.value.forEachIndexed { i, folder ->
                        PillButton(
                            folder.title + if (folder.private) " · 私享" else "",
                            { vm.toggleCollectFolder(folder) },
                            Modifier.fillMaxWidth().then(if (i == 0) Modifier.focusRequester(first) else Modifier),
                            selected = folder.contains,
                            leading = if (folder.contains) "✓" else "+",
                        )
                    }
                    val create = {
                        if (name.isNotBlank()) {
                            vm.createCollectFolder(name)
                            name = ""
                        }
                    }
                    SourceInputField("新建播放列表", name, "输入名称，确定后新建并加入", imeAction = ImeAction.Done, onDone = create) { name = it }
                    PillButton(if (picker.creating) "正在新建…" else "新建并加入", create, leading = "+")
                }
            }
            PillButton("返回", vm::closeModal, Modifier.focusRequester(back))
        }
    }
    LaunchedEffect(picker.folders is Load.Loading) {
        repeat(3) {
            withFrameNanos { }
            val target = if (picker.folders is Load.Loading) back else first
            if (runCatching { target.requestFocus() }.getOrDefault(false)) return@LaunchedEffect
        }
    }
}
