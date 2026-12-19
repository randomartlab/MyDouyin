import UIKit
import XCTest
@testable import MyDouyin

/// The pure parts of the playback engines: subtitle parsing and lookup, danmaku filtering and
/// lane scheduling, and the start / outro / progress rules the players follow.
@MainActor
final class PlaybackEngineTests: XCTestCase {

    // MARK: - Subtitles

    func testWebVTTParsesIdsTagsAndBilingualCues() {
        let vtt = """
        WEBVTT
        Kind: captions

        intro-1
        00:01.000 --> 00:03.500
        <i>你好</i>，{\\an8}世界
        Hello, <b>world</b> &amp; more

        00:00:04.250 --> 00:00:06.000 align:start
        只有一行
        """
        let track = SubtitleParser.parse(vtt, bilingual: true)

        XCTAssertEqual(track.cues.count, 2)
        XCTAssertEqual(track.cues[0].startSec, 1.0, accuracy: 0.0001)
        XCTAssertEqual(track.cues[0].endSec, 3.5, accuracy: 0.0001)
        XCTAssertEqual(track.cues[0].primaryText, "你好，世界", "HTML and ASS tags are stripped")
        XCTAssertEqual(track.cues[0].secondaryText, "Hello, world & more", "the second line of a bilingual cue goes below")
        XCTAssertEqual(track.cues[1].startSec, 4.25, accuracy: 0.0001)
        XCTAssertEqual(track.cues[1].primaryText, "只有一行")
        XCTAssertNil(track.cues[1].secondaryText)
    }

    func testSRTParsesCommaDecimalsAndKeepsMultiLineCuesTogether() {
        let srt = "\u{FEFF}1\r\n00:00:01,500 --> 00:00:02,000\r\nFirst line\r\nsecond line\r\n\r\n2\r\n01:00:00,000 --> 01:00:01,250\r\nLater\r\n"
        let track = SubtitleParser.parse(srt, bilingual: false)

        XCTAssertEqual(track.cues.count, 2)
        XCTAssertEqual(track.cues[0].startSec, 1.5, accuracy: 0.0001)
        XCTAssertEqual(track.cues[0].primaryText, "First line\nsecond line", "a mono track keeps every line as primary")
        XCTAssertNil(track.cues[0].secondaryText)
        XCTAssertEqual(track.cues[1].startSec, 3600, accuracy: 0.0001)
        XCTAssertEqual(track.cues[1].endSec, 3601.25, accuracy: 0.0001)
    }

    func testCueLookupAtBoundaries() {
        let track = SubtitleParser.parse("""
        WEBVTT

        00:01.000 --> 00:02.000
        A

        00:02.000 --> 00:03.000
        B

        00:05.000 --> 00:20.000
        Long

        00:06.000 --> 00:07.000
        Short inside
        """, bilingual: false)

        XCTAssertNil(track.cue(at: 0.999), "nothing before the first cue")
        XCTAssertEqual(track.cue(at: 1.0)?.primaryText, "A", "a cue shows from its start")
        XCTAssertEqual(track.cue(at: 2.0)?.primaryText, "B", "a cue's end is exclusive, so the next one takes over")
        XCTAssertNil(track.cue(at: 3.0))
        XCTAssertNil(track.cue(at: 4.5), "nothing in a gap")
        XCTAssertEqual(track.cue(at: 6.5)?.primaryText, "Short inside", "the latest started cue wins")
        XCTAssertEqual(track.cue(at: 7.5)?.primaryText, "Long", "a long cue shows again after a short one inside it ends")
        XCTAssertNil(track.cue(at: 20))
    }

    func testPreferredSubtitleTrackFollowsTheBilingualSetting() {
        let mono = SubtitleTrackItem(id: "zh", label: "中文", language: "zh", url: nil, isSRT: false, bilingual: false)
        let dual = SubtitleTrackItem(id: "zh-en", label: "中英", language: "zh", url: nil, isSRT: false, bilingual: true)
        XCTAssertEqual(SubtitleLoader.preferredTrack(in: [mono, dual], bilingual: true), dual)
        XCTAssertEqual(SubtitleLoader.preferredTrack(in: [mono, dual], bilingual: false), mono)
        XCTAssertEqual(SubtitleLoader.preferredTrack(in: [dual], bilingual: false), dual, "falls back to the first track")
        XCTAssertNil(SubtitleLoader.preferredTrack(in: [], bilingual: true))
    }

    // MARK: - Danmaku

    func testDanmakuFilterDropsBlockedWordsAndEmptyLines() {
        let items = [
            item(1, "前方高能"), item(2, "SPOILER: he dies"), item(3, ""), item(4, "好看"),
        ]
        let kept = DanmakuFilter.apply(items, blocklist: ["spoiler", "  ", "高能"])
        XCTAssertEqual(kept.map(\.text), ["好看"], "matching is case-insensitive and blank words block nothing")
    }

    func testDanmakuColorsParseDecimalHexAndFallBackToWhite() {
        XCTAssertEqual(DanmakuFilter.rgb("16711680"), 0xFF0000)
        XCTAssertEqual(DanmakuFilter.rgb("#00ff00"), 0x00FF00)
        XCTAssertEqual(DanmakuFilter.rgb("0000ff"), 0x0000FF)
        XCTAssertEqual(DanmakuFilter.rgb("not a color"), 0xFFFFFF)
        XCTAssertEqual(DanmakuFilter.rgb(""), 0xFFFFFF)
    }

    func testScrollingDanmakuNeverShareALaneWhileOnScreen() {
        var scheduler = DanmakuScheduler(laneCount: 4)
        scheduler.density = 1
        scheduler.add((0..<12).map { item(Double($0) * 0.1, "弹幕\($0)") })

        let hold = scheduler.laneHoldSec("弹幕0".count)
        let early = scheduler.tick(0.35)
        XCTAssertEqual(early.map(\.lane), [0, 1, 2, 3], "lines entering together take one lane each")

        let bullets = scheduler.tick(1.2)
        XCTAssertGreaterThan(bullets.count, 4, "a lane is reused once its line has fully entered")
        for lane in 0..<4 {
            let starts = bullets.filter { $0.lane == lane }.map(\.startSec).sorted()
            for (earlier, later) in zip(starts, starts.dropFirst()) {
                XCTAssertGreaterThanOrEqual(later - earlier, hold - 0.0001, "lane \(lane) lines would overlap")
            }
        }
    }

    func testDensityCapsHowManyDanmakuAreOnScreen() {
        let many = (0..<200).map { item(Double($0) * 0.05, "\($0)") }
        var sparse = DanmakuScheduler(laneCount: 8)
        sparse.density = 0.1
        sparse.add(many)
        var dense = DanmakuScheduler(laneCount: 8)
        dense.density = 1
        dense.add(many)

        var sparseMax = 0
        var denseMax = 0
        for step in 0..<200 {
            sparseMax = max(sparseMax, sparse.tick(Double(step) * 0.05).count)
            denseMax = max(denseMax, dense.tick(Double(step) * 0.05).count)
        }
        XCTAssertLessThanOrEqual(sparseMax, 3, "0.1 × 8 lanes × 4 caps the screen at 3")
        XCTAssertGreaterThan(denseMax, sparseMax)
    }

    func testFixedDanmakuStackFromTheirEdgeAndSeekingReschedules() {
        var scheduler = DanmakuScheduler(laneCount: 3)
        scheduler.density = 1
        scheduler.add([
            CoreDanmakuItem(timeSec: 1, text: "顶部", color: "", mode: 5, size: 25),
            CoreDanmakuItem(timeSec: 1, text: "底部", color: "", mode: 4, size: 25),
            item(30, "很久以后"),
        ])
        let fixed = scheduler.tick(1.1)
        XCTAssertEqual(fixed.first { $0.text == "顶部" }?.lane, 0)
        XCTAssertEqual(fixed.first { $0.text == "底部" }?.lane, 2)

        XCTAssertTrue(scheduler.tick(40).isEmpty, "a forward seek skips lines older than the catch-up window")
        XCTAssertEqual(scheduler.tick(30.5).map(\.text), ["很久以后"], "seeking back reschedules from there")
    }

    func testDanmakuSegmentsAreTheCoresZeroBasedSixMinuteSlices() {
        XCTAssertEqual(DanmakuEngine.segment(for: 0), 0)
        XCTAssertEqual(DanmakuEngine.segment(for: 359.9), 0)
        XCTAssertEqual(DanmakuEngine.segment(for: 360), 1)
        XCTAssertEqual(DanmakuEngine.segment(for: -5), 0)
    }

    func testLiveDanmakuFramesAreOneItemOrABatch() {
        XCTAssertEqual(DanmakuEngine.liveFrame(Data(#"{"timeSec":0,"text":"hi","mode":1}"#.utf8)).map(\.text), ["hi"])
        XCTAssertEqual(DanmakuEngine.liveFrame(Data(#"{"items":[{"text":"a"},{"text":"b"}]}"#.utf8)).map(\.text), ["a", "b"])
        XCTAssertTrue(DanmakuEngine.liveFrame(Data("not json".utf8)).isEmpty)
    }

    func testDanmakuClockSmootherInterpolatesAt120HzAndScalesWithRate() {
        var smoother = DanmakuClockSmoother()
        let step = 1.0 / 120.0

        // Holding mediaTime constant across 3 consecutive 120Hz frames advances smoothly by +1/120s.
        let t0 = smoother.sample(mediaTime: 10.0, rate: 1.0, hostTime: 100.0)
        let t1 = smoother.sample(mediaTime: 10.0, rate: 1.0, hostTime: 100.0 + step)
        let t2 = smoother.sample(mediaTime: 10.0, rate: 1.0, hostTime: 100.0 + 2 * step)
        let t3 = smoother.sample(mediaTime: 10.0, rate: 1.0, hostTime: 100.0 + 3 * step)

        XCTAssertEqual(t0, 10.0, accuracy: 0.00001)
        XCTAssertEqual(t1, 10.0 + step, accuracy: 0.00001)
        XCTAssertEqual(t2, 10.0 + 2 * step, accuracy: 0.00001)
        XCTAssertEqual(t3, 10.0 + 3 * step, accuracy: 0.00001)
        XCTAssertLessThan(t0, t1)
        XCTAssertLessThan(t1, t2)
        XCTAssertLessThan(t2, t3)

        // Switching to 2x mid-stream advances twice as fast without jumping from an old anchor.
        let t4 = smoother.sample(mediaTime: 10.0, rate: 2.0, hostTime: 100.0 + 4 * step)
        XCTAssertEqual(t4, t3 + 2 * step, accuracy: 0.00001)

        // Fresh 2x stream advances at +2/120s per frame.
        var fast = DanmakuClockSmoother()
        let f0 = fast.sample(mediaTime: 5.0, rate: 2.0, hostTime: 50.0)
        let f1 = fast.sample(mediaTime: 5.0, rate: 2.0, hostTime: 50.0 + step)
        let f2 = fast.sample(mediaTime: 5.0, rate: 2.0, hostTime: 50.0 + 2 * step)
        XCTAssertEqual(f0, 5.0, accuracy: 0.00001)
        XCTAssertEqual(f1, 5.0 + 2 * step, accuracy: 0.00001)
        XCTAssertEqual(f2, 5.0 + 4 * step, accuracy: 0.00001)
    }

    func testDanmakuClockSmootherCapsSilentStallDriftAndRecoversMonotonically() {
        var smoother = DanmakuClockSmoother()
        let step = 1.0 / 120.0
        var prev = smoother.sample(mediaTime: 10.0, rate: 1.0, hostTime: 100.0)

        // Hold mediaTime constant for 1.0s while rate stays 1.0 (silent stall).
        for frame in 1...120 {
            let out = smoother.sample(mediaTime: 10.0, rate: 1.0, hostTime: 100.0 + Double(frame) * step)
            XCTAssertGreaterThanOrEqual(out, prev, "smoothed clock must stay monotonic during stall")
            XCTAssertLessThanOrEqual(
                out,
                10.0 + DanmakuClockSmoother.maxStallLeadSec + 0.00001,
                "smoothed clock must cap drift at <= mediaTime + 0.12s during stall"
            )
            prev = out
        }
        XCTAssertEqual(prev, 10.0 + DanmakuClockSmoother.maxStallLeadSec, accuracy: 0.00001)

        // When mediaTime resumes cleanly after the stall, output stays monotonic without snapping back.
        for frame in 1...30 {
            let media = 10.0 + Double(frame) * step
            let out = smoother.sample(mediaTime: media, rate: 1.0, hostTime: 101.0 + Double(frame) * step)
            XCTAssertGreaterThanOrEqual(out, prev, "recovery after stall must not jump backwards")
            prev = out
        }
    }

    func testDanmakuClockSmootherFreezesOnPauseAndSnapsOnSeeks() {
        var smoother = DanmakuClockSmoother()
        let step = 1.0 / 120.0

        _ = smoother.sample(mediaTime: 20.0, rate: 1.0, hostTime: 10.0)
        _ = smoother.sample(mediaTime: 20.0, rate: 1.0, hostTime: 10.0 + step)

        // Rate == 0 freezes immediately at mediaTime and drops the previous anchor.
        let paused1 = smoother.sample(mediaTime: 20.0, rate: 0, hostTime: 10.0 + 2 * step)
        let paused2 = smoother.sample(mediaTime: 20.0, rate: 0, hostTime: 12.0)
        XCTAssertEqual(paused1, 20.0, accuracy: 0.00001)
        XCTAssertEqual(paused2, 20.0, accuracy: 0.00001)

        // Resuming after a long pause re-anchors cleanly without jumping across paused wall time.
        let resumed0 = smoother.sample(mediaTime: 20.0, rate: 1.0, hostTime: 12.0 + step)
        let resumed1 = smoother.sample(mediaTime: 20.0, rate: 1.0, hostTime: 12.0 + 2 * step)
        XCTAssertEqual(resumed0, 20.0, accuracy: 0.00001)
        XCTAssertEqual(resumed1, 20.0 + step, accuracy: 0.00001)

        // Backward seek (-5s) snaps immediately.
        let back0 = smoother.sample(mediaTime: 15.0, rate: 1.0, hostTime: 12.0 + 3 * step)
        let back1 = smoother.sample(mediaTime: 15.0, rate: 1.0, hostTime: 12.0 + 4 * step)
        XCTAssertEqual(back0, 15.0, accuracy: 0.00001)
        XCTAssertEqual(back1, 15.0 + step, accuracy: 0.00001)

        // Forward seek (+8s) snaps immediately.
        let fwd0 = smoother.sample(mediaTime: 23.0, rate: 1.0, hostTime: 12.0 + 5 * step)
        let fwd1 = smoother.sample(mediaTime: 23.0, rate: 1.0, hostTime: 12.0 + 6 * step)
        XCTAssertEqual(fwd0, 23.0, accuracy: 0.00001)
        XCTAssertEqual(fwd1, 23.0 + step, accuracy: 0.00001)
    }

    func testDanmakuOverlayUsesBakedShadowTransformsAndPreservesBulletsOnPause() throws {
        let overlay = DanmakuOverlayView(frame: CGRect(x: 0, y: 0, width: 400, height: 200))
        overlay.layoutSubviews()
        overlay.scheduler.add([item(10.0, "120Hz 流畅弹幕")])

        var mediaTime = 10.0
        var rate: Float = 1.0
        overlay.clock = { mediaTime }
        overlay.playbackRate = { rate }

        let step = 1.0 / 120.0
        overlay.step(hostTime: 100.0)
        let label = try XCTUnwrap(overlay.subviews.first as? UILabel)
        let tx0 = label.transform.tx

        XCTAssertEqual(label.layer.shadowOpacity, 0, "layer shadow must stay disabled to avoid offscreen GPU passes")
        let attrText = try XCTUnwrap(label.attributedText)
        XCTAssertNotNil(attrText.attribute(.shadow, at: 0, effectiveRange: nil) as? NSShadow)
        XCTAssertEqual(label.bounds.origin, .zero)
        XCTAssertGreaterThan(label.bounds.width, 0)

        overlay.step(hostTime: 100.0 + step)
        let tx1 = label.transform.tx
        overlay.step(hostTime: 100.0 + 2 * step)
        let tx2 = label.transform.tx
        XCTAssertLessThan(tx1, tx0, "scrolling bullet must advance smoothly on 120Hz sub-frames")
        XCTAssertLessThan(tx2, tx1, "scrolling bullet must continue advancing monotonically")

        // Pausing must keep visible bullets on screen and freeze their transform.
        rate = 0
        overlay.step(hostTime: 100.0 + 3 * step)
        XCTAssertEqual(overlay.subviews.count, 1, "pausing must not clear active bullets")
        let frozenTx0 = label.transform.tx
        overlay.step(hostTime: 100.0 + 10 * step)
        XCTAssertEqual(label.transform.tx, frozenTx0, accuracy: 0.0001)

        // Seeking backward resets cleanly and recycling clears transforms.
        mediaTime = 1.0
        overlay.step(hostTime: 100.0 + 11 * step)
        XCTAssertTrue(overlay.subviews.isEmpty)
        XCTAssertEqual(label.transform, .identity)
        XCTAssertNil(label.attributedText)
    }

    // MARK: - Skip intro / outro and progress

    func testStartPositionSkipsTheIntroOnlyBeforeIt() {
        XCTAssertEqual(PlaybackMath.startPosition(resumeSec: 0, skipIntroSec: 90, skipIntro: true, isLive: false), 90)
        XCTAssertEqual(PlaybackMath.startPosition(resumeSec: 30, skipIntroSec: 90, skipIntro: true, isLive: false), 90)
        XCTAssertEqual(PlaybackMath.startPosition(resumeSec: 600, skipIntroSec: 90, skipIntro: true, isLive: false), 600, "a resume point past the intro wins")
        XCTAssertEqual(PlaybackMath.startPosition(resumeSec: 30, skipIntroSec: 90, skipIntro: false, isLive: false), 30, "the setting is off")
        XCTAssertEqual(PlaybackMath.startPosition(resumeSec: -4, skipIntroSec: 0, skipIntro: true, isLive: false), 0)
        XCTAssertEqual(PlaybackMath.startPosition(resumeSec: 300, skipIntroSec: 90, skipIntro: true, isLive: true), 0, "live starts at the edge")
    }

    func testOutroCountsAsTheEnd() {
        XCTAssertFalse(PlaybackMath.reachedOutro(positionSec: 2459, durationSec: 2520, skipOutroSec: 60, skipOutro: true, isLive: false))
        XCTAssertTrue(PlaybackMath.reachedOutro(positionSec: 2460, durationSec: 2520, skipOutroSec: 60, skipOutro: true, isLive: false))
        XCTAssertFalse(PlaybackMath.reachedOutro(positionSec: 2500, durationSec: 2520, skipOutroSec: 60, skipOutro: false, isLive: false))
        XCTAssertFalse(PlaybackMath.reachedOutro(positionSec: 10, durationSec: 0, skipOutroSec: 60, skipOutro: true, isLive: false), "an unknown duration never ends early")
        XCTAssertFalse(PlaybackMath.reachedOutro(positionSec: 50, durationSec: 40, skipOutroSec: 60, skipOutro: true, isLive: false), "an outro longer than the video is ignored")
        XCTAssertFalse(PlaybackMath.reachedOutro(positionSec: 9999, durationSec: 100, skipOutroSec: 10, skipOutro: true, isLive: true))
    }

    func testProgressSecondsAreClamped() {
        XCTAssertEqual(PlaybackMath.clampedSeconds(.nan, durationSec: 100), 0)
        XCTAssertEqual(PlaybackMath.clampedSeconds(-3, durationSec: 100), 0)
        XCTAssertEqual(PlaybackMath.clampedSeconds(42.9, durationSec: 100), 42)
        XCTAssertEqual(PlaybackMath.clampedSeconds(130, durationSec: 100), 100)
        XCTAssertEqual(PlaybackMath.clampedSeconds(130, durationSec: .nan), 130, "an unknown duration does not cap")
        XCTAssertEqual(PlaybackMath.clampedRate(3), 2)
        XCTAssertEqual(PlaybackMath.clampedRate(0.1), 0.5)
    }

    func testLoudnessGainNeverExceedsFullVolume() {
        XCTAssertEqual(PlaybackMath.playerVolume(gain: 0.6, loudnessNorm: true, isLive: false), 0.6)
        XCTAssertEqual(PlaybackMath.playerVolume(gain: 1.8, loudnessNorm: true, isLive: false), 1)
        XCTAssertEqual(PlaybackMath.playerVolume(gain: 0.6, loudnessNorm: false, isLive: false), 1)
        XCTAssertEqual(PlaybackMath.playerVolume(gain: 0.6, loudnessNorm: true, isLive: true), 1)
    }

    func testProgressReportCarriesTheSessionsEpisodeOnTheOpenedCard() {
        let origin = CoreMediaCard(source: "bili", id: "BV1", title: "原标题", ref: 7, extra: ["siteKey": .string("x")])
        let session = playSession(currentEpisode: 2, episodeCount: 5)
        let report = PlaybackEngine.progressReport(
            session: session, origin: origin, requestedEpisode: 0,
            positionSec: 61, durationSec: 1200, finished: false, flush: true
        )
        XCTAssertEqual(report.sessionId, "s-1")
        XCTAssertEqual(report.source.rawValue, "bili")
        XCTAssertEqual(report.episodeIndex, 2, "the session's episode wins over the requested one")
        XCTAssertEqual(report.ref, 7)
        XCTAssertTrue(report.flush)
        XCTAssertEqual(report.card.title, "会话标题")
        XCTAssertEqual(report.card.progressSec, 61)
        XCTAssertEqual(report.card.durationSec, 1200)
        XCTAssertEqual(report.card.episode, 3)
        XCTAssertEqual(report.card.totalEpisodes, 5)
        XCTAssertEqual(report.card.extra["siteKey"], .string("x"), "the opened card's extras go back to the core")
    }

    // MARK: - Loopback proxy bypass, system proxy parsing, boost rate & phase transitions

    func testLoopbackResourceLoaderRewritesPlaylistAndBuildsBypassAsset() throws {
        let playlist = """
        #EXTM3U
        #EXT-X-VERSION:7
        #EXT-X-MAP:URI="http://[::1]:43210/init.mp4"
        #EXT-X-KEY:METHOD=AES-128,URI="http://localhost:8080/key"
        #EXTINF:4.0,
        http://127.0.0.1:43210/seg/0.m4s
        #EXTINF:4.0,
        seg/1.m4s
        #EXTINF:4.0,
        https://cdn.example.com/2.m4s
        #EXTINF:4.0,
        http://127.0.0.1.evil.com/3.m4s
        """
        let rewritten = LoopbackAssetResourceLoader.rewritePlaylist(playlist)
        XCTAssertTrue(rewritten.contains(#"#EXT-X-MAP:URI="mydouyin-loopback://[::1]:43210/init.mp4""#))
        XCTAssertTrue(rewritten.contains(#"#EXT-X-KEY:METHOD=AES-128,URI="mydouyin-loopback://localhost:8080/key""#))
        XCTAssertTrue(rewritten.contains("mydouyin-loopback://127.0.0.1:43210/seg/0.m4s"))
        XCTAssertTrue(rewritten.contains("\nseg/1.m4s\n"), "relative URLs stay relative so AVPlayer resolves them against the custom-scheme playlist URL")
        XCTAssertTrue(rewritten.contains("https://cdn.example.com/2.m4s"), "non-loopback URLs must not be rewritten")
        XCTAssertTrue(rewritten.contains("http://127.0.0.1.evil.com/3.m4s"), "lookalike hosts must not match 127.0.0.1")

        let loopbackURL = try XCTUnwrap(URL(string: "http://127.0.0.1:43210/media/video.mp4?token=abc"))
        let (bypassAsset, loader) = LoopbackAssetResourceLoader.makeAsset(for: loopbackURL, headers: ["X-Test": "1"], forceProxyBypass: true)
        XCTAssertNotNil(loader)
        XCTAssertEqual(bypassAsset.url.scheme, LoopbackAssetResourceLoader.scheme)
        XCTAssertEqual(LoopbackAssetResourceLoader.originalLoopbackURL(from: bypassAsset.url), loopbackURL)
        loader?.invalidate()

        let (directAsset, directLoader) = LoopbackAssetResourceLoader.makeAsset(for: loopbackURL, headers: [:], forceProxyBypass: false)
        XCTAssertNil(directLoader)
        XCTAssertEqual(directAsset.url, loopbackURL)

        let remoteURL = try XCTUnwrap(URL(string: "https://cdn.example.com/video.mp4"))
        let (remoteAsset, remoteLoader) = LoopbackAssetResourceLoader.makeAsset(for: remoteURL, headers: [:], forceProxyBypass: true)
        XCTAssertNil(remoteLoader, "remote non-loopback URLs never use LoopbackAssetResourceLoader")
        XCTAssertEqual(remoteAsset.url, remoteURL)

        XCTAssertEqual(LoopbackAssetResourceLoader.parseTotalLength(fromContentRange: "bytes 0-1/987654"), 987654)
        XCTAssertNil(LoopbackAssetResourceLoader.parseTotalLength(fromContentRange: "bytes 0-1/*"))
    }

    func testCoreRuntimeProxyURLParsesHTTPHTTPSSOCKSAndScopedSettings() {
        XCTAssertEqual(
            CoreRuntime.proxyURL(fromSystemSettings: ["HTTPEnable": 1, "HTTPProxy": "127.0.0.1", "HTTPPort": 1082]),
            "http://127.0.0.1:1082"
        )
        XCTAssertEqual(
            CoreRuntime.proxyURL(fromSystemSettings: ["HTTPSEnable": 1, "HTTPSProxy": "127.0.0.1", "HTTPSPort": 1082]),
            "http://127.0.0.1:1082",
            "HTTPS-only proxy settings from Shadowrocket are detected"
        )
        XCTAssertEqual(
            CoreRuntime.proxyURL(fromSystemSettings: ["SOCKSEnable": 1, "SOCKSProxy": "127.0.0.1", "SOCKSPort": 1081]),
            "socks5://127.0.0.1:1081"
        )
        XCTAssertEqual(
            CoreRuntime.proxyURL(fromSystemSettings: ["SOCKSEnable": 1, "SOCKSProxy": "::1", "SOCKSPort": 1081]),
            "socks5://[::1]:1081"
        )
        XCTAssertEqual(
            CoreRuntime.proxyURL(fromSystemSettings: [
                "HTTPEnable": 0, "HTTPProxy": "10.0.0.1", "HTTPPort": 8080,
                "SOCKSEnable": 1, "SOCKSProxy": "127.0.0.1", "SOCKSPort": 1081,
            ]),
            "socks5://127.0.0.1:1081",
            "disabled HTTP proxy falls through to enabled SOCKS proxy"
        )
        XCTAssertEqual(
            CoreRuntime.proxyURL(fromSystemSettings: [
                "__SCOPED__": [
                    "utun3": ["HTTPEnable": 1, "HTTPProxy": "127.0.0.1", "HTTPPort": 1082],
                ],
            ]),
            "http://127.0.0.1:1082"
        )
        XCTAssertEqual(CoreRuntime.proxyURL(fromSystemSettings: [:]), "")
    }

    func testPlaybackEngineTemporaryBoostRateDoesNotOverwriteBaseRate() {
        let store = AppStore(repository: MockMediaRepository.shared)
        store.attachCore(state: .unavailable, client: nil, repository: nil)
        let engine = PlaybackEngine(store: store)
        defer { engine.close() }

        engine.setRate(1.25)
        XCTAssertEqual(engine.rate, 1.25, accuracy: 0.001)
        XCTAssertEqual(engine.activeRate, 1.25, accuracy: 0.001)
        XCTAssertNil(engine.temporaryBoostRate)

        engine.setTemporaryBoostRate(2.0)
        XCTAssertEqual(engine.rate, 1.25, accuracy: 0.001, "boost must not overwrite the user's configured rate")
        XCTAssertEqual(engine.temporaryBoostRate ?? 0, 2.0, accuracy: 0.001)
        XCTAssertEqual(engine.activeRate, 2.0, accuracy: 0.001)

        engine.setTemporaryBoostRate(3.0)
        XCTAssertEqual(engine.rate, 1.25, accuracy: 0.001)
        XCTAssertEqual(engine.activeRate, 3.0, accuracy: 0.001)

        engine.setTemporaryBoostRate(nil)
        XCTAssertNil(engine.temporaryBoostRate)
        XCTAssertEqual(engine.rate, 1.25, accuracy: 0.001)
        XCTAssertEqual(engine.activeRate, 1.25, accuracy: 0.001)
    }

    func testLiveAndHLSPlaybackKeepStallMinimizationAndUnitRate() throws {
        XCTAssertFalse(
            PlaybackEngine.shouldWaitToMinimizeStalling(isShortForm: true, isLive: false, isHLS: false),
            "short-form progressive MP4 disables stall-wait for instant swipes"
        )
        XCTAssertTrue(
            PlaybackEngine.shouldWaitToMinimizeStalling(isShortForm: true, isLive: true, isHLS: true),
            "live streams in short-form feeds must keep stall-wait enabled so AVPlayer never freezes on frame 1"
        )
        XCTAssertTrue(
            PlaybackEngine.shouldWaitToMinimizeStalling(isShortForm: true, isLive: true, isHLS: false),
            "live streams always keep stall-wait enabled"
        )
        XCTAssertTrue(
            PlaybackEngine.shouldWaitToMinimizeStalling(isShortForm: true, isLive: false, isHLS: true),
            "HLS streams in short-form feeds keep stall-wait enabled"
        )
        XCTAssertTrue(
            PlaybackEngine.shouldWaitToMinimizeStalling(isShortForm: false, isLive: false, isHLS: false),
            "long-form players keep stall-wait enabled"
        )

        let playlistURL = try XCTUnwrap(URL(string: "http://127.0.0.1:43210/s/1/stream.m3u8"))
        let segURL = try XCTUnwrap(URL(string: "http://127.0.0.1:43210/s/1/flv/0.m4s"))
        let initURL = try XCTUnwrap(URL(string: "http://127.0.0.1:43210/s/1/flv/init0.mp4"))
        let keyURL = try XCTUnwrap(URL(string: "http://127.0.0.1:43210/s/1/seg.key"))
        XCTAssertFalse(LoopbackAssetResourceLoader.shouldRedirectHLSSegment(isHLSAsset: false, url: initURL))
        XCTAssertFalse(LoopbackAssetResourceLoader.shouldRedirectHLSSegment(isHLSAsset: true, url: playlistURL))
        XCTAssertFalse(LoopbackAssetResourceLoader.shouldRedirectHLSSegment(isHLSAsset: true, url: keyURL))
        XCTAssertTrue(LoopbackAssetResourceLoader.shouldRedirectHLSSegment(isHLSAsset: true, url: segURL))
        XCTAssertTrue(LoopbackAssetResourceLoader.shouldRedirectHLSSegment(isHLSAsset: true, url: initURL))

        let store = AppStore(repository: MockMediaRepository.shared)
        store.attachCore(state: .unavailable, client: nil, repository: nil)
        let engine = PlaybackEngine(store: store)
        defer { engine.close() }
        engine.setRate(1.5)
        engine.setTemporaryBoostRate(2.0)
        let liveCard = MediaCard(
            id: "live:123", source: .douyin, title: "Live", subtitle: "", author: "A", authorId: "1",
            aspect: .vertical, badge: "直播", categoryTag: "", score: "", durationSec: 0, progressSec: 0,
            episode: 1, totalEpisodes: 1, isLive: true, isVertical: true, viewerCountText: "",
            likeCountText: "", commentCountText: "", publishedText: "", artworkMood: .warmOchre,
            artworkMonogram: "L", coverURL: nil
        )
        engine.open(PlaybackRequest(card: liveCard))
        XCTAssertEqual(engine.activeRate, 1.0, accuracy: 0.001, "live streams must always play at 1.0x")
    }

    func testPlaybackPhaseTransitionsAcrossOfflineAndPoolLifecycle() throws {
        let store = AppStore(repository: MockMediaRepository.shared)
        store.attachCore(state: .unavailable, client: nil, repository: nil)
        let engine = PlaybackEngine(store: store)
        defer { engine.close() }

        XCTAssertEqual(engine.state.phase, .idle)
        XCTAssertFalse(engine.state.isLoading)
        XCTAssertFalse(engine.state.isBuffering)
        XCTAssertFalse(engine.state.isPlaying)
        XCTAssertNil(engine.state.errorMessage)

        let base = playSession(currentEpisode: 0, episodeCount: 1)
        engine.openOffline(nil, card: base.card)
        guard case .failed(let missingMessage) = engine.state.phase else {
            return XCTFail("expected .failed phase when offline file is missing, got \(engine.state.phase)")
        }
        XCTAssertEqual(engine.state.errorMessage, missingMessage)
        XCTAssertFalse(engine.state.isLoading)

        let localURL = try XCTUnwrap(URL(string: "http://127.0.0.1:1/test.mp4"))
        let playable = PlaySessionData(
            sessionId: "", card: base.card, authorAvatarURL: nil, streamURL: localURL, streamKind: .progressive,
            headers: [:], audioURL: nil, volumeGain: 1, aspectRatio: 16.0 / 9.0, durationSec: 120,
            resumePositionSec: 0, skipIntroSec: 0, skipOutroSec: 0, qualities: [], audioQualities: [],
            routes: [], episodes: [], currentEpisodeIndex: 0, chapters: [], subtitles: [],
            danmaku: base.danmaku, actions: base.actions, nextCard: nil
        )
        engine.openOffline(playable, card: base.card)
        XCTAssertEqual(engine.state.phase, .buffering)
        XCTAssertTrue(engine.state.isPlaying)
        XCTAssertTrue(engine.state.isBuffering)
        XCTAssertNil(engine.state.errorMessage)
        XCTAssertTrue(engine.currentPlaybackDiagnostics().contains("phase=buffering"))

        engine.pause()
        XCTAssertEqual(engine.state.phase, .paused)
        XCTAssertFalse(engine.state.isPlaying)
        XCTAssertFalse(engine.state.isBuffering)

        engine.pauseForPool()
        XCTAssertEqual(engine.state.phase, .paused)
        XCTAssertNotNil(engine.state.session, "pauseForPool must keep the session warm")

        engine.activatePrepared()
        XCTAssertTrue(engine.state.isPlaying)
        XCTAssertFalse(engine.isMuted)

        engine.close()
        XCTAssertEqual(engine.state.phase, .idle)
        XCTAssertNil(engine.state.session)
        XCTAssertFalse(engine.state.isPlaying)
    }

    // MARK: - Helpers

    private func item(_ time: Double, _ text: String) -> CoreDanmakuItem {
        CoreDanmakuItem(timeSec: time, text: text, color: "", mode: 1, size: 25)
    }

    private func playSession(currentEpisode: Int, episodeCount: Int) -> PlaySessionData {
        let card = MediaCard(
            id: "BV1", source: .bili, title: "会话标题", subtitle: "", author: "", authorId: "", aspect: .landscape,
            badge: "", categoryTag: "", score: "", durationSec: 1200, progressSec: 0, episode: currentEpisode + 1,
            totalEpisodes: episodeCount, isLive: false, isVertical: false, viewerCountText: "", likeCountText: "",
            commentCountText: "", publishedText: "", artworkMood: .inkPorcelain, artworkMonogram: "会", coverURL: nil
        )
        return PlaySessionData(
            sessionId: "s-1", card: card, authorAvatarURL: nil, streamURL: nil, streamKind: .hls, headers: [:],
            audioURL: nil, volumeGain: 1, aspectRatio: 16.0 / 9.0, durationSec: 1200, resumePositionSec: 0,
            skipIntroSec: 0, skipOutroSec: 0, qualities: [], audioQualities: [], routes: [],
            episodes: (0..<episodeCount).map {
                EpisodeItem(index: $0, id: "ep\($0)", title: "P\($0 + 1)", durationSec: 1200, isCurrent: $0 == currentEpisode, badge: "")
            },
            currentEpisodeIndex: currentEpisode, chapters: [], subtitles: [],
            danmaku: DanmakuSourceInfo(supported: false, isLive: false, endpoint: "", wsEndpoint: ""),
            actions: PlayActionState(canLike: false, liked: false, canCollect: false, collected: false, canFollow: false, followed: false, likeCount: 0, commentCount: 0),
            nextCard: nil
        )
    }
}
