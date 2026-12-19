package core

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"douyin/internal/media"
	"douyin/internal/yt"
)

// fakeYTSubs is a signed-in account's subscriptions: a first page of Shorts
// alone, then one with a video, and a channel of its own uploads.
type fakeYTSubs struct {
	*fakeYTAccounts
}

func (f *fakeYTSubs) Subscriptions(_ context.Context, cont string) (yt.FeedPage, error) {
	if cont == "" {
		return yt.FeedPage{
			Items:        []yt.Video{{ID: "shortshort1", IsShort: true}, {ID: "shortshort2", IsShort: true}},
			Continuation: "older",
			Channels:     []yt.SubChannel{{ID: "UCNs0aV5i7TRwQzOyUseS_ww", Name: "KyleX"}},
		}, nil
	}
	return yt.FeedPage{Items: []yt.Video{{ID: "longlong001"}, {ID: "shortshort3", IsShort: true}}}, nil
}

func (f *fakeYTSubs) Channel(_ context.Context, id, cont string) (yt.ChannelInfo, error) {
	return yt.ChannelInfo{ID: id, Videos: []yt.Video{{ID: "kylexvideo1", ChannelID: id}}, Continuation: "kyle2"}, nil
}

func startYTSubsCore(t *testing.T, ws *yt.WatchSession) *Core {
	t.Helper()
	fake := &fakeYTSubs{&fakeYTAccounts{fakeYT: &fakeYT{ws: ws}, saved: []yt.SavedAccount{
		{ID: "dev-a", Account: yt.Account{Name: "Alice"}, Active: true},
	}}}
	swap(t, &newYTService, func(yt.Config) yt.Service { return fake })
	return startCore(t, Config{})
}

func subsFeed(t *testing.T, c *Core, filter url.Values) FeedPage {
	t.Helper()
	var p FeedPage
	path := "/api/v1/modes/youtube/feed?channel=subs&filter=" + url.QueryEscape(filter.Encode())
	if code := call(t, c, "GET", path, nil, &p); code != http.StatusOK {
		t.Fatalf("subs %v: HTTP %d", filter, code)
	}
	return p
}

func cardIDs(cs []MediaCard) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

func TestYouTubeSubscriptionsHideShortsAndPickAChannel(t *testing.T) {
	c := startYTSubsCore(t, fakeWatch())

	all := subsFeed(t, c, nil)
	if got := cardIDs(all.Items); !slices.Equal(got, []string{"shortshort1", "shortshort2"}) {
		t.Fatalf("subs = %q", got)
	}
	var channels []FilterOption
	for _, g := range all.Filters {
		if g.Key == "channel" {
			channels = g.Options
		}
	}
	if want := []FilterOption{{Value: "", Label: "全部频道"}, {Value: "UCNs0aV5i7TRwQzOyUseS_ww", Label: "KyleX"}}; !slices.Equal(channels, want) {
		t.Fatalf("channel filter = %+v, want %+v", channels, want)
	}

	// A first page of Shorts alone, hidden, goes on to the next.
	long := subsFeed(t, c, url.Values{"shorts": {"hide"}})
	if got := cardIDs(long.Items); !slices.Equal(got, []string{"longlong001"}) || long.HasMore {
		t.Fatalf("subs without Shorts = %q (more %v)", got, long.HasMore)
	}

	one := subsFeed(t, c, url.Values{"channel": {"UCNs0aV5i7TRwQzOyUseS_ww"}})
	if got := cardIDs(one.Items); !slices.Equal(got, []string{"kylexvideo1"}) || one.NextCursor != "kyle2" {
		t.Fatalf("one channel = %q, next %q", got, one.NextCursor)
	}
}

func TestYouTubeSeekPreviewFromStoryboards(t *testing.T) {
	ws := fakeWatch()
	ws.Frames = &media.Frames{
		URLs: []string{"https://i.ytimg.com/sb/dQw4w9WgXcQ/storyboard3_L2/M0.jpg?sigh=x"},
		N:    50, Cols: 10, Rows: 5, W: 160, H: 90, Interval: 2 * time.Second,
	}
	c := startYTSubsCore(t, ws)
	var p SeekPreview
	if code := call(t, c, "GET", "/api/v1/seek-preview?source=youtube&id=dQw4w9WgXcQ", nil, &p); code != http.StatusOK {
		t.Fatalf("seek preview: HTTP %d", code)
	}
	if p.Count != 50 || p.Cols != 10 || p.Rows != 5 || p.Width != 160 || p.IntervalMs != 2000 || len(p.Sheets) != 1 || p.Sheets[0] == ws.Frames.URLs[0] {
		t.Fatalf("seek preview = %+v, want the storyboard's sheets through the image proxy", p)
	}
}
