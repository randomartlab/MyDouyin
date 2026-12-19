package dev.margbug.mydouyin.tv.ui.phone

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.os.Build
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.BuildConfig
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.Health
import dev.margbug.mydouyin.tv.core.TvUpdate
import dev.margbug.mydouyin.tv.image.CoverImages
import dev.margbug.mydouyin.tv.player.PlaybackController
import dev.margbug.mydouyin.tv.player.mobileDataQualityLabel
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.CoreUi
import dev.margbug.mydouyin.tv.ui.ModeGroup
import dev.margbug.mydouyin.tv.ui.Page
import dev.margbug.mydouyin.tv.ui.SettingsCategory
import dev.margbug.mydouyin.tv.ui.UpdateUi
import dev.margbug.mydouyin.tv.ui.appVersionLine
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneCard
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSectionGroup
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSegmentedControl
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSwipeBackContainer
import dev.margbug.mydouyin.tv.ui.designsystem.rememberPhoneHaptics
import dev.margbug.mydouyin.tv.ui.plainNotes
import dev.margbug.mydouyin.tv.ui.platformSettingsVisibility
import dev.margbug.mydouyin.tv.ui.release
import dev.margbug.mydouyin.tv.ui.sleepTimerSettingsSummary
import dev.margbug.mydouyin.tv.ui.theme.AppThemeMode
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import java.net.URI
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private fun formatMb(bytes: Long): String = "%.1f MB".format(bytes / 1048576.0)

/** The image cache size for its row: KB under a megabyte, else MB with one decimal. */
internal fun formatCacheSize(bytes: Long): String = when {
    bytes <= 0L -> "0 KB"
    bytes < 1024L * 1024L -> "${(bytes + 1023L) / 1024L} KB"
    else -> formatMb(bytes)
}

private fun danmakuSummary(s: dev.margbug.mydouyin.tv.core.TvSettings): String = when {
    s.danmakuEnabled && s.subtitlesEnabled -> if (s.subtitlesBilingual) "弹幕开 · 双语字幕" else "弹幕开 · 字幕开"
    s.danmakuEnabled -> "仅弹幕开启"
    s.subtitlesEnabled -> if (s.subtitlesBilingual) "仅双语字幕" else "仅字幕开启"
    else -> "已关闭"
}

private fun phoneUpdateLabel(u: UpdateUi): String = when (u) {
    UpdateUi.Idle -> "检查"
    UpdateUi.Checking -> "检查中…"
    is UpdateUi.Latest -> "已是最新（${u.version}）"
    is UpdateUi.Found -> "发现新版本 ${u.update.latest}"
    is UpdateUi.Downloading -> "下载中"
    is UpdateUi.Ready -> when {
        u.installing -> "准备安装中…"
        u.needsPermission -> "等待允许安装"
        else -> "已下载"
    }
    is UpdateUi.Failed -> if (u.update == null) "${u.message} · 重试" else "更新出错"
}

/**
 * The core bridge and image cache rows' state (iOS 设置 → 关于与诊断): the last `/api/v1/health`
 * answer, the cover cache's size, and the reset and clear actions in flight.
 */
private class SettingsMaintenance(private val context: Context) {
    var health by mutableStateOf<Health?>(null)
    var probed by mutableStateOf(false)
    var resetting by mutableStateOf(false)
    var cacheBytes by mutableStateOf<Long?>(null)
    var clearing by mutableStateOf(false)

    suspend fun probe(client: CoreClient?) {
        health = client?.let { c -> runCatching { c.health() }.getOrNull() }
        probed = true
    }

    suspend fun measureCache() {
        cacheBytes = withContext(Dispatchers.IO) { runCatching { CoverImages.diskCacheSizeBytes(context) }.getOrDefault(0L) }
    }

    suspend fun clearCache() {
        clearing = true
        withContext(Dispatchers.IO) { runCatching { CoverImages.clearCache(context) } }
        measureCache()
        clearing = false
    }

    val cacheLabel: String
        get() = when {
            clearing -> "清理中…"
            cacheBytes == null -> "计算中…"
            else -> formatCacheSize(cacheBytes ?: 0L)
        }
}

/** The core in one line: running with its loopback address and version, unresponsive, or why it is not up. */
private fun coreBridgeSummary(core: CoreUi, apiBaseUrl: String?, health: Health?, probed: Boolean): String = when (core) {
    CoreUi.Ready -> {
        val host = apiBaseUrl?.let { runCatching { URI(it) }.getOrNull() }?.let { "${it.host}:${it.port}" } ?: "本机"
        when {
            health == null && !probed -> "检测中… · $host"
            health?.ok == true -> "运行中 · $host" + health.version.takeIf { it.isNotEmpty() }?.let { " · v$it" }.orEmpty()
            else -> "无响应 · $host"
        }
    }
    CoreUi.Starting -> "启动中…"
    is CoreUi.Missing -> "未找到内核：${core.reason}"
    is CoreUi.Failed -> "启动失败：${core.message}"
    is CoreUi.Crashed -> "上次启动崩溃"
}

private fun copyToClipboard(context: Context, text: String): Boolean = runCatching {
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
    cm.setPrimaryClip(ClipData.newPlainText("MyDouyin 诊断信息", text))
}.isSuccess

private fun onOff(v: Boolean) = if (v) "开" else "关"

/** iOS 「复制诊断信息」: the settings, the core bridge and the companion in a few lines for an issue. */
private fun settingsDiagnosticsReport(vm: AppViewModel, coreSummary: String, health: Health?, cacheLabel: String): String {
    val s = vm.settings
    val all = ModeGroup.allModes(vm.modes)
    val visible = all.count { it !in vm.hiddenModes }
    val signedIn = vm.modes.filter { vm.isSignedIn(it.id) }.joinToString(", ") { it.id.id }.ifEmpty { "无" }
    val c = vm.companion
    val peer = when {
        c.paired -> "${c.peerName} (${c.host}:${c.port}, ${if (c.online) "在线" else "离线"}, ${c.lastSyncAt.ifEmpty { "未同步" }})"
        else -> "未配对"
    }
    return """
        [MyDouyin 诊断信息]
        版本: ${BuildConfig.VERSION_NAME}
        内核桥接: $coreSummary
        内核接口: ${vm.client?.endpoint?.apiBaseUrl ?: "无"} | 伴侣在线: ${if (health?.companionOnline == true) "是" else "否"}
        图片缓存: $cacheLabel
        运行环境: Android ${Build.VERSION.RELEASE} (API ${Build.VERSION.SDK_INT}) · ${Build.MANUFACTURER} ${Build.MODEL}
        外观主题: ${vm.themeMode.label} | 竖屏氛围光: ${onOff(!s.oledPureBlack)} | 屏幕方向: ${vm.touchOrientation.label}
        当前平台: ${vm.modeInfo().label} (${vm.mode.id}) | 默认启动: ${vm.modeInfo(s.defaultMode).label}
        平台可见: $visible/${all.size} | 新增默认隐藏: ${if (s.newModesDisabled) "是" else "否"}
        播放偏好: ${speedLabel(PlaybackController.normalizeDefaultSpeed(s.defaultSpeed))} | 连播:${onOff(s.autoplayNext)} | 跳片头:${onOff(s.skipIntroOutro)} | 响度均衡:${onOff(s.loudnessNorm)}
        弹幕字幕: 弹幕${onOff(s.danmakuEnabled)}(密度${formatPct(s.danmakuDensity)}/字号${formatPct(s.danmakuFontScale)}/透明${formatPct(s.danmakuOpacity)}/区域${formatPct(s.danmakuArea)}/屏蔽${s.danmakuBlock.size}) | 字幕${onOff(s.subtitlesEnabled)}(双语:${onOff(s.subtitlesBilingual)})
        网络代理: ${s.proxyUrl.ifEmpty { "未配置" }} | MyTV代理:${onOff(s.tvboxUseProxy)} | T3 DEX:${onOff(s.tvboxLocalT3)} | TikTok地区:${s.tiktokRegion}
        已登录平台: $signedIn
        活跃伴侣: $peer
    """.trimIndent()
}

/**
 * 设置 on phones and tablets (iOS `SettingsViewController`): five sections with option sheets for
 * every multi-choice preference, and pushed subpages (弹幕与双语字幕, 平台显隐与分组,
 * 平台账号与代理, 插件市场) that pop on back or a left-edge swipe.
 */
private fun settingsSubpageFor(category: SettingsCategory): SettingsSubpage? = when (category) {
    SettingsCategory.GENERAL -> null
    SettingsCategory.DANMAKU_SUBTITLE -> SettingsSubpage.DANMAKU
    SettingsCategory.PLATFORMS -> SettingsSubpage.PLATFORMS
    SettingsCategory.PLATFORM_ACCOUNTS -> SettingsSubpage.ACCOUNTS
}

@Composable
internal fun PhoneSettingsScreen(vm: AppViewModel) {
    val context = LocalContext.current
    var subpage by rememberSaveable { mutableStateOf(settingsSubpageFor(vm.settingsCategory)) }
    var picker by remember { mutableStateOf<SettingsPicker?>(null) }
    val listState = rememberLazyListState()
    val maintenance = remember { SettingsMaintenance(context.applicationContext) }
    val openPicker: (SettingsPicker) -> Unit = { picker = it }

    LaunchedEffect(vm.pendingSettingsCategoryFocus) {
        val target = vm.pendingSettingsCategoryFocus ?: return@LaunchedEffect
        subpage = settingsSubpageFor(target)
        vm.pendingSettingsCategoryFocus = null
    }

    LaunchedEffect(vm.client) {
        launch { maintenance.probe(vm.client) }
        maintenance.measureCache()
    }

    val main: @Composable () -> Unit = {
        SettingsMainList(vm, listState, maintenance, openPicker, push = { subpage = it })
    }
    val current = subpage
    if (current == null) {
        main()
    } else {
        val pop = { subpage = null }
        BackHandler(onBack = pop)
        PhoneSwipeBackContainer(onBack = pop, underlay = main) {
            when (current) {
                SettingsSubpage.DANMAKU -> PhoneDanmakuSettingsPage(vm, pop, openPicker)
                SettingsSubpage.PLATFORMS -> PhonePlatformManagementPage(vm, pop)
                SettingsSubpage.ACCOUNTS -> PhoneAccountsProxyPage(vm, pop, openPicker)
                SettingsSubpage.PLUGINS -> PhonePluginMarketScreen(vm, pop)
            }
        }
    }
    picker?.let { PhoneOptionPickerSheet(it, onDismiss = { picker = null }) }
}

/** The update card follows the page header. */
private const val UPDATE_CARD_INDEX = 1

@Composable
private fun SettingsMainList(
    vm: AppViewModel,
    listState: LazyListState,
    maintenance: SettingsMaintenance,
    openPicker: (SettingsPicker) -> Unit,
    push: (SettingsSubpage) -> Unit,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val haptics = rememberPhoneHaptics()
    val s = vm.settings
    val hidden = vm.hiddenModes
    val allModes = remember(vm.modes) { ModeGroup.allModes(vm.modes) }
    val visibleModeCount = allModes.count { it !in hidden }
    val vis = remember(hidden, vm.modes) { platformSettingsVisibility(hidden, vm.modes) }
    val signedInCount = vis.accountModes.count { vm.isSignedIn(it) }
    val installedPlugins = vm.modes.count { it.isPlugin }
    val coreSummary = coreBridgeSummary(vm.core, vm.client?.endpoint?.apiBaseUrl, maintenance.health, maintenance.probed)
    fun set(transform: (dev.margbug.mydouyin.tv.core.TvSettings) -> dev.margbug.mydouyin.tv.core.TvSettings) = vm.updateSettings(transform)

    // 检查更新 sits at the bottom of the page and the release it finds shows at the top: bring the card with
    // the notes and 下载并安装 into view, or only the row's 发现新版本 is on screen (#945).
    val release = vm.update.release
    LaunchedEffect(release) {
        if (release != null) listState.animateScrollToItem(UPDATE_CARD_INDEX)
    }

    LazyColumn(
        state = listState,
        // The viewport stops above the dock so no row a user can see sits under it.
        modifier = Modifier.fillMaxSize().background(tokens.canvas).padding(bottom = phoneListBottomPadding()),
        contentPadding = PaddingValues(top = 8.dp, bottom = 24.dp, start = 16.dp, end = 16.dp),
        verticalArrangement = Arrangement.spacedBy(18.dp),
    ) {
        item(key = "header") {
            Column(Modifier.fillMaxWidth().padding(horizontal = 4.dp, vertical = 2.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    text = "设置",
                    style = MaterialTheme.typography.headlineSmall.copy(fontSize = 24.sp, fontWeight = FontWeight.Bold),
                    color = tokens.textPrimary,
                )
                Text(text = "MyDouyin · 手机端", style = MaterialTheme.typography.bodySmall.copy(fontSize = 13.sp), color = tokens.textTertiary)
            }
        }

        if (release != null) {
            item(key = "update-card") { PhoneUpdateCard(vm = vm, u = vm.update, release = release) }
        }

        item(key = "group-companion") {
            PhoneSectionGroup(title = "客厅伴侣与同步") { CompanionSummaryRow(vm) }
        }

        item(key = "group-appearance") {
            PhoneSectionGroup(title = "外观与体验") {
                Column(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        SettingsIcon(PhoneIcons.Sliders)
                        Text(
                            text = "外观主题",
                            style = MaterialTheme.typography.bodyMedium.copy(fontSize = 15.sp, fontWeight = FontWeight.Medium),
                            color = tokens.textPrimary,
                            modifier = Modifier.weight(1f),
                        )
                    }
                    PhoneSegmentedControl(
                        items = listOf(AppThemeMode.SYSTEM, AppThemeMode.DARK, AppThemeMode.LIGHT),
                        selected = vm.themeMode,
                        label = { it.label },
                        onSelect = vm::chooseThemeMode,
                    )
                }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Discover, "默认启动平台", vm.modeInfo(effectiveDefaultMode(s, hidden, vm.modes)).label) {
                    openPicker(defaultModePicker(vm))
                }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Play, "红果默认进入页", vm.hongguoStart.label) { openPicker(hongguoStartPicker(vm)) }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Maximize, "屏幕方向", vm.touchOrientation.label) { openPicker(orientationPicker(vm)) }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Tv, "界面模式", vm.interfaceMode.label) { openPicker(interfaceModePicker(vm)) }
                PhoneHairlineDivider()
                SettingsSwitchRow(
                    PhoneIcons.Star,
                    "竖屏氛围光",
                    !s.oledPureBlack,
                    subtitle = if (s.oledPureBlack) "已关闭 · OLED 纯黑背景" else "播放竖屏视频时展示柔和背景光",
                ) { enabled -> set { it.copy(oledPureBlack = !enabled) } }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Grid, "短视频画面缩放", s.shortVideoScale.label) { openPicker(videoScalePicker(vm)) }
            }
        }

        item(key = "group-playback") {
            PhoneSectionGroup(title = "播放与弹幕") {
                SettingsValueRow(PhoneIcons.Play, "默认播放倍速", speedLabel(PlaybackController.normalizeDefaultSpeed(s.defaultSpeed))) {
                    openPicker(speedPicker(vm))
                }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Play, "流量时清晰度", mobileDataQualityLabel(vm.mobileDataMaxHeight)) {
                    openPicker(mobileDataQualityPicker(vm))
                }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Pause, "暂停手势", s.tapToPause.label) { openPicker(tapToPausePicker(vm)) }
                PhoneHairlineDivider()
                SettingsSwitchRow(
                    PhoneIcons.Headphones,
                    "后台播放",
                    s.backgroundPlayback,
                    subtitle = "离开应用或锁屏后继续播放声音，通知栏可暂停和切换",
                ) { on -> set { it.copy(backgroundPlayback = on) } }
                PhoneHairlineDivider()
                SettingsSwitchRow(PhoneIcons.SkipForward, "自动连播下一集", s.autoplayNext) { on -> set { it.copy(autoplayNext = on) } }
                PhoneHairlineDivider()
                SettingsSwitchRow(
                    PhoneIcons.Sliders,
                    "切集触感反馈",
                    vm.episodeSwitch.haptics,
                    subtitle = "短剧上下滑切集或自动连播时轻震一下",
                ) { on -> vm.episodeSwitch.updateHaptics(on) }
                PhoneHairlineDivider()
                SettingsSwitchRow(PhoneIcons.SkipBack, "跳过片头片尾", s.skipIntroOutro) { on -> set { it.copy(skipIntroOutro = on) } }
                PhoneHairlineDivider()
                SettingsSwitchRow(PhoneIcons.Headphones, "音量均衡", s.loudnessNorm, subtitle = "平滑不同平台之间的音量差异") { on -> set { it.copy(loudnessNorm = on) } }
                PhoneHairlineDivider()
                SettingsValueRow(
                    PhoneIcons.Timer,
                    "定时关闭",
                    sleepTimerSettingsSummary(vm.sleepTimer.state, vm.sleepSettings),
                    valueColor = if (vm.sleepTimer.state.isActive || vm.sleepSettings.daily) accent else tokens.textSecondary,
                    onClick = vm::openSleepTimerModal,
                )
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Subtitles, "弹幕与双语字幕", danmakuSummary(s)) { push(SettingsSubpage.DANMAKU) }
            }
        }

        item(key = "group-platforms") {
            PhoneSectionGroup(title = "平台与账号") {
                SettingsValueRow(PhoneIcons.Grid, SettingsSubpage.PLATFORMS.title, "$visibleModeCount/${allModes.size}") { push(SettingsSubpage.PLATFORMS) }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.User, SettingsSubpage.ACCOUNTS.title, "$signedInCount 已登录") { push(SettingsSubpage.ACCOUNTS) }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Download, SettingsSubpage.PLUGINS.title, if (installedPlugins > 0) "$installedPlugins 已安装" else "浏览") {
                    push(SettingsSubpage.PLUGINS)
                }
            }
        }

        item(key = "group-about") {
            PhoneSectionGroup(title = "关于与诊断") {
                SettingsValueRow(PhoneIcons.Settings, "当前版本", appVersionLine(context), showChevron = false, onClick = vm::checkUpdate)
                PhoneHairlineDivider()
                SettingsValueRow(
                    PhoneIcons.Refresh,
                    "检查更新",
                    phoneUpdateLabel(vm.update),
                    valueColor = when (vm.update) {
                        is UpdateUi.Found, is UpdateUi.Downloading, is UpdateUi.Ready -> accent
                        is UpdateUi.Latest -> tokens.positive
                        is UpdateUi.Failed -> tokens.danger
                        else -> tokens.textSecondary
                    },
                    onClick = vm::checkUpdate,
                )
                PhoneHairlineDivider()
                SettingsValueRow(
                    PhoneIcons.ShieldCheck,
                    "内核桥接状态",
                    if (maintenance.health?.ok == true) "正常" else if (maintenance.probed) "异常" else "检测中…",
                    subtitle = "$coreSummary\n直连本机环回接口，不经过系统代理",
                    valueColor = when {
                        maintenance.health?.ok == true -> tokens.positive
                        maintenance.probed -> tokens.danger
                        else -> tokens.textSecondary
                    },
                    showChevron = false,
                ) { scope.launch { maintenance.probe(vm.client) } }
                PhoneHairlineDivider()
                SettingsValueRow(
                    PhoneIcons.Refresh,
                    "重置内核连接",
                    if (maintenance.resetting) "重置中…" else "",
                    subtitle = "切后台断流或无法加载时，丢弃旧连接并重新检测",
                    showChevron = false,
                ) {
                    if (maintenance.resetting) return@SettingsValueRow
                    maintenance.resetting = true
                    haptics.tap()
                    scope.launch {
                        vm.client?.resetConnections()
                        maintenance.probe(vm.client)
                        maintenance.resetting = false
                        vm.showToast(if (maintenance.health?.ok == true) "内核连接已重置并恢复正常" else "内核重置未就绪，请稍后重试")
                    }
                }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Trash, "清理图片缓存", maintenance.cacheLabel, showChevron = false) {
                    if (maintenance.clearing) return@SettingsValueRow
                    haptics.tap()
                    scope.launch {
                        maintenance.clearCache()
                        vm.showToast("已清理图片缓存")
                    }
                }
                PhoneHairlineDivider()
                SettingsValueRow(
                    ScanGlyphs.Copy,
                    "复制诊断摘要",
                    "",
                    subtitle = "版本、内核、设置与伴侣状态，一键复制到剪贴板",
                    showChevron = false,
                ) {
                    val report = settingsDiagnosticsReport(vm, coreSummary, maintenance.health, maintenance.cacheLabel)
                    val copied = copyToClipboard(context, report)
                    if (copied) haptics.tap()
                    vm.showToast(if (copied) "已复制诊断摘要到剪贴板" else "无法访问剪贴板")
                }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.ListIcon, "诊断信息", "查看与反馈", onClick = vm::openDiagnostics)
            }
        }
    }
}

@Composable
private fun CompanionSummaryRow(vm: AppViewModel) {
    val tokens = MyDouyinColors.current
    val c = vm.companion
    val dotColor = when {
        c.online -> tokens.positive
        c.paired -> tokens.warning
        else -> tokens.textTertiary
    }
    val statusTitle = when {
        c.online -> "已连接 ${c.peerName}"
        c.paired -> "已配对 · 离线"
        else -> "未配对 · 去连接"
    }
    val subtitle = when {
        c.online && c.lastSyncAt.isNotEmpty() -> "上次同步：${c.lastSyncAt}"
        c.online -> "点击管理同步与伴侣能力"
        c.paired && c.peerName.isNotEmpty() -> "${c.peerName} · 离线缓存可用，点击查看"
        c.paired -> "点击查看离线缓存与重连"
        else -> "扫码或局域网配对，同步登录、订阅与观看历史"
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(role = Role.Button) { vm.showPage(Page.COMPANION) }
            .padding(horizontal = 14.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        SettingsIcon(PhoneIcons.Tv)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                Box(Modifier.size(8.dp).clip(CircleShape).background(dotColor))
                Text(
                    text = statusTitle,
                    style = MaterialTheme.typography.bodyMedium.copy(fontSize = 15.sp, fontWeight = FontWeight.SemiBold),
                    color = tokens.textPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Text(
                text = subtitle,
                style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                color = tokens.textSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        PhoneIcon(icon = PhoneIcons.ChevronRight, modifier = Modifier.size(16.dp), tint = tokens.textTertiary)
    }
}

@Composable
private fun PhoneUpdateCard(
    vm: AppViewModel,
    u: UpdateUi,
    release: TvUpdate,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val notesScroll = rememberScrollState()
    PhoneCard(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(MyDouyinRadius.group),
        containerColor = accent.copy(alpha = if (tokens.isDark) 0.14f else 0.08f),
        borderColor = accent.copy(alpha = 0.34f),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    Modifier.size(28.dp).clip(RoundedCornerShape(8.dp)).background(accent.copy(alpha = if (tokens.isDark) 0.22f else 0.13f)),
                    contentAlignment = Alignment.Center,
                ) {
                    PhoneIcon(icon = PhoneIcons.Download, modifier = Modifier.size(16.dp), tint = accent)
                }
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = "新版本 ${release.latest}（当前 ${release.current}）",
                        style = MaterialTheme.typography.titleMedium.copy(
                            fontSize = 16.sp,
                            fontWeight = FontWeight.Bold,
                        ),
                        color = tokens.textPrimary,
                    )
                    Text(
                        text = "覆盖安装，保留全部数据",
                        style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.sp),
                        color = tokens.textSecondary,
                    )
                }
            }

            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = 180.dp)
                    .clip(RoundedCornerShape(MyDouyinRadius.tile))
                    .background(tokens.surface.copy(alpha = if (tokens.isDark) 0.78f else 0.92f))
                    .border(1.dp, tokens.hairline, RoundedCornerShape(MyDouyinRadius.tile))
                    .verticalScroll(notesScroll)
                    .padding(12.dp),
            ) {
                Text(
                    text = plainNotes(release.notes).ifEmpty { "这个版本没有更新说明" },
                    style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp, lineHeight = 18.sp),
                    color = tokens.textSecondary,
                )
            }

            when (u) {
                is UpdateUi.Downloading -> {
                    val fraction = if (u.total > 0) (u.done.toFloat() / u.total).coerceIn(0f, 1f) else 0f
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .height(6.dp)
                                .clip(CircleShape)
                                .background(tokens.hairlineStrong),
                        ) {
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth(fraction)
                                    .fillMaxHeight()
                                    .clip(CircleShape)
                                    .background(accent),
                            )
                        }
                        Text(
                            text = if (u.total > 0) {
                                "${(fraction * 100).toInt()}% · ${formatMb(u.done)} / ${formatMb(u.total)}"
                            } else {
                                "已下载 ${formatMb(u.done)}"
                            },
                            style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.sp),
                            color = tokens.textSecondary,
                        )
                    }
                }
                is UpdateUi.Ready -> when {
                    u.installing -> Text(
                        text = "正在校验并写入系统安装程序…",
                        style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                        color = tokens.textSecondary,
                    )
                    u.needsPermission -> Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text(
                            text = "系统尚未允许 MyDouyin 安装应用：可点「去允许安装」开启权限；若找不到开关，可点「直接尝试安装」。",
                            style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                            color = tokens.textSecondary,
                        )
                        if (u.path.isNotBlank()) {
                            Text(
                                text = "安装包路径：${u.path}",
                                style = MaterialTheme.typography.labelSmall.copy(fontSize = 11.sp),
                                color = tokens.textTertiary,
                            )
                        }
                    }
                }
                is UpdateUi.Failed -> Text(
                    text = u.message,
                    style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                    color = tokens.danger,
                )
                else -> Unit
            }

            if (u is UpdateUi.Ready && u.needsPermission && !u.installing) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    if (!u.permissionAttempted) {
                        PhonePrimaryButton(
                            label = "去允许安装",
                            onClick = vm::allowInstalls,
                            modifier = Modifier.weight(1f),
                            height = 40.dp,
                        )
                        PhoneSecondaryButton(
                            label = "直接尝试安装",
                            onClick = { vm.installUpdate(force = true) },
                            modifier = Modifier.weight(1f),
                            height = 40.dp,
                        )
                    } else {
                        PhoneSecondaryButton(
                            label = "去允许安装",
                            onClick = vm::allowInstalls,
                            modifier = Modifier.weight(1f),
                            height = 40.dp,
                        )
                        PhonePrimaryButton(
                            label = "直接尝试安装",
                            onClick = { vm.installUpdate(force = true) },
                            modifier = Modifier.weight(1f),
                            height = 40.dp,
                        )
                    }
                }
            } else {
                when (u) {
                    is UpdateUi.Downloading -> PhoneSecondaryButton(
                        label = "取消下载",
                        onClick = vm::cancelUpdate,
                        modifier = Modifier.fillMaxWidth(),
                        height = 40.dp,
                    )
                    is UpdateUi.Ready -> if (u.installing) {
                        PhoneSecondaryButton(
                            label = "准备安装中…",
                            onClick = {},
                            modifier = Modifier.fillMaxWidth(),
                            height = 40.dp,
                        )
                    } else {
                        PhonePrimaryButton(
                            label = "安装",
                            onClick = { vm.installUpdate() },
                            modifier = Modifier.fillMaxWidth(),
                            leadingIcon = PhoneIcons.Download,
                            height = 40.dp,
                        )
                    }
                    is UpdateUi.Failed -> PhonePrimaryButton(
                        label = "重试下载",
                        onClick = vm::downloadUpdate,
                        modifier = Modifier.fillMaxWidth(),
                        leadingIcon = PhoneIcons.Refresh,
                        height = 40.dp,
                    )
                    else -> PhonePrimaryButton(
                        label = "下载并安装",
                        onClick = vm::downloadUpdate,
                        modifier = Modifier.fillMaxWidth(),
                        leadingIcon = PhoneIcons.Download,
                        height = 40.dp,
                    )
                }
            }
        }
    }
}
