package livehub

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mygonetproxy "github.com/egoist/mygo/netproxy"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/live"
)

type stubBiliService struct {
	bili.Service
	loggedIn    bool
	batch       map[int64]bili.LiveRoomBaseInfo
	play        bili.LivePlayback
	searchRooms []bili.LiveRoom
	sentMsg     string
	sentRoom    int64
	following   []bili.LiveRoom
	followErr   error
}

func (s *stubBiliService) LiveFollowing(_ context.Context, page int) ([]bili.LiveRoom, bool, error) {
	if page > 1 {
		return nil, false, nil
	}
	return s.following, false, s.followErr
}

func (s *stubBiliService) SearchLive(_ context.Context, _ string, _ int) ([]bili.LiveRoom, bool, error) {
	return s.searchRooms, false, nil
}

func (s *stubBiliService) LoggedIn() bool { return s.loggedIn }

func (s *stubBiliService) LiveRoomStatusesBatch(_ context.Context, _ []int64) (map[int64]bili.LiveRoomBaseInfo, error) {
	return s.batch, nil
}

func (s *stubBiliService) LiveRoomInfo(_ context.Context, roomID int64) (bili.LiveRoom, error) {
	return bili.LiveRoom{RoomID: roomID, Title: "Test Room", UName: "Anchor", LiveStatus: 1}, nil
}

func (s *stubBiliService) LivePlayURL(_ context.Context, roomID int64, qn int) (bili.LivePlayback, error) {
	pb := s.play
	pb.RoomID = roomID
	if qn > 0 {
		pb.Quality = qn
	}
	return pb, nil
}

func (s *stubBiliService) SendLiveDanmaku(_ context.Context, roomID int64, msg string) error {
	s.sentRoom = roomID
	s.sentMsg = msg
	return nil
}

func TestHubBiliBatchStatusesStreamAndSend(t *testing.T) {
	sb := &stubBiliService{
		loggedIn: true,
		batch: map[int64]bili.LiveRoomBaseInfo{
			6: {RoomID: 5566, ShortID: 6, Title: "LPL Finals", UName: "英雄联盟赛事", AreaName: "英雄联盟", LiveStatus: 1},
		},
		play: bili.LivePlayback{
			Title:      "LPL Finals",
			UName:      "英雄联盟赛事",
			AreaName:   "英雄联盟",
			LiveStatus: 1,
			Quality:    10000,
			AcceptQualities: []bili.LiveQuality{
				{QN: 10000, Label: "原画"},
				{QN: 400, Label: "蓝光"},
			},
			URLs: []string{
				"https://example.org/play",
				"https://example.org/stream.m3u8",
			},
			Formats: map[string]bili.LiveFormat{
				"https://example.org/play":        {Format: "flv", Codec: "avc"},
				"https://example.org/stream.m3u8": {Format: "fmp4", Codec: "hevc"},
			},
		},
	}

	h, err := New(Config{
		FollowsPath: filepath.Join(t.TempDir(), "follows.json"),
		Bili:        sb,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ch, added, err := h.Follows().Add(live.Channel{
		Platform: live.PlatformBili,
		RoomID:   "6",
		Name:     "LPL",
	})
	if err != nil || !added {
		t.Fatalf("Add: added=%v err=%v", added, err)
	}

	statuses := h.CheckStatuses(context.Background(), h.Follows().List())
	st, ok := statuses[ch.ID]
	if !ok || st.State != live.StateLive || st.RealRoomID != "5566" || st.Anchor != "英雄联盟赛事" {
		t.Fatalf("unexpected status: ok=%v st=%+v", ok, st)
	}

	plan, err := h.ResolveStream(context.Background(), live.StreamRequest{
		Platform:    live.PlatformBili,
		RoomID:      "6",
		LineID:      "line-2",
		AutoHighest: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream: %v", err)
	}
	if plan.FlvURL == "" || plan.HlsURL == "" || len(plan.Lines) != 2 || len(plan.Qualities) != 2 {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	if plan.Lines[0].Label != "1 · FLV AVC" || plan.Lines[0].Active || plan.Lines[1].Label != "2 · HLS-fMP4 HEVC" || !plan.Lines[1].Active {
		t.Fatalf("unexpected line menu: %+v", plan.Lines)
	}

	if !h.CanSendDanmaku(live.PlatformBili) || h.CanSendDanmaku(live.PlatformHuya) {
		t.Fatalf("unexpected CanSendDanmaku flags")
	}
	if _, err := h.SendDanmaku(context.Background(), live.PlatformBili, "6", "GG!"); err != nil {
		t.Fatalf("SendDanmaku: %v", err)
	}
	if sb.sentRoom != 6 || sb.sentMsg != "GG!" {
		t.Fatalf("unexpected sent danmaku: room=%d msg=%q", sb.sentRoom, sb.sentMsg)
	}
}

func TestHubDouyinDanmakuSendsThroughSignedInRoomPage(t *testing.T) {
	c, err := dy.NewAt(t.TempDir(), &http.Transport{})
	if err != nil {
		t.Fatal(err)
	}
	type call struct{ webRID, text string }
	var calls []call
	h, err := New(Config{Douyin: c, DouyinChat: func(_ context.Context, webRID, text string) (dy.LiveMessage, error) {
		calls = append(calls, call{webRID, text})
		return dy.LiveMessage{ID: 7301, User: "小明", Text: text}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}

	if h.CanSendDanmaku(live.PlatformDouyin) {
		t.Fatal("a signed-out Douyin client can send")
	}
	if _, err := h.SendDanmaku(t.Context(), live.PlatformDouyin, "656", "你好"); !errors.Is(err, live.ErrChatSignedOut) || len(calls) != 0 {
		t.Fatalf("signed-out send: err=%v calls=%v", err, calls)
	}

	if err := c.SaveCookies([]dy.Cookie{{Name: "sessionid", Value: "s", Domain: ".douyin.com", Path: "/"}}); err != nil {
		t.Fatal(err)
	}
	if !h.CanSendDanmaku(live.PlatformDouyin) || h.CanSendDanmaku(live.PlatformHuya) || h.CanSendDanmaku(live.PlatformDouyu) {
		t.Fatal("only signed-in Douyin should send here")
	}
	if _, err := h.SendDanmaku(t.Context(), live.PlatformDouyin, " ", "你好"); err == nil || len(calls) != 0 {
		t.Fatalf("send without a room: err=%v calls=%v", err, calls)
	}
	msg, err := h.SendDanmaku(t.Context(), live.PlatformDouyin, " 656 ", " 你好 ")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != (call{"656", "你好"}) {
		t.Fatalf("calls = %v", calls)
	}
	if msg.ID != "7301" || msg.User != "小明" || msg.Text != "你好" || msg.Platform != live.PlatformDouyin {
		t.Fatalf("sent message = %+v", msg)
	}
	if _, err := h.SendDanmaku(t.Context(), live.PlatformHuya, "1", "你好"); err == nil {
		t.Fatal("Huya send succeeded")
	}

	// Without the app's room page there is no way to sign a Douyin send.
	bare, err := New(Config{Douyin: c})
	if err != nil {
		t.Fatal(err)
	}
	if bare.CanSendDanmaku(live.PlatformDouyin) {
		t.Fatal("Douyin can send without a chat sender")
	}
}

func TestHubSearchAcrossPlatformsInterleavesLiveFirst(t *testing.T) {
	var twitchAsked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gql": // Twitch out of reach
			twitchAsked.Add(1)
			http.Error(w, "unreachable", http.StatusBadGateway)
		case "/huya-search":
			_, _ = w.Write([]byte(`{"response":{"1":{"docs":[
				{"room_id":485503,"game_nick":"<em>Doinb</em>","live_intro":"解说杯训练赛","game_name":"英雄联盟","gameLiveOn":true,"game_activityCount":230000},
				{"room_id":999111,"game_nick":"OfflineHuya","live_intro":"休息","game_name":"综合","gameLiveOn":false}
			]}}}`))
		case "/japi/search/api/searchShow":
			_, _ = w.Write([]byte(`{"error":0,"data":{"relateShow":[
				{"rid":5526219,"nickName":"<em class=\"keyword\">南波儿</em>","roomName":"冲王者","cateName":"英雄联盟","hot":"336.8万","isLive":1}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	sb := &stubBiliService{
		searchRooms: []bili.LiveRoom{
			{RoomID: 34348, UName: "棉花大哥哥", Title: "巅峰赛", AreaName: "王者荣耀", Online: 88000, LiveStatus: 1},
		},
	}
	h, err := New(Config{
		HTTPClient: srv.Client(),
		Bili:       sb,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.Huya().SetSearchAPIURL(srv.URL + "/huya-search")
	h.Douyu().WebBaseURL = srv.URL
	h.Twitch().GQLURL = srv.URL + "/gql"

	rooms, err := h.Search(context.Background(), "LOL", "")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(rooms) != 4 {
		t.Fatalf("len(rooms) = %d, want 4: %+v", len(rooms), rooms)
	}
	// First 3 must be live rooms from Huya, Douyu, and Bilibili; offline room comes last.
	if rooms[0].State != live.StateLive || rooms[1].State != live.StateLive || rooms[2].State != live.StateLive {
		t.Fatalf("expected live rooms first, got %+v", rooms)
	}
	if rooms[3].RoomID != "999111" || rooms[3].State != live.StateOffline {
		t.Fatalf("expected offline room last, got %+v", rooms[3])
	}
	if rooms[0].Anchor != "Doinb" || rooms[1].Anchor != "南波儿" {
		t.Fatalf("HTML tags were not stripped: %+v", rooms[:2])
	}

	// Twitch failed once: the next all-platform search leaves it out; asking
	// Twitch alone still tries it.
	if _, err := h.Search(context.Background(), "LOL", ""); err != nil || twitchAsked.Load() != 1 {
		t.Fatalf("second search: err=%v, Twitch asked %d times", err, twitchAsked.Load())
	}
	if _, err := h.Search(context.Background(), "LOL", live.PlatformTwitch); err == nil || twitchAsked.Load() != 2 {
		t.Fatalf("Twitch alone: err=%v, asked %d times", err, twitchAsked.Load())
	}
}

func TestHubLiveNetworkSmoke(t *testing.T) {
	if os.Getenv("MYLIVE_NET_SMOKE") == "" {
		t.Skip("set MYLIVE_NET_SMOKE=1 to run live network smoke test")
	}
	tr := mygonetproxy.Transport().Clone()
	tr.TLSClientConfig = &tls.Config{CipherSuites: live.LegacyCipherSuites()}
	client := &http.Client{Timeout: 12 * time.Second, Transport: tr}
	biliCli := bili.New(bili.Config{HTTPClient: client})

	h, err := New(Config{
		HTTPClient: client,
		Bili:       biliCli,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rooms, err := h.Search(ctx, "英雄联盟", "")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	counts := map[live.Platform]int{}
	firstLive := map[live.Platform]live.SearchRoom{}
	for _, rm := range rooms {
		counts[rm.Platform]++
		if rm.State == live.StateLive {
			if _, ok := firstLive[rm.Platform]; !ok {
				firstLive[rm.Platform] = rm
			}
		}
	}
	t.Logf("Search(英雄联盟) returned %d rooms: counts=%v", len(rooms), counts)
	for _, plat := range []live.Platform{live.PlatformHuya, live.PlatformDouyu, live.PlatformBili} {
		if counts[plat] == 0 {
			t.Fatalf("expected search results for %s, got 0", plat)
		}
	}

	// Verify real WebSocket danmaku handshake (and incoming messages) across live Huya, Douyu, and Bilibili rooms.
	var wg sync.WaitGroup
	for _, plat := range []live.Platform{live.PlatformHuya, live.PlatformDouyu, live.PlatformBili} {
		rm, ok := firstLive[plat]
		if !ok {
			continue
		}
		wg.Add(1)
		go func(p live.Platform, r live.SearchRoom) {
			defer wg.Done()
			dctx, dcancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer dcancel()
			var mu sync.Mutex
			connected := false
			var lastErr error
			msgCount := 0
			var sample string
			dctx = live.WithDanmakuStatus(dctx, func(on bool, err error) {
				mu.Lock()
				if on {
					connected = true
				} else if err != nil {
					lastErr = err
				}
				mu.Unlock()
			})
			_ = h.ConnectDanmaku(dctx, p, r.RoomID, func(m live.DanmakuMsg) {
				mu.Lock()
				msgCount++
				if sample == "" {
					sample = m.User + ": " + m.Text
				}
				n := msgCount
				mu.Unlock()
				if n >= 2 {
					dcancel()
				}
			})
			mu.Lock()
			okConn, lerr, n, s := connected, lastErr, msgCount, sample
			mu.Unlock()
			t.Logf("danmaku %s:%s (%s, hot=%s) connected=%v lastErr=%v msgs=%d sample=%q", p, r.RoomID, r.Anchor, r.OnlineText, okConn, lerr, n, s)
			if !okConn {
				t.Errorf("danmaku handshake failed for %s:%s (%s): %v", p, r.RoomID, r.Anchor, lerr)
			}
		}(plat, rm)
	}
	wg.Wait()
}

// #750 / #797: Huya and Douyu send once their saved cookies carry a chat
// login; Twitch is a provider that plays and reads chat, never sends.
func TestHubChatAbilityByPlatform(t *testing.T) {
	huyaCookie, douyuCookie := "", ""
	h, err := New(Config{
		HuyaCookies:  func() string { return huyaCookie },
		DouyuCookies: func() string { return douyuCookie },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []live.Platform{live.PlatformHuya, live.PlatformDouyu, live.PlatformTwitch} {
		if h.CanSendDanmaku(p) {
			t.Errorf("%s can send signed out", p)
		}
	}
	if _, err := h.SendDanmaku(t.Context(), live.PlatformHuya, "102", "hi"); !errors.Is(err, live.ErrChatSignedOut) {
		t.Errorf("signed-out Huya send: %v", err)
	}

	huyaCookie = "yyuid=42; udb_passdata=P"
	douyuCookie = "acf_uid=7; acf_auth=A" // the site's login, without the chat ticket
	if !h.CanSendDanmaku(live.PlatformHuya) || h.CanSendDanmaku(live.PlatformDouyu) {
		t.Error("Huya with a udb login sends; Douyu without acf_ltkid/acf_stk doesn't")
	}
	douyuCookie += "; acf_username=u7; acf_ltkid=L; acf_stk=S"
	if !h.CanSendDanmaku(live.PlatformDouyu) {
		t.Error("Douyu with its chat ticket sends")
	}

	if pr, ok := h.Provider(live.PlatformTwitch); !ok || pr.Platform() != live.PlatformTwitch {
		t.Fatal("no Twitch provider")
	}
	if _, err := h.SendDanmaku(t.Context(), live.PlatformTwitch, "shroud", "hi"); err == nil {
		t.Error("Twitch send should be refused")
	}
}
