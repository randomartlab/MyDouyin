package hg

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestHistoryStorePlaybackKeepsFavoriteOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	s, err := NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1700000000, 0)
	s.now = func() time.Time { return at }
	for _, id := range []string{"old", "new"} {
		if _, err := s.ToggleFavorite(Series{ID: id}); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Hour)
	}
	if err := s.RecordProgress(Series{ID: "old"}, Episode{ID: "one", Index: 1}, time.Minute); err != nil {
		t.Fatal(err)
	}
	s, err = NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if favs := s.Favorites(); len(favs) != 2 || favs[0].SeriesID != "new" || favs[1].SeriesID != "old" {
		t.Fatalf("favorites after replay: %+v", favs)
	}
}

// An episode counts as watched once it played through, to its end or
// within EpisodeTail of it; one opened and left midway keeps its resume
// position and stays unwatched, as Bilibili's and Renren's do (#745).
func TestHistoryStoreWatchedEpisodes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	s, err := NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Flush() })
	series := Series{ID: "series", EpisodeCount: 8}
	ep := func(i int) Episode { return Episode{ID: fmt.Sprintf("e%d", i), Index: i, Duration: 90 * time.Second} }
	record := func(e Episode, pos time.Duration) {
		t.Helper()
		if err := s.RecordProgress(series, e, pos); err != nil {
			t.Fatal(err)
		}
	}
	record(ep(1), 40*time.Second) // played on to its end
	s.FinishEpisodeAsync(series.ID, ep(1))
	record(ep(2), 86*time.Second) // left 4 s before the end
	record(ep(3), 84*time.Second) // left 6 s before it
	record(ep(6), 3*time.Second)  // a peek, past the 4th and 5th
	s.MergeCloudHistory([]CloudProgress{{Series: series, EpisodeID: "e7", EpisodeIndex: 7, Position: 20 * time.Second, Duration: 90 * time.Second, UpdatedAt: time.Now().Add(time.Hour)}})
	s.MergeCloudHistory([]CloudProgress{{Series: Series{ID: "phone"}, EpisodeID: "p5", EpisodeIndex: 5, Position: 20 * time.Second, Duration: 90 * time.Second}})
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if s, err = NewHistoryStore(path); err != nil {
		t.Fatal(err)
	}
	watched := func(id string) (out []int) {
		e, _ := s.Get(id)
		for i := 1; i <= 8; i++ {
			if e.HasWatched(fmt.Sprintf("%c%d", id[0], i), i) {
				out = append(out, i)
			}
		}
		return out
	}
	if got := watched(series.ID); !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("watched %v, want [1 2]", got)
	}
	if e, _ := s.Get(series.ID); e.Positions["e6"] != 3*time.Second || e.Positions["e3"] != 84*time.Second {
		t.Fatalf("resume positions of those left midway: %v", e.Positions)
	}
	// The account's record is all a series watched elsewhere has: the
	// episodes before its latest, and that one once played through.
	if got := watched("phone"); !slices.Equal(got, []int{1, 2, 3, 4}) {
		t.Fatalf("phone watched %v, want [1 2 3 4]", got)
	}
	s.MergeCloudHistory([]CloudProgress{{Series: series, EpisodeID: "e7", EpisodeIndex: 7, Position: 88 * time.Second, Duration: 90 * time.Second, UpdatedAt: time.Now().Add(2 * time.Hour)}})
	if got := watched(series.ID); !slices.Equal(got, []int{1, 2, 7}) {
		t.Fatalf("after the account played 7 through: %v, want [1 2 7]", got)
	}

	if err := s.RemoveHistory(series.ID); err != nil {
		t.Fatal(err)
	}
	if got := watched(series.ID); len(got) != 0 {
		t.Fatalf("removed history still watched %v", got)
	}
}

// A history file written before Done loads as it was: a record from before
// episodes were kept one by one counts those before its episode, and of the
// episodes opened one by one those whose end cleared their resume position
// (#745).
func TestHistoryStoreLegacyWatched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	legacy := `{"entries":[
		{"series_id":"old","episode_id":"o5","episode_index":5,"position":10000000000,"duration":90000000000},
		{"series_id":"visits","episode_id":"v3","episode_index":3,"position":30000000000,
		 "positions":{"v2":12000000000,"v3":30000000000},"watched":{"1":true,"2":true,"3":true}}
	]}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	watched := func(id string) (out []int) {
		e, _ := s.Get(id)
		for i := 1; i <= 6; i++ {
			if e.HasWatched(fmt.Sprintf("%c%d", id[0], i), i) {
				out = append(out, i)
			}
		}
		return out
	}
	if got := watched("old"); !slices.Equal(got, []int{1, 2, 3, 4}) {
		t.Fatalf("old record watched %v, want [1 2 3 4]", got)
	}
	if got := watched("visits"); !slices.Equal(got, []int{1}) {
		t.Fatalf("visits watched %v, want [1]", got)
	}
	// Opened again and left midway, the episodes keep what they were.
	for _, r := range []struct {
		id string
		ep Episode
	}{{"old", Episode{ID: "o6", Index: 6}}, {"visits", Episode{ID: "v1", Index: 1}}} {
		if err := s.RecordProgress(Series{ID: r.id}, r.ep, 2*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if got := watched("old"); !slices.Equal(got, []int{1, 2, 3, 4}) {
		t.Fatalf("old record after opening 6: %v, want [1 2 3 4]", got)
	}
	if got := watched("visits"); !slices.Equal(got, []int{1}) {
		t.Fatalf("visits after opening 1 again: %v, want [1]", got)
	}
	if e, _ := s.Get("old"); e.Positions["o5"] != 10*time.Second {
		t.Fatalf("legacy position after opening 6: %v", e.Positions)
	}
}

func TestHistoryStoreMergeCloudHistoryProgressAwareAndPersisted(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "hongguo-history.json")
	store, err := NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Flush() })
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return base }

	// Local series "ahead" is at ep 30 @ 40s at base.
	if err := store.RecordProgress(
		Series{ID: "ahead", Title: "本地领先剧", EpisodeCount: 80},
		Episode{ID: "ep-30", Index: 30, Duration: 90 * time.Second},
		40*time.Second,
	); err != nil {
		t.Fatal(err)
	}
	// Local series "removed" was explicitly removed at base.
	if err := store.RecordProgress(
		Series{ID: "removed", Title: "已删除剧", EpisodeCount: 50},
		Episode{ID: "rem-1", Index: 1},
		15*time.Second,
	); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveHistory("removed"); err != nil {
		t.Fatal(err)
	}

	changed := store.MergeCloudHistory([]CloudProgress{
		// 1. Missing locally -> adopts ep 30 @ 55s from cloud.
		{
			Series:       Series{ID: "remote-only", Title: "手机看到30集", EpisodeCount: 80},
			EpisodeID:    "r-30",
			EpisodeIndex: 30,
			Position:     55 * time.Second,
			Duration:     90 * time.Second,
			UpdatedAt:    base.Add(-10 * time.Minute),
			EpisodeCount: 80,
		},
		// 2. Lower episode with slightly newer timestamp (30s < 2m grace) -> must NOT regress ep 30 back to ep 5.
		{
			Series:       Series{ID: "ahead", Title: "本地领先剧", EpisodeCount: 80},
			EpisodeID:    "ep-5",
			EpisodeIndex: 5,
			Position:     10 * time.Second,
			UpdatedAt:    base.Add(30 * time.Second),
			EpisodeCount: 80,
		},
		// 3. Removed locally with older cloud timestamp -> stays hidden (#348).
		{
			Series:       Series{ID: "removed", Title: "已删除剧", EpisodeCount: 50},
			EpisodeID:    "rem-2",
			EpisodeIndex: 2,
			Position:     20 * time.Second,
			UpdatedAt:    base.Add(-time.Minute),
		},
	})
	if changed != 1 {
		t.Fatalf("MergeCloudHistory changed = %d, want 1", changed)
	}
	if err := store.Flush(); err != nil {
		t.Fatal(err)
	}

	// Reopen from disk to prove cloud-synced record persisted.
	reopened, err := NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	gotRemote, ok := reopened.Get("remote-only")
	if !ok || gotRemote.EpisodeIndex != 30 || gotRemote.EpisodeID != "r-30" || gotRemote.Position != 55*time.Second {
		t.Fatalf("reopened remote-only = %+v, ok=%v", gotRemote, ok)
	}
	gotAhead, ok := reopened.Get("ahead")
	if !ok || gotAhead.EpisodeIndex != 30 || gotAhead.Position != 40*time.Second {
		t.Fatalf("ahead was regressed by stale lower-progress cloud entry: %+v", gotAhead)
	}
	if _, ok := reopened.Get("removed"); ok {
		t.Fatal("removed series reappeared from older cloud record")
	}

	// A lower record from another device stays behind however much newer it
	// is (#1026): only a rewind chosen on this device goes back.
	if n := reopened.MergeCloudHistory([]CloudProgress{{
		Series:       Series{ID: "ahead", Title: "本地领先剧", EpisodeCount: 80},
		EpisodeID:    "ep-1",
		EpisodeIndex: 1,
		Position:     12 * time.Second,
		UpdatedAt:    base.Add(5 * time.Minute),
	}}); n != 0 {
		t.Fatalf("other device's newer ep 1 changed = %d, want 0", n)
	}
	reopened.now = func() time.Time { return base.Add(6 * time.Minute) }
	if err := reopened.Rewind(Series{ID: "ahead"}, Episode{ID: "ep-1", Index: 1}, 12*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Flush(); err != nil {
		t.Fatal(err)
	}
	gotAhead, _ = reopened.Get("ahead")
	if gotAhead.EpisodeIndex != 1 || gotAhead.Position != 12*time.Second {
		t.Fatalf("rewind chosen here not applied: %+v", gotAhead)
	}
}

func TestHistoryStoreToggleFavoriteDoesNotBlockCloudProgressAndZeroCloudTimeAdvances(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "hongguo-history.json")
	store, err := NewHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Flush() })
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now := base
	store.now = func() time.Time { return now }

	s4 := Series{ID: "7703120312447028248", Title: "天道余途：苍途问道4", EpisodeCount: 999}
	if err := store.RecordProgress(s4, Episode{ID: "ep-281", Index: 281, Duration: 90 * time.Second}, 37*time.Second); err != nil {
		t.Fatal(err)
	}

	// Toggling favorite hours later must not overwrite the watch timestamp and
	// block cloud progress watched in between.
	now = base.Add(2 * time.Hour)
	fav, err := store.ToggleFavorite(s4)
	if err != nil || !fav {
		t.Fatalf("ToggleFavorite(s4) = (%v, %v), want (true, nil)", fav, err)
	}
	local, _ := store.Get(s4.ID)
	if !local.UpdatedAt.Equal(base) {
		t.Fatalf("ToggleFavorite overwrote watch UpdatedAt: got %v, want %v", local.UpdatedAt, base)
	}

	// Unwatched favorites still receive a current timestamp.
	unwatched := Series{ID: "7703120312447028250", Title: "未看追剧", EpisodeCount: 80}
	if _, err := store.ToggleFavorite(unwatched); err != nil {
		t.Fatal(err)
	}
	if got, ok := store.Get(unwatched.ID); !ok || !got.UpdatedAt.Equal(now) {
		t.Fatalf("unwatched favorite UpdatedAt = %v (ok=%v), want %v", got.UpdatedAt, ok, now)
	}

	// Cloud ep 319 watched at base+1h (< toggle time base+2h) must now win.
	if n := store.MergeCloudHistory([]CloudProgress{{
		Series:       s4,
		EpisodeID:    "ep-319",
		EpisodeIndex: 319,
		Position:     15 * time.Second,
		UpdatedAt:    base.Add(time.Hour),
		EpisodeCount: 999,
	}}); n != 1 {
		t.Fatalf("MergeCloudHistory(ep 319) changed = %d, want 1", n)
	}
	got, _ := store.Get(s4.ID)
	if !got.Favorited || got.EpisodeIndex != 319 || got.Position != 15*time.Second {
		t.Fatalf("after cloud ep 319 merge = %+v", got)
	}

	// Cloud record without timestamp advances further-ahead ep 325 without
	// clearing UpdatedAt, and never regresses backward to ep 200.
	if n := store.MergeCloudHistory([]CloudProgress{{
		Series:       s4,
		EpisodeID:    "ep-200",
		EpisodeIndex: 200,
		Position:     50 * time.Second,
		EpisodeCount: 999,
	}}); n != 0 {
		t.Fatalf("zero-timestamp lower cloud ep regressed local: changed=%d", n)
	}
	if n := store.MergeCloudHistory([]CloudProgress{{
		Series:       s4,
		EpisodeID:    "ep-325",
		EpisodeIndex: 325,
		Position:     22 * time.Second,
		EpisodeCount: 999,
	}}); n != 1 {
		t.Fatalf("zero-timestamp higher cloud ep did not advance: changed=%d", n)
	}
	got, _ = store.Get(s4.ID)
	if got.EpisodeIndex != 325 || got.Position != 22*time.Second || !got.UpdatedAt.Equal(base.Add(time.Hour)) {
		t.Fatalf("after zero-timestamp ep 325 merge = %+v", got)
	}
}
