package app

import (
	"context"
	"testing"
	"time"

	"douyin/internal/hg"
)

func TestHGFollowSeasonResume(t *testing.T) {
	first := hg.Series{ID: "s1", Title: "长夜", AlbumID: "album", EpisodeCount: 30}
	second := hg.Series{ID: "s2", Title: "黎明", AlbumID: "album", EpisodeCount: 8}
	eps := []hg.Episode{{Index: 1, ID: "start"}, {Index: 5, ID: "five", Duration: time.Minute}}
	svc := &playerStubHGService{}
	svc.episodesFn = func(context.Context, string) ([]hg.Episode, error) { return eps, nil }
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, time.Minute)
	a.switchMode(modeHongguo)
	h := a.hg
	a.hgSetFavorite(first, true)
	if err := h.hist.RecordProgress(first, hg.Episode{Index: 30}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := h.hist.RecordProgress(second, eps[1], 17*time.Second); err != nil {
		t.Fatal(err)
	}
	rows := hgMergedFavorites(h)
	if len(rows) != 1 || rows[0].SeriesID != "s1" || rows[0].next.SeriesID != "s2" || rows[0].next.EpisodeIndex != 5 || rows[0].next.Position != 17*time.Second {
		t.Fatalf("favorites = %+v", rows)
	}
	for _, label := range []string{"继续观看", first.Title} {
		a.hgSelectRoot(hgRootTrack)
		tt.Frame()
		before := svc.resolveCount("five")
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, a, tt, "season 2 episode 5", func() bool {
			return h.top().seriesID == "s2" && svc.resolveCount("five") > before
		})
		a.hgStopPlayer()
	}
	// Season 2 is not followed: its button follows it and leaves season 1 (#1078).
	a.hgToggleFavorite(second)
	if len(hgMergedFavorites(h)) != 2 || !h.hist.IsFavorited("s1") || !h.hist.IsFavorited("s2") || len(h.hist.Recent()) != 2 {
		t.Fatal("following season 2 must keep season 1 followed and history")
	}
}

func TestHGFollowUsesWatchOrderWithinGroup(t *testing.T) {
	h := &hgApp{}
	h.auth.signedIn = true
	first := hg.Series{ID: "one", Title: "长夜第1季", AlbumID: "a"}
	second := hg.Series{ID: "two", Title: "长夜第2季", AlbumID: "a"}
	other := hg.Series{ID: "other", Title: "长夜第3季", AlbumID: "b"}
	h.auth.favs = []hg.CloudFavorite{{Series: first}, {Series: other}, {Series: second}}
	h.auth.setCloudHistory([]hg.CloudProgress{
		{Series: first, EpisodeIndex: 30, UpdatedAt: time.Unix(10, 0)},
		{Series: second, EpisodeIndex: 5, UpdatedAt: time.Unix(20, 0)},
		{Series: other, EpisodeIndex: 7, UpdatedAt: time.Unix(30, 0)},
	})
	groups := hgGroupTrackEntries(hgMergedFavorites(h))
	if len(groups) != 2 || len(groups[0].Members) != 2 || groups[0].Primary.Item.SeriesID != "two" || groups[1].Primary.Item.SeriesID != "other" {
		t.Fatalf("season groups = %+v", groups)
	}
}

func TestHGFollowCloudSeason(t *testing.T) {
	h := &hgApp{}
	h.auth.signedIn = true
	h.auth.favs = []hg.CloudFavorite{{Series: hg.Series{ID: "one", Title: "长夜第一季"}, CollectedAt: time.Now()}}
	at := time.Now().Add(-time.Hour)
	h.auth.setCloudHistory([]hg.CloudProgress{{Series: hg.Series{ID: "two", Title: "长夜第2季"}, EpisodeIndex: 5, Position: 17 * time.Second, UpdatedAt: at}})
	rows := hgMergedFavorites(h)
	if len(rows) != 1 || rows[0].SeriesID != "one" || !rows[0].InCloud || rows[0].next.SeriesID != "two" || rows[0].next.EpisodeIndex != 5 || !rows[0].next.UpdatedAt.Equal(at) {
		t.Fatalf("favorites = %+v", rows)
	}
}
