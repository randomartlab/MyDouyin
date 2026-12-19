// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

const (
	fqSidecarTokenKey     = "fanqie-sidecar-token"
	fqWebLoginDomain      = "fanqienovel.com"
	fqWebLoginPath        = "/main/writer/login"
	fqWebLoginURL         = "https://" + fqWebLoginDomain + fqWebLoginPath
	fqWebPollInterval     = 2 * time.Second
	fqSidecarTestTimeout  = 10 * time.Second
	fqSourceURLTimeout    = 25 * time.Second
	fqMaxShelfFileBytes   = 8 << 20
	fqMaxSourcesFileBytes = 4 << 20

	fqWebLoginLayoutScript = `(() => {
	const host = location.hostname.toLowerCase();
	if (host !== "fanqienovel.com" && host !== "www.fanqienovel.com") return;
	const apply = () => {
		if (!document.head || document.getElementById("mygo-fq-login-style")) return;
		const style = document.createElement("style");
		style.id = "mygo-fq-login-style";
		style.textContent = [
			".writer-login{overflow:auto!important}",
			".writer-login .muye-header{position:absolute!important}",
			".writer-login .muye-header-content{width:100%!important;padding:0 20px!important;margin:0 auto!important;box-sizing:border-box!important}",
			".writer-login__content{min-height:100%!important;height:auto!important;box-sizing:border-box!important;padding:64px 12px 20px!important;justify-content:center!important}",
			".writer-login__content__form{margin:auto!important;max-width:100%!important}"
		].join("");
		document.head.appendChild(style);
	};
	if (document.readyState === "loading") {
		document.addEventListener("DOMContentLoaded", apply, { once: true });
	} else {
		apply();
	}
})();`
)

var (
	fqOKColor   = ui.Hex("#34c759")
	fqWarnColor = ui.Hex("#f59e0b")
	fqErrColor  = ui.Hex("#ff453a")

	fqJSONFileFilters = []mygo.FileFilter{{Name: "JSON 文件", Extensions: []string{"json"}}}

	// Package-level hooks replaced only in unit tests so tests never open OS
	// file dialogs or touch WKWebView/WebView2 cookie stores.
	fqWebViewAvailableFn = mygo.WebViewAvailable
	fqReadWebCookiesFn   = func() ([]mygo.Cookie, error) { return siteCookies(fqWebLoginDomain) }
	fqClearWebCookiesFn  = clearFanqieWebCookies
	fqSaveDialogFn       = func(opts mygo.SaveDialogOptions) (string, error) { return mygo.Dialog.Save(opts) }
	fqOpenDialogFn       = func(opts mygo.OpenDialogOptions) ([]string, error) { return mygo.Dialog.Open(opts) }
	fqImportSourcesURLFn = func(ctx context.Context, svc *fq.Service, rawURL string) (int, error) {
		return svc.ImportSourcesFromURL(ctx, rawURL)
	}
)

var fqAllowedCookieNames = map[string]bool{
	"sessionid":               true,
	"sessionid_ss":            true,
	"sid_tt":                  true,
	"sid_guard":               true,
	"sid_ucp_v1":              true,
	"ssid_ucp_v1":             true,
	"tt_sessionid":            true,
	"uid_tt":                  true,
	"uid_tt_ss":               true,
	"ttwid":                   true,
	"passport_csrf_token":     true,
	"passport_auth_status":    true,
	"passport_auth_status_ss": true,
}

var fqSessionCookieNames = map[string]bool{
	"sessionid":    true,
	"sessionid_ss": true,
	"sid_tt":       true,
	"sid_guard":    true,
	"sid_ucp_v1":   true,
	"ssid_ucp_v1":  true,
	"tt_sessionid": true,
	"uid_tt":       true,
	"uid_tt_ss":    true,
}

type fqAuthTab uint8

const (
	fqAuthTabWeb fqAuthTab = iota
	fqAuthTabCookie
)

type fqWebPhase uint8

const (
	fqWebIdle fqWebPhase = iota
	fqWebPreparing
	fqWebWaiting
	fqWebVerifying
	fqWebFailed
)

type fqSourcesTab uint8

const (
	fqSourcesTabSidecar fqSourcesTab = iota
	fqSourcesTabCustom
)

// fqKeychainBackend mirrors the methods of mygo.Secrets so the wrapper can be
// verified cleanly in tests without touching the real OS credential store.
type fqKeychainBackend interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

type fqSecretFlight struct {
	done  chan struct{}
	owner uint64
	val   string
	err   error
}

// fqCurrentGoroutineID extracts the numeric goroutine ID from runtime.Stack.
// It is only invoked on keychain cache misses so same-goroutine reentrancy
// caused by mygo.Secrets pumping the native event loop cannot self-deadlock.
func fqCurrentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	// First line format: "goroutine 123 [running]:\n"
	rest, ok := strings.CutPrefix(string(buf[:n]), "goroutine ")
	if !ok {
		return 0
	}
	var id uint64
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c < '0' || c > '9' {
			break
		}
		id = id*10 + uint64(c-'0')
	}
	return id
}

// fqKeychainSecretStore adapts mygo.Secrets to fq.SecretStore.
// On platforms without a credential store (e.g. headless Linux without
// libsecret), Get degrades gracefully to fq.ErrSecretNotFound while recording
// the backend error so anonymous browsing/reading stays usable and the UI can
// surface a clear warning. Set and Delete return descriptive errors instead of
// silently dropping credentials.
//
// Because mygo.Secrets runs off-main and pumps Backend.Step() on the main
// thread while waiting, mu is never held across backend calls.
type fqKeychainSecretStore struct {
	backend fqKeychainBackend

	mu       sync.Mutex
	values   map[string]string
	gen      map[string]uint64
	inflight map[string]*fqSecretFlight
	lastErr  error
}

func newFQKeychainSecretStore(backend fqKeychainBackend) *fqKeychainSecretStore {
	return &fqKeychainSecretStore{
		backend:  backend,
		values:   make(map[string]string),
		gen:      make(map[string]uint64),
		inflight: make(map[string]*fqSecretFlight),
	}
}

func (s *fqKeychainSecretStore) unavailableErr() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

func (s *fqKeychainSecretStore) Get(key string) (string, error) {
	s.mu.Lock()
	if value, ok := s.values[key]; ok {
		s.mu.Unlock()
		return value, nil
	}
	gid := fqCurrentGoroutineID()
	if call, ok := s.inflight[key]; ok {
		if gid != 0 && call.owner == gid {
			// Re-entered on the same goroutine while mygo.Secrets is pumping
			// the event loop; waiting on call.done would self-deadlock.
			s.mu.Unlock()
			return "", fq.ErrSecretNotFound
		}
		s.mu.Unlock()
		<-call.done
		return call.val, call.err
	}
	call := &fqSecretFlight{done: make(chan struct{}), owner: gid}
	s.inflight[key] = call
	startGen := s.gen[key]
	s.mu.Unlock()

	b, err := s.backend.Get(key)

	s.mu.Lock()
	delete(s.inflight, key)
	if err != nil {
		if !errors.Is(err, mygo.ErrSecretNotFound) {
			s.lastErr = err
		}
		call.val = ""
		call.err = fq.ErrSecretNotFound
	} else {
		val := string(b)
		s.lastErr = nil
		if s.gen[key] == startGen {
			s.values[key] = val
		}
		call.val = val
		call.err = nil
	}
	close(call.done)
	s.mu.Unlock()
	return call.val, call.err
}

func (s *fqKeychainSecretStore) Set(key, val string) error {
	if err := s.backend.Set(key, []byte(val)); err != nil {
		s.mu.Lock()
		s.lastErr = err
		s.mu.Unlock()
		if errors.Is(err, errors.ErrUnsupported) {
			return fmt.Errorf("系统钥匙串不可用（Linux 需启用 libsecret 密钥环），无法保存凭证：%w", err)
		}
		return fmt.Errorf("写入系统钥匙串失败：%w", err)
	}
	s.mu.Lock()
	s.gen[key]++
	s.values[key] = val
	s.lastErr = nil
	s.mu.Unlock()
	return nil
}

func (s *fqKeychainSecretStore) Delete(key string) error {
	s.mu.Lock()
	s.gen[key]++
	delete(s.values, key)
	s.mu.Unlock()
	if err := s.backend.Delete(key); err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		s.mu.Lock()
		s.lastErr = err
		s.mu.Unlock()
		if errors.Is(err, errors.ErrUnsupported) {
			return fmt.Errorf("系统钥匙串不可用，无法清除凭证：%w", err)
		}
		return fmt.Errorf("清除系统钥匙串失败：%w", err)
	}
	s.mu.Lock()
	s.lastErr = nil
	s.mu.Unlock()
	return nil
}

var fqSystemSecrets = newFQKeychainSecretStore(mygo.Secrets)

// fqNewSecretStore returns an in-memory store for memory-only runs and unit
// tests so tests never touch the OS Keychain / Credential Manager.
func (a *app) fqNewSecretStore() fq.SecretStore {
	if a.settingsFile == "" || testing.Testing() {
		return fq.NewMemorySecretStore()
	}
	return fqSystemSecrets
}

func (f *fqApp) secretStore() fq.SecretStore {
	if f == nil {
		return nil
	}
	if f.cfg.Secrets == nil {
		f.cfg.Secrets = fq.NewMemorySecretStore()
	}
	return f.cfg.Secrets
}

func (f *fqApp) keychainUnavailableErr() error {
	if f == nil {
		return nil
	}
	if ks, ok := f.cfg.Secrets.(*fqKeychainSecretStore); ok {
		return ks.unavailableErr()
	}
	return nil
}

// fqRunSecretOp runs a secret-store mutation/read off the UI thread when backed
// by the real OS keychain (avoiding re-entrant event-loop pumping during unlock
// prompts), and inline for MemorySecretStore so tests remain deterministic.
func (a *app) fqRunSecretOp(store fq.SecretStore, work func() error, done func(error)) {
	if _, isKeychain := store.(*fqKeychainSecretStore); isKeychain && (a.win != nil || a.posted != nil) {
		go func() {
			err := work()
			a.post(func() { done(err) })
		}()
		return
	}
	done(work())
}

// fqAuthUIState holds modal/form state for web session login, sidecar, and
// custom book source management inside fqApp.
type fqAuthUIState struct {
	// Auth modal state
	authOpen        bool
	authTab         fqAuthTab
	reloginExpanded bool
	authBusy        bool
	authGen         int
	authInfo        string
	authErr         string
	authErrDetail   string
	cookieInput     string
	cookieBox       ui.Handle

	// Embedded WebView login state
	webView   *mygo.WebView
	webPhase  fqWebPhase
	webStatus string
	webErr    string
	webCancel context.CancelFunc
	webDone   chan struct{}
	webGen    int

	// Sources & sidecar modal state
	sourcesOpen        bool
	sourcesTab         fqSourcesTab
	sourcesScroll      ui.ScrollState
	sidecarURL         string
	sidecarPath        string
	sidecarToken       string
	sidecarAllowRemote bool
	sidecarURLBox      ui.Handle
	sidecarPathBox     ui.Handle
	sidecarTokenBox    ui.Handle
	sidecarHasToken    bool
	sidecarTokenLoaded bool
	sidecarTokenProbed bool
	sidecarTokenGen    int
	sidecarBusy        bool
	sidecarInfo        string
	sidecarErr         string
	sidecarErrDetail   string
	sidecarTesting     bool
	sidecarTestGen     int
	sidecarTestDone    bool
	sidecarStatus      fq.SidecarStatus
	sidecarSpecOpen    bool

	// Custom book source manager state
	sourceURLOpen     bool
	sourceURL         string
	sourceURLBox      ui.Handle
	sourcePasteOpen   bool
	sourceExampleOpen bool
	sourceJSON        string
	sourceJSONBox     ui.Handle
	sourceBusy        bool
	sourceInfo        string
	sourceErr         string
	sourceErrDetail   string

	// Shelf JSON export/import state
	shelfBusy bool
}

// --- Lazy sidecar token loading ---

// fqEnsureSidecarTokenLoaded loads the optional sidecar bearer token lazily
// after entering modeFanqie so cold startup in other modes never touches Keychain.
func (a *app) fqEnsureSidecarTokenLoaded(forceProbe bool) {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	au := &f.authUI
	rawURL := strings.TrimSpace(a.fqSidecarURL)
	if !forceProbe {
		if au.sidecarTokenLoaded {
			return
		}
		au.sidecarTokenLoaded = true
		if rawURL == "" {
			return
		}
	} else {
		if au.sidecarTokenProbed {
			return
		}
		au.sidecarTokenLoaded = true
	}
	au.sidecarTokenProbed = true

	store := f.secretStore()
	if store == nil {
		return
	}
	au.sidecarTokenGen++
	gen := au.sidecarTokenGen
	svc := f.svc
	var tok string
	a.fqRunSecretOp(store, func() error {
		v, err := store.Get(fqSidecarTokenKey)
		if err != nil {
			if errors.Is(err, fq.ErrSecretNotFound) {
				return nil
			}
			return err
		}
		tok = strings.TrimSpace(v)
		return nil
	}, func(err error) {
		if a.fq != f || au.sidecarTokenGen != gen || err != nil {
			return
		}
		au.sidecarHasToken = tok != ""
		curURL := strings.TrimSpace(a.fqSidecarURL)
		if curURL != "" && tok != "" {
			cfg := svc.SidecarConfig()
			if cfg.BaseURL != curURL || cfg.Token != tok || cfg.AllowRemote != a.fqSidecarAllowRemote || cfg.ChapterPath != strings.TrimSpace(a.fqSidecarChapterPath) {
				cfg.BaseURL = curURL
				cfg.AllowRemote = a.fqSidecarAllowRemote
				cfg.ChapterPath = strings.TrimSpace(a.fqSidecarChapterPath)
				cfg.Token = tok
				_ = svc.SetSidecarConfig(cfg)
			}
		}
	})
}

// --- Modal lifecycle & focus ---

func (a *app) fqModalOpen() bool {
	return a.mode == modeFanqie && a.fq != nil && (a.fq.authUI.authOpen || a.fq.authUI.sourcesOpen)
}

func (a *app) fqCloseAuthDialog() {
	f := a.fq
	if f == nil {
		return
	}
	a.fqCloseWebLogin()
	f.authUI.cookieInput = ""
	f.authUI.authOpen = false
}

func (a *app) fqCloseSourcesDialog() {
	f := a.fq
	if f == nil {
		return
	}
	f.authUI.sidecarToken = ""
	f.authUI.sourcesOpen = false
}

func (a *app) fqCloseDialogs() {
	a.fqCloseAuthDialog()
	a.fqCloseSourcesDialog()
}

func (f *fqApp) fqAuthInputFocused(c *ui.Context) bool {
	if f == nil {
		return false
	}
	au := &f.authUI
	return c.Focused(au.cookieBox) ||
		c.Focused(au.sidecarURLBox) ||
		c.Focused(au.sidecarPathBox) ||
		c.Focused(au.sidecarTokenBox) ||
		c.Focused(au.sourceURLBox) ||
		c.Focused(au.sourceJSONBox)
}

func (a *app) fqOpenAuthDialog() {
	a.settingsOpen = false
	if a.mode != modeFanqie {
		a.switchMode(modeFanqie)
	}
	f := a.ensureFQ()
	if f == nil {
		return
	}
	f.reloadLocal()
	a.fqCloseSourcesDialog()
	au := &f.authUI
	au.authInfo = ""
	au.authErr = ""
	au.authErrDetail = ""
	au.cookieInput = ""
	au.reloginExpanded = !f.authStatus.Authenticated || f.authStatus.Expired
	if fqWebViewAvailableFn() && a.win != nil && au.reloginExpanded {
		au.authTab = fqAuthTabWeb
	} else {
		au.authTab = fqAuthTabCookie
	}
	au.authOpen = true
	if au.authTab == fqAuthTabWeb && au.reloginExpanded {
		a.fqOpenWebLogin()
	} else {
		a.fqCloseWebLogin()
	}
}

func (a *app) fqOpenSourcesDialog() {
	a.fqOpenSourcesDialogTab(fqSourcesTabSidecar)
}

func (a *app) fqOpenSourcesDialogTab(tab fqSourcesTab) {
	a.settingsOpen = false
	if a.mode != modeFanqie {
		a.switchMode(modeFanqie)
	}
	f := a.ensureFQ()
	if f == nil {
		return
	}
	f.reloadLocal()
	a.fqCloseAuthDialog()
	au := &f.authUI
	au.sourcesTab = tab
	au.sidecarURL = strings.TrimSpace(a.fqSidecarURL)
	au.sidecarPath = strings.TrimSpace(a.fqSidecarChapterPath)
	au.sidecarAllowRemote = a.fqSidecarAllowRemote
	au.sidecarToken = ""
	au.sidecarInfo = ""
	au.sidecarErr = ""
	au.sidecarErrDetail = ""
	au.sourceInfo = ""
	au.sourceErr = ""
	au.sourceErrDetail = ""
	au.sourcesScroll = ui.ScrollState{}
	au.sourcesOpen = true
	a.fqEnsureSidecarTokenLoaded(true)
}

func (a *app) fqSwitchAuthTab(tab fqAuthTab) {
	f := a.fq
	if f == nil || f.authUI.authTab == tab {
		return
	}
	f.authUI.authTab = tab
	f.authUI.authInfo = ""
	f.authUI.authErr = ""
	f.authUI.authErrDetail = ""
	if tab == fqAuthTabWeb {
		a.fqOpenWebLogin()
	} else {
		a.fqCloseWebLogin()
	}
}

// --- Top-right capsule ---

func (a *app) fqTopRight(c *ui.Context) {
	f := a.fq
	if f == nil {
		return
	}
	a.fqEnsureSidecarTokenLoaded(false)

	extActive := strings.TrimSpace(a.fqSidecarURL) != "" || len(f.enabledCustomSources()) > 0
	srcBtn := ui.ButtonBase(c.Key("fq-sources")).Height(32).PaddingX(12).Gap(6).Radius(16).
		AlignItems(ui.Center).FocusRing(false).Label(tl("书源"))
	srcBtn.Background(onOff(srcBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).
		Border(1, onOff(extActive, fqOKColor.Alpha(0.45), pal.pillBorder)).Children(func() {
		ui.Icon(c, iconLayers).Size(14, 14).TextColor(onOff(extActive, pal.strong, pal.text))
		ui.Text(c, tl("书源")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
		if extActive {
			ui.Box(c).Size(6, 6).Radius(3).Background(fqOKColor)
		}
	})
	if srcBtn.Clicked() {
		a.fqOpenSourcesDialog()
	}

	st := f.authStatus
	hasNick := (st.Authenticated || st.Expired) && strings.TrimSpace(st.Nickname) != ""
	acctBtn := ui.ButtonBase(c.Key("fq-auth")).Height(32).PaddingX(12).Gap(6).Radius(16).
		AlignItems(ui.Center).FocusRing(false)
	if hasNick {
		acctBtn.Label(rawStr(st.Nickname))
	} else {
		acctBtn.Label(tl("账号"))
	}
	borderCol := pal.pillBorder
	iconCol := pal.text
	switch {
	case st.Expired:
		borderCol = fqWarnColor.Alpha(0.6)
		iconCol = fqWarnColor
	case st.Authenticated:
		borderCol = pal.accent.Alpha(0.55)
		iconCol = pal.accent
	}
	acctBtn.Background(onOff(acctBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).
		Border(1, borderCol).Children(func() {
		ui.Icon(c, iconUser).Size(14, 14).TextColor(iconCol)
		if hasNick {
			rawText(c, st.Nickname).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine().MaxWidth(96)
		} else {
			ui.Text(c, tl("账号")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
		}
		if st.Expired {
			ui.Box(c).Size(6, 6).Radius(3).Background(fqWarnColor)
		}
	})
	if acctBtn.Clicked() {
		a.fqOpenAuthDialog()
	}
}

// --- Web login & cookie actions ---

func fqHasSessionCookie(cookies map[string]string) bool {
	for k, v := range cookies {
		if fqSessionCookieNames[k] && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func fqWebSessionCookies(list []mygo.Cookie, now time.Time) (map[string]string, [sha256.Size]byte) {
	cookies := make(map[string]string)
	for _, ck := range list {
		host := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ck.Domain)), ".")
		if host != fqWebLoginDomain && !strings.HasSuffix(host, "."+fqWebLoginDomain) {
			continue
		}
		name := strings.TrimSpace(ck.Name)
		val := strings.TrimSpace(ck.Value)
		if !fqAllowedCookieNames[name] || val == "" {
			continue
		}
		if !ck.Expires.IsZero() && !ck.Expires.After(now) {
			continue
		}
		if cookies[name] == "" {
			cookies[name] = val
		}
	}
	fp := sha256.New()
	hasSession := false
	for _, name := range slices.Sorted(maps.Keys(cookies)) {
		if fqSessionCookieNames[name] {
			fmt.Fprintf(fp, "%q=%q;", name, cookies[name])
			hasSession = true
		}
	}
	if !hasSession {
		return nil, [sha256.Size]byte{}
	}
	return cookies, [sha256.Size]byte(fp.Sum(nil))
}

func clearFanqieWebCookies() error {
	list, err := siteCookies(fqWebLoginDomain)
	if err != nil {
		return err
	}
	for _, ck := range list {
		if err := mygo.Cookies.Delete(ck); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) fqCloseWebLogin() {
	f := a.fq
	if f == nil {
		return
	}
	au := &f.authUI
	au.webGen++
	if au.webCancel != nil {
		au.webCancel()
		au.webCancel = nil
	}
	if au.webView != nil {
		au.webView.Destroy()
		au.webView = nil
	}
	au.webPhase, au.webStatus, au.webErr = fqWebIdle, "", ""
}

func (a *app) fqOpenWebLogin() {
	f := a.fq
	if f == nil {
		return
	}
	au := &f.authUI
	a.fqCloseWebLogin()
	if !fqWebViewAvailableFn() {
		au.webPhase = fqWebFailed
		au.webStatus = "当前环境不支持内置网页视图，请切换至粘贴 Cookie 登录"
		return
	}
	if a.win == nil {
		au.webPhase = fqWebFailed
		au.webStatus = "需要应用窗口才能打开内置网页视图"
		return
	}
	if f.svc == nil {
		au.webPhase = fqWebFailed
		au.webStatus = "番茄小说服务未就绪"
		return
	}

	au.webPhase = fqWebPreparing
	au.webStatus = "正在准备番茄小说官网登录页…"
	v, err := a.win.NewWebView(mygo.WebViewOptions{
		URL:             "about:blank",
		Page:            mygo.PageOptions{UserAgentSuffix: safariUA, PreloadScript: fqWebLoginLayoutScript},
		BackgroundColor: onOff(pal.dark, "#1b1c23", "#ffffff"),
	})
	if err != nil {
		au.webPhase = fqWebFailed
		au.webStatus = "官网登录页打开失败"
		au.webErr = err.Error()
		return
	}
	au.webView = v
	p := v.Page()
	p.SetAudioMuted(true)

	ctx, cancel := context.WithCancel(context.Background())
	au.webCancel = cancel
	gen, previous := au.webGen, au.webDone
	done := make(chan struct{})
	au.webDone = done
	live := func() bool { return ctx.Err() == nil && a.fq == f && au.webGen == gen && au.authOpen }
	post := func(fn func()) {
		a.post(func() {
			if live() {
				fn()
			}
		})
	}
	p.OnDidFinishLoad(func() {
		post(func() {
			if !p.IsLoading() {
				go fqSelectOfficialQRTab(ctx, p)
			}
		})
	})
	p.OnDidFailLoad(func(e *mygo.LoadError) {
		if e == nil || e.URL == "about:blank" {
			return
		}
		desc := e.Description
		post(func() {
			if au.webPhase == fqWebWaiting {
				au.webPhase = fqWebFailed
				au.webStatus = "官网登录页加载失败"
				au.webErr = desc
			}
		})
	})

	svc := f.svc
	hadAuthed := f.authStatus.Authenticated
	readCookies, clearCookies := fqReadWebCookiesFn, fqClearWebCookiesFn
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		if ctx.Err() != nil {
			return
		}
		var initialFP [sha256.Size]byte
		if err := clearCookies(); err != nil {
			if list, rerr := readCookies(); rerr == nil {
				_, initialFP = fqWebSessionCookies(list, time.Now())
			}
		}
		ready := make(chan struct{})
		post(func() {
			au.webPhase = fqWebWaiting
			au.webStatus = "请在官网页面扫码或登录，完成后将自动导入或点击右侧按钮"
			_ = p.LoadURL(fqWebLoginURL)
			close(ready)
		})
		select {
		case <-ctx.Done():
			return
		case <-ready:
		}

		ticker := time.NewTicker(fqWebPollInterval)
		defer ticker.Stop()
		var lastFailedFP [sha256.Size]byte
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			list, err := readCookies()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				continue
			}
			cookies, fp := fqWebSessionCookies(list, time.Now())
			if cookies == nil || fp == initialFP || fp == lastFailedFP {
				continue
			}
			post(func() {
				au.webPhase = fqWebVerifying
				au.webStatus = "检测到登录凭证，正在验证…"
				au.webErr = ""
			})
			if _, err := svc.SetAuthCookies(cookies); err != nil {
				lastFailedFP = fp
				errStr := err.Error()
				post(func() {
					au.webPhase = fqWebFailed
					au.webStatus = "保存登录凭证失败"
					au.webErr = errStr
				})
				continue
			}
			verifyCtx, stop := context.WithTimeout(ctx, fqRequestTimeout)
			st, err := svc.VerifyWebSession(verifyCtx)
			stop()
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				post(func() { a.fqOnWebLoginSuccess(st) })
				return
			}
			lastFailedFP = fp
			if errors.Is(err, fq.ErrSessionExpired) && !hadAuthed {
				_ = svc.ClearAuth()
			}
			errStr := err.Error()
			post(func() {
				f.authStatus = svc.AuthStatus()
				au.webPhase = fqWebWaiting
				if errors.Is(err, fq.ErrSessionExpired) {
					au.webStatus = "请在官网完成登录（当前 Cookie 尚未通过校验）"
					au.webErr = ""
				} else {
					au.webStatus = "凭证校验未通过，可稍后点击导入重试"
					au.webErr = errStr
				}
			})
		}
	}()
}

func fqIsOfficialLoginURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != fqWebLoginDomain && host != "www."+fqWebLoginDomain {
		return false
	}
	return u.Path == fqWebLoginPath || strings.HasPrefix(u.Path, fqWebLoginPath+"/")
}

func fqSelectOfficialQRTab(ctx context.Context, p *mygo.Page) {
	if ctx.Err() != nil || !fqIsOfficialLoginURL(p.URL()) {
		return
	}
	evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, _ = p.EvalContext(evalCtx, `(() => {
const host = location.hostname.toLowerCase();
if (host !== "fanqienovel.com" && host !== "www.fanqienovel.com") return;
if (location.pathname !== "/main/writer/login" && !location.pathname.startsWith("/main/writer/login/")) return;
if (window.__mygoFanqieQRSelected || window.__mygoFanqieQRWatching) return;
window.__mygoFanqieQRWatching = true;
const cancel = () => { window.__mygoFanqieQRSelected = true; window.__mygoFanqieQRWatching = false; };
document.addEventListener("pointerdown", (e) => {
	if (e.target && e.target.closest && e.target.closest("#slogin-pc-login-form")) cancel();
}, { capture: true, once: true });
let tries = 0;
const tick = () => {
	if (window.__mygoFanqieQRSelected) return;
	const tab = Array.from(document.querySelectorAll(".slogin-pc-form-header__title__tab"))
		.find((el) => el.textContent && el.textContent.trim() === "扫码登录");
	if (tab) {
		cancel();
		tab.click();
		return;
	}
	if (++tries < 15) setTimeout(tick, 200);
	else window.__mygoFanqieQRWatching = false;
};
tick();
})();`)
}

func (a *app) fqOnWebLoginSuccess(st fq.AuthStatus) {
	f := a.fq
	if f == nil {
		return
	}
	a.fqCloseWebLogin()
	f.authStatus = st
	au := &f.authUI
	au.authBusy = false
	au.reloginExpanded = false
	au.authTab = fqAuthTabCookie
	au.authErr = ""
	au.authErrDetail = ""
	au.authInfo = "登录态验证通过"
	a.toast = "已登录番茄小说网页账号"
}

// fqImportWebViewCookies explicitly reads fanqienovel.com cookies from the
// embedded WebView store, saves them via SetAuthCookies, and verifies them.
func (a *app) fqImportWebViewCookies() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	au := &f.authUI
	if au.authBusy {
		return
	}
	au.authBusy = true
	au.authGen++
	gen := au.authGen
	au.authInfo = ""
	au.authErr = ""
	au.authErrDetail = ""
	au.webPhase = fqWebVerifying
	au.webStatus = "正在导入并验证登录凭证…"
	au.webErr = ""
	svc := f.svc
	readCookies := fqReadWebCookiesFn
	go func() {
		list, err := readCookies()
		if err != nil {
			errStr := err.Error()
			a.post(func() {
				if a.fq != f || au.authGen != gen {
					return
				}
				au.authBusy = false
				au.webPhase = fqWebFailed
				au.webStatus = "读取网页 Cookie 失败"
				au.webErr = errStr
			})
			return
		}
		cookies, _ := fqWebSessionCookies(list, time.Now())
		if cookies == nil {
			a.post(func() {
				if a.fq != f || au.authGen != gen {
					return
				}
				au.authBusy = false
				au.webPhase = fqWebWaiting
				au.webStatus = "暂未读取到登录 Cookie，请先在网页中完成登录"
				au.webErr = ""
			})
			return
		}
		if _, err := svc.SetAuthCookies(cookies); err != nil {
			errStr := err.Error()
			a.post(func() {
				if a.fq != f || au.authGen != gen {
					return
				}
				au.authBusy = false
				au.webPhase = fqWebFailed
				au.webStatus = "保存登录凭证失败"
				au.webErr = errStr
			})
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		st, err := svc.VerifyWebSession(ctx)
		cancel()
		a.post(func() {
			if a.fq != f || au.authGen != gen {
				return
			}
			au.authBusy = false
			if err == nil {
				a.fqOnWebLoginSuccess(st)
				return
			}
			f.authStatus = svc.AuthStatus()
			au.webPhase = fqWebFailed
			if errors.Is(err, fq.ErrSessionExpired) {
				au.webStatus = "Cookie 已失效或未登录，请在网页重新登录"
				au.webErr = ""
			} else {
				au.webStatus = "凭证已保存，但验证失败"
				au.webErr = err.Error()
			}
		})
	}()
}

// fqSaveAuthCookie validates, persists (via SetAuthCookieString into SecretStore),
// clears the plaintext input, and verifies the pasted Fanqie web cookie string.
func (a *app) fqSaveAuthCookie() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	au := &f.authUI
	if au.authBusy {
		return
	}
	au.authInfo = ""
	au.authErr = ""
	au.authErrDetail = ""

	raw := strings.TrimSpace(au.cookieInput)
	if raw == "" {
		au.authErr = "请先粘贴 Cookie"
		return
	}
	parsed, err := fq.ParseCookieString(raw)
	if err != nil {
		au.authErr = "Cookie 格式无效"
		au.authErrDetail = err.Error()
		return
	}
	if !fqHasSessionCookie(parsed) {
		au.authErr = "未检测到登录会话 Cookie（需包含 sessionid 或 sid_tt 等）"
		return
	}

	au.authBusy = true
	au.authGen++
	gen := au.authGen
	svc := f.svc
	go func() {
		if _, err := svc.SetAuthCookieString(raw); err != nil {
			errStr := err.Error()
			a.post(func() {
				if a.fq != f || au.authGen != gen {
					return
				}
				au.authBusy = false
				au.authErr = "保存 Cookie 失败"
				au.authErrDetail = errStr
			})
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		st, err := svc.VerifyWebSession(ctx)
		cancel()
		a.post(func() {
			if a.fq != f || au.authGen != gen {
				return
			}
			au.authBusy = false
			// Never echo stored cookies back in plaintext after saving.
			au.cookieInput = ""
			f.authStatus = st
			if err == nil {
				au.reloginExpanded = false
				au.authInfo = "登录态验证通过"
				a.toast = "已保存并验证番茄小说网页账号"
				return
			}
			if errors.Is(err, fq.ErrSessionExpired) {
				au.authErr = "Cookie 已失效或未登录，请重新获取"
				return
			}
			f.authStatus = svc.AuthStatus()
			au.authErr = "凭证已保存，但验证失败"
			au.authErrDetail = err.Error()
		})
	}()
}

func (a *app) fqVerifyAuthSession() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return
	}
	au := &f.authUI
	if au.authBusy {
		return
	}
	au.authBusy = true
	au.authGen++
	gen := au.authGen
	au.authInfo = ""
	au.authErr = ""
	au.authErrDetail = ""
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		st, err := svc.VerifyWebSession(ctx)
		cancel()
		a.post(func() {
			if a.fq != f || au.authGen != gen {
				return
			}
			au.authBusy = false
			f.authStatus = st
			if err == nil {
				au.authInfo = "登录态有效"
				a.toast = "网页登录态验证通过"
				return
			}
			if errors.Is(err, fq.ErrSessionExpired) {
				au.reloginExpanded = true
				au.authErr = "登录态已过期或失效，请重新登录"
				return
			}
			au.authErr = "验证登录态失败"
			au.authErrDetail = err.Error()
		})
	}()
}

func (a *app) fqLogout() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return
	}
	au := &f.authUI
	if au.authBusy {
		return
	}
	au.authBusy = true
	au.authGen++
	gen := au.authGen
	au.authInfo = ""
	au.authErr = ""
	au.authErrDetail = ""
	svc := f.svc
	store := f.secretStore()
	a.fqRunSecretOp(store, func() error {
		return svc.ClearAuth()
	}, func(err error) {
		if a.fq != f || au.authGen != gen {
			return
		}
		au.authBusy = false
		if err != nil {
			au.authErr = "退出登录失败"
			au.authErrDetail = err.Error()
			return
		}
		au.cookieInput = ""
		f.reloadLocal()
		if a.hg != nil {
			a.hg.trackRev++
		}
		au.reloginExpanded = true
		au.authInfo = "已退出登录并清除本机凭证"
		a.toast = "已退出番茄小说网页账号"
		if a.win != nil && fqWebViewAvailableFn() {
			clearFn := fqClearWebCookiesFn
			go func() { _ = clearFn() }()
		}
	})
}

// --- Sidecar actions ---

func (a *app) fqSaveSidecarConfig() bool {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return false
	}
	au := &f.authUI
	if au.sidecarBusy {
		return false
	}
	au.sidecarInfo = ""
	au.sidecarErr = ""
	au.sidecarErrDetail = ""

	baseURL := strings.TrimSpace(au.sidecarURL)
	chapterPath := strings.TrimSpace(au.sidecarPath)
	typedToken := strings.TrimSpace(au.sidecarToken)
	allowRemote := au.sidecarAllowRemote

	if baseURL == "" && typedToken != "" {
		if err := fq.ValidateSidecarConfig(fq.SidecarConfig{BaseURL: "http://127.0.0.1", Token: typedToken}); err != nil {
			au.sidecarErr = "配置校验失败"
			au.sidecarErrDetail = err.Error()
			return false
		}
	}
	checkCfg := fq.SidecarConfig{
		BaseURL:     baseURL,
		ChapterPath: chapterPath,
		AllowRemote: allowRemote,
		Token:       typedToken,
	}
	if err := fq.ValidateSidecarConfig(checkCfg); err != nil {
		au.sidecarErr = "配置校验失败"
		au.sidecarErrDetail = err.Error()
		return false
	}

	au.sidecarBusy = true
	au.sidecarTokenGen++
	gen := au.sidecarTokenGen
	keepExistingToken := typedToken == "" && au.sidecarHasToken
	svc := f.svc
	store := f.secretStore()
	var effToken string
	ok := false
	a.fqRunSecretOp(store, func() error {
		switch {
		case typedToken != "":
			if err := store.Set(fqSidecarTokenKey, typedToken); err != nil {
				return err
			}
			effToken = typedToken
		case keepExistingToken:
			effToken = strings.TrimSpace(svc.SidecarConfig().Token)
			if effToken == "" {
				if v, err := store.Get(fqSidecarTokenKey); err == nil {
					effToken = strings.TrimSpace(v)
				}
			}
		}
		finalCfg := fq.SidecarConfig{
			BaseURL:     baseURL,
			ChapterPath: chapterPath,
			AllowRemote: allowRemote,
			Token:       effToken,
		}
		return svc.SetSidecarConfig(finalCfg)
	}, func(err error) {
		if a.fq != f || au.sidecarTokenGen != gen {
			return
		}
		au.sidecarBusy = false
		if err != nil {
			au.sidecarErr = "保存配置失败"
			au.sidecarErrDetail = err.Error()
			return
		}
		a.fqSidecarURL = baseURL
		a.fqSidecarChapterPath = chapterPath
		a.fqSidecarAllowRemote = allowRemote
		a.saveSettings()
		au.sidecarURL = baseURL
		au.sidecarPath = chapterPath
		au.sidecarToken = ""
		au.sidecarHasToken = effToken != ""
		au.sidecarTokenLoaded = true
		au.sidecarTokenProbed = true
		au.sidecarTestDone = false
		au.sidecarInfo = onOff(baseURL != "", "Sidecar 配置已保存", "已停用外部解析")
		a.toast = au.sidecarInfo
		ok = true
	})
	return ok
}

func (a *app) fqClearSidecarToken() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return
	}
	au := &f.authUI
	if au.sidecarBusy {
		return
	}
	au.sidecarBusy = true
	au.sidecarTokenGen++
	gen := au.sidecarTokenGen
	au.sidecarInfo = ""
	au.sidecarErr = ""
	au.sidecarErrDetail = ""
	svc := f.svc
	store := f.secretStore()
	a.fqRunSecretOp(store, func() error {
		if err := store.Delete(fqSidecarTokenKey); err != nil && !errors.Is(err, fq.ErrSecretNotFound) {
			return err
		}
		cfg := svc.SidecarConfig()
		cfg.Token = ""
		return svc.SetSidecarConfig(cfg)
	}, func(err error) {
		if a.fq != f || au.sidecarTokenGen != gen {
			return
		}
		au.sidecarBusy = false
		if err != nil {
			au.sidecarErr = "清除令牌失败"
			au.sidecarErrDetail = err.Error()
			return
		}
		au.sidecarToken = ""
		au.sidecarHasToken = false
		au.sidecarTestDone = false
		au.sidecarInfo = "已清除访问令牌"
		a.toast = "已清除 Sidecar 访问令牌"
	})
}

func (a *app) fqDisableSidecar() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return
	}
	au := &f.authUI
	if au.sidecarBusy {
		return
	}
	au.sidecarBusy = true
	au.sidecarTokenGen++
	gen := au.sidecarTokenGen
	au.sidecarInfo = ""
	au.sidecarErr = ""
	au.sidecarErrDetail = ""
	svc := f.svc
	store := f.secretStore()
	a.fqRunSecretOp(store, func() error {
		if err := store.Delete(fqSidecarTokenKey); err != nil && !errors.Is(err, fq.ErrSecretNotFound) {
			return err
		}
		return svc.SetSidecarConfig(fq.SidecarConfig{})
	}, func(err error) {
		if a.fq != f || au.sidecarTokenGen != gen {
			return
		}
		au.sidecarBusy = false
		if err != nil {
			au.sidecarErr = "停用失败"
			au.sidecarErrDetail = err.Error()
			return
		}
		a.fqSidecarURL = ""
		a.fqSidecarChapterPath = ""
		a.fqSidecarAllowRemote = false
		a.saveSettings()
		au.sidecarURL = ""
		au.sidecarPath = ""
		au.sidecarToken = ""
		au.sidecarAllowRemote = false
		au.sidecarHasToken = false
		au.sidecarTokenLoaded = true
		au.sidecarTokenProbed = true
		au.sidecarTestDone = false
		au.sidecarInfo = "已停用并清空外部解析配置"
		a.toast = au.sidecarInfo
	})
}

func (a *app) fqTestSidecar() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return
	}
	au := &f.authUI
	if au.sidecarTesting {
		return
	}
	au.sidecarInfo = ""
	au.sidecarErr = ""
	au.sidecarErrDetail = ""

	baseURL := strings.TrimSpace(au.sidecarURL)
	chapterPath := strings.TrimSpace(au.sidecarPath)
	typedToken := strings.TrimSpace(au.sidecarToken)
	allowRemote := au.sidecarAllowRemote
	if baseURL == "" {
		au.sidecarTestDone = false
		au.sidecarErr = "请先填写服务地址"
		return
	}
	draft := fq.SidecarConfig{
		BaseURL:     baseURL,
		ChapterPath: chapterPath,
		AllowRemote: allowRemote,
		Token:       typedToken,
	}
	if err := fq.ValidateSidecarConfig(draft); err != nil {
		au.sidecarTestDone = false
		au.sidecarErr = "配置校验失败"
		au.sidecarErrDetail = err.Error()
		return
	}

	au.sidecarTesting = true
	au.sidecarTestDone = false
	au.sidecarTestGen++
	gen := au.sidecarTestGen
	hasToken := au.sidecarHasToken
	svc := f.svc
	store := f.secretStore()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqSidecarTestTimeout)
		defer cancel()

		saved := svc.SidecarConfig()
		savedMatches := saved.BaseURL == baseURL &&
			saved.ChapterPath == chapterPath &&
			saved.AllowRemote == allowRemote &&
			(typedToken == "" || typedToken == saved.Token)

		var st fq.SidecarStatus
		if savedMatches {
			if hasToken && saved.Token == "" && store != nil {
				if v, err := store.Get(fqSidecarTokenKey); err == nil && strings.TrimSpace(v) != "" {
					saved.Token = strings.TrimSpace(v)
					_ = svc.SetSidecarConfig(saved)
				}
			}
			st = svc.TestSidecar(ctx)
		} else {
			if draft.Token == "" && hasToken {
				draft.Token = saved.Token
				if draft.Token == "" && store != nil {
					if v, err := store.Get(fqSidecarTokenKey); err == nil {
						draft.Token = strings.TrimSpace(v)
					}
				}
			}
			sc, err := fq.NewSidecarClient(draft, nil)
			if err != nil {
				st = fq.SidecarStatus{Enabled: true, BaseURL: baseURL, Error: err.Error()}
			} else {
				defer sc.CloseIdleConnections()
				st = sc.Health(ctx)
			}
		}

		a.post(func() {
			if a.fq != f || au.sidecarTestGen != gen {
				return
			}
			au.sidecarTesting = false
			au.sidecarTestDone = true
			au.sidecarStatus = st
		})
	}()
}

// --- Custom book source actions ---

func fqReadFileBounded(path string, maxBytes int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: file exceeds %d MiB", fq.ErrPayloadTooLarge, maxBytes>>20)
	}
	return data, nil
}

const fqMinimalSourceExampleJSON = `{
  "id": "demo_source",
  "name": "Demo Source",
  "base_url": "https://api.example.com",
  "enabled": true,
  "search_url": "/search?q={query}&page={page}",
  "search_mode": "json",
  "search": {
    "list": "data.items",
    "book_id": "id",
    "title": "title",
    "author": "author"
  }
}`

func fqFormatSourceImportErr(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	var se *fq.SourceImportError
	if errors.As(err, &se) {
		loc := se.Field
		if se.Index >= 0 {
			if loc != "" {
				loc = fmt.Sprintf(tl("第 %d 条 · %s"), se.Index+1, loc)
			} else {
				loc = fmt.Sprintf(tl("第 %d 条"), se.Index+1)
			}
		}
		if loc == "" {
			loc = tl("书源规则")
		} else if se.Index < 0 && se.Field == "url" {
			loc = tl("书源链接")
		}
		switch se.Kind {
		case fq.SourceErrURLInput:
			return "输入为链接而非 JSON", tl("请点击「从链接导入」下载书源 JSON，或粘贴 JSON 内容")
		case fq.SourceErrLegado:
			return "不支持 Legado 书源", tl("检测到 Legado（阅读）书源字段，当前仅支持 MyFanqie 声明式 JSON / 正则书源")
		case fq.SourceErrSyntax:
			if se.Line > 0 && se.Col > 0 {
				return "JSON 语法错误", fmt.Sprintf(tl("第 %d 行第 %d 列：%s"), se.Line, se.Col, se.Reason)
			}
			return "JSON 语法错误", se.Reason
		case fq.SourceErrVersion:
			return "书源格式版本不支持", fmt.Sprintf(tl("version=%d，当前仅支持版本 1"), se.Version)
		case fq.SourceErrSSRF:
			if se.Field == "url" {
				return "链接地址不安全", tl("链接被安全策略拦截（仅允许公开 http(s) 地址，禁止本机/内网/元数据地址）")
			}
			return "书源地址不安全", fmt.Sprintf(tl("%s 被安全策略拦截（默认禁止本机/内网/元数据地址；如为可信本机服务请设置 allow_local: true）"), loc)
		case fq.SourceErrURL:
			switch se.Reason {
			case "required":
				return "书源字段无效", fmt.Sprintf(tl("%s 不能为空"), loc)
			case "scheme must be http or https":
				return "书源地址无效", fmt.Sprintf(tl("%s 必须以 http:// 或 https:// 开头"), loc)
			case "userinfo not allowed":
				return "书源地址无效", fmt.Sprintf(tl("%s 不允许包含用户名或密码"), loc)
			case "refused HTTPS to HTTP redirect":
				return "书源地址无效", tl("不允许从 HTTPS 降级重定向到 HTTP")
			default:
				return "书源地址无效", fmt.Sprintf(tl("%s 格式不正确（%s）"), loc, se.Reason)
			}
		case fq.SourceErrRegex:
			if se.Reason == "too_long" {
				return "书源正则规则无效", fmt.Sprintf(tl("%s 长度超过 %d 字节上限"), loc, se.Limit)
			}
			return "书源正则规则无效", fmt.Sprintf(tl("%s 编译失败：%s"), loc, se.Reason)
		case fq.SourceErrLimit:
			switch se.Field {
			case "size":
				return "书源超出限制", fmt.Sprintf(tl("JSON 体积超过 %d MiB 上限"), se.Limit>>20)
			case "count":
				return "书源超出限制", fmt.Sprintf(tl("书源数量超过 %d 条上限"), se.Limit)
			default:
				return "书源超出限制", tl("超出导入体积或数量上限")
			}
		case fq.SourceErrField:
			switch se.Reason {
			case "required":
				return "书源字段无效", fmt.Sprintf(tl("%s 不能为空"), loc)
			case "invalid_token":
				return "书源字段无效", fmt.Sprintf(tl("%s 仅支持字母、数字、下划线或连字符"), loc)
			case "reserved":
				return "书源字段无效", fmt.Sprintf(tl("%s 不能使用保留名称 fanqie"), loc)
			case "invalid_mode":
				return "书源字段无效", fmt.Sprintf(tl("%s 只能为 json 或 regex"), loc)
			case "too_many":
				return "书源字段无效", fmt.Sprintf(tl("%s 数量超过 %d 个上限"), loc, se.Limit)
			case "invalid_header":
				return "书源字段无效", fmt.Sprintf(tl("%s 请求头名称或值不合法"), loc)
			case "forbidden_host":
				return "书源字段无效", fmt.Sprintf(tl("%s 禁止覆盖 Host 请求头"), loc)
			case "invalid_type":
				return "书源字段无效", fmt.Sprintf(tl("%s 字段类型不正确"), loc)
			case "entry_type":
				return "书源字段无效", fmt.Sprintf(tl("%s 必须为 JSON 对象"), loc)
			case "root_type":
				return "书源字段无效", tl("根节点必须为单个书源对象 {...}、数组 [...] 或包含 sources 的对象")
			}
		}
	}
	if errors.Is(err, fq.ErrPayloadTooLarge) {
		return "书源超出限制", fmt.Sprintf(tl("文件或 JSON 体积超过 %d MiB 上限"), fqMaxSourcesFileBytes>>20)
	}
	if errors.Is(err, fq.ErrNotFound) {
		return "下载书源失败", tl("链接返回 404，未找到书源 JSON")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "下载书源超时", tl("请求超时，请检查网络或链接是否可访问")
	}
	return "导入书源失败", strings.TrimPrefix(err.Error(), "fq: ")
}

func (a *app) fqImportSourcesBytes(data []byte) (int, error) {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return 0, errors.New("番茄小说服务未就绪")
	}
	au := &f.authUI
	au.sourceInfo = ""
	au.sourceErr = ""
	au.sourceErrDetail = ""
	if len(strings.TrimSpace(string(data))) == 0 {
		au.sourceErr = "请先提供书源 JSON 内容"
		return 0, errors.New("empty json")
	}
	n, err := f.svc.ImportSourcesJSON(data)
	if err != nil {
		au.sourceErr, au.sourceErrDetail = fqFormatSourceImportErr(err)
		return 0, err
	}
	f.reloadLocal()
	if n == 0 {
		au.sourceErr = "未在 JSON 中找到可导入的书源"
		return 0, nil
	}
	au.sourceInfo = fmt.Sprintf("已导入 %d 个自定义书源", n)
	au.sourceJSON = ""
	au.sourcePasteOpen = false
	a.toast = au.sourceInfo
	return n, nil
}

func (a *app) fqExportSourcesBytes() ([]byte, error) {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return nil, errors.New("番茄小说服务未就绪")
	}
	return f.svc.ExportSourcesJSON()
}

func (a *app) fqImportSourcesURLAction(rawURL string) {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	au := &f.authUI
	if au.sourceBusy {
		return
	}
	au.sourceInfo = ""
	au.sourceErr = ""
	au.sourceErrDetail = ""
	target := strings.TrimSpace(rawURL)
	if target == "" {
		au.sourceErr = "请先填写书源 JSON 链接"
		return
	}
	au.sourceBusy = true
	svc := f.svc
	importFn := fqImportSourcesURLFn
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqSourceURLTimeout)
		n, err := importFn(ctx, svc, target)
		cancel()
		a.post(func() {
			if a.fq != f {
				return
			}
			au.sourceBusy = false
			if err != nil {
				au.sourceErr, au.sourceErrDetail = fqFormatSourceImportErr(err)
				return
			}
			f.reloadLocal()
			if n == 0 {
				au.sourceErr = "未在 JSON 中找到可导入的书源"
				return
			}
			au.sourceInfo = fmt.Sprintf("已导入 %d 个自定义书源", n)
			au.sourceURL = ""
			au.sourceURLOpen = false
			au.sourceJSON = ""
			au.sourcePasteOpen = false
			a.toast = au.sourceInfo
		})
	}()
}

func (a *app) fqImportSourcesFileAction() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	au := &f.authUI
	if au.sourceBusy {
		return
	}
	au.sourceBusy = true
	win := a.win
	openFn := fqOpenDialogFn
	go func() {
		paths, err := openFn(mygo.OpenDialogOptions{
			Parent:  win,
			Title:   tl("导入自定义书源"),
			Filters: fqJSONFileFilters,
		})
		var data []byte
		if err == nil && len(paths) > 0 {
			data, err = fqReadFileBounded(paths[0], fqMaxSourcesFileBytes)
		}
		a.post(func() {
			if a.fq != f {
				return
			}
			au.sourceBusy = false
			if err != nil {
				if errors.Is(err, fq.ErrPayloadTooLarge) {
					au.sourceErr, au.sourceErrDetail = fqFormatSourceImportErr(err)
				} else {
					au.sourceErr = "读取书源文件失败"
					au.sourceErrDetail = err.Error()
				}
				return
			}
			if data != nil {
				_, _ = a.fqImportSourcesBytes(data)
			}
		})
	}()
}

func (a *app) fqExportSourcesFileAction() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	au := &f.authUI
	if au.sourceBusy {
		return
	}
	data, err := a.fqExportSourcesBytes()
	if err != nil {
		au.sourceErr = "导出书源失败"
		au.sourceErrDetail = err.Error()
		return
	}
	au.sourceBusy = true
	now := time.Now()
	win := a.win
	saveFn := fqSaveDialogFn
	go func() {
		dest, err := saveFn(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       tl("导出书源 JSON"),
			DefaultPath: "MyFanqie-书源-" + now.Format("20060102-1504") + ".json",
			Filters:     fqJSONFileFilters,
		})
		if err == nil && dest != "" {
			err = os.WriteFile(dest, data, 0o600)
		}
		a.post(func() {
			if a.fq != f {
				return
			}
			au.sourceBusy = false
			switch {
			case err != nil:
				au.sourceErr = "导出书源失败"
				au.sourceErrDetail = err.Error()
			case dest != "":
				au.sourceInfo = "已导出书源 JSON"
				a.toast = au.sourceInfo
			}
		})
	}()
}

func (a *app) fqToggleSourceEnabled(id string, enabled bool) {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return
	}
	au := &f.authUI
	au.sourceInfo = ""
	au.sourceErr = ""
	au.sourceErrDetail = ""
	if err := f.svc.SetSourceEnabled(id, enabled); err != nil {
		au.sourceErr = "更新书源状态失败"
		au.sourceErrDetail = err.Error()
		return
	}
	f.reloadLocal()
}

func (a *app) fqDeleteSource(id string) {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return
	}
	au := &f.authUI
	au.sourceInfo = ""
	au.sourceErr = ""
	au.sourceErrDetail = ""
	if err := f.svc.DeleteSource(id); err != nil {
		au.sourceErr = "删除书源失败"
		au.sourceErrDetail = err.Error()
		return
	}
	f.reloadLocal()
	au.sourceInfo = "已删除书源"
}

// --- Bookshelf JSON export / import ---

func (a *app) fqExportShelfBytes() ([]byte, error) {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return nil, errors.New("番茄小说服务未就绪")
	}
	return f.svc.ExportShelfJSON()
}

func (a *app) fqImportShelfBytes(data []byte) (items, bookmarks int, err error) {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		return 0, 0, errors.New("番茄小说服务未就绪")
	}
	items, bookmarks, err = f.svc.ImportShelfJSON(data)
	if err != nil {
		return 0, 0, err
	}
	f.reloadLocal()
	if bookmarks > 0 {
		a.toast = fmt.Sprintf("已导入 %d 本书籍与 %d 条书签", items, bookmarks)
	} else {
		a.toast = fmt.Sprintf("已导入 %d 本书籍", items)
	}
	return items, bookmarks, nil
}

func (a *app) fqExportShelfAction() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	au := &f.authUI
	if au.shelfBusy {
		return
	}
	data, err := a.fqExportShelfBytes()
	if err != nil {
		a.toast = "导出书架失败：" + err.Error()
		return
	}
	au.shelfBusy = true
	now := time.Now()
	win := a.win
	saveFn := fqSaveDialogFn
	go func() {
		dest, err := saveFn(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       tl("导出书架备份"),
			DefaultPath: "MyFanqie-书架备份-" + now.Format("20060102-1504") + ".json",
			Filters:     fqJSONFileFilters,
		})
		if err == nil && dest != "" {
			err = os.WriteFile(dest, data, 0o600)
		}
		a.post(func() {
			if a.fq == f {
				au.shelfBusy = false
			}
			switch {
			case err != nil:
				a.toast = "导出书架失败：" + err.Error()
			case dest != "":
				a.toast = "已导出书架备份"
			}
		})
	}()
}

func (a *app) fqImportShelfAction() {
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	au := &f.authUI
	if au.shelfBusy {
		return
	}
	au.shelfBusy = true
	win := a.win
	openFn := fqOpenDialogFn
	go func() {
		paths, err := openFn(mygo.OpenDialogOptions{
			Parent:  win,
			Title:   tl("导入书架备份"),
			Filters: fqJSONFileFilters,
		})
		var data []byte
		if err == nil && len(paths) > 0 {
			data, err = fqReadFileBounded(paths[0], fqMaxShelfFileBytes)
		}
		a.post(func() {
			if a.fq == f {
				au.shelfBusy = false
			}
			if err == nil && data != nil {
				_, _, err = a.fqImportShelfBytes(data)
			}
			if err != nil {
				a.toast = "导入书架失败：" + fqShelfImportErrText(err)
			}
		})
	}()
}

// fqShelfImportErrText says why a picked file is not a shelf backup (#341):
// users pick novel text or book sources here, which belong elsewhere.
func fqShelfImportErrText(err error) string {
	switch {
	case errors.Is(err, fq.ErrPayloadTooLarge):
		return fmt.Sprintf("文件太大（上限 %d MiB）。这里只导入「导出」生成的书架备份，不支持小说正文；书源请到顶栏「书源」导入", fqMaxShelfFileBytes>>20)
	case errors.Is(err, fq.ErrNotShelfBackup):
		return "这不是书架备份。这里只导入「导出」生成的书架备份，不支持小说正文；书源请到顶栏「书源」导入"
	}
	return err.Error()
}

// --- Modal dialog rendering ---

func (a *app) fqDialogs(c *ui.Context) {
	if a.fq == nil {
		return
	}
	a.fqEnsureSidecarTokenLoaded(false)
	a.fqAuthDialog(c)
	a.fqSourcesDialog(c)
}

func fqModalBanner(c *ui.Context, col ui.Color, msg, detail string) {
	ui.Column(c).FillWidth().Padding(9, 12).Gap(3).Radius(10).
		Background(col.Alpha(0.11)).Border(1, col.Alpha(0.32)).Children(func() {
		if msg != "" {
			ui.Text(c, tl(msg)).FontSize(12).FontWeight(500).TextColor(col).LineHeight(1.4)
		}
		if detail != "" {
			rawText(c, detail).FontSize(11.5).TextColor(pal.muted).LineHeight(1.35).MaxLines(3)
		}
	})
}

func fqModalTextField(c *ui.Context, key string, value *string, h *ui.Handle, label, placeholder string, secret bool) {
	focused := c.Focused(*h)
	ui.Column(c.Key(key + "-field")).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tl(label)).FontSize(12).FontWeight(600).TextColor(pal.text)
		ui.Row(c.Key(key+"-box")).FillWidth().Height(36).PaddingX(11).Radius(9).AlignItems(ui.Center).
			Background(onOff(focused, pal.searchFocus, pal.searchTint)).
			Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
			in := ui.TextInputBase(c.Key(key), value).Bind(h).Grow(1).MinWidth(0).
				FontSize(12.5).Placeholder(tl(placeholder)).Label(tl(label))
			if secret {
				in.Password()
			}
		})
	})
}

func fqPrimaryBtn(c *ui.Context, key, label string, disabled bool) bool {
	b := ui.ButtonBase(c.Key(key)).Height(34).PaddingX(14).Radius(9).Center().FocusRing(false).
		Disabled(disabled).Label(tl(label))
	switch {
	case disabled:
		b.Background(pal.accent.Alpha(0.38))
	case b.Hovered():
		b.Background(pal.accent.Alpha(0.88))
	default:
		b.Background(pal.accent)
	}
	b.Children(func() {
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(600).TextColor(white).SingleLine()
	})
	return !disabled && b.Clicked()
}

func (a *app) fqAuthDialog(c *ui.Context) {
	f := a.fq
	if f == nil || !f.authUI.authOpen {
		return
	}
	au := &f.authUI
	webAvail := fqWebViewAvailableFn()
	showWeb := webAvail && au.reloginExpanded && au.authTab == fqAuthTabWeb
	winW, winH := c.Size()

	dlg := ui.DialogBase(c.Key("fq-auth-dlg"), &au.authOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.52))
		panel.Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 20, 48, -12, pal.cardShadow).AlignItems(ui.Stretch).
			Label(tl("番茄小说网页账号"))
		if showWeb {
			panel.Width(min(920, max(400, winW-48))).Height(min(720, max(460, winH-48))).
				Padding(16, 18).Gap(12).Radius(16).Clip()
		} else {
			panel.Width(min(480, max(360, winW-48))).MaxHeight(max(360, winH-64)).
				Padding(20, 22).Gap(14).Radius(18)
		}

		// Header
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				if fanqieLogo != nil {
					ui.Image(c, fanqieLogo).Size(22, 22).Radius(6).Fit(ui.Cover)
				}
				ui.Text(c, tl("番茄小说网页账号")).FontSize(15.5).FontWeight(700).TextColor(pal.strong).SingleLine()
			})
			if iconButton(c.Key("fq-auth-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				a.fqCloseAuthDialog()
			}
		})
		if !au.authOpen {
			return
		}

		if kerr := f.keychainUnavailableErr(); kerr != nil {
			fqModalBanner(c, fqWarnColor, "系统钥匙串不可用，登录凭证暂无法持久保存", kerr.Error())
		}

		// Current auth status card
		st := f.authStatus
		if st.Authenticated || st.Expired {
			ui.Column(c.Key("fq-auth-status")).FillWidth().Padding(12, 14).Gap(10).Radius(12).
				Background(pal.hover).Border(1, onOff(st.Expired, fqWarnColor.Alpha(0.45), pal.hairline)).Shrink(0).Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(36, 36).Radius(18).Center().
						Background(onOff(st.Expired, fqWarnColor.Alpha(0.16), pal.accent.Alpha(0.14))).Children(func() {
						ui.Icon(c, iconUser).Size(17, 17).TextColor(onOff(st.Expired, fqWarnColor, pal.accent))
					})
					ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							if strings.TrimSpace(st.Nickname) != "" {
								rawText(c, st.Nickname).FontSize(14).FontWeight(700).TextColor(pal.strong).SingleLine()
							} else {
								ui.Text(c, tl("已保存网页凭证")).FontSize(14).FontWeight(700).TextColor(pal.strong).SingleLine()
							}
							if st.IsVIP {
								ui.Row(c).Height(19).PaddingX(6).Radius(5).AlignItems(ui.Center).
									Background(fqWarnColor.Alpha(0.18)).Children(func() {
									ui.Text(c, "SVIP").FontSize(10.5).FontWeight(700).TextColor(fqWarnColor).SingleLine()
								})
							} else if st.Authenticated {
								ui.Row(c).Height(19).PaddingX(6).Radius(5).AlignItems(ui.Center).
									Background(pal.pillBg).Border(1, pal.hairline).Children(func() {
									ui.Text(c, tl("免费账号")).FontSize(10.5).FontWeight(500).TextColor(pal.muted).SingleLine()
								})
							}
						})
						meta := fmt.Sprintf("已保存 %d 项白名单 Cookie（仅存系统钥匙串）", st.CookieCount)
						if !st.VerifiedAt.IsZero() {
							meta = fmt.Sprintf("上次验证：%s · %d 项凭证", st.VerifiedAt.Local().Format("01-02 15:04"), st.CookieCount)
						}
						ui.Text(c, tl(meta)).FontSize(11.5).TextColor(pal.muted).SingleLine()
					})
				})
				if st.Expired {
					fqModalBanner(c, fqWarnColor, "网页登录态已过期或失效，请重新登录或更新 Cookie", "")
				}
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					if ui.Button(c.Key("fq-auth-verify"), tl(onOff(au.authBusy, "验证中…", "验证登录态"))).Disabled(au.authBusy).Clicked() {
						a.fqVerifyAuthSession()
					}
					if ui.Button(c.Key("fq-auth-logout"), tl("退出登录")).Disabled(au.authBusy).Clicked() {
						a.fqLogout()
					}
					ui.Spacer(c)
					if st.Authenticated && !st.Expired {
						toggleLabel := onOff(au.reloginExpanded, "收起登录", "切换账号")
						if ui.Button(c.Key("fq-auth-relogin-toggle"), tl(toggleLabel)).Clicked() {
							au.reloginExpanded = !au.reloginExpanded
							if !au.reloginExpanded {
								a.fqCloseWebLogin()
							} else if au.authTab == fqAuthTabWeb {
								a.fqOpenWebLogin()
							}
						}
					}
				})
			})
		} else {
			ui.Text(c, tl("免费章节默认无需登录即可直接阅读；登录网页账号用于回退读取及已购 / SVIP 付费内容，凭证仅保存在本机系统钥匙串")).
				FontSize(12).LineHeight(1.45).TextColor(pal.muted)
		}

		if au.authInfo != "" {
			fqModalBanner(c, fqOKColor, au.authInfo, "")
		}
		if au.authErr != "" {
			fqModalBanner(c, fqErrColor, au.authErr, au.authErrDetail)
		}

		if !au.reloginExpanded {
			return
		}

		// Login path tabs (WebView shown only when runtime reports available)
		if webAvail {
			ui.Row(c.Key("fq-auth-tabs")).FillWidth().Padding(3).Gap(4).Radius(10).Shrink(0).
				Background(pal.hover).Border(1, pal.hairline).Children(func() {
				seg := func(key, label string, tab fqAuthTab) {
					active := au.authTab == tab
					btn := ui.ButtonBase(c.Key(key)).Grow(1).Basis(0).Height(30).Radius(8).
						Center().FocusRing(false).Label(tl(label))
					if active {
						btn.Background(pal.popover).Border(1, pal.hairline)
					} else if btn.Hovered() {
						btn.Background(pal.press)
					}
					btn.Children(func() {
						ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(active, 600, 500)).
							TextColor(onOff(active, pal.accent, pal.muted)).SingleLine()
					})
					if btn.Clicked() {
						a.fqSwitchAuthTab(tab)
					}
				}
				seg("fq-auth-tab-web", "网页登录", fqAuthTabWeb)
				seg("fq-auth-tab-cookie", "粘贴 Cookie", fqAuthTabCookie)
			})
		} else {
			ui.Text(c, tl("当前环境不支持内置网页视图，请从浏览器复制 Cookie 粘贴导入")).
				FontSize(11.5).TextColor(pal.faint)
		}

		if showWeb {
			a.fqAuthWebBody(c, au)
		} else {
			a.fqAuthCookieBody(c, au)
		}
	})
	if dlg.Dismissed() {
		a.fqCloseAuthDialog()
	}
}

func (a *app) fqAuthWebBody(c *ui.Context, au *fqAuthUIState) {
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		if au.webStatus != "" {
			ui.Text(c, tl(au.webStatus)).FontSize(12).TextColor(pal.muted).Grow(1).Shrink(1).MinWidth(0)
		} else {
			ui.Box(c).Grow(1)
		}
		busy := au.authBusy || au.webPhase == fqWebPreparing || au.webPhase == fqWebVerifying
		if ui.Button(c.Key("fq-web-reload"), tl("刷新")).Disabled(busy).Clicked() {
			a.fqOpenWebLogin()
		}
		if fqPrimaryBtn(c, "fq-web-import", onOff(au.webPhase == fqWebVerifying, "验证中…", "已完成登录，导入凭证"), busy || au.webView == nil) {
			a.fqImportWebViewCookies()
		}
	})
	if au.webErr != "" {
		rawText(c, au.webErr).FontSize(11.5).TextColor(fqErrColor).MaxLines(3)
	}
	if au.webView != nil {
		ui.WebView(c.Key("fq-web-login-view"), au.webView).FillWidth().Grow(1)
	} else {
		ui.Column(c).FillWidth().Grow(1).Center().Padding(24).Radius(10).Background(pal.hover).Children(func() {
			ui.Text(c, tl(fqFirstNonEmpty(au.webStatus, "正在准备番茄小说官网登录页…"))).
				FontSize(13).TextColor(pal.muted).TextAlign(ui.Center)
		})
	}
}

func (a *app) fqAuthCookieBody(c *ui.Context, au *fqAuthUIState) {
	ui.Column(c.Key("fq-cookie-form")).FillWidth().Gap(8).Children(func() {
		ui.Text(c, tl("浏览器 Cookie")).FontSize(12).FontWeight(600).TextColor(pal.text)
		focused := c.Focused(au.cookieBox)
		ui.Row(c.Key("fq-cookie-box")).FillWidth().MinHeight(82).Padding(9, 11).Radius(10).
			Background(onOff(focused, pal.searchFocus, pal.searchTint)).
			Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
			ui.TextAreaBase(c.Key("fq-cookie-input"), &au.cookieInput).Bind(&au.cookieBox).
				Grow(1).MinWidth(0).MaxHeight(120).FontSize(12).
				Placeholder(tl("粘贴 fanqienovel.com 的 Cookie（如 sessionid=...; sid_tt=...）")).
				Label(tl("浏览器 Cookie"))
		})
		ui.Text(c, tl("仅保留白名单会话字段，保存后不会回显明文 Cookie")).
			FontSize(11.5).TextColor(pal.faint)
		ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("fq-cookie-cancel"), tl("取消")).Clicked() {
				a.fqCloseAuthDialog()
			}
			disabled := au.authBusy || strings.TrimSpace(au.cookieInput) == ""
			if fqPrimaryBtn(c, "fq-cookie-save", onOff(au.authBusy, "验证中…", "保存并验证"), disabled) {
				a.fqSaveAuthCookie()
			}
		})
	})
}

func (a *app) fqSourcesDialog(c *ui.Context) {
	f := a.fq
	if f == nil || !f.authUI.sourcesOpen {
		return
	}
	au := &f.authUI
	winW, winH := c.Size()

	dlg := ui.DialogBase(c.Key("fq-sources-dlg"), &au.sourcesOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.52))
		panel.Width(min(620, max(380, winW-48))).MaxHeight(min(680, max(420, winH-64))).
			Padding(20, 22).Gap(14).Radius(18).AlignItems(ui.Stretch).
			Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 20, 48, -12, pal.cardShadow).Label(tl("书源与外部解析"))

		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).FillWidth().Shrink(1).MinHeight(0).AlignItems(ui.Stretch).Gap(14).Background(ui.Transparent).Children(func() {
			// Header
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Icon(c, iconLayers).Size(17, 17).TextColor(pal.accent)
					ui.Text(c, tl("书源与外部解析")).FontSize(16).FontWeight(700).TextColor(pal.strong).SingleLine()
				})
				if iconButton(c.Key("fq-sources-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
					a.fqCloseSourcesDialog()
				}
			})
			if !au.sourcesOpen {
				return
			}

			// Two tabs: 外部解析 (Sidecar) | 自定义书源
			ui.Row(c.Key("fq-sources-tabs")).FillWidth().Padding(3).Gap(4).Radius(10).Shrink(0).
				Background(pal.hover).Border(1, pal.hairline).Children(func() {
				seg := func(key, label string, badge string, tab fqSourcesTab) {
					active := au.sourcesTab == tab
					btn := ui.ButtonBase(c.Key(key)).Grow(1).Basis(0).Height(32).Radius(8).
						Center().Gap(6).FocusRing(false).Label(tl(label))
					if active {
						btn.Background(pal.popover).Border(1, pal.hairline)
					} else if btn.Hovered() {
						btn.Background(pal.press)
					}
					btn.Children(func() {
						ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(active, 600, 500)).
							TextColor(onOff(active, pal.accent, pal.muted)).SingleLine()
						if badge != "" {
							ui.Row(c).Height(18).PaddingX(5).Radius(9).AlignItems(ui.Center).
								Background(onOff(active, pal.accent.Alpha(0.14), pal.pillBg)).Children(func() {
								rawText(c, badge).FontSize(10.5).FontWeight(600).TextColor(onOff(active, pal.accent, pal.muted)).SingleLine()
							})
						}
					})
					if btn.Clicked() {
						au.sourcesTab = tab
						au.sourcesScroll = ui.ScrollState{}
					}
				}
				sidecarBadge := ""
				if strings.TrimSpace(a.fqSidecarURL) != "" {
					sidecarBadge = "ON"
				}
				srcBadge := ""
				if len(f.sources) > 0 {
					srcBadge = fmt.Sprintf("%d/%d", len(f.enabledCustomSources()), len(f.sources))
				}
				seg("fq-src-tab-sidecar", "外部解析 (Sidecar)", sidecarBadge, fqSourcesTabSidecar)
				seg("fq-src-tab-custom", "自定义书源", srcBadge, fqSourcesTabCustom)
			})

			ui.Scroll(c.Key("fq-sources-scroll")).Shrink(1).MinHeight(0).TrackScroll(&au.sourcesScroll).Gap(12).Children(func() {
				if au.sourcesTab == fqSourcesTabSidecar {
					a.fqSidecarTabBody(c, f, au)
				} else {
					a.fqCustomSourcesTabBody(c, f, au)
				}
			})
		})
	})
	if dlg.Dismissed() {
		a.fqCloseSourcesDialog()
	}
}

func (a *app) fqSidecarTabBody(c *ui.Context, f *fqApp, au *fqAuthUIState) {
	ui.Text(c, tl("连接本机独立运行的 HTTP 全文服务（例如自建 GPL 侧车服务）；留空则默认使用内置阅读通道，并在需要时回退官网网页接口")).
		FontSize(12).LineHeight(1.45).TextColor(pal.muted)

	if kerr := f.keychainUnavailableErr(); kerr != nil {
		fqModalBanner(c, fqWarnColor, "系统钥匙串不可用，访问令牌暂无法持久保存", kerr.Error())
	}

	fqModalTextField(c, "fq-sidecar-url", &au.sidecarURL, &au.sidecarURLBox,
		"服务地址", "http://127.0.0.1:8080", false)
	fqModalTextField(c, "fq-sidecar-path", &au.sidecarPath, &au.sidecarPathBox,
		"章节路径模板（可选）", "/api/chapter?book_id={book_id}&item_id={item_id}", false)

	// Masked bearer token field + 清除令牌 button if saved in Keychain
	ui.Column(c.Key("fq-sidecar-token-field")).FillWidth().Gap(5).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("访问令牌（仅存系统钥匙串）")).FontSize(12).FontWeight(600).TextColor(pal.text).Grow(1)
			if au.sidecarHasToken {
				ui.Text(c, tl("已保存")).FontSize(11).FontWeight(600).TextColor(fqOKColor)
			}
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			focused := c.Focused(au.sidecarTokenBox)
			tokenPH := onOff(au.sidecarHasToken, "已保存令牌（留空保持不变）", "可选，Bearer Token")
			ui.Row(c.Key("fq-sidecar-token-box")).Grow(1).MinWidth(0).Height(36).PaddingX(11).Radius(9).AlignItems(ui.Center).
				Background(onOff(focused, pal.searchFocus, pal.searchTint)).
				Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
				ui.TextInputBase(c.Key("fq-sidecar-token"), &au.sidecarToken).Bind(&au.sidecarTokenBox).
					Grow(1).MinWidth(0).FontSize(12.5).Password().
					Placeholder(tl(tokenPH)).Label(tl("访问令牌"))
			})
			if au.sidecarHasToken {
				if ui.Button(c.Key("fq-sidecar-clear-token"), tl("清除令牌")).Disabled(au.sidecarBusy).Clicked() {
					a.fqClearSidecarToken()
				}
			}
		})
	})

	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Checkbox(c.Key("fq-sidecar-remote"), &au.sidecarAllowRemote, tl("允许非本机地址"))
		if au.sidecarAllowRemote {
			fqModalBanner(c, fqWarnColor, "注意：开启后将允许向局域网或公网地址发送章节请求与访问令牌，请仅连接你信任的服务并优先使用 HTTPS", "")
		}
	})

	if au.sidecarInfo != "" {
		fqModalBanner(c, fqOKColor, au.sidecarInfo, "")
	}
	if au.sidecarErr != "" {
		fqModalBanner(c, fqErrColor, au.sidecarErr, au.sidecarErrDetail)
	}
	if au.sidecarTestDone {
		if au.sidecarStatus.Healthy {
			fqModalBanner(c, fqOKColor, fmt.Sprintf("连接正常 · %d ms", au.sidecarStatus.LatencyMs), "")
		} else {
			fqModalBanner(c, fqErrColor, "连接失败", au.sidecarStatus.Error)
		}
	}

	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if fqPrimaryBtn(c, "fq-sidecar-save", onOff(au.sidecarBusy, "保存中…", "保存配置"), au.sidecarBusy) {
			a.fqSaveSidecarConfig()
		}
		if ui.Button(c.Key("fq-sidecar-test"), tl(onOff(au.sidecarTesting, "测试中…", "测试连接"))).Disabled(au.sidecarTesting || au.sidecarBusy).Clicked() {
			a.fqTestSidecar()
		}
		ui.Spacer(c)
		canDisable := strings.TrimSpace(a.fqSidecarURL) != "" || strings.TrimSpace(au.sidecarURL) != "" || au.sidecarHasToken
		if ui.Button(c.Key("fq-sidecar-disable"), tl("停用并清空")).Disabled(au.sidecarBusy || !canDisable).Clicked() {
			a.fqDisableSidecar()
		}
	})

	// Collapsible open HTTP JSON contract note
	ui.Column(c.Key("fq-sidecar-spec")).FillWidth().Radius(10).Background(pal.hover).Border(1, pal.hairline).Clip().Children(func() {
		hdr := ui.ButtonBase(c.Key("fq-sidecar-spec-toggle")).FillWidth().Row().Height(36).PaddingX(12).Gap(8).
			AlignItems(ui.Center).FocusRing(false).Label(tl("查看开放 HTTP 接口约定"))
		if hdr.Hovered() {
			hdr.Background(pal.press)
		}
		hdr.Children(func() {
			ui.Icon(c, onOff(au.sidecarSpecOpen, iconChevronDown, iconNext)).Size(13, 13).TextColor(pal.muted)
			ui.Text(c, tl("查看开放 HTTP 接口约定")).FontSize(12).FontWeight(500).TextColor(pal.text).Grow(1)
		})
		if hdr.Clicked() {
			au.sidecarSpecOpen = !au.sidecarSpecOpen
		}
		if au.sidecarSpecOpen {
			ui.Box(c).Height(1).Background(pal.hairline)
			ui.Column(c).FillWidth().Padding(10, 12).Gap(5).Children(func() {
				ui.Text(c, "GET /health  ->  HTTP 200 OK").FontSize(11.5).TextColor(pal.muted)
				ui.Text(c, "GET /api/chapter?book_id={book_id}&item_id={item_id}").FontSize(11.5).TextColor(pal.muted)
				ui.Text(c, "Authorization: Bearer <token>").FontSize(11.5).TextColor(pal.faint)
				ui.Text(c, `{"title":"...","content":"..."|"paragraphs":["..."],"locked":false}`).FontSize(11.5).TextColor(pal.text)
			})
		}
	})
}

func (a *app) fqCustomSourcesTabBody(c *ui.Context, f *fqApp, au *fqAuthUIState) {
	ui.Text(c, tl("仅支持 MyFanqie 声明式 JSON / 正则规则，支持文件、链接与粘贴导入，不执行 JavaScript；暂不支持 Legado（阅读）书源")).
		FontSize(12).LineHeight(1.45).TextColor(pal.muted)

	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if ui.Button(c.Key("fq-src-import-file"), tl("从文件导入 JSON")).Disabled(au.sourceBusy).Clicked() {
			a.fqImportSourcesFileAction()
		}
		if ui.Button(c.Key("fq-src-url-toggle"), tl("从链接导入")).Disabled(au.sourceBusy).Clicked() {
			au.sourceURLOpen = !au.sourceURLOpen
			if au.sourceURLOpen {
				au.sourcePasteOpen = false
			}
			au.sourceErr = ""
			au.sourceErrDetail = ""
		}
		if ui.Button(c.Key("fq-src-paste-toggle"), tl("粘贴 JSON 导入")).Disabled(au.sourceBusy).Clicked() {
			au.sourcePasteOpen = !au.sourcePasteOpen
			if au.sourcePasteOpen {
				au.sourceURLOpen = false
			}
			au.sourceErr = ""
			au.sourceErrDetail = ""
		}
		ui.Spacer(c)
		if ui.Button(c.Key("fq-src-export-file"), tl("导出书源 JSON")).Disabled(au.sourceBusy || len(f.sources) == 0).Clicked() {
			a.fqExportSourcesFileAction()
		}
	})

	if au.sourceURLOpen {
		ui.Column(c.Key("fq-src-url-panel")).FillWidth().Padding(10, 12).Gap(8).Radius(10).
			Background(pal.hover).Border(1, pal.hairline).Children(func() {
			focused := c.Focused(au.sourceURLBox)
			ui.Row(c.Key("fq-src-url-box")).FillWidth().Height(36).PaddingX(10).Radius(8).AlignItems(ui.Center).
				Background(onOff(focused, pal.searchFocus, pal.searchTint)).
				Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
				ui.TextInputBase(c.Key("fq-src-url-input"), &au.sourceURL).Bind(&au.sourceURLBox).
					Grow(1).MinWidth(0).FontSize(12).
					Placeholder("https://example.com/myfanqie-sources.json").
					Label(tl("书源链接"))
			})
			ui.Text(c, tl("仅允许公开 http(s) 链接（禁止本机/内网地址，上限 4 MiB），不执行 JavaScript；不支持 Legado 书源")).
				FontSize(11.5).LineHeight(1.35).TextColor(pal.muted)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("fq-src-url-cancel"), tl("取消")).Disabled(au.sourceBusy).Clicked() {
					au.sourceURL = ""
					au.sourceURLOpen = false
				}
				if fqPrimaryBtn(c, "fq-src-url-confirm", onOff(au.sourceBusy, "导入中…", "确认导入"), au.sourceBusy || strings.TrimSpace(au.sourceURL) == "") {
					a.fqImportSourcesURLAction(au.sourceURL)
				}
			})
		})
	}

	if au.sourcePasteOpen {
		isURLInput := fq.LooksLikeSourceURL(au.sourceJSON)
		ui.Column(c.Key("fq-src-paste-panel")).FillWidth().Padding(10, 12).Gap(8).Radius(10).
			Background(pal.hover).Border(1, pal.hairline).Children(func() {
			focused := c.Focused(au.sourceJSONBox)
			ui.Row(c.Key("fq-src-json-box")).FillWidth().MinHeight(112).Padding(8, 10).Radius(8).
				Background(onOff(focused, pal.searchFocus, pal.searchTint)).
				Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
				ui.TextAreaBase(c.Key("fq-src-json-input"), &au.sourceJSON).Bind(&au.sourceJSONBox).
					Grow(1).MinWidth(0).MaxHeight(180).FontSize(12).
					Placeholder(tl("粘贴单个书源 {...}、数组 [...]、包含 sources 的 JSON，或 http(s) 链接")).
					Label(tl("书源 JSON"))
			})
			if isURLInput {
				ui.Text(c, tl("检测到 http(s) 链接，点击下方按钮将安全下载并校验 JSON（不支持 Legado 书源）")).
					FontSize(11.5).LineHeight(1.35).TextColor(pal.muted)
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("fq-src-paste-cancel"), tl("取消")).Disabled(au.sourceBusy).Clicked() {
					au.sourceJSON = ""
					au.sourcePasteOpen = false
				}
				confirmLabel := onOff(au.sourceBusy, "导入中…", onOff(isURLInput, "下载并导入", "确认导入"))
				if fqPrimaryBtn(c, "fq-src-paste-confirm", confirmLabel, au.sourceBusy || strings.TrimSpace(au.sourceJSON) == "") {
					if isURLInput {
						a.fqImportSourcesURLAction(au.sourceJSON)
					} else {
						_, _ = a.fqImportSourcesBytes([]byte(au.sourceJSON))
					}
				}
			})
		})
	}

	if au.sourceInfo != "" {
		fqModalBanner(c, fqOKColor, au.sourceInfo, "")
	}
	if au.sourceErr != "" {
		fqModalBanner(c, fqErrColor, au.sourceErr, au.sourceErrDetail)
	}

	// Collapsible minimal book source JSON example
	ui.Column(c.Key("fq-src-example")).FillWidth().Radius(10).Background(pal.hover).Border(1, pal.hairline).Clip().Children(func() {
		hdr := ui.ButtonBase(c.Key("fq-src-example-toggle")).FillWidth().Row().Height(36).PaddingX(12).Gap(8).
			AlignItems(ui.Center).FocusRing(false).Label(tl("查看最小书源 JSON 示例"))
		if hdr.Hovered() {
			hdr.Background(pal.press)
		}
		hdr.Children(func() {
			ui.Icon(c, onOff(au.sourceExampleOpen, iconChevronDown, iconNext)).Size(13, 13).TextColor(pal.muted)
			ui.Text(c, tl("查看最小书源 JSON 示例")).FontSize(12).FontWeight(500).TextColor(pal.text).Grow(1)
		})
		if hdr.Clicked() {
			au.sourceExampleOpen = !au.sourceExampleOpen
		}
		if au.sourceExampleOpen {
			ui.Box(c).Height(1).Background(pal.hairline)
			ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Children(func() {
				rawText(c, fqMinimalSourceExampleJSON).FontSize(11.5).LineHeight(1.4).TextColor(pal.muted)
				ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
					if ui.Button(c.Key("fq-src-fill-example"), tl("填入输入框")).Clicked() {
						au.sourceURLOpen = false
						au.sourcePasteOpen = true
						au.sourceJSON = fqMinimalSourceExampleJSON
						au.sourceErr = ""
						au.sourceErrDetail = ""
					}
				})
			})
		}
	})

	if len(f.sources) == 0 {
		ui.Column(c.Key("fq-src-empty")).FillWidth().Padding(28, 16).Gap(6).Radius(12).Center().
			Background(pal.hover).Border(1, pal.hairline).Children(func() {
			ui.Icon(c, iconLayers).Size(24, 24).TextColor(pal.faint)
			ui.Text(c, tl("还没有自定义书源")).FontSize(13.5).FontWeight(600).TextColor(pal.text)
			ui.Text(c, tl("点击上方按钮从文件、链接或剪贴板导入 JSON 书源规则")).FontSize(12).TextColor(pal.muted)
		})
		return
	}

	ui.Column(c.Key("fq-src-list")).FillWidth().Gap(8).Children(func() {
		for _, src := range f.sources {
			src := src
			ui.Row(c.Key("fq-src-row:"+src.ID)).FillWidth().Padding(10, 12).Gap(10).Radius(10).
				AlignItems(ui.Center).Background(pal.hover).Border(1, pal.hairline).Children(func() {
				ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						rawText(c, fqFirstNonEmpty(src.Name, src.ID)).FontSize(13).FontWeight(600).
							TextColor(onOff(src.Enabled, pal.strong, pal.muted)).SingleLine()
						if src.AllowLocal {
							ui.Row(c).Height(18).PaddingX(5).Radius(4).AlignItems(ui.Center).
								Background(fqWarnColor.Alpha(0.16)).Children(func() {
								ui.Text(c, tl("允许本地")).FontSize(10).FontWeight(600).TextColor(fqWarnColor).SingleLine()
							})
						}
					})
					rawText(c, src.BaseURL).FontSize(11.5).TextColor(pal.faint).SingleLine()
				})
				enabled := src.Enabled
				if ui.Switch(c.Key("fq-src-toggle:"+src.ID), &enabled).Label(rawStr(fqFirstNonEmpty(src.Name, src.ID))).Changed() {
					a.fqToggleSourceEnabled(src.ID, enabled)
				}
				delBtn := ui.ButtonBase(c.Key("fq-src-del:"+src.ID)).Size(28, 28).Radius(7).Center().
					FocusRing(false).Label(tl("删除书源")).Tooltip(tl("删除书源"))
				if delBtn.Hovered() {
					delBtn.Background(fqErrColor.Alpha(0.12))
				}
				delBtn.Children(func() {
					ui.Icon(c, iconTrash).Size(13.5, 13.5).TextColor(onOff(delBtn.Hovered(), fqErrColor, pal.faint))
				})
				if delBtn.Clicked() {
					a.fqDeleteSource(src.ID)
				}
			})
		}
	})
}

// --- Settings integration (设置 → 频道与账号 → 番茄小说) ---

func (a *app) fqSettingsExtra(c *ui.Context, group func(string, func()), row func(string, string, func())) {
	// Never call ensureFQ() passively during settings rendering so opening
	// settings in another mode does not touch the OS Keychain.
	f := a.fq
	group("番茄小说 · 账号与扩展", func() {
		acctNote := "未登录（免费章节可直接阅读），点击可保存网页账号凭证"
		signedOrExpired := false
		nick := ""
		if f != nil && f.svc != nil {
			st := f.authStatus
			signedOrExpired = st.Authenticated || st.Expired
			nick = strings.TrimSpace(st.Nickname)
			switch {
			case st.Expired:
				acctNote = "登录态已过期，请重新登录"
			case st.Authenticated && st.IsVIP:
				acctNote = "已登录（SVIP 会员）"
			case st.Authenticated:
				acctNote = "已登录（免费账号，免费章节可直接阅读）"
			default:
				acctNote = "未登录（免费章节可直接阅读）"
			}
		}
		row("网页账号", acctNote, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if signedOrExpired && nick != "" {
					rawText(c, nick).FontSize(12).TextColor(pal.muted).SingleLine().MaxWidth(110)
				}
				if ui.Button(c.Key("fq-set-auth"), tl("登录 / 管理")).Clicked() {
					a.fqOpenAuthDialog()
				}
				if signedOrExpired {
					if ui.Button(c.Key("fq-set-logout"), tl("退出")).Clicked() {
						a.fqLogout()
					}
				}
			})
		})

		sidecarConfigured := strings.TrimSpace(a.fqSidecarURL) != ""
		sidecarNote := "未启用"
		if sidecarConfigured {
			if a.fqSidecarAllowRemote {
				sidecarNote = "已配置（允许非本机地址）"
			} else {
				sidecarNote = "已配置"
			}
		}
		row("外部全文解析 Sidecar", sidecarNote, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if sidecarConfigured {
					rawText(c, strings.TrimSpace(a.fqSidecarURL)).FontSize(11.5).TextColor(pal.faint).SingleLine().MaxWidth(160)
				}
				if ui.Button(c.Key("fq-set-sidecar"), tl("配置")).Clicked() {
					a.fqOpenSourcesDialogTab(fqSourcesTabSidecar)
				}
			})
		})

		srcNote := "进入番茄小说后加载自定义书源"
		if f != nil && f.svc != nil {
			srcNote = fmt.Sprintf("已启用 %d / %d 个", len(f.enabledCustomSources()), len(f.sources))
		}
		row("自定义书源", srcNote, func() {
			if ui.Button(c.Key("fq-set-sources"), tl("管理书源")).Clicked() {
				a.fqOpenSourcesDialogTab(fqSourcesTabCustom)
			}
		})

		shelfNote := "导出或导入本地书架与书签 JSON 备份"
		if f != nil && f.svc != nil {
			shelfNote = fmt.Sprintf("当前书架 %d 本，支持 JSON 导出与导入备份", len(f.shelf))
		}
		row("书架数据", shelfNote, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				busy := f != nil && f.authUI.shelfBusy
				if ui.Button(c.Key("fq-set-shelf-export"), tl("导出 JSON")).Disabled(busy).Clicked() {
					a.fqExportShelfAction()
				}
				if ui.Button(c.Key("fq-set-shelf-import"), tl("导入 JSON")).Disabled(busy).Clicked() {
					a.fqImportShelfAction()
				}
			})
		})
	})
}
