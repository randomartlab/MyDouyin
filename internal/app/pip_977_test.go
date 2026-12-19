package app

import "testing"

// fakePip is a 小窗 window that reports closed as Close asks, or, held,
// only when the test says so, as a window still closing does.
type fakePip struct {
	held     bool
	asked    int // Close calls
	gone     bool
	onClosed []func()
}

func (f *fakePip) Close() {
	f.asked++
	if !f.held {
		f.report()
	}
}

func (f *fakePip) OnClosed(fn func()) func() {
	f.onClosed = append(f.onClosed, fn)
	return func() {}
}

// report tells the window closed, as AppKit does once it is gone.
func (f *fakePip) report() {
	if f.gone {
		return
	}
	f.gone = true
	for _, fn := range f.onClosed {
		fn()
	}
}

// pipOpener hands setPip fake windows and keeps them all.
type pipOpener struct {
	made []*fakePip
	held bool
	// during runs while the window is being made, as a focus or a posted
	// function mygo runs within NewWindow does.
	during func()
}

func (o *pipOpener) open() pipWindow {
	if d := o.during; d != nil {
		o.during = nil
		d()
	}
	f := &fakePip{held: o.held}
	o.made = append(o.made, f)
	return f
}

// live lists the windows Close was never asked of and that are not gone.
func (o *pipOpener) live() []*fakePip {
	var live []*fakePip
	for _, f := range o.made {
		if f.asked == 0 && !f.gone {
			live = append(live, f)
		}
	}
	return live
}

func newPipApp() (*app, *pipOpener) {
	o := &pipOpener{}
	a := withRoots(&app{pages: []*page{stub("推荐", 2)}})
	a.newPip = o.open
	return a, o
}

func TestPipToggleLeavesOneWindow977(t *testing.T) {
	a, o := newPipApp()
	for range 5 {
		a.setPip(true)
		a.setPip(false)
		a.setPip(true)
	}
	if live := o.live(); len(live) != 1 || !a.pipOn {
		t.Fatalf("after quick toggles: %d windows open, pipOn %v", len(live), a.pipOn)
	}
	if len(a.pipWins) != 1 {
		t.Fatalf("tracking %d windows, want the one open", len(a.pipWins))
	}
	a.setPip(false)
	if live := o.live(); len(live) != 0 || len(a.pipWins) != 0 || a.pipOn {
		t.Fatalf("after closing: %d windows open, %d tracked, pipOn %v", len(live), len(a.pipWins), a.pipOn)
	}
}

func TestPipReopenBeforeClosedReport977(t *testing.T) {
	a, o := newPipApp()
	o.held = true
	a.setPip(true)
	a.setPip(false)
	first := o.made[0]
	if first.asked != 1 || first.gone {
		t.Fatalf("first window: asked %d, gone %v", first.asked, first.gone)
	}
	if len(a.pipWins) != 1 {
		t.Fatal("a window asked to close but not yet closed was forgotten")
	}
	a.setPip(true)
	second := o.made[1]
	if live := o.live(); len(live) != 1 || live[0] != second {
		t.Fatalf("reopened while the first still closed: %d windows open", len(live))
	}
	if first.asked < 2 {
		t.Fatal("the window still closing was not closed again before another opened")
	}
	first.report() // its closed report comes late
	if !a.pipOn || second.asked != 0 || len(a.pipWins) != 1 {
		t.Fatalf("the late report of the old window closed the new 小窗: pipOn %v, new asked %d, tracked %d", a.pipOn, second.asked, len(a.pipWins))
	}
	second.report() // closed from its own window
	if a.pipOn || len(a.pipWins) != 0 {
		t.Fatalf("closing 小窗 itself: pipOn %v, tracked %d", a.pipOn, len(a.pipWins))
	}
}

func TestPipClosedWhileOpening977(t *testing.T) {
	a, o := newPipApp()
	o.during = func() { a.setPip(false) } // the main window took the keyboard back meanwhile
	a.setPip(true)
	if a.pipOn || len(o.live()) != 0 || len(a.pipWins) != 0 {
		t.Fatalf("closed while opening: pipOn %v, %d windows open, %d tracked", a.pipOn, len(o.live()), len(a.pipWins))
	}
	a.setPip(true)
	if live := o.live(); len(live) != 1 || !a.pipOn {
		t.Fatalf("opened again: %d windows open, pipOn %v", len(live), a.pipOn)
	}

	a, o = newPipApp()
	o.during = func() { a.setPip(false); a.setPip(true) } // left again before the first was made
	a.setPip(true)
	if live := o.live(); len(live) != 1 || live[0] != o.made[0] || !a.pipOn {
		t.Fatalf("reopened while opening: %d windows open of %d made, pipOn %v", len(live), len(o.made), a.pipOn)
	}
}
