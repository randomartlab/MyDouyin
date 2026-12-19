package dev.margbug.mydouyin.tv.ui.phone

import android.provider.Settings
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.setProgress
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.player.DEFAULT_READER_AUDIO_TONES
import dev.margbug.mydouyin.tv.player.formatReaderAudioSpeed
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.ReaderAutoScrollSpeed
import dev.margbug.mydouyin.tv.ui.ReaderLineHeight
import dev.margbug.mydouyin.tv.ui.ReaderMode
import dev.margbug.mydouyin.tv.ui.ReaderPageTransition
import dev.margbug.mydouyin.tv.ui.ReaderWidth
import dev.margbug.mydouyin.tv.ui.charsPerMinute
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.ReaderPaperTheme
import dev.margbug.mydouyin.tv.ui.theme.accentOf
import dev.margbug.mydouyin.tv.ui.valueOrNull
import kotlin.math.roundToInt

@Composable
internal fun PhoneReaderHudOverlay(
    vm: AppViewModel,
    paperTheme: ReaderPaperTheme,
    speaking: Boolean,
    bookmarked: Boolean,
    onListen: () -> Unit,
    onBookmark: () -> Unit,
    onBack: () -> Unit,
    onOpenToc: () -> Unit,
    onDismissHud: () -> Unit,
) {
    val reader = vm.reader ?: return
    val chapter = reader.chapter.valueOrNull
    val bookTitle = reader.book.title.ifEmpty { chapter?.bookTitle.orEmpty() }
    val chapterTitle = chapter?.title.orEmpty()
    val context = LocalContext.current
    val window = context.findActivity()?.window
    val defaultLight = remember {
        Settings.System.getInt(context.contentResolver, Settings.System.SCREEN_BRIGHTNESS, 128) / 255f
    }
    var brightness by remember { mutableFloatStateOf(window?.attributes?.screenBrightness ?: -1f) }
    fun adjustLight(value: Float) {
        brightness = value
        if (window != null) window.attributes = window.attributes.apply { screenBrightness = value }
    }
    val toc = vm.readerToc?.takeIf { it.bookId == reader.book.id }
    val episodes = toc?.load?.valueOrNull.orEmpty()
    LaunchedEffect(reader.book.id) {
        if (toc == null || toc.load is dev.margbug.mydouyin.tv.ui.Load.Failed) vm.reloadReaderToc()
    }
    val current = remember(episodes, chapter) {
        episodes.indexOfFirst { it.id == chapter?.itemId }.takeIf { it >= 0 } ?: chapter?.index ?: 0
    }
    var preview by remember(current, episodes) { mutableIntStateOf(current) }
    val total = episodes.size.takeIf { it > 0 } ?: chapter?.total ?: 0
    val isDarkPaper = paperTheme.isDarkPaper
    val hudSurface = if (isDarkPaper) Color(0xF51A1814) else paperTheme.surface.copy(alpha = 0.97f)
    val hudControl = if (isDarkPaper) Color(0xFF28251E) else paperTheme.background.copy(alpha = 0.94f)
    val hudBorder = if (isDarkPaper) Color(0x28FFFFFF) else Color(0x2222201B)
    val hudInk = paperTheme.ink
    val hudInkDim = paperTheme.inkDim
    val accent = accentOf(Mode.FANQIE, vm.modeInfo(Mode.FANQIE), darkTheme = isDarkPaper)

    BackHandler(onBack = onDismissHud)

    Column(modifier = Modifier.fillMaxSize()) {
        // Top translucent bar
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .background(hudSurface)
                .pointerInput(Unit) { detectTapGestures {} },
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .statusBarsPadding()
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                PhoneIconButton(
                    icon = PhoneIcons.ArrowLeft,
                    contentDescription = "返回",
                    onClick = onBack,
                    size = 38.dp,
                    iconSize = 19.dp,
                    containerColor = hudControl,
                    borderColor = hudBorder,
                    tint = hudInk,
                )

                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Text(
                        text = bookTitle.ifEmpty { "番茄小说" },
                        style = MaterialTheme.typography.titleSmall.copy(
                            fontSize = 15.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = hudInk,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (chapterTitle.isNotEmpty()) {
                        Text(
                            text = chapterTitle,
                            style = MaterialTheme.typography.labelSmall.copy(fontSize = 12.sp),
                            color = hudInkDim,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }

                val audioActive = vm.readerAudio.active
                val listening = audioActive || speaking
                PhoneIconButton(
                    icon = PhoneIcons.Headphones,
                    contentDescription = if (listening) "停止听书" else "听书",
                    onClick = {
                        when {
                            speaking -> onListen()
                            reader.book.source == Mode.FANQIE -> vm.toggleReaderAudio()
                            else -> onListen()
                        }
                    },
                    size = 40.dp,
                    iconSize = 19.dp,
                    containerColor = if (listening) accent.copy(alpha = 0.18f) else hudControl,
                    borderColor = if (listening) accent.copy(alpha = 0.48f) else hudBorder,
                    tint = if (listening) accent else hudInk,
                )
                PhoneIconButton(
                    icon = if (bookmarked) PhoneIcons.StarFilled else PhoneIcons.Star,
                    contentDescription = if (bookmarked) "移除本章书签" else "添加本章书签",
                    onClick = onBookmark, size = 40.dp, containerColor = hudControl, borderColor = hudBorder,
                    tint = if (bookmarked) accent else hudInk,
                )
            }
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(1.dp)
                    .background(hudBorder),
            )
        }

        // Middle tap-to-dismiss backdrop
        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .pointerInput(onDismissHud) {
                    detectTapGestures { onDismissHud() }
                },
        )

        // Bottom rounded sheet bar
        val bottomShape = RoundedCornerShape(topStart = 20.dp, topEnd = 20.dp)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .background(hudSurface, bottomShape)
                .border(1.dp, hudBorder, bottomShape)
                .pointerInput(Unit) { detectTapGestures {} }
                .navigationBarsPadding()
                .verticalScroll(rememberScrollState())
                .padding(vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            val name = episodes.getOrNull(preview)?.title ?: chapterTitle
            if (total > 0) Text(
                "第 ${preview + 1} / $total 章 · $name", color = hudInkDim, fontSize = 13.sp,
                modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp), textAlign = TextAlign.Center,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
            Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                ReaderHudPillButton("上一章", hudControl, hudBorder, hudInk, { vm.turnChapter(-1, atEnd = false) })
                if (episodes.size > 1) {
                    ReaderSlider("章节", preview.toFloat() / episodes.lastIndex, accent, hudBorder, Modifier.weight(1f),
                        onChange = { preview = (it * episodes.lastIndex).roundToInt() },
                        onFinish = { if (preview != current) vm.openReaderChapter(episodes[preview].id) },
                        onCancel = { preview = current })
                } else Spacer(Modifier.weight(1f))
                ReaderHudPillButton("下一章", hudControl, hudBorder, hudInk, { vm.turnChapter(1) })
            }
            Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                Text("亮度", color = hudInk, fontSize = 14.sp)
                ReaderSlider("屏幕亮度", if (brightness < 0) defaultLight else brightness, accent, hudBorder,
                    Modifier.weight(1f), onChange = { adjustLight(it.coerceAtLeast(0.01f)) })
                ReaderHudPillButton("系统", hudControl, hudBorder, if (brightness < 0) accent else hudInk,
                    { adjustLight(-1f) }, "恢复系统亮度")
            }

            // Typography stepper & 3 circular 34dp ReaderPaperTheme swatches
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    ReaderHudPillButton(
                        label = "A-",
                        contentDescription = "减小字号",
                        containerColor = hudControl,
                        borderColor = hudBorder,
                        contentColor = hudInk,
                        onClick = { vm.setReaderFont(-2) },
                    )
                    Text(
                        text = "${vm.readerFontSp}sp",
                        style = MaterialTheme.typography.labelLarge.copy(
                            fontSize = 13.5.sp,
                            fontWeight = FontWeight.SemiBold,
                            fontFeatureSettings = "tnum",
                        ),
                        color = hudInk,
                        textAlign = TextAlign.Center,
                        maxLines = 1,
                        modifier = Modifier.widthIn(min = 38.dp),
                    )
                    ReaderHudPillButton(
                        label = "A+",
                        contentDescription = "增大字号",
                        containerColor = hudControl,
                        borderColor = hudBorder,
                        contentColor = hudInk,
                        onClick = { vm.setReaderFont(+2) },
                    )
                }

                Spacer(Modifier.weight(1f))

                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    ReaderPaperTheme.entries.forEach { theme ->
                        val active = theme == paperTheme
                        Column(
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .semantics {
                                    contentDescription = theme.label
                                    selected = active
                                }
                                .clickable(role = Role.Button) { vm.selectReaderPaperTheme(theme) },
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(34.dp)
                                    .clip(CircleShape)
                                    .background(theme.background)
                                    .border(
                                        width = if (active) 2.5.dp else 1.dp,
                                        color = if (active) accent else hudBorder,
                                        shape = CircleShape,
                                    ),
                                contentAlignment = Alignment.Center,
                            ) {
                                if (active) {
                                    PhoneIcon(
                                        icon = PhoneIcons.Check,
                                        contentDescription = null,
                                        modifier = Modifier.size(16.dp),
                                        tint = accent,
                                    )
                                }
                            }
                            Text(
                                text = theme.label,
                                style = MaterialTheme.typography.labelSmall.copy(
                                    fontSize = 10.5.sp,
                                    fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                                ),
                                color = if (active) accent else hudInkDim,
                                maxLines = 1,
                            )
                        }
                    }
                }
            }

            val audio = vm.readerAudio
            val showToneRow = audio.active || audio.tones.isNotEmpty()
            if (showToneRow) {
                val displayTones = audio.tones.ifEmpty { DEFAULT_READER_AUDIO_TONES }
                LazyRow(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    contentPadding = PaddingValues(horizontal = 16.dp),
                ) {
                    items(displayTones, key = { "tone:${it.id}" }) { tone ->
                        ReaderHudSettingChip(
                            label = tone.label,
                            leadingIcon = if (vm.readerAudioToneId == tone.id && audio.active) PhoneIcons.Headphones else null,
                            selected = vm.readerAudioToneId == tone.id,
                            accent = accent,
                            containerColor = hudControl,
                            borderColor = hudBorder,
                            contentColor = hudInk,
                            onClick = { vm.selectReaderAudioTone(tone.id) },
                        )
                    }
                }
            }

            // Quick settings chips row
            LazyRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                contentPadding = PaddingValues(horizontal = 16.dp),
            ) {
                item("toc") {
                    ReaderHudSettingChip(
                        label = "目录",
                        leadingIcon = PhoneIcons.ListIcon,
                        selected = false,
                        accent = accent,
                        containerColor = hudControl,
                        borderColor = hudBorder,
                        contentColor = hudInk,
                        onClick = onOpenToc,
                    )
                }
                item("audio_speed") {
                    ReaderHudSettingChip(
                        label = "语速·${formatReaderAudioSpeed(vm.readerAudioSpeed)}",
                        leadingIcon = PhoneIcons.Headphones,
                        selected = audio.active,
                        accent = accent,
                        containerColor = hudControl,
                        borderColor = hudBorder,
                        contentColor = hudInk,
                        onClick = { vm.cycleReaderAudioSpeed() },
                    )
                }
                item("audio_stream") {
                    ReaderHudSettingChip(
                        label = "逐句流式",
                        selected = vm.readerAudioStreamTts,
                        accent = accent,
                        containerColor = hudControl,
                        borderColor = hudBorder,
                        contentColor = hudInk,
                        onClick = { vm.toggleReaderAudioStreamTts() },
                    )
                }
                if (reader.book.source == Mode.FANQIE) {
                    item("local_tts") {
                        ReaderHudSettingChip(
                            label = if (speaking) "停止本地朗读" else "本地朗读",
                            selected = speaking,
                            accent = accent,
                            containerColor = hudControl,
                            borderColor = hudBorder,
                            contentColor = hudInk,
                            onClick = {
                                if (audio.active) vm.toggleReaderAudio()
                                onListen()
                            },
                        )
                    }
                }
                item("mode") {
                    val nextMode = if (vm.readerMode == ReaderMode.PAGED) ReaderMode.SCROLL else ReaderMode.PAGED
                    ReaderHudSettingChip(
                        label = "模式·${vm.readerMode.label}",
                        selected = vm.readerMode == ReaderMode.SCROLL,
                        accent = accent,
                        containerColor = hudControl,
                        borderColor = hudBorder,
                        contentColor = hudInk,
                        onClick = { vm.selectReaderMode(nextMode) },
                    )
                }
                item("line_height") {
                    ReaderHudSettingChip(
                        label = "行距·${vm.readerLineHeight.label}",
                        selected = false,
                        accent = accent,
                        containerColor = hudControl,
                        borderColor = hudBorder,
                        contentColor = hudInk,
                        onClick = {
                            val list = ReaderLineHeight.entries
                            val next = list[(list.indexOf(vm.readerLineHeight) + 1) % list.size]
                            vm.selectReaderLineHeight(next)
                        },
                    )
                }
                item("width") {
                    ReaderHudSettingChip(
                        label = "栏宽·${vm.readerWidth.label}",
                        selected = false,
                        accent = accent,
                        containerColor = hudControl,
                        borderColor = hudBorder,
                        contentColor = hudInk,
                        onClick = {
                            val list = ReaderWidth.entries
                            val next = list[(list.indexOf(vm.readerWidth) + 1) % list.size]
                            vm.selectReaderWidth(next)
                        },
                    )
                }
                item("anti") {
                    val enabled = vm.readerAntiMistouch
                    ReaderHudSettingChip(if (enabled) "防误触·长按" else "防误触·关", enabled, accent, hudControl,
                        hudBorder, hudInk, { vm.selectReaderAntiMistouch(!enabled) })
                }
                item("transition") {
                    val slide = vm.readerPageTransition == ReaderPageTransition.SLIDE
                    ReaderHudSettingChip("翻页动画·" + vm.readerPageTransition.label, slide, accent, hudControl,
                        hudBorder, hudInk, { vm.selectReaderPageTransition(if (slide) ReaderPageTransition.NONE else ReaderPageTransition.SLIDE) })
                }
                item("auto_scroll") {
                    val speed = vm.readerAutoScrollSpeed
                    val active = speed != ReaderAutoScrollSpeed.OFF
                    val label = if (vm.readerMode == ReaderMode.SCROLL) "自动滚动·" + speed.label
                        else "自动翻页·" + if (active) "${speed.charsPerMinute} 字/分" else "关闭"
                    ReaderHudSettingChip(label, active, accent, hudControl, hudBorder, hudInk, {
                        val speeds = ReaderAutoScrollSpeed.entries
                        vm.selectReaderAutoScrollSpeed(speeds[(speed.ordinal + 1) % speeds.size])
                    })
                }
            }
        }
    }
}

@Composable
private fun ReaderSlider(
    label: String, value: Float, accent: Color, track: Color, modifier: Modifier,
    onChange: (Float) -> Unit, onFinish: () -> Unit = {}, onCancel: () -> Unit = {},
) {
    val change by rememberUpdatedState(onChange)
    val finish by rememberUpdatedState(onFinish)
    val cancel by rememberUpdatedState(onCancel)
    Canvas(modifier.height(38.dp).semantics {
        contentDescription = label
        setProgress { change(it.coerceIn(0f, 1f)); finish(); true }
    }.pointerInput(Unit) {
        awaitEachGesture {
            val down = awaitFirstDown()
            val inset = 8.dp.toPx()
            fun update(x: Float) = change(((x - inset) / (size.width - 2 * inset).coerceAtLeast(1f)).coerceIn(0f, 1f))
            update(down.position.x)
            while (true) {
                val touch = awaitPointerEvent().changes.firstOrNull { it.id == down.id }
                if (touch == null || touch.isConsumed) {
                    cancel()
                    break
                }
                update(touch.position.x)
                touch.consume()
                if (!touch.pressed) {
                    finish()
                    break
                }
            }
        }
    }) {
        val r = 8.dp.toPx()
        val start = Offset(r, center.y)
        val end = Offset(size.width - r, center.y)
        val thumb = start + (end - start) * value.coerceIn(0f, 1f)
        drawLine(track, start, end, 4.dp.toPx(), StrokeCap.Round)
        drawLine(accent, start, thumb, 4.dp.toPx(), StrokeCap.Round)
        drawCircle(accent, r, thumb)
    }
}

@Composable
private fun ReaderHudPillButton(
    label: String,
    containerColor: Color,
    borderColor: Color,
    contentColor: Color,
    onClick: () -> Unit,
    contentDescription: String = label,
) {
    Box(
        modifier = Modifier
            .height(36.dp)
            .widthIn(min = 44.dp)
            .clip(CircleShape)
            .background(containerColor)
            .border(1.dp, borderColor, CircleShape)
            .semantics { this.contentDescription = contentDescription }
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(
                fontSize = 13.sp,
                fontWeight = FontWeight.Medium,
            ),
            color = contentColor,
            maxLines = 1,
        )
    }
}

@Composable
private fun ReaderHudSettingChip(
    label: String,
    selected: Boolean,
    accent: Color,
    containerColor: Color,
    borderColor: Color,
    contentColor: Color,
    onClick: () -> Unit,
    leadingIcon: ImageVector? = null,
) {
    val bg = if (selected) accent.copy(alpha = 0.18f) else containerColor
    val border = if (selected) accent.copy(alpha = 0.48f) else borderColor
    val fg = if (selected) accent else contentColor
    Row(
        modifier = Modifier
            .height(34.dp)
            .clip(CircleShape)
            .background(bg)
            .border(1.dp, border, CircleShape)
            .semantics { this.selected = selected }
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        if (leadingIcon != null) {
            PhoneIcon(icon = leadingIcon, contentDescription = null, modifier = Modifier.size(14.dp), tint = fg)
        }
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(
                fontSize = 12.5.sp,
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            ),
            color = fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
