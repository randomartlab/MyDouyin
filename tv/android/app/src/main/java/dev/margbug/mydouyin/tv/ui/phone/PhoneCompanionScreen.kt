package dev.margbug.mydouyin.tv.ui.phone

import androidx.activity.compose.BackHandler
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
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
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.CompanionPeer
import dev.margbug.mydouyin.tv.core.CompanionStatus
import dev.margbug.mydouyin.tv.core.SavedCompanion
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.ManualAddressResult
import dev.margbug.mydouyin.tv.ui.Page
import dev.margbug.mydouyin.tv.ui.PairUi
import dev.margbug.mydouyin.tv.ui.WebDavColors
import dev.margbug.mydouyin.tv.ui.WebDavSyncSection
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneCard
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneChip
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSectionGroup
import dev.margbug.mydouyin.tv.ui.lanPrefixFromIpv4
import dev.margbug.mydouyin.tv.ui.parseManualCompanionAddress
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import java.net.Inet4Address
import java.net.NetworkInterface

private const val MAX_PHONE_MANUAL_ADDR_LEN = 64
private val DEFAULT_LAN_PREFIXES = listOf("192.168.1.", "192.168.31.", "10.0.0.")

private fun phoneLanPrefixes(): List<String> {
    val detected = runCatching {
        val ifaces = NetworkInterface.getNetworkInterfaces() ?: return@runCatching emptyList<String>()
        buildList {
            for (ifc in ifaces.toList()) {
                if (!ifc.isUp || ifc.isLoopback || ifc.isPointToPoint) continue
                for (addr in ifc.inetAddresses.toList()) {
                    val host = (addr as? Inet4Address)?.hostAddress ?: continue
                    lanPrefixFromIpv4(host)?.let(::add)
                }
            }
        }
    }.getOrDefault(emptyList())
    return (detected + DEFAULT_LAN_PREFIXES).distinct().take(4)
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PhoneCompanionScreen(vm: AppViewModel) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val c = vm.companion
    val pairing = vm.pairing
    val savedById = remember(c.saved) { c.saved.associateBy { it.peerId } }
    val lanPrefixes = remember { phoneLanPrefixes() }

    var manualInput by rememberSaveable { mutableStateOf("") }
    var manualError by rememberSaveable { mutableStateOf("") }
    var manualFocused by remember { mutableStateOf(false) }
    val manualFocus = remember { FocusRequester() }
    var focusManual by remember { mutableStateOf(false) }
    var scanning by rememberSaveable { mutableStateOf(false) }
    // A code scanned without an address waits here until a peer is picked or an address is entered.
    var pendingCode by rememberSaveable { mutableStateOf("") }

    /** Opens the pairing card for [peer] and enters [code] when one is known, which submits it. */
    fun startPairing(peer: CompanionPeer, code: String = pendingCode) {
        pendingCode = ""
        vm.beginPairing(peer)
        if (code.isNotEmpty()) vm.pairDigit(code)
    }

    /** iOS `handleScanned`: a full address pairs at once; a bare code pairs with the one peer found, else waits. */
    fun handleScanned(qr: CompanionPairQR) {
        scanning = false
        val found = (vm.peers as? Load.Ready)?.value
        when {
            !qr.isCodeOnly -> startPairing(CompanionPeer(name = qr.name.ifEmpty { qr.host }, host = qr.host, port = qr.port), qr.code)
            found?.size == 1 -> startPairing(found.single(), qr.code)
            else -> {
                pendingCode = qr.code
                if (vm.peers == null) vm.discoverCompanions()
            }
        }
    }

    fun submitManualAddress() {
        when (val res = parseManualCompanionAddress(manualInput)) {
            is ManualAddressResult.Invalid -> manualError = res.message
            is ManualAddressResult.Valid -> {
                manualError = ""
                startPairing(CompanionPeer(name = res.label, host = res.host, port = res.port))
            }
        }
    }

    if (scanning) {
        PhoneRootSheet {
            PhoneQrScannerScreen(
                onResult = ::handleScanned,
                onManualEntry = {
                    scanning = false
                    focusManual = true
                },
                onClose = { scanning = false },
            )
        }
    }
    if (focusManual) LaunchedEffect(Unit) {
        runCatching { manualFocus.requestFocus() }
        focusManual = false
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(tokens.canvas)
            .verticalScroll(rememberScrollState())
            .padding(top = 8.dp, bottom = 104.dp, start = 16.dp, end = 16.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        // Top header with back button
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    modifier = Modifier
                        .height(34.dp)
                        .clip(CircleShape)
                        .background(tokens.surface)
                        .border(1.dp, tokens.hairline, CircleShape)
                        .clickable(role = Role.Button) { vm.leaveCompanion() }
                        .padding(start = 10.dp, end = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    PhoneIcon(
                        icon = PhoneIcons.ArrowLeft,
                        contentDescription = null,
                        modifier = Modifier.size(16.dp),
                        tint = tokens.textPrimary,
                    )
                    Text(
                        text = "返回",
                        style = MaterialTheme.typography.labelMedium.copy(
                            fontSize = 13.sp,
                            fontWeight = FontWeight.Medium,
                        ),
                        color = tokens.textPrimary,
                    )
                }
                Text(
                    text = "客厅伴侣与同步",
                    style = MaterialTheme.typography.headlineSmall.copy(
                        fontSize = 21.sp,
                        fontWeight = FontWeight.Bold,
                    ),
                    color = tokens.textPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
            }
            Text(
                text = "在电脑或 NAS 上打开 MyDouyin「客厅伴侣服务」后，手机可一键同步多平台登录、订阅片源与观看历史，并将 YouTube、抖音/TikTok 签名及 MyTV 引擎交由桌面端协助运行。",
                style = MaterialTheme.typography.bodySmall.copy(fontSize = 13.sp, lineHeight = 19.sp),
                color = tokens.textSecondary,
                modifier = Modifier.padding(horizontal = 2.dp),
            )
        }

        // Active connection hero card
        CompanionHeroCard(vm = vm, c = c)

        // Native soft-keyboard 6-digit pairing card
        if (pairing != null) {
            PhonePairingCard(vm = vm, p = pairing)
            return@Column
        }

        // 已保存设备 (2-row card per SavedCompanion to eliminate narrow-screen overflow)
        if (c.saved.isNotEmpty()) {
            Column(
                modifier = Modifier.fillMaxWidth(),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(
                        text = "已保存设备",
                        style = MaterialTheme.typography.labelLarge.copy(
                            fontSize = 13.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = tokens.textSecondary,
                    )
                    Text(
                        text = "${c.saved.size} 台",
                        style = MaterialTheme.typography.labelSmall.copy(fontSize = 12.sp),
                        color = tokens.textTertiary,
                    )
                }
                c.saved.forEach { item ->
                    PhoneSavedCompanionCard(item = item, vm = vm)
                }
            }
        }

        // 发现与手动添加
        PhoneSectionGroup(title = "发现与手动添加") {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                PhonePrimaryButton(
                    label = "扫码配对",
                    onClick = { scanning = true },
                    modifier = Modifier.fillMaxWidth(),
                    leadingIcon = ScanGlyphs.Qr,
                    height = 46.dp,
                )
                if (pendingCode.isNotEmpty()) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(MyDouyinRadius.control))
                            .background(accent.copy(alpha = if (tokens.isDark) 0.16f else 0.08f))
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Text(
                            text = "已识别配对码 $pendingCode，选择下方设备或输入地址即可自动配对",
                            style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp, lineHeight = 17.sp),
                            color = tokens.textPrimary,
                            modifier = Modifier.weight(1f),
                        )
                        Text(
                            text = "清除",
                            style = MaterialTheme.typography.labelMedium.copy(fontSize = 13.sp, fontWeight = FontWeight.Medium),
                            color = accent,
                            modifier = Modifier.clickable(role = Role.Button) { pendingCode = "" }.padding(4.dp),
                        )
                    }
                }
                PhoneSecondaryButton(
                    label = if (vm.peers == Load.Loading) "正在扫描局域网设备…" else "扫描局域网设备",
                    onClick = {
                        vm.closeCompanionManual()
                        vm.discoverCompanions()
                    },
                    modifier = Modifier.fillMaxWidth(),
                    leadingIcon = PhoneIcons.Wifi,
                    height = 42.dp,
                )

                when (val peers = vm.peers) {
                    null -> Unit
                    Load.Loading -> Text(
                        text = "正在搜索同一 Wi-Fi 下开启「客厅伴侣服务」的电脑或 NAS…",
                        style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                        color = tokens.textSecondary,
                    )
                    is Load.Failed -> Text(
                        text = peers.error.message,
                        style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                        color = tokens.danger,
                    )
                    is Load.Ready -> if (peers.value.isEmpty()) {
                        Text(
                            text = "未发现局域网设备。请确认手机与电脑处于同一 Wi-Fi 且已开启「客厅伴侣服务」；若在 5G Wi-Fi 或跨网段下搜不到，请在下方手动输入地址连接。",
                            style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp, lineHeight = 18.sp),
                            color = tokens.textSecondary,
                        )
                    } else {
                        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            peers.value.forEach { peer ->
                                val saved = peer.id.takeIf { it.isNotEmpty() }?.let { savedById[it] }
                                DiscoveredPeerCard(
                                    peer = peer,
                                    saved = saved,
                                    onClick = {
                                        if (saved != null && pendingCode.isEmpty()) {
                                            vm.activateCompanion(peer.id, peer.name)
                                        } else {
                                            startPairing(peer)
                                        }
                                    },
                                )
                            }
                        }
                    }
                }

                PhoneHairlineDivider(Modifier)

                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(
                        text = "手动输入地址",
                        style = MaterialTheme.typography.bodyMedium.copy(
                            fontSize = 14.5.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = tokens.textPrimary,
                    )
                    Text(
                        text = "输入电脑「设置 → 客厅伴侣服务」里显示的 IP:端口（如 192.168.1.10:43220），也可只填 IP 自动探测端口。",
                        style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.sp, lineHeight = 17.sp),
                        color = tokens.textSecondary,
                    )

                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(MyDouyinRadius.control))
                            .background(tokens.surfaceElevated)
                            .border(
                                width = if (manualFocused) 1.5.dp else 1.dp,
                                color = when {
                                    manualError.isNotEmpty() -> tokens.danger
                                    manualFocused -> accent
                                    else -> tokens.hairlineStrong
                                },
                                shape = RoundedCornerShape(MyDouyinRadius.control),
                            )
                            .padding(horizontal = 12.dp, vertical = 11.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Box(modifier = Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                            if (manualInput.isEmpty()) {
                                Text(
                                    text = "192.168.1.10:43220",
                                    style = MaterialTheme.typography.bodyMedium.copy(fontSize = 14.sp),
                                    color = tokens.textTertiary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            BasicTextField(
                                value = manualInput,
                                onValueChange = {
                                    manualError = ""
                                    manualInput = it.take(MAX_PHONE_MANUAL_ADDR_LEN)
                                },
                                singleLine = true,
                                textStyle = TextStyle(
                                    color = tokens.textPrimary,
                                    fontSize = 14.sp,
                                    fontWeight = FontWeight.Normal,
                                ),
                                cursorBrush = SolidColor(accent),
                                keyboardOptions = KeyboardOptions(
                                    keyboardType = KeyboardType.Uri,
                                    imeAction = ImeAction.Done,
                                ),
                                keyboardActions = KeyboardActions(onDone = { submitManualAddress() }),
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .focusRequester(manualFocus)
                                    .onFocusChanged { manualFocused = it.isFocused },
                            )
                        }
                        if (manualInput.isNotEmpty()) {
                            Box(
                                modifier = Modifier
                                    .size(24.dp)
                                    .clip(CircleShape)
                                    .background(tokens.well)
                                    .semantics { contentDescription = "清空地址" }
                                    .clickable(role = Role.Button) {
                                        manualInput = ""
                                        manualError = ""
                                    },
                                contentAlignment = Alignment.Center,
                            ) {
                                PhoneIcon(PhoneIcons.Close, null, Modifier.size(12.dp), tint = tokens.textSecondary)
                            }
                        }
                    }

                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        lanPrefixes.forEach { prefix ->
                            PhoneChip(
                                label = prefix,
                                selected = manualInput.startsWith(prefix),
                                onClick = {
                                    manualError = ""
                                    manualInput = prefix
                                },
                            )
                        }
                    }

                    if (manualError.isNotEmpty()) {
                        Text(
                            text = manualError,
                            style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                            color = tokens.danger,
                        )
                    }

                    PhonePrimaryButton(
                        label = "连接配对",
                        onClick = ::submitManualAddress,
                        modifier = Modifier.fillMaxWidth(),
                        leadingIcon = PhoneIcons.ArrowUpRight,
                        height = 42.dp,
                    )
                }
            }
        }

        // WebDAV 登录同步 (#779)
        PhoneSectionGroup(title = "WebDAV 登录同步") {
            Column(Modifier.fillMaxWidth().padding(14.dp)) {
                WebDavSyncSection(
                    vm,
                    WebDavColors(text = tokens.textPrimary, dim = tokens.textSecondary, faint = tokens.textTertiary, field = tokens.surfaceElevated, accent = accent),
                ) { label, onClick -> PhoneSecondaryButton(label = label, onClick = onClick) }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun CompanionHeroCard(
    vm: AppViewModel,
    c: CompanionStatus,
) {
    val tokens = MyDouyinColors.current
    val dotColor = when {
        c.online -> tokens.positive
        c.paired -> tokens.warning
        else -> tokens.textTertiary
    }
    val heroBg = if (c.online) {
        tokens.positive.copy(alpha = if (tokens.isDark) 0.10f else 0.06f)
    } else {
        tokens.surface
    }
    val heroBorder = if (c.online) {
        tokens.positive.copy(alpha = 0.28f)
    } else {
        tokens.hairline
    }

    PhoneCard(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(MyDouyinRadius.group),
        containerColor = heroBg,
        borderColor = heroBorder,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                StatusPulseDot(color = dotColor, pulsing = c.online)
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = when {
                            c.online -> "已连接 ${c.peerName}"
                            c.paired -> "已配对 ${c.peerName}（离线）"
                            else -> "未配对"
                        },
                        style = MaterialTheme.typography.titleMedium.copy(
                            fontSize = 16.5.sp,
                            fontWeight = FontWeight.Bold,
                        ),
                        color = tokens.textPrimary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (c.host.isNotEmpty()) {
                        Text(
                            text = if (c.port > 0) "${c.host}:${c.port}" else c.host,
                            style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                            color = tokens.textSecondary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    } else if (!c.paired) {
                        Text(
                            text = "扫码、扫描局域网或输入地址以配对桌面 / NAS 伴侣",
                            style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                            color = tokens.textSecondary,
                        )
                    }
                }
            }

            if (c.capabilities.isNotEmpty()) {
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    c.capabilities.forEach { cap ->
                        Text(
                            text = cap,
                            style = MaterialTheme.typography.labelSmall.copy(
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.Medium,
                            ),
                            color = tokens.textSecondary,
                            modifier = Modifier
                                .clip(RoundedCornerShape(MyDouyinRadius.badge))
                                .background(tokens.surfaceElevated)
                                .border(1.dp, tokens.hairline, RoundedCornerShape(MyDouyinRadius.badge))
                                .padding(horizontal = 8.dp, vertical = 3.dp),
                        )
                    }
                }
            }

            if (c.lastSyncAt.isNotEmpty()) {
                Text(
                    text = "上次同步：${c.lastSyncAt}",
                    style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                    color = tokens.textSecondary,
                )
            }

            if (c.paired && c.saved.isEmpty()) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    PhonePrimaryButton(
                        label = "立即同步",
                        onClick = vm::syncCompanion,
                        modifier = Modifier.weight(1f),
                        leadingIcon = PhoneIcons.Refresh,
                        height = 40.dp,
                    )
                    PhoneSecondaryButton(
                        label = "断开",
                        onClick = vm::unpairCompanion,
                        modifier = Modifier.weight(1f),
                        height = 40.dp,
                    )
                }
            }
        }
    }
}

@Composable
private fun StatusPulseDot(
    color: Color,
    pulsing: Boolean,
) {
    val haloAlpha = if (pulsing) {
        val transition = rememberInfiniteTransition(label = "companionPulse")
        val anim by transition.animateFloat(
            initialValue = 0.42f,
            targetValue = 0.08f,
            animationSpec = infiniteRepeatable(
                animation = tween(1200),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "companionPulseAlpha",
        )
        anim
    } else {
        0f
    }

    Box(modifier = Modifier.size(22.dp), contentAlignment = Alignment.Center) {
        if (pulsing) {
            Box(
                modifier = Modifier
                    .size(22.dp)
                    .clip(CircleShape)
                    .background(color.copy(alpha = haloAlpha)),
            )
        }
        Box(
            modifier = Modifier
                .size(10.dp)
                .clip(CircleShape)
                .background(color),
        )
    }
}

/** Native soft-keyboard 6-digit pairing card replacing the giant TV D-pad matrix on phones. */
@Composable
private fun PhonePairingCard(
    vm: AppViewModel,
    p: PairUi,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val focusRequester = remember { FocusRequester() }
    val keyboard = LocalSoftwareKeyboardController.current
    var fieldFocused by remember { mutableStateOf(false) }

    BackHandler { vm.cancelPairing() }

    LaunchedEffect(p.peer.host, p.peer.port) {
        runCatching { focusRequester.requestFocus() }
        keyboard?.show()
    }

    PhoneCard(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(MyDouyinRadius.group),
        borderColor = accent.copy(alpha = 0.42f),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .size(32.dp)
                        .clip(RoundedCornerShape(9.dp))
                        .background(accent.copy(alpha = if (tokens.isDark) 0.22f else 0.13f)),
                    contentAlignment = Alignment.Center,
                ) {
                    PhoneIcon(PhoneIcons.Lock, null, Modifier.size(17.dp), tint = accent)
                }
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        text = "输入 6 位配对码",
                        style = MaterialTheme.typography.titleMedium.copy(
                            fontSize = 16.sp,
                            fontWeight = FontWeight.Bold,
                        ),
                        color = tokens.textPrimary,
                    )
                    Text(
                        text = "请查看「${p.peer.name.ifEmpty { p.peer.host }}」屏幕上显示的配对数字",
                        style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                        color = tokens.textSecondary,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }

            BasicTextField(
                value = TextFieldValue(text = p.code, selection = TextRange(p.code.length)),
                onValueChange = { tfv ->
                    if (p.busy) return@BasicTextField
                    val digits = tfv.text.filter(Char::isDigit).take(6)
                    if (digits == p.code) return@BasicTextField
                    var common = 0
                    while (common < p.code.length && common < digits.length && p.code[common] == digits[common]) {
                        common++
                    }
                    repeat(p.code.length - common) {
                        vm.pairDigit("⌫")
                    }
                    if (digits.length > common) {
                        vm.pairDigit(digits.substring(common))
                    }
                },
                enabled = !p.busy,
                singleLine = true,
                cursorBrush = SolidColor(Color.Transparent),
                textStyle = TextStyle(color = Color.Transparent, fontSize = 1.sp),
                keyboardOptions = KeyboardOptions(
                    keyboardType = KeyboardType.Number,
                    imeAction = ImeAction.Done,
                ),
                modifier = Modifier
                    .fillMaxWidth()
                    .focusRequester(focusRequester)
                    .onFocusChanged { fieldFocused = it.isFocused },
                decorationBox = { innerTextField ->
                    Box(modifier = Modifier.fillMaxWidth()) {
                        Box(
                            modifier = Modifier
                                .size(1.dp)
                                .alpha(0f),
                        ) {
                            innerTextField()
                        }
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable(role = Role.Button) {
                                    runCatching { focusRequester.requestFocus() }
                                    keyboard?.show()
                                },
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            (0 until 6).forEach { idx ->
                                val digit = p.code.getOrNull(idx)?.toString().orEmpty()
                                val isActiveSlot = fieldFocused && !p.busy && idx == p.code.length.coerceAtMost(5)
                                val borderColor = when {
                                    p.error.isNotEmpty() -> tokens.danger
                                    isActiveSlot -> accent
                                    digit.isNotEmpty() -> tokens.hairlineStrong
                                    else -> tokens.hairline
                                }
                                Box(
                                    modifier = Modifier
                                        .weight(1f)
                                        .height(54.dp)
                                        .clip(RoundedCornerShape(MyDouyinRadius.control))
                                        .background(
                                            if (isActiveSlot) accent.copy(alpha = if (tokens.isDark) 0.14f else 0.08f)
                                            else tokens.surfaceElevated,
                                        )
                                        .border(
                                            width = if (isActiveSlot) 1.5.dp else 1.dp,
                                            color = borderColor,
                                            shape = RoundedCornerShape(MyDouyinRadius.control),
                                        ),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Text(
                                        text = digit,
                                        style = MaterialTheme.typography.headlineSmall.copy(
                                            fontSize = 22.sp,
                                            fontWeight = FontWeight.Bold,
                                        ),
                                        color = tokens.textPrimary,
                                    )
                                }
                            }
                        }
                    }
                },
            )

            if (p.error.isNotEmpty()) {
                Text(
                    text = p.error,
                    style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                    color = tokens.danger,
                )
            }
            if (p.busy) {
                Text(
                    text = "正在验证并同步配对信息…",
                    style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp),
                    color = accent,
                )
            }

            PhoneSecondaryButton(
                label = "取消",
                onClick = vm::cancelPairing,
                modifier = Modifier.fillMaxWidth(),
                height = 40.dp,
            )
        }
    }
}

/** 2-row card per SavedCompanion so all 3 actions fit cleanly on narrow phone screens. */
@Composable
private fun PhoneSavedCompanionCard(
    item: SavedCompanion,
    vm: AppViewModel,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val title = item.peerName.ifEmpty { "${item.host}:${item.port}" }
    val dotColor = when {
        item.active && item.online -> tokens.positive
        item.active -> tokens.warning
        item.hasSnapshot -> accent
        else -> tokens.textTertiary
    }
    val (badgeText, badgeColor) = when {
        item.active && item.online -> "当前使用 · 在线" to tokens.positive
        item.active && item.hasSnapshot -> "当前使用 · 离线缓存" to tokens.warning
        item.active -> "当前使用 · 离线" to tokens.warning
        item.hasSnapshot -> "离线可用缓存" to accent
        else -> "已配对" to tokens.textSecondary
    }
    val subtitle = buildString {
        append("${item.host}:${item.port}")
        if (item.lastSyncAt.isNotEmpty()) {
            append(" · 上次同步 ${item.lastSyncAt}")
        }
        if (item.hasSnapshot) {
            append(" · 已缓存 ${item.snapshotFiles} 项配置")
        }
    }

    PhoneCard(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(MyDouyinRadius.card),
        borderColor = if (item.active) accent.copy(alpha = 0.34f) else tokens.hairline,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(14.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            // Row 1: status dot + title + compact status badge + 2-line host/sync/snapshot subtitle
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.Top,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .padding(top = 5.dp)
                        .size(10.dp)
                        .clip(CircleShape)
                        .background(dotColor),
                )
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Text(
                            text = title,
                            style = MaterialTheme.typography.titleSmall.copy(
                                fontSize = 15.sp,
                                fontWeight = FontWeight.SemiBold,
                            ),
                            color = tokens.textPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                        Text(
                            text = badgeText,
                            style = MaterialTheme.typography.labelSmall.copy(
                                fontSize = 11.sp,
                                fontWeight = FontWeight.Medium,
                            ),
                            color = badgeColor,
                            maxLines = 1,
                            modifier = Modifier
                                .clip(RoundedCornerShape(MyDouyinRadius.badge))
                                .background(badgeColor.copy(alpha = if (tokens.isDark) 0.18f else 0.12f))
                                .padding(horizontal = 7.dp, vertical = 2.dp),
                        )
                    }
                    Text(
                        text = subtitle,
                        style = MaterialTheme.typography.bodySmall.copy(fontSize = 12.5.sp, lineHeight = 17.sp),
                        color = tokens.textSecondary,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }

            PhoneHairlineDivider(Modifier)

            // Row 2: evenly spaced full-width action buttons
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (item.active) {
                    CompactActionPill(
                        label = "立即同步",
                        primary = true,
                        onClick = vm::syncCompanion,
                        modifier = Modifier.weight(1f),
                    )
                    CompactActionPill(
                        label = "断开",
                        primary = false,
                        onClick = vm::unpairCompanion,
                        modifier = Modifier.weight(1f),
                    )
                    CompactActionPill(
                        label = "移除",
                        primary = false,
                        contentColor = tokens.danger,
                        onClick = { vm.removeSavedCompanion(item.peerId) },
                        modifier = Modifier.weight(1f),
                    )
                } else {
                    CompactActionPill(
                        label = "切换",
                        primary = true,
                        onClick = { vm.activateCompanion(item.peerId, item.peerName) },
                        modifier = Modifier.weight(1f),
                    )
                    CompactActionPill(
                        label = "重配对",
                        primary = false,
                        onClick = {
                            vm.beginPairing(
                                CompanionPeer(
                                    id = item.peerId,
                                    name = item.peerName,
                                    host = item.host,
                                    port = item.port,
                                    version = item.version,
                                ),
                            )
                        },
                        modifier = Modifier.weight(1f),
                    )
                    CompactActionPill(
                        label = "移除",
                        primary = false,
                        contentColor = tokens.danger,
                        onClick = { vm.removeSavedCompanion(item.peerId) },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
    }
}

@Composable
private fun CompactActionPill(
    label: String,
    primary: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    contentColor: Color = MyDouyinColors.current.textPrimary,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val onAccent = MyDouyinColors.onAccent
    val bg = if (primary) accent else tokens.surfaceElevated
    val fg = if (primary) onAccent else contentColor
    Box(
        modifier = modifier
            .height(36.dp)
            .clip(CircleShape)
            .background(bg)
            .then(if (!primary) Modifier.border(1.dp, tokens.hairline, CircleShape) else Modifier)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 8.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(
                fontSize = 13.sp,
                fontWeight = if (primary) FontWeight.SemiBold else FontWeight.Medium,
            ),
            color = fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun DiscoveredPeerCard(
    peer: CompanionPeer,
    saved: SavedCompanion?,
    onClick: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val statusText = when {
        saved?.active == true -> "当前使用"
        saved != null -> "点击切换"
        else -> "去配对"
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(MyDouyinRadius.control))
            .background(tokens.surfaceElevated)
            .border(1.dp, tokens.hairline, RoundedCornerShape(MyDouyinRadius.control))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            modifier = Modifier
                .size(30.dp)
                .clip(RoundedCornerShape(8.dp))
                .background(accent.copy(alpha = if (tokens.isDark) 0.20f else 0.12f)),
            contentAlignment = Alignment.Center,
        ) {
            PhoneIcon(PhoneIcons.Tv, null, Modifier.size(16.dp), tint = accent)
        }
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                text = peer.name.ifEmpty { peer.host },
                style = MaterialTheme.typography.bodyMedium.copy(
                    fontSize = 14.5.sp,
                    fontWeight = FontWeight.SemiBold,
                ),
                color = tokens.textPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = buildString {
                    append("${peer.host}:${peer.port}")
                    if (peer.version.isNotEmpty()) append(" · ${peer.version}")
                },
                style = MaterialTheme.typography.labelSmall.copy(fontSize = 12.sp),
                color = tokens.textSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Text(
            text = statusText,
            style = MaterialTheme.typography.labelSmall.copy(
                fontSize = 12.sp,
                fontWeight = FontWeight.SemiBold,
            ),
            color = accent,
            maxLines = 1,
        )
        Spacer(Modifier.width(2.dp))
        PhoneIcon(
            icon = PhoneIcons.ChevronRight,
            modifier = Modifier.size(14.dp),
            tint = tokens.textTertiary,
        )
    }
}
