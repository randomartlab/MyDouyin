package yt

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

const liveTestCards = `[
 {"videoRenderer":{"videoId":"past0000001","title":{"simpleText":"Replay"},"lengthText":{"simpleText":"1:10:00"}}},
 {"videoRenderer":{"videoId":"soon0000001","title":{"simpleText":"Scheduled"},"thumbnailOverlays":[{"thumbnailOverlayTimeStatusRenderer":{"style":"UPCOMING"}}]}},
 {"videoRenderer":{"videoId":"live0000001","title":{"simpleText":"Stage A"},"ownerText":{"runs":[{"text":"Music","navigationEndpoint":{"browseEndpoint":{"browseId":"UC1234567890123456789012"}}}]},"badges":[{"metadataBadgeRenderer":{"style":"BADGE_STYLE_TYPE_LIVE_NOW"}}]}},
 {"lockupViewModel":{"contentId":"live0000002","contentType":"LOCKUP_CONTENT_TYPE_VIDEO","metadata":{"lockupMetadataViewModel":{"title":{"content":"Stage B"}}},"contentImage":{"thumbnailViewModel":{"overlays":[{"thumbnailBadgeViewModel":{"badgeStyle":"THUMBNAIL_OVERLAY_BADGE_STYLE_LIVE"}}]}}}},
 {"videoRenderer":{"videoId":"live0000001","title":{"simpleText":"duplicate"},"badges":[{"metadataBadgeRenderer":{"label":"LIVE"}}]}}
]`

func TestLiveChannelStreamsTab(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != DefaultUA || r.Method != http.MethodGet {
			t.Errorf("unexpected request: %s %v", r.Method, r.Header)
		}
		path := "/@频道/streams"
		switch r.URL.Path {
		case path:
		case "/channel/UC1234567890123456789012/streams":
			path = "/@频道/featured"
		case "/@broken/streams":
			io.WriteString(w, "<html>sign in</html>")
			return
		case "/@error/streams":
			http.Error(w, "unavailable", 503)
			return
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		fmt.Fprintf(w, `<script>var ytInitialData = {
 "metadata":{"channelMetadataRenderer":{"externalId":"UC1234567890123456789012","title":"Music","avatar":{"thumbnails":[{"url":"//avatar.test/image"}]}}},
 "contents":{"twoColumnBrowseResultsRenderer":{"tabs":[
    {"tabRenderer":{"content":{"videoRenderer":{"videoId":"other000001","title":{"simpleText":"Other"},"badges":[{"metadataBadgeRenderer":{"label":"LIVE"}}]}}}},
    {"tabRenderer":{"selected":true,"endpoint":{"commandMetadata":{"webCommandMetadata":{"url":%q}}},"content":{"richGridRenderer":{"contents":%s}}}}
 ]}}};</script>`, path, liveTestCards)
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	ch, err := c.LiveChannel(t.Context(), "@频道")
	if err != nil || ch.ID != "UC1234567890123456789012" || ch.Name != "Music" || ch.Avatar != "https://avatar.test/image" || len(ch.Videos) != 2 || ch.Videos[0].ID != "live0000001" || ch.Videos[1].ID != "live0000002" {
		t.Fatalf("live channel: %+v, %v", ch, err)
	}
	offline, err := c.LiveChannel(t.Context(), ch.ID)
	if err != nil || offline.ID != ch.ID || len(offline.Videos) != 0 {
		t.Fatalf("unrelated home recommendations: %+v, %v", offline, err)
	}
	for _, handle := range []string{"@broken", "@error"} {
		if _, err := c.LiveChannel(t.Context(), handle); err == nil {
			t.Errorf("treated %s as offline", handle)
		}
	}
}

func TestSearchLiveUsesLiveFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != "POST" || r.URL.Path != "/youtubei/v1/search" || body["query"] != "music" || body["params"] != "EgJAAQ==" || getPath(body, "context", "client", "clientName") != "WEB" {
			t.Errorf("search: %s %s %+v, %v", r.Method, r.URL.Path, body, err)
		}
		io.WriteString(w, `{"contents":{"itemSectionRenderer":{"contents":`+liveTestCards+`}}}`)
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	items, err := c.SearchLive(t.Context(), " music ")
	if err != nil || len(items) != 2 || items[0].ChannelID != "UC1234567890123456789012" || items[1].Title != "Stage B" {
		t.Fatalf("search: %+v, %v", items, err)
	}
}

func TestLiveCardsRejectScheduledAndHistoricalBadges(t *testing.T) {
	var root any
	if err := json.Unmarshal([]byte(`[
 {"videoRenderer":{"videoId":"soon0000001","title":{"simpleText":"Scheduled"},"upcomingEventData":{"startTime":"2000000000"},"badges":[{"metadataBadgeRenderer":{"style":"BADGE_STYLE_TYPE_LIVE_NOW"}}]}},
 {"videoRenderer":{"videoId":"past0000001","title":{"simpleText":"Was live"},"badges":[{"metadataBadgeRenderer":{"style":"BADGE_STYLE_TYPE_LIVE_STREAM_OFFLINE"}}]}},
 {"lockupViewModel":{"contentId":"soon0000002","contentType":"LOCKUP_CONTENT_TYPE_VIDEO","metadata":{"lockupMetadataViewModel":{"title":{"content":"Scheduled"}}},"contentImage":{"thumbnailViewModel":{"overlays":[{"thumbnailBadgeViewModel":{"badgeStyle":"THUMBNAIL_OVERLAY_BADGE_STYLE_LIVE_UPCOMING","text":"LIVE"}}]}}}},
 {"videoRenderer":{"videoId":"live0000001","title":{"simpleText":"Live"},"lengthText":{"simpleText":"0:00"},"thumbnailOverlays":[{"thumbnailOverlayTimeStatusRenderer":{"style":"LIVE"}}]}},
 {"videoRenderer":{"videoId":"live0000001","title":{"simpleText":"Duplicate"},"badges":[{"metadataBadgeRenderer":{"style":"BADGE_STYLE_TYPE_LIVE_NOW"}}]}}
]`), &root); err != nil {
		t.Fatal(err)
	}
	items := liveCards(root)
	if len(items) != 1 || items[0].ID != "live0000001" {
		t.Fatalf("must retain only the ongoing broadcast: %+v", items)
	}
}

func TestLiveChannelIncompleteContentIsNotOffline(t *testing.T) {
	for _, content := range []string{`{}`, `{"richGridRenderer":{}}`, `{"newGridRenderer":{"items":[]}}`, `{"richGridRenderer":{"contents":[{"unrecognizedVideoViewModel":{"videoId":"live0000001"}}]}}`} {
		t.Run(content, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `<script>var ytInitialData = {"metadata":{"channelMetadataRenderer":{"externalId":"UC1234567890123456789012","title":"Music"}},"contents":{"twoColumnBrowseResultsRenderer":{"tabs":[{"tabRenderer":{"selected":true,"endpoint":{"commandMetadata":{"webCommandMetadata":{"url":"/@music/streams"}}},"content":%s}}]}}};</script>`, content)
			}))
			defer srv.Close()
			if _, err := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()}).LiveChannel(t.Context(), "@music"); err == nil {
				t.Fatal("incomplete or unsupported content was reported as offline")
			}
		})
	}
}

func TestLiveChannelKnownOfflineAndWrongSelectedTab(t *testing.T) {
	for _, tc := range []struct {
		name, tabs string
		wantErr    bool
	}{
		{"empty grid", `{"tabRenderer":{"selected":true,"content":{"richGridRenderer":{"contents":[]}}}}`, false},
		{"empty message", `{"tabRenderer":{"selected":true,"content":{"sectionListRenderer":{"contents":[{"messageRenderer":{"text":{"simpleText":"No streams"}}}]}}}}`, false},
		{"streams not selected", `{"tabRenderer":{"endpoint":{"commandMetadata":{"webCommandMetadata":{"url":"/@music/streams"}}}}},{"tabRenderer":{"selected":true,"endpoint":{"commandMetadata":{"webCommandMetadata":{"url":"/@music/featured"}}},"content":{"richGridRenderer":{"contents":[]}}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `<script>var ytInitialData = {"metadata":{"channelMetadataRenderer":{"externalId":"UC1234567890123456789012","title":"Music"}},"contents":{"twoColumnBrowseResultsRenderer":{"tabs":[%s]}}};</script>`, tc.tabs)
			}))
			defer srv.Close()
			ch, err := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()}).LiveChannel(t.Context(), "@music")
			if (err != nil) != tc.wantErr || len(ch.Videos) != 0 {
				t.Fatalf("channel=%+v error=%v wantErr=%t", ch, err, tc.wantErr)
			}
		})
	}
}

func TestLiveWatchCurrentStateAndPlayability(t *testing.T) {
	for _, tc := range []struct {
		name, player, status string
		live, wantErr        bool
	}{
		{"on air microformat", `"playabilityStatus":{"status":"OK"},"videoDetails":{"title":"Live","channelId":"UC1234567890123456789012","isLiveContent":true},"microformat":{"playerMicroformatRenderer":{"liveBroadcastDetails":{"isLiveNow":true}}}`, "", true, false},
		{"replay", `"playabilityStatus":{"status":"OK"},"videoDetails":{"title":"Replay","channelId":"UC1234567890123456789012","isLive":true,"isLiveContent":true},"microformat":{"playerMicroformatRenderer":{"liveBroadcastDetails":{"isLiveNow":false}}}`, "", false, false},
		{"upcoming", `"playabilityStatus":{"status":"OK"},"videoDetails":{"title":"Scheduled","channelId":"UC1234567890123456789012","isLive":true,"isUpcoming":true}`, "", false, false},
		{"localized offline", `"playabilityStatus":{"status":"LIVE_STREAM_OFFLINE","reason":"直播即将开始"},"videoDetails":{"channelId":"UC1234567890123456789012","isLive":true}`, "LIVE_STREAM_OFFLINE", false, false},
		{"login", `"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"请先登录"}`, "LOGIN_REQUIRED", false, false},
		{"missing status", `"videoDetails":{"title":"Partial","channelId":"UC1234567890123456789012"}`, "", false, true},
		{"missing details", `"playabilityStatus":{"status":"OK"}`, "", false, true},
		{"wrong video", `"playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"other000001","title":"Other","channelId":"UC1234567890123456789012"}`, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, `<script>var ytInitialPlayerResponse = {`+tc.player+`};</script>`)
			}))
			defer srv.Close()
			sess, err := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()}).LiveWatch(t.Context(), "live0000001")
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v wantErr=%t", err, tc.wantErr)
			}
			if err == nil && (sess.IsLive != tc.live || sess.Detail.IsLive != tc.live || sess.PlayabilityErr != tc.status || sess.NeedSignIn != (tc.status == "LOGIN_REQUIRED")) {
				t.Fatalf("live=%t detailLive=%t status=%q login=%t", sess.IsLive, sess.Detail.IsLive, sess.PlayabilityErr, sess.NeedSignIn)
			}
		})
	}
}

func TestLiveWatchRecoversFromIncompleteOrRateLimitedPage(t *testing.T) {
	for _, status := range []string{"OK", "LOGIN_REQUIRED"} {
		t.Run(status, func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.URL.Path == "/watch" {
					http.Error(w, "rate limited", http.StatusTooManyRequests)
					return
				}
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || r.URL.Path != "/youtubei/v1/player" || r.Method != http.MethodPost || body["videoId"] != "live0000001" {
					t.Errorf("unexpected player fallback request")
				}
				fmt.Fprintf(w, `{"playabilityStatus":{"status":%q},"videoDetails":{"title":"Live","channelId":"UC1234567890123456789012","isLive":true},"streamingData":{"hlsManifestUrl":"https://manifest.googlevideo.com/live/index.m3u8"}}`, status)
			}))
			defer srv.Close()
			sess, err := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()}).LiveWatch(t.Context(), "live0000001")
			if err != nil || requests != 2 || sess.NeedSignIn != (status == "LOGIN_REQUIRED") || sess.IsLive != (status == "OK") {
				t.Fatalf("fallback: session=%+v error=%v requests=%d", sess, err, requests)
			}
		})
	}
}
