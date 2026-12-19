package app

import (
	"context"
	"os"
	"testing"

	"douyin/internal/hg"
)

func TestHGCategoryPreferences(t *testing.T) {
	svc := &stubHGService{
		newReleasesFn: func(_ context.Context, date, _ string) (hg.NewReleasePage, error) {
			if date == "" {
				date = "20261216"
			}
			return hg.NewReleasePage{Days: []hg.NewReleaseDay{{Date: date, Selected: true}}}, nil
		},
		shortRankFn: func(_ context.Context, content, _, _ string) (hg.ShortRankPage, error) {
			if content == "" {
				content = "all"
			}
			return hg.ShortRankPage{Content: content}, nil
		},
	}
	a, _ := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSetOrbitSource(hgOrbitLive)
	a.hgSelectRoot(hgRootRank)
	a.hgSelectRankContent(hg.RankContent{ID: "comic_series_rank"})
	a.hgSelectRoot(hgRootNew)
	a.hgSelectNewKindFilter(hgNewKindComic)
	a.hgSelectNewDate("20261215")
	drain(t, a, func() bool { return a.hg.newResult.loaded && a.hg.rankLoaded })
	check := func(a *app, kind hgNewKindFilter) {
		t.Helper()
		a.hgSelectRoot(hgRootOrbit)
		a.hgSelectRoot(hgRootRank)
		a.hgSelectRoot(hgRootNew)
		h := a.hg
		drain(t, a, func() bool { return h.newResult.loaded && h.rankLoaded })
		if h.newDate != "20261216" || h.newFilter.kind != kind || h.rankContent != "comic_series_rank" || h.orbit.source != hgOrbitLive {
			t.Fatalf("date=%q kind=%v rank=%q orbit=%v", h.newDate, h.newFilter.kind, h.rankContent, h.orbit.source)
		}
	}
	check(a, hgNewKindComic)
	a.hgSelectNewKindFilter(hgNewKindDrama)
	a.hgSelectNewDate("20261215")
	b, _ := newHGTestApp(t, svc)
	b.loadSettings(a.settingsFile)
	b.switchMode(modeHongguo)
	check(b, hgNewKindDrama)
}

func TestHGInvalidCategoryPreferences(t *testing.T) {
	a, _ := newHGTestApp(t, &stubHGService{})
	if err := os.WriteFile(a.settingsFile, []byte(`{"hgNewKind":-1,"hgRankContent":"broken","hgOrbitSource":258,"hgDenseGrid":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.loadSettings(a.settingsFile)
	a.switchMode(modeHongguo)
	h := a.hg
	if !a.hgDenseGrid || h.newFilter.kind != hgNewKindAll || h.rankContent != "" || h.orbit.source != hgOrbitDual {
		t.Fatal("invalid categories should fall back independently of other settings")
	}
}
