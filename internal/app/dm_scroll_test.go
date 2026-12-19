package app

import (
	"fmt"
	"testing"
	"time"

	"douyin/internal/dy"
)

func TestDMChatScroll(t *testing.T) {
	a, _ := dmTestApp(t)
	chat := dy.Chat{ID: "chat", ShortID: 1, Peer: dy.User{Name: "Alice"}}
	for i := range 30 {
		chat.Msgs = append(chat.Msgs, dy.Message{Text: fmt.Sprintf("message %d", i)})
	}
	other := dy.Chat{ID: "other", Peer: dy.User{Name: "Bob"}, Msgs: chat.Msgs[:20]}
	pollTestDMs(t, a, chat, other)
	a.openDMs()
	drain(t, a, func() bool { return !a.dmFetching })
	tt := newTester(a)
	tt.Frame()
	checkLatest := func(text string) {
		t.Helper()
		tt.Frame()
		last, ok := tt.Find(text)
		input, found := tt.Find("私信回复内容")
		if !ok || !found || last.H <= 0 || last.Y <= 0 || last.Y+last.H > input.Y || a.dms.scroll.Y != a.dms.scroll.MaxY {
			t.Fatalf("%q outside chat: message=%v input=%v", text, last, input)
		}
	}
	click(t, tt, "Alice")
	checkLatest("message 29")
	tt.SetSize(1100, 620)
	checkLatest("message 29")
	chat.Msgs = append(chat.Msgs, dy.Message{Text: "incoming"})
	pollTestDMs(t, a, other, chat)
	checkLatest("incoming")
	a.sendDM = func(dy.Chat, string) (dy.Message, error) { return dy.Message{Text: "outgoing"}, nil }
	a.dms.draft = "outgoing"
	a.sendDirectMessage(a.dms)
	drain(t, a, func() bool { return !a.dms.sending })
	checkLatest("outgoing")

	last, _ := tt.Find("outgoing")
	old, _ := tt.Find("message 24")
	tt.Scroll(last.X, last.Y-100, 0, -320)
	tt.Frame()
	before, ok := tt.Find("message 24")
	if !ok || before.Y <= old.Y || before.H <= 0 {
		t.Fatalf("wheel did not reveal earlier messages: %v", before)
	}
	chat.Msgs = append(a.dms.chats[0].Msgs, dy.Message{Text: "later", Time: time.Now().Add(time.Second)})
	pollTestDMs(t, a, chat, other)
	tt.Frame()
	if after, ok := tt.Find("message 24"); !ok || before.Y != after.Y {
		t.Fatalf("refresh moved earlier message from %v to %v", before, after)
	}
	click(t, tt, "返回私信列表")
	click(t, tt, "Alice")
	checkLatest("later")
	if !a.openDMNotice("dy-dm:A:other") {
		t.Fatal("notification rejected")
	}
	checkLatest("message 19")
}
