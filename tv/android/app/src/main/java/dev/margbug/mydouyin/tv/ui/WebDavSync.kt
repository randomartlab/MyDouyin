package dev.margbug.mydouyin.tv.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.WebDavPatch

/** The colors of the screen holding [WebDavSyncSection]. */
internal data class WebDavColors(val text: Color, val dim: Color, val faint: Color, val field: Color, val accent: Color)

/**
 * WebDAV 登录同步 (#779): the folder, its account and the passphrase that seals this device's
 * logins, then 测试连接, 上传 and 恢复. A desktop restores the same folder from its
 * 设置 → WebDAV 云同步, off the LAN too. [button] draws each action in the holding screen's style.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun WebDavSyncSection(
    vm: AppViewModel,
    colors: WebDavColors,
    button: @Composable (label: String, onClick: () -> Unit) -> Unit,
) {
    val v = vm.webdav
    LaunchedEffect(Unit) { vm.loadWebDav() }
    var url by rememberSaveable(v.url) { mutableStateOf(v.url) }
    var dir by rememberSaveable(v.dir) { mutableStateOf(v.dir) }
    var user by rememberSaveable(v.user) { mutableStateOf(v.user) }
    var password by rememberSaveable { mutableStateOf("") }
    var passphrase by rememberSaveable { mutableStateOf("") }
    fun run(action: String) {
        vm.runWebDav(
            action,
            WebDavPatch(
                url = url.trim(),
                dir = dir.trim(),
                user = user.trim(),
                password = password.ifEmpty { null },
                passphrase = passphrase.ifEmpty { null },
            ),
        )
        password = ""
        passphrase = ""
    }
    Column(verticalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.fillMaxWidth()) {
        Text(
            "把这台设备的登录账号用账号口令加密（AES-256-GCM）后放进坚果云、Nextcloud 或 NAS 的 WebDAV 文件夹。" +
                "电脑在「设置 → WebDAV 云同步」填同一个文件夹和口令，就能不扫码恢复，不在同一局域网也行；电脑上传的账号这里也能恢复。",
            style = MaterialTheme.typography.bodySmall,
            color = colors.dim,
        )
        WebDavField("地址", url, "https://dav.jianguoyun.com/dav/MyDouyin/", colors, KeyboardType.Uri) { url = it }
        WebDavField("目录", dir, "留空，或和电脑上填的一样", colors) { dir = it }
        WebDavField("用户名", user, "WebDAV 用户名", colors, KeyboardType.Email) { user = it }
        WebDavField("密码", password, if (v.passwordSet) "已保存，留空不改" else "坚果云填第三方应用密码", colors, secret = true) { password = it }
        WebDavField("账号口令", passphrase, if (v.passphraseSet) "已保存，留空不改" else "至少 8 个字符，各设备填同一个", colors, secret = true) { passphrase = it }
        FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            val busy = vm.webdavBusy
            button(if (busy == "test") "连接中…" else "测试连接") { run("test") }
            button(if (busy == "upload") "上传中…" else "上传登录账号") { run("upload") }
            button(if (busy == "restore") "恢复中…" else "从云端恢复账号") { run("restore") }
        }
    }
}

@Composable
private fun WebDavField(
    label: String,
    value: String,
    placeholder: String,
    colors: WebDavColors,
    keyboard: KeyboardType = KeyboardType.Text,
    secret: Boolean = false,
    onValueChange: (String) -> Unit,
) {
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text(label, style = MaterialTheme.typography.bodySmall, color = colors.dim)
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .background(colors.field, RoundedCornerShape(10.dp))
                .padding(horizontal = 14.dp, vertical = 10.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            BasicTextField(
                value = value,
                onValueChange = { onValueChange(it.take(512)) },
                modifier = Modifier.fillMaxWidth().heightIn(min = 24.dp),
                singleLine = true,
                textStyle = MaterialTheme.typography.bodyMedium.copy(color = colors.text),
                cursorBrush = SolidColor(colors.accent),
                visualTransformation = if (secret) PasswordVisualTransformation() else VisualTransformation.None,
                keyboardOptions = KeyboardOptions(
                    keyboardType = if (secret) KeyboardType.Password else keyboard,
                    imeAction = ImeAction.Next,
                    autoCorrectEnabled = false,
                ),
                decorationBox = { field ->
                    Box(contentAlignment = Alignment.CenterStart) {
                        if (value.isEmpty()) Text(placeholder, style = MaterialTheme.typography.bodyMedium, color = colors.faint, maxLines = 1)
                        field()
                    }
                },
            )
        }
    }
}
