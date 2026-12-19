package core

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"douyin/internal/hg"
)

type followAccount struct {
	*fakeHGSyncAccount
	added, removed []string
}

func (a *followAccount) SetCloudFavorite(_ context.Context, id string, on bool) ([]hg.CloudFavorite, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if on {
		a.added = append(a.added, id)
		a.cloudFavs = append(a.cloudFavs, hg.CloudFavorite{Series: hg.Series{ID: id}})
	} else {
		a.removed = append(a.removed, id)
		a.cloudFavs = slices.DeleteFunc(a.cloudFavs, func(f hg.CloudFavorite) bool { return f.Series.ID == id })
	}
	return a.cloudFavs, nil
}

func trackIDs(t *testing.T, c *Core) (ids []string, resumes []string) {
	t.Helper()
	var page FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/hongguo/feed?channel=track", nil, &page); code != http.StatusOK {
		t.Fatalf("track HTTP %d", code)
	}
	for _, it := range page.Items {
		ids = append(ids, it.ID)
		if strings.HasPrefix(it.Subtitle, "续看") {
			resumes = append(resumes, it.ID)
		}
	}
	return ids, resumes
}

// A season watched after the one followed resumes from 我的追剧 beside it,
// never standing in for it (#937, #1078).
func TestHongguoFollowCloudSeason(t *testing.T) {
	first := hg.Series{ID: "7300001", AlbumID: "a", Title: "长夜"}
	second := hg.Series{ID: "7300002", AlbumID: "a", Title: "黎明", EpisodeCount: 5}
	svc := &fakeHGMultiSeasonService{
		cdn:        fakeCDN(t).URL,
		seriesByID: map[string]hg.Series{first.ID: first, second.ID: second},
		episodesByID: map[string][]hg.Episode{second.ID: {
			{Index: 1}, {Index: 2}, {Index: 3}, {Index: 4}, {Index: 5, ID: "five", Duration: time.Minute},
		}},
	}
	acct := &followAccount{fakeHGSyncAccount: &fakeHGSyncAccount{
		cloudFavs:    []hg.CloudFavorite{{Series: first}},
		cloudHistory: []hg.CloudProgress{{Series: second, EpisodeID: "five", EpisodeIndex: 5, Position: 17 * time.Second, UpdatedAt: time.Now()}},
	}}
	acct.signedIn.Store(true)
	swap(t, &newHGService, func(hg.Config) (hg.Service, error) { return svc, nil })
	swap(t, &newHGAccount, func(hg.Service, string) hgAccount { return acct })
	c := startCore(t, Config{})
	var page FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/hongguo/feed?channel=track", nil, &page); code != http.StatusOK {
		t.Fatal(code)
	}
	if len(page.Items) != 2 || page.Items[0].ID != second.ID || page.Items[0].Episode != 5 || page.Items[0].ProgressSec != 17 ||
		page.Items[0].Subtitle != "续看 · 看到第5集" || page.Items[1].ID != first.ID {
		t.Fatalf("favorites = %+v", page.Items)
	}
	adapter, err := c.mode(ModeHongguo)
	if err != nil {
		t.Fatal(err)
	}
	h := adapter.(*hongguoMode)
	if h.isFavorited(second.ID) || !h.isFavorited(first.ID) {
		t.Fatalf("collected: second %v, first %v; want only first", h.isFavorited(second.ID), h.isFavorited(first.ID))
	}
	card := page.Items[0]
	sess, _ := playAndFetch(t, c, PlayRequest{Source: ModeHongguo, ID: card.ID, EpisodeIndex: card.Episode - 1})
	if sess.ResumePositionSec != 17 || sess.Actions.Collected {
		t.Fatalf("resume = %d collected = %v", sess.ResumePositionSec, sess.Actions.Collected)
	}
	if _, err := h.hist.ToggleFavorite(second); err != nil {
		t.Fatal(err)
	}
	cards, _, err := h.trackFavorites(t.Context(), true, "")
	if err != nil || len(cards) != 2 || !slices.ContainsFunc(cards, func(c MediaCard) bool { return c.ID == second.ID && c.Episode == 5 }) {
		t.Fatalf("both followed = %+v, %v", cards, err)
	}
	actions, err := h.Interact(t.Context(), Interaction{Action: "collect", ID: second.ID, On: false})
	if !slices.Equal(acct.removed, []string{second.ID}) {
		t.Fatalf("account removals = %v", acct.removed)
	}
	if err != nil || actions.Collected || !h.isFavorited(first.ID) || len(h.hist.Favorites()) != 0 || len(h.hist.Recent()) != 1 {
		t.Fatalf("unfollow = %+v, %v", actions, err)
	}
}

// Seasons 1-7 followed and 8 begun: each season is followed by its own id,
// following 8 keeps 1-7, and unfollowing one leaves the rest (#1078).
func TestHongguoEachSeasonFollowedByItsOwnID(t *testing.T) {
	now := time.Now()
	seasons := make([]hg.Series, 8)
	svc := &fakeHGMultiSeasonService{cdn: fakeCDN(t).URL, seriesByID: map[string]hg.Series{}, episodesByID: map[string][]hg.Episode{}}
	acct := &followAccount{fakeHGSyncAccount: &fakeHGSyncAccount{}}
	for i := range seasons {
		s := hg.Series{ID: strconv.Itoa(7400001 + i), AlbumID: "album", Title: "长夜 第" + strconv.Itoa(i+1) + "季", EpisodeCount: 3}
		seasons[i] = s
		svc.seriesByID[s.ID] = s
		svc.episodesByID[s.ID] = []hg.Episode{{Index: 1, ID: s.ID + "-1"}, {Index: 2, ID: s.ID + "-2"}, {Index: 3, ID: s.ID + "-3"}}
		if i < 7 {
			acct.cloudFavs = append(acct.cloudFavs, hg.CloudFavorite{Series: s})
		}
		acct.cloudHistory = append(acct.cloudHistory, hg.CloudProgress{
			Series: s, EpisodeID: s.ID + "-2", EpisodeIndex: 2, Position: 9 * time.Second, UpdatedAt: now.Add(time.Duration(i-8) * time.Hour),
		})
	}
	acct.signedIn.Store(true)
	swap(t, &newHGService, func(hg.Config) (hg.Service, error) { return svc, nil })
	swap(t, &newHGAccount, func(hg.Service, string) hgAccount { return acct })
	c := startCore(t, Config{})
	adapter, err := c.mode(ModeHongguo)
	if err != nil {
		t.Fatal(err)
	}
	h := adapter.(*hongguoMode)
	eighth := seasons[7].ID
	followed := func() (ids []string) {
		for _, s := range seasons {
			if h.isFavorited(s.ID) {
				ids = append(ids, s.ID)
			}
		}
		return ids
	}
	idsOf := func(ss []hg.Series) (ids []string) {
		for _, s := range ss {
			ids = append(ids, s.ID)
		}
		return ids
	}
	sorted := func(ids []string) []string { return slices.Sorted(slices.Values(ids)) }

	ids, resumes := trackIDs(t, c)
	if len(ids) != 8 || ids[0] != eighth || !slices.Equal(resumes, []string{eighth}) || !slices.Equal(sorted(ids[1:]), idsOf(seasons[:7])) {
		t.Fatalf("我的追剧 = %v (续看 %v), want season 8 to resume ahead of seasons 1-7", ids, resumes)
	}
	if got := followed(); !slices.Equal(got, idsOf(seasons[:7])) {
		t.Fatalf("followed = %v, want seasons 1-7", got)
	}
	var d Detail
	if code := call(t, c, "GET", "/api/v1/modes/hongguo/detail?id="+eighth, nil, &d); code != http.StatusOK || d.Collected {
		t.Fatalf("season 8 detail HTTP %d collected %v, want not followed", code, d.Collected)
	}
	sess, _ := playAndFetch(t, c, PlayRequest{Source: ModeHongguo, ID: eighth, EpisodeIndex: 1})
	if sess.Actions.Collected {
		t.Fatal("season 8 plays as followed")
	}

	actions, err := h.Interact(t.Context(), Interaction{Action: "collect", ID: eighth, On: true})
	if err != nil || !actions.Collected || len(acct.removed) != 0 || !slices.Equal(acct.added, []string{eighth}) {
		t.Fatalf("follow season 8 = %+v, %v; added %v removed %v", actions, err, acct.added, acct.removed)
	}
	if got := followed(); !slices.Equal(got, idsOf(seasons)) {
		t.Fatalf("followed after season 8 = %v, want all 8", got)
	}
	ids, resumes = trackIDs(t, c)
	if !slices.Equal(sorted(ids), idsOf(seasons)) || len(resumes) != 0 {
		t.Fatalf("我的追剧 after season 8 = %v (续看 %v), want all 8 seasons", ids, resumes)
	}

	third := seasons[2].ID
	actions, err = h.Interact(t.Context(), Interaction{Action: "collect", ID: third, On: false})
	if err != nil || actions.Collected || !slices.Equal(acct.removed, []string{third}) {
		t.Fatalf("unfollow season 3 = %+v, %v; removed %v", actions, err, acct.removed)
	}
	rest := slices.DeleteFunc(idsOf(seasons), func(id string) bool { return id == third })
	if got := followed(); !slices.Equal(got, rest) {
		t.Fatalf("followed after unfollowing season 3 = %v, want %v", got, rest)
	}
	if ids, _ = trackIDs(t, c); !slices.Equal(sorted(ids), rest) {
		t.Fatalf("我的追剧 after unfollowing season 3 = %v, want %v", ids, rest)
	}
}
