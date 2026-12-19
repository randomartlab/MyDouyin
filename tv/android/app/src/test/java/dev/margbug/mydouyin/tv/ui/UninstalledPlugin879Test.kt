package dev.margbug.mydouyin.tv.ui

import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** #879: once 懂片帝 is uninstalled, it is offered nowhere (default platform, platform visibility, mode deck). */
class UninstalledPlugin879Test {
    private val withoutDongpian = Mode.entries.filter { it != Mode.DONGPIAN }.map { ModeInfo(it) }

    @Test
    fun anUninstalledPreinstalledPluginIsNotAMode() {
        assertFalse(Mode.DONGPIAN in ModeGroup.allModes(withoutDongpian))
        assertEquals(listOf(Mode.RENREN, Mode.TVBOX), ModeGroup.VOD_DRAMA.modes(withoutDongpian))
        assertFalse(Mode.DONGPIAN in ModeGroup.visibleModes(emptySet(), withoutDongpian))
    }

    @Test
    fun itComesBackWhenInstalledAgain() {
        val with = withoutDongpian + ModeInfo(Mode.DONGPIAN)
        assertTrue(Mode.DONGPIAN in ModeGroup.allModes(with))
        assertEquals(listOf(Mode.RENREN, Mode.TVBOX, Mode.DONGPIAN), ModeGroup.VOD_DRAMA.modes(with))
    }

    @Test
    fun weReadOnlyAppearsWhileTheMarketPluginIsInstalled() {
        val installed = listOf(ModeInfo(Mode.TVBOX), ModeInfo(Mode.WEREAD, group = "read_listen", isPlugin = true))
        assertTrue(Mode.WEREAD in ModeGroup.READ_LISTEN.modes(installed))
        assertTrue(Mode.WEREAD in ModeGroup.visibleModes(emptySet(), installed))
        assertFalse(Mode.WEREAD in ModeGroup.visibleModes(emptySet(), installed.take(1)))
    }

    @Test
    fun beforeTheCoreAnswersEveryBuiltInIsShown() {
        assertEquals(Mode.entries, ModeGroup.allModes(emptyList()))
        // A list that names only some modes still keeps the other built-ins.
        assertTrue(Mode.LIVE in ModeGroup.allModes(listOf(ModeInfo(Mode.TVBOX))))
    }
}
