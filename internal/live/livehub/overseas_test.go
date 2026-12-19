package livehub

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/live"
)

// hostLog is a transport that notes each host asked for and answers Twitch's
// GraphQL and Usher as a live channel would; anything else fails.
type hostLog struct {
	mu    sync.Mutex
	hosts []string
}

func (h *hostLog) RoundTrip(req *http.Request) (*http.Response, error) {
	h.mu.Lock()
	h.hosts = append(h.hosts, req.URL.Hostname())
	h.mu.Unlock()
	answer := func(body string) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	}
	switch req.URL.Hostname() {
	case "gql.twitch.tv":
		return answer(`{"data":{"user":{"login":"shroud","displayName":"shroud","stream":{"title":"t","viewersCount":1}},` +
			`"streamPlaybackAccessToken":{"value":"tok","signature":"sig"}}}`)
	case "usher.ttvnw.net":
		return answer("#EXTM3U\n" +
			`#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID="chunked",NAME="1080p60 (source)"` + "\n" +
			`#EXT-X-STREAM-INF:BANDWIDTH=6000000,RESOLUTION=1920x1080,VIDEO="chunked"` + "\n" +
			"https://video.example/chunked.m3u8\n")
	}
	return nil, errors.New("hostLog: no route")
}

func (h *hostLog) seen() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.hosts)
}

// #940: every Twitch request, its chat's web socket included, goes through
// the overseas client; the domestic platforms keep the direct one.
func TestTwitchUsesOverseasClientDomesticUsesDirect(t *testing.T) {
	direct, overseas := &hostLog{}, &hostLog{}
	h, err := New(Config{
		HTTPClient:         &http.Client{Transport: direct},
		OverseasHTTPClient: &http.Client{Transport: overseas},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	plan, err := h.ResolveStream(ctx, live.StreamRequest{Platform: live.PlatformTwitch, RoomID: "shroud"})
	if err != nil {
		t.Fatalf("Twitch ResolveStream: %v", err)
	}
	if plan.HlsURL != "https://video.example/chunked.m3u8" {
		t.Fatalf("Twitch HlsURL = %q", plan.HlsURL)
	}
	chatCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	_ = h.ConnectDanmaku(chatCtx, live.PlatformTwitch, "shroud", nil)
	cancel()
	_, _ = h.CheckStatus(ctx, live.PlatformHuya, "660000")
	_, _ = h.CheckStatus(ctx, live.PlatformDouyu, "9999")

	// The set of hosts: Usher's connection is opened while GraphQL answers
	// (#1025), so it is asked twice and not in a fixed order.
	want := []string{"gql.twitch.tv", "irc-ws.chat.twitch.tv", "usher.ttvnw.net"}
	got := overseas.seen()
	slices.Sort(got)
	if got = slices.Compact(got); !slices.Equal(got, want) {
		t.Errorf("overseas client asked %q, want %q", got, want)
	}
	gotDirect := direct.seen()
	if len(gotDirect) == 0 {
		t.Fatal("the domestic platforms asked nothing of the direct client")
	}
	for _, host := range gotDirect {
		if strings.Contains(host, "twitch") || strings.Contains(host, "ttvnw") {
			t.Errorf("direct client asked Twitch's %q", host)
		}
	}
}
