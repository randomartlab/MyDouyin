package dev.margbug.mydouyin.tv.ui.phone

import android.annotation.SuppressLint
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.MutableContextWrapper
import android.graphics.Bitmap
import android.net.Uri
import android.view.View
import android.view.ViewGroup
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import dev.margbug.mydouyin.tv.core.AuthModeStatus
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import dev.margbug.mydouyin.tv.core.ToastLevel
import dev.margbug.mydouyin.tv.core.WebAuthCookie
import dev.margbug.mydouyin.tv.core.WebLoginSite
import dev.margbug.mydouyin.tv.core.collectCookiesForUrl
import dev.margbug.mydouyin.tv.core.configureReverseWebView
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.DOUYIN_APP_UNAVAILABLE
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.Page
import dev.margbug.mydouyin.tv.ui.PhoneRemoteContent
import dev.margbug.mydouyin.tv.ui.QrCode
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSectionGroup
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.modeAccentFor
import dev.margbug.mydouyin.tv.ui.douyinLoginUri
import dev.margbug.mydouyin.tv.ui.modeSupportsQrLogin
import dev.margbug.mydouyin.tv.ui.openDouyinApp
import dev.margbug.mydouyin.tv.ui.pluginSupportsCookieImport
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.jsonPrimitive

/** The ways a platform can be signed in to from a phone, in the order the sheet offers them. */
internal enum class LoginMethod(val label: String, val hint: String) {
    QR("扫码 / 设备码登录", "用手机 App 扫码，或在浏览器输入设备码"),
    WEB("网页登录", "在内置网页里登录，登录状态自动导入"),
    COOKIE("粘贴 Cookie", "粘贴浏览器里的 Cookie 请求头或导出的 JSON"),
    COMPANION("桌面伴侣同步", "同步电脑上已登录的账号"),
}

/**
 * The core answers an empty [AuthModeStatus] for a mode it has not built yet (a plugin whose channel was
 * never opened), so what the mode can do also comes from its card: the same check [AppViewModel.startLogin] makes.
 */
internal fun loginMethodsFor(mode: Mode, info: ModeInfo, status: AuthModeStatus?): List<LoginMethod> = buildList {
    if (status?.canQr == true || modeSupportsQrLogin(mode, info)) add(LoginMethod.QR)
    if (WebLoginSite.forMode(mode) != null) add(LoginMethod.WEB)
    if (status?.canImport == true || pluginSupportsCookieImport(mode, info)) add(LoginMethod.COOKIE)
    add(LoginMethod.COMPANION)
}

/** What pasted text is: an exported JSON cookie array, a `Cookie:` header, or nothing usable. */
internal sealed interface CookiePaste {
    data class Json(val cookies: List<WebAuthCookie>) : CookiePaste
    data class Header(val text: String) : CookiePaste
    data object Invalid : CookiePaste
}

internal fun parseCookiePaste(raw: String): CookiePaste {
    val text = raw.trim()
    if (text.startsWith("[")) {
        val array = runCatching { CoreJson.parseToJsonElement(text) as? JsonArray }.getOrNull() ?: return CookiePaste.Invalid
        val cookies = array.mapNotNull { el ->
            val o = el as? JsonObject ?: return@mapNotNull null
            fun str(k: String) = o[k]?.let { runCatching { it.jsonPrimitive.contentOrNull }.getOrNull() }
            fun bool(k: String) = o[k]?.let { runCatching { it.jsonPrimitive.booleanOrNull }.getOrNull() }
            val name = str("name").orEmpty()
            val value = str("value").orEmpty()
            if (name.isEmpty() || value.isEmpty()) return@mapNotNull null
            val expires = (o["expires"] ?: o["expirationDate"])?.let { runCatching { it.jsonPrimitive.doubleOrNull }.getOrNull() }?.toLong()
            WebAuthCookie(name, value, domain = str("domain"), path = str("path"), expires = expires, secure = bool("secure"), httpOnly = bool("httpOnly"))
        }
        return if (cookies.isEmpty()) CookiePaste.Invalid else CookiePaste.Json(cookies)
    }
    val header = text.removePrefix("Cookie:").removePrefix("cookie:").trim()
    return if (header.contains('=')) CookiePaste.Header(header) else CookiePaste.Invalid
}

/**
 * One platform's account sheet (replaces the TV account modal on touch): the signed-in account
 * with 退出登录, then every [LoginMethod] it supports; 粘贴 Cookie opens in place.
 */
@Composable
internal fun PhoneAccountSheet(vm: AppViewModel) {
    val mode = vm.accountMode
    PhoneBottomSheet(onDismiss = vm::closeModal) {
        val sheet = this
        Column(Modifier.verticalScroll(rememberScrollState())) {
            LoginMethodsContent(vm, mode, close = { then -> sheet.dismiss { vm.closeModal(); then() } })
        }
    }
}

/** The phone helper modal on touch: a platform without in-app login gets its methods, then the LAN helper. */
@Composable
internal fun PhoneRemoteSheet(vm: AppViewModel) {
    val loginMode = vm.phoneRemoteLoginMode
    PhoneBottomSheet(onDismiss = vm::closeModal) {
        val sheet = this
        Column(Modifier.verticalScroll(rememberScrollState())) {
            if (loginMode != null) {
                LoginMethodsContent(vm, loginMode, close = { then -> sheet.dismiss { vm.closeModal(); then() } })
                PhoneText("或用手机助手导入", Modifier.padding(horizontal = 20.dp, vertical = 8.dp), style = PhoneTypography.label, color = MyDouyinColors.current.textSecondary)
            } else {
                PhoneText("手机扫码助手", Modifier.padding(horizontal = 20.dp, vertical = 8.dp), style = PhoneTypography.sheetTitle)
            }
            Column(Modifier.padding(horizontal = 20.dp).navigationBarsPadding().padding(bottom = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                PhoneRemoteContent(vm.remoteWebUrl, loginMode?.let { vm.modeInfo(it).label }) { vm.showToast(it) }
                if (vm.remoteWebUrl.isNotEmpty()) PhoneSecondaryButton("重新获取地址", vm::refreshRemoteUrl)
            }
        }
    }
}

@Composable
private fun LoginMethodsContent(vm: AppViewModel, mode: Mode, close: (then: () -> Unit) -> Unit) {
    val tokens = MyDouyinColors.current
    val info = vm.modeInfo(mode)
    val status = vm.auth.modes[mode.id]
    val signedIn = vm.isSignedIn(mode)
    val accent = modeAccentFor(mode, info, tokens.isDark)
    var pasting by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().imePadding().navigationBarsPadding().padding(horizontal = 20.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            ModeIcon(mode, info, vm.client?.endpoint?.apiBaseUrl, Modifier.size(36.dp))
            Column(Modifier.weight(1f)) {
                PhoneText(info.label, style = PhoneTypography.sheetTitle, maxLines = 1)
                PhoneText(
                    if (signedIn) vm.accountName(mode).ifBlank { "已登录" } else "未登录",
                    style = PhoneTypography.meta,
                    color = if (signedIn) tokens.positive else tokens.textSecondary,
                    maxLines = 1,
                )
            }
            if (signedIn) {
                PhoneSecondaryButton("退出登录", { close { vm.logout(mode) } }, height = 34.dp, contentColor = tokens.danger)
            }
        }
        val multi = status?.multiAccount == true
        if (pasting) {
            CookieImportContent(vm, mode, accent, onBack = { pasting = false }, onDone = { close {} })
        } else {
            if (vm.savedAccounts.isNotEmpty()) {
                PhoneText("已保存账号", style = PhoneTypography.label, color = tokens.textSecondary)
                PhoneSectionGroup {
                    vm.savedAccounts.forEachIndexed { idx, acct ->
                        val title = buildString {
                            if (acct.active) append("✓ ")
                            append(acct.name.ifBlank { acct.id })
                            if (acct.handle.isNotBlank()) append(" · ${acct.handle}")
                        }
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .clickable(role = Role.Button) {
                                    if (!acct.active) vm.switchAccount(mode, acct)
                                }
                                .padding(horizontal = 14.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            PhoneText(
                                title,
                                Modifier.weight(1f),
                                style = PhoneTypography.body.copy(fontWeight = if (acct.active) FontWeight.SemiBold else FontWeight.Normal),
                                color = if (acct.active) accent else tokens.textPrimary,
                                maxLines = 1,
                            )
                            PhoneSecondaryButton(
                                "移除",
                                { vm.removeAccount(mode, acct) },
                                height = 30.dp,
                                contentColor = tokens.danger,
                            )
                        }
                        if (idx < vm.savedAccounts.lastIndex) PhoneHairlineDivider(Modifier.padding(start = 14.dp))
                    }
                }
            }
            if (multi || vm.savedAccounts.isNotEmpty()) {
                PhoneSecondaryButton(
                    "+ 添加账号",
                    { close { vm.addAccount(mode, preferWeb = mode == Mode.DOUYIN) } },
                    Modifier.fillMaxWidth(),
                    height = 38.dp,
                )
            }
            PhoneText(if (signedIn) "重新登录" else "选择登录方式", style = PhoneTypography.label, color = tokens.textSecondary)
            PhoneSectionGroup {
                val methods = loginMethodsFor(mode, info, status)
                methods.forEachIndexed { i, method ->
                    Row(
                        Modifier.fillMaxWidth().clickable(role = Role.Button) {
                            when (method) {
                                LoginMethod.QR -> close { vm.startLogin(mode) }
                                LoginMethod.WEB -> close { vm.startLogin(mode, preferWeb = true) }
                                LoginMethod.COOKIE -> pasting = true
                                LoginMethod.COMPANION -> close { vm.showPage(Page.COMPANION) }
                            }
                        }.padding(horizontal = 14.dp, vertical = 13.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        PhoneIcon(
                            when (method) {
                                LoginMethod.QR -> PhoneIcons.Grid
                                LoginMethod.WEB -> PhoneIcons.Globe
                                LoginMethod.COOKIE -> PhoneIcons.Lock
                                LoginMethod.COMPANION -> PhoneIcons.Tv
                            },
                            null, Modifier.size(18.dp), tint = accent,
                        )
                        Column(Modifier.weight(1f)) {
                            PhoneText(method.label, style = PhoneTypography.label, maxLines = 1)
                            PhoneText(method.hint, style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
                        }
                        PhoneIcon(PhoneIcons.ChevronRight, null, Modifier.size(14.dp), tint = tokens.textTertiary)
                    }
                    if (i < methods.lastIndex) PhoneHairlineDivider(Modifier.padding(start = 44.dp))
                }
            }
        }
    }
}

/** Paste a raw `Cookie:` header (`importAuthText`) or an exported JSON cookie array (`importAuth`). */
@Composable
private fun CookieImportContent(vm: AppViewModel, mode: Mode, accent: androidx.compose.ui.graphics.Color, onBack: () -> Unit, onDone: () -> Unit) {
    val tokens = MyDouyinColors.current
    val scope = rememberCoroutineScope()
    var text by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf("") }
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        PhoneText("粘贴 ${vm.modeInfo(mode).label} 的 Cookie", style = PhoneTypography.label)
        PhoneText("在电脑浏览器登录后，复制请求头里的 Cookie，或用扩展导出的 JSON 数组。", style = PhoneTypography.meta, color = tokens.textTertiary)
        SheetField(text, { text = it; error = "" }, "Cookie: name=value; …  或  [{\"name\": …}]", singleLine = false)
        if (error.isNotEmpty()) PhoneText(error, style = PhoneTypography.caption, color = tokens.danger)
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            PhoneSecondaryButton("返回", onBack, Modifier.weight(1f))
            PhonePrimaryButton(
                if (busy) "导入中…" else "导入登录",
                onClick = {
                    if (busy) return@PhonePrimaryButton
                    val c = vm.client ?: return@PhonePrimaryButton
                    val paste = parseCookiePaste(text)
                    if (paste == CookiePaste.Invalid) {
                        error = "没有识别出 Cookie，请粘贴 name=value 形式的请求头或 JSON 数组"
                        return@PhonePrimaryButton
                    }
                    busy = true
                    scope.launch {
                        val result = runCatching {
                            when (paste) {
                                is CookiePaste.Json -> c.importAuth(mode, paste.cookies)
                                is CookiePaste.Header -> c.importAuthText(mode, paste.text)
                                CookiePaste.Invalid -> error("unreachable")
                            }
                        }
                        busy = false
                        result.onSuccess {
                            if (it.signedIn) {
                                // The core announces the login (auth.updated); the view model refreshes from that.
                                onDone()
                            } else {
                                error = "Cookie 未生效：请确认已登录并复制完整的 Cookie"
                            }
                        }.onFailure {
                            if (it is CancellationException) throw it
                            error = "导入失败：${it.message.orEmpty()}"
                        }
                    }
                },
                modifier = Modifier.weight(1f),
                accent = accent,
            )
        }
    }
}

/**
 * QR / device-code login on touch (replaces the TV login modal): the code, its device code with
 * 复制 and 打开浏览器, Douyin's 「打开抖音 App」 deep link, and the other methods underneath.
 */
@Composable
internal fun PhoneLoginSheet(vm: AppViewModel) {
    val login = vm.login ?: return
    val tokens = MyDouyinColors.current
    val context = LocalContext.current
    val browser = LocalUriHandler.current
    val scope = rememberCoroutineScope()
    val info = vm.modeInfo(login.mode)
    val accent = modeAccentFor(login.mode, info, tokens.isDark)
    var pasting by remember { mutableStateOf(false) }
    PhoneBottomSheet(onDismiss = vm::closeLogin) {
        val sheet = this
        Column(
            Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).imePadding().navigationBarsPadding().padding(horizontal = 20.dp, vertical = 8.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            PhoneText("登录 ${info.label}", style = PhoneTypography.sheetTitle)
            if (pasting) {
                CookieImportContent(vm, login.mode, accent, onBack = { pasting = false }, onDone = { sheet.dismiss(vm::closeLogin) })
                return@Column
            }
            when (val s = login.start) {
                Load.Loading -> PhoneText("正在获取二维码…", style = PhoneTypography.caption, color = tokens.textSecondary)
                is Load.Failed -> PhoneText(s.error.message, style = PhoneTypography.caption, color = tokens.danger)
                is Load.Ready -> {
                    val q = s.value
                    val code = q.qrUrl.ifEmpty { q.verificationUrl }
                    if (code.isNotEmpty() && !login.retry) {
                        Box(Modifier.background(androidx.compose.ui.graphics.Color.White, androidx.compose.foundation.shape.RoundedCornerShape(16.dp)).padding(10.dp)) {
                            QrCode(code, 200.dp)
                        }
                    }
                    if (q.userCode.isNotEmpty()) {
                        PhoneText("设备码", style = PhoneTypography.meta, color = tokens.textSecondary)
                        PhoneText(q.userCode, style = PhoneTypography.pageTitle.copy(fontSize = 32.sp, fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Bold), color = accent)
                        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                            PhoneSecondaryButton("复制设备码", {
                                val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                                clipboard.setPrimaryClip(ClipData.newPlainText("设备码", q.userCode))
                                vm.showToast("已复制设备码")
                            })
                            if (q.verificationUrl.isNotEmpty()) {
                                PhonePrimaryButton("打开浏览器", {
                                    runCatching { browser.openUri(q.verificationUrl) }.onFailure { vm.showToast("无法打开浏览器", ToastLevel.WARN) }
                                }, accent = accent, height = 38.dp)
                            }
                        }
                    }
                    if (login.mode == Mode.DOUYIN && code.isNotEmpty() && !login.retry) {
                        PhonePrimaryButton("打开抖音 App 确认登录", {
                            scope.launch {
                                val uri = withContext(Dispatchers.Default) { douyinLoginUri(code) }
                                if (uri == null) {
                                    vm.showToast("无法识别二维码，请使用网页登录或另一台设备扫码", ToastLevel.WARN)
                                } else {
                                    openDouyinApp(context, uri) { vm.showToast(DOUYIN_APP_UNAVAILABLE, ToastLevel.WARN) }
                                }
                            }
                        }, accent = accent, modifier = Modifier.fillMaxWidth())
                    }
                    PhoneText(
                        if (login.mode == Mode.DOUYIN) "也可用另一台设备打开抖音扫码" else q.hint.ifEmpty { "打开对应 App 扫一扫" },
                        style = PhoneTypography.caption,
                    )
                }
            }
            PhoneText(
                login.message.ifEmpty { "等待扫码…" },
                style = PhoneTypography.meta,
                color = if (login.retry) tokens.danger else tokens.textSecondary,
            )
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (login.retry || login.start is Load.Failed) PhonePrimaryButton("刷新二维码", { vm.startLogin(login.mode) }, accent = accent, height = 36.dp)
                if (WebLoginSite.forMode(login.mode) != null) PhoneSecondaryButton("网页登录", { vm.startLogin(login.mode, preferWeb = true) })
                if (LoginMethod.COOKIE in loginMethodsFor(login.mode, info, vm.auth.modes[login.mode.id])) PhoneSecondaryButton("粘贴 Cookie", { pasting = true })
                PhoneSecondaryButton("桌面伴侣同步", { sheet.dismiss { vm.closeLogin(); vm.showPage(Page.COMPANION) } })
            }
        }
    }
}

private const val OFF_SITE = "这里打不开 Google、Facebook、Apple 等第三方账号登录，请改用手机号、邮箱、用户名或扫码登录。"

/**
 * Full-screen web login on touch (replaces the TV dialog): a progress bar, and the session cookie
 * picked up as soon as it appears so the login imports itself; 「已完成登录」 stays as a fallback.
 */
@SuppressLint("SetJavaScriptEnabled")
@Composable
internal fun PhoneWebLoginSheet(vm: AppViewModel) {
    val login = vm.webLogin ?: return
    val site = login.site
    val tokens = MyDouyinColors.current
    val verifying = login.searchQuery != null
    key(site, login.startUrl) {
        var pageError by remember { mutableStateOf("") }
        var imported by remember { mutableStateOf(false) }
        var retainLogin by remember { mutableStateOf<(() -> Boolean)?>(null) }
        var currentUrl by remember { mutableStateOf(login.startUrl) }
        var progress by remember { mutableFloatStateOf(0f) }
        fun cookieHeader(): String = buildSet {
            addAll(collectCookiesForUrl(site.cookieUrl))
            if (site.allowsNavigation(currentUrl)) addAll(collectCookiesForUrl(currentUrl))
        }.joinToString("; ")
        // Automatic detection: once the site's session cookie differs from what was there when the
        // sheet opened, import it (one attempt per distinct session). A user already signed in who
        // opens Douyin's search verification keeps the same session, so the sheet waits for「已完成验证」(#970).
        LaunchedEffect(Unit) {
            var tried = site.sessionKey(cookieHeader())
            while (isActive) {
                delay(1500)
                val header = cookieHeader()
                val session = site.sessionKey(header) ?: continue
                val current = vm.webLogin ?: break
                if (session != tried && !current.importing) {
                    tried = session
                    vm.finishWebLogin(header) { imported = true }
                }
            }
        }
        PhoneBottomSheet(onDismiss = vm::closeWebLogin, detent = 0.96f) {
            val sheet = this
            Column(Modifier.fillMaxSize().navigationBarsPadding()) {
                Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        PhoneText("登录 ${vm.modeInfo(site.mode).label}", style = PhoneTypography.sheetTitle, maxLines = 1)
                        PhoneText(
                            when {
                                login.importing -> "正在导入登录状态…"
                                verifying -> "完成页面里的验证后，点「已完成验证」"
                                else -> "登录后会自动识别，无需手动操作"
                            },
                            style = PhoneTypography.meta,
                            color = tokens.textSecondary,
                            maxLines = 1,
                        )
                    }
                    if (site == WebLoginSite.DOUYIN && login.searchQuery == null && !login.importing) {
                        PhoneSecondaryButton("扫码 / App 登录", { vm.startLogin(site.mode) }, height = 32.dp)
                    }
                }
                Box(Modifier.fillMaxWidth().height(2.dp).background(tokens.hairline)) {
                    if (progress in 0.01f..0.99f) Box(Modifier.fillMaxHeight().fillMaxWidth(progress).background(modeAccentFor(site.mode, null, tokens.isDark)))
                }
                AndroidView<View>(
                    factory = { context ->
                        val view = try {
                            if (site == WebLoginSite.DOUYIN) {
                                WebView(MutableContextWrapper(context)).also { retainLogin = vm.prepareDouyinLogin(it) }
                            } else WebView(context)
                        } catch (_: RuntimeException) {
                            pageError = "此设备没有可用的 WebView。"
                            null
                        }
                        view?.apply {
                            layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
                            configureReverseWebView(this)
                            settings.userAgentString = site.desktopUserAgent(settings.userAgentString)
                            settings.setSupportZoom(true)
                            settings.builtInZoomControls = true
                            settings.displayZoomControls = false
                            settings.allowFileAccess = false
                            settings.allowContentAccess = false
                            settings.mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
                            webChromeClient = object : WebChromeClient() {
                                override fun onProgressChanged(view: WebView, newProgress: Int) {
                                    progress = newProgress / 100f
                                }
                            }
                            webViewClient = object : WebViewClient() {
                                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean =
                                    request.isForMainFrame && handle(request.url)

                                @Suppress("OVERRIDE_DEPRECATION")
                                override fun shouldOverrideUrlLoading(view: WebView, url: String): Boolean = handle(Uri.parse(url))

                                private fun handle(uri: Uri): Boolean {
                                    if (site.allowsNavigation(uri.toString())) return false
                                    if (site == WebLoginSite.DOUYIN && openDouyinApp(context, uri) { pageError = DOUYIN_APP_UNAVAILABLE }) return true
                                    pageError = OFF_SITE
                                    return true
                                }

                                override fun onPageStarted(view: WebView, url: String, favicon: Bitmap?) {
                                    if (!site.allowsNavigation(url)) {
                                        view.stopLoading()
                                        pageError = OFF_SITE
                                    } else {
                                        currentUrl = url
                                        pageError = ""
                                    }
                                }

                                override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                                    if (request.isForMainFrame) pageError = "登录页打不开，请关闭后重试。"
                                }
                            }
                            loadUrl(login.startUrl)
                        } ?: View(context)
                    },
                    modifier = Modifier.fillMaxWidth().weight(1f),
                    onRelease = { view ->
                        if (view is WebView && !(imported && retainLogin?.invoke() == true)) {
                            view.stopLoading()
                            view.webViewClient = WebViewClient()
                            view.destroy()
                        }
                    },
                )
                val message = login.error.ifEmpty { pageError }
                if (message.isNotEmpty()) {
                    PhoneText(message, Modifier.padding(horizontal = 16.dp, vertical = 6.dp), style = PhoneTypography.caption, color = tokens.danger)
                }
                Row(Modifier.fillMaxWidth().padding(16.dp), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    PhoneSecondaryButton("关闭", { sheet.dismiss() }, Modifier.weight(1f))
                    PhonePrimaryButton(
                        when {
                            login.importing -> "导入中…"
                            verifying -> "已完成验证"
                            else -> "已完成登录"
                        },
                        { vm.finishWebLogin(cookieHeader()) { imported = true } },
                        Modifier.weight(1f),
                        accent = modeAccentFor(site.mode, null, tokens.isDark),
                    )
                }
            }
        }
    }
}
