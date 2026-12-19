package core

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	"douyin/internal/media"
	"douyin/internal/yt"
)

// signingCompanion signs as a paired desktop does.
type signingCompanion struct{}

func (signingCompanion) Online() bool { return true }
func (signingCompanion) WebEval(context.Context, string, string, string, string) (WebResult, error) {
	return WebResult{}, errors.New("not here")
}
func (signingCompanion) YTPrepare(_ context.Context, req YTPrepare) (YTPrepared, error) {
	return YTPrepared{SolvedURL: req.ServerABRURL + "&n=solved", PoToken: []byte("pot")}, nil
}

type streamCall struct {
	source string
	sabr   *media.SABRSource
	vod    bool
}

func TestYouTubeLivePlaysOverSABR(t *testing.T) {
	const hls = "https://manifest.googlevideo.com/api/manifest/hls_variant/id/live.5/file/index.m3u8"
	for _, tc := range []struct {
		name     string
		sabr     bool
		wantHLS  bool
		wantLive bool
	}{
		// The web HLS manifest's segments answer 403 (#live 403): SABR plays it.
		{name: "live with SABR", sabr: true, wantLive: true},
		{name: "live with HLS alone", sabr: false, wantHLS: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := fakeWatch()
			ws.IsLive, ws.Detail.IsLive, ws.HLSManifestURL = true, true, hls
			if !tc.sabr {
				ws.ServerABRURL, ws.UstreamerConfig = "", nil
			}
			c := startYTCoreWith(t, ws)
			c.env.setOffload(signingCompanion{})
			a, err := c.modeLocked(ModeYouTube)
			if err != nil {
				t.Fatal(err)
			}
			m := a.(*ytMode)
			var mu sync.Mutex
			var calls []streamCall
			m.stream = func(_ *PlayScope, _ context.Context, source string, opts media.StreamOptions, vod bool) (string, error) {
				mu.Lock()
				calls = append(calls, streamCall{source, opts.SABR, vod})
				mu.Unlock()
				return "http://127.0.0.1/stream.m3u8", nil
			}

			if status, env := postPlay(t, c, ws.VideoID); status != http.StatusOK {
				t.Fatalf("play: HTTP %d %+v", status, env)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(calls) != 1 {
				t.Fatalf("streams opened: %+v", calls)
			}
			got := calls[0]
			if tc.wantHLS && (got.source != hls || got.sabr != nil) {
				t.Fatalf("HLS-only broadcast streamed %+v", got)
			}
			if tc.wantLive && (got.source != "" || got.sabr == nil || !got.sabr.Live || got.vod || got.sabr.StreamingURL != ws.ServerABRURL+"&n=solved") {
				t.Fatalf("broadcast with SABR streamed %+v (SABR %+v), want SABR live, signed", got, got.sabr)
			}
		})
	}
}

// startYTCoreWith starts a core whose YouTube plays ws.
func startYTCoreWith(t *testing.T, ws *yt.WatchSession) *Core {
	t.Helper()
	swap(t, &newYTService, func(yt.Config) yt.Service { return &fakeYT{ws: ws} })
	return startCore(t, Config{})
}
