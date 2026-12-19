// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

type fakeFQKeychainBackend struct {
	mu     sync.Mutex
	items  map[string][]byte
	gets   int
	getErr error
	setErr error
	delErr error
}

func (b *fakeFQKeychainBackend) Get(key string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gets++
	if b.getErr != nil {
		return nil, b.getErr
	}
	v, ok := b.items[key]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return append([]byte(nil), v...), nil
}

func (b *fakeFQKeychainBackend) Set(key string, value []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.setErr != nil {
		return b.setErr
	}
	if b.items == nil {
		b.items = map[string][]byte{}
	}
	b.items[key] = append([]byte(nil), value...)
	return nil
}

func (b *fakeFQKeychainBackend) Delete(key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.delErr != nil {
		return b.delErr
	}
	delete(b.items, key)
	return nil
}

func TestFQKeychainReadsOnce(t *testing.T) {
	b := &fakeFQKeychainBackend{items: map[string][]byte{"session": []byte("a")}}
	s := newFQKeychainSecretStore(b)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, err := s.Get("session"); err != nil || v != "a" {
				t.Error("missing session")
			}
		}()
	}
	wg.Wait()
	if b.gets != 1 {
		t.Fatalf("backend reads = %d, want 1", b.gets)
	}
	if err := s.Set("session", "b"); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Get("session"); err != nil || v != "b" || b.gets != 1 {
		t.Fatal("updated session was not cached")
	}
	if err := s.Delete("session"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("session"); !errors.Is(err, fq.ErrSecretNotFound) {
		t.Fatal("deleted session remained cached")
	}
}

type reentrantFQKeychainBackend struct {
	onGet func(key string) ([]byte, error)
}

func (b *reentrantFQKeychainBackend) Get(key string) ([]byte, error) {
	return b.onGet(key)
}
func (b *reentrantFQKeychainBackend) Set(string, []byte) error { return nil }
func (b *reentrantFQKeychainBackend) Delete(string) error      { return nil }

func TestFQKeychainReentrantGetDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	var s *fqKeychainSecretStore
	var reentered bool
	s = newFQKeychainSecretStore(&reentrantFQKeychainBackend{
		onGet: func(key string) ([]byte, error) {
			if key == "session" && !reentered {
				reentered = true
				// Simulate mygo.Secrets pumping the native event loop on the
				// main goroutine and re-entering Get for both the same key and
				// another key.
				if _, err := s.Get("session"); !errors.Is(err, fq.ErrSecretNotFound) {
					t.Errorf("reentrant same-key Get err = %v, want ErrSecretNotFound", err)
				}
				if v, err := s.Get("other"); err != nil || v != "other-val" {
					t.Errorf("reentrant other-key Get = (%q, %v), want (other-val, nil)", v, err)
				}
				return []byte("session-val"), nil
			}
			if key == "other" {
				return []byte("other-val"), nil
			}
			return nil, mygo.ErrSecretNotFound
		},
	})

	v, err := s.Get("session")
	if err != nil || v != "session-val" {
		t.Fatalf("outer Get(session) = (%q, %v), want (session-val, nil)", v, err)
	}
	if !reentered {
		t.Fatal("expected reentrant backend callback to execute")
	}
	// Outer result must now be cached.
	v2, err := s.Get("session")
	if err != nil || v2 != "session-val" {
		t.Fatalf("cached Get(session) = (%q, %v), want (session-val, nil)", v2, err)
	}
}

func TestEnsureFQReentrantDoesNotDuplicateService(t *testing.T) {
	t.Parallel()

	var calls int
	a := &app{
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
	}
	a.newFQService = func(cfg fq.Config) (*fq.Service, error) {
		calls++
		// Simulate a reentrant fqView() -> ensureFQ() triggered while
		// fq.NewService is waiting on mygo.Secrets.Get.
		reentrant := a.ensureFQ()
		if reentrant == nil {
			t.Error("reentrant ensureFQ returned nil")
		}
		return fq.NewService(cfg)
	}

	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		t.Fatalf("ensureFQ failed: f=%v err=%q", f, func() string {
			if f == nil {
				return ""
			}
			return f.err
		}())
	}
	if calls != 1 {
		t.Fatalf("newFQService calls = %d, want 1", calls)
	}
	t.Cleanup(func() { a.fqClose() })
}

func TestFQAuthSecretStoreIsolationAndKeychainAdapter(t *testing.T) {
	t.Parallel()

	// Empty settingsFile -> in-memory store (zero OS Keychain access).
	emptyApp := &app{}
	if _, ok := emptyApp.fqNewSecretStore().(*fq.MemorySecretStore); !ok {
		t.Fatalf("expected *fq.MemorySecretStore when settingsFile is empty")
	}

	// Non-empty settingsFile during `go test` still returns MemorySecretStore.
	tempSettings := &app{settingsFile: filepath.Join(t.TempDir(), "settings.json")}
	if _, ok := tempSettings.fqNewSecretStore().(*fq.MemorySecretStore); !ok {
		t.Fatalf("expected *fq.MemorySecretStore in test mode even with settingsFile set")
	}

	// Keychain adapter maps mygo.ErrSecretNotFound -> fq.ErrSecretNotFound and round-trips.
	backend := &fakeFQKeychainBackend{}
	ks := newFQKeychainSecretStore(backend)
	if _, err := ks.Get("missing"); !errors.Is(err, fq.ErrSecretNotFound) {
		t.Fatalf("Get(missing) = %v, want fq.ErrSecretNotFound", err)
	}
	if err := ks.Set("fanqie-sidecar-token", "tok-123"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := ks.Get("fanqie-sidecar-token")
	if err != nil || got != "tok-123" {
		t.Fatalf("Get = (%q, %v), want (tok-123, nil)", got, err)
	}
	if err := ks.Delete("fanqie-sidecar-token"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := ks.Get("fanqie-sidecar-token"); !errors.Is(err, fq.ErrSecretNotFound) {
		t.Fatalf("Get after Delete = %v, want fq.ErrSecretNotFound", err)
	}

	// Missing libsecret / unsupported OS backend: Get degrades to ErrSecretNotFound
	// so fq.NewService stays usable for anonymous reading, while Set errors clearly.
	unsupported := &fakeFQKeychainBackend{
		getErr: errors.ErrUnsupported,
		setErr: errors.ErrUnsupported,
		delErr: errors.ErrUnsupported,
	}
	uks := newFQKeychainSecretStore(unsupported)
	if _, err := uks.Get("fanqie-web-session"); !errors.Is(err, fq.ErrSecretNotFound) {
		t.Fatalf("unsupported Get = %v, want fq.ErrSecretNotFound", err)
	}
	if !errors.Is(uks.unavailableErr(), errors.ErrUnsupported) {
		t.Fatalf("unavailableErr = %v, want errors.ErrUnsupported", uks.unavailableErr())
	}
	if err := uks.Set("fanqie-web-session", "payload"); !errors.Is(err, errors.ErrUnsupported) || !strings.Contains(err.Error(), "libsecret") {
		t.Fatalf("unsupported Set = %v, want wrapped ErrUnsupported mentioning libsecret", err)
	}
	cfg := fq.DefaultConfig("")
	cfg.DisableOHG = true
	cfg.Secrets = uks
	cfg.HTTPClient = &http.Client{Transport: fqOfflineRoundTripper{}}
	if svc, err := fq.NewService(cfg); err != nil || svc == nil {
		t.Fatalf("NewService should degrade gracefully on unsupported keychain: svc=%v err=%v", svc, err)
	}
}

func TestFQAuthDialogCookiePasteVerifyAndLogout(t *testing.T) {
	var expired atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/reader/user/info" {
			http.NotFound(w, r)
			return
		}
		ck := r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(ck, "sessionid=good-sess") && !expired.Load() {
			io.WriteString(w, `{"code":0,"data":{"user_id":"42","nickname":"书虫一号","is_svip":true}}`)
			return
		}
		if strings.Contains(ck, "sessionid=good-sess") && expired.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		io.WriteString(w, `{"code":1,"data":{"is_login":false}}`)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	a.switchMode(modeFanqie)
	tt.Frame()

	if err := tt.Click("账号"); err != nil {
		t.Fatalf("click 账号: %v", err)
	}
	tt.Frame()
	if !a.fqModalOpen() || !a.fq.authUI.authOpen {
		t.Fatalf("expected auth dialog open")
	}
	if !tt.HasText("免费章节默认无需登录即可直接阅读") {
		t.Fatalf("missing direct-read account note; texts=%q", tt.Texts())
	}

	// Reject control characters / non-session cookies without mutating auth.
	a.fq.authUI.cookieInput = "sessionid=bad\r\nvalue"
	a.fqSaveAuthCookie()
	tt.Frame()
	if a.fq.authUI.authErr != "Cookie 格式无效" || a.fq.authStatus.Authenticated {
		t.Fatalf("control-char cookie not rejected: err=%q authed=%v", a.fq.authUI.authErr, a.fq.authStatus.Authenticated)
	}
	a.fq.authUI.cookieInput = "ttwid=only-anon"
	a.fqSaveAuthCookie()
	tt.Frame()
	if !strings.Contains(a.fq.authUI.authErr, "未检测到登录会话") {
		t.Fatalf("ttwid-only cookie not rejected: err=%q", a.fq.authUI.authErr)
	}

	// Valid cookie: saves into SecretStore, clears plaintext input, verifies SVIP user.
	a.fq.authUI.cookieInput = "sessionid=good-sess; sid_tt=abc; ignored_tracker=xyz"
	tt.Frame()
	if err := tt.Click("保存并验证"); err != nil {
		t.Fatalf("click 保存并验证: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.authBusy && a.fq.authStatus.Authenticated }, "auth verification")

	if a.fq.authUI.cookieInput != "" {
		t.Fatalf("plaintext cookie input was not cleared after save: %q", a.fq.authUI.cookieInput)
	}
	if a.fq.authStatus.Nickname != "书虫一号" || !a.fq.authStatus.IsVIP {
		t.Fatalf("unexpected authStatus: %+v", a.fq.authStatus)
	}
	if !tt.HasText("书虫一号") || !tt.HasText("SVIP") {
		t.Fatalf("missing nickname/SVIP badge in UI; texts=%q", tt.Texts())
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "good-sess") {
		t.Fatal("raw cookie value leaked into rendered UI text")
	}
	rawStored, err := a.fq.cfg.Secrets.Get("fanqie-web-session")
	if err != nil || !strings.Contains(rawStored, "good-sess") || strings.Contains(rawStored, "ignored_tracker") {
		t.Fatalf("unexpected SecretStore payload: err=%v raw=%q", err, rawStored)
	}

	// Re-verify after server returns 401 -> marks expired and shows warning banner.
	expired.Store(true)
	if err := tt.Click("验证登录态"); err != nil {
		t.Fatalf("click 验证登录态: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.authBusy && a.fq.authStatus.Expired }, "expired status")
	if !tt.HasText("网页登录态已过期或失效") {
		t.Fatalf("missing expired warning banner; texts=%q", tt.Texts())
	}

	// Logout clears SecretStore and authStatus.
	if err := tt.Click("退出登录"); err != nil {
		t.Fatalf("click 退出登录: %v", err)
	}
	tt.Frame()
	if a.fq.authStatus.Authenticated || a.fq.authStatus.Expired {
		t.Fatalf("expected logged out status, got %+v", a.fq.authStatus)
	}
	if _, err := a.fq.cfg.Secrets.Get("fanqie-web-session"); !errors.Is(err, fq.ErrSecretNotFound) {
		t.Fatalf("expected SecretStore cleared on logout, got err=%v", err)
	}

	// Invalid/rejected session cookie shows expired error cleanly and clears input.
	a.fq.authUI.cookieInput = "sessionid=bad-sess"
	a.fqSaveAuthCookie()
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.authBusy && a.fq.authUI.authErr != "" }, "rejected cookie")
	if a.fq.authUI.cookieInput != "" || !strings.Contains(a.fq.authUI.authErr, "已失效") {
		t.Fatalf("unexpected bad-cookie state: input=%q err=%q", a.fq.authUI.cookieInput, a.fq.authUI.authErr)
	}
}

func TestFQAuthWebViewCookieExtractionAndImport(t *testing.T) {
	now := time.Now()
	cookies, fp1 := fqWebSessionCookies([]mygo.Cookie{
		{Name: "sessionid", Value: "evil", Domain: "evil-fanqienovel.com"},
		{Name: "sessionid", Value: "expired", Domain: ".fanqienovel.com", Expires: now.Add(-time.Minute)},
		{Name: "tracking", Value: "dropme", Domain: ".fanqienovel.com"},
		{Name: "ttwid", Value: "anon-only", Domain: ".fanqienovel.com"},
	}, now)
	if cookies != nil || fp1 != ([32]byte{}) {
		t.Fatalf("expected nil without valid session cookie, got %v", cookies)
	}

	validList := []mygo.Cookie{
		{Name: "sessionid", Value: "web-sess", Domain: ".fanqienovel.com", Expires: now.Add(time.Hour)},
		{Name: "ttwid", Value: "ttw-1", Domain: "www.fanqienovel.com"},
		{Name: "other", Value: "ignored", Domain: "fanqienovel.com"},
	}
	cookies, fp1 = fqWebSessionCookies(validList, now)
	if cookies["sessionid"] != "web-sess" || cookies["ttwid"] != "ttw-1" || cookies["other"] != "" {
		t.Fatalf("unexpected filtered cookies: %v", cookies)
	}
	_, fp2 := fqWebSessionCookies(validList, now)
	if fp1 != fp2 {
		t.Fatal("cookie fingerprint should be deterministic")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/reader/user/info" && strings.Contains(r.Header.Get("Cookie"), "sessionid=web-sess") {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"code":0,"data":{"uid":"7","nickname":"网页读者","is_vip":false}}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	origRead := fqReadWebCookiesFn
	t.Cleanup(func() { fqReadWebCookiesFn = origRead })
	fqReadWebCookiesFn = func() ([]mygo.Cookie, error) { return validList, nil }

	a, tt := newFQTestApp(t, srv)
	a.switchMode(modeFanqie)
	a.fqOpenAuthDialog()
	a.fqImportWebViewCookies()
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.authBusy && a.fq.authStatus.Authenticated }, "webview cookie import")
	if a.fq.authStatus.Nickname != "网页读者" || a.fq.authStatus.IsVIP {
		t.Fatalf("unexpected webview authStatus: %+v", a.fq.authStatus)
	}
}

func TestFQWebLoginURLTargetsOfficialLoginRoute(t *testing.T) {
	if !fqIsOfficialLoginURL(fqWebLoginURL) {
		t.Fatalf("fqWebLoginURL = %q, want official Fanqie login route", fqWebLoginURL)
	}
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"https://fanqienovel.com/main/writer/login", true},
		{"https://www.fanqienovel.com/main/writer/login?enter_from=reader", true},
		{"https://fanqienovel.com/main/writer/login/qr", true},
		{"https://fanqienovel.com/", false},
		{"https://fanqienovel.com/main/writer/login-evil", false},
		{"http://fanqienovel.com/main/writer/login", false},
		{"https://evil-fanqienovel.com/main/writer/login", false},
	} {
		if got := fqIsOfficialLoginURL(tc.raw); got != tc.want {
			t.Fatalf("fqIsOfficialLoginURL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestFQAuthSidecarValidationTokenStorageAndHealth(t *testing.T) {
	var gotAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			gotAuth.Store(r.Header.Get("Authorization"))
			if r.Header.Get("Authorization") != "Bearer super-secret-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, `{"ok":true}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dir := t.TempDir()
	settingsFile := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	sharedSecrets := fq.NewMemorySecretStore()
	makeApp := func() (*app, *ui.Tester) {
		a := withRoots(&app{
			pages:  []*page{stub("推荐", 1)},
			posted: make(chan func(), 128),
			newFQService: func(cfg fq.Config) (*fq.Service, error) {
				cfg.Dir = filepath.Join(dir, "fanqie")
				cfg.DisableOHG = true
				cfg.Secrets = sharedSecrets
				cfg.HTTPClient = &http.Client{Transport: fqOfflineRoundTripper{}}
				return fq.NewService(cfg)
			},
		})
		a.loadSettings(settingsFile)
		tt := newTester(a)
		tt.Frame()
		return a, tt
	}

	a, tt := makeApp()
	a.switchMode(modeFanqie)
	a.fq.cfg.Secrets = sharedSecrets
	tt.Frame()

	if err := tt.Click("书源"); err != nil {
		t.Fatalf("click 书源: %v", err)
	}
	tt.Frame()
	if !a.fqModalOpen() || !a.fq.authUI.sourcesOpen {
		t.Fatal("expected sources dialog open")
	}

	// Non-loopback host rejected when AllowRemote is false.
	a.fq.authUI.sidecarURL = "http://example.com:8080"
	a.fq.authUI.sidecarAllowRemote = false
	if a.fqSaveSidecarConfig() {
		t.Fatal("expected non-loopback sidecar URL to be rejected when AllowRemote is false")
	}
	if a.fq.authUI.sidecarErr != "配置校验失败" || a.fqSidecarURL != "" {
		t.Fatalf("unexpected rejection state: err=%q savedURL=%q", a.fq.authUI.sidecarErr, a.fqSidecarURL)
	}

	// Toggling AllowRemote shows explicit amber warning banner.
	a.fq.authUI.sidecarAllowRemote = true
	tt.Frame()
	if !tt.HasText("允许向局域网或公网地址发送章节请求") {
		t.Fatalf("missing remote warning text; texts=%q", tt.Texts())
	}

	// Loopback URL allowed; token goes to SecretStore and NEVER into settings.json.
	a.fq.authUI.sidecarURL = srv.URL
	a.fq.authUI.sidecarAllowRemote = false
	a.fq.authUI.sidecarPath = "/api/v2/chapter?book_id={book_id}&item_id={item_id}"
	a.fq.authUI.sidecarToken = "super-secret-tok"
	if !a.fqSaveSidecarConfig() {
		t.Fatalf("expected loopback save to succeed, err=%q detail=%q", a.fq.authUI.sidecarErr, a.fq.authUI.sidecarErrDetail)
	}
	flushTestSettings(t, a)

	if a.fq.authUI.sidecarToken != "" || !a.fq.authUI.sidecarHasToken {
		t.Fatalf("token field should clear while sidecarHasToken stays true: input=%q has=%v", a.fq.authUI.sidecarToken, a.fq.authUI.sidecarHasToken)
	}
	tok, err := sharedSecrets.Get(fqSidecarTokenKey)
	if err != nil || tok != "super-secret-tok" {
		t.Fatalf("SecretStore token = (%q, %v), want super-secret-tok", tok, err)
	}
	rawSettings, err := os.ReadFile(settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSettings), "super-secret-tok") {
		t.Fatalf("sidecar token leaked into settings.json:\n%s", rawSettings)
	}
	if !strings.Contains(string(rawSettings), srv.URL) {
		t.Fatalf("settings.json missing sidecar URL:\n%s", rawSettings)
	}

	// Live health probe against local httptest.Server /health with Bearer token.
	tt.Frame()
	if err := tt.Click("测试连接"); err != nil {
		t.Fatalf("click 测试连接: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.sidecarTesting && a.fq.authUI.sidecarTestDone }, "sidecar health test")
	if !a.fq.authUI.sidecarStatus.Healthy || gotAuth.Load() != "Bearer super-secret-tok" {
		t.Fatalf("health test failed: status=%+v auth=%v", a.fq.authUI.sidecarStatus, gotAuth.Load())
	}
	if !tt.HasText("连接正常") {
		t.Fatalf("missing healthy status banner; texts=%q", tt.Texts())
	}

	// Open contract collapsible toggle.
	if err := tt.Click("查看开放 HTTP 接口约定"); err != nil {
		t.Fatalf("click contract toggle: %v", err)
	}
	tt.Frame()
	if !tt.HasText("GET /health") {
		t.Fatalf("expected JSON contract details after toggle; texts=%q", tt.Texts())
	}

	// Simulate restart in Douyin mode: cold startup must not init fq or touch
	// secrets; entering modeFanqie lazily loads the bearer token from SecretStore.
	restarted := withRoots(&app{
		pages:  []*page{stub("推荐", 1)},
		posted: make(chan func(), 128),
		newFQService: func(cfg fq.Config) (*fq.Service, error) {
			cfg.Dir = filepath.Join(dir, "fanqie")
			cfg.DisableOHG = true
			cfg.Secrets = sharedSecrets
			cfg.HTTPClient = &http.Client{Transport: fqOfflineRoundTripper{}}
			return fq.NewService(cfg)
		},
	})
	restarted.loadSettings(settingsFile)
	restarted.mode = modeDouyin
	tt2 := newTester(restarted)
	tt2.Frame()
	if restarted.fq != nil {
		t.Fatal("expected lazy fq init while still in Douyin mode")
	}
	restarted.switchMode(modeFanqie)
	restarted.fq.cfg.Secrets = sharedSecrets
	restarted.fq.authUI.sidecarTokenLoaded = false
	tt2.Frame()
	if got := restarted.fq.svc.SidecarConfig().Token; got != "super-secret-tok" {
		t.Fatalf("restarted sidecar token = %q, want super-secret-tok", got)
	}

	// Clear token removes secret from SecretStore while keeping URL.
	a.fqClearSidecarToken()
	if _, err := sharedSecrets.Get(fqSidecarTokenKey); !errors.Is(err, fq.ErrSecretNotFound) {
		t.Fatalf("expected token deleted after ClearSidecarToken, err=%v", err)
	}
	if a.fqSidecarURL != srv.URL || a.fq.authUI.sidecarHasToken {
		t.Fatalf("ClearSidecarToken mutated URL or kept flag: url=%q has=%v", a.fqSidecarURL, a.fq.authUI.sidecarHasToken)
	}

	// Disable & clear removes URL, path, flag, and disables service sidecar.
	a.fqDisableSidecar()
	if a.fqSidecarURL != "" || a.fqSidecarChapterPath != "" || a.fqSidecarAllowRemote || a.fq.svc.SidecarConfig().BaseURL != "" {
		t.Fatalf("DisableSidecar left residual config: url=%q path=%q remote=%v svc=%+v",
			a.fqSidecarURL, a.fqSidecarChapterPath, a.fqSidecarAllowRemote, a.fq.svc.SidecarConfig())
	}
}

func TestFQAuthCustomBookSourcesRoundTripAndValidation(t *testing.T) {
	a, tt := newFQTestApp(t, nil)
	a.switchMode(modeFanqie)
	a.fqOpenSourcesDialogTab(fqSourcesTabCustom)
	tt.Frame()

	// Invalid rule inputs display categorized, localized inline errors without "fq:" prefix.
	for _, tc := range []struct {
		name       string
		input      string
		wantTitle  string
		wantSubstr string
	}{
		{"url input", "https://gcore.jsdelivr.net/gh/yuedu520/yuedu/250412.json", "输入为链接而非 JSON", "从链接导入"},
		{"legado single", `{"bookSourceName":"阅读源","bookSourceUrl":"https://legado.example"}`, "不支持 Legado 书源", "Legado"},
		{"invalid json", `{oops`, "JSON 语法错误", "第 1 行第 2 列"},
		{"single missing url", `{"id":"s1","name":"缺地址"}`, "书源字段无效", "base_url 不能为空"},
		{"reserved id", `[{"id":"fanqie","name":"Clash","base_url":"https://example.com","enabled":true}]`, "书源字段无效", "第 1 条 · id"},
		{"bad regex", `[{"id":"r1","name":"BadRe","base_url":"https://example.com","enabled":true,"search_url":"/s?q={query}","search_mode":"regex","search":{"title":"[unclosed"}}]`, "书源正则规则无效", "search.title"},
		{"blocked local", `[{"id":"loc1","name":"Local","base_url":"http://127.0.0.1:9000","enabled":true}]`, "书源地址不安全", "allow_local"},
		{"bad version", `{"version":2,"sources":[]}`, "书源格式版本不支持", "version=2"},
	} {
		if _, err := a.fqImportSourcesBytes([]byte(tc.input)); err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
		if a.fq.authUI.sourceErr != tc.wantTitle || !strings.Contains(a.fq.authUI.sourceErrDetail, tc.wantSubstr) {
			t.Fatalf("%s: got err=%q detail=%q, want title=%q substr=%q", tc.name, a.fq.authUI.sourceErr, a.fq.authUI.sourceErrDetail, tc.wantTitle, tc.wantSubstr)
		}
		if strings.Contains(a.fq.authUI.sourceErr, "fq:") || strings.Contains(a.fq.authUI.sourceErrDetail, "fq:") {
			t.Fatalf("%s: raw fq: prefix leaked: err=%q detail=%q", tc.name, a.fq.authUI.sourceErr, a.fq.authUI.sourceErrDetail)
		}
	}

	// Inline URL detection hint shows when pasting an http(s) link.
	a.fq.authUI.sourcePasteOpen = true
	a.fq.authUI.sourceJSON = "https://gcore.jsdelivr.net/gh/yuedu520/yuedu/250412.json"
	tt.Frame()
	if !tt.HasText("检测到 http(s) 链接") || !tt.HasText("下载并导入") {
		t.Fatalf("expected inline URL fetch hint while pasting link; texts=%q", tt.Texts())
	}

	// URL import panel rejects loopback URLs via real SSRF-guarded Service.ImportSourcesFromURL.
	if err := tt.Click("从链接导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.fq.authUI.sourceURLOpen || a.fq.authUI.sourcePasteOpen {
		t.Fatalf("expected sourceURLOpen=true sourcePasteOpen=false, got %v/%v", a.fq.authUI.sourceURLOpen, a.fq.authUI.sourcePasteOpen)
	}
	a.fqImportSourcesURLAction("http://127.0.0.1:9/sources.json")
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.sourceBusy && a.fq.authUI.sourceErr != "" }, "loopback url rejected")
	if a.fq.authUI.sourceErr != "链接地址不安全" {
		t.Fatalf("loopback URL import err=%q detail=%q, want 链接地址不安全", a.fq.authUI.sourceErr, a.fq.authUI.sourceErrDetail)
	}

	// Async URL import succeeds and rejects Legado payloads with localized message.
	origURLFn := fqImportSourcesURLFn
	t.Cleanup(func() { fqImportSourcesURLFn = origURLFn })
	fqImportSourcesURLFn = func(_ context.Context, svc *fq.Service, rawURL string) (int, error) {
		if strings.Contains(rawURL, "legado") {
			return svc.ImportSourcesJSON([]byte(`[{"bookSourceName":"阅读源","bookSourceUrl":"https://legado.example"}]`))
		}
		return svc.ImportSourcesJSON([]byte(`{"id":"from_url","name":"链接书源","base_url":"https://remote.example.com","enabled":true}`))
	}
	a.fqImportSourcesURLAction("https://remote.example.com/legado.json")
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.sourceBusy && a.fq.authUI.sourceErr != "" }, "legado url rejected")
	if a.fq.authUI.sourceErr != "不支持 Legado 书源" {
		t.Fatalf("legado URL err=%q detail=%q", a.fq.authUI.sourceErr, a.fq.authUI.sourceErrDetail)
	}
	a.fq.authUI.sourceURL = "https://remote.example.com/sources.json"
	tt.Frame()
	if err := tt.Click("确认导入"); err != nil {
		t.Fatal(err)
	}
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.sourceBusy && a.fq.authUI.sourceInfo != "" }, "url source imported")
	if a.fq.authUI.sourceURLOpen || a.fq.authUI.sourceURL != "" {
		t.Fatalf("expected URL panel closed after import: open=%v url=%q", a.fq.authUI.sourceURLOpen, a.fq.authUI.sourceURL)
	}
	if _, ok := a.fq.svc.GetSource("from_url"); !ok {
		t.Fatal("expected from_url source imported")
	}
	a.fqDeleteSource("from_url")

	// Collapsible minimal example JSON fills editor and imports cleanly as a single object.
	a.fq.authUI.sourcePasteOpen = false
	a.fq.authUI.sourceJSON = ""
	tt.Frame()
	if err := tt.Click("查看最小书源 JSON 示例"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("填入输入框"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if n, err := a.fqImportSourcesBytes([]byte(a.fq.authUI.sourceJSON)); err != nil || n != 1 {
		t.Fatalf("minimal example JSON failed to import: n=%d err=%v", n, err)
	}
	a.fqDeleteSource("demo_source")

	// Import valid declarative JSON sources (including one with allow_local badge).
	validJSON := `[
		{
			"id": "demo_pub",
			"name": "示例公共书源",
			"base_url": "https://books.example.com",
			"enabled": true,
			"search_url": "/api/search?q={query}&page={page}",
			"search_mode": "json",
			"search": {"list": "items", "book_id": "id", "title": "title"}
		},
		{
			"id": "demo_lan",
			"name": "本机测试源",
			"base_url": "http://127.0.0.1:9090",
			"enabled": false,
			"allow_local": true
		}
	]`
	n, err := a.fqImportSourcesBytes([]byte(validJSON))
	if err != nil || n != 2 {
		t.Fatalf("import valid sources = (%d, %v), want (2, nil)", n, err)
	}
	tt.Frame()
	if !tt.HasText("示例公共书源") || !tt.HasText("https://books.example.com") || !tt.HasText("允许本地") {
		t.Fatalf("rendered source rows missing expected text; texts=%q", tt.Texts())
	}

	// Toggle enabled state.
	a.fqToggleSourceEnabled("demo_pub", false)
	if len(a.fq.enabledCustomSources()) != 0 {
		t.Fatalf("expected 0 enabled sources after toggle off, got %d", len(a.fq.enabledCustomSources()))
	}
	a.fqToggleSourceEnabled("demo_lan", true)
	if len(a.fq.enabledCustomSources()) != 1 || a.fq.enabledCustomSources()[0].ID != "demo_lan" {
		t.Fatalf("unexpected enabled sources: %+v", a.fq.enabledCustomSources())
	}

	// Export -> delete -> file export/import round-trip in t.TempDir().
	exported, err := a.fqExportSourcesBytes()
	if err != nil {
		t.Fatalf("export sources: %v", err)
	}
	a.fqDeleteSource("demo_pub")
	a.fqDeleteSource("demo_lan")
	if len(a.fq.sources) != 0 {
		t.Fatalf("expected 0 sources after delete, got %d", len(a.fq.sources))
	}

	exportPath := filepath.Join(t.TempDir(), "sources.json")
	if err := os.WriteFile(exportPath, exported, 0o600); err != nil {
		t.Fatal(err)
	}
	origOpen, origSave := fqOpenDialogFn, fqSaveDialogFn
	t.Cleanup(func() {
		fqOpenDialogFn = origOpen
		fqSaveDialogFn = origSave
	})
	fqOpenDialogFn = func(mygo.OpenDialogOptions) ([]string, error) { return []string{exportPath}, nil }
	savePath := filepath.Join(t.TempDir(), "reexported.json")
	fqSaveDialogFn = func(mygo.SaveDialogOptions) (string, error) { return savePath, nil }

	a.fqImportSourcesFileAction()
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.sourceBusy && len(a.fq.sources) == 2 }, "file source import")

	a.fqExportSourcesFileAction()
	waitFQ(t, a, tt, func() bool { return !a.fq.authUI.sourceBusy && a.fq.authUI.sourceInfo == "已导出书源 JSON" }, "file source export")
	reexported, err := os.ReadFile(savePath)
	if err != nil || !strings.Contains(string(reexported), "demo_pub") {
		t.Fatalf("reexported file mismatch: err=%v body=%q", err, reexported)
	}
}

func TestFQAuthBookshelfExportImportRoundTrip(t *testing.T) {
	srcApp, tt1 := newFQTestApp(t, nil)
	srcApp.switchMode(modeFanqie)
	if _, err := srcApp.fq.svc.AddToShelf(fq.ShelfItem{
		BookID:   "7001",
		SourceID: fq.BuiltinSourceID,
		Title:    "星海漫游",
		Author:   "作者甲",
		InShelf:  true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srcApp.fq.svc.AddBookmark(fq.Bookmark{
		BookID:         "7001",
		SourceID:       fq.BuiltinSourceID,
		ItemID:         "8001",
		ChapterTitle:   "第一章",
		ParagraphIndex: 2,
		Snippet:        "启航之夜",
	}); err != nil {
		t.Fatal(err)
	}
	srcApp.fq.reloadLocal()

	data, err := srcApp.fqExportShelfBytes()
	if err != nil {
		t.Fatalf("fqExportShelfBytes: %v", err)
	}
	var env fq.ShelfExport
	if err := json.Unmarshal(data, &env); err != nil || len(env.Items) != 1 || len(env.Bookmarks) != 1 {
		t.Fatalf("unexpected shelf export: err=%v env=%+v", err, env)
	}

	dstApp, tt2 := newFQTestApp(t, nil)
	dstApp.switchMode(modeFanqie)
	items, bms, err := dstApp.fqImportShelfBytes(data)
	if err != nil || items != 1 || bms != 1 {
		t.Fatalf("fqImportShelfBytes = (%d, %d, %v), want (1, 1, nil)", items, bms, err)
	}
	if len(dstApp.fq.shelf) != 1 || dstApp.fq.shelf[0].Title != "星海漫游" {
		t.Fatalf("dst shelf not refreshed: %+v", dstApp.fq.shelf)
	}
	if dstApp.toast != "已导入 1 本书籍与 1 条书签" {
		t.Fatalf("unexpected toast: %q", dstApp.toast)
	}

	// Verify file dialog actions round-trip inside t.TempDir().
	shelfPath := filepath.Join(t.TempDir(), "shelf.json")
	origOpen, origSave := fqOpenDialogFn, fqSaveDialogFn
	t.Cleanup(func() {
		fqOpenDialogFn = origOpen
		fqSaveDialogFn = origSave
	})
	fqSaveDialogFn = func(mygo.SaveDialogOptions) (string, error) { return shelfPath, nil }
	fqOpenDialogFn = func(mygo.OpenDialogOptions) ([]string, error) { return []string{shelfPath}, nil }

	srcApp.toast = ""
	srcApp.fqExportShelfAction()
	waitFQ(t, srcApp, tt1, func() bool { return !srcApp.fq.authUI.shelfBusy }, "shelf file export")
	if _, err := os.Stat(shelfPath); err != nil {
		t.Fatalf("exported shelf file missing: %v", err)
	}

	thirdApp, tt3 := newFQTestApp(t, nil)
	thirdApp.switchMode(modeFanqie)
	thirdApp.fqImportShelfAction()
	waitFQ(t, thirdApp, tt3, func() bool { return !thirdApp.fq.authUI.shelfBusy && len(thirdApp.fq.shelf) == 1 }, "shelf file import")
	_ = tt2
}

// Picking the wrong file under 我的书架 →「导入」says what this button takes (#341).
func TestFQShelfImportWrongFileToast(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "novel.json")
	if err := os.WriteFile(big, make([]byte, fqMaxShelfFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fqReadFileBounded(big, fqMaxShelfFileBytes); !errors.Is(err, fq.ErrPayloadTooLarge) {
		t.Fatalf("fqReadFileBounded oversized: err = %v, want ErrPayloadTooLarge", err)
	}
	sources := filepath.Join(dir, "sources.json")
	if err := os.WriteFile(sources, []byte(`{"version":1,"sources":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	origOpen := fqOpenDialogFn
	t.Cleanup(func() { fqOpenDialogFn = origOpen })
	for _, tc := range []struct{ path, want string }{
		{big, "导入书架失败：文件太大（上限 8 MiB）。这里只导入「导出」生成的书架备份，不支持小说正文；书源请到顶栏「书源」导入"},
		{sources, "导入书架失败：这不是书架备份。这里只导入「导出」生成的书架备份，不支持小说正文；书源请到顶栏「书源」导入"},
	} {
		a, tt := newFQTestApp(t, nil)
		a.switchMode(modeFanqie)
		fqOpenDialogFn = func(mygo.OpenDialogOptions) ([]string, error) { return []string{tc.path}, nil }
		a.fqImportShelfAction()
		waitFQ(t, a, tt, func() bool { return slices.Contains(tt.Texts(), tc.want) }, "toast "+tc.want)
	}
}

func TestFQAuthSettingsKeepLocalStripsSidecar(t *testing.T) {
	t.Parallel()

	from := settingsApp(t, `{
		"fqFontSize": 22,
		"fqPaperTheme": "sepia",
		"fqSidecarURL": "http://127.0.0.1:8787",
		"fqSidecarAllowRemote": true,
		"fqSidecarChapterPath": "/custom/ch?book_id={book_id}&item_id={item_id}"
	}`)
	backupData, err := from.settingsBackupJSON(time.Now())
	if err != nil {
		t.Fatalf("settingsBackupJSON: %v", err)
	}
	body := string(backupData)
	for _, secret := range []string{"127.0.0.1:8787", "fqSidecarURL", "fqSidecarAllowRemote", "fqSidecarChapterPath", "/custom/ch"} {
		if strings.Contains(body, secret) {
			t.Fatalf("settings backup leaked machine-local sidecar field %q:\n%s", secret, body)
		}
	}
	if !strings.Contains(body, `"fqFontSize": 22`) || !strings.Contains(body, `"fqPaperTheme": "sepia"`) {
		t.Fatalf("settings backup dropped portable Fanqie reading prefs:\n%s", body)
	}

	// Restoring onto another computer preserves its own local sidecar config.
	to := settingsApp(t, `{
		"fqFontSize": 18,
		"fqSidecarURL": "http://127.0.0.1:9999",
		"fqSidecarAllowRemote": false,
		"fqSidecarChapterPath": "/local/ch"
	}`)
	if _, err := to.restoreSettings(backupData); err != nil {
		t.Fatalf("restoreSettings: %v", err)
	}
	cur := to.current()
	if cur.FQFontSize != 22 || cur.FQPaperTheme != "sepia" {
		t.Fatalf("portable Fanqie prefs not restored: %+v", cur)
	}
	if cur.FQSidecarURL != "http://127.0.0.1:9999" || cur.FQSidecarAllowRemote || cur.FQSidecarChapterPath != "/local/ch" {
		t.Fatalf("local sidecar settings were overwritten on restore: %+v", cur)
	}
}

func TestFQAuthEscapeAndSettingsExtra(t *testing.T) {
	a, tt := newFQTestApp(t, nil)

	// Opening Settings → 各模式专属 → 阅读听书 while in Douyin mode renders fqSettingsExtra
	// without lazily initializing a.fq (zero Keychain touch on cold startup).
	a.openModeSettings(modeFanqie)
	tt.Frame()
	if a.fq != nil {
		t.Fatal("rendering fqSettingsExtra in Douyin mode must not initialize a.fq")
	}
	a.settingsOpen = false

	// Enter Fanqie mode and verify Escape closes both auth and sources modals.
	a.switchMode(modeFanqie)
	tt.Frame()
	a.fqOpenAuthDialog()
	tt.Frame()
	if !a.fqModalOpen() {
		t.Fatal("expected fqModalOpen() == true for auth dialog")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.fqModalOpen() {
		t.Fatal("expected Escape to close auth dialog")
	}

	a.fqOpenSourcesDialog()
	tt.Frame()
	if !a.fqModalOpen() {
		t.Fatal("expected fqModalOpen() == true for sources dialog")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.fqModalOpen() {
		t.Fatal("expected Escape to close sources dialog")
	}

	// Verify clicking inside a dialog text input focuses it and Escape closes
	// the modal while clearing any unsaved cookie draft.
	a.fqOpenAuthDialog()
	tt.Frame()
	field, ok := tt.AccessByRole(ui.RoleTextField, "浏览器 Cookie")
	if !ok || !field.Multiline {
		t.Fatalf("expected multiline cookie text field, ok=%v info=%+v", ok, field)
	}
	tt.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
	tt.Frame()
	if info, ok := tt.AccessByRole(ui.RoleTextField, "浏览器 Cookie"); !ok || !info.Focused {
		t.Fatalf("expected 浏览器 Cookie textarea to be focused, ok=%v info=%+v", ok, info)
	}
	tt.Type("sessionid=draft")
	tt.Frame()
	if a.fq.authUI.cookieInput != "sessionid=draft" {
		t.Fatalf("expected typed cookie draft, got %q", a.fq.authUI.cookieInput)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.fqModalOpen() {
		t.Fatal("expected Escape to close auth dialog even when textarea was focused")
	}
	if a.fq.authUI.cookieInput != "" {
		t.Fatalf("expected Escape close to clear unsaved cookie draft, got %q", a.fq.authUI.cookieInput)
	}

	// Verify Sidecar token input is masked (Password == true).
	a.fqOpenSourcesDialogTab(fqSourcesTabSidecar)
	tt.Frame()
	if tokField, ok := tt.AccessByRole(ui.RoleTextField, "访问令牌"); !ok || !tokField.Password {
		t.Fatalf("expected masked password field for 访问令牌, ok=%v info=%+v", ok, tokField)
	}
	a.fqCloseDialogs()
	tt.Frame()

	// Render fqSettingsExtra inside modeFanqie with 1/2 enabled sources.
	if _, err := a.fqImportSourcesBytes([]byte(`[
		{"id":"s1","name":"One","base_url":"https://one.example","enabled":true},
		{"id":"s2","name":"Two","base_url":"https://two.example","enabled":false}
	]`)); err != nil {
		t.Fatal(err)
	}
	a.openModeSettings(modeFanqie)
	tt.Frame()
	// Scroll to bottom of Fanqie mode settings to render the extra rows.
	tvClickScrolled(t, a, tt, "管理书源")
	tt.Frame()
	if !a.fqModalOpen() || !a.fq.authUI.sourcesOpen || a.fq.authUI.sourcesTab != fqSourcesTabCustom {
		t.Fatalf("clicking 管理书源 from settings did not open custom sources tab: open=%v tab=%v", a.fq.authUI.sourcesOpen, a.fq.authUI.sourcesTab)
	}

	// Verify English UI renders cleanly without panics.
	origLang := uiLang()
	t.Cleanup(func() { setUILang(origLang) })
	setUILang(langEnglish)
	tt.Frame()
	if !tt.HasText("Custom sources") {
		t.Fatalf("expected English UI label in sources dialog; texts=%q", tt.Texts())
	}
}
