package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.InteractAction
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.collectFoldersError
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent

/**
 * 收藏 on a phone's YouTube player (#758): 稍后观看 and the account's playlists, a tap putting the video
 * in or out of one; 新建播放列表 names a new one that holds it. Without the list (signed out, or it
 * failed) it says why and still offers 稍后观看.
 */
@Composable
internal fun PhoneCollectFoldersSheet(vm: AppViewModel) {
    val picker = vm.collectFolderPicker ?: return
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    PhoneBottomSheet(onDismiss = vm::closeModal) {
        Column(Modifier.fillMaxWidth().navigationBarsPadding().verticalScroll(rememberScrollState()).padding(bottom = 12.dp)) {
            Row(
                Modifier.padding(horizontal = 20.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                PhoneIcon(PhoneIcons.ListIcon, null, Modifier.size(20.dp), tint = accent)
                PhoneText("加入播放列表", style = PhoneTypography.sheetTitle)
            }
            when (val load = picker.folders) {
                Load.Loading -> PhoneText(
                    "正在加载播放列表…",
                    Modifier.padding(horizontal = 20.dp, vertical = 14.dp),
                    style = PhoneTypography.meta,
                    color = tokens.textSecondary,
                )
                is Load.Failed -> {
                    PhoneText(
                        collectFoldersError(load.error),
                        Modifier.padding(horizontal = 20.dp, vertical = 6.dp),
                        style = PhoneTypography.caption,
                        color = tokens.danger,
                    )
                    // 稍后观看 still works as a plain collect.
                    FolderRow("稍后观看", vm.playback.session?.actions?.collected == true) { vm.interact(InteractAction.COLLECT) }
                }
                is Load.Ready -> {
                    load.value.forEach { folder ->
                        FolderRow(folder.title, folder.contains, private = folder.private, pending = folder.id in picker.pending) {
                            vm.toggleCollectFolder(folder)
                        }
                    }
                    NewFolderRow(creating = picker.creating, onCreate = vm::createCollectFolder)
                }
            }
        }
    }
}

@Composable
private fun FolderRow(title: String, contains: Boolean, private: Boolean = false, pending: Boolean = false, onToggle: () -> Unit) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    Row(
        Modifier
            .fillMaxWidth()
            .toggleable(value = contains, enabled = !pending, role = Role.Checkbox) { onToggle() }
            .alpha(if (pending) 0.55f else 1f)
            .padding(horizontal = 20.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Box(
            Modifier
                .size(22.dp)
                .clip(CircleShape)
                .background(if (contains) accent else tokens.surface)
                .border(1.5.dp, if (contains) accent else tokens.hairlineStrong, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            if (contains) PhoneIcon(PhoneIcons.Check, null, Modifier.size(14.dp), tint = MyDouyinColors.onAccent)
        }
        PhoneText(title, Modifier.weight(1f), style = PhoneTypography.body, maxLines = 1)
        if (private) PhoneIcon(PhoneIcons.Lock, "私享", Modifier.size(14.dp), tint = tokens.textTertiary)
    }
}

@Composable
private fun NewFolderRow(creating: Boolean, onCreate: (String) -> Unit) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    var naming by rememberSaveable { mutableStateOf(false) }
    var name by rememberSaveable { mutableStateOf("") }
    if (!naming) {
        IconRow(PhoneIcons.Plus, "新建播放列表") { naming = true }
        return
    }
    val submit = {
        if (name.isNotBlank() && !creating) {
            onCreate(name)
            name = ""
            naming = false
        }
    }
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            Modifier
                .weight(1f)
                .height(44.dp)
                .clip(CircleShape)
                .background(tokens.surface)
                .border(1.dp, tokens.hairlineStrong, CircleShape)
                .padding(horizontal = 14.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            if (name.isEmpty()) PhoneText("播放列表名称", style = PhoneTypography.body, color = tokens.textTertiary, maxLines = 1)
            BasicTextField(
                value = name,
                onValueChange = { name = it },
                singleLine = true,
                textStyle = TextStyle(color = tokens.textPrimary, fontSize = 14.sp),
                cursorBrush = SolidColor(accent),
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions(onDone = { submit() }),
                modifier = Modifier.fillMaxWidth().semantics { contentDescription = "播放列表名称" },
            )
        }
        PhonePrimaryButton(if (creating) "新建中…" else "新建", submit, height = 40.dp)
    }
}

@Composable
private fun IconRow(icon: ImageVector, label: String, onClick: () -> Unit) {
    val accent = LocalAccent.current
    Row(
        Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onClick).padding(horizontal = 20.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Box(Modifier.size(22.dp), contentAlignment = Alignment.Center) { PhoneIcon(icon, null, Modifier.size(18.dp), tint = accent) }
        PhoneText(label, style = PhoneTypography.body, color = accent, maxLines = 1)
    }
}
