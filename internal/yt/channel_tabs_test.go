package yt

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// channelPage is a channel's browse response as @BBCNews had it on
// 2026-12-19: its tabs (titles in the UI's language, paths fixed), the one
// asked for selected, holding items and a continuation.
func channelPage(tabs []string, selected string, items ...string) string {
	var ts []string
	for _, t := range tabs {
		content := ""
		if t == selected {
			content = `,"selected":true,"content":{"richGridRenderer":{"contents":[` + strings.Join(items, ",") +
				`,{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"next-` + t + `"}}}}]}}`
		}
		ts = append(ts, `{"tabRenderer":{"title":"`+t+`","endpoint":{"commandMetadata":{"webCommandMetadata":{"url":"/@BBCNews/`+t+`"}},"browseEndpoint":{"browseId":"UC16niRr50-MSBwiO3YDb3RA"}}`+content+`}}`)
	}
	ts = append(ts, `{"expandableTabRenderer":{"title":"搜索","endpoint":{"commandMetadata":{"webCommandMetadata":{"url":"/@BBCNews/search"}}}}}`)
	return `{"metadata":{"channelMetadataRenderer":{"title":"BBC News","vanityChannelUrl":"http://www.youtube.com/@BBCNews"}},` +
		`"contents":{"twoColumnBrowseResultsRenderer":{"tabs":[` + strings.Join(ts, ",") + `]}}}`
}

func lockup(contentType, contentID, title, watch string) string {
	return `{"richItemRenderer":{"content":{"lockupViewModel":{"contentType":"LOCKUP_CONTENT_TYPE_` + contentType + `","contentId":"` + contentID + `",` +
		`"rendererContext":{"commandContext":{"onTap":{"innertubeCommand":{"watchEndpoint":` + watch + `}}}},` +
		`"metadata":{"lockupMetadataViewModel":{"title":{"content":"` + title + `"}}}}}}}`
}

func shortsLockup(id, title string) string {
	return `{"richItemRenderer":{"content":{"shortsLockupViewModel":{"onTap":{"innertubeCommand":{"reelWatchEndpoint":{"videoId":"` + id + `"}}},"overlayMetadata":{"primaryText":{"content":"` + title + `"}}}}}}`
}

var bbcTabs = []string{"featured", "videos", "shorts", "streams", "shows", "podcasts", "playlists", "posts"}

func TestChannelTabsParseAndSwitch(t *testing.T) {
	byParams := map[string]ChannelTab{}
	for tab, p := range channelTabParams {
		byParams[p] = tab
	}
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ BrowseID, Params, Continuation string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		tab := byParams[body.Params]
		mu.Lock()
		asked = append(asked, fmt.Sprint(tab, "|", body.Continuation))
		mu.Unlock()
		switch {
		case body.Continuation == "next-shorts":
			fmt.Fprint(w, `{"onResponseReceivedActions":[{"appendContinuationItemsAction":{"continuationItems":[`+shortsLockup("jk1cEBOje-A", "Short two")+`]}}]}`)
		case tab == ChannelVideos:
			fmt.Fprint(w, channelPage(bbcTabs, "videos", lockup("VIDEO", "ZBSjuW46_Ic", "Full report", `{"videoId":"ZBSjuW46_Ic"}`)))
		case tab == ChannelShorts:
			fmt.Fprint(w, channelPage(bbcTabs, "shorts", shortsLockup("vwc5AzpnyfA", "Short one")))
		case tab == ChannelLive:
			fmt.Fprint(w, channelPage(bbcTabs, "streams", lockup("VIDEO", "gmZyQy5P3Jk", "The Security Brief LIVE", `{"videoId":"gmZyQy5P3Jk"}`)))
		case tab == ChannelPodcasts:
			fmt.Fprint(w, channelPage(bbcTabs, "podcasts", lockup("PODCAST", "PLS3XGZxi7cBVxavyXYaH8jyXjmS4FKCSf", "Global News Podcast",
				`{"videoId":"pc8byvEq2Cs","playlistId":"PLS3XGZxi7cBVxavyXYaH8jyXjmS4FKCSf"}`)))
		case tab == ChannelHome:
			fmt.Fprint(w, channelPage(bbcTabs, "featured", lockup("VIDEO", "1pkS3G0qHA0", "Top story", `{"videoId":"1pkS3G0qHA0"}`)))
		default:
			t.Errorf("unexpected request %+v", body)
		}
	}))
	defer srv.Close()
	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL})
	ctx := t.Context()

	info, err := c.Channel(ctx, "UC16niRr50-MSBwiO3YDb3RA", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []ChannelTab{ChannelHome, ChannelVideos, ChannelShorts, ChannelLive, ChannelPodcasts, ChannelPlaylists}
	if !slices.Equal(info.Tabs, want) || info.Tab != ChannelVideos || info.Name != "BBC News" || info.Handle != "@BBCNews" {
		t.Fatalf("channel = tabs %q, tab %q, name %q, handle %q; want tabs %q", info.Tabs, info.Tab, info.Name, info.Handle, want)
	}
	if len(info.Videos) != 1 || info.Videos[0].Title != "Full report" || info.Continuation != "next-videos" {
		t.Fatalf("videos tab = %+v, continuation %q", info.Videos, info.Continuation)
	}

	shorts, err := c.ChannelTab(ctx, "UC16niRr50-MSBwiO3YDb3RA", ChannelShorts, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(shorts.Videos) != 1 || !shorts.Videos[0].IsShort || shorts.Tab != ChannelShorts || shorts.Continuation != "next-shorts" {
		t.Fatalf("shorts tab = %+v, tab %q, continuation %q", shorts.Videos, shorts.Tab, shorts.Continuation)
	}
	more, err := c.ChannelTab(ctx, "UC16niRr50-MSBwiO3YDb3RA", ChannelShorts, shorts.Continuation)
	if err != nil {
		t.Fatal(err)
	}
	if len(more.Videos) != 1 || more.Videos[0].Title != "Short two" || !more.Videos[0].IsShort {
		t.Fatalf("shorts page 2 = %+v", more.Videos)
	}

	live, _ := c.ChannelTab(ctx, "UC16niRr50-MSBwiO3YDb3RA", ChannelLive, "")
	if len(live.Videos) != 1 || live.Videos[0].ID != "gmZyQy5P3Jk" {
		t.Fatalf("streams tab = %+v", live.Videos)
	}
	pods, _ := c.ChannelTab(ctx, "UC16niRr50-MSBwiO3YDb3RA", ChannelPodcasts, "")
	if len(pods.Videos) != 1 || pods.Videos[0].PlaylistID != "PLS3XGZxi7cBVxavyXYaH8jyXjmS4FKCSf" || pods.Videos[0].ID != "pc8byvEq2Cs" {
		t.Fatalf("a podcast is not its episodes' playlist: %+v", pods.Videos)
	}
	home, _ := c.ChannelTab(ctx, "UC16niRr50-MSBwiO3YDb3RA", ChannelHome, "")
	if len(home.Videos) != 1 || home.Continuation != "" {
		t.Fatalf("home tab = %+v, continuation %q; want one page", home.Videos, home.Continuation)
	}
}

// YouTube answers a tab a channel lacks with its home tab: Shorts asked of
// such a channel is empty, while 视频 falls back to the home, as an
// artist's topic channel has no uploads of its own.
func TestChannelTabMissingFromChannel(t *testing.T) {
	tabs := []string{"featured", "playlists"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, channelPage(tabs, "featured", lockup("VIDEO", "1pkS3G0qHA0", "Top song", `{"videoId":"1pkS3G0qHA0"}`)))
	}))
	defer srv.Close()
	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL})
	shorts, err := c.ChannelTab(t.Context(), "UCtopic", ChannelShorts, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(shorts.Videos) != 0 || shorts.Continuation != "" || !slices.Equal(shorts.Tabs, []ChannelTab{ChannelHome, ChannelPlaylists}) {
		t.Fatalf("missing Shorts tab = %+v, continuation %q, tabs %q", shorts.Videos, shorts.Continuation, shorts.Tabs)
	}
	videos, err := c.Channel(t.Context(), "UCtopic", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(videos.Videos) != 1 || videos.Tab != ChannelHome || videos.Continuation != "" {
		t.Fatalf("视频 of a channel without uploads = %+v, tab %q, continuation %q", videos.Videos, videos.Tab, videos.Continuation)
	}
}
