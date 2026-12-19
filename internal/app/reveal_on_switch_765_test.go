package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// With 切换视频时显示文案 on (#765), a switch in 沉浸播放 shows the new
// video's caption and bar, which idle out again as after a pointer move;
// the choice is kept between launches. Off, TestImmersiveVideoSwitchKeepsHUDHidden.
func TestImmersiveRevealOnSwitch(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	p := stub("推荐", 3)
	descs := []string{"文案第一条", "文案第二条", "文案第三条"}
	for i, d := range descs {
		p.list[i].v.Duration = 60 * time.Second
		p.list[i].v.Desc = d
	}
	a := withRoots(&app{pages: []*page{p}})
	a.loadSettings(file)
	a.revealOnSwitch = true
	tt := newTester(a)
	settle := func(d time.Duration) {
		tt.Advance(d)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
	}
	shows := func(desc string) bool {
		_, bar := tt.Find("进度")
		return bar && tt.HasText(desc)
	}

	tt.Frame()
	bar, ok := tt.Find("进度")
	if !ok {
		t.Fatal("controls should show on initial load")
	}
	x, y := bar.X+bar.W/2, bar.Y-200
	tt.Move(x, y)
	settle(controlsHideAfter + 300*time.Millisecond)
	if shows(descs[0]) {
		t.Fatal("idle: the caption and bar should hide")
	}

	tt.Wheel(x, y, 0, 120)
	settle(100 * time.Millisecond)
	if p.idx != 1 || !shows(descs[1]) {
		t.Fatalf("wheel switch to %d: the new caption and bar should show", p.idx)
	}
	settle(controlsHideAfter)
	if shows(descs[1]) {
		t.Fatal("after the switch they should idle out again")
	}
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyDown)
	settle(100 * time.Millisecond)
	if p.idx != 2 || !shows(descs[2]) {
		t.Fatalf("Down key switch to %d: the new caption and bar should show", p.idx)
	}

	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if !next.revealOnSwitch {
		t.Fatal("切换视频时显示文案 not read back")
	}
}
