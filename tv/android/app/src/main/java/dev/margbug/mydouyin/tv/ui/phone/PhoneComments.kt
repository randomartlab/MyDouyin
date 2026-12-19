package dev.margbug.mydouyin.tv.ui.phone

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.widget.Toast
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.InlineTextContent
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.PlaceholderVerticalAlign
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupProperties
import coil3.compose.AsyncImage
import dev.margbug.mydouyin.tv.core.Comment
import dev.margbug.mydouyin.tv.core.CommentReply
import dev.margbug.mydouyin.tv.core.CommentSegment
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.DanmakuItem
import dev.margbug.mydouyin.tv.core.Emote
import dev.margbug.mydouyin.tv.core.EmotePackage
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.VerifyChallenge
import dev.margbug.mydouyin.tv.ui.LocalImageLoader
import dev.margbug.mydouyin.tv.ui.formatTime
import dev.margbug.mydouyin.tv.ui.designsystem.AvatarBadgeView
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneBottomSheet
import dev.margbug.mydouyin.tv.ui.designsystem.overVideoSheetColor
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.rememberPhoneHaptics
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import java.util.Calendar
import java.util.Locale
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch

private val LikeRed = Color(0xFFFE2C55)
private val ScoreAmber = Color(0xFFF59E0B)

internal fun compactCount(count: Long): String = when {
    count >= 100_000_000L -> String.format(Locale.US, "%.1f亿", count / 100_000_000.0).replace(".0亿", "亿")
    count >= 10_000L -> String.format(Locale.US, "%.1f万", count / 10_000.0).replace(".0万", "万")
    else -> count.toString()
}

/**
 * Formats a Go core timestamp ("2026-12-13 10:52") into iOS Douyin's compact comment time
 * ("今天 10:52", "昨天 10:52", "11-05", or "2025-11-05"); passes through already-relative text.
 */
internal fun douyinCommentTime(raw: String, nowMs: Long = System.currentTimeMillis()): String {
    val trimmed = raw.trim()
    if (trimmed.length < 10) return trimmed
    val parts = trimmed.substring(0, 10).split('-')
    if (parts.size != 3) return trimmed
    val year = parts[0].toIntOrNull() ?: return trimmed
    val month = parts[1].toIntOrNull() ?: return trimmed
    val day = parts[2].toIntOrNull() ?: return trimmed
    if (month !in 1..12 || day !in 1..31) return trimmed
    val timeSuffix = if (trimmed.length >= 16) trimmed.substring(11, 16) else ""
    val now = Calendar.getInstance().apply { timeInMillis = nowMs }
    val curYear = now.get(Calendar.YEAR)
    val curDay = now.get(Calendar.DAY_OF_YEAR)
    val target = Calendar.getInstance().apply {
        set(year, month - 1, day, 0, 0, 0)
        set(Calendar.MILLISECOND, 0)
    }
    if (year == curYear && target.get(Calendar.DAY_OF_YEAR) == curDay) {
        return if (timeSuffix.isEmpty()) "今天" else "今天 $timeSuffix"
    }
    val yesterday = (now.clone() as Calendar).apply { add(Calendar.DAY_OF_YEAR, -1) }
    if (year == yesterday.get(Calendar.YEAR) && target.get(Calendar.DAY_OF_YEAR) == yesterday.get(Calendar.DAY_OF_YEAR)) {
        return if (timeSuffix.isEmpty()) "昨天" else "昨天 $timeSuffix"
    }
    return if (year == curYear) {
        String.format(Locale.US, "%02d-%02d", month, day)
    } else {
        String.format(Locale.US, "%04d-%02d-%02d", year, month, day)
    }
}

/** An emote drawn as a sticker (`[xx_yy]` or a site size of 2+) rather than a glyph in the line. */
internal fun CommentSegment.isLargeEmote(): Boolean = size >= 2 || (size == 0 && text.contains('_'))

/** A tab of stickers: most of its first emotes carry the `_` sticker naming. */
internal fun EmotePackage.isLargeStickerPackage(): Boolean {
    if (text || emotes.isEmpty()) return false
    val sample = emotes.take(8)
    return sample.count { it.text.contains('_') } * 2 >= sample.size
}

/** Columns of an emote tab: kaomoji 3, stickers 5, glyph emotes 7. */
internal fun EmotePackage.gridColumns(): Int = when {
    text -> 3
    isLargeStickerPackage() -> 5
    else -> 7
}

/** Loaded comments (and the replies of threads not collapsed) as plain text for the clipboard. */
internal fun formatCommentsForCopy(comments: List<Comment>, collapsed: Set<String>): String = buildString {
    comments.forEachIndexed { i, c ->
        if (i > 0) append("\n\n")
        if (c.author.isNotBlank()) append(c.author).append("：")
        append(c.text)
        if (c.id !in collapsed) c.replies.forEach { r ->
            append("\n  ").append(r.author)
            if (r.replyTo.isNotEmpty()) append(" ▶ ").append(r.replyTo)
            append("：").append(r.text)
        }
    }
}

private fun copyToClipboard(context: Context, text: String, toast: String) {
    val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
    clipboard.setPrimaryClip(ClipData.newPlainText("comment", text))
    Toast.makeText(context, toast, Toast.LENGTH_SHORT).show()
}

private fun openLink(context: Context, url: String) {
    runCatching {
        context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }.onFailure { Toast.makeText(context, "无法打开链接", Toast.LENGTH_SHORT).show() }
}

/**
 * The comment text as a rich line: mentions tinted, emotes drawn inline (stickers at 40sp or
 * more, animated through the shared Coil loader), links with a link glyph that open the browser,
 * and site search words with a magnifier.
 */
@Composable
internal fun CommentRichText(
    text: String,
    segments: List<CommentSegment>,
    style: TextStyle,
    color: Color,
    imageUrl: (String) -> String,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val linkColor = LocalAccent.current
    val loader = LocalImageLoader.current
    val runs = segments.ifEmpty { listOf(CommentSegment(kind = "text", text = text)) }
    val fontSize = if (style.fontSize == TextUnit.Unspecified) 15.sp else style.fontSize
    val inline = HashMap<String, InlineTextContent>()
    val annotated: AnnotatedString = buildAnnotatedString {
        runs.forEachIndexed { i, run ->
            when (run.kind) {
                "mention" -> withStyle(SpanStyle(color = linkColor)) { append(run.text) }
                "emote" -> {
                    if (run.url.isBlank() || loader == null) {
                        append(run.text)
                        return@forEachIndexed
                    }
                    val id = "emote$i"
                    val side = if (run.isLargeEmote()) maxOf(fontSize.value * 2.64f, 40f).sp else (fontSize.value * 1.56f).sp
                    val url = imageUrl(run.url)
                    inline[id] = InlineTextContent(Placeholder(side, side, PlaceholderVerticalAlign.TextCenter)) {
                        AsyncImage(model = url, imageLoader = loader, contentDescription = run.text, modifier = Modifier.fillMaxSize())
                    }
                    appendInlineContent(id, run.text)
                }
                "url" -> {
                    val target = run.url.ifBlank { run.text }
                    withLink(LinkAnnotation.Clickable("url$i") { openLink(context, target) }) {
                        withStyle(SpanStyle(color = linkColor)) {
                            val id = "link$i"
                            inline[id] = glyph(PhoneIcons.Globe, linkColor)
                            appendInlineContent(id, "🔗")
                            append(run.text)
                        }
                    }
                }
                "search" -> {
                    withStyle(SpanStyle(color = linkColor)) { append(run.text) }
                    val id = "search$i"
                    inline[id] = glyph(PhoneIcons.Search, linkColor)
                    appendInlineContent(id, "🔍")
                }
                else -> append(run.text)
            }
        }
    }
    BasicText(text = annotated, modifier = modifier, style = style.copy(color = color), inlineContent = inline)
}

private fun glyph(icon: androidx.compose.ui.graphics.vector.ImageVector, tint: Color) =
    InlineTextContent(Placeholder(1.05.em, 1.em, PlaceholderVerticalAlign.TextCenter)) {
        PhoneIcon(icon, null, Modifier.fillMaxSize().padding(1.dp), tint = tint)
    }

/** The 弹幕 tab beside the comments (#1019): the video's [items] by time, each tapped to seek there. */
internal class DanmakuTab(
    val items: List<DanmakuItem>,
    /** True while the lines are still on their way, so an empty list is not yet "none". */
    val loading: Boolean,
    val emptyText: String,
    val onSeek: (Long) -> Unit,
)

/**
 * Comments as a modal sheet at 68% of the window: the short feed's comment button and a detail
 * page open it. Dragging down, the scrim and back close it. With [danmaku] the header also offers 弹幕.
 */
@Composable
internal fun PhoneCommentsSheet(
    controller: CommentsController,
    core: CoreClient?,
    onVerify: ((Mode, VerifyChallenge, () -> Unit) -> Unit)? = null,
    swipe: CommentSwipe? = null,
    danmaku: DanmakuTab? = null,
    onDismiss: () -> Unit,
) {
    PhoneBottomSheet(onDismiss = onDismiss, detent = 0.68f, containerColor = overVideoSheetColor()) {
        val sheet = this
        val gestures = if (swipe == null) Modifier else Modifier.commentSwipe(swipe.onOpenAuthor != null) { toAuthor ->
            if (toAuthor) sheet.dismiss { swipe.onOpenAuthor?.invoke() } else sheet.dismiss()
        }
        CommentsPanel(controller, core, onClose = { dismiss() }, inlineMode = false, onVerify = onVerify, modifier = Modifier.weight(1f).then(gestures), danmaku = danmaku)
    }
}

/**
 * Unified Douyin-style comments list embedded inline under the long player's 评论 tab, sharing
 * the exact row layout, rich emotes, threaded replies, gallery, and inline compose bar with iOS.
 */
@Composable
internal fun PhoneCommentsInlineContent(
    controller: CommentsController,
    core: CoreClient?,
    modifier: Modifier = Modifier,
    onVerify: ((Mode, VerifyChallenge, () -> Unit) -> Unit)? = null,
) {
    CommentsPanel(controller, core, onClose = null, inlineMode = true, onVerify = onVerify, modifier = modifier)
}

private data class GalleryRequest(val images: List<String>, val index: Int)

private data class MenuRequest(val comment: Comment, val reply: CommentReply?, val at: Offset)

@Composable
private fun CommentsPanel(
    controller: CommentsController,
    core: CoreClient?,
    onClose: (() -> Unit)?,
    inlineMode: Boolean,
    onVerify: ((Mode, VerifyChallenge, () -> Unit) -> Unit)?,
    modifier: Modifier,
    danmaku: DanmakuTab? = null,
) {
    val tokens = MyDouyinColors.current
    val context = LocalContext.current
    val focus = LocalFocusManager.current
    var danmakuSelected by remember { mutableStateOf(false) }
    val shownDanmaku = danmaku?.takeIf { danmakuSelected }
    val keyboard = LocalSoftwareKeyboardController.current
    val scope = rememberCoroutineScope()
    val listState = rememberLazyListState()
    var emotePanel by remember { mutableStateOf(false) }
    var gallery by remember { mutableStateOf<GalleryRequest?>(null) }
    var menu by remember { mutableStateOf<MenuRequest?>(null) }
    val inputFocus = remember { FocusRequester() }
    val imageUrl: (String) -> String = remember(core, controller.target.mode) {
        { raw -> core?.imageUrl(raw, controller.target.mode) ?: raw }
    }
    LaunchedEffect(controller) { controller.start() }
    val rows = controller.rows
    LaunchedEffect(controller, listState) {
        snapshotFlow { listState.layoutInfo.visibleItemsInfo.lastOrNull()?.index to listState.layoutInfo.totalItemsCount }
            .distinctUntilChanged()
            .collect { (last, total) -> if (last != null) controller.onRowVisible(last, total) }
    }
    LaunchedEffect(controller.replyTarget) {
        if (controller.replyTarget != null) runCatching { inputFocus.requestFocus() }
    }
    fun dismissKeyboard() {
        emotePanel = false
        focus.clearFocus()
        keyboard?.hide()
    }
    fun collapse(parentId: String) {
        val target = collapseScrollTarget(rows, parentId, listState.firstVisibleItemIndex, listState.firstVisibleItemScrollOffset)
        controller.collapseReplies(parentId)
        if (target != null) scope.launch { listState.scrollToItem(target) }
    }

    val panelBg = if (inlineMode && !tokens.isDark) tokens.surface else Color.Transparent
    Column(modifier.fillMaxWidth().background(panelBg).imePadding()) {
        if (inlineMode) {
            InlineCommentsHeader(controller)
        } else {
            CommentsHeader(controller, onClose, danmaku, danmakuSelected) { danmakuSelected = it }
            PhoneHairlineDivider(Modifier)
        }
        Box(
            Modifier.weight(1f).fillMaxWidth().pointerInput(Unit) {
                awaitEachGesture {
                    awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                    dismissKeyboard()
                }
            },
        ) {
            val thread = controller.thread
            when {
                shownDanmaku != null -> DanmakuList(shownDanmaku)
                !thread.loadedOnce && thread.error != null -> Column(
                    Modifier.align(Alignment.Center),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    PhoneText(thread.error, style = PhoneTypography.caption, color = tokens.textSecondary)
                    PhoneText(
                        "重试",
                        Modifier.clip(CircleShape).border(1.dp, tokens.hairlineStrong, CircleShape)
                            .clickable(role = Role.Button) { controller.retry() }.padding(horizontal = 18.dp, vertical = 7.dp),
                        style = PhoneTypography.label,
                    )
                }
                !thread.loadedOnce -> PhoneText("加载评论…", Modifier.align(Alignment.Center), style = PhoneTypography.caption, color = tokens.textTertiary)
                rows.isEmpty() -> PhoneText("还没有评论", Modifier.align(Alignment.Center), style = PhoneTypography.caption, color = tokens.textTertiary)
                else -> LazyColumn(Modifier.fillMaxSize(), state = listState) {
                    itemsIndexed(rows, key = { _, row -> row.key }) { _, row ->
                        when (row) {
                            is CommentRow.Root -> RootCommentRow(
                                comment = row.comment,
                                canReply = controller.showsCompose,
                                imageUrl = imageUrl,
                                onReply = { controller.setReply(ReplyTarget(row.comment, null, row.comment.author)) },
                                onLike = { controller.toggleLike(row.comment.id) },
                                onImage = { images, i -> gallery = GalleryRequest(images.map(imageUrl), i) },
                                onMenu = { at -> menu = MenuRequest(row.comment, null, at) },
                            )
                            is CommentRow.Reply -> {
                                val parent = controller.thread.items.firstOrNull { it.id == row.parentId }
                                ReplyCommentRow(
                                    reply = row.reply,
                                    canReply = controller.showsCompose,
                                    imageUrl = imageUrl,
                                    onReply = { parent?.let { controller.setReply(ReplyTarget(it, row.reply.id.ifEmpty { null }, row.reply.author)) } },
                                    onLike = { controller.toggleReplyLike(row.parentId, row.reply.id) },
                                    onImage = { images, i -> gallery = GalleryRequest(images.map(imageUrl), i) },
                                    onMenu = { at -> parent?.let { menu = MenuRequest(it, row.reply, at) } },
                                )
                            }
                            is CommentRow.Controls -> ReplyControlsRow(
                                row = row,
                                onExpand = { controller.expandReplies(row.parentId) },
                                onCollapse = { collapse(row.parentId) },
                                onVerify = row.verify?.let { challenge ->
                                    onVerify?.let { start ->
                                        { start(controller.target.mode, challenge) { controller.expandReplies(row.parentId) } }
                                    }
                                },
                            )
                        }
                    }
                    if (thread.loading && thread.loadedOnce) item(key = "paging") {
                        PhoneText(
                            "加载中…",
                            Modifier.fillMaxWidth().padding(16.dp),
                            style = PhoneTypography.meta,
                            color = tokens.textTertiary,
                            textAlign = androidx.compose.ui.text.style.TextAlign.Center,
                        )
                    }
                }
            }
        }
        if (shownDanmaku == null) ComposeBar(
            controller = controller,
            emotePanel = emotePanel,
            inputFocus = inputFocus,
            inlineMode = inlineMode,
            onToggleEmotes = {
                if (controller.emotes.isEmpty()) {
                    Toast.makeText(context, "当前平台暂无表情包", Toast.LENGTH_SHORT).show()
                } else if (emotePanel) {
                    emotePanel = false
                    runCatching { inputFocus.requestFocus() }
                    keyboard?.show()
                } else {
                    keyboard?.hide()
                    emotePanel = true
                }
            },
            onSend = { if (controller.post()) dismissKeyboard() },
        )
        if (shownDanmaku == null && emotePanel && controller.emotes.isNotEmpty()) {
            EmoteKeyboard(
                packages = controller.emotes,
                imageUrl = imageUrl,
                onInsert = controller::insertEmote,
                onDelete = controller::deleteBackward,
            )
        }
    }

    menu?.let { request ->
        val density = LocalDensity.current
        Popup(
            offset = with(density) { IntOffset(request.at.x.toInt(), request.at.y.toInt()) },
            onDismissRequest = { menu = null },
            properties = PopupProperties(focusable = true),
        ) {
            Column(
                Modifier.width(168.dp).clip(RoundedCornerShape(12.dp)).background(tokens.surfaceElevated)
                    .border(1.dp, tokens.hairlineStrong, RoundedCornerShape(12.dp)),
            ) {
                val text = request.reply?.text ?: request.comment.text
                MenuItem("复制") {
                    copyToClipboard(context, text, "已复制评论")
                    menu = null
                }
                if (controller.showsCompose) MenuItem("回复") {
                    val reply = request.reply
                    controller.setReply(
                        if (reply == null) ReplyTarget(request.comment, null, request.comment.author)
                        else ReplyTarget(request.comment, reply.id.ifEmpty { null }, reply.author),
                    )
                    menu = null
                }
                MenuItem("复制全部评论") {
                    val loaded = controller.displayed
                    copyToClipboard(context, formatCommentsForCopy(loaded, controller.thread.collapsed), "已复制已加载的 ${loaded.size} 条评论")
                    menu = null
                }
            }
        }
    }

    gallery?.let { request ->
        Dialog(
            onDismissRequest = { gallery = null },
            properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
        ) {
            PhoneImageGallery(request.images, request.index, core, onDismiss = { gallery = null }, returnLabel = "返回评论")
        }
    }
}

@Composable
private fun MenuItem(label: String, onClick: () -> Unit) {
    PhoneText(
        label,
        Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onClick).padding(horizontal = 16.dp, vertical = 12.dp),
        style = PhoneTypography.label,
    )
}

@Composable
private fun SortLinesIcon(tint: Color, modifier: Modifier = Modifier) {
    Canvas(modifier.size(14.dp)) {
        val stroke = 1.4.dp.toPx()
        val w = size.width
        val ys = floatArrayOf(size.height * 0.24f, size.height * 0.50f, size.height * 0.76f)
        val fracs = floatArrayOf(0.92f, 0.64f, 0.36f)
        for (i in 0..2) {
            val half = w * fracs[i] / 2f
            val cx = w / 2f
            drawLine(tint, Offset(cx - half, ys[i]), Offset(cx + half, ys[i]), strokeWidth = stroke, cap = StrokeCap.Round)
        }
    }
}

@Composable
private fun SmileyIcon(tint: Color, modifier: Modifier = Modifier) {
    Canvas(modifier.size(23.dp)) {
        val stroke = 1.6.dp.toPx()
        val r = size.minDimension / 2f - stroke
        val c = Offset(size.width / 2f, size.height / 2f)
        drawCircle(tint, radius = r, center = c, style = Stroke(width = stroke))
        val eyeR = 1.35.dp.toPx()
        drawCircle(tint, radius = eyeR, center = Offset(c.x - r * 0.34f, c.y - r * 0.16f))
        drawCircle(tint, radius = eyeR, center = Offset(c.x + r * 0.34f, c.y - r * 0.16f))
        drawArc(
            color = tint,
            startAngle = 22f,
            sweepAngle = 136f,
            useCenter = false,
            topLeft = Offset(c.x - r * 0.48f, c.y - r * 0.30f),
            size = Size(r * 0.96f, r * 0.84f),
            style = Stroke(width = stroke, cap = StrokeCap.Round),
        )
    }
}

@Composable
private fun InlineCommentsHeader(controller: CommentsController) {
    val tokens = MyDouyinColors.current
    Row(
        Modifier.fillMaxWidth().padding(start = 16.dp, end = 12.dp, top = 12.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PhoneText(
            if (controller.sortByTime) "最新评论" else "热门评论",
            Modifier.weight(1f),
            style = PhoneTypography.label.copy(fontSize = 14.5.sp, fontWeight = FontWeight.SemiBold),
            color = tokens.textPrimary,
        )
        Row(
            Modifier.clip(CircleShape).clickable(role = Role.Button) { controller.toggleSort() }
                .semantics { contentDescription = if (controller.sortByTime) "按时间排序" else "按热度排序" }
                .padding(horizontal = 8.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            SortLinesIcon(tokens.textSecondary)
            PhoneText(if (controller.sortByTime) "按时间" else "按热度", style = PhoneTypography.meta.copy(fontSize = 12.5.sp), color = tokens.textSecondary)
        }
    }
}

@Composable
private fun CommentsHeader(
    controller: CommentsController,
    onClose: (() -> Unit)?,
    danmaku: DanmakuTab?,
    danmakuSelected: Boolean,
    onDanmakuSelected: (Boolean) -> Unit,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val target = controller.target
    val showComments = danmaku == null || !danmakuSelected
    val underline = target.hasEpisodeTab || danmaku != null
    Column(Modifier.fillMaxWidth()) {
        if (target.searchWord.isNotBlank()) {
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                PhoneText("大家都在搜：", style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
                PhoneText(target.searchWord, Modifier.weight(1f, fill = false), style = PhoneTypography.meta.copy(fontWeight = FontWeight.Medium), color = accent, maxLines = 1)
                PhoneIcon(PhoneIcons.Search, null, Modifier.size(12.dp), tint = accent)
            }
        }
        Row(
            Modifier.fillMaxWidth().height(44.dp).padding(start = 16.dp, end = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(18.dp),
        ) {
            ScopeTab(
                label = if (target.hasEpisodeTab) "剧评" else "评论",
                count = controller.countFor(CommentScope.SERIES),
                selected = showComments && controller.activeScope == CommentScope.SERIES,
                showUnderline = underline,
            ) {
                onDanmakuSelected(false)
                controller.selectScope(CommentScope.SERIES)
            }
            if (target.hasEpisodeTab) ScopeTab(
                label = "第${target.episodeNumber}集",
                count = controller.countFor(CommentScope.EPISODE),
                selected = showComments && controller.activeScope == CommentScope.EPISODE,
                showUnderline = true,
            ) {
                onDanmakuSelected(false)
                controller.selectScope(CommentScope.EPISODE)
            }
            if (danmaku != null) ScopeTab(
                label = "弹幕",
                count = danmaku.items.size.toLong(),
                selected = danmakuSelected,
                showUnderline = true,
            ) { onDanmakuSelected(true) }
            Spacer(Modifier.weight(1f))
            if (showComments) Row(
                Modifier.clip(CircleShape).clickable(role = Role.Button) { controller.toggleSort() }
                    .semantics { contentDescription = if (controller.sortByTime) "按时间排序" else "按热度排序" }
                    .padding(horizontal = 8.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(3.dp),
            ) {
                SortLinesIcon(tokens.textSecondary)
                PhoneText(if (controller.sortByTime) "按时间" else "按热度", style = PhoneTypography.meta.copy(fontSize = 12.5.sp), color = tokens.textSecondary)
            }
            if (onClose != null) Box(
                Modifier.size(28.dp).clip(CircleShape).background(tokens.well)
                    .semantics { contentDescription = "关闭评论" }
                    .clickable(role = Role.Button, onClick = onClose),
                contentAlignment = Alignment.Center,
            ) {
                PhoneIcon(PhoneIcons.Close, null, Modifier.size(14.dp), tint = tokens.textSecondary)
            }
        }
    }
}

/** The 弹幕 tab's body: each line at its time, tapped to seek there, or why there are none yet. */
@Composable
private fun BoxScope.DanmakuList(tab: DanmakuTab) {
    val tokens = MyDouyinColors.current
    if (tab.items.isEmpty()) {
        PhoneText(
            if (tab.loading) "正在加载弹幕…" else tab.emptyText,
            Modifier.align(Alignment.Center),
            style = PhoneTypography.caption,
            color = tokens.textTertiary,
        )
        return
    }
    LazyColumn(Modifier.fillMaxSize()) {
        itemsIndexed(tab.items) { _, item ->
            Row(
                Modifier.fillMaxWidth().clickable(role = Role.Button) { tab.onSeek((item.timeSec * 1000).toLong()) }
                    .padding(horizontal = 16.dp, vertical = 9.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                PhoneText(
                    formatTime(item.timeSec.toLong()),
                    style = PhoneTypography.meta.copy(fontFeatureSettings = "tnum"),
                    color = tokens.textTertiary,
                    maxLines = 1,
                )
                PhoneText(item.text, Modifier.weight(1f), style = PhoneTypography.body, color = tokens.textPrimary, maxLines = 3)
            }
        }
        item(key = "hint") {
            PhoneText(
                "点击任意弹幕可跳转到对应时间",
                Modifier.fillMaxWidth().padding(16.dp),
                style = PhoneTypography.meta,
                color = tokens.textTertiary,
                textAlign = androidx.compose.ui.text.style.TextAlign.Center,
            )
        }
    }
}

@Composable
private fun ScopeTab(label: String, count: Long, selected: Boolean, showUnderline: Boolean, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    val ink = if (selected) tokens.textPrimary else tokens.textSecondary
    Column(
        Modifier.semantics { this.selected = selected }.clickable(role = Role.Tab, onClick = onClick),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        PhoneText(
            if (count > 0) "$label ${compactCount(count)}" else label,
            style = PhoneTypography.label.copy(fontSize = 15.5.sp, fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium),
            color = ink,
            maxLines = 1,
        )
        if (showUnderline) Box(
            Modifier.padding(top = 4.dp).size(width = 18.dp, height = 2.5.dp).clip(CircleShape)
                .background(if (selected) tokens.textPrimary else Color.Transparent),
        )
    }
}

@Composable
private fun CommentBadge(comment: Comment) {
    val accent = LocalAccent.current
    val tokens = MyDouyinColors.current
    val (text, fill, ink) = when {
        comment.isAuthor -> Triple("作者", LikeRed, Color.White)
        comment.pinned -> Triple("置顶", accent.copy(alpha = 0.14f), accent)
        comment.score.isNotBlank() -> {
            val clean = comment.score.trim()
            Triple(if (clean.endsWith("分")) "★ $clean" else "★ ${clean}分", ScoreAmber.copy(alpha = 0.14f), if (tokens.isDark) Color(0xFFFBBF24) else Color(0xFFB45309))
        }
        else -> return
    }
    PhoneText(
        text,
        Modifier.clip(RoundedCornerShape(4.dp)).background(fill).padding(horizontal = 5.dp, vertical = 1.dp),
        style = PhoneTypography.badge.copy(fontSize = 10.sp),
        color = ink,
        maxLines = 1,
    )
}

@Composable
private fun HeartCount(liked: Boolean, count: Long, iconSize: androidx.compose.ui.unit.Dp, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    val haptics = rememberPhoneHaptics()
    Row(
        Modifier.clip(CircleShape)
            .semantics {
                contentDescription = if (liked) "取消点赞评论" else "点赞评论"
                selected = liked
            }
            .clickable(role = Role.Button) {
                haptics.tap()
                onClick()
            }
            .padding(horizontal = 6.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        PhoneIcon(if (liked) PhoneIcons.HeartFilled else PhoneIcons.Heart, null, Modifier.size(iconSize), tint = if (liked) LikeRed else tokens.textTertiary)
        if (count > 0) PhoneText(
            compactCount(count),
            style = PhoneTypography.meta.copy(fontFeatureSettings = "tnum"),
            color = if (liked) LikeRed else tokens.textSecondary,
        )
    }
}

// Keyed on Unit, reading the latest callbacks, so a recomposition of the row never restarts a press in flight.
@Composable
private fun Modifier.commentGestures(onTap: () -> Unit, onMenu: (Offset) -> Unit): Modifier {
    val tap by rememberUpdatedState(onTap)
    val menu by rememberUpdatedState(onMenu)
    return pointerInput(Unit) {
        detectTapGestures(
            onTap = { tap() },
            onLongPress = { at -> menu(at) },
        )
    }
}

@Composable
private fun RootCommentRow(
    comment: Comment,
    canReply: Boolean,
    imageUrl: (String) -> String,
    onReply: () -> Unit,
    onLike: () -> Unit,
    onImage: (List<String>, Int) -> Unit,
    onMenu: (Offset) -> Unit,
) {
    val tokens = MyDouyinColors.current
    Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 14.dp, bottom = 6.dp)) {
        AvatarBadgeView(comment.author, url = imageUrl(comment.avatar), size = 36.dp)
        Column(Modifier.padding(start = 10.dp).weight(1f).commentGestures(onTap = { if (canReply) onReply() }, onMenu = onMenu)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                PhoneText(comment.author, Modifier.weight(1f, fill = false), style = PhoneTypography.meta.copy(fontSize = 13.sp, fontWeight = FontWeight.Medium), color = tokens.textSecondary, maxLines = 1)
                CommentBadge(comment)
            }
            if (comment.text.isNotEmpty() || comment.segments.isNotEmpty()) {
                CommentRichText(
                    comment.text, comment.segments,
                    style = PhoneTypography.body.copy(fontSize = 15.sp, lineHeight = 22.sp),
                    color = tokens.textPrimary,
                    imageUrl = imageUrl,
                    modifier = Modifier.padding(top = 4.dp),
                )
            }
            if (comment.images.isNotEmpty()) CommentPictures(comment.images, imageUrl, Modifier.padding(top = 8.dp)) { onImage(comment.images, it) }
            MetaRow(listOf(douyinCommentTime(comment.timeText), comment.location), canReply, Modifier.padding(top = 6.dp)) {
                HeartCount(comment.liked, comment.likeCount, 14.dp, onLike)
            }
        }
    }
}

@Composable
private fun ReplyCommentRow(
    reply: CommentReply,
    canReply: Boolean,
    imageUrl: (String) -> String,
    onReply: () -> Unit,
    onLike: () -> Unit,
    onImage: (List<String>, Int) -> Unit,
    onMenu: (Offset) -> Unit,
) {
    val tokens = MyDouyinColors.current
    Row(Modifier.fillMaxWidth().padding(start = 62.dp, end = 16.dp, top = 6.dp, bottom = 4.dp)) {
        AvatarBadgeView(reply.author, url = imageUrl(reply.avatar), size = 22.dp)
        Column(Modifier.padding(start = 8.dp).weight(1f).commentGestures(onTap = { if (canReply) onReply() }, onMenu = onMenu)) {
            val nameStyle = PhoneTypography.meta.copy(fontSize = 12.5.sp, fontWeight = FontWeight.Medium)
            Row(verticalAlignment = Alignment.CenterVertically) {
                PhoneText(reply.author, Modifier.weight(1f, fill = false), style = nameStyle, color = tokens.textSecondary, maxLines = 1)
                if (reply.replyTo.isNotEmpty()) {
                    PhoneText(" ▶ ", style = nameStyle.copy(fontSize = 8.sp), color = tokens.textTertiary, maxLines = 1)
                    PhoneText(reply.replyTo, Modifier.weight(1f, fill = false), style = nameStyle, color = tokens.textSecondary, maxLines = 1)
                }
            }
            if (reply.text.isNotEmpty() || reply.segments.isNotEmpty()) {
                CommentRichText(
                    reply.text, reply.segments,
                    style = PhoneTypography.body.copy(fontSize = 14.5.sp, lineHeight = 21.sp),
                    color = tokens.textPrimary,
                    imageUrl = imageUrl,
                    modifier = Modifier.padding(top = 2.dp),
                )
            }
            if (reply.images.isNotEmpty()) {
                Row(Modifier.padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    reply.images.take(3).forEachIndexed { i, url ->
                        PictureCell(imageUrl(url), "评论图片 ${i + 1} / ${reply.images.size}", Modifier.size(72.dp)) { onImage(reply.images, i) }
                    }
                }
            }
            MetaRow(listOf(douyinCommentTime(reply.timeText), reply.location), canReply, Modifier.padding(top = 4.dp)) {
                HeartCount(reply.liked, reply.likeCount, 12.5.dp, onLike)
            }
        }
    }
}

@Composable
private fun MetaRow(parts: List<String>, canReply: Boolean, modifier: Modifier = Modifier, trailing: @Composable () -> Unit) {
    val tokens = MyDouyinColors.current
    Row(modifier.fillMaxWidth().heightIn(min = 24.dp), verticalAlignment = Alignment.CenterVertically) {
        val meta = parts.filter { it.isNotBlank() }.joinToString(" · ")
        if (meta.isNotEmpty()) PhoneText(meta, style = PhoneTypography.meta.copy(fontSize = 12.sp), color = tokens.textTertiary, maxLines = 1)
        // A label, not a button: the whole comment already replies on tap, and a small clickable here gets
        // its touch area grown to 48dp, over the comment's last line, swallowing long presses there.
        if (canReply) PhoneText(
            "回复",
            Modifier.padding(start = if (meta.isNotEmpty()) 12.dp else 0.dp, end = 6.dp, top = 2.dp, bottom = 2.dp),
            style = PhoneTypography.meta.copy(fontSize = 12.sp, fontWeight = FontWeight.Medium),
            color = tokens.textSecondary,
        )
        Spacer(Modifier.weight(1f))
        trailing()
    }
}

@Composable
private fun ReplyControlsRow(
    row: CommentRow.Controls,
    onExpand: () -> Unit,
    onCollapse: () -> Unit,
    onVerify: (() -> Unit)? = null,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    Row(
        Modifier.fillMaxWidth().padding(start = 62.dp, end = 16.dp, top = 2.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Box(Modifier.width(18.dp).height(1.dp).background(tokens.textTertiary.copy(alpha = 0.35f)))
        val style = PhoneTypography.meta.copy(fontSize = 12.5.sp, fontWeight = FontWeight.Medium)
        if (onVerify != null) {
            PhoneText(
                "去验证",
                Modifier
                    .clip(CircleShape)
                    .background(accent.copy(alpha = 0.14f))
                    .clickable(role = Role.Button, onClick = onVerify)
                    .padding(horizontal = 10.dp, vertical = 3.dp),
                style = style,
                color = accent,
            )
        } else {
            row.expandLabel?.let { label ->
                val loading = label.startsWith("加载")
                ChevronLabel(label, !loading, up = false, style, Modifier.clickable(enabled = !loading, role = Role.Button, onClick = onExpand).padding(vertical = 2.dp))
            }
        }
        if (row.canCollapse) ChevronLabel(
            "收起", true, up = true, style,
            Modifier.padding(start = if (row.expandLabel != null || onVerify != null) 8.dp else 0.dp).clickable(role = Role.Button, onClick = onCollapse).padding(vertical = 2.dp),
        )
    }
}

@Composable
private fun ChevronLabel(label: String, chevron: Boolean, up: Boolean, style: androidx.compose.ui.text.TextStyle, modifier: Modifier) {
    val tokens = MyDouyinColors.current
    Row(modifier, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(3.dp)) {
        PhoneText(label, style = style, color = tokens.textSecondary)
        if (chevron) {
            PhoneIcon(PhoneIcons.ChevronDown, null, Modifier.size(11.dp).graphicsLayer { rotationZ = if (up) 180f else 0f }, tint = tokens.textSecondary)
        }
    }
}

/** Up to 3 pictures in a row; more go in a 3×3 grid whose ninth cell counts the rest. */
@Composable
private fun CommentPictures(images: List<String>, imageUrl: (String) -> String, modifier: Modifier, onOpen: (Int) -> Unit) {
    BoxWithConstraints(modifier.fillMaxWidth()) {
        val gap = 6.dp
        val side = minOf((maxWidth - gap * 2) / 3, 112.dp)
        val shown = images.take(9)
        Column(verticalArrangement = Arrangement.spacedBy(gap)) {
            shown.chunked(3).forEachIndexed { rowIndex, chunk ->
                Row(horizontalArrangement = Arrangement.spacedBy(gap)) {
                    chunk.forEachIndexed { col, url ->
                        val index = rowIndex * 3 + col
                        val extra = if (index == 8 && images.size > 9) images.size - 9 else 0
                        PictureCell(imageUrl(url), "评论图片 ${index + 1} / ${images.size}", Modifier.size(side), extra) { onOpen(index) }
                    }
                }
            }
        }
    }
}

@Composable
private fun PictureCell(url: String, description: String, modifier: Modifier, extra: Int = 0, onClick: () -> Unit) {
    val loader = LocalImageLoader.current
    val tokens = MyDouyinColors.current
    Box(
        modifier.clip(RoundedCornerShape(8.dp)).background(tokens.surfaceElevated)
            .semantics { contentDescription = description }
            .clickable(role = Role.Image, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        if (loader != null && url.isNotBlank()) {
            AsyncImage(model = url, imageLoader = loader, contentDescription = null, contentScale = ContentScale.Crop, modifier = Modifier.fillMaxSize())
        }
        if (extra > 0) {
            Box(Modifier.fillMaxSize().background(Color(0x8C000000)), contentAlignment = Alignment.Center) {
                PhoneText("+$extra", style = PhoneTypography.sectionTitle, color = Color.White)
            }
        }
    }
}

@Composable
private fun ComposeBar(
    controller: CommentsController,
    emotePanel: Boolean,
    inputFocus: FocusRequester,
    inlineMode: Boolean,
    onToggleEmotes: () -> Unit,
    onSend: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val barBg = if (inlineMode && !tokens.isDark) tokens.surface else tokens.surfacePopover
    PhoneHairlineDivider(Modifier)
    if (!controller.showsCompose) {
        PhoneText(
            "当前平台暂不支持发表评论",
            Modifier.fillMaxWidth().background(barBg).padding(14.dp),
            style = PhoneTypography.meta,
            color = tokens.textTertiary,
            textAlign = androidx.compose.ui.text.style.TextAlign.Center,
        )
        return
    }
    Column(Modifier.fillMaxWidth().background(barBg).padding(horizontal = 14.dp, vertical = 8.dp)) {
        controller.replyTarget?.let { target ->
            Row(
                Modifier.padding(bottom = 6.dp).clip(CircleShape).background(tokens.well).padding(start = 10.dp, end = 4.dp, top = 3.dp, bottom = 3.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PhoneText("回复 @${target.recipient}", Modifier.weight(1f, fill = false), style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1)
                Box(
                    Modifier.size(22.dp).clip(CircleShape).semantics { contentDescription = "取消回复" }
                        .clickable(role = Role.Button) { controller.setReply(null) },
                    contentAlignment = Alignment.Center,
                ) { PhoneIcon(PhoneIcons.Close, null, Modifier.size(11.dp), tint = tokens.textTertiary) }
            }
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(
                Modifier.weight(1f).heightIn(min = 38.dp).clip(RoundedCornerShape(19.dp)).background(tokens.well)
                    .padding(horizontal = 14.dp, vertical = 9.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                if (controller.draft.text.isEmpty()) {
                    PhoneText(
                        controller.replyTarget?.let { "回复 @${it.recipient}…" } ?: "发一条友善的评论",
                        style = PhoneTypography.body.copy(fontSize = 14.sp),
                        color = tokens.textTertiary,
                        maxLines = 1,
                    )
                }
                BasicTextField(
                    value = controller.draft,
                    onValueChange = { controller.draft = it },
                    enabled = !controller.posting,
                    textStyle = PhoneTypography.body.copy(fontSize = 14.sp, color = tokens.textPrimary),
                    cursorBrush = SolidColor(accent),
                    maxLines = 4,
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                    keyboardActions = KeyboardActions(onSend = { onSend() }),
                    modifier = Modifier.fillMaxWidth().focusRequester(inputFocus).semantics { contentDescription = "评论输入框" },
                )
            }
            Box(
                Modifier.size(34.dp).clip(CircleShape)
                    .semantics { contentDescription = if (emotePanel) "切换键盘" else "表情" }
                    .clickable(role = Role.Button, onClick = onToggleEmotes),
                contentAlignment = Alignment.Center,
            ) {
                if (emotePanel) PhoneText("⌨", style = PhoneTypography.label.copy(fontSize = 18.sp), color = tokens.textSecondary)
                else SmileyIcon(tokens.textSecondary)
            }
            if (controller.draft.text.isNotBlank() || controller.posting) {
                PhoneText(
                    if (controller.posting) "发送中" else "发送",
                    Modifier.clip(CircleShape).background(if (controller.target.mode == Mode.DOUYIN) LikeRed else accent)
                        .clickable(enabled = !controller.posting, role = Role.Button, onClick = onSend)
                        .padding(horizontal = 14.dp, vertical = 8.dp),
                    style = PhoneTypography.label.copy(fontWeight = FontWeight.SemiBold),
                    color = Color.White,
                )
            }
        }
    }
}

/** The emote keyboard: the open tab's grid over a tab strip and a whole-emote delete key. */
@Composable
internal fun EmoteKeyboard(
    packages: List<EmotePackage>,
    imageUrl: (String) -> String,
    onInsert: (String) -> Unit,
    onDelete: () -> Unit,
) {
    val tokens = MyDouyinColors.current
    val loader = LocalImageLoader.current
    var selected by remember(packages) { mutableIntStateOf(0) }
    val pkg = packages.getOrNull(selected) ?: return
    Column(Modifier.fillMaxWidth().height(268.dp).background(tokens.surface)) {
        val large = pkg.isLargeStickerPackage()
        LazyVerticalGrid(
            columns = GridCells.Fixed(pkg.gridColumns()),
            modifier = Modifier.weight(1f).fillMaxWidth().padding(horizontal = 10.dp),
        ) {
            items(pkg.emotes, key = { it.text + it.url }) { emote: Emote ->
                Box(
                    Modifier.height(if (pkg.text) 38.dp else if (large) 60.dp else 46.dp)
                        .semantics { contentDescription = emote.text }
                        .clickable(role = Role.Button) { onInsert(emote.text) },
                    contentAlignment = Alignment.Center,
                ) {
                    if (pkg.text || emote.url.isBlank() || loader == null) {
                        PhoneText(emote.text, style = PhoneTypography.caption, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    } else {
                        AsyncImage(
                            model = imageUrl(emote.url),
                            imageLoader = loader,
                            contentDescription = null,
                            modifier = Modifier.size(if (large) 46.dp else 30.dp),
                        )
                    }
                }
            }
        }
        Row(Modifier.fillMaxWidth().height(44.dp).background(tokens.surfaceElevated), verticalAlignment = Alignment.CenterVertically) {
            LazyRow(Modifier.weight(1f).padding(start = 6.dp), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                itemsIndexed(packages) { index, p ->
                    Box(
                        Modifier.height(34.dp).clip(RoundedCornerShape(8.dp))
                            .background(if (index == selected) tokens.textTertiary.copy(alpha = 0.18f) else Color.Transparent)
                            .semantics {
                                contentDescription = p.title
                                this.selected = index == selected
                            }
                            .clickable(role = Role.Tab) { selected = index }
                            .padding(horizontal = 8.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        if (!p.text && p.icon.isNotBlank() && loader != null) {
                            AsyncImage(model = imageUrl(p.icon), imageLoader = loader, contentDescription = null, modifier = Modifier.size(26.dp).aspectRatio(1f))
                        } else {
                            PhoneText(p.title, style = PhoneTypography.meta, color = tokens.textSecondary, maxLines = 1)
                        }
                    }
                }
            }
            Box(
                Modifier.size(48.dp, 44.dp).semantics { contentDescription = "删除" }.clickable(role = Role.Button, onClick = onDelete),
                contentAlignment = Alignment.Center,
            ) {
                PhoneText("⌫", style = PhoneTypography.label.copy(fontSize = 18.sp), color = tokens.textSecondary)
            }
        }
    }
}
