package dev.margbug.mydouyin.tv.player

import dev.margbug.mydouyin.tv.core.DanmakuItem

enum class BulletKind { SCROLL, TOP, BOTTOM }

/**
 * Turns the player's stepped position (it moves in renderer-sized jumps) into a monotonic clock
 * that advances every display frame, as iOS `DanmakuClockSmoother`: it predicts from the last
 * output at the playback rate, eases a quarter of the way toward the player each frame, never leads
 * a stalled player by more than [MAX_STALL_LEAD_MS], and snaps on a seek. Pure, so it is unit-tested.
 */
class DanmakuClockSmoother {
    private var lastOutput = Double.NaN
    private var lastMedia = 0.0
    private var lastHostMs = 0.0

    fun reset() {
        lastOutput = Double.NaN
        lastMedia = 0.0
        lastHostMs = 0.0
    }

    /** The smoothed media time for [mediaMs] read at [hostNanos]; [rate] is 0 while paused or buffering. */
    fun sample(mediaMs: Long, rate: Float, hostNanos: Long): Long {
        val media = mediaMs.toDouble()
        val host = hostNanos / 1_000_000.0
        if (!rate.isFinite() || rate <= 0f) {
            reset()
            return mediaMs
        }
        val prev = lastOutput
        if (prev.isNaN()) return snap(media, host)
        val predicted = prev + (host - lastHostMs).coerceAtLeast(0.0) * rate
        if (media < lastMedia - BACKWARD_SEEK_MS || media > predicted + FORWARD_SEEK_MS) return snap(media, host)
        val advanced = media > lastMedia + 0.5
        if (media > lastMedia) lastMedia = media
        val error = media - predicted
        val candidate = if (error > 1.0 || (advanced && error < -1.0)) predicted + error * 0.25 else predicted
        val out = maxOf(prev, minOf(candidate, media + MAX_STALL_LEAD_MS))
        lastOutput = out
        lastHostMs = host
        return out.toLong()
    }

    private fun snap(media: Double, host: Double): Long {
        lastOutput = media
        lastMedia = media
        lastHostMs = host
        return media.toLong()
    }

    companion object {
        const val MAX_STALL_LEAD_MS = 120.0
        const val BACKWARD_SEEK_MS = 80.0
        const val FORWARD_SEEK_MS = 300.0
    }
}

/**
 * The core's `danmakuBlock` words. A word matches anywhere in the text, ignoring case; a word written
 * as `/pattern/` is a regular expression. A pattern that does not compile is dropped.
 */
class DanmakuFilter(rules: List<String>) {
    private val words = ArrayList<String>()
    private val patterns = ArrayList<Regex>()

    init {
        for (rule in rules.map { it.trim() }.filter { it.isNotEmpty() }) {
            if (rule.length > 2 && rule.startsWith('/') && rule.endsWith('/')) {
                runCatching { Regex(rule.substring(1, rule.length - 1), RegexOption.IGNORE_CASE) }.getOrNull()?.let(patterns::add)
            } else {
                words += rule
            }
        }
    }

    fun isBlocked(text: String): Boolean =
        text.isBlank() || words.any { text.contains(it, ignoreCase = true) } || patterns.any { it.containsMatchIn(text) }
}

/** A session's VOD danmaku: the [items] fetched, by time, while the segments in [pending] are on their way. */
data class VodDanmaku(val sessionId: String = "", val items: List<DanmakuItem> = emptyList(), val pending: Set<Int> = emptySet()) {
    /** This list if it is [id]'s, else a fresh one for [id]. */
    fun of(id: String): VodDanmaku = if (sessionId == id) this else VodDanmaku(id)
}

/** A danmaku on screen: [lane] is its row inside the danmaku area, [startMs] when it entered. */
data class Bullet(val text: String, val color: Long, val kind: BulletKind, val lane: Int, val startMs: Long, val size: Int)

/**
 * Decides which danmaku are on screen at a playback position. It is pure (no Android types) so the
 * overlay only draws what [tick] returns. Lanes never overlap: a scrolling line keeps its lane until
 * its tail has cleared the right edge, and [density] caps how many are on screen at once.
 */
class DanmakuScheduler(
    laneCount: Int = 8,
    val scrollMs: Long = 8_000,
    val fixedMs: Long = 4_000,
    /** Width of one character as a fraction of the screen width, for lane spacing. */
    private val charFraction: Float = 0.022f,
) {
    private data class Entry(val timeMs: Long, val item: DanmakuItem)

    private val entries = ArrayDeque<Entry>()
    private var filter = DanmakuFilter(emptyList())
    private val seen = HashSet<Pair<Long, String>>()
    private var cursor = 0
    private var lastPosMs = Long.MIN_VALUE
    private val active = ArrayList<Bullet>()
    /** Per scrolling lane: when its last line entered and how many characters it has. */
    private var laneStart = LongArray(laneCount) { Long.MIN_VALUE }
    private var laneChars = IntArray(laneCount)
    private var fixedFreeAt = LongArray(laneCount) { Long.MIN_VALUE }

    var density: Float = 0.6f

    var laneCount: Int = laneCount
        set(value) {
            val v = value.coerceAtLeast(1)
            if (v == field) return
            field = v
            laneStart = LongArray(v) { Long.MIN_VALUE }
            laneChars = IntArray(v)
            fixedFreeAt = LongArray(v) { Long.MIN_VALUE }
            active.removeAll { it.lane >= v }
        }

    private val maxOnScreen: Int get() = (laneCount * 4 * density).toInt().coerceAtLeast(1)

    fun setBlockRules(raw: String) = setBlockRules(raw.lines())

    fun isBlocked(text: String): Boolean = filter.isBlocked(text)

    fun setBlockRules(rules: List<String>) {
        filter = DanmakuFilter(rules)
        active.removeAll { isBlocked(it.text) }
    }

    /** Adds a segment of VOD danmaku; repeats of the same (time, text) are dropped. */
    fun add(items: List<DanmakuItem>) {
        val fresh = items.map { Entry((it.timeSec * 1000).toLong(), it) }
            .filter { seen.add(it.timeMs to it.item.text) }
        if (fresh.isEmpty()) return
        entries.addAll(fresh)
        entries.sortBy { it.timeMs }
        if (lastPosMs != Long.MIN_VALUE) cursor = firstAtOrAfter(lastPosMs + 1)
    }

    /**
     * Live danmaku have no media time; they enter at [nowMs] on the caller's clock. A live room never
     * ends, so only the newest [MAX_LIVE_ENTRIES] are kept, shown or not.
     */
    fun pushLive(item: DanmakuItem, nowMs: Long) {
        entries.add(Entry(nowMs, item))
        val excess = entries.size - MAX_LIVE_ENTRIES
        if (excess > 0) {
            entries.subList(0, excess).clear()
            cursor = (cursor - excess).coerceAtLeast(0)
        }
    }

    internal val entryCount: Int get() = entries.size

    /** Every line added, by time, shown or not. */
    fun loaded(): List<DanmakuItem> = entries.map { it.item }

    fun clear() {
        entries.clear()
        seen.clear()
        reset(Long.MIN_VALUE)
    }

    /**
     * Bullets on screen at [posMs]. Going backwards by more than [BACKWARD_JITTER_MS] reschedules from
     * there, so the player's small clock corrections keep the screen; jumping forwards skips whatever is
     * more than [CATCH_UP_MS] old, so a seek never floods the screen. A paused player repeats its
     * position, which leaves every bullet where it is.
     */
    fun tick(posMs: Long, paused: Boolean = false): List<Bullet> {
        if (paused) return active.toList()
        if (lastPosMs == Long.MIN_VALUE || posMs + BACKWARD_JITTER_MS < lastPosMs) reset(posMs)
        while (cursor < entries.size && entries[cursor].timeMs <= posMs) {
            val e = entries[cursor++]
            if (posMs - e.timeMs >= CATCH_UP_MS) continue
            if (!isBlocked(e.item.text)) place(e)
        }
        active.removeAll { posMs - it.startMs > if (it.kind == BulletKind.SCROLL) scrollMs else fixedMs }
        lastPosMs = maxOf(posMs, lastPosMs)
        return active.toList()
    }

    private fun place(e: Entry) {
        if (active.size >= maxOnScreen) return
        val kind = kindOf(e.item.mode)
        val chars = e.item.text.length
        val lane = if (kind == BulletKind.SCROLL) {
            laneStart.indices.firstOrNull { scrollLaneFree(it, e.timeMs, chars) }?.also {
                laneStart[it] = e.timeMs
                laneChars[it] = chars
            }
        } else {
            val order = if (kind == BulletKind.BOTTOM) fixedFreeAt.indices.reversed() else fixedFreeAt.indices
            order.firstOrNull { fixedFreeAt[it] <= e.timeMs }?.also { fixedFreeAt[it] = e.timeMs + fixedMs }
        } ?: return
        active += Bullet(e.item.text, colorOf(e.item.color), kind, lane, e.timeMs, e.item.size)
    }

    /**
     * Lines cross the screen in [scrollMs], so a longer line moves faster. A new line may enter a
     * lane once the last one's tail is on screen and, being faster, it cannot reach that tail
     * before the last one leaves: both reduce to waiting the longer of the two lines' hold times.
     */
    private fun scrollLaneFree(lane: Int, atMs: Long, chars: Int): Boolean {
        val start = laneStart[lane]
        if (start == Long.MIN_VALUE) return true
        return atMs - start >= maxOf(laneHoldMs(laneChars[lane]), laneHoldMs(chars))
    }

    /** Time for a line of [chars] characters to fully enter, plus a small gap. */
    fun laneHoldMs(chars: Int): Long {
        val w = chars * charFraction
        return (scrollMs * w / (1f + w)).toLong() + 300
    }

    private fun reset(posMs: Long) {
        active.clear()
        laneStart.fill(Long.MIN_VALUE)
        fixedFreeAt.fill(Long.MIN_VALUE)
        cursor = if (posMs == Long.MIN_VALUE) 0 else firstAtOrAfter(posMs - CATCH_UP_MS + 1)
        lastPosMs = posMs
    }

    private fun firstAtOrAfter(ms: Long): Int {
        var lo = 0
        var hi = entries.size
        while (lo < hi) {
            val mid = (lo + hi) ushr 1
            if (entries[mid].timeMs < ms) lo = mid + 1 else hi = mid
        }
        return lo
    }

    companion object {
        const val CATCH_UP_MS = 1_000L
        const val BACKWARD_JITTER_MS = 150L
        const val MAX_LIVE_ENTRIES = 512

        /** Bilibili modes 4/5 are bottom/top fixed; words are accepted too. */
        fun kindOf(mode: String): BulletKind = when (mode.lowercase()) {
            "4", "bottom" -> BulletKind.BOTTOM
            "5", "top" -> BulletKind.TOP
            else -> BulletKind.SCROLL
        }

        /** `16777215`, `#ffffff` or `ffffff` → opaque ARGB; anything else is white. */
        fun colorOf(color: String): Long {
            val c = color.trim()
            val rgb = when {
                c.isEmpty() -> 0xFFFFFF
                c.startsWith("#") -> c.drop(1).toLongOrNull(16)
                c.all { it.isDigit() } -> c.toLongOrNull()
                else -> c.toLongOrNull(16)
            } ?: 0xFFFFFF
            return 0xFF000000 or (rgb and 0xFFFFFF)
        }
    }
}
