package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func TestWebIdleKeepsPageInUse(t *testing.T) {
	t.Parallel()
	for _, held := range []string{"script", "login", "layout", "stale timer", "comments"} {
		t.Run(held, func(t *testing.T) {
			a := &app{}
			w := &a.web
			w.a, w.v = a, &mygo.WebView{}
			w.touch()
			defer func() {
				if w.idle != nil {
					w.idle.Stop()
				}
			}()
			gen := w.idleGen
			switch held {
			case "script":
				w.busy = 1
			case "login":
				a.loginOpen = true
			case "layout":
				w.layout = true
			case "stale timer":
				w.touch()
			case "comments": // their replies go through the page
				a.signedIn, a.sheet = true, &sheet{}
			}
			page := w.v
			w.expire(gen)
			if w.v != page {
				t.Fatal("idle callback discarded a page still in use")
			}
			if w.idleGen <= gen {
				t.Fatal("idle deadline was not renewed")
			}
		})
	}
}

func TestClosedLoginPanelDoesNotRenewWebIdle(t *testing.T) {
	a := &app{loginGen: 4}
	a.web.a, a.web.layout, a.web.idleGen = a, true, 7
	tt := ui.NewTester(func(c *ui.Context) { a.loginPanel(c) }, 480, 400)
	tt.Frame()
	if a.loginGen != 4 || !a.web.layout || a.web.idleGen != 7 {
		t.Fatal("closed login panel changed a sharing page or renewed its idle deadline")
	}
}

func TestClosedWebCannotReopen(t *testing.T) {
	t.Parallel()
	w := &web{closed: true}
	if err := w.open("https://www.douyin.com/"); err == nil {
		t.Fatal("closed window reopened a page")
	}
	w.touch()
	if w.idle != nil {
		t.Fatal("closed web scheduled another idle timer")
	}
}

func TestWatchedPiggybacksOnWarmWeb(t *testing.T) {
	t.Parallel()
	var told []string
	a := &app{signedIn: true, posted: make(chan func(), 16)}
	a.web.a = a
	a.sendWatched = func(id, uid string, _ int) error { told = append(told, id+"/"+uid); return nil }

	a.markWatched(dy.Video{ID: "v1", AuthorUID: "u1"})
	if a.telling != nil || len(a.watched) != 1 || a.watchTimer == nil {
		t.Fatalf("cold queue: sending=%v waiting=%d timer=%v", a.telling != nil, len(a.watched), a.watchTimer != nil)
	}

	a.web.v = &mygo.WebView{}
	defer func() {
		if a.web.idle != nil {
			a.web.idle.Stop()
		}
		if a.watchTimer != nil {
			a.watchTimer.Stop()
		}
	}()
	done := make(chan struct{})
	go func() {
		release := a.web.use()
		release()
		close(done)
	}()
	for i := 0; i < 2; i++ {
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for use() UI callback")
		}
	}
	<-done
	if a.telling == nil || a.watchTimer != nil {
		t.Fatalf("warm release did not flush watched: sending=%v timer=%v", a.telling != nil, a.watchTimer != nil)
	}
	select {
	case fn := <-a.posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("watched flush did not complete")
	}
	if len(told) != 1 || told[0] != "v1/u1" || len(a.watched) != 0 {
		t.Fatalf("flushed=%q waiting=%d", told, len(a.watched))
	}

	// Each send uses the page, which would keep it up as long as videos are
	// watched: what comes after waits for the next batch.
	a.markWatched(dy.Video{ID: "v2", AuthorUID: "u2"})
	if a.telling != nil || len(a.watched) != 1 || a.watchTimer == nil || len(told) != 1 {
		t.Fatalf("watched while warm: sending=%v waiting=%d timer=%v told=%q", a.telling != nil, len(a.watched), a.watchTimer != nil, told)
	}
}

func TestSignPageStateResetOnDestroy(t *testing.T) {
	t.Parallel()
	a := &app{}
	w := &a.web
	w.a, w.signOnly = a, true
	w.destroy()
	if w.signOnly {
		t.Fatal("destroy left signOnly set")
	}
}

func TestFullPageCheckRejectsSignPage(t *testing.T) {
	t.Parallel()
	if !strings.Contains(fullPageCheckJS, `if (window.__mdSignPage) return "wait"`) {
		t.Fatalf("fullPageCheckJS must wait while signPage is still mounted: %s", fullPageCheckJS)
	}
}

func TestResolveStartupLogin(t *testing.T) {
	t.Parallel()
	signedCookies := []dy.Cookie{{Name: "sessionid", Value: "abc"}}

	t.Run("http valid skips page check", func(t *testing.T) {
		pageCalled := false
		got := resolveStartupLogin(signedCookies, nil,
			func([]dy.Cookie) (bool, error) { return true, nil },
			func() loginCheck { pageCalled = true; return loginCheckInvalid },
		)
		if got != startupLoginSignedIn || pageCalled {
			t.Fatalf("got=%v pageCalled=%v", got, pageCalled)
		}
	})

	t.Run("http false negative confirmed valid by page", func(t *testing.T) {
		pageCalled := false
		got := resolveStartupLogin(signedCookies, nil,
			func([]dy.Cookie) (bool, error) { return false, nil },
			func() loginCheck { pageCalled = true; return loginCheckValid },
		)
		if got != startupLoginSignedIn || !pageCalled {
			t.Fatalf("got=%v pageCalled=%v", got, pageCalled)
		}
	})

	t.Run("inconclusive page check with sessionid keeps login", func(t *testing.T) {
		got := resolveStartupLogin(signedCookies, nil,
			func([]dy.Cookie) (bool, error) { return false, errors.New("timeout") },
			func() loginCheck { return loginCheckUnknown },
		)
		if got != startupLoginSignedIn {
			t.Fatalf("got=%v want startupLoginSignedIn", got)
		}
	})

	t.Run("explicit invalid logs out", func(t *testing.T) {
		got := resolveStartupLogin(signedCookies, nil,
			func([]dy.Cookie) (bool, error) { return false, nil },
			func() loginCheck { return loginCheckInvalid },
		)
		if got != startupLoginLoggedOut {
			t.Fatalf("got=%v want startupLoginLoggedOut", got)
		}
	})

	t.Run("missing session cookie logs out without checks", func(t *testing.T) {
		httpCalled, pageCalled := false, false
		got := resolveStartupLogin(nil, nil,
			func([]dy.Cookie) (bool, error) { httpCalled = true; return true, nil },
			func() loginCheck { pageCalled = true; return loginCheckValid },
		)
		if got != startupLoginLoggedOut || httpCalled || pageCalled {
			t.Fatalf("got=%v http=%v page=%v", got, httpCalled, pageCalled)
		}
	})

	t.Run("cookie read error keeps existing state", func(t *testing.T) {
		httpCalled, pageCalled := false, false
		got := resolveStartupLogin(nil, errors.New("cookie store busy"),
			func([]dy.Cookie) (bool, error) { httpCalled = true; return false, nil },
			func() loginCheck { pageCalled = true; return loginCheckInvalid },
		)
		if got != startupLoginKeep || httpCalled || pageCalled {
			t.Fatalf("got=%v http=%v page=%v", got, httpCalled, pageCalled)
		}
	})
}

// WebKit's store, as WebKit 26 answers at a cold start: no cookies until one
// is written; and as it answers when its network process restarts: none, ever.
func TestWholeReadDoesNotTakeAnEmptyAnswerForTheStore(t *testing.T) {
	t.Parallel()
	jar := []mygo.Cookie{{Name: "sessionid", Value: "abc", Domain: ".douyin.com", Path: "/"}}
	for _, tc := range []struct {
		name    string
		marks   bool // whether a written mark shows in later reads
		wantJar bool
		wantErr bool
	}{
		{name: "cold start answers once a cookie is written", marks: true, wantJar: true},
		{name: "a store that keeps answering none is no answer", marks: false, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marked := false
			list := func() ([]mygo.Cookie, error) {
				if !marked || !tc.marks {
					return nil, nil
				}
				return append(slices.Clone(jar), readMark), nil
			}
			got, err := wholeRead(list, func() error { marked = true; return nil })
			if (err != nil) != tc.wantErr || (sessionValue(got) == "abc") != tc.wantJar {
				t.Fatalf("got=%v err=%v", got, err)
			}
		})
	}
}

func sessionValue(cs []mygo.Cookie) string {
	for _, k := range cs {
		if k.Name == "sessionid" {
			return k.Value
		}
	}
	return ""
}

func TestLoginLostKeepsLoginUnlessInvalid(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		check        loginCheck
		wantSignedIn bool
	}{
		{name: "unknown", check: loginCheckUnknown, wantSignedIn: true},
		{name: "valid", check: loginCheckValid, wantSignedIn: true},
		{name: "invalid", check: loginCheckInvalid, wantSignedIn: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{signedIn: true}
			a.web.a = a
			a.applyLoginRecheck("点赞", tc.check)
			if a.signedIn != tc.wantSignedIn {
				t.Fatalf("signedIn=%v want=%v toast=%q", a.signedIn, tc.wantSignedIn, a.toast)
			}
			if tc.wantSignedIn && !strings.Contains(a.toast, "登录还在") {
				t.Fatalf("expected keep-login toast, got %q", a.toast)
			}
		})
	}
}

func TestVerifyPanelSaysCaptchaDidNotLoad(t *testing.T) {
	a := &app{loginOpen: true}
	a.web.a, a.web.v = a, &mygo.WebView{}
	tt := ui.NewTester(func(c *ui.Context) { a.loginPanel(c) }, 960, 700)
	t0 := time.Now()
	var captcha hiddenCaptcha
	look := func(hidden bool, at time.Duration) {
		a.login = login{verify: true, hint: captcha.hint(hidden, t0.Add(at))}
		tt.Frame()
	}

	look(true, 0)
	look(true, captchaLoadTimeout-time.Second)
	if tt.HasText(captchaHint) || !tt.HasText("请在下方完成登录或身份验证") {
		t.Fatalf("hint before the captcha had time to load: %q", tt.Texts())
	}
	look(true, captchaLoadTimeout)
	if !tt.HasText(captchaHint) {
		t.Fatalf("captcha hidden for %v, no hint: %q", captchaLoadTimeout, tt.Texts())
	}
	look(false, captchaLoadTimeout+time.Second) // its frame loaded after all
	if tt.HasText(captchaHint) {
		t.Fatalf("hint kept once the captcha showed: %q", tt.Texts())
	}
	look(true, captchaLoadTimeout+2*time.Second) // hidden again: the wait starts over
	if tt.HasText(captchaHint) {
		t.Fatalf("hint without a new wait: %q", tt.Texts())
	}
}

// #903: Douyin's 3×3 drag captcha stands about 760 tall with its prompt and
// submit button. On a desktop window the verification panel gives its page
// that much instead of a fixed 660 box; on a compact window it fills what
// there is and stays inside the window.
func TestVerifyPanelFitsTallCaptcha(t *testing.T) {
	const header, captcha = 52, 760
	for _, tc := range []struct {
		name       string
		w, h       int
		minWebView float32
	}{
		{"1080p at 125%", 1536, 864, captcha},
		{"tall desktop", 1440, 1000, captcha},
		{"compact", 900, 560, 560 - 48 - header},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{loginOpen: true, login: login{verify: true}}
			a.web.a, a.web.v = a, &mygo.WebView{}
			tt := ui.NewTester(func(c *ui.Context) { a.loginPanel(c) }, tc.w, tc.h)
			tt.Frame()
			panel, ok := tt.Find("扫码登录抖音")
			if !ok || !tt.HasText("请在下方完成登录或身份验证") {
				t.Fatalf("verification panel not shown: %q", tt.Texts())
			}
			if web := panel.H - header; web < tc.minWebView {
				t.Fatalf("page area %.0f tall in a %dx%d window, want at least %.0f (panel %+v)", web, tc.w, tc.h, tc.minWebView, panel)
			}
			if panel.X < 0 || panel.Y < 0 || panel.X+panel.W > float32(tc.w) || panel.Y+panel.H > float32(tc.h) {
				t.Fatalf("panel %+v outside the %dx%d window", panel, tc.w, tc.h)
			}
		})
	}
}

func TestLoginPanelSlowFallback(t *testing.T) {
	a := &app{
		loginOpen: true,
		login:     login{status: "二维码载入中…"},
	}
	a.web.a, a.web.v = a, &mygo.WebView{}
	tt := ui.NewTester(func(c *ui.Context) { a.loginPanel(c) }, 960, 700)
	tt.Frame()
	if tt.HasText("重试") || tt.HasText("网页登录") {
		t.Fatalf("slow controls shown before timeout: %q", tt.Texts())
	}

	a.login.qrSlow = true
	a.login.status = "二维码加载较慢，可重试或改用网页登录"
	tt.Frame()
	if !tt.HasText("重试") || !tt.HasText("网页登录") || !tt.HasText("以后再说") {
		t.Fatalf("slow login panel missing fallback actions: %q", tt.Texts())
	}
	if err := tt.Click("网页登录"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.login.verify || !tt.HasText("请在下方完成登录或身份验证") {
		t.Fatalf("clicking 网页登录 did not enter web view: verify=%v texts=%q", a.login.verify, tt.Texts())
	}
}

func TestLoginPanelOffersWebLoginOnceQRLoaded(t *testing.T) {
	a := &app{
		loginOpen: true,
		login:     login{qr: logo, status: "打开抖音 App，点左上角的扫一扫"},
	}
	a.web.a, a.web.v = a, &mygo.WebView{}
	tt := ui.NewTester(func(c *ui.Context) { a.loginPanel(c) }, 960, 700)
	tt.Frame()
	if tt.HasText("重试") {
		t.Fatalf("retry shown after QR loaded: %q", tt.Texts())
	}
	if !tt.HasText("网页登录") || !tt.HasText("以后再说") {
		t.Fatalf("QR login panel missing web fallback action: %q", tt.Texts())
	}
	if err := tt.Click("网页登录"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.login.verify || !tt.HasText("请在下方完成登录或身份验证") {
		t.Fatalf("clicking 网页登录 with QR did not enter web view: verify=%v texts=%q", a.login.verify, tt.Texts())
	}
}

func TestLoginJSDetectsSecondVerifyWithoutHookingNatives(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		`#uc-second-verify *`,
		`second_verify_mask`,
		`face_auth_mask`,
		`vc-second-valid-container`,
		`douyin_login_comp_scan_code_avatar`,
	} {
		if !strings.Contains(dy.LoginStateJS, want) {
			t.Fatalf("loginJS missing %q", want)
		}
	}
	for _, forbidden := range []string{
		`window.fetch =`,
		`XMLHttpRequest.prototype.open =`,
	} {
		if strings.Contains(dy.LoginStateJS, forbidden) {
			t.Fatalf("loginJS must not monkey-patch native APIs (%q)", forbidden)
		}
	}
	if !strings.Contains(dy.CaptchaStateJS, `#uc-second-verify`) {
		t.Fatalf("captchaStateJS missing #uc-second-verify")
	}
}

func TestPageDoesNotReopenAfterCancel(t *testing.T) {
	t.Parallel()
	a := &app{posted: make(chan func(), 4)}
	a.web.a = a
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		_, err := a.web.page(ctx)
		done <- err
	}()
	// Simulate the UI goroutine cancelling ctx and destroying a.web right before
	// running page's queued callback.
	fn := <-a.posted
	cancel()
	fn()

	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled page() = %v, want context.Canceled (must not reopen webview)", err)
	}
}
