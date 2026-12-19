package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	livepkg "douyin/internal/live"
	"douyin/internal/media"
)

// newNamedServer answers every request, plain or as a forward proxy, with
// its name: Twitch's GraphQL as a channel whose display name it is, anything
// else as the body.
func newNamedServer(t *testing.T, name string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gql" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":{"user":{"login":"shroud","displayName":"`+name+`"}}}`)
			return
		}
		_, _ = io.WriteString(w, name)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func answeredBy(t *testing.T, c *http.Client, rawURL string) string {
	t.Helper()
	resp, err := c.Get(rawURL)
	if err != nil {
		t.Fatalf("GET %s: %v", rawURL, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// #940: Twitch's API, media and images go through the overseas proxy the
// settings name, as TikTok's and YouTube's do, and follow a change of it;
// the domestic platforms keep connecting directly.
func TestMyLiveTwitchUsesOverseasProxyDomesticStaysDirect(t *testing.T) {
	origin := newNamedServer(t, "origin")
	proxy1 := newNamedServer(t, "proxy-1")
	proxy2 := newNamedServer(t, "proxy-2")

	env := newMyLiveTestEnv(t)
	env.a.proxyURL = proxy1.URL
	var mu sync.Mutex
	streamClients := map[livepkg.Platform]*http.Client{}
	origOpen := env.a.openLiveStream
	env.a.openLiveStream = func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error) {
		mu.Lock()
		for _, p := range []livepkg.Platform{livepkg.PlatformTwitch, livepkg.PlatformHuya} {
			if strings.Contains(rawURL, "/"+string(p)+"/") {
				streamClients[p] = opts.Client
			}
		}
		mu.Unlock()
		return origOpen(ctx, rawURL, opts, native)
	}
	env.a.switchMode(modeLive)
	env.settle()
	l := env.a.ml

	tw := l.hub.Twitch()
	tw.GQLURL = origin.URL + "/gql"
	twitchAPI := func() string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := tw.CheckStatus(ctx, "shroud")
		if err != nil {
			t.Fatalf("Twitch CheckStatus: %v", err)
		}
		return st.Anchor
	}

	openIn := func(p livepkg.Platform, room string) *http.Client {
		t.Helper()
		env.a.liveOpenRoomInSlot(0, p, room, "", "", "", "")
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			env.settle()
			mu.Lock()
			c := streamClients[p]
			mu.Unlock()
			if c != nil {
				return c
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s stream never opened", p)
		return nil
	}
	twitchMedia := openIn(livepkg.PlatformTwitch, "shroud")
	huyaMedia := openIn(livepkg.PlatformHuya, "660000")

	const twitchImage = "http://static-cdn.jtvnw.net/jtv_user_pictures/shroud.png"
	image := func(rawURL string) string {
		t.Helper()
		b, err := l.img.fetch(rawURL)
		if err != nil {
			t.Fatalf("image %s: %v", rawURL, err)
		}
		return string(b)
	}

	check := func(proxy string) {
		t.Helper()
		if got := twitchAPI(); got != proxy {
			t.Errorf("Twitch GraphQL answered by %q, want %q", got, proxy)
		}
		if got := answeredBy(t, twitchMedia, origin.URL+"/seg.ts"); got != proxy {
			t.Errorf("Twitch media answered by %q, want %q", got, proxy)
		}
		if got := image(twitchImage); got != proxy {
			t.Errorf("Twitch image answered by %q, want %q", got, proxy)
		}
		if got := answeredBy(t, huyaMedia, origin.URL+"/seg.flv"); got != "origin" {
			t.Errorf("Huya media answered by %q, want a direct connection", got)
		}
		if got := image(origin.URL + "/huya.jpg"); got != "origin" {
			t.Errorf("Huya image answered by %q, want a direct connection", got)
		}
	}
	check("proxy-1")

	if err := env.a.applyProxySetting(proxy2.URL); err != nil {
		t.Fatal(err)
	}
	check("proxy-2")
}
