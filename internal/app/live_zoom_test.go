package app

import (
	"testing"
	"time"

	"douyin/internal/dy"
	livepkg "douyin/internal/live"
	"github.com/egoist/mygo/ui"
)

func TestWheelZoomGestures(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   ui.InputEvent
		want float32
		ok   bool
	}{
		{"plain wheel", ui.InputEvent{Kind: ui.InputScroll, DY: -120}, 1.5, false},
		{"Ctrl+Wheel up", ui.InputEvent{Kind: ui.InputScroll, DY: -120, Mods: ui.Ctrl}, 1.6, true},
		{"Cmd+Wheel down", ui.InputEvent{Kind: ui.InputScroll, DY: 120, Mods: ui.Super}, 1.4, true},
		{"trackpad Ctrl+scroll", ui.InputEvent{Kind: ui.InputScroll, DY: -16, Precise: true, Mods: ui.Ctrl}, 1.6, true},
		{"momentum", ui.InputEvent{Kind: ui.InputScroll, DY: -120, Momentum: true, Mods: ui.Ctrl}, 1.5, true},
		{"pinch", ui.InputEvent{Kind: ui.InputZoom, Scale: 2}, 3, true},
		{"pinch without scale", ui.InputEvent{Kind: ui.InputZoom}, 1.5, false},
		{"a click", ui.InputEvent{Kind: ui.InputPointerDown}, 1.5, false},
	} {
		got, ok := wheelZoom(tc.ev, 1.5)
		if ok != tc.ok || got < tc.want-0.001 || got > tc.want+0.001 {
			t.Errorf("%s: wheelZoom = %v, %v; want %v, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
	var st dyZoomState
	if st.level() != 1 || st.zoomed() {
		t.Fatalf("a fresh zoom is %v, zoomed %v", st.level(), st.zoomed())
	}
	st.zoomTo(9)
	if st.zoom != dyZoomMax {
		t.Fatalf("zoomTo(9) = %v, want %v", st.zoom, dyZoomMax)
	}
	st.panX, st.panY = 30, -20
	st.zoomTo(1.004)
	if st.zoom != 1 || st.panX != 0 || st.panY != 0 {
		t.Fatalf("back to 100%%: %+v, want centered", st)
	}
}

// #933: on MyLive's stage the wheel still turns the cell's sound and a
// click focuses without pausing; Ctrl/Cmd+Wheel zooms 100–400%, a drag
// pans a zoomed picture, clamped to its stage, without pausing, focusing
// elsewhere or maximizing; another room or a closed one starts at 100%.
func TestMyLiveWheelZoomAndDragPan(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "933001", "", "缩放测试", "主播甲", "")
	env.settle()
	l := env.a.ml
	cell := l.cells[0]
	fit, ok := env.tt.Find("铺满去黑边")
	if !ok {
		t.Fatalf("no fit chip, texts %q", env.tt.Texts())
	}
	x, y := fit.X-300, fit.Y-250
	wheel := func(mods ui.Modifiers, dy float32, times int) {
		t.Helper()
		env.tt.HoldModifiers(mods)
		for range times {
			env.tt.Wheel(x, y, 0, dy)
			env.tt.Frame()
		}
		env.tt.HoldModifiers(0)
		env.settle()
	}

	vol := cell.volume
	wheel(0, 120, 1)
	if cell.volume >= vol || cell.zoom.zoomed() {
		t.Fatalf("plain wheel down: volume %v (was %v), zoom %v; want quieter, unzoomed", cell.volume, vol, cell.zoom.level())
	}
	vol = cell.volume
	wheel(ui.Ctrl, -120, 5)
	if cell.zoom.level() != 1.5 || cell.volume != vol {
		t.Fatalf("Ctrl+Wheel up ×5: zoom %v volume %v; want 1.5 and %v", cell.zoom.level(), cell.volume, vol)
	}
	if !env.tt.HasText("150%") {
		t.Fatalf("no zoom chip while zoomed, texts %q", env.tt.Texts())
	}
	wheel(ui.Super, -120, 40)
	if cell.zoom.level() != dyZoomMax {
		t.Fatalf("Cmd+Wheel past the top: zoom %v, want %v", cell.zoom.level(), dyZoomMax)
	}
	wheel(ui.Ctrl, 120, 25)
	if cell.zoom.level() != 1.5 {
		t.Fatalf("Ctrl+Wheel down ×25: zoom %v, want 1.5", cell.zoom.level())
	}

	slot, layout, max0 := l.focusedSlot, l.layout, l.maximizedSlot
	env.advance(time.Second) // apart from the last press: no double click
	env.tt.Press(x, y)
	env.tt.Move(x+40, y+30)
	env.tt.Release(x+40, y+30)
	env.settle()
	if cell.zoom.panX != 40 || cell.zoom.panY != 30 {
		t.Fatalf("drag by (40, 30) panned (%v, %v)", cell.zoom.panX, cell.zoom.panY)
	}
	if cell.paused || l.focusedSlot != slot || l.layout != layout || l.maximizedSlot != max0 || env.a.fullScreen() {
		t.Fatalf("drag changed playback or layout: paused %v focus %d layout %v max %d full %v", cell.paused, l.focusedSlot, l.layout, l.maximizedSlot, env.a.fullScreen())
	}
	env.advance(time.Second) // apart from the last press: no double click
	env.tt.Press(x, y)
	env.tt.Move(x-600, y+280)
	env.tt.Release(x-600, y+280)
	env.settle()
	limitX, limitY := cell.zoom.panX, cell.zoom.panY
	if limitX <= -560 || limitX >= 0 || limitY >= 310 || limitY <= 30 {
		t.Fatalf("a far drag panned (%v, %v), want it clamped to the stage", limitX, limitY)
	}
	env.advance(time.Second) // apart from the last press: no double click
	env.tt.Press(x, y)
	env.tt.Move(x-100, y+100)
	env.tt.Release(x-100, y+100)
	env.settle()
	if cell.zoom.panX != limitX || cell.zoom.panY != limitY {
		t.Fatalf("dragging past the edge moved (%v, %v) to (%v, %v)", limitX, limitY, cell.zoom.panX, cell.zoom.panY)
	}
	env.advance(time.Second)
	env.tt.ClickAt(x, y)
	env.settle()
	if cell.paused || cell.zoom.panX != limitX {
		t.Fatalf("a click on a zoomed picture paused %v or panned to %v", cell.paused, cell.zoom.panX)
	}

	env.advance(time.Second)
	env.tt.ClickAt(x, y)
	env.tt.ClickAt(x, y)
	env.settle()
	if !env.a.fullScreen() || !cell.zoom.zoomed() {
		t.Fatalf("a double click on a zoomed 1×1 cell: full screen %v, zoomed %v; want full screen, still zoomed", env.a.fullScreen(), cell.zoom.zoomed())
	}
	env.a.liveToggleFullScreen(0)
	env.settle()
	if err := env.tt.Click("重置缩放"); err != nil {
		t.Fatal(err)
	}
	env.settle()
	if cell.zoom.zoomed() || cell.zoom.panX != 0 || cell.zoom.panY != 0 {
		t.Fatalf("重置缩放 left %+v", cell.zoom)
	}
	env.advance(time.Second) // apart from the last press: no double click
	env.tt.Press(x, y)
	env.tt.Move(x+40, y+30)
	env.tt.Release(x+40, y+30)
	env.settle()
	if cell.zoom.panX != 0 || cell.zoom.panY != 0 {
		t.Fatalf("an unzoomed drag panned %+v", cell.zoom)
	}

	wheel(ui.Ctrl, -120, 5)
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "933002", "", "另一间", "主播乙", "")
	env.settle()
	if cell = l.cells[0]; cell.zoom.zoomed() {
		t.Fatalf("another room kept zoom %v", cell.zoom.level())
	}
	wheel(ui.Ctrl, -120, 5)
	env.a.liveCloseCell(0)
	env.settle()
	if l.cells[0].zoom.zoomed() {
		t.Fatalf("a closed cell kept zoom %v", l.cells[0].zoom.level())
	}
}

// #933: a Douyin live room's zoom and pan go as it does, stepping to
// another item or leaving the feed; between videos the zoom stays (#484).
func TestDouyinLiveRoomZoomResets(t *testing.T) {
	p := stub("推荐", 4)
	for _, s := range p.list {
		s.v.Duration = time.Minute
		ready(t, s)
	}
	p.list[0].v.Live = &dy.Live{RoomID: "933"}
	p.list[3].v.Live = &dy.Live{RoomID: "934"}
	a := withRoots(&app{pages: []*page{p}, paused: true})
	tt := newTester(a)
	tt.SetSize(1280, 820)
	tt.Frame()
	cx, cy := float32(640), float32(410)
	zoomIn := func() {
		t.Helper()
		tt.HoldModifiers(ui.Ctrl)
		tt.Wheel(cx, cy, 0, -120)
		tt.HoldModifiers(0)
		tt.Frame()
	}
	step := func(dy float32, want int) {
		t.Helper()
		a.lastNav = time.Time{}
		tt.Wheel(cx, cy, 0, dy)
		tt.Frame()
		tt.Frame()
		if p.idx != want {
			t.Fatalf("wheel %v: at %d, want %d", dy, p.idx, want)
		}
	}
	zoomIn()
	a.dyZoom().pan(12, 8)
	if !a.hasCustomZoom() {
		t.Fatal("Ctrl+Wheel did not zoom the live room")
	}
	step(120, 1)
	if st := a.dyZoom(); a.hasCustomZoom() || st.panX != 0 || st.panY != 0 {
		t.Fatalf("leaving the live room kept %+v", *st)
	}
	zoomIn()
	z := a.effectiveVideoZoom()
	step(120, 2)
	if a.effectiveVideoZoom() != z {
		t.Fatalf("between videos the zoom went from %v to %v", z, a.effectiveVideoZoom())
	}
	step(120, 3)
	if a.hasCustomZoom() {
		t.Fatalf("opening a live room kept zoom %v", a.effectiveVideoZoom())
	}
	zoomIn()
	a.switchMode(modeBili)
	tt.Frame()
	a.switchMode(modeDouyin)
	tt.Frame()
	if a.hasCustomZoom() {
		t.Fatalf("leaving Douyin from a live room kept zoom %v", a.effectiveVideoZoom())
	}
}

func TestWheelZoomListedInShortcuts(t *testing.T) {
	prev := uiLang()
	setUILang(langEnglish)
	t.Cleanup(func() { setUILang(prev) })
	for _, g := range keyGroups {
		for _, k := range g.fixed {
			if k.what == "缩放画面（抖音与直播），放大后左键拖动画面" {
				if g.title != "播放" || hasHan(tl(k.name)) || hasHan(tl(k.what)) {
					t.Fatalf("zoom listed under %s as %q: %q", g.title, tl(k.name), tl(k.what))
				}
				return
			}
		}
	}
	t.Fatal("快捷键 does not list the wheel zoom")
}
