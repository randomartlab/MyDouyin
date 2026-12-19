package app

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"douyin/internal/hg"
)

// A drama of eight seasons: the first seven followed and watched through,
// the eighth only begun, never followed (#1078).
func hg1078Env(t *testing.T) (*app, *hgApp, []hg.Series) {
	t.Helper()
	a, _, _, _ := newHGPlayerTestEnv(t, &playerStubHGService{}, time.Minute)
	a.switchMode(modeHongguo)
	h := a.hg
	h.auth.signedIn = true
	nums := []string{"一", "二", "三", "四", "五", "六", "七", "八"}
	seasons := make([]hg.Series, len(nums))
	var watched []hg.CloudProgress
	at := time.Unix(1_700_000_000, 0)
	for i, n := range nums {
		seasons[i] = hg.Series{ID: fmt.Sprintf("wy%d", i+1), Title: "万妖图录传 第" + n + "季", AlbumID: "wanyao", EpisodeCount: 20}
		p := hg.CloudProgress{Series: seasons[i], EpisodeIndex: 20, UpdatedAt: at.Add(time.Duration(i) * time.Hour)}
		if i < 7 {
			a.hgSetFavorite(seasons[i], true)
		} else {
			p.EpisodeIndex, p.Position = 1, 30*time.Second
		}
		watched = append(watched, p)
	}
	h.auth.setCloudHistory(watched)
	return a, h, seasons
}

func hg1078TrackIDs(h *hgApp) []string {
	var ids []string
	for _, e := range hgMergedFavorites(h) {
		ids = append(ids, e.SeriesID)
	}
	slices.Sort(ids)
	return ids
}

func TestHGFollow1078NewSeasonIsNotLitByAnEarlierOne(t *testing.T) {
	_, h, _ := hg1078Env(t)
	hgMergedFavorites(h) // 我的追剧 drawn
	if hgIsFavorited(h, "wy8") {
		t.Fatal("season 8, begun but never followed, shows 已追剧")
	}
	for i := 1; i <= 7; i++ {
		if id := fmt.Sprintf("wy%d", i); !hgIsFavorited(h, id) {
			t.Fatalf("%s followed but shows not", id)
		}
	}
}

func TestHGFollow1078FollowingALaterSeasonKeepsTheEarlierOnes(t *testing.T) {
	a, h, seasons := hg1078Env(t)
	want7 := []string{"wy1", "wy2", "wy3", "wy4", "wy5", "wy6", "wy7"}
	if got := hg1078TrackIDs(h); !slices.Equal(got, want7) {
		t.Fatalf("我的追剧 before following season 8 = %v, want %v", got, want7)
	}
	// The detail page's button on season 8, clicked twice as a user who saw
	// it lit would: once to follow, once more must not take another season.
	a.hgToggleFavorite(seasons[7])
	want8 := append(slices.Clone(want7), "wy8")
	if got := hg1078TrackIDs(h); !slices.Equal(got, want8) {
		t.Fatalf("我的追剧 after following season 8 = %v, want %v", got, want8)
	}
	groups := hgGroupTrackEntries(hgMergedFavorites(h))
	if len(groups) != 1 || len(groups[0].Members) != 8 {
		t.Fatalf("groups = %+v", groups)
	}
	for i, m := range groups[0].Members {
		if want := fmt.Sprintf("wy%d", i+1); m.Item.SeriesID != want || m.SeasonNum != i+1 {
			t.Fatalf("member %d = %s season %d, want %s", i, m.Item.SeriesID, m.SeasonNum, want)
		}
	}
	a.hgToggleFavorite(seasons[7])
	if got := hg1078TrackIDs(h); !slices.Equal(got, want7) {
		t.Fatalf("我的追剧 after unfollowing season 8 = %v, want %v", got, want7)
	}
	for _, id := range want7 {
		if !h.hist.IsFavorited(id) {
			t.Fatalf("unfollowing season 8 took %s", id)
		}
	}
}

func TestHGFollow1078DramaStillResumesTheSeasonUnderWay(t *testing.T) {
	_, h, _ := hg1078Env(t)
	groups := hgGroupTrackEntries(hgMergedFavorites(h))
	if len(groups) != 1 || len(groups[0].Members) != 7 {
		t.Fatalf("groups = %+v", groups)
	}
	g := groups[0]
	if st := hgTrackGroupStatus(g, nil); st != hgTrackWatching {
		t.Fatalf("drama status = %s, want 继续观看", st.label())
	}
	if r := hgTrackResume(g); r.SeriesID != "wy8" || r.EpisodeIndex != 1 {
		t.Fatalf("继续观看 plays %s episode %d, want wy8 episode 1", r.SeriesID, r.EpisodeIndex)
	}
	for _, m := range g.Members {
		if st := hgSeasonStatus(m.Item); st != hgTrackDone {
			t.Fatalf("season %s says %s, want its own 已看完", m.Item.SeriesID, st.label())
		}
	}
}
