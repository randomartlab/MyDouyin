package app

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// commentShareWindow is a signed-in window showing vid1's comments, a comment
// 甲 said and a reply 乙 said under it, with fakes for Douyin's share list,
// its video share, its chats and its direct messages.
type commentShareWindow struct {
	t      *testing.T
	a      *app
	tt     *ui.Tester
	sh     *sheet
	mu     sync.Mutex
	shared []string // video|sharee ID
	dms    []string // chat ID|text
	fail   map[string]error
	toasts []string
}

func newCommentShareWindow(t *testing.T) *commentShareWindow {
	w := &commentShareWindow{t: t, fail: map[string]error{}}
	friends := []dy.Sharee{{ID: "sec-ming", Name: "小明"}, {ID: "777", Name: "周末群", Group: true}, {ID: "sec-hong", Name: "小红"}}
	chats := []dy.Chat{{ID: "conv-ming", ShortID: 11, Peer: dy.User{ID: "sec-ming"}}, {ID: "conv-group", ShortID: 777, Group: true},
		{ID: "conv-hong", ShortID: 12, Peer: dy.User{ID: "sec-hong"}}}
	w.a = withRoots(&app{
		pages:          []*page{stub("推荐", 1)},
		signedIn:       true,
		posted:         make(chan func(), 16),
		friendsToShare: func() ([]dy.Sharee, error) { return friends, nil },
		sendShare: func(v dy.Video, u dy.Sharee) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			if err := w.fail[u.ID]; err != nil {
				return err
			}
			w.shared = append(w.shared, v.ID+"|"+u.ID)
			return nil
		},
		fetchDMs: func() ([]dy.Chat, error) { return chats, nil },
		sendDM: func(ch dy.Chat, text string) (dy.Message, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.dms = append(w.dms, ch.ID+"|"+text)
			return dy.Message{Text: text, Mine: true}, nil
		},
	})
	reply := dy.Comment{ID: "r1", Author: "乙", Text: "楼中楼的回复", Time: time.Now()}
	w.sh = &sheet{
		v:       dy.Video{ID: "vid1"},
		total:   1,
		done:    true,
		items:   []dy.Comment{{ID: "c1", Author: "甲", Text: "这条评论值得一看", Replies: 1, Likes: 3, Time: time.Now()}},
		threads: map[string]*thread{"c1": {cid: "c1", items: []dy.Comment{reply}, open: true, done: true}},
	}
	w.a.sheet = w.sh
	w.tt = newTester(w.a)
	w.tt.Frame()
	return w
}

// settle runs what the background posts back once, keeping its toast.
func (w *commentShareWindow) settle(what string) {
	w.t.Helper()
	select {
	case fn := <-w.a.posted:
		fn()
		if w.a.toast != "" {
			w.toasts = append(w.toasts, w.a.toast)
		}
		w.tt.Frame()
	case <-time.After(2 * time.Second):
		w.t.Fatalf("%s: nothing came back", what)
	}
}

func (w *commentShareWindow) sent() ([]string, []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.shared), slices.Clone(w.dms)
}

// A comment and a reply each have 分享 beside 回复 and the like count; it
// opens a panel showing the comment, a 附言 quoting it, and whom Douyin's
// share panel offers (#1016).
func TestCommentShareButtonOpensPanel1016(t *testing.T) {
	t.Parallel()
	w := newCommentShareWindow(t)
	a, tt := w.a, w.tt

	share, ok := tt.Find("分享甲的评论")
	reply, ok2 := tt.Find("回复")
	like, ok3 := tt.Find("赞评论")
	if !ok || !ok2 || !ok3 {
		t.Fatalf("the comment's 分享, 回复 and like: %v %v %v %q", ok, ok2, ok3, tt.Texts())
	}
	if share.X <= reply.X || share.X >= like.X || share.Y+share.H/2 < reply.Y || share.Y+share.H/2 > reply.Y+reply.H {
		t.Fatalf("分享 should sit between 回复 and the like, on their line: reply %+v share %+v like %+v", reply, share, like)
	}
	if _, ok := tt.Find("分享乙的评论"); !ok {
		t.Fatalf("the reply has no 分享: %q", tt.Texts())
	}

	if err := tt.Click("分享乙的评论"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	w.settle("the share list")
	if a.cmShare == nil || a.cmShare.cm.ID != "r1" {
		t.Fatalf("the reply's 分享 should open its panel: %+v", a.cmShare)
	}
	for _, s := range []string{"分享评论", "楼中楼的回复", "小明", "周末群", "复制评论"} {
		if !tt.HasText(s) {
			t.Fatalf("the panel lacks %q: %q", s, tt.Texts())
		}
	}
	if a.cmShare.note != "「乙」的评论：楼中楼的回复" {
		t.Fatalf("附言 = %q, want the reply quoted", a.cmShare.note)
	}
	if !a.mainVideo.off {
		t.Fatal("the panel should put the native video away, which would draw over it")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.cmShare != nil {
		t.Fatal("Escape should close the panel")
	}
}

// Sending to a friend or a group shares the video through the outbox, then
// the edited 附言 in the chat with them; the button says how it went, and a
// failed share says why and can be tried again (#1016).
func TestCommentShareSendsVideoAndNote1016(t *testing.T) {
	t.Parallel()
	w := newCommentShareWindow(t)
	a, tt := w.a, w.tt
	if err := tt.Click("分享甲的评论"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	w.settle("the share list")

	a.cmShare.note = "你看这条评论：「甲」说这条评论值得一看"
	if err := tt.Click("把评论分享给小明"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.cmShare.state["sec-ming"] != "sending" || !tt.HasText("发送中…") && !tt.HasText("已分享") {
		t.Fatalf("the button should show the send: %q %q", a.cmShare.state["sec-ming"], tt.Texts())
	}
	w.settle("the share to 小明")
	shared, dms := w.sent()
	if !slices.Equal(shared, []string{"vid1|sec-ming"}) || !slices.Equal(dms, []string{"conv-ming|你看这条评论：「甲」说这条评论值得一看"}) {
		t.Fatalf("shared %q dms %q", shared, dms)
	}
	if !tt.HasText("已分享") || !slices.Contains(w.toasts, "已把评论分享给小明") {
		t.Fatalf("feedback: toasts %q texts %q", w.toasts, tt.Texts())
	}

	if err := tt.Click("把评论分享给周末群"); err != nil {
		t.Fatal(err)
	}
	w.settle("the share to the group")
	shared, dms = w.sent()
	if shared[len(shared)-1] != "vid1|777" || dms[len(dms)-1] != "conv-group|你看这条评论：「甲」说这条评论值得一看" {
		t.Fatalf("the group's share: shared %q dms %q", shared, dms)
	}

	w.mu.Lock()
	w.fail["sec-hong"] = errors.New("网络不通")
	w.mu.Unlock()
	if err := tt.Click("把评论分享给小红"); err != nil {
		t.Fatal(err)
	}
	w.settle("the failed share")
	if !slices.Contains(w.toasts, "没分享给小红：网络不通") || a.cmShare.state["sec-hong"] != "" {
		t.Fatalf("a failed share should say why and be free to retry: toasts %q state %q", w.toasts, a.cmShare.state["sec-hong"])
	}
	if _, dms := w.sent(); len(dms) != 2 {
		t.Fatalf("a failed video share sent its 附言 anyway: %q", dms)
	}

	w.mu.Lock()
	delete(w.fail, "sec-hong")
	w.mu.Unlock()
	a.cmShare.note = "  "
	if err := tt.Click("把评论分享给小红"); err != nil {
		t.Fatal(err)
	}
	w.settle("the retry with no 附言")
	shared, dms = w.sent()
	if shared[len(shared)-1] != "vid1|sec-hong" || len(dms) != 2 {
		t.Fatalf("an empty 附言 should send the video alone: shared %q dms %q", shared, dms)
	}
}

// 复制评论 copies who said what with the video's link (#1016).
func TestCommentShareCopiesComment1016(t *testing.T) {
	var copied []string
	old := copyText
	t.Cleanup(func() { copyText = old })
	copyText = func(s string) error { copied = append(copied, s); return nil }

	w := newCommentShareWindow(t)
	if err := w.tt.Click("分享甲的评论"); err != nil {
		t.Fatal(err)
	}
	w.tt.Frame()
	w.settle("the share list")
	if err := w.tt.Click("复制评论"); err != nil {
		t.Fatal(err)
	}
	want := "「甲」的评论：这条评论值得一看\nhttps://www.douyin.com/video/vid1"
	if !slices.Equal(copied, []string{want}) || w.a.cmShare == nil {
		t.Fatalf("copied %q, want %q with the panel still open", copied, want)
	}
	w.tt.Frame()
	if !w.tt.HasText("已复制评论和视频链接") {
		t.Fatalf("no toast for the copy: %q", w.tt.Texts())
	}
}
