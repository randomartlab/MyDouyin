package app

import (
	"context"
	"errors"
	"testing"
	"time"

	livepkg "douyin/internal/live"
)

type youtubeChatTestBackend struct {
	*stubLiveBackend
	connect func(context.Context, livepkg.Platform, string, func(livepkg.DanmakuMsg)) error
}

func (b *youtubeChatTestBackend) ConnectDanmaku(ctx context.Context, p livepkg.Platform, id string, msg func(livepkg.DanmakuMsg)) error {
	return b.connect(ctx, p, id, msg)
}

func TestMyLiveYouTubeChatReceivesReadOnlyAndCancels(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	l := a.ml
	cell := l.cells[0]
	cell.platform, cell.roomID, cell.videoID = livepkg.PlatformYouTube, "UC1234567890123456789012", "iCNepqUaRlo"
	l.chatOpen, l.danmakuOn = true, true
	env.backend.dmFeeds["youtube:"+cell.videoID] = []livepkg.DanmakuMsg{{User: "Viewer", Text: "selected broadcast chat"}}
	a.liveConnectDanmakuForCell(cell)
	env.settle()
	if !cell.wsOnline || len(cell.messages) != 1 || len(cell.bullets) != 1 || !env.tt.HasText("selected broadcast chat") {
		t.Fatalf("chat not delivered to panel and bullets: online=%v messages=%d bullets=%d", cell.wsOnline, len(cell.messages), len(cell.bullets))
	}
	if !env.tt.HasText(tl("YouTube 聊天只读，可实时接收消息")) {
		t.Fatal("missing read-only guidance")
	}
	env.backend.canSend[livepkg.PlatformYouTube] = true // Even an erroneous capability must not enable YouTube sends.
	cell.chatDraft = "must not send"
	a.liveSendDanmakuForCell(cell)
	if cell.chatSending || len(env.backend.sentDanmaku) != 0 {
		t.Fatal("YouTube sent a message")
	}
	platform, videoID := cell.platform, cell.videoID
	a.liveCloseCell(0)
	env.settle()
	if env.backend.activeDanmakuCount(platform, videoID) != 0 || cell.wsOnline {
		t.Fatal("closing chat connection did not cancel the receiver")
	}
}

func TestMyLiveYouTubeChatTerminalAndStaleCallbacks(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"disabled", livepkg.ErrChatUnavailable, "此直播未开放聊天"},
		{"transport", errors.New("https://signed.example/chat?secret=hidden"), "YouTube 聊天暂不可用"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newMyLiveTestEnv(t)
			a := env.a
			a.switchMode(modeLive)
			cell := a.ml.cells[0]
			a.ml.chatOpen = true
			cell.platform, cell.roomID, cell.realRoomID = livepkg.PlatformYouTube, "UC1234567890123456789012", "iCNepqUaRlo"
			var staleStatus context.Context
			var staleMessage func(livepkg.DanmakuMsg)
			gotID := make(chan string, 1)
			a.ml.svc = &youtubeChatTestBackend{stubLiveBackend: env.backend, connect: func(ctx context.Context, _ livepkg.Platform, id string, msg func(livepkg.DanmakuMsg)) error {
				staleStatus, staleMessage = ctx, msg
				livepkg.NotifyDanmakuStatus(ctx, true, nil)
				gotID <- id
				return tc.err
			}}
			a.liveConnectDanmakuForCell(cell)
			if id := <-gotID; id != cell.realRoomID {
				t.Fatalf("chat ID=%q, want resolved video", id)
			}
			env.settle()
			if cell.wsOnline || cell.wsStatusTxt != tc.want {
				t.Fatalf("terminal state online=%v status=%q", cell.wsOnline, cell.wsStatusTxt)
			}
			if !env.tt.HasText(tl(tc.want)) || env.tt.HasText(tl("正在连接直播弹幕服务器…")) {
				t.Fatal("terminal chat panel still shows a connecting state")
			}
			cell.stopDanmaku()
			livepkg.NotifyDanmakuStatus(staleStatus, true, nil)
			staleMessage(livepkg.DanmakuMsg{Text: "stale"})
			env.settle()
			if cell.wsOnline || cell.wsStatusTxt != "" || len(cell.messages) != 0 {
				t.Fatal("stale callbacks changed a canceled cell")
			}
		})
	}
}

func TestMyLiveYouTubeChatFollowsResolvedPlayback(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	cell := a.ml.cells[0]
	cell.platform, cell.roomID = livepkg.PlatformYouTube, "UC1234567890123456789012"
	a.liveConnectDanmakuForCell(cell)
	env.settle()
	if env.backend.activeDanmakuCount(cell.platform, cell.roomID) != 1 {
		t.Fatal("channel chat did not start")
	}
	cell.delaySec = 3
	a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{Text: "previous broadcast's delayed message"})
	a.liveUpdatePlan(cell, livepkg.StreamPlan{Platform: cell.platform, RealRoomID: "iCNepqUaRlo", State: livepkg.StateLive})
	env.settle()
	if env.backend.activeDanmakuCount(cell.platform, cell.roomID) != 0 || env.backend.activeDanmakuCount(cell.platform, "iCNepqUaRlo") != 1 {
		t.Fatal("chat did not follow the broadcast selected by playback")
	}
	if ready, _ := cell.dmDelay.drainDue(a.clockNow().Add(3*time.Second), false); len(ready) != 0 {
		t.Fatalf("previous broadcast's delayed messages reached the selected broadcast: %+v", ready)
	}
	a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{Text: "selected broadcast's delayed message"})
	gen := cell.wsGen
	a.liveUpdatePlan(cell, livepkg.StreamPlan{Platform: cell.platform, RealRoomID: "iCNepqUaRlo", State: livepkg.StateLive})
	env.settle()
	if cell.wsGen != gen {
		t.Fatal("same broadcast quality change reconnected chat")
	}
	if ready, _ := cell.dmDelay.drainDue(a.clockNow().Add(3*time.Second), false); len(ready) != 1 || ready[0].Text != "selected broadcast's delayed message" {
		t.Fatalf("same broadcast quality change discarded delayed chat: %+v", ready)
	}
}
