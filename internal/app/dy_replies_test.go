package app

import (
	"fmt"
	"sync/atomic"
	"testing"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func replyTestPanel(t *testing.T, total, pageSize int) (*app, *ui.Tester, *atomic.Int32) {
	t.Helper()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, signedIn: true, posted: make(chan func(), 8)})
	a.sheet = &sheet{v: dy.Video{ID: "v"}, done: true, items: []dy.Comment{{ID: "root", Text: "原评论", Replies: total}}}
	var calls atomic.Int32
	a.replies = func(_, _ string) dy.Pager[dy.Comment] {
		return func() ([]dy.Comment, error) {
			start := int(calls.Add(1)-1) * pageSize
			var page []dy.Comment
			for i := start; i < min(start+pageSize, total); i++ {
				id := fmt.Sprintf("r%02d", i+1)
				page = append(page, dy.Comment{ID: id, Text: id, Author: "乙"})
			}
			return page, nil
		}
	}
	tt := newTesterSized(a, 1100, 3200) // Keep the action row in view even with 32 replies.
	click(t, tt, fmt.Sprintf("展开 %d 条回复", total))
	drainPosted(t, a.posted)
	tt.Frame()
	return a, tt, &calls
}

func TestRepliesInSteps(t *testing.T) {
	for _, tc := range []struct {
		total, pageSize int
		steps           []int
	}{
		{3, 20, []int{3}},
		{20, 20, []int{5, 10, 20}},
		{32, 20, []int{5, 10, 15, 20, 25, 32}},
		{24, 20, []int{5, 10, 15, 24}},
		{19, 8, []int{5, 8, 13, 19}},
	} {
		t.Run(fmt.Sprint(tc.total), func(t *testing.T) {
			a, tt, calls := replyTestPanel(t, tc.total, tc.pageSize)
			for i, shown := range tc.steps {
				if i > 0 {
					label := "继续展开"
					if shown == tc.total {
						label = "全部展开"
					}
					click(t, tt, label)
					drain(t, a, func() bool { return !a.sheet.threads["root"].fetching })
					tt.Frame()
				}
				if !tt.HasText(fmt.Sprintf("r%02d", shown)) || tt.HasText(fmt.Sprintf("r%02d", shown+1)) {
					t.Fatalf("want %d replies, got %q", shown, tt.Texts())
				}
				if int(calls.Load()) != (shown+tc.pageSize-1)/tc.pageSize || tt.HasText("载入中…") {
					t.Fatalf("%d visible, %d page requests", shown, calls.Load())
				}
			}
			if tt.HasText("继续展开") || tt.HasText("全部展开") {
				t.Fatal("offered more replies after the last one")
			}
			click(t, tt, "收起")
			if tt.HasText("r01") {
				t.Fatal("collapsed replies still visible")
			}
			click(t, tt, fmt.Sprintf("展开 %d 条回复", tc.total))
			if !tt.HasText("r01") || tt.HasText("r06") || tt.HasText("载入中…") {
				t.Fatal("reopening did not reuse the first batch")
			}
		})
	}
}

func TestRepliesShowPublishedReply(t *testing.T) {
	for _, id := range []string{"new", "r17"} {
		t.Run(id, func(t *testing.T) {
			a, tt, _ := replyTestPanel(t, 20, 20)
			a.publishComment = func(req dy.PublishCommentReq) (dy.Comment, error) {
				return dy.Comment{ID: id, Text: req.Text}, nil
			}
			click(t, tt, "回复")
			a.sheet.draft.buf.Set(id)
			tt.Frame()
			click(t, tt, "发送评论")
			drainPosted(t, a.posted)
			tt.Frame()
			if !tt.HasText(id) || !tt.HasText("r05") || tt.HasText("r06") {
				t.Fatalf("posted reply should join the first batch: %q", tt.Texts())
			}
			click(t, tt, "继续展开")
			click(t, tt, "全部展开")
			count := 0
			for _, text := range tt.Texts() {
				if text == id {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("posted reply shown %d times", count)
			}
		})
	}
}
