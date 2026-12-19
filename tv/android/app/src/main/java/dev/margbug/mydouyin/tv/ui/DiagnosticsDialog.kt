package dev.margbug.mydouyin.tv.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.focusable
import androidx.compose.foundation.gestures.animateScrollBy
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.BuildConfig
import dev.margbug.mydouyin.tv.core.DiagnosticsSnapshot
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.ui.phone.PhoneDiagnosticsSheet
import dev.margbug.mydouyin.tv.ui.theme.TvColors
import dev.margbug.mydouyin.tv.ui.theme.TvDims
import java.net.URLEncoder
import kotlinx.coroutines.launch
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

private const val FEEDBACK_ISSUE_BASE_URL = "https://github.com/margbug01/MyDouyin/issues/new"
private const val FEEDBACK_DIAG_MAX_ENCODED = 3200
private const val FEEDBACK_DIAG_TRIM_NOTICE = "\n…（日志较长已精简，完整诊断信息已复制到剪贴板，可直接粘贴替换）…\n"

internal fun diagnosticsRemoteUrl(remoteWebUrl: String): String {
    if (remoteWebUrl.isBlank() || !phoneCanReach(remoteWebUrl)) return ""
    val parsed = remoteWebUrl.toHttpUrlOrNull() ?: return ""
    val key = parsed.queryParameter("k") ?: return ""
    return parsed.newBuilder()
        .encodedPath("/remote/diagnostics")
        .query(null)
        .addQueryParameter("k", key)
        .build()
        .toString()
}

internal fun androidBugVersion(versionName: String): String =
    Regex("""\b(\d+\.\d+\.\d+)\b""").find(versionName)?.groupValues?.get(1).orEmpty()

internal fun androidBugPlatformLabel(isTv: Boolean): String =
    if (isTv) "Android TV" else "Android（手机 / 平板）"

internal fun androidBugModeLabel(mode: Mode): String = when (mode) {
    Mode.DOUYIN -> "抖音（MyDouyin）"
    Mode.HONGGUO -> "红果短剧（MyHongguo）"
    Mode.TIKTOK -> "TikTok（MyTikTok）"
    Mode.BILI -> "哔哩哔哩（MyBili）"
    Mode.YOUTUBE -> "YouTube（MyYouTube）"
    Mode.RENREN -> "人人视频（MyRenren）"
    Mode.TVBOX -> "影视（MyTV / TVBox）"
    Mode.FANQIE -> "番茄小说（MyFanqie）"
    Mode.LIVE -> "聚合直播（MyLive）"
    Mode.XIMALAYA -> "喜马拉雅（MyXimalaya）"
    else -> "插件市场 / 扩展插件"
}

internal fun androidBugOsDetail(): String =
    "${Build.MANUFACTURER} ${Build.MODEL}，Android ${Build.VERSION.RELEASE}".trim()

private fun urlEncode(value: String): String = URLEncoder.encode(value, "UTF-8")

internal fun trimAndroidDiagnosticsForUrl(report: String, maxEncoded: Int = FEEDBACK_DIAG_MAX_ENCODED): String {
    if (urlEncode(report).length <= maxEncoded) return report
    val budget = maxEncoded - urlEncode(FEEDBACK_DIAG_TRIM_NOTICE).length
    if (budget <= 0) return ""
    val lines = report.lines()
    val head = mutableListOf<String>()
    var headUsed = 0
    val headBudget = (budget * 2) / 5
    for (line in lines) {
        val cost = urlEncode(line).length + 3
        if (head.isNotEmpty() && headUsed + cost > headBudget) break
        head += line
        headUsed += cost
    }
    val tailBudget = budget - headUsed
    val tail = mutableListOf<String>()
    var tailUsed = 0
    for (i in lines.lastIndex downTo head.size) {
        val line = lines[i]
        val cost = urlEncode(line).length + 3
        if (tailUsed + cost > tailBudget) break
        tail += line
        tailUsed += cost
    }
    tail.reverse()
    return head.joinToString("\n") + FEEDBACK_DIAG_TRIM_NOTICE + tail.joinToString("\n")
}

internal fun buildAndroidFeedbackIssueUrl(
    versionName: String,
    isTv: Boolean,
    osDetail: String,
    mode: Mode,
    report: String,
): String {
    val params = linkedMapOf("template" to "bug.yml")
    androidBugVersion(versionName).takeIf { it.isNotEmpty() }?.let { params["version"] = it }
    params["platform"] = androidBugPlatformLabel(isTv)
    osDetail.trim().takeIf { it.isNotEmpty() }?.let { params["os-detail"] = it }
    params["mode"] = androidBugModeLabel(mode)
    trimAndroidDiagnosticsForUrl(report).trim().takeIf { it.isNotEmpty() }?.let { params["diagnostics"] = it }
    return FEEDBACK_ISSUE_BASE_URL + "?" + params.entries.joinToString("&") { (k, v) ->
        "${urlEncode(k)}=${urlEncode(v)}"
    }
}

private fun copyDiagnosticsToClipboard(context: Context, text: String): Boolean = runCatching {
    val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
    clipboard.setPrimaryClip(ClipData.newPlainText("诊断信息", text))
}.isSuccess

/** Copies the report and opens a prefilled GitHub bug issue (touch only: a TV has no browser to hand it to). */
private fun openFeedbackIssue(context: Context, mode: Mode, report: String) {
    copyDiagnosticsToClipboard(context, report)
    val issueUrl = buildAndroidFeedbackIssueUrl(
        versionName = BuildConfig.VERSION_NAME,
        isTv = false,
        osDetail = androidBugOsDetail(),
        mode = mode,
        report = report,
    )
    val opened = runCatching {
        context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(issueUrl)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }.isSuccess
    Toast.makeText(
        context,
        if (opened) "已打开问题反馈页，完整诊断信息也已复制" else "已复制诊断信息，但未找到可用浏览器",
        Toast.LENGTH_SHORT,
    ).show()
}

@Composable
internal fun DiagnosticsDialog(vm: AppViewModel) {
    if (!vm.diagnosticsOpen) return
    val context = LocalContext.current
    val isTv = LocalIsTv.current
    val diagnostics = vm.playback.diagnostics
    var revision by remember { mutableIntStateOf(0) }
    var report by remember(revision) { mutableStateOf(diagnostics.report(context)) }
    val diagQrUrl = remember(vm.remoteWebUrl) { diagnosticsRemoteUrl(vm.remoteWebUrl) }

    LaunchedEffect(revision) {
        val full = report + diagnostics.nativeSummary(context)
        report = full
        vm.publishDiagnosticsSnapshot(
            DiagnosticsSnapshot(
                report = full,
                version = androidBugVersion(BuildConfig.VERSION_NAME),
                platform = androidBugPlatformLabel(isTv),
                osDetail = androidBugOsDetail(),
                mode = androidBugModeLabel(vm.mode),
            )
        )
    }

    if (!isTv) {
        return PhoneDiagnosticsSheet(
            report = report,
            summary = listOf(
                "版本" to BuildConfig.VERSION_NAME,
                "设备" to androidBugOsDetail(),
                "模式" to androidBugModeLabel(vm.mode),
            ),
            onCopy = {
                val copied = copyDiagnosticsToClipboard(context, report)
                Toast.makeText(context, if (copied) "已复制诊断信息" else "无法访问剪贴板", Toast.LENGTH_SHORT).show()
            },
            onFeedback = { openFeedbackIssue(context, vm.mode, report) },
            onRefresh = {
                revision++
                vm.refreshRemoteUrl()
            },
            onDismiss = vm::closeDiagnostics,
        )
    }
    Dialog(onDismissRequest = vm::closeDiagnostics, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        val focus = remember { FocusRequester() }
        val scroll = rememberScrollState()
        val scope = rememberCoroutineScope()
        var focused by remember { mutableStateOf(false) }
        val shape = RoundedCornerShape(10.dp)
        Column(
            Modifier.fillMaxWidth(if (isTv) .86f else .94f).fillMaxHeight(.86f)
                .background(TvColors.surface, RoundedCornerShape(18.dp)).padding(if (isTv) 24.dp else 14.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text("诊断信息", style = MaterialTheme.typography.titleLarge, color = TvColors.text)
            val reportBoxModifier = Modifier
                .background(TvColors.ground, shape)
                .border(TvDims.focusBorder, if (focused) TvColors.focusRing else Color.Transparent, shape)
                .onFocusChanged { focused = it.isFocused }
                .onPreviewKeyEvent { event ->
                    if (event.type != KeyEventType.KeyDown) return@onPreviewKeyEvent false
                    val step = scroll.viewportSize * .8f
                    val delta = when {
                        event.key == Key.DirectionDown && scroll.canScrollForward -> step
                        event.key == Key.DirectionUp && scroll.canScrollBackward -> -step
                        else -> return@onPreviewKeyEvent false
                    }
                    scope.launch { scroll.animateScrollBy(delta) }
                    true
                }
                .focusable().verticalScroll(scroll).padding(12.dp)

            if (isTv) {
                Row(
                    Modifier.fillMaxWidth().weight(1f),
                    horizontalArrangement = Arrangement.spacedBy(16.dp),
                ) {
                    Text(
                        report,
                        color = TvColors.text,
                        style = MaterialTheme.typography.bodyMedium,
                        modifier = Modifier.weight(1f).fillMaxHeight().then(reportBoxModifier),
                    )
                    Column(
                        Modifier.width(220.dp).fillMaxHeight()
                            .background(TvColors.ground, shape).padding(14.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterVertically),
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Text("手机扫码导出", style = MaterialTheme.typography.titleMedium, color = TvColors.text)
                        if (diagQrUrl.isNotEmpty()) {
                            QrCode(diagQrUrl, 168.dp)
                            Text(
                                "同一 Wi-Fi 用手机扫码，可一键复制完整日志或直达 GitHub 提 Issue",
                                style = MaterialTheme.typography.labelSmall,
                                color = TvColors.textDim,
                            )
                            Text(
                                diagQrUrl,
                                style = MaterialTheme.typography.labelSmall,
                                color = TvColors.textFaint,
                                maxLines = 2,
                            )
                        } else {
                            Text(
                                "暂未获取到局域网地址，确认电视联网后点「刷新」即可生成扫码导出二维码。",
                                style = MaterialTheme.typography.bodySmall,
                                color = TvColors.textDim,
                            )
                        }
                    }
                }
            } else {
                Text(
                    report,
                    color = TvColors.text,
                    style = MaterialTheme.typography.bodyMedium,
                    modifier = Modifier.fillMaxWidth().weight(1f).then(reportBoxModifier),
                )
            }

            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                PillButton("复制诊断信息", {
                    val copied = copyDiagnosticsToClipboard(context, report)
                    Toast.makeText(context, if (copied) "已复制诊断信息" else "无法访问剪贴板", Toast.LENGTH_SHORT).show()
                }, Modifier.focusRequester(focus))
                PillButton("刷新", {
                    revision++
                    vm.refreshRemoteUrl()
                })
                PillButton("关闭", vm::closeDiagnostics)
            }
        }
        if (isTv) LaunchedEffect(Unit) { focus.requestFocus() }
    }
}
