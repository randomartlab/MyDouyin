package youtube

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"douyin/internal/live"
	"douyin/internal/yt"
)

type chatService struct {
	*testService
	chatID string
	run    func(context.Context, func(yt.LiveChatMessage), func(bool, error)) error
}

func (s *chatService) LiveChat(ctx context.Context, id string, onMsg func(yt.LiveChatMessage), status func(bool, error)) error {
	s.chatID = id
	return s.run(ctx, onMsg, status)
}

func TestReadOnlyChatPinsVideoAndPreservesCurrency(t *testing.T) {
	svc := &chatService{testService: &testService{}}
	stamp := time.Now()
	svc.run = func(ctx context.Context, msg func(yt.LiveChatMessage), status func(bool, error)) error {
		status(true, nil)
		msg(yt.LiveChatMessage{ID: "m1", User: "Viewer", Text: "hello 🚗", At: stamp})
		msg(yt.LiveChatMessage{ID: "m2", User: "Supporter", Text: "Nice stream", Paid: true, Amount: "US$5.00"})
		msg(yt.LiveChatMessage{ID: "control", Text: "  "})
		return yt.ErrLiveChatUnavailable
	}
	var messages []live.DanmakuMsg
	connected := false
	ctx := live.WithDanmakuStatus(t.Context(), func(online bool, _ error) { connected = connected || online })
	err := New(svc).ConnectDanmaku(ctx, "iCNepqUaRlo", func(m live.DanmakuMsg) { messages = append(messages, m) })
	if !errors.Is(err, live.ErrChatUnavailable) || !connected || svc.chatID != "iCNepqUaRlo" || len(svc.calls) != 0 || len(messages) != 2 {
		t.Fatalf("chat not pinned/connected: err=%v id=%s count=%d", err, svc.chatID, len(messages))
	}
	if messages[0].Text != "hello 🚗" || messages[0].Platform != live.PlatformYouTube || !messages[0].At.Equal(stamp) {
		t.Fatal("public message changed")
	}
	if messages[1].Text != "[US$5.00] Nice stream" || messages[1].Price != 0 || messages[1].SuperChat {
		t.Fatal("foreign-currency amount became CNY")
	}
}

func TestReadOnlyChatChannelLookupAndSafeFailure(t *testing.T) {
	svc := &chatService{testService: &testService{items: []yt.Video{{ID: "iCNepqUaRlo", ChannelID: channel, IsLive: true}}}}
	svc.run = func(context.Context, func(yt.LiveChatMessage), func(bool, error)) error {
		return errors.New("transport https://private.test/?token=secret")
	}
	err := New(svc).ConnectDanmaku(t.Context(), channel, nil)
	if !errors.Is(err, errChatRequest) || svc.chatID != "iCNepqUaRlo" || strings.Contains(err.Error(), "secret") {
		t.Fatal("channel lookup or safe error failed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := New(svc).ConnectDanmaku(ctx, "iCNepqUaRlo", nil); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled lookup continued")
	}
	svc.items = nil
	if err := New(svc).ConnectDanmaku(t.Context(), channel, nil); !errors.Is(err, live.ErrChatUnavailable) {
		t.Fatal("offline channel started polling")
	}
}

func TestReadOnlyChatDropsMessagesAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	svc := &chatService{testService: &testService{}}
	svc.run = func(_ context.Context, msg func(yt.LiveChatMessage), status func(bool, error)) error {
		cancel()
		msg(yt.LiveChatMessage{ID: "late", Text: "stale"})
		status(true, nil)
		return nil
	}
	count := 0
	err := New(svc).ConnectDanmaku(ctx, "iCNepqUaRlo", func(live.DanmakuMsg) { count++ })
	if !errors.Is(err, context.Canceled) || count != 0 {
		t.Fatal("late chat message escaped canceled subscription")
	}
}
