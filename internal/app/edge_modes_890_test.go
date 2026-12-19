package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/hg"
	"github.com/egoist/mygo/ui"
)

// shownAt is where label is drawn in the window, or false when it is not,
// or waits past the window's left edge.
func shownAt(tt *ui.Tester, label string) (ui.Rect, bool) {
	for _, in := range tt.AccessAll() {
		if in.Name == label && in.Bounds.W > 0 && in.Bounds.X >= 0 {
			return in.Bounds, true
		}
	}
	return ui.Rect{}, false
}

func settleEdge(tt *ui.Tester) {
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
}

// edgeOut rests the pointer at the window's left edge, below the top bar.
func edgeOut(tt *ui.Tester) {
	for range 2 {
		tt.Move(4, 400)
		settleEdge(tt)
	}
}

// restOn moves the pointer onto label and lets the dock answer.
func restOn(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r, ok := shownAt(tt, label)
	if !ok {
		t.Fatalf("no %q shown: %q", label, tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	settleEdge(tt)
}

// #890: over a video in 网页全屏 or 全屏, the left edge brings out the mode's
// own dock and, under it, 其他模式, which lists every other mode to switch to:
// both from the one edge, without leaving the video first.
func TestEdgeModesDouyinFullscreenOffersSidebarAndOtherModes(t *testing.T) {
	t.Parallel()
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
			ready(t, a.feed.list[0])
			tt := newTesterSized(a, 1280, 900)
			settleEdge(tt)
			tc.enter(a)
			settleEdge(tt)
			if _, ok := shownAt(tt, "其他模式"); ok {
				t.Fatal("其他模式 shown at rest over the video")
			}

			edgeOut(tt)
			for _, label := range []string{"精选", "推荐", "关注", "其他模式"} {
				if r, ok := shownAt(tt, label); !ok || r.X < dockLeft {
					t.Fatalf("left edge in %s: %q at %+v, %v", tc.name, label, r, ok)
				}
			}
			yt := "切换到 " + a.modeTitle(modeYouTube)
			if _, ok := shownAt(tt, yt); ok {
				t.Fatal("the other modes listed before the pointer came to 其他模式")
			}
			restOn(t, tt, "其他模式")
			if _, ok := shownAt(tt, yt); !ok {
				t.Fatalf("resting on 其他模式 did not list the modes: %q", tt.Texts())
			}
			if err := tt.Click(yt); err != nil {
				t.Fatal(err)
			}
			settleEdge(tt)
			if a.mode != modeYouTube || a.edgeModesOpen {
				t.Fatalf("clicking %s: mode %v, list open %v", yt, a.mode, a.edgeModesOpen)
			}
		})
	}
}

func edgeHGPlaying(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-d", Title: "浮窗短剧"}, []hg.Episode{{ID: "ep-1", Index: 1}}, 0)
	waitUntil(t, a, tt, "episode 1 playing", func() bool { return a.hg.player.pl.vp != nil && !a.hg.player.loading })
	return a, tt
}

// A mode with its own dock (红果) gets it at the left edge in 网页全屏, with
// 其他模式 under it; out of 网页全屏 the edge stays the plain mode switcher,
// and 边缘浮窗 off keeps 其他模式 out while the dock still comes.
func TestEdgeModesHongguoTheaterOffersDockAndOtherModes(t *testing.T) {
	t.Parallel()
	a, tt := edgeHGPlaying(t)

	edgeOut(tt)
	if !a.edge.open {
		t.Fatal("out of 网页全屏 the edge should still bring out the mode switcher")
	}
	if _, ok := shownAt(tt, "其他模式"); ok {
		t.Fatal("其他模式 shown out of 网页全屏")
	}
	tt.Move(600, 400)
	settleEdge(tt)

	a.theater = true
	settleEdge(tt)
	edgeOut(tt)
	for _, label := range []string{"刷剧", "榜单", "追剧", "其他模式"} {
		if r, ok := shownAt(tt, label); !ok || r.X < dockLeft {
			t.Fatalf("left edge in 网页全屏: %q at %+v, %v (texts %q)", label, r, ok, tt.Texts())
		}
	}
	if a.edge.open {
		t.Fatal("the mode switcher came out over 红果's dock")
	}
	restOn(t, tt, "其他模式")
	dy := "切换到 " + a.modeTitle(modeDouyin)
	if err := tt.Click(dy); err != nil {
		t.Fatalf("click %s: %v (texts %q)", dy, err, tt.Texts())
	}
	tt.Frame()
	if a.mode != modeDouyin {
		t.Fatalf("clicking %s: mode %v", dy, a.mode)
	}

	b, btt := edgeHGPlaying(t)
	b.theater, b.dockOff = true, true
	settleEdge(btt)
	edgeOut(btt)
	if _, ok := shownAt(btt, "榜单"); !ok {
		t.Fatalf("边缘浮窗 off hid 红果's dock in 网页全屏: %q", btt.Texts())
	}
	if _, ok := shownAt(btt, "其他模式"); ok || b.edge.open {
		t.Fatal("边缘浮窗 off still offered the other modes")
	}
	if err := btt.Click("榜单"); err != nil {
		t.Fatal(err)
	}
	btt.Frame()
	if b.hg.root != hgRootRank || b.hg.player != nil || b.theater {
		t.Fatalf("clicking 榜单 in 网页全屏: root %v, player %v, theater %v", b.hg.root, b.hg.player != nil, b.theater)
	}
}

// YouTube's dock comes at the left edge in 全屏 too, its entries leaving the
// video for the page chosen.
func TestEdgeModesYouTubeFullscreenOffersDock(t *testing.T) {
	t.Parallel()
	a, tt, _ := ytPlayerHarness(t, filepath.Join(t.TempDir(), "settings.json"), nil, nil)
	ytOpenAndWait(t, a, tt, "first")
	a.setFullScreen(true)
	settleEdge(tt)
	edgeOut(tt)
	for _, label := range []string{"首页", "订阅", "其他模式"} {
		if r, ok := shownAt(tt, label); !ok || r.X < dockLeft {
			t.Fatalf("left edge in 全屏: %q at %+v, %v (texts %q)", label, r, ok, tt.Texts())
		}
	}
	if err := tt.Click("订阅"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.yt.root != ytRootSubs || a.ytPlaying() || a.theater || a.fullScreen() {
		t.Fatalf("clicking 订阅 in 全屏: root %v, playing %v, theater %v, full screen %v", a.yt.root, a.ytPlaying(), a.theater, a.fullScreen())
	}
}
