package app

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

func newBiliWinTester(bw *biliWindow, width, height int) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		testViewMu.Lock()
		defer testViewMu.Unlock()
		bw.view(c)
	}, width, height)
}

func waitMultiWin(t *testing.T, a *app, testers []*ui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		for {
			select {
			case fn := <-a.posted:
				fn()
			default:
				goto framed
			}
		}
	framed:
		for _, tt := range testers {
			if tt != nil {
				tt.Frame()
			}
		}
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestBiliWindowCommentPicture(t *testing.T) {
	t.Parallel()
	pic := samplePNG(t, 800, 600)
	svc := &stubBiliService{
		fetchImageFn: func(string) ([]byte, error) { return pic, nil },
		commentsFn: func(context.Context, int64, string, int) (bili.CommentPage, error) {
			return bili.CommentPage{Items: []bili.Comment{{
				RPID: 1, Author: "观众", Content: "看图",
				Pictures: []bili.CommentPicture{{URL: "https://example.invalid/a.png"}, {URL: "https://example.invalid/b.png"}},
			}}}, nil
		},
	}
	a, main, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	a.biliOpenVideo(bili.Video{AID: 1, BVID: "BV1pic000001", CID: 11, Title: "评论图片"})
	bw := a.bili.windows[0]
	bw.theater = true
	child := newBiliWinTester(bw, 1180, 720)
	child.Frame()
	child.Key(0, ui.KeyX) // theater starts with the drawer closed
	waitMultiWin(t, a, []*ui.Tester{main, child}, "playing with comment pictures", func() bool {
		_, ok := child.Find("查看评论图片")
		return ok && bw.player.pl.vp != nil
	})
	vp := bw.player.pl.vp.(*fakeHGVideoPlayer)
	vp.setPos(42 * time.Second)
	if err := child.Click("查看评论图片"); err != nil {
		t.Fatal(err)
	}
	child.Frame()
	main.Frame()
	if !bw.picViewer.open || !child.HasText("1 / 2") || main.HasText("1 / 2") || a.picViewer.open || !bw.video.off {
		t.Fatalf("viewer in child=%v main=%v, native video off=%v", child.HasText("1 / 2"), a.picViewer.open, bw.video.off)
	}
	waitMultiWin(t, a, []*ui.Tester{main, child}, "picture drawn in child window", func() bool {
		canvas, ok := child.Find("切换图片缩放")
		if !ok {
			return false
		}
		pixel := child.Image().RGBAAt(int(canvas.X+canvas.W/2), int(canvas.Y+canvas.H/2))
		return pixel.R == 200 && pixel.G == 100 && pixel.B == 60 // samplePNG
	})
	child.Key(0, ui.KeyRight)
	child.Frame()
	if !child.HasText("2 / 2") {
		t.Fatal("Right did not advance the picture")
	}
	canvas, ok := child.Find("切换图片缩放")
	if !ok {
		t.Fatal("missing picture canvas")
	}
	child.Wheel(canvas.X+canvas.W/2, canvas.Y+canvas.H/2, 0, -40)
	child.Frame()
	if !child.HasText("125%") {
		t.Fatal("wheel did not zoom the picture")
	}
	child.Key(0, ui.KeySpace)
	child.Key(0, ui.Key0)
	child.Frame()
	if !child.HasText("100%") || bw.player.paused || vp.Position() != 42*time.Second {
		t.Fatalf("viewer keys reached player or failed to reset zoom: paused=%v pos=%v", bw.player.paused, vp.Position())
	}
	// Fail the download before touching the system clipboard or save panel.
	svc.mu.Lock()
	svc.fetchImageFn = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	svc.mu.Unlock()
	for button, message := range map[string]string{"复制图片": "复制图片失败", "保存图片": "下载图片失败"} {
		if err := child.Click(button); err != nil {
			t.Fatal(err)
		}
		waitMultiWin(t, a, []*ui.Tester{main, child}, message, func() bool { return child.HasText(message) })
		if main.HasText(message) {
			t.Fatalf("%s also notified the main window", button)
		}
	}
	child.Key(0, ui.KeyEscape)
	child.Frame()
	if bw.picViewer.open || child.HasText("2 / 2") || !bw.theater || bw.closed || bw.player.paused || vp.Position() != 42*time.Second {
		t.Fatal("Escape must close only the picture viewer")
	}
	child.Key(0, ui.Key0)
	child.Frame()
	if vp.Position() != 0 || !child.HasText("回到开头") || !child.HasText("00:00") {
		t.Fatalf("0 after closing viewer: pos=%v, texts=%q", vp.Position(), child.Texts())
	}
}

func TestBiliWindowModeSettingsToggleAndPersistence(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{AID: 1, BVID: "BV1set000001", CID: 11, Title: "设置页测试视频"}}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()

	// Default is single-window mode to preserve existing behavior.
	if a.biliMultiWindow() {
		t.Fatal("expected default Bilibili window mode to be single-window")
	}

	// Open Settings on the MyBili section and toggle to 多窗口.
	a.openModeSettings(modeBili)
	tt.Frame()
	if !tt.HasText("窗口模式") {
		t.Fatalf("MyBili settings missing 窗口模式 row; texts=%q", tt.Texts())
	}
	if err := tt.Click("多窗口"); err != nil {
		t.Fatalf("Click(多窗口): %v", err)
	}
	tt.Frame()
	if !a.biliMultiWindow() {
		t.Fatal("clicking 多窗口 did not enable multi-window mode")
	}
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings(multi): %v", err)
	}

	// Reload settings into a new app and verify persistence.
	reloaded := withRoots(&app{volume: 1, pages: []*page{stub("推荐", 1)}})
	reloaded.loadSettings(a.settingsFile)
	if !reloaded.biliMultiWindow() {
		t.Fatal("multi-window mode did not persist across settings reload")
	}

	// Toggle back to 单窗口, persist, and verify default omits JSON key.
	if err := tt.Click("单窗口"); err != nil {
		t.Fatalf("Click(单窗口): %v", err)
	}
	tt.Frame()
	if a.biliMultiWindow() {
		t.Fatal("clicking 单窗口 did not return to single-window mode")
	}
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings(single): %v", err)
	}
	raw, err := os.ReadFile(a.settingsFile)
	if err != nil {
		t.Fatalf("ReadFile(settings.json): %v", err)
	}
	if strings.Contains(string(raw), "biliWindowMode") {
		t.Fatalf("default single-window mode should omit biliWindowMode in JSON, got %s", string(raw))
	}
	reloaded2 := withRoots(&app{volume: 1, pages: []*page{stub("推荐", 1)}})
	reloaded2.loadSettings(a.settingsFile)
	if reloaded2.biliMultiWindow() {
		t.Fatal("reloaded app stayed in multi-window mode after resetting to single-window")
	}
}

func TestBiliSingleWindowModePreservesInWindowNavigation(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{
				{AID: 101, BVID: "BV1sgl000001", CID: 1011, Title: "单窗口视频甲", Owner: bili.Author{MID: 1, Name: "UP甲"}},
				{AID: 102, BVID: "BV1sgl000002", CID: 1021, Title: "单窗口视频乙", Owner: bili.Author{MID: 2, Name: "UP乙"}},
			}, nil
		},
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			if bvid == "BV1sgl000002" {
				return bili.VideoDetail{
					Video: bili.Video{AID: 102, BVID: bvid, CID: 1021, Title: "单窗口视频乙"},
					Pages: []bili.Page{{Index: 1, CID: 1021, Part: "P1", Duration: time.Minute}},
				}, nil
			}
			return bili.VideoDetail{
				Video: bili.Video{AID: 101, BVID: bvid, CID: 1011, Title: "单窗口视频甲"},
				Pages: []bili.Page{{Index: 1, CID: 1011, Part: "P1", Duration: time.Minute}},
			}, nil
		},
		relatedFn: func(context.Context, string) ([]bili.Video, error) {
			return []bili.Video{{AID: 102, BVID: "BV1sgl000002", CID: 1021, Title: "单窗口视频乙", Owner: bili.Author{Name: "UP乙"}}}, nil
		},
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			return bili.Playback{URL: "https://example.invalid/" + bvid, CID: cid, Quality: 64, QualityLabel: "720P", Duration: time.Minute}, nil
		},
	}

	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	waitMultiWin(t, a, []*ui.Tester{tt}, "home loaded", func() bool {
		return a.bili != nil && a.bili.homeList(0).loaded
	})

	if err := tt.Click("单窗口视频甲"); err != nil {
		t.Fatalf("Click(单窗口视频甲): %v", err)
	}
	waitMultiWin(t, a, []*ui.Tester{tt}, "in-window player ready", func() bool {
		return a.biliPlaying() && a.bili.player != nil && a.bili.player.pl.vp != nil && a.bili.player.relatedLoaded
	})
	if len(a.bili.windows) != 0 {
		t.Fatalf("single-window mode spawned %d child windows, want 0", len(a.bili.windows))
	}
	if a.bili.player.video.BVID != "BV1sgl000001" {
		t.Fatalf("main player BVID = %q, want BV1sgl000001", a.bili.player.video.BVID)
	}

	// Clicking a related video replaces the main window player without spawning child windows.
	a.bili.player.drawerOpen = true
	a.bili.player.drawerTab = biliDrawerTabRelated
	tt.Frame()
	if err := tt.Click("单窗口视频乙"); err != nil {
		t.Fatalf("Click(related 单窗口视频乙): %v", err)
	}
	waitMultiWin(t, a, []*ui.Tester{tt}, "related video loaded in main window", func() bool {
		return a.biliPlaying() && a.bili.player != nil && a.bili.player.video.BVID == "BV1sgl000002" && a.bili.player.pl.vp != nil && opened.len() == 2
	})
	if len(a.bili.windows) != 0 {
		t.Fatalf("single-window related navigation spawned %d child windows, want 0", len(a.bili.windows))
	}
	if !opened.at(0).closed {
		t.Fatal("expected previous single-window stream to be closed on video replacement")
	}
}

func TestBiliCollectionWaitsForComments(t *testing.T) {
	for _, tc := range []struct {
		name string
		page bili.CommentPage
		want int
	}{
		{"comments", bili.CommentPage{Total: 1, Items: []bili.Comment{{RPID: 1, Content: "首条评论"}}}, biliDrawerTabComments},
		{"empty", bili.CommentPage{}, biliDrawerTabParts},
		{"limited", bili.CommentPage{GuestLimited: true}, biliDrawerTabComments},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ready := make(chan struct{})
			svc := &stubBiliService{
				detailFn: func(_ context.Context, id string) (bili.VideoDetail, error) {
					return bili.VideoDetail{Video: bili.Video{BVID: id, AID: 11, CID: 21}, Pages: []bili.Page{{CID: 21}, {CID: 22}}}, nil
				},
				commentsFn: func(ctx context.Context, _ int64, _ string, _ int) (bili.CommentPage, error) {
					select {
					case <-ready:
						return tc.page, nil
					case <-ctx.Done():
						return bili.CommentPage{}, ctx.Err()
					}
				},
			}
			a, tt, _ := newBiliTestApp(t, svc)
			a.switchMode(modeBili)
			a.biliOpenVideo(bili.Video{BVID: "BV1partWin01"})
			bp := a.bili.player
			waitUntil(t, a, tt, "collection detail", func() bool { return bp.detailLoaded && bp.comments.loading })
			if bp.drawerTab != biliDrawerTabComments {
				t.Error("switched to episodes before comments arrived")
			}
			close(ready)
			waitUntil(t, a, tt, "comments", func() bool { return bp.comments.loaded })
			tt.Frame()
			if bp.drawerTab != tc.want {
				t.Fatalf("selected tab %d, want %d", bp.drawerTab, tc.want)
			}
		})
	}
}

func TestBiliMultiWindowSideBySideOpenCloseAndIsolation(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{
				{AID: 201, BVID: "BV1win000001", CID: 2011, Title: "多窗视频一号", Duration: 3 * time.Minute, Owner: bili.Author{MID: 11, Name: "创作者一号"}},
				{AID: 202, BVID: "BV1win000002", CID: 2021, Title: "多窗视频二号", Duration: 4 * time.Minute, Owner: bili.Author{MID: 12, Name: "创作者二号"}},
			}, nil
		},
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			switch bvid {
			case "BV1win000001":
				return bili.VideoDetail{
					Video: bili.Video{AID: 201, BVID: bvid, CID: 2011, Title: "多窗视频一号", Duration: 3 * time.Minute, Owner: bili.Author{MID: 11, Name: "创作者一号"}},
					Pages: []bili.Page{{Index: 1, CID: 2011, Part: "正片", Duration: 3 * time.Minute}},
				}, nil
			default:
				return bili.VideoDetail{
					Video: bili.Video{AID: 202, BVID: bvid, CID: 2021, Title: "多窗视频二号", Duration: 4 * time.Minute, Owner: bili.Author{MID: 12, Name: "创作者二号"}},
					Pages: []bili.Page{{Index: 1, CID: 2021, Part: "正片", Duration: 4 * time.Minute}},
				}, nil
			}
		},
		commentsFn: func(_ context.Context, aid int64, _ string, _ int) (bili.CommentPage, error) {
			if aid == 201 {
				return bili.CommentPage{Total: 1, Items: []bili.Comment{{RPID: 1, Author: "观众A", Content: "一号窗口评论"}}}, nil
			}
			return bili.CommentPage{Total: 1, Items: []bili.Comment{{RPID: 2, Author: "观众B", Content: "二号窗口评论"}}}, nil
		},
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			return bili.Playback{URL: "https://example.invalid/" + bvid, CID: cid, Quality: 64, QualityLabel: "720P", Duration: 3 * time.Minute}, nil
		},
	}

	a, mainT, opened := newBiliTestApp(t, svc)
	a.volume = 0.8
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	waitMultiWin(t, a, []*ui.Tester{mainT}, "home loaded", func() bool {
		return a.bili != nil && a.bili.homeList(0).loaded
	})

	// Click both videos from Home browse page -> spawns 2 independent windows;
	// main window stays on Home browse page with no in-window player.
	if err := mainT.Click("多窗视频一号"); err != nil {
		t.Fatalf("Click(多窗视频一号): %v", err)
	}
	if err := mainT.Click("多窗视频二号"); err != nil {
		t.Fatalf("Click(多窗视频二号): %v", err)
	}
	if len(a.bili.windows) != 2 {
		t.Fatalf("open child windows = %d, want 2", len(a.bili.windows))
	}
	if a.biliPlaying() || a.bili.player != nil || len(a.bili.stack) != 0 {
		t.Fatalf("main window should remain on Home browse page: playing=%v player=%v stack=%d", a.biliPlaying(), a.bili.player != nil, len(a.bili.stack))
	}

	w1, w2 := a.bili.windows[0], a.bili.windows[1]
	if &w1.video == &a.mainVideo || &w2.video == &a.mainVideo || &w1.video == &w2.video {
		t.Fatal("child windows must each own an isolated nativeSurface")
	}

	w1T := newBiliWinTester(w1, 1180, 720)
	w2T := newBiliWinTester(w2, 1180, 720)
	waitMultiWin(t, a, []*ui.Tester{mainT, w1T, w2T}, "both child windows streaming with details and comments", func() bool {
		return w1.player != nil && w1.player.pl.vp != nil && w1.player.detailLoaded && w1.player.comments.loaded &&
			w2.player != nil && w2.player.pl.vp != nil && w2.player.detailLoaded && w2.player.comments.loaded &&
			opened.len() == 2
	})

	if w1.title() != "多窗视频一号" || w1T.HasText("多窗视频一号") || !w1T.HasText("一号窗口评论") {
		t.Fatalf("window 1 title duplicated, incorrect or comment missing; texts=%q", w1T.Texts())
	}
	if w2.title() != "多窗视频二号" || w2T.HasText("多窗视频二号") || !w2T.HasText("二号窗口评论") {
		t.Fatalf("window 2 title duplicated, incorrect or comment missing; texts=%q", w2T.Texts())
	}
	if !mainT.HasText("多窗视频一号") || !mainT.HasText("多窗视频二号") {
		t.Fatalf("main window lost browse cards; texts=%q", mainT.Texts())
	}

	// Clicking an already-open video reuses/focuses its existing child window instead of spawning a 3rd.
	if err := mainT.Click("多窗视频一号"); err != nil {
		t.Fatalf("second Click(多窗视频一号): %v", err)
	}
	mainT.Frame()
	if len(a.bili.windows) != 2 || a.bili.windows[0] != w1 {
		t.Fatalf("re-clicking already-open video changed windows: count=%d", len(a.bili.windows))
	}

	w1T.Move(300, 200)
	w1T.Advance(250 * time.Millisecond)
	volume, ok := w1T.Find("音量")
	if !ok {
		t.Fatal("missing child volume button")
	}
	w1T.Wheel(volume.X+volume.W/2, volume.Y+volume.H/2, 0, 40)
	if math.Abs(w1.volume-0.7) > 1e-6 || w2.volume != 0.8 || a.volume != 0.8 || !w1T.HasText("70%") {
		t.Errorf("wheel volumes: child=%v sibling=%v main=%v", w1.volume, w2.volume, a.volume)
	}

	// Window-local shortcuts in w1 (Space, M, Down, Right, F, Esc, X) MUST target ONLY w1.
	fp1 := w1.player.pl.vp.(*fakeHGVideoPlayer)
	fp2 := w2.player.pl.vp.(*fakeHGVideoPlayer)

	w1T.Key(0, ui.KeySpace)
	w1T.Frame()
	if !w1.player.paused || w2.player.paused {
		t.Fatalf("Space in w1: w1.paused=%v w2.paused=%v, want (true, false)", w1.player.paused, w2.player.paused)
	}
	start := fp1.Position()
	w1T.KeyDown(ui.KeyRight)
	w1T.Advance(time.Second)
	if w1.player.paused || !fp1.Playing() || w1.rate() != 2 || w2.rate() != 1 {
		t.Fatalf("paused hold: playing=%v rates=%g/%g", fp1.Playing(), w1.rate(), w2.rate())
	}
	w1T.KeyUp(ui.KeyRight)
	w1T.Frame()
	if w1.player.paused || w1.rate() != 1 || fp1.Position() != start || len(fp2.seekLog()) != 0 {
		t.Fatalf("paused hold in w1: w1 seeks=%v w2 seeks=%v", fp1.seekLog(), fp2.seekLog())
	}
	w1T.Key(0, ui.KeySpace)
	w1T.Frame()
	w1T.Key(0, ui.KeyRight)
	w1T.Frame()
	if w1.player.paused || !fp1.Playing() || fp1.Position() != start+5*time.Second {
		t.Fatal("paused tap in w1 did not seek and resume")
	}

	w1T.Key(0, ui.KeyM)
	w1T.Frame()
	if !w1.muted || w2.muted || a.muted {
		t.Fatalf("M in w1: w1.muted=%v w2.muted=%v a.muted=%v, want (true, false, false)", w1.muted, w2.muted, a.muted)
	}

	w1T.Key(0, ui.KeyDown)
	w1T.Frame()
	if w1.muted || math.Abs(w1.volume-0.0) > 1e-6 {
		// Muted base is 0, Down clamps at 0 and unmutes; then Up raises w1 to 0.1 while w2 stays 0.8.
		t.Fatalf("Down from muted in w1: muted=%v vol=%v", w1.muted, w1.volume)
	}
	w1T.Key(0, ui.KeyUp)
	w1T.Frame()
	if math.Abs(w1.volume-0.1) > 1e-6 || math.Abs(w2.volume-0.8) > 1e-6 || math.Abs(a.volume-0.8) > 1e-6 {
		t.Fatalf("Up in w1: w1=%v w2=%v main=%v, want (0.1, 0.8, 0.8)", w1.volume, w2.volume, a.volume)
	}

	a.volumeStepPct = 2
	w1T.Key(ui.Shift, ui.KeyMinus)
	w2T.Key(0, ui.KeyUp)
	if w1.volume != .08 || w2.volume != .82 || a.volume != .8 {
		t.Fatalf("2%% step: w1=%g w2=%g main=%g", w1.volume, w2.volume, a.volume)
	}

	// Quick tap on Right seeks only w1 (+5s), and holding Right boosts only w1.
	w1T.Key(0, ui.KeyRight)
	w1T.Frame()
	w1T.Frame()
	if fp1.Position() != start+10*time.Second || len(fp2.seekLog()) != 0 {
		t.Fatalf("Right seek in w1: fp1 seeks=%v fp2 seeks=%v", fp1.seekLog(), fp2.seekLog())
	}
	w1T.KeyDown(ui.KeyRight)
	w1T.Frame()
	w1T.Advance(boostHoldDelay)
	w1T.Frame()
	if w1.rate() != float64(defaultBoostRate) || w2.rate() != 1 {
		t.Fatalf("Right hold in w1: w1.rate=%g w2.rate=%g, want (%g, 1)", w1.rate(), w2.rate(), float64(defaultBoostRate))
	}
	w1T.KeyUp(ui.KeyRight)
	w1T.Frame()
	if w1.rate() != 1 {
		t.Fatalf("Right release in w1: w1.rate=%g, want 1", w1.rate())
	}

	// Fullscreen (F / Esc) applies only to w1.
	w1T.Key(0, ui.KeyF)
	w1T.Frame()
	if !w1.fullScreen() || w2.fullScreen() || a.fullScreen() {
		t.Fatalf("F in w1: w1=%v w2=%v main=%v, want (true, false, false)", w1.fullScreen(), w2.fullScreen(), a.fullScreen())
	}
	w1T.Key(0, ui.KeyEscape)
	w1T.Frame()
	if w1.fullScreen() || w1.theater {
		t.Fatalf("Esc in w1 did not exit fullscreen/theater: fs=%v theater=%v", w1.fullScreen(), w1.theater)
	}

	// Drawer toggle (X) applies only to w1.
	w1DrawerBefore, w2DrawerBefore := w1.player.drawerOpen, w2.player.drawerOpen
	w1T.Key(0, ui.KeyX)
	w1T.Frame()
	if w1.player.drawerOpen == w1DrawerBefore || w2.player.drawerOpen != w2DrawerBefore {
		t.Fatalf("X in w1: w1.drawerOpen=%v (was %v), w2.drawerOpen=%v (was %v)", w1.player.drawerOpen, w1DrawerBefore, w2.player.drawerOpen, w2DrawerBefore)
	}

	// Main-window modal dialogs must NEVER blank child windows' native surfaces.
	a.settingsOpen = true
	mainT.Frame()
	w1T.Frame()
	w2T.Frame()
	if w1.video.off || w2.video.off {
		t.Fatalf("main window settings modal blanked child video surfaces: w1.off=%v w2.off=%v", w1.video.off, w2.video.off)
	}
	a.settingsOpen = false
	mainT.Frame()

	if _, ok := w1T.Find("关闭窗口"); ok {
		t.Error("child duplicates the native close button")
	}
	click(t, mainT, "播放窗口 · 2")
	click(t, mainT, "关闭窗口 多窗视频一号")
	w1T.Frame()
	mainT.Frame()
	w2T.Frame()

	if !w1.closed || w1.player != nil {
		t.Fatalf("w1 not torn down on close: closed=%v player=%v", w1.closed, w1.player != nil)
	}
	if !fp1.closed {
		t.Fatal("closing w1 did not close w1's underlying video stream")
	}
	if len(a.bili.windows) != 1 || a.bili.windows[0] != w2 {
		t.Fatalf("remaining windows after closing w1 = %d, want [w2]", len(a.bili.windows))
	}
	if w2.closed || w2.player == nil || fp2.closed || w2.title() != "多窗视频二号" {
		t.Fatalf("closing w1 disrupted sibling w2: closed=%v player=%v fp2.closed=%v", w2.closed, w2.player != nil, fp2.closed)
	}
	if !mainT.HasText("多窗视频一号") {
		t.Fatal("closing w1 disrupted main browse window")
	}
}

func TestBiliWindowManagerCloseLastInEnglish(t *testing.T) {
	defer setUILang(uiLang())
	a, tt, _ := newBiliTestApp(t, &stubBiliService{})
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	setUILang(langEnglish)
	a.biliOpenVideo(bili.Video{BVID: "BV1mgr000001", CID: 11, Title: "Sunrise"})
	tt.Frame()
	click(t, tt, "Players · 1")
	click(t, tt, "Close window Sunrise")
	if tt.HasText("Players ·") || tt.HasText("Close all") {
		t.Fatal(tt.Texts())
	}
	a.biliOpenVideo(bili.Video{BVID: "BV1mgr000002", CID: 22, Title: "Sunset"})
	tt.Frame()
	if !tt.HasText("Players · 1") || tt.HasText("Close all") {
		t.Fatal(tt.Texts())
	}
}

func TestBiliWindowManager(t *testing.T) {
	t.Parallel()
	a, tt, opened := newBiliTestApp(t, &stubBiliService{})
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	tt.Frame()
	if tt.HasText("播放窗口 ·") {
		t.Fatal("window manager shown with no players")
	}
	for _, v := range []bili.Video{
		{BVID: "BV1mgr000001", CID: 11, Title: "山间日出"},
		{BVID: "BV1mgr000002", CID: 22, Title: "海边日落"},
		{BVID: "BV1mgr000003", CID: 33, Title: "城市夜景"},
	} {
		a.biliOpenVideo(v)
	}
	waitMultiWin(t, a, []*ui.Tester{tt}, "three video streams", func() bool {
		return len(a.bili.windows) == 3 && a.bili.windows[0].player.pl.vp != nil &&
			a.bili.windows[1].player.pl.vp != nil && a.bili.windows[2].player.pl.vp != nil
	})
	middle := a.bili.windows[1].player.pl.vp.(*fakeHGVideoPlayer)
	a.setBiliWindowMode(biliWindowModeSingle)
	tt.Frame()
	if tt.HasText("播放窗口 ·") {
		t.Fatal("window manager shown in single-window mode")
	}
	a.setBiliWindowMode(biliWindowModeMulti)
	tt.Frame()
	click(t, tt, "海边日落")
	if tt.HasText("全部关闭") || middle.closed {
		t.Fatal("direct switch should leave the manager closed and the player running")
	}
	click(t, tt, "播放窗口 · 3")
	if !tt.HasText("山间日出") || !tt.HasText("海边日落") || !tt.HasText("城市夜景") {
		t.Fatalf("missing player titles: %q", tt.Texts())
	}
	click(t, tt, "海边日落")
	if tt.HasText("全部关闭") || !tt.HasText("播放窗口 · 3") || middle.closed {
		t.Fatal("focusing a headless player should dismiss the list and keep all windows open")
	}
	click(t, tt, "播放窗口 · 3")
	click(t, tt, "关闭窗口 海边日落")
	if !middle.closed || !tt.HasText("播放窗口 · 2") || tt.HasText("海边日落") || !tt.HasText("山间日出") || !tt.HasText("城市夜景") {
		t.Fatalf("closing the middle player did not leave both siblings: %q", tt.Texts())
	}
	click(t, tt, "全部关闭")
	if a.biliHasWindows() || tt.HasText("播放窗口 ·") || tt.HasText("全部关闭") {
		t.Fatalf("window manager still visible after closing all: %q", tt.Texts())
	}
	for i := range opened.len() {
		if !opened.at(i).closed {
			t.Fatalf("stream %d not released", i)
		}
	}
}

func TestBiliMultiWindowPGCEpisodesPartsAndRelatedInsideChildWindow(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			if bvid == "BV1relWin002" {
				return bili.VideoDetail{
					Video: bili.Video{AID: 302, BVID: bvid, CID: 3021, Title: "相关推荐目标视频", Duration: 2 * time.Minute},
					Pages: []bili.Page{{Index: 1, CID: 3021, Part: "完整版", Duration: 2 * time.Minute}},
				}, nil
			}
			return bili.VideoDetail{
				Video: bili.Video{AID: 301, BVID: bvid, CID: 3011, Title: "双P教程视频", Duration: 5 * time.Minute},
				Pages: []bili.Page{
					{Index: 1, CID: 3011, Part: "上篇", Duration: 2 * time.Minute},
					{Index: 2, CID: 3012, Part: "下篇", Duration: 3 * time.Minute},
				},
			}, nil
		},
		relatedFn: func(_ context.Context, bvid string) ([]bili.Video, error) {
			if bvid == "BV1partWin01" {
				return []bili.Video{{AID: 302, BVID: "BV1relWin002", CID: 3021, Title: "相关推荐目标视频", Owner: bili.Author{Name: "推荐UP"}}}, nil
			}
			return nil, nil
		},
		pgcDetailFn: func(_ context.Context, seasonID, _ int64) (bili.PGCSeason, error) {
			return bili.PGCSeason{
				SeasonID: seasonID,
				Title:    "多窗测试番剧",
				Episodes: []bili.PGCEpisode{
					{EPID: 9001, AID: 401, CID: 4011, BVID: "BV1ep0000001", Title: "1", LongTitle: "序幕", Duration: 24 * time.Minute},
					{EPID: 9002, AID: 402, CID: 4021, BVID: "BV1ep0000002", Title: "2", LongTitle: "启程", Duration: 24 * time.Minute},
				},
			}, nil
		},
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			return bili.Playback{URL: "https://example.invalid/" + bvid, CID: cid, Quality: 64, QualityLabel: "720P", Duration: 2 * time.Minute}, nil
		},
		pgcPlayURLFn: func(_ context.Context, epID, cid int64, _ int) (bili.Playback, error) {
			return bili.Playback{URL: "https://example.invalid/pgc", CID: cid, Quality: 64, QualityLabel: "720P", Duration: 24 * time.Minute}, nil
		},
	}

	a, mainT, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	mainT.Frame()

	// Open a multi-P video window and a PGC bangumi window simultaneously.
	a.biliOpenVideo(bili.Video{AID: 301, BVID: "BV1partWin01", CID: 3011, Title: "双P教程视频"})
	a.biliOpenPGC(47836, 0, "多窗测试番剧", "")
	if len(a.bili.windows) != 2 {
		t.Fatalf("expected 2 child windows (video + PGC), got %d", len(a.bili.windows))
	}
	wVid, wPGC := a.bili.windows[0], a.bili.windows[1]
	vidT := newBiliWinTester(wVid, 1180, 720)
	pgcT := newBiliWinTester(wPGC, 1180, 720)

	waitMultiWin(t, a, []*ui.Tester{mainT, vidT, pgcT}, "both video and PGC windows ready", func() bool {
		return wVid.player != nil && wVid.player.pl.vp != nil && len(wVid.player.detail.Pages) == 2 && wVid.player.relatedLoaded &&
			wPGC.player != nil && wPGC.player.pl.vp != nil && wPGC.player.pgc != nil && opened.len() == 2
	})

	// Switch part P1 -> P2 inside wVid via UI click; wPGC stays untouched on Ep1.
	wVid.player.drawerOpen = true
	wVid.player.drawerTab = biliDrawerTabParts
	vidT.Frame()
	if err := vidT.Click("P2  下篇"); err != nil {
		t.Fatalf("Click(P2  下篇) in wVid: %v", err)
	}
	waitMultiWin(t, a, []*ui.Tester{vidT, pgcT}, "wVid switched to P2", func() bool {
		return wVid.player.partIdx == 1 && wVid.player.pl.vp != nil && opened.len() == 3
	})
	if wPGC.player.pgcEpIdx != 0 {
		t.Fatalf("switching part in wVid mutated wPGC episode to %d", wPGC.player.pgcEpIdx)
	}
	if !strings.Contains(wVid.title(), "P2") {
		t.Fatalf("wVid title after switching to P2 = %q, want P2 suffix", wVid.title())
	}

	// Switch episode Ep1 -> Ep2 inside wPGC via UI click; wVid stays untouched on P2.
	wPGC.player.drawerOpen = true
	wPGC.player.drawerTab = biliDrawerTabParts
	pgcT.Frame()
	if err := pgcT.Click("第2话  启程"); err != nil {
		t.Fatalf("Click(第2话  启程) in wPGC: %v", err)
	}
	waitMultiWin(t, a, []*ui.Tester{vidT, pgcT}, "wPGC switched to Ep2", func() bool {
		return wPGC.player.pgcEpIdx == 1 && wPGC.player.pl.vp != nil && opened.len() == 4
	})
	if wVid.player.partIdx != 1 {
		t.Fatalf("switching episode in wPGC mutated wVid partIdx to %d", wVid.player.partIdx)
	}

	mainT.Frame()
	click(t, mainT, "播放窗口 · 2")
	if !mainT.HasText("双P教程视频 · P2") || !mainT.HasText("多窗测试番剧 · 第2话  启程") {
		t.Fatalf("window list missing current part or episode: %q", mainT.Texts())
	}
	click(t, mainT, "播放窗口 · 2")

	// Click a Related video inside wVid -> plays in-place in wVid (no 3rd window spawned, wPGC untouched).
	oldVidStream := wVid.player.pl.vp.(*fakeHGVideoPlayer)
	wVid.player.drawerTab = biliDrawerTabRelated
	vidT.Frame()
	if err := vidT.Click("相关推荐目标视频"); err != nil {
		t.Fatalf("Click(相关推荐目标视频) in wVid: %v", err)
	}
	waitMultiWin(t, a, []*ui.Tester{vidT, pgcT}, "related video playing in wVid", func() bool {
		return wVid.player != nil && wVid.player.video.BVID == "BV1relWin002" && wVid.player.pl.vp != nil && opened.len() == 5
	})
	if len(a.bili.windows) != 2 {
		t.Fatalf("clicking related video inside child window changed window count to %d, want 2", len(a.bili.windows))
	}
	if !oldVidStream.closed {
		t.Fatal("previous stream in wVid was not closed when switching to related video")
	}
	if wPGC.closed || wPGC.player == nil || wPGC.player.pgcEpIdx != 1 {
		t.Fatal("wPGC was affected by related video navigation in wVid")
	}

	// Cmd+W inside wPGC closes only wPGC.
	pgcStream := wPGC.player.pl.vp.(*fakeHGVideoPlayer)
	pgcT.Key(ui.Cmd, ui.KeyW)
	pgcT.Frame()
	if !wPGC.closed || !pgcStream.closed {
		t.Fatalf("Cmd+W did not close wPGC cleanly: closed=%v streamClosed=%v", wPGC.closed, pgcStream.closed)
	}
	if len(a.bili.windows) != 1 || a.bili.windows[0] != wVid || wVid.closed {
		t.Fatalf("Cmd+W on wPGC disrupted wVid: len=%d wVid.closed=%v", len(a.bili.windows), wVid.closed)
	}
}

func TestBiliMultiWindowReturnFocus(t *testing.T) {
	a, _, _ := newBiliTestApp(t, &stubBiliService{})
	a.setBiliWindowMode(biliWindowModeMulti)
	var focused []*biliWindow
	orig := focusBiliOSWindow
	focusBiliOSWindow = func(bw *biliWindow) { focused = append(focused, bw) }
	t.Cleanup(func() { focusBiliOSWindow = orig })
	check := func(step string, want *biliWindow) {
		t.Helper()
		if want == nil && len(focused) != 0 || want != nil && (len(focused) != 1 || focused[0] != want) {
			t.Fatalf("%s: focus requests %v, want %p", step, focused, want)
		}
		focused = nil
	}
	a.switchMode(modeBili)
	check("no windows", nil)
	first, second, third := a.biliNewWindow(), a.biliNewWindow(), a.biliNewWindow()
	for _, bw := range []*biliWindow{third, first, second} {
		bw.player = &biliPlayer{owner: bw}
		bw.recordFocus()
	}
	a.switchMode(modeBili)
	check("already browsing", nil)
	a.switchMode(modeDouyin)
	check("leaving Bili", nil)
	a.switchMode(modeBili)
	check("most recent", second)
	second.close()
	a.switchMode(modeDouyin)
	a.switchMode(modeBili)
	check("previous after close", first)
	a.settingsSave.biliFocusMainOnReturn = true
	a.switchMode(modeDouyin)
	a.switchMode(modeBili)
	check("disabled", nil)
	a.settingsSave.biliFocusMainOnReturn = false
	a.setBiliWindowMode(biliWindowModeSingle)
	a.switchMode(modeDouyin)
	a.switchMode(modeBili)
	check("single window", nil)
	a.setBiliWindowMode(biliWindowModeMulti)
	a.switchMode(modeDouyin)
	// Exercise the browse callback without requiring a native event loop.
	biliSwitchToBili(a)
	if a.mode != modeBili {
		t.Fatal("browse did not return to Bili")
	}
	check("browse from child", nil)
}

func TestBiliMultiWindowModeSwitchSurvivalAndAppQuitCleanup(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			return bili.Playback{URL: "https://example.invalid/" + bvid, CID: cid, Quality: 64, QualityLabel: "720P", Duration: time.Minute}, nil
		},
	}

	a, mainT, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	mainT.Frame()

	videos := []bili.Video{
		{AID: 501, BVID: "BV1app000001", CID: 5011, Title: "常驻一"},
		{AID: 502, BVID: "BV1app000002", CID: 5021, Title: "常驻二"},
		{AID: 503, BVID: "BV1app000003", CID: 5031, Title: "常驻三"},
	}
	for _, v := range videos {
		a.biliOpenVideo(v)
	}
	if len(a.bili.windows) != 3 {
		t.Fatalf("expected 3 open child windows, got %d", len(a.bili.windows))
	}
	wins := append([]*biliWindow(nil), a.bili.windows...)
	testers := []*ui.Tester{mainT}
	for _, w := range wins {
		testers = append(testers, newBiliWinTester(w, 1000, 640))
	}
	waitMultiWin(t, a, testers, "all 3 child windows streaming", func() bool {
		return opened.len() == 3 &&
			wins[0].player != nil && wins[0].player.pl.vp != nil &&
			wins[1].player != nil && wins[1].player.pl.vp != nil &&
			wins[2].player != nil && wins[2].player.pl.vp != nil
	})
	if !a.biliAnyWindowPlaying() {
		t.Fatal("biliAnyWindowPlaying() = false while 3 child windows are actively playing")
	}

	// Switching main window away from MyBili keeps independent child windows alive.
	a.switchMode(modeDouyin)
	mainT.Frame()
	if len(a.bili.windows) != 3 {
		t.Fatalf("switching main window to Douyin closed child windows: remaining=%d", len(a.bili.windows))
	}
	for i, w := range wins {
		if w.closed || opened.at(i).closed {
			t.Fatalf("child window %d closed when main window switched mode", i)
		}
	}

	// Closing the app (a.biliClose, called on main window OnClosed) tears down every child window cleanly.
	a.biliClose()
	if a.bili != nil {
		t.Fatal("a.bili was not cleared on biliClose")
	}
	for i, w := range wins {
		if !w.closed || w.player != nil {
			t.Fatalf("child window %d was not closed on app cleanup: closed=%v player=%v", i, w.closed, w.player != nil)
		}
		if !opened.at(i).closed {
			t.Fatalf("stream %d leaked after app cleanup", i)
		}
	}
}

func TestBiliMultiWindowCloseDuringInFlightLoadDiscardsLateStream(t *testing.T) {
	t.Parallel()
	unblock := make(chan struct{})
	svc := &stubBiliService{
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			<-unblock
			return bili.VideoDetail{
				Video: bili.Video{AID: 601, BVID: bvid, CID: 6011, Title: "慢加载视频"},
				Pages: []bili.Page{{Index: 1, CID: 6011, Part: "P1", Duration: time.Minute}},
			}, nil
		},
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			<-unblock
			return bili.Playback{URL: "https://example.invalid/" + bvid, CID: cid, Quality: 64, QualityLabel: "720P", Duration: time.Minute}, nil
		},
		danmakuFn: func(context.Context, int64, time.Duration) ([]bili.Danmaku, error) {
			<-unblock
			return []bili.Danmaku{{ID: 1, At: time.Second, Text: "迟到弹幕"}}, nil
		},
	}

	a, mainT, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	mainT.Frame()

	a.biliOpenVideo(bili.Video{AID: 601, BVID: "BV1race00001", CID: 6011, Title: "慢加载视频"})
	if len(a.bili.windows) != 1 {
		t.Fatalf("expected 1 child window, got %d", len(a.bili.windows))
	}
	w := a.bili.windows[0]

	// Close the child window twice (idempotency check) while network/stream goroutines are in flight.
	w.close()
	w.close()
	close(unblock)

	// Drain all late posted callbacks and verify no stream leaks or crashes.
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case fn := <-a.posted:
			fn()
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	mainT.Frame()

	if len(a.bili.windows) != 0 {
		t.Fatalf("closed window still tracked: %d", len(a.bili.windows))
	}
	for i := 0; i < opened.len(); i++ {
		if !opened.at(i).closed {
			t.Fatalf("late stream %d opened for closed child window was not closed", i)
		}
	}
}

func TestBiliMultiWindowJSONSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"biliWindowMode":"multi"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a := withRoots(&app{volume: 1, pages: []*page{stub("推荐", 1)}})
	a.loadSettings(path)
	if !a.biliMultiWindow() {
		t.Fatal("expected biliWindowMode=multi from JSON file")
	}
	work := mygo.Rectangle{X: -1600, Width: 1600, Height: 900}
	if r := a.biliWindowBounds(work); r.Width != 1180 || r.Height != 720 {
		t.Fatalf("default window: %v", r)
	}
	a.settingsFile = path
	a.settingsSave.biliWindowSize = [2]int{920, 630}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	reopened := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	reopened.loadSettings(path)
	if r := reopened.biliWindowBounds(work); r.Width != 920 || r.Height != 630 || r.X >= 0 {
		t.Fatalf("reopened window on secondary display: %v", r)
	}
	small := mygo.Rectangle{X: 10, Y: 30, Width: 800, Height: 600}
	if got := reopened.biliWindowBounds(small); got != small {
		t.Fatalf("reopened window outside smaller display: %v", got)
	}
	// Unknown / malformed values normalize safely back to default single-window.
	if err := os.WriteFile(path, []byte(`{"biliWindowMode":"bogus"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	b := withRoots(&app{volume: 1, pages: []*page{stub("推荐", 1)}})
	b.loadSettings(path)
	if b.biliMultiWindow() {
		t.Fatal("unknown biliWindowMode should normalize to single-window")
	}
}
