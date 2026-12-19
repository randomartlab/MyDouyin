package livehub

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"douyin/internal/dy"
	"douyin/internal/live"
)

// #947: a room Douyin would not answer for (its throttle's HTTP 444, a
// timeout) is not a room that ended. Opening it must fail as a retryable
// error, not settle on 主播当前未开播, which also marks the list 未开播;
// only Douyin's own "ended" answer is offline.
func TestDouyinResolveStreamRefusedIsNotOffline(t *testing.T) {
	var refuse atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "ttwid", Value: "anon", Path: "/"})
		case "/webcast/room/web/enter/":
			if refuse.Load() {
				w.WriteHeader(444)
				return
			}
			w.Write([]byte(`{"status_code":0,"data":{"room_status":2,"data":[]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	c, err := dy.NewAt(t.TempDir(), tr)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(Config{Douyin: c})
	if err != nil {
		t.Fatal(err)
	}
	p := &douyinProvider{h: h}
	req := live.StreamRequest{RoomID: "885087129413"}

	refuse.Store(true)
	plan, err := p.ResolveStream(t.Context(), req)
	if err == nil || plan.State == live.StateOffline {
		t.Fatalf("refused room: plan state %q err %v, want an error and no offline state", plan.State, err)
	}

	refuse.Store(false)
	plan, err = p.ResolveStream(t.Context(), req)
	if err != nil || plan.State != live.StateOffline {
		t.Fatalf("ended room: plan state %q err %v, want offline", plan.State, err)
	}
}
