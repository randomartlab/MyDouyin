package app

import (
	"testing"
	"time"

	"douyin/internal/hub"
)

func TestIndependentSearchHistory(t *testing.T) {
	a := newHubApp(t)
	a.hub.RecordSearch("游戏", hub.Bili)
	a.hub.RecordSearch("同名", hub.Bili)
	a.hub.RecordSearch("同名", hub.Douyin)
	a.hub.RecordSearch("舞蹈", hub.Douyin)
	tt := newTester(a)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("搜索")
	if !tt.HasText("游戏") || !tt.HasText("舞蹈") || len(a.hub.Searches(0)) != 3 {
		t.Fatalf("shared history: %q", tt.Texts())
	}
	click("开启独立搜索历史")
	shot(t, tt, "search-isolated.png")
	if tt.HasText("游戏") || !tt.HasText("舞蹈") || !tt.HasText("同名") {
		t.Fatalf("isolated history: %q", tt.Texts())
	}
	a.switchMode(modeBili)
	tt.Frame()
	click("搜索")
	if !tt.HasText("游戏") || tt.HasText("舞蹈") || !tt.HasText("同名") {
		t.Fatalf("other mode: %q", tt.Texts())
	}
	a.switchMode(modeDouyin)
	tt.Frame()
	click("搜索")
	click("删除 同名")
	if tt.HasText("同名") || !tt.HasText("舞蹈") {
		t.Fatalf("delete: %q", tt.Texts())
	}
	click("清空搜索历史")
	if got := a.searchHistory(hub.Bili).Searches(0); len(got) != 2 || got[0].Text != "同名" || got[1].Text != "游戏" || tt.HasText("舞蹈") {
		t.Fatalf("clear crossed modes: %+v %q", got, tt.Texts())
	}
	a.hub.RecordSearch("舞蹈", hub.Douyin)
	a.searchHistory(hub.Bili).ForgetSearch("")
	if got := a.hub.Searches(0); len(got) != 1 || got[0].Text != "舞蹈" {
		t.Fatalf("shared clear dropped isolated search: %+v", got)
	}
}

func TestIndependentSearchSettingsRoundTrip(t *testing.T) {
	a := newHubApp(t)
	a.hub.RecordSearch("剧集", hub.TVBox)
	a.hub.RecordSearch("视频", hub.Douyin)
	a.toggleSearchIsolation(hub.TVBox)
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	a.loadSettings(a.settingsFile)
	check := func() {
		t.Helper()
		if got := a.searchHistory(hub.Douyin).Searches(0); len(got) != 1 || got[0].Text != "视频" {
			t.Fatalf("isolation lost: %+v", got)
		}
	}
	check()
	b, err := a.settingsBackupJSON(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a.toggleSearchIsolation(hub.TVBox)
	if got := a.searchHistory(hub.Douyin).Searches(0); len(got) != 2 {
		t.Fatalf("sharing not restored: %+v", got)
	}
	if _, err = a.restoreSettings(b); err != nil {
		t.Fatal(err)
	}
	check()
}
