package dev.margbug.mydouyin.tv.ui

import dev.margbug.mydouyin.tv.core.Aspect
import dev.margbug.mydouyin.tv.core.ChannelKind
import dev.margbug.mydouyin.tv.core.ChannelTab
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import dev.margbug.mydouyin.tv.core.TvSettings
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Verifies #414 categorized settings, platform visibility toggling, and per-platform filtering. */
class SettingsPaneTest {
    @Test
    fun settingsCategoriesCoverAllFourSections() {
        assertEquals(
            listOf("通用与播放", "弹幕与字幕", "平台管理", "平台与账号"),
            SettingsCategory.entries.map { it.title },
        )
    }

    @Test
    fun hidingPlatformsFiltersPlatformSpecificSettingsAndAccountRows() {
        // All enabled: short-video settings, TikTok region, and all 9 non-TVBox accounts show.
        val allVisible = platformSettingsVisibility(emptySet())
        assertTrue(allVisible.showShortVideoQuality)
        assertTrue(allVisible.showShortVideoSkipLive)
        assertTrue(allVisible.showDouyinOptions)
        assertTrue(allVisible.showTikTokRegion)
        assertEquals("抖音 / TikTok", shortVideoSettingsHeader(emptySet()))
        assertEquals(Mode.entries.filter { it != Mode.TVBOX }, allVisible.accountModes)

        // Hide TikTok only: Douyin settings (including 精选 toggle) stay, TikTok region & TikTok account disappear.
        val noTikTok = setOf(Mode.TIKTOK)
        val visNoTikTok = platformSettingsVisibility(noTikTok)
        assertTrue(visNoTikTok.showShortVideoQuality)
        assertTrue(visNoTikTok.showShortVideoSkipLive)
        assertTrue(visNoTikTok.showDouyinOptions)
        assertFalse(visNoTikTok.showTikTokRegion)
        assertEquals("抖音", shortVideoSettingsHeader(noTikTok))
        assertFalse(Mode.TIKTOK in visNoTikTok.accountModes)
        assertTrue(Mode.DOUYIN in visNoTikTok.accountModes)

        // Hide Douyin only: TikTok settings & region stay, Douyin 精选 toggle & account disappear.
        val noDouyin = setOf(Mode.DOUYIN)
        val visNoDouyin = platformSettingsVisibility(noDouyin)
        assertTrue(visNoDouyin.showShortVideoQuality)
        assertTrue(visNoDouyin.showShortVideoSkipLive)
        assertFalse(visNoDouyin.showDouyinOptions)
        assertTrue(visNoDouyin.showTikTokRegion)
        assertEquals("TikTok", shortVideoSettingsHeader(noDouyin))
        assertFalse(Mode.DOUYIN in visNoDouyin.accountModes)
        assertTrue(Mode.TIKTOK in visNoDouyin.accountModes)

        // Hide both Douyin and TikTok: all short-video settings disappear.
        val noShortVideo = setOf(Mode.DOUYIN, Mode.TIKTOK)
        val visNoShort = platformSettingsVisibility(noShortVideo)
        assertFalse(visNoShort.showShortVideoQuality)
        assertFalse(visNoShort.showShortVideoSkipLive)
        assertFalse(visNoShort.showDouyinOptions)
        assertFalse(visNoShort.showTikTokRegion)
        assertFalse(Mode.DOUYIN in visNoShort.accountModes)
        assertFalse(Mode.TIKTOK in visNoShort.accountModes)

        // Hide every account-backed platform (leaving only TVBox): account list is empty.
        val onlyTvBoxHidden = Mode.entries.filter { it != Mode.TVBOX }.toSet()
        assertTrue(platformSettingsVisibility(onlyTvBoxHidden).accountModes.isEmpty())
    }

    @Test
    fun toggleModeVisibilityBlocksLastVisibleModeAndFallsBackActiveAndDefaultMode() {
        val base = TvSettings(defaultMode = Mode.DOUYIN)

        // Hiding the currently active & default mode moves both to the first visible mode.
        val hidActive = toggleModeVisibility(base, activeMode = Mode.DOUYIN, target = Mode.DOUYIN)
        assertFalse(hidActive.blockedLastVisible)
        assertEquals(listOf(Mode.DOUYIN), hidActive.settings.hiddenModes)
        assertEquals(Mode.TVBOX, hidActive.settings.defaultMode)
        assertEquals(Mode.TVBOX, hidActive.fallbackActiveMode)

        // Hiding an inactive non-default mode leaves activeMode and defaultMode untouched.
        val hidOther = toggleModeVisibility(hidActive.settings, activeMode = Mode.TVBOX, target = Mode.TIKTOK)
        assertFalse(hidOther.blockedLastVisible)
        assertEquals(listOf(Mode.DOUYIN, Mode.TIKTOK), hidOther.settings.hiddenModes)
        assertEquals(Mode.TVBOX, hidOther.settings.defaultMode)
        assertNull(hidOther.fallbackActiveMode)

        // Re-enabling a hidden mode removes it from hiddenModes.
        val reenabled = toggleModeVisibility(hidOther.settings, activeMode = Mode.TVBOX, target = Mode.DOUYIN)
        assertFalse(reenabled.blockedLastVisible)
        assertEquals(listOf(Mode.TIKTOK), reenabled.settings.hiddenModes)
        assertNull(reenabled.fallbackActiveMode)

        // Attempting to hide the last remaining enabled platform is blocked.
        val nineHidden = Mode.entries.filter { it != Mode.BILI }
        val almostAllHidden = TvSettings(defaultMode = Mode.BILI, hiddenModes = nineHidden)
        val blocked = toggleModeVisibility(almostAllHidden, activeMode = Mode.BILI, target = Mode.BILI)
        assertTrue(blocked.blockedLastVisible)
        assertEquals(almostAllHidden, blocked.settings)
        assertNull(blocked.fallbackActiveMode)
    }

    @Test
    fun nextDefaultModeAndStartupModeSkipHiddenPlatforms() {
        val hidden = Mode.entries.filter { it != Mode.BILI && it != Mode.XIMALAYA }.toSet()
        // Only BILI and XIMALAYA are visible.
        assertEquals(Mode.XIMALAYA, nextDefaultMode(Mode.BILI, hidden))
        assertEquals(Mode.BILI, nextDefaultMode(Mode.XIMALAYA, hidden))
        assertEquals(Mode.BILI, nextDefaultMode(Mode.TVBOX, hidden))

        val allInfos = Mode.entries.map { ModeInfo(it) }
        assertEquals(Mode.BILI, startupMode(Mode.DOUYIN, allInfos, hidden))
        assertEquals(Mode.XIMALAYA, startupMode(Mode.XIMALAYA, allInfos, hidden))
    }

    @Test
    fun dynamicPluginParticipatesInVisibilityDefaultModeAndAccountFiltering() {
        val nova = Mode.of("novavod")
        val novaWithAuth = ModeInfo(
            id = nova,
            name = "NovaVOD",
            label = "新影视",
            group = "vod_drama",
            accentColor = "#8B5CF6",
            isPlugin = true,
            capabilities = listOf("home", "cookie_auth"),
        )
        val allInfos = Mode.entries.map { ModeInfo(it) } + novaWithAuth

        assertTrue(nova in platformSettingsVisibility(emptySet(), allInfos).accountModes)
        assertFalse(nova in platformSettingsVisibility(setOf(nova), allInfos).accountModes)

        val novaNoAuth = novaWithAuth.copy(capabilities = listOf("home", "search"))
        assertFalse(nova in platformSettingsVisibility(emptySet(), Mode.entries.map { ModeInfo(it) } + novaNoAuth).accountModes)

        assertEquals(nova, startupMode(nova, allInfos))
        assertEquals(Mode.TVBOX, startupMode(nova, allInfos, setOf(nova)))
        assertEquals(nova, nextDefaultMode(Mode.DONGPIAN, emptySet(), allInfos))
    }

    @Test
    fun tvboxProxySummaryReflectsDirectDefaultAndOptInModes() {
        assertEquals("关（默认直连）", tvboxProxySummary(TvSettings()))
        assertEquals("关（默认直连）", tvboxProxySummary(TvSettings(proxyUrl = "http://192.168.1.2:7890", tvboxUseProxy = false)))
        assertEquals("开 · 跟随系统代理", tvboxProxySummary(TvSettings(proxyUrl = "", tvboxUseProxy = true)))
        assertEquals("开 · http://192.168.1.2:7890", tvboxProxySummary(TvSettings(proxyUrl = "http://192.168.1.2:7890", tvboxUseProxy = true)))
    }

    @Test
    fun gridFeedAspectUsesLandscapeForDouyinPicksWithoutBreakingVerticalShortFeeds() {
        val picksTab = ChannelTab("picks", "精选", ChannelKind.GRID)
        val recommendTab = ChannelTab("recommend", "推荐", ChannelKind.SHORT_FEED)
        val followTab = ChannelTab("follow", "关注", ChannelKind.GRID)
        val landscapeCard = MediaCard(Mode.DOUYIN, "jx-1", aspect = Aspect.LANDSCAPE, isVertical = false)
        val portraitCard = MediaCard(Mode.DOUYIN, "dy-2", aspect = Aspect.VERTICAL, isVertical = true)

        assertEquals(Aspect.LANDSCAPE, gridFeedAspect(Mode.DOUYIN, isVerticalMode = true, picksTab, emptyList()))
        assertEquals(Aspect.LANDSCAPE, gridFeedAspect(Mode.DOUYIN, isVerticalMode = true, picksTab, listOf(landscapeCard)))
        assertEquals(
            Aspect.VERTICAL,
            gridFeedAspect(Mode.DOUYIN, isVerticalMode = true, recommendTab, listOf(landscapeCard, portraitCard)),
        )
        assertEquals(
            Aspect.VERTICAL,
            gridFeedAspect(Mode.DOUYIN, isVerticalMode = true, followTab, listOf(portraitCard)),
        )
        assertEquals(
            Aspect.LANDSCAPE,
            gridFeedAspect(Mode.DOUYIN, isVerticalMode = true, followTab, listOf(landscapeCard)),
        )
    }
}
