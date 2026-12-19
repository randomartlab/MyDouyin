package dev.margbug.mydouyin.tv.ui.phone

import android.content.Context
import android.content.Intent
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.FileProvider
import dev.margbug.mydouyin.tv.core.DownloadItem
import dev.margbug.mydouyin.tv.ui.AppViewModel
import dev.margbug.mydouyin.tv.ui.designsystem.MediaArtworkView
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneHairlineDivider
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSectionGroup
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.modeAccentFor
import java.io.File

/**
 * One heading of the downloads list: its phase (null for library search results) and the jobs under it.
 * A [drama] group holds one drama's finished episodes in episode order, each row named by its episode (#1068).
 */
internal data class DownloadGroup(
    val title: String,
    val subtitle: String,
    val phase: DownloadPhase?,
    val items: List<DownloadItem>,
    val drama: Boolean = false,
)

/**
 * 正在下载, 已下载 (with the bytes on disk), 失败与已取消, each only when it has jobs. A drama with two or more
 * finished episodes gets a group of its own under its title, its episodes in order (#1068).
 */
internal fun downloadGroups(items: List<DownloadItem>): List<DownloadGroup> = DownloadPhase.entries.flatMap { phase ->
    val group = items.filter { it.phase == phase }
    if (group.isEmpty()) return@flatMap emptyList()
    if (phase != DownloadPhase.COMPLETED) return@flatMap listOf(DownloadGroup(phase.title, "${group.size} 个", phase, group))
    val dramas = group.groupBy { it.source to it.id }.values
        .filter { episodes -> episodes.distinctBy { it.episodeIndex }.size > 1 }
        .map { episodes -> episodes.sortedBy { it.episodeIndex } }
    val inDramas = dramas.flatten().map { it.jobId }.toSet()
    val singles = group.filterNot { it.jobId in inDramas }
    buildList {
        if (singles.isNotEmpty()) add(DownloadGroup(phase.title, "${singles.size} 个 · 共 ${bytesOf(singles)}", phase, singles))
        dramas.forEach { episodes ->
            val title = episodes.first().title.ifBlank { "短剧" }
            add(DownloadGroup(title, "已下载 ${episodes.size} 集 · 共 ${bytesOf(episodes)}", phase, episodes, drama = true))
        }
    }
}

private fun bytesOf(items: List<DownloadItem>): String = formatBytes(items.sumOf { maxOf(it.bytesTotal, it.bytesDone) })

/** Only a single-file download can leave the app; an HLS download is a folder of segments the core serves. */
internal fun DownloadItem.canExport(): Boolean = phase == DownloadPhase.COMPLETED && filePath.isNotEmpty() && !streamType.equals("hls", ignoreCase = true)

/** Hands a finished file to another app (`ACTION_SEND` through the `.update` FileProvider, which covers files/core/downloads/). */
internal fun exportDownload(context: Context, item: DownloadItem): Boolean {
    val file = File(item.filePath)
    if (!file.isFile) return false
    val uri = runCatching { FileProvider.getUriForFile(context, "${context.packageName}.update", file) }.getOrNull() ?: return false
    val send = Intent(Intent.ACTION_SEND)
        .setType(if (item.mediaType.startsWith("audio")) "audio/*" else "video/*")
        .putExtra(Intent.EXTRA_STREAM, uri)
        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    return runCatching {
        context.startActivity(Intent.createChooser(send, "导出「${item.title}」").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }.isSuccess
}

/** The 离线下载 tab's rows: [onDelete] asks before deleting, [onExport] shares the file. */
internal fun LazyListScope.phoneDownloadItems(
    vm: AppViewModel,
    groups: List<DownloadGroup>,
    onExport: (DownloadItem) -> Unit,
    onDelete: (DownloadItem) -> Unit,
) {
    groups.forEach { group ->
        val key = group.items.first().takeIf { group.drama }?.let { "downloads:drama:${it.source.id}/${it.id}" } ?: "downloads:${group.title}"
        item(key = key) {
            PhoneSectionGroup(title = "${group.title} · ${group.subtitle}", modifier = Modifier.padding(horizontal = 16.dp)) {
                group.items.forEachIndexed { i, item ->
                    DownloadRow(vm, item, onExport, onDelete, episodeTitle = group.drama)
                    if (i < group.items.lastIndex) PhoneHairlineDivider(Modifier.padding(start = 122.dp))
                }
            }
        }
    }
}

@Composable
private fun DownloadRow(
    vm: AppViewModel,
    item: DownloadItem,
    onExport: (DownloadItem) -> Unit,
    onDelete: (DownloadItem) -> Unit,
    episodeTitle: Boolean = false,
) {
    val tokens = MyDouyinColors.current
    val accent = modeAccentFor(item.source, vm.modeInfo(item.source), tokens.isDark)
    val phase = item.phase
    val meta = listOf(
        vm.modeInfo(item.source).label,
        if (episodeTitle) item.author else item.subtitle.ifEmpty { item.author },
        item.quality,
        (maxOf(item.bytesTotal, item.bytesDone)).takeIf { it > 0 }?.let(::formatBytes).orEmpty(),
    ).filter { it.isNotBlank() }.joinToString(" · ")
    Row(
        Modifier.fillMaxWidth()
            .clickable(role = Role.Button, enabled = phase == DownloadPhase.COMPLETED) { vm.openDownload(item) }
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        MediaArtworkView(
            url = if (item.cover.isBlank()) "" else vm.imageUrl(item.cover, item.source),
            seed = "${item.source.id}/${item.id}",
            title = item.title,
            modifier = Modifier.size(width = 96.dp, height = 54.dp),
        )
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            PhoneText(if (episodeTitle) "第 ${item.episodeIndex + 1} 集" else item.title, style = PhoneTypography.cardTitleCompact, maxLines = 2)
            if (meta.isNotEmpty()) PhoneText(meta, style = PhoneTypography.meta, color = tokens.textTertiary, maxLines = 1)
            when (phase) {
                DownloadPhase.ACTIVE -> {
                    Box(Modifier.fillMaxWidth().height(3.dp).clip(CircleShape).background(tokens.hairline)) {
                        Box(Modifier.fillMaxWidth(item.progress.toFloat().coerceIn(0f, 1f)).fillMaxHeight().background(accent))
                    }
                    PhoneText(
                        if (item.status == "queued") "排队中" else "${(item.progress * 100).toInt()}%",
                        style = PhoneTypography.tabularMeta(11.sp),
                        color = tokens.textSecondary,
                    )
                }
                DownloadPhase.FAILED -> PhoneText(
                    item.error.ifEmpty { if (item.status == "canceled") "已取消" else "下载失败" },
                    style = PhoneTypography.meta,
                    color = tokens.danger,
                    maxLines = 2,
                )
                DownloadPhase.COMPLETED -> Unit
            }
        }
        when (phase) {
            DownloadPhase.ACTIVE -> RowAction(PhoneIcons.Close, "取消下载") { vm.downloads.cancel(item) }
            DownloadPhase.COMPLETED -> {
                if (item.canExport()) RowAction(PhoneIcons.Share, "导出") { onExport(item) }
                RowAction(PhoneIcons.Trash, "删除") { onDelete(item) }
            }
            DownloadPhase.FAILED -> {
                RowAction(PhoneIcons.Refresh, "重试") { vm.downloads.retry(item) }
                RowAction(PhoneIcons.Trash, "删除") { onDelete(item) }
            }
        }
    }
}

@Composable
private fun RowAction(icon: ImageVector, label: String, onClick: () -> Unit) {
    val tokens = MyDouyinColors.current
    Box(
        Modifier.size(34.dp).clip(CircleShape).background(tokens.surfaceElevated)
            .semantics { contentDescription = label }
            .clickable(role = Role.Button, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        PhoneIcon(icon, null, Modifier.size(15.dp), tint = tokens.textSecondary)
    }
}
