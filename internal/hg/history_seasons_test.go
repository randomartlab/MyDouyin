package hg

import (
	"path/filepath"
	"testing"
	"time"
)

func TestFavoriteResumesAfterReloadAndCloudSync(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	s, err := NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	first := Series{ID: "one", Title: "长夜", AlbumID: "album"}
	second := Series{ID: "two", Title: "黎明", AlbumID: "album"}
	if _, err := s.ToggleFavorite(first); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordProgress(first, Episode{ID: "last", Index: 30}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordProgress(second, Episode{ID: "five", Index: 5}, 17*time.Second); err != nil {
		t.Fatal(err)
	}
	s, err = NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got := FavoriteResumes(s.Favorites(), s.Recent(), nil)[first.ID]
	if got.SeriesID != second.ID || got.EpisodeIndex != 5 || got.ResumePosition(Episode{ID: "five"}) != 17*time.Second {
		t.Fatalf("resume = %+v", got)
	}
	at := got.UpdatedAt.Add(time.Hour)
	s.MergeCloudHistory([]CloudProgress{{Series: Series{ID: "three", AlbumID: "album"}, EpisodeIndex: 2, Position: time.Second, UpdatedAt: at}})
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	got = FavoriteResumes(s.Favorites(), s.Recent(), nil)[first.ID]
	if got.SeriesID != "three" || got.EpisodeIndex != 2 || !got.UpdatedAt.Equal(at) {
		t.Fatalf("cloud resume = %+v", got)
	}
	if err := s.RemoveHistory("three"); err != nil {
		t.Fatal(err)
	}
	if got := FavoriteResumes(s.Favorites(), s.Recent(), nil)[first.ID]; got.SeriesID != second.ID {
		t.Fatalf("after removal = %+v", got)
	}
	if on, err := s.ToggleFavorite(first); on || err != nil || len(s.Recent()) != 2 {
		t.Fatalf("unfollow = %v, %v", on, err)
	}
}

func TestFavoriteResumesSeasonEvidence(t *testing.T) {
	for _, tc := range []struct{ title, album, want string }{
		{"长夜第2季", "other", "one"},
		{"长夜归来第2季", "", "one"},
		{"长夜2", "", "one"},
		{"长夜", "", "one"},
		{"长夜（第二季）", "", "two"},
		{"黎明", "album", "two"},
	} {
		first := WatchEntry{SeriesID: "one", Title: "长夜", AlbumID: "album", EpisodeIndex: 30, UpdatedAt: time.Unix(10, 0)}
		second := WatchEntry{SeriesID: "two", Title: tc.title, AlbumID: tc.album, EpisodeIndex: 5, UpdatedAt: time.Unix(20, 0)}
		got := FavoriteResumes([]WatchEntry{first}, []WatchEntry{first, second}, nil)[first.SeriesID]
		if got.SeriesID != tc.want {
			t.Errorf("%+v selected %s", tc, got.SeriesID)
		}
	}
	first := WatchEntry{SeriesID: "one", Title: "长夜"}
	second := WatchEntry{SeriesID: "two", Title: "黎明", EpisodeIndex: 5}
	cached := func(id string) []Season {
		if id == "one" {
			return []Season{{SeriesID: "two"}}
		}
		return nil
	}
	if got := FavoriteResumes([]WatchEntry{first}, []WatchEntry{second}, cached)["one"]; got.SeriesID != "two" {
		t.Fatalf("cached seasons = %+v", got)
	}
}
