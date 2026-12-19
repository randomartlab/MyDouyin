package twitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/live"
)

// A media playlist as Twitch serves the "site" player when it opens on an ad
// (captured 2026-12-18, URLs shortened): the window holds only ad segments.
const adPlaylist = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:6
#EXT-X-MEDIA-SEQUENCE:100
#EXT-X-DATERANGE:ID="source-1797579542",CLASS="twitch-stream-source",START-DATE="2026-12-18T07:39:02.687Z",END-ON-NEXT=YES,X-TV-TWITCH-STREAM-SOURCE="Amazon|2474283100495"
#EXT-X-DATERANGE:ID="stitched-ad-1797579542-30235000000",CLASS="twitch-stitched-ad",START-DATE="2026-12-18T07:39:02.687Z",DURATION=30.235
#EXT-X-DISCONTINUITY
#EXTINF:2.000,Amazon|2474283100495.0
https://edge.example/ad/1.ts
#EXTINF:2.000,Amazon|2474283100495.0
https://edge.example/ad/2.ts
`

const livePlaylist = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:6
#EXT-X-MEDIA-SEQUENCE:100
#EXT-X-DATERANGE:ID="source-1797579542",CLASS="twitch-stream-source",START-DATE="2026-12-18T07:39:02.687Z",END-ON-NEXT=YES,X-TV-TWITCH-STREAM-SOURCE="live"
#EXTINF:2.000,live
https://edge.example/live/1.ts
#EXTINF:2.000,live
https://edge.example/live/2.ts
`

var playerTypeRe = regexp.MustCompile(`playerType:"([a-z-]+)"`)

// adTwitch serves the GraphQL token, Usher and the media playlists, and, as
// Twitch does, stitches an ad into the playlist of a "site" player's token.
func adTwitch(t *testing.T, gqlGate func()) (*Client, *httptest.Server) {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/gql":
			if gqlGate != nil {
				gqlGate()
			}
			var body struct {
				Query string `json:"query"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			m := playerTypeRe.FindStringSubmatch(body.Query)
			if m == nil {
				http.Error(w, "no player type", http.StatusBadRequest)
				return
			}
			tok, _ := json.Marshal(fmt.Sprintf(`{"channel":"bigstream","player_type":%q}`, m[1]))
			fmt.Fprintf(w, `{"data":{"user":%s,"streamPlaybackAccessToken":{"value":%s,"signature":"SIG","authorization":{"isForbidden":false}}}}`, liveUser, tok)
		case strings.HasPrefix(r.URL.Path, "/api/channel/hls/"):
			var tok struct {
				PlayerType string `json:"player_type"`
			}
			_ = json.Unmarshal([]byte(r.URL.Query().Get("token")), &tok)
			fmt.Fprintf(w, "#EXTM3U\n#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID=\"chunked\",NAME=\"1080p60 (source)\"\n"+
				"#EXT-X-STREAM-INF:BANDWIDTH=6142508,RESOLUTION=1920x1080,VIDEO=\"chunked\"\n%s/media/%s.m3u8\n", srv.URL, tok.PlayerType)
		case strings.HasPrefix(r.URL.Path, "/media/"):
			if r.URL.Path == "/media/site.m3u8" {
				_, _ = io.WriteString(w, adPlaylist)
			} else {
				_, _ = io.WriteString(w, livePlaylist)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.Client())
	c.GQLURL, c.UsherURL = srv.URL+"/gql", srv.URL
	return c, srv
}

// #1025: a room opens on the stream itself, not on a commercial break.
func TestResolveStreamPlaysWithoutStitchedAds(t *testing.T) {
	c, srv := adTwitch(t, nil)
	plan, err := c.ResolveStream(t.Context(), live.StreamRequest{Platform: live.PlatformTwitch, RoomID: "bigstream", AutoHighest: true})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Get(plan.HlsURL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "twitch-stitched-ad") || strings.Contains(string(body), ",Amazon|") {
		t.Fatalf("the room's playlist %s opens on an ad:\n%s", plan.HlsURL, body)
	}
	if !strings.Contains(string(body), ",live\n") || len(plan.Qualities) != 1 || plan.Qualities[0].Label != "1080p60 (source)" {
		t.Fatalf("plan %+v playlist:\n%s", plan, body)
	}
}

// #1025: the connection to Usher is opened while GraphQL answers, so the
// playlist request does not wait for a second handshake after the first.
func TestResolveStreamConnectsToUsherDuringGraphQL(t *testing.T) {
	dialed := make(chan struct{})
	var once sync.Once
	usher := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, masterFixture)
	}))
	usher.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			once.Do(func() { close(dialed) })
		}
	}
	usher.Start()
	t.Cleanup(usher.Close)

	gql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-dialed:
		case <-time.After(3 * time.Second):
			http.Error(w, "usher was not dialed while the token was asked for", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintf(w, `{"data":{"user":%s,"streamPlaybackAccessToken":{"value":"{}","signature":"SIG"}}}`, liveUser)
	}))
	t.Cleanup(gql.Close)

	c := NewClient(&http.Client{Timeout: 5 * time.Second})
	c.GQLURL, c.UsherURL = gql.URL, usher.URL
	plan, err := c.ResolveStream(t.Context(), live.StreamRequest{RoomID: "bigstream"})
	if err != nil || plan.HlsURL == "" {
		t.Fatalf("plan %+v %v", plan, err)
	}
}

// Leaving the room while GraphQL hangs ends the resolve with the cancel.
func TestResolveStreamCancelledWhileGraphQLHangs(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	c, _ := adTwitch(t, func() { <-release })
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := c.ResolveStream(ctx, live.StreamRequest{RoomID: "bigstream"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("resolve took %v after the cancel", d)
	}
}

func TestResolveStreamUsherFailureIsAnError(t *testing.T) {
	f := &fakeTwitch{channels: map[string]string{"bigstream": liveUser},
		usher: func(string) (int, string) { return http.StatusBadGateway, "" }}
	plan, err := newFakeClient(t, f).ResolveStream(t.Context(), live.StreamRequest{RoomID: "bigstream"})
	if err == nil || plan.HlsURL != "" {
		t.Fatalf("usher 502: %+v %v", plan, err)
	}
}
