package dev.margbug.mydouyin.tv.ui.phone

import dev.margbug.mydouyin.tv.core.DownloadItem
import dev.margbug.mydouyin.tv.core.DownloadRequest
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlaySession

/** Where an episode already is in the offline downloads (#1068): it is never picked again. */
internal enum class EpisodeSaveState(val label: String) {
    SAVING("下载中"),
    SAVED("已下载"),
}

/** Drama [id]'s episodes by index that are queued, downloading or done; a failed or canceled one can be picked again. */
internal fun episodeSaveStates(items: List<DownloadItem>, source: Mode, id: String): Map<Int, EpisodeSaveState> {
    val states = HashMap<Int, EpisodeSaveState>()
    for (item in items) {
        if (item.source != source || item.id != id) continue
        when (item.phase) {
            DownloadPhase.COMPLETED -> states[item.episodeIndex] = EpisodeSaveState.SAVED
            DownloadPhase.ACTIVE -> states.putIfAbsent(item.episodeIndex, EpisodeSaveState.SAVING)
            DownloadPhase.FAILED -> Unit
        }
    }
    return states
}

/**
 * The episodes ticked in the episode sheet's 多选 (#1068), by episode index. [ranging] is 区间选 waiting for its
 * two ends, [rangeFrom] the first end once tapped. Episodes in [EpisodeSaveState] are never ticked.
 */
internal data class EpisodeSelection(
    val picked: Set<Int> = emptySet(),
    val ranging: Boolean = false,
    val rangeFrom: Int? = null,
) {
    /** A tap on [episode]: ticks or unticks it, or ends 区间选 there. */
    fun tap(episode: Int, episodes: List<Episode>, saved: Map<Int, EpisodeSaveState>): EpisodeSelection {
        if (ranging) {
            val from = rangeFrom ?: return copy(rangeFrom = episode)
            return EpisodeSelection(picked + between(from, episode, episodes, saved))
        }
        if (episode in saved) return this
        return copy(picked = if (episode in picked) picked - episode else picked + episode)
    }

    fun all(episodes: List<Episode>, saved: Map<Int, EpisodeSaveState>) =
        EpisodeSelection(selectable(episodes, saved).toSet())

    fun invert(episodes: List<Episode>, saved: Map<Int, EpisodeSaveState>) =
        EpisodeSelection(selectable(episodes, saved).filterNot { it in picked }.toSet())

    fun armRange() = copy(ranging = true, rangeFrom = null)

    /** The ticked episodes in the drama's order, as they go to the queue. */
    fun ordered(episodes: List<Episode>): List<Episode> = episodes.filter { it.index in picked }

    private fun between(a: Int, b: Int, episodes: List<Episode>, saved: Map<Int, EpisodeSaveState>): List<Int> {
        val from = episodes.indexOfFirst { it.index == a }
        val to = episodes.indexOfFirst { it.index == b }
        if (from < 0 || to < 0) return emptyList()
        return episodes.subList(minOf(from, to), maxOf(from, to) + 1).map { it.index }.filterNot { it in saved }
    }

    private fun selectable(episodes: List<Episode>, saved: Map<Int, EpisodeSaveState>) =
        episodes.map { it.index }.filterNot { it in saved }
}

/** The episode sheet's 多选 download: what is saved already, and where the ticked episodes go. */
internal class EpisodeBatch(
    val saved: Map<Int, EpisodeSaveState>,
    val onDownload: (List<Episode>) -> Unit,
)

/** One episode of the drama [session] plays, as the offline queue takes it; [card] is the card it was opened from. */
internal fun episodeDownloadRequest(session: PlaySession, card: MediaCard?, episode: Episode?): DownloadRequest = DownloadRequest(
    source = session.source,
    id = card?.id ?: session.id,
    title = session.title.ifBlank { card?.title.orEmpty() },
    subtitle = episode?.let { it.title.ifBlank { "第 ${it.index + 1} 集" } }.orEmpty(),
    author = session.author.ifBlank { card?.author.orEmpty() },
    cover = session.cover.ifBlank { card?.cover.orEmpty() },
    aspect = if (session.isVertical) "9:16" else "16:9",
    episodeIndex = episode?.index ?: session.currentEpisodeIndex,
    episodeId = episode?.id.orEmpty(),
)

/** The finished downloads of [item]'s drama, one per episode in episode order, so offline play goes on to the next (#1068). */
internal fun offlineEpisodes(items: List<DownloadItem>, item: DownloadItem): List<DownloadItem> =
    items.filter { it.source == item.source && it.id == item.id && it.phase == DownloadPhase.COMPLETED }
        .sortedBy { it.episodeIndex }
        .distinctBy { it.episodeIndex }
