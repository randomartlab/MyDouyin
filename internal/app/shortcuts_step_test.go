package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// #973: 上一个 / 下一个 are ↑ or W and ↓ or S by default, and each step the
// short videos.
func TestShortcut973DefaultsStep(t *testing.T) {
	t.Parallel()
	if d := resolveKeys(nil); d[actPrev].name != "↑  或  W" || d[actNext].name != "↓  或  S" {
		t.Fatalf("defaults: 上一个 %q 下一个 %q", d[actPrev].name, d[actNext].name)
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	tt := newTester(a)
	tt.Frame()
	p := a.cur()
	for _, step := range []struct {
		key  ui.Key
		want int
	}{{ui.KeyDown, 1}, {ui.KeyS, 2}, {ui.KeyUp, 1}, {ui.KeyW, 0}} {
		a.lastNav = time.Time{}
		tt.Key(0, step.key)
		tt.Frame()
		if p.idx != step.want {
			t.Fatalf("%v: at video %d; want %d", step.key, p.idx, step.want)
		}
	}
}

// #973: with ↑ / ↓ taken off 上一个 / 下一个, they can turn the volume up and
// down and no longer step, while W / S still do.
func TestShortcut973ArrowsToVolume(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}, volume: 0.5})
	a.bindKey(actPrev, keyCombo{0, ui.KeyW})
	a.bindKey(actNext, keyCombo{0, ui.KeyS})
	a.bindKey(actVolumeUp, keyCombo{0, ui.KeyUp})
	a.bindKey(actVolumeDown, keyCombo{0, ui.KeyDown})
	if a.bound(actVolumeUp).name != "↑" || a.bound(actPrev).name != "W" {
		t.Fatalf("增大音量 %q 上一个 %q", a.bound(actVolumeUp).name, a.bound(actPrev).name)
	}
	tt := newTester(a)
	tt.Frame()
	p := a.cur()

	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if p.idx != 0 || a.volume != 0.6 {
		t.Fatalf("↑: at video %d at volume %g; want 0 at 0.6", p.idx, a.volume)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if p.idx != 0 || a.volume != 0.4 {
		t.Fatalf("↓ twice: at video %d at volume %g; want 0 at 0.4", p.idx, a.volume)
	}
	tt.Key(0, ui.KeyS)
	tt.Frame()
	if p.idx != 1 {
		t.Fatalf("S: at video %d; want 1", p.idx)
	}
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyW)
	tt.Frame()
	if p.idx != 0 {
		t.Fatalf("W: at video %d; want 0", p.idx)
	}
}

// #973: binding ↑ to 增大音量 while 上一个 has it asks to 交换, as any key
// another action has does.
func TestShortcut973ConflictSwaps(t *testing.T) {
	t.Parallel()
	a := &app{}
	a.keyRec = &keyRecording{id: actVolumeUp, other: actNone}
	a.recordKey(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
	if a.keyRec == nil || a.keyRec.other != actPrev {
		t.Fatalf("↑ while recording 增大音量: %+v; want 交换 with 上一个", a.keyRec)
	}
	a.bindKey(actVolumeUp, a.keyRec.combo)
	if a.bound(actVolumeUp).name != "↑" || a.bound(actPrev).name != "W  或  Shift + =" {
		t.Fatalf("after 交换: 增大音量 %q 上一个 %q", a.bound(actVolumeUp).name, a.bound(actPrev).name)
	}
}

// #973: other keys step once bound, cleared keys do nothing, the settings
// read both back, and 恢复默认 brings ↑ / W and ↓ / S back.
func TestShortcut973RebindClearPersistReset(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	a.loadSettings(file)
	a.bindKey(actNext, keyCombo{ui.Alt, ui.KeyN})
	a.keyRec = &keyRecording{id: actPrev, other: actNone}
	a.recordKey(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyBackspace})
	if len(a.bound(actPrev).combos) != 0 || a.bound(actPrev).name != "未设置" {
		t.Fatalf("⌫ left 上一个 %q", a.bound(actPrev).name)
	}
	tt := newTester(a)
	tt.Frame()
	p := a.cur()
	for _, k := range []ui.Key{ui.KeyDown, ui.KeyS} {
		tt.Key(0, k)
		tt.Frame()
		if p.idx != 0 {
			t.Fatalf("%v after rebinding: at video %d; want 0", k, p.idx)
		}
	}
	tt.Key(ui.Alt, ui.KeyN)
	tt.Frame()
	if p.idx != 1 {
		t.Fatalf("Alt+N: at video %d; want 1", p.idx)
	}
	a.lastNav = time.Time{}
	for _, k := range []ui.Key{ui.KeyUp, ui.KeyW} {
		tt.Key(0, k)
		tt.Frame()
		if p.idx != 1 {
			t.Fatalf("%v with 上一个 cleared: at video %d; want 1", k, p.idx)
		}
	}

	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if next.bound(actNext).name != (keyCombo{ui.Alt, ui.KeyN}).label() || len(next.bound(actPrev).combos) != 0 {
		t.Fatalf("read back: 上一个 %q 下一个 %q (%v)", next.bound(actPrev).name, next.bound(actNext).name, next.keyOverrides)
	}
	next.resetKeys()
	if next.bound(actPrev).name != "↑  或  W" || next.bound(actNext).name != "↓  或  S" || next.keyOverrides != nil {
		t.Fatalf("恢复默认: 上一个 %q 下一个 %q overrides %v", next.bound(actPrev).name, next.bound(actNext).name, next.keyOverrides)
	}
}
