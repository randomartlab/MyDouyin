package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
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
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shadow
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.R
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import dev.margbug.mydouyin.tv.core.TapToPause
import dev.margbug.mydouyin.tv.core.TvSettings
import dev.margbug.mydouyin.tv.core.VideoScaleMode
import dev.margbug.mydouyin.tv.core.pickId
import dev.margbug.mydouyin.tv.player.DANMAKU_LINES
import dev.margbug.mydouyin.tv.player.MOBILE_DATA_MAX_HEIGHTS
import dev.margbug.mydouyin.tv.player.mobileDataQualityLabel
import dev.margbug.mydouyin.tv.player.PlaybackController
import dev.margbug.mydouyin.tv.player.danmakuLinesLabel
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.HongguoStart
import dev.margbug.mydouyin.tv.ui.InterfaceMode
import dev.margbug.mydouyin.tv.ui.ModeGroup
import dev.margbug.mydouyin.tv.ui.ModeIcon
import dev.margbug.mydouyin.tv.ui.TouchScreenOrientation
import dev.margbug.mydouyin.tv.ui.biliAudioTierLabel
import dev.margbug.mydouyin.tv.ui.designsystem.CinemaColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSectionGroup
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSlider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSwitch
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.nextBiliAudioTier
import dev.margbug.mydouyin.tv.ui.nextYouTubeQuality
import dev.margbug.mydouyin.tv.ui.platformSettingsVisibility
import dev.margbug.mydouyin.tv.ui.shortVideoSettingsHeader
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import dev.margbug.mydouyin.tv.ui.tvboxProxySummary
import dev.margbug.mydouyin.tv.ui.youtubeQualityLabel
import dev.margbug.mydouyin.tv.ui.DOUYIN_LIVE_QUALITIES
import dev.margbug.mydouyin.tv.ui.PREFERRED_QUALITIES
import dev.margbug.mydouyin.tv.ui.douyinQualityLabel
import java.net.URI
import kotlin.math.abs
import kotlin.math.roundToInt

/** The pages 设置 pushes, each with its iOS title. */
internal enum class SettingsSubpage(val title: String) {
    DANMAKU("弹幕与双语字幕"),
    PLATFORMS("平台显隐与分组"),
    ACCOUNTS("平台账号与代理"),
    PLUGINS("插件市场"),
}

// ------------------------------------------------------------------ option pickers

internal data class PickerOption(val key: String, val label: String, val description: String? = null)

/** One option sheet: every choice with its description, the current one checked; picking applies it. */
internal class SettingsPicker(
    val title: String,
    val message: String,
    val options: List<PickerOption>,
    val selected: String,
    val onSelect: (String) -> Unit,
)

private val HONGGUO_RESOLUTIONS = listOf(0, 1080, 720, 540, 480, 360)
private val TIKTOK_REGIONS = listOf(
    "US" to "美国", "JP" to "日本", "GB" to "英国", "SG" to "新加坡", "TW" to "中国台湾", "KR" to "韩国", "DE" to "德国",
)
private val DANMAKU_AREAS = listOf(0.25f, 0.5f, 0.75f, 1f)

/** Bili audio tiers in the order 设置 cycles them, so the picker and the TV pane never disagree. */
private val BILI_AUDIO_TIERS: List<String> = buildList {
    var tier = ""
    do {
        add(tier)
        tier = nextBiliAudioTier(tier)
    } while (tier != "" && size < 16)
}

private val YOUTUBE_QUALITIES: List<Int> = buildList {
    var q = 0
    do {
        add(q)
        q = nextYouTubeQuality(q)
    } while (q != 0 && size < 16)
}

internal fun speedLabel(speed: Float): String = "${speed}x"

internal fun hongguoResolutionLabel(height: Int): String = if (height == 0) "自动" else "${height}p"

internal fun danmakuAreaLabel(area: Float): String =
    if (area >= 0.99f) "全屏" else "顶部 ${(area * 100f).roundToInt()}%"

/** The default platform, moved to the first visible one when the saved default is hidden. */
internal fun effectiveDefaultMode(s: TvSettings, hidden: Set<Mode>, modes: List<ModeInfo>): Mode =
    if (s.defaultMode in hidden) ModeGroup.visibleModes(hidden, modes).firstOrNull() ?: s.defaultMode else s.defaultMode

/** iOS `ModeID.tagline`; plugins and unknown modes show their core name. */
internal fun modeTagline(mode: Mode, info: ModeInfo): String = when (mode) {
    Mode.DOUYIN -> "短视频、精选长视频与直播"
    Mode.TIKTOK -> "For You · 字幕译中 · 海外代理隔离"
    Mode.HONGGUO -> "免登录看真人短剧与漫剧"
    Mode.BILI -> "App / 网页双推荐 · 分段弹幕"
    Mode.YOUTUBE -> "纯原生硬解 · 双语字幕与章节"
    Mode.RENREN -> "美剧、韩剧、日剧、电影与动漫"
    Mode.TVBOX -> "订阅源、网盘与 M3U 直播"
    Mode.DONGPIAN -> "插件运行时 · 秒开切线与全量弹幕"
    Mode.LIVE -> "虎牙、斗鱼、B 站、抖音四平台同播"
    Mode.FANQIE -> "免登录直读免费章节与听书"
    Mode.XIMALAYA -> "有声书与播客 · 后台常驻续播"
    else -> info.name
}

internal fun defaultModePicker(vm: AppViewModel): SettingsPicker {
    val hidden = vm.hiddenModes
    return SettingsPicker(
        title = "默认启动平台",
        message = "选择打开 MyDouyin 时默认进入的内容平台",
        options = ModeGroup.visibleModes(hidden, vm.modes).map { m ->
            val info = vm.modeInfo(m)
            PickerOption(m.id, info.label, modeTagline(m, info))
        },
        selected = effectiveDefaultMode(vm.settings, hidden, vm.modes).id,
        onSelect = { id ->
            Mode.fromId(id)?.let { m ->
                vm.updateSettings { it.copy(defaultMode = m) }
                vm.showToast("默认启动平台已设为 ${vm.modeInfo(m).label}")
            }
        },
    )
}

internal fun hongguoStartPicker(vm: AppViewModel) = SettingsPicker(
    title = "红果默认进入页",
    message = "下次启动或切换到红果时打开",
    options = HongguoStart.entries.map { PickerOption(it.channel, it.label) },
    selected = vm.hongguoStart.channel,
    onSelect = { id -> HongguoStart.entries.find { it.channel == id }?.let(vm::chooseHongguoStart) },
)

internal fun orientationPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "屏幕方向",
    message = "浏览页面的屏幕方向；横屏视频全屏播放时仍会自动旋转",
    options = TouchScreenOrientation.entries.map { o ->
        PickerOption(
            o.id,
            o.label,
            when (o) {
                TouchScreenOrientation.AUTO -> "跟随系统自动旋转"
                TouchScreenOrientation.PORTRAIT -> "浏览时保持竖屏"
                TouchScreenOrientation.LANDSCAPE -> "浏览时保持横屏，适合平板与支架"
            },
        )
    },
    selected = vm.touchOrientation.id,
    onSelect = { vm.chooseTouchOrientation(TouchScreenOrientation.fromId(it)) },
)

internal fun interfaceModePicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "界面模式",
    message = "平板也能用 TV 遥控界面；TV 设置「通用与播放」里随时可以切回",
    options = InterfaceMode.entries.map { PickerOption(it.id, it.label, it.hint) },
    selected = vm.interfaceMode.id,
    onSelect = { vm.chooseInterfaceMode(InterfaceMode.fromId(it)) },
)

internal fun videoScalePicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "短视频画面缩放",
    message = "调整抖音与 TikTok 竖屏视频的默认填充方式",
    options = VideoScaleMode.entries.map { m ->
        PickerOption(
            m.id,
            m.label,
            when (m) {
                VideoScaleMode.FIT_CENTER -> "完整显示画面，四周可能留黑边"
                VideoScaleMode.FIT_TOP -> "完整显示并贴顶，下方留给字幕与互动"
                VideoScaleMode.CROP_ZOOM -> "铺满屏幕，裁掉超出的边缘"
                VideoScaleMode.STRETCH_FILL -> "拉伸填满屏幕，画面可能变形"
            },
        )
    },
    selected = vm.settings.shortVideoScale.id,
    onSelect = { id ->
        VideoScaleMode.entries.firstOrNull { it.id == id }?.let { m -> vm.updateSettings { it.copy(shortVideoScale = m) } }
    },
)

internal fun speedPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "默认播放倍速",
    message = "应用于长视频、短剧与剧集播放",
    options = PlaybackController.SPEEDS.map { sp ->
        PickerOption(speedLabel(sp), speedLabel(sp), if (sp == 1f) "正常速度" else null)
    },
    selected = speedLabel(PlaybackController.normalizeDefaultSpeed(vm.settings.defaultSpeed)),
    onSelect = { key ->
        PlaybackController.SPEEDS.firstOrNull { speedLabel(it) == key }?.let { sp -> vm.updateSettings { it.copy(defaultSpeed = sp) } }
    },
)

/** #875: a cap on the quality videos start in while on mobile data; Wi-Fi keeps each platform's own pick. */
internal fun mobileDataQualityPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "流量时清晰度",
    message = "用手机流量播放时，视频最高从这一档开始；Wi‑Fi 下不受影响，播放中仍可手动切换",
    options = MOBILE_DATA_MAX_HEIGHTS.map { h ->
        PickerOption(h.toString(), mobileDataQualityLabel(h), if (h == 0) "和 Wi‑Fi 一样，按各平台设置" else null)
    },
    selected = vm.mobileDataMaxHeight.toString(),
    onSelect = { key -> key.toIntOrNull()?.let(vm::chooseMobileDataMaxHeight) },
)

internal fun tapToPausePicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "暂停手势",
    message = "调整播放画面点击时的暂停方式。抖音等能点赞的短视频始终单击暂停、双击点赞",
    options = TapToPause.entries.map { mode -> PickerOption(mode.name, mode.label) },
    selected = vm.settings.tapToPause.name,
    onSelect = { name ->
        TapToPause.entries.firstOrNull { it.name == name }?.let { mode -> vm.updateSettings { it.copy(tapToPause = mode) } }
    },
)

internal fun youtubeQualityPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "YouTube 默认画质",
    message = "无该档时取不超过它的最高画质",
    options = YOUTUBE_QUALITIES.map { q -> PickerOption(q.toString(), youtubeQualityLabel(q)) },
    selected = vm.settings.youtubeQuality.toString(),
    onSelect = { key -> key.toIntOrNull()?.let { q -> vm.updateSettings { it.copy(youtubeQuality = q) } } },
)

internal fun douyinGridAspectPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "推荐网格卡片比例",
    message = "抖音「推荐」多视频网格的卡片形状",
    options = DouyinGridAspect.entries.map { PickerOption(it.key, it.label) },
    selected = vm.douyinGridAspect.key,
    onSelect = { key -> vm.updateDouyinGridAspect(DouyinGridAspect.of(key)) },
)

internal fun danmakuLinesPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "最多行数",
    message = "限制画面上同时显示的最大弹幕行数",
    options = DANMAKU_LINES.map { n -> PickerOption(n.toString(), danmakuLinesLabel(n)) },
    selected = vm.settings.danmakuLines.toString(),
    onSelect = { key -> key.toIntOrNull()?.let { n -> vm.updateSettings { it.copy(danmakuLines = n) } } },
)

internal fun preferredQualityPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "短视频偏好分辨率",
    message = "抖音与 TikTok 视频起播的清晰度，与播放页「画质」同步；没有该档时取不超过它的最高档",
    options = PREFERRED_QUALITIES.map { q ->
        when (q) {
            "" -> PickerOption("", douyinQualityLabel(q), "抖音自己挑选，省流量")
            "最高画质" -> PickerOption(q, q, "视频有的最高档")
            else -> PickerOption(q, q)
        }
    },
    selected = vm.settings.preferredQuality,
    onSelect = { q -> vm.updateSettings { it.copy(preferredQuality = q) } },
)

internal fun douyinLiveQualityPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "抖音直播清晰度",
    message = "进入抖音直播间时的清晰度，与播放页「画质」同步；直播间没有该档时取不超过它的最高档",
    options = DOUYIN_LIVE_QUALITIES.map { q ->
        when (q) {
            "" -> PickerOption("", douyinQualityLabel(q), "按设备与网络自动选择")
            "最高画质" -> PickerOption(q, q, "直播间有的最高档")
            else -> PickerOption(q, q)
        }
    },
    selected = vm.settings.douyinLiveQuality,
    onSelect = { q -> vm.updateSettings { it.copy(douyinLiveQuality = q) } },
)

internal fun tiktokRegionPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "TikTok 地区",
    message = "切换推荐流与趋势内容区域",
    options = TIKTOK_REGIONS.map { (code, name) -> PickerOption(code, "$code · $name") },
    selected = vm.settings.tiktokRegion,
    onSelect = { code -> vm.updateSettings { it.copy(tiktokRegion = code) } },
)

internal fun hongguoResolutionPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "红果偏好分辨率",
    message = "红果短剧起播时优先选择的清晰度",
    options = HONGGUO_RESOLUTIONS.map { h ->
        PickerOption(h.toString(), hongguoResolutionLabel(h), if (h == 0) "按网络自动选择" else null)
    },
    selected = vm.settings.hongguoResolution.toString(),
    onSelect = { key -> key.toIntOrNull()?.let { h -> vm.updateSettings { it.copy(hongguoResolution = h) } } },
)

internal fun biliAudioPicker(vm: AppViewModel): SettingsPicker = SettingsPicker(
    title = "B 站默认最高音质",
    message = "按设备与耳机能力选择默认音轨上限",
    options = BILI_AUDIO_TIERS.map { PickerOption(it, biliAudioTierLabel(it)) },
    selected = vm.settings.biliAudioQuality,
    onSelect = { tier -> vm.updateSettings { it.copy(biliAudioQuality = tier) } },
)

internal fun danmakuAreaPicker(vm: AppViewModel): SettingsPicker {
    val current = DANMAKU_AREAS.minBy { abs(it - vm.settings.danmakuArea) }
    return SettingsPicker(
        title = "弹幕显示区域",
        message = "限制弹幕占据画面的纵向范围，避免遮挡字幕",
        options = DANMAKU_AREAS.map { PickerOption(it.toString(), danmakuAreaLabel(it)) },
        selected = current.toString(),
        onSelect = { key -> key.toFloatOrNull()?.let { a -> vm.updateSettings { it.copy(danmakuArea = a) } } },
    )
}

/**
 * Shows [picker] as a draggable bottom sheet above the dock; picking an option applies it and closes.
 * A remote's keys stay in the sheet, starting on the current choice (#1029): a TV put in 触屏模式
 * moved the settings list under the sheet instead, and could not pick TV 遥控模式 again.
 */
@Composable
internal fun PhoneOptionPickerSheet(picker: SettingsPicker, onDismiss: () -> Unit) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val current = picker.options.firstOrNull { it.key == picker.selected } ?: picker.options.firstOrNull()
    val currentFocus = remember { FocusRequester() }
    PhoneRootSheet {
        PhoneBottomSheet(onDismiss = onDismiss, modifier = Modifier.focusProperties { onExit = { cancelFocusChange() } }.focusGroup()) {
            val sheet = this
            // Composed in the root sheet host, where the options are.
            LaunchedEffect(Unit) { currentFocus.requestFocus() }
            Column(Modifier.fillMaxWidth().padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 4.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                PhoneText(picker.title, style = PhoneTypography.sheetTitle)
                PhoneText(picker.message, style = PhoneTypography.caption, color = tokens.textSecondary)
            }
            Column(
                Modifier
                    .fillMaxWidth()
                    .weight(1f, fill = false)
                    .verticalScroll(rememberScrollState())
                    .padding(start = 12.dp, end = 12.dp, top = 8.dp, bottom = 16.dp),
            ) {
                picker.options.forEach { option ->
                    val isSelected = option.key == picker.selected
                    var focused by remember { mutableStateOf(false) }
                    val shape = RoundedCornerShape(MyDouyinRadius.control)
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .clip(shape)
                            .background(if (isSelected) accent.copy(alpha = if (tokens.isDark) 0.16f else 0.08f) else Color.Transparent)
                            .border(2.dp, if (focused) accent else Color.Transparent, shape)
                            .then(if (option == current) Modifier.focusRequester(currentFocus) else Modifier)
                            .onFocusChanged { focused = it.isFocused }
                            .semantics { selected = isSelected }
                            .clickable(role = Role.RadioButton) {
                                picker.onSelect(option.key)
                                sheet.dismiss()
                            }
                            .padding(horizontal = 12.dp, vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            PhoneText(
                                option.label,
                                style = PhoneTypography.body.copy(fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Normal),
                                color = if (isSelected) accent else tokens.textPrimary,
                            )
                            option.description?.let { PhoneText(it, style = PhoneTypography.meta, color = tokens.textSecondary) }
                        }
                        if (isSelected) PhoneIcon(PhoneIcons.Check, "已选择", Modifier.size(18.dp), tint = accent)
                    }
                }
            }
        }
    }
}

// ------------------------------------------------------------------ proxy

private val PROXY_SCHEMES = setOf("http", "https", "socks5", "socks5h")

/** Why [raw] is not a usable proxy address, or null when it is one or empty (follow the system). */
internal fun proxyUrlError(raw: String): String? {
    val text = raw.trim()
    if (text.isEmpty()) return null
    if ("://" !in text) return "请以 http:// 或 socks5:// 开头"
    val uri = runCatching { URI(text) }.getOrNull() ?: return "地址格式不正确"
    if (uri.scheme?.lowercase() !in PROXY_SCHEMES) return "不支持 ${uri.scheme} 代理，请用 http:// 或 socks5://"
    if (uri.host.isNullOrEmpty()) return "缺少主机地址，例如 127.0.0.1"
    if (uri.port != -1 && uri.port !in 1..65_535) return "端口需在 1–65535 之间"
    return null
}

// ------------------------------------------------------------------ shared rows

internal fun formatPct(v: Float): String = "${(v * 100f).roundToInt()}%"

private fun normalizedSliderValue(value: Float, min: Float, max: Float): Float =
    ((value - min) / (max - min)).coerceIn(0f, 1f)

private fun quantizedSliderValue(normalized: Float, min: Float, max: Float, step: Float = 0.05f): Float {
    val raw = min + normalized.coerceIn(0f, 1f) * (max - min)
    val snapped = (raw / step).roundToInt() * step
    return ((snapped * 100f).roundToInt() / 100f).coerceIn(min, max)
}

/** iOS `SettingsIconBadgeView`: a 24dp monochrome glyph, no tinted badge. */
@Composable
internal fun SettingsIcon(icon: ImageVector) {
    Box(Modifier.size(24.dp), contentAlignment = Alignment.Center) {
        PhoneIcon(icon = icon, modifier = Modifier.size(20.dp), tint = MyDouyinColors.current.textPrimary.copy(alpha = 0.76f))
    }
}

@Composable
internal fun SettingsValueRow(
    icon: ImageVector?,
    title: String,
    value: String,
    subtitle: String? = null,
    valueColor: Color = MyDouyinColors.current.textSecondary,
    showChevron: Boolean = true,
    onClick: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (icon != null) SettingsIcon(icon)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            PhoneText(title, style = PhoneTypography.body.copy(fontWeight = FontWeight.Medium), maxLines = 1)
            if (subtitle != null) PhoneText(subtitle, style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 2)
        }
        PhoneText(
            value,
            style = PhoneTypography.caption.copy(fontSize = 13.5.sp),
            color = valueColor,
            textAlign = TextAlign.End,
            maxLines = 1,
            modifier = Modifier.widthIn(max = if (showChevron) 156.dp else 184.dp),
        )
        if (showChevron) PhoneIcon(icon = PhoneIcons.ChevronRight, modifier = Modifier.size(15.dp), tint = tokens.textTertiary)
    }
}

@Composable
internal fun SettingsSwitchRow(
    icon: ImageVector?,
    title: String,
    checked: Boolean,
    subtitle: String? = null,
    enabled: Boolean = true,
    onCheckedChange: (Boolean) -> Unit,
) {
    val tokens = MyDouyinColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .alpha(if (enabled) 1f else 0.45f)
            .then(if (enabled) Modifier.clickable(role = Role.Switch) { onCheckedChange(!checked) } else Modifier)
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (icon != null) SettingsIcon(icon)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            PhoneText(title, style = PhoneTypography.body.copy(fontWeight = FontWeight.Medium), maxLines = 1)
            if (subtitle != null) PhoneText(subtitle, style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 2)
        }
        PhoneSwitch(checked = checked, onCheckedChange = { if (enabled) onCheckedChange(it) })
    }
}

@Composable
private fun SettingsSliderRow(
    title: String,
    valueLabel: String,
    value: Float,
    min: Float,
    max: Float,
    enabled: Boolean,
    onChange: (Float) -> Unit,
) {
    val tokens = MyDouyinColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .alpha(if (enabled) 1f else 0.42f)
            .padding(horizontal = 14.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween) {
            PhoneText(title, style = PhoneTypography.caption.copy(fontSize = 14.sp, fontWeight = FontWeight.Medium))
            PhoneText(valueLabel, style = PhoneTypography.tabularMeta(12.5.sp, FontWeight.SemiBold), color = tokens.textSecondary)
        }
        PhoneSlider(
            value = normalizedSliderValue(value, min, max),
            onValueChange = { norm ->
                if (!enabled) return@PhoneSlider
                val next = quantizedSliderValue(norm, min, max)
                if (abs(next - value) >= 0.001f) onChange(next)
            },
        )
    }
}

/** A pushed page's bar: a back button and the centred title. */
@Composable
internal fun SettingsSubpageHeader(title: String, onBack: () -> Unit) {
    Box(Modifier.fillMaxWidth().height(52.dp).padding(horizontal = 12.dp)) {
        PhoneIconButton(icon = PhoneIcons.ArrowLeft, contentDescription = "返回", onClick = onBack, modifier = Modifier.align(Alignment.CenterStart))
        PhoneText(
            title,
            style = PhoneTypography.label.copy(fontSize = 17.sp, fontWeight = FontWeight.SemiBold),
            maxLines = 1,
            modifier = Modifier.align(Alignment.Center).padding(horizontal = 48.dp),
        )
    }
}

@Composable
private fun SectionFooter(text: String) {
    PhoneText(
        text,
        style = PhoneTypography.meta,
        color = MyDouyinColors.current.textTertiary,
        modifier = Modifier.padding(start = 4.dp, end = 4.dp, top = 6.dp),
    )
}

/** A pushed settings page: its bar, an optional [pinned] block that does not scroll, then the list. */
@Composable
private fun SubpageScaffold(
    title: String,
    onBack: () -> Unit,
    pinned: (@Composable () -> Unit)? = null,
    content: LazyListScope.() -> Unit,
) {
    Column(Modifier.fillMaxSize().background(MyDouyinColors.current.canvas)) {
        SettingsSubpageHeader(title, onBack)
        if (pinned != null) Box(Modifier.padding(horizontal = 16.dp, vertical = 4.dp)) { pinned() }
        LazyColumn(
            modifier = Modifier.fillMaxSize().padding(bottom = phoneListBottomPadding()),
            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(18.dp),
            content = content,
        )
    }
}

// ------------------------------------------------------------------ 弹幕与双语字幕

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PhoneDanmakuSettingsPage(vm: AppViewModel, onBack: () -> Unit, openPicker: (SettingsPicker) -> Unit) {
    val s = vm.settings
    val tokens = MyDouyinColors.current
    fun set(transform: (TvSettings) -> TvSettings) = vm.updateSettings(transform)
    SubpageScaffold(SettingsSubpage.DANMAKU.title, onBack, pinned = { DanmakuCinemaPreview(s) }) {
        item(key = "danmaku") {
            PhoneSectionGroup(title = "弹幕") {
                SettingsSwitchRow(PhoneIcons.Comment, "开启弹幕", s.danmakuEnabled, subtitle = "播放时默认叠加滚动弹幕") { on -> set { it.copy(danmakuEnabled = on) } }
                PhoneHairlineDivider()
                SettingsSliderRow("弹幕密度", formatPct(s.danmakuDensity), s.danmakuDensity, 0.3f, 1f, s.danmakuEnabled) { v -> set { it.copy(danmakuDensity = v) } }
                SettingsSliderRow("弹幕字号", formatPct(s.danmakuFontScale), s.danmakuFontScale, 0.8f, 1.4f, s.danmakuEnabled) { v -> set { it.copy(danmakuFontScale = v) } }
                SettingsSliderRow("不透明度", formatPct(s.danmakuOpacity), s.danmakuOpacity, 0.5f, 1f, s.danmakuEnabled) { v -> set { it.copy(danmakuOpacity = v) } }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.Maximize, "显示区域", danmakuAreaLabel(s.danmakuArea)) { openPicker(danmakuAreaPicker(vm)) }
                PhoneHairlineDivider()
                SettingsValueRow(PhoneIcons.ListIcon, "最多行数", danmakuLinesLabel(s.danmakuLines)) { openPicker(danmakuLinesPicker(vm)) }
            }
        }
        item(key = "subtitles") {
            PhoneSectionGroup(title = "字幕") {
                SettingsSwitchRow(PhoneIcons.Subtitles, "开启字幕", s.subtitlesEnabled) { on -> set { it.copy(subtitlesEnabled = on) } }
                PhoneHairlineDivider()
                SettingsSwitchRow(PhoneIcons.Globe, "中英双语字幕", s.subtitlesBilingual, subtitle = "YouTube 与 TikTok 自动双行对照", enabled = s.subtitlesEnabled) { on ->
                    set { it.copy(subtitlesBilingual = on) }
                }
                SettingsSliderRow("字幕字号", formatPct(s.subtitleFontScale), s.subtitleFontScale, 0.8f, 1.5f, s.subtitlesEnabled) { v -> set { it.copy(subtitleFontScale = v) } }
            }
        }
        item(key = "block") {
            var draft by rememberSaveable { mutableStateOf("") }
            fun add() {
                val word = draft.trim().take(30)
                if (word.isNotEmpty() && word !in s.danmakuBlock) set { it.copy(danmakuBlock = it.danmakuBlock + word) }
                draft = ""
            }
            Column {
                PhoneSectionGroup(title = "弹幕屏蔽词") {
                    Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            SettingsTextField(
                                value = draft,
                                onValueChange = { draft = it },
                                placeholder = "输入要屏蔽的关键词",
                                onDone = ::add,
                                modifier = Modifier.weight(1f),
                            )
                            PhonePrimaryButton(label = "添加", onClick = ::add, height = 40.dp)
                        }
                        if (s.danmakuBlock.isEmpty()) {
                            PhoneText("还没有屏蔽词", style = PhoneTypography.meta, color = tokens.textTertiary)
                        } else {
                            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                s.danmakuBlock.forEach { word ->
                                    Row(
                                        Modifier
                                            .clip(CircleShape)
                                            .background(tokens.surfaceElevated)
                                            .border(1.dp, tokens.hairline, CircleShape)
                                            .semantics { contentDescription = "移除屏蔽词 $word" }
                                            .clickable(role = Role.Button) { set { it.copy(danmakuBlock = it.danmakuBlock - word) } }
                                            .padding(start = 12.dp, end = 8.dp, top = 6.dp, bottom = 6.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                                    ) {
                                        PhoneText(word, style = PhoneTypography.label.copy(fontSize = 13.sp))
                                        PhoneIcon(PhoneIcons.Close, null, Modifier.size(12.dp), tint = tokens.textSecondary)
                                    }
                                }
                            }
                        }
                    }
                }
                SectionFooter("包含屏蔽词的弹幕不再显示，点关键词即可移除。")
            }
        }
    }
}

@Composable
internal fun SettingsTextField(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    onDone: () -> Unit,
    modifier: Modifier = Modifier,
    isError: Boolean = false,
    keyboardType: KeyboardType = KeyboardType.Text,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    var focused by remember { mutableStateOf(false) }
    Row(
        modifier = modifier
            .clip(RoundedCornerShape(MyDouyinRadius.control))
            .background(tokens.surfaceElevated)
            .border(
                width = if (focused || isError) 1.5.dp else 1.dp,
                color = when {
                    isError -> tokens.danger
                    focused -> accent
                    else -> tokens.hairlineStrong
                },
                shape = RoundedCornerShape(MyDouyinRadius.control),
            )
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
            if (value.isEmpty()) PhoneText(placeholder, style = PhoneTypography.caption.copy(fontSize = 13.5.sp), color = tokens.textTertiary, maxLines = 1)
            BasicTextField(
                value = value,
                onValueChange = onValueChange,
                singleLine = true,
                textStyle = TextStyle(color = tokens.textPrimary, fontSize = 13.5.sp),
                cursorBrush = SolidColor(accent),
                keyboardOptions = KeyboardOptions(keyboardType = keyboardType, imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions(onDone = { onDone() }),
                modifier = Modifier.fillMaxWidth().onFocusChanged { focused = it.isFocused },
            )
        }
        if (value.isNotEmpty()) {
            Box(
                Modifier
                    .size(24.dp)
                    .clip(CircleShape)
                    .background(tokens.well)
                    .semantics { contentDescription = "清空输入" }
                    .clickable(role = Role.Button) { onValueChange("") },
                contentAlignment = Alignment.Center,
            ) {
                PhoneIcon(PhoneIcons.Close, null, Modifier.size(12.dp), tint = tokens.textSecondary)
            }
        }
    }
}

// ------------------------------------------------------------------ 平台显隐与分组

@Composable
internal fun PhonePlatformManagementPage(vm: AppViewModel, onBack: () -> Unit) {
    val s = vm.settings
    val hidden = vm.hiddenModes
    val apiBaseUrl = vm.client?.endpoint?.apiBaseUrl
    SubpageScaffold(SettingsSubpage.PLATFORMS.title, onBack) {
        item(key = "policy") {
            Column {
                PhoneSectionGroup(title = "策略") {
                    SettingsSwitchRow(PhoneIcons.EyeOff, "后续新增平台默认隐藏", s.newModesDisabled, subtitle = "版本升级新增平台时保持现有桌面整洁") { on ->
                        vm.updateSettings { it.copy(newModesDisabled = on) }
                    }
                }
                SectionFooter("隐藏后的平台将从首页模式切换与底栏中移除，至少保留 1 个可见平台。")
            }
        }
        ModeGroup.entries.forEach { group ->
            val modes = group.modes(vm.modes)
            if (modes.isEmpty()) return@forEach
            item(key = "group-${group.groupId}") {
                PhoneSectionGroup(title = group.title) {
                    modes.forEachIndexed { idx, m ->
                        if (idx > 0) PhoneHairlineDivider(Modifier.padding(start = 58.dp))
                        PlatformToggleRow(m, vm.modeInfo(m), visible = m !in hidden, apiBaseUrl = apiBaseUrl) { vm.toggleModeVisibility(m) }
                    }
                }
            }
        }
    }
}

@Composable
private fun PlatformToggleRow(mode: Mode, info: ModeInfo, visible: Boolean, apiBaseUrl: String?, onToggle: () -> Unit) {
    val tokens = MyDouyinColors.current
    Row(
        Modifier
            .fillMaxWidth()
            .clickable(role = Role.Switch, onClick = onToggle)
            .padding(horizontal = 14.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        ModeIcon(mode, info, apiBaseUrl, Modifier.size(32.dp).clip(RoundedCornerShape(8.dp)).border(1.dp, tokens.hairline, RoundedCornerShape(8.dp)))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                PhoneText(info.label, style = PhoneTypography.body.copy(fontWeight = FontWeight.Medium), maxLines = 1, color = if (visible) tokens.textPrimary else tokens.textSecondary)
                when {
                    info.needsProxy -> TagPill("海外代理", Color(0xFF6366F1))
                    info.isPlugin -> TagPill("插件", Color(0xFF8B5CF6))
                }
            }
            PhoneText(modeTagline(mode, info), style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 2)
        }
        PhoneSwitch(checked = visible, onCheckedChange = { onToggle() })
    }
}

@Composable
private fun TagPill(text: String, ink: Color) {
    PhoneText(
        text,
        style = PhoneTypography.badge,
        color = ink,
        modifier = Modifier.clip(RoundedCornerShape(MyDouyinRadius.badge)).background(ink.copy(alpha = 0.14f)).padding(horizontal = 6.dp, vertical = 2.dp),
    )
}

// ------------------------------------------------------------------ 平台账号与代理

@Composable
internal fun PhoneAccountsProxyPage(vm: AppViewModel, onBack: () -> Unit, openPicker: (SettingsPicker) -> Unit) {
    val s = vm.settings
    val hidden = vm.hiddenModes
    val vis = remember(hidden, vm.modes) { platformSettingsVisibility(hidden, vm.modes) }
    fun set(transform: (TvSettings) -> TvSettings) = vm.updateSettings(transform)
    SubpageScaffold(SettingsSubpage.ACCOUNTS.title, onBack) {
        item(key = "network") {
            Column {
                PhoneSectionGroup(title = "海外代理与网络") {
                    ProxyEditor(vm)
                    PhoneHairlineDivider()
                    SettingsSwitchRow(PhoneIcons.Tv, "MyTV（影视）使用代理", s.tvboxUseProxy, subtitle = tvboxProxySummary(s)) { on -> set { it.copy(tvboxUseProxy = on) } }
                    if (Mode.TVBOX !in hidden) {
                        PhoneHairlineDivider()
                        SettingsSwitchRow(
                            PhoneIcons.ShieldCheck,
                            "本机 T3 DEX 引擎（实验）",
                            s.tvboxLocalT3,
                            subtitle = if (s.tvboxLocalT3) "仅支持含 classes.dex 的 JAR，不支持 Python / JS 脚本；请仅启用可信订阅。" else "独立隔离进程运行 JAR 源",
                        ) { on -> set { it.copy(tvboxLocalT3 = on) } }
                    }
                }
                SectionFooter("代理只作用于海外平台与开启代理的 MyTV 源，国内平台始终直连。")
            }
        }
        item(key = "prefs") {
            val rows = buildList<@Composable () -> Unit> {
                if (vis.showShortVideoQuality) add {
                    SettingsValueRow(PhoneIcons.Play, "短视频偏好分辨率", douyinQualityLabel(s.preferredQuality), subtitle = shortVideoSettingsHeader(hidden)) {
                        openPicker(preferredQualityPicker(vm))
                    }
                }
                if (vis.showDouyinOptions) add {
                    SettingsValueRow(PhoneIcons.Play, "抖音直播清晰度", douyinQualityLabel(s.douyinLiveQuality)) {
                        openPicker(douyinLiveQualityPicker(vm))
                    }
                }
                if (vis.showShortVideoSkipLive) add {
                    SettingsSwitchRow(PhoneIcons.SkipForward, "刷视频时跳过直播", s.skipLive) { on -> set { it.copy(skipLive = on) } }
                }
                if (vis.showShortVideoQuality) add {
                    SettingsValueRow(
                        PhoneIcons.Grid,
                        "短视频封面大小",
                        if (vm.shortCoversLarge) "大图（2 列）" else "紧凑（3 列）",
                        subtitle = "手机上浏览抖音等竖版视频列表时",
                        showChevron = false,
                    ) { vm.toggleShortCoversSize() }
                }
                if (vis.showTikTokRegion) add {
                    SettingsValueRow(PhoneIcons.Globe, "TikTok 地区", s.tiktokRegion) { openPicker(tiktokRegionPicker(vm)) }
                }
                if (Mode.HONGGUO !in hidden) add {
                    SettingsValueRow(PhoneIcons.Play, "红果偏好分辨率", hongguoResolutionLabel(s.hongguoResolution)) { openPicker(hongguoResolutionPicker(vm)) }
                }
                if (Mode.BILI !in hidden) add {
                    SettingsValueRow(PhoneIcons.Headphones, "B 站默认最高音质", biliAudioTierLabel(s.biliAudioQuality)) { openPicker(biliAudioPicker(vm)) }
                }
                if (Mode.YOUTUBE !in hidden) {
                    add {
                        SettingsValueRow(
                            PhoneIcons.Play,
                            "YouTube 默认画质",
                            youtubeQualityLabel(s.youtubeQuality),
                            subtitle = "无该档时取不超过它的最高画质",
                        ) { openPicker(youtubeQualityPicker(vm)) }
                    }
                    add {
                        SettingsValueRow(
                            if (vm.youtubeList) PhoneIcons.ListIcon else PhoneIcons.Grid,
                            "YouTube 浏览布局",
                            if (vm.youtubeList) "单列列表" else "网格",
                            showChevron = false,
                        ) { vm.toggleYouTubeLayout() }
                    }
                    add {
                        SettingsSwitchRow(
                            PhoneIcons.SkipForward,
                            "YouTube 空降助手（SponsorBlock）",
                            vm.youtubeSponsorBlock,
                            subtitle = "自动跳过赞助、片头与片尾，并在进度条上标出片段",
                        ) { vm.setYouTubeSponsorBlock(it) }
                    }
                }
                if (vis.showDouyinOptions) {
                    add {
                        LaunchedEffect(Unit) { vm.loadDouyinChannelCatalog() }
                        SettingsSwitchRow(PhoneIcons.Search, "隐藏抖音热搜", s.hideDouyinHot) { hide -> set { it.copy(hideDouyinHot = hide) } }
                    }
                    add {
                        SettingsSwitchRow(
                            PhoneIcons.Grid,
                            "抖音「推荐」多视频网格",
                            vm.douyinRecommendGrid,
                            subtitle = "关闭时为单视频沉浸流",
                        ) { on -> if (on != vm.douyinRecommendGrid) vm.toggleDouyinRecommendGrid() }
                    }
                    add {
                        SettingsValueRow(
                            PhoneIcons.Maximize,
                            "推荐网格卡片比例",
                            vm.douyinGridAspect.label,
                            subtitle = "横屏时封面居中裁切，不拉伸",
                        ) { openPicker(douyinGridAspectPicker(vm)) }
                    }
                    add {
                        SettingsSwitchRow(
                            PhoneIcons.EyeOff,
                            "推荐过滤直播",
                            vm.douyinRecommendHidesLive,
                            subtitle = "「推荐」只留视频和图文，「直播」栏目照常显示直播间",
                        ) { on -> vm.updateDouyinRecommendHidesLive(on) }
                    }
                    add {
                        SettingsSwitchRow(
                            PhoneIcons.Maximize,
                            "横屏视频自动横屏播放",
                            vm.douyinAutoLandscape,
                            subtitle = "刷到横屏视频时转为横屏，刷回竖屏视频时恢复；屏幕方向为「自动」时生效，小窗不转屏",
                        ) { on -> vm.updateDouyinAutoLandscape(on) }
                    }
                    add {
                        SettingsSwitchRow(
                            PhoneIcons.EyeOff,
                            "横屏进入时自动隐藏作者信息",
                            vm.douyinLandscapeHidesInfo,
                            subtitle = "横屏时只留画面，轻点画面唤出作者信息与暂停键，再点收起",
                        ) { on -> vm.updateDouyinLandscapeHidesInfo(on) }
                    }
                    add {
                        SettingsSwitchRow(
                            PhoneIcons.Comment,
                            "评论区左右滑手势",
                            vm.commentSwipeGestures,
                            subtitle = "右滑退出评论区，左滑进入作者主页",
                        ) { on -> vm.updateCommentSwipeGestures(on) }
                    }
                    vm.douyinChannelCatalog.forEach { tab ->
                        add {
                            SettingsSwitchRow(
                                PhoneIcons.Star,
                                "抖音「${tab.title}」栏目",
                                tab.id !in s.hiddenDouyinChannels,
                            ) { vm.toggleDouyinChannel(tab.id) }
                        }
                    }
                    if (s.douyinPickTabs.isNotEmpty()) {
                        add {
                            var picksExpanded by rememberSaveable { mutableStateOf(false) }
                            Column {
                                SettingsValueRow(
                                    PhoneIcons.Star,
                                    stringResource(R.string.pick_tabs_manage),
                                    stringResource(if (picksExpanded) R.string.pick_tabs_collapse else R.string.pick_tabs_expand),
                                    showChevron = false,
                                ) { picksExpanded = !picksExpanded }
                                if (picksExpanded) {
                                    PhoneHairlineDivider()
                                    SettingsValueRow(
                                        PhoneIcons.Star,
                                        stringResource(R.string.pick_tabs_reset),
                                        "",
                                        showChevron = false,
                                    ) { set { it.copy(hiddenDouyinPickTabs = emptyList()) } }
                                    s.douyinPickTabs.forEach { tab ->
                                        PhoneHairlineDivider()
                                        SettingsSwitchRow(
                                            PhoneIcons.Star,
                                            tab.label,
                                            tab.pickId !in s.hiddenDouyinPickTabs,
                                        ) { vm.toggleDouyinPickTab(tab.pickId) }
                                    }
                                }
                            }
                        }
                    }
                }
            }
            if (rows.isNotEmpty()) {
                PhoneSectionGroup(title = "平台偏好") {
                    rows.forEachIndexed { idx, row ->
                        if (idx > 0) PhoneHairlineDivider()
                        row()
                    }
                }
            }
        }
        if (vis.accountModes.isNotEmpty()) {
            item(key = "accounts") {
                Column {
                    PhoneSectionGroup(title = "平台账号状态") {
                        vis.accountModes.forEachIndexed { idx, m ->
                            if (idx > 0) PhoneHairlineDivider(Modifier.padding(start = 56.dp))
                            AccountStatusRow(vm, m)
                        }
                    }
                    SectionFooter("账号凭证只保存在本机，或通过局域网客厅伴侣加密同步。")
                }
            }
        }
    }
}

@Composable
private fun ProxyEditor(vm: AppViewModel) {
    val saved = vm.settings.proxyUrl
    var draft by remember(saved) { mutableStateOf(saved) }
    val error = proxyUrlError(draft)
    val dirty = draft.trim() != saved
    val tokens = MyDouyinColors.current
    Column(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            SettingsIcon(PhoneIcons.Globe)
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
                PhoneText("海外代理（YouTube / TikTok）", style = PhoneTypography.body.copy(fontWeight = FontWeight.Medium), maxLines = 1)
                PhoneText(if (saved.isEmpty()) "当前跟随系统代理" else "当前：$saved", style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1)
            }
        }
        SettingsTextField(
            value = draft,
            onValueChange = { draft = it },
            placeholder = "http://127.0.0.1:7890 或留空跟随系统",
            onDone = { if (error == null) vm.saveProxyUrl(draft) },
            isError = error != null,
            keyboardType = KeyboardType.Uri,
            modifier = Modifier.fillMaxWidth(),
        )
        if (error != null) PhoneText(error, style = PhoneTypography.meta, color = tokens.danger)
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
            PhonePrimaryButton(
                label = "保存",
                onClick = { if (error == null) vm.saveProxyUrl(draft) },
                height = 34.dp,
                modifier = Modifier.alpha(if (error == null && dirty) 1f else 0.5f),
            )
            if (dirty) PhoneSecondaryButton(label = "还原", onClick = { draft = saved }, height = 34.dp)
            if (saved.isNotEmpty()) {
                PhoneSecondaryButton(
                    label = "清除",
                    onClick = {
                        draft = ""
                        vm.saveProxyUrl("")
                    },
                    height = 34.dp,
                )
            }
        }
    }
}

@Composable
private fun AccountStatusRow(vm: AppViewModel, m: Mode) {
    val tokens = MyDouyinColors.current
    val info = vm.modeInfo(m)
    val signedIn = vm.isSignedIn(m)
    val account = vm.accountName(m)
    val (subtitle, badge, badgeInk) = when {
        signedIn -> Triple(account.ifEmpty { "已同步凭证" }, "已登录", tokens.positive)
        m == Mode.HONGGUO || m == Mode.FANQIE -> Triple("支持免登录直接浏览，登录可同步云端记录", "免登录可用", Color(0xFF0A84FF))
        else -> Triple(if (info.needsProxy) "支持伴侣同步 · 需海外代理" else "点击登录或导入 Cookie", "未登录", tokens.textSecondary)
    }
    Row(
        Modifier
            .fillMaxWidth()
            .clickable(role = Role.Button) { vm.openAccount(m) }
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        ModeIcon(m, info, vm.client?.endpoint?.apiBaseUrl, Modifier.size(30.dp).clip(RoundedCornerShape(7.dp)))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            PhoneText(info.label, style = PhoneTypography.body.copy(fontWeight = FontWeight.Medium), maxLines = 1)
            PhoneText(subtitle, style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1)
        }
        PhoneText(
            badge,
            style = PhoneTypography.badge,
            color = badgeInk,
            maxLines = 1,
            modifier = Modifier
                .clip(RoundedCornerShape(MyDouyinRadius.badge))
                .background(if (signedIn || badge == "免登录可用") badgeInk.copy(alpha = 0.14f) else tokens.surfaceElevated)
                .padding(horizontal = 8.dp, vertical = 3.dp),
        )
        PhoneIcon(icon = PhoneIcons.ChevronRight, modifier = Modifier.size(15.dp), tint = tokens.textTertiary)
    }
}

// ------------------------------------------------------------------ live preview

private data class SampleDanmakuLine(val text: String, val alignment: TextAlign, val color: Color)

private val SAMPLE_DANMAKU_LINES = listOf(
    SampleDanmakuLine("原生硬解开 4K 真的丝滑，完全不掉帧", TextAlign.Start, Color.White),
    SampleDanmakuLine("前方高能名场面！弹幕护体", TextAlign.Center, Color(0xFF7DD3FC)),
    SampleDanmakuLine("这个转场构图太高级了", TextAlign.End, Color.White),
    SampleDanmakuLine("暗色影院配双语字幕太舒服了", TextAlign.Start, Color(0xFFFDE68A)),
    SampleDanmakuLine("已一键三连，下期继续！", TextAlign.End, Color.White),
)

/** A dark cinema stage that follows danmaku size, opacity, density and area and the subtitle settings live. */
@Composable
private fun DanmakuCinemaPreview(settings: TvSettings, height: Dp = 164.dp) {
    val areaFraction = settings.danmakuArea.coerceIn(0.25f, 1f)
    val opacity = settings.danmakuOpacity.coerceIn(0.2f, 1f)
    val areaTracks = when {
        areaFraction <= 0.30f -> 2
        areaFraction <= 0.55f -> 3
        areaFraction <= 0.80f -> 4
        else -> 5
    }
    val maxTracks = if (settings.danmakuLines > 0) minOf(areaTracks, settings.danmakuLines) else areaTracks
    val visibleCount = (maxTracks * settings.danmakuDensity.coerceIn(0.1f, 1f)).roundToInt().coerceIn(1, SAMPLE_DANMAKU_LINES.size)
    val lineSpacing = (8f - settings.danmakuDensity.coerceIn(0.3f, 1f) * 5f).coerceIn(2f, 7f).dp
    val danmakuFontSp = (11.5f * settings.danmakuFontScale.coerceIn(0.8f, 1.4f)).sp
    val enSubtitleSp = (10f * settings.subtitleFontScale.coerceIn(0.8f, 1.5f)).sp
    val zhSubtitleSp = (12f * settings.subtitleFontScale.coerceIn(0.8f, 1.5f)).sp
    val danmakuShadow = remember { Shadow(color = Color.Black.copy(alpha = 0.88f), offset = Offset(0f, 1f), blurRadius = 2.5f) }

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .height(height)
            .clip(RoundedCornerShape(MyDouyinRadius.card))
            .background(Brush.linearGradient(listOf(CinemaColors.panel, Color(0xFF131A2A), CinemaColors.panel)))
            .border(1.dp, CinemaColors.hairline, RoundedCornerShape(MyDouyinRadius.card))
            .clipToBounds(),
    ) {
        if (settings.danmakuEnabled) {
            Box(Modifier.fillMaxWidth().fillMaxHeight(areaFraction).background(Color.White.copy(alpha = 0.04f)).clipToBounds()) {
                Column(Modifier.fillMaxSize().padding(horizontal = 10.dp, vertical = 6.dp), verticalArrangement = Arrangement.spacedBy(lineSpacing)) {
                    SAMPLE_DANMAKU_LINES.take(visibleCount).forEach { sample ->
                        PhoneText(
                            sample.text,
                            style = TextStyle(fontSize = danmakuFontSp, fontWeight = FontWeight.Medium, shadow = danmakuShadow),
                            color = sample.color.copy(alpha = opacity),
                            textAlign = sample.alignment,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                }
                Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(1.dp).background(Color.White.copy(alpha = 0.16f)))
            }
        }
        PhoneText(
            if (settings.danmakuEnabled) "实时预览 · ${danmakuAreaLabel(areaFraction)}" else "实时预览 · 影院画幅",
            style = PhoneTypography.badge.copy(fontWeight = FontWeight.Medium),
            color = Color.White.copy(alpha = 0.82f),
            modifier = Modifier
                .align(Alignment.TopEnd)
                .padding(8.dp)
                .clip(RoundedCornerShape(MyDouyinRadius.badge))
                .background(Color.Black.copy(alpha = 0.56f))
                .padding(horizontal = 7.dp, vertical = 2.dp),
        )
        if (!settings.danmakuEnabled && !settings.subtitlesEnabled) {
            PhoneText("弹幕与字幕均已关闭", style = PhoneTypography.caption, color = CinemaColors.textSecondary, modifier = Modifier.align(Alignment.Center))
        }
        if (settings.subtitlesEnabled) {
            Column(
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .padding(horizontal = 12.dp, vertical = 8.dp)
                    .clip(RoundedCornerShape(8.dp))
                    .background(Color.Black.copy(alpha = 0.64f))
                    .padding(horizontal = 10.dp, vertical = 5.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                if (settings.subtitlesBilingual) {
                    PhoneText("Hardware decode keeps 4K playback effortless.", style = TextStyle(fontSize = enSubtitleSp), color = Color(0xE6DCDCE6), maxLines = 1)
                }
                PhoneText("原生硬解让 4K 播放保持极低功耗与丝滑帧率", style = TextStyle(fontSize = zhSubtitleSp, fontWeight = FontWeight.SemiBold), color = Color.White, maxLines = 1)
            }
        }
    }
}
