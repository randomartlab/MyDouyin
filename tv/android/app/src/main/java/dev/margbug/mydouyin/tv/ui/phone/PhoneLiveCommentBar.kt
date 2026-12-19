package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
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
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.margbug.mydouyin.tv.core.DanmakuItem
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/** Douyin's limit on one live comment (internal/dy.LiveCommentLimit). */
internal const val LIVE_COMMENT_LIMIT = 50

private val LiveSendRed = Color(0xFFFE2C55)

/** Whether [s] is a Douyin live room the core can post to (#864): `live:<webRID>` in 抖音, `douyin:<webRID>` in 直播. */
internal fun isDouyinLiveRoom(s: PlaySession): Boolean =
    s.isLive && ((s.source == Mode.DOUYIN && s.id.startsWith("live:")) || (s.source == Mode.LIVE && s.id.startsWith("douyin:")))

/** The texts of comments the user just sent, so the room's own echo of each is left out once. */
internal class LiveCommentEchoes {
    private val texts = ArrayDeque<String>()

    fun add(text: String) {
        texts.addLast(text.trim())
        while (texts.size > MAX) texts.removeFirst()
    }

    /** True, once, for a room line that is the echo of a comment sent here. */
    fun consume(text: String): Boolean = texts.remove(text.trim())

    private companion object { const val MAX = 8 }
}

/**
 * A Douyin live room's comment field (#864): plain text up to [LIVE_COMMENT_LIMIT] characters and
 * 发送, shown only to a signed-in Douyin user. While it sends the field is disabled; the line Douyin
 * took goes to [onSent], and a refusal shows the core's reason. [onVideo] styles it over the picture.
 */
@Composable
internal fun LiveCommentBar(
    vm: AppViewModel,
    session: PlaySession,
    onVideo: Boolean,
    onSent: (DanmakuItem) -> Unit,
    modifier: Modifier = Modifier,
) {
    if (!isDouyinLiveRoom(session) || !vm.isSignedIn(Mode.DOUYIN)) return
    val tokens = MyDouyinColors.current
    val focus = LocalFocusManager.current
    val scope = rememberCoroutineScope()
    var draft by rememberSaveable(session.sessionId) { mutableStateOf("") }
    var sending by remember(session.sessionId) { mutableStateOf(false) }
    val fill = if (onVideo) Color(0x59000000) else tokens.well
    val ink = if (onVideo) Color.White else tokens.textPrimary
    val hint = if (onVideo) Color(0xB3FFFFFF) else tokens.textTertiary
    val send: () -> Unit = send@{
        val text = draft.trim()
        val core = vm.client
        if (text.isEmpty() || sending || core == null) return@send
        sending = true
        scope.launch {
            try {
                val item = core.sendLiveComment(session.source, session.id, text)
                draft = ""
                focus.clearFocus()
                onSent(item.copy(text = item.text.ifBlank { text }))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                vm.showToast(e.message?.takeIf { it.isNotBlank() } ?: "直播评论发送失败")
            } finally {
                sending = false
            }
        }
    }
    Row(
        modifier.heightIn(min = 36.dp).clip(CircleShape).background(fill)
            .then(if (onVideo) Modifier.border(0.5.dp, Color(0x33FFFFFF), CircleShape) else Modifier)
            .padding(start = 14.dp, end = 4.dp, top = 4.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
            if (draft.isEmpty()) PhoneText("说点什么…", style = PhoneTypography.caption.copy(fontSize = 13.sp), color = hint, maxLines = 1)
            BasicTextField(
                value = draft,
                onValueChange = { draft = it.take(LIVE_COMMENT_LIMIT) },
                enabled = !sending,
                singleLine = true,
                textStyle = PhoneTypography.caption.copy(fontSize = 13.sp, color = ink),
                cursorBrush = SolidColor(LiveSendRed),
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                keyboardActions = KeyboardActions(onSend = { send() }),
                modifier = Modifier.semantics { contentDescription = "直播评论输入框" },
            )
        }
        if (draft.isNotBlank() || sending) {
            PhoneText(
                if (sending) "发送中" else "发送",
                Modifier.clip(CircleShape).background(LiveSendRed)
                    .clickable(enabled = !sending, role = Role.Button, onClick = send)
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                style = PhoneTypography.label.copy(fontSize = 13.sp, fontWeight = FontWeight.SemiBold),
                color = Color.White,
                maxLines = 1,
            )
        }
    }
}
