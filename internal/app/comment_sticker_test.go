package app

import (
	"errors"
	"testing"

	"douyin/internal/dy"
)

func TestCommentStickerPickerAndSend(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}, posted: make(chan func(), 16), signedIn: true, emoji: map[string]string{"[赞]": "zan"}})
	sh := &sheet{v: dy.Video{ID: "1"}, done: true}
	a.sheet = sh
	a.favoriteStickers = &dmStickerPage{loaded: true, items: []dy.DMSticker{{Name: "小猫", IDStr: "123"}}}
	tt := newTester(a)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("选择表情")
	click("收藏表情包")
	click("小猫")
	if sh.draft.emojiOpen || !tt.HasText("表情包") {
		t.Fatal(tt.Texts())
	}
	click("移除待发图片")
	click("选择表情")
	click("小猫")
	var sent dy.PublishCommentReq
	a.publishComment = func(req dy.PublishCommentReq) (dy.Comment, error) {
		sent = req
		return dy.Comment{}, errors.New("offline")
	}
	click("发送评论")
	drainPosted(t, a.posted)
	tt.Frame()
	if sent.Image != nil || sent.Sticker == nil || sent.Sticker.IDStr != "123" || sent.Text != "" || !tt.HasText("offline") || !tt.HasText("小猫") {
		t.Fatalf("%+v %q", sent, tt.Texts())
	}
	a.publishComment = func(req dy.PublishCommentReq) (dy.Comment, error) { return dy.Comment{ID: "42"}, nil }
	click("发送评论")
	drainPosted(t, a.posted)
	tt.Frame()
	if sh.draft.image != nil || len(sh.items) != 1 {
		t.Fatal("sent draft not cleared")
	}
	a.acctGen++
	click("选择表情")
	if tt.HasText("小猫") || !tt.HasText("暂时加载不到表情") {
		t.Fatal(tt.Texts())
	}
	a.signedIn = false
	tt.Frame()
	tt.Frame()
	if !tt.HasText("登录后发表评论、表情和图片") || tt.HasText("小猫") {
		t.Fatal(tt.Texts())
	}
}
