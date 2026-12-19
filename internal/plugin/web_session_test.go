package plugin

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

const loginSite = "https://example.org"

func TestLoginOrigin(t *testing.T) {
	m := Manifest{Network: NetworkPolicy{BaseURL: loginSite, LoginURL: loginSite + "/login"}}
	if LoginOrigin(m) != "" {
		t.Fatal("login requires a declared capability")
	}
	m.Capabilities = []string{CapWebLogin}
	if got := LoginOrigin(m); got != "example.org" {
		t.Fatalf("login origin = %q", got)
	}
	for _, login := range []string{"http://example.org/", "https://other.example.org/", "https://example.org:443/", "https://user@example.org/", "https://example.org\\@elsewhere.test/"} {
		m.Network.LoginURL = login
		if LoginOrigin(m) != "" {
			t.Errorf("accepted login URL %q", login)
		}
	}
	for _, base := range []string{"https://localhost", "https://127.0.0.1", "https://[::1]", "https://notes.LOCAL", "https://127.1"} {
		m.Network.LoginURL, m.Network.BaseURL = base, base
		if LoginOrigin(m) != "" {
			t.Errorf("accepted local origin %q", base)
		}
	}
}

type webCookies func(*url.URL) ([]*http.Cookie, error)

func (f webCookies) Cookies(u *url.URL) ([]*http.Cookie, error) { return f(u) }

type webTransport func(*http.Request) (*http.Response, error)

func (f webTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func webScript(t *testing.T, send webTransport) *scriptInstance {
	t.Helper()
	m := Manifest{ID: "photos", Capabilities: []string{CapWebLogin},
		Network: NetworkPolicy{BaseURL: loginSite, LoginURL: loginSite + "/login", AllowedHosts: []string{"cdn.example.org"}}}
	const source = `
	export async function authStatus() {
		const r = await fetch(host.config().baseUrl + "/login");
		if (host.getCookieHeader("/") || r.headers.get("Set-Cookie")) throw new Error("cookie visible");
		return {signed_in: (await r.text()) === "member", nickname: host.kvGet("label") || ""};
	}`
	cp, err := compilePluginFS(m, fstest.MapFS{"plugin.ts": {Data: []byte(source)}})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := newScriptInstance(m, RuntimeConfig{}, nil, cp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inst.Close() })
	inst.net.tr.RegisterProtocol("https", send)
	inst.net.tr.RegisterProtocol("http", send)
	return inst
}

func TestWebSessionIsolatesScriptAndRedirects(t *testing.T) {
	send := func(r *http.Request) (*http.Response, error) {
		resp := &http.Response{Request: r, Header: make(http.Header), StatusCode: 200, Body: http.NoBody}
		resp.Header.Set("Set-Cookie", "rotated=private")
		switch r.URL.Path {
		case "/login":
			if r.Header.Get("Cookie") != "" {
				t.Error("unexpected cookie on login path")
			}
			resp.StatusCode = 302
			resp.Header.Set("Location", "/account")
		case "/account":
			switch r.Header.Get("Cookie") {
			case "sid=private":
				resp.Body = io.NopCloser(strings.NewReader("member"))
			case "":
			default:
				t.Error("legacy cookie used in web session")
			}
		case "/redirect":
			resp.StatusCode = 302
			resp.Header.Set("Location", "https://cdn.example.org/other")
		default:
			t.Errorf("unexpected network request: %s %s", r.Method, r.URL)
		}
		return resp, nil
	}
	s := webScript(t, send)
	if err := s.net.sessions.importCookie("sid=legacy", "example.org", "example.org"); err != nil {
		t.Fatal(err)
	}
	s.kvSet("label", "visitor")
	cookies := webCookies(func(u *url.URL) ([]*http.Cookie, error) {
		if u.Path == "/account" {
			return []*http.Cookie{{Name: "sid", Value: "private"}}, nil
		}
		return nil, nil
	})
	if !UseWebSession(s, cookies) {
		t.Fatal("session not attached")
	}
	status := func(signedIn bool, name string) {
		t.Helper()
		info, err := s.AuthStatus(t.Context())
		if err != nil || info.SignedIn != signedIn || info.Nickname != name {
			t.Fatalf("auth status = %+v, %v", info, err)
		}
	}
	status(true, "visitor")
	if err := s.Reconfigure(RuntimeConfig{Direct: true}); err != nil {
		t.Fatal(err)
	}
	status(true, "visitor")
	for _, spec := range [][2]string{
		{"GET", loginSite + "/redirect"},
		{"GET", "http://example.org/"},
		{"GET", "https://user@example.org/"},
		{"GET", "https://example.org:8443/"},
		{"POST", loginSite},
	} {
		req, err := http.NewRequest(spec[0], spec[1], nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := s.net.client.Do(req); err == nil {
			resp.Body.Close()
			t.Errorf("allowed %v", spec)
		}
	}
	UseWebSession(s, nil)
	status(false, "")
	if !UseWebSession(s, cookies) {
		t.Fatal("reattach failed")
	}
	if err := s.Reconfigure(RuntimeConfig{ProfileDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	status(false, "")
}

func TestWebSessionLogoutDuringFetch(t *testing.T) {
	started := make(chan struct{})
	s := webScript(t, func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	UseWebSession(s, webCookies(func(*url.URL) ([]*http.Cookie, error) { return nil, nil }))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.AuthStatus(ctx); done <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("fetch did not start")
	}
	UseWebSession(s, nil)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("logged-out request succeeded")
		}
	case <-ctx.Done():
		t.Fatal("logout did not cancel fetch")
	}
}
