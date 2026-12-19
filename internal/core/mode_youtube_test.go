package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"douyin/internal/yt"
)

// fakeYT is the YouTube a test plays against: one video, signed by
// whatever the test pairs or connects. Methods a test does not reach are
// the nil interface's and panic.
type fakeYT struct {
	yt.Service
	ws        *yt.WatchSession
	home      yt.PageSigning
	homeCalls int
}

func (f *fakeYT) HomeSigning(context.Context) (yt.PageSigning, error) {
	f.homeCalls++
	return f.home, nil
}

func (f *fakeYT) WaaCreate(context.Context) (*yt.BotGuardChallenge, error) {
	return nil, errors.New("unexpected WaaCreate")
}

func (f *fakeYT) HasSession() bool                                        { return false }
func (f *fakeYT) MediaHeaders() map[string]string                         { return map[string]string{} }
func (f *fakeYT) MediaClient() *http.Client                               { return http.DefaultClient }
func (f *fakeYT) SetSigning(string, int)                                  {}
func (f *fakeYT) Watch(context.Context, string) (*yt.WatchSession, error) { return f.ws, nil }
func (f *fakeYT) WatchDetail(_ context.Context, id, _ string, _ bool) (yt.VideoDetail, error) {
	if f.ws != nil && f.ws.Detail.ID != "" {
		return f.ws.Detail, nil
	}
	return yt.VideoDetail{
		Video: yt.Video{
			ID: id, Title: "Silicon Deep Dive", Author: "TechLab", ChannelID: "UC123",
			AuthorAvatar: "https://yt3.ggpht.com/avatar.jpg", ViewText: "94万次观看", PublishText: "2天前",
		},
		FullDescription: "Hardware pipeline overview.",
		LikesText:       "6.8K",
		SubCountText:    "42万位订阅者",
		CommentsToken:   "tok-root",
	}, nil
}
func (f *fakeYT) Comments(_ context.Context, token string) (yt.CommentPage, error) {
	switch token {
	case "tok-root":
		return yt.CommentPage{
			TotalText:    "2,410",
			Continuation: "tok-page2",
			HasMore:      true,
			Items: []yt.Comment{{
				ID: "yt-c1", Author: "Alice", Avatar: "https://yt3.ggpht.com/u1.jpg",
				Text: "Great breakdown!", TimeText: "1天前", Likes: "1.2K",
				ReplyCount: 4, ReplyToken: "tok-rep-c1", Pinned: true,
			}},
		}, nil
	case "tok-rep-c1":
		return yt.CommentPage{
			Items: []yt.Comment{{
				ID: "yt-r1", Author: "Bob", Avatar: "https://yt3.ggpht.com/u2.jpg",
				Text: "Agreed!", TimeText: "12小时前", Likes: "35",
			}},
		}, nil
	default:
		return yt.CommentPage{}, nil
	}
}
func (f *fakeYT) FetchText(context.Context, string) (string, error) {
	// Like player_es6_tcl, this needs mutable intrinsics and ES2020 syntax.
	return `var _yt_player={};(function(g){var window=this;
Object.defineProperty(Symbol, "dispose", {value: Symbol.dispose ?? Symbol("dispose")});
var slots = [];
g.Q = function() {};
g.Q.prototype.set = function(k,v) { this[k] = v; };
g.Q.prototype.get = function(k) { return this[k]; };
g.Q.prototype.sign = function() { this.n = this.n.split("").reverse().join("") + this.key; };
Sg=function(a,b,c){c=c??document?.location.href;var key=slots[0]%10;a=new g.Q(a,!0);a.key=key;slots[0]=0;return a};
function caller(){slots[0]=17;u=Sg("url");}
})(_yt_player);`, nil
}
func (f *fakeYT) WaaGenerateIT(_ context.Context, bg, _ string) (string, int, error) {
	if bg != "bg-snapshot" {
		return "", 0, errors.New("unexpected snapshot " + bg)
	}
	return "integrity", 43200, nil
}

func fakeWatch() *yt.WatchSession {
	return &yt.WatchSession{
		VideoID:         "dQw4w9WgXcQ",
		Detail:          yt.VideoDetail{Video: yt.Video{ID: "dQw4w9WgXcQ", Title: "t", DurationSec: 10}},
		ServerABRURL:    "https://rr1.googlevideo.com/videoplayback?n=ORIG&x=1",
		UstreamerConfig: []byte{1},
		PlayerJSURL:     "https://www.youtube.com/s/player/abc/player_es6.vflset/en_US/base.js",
		BgChallenge:     &yt.BotGuardChallenge{Program: "p", GlobalName: "bgvm", InterpreterJS: "/*vm*/"},
		YTCfgRaw:        `{"page":"watch"}`,
		Formats: []yt.Format{
			{Itag: 137, IsVideo: true, MimeType: "video/mp4", Codecs: "avc1.640028", Width: 1920, Height: 1080, Bitrate: 4000000},
			{Itag: 140, IsAudio: true, MimeType: "audio/mp4", Codecs: "mp4a.40.2", Bitrate: 128000},
		},
	}
}

// startYTCore starts a core whose YouTube is fake.
func startYTCore(t *testing.T) *Core {
	t.Helper()
	old := newYTService
	newYTService = func(yt.Config) yt.Service { return &fakeYT{ws: fakeWatch()} }
	t.Cleanup(func() { newYTService = old })
	c, err := Start(t.TempDir(), t.TempDir(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Stop)
	return c
}

type errorEnvelope struct {
	Error Error `json:"error"`
}

func postPlay(t *testing.T, c *Core, id string) (int, errorEnvelope) {
	t.Helper()
	body, _ := json.Marshal(PlayRequest{Source: ModeYouTube, ID: id})
	req, _ := http.NewRequest(http.MethodPost, c.Info().APIBaseURL+"/api/v1/play", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+c.Info().Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var env errorEnvelope
	_ = json.NewDecoder(resp.Body).Decode(&env)
	return resp.StatusCode, env
}

func TestYTBotChallengeDoesNotAskForDeviceLogin(t *testing.T) {
	c := startYTCore(t)
	newYTService = func(yt.Config) yt.Service {
		return &fakeYT{ws: &yt.WatchSession{NeedSignIn: true, PlayabilityErr: "请登录，以便我们确认你不是聊天机器人"}}
	}
	status, env := postPlay(t, c, "dQw4w9WgXcQ")
	if status != http.StatusForbidden || env.Error.Code != "youtube_verification" || env.Error.Action != ActionProxy {
		t.Fatalf("play test: HTTP %d, %+v", status, env.Error)
	}
}

// fakeCompanion is a paired desktop whose YouTube signer fails as told.
type fakeCompanion struct {
	mu   sync.Mutex
	asks []YTPrepare
}

func (f *fakeCompanion) Online() bool { return true }
func (f *fakeCompanion) WebEval(context.Context, string, string, string, string) (WebResult, error) {
	return WebResult{}, errors.New("not here")
}
func (f *fakeCompanion) YTPrepare(_ context.Context, req YTPrepare) (YTPrepared, error) {
	f.mu.Lock()
	f.asks = append(f.asks, req)
	f.mu.Unlock()
	return YTPrepared{}, errors.New("desktop signer says no")
}

func TestYTPlaySignsThroughPairedCompanion(t *testing.T) {
	c := startYTCore(t)
	comp := &fakeCompanion{}
	c.env.setOffload(comp)

	status, env := postPlay(t, c, "dQw4w9WgXcQ")

	comp.mu.Lock()
	asks := append([]YTPrepare(nil), comp.asks...)
	comp.mu.Unlock()
	ws := fakeWatch()
	if len(asks) != 1 || asks[0].VideoID != ws.VideoID || asks[0].ServerABRURL != ws.ServerABRURL || asks[0].PlayerJSURL != ws.PlayerJSURL || asks[0].OrigN != "" {
		t.Fatalf("companion asked %+v", asks)
	}
	if ch := asks[0].BgChallenge; ch == nil || yt.BotGuardChallenge(*ch) != *ws.BgChallenge || asks[0].YTCfgRaw != ws.YTCfgRaw {
		t.Fatal("companion did not receive the watch challenge and ytcfg")
	}
	// With no WebView to fall back on, the companion's own failure is the answer.
	if status != http.StatusBadGateway || !strings.Contains(env.Error.Message, "desktop signer says no") {
		t.Fatalf("got %d %+v", status, env)
	}
}

func TestYouTubePlayWithoutSignerAsksForCompanion(t *testing.T) {
	c := startYTCore(t)

	status, env := postPlay(t, c, "dQw4w9WgXcQ")

	if status != http.StatusServiceUnavailable || env.Error.Code != "need_companion" || env.Error.Action != ActionCompanion {
		t.Fatalf("got %d %+v", status, env)
	}
	if !strings.Contains(env.Error.Message, "客厅伴侣") {
		t.Fatalf("message gives no way out: %q", env.Error.Message)
	}
}

func TestYTSolveNWithoutWebView(t *testing.T) {
	e := &env{}
	sign := newYTSigner(e, &fakeYT{})
	jsURL := fakeWatch().PlayerJSURL
	if n, err := sign.solveN(t.Context(), jsURL, "abc"); err != nil || n != "cba7" {
		t.Fatalf("standalone solveN = %q, %v", n, err)
	}
	e.setOffload(&fakeCompanion{})
	if n, err := sign.solveN(t.Context(), jsURL, "def"); err != nil || n != "fed7" {
		t.Fatalf("after companion failure solveN = %q, %v", n, err)
	}
}

func TestYTPrepareUsesTVWebViewOnlyForBotGuard(t *testing.T) {
	c := startYTCore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	u := strings.Replace(c.Info().APIBaseURL, "http://", "ws://", 1) + "/api/v1/native/bridge?token=" + url.QueryEscape(c.Info().Token)
	conn, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	var mu sync.Mutex
	var steps []string
	var snapshots []string
	go func() {
		// Tag each fake token with the minter that issued it.
		var generation byte
		for {
			var req struct {
				ID     string `json:"id"`
				Method string `json:"method"`
				Params struct {
					URL   string `json:"url"`
					JS    string `json:"js"`
					Blank bool   `json:"blank"`
				} `json:"params"`
			}
			if wsjson.Read(ctx, conn, &req) != nil {
				return
			}
			step, value := "?", any(map[string]any{"ok": false, "err": "unknown script"})
			for _, s := range []struct {
				mark  string
				value any
			}{
				{"yt-sign:snap", map[string]any{"ok": true, "bgResp": "bg-snapshot", "ua": "TV"}},
				{"yt-sign:minter", map[string]any{"ok": true}},
				{"yt-sign:mint", map[string]any{"ok": true, "tok": []byte{generation, 2, 3}}},
			} {
				if strings.Contains(req.Params.JS, "// "+s.mark+"\n") {
					step, value = s.mark, s.value
				}
			}
			if step == "yt-sign:minter" {
				generation++
			}
			for _, unsupported := range []string{"?.", "??", "catch {}", "__ytSolveN"} {
				if strings.Contains(req.Params.JS, unsupported) {
					value = map[string]any{"ok": false, "err": "unsupported in TV WebView: " + unsupported}
				}
			}
			// blank: the WebView does not fetch the page, which it would without
			// the proxy the core uses (#142).
			if req.Method != "webview.eval" || req.Params.URL != ytSignPage || !req.Params.Blank {
				step = fmt.Sprintf("bad %s %s blank=%t", req.Method, req.Params.URL, req.Params.Blank)
			}
			mu.Lock()
			steps = append(steps, step)
			if step == "yt-sign:snap" {
				snapshots = append(snapshots, req.Params.JS)
			}
			mu.Unlock()
			_ = wsjson.Write(ctx, conn, map[string]any{"id": req.ID, "result": map[string]any{"value": value}, "error": ""})
		}
	}()
	for !c.env.bridge.Connected() {
		if ctx.Err() != nil {
			t.Fatal("bridge never connected")
		}
		time.Sleep(10 * time.Millisecond)
	}
	a, err := c.mode(ModeYouTube)
	if err != nil {
		t.Fatal(err)
	}

	m := a.(*ytMode)
	svc := m.svc.(*fakeYT)
	ws := svc.ws
	ws.BgChallenge, ws.YTCfgRaw = nil, ""
	svc.home = yt.PageSigning{
		BgChallenge: &yt.BotGuardChallenge{Program: "home1", GlobalName: "bgvm", InterpreterJS: "/*vm*/"},
		YTCfgRaw:    `{"page":1}`,
	}
	solved, po, err := m.sign.prepare(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.Parse(solved)
	if q.Query().Get("n") != "GIRO7" || q.Query().Get("x") != "1" || !bytes.Equal(po, []byte{1, 2, 3}) {
		t.Fatalf("signed %q, poToken %v", solved, po)
	}
	mu.Lock()
	got := strings.Join(steps, ",")
	mu.Unlock()
	if got != "yt-sign:snap,yt-sign:minter,yt-sign:mint" {
		t.Fatalf("page ran %s", got)
	}

	// SABR calls OnMintPo when the server rejects the current credentials,
	// even if GenerateIT gave them another 12 hours of nominal validity.
	src := m.sabrSource(ws, &ws.Formats[0], &ws.Formats[1], solved, po)
	svc.home = yt.PageSigning{
		BgChallenge: &yt.BotGuardChallenge{Program: "home2", GlobalName: "bgvm", InterpreterJS: "/*vm*/"},
		YTCfgRaw:    `{"page":2}`,
	}
	fresh, err := src.OnMintPo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(fresh, po) || len(fresh) == 0 {
		t.Fatal("SABR refresh reused the rejected BotGuard minter")
	}
	reloaded, err := src.OnReload(ctx, "")
	if err != nil || !bytes.Equal(reloaded.PoToken, fresh) {
		t.Fatalf("SABR reload did not reuse the renewed minter: %v", err)
	}
	if svc.homeCalls != 2 {
		t.Fatalf("home fetches = %d, want one at startup and one on rejection", svc.homeCalls)
	}
	svc.home = yt.PageSigning{}
	if _, err := src.OnMintPo(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(snapshots) != 3 {
		t.Fatalf("got %d snapshots, want 3", len(snapshots))
	}
	for i, page := range []int{1, 2, 2} {
		if !strings.Contains(snapshots[i], fmt.Sprintf(`"program":"home%d"`, page)) || !strings.Contains(snapshots[i], fmt.Sprintf(`"ytCfg":"{\"page\":%d}"`, page)) {
			t.Fatalf("snapshot %d did not use home page %d and its ytcfg", i, page)
		}
	}
}
