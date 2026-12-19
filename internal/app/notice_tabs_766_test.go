package app

import (
	"testing"

	"douyin/internal/dy"
)

// The notifications show all, or comments, likes or follows alone, and the
// likes of one work in a row fold into one, each liker counted once (#766).
func TestNoticeTabsAndFoldedLikes(t *testing.T) {
	t.Parallel()
	u := func(id, name string) dy.User { return dy.User{ID: id, Name: name} }
	like := func(who dy.User, others ...dy.User) dy.Notice {
		return dy.Notice{Kind: dy.NoticeLike, User: who, Others: others, Action: "赞了你的作品", Text: "我的作品", VideoID: "v1"}
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.notes = &notes{done: true, items: []dy.Notice{
		{Kind: dy.NoticeComment, User: u("u1", "回复者甲"), Action: "回复了你的评论", Text: "说得好"},
		like(u("u2", "点赞者乙")),
		like(u("u3", "点赞者丙"), u("u4", "点赞者丁")),
		like(u("u2", "点赞者乙")),
		{Kind: dy.NoticeFollow, User: u("u5", "关注者戊"), Action: "关注了你"},
	}}
	tt := newTester(a)
	tt.Frame()
	if !tt.HasText("回复者甲") || !tt.HasText("点赞者乙") || !tt.HasText("等 3 人") || !tt.HasText("关注者戊") || tt.HasText("点赞者丙") {
		t.Fatalf("全部: %q", tt.Texts())
	}
	pick := func(label string) {
		t.Helper()
		if err := tt.Click("通知分类：" + label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	pick("点赞")
	if !tt.HasText("点赞者乙") || !tt.HasText("等 3 人") || tt.HasText("回复者甲") || tt.HasText("关注者戊") {
		t.Fatalf("点赞: %q", tt.Texts())
	}
	pick("评论")
	if !tt.HasText("回复者甲") || !tt.HasText("说得好") || tt.HasText("点赞者乙") {
		t.Fatalf("评论: %q", tt.Texts())
	}
	pick("关注")
	if !tt.HasText("关注者戊") || tt.HasText("回复者甲") {
		t.Fatalf("关注: %q", tt.Texts())
	}
}

// With 点赞不计入通知红点 the bell leaves out the likes among the newest
// unread; those past the loaded page still count (#766).
func TestUnreadBesidesLikes(t *testing.T) {
	top := []dy.Notice{{Kind: dy.NoticeLike}, {Kind: dy.NoticeComment}, {Kind: dy.NoticeLike}, {Kind: dy.NoticeFollow}}
	for _, c := range []struct{ unread, want int }{{0, 0}, {1, 0}, {3, 1}, {4, 2}, {25, 23}} {
		if got := unreadBesidesLikes(top, c.unread); got != c.want {
			t.Errorf("unread %d: got %d, want %d", c.unread, got, c.want)
		}
	}
}
