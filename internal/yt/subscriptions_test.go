package yt

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSubscriptionsGroupedUpdates(t *testing.T) {
	c, tr := newSessionTestClient(t)
	tr.login(t, c, "A")
	browse := func(cursor, response string) FeedPage {
		t.Helper()
		var page FeedPage
		var err error
		done := make(chan struct{})
		go func() {
			page, err = c.Subscriptions(t.Context(), cursor)
			close(done)
		}()
		req := tr.next(t, "/youtubei/v1/browse")
		var body struct{ BrowseID, Continuation string }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Continuation != cursor || (cursor == "") != (body.BrowseID == BrowseSubs) {
			t.Fatalf("wrong subscriptions request: %+v", body)
		}
		req.respond(http.StatusOK, response)
		<-done
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	page := browse("", `{
		"contents":{"richGridRenderer":{"contents":[
			{"richItemRenderer":{"content":{"lockupViewModel":{"contentType":"LOCKUP_CONTENT_TYPE_VIDEO","contentId":"M7lc1UVf-VE","metadata":{"lockupMetadataViewModel":{"title":{"content":"First"}}}}}}},
			{"richSectionRenderer":{"content":{"richShelfRenderer":{"contents":[
				{"richItemRenderer":{"content":{"lockupViewModel":{
					"contentType":"LOCKUP_CONTENT_TYPE_SHORTS",
					"rendererContext":{"commandContext":{"onTap":{"innertubeCommand":{"reelWatchEndpoint":{"videoId":"abcdefghijk"}}}}},
					"metadata":{"lockupMetadataViewModel":{"title":{"content":"New Short"}}}
				}}}},
				{"shortsLockupViewModel":{"onTap":{"innertubeCommand":{"reelWatchEndpoint":{"videoId":"LXb3EKWsInQ"}}},"overlayMetadata":{"primaryText":{"content":"Shelf Short"}}}},
				{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"shelf"}}}}
			]}}}},
			{"itemSectionRenderer":{"contents":[
				{"reelShelfRenderer":{"items":[{"reelItemRenderer":{"videoId":"dQw4w9WgXcQ","headline":{"simpleText":"Reel"}}}]}},
				{"shelfRenderer":{"content":{"gridRenderer":{"items":[
					{"gridVideoRenderer":{"videoId":"abcdefghijk","title":"Duplicate"}},
					{"gridVideoRenderer":{"videoId":"rFZHOHl-L8A","title":"Last"}},
					{"tileRenderer":{"contentType":"TILE_CONTENT_TYPE_VIDEO","onSelectCommand":{"watchEndpoint":{"videoId":"b1234567890","playlistId":"UU1"}},"metadata":{"tileMetadataRenderer":{"title":"Upload"}}}}
				]}}}}
			]}},
			{"lockupViewModel":{"contentType":"LOCKUP_CONTENT_TYPE_PLAYLIST","contentId":"PL123456789","metadata":{"lockupMetadataViewModel":{"title":"List"}}}},
			{"playlistRenderer":{"title":"Playable list","navigationEndpoint":{"watchEndpoint":{"videoId":"M7lc1UVf-VE","playlistId":"PL1"}}}},
			{"lockupViewModel":{"contentType":"LOCKUP_CONTENT_TYPE_CHANNEL","contentId":"UC123456789","metadata":{"lockupMetadataViewModel":{"title":"Channel"}}}},
			{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"updates"}}}}
		]}},
		"frameworkUpdates":{"entityBatchUpdate":{"mutations":[{"payload":{"videoRenderer":{"videoId":"aaaaaaaaaaa","title":"Off feed"}}}]}}
	}`)
	var titles []string
	for _, v := range page.Items {
		titles = append(titles, v.Title)
	}
	if !slices.Equal(titles, []string{"First", "New Short", "Shelf Short", "Reel", "Last", "Upload"}) || page.Continuation != "updates" || !page.HasMore {
		t.Fatalf("subscriptions = %v, continuation = %q", titles, page.Continuation)
	}
	for i, id := range []string{"abcdefghijk", "LXb3EKWsInQ", "dQw4w9WgXcQ"} {
		if v := page.Items[i+1]; v.ID != id || !v.IsShort {
			t.Errorf("short %d = %+v", i, v)
		}
	}
	page = browse(page.Continuation, `{"continuationContents":{"sectionListContinuation":{"contents":[
		{"shelfRenderer":{"content":{"horizontalListRenderer":{"items":[
			{"tileRenderer":{"contentType":"TILE_CONTENT_TYPE_SHORTS","onSelectCommand":{"reelWatchEndpoint":{"videoId":"mnopqrstuvw"}},"metadata":{"tileMetadataRenderer":{"title":"TV Short"}}}}
		]}}}}
	]}}}`)
	if len(page.Items) != 1 || page.Items[0].ID != "mnopqrstuvw" || !page.Items[0].IsShort || page.HasMore {
		t.Fatalf("TV subscriptions = %+v", page)
	}
}

// The TV subscriptions page as YouTube serves it (December 2026): a headed
// 最相关 shelf of older uploads, the newest-first rows of three, then Shorts.
// A tile without a content type whose watch endpoint names its queue is a
// video like any other.
func TestSubscriptionsNewestFirst(t *testing.T) {
	tile := func(contentType, id, list, title string) string {
		ct := ""
		if contentType != "" {
			ct = `"contentType":"TILE_CONTENT_TYPE_` + contentType + `",`
		}
		cmd := `{"watchEndpoint":{"videoId":"` + id + `"` + list + `}}`
		if contentType == "SHORTS" {
			cmd = `{"reelWatchEndpoint":{"videoId":"` + id + `"}}`
		}
		return `{"tileRenderer":{` + ct + `"onSelectCommand":` + cmd + `,"metadata":{"tileMetadataRenderer":{"title":{"simpleText":"` + title + `"}}}}}`
	}
	row := func(tiles ...string) string {
		return `{"shelfRenderer":{"tvhtml5Metadata":{"retainShelfIndex":true},"content":{"horizontalListRenderer":{"visibleItemCount":3,"collapsedItemCount":3,"items":[` + strings.Join(tiles, ",") + `]}}}}`
	}
	header := func(title string) string {
		return `"headerRenderer":{"shelfHeaderRenderer":{"avatarLockup":{"avatarLockupRenderer":{"title":{"runs":[{"text":"` + title + `"}]}}}}}`
	}
	page := `{"contents":{"tvBrowseRenderer":{"content":{"tvSecondaryNavRenderer":{"sections":[{"tvSecondaryNavSectionRenderer":{"tabs":[
		{"tabRenderer":{"title":"全部","content":{"tvSurfaceContentRenderer":{"content":{"sectionListRenderer":{"contents":[
			{"shelfRenderer":{` + header("最相关") + `,"content":{"horizontalListRenderer":{"items":[` +
		tile("VIDEO", "oldoldold01", "", "8 days old") + `,` + tile("VIDEO", "midmidmid02", "", "2 days old") + `]}}}},
			` + row(tile("VIDEO", "newnewnew01", "", "16 minutes old"), tile("", "queuequeue1", `,"playlistId":"UUchannel"`, "4 hours old"), tile("VIDEO", "hourhour003", `,"playlistId":"RDqueue"`, "10 hours old")) + `,
			` + row(tile("VIDEO", "midmidmid02", "", "2 days old")) + `,
			{"shelfRenderer":{` + header("Shorts") + `,"tvhtml5ShelfRendererType":"TVHTML5_SHELF_RENDERER_TYPE_SHORTS","content":{"horizontalListRenderer":{"items":[` +
		tile("SHORTS", "shortshort1", "", "Short") + `]}}}}
		],"continuations":[{"nextContinuationData":{"continuation":"older"}}]}}}}}},
		{"tabRenderer":{"title":"A channel","content":{"tvSurfaceContentRenderer":{"continuation":{"reloadContinuationData":{"continuation":"channel"}}}}}}
	]}}]}}}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, page)
	}))
	defer srv.Close()
	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL})
	c.session.OAuth = &oauthToken{AccessToken: "test", ExpiresAt: time.Now().Add(time.Hour)}
	p, err := c.Subscriptions(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range p.Items {
		got = append(got, v.Title)
	}
	want := []string{"16 minutes old", "4 hours old", "10 hours old", "2 days old", "Short"}
	if !slices.Equal(got, want) || p.Continuation != "older" {
		t.Fatalf("subscriptions = %q, continuation %q; want %q", got, p.Continuation, want)
	}
	if v := p.Items[1]; v.ID != "queuequeue1" || v.PlaylistID != "" || v.IsMix {
		t.Fatalf("queued video = %+v", v)
	}
}

func TestSubscriptionsListTheirChannels(t *testing.T) {
	// As the TV subscriptions page had them on 2026-12-18: 全部, then a tab
	// a channel, its ID in the browse params' protobuf.
	page := `{"contents":{"tvBrowseRenderer":{"content":{"tvSecondaryNavRenderer":{"sections":[{"tvSecondaryNavSectionRenderer":{"tabs":[
		{"tabRenderer":{"title":"全部","endpoint":{"browseEndpoint":{"browseId":"FEsubscriptions"}}}},
		{"tabRenderer":{"title":"KyleX","endpoint":{"browseEndpoint":{"browseId":"FEsubscriptions","params":"igMaChhVQ05zMGFWNWk3VFJ3UXpPeVVzZVNfd3c%3D"}},
			"thumbnail":{"thumbnails":[{"url":"//yt3.googleusercontent.com/kyle=s88","width":88}]}}}
	]}}]}}}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, page)
	}))
	defer srv.Close()
	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL})
	c.session.OAuth = &oauthToken{AccessToken: "test", ExpiresAt: time.Now().Add(time.Hour)}
	p, err := c.Subscriptions(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []SubChannel{{ID: "UCNs0aV5i7TRwQzOyUseS_ww", Name: "KyleX", Avatar: "https://yt3.googleusercontent.com/kyle=s88"}}
	if !slices.Equal(p.Channels, want) {
		t.Fatalf("channels = %+v, want %+v", p.Channels, want)
	}
}
