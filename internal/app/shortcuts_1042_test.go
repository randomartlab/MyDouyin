package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// osRepeat is a fast OS key repeat, faster than any action's repeatEvery.
const osRepeat = 30 * time.Millisecond

// holdKey presses mods+key and holds it for d, the OS repeating it every
// osRepeat.
func holdKey(tt *ui.Tester, mods ui.Modifiers, key ui.Key, d time.Duration) {
	tt.Key(mods, key)
	tt.Frame()
	for held := osRepeat; held <= d; held += osRepeat {
		tt.Advance(osRepeat)
		tt.KeyRepeat(mods, key)
		tt.Frame()
	}
}

// #1042: held, the volume and speed keys step again and again, at most
// every 100 ms and 140 ms, until the ceiling or the floor.
func TestShortcutRepeat1042HeldVolumeAndSpeed(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 2)}})
	a.volume = 0.2
	tt := newTesterSized(a, 400, 300)
	tt.Frame()

	// Pressed at 0 ms, then repeated at 120 and 240 ms: three steps of 10%.
	holdKey(tt, ui.Shift, ui.KeyEqual, 250*time.Millisecond)
	if got := a.volume; got != 0.5 {
		t.Fatalf("音量 + held 250 ms: %g, want 0.5", got)
	}
	holdKey(tt, ui.Shift, ui.KeyEqual, 2*time.Second)
	if got := a.volume; got != a.maxVolume() {
		t.Fatalf("音量 + held 2 s: %g, want the ceiling %g", got, a.maxVolume())
	}
	holdKey(tt, ui.Shift, ui.KeyMinus, 2*time.Second)
	if got := a.volume; got != 0 {
		t.Fatalf("音量 - held 2 s: %g, want 0", got)
	}

	// Pressed at 0 ms, then repeated at 150 ms: two steps of 0.25x.
	holdKey(tt, 0, ui.KeyBracketRight, 250*time.Millisecond)
	if got := a.playSpeed(); got != 1.5 {
		t.Fatalf("加速 held 250 ms: %gx, want 1.5x", got)
	}
	holdKey(tt, 0, ui.KeyBracketRight, 3*time.Second)
	if got := a.playSpeed(); got != maxSpeed {
		t.Fatalf("加速 held 3 s: %gx, want the ceiling %gx", got, maxSpeed)
	}
	holdKey(tt, 0, ui.KeyBracketLeft, 3*time.Second)
	if got := a.playSpeed(); got != minSpeed {
		t.Fatalf("减速 held 3 s: %gx, want the floor %gx", got, minSpeed)
	}
}

// #1042: a key that switches something, held, switches it once.
func TestShortcutRepeat1042HeldSwitchRunsOnce(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 2)}})
	tt := newTesterSized(a, 400, 300)
	tt.Frame()
	holdKey(tt, 0, ui.KeyJ, time.Second)
	if !a.clear {
		t.Fatal("清屏 held 1 s: switched back off by its repeats")
	}
	holdKey(tt, 0, ui.KeyK, time.Second)
	if !a.autoNext {
		t.Fatal("自动连播 held 1 s: switched back off by its repeats")
	}
}
