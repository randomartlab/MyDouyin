package app

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
	"douyin/internal/hg"
	"douyin/internal/xm"
)

func scrollReadingList(tt *ui.Tester, dy float32) {
	tt.Move(160, 170)
	tt.Wheel(160, 170, 0, dy)
	tt.Advance(time.Second)
	tt.Frame()
}

type pagedXMComments struct {
	xm.Service
	calls *atomic.Int32
}

func (s pagedXMComments) TrackComments(_ context.Context, track string, page int) (xm.CommentPage, error) {
	if track != "track" || page != 2 {
		return xm.CommentPage{}, errors.New("unexpected page")
	}
	if s.calls.Add(1) == 1 {
		return xm.CommentPage{}, errors.New("failed")
	}
	return xm.CommentPage{Items: []xm.Comment{{ID: "next", Content: "第二页"}}}, nil
}

func TestReadingListScroll(t *testing.T) {
	for _, name := range []string{"episode", "series", "detail", "danmaku", "sound"} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			svc := &playerStubHGService{}
			page := func(cursor string) (hg.CommentPage, error) {
				if cursor != "more" {
					return hg.CommentPage{}, errors.New("unexpected cursor")
				}
				if calls.Add(1) == 1 {
					return hg.CommentPage{}, errors.New("failed")
				}
				return hg.CommentPage{Items: []hg.Comment{{ID: "next", Text: "第二页"}}}, nil
			}
			svc.epCommentsFn = func(_ context.Context, _, _, cursor string) (hg.CommentPage, error) { return page(cursor) }
			svc.seriesCommentsFn = func(_ context.Context, _, cursor string) (hg.CommentPage, error) { return page(cursor) }
			svc.danmakuFn = func(_ context.Context, _, _ string, _ int64, cursor string) (hg.DanmakuPage, error) {
				if cursor != "more" {
					return hg.DanmakuPage{}, errors.New("unexpected cursor")
				}
				if calls.Add(1) == 1 {
					return hg.DanmakuPage{}, errors.New("failed")
				}
				return hg.DanmakuPage{Items: []hg.Danmaku{{ID: "next", Text: "第二页"}}}, nil
			}
			hp := &hgPlayer{series: hg.Series{ID: "s"}, episodes: []hg.Episode{{ID: "ep"}}, dmLoaded: true, dmHasMore: true, dmCursor: "more"}
			a := &app{posted: make(chan func(), 8), hg: &hgApp{svc: svc, player: hp, img: &images{}}, xm: &xmApp{svc: pagedXMComments{calls: &calls}}}
			feed := newHGCommentFeed("s", "ep")
			hp.epComments = feed
			detail := &hgPage{seriesID: "s", reviews: feed}
			if name == "series" || name == "detail" {
				feed.episodeID = ""
				hp.seriesComments, hp.commentTab = feed, hgCommentTabSeries
			}
			feed.loaded, feed.hasMore, feed.cursor = true, true, "more"
			cm := &a.xm.comments
			cm.trackID, cm.loaded, cm.hasMore, cm.page = "track", true, true, 1
			for i := range 24 {
				id := strconv.Itoa(i)
				feed.items = append(feed.items, hg.Comment{ID: id, Text: id})
				hp.danmaku = append(hp.danmaku, hg.Danmaku{ID: id, Text: id})
				cm.items = append(cm.items, xm.Comment{ID: id, Content: id})
			}
			loading := func() bool { return feed.loading || hp.dmLoading || cm.loading }
			tt := ui.NewTester(func(c *ui.Context) {
				switch name {
				case "detail":
					a.hgDetailView(c, a.hg, detail)
				case "danmaku":
					a.hgDanmakuDrawerBody(c, hp)
				case "sound":
					a.xmCommentsPanel(c, a.xm)
				default:
					a.hgCommentsDrawerBody(c, a.hg, hp)
				}
			}, 420, 320)
			scrollReadingList(tt, 50)
			if loading() {
				t.Fatal("requested too far from end")
			}
			scrollReadingList(tt, 5000)
			if !loading() {
				t.Fatal("no request at end")
			}
			scrollReadingList(tt, -5000)
			scrollReadingList(tt, 5000)
			finish := func() {
				t.Helper()
				select {
				case apply := <-a.posted:
					apply()
					tt.Frame()
				case <-time.After(time.Second):
					t.Fatal("missing result")
				}
			}
			finish()
			scrollReadingList(tt, -5000)
			scrollReadingList(tt, 5000)
			if loading() || calls.Load() != 1 {
				t.Fatal("automatically retried failure")
			}
			tt.Click("重试")
			if !loading() {
				t.Fatal("missing manual retry")
			}
			finish()
			scrollReadingList(tt, 5000)
			if loading() || !tt.HasText("第二页") || calls.Load() != 2 {
				t.Fatal("expected one appended page")
			}
		})
	}
}

func TestHGFirstCommentPageWaitsForRetry(t *testing.T) {
	for _, tab := range []int{hgCommentTabEpisode, hgCommentTabSeries} {
		hp := &hgPlayer{series: hg.Series{ID: "s"}, episodes: []hg.Episode{{ID: "ep"}}, commentTab: tab}
		hp.epComments = newHGCommentFeed("s", "ep")
		hp.seriesComments = newHGCommentFeed("s", "")
		hp.epComments.err, hp.seriesComments.err = "failed", "failed"
		a := &app{hg: &hgApp{svc: &stubHGService{}, player: hp}}
		tt := ui.NewTester(func(c *ui.Context) { a.hgCommentsDrawerBody(c, a.hg, hp) }, 420, 320)
		tt.Frame()
		if hp.epComments.loading || hp.seriesComments.loading || !tt.HasText("重试") {
			t.Fatalf("tab %d retried on redraw", tab)
		}
	}
}

func TestFanqieListScroll(t *testing.T) {
	for _, name := range []string{"comments", "books", "rank"} {
		t.Run(name, func(t *testing.T) {
			a := &app{fq: &fqApp{}}
			th := &fqCommentThread{loaded: true, hasMore: true}
			l := newFQBookList()
			l.loaded, l.hasMore = true, true
			for i := range 24 {
				id := strconv.Itoa(i)
				th.items = append(th.items, fq.Comment{ID: id, Text: id, ReplyCount: 1})
				l.items = append(l.items, fq.BookSummary{BookID: id, Title: id})
			}
			calls := 0
			more := func() { calls++; th.loading, l.loading = true, true }
			tt := ui.NewTester(func(c *ui.Context) {
				switch name {
				case "comments":
					a.fqCommentThreadView(c, a.fq, th, fqReaderPalette{}, "book", "", nil, nil, more, nil)
				case "books":
					a.fqBookGrid(c, a.fq, "mall", l, "", more, more)
				case "rank":
					a.fqRankedBookList(c, a.fq, "cat", l.items, &l.list, l.loading, l.loaded, l.hasMore, l.err, more, more)
				}
			}, 420, 320)
			scrollReadingList(tt, 50)
			if calls != 0 {
				t.Fatal("requested too far from end")
			}
			scrollReadingList(tt, 10000)
			scrollReadingList(tt, -10000)
			scrollReadingList(tt, 10000)
			if calls != 1 {
				t.Fatalf("loading: got %d requests", calls)
			}
			th.loading, l.loading = false, false
			th.err, l.err = "failed", "failed"
			scrollReadingList(tt, -10000)
			scrollReadingList(tt, 10000)
			if calls != 1 {
				t.Fatal("automatically retried failure")
			}
			tt.Click("重试")
			if calls != 2 {
				t.Fatal("missing manual retry")
			}
		})
	}
}
