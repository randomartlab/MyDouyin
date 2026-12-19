package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/tvbox"
)

func TestAutoScrollSpeed(t *testing.T) {
	for _, d := range []float32{0, 5, -5, autoScrollDead, -autoScrollDead} {
		if v := autoScrollSpeed(d); v != 0 {
			t.Errorf("speed %v DIPs from the anchor = %v, want 0 in the dead zone", d, v)
		}
	}
	prev := float32(0)
	for d := float32(autoScrollDead + 1); d < 600; d += 10 {
		v := autoScrollSpeed(d)
		if v <= prev && v < autoScrollMaxSpeed {
			t.Fatalf("speed at %v = %v, not faster than %v nearer", d, v, prev)
		}
		if up := autoScrollSpeed(-d); up != -v {
			t.Fatalf("speed at %v = %v, at %v = %v: want the same speed up", d, v, -d, up)
		}
		prev = v
	}
	if v := autoScrollSpeed(10000); v != autoScrollMaxSpeed {
		t.Errorf("speed far away = %v, want the cap %v", v, autoScrollMaxSpeed)
	}
}

func TestAutoScrollClickToggles(t *testing.T) {
	var grid ui.ScrollState
	var s autoScroll
	at := ui.Point{X: 300, Y: 300}
	s.press(0, at, &grid)
	s.press(1, at, &grid)
	s.press(2, at, nil)
	if s.on() {
		t.Fatal("a primary or secondary press, or a middle press off the grids, started autoscroll")
	}
	s.press(2, at, &grid)
	s.release(2, ui.Point{X: 305, Y: 304}, false)
	if s.phase != autoScrollOn || s.anchor != at || s.target != &grid {
		t.Fatalf("a middle click left %+v, want on at %v", s, at)
	}
	t0 := time.Unix(100, 0)
	s.step(at, t0)
	if dy := s.step(ui.Point{X: 300, Y: 304}, t0.Add(16*time.Millisecond)); dy != 0 {
		t.Errorf("by the anchor it scrolled %v", dy)
	}
	if dy := s.step(ui.Point{X: 300, Y: 500}, t0.Add(32*time.Millisecond)); dy <= 0 {
		t.Errorf("below the anchor it scrolled %v, want down", dy)
	}
	if dy := s.step(ui.Point{X: 300, Y: 100}, t0.Add(48*time.Millisecond)); dy >= 0 {
		t.Errorf("above the anchor it scrolled %v, want up", dy)
	}
	if dy := s.step(ui.Point{X: 300, Y: 500}, t0.Add(10*time.Second)); dy != autoScrollSpeed(200)*float32(autoScrollMaxStep.Seconds()) {
		t.Errorf("a frame 10s late scrolled %v, want one frame's worth at most", dy)
	}
	if s.phase != autoScrollOn {
		t.Fatal("moving the pointer after the click ended autoscroll")
	}
	s.press(2, at, &grid)
	if s.on() {
		t.Fatal("a second middle click left autoscroll on")
	}
	s.press(2, at, &grid)
	s.release(2, at, false)
	s.press(0, ui.Point{X: 10, Y: 10}, nil)
	if s.on() {
		t.Fatal("a primary click left autoscroll on")
	}
}

func TestAutoScrollHoldDragReleaseEnds(t *testing.T) {
	var grid ui.ScrollState
	at := ui.Point{X: 300, Y: 300}
	t0 := time.Unix(100, 0)

	var s autoScroll
	s.press(2, at, &grid)
	s.step(at, t0)
	if dy := s.step(ui.Point{X: 300, Y: 450}, t0.Add(16*time.Millisecond)); dy <= 0 || s.phase != autoScrollHeld {
		t.Fatalf("held and dragged down: scrolled %v in phase %v", dy, s.phase)
	}
	s.release(2, ui.Point{X: 300, Y: 450}, false)
	if s.on() {
		t.Fatal("releasing a drag left autoscroll on")
	}

	// Dragged away and back: the release by the anchor still ends it.
	s.press(2, at, &grid)
	s.step(ui.Point{X: 300, Y: 360}, t0)
	s.release(2, at, false)
	if s.on() {
		t.Fatal("releasing a drag back at the anchor left autoscroll on")
	}

	s.press(2, at, &grid)
	s.release(2, at, true)
	if s.on() {
		t.Fatal("a canceled release, as the window losing the keyboard, left autoscroll on")
	}
}

// autoScrollGridApp shows 精选's grid of n videos.
func autoScrollGridApp(t *testing.T, n int) (*app, *ui.Tester) {
	t.Helper()
	a := fullDouyinDockApp(t, false)
	a.c = nil
	a.picks.list = nil
	for i := range n {
		a.picks.list = append(a.picks.list, &slot{v: dy.Video{
			ID:     fmt.Sprintf("pick-%d", i),
			Desc:   fmt.Sprintf("精选视频 %d", i+1),
			Author: fmt.Sprintf("作者%d", i+1),
		}})
	}
	a.picks.done = true
	a.pages = []*page{a.picks}
	tt := newTester(a)
	settleDockFrames(tt)
	return a, tt
}

// autoScrollRun moves the pointer to (x, y) and lets d go by.
func autoScrollRun(tt *ui.Tester, x, y float32, d time.Duration) {
	tt.Move(x, y)
	for range d / (50 * time.Millisecond) {
		tt.Advance(50 * time.Millisecond)
	}
	tt.Frame()
}

func TestAutoScrollDouyinGrid(t *testing.T) {
	t.Parallel()
	a, tt := autoScrollGridApp(t, 60)
	first := func() int { f, _ := a.picks.gridList.Visible(); return f }

	// A middle click on the grid, then the pointer below it: the grid scrolls down.
	tt.PressButton(2, 600, 400)
	tt.ReleaseButton(2, 600, 400)
	tt.Frame()
	if a.autoScroll.phase != autoScrollOn {
		t.Fatalf("a middle click on the grid left autoscroll in phase %v", a.autoScroll.phase)
	}
	autoScrollRun(tt, 600, 400, 300*time.Millisecond)
	if f := first(); f != 0 {
		t.Fatalf("the pointer on the anchor scrolled the grid to row %d", f)
	}
	autoScrollRun(tt, 600, 560, 600*time.Millisecond)
	down := first()
	if down == 0 {
		t.Fatal("the pointer below the anchor left the grid at its top")
	}
	// Above it, the grid comes back up.
	autoScrollRun(tt, 600, 240, 600*time.Millisecond)
	if f := first(); f >= down {
		t.Fatalf("the pointer above the anchor left the grid at row %d, from %d", f, down)
	}

	// Esc ends it, where the page is: the grid stays.
	autoScrollRun(tt, 600, 560, 400*time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.autoScroll.on() || a.cur() != a.picks {
		t.Fatalf("Esc: autoscroll on %v, page %q", a.autoScroll.on(), a.cur().title)
	}
	at := first()
	autoScrollRun(tt, 600, 700, 400*time.Millisecond)
	if f := first(); f != at {
		t.Fatalf("after Esc the grid went on from row %d to %d", at, f)
	}

	// A primary click ends it, and opens nothing.
	tt.PressButton(2, 600, 400)
	tt.ReleaseButton(2, 600, 400)
	tt.Frame()
	tt.ClickAt(600, 400)
	tt.Frame()
	if a.autoScroll.on() || a.picks.playing {
		t.Fatalf("a click: autoscroll on %v, a video playing %v", a.autoScroll.on(), a.picks.playing)
	}

	// Held and dragged, the release ends it.
	tt.PressButton(2, 600, 400)
	tt.Frame()
	autoScrollRun(tt, 600, 520, 200*time.Millisecond)
	if a.autoScroll.phase != autoScrollHeld {
		t.Fatalf("held: phase %v", a.autoScroll.phase)
	}
	tt.ReleaseButton(2, 600, 520)
	tt.Frame()
	if a.autoScroll.on() {
		t.Fatal("releasing a middle drag left autoscroll on")
	}

	// The window going to the back ends it.
	tt.PressButton(2, 600, 400)
	tt.ReleaseButton(2, 600, 400)
	tt.Frame()
	tt.SetWindowActive(false)
	tt.Frame()
	if a.autoScroll.on() {
		t.Fatal("the window going to the back left autoscroll on")
	}
	tt.SetWindowActive(true)

	// Another page ends it.
	tt.PressButton(2, 600, 400)
	tt.ReleaseButton(2, 600, 400)
	tt.Frame()
	a.root(a.feed)
	settleDockFrames(tt)
	if a.autoScroll.on() {
		t.Fatal("going to 推荐 left autoscroll on")
	}
}

// A page whose grid is a Scroll of its own, as MyTV's 我的, autoscrolls too.
func TestAutoScrollTVMineScroll(t *testing.T) {
	t.Parallel()
	a, tt, _ := newTVTestApp(t, &fakeTVService{})
	a.switchMode(modeTVBox)
	tv := a.ensureTV()
	tv.root = tvRootMine
	for i := range 24 {
		_ = tv.store.SaveHistory(tvbox.HistoryEntry{
			SiteKey:   "site1",
			VodID:     fmt.Sprintf("vod-%d", i+1),
			Title:     fmt.Sprintf("影片 %d", i+1),
			UpdatedAt: time.Now().Add(-time.Duration(i) * time.Minute),
		})
	}
	settleDockFrames(tt)

	tt.PressButton(2, 600, 400)
	tt.ReleaseButton(2, 600, 400)
	autoScrollRun(tt, 600, 560, 400*time.Millisecond)
	if !a.autoScroll.on() || tv.mineScroll.Y <= 0 {
		t.Fatalf("MyTV 我的: autoscroll on %v, scrolled to %v", a.autoScroll.on(), tv.mineScroll.Y)
	}
}
