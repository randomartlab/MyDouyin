package app

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// #331: 播放时隐藏侧栏 puts the dock past the window's left edge while a video
// plays, and the video takes its room; the pointer at that edge brings the
// dock back over the page, rather than the mode dock (#197), and leaving it
// puts it away again.
func TestDockAwayWhilePlaying(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 2)}, settingsFile: t.TempDir() + "/settings.json"})
	tt := newTester(a)
	settle := func() {
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
	}
	// The dock's 下载列表 as shown: empty while past the window's edge.
	dockButton := func() ui.Rect {
		t.Helper()
		return railButton(t, tt, "下载列表")
	}
	settle()
	caption, _ := tt.Find("@作者")
	if r := dockButton(); r.W == 0 || r.X < dockLeft {
		t.Fatalf("off: the dock at %+v", r)
	}

	for _, label := range []string{"设置", "外观与窗口", "仅播放"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	a.settingsOpen = false
	settle()
	shot(t, tt, "dock-away.png")
	moved, _ := tt.Find("@作者")
	if r := dockButton(); r.W > 0 {
		t.Fatalf("on: the dock still at %+v while the video plays", r)
	}
	if got := caption.X - moved.X; got != contentLeft-dockAwayLeft {
		t.Fatalf("on: the video moved %v px left, want the dock's %v", got, contentLeft-dockAwayLeft)
	}

	tt.Move(4, 400)
	settle()
	tt.Move(4, 400)
	settle()
	shot(t, tt, "dock-peek.png")
	if r := dockButton(); r.W == 0 || r.X < dockLeft {
		t.Fatalf("pointer at the left edge: the dock at %+v", r)
	}
	if a.edge.open {
		t.Fatal("pointer at the left edge: the mode dock came out over the page's dock")
	}
	tt.Move(600, 400)
	settle()
	if r := dockButton(); r.W > 0 {
		t.Fatalf("pointer gone: the dock still at %+v", r)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.dockAwayMode != dockAwayPlaying || !next.current().DockAway {
		t.Fatal("仅播放 not read back")
	}
}

func TestDockAwayBrowse(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/settings.json"
	if err := os.WriteFile(file, []byte(`{"dockAway":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p := stub("搜索结果", 6)
	p.grid = true
	a := withRoots(&app{pages: []*page{p}})
	a.loadSettings(file)
	tt := newTesterSized(a, 1280, 900)
	settle := func() {
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
	}
	settle()
	if a.dockAwayMode != dockAwayPlaying || a.pageLeft() != contentLeft || railButton(t, tt, "下载列表").W == 0 {
		t.Fatal("legacy dockAway should keep the sidebar visible on grids")
	}
	a.openSettings(settingsLook)
	settle()
	if err := tt.Click("始终"); err != nil {
		t.Fatal(err)
	}
	a.settingsOpen = false
	tt.Move(600, 400)
	settle()
	if a.pageLeft() != dockAwayLeft || railButton(t, tt, "下载列表").W > 0 {
		t.Fatal("始终 left the dock or its space on the grid")
	}
	tt.Move(4, 400)
	settle()
	if railButton(t, tt, "下载列表").W == 0 || a.edge.open || a.pageLeft() != dockAwayLeft {
		t.Fatal("hover should show only the page dock over the grid")
	}
	tt.Move(600, 400)
	settle()
	if railButton(t, tt, "下载列表").W > 0 {
		t.Fatal("the dock did not retract after leaving the edge")
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if next.dockAwayMode != dockAwayAlways || !next.current().DockAway {
		t.Fatal("始终 not read back")
	}
	for _, mode := range []appMode{modeBili, modeFanqie, modeXimalaya, modeYouTube, modeHongguo, modeTVBox, modeRenren, modeTikTok, modePlugin} {
		next.mode = mode
		if next.pageLeft() != dockAwayLeft || next.leftEdge(false) != leftEdgePageDock {
			t.Errorf("%v browse page did not give its dock the left edge", mode)
		}
	}
	next.mode = modeLive
	if next.pageDockAtEdge() || next.dockAway() {
		t.Fatal("Live has no page dock")
	}
	next.mode = modeFanqie
	next.fq = &fqApp{stack: []*fqPage{{kind: fqPageReader}}}
	if next.pageDockAtEdge() || next.dockAway() {
		t.Fatal("Fanqie reader has no page dock")
	}
	next.fq = nil
	next.split.on, next.split.side = true, modeFanqie
	if next.pageDockAtEdge() || next.dockAway() {
		t.Fatal("Fanqie side pane has no page dock")
	}
	next.mode, next.split.zoomed = modeDouyin, true
	if next.pageDockAtEdge() {
		t.Fatal("zoomed side pane must not reveal the main dock")
	}

	p.playing = true
	if !a.pageDockAtEdge() || a.pageLeft() != dockAwayLeft {
		t.Fatal("始终 must also hide the dock during playback")
	}
	a.openSettings(settingsLook)
	settle()
	row, ok := tt.Find("自动隐藏侧栏选择")
	if !ok {
		t.Fatal("missing sidebar setting")
	}
	tt.ClickAt(row.X+row.W/6, row.Y+row.H/2)
	tt.Frame()
	flushTestSettings(t, a)
	off := &app{}
	off.loadSettings(file)
	if off.dockAwayMode != dockAwayOff || off.current().DockAway || a.pageLeft() != contentLeft {
		t.Fatal("关闭 did not clear both auto-hide settings")
	}
}

// #548: in Douyin (and shared TikTok) theater/fullscreen playback, hovering
// the left edge below topBarHeight slides out the mode's own sidebar rather
// than edgeDock, keeps the top-left clear, switches pages cleanly (exiting
// theater/fullscreen for non-playing targets), and leaves non-fullscreen unchanged.
func TestDouyinFullscreenLeftEdgeShowsDouyinSidebar(t *testing.T) {
	t.Parallel()

	settle := func(tt *ui.Tester) {
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
	}

	for _, tc := range []struct {
		name  string
		enter func(*app)
	}{
		{"theater", func(a *app) { a.theater = true }},
		{"fullscreen", func(a *app) { a.setFullScreen(true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := fullDouyinDockApp(t, true)
			a.c = nil
			a.follow.grid = true
			a.friends.grid = true
			a.live.grid = true
			a.drama.grid = true
			a.lv.page.grid = true
			ready(t, a.feed.list[0])
			tt := newTesterSized(a, 1280, 900)
			settle(tt)

			tc.enter(a)
			settle(tt)

			if r := railButton(t, tt, "精选"); r.W > 0 {
				t.Fatalf("at rest in %s: Douyin sidebar still visible at %+v", tc.name, r)
			}

			// Top-left corner (above topBarHeight) must not open either sidebar or edgeDock (#549 clearance).
			tt.Move(4, 20)
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			if r := railButton(t, tt, "精选"); r.W > 0 {
				t.Fatalf("top-left hover opened Douyin sidebar at %+v", r)
			}
			if a.edge.open {
				t.Fatal("top-left hover opened mode edgeDock in Douyin fullscreen")
			}

			// Left edge below topBarHeight slides out Douyin's sidebar and suppresses edgeDock.
			tt.Move(4, 400)
			settle(tt)
			tt.Move(4, 400)
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			for _, label := range []string{"引力场", "精选", "推荐", "关注", "朋友", "直播", "短剧", "我的喜欢", "我的收藏", "本地"} {
				r := railButton(t, tt, label)
				if r.W == 0 || r.X < dockLeft {
					t.Fatalf("left-edge hover in %s: Douyin sidebar item %q at %+v", tc.name, label, r)
				}
			}
			if a.edge.open {
				t.Fatal("left-edge hover in Douyin fullscreen opened cross-mode edgeDock")
			}
			if _, found := tt.Find("切换到 MyHongguo"); found {
				t.Fatal("mode switcher tile appeared in Douyin fullscreen left edge")
			}

			// Moving away retracts Douyin's sidebar back past the left edge.
			tt.Move(600, 400)
			settle(tt)
			if r := railButton(t, tt, "精选"); r.W > 0 {
				t.Fatalf("after leaving edge in %s: Douyin sidebar stayed at %+v", tc.name, r)
			}

			// Disabling cross-mode edgeDock (dockOff) must not disable Douyin's fullscreen sidebar.
			a.dockOff = true
			tt.Move(4, 400)
			settle(tt)
			tt.Move(4, 400)
			settle(tt)
			if r := railButton(t, tt, "精选"); r.W == 0 || r.X < dockLeft {
				t.Fatalf("dockOff=true in %s hid Douyin sidebar: %+v", tc.name, r)
			}
			if a.edge.open {
				t.Fatal("dockOff=true opened edgeDock")
			}
		})
	}

	t.Run("clicking sidebar items switches pages and exits fullscreen cleanly", func(t *testing.T) {
		t.Parallel()
		a := fullDouyinDockApp(t, true)
		a.c = nil
		a.follow.grid = true
		a.friends.grid = true
		a.live.grid = true
		a.drama.grid = true
		a.lv.page.grid = true
		ready(t, a.feed.list[0])
		ready(t, a.picks.list[0])
		tt := newTesterSized(a, 1280, 900)
		settle(tt)

		openEdgeDock := func() {
			t.Helper()
			tt.Move(4, 400)
			settle(tt)
			tt.Move(4, 400)
			settle(tt)
		}

		// Non-playing targets exit theater/fullscreen and switch to the chosen page.
		for _, target := range []struct {
			label string
			want  *page
		}{
			{"精选", a.picks},
			{"引力场", a.home},
			{"关注", a.follow},
			{"朋友", a.friends},
			{"直播", a.live},
			{"短剧", a.drama},
			{"我的喜欢", a.mine["喜欢"]},
			{"我的收藏", a.mine["收藏"]},
			{"本地", a.lv.page},
		} {
			a.root(a.feed)
			a.setFullScreen(true)
			tt.Move(600, 400)
			settle(tt)
			openEdgeDock()
			if err := tt.Click(target.label); err != nil {
				t.Fatalf("click %s in fullscreen sidebar: %v", target.label, err)
			}
			settle(tt)
			if a.cur() != target.want {
				t.Fatalf("click %s: cur=%q, want %q", target.label, a.cur().title, target.want.title)
			}
			if a.theater || a.fullScreen() {
				t.Fatalf("click %s: still theater=%v fullScreen=%v", target.label, a.theater, a.fullScreen())
			}
		}

		// Playing target (推荐) from a playing 精选 video keeps fullscreen playback active.
		a.root(a.picks)
		a.play(a.picks, 0)
		a.setFullScreen(true)
		tt.Move(600, 400)
		settle(tt)
		openEdgeDock()
		if err := tt.Click("推荐"); err != nil {
			t.Fatalf("click 推荐 in fullscreen sidebar: %v", err)
		}
		settle(tt)
		if a.cur() != a.feed || !a.theater || !a.fullScreen() {
			t.Fatalf("click 推荐 from fullscreen 精选 video: cur=%q theater=%v fs=%v", a.cur().title, a.theater, a.fullScreen())
		}

		// Clicking 精选 while watching a 精选 video in fullscreen returns to covers and exits fullscreen.
		a.root(a.picks)
		a.play(a.picks, 0)
		a.setFullScreen(true)
		tt.Move(600, 400)
		settle(tt)
		openEdgeDock()
		if err := tt.Click("精选"); err != nil {
			t.Fatalf("click 精选 while watching 精选 video: %v", err)
		}
		settle(tt)
		if a.cur() != a.picks || a.picks.playing || a.theater || a.fullScreen() {
			t.Fatalf("click 精选 while watching 精选: cur=%q playing=%v theater=%v fs=%v", a.cur().title, a.picks.playing, a.theater, a.fullScreen())
		}

		// Non-fullscreen playing Douyin keeps existing mode edgeDock behavior unchanged.
		a.root(a.feed)
		tt.Move(600, 400)
		settle(tt)
		if r := railButton(t, tt, "精选"); r.W == 0 {
			t.Fatalf("non-fullscreen: Douyin sidebar should be visible, got %+v", r)
		}
		tt.Move(2, 380)
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		if !a.edge.open {
			t.Fatal("non-fullscreen playing Douyin no longer opens edgeDock")
		}
	})

	t.Run("tiktok fullscreen slides out tiktok sidebar and exits on non-playing root", func(t *testing.T) {
		t.Parallel()
		a := fullDouyinDockApp(t, true)
		a.c = nil
		a.mode = modeTikTok
		a.ttFeed = stub("For You", 1)
		a.ttFollow = &page{title: "关注", grid: true, done: true}
		a.ttLive = &page{title: "直播", grid: true, done: true}
		a.pages = []*page{a.ttFeed}
		ready(t, a.ttFeed.list[0])

		tt := newTesterSized(a, 1280, 900)
		a.setFullScreen(true)
		settle(tt)

		tt.Move(4, 400)
		settle(tt)
		tt.Move(4, 400)
		tt.Frame()
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		if r := railButton(t, tt, "For You"); r.W == 0 || r.X < dockLeft {
			t.Fatalf("TikTok fullscreen left edge did not slide out TikTok sidebar: %+v", r)
		}
		if a.edge.open {
			t.Fatal("TikTok fullscreen left edge opened cross-mode edgeDock")
		}
		if err := tt.Click("关注"); err != nil {
			t.Fatalf("click TikTok 关注: %v", err)
		}
		settle(tt)
		if a.cur() != a.ttFollow || a.theater || a.fullScreen() {
			t.Fatalf("after clicking TikTok 关注: cur=%q theater=%v fs=%v", a.cur().title, a.theater, a.fullScreen())
		}
	})
}
