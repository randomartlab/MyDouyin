package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// presetApp is 推荐 with three videos at half volume, 设置 → 快捷键 open, and
// the settings in file.
func presetApp(t *testing.T, file string) (*app, *ui.Tester) {
	t.Helper()
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	a.loadSettings(file)
	a.volume = 0.5
	tt := newTester(a)
	a.openSettings(settingsKeys)
	tt.Frame()
	return a, tt
}

// pick clicks option of 「WASD 与方向键方案」 in 设置 → 快捷键.
func pick(t *testing.T, a *app, tt *ui.Tester, option string) {
	t.Helper()
	if !a.settingsOpen || a.settingsPage != settingsKeys {
		a.openSettings(settingsKeys)
		tt.Frame()
	}
	if err := tt.Click(option); err != nil {
		t.Fatalf("click %s: %v", option, err)
	}
	tt.Frame()
}

// #1005: 分离 binds W / S to 上一个 / 下一个, A / D to the seeks, ↑ / ↓ to
// the volume and ← / → to the speed, no key of them doing two things.
func TestShortcut1005SplitPresetKeys(t *testing.T) {
	t.Parallel()
	a, tt := presetApp(t, filepath.Join(t.TempDir(), "settings.json"))
	if a.keyPreset() != presetMerged || !tt.HasText("WASD 与 ↑↓←→ 同为切换视频与快退 / 快进") {
		t.Fatalf("first launch: preset %d", a.keyPreset())
	}
	pick(t, a, tt, "分离")
	if a.keyPreset() != presetSplit || !tt.HasText("W / S 切换视频，A / D 快退 / 快进（按住 D 倍速）；↑ / ↓ 调音量，← / → 调倍速") {
		t.Fatalf("after 分离: preset %d", a.keyPreset())
	}
	for id, want := range map[keyActionID]string{
		actPrev: "W", actNext: "S", actSeekBack: "A", actSeekForward: "D",
		actVolumeUp: "↑  或  Shift + =", actVolumeDown: "↓  或  Shift + -",
		actSpeedDown: "←  或  [", actSpeedUp: "→  或  ]",
	} {
		if got := a.bound(id).name; got != want {
			t.Errorf("%s: %q; want %q", keyActions[id].id, got, want)
		}
	}
	b := a.snapshotBindings()
	for _, id := range presetActs {
		for _, k := range b[id].combos {
			if owners := keyOwners(&b, id, actNone, k); len(owners) > 0 {
				t.Errorf("%s of %s also does %s", k.label(), keyActions[id].id, keyActions[owners[0]].id)
			}
		}
	}

	a.settingsOpen = false
	tt.Frame()
	p := a.cur()
	steps := []struct {
		key   ui.Key
		check func() bool
		want  string
	}{
		{ui.KeyS, func() bool { return p.idx == 1 }, "S steps to video 1"},
		{ui.KeyW, func() bool { return p.idx == 0 }, "W steps back to video 0"},
		{ui.KeyA, func() bool { return a.indicator.label == "快退" && p.idx == 0 }, "A seeks back"},
		{ui.KeyD, func() bool { return a.indicator.label == "快进" && p.idx == 0 }, "D seeks forward"},
		{ui.KeyUp, func() bool { return a.volume == 0.6 && p.idx == 0 }, "↑ turns the volume up"},
		{ui.KeyDown, func() bool { return a.volume == 0.5 && p.idx == 0 }, "↓ turns it down"},
		{ui.KeyRight, func() bool { return a.playSpeed() == 1.25 && a.indicator.label == "倍速" }, "→ speeds up"},
		{ui.KeyLeft, func() bool { return a.playSpeed() == 1 && a.indicator.label == "倍速" }, "← slows down"},
	}
	for _, s := range steps {
		a.lastNav, a.indicator = time.Time{}, indicator{}
		tt.Key(0, s.key)
		tt.Frame()
		if !s.check() {
			t.Fatalf("%s: at video %d, volume %g, speed %g, indicator %q", s.want, p.idx, a.volume, a.playSpeed(), a.indicator.label)
		}
	}
}

// #1005: after 分离 a key still changes alone, which 快捷键 then calls
// 自定义; the keys read back after a restart; 默认（合并） and 恢复默认 both
// bring the defaults back.
func TestShortcut1005PresetTweakPersistRestore(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a, tt := presetApp(t, file)
	pick(t, a, tt, "分离")
	a.bindKey(actVolumeUp, keyCombo{ui.Alt, ui.KeyUp})
	tt.Frame()
	if a.keyPreset() != presetCustom || a.bound(actVolumeUp).name != (keyCombo{ui.Alt, ui.KeyUp}).label() || !tt.HasText("已单独修改其中的键；选一个方案可整体重设") {
		t.Fatalf("one key changed: preset %d, 增大音量 %q", a.keyPreset(), a.bound(actVolumeUp).name)
	}
	if a.bound(actPrev).name != "W" || a.bound(actSpeedUp).name != "→  或  ]" {
		t.Fatalf("the rest of 分离 moved: 上一个 %q 加速 %q", a.bound(actPrev).name, a.bound(actSpeedUp).name)
	}

	flushTestSettings(t, a)
	next, ntt := presetApp(t, file)
	if next.keyPreset() != presetCustom || next.bound(actVolumeUp).name != (keyCombo{ui.Alt, ui.KeyUp}).label() || next.bound(actNext).name != "S" {
		t.Fatalf("read back: preset %d, 增大音量 %q 下一个 %q", next.keyPreset(), next.bound(actVolumeUp).name, next.bound(actNext).name)
	}
	pick(t, next, ntt, "分离")
	flushTestSettings(t, next)
	again := &app{}
	again.loadSettings(file)
	if again.keyPreset() != presetSplit {
		t.Fatalf("分离 read back as %d (%v)", again.keyPreset(), again.keyOverrides)
	}

	pick(t, next, ntt, "默认（合并）")
	if next.keyPreset() != presetMerged || next.bound(actPrev).name != "↑  或  W" || next.bound(actSeekBack).name != "←  或  A" ||
		next.bound(actVolumeUp).name != "Shift + =" || next.bound(actSpeedDown).name != "[" || next.keyOverrides != nil {
		t.Fatalf("默认（合并）: preset %d, 上一个 %q 后退 %q 增大音量 %q 减速 %q, overrides %v", next.keyPreset(),
			next.bound(actPrev).name, next.bound(actSeekBack).name, next.bound(actVolumeUp).name, next.bound(actSpeedDown).name, next.keyOverrides)
	}

	pick(t, next, ntt, "分离")
	if err := ntt.Click("恢复默认"); err != nil {
		t.Fatal(err)
	}
	ntt.Frame()
	if next.keyPreset() != presetMerged || next.keyOverrides != nil {
		t.Fatalf("恢复默认: preset %d, overrides %v", next.keyPreset(), next.keyOverrides)
	}
}

// #1005: a preset takes its keys from any other action bound to one, so
// that none does two things.
func TestShortcut1005PresetTakesKeysFromOthers(t *testing.T) {
	t.Parallel()
	a := &app{}
	a.bindKey(actLike, keyCombo{0, ui.KeyW}) // 交换: 上一个 is left ↑ alone
	a.bindKey(actClear, keyCombo{0, ui.KeyLeft})
	a.applyKeyPreset(presetSplit)
	if a.bound(actPrev).name != "W" || a.bound(actSpeedDown).name != "←  或  [" {
		t.Fatalf("分离: 上一个 %q 减速 %q", a.bound(actPrev).name, a.bound(actSpeedDown).name)
	}
	if len(a.bound(actLike).combos) != 0 {
		t.Fatalf("点赞 kept %q, which 分离 gives 上一个", a.bound(actLike).name)
	}
	if a.bound(actClear).name != "未设置" {
		t.Fatalf("清屏 kept %q, which 分离 gives 减速", a.bound(actClear).name)
	}
}
