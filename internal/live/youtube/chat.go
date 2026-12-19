package youtube

import (
	"context"
	"errors"
	"strings"
	"time"

	"douyin/internal/live"
	"douyin/internal/yt"
)

var errChatRequest = errors.New("YouTube 聊天连接失败，请检查海外代理或重试")

// Chat is read-only. A video ID pins the selected broadcast even when its
// channel is broadcasting several shows. Channel inputs resolve once only.
func (p *Provider) ConnectDanmaku(ctx context.Context, roomID string, onMsg func(live.DanmakuMsg)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	svc, ok := p.svc.(interface {
		LiveChat(context.Context, string, func(yt.LiveChatMessage), func(bool, error)) error
	})
	if !ok {
		live.NotifyDanmakuStatus(ctx, false, live.ErrChatUnavailable)
		return live.ErrChatUnavailable
	}
	id := strings.TrimSpace(roomID)
	if !live.IsYouTubeVideoID(id) {
		if !live.IsYouTubeChannelID(id) && !live.IsYouTubeHandle(id) {
			live.NotifyDanmakuStatus(ctx, false, live.ErrInvalidInput)
			return live.ErrInvalidInput
		}
		st, _, err := p.current(ctx, id, "", false)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			live.NotifyDanmakuStatus(ctx, false, errChatRequest)
			return errChatRequest
		}
		if st.State != live.StateLive || !live.IsYouTubeVideoID(st.RealRoomID) {
			live.NotifyDanmakuStatus(ctx, false, live.ErrChatUnavailable)
			return live.ErrChatUnavailable
		}
		id = st.RealRoomID
	}
	safeError := func(err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil:
			return nil
		case errors.Is(err, yt.ErrLiveChatUnavailable):
			return live.ErrChatUnavailable
		case errors.Is(err, context.Canceled):
			return context.Canceled
		case errors.Is(err, context.DeadlineExceeded):
			return context.DeadlineExceeded
		default:
			return errChatRequest
		}
	}
	err := svc.LiveChat(ctx, id, func(m yt.LiveChatMessage) {
		if ctx.Err() != nil || onMsg == nil || strings.TrimSpace(m.Text) == "" {
			return
		}
		text := m.Text
		// YouTube amounts carry their own currency. Price elsewhere assumes CNY.
		if m.Paid && m.Amount != "" {
			text = "[" + m.Amount + "] " + text
		}
		at := m.At
		if at.IsZero() {
			at = time.Now()
		}
		onMsg(live.DanmakuMsg{ID: m.ID, Platform: live.PlatformYouTube, User: m.User, Text: text, At: at})
	}, func(online bool, err error) {
		if ctx.Err() == nil {
			live.NotifyDanmakuStatus(ctx, online, safeError(err))
		}
	})
	err = safeError(err)
	if ctx.Err() == nil {
		live.NotifyDanmakuStatus(ctx, false, err)
	}
	return err
}
