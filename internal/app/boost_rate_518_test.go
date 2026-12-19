package app

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestBoostRateDefaultAndPersistence(t *testing.T) {
	t.Parallel()

	// Zero-value app defaults to 2x without loading settings.
	if got := (&app{}).boostRateValue(); got != 2 {
		t.Fatalf("zero-value boostRateValue() = %g, want 2", got)
	}

	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"futureKey":"keep-me"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if got := a.boostRateValue(); got != 2 {
		t.Fatalf("default boostRateValue() = %g, want 2", got)
	}

	a.openSettings(settingsWatch)
	tt := newTester(a)
	tt.Frame()

	type boostCase struct {
		label string
		want  float64
	}
	cases := []boostCase{{"1.5x", 1.5}, {"3x", 3}}
	if maxSpeed >= 4 { // no 4x on Windows (#1043)
		cases = append(cases, boostCase{"4x", 4})
	}
	for _, tc := range cases {
		tvClickScrolled(t, a, tt, tc.label)
		tt.Frame()
		if got := a.boostRateValue(); got != tc.want {
			t.Fatalf("after clicking %s: boostRateValue() = %g, want %g", tc.label, got, tc.want)
		}
		flushTestSettings(t, a)

		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal settings.json: %v\n%s", err, raw)
		}
		if string(doc["futureKey"]) != `"keep-me"` {
			t.Fatalf("unknown key lost on save: %s", raw)
		}
		var persisted float64
		if err := json.Unmarshal(doc["boostRate"], &persisted); err != nil || persisted != tc.want {
			t.Fatalf("persisted boostRate = %s (%v), want %g", doc["boostRate"], err, tc.want)
		}

		reloaded := &app{}
		reloaded.loadSettings(file)
		if got := reloaded.boostRateValue(); got != tc.want {
			t.Fatalf("reloaded boostRateValue() = %g, want %g", got, tc.want)
		}
	}

	// Selecting default 2x omits boostRate while preserving unknown fields.
	tvClickScrolled(t, a, tt, "2x")
	tt.Frame()
	flushTestSettings(t, a)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if _, exists := doc["boostRate"]; exists {
		t.Fatalf("expected default boostRate omitted from settings.json: %s", raw)
	}
	if string(doc["futureKey"]) != `"keep-me"` {
		t.Fatalf("unknown key lost when resetting boostRate to default: %s", raw)
	}

	// Invalid / unsupported values fall back to default 2x.
	for _, payload := range []string{`{"boostRate":0}`, `{"boostRate":-1.5}`, `{"boostRate":7}`} {
		if err := os.WriteFile(file, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		next := &app{}
		next.loadSettings(file)
		if got := next.boostRateValue(); got != 2 {
			t.Fatalf("loadSettings(%s): boostRateValue() = %g, want 2", payload, got)
		}
	}
}

func TestBoostRateDouyinHoldAndRelease(t *testing.T) {
	t.Parallel()
	a, tt, s := newPlayingShortVideo(t)

	// Default 2x boost over 1.5x normal speed.
	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(boostHoldDelay)
	tt.Frame()
	if !a.fwd.boosted || a.rate() != 2 || math.Float64frombits(a.speedBits.Load()) != 2 || !tt.HasText("2 倍速播放中 ▸▸") {
		t.Fatalf("default hold: boosted=%v rate=%gx bits=%g texts=%q", a.fwd.boosted, a.rate(), math.Float64frombits(a.speedBits.Load()), tt.Texts())
	}
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if a.fwd.boosted || a.rate() != 1.5 || math.Float64frombits(a.speedBits.Load()) != 1.5 || s.seeking || tt.HasText("2 倍速播放中 ▸▸") {
		t.Fatalf("default release: boosted=%v rate=%gx seeking=%v", a.fwd.boosted, a.rate(), s.seeking)
	}

	// Custom 3x boost over both 1.5x and 2x normal speed (#518).
	a.setBoostRate(3)
	for _, normal := range []float64{1.5, 2} {
		a.setSpeed(modeDouyin, normal)
		s.seeking, s.seekTarget = false, 0
		tt.Frame()

		tt.KeyDown(ui.KeyRight)
		tt.Frame()
		tt.Advance(boostHoldDelay)
		tt.Frame()
		if !a.fwd.boosted || a.rate() != 3 || a.rateOf(modeDouyin) != 3 || math.Float64frombits(a.speedBits.Load()) != 3 || !tt.HasText("3 倍速播放中 ▸▸") {
			t.Fatalf("normal=%gx hold at 3x: boosted=%v rate=%gx bits=%g texts=%q", normal, a.fwd.boosted, a.rate(), math.Float64frombits(a.speedBits.Load()), tt.Texts())
		}

		// Updating boost rate while held syncs the player and badge immediately.
		if normal == 2 {
			a.setBoostRate(4)
			tt.Frame()
			if a.rate() != 4 || math.Float64frombits(a.speedBits.Load()) != 4 || !tt.HasText("4 倍速播放中 ▸▸") {
				t.Fatalf("mid-hold switch to 4x: rate=%gx bits=%g texts=%q", a.rate(), math.Float64frombits(a.speedBits.Load()), tt.Texts())
			}
			a.setBoostRate(3)
			tt.Frame()
		}

		tt.KeyUp(ui.KeyRight)
		tt.Frame()
		if a.fwd.boosted || a.rate() != normal || math.Float64frombits(a.speedBits.Load()) != normal || s.seeking || tt.HasText("3 倍速播放中 ▸▸") {
			t.Fatalf("normal=%gx release: boosted=%v rate=%gx bits=%g seeking=%v", normal, a.fwd.boosted, a.rate(), math.Float64frombits(a.speedBits.Load()), s.seeking)
		}
	}
}

func TestBiliPausedForwardResumes(t *testing.T) {
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	bp := a.bili.player
	waitUntil(t, a, tt, "video ready", func() bool { return bp.pl.vp != nil && !bp.loading })
	tt.KeyDown(ui.KeySpace)
	tt.Frame()
	tt.KeyUp(ui.KeySpace)
	tt.Frame()
	if !bp.paused {
		t.Fatal("space did not pause")
	}
	start := bp.currentPos()
	tt.KeyDown(ui.KeyRight)
	tt.Advance(boostHoldDelay)
	if bp.paused || !bp.pl.vp.Playing() || a.rate() != 2 || bp.currentPos() != start {
		t.Fatalf("hold: playing=%v rate=%g position=%v", bp.pl.vp.Playing(), a.rate(), bp.currentPos())
	}
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if bp.paused || !bp.pl.vp.Playing() || a.rate() != 1 || bp.currentPos() != start {
		t.Fatalf("release: playing=%v rate=%g position=%v", bp.pl.vp.Playing(), a.rate(), bp.currentPos())
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	if bp.paused || !bp.pl.vp.Playing() || bp.currentPos() != start+5*time.Second || !tt.HasText("+5秒") {
		t.Fatalf("tap: playing=%v position=%v", bp.pl.vp.Playing(), bp.currentPos())
	}
}

func TestBoostRateBilibiliHoldAndRelease(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	bp := a.bili.player
	if bp == nil {
		t.Fatal("expected active biliPlayer")
	}
	vp := &fakeHGVideoPlayer{dur: time.Minute}
	bp.pl.vp = vp

	vpSpeed := func() float64 {
		vp.mu.Lock()
		defer vp.mu.Unlock()
		return vp.speed
	}

	// Pick 3x in 设置 → 播放 while normal Bilibili playback speed is 2x.
	a.setSpeed(modeBili, 2)
	a.openSettings(settingsWatch)
	tt.Frame()
	tvClickScrolled(t, a, tt, "3x")
	tt.Frame()
	a.settingsOpen = false
	tt.Frame()

	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(boostHoldDelay)
	tt.Frame()
	if !a.fwd.boosted || a.rate() != 3 || a.rateOf(modeBili) != 3 || vpSpeed() != 3 || !tt.HasText("3 倍速播放中 ▸▸") {
		t.Fatalf("bili 3x hold: boosted=%v rate=%gx rateOf=%gx vp=%gx texts=%q", a.fwd.boosted, a.rate(), a.rateOf(modeBili), vpSpeed(), tt.Texts())
	}

	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if a.fwd.boosted || a.rate() != 2 || a.rateOf(modeBili) != 2 || vpSpeed() != 2 || tt.HasText("3 倍速播放中 ▸▸") {
		t.Fatalf("bili release to 2x: boosted=%v rate=%gx rateOf=%gx vp=%gx", a.fwd.boosted, a.rate(), a.rateOf(modeBili), vpSpeed())
	}

	// 1.5x boost over 1x normal speed.
	a.setSpeed(modeBili, 1)
	a.setBoostRate(1.5)
	tt.Frame()

	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(boostHoldDelay)
	tt.Frame()
	if !a.fwd.boosted || a.rateOf(modeBili) != 1.5 || vpSpeed() != 1.5 || !tt.HasText("1.5 倍速播放中 ▸▸") {
		t.Fatalf("bili 1.5x hold: boosted=%v rateOf=%gx vp=%gx texts=%q", a.fwd.boosted, a.rateOf(modeBili), vpSpeed(), tt.Texts())
	}
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if a.fwd.boosted || a.rateOf(modeBili) != 1 || vpSpeed() != 1 || tt.HasText("1.5 倍速播放中 ▸▸") {
		t.Fatalf("bili release to 1x: boosted=%v rateOf=%gx vp=%gx", a.fwd.boosted, a.rateOf(modeBili), vpSpeed())
	}
}

func TestBoostRateEnglishBadgeAndSettings(t *testing.T) {
	defer setUILang("")
	setUILang(langEnglish)

	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.openSettings(settingsWatch)
	tt := newTester(a)
	tt.Frame()
	if !tt.HasText("Hold-forward speed") {
		t.Fatalf("English settings missing Hold-forward speed: %q", tt.Texts())
	}

	vp := &fakeHGVideoPlayer{dur: time.Minute}
	bp := &biliPlayer{pl: players{vp: vp}}
	a.mode, a.bili = modeBili, &biliApp{player: bp}
	stage := ui.NewTester(func(c *ui.Context) { a.biliStage(c, a.bili, bp, false) }, 800, 450)
	a.fwd.boosted = true

	for _, tc := range []struct {
		rate float64
		want string
	}{
		{1.5, "Playing at 1.5× ▸▸"},
		{2, "Playing at 2× ▸▸"},
		{2.5, "Playing at 2.5× ▸▸"},
		{3, "Playing at 3× ▸▸"},
		{4, "Playing at 4× ▸▸"},
	} {
		a.setBoostRate(tc.rate)
		stage.Frame()
		if !stage.HasText(tc.want) {
			t.Fatalf("English boost badge for %gx: want %q, texts=%q", tc.rate, tc.want, stage.Texts())
		}
	}
}
