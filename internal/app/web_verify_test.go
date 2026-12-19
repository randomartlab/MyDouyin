package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// #754: a verification page that never answers (no Douyin page ready, so
// captchaUnknown) is loaded again after the stall, the panel says so, and
// once the new page shows its captcha and the user passes it, the held read
// goes through. Nothing is probed while the page cannot answer.
func TestVerificationReloadsAnUnansweredPage(t *testing.T) {
	t.Parallel()
	var reloads, probes, shown atomic.Int32
	var mu sync.Mutex
	var hints []string
	pg := verifyPage{
		state: func(context.Context) captchaState {
			switch {
			case reloads.Load() == 0:
				return captchaUnknown // the stale page, which never gets ready
			case probes.Load() == 1 && shown.Add(1) <= 3:
				return captchaShown // the first probe brought it up; the user passes it
			default:
				return captchaNone
			}
		},
		probe: func(context.Context) bool {
			if reloads.Load() == 0 {
				t.Error("probed a page that could not answer")
			}
			return probes.Add(1) > 1
		},
		reload: func() { reloads.Add(1) },
		hint: func(h string) {
			mu.Lock()
			hints = append(hints, h)
			mu.Unlock()
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !runVerificationLoop(ctx, 5*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond, pg) {
		t.Fatal("verification did not pass after the page was loaded again")
	}
	if n := reloads.Load(); n != 1 {
		t.Fatalf("reloaded %d times, want 1", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hints) < 2 || hints[0] != verifyReloadHint || hints[1] != "" {
		t.Fatalf("hints %q, want the reload hint, then cleared once the page answered", hints)
	}
}

// #754: while the login or verification panel shows the page, a load from
// elsewhere (a share, a message, the companion) neither takes the page to
// another URL nor lays it out away from the panel.
func TestLoadLeavesThePanelsPage(t *testing.T) {
	t.Parallel()
	a := &app{posted: make(chan func(), 4), loginOpen: true}
	a.web.a = a
	a.web.layout = true
	go func() {
		for fn := range a.posted {
			fn()
		}
	}()
	for _, url := range []string{"https://www.douyin.com/video/1", ""} {
		if err := a.web.Load(context.Background(), url, false); !errors.Is(err, errPageHeld) {
			t.Fatalf("Load(%q) with the panel open = %v, want errPageHeld", url, err)
		}
	}
	var layout bool
	a.call(func() { layout = a.web.layout })
	if !layout {
		t.Fatal("Load took the panel's page out of layout")
	}
}

// #754: the verification panel offers to load its page again.
func TestVerifyPanelOffersReload(t *testing.T) {
	a := &app{loginOpen: true, login: login{verify: true}}
	a.web.a, a.web.v = a, &mygo.WebView{}
	tt := ui.NewTester(func(c *ui.Context) { a.loginPanel(c) }, 960, 700)
	tt.Frame()
	if _, ok := tt.Access("重新载入"); !ok {
		t.Fatalf("verify panel has no 重新载入: %q", tt.Texts())
	}
}
