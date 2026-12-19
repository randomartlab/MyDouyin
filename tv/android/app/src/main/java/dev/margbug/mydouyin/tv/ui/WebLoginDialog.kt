package dev.margbug.mydouyin.tv.ui

import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.content.MutableContextWrapper
import android.graphics.Bitmap
import android.net.Uri
import android.os.Build
import android.view.View
import android.view.ViewGroup
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.WebLoginSite
import dev.margbug.mydouyin.tv.core.collectCookiesForUrl
import dev.margbug.mydouyin.tv.core.configureReverseWebView
import dev.margbug.mydouyin.tv.ui.phone.PhoneWebLoginSheet
import dev.margbug.mydouyin.tv.ui.theme.TvColors

/**
 * Shown when the page leaves the site. Google/Facebook/Apple/LINE sign-in opens a popup that answers through
 * `window.opener`, which a single in-app WebView cannot host (and Google and Facebook refuse WebViews), so the
 * popup stays blocked and the user is pointed at the entries that work in place (#249).
 */
private const val OFF_SITE_LOGIN = "这里打不开 Google、Facebook、Apple 等第三方账号登录，请改用手机号、邮箱、用户名或扫码登录。"

internal const val DOUYIN_APP_UNAVAILABLE = "未检测到抖音 App，请使用网页登录或另一台设备扫码"

internal fun openDouyinApp(context: Context, uri: Uri, onUnavailable: () -> Unit): Boolean {
    val app = when (uri.scheme?.lowercase()) {
        "snssdk1128", "aweme" -> "com.ss.android.ugc.aweme"
        "snssdk2329" -> "com.ss.android.ugc.aweme.lite"
        else -> return false
    }
    // Keep the authorization URL away from unrelated apps claiming the same scheme.
    val intent = Intent(Intent.ACTION_VIEW, uri).setPackage(app).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    runCatching { context.startActivity(intent) }.onFailure { onUnavailable() }
    return true
}

@SuppressLint("SetJavaScriptEnabled")
@Composable
fun WebLoginDialog(vm: AppViewModel) {
    if (!LocalIsTv.current) return PhoneWebLoginSheet(vm)
    val login = vm.webLogin ?: return
    val site = login.site
    key(site, login.startUrl) {
        var pageError by remember { mutableStateOf("") }
        var imported by remember { mutableStateOf(false) }
        var retainLogin by remember { mutableStateOf<(() -> Boolean)?>(null) }
        var currentUrl by remember { mutableStateOf(login.startUrl) }
        Dialog(onDismissRequest = vm::closeWebLogin, properties = DialogProperties(usePlatformDefaultWidth = false)) {
            Column(
                Modifier.widthIn(max = 1000.dp).fillMaxWidth(0.95f).fillMaxHeight(0.94f)
                    .background(TvColors.surface, RoundedCornerShape(20.dp)).padding(16.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text("登录 ${vm.modeInfo(site.mode).label}", Modifier.weight(1f), style = MaterialTheme.typography.titleLarge, color = TvColors.text)
                    if (!LocalIsTv.current && site == WebLoginSite.DOUYIN && login.searchQuery == null && !login.importing) {
                        PillButton("扫码 / App 登录", { vm.startLogin(site.mode) })
                    }
                }
                Text(
                    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.M) {
                        // Android 5.1's system WebView is too old for some login pages (#144).
                        "这台电视的系统较老，网页可能打不开；打不开时请改用扫码或「桌面伴侣」登录。"
                    } else {
                        "请在网页中登录并完成验证，然后点「完成登录」。"
                    },
                    style = MaterialTheme.typography.bodyMedium,
                    color = TvColors.textDim,
                )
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
                            // AndroidView's default WRAP_CONTENT height makes WebView lay pages out at a 0px
                            // viewport height (100vh = 0), which pushed Douyin's centered login panel off the top.
                            layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
                            configureReverseWebView(this)
                            settings.userAgentString = site.desktopUserAgent(settings.userAgentString)
                            settings.setSupportZoom(true)
                            settings.builtInZoomControls = true
                            settings.displayZoomControls = false
                            settings.allowFileAccess = false
                            settings.allowContentAccess = false
                            settings.mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
                            webChromeClient = WebChromeClient()
                            webViewClient = object : WebViewClient() {
                                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                                    return request.isForMainFrame && handleNavigation(request.url)
                                }

                                @Suppress("OVERRIDE_DEPRECATION")
                                override fun shouldOverrideUrlLoading(view: WebView, url: String): Boolean = handleNavigation(Uri.parse(url))

                                private fun handleNavigation(uri: Uri): Boolean {
                                    if (site.allowsNavigation(uri.toString())) return false
                                    if (site == WebLoginSite.DOUYIN && openDouyinApp(context, uri) { pageError = DOUYIN_APP_UNAVAILABLE }) return true
                                    pageError = OFF_SITE_LOGIN
                                    return true
                                }

                                override fun onPageStarted(view: WebView, url: String, favicon: Bitmap?) {
                                    if (!site.allowsNavigation(url)) {
                                        view.stopLoading()
                                        pageError = OFF_SITE_LOGIN
                                    } else {
                                        currentUrl = url
                                        pageError = ""
                                    }
                                }

                                override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                                    if (request.isForMainFrame) pageError = "登录页打不开，请关闭后重试。"
                                }

                                @Suppress("OVERRIDE_DEPRECATION")
                                override fun onReceivedError(view: WebView, code: Int, description: String?, failingUrl: String?) {
                                    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.M) {
                                        pageError = "登录页打不开，请关闭后重试。"
                                    }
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
                    update = {},
                )
                val message = login.error.ifEmpty { pageError }
                if (message.isNotEmpty()) Text(message, style = MaterialTheme.typography.bodyMedium, color = TvColors.danger)
                Row(
                    Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (login.importing) {
                        Text("正在导入登录状态…", style = MaterialTheme.typography.bodyMedium, color = TvColors.textDim)
                    } else {
                        PillButton("关闭", vm::closeWebLogin)
                        PillButton("完成登录", {
                            val merged = buildSet {
                                addAll(collectCookiesForUrl(site.cookieUrl))
                                if (site.allowsNavigation(currentUrl)) addAll(collectCookiesForUrl(currentUrl))
                            }
                            vm.finishWebLogin(merged.joinToString("; ")) { imported = true }
                        }, selected = true)
                    }
                }
            }
        }
    }
}
