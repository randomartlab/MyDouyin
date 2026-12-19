package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"

	"douyin/internal/dy"
)

func liveCommentRoom(context.Context) (dy.Live, error) {
	return dy.Live{WebRID: "123456", RoomID: "7400000000000000001"}, nil
}

func writeDouyinLogin(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := `[{"name":"sessionid","value":"s","domain":".douyin.com","path":"/"}]`
	if err := os.WriteFile(filepath.Join(dir, "cookies.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func coreErrCode(err error) string {
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// The comment goes out on the room's own page in this device's WebView, once
// the page has its signing, and comes back as the chat line Douyin took (#864).
func TestDouyinLiveCommentSignsOnTheRoomPageOverTheBridge(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	c := startCore(t, Config{})
	conn := dialWS(t, c, "/api/v1/native/bridge")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for !c.env.bridge.Connected() && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	writeDouyinLogin(t, c.env.profileDir)

	type result struct {
		item DanmakuItem
		err  error
	}
	done := make(chan result, 1)
	go func() {
		item, err := c.env.sendDouyinLiveComment(ctx, liveCommentRoom, "  主播好  ")
		done <- result{item, err}
	}()
	reply := func(id string, value any) {
		t.Helper()
		text, _ := json.Marshal(value) // the page's JSON.stringify
		if err := wsjson.Write(ctx, conn, map[string]any{"id": id, "result": map[string]any{"value": string(text)}}); err != nil {
			t.Fatal(err)
		}
	}
	var scripts []string
	for i := 0; i < 3; i++ {
		var req struct {
			ID     string
			Method string
			Params struct {
				URL         string
				JS          string
				Blank       bool
				SeedCookies []webCookie
			}
		}
		if err := wsjson.Read(ctx, conn, &req); err != nil {
			t.Fatal(err)
		}
		if req.Method != "webview.eval" || req.Params.URL != "https://live.douyin.com/123456" || req.Params.Blank {
			t.Fatalf("eval %d went to %s %q blank=%v", i, req.Method, req.Params.URL, req.Params.Blank)
		}
		if len(req.Params.SeedCookies) != 1 || req.Params.SeedCookies[0].Name != "sessionid" {
			t.Fatalf("eval %d seeded %+v, want the Douyin login", i, req.Params.SeedCookies)
		}
		scripts = append(scripts, req.Params.JS)
		switch i {
		case 0:
			reply(req.ID, "") // still loading
		case 1:
			reply(req.ID, "ready")
		case 2:
			body := `{"status_code":0,"data":{"msg_id_str":"9","content":"主播好","user":{"nickname":"我"}}}`
			reply(req.ID, `{"http":200,"body":`+strconvQuote(body)+`}`)
		}
	}
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.item.Text != "主播好" || r.item.User != "我" {
		t.Fatalf("got %+v", r.item)
	}
	if !strings.Contains(scripts[0], "m.muted = true") || !strings.Contains(scripts[0], `"/123456"`) {
		t.Errorf("readiness script should mute the hidden page and check the room: %s", scripts[0])
	}
	if !strings.Contains(scripts[2], "/webcast/room/chat/") || !strings.Contains(scripts[2], `"7400000000000000001","主播好"`) {
		t.Errorf("send script lacks the room or the trimmed text: %s", scripts[2])
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestDouyinLiveCommentRefusesBeforeTouchingThePage(t *testing.T) {
	e := &env{profileDir: t.TempDir(), bridge: &bridge{}}
	ctx := t.Context()
	if _, err := e.sendDouyinLiveComment(ctx, liveCommentRoom, "  "); coreErrCode(err) != "bad_request" {
		t.Errorf("empty text: %v", err)
	}
	if _, err := e.sendDouyinLiveComment(ctx, liveCommentRoom, strings.Repeat("字", dy.LiveCommentLimit+1)); coreErrCode(err) != "bad_request" {
		t.Errorf("long text: %v", err)
	}
	noRoomID := func(context.Context) (dy.Live, error) { return dy.Live{WebRID: "123456"}, nil }
	if _, err := e.sendDouyinLiveComment(ctx, noRoomID, "hi"); coreErrCode(err) != "bad_request" {
		t.Errorf("room without its numeric ID: %v", err)
	}
	if _, err := e.sendDouyinLiveComment(ctx, liveCommentRoom, "hi"); coreErrCode(err) != "need_login" {
		t.Errorf("signed out: %v", err)
	}
	writeDouyinLogin(t, e.profileDir)
	if _, err := e.sendDouyinLiveComment(ctx, liveCommentRoom, "hi"); coreErrCode(err) != "need_companion" {
		t.Errorf("no WebView on the bridge: %v", err)
	}
}

func TestLiveModeCommentsOnlyInDouyinRooms(t *testing.T) {
	m := &liveMode{e: &env{profileDir: t.TempDir()}}
	if _, err := m.SendLiveComment(t.Context(), "huya:660000", "hi"); coreErrCode(err) != "unsupported" {
		t.Errorf("huya room: %v", err)
	}
	if _, err := m.SendLiveComment(t.Context(), "660000", "hi"); coreErrCode(err) != "bad_request" {
		t.Errorf("bare ID: %v", err)
	}
	d := &dyMode{e: &env{profileDir: t.TempDir()}}
	if _, err := d.SendLiveComment(t.Context(), "7400000000000000002", "hi"); coreErrCode(err) != "bad_request" {
		t.Errorf("a video, not a room: %v", err)
	}
}

func TestDouyinLiveRoomKeepsAKnownRoomID(t *testing.T) {
	fetched := 0
	fetch := func(_ context.Context, rid string) (dy.Video, error) {
		fetched++
		return dy.Video{Live: &dy.Live{RoomID: "88"}}, nil
	}
	l, err := douyinLiveRoom(t.Context(), fetch, "123", &dy.Live{WebRID: "123", RoomID: "77"})
	if err != nil || l.RoomID != "77" || fetched != 0 {
		t.Fatalf("known room: %+v %v fetched=%d", l, err, fetched)
	}
	l, err = douyinLiveRoom(t.Context(), fetch, "123", &dy.Live{WebRID: "123"})
	if err != nil || l.RoomID != "88" || l.WebRID != "123" || fetched != 1 {
		t.Fatalf("fetched room: %+v %v fetched=%d", l, err, fetched)
	}
	ended := func(context.Context, string) (dy.Video, error) { return dy.Video{}, dy.ErrLiveEnded }
	if _, err := douyinLiveRoom(t.Context(), ended, "123", nil); coreErrCode(err) != "not_found" {
		t.Errorf("ended room: %v", err)
	}
}
