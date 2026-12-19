package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"douyin/internal/companion"
	"douyin/internal/hub"
)

func startCore(t *testing.T, cfg Config) *Core {
	t.Helper()
	c, err := Start(t.TempDir(), t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Stop)
	return c
}

// call does an API request and decodes the answer into out (nil skips).
func call(t *testing.T, c *Core, method, path string, body any, out any) int {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.Info().APIBaseURL+path, rd)
	req.Header.Set("Authorization", "Bearer "+c.Info().Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

func dialWS(t *testing.T, c *Core, path string) *websocket.Conn {
	t.Helper()
	u := strings.Replace(c.Info().APIBaseURL, "http://", "ws://", 1) + path + "?token=" + c.Info().Token
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

func readEvent(t *testing.T, conn *websocket.Conn, typ string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		var ev struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		}
		if err := wsjson.Read(ctx, conn, &ev); err != nil {
			t.Fatalf("waiting for %s: %v", typ, err)
		}
		if ev.Type == typ {
			return ev.Payload
		}
	}
}

func TestAPIRequiresTheTokenAndAnswersTheEnvelope(t *testing.T) {
	c := startCore(t, Config{})
	resp, err := http.Get(c.Info().APIBaseURL + "/api/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Error Error `json:"error"`
	}
	json.NewDecoder(resp.Body).Decode(&env)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || env.Error.Code != "unauthorized" || env.Error.Action != ActionNone {
		t.Fatalf("no token: %d %+v", resp.StatusCode, env.Error)
	}
	if len(c.Info().Token) != 64 || !strings.HasPrefix(c.Info().MediaBaseURL, "http://127.0.0.1:") {
		t.Fatalf("info = %+v", c.Info())
	}
	var health map[string]any
	if call(t, c, "GET", "/api/v1/health", nil, &health) != 200 || health["ok"] != true {
		t.Fatalf("health = %v", health)
	}
	var ms struct{ Modes []ModeInfo }
	call(t, c, "GET", "/api/v1/modes", nil, &ms)
	if len(ms.Modes) != 12 || ms.Modes[0].ID != ModeTVBox || ms.Modes[0].AccentColor != "#0EA5E9" || ms.Modes[7].ID != ModeLive || ms.Modes[8].ID != ModeFanqie || ms.Modes[9].ID != ModeXimalaya || ms.Modes[10].ID != ModeDongpian || ms.Modes[11].ID != ModeWeread || ms.Modes[11].AccentColor != "#1B6FF2" {
		t.Fatalf("modes = %+v", ms.Modes)
	}
	if st := call(t, c, "GET", "/api/v1/modes/nope/feed", nil, &env); st != 404 || env.Error.Code != "not_found" {
		t.Fatalf("unknown mode: %d %+v", st, env.Error)
	}
}

// After a restart only the mode opened is built; a saved login of another
// mode still shows in the mode list and the accounts (#8).
func TestSavedLoginShowsBeforeModeIsOpened(t *testing.T) {
	c := startCore(t, Config{})
	path := filepath.Join(filepath.Dir(c.env.profileDir), "Douyin", "cookies.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`[{"name":"sessionid","value":"fixture"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	var ms struct{ Modes []ModeInfo }
	call(t, c, "GET", "/api/v1/modes", nil, &ms)
	for _, m := range ms.Modes {
		if m.SignedIn != (m.ID == ModeDouyin) {
			t.Fatalf("%s signedIn = %v", m.ID, m.SignedIn)
		}
	}
	var auth struct{ Modes map[Mode]AuthState }
	call(t, c, "GET", "/api/v1/auth/status", nil, &auth)
	if !auth.Modes[ModeDouyin].SignedIn || auth.Modes[ModeBili].SignedIn {
		t.Fatalf("auth = %+v", auth.Modes)
	}
	if c.modes[ModeBili].loaded() != nil {
		t.Fatal("listing logins built a mode never signed in")
	}
}

func TestSettingsPatchAndProxyValidation(t *testing.T) {
	c := startCore(t, Config{})
	var s Settings
	call(t, c, "PUT", "/api/v1/settings", map[string]any{"danmakuArea": 0.5, "tiktokRegion": "JP"}, &s)
	if s.DanmakuArea != 0.5 || s.TikTokRegion != "JP" || !s.AutoNext {
		t.Fatalf("patched = %+v", s)
	}
	var env struct{ Error Error }
	if st := call(t, c, "PUT", "/api/v1/settings", map[string]any{"proxyUrl": "ftp://x"}, &env); st != 400 {
		t.Fatalf("bad proxy accepted: %d", st)
	}
	call(t, c, "GET", "/api/v1/settings", nil, &s)
	if s.ProxyURL != "" || s.DanmakuArea != 0.5 {
		t.Fatalf("after a rejected patch: %+v", s)
	}
}

// Danmaku can be held to a few rows on a big TV screen (#748).
func TestSettingsDanmakuLines(t *testing.T) {
	c := startCore(t, Config{})
	var s Settings
	call(t, c, "GET", "/api/v1/settings", nil, &s)
	if s.DanmakuLines != 0 {
		t.Fatalf("default danmakuLines = %d, want 0 (fill the area)", s.DanmakuLines)
	}
	call(t, c, "PUT", "/api/v1/settings", map[string]any{"danmakuLines": 2}, &s)
	for _, bad := range []int{-1, 99} {
		if st := call(t, c, "PUT", "/api/v1/settings", map[string]any{"danmakuLines": bad}, nil); st != 400 {
			t.Fatalf("danmakuLines %d: HTTP %d, want 400", bad, st)
		}
	}
	call(t, c, "GET", "/api/v1/settings", nil, &s)
	if s.DanmakuLines != 2 {
		t.Fatalf("danmakuLines = %d, want 2", s.DanmakuLines)
	}
}

func TestPickLANIP(t *testing.T) {
	type lanIface = companion.LANInterface
	const up = net.FlagUp | net.FlagBroadcast
	iface := func(name string, flags net.Flags, ips ...string) lanIface {
		i := lanIface{Interface: net.Interface{Name: name, Flags: flags}}
		for _, ip := range ips {
			i.IPv4 = append(i.IPv4, &net.IPNet{IP: net.ParseIP(ip)})
		}
		return i
	}
	for _, tc := range []struct {
		name   string
		route  string
		ifaces []lanIface
		want   string
	}{
		{"benchmark tunnel route", "198.18.0.1", []lanIface{
			iface("tun0", net.FlagUp|net.FlagPointToPoint, "198.18.0.1"),
			iface("wlan0", up, "192.168.1.50"),
		}, "192.168.1.50"},
		{"private tunnel route", "172.19.0.1", []lanIface{
			iface("utun4", net.FlagUp|net.FlagPointToPoint, "172.19.0.1"),
			iface("en0", up, "192.168.3.10"),
		}, "192.168.3.10"},
		{"private route on second LAN", "10.0.0.5", []lanIface{
			iface("en0", up, "192.168.1.10"),
			iface("en1", up, "10.0.0.5"),
		}, "10.0.0.5"},
		{"unassigned route", "10.0.0.99", []lanIface{
			iface("enp2s0", up, "10.0.0.5"),
			iface("wlp3s0", up, "192.168.1.10"),
		}, "192.168.1.10"},
		{"private before CGNAT route", "100.64.0.5", []lanIface{
			iface("eth0", up, "100.64.0.5", "172.16.2.3"),
		}, "172.16.2.3"},
		{"CGNAT before public route", "203.0.113.5", []lanIface{
			iface("eth0", up, "203.0.113.5", "100.127.255.254"),
		}, "100.127.255.254"},
		{"other unicast without a route", "", []lanIface{
			iface("Local Area Connection", up, "203.0.113.5"),
		}, "203.0.113.5"},
		{"only link-local and benchmark addresses", "198.18.0.1", []lanIface{
			iface("eth0", up, "169.254.3.4", "198.18.0.1", "198.19.255.254"),
		}, "127.0.0.1"},
		{"no unicast IPv4", "", []lanIface{
			iface("eth0", up, "0.0.0.0", "127.0.0.2", "224.0.0.1", "255.255.255.255", "fd00::1"),
		}, "127.0.0.1"},
		{"real bridge is the only LAN", "192.168.2.20", []lanIface{
			iface("bridge0", up, "192.168.2.20"),
			iface("utun3", net.FlagUp|net.FlagPointToPoint, "172.19.0.1"),
		}, "192.168.2.20"},
		{"real LAN before routed bridge", "10.1.0.2", []lanIface{
			iface("bridge100", up, "10.1.0.2"),
			iface("en0", up, "192.168.1.8"),
		}, "192.168.1.8"},
		{"no eligible interface", "", []lanIface{
			iface("eth0", net.FlagBroadcast, "10.0.0.1"),
			iface("vpn0", net.FlagUp|net.FlagPointToPoint, "10.0.0.2"),
			iface("pseudo0", net.FlagUp|net.FlagLoopback, "10.0.0.3"),
			iface("TAP-Windows", up, "10.0.0.4"),
		}, "127.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pickLANIP(net.ParseIP(tc.route), tc.ifaces); got != tc.want {
				t.Errorf("pickLANIP(%q) = %s, want %s", tc.route, got, tc.want)
			}
		})
	}
}

func TestPhoneRemotePushesEventsToTheTV(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true, DeviceName: "客厅电视"})
	remote := c.Info().RemoteWebURL
	if !strings.Contains(remote, "/remote?k=") {
		t.Fatalf("remoteWebUrl = %q", remote)
	}
	var health struct{ RemoteWebURL string }
	if call(t, c, "GET", "/api/v1/health", nil, &health); health.RemoteWebURL != remote {
		t.Fatalf("health remoteWebUrl = %q, want %q", health.RemoteWebURL, remote)
	}
	// A touch device opens the same page through loopback, even with Wi-Fi off.
	local, err := url.Parse(remote)
	if err != nil {
		t.Fatal(err)
	}
	local.Host = net.JoinHostPort("127.0.0.1", local.Port())
	localResp, err := http.Get(local.String())
	if err != nil {
		t.Fatal(err)
	}
	localResp.Body.Close()
	if localResp.StatusCode != http.StatusOK {
		t.Fatalf("loopback remote: %d", localResp.StatusCode)
	}
	events := dialWS(t, c, "/api/v1/events")
	// The QR code's URL serves the page, and the TV hears a phone opened it; a guess does not.
	resp, err := http.Get(remote)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(page, []byte("MyDouyin 手机助手")) || len(page) > 30<<10 {
		t.Fatalf("page: %d, %d bytes", resp.StatusCode, len(page))
	}
	if p := readEvent(t, events, EvToast); p["message"] != "手机已连接扫码助手" {
		t.Fatalf("toast on scan = %v", p)
	}
	base, key, _ := strings.Cut(remote, "/remote?k=")
	if resp, _ := http.Get(base + "/remote?k=wrong"); resp.StatusCode != 403 {
		t.Fatalf("wrong key = %d", resp.StatusCode)
	}
	send := func(path, key string, body any) *http.Response {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", base+"/remote/api/"+path, bytes.NewReader(b))
		req.Header.Set("X-Remote-Key", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	push := func(path string, body any) int {
		resp := send(path, key, body)
		resp.Body.Close()
		return resp.StatusCode
	}
	// The page's connection line: the TV's name, or 403 for an old QR code.
	ping := send("ping", key, struct{}{})
	var pong struct{ Name string }
	json.NewDecoder(ping.Body).Decode(&pong)
	ping.Body.Close()
	if ping.StatusCode != 200 || pong.Name != "客厅电视" {
		t.Fatalf("ping = %d %+v", ping.StatusCode, pong)
	}
	if stale := send("ping", "old", struct{}{}); stale.StatusCode != 403 {
		t.Fatalf("ping with an old key = %d", stale.StatusCode)
	}
	push("search", map[string]string{"query": "三体", "mode": "bili"})
	if p := readEvent(t, events, EvRemoteSearch); p["query"] != "三体" || p["mode"] != "bili" {
		t.Fatalf("search event = %v", p)
	}
	push("open", map[string]string{"text": "【标题】 https://www.bilibili.com/video/BV1xx411c7mD?share=1"})
	if p := readEvent(t, events, EvRemoteOpen); p["source"] != "bili" || p["id"] != "BV1xx411c7mD" {
		t.Fatalf("open event = %v", p)
	}
	push("key", map[string]string{"key": "ok"})
	if p := readEvent(t, events, EvRemoteKey); p["key"] != "ok" {
		t.Fatalf("key event = %v", p)
	}
	if st := push("key", map[string]string{"key": "power"}); st != 400 {
		t.Fatalf("unknown key = %d", st)
	}
	push("proxy", map[string]string{"proxyUrl": "socks5://192.168.1.2:1080"})
	if p := readEvent(t, events, EvRemoteProxy); p["proxyUrl"] != "socks5://192.168.1.2:1080" {
		t.Fatalf("proxy event = %v", p)
	}
}

func TestParseOpen(t *testing.T) {
	for in, want := range map[string]openTarget{
		"https://youtu.be/dQw4w9WgXcQ?si=x":                   {Source: ModeYouTube, ID: "dQw4w9WgXcQ"},
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=10":    {Source: ModeYouTube, ID: "dQw4w9WgXcQ"},
		"https://youtube.com/shorts/dQw4w9WgXcQ":              {Source: ModeYouTube, ID: "dQw4w9WgXcQ"},
		"av170001":                                            {Source: ModeBili, ID: "av170001"},
		"7.48 复制打开抖音 https://v.douyin.com/iRNBho6u/ 看看":       {Source: ModeDouyin, URL: "https://v.douyin.com/iRNBho6u/"},
		"https://www.douyin.com/video/7300000000000000001":    {Source: ModeDouyin, ID: "7300000000000000001", URL: "https://www.douyin.com/video/7300000000000000001"},
		"https://www.tiktok.com/@a/video/7300000000000000002": {Source: ModeTikTok, ID: "7300000000000000002", URL: "https://www.tiktok.com/@a/video/7300000000000000002"},
		"http://192.168.1.5/movie.m3u8":                       {Source: ModeTVBox, URL: "http://192.168.1.5/movie.m3u8"},
	} {
		if got, ok := parseOpen(in); !ok || got != want {
			t.Errorf("parseOpen(%q) = %+v %v, want %+v", in, got, ok, want)
		}
	}
	if _, ok := parseOpen("流浪地球"); ok {
		t.Error("a plain search word parsed as a link")
	}
}

func TestNativeBridgeRoundTrip(t *testing.T) {
	c := startCore(t, Config{})
	conn := dialWS(t, c, "/api/v1/native/bridge")
	go func() { // the Android app's side
		ctx := context.Background()
		for {
			var req bridgeRequest
			if err := wsjson.Read(ctx, conn, &req); err != nil {
				return
			}
			p := req.Params.(map[string]any)
			_ = wsjson.Write(ctx, conn, map[string]any{"id": req.ID, "result": map[string]any{
				"value": `{"echo":` + jsonString(p["url"].(string)) + `}`, "cookies": "sessionid=abc; ttwid=1",
			}})
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !c.env.bridge.Connected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	w := c.env.Web("douyin")
	v, err := w.Eval(context.Background(), "return 1")
	if err != nil || string(v) != `{"echo":"https://www.douyin.com/?recommend=1"}` {
		t.Fatalf("eval = %s, %v", v, err)
	}
	cs, err := w.Cookies()
	if err != nil || len(cs) != 2 || cs[0].Name != "sessionid" || cs[0].Domain != ".douyin.com" {
		t.Fatalf("cookies = %+v, %v", cs, err)
	}
}

func TestDouyinTVQRLoginPersistsOnlyConfirmedSession(t *testing.T) {
	c := startCore(t, Config{})
	profile := c.env.profileDir
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "cookies.json"), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	conn := dialWS(t, c, "/api/v1/native/bridge")
	go func() {
		ctx := context.Background()
		for _, r := range []struct {
			value, cookies string
			mainSite       bool
		}{
			{`{"src":"data:image/png;base64,AAAA"}`, "", false},
			{`{"scanned":true}`, "sessionid=test-session", false},
			{`"invalid"`, "sessionid=test-session", true},
			{`{"signedIn":true}`, "sessionid=test-session", false},
			{`"valid"`, "sessionid=verified-test-session", true},
		} {
			var req bridgeRequest
			if err := wsjson.Read(ctx, conn, &req); err != nil {
				return
			}
			params := req.Params.(map[string]any)
			want := "https://creator.douyin.com/?tv_login="
			if r.mainSite {
				want = "https://www.douyin.com/user/self"
			}
			if req.Method != "webview.eval" || !strings.HasPrefix(params["url"].(string), want) || params["blank"] != false {
				t.Errorf("unexpected login bridge request: %s %v", req.Method, params["url"])
			}
			if err := wsjson.Write(ctx, conn, map[string]any{"id": req.ID, "result": map[string]any{"value": r.value, "cookies": r.cookies}}); err != nil {
				return
			}
		}
	}()
	const authPath = "/api/v1/auth/douyin/qr/"
	var start QRStart
	if status := call(t, c, http.MethodPost, authPath+"start", nil, &start); status != 200 || start.SessionID == "" {
		t.Fatalf("QR start: status %d, %+v", status, start)
	}
	poll := func(want string) QRPoll {
		t.Helper()
		var out QRPoll
		if status := call(t, c, http.MethodGet, authPath+"poll?sessionId="+start.SessionID, nil, &out); status != 200 || out.Status != want {
			t.Fatalf("QR poll: status %d, %+v, want %s", status, out, want)
		}
		return out
	}
	if qr := poll(QRWaiting); !strings.HasPrefix(qr.QRURL, "data:image/") {
		t.Fatalf("missing QR image: %+v", qr)
	}
	poll(QRScanned)
	if raw, _ := os.ReadFile(filepath.Join(profile, "cookies.json")); string(raw) != "[]" {
		t.Fatal("unconfirmed cookies were saved")
	}
	poll(QRConfirmed)
	poll(QRExpired)
	var auth struct{ Modes map[Mode]AuthState }
	if status := call(t, c, http.MethodGet, "/api/v1/auth/status", nil, &auth); status != 200 || !auth.Modes[ModeDouyin].SignedIn {
		t.Fatalf("saved login: HTTP %d, %+v", status, auth.Modes[ModeDouyin])
	}
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestWebWithoutCompanionOrBridgeAsksForTheCompanion(t *testing.T) {
	c := startCore(t, Config{})
	_, err := c.env.Web("tiktok").Eval(context.Background(), "return 1")
	if e := asError(err); e.Action != ActionCompanion {
		t.Fatalf("err = %+v", e)
	}
}

func TestProgressGoesToHistoryAndDeleteHidesIt(t *testing.T) {
	c := startCore(t, Config{})
	card := MediaCard{Source: ModeBili, ID: "BV1xx411c7mD", Title: "标题", Cover: c.env.ImageURL(ModeBili, "https://i0.hdslb.com/a.jpg")}
	call(t, c, "POST", "/api/v1/play/progress", ProgressReport{Card: card, PositionSec: 145, DurationSec: 620}, nil)
	var h struct{ Items []MediaCard }
	call(t, c, "GET", "/api/v1/hub/history?limit=10", nil, &h)
	if len(h.Items) != 1 || h.Items[0].ProgressSec != 145 || h.Items[0].WatchedAt == nil ||
		!strings.Contains(h.Items[0].Cover, "/api/v1/image?") || !strings.Contains(h.Items[0].Cover, "hdslb.com") {
		t.Fatalf("history = %+v", h.Items)
	}
	if got := c.env.hub.Recent(0)[0].Cover; got != "https://i0.hdslb.com/a.jpg" {
		t.Fatalf("hub keeps %q, want the site's cover", got)
	}
	call(t, c, "DELETE", "/api/v1/hub/history?source=bili&id=BV1xx411c7mD", nil, nil)
	call(t, c, "GET", "/api/v1/hub/history", nil, &h)
	if len(h.Items) != 0 {
		t.Fatalf("after delete: %+v", h.Items)
	}
}

func TestHistoryFiltersUnknownHubSources(t *testing.T) {
	c := startCore(t, Config{})
	now := time.Now()
	c.env.hub.RecordBatch([]hub.Item{
		{Source: hub.Source("manga"), ID: "9001", Title: "漫画", WatchedAt: now},
		{Source: hub.Fanqie, ID: "src:mysrc:7001", Title: "自定义书源", WatchedAt: now},
		{Source: hub.Douyin, ID: "7300000000000000001", Title: "抖音视频", WatchedAt: now.Add(-time.Minute)},
	})
	for _, path := range []string{"/api/v1/hub/history", "/api/v1/hub/history?limit=1"} {
		var h struct{ Items []MediaCard }
		if st := call(t, c, "GET", path, nil, &h); st != http.StatusOK {
			t.Fatalf("%s: status %d", path, st)
		}
		if len(h.Items) != 1 || h.Items[0].Source != ModeDouyin || h.Items[0].ID != "7300000000000000001" {
			t.Fatalf("%s: items = %+v, want only douyin item", path, h.Items)
		}
	}
}

func BenchmarkMergedHistory(b *testing.B) {
	c, err := Start(b.TempDir(), b.TempDir(), Config{})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(c.Stop)
	const total = 1000
	base := time.Now()
	items := make([]hub.Item, total)
	for i := range items {
		src := hubSource(modes[i%len(modes)])
		if i%4 == 0 {
			src = hub.Source("fanqie")
		}
		items[i] = hub.Item{
			Source:    src,
			ID:        fmt.Sprintf("item-%d", i),
			Title:     fmt.Sprintf("title-%d", i),
			WatchedAt: base.Add(-time.Duration(i) * time.Second),
		}
	}
	c.env.hub.RecordBatch(items)
	if err := c.env.hub.Flush(); err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	b.ResetTimer()
	for b.Loop() {
		got := c.mergedHistory(ctx)
		if len(got) == 0 {
			b.Fatal("empty mergedHistory")
		}
	}
}

// TestCompanionPairSyncAndHandoff pairs the core with a real desktop
// companion server: the pairing brings the desktop's sessions, settings and
// history over, and the TV plays the episode named by the desktop's handoff.
func TestCompanionPairSyncAndHandoff(t *testing.T) {
	desk, _ := hub.OpenLog("")
	desk.Record(hub.Item{Source: hub.Bili, ID: "BV9", Title: "桌面看的", Progress: 90 * time.Second, WatchedAt: time.Now().Add(-time.Minute)})
	srv := companion.NewServer(companion.ServerConfig{StateDir: t.TempDir(), Name: "书房电脑"}, companion.Handlers{
		History: desk,
		Export: func(context.Context, []string) (companion.Export, error) {
			return companion.Export{Files: []companion.File{
				{Path: "Douyin/bilibili-session.json", Data: []byte(`{"SESSDATA":"x"}`)},
				{Path: "Douyin/settings.json", Data: []byte(`{"proxyUrl":"http://10.0.0.2:7890","tiktokRegion":"JP"}`)},
				{Path: "../escape.json", Data: []byte(`{}`)},
			}}, nil
		},
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	c := startCore(t, Config{DeviceID: "tv-test", DeviceName: "客厅电视"})
	events := dialWS(t, c, "/api/v1/events")
	code, _ := srv.NewCode()
	var paired map[string]any
	if st := call(t, c, "POST", "/api/v1/companion/pair", map[string]any{"host": "127.0.0.1", "port": srv.Port(), "code": code}, &paired); st != 200 || paired["peerName"] != "书房电脑" {
		t.Fatalf("pair: %d %v", st, paired)
	}
	if p := readEvent(t, events, EvToast); !strings.Contains(p["message"].(string), "已从电脑同步 2 项") {
		t.Fatalf("sync toast = %v", p)
	}
	sess, err := os.ReadFile(filepath.Join(c.env.profileDir, "bilibili-session.json"))
	if err != nil || string(sess) != `{"SESSDATA":"x"}` {
		t.Fatalf("session = %s, %v", sess, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(c.env.profileDir)), "escape.json")); err == nil {
		t.Fatal("a path outside the config dir was written")
	}
	if s := c.env.settings.Get(); s.ProxyURL != "http://10.0.0.2:7890" || s.TikTokRegion != "JP" {
		t.Fatalf("settings = %+v", s)
	}
	found := false
	for _, it := range c.env.hub.Recent(0) {
		found = found || it.ID == "BV9"
	}
	if !found {
		t.Fatal("the desktop's history did not come over")
	}
	deadline := time.Now().Add(10 * time.Second)
	for srv.Online() == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	for _, tc := range []struct {
		name                 string
		count, number, index int
	}{
		{"movie", 1, 1, 0},
		{"series first", 3, 1, 0},
		{"series last", 3, 3, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := fakeTVBox(t, tc.count)
			api := apiClient{t: t, base: c.Info().APIBaseURL, tok: c.Info().Token}
			api.do("POST", "/api/v1/tvbox/sources", TVSourceInput{Kind: "sub", URL: source.URL + "/config.json"}, nil)

			it := hub.Item{Source: hub.TVBox, ID: "cms::42", Episode: tc.number, Progress: 42 * time.Second}
			if srv.Handoff(companion.Handoff{Item: it, Episode: tc.index, PositionSec: 42}) != 1 {
				t.Fatal("the TV's event stream is not up")
			}
			p := readEvent(t, events, EvHandoff)
			card := p["card"].(map[string]any)
			if card["id"] != it.ID || card["source"] != string(it.Source) || card["episode"] != float64(tc.number) ||
				p["episode"] != float64(tc.index) || p["positionSec"] != float64(42) {
				t.Fatalf("handoff = %v", p)
			}
			req := PlayRequest{Source: Mode(card["source"].(string)), ID: card["id"].(string), EpisodeIndex: int(p["episode"].(float64))}
			var session PlaySession
			api.do("POST", "/api/v1/play", req, &session)
			if len(session.Episodes) != tc.count || session.CurrentEpisodeIndex != tc.index || !strings.HasPrefix(session.Subtitle, fmt.Sprintf("第%d集", tc.number)) {
				t.Fatalf("played %q at index %d of %d episodes", session.Subtitle, session.CurrentEpisodeIndex, len(session.Episodes))
			}
		})
	}
	var st map[string]any
	call(t, c, "GET", "/api/v1/companion/status", nil, &st)
	if st["paired"] != true || st["online"] != true {
		t.Fatalf("status = %v", st)
	}
}

// A live play releases every older live session; a KeepLive play keeps a
// live grid of up to maxMultiLiveSessions and releases the oldest beyond it.
func TestLivePlayKeepsAGridOnlyWithKeepLive(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keepLive bool
		rooms    int
		released []string
	}{
		{"default", false, 3, []string{"room-1", "room-2"}},
		{"keepLive grid of 4", true, 4, nil},
		{"keepLive 5th", true, 5, []string{"room-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := startCore(t, Config{})
			var mu sync.Mutex
			var released []string
			c.modes[ModeLive] = &lazyMode{a: &stubLiveAdapter{
				playFn: func(ctx context.Context, scope *PlayScope, req PlayRequest) (PlaySession, error) {
					scope.OnRelease(func() {
						mu.Lock()
						released = append(released, req.ID)
						mu.Unlock()
					})
					return PlaySession{ID: req.ID, IsLive: true, StreamURL: "http://127.0.0.1/" + req.ID}, nil
				},
			}}
			for i := 1; i <= tc.rooms; i++ {
				req := PlayRequest{Source: ModeLive, ID: fmt.Sprintf("room-%d", i), KeepLive: tc.keepLive}
				if code := call(t, c, "POST", "/api/v1/play", req, nil); code != http.StatusOK {
					t.Fatalf("play %s: HTTP %d", req.ID, code)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(released, tc.released) {
				t.Fatalf("released %v, want %v", released, tc.released)
			}
		})
	}
}

// On iOS Start takes the process's HOME as it is, so dataDir must be the
// os.UserConfigDir() the packages write under: Application Support. darwin
// resolves os.UserConfigDir() as ios does.
func TestIOSDataDirMustBeApplicationSupport(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
		t.Skip("os.UserConfigDir() follows HOME only on darwin and ios")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	support := filepath.Join(home, "Library", "Application Support")
	other := filepath.Join(home, "Documents")
	for _, d := range []string{support, other} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkIOSDataDir(support); err != nil {
		t.Fatalf("Application Support rejected: %v", err)
	}
	if err := checkIOSDataDir(other); err == nil {
		t.Fatal("dataDir outside Application Support accepted")
	}
}
