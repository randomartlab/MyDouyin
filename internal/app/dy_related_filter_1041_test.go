package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// relatedSet is a page of 相关推荐 with one video of each kind a filter
// judges: landscape, portrait, a live room sized landscape, one of no
// known size, and an ad and one of few likes, neither sized, which only
// 推荐's rules leave out.
func relatedSet() []dy.Video {
	mk := func(id string, w, h int, edit func(*dy.Video)) dy.Video {
		return dyRuleVideo(id, func(v *dy.Video) {
			v.Desc, v.W, v.H = "相关 "+id, w, h
			if edit != nil {
				edit(v)
			}
		})
	}
	return []dy.Video{
		mk("宽", 1920, 1080, nil),
		mk("竖", 1080, 1920, nil),
		mk("直播", 1920, 1080, func(v *dy.Video) { v.Live = &dy.Live{RoomID: "r"} }),
		mk("无尺寸", 0, 0, nil),
		mk("广告", 0, 0, func(v *dy.Video) { v.Ad = true }),
		mk("低赞", 0, 0, func(v *dy.Video) { v.Likes = 10 }),
	}
}

var relatedNames = []string{"宽", "竖", "直播", "无尺寸", "广告", "低赞"}

// relatedShownNames is which of relatedSet show, by has.
func relatedShownNames(has func(string) bool) []string {
	var got []string
	for _, n := range relatedNames {
		if has("相关 " + n) {
			got = append(got, n)
		}
	}
	return got
}

// relatedPanel is 相关推荐 in the panel beside a w×h video, with 跳过广告带货 on.
// It draws outside view, whose palette parallel tests set, so a test using
// it does not run in parallel.
func relatedPanel(rules dyFilter, w, h int, live bool) (*app, *sheet, *ui.Tester) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, skipAds: true, posted: make(chan func(), 16)})
	a.dyf.rules = rules
	sh := &sheet{done: true, tab: sheetTabRelated, v: dy.Video{ID: "v", W: w, H: h}}
	if live {
		sh.v.Live = &dy.Live{RoomID: "playing"}
	}
	sh.rel = &sheetFeed{done: true, items: relatedSet()}
	tt := ui.NewTester(func(c *ui.Context) { a.commentPanel(c, sh, sideW(1100)) }, 1100, 900)
	return a, sh, tt
}

// Off, as by default, 相关推荐 shows every video it loaded, in the panel and
// in 三栏's left column alike, though 推荐 has rules and shapes of its own.
func TestRelatedFilterOffByDefault1041(t *testing.T) {
	feedRules := dyFilter{MinLikes: 1000, FeedOrient: dyOrientNoLandscape, PicksOrient: dyOrientNoPortrait}
	for _, size := range [][2]int{{1920, 1080}, {1080, 1920}} {
		_, _, tt := relatedPanel(feedRules, size[0], size[1], false)
		if got := relatedShownNames(tt.HasText); !slices.Equal(got, relatedNames) {
			t.Fatalf("panel beside %v: %v", size, got)
		}
	}
	e := newThreeColEnv(t, true, 1600, 900, portrait916)
	e.a.skipAds, e.a.dyf.rules = true, feedRules
	e.a.sheet.rel = &sheetFeed{done: true, items: relatedSet()}
	e.settle()
	if got := relatedShownNames(func(s string) bool { return e.leftOfPicture(t, s) }); !slices.Equal(got, relatedNames) {
		t.Fatalf("left column: %v; texts %q", got, e.tt.Texts())
	}
}

// 三栏's left column with 过滤横屏 and 推荐's rules on shows only what is
// not landscape, an ad or of few likes; the panel's own choices do not
// reach it. A choice changed shows at once, the videos loaded kept, and a
// video pressed plays in a list of what showed.
func TestRelatedFilterThreeCol1041(t *testing.T) {
	t.Parallel()
	e := newThreeColEnv(t, true, 1600, 900, portrait916)
	e.a.skipAds = true
	e.a.dyf.rules = dyFilter{MinLikes: 1000, Related: dyRelatedFilter{
		ThreeColRules: true, ThreeColOrient: dyOrientNoLandscape,
		SheetOnPortrait: dyOrientNoPortrait, SheetOnLandscape: dyOrientNoPortrait,
	}}
	sh := e.a.sheet
	sh.rel = &sheetFeed{done: true, items: relatedSet()}
	e.settle()
	left := func() []string {
		return relatedShownNames(func(s string) bool { return e.leftOfPicture(t, s) })
	}
	if got, want := left(), []string{"竖", "直播", "无尺寸"}; !slices.Equal(got, want) {
		t.Fatalf("left column: %v, want %v; texts %q", got, want, e.tt.Texts())
	}

	f := e.a.dyf.rules
	f.Related.ThreeColOrient, f.Related.ThreeColRules = dyOrientNoPortrait, false
	e.a.setDyFilter(f)
	e.settle()
	if got, want := left(), []string{"宽", "直播", "无尺寸", "广告", "低赞"}; !slices.Equal(got, want) || len(sh.rel.items) != len(relatedNames) {
		t.Fatalf("after 过滤竖屏, rules off: %v, want %v; %d loaded", got, want, len(sh.rel.items))
	}

	f.Related.ThreeColOrient, f.Related.ThreeColRules = dyOrientNoLandscape, true
	e.a.setDyFilter(f)
	e.settle()
	if err := e.tt.Click("相关 无尺寸"); err != nil {
		t.Fatalf("%v: %q", err, e.tt.Texts())
	}
	e.settle()
	p := e.a.cur()
	if got := fmt.Sprint(pageIDs(p)); p.title != "相关推荐" || got != "[竖 直播 无尺寸]" || p.list[p.idx].v.ID != "无尺寸" {
		t.Fatalf("played %q %s at %d", p.title, got, p.idx)
	}
	if p.related == nil || !p.related.left {
		t.Fatalf("played page's spot %+v", p.related)
	}
}

// The panel beside the player takes the choice for the shape playing: a
// landscape video's, a portrait one's, and none beside a live room or a
// video of no known size; 推荐's rules apply there only when asked.
func TestRelatedFilterSheetByPlayingShape1041(t *testing.T) {
	related := dyRelatedFilter{SheetOnLandscape: dyOrientNoPortrait, SheetOnPortrait: dyOrientNoLandscape, ThreeColOrient: dyOrientNoPortrait, ThreeColRules: true}
	rules := dyFilter{MinLikes: 1000, Related: related}
	for _, c := range []struct {
		name string
		w, h int
		live bool
		want []string
	}{
		{"landscape", 1920, 1080, false, []string{"宽", "直播", "无尺寸", "广告", "低赞"}},
		{"portrait", 1080, 1920, false, []string{"竖", "直播", "无尺寸", "广告", "低赞"}},
		{"square", 1080, 1080, false, relatedNames},
		{"no size", 0, 0, false, relatedNames},
		{"live", 1920, 1080, true, relatedNames},
	} {
		_, _, tt := relatedPanel(rules, c.w, c.h, c.live)
		if got := relatedShownNames(tt.HasText); !slices.Equal(got, c.want) {
			t.Fatalf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	rules.Related.SheetRules = true
	_, _, tt := relatedPanel(rules, 1080, 1920, false)
	if got, want := relatedShownNames(tt.HasText), []string{"竖", "直播", "无尺寸"}; !slices.Equal(got, want) {
		t.Fatalf("portrait with 推荐's rules: %v, want %v", got, want)
	}
	// A portrait picture as its player decoded it, Douyin having given no size.
	a, sh, tt := relatedPanel(dyFilter{Related: related}, 0, 0, false)
	vp, err := ui.NewVideoPlayer(sizedFrames{90, 160})
	if err != nil {
		t.Fatal(err)
	}
	a.feed.list[0] = &slot{v: sh.v, vp: vp}
	tt.Frame()
	if got, want := relatedShownNames(tt.HasText), []string{"竖", "直播", "无尺寸", "广告", "低赞"}; !slices.Equal(got, want) {
		t.Fatalf("decoded portrait: %v, want %v", got, want)
	}
}

// relatedBatches is a pager of 12 portrait videos a page, counting its pages.
func relatedBatches(fetches *atomic.Int32) dy.Pager[dy.Video] {
	return func() ([]dy.Video, error) {
		n := fetches.Add(1)
		vs := make([]dy.Video, 12)
		for i := range vs {
			vs[i] = dyShapedVideo(fmt.Sprintf("t-%d-%d", n, i), 1080, 1920)
		}
		return vs, nil
	}
}

// Pages of 相关推荐 the filter empties load on their own until 连续过滤暂停上限
// videos in a row are left out, then stop and say why, keeping what came;
// the filter lifted, they show. A page played from it stops the same way.
func TestRelatedFilterSkipCap1041(t *testing.T) {
	var fetches atomic.Int32
	a, sh, tt := relatedPanel(dyFilter{Related: dyRelatedFilter{SheetOnLandscape: dyOrientNoPortrait}}, 1920, 1080, false)
	sh.rel = &sheetFeed{next: relatedBatches(&fetches)}
	a.moreFeed(sh, sheetTabRelated)
	for range 40 {
		for len(a.posted) > 0 {
			(<-a.posted)()
		}
		tt.Frame()
		tt.Advance(autoLoadDwell)
	}
	if got := fetches.Load(); got != 3 || len(sh.rel.items) != 36 {
		t.Fatalf("fetched %d pages, %d loaded; want 3 and 36", got, len(sh.rel.items))
	}
	if !tt.HasText(relatedPaused) {
		t.Fatalf("no pause shown: %q", tt.Texts())
	}
	a.setDyFilter(dyFilter{})
	tt.Frame()
	if !tt.HasText("视频 t-1-0") || tt.HasText(relatedPaused) {
		t.Fatalf("filter lifted: %q", tt.Texts())
	}

	var played atomic.Int32
	a, sh, _ = relatedPanel(dyFilter{Related: dyRelatedFilter{SheetOnLandscape: dyOrientNoPortrait}}, 1920, 1080, false)
	sh.rel = &sheetFeed{items: []dy.Video{dyShapedVideo("w0", 1920, 1080)}, next: relatedBatches(&played)}
	a.playSheetVideo(sh, sheetTabRelated, 0)
	p := a.cur()
	a.more(p)
	waitPosted(t, a, func() bool { return p.msg != "" && !p.fetching })
	if got := played.Load(); got != 3 || len(p.list) != 1 || p.msg != "连续过滤条数过多，已暂停自动跳过，请检查推荐流过滤规则" {
		t.Fatalf("played page: %d pages, %d videos, msg %q", got, len(p.list), p.msg)
	}
}

// The choices, picked in 设置, are kept in settings.json's douyinFilter
// under related and read back; none picked, related is not written, and
// 全部清空 turns them all off.
func TestRelatedFilterPersistAndClear1041(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a, tt := dyFilterSettingsTester(t, stub("推荐", 1), file)
	readRelated := func() (map[string]any, bool) {
		t.Helper()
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
		r, ok := saved.DouyinFilter["related"].(map[string]any)
		return r, ok
	}
	a.dyf.rules.Commerce = true
	if r, ok := readRelated(); ok {
		t.Fatalf("related written with none picked: %v", r)
	}

	clickScrolled(t, tt, "三栏左侧相关推荐沿用推荐过滤开关")
	tt.Frame()
	clickScrolled(t, tt, "三栏左侧相关推荐画幅选择")
	tt.Frame()
	clickScrolled(t, tt, "过滤横屏（仅看竖屏）")
	tt.Frame()
	clickScrolled(t, tt, "播放页相关推荐沿用推荐过滤开关")
	tt.Frame()
	clickScrolled(t, tt, "播放横屏视频时相关推荐画幅选择")
	tt.Frame()
	clickScrolled(t, tt, "过滤竖屏（仅看横屏）")
	tt.Frame()
	want := dyRelatedFilter{ThreeColRules: true, ThreeColOrient: dyOrientNoLandscape, SheetRules: true, SheetOnLandscape: dyOrientNoPortrait}
	if got := a.dyf.rules.Related; got != want {
		t.Fatalf("picked %+v, want %+v", got, want)
	}
	if !tt.HasText("已开启 4 项") {
		t.Fatalf("pill: %q", tt.Texts())
	}
	r, ok := readRelated()
	if !ok || r["threeColRules"] != true || r["threeColOrient"] != "noLandscape" || r["sheetRules"] != true || r["sheetOnLandscape"] != "noPortrait" || len(r) != 4 {
		t.Fatalf("settings.json related %v", r)
	}
	again := &app{}
	again.loadSettings(file)
	if got := again.dyf.rules.Related; got != want {
		t.Fatalf("read back %+v", got)
	}

	clickScrolled(t, tt, "全部清空")
	tt.Frame()
	if r := a.dyf.rules; !r.equal(dyFilter{Commerce: true}) || r.Related != (dyRelatedFilter{}) {
		t.Fatalf("after 全部清空: %+v", r)
	}
	if r, ok := readRelated(); ok {
		t.Fatalf("related kept after 全部清空: %v", r)
	}

	if err := os.WriteFile(file, []byte(`{"douyinFilter":{"related":{"sheetOnPortrait":"tilted","threeColOrient":"noPortrait"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	edited := &app{}
	edited.loadSettings(file)
	if got := edited.dyf.rules.Related; got != (dyRelatedFilter{ThreeColOrient: dyOrientNoPortrait}) {
		t.Fatalf("hand-edited read as %+v", got)
	}
}
