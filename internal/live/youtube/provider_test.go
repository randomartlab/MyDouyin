package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"douyin/internal/live"
	"douyin/internal/yt"
)

const (
	channel = "UC1234567890123456789012"
	other   = "UC9876543210987654321098"
	hls     = "https://manifest.googlevideo.com/live/playlist.m3u8?token=abc"
)

// Exercise the real Watch parser and media headers without contacting YouTube.
func TestWatchLiveInputAndPlayback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/watch" || r.URL.Query().Get("v") != "live0000002" {
			t.Errorf("unexpected request %s", r.URL)
		}
		fmt.Fprintf(w, `<script>var ytInitialPlayerResponse = {
 "playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"live0000002","title":"Second show","author":"Music","channelId":%q,"isLive":true},
 "streamingData":{"hlsManifestUrl":%q}};</script>`, channel, hls)
	}))
	defer srv.Close()
	p := New(yt.New(yt.Config{BaseURL: srv.URL, HTTPClient: srv.Client()}))
	ctx := t.Context()
	parsed, err := p.ResolveInput(ctx, live.ParsedInput{RoomID: "live0000002"})
	if err != nil || !parsed.OK || parsed.RoomID != channel || parsed.VideoID != "live0000002" || parsed.URL != "https://www.youtube.com/watch?v=live0000002" || parsed.SuggestedName != "Music" {
		t.Fatalf("resolved input: %+v %v", parsed, err)
	}
	plan, err := p.ResolveStream(ctx, live.StreamRequest{RoomID: parsed.RoomID, VideoID: parsed.VideoID})
	if err != nil || plan.State != live.StateLive || plan.RoomID != channel || plan.RealRoomID != parsed.VideoID || plan.HlsURL != hls || plan.Headers["User-Agent"] != yt.DefaultUA || plan.Anchor != "Music" || plan.Title != "Second show" {
		t.Fatalf("playback: %+v %v", plan, err)
	}
	if _, err := p.ResolveStream(ctx, live.StreamRequest{RoomID: other, VideoID: parsed.VideoID}); !errors.Is(err, errOwner) {
		t.Fatalf("cross-channel playback: %v", err)
	}
	if err := New(&testService{}).ConnectDanmaku(ctx, channel, nil); !errors.Is(err, live.ErrChatUnavailable) {
		t.Fatalf("chat: %v", err)
	}
}

type testService struct {
	yt.Service
	items   []yt.Video
	calls   []string
	err     error
	session bool
}

func (s *testService) HasSession() bool { return s.session }

func (s *testService) Channel(context.Context, string, string) (yt.ChannelInfo, error) {
	return yt.ChannelInfo{ID: channel, Name: "Music", Avatar: "avatar", Videos: s.items}, s.err
}

func (s *testService) Search(context.Context, string, string) (yt.FeedPage, error) {
	return yt.FeedPage{Items: s.items}, s.err
}

func (s *testService) MediaHeaders() map[string]string { return nil }

func (s *testService) Watch(_ context.Context, id string) (*yt.WatchSession, error) {
	s.calls = append(s.calls, id)
	ws := &yt.WatchSession{VideoID: id, IsLive: true, HLSManifestURL: hls,
		Detail: yt.VideoDetail{Video: yt.Video{ChannelID: channel, Title: "Stage " + id, Author: "Music"}}}
	switch id {
	case "past0000001":
		ws.IsLive = false
	case "login000001":
		ws.NeedSignIn = true
	case "block000001":
		ws.PlayabilityErr = "unavailable https://private.test/signed"
	case "noHLS000001":
		ws.HLSManifestURL = ""
	case "sabr0000001", "vp900000001", "mute0000001":
		ws.HLSManifestURL = ""
		ws.ServerABRURL = "https://rr1.googlevideo.com/videoplayback?token=private"
		ws.UstreamerConfig = []byte{1, 2, 3}
		ws.Formats = []yt.Format{{Itag: 136, IsVideo: true, Codecs: "avc1", Height: 720}, {Itag: 140, IsAudio: true, Codecs: "mp4a"}}
		if id == "vp900000001" {
			ws.Formats[0].Codecs = "vp9"
		}
		if id == "mute0000001" {
			ws.Formats = ws.Formats[:1]
		}
	case "badURL00001":
		ws.HLSManifestURL = "https://manifest.googlevideo.com.evil.test/"
	case "other000001":
		ws.Detail.ChannelID = other
	case "off00000001":
		ws.PlayabilityErr = "LIVE_STREAM_OFFLINE"
	case "offOther001":
		ws.PlayabilityErr = "LIVE_STREAM_OFFLINE"
		ws.Detail.ChannelID = other
	case "partial0001":
		ws.Detail = yt.VideoDetail{}
		ws.IsLive = false
	}
	return ws, s.err
}

func TestFollowOfflineAndSelectBroadcast(t *testing.T) {
	s := &testService{}
	p := New(s)
	ctx := t.Context()
	parsed, err := p.ResolveInput(ctx, live.ParsedInput{RoomID: "@music"})
	if err != nil || parsed.RoomID != channel || parsed.VideoID != "" || parsed.SuggestedName != "Music" || parsed.URL != live.CanonicalURL(live.PlatformYouTube, channel) {
		t.Fatalf("follow offline: %+v %v", parsed, err)
	}
	st, err := p.CheckStatus(ctx, channel)
	if err != nil || st.State != live.StateOffline || st.Anchor != "Music" || st.Avatar != "avatar" {
		t.Fatalf("offline: %+v %v", st, err)
	}
	s.items = []yt.Video{
		{ID: "past0000001", ChannelID: channel},
		{ID: "other000001", ChannelID: other, IsLive: true},
		{ID: "noHLS000001", ChannelID: channel, IsLive: true},
		{ID: "live0000002", ChannelID: channel, IsLive: true},
	}
	st, err = p.CheckStatus(ctx, channel)
	if err != nil || st.State != live.StateLive || st.RealRoomID != "noHLS000001" || len(s.calls) != 0 {
		t.Fatalf("poll: %+v %v, calls %v", st, err, s.calls)
	}
	plan, err := p.ResolveStream(ctx, live.StreamRequest{RoomID: channel})
	if err != nil || plan.RealRoomID != "live0000002" || plan.HlsURL != hls || !slices.Equal(s.calls, []string{"noHLS000001", "live0000002"}) {
		t.Fatalf("automatic selection: %+v %v, calls %v", plan, err, s.calls)
	}
	s.calls = nil
	plan, err = p.ResolveStream(ctx, live.StreamRequest{RoomID: channel, VideoID: "noHLS000001"})
	if !errors.Is(err, live.ErrExternalPlayback) || plan.RealRoomID != "noHLS000001" || plan.State != live.StateLive || plan.Anchor != "Music" || plan.HlsURL != "" || !slices.Equal(s.calls, []string{"noHLS000001"}) {
		t.Fatalf("pinned video: %+v %v, calls %v", plan, err, s.calls)
	}
}

func TestLivePlaybackRestrictionsAndCancellation(t *testing.T) {
	s := &testService{}
	p := New(s)
	for _, tc := range []struct {
		id    string
		state live.LiveState
		err   error
	}{
		{"login000001", live.StateUnknown, errLogin},
		{"block000001", live.StateUnknown, errRestricted},
		{"badURL00001", live.StateLive, live.ErrExternalPlayback},
		{"past0000001", live.StateOffline, nil},
	} {
		plan, err := p.ResolveStream(t.Context(), live.StreamRequest{RoomID: tc.id})
		if !errors.Is(err, tc.err) || plan.State != tc.state || plan.HlsURL != "" || err != nil && (!errors.Is(err, live.ErrExternalPlayback) || plan.RealRoomID != tc.id) {
			t.Errorf("%s: %+v %v", tc.id, plan, err)
		}
	}
	if parsed, err := p.ResolveInput(t.Context(), live.ParsedInput{OK: true, RoomID: "past0000001"}); parsed.OK || !errors.Is(err, errNotLive) {
		t.Errorf("accepted VOD: %+v %v", parsed, err)
	}
	s.err = errors.New("https://secret.test/token")
	if st, err := p.CheckStatus(t.Context(), channel); err != errData || st.State != live.StateUnknown {
		t.Errorf("failed poll: %+v %v", st, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.calls = nil
	if _, err := p.ResolveStream(ctx, live.StreamRequest{RoomID: "live0000001"}); !errors.Is(err, context.Canceled) || len(s.calls) != 0 {
		t.Errorf("cancellation: %v, calls %v", err, s.calls)
	}
}

func TestAuthorizedAccountPlaybackVerificationIsNotReportedAsLoggedOut(t *testing.T) {
	s := &testService{session: true}
	p := New(s)
	for _, apiErr := range []error{nil, yt.ErrNeedLogin} {
		s.err = apiErr
		_, err := p.ResolveInput(t.Context(), live.ParsedInput{RoomID: "login000001"})
		if !errors.Is(err, errAuthorized) || !errors.Is(err, live.ErrExternalPlayback) || strings.Contains(err.Error(), "请登录") {
			t.Fatalf("authorized account was reported as logged out: %v", err)
		}
	}
	s.session = false
	_, err := p.ResolveInput(t.Context(), live.ParsedInput{RoomID: "login000001"})
	if !errors.Is(err, errLogin) {
		t.Fatalf("unsigned account classification: %v", err)
	}
}

func TestLiveSkipIncompatibleAdaptiveBroadcast(t *testing.T) {
	for _, id := range []string{"vp900000001", "mute0000001"} {
		p := New(&testService{items: []yt.Video{{ID: id, IsLive: true}, {ID: "live0000002", IsLive: true}}})
		plan, err := p.ResolveStream(t.Context(), live.StreamRequest{RoomID: channel})
		if err != nil || plan.RealRoomID != "live0000002" || plan.HlsURL == "" {
			t.Fatalf("did not skip %s: %s %v", id, plan.RealRoomID, err)
		}
		if _, err := p.ResolveStream(t.Context(), live.StreamRequest{RoomID: channel, VideoID: id}); !errors.Is(err, live.ErrExternalPlayback) {
			t.Fatalf("pinned %s: %v", id, err)
		}
	}
}

func TestAdaptiveLiveSourceIsAvailableOnlyToDesktopPlayback(t *testing.T) {
	p := New(&testService{})
	plan, err := p.ResolveStream(t.Context(), live.StreamRequest{RoomID: channel, VideoID: "sabr0000001"})
	ws, ok := plan.DesktopSource.(*yt.WatchSession)
	if err != nil || !ok || ws.VideoID != "sabr0000001" || plan.HlsURL != "" || plan.State != live.StateLive {
		t.Fatalf("adaptive playback was rejected: %v", err)
	}
	raw, err := json.Marshal(plan)
	if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "Ustreamer") {
		t.Fatal("desktop playback metadata exported to remote API")
	}
}

func TestLiveSearchKeepsMultipleShowsPerChannel(t *testing.T) {
	s := &testService{items: []yt.Video{
		{ID: "past0000001", ChannelID: channel}, {ID: "live0000001", ChannelID: channel, IsLive: true},
		{ID: "live0000001", ChannelID: channel, IsLive: true}, {ID: "live0000002", ChannelID: channel, IsLive: true},
		{ID: "live0000003", ChannelID: other, IsLive: true},
	}}
	rooms, err := New(s).Search(t.Context(), "music", 2)
	if err != nil || len(rooms) != 2 || rooms[0].RoomID != channel || rooms[1].RoomID != channel || rooms[0].VideoID != "live0000001" || rooms[1].VideoID != "live0000002" {
		t.Fatalf("search: %+v %v", rooms, err)
	}
}

func TestPinnedBroadcastOwnershipAndPartialPlayer(t *testing.T) {
	for _, tc := range []struct {
		id    string
		state live.LiveState
		err   error
	}{
		{"other000001", live.StateUnknown, errOwner},
		{"offOther001", live.StateUnknown, errOwner},
		{"off00000001", live.StateOffline, nil},
		{"partial0001", live.StateUnknown, errData},
	} {
		t.Run(tc.id, func(t *testing.T) {
			s := &testService{items: []yt.Video{{ID: "live0000002", IsLive: true}}}
			plan, err := New(s).ResolveStream(t.Context(), live.StreamRequest{RoomID: channel, VideoID: tc.id})
			if !errors.Is(err, tc.err) || plan.State != tc.state || !slices.Equal(s.calls, []string{tc.id}) || plan.HlsURL != "" {
				t.Fatalf("state=%s error=%v calls=%v", plan.State, err, s.calls)
			}
		})
	}
}

func TestLiveManifestOrigins(t *testing.T) {
	for _, tc := range []struct {
		url   string
		valid bool
	}{
		{hls, true},
		{"https://manifest.youtube.com/live/index.m3u8", true},
		{"http://manifest.googlevideo.com/live/index.m3u8", false},
		{"https://user:pass@manifest.googlevideo.com/live/index.m3u8", false},
		{"https://manifest.googlevideo.com:444/live/index.m3u8", false},
		{"https://manifest.googlevideo.com.evil.test/live/index.m3u8", false},
		{"https://evilgooglevideo.com/live/index.m3u8", false},
		{"/live/index.m3u8", false},
	} {
		if got := validManifest(tc.url); got != tc.valid {
			t.Errorf("validManifest(%q)=%t want=%t", tc.url, got, tc.valid)
		}
	}
}

// This test deliberately uses no profile or cookies. Neither transport errors
// nor signed manifest/segment URLs may be printed in its failure output.
func TestLiveSmoke(t *testing.T) {
	if os.Getenv("MYDOUYIN_LIVE_SMOKE") != "1" {
		t.Skip("set MYDOUYIN_LIVE_SMOKE=1 and MYDOUYIN_LIVE_PROXY to test anonymous YouTube playback")
	}
	proxy := os.Getenv("MYDOUYIN_LIVE_PROXY")
	if proxy == "" {
		t.Fatal("MYDOUYIN_LIVE_PROXY is required")
	}
	for _, handle := range []string{"@LofiGirl", "@ChillhopMusic"} {
		t.Run(handle, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			client := yt.New(yt.Config{ProfileDir: "", ProxyURL: proxy})
			ch, err := client.LiveChannel(ctx, handle)
			if err != nil {
				t.Fatal("anonymous channel request failed")
			}
			if !live.IsYouTubeChannelID(ch.ID) || ch.Name == "" || ch.Avatar == "" || len(ch.Videos) == 0 {
				t.Fatalf("channel metadata incomplete: name=%q validID=%t avatar=%t liveCards=%d", ch.Name, live.IsYouTubeChannelID(ch.ID), ch.Avatar != "", len(ch.Videos))
			}
			t.Logf("channel=%s liveCards=%d firstVideo=%s", ch.Name, len(ch.Videos), ch.Videos[0].ID)
			provider := New(client)
			st, err := provider.CheckStatus(ctx, ch.ID)
			if err != nil || st.State != live.StateLive {
				t.Fatalf("anonymous channel status: state=%s error=%t", st.State, err != nil)
			}
			plan, err := provider.ResolveStream(ctx, live.StreamRequest{RoomID: ch.ID, VideoID: ch.Videos[0].ID})
			if err != nil || plan.State != live.StateLive || !validManifest(plan.HlsURL) {
				_, watchErr := client.LiveWatch(ctx, ch.Videos[0].ID)
				if watchErr != nil {
					t.Logf("watch diagnostics: HTTP429=%t HTTP403=%t missingPlayer=%t", strings.Contains(watchErr.Error(), "HTTP 429"), strings.Contains(watchErr.Error(), "HTTP 403"), strings.Contains(watchErr.Error(), "未能在页面中找到视频播放数据"))
				}
				t.Fatalf("anonymous playback: state=%s error=%t login=%t restricted=%t external=%t manifest=%t", plan.State, err != nil, errors.Is(err, errLogin), errors.Is(err, errRestricted), errors.Is(err, live.ErrExternalPlayback), validManifest(plan.HlsURL))
			}
			body := smokeFetch(t, ctx, client.MediaClient(), plan.Headers, plan.HlsURL, false)
			playlistURL := plan.HlsURL
			if strings.Contains(body, "#EXT-X-STREAM-INF:") {
				playlistURL = smokeURI(t, playlistURL, body)[0]
				body = smokeFetch(t, ctx, client.MediaClient(), plan.Headers, playlistURL, false)
			}
			if !strings.HasPrefix(body, "#EXTM3U") || !strings.Contains(body, "#EXTINF:") {
				t.Fatal("HLS media playlist missing segments")
			}
			segments := smokeURI(t, playlistURL, body)
			for i, segment := range segments[:min(2, len(segments))] {
				smokeFetch(t, ctx, client.MediaClient(), plan.Headers, segment, true)
				t.Logf("HLS segment %d: HTTP 200/206, nonempty", i+1)
			}
		})
	}
}

func smokeURI(t *testing.T, base, body string) []string {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal("invalid HLS base URI")
	}
	var result []string
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		v, err := url.Parse(line)
		if err != nil {
			t.Fatal("invalid HLS child URI")
		}
		result = append(result, u.ResolveReference(v).String())
	}
	if len(result) == 0 {
		t.Fatal("HLS playlist has no child URI")
	}
	return result
}

func smokeFetch(t *testing.T, ctx context.Context, client *http.Client, headers map[string]string, target string, segment bool) string {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		t.Fatal("invalid media request")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if segment {
		req.Header.Set("Range", "bytes=0-65535")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("media transport failed (segment=%t)", segment)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("media HTTP status=%d (segment=%t)", resp.StatusCode, segment)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil || len(body) == 0 {
		t.Fatalf("empty or unreadable media (segment=%t)", segment)
	}
	return string(body)
}
