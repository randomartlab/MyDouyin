package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/dy"
)

func dyRuleVideo(id string, edit func(*dy.Video)) dy.Video {
	v := testNormalVideo(id, "视频 "+id)
	v.AuthorID, v.AuthorUID, v.Likes = "sec-"+id, "uid-"+id, 5000
	if edit != nil {
		edit(&v)
	}
	return v
}

// A settings.json of before #909 with skipAds on keeps skipping only what
// Douyin marks an ad; 增强过滤, picked in 设置, skips 带货 too, and is kept.
func TestDyFilterLegacySkipAdsStaysHardAdsOnly(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"autoNext":true,"skipAds":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	feed := stub("推荐", 3)
	feed.list[0].v = dyRuleVideo("plain", nil)
	feed.list[1].v = dyRuleVideo("cart", func(v *dy.Video) { v.Commerce = true })
	feed.list[2].v = dyRuleVideo("ad", func(v *dy.Video) { v.Ad = true })
	a := withRoots(&app{pages: []*page{feed}})
	a.loadSettings(file)
	if !a.skipAds || len(feed.list) != 2 || feed.list[1].v.ID != "cart" {
		t.Fatalf("legacy skipAds: on %v, 推荐 %d items", a.skipAds, len(feed.list))
	}

	tt := newTester(a)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	a.settingsQuery = "广告过滤强度"
	tt.Frame()
	if err := tt.Click("增强过滤"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	if len(feed.list) != 1 || feed.list[0].v.ID != "plain" {
		t.Fatalf("增强过滤 left %d items", len(feed.list))
	}
	flushTestSettings(t, a)
	if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), `"skipCommerce": true`) || !strings.Contains(string(b), `"skipAds": true`) {
		t.Fatalf("settings.json: %s, %v", b, err)
	}
	again := &app{}
	again.loadSettings(file)
	if !again.skipAds || !again.dyf.rules.Commerce {
		t.Fatalf("reloaded skipAds %v commerce %v", again.skipAds, again.dyf.rules.Commerce)
	}

	// Without skipAds, 增强过滤 kept from before skips nothing.
	if err := os.WriteFile(file, []byte(`{"douyinFilter":{"skipCommerce":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	off := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	off.loadSettings(file)
	if skip, _ := off.shouldFilterDouyinVideo(off.feed, dyRuleVideo("cart", func(v *dy.Video) { v.Commerce = true })); skip {
		t.Fatal("skipped 带货 with 跳过广告带货 off")
	}
}

// Ads leave 精选 only when 同时作用于精选页 is on; the rules of 推荐流过滤与屏蔽
// stay in 推荐, and an author's works, 喜欢 or history keep everything.
func TestDyFilterScope(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, skipAds: true})
	a.dyf.rules = dyFilter{Commerce: true, Keywords: []string{"广告位"}}
	tab := &page{title: "精选 · 游戏", grid: true}
	a.tabPages = map[int]*page{7: tab}
	overPicks := &page{title: "精选", from: a.picks}
	author := &page{title: "作者", authorID: "u1"}
	liked := &page{title: "喜欢"}
	cart := dyRuleVideo("cart", func(v *dy.Video) { v.Commerce = true })
	word := dyRuleVideo("word", func(v *dy.Video) { v.Desc = "看这个广告位" })

	check := func(p *page, v dy.Video, want bool) {
		t.Helper()
		if got, why := a.shouldFilterDouyinVideo(p, v); got != want {
			t.Fatalf("%s %s: skip %v (%s), want %v", p.title, v.ID, got, why, want)
		}
	}
	check(a.feed, cart, true)
	check(a.feed, word, true)
	check(a.picks, cart, false)
	a.dyf.rules.AdsInPicks = true
	for _, p := range []*page{a.picks, tab, overPicks} {
		check(p, cart, true)
		check(p, word, false)
	}
	for _, p := range []*page{author, liked} {
		check(p, cart, false)
		check(p, word, false)
	}
}

// Each rule leaves out what breaks it and nothing else: a live room has no
// likes or length, a 图文 post no length, and missing likes are not few.
func TestDyFilterRules(t *testing.T) {
	t.Parallel()
	f := dyFilter{
		MinLikes: 1000, MinSeconds: 10, MaxSeconds: 60,
		Keywords:       []string{"#Rich", "开箱"},
		BlockedAuthors: []dyBlockedAuthor{{SecUID: "sec-bad"}, {UID: "uid-old"}},
	}
	cases := []struct {
		v    dy.Video
		want string
	}{
		{dyRuleVideo("ok", nil), ""},
		{dyRuleVideo("few", func(v *dy.Video) { v.Likes = 999 }), dySkipLikes},
		{dyRuleVideo("unknown likes", func(v *dy.Video) { v.Likes = 0 }), ""},
		{dyRuleVideo("short", func(v *dy.Video) { v.Duration = 9 * time.Second }), dySkipDuration},
		{dyRuleVideo("long", func(v *dy.Video) { v.Duration = 61 * time.Second }), dySkipDuration},
		{dyRuleVideo("album", func(v *dy.Video) {
			v.Duration = 3 * time.Second
			v.Album = &dy.PhotoAlbum{Photos: []dy.Photo{{URL: "u"}}}
		}), ""},
		{dyRuleVideo("tag", func(v *dy.Video) { v.Desc = "今天 #richlife" }), dySkipKeyword},
		{dyRuleVideo("word", func(v *dy.Video) { v.Desc = "新品开箱" }), dySkipKeyword},
		{dyRuleVideo("sec", func(v *dy.Video) { v.AuthorID = "sec-bad" }), dySkipAuthor},
		{dyRuleVideo("uid", func(v *dy.Video) { v.AuthorUID = "uid-old" }), dySkipAuthor},
		{dyRuleVideo("live", func(v *dy.Video) { v.Live, v.Likes, v.Duration = &dy.Live{RoomID: "r"}, 0, 0 }), ""},
	}
	for _, c := range cases {
		if got := f.reject(c.v); got != c.want {
			t.Errorf("%s: %q, want %q", c.v.ID, got, c.want)
		}
	}
	if got := (dyFilter{}).reject(cases[1].v); got != "" {
		t.Fatalf("zero filter rejected: %q", got)
	}
}

// 屏蔽该作者 in 更多 hides the author's video playing in 推荐 at once, goes on
// to the next, and is kept; 设置 lists them and takes them off again.
func TestDyBlockAuthorFromMoreMenu(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	feed := stub("推荐", 3)
	feed.list[0].v = dyRuleVideo("a1", func(v *dy.Video) { v.Author, v.AuthorID = "烦人作者", "sec-x" })
	feed.list[1].v = dyRuleVideo("a2", func(v *dy.Video) { v.Author, v.AuthorID = "烦人作者", "sec-x" })
	feed.list[2].v = dyRuleVideo("next", func(v *dy.Video) { v.Desc = "下一条视频" })
	for _, s := range feed.list {
		ready(t, s)
	}
	a := withRoots(&app{pages: []*page{feed}})
	a.loadSettings(file)
	tt := newTester(a)
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("屏蔽该作者"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	if len(feed.list) != 1 || feed.idx != 0 || feed.list[0].v.ID != "next" {
		t.Fatalf("after blocking: %d items, idx %d", len(feed.list), feed.idx)
	}
	if !tt.HasText("已屏蔽作者：烦人作者") {
		t.Fatalf("no toast: %q", tt.Texts())
	}
	flushTestSettings(t, a)
	if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), `"secUid": "sec-x"`) {
		t.Fatalf("settings.json: %s, %v", b, err)
	}

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	a.settingsQuery = "推荐流过滤与屏蔽"
	tt.Frame()
	if err := tt.Click("推荐流过滤与屏蔽"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("已屏蔽作者 (1)") {
		t.Fatalf("settings: %q", tt.Texts())
	}
	if err := tt.Click("移除 烦人作者"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	if len(a.dyf.rules.BlockedAuthors) != 0 {
		t.Fatalf("still blocked: %+v", a.dyf.rules.BlockedAuthors)
	}
}

// When the rules leave out dyDefaultSkipCap videos in a row, 推荐 stops
// fetching on its own before maxEmptySkipBatches, and says why.
func TestDyFilterRunawayStops(t *testing.T) {
	t.Parallel()
	const batch = 12
	var fetches atomic.Int32
	feed := &page{title: "推荐", next: func() ([]dy.Video, error) {
		n := fetches.Add(1)
		vs := make([]dy.Video, batch)
		for i := range vs {
			vs[i] = dyRuleVideo(fmt.Sprintf("v-%d-%d", n, i), func(v *dy.Video) { v.Desc = "全是 #屏蔽词" })
		}
		return vs, nil
	}}
	a := withRoots(&app{pages: []*page{feed}, posted: make(chan func(), 16)})
	a.dyf.rules.Keywords = []string{"#屏蔽词"}
	a.more(feed)
	waitPosted(t, a, func() bool { return feed.msg != "" && !feed.fetching })
	want := int32((dyDefaultSkipCap + batch - 1) / batch)
	if got := fetches.Load(); got != want || got >= maxEmptySkipBatches {
		t.Fatalf("fetched %d batches, want %d", got, want)
	}
	if msg := "连续过滤条数过多，已暂停自动跳过，请检查推荐流过滤规则"; feed.msg != msg || a.toast != msg {
		t.Fatalf("msg %q toast %q", feed.msg, a.toast)
	}
	a.more(feed)
	if feed.fetching {
		t.Fatal("fetched again after stopping")
	}
}
