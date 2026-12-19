package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"douyin/internal/live"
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

// #940: ModeLive reaches Twitch's API, media and images through the overseas
// proxy of the settings and follows a change of it; the domestic platforms
// do not go through it.
func TestLiveTwitchUsesOverseasProxyDomesticDoesNot(t *testing.T) {
	origin := newNamedServer(t, "origin")
	proxy1 := newNamedServer(t, "proxy-1")
	proxy2 := newNamedServer(t, "proxy-2")

	c := startCore(t, Config{})
	setProxy := func(u string) {
		t.Helper()
		if _, err := c.applySettings([]byte(`{"proxyUrl":"` + u + `"}`)); err != nil {
			t.Fatal(err)
		}
	}
	setProxy(proxy1.URL)
	a, err := c.mode(ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	lm := a.(*liveMode)
	tw := lm.hub.Twitch()
	tw.GQLURL = origin.URL + "/gql"

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	check := func(proxy string) {
		t.Helper()
		st, err := tw.CheckStatus(ctx, "shroud")
		if err != nil {
			t.Fatalf("Twitch CheckStatus: %v", err)
		}
		if st.Anchor != proxy {
			t.Errorf("Twitch GraphQL answered by %q, want %q", st.Anchor, proxy)
		}
		media := newLiveStreamClient(lm, live.PlatformTwitch)
		if media == nil {
			t.Fatal("Twitch streams through the media default, which knows no overseas proxy")
		}
		resp, err := media.Get(origin.URL + "/seg.ts")
		if err != nil {
			t.Fatalf("Twitch media: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != proxy {
			t.Errorf("Twitch media answered by %q, want %q", body, proxy)
		}
		img, _, ok, err := lm.Image(ctx, "http://static-cdn.jtvnw.net/jtv_user_pictures/shroud.png")
		if !ok || err != nil || string(img) != proxy {
			t.Errorf("Twitch image = %q, %v, %v; want answered by %q", img, ok, err, proxy)
		}
		// A domestic cover's host does not resolve: only a proxy could answer it.
		img, _, _, _ = lm.Image(ctx, "http://huyaimg.msstatic.com.invalid/cover.jpg")
		if string(img) == proxy {
			t.Errorf("Huya image answered by the overseas proxy %q", proxy)
		}
	}
	check("proxy-1")
	setProxy(proxy2.URL)
	check("proxy-2")
}
