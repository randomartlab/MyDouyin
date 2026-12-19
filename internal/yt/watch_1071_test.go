package yt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Both answers are what one proxy exit gave on 2026-12-19 for dQw4w9WgXcQ:
// /youtubei/v1/player refused it, the anonymous watch page played it.
const (
	playerReload = `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"需要重新加载页面。"}}`
	playerLogin  = `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"请登录，以便我们确认你不是聊天机器人"}}`
	watchOK      = `{"playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"dQw4w9WgXcQ","title":"Demo"},"streamingData":{"serverAbrStreamingUrl":"https://rr1.googlevideo.com/videoplayback?sabr=1"}}`
)

// ytHits counts what a fake YouTube was asked, and with which cookies.
type ytHits struct {
	mu            sync.Mutex
	player, watch int
	watchCookies  []string
}

// fakeYouTube answers /player with player and the watch page with watch,
// or signedWatch when the request carries the web sign-in cookies.
func fakeYouTube(t *testing.T, player, watch, signedWatch string) (*httptest.Server, *ytHits) {
	t.Helper()
	h := &ytHits{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch {
		case r.URL.Path == "/youtubei/v1/player":
			h.player++
			_, _ = w.Write([]byte(player))
		case r.URL.Path == "/watch":
			h.watch++
			cookie := r.Header.Get("Cookie")
			h.watchCookies = append(h.watchCookies, cookie)
			body := watch
			if strings.Contains(cookie, "SAPISID") {
				body = signedWatch
			}
			_, _ = w.Write([]byte(`<script>var ytInitialPlayerResponse = ` + body + `;</script>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, h
}

// TestWatchFallsBackToAnonymousWatchPageWithoutWebCookies is #1071: a TV,
// phone or iOS core signs in with a TV OAuth token and has no web cookies.
// When /player turns it away as a bot, the anonymous watch page can still
// play the video on the same exit, so Watch must try it before giving up.
func TestWatchFallsBackToAnonymousWatchPageWithoutWebCookies(t *testing.T) {
	for _, tc := range []struct{ name, player string }{
		{"UNPLAYABLE reload", playerReload},
		{"LOGIN_REQUIRED bot", playerLogin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, hits := fakeYouTube(t, tc.player, watchOK, "")
			c := New(Config{HTTPClient: srv.Client(), BaseURL: srv.URL})
			c.SetSigning(srv.URL+"/s/player/abc/base.js", 20437)

			ws, err := c.Watch(context.Background(), "dQw4w9WgXcQ")
			if err != nil {
				t.Fatal(err)
			}
			if ws.NeedSignIn || ws.PlayabilityErr != "" || ws.ServerABRURL == "" {
				t.Fatalf("NeedSignIn=%v err=%q sabr=%q, want the watch page's stream", ws.NeedSignIn, ws.PlayabilityErr, ws.ServerABRURL)
			}
			if hits.player != 1 || hits.watch != 1 {
				t.Fatalf("asked /player %d and /watch %d times, want once each", hits.player, hits.watch)
			}
			if got := hits.watchCookies[0]; got != consentCookie {
				t.Fatalf("anonymous watch page sent Cookie %q, want %q", got, consentCookie)
			}
			if !c.FastWatchReady() {
				t.Fatal("a bot check dropped the known signatureTimestamp, the next video loses the fast /player path")
			}
		})
	}
}

// TestWatchBotCheckedEverywhereStillAsksForVerification: when the watch
// page refuses too, the answer is still the bot check, with no more requests
// than the one fallback (and the signed-in retry when there are cookies).
func TestWatchBotCheckedEverywhereStillAsksForVerification(t *testing.T) {
	for _, tc := range []struct {
		name               string
		cookies            func() string
		wantWatch          int
		wantSignedWatchHit bool
	}{
		{"no web cookies", nil, 1, false},
		{"web cookies", func() string { return "SAPISID=abc; LOGIN_INFO=xyz" }, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, hits := fakeYouTube(t, playerReload, playerLogin, playerLogin)
			c := New(Config{HTTPClient: srv.Client(), BaseURL: srv.URL, WebCookies: tc.cookies})
			c.SetSigning(srv.URL+"/s/player/abc/base.js", 20437)

			ws, err := c.Watch(context.Background(), "dQw4w9WgXcQ")
			if err != nil {
				t.Fatal(err)
			}
			if !ws.NeedSignIn || !strings.Contains(ws.PlayabilityErr, "机器人") {
				t.Fatalf("NeedSignIn=%v err=%q, want the bot check", ws.NeedSignIn, ws.PlayabilityErr)
			}
			if hits.player != 1 || hits.watch != tc.wantWatch {
				t.Fatalf("asked /player %d and /watch %d times, want 1 and %d", hits.player, hits.watch, tc.wantWatch)
			}
			signed := strings.Contains(strings.Join(hits.watchCookies, "|"), "SAPISID")
			if signed != tc.wantSignedWatchHit {
				t.Fatalf("watch page cookies %q", hits.watchCookies)
			}
		})
	}
}

// TestWatchKeepsPlayerVerdictWhenWatchPageFails: a watch page that does not
// load is no reason to lose what /player said.
func TestWatchKeepsPlayerVerdictWhenWatchPageFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/youtubei/v1/player" {
			_, _ = w.Write([]byte(playerLogin))
			return
		}
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := New(Config{HTTPClient: srv.Client(), BaseURL: srv.URL})
	c.SetSigning(srv.URL+"/s/player/abc/base.js", 20437)

	ws, err := c.Watch(context.Background(), "dQw4w9WgXcQ")
	if err != nil {
		t.Fatalf("Watch = %v, want /player's bot check", err)
	}
	if !ws.NeedSignIn {
		t.Fatalf("NeedSignIn=false err=%q", ws.PlayabilityErr)
	}
}
