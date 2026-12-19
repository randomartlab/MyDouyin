package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hub"
)

func TestBiliHistorySearch(t *testing.T) {
	page := bili.HistoryPage{HasMore: true, Next: bili.HistoryCursor{Max: 20}}
	for i := range 20 {
		page.Items = append(page.Items, bili.HistoryItem{Video: bili.Video{
			BVID: fmt.Sprint(i), Title: fmt.Sprintf("Go 入门 %d", i), Owner: bili.Author{Name: "Ben"},
		}})
	}
	target := bili.HistoryItem{Video: bili.Video{BVID: "BV1hs0000002", Title: "Go 进阶", Owner: bili.Author{Name: "Alice"}}, Progress: 75 * time.Second}
	svc := &stubBiliService{loggedIn: true, account: bili.Account{MID: 1},
		historyFn: func(_ context.Context, cursor bili.HistoryCursor) (bili.HistoryPage, error) {
			if cursor.Max == 0 {
				return page, nil
			}
			return bili.HistoryPage{Items: []bili.HistoryItem{target}}, nil
		}}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliOpenMineTab(biliMineTabHistory)
	tt.Frame()
	waitUntil(t, a, tt, "first page", func() bool { return tt.HasText("Go 入门 0") })
	if err := tt.Click("搜索观看历史"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyM)
	tt.Type("gO  aLiCe")
	if a.mode != modeBili || tt.HasText("Go 入门 0") || !tt.HasText("载入历史记录中…") {
		t.Fatalf("unexpected search state: %q", tt.Texts())
	}
	tt.Advance(time.Second)
	waitUntil(t, a, tt, "author match on next page", func() bool { return tt.HasText("Go 进阶") })
	tt.Type(" missing")
	if !tt.HasText("没有匹配的观看记录") {
		t.Fatalf("no empty state: %q", tt.Texts())
	}
	if err := tt.Click("清空搜索"); err != nil || !tt.HasText("Go 入门 0") {
		t.Fatalf("clear: %v, %q", err, tt.Texts())
	}
	tt.Type("Alice")
	if err := tt.Click("Go 进阶"); err != nil {
		t.Fatal(err)
	}
	if bp := a.bili.player; bp == nil || bp.video.BVID != target.Video.BVID || bp.resume != target.Progress {
		t.Fatal("filtered history did not resume the selected video")
	}
}

func TestHubHistorySearch(t *testing.T) {
	a := newHubApp(t)
	for _, it := range []hub.Item{
		{Source: hub.Bili, ID: "BV1hs0000001", Title: "Go 进阶", Author: "Alice", Progress: 30 * time.Second},
		{Source: hub.Bili, ID: "b2", Title: "Go 入门", Author: "Alice", Progress: time.Minute, Duration: time.Minute},
		{Source: hub.Bili, ID: "b3", Title: "Go 并发", Author: "Ben", Progress: time.Minute},
		{Source: hub.Hongguo, ID: "h1", Title: "Go 旅行", Author: "ALICE", Progress: time.Minute},
	} {
		a.hub.Record(it)
	}
	tt := newTester(a)
	tt.SetSize(1280, 860)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v, %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	tt.Frame()
	click("历史")
	drainPost(t, a)
	tt.Frame()
	click("搜索观看历史")
	tt.Key(0, ui.KeyM)
	tt.Type("go   aLiCe")
	if a.mode != modeDouyin || tt.HasText("Go 并发") || !tt.HasText("Go 旅行") || !tt.HasText("Go 入门") {
		t.Fatalf("keyword filter: %q", tt.Texts())
	}
	click("B站")
	click("继续观看")
	if !tt.HasText("Go 进阶") || tt.HasText("Go 旅行") || tt.HasText("Go 入门") || tt.HasText("Go 并发") {
		t.Fatalf("stacked filters: %q", tt.Texts())
	}
	click("清空搜索")
	if !tt.HasText("Go 并发") || tt.HasText("Go 入门") || tt.HasText("Go 旅行") {
		t.Fatalf("clear must keep the source and unfinished filters: %q", tt.Texts())
	}
	tt.Type("missing")
	if !tt.HasText("没有匹配的观看记录") {
		t.Fatalf("no empty state: %q", tt.Texts())
	}
	click("清空搜索")
	tt.Type("进阶")
	click("Go 进阶")
	if a.hubUI.open || a.mode != modeBili || a.bili.player == nil || a.bili.player.resume != 30*time.Second {
		t.Fatal("filtered hub item did not resume in MyBili")
	}
}
