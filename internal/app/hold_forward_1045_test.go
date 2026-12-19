package app

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

func (f *fakeHGVideoPlayer) rate() float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.speed
}

// #1045: unless set, holding → plays at 长按前进倍速 without seeking, as
// before, and a tap jumps a step.
func TestHoldForward1045DefaultBoosts(t *testing.T) {
	t.Parallel()
	a, tt, vp := biliSeekHarness(t)
	start := vp.Position()
	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(boostHoldDelay)
	tt.Frame()
	if !a.fwd.boosted || a.rate() != 2 || vp.rate() != 2 || vp.Position() != start || !tt.HasText("2 倍速播放中 ▸▸") {
		t.Fatalf("→ held: boosted %v rate %g player %g at %v; texts %q", a.fwd.boosted, a.rate(), vp.rate(), vp.Position(), tt.Texts())
	}
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if a.fwd.boosted || a.rate() != 1 || vp.rate() != 1 || vp.Position() != start {
		t.Fatalf("→ let go of: boosted %v rate %g player %g at %v", a.fwd.boosted, a.rate(), vp.rate(), vp.Position())
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	if vp.Position() != start+5*time.Second {
		t.Fatalf("→ tapped: at %v; want %v", vp.Position(), start+5*time.Second)
	}
}

// #1045: with 长按前进键行为 on 连续快进, holding → jumps 快进 / 快退步进 a
// backEvery apart, as holding ← does backward, at the speed it played at;
// letting go adds no step of its own, and a tap still jumps one.
func TestHoldForward1045SeekMode(t *testing.T) {
	t.Parallel()
	a, tt, vp := biliSeekHarness(t)
	a.holdForward, a.seekStepSec = holdSeek, 10
	a.setSpeed(modeBili, 1.5)
	tt.Frame()
	start := vp.Position()

	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(boostHoldDelay - time.Millisecond)
	if vp.Position() != start || a.fwd.boosted {
		t.Fatalf("before the hold delay: at %v, boosted %v", vp.Position(), a.fwd.boosted)
	}
	tt.Advance(time.Millisecond)
	tt.Frame()
	if vp.Position() != start+10*time.Second || a.fwd.boosted || a.rate() != 1.5 || vp.rate() != 1.5 || !tt.HasText("+10秒") || tt.HasText("2 倍速播放中 ▸▸") {
		t.Fatalf("held past the delay: at %v boosted %v rate %g player %g; texts %q", vp.Position(), a.fwd.boosted, a.rate(), vp.rate(), tt.Texts())
	}
	for i := 2; i <= 3; i++ {
		tt.Advance(backEvery + 5*time.Millisecond) // a timer fires a millisecond after the frame arming it at the soonest
		if want := start + time.Duration(i)*10*time.Second; vp.Position() != want {
			t.Fatalf("held %d steps: at %v; want %v; seeks %v", i, vp.Position(), want, vp.seekLog())
		}
	}
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	tt.Advance(time.Second)
	if vp.Position() != start+30*time.Second || a.fwd.held || a.rate() != 1.5 || vp.rate() != 1.5 {
		t.Fatalf("let go of: at %v held %v rate %g player %g; want 3 steps at 1.5x", vp.Position(), a.fwd.held, a.rate(), vp.rate())
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	if vp.Position() != start+40*time.Second {
		t.Fatalf("→ tapped: at %v; want one more step", vp.Position())
	}
}

// #1045: 按住临时倍速播放 has no key until one is bound in 设置 → 快捷键 →
// 播放, where a key another action has asks to 交换. Bound, holding it plays
// at 长按前进倍速 at once and letting go goes back to the speed before,
// whatever 长按前进键行为 says; Backspace and 恢复默认 leave it without a key.
func TestBoostHold1045Key(t *testing.T) {
	t.Parallel()
	a, tt, vp := biliSeekHarness(t)
	if len(a.bound(actBoostHold).combos) != 0 {
		t.Fatalf("按住临时倍速播放 bound by default to %q", a.bound(actBoostHold).name)
	}

	a.openSettings(settingsKeys)
	tt.Frame()
	tvClickScrolled(t, a, tt, "修改按住临时倍速播放的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if !tt.HasText("→ 已用于「快进一个步进，按住临时倍速播放或连续快进」，交换后它改用 未设置") {
		t.Fatalf("→ while recording: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(a.bound(actBoostHold).combos) != 0 || a.bound(actSeekForward).combos[0] != (keyCombo{0, ui.KeyRight}) {
		t.Fatalf("Esc at 交换: boost %q, forward %q", a.bound(actBoostHold).name, a.bound(actSeekForward).name)
	}
	tvClickScrolled(t, a, tt, "修改按住临时倍速播放的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyU)
	tt.Frame()
	if a.bound(actBoostHold).name != "U" {
		t.Fatalf("U recorded: %q", a.bound(actBoostHold).name)
	}
	a.settingsOpen = false
	tt.Frame()

	a.setBoostRate(3)
	a.setSpeed(modeBili, 1.5)
	tt.Frame()
	for _, mode := range []holdForward{holdBoost, holdSeek} {
		a.holdForward = mode
		start := vp.Position()
		tt.KeyDown(ui.KeyU)
		tt.Frame()
		if !a.fwd.boosted || a.rate() != 3 || vp.rate() != 3 || !tt.HasText("3 倍速播放中 ▸▸") {
			t.Fatalf("%s, U held: boosted %v rate %g player %g; texts %q", holdForwardLabels[mode], a.fwd.boosted, a.rate(), vp.rate(), tt.Texts())
		}
		tt.Advance(time.Second)
		if !a.fwd.boosted || vp.Position() != start {
			t.Fatalf("%s, U held a second: boosted %v at %v; want no seek", holdForwardLabels[mode], a.fwd.boosted, vp.Position())
		}
		tt.KeyUp(ui.KeyU)
		tt.Frame()
		if a.fwd.boosted || a.rate() != 1.5 || vp.rate() != 1.5 || tt.HasText("3 倍速播放中 ▸▸") || vp.Position() != start {
			t.Fatalf("%s, U let go of: boosted %v rate %g player %g at %v", holdForwardLabels[mode], a.fwd.boosted, a.rate(), vp.rate(), vp.Position())
		}
	}

	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.bound(actBoostHold).name != "U" {
		t.Fatalf("read back: %q", next.bound(actBoostHold).name)
	}

	a.openSettings(settingsKeys)
	tt.Frame()
	tvClickScrolled(t, a, tt, "修改按住临时倍速播放的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if len(a.bound(actBoostHold).combos) != 0 {
		t.Fatalf("Backspace: %q", a.bound(actBoostHold).name)
	}
	a.bindKey(actBoostHold, keyCombo{0, ui.KeyU})
	tt.Frame()
	tvClickScrolled(t, a, tt, "恢复默认")
	tt.Frame()
	a.settingsOpen = false
	tt.Frame()
	if len(a.bound(actBoostHold).combos) != 0 {
		t.Fatalf("恢复默认: %q", a.bound(actBoostHold).name)
	}
	tt.KeyDown(ui.KeyU)
	tt.Frame()
	if a.fwd.boosted || a.rate() != 1.5 {
		t.Fatalf("U after 恢复默认: boosted %v rate %g", a.fwd.boosted, a.rate())
	}
	tt.KeyUp(ui.KeyU)
}

// #1045: 长按前进键行为 sits in 设置 → 播放与弹幕 beside 长按前进倍速 and
// keeps in settings.json, 临时倍速播放 saving nothing.
func TestHoldForward1045Setting(t *testing.T) {
	t.Parallel()
	a := settingsApp(t, `{}`)
	if a.holdForward != holdBoost {
		t.Fatalf("default: %s", holdForwardLabels[a.holdForward])
	}
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	saved := func() (json.RawMessage, bool) {
		t.Helper()
		flushTestSettings(t, a)
		raw, err := os.ReadFile(a.settingsFile)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		v, ok := doc["holdForward"]
		return v, ok
	}
	tvClickScrolled(t, a, tt, "连续快进")
	tt.Frame()
	if v, _ := saved(); a.holdForward != holdSeek || string(v) != `"seek"` {
		t.Fatalf("连续快进 picked: %s, saved %s", holdForwardLabels[a.holdForward], v)
	}
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.holdForward != holdSeek {
		t.Fatalf("read back: %s", holdForwardLabels[next.holdForward])
	}
	tvClickScrolled(t, a, tt, "临时倍速播放")
	tt.Frame()
	if v, ok := saved(); a.holdForward != holdBoost || ok {
		t.Fatalf("临时倍速播放 picked: %s, saved %s", holdForwardLabels[a.holdForward], v)
	}
}

// #1045: the B 站 video window's → follows 长按前进键行为 too, and its
// 按住临时倍速播放 key boosts that window alone.
func TestHoldForward1045BiliWindow(t *testing.T) {
	t.Parallel()
	a, main, _ := newBiliTestApp(t, &stubBiliService{})
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	a.biliOpenVideo(bili.Video{AID: 1, BVID: "BV1hold00001", CID: 11, Title: "独立窗口长按"})
	bw := a.bili.windows[0]
	child := newBiliWinTester(bw, 1180, 720)
	child.Frame()
	waitMultiWin(t, a, []*ui.Tester{main, child}, "window playing", func() bool { return bw.player != nil && bw.player.pl.vp != nil })
	vp := bw.player.pl.vp.(*fakeHGVideoPlayer)
	vp.setPos(time.Minute)
	a.holdForward, a.seekStepSec = holdSeek, 4

	child.KeyDown(ui.KeyRight)
	child.Frame()
	child.Advance(boostHoldDelay)
	child.Advance(backEvery + 5*time.Millisecond)
	child.KeyUp(ui.KeyRight)
	child.Frame()
	if vp.Position() != time.Minute+8*time.Second || bw.rate() != 1 || !child.HasText("+4秒") {
		t.Fatalf("→ held two steps in the window: at %v rate %g; texts %q", vp.Position(), bw.rate(), child.Texts())
	}

	a.bindKey(actBoostHold, keyCombo{0, ui.KeyU})
	child.KeyDown(ui.KeyU)
	child.Frame()
	if bw.rate() != 2 || a.rate() != 1 {
		t.Fatalf("U held in the window: window %g, main %g", bw.rate(), a.rate())
	}
	child.KeyUp(ui.KeyU)
	child.Frame()
	if bw.rate() != 1 || vp.Position() != time.Minute+8*time.Second {
		t.Fatalf("U let go of in the window: %g at %v", bw.rate(), vp.Position())
	}
}
