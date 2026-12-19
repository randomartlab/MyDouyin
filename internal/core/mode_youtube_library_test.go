package core

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"douyin/internal/yt"
)

// LibraryFeed is each list as its own browse page: two videos a page.
func (f *fakeYTPlaylists) LibraryFeed(_ context.Context, browseID, cont string) (yt.FeedPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	list, ok := map[string]string{yt.BrowseHistory: "", yt.BrowseLiked: "LL"}[browseID]
	if !ok {
		list = browseID[len("VL"):]
	}
	ids := f.held[list]
	start := 0
	if cont != "" {
		start = 2
	}
	end := min(len(ids), start+2)
	p := yt.FeedPage{}
	for _, id := range ids[min(start, end):end] {
		p.Items = append(p.Items, yt.Video{ID: id, Title: list + ":" + id})
	}
	if end < len(ids) {
		p.Continuation = "page2"
	}
	return p, nil
}

func TestYouTubeLibraryListsOwnPlaylists(t *testing.T) {
	c, fake := startYTPlaylistsCore(t)
	fake.held["PLtrade"] = []string{"aaaaaaaaaaa", "bbbbbbbbbbb", "ccccccccccc"}

	var lib FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/youtube/feed?channel=library", nil, &lib); code != http.StatusOK {
		t.Fatalf("library: HTTP %d", code)
	}
	var titles []string
	for _, sh := range lib.Shelves {
		titles = append(titles, sh.Title)
	}
	if want := []string{"观看记录", "稍后观看", "赞过的视频", "交易"}; !slices.Equal(titles, want) {
		t.Fatalf("shelves = %q, want %q", titles, want)
	}
	pl := lib.Shelves[3]
	if len(pl.Items) != 2 || pl.Items[0].ID != "aaaaaaaaaaa" || !pl.HasMore || pl.Cursor == "" {
		t.Fatalf("playlist shelf = %+v", pl)
	}

	var more FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/youtube/feed?channel=library&cursor="+url.QueryEscape(pl.Cursor), nil, &more); code != http.StatusOK {
		t.Fatalf("more: HTTP %d", code)
	}
	if len(more.Items) != 1 || more.Items[0].ID != "ccccccccccc" || more.HasMore {
		t.Fatalf("playlist page 2 = %+v", more)
	}
}
