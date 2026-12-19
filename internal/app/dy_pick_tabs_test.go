package app

import (
	"path/filepath"
	"slices"
	"testing"

	"douyin/internal/dy"
)

func TestDouyinPickTabSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := fullDouyinDockApp(t, true)
	a.loadSettings(file)
	a.tabPages = map[int]*page{0: a.picks}
	for _, id := range []int{100000, 300205} {
		p := stub("精选", 2)
		p.grid = true
		a.tabPages[id] = p
	}
	a.showTab(300205)
	tt := newTesterSized(a, 1280, 900)
	tt.Frame()
	if !tt.HasText("游戏") || !tt.HasText("全部") {
		t.Fatal("missing default categories")
	}
	a.openModeSettings(modeDouyin)
	tt.Frame()
	for _, label := range []string{"精选分类管理", "显示 游戏", "显示 全部"} {
		clickScrolled(t, tt, label)
		tt.Frame()
		if label == "显示 游戏" && a.cur() != a.tabPages[0] {
			t.Fatal("hiding Games should select All")
		}
	}
	if a.cur() != a.tabPages[100000] || a.tab != 100000 {
		t.Fatal("expected first remaining category")
	}
	flushTestSettings(t, a)
	next := fullDouyinDockApp(t, true)
	next.loadSettings(file)
	if next.tab != 100000 || next.cur() != next.feed || !slices.Equal(next.current().HiddenDouyinPickTabs, []int{0, 300205}) {
		t.Fatalf("reloaded tab %d hidden %v", next.tab, next.hiddenPickTabs)
	}
	next.picks.done = true
	next.pages = []*page{next.picks}
	bar := newTester(next)
	bar.Frame()
	if bar.HasText("游戏") || bar.HasText("全部") || !bar.HasText("公开课") {
		t.Fatalf("reloaded categories: %q", bar.Texts())
	}
	for _, tab := range dy.Tabs[3:] {
		clickScrolled(t, tt, "显示 "+tab.Name)
		tt.Frame()
	}
	if got := dy.VisibleTabs(a.hiddenPickTabs); len(got) != 1 || got[0].ID != 100000 {
		t.Fatalf("remaining tabs %v", got)
	}
	clickScrolled(t, tt, "显示 公开课")
	tt.Frame()
	if len(a.hiddenPickTabs) != len(dy.Tabs)-1 || a.tab != 100000 {
		t.Fatal("last visible category should stay selected")
	}
	clickScrolled(t, tt, "恢复默认")
	tt.Frame()
	if len(a.current().HiddenDouyinPickTabs) != 0 || a.tab != 100000 {
		t.Fatal("reset should show all tabs without switching the active tab")
	}
}
