package dev.margbug.mydouyin.tv.ui

import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo

/**
 * Scheme B's 6 top-level mode groups on Android TV, preserving static defaults for the 11
 * built-in [Mode] engines and dynamically folding runtime-installed plugins into their declared group.
 */
enum class ModeGroup(
    val groupId: String,
    val title: String,
    val modes: List<Mode>,
) {
    SHORT_VIDEO("short_video", "短视频", listOf(Mode.DOUYIN, Mode.TIKTOK)),
    HONGGUO("hongguo", "红果短剧", listOf(Mode.HONGGUO)),
    VIDEO_COMMUNITY("video_community", "视频社区", listOf(Mode.BILI, Mode.YOUTUBE)),
    VOD_DRAMA("vod_drama", "影视剧集", listOf(Mode.RENREN, Mode.TVBOX, Mode.DONGPIAN)),
    LIVE_HUB("live_hub", "聚合直播", listOf(Mode.LIVE)),
    READ_LISTEN("read_listen", "阅读听书", listOf(Mode.FANQIE, Mode.XIMALAYA));

    val isMulti: Boolean get() = modes.size > 1

    fun isMulti(modeInfos: List<ModeInfo>): Boolean = modes(modeInfos).size > 1

    /** All modes belonging to this group, combining static defaults with dynamic [modeInfos] from Core. */
    fun modes(modeInfos: List<ModeInfo>): List<Mode> {
        if (modeInfos.isEmpty()) return modes
        val out = ArrayList<Mode>(modes.size + 4)
        for (m in modes) {
            if (of(m, modeInfos) == this && installed(m, modeInfos)) {
                out.add(m)
            }
        }
        for (info in modeInfos) {
            val m = info.id
            if (m !in out && of(m, modeInfos) == this) {
                out.add(m)
            }
        }
        return out
    }

    /** Modes in this group that are not in [hidden]. */
    fun visibleModes(hidden: Set<Mode> = emptySet(), modeInfos: List<ModeInfo> = emptyList()): List<Mode> {
        val all = modes(modeInfos)
        return if (hidden.isEmpty()) all else all.filter { it !in hidden }
    }

    /** Visible sibling modes in this group other than [mode], in group order. */
    fun siblingsOf(mode: Mode, hidden: Set<Mode> = emptySet(), modeInfos: List<ModeInfo> = emptyList()): List<Mode> =
        visibleModes(hidden, modeInfos).filter { it != mode }

    /** Returns the next visible mode in this group after [mode], cycling around, or null when no visible sibling exists. */
    fun siblingOf(mode: Mode, hidden: Set<Mode> = emptySet(), modeInfos: List<ModeInfo> = emptyList()): Mode? {
        val vis = visibleModes(hidden, modeInfos)
        val idx = vis.indexOf(mode)
        return when {
            vis.size <= 1 -> null
            idx >= 0 -> vis[(idx + 1) % vis.size]
            else -> vis.firstOrNull { it != mode }
        }
    }

    companion object {
        private val byMode: Map<Mode, ModeGroup> = buildMap {
            for (group in ModeGroup.entries) {
                for (mode in group.modes) {
                    put(mode, group)
                }
            }
        }

        fun fromGroupId(raw: String): ModeGroup = when (raw.trim().lowercase()) {
            "short_video" -> SHORT_VIDEO
            "hongguo" -> HONGGUO
            "video_community" -> VIDEO_COMMUNITY
            "vod_drama" -> VOD_DRAMA
            "live_hub" -> LIVE_HUB
            "read_listen" -> READ_LISTEN
            else -> VOD_DRAMA
        }

        fun of(mode: Mode, modeInfos: List<ModeInfo> = emptyList()): ModeGroup {
            if (modeInfos.isNotEmpty()) {
                val info = modeInfos.firstOrNull { it.id == mode }
                if (info != null && info.group.isNotBlank()) {
                    return fromGroupId(info.group)
                }
            }
            return byMode[mode] ?: VOD_DRAMA
        }

        /** A preinstalled plugin counts only while the core lists it: once uninstalled it is not a mode (#879). */
        internal fun installed(mode: Mode, modeInfos: List<ModeInfo>): Boolean =
            mode !in Mode.removable || modeInfos.any { it.id == mode }

        /** Groups that have at least one visible mode after filtering out [hidden]. */
        fun visibleGroups(hidden: Set<Mode> = emptySet(), modeInfos: List<ModeInfo> = emptyList()): List<ModeGroup> =
            if (hidden.isEmpty() && modeInfos.isEmpty()) entries else entries.filter { it.visibleModes(hidden, modeInfos).isNotEmpty() }

        /** All known modes in canonical built-in + dynamic plugin order. */
        fun allModes(modeInfos: List<ModeInfo> = emptyList()): List<Mode> {
            if (modeInfos.isEmpty()) return Mode.entries
            val out = ArrayList<Mode>(Mode.entries.size + modeInfos.size)
            Mode.entries.filterTo(out) { installed(it, modeInfos) }
            for (info in modeInfos) {
                if (info.id !in out) {
                    out.add(info.id)
                }
            }
            return out
        }

        /** All visible modes in canonical order. */
        fun visibleModes(hidden: Set<Mode> = emptySet(), modeInfos: List<ModeInfo> = emptyList()): List<Mode> {
            val all = allModes(modeInfos)
            return if (hidden.isEmpty()) all else all.filter { it !in hidden }
        }
    }
}

/**
 * Tracks the last-used [Mode] within each [ModeGroup] so returning to a multi-mode group
 * restores the user's preferred sub-mode.
 */
data class ModeGroupMemory(
    private val remembered: Map<ModeGroup, Mode> = emptyMap(),
) {
    fun remember(mode: Mode, modeInfos: List<ModeInfo> = emptyList()): ModeGroupMemory {
        val group = ModeGroup.of(mode, modeInfos)
        return if (remembered[group] == mode) this else ModeGroupMemory(remembered + (group to mode))
    }

    /** Returns [currentMode] if it is visible in [group], else the remembered visible mode, else its first visible mode. */
    fun primaryMode(
        group: ModeGroup,
        currentMode: Mode,
        hidden: Set<Mode> = emptySet(),
        modeInfos: List<ModeInfo> = emptyList(),
    ): Mode {
        val allInGroup = group.modes(modeInfos)
        val visible = group.visibleModes(hidden, modeInfos).ifEmpty { allInGroup }
        return when {
            currentMode in visible -> currentMode
            else -> remembered[group]?.takeIf { it in visible } ?: visible.first()
        }
    }

    fun encode(): String = remembered.entries
        .sortedBy { it.key.ordinal }
        .joinToString(",") { (group, mode) -> "${group.name}=${mode.id}" }

    companion object {
        fun decode(raw: String?, modeInfos: List<ModeInfo> = emptyList()): ModeGroupMemory {
            if (raw.isNullOrBlank()) return ModeGroupMemory()
            val parsed = buildMap {
                for (entry in raw.split(',')) {
                    val sep = entry.indexOf('=')
                    if (sep <= 0) continue
                    val group = ModeGroup.entries.firstOrNull { it.name == entry.substring(0, sep) } ?: continue
                    val mode = Mode.fromId(entry.substring(sep + 1)) ?: continue
                    val validInGroup = when {
                        modeInfos.isNotEmpty() -> mode in group.modes(modeInfos)
                        mode in Mode.entries -> mode in group.modes
                        else -> true
                    }
                    if (validInGroup) put(group, mode)
                }
            }
            return ModeGroupMemory(parsed)
        }
    }
}
