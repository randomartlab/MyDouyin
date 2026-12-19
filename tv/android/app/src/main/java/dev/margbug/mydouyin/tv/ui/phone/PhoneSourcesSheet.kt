package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.margbug.mydouyin.tv.core.ChannelKind
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.SourceEntry
import dev.margbug.mydouyin.tv.core.TvboxSources
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSectionGroup
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.valueOrNull

/** The four things 「添加订阅/网盘」 adds (iOS `didTapAddSource`): wire kind, drive type, and which fields it asks for. */
internal enum class SourceFormKind(val label: String, val kind: String, val type: String, val hint: String) {
    SUBSCRIPTION("TVBox 订阅", "sub", "", "TVBox / 影视仓订阅 JSON 地址"),
    WEBDAV("WebDAV 网盘", "disk", "webdav", "WebDAV 地址，如 https://dav.example.com/"),
    OPENLIST("OpenList 网盘", "disk", "openlist", "OpenList / Alist 地址"),
    LIVE("M3U / TXT 直播源", "live", "", "M3U 或 TXT 直播源地址"),
    ;

    val asksCredentials: Boolean get() = this == WEBDAV
    val asksToken: Boolean get() = this == OPENLIST
}

/** One section of the source list: its wire kind (sub, disk, live) and the entries. */
internal data class SourceGroup(val title: String, val kind: String, val entries: List<SourceEntry>)

internal fun sourceGroups(s: TvboxSources): List<SourceGroup> = listOf(
    SourceGroup("订阅源", "sub", s.subscriptions.map { it.copy(active = it.active || it.id == s.activeSubId) }),
    SourceGroup("网盘", "disk", s.disks),
    SourceGroup("直播源", "live", s.lives),
).filter { it.entries.isNotEmpty() }

/**
 * MyTV's sources as phone rows (iOS 片库 › 影视源): a subscription becomes the active one on tap;
 * inside MyTV ([inBrowse]) a drive or live source opens its channel. Every row deletes after a
 * confirmation, and 「+ 添加订阅/网盘」 opens [AddSourceSheet].
 */
internal fun LazyListScope.phoneSourceItems(
    vm: AppViewModel,
    inBrowse: Boolean,
    onAdd: () -> Unit,
    onDelete: (SourceEntry, String) -> Unit,
) {
    when (val s = vm.sources) {
        Load.Loading -> item(key = "sources-loading") { SourcesHint("正在读取影视源…") }
        is Load.Failed -> item(key = "sources-error") {
            SourcesHint(s.error.message.ifEmpty { "读取影视源失败" }, actionLabel = "重试", onAction = vm::refreshSources)
        }
        is Load.Ready -> {
            val groups = sourceGroups(s.value)
            if (groups.isEmpty()) {
                item(key = "sources-empty") { SourcesHint("还没有影视源：添加 TVBox 订阅、WebDAV / OpenList 网盘或 M3U 直播源") }
            }
            groups.forEach { group ->
                item(key = "sources-${group.kind}") {
                    PhoneSectionGroup(title = "${group.title} · ${group.entries.size}", modifier = Modifier.padding(horizontal = 16.dp)) {
                        group.entries.forEachIndexed { i, entry ->
                            // A drive's own `kind` is its type (webdav, openlist); the API wants the group's wire kind.
                            val kind = group.kind
                            BrowseSourceRow(
                                entry = entry,
                                kind = kind,
                                onClick = { activateSource(vm, entry, kind, inBrowse) },
                                onDelete = { onDelete(entry, kind) },
                            )
                            if (i < group.entries.lastIndex) PhoneHairlineDivider(Modifier.padding(start = 62.dp))
                        }
                    }
                }
            }
        }
    }
    item(key = "sources-add") {
        Box(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp)) {
            PhonePrimaryButton(label = "+ 添加订阅/网盘", onClick = onAdd, modifier = Modifier.fillMaxWidth())
        }
    }
}

private fun activateSource(vm: AppViewModel, entry: SourceEntry, kind: String, inBrowse: Boolean) {
    val channels = vm.channels.valueOrNull.orEmpty()
    when {
        kind == "sub" -> if (!entry.active) vm.activateSource(entry.id)
        !inBrowse || vm.mode != Mode.TVBOX -> vm.showToast("「${entry.name.ifBlank { entry.url }}」在 MyTV 的${if (kind == "disk") "网盘" else "直播"}频道里浏览")
        kind == "disk" -> channels.firstOrNull { it.kind == ChannelKind.DISK }?.let {
            vm.selectChannel(it)
            vm.openDisk(entry.id, entry.name)
        }
        else -> channels.firstOrNull { it.kind == ChannelKind.LIVE }?.let(vm::selectChannel)
    }
}

@Composable
private fun SourcesHint(text: String, actionLabel: String? = null, onAction: () -> Unit = {}) {
    Column(
        Modifier.fillMaxWidth().padding(horizontal = 24.dp, vertical = 20.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        PhoneText(text, style = PhoneTypography.caption, color = MyDouyinColors.current.textSecondary)
        if (actionLabel != null) PhoneSecondaryButton(label = actionLabel, onClick = onAction, height = 34.dp)
    }
}

/** The whole source manager as one list, for MyTV's 片源 channel and the library's 影视源 tab. */
@Composable
internal fun PhoneSourcesList(vm: AppViewModel, inBrowse: Boolean, bottomPadding: Dp) {
    var adding by rememberSaveable { mutableStateOf(false) }
    var deleting by remember { mutableStateOf<Pair<SourceEntry, String>?>(null) }
    LaunchedEffect(Unit) { vm.refreshSources() }
    LazyColumn(
        Modifier.fillMaxSize(),
        contentPadding = PaddingValues(top = 12.dp, bottom = bottomPadding),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        phoneSourceItems(vm, inBrowse, onAdd = { adding = true }, onDelete = { entry, kind -> deleting = entry to kind })
    }
    if (adding) AddSourceSheet(vm) { adding = false }
    deleting?.let { (entry, kind) ->
        PhoneConfirmSheet(
            title = "删除「${entry.name.ifBlank { entry.url }}」？",
            message = "删除后需要重新添加才能使用。",
            onConfirm = { vm.deleteSource(entry.id, kind) },
        ) { deleting = null }
    }
}

/** A destructive yes/no question as a small sheet (iOS's destructive alert). */
@Composable
internal fun PhoneConfirmSheet(title: String, message: String, onConfirm: () -> Unit, confirmLabel: String = "删除", onDismiss: () -> Unit) {
    PhoneRootSheet { PhoneBottomSheet(onDismiss = onDismiss) {
        val sheet = this
        Column(Modifier.fillMaxWidth().padding(20.dp).navigationBarsPadding(), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            PhoneText(title, style = PhoneTypography.sheetTitle)
            if (message.isNotEmpty()) PhoneText(message, style = PhoneTypography.caption, color = MyDouyinColors.current.textSecondary)
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                PhoneSecondaryButton(label = "取消", onClick = { sheet.dismiss() }, modifier = Modifier.weight(1f))
                PhonePrimaryButton(
                    label = confirmLabel,
                    onClick = { sheet.dismiss(onConfirm) },
                    modifier = Modifier.weight(1f),
                    accent = MyDouyinColors.current.danger,
                )
            }
        }
    } }
}

/** Picks one of the four [SourceFormKind]s, then asks for its fields and adds it (`POST /api/v1/tvbox/sources`). */
@Composable
internal fun AddSourceSheet(vm: AppViewModel, onDismiss: () -> Unit) {
    val tokens = MyDouyinColors.current
    var kind by rememberSaveable { mutableStateOf<SourceFormKind?>(null) }
    var name by rememberSaveable { mutableStateOf("") }
    var url by rememberSaveable { mutableStateOf("") }
    var username by rememberSaveable { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    var token by remember { mutableStateOf("") }
    var submitting by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf("") }
    PhoneRootSheet { PhoneBottomSheet(onDismiss = onDismiss) {
        val sheet = this
        Column(
            Modifier.fillMaxWidth().imePadding().navigationBarsPadding().padding(horizontal = 20.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            val form = kind
            PhoneText(if (form == null) "添加影视源" else "添加${form.label}", style = PhoneTypography.sheetTitle)
            if (form == null) {
                PhoneSectionGroup {
                    SourceFormKind.entries.forEachIndexed { i, k ->
                        Row(
                            Modifier.fillMaxWidth().clickable(role = Role.Button) { kind = k; error = "" }.padding(horizontal = 14.dp, vertical = 13.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(12.dp),
                        ) {
                            PhoneIcon(
                                when (k) {
                                    SourceFormKind.SUBSCRIPTION -> PhoneIcons.Tv
                                    SourceFormKind.LIVE -> PhoneIcons.Wifi
                                    else -> PhoneIcons.Globe
                                },
                                null, Modifier.size(18.dp), tint = tokens.textSecondary,
                            )
                            Column(Modifier.weight(1f)) {
                                PhoneText(k.label, style = PhoneTypography.label, maxLines = 1)
                                PhoneText(k.hint, style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
                            }
                            PhoneIcon(PhoneIcons.ChevronRight, null, Modifier.size(14.dp), tint = tokens.textTertiary)
                        }
                        if (i < SourceFormKind.entries.lastIndex) PhoneHairlineDivider(Modifier.padding(start = 44.dp))
                    }
                }
            } else {
                val focus = LocalFocusManager.current
                val scroll = rememberScrollState()
                LaunchedEffect(error) { if (error.isNotEmpty()) scroll.scrollTo(0) }
                Column(
                    Modifier.fillMaxWidth().weight(1f, fill = false).verticalScroll(scroll),
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    if (error.isNotEmpty()) PhoneText(error, style = PhoneTypography.caption, color = tokens.danger)
                    SheetField(name, { name = it }, "名称（可留空）")
                    SheetField(url, { url = it }, form.hint, keyboard = KeyboardType.Uri)
                    if (form.asksCredentials) {
                        SheetField(username, { username = it }, "用户名")
                        SheetField(password, { password = it }, "密码", keyboard = KeyboardType.Password, secret = true)
                    }
                    if (form.asksToken) SheetField(token, { token = it }, "令牌 Token（可留空）", secret = true)
                }
                Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    PhoneSecondaryButton(label = "返回", onClick = { kind = null }, modifier = Modifier.weight(1f))
                    PhonePrimaryButton(
                        label = if (submitting) "添加中…" else "添加",
                        onClick = {
                            if (submitting) return@PhonePrimaryButton
                            focus.clearFocus()
                            if (!url.trim().startsWith("http://") && !url.trim().startsWith("https://")) {
                                error = "请输入 http:// 或 https:// 开头的地址"
                                return@PhonePrimaryButton
                            }
                            submitting = true
                            error = ""
                            vm.addSource(
                                kind = form.kind,
                                name = name,
                                url = url,
                                type = form.type,
                                username = username,
                                password = password,
                                token = token,
                                onError = { error = it; submitting = false },
                                onDone = { submitting = false; sheet.dismiss() },
                            )
                        },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
    } }
}

@Composable
internal fun SheetField(
    value: String,
    onChange: (String) -> Unit,
    placeholder: String,
    keyboard: KeyboardType = KeyboardType.Text,
    secret: Boolean = false,
    minHeight: Dp = 44.dp,
    singleLine: Boolean = true,
) {
    val tokens = MyDouyinColors.current
    BasicTextField(
        value = value,
        onValueChange = onChange,
        singleLine = singleLine,
        textStyle = PhoneTypography.body.copy(color = tokens.textPrimary),
        cursorBrush = SolidColor(tokens.textPrimary),
        keyboardOptions = KeyboardOptions(keyboardType = keyboard, autoCorrectEnabled = false),
        visualTransformation = if (secret) PasswordVisualTransformation() else VisualTransformation.None,
        modifier = Modifier.fillMaxWidth(),
        decorationBox = { inner ->
            Box(
                Modifier.fillMaxWidth().height(if (singleLine) minHeight else minHeight.coerceAtLeast(120.dp))
                    .clip(RoundedCornerShape(MyDouyinRadius.control))
                    .background(tokens.surface)
                    .border(1.dp, tokens.hairlineStrong, RoundedCornerShape(MyDouyinRadius.control))
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                contentAlignment = if (singleLine) Alignment.CenterStart else Alignment.TopStart,
            ) {
                if (value.isEmpty()) PhoneText(placeholder, style = PhoneTypography.body, color = tokens.textTertiary, maxLines = if (singleLine) 1 else 3)
                inner()
            }
        },
    )
}
