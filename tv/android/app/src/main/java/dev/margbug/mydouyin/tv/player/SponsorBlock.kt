package dev.margbug.mydouyin.tv.player

import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.DrawScope
import dev.margbug.mydouyin.tv.core.SkipSegment

/**
 * SponsorBlock's categories as YouTube 空降助手 shows them on Android (#758): the name a skip names, its
 * color on the progress bar (the desktop's), and whether playing into one skips it. Sponsors, intros and
 * outros skip; the rest are only colored.
 */
internal enum class SponsorCategory(val key: String, val label: String, val color: Color, val autoSkip: Boolean) {
    SPONSOR("sponsor", "赞助广告", Color(0xFF00D400), true),
    SELF_PROMO("selfpromo", "自我推广", Color(0xFFFFFF00), false),
    INTERACTION("interaction", "三连提醒", Color(0xFFCC00FF), false),
    INTRO("intro", "片头", Color(0xFF00FFFF), true),
    OUTRO("outro", "片尾", Color(0xFF0202ED), true),
    PREVIEW("preview", "预告回顾", Color(0xFF008FD6), false),
    PADDING("padding", "凑时长", Color(0xFF9A9A9A), false),
    MUSIC_OFFTOPIC("music_offtopic", "非音乐部分", Color(0xFFFF9900), false),
    FILLER("filler", "离题闲聊", Color(0xFF7300FF), false),
    ;

    companion object {
        fun of(key: String): SponsorCategory? = entries.firstOrNull { it.key == key }
    }
}

/** How long 撤销 stays offered after a skip. */
internal const val SPONSOR_UNDO_MS = 5_000L

/** A skip just made: what it skipped and where playback was, for 撤销. */
data class SponsorSkip(val label: String, val backMs: Long, val atMs: Long)

/** The segment to skip at [positionMs]: one of an auto-skipping category whose stretch holds it, not in [done]. */
internal fun List<SkipSegment>.skipAt(positionMs: Long, done: Set<String>): SkipSegment? = firstOrNull {
    it.action == "skip" && SponsorCategory.of(it.category)?.autoSkip == true && it.id !in done &&
        positionMs >= it.startSec * 1000 && positionMs < it.endSec * 1000 - 500
}

/** The stretches colored on the progress bar: each known category's, not a highlight point or a whole-video label. */
internal fun List<SkipSegment>.barSpans(): List<Pair<SkipSegment, Color>> = mapNotNull { seg ->
    val category = SponsorCategory.of(seg.category) ?: return@mapNotNull null
    (seg to category.color).takeIf { (seg.action == "skip" || seg.action == "mute") && seg.endSec > seg.startSec }
}

/** Colors [segments]' stretches over a progress track [thick] high, [inset] in from either side. */
internal fun DrawScope.drawSkipSegments(segments: List<SkipSegment>, durationMs: Long, thick: Float, inset: Float = 0f) {
    if (durationMs <= 0) return
    val track = size.width - inset * 2
    val top = center.y - thick / 2
    for ((seg, color) in segments.barSpans()) {
        val start = (seg.startSec * 1000 / durationMs).toFloat().coerceIn(0f, 1f)
        val end = (seg.endSec * 1000 / durationMs).toFloat().coerceIn(0f, 1f)
        if (end <= start) continue
        drawRoundRect(color, Offset(inset + track * start, top), Size(track * (end - start), thick), CornerRadius(thick / 2))
    }
}
