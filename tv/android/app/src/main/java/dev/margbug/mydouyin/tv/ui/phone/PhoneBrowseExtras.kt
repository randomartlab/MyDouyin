package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.Cover
import dev.margbug.mydouyin.tv.ui.Load
import dev.margbug.mydouyin.tv.ui.LocalCoverUrl
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinRadius
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneCard
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.progressFillFor
import dev.margbug.mydouyin.tv.ui.formatTime
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent

private val dismissedResumeStripKeys = mutableStateMapOf<String, Boolean>()

@Composable
internal fun PhoneContinueResumeStrip(
    vm: AppViewModel,
    modifier: Modifier = Modifier,
) {
    val historyList = (vm.history as? Load.Ready)?.value ?: return
    val card = historyList.firstOrNull { it.source == vm.mode } ?: return
    val sessionKey = "${System.identityHashCode(vm)}:${vm.mode.id}:${card.id}"
    if (dismissedResumeStripKeys[sessionKey] == true) return

    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val onAccent = MyDouyinColors.onAccent
    val progress = if (card.progressSec > 0 && card.durationSec > 0) {
        (card.progressSec.toFloat() / card.durationSec.toFloat()).coerceIn(0.02f, 1f)
    } else {
        0f
    }

    val eyebrowBase = when (card.source) {
        Mode.FANQIE -> "继续阅读"
        Mode.XIMALAYA -> "继续收听"
        else -> "继续观看"
    }
    val eyebrowDetail = when {
        card.source == Mode.HONGGUO && card.episode > 0 ->
            "$eyebrowBase · 第 ${card.episode} 集 · ${formatTime(card.progressSec.toLong())}"
        card.episode > 0 && card.totalEpisodes > 0 -> "$eyebrowBase · 第 ${card.episode}/${card.totalEpisodes} 集"
        card.progressSec > 0 -> "$eyebrowBase · ${formatTime(card.progressSec.toLong())}"
        else -> eyebrowBase
    }

    PhoneCard(
        modifier = modifier
            .fillMaxWidth()
            .height(58.dp),
        shape = RoundedCornerShape(MyDouyinRadius.card),
        onClick = { vm.openCard(card) },
    ) {
        Box(modifier = Modifier.fillMaxSize()) {
            Row(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(horizontal = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Cover(
                    url = LocalCoverUrl.current(card),
                    modifier = Modifier
                        .size(width = 52.dp, height = 34.dp)
                        .clip(RoundedCornerShape(7.dp)),
                )

                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Text(
                        text = eyebrowDetail,
                        style = MaterialTheme.typography.labelSmall.copy(
                            fontSize = 11.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = accent,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        text = card.title.ifBlank { card.subtitle },
                        style = MaterialTheme.typography.titleSmall.copy(
                            fontSize = 13.5.sp,
                            fontWeight = FontWeight.SemiBold,
                        ),
                        color = tokens.textPrimary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }

                Box(
                    modifier = Modifier
                        .size(28.dp)
                        .clip(CircleShape)
                        .background(accent),
                    contentAlignment = Alignment.Center,
                ) {
                    PhoneIcon(
                        icon = PhoneIcons.Play,
                        contentDescription = null,
                        modifier = Modifier.size(13.dp),
                        tint = onAccent,
                    )
                }

                Box(
                    modifier = Modifier
                        .size(28.dp)
                        .clip(CircleShape)
                        .semantics { contentDescription = "关闭继续播放提示" }
                        .clickable(role = Role.Button) {
                            dismissedResumeStripKeys[sessionKey] = true
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    PhoneIcon(
                        icon = PhoneIcons.Close,
                        contentDescription = null,
                        modifier = Modifier.size(14.dp),
                        tint = tokens.textTertiary,
                    )
                }
            }

            if (progress > 0f) {
                Box(
                    modifier = Modifier
                        .align(Alignment.BottomStart)
                        .fillMaxWidth()
                        .height(2.dp)
                        .background(tokens.hairline),
                ) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth(progress)
                            .fillMaxHeight()
                            .background(progressFillFor(card.source, accent)),
                    )
                }
            }
        }
    }
}
