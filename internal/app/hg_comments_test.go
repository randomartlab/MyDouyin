package app

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

func TestHGReplyRetryKeepsPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cursors []string
		svc := &stubHGService{epRepliesFn: func(_ context.Context, _, _, _, cursor string) (hg.CommentPage, error) {
			cursors = append(cursors, cursor)
			switch len(cursors) {
			case 1:
				return hg.CommentPage{Items: []hg.Comment{{ID: "1", Text: "首条回复"}}, Cursor: "more", HasMore: true}, nil
			case 2:
				return hg.CommentPage{}, context.DeadlineExceeded
			}
			return hg.CommentPage{Items: []hg.Comment{{ID: "2", Text: "第二条回复"}}}, nil
		}}
		a := &app{hg: &hgApp{svc: svc}, posted: make(chan func(), 8)}
		f := newHGCommentFeed("s", "ep")
		f.loaded = true
		f.items = []hg.Comment{{ID: "cm", Text: "评论", ReplyCount: 2}}
		hp := &hgPlayer{series: hg.Series{ID: "s"}, episodes: []hg.Episode{{ID: "ep"}}, epComments: f}
		tt := ui.NewTester(func(c *ui.Context) { a.hgCommentsDrawerBody(c, a.hg, hp) }, 420, 600)
		tt.Frame()
		for i, button := range []string{"展开 2 条回复", "展开更多回复", "重试"} {
			if err := tt.Click(button); err != nil {
				t.Fatal(err)
			}
			drainPost(t, a)
			tt.Frame()
			tt.Frame()
			if !tt.HasText("首条回复") || tt.HasText("请求超时") != (i == 1) {
				t.Fatalf("after %s: %q", button, tt.Texts())
			}
		}
		if !tt.HasText("第二条回复") || len(cursors) != 3 || cursors[1] != "more" || cursors[2] != "more" {
			t.Fatalf("cursors %v, texts %q", cursors, tt.Texts())
		}
	})
}

func TestHGCommentTimeoutAndRetry(t *testing.T) {
	for _, tab := range []int{hgCommentTabEpisode, hgCommentTabSeries} {
		synctest.Test(t, func(t *testing.T) {
			blocked := make(chan struct{})
			defer func() {
				close(blocked)
				synctest.Wait()
			}()
			calls := 0
			load := func(context.Context, string, string) (hg.CommentPage, error) {
				calls++
				if calls == 1 {
					<-blocked // Simulate work outside the HTTP context.
					return hg.CommentPage{Items: []hg.Comment{{Text: "迟到的结果"}}}, nil
				}
				if calls == 2 {
					return hg.CommentPage{}, &hg.PlaybackGatewayError{}
				}
				return hg.CommentPage{}, nil
			}
			svc := &stubHGService{seriesCommentsFn: load, epCommentsFn: func(ctx context.Context, series, ep, cursor string) (hg.CommentPage, error) {
				return load(ctx, series, cursor)
			}}
			hp := &hgPlayer{series: hg.Series{ID: "s"}, episodes: []hg.Episode{{ID: "ep"}}, commentTab: tab}
			a := &app{hg: &hgApp{svc: svc, player: hp}, posted: make(chan func(), 8)}
			tt := ui.NewTester(func(c *ui.Context) { a.hgCommentsDrawerBody(c, a.hg, hp) }, 420, 320)
			tt.Frame()
			time.Sleep(hgRequestTimeout)
			for i, want := range []string{"请求超时", "匿名访问受限，可尝试重置设备或配置签名服务", onOff(tab == hgCommentTabSeries, "暂无剧评", "本集暂无评论")} {
				if i == 2 {
					blocked <- struct{}{}
				}
				synctest.Wait()
				for len(a.posted) > 0 {
					(<-a.posted)()
				}
				tt.Frame()
				tt.Frame()
				if !tt.HasText(want) || tt.HasText("正在加载评论…") || calls != i+1 {
					t.Fatalf("tab %d want %q, got %q (%d calls)", tab, want, tt.Texts(), calls)
				}
				if i < 2 {
					if err := tt.Click("重试"); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}
