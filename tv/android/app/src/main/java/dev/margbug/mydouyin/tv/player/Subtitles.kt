package dev.margbug.mydouyin.tv.player

/** One timed caption; a bilingual cue carries one line per language, primary first. */
data class Cue(val startMs: Long, val endMs: Long, val lines: List<String>)

/** What a compact subtitle pill shows: the primary line, and the translation under it when there is one. */
data class SubtitleDisplayCue(val primary: String, val secondary: String?)

/** Parses WebVTT and SRT (the core serves either, contract §6 `/api/v1/subtitle`). */
object SubtitleParser {
    private val TIMING = Regex("""((?:\d+:)?\d{1,2}:\d{2}[.,]\d{1,3})\s*-->\s*((?:\d+:)?\d{1,2}:\d{2}[.,]\d{1,3})""")
    private val TAG = Regex("""<[^>]+>|\{\\[^}]*\}""")

    fun parse(text: String): List<Cue> {
        val cues = ArrayList<Cue>()
        val blocks = text.replace("\r\n", "\n").replace('\r', '\n').trimStart('\uFEFF').split(Regex("\n\\s*\n"))
        for (block in blocks) {
            val lines = block.lines()
            val timingAt = lines.indexOfFirst { TIMING.containsMatchIn(it) }
            if (timingAt < 0) continue
            val m = TIMING.find(lines[timingAt]) ?: continue
            val body = lines.drop(timingAt + 1)
                .map { it.replace(TAG, "").replace("&nbsp;", " ").replace("&amp;", "&").replace("&lt;", "<").replace("&gt;", ">").trim() }
                .filter { it.isNotEmpty() }
            if (body.isEmpty()) continue
            cues += Cue(timestamp(m.groupValues[1]), timestamp(m.groupValues[2]), body)
        }
        cues.sortBy { it.startMs }
        return cues
    }

    /** `hh:mm:ss.mmm`, `mm:ss.mmm` or SRT's `hh:mm:ss,mmm`. */
    fun timestamp(s: String): Long {
        val (clock, fraction) = s.replace(',', '.').split('.').let { it[0] to it.getOrElse(1) { "0" } }
        val parts = clock.split(':').map { it.toLong() }
        val seconds = parts.fold(0L) { acc, v -> acc * 60 + v }
        return seconds * 1000 + fraction.padEnd(3, '0').take(3).toLong()
    }
}

/** Sorted cues with a lookup by playback position. */
class CueTrack(private val cues: List<Cue>, private val bilingual: Boolean) {
    private val starts = LongArray(cues.size) { cues[it].startMs }

    /** Lines to show at [positionMs]; a bilingual track shows only its primary line when [showBoth] is off. */
    fun linesAt(positionMs: Long, showBoth: Boolean): List<String> {
        var i = starts.binarySearch(positionMs).let { if (it >= 0) it else -it - 2 }
        // Last cue starting at this exact time wins its slot; earlier ones may still overlap.
        while (i + 1 < starts.size && starts[i + 1] == positionMs) i++
        val out = ArrayList<String>(2)
        var j = i
        var scanned = 0
        while (j >= 0 && scanned < 8) {
            val c = cues[j]
            if (positionMs < c.endMs) out.addAll(0, if (bilingual && !showBoth) c.lines.take(1) else c.lines)
            j--
            scanned++
        }
        return out
    }

    /** A mono caption keeps its line breaks. Only bilingual tracks have a translation. */
    fun displayAt(positionMs: Long, showBoth: Boolean): SubtitleDisplayCue? {
        val lines = linesAt(positionMs, showBoth)
        if (lines.isEmpty()) return null
        if (!bilingual || !showBoth) return SubtitleDisplayCue(lines.joinToString("\n"), null)
        return SubtitleDisplayCue(lines.first(), lines.drop(1).joinToString(" ").ifEmpty { null })
    }

    val all: List<Cue> get() = cues
}
