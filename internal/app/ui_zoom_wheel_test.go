package app

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/hg"
	livepkg "douyin/internal/live"

	"github.com/egoist/mygo/ui"
)

// wheelFeedApp is 推荐 playing, three videos long, in a window 1280×820.
func wheelFeedApp(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	p := stub("推荐", 3)
	for _, s := range p.list {
		s.v.Duration = time.Minute
		ready(t, s)
	}
	a := withRoots(&app{pages: []*page{p}, paused: true})
	tt := newTester(a)
	tt.SetSize(1280, 820)
	tt.Frame()
	tt.Frame()
	return a, tt
}

func zoomIs(got, want float32) bool { return math.Abs(float64(got-want)) < 0.001 }

// #965: turned off, Ctrl + wheel does what it did before: over 推荐's
// picture it zooms the picture (#484), not the window.
func TestWheelZoomOffLeavesTheWheelAlone(t *testing.T) {
	t.Parallel()
	a, tt := wheelFeedApp(t)
	tt.HoldModifiers(ui.Ctrl)
	tt.Wheel(640, 410, 0, -120)
	tt.Frame()
	if !zoomIs(a.zoomScale(), 1) || a.effectiveVideoZoom() < 1.09 {
		t.Fatalf("off: window zoom %v, picture zoom %v; want 1 and ~1.1", a.zoomScale(), a.effectiveVideoZoom())
	}
}

// #965: turned on, Ctrl (or ⌘) + wheel steps the window's zoom by the step
// chosen, within its range, over the picture as anywhere, showing the zoom
// in the corner for a moment; the plain wheel still steps 推荐, and
// Ctrl/⌘ + 0 puts the zoom back to 100%.
func TestWheelZoomStepsTheInterface(t *testing.T) {
	t.Parallel()
	a, tt := wheelFeedApp(t)
	a.wheelZoom = true
	p := a.cur()

	tt.Wheel(640, 410, 0, 120)
	tt.Frame()
	if p.idx != 1 || !zoomIs(a.zoomScale(), 1) {
		t.Fatalf("plain wheel: idx %d, zoom %v; want the next video at 100%%", p.idx, a.zoomScale())
	}

	tt.HoldModifiers(ui.Ctrl)
	tt.Wheel(640, 410, 0, -120)
	tt.Frame()
	if !zoomIs(a.zoomScale(), 1.1) || p.idx != 1 || a.effectiveVideoZoom() > 1.001 {
		t.Fatalf("Ctrl+wheel up: zoom %v, idx %d, picture zoom %v; want 110%%, the same video, the picture as it was", a.zoomScale(), p.idx, a.effectiveVideoZoom())
	}
	if !tt.HasText("110%") {
		t.Fatalf("no 110%% in the corner: %q", tt.Texts())
	}
	tt.HoldModifiers(ui.Cmd) // ⌘ on macOS, Ctrl elsewhere
	tt.Wheel(640, 410, 0, -120)
	tt.Frame()
	if !zoomIs(a.zoomScale(), 1.2) {
		t.Fatalf("Cmd+wheel up: zoom %v, want 120%%", a.zoomScale())
	}
	tt.Advance(wheelZoomBadgeTime + 100*time.Millisecond)
	tt.Frame()
	if tt.HasText("120%") {
		t.Fatal("the corner still shows the zoom after its moment")
	}

	a.wheelZoomStep = 5
	tt.HoldModifiers(ui.Ctrl)
	tt.Wheel(640, 410, 0, 120)
	tt.Frame()
	if !zoomIs(a.zoomScale(), 1.15) {
		t.Fatalf("5%% step down: zoom %v, want 115%%", a.zoomScale())
	}

	a.wheelZoomMax = 125
	for range 4 {
		tt.Wheel(640, 410, 0, -120)
		tt.Frame()
	}
	if !zoomIs(a.zoomScale(), 1.25) {
		t.Fatalf("past the 125%% bound: zoom %v", a.zoomScale())
	}
	a.wheelZoomMin = 90
	for range 10 {
		tt.Wheel(640, 410, 0, 120)
		tt.Frame()
	}
	if !zoomIs(a.zoomScale(), 0.9) {
		t.Fatalf("past the 90%% bound: zoom %v", a.zoomScale())
	}

	tt.HoldModifiers(0)
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if !zoomIs(a.zoomScale(), 1) || !tt.HasText("100%") {
		t.Fatalf("Ctrl/Cmd+0: zoom %v, texts %q; want 100%% shown", a.zoomScale(), tt.Texts())
	}
}

// #965: over a grid of covers Ctrl + wheel zooms rather than scrolls it.
func TestWheelZoomOverAGridDoesNotScroll(t *testing.T) {
	t.Parallel()
	a := picksApp(24)
	a.wheelZoom = true
	tt := newTesterSized(a, 1100, 760)
	tt.Frame()
	before, ok := tt.Find("精选视频0")
	if !ok {
		t.Fatalf("no first card: %q", tt.Texts())
	}
	tt.HoldModifiers(ui.Ctrl)
	tt.Wheel(before.X+before.W/2, before.Y+before.H/2, 0, 120)
	tt.Advance(time.Second)
	tt.Frame()
	after, ok := tt.Find("精选视频0")
	if !zoomIs(a.zoomScale(), 0.9) || !ok || math.Abs(float64(after.Y-before.Y*0.9)) > 8 {
		t.Fatalf("Ctrl+wheel down over the grid: zoom %v, first card at %v (was %v)", a.zoomScale(), after.Y, before.Y)
	}
}

// #965: the switch, step and range are in 设置 → 外观与窗口, off at first,
// and kept with a zoom between 界面缩放's steps across a restart.
func TestWheelZoomSettingsPersist(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if a.wheelZoom {
		t.Fatal("Ctrl + wheel zoom is on by default")
	}
	tt := newTester(a)
	a.openSettings(settingsLook)
	tt.Frame()
	tvClickScrolled(t, a, tt, "Ctrl + 鼠标滚轮缩放界面开关")
	tt.Frame()
	tvClickScrolled(t, a, tt, "5%")
	tt.Frame()
	if !a.wheelZoom || a.wheelZoomStepPct() != 5 {
		t.Fatalf("after settings: on %v, step %d", a.wheelZoom, a.wheelZoomStepPct())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.HoldModifiers(ui.Ctrl)
	tt.Wheel(550, 400, 0, -120)
	tt.Frame()
	if !zoomIs(a.zoomScale(), 1.05) {
		t.Fatalf("a 5%% step: zoom %v", a.zoomScale())
	}
	flushTestSettings(t, a)

	next := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	next.loadSettings(file)
	if !next.wheelZoom || next.wheelZoomStepPct() != 5 || !zoomIs(next.zoomScale(), 1.05) {
		t.Fatalf("reloaded: on %v, step %d, zoom %v", next.wheelZoom, next.wheelZoomStepPct(), next.zoomScale())
	}
	flushTestSettings(t, next)
}

// #965: over 红果's picture Ctrl + wheel zooms the window instead of going
// to another episode, and over 聚合直播's room instead of zooming the room's
// picture (#933).
func TestWheelZoomOverPlayers(t *testing.T) {
	t.Parallel()
	t.Run("hongguo", func(t *testing.T) {
		t.Parallel()
		svc := &playerStubHGService{
			resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
				return hg.Playback{
					EpisodeID: epID,
					Duration:  time.Minute,
					ExpiresAt: time.Now().Add(10 * time.Minute),
					Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
				}, nil
			},
		}
		a, tt, _, _ := newHGPlayerTestEnv(t, svc, time.Minute)
		a.wheelZoom = true
		a.switchMode(modeHongguo)
		tt.Frame()
		eps := []hg.Episode{{ID: "ep-1", Index: 1, Duration: time.Minute}, {ID: "ep-2", Index: 2, Duration: time.Minute}}
		a.hgOpenPlayer(hg.Series{ID: "ser-965", Title: "缩放剧", EpisodeCount: len(eps)}, eps, 0)
		waitUntil(t, a, tt, "ep-1 ready", func() bool {
			return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
		})
		full, ok := tt.Find("全屏")
		if !ok {
			t.Fatalf("no 全屏 button: %q", tt.Texts())
		}
		tt.HoldModifiers(ui.Ctrl)
		tt.Wheel(full.X-200, full.Y-150, 0, 120)
		tt.Frame()
		if !zoomIs(a.zoomScale(), 0.9) || a.hg.player.epIdx != 0 {
			t.Fatalf("Ctrl+wheel down on the picture: zoom %v, episode %d", a.zoomScale(), a.hg.player.epIdx)
		}
	})
	t.Run("live", func(t *testing.T) {
		env := newMyLiveTestEnv(t)
		env.a.wheelZoom = true
		env.a.switchMode(modeLive)
		env.a.liveSetLayout(liveLayout1x1)
		env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "660965", "", "缩放直播", "虎牙主播", "")
		env.settle()
		env.tt.HoldModifiers(ui.Ctrl)
		env.tt.Wheel(640, 360, 0, -120)
		env.tt.Frame()
		cell := env.a.ensureLive().cells[0]
		if !zoomIs(env.a.zoomScale(), 1.1) || cell.zoom.zoomed() {
			t.Fatalf("Ctrl+wheel up on the room: window zoom %v, room zoomed %v", env.a.zoomScale(), cell.zoom.zoomed())
		}
	})
}
