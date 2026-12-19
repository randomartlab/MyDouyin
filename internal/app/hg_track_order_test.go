package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

// above tells whether text a shows above text b, both laid out in view: a
// row the list keeps out of view has no size.
func above(t *testing.T, tt *ui.Tester, a, b string) bool {
	t.Helper()
	ra, okA := tt.Find(a)
	rb, okB := tt.Find(b)
	shown := func(r ui.Rect) bool { return r.W > 0 && r.H > 0 }
	return okA && okB && shown(ra) && shown(rb) && ra.Y < rb.Y
}

// #841: a series followed from its detail page shows at the top of 我的追剧
// → 全部 as soon as the shelf has it, without switching to 未看完 and back,
// and still after 刷新. The list was keyed by item, so it kept the old first
// card in place and the new one sat just above the top, out of sight, while
// the tab counted it.
func TestHGNewFavoriteShowsAtTheTopOfTrack(t *testing.T) {
	now := time.Now()
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, shelfFront: true}
	for i := range 12 {
		acct.favs = append(acct.favs, hg.CloudFavorite{
			Series:      hg.Series{ID: fmt.Sprintf("73000000000000003%02d", i), Title: fmt.Sprintf("早先收藏%02d", i)},
			CollectedAt: now.Add(-time.Duration(i+1) * time.Hour),
		})
	}
	a, tt := newHGAuthTestApp(t, acct)
	a.hgSelectRoot(hgRootTrack)
	waitUntil(t, a, tt, "the shelf", func() bool { return tt.HasText("早先收藏00") })

	fresh := hg.Series{ID: "7300000000000000399", Title: "刚追的新剧"}
	a.hgSetFavorite(fresh, true)
	waitUntil(t, a, tt, "the shelf to confirm", func() bool {
		return a.hg.auth.favLoaded && len(a.hg.auth.favs) == 13 && tt.HasText("我的追剧 (13)")
	})
	tt.Frame()
	if !above(t, tt, fresh.Title, "早先收藏00") {
		t.Fatalf("the new favorite is not shown first in 全部: %q", tt.Texts())
	}

	if err := tt.Click("刷新"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "the refresh", func() bool { return !a.hg.auth.favLoading })
	tt.Frame()
	if !above(t, tt, fresh.Title, "早先收藏00") {
		t.Fatalf("after 刷新 the new favorite is not shown first: %q", tt.Texts())
	}
}

// #841: 全部 lists the shelf newest collected first, whatever order the
// account sends it in: Hongguo may list the series watched last first.
// Watching an older favorite does not lift it above a newer one.
func TestHGTrackSortsTheShelfByCollectTime(t *testing.T) {
	now := time.Now()
	older := hg.Series{ID: "7300000000000000401", Title: "去年收藏刚重看"}
	newer := hg.Series{ID: "7300000000000000402", Title: "上周新收藏"}
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, favs: []hg.CloudFavorite{
		{Series: older, CollectedAt: now.Add(-365 * 24 * time.Hour)}, // listed first: watched last
		{Series: newer, CollectedAt: now.Add(-7 * 24 * time.Hour)},
	}}
	a, tt := newHGAuthTestApp(t, acct)
	if err := a.hg.hist.RecordProgress(older, hg.Episode{ID: "ep", Index: 3}, 12*time.Second); err != nil {
		t.Fatal(err)
	}
	a.hg.trackRev++
	a.hgSelectRoot(hgRootTrack)
	waitUntil(t, a, tt, "the shelf", func() bool { return tt.HasText(older.Title) && tt.HasText(newer.Title) })
	if !above(t, tt, newer.Title, older.Title) {
		t.Fatalf("全部 is not newest collected first: %q", tt.Texts())
	}
}
