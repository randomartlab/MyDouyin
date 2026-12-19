package plugin

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// xhsSite is a TLS stand-in for every *.xiaohongshu.com host. It hands out
// sessions the way the live site does (2026-12-18): activate answers a
// visitor session in the body and as Set-Cookie on .xiaohongshu.com, and
// user/me goes by the first web_session the request carries.
type xhsSite struct {
	srv          *httptest.Server
	statusCookie bool // the QR status reply also sets web_session

	mu       sync.Mutex
	sent     []xhsSent
	visitors atomic.Int32
}

type xhsSent struct {
	host, path string
	sessions   []string
}

func newXHSSite(t *testing.T, statusCookie bool) *xhsSite {
	t.Helper()
	s := &xhsSite{statusCookie: statusCookie}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	s.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // closed instances drop idle TLS conns
	s.srv.StartTLS()
	t.Cleanup(s.srv.Close)
	return s
}

func (s *xhsSite) serve(w http.ResponseWriter, r *http.Request) {
	var sessions []string
	for _, c := range r.Cookies() {
		if c.Name == "web_session" {
			sessions = append(sessions, c.Value)
		}
	}
	s.mu.Lock()
	s.sent = append(s.sent, xhsSent{r.Host, r.URL.Path, sessions})
	s.mu.Unlock()
	domainCookie := func(name, value string) {
		w.Header().Add("Set-Cookie", name+"="+value+"; Domain=.xiaohongshu.com; Path=/; Max-Age=31536000")
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/":
		// The real chain gets gid from webprofile once activate's ssk is
		// decrypted; the stand-in cannot mint an ssk, so it sets gid here.
		domainCookie("gid", "device")
		io.WriteString(w, "<html></html>")
	case "/api/sns/web/v1/login/activate":
		v := fmt.Sprintf("visitor-%d", s.visitors.Add(1))
		domainCookie("web_session", v)
		fmt.Fprintf(w, `{"success":true,"code":0,"data":{"session":%q}}`, v)
	case "/api/sns/web/v1/login/qrcode/create":
		io.WriteString(w, `{"success":true,"code":0,"data":{"qr_id":"q1","code":"c1","url":"https://xhslink.com/q"}}`)
	case "/api/qrcode/userinfo":
		io.WriteString(w, `{"success":true,"code":0,"data":{"codeStatus":2}}`)
	case "/api/sns/web/v1/login/qrcode/status":
		if s.statusCookie {
			domainCookie("web_session", "member")
		}
		io.WriteString(w, `{"success":true,"code":0,"data":{"code_status":2,"login_info":{"session":"member","user_id":"u1"}}}`)
	case "/api/sns/web/v2/user/me":
		if len(sessions) > 0 && sessions[0] == "member" {
			io.WriteString(w, `{"success":true,"code":0,"data":{"user_id":"u1","nickname":"CADxwz"}}`)
		} else {
			io.WriteString(w, `{"success":true,"code":0,"data":{"guest":true,"user_id":"g1"}}`)
		}
	default:
		io.WriteString(w, `{"success":true,"code":0,"data":{}}`)
	}
}

// take returns and forgets the requests seen so far.
func (s *xhsSite) take() []xhsSent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.sent
	s.sent = nil
	return out
}

// open starts an xhs instance on the real hostnames, all routed to the site.
func (s *xhsSite) open(t *testing.T, profileDir string) *scriptInstance {
	t.Helper()
	sub, err := fs.Sub(builtinFS, "builtin/xhs")
	if err != nil {
		t.Fatal(err)
	}
	m, err := readManifestFromFS(sub, true, "")
	if err != nil {
		t.Fatal(err)
	}
	cp, err := compilePluginFS(m, sub)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := newScriptInstance(m, RuntimeConfig{BaseURL: m.Network.BaseURL, ProfileDir: profileDir, Direct: true}, nil, cp)
	if err != nil {
		t.Fatal(err)
	}
	addr := s.srv.Listener.Addr().String()
	inst.net.tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	inst.net.tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	t.Cleanup(func() { _ = inst.Close() })
	return inst
}

// wantOnlySession fails unless every request that carried a session carried
// only the given value, and the edith API calls carried it. (Copies imported
// for the other hosts also reach edith, so the value may repeat.)
func wantOnlySession(t *testing.T, step string, sent []xhsSent, session string) {
	t.Helper()
	edith := 0
	for _, r := range sent {
		if r.host == "edith.xiaohongshu.com" {
			edith++
		} else if len(r.sessions) == 0 {
			continue
		}
		if len(r.sessions) == 0 || slices.ContainsFunc(r.sessions, func(s string) bool { return s != session }) {
			t.Errorf("%s: %s%s sent web_session %v, want only %q", step, r.host, r.path, r.sessions, session)
		}
	}
	if edith == 0 {
		t.Errorf("%s: no edith request", step)
	}
}

func xhsSignedIn(t *testing.T, step string, inst *scriptInstance) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := inst.AuthStatus(ctx)
	if err != nil || !a.SignedIn || a.Nickname != "CADxwz" {
		t.Fatalf("%s: auth %+v %v", step, a, err)
	}
}

// A QR sign-in replaces the visitor session everywhere, whether the status
// reply sets the cookie or only returns it: every worker and every signed-in
// feature then sends the account's session alone, and so does a restart.
func TestXHSQRLoginKeepsTheAccountSession(t *testing.T) {
	for _, statusCookie := range []bool{false, true} {
		t.Run(fmt.Sprintf("statusSetsCookie=%v", statusCookie), func(t *testing.T) {
			site := newXHSSite(t, statusCookie)
			dir := t.TempDir()
			inst := site.open(t, dir)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			start, err := inst.QRSessionStart(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if site.visitors.Load() != 1 {
				t.Fatalf("visitor activations before sign-in = %d, want 1", site.visitors.Load())
			}
			site.take()
			poll, err := inst.QRSessionPoll(ctx, start.SessionID)
			if err != nil || poll.Status != "confirmed" || poll.Account != "CADxwz" {
				t.Fatalf("poll: %+v %v", poll, err)
			}
			xhsSignedIn(t, "after sign-in", inst)
			site.take()

			// Several workers at once, across the signed-in features.
			var wg sync.WaitGroup
			errs := make(chan error, 8)
			for i := range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					var err error
					switch i % 3 {
					case 0:
						var a AuthInfo
						if a, err = inst.AuthStatus(ctx); err == nil && !a.SignedIn {
							err = fmt.Errorf("signed out: %+v", a)
						}
					case 1:
						_, err = inst.BrowseCatalog(ctx, BrowseQuery{Kind: "me", Page: 1})
					default:
						var chans []ChannelSpec
						if chans, err = inst.Channels(ctx); err == nil && !slices.ContainsFunc(chans, func(c ChannelSpec) bool { return c.ID == "me" }) {
							err = fmt.Errorf("no 我 channel: %+v", chans)
						}
					}
					errs <- err
				}()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatal(err)
				}
			}
			wantOnlySession(t, "signed-in features", site.take(), "member")

			// Restart: a new instance reads the same profile.
			if err := inst.Close(); err != nil {
				t.Fatal(err)
			}
			again := site.open(t, dir)
			xhsSignedIn(t, "after restart", again)
			if _, err := again.HomeFeed(ctx, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := again.BrowseCatalog(ctx, BrowseQuery{Kind: "me", Page: 1}); err != nil {
				t.Fatal(err)
			}
			sent := site.take()
			wantOnlySession(t, "after restart", sent, "member")
			if slices.ContainsFunc(sent, func(r xhsSent) bool { return strings.HasSuffix(r.path, "/login/activate") }) {
				t.Error("restart ran the visitor activation again")
			}
		})
	}
}

// A pasted browser cookie replaces the visitor session the site set on
// .xiaohongshu.com instead of being sent after it.
func TestXHSImportedCookieReplacesVisitorSession(t *testing.T) {
	site := newXHSSite(t, false)
	inst := site.open(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := inst.HomeFeed(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if site.visitors.Load() != 1 {
		t.Fatalf("visitor activations = %d, want 1", site.visitors.Load())
	}
	site.take()
	if err := inst.ImportCookie("a1=" + strings.Repeat("a", 52) + "; web_session=member"); err != nil {
		t.Fatal(err)
	}
	xhsSignedIn(t, "after import", inst)
	if _, err := inst.HomeFeed(ctx, ""); err != nil {
		t.Fatal(err)
	}
	wantOnlySession(t, "after import", site.take(), "member")
}
