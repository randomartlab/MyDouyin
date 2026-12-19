package yt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type liveAuthTransport func(*http.Request) (*http.Response, error)

func (fn liveAuthTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func liveAuthResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

const liveLoginPage = `<script>var ytInitialPlayerResponse = {"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm"}};</script>`
const liveAccountPlayerJSON = `{"playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"live0000001","title":"Live","channelId":"UC1234567890123456789012","isLive":true},"streamingData":{"hlsManifestUrl":"https://manifest.googlevideo.com/live/index.m3u8"}}`

func liveOAuthClient(tr liveAuthTransport) *Client {
	c := New(Config{HTTPClient: &http.Client{Transport: tr}})
	c.session.OAuth = &oauthToken{AccessToken: "fake-live-access", RefreshToken: "fake-live-refresh", ExpiresAt: time.Now().Add(time.Hour)}
	return c
}

func TestLiveWatchDeviceOAuthUsesTVPlayerAfterPageLoginRequired(t *testing.T) {
	for _, tc := range []struct {
		name, player                  string
		login, live, wantHLS, wantErr bool
	}{
		{"account playback", liveAccountPlayerJSON, false, true, true, false},
		{"still needs website verification", `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Confirm you are not a bot"}}`, true, false, false, false},
		{"no manifest", strings.ReplaceAll(liveAccountPlayerJSON, `,"streamingData":{"hlsManifestUrl":"https://manifest.googlevideo.com/live/index.m3u8"}`, ""), false, true, false, false},
		{"missing metadata", `{"playabilityStatus":{"status":"OK"}}`, false, false, false, true},
		{"wrong video", strings.ReplaceAll(liveAccountPlayerJSON, "live0000001", "other000001"), false, false, false, true},
		{"replay", strings.TrimSuffix(liveAccountPlayerJSON, "}") + `,"microformat":{"playerMicroformatRenderer":{"liveBroadcastDetails":{"isLiveNow":false}}}}`, false, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pages, api := 0, 0
			c := liveOAuthClient(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" || r.URL.Host != "www.youtube.com" {
					t.Fatal("OAuth request left official API origin")
				}
				switch r.URL.Path {
				case "/watch":
					pages++
					if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != consentCookie {
						t.Fatal("device OAuth leaked into watch page")
					}
					return liveAuthResponse(200, liveLoginPage), nil
				case "/youtubei/v1/player":
					api++
					var payload map[string]any
					if json.NewDecoder(r.Body).Decode(&payload) != nil || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fake-live-access" || payload["videoId"] != "live0000001" || getPath(payload, "context", "client", "clientName") != "TVHTML5" {
						t.Fatal("device OAuth did not use existing TV client")
					}
					// InnerTube requires anonymous consent, never browser account cookies.
					if cookie := r.Header.Get("Cookie"); cookie != consentCookie {
						t.Fatalf("device OAuth player Cookie = %q, want only anonymous consent", cookie)
					}
					return liveAuthResponse(200, tc.player), nil
				default:
					t.Fatal("unexpected request, including a media/CDN lookup")
					return nil, nil
				}
			})
			sess, err := c.LiveWatch(t.Context(), "live0000001")
			if (err != nil) != tc.wantErr || pages != 1 || api != 1 {
				t.Fatalf("err=%v pages=%d api=%d", err, pages, api)
			}
			if err == nil && (sess.NeedSignIn != tc.login || sess.IsLive != tc.live || (sess.HLSManifestURL != "") != tc.wantHLS) {
				t.Fatalf("incorrect live result: %+v", sess)
			}
			for _, v := range c.MediaHeaders() {
				if strings.Contains(v, "fake-live") {
					t.Fatal("account token leaked into media headers")
				}
			}
		})
	}
}

func TestLiveWatchOAuthAlsoRecoversAnIncompletePage(t *testing.T) {
	c := liveOAuthClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/watch" {
			return liveAuthResponse(200, "<html>incomplete shell</html>"), nil
		}
		if r.URL.Path != "/youtubei/v1/player" || r.Header.Get("Authorization") != "Bearer fake-live-access" {
			t.Fatal("incomplete page fell back to anonymous WEB despite OAuth")
		}
		return liveAuthResponse(200, liveAccountPlayerJSON), nil
	})
	sess, err := c.LiveWatch(t.Context(), "live0000001")
	if err != nil || sess.NeedSignIn || sess.HLSManifestURL == "" {
		t.Fatalf("OAuth fallback = %+v, %v", sess, err)
	}
}

func TestLiveWatchOAuthRecoversBotCheckUnplayable(t *testing.T) {
	for _, reason := range []string{"Sign in to confirm you are not a bot", "The page needs to be reloaded.", "请登录，以便我们确认你不是机器人", "请重新加载页面"} {
		t.Run(reason, func(t *testing.T) {
			pages, players := 0, 0
			body, err := json.Marshal(map[string]any{"playabilityStatus": map[string]any{"status": "UNPLAYABLE", "reason": reason}})
			if err != nil {
				t.Fatal(err)
			}
			c := liveOAuthClient(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/watch":
					pages++
					wantCookie := consentCookie
					if pages > 1 {
						wantCookie = "SID=fake-web-session"
					}
					if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != wantCookie {
						t.Fatal("watch page did not keep browser and device authorization separate")
					}
					return liveAuthResponse(200, `<script>var ytInitialPlayerResponse = `+string(body)+`;</script>`), nil
				case "/youtubei/v1/player":
					players++
					if r.Header.Get("Authorization") != "Bearer fake-live-access" || r.Header.Get("Cookie") != consentCookie {
						t.Fatal("TV player did not reuse only device OAuth and anonymous consent")
					}
					return liveAuthResponse(200, liveAccountPlayerJSON), nil
				default:
					t.Fatalf("unexpected request: %s", r.URL.Path)
					return nil, nil
				}
			})
			c.cfg.WebCookies = func() string { return "SID=fake-web-session" }
			sess, err := c.LiveWatch(t.Context(), "live0000001")
			if err != nil || sess == nil || sess.NeedSignIn || !sess.IsLive || !sess.LiveTV || sess.HLSManifestURL == "" || pages != 2 || players != 1 {
				t.Fatalf("bot check did not recover with device OAuth: session=%+v error=%v pages=%d players=%d", sess, err, pages, players)
			}
		})
	}
}

func TestLiveWatchTVAdaptivePlaybackUsesCurrentTimestampAndPageTitle(t *testing.T) {
	c := liveOAuthClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/watch" {
			return liveAuthResponse(200, liveLoginPage+`<script>ytcfg.set({"INNERTUBE_CLIENT_VERSION":"2.20261201","STS":20400});var ytInitialData = {"contents":{"videoPrimaryInfoRenderer":{"title":{"simpleText":"Live rally"}}}};</script>`), nil
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || getPath(body, "playbackContext", "contentPlaybackContext", "signatureTimestamp") != float64(20400) {
			t.Fatal("TV playback request omitted current watch-page timestamp")
		}
		return liveAuthResponse(200, `{"playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"live0000001","channelId":"UC1234567890123456789012","isLive":true},"streamingData":{"serverAbrStreamingUrl":"https://rr1.googlevideo.com/videoplayback?n=test","adaptiveFormats":[{"itag":136,"mimeType":"video/mp4; codecs=\"avc1.4d401f\"","height":720,"width":1280},{"itag":140,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\""}]},"playerConfig":{"mediaCommonConfig":{"mediaUstreamerRequestConfig":{"videoPlaybackUstreamerConfig":"AQID"}}}}`), nil
	})
	sess, err := c.LiveWatch(t.Context(), "live0000001")
	if err != nil || !sess.IsLive || !sess.LiveTV || sess.Detail.Title != "Live rally" || sess.ServerABRURL == "" || len(sess.Formats) != 2 || len(sess.UstreamerConfig) != 3 || sess.ClientVersion != defaultTVClientVersion {
		t.Fatalf("TV adaptive playback metadata incomplete: err=%v", err)
	}
}

func TestLiveWatchWebCookieRetryRemainsSeparateFromDeviceOAuth(t *testing.T) {
	pages := 0
	c := liveOAuthClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/watch" || r.Header.Get("Authorization") != "" {
			t.Fatal("successful web sign-in should not use device player or Bearer")
		}
		pages++
		if pages == 1 {
			if r.Header.Get("Cookie") != consentCookie {
				t.Fatal("first watch fetch should remain anonymous")
			}
			return liveAuthResponse(200, liveLoginPage), nil
		}
		if r.Header.Get("Cookie") != "SID=fake-web-session" {
			t.Fatal("web retry did not use only browser cookies")
		}
		return liveAuthResponse(200, `<script>var ytInitialPlayerResponse = `+liveAccountPlayerJSON+`;</script>`), nil
	})
	c.cfg.WebCookies = func() string { return "SID=fake-web-session" }
	sess, err := c.LiveWatch(t.Context(), "live0000001")
	if err != nil || sess.NeedSignIn || pages != 2 {
		t.Fatalf("web retry = %+v, %v pages=%d", sess, err, pages)
	}
}

func TestLiveSessionRequestsDoNotFollowRedirects(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		calls := 0
		c := liveOAuthClient(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Path == "/redirected" {
				t.Fatal("session request followed redirect")
			}
			res := liveAuthResponse(status, "")
			res.Header.Set("Location", "/redirected")
			return res, nil
		})
		if _, err := c.ensureAccessToken(t.Context(), true); err == nil {
			t.Fatal("accepted redirected refresh")
		}
		if _, err := c.fetchPageAs(t.Context(), "/watch", "test=1"); err == nil {
			t.Fatal("accepted redirected signed-in page")
		}
		if _, err := c.liveChatPoll(t.Context(), liveChatSession{cookie: "test=1"}, "page"); err == nil || calls != 3 {
			t.Fatalf("status %d: calls=%d err=%v", status, calls, err)
		}
	}
}

func TestLiveWatchOAuthPlayerDoesNotFollowRedirect(t *testing.T) {
	pages, api := 0, 0
	c := liveOAuthClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/watch" {
			pages++
			if r.Header.Get("Authorization") != "" || r.URL.Query().Has("redirected") {
				t.Fatal("followed player redirect with account authorization")
			}
			return liveAuthResponse(200, liveLoginPage), nil
		}
		api++
		resp := liveAuthResponse(302, "")
		resp.Header.Set("Location", "https://www.youtube.com/watch?redirected=1")
		return resp, nil
	})
	sess, err := c.LiveWatch(t.Context(), "live0000001")
	if !errors.Is(err, ErrLivePlayerRequest) || sess != nil || api != 1 || pages != 1 {
		t.Fatalf("redirect result = %+v, %v pages=%d api=%d", sess, err, pages, api)
	}
}

func TestLiveWatchAccountNetworkFailureDoesNotReuseAnonymousLoginPrompt(t *testing.T) {
	c := liveOAuthClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/watch" {
			return liveAuthResponse(200, liveLoginPage), nil
		}
		return nil, errors.New("private transport details")
	})
	sess, err := c.LiveWatch(t.Context(), "live0000001")
	if sess != nil || err != ErrLivePlayerRequest || !c.HasSession() {
		t.Fatalf("network failure reused sign-in prompt or lost session: %v", err)
	}
}

func TestLiveWatchOAuthRefreshUsesOnlyExistingTVAuthEndpoints(t *testing.T) {
	players, refreshes := 0, 0
	c := liveOAuthClient(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/watch":
			if r.Header.Get("Authorization") != "" {
				t.Fatal("OAuth leaked to watch")
			}
			return liveAuthResponse(200, liveLoginPage), nil
		case "/o/oauth2/token":
			refreshes++
			if r.Header.Get("Authorization") != "" {
				t.Fatal("refresh sent old access token as authorization")
			}
			var payload map[string]any
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["grant_type"] != "refresh_token" || payload["refresh_token"] != "fake-live-refresh" {
				t.Fatal("incorrect refresh request")
			}
			return liveAuthResponse(200, `{"access_token":"fake-refreshed-access","expires_in":3600}`), nil
		case "/youtubei/v1/player":
			players++
			if players == 1 {
				if r.Header.Get("Authorization") != "Bearer fake-live-access" {
					t.Fatal("first player request used unexpected token")
				}
				return liveAuthResponse(401, `{}`), nil
			}
			if r.Header.Get("Authorization") != "Bearer fake-refreshed-access" {
				t.Fatal("player retry did not use refreshed TV OAuth token")
			}
			return liveAuthResponse(200, liveAccountPlayerJSON), nil
		default:
			t.Fatal("unexpected authorized destination")
			return nil, nil
		}
	})
	sess, err := c.LiveWatch(t.Context(), "live0000001")
	if err != nil || sess.NeedSignIn || sess.HLSManifestURL == "" || players != 2 || refreshes != 1 || !c.HasSession() {
		t.Fatalf("refresh playback=%+v err=%v players=%d refreshes=%d", sess, err, players, refreshes)
	}
}

func TestLiveWatchOAuthLateResponseAfterLogoutIsRejected(t *testing.T) {
	c, tr := newSessionTestClient(t)
	c.session.OAuth = &oauthToken{AccessToken: "fake-live-access", ExpiresAt: time.Now().Add(time.Hour)}
	done := make(chan error, 1)
	go func() { _, err := c.LiveWatch(t.Context(), "live0000001"); done <- err }()
	tr.next(t, "/watch").respond(200, liveLoginPage)
	player := tr.next(t, "/youtubei/v1/player")
	if err := c.Logout(); err != nil {
		t.Fatal(err)
	}
	player.respond(200, liveAccountPlayerJSON)
	if err := <-done; !errors.Is(err, ErrNeedLogin) || c.HasSession() {
		t.Fatalf("late account response was accepted: %v", err)
	}
}

func TestLiveWatchOAuthCancellationIsPreserved(t *testing.T) {
	c, tr := newSessionTestClient(t)
	c.session.OAuth = &oauthToken{AccessToken: "fake-live-access", ExpiresAt: time.Now().Add(time.Hour)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := c.LiveWatch(ctx, "live0000001"); done <- err }()
	tr.next(t, "/watch").respond(200, liveLoginPage)
	tr.next(t, "/youtubei/v1/player")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || !c.HasSession() {
		t.Fatalf("cancellation lost or cleared session: %v", err)
	}
}
