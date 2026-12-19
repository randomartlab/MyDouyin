package app

import (
	"slices"
	"testing"
)

func TestBiliDockSettings(t *testing.T) {
	a, tt, _ := newBiliTestApp(t, &stubBiliService{})
	file := a.settingsFile
	a.loadSettings(file)
	b := a.ensureBili()
	want := []string{"hist", "watchlater", "downloads", "home", "dynamic", "popular", "rank", "pgc", "live", "live-following", "mine"}
	if got := a.biliSidebar.ordered(); !slices.Equal(got, want) || len(a.biliSidebar.hidden) != 0 {
		t.Fatalf("default sidebar = %v hidden %v", got, a.biliSidebar.hidden)
	}
	a.openModeSettings(modeBili)
	tt.Frame()
	if !tt.HasText("B 站侧栏") {
		t.Fatalf("missing sidebar settings: %q", tt.Texts())
	}
	for _, label := range []string{"历史 下移", "显示 历史", "显示 稍后再看", "显示 下载列表", "热门 上移", "显示 首页"} {
		clickScrolled(t, tt, label)
		tt.Frame()
	}
	if b.root != biliRootPopular {
		t.Fatalf("expected first visible page after hiding home, got %v", b.root)
	}
	flushTestSettings(t, a)
	next, _, _ := newBiliTestApp(t, &stubBiliService{})
	next.loadSettings(file)
	if next.ensureBili().root != biliRootPopular || !slices.Equal(next.current().HiddenBiliDock, []string{"watchlater", "hist", "downloads", "home"}) {
		t.Fatalf("reloaded root %v, hidden %v", next.bili.root, next.current().HiddenBiliDock)
	}
	for _, id := range want[4:] {
		a.biliSidebar.hide(id, true, nil)
	}
	if a.biliSidebar.visiblePageCount(nil) != 1 || a.firstBiliRoot() != biliRootMine {
		t.Fatal("last page must stay visible")
	}
	tt.Frame()
	clickScrolled(t, tt, "恢复默认")
	tt.Frame()
	if s := a.current(); s.BiliDockOrder != nil || s.HiddenBiliDock != nil {
		t.Fatalf("reset left %v %v", s.BiliDockOrder, s.HiddenBiliDock)
	}
}
