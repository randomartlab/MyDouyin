package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
)

// #576: Douyin and Bilibili each support an independent "全局倍速" default speed.
// When set (>0), every new video / swipe / autoplay / part / episode / restart
// begins at the global default while temporary per-video speed tweaks stay local
// to that video, live rooms stay at 1x, and "记住上次" (0) preserves legacy behavior.
func TestGlobalDefaultSpeedDouyinAndPersistence(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")

	p := stub("推荐", 4)
	a := withRoots(&app{
		pages:        []*page{p},
		settingsFile: settingsPath,
		autoNext:     true,
		posted:       make(chan func(), 16),
	})
	a.feed = p
	a.mode = modeDouyin
	tt := newTester(a)
	tt.Frame()

	// Verify 抖音（MyDouyin）settings card displays 全局倍速 defaulting to 记住上次.
	a.openSettings(settingsModes)
	tt.Frame()
	if !tt.HasText("全局倍速") || !tt.HasText("记住上次") {
		t.Fatalf("Douyin settings card missing 全局倍速 / 记住上次: %q", tt.Texts())
	}
	a.settingsOpen = false
	tt.Frame()

	// Set Douyin global default speed to 2x; Bili stays independent at 记住上次 (0).
	a.setDefaultSpeed(modeDouyin, 2)
	if a.defaultSpeedOf(modeDouyin) != 2 || a.defaultSpeedOf(modeBili) != 0 {
		t.Fatalf("default speeds = dy:%g bili:%g, want dy:2 bili:0", a.defaultSpeedOf(modeDouyin), a.defaultSpeedOf(modeBili))
	}
	if a.speedOf(modeDouyin) != 2 || a.speedOf(modeBili) != 1 {
		t.Fatalf("active speeds = dy:%g bili:%g, want dy:2 bili:1", a.speedOf(modeDouyin), a.speedOf(modeBili))
	}

	// Temporary adjustment on video 0 (via player menu or [ / ] keySpeed) only affects video 0.
	a.setSpeed(modeDouyin, 1)
	if a.speedOf(modeDouyin) != 1 {
		t.Fatalf("temporary speed on video 0 = %g, want 1", a.speedOf(modeDouyin))
	}
	// Swipe to next video -> resets to global default 2x.
	a.moveVideo(p, 1, +1, time.Now())
	if a.speedOf(modeDouyin) != 2 {
		t.Fatalf("after swipe to next video speed = %g, want 2", a.speedOf(modeDouyin))
	}

	// Temporary adjustment via keyboard shortcut (keySpeed) -> autoNext resets to 2x.
	a.keySpeed(1.25, time.Now())
	if a.speedOf(modeDouyin) != 1.25 {
		t.Fatalf("keySpeed temp = %g, want 1.25", a.speedOf(modeDouyin))
	}
	a.advanceAfterFrame(p, p.list[1])
	drain(t, a, func() bool { return p.idx == 2 })
	if p.idx != 2 || a.speedOf(modeDouyin) != 2 {
		t.Fatalf("after autoNext idx=%d speed=%g, want idx=2 speed=2", p.idx, a.speedOf(modeDouyin))
	}

	// Opening a video from a cover grid (play) and opening a child video page (open) reset to 2x.
	a.setSpeed(modeDouyin, 0.75)
	grid := stub("精选", 2)
	grid.grid = true
	a.play(grid, 0)
	if a.speedOf(modeDouyin) != 2 {
		t.Fatalf("after play from grid speed = %g, want 2", a.speedOf(modeDouyin))
	}
	a.setSpeed(modeDouyin, 1)
	a.open(stub("作者作品", 2))
	if a.speedOf(modeDouyin) != 2 {
		t.Fatalf("after open playing child page speed = %g, want 2", a.speedOf(modeDouyin))
	}

	// Live rooms stay unaffected by playback speed.
	liveSlot := &slot{v: dy.Video{ID: "live-1", Live: &dy.Live{RoomID: "r1"}}}
	p.list = append(p.list, liveSlot)
	a.applyRate()

	// Temporary tweak before restart must NOT override persisted global default on next launch.
	a.setSpeed(modeDouyin, 1)
	flushTestSettings(t, a)
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"douyinDefaultSpeed": 2`) {
		t.Fatalf("settings.json missing douyinDefaultSpeed=2:\n%s", raw)
	}
	if strings.Contains(string(raw), `"biliDefaultSpeed"`) {
		t.Fatalf("settings.json should omit unset biliDefaultSpeed:\n%s", raw)
	}

	restarted := &app{settingsFile: settingsPath}
	restarted.loadSettings(settingsPath)
	if restarted.defaultSpeedOf(modeDouyin) != 2 || restarted.speedOf(modeDouyin) != 2 {
		t.Fatalf("restarted Douyin default=%g active=%g, want 2/2", restarted.defaultSpeedOf(modeDouyin), restarted.speedOf(modeDouyin))
	}
	if restarted.defaultSpeedOf(modeBili) != 0 || restarted.speedOf(modeBili) != 1 {
		t.Fatalf("restarted Bili default=%g active=%g, want 0/1", restarted.defaultSpeedOf(modeBili), restarted.speedOf(modeBili))
	}

	// Switching Douyin back to 记住上次 (0) restores remembered speed across swipes.
	a.setDefaultSpeed(modeDouyin, 0)
	a.setSpeed(modeDouyin, 1.5)
	a.moveVideo(p, 0, -1, time.Now())
	if a.speedOf(modeDouyin) != 1.5 {
		t.Fatalf("in 记住上次 mode, swipe should keep 1.5x; got %g", a.speedOf(modeDouyin))
	}
	flushTestSettings(t, a)
	raw2, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw2), `"douyinDefaultSpeed"`) {
		t.Fatalf("settings.json should omit douyinDefaultSpeed when set back to 记住上次:\n%s", raw2)
	}
}

func TestGlobalDefaultSpeedBiliMainMultiWindowPartsAndPGC(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")

	a := &app{
		mode:         modeBili,
		settingsFile: settingsPath,
		posted:       make(chan func(), 16),
	}
	a.bili = newBiliApp(bili.Config{ProfileDir: dir})
	tt := newTester(a)
	tt.Frame()

	// Verify 哔哩哔哩（MyBili）settings card displays 全局倍速 independently.
	a.openSettings(settingsModes)
	tt.Frame()
	if !tt.HasText("全局倍速") || !tt.HasText("记住上次") {
		t.Fatalf("Bili settings card missing 全局倍速 / 记住上次: %q", tt.Texts())
	}
	a.settingsOpen = false
	tt.Frame()

	// Set Bili global default speed to 1.75x; Douyin stays untouched.
	a.setDefaultSpeed(modeBili, 1.75)
	if a.defaultSpeedOf(modeBili) != 1.75 || a.speedOf(modeBili) != 1.75 || a.defaultSpeedOf(modeDouyin) != 0 {
		t.Fatalf("bili default=%g active=%g dy default=%g", a.defaultSpeedOf(modeBili), a.speedOf(modeBili), a.defaultSpeedOf(modeDouyin))
	}

	// Opening a new video in main player resets temporary 1x back to 1.75x.
	a.setSpeed(modeBili, 1)
	a.biliOpenVideoInMain(bili.Video{BVID: "BV1first", Title: "视频一"}, 0, nil, false)
	if a.speedOf(modeBili) != 1.75 {
		t.Fatalf("after biliOpenVideoInMain speed = %g, want 1.75", a.speedOf(modeBili))
	}

	// Switching multi-part (分P) resets temporary 1x back to 1.75x.
	bp := a.bili.player
	bp.detail.Pages = []bili.Page{{CID: 101, Index: 1, Part: "P1"}, {CID: 102, Index: 2, Part: "P2"}}
	a.setSpeed(modeBili, 1)
	a.biliPlayPartFor(bp, 1)
	if a.speedOf(modeBili) != 1.75 {
		t.Fatalf("after biliPlayPartFor speed = %g, want 1.75", a.speedOf(modeBili))
	}

	// Switching PGC / Bangumi episode resets temporary 1x back to 1.75x.
	a.setSpeed(modeBili, 1)
	a.biliOpenPGCInMain(1001, 2001, "番剧测试", "", 0)
	if a.speedOf(modeBili) != 1.75 {
		t.Fatalf("after biliOpenPGCInMain speed = %g, want 1.75", a.speedOf(modeBili))
	}
	pgcBP := a.bili.player
	pgcBP.pgc = &bili.PGCSeason{
		SeasonID: 1001,
		Episodes: []bili.PGCEpisode{{EPID: 2001, CID: 301}, {EPID: 2002, CID: 302}},
	}
	a.setSpeed(modeBili, 1)
	a.biliPlayPGCEpisodeFor(pgcBP, 1, 0)
	if a.speedOf(modeBili) != 1.75 {
		t.Fatalf("after biliPlayPGCEpisodeFor speed = %g, want 1.75", a.speedOf(modeBili))
	}

	// Multi-window child window starts at global default and resets on new video / part switch.
	oldNewOSWin := newBiliOSWindow
	newBiliOSWindow = func(*biliWindow) {}
	t.Cleanup(func() { newBiliOSWindow = oldNewOSWin })

	a.setSpeed(modeBili, 1) // temporary tweak in main window must not affect a new child window
	bw := a.biliOpenVideoInWindow(nil, bili.Video{BVID: "BV1win1", Title: "窗口视频1"}, 0, nil, false)
	if bw == nil || bw.speed != 1.75 {
		t.Fatalf("new child window speed = %v, want 1.75", bw)
	}
	bw.setSpeed(1)
	a.biliOpenVideoInWindow(bw, bili.Video{BVID: "BV1win2", Title: "窗口视频2"}, 0, nil, false)
	if bw.speed != 1.75 {
		t.Fatalf("child window after new video speed = %g, want 1.75", bw.speed)
	}
	bw.player.detail.Pages = []bili.Page{{CID: 501, Index: 1}, {CID: 502, Index: 2}}
	bw.setSpeed(1)
	a.biliPlayPartFor(bw.player, 1)
	if bw.speed != 1.75 {
		t.Fatalf("child window after part switch speed = %g, want 1.75", bw.speed)
	}

	// Persistence across restart.
	a.setSpeed(modeBili, 1)
	flushTestSettings(t, a)
	restarted := &app{settingsFile: settingsPath}
	restarted.loadSettings(settingsPath)
	if restarted.defaultSpeedOf(modeBili) != 1.75 || restarted.speedOf(modeBili) != 1.75 {
		t.Fatalf("restarted Bili default=%g active=%g, want 1.75/1.75", restarted.defaultSpeedOf(modeBili), restarted.speedOf(modeBili))
	}
}
