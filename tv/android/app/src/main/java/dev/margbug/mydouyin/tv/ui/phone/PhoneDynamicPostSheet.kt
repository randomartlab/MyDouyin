package dev.margbug.mydouyin.tv.ui.phone

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import androidx.activity.compose.BackHandler
import androidx.compose.animation.core.Animatable
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withLink
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import coil3.compose.AsyncImage
import dev.margbug.mydouyin.tv.core.PostBlock
import dev.margbug.mydouyin.tv.image.downloadImages
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.DynamicPostContent
import dev.margbug.mydouyin.tv.ui.LocalImageLoader
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.parseDynamicPost
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import kotlinx.coroutines.launch

/** Columns of the phone image grid: one picture alone, two or four in pairs, otherwise threes. */
internal fun dynamicImageGridColumns(count: Int): Int = when (count) {
    0, 1 -> 1
    2, 4 -> 2
    else -> 3
}

/** The address a shared dynamic opens: its own link, else its page on t.bilibili.com. */
internal fun dynamicShareUrl(post: DynamicPostContent): String =
    post.link.ifBlank { if (post.dynamicId.isNotBlank()) "https://t.bilibili.com/${post.dynamicId}" else "" }

/** Everything the post says, in reading order, for 复制文字. */
internal fun dynamicPlainText(post: DynamicPostContent): String = buildList {
    if (post.topic.isNotBlank()) add("#${post.topic}#")
    if (post.isForward) {
        if (post.forwardText.isNotBlank()) add(post.forwardText)
        val orig = post.origText.ifBlank { post.origTitle }
        if (orig.isNotBlank()) add(if (post.origAuthor.isNotBlank()) "@${post.origAuthor}：$orig" else orig)
    } else {
        if (post.postTitle.isNotBlank() && post.postTitle != post.text) add(post.postTitle)
        post.text.ifBlank { post.postTitle }.takeIf { it.isNotBlank() }?.let(::add)
    }
}.joinToString("\n")

/** Phone page for a Bilibili dynamic: author, text, forwarded post, article body and pictures. */
@Composable
internal fun PhoneDynamicPostSheet(vm: AppViewModel) {
    val ui = vm.dynamicPost ?: return
    val post = remember(ui.card) { parseDynamicPost(ui.card) }
    val body = ui.body
    val images = body?.images ?: remember(post, vm.client) {
        post.allImages.map { vm.imageUrl(it, ui.card.source) }.filter { it.isNotBlank() }
    }
    val tokens = MyDouyinColors.current
    val context = LocalContext.current
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()
    val list = rememberLazyListState()
    val drag = remember { Animatable(0f) }
    val dismissPx = with(density) { 120.dp.toPx() }
    val openImage = { index: Int ->
        vm.selectDynamicPostImage(index, images.size)
        vm.setDynamicPostFullscreen(true)
    }

    BackHandler(onBack = vm::closeDynamicPost)

    Box(Modifier.fillMaxSize()) {
        Column(
            Modifier
                .fillMaxSize()
                .graphicsLayer { translationY = drag.value }
                .background(tokens.canvas)
                .pointerInput(Unit) { detectTapGestures {} },
        ) {
            Row(
                Modifier
                    .fillMaxWidth()
                    .background(tokens.headerFrosted)
                    .statusBarsPadding()
                    .pointerInput(Unit) {
                        detectVerticalDragGestures(
                            onVerticalDrag = { change, dy ->
                                change.consume()
                                scope.launch { drag.snapTo((drag.value + dy).coerceAtLeast(0f)) }
                            },
                            onDragEnd = {
                                if (drag.value > dismissPx) vm.closeDynamicPost() else scope.launch { drag.animateTo(0f) }
                            },
                            onDragCancel = { scope.launch { drag.animateTo(0f) } },
                        )
                    }
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                PhoneIconButton(PhoneIcons.ChevronDown, "关闭", vm::closeDynamicPost)
                Text(
                    post.kindLabel,
                    style = MaterialTheme.typography.titleSmall.copy(fontSize = 16.sp, fontWeight = FontWeight.SemiBold),
                    color = tokens.textPrimary,
                    modifier = Modifier.weight(1f),
                )
                val shareUrl = dynamicShareUrl(post)
                if (shareUrl.isNotEmpty()) {
                    PhoneIconButton(PhoneIcons.Share, "分享动态", { shareText(context, shareUrl) })
                }
            }

            LazyColumn(
                state = list,
                modifier = Modifier.weight(1f).fillMaxWidth(),
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 14.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                item("author") { AuthorRow(vm, post) }
                if (images.size > 1) {
                    item("save-all") {
                        PhoneSecondaryButton(
                            "保存全部 ${images.size} 张图片",
                            { vm.downloadImages(images) },
                            leadingIcon = PhoneIcons.Download,
                        )
                    }
                }
                item("text") { PostText(post, articleTitle = body?.title) }
                if (body != null) {
                    itemsIndexed(body.blocks, contentType = { _, block -> block.kind }) { _, block ->
                        if (block.kind == "image") {
                            val index = block.imageIndex
                            if (index !in images.indices) return@itemsIndexed
                            PostImage(
                                url = images[index],
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .aspectRatio(block.ratio.takeIf { it > 0 } ?: 1f)
                                    .semantics { contentDescription = "正文图片 ${index + 1}/${images.size}" },
                                onClick = { openImage(index) },
                            )
                        } else {
                            ArticleBlock(block)
                        }
                    }
                } else if (images.isNotEmpty()) {
                    item("grid") { ImageGrid(images, openImage) }
                }
                item("actions") {
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.padding(top = 4.dp)) {
                        if (post.origBvid.isNotEmpty()) {
                            PhonePrimaryButton(
                                "播放视频",
                                { vm.openDynamicLinkedVideo(post.origBvid, post.origTitle, post.origCover) },
                                leadingIcon = PhoneIcons.Play,
                                height = 38.dp,
                            )
                        }
                        val plain = remember(post, body) {
                            if (body == null) dynamicPlainText(post) else buildList {
                                if (post.topic.isNotBlank()) add("#${post.topic}#")
                                if (post.isForward) {
                                    add(post.forwardText)
                                    if (post.origAuthor.isNotBlank()) add("@${post.origAuthor}")
                                }
                                add(body.title)
                                body.blocks.forEach { block -> add(block.runs.joinToString("") { it.text }) }
                            }.filter { it.isNotBlank() }.joinToString("\n")
                        }
                        if (plain.isNotEmpty()) {
                            PhoneSecondaryButton("复制文字", {
                                copyText(context, plain)
                                vm.showToast("已复制动态文字")
                            })
                        }
                    }
                }
                item("bottom") { Spacer(Modifier.navigationBarsPadding()) }
            }
        }

        if (ui.fullscreenImage && images.isNotEmpty()) {
            PhoneImageGallery(
                images = images,
                initialIndex = ui.selectedImageIndex.coerceIn(0, images.lastIndex),
                onDismiss = { vm.setDynamicPostFullscreen(false) },
                core = vm.client,
                onPageChange = { vm.selectDynamicPostImage(it, images.size) },
                onSaveImages = { vm.downloadImages(it) },
            )
        }
    }
}

@Composable
private fun AuthorRow(vm: AppViewModel, post: DynamicPostContent) {
    val tokens = MyDouyinColors.current
    val ui = vm.dynamicPost ?: return
    val avatar = remember(post.authorAvatar, vm.client) { vm.imageUrl(post.authorAvatar, ui.card.source) }
    val openCreator = post.authorId.takeIf { it.isNotEmpty() }?.let { id ->
        {
            vm.closeDynamicPost()
            vm.openCreator(ui.card.source, id, name = post.author, avatar = post.authorAvatar)
        }
    }
    Row(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .then(if (openCreator != null) Modifier.clickable(role = Role.Button, onClick = openCreator) else Modifier)
            .padding(vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Box(
            Modifier.size(44.dp).clip(CircleShape).background(LocalAccent.current.copy(alpha = 0.22f)),
            contentAlignment = Alignment.Center,
        ) {
            Text(post.author.take(1).ifEmpty { "B" }, color = tokens.textPrimary, fontWeight = FontWeight.Bold)
            val loader = LocalImageLoader.current
            if (avatar.isNotBlank() && loader != null) {
                AsyncImage(
                    model = avatar,
                    contentDescription = null,
                    imageLoader = loader,
                    modifier = Modifier.fillMaxSize(),
                    contentScale = ContentScale.Crop,
                )
            }
        }
        Column(Modifier.weight(1f)) {
            Text(
                post.author.ifEmpty { "哔哩哔哩动态" },
                style = MaterialTheme.typography.titleSmall.copy(fontSize = 15.sp, fontWeight = FontWeight.SemiBold),
                color = tokens.textPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (post.pubTime.isNotEmpty()) {
                Text(post.pubTime, style = MaterialTheme.typography.labelSmall.copy(fontSize = 12.sp), color = tokens.textSecondary)
            }
        }
        if (openCreator != null) {
            androidx.compose.foundation.Image(
                PhoneIcons.ChevronRight,
                contentDescription = null,
                modifier = Modifier.size(18.dp),
                colorFilter = androidx.compose.ui.graphics.ColorFilter.tint(tokens.textTertiary),
            )
        }
    }
}

@Composable
private fun PostText(post: DynamicPostContent, articleTitle: String?) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val bodyStyle = MaterialTheme.typography.bodyLarge.copy(fontSize = 16.sp, lineHeight = 25.sp)
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        if (post.topic.isNotEmpty()) {
            Text(
                "#${post.topic}#",
                style = MaterialTheme.typography.labelMedium.copy(fontSize = 13.sp),
                color = accent,
                modifier = Modifier.clip(CircleShape).background(accent.copy(alpha = 0.13f)).padding(horizontal = 10.dp, vertical = 4.dp),
            )
        }
        if (post.isForward) {
            if (post.forwardText.isNotEmpty()) SelectionContainer { Text(post.forwardText, style = bodyStyle, color = tokens.textPrimary) }
            Column(
                Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(tokens.well)
                    .border(1.dp, tokens.hairline, RoundedCornerShape(14.dp))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                if (post.origAuthor.isNotEmpty()) {
                    Text("@${post.origAuthor}", style = MaterialTheme.typography.titleSmall.copy(fontSize = 14.sp), fontWeight = FontWeight.SemiBold, color = accent)
                }
                val title = articleTitle?.takeIf { it.isNotBlank() } ?: post.origTitle.takeIf { it.isNotEmpty() && it != post.origText }
                if (title != null) {
                    Text(title, style = MaterialTheme.typography.titleMedium.copy(fontSize = 17.sp), fontWeight = FontWeight.SemiBold, color = tokens.textPrimary)
                }
                // An article body below replaces the original's short summary.
                val origBody = post.origText.ifEmpty { post.origTitle }
                if (articleTitle == null && origBody.isNotEmpty()) {
                    SelectionContainer { Text(origBody, style = bodyStyle.copy(fontSize = 15.sp), color = tokens.textSecondary) }
                }
            }
        } else {
            val title = articleTitle?.takeIf { it.isNotBlank() } ?: post.postTitle.takeIf { it.isNotEmpty() && it != post.text }
            if (title != null) {
                Text(title, style = MaterialTheme.typography.titleMedium.copy(fontSize = 18.sp), fontWeight = FontWeight.SemiBold, color = tokens.textPrimary)
            }
            val text = post.text.ifEmpty { post.postTitle }
            if (articleTitle == null && text.isNotEmpty()) SelectionContainer { Text(text, style = bodyStyle, color = tokens.textPrimary) }
        }
    }
}

@Composable
private fun ArticleBlock(block: PostBlock) {
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val handler = LocalUriHandler.current
    val text = remember(block, accent, handler) {
        buildAnnotatedString {
            for (run in block.runs) {
                if (run.url.isBlank()) {
                    append(run.text)
                } else {
                    withLink(LinkAnnotation.Url(run.url, TextLinkStyles(SpanStyle(color = accent))) { runCatching { handler.openUri(run.url) } }) {
                        append(run.text)
                    }
                }
            }
        }
    }
    val style = when (block.kind) {
        "heading" -> MaterialTheme.typography.titleMedium.copy(fontSize = 18.sp, fontWeight = FontWeight.SemiBold)
        else -> MaterialTheme.typography.bodyLarge.copy(fontSize = 16.sp, lineHeight = 26.sp)
    }
    if (block.kind == "quote") {
        Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min).clip(RoundedCornerShape(8.dp)).background(tokens.well)) {
            Box(Modifier.width(3.dp).fillMaxHeight().background(accent.copy(alpha = 0.6f)))
            SelectionContainer { Text(text, style = style, color = tokens.textSecondary, modifier = Modifier.padding(12.dp)) }
        }
    } else {
        SelectionContainer { Text(text, style = style, color = tokens.textPrimary) }
    }
}

@Composable
private fun ImageGrid(images: List<String>, onOpen: (Int) -> Unit) {
    val columns = dynamicImageGridColumns(images.size)
    val shown = images.take(9)
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        shown.chunked(columns).forEachIndexed { row, urls ->
            Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                urls.forEachIndexed { col, url ->
                    val index = row * columns + col
                    PostImage(
                        url = url,
                        modifier = Modifier
                            .weight(1f)
                            .aspectRatio(if (columns == 1) 4f / 3f else 1f)
                            .semantics { contentDescription = "动态图片 ${index + 1}/${images.size}" },
                        onClick = { onOpen(index) },
                    )
                }
                repeat(columns - urls.size) { Spacer(Modifier.weight(1f)) }
            }
        }
    }
}

@Composable
private fun PostImage(url: String, modifier: Modifier, onClick: () -> Unit) {
    val loader = LocalImageLoader.current
    Box(
        modifier
            .clip(RoundedCornerShape(10.dp))
            .background(MyDouyinColors.current.well)
            .clickable(role = Role.Image, onClick = onClick),
    ) {
        if (url.isNotBlank() && loader != null) {
            AsyncImage(
                model = url,
                contentDescription = null,
                imageLoader = loader,
                modifier = Modifier.fillMaxSize(),
                contentScale = ContentScale.Crop,
                filterQuality = FilterQuality.High,
            )
        }
    }
}

private fun shareText(context: Context, text: String) {
    val send = Intent(Intent.ACTION_SEND).apply {
        type = "text/plain"
        putExtra(Intent.EXTRA_TEXT, text)
    }
    runCatching { context.startActivity(Intent.createChooser(send, "分享动态").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
}

private fun copyText(context: Context, text: String) {
    val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
    clipboard.setPrimaryClip(ClipData.newPlainText("动态", text))
}
