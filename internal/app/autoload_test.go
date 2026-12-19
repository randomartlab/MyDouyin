package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/fq"
	"douyin/internal/hg"
)

// A 相关推荐 list too short to scroll fills itself a page at a time, without
// a press on 更多, and stops after autoLoadFills pages while its end never
// left the view: a source of tiny pages is not drained. 更多 stays for the
// rest (#893).
func TestAutoLoadFillsShortList(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 8)})
	var calls int
	sh := &sheet{done: true, tab: sheetTabRelated, v: dy.Video{ID: "v"}}
	sh.rel = &sheetFeed{
		items: []dy.Video{{ID: "r1", Desc: "相关一"}, {ID: "r2", Desc: "相关二"}},
		next: func() ([]dy.Video, error) {
			calls++
			return []dy.Video{{ID: fmt.Sprint("n", calls), Desc: fmt.Sprint("后续", calls)}}, nil
		},
	}
	tt := ui.NewTester(func(c *ui.Context) { a.commentPanel(c, sh, sideW(1100)) }, 1100, 760)
	if sh.rel.busy {
		t.Fatal("loaded before the end stayed in view")
	}
	for range autoLoadFills + 2 {
		tt.Advance(time.Second)
		if !sh.rel.busy {
			break
		}
		drainPost(t, a)
		tt.Frame()
	}
	if calls != autoLoadFills || len(sh.rel.items) != 2+autoLoadFills {
		t.Fatalf("%d pages loaded by themselves, %d videos; want %d pages", calls, len(sh.rel.items), autoLoadFills)
	}
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("no 更多 once the list stopped: %v", err)
	}
	drainPost(t, a)
	if calls != autoLoadFills+1 {
		t.Fatalf("更多 loaded %d pages in all", calls)
	}
}

// Pages that bring no new comments stop the list after autoLoadStalls of
// them, and a failed page waits for 重试: neither is asked for again and
// again. 加载更多 and 重试 still load at a press.
func TestAutoLoadStopsOnEmptyPagesAndFailure(t *testing.T) {
	a := &app{fq: &fqApp{}}
	th := &fqCommentThread{loaded: true, hasMore: true, items: []fq.Comment{{ID: "1", Text: "一"}, {ID: "2", Text: "二"}}}
	calls := 0
	more := func() { calls++; th.loading = true }
	tt := ui.NewTester(func(c *ui.Context) {
		a.fqCommentThreadView(c, a.fq, th, fqReaderPalette{}, "book", "", nil, nil, more, nil)
	}, 420, 640)
	answer := func(err string) {
		t.Helper()
		th.loading, th.err = false, err
		tt.Frame()
	}
	for range autoLoadStalls + 2 {
		tt.Advance(time.Second)
		if th.loading {
			answer("") // a page with nothing new, and more said to come
		}
	}
	if calls != autoLoadStalls {
		t.Fatalf("asked %d times for empty pages, want %d", calls, autoLoadStalls)
	}
	if err := tt.Click("加载更多"); err != nil || calls != autoLoadStalls+1 {
		t.Fatalf("加载更多 after the stall: %v, %d calls", err, calls)
	}
	answer("failed")
	tt.Advance(time.Second)
	tt.Advance(time.Second)
	if th.loading || calls != autoLoadStalls+1 {
		t.Fatal("retried a failed page by itself")
	}
	if err := tt.Click("重试"); err != nil || calls != autoLoadStalls+2 {
		t.Fatalf("重试: %v, %d calls", err, calls)
	}
}

// 更多通知 is gone from the press: the notifications load on as their end
// shows. A failed page says why and offers 重试, and is not asked again by
// itself.
func TestNotesLoadByThemselves(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 8)})
	var calls atomic.Int32
	n := &notes{items: []dy.Notice{{User: dy.User{Name: "甲"}, Action: "赞了你的作品"}}}
	n.next = func() ([]dy.Notice, error) {
		if calls.Add(1) == 1 {
			return []dy.Notice{{User: dy.User{Name: "乙"}, Action: "关注了你"}}, nil
		}
		return nil, errors.New("通知没载入")
	}
	a.notes = n
	tt := ui.NewTester(func(c *ui.Context) { a.notePanel(c, n) }, 400, 700)
	tt.Advance(time.Second)
	if !n.fetching {
		t.Fatal("notifications did not load on by themselves")
	}
	drainPost(t, a)
	tt.Frame()
	if !tt.HasText("乙") {
		t.Fatalf("second page: %q", tt.Texts())
	}
	tt.Advance(time.Second)
	drainPost(t, a)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Advance(time.Second)
	if n.fetching || calls.Load() != 2 || !tt.HasText("通知没载入") {
		t.Fatalf("after a failure: fetching %v, %d calls, %q", n.fetching, calls.Load(), tt.Texts())
	}
	if err := tt.Click("重试"); err != nil || !n.fetching {
		t.Fatalf("重试: %v", err)
	}
}

// An open reply thread loads its next page by itself only while its 展开更多
// row shows: a thread scrolled out of sight asks nothing, and one in sight
// stops after autoLoadFills pages, its link still there for more, until the
// user scrolls away and back.
func TestReplyThreadLoadsWhileInView(t *testing.T) {
	t.Run("only in view", func(t *testing.T) {
		var asked []string
		svc := &stubHGService{epRepliesFn: func(_ context.Context, _, _, commentID, _ string) (hg.CommentPage, error) {
			asked = append(asked, commentID)
			return hg.CommentPage{}, nil
		}}
		a := &app{hg: &hgApp{svc: svc}, posted: make(chan func(), 8)}
		f := newHGCommentFeed("s", "ep")
		f.loaded = true
		for i := range 24 {
			id := strconv.Itoa(i)
			f.items = append(f.items, hg.Comment{ID: id, Text: "评论" + id, ReplyCount: 50})
		}
		for _, id := range []string{"0", "23"} {
			f.threads[id] = &hgReplyThread{open: true, loaded: true, hasMore: true, cursor: "c",
				items: []hg.Comment{{ID: "r" + id, Text: "回复" + id}}}
		}
		hp := &hgPlayer{series: hg.Series{ID: "s"}, episodes: []hg.Episode{{ID: "ep"}}, epComments: f}
		tt := ui.NewTester(func(c *ui.Context) { a.hgCommentsDrawerBody(c, a.hg, hp) }, 420, 320)
		tt.Advance(time.Second)
		if !f.threads["0"].loading || f.threads["23"].loading {
			t.Fatalf("loading: thread in view %v, out of view %v", f.threads["0"].loading, f.threads["23"].loading)
		}
		drainPost(t, a)
		if len(asked) != 1 || asked[0] != "0" {
			t.Fatalf("asked replies of %q", asked)
		}
	})
	t.Run("capped", func(t *testing.T) {
		var calls int
		svc := &stubHGService{epRepliesFn: func(_ context.Context, _, _, _, cursor string) (hg.CommentPage, error) {
			calls++
			next := fmt.Sprint("c", calls)
			return hg.CommentPage{Items: []hg.Comment{{ID: next, Text: "回复" + next}}, Cursor: next, HasMore: true}, nil
		}}
		a := &app{hg: &hgApp{svc: svc}, posted: make(chan func(), 8)}
		f := newHGCommentFeed("s", "ep")
		f.loaded = true
		f.items = []hg.Comment{{ID: "cm", Text: "评论", ReplyCount: 500}}
		for i := range 30 {
			f.items = append(f.items, hg.Comment{ID: strconv.Itoa(i), Text: "其他评论" + strconv.Itoa(i)})
		}
		th := &hgReplyThread{open: true, loaded: true, hasMore: true, cursor: "c0", items: []hg.Comment{{ID: "c0", Text: "回复c0"}}}
		f.threads["cm"] = th
		hp := &hgPlayer{series: hg.Series{ID: "s"}, episodes: []hg.Episode{{ID: "ep"}}, epComments: f}
		tt := ui.NewTester(func(c *ui.Context) { a.hgCommentsDrawerBody(c, a.hg, hp) }, 420, 900)
		for range autoLoadFills + 3 {
			tt.Advance(time.Second)
			if !th.loading {
				break
			}
			drainPost(t, a)
			tt.Frame()
		}
		if calls != autoLoadFills || len(th.items) != 1+autoLoadFills {
			t.Fatalf("%d reply pages by themselves, %d replies; want %d pages", calls, len(th.items), autoLoadFills)
		}
		if err := tt.Click("展开更多回复"); err != nil {
			t.Fatal(err)
		}
		drainPost(t, a)
		if calls != autoLoadFills+1 {
			t.Fatalf("展开更多回复 loaded %d pages in all", calls)
		}
		tt.Frame()
		tt.Advance(time.Second)
		if th.loading {
			t.Fatal("loaded on past the cap without a scroll")
		}
		scrollReadingList(tt, 5000)
		scrollReadingList(tt, -5000)
		tt.Advance(time.Second)
		if !th.loading {
			t.Fatal("scrolling away and back did not load on")
		}
		drainPost(t, a)
	})
}
