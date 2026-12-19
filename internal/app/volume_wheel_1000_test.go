package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// openVolumePopup hovers 推荐's speaker until its slider panel is open and
// returns the panel's box.
func openVolumePopup(t *testing.T, a *app, tt *ui.Tester) ui.Rect {
	t.Helper()
	tt.Frame()
	b, ok := tt.Find("静音")
	if !ok {
		t.Fatalf("no speaker: %q", tt.Texts())
	}
	tt.Move(b.X+b.W/2, b.Y+b.H/2)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("音量大小"); !ok || !a.volumeOpen || a.volumeRect.W == 0 {
		t.Fatalf("hovering the speaker did not open its slider: %q", tt.Texts())
	}
	return a.volumeRect
}

// #1000: anywhere over the speaker's open slider panel, the reading, the
// slider and the panel's own background, the wheel turns the sound and
// never reaches the picture under it to step to another video.
func TestVolumePopup1000WheelTurnsSoundNotVideo(t *testing.T) {
	t.Parallel()
	a, tt := wheelFeedApp(t)
	a.setVolume(0.5, false)
	panel := openVolumePopup(t, a, tt)
	slider, _ := tt.Find("音量大小")
	reading, ok := tt.Find("50")
	if !ok {
		t.Fatalf("no 50 reading in the panel: %q", tt.Texts())
	}
	want := 0.5
	for _, at := range []struct {
		name   string
		x, y   float32
		dy     float32
		change float64
	}{
		{"the slider, up", slider.X + slider.W/2, slider.Y + slider.H/2, -120, 0.1},
		{"the reading, down", reading.X + reading.W/2, reading.Y + reading.H/2, 120, -0.1},
		{"the panel's top edge, down", panel.X + panel.W/2, panel.Y + 2, 120, -0.1},
		{"the panel's bottom edge, up", panel.X + panel.W/2, panel.Y + panel.H - 2, -120, 0.1},
	} {
		tt.Wheel(at.x, at.y, 0, at.dy)
		tt.Frame()
		want += at.change
		if a.cur().idx != 0 || !zoomIs(float32(a.volume), float32(want)) || !a.volumeOpen {
			t.Fatalf("wheel over %s: video %d, volume %v, open %v; want video 0 at %v, still open", at.name, a.cur().idx, a.volume, a.volumeOpen, want)
		}
	}
}

// #1000: YouTube's own volume panel turns the sound under the wheel, as its
// speaker does, by 滚轮音量步进.
func TestYouTubeVolumePanel1000Wheel(t *testing.T) {
	t.Parallel()
	a, tt, _ := ytPlayerHarness(t, filepath.Join(t.TempDir(), "settings.json"), nil, nil)
	ytOpenAndWait(t, a, tt, "first")
	a.wheelStepPct = 5
	a.setVolume(0.5, false)
	tt.Move(400, 300)
	tt.Frame()
	b, ok := tt.Find("音量")
	if !ok {
		t.Fatalf("no speaker: %q", tt.Texts())
	}
	tt.Wheel(b.X+b.W/2, b.Y+b.H/2, 0, -120)
	tt.Frame()
	if !zoomIs(float32(a.volume), 0.55) {
		t.Fatalf("wheel up over the speaker: volume %v; want 0.55", a.volume)
	}
	tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
	tt.Frame()
	slider, ok := tt.Find("音量大小")
	if !ok || !a.yt.player.volumeOpen {
		t.Fatalf("clicking the speaker did not open its panel: %q", tt.Texts())
	}
	reading, _ := tt.Find("音量 55%")
	for _, at := range []struct {
		name string
		x, y float32
		want float64
	}{
		{"the slider", slider.X + slider.W/2, slider.Y + slider.H/2, 0.5},
		{"the reading", reading.X + 4, reading.Y + reading.H/2, 0.45},
	} {
		tt.Wheel(at.x, at.y, 0, 120)
		tt.Frame()
		if !zoomIs(float32(a.volume), float32(at.want)) || !a.yt.player.volumeOpen {
			t.Fatalf("wheel down over %s: volume %v, open %v; want %v, still open", at.name, a.volume, a.yt.player.volumeOpen, at.want)
		}
	}
}

// #1000: 滚轮音量步进 is how far a notch turns the sound over the speaker,
// its slider panel and, with 播放画面鼠标滚轮 on 调节音量, the picture
// (#972); the volume keys keep their own 音量步进.
func TestWheelVolumeStep1000ApartFromTheKeys(t *testing.T) {
	t.Parallel()
	e := newStageWheelEnv(t, stageWheelVolume)
	a, tt := e.a, e.tt
	a.volumeStepPct, a.wheelStepPct = 3, 7
	step := func(name string, do func(), want float64) {
		t.Helper()
		do()
		tt.Frame()
		if !zoomIs(float32(a.volume), float32(want)) || a.cur().idx != 0 {
			t.Fatalf("%s: volume %v, video %d; want %v on video 0", name, a.volume, a.cur().idx, want)
		}
	}
	step("wheel up over the picture", func() { tt.Wheel(e.left, e.y, 0, -120) }, 0.57)
	step("volume up key", func() { tt.Key(ui.Shift, ui.KeyEqual) }, 0.60)
	panel := openVolumePopup(t, a, tt)
	b, _ := tt.Find("静音")
	step("wheel down over the speaker", func() { tt.Wheel(b.X+b.W/2, b.Y+b.H/2, 0, 120) }, 0.53)
	step("wheel down over the panel", func() { tt.Wheel(panel.X+panel.W/2, panel.Y+2, 0, 120) }, 0.46)
	step("volume down key", func() { tt.Key(ui.Shift, ui.KeyMinus) }, 0.43)
}

// #1000: 滚轮音量步进 is set in 设置 → 播放与弹幕 beside 音量步进 and kept in
// settings.json apart from it; with none saved it is 10%, the wheel's step
// before it could be set, and it stays within 1–25%.
func TestWheelVolumeStep1000Setting(t *testing.T) {
	t.Parallel()
	a := settingsApp(t, `{}`)
	if a.wheelVolumeStep() != 10 {
		t.Fatalf("default wheel step %d; want 10", a.wheelVolumeStep())
	}
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	if !tt.HasText("滚轮音量步进") {
		t.Fatalf("no 滚轮音量步进 row: %q", tt.Texts())
	}
	tvClickScrolled(t, a, tt, "鼠标滚轮音量步进")
	tt.Key(0, ui.KeyHome)
	tt.Frame()
	if a.wheelVolumeStep() != 1 || a.volumeStep() != 10 {
		t.Fatalf("Home on the wheel step's slider: wheel %d, keys %d; want 1 and 10", a.wheelVolumeStep(), a.volumeStep())
	}
	for range 5 {
		tt.Key(0, ui.KeyRight)
	}
	tt.Frame()
	if a.wheelVolumeStep() != 6 || !tt.HasText("6%") {
		t.Fatalf("five steps right: wheel step %d; %q", a.wheelVolumeStep(), tt.Texts())
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.wheelVolumeStep() != 6 || next.volumeStep() != 10 {
		t.Fatalf("reloaded: wheel step %d, key step %d; want 6 and 10", next.wheelVolumeStep(), next.volumeStep())
	}

	for _, tc := range []struct{ raw, want int }{{-1, 1}, {0, 10}, {26, 25}, {7, 7}} {
		file := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(file, []byte(fmt.Sprintf(`{"wheelVolumeStepPct":%d,"volumeStepPercent":3}`, tc.raw)), 0o600); err != nil {
			t.Fatal(err)
		}
		b := &app{}
		b.loadSettings(file)
		if got := b.current(); got.WheelVolumeStepPct != tc.want || got.VolumeStepPercent != 3 {
			t.Errorf("saved wheel step %d: wheel %d, keys %d; want %d and 3", tc.raw, got.WheelVolumeStepPct, got.VolumeStepPercent, tc.want)
		}
	}
}
