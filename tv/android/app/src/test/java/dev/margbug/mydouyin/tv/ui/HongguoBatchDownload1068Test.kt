package dev.margbug.mydouyin.tv.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import dev.margbug.mydouyin.tv.core.CoreJson
import dev.margbug.mydouyin.tv.core.DownloadItem
import dev.margbug.mydouyin.tv.core.DownloadRequest
import dev.margbug.mydouyin.tv.core.DownloadsResponse
import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.core.MediaCard
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.PlayRequest
import dev.margbug.mydouyin.tv.core.PlaySession
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.ui.phone.DownloadPhase
import dev.margbug.mydouyin.tv.ui.phone.EpisodeBatch
import dev.margbug.mydouyin.tv.ui.phone.EpisodeSaveState
import dev.margbug.mydouyin.tv.ui.phone.EpisodeSelection
import dev.margbug.mydouyin.tv.ui.phone.PhoneDramaEpisodeSheet
import dev.margbug.mydouyin.tv.ui.phone.downloadGroups
import dev.margbug.mydouyin.tv.ui.phone.episodeSaveStates
import dev.margbug.mydouyin.tv.ui.phone.offlineEpisodes
import kotlinx.serialization.encodeToString
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.SocketPolicy
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** #1068: the 红果 episode sheet ticks episodes to download together, and the offline page keeps a drama together and plays on. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h844dp-port-xhdpi")
class HongguoBatchDownload1068Test {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()
    private val core = PhoneTestCore(compose)
    private val vms = mutableListOf<AppViewModel>()
    private val episodes = List(12) { Episode(index = it, id = "ep$it", title = "第${it + 1}集") }
    private val drama = MediaCard(Mode.HONGGUO, "1068", "批量下载测试剧", isVertical = true, totalEpisodes = 12)

    /** What the core already holds: episode 3 done, episode 4 queued, episode 5 failed. */
    @Volatile private var held = listOf(
        DownloadItem("d2", Mode.HONGGUO, "1068", title = drama.title, episodeIndex = 2, status = "completed"),
        DownloadItem("d3", Mode.HONGGUO, "1068", title = drama.title, episodeIndex = 3, status = "queued"),
        DownloadItem("d4", Mode.HONGGUO, "1068", title = drama.title, episodeIndex = 4, status = "failed"),
    )

    @Before fun start() {
        core.start()
        core.route = { req, body ->
            val path = req.requestUrl!!.encodedPath
            when {
                path == "/api/v1/play" -> {
                    val r = CoreJson.decodeFromString<PlayRequest>(body)
                    val session = PlaySession(
                        sessionId = "s-${r.episodeIndex}", source = r.source, id = r.id, title = drama.title,
                        streamUrl = core.server.url("/video.mp4").toString(), isVertical = true,
                        episodes = episodes, currentEpisodeIndex = r.episodeIndex,
                    )
                    PhoneTestCore.json(CoreJson.encodeToString(session))
                }
                path == "/api/v1/downloads" && req.method == "GET" -> PhoneTestCore.json(CoreJson.encodeToString(DownloadsResponse(held)))
                path == "/api/v1/downloads" && req.method == "POST" -> {
                    val r = CoreJson.decodeFromString<DownloadRequest>(body)
                    val item = DownloadItem("j${r.episodeIndex}", r.source, r.id, title = r.title, subtitle = r.subtitle, episodeIndex = r.episodeIndex, episodeId = r.episodeId, status = "queued")
                    PhoneTestCore.json(CoreJson.encodeToString(item))
                }
                path.startsWith("/api/v1/downloads/") -> MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE)
                path == "/video.mp4" -> MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE)
                else -> null
            }
        }
    }

    @After fun stop() {
        compose.runOnIdle { vms.forEach { it.playback.close() } }
        core.stop()
    }

    private val saved = mapOf(2 to EpisodeSaveState.SAVED, 3 to EpisodeSaveState.SAVING)

    @Test fun selectionTicksSkipsWhatIsSavedAndSelectsRangesEitherWay() {
        val none = EpisodeSelection()
        assertEquals((0 until 12).toSet() - setOf(2, 3), none.all(episodes, saved).picked)
        assertEquals((5 until 12).toSet() - setOf(2, 3), EpisodeSelection(setOf(0, 1, 4)).invert(episodes, saved).picked)
        assertEquals("a saved episode is never ticked", none, none.tap(2, episodes, saved))
        val five = none.tap(5, episodes, saved)
        assertEquals(setOf(5), five.picked)
        assertEquals(emptySet<Int>(), five.tap(5, episodes, saved).picked)

        val armed = five.armRange()
        val from = armed.tap(1, episodes, saved)
        assertEquals(1, from.rangeFrom)
        val ranged = from.tap(6, episodes, saved)
        assertEquals("第 2 到第 7 集, without the saved 3 and 4", setOf(1, 4, 5, 6), ranged.picked)
        assertFalse(ranged.ranging)
        assertEquals(setOf(8, 9, 10), none.armRange().tap(10, episodes, saved).tap(8, episodes, saved).picked)
        assertEquals(listOf(1, 4, 5, 6), ranged.ordered(episodes).map { it.index })
    }

    @Test fun saveStatesFollowTheQueueAndLetFailedEpisodesBePickedAgain() {
        val items = held + listOf(
            DownloadItem("x", Mode.HONGGUO, "other", episodeIndex = 0, status = "completed"),
            DownloadItem("d2b", Mode.HONGGUO, "1068", episodeIndex = 2, status = "downloading"),
        )
        assertEquals(mapOf(2 to EpisodeSaveState.SAVED, 3 to EpisodeSaveState.SAVING), episodeSaveStates(items, Mode.HONGGUO, "1068"))
    }

    @Test fun theSheetTicksWithoutSwitchingAndDownloadsTheTickedEpisodes() {
        val picks = mutableListOf<Int>()
        var downloaded: List<Int>? = null
        compose.setContent {
            PhoneDramaEpisodeSheet("批量下载测试剧", episodes, currentIndex = 0, onPick = { picks += it }, onDismiss = {}, batch = EpisodeBatch(saved) { eps -> downloaded = eps.map { it.index } })
        }
        compose.onNodeWithText("多选").performClick()
        compose.onNodeWithText("下载所选 (0)").assertIsNotEnabled()
        compose.onNodeWithText("已下载").assertExists()
        compose.onNodeWithText("下载中").assertExists()

        compose.onNodeWithContentDescription("第6集").performClick()
        compose.onNodeWithContentDescription("第6集").assertIsSelected()
        assertTrue("a tap ticks, it does not switch", picks.isEmpty())
        compose.onNodeWithText("下载所选 (1)").assertIsEnabled()

        compose.onNodeWithText("全选").performClick()
        compose.onNodeWithText("下载所选 (10)").assertExists()
        compose.onNodeWithText("反选").performClick()
        compose.onNodeWithText("下载所选 (0)").assertExists()

        compose.onNodeWithText("区间选").performClick()
        compose.onNodeWithContentDescription("第2集").performClick()
        compose.onNodeWithContentDescription("第7集").performClick()
        compose.onNodeWithText("下载所选 (4)").performClick()
        assertEquals(listOf(1, 4, 5, 6), downloaded)
        assertTrue("downloading leaves 多选", compose.onAllNodesWithText("下载所选", substring = true).fetchSemanticsNodes().isEmpty())
        assertTrue(picks.isEmpty())

        // A long press starts 多选 with that episode ticked.
        compose.onNodeWithContentDescription("第9集").performTouchInput { longClick() }
        compose.onNodeWithText("下载所选 (1)").assertExists()
        compose.onNodeWithContentDescription("第9集").assertIsSelected()
        compose.onNodeWithText("完成").performClick()
        compose.onNodeWithText("多选").assertExists()
        assertTrue(picks.isEmpty())
    }

    @Test fun downloadSelectedQueuesEveryTickedEpisodeOnceThroughTheSharedQueue() {
        val vm = core.readyVm(Mode.HONGGUO).also { vms += it }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        compose.runOnIdle { vm.openCard(drama, listOf(drama), null) }
        core.await { vm.remote is RemoteState.ShortFeed && vm.playback.session?.episodes?.size == 12 }
        compose.runOnIdle { vm.openShortDrawer(ShortDrawerTab.EPISODES) }
        core.await { vm.downloads.items.size == 3 }
        compose.onNodeWithText("多选").performClick()
        compose.onNodeWithText("全选").performClick()
        // Episode 3 is done and 4 queued; the failed episode 5 can go again.
        compose.onNodeWithText("下载所选 (10)").performClick()
        core.await { vm.toast?.message == "已加入 10 集到下载队列" }
        val posted = core.requests.filter { it.first.method == "POST" && it.first.requestUrl!!.encodedPath == "/api/v1/downloads" }
            .map { CoreJson.decodeFromString<DownloadRequest>(it.second) }
        assertEquals((0 until 12).toList() - listOf(2, 3), posted.map { it.episodeIndex })
        assertTrue(posted.all { it.source == Mode.HONGGUO && it.id == "1068" && it.title == drama.title })
        assertEquals("ep5", posted.single { it.episodeIndex == 5 }.episodeId)
        assertEquals(13, vm.downloads.items.size)
        assertEquals(10, vm.downloads.items.count { it.status == "queued" && it.jobId.startsWith("j") })
    }

    @Test fun theOfflinePageGroupsADramaInOrderAndPlaysItsEpisodesOnFromDisk() {
        val done = { ep: Int, id: String -> DownloadItem("$id-$ep", Mode.HONGGUO, id, title = if (id == "1068") drama.title else "别的剧", episodeIndex = ep, status = "completed", bytesTotal = 1_048_576) }
        val items = listOf(done(2, "1068"), done(0, "1068"), done(0, "solo"), done(1, "1068"), DownloadItem("q", Mode.HONGGUO, "1068", episodeIndex = 5, status = "queued"))
        val groups = downloadGroups(items)
        assertEquals(listOf("正在下载", "已下载", drama.title), groups.map { it.title })
        val group = groups.last()
        assertTrue(group.drama)
        assertEquals(DownloadPhase.COMPLETED, group.phase)
        assertEquals("已下载 3 集 · 共 3.0 MB", group.subtitle)
        assertEquals(listOf(0, 1, 2), group.items.map { it.episodeIndex })
        assertEquals(listOf(0, 1, 2), offlineEpisodes(items, items[0]).map { it.episodeIndex })

        val vm = core.readyVm(Mode.HONGGUO).also { vms += it }
        compose.setContent { CompositionLocalProvider(LocalIsTv provides false) { AppRoot(vm) } }
        compose.runOnIdle {
            items.forEach(vm.downloads::onUpdated)
            vm.openDownload(items[1])
        }
        core.await { vm.remote is RemoteState.LongPlayer && vm.playback.session != null }
        val first = vm.playback.session!!
        assertEquals(listOf(0, 1, 2), first.episodes.map { it.index })
        assertTrue(first.streamUrl, first.streamUrl.contains("/api/v1/downloads/1068-0/file"))

        compose.runOnIdle { vm.onPlaybackEnded() }
        core.await { vm.playback.session?.currentEpisodeIndex == 1 }
        assertTrue(vm.playback.session!!.streamUrl.contains("/api/v1/downloads/1068-1/file"))
        compose.runOnIdle { vm.onPlaybackEnded() }
        core.await { vm.playback.session?.currentEpisodeIndex == 2 }
        assertTrue(vm.playback.session!!.streamUrl.contains("/api/v1/downloads/1068-2/file"))
        assertTrue("offline play never asks the platform", core.paths().none { it == "/api/v1/play" })
    }
}
