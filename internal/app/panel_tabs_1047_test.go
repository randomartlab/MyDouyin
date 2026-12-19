package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

func nextTab(tt *ui.Tester) { tt.Key(ui.Ctrl, ui.KeyTab) }
func prevTab(tt *ui.Tester) { tt.Key(ui.Ctrl|ui.Shift, ui.KeyTab) }

// #1047: Ctrl+Tab and Ctrl+Shift+Tab go round the tabs atop 抖音's panel
// as they show, TA的作品 · 评论 · 相关推荐 here with no 合集, loading a tab
// as a click on it does.
func TestPanelTabs1047Douyin(t *testing.T) {
	t.Parallel()
	e := sheetTabsEnv(t, 420, false)
	sh := e.a.sheet
	if sh == nil || sh.tab != sheetTabComments || e.related[0].Load() != 0 {
		t.Fatalf("start: sheet %v, 相关推荐 asked %d times", sh != nil, e.related[0].Load())
	}
	for _, step := range []struct {
		next bool
		want sheetTab
	}{
		{true, sheetTabRelated}, // 合集 has no place
		{true, sheetTabAuthor},  // round to the first
		{false, sheetTabRelated},
		{false, sheetTabComments},
		{false, sheetTabAuthor},
	} {
		if step.next {
			nextTab(e.tt)
		} else {
			prevTab(e.tt)
		}
		e.settle()
		if sh.tab != step.want {
			t.Fatalf("next=%v: on %s; want %s", step.next, sheetTabs[sh.tab].label, sheetTabs[step.want].label)
		}
		if step.want == sheetTabRelated && (e.related[0].Load() == 0 || !e.tt.HasText("相关 v0")) {
			t.Fatalf("相关推荐 by key: asked %d times; texts %q", e.related[0].Load(), e.tt.Texts())
		}
	}
	if !e.tt.HasText("作品 v0") {
		t.Fatalf("TA的作品 by key does not show its works: %q", e.tt.Texts())
	}

	// A dialog over the panel keeps the keys.
	e.a.settingsOpen = true
	e.settle()
	nextTab(e.tt)
	e.settle()
	if sh.tab != sheetTabAuthor {
		t.Fatalf("Ctrl+Tab under 设置 moved the panel to %s", sheetTabs[sh.tab].label)
	}
	e.a.settingsOpen = false
	e.settle()

	// Closed, the panel takes no key.
	e.a.sheet = nil
	e.settle()
	nextTab(e.tt)
	e.settle()
	if e.a.sheet != nil || sh.tab != sheetTabAuthor {
		t.Fatalf("Ctrl+Tab with the panel closed: sheet %v, tab %s", e.a.sheet != nil, sheetTabs[sh.tab].label)
	}
}

// #1047: in three columns the right column has 评论 and TA的作品 alone, 合集
// and 相关推荐 being the left column's: the keys go between those two.
func TestPanelTabs1047DouyinThreeColumns(t *testing.T) {
	t.Parallel()
	e := newThreeColEnv(t, true, 1600, 900, portrait916)
	sh := e.a.sheet
	if sh == nil || sh.tab != sheetTabComments || !e.leftOfPicture(t, "相关 v0") {
		t.Fatalf("three columns did not open: %q", e.tt.Texts())
	}
	for i, want := range []sheetTab{sheetTabAuthor, sheetTabComments, sheetTabAuthor} {
		nextTab(e.tt)
		e.settle()
		if sh.tab != want {
			t.Fatalf("Ctrl+Tab %d: on %s; want %s", i+1, sheetTabs[sh.tab].label, sheetTabs[want].label)
		}
	}
	prevTab(e.tt)
	e.settle()
	if sh.tab != sheetTabComments || !e.rightOfPicture(t, "评论 v0") || !e.leftOfPicture(t, "相关 v0") {
		t.Fatalf("Ctrl+Shift+Tab: on %s; texts %q", sheetTabs[sh.tab].label, e.tt.Texts())
	}
}

// #1047: 哔哩哔哩's side panel goes round its tabs by key, 推荐 and 弹幕
// loaded as a click has them, and back the other way.
func TestPanelTabs1047Bili(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	bp := a.bili.player
	bp.drawerOpen = true
	tt.Frame()
	if bp.drawerTab != biliDrawerTabComments {
		t.Fatalf("start: tab %d; want 评论", bp.drawerTab)
	}
	nextTab(tt)
	tt.Frame()
	if bp.drawerTab != biliDrawerTabRelated || !bp.relatedLoaded && !bp.relatedLoading {
		t.Fatalf("Ctrl+Tab from 评论: tab %d, related loaded %v loading %v", bp.drawerTab, bp.relatedLoaded, bp.relatedLoading)
	}
	nextTab(tt)
	tt.Frame()
	if bp.drawerTab != biliDrawerTabDanmaku || !bp.dmLoaded && !bp.dmLoading {
		t.Fatalf("Ctrl+Tab from 推荐: tab %d, danmaku loaded %v loading %v", bp.drawerTab, bp.dmLoaded, bp.dmLoading)
	}
	nextTab(tt) // 字幕 is off: round to the first tab
	tt.Frame()
	switch bp.drawerTab {
	case biliDrawerTabDetail, biliDrawerTabPlaylist, biliDrawerTabParts, biliDrawerTabComments:
	default:
		t.Fatalf("Ctrl+Tab from the last tab: on %d; want the first", bp.drawerTab)
	}
	prevTab(tt)
	tt.Frame()
	if bp.drawerTab != biliDrawerTabDanmaku {
		t.Fatalf("Ctrl+Shift+Tab from the first tab: on %d; want 弹幕", bp.drawerTab)
	}
	for range 2 {
		prevTab(tt)
		tt.Frame()
	}
	if bp.drawerTab != biliDrawerTabComments {
		t.Fatalf("Ctrl+Shift+Tab twice from 弹幕: on %d; want 评论", bp.drawerTab)
	}
}

// #1047: 红果短剧's drawer goes 选集 → 简介 → 评论 → 弹幕 and round,
// loading each as a click does; with 侧栏字幕列表 on, 字幕 comes last.
func TestPanelTabs1047Hongguo(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 120 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
		danmakuFn: func(context.Context, string, string, int64, string) (hg.DanmakuPage, error) {
			return hg.DanmakuPage{Total: 1, Items: []hg.Danmaku{{ID: "d1", At: 5 * time.Second, Text: "高能预警"}}}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 120*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-tabs", Title: "标签切换", EpisodeCount: 1}, []hg.Episode{{ID: "ep-1", Index: 1, Duration: 120 * time.Second}}, 0)
	tt.Frame()
	waitUntil(t, a, tt, "ep-1 playing", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil })
	hp := a.hg.player
	hp.drawerOpen, hp.drawerTab = true, hgDrawerTabEpisodes
	tt.Frame()

	nextTab(tt)
	tt.Frame()
	if hp.drawerTab != hgDrawerTabInfo || !hp.relatedLoaded && !hp.relatedLoading {
		t.Fatalf("Ctrl+Tab from 选集: tab %d, related %v/%v", hp.drawerTab, hp.relatedLoaded, hp.relatedLoading)
	}
	nextTab(tt)
	tt.Frame()
	if hp.drawerTab != hgDrawerTabComments {
		t.Fatalf("Ctrl+Tab from 简介: tab %d", hp.drawerTab)
	}
	nextTab(tt)
	tt.Frame()
	waitUntil(t, a, tt, "弹幕 loaded by key", func() bool { return hp.drawerTab == hgDrawerTabDanmaku && len(hp.danmaku) == 1 })
	nextTab(tt)
	tt.Frame()
	if hp.drawerTab != hgDrawerTabEpisodes {
		t.Fatalf("Ctrl+Tab from 弹幕 with 字幕 off: tab %d; want 选集", hp.drawerTab)
	}
	prevTab(tt)
	tt.Frame()
	if hp.drawerTab != hgDrawerTabDanmaku {
		t.Fatalf("Ctrl+Shift+Tab from 选集: tab %d; want 弹幕", hp.drawerTab)
	}

	a.subPanel.sidebar = true
	tt.Frame()
	nextTab(tt)
	tt.Frame()
	if hp.drawerTab != subPanelTab {
		t.Fatalf("Ctrl+Tab from 弹幕 with 字幕 on: tab %d; want 字幕", hp.drawerTab)
	}
	nextTab(tt)
	tt.Frame()
	if hp.drawerTab != hgDrawerTabEpisodes {
		t.Fatalf("Ctrl+Tab from 字幕: tab %d; want 选集", hp.drawerTab)
	}
}

// #1047: YouTube's side panel, with no 合辑 or 章节, goes between 评论 and
// 相关推荐.
func TestPanelTabs1047YouTube(t *testing.T) {
	t.Parallel()
	a, tt, _ := ytPlayerHarness(t, "", nil, nil)
	yp := ytOpenAndWait(t, a, tt, "first")
	yp.drawerOpen, yp.drawerTab = true, ytDrawerTabComments
	tt.Frame()
	for i, want := range []int{ytDrawerTabRelated, ytDrawerTabComments} {
		nextTab(tt)
		tt.Frame()
		if yp.drawerTab != want {
			t.Fatalf("Ctrl+Tab %d: tab %d; want %d", i+1, yp.drawerTab, want)
		}
	}
	prevTab(tt)
	tt.Frame()
	if yp.drawerTab != ytDrawerTabRelated {
		t.Fatalf("Ctrl+Shift+Tab from 评论: tab %d; want 相关推荐", yp.drawerTab)
	}
}

// #1047: both keys are bound in 设置 → 快捷键 → 窗口, Ctrl+Tab and
// Ctrl+Shift+Tab by default: one taken by the other asks to 交换, a key
// recorded replaces the default, Backspace leaves none and 恢复默认 brings
// them back. A key without Ctrl, Alt or ⌘ leaves a focused field its typing.
func TestPanelTabs1047Rebind(t *testing.T) {
	t.Parallel()
	e := sheetTabsEnv(t, 420, false)
	a, tt, sh := e.a, e.tt, e.a.sheet
	a.settingsFile = filepath.Join(t.TempDir(), "settings.json")
	if a.bound(actPanelTabNext).name != "Ctrl + Tab" || a.bound(actPanelTabPrev).name != "Ctrl + Shift + Tab" {
		t.Fatalf("defaults: %q / %q", a.bound(actPanelTabNext).name, a.bound(actPanelTabPrev).name)
	}
	record := func(mods ui.Modifiers, key ui.Key) {
		t.Helper()
		a.openSettings(settingsKeys)
		a.settingsKeyQuery = "右侧面板" // as typed into 搜索快捷键
		e.settle()
		click(t, tt, "修改右侧面板切换下一标签页的快捷键")
		tt.Frame()
		tt.Key(mods, key)
		tt.Frame()
	}
	closeSettings := func() {
		a.settingsOpen = false
		e.settle()
	}

	record(ui.Ctrl|ui.Shift, ui.KeyTab)
	if !tt.HasText("Ctrl + Shift + Tab 已用于「右侧面板切换上一标签页」，交换后它改用 Ctrl + Tab") {
		t.Fatalf("Ctrl+Shift+Tab for 下一标签页: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	click(t, tt, "修改右侧面板切换下一标签页的快捷键")
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyI)
	tt.Frame()
	closeSettings()
	if a.bound(actPanelTabNext).name != "Ctrl + I" {
		t.Fatalf("recorded: %q", a.bound(actPanelTabNext).name)
	}
	nextTab(tt)
	e.settle()
	if sh.tab != sheetTabComments {
		t.Fatalf("Ctrl+Tab after rebinding moved to %s", sheetTabs[sh.tab].label)
	}
	tt.Key(ui.Ctrl, ui.KeyI)
	e.settle()
	if sh.tab != sheetTabRelated {
		t.Fatalf("Ctrl+I: on %s; want 相关推荐", sheetTabs[sh.tab].label)
	}

	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.bound(actPanelTabNext).name != "Ctrl + I" || next.bound(actPanelTabPrev).name != "Ctrl + Shift + Tab" {
		t.Fatalf("read back: %q / %q", next.bound(actPanelTabNext).name, next.bound(actPanelTabPrev).name)
	}

	record(0, ui.KeyBackspace)
	closeSettings()
	if len(a.bound(actPanelTabNext).combos) != 0 {
		t.Fatalf("Backspace: %q", a.bound(actPanelTabNext).name)
	}
	tt.Key(ui.Ctrl, ui.KeyI)
	e.settle()
	if sh.tab != sheetTabRelated {
		t.Fatalf("Ctrl+I with no key bound: on %s", sheetTabs[sh.tab].label)
	}

	// A plain key goes to the field taking text, not to the panel.
	record(0, ui.KeyI)
	closeSettings()
	tt.Key(ui.Cmd, ui.KeyF) // 聚焦搜索栏
	e.settle()
	if !tt.Focused("搜索") {
		t.Fatal("the search box did not take the focus")
	}
	tt.Key(0, ui.KeyI)
	e.settle()
	if sh.tab != sheetTabRelated {
		t.Fatalf("I typed into the search box moved the panel to %s", sheetTabs[sh.tab].label)
	}

	a.openSettings(settingsKeys)
	e.settle()
	click(t, tt, "恢复默认")
	closeSettings()
	if a.bound(actPanelTabNext).name != "Ctrl + Tab" {
		t.Fatalf("恢复默认: %q", a.bound(actPanelTabNext).name)
	}
	nextTab(tt) // the search box keeps the focus: Ctrl+Tab is no typing
	e.settle()
	if sh.tab != sheetTabAuthor {
		t.Fatalf("Ctrl+Tab after 恢复默认, the search box focused: on %s; want TA的作品", sheetTabs[sh.tab].label)
	}
}
