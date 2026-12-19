package yt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"douyin/internal/media"
)

func TestWatchLoudnessFromAudioConfig(t *testing.T) {
	for _, tc := range []struct {
		name, audioConfig string
		want              media.LoudnessMeta
	}{
		// As a watch page has it: loudnessDb is relative to -14 LUFS, perceptualLoudnessDb absolute.
		{"both", `{"loudnessDb":0.98999977,"perceptualLoudnessDb":-13.01,"loudnessTargetLkfs":-14}`, media.LoudnessMeta{Valid: true, LUFS: -14 + 0.98999977}},
		{"louder than the target", `{"loudnessDb":3.5}`, media.LoudnessMeta{Valid: true, LUFS: -10.5}},
		{"quieter than the target", `{"loudnessDb":-4}`, media.LoudnessMeta{Valid: true, LUFS: -18}},
		{"perceptualLoudnessDb only", `{"perceptualLoudnessDb":-13.01}`, media.LoudnessMeta{Valid: true, LUFS: -13.01}},
		{"absent", `{"enablePerFormatLoudness":true}`, media.LoudnessMeta{}},
		{"no audioConfig", `null`, media.LoudnessMeta{}},
	} {
		var player map[string]any
		if err := json.Unmarshal([]byte(`{"playabilityStatus":{"status":"OK"},"playerConfig":{"audioConfig":`+tc.audioConfig+`}}`), &player); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		sess := &WatchSession{VideoID: "dQw4w9WgXcQ"}
		populateWatchFromPlayer(sess, player)
		if sess.Loudness != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, sess.Loudness, tc.want)
		}
	}
}

func TestWatchBotCheckUnplayableWantsSignIn(t *testing.T) {
	// YouTube 在被标记 IP 上即使登录态有效也返回 UNPLAYABLE/"The page needs to
	// be reloaded."（2026-12-14 用 TV OAuth token 实测）。它必须和
	// LOGIN_REQUIRED 一样触发登录验证入口和 cookies 重试，否则用户只看到错误
	// 提示而没有任何验证窗口。
	const signedIn = "SAPISID=abc; LOGIN_INFO=xyz"
	const bot = `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"The page needs to be reloaded."}}`
	const ok = `{"playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"M7lc1UVf-VE","title":"Demo"},"streamingData":{"serverAbrStreamingUrl":"https://rr1.googlevideo.com/videoplayback"}}`

	t.Run("populate marks it sign-in", func(t *testing.T) {
		var player map[string]any
		if err := json.Unmarshal([]byte(bot), &player); err != nil {
			t.Fatal(err)
		}
		sess := &WatchSession{VideoID: "M7lc1UVf-VE"}
		populateWatchFromPlayer(sess, player)
		if !sess.NeedSignIn {
			t.Fatalf("UNPLAYABLE bot check: NeedSignIn=false, want true")
		}
		// 真正的地区限制/版权 UNPLAYABLE 不能误判成 bot 校验
		for _, notBot := range []string{
			`{"playabilityStatus":{"status":"UNPLAYABLE","reason":"This video is not available in your country."}}`,
			`{"playabilityStatus":{"status":"UNPLAYABLE","reason":"This video is private."}}`,
			`{"playabilityStatus":{"status":"ERROR","reason":"Video unavailable"}}`,
		} {
			var p2 map[string]any
			if err := json.Unmarshal([]byte(notBot), &p2); err != nil {
				t.Fatal(err)
			}
			s2 := &WatchSession{VideoID: "x"}
			populateWatchFromPlayer(s2, p2)
			if s2.NeedSignIn {
				t.Fatalf("non-bot %s: NeedSignIn=true, want false", notBot[:60])
			}
		}
	})

	t.Run("watch page retries with cookies", func(t *testing.T) {
		var anonymousHits, signedHits int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			player := bot
			if r.Header.Get("Cookie") == signedIn {
				signedHits++
				player = ok
			} else {
				anonymousHits++
			}
			_, _ = w.Write([]byte(`<script>var ytInitialPlayerResponse = ` + player + `;</script>`))
		}))
		defer srv.Close()

		c := New(Config{HTTPClient: srv.Client(), BaseURL: srv.URL, WebCookies: func() string { return signedIn }})
		ws, err := c.Watch(context.Background(), "M7lc1UVf-VE")
		if err != nil {
			t.Fatal(err)
		}
		if ws.NeedSignIn || ws.ServerABRURL == "" {
			t.Fatalf("with cookies: NeedSignIn=%v sabr=%q err=%q", ws.NeedSignIn, ws.ServerABRURL, ws.PlayabilityErr)
		}
		if signedHits == 0 {
			t.Fatal("watch page was never retried with the web sign-in cookies")
		}
	})

	t.Run("without cookies the verify entry shows", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<script>var ytInitialPlayerResponse = ` + bot + `;</script>`))
		}))
		defer srv.Close()
		c := New(Config{HTTPClient: srv.Client(), BaseURL: srv.URL})
		ws, err := c.Watch(context.Background(), "M7lc1UVf-VE")
		if err != nil {
			t.Fatal(err)
		}
		if !ws.NeedSignIn {
			t.Fatal("no cookies: NeedSignIn=false, the player would show the error with no verify button")
		}
	})
}
