package core

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"douyin/internal/yt"
)

// fakeYTSearch searches as *yt.Client does, keeping each filter it was given.
type fakeYTSearch struct {
	*fakeYT
	got []yt.SearchFilter
}

func (f *fakeYTSearch) SearchFiltered(_ context.Context, q string, sf yt.SearchFilter, cont string) (yt.FeedPage, error) {
	f.got = append(f.got, sf)
	return yt.FeedPage{Items: []yt.Video{{ID: "aaaaaaaaaaa", Title: q, IsShort: sf.Type == "shorts"}}}, nil
}

func TestYouTubeSearchTakesFilters(t *testing.T) {
	fake := &fakeYTSearch{fakeYT: &fakeYT{ws: fakeWatch()}}
	swap(t, &newYTService, func(yt.Config) yt.Service { return fake })
	c := startCore(t, Config{})

	var out struct {
		Sections []SearchSection `json:"sections"`
	}
	filter := url.Values{"upload": {"week"}, "sort": {"views"}, "type": {"shorts"}}.Encode()
	if code := call(t, c, "GET", "/api/v1/search?mode=youtube&q=lofi&filter="+url.QueryEscape(filter), nil, &out); code != http.StatusOK {
		t.Fatalf("search: HTTP %d", code)
	}
	if want := (yt.SearchFilter{Upload: "week", Sort: "views", Type: "shorts"}); len(fake.got) != 1 || fake.got[0] != want {
		t.Fatalf("filters searched = %+v, want %+v", fake.got, want)
	}
	sec := out.Sections[0]
	if len(sec.Items) != 1 || !sec.Items[0].IsVertical {
		t.Fatalf("section = %+v", sec)
	}
	keys := map[string]int{}
	for _, g := range sec.Filters {
		keys[g.Key] = len(g.Options)
	}
	if keys["upload"] != 4 || keys["sort"] != 3 || keys["type"] != 4 {
		t.Fatalf("filters offered = %+v", sec.Filters)
	}
}
