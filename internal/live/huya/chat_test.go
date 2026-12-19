package huya

import (
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"

	"douyin/internal/live"
)

const chatCookie = "yyuid=1234567; udb_passdata=PASS; udb_biztoken=BIZ; guid=G1"

// fakeHuyaSocket plays Huya's web socket for one send: it answers the
// cookie check with validate and sendMessage with status/toast, and keeps
// what it was sent.
type fakeHuyaSocket struct {
	validate int64
	status   int64
	toast    string

	mu     sync.Mutex
	verify tarsFields // WSVerifyCookieReq
	wup    tarsFields // the RequestPacket
	send   tarsFields // SendMessageReq
	user   tarsFields // its UserId
	wupLen int        // the WUP's length prefix
	wupRaw int        // its actual size
}

func (f *fakeHuyaSocket) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var cmd tarsFields
		tarsReadFields(data, &cmd)
		typ, _ := cmd.getInt(0)
		body, _ := cmd.getBytes(1)
		f.mu.Lock()
		switch typ {
		case wsCmdVerifyCookieReq:
			tarsReadFields(body, &f.verify)
			var rsp []byte
			rsp = TarsWriteInt(rsp, 0, f.validate)
			f.mu.Unlock()
			_ = conn.Write(r.Context(), websocket.MessageBinary, wsCommand(wsCmdVerifyCookieRsp, rsp))
			continue
		case wsCmdWupReq:
			f.wupLen, f.wupRaw = int(binary.BigEndian.Uint32(body)), len(body)
			tarsReadFields(body[4:], &f.wup)
			buf, _ := f.wup.getBytes(7)
			var wrap tarsFields
			tarsReadFields(tarsReadBytesMap(buf)["tReq"], &wrap)
			req, _ := wrap.getBytes(0)
			tarsReadFields(req, &f.send)
			user, _ := f.send.getBytes(0)
			tarsReadFields(user, &f.user)

			var rsp []byte
			rsp = TarsWriteInt(rsp, 0, f.status)
			rsp = tarsWriteStruct(rsp, 1, nil)
			rsp = TarsWriteStr(rsp, 2, f.toast)
			f.mu.Unlock()
			out := wsCommand(wsCmdWupRsp, encodeWup("liveui", "sendMessage", "tRsp", tarsWriteStruct(nil, 0, rsp), 1))
			_ = conn.Write(r.Context(), websocket.MessageBinary, out)
			continue
		}
		f.mu.Unlock()
	}
}

func newChatProvider(t *testing.T, sock *fakeHuyaSocket, cookie string) *Provider {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(sock.serve))
	t.Cleanup(srv.Close)
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasPrefix(req.URL.String(), "https://mp.huya.com/cache.php?") {
			return &http.Response{StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(buildMobileResponseJSON(defaultMobileRates(), "ON")))}, nil
		}
		return http.DefaultTransport.RoundTrip(req)
	})}
	p := NewProvider(client, func() string { return cookie })
	p.wsURL = "ws" + strings.TrimPrefix(srv.URL, "http")
	return p
}

func TestHuyaSendChatVerifiesCookieThenSends(t *testing.T) {
	sock := &fakeHuyaSocket{}
	p := newChatProvider(t, sock, chatCookie)
	if !p.CanChat() {
		t.Fatal("CanChat with yyuid and udb_passdata")
	}
	msg, err := p.SendChat(t.Context(), "10188", "主播加油")
	if err != nil {
		t.Fatal(err)
	}
	if msg.Platform != live.PlatformHuya || msg.Text != "主播加油" || msg.ID != "" {
		t.Fatalf("receipt %+v", msg)
	}

	if uid, _ := sock.verify.getInt(0); uid != 1234567 {
		t.Errorf("verify lUid = %d", uid)
	}
	if ck, _ := sock.verify.getStr(2); ck != chatCookie {
		t.Errorf("verify sCookie = %q", ck)
	}
	if sock.wupLen != sock.wupRaw {
		t.Errorf("WUP length prefix %d, packet %d bytes", sock.wupLen, sock.wupRaw)
	}
	if v, _ := sock.wup.getInt(1); v != 3 {
		t.Errorf("WUP version %d", v)
	}
	servant, _ := sock.wup.getStr(5)
	fn, _ := sock.wup.getStr(6)
	if servant != "liveui" || fn != "sendMessage" {
		t.Errorf("WUP call %s.%s", servant, fn)
	}
	if text, _ := sock.send.getStr(3); text != "主播加油" {
		t.Errorf("sContent = %q", text)
	}
	// The presenter is the room's anchor uid (998877 in the mock room).
	for _, tag := range []byte{1, 2, 8} {
		if v, _ := sock.send.getInt(tag); v != 998877 {
			t.Errorf("SendMessageReq tag %d = %d", tag, v)
		}
	}
	if uid, _ := sock.user.getInt(0); uid != 1234567 {
		t.Errorf("UserId.lUid = %d", uid)
	}
	if guid, _ := sock.user.getStr(1); guid != "G1" {
		t.Errorf("UserId.sGuid = %q", guid)
	}
	if ck, _ := sock.user.getStr(4); ck != chatCookie {
		t.Errorf("UserId.sCookie = %q", ck)
	}
}

func TestHuyaSendChatFailures(t *testing.T) {
	t.Run("cookie refused", func(t *testing.T) {
		p := newChatProvider(t, &fakeHuyaSocket{validate: 1}, chatCookie)
		if _, err := p.SendChat(t.Context(), "10188", "hi"); !errors.Is(err, live.ErrChatLoginExpired) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("message refused", func(t *testing.T) {
		p := newChatProvider(t, &fakeHuyaSocket{status: 5, toast: "您已被禁言"}, chatCookie)
		_, err := p.SendChat(t.Context(), "10188", "hi")
		var rej *live.ChatRejected
		if !errors.As(err, &rej) || rej.Code != 5 || rej.Msg != "您已被禁言" {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("signed out", func(t *testing.T) {
		// A uid alone (no udb_* login) can't chat.
		p := newChatProvider(t, &fakeHuyaSocket{}, "yyuid=1234567")
		if p.CanChat() {
			t.Fatal("CanChat without a udb login")
		}
		if _, err := p.SendChat(t.Context(), "10188", "hi"); !errors.Is(err, live.ErrChatSignedOut) {
			t.Fatalf("err = %v", err)
		}
	})
}
