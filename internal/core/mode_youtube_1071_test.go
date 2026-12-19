package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"douyin/internal/media"
	"douyin/internal/yt"
)

// The answers one proxy exit gave on 2026-12-19 for dQw4w9WgXcQ (#1071).
const (
	ytPlayerReload = `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"需要重新加载页面。"}}`
	ytWatchBot     = `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"请登录，以便我们确认你不是聊天机器人"}}`
	ytWatchOK      = `{"playabilityStatus":{"status":"OK"},
		"videoDetails":{"videoId":"dQw4w9WgXcQ","title":"Never Gonna Give You Up","lengthSeconds":"213"},
		"streamingData":{"serverAbrStreamingUrl":"https://rr1.googlevideo.com/videoplayback?n=ORIG",
			"adaptiveFormats":[
				{"itag":137,"mimeType":"video/mp4; codecs=\"avc1.640028\"","width":1920,"height":1080,"fps":25,"bitrate":4000000},
				{"itag":140,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":130000}]},
		"playerConfig":{"mediaCommonConfig":{"mediaUstreamerRequestConfig":{"videoPlaybackUstreamerConfig":"AQID"}}}}`
)

// startYTCoreAgainst starts a core whose YouTube client is the real one,
// talking to a fake YouTube that answers /player and /watch as given, with
// the signature timestamp known so Watch asks /player first, as a TV does
// once its player script is loaded.
func startYTCoreAgainst(t *testing.T, player, watch string) (*ytMode, *atomic.Int32) {
	t.Helper()
	var watchHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/youtubei/v1/player":
			_, _ = w.Write([]byte(player))
		case "/watch":
			watchHits.Add(1)
			_, _ = w.Write([]byte(`<script>var ytInitialPlayerResponse = ` + watch + `;</script>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var cfg yt.Config
	swap(t, &newYTService, func(c yt.Config) yt.Service {
		cfg = c
		c.HTTPClient, c.BaseURL, c.SponsorBlockURL = srv.Client(), srv.URL, srv.URL
		return yt.New(c)
	})
	c := startCore(t, Config{})
	a, err := c.mode(ModeYouTube)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebCookies != nil {
		t.Fatal("the core now has web sign-in cookies: this test no longer covers a TV")
	}
	m := a.(*ytMode)
	m.svc.SetSigning(srv.URL+"/s/player/abc/player_es6.vflset/en_US/base.js", 20437)
	m.stream = func(*PlayScope, context.Context, string, media.StreamOptions, bool) (string, error) {
		return "http://127.0.0.1/yt/stream.m3u8", nil
	}
	c.env.setOffload(signingCompanion{})
	return m, &watchHits
}

// TestYTPlayFallsBackToWatchPageWhenPlayerIsBotChecked is #1071: the TV
// told the user to change proxy while the anonymous watch page played the
// video on that very exit.
func TestYTPlayFallsBackToWatchPageWhenPlayerIsBotChecked(t *testing.T) {
	m, watchHits := startYTCoreAgainst(t, ytPlayerReload, ytWatchOK)

	s, err := m.Play(t.Context(), nil, PlayRequest{Source: ModeYouTube, ID: "dQw4w9WgXcQ"})
	if err != nil {
		t.Fatalf("Play = %v, want the watch page's stream", err)
	}
	if s.StreamURL == "" || s.Title != "Never Gonna Give You Up" {
		t.Fatalf("Play = stream %q title %q", s.StreamURL, s.Title)
	}
	if n := watchHits.Load(); n != 1 {
		t.Fatalf("watch page asked %d times, want once", n)
	}
}

// TestYTPlayBotCheckedEverywhereAsksForVerification: with the watch page
// refusing too, the TV still says to change proxy.
func TestYTPlayBotCheckedEverywhereAsksForVerification(t *testing.T) {
	m, _ := startYTCoreAgainst(t, ytPlayerReload, ytWatchBot)

	_, err := m.Play(t.Context(), nil, PlayRequest{Source: ModeYouTube, ID: "dQw4w9WgXcQ"})
	var ce *Error
	if !errors.As(err, &ce) || ce.Code != "youtube_verification" || ce.Action != ActionProxy || !strings.Contains(ce.Message, "代理节点") {
		t.Fatalf("Play = %v, want youtube_verification", err)
	}
}
