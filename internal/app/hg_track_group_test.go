package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/hg"

	"github.com/egoist/mygo/ui"
)

func TestHGSeasonGroupingRules(t *testing.T) {
	t.Parallel()
	now := time.Now()
	cnNums := []string{"一", "二", "三", "四", "五", "六", "七", "八", "九", "十"}

	t.Run("explicit ten seasons fold and sort", func(t *testing.T) {
		entries := make([]hgTrackEntry, 0, 10)
		// Reverse order so Season 10 is most recent (primary).
		for i := 9; i >= 0; i-- {
			entries = append(entries, hgTrackEntry{
				WatchEntry: hg.WatchEntry{
					SeriesID:  fmt.Sprintf("exp-%d", i+1),
					Title:     fmt.Sprintf("鬼域新序第%s季", cnNums[i]),
					UpdatedAt: now.Add(time.Duration(i) * time.Minute),
				},
			})
		}
		groups := hgGroupTrackEntries(entries)
		if len(groups) != 1 {
			t.Fatalf("len(groups) = %d, want 1", len(groups))
		}
		g := groups[0]
		if !g.MultiSeason() || len(g.Members) != 10 {
			t.Fatalf("group members = %d, want 10", len(g.Members))
		}
		if g.BaseTitle != "鬼域新序" {
			t.Fatalf("BaseTitle = %q, want 鬼域新序", g.BaseTitle)
		}
		if g.Primary.Item.SeriesID != "exp-10" || g.Primary.SeasonLabel != "第10季" {
			t.Fatalf("Primary = %+v, want exp-10 / 第10季", g.Primary)
		}
		for i, m := range g.Members {
			wantLabel := fmt.Sprintf("第%d季", i+1)
			if m.SeasonNum != i+1 || m.SeasonLabel != wantLabel {
				t.Fatalf("member[%d] = num %d label %q, want %d / %q", i, m.SeasonNum, m.SeasonLabel, i+1, wantLabel)
			}
		}
	})

	t.Run("implicit season 1 joins explicit seasons", func(t *testing.T) {
		entries := []hgTrackEntry{
			{WatchEntry: hg.WatchEntry{SeriesID: "imp-3", Title: "鬼域新序第三季", UpdatedAt: now}},
			{WatchEntry: hg.WatchEntry{SeriesID: "imp-1", Title: "《鬼域新序》", UpdatedAt: now.Add(-time.Minute)}},
			{WatchEntry: hg.WatchEntry{SeriesID: "imp-2", Title: "鬼域新序（第2季）", UpdatedAt: now.Add(-2 * time.Minute)}},
		}
		groups := hgGroupTrackEntries(entries)
		if len(groups) != 1 || len(groups[0].Members) != 3 {
			t.Fatalf("got %d groups, want 1 group of 3: %+v", len(groups), groups)
		}
		if groups[0].Members[0].Item.SeriesID != "imp-1" || groups[0].Members[0].SeasonLabel != "第1季" {
			t.Fatalf("implicit season 1 = %+v", groups[0].Members[0])
		}
		if groups[0].Primary.Item.SeriesID != "imp-3" {
			t.Fatalf("primary = %q, want imp-3", groups[0].Primary.Item.SeriesID)
		}
	})

	t.Run("explicit season 1 allows bare trailing number to join", func(t *testing.T) {
		entries := []hgTrackEntry{
			{WatchEntry: hg.WatchEntry{SeriesID: "tn-1", Title: "太奶奶驾到第一季", UpdatedAt: now}},
			{WatchEntry: hg.WatchEntry{SeriesID: "tn-2", Title: "太奶奶驾到2", UpdatedAt: now.Add(-time.Minute)}},
		}
		groups := hgGroupTrackEntries(entries)
		if len(groups) != 1 || len(groups[0].Members) != 2 {
			t.Fatalf("got %d groups, want 1 group of 2: %+v", len(groups), groups)
		}
		if groups[0].Members[1].SeasonNum != 2 || groups[0].Members[1].SeasonLabel != "第2季" {
			t.Fatalf("second member = %+v, want 第2季", groups[0].Members[1])
		}
	})

	t.Run("bracketed and english season markers plus album id", func(t *testing.T) {
		entries := []hgTrackEntry{
			{WatchEntry: hg.WatchEntry{SeriesID: "s1", Title: "《星河长明》"}},
			{WatchEntry: hg.WatchEntry{SeriesID: "s2", Title: "星河长明（第2季）"}},
			{WatchEntry: hg.WatchEntry{SeriesID: "s3", Title: "星河长明(Season 3)"}},
			{WatchEntry: hg.WatchEntry{SeriesID: "s4", Title: "星河长明【S4】"}},
			{WatchEntry: hg.WatchEntry{SeriesID: "s5", Title: "星河长明 S05"}},
			{WatchEntry: hg.WatchEntry{SeriesID: "a1", Title: "特别前传"}, AlbumID: "alb-99"},
			{WatchEntry: hg.WatchEntry{SeriesID: "a2", Title: "正片归来"}, AlbumID: "alb-99"},
		}
		groups := hgGroupTrackEntries(entries)
		if len(groups) != 2 {
			t.Fatalf("len(groups) = %d, want 2: %+v", len(groups), groups)
		}
		if len(groups[0].Members) != 5 || groups[0].BaseTitle != "星河长明" {
			t.Fatalf("group[0] = %q (%d members), want 星河长明 (5)", groups[0].BaseTitle, len(groups[0].Members))
		}
		if len(groups[1].Members) != 2 || groups[1].Key != "album:alb-99" {
			t.Fatalf("group[1] = key %q (%d members), want album:alb-99 (2)", groups[1].Key, len(groups[1].Members))
		}
	})

	t.Run("bare trailing numbers without explicit season marker never merge", func(t *testing.T) {
		var resv []hgReservation
		for i := range 6 {
			resv = append(resv, hgReservation{
				Series:   hg.Series{ID: fmt.Sprintf("r%d", i), Title: fmt.Sprintf("待上线剧%d", i)},
				Playable: true,
			})
		}
		rGroups := hgGroupReservations(resv)
		if len(rGroups) != 6 {
			t.Fatalf("reservation numbered titles merged: got %d groups, want 6", len(rGroups))
		}
		for i, g := range rGroups {
			if g.MultiSeason() {
				t.Fatalf("group[%d] unexpectedly multi-season: %+v", i, g)
			}
		}

		var recent []hgTrackEntry
		for i := 1; i <= 6; i++ {
			recent = append(recent, hgTrackEntry{
				WatchEntry: hg.WatchEntry{SeriesID: fmt.Sprintf("h%d", i), Title: fmt.Sprintf("最近观看短剧 %d", i)},
			})
		}
		hGroups := hgGroupTrackEntries(recent)
		if len(hGroups) != 6 {
			t.Fatalf("history numbered titles merged: got %d groups, want 6", len(hGroups))
		}
	})

	t.Run("a shared album or matching season label confirms a gap", func(t *testing.T) {
		for _, tc := range []struct{ album, label string }{{"album", ""}, {"", "第6季"}, {"", ""}} {
			groups := hgGroupReservations([]hgReservation{
				{Series: hg.Series{ID: "s6", Title: "苍途问道6", AlbumID: tc.album}, SeasonLabel: tc.label},
				{Series: hg.Series{ID: "s1", Title: "苍途问道", AlbumID: tc.album}},
			})
			if tc.album == "" && tc.label == "" {
				if len(groups) != 2 {
					t.Fatal("an isolated number was treated as a season")
				}
			} else if len(groups) != 1 || groups[0].Primary.SeasonNum != 6 || groups[0].Members[0].SeasonNum != 1 {
				t.Fatalf("%+v: %+v", tc, groups)
			}
		}
	})

	t.Run("single entry with explicit season stays ungrouped", func(t *testing.T) {
		rGroups := hgGroupReservations([]hgReservation{{
			Series:      hg.Series{ID: "2002", Title: "逆袭千金"},
			SeasonLabel: "第2季",
			Playable:    true,
		}})
		if len(rGroups) != 1 || rGroups[0].MultiSeason() {
			t.Fatalf("single season reservation grouped: %+v", rGroups)
		}
	})
}

func TestHGTrackBareSeasonsAcrossTabsAndLayouts(t *testing.T) {
	a, tt := newHGTestApp(t, &stubHGService{})
	a.switchMode(modeHongguo)
	for i, title := range []string{"《天道余途： 苍途问道》", "天道余途:苍途问道2", "天道余途：苍途问道3", "天道余途 : 苍途问道4", "天道余途： 苍途问道5", "《天道余途： 苍途问道6》", "天道余途： 苍途问道2026"} {
		s := hg.Series{ID: fmt.Sprint(i + 1), Title: title}
		if _, err := a.hg.hist.ToggleFavorite(s); err != nil {
			t.Fatal(err)
		}
		if err := a.hg.hist.RecordProgress(s, hg.Episode{ID: s.ID, Index: 1}, time.Second); err != nil {
			t.Fatal(err)
		}
		if err := a.hg.res.Reserve(hg.ReservationEntry{SeriesID: s.ID, Title: title}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v: %q", err, tt.Texts())
		}
		tt.Frame()
	}
	for _, tab := range []string{"我的追剧 (7)", "最近观看 (7)", "我的预约 (7)"} {
		click(tab)
		for _, layout := range []string{"列表", "瀑布流"} {
			click(layout)
			if !tt.HasText("共 6 季") || !tt.HasText("天道余途： 苍途问道2026") {
				t.Fatalf("%s %s: %q", tab, layout, tt.Texts())
			}
			click("展开 6 季")
			for i := 1; i <= 6; i++ {
				if !tt.HasText(fmt.Sprintf("第%d季", i)) {
					t.Fatalf("%s %s: missing season %d: %q", tab, layout, i, tt.Texts())
				}
			}
			click("收起")
		}
	}
}

func TestHGTrackMultiSeasonFoldExpandAndActions(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  60 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 60*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	cnNums := []string{"一", "二", "三", "四", "五", "六", "七", "八", "九", "十"}
	now := time.Now()
	hist := a.hg.hist
	res := a.hg.res

	// Seed 10 seasons (implicit Season 1 "鬼域新序" + "鬼域新序第二季".."第十季")
	// plus 1 unrelated drama in 我的追剧, 最近观看, and 我的预约.
	for i := range 10 {
		id := fmt.Sprintf("gy-%02d", i+1)
		title := "鬼域新序"
		if i > 0 {
			title = fmt.Sprintf("鬼域新序第%s季", cnNums[i])
		}
		s := hg.Series{ID: id, Title: title, EpisodeCount: 40}
		if _, err := hist.ToggleFavorite(s); err != nil {
			t.Fatal(err)
		}
		if err := hist.RecordProgress(s, hg.Episode{ID: fmt.Sprintf("ep-%d", i+1), Index: i + 1}, 20*time.Second); err != nil {
			t.Fatal(err)
		}
		re := hg.ReservationEntry{
			SeriesID:     fmt.Sprintf("gyr-%02d", i+1),
			Title:        title,
			ExpectedText: fmt.Sprintf("预计12月%d日上线", i+1),
		}
		if err := res.Reserve(re, now.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			// Mark first two seasons online so 我的预约 has both online and upcoming seasons.
			if _, _, err := res.MarkOnline(re.SeriesID, 30, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	standalone := hg.Series{ID: "solo-1", Title: "独行侠", EpisodeCount: 20}
	if _, err := hist.ToggleFavorite(standalone); err != nil {
		t.Fatal(err)
	}
	if err := hist.RecordProgress(standalone, hg.Episode{ID: "solo-ep1", Index: 2}, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := res.Reserve(hg.ReservationEntry{SeriesID: "solo-r1", Title: "独行预约", ExpectedText: "12月20日上线"}, now); err != nil {
		t.Fatal(err)
	}
	a.hg.trackRev++
	a.hg.resRev++

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v; texts=%q", label, err, tt.Texts())
		}
		tt.Frame()
	}

	// 1. 我的追剧: folded into 1 card (共 10 季), counts still reflect all 11 entries.
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	for _, want := range []string{"我的追剧 (11)", "最近观看 (11)", "全部 (11)", "鬼域新序", "共 10 季", "展开 10 季", "独行侠"} {
		if !tt.HasText(want) {
			t.Fatalf("我的追剧 folded lacks %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("鬼域新序第二季") {
		t.Fatalf("folded group should hide individual season rows: %q", tt.Texts())
	}

	// Expand all 10 seasons and verify 第1季..第10季 appear.
	click("展开 10 季")
	for i := 1; i <= 10; i++ {
		want := fmt.Sprintf("第%d季", i)
		if !tt.HasText(want) {
			t.Fatalf("expanded 我的追剧 lacks %q: %q", want, tt.Texts())
		}
	}

	// Unfollow only Season 2 -> 9 seasons remain in group, tab count drops to 10.
	click("第2季 取消追剧")
	if !tt.HasText("我的追剧 (10)") || !tt.HasText("共 9 季") || tt.HasText("鬼域新序第二季") {
		t.Fatalf("after unfollowing season 2: %q", tt.Texts())
	}
	if hist.IsFavorited("gy-02") || !hist.IsFavorited("gy-03") {
		t.Fatalf("expected only gy-02 unfollowed: fav(gy-02)=%v fav(gy-03)=%v", hist.IsFavorited("gy-02"), hist.IsFavorited("gy-03"))
	}

	// Click 继续观看 on Season 3 -> opens player specifically for gy-03.
	click("第3季 继续观看")
	if top := a.hg.top(); top == nil || top.kind != hgPagePlayer || top.seriesID != "gy-03" {
		t.Fatalf("expected player for gy-03, got top=%+v", top)
	}
	a.hgStopPlayer()
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	// 2. 最近观看: folded into 共 10 季, expand and delete Season 2 only.
	click("最近观看 (11)")
	for _, want := range []string{"鬼域新序", "共 10 季", "展开 10 季"} {
		if !tt.HasText(want) {
			t.Fatalf("最近观看 folded lacks %q: %q", want, tt.Texts())
		}
	}
	click("展开 10 季")
	if !tt.HasText("鬼域新序第二季") || !tt.HasText("第10季") {
		t.Fatalf("最近观看 expanded missing seasons: %q", tt.Texts())
	}
	click("第2季 删除记录")
	if !tt.HasText("最近观看 (10)") || !tt.HasText("共 9 季") || tt.HasText("鬼域新序第二季") {
		t.Fatalf("after deleting season 2 from history: %q", tt.Texts())
	}

	// 3. 我的预约: folded into 共 10 季 with online/upcoming summary; expand, cancel an upcoming season, watch an online season.
	click("我的预约 · 2 部上线")
	for _, want := range []string{"全部 (11)", "待上线 (9)", "已上线 (2)", "共 10 季", "已上线 2 季", "待上线 8 季", "展开 10 季"} {
		if !tt.HasText(want) {
			t.Fatalf("我的预约 folded lacks %q: %q", want, tt.Texts())
		}
	}
	click("展开 10 季")
	if !tt.HasText("鬼域新序第三季") || !tt.HasText("第10季") {
		t.Fatalf("我的预约 expanded missing seasons: %q", tt.Texts())
	}
	click("第3季 取消预约")
	if !tt.HasText("全部 (10)") || !tt.HasText("共 9 季") || tt.HasText("鬼域新序第三季") {
		t.Fatalf("after cancelling season 3 reservation: %q", tt.Texts())
	}
	if _, ok := res.Get("gyr-03"); ok {
		t.Fatal("gyr-03 still reserved after 取消预约")
	}
	click("第2季 立即观看")
	if top := a.hg.top(); top == nil || top.kind != hgPagePlayer || top.seriesID != "gyr-02" {
		t.Fatalf("expected player for gyr-02, got top=%+v", top)
	}
}

func TestHGTrackWaterfallToggleDenseAndPersistence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"futureToggle":{"nested":42}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	a, tt := newHGTestApp(t, &stubHGService{})
	a.loadSettings(settingsPath)
	a.switchMode(modeHongguo)
	tt.Frame()

	now := time.Now()
	// Seed 5 standalone dramas first, then 1 multi-season group (newest so it sits in row 1, col 0).
	for i := 1; i <= 5; i++ {
		s := hg.Series{ID: fmt.Sprintf("wf-%d", i), Title: fmt.Sprintf("瀑布流剧目%d", i), EpisodeCount: 30}
		_, _ = a.hg.hist.ToggleFavorite(s)
		_ = a.hg.hist.RecordProgress(s, hg.Episode{ID: fmt.Sprintf("wf-ep-%d", i), Index: 2}, 12*time.Second)
		_ = a.hg.res.Reserve(hg.ReservationEntry{SeriesID: fmt.Sprintf("wfr-%d", i), Title: fmt.Sprintf("瀑布预约%d", i), ExpectedText: "12月9日上线"}, now)
	}
	for i := 1; i <= 3; i++ {
		title := "天命之子"
		if i > 1 {
			title = fmt.Sprintf("天命之子第%d季", i)
		}
		s := hg.Series{ID: fmt.Sprintf("tm-%d", i), Title: title, EpisodeCount: 50}
		_, _ = a.hg.hist.ToggleFavorite(s)
		_ = a.hg.hist.RecordProgress(s, hg.Episode{ID: fmt.Sprintf("tm-ep-%d", i), Index: i}, 30*time.Second)
		_ = a.hg.res.Reserve(hg.ReservationEntry{SeriesID: fmt.Sprintf("tmr-%d", i), Title: title, ExpectedText: "下周上线"}, now)
	}
	a.hg.trackRev++
	a.hg.resRev++

	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	// Default is list view: showsGrid() is false and 紧凑排列 is not visible.
	if a.hg.showsGrid() || tt.HasText("紧凑排列") {
		t.Fatalf("list mode should not show 紧凑排列: showsGrid=%v texts=%q", a.hg.showsGrid(), tt.Texts())
	}

	// Switch to 瀑布流.
	if err := tt.Click("瀑布流"); err != nil {
		t.Fatalf("click 瀑布流: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !a.hgTrackWaterfallValue() || !a.hg.showsGrid() || !tt.HasText("紧凑排列") {
		t.Fatalf("waterfall mode did not enable showsGrid/紧凑排列: wf=%v showsGrid=%v texts=%q", a.hgTrackWaterfallValue(), a.hg.showsGrid(), tt.Texts())
	}

	// Verify cards are arranged across multiple horizontal columns.
	r1, ok1 := tt.Find("瀑布流剧目1")
	r2, ok2 := tt.Find("瀑布流剧目2")
	if !ok1 || !ok2 {
		t.Fatalf("waterfall cards missing: ok1=%v ok2=%v texts=%q", ok1, ok2, tt.Texts())
	}
	if r1.X == r2.X {
		t.Fatalf("expected multi-column waterfall layout, got same X: r1=%+v r2=%+v", r1, r2)
	}
	standardCardW := r1.W

	// Expand multi-season card inside waterfall and verify all 3 seasons render inline.
	if err := tt.Click("展开 3 季"); err != nil {
		t.Fatalf("expand inside waterfall: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	for _, want := range []string{"第1季", "第2季", "第3季", "天命之子第2季", "天命之子第3季"} {
		if !tt.HasText(want) {
			t.Fatalf("expanded waterfall card lacks %q: %q", want, tt.Texts())
		}
	}

	// Toggle 紧凑排列 from top bar and confirm cards become narrower / more columns fit.
	if err := tt.Click("紧凑排列"); err != nil {
		t.Fatalf("click 紧凑排列: %v", err)
	}
	tt.Frame()
	if !a.hgDenseGrid {
		t.Fatal("a.hgDenseGrid not toggled on")
	}
	r1Dense, ok := tt.Find("瀑布流剧目1")
	if !ok || r1Dense.W >= standardCardW {
		t.Fatalf("dense waterfall did not shrink cards: standardW=%v dense=%+v (%v)", standardCardW, r1Dense, ok)
	}

	// Switch to 最近观看 and 我的预约: waterfall stays active across all three tabs.
	if err := tt.Click("最近观看 (8)"); err != nil {
		t.Fatalf("click 最近观看: %v", err)
	}
	tt.Frame()
	h1, okH1 := tt.Find("瀑布流剧目1")
	h2, okH2 := tt.Find("瀑布流剧目2")
	if !okH1 || !okH2 || h1.X == h2.X {
		t.Fatalf("最近观看 not in multi-column waterfall: h1=%+v (%v) h2=%+v (%v)", h1, okH1, h2, okH2)
	}

	if err := tt.Click("我的预约 (8)"); err != nil {
		t.Fatalf("click 我的预约: %v", err)
	}
	tt.Frame()
	res1, okR1 := tt.Find("瀑布预约1")
	res2, okR2 := tt.Find("瀑布预约2")
	if !okR1 || !okR2 || res1.X == res2.X {
		t.Fatalf("我的预约 not in multi-column waterfall: res1=%+v (%v) res2=%+v (%v)", res1, okR1, res2, okR2)
	}

	// Flush settings and verify persistence + preservation of unknown JSON keys.
	flushTestSettings(t, a)
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		t.Fatalf("invalid settings.json: %v\n%s", err, raw)
	}
	if string(rawMap["hgTrackWaterfall"]) != "true" {
		t.Fatalf("hgTrackWaterfall not persisted: %s", raw)
	}
	if !strings.Contains(string(rawMap["futureToggle"]), `"nested":42`) && !strings.Contains(string(rawMap["futureToggle"]), `"nested": 42`) {
		t.Fatalf("unknown settings key lost: %s", raw)
	}

	// Reload into a fresh app and confirm waterfall + 紧凑排列 apply on the very first frame.
	reloaded, tt2 := newHGTestApp(t, &stubHGService{})
	reloaded.loadSettings(settingsPath)
	reloaded.switchMode(modeHongguo)
	reloaded.hgSelectRoot(hgRootTrack)
	tt2.Frame()
	if !reloaded.hgTrackWaterfallValue() || !reloaded.hg.showsGrid() || !tt2.HasText("标准排列") {
		t.Fatalf("reloaded app did not restore waterfall+dense state: wf=%v showsGrid=%v texts=%q",
			reloaded.hgTrackWaterfallValue(), reloaded.hg.showsGrid(), tt2.Texts())
	}

	// Toggle back to 列表, flush, and confirm hgTrackWaterfall is omitted while unknown key stays intact.
	if err := tt2.Click("列表"); err != nil {
		t.Fatalf("click 列表: %v", err)
	}
	tt2.Frame()
	if reloaded.hgTrackWaterfallValue() || reloaded.hg.showsGrid() {
		t.Fatalf("expected list mode after clicking 列表: wf=%v showsGrid=%v", reloaded.hgTrackWaterfallValue(), reloaded.hg.showsGrid())
	}
	flushTestSettings(t, reloaded)
	raw2, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var rawMap2 map[string]json.RawMessage
	if err := json.Unmarshal(raw2, &rawMap2); err != nil {
		t.Fatal(err)
	}
	if _, exists := rawMap2["hgTrackWaterfall"]; exists {
		t.Fatalf("expected hgTrackWaterfall omitted when false: %s", raw2)
	}
	if _, exists := rawMap2["futureToggle"]; !exists {
		t.Fatalf("unknown settings key lost on second save: %s", raw2)
	}
}

func TestHGTrackWaterfallAlignedRows(t *testing.T) {
	a, tt := newHGTestApp(t, &stubHGService{})
	a.switchMode(modeHongguo)
	a.setHGTrackWaterfall(true)
	const cols = 9
	var titles [2 * cols]string
	for i := range titles {
		title := fmt.Sprintf("短剧%02d", i)
		if i%3 == 1 {
			title += "春风又绿江南岸明月何时照我还"
		}
		titles[i] = title
	}
	now := time.Now()
	for i := len(titles) - 1; i >= 0; i-- {
		s := hg.Series{ID: fmt.Sprintf("aligned-%02d", i), Title: titles[i], EpisodeCount: 30}
		if i%4 == 2 {
			s.EpisodeCount = 0
		}
		if _, err := a.hg.hist.ToggleFavorite(s); err != nil {
			t.Fatal(err)
		}
		if err := a.hg.hist.RecordProgress(s, hg.Episode{ID: s.ID + "-ep", Index: 2}, 12*time.Second); err != nil {
			t.Fatal(err)
		}
		entry := hg.ReservationEntry{SeriesID: s.ID, Title: s.Title}
		if i%2 == 0 {
			entry.ExpectedText = "下周上线"
		}
		if err := a.hg.res.Reserve(entry, now.Add(-time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	a.hg.trackRev++
	a.hg.resRev++
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	for tab, label := range []string{"追剧", "最近观看", "我的预约"} {
		if tab > 0 {
			if err := tt.Click(fmt.Sprintf("%s (%d)", label, len(titles))); err != nil {
				t.Fatal(err)
			}
		}
		for _, dense := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/dense=%t", label, dense), func(t *testing.T) {
				a.hgDenseGrid = dense
				tt.SetSize(onOff(dense, 1520, 2080), 1200)
				tt.Frame()
				var covers [2 * cols]ui.Rect
				for i, title := range titles {
					r, ok := tt.Find(title)
					if !ok {
						t.Fatalf("missing %q", title)
					}
					covers[i] = r
				}
				img := tt.Image()
				gap := onOff(dense, 10, 14)
				secondY := int(math.Round(float64(covers[cols].Y)))
				var bottom int
				for col, top := range covers[:cols] {
					below := covers[cols+col]
					if top.Y != covers[0].Y || below.Y != covers[cols].Y || below.X != top.X || (col > 0 && top.X <= covers[col-1].X) {
						t.Fatalf("column %d: covers %+v / %+v, want aligned rows at y=%v and %v", col, top, below, covers[0].Y, covers[cols].Y)
					}
					// Find the painted bottom edge above the second cover using the gutter color.
					x := int(top.X + top.W/2)
					y := secondY - gap/2
					for y > int(top.Y+top.H) && img.RGBAAt(x, y) == img.RGBAAt(int(top.X)-gap/2, y) {
						y--
					}
					if col == 0 {
						bottom = y
						// The cover starts one pixel inside the next card's border.
						if got := secondY - bottom - 2; got < gap-1 || got > gap+1 {
							t.Fatalf("row gap = %d, want %d", got, gap)
						}
					} else if y != bottom {
						t.Fatalf("column %d: painted bottom y=%d, want %d", col, y, bottom)
					}
				}
			})
		}
	}
}

// #570: Large track and reservation collections in waterfall mode must be
// virtualized so scrolling builds only a bounded window of cards per frame.
func TestHGTrackWaterfallVirtualizesLargeCollections(t *testing.T) {
	a, tt := newHGTestApp(t, &stubHGService{})
	a.switchMode(modeHongguo)
	a.setHGTrackWaterfall(true)

	const total = 1500
	baseTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for i := range total {
		id := fmt.Sprintf("bulk-%04d", i+1)
		ts := baseTime.Add(-time.Duration(i) * time.Minute)
		s := hg.Series{
			ID:           id,
			Title:        fmt.Sprintf("海量追剧项-%04d", i+1),
			EpisodeCount: 80,
		}
		_, _ = a.hg.hist.ToggleFavorite(s)
		_ = a.hg.res.Reserve(hg.ReservationEntry{
			SeriesID:     "res-" + id,
			Title:        fmt.Sprintf("海量预约项-%04d", i+1),
			EpisodeCount: 60,
			ExpectedText: "下周上线",
		}, ts)
	}
	a.hg.trackRev++
	a.hg.resRev++

	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	renderedTrack := 0
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, "海量追剧项-") {
			renderedTrack++
		}
	}
	if renderedTrack == 0 || renderedTrack > 120 {
		t.Fatalf("expected virtualized track waterfall card count in (0, 120], got %d of %d", renderedTrack, total)
	}
	// ToggleFavorite orders newest-first, so the last-added item sits at the top
	// while item 1 is far below the viewport and must not be built yet.
	if !tt.HasText(fmt.Sprintf("海量追剧项-%04d", total)) {
		t.Fatalf("newest track waterfall card (%d) should be visible at top", total)
	}
	if tt.HasText("海量追剧项-0001") {
		t.Fatalf("oldest track waterfall card (1) should not be built while scrolled to top")
	}

	a.hg.trackWaterfallList.ScrollToEnd()
	tt.Frame()
	if !tt.HasText("海量追剧项-0001") {
		t.Fatalf("oldest track waterfall card (1) should appear after scrolling to bottom")
	}
	if tt.HasText(fmt.Sprintf("海量追剧项-%04d", total)) {
		t.Fatalf("newest track waterfall card (%d) should be culled when scrolled to bottom", total)
	}

	// Switch to 我的预约 and confirm reservation waterfall is virtualized too.
	if err := tt.Click(fmt.Sprintf("我的预约 (%d)", total)); err != nil {
		t.Fatalf("click 我的预约: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	renderedRes := 0
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, "海量预约项-") {
			renderedRes++
		}
	}
	if renderedRes == 0 || renderedRes > 120 {
		t.Fatalf("expected virtualized reservation waterfall card count in (0, 120], got %d of %d", renderedRes, total)
	}
	if tt.HasText(fmt.Sprintf("海量预约项-%04d", total)) {
		t.Fatalf("last reservation waterfall card (%d) should not be built while scrolled to top", total)
	}
	a.hg.resWaterfallList.ScrollToEnd()
	tt.Frame()
	if !tt.HasText(fmt.Sprintf("海量预约项-%04d", total)) || tt.HasText("海量预约项-0001") {
		t.Fatal("expected only the tail of the reservation waterfall after scrolling to bottom")
	}
}
