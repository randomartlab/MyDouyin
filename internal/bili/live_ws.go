package bili

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/coder/websocket"
)

const (
	liveHeaderLen = 16

	liveProtoJSON   uint16 = 0
	liveProtoInt    uint16 = 1
	liveProtoZlib   uint16 = 2
	liveProtoBrotli uint16 = 3

	liveOpHeartbeat      uint32 = 2
	liveOpHeartbeatReply uint32 = 3
	liveOpCommand        uint32 = 5
	liveOpAuth           uint32 = 7
	liveOpAuthReply      uint32 = 8

	liveMaxDecompressBytes = 4 << 20
	liveMaxReconnects      = 20
	liveHeartbeatInterval  = 30 * time.Second
)

var errLiveDecompressLimit = errors.New("bili live: decompressed payload exceeds 4 MiB limit")

type liveFrame struct {
	protoVer uint16
	op       uint32
	body     []byte
}

// encodeLivePacket builds one 16-byte-header Bilibili live WebSocket binary frame.
func encodeLivePacket(protoVer uint16, op uint32, body []byte) []byte {
	pkt := make([]byte, liveHeaderLen+len(body))
	binary.BigEndian.PutUint32(pkt[0:4], uint32(len(pkt)))
	binary.BigEndian.PutUint16(pkt[4:6], liveHeaderLen)
	binary.BigEndian.PutUint16(pkt[6:8], protoVer)
	binary.BigEndian.PutUint32(pkt[8:12], op)
	binary.BigEndian.PutUint32(pkt[12:16], 1)
	copy(pkt[liveHeaderLen:], body)
	return pkt
}

// decodeLiveFrames unpacks one or more concatenated Bilibili live packets,
// transparently decompressing ProtoVer 2 (zlib) and ProtoVer 3 (brotli) batches
// under a shared 4 MiB total decompression cap across nested frames.
func decodeLiveFrames(raw []byte) ([]liveFrame, error) {
	budget := liveMaxDecompressBytes
	return decodeLiveFramesDepth(raw, 0, &budget)
}

func readLiveBounded(r io.Reader, budget *int) ([]byte, error) {
	if *budget <= 0 {
		return nil, errLiveDecompressLimit
	}
	limit := *budget
	inflated, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(inflated) > limit {
		*budget = 0
		return nil, errLiveDecompressLimit
	}
	if err != nil {
		return nil, err
	}
	*budget -= len(inflated)
	return inflated, nil
}

func decodeLiveFramesDepth(raw []byte, depth int, budget *int) ([]liveFrame, error) {
	if depth > 4 {
		return nil, errors.New("bili live: packet nesting too deep")
	}
	var out []liveFrame
	pos := 0
	for pos+liveHeaderLen <= len(raw) {
		pktLen := int(binary.BigEndian.Uint32(raw[pos : pos+4]))
		hdrLen := int(binary.BigEndian.Uint16(raw[pos+4 : pos+6]))
		protoVer := binary.BigEndian.Uint16(raw[pos+6 : pos+8])
		op := binary.BigEndian.Uint32(raw[pos+8 : pos+12])
		if pktLen < liveHeaderLen || hdrLen < liveHeaderLen || hdrLen > pktLen || pos+pktLen > len(raw) {
			break
		}
		body := raw[pos+hdrLen : pos+pktLen]
		pos += pktLen

		switch protoVer {
		case liveProtoZlib:
			zr, err := zlib.NewReader(bytes.NewReader(body))
			if err != nil {
				continue
			}
			inflated, rerr := readLiveBounded(zr, budget)
			_ = zr.Close()
			if errors.Is(rerr, errLiveDecompressLimit) {
				return nil, rerr
			}
			if rerr != nil {
				continue
			}
			nested, nerr := decodeLiveFramesDepth(inflated, depth+1, budget)
			if errors.Is(nerr, errLiveDecompressLimit) {
				return nil, nerr
			}
			out = append(out, nested...)
		case liveProtoBrotli:
			br := brotli.NewReader(bytes.NewReader(body))
			inflated, rerr := readLiveBounded(br, budget)
			if errors.Is(rerr, errLiveDecompressLimit) {
				return nil, rerr
			}
			if rerr != nil {
				continue
			}
			nested, nerr := decodeLiveFramesDepth(inflated, depth+1, budget)
			if errors.Is(nerr, errLiveDecompressLimit) {
				return nil, nerr
			}
			out = append(out, nested...)
		default:
			out = append(out, liveFrame{protoVer: protoVer, op: op, body: body})
		}
	}
	return out, nil
}

// parseLiveCommand decodes a Bilibili live JSON command payload into a LiveEvent.
func parseLiveCommand(body []byte) (LiveEvent, bool) {
	var head struct {
		Cmd  string            `json:"cmd"`
		Info []json.RawMessage `json:"info"`
		Data json.RawMessage   `json:"data"`
	}
	if err := json.Unmarshal(body, &head); err != nil || head.Cmd == "" {
		return LiveEvent{}, false
	}
	// Some DANMU_MSG commands carry suffixes such as "DANMU_MSG:4:0:2:2:2:0".
	cmd := head.Cmd
	if idx := strings.IndexByte(cmd, ':'); idx > 0 {
		cmd = cmd[:idx]
	}

	switch cmd {
	case "DANMU_MSG":
		if len(head.Info) < 3 {
			return LiveEvent{}, false
		}
		var text string
		if json.Unmarshal(head.Info[1], &text) != nil {
			return LiveEvent{}, false
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return LiveEvent{}, false
		}
		var user string
		var uArr []json.RawMessage
		if json.Unmarshal(head.Info[2], &uArr) == nil && len(uArr) >= 2 {
			_ = json.Unmarshal(uArr[1], &user)
		}
		var color uint32 = 0xFFFFFF
		var metaArr []json.RawMessage
		if json.Unmarshal(head.Info[0], &metaArr) == nil && len(metaArr) >= 4 {
			var c uint32
			if json.Unmarshal(metaArr[3], &c) == nil && c > 0 {
				color = c & 0xFFFFFF
			}
		}
		return LiveEvent{
			Kind:  LiveEventDanmaku,
			User:  strings.TrimSpace(user),
			Text:  text,
			Color: color,
		}, true

	case "SEND_GIFT":
		var d struct {
			UName    string `json:"uname"`
			GiftName string `json:"giftName"`
			Num      int    `json:"num"`
		}
		if json.Unmarshal(head.Data, &d) != nil || d.GiftName == "" {
			return LiveEvent{}, false
		}
		return LiveEvent{
			Kind:     LiveEventGift,
			User:     strings.TrimSpace(d.UName),
			GiftName: strings.TrimSpace(d.GiftName),
			GiftNum:  max(1, d.Num),
		}, true

	case "SUPER_CHAT_MESSAGE", "SUPER_CHAT_MESSAGE_JPN":
		var d biliSuperChatPayload
		if json.Unmarshal(head.Data, &d) != nil {
			return LiveEvent{}, false
		}
		ev, ok := d.toLiveEvent(time.Now())
		return ev, ok

	case "SUPER_CHAT_MESSAGE_DELETE":
		var d struct {
			IDs []flexString `json:"ids"`
		}
		if json.Unmarshal(head.Data, &d) != nil || len(d.IDs) == 0 {
			return LiveEvent{}, false
		}
		ids := make([]string, 0, len(d.IDs))
		for _, raw := range d.IDs {
			if clean := strings.TrimSpace(string(raw)); clean != "" {
				ids = append(ids, "bili:"+clean)
			}
		}
		if len(ids) == 0 {
			return LiveEvent{}, false
		}
		return LiveEvent{
			Kind:       LiveEventSuperChatDelete,
			DeletedIDs: ids,
		}, true

	case "INTERACT_WORD":
		var d struct {
			UName   string `json:"uname"`
			MsgType int    `json:"msg_type"` // 1=enter, 2=follow, 3=share
		}
		if json.Unmarshal(head.Data, &d) != nil || d.UName == "" {
			return LiveEvent{}, false
		}
		if d.MsgType != 2 && d.MsgType != 3 {
			return LiveEvent{}, false // skip noisy enter spam
		}
		txt := "关注了主播"
		if d.MsgType == 3 {
			txt = "分享了直播间"
		}
		return LiveEvent{Kind: LiveEventInteract, User: strings.TrimSpace(d.UName), Text: txt}, true

	case "PREPARING":
		return LiveEvent{Kind: LiveEventStatus, Text: "主播已下播"}, true
	case "LIVE":
		return LiveEvent{Kind: LiveEventStatus, Text: "直播已开始"}, true
	}
	return LiveEvent{}, false
}

func liveReconnectDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	d := float64(3*time.Second) * math.Pow(1.6, float64(attempt))
	if d >= float64(30*time.Second) || math.IsNaN(d) || math.IsInf(d, 0) {
		return 30 * time.Second
	}
	return time.Duration(math.Round(d))
}

func (c *Client) sleepLiveWSBackoff(ctx context.Context, attempt int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.backoffFn != nil {
		if err := c.backoffFn(ctx, attempt); err != nil {
			return err
		}
		return ctx.Err()
	}
	t := time.NewTimer(liveReconnectDelay(attempt))
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func liveAuthReplyOK(body []byte) bool {
	b := bytes.TrimSpace(body)
	if len(b) == 0 {
		return true
	}
	var reply struct {
		Code int `json:"code"`
	}
	return json.Unmarshal(b, &reply) == nil && reply.Code == 0
}

func (c *Client) dialLiveWS(ctx context.Context, roomID int64, info LiveDanmuInfo, buvid3 string, uid int64) (*websocket.Conn, error) {
	var hc *http.Client
	if c.mediaHTTP != nil {
		wsHC := *c.mediaHTTP
		wsHC.Timeout = 0
		hc = &wsHC
	}
	dialOpts := &websocket.DialOptions{
		HTTPClient: hc,
		HTTPHeader: http.Header{
			"User-Agent": {DefaultUA},
			"Origin":     {"https://live.bilibili.com"},
		},
	}
	var (
		conn    *websocket.Conn
		dialErr = errors.New("bili: no live danmaku hosts")
	)
	for _, h := range info.Hosts {
		wsURL := fmt.Sprintf("wss://%s:%d/sub", h.Host, h.WSSPort)
		dctx, dcancel := context.WithTimeout(ctx, 10*time.Second)
		conn, _, dialErr = websocket.Dial(dctx, wsURL, dialOpts)
		dcancel()
		if dialErr == nil {
			break
		}
	}
	if dialErr != nil {
		return nil, dialErr
	}
	conn.SetReadLimit(liveMaxDecompressBytes)

	authBody, _ := json.Marshal(map[string]any{
		"uid":      uid,
		"roomid":   roomID,
		"protover": 3,
		"buvid":    buvid3,
		"platform": "web",
		"type":     2,
		"key":      info.Token,
	})
	wctx, wcancel := context.WithTimeout(ctx, 8*time.Second)
	err := conn.Write(wctx, websocket.MessageBinary, encodeLivePacket(liveProtoInt, liveOpAuth, authBody))
	wcancel()
	if err != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		return nil, err
	}
	return conn, nil
}

// LiveConnect establishes a real-time Bilibili live danmaku WebSocket
// connection (op=7 auth with buvid3+token, 30s op=2 heartbeat, zlib+brotli
// decoding, and exponential-backoff auto-reconnect) and invokes onEvent for
// each received event until closed.
func (c *Client) LiveConnect(ctx context.Context, roomID int64, onEvent func(LiveEvent)) (func(), error) {
	if roomID <= 0 {
		return nil, errors.New("bili: invalid live room id")
	}
	info, err := c.LiveDanmuInfo(ctx, roomID)
	if err != nil {
		return nil, err
	}
	buvid3, _ := c.ensureBuvid(ctx)
	uid := c.CurrentAccount().MID

	conn, err := c.dialLiveWS(ctx, roomID, info, buvid3, uid)
	if err != nil {
		return nil, err
	}

	wsCtx, cancel := context.WithCancel(context.Background())
	var closeOnce sync.Once
	stop := func() {
		closeOnce.Do(cancel)
	}

	serveConn := func(active *websocket.Conn) (authed bool) {
		defer func() {
			_ = active.Close(websocket.StatusNormalClosure, "")
		}()
		hbDone := make(chan struct{})
		defer close(hbDone)
		go func() {
			tk := time.NewTicker(liveHeartbeatInterval)
			defer tk.Stop()
			for {
				select {
				case <-wsCtx.Done():
					return
				case <-hbDone:
					return
				case <-tk.C:
					wctx, wcancel := context.WithTimeout(wsCtx, 8*time.Second)
					werr := active.Write(wctx, websocket.MessageBinary, encodeLivePacket(liveProtoInt, liveOpHeartbeat, []byte("[object Object]")))
					wcancel()
					if werr != nil {
						return
					}
				}
			}
		}()

		for {
			_, data, rerr := active.Read(wsCtx)
			if rerr != nil {
				return authed
			}
			frames, derr := decodeLiveFrames(data)
			if derr != nil {
				continue
			}
			for _, f := range frames {
				switch f.op {
				case liveOpAuthReply:
					if liveAuthReplyOK(f.body) {
						authed = true
					}
				case liveOpHeartbeatReply:
					if len(f.body) >= 4 && onEvent != nil {
						pop := binary.BigEndian.Uint32(f.body[:4])
						onEvent(LiveEvent{Kind: LiveEventPopularity, Popularity: pop})
					}
				case liveOpCommand:
					if ev, ok := parseLiveCommand(f.body); ok && onEvent != nil {
						onEvent(ev)
					}
				}
			}
		}
	}

	// Background heartbeat + read + auto-reconnect loop.
	go func() {
		defer stop()
		retries := 0
		cur := conn
		for {
			if serveConn(cur) {
				retries = 0
			}
			if wsCtx.Err() != nil {
				return
			}
			for {
				if retries >= liveMaxReconnects || wsCtx.Err() != nil {
					return
				}
				attempt := retries
				retries++
				if err := c.sleepLiveWSBackoff(wsCtx, attempt); err != nil {
					return
				}
				rctx, rcancel := context.WithTimeout(wsCtx, 10*time.Second)
				if fresh, ferr := c.LiveDanmuInfo(rctx, roomID); ferr == nil && len(fresh.Hosts) > 0 {
					info = fresh
				}
				if b3, _ := c.ensureBuvid(rctx); b3 != "" {
					buvid3 = b3
				}
				uid = c.CurrentAccount().MID
				nextConn, derr := c.dialLiveWS(rctx, roomID, info, buvid3, uid)
				rcancel()
				if derr == nil {
					cur = nextConn
					break
				}
			}
		}
	}()

	return stop, nil
}

type flexFloat64 float64

func (f *flexFloat64) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" || s == `""` {
		*f = 0
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		u, err := strconv.Unquote(s)
		if err != nil {
			*f = 0
			return nil
		}
		s = strings.TrimSpace(u)
		if s == "" {
			*f = 0
			return nil
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		*f = 0
		return nil
	}
	*f = flexFloat64(v)
	return nil
}

type biliSuperChatPayload struct {
	ID                    flexString  `json:"id"`
	Message               string      `json:"message"`
	Price                 flexFloat64 `json:"price"`
	Time                  flexInt64   `json:"time"`
	StartTime             flexInt64   `json:"start_time"`
	EndTime               flexInt64   `json:"end_time"`
	BackgroundBottomColor string      `json:"background_bottom_color"`
	BackgroundPriceColor  string      `json:"background_price_color"`
	UserInfo              struct {
		UName string `json:"uname"`
	} `json:"user_info"`
}

func parseBiliHexRGB(raw string) uint32 {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(s) == 3 {
		r, er := strconv.ParseUint(s[0:1], 16, 8)
		g, eg := strconv.ParseUint(s[1:2], 16, 8)
		b, eb := strconv.ParseUint(s[2:3], 16, 8)
		if er != nil || eg != nil || eb != nil {
			return 0
		}
		return uint32((r*17)<<16 | (g*17)<<8 | (b * 17))
	}
	if len(s) != 6 {
		return 0
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0
	}
	return uint32(v) & 0x00ffffff
}

func parseBiliEpoch(raw int64) time.Time {
	if raw <= 0 {
		return time.Time{}
	}
	if raw < 10_000_000_000 {
		return time.Unix(raw, 0)
	}
	return time.UnixMilli(raw)
}

func (d biliSuperChatPayload) toLiveEvent(now time.Time) (LiveEvent, bool) {
	msg := strings.TrimSpace(d.Message)
	if msg == "" {
		return LiveEvent{}, false
	}
	startAt := parseBiliEpoch(int64(d.StartTime))
	if startAt.IsZero() {
		startAt = now
	}
	endAt := parseBiliEpoch(int64(d.EndTime))
	durSec := int(d.Time)
	if durSec <= 0 {
		if !endAt.IsZero() && endAt.After(startAt) {
			durSec = max(1, int(math.Round(endAt.Sub(startAt).Seconds())))
		} else {
			durSec = 60
		}
	}
	if endAt.IsZero() {
		endAt = startAt.Add(time.Duration(durSec) * time.Second)
	}
	var id string
	if clean := strings.TrimSpace(string(d.ID)); clean != "" {
		id = "bili:" + clean
	}
	headerColor := parseBiliHexRGB(d.BackgroundBottomColor)
	if headerColor == 0 {
		headerColor = parseBiliHexRGB(d.BackgroundPriceColor)
	}
	return LiveEvent{
		Kind:        LiveEventSuperChat,
		ID:          id,
		User:        strings.TrimSpace(d.UserInfo.UName),
		Text:        msg,
		PriceCNY:    float64(d.Price),
		DurationSec: durSec,
		StartAt:     startAt,
		ExpiresAt:   endAt,
		HeaderColor: headerColor,
	}, true
}
