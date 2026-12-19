package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// 设置 → 抖音 → 连播刷到直播间 is kept in settings.json. A file from before
// it was a choice, without it, keeps skipping after 10 seconds.
func TestLiveSkipStaySettingPersists1020(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	legacyFile := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacyFile, []byte(`{"autoNext":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := &app{}
	legacy.loadSettings(legacyFile)
	if legacy.liveStay || legacy.current().LiveStay {
		t.Fatal("a settings.json without liveStay stays on live rooms; want 10 秒后自动跳过")
	}

	file := filepath.Join(dir, "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tvClickScrolled(t, a, tt, "停在直播间不跳过")
	tt.Frame()
	if !a.liveStay {
		t.Fatalf("停在直播间不跳过 not chosen: %q", tt.Texts())
	}
	flushTestSettings(t, a)
	if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), `"liveStay": true`) {
		t.Fatalf("settings.json without liveStay=true: %s, %v", b, err)
	}
	reloaded := &app{}
	reloaded.loadSettings(file)
	if !reloaded.liveStay {
		t.Fatal("reloaded liveStay = false, want true")
	}

	tvClickScrolled(t, a, tt, "10 秒后自动跳过")
	tt.Frame()
	flushTestSettings(t, a)
	if b, err := os.ReadFile(file); err != nil || a.liveStay || strings.Contains(string(b), "liveStay") {
		t.Fatalf("back to 10 秒后自动跳过: liveStay %v, settings.json %s, %v", a.liveStay, b, err)
	}
}

// With 停在直播间不跳过, 连播 stays on a live room met in a feed: no
// countdown, no banner, no move. Back on 10 秒后自动跳过, the room counts
// down its 10 seconds and the feed goes on.
func TestLiveSkipStaysOnRoom1020(t *testing.T) {
	t.Parallel()
	for _, mode := range []appMode{modeDouyin, modeTikTok} {
		t.Run(mode.String(), func(t *testing.T) {
			a, tt, p := newLiveFeed995(t, true, func(a *app, _ *page) { a.mode, a.liveStay = mode, true })
			run(a, tt, 2*liveSkipWait)
			if p.idx != 0 || hasLiveSkipBanner(tt) {
				t.Fatalf("停在直播间不跳过: at %d, texts %q, want the room kept without a countdown", p.idx, tt.Texts())
			}

			a.liveStay = false
			tt.Frame()
			if !tt.HasText("10 秒后跳过直播间…") {
				t.Fatalf("back on 10 秒后自动跳过: no countdown, texts %q", tt.Texts())
			}
			run(a, tt, liveSkipWait+100*time.Millisecond)
			if p.idx != 1 {
				t.Fatalf("after the wait: at %d, want the video after the room", p.idx)
			}
		})
	}
}

func hasLiveSkipBanner(tt *ui.Tester) bool {
	for _, s := range tt.Texts() {
		if strings.Contains(s, "秒后跳过直播间") || s == "进入直播间" {
			return true
		}
	}
	return false
}
