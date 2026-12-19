package app

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestPipClickBelowDragThreshold(t *testing.T) {
	a := &app{pipOn: true}
	toggles := 0
	input := func(ev ui.InputEvent) {
		a.pipPictureInput(ev, func() { toggles++ }, func(*mygo.Window) bool {
			t.Fatal("click started a system drag")
			return true
		})
	}
	input(ui.InputEvent{Kind: ui.InputPointerDown, X: 20, Y: 10})
	input(ui.InputEvent{Kind: ui.InputPointerMove, X: 23, Y: 12})
	input(ui.InputEvent{Kind: ui.InputPointerUp, X: 23, Y: 12, Clicks: 1})
	if toggles != 1 || !a.pipOn {
		t.Fatalf("click with jitter: toggles %d, PiP %v", toggles, a.pipOn)
	}
	input(ui.InputEvent{Kind: ui.InputPointerDown, X: 23, Y: 12, Clicks: 2})
	input(ui.InputEvent{Kind: ui.InputPointerUp, X: 23, Y: 12, Clicks: 2})
	if toggles != 2 || a.pipOn {
		t.Fatalf("double click: toggles %d, PiP %v", toggles, a.pipOn)
	}
}

func TestPipSystemDrag(t *testing.T) {
	a := &app{pipOn: true}
	toggles, drags := 0, 0
	var input func(ui.InputEvent) bool
	input = func(ev ui.InputEvent) bool {
		return a.pipPictureInput(ev, func() { toggles++ }, func(*mygo.Window) bool {
			drags++
			if a.pipPress != (pipPress{}) {
				t.Fatalf("press still active at ReleaseCapture: %+v", a.pipPress)
			}
			if input(ui.InputEvent{Kind: ui.InputPointerUp, Canceled: true}) {
				t.Fatal("handled a canceled release during system drag")
			}
			return true
		})
	}
	// A previous click must not survive the drag even if Windows counts it.
	input(ui.InputEvent{Kind: ui.InputPointerDown, X: 20})
	input(ui.InputEvent{Kind: ui.InputPointerUp, X: 20, Clicks: 1})
	input(ui.InputEvent{Kind: ui.InputPointerDown, X: 20})
	input(ui.InputEvent{Kind: ui.InputPointerMove, X: 16})
	if drags != 1 || toggles != 1 || !a.pipOn || a.pipPress != (pipPress{}) {
		t.Fatalf("at 4px: drags %d, toggles %d, PiP %v, press %+v", drags, toggles, a.pipOn, a.pipPress)
	}
	if input(ui.InputEvent{Kind: ui.InputPointerMove, X: 10}) || drags != 1 {
		t.Fatal("continued moving after the system drag returned")
	}
	input(ui.InputEvent{Kind: ui.InputPointerDown, X: 16, Clicks: 2})
	input(ui.InputEvent{Kind: ui.InputPointerUp, X: 16, Clicks: 2})
	if toggles != 2 || !a.pipOn {
		t.Fatalf("first click after drag: toggles %d, PiP %v", toggles, a.pipOn)
	}
}

func TestPipDragFallback(t *testing.T) {
	a := &app{pipOn: true}
	attempts := 0
	input := func(ev ui.InputEvent) bool {
		return a.pipPictureInput(ev, func() { t.Fatal("drag toggled playback") }, func(w *mygo.Window) bool {
			attempts++
			return startPipSystemDrag(w) // no native window in this test
		})
	}
	input(ui.InputEvent{Kind: ui.InputPointerDown, X: 20, Y: 10})
	input(ui.InputEvent{Kind: ui.InputPointerMove, X: 23, Y: 13})
	// Moving the window brings the pointer back to the original grab point.
	if !input(ui.InputEvent{Kind: ui.InputPointerMove, X: 21, Y: 10}) || attempts != 1 || !a.pipPress.down || !a.pipPress.dragged {
		t.Fatalf("fallback: attempts %d, press %+v", attempts, a.pipPress)
	}
	if !input(ui.InputEvent{Kind: ui.InputPointerUp, X: 20, Y: 10}) || a.pipPress.down || a.pipPress.clicked || !a.pipOn {
		t.Fatalf("fallback release: PiP %v, press %+v", a.pipOn, a.pipPress)
	}
}
