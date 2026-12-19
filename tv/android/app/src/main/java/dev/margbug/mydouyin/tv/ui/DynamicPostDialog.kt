package dev.margbug.mydouyin.tv.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.focusable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.focusRestorer
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import coil3.compose.AsyncImage
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.PostBlock
import dev.margbug.mydouyin.tv.core.authorAvatarUrl
import dev.margbug.mydouyin.tv.image.downloadImages
import dev.margbug.mydouyin.tv.ui.phone.PhoneDynamicPostSheet
import dev.margbug.mydouyin.tv.ui.phone.PhoneImageGallery
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import dev.margbug.mydouyin.tv.ui.theme.TvColors
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive

/** Parsed content of a Bilibili dynamic post carried in [MediaCard.extra]. */
internal data class DynamicPostContent(
    val dynamicId: String,
    val dynamicType: String,
    val author: String,
    val authorId: String,
    val authorAvatar: String,
    val pubTime: String,
    val postTitle: String,
    val text: String,
    val topic: String,
    val images: List<String>,
    val forwardText: String,
    val origAuthor: String,
    val origAuthorAvatar: String,
    val origTitle: String,
    val origText: String,
    val origImages: List<String>,
    val origBvid: String,
    val origCover: String,
    val link: String,
) {
    val isForward: Boolean get() = dynamicType == "forward"
    val allImages: List<String> get() = if (images.isNotEmpty()) images else origImages

    val kindLabel: String
        get() = when {
            isForward && allImages.isNotEmpty() -> "转发图文"
            isForward -> "转发动态"
            allImages.isNotEmpty() -> "图文动态"
            else -> "文字动态"
        }

    fun cardPreviewText(fallbackTitle: String): String {
        if (isForward) {
            val parts = buildList {
                if (forwardText.isNotBlank()) add(forwardText.trim())
                val origSummary = origText.ifBlank { origTitle }.trim()
                if (origSummary.isNotBlank()) {
                    add(if (origAuthor.isNotBlank()) "@$origAuthor：$origSummary" else origSummary)
                }
            }
            if (parts.isNotEmpty()) return parts.joinToString("\n")
        }
        return text.ifBlank { postTitle }.ifBlank { fallbackTitle }.trim()
    }
}

private fun JsonObject.stringField(key: String): String =
    this[key]?.jsonPrimitive?.contentOrNull?.trim().orEmpty()

private fun JsonObject.stringListField(key: String): List<String> {
    val arr = this[key] as? JsonArray ?: return emptyList()
    return arr.mapNotNull { it.jsonPrimitive.contentOrNull?.trim()?.takeIf(String::isNotEmpty) }
}

internal fun parseDynamicPost(card: MediaCard): DynamicPostContent {
    val ex = card.extra
    val images = ex.stringListField("images").ifEmpty {
        listOfNotNull(card.cover.trim().takeIf { it.isNotEmpty() && ex.stringField("dynamicType") != "forward" })
    }
    val origImages = ex.stringListField("origImages")
    val dynamicType = ex.stringField("dynamicType").ifEmpty {
        if (images.isNotEmpty()) "draw" else "word"
    }
    val rawText = ex["text"]?.jsonPrimitive?.contentOrNull?.trim().orEmpty()
    val forwardText = ex["forwardText"]?.jsonPrimitive?.contentOrNull?.trim().orEmpty()
    val origText = ex["origText"]?.jsonPrimitive?.contentOrNull?.trim().orEmpty()
    return DynamicPostContent(
        dynamicId = ex.stringField("dynamicId").ifEmpty { card.id.removePrefix("dyn:") },
        dynamicType = dynamicType,
        author = card.author.trim(),
        authorId = card.authorId.trim(),
        authorAvatar = card.authorAvatarUrl.trim(),
        pubTime = ex.stringField("pubTime").ifEmpty { card.subtitle.substringAfter(" · ", card.subtitle).trim() },
        postTitle = ex.stringField("postTitle"),
        text = if (dynamicType == "forward") rawText else rawText.ifEmpty { card.title.trim() },
        topic = ex.stringField("topic"),
        images = images,
        forwardText = forwardText,
        origAuthor = ex.stringField("origAuthor"),
        origAuthorAvatar = ex.stringField("origAuthorAvatar"),
        origTitle = ex.stringField("origTitle"),
        origText = origText,
        origImages = origImages,
        origBvid = ex.stringField("origBvid"),
        origCover = ex.stringField("origCover"),
        link = ex.stringField("link"),
    )
}

/**
 * Clean 16:9 text-card surface used inside [MediaCardView] for text-only dynamic posts
 * that carry no cover photo, avoiding an empty broken gray rectangle.
 */
@Composable
internal fun DynamicTextCardSurface(card: MediaCard, modifier: Modifier = Modifier) {
    val accent = LocalAccent.current
    val post = remember(card) { parseDynamicPost(card) }
    val preview = remember(post, card.title) { post.cardPreviewText(card.title) }
    Box(
        modifier
            .background(
                Brush.linearGradient(
                    listOf(TvColors.surfaceHigh, TvColors.surface),
                ),
            ),
    ) {
        Box(
            Modifier
                .align(Alignment.CenterStart)
                .fillMaxHeight()
                .width(3.dp)
                .background(accent.copy(alpha = 0.8f)),
        )
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(start = 12.dp, end = 12.dp, top = 10.dp, bottom = 10.dp),
            verticalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                modifier = Modifier.fillMaxWidth().padding(end = 56.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                if (post.author.isNotEmpty()) {
                    Text(
                        text = post.author,
                        style = MaterialTheme.typography.labelMedium,
                        fontWeight = FontWeight.SemiBold,
                        color = accent,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            Text(
                text = preview,
                style = MaterialTheme.typography.bodySmall.copy(lineHeight = 17.sp),
                color = TvColors.text,
                maxLines = 3,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f).padding(top = 6.dp),
            )
        }
    }
}

/** Full-content viewer for a Bilibili dynamic post (image gallery, text, and forwarded posts). */
@Composable
internal fun DynamicPostModal(vm: AppViewModel) {
    if (!LocalIsTv.current) return PhoneDynamicPostSheet(vm)
    val ui = vm.dynamicPost ?: return
    val post = remember(ui.card) { parseDynamicPost(ui.card) }
    val body = ui.body
    val articleScroll = rememberLazyListState()
    val images = body?.images ?: remember(post, vm.client) {
        post.allImages.map { vm.imageUrl(it, ui.card.source) }.filter { it.isNotBlank() }
    }
    val selectedIndex = ui.selectedImageIndex.coerceIn(0, (images.size - 1).coerceAtLeast(0))

    if (ui.fullscreenImage && images.isNotEmpty()) {
        FullscreenImageOverlay(
            images = images,
            closeLabel = "返回动态",
            selectedIndex = selectedIndex,
            onSelect = { vm.selectDynamicPostImage(it, images.size) },
            onStep = { vm.stepDynamicPostImage(it, images.size) },
            onClose = { vm.setDynamicPostFullscreen(false) },
            onSave = vm::downloadImages,
        )
        return
    }

    val isTv = LocalIsTv.current
    val stageFocus = remember { FocusRequester() }
    val closeFocus = remember { FocusRequester() }
    val avatarUrl = remember(post.authorAvatar, vm.client) {
        vm.imageUrl(post.authorAvatar, ui.card.source)
    }

    OverlayFrame(TvColors.scrim, onClose = vm::closeDynamicPost) {
        BoxWithConstraints(
            modifier = Modifier.fillMaxSize(),
            contentAlignment = Alignment.Center,
        ) {
            val wide = maxWidth >= 700.dp
            val dialogModifier = if (wide) {
                Modifier
                    .fillMaxWidth(0.92f)
                    .widthIn(max = if (body == null && images.isNotEmpty()) 1040.dp else 720.dp)
                    .fillMaxHeight(if (images.isNotEmpty()) 0.88f else 0.78f)
            } else {
                Modifier
                    .fillMaxWidth(0.96f)
                    .fillMaxHeight(0.90f)
            }
            Column(
                modifier = dialogModifier
                    .background(TvColors.surface, RoundedCornerShape(20.dp))
                    .border(1.dp, TvColors.border, RoundedCornerShape(20.dp))
                    .pointerInput(Unit) { detectTapGestures {} }
                    .padding(if (isTv) 24.dp else 16.dp)
                    .focusRestorer(),
                verticalArrangement = Arrangement.spacedBy(14.dp),
            ) {
                DynamicPostHeader(
                    post = post,
                    avatarUrl = avatarUrl,
                    closeFocus = closeFocus,
                    onPlayVideo = post.origBvid.takeIf { it.isNotEmpty() }?.let { bvid ->
                        { vm.openDynamicLinkedVideo(bvid, post.origTitle, post.origCover) }
                    },
                    onClose = vm::closeDynamicPost,
                )

                Box(Modifier.fillMaxWidth().height(1.dp).background(TvColors.border))

                if (!isTv && images.isNotEmpty()) {
                    PillButton(
                        if (images.size > 1) "保存全部 ${images.size} 张图片" else "保存图片",
                        { vm.downloadImages(images) },
                        leading = "↓",
                    )
                }

                when {
                    body != null -> {
                        LazyColumn(
                            state = articleScroll,
                            modifier = Modifier.weight(1f).fillMaxWidth().focusRequester(stageFocus),
                            verticalArrangement = Arrangement.spacedBy(12.dp),
                            contentPadding = PaddingValues(4.dp),
                        ) {
                            item {
                                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                    if (post.topic.isNotBlank()) Text("#${post.topic}#", color = LocalAccent.current)
                                    if (post.isForward) {
                                        if (post.forwardText.isNotBlank()) Text(post.forwardText, color = TvColors.text)
                                        if (post.origAuthor.isNotBlank()) Text("@${post.origAuthor}", color = LocalAccent.current)
                                    }
                                    val title = body.title.ifBlank { if (post.isForward) post.origTitle else post.postTitle }
                                    if (title.isNotBlank()) Text(title, style = MaterialTheme.typography.titleLarge, color = TvColors.text)
                                }
                            }
                            itemsIndexed(body.blocks, contentType = { _, block -> block.kind }) { _, block ->
                                if (block.kind == "image") {
                                    val index = block.imageIndex
                                    TvSurface(
                                        onClick = {
                                            vm.selectDynamicPostImage(index, images.size)
                                            vm.setDynamicPostFullscreen(true)
                                        },
                                        modifier = Modifier.fillMaxWidth()
                                            .aspectRatio(block.ratio.takeIf { it > 0 } ?: 1f)
                                            .semantics { contentDescription = "正文图片 ${index + 1}/${images.size}" },
                                        focusScale = 1f,
                                    ) {
                                        GalleryPhoto(images[index], Modifier.fillMaxSize())
                                    }
                                } else {
                                    ArticleParagraph(block)
                                }
                            }
                        }
                    }
                    images.isNotEmpty() && wide -> {
                        Row(
                            modifier = Modifier.weight(1f).fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(20.dp),
                        ) {
                            DynamicImageGalleryPane(
                                images = images,
                                selectedIndex = selectedIndex,
                                stageFocus = stageFocus,
                                stageHeight = null,
                                onSelect = { vm.selectDynamicPostImage(it, images.size) },
                                onStep = { vm.stepDynamicPostImage(it, images.size) },
                                onOpenFullscreen = { vm.setDynamicPostFullscreen(true) },
                                modifier = Modifier.weight(1.35f).fillMaxHeight(),
                            )
                            Column(
                                modifier = Modifier
                                    .weight(1f)
                                    .fillMaxHeight()
                                    .verticalScroll(rememberScrollState()),
                                verticalArrangement = Arrangement.spacedBy(12.dp),
                            ) {
                                DynamicPostTextSection(post = post)
                            }
                        }
                    }
                    images.isNotEmpty() -> {
                        Column(
                            modifier = Modifier
                                .weight(1f)
                                .fillMaxWidth()
                                .verticalScroll(rememberScrollState()),
                            verticalArrangement = Arrangement.spacedBy(14.dp),
                        ) {
                            DynamicPostTextSection(post = post)
                            DynamicImageGalleryPane(
                                images = images,
                                selectedIndex = selectedIndex,
                                stageFocus = stageFocus,
                                stageHeight = 260.dp,
                                onSelect = { vm.selectDynamicPostImage(it, images.size) },
                                onStep = { vm.stepDynamicPostImage(it, images.size) },
                                onOpenFullscreen = { vm.setDynamicPostFullscreen(true) },
                                modifier = Modifier.fillMaxWidth(),
                            )
                        }
                    }
                    else -> {
                        Column(
                            modifier = Modifier
                                .weight(1f)
                                .fillMaxWidth()
                                .verticalScroll(rememberScrollState()),
                            verticalArrangement = Arrangement.spacedBy(12.dp),
                        ) {
                            DynamicPostTextSection(post = post)
                        }
                    }
                }
            }
        }
    }

    if (isTv) {
        LaunchedEffect(ui.card.id, images.isNotEmpty(), body != null) {
            val target = if (body != null || images.isNotEmpty()) stageFocus else closeFocus
            repeat(3) {
                withFrameNanos { }
                if (runCatching { target.requestFocus() }.getOrDefault(false)) return@LaunchedEffect
            }
        }
    }
}

@Composable
private fun ArticleParagraph(block: PostBlock) {
    val accent = LocalAccent.current
    val handler = LocalUriHandler.current
    val text = remember(block, accent, handler) {
        buildAnnotatedString {
            for (run in block.runs) {
                if (run.url.isBlank()) {
                    append(run.text)
                } else {
                    val link = LinkAnnotation.Url(run.url, TextLinkStyles(SpanStyle(color = accent))) {
                        runCatching { handler.openUri(run.url) }
                    }
                    withLink(link) { append(run.text) }
                }
            }
        }
    }
    val quote = block.kind == "quote"
    val style = if (block.kind == "heading") MaterialTheme.typography.titleMedium else MaterialTheme.typography.bodyLarge.copy(lineHeight = 25.sp)
    val color = if (quote) TvColors.textDim else TvColors.text
    val modifier = if (quote) Modifier.background(TvColors.surfaceHigh, RoundedCornerShape(8.dp)).padding(12.dp) else Modifier
    if (LocalIsTv.current) {
        var focused by remember { mutableStateOf(false) }
        Text(
            text, color = color, style = style,
            modifier = Modifier.fillMaxWidth().onFocusChanged { focused = it.hasFocus }.focusable()
                .border(1.dp, if (focused) accent else Color.Transparent, RoundedCornerShape(8.dp)).padding(5.dp).then(modifier),
        )
    } else {
        SelectionContainer { Text(text, color = color, style = style, modifier = modifier) }
    }
}

@Composable
private fun DynamicPostHeader(
    post: DynamicPostContent,
    avatarUrl: String,
    closeFocus: FocusRequester,
    onPlayVideo: (() -> Unit)?,
    onClose: () -> Unit,
) {
    val accent = LocalAccent.current
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        DynamicAuthorAvatar(name = post.author, avatarUrl = avatarUrl, size = 42.dp)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(
                    text = post.author.ifEmpty { "哔哩哔哩动态" },
                    style = MaterialTheme.typography.titleMedium,
                    fontWeight = FontWeight.SemiBold,
                    color = TvColors.text,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = post.kindLabel,
                    style = MaterialTheme.typography.labelSmall,
                    color = accent,
                    modifier = Modifier
                        .background(accent.copy(alpha = 0.16f), RoundedCornerShape(6.dp))
                        .padding(horizontal = 8.dp, vertical = 2.dp),
                )
            }
            if (post.pubTime.isNotEmpty()) {
                Text(
                    text = post.pubTime,
                    style = MaterialTheme.typography.bodySmall,
                    color = TvColors.textDim,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (onPlayVideo != null) {
            PillButton("播放视频", onPlayVideo, selected = true, leading = "▶")
        }
        PillButton("关闭", onClose, Modifier.focusRequester(closeFocus))
    }
}

@Composable
private fun DynamicAuthorAvatar(name: String, avatarUrl: String, size: Dp) {
    val accent = LocalAccent.current
    val loader = LocalImageLoader.current
    val initial = name.trim().take(1).ifEmpty { "B" }
    Box(
        modifier = Modifier
            .size(size)
            .clip(CircleShape)
            .background(accent.copy(alpha = 0.24f)),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = initial,
            style = MaterialTheme.typography.titleSmall,
            fontWeight = FontWeight.Bold,
            color = TvColors.text,
        )
        if (avatarUrl.isNotBlank() && loader != null) {
            AsyncImage(
                model = avatarUrl,
                imageLoader = loader,
                contentDescription = null,
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize(),
            )
        }
    }
}

@Composable
private fun DynamicPostTextSection(post: DynamicPostContent) {
    val accent = LocalAccent.current
    if (post.topic.isNotEmpty()) {
        Text(
            text = "#${post.topic}#",
            style = MaterialTheme.typography.labelMedium,
            color = accent,
            modifier = Modifier
                .background(accent.copy(alpha = 0.14f), RoundedCornerShape(8.dp))
                .padding(horizontal = 10.dp, vertical = 4.dp),
        )
    }
    if (post.isForward) {
        if (post.forwardText.isNotEmpty()) {
            Text(
                text = post.forwardText,
                style = MaterialTheme.typography.bodyLarge.copy(lineHeight = 24.sp),
                color = TvColors.text,
            )
        }
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .background(TvColors.surfaceHigh, RoundedCornerShape(12.dp))
                .border(1.dp, TvColors.border, RoundedCornerShape(12.dp))
                .padding(14.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (post.origAuthor.isNotEmpty()) {
                Text(
                    text = "@${post.origAuthor}",
                    style = MaterialTheme.typography.titleSmall,
                    fontWeight = FontWeight.SemiBold,
                    color = accent,
                )
            }
            if (post.origTitle.isNotEmpty() && post.origTitle != post.origText) {
                Text(
                    text = post.origTitle,
                    style = MaterialTheme.typography.titleMedium,
                    fontWeight = FontWeight.SemiBold,
                    color = TvColors.text,
                )
            }
            val origBody = post.origText.ifEmpty { post.origTitle }
            if (origBody.isNotEmpty()) {
                Text(
                    text = origBody,
                    style = MaterialTheme.typography.bodyMedium.copy(lineHeight = 22.sp),
                    color = TvColors.textDim,
                )
            }
        }
    } else {
        if (post.postTitle.isNotEmpty() && post.postTitle != post.text) {
            Text(
                text = post.postTitle,
                style = MaterialTheme.typography.titleMedium,
                fontWeight = FontWeight.SemiBold,
                color = TvColors.text,
            )
        }
        val body = post.text.ifEmpty { post.postTitle }
        if (body.isNotEmpty()) {
            Text(
                text = body,
                style = MaterialTheme.typography.bodyLarge.copy(lineHeight = 24.sp),
                color = TvColors.text,
            )
        }
    }
}

@Composable
private fun DynamicImageGalleryPane(
    images: List<String>,
    selectedIndex: Int,
    stageFocus: FocusRequester,
    stageHeight: Dp?,
    onSelect: (Int) -> Unit,
    onStep: (Int) -> Unit,
    onOpenFullscreen: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val isTv = LocalIsTv.current
    val accent = LocalAccent.current
    val pagerState = rememberPagerState(initialPage = selectedIndex, pageCount = { images.size })

    LaunchedEffect(selectedIndex) {
        if (pagerState.currentPage != selectedIndex) {
            pagerState.scrollToPage(selectedIndex)
        }
    }
    LaunchedEffect(pagerState.currentPage) {
        if (pagerState.currentPage != selectedIndex) {
            onSelect(pagerState.currentPage)
        }
    }

    Column(
        modifier = modifier,
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        val stageModifier = (if (stageHeight != null) Modifier.fillMaxWidth().height(stageHeight) else Modifier.fillMaxWidth().weight(1f))
            .focusRequester(stageFocus)
            .onPreviewKeyEvent { e ->
                if (e.type != KeyEventType.KeyDown || images.size <= 1) return@onPreviewKeyEvent false
                when (e.key) {
                    Key.DirectionLeft -> {
                        onStep(-1)
                        true
                    }
                    Key.DirectionRight -> {
                        onStep(+1)
                        true
                    }
                    else -> false
                }
            }
            .semantics { contentDescription = "动态大图预览 ${selectedIndex + 1}/${images.size}" }

        TvSurface(
            onClick = onOpenFullscreen,
            modifier = stageModifier,
            shape = RoundedCornerShape(14.dp),
            container = Color(0xFF0E0F12),
            focusedContainer = Color(0xFF14161B),
            focusScale = 1.01f,
        ) {
            Box(Modifier.fillMaxSize()) {
                HorizontalPager(
                    state = pagerState,
                    userScrollEnabled = !isTv && images.size > 1,
                    modifier = Modifier.fillMaxSize(),
                ) { page ->
                    GalleryPhoto(
                        url = images[page],
                        modifier = Modifier.fillMaxSize(),
                        contentScale = ContentScale.Fit,
                    )
                }
                if (images.size > 1) {
                    Text(
                        text = "${selectedIndex + 1} / ${images.size}",
                        style = MaterialTheme.typography.labelMedium,
                        color = Color.White,
                        modifier = Modifier
                            .align(Alignment.TopEnd)
                            .padding(10.dp)
                            .background(Color(0xB8000000), RoundedCornerShape(12.dp))
                            .padding(horizontal = 10.dp, vertical = 4.dp),
                    )
                }
                val hint = when {
                    isTv && images.size > 1 -> "← → 切换图片 · 确定键查看大图"
                    isTv -> "确定键查看大图"
                    images.size > 1 -> "左右滑动切换 · 点击查看大图"
                    else -> "点击查看大图"
                }
                Text(
                    text = hint,
                    style = MaterialTheme.typography.labelSmall,
                    color = Color(0xDDFFFFFF),
                    modifier = Modifier
                        .align(Alignment.BottomCenter)
                        .padding(bottom = 8.dp)
                        .background(Color(0x99000000), RoundedCornerShape(10.dp))
                        .padding(horizontal = 10.dp, vertical = 3.dp),
                )
            }
        }

        if (images.size > 1) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                PillButton("上一张", { onStep(-1) })
                LazyRow(
                    modifier = Modifier.weight(1f),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    contentPadding = PaddingValues(horizontal = 2.dp),
                ) {
                    itemsIndexed(images, key = { idx, url -> "$idx:$url" }) { idx, url ->
                        val active = idx == selectedIndex
                        TvSurface(
                            onClick = { onSelect(idx) },
                            modifier = Modifier
                                .size(width = 64.dp, height = 44.dp)
                                .then(
                                    if (active) Modifier.border(2.dp, accent, RoundedCornerShape(8.dp)) else Modifier,
                                ),
                            shape = RoundedCornerShape(8.dp),
                            container = TvColors.surfaceHigh,
                            focusScale = 1.04f,
                        ) {
                            GalleryPhoto(url = url, modifier = Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
                        }
                    }
                }
                PillButton("下一张", { onStep(+1) })
            }
        }
    }
}

@Composable
internal fun FullscreenImageOverlay(
    images: List<String>,
    closeLabel: String,
    selectedIndex: Int,
    onSelect: (Int) -> Unit,
    onStep: (Int) -> Unit,
    onClose: () -> Unit,
    /** Saves the pictures it is handed to the gallery; touch only, the TV keeps its remote-driven bar (#737). */
    onSave: ((List<String>) -> Unit)? = null,
) {
    if (!LocalIsTv.current) {
        val activity = androidx.activity.compose.LocalActivity.current as? dev.margbug.mydouyin.tv.MainActivity
        val core = activity?.let { androidx.lifecycle.viewmodel.compose.viewModel<AppViewModel>(it).client }
        return PhoneImageGallery(images, selectedIndex, core, onClose, onSelect, closeLabel, onSaveImages = onSave)
    }
    val isTv = LocalIsTv.current
    val closeFocus = remember { FocusRequester() }
    val pagerState = rememberPagerState(initialPage = selectedIndex, pageCount = { images.size })

    LaunchedEffect(selectedIndex) {
        if (pagerState.currentPage != selectedIndex) {
            pagerState.scrollToPage(selectedIndex)
        }
    }
    LaunchedEffect(pagerState.currentPage) {
        if (pagerState.currentPage != selectedIndex) {
            onSelect(pagerState.currentPage)
        }
    }

    OverlayFrame(Color(0xF5000000), onClose = onClose, dismissOnBackdropClick = false, touchPadding = 0.dp) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .onPreviewKeyEvent { e ->
                    if (e.type != KeyEventType.KeyDown) return@onPreviewKeyEvent false
                    when (e.key) {
                        Key.DirectionLeft -> {
                            if (images.size > 1) onStep(-1)
                            true
                        }
                        Key.DirectionRight -> {
                            if (images.size > 1) onStep(+1)
                            true
                        }
                        Key.Back, Key.Escape -> {
                            onClose()
                            true
                        }
                        else -> false
                    }
                },
        ) {
            HorizontalPager(
                state = pagerState,
                userScrollEnabled = !isTv && images.size > 1,
                modifier = Modifier
                    .fillMaxSize()
                    .padding(vertical = 56.dp, horizontal = if (isTv) 48.dp else 8.dp),
            ) { page ->
                GalleryPhoto(
                    url = images[page],
                    modifier = Modifier
                        .fillMaxSize()
                        .pointerInput(onClose) { detectTapGestures { onClose() } },
                    contentScale = ContentScale.Fit,
                )
            }
            Row(
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .fillMaxWidth()
                    .padding(horizontal = 12.dp, vertical = 14.dp),
                horizontalArrangement = Arrangement.Center,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (images.size > 1) {
                    PillButton("上一张", { onStep(-1) })
                    Spacer(Modifier.width(12.dp))
                    Text(
                        text = "${selectedIndex + 1} / ${images.size}",
                        style = MaterialTheme.typography.titleSmall,
                        color = Color.White,
                    )
                    Spacer(Modifier.width(12.dp))
                    PillButton("下一张", { onStep(+1) })
                    Spacer(Modifier.width(16.dp))
                }
                PillButton(closeLabel, onClose, Modifier.focusRequester(closeFocus))
            }
            if (!isTv && onSave != null) {
                Row(
                    modifier = Modifier.align(Alignment.TopEnd).padding(horizontal = 12.dp, vertical = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    PillButton("保存图片", { onSave(listOf(images[selectedIndex.coerceIn(images.indices)])) }, leading = "↓")
                    if (images.size > 1) PillButton("保存全部", { onSave(images) })
                }
            }
        }
    }

    if (isTv) {
        LaunchedEffect(Unit) {
            repeat(3) {
                withFrameNanos { }
                if (runCatching { closeFocus.requestFocus() }.getOrDefault(false)) return@LaunchedEffect
            }
        }
    }
}

@Composable
private fun GalleryPhoto(
    url: String,
    modifier: Modifier = Modifier,
    contentScale: ContentScale = ContentScale.Fit,
) {
    val loader = LocalImageLoader.current
    if (url.isBlank() || loader == null) {
        Box(modifier.background(TvColors.surfaceHigh))
        return
    }
    AsyncImage(
        model = url,
        imageLoader = loader,
        contentDescription = null,
        contentScale = contentScale,
        filterQuality = FilterQuality.High,
        modifier = modifier,
    )
}
