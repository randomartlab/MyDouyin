package app

import (
	"path/filepath"
	"testing"

	"douyin/internal/dy"
)

// 隐藏抖音热搜 takes 热搜 out of 引力场's periscope and keeps it out after a
// restart (#753).
func TestHideDouyinHotFromSettingsPersists(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	home := &page{title: "引力场", grid: true}
	a := &app{
		home: home, picks: stub("精选", 2), feed: stub("推荐", 2),
		pages: []*page{home},
		orbit: orbitState{source: orbitPicks},
	}
	a.loadSettings(file)
	a.hot = []dy.Hot{{Word: "热搜第一", Value: 120000}}
	tt := newTesterSized(a, 1280, 820)
	tt.Frame()
	if !tt.HasText("热搜潜望") {
		t.Fatalf("热搜潜望 missing before hiding: %q", tt.Texts())
	}

	a.openModeSettings(modeDouyin)
	tt.Frame()
	clickScrolled(t, tt, "隐藏抖音热搜开关")
	tt.Frame()
	if !a.hideDouyinHot || a.hot != nil {
		t.Fatalf("after the switch: hideDouyinHot=%v hot=%v, want true and none", a.hideDouyinHot, a.hot)
	}
	a.settingsOpen = false
	tt.Frame()
	if tt.HasText("热搜潜望") {
		t.Fatal("热搜潜望 still offered with 热搜 hidden")
	}

	flushTestSettings(t, a)
	reloaded := &app{}
	reloaded.loadSettings(file)
	if !reloaded.hideDouyinHot {
		t.Fatal("hideDouyinHot not kept across a restart")
	}
	reloaded.hot = []dy.Hot{{Word: "热搜第一"}}
	reloaded.loadDouyinHot()
	if reloaded.hot != nil {
		t.Fatalf("hot = %v loaded while hidden", reloaded.hot)
	}
}

// Hiding the sidebar page 抖音 is at takes it to the first page still shown
// (#753).
func TestDouyinDockHidingCurrentPageLeavesIt(t *testing.T) {
	t.Parallel()
	a := fullDouyinDockApp(t, true)
	a.loadSettings(filepath.Join(t.TempDir(), "settings.json"))
	tt := newTesterSized(a, 1100, 820)
	a.openModeSettings(modeDouyin)
	tt.Frame()
	clickScrolled(t, tt, "显示 推荐")
	tt.Frame()
	if a.pages[0] != a.home {
		t.Fatalf("root after hiding 推荐 = %q, want 引力场", a.pages[0].title)
	}
	clickScrolled(t, tt, "显示 关注")
	tt.Frame()
	if a.pages[0] != a.home {
		t.Fatalf("hiding another page moved the root to %q", a.pages[0].title)
	}
}
