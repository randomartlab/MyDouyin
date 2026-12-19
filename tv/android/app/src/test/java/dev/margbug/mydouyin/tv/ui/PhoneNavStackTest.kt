package dev.margbug.mydouyin.tv.ui

import android.app.Application
import android.content.Context
import android.net.Uri
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import dev.margbug.mydouyin.tv.DeepLink
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.parseDeepLink
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.KeyPhase
import dev.margbug.mydouyin.tv.remote.OpenAction
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.remote.openActionFor
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowLooper

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class PhoneNavStackTest {
    private lateinit var vm: AppViewModel

    @Before
    fun setUp() {
        val app = ApplicationProvider.getApplicationContext<Application>()
        app.getSharedPreferences("browsing", Context.MODE_PRIVATE).edit().clear().commit()
        if (app.applicationInfo.nativeLibraryDir == null) app.applicationInfo.nativeLibraryDir = app.cacheDir.absolutePath
        vm = AppViewModel(app)
        ShadowLooper.idleMainLooper()
    }

    @After
    fun tearDown() {
        runCatching { vm.playback.close() }
        // Drain Compose snapshot dispatches before Robolectric resets the main looper.
        ShadowLooper.idleMainLooper()
    }

    private fun back() = vm.onKey(KeyInput(RemoteKey.BACK, KeyPhase.DOWN))

    private val video = MediaCard(Mode.BILI, "BV1", "番剧第一集", author = "UP 主", authorId = "42")
    private val other = MediaCard(Mode.BILI, "BV2", "相关视频")

    @Test
    fun touchBackStepsThroughStackedDetailAndCreatorPages() {
        vm.setTouchRouting(true)
        vm.openDetail(video)
        vm.openCreator(video)
        vm.openDetail(other)
        assertEquals(RemoteState.DetailSheet, vm.remote)
        assertEquals(3, vm.phoneNav.depth)

        assertTrue(back())
        assertEquals(RemoteState.CreatorSheet, vm.remote)
        assertEquals("42", vm.creator?.authorId)

        assertTrue(back())
        assertEquals(RemoteState.DetailSheet, vm.remote)
        assertEquals(video, vm.detail?.card)

        back()
        assertEquals(RemoteState.BrowseContent, vm.remote)
        assertEquals(0, vm.phoneNav.depth)
    }

    @Test
    fun aPageOpenedFromTheTabsStartsANewStack() {
        vm.setTouchRouting(true)
        vm.openDetail(video)
        vm.openCreator(video)
        back()
        back()
        vm.openDetail(other)
        assertEquals(1, vm.phoneNav.depth)
        back()
        assertEquals(RemoteState.BrowseContent, vm.remote)
    }

    @Test
    fun tvKeepsSingleDepthBack() {
        vm.openDetail(video)
        vm.openCreator(video)
        back()
        assertEquals(RemoteState.BrowseContent, vm.remote)
        assertEquals(0, vm.phoneNav.depth)
    }

    @Test
    fun touchTapsPlayAtOnceWhileTvStillOpensDetail() {
        val series = MediaCard(Mode.RENREN, "s1", "长剧", totalEpisodes = 40)
        vm.openCard(series)
        assertEquals(RemoteState.DetailSheet, vm.remote)

        back()
        vm.setTouchRouting(true)
        vm.openCard(series)
        assertTrue(vm.remote is RemoteState.LongPlayer)
    }

    @Test
    fun phoneCardRoutesFollowIos() {
        val routes = mapOf(
            MediaCard(Mode.BILI, "BV9", totalEpisodes = 12) to PhoneCardRoute.LONG_PLAYER,
            MediaCard(Mode.TVBOX, "v1") to PhoneCardRoute.LONG_PLAYER,
            MediaCard(Mode.DONGPIAN, "d1") to PhoneCardRoute.LONG_PLAYER,
            MediaCard(Mode.XIMALAYA, "album") to PhoneCardRoute.LONG_PLAYER,
            MediaCard(Mode.FANQIE, "book") to PhoneCardRoute.READER,
            MediaCard(Mode.DOUYIN, "7001") to PhoneCardRoute.SHORT_FEED,
            MediaCard(Mode.TIKTOK, "t1") to PhoneCardRoute.SHORT_FEED,
            MediaCard(Mode.HONGGUO, "drama") to PhoneCardRoute.SHORT_FEED,
            MediaCard(Mode.DOUYIN, "mix:1") to PhoneCardRoute.DETAIL,
            MediaCard(Mode.DOUYIN, "user:abc") to PhoneCardRoute.CREATOR,
            MediaCard(Mode.BILI, "dyn:1") to PhoneCardRoute.DYNAMIC_POST,
            MediaCard(Mode.BILI, "room", isLive = true) to PhoneCardRoute.LIVE_PLAYER,
            MediaCard(Mode.LIVE, "huya:1") to PhoneCardRoute.LIVE_PLAYER,
        )
        routes.forEach { (card, route) -> assertEquals(card.toString(), route, phoneCardRouteFor(card)) }
        // TV routing is unchanged: series still open their detail first.
        assertEquals(OpenAction.DETAIL, openActionFor(MediaCard(Mode.TVBOX, "v1")))
        assertEquals(OpenAction.DETAIL, openActionFor(MediaCard(Mode.BILI, "BV9", totalEpisodes = 12)))
    }

    @Test
    fun phonesStayPhonesInLandscapeAndWideWindowsAreTablets() {
        assertEquals(TouchLayout.Phone, touchLayoutFor(390.dp, 844.dp))
        assertEquals(TouchLayout.Phone, touchLayoutFor(844.dp, 390.dp))
        assertEquals(TouchLayout.Phone, touchLayoutFor(932.dp, 430.dp))
        assertEquals(TouchLayout.Tablet, touchLayoutFor(960.dp, 540.dp))
        assertEquals(TouchLayout.Tablet, touchLayoutFor(1280.dp, 800.dp))
        // Upright tablets keep the bottom tabs until the width can spare the sidebar (#898).
        assertEquals(TouchLayout.Phone, touchLayoutFor(800.dp, 1280.dp))
        assertEquals(TouchLayout.Phone, touchLayoutFor(600.dp, 960.dp))
        assertEquals(TouchLayout.Tablet, touchLayoutFor(1024.dp, 1366.dp))
        assertEquals(TouchLayout.Tablet, touchLayoutFor(960.dp, 960.dp))
    }

    @Test
    fun searchTabKeepsTheQueryAndUnlocksSearch() {
        vm.setTouchRouting(true)
        vm.openModeSearch(Mode.BILI)
        vm.setSearchText("三体")
        assertEquals(Mode.BILI, vm.search.lockedMode)
        vm.showPage(Page.FEED)

        vm.openSearchTab()
        assertEquals(Page.SEARCH, vm.page)
        assertNull(vm.search.lockedMode)
        assertEquals("三体", vm.search.text)
    }

    @Test
    fun deepLinksOpenTheirTab() {
        assertEquals(DeepLink.ModeTab(Mode.HONGGUO), parseDeepLink(Uri.parse("mydouyin://mode/hongguo")))
        assertEquals(DeepLink.Search, parseDeepLink(Uri.parse("mydouyin://search")))
        assertEquals(DeepLink.Library, parseDeepLink(Uri.parse("MYDOUYIN://library")))
        assertEquals(DeepLink.Settings, parseDeepLink(Uri.parse("mydouyin://settings")))
        assertNull(parseDeepLink(Uri.parse("mydouyin://mode")))
        assertNull(parseDeepLink(Uri.parse("https://example.com/search")))

        vm.setTouchRouting(true)
        vm.openDetail(video)
        vm.openDeepLink(DeepLink.Library)
        assertEquals(RemoteState.BrowseContent, vm.remote)
        assertEquals(Page.HISTORY, vm.page)
        vm.openDeepLink(DeepLink.ModeTab(Mode.HONGGUO))
        assertEquals(Mode.HONGGUO, vm.mode)
        assertEquals(Page.FEED, vm.page)
    }
}
