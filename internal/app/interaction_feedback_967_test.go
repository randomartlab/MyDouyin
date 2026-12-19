package app

import (
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// #967: in 清屏 and full screen the rail and its icons are hidden, so a like,
// a save or a follow by key says what it did, its undoing too, and a double
// click on a video already liked still bursts its heart.
func TestInteractionsSayWhatTheyDidInClearAndFullScreen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		enter func(a *app)
	}{
		{"清屏", func(a *app) { a.setClear(true) }},
		{"全屏", func(a *app) { a.setFullScreen(true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := stub("推荐", 1)
			p.list[0].v = dy.Video{ID: "42", Author: "博主甲", AuthorID: "sec-author", AuthorUID: "uid-author", Likes: 10, Collects: 5}
			ready(t, p.list[0])
			s := p.list[0]
			a := withRoots(&app{pages: []*page{p}, mode: modeDouyin, signedIn: true, posted: make(chan func(), 16),
				me:          dy.User{ID: "sec-me"},
				setFollowed: func(_, _ string, on bool) (int, error) { return onOff(on, 1, 0), nil },
			})
			a.setLiked = func(string, bool) error { return nil }
			a.setSaved = func(dy.Video, bool) error { return nil }
			tc.enter(a)
			tt := newTester(a)
			a.now = tt.Now
			tt.Frame()
			says := func(key ui.Key, want string) {
				t.Helper()
				tt.Key(0, key)
				waitFor(t, a, tt, func() bool { return tt.HasText(want) })
				tt.Advance(5 * time.Second) // the toast gone before the next one
			}
			says(ui.KeyZ, "已点赞")
			says(ui.KeyZ, "已取消点赞")
			says(ui.KeyC, "已收藏")
			says(ui.KeyC, "已取消收藏")
			says(ui.KeyG, "已关注 博主甲")
			says(ui.KeyG, "已取消关注")
			if s.v.Liked || s.v.Saved || a.followStatus("sec-author", 0) != 0 {
				t.Fatalf("each undone: liked %v saved %v follow %d", s.v.Liked, s.v.Saved, a.followStatus("sec-author", 0))
			}

			says(ui.KeyZ, "已点赞")
			pb := a.pictureBounds
			x, y := pb.X+pb.W/2, pb.Y+pb.H/2
			tt.ClickAt(x, y)
			tt.ClickAt(x, y)
			tt.Advance(200 * time.Millisecond) // the heart grown in
			img := tt.Image()
			k := float32(img.Bounds().Dx()) / 1100
			r, g, b, _ := img.At(int(x*k), int(y*k)).RGBA()
			if !s.v.Liked || r>>8 < 200 || g>>8 > 90 || b>>8 > 130 {
				t.Fatalf("a double click on a liked video: liked %v, picture under it rgb(%d,%d,%d), want the red heart", s.v.Liked, r>>8, g>>8, b>>8)
			}
		})
	}
}

// #967: a comment's like and its undoing say so as the heart beside it turns.
func TestCommentLikeSaysWhatItDid(t *testing.T) {
	feed := stub("推荐", 1)
	ready(t, feed.list[0])
	a := withRoots(&app{pages: []*page{feed}, posted: make(chan func(), 8)})
	a.likeComment = func(string, string, bool, bool) error { return nil }
	a.sheet = &sheet{total: 1, done: true, v: dy.Video{ID: "v1"}, items: []dy.Comment{{ID: "c1", Author: "甲", Text: "第一条", Likes: 9}}}
	a.setFullScreen(true)
	tt := newTester(a)
	a.now = tt.Now
	tt.Frame()
	for _, step := range []struct{ press, want string }{{"赞评论", "已赞评论"}, {"取消赞评论", "已取消评论赞"}} {
		if err := tt.Click(step.press); err != nil {
			t.Fatal(err)
		}
		waitFor(t, a, tt, func() bool { return tt.HasText(step.want) && !a.sheet.liking["c1"] })
		tt.Advance(5 * time.Second)
	}
}
