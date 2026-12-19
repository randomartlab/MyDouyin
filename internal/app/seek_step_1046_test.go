package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

// biliSeekHarness is 哔哩哔哩 playing a 10-minute video from 2:00 on a
// player that lands each seek at once.
func biliSeekHarness(t *testing.T) (*app, *ui.Tester, *fakeHGVideoPlayer) {
	t.Helper()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	// Its own player first, so that it does not land over the one put in its place.
	waitUntil(t, a, tt, "video ready", func() bool { bp := a.bili.player; return bp.pl.vp != nil && !bp.loading })
	vp := &fakeHGVideoPlayer{dur: 10 * time.Minute, pos: 2 * time.Minute, playing: true}
	a.bili.player.pl.vp = vp
	tt.Frame()
	return a, tt, vp
}

// #1046: a tap of → or ← jumps 快进 / 快退步进, 5 s unless set, and holding
// ← keeps jumping that far; the stage's indicator says the seconds.
func TestSeekStep1046TapAndHold(t *testing.T) {
	t.Parallel()
	a, tt, vp := biliSeekHarness(t)
	for _, tc := range []struct {
		saved int
		step  time.Duration
		fwd   string
		back  string
	}{
		{0, 5 * time.Second, "+5秒", "-5秒"},
		{3, 3 * time.Second, "+3秒", "-3秒"},
		{15, 15 * time.Second, "+15秒", "-15秒"},
	} {
		a.seekStepSec = tc.saved
		start := vp.Position()

		tt.Key(0, ui.KeyRight)
		tt.Frame()
		tt.Frame()
		if got := vp.Position(); got != start+tc.step || !tt.HasText("快进") || !tt.HasText(tc.fwd) {
			t.Fatalf("step %d, → tapped: at %v, want %v; texts %q", tc.saved, got, start+tc.step, tt.Texts())
		}

		tt.Key(0, ui.KeyLeft)
		tt.Frame()
		if got := vp.Position(); got != start || !tt.HasText("快退") || !tt.HasText(tc.back) {
			t.Fatalf("step %d, ← tapped: at %v, want %v; texts %q", tc.saved, got, start, tt.Texts())
		}

		// Held: the OS repeats ←, and each repeat a backEvery apart steps again.
		tt.KeyDown(ui.KeyLeft)
		tt.Frame()
		for i := 1; i <= 2; i++ {
			time.Sleep(backEvery)
			tt.KeyRepeat(0, ui.KeyLeft)
			tt.Frame()
		}
		tt.KeyUp(ui.KeyLeft)
		tt.Frame()
		if got, want := vp.Position(), start-3*tc.step; got != want || !tt.HasText(tc.back) {
			t.Fatalf("step %d, ← held for 2 repeats: at %v, want %v; texts %q", tc.saved, got, want, tt.Texts())
		}
		vp.setPos(start)
	}
}

// #1046: the B 站 video window's own keys jump 快进 / 快退步进 as well.
func TestSeekStep1046BiliWindow(t *testing.T) {
	t.Parallel()
	a, main, _ := newBiliTestApp(t, &stubBiliService{})
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	a.biliOpenVideo(bili.Video{AID: 1, BVID: "BV1seek00001", CID: 11, Title: "独立窗口快进"})
	bw := a.bili.windows[0]
	child := newBiliWinTester(bw, 1180, 720)
	child.Frame()
	waitMultiWin(t, a, []*ui.Tester{main, child}, "window playing", func() bool { return bw.player != nil && bw.player.pl.vp != nil })
	vp := bw.player.pl.vp.(*fakeHGVideoPlayer)
	vp.setPos(time.Minute)
	a.seekStepSec = 12

	child.Key(0, ui.KeyRight)
	child.Frame()
	child.Frame()
	if got := vp.Position(); got != time.Minute+12*time.Second || !child.HasText("+12秒") {
		t.Fatalf("→ in the window: at %v, want 1:12; texts %q", got, child.Texts())
	}
	child.Key(0, ui.KeyLeft)
	child.Frame()
	if got := vp.Position(); got != time.Minute || !child.HasText("-12秒") {
		t.Fatalf("← in the window: at %v, want 1:00; texts %q", got, child.Texts())
	}
}

// #1046: 快进 / 快退步进 sits in 设置 → 播放与弹幕 beside 调速步进, 5 s with
// none saved; a choice keeps in settings.json as seekStepSec, and a saved
// value outside 1–60 s comes back within it.
func TestSeekStep1046Setting(t *testing.T) {
	t.Parallel()
	a := settingsApp(t, `{}`)
	if a.seekStep() != 5*time.Second {
		t.Fatalf("default seek step %v; want 5s", a.seekStep())
	}
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	tvClickScrolled(t, a, tt, "快进快退快捷键步进")
	tt.Key(0, ui.KeyHome)
	tt.Frame()
	if a.seekStep() != time.Second || !tt.HasText("1 秒") {
		t.Fatalf("Home on the slider: %v; texts %q", a.seekStep(), tt.Texts())
	}
	for range 14 {
		tt.Key(0, ui.KeyRight)
	}
	tt.Frame()
	if a.seekStep() != 15*time.Second || !tt.HasText("15 秒") {
		t.Fatalf("14 steps right: %v; texts %q", a.seekStep(), tt.Texts())
	}
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	if a.seekStep() != 60*time.Second || !tt.HasText("60 秒") {
		t.Fatalf("End on the slider: %v; want the 60s ceiling", a.seekStep())
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	flushTestSettings(t, a)
	raw, err := os.ReadFile(a.settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if string(doc["seekStepSec"]) != "59" {
		t.Fatalf("saved seekStepSec %s; want 59 in %s", doc["seekStepSec"], raw)
	}
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.seekStep() != 59*time.Second {
		t.Fatalf("reloaded seek step %v; want 59s", next.seekStep())
	}

	for _, tc := range []struct{ raw, want int }{{-4, 1}, {0, 5}, {1, 1}, {3, 3}, {60, 60}, {61, 60}, {600, 60}} {
		file := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(file, []byte(fmt.Sprintf(`{"seekStepSec":%d}`, tc.raw)), 0o600); err != nil {
			t.Fatal(err)
		}
		b := &app{}
		b.loadSettings(file)
		if got := b.current().SeekStepSec; got != tc.want || b.seekStep() != time.Duration(tc.want)*time.Second {
			t.Errorf("saved seekStepSec %d: %d (%v); want %d", tc.raw, got, b.seekStep(), tc.want)
		}
	}
}

// #1046: in English the indicator says the step as "+15 s" and the row is
// Seek step.
func TestSeekStep1046English(t *testing.T) {
	defer setUILang("")
	setUILang(langEnglish)
	for zh, en := range map[string]string{"+15秒": "+15 s", "-3秒": "-3 s", "+5秒": "+5 s", "快进 / 快退步进": "Seek step", "12 秒": "12 s"} {
		if got := tl(zh); got != en {
			t.Errorf("tl(%q) = %q; want %q", zh, got, en)
		}
	}
}
