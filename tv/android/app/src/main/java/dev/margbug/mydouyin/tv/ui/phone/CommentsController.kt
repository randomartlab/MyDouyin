package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import dev.margbug.mydouyin.tv.core.Comment
import dev.margbug.mydouyin.tv.core.CommentReply
import dev.margbug.mydouyin.tv.core.CoreClient
import dev.margbug.mydouyin.tv.core.CoreException
import dev.margbug.mydouyin.tv.core.EmotePackage
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.core.VerifyChallenge
import dev.margbug.mydouyin.tv.ui.commentTargetId
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/** Hongguo splits a drama's comments into the whole series (剧评) and the playing episode (第X集). */
internal enum class CommentScope { SERIES, EPISODE }

/**
 * What a comments surface talks about: [itemId] is the item's comment id, and for a Hongguo drama
 * [episodeId] (with its 1-based [episodeNumber]) opens the episode tab. [searchWord] fills the
 * optional 「大家都在搜」 bar.
 */
internal data class CommentTarget(
    val mode: Mode,
    val itemId: String,
    val episodeId: String = "",
    val episodeNumber: Int = 0,
    val searchWord: String = "",
    val seedCount: Long = 0,
) {
    val hasEpisodeTab: Boolean get() = mode == Mode.HONGGUO && episodeId.isNotBlank()

    fun idFor(scope: CommentScope): String =
        if (scope == CommentScope.EPISODE && hasEpisodeTab) "$itemId:$episodeId" else itemId
}

/** The comment target of the playing session; Hongguo opens on the episode, like the 红果 app. */
internal fun commentTargetFor(session: PlaySession, searchWord: String = ""): CommentTarget {
    if (session.source == Mode.HONGGUO) {
        val ep = session.episodes.firstOrNull { it.index == session.currentEpisodeIndex }
        return CommentTarget(
            mode = session.source,
            itemId = session.id,
            episodeId = ep?.id?.trim().orEmpty(),
            episodeNumber = session.currentEpisodeIndex + 1,
            searchWord = searchWord,
            seedCount = session.actions.commentCount,
        )
    }
    return CommentTarget(session.source, commentTargetId(session), searchWord = searchWord, seedCount = session.actions.commentCount)
}

/** One tab's loaded thread: root comments plus the per-parent reply paging and collapse state. */
internal data class CommentThread(
    val items: List<Comment> = emptyList(),
    val total: Long = 0,
    val nextCursor: String = "",
    val hasMore: Boolean = false,
    val loading: Boolean = false,
    val loadedOnce: Boolean = false,
    val error: String? = null,
    val replyCursor: Map<String, String> = emptyMap(),
    val replyHasMore: Map<String, Boolean> = emptyMap(),
    val replyVerify: Map<String, VerifyChallenge> = emptyMap(),
    val loadingReplies: Set<String> = emptySet(),
    val collapsed: Set<String> = emptySet(),
)

/** Who the compose bar answers: the root [parent], or its reply [replyToReplyId] by [recipient]. */
internal data class ReplyTarget(val parent: Comment, val replyToReplyId: String?, val recipient: String)

/** 按热度 orders by likes, 按时间 keeps the site's order; pinned comments always lead. */
internal fun orderComments(items: List<Comment>, byTime: Boolean): List<Comment> {
    val (pinned, normal) = items.partition { it.pinned }
    return pinned + if (byTime) normal else normal.sortedByDescending { it.likeCount }
}

/** A row of the flat comment list: a root comment, one of its replies, or its expand/collapse line. */
internal sealed interface CommentRow {
    val key: String

    data class Root(val comment: Comment) : CommentRow {
        override val key get() = "c:${comment.id}"
    }

    data class Reply(val parentId: String, val reply: CommentReply, val index: Int) : CommentRow {
        override val key get() = "r:$parentId:${reply.id.ifEmpty { index.toString() }}"
    }

    data class Controls(
        val parentId: String,
        val expandLabel: String?,
        val canCollapse: Boolean,
        val verify: VerifyChallenge? = null,
    ) : CommentRow {
        override val key get() = "x:$parentId"
    }
}

/** Flattens [comments] into list rows, replies indented under their root and hidden when collapsed. */
internal fun commentRows(comments: List<Comment>, thread: CommentThread): List<CommentRow> = buildList {
    for (c in comments) {
        add(CommentRow.Root(c))
        val collapsed = c.id in thread.collapsed
        val visible = if (collapsed) emptyList() else c.replies
        visible.forEachIndexed { i, r -> add(CommentRow.Reply(c.id, r, i)) }
        val loading = c.id in thread.loadingReplies
        val total = maxOf(c.replyCount, c.replies.size.toLong())
        val serverMore = thread.replyHasMore[c.id] ?: (c.replyCount > c.replies.size)
        val canExpand = (collapsed && total > 0) || serverMore
        val canCollapse = !collapsed && c.replies.isNotEmpty() && !loading
        val label = when {
            loading -> "加载回复中…"
            !canExpand -> null
            collapsed && total > 0 -> "展开 $total 条回复"
            visible.isEmpty() && total > 0 -> "展开 $total 条回复"
            else -> "展开更多"
        }
        val verify = thread.replyVerify[c.id]
        if (label != null || canCollapse || verify != null) {
            add(CommentRow.Controls(c.id, label, canCollapse, verify))
        }
    }
}

/**
 * Where to scroll after collapsing [parentId]'s thread: back to its root row when that row had
 * scrolled past the top (the reader was deep in the replies); null keeps the list where it is.
 */
internal fun collapseScrollTarget(rows: List<CommentRow>, parentId: String, firstVisibleIndex: Int, firstVisibleOffset: Int): Int? {
    val index = rows.indexOfFirst { it is CommentRow.Root && it.comment.id == parentId }
    if (index < 0) return null
    val scrolledPast = firstVisibleIndex > index || (firstVisibleIndex == index && firstVisibleOffset > 0)
    return if (scrolledPast) index else null
}

/** Types [text] at the caret, replacing any selection. */
internal fun insertEmote(value: TextFieldValue, text: String): TextFieldValue {
    val start = minOf(value.selection.start, value.selection.end)
    val end = maxOf(value.selection.start, value.selection.end)
    val next = value.text.substring(0, start) + text + value.text.substring(end)
    return TextFieldValue(next, TextRange(start + text.length))
}

/** Deletes back over one character, or over a whole `[emote]` right before the caret. */
internal fun deleteEmoteBackward(value: TextFieldValue): TextFieldValue {
    val sel = value.selection
    if (!sel.collapsed) {
        val start = minOf(sel.start, sel.end)
        return TextFieldValue(value.text.removeRange(start, maxOf(sel.start, sel.end)), TextRange(start))
    }
    val caret = sel.start
    if (caret <= 0) return value
    val head = value.text.substring(0, caret)
    val open = head.lastIndexOf('[')
    val start = if (head.endsWith("]") && open >= 0 && head.indexOf(']', open) == head.lastIndex) {
        open
    } else {
        // Keep surrogate pairs (emoji) whole.
        if (caret >= 2 && Character.isSurrogatePair(head[caret - 2], head[caret - 1])) caret - 2 else caret - 1
    }
    return TextFieldValue(value.text.removeRange(start, caret), TextRange(start))
}

/** Sites the core can post comments to; the compose bar shows for them before the first page says. */
internal val PostableCommentModes = setOf(Mode.DOUYIN, Mode.BILI, Mode.TIKTOK)

/** The emote panel per site, fetched once per process; a site without one caches empty. */
internal object EmotePanelCache {
    private val panels = mutableMapOf<Mode, List<EmotePackage>>()

    suspend fun packages(core: CoreClient, mode: Mode): List<EmotePackage> {
        panels[mode]?.let { return it }
        return try {
            core.emotes(mode).packages.filter { it.emotes.isNotEmpty() }.also { panels[mode] = it }
        } catch (e: CancellationException) {
            throw e
        } catch (e: CoreException) {
            emptyList<EmotePackage>().also { if (e.detail.code == "unsupported") panels[mode] = it }
        } catch (e: Exception) {
            emptyList()
        }
    }

    internal fun clear() = panels.clear()
}

/**
 * State and actions of one comments surface, independent of the player: the short feed's sheet,
 * a detail page and the long player's tab drive the same controller. All mutations run on the
 * main thread through [scope]; [onMessage] shows a toast.
 */
internal class CommentsController(
    private val core: CoreClient,
    private val scope: CoroutineScope,
    val target: CommentTarget,
    initialScope: CommentScope = if (target.hasEpisodeTab) CommentScope.EPISODE else CommentScope.SERIES,
    private val onMessage: (String) -> Unit = {},
) {
    var activeScope by mutableStateOf(if (target.hasEpisodeTab) initialScope else CommentScope.SERIES)
        private set
    var threads by mutableStateOf(mapOf(CommentScope.SERIES to CommentThread(), CommentScope.EPISODE to CommentThread()))
        private set
    var sortByTime by mutableStateOf(false)
        private set
    /** The first page's `canPost`; null until it arrives. */
    var serverCanPost by mutableStateOf<Boolean?>(null)
        private set
    var replyTarget by mutableStateOf<ReplyTarget?>(null)
        private set
    var draft by mutableStateOf(TextFieldValue(""))
    var posting by mutableStateOf(false)
        private set
    var emotes by mutableStateOf<List<EmotePackage>>(emptyList())
        private set

    private val jobs = mutableMapOf<CommentScope, Job>()

    val thread: CommentThread get() = threads.getValue(activeScope)
    val displayed: List<Comment> get() = orderComments(thread.items, sortByTime)
    val rows: List<CommentRow> get() = commentRows(displayed, thread)
    val showsCompose: Boolean get() = serverCanPost ?: (target.mode in PostableCommentModes)

    fun countFor(scope: CommentScope): Long {
        val t = threads.getValue(scope)
        return when {
            t.total > 0 -> t.total
            scope == CommentScope.SERIES && !target.hasEpisodeTab && target.seedCount > 0 -> target.seedCount
            else -> t.items.size.toLong()
        }
    }

    private fun update(scope: CommentScope, transform: (CommentThread) -> CommentThread) {
        threads = threads + (scope to transform(threads.getValue(scope)))
    }

    /** Loads the first page of the active tab once. */
    fun start() {
        if (!thread.loadedOnce && !thread.loading) load(activeScope, reset = true)
        if (emotes.isEmpty()) scope.launch { emotes = EmotePanelCache.packages(core, target.mode) }
    }

    fun retry() = load(activeScope, reset = true)

    /** Pages in more roots once the list shows one of the last few. */
    fun onRowVisible(rowIndex: Int, rowCount: Int) {
        if (rowIndex >= rowCount - 4) load(activeScope, reset = false)
    }

    fun load(scope: CommentScope, reset: Boolean) {
        val now = threads.getValue(scope)
        if (now.loading || (!reset && (!now.hasMore || now.nextCursor.isEmpty()))) return
        update(scope) { it.copy(loading = true, error = null) }
        val cursor = if (reset) "" else now.nextCursor
        jobs[scope] = this.scope.launch {
            val result = try {
                Result.success(core.comments(target.mode, target.idFor(scope), cursor))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Result.failure(e)
            }
            result.onSuccess { page ->
                update(scope) { t ->
                    val known = t.items.mapTo(HashSet()) { it.id }
                    val added = if (reset) page.items else page.items.filter { it.id.isEmpty() || known.add(it.id) }
                    val items = if (reset) added else t.items + added
                    val defaultCollapsed = added.mapNotNull { c ->
                        if (c.id.isNotEmpty() && (c.replies.isNotEmpty() || c.replyCount > 0)) c.id else null
                    }
                    t.copy(
                        items = items,
                        nextCursor = page.nextCursor,
                        hasMore = page.hasMore && page.nextCursor.isNotEmpty(),
                        loading = false,
                        loadedOnce = true,
                        total = if (page.total > 0) page.total else if (reset && t.total == 0L) items.size.toLong() else t.total,
                        collapsed = if (reset) defaultCollapsed.toSet() else t.collapsed + defaultCollapsed,
                    )
                }
                if (reset) serverCanPost = page.canPost
            }.onFailure { e ->
                val message = e.message?.takeIf { it.isNotBlank() } ?: "评论加载失败"
                update(scope) { it.copy(loading = false, loadedOnce = it.loadedOnce, error = message) }
                if (!reset) onMessage("加载更多评论失败：$message")
            }
        }
    }

    fun selectScope(scope: CommentScope) {
        if (scope == activeScope || (scope == CommentScope.EPISODE && !target.hasEpisodeTab)) return
        activeScope = scope
        replyTarget = null
        if (!threads.getValue(scope).loadedOnce) load(scope, reset = true)
    }

    fun toggleSort() {
        sortByTime = !sortByTime
    }

    fun expandReplies(commentId: String) {
        val scope = activeScope
        val t = threads.getValue(scope)
        val root = t.items.firstOrNull { it.id == commentId }
        if (commentId in t.collapsed) {
            update(scope) { it.copy(collapsed = it.collapsed - commentId) }
            if (root == null || root.replies.isNotEmpty()) return
        }
        if (commentId in t.loadingReplies) return
        update(scope) { it.copy(loadingReplies = it.loadingReplies + commentId, replyVerify = it.replyVerify - commentId) }
        val cursor = t.replyCursor[commentId].orEmpty()
        this.scope.launch {
            val result = try {
                Result.success(core.comments(target.mode, target.idFor(scope), cursor, replyId = commentId))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Result.failure(e)
            }
            result.onSuccess { page ->
                update(scope) { st ->
                    val items = st.items.map { c ->
                        if (c.id != commentId) return@map c
                        val existing = c.replies.mapTo(HashSet()) { it.id }
                        val fresh = page.items.map { it.asReply() }.filter { it.id.isEmpty() || existing.add(it.id) }
                        val replies = c.replies + fresh
                        c.copy(replies = replies, replyCount = maxOf(c.replyCount, replies.size.toLong()))
                    }
                    st.copy(
                        items = items,
                        replyCursor = st.replyCursor + (commentId to page.nextCursor),
                        replyHasMore = st.replyHasMore + (commentId to (page.hasMore && page.nextCursor.isNotEmpty())),
                        replyVerify = st.replyVerify - commentId,
                        loadingReplies = st.loadingReplies - commentId,
                    )
                }
            }.onFailure { e ->
                val challenge = (e as? CoreException)?.detail?.verify
                update(scope) {
                    it.copy(
                        loadingReplies = it.loadingReplies - commentId,
                        replyVerify = if (challenge != null) it.replyVerify + (commentId to challenge) else it.replyVerify,
                    )
                }
                if (challenge == null) onMessage(e.message?.takeIf { it.isNotBlank() } ?: "回复加载失败")
            }
        }
    }

    fun collapseReplies(commentId: String) {
        update(activeScope) { it.copy(collapsed = it.collapsed + commentId) }
    }

    fun setReply(target: ReplyTarget?) {
        if (target != null && !showsCompose) return
        replyTarget = target
    }

    /** Likes or unlikes a root comment at once, then keeps what the site answers or rolls back. */
    fun toggleLike(commentId: String) = likeOptimistically(commentId, replyId = null)

    fun toggleReplyLike(commentId: String, replyId: String) = likeOptimistically(commentId, replyId)

    private fun likeOptimistically(commentId: String, replyId: String?) {
        val scope = activeScope
        val root = threads.getValue(scope).items.firstOrNull { it.id == commentId } ?: return
        val wasLiked = if (replyId == null) root.liked else root.replies.firstOrNull { it.id == replyId }?.liked ?: return
        setLiked(scope, commentId, replyId, !wasLiked)
        onMessage(if (wasLiked) "已取消评论赞" else "已赞评论")
        val likedId = replyId ?: commentId
        this.scope.launch {
            try {
                val result = core.likeComment(target.mode, target.idFor(scope), likedId, !wasLiked)
                if (result.liked == wasLiked) setLiked(scope, commentId, replyId, result.liked)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                setLiked(scope, commentId, replyId, wasLiked)
                val failed = if (wasLiked) "取消评论赞失败" else "评论点赞失败"
                onMessage(e.message?.takeIf { it.isNotBlank() }?.let { "$failed：$it" } ?: failed)
            }
        }
    }

    private fun setLiked(scope: CommentScope, commentId: String, replyId: String?, liked: Boolean) {
        fun count(now: Long, was: Boolean) = when {
            liked == was -> now
            liked -> now + 1
            else -> (now - 1).coerceAtLeast(0)
        }
        update(scope) { t ->
            t.copy(items = t.items.map { c ->
                when {
                    c.id != commentId -> c
                    replyId == null -> c.copy(liked = liked, likeCount = count(c.likeCount, c.liked))
                    else -> c.copy(replies = c.replies.map { r ->
                        if (r.id == replyId) r.copy(liked = liked, likeCount = count(r.likeCount, r.liked)) else r
                    })
                }
            })
        }
    }

    fun insertEmote(text: String) {
        draft = insertEmote(draft, text)
    }

    fun deleteBackward() {
        draft = deleteEmoteBackward(draft)
    }

    /** Posts the draft as a comment, or as a reply to [replyTarget]; true once it was handed to the core. */
    fun post(): Boolean {
        val text = draft.text.trim()
        if (text.isEmpty() || posting) return false
        val reply = replyTarget
        val scope = activeScope
        posting = true
        this.scope.launch {
            try {
                val posted = core.postComment(target.mode, target.idFor(scope), text, reply?.parent?.id, reply?.replyToReplyId)
                draft = TextFieldValue("")
                replyTarget = null
                insertPosted(posted, reply, scope)
                onMessage("评论已发布")
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                onMessage(e.message?.takeIf { it.isNotBlank() } ?: "评论发送失败")
            } finally {
                posting = false
            }
        }
        return true
    }

    private fun insertPosted(posted: Comment, reply: ReplyTarget?, scope: CommentScope) {
        val parentId = reply?.parent?.id
        if (parentId != null && threads.getValue(scope).items.any { it.id == parentId }) {
            update(scope) { t ->
                t.copy(
                    items = t.items.map { c ->
                        if (c.id != parentId) return@map c
                        val asReply = posted.asReply().let { r ->
                            r.copy(
                                id = r.id.ifEmpty { "$parentId-mine-${c.replies.size}" },
                                timeText = r.timeText.ifEmpty { "刚刚" },
                                replyTo = r.replyTo.ifEmpty { if (reply.replyToReplyId != null) reply.recipient else "" },
                            )
                        }
                        c.copy(replies = c.replies + asReply, replyCount = c.replyCount + 1)
                    },
                    collapsed = t.collapsed - parentId,
                )
            }
            return
        }
        update(scope) { t ->
            t.copy(items = listOf(posted.copy(timeText = posted.timeText.ifEmpty { "刚刚" })) + t.items, total = maxOf(t.total + 1, t.items.size + 1L))
        }
        sortByTime = true
    }
}

internal fun Comment.asReply() = CommentReply(
    author = author,
    text = text,
    images = images,
    id = id,
    avatar = avatar,
    replyTo = replyTo,
    timeText = timeText,
    location = location,
    likeCount = likeCount,
    liked = liked,
    segments = segments,
)
