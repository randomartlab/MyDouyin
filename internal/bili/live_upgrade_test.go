package bili

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/coder/websocket"
)

func TestWindowsLiveQualityBeforeFormat(t *testing.T) {
	var payload biliPlayInfoPayload
	if err := json.Unmarshal([]byte(`{"live_status":1,"playurl_info":{"playurl":{"stream":[
		{"protocol_name":"http_hls","format":[{"format_name":"ts","codec":[{"codec_name":"avc","current_qn":400,"accept_qn":[400,250],"base_url":"/low.m3u8","url_info":[{"host":"https://a"}]},{"codec_name":"hevc","current_qn":20000,"accept_qn":[20000],"base_url":"/unsupported.m3u8","url_info":[{"host":"https://a"}]}]}]},
		{"protocol_name":"http_stream","format":[{"format_name":"flv","codec":[{"codec_name":"avc","current_qn":10000,"accept_qn":[10000,400],"base_url":"/high.flv","url_info":[{"host":"https://c"}]}]}]}
	]}}}`), &payload); err != nil {
		t.Fatal(err)
	}
	p, err := parseBiliLivePlay(1, "windows", payload, 0, false)
	if err != nil || p.curQN != 10000 || strings.Join(p.urls, " ") != "https://c/high.flv" || fmt.Sprint(p.acceptQN) != "[10000 400 250]" {
		t.Fatalf("auto selected qn=%d, lines=%v, menu=%v, err=%v", p.curQN, p.urls, p.acceptQN, err)
	}
	for _, requested := range []int{250, 400} {
		p, err = parseBiliLivePlay(1, "windows", payload, requested, false)
		if err != nil || p.curQN != 400 || strings.Join(p.urls, " ") != "https://a/low.m3u8" {
			t.Fatalf("manual %d selected %v, %v", requested, p.urls, err)
		}
	}
}

func TestAndroidLivePrefersFMP4AtEqualQuality(t *testing.T) {
	var payload biliPlayInfoPayload
	if err := json.Unmarshal([]byte(`{"live_status":1,"playurl_info":{"playurl":{"stream":[
		{"protocol_name":"http_hls","format":[
			{"format_name":"ts","codec":[{"codec_name":"avc","current_qn":400,"base_url":"/ts.m3u8","url_info":[{"host":"https://a"}]}]},
			{"format_name":"fmp4","codec":[{"codec_name":"avc","current_qn":400,"base_url":"/fmp4.m3u8","url_info":[{"host":"https://b"}]}]}]},
		{"protocol_name":"http_stream","format":[{"format_name":"flv","codec":[{"codec_name":"avc","current_qn":400,"base_url":"/live.flv","url_info":[{"host":"https://c"}]}]}]}
	]}}}`), &payload); err != nil {
		t.Fatal(err)
	}
	p, err := parseBiliLivePlay(1, "android", payload, 0, false)
	if err != nil || strings.Join(p.urls, " ") != "https://b/fmp4.m3u8 https://a/ts.m3u8 https://c/live.flv" {
		t.Fatalf("Android live alternatives = %v, %v", p.urls, err)
	}
}

func TestWindowsLiveKeepsAlternativeFormats(t *testing.T) {
	var payload biliPlayInfoPayload
	if err := json.Unmarshal([]byte(`{"live_status":1,"playurl_info":{"playurl":{"stream":[
		{"protocol_name":"http_hls","format":[{"format_name":"ts","codec":[{"codec_name":"avc","current_qn":400,"base_url":"/a.m3u8","url_info":[{"host":"https://a"},{"host":"https://b"}]}]}]},
		{"protocol_name":"http_stream","format":[{"format_name":"flv","codec":[{"codec_name":"avc","current_qn":400,"base_url":"/a.flv","url_info":[{"host":"https://c"}]}]}]}
	]}}}`), &payload); err != nil {
		t.Fatal(err)
	}
	p, err := parseBiliLivePlay(1, "windows", payload, 0, false)
	if err != nil || strings.Join(p.urls, " ") != "https://c/a.flv https://a/a.m3u8 https://b/a.m3u8" {
		t.Fatalf("Windows live alternatives = %v, %v", p.urls, err)
	}
}

func TestLivePlayURLSilentDowngradeRetryAndCDNScoring(t *testing.T) {
	var (
		mu          sync.Mutex
		requestedQN []string
		gotCookies  []string
		gotWRID     []string
		spiCalls    atomic.Int32
	)

	playJSON := func(curQN int) string {
		return fmt.Sprintf(`{"code":0,"data":{"room_id":22174141,"live_status":1,"playurl_info":{"playurl":{`+
			`"g_qn_desc":[{"qn":20000,"desc":"4K"},{"qn":10000,"desc":"原画"},{"qn":400,"desc":"蓝光"},{"qn":250,"desc":"超清"},{"qn":150,"desc":"高清"}],`+
			`"stream":[{"protocol_name":"http_hls","format":[{"format_name":"ts","codec":[{`+
			`"codec_name":"avc","current_qn":%d,"accept_qn":[20000,10000,400,250,150],"base_url":"/live-bvc/stream.m3u8",`+
			`"url_info":[`+
			`{"host":"https://xy112x34.mcdn.bilivideo.cn:4483","extra":"?line=mcdn"},`+
			`{"host":"https://d1--ov-gotcha05.bilivideo.com","extra":"?line=ov"},`+
			`{"host":"https://pcdn-edge.bilivideo.com","extra":"?line=pcdn"},`+
			`{"host":"https://cn-hbwh-fx-01-02.bilivideo.com","extra":"?line=cn"},`+
			`{"host":"https://d1--cn-gotcha101.bilivideo.com","extra":"?line=g101"},`+
			`{"host":"https://d1--cn-gotcha208.bilivideo.com","extra":"?line=g208"}`+
			`]}]}]}]}}}}`, curQN)
	}

	var loggedInMode atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			spiCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"BUVID3_WARM","b_4":"BUVID4_WARM"}}`))
		case "/x/web-interface/nav":
			_, _ = w.Write([]byte(`{"code":-101,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/xlive/web-room/v2/index/getRoomPlayInfo":
			q := r.URL.Query()
			qn := q.Get("qn")
			mu.Lock()
			requestedQN = append(requestedQN, qn)
			gotCookies = append(gotCookies, r.Header.Get("Cookie"))
			gotWRID = append(gotWRID, q.Get("w_rid"))
			mu.Unlock()

			if q.Get("dolby") != "5" || q.Get("panorama") != "1" || q.Get("ptype") != "8" || q.Get("protocol") != "0,1" || q.Get("format") != "0,1,2" || q.Get("codec") != "0,1" {
				t.Errorf("unexpected getRoomPlayInfo params: %v", q)
			}

			if q.Get("room_id") == "685" && qn == "30000" {
				_, _ = w.Write([]byte(`{"code":0,"data":{"live_status":1,"playurl_info":{"playurl":{"stream":[]}}}}`))
				return
			}
			// Simulate Bilibili's silent fallback bug on unsupported high tiers:
			// qn=30000 and qn=20000 silently drop to 150; logged-out qn=400 drops to 150 while qn=250 grants 250;
			// logged-in qn=10000 grants 10000.
			switch qn {
			case "30000", "20000":
				_, _ = w.Write([]byte(playJSON(150)))
			case "10000":
				if loggedInMode.Load() {
					_, _ = w.Write([]byte(playJSON(10000)))
				} else {
					_, _ = w.Write([]byte(playJSON(150)))
				}
			case "400":
				if loggedInMode.Load() {
					_, _ = w.Write([]byte(playJSON(400)))
				} else {
					_, _ = w.Write([]byte(playJSON(150)))
				}
			case "250":
				_, _ = w.Write([]byte(playJSON(250)))
			default:
				_, _ = w.Write([]byte(playJSON(150)))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL, LiveBaseURL: srv.URL})

	// 1. Logged-out guest: auto-highest requests 30000, gets 150, caps retry candidates at <=400 ([400, 250]), upgrades to 250.
	pb, err := c.LivePlayURL(ctx, 22174141, 0)
	if err != nil {
		t.Fatalf("guest LivePlayURL: %v", err)
	}
	if spiCalls.Load() == 0 {
		t.Fatal("expected /x/frontend/finger/spi buvid warming before LivePlayURL")
	}
	if pb.Quality != 250 || pb.QualityLabel != "超清" {
		t.Fatalf("expected guest silent-downgrade guard to upgrade to 250 (超清), got %d (%s)", pb.Quality, pb.QualityLabel)
	}
	mu.Lock()
	guestQNs := append([]string(nil), requestedQN...)
	guestCookies := append([]string(nil), gotCookies...)
	guestWRIDs := append([]string(nil), gotWRID...)
	requestedQN, gotCookies, gotWRID = nil, nil, nil
	mu.Unlock()

	wantGuestQNs := []string{"30000", "400", "250"}
	if strings.Join(guestQNs, ",") != strings.Join(wantGuestQNs, ",") {
		t.Fatalf("guest retry QN sequence = %v, want %v", guestQNs, wantGuestQNs)
	}
	for i, ck := range guestCookies {
		if !strings.Contains(ck, "buvid3=BUVID3_WARM") || guestWRIDs[i] == "" {
			t.Fatalf("request %d missing buvid3 or WBI w_rid: cookie=%q w_rid=%q", i, ck, guestWRIDs[i])
		}
	}

	// Verify commercial CDN host scoring: gotcha208 -> cn-hbwh -> ov-gotcha / gotcha101 -> mcdn / pcdn.
	if len(pb.URLs) != 6 {
		t.Fatalf("expected 6 CDN URLs, got %v", pb.URLs)
	}
	if !strings.Contains(pb.URLs[0], "gotcha208") {
		t.Fatalf("expected commercial gotcha208 first, got %s", pb.URLs[0])
	}
	if !strings.Contains(pb.URLs[1], "cn-hbwh-fx") {
		t.Fatalf("expected standard cn-* second, got %s", pb.URLs[1])
	}
	if !strings.Contains(pb.URLs[2], "ov-gotcha") && !strings.Contains(pb.URLs[2], "gotcha101") {
		t.Fatalf("expected ov-gotcha/gotcha101 third, got %s", pb.URLs[2])
	}
	if !strings.Contains(pb.URLs[3], "ov-gotcha") && !strings.Contains(pb.URLs[3], "gotcha101") {
		t.Fatalf("expected ov-gotcha/gotcha101 fourth, got %s", pb.URLs[3])
	}
	if !strings.Contains(pb.URLs[4], "mcdn") && !strings.Contains(pb.URLs[4], "pcdn") {
		t.Fatalf("expected mcdn/pcdn near last, got %s", pb.URLs[4])
	}
	if !strings.Contains(pb.URLs[5], "mcdn") && !strings.Contains(pb.URLs[5], "pcdn") {
		t.Fatalf("expected mcdn/pcdn last, got %s", pb.URLs[5])
	}

	// 2. Logged-in user (SESSDATA present): retries top 2 unlocked QNs ([20000, 10000]) and upgrades to 10000.
	loggedInMode.Store(true)
	c.SetSession(Session{SESSDATA: "SESS_LIVE", BiliJCT: "CSRF_1"})
	pbAuth, err := c.LivePlayURL(ctx, 22174141, 0)
	if err != nil {
		t.Fatalf("authed LivePlayURL: %v", err)
	}
	if pbAuth.Quality != 10000 || pbAuth.QualityLabel != "原画" {
		t.Fatalf("expected authed silent-downgrade guard to upgrade to 10000 (原画), got %d (%s)", pbAuth.Quality, pbAuth.QualityLabel)
	}
	mu.Lock()
	authQNs := append([]string(nil), requestedQN...)
	mu.Unlock()
	wantAuthQNs := []string{"30000", "20000", "10000"}
	if strings.Join(authQNs, ",") != strings.Join(wantAuthQNs, ",") {
		t.Fatalf("authed retry QN sequence = %v, want %v", authQNs, wantAuthQNs)
	}

	mu.Lock()
	requestedQN = nil
	mu.Unlock()
	if _, err := c.LivePlayURL(ctx, 685, 30000); err == nil {
		t.Fatal("empty manual tier must not silently change quality")
	}
	recovered, err := c.LivePlayURL(ctx, 685, 0)
	if err != nil || recovered.Quality != 10000 || len(recovered.URLs) == 0 {
		t.Fatalf("empty auto tier: quality=%d, err=%v", recovered.Quality, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(requestedQN, ","); got != "30000,30000,10000" {
		t.Fatalf("manual then automatic QNs = %s", got)
	}
}

func TestLiveRoomStatusesBatchChunkingAndShortIDMapping(t *testing.T) {
	var (
		mu          sync.Mutex
		chunkSizes  []int
		reqBizParam []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/xlive/web-room/v1/index/getRoomBaseInfo":
			q, _ := url.ParseQuery(r.URL.RawQuery)
			ids := q["room_ids"]
			mu.Lock()
			chunkSizes = append(chunkSizes, len(ids))
			reqBizParam = append(reqBizParam, q.Get("req_biz"))
			mu.Unlock()

			byID := map[string]any{}
			for _, rawID := range ids {
				n, _ := strconv.ParseInt(rawID, 10, 64)
				realID := n
				shortID := int64(0)
				if n == 6 {
					realID = 5440
					shortID = 6
				}
				ls := int(n % 3) // 1=live, 2=replay, 0=offline
				byID[strconv.FormatInt(realID, 10)] = map[string]any{
					"room_id":          realID,
					"short_id":         shortID,
					"uid":              realID + 1000,
					"live_status":      ls,
					"title":            fmt.Sprintf("Room-%d", realID),
					"uname":            fmt.Sprintf("Anchor-%d", realID),
					"cover":            "//i0.hdslb.com/bfs/live/cover.jpg",
					"area_name":        "英雄联盟",
					"parent_area_name": "网游",
				}
			}
			resp := map[string]any{"code": 0, "data": map[string]any{"by_room_ids": byID}}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL, LiveBaseURL: srv.URL})
	var input []int64
	input = append(input, 0, -5, 6, 6) // short ID 6 + duplicate + invalid IDs
	for i := int64(100); i < 164; i++ {
		input = append(input, i) // 64 more unique IDs -> 65 unique valid IDs -> chunks of 30, 30, 5
	}

	got, err := c.LiveRoomStatusesBatch(context.Background(), input)
	if err != nil {
		t.Fatalf("LiveRoomStatusesBatch: %v", err)
	}
	mu.Lock()
	sizes := append([]int(nil), chunkSizes...)
	biz := append([]string(nil), reqBizParam...)
	mu.Unlock()

	if len(sizes) != 3 || sizes[0] != 30 || sizes[1] != 30 || sizes[2] != 5 {
		t.Fatalf("chunk sizes = %v, want [30 30 5]", sizes)
	}
	for _, b := range biz {
		if b != "web_room_componet" {
			t.Fatalf("unexpected req_biz=%q, want web_room_componet", b)
		}
	}

	// Short ID 6 and real room_id 5440 must both map to the same normalized record (6 % 3 == 0 -> offline).
	shortInfo, ok1 := got[6]
	realInfo, ok2 := got[5440]
	if !ok1 || !ok2 || shortInfo.RoomID != 5440 || realInfo.ShortID != 6 || shortInfo.Status != "offline" {
		t.Fatalf("short/real mapping mismatch: short=%+v (%v) real=%+v (%v)", shortInfo, ok1, realInfo, ok2)
	}
	if got[100].Status != "live" || got[100].LiveStatus != 1 {
		t.Fatalf("room 100 (100%%3==1) expected live, got %+v", got[100])
	}
	if got[101].Status != "replay" || got[101].LiveStatus != 2 {
		t.Fatalf("room 101 (101%%3==2) expected replay, got %+v", got[101])
	}
}

func TestSendLiveDanmakuWBISignAndShadowBlockDetection(t *testing.T) {
	var (
		lastQuery url.Values
		replyBody string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/web-interface/nav":
			_, _ = w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/msg/send":
			lastQuery = r.URL.Query()
			_, _ = w.Write([]byte(replyBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL, LiveBaseURL: srv.URL})
	c.SetSession(Session{SESSDATA: "S", BiliJCT: "CSRF_TOK"})
	ctx := context.Background()

	replyBody = `{"code":0,"message":"0","msg":""}`
	if err := c.SendLiveDanmaku(ctx, 1001, "正常弹幕"); err != nil {
		t.Fatalf("expected normal danmaku to succeed, got %v", err)
	}
	if lastQuery.Get("web_location") != "444.8" || lastQuery.Get("w_rid") == "" || lastQuery.Get("wts") == "" {
		t.Fatalf("expected WBI-signed ?web_location=444.8 on /msg/send, got query=%v", lastQuery)
	}

	for _, blocked := range []string{
		`{"code":0,"msg":"f","message":"0"}`,
		`{"code":0,"msg":"k","message":""}`,
		`{"code":0,"msg":"","message":"fire"}`,
	} {
		replyBody = blocked
		if err := c.SendLiveDanmaku(ctx, 1001, "测试屏蔽词"); err == nil {
			t.Fatalf("expected shadow-blocked response %s to return error", blocked)
		}
	}
}

func TestDecodeLiveFramesNestedDecompressionBudgetCap(t *testing.T) {
	// Build three 2 MiB inner payloads (6 MiB total > 4 MiB cap) compressed inside nested zlib/brotli frames.
	chunk := encodeLivePacket(liveProtoJSON, liveOpCommand, bytes.Repeat([]byte("A"), 2<<20))
	var outer []byte
	for i := range 3 {
		if i%2 == 0 {
			var zb bytes.Buffer
			zw := zlib.NewWriter(&zb)
			_, _ = zw.Write(chunk)
			_ = zw.Close()
			outer = append(outer, encodeLivePacket(liveProtoZlib, liveOpCommand, zb.Bytes())...)
		} else {
			var bb bytes.Buffer
			bw := brotli.NewWriter(&bb)
			_, _ = bw.Write(chunk)
			_ = bw.Close()
			outer = append(outer, encodeLivePacket(liveProtoBrotli, liveOpCommand, bb.Bytes())...)
		}
	}

	frames, err := decodeLiveFrames(outer)
	if !errors.Is(err, errLiveDecompressLimit) || len(frames) != 0 {
		t.Fatalf("expected 4 MiB decompression cap error, got len=%d err=%v", len(frames), err)
	}
}

func TestLiveConnectAutoReconnectAndAuthReset(t *testing.T) {
	// Verify exponential backoff formula 3s * 1.6^attempt capped at 30s.
	if d0 := liveReconnectDelay(0); d0 != 3*time.Second {
		t.Fatalf("attempt 0 delay = %v, want 3s", d0)
	}
	if d1 := liveReconnectDelay(1); d1 != 4800*time.Millisecond {
		t.Fatalf("attempt 1 delay = %v, want 4.8s", d1)
	}
	if d10 := liveReconnectDelay(10); d10 != 30*time.Second {
		t.Fatalf("attempt 10 delay = %v, want 30s cap", d10)
	}

	var (
		connCount    atomic.Int32
		backoffCalls atomic.Int32
		lastAttempt  atomic.Int32
	)
	gotEvents := make(chan LiveEvent, 8)

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"B3_WS","b_4":"B4_WS"}}`))
		case "/x/web-interface/nav":
			_, _ = w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/xlive/web-room/v1/index/getDanmuInfo":
			u, _ := url.Parse(srv.URL)
			host, portStr, _ := net.SplitHostPort(u.Host)
			port, _ := strconv.Atoi(portStr)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"token":     "TOK_RECONNECT",
					"host_list": []map[string]any{{"host": host, "wss_port": port}},
				},
			})
		case "/sub":
			if r.Header.Get("Origin") != "https://live.bilibili.com" {
				http.Error(w, "bad origin", http.StatusForbidden)
				return
			}
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			n := connCount.Add(1)
			_, authPkt, err := conn.Read(r.Context())
			if err != nil {
				_ = conn.Close(websocket.StatusNormalClosure, "")
				return
			}
			frames, _ := decodeLiveFrames(authPkt)
			if len(frames) == 0 || frames[0].op != liveOpAuth {
				_ = conn.Close(websocket.StatusProtocolError, "")
				return
			}

			switch n {
			case 1:
				// Connection 1: send op=8 auth OK + first danmaku, then drop unexpectedly.
				_ = conn.Write(r.Context(), websocket.MessageBinary, encodeLivePacket(liveProtoInt, liveOpAuthReply, []byte(`{"code":0}`)))
				dm1, _ := json.Marshal(map[string]any{
					"cmd":  "DANMU_MSG",
					"info": []any{[]any{0, 1, 25, 0xFFFFFF}, "重连前弹幕", []any{1, "用户1"}},
				})
				_ = conn.Write(r.Context(), websocket.MessageBinary, encodeLivePacket(liveProtoJSON, liveOpCommand, dm1))
				_ = conn.Close(websocket.StatusGoingAway, "restart")
			case 2:
				// Connection 2: drop BEFORE op=8 so retry counter advances from 0 -> 1.
				_ = conn.Close(websocket.StatusInternalError, "transient")
			default:
				// Connection 3: send op=8 auth OK (which resets retry count back to 0) + post-reconnect danmaku.
				_ = conn.Write(r.Context(), websocket.MessageBinary, encodeLivePacket(liveProtoInt, liveOpAuthReply, []byte(`{"code":0}`)))
				dm2, _ := json.Marshal(map[string]any{
					"cmd":  "DANMU_MSG",
					"info": []any{[]any{0, 1, 25, 0x38BDF8}, "重连后弹幕", []any{2, "用户2"}},
				})
				_ = conn.Write(r.Context(), websocket.MessageBinary, encodeLivePacket(liveProtoJSON, liveOpCommand, dm2))
				<-r.Context().Done()
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL, LiveBaseURL: srv.URL})
	c.backoffFn = func(_ context.Context, attempt int) error {
		backoffCalls.Add(1)
		lastAttempt.Store(int32(attempt))
		return nil
	}

	// Simulate bili_live.go canceling initial dial ctx right after LiveConnect returns.
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	stop, err := c.LiveConnect(dialCtx, 7788, func(ev LiveEvent) {
		gotEvents <- ev
	})
	dialCancel()
	if err != nil {
		t.Fatalf("LiveConnect: %v", err)
	}
	defer stop()

	var texts []string
	deadline := time.After(3 * time.Second)
	for len(texts) < 2 {
		select {
		case ev := <-gotEvents:
			if ev.Kind == LiveEventDanmaku {
				texts = append(texts, ev.Text)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for reconnected danmaku, got %v (conns=%d)", texts, connCount.Load())
		}
	}

	if texts[0] != "重连前弹幕" || texts[1] != "重连后弹幕" {
		t.Fatalf("unexpected events across reconnect: %v", texts)
	}
	// Conn 1 authed (op=8) -> retries reset to 0 -> backoff attempt 0 for Conn 2;
	// Conn 2 failed before op=8 -> retries=1 -> backoff attempt 1 for Conn 3.
	if backoffCalls.Load() != 2 || lastAttempt.Load() != 1 {
		t.Fatalf("expected 2 backoff calls with attempts 0 then 1, got calls=%d lastAttempt=%d", backoffCalls.Load(), lastAttempt.Load())
	}
}
