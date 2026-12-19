package hg

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #841: a favorite kept before favorited_at existed is not dated by its last
// activity. Watched lately, it still comes after one followed since, and it
// stays undated when the file is written again.
func TestLegacyFavoriteIsNotDatedByActivity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	watched := time.Now().Add(-time.Minute)
	legacy := `{"entries":[{"series_id":"legacy","title":"老收藏","favorited":true,"updated_at":"` + watched.Format(time.RFC3339Nano) + `"}]}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return watched.Add(-time.Hour) } // followed before that watch
	if _, err := s.ToggleFavorite(Series{ID: "new", Title: "新收藏"}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // as read, and as written back and read again
		favs := s.Favorites()
		if len(favs) != 2 || favs[0].SeriesID != "new" || favs[1].SeriesID != "legacy" || !favs[1].FavoritedAt.IsZero() {
			t.Fatalf("favorites = %+v, want the dated one first and the legacy one undated", favs)
		}
		if err := s.Flush(); err != nil {
			t.Fatal(err)
		}
		if s, err = NewHistoryStore(path); err != nil {
			t.Fatal(err)
		}
	}
}

// #841: a shelf entry's collect time is its collect_time; modify_time,
// which changes as the series is watched, dates nothing.
func TestCloudFavoriteCollectTime(t *testing.T) {
	s, f := signedIn(t)
	f.handle("/reading/bookapi/bookshelf/video/info/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"video_shelf_info": []any{
			map[string]any{"series_id": "7300000000000000501", "series_title": "甲", "series_cover_url": "https://p.example/a.jpg", "collect_time": 1764000100, "modify_time": 1764009999},
			map[string]any{"series_id": "7300000000000000502", "series_title": "乙", "series_cover_url": "https://p.example/b.jpg", "modify_time": 1764009999},
		}}})
	})
	favs, err := s.CloudFavorites(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(favs) != 2 || !favs[0].CollectedAt.Equal(time.Unix(1764000100, 0)) || !favs[1].CollectedAt.IsZero() {
		t.Fatalf("favs = %+v, want collect_time only", favs)
	}
}
