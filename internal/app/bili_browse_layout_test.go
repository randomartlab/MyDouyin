package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/bili"
)

func TestBiliFeedWideLayoutAndDensityColumns(t *testing.T) {
	t.Parallel()
	// Wide 1920px and 2560px monitors use wide feed margins rather than
	// the legacy 1500px centered cap (leaving nearly 40% blank margins).
	if got := biliFeedInset(1920); got != 20 {
		t.Fatalf("biliFeedInset(1920) = %v, want 20", got)
	}
	if got := biliFeedInset(2560); got > 40 {
		t.Fatalf("biliFeedInset(2560) = %v, want <= 40", got)
	}
	// Watch pages / YouTube keep biliPageInset unchanged.
	if got := biliPageInset(2560); got <= 400 {
		t.Fatalf("biliPageInset(2560) = %v, expected legacy page cap preserved", got)
	}

	cases := []struct {
		winW    float32
		density string
		want    int
	}{
		{1280, "", 3},
		{1920, "", 3},
		{1920, "large", 3},
		{2560, "", 3},
		{3200, "", 3},
		{1920, "medium", 4},
		{2560, "medium", 4},
		{3200, "medium", 4},
		{1920, "compact", 5},
		{2560, "compact", 5},
		{3200, "compact", 5},
		{900, "", 2},
		{500, "", 1},
	}
	for _, tc := range cases {
		cols, _ := biliGridLayout(tc.winW, tc.density)
		if cols != tc.want {
			t.Errorf("biliGridLayout(%v, %q) = %d, want %d", tc.winW, tc.density, cols, tc.want)
		}
	}
}

func TestBiliHomeToolbarDensitySwitcherAndOverflowPartition(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{
				{AID: 1, BVID: "BV1lay000001", CID: 101, Title: "宽屏卡片一", Duration: 5 * time.Minute, Owner: bili.Author{MID: 1, Name: "作者甲"}, Stat: bili.Stat{View: 88000, Danmaku: 320, Like: 6500}, TName: "科技"},
				{AID: 2, BVID: "BV1lay000002", CID: 102, Title: "宽屏卡片二", Duration: 6 * time.Minute, Owner: bili.Author{MID: 2, Name: "作者乙"}, Stat: bili.Stat{View: 42000}},
				{AID: 3, BVID: "BV1lay000003", CID: 103, Title: "宽屏卡片三", Duration: 7 * time.Minute, Owner: bili.Author{MID: 3, Name: "作者丙"}, Stat: bili.Stat{View: 15000}},
				{AID: 4, BVID: "BV1lay000004", CID: 104, Title: "宽屏卡片四", Duration: 8 * time.Minute, Owner: bili.Author{MID: 4, Name: "作者丁"}, Stat: bili.Stat{View: 9900}},
			}, nil
		},
		regionFn: func(_ context.Context, tid int, _ int) ([]bili.Video, bool, error) {
			return []bili.Video{
				{AID: 5, BVID: "BV1craft0001", CID: 105, Title: "手工分区视频", Owner: bili.Author{MID: 5, Name: "手工匠"}},
			}, false, nil
		},
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	a, tt, _ := newBiliTestApp(t, svc)
	a.settingsFile = cfgPath
	tt.SetSize(1920, 960)
	a.switchMode(modeBili)
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili != nil && a.bili.homeList(0).loaded })
	tt.Frame()

	// Default wide mode at 1920px places 3 cards on row 1 and card 4 on row 2.
	c1, ok1 := tt.Access("宽屏卡片一")
	c3, ok3 := tt.Access("宽屏卡片三")
	c4, ok4 := tt.Access("宽屏卡片四")
	if !ok1 || !ok3 || !ok4 {
		t.Fatalf("expected cards visible: ok=(%v,%v,%v)", ok1, ok3, ok4)
	}
	if c1.Bounds.Y != c3.Bounds.Y || c4.Bounds.Y <= c1.Bounds.Y {
		t.Fatalf("wide 3-col layout unexpected: c1=%+v c3=%+v c4=%+v", c1.Bounds, c3.Bounds, c4.Bounds)
	}

	// Clicking 标准视图 switches to 4 columns so card 4 moves up onto row 1.
	if err := tt.Click("标准视图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.biliGridDensity != "medium" {
		t.Fatalf("biliGridDensity = %q, want medium", a.biliGridDensity)
	}
	c1, _ = tt.Access("宽屏卡片一")
	c4, _ = tt.Access("宽屏卡片四")
	if c1.Bounds.Y != c4.Bounds.Y {
		t.Fatalf("medium 4-col layout should place card 4 on row 1: c1=%+v c4=%+v", c1.Bounds, c4.Bounds)
	}

	// Density persists across settings reload.
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings: %v", err)
	}
	reloaded := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	reloaded.loadSettings(cfgPath)
	if reloaded.biliGridDensity != "medium" {
		t.Fatalf("reloaded biliGridDensity = %q, want medium", reloaded.biliGridDensity)
	}

	// Narrower window collapses extra partitions behind 更多 ▾; selecting an overflow
	// partition loads it, collapses the drawer, and pins the active partition on the bar.
	tt.SetSize(1280, 900)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("更多 ▾"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("手工"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "craft partition loaded", func() bool {
		return a.bili.partitionID == 1019 && a.bili.homeList(1019).loaded
	})
	if a.bili.channelsExpanded {
		t.Fatalf("expected partition drawer to auto-collapse after selecting 手工")
	}
	if !tt.HasText("手工") || !tt.HasText("手工分区视频") {
		t.Fatalf("expected pinned 手工 pill and card after collapsing")
	}
}

func TestBiliCardDisplaysLikeCountTagAndHoverWatchLater(t *testing.T) {
	t.Parallel()
	var (
		mu        sync.Mutex
		laterBVID string
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 1, Name: "测试号"},
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{
				AID: 77, BVID: "BV1card00001", CID: 771,
				Title:    "美食大厨实测",
				Duration: 1588 * time.Second,
				PubDate:  time.Now().Add(-48 * time.Hour),
				Owner:    bili.Author{MID: 88, Name: "老东北美食"},
				Stat:     bili.Stat{View: 756000, Danmaku: 3458, Like: 36000},
				TName:    "美食侦探",
			}}, nil
		},
		addWatchLaterFn: func(_ context.Context, bvid string) error {
			mu.Lock()
			laterBVID = bvid
			mu.Unlock()
			return nil
		},
	}

	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	waitUntil(t, a, tt, "card loaded", func() bool { return tt.HasText("美食大厨实测") })

	for _, want := range []string{"75.6万", "3458", "3.6万", "26:28", "老东北美食", "美食侦探"} {
		if !tt.HasText(want) {
			t.Fatalf("card missing %q in %q", want, tt.Texts())
		}
	}

	// Hover over the cover -> 稍后再看 quick button appears; clicking it adds to
	// watch later without opening the video player.
	cardInfo, ok := tt.Access("美食大厨实测")
	if !ok {
		t.Fatalf("card cover not accessible")
	}
	tt.Move(cardInfo.Bounds.X+cardInfo.Bounds.W/2, cardInfo.Bounds.Y+cardInfo.Bounds.H/2)
	tt.Frame()
	if err := tt.Click("稍后再看"); err != nil {
		t.Fatalf("hover 稍后再看 click failed: %v", err)
	}
	waitUntil(t, a, tt, "watch later added", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return laterBVID == "BV1card00001"
	})
	if a.bili.player != nil {
		t.Fatalf("clicking hover 稍后再看 unexpectedly opened the video player")
	}
}

func TestBiliDynamicGridDensity(t *testing.T) {
	t.Parallel()
	var videos []bili.Video
	for i := 1; i <= 6; i++ {
		videos = append(videos, bili.Video{BVID: fmt.Sprintf("BV1dyn%06d", i), Title: fmt.Sprintf("动态卡片%d", i)})
	}
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 1, Name: "测试号"},
		dynamicFn: func(context.Context, bili.DynamicQuery) (bili.DynamicPage, error) {
			return bili.DynamicPage{Items: videos}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.settingsFile = filepath.Join(t.TempDir(), "settings.json")
	tt.SetSize(1920, 960)
	a.switchMode(modeBili)
	a.biliSelectRoot(biliRootDynamic)
	waitUntil(t, a, tt, "dynamic feed", func() bool { return tt.HasText("动态卡片1") })
	checkColumns := func(want int) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		first, ok := tt.Access("动态卡片1")
		last, okLast := tt.Access(fmt.Sprintf("动态卡片%d", want))
		next, okNext := tt.Access(fmt.Sprintf("动态卡片%d", want+1))
		if !ok || !okLast || !okNext || first.Bounds.Y != last.Bounds.Y || next.Bounds.Y <= first.Bounds.Y {
			t.Fatalf("want %d columns, first=%v last=%v next=%v", want, first.Bounds, last.Bounds, next.Bounds)
		}
	}
	checkColumns(4)
	tt.SetSize(1460, 960)
	checkColumns(3)
	before, _ := tt.Access("动态卡片1")
	a.dockAwayMode = dockAwayAlways
	checkColumns(4)
	after, _ := tt.Access("动态卡片1")
	if before.Bounds.X-after.Bounds.X != contentLeft-dockAwayLeft {
		t.Fatalf("first card did not use the freed dock width: %v -> %v", before.Bounds, after.Bounds)
	}
	tt.SetSize(1920, 960)
	a.biliGridDensity = "compact"
	checkColumns(4)
	refresh, ok := tt.Find("刷新动态")
	standard, found := tt.Find("标准视图")
	if !ok || !found || standard.X >= refresh.X || standard.Y < refresh.Y || standard.Y >= refresh.Y+refresh.H {
		t.Fatalf("density bar %v should precede refresh %v", standard, refresh)
	}
	for _, tc := range []struct {
		label, key string
		cols       int
	}{{"大卡视图", "large", 3}, {"紧凑视图", "compact", 5}, {"标准视图", "medium", 4}} {
		if err := tt.Click(tc.label); err != nil {
			t.Fatal(err)
		}
		checkColumns(tc.cols)
		for _, tab := range []string{"综合", "视频"} {
			if err := tt.Click(tab); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, a, tt, tab, func() bool { return a.bili.dynamic.loaded && tt.HasText("动态卡片1") })
			checkColumns(tc.cols)
		}
		flushTestSettings(t, a)
		next := &app{}
		next.loadSettings(a.settingsFile)
		if next.biliGridDensity != "compact" || next.biliDynamicGridDensity != tc.key {
			t.Fatalf("after %s, reloaded home=%q dynamic=%q", tc.label, next.biliGridDensity, next.biliDynamicGridDensity)
		}
	}
	a.openModeSettings(modeBili)
	tt.Frame()
	row, ok := tt.Find("动态卡片密度选择")
	if !ok {
		t.Fatal("missing dynamic density setting")
	}
	tt.ClickAt(row.X+row.W/6, row.Y+row.H/2)
	tt.Frame()
	a.settingsOpen = false
	checkColumns(3)
	if a.biliGridDensity != "compact" {
		t.Fatal("changing the dynamic density setting also changed Home")
	}
	flushTestSettings(t, a)
}

// 关注动态 (#280): a panel of followed UPs beside the cards filters to one
// of them, 综合 / 视频 pick what the feed holds, and a picture post opens
// its page rather than the player.
func TestBiliDynamicUpPanelAndKindTabs(t *testing.T) {
	t.Parallel()
	var (
		mu   sync.Mutex
		last bili.DynamicQuery
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 1, Name: "测试号"},
		dynamicFn: func(_ context.Context, q bili.DynamicQuery) (bili.DynamicPage, error) {
			mu.Lock()
			last = q
			mu.Unlock()
			video := bili.Video{BVID: "BV1dynall001", CID: 1, Title: "全站新片", Duration: 90 * time.Second,
				Owner: bili.Author{MID: 2, Name: "作者甲"}, Stat: bili.Stat{View: 152000, Danmaku: 1200}}
			switch {
			case q.MID == 99:
				video = bili.Video{BVID: "BV1dynup0001", CID: 2, Title: "飓风新片", Owner: bili.Author{MID: 99, Name: "作者乙"}}
			case q.All:
				return bili.DynamicPage{Items: []bili.Video{video, {Title: "开箱图文", TName: "图文", Link: "https://t.bilibili.com/42", Owner: bili.Author{MID: 2, Name: "作者甲"}}}}, nil
			}
			return bili.DynamicPage{Items: []bili.Video{video}}, nil
		},
		dynamicUpsFn: func(context.Context) ([]bili.DynamicUp, error) {
			return []bili.DynamicUp{{Author: bili.Author{MID: 99, Name: "影视飓风"}, Updated: true}}, nil
		},
	}
	query := func() bili.DynamicQuery {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
	a, tt, _ := newBiliTestApp(t, svc)
	tt.SetSize(1920, 960)
	a.switchMode(modeBili)
	a.biliSelectRoot(biliRootDynamic)
	waitUntil(t, a, tt, "videos and UPs loaded", func() bool { return tt.HasText("全站新片") && tt.HasText("影视飓风") })
	for _, want := range []string{"15.2万", "1200", "01:30", "全部动态", "综合", "视频"} {
		if !tt.HasText(want) {
			t.Fatalf("动态 is missing %q in %q", want, tt.Texts())
		}
	}
	panel, _ := tt.Access("全部动态")
	card, _ := tt.Access("全站新片")
	if card.Bounds.X < panel.Bounds.X+panel.Bounds.W {
		t.Fatalf("the cards overlap the UP panel: panel %+v, card %+v", panel.Bounds, card.Bounds)
	}

	if err := tt.Click("综合"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "综合 loaded", func() bool { return tt.HasText("开箱图文") })
	if q := query(); !q.All || q.MID != 0 {
		t.Fatalf("综合 asked %+v", q)
	}
	if err := tt.Click("开箱图文"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if u := tt.OpenedURLs(); len(u) != 1 || u[0] != "https://t.bilibili.com/42" || a.bili.player != nil {
		t.Fatalf("the picture post opened %v, player %v", u, a.bili.player != nil)
	}

	if err := tt.Click("影视飓风"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "one UP's posts", func() bool { return tt.HasText("飓风新片") && !tt.HasText("全站新片") })
	if q := query(); !q.All || q.MID != 99 {
		t.Fatalf("the UP's 综合 asked %+v", q)
	}
	if err := tt.Click("全部动态"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "every UP again", func() bool { return tt.HasText("全站新片") })
	if q := query(); q.MID != 0 {
		t.Fatalf("全部动态 asked %+v", q)
	}

	// Too narrow for a panel beside the cards: the tabs alone.
	tt.SetSize(900, 800)
	tt.Frame()
	if tt.HasText("全部动态") || !tt.HasText("全站新片") {
		t.Fatalf("narrow 动态: %q", tt.Texts())
	}
}

// Showing an UP's posts clears their update dot, and a portal answer that
// still says has_update while they are shown does not bring it back (#780).
func TestBiliDynamicViewedUpLosesDot(t *testing.T) {
	t.Parallel()
	var portals atomic.Int32
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 1, Name: "测试号"},
		dynamicFn: func(_ context.Context, q bili.DynamicQuery) (bili.DynamicPage, error) {
			return bili.DynamicPage{Items: []bili.Video{{BVID: fmt.Sprintf("BV1dynmid%03d", q.MID), CID: 1, Title: fmt.Sprintf("新片%d", q.MID)}}}, nil
		},
		dynamicUpsFn: func(context.Context) ([]bili.DynamicUp, error) {
			portals.Add(1)
			return []bili.DynamicUp{
				{Author: bili.Author{MID: 99, Name: "影视飓风"}, Updated: true},
				{Author: bili.Author{MID: 7, Name: "老师好"}, Updated: true},
			}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	tt.SetSize(1920, 960)
	a.switchMode(modeBili)
	a.biliSelectRoot(biliRootDynamic)
	waitUntil(t, a, tt, "UPs loaded", func() bool { return tt.HasText("影视飓风") && tt.HasText("新片0") })
	dots := func() map[int64]bool {
		out := map[int64]bool{}
		for _, u := range a.bili.dynamic.ups {
			out[u.MID] = u.Updated
		}
		return out
	}
	if got := dots(); !got[99] || !got[7] {
		t.Fatalf("dots before viewing: %v", got)
	}

	if err := tt.Click("影视飓风"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "the UP's posts", func() bool { return tt.HasText("新片99") })
	if got := dots(); got[99] || !got[7] {
		t.Fatalf("dots after viewing 影视飓风: %v", got)
	}

	if err := tt.Click("刷新动态"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "the portal again", func() bool { return portals.Load() == 2 && a.bili.dynamic.upsLoaded })
	if got := dots(); got[99] || !got[7] {
		t.Fatalf("dots after 刷新 on 影视飓风: %v", got)
	}

	if err := tt.Click("全部动态"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "every UP again", func() bool { return tt.HasText("新片0") })
	if got := dots(); got[99] || !got[7] {
		t.Fatalf("dots after 全部动态: %v", got)
	}
}
