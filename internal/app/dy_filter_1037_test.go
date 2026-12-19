package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"douyin/internal/dy"
)

// dyShapedVideo is a video w×h, 0×0 for one Douyin gave no size.
func dyShapedVideo(id string, w, h int) dy.Video {
	return dyRuleVideo(id, func(v *dy.Video) { v.W, v.H = w, h })
}

// dyShapedSet is one video of each shape a list can hold: landscape,
// portrait, square, of no known size, and a live room sized landscape.
func dyShapedSet() []dy.Video {
	return []dy.Video{
		dyShapedVideo("wide", 1920, 1080),
		dyShapedVideo("tall", 1080, 1920),
		dyShapedVideo("square", 1080, 1080),
		dyShapedVideo("nosize", 0, 0),
		dyShapedVideo("halfsize", 1920, 0),
		dyRuleVideo("live", func(v *dy.Video) { v.W, v.H, v.Live = 1920, 1080, &dy.Live{RoomID: "r"} }),
	}
}

func dyShapedPage(title string) *page {
	p := &page{title: title, done: true}
	for _, v := range dyShapedSet() {
		p.list = append(p.list, &slot{v: v})
	}
	return p
}

func pageIDs(p *page) []string {
	ids := make([]string, len(p.list))
	for i, s := range p.list {
		ids[i] = s.v.ID
	}
	return ids
}

// 推荐画幅过滤 and 精选画幅过滤, picked in 设置, each leave their own list's
// shape out at once and touch nothing else: 过滤横屏 in 推荐 keeps 精选's
// landscape videos, 过滤竖屏 in 精选 (and its category tabs) keeps 推荐's
// portrait ones; live rooms, square videos and those of no known size stay.
func TestDyFilterOrientSettings1037(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	feed := dyShapedPage("推荐")
	a, tt := dyFilterSettingsTester(t, feed, file)
	a.picks = dyShapedPage("精选")
	a.picks.grid = true
	tab := dyShapedPage("精选 · 游戏")
	tab.grid = true
	a.tabPages = map[int]*page{0: a.picks, 7: tab}
	all := fmt.Sprint(pageIDs(feed))

	clickScrolled(t, tt, "推荐画幅过滤选择")
	tt.Frame()
	clickScrolled(t, tt, "过滤横屏（仅看竖屏）")
	tt.Frame()
	if got := a.dyf.rules.FeedOrient; got != dyOrientNoLandscape {
		t.Fatalf("FeedOrient %q", got)
	}
	if got, want := fmt.Sprint(pageIDs(feed)), "[tall square nosize halfsize live]"; got != want {
		t.Fatalf("推荐 after 过滤横屏: %s, want %s", got, want)
	}
	if got := fmt.Sprint(pageIDs(a.picks)); got != all {
		t.Fatalf("精选 changed by 推荐's filter: %s", got)
	}

	clickScrolled(t, tt, "精选画幅过滤选择")
	tt.Frame()
	clickScrolled(t, tt, "过滤竖屏（仅看横屏）")
	tt.Frame()
	if got := a.dyf.rules.PicksOrient; got != dyOrientNoPortrait {
		t.Fatalf("PicksOrient %q", got)
	}
	for _, p := range []*page{a.picks, tab} {
		if got, want := fmt.Sprint(pageIDs(p)), "[wide square nosize halfsize live]"; got != want {
			t.Fatalf("%s after 过滤竖屏: %s, want %s", p.title, got, want)
		}
	}
	if got, want := fmt.Sprint(pageIDs(feed)), "[tall square nosize halfsize live]"; got != want {
		t.Fatalf("推荐 changed by 精选's filter: %s", got)
	}
	if !tt.HasText("已开启 2 项") {
		t.Fatalf("pill: %q", tt.Texts())
	}
}

// Videos loaded after the choice go through it too: 推荐 as one video at a
// time and as its grid, 精选 and a category tab of it, each by its own
// choice; an author's works keep every shape.
func TestDyFilterOrientLoads1037(t *testing.T) {
	t.Parallel()
	load := func(a *app, p *page) []string {
		t.Helper()
		p.done, p.list = false, nil
		p.next = func() ([]dy.Video, error) {
			p.next = func() ([]dy.Video, error) { return nil, nil }
			return dyShapedSet(), nil
		}
		a.more(p)
		waitPosted(t, a, func() bool { return !p.fetching && len(p.list) > 0 })
		return pageIDs(p)
	}
	for _, c := range []struct {
		name        string
		feed, picks dyOrient
		grid        bool
		wantFeed    string
		wantPicks   string
	}{
		{"off", dyOrientAny, dyOrientAny, false, "[wide tall square nosize halfsize live]", "[wide tall square nosize halfsize live]"},
		{"stream 过滤横屏", dyOrientNoLandscape, dyOrientAny, false, "[tall square nosize halfsize live]", "[wide tall square nosize halfsize live]"},
		{"grid 过滤竖屏", dyOrientNoPortrait, dyOrientAny, true, "[wide square nosize halfsize live]", "[wide tall square nosize halfsize live]"},
		{"精选 过滤横屏", dyOrientAny, dyOrientNoLandscape, false, "[wide tall square nosize halfsize live]", "[tall square nosize halfsize live]"},
		{"精选 过滤竖屏, grid 过滤横屏", dyOrientNoLandscape, dyOrientNoPortrait, true, "[tall square nosize halfsize live]", "[wide square nosize halfsize live]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := withRoots(&app{pages: []*page{{title: "推荐"}}, posted: make(chan func(), 16)})
			a.dyf.rules = dyFilter{FeedOrient: c.feed, PicksOrient: c.picks}
			a.feed.grid = c.grid
			tab := &page{title: "精选 · 游戏", grid: true}
			a.tabPages = map[int]*page{7: tab}
			if got := fmt.Sprint(load(a, a.feed)); got != c.wantFeed {
				t.Fatalf("推荐: %s, want %s", got, c.wantFeed)
			}
			for _, p := range []*page{a.picks, tab} {
				if got := fmt.Sprint(load(a, p)); got != c.wantPicks {
					t.Fatalf("%s: %s, want %s", p.title, got, c.wantPicks)
				}
			}
			author := &page{title: "作者", authorID: "u1"}
			if got, want := fmt.Sprint(load(a, author)), "[wide tall square nosize halfsize live]"; got != want {
				t.Fatalf("author's works: %s", got)
			}
		})
	}
}

// A shape filter that leaves out every video fetched stops 推荐 and 精选
// fetching on their own after 连续过滤暂停上限 of them, and says why.
func TestDyFilterOrientSkipCap1037(t *testing.T) {
	t.Parallel()
	const batch = 12
	for _, inPicks := range []bool{false, true} {
		var fetches atomic.Int32
		next := func() ([]dy.Video, error) {
			n := fetches.Add(1)
			vs := make([]dy.Video, batch)
			for i := range vs {
				vs[i] = dyShapedVideo(fmt.Sprintf("w-%d-%d", n, i), 1280, 720)
			}
			return vs, nil
		}
		a := withRoots(&app{pages: []*page{{title: "推荐"}}, posted: make(chan func(), 16)})
		a.dyf.rules = dyFilter{SkipCap: 10, FeedOrient: dyOrientNoLandscape, PicksOrient: dyOrientNoLandscape}
		p := a.feed
		if inPicks {
			p = a.picks
			p.list, p.done = nil, false
			a.pages = []*page{p}
		}
		p.next = next
		a.more(p)
		waitPosted(t, a, func() bool { return p.msg != "" && !p.fetching })
		if got := fetches.Load(); got != 1 {
			t.Fatalf("%s: fetched %d batches, want 1", p.title, got)
		}
		if p.msg != "连续过滤条数过多，已暂停自动跳过，请检查推荐流过滤规则" || len(p.list) != 0 {
			t.Fatalf("%s: msg %q, %d items", p.title, p.msg, len(p.list))
		}
		a.more(p)
		if p.fetching {
			t.Fatalf("%s: fetched again after stopping", p.title)
		}
	}
}

// Both choices are kept in settings.json's douyinFilter and read back, a
// value edited in by hand reads as 全部, and 全部清空 sets both back to 全部.
func TestDyFilterOrientPersistAndClear1037(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a, tt := dyFilterSettingsTester(t, stub("推荐", 1), file)
	a.setDyFilter(dyFilter{Commerce: true, FeedOrient: dyOrientNoLandscape, PicksOrient: dyOrientNoPortrait})
	flushTestSettings(t, a)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		DouyinFilter map[string]any `json:"douyinFilter"`
	}
	if err := json.Unmarshal(b, &saved); err != nil {
		t.Fatal(err)
	}
	if f := saved.DouyinFilter; f["feedOrient"] != "noLandscape" || f["picksOrient"] != "noPortrait" {
		t.Fatalf("settings.json douyinFilter %v", f)
	}
	again := &app{}
	again.loadSettings(file)
	if r := again.dyf.rules; r.FeedOrient != dyOrientNoLandscape || r.PicksOrient != dyOrientNoPortrait {
		t.Fatalf("read back %+v", r)
	}

	tt.Frame()
	clickScrolled(t, tt, "全部清空")
	tt.Frame()
	if r := a.dyf.rules; !r.equal(dyFilter{Commerce: true}) {
		t.Fatalf("after 全部清空: %+v", r)
	}
	if !tt.HasText("全部（默认）") {
		t.Fatalf("choices after 全部清空: %q", tt.Texts())
	}

	if err := os.WriteFile(file, []byte(`{"douyinFilter":{"feedOrient":"sideways","picksOrient":"noPortrait"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	edited := &app{}
	edited.loadSettings(file)
	if r := edited.dyf.rules; r.FeedOrient != dyOrientAny || r.PicksOrient != dyOrientNoPortrait {
		t.Fatalf("hand-edited read as %+v", r)
	}
}
