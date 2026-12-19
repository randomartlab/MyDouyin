package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/hg"
)

// sideHongguo is a three-episode drama in two definitions playing in the
// side pane beside 抖音, as 分屏 leaves it.
type sideHongguo struct {
	a   *app
	tt  *ui.Tester
	svc *playerStubHGService

	mu     *sync.Mutex
	opened *[]openedStreamRecord
}

func newSideHongguo(t *testing.T, dmOff bool) *sideHongguo {
	t.Helper()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 2 * time.Minute, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{
					{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + "-720.mp4", Height: 720},
					{Definition: "1080p", Codec: "h264", URL: "https://cdn.example/" + epID + "-1080.mp4", Height: 1080},
				},
			}, nil
		},
		danmakuFn: func(context.Context, string, string, int64, string) (hg.DanmakuPage, error) {
			return hg.DanmakuPage{Items: []hg.Danmaku{
				{ID: "d1", At: 2 * time.Second, Text: "副栏弹幕飞过来了哈哈哈"},
				{ID: "d2", At: 2500 * time.Millisecond, Text: "WWWWWWWWWWWWWWWW"},
			}}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 2*time.Minute)
	a.dmOff = dmOff
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-bar", Title: "副栏短剧", EpisodeCount: 3}, []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: 2 * time.Minute},
		{ID: "ep-2", Index: 2, Duration: 2 * time.Minute},
		{ID: "ep-3", Index: 3, Duration: 2 * time.Minute},
	}, 0)
	waitUntil(t, a, tt, "episode 1 playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	a.splitOpen()
	tt.Frame()
	if !a.split.on || a.split.side != modeHongguo || a.mode != modeDouyin {
		t.Fatalf("分屏: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	return &sideHongguo{a: a, tt: tt, svc: svc, mu: mu, opened: opened}
}

// stream is the player of the last stream opened.
func (s *sideHongguo) stream() *fakeHGVideoPlayer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return (*s.opened)[len(*s.opened)-1].player
}

func (s *sideHongguo) click(t *testing.T, label string) {
	t.Helper()
	if err := s.tt.Click(label); err != nil {
		t.Fatalf("%s: %v; texts %q", label, err, s.tt.Texts())
	}
	s.tt.Frame()
}

// The side's speed and sound are its own: 2x and a lower volume beside 抖音
// leave 抖音's speed and the window's volume as they were, and swapping the
// panes takes the side's volume to the main pane with the drama.
func TestSideBarSpeedAndVolumeAreTheSidesOwn(t *testing.T) {
	t.Parallel()
	s := newSideHongguo(t, false)
	a, tt := s.a, s.tt
	ep := s.stream()

	s.click(t, "副栏倍速：倍速")
	s.click(t, "2x")
	if a.speedOf(modeHongguo) != 2 || a.speedOf(modeDouyin) != 1 || ep.speed != 2 {
		t.Fatalf("副栏 2x: 红果 %v (player %v), 抖音 %v", a.speedOf(modeHongguo), ep.speed, a.speedOf(modeDouyin))
	}
	if !tt.HasText("2x") || a.split.menu != sideMenuNone {
		t.Fatalf("after 2x the chip says %q, menu %v", tt.Texts(), a.split.menu)
	}

	// Hovering the speaker opens its slider; pressing low on it turns the
	// side down, the window's volume untouched.
	vol, ok := tt.Find("副栏静音")
	if !ok {
		t.Fatalf("no side volume: %q", tt.Texts())
	}
	tt.Move(vol.X+vol.W/2, vol.Y+vol.H/2)
	tt.Frame()
	tt.Frame()
	slider, ok := tt.Find("副栏音量大小")
	if !ok || a.split.menu != sideMenuVolume {
		t.Fatalf("hovering the side's speaker opened no slider (menu %v)", a.split.menu)
	}
	const knob = 14
	x, y := slider.X+slider.W/2, slider.Y+knob/2+(slider.H-knob)*0.7 // 0.3 of the way up
	tt.Move(x, y)
	tt.Press(x, y)
	tt.Release(x, y)
	tt.Frame()
	if got := a.sideVolume(); got < 0.25 || got > 0.35 {
		t.Fatalf("side volume %v, want about 0.3", got)
	}
	if a.volume != 0.8 || a.muted {
		t.Fatalf("the side's slider moved the window's volume: %v, muted %v", a.volume, a.muted)
	}
	if g, m := a.sound(modeHongguo); g != a.sideVolume() || m || ep.volume != g {
		t.Fatalf("side sound %v muted %v, player at %v", g, m, ep.volume)
	}

	// A click on the speaker mutes the side alone.
	s.click(t, "副栏静音")
	if !a.split.sideMuted || !ep.muted || a.muted {
		t.Fatalf("副栏静音: side %v (player %v), main %v", a.split.sideMuted, ep.muted, a.muted)
	}
	s.click(t, "副栏取消静音")
	if a.split.sideMuted || ep.muted {
		t.Fatalf("副栏取消静音: side %v, player %v", a.split.sideMuted, ep.muted)
	}

	side := a.sideVolume()
	s.click(t, "交换主副栏")
	if a.mode != modeHongguo || a.volume != side || ep.volume != side {
		t.Fatalf("swapped: main %v at %v, player at %v, want %v", a.mode, a.volume, ep.volume, side)
	}
}

// 选集 goes straight to episode 3, and the definition menu plays 1080p.
func TestSideBarEpisodesAndQuality(t *testing.T) {
	t.Parallel()
	s := newSideHongguo(t, false)
	a, tt := s.a, s.tt

	s.click(t, "副栏选集")
	if a.split.menu != sideMenuEpisodes || !tt.HasText("第3集") {
		t.Fatalf("选集 shows %q (menu %v)", tt.Texts(), a.split.menu)
	}
	tt.Advance(300 * time.Millisecond) // the menu's rise
	tt.Frame()
	shot(t, tt, "side-bar-episodes.png")
	s.click(t, "第3集")
	waitUntil(t, a, tt, "episode 3 playing beside", func() bool {
		hp := a.hg.player
		return hp.epIdx == 2 && hp.pl.vp != nil && !hp.loading
	})
	if a.mode != modeDouyin || a.split.menu != sideMenuNone || !tt.HasText("副栏短剧 · 第3集") {
		t.Fatalf("第3集: main %v, menu %v, texts %q", a.mode, a.split.menu, tt.Texts())
	}

	s.click(t, "副栏清晰度：智能")
	s.click(t, "1080p")
	waitUntil(t, a, tt, "1080p playing", func() bool {
		return a.hg.player.pl.vp != nil && strings.HasSuffix(s.stream().url, "-1080.mp4")
	})
	if a.hg.player.quality != "1080p" {
		t.Fatalf("quality %q after choosing 1080p", a.hg.player.quality)
	}
	tt.Frame()
	if _, ok := tt.Find("副栏清晰度：1080p"); !ok {
		t.Fatalf("the chip does not say 1080p: %q", tt.Texts())
	}
}

// 去黑边 fills the side's stage and back; 弹 turns the bullet comments on,
// loading them, and they fly over the side's picture; Escape closes an open
// menu before it leaves 副栏全屏.
func TestSideBarFitDanmakuAndEscape(t *testing.T) {
	t.Parallel()
	s := newSideHongguo(t, true)
	a, tt := s.a, s.tt
	ep := s.stream()

	s.click(t, "副栏去黑边")
	if !a.split.sideCover {
		t.Fatal("副栏去黑边 left the picture whole")
	}
	s.click(t, "副栏恢复原比例")
	if a.split.sideCover {
		t.Fatal("副栏恢复原比例 left the picture cut")
	}

	// Paused, the comments stand where the clock puts them.
	ep.setPos(3 * time.Second)
	s.click(t, "副栏暂停")
	stage, ok := tt.Find("副栏画面")
	if !ok {
		t.Fatal("no side stage")
	}
	bright := func() int {
		img := tt.Image()
		n := 0
		for y := int(stage.Y); y < int(stage.Y+stage.H/3); y++ {
			for x := int(stage.X); x < int(stage.X+stage.W); x++ {
				if p := img.RGBAAt(x, y); p.R > 200 && p.G > 200 && p.B > 200 {
					n++
				}
			}
		}
		return n
	}
	off := bright()
	s.svc.pmu.Lock()
	calls := s.svc.danmakuCalls
	s.svc.pmu.Unlock()
	if calls != 0 {
		t.Fatalf("danmaku loaded %d times while off", calls)
	}
	s.click(t, "副栏开启弹幕")
	if a.dmHidden(modeHongguo) {
		t.Fatal("副栏开启弹幕 left them off")
	}
	waitUntil(t, a, tt, "the side's danmaku loaded", func() bool { return len(a.hg.player.danmaku) == 2 })
	tt.Frame()
	if on := bright(); on < off+50 {
		t.Fatalf("no comments over the side's picture: %d bright pixels, %d before", on, off)
	}
	shot(t, tt, "side-bar-danmaku.png")

	// Escape: the menu first, then 副栏全屏, 分屏 staying on.
	a.split.zoomed = true
	tt.Frame()
	s.click(t, "副栏倍速：倍速")
	if a.split.menu != sideMenuSpeed {
		t.Fatalf("倍速 opened menu %v", a.split.menu)
	}
	a.escape()
	tt.Frame()
	if a.split.menu != sideMenuNone || !a.split.zoomed || !a.split.on {
		t.Fatalf("Escape: menu %v, zoomed %v, on %v", a.split.menu, a.split.zoomed, a.split.on)
	}
	a.escape()
	if a.split.zoomed || !a.split.on {
		t.Fatalf("second Escape: zoomed %v, on %v", a.split.zoomed, a.split.on)
	}

	// A menu belongs to what the side plays: closing 分屏 closes it.
	tt.Frame()
	s.click(t, "副栏选集")
	a.splitClose()
	if a.split.menu != sideMenuNone {
		t.Fatalf("关闭分屏 left menu %v open", a.split.menu)
	}
}

// The seek bar's clock follows a drag, which seeks where it is let go.
func TestSideSeekBarPreviewsTheDrag(t *testing.T) {
	t.Parallel()
	s := newSideHongguo(t, false)
	tt := s.tt
	ep := s.stream()
	bar, ok := tt.Find("副栏进度")
	if !ok {
		t.Fatalf("no side seek bar: %q", tt.Texts())
	}
	y := bar.Y + bar.H/2
	tt.Move(bar.X+bar.W/2, y)
	tt.Press(bar.X+bar.W/2, y)
	tt.Move(bar.X+bar.W/4, y)
	tt.Frame()
	if !tt.HasText("00:30 / 02:00") || !tt.HasText("00:30") {
		t.Fatalf("dragging to a quarter shows %q", tt.Texts())
	}
	tt.Release(bar.X+bar.W/4, y)
	tt.Frame()
	if n := len(ep.seeks); n == 0 || ep.seeks[n-1] != 30*time.Second {
		t.Fatalf("let go at a quarter: seeks %v", ep.seeks)
	}
}

// At its narrowest, 280, the side pane's bar keeps play, the time and the
// sound, and whatever else it shows fits beside them, none over another or
// past the pane; at half the window every control shows. Both themes.
func TestSideBarFitsTheSidePane(t *testing.T) {
	t.Parallel()
	s := newSideHongguo(t, false)
	a, tt := s.a, s.tt
	const winW = 1100
	controls := []string{"副栏暂停", "副栏上一集", "副栏下一集", "00:00 / 02:00", "副栏关闭弹幕", "副栏选集", "副栏清晰度：智能", "副栏倍速：倍速", "副栏去黑边", "副栏静音"}
	check := func(name string, sideW float32, must ...string) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		var found []string
		rects := map[string]ui.Rect{}
		for _, l := range controls {
			if r, ok := tt.Find(l); ok && r.W > 0 {
				found = append(found, l)
				rects[l] = r
			}
		}
		for _, l := range must {
			if _, ok := rects[l]; !ok {
				t.Errorf("%s: no %s; found %q", name, l, found)
			}
		}
		play := rects["副栏暂停"]
		for i, l := range found {
			r := rects[l]
			if r.X < winW-sideW-0.5 || r.X+r.W > winW+0.5 {
				t.Errorf("%s: %s at %+v past the side pane [%v, %v]", name, l, r, winW-sideW, winW)
			}
			if mid := r.Y + r.H/2; mid < play.Y || mid > play.Y+play.H {
				t.Errorf("%s: %s at %+v off the bar's row %+v", name, l, r, play)
			}
			for _, m := range found[i+1:] {
				q := rects[m]
				if r.X < q.X+q.W-0.5 && q.X < r.X+r.W-0.5 {
					t.Errorf("%s: %s %+v overlaps %s %+v", name, l, r, m, q)
				}
			}
		}
	}

	for _, dark := range []bool{false, true} {
		if a.orbitIsDark() != dark {
			a.toggleOrbitTheme()
		}
		theme := onOff(dark, "dark", "light")
		a.split.percent = 50
		check("half, "+theme, winW/2, controls...)
		s.click(t, "副栏倍速：倍速")
		tt.Advance(300 * time.Millisecond) // the menu's rise
		tt.Frame()
		shot(t, tt, fmt.Sprintf("side-bar-half-%s.png", theme))
		a.escape()
		tt.Move(400, 300) // over the main pane

		a.split.percent = float32(100*(winW-280)) / winW
		check("280, "+theme, 280, "副栏暂停", "00:00 / 02:00", "副栏静音")
		for range 2 { // the menu's fall
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
		}
		shot(t, tt, fmt.Sprintf("side-bar-280-%s.png", theme))
	}
}

// 分屏's two panes paint their bullet comments in one frame: the second
// layer is not a repaint of the first, so their canvases bake once.
func TestDanmakuLayersShareAFrame(t *testing.T) {
	t.Parallel()
	a := &app{}
	s := &slot{danmaku: []dy.Danmaku{{At: 50 * time.Millisecond, Text: "两边都飞的弹幕"}, {At: 90 * time.Millisecond, Text: "WWWW 1234"}}}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			for _, key := range []string{"main-dm", "split-side-dm"} {
				ui.Box(c).Grow(1).Children(func() {
					a.danmakuLayer(c, key, false, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
						return flyDanmakuArea(a, &dmField{}, s.danmaku, sameDanmaku, 2*time.Second, w, h, pt)
					})
				})
			}
		})
	}, 900, 200)
	tt.Frame()
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	if a.dmSprites.framePass != 0 {
		t.Fatalf("two panes' layers in one frame counted as %d repaints", a.dmSprites.framePass)
	}
}
