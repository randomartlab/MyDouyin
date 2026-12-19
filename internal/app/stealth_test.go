package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type fakeStealthWin struct {
	bounds    mygo.Rectangle
	minimized bool
	opacity   float64
	through   bool
	shadow    bool
}

func (w *fakeStealthWin) Bounds() mygo.Rectangle      { return w.bounds }
func (w *fakeStealthWin) IsMinimized() bool           { return w.minimized }
func (w *fakeStealthWin) HasShadow() bool             { return w.shadow }
func (w *fakeStealthWin) SetOpacity(v float64)        { w.opacity = v }
func (w *fakeStealthWin) SetIgnoreMouseEvents(v bool) { w.through = v }
func (w *fakeStealthWin) SetHasShadow(v bool)         { w.shadow = v }

type fakeStealthMain struct {
	fakeStealthWin
	visible, topmost bool
}

func (w *fakeStealthMain) Hide()                 { w.visible = false }
func (w *fakeStealthMain) IsVisible() bool       { return w.visible }
func (w *fakeStealthMain) ShowInactive()         { w.visible = true }
func (w *fakeStealthMain) Minimize()             { w.minimized = true }
func (w *fakeStealthMain) SetAlwaysOnTop(v bool) { w.topmost = v }

func TestStealthMainOverFullscreen(t *testing.T) {
	a := &app{}
	a.stealth.on = true
	main := &fakeStealthMain{visible: true}
	main.bounds = mygo.Rectangle{Width: 800, Height: 600}
	in, out := mygo.Point{X: 100, Y: 100}, mygo.Point{X: 900}
	now := time.Unix(1000, 0)
	step := func(w stealthWindow, p mygo.Point) {
		now = now.Add(stealthDelay)
		a.stealthApply(w, main, p, a.bossHidden, now)
	}
	for range 2 {
		step(main, out)
		step(main, out)
		if main.visible || main.topmost {
			t.Fatal("hidden main window still visible or pinned")
		}
		step(main, in)
		if !main.visible || !main.topmost || main.through {
			t.Fatal("pointer return left the player behind the fullscreen window")
		}
	}
	a.stealth.on = false
	step(main, out)
	if main.topmost {
		t.Fatal("disabling stealth left the window pinned")
	}
	a.stealth.on = true
	pip := &fakeStealthWin{bounds: main.bounds}
	step(pip, out)
	step(pip, out)
	step(pip, in)
	if main.topmost || !main.visible {
		t.Fatal("PiP reveal should only restore the task switcher entry")
	}
	step(main, out)
	step(main, out)
	a.bossHidden = true
	step(main, in)
	if main.visible || main.topmost {
		t.Fatal("boss key must keep the window hidden")
	}
}

// #370: 隐身模式 makes the window invisible and lets the mouse through once
// the pointer has been out of it a moment, gives it back as it was as the
// pointer returns, holds it shown for 老板键 and the like, moves to 小窗
// as it opens, and leaves nothing invisible as it goes off.
func TestStealth(t *testing.T) {
	t.Parallel()
	main := &fakeStealthWin{bounds: mygo.Rectangle{X: 100, Y: 100, Width: 800, Height: 600}, opacity: 0.6, shadow: true}
	pip := &fakeStealthWin{bounds: mygo.Rectangle{X: 1200, Y: 700, Width: 480, Height: 270}, opacity: 1, shadow: true}
	opacity := func(w stealthWindow) float64 { return map[stealthWindow]float64{main: 0.6, pip: 1}[w] }
	in, out, nearEdge := mygo.Point{X: 400, Y: 300}, mygo.Point{X: 1000, Y: 50}, mygo.Point{X: 903, Y: 300}
	now := time.Unix(1000, 0)
	var st stealth
	step := func(w stealthWindow, p mygo.Point, hold bool, after time.Duration) {
		now = now.Add(after)
		st.step(w, p, hold, now, opacity)
	}
	shown := func(what string, w *fakeStealthWin, want float64) {
		t.Helper()
		if w.opacity != want || w.through || !w.shadow {
			t.Fatalf("%s: opacity %v, mouse through %v, shadow %v; want shown at %v", what, w.opacity, w.through, w.shadow, want)
		}
	}
	hidden := func(what string, w *fakeStealthWin) {
		t.Helper()
		if w.opacity != 0 || !w.through || w.shadow {
			t.Fatalf("%s: opacity %v, mouse through %v, shadow %v; want hidden", what, w.opacity, w.through, w.shadow)
		}
	}

	step(main, out, false, 0)
	shown("off", main, 0.6)
	st.on = true
	step(main, in, false, stealthTick)
	step(main, nearEdge, false, stealthTick)
	shown("over the resize border", main, 0.6)
	step(main, out, false, stealthTick)
	shown("just out", main, 0.6)
	step(main, out, false, stealthDelay)
	hidden("out a moment", main)
	step(main, in, false, stealthTick)
	shown("back over it", main, 0.6)

	step(main, out, false, stealthTick)
	step(main, out, false, stealthDelay)
	hidden("out again", main)
	step(main, out, true, stealthTick) // 老板键, the tray, a dialog
	shown("held", main, 0.6)
	step(main, out, true, time.Second)
	shown("held out", main, 0.6)

	step(main, out, false, stealthTick)
	step(main, out, false, stealthDelay)
	hidden("out after the hold", main)
	main.minimized = true
	step(main, out, false, stealthTick)
	shown("minimized", main, 0.6)
	main.minimized = false

	step(main, out, false, stealthTick)
	step(main, out, false, stealthDelay)
	hidden("restored, out", main)
	step(pip, out, false, stealthTick) // 小窗 opened: the main window minimized behind it
	shown("the main window, as 小窗 opens", main, 0.6)
	step(pip, out, false, stealthDelay)
	hidden("小窗, the pointer out of it", pip)
	step(pip, mygo.Point{X: 1300, Y: 800}, false, stealthTick)
	shown("小窗, the pointer over it", pip, 1)

	step(pip, out, false, stealthTick)
	step(pip, out, false, stealthDelay)
	hidden("小窗 again", pip)
	st.on = false
	step(pip, out, false, stealthTick)
	shown("隐身模式 off", pip, 1)
	step(pip, out, false, time.Second)
	shown("off, out", pip, 1)
}

// #370: 隐身模式's key is taken system wide, so it needs a modifier or an F
// key, as 老板键's does.
func TestStealthKey(t *testing.T) {
	t.Parallel()
	a := &app{}
	a.setKeyBindings(defaultBindings)
	press := func(mods ui.Modifiers, k ui.Key) {
		a.keyRec = &keyRecording{id: actStealth, other: actNone}
		a.recordKey(ui.InputEvent{Kind: ui.InputKeyDown, Mods: mods, Key: k})
	}
	press(0, ui.KeyH)
	if a.keyRec == nil || !strings.Contains(a.keyRec.note, "隐身模式在别的程序里也生效") || len(a.bound(actStealth).combos) != 0 {
		t.Fatalf("H alone: recording %+v, bound %v", a.keyRec, a.bound(actStealth).combos)
	}
	press(ui.Cmd|ui.Alt, ui.KeyH)
	if got := a.bound(actStealth).combos; len(got) != 1 || got[0] != (keyCombo{ui.Cmd | ui.Alt, ui.KeyH}) {
		t.Fatalf("⌘⌥H: bound %v", got)
	}
}

// #370: the short video's bar has 隐身, which goes on and off, telling so.
func TestStealthButton(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	ready(t, p.list[0])
	p.list[0].v.Duration = 60 * time.Second
	a := withRoots(&app{pages: []*page{p}})
	a.loadSettings("")
	tt := newTesterSized(a, 1600, 900)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("隐身模式"); err != nil {
		t.Fatalf("%v; shown %q", err, tt.Texts())
	}
	tt.Frame()
	if told := strings.Join(tt.Texts(), "|"); !a.stealth.on || !strings.Contains(told, "鼠标移出窗口就隐藏") {
		t.Fatalf("隐身 clicked: on %v, shown %q", a.stealth.on, told)
	}
	if err := tt.Click("关闭隐身模式"); err != nil {
		t.Fatal(err)
	}
	if a.stealth.on {
		t.Fatal("关闭隐身模式 left it on")
	}
}

// #370: stealth hiding automatically pauses active playback and resumes it
// when the window reveals, without unpausing playback the user already paused
// or resuming when hidden away by boss key / tray / minimize.
func TestStealthAutoPauseAndResume(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	ready(t, p.list[0])
	a := withRoots(&app{pages: []*page{p}})
	win := &fakeStealthWin{bounds: mygo.Rectangle{X: 100, Y: 100, Width: 800, Height: 600}, opacity: 1, shadow: true}
	in, out := mygo.Point{X: 400, Y: 300}, mygo.Point{X: 1000, Y: 50}
	now := time.Unix(2000, 0)
	step := func(pt mygo.Point, hold bool, after time.Duration) {
		now = now.Add(after)
		a.stealthApply(win, nil, pt, hold, now)
	}

	a.stealth.on = true
	if a.paused {
		t.Fatal("expected playback initially running")
	}

	// 1. Pointer leaves -> after stealthDelay, window hides and playback pauses.
	step(out, false, stealthTick)
	if a.paused || a.stealth.hid != nil {
		t.Fatalf("hid/paused before delay: paused=%v hid=%v", a.paused, a.stealth.hid)
	}
	step(out, false, stealthDelay)
	if !a.paused || a.stealth.hid != win {
		t.Fatalf("after hide: paused=%v hid=%v; want paused=true, hid=win", a.paused, a.stealth.hid)
	}

	// 2. Pointer returns -> window shows and playback resumes.
	step(in, false, stealthTick)
	if a.paused || a.stealth.hid != nil {
		t.Fatalf("after reveal: paused=%v hid=%v; want paused=false, hid=nil", a.paused, a.stealth.hid)
	}

	// 3. User manually pauses -> hide & reveal must keep playback paused.
	a.toggle()
	if !a.paused {
		t.Fatal("expected manual pause")
	}
	step(out, false, stealthTick)
	step(out, false, stealthDelay)
	if !a.paused || a.stealth.hid != win {
		t.Fatalf("manual pause hidden: paused=%v hid=%v", a.paused, a.stealth.hid)
	}
	step(in, false, stealthTick)
	if !a.paused || a.stealth.hid != nil {
		t.Fatalf("manual pause should remain paused after reveal: paused=%v hid=%v", a.paused, a.stealth.hid)
	}

	// 4. Turning stealth off while hidden restores window and resumes playback.
	a.toggle()
	step(out, false, stealthTick)
	step(out, false, stealthDelay)
	if !a.paused {
		t.Fatal("expected pause on hide before turning stealth off")
	}
	a.stealth.on = false
	step(out, false, stealthTick)
	if a.paused || a.stealth.hid != nil {
		t.Fatalf("stealth off while hidden: paused=%v hid=%v; want resumed and shown", a.paused, a.stealth.hid)
	}

	// 5. Boss key while stealth-hidden keeps paused and hands resume to bossResume.
	a.stealth.on = true
	step(out, false, stealthTick)
	step(out, false, stealthDelay)
	if !a.paused {
		t.Fatal("expected pause before boss key")
	}
	a.bossHidden = true
	step(out, true, stealthTick)
	if !a.paused || a.stealth.hid != nil {
		t.Fatalf("boss key while stealth-hidden: paused=%v hid=%v; want paused=true, hid=nil", a.paused, a.stealth.hid)
	}
	if a.bossResume == nil {
		t.Fatal("expected stealth resume handed off to bossResume")
	}
	a.bossHidden = false
	a.bossResume()
	a.bossResume = nil
	if a.paused {
		t.Fatal("expected bossResume handoff to resume playback")
	}

	// 6. Tray hide while stealth-hidden does not resume playback.
	step(out, false, stealthTick)
	step(out, false, stealthDelay)
	a.inTray = true
	step(out, true, stealthTick)
	if !a.paused || a.stealth.hid != nil {
		t.Fatalf("inTray while stealth-hidden: paused=%v hid=%v; want paused=true, hid=nil", a.paused, a.stealth.hid)
	}
	a.inTray = false
}
