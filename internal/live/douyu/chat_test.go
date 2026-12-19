package douyu

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"douyin/internal/live"
)

const chatCookie = "acf_username=u123; acf_ltkid=LTK; acf_stk=STK; acf_biz=1; acf_ct=0; dy_did=DEVID99"

// fakeChatEdge answers each request type the client sends with replies[type]
// (messages split by "\n") and records every message it got, in order.
type fakeChatEdge struct {
	replies map[string]string
	mu      sync.Mutex
	got     []map[string]string
	conns   int
}

func (e *fakeChatEdge) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	e.mu.Lock()
	e.conns++
	e.mu.Unlock()
	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		for _, m := range sttMessages(data) {
			e.mu.Lock()
			e.got = append(e.got, m)
			e.mu.Unlock()
			if reply, ok := e.replies[m["type"]]; ok {
				for body := range strings.SplitSeq(reply, "\n") {
					_ = conn.Write(r.Context(), websocket.MessageBinary, EncodeSTT(body))
				}
			}
		}
	}
}

func (e *fakeChatEdge) sent(typ string) map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, m := range e.got {
		if m["type"] == typ {
			return m
		}
	}
	return nil
}

func newChatClient(t *testing.T, edge *fakeChatEdge, cookie string) *Client {
	t.Helper()
	ws := httptest.NewServer(http.HandlerFunc(edge.serve))
	t.Cleanup(ws.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/betard/728", "/betard/12821":
			_ = json.NewEncoder(w).Encode(map[string]any{"room": map[string]any{"room_id": 12821, "show_status": 1}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	c := NewClient(api.Client(), func() string { return cookie })
	c.WebBaseURL, c.MobileBaseURL = api.URL, api.URL
	c.ChatWSURL = "ws" + strings.TrimPrefix(ws.URL, "http")
	c.nowFn = func() time.Time { return time.Unix(1_765_000_000, 0) }
	return c
}

func TestSendChatLogsInChecksAndSends(t *testing.T) {
	edge := &fakeChatEdge{replies: map[string]string{
		"loginreq":    "type@=loginres/userid@=4567/nickname@=小鱼/roomgroup@=1/",
		"h5ckreq":     "type@=h5ckres/rid@=12821/",
		"chatmessage": "type@=chatres/res@=0/",
	}}
	c := newChatClient(t, edge, chatCookie)
	if !c.CanChat() {
		t.Fatal("CanChat with a full login cookie")
	}
	msg, err := c.SendChat(t.Context(), "728", "主播/好@啊")
	if err != nil {
		t.Fatal(err)
	}
	if msg.User != "小鱼" || msg.Text != "主播/好@啊" || msg.ID != "" {
		t.Fatalf("receipt %+v", msg)
	}

	login := edge.sent("loginreq")
	sum := md5.Sum([]byte("1765000000" + vkSalt + "DEVID99"))
	want := map[string]string{
		"roomid": "12821", "username": "u123", "ltkid": "LTK", "stk": "STK", "biz": "1",
		"devid": "DEVID99", "rt": "1765000000", "vk": hex.EncodeToString(sum[:]),
	}
	for k, v := range want {
		if login[k] != v {
			t.Errorf("loginreq %s = %q, want %q", k, login[k], v)
		}
	}
	if ck := edge.sent("h5ckreq"); ck["rid"] != "12821" {
		t.Errorf("h5ckreq %+v", ck)
	}
	// The text crosses the wire escaped and comes back whole.
	if chat := edge.sent("chatmessage"); chat["content"] != "主播/好@啊" {
		t.Errorf("chatmessage content %q", chat["content"])
	}
	if raw := sttBody("content", "a/b@c"); raw != "content@=a@Sb@Ac/" {
		t.Errorf("escaped body %q", raw)
	}
}

func TestSendChatAnswers(t *testing.T) {
	cases := []struct {
		name    string
		replies map[string]string
		check   func(error) bool
	}{
		// No h5ckres and no chatres: the room's copy under our uid confirms it.
		{"echo receipt", map[string]string{
			"loginreq":    "type@=loginres/userid@=4567/",
			"chatmessage": "type@=chatmsg/uid@=999/nn@=别人/txt@=hi/\ntype@=chatmsg/uid@=4567/nn@=小鱼/txt@=hi/",
		}, func(err error) bool { return err == nil }},
		{"guest login", map[string]string{"loginreq": "type@=loginres/userid@=0/"},
			func(err error) bool { return errors.Is(err, live.ErrChatLoginExpired) }},
		{"login error", map[string]string{"loginreq": "type@=error/code@=51/"},
			func(err error) bool { return errors.Is(err, live.ErrChatLoginExpired) }},
		{"rejected", map[string]string{
			"loginreq":    "type@=loginres/userid@=4567/",
			"h5ckreq":     "type@=h5ckres/",
			"chatmessage": "type@=chatres/res@=290/",
		}, func(err error) bool {
			var rej *live.ChatRejected
			return errors.As(err, &rej) && rej.Code == 290
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newChatClient(t, &fakeChatEdge{replies: tc.replies}, chatCookie)
			if _, err := c.SendChat(t.Context(), "728", "hi"); !tc.check(err) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestSendChatSignedOutNeverDials(t *testing.T) {
	edge := &fakeChatEdge{}
	// Signed in to the site (acf_uid), without the chat ticket (acf_ltkid/acf_stk).
	c := newChatClient(t, edge, "acf_uid=4567; acf_auth=x; acf_username=u123")
	if c.CanChat() {
		t.Fatal("CanChat without ltkid/stk")
	}
	if _, err := c.SendChat(t.Context(), "728", "hi"); !errors.Is(err, live.ErrChatSignedOut) {
		t.Fatalf("err = %v", err)
	}
	if edge.conns != 0 {
		t.Fatalf("dialed %d times", edge.conns)
	}
}
