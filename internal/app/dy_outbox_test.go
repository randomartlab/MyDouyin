package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// #950: a reply leaves the composer at once, showing as sending in its chat,
// and the next can be typed and sent while it goes; Douyin gets them one at
// a time, in the order written.
func TestDMReplyFreesComposerWhileSending(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 8)})
	d := &dms{open: 0, chats: []dy.Chat{{ID: "single", ShortID: 1, Peer: dy.User{Name: "甲"}}}}
	a.dms = d
	calls := make(chan string, 4)
	answers := make(chan error)
	done := make(chan struct{})
	defer close(done)
	a.sendDM = func(_ dy.Chat, text string) (dy.Message, error) {
		calls <- text
		select {
		case err := <-answers:
			return dy.Message{Text: text}, err
		case <-done:
			return dy.Message{}, errors.New("test ended")
		}
	}
	tt := newTester(a)
	awaitCall := func(want string) {
		t.Helper()
		select {
		case got := <-calls:
			if got != want {
				t.Fatalf("sent %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%q was not sent", want)
		}
	}
	if err := tt.Click("私信回复内容"); err != nil {
		t.Fatal(err)
	}
	tt.Type("第一条")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	awaitCall("第一条")
	if d.draft != "" || !tt.HasText("第一条") || !tt.HasText("发送中…") {
		t.Fatalf("while the first goes: draft %q, UI %q", d.draft, tt.Texts())
	}

	tt.Type("第二条")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if d.draft != "" || !tt.HasText("第二条") {
		t.Fatalf("second reply not taken while the first goes: draft %q, UI %q", d.draft, tt.Texts())
	}
	select {
	case got := <-calls:
		t.Fatalf("%q sent before the first was answered", got)
	case <-time.After(100 * time.Millisecond):
	}

	answers <- nil
	awaitCall("第二条")
	answers <- nil
	waitFor(t, a, tt, func() bool { return !d.sending })
	msgs := d.chats[0].Msgs
	if len(msgs) != 2 || msgs[0].Text != "第一条" || msgs[1].Text != "第二条" || !msgs[0].Mine || !msgs[1].Mine || tt.HasText("发送中…") {
		t.Fatalf("after both went: msgs %+v, UI %q", msgs, tt.Texts())
	}
}

// #950: shares picked one after another go to Douyin one at a time, in the
// order picked, each button saying it is on its way meanwhile.
func TestSharesGoInTurn(t *testing.T) {
	p := stub("推荐", 1)
	p.list[0].v = dy.Video{ID: "42", Author: "作者"}
	ready(t, p.list[0])
	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 8), signedIn: true})
	a.friendsToShare = func() ([]dy.Sharee, error) {
		return []dy.Sharee{{ID: "a", Name: "甲"}, {ID: "b", Name: "乙"}}, nil
	}
	a.prepareShare = func(dy.Video) error { return nil }
	calls := make(chan string, 4)
	answers := make(chan error)
	a.sendShare = func(_ dy.Video, u dy.Sharee) error { calls <- u.Name; return <-answers }
	tt := newTester(a)
	if err := tt.Click("分享"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return len(a.shareFriends) == 2 })
	tt.Frame()
	for _, name := range []string{"甲", "乙"} {
		if err := tt.Click("分享给" + name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if a.shared["42|a"] != "sending" || a.shared["42|b"] != "sending" {
		t.Fatalf("picked shares: %v", a.shared)
	}
	next := func(want string) {
		t.Helper()
		select {
		case got := <-calls:
			if got != want {
				t.Fatalf("shared to %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("share to %q did not go", want)
		}
	}
	next("甲")
	select {
	case got := <-calls:
		t.Fatalf("share to %q went before 甲's was answered", got)
	case <-time.After(100 * time.Millisecond):
	}
	answers <- errors.New("对方设置了权限")
	next("乙")
	answers <- nil
	waitFor(t, a, tt, func() bool { return a.shared["42|b"] == "done" })
	tt.Frame()
	if a.shared["42|a"] != "" || !tt.HasText("没分享给甲：对方设置了权限") {
		t.Fatalf("a failed share: %v, UI %q", a.shared, tt.Texts())
	}
}

// #993: a share to a group and one to a friend each leave 发送中 as Douyin
// answers. One that may have gone without Douyin's receipt says so and stays
// pressed, not offered again as a failure to send twice.
func TestShareUnconfirmedIsNotSentAgain(t *testing.T) {
	p := stub("推荐", 1)
	p.list[0].v = dy.Video{ID: "42", Author: "作者"}
	ready(t, p.list[0])
	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 8), signedIn: true})
	group := dy.Sharee{ID: "7301", Name: "家人群", Group: true}
	friend := dy.Sharee{ID: "sec-b", UID: "2", Name: "乙"}
	a.friendsToShare = func() ([]dy.Sharee, error) { return []dy.Sharee{group, friend}, nil }
	a.prepareShare = func(dy.Video) error { return nil }
	sent := make(chan dy.Sharee, 4)
	a.sendShare = func(_ dy.Video, u dy.Sharee) error {
		sent <- u
		if u.Group {
			return dy.ErrShareUnconfirmed
		}
		return nil
	}
	tt := newTester(a)
	if err := tt.Click("分享"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return len(a.shareFriends) == 2 })
	tt.Frame()
	for _, name := range []string{"家人群", "乙"} {
		if err := tt.Click("分享给" + name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	waitFor(t, a, tt, func() bool { return a.shared["42|7301"] == "unconfirmed" && a.shared["42|sec-b"] == "done" })
	tt.Frame()
	if got := []dy.Sharee{<-sent, <-sent}; got[0] != group || got[1] != friend {
		t.Fatalf("shared to %+v, want the group then the friend as listed", got)
	}
	if !tt.HasText("待确认") || !tt.HasText("已分享") || tt.HasText("发送中…") || !strings.Contains(strings.Join(tt.Texts(), "\n"), "分享给家人群：分享结果没确认") {
		t.Fatalf("after Douyin answered: UI %q", tt.Texts())
	}
	if err := tt.Click("分享给家人群"); err == nil {
		tt.Frame()
	}
	select {
	case u := <-sent:
		t.Fatalf("an unconfirmed share went again to %+v", u)
	case <-time.After(100 * time.Millisecond):
	}
}
