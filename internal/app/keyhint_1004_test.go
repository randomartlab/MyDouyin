package app

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// hintApp is 推荐 with three videos, the settings in file.
func hintApp(t *testing.T, file string) (*app, *ui.Tester) {
	t.Helper()
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	a.loadSettings(file)
	tt := newTester(a)
	tt.Frame()
	return a, tt
}

// holdSlash holds / down, from the press on.
func holdSlash(tt *ui.Tester) {
	tt.KeyDown(ui.KeySlash)
	tt.Frame()
}

// holdQuestion holds ? down long enough to repeat, as the Tester holds a
// key with Shift: its KeyDown takes no modifiers.
func holdQuestion(tt *ui.Tester) {
	tt.KeyRepeat(ui.Shift, ui.KeySlash)
	tt.Frame()
}

func releaseHint(tt *ui.Tester) {
	tt.KeyUp(ui.KeySlash)
	tt.Frame()
}

// shows reports whether the last frame shows exactly text.
func shows(tt *ui.Tester, text string) bool { return slices.Contains(tt.Texts(), text) }

// #1004: ? held past keyHintHold puts each control's keys beside it, as
// bound now, and none for a control whose action has no key; let go of,
// they go and 设置 stays shut.
func TestKeyHint1004HoldShowsLiveBadges(t *testing.T) {
	t.Parallel()
	a, tt := hintApp(t, filepath.Join(t.TempDir(), "settings.json"))
	a.bindKey(actLike, keyCombo{ui.Alt, ui.KeyQ})
	a.keyRec = &keyRecording{id: actCollect, other: actNone}
	a.recordKey(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyBackspace}) // 收藏 left without a key
	likeKey := keyBadgeLabel([]keyCombo{{ui.Alt, ui.KeyQ}})

	holdSlash(tt)
	tt.Advance(keyHintHold / 2)
	tt.Frame()
	if a.keyHint.shown || shows(tt, likeKey) || tt.HasText("快捷键提示") {
		t.Fatal("hints show before keyHintHold")
	}
	tt.Advance(keyHintHold)
	tt.Frame()
	for _, want := range []string{likeKey, "X", "F", "空格", "B", "H", "Y", modeKeysName, keyBadgeLabel(a.bound(actFocusSearch).combos), "快捷键提示", "↑ / W", "↓ / S", "编辑快捷键"} {
		if !shows(tt, want) {
			t.Errorf("held: no %q among %q", want, tt.Texts())
		}
	}
	if shows(tt, "Z") || shows(tt, "C") || shows(tt, "未设置") {
		t.Errorf("held: a badge for an old or cleared key among %q", tt.Texts())
	}

	releaseHint(tt)
	if a.keyHint.shown || shows(tt, likeKey) || tt.HasText("快捷键提示") || a.settingsOpen {
		t.Fatalf("let go of: hints %v, settings open %v", a.keyHint.shown, a.settingsOpen)
	}

	holdQuestion(tt)
	if !a.keyHint.shown || !shows(tt, likeKey) || !shows(tt, "编辑快捷键") {
		t.Fatalf("? held: hints %v among %q", a.keyHint.shown, tt.Texts())
	}
	releaseHint(tt)
	if a.keyHint.shown || shows(tt, likeKey) || a.settingsOpen {
		t.Fatalf("? let go of: hints %v, settings open %v", a.keyHint.shown, a.settingsOpen)
	}
}

// #1004: the badges follow 快捷键 as it changes, #1005's 分离 among them.
func TestKeyHint1004FollowsSplitPreset(t *testing.T) {
	t.Parallel()
	a, tt := hintApp(t, filepath.Join(t.TempDir(), "settings.json"))
	a.applyKeyPreset(presetSplit)
	holdSlash(tt) // / as well as ?, by default
	tt.Advance(keyHintHold)
	tt.Frame()
	for _, want := range []string{"W", "S", "A", "D", "↑ / Shift+=", "→ / ]"} {
		if !shows(tt, want) {
			t.Errorf("分离 held: no %q among %q", want, tt.Texts())
		}
	}
	if shows(tt, "↑ / W") {
		t.Errorf("分离 held: the default 上一个 still shows")
	}
	releaseHint(tt)
}

// #1004: ? pressed and let go of at once, or 编辑快捷键 on the card, opens
// 设置 → 快捷键, and no hints show.
func TestKeyHint1004TapAndEditOpenSettings(t *testing.T) {
	t.Parallel()
	a, tt := hintApp(t, filepath.Join(t.TempDir(), "settings.json"))
	tt.Key(ui.Shift, ui.KeySlash)
	tt.Frame()
	if !a.settingsOpen || a.settingsPage != settingsKeys || a.keyHint.shown {
		t.Fatalf("? tapped: settings open %v on %d, hints %v", a.settingsOpen, a.settingsPage, a.keyHint.shown)
	}

	b, btt := hintApp(t, filepath.Join(t.TempDir(), "settings.json"))
	holdQuestion(btt)
	if err := btt.Click("编辑快捷键"); err != nil {
		t.Fatal(err)
	}
	btt.Frame()
	if !b.settingsOpen || b.settingsPage != settingsKeys {
		t.Fatalf("编辑快捷键: settings open %v on %d", b.settingsOpen, b.settingsPage)
	}
	releaseHint(btt)
	if !b.settingsOpen || b.keyHint.shown {
		t.Fatalf("let go of over 设置: open %v, hints %v", b.settingsOpen, b.keyHint.shown)
	}
}

// #1004: in a text field / and ? type themselves, held or not.
func TestKeyHint1004TextFieldKeepsKeys(t *testing.T) {
	t.Parallel()
	a, tt := hintApp(t, filepath.Join(t.TempDir(), "settings.json"))
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.TypeKey(0, ui.KeySlash, "/")
	tt.TypeKey(ui.Shift, ui.KeySlash, "?")
	tt.Frame()
	holdSlash(tt)
	tt.Type("/")
	tt.Advance(time.Second)
	tt.Frame()
	releaseHint(tt)
	holdQuestion(tt)
	tt.Type("?")
	tt.Advance(time.Second)
	tt.Frame()
	if a.query != "/?/?" || a.keyHint.shown || !a.keyHint.downAt.IsZero() || a.settingsOpen {
		t.Fatalf("typing: query %q, hints %v (down %v), settings open %v", a.query, a.keyHint.shown, a.keyHint.downAt, a.settingsOpen)
	}
	releaseHint(tt)
	if a.settingsOpen {
		t.Fatal("let go of in the search box opened 设置")
	}
}

// #1004: turned off in 设置 → 快捷键, holding ? shows nothing and a tap
// opens 设置 → 快捷键 as before; the switch and the trigger read back.
func TestKeyHint1004OffAndPersist(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a, tt := hintApp(t, file)
	a.openSettings(settingsKeys)
	tt.Frame()
	if err := tt.Click("仅 ?"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.keyHintTrigger != keyHintQuestion {
		t.Fatalf("trigger %d", a.keyHintTrigger)
	}
	flushTestSettings(t, a)
	if next, _ := hintApp(t, file); next.keyHintTrigger != keyHintQuestion || next.keyHintsOff {
		t.Fatalf("仅 ? read back: trigger %d off %v", next.keyHintTrigger, next.keyHintsOff)
	}

	a.settingsOpen = false
	tt.Frame()
	holdSlash(tt) // / no longer shows them
	tt.Advance(keyHintHold * 2)
	tt.Frame()
	if a.keyHint.shown || a.settingsOpen {
		t.Fatalf("/ held with 仅 ?: hints %v, settings %v", a.keyHint.shown, a.settingsOpen)
	}
	releaseHint(tt)
	if a.settingsOpen {
		t.Fatal("/ let go of with 仅 ? opened 设置")
	}
	holdQuestion(tt)
	if !a.keyHint.shown || !shows(tt, "快捷键提示") {
		t.Fatal("? held with 仅 ?: no hints")
	}
	releaseHint(tt)

	a.openSettings(settingsKeys)
	tt.Frame()
	if err := tt.Click("界面快捷键提示浮层开关"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.keyHintsOff || shows(tt, "提示触发键") {
		t.Fatalf("switched off: off %v", a.keyHintsOff)
	}
	flushTestSettings(t, a)
	next, ntt := hintApp(t, file)
	if !next.keyHintsOff {
		t.Fatal("off did not read back")
	}
	holdQuestion(ntt)
	if next.keyHint.shown || shows(ntt, "快捷键提示") {
		t.Fatal("off: ? held shows hints")
	}
	releaseHint(ntt)
	next.settingsOpen = false // ? opened it, as before #1004
	ntt.Frame()
	holdSlash(ntt)
	ntt.Advance(keyHintHold * 2)
	ntt.Frame()
	if next.keyHint.shown || shows(ntt, "快捷键提示") {
		t.Fatal("off: / held shows hints")
	}
	releaseHint(ntt)
	if next.settingsOpen {
		t.Fatal("off: / opened 设置")
	}
	ntt.Key(ui.Shift, ui.KeySlash)
	ntt.Frame()
	if !next.settingsOpen || next.settingsPage != settingsKeys {
		t.Fatalf("off: ? tapped: settings open %v on %d", next.settingsOpen, next.settingsPage)
	}
}

// #1004: / bound to an action stays that action's, and shows no hints.
func TestKeyHint1004SlashBoundStaysAction(t *testing.T) {
	t.Parallel()
	a, tt := hintApp(t, filepath.Join(t.TempDir(), "settings.json"))
	a.bindKey(actClear, slashKey)
	tt.Key(0, ui.KeySlash)
	tt.Frame()
	if !a.clear || a.settingsOpen || a.keyHint.shown {
		t.Fatalf("/ bound to 清屏: clear %v, settings %v, hints %v", a.clear, a.settingsOpen, a.keyHint.shown)
	}
}
