package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// coCreatorWorksEnv is 推荐 playing w1 of 作者甲 with TA的作品 beside it,
// 作者甲's works w0 w1 cw w2 loaded, cw a 共创 that Douyin lists among them
// with 发布者乙 as its author and 作者甲 among its co-creators.
func coCreatorWorksEnv(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	rec := stub("推荐", 2)
	rec.list[0].v = dy.Video{ID: "w1", AuthorID: "sec-jia", Author: "作者甲"}
	rec.list[1].v = dy.Video{ID: "rec1", AuthorID: "other", Author: "别人"}
	cw := dy.Video{ID: "cw", AuthorID: "sec-yi", Author: "发布者乙",
		CoCreators: []dy.CoCreator{{User: dy.User{ID: "sec-jia", Name: "作者甲"}, Role: "出镜"}}}
	a := withRoots(&app{pages: []*page{rec}, posted: make(chan func(), 64)})
	a.comments(rec.list[0])
	f := a.sheet.feed(sheetTabAuthor)
	f.items, f.done = []dy.Video{{ID: "w0", AuthorID: "sec-jia", Author: "作者甲"}, rec.list[0].v, cw, {ID: "w2", AuthorID: "sec-jia", Author: "作者甲"}}, true
	tt := newTester(a)
	a.pickSheetTab(a.sheet, sheetTabAuthor)
	for range 4 {
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
	}
	return a, tt
}

// wheelDown steps on over the video, as soon as the last step allows.
func wheelDown(a *app, tt *ui.Tester) {
	a.lastNav = time.Time{}
	tt.Wheel(400, 300, 0, 40)
	settleSheet(tt)
}

func settleSheet(tt *ui.Tester) {
	for range 3 {
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
	}
}

// #1055: stepping through 作者甲's works onto a 共创 whose author Douyin
// names 发布者乙 keeps TA的作品 on 作者甲's works, its head and the steps
// after it too, rather than jumping to the other maker's.
func TestCoCreatorStepKeepsWorksOwner(t *testing.T) {
	a, tt := coCreatorWorksEnv(t)
	wheelDown(a, tt)
	if nowPlaying(a) != "cw" {
		t.Fatalf("a step played %q, want cw", nowPlaying(a))
	}
	if sh := a.sheet; sh == nil || sh.tab != sheetTabAuthor || sh.v.ID != "cw" || !tt.HasText("查看 作者甲 的主页") {
		t.Fatalf("on the 共创, the panel %+v; want 作者甲's TA的作品 beside cw: %q", sh, tt.Texts())
	}
	if a.cur().authorID != "sec-jia" {
		t.Fatalf("stepping opened the works of %q", a.cur().authorID)
	}
	wheelDown(a, tt)
	if nowPlaying(a) != "w2" || a.cur().authorID != "sec-jia" || !tt.HasText("查看 作者甲 的主页") {
		t.Fatalf("the step after the 共创 played %q on the works of %q; want w2 of 作者甲: %q", nowPlaying(a), a.cur().authorID, tt.Texts())
	}
}

// #1055: on that 共创, F and the avatar open its own author's works: they
// ask for 发布者乙's posts, never another maker's.
func TestCoCreatorFOpensMainAuthor(t *testing.T) {
	for _, how := range []string{"F", "头像"} {
		t.Run(how, func(t *testing.T) {
			a, tt := coCreatorWorksEnv(t)
			wheelDown(a, tt)
			if nowPlaying(a) != "cw" {
				t.Fatalf("played %q, want cw", nowPlaying(a))
			}
			if how == "F" {
				tt.Key(0, ui.KeyF)
			} else if err := tt.Click("TA的作品"); err != nil {
				t.Fatal(err)
			}
			settleSheet(tt)
			if sh := a.sheet; sh == nil || sh.tab != sheetTabAuthor || !tt.HasText("查看 发布者乙 的主页") || tt.HasText("查看 作者甲 的主页") {
				t.Fatalf("%s on the 共创: panel %+v; want 发布者乙's TA的作品: %q", how, sh, tt.Texts())
			}
		})
	}
}
