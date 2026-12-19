package dy

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	defaultLiveWSURL         = "wss://webcast5-ws-web-lf.douyin.com/webcast/im/push/v2/"
	defaultLiveHBInterval    = 10 * time.Second
	livePushDecompressLimit  = 4 << 20
	liveWSMaxReconnectTries  = 20
	liveGuestUniqueIDBase    = int64(7319000000000000000)
	liveGuestUniqueIDRange   = int64(1000000000)
)

// LiveHeartbeatFrame returns the 4-byte Protobuf PushFrame payload_type="hb"
// (field 7 = "hb": 0x3a, 0x02, 'h', 'b').
func LiveHeartbeatFrame() []byte {
	return []byte{0x3a, 0x02, 'h', 'b'}
}

// NewLiveUserUniqueID generates a 19-digit guest user_unique_id matching
// Douyin live web audience sessions.
func NewLiveUserUniqueID() string {
	n, err := rand.Int(rand.Reader, big.NewInt(liveGuestUniqueIDRange))
	if err != nil {
		return strconv.FormatInt(liveGuestUniqueIDBase+time.Now().UnixNano()%liveGuestUniqueIDRange, 10)
	}
	return strconv.FormatInt(liveGuestUniqueIDBase+n.Int64(), 10)
}

// LiveWSStub computes the 32-char lowercase hex MD5 X-MS-STUB passed to
// webmssdk frontierSign({"X-MS-STUB": stub}) for Douyin live WebSocket push.
func LiveWSStub(realRoomID, userUniqueID string) string {
	raw := "live_id=1,aid=6383,version_code=180800,webcast_sdk_version=1.0.14-beta.0," +
		"room_id=" + realRoomID + ",sub_room_id=,sub_channel_id=,did_rule=3,user_unique_id=" + userUniqueID + "," +
		"device_platform=web,device_type=,ac=,identity=audience"
	sum := md5.Sum([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// DecodeLivePushFrame decodes a binary Douyin WebSocket PushFrame, gunzipping
// field 8 (up to 4 MiB), building the mandatory "ack" PushFrame (field 2 = log_id,
// field 7 = "ack", field 8 = internal_ext) whenever Response.need_ack != 0,
// and extracting chat/gift/lottery messages via liveMessages.
func DecodeLivePushFrame(frame []byte) (messages []LiveMessage, ackFrame []byte, err error) {
	push, err := fields(frame)
	if err != nil {
		return nil, nil, err
	}
	logID := protoField(push, 2).v
	data := protoField(push, 8).raw
	if len(data) == 0 {
		return nil, nil, nil
	}
	if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		r, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, nil, err
		}
		unzipped, rerr := io.ReadAll(io.LimitReader(r, livePushDecompressLimit+1))
		_ = r.Close()
		if rerr != nil {
			return nil, nil, rerr
		}
		if len(unzipped) > livePushDecompressLimit {
			return nil, nil, errors.New("dy: live push exceeds decode limit")
		}
		data = unzipped
	}
	respFields, err := fields(data)
	if err != nil {
		return nil, nil, err
	}
	if protoField(respFields, 9).v != 0 {
		internalExt := protoField(respFields, 5).raw
		ackFrame = []byte(pb(nil).uint(2, logID).str(7, "ack").bytes(8, internalExt))
	}
	return liveMessages(respFields), ackFrame, nil
}

// LiveWSConfig configures a pure-Go Douyin live WebSocket danmaku connection.
type LiveWSConfig struct {
	RoomID            string
	WebRID            string
	UserUniqueID      string
	Signature         string
	Sign              func(ctx context.Context, realRoomID, userUniqueID, stub string) (string, error)
	Cookie            string
	WSURL             string
	HeartbeatInterval time.Duration
	Backoff           func(ctx context.Context, attempt int) error
}

func liveWSReconnectDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	d := float64(3*time.Second) * math.Pow(1.6, float64(attempt))
	if d >= float64(30*time.Second) || math.IsNaN(d) || math.IsInf(d, 0) {
		return 30 * time.Second
	}
	return time.Duration(math.Round(d))
}

func sleepLiveWSBackoff(ctx context.Context, custom func(context.Context, int) error, attempt int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if custom != nil {
		if err := custom(ctx, attempt); err != nil {
			return err
		}
		return ctx.Err()
	}
	t := time.NewTimer(liveWSReconnectDelay(attempt))
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func buildLiveWSEndpoint(baseWS, realRoomID, userUniqueID, sig string, nowMs int64) string {
	base := strings.TrimSpace(baseWS)
	if base == "" {
		base = defaultLiveWSURL
	}
	nowStr := strconv.FormatInt(nowMs, 10)
	internalExt := fmt.Sprintf("internal_src:dim|wss_push_room_id:%s|wss_push_did:%s|first_req_ms:%s|fetch_time:%s|seq:1|wss_info:0-%s-0-0",
		realRoomID, userUniqueID, nowStr, nowStr, nowStr)
	qs := "app_name=douyin_web&version_code=180800" +
		"&webcast_sdk_version=1.0.14-beta.0&update_version_code=1.0.14-beta.0&compress=gzip&device_platform=web" +
		"&cookie_enabled=true&screen_width=1920&screen_height=1080&browser_language=zh-CN&browser_platform=Win32" +
		"&browser_name=Mozilla&browser_version=5.0&browser_online=true&tz_name=Asia/Shanghai" +
		"&cursor=t-" + nowStr + "_r-1_d-1_u-1_fh-7392091211001140287" +
		"&internal_ext=" + url.QueryEscape(internalExt) +
		"&host=" + url.QueryEscape("https://live.douyin.com") +
		"&aid=6383&live_id=1&did_rule=3&endpoint=live_pc&support_wrds=1" +
		"&user_unique_id=" + url.QueryEscape(userUniqueID) +
		"&im_path=" + url.QueryEscape("/webcast/im/fetch/") +
		"&identity=audience&need_persist_msg_count=4" +
		"&insert_task_id=&live_reason=&room_id=" + url.QueryEscape(realRoomID) +
		"&heartbeatDuration=0&signature=" + url.QueryEscape(sig)
	if strings.Contains(base, "?") {
		return base + "&" + qs
	}
	return base + "?" + qs
}

// LiveConnectWS connects to Douyin's live danmaku WebSocket push service in
// pure Go, sending 10s "hb" heartbeats, gunzipping PushFrame payloads (4 MiB
// cap), replying with mandatory "ack" frames on Response.need_ack != 0,
// invoking onMessages with decoded LiveMessages, and auto-reconnecting with
// exponential backoff until ctx is canceled or stop is called.
func (c *Client) LiveConnectWS(ctx context.Context, cfg LiveWSConfig, onMessages func([]LiveMessage)) (func(), error) {
	realRoomID := strings.TrimSpace(cfg.RoomID)
	if realRoomID == "" && strings.TrimSpace(cfg.WebRID) != "" && c != nil {
		v, err := c.LiveRoom(ctx, strings.TrimSpace(cfg.WebRID))
		if err != nil {
			return nil, err
		}
		if v.Live != nil {
			realRoomID = strings.TrimSpace(v.Live.RoomID)
		}
	}
	if realRoomID == "" {
		return nil, errors.New("dy: empty live room_id for WebSocket")
	}

	userUniqueID := strings.TrimSpace(cfg.UserUniqueID)
	if userUniqueID == "" {
		userUniqueID = NewLiveUserUniqueID()
	}

	resolveSig := func(callCtx context.Context, uid string) (string, error) {
		if s := strings.TrimSpace(cfg.Signature); s != "" {
			return s, nil
		}
		if cfg.Sign != nil {
			stub := LiveWSStub(realRoomID, uid)
			s, err := cfg.Sign(callCtx, realRoomID, uid, stub)
			if err != nil {
				return "", err
			}
			s = strings.TrimSpace(s)
			if s == "" {
				return "", errors.New("dy: empty live WebSocket signature")
			}
			return s, nil
		}
		return "", errors.New("dy: missing live WebSocket signature")
	}

	resolveCookie := func(callCtx context.Context) string {
		if ck := strings.TrimSpace(cfg.Cookie); ck != "" {
			return ck
		}
		if c != nil {
			return c.liveAnonTTWID(callCtx, "")
		}
		return ""
	}

	hbInterval := cfg.HeartbeatInterval
	if hbInterval <= 0 {
		hbInterval = defaultLiveHBInterval
	}

	dial := func(callCtx context.Context, uid string) (*websocket.Conn, error) {
		sig, err := resolveSig(callCtx, uid)
		if err != nil {
			return nil, err
		}
		nowMs := time.Now().UnixMilli()
		if c != nil {
			nowMs = c.now().UnixMilli()
		}
		wsURL := buildLiveWSEndpoint(cfg.WSURL, realRoomID, uid, sig, nowMs)
		hdr := http.Header{
			"User-Agent": {ua},
			"Origin":     {"https://live.douyin.com"},
		}
		if ck := resolveCookie(callCtx); ck != "" {
			hdr.Set("Cookie", ck)
		}
		var hc *http.Client
		if c != nil && c.http != nil {
			wsHC := *c.http
			wsHC.Timeout = 0
			hc = &wsHC
		}
		dctx, dcancel := context.WithTimeout(callCtx, 10*time.Second)
		conn, _, err := websocket.Dial(dctx, wsURL, &websocket.DialOptions{
			HTTPClient: hc,
			HTTPHeader: hdr,
		})
		dcancel()
		if err != nil {
			return nil, err
		}
		conn.SetReadLimit(livePushDecompressLimit)
		return conn, nil
	}

	conn, err := dial(ctx, userUniqueID)
	if err != nil {
		return nil, err
	}

	wsCtx, cancel := context.WithCancel(ctx)
	var closeOnce sync.Once
	stop := func() {
		closeOnce.Do(cancel)
	}

	hbPayload := LiveHeartbeatFrame()
	serveConn := func(active *websocket.Conn) (receivedFrame bool) {
		defer func() {
			_ = active.Close(websocket.StatusNormalClosure, "")
		}()
		hbDone := make(chan struct{})
		defer close(hbDone)
		go func() {
			tk := time.NewTicker(hbInterval)
			defer tk.Stop()
			for {
				select {
				case <-wsCtx.Done():
					return
				case <-hbDone:
					return
				case <-tk.C:
					wctx, wcancel := context.WithTimeout(wsCtx, 5*time.Second)
					werr := active.Write(wctx, websocket.MessageBinary, hbPayload)
					wcancel()
					if werr != nil {
						return
					}
				}
			}
		}()

		for {
			_, rawFrame, rerr := active.Read(wsCtx)
			if rerr != nil {
				return receivedFrame
			}
			msgs, ackFrame, derr := DecodeLivePushFrame(rawFrame)
			if derr != nil {
				continue
			}
			receivedFrame = true
			if len(ackFrame) > 0 {
				wctx, wcancel := context.WithTimeout(wsCtx, 5*time.Second)
				_ = active.Write(wctx, websocket.MessageBinary, ackFrame)
				wcancel()
			}
			if len(msgs) > 0 && onMessages != nil {
				onMessages(msgs)
			}
		}
	}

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
				if retries >= liveWSMaxReconnectTries || wsCtx.Err() != nil {
					return
				}
				attempt := retries
				retries++
				if err := sleepLiveWSBackoff(wsCtx, cfg.Backoff, attempt); err != nil {
					return
				}
				uid := userUniqueID
				if strings.TrimSpace(cfg.UserUniqueID) == "" && cfg.Sign != nil {
					uid = NewLiveUserUniqueID()
				}
				nextConn, derr := dial(wsCtx, uid)
				if derr == nil {
					userUniqueID = uid
					cur = nextConn
					break
				}
			}
		}
	}()

	return stop, nil
}
