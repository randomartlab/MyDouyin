package app

import (
	"errors"
	"testing"

	livepkg "douyin/internal/live"
)

// #750: Huya and Douyu send like Bilibili: with the room's push connected it
// alone shows the sent message (their receipts carry no push ID); without
// it the receipt shows. The platform's refusals read as what happened.
func TestMyLiveHuyaDouyuChatSendShowsOnceAndWordsFailures(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "102", "", "", "", "")
	env.settle()
	cell := env.a.ml.cells[0]
	env.a.ml.chatOpen = true
	env.backend.mu.Lock()
	env.backend.canSend[livepkg.PlatformHuya] = true
	env.backend.canSend[livepkg.PlatformDouyu] = true
	env.backend.mu.Unlock()

	send := func(text string) {
		t.Helper()
		cell.chatDraft = text
		env.tt.Frame()
		if err := env.tt.Click("发送"); err != nil {
			t.Fatalf("click 发送: %v", err)
		}
		env.settle()
	}

	// Push connected: no local copy, the push's copy is the one shown.
	if !cell.wsOnline {
		t.Fatal("the stub's Huya push should be connected")
	}
	n := len(cell.messages)
	send("主播666")
	if len(cell.messages) != n || cell.chatDraft != "" {
		t.Fatalf("receipt shown beside the push: %+v draft=%q", cell.messages[n:], cell.chatDraft)
	}
	env.a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{Platform: livepkg.PlatformHuya, User: "我", Text: "主播666"})
	if len(cell.messages) != n+1 {
		t.Fatalf("push copy: %+v", cell.messages[n:])
	}

	// Push down: the receipt shows the message.
	cell.wsOnline = false
	send("断线也能看到")
	if m := cell.messages[len(cell.messages)-1]; len(cell.messages) != n+2 || m.User != "我" || m.Text != "断线也能看到" {
		t.Fatalf("offline receipt: %+v", cell.messages[n:])
	}

	for _, tc := range []struct {
		platform livepkg.Platform
		room     string
		err      error
		toast    string
	}{
		{livepkg.PlatformHuya, "102", &livepkg.ChatRejected{Code: 5, Msg: "您已被禁言"}, "虎牙未发出这条弹幕：您已被禁言"},
		{livepkg.PlatformDouyu, "9999", &livepkg.ChatRejected{Code: 290}, "斗鱼未发出这条弹幕（代码 290），可能被禁言或发言太快"},
		{livepkg.PlatformDouyu, "9999", livepkg.ErrChatLoginExpired, "斗鱼登录已失效，请重新登录后再发送"},
		{livepkg.PlatformHuya, "102", livepkg.ErrChatSignedOut, "请先登录虎牙账号再发送弹幕"},
	} {
		env.a.liveOpenRoomInSlot(0, tc.platform, tc.room, "", "", "", "")
		env.settle()
		env.backend.mu.Lock()
		env.backend.sendErr = tc.err
		env.backend.mu.Unlock()
		send("这条发不出去")
		if !env.tt.HasText(tc.toast) || cell.chatDraft != "这条发不出去" {
			t.Errorf("%s %v: draft %q, no toast %q in %v", tc.platform, tc.err, cell.chatDraft, tc.toast, env.tt.Texts())
		}
	}
}

// #750: signed in to Douyu's site but without its chat ticket, the drawer
// asks to sign in again rather than calling the room read-only.
func TestMyLiveChatHintSignedInWithoutChatTicket(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	l := env.a.ml
	l.cookieMu.Lock()
	l.douyuLoggedIn = true
	l.cookieMu.Unlock()
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformDouyu, "9999", "", "", "", "")
	env.settle()
	l.chatOpen = true
	env.tt.Frame()
	if !env.tt.HasText("当前斗鱼登录缺少发言凭证，重新登录后可发送弹幕") || !env.tt.HasText("去登录") {
		t.Fatalf("chat hint: %v", env.tt.Texts())
	}
}

// An error no platform words keeps its own text.
func TestLiveChatSendErrorKeepsUnknownText(t *testing.T) {
	if liveChatSendError(livepkg.PlatformBili, errors.New("boom")) != "发送弹幕失败：boom" {
		t.Fatal("an unknown error keeps its text")
	}
}
