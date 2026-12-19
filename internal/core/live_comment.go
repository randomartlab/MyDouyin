package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"douyin/internal/dy"
	"douyin/internal/live"
)

// LiveCommentRequest is POST /api/v1/live/comment: a plain-text comment for
// the Douyin live room ID names, as the douyin (live:<webRID>) or live
// (douyin:<webRID>) mode lists it (#864).
type LiveCommentRequest struct {
	Source Mode   `json:"source"`
	ID     string `json:"id"`
	Text   string `json:"text"`
}

// LiveCommentResult is the comment as Douyin took it, for the room's chat.
type LiveCommentResult struct {
	Item DanmakuItem `json:"item"`
}

// liveCommenter is a mode whose live rooms take comments.
type liveCommenter interface {
	SendLiveComment(ctx context.Context, id, text string) (DanmakuItem, error)
}

func (c *Core) liveComment(r *http.Request) (any, error) {
	var in LiveCommentRequest
	if err := decodeBody(r, &in); err != nil {
		return nil, err
	}
	a, err := c.modeLocked(in.Source)
	if err != nil {
		return nil, err
	}
	lc, ok := a.(liveCommenter)
	if !ok {
		return nil, ErrUnsupported("这个平台的直播间暂不支持发评论")
	}
	item, err := lc.SendLiveComment(r.Context(), in.ID, in.Text)
	if err != nil {
		return nil, err
	}
	return LiveCommentResult{Item: item}, nil
}

const (
	liveCommentReadyTimeout = 15 * time.Second
	liveCommentPoll         = 400 * time.Millisecond
)

var errLiveCommentPage = errors.New("直播间暂时无法载入，请稍后再试")

// sendDouyinLiveComment posts text to a Douyin room through this device's
// own WebView, on the room's page at live.douyin.com, whose scripts sign the
// request (dy.SendLiveComment). It never uses the paired desktop's page: a
// load there would take its signing page away from the feed it serves.
func (e *env) sendDouyinLiveComment(ctx context.Context, room func(context.Context) (dy.Live, error), text string) (DanmakuItem, error) {
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > dy.LiveCommentLimit {
		return DanmakuItem{}, errBadRequest("请输入 1 到 " + strconv.Itoa(dy.LiveCommentLimit) + " 个字")
	}
	liveRoom, err := room(ctx)
	if err != nil {
		return DanmakuItem{}, err
	}
	if !liveRoomDigits(liveRoom.WebRID) || !liveRoomDigits(liveRoom.RoomID) {
		return DanmakuItem{}, errBadRequest("直播间信息还没准备好")
	}
	pageURL := "https://live.douyin.com/" + liveRoom.WebRID
	seeds := e.seedCookies("douyin", pageURL)
	if len(seeds) == 0 {
		return DanmakuItem{}, ErrNeedLogin("登录抖音后才能在直播间发评论")
	}
	if e.bridge == nil || !e.bridge.Connected() {
		return DanmakuItem{}, ErrNeedCompanion("发直播评论需要本机的 WebView，这台设备没有可用的 WebView")
	}
	eval := func(ctx context.Context, js string) (any, error) {
		r, err := bridgeEval(ctx, e.bridge, pageURL, js, false, seeds...)
		if err != nil {
			return nil, err
		}
		var s string
		if json.Unmarshal(r.Value, &s) == nil {
			return s, nil
		}
		return string(r.Value), nil
	}
	if err := awaitLiveCommentPage(ctx, eval, liveRoom.WebRID); err != nil {
		return DanmakuItem{}, err
	}
	msg, err := dy.SendLiveComment(ctx, eval, liveRoom, text)
	if err != nil {
		if ctx.Err() != nil {
			return DanmakuItem{}, ctx.Err()
		}
		// A write: answered as it is, never as a retry.
		return DanmakuItem{}, &Error{Status: http.StatusBadGateway, Code: "upstream", Message: err.Error(), Action: ActionNone}
	}
	return DanmakuItem{Text: firstNonEmptyString(msg.Text, text), User: msg.User, Mode: 1}, nil
}

// awaitLiveCommentPage waits for the room's page to be the one the comment
// script needs, its signing (window.bdms) loaded, muting and pausing its own
// player meanwhile: the app plays the room, the hidden page only signs.
func awaitLiveCommentPage(ctx context.Context, eval func(context.Context, string) (any, error), webRID string) error {
	check := `document.querySelectorAll('video,audio').forEach(m => { m.muted = true; try { m.pause(); } catch (_) {} });
return location.origin === 'https://live.douyin.com' && location.pathname === ` + strconv.Quote("/"+webRID) +
		` && document.readyState === 'complete' && typeof window.bdms === 'object' ? 'ready' : ''`
	ready, cancel := context.WithTimeout(ctx, liveCommentReadyTimeout)
	defer cancel()
	// A page still navigating (a WAF hop, a redirect) fails an eval; the
	// next poll may find it loaded.
	for {
		if v, err := eval(ready, check); err == nil && v == "ready" {
			return nil
		}
		select {
		case <-ready.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return &Error{Status: http.StatusBadGateway, Code: "upstream", Message: errLiveCommentPage.Error(), Action: ActionRetry}
		case <-time.After(liveCommentPoll):
		}
	}
}

func liveRoomDigits(s string) bool {
	if s == "" || s == "0" {
		return false
	}
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}

// SendLiveComment posts to the Douyin room id (live:<webRID>) names.
func (m *dyMode) SendLiveComment(ctx context.Context, id, text string) (DanmakuItem, error) {
	webRID, ok := strings.CutPrefix(strings.TrimSpace(id), "live:")
	if !ok || webRID == "" {
		return DanmakuItem{}, errBadRequest("这不是抖音直播间")
	}
	return m.e.sendDouyinLiveComment(ctx, func(ctx context.Context) (dy.Live, error) {
		return douyinLiveRoom(ctx, m.api().LiveRoom, webRID, func() *dy.Live {
			if v, ok := m.videos.get(id); ok {
				return v.Live
			}
			return nil
		}())
	}, text)
}

// SendLiveComment posts to a Douyin room of the live mode (douyin:<webRID>).
func (m *liveMode) SendLiveComment(ctx context.Context, id, text string) (DanmakuItem, error) {
	p, webRID, err := parseLiveRoomID(id)
	if err != nil {
		return DanmakuItem{}, err
	}
	if p != live.PlatformDouyin {
		return DanmakuItem{}, ErrUnsupported("只有抖音直播间支持发评论")
	}
	if m.dy == nil {
		return DanmakuItem{}, errLiveCommentPage
	}
	return m.e.sendDouyinLiveComment(ctx, func(ctx context.Context) (dy.Live, error) {
		return douyinLiveRoom(ctx, m.dy.LiveRoom, webRID, nil)
	}, text)
}

// douyinLiveRoom is the room at webRID with its numeric room ID, from known
// when it has one, else read from Douyin.
func douyinLiveRoom(ctx context.Context, fetch func(context.Context, string) (dy.Video, error), webRID string, known *dy.Live) (dy.Live, error) {
	if known != nil && known.WebRID == webRID && liveRoomDigits(known.RoomID) {
		return *known, nil
	}
	v, err := fetch(ctx, webRID)
	if errors.Is(err, dy.ErrLiveEnded) {
		return dy.Live{}, errNotFound("主播已下播")
	}
	if err != nil {
		return dy.Live{}, dyErr(err)
	}
	if v.Live == nil {
		return dy.Live{}, errNotFound("直播间不存在")
	}
	l := *v.Live
	if l.WebRID == "" {
		l.WebRID = webRID
	}
	return l, nil
}
