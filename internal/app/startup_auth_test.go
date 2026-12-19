package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"douyin/internal/bili"
	"douyin/internal/dy"
)

func TestBiliStartupAuth(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"offline", "", true},
		{"empty", "", true},
		{"unavailable", "", true},
		{"risk", `{"code":-352}`, true},
		{"incomplete", `{"code":0,"data":{}}`, true},
		{"missing-mid", `{"code":0,"data":{"isLogin":true}}`, true},
		{"wrong-account", `{"code":0,"data":{"isLogin":true,"mid":123}}`, true},
		{"rejected", `{"code":-101,"data":{"isLogin":false}}`, false},
		{"verified", `{"code":0,"data":{"isLogin":true,"mid":42,"uname":"online"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/x/web-interface/nav" {
					if _, err := r.Cookie("SESSDATA"); err != nil {
						t.Error("no session on verification request")
					}
					if tc.name == "unavailable" {
						w.WriteHeader(http.StatusServiceUnavailable)
					}
					_, _ = w.Write([]byte(tc.body))
					return
				}
				_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"device"}}`))
			}))
			defer srv.Close()
			cfg := bili.Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL}
			bili.New(cfg).SetSession(bili.Session{SESSDATA: "test-private", Account: bili.Account{MID: 42, Name: "cached"}})
			b := newBiliApp(cfg)
			b.svc = newDesktopBili(cfg)
			a := &app{bili: b, posted: make(chan func(), 4)}
			if tc.name == "offline" {
				srv.Close()
			}
			a.biliCheckAuth()
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(3 * time.Second):
				t.Fatal("no verification result")
			}
			if b.signedIn != tc.want || b.svc.LoggedIn() != tc.want || bili.New(cfg).LoggedIn() != tc.want {
				t.Fatalf("after verification: ui=%v service=%v want=%v", b.signedIn, b.svc.LoggedIn(), tc.want)
			}
			if tc.want && (b.account.MID != 42 || bili.New(cfg).CurrentAccount().MID != 42) {
				t.Fatal("verification changed the active account")
			}
			if tc.name == "verified" && b.account.Name != "online" {
				t.Fatal("profile not refreshed")
			}
		})
	}
}

type startupTransport func(*http.Request) (*http.Response, error)

func (f startupTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestBiliStartupAuthDuringSwitch(t *testing.T) {
	var c *desktopBili
	tr := startupTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/x/web-interface/nav" {
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		}
		c.SetSession(bili.Session{SESSDATA: "new", Account: bili.Account{MID: 43}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":-101}`))}, nil
	})
	cfg := bili.Config{ProfileDir: t.TempDir(), HTTPClient: &http.Client{Transport: tr}}
	c = newDesktopBili(cfg).(*desktopBili)
	c.SetSession(bili.Session{SESSDATA: "old", Account: bili.Account{MID: 42}})
	_, _, err := c.NavAccount(t.Context())
	if err == nil || bili.New(cfg).CurrentAccount().MID != 43 {
		t.Fatal("stale response signed out the new account")
	}
}

func TestDouyinStartupAuth(t *testing.T) {
	for _, tc := range []struct {
		name, diagnostic string
	}{
		{"offline", "timeout"},
		{"unreadable", "WebView read failed"},
		{"empty", "restore unconfirmed"},
		{"unavailable", "inconclusive"},
		{"rejected", "rejected by API and WebView"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			defer log.SetOutput(log.Writer())
			log.SetOutput(&logs)
			dir := t.TempDir()
			path := filepath.Join(dir, "cookies.json")
			raw := []byte(`[{"name":"sessionid","domain":".douyin.com","path":"/","value":"test-private","expires":4102444800,"secure":true,"httpOnly":true},{"name":"expired","domain":".douyin.com","expires":1},{"name":"foreign","domain":"otherdouyin.com"}]`)
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			bili.New(bili.Config{ProfileDir: dir}).SetSession(bili.Session{SESSDATA: "test-private", Account: bili.Account{MID: 42}})
			tr := &http.Transport{}
			tr.RegisterProtocol("https", startupTransport(func(req *http.Request) (*http.Response, error) {
				if _, err := req.Cookie("sessionid"); err != nil {
					t.Fatal("missing session on login check")
				}
				switch tc.name {
				case "offline":
					return nil, context.DeadlineExceeded
				case "rejected":
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status_code":8}`))}, nil
				case "unavailable":
					return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
				default:
					t.Fatal("checked login without WebView session")
					return nil, nil
				}
			}))
			c, err := dy.NewAt(dir, tr)
			if err != nil {
				t.Fatal(err)
			}
			a := &app{c: c, settingsFile: filepath.Join(dir, "settings.json")}
			a.restoreLocalAccounts()
			if !a.signedIn || a.bili == nil || !a.bili.signedIn || a.bili.authChecked || a.bili.account.MID != 42 {
				t.Fatal("local logins not available before entering either mode")
			}
			if a.bili.svc.MediaClient().Timeout != 0 {
				t.Fatal("startup verification imposed an API timeout on video streaming")
			}
			var web []dy.Cookie
			ok := restoreDouyinLogin(c, func() ([]dy.Cookie, error) {
				if tc.name == "unreadable" {
					return nil, errors.New("test-private")
				}
				return web, nil
			}, func(cs []mygo.Cookie) error {
				if len(cs) != 1 || !cs[0].HTTPOnly || !cs[0].Secure || cs[0].Expires.Unix() != 4102444800 {
					t.Fatal("wrong cookies seeded")
				}
				if tc.name != "empty" {
					web = dyCookies(cs)
				}
				return nil
			}, func() loginCheck {
				if tc.name != "rejected" {
					t.Fatal("transient failure interpreted as logout")
				}
				return loginCheckInvalid
			})
			got, err := os.ReadFile(path)
			if tc.name == "rejected" {
				if ok || c.SignedIn() || !errors.Is(err, os.ErrNotExist) {
					t.Fatal("confirmed rejection kept session")
				}
			} else if !ok || !c.SignedIn() || !bytes.Equal(got, raw) {
				t.Fatal("lost local session during startup")
			}
			if strings.Contains(logs.String(), "test-private") || !strings.Contains(logs.String(), tc.diagnostic) {
				t.Fatal("unsafe or missing diagnostics")
			}
		})
	}
}

func TestStartupAuthCookieExpiry(t *testing.T) {
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	dir := t.TempDir()
	for _, raw := range []string{
		`[{"name":"sessionid","value":"test-private","expires":1},{"name":"ttwid","value":"device"}]`,
		`[{"name":"ttwid","value":"device"}]`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "cookies.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		c, err := dy.NewAt(dir, &http.Transport{})
		if err != nil || c.SignedIn() {
			t.Error("expired or device cookie became a user login")
		}
	}
	if strings.Contains(buf.String(), "test-private") || !strings.Contains(buf.String(), "expired") || !strings.Contains(buf.String(), "missing") {
		t.Error("missing or unsafe session diagnostics")
	}
}

func TestWriteWebCookiesDefaultsToDefaultSession(t *testing.T) {
	oldSet := setOverseasCookie
	t.Cleanup(func() { setOverseasCookie = oldSet })
	var gotStore mygo.CookiesModule
	var got []mygo.Cookie
	setOverseasCookie = func(m mygo.CookiesModule, ck mygo.Cookie) error {
		gotStore = m
		got = append(got, ck)
		return nil
	}
	ck := mygo.Cookie{Name: "sessionid", Value: "restored", Domain: ".douyin.com", Path: "/"}
	if err := writeWebCookies(nil, []mygo.Cookie{ck}); err != nil {
		t.Fatalf("writeWebCookies(nil) error: %v", err)
	}
	if gotStore != mygo.DefaultSession().Cookies || len(got) != 1 || got[0].Name != "sessionid" {
		t.Fatalf("writeWebCookies(nil) wrote store=%v cookies=%+v, want default session", gotStore, got)
	}
}
