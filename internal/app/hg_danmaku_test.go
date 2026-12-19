package app

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

func TestHGDanmakuEmptyWindows(t *testing.T) {
	for _, tc := range []struct {
		name            string
		first           hg.DanmakuPage
		message, button string
		wantCursors     []string
	}{
		{"empty episode", hg.DanmakuPage{}, "本集暂无弹幕", "", []string{""}},
		{"total only", hg.DanmakuPage{Total: 16}, "暂未获取到可显示的弹幕", "重新加载", []string{"", ""}},
		{"blank window", hg.DanmakuPage{Total: 16, Items: []hg.Danmaku{{Text: "  "}}, HasMore: true, Cursor: "next"}, "后续弹幕", "", []string{"", "next"}},
		{"timeout on next", hg.DanmakuPage{Total: 16, HasMore: true, Cursor: "next"}, "请求超时", "重试", []string{"", "next", "next"}},
		{"stalled cursor", hg.DanmakuPage{Total: 16, HasMore: true, Cursor: "next"}, "暂未获取到可显示的弹幕", "重新加载", []string{"", "next", ""}},
		{"empty limit", hg.DanmakuPage{Total: 16, HasMore: true, Cursor: "1"}, "暂未获取到可显示的弹幕", "加载更多弹幕", []string{"", "1", "2", "3", "4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cursors []string
			svc := &playerStubHGService{danmakuFn: func(_ context.Context, _, _ string, _ int64, cursor string) (hg.DanmakuPage, error) {
				cursors = append(cursors, cursor)
				if len(cursors) == 1 {
					return tc.first, nil
				}
				if len(cursors) < len(tc.wantCursors) {
					switch tc.name {
					case "timeout on next":
						return hg.DanmakuPage{}, context.DeadlineExceeded
					case "stalled cursor":
						return tc.first, nil
					case "empty limit":
						return hg.DanmakuPage{HasMore: true, Cursor: fmt.Sprint(len(cursors))}, nil
					}
				}
				return hg.DanmakuPage{Items: []hg.Danmaku{{Text: "后续弹幕"}}}, nil
			}}
			hp := &hgPlayer{series: hg.Series{ID: "s"}, episodes: []hg.Episode{{ID: "ep"}}}
			a := &app{dmOff: true, posted: make(chan func(), 8), hg: &hgApp{svc: svc, player: hp}}
			tt := ui.NewTester(func(c *ui.Context) { a.hgDanmakuDrawerBody(c, hp) }, 420, 320)
			settle := func() {
				t.Helper()
				tt.Frame()
				waitUntil(t, a, tt, "danmaku", func() bool { return !hp.dmLoading })
				tt.Frame()
			}
			settle()
			countLabel := fmt.Sprintf("共 16 条 · 已获取 %d 条", len(hp.danmaku))
			if !tt.HasText(tc.message) || (tc.first.Total > 0 && (tt.HasText("本集暂无弹幕") || !tt.HasText(countLabel))) {
				t.Fatalf("got %q", tt.Texts())
			}
			if tc.button != "" {
				if err := tt.Click(tc.button); err != nil {
					t.Fatal(err)
				}
				settle()
				if !tt.HasText("后续弹幕") {
					t.Fatalf("after %s: %q", tc.button, tt.Texts())
				}
			}
			if !slices.Equal(cursors, tc.wantCursors) {
				t.Fatalf("cursors %q, want %q", cursors, tc.wantCursors)
			}
		})
	}
}

// Hongguo counts an episode's 弹幕 but serves each device only a curated
// share of them, the same share on every read. On a lightly watched episode
// that share is often nothing (#1018): on 2026-12-18 an episode counting 17
// served none to 4 of 8 fresh devices or to a signed-in account, and one to
// the other 4. The drawer says so instead of reading as a failed load.
func TestHGDanmakuCountedButNotServed(t *testing.T) {
	const servedNone = "红果只向每台设备下发部分精选弹幕，本集没有下发到这台设备的弹幕"
	for _, tc := range []struct {
		name    string
		pages   []hg.DanmakuPage
		explain bool
	}{
		// What ListDanmaku returned live for the 98-second episode: the
		// 0–64 s window, then the last one, neither with a row.
		{"counted, none served", []hg.DanmakuPage{
			{Total: 17, HasMore: true, Cursor: "m1.window-64000"},
			{Total: 17},
		}, true},
		{"windows left to read", []hg.DanmakuPage{
			{Total: 17, HasMore: true, Cursor: "1"},
			{Total: 17, HasMore: true, Cursor: "2"},
			{Total: 17, HasMore: true, Cursor: "3"},
			{Total: 17, HasMore: true, Cursor: "4"},
		}, false},
		{"nothing counted", []hg.DanmakuPage{{}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			svc := &playerStubHGService{danmakuFn: func(context.Context, string, string, int64, string) (hg.DanmakuPage, error) {
				calls++
				return tc.pages[min(calls, len(tc.pages))-1], nil
			}}
			hp := &hgPlayer{series: hg.Series{ID: "s"}, episodes: []hg.Episode{{ID: "ep"}}}
			a := &app{dmOff: true, posted: make(chan func(), 8), hg: &hgApp{svc: svc, player: hp}}
			tt := ui.NewTester(func(c *ui.Context) { a.hgDanmakuDrawerBody(c, hp) }, 420, 320)
			tt.Frame()
			waitUntil(t, a, tt, "danmaku", func() bool { return !hp.dmLoading })
			tt.Frame()
			if calls != len(tc.pages) {
				t.Fatalf("read %d pages, want %d", calls, len(tc.pages))
			}
			if got := tt.HasText(servedNone); got != tc.explain {
				t.Fatalf("explains=%v, want %v: %q", got, tc.explain, tt.Texts())
			}
		})
	}
}
