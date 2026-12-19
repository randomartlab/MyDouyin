package app

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// #902: 清屏 hides the caption, the rail and, by default, the bullet
// comments. The bar's 弹幕 and B turn the comments on and off inside 清屏
// without bringing the caption or rail back, and the choice is remembered.
func TestClearScreenDanmakuToggle(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	newPage := func() *page {
		p := stub("推荐", 1)
		s := p.list[0]
		s.v = dy.Video{ID: "v", Author: "作者", Desc: "清屏弹幕测试", Duration: time.Minute}
		s.resume = 5 * time.Second
		s.danmaku = []dy.Danmaku{{At: 0, Text: "清屏里也想看的弹幕"}}
		return p
	}
	p := newPage()
	ready(t, p.list[0])
	a := withRoots(&app{pages: []*page{p}})
	a.loadSettings(file)
	tt := newTester(a)
	a.now = tt.Now
	tt.Frame()

	// painted reports whether comments fly: whether the top half of the
	// window differs from the same frame with 弹 forced off.
	painted := func() bool {
		on := slices.Clone(tt.Image().Pix)
		saved := a.dmOffBy
		a.dmOffBy = map[string]bool{modeDouyin.String(): true}
		tt.Frame()
		off := tt.Image()
		a.dmOffBy = saved
		tt.Frame()
		for y := off.Rect.Min.Y; y < off.Rect.Dy()/2; y++ {
			for x := off.Rect.Min.X; x < off.Rect.Max.X; x++ {
				if i := off.PixOffset(x, y); !slices.Equal(on[i:i+4], off.Pix[i:i+4]) {
					return true
				}
			}
		}
		return false
	}
	overlaysHidden := func(when string) {
		t.Helper()
		for _, name := range []string{"@作者", "听抖音"} {
			if _, ok := tt.Find(name); ok {
				t.Fatalf("%s: %s should stay hidden in 清屏", when, name)
			}
		}
		if tt.HasText("清屏弹幕测试") {
			t.Fatalf("%s: the caption should stay hidden in 清屏", when)
		}
	}
	idle := func() {
		tt.Advance(controlsHideAfter + 300*time.Millisecond)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
	}
	clickBarDanmaku := func() {
		t.Helper()
		tt.Move(500, 735) // over the bottom bar, which 清屏 brings back on hover
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		if err := tt.Click("弹幕"); err != nil {
			t.Fatalf("弹幕 on the bar in 清屏: %v; %q", err, tt.Texts())
		}
		tt.Frame()
		tt.Move(500, 300)
		tt.Frame()
	}

	if !painted() {
		t.Fatal("no comment painted before 清屏")
	}

	// 1. 清屏 by default hides the caption, the rail and the comments.
	tt.Key(0, ui.KeyJ)
	tt.Frame()
	idle()
	if !a.clear || a.clearDanmaku {
		t.Fatalf("J: clear %v clearDanmaku %v", a.clear, a.clearDanmaku)
	}
	overlaysHidden("清屏")
	if painted() {
		t.Fatal("清屏 by default: comments still painted")
	}

	// 2. The bar's 弹幕 shows them in 清屏, the caption and rail still hidden.
	clickBarDanmaku()
	idle()
	if !a.clear || !a.clearDanmaku || a.dmHidden(modeDouyin) {
		t.Fatalf("弹幕 in 清屏: clear %v clearDanmaku %v dmHidden %v", a.clear, a.clearDanmaku, a.dmHidden(modeDouyin))
	}
	overlaysHidden("弹幕 on in 清屏")
	if !painted() {
		t.Fatal("弹幕 on in 清屏: no comment painted")
	}

	// B turns them off again in 清屏, cleanly, leaving 弹 outside 清屏 on.
	tt.Key(0, ui.KeyB)
	tt.Frame()
	if !a.clear || a.clearDanmaku || a.dmHidden(modeDouyin) {
		t.Fatalf("B in 清屏: clear %v clearDanmaku %v dmHidden %v", a.clear, a.clearDanmaku, a.dmHidden(modeDouyin))
	}
	overlaysHidden("弹幕 off in 清屏")
	if painted() {
		t.Fatal("弹幕 off in 清屏: comments still painted")
	}

	// B again shows them, and the bar's 弹幕 hides them.
	tt.Key(0, ui.KeyB)
	tt.Frame()
	if !a.clearDanmaku || !painted() {
		t.Fatalf("B again in 清屏: clearDanmaku %v", a.clearDanmaku)
	}
	clickBarDanmaku()
	if a.clearDanmaku || painted() {
		t.Fatalf("弹幕 on the bar again: clearDanmaku %v, comments painted", a.clearDanmaku)
	}

	// 3. The choice outlives a restart.
	tt.Key(0, ui.KeyB)
	tt.Frame()
	flushTestSettings(t, a)
	p2 := newPage()
	ready(t, p2.list[0])
	reloaded := withRoots(&app{pages: []*page{p2}})
	reloaded.loadSettings(file)
	if !reloaded.clear || !reloaded.clearDanmaku || !reloaded.dmShows(modeDouyin) {
		t.Fatalf("reloaded: clear %v clearDanmaku %v", reloaded.clear, reloaded.clearDanmaku)
	}
	reloaded.toggleStageDanmaku(modeDouyin)
	flushTestSettings(t, reloaded)
	again := &app{}
	again.loadSettings(file)
	if !again.clear || again.clearDanmaku || again.dmHidden(modeDouyin) {
		t.Fatalf("reloaded after 弹幕 off in 清屏: clear %v clearDanmaku %v dmHidden %v", again.clear, again.clearDanmaku, again.dmHidden(modeDouyin))
	}
}
