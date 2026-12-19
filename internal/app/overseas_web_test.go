package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo"

	"douyin/internal/dy"
	"douyin/internal/tiktok"
)

func TestOverseasSessionFallback(t *testing.T) {
	original := newOverseasSession
	defer func() { newOverseasSession = original }()
	attempts := 0
	newOverseasSession = func(mygo.SessionOptions) (*mygo.Session, error) {
		attempts++
		return nil, errors.New("mygo: proxied session conflicts with WEBVIEW2_USER_DATA_FOLDER")
	}
	a := &app{}
	for i, proxy := range []string{"http://127.0.0.1:7890", "http://127.0.0.1:7891"} {
		if err := a.applyProxySetting(proxy); err != nil {
			t.Fatal(err)
		}
		if opts, err := a.overseas.pageOptions(); err != nil || opts.Session != nil {
			t.Fatalf("expected default page session, err=%v", err)
		}
		if s, err := a.overseasCookieSession(); err != nil || s != mygo.DefaultSession() {
			t.Fatalf("expected default cookie session, err=%v", err)
		}
		if attempts != i+1 {
			t.Fatalf("session attempts = %d, want %d", attempts, i+1)
		}
	}
}

func TestOverseasSessionSwitch(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA"} {
		t.Setenv(name, dir)
	}
	defer tiktok.SetDefaultCookieProtectorForTest(appTestCookieProtector{key: 42})()
	tt, err := tiktok.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SaveCookies([]dy.Cookie{{Name: "sessionid", Value: "disk", Domain: ".tiktok.com", Path: "/", HTTPOnly: true}}); err != nil {
		t.Fatal(err)
	}

	// Keep the native store out of the unit test. Use the actual CookiesModule
	// as the key so writing a cookie to the wrong session is observable.
	type key struct {
		store mygo.CookiesModule
		site  string
	}
	jar := map[key]mygo.Cookie{}
	read, set, del := overseasCookies, setOverseasCookie, deleteOverseasCookie
	defer func() { overseasCookies, setOverseasCookie, deleteOverseasCookie = read, set, del }()
	overseasCookies = func(s *mygo.Session, site string) ([]mygo.Cookie, error) {
		if c, ok := jar[key{s.Cookies, site}]; ok {
			return []mygo.Cookie{c}, nil
		}
		return nil, nil
	}
	setOverseasCookie = func(m mygo.CookiesModule, c mygo.Cookie) error {
		jar[key{m, strings.TrimPrefix(c.Domain, ".")}] = c
		return nil
	}
	deleteOverseasCookie = func(m mygo.CookiesModule, c mygo.Cookie) error {
		delete(jar, key{m, strings.TrimPrefix(c.Domain, ".")})
		return nil
	}
	ytCookie := mygo.Cookie{Name: "SAPISID", Value: "default", Domain: ".youtube.com", Path: "/"}
	setOverseasCookie(mygo.Cookies, ytCookie)
	a := &app{tt: tt}
	a.ttWeb.a = a
	// An isolated session lets this test run repeatedly in one process. The
	// native WebKit test also exercises the named session and real WebViews.
	proxySession := mygo.NewEphemeralSession()
	a.overseas.session = proxySession
	bridge, err := newWebProxy(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.close()
	a.overseas.bridge = bridge
	webSignIn := a.ytConfig().WebCookies
	apply := func(raw string, want *mygo.Session) {
		t.Helper()
		if err := a.applyProxySetting(raw); err != nil {
			t.Fatal(err)
		}
		opts, err := a.overseas.pageOptions()
		if err != nil || opts.Session != want {
			t.Fatalf("wrong page session for %q: %v", raw, err)
		}
		up := bridge.upstream.Load()
		if raw == "" && up != nil || raw != "" && (up == nil || up.url.String() != raw) {
			t.Fatal("wrong bridge upstream")
		}
	}
	apply("", nil)
	if webSignIn() != "SAPISID=default" {
		t.Fatal("missing default YouTube login")
	}
	const httpURL = "http://127.0.0.1:7890"
	if err := a.applyProxySetting(httpURL); err != nil {
		t.Fatal(err)
	}
	cs, err := a.ttWeb.Cookies()
	if err != nil || len(cs) != 1 || cs[0].Value != "disk" || !cs[0].HTTPOnly {
		t.Fatal("TikTok restore before first page failed")
	}
	apply(httpURL, proxySession)
	if webSignIn() != "SAPISID=default" {
		t.Fatal("YouTube login not copied")
	}
	ytCookie.Value = "verified"
	setOverseasCookie(proxySession.Cookies, ytCookie)
	a.ttWeb.layout, a.ttWeb.login = true, true
	destroyed := false
	a.ytWeb.a = a
	a.ytWeb.v = &ytSigningView{Destroy: func() { destroyed = true }}
	apply("socks5://127.0.0.1:7890", proxySession)
	if !destroyed || a.ytWeb.v != nil {
		t.Fatal("proxy change retained the YouTube signing view")
	}
	if a.ttWeb.layout || a.ttWeb.login || webSignIn() != "SAPISID=verified" {
		t.Fatal("proxy change retained old dialog or lost active sign-in")
	}
	apply("", nil)
	if webSignIn() != "SAPISID=verified" {
		t.Fatal("verification lost on return to system proxy")
	}
	if cs, err := a.ttWeb.Cookies(); err != nil || !tiktok.LoggedIn(cs) {
		t.Fatal("missing TikTok login on default session")
	}
	apply(httpURL, proxySession)
	if err := tt.Logout(); err != nil {
		t.Fatal(err)
	}
	clearOverseasCookies(proxySession, "tiktok.com")
	clearOverseasCookies(proxySession, "youtube.com")
	apply("", nil)
	apply(httpURL, proxySession)
	if len(jar) != 0 || webSignIn() != "" {
		t.Fatal("signed-out cookies resurrected")
	}

	apply("", nil)
	readJar := overseasCookies
	attempts := 0
	overseasCookies = func(s *mygo.Session, site string) ([]mygo.Cookie, error) {
		if s == proxySession {
			attempts++
			return nil, errors.New(`mygo: session "overseas": mygo: proxied session conflicts with WEBVIEW2_USER_DATA_FOLDER`)
		}
		return readJar(s, site)
	}
	if err := a.applyProxySetting(httpURL); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if s, err := a.overseasCookieSession(); err != nil || s != mygo.DefaultSession() {
			t.Fatalf("lazy store failure did not fall back to default session: %v", err)
		}
	}
	if attempts != 1 || bridge.upstream.Load() != nil {
		t.Fatal("failed store was retried or left proxy forwarding enabled")
	}
	overseasCookies = readJar
	apply("http://127.0.0.1:7891", proxySession)
}
