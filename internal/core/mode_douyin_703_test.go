package core

import (
	"slices"
	"testing"
	"time"

	"douyin/internal/dy"
)

// The phone reads 抖音私信: the conversations, the latest first as the inbox
// gives them, each one's messages, and what came since it was last opened
// counted unread (#703).
func TestDouyinDMInboxThreadAndUnread(t *testing.T) {
	at := func(min int) time.Time { return time.Date(2026, 12, 15, 10, min, 0, 0, time.UTC) }
	peer := dy.User{ID: "sec-peer", Name: "小明", Avatar: "https://p.example/a.jpg"}
	chat := dy.Chat{ID: "c1", Peer: peer, Msgs: []dy.Message{
		{Text: "在吗", Time: at(1)},
		{Mine: true, Text: "在", Time: at(2)},
		{Text: "看这个", Share: dy.Share{ID: "v42", Title: "猫猫视频", Cover: "https://p.example/c.jpg"}, Time: at(3)},
	}}
	group := dy.Chat{ID: "g1", Group: true, Peer: dy.User{Name: "家人群"}, Msgs: []dy.Message{
		{Sender: dy.User{Name: "妈妈", Avatar: "https://p.example/m.jpg"}, Text: "吃饭了", Time: at(0)},
	}}
	api := &fakeDYAPI{chats: []dy.Chat{chat, group}}
	m := newTestDYMode(t, api, true)
	now := at(3).Add(30 * time.Second)
	m.nowFunc = func() time.Time { return now }

	// What the inbox held when first read counts as read.
	inbox, err := m.DMInbox(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox.Conversations) != 2 || inbox.Conversations[0].Unread != 0 || inbox.Conversations[1].Unread != 0 {
		t.Fatalf("first read = %+v", inbox.Conversations)
	}
	if g1 := inbox.Conversations[1]; g1.LastText != "妈妈：吃饭了" || !g1.Group {
		t.Fatalf("group = %+v", g1)
	}

	api.chats[0].Msgs = append(api.chats[0].Msgs,
		dy.Message{Picture: &dy.DMPicture{}, Time: at(4)},
		dy.Message{Tip: true, Text: "对方回复或关注你之前，只能发送一条文字消息", Time: at(5)},
	)
	now = at(5).Add(10 * time.Second)
	inbox, err = m.DMInbox(true)
	if err != nil {
		t.Fatal(err)
	}
	c1 := inbox.Conversations[0]
	if c1.ID != "c1" || c1.Name != "小明" || c1.LastText != "对方回复或关注你之前，只能发送一条文字消息" || c1.LastAt != at(5).UnixMilli() {
		t.Fatalf("c1 = %+v", c1)
	}
	if c1.Unread != 1 {
		t.Fatalf("unread = %d, want 1: the picture, not Douyin's tip", c1.Unread)
	}

	th, err := m.DMThread("c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if api.chatsCalls != 2 {
		t.Fatalf("opening a conversation read the inbox again: %d reads", api.chatsCalls)
	}
	kinds := make([]string, len(th.Messages))
	for i, msg := range th.Messages {
		kinds[i] = msg.Kind
	}
	if want := []string{"text", "text", "share", "picture", "tip"}; !slices.Equal(kinds, want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
	if !th.Messages[1].Mine || th.Messages[2].Share == nil || th.Messages[2].Share.ID != "v42" || th.Messages[3].Text != "[图片]" {
		t.Fatalf("messages = %+v", th.Messages)
	}

	now = at(6)
	again, err := m.DMInbox(true)
	if err != nil {
		t.Fatal(err)
	}
	if api.chatsCalls != 3 || again.Conversations[0].Unread != 0 {
		t.Fatalf("after opening: reads=%d unread=%d, want 3 and 0", api.chatsCalls, again.Conversations[0].Unread)
	}

	if _, err := m.DMThread("gone", false); err == nil {
		t.Fatal("a conversation not in the inbox opened")
	}
	signedOut := newTestDYMode(t, &fakeDYAPI{}, false)
	if _, err := signedOut.DMInbox(false); asError(err).Action != ActionLogin {
		t.Fatalf("signed out: %v, want a login action", err)
	}
}
