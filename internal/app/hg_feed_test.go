package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

func TestHGFeedEpisodeCount(t *testing.T) {
	a := &app{hg: &hgApp{}}
	hp := &hgPlayer{feed: true, series: hg.Series{ID: "s", Title: "被裁99次后，我反手把公司买了", FollowCount: 987654}}
	const width = 540
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.hgStageTopOverlay(c, a.hg, hp, 1, true)
		})
	}, width, 80)
	tt.Frame()
	if tt.HasText("共 0 集") || tt.HasText("第 1/0 集") {
		t.Fatal(tt.Texts())
	}
	hp.series.EpisodeCount = 998
	tt.Frame()
	if !tt.HasText("共 998 集") {
		t.Fatal(tt.Texts())
	}
	hp.episodes = make([]hg.Episode, 1000)
	for _, i := range []int{0, 999} {
		hp.epIdx = i
		tt.Frame()
		var right float32
		for _, label := range []string{fmt.Sprintf("第 %d/1000 集", i+1), "刷剧下滑：换一部", "刷剧下滑：换一集", "刷剧范围：全部", "刷剧范围：真人剧", "刷剧范围：漫剧", "看完整", "追剧"} {
			r, ok := tt.Find(label)
			if !ok || r.X < right || r.X+r.W > width || r.W == 0 {
				t.Fatalf("%s at %+v after %v: %q", label, r, right, tt.Texts())
			}
			right = r.X + r.W
		}
	}
	shot(t, tt, "hg-feed-total.png")
	defer uiEnglish.Store(uiEnglish.Swap(true))
	tt.Frame()
	if r, ok := tt.Find("Watch in full"); !ok || r.X+r.W > width || !tt.HasText("Ep 1000/1000") {
		t.Fatalf("English episode count or controls missing: %+v %q", r, tt.Texts())
	}
	if r, ok := tt.Find(tl("追剧")); !ok || r.X+r.W > width {
		t.Fatalf("favorite clipped: %+v", r)
	}
	shot(t, tt, "hg-feed-total-en.png")
}

func TestHGFeedSeasonLayout(t *testing.T) {
	a := &app{hg: &hgApp{}}
	hp := &hgPlayer{
		feed: true, series: hg.Series{ID: "b", Title: "被裁99次后，我反手把公司买了", CoverURL: "cover", FollowCount: 987654},
		episodes: make([]hg.Episode, 1000), epIdx: 999,
		seasons: []hg.Season{{SeriesID: "a"}, {SeriesID: "b"}, {SeriesID: "c", ReleaseStatus: hg.ReleaseUpcoming}},
	}
	defer uiEnglish.Store(uiEnglish.Load())
	for _, en := range []bool{false, true} {
		uiEnglish.Store(en)
		for _, width := range []int{1200, 972, 800, 652, 540} {
			hp.feed = true
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() { a.hgStageTopOverlay(c, a.hg, hp, 1, true) })
			}, width, 100)
			tt.Frame()
			tt.Frame()
			season := onOff(en, "Season 2/3", "第 2/3 季")
			var prev ui.Rect
			for _, label := range []string{
				onOff(en, "Ep 1000/1000", "第 1000/1000 集"), season,
				tl("刷剧下滑：换一部"), tl("刷剧下滑：换一集"),
				tl("刷剧范围：全部"), tl("刷剧范围：真人剧"), tl("刷剧范围：漫剧"),
				tl("看完整"), tl("追剧"),
			} {
				r, ok := tt.Find(label)
				overlap := r.Y < prev.Y+prev.H && r.X+0.01 < prev.X+prev.W
				if !ok || overlap || r.W <= 0 || r.X < 0 || r.X+r.W > float32(width)-16 || r.Y+r.H > 100 {
					t.Fatalf("width %d: %s at %+v after %+v: %q", width, label, r, prev, tt.Texts())
				}
				prev = r
			}
			shot(t, tt, fmt.Sprintf("hg-feed-season-%d-en-%t.png", width, en))
			hp.feed = false
			tt.Frame()
			if tt.HasText(season) {
				t.Fatalf("season shown outside 刷剧: %q", tt.Texts())
			}
		}
	}
}

func TestHGFeedSeasonChanges(t *testing.T) {
	a, tt := newHGTestApp(t, &stubHGService{
		seasonsFn: func(_ context.Context, id string) ([]hg.Season, error) {
			if id == "solo" {
				return []hg.Season{{SeriesID: id, Current: true}}, nil
			}
			return []hg.Season{{SeriesID: "a"}, {SeriesID: "b", Current: true}, {SeriesID: "c", ReleaseStatus: hg.ReleaseUpcoming}}, nil
		},
	})
	a.switchMode(modeHongguo)
	a.hg.feed = []hg.Series{{ID: "b", Title: "多季剧"}, {ID: "solo", Title: "单季剧"}}
	a.hg.feedIdx = 0
	a.hgSelectRoot(hgRootFeed)
	tt.Frame()
	waitUntil(t, a, tt, "second season", func() bool { return tt.HasText("第 2/3 季") })
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	waitUntil(t, a, tt, "single season loaded", func() bool { return tt.HasText("单季剧") && len(a.hg.player.seasons) == 1 })
	if tt.HasText("第 2/3 季") || tt.HasText("第 1/1 季") {
		t.Fatal(tt.Texts())
	}
	a.hg.feedNav = time.Time{}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	waitUntil(t, a, tt, "second season again", func() bool { return tt.HasText("第 2/3 季") })
	tt.Key(ui.Shift, ui.KeyE)
	tt.Frame()
	if !tt.HasText("第 1/3 季") || tt.HasText("第 2/3 季") {
		t.Fatal(tt.Texts())
	}
}

// 刷剧 (#47) plays a random drama from 发现 at once; ↓ and the wheel play
// another one, ↑ the one before, and Back leaves for the root it came from.
func TestHGFeedSwipesDramas(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, _ string) (hg.Page[hg.Series], error) {
			if channel != "推荐" {
				return hg.Page[hg.Series]{}, nil
			}
			return hg.Page[hg.Series]{Items: []hg.Series{
				{ID: "s1", Title: "逆袭龙王"}, {ID: "s2", Title: "太奶奶驾到"}, {ID: "s3", Title: "闪婚总裁"},
			}}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: id + "-1", Index: 1}, {ID: id + "-2", Index: 2}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	if err := tt.Click("刷剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	playing := func() string {
		if hp := a.hg.player; hp != nil && hp.feed && a.hgPlaying() && len(hp.episodes) > 0 {
			return hp.series.ID
		}
		return ""
	}
	waitUntil(t, a, tt, "a drama playing in 刷剧", func() bool { return playing() != "" })
	first := playing()
	if !tt.HasText("滚动或 ↑↓") || !tt.HasText("换一部") {
		t.Fatalf("刷剧 does not say how to move on: %q", tt.Texts())
	}

	tt.Key(0, ui.KeyDown)
	tt.Frame()
	waitUntil(t, a, tt, "another drama after ↓", func() bool { return playing() != "" && playing() != first })
	second := playing()
	if a.hg.player.epIdx != 0 {
		t.Fatalf("↓ moved to episode %d of %s; want another drama from its first episode", a.hg.player.epIdx, second)
	}

	a.hg.feedNav = a.hg.feedNav.Add(-time.Second) // past the wheel's debounce
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	waitUntil(t, a, tt, "the drama before after ↑", func() bool { return playing() == first })

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.hg.root != hgRootDiscover || a.hg.top() != nil || a.hg.player != nil {
		t.Fatalf("Back from 刷剧: root %v, page %+v", a.hg.root, a.hg.top())
	}
}

// 刷剧 (#62) stays in 网页全屏 from one drama to the next; its 选集 panel does
// not open by itself on each drama, but stays as the user left it; and set to
// 漫剧 it plays only 漫剧, at once and after, kept for the next launch.
func TestHGFeedKeepsScreenPanelAndScope(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, _ string) (hg.Page[hg.Series], error) {
			switch channel {
			case "推荐":
				return hg.Page[hg.Series]{Items: []hg.Series{{ID: "s1", Title: "逆袭龙王"}, {ID: "s2", Title: "太奶奶驾到"}, {ID: "s3", Title: "闪婚总裁"}}}, nil
			case "漫剧":
				return hg.Page[hg.Series]{Items: []hg.Series{{ID: "m1", Title: "修仙漫"}, {ID: "m2", Title: "重生漫"}, {ID: "m3", Title: "系统漫"}}}, nil
			}
			return hg.Page[hg.Series]{}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: id + "-1", Index: 1}, {ID: id + "-2", Index: 2}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	if err := tt.Click("刷剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	playing := func() string {
		if hp := a.hg.player; hp != nil && hp.feed && a.hgPlaying() && len(hp.episodes) > 0 {
			return hp.series.ID
		}
		return ""
	}
	next := func(what string) string {
		t.Helper()
		before := playing()
		a.hg.feedNav = time.Time{} // past the wheel's debounce
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		waitUntil(t, a, tt, what, func() bool { return playing() != "" && playing() != before })
		return playing()
	}
	waitUntil(t, a, tt, "a drama playing in 刷剧", func() bool { return playing() != "" })
	if a.hg.player.drawerOpen {
		t.Fatal("刷剧 opened 选集 by itself")
	}

	a.toggleTheater()
	next("another drama in 网页全屏")
	if !a.theater || a.hg.player.drawerOpen {
		t.Fatalf("after ↓: 网页全屏 %v, 选集 open %v", a.theater, a.hg.player.drawerOpen)
	}
	a.hg.player.drawerOpen, a.hg.player.drawerTab = true, hgDrawerTabEpisodes // as its 选集 chip opens it
	next("another drama with 选集 open")
	if hp := a.hg.player; !a.theater || !hp.drawerOpen || hp.drawerTab != hgDrawerTabEpisodes {
		t.Fatalf("after ↓ with 选集 open: 网页全屏 %v, open %v tab %d", a.theater, hp.drawerOpen, hp.drawerTab)
	}

	tt.Move(400, 200) // the top bar shows
	tt.Frame()
	if err := tt.Click("刷剧范围：漫剧"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	isComic := func() bool { return len(playing()) > 0 && playing()[0] == 'm' }
	waitUntil(t, a, tt, "a 漫剧 at once", isComic)
	for range 2 {
		if next("the next 漫剧"); !isComic() {
			t.Fatalf("刷剧 set to 漫剧 played %s", playing())
		}
	}
	if a.current().HGFeedScope != "漫剧" {
		t.Fatalf("saved scope %q", a.current().HGFeedScope)
	}
}

// 刷剧 set to 换一集 (#62): the wheel and ↑/↓ go through a drama's episodes,
// past its last to the next drama and before its first back to the one
// before; the choice is kept for the next launch.
func TestHGFeedSwipesEpisodes(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, _ string) (hg.Page[hg.Series], error) {
			if channel != "推荐" {
				return hg.Page[hg.Series]{}, nil
			}
			return hg.Page[hg.Series]{Items: []hg.Series{{ID: "s1", Title: "逆袭龙王"}, {ID: "s2", Title: "太奶奶驾到"}, {ID: "s3", Title: "闪婚总裁"}}}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: id + "-1", Index: 1}, {ID: id + "-2", Index: 2}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootFeed)
	tt.Frame()
	at := func() string {
		if hp := a.hg.player; hp != nil && hp.feed && a.hgPlaying() && len(hp.episodes) > 0 {
			return fmt.Sprintf("%s#%d", hp.series.ID, hp.epIdx)
		}
		return ""
	}
	waitUntil(t, a, tt, "a drama playing in 刷剧", func() bool { return at() != "" })
	tt.Move(400, 200) // the top bar shows
	tt.Frame()
	if err := tt.Click("刷剧下滑：换一集"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	swipe := func(key ui.Key, what string, want func(before, now string) bool) string {
		t.Helper()
		before := at()
		a.hg.feedNav, a.hg.player.lastNav = time.Time{}, time.Time{} // past the debounces
		tt.Key(0, key)
		tt.Frame()
		waitUntil(t, a, tt, what, func() bool { return at() != "" && at() != before })
		if !want(before, at()) {
			t.Fatalf("%s: %s, then %s", what, before, at())
		}
		return at()
	}
	drama := func(s string) string { return s[:2] }
	first := at()
	swipe(ui.KeyDown, "the next episode", func(b, n string) bool { return drama(n) == drama(b) && n[3:] == "1" })
	swipe(ui.KeyDown, "past the last episode, the next drama", func(b, n string) bool { return drama(n) != drama(b) && n[3:] == "0" })
	swipe(ui.KeyUp, "before the first episode, the drama before", func(b, n string) bool { return drama(n) == drama(first) })
	if !a.current().HGFeedEpisodes {
		t.Fatal("换一集 not kept")
	}
}

// 看完整 (#251) leaves 刷剧 for the drama's 详情, where any episode plays and
// ↓ no longer moves to another drama; Back comes back to 刷剧 on that drama.
func TestHGFeedWatchWholeOpensDetailAndComesBack(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, _ string) (hg.Page[hg.Series], error) {
			if channel != "推荐" {
				return hg.Page[hg.Series]{}, nil
			}
			return hg.Page[hg.Series]{Items: []hg.Series{{ID: "s1", Title: "逆袭龙王"}, {ID: "s2", Title: "太奶奶驾到"}, {ID: "s3", Title: "闪婚总裁"}}}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: id + "-1", Index: 1}, {ID: id + "-2", Index: 2}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	if err := tt.Click("刷剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	playing := func() string {
		if hp := a.hg.player; hp != nil && hp.feed && a.hgPlaying() && len(hp.episodes) > 0 {
			return hp.series.ID
		}
		return ""
	}
	waitUntil(t, a, tt, "a drama playing in 刷剧", func() bool { return playing() != "" })
	drama := playing()

	tt.Move(400, 200) // the top bar shows
	tt.Frame()
	if err := tt.Click("看完整"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	if top := a.hg.top(); top == nil || top.kind != hgPageDetail || top.seriesID != drama || a.hg.player != nil {
		t.Fatalf("看完整 on %s: page %+v, player %v", drama, top, a.hg.player != nil)
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	waitUntil(t, a, tt, "刷剧 on the same drama after Back", func() bool { return playing() == drama })
	if a.hg.root != hgRootFeed {
		t.Fatalf("Back from 看完整 left 刷剧 for root %v", a.hg.root)
	}
}
