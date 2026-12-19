package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"douyin/internal/bili"
	"douyin/internal/companion"
	"douyin/internal/live"
	"douyin/internal/netproxy"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type fakeLiveBili struct {
	fakeBili
	recRooms    []bili.LiveRoom
	searchRooms []bili.LiveRoom
	roomInfos   map[int64]bili.LiveRoom
	batchInfos  map[int64]bili.LiveRoomBaseInfo
	onConnect   func(onEvent func(bili.LiveEvent))
}

func (f *fakeLiveBili) LiveRecommend(_ context.Context, page int) ([]bili.LiveRoom, bool, error) {
	if page > 1 {
		return nil, false, nil
	}
	return f.recRooms, true, nil
}

func (f *fakeLiveBili) SearchLive(_ context.Context, keyword string, _ int) ([]bili.LiveRoom, bool, error) {
	var out []bili.LiveRoom
	for _, r := range f.searchRooms {
		if strings.Contains(strings.ToLower(r.Title+r.UName), strings.ToLower(keyword)) {
			out = append(out, r)
		}
	}
	return out, false, nil
}

func (f *fakeLiveBili) LiveRoomInfo(_ context.Context, roomID int64) (bili.LiveRoom, error) {
	if r, ok := f.roomInfos[roomID]; ok {
		return r, nil
	}
	return bili.LiveRoom{RoomID: roomID, Title: "B站直播间", UName: "B站主播", LiveStatus: 1}, nil
}

func (f *fakeLiveBili) LiveRoomStatusesBatch(_ context.Context, ids []int64) (map[int64]bili.LiveRoomBaseInfo, error) {
	out := map[int64]bili.LiveRoomBaseInfo{}
	for _, id := range ids {
		if info, ok := f.batchInfos[id]; ok {
			out[id] = info
		}
	}
	return out, nil
}

func (f *fakeLiveBili) LiveConnect(_ context.Context, _ int64, onEvent func(bili.LiveEvent)) (func(), error) {
	if f.onConnect != nil {
		go f.onConnect(onEvent)
	}
	return func() {}, nil
}

func jsonHTTPResp(body any) *http.Response {
	b, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func htmlHTTPResp(html string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/html; charset=utf-8"}},
		Body:       io.NopCloser(strings.NewReader(html)),
	}
}

func huyaMobileRoomJSON(status, nick, title, category, cover string) *http.Response {
	fm := "fm=" + url.QueryEscape(base64.StdEncoding.EncodeToString([]byte("test_$0_$1_$2_$3")))
	return jsonHTTPResp(map[string]any{
		"data": map[string]any{
			"liveStatus":  status,
			"profileInfo": map[string]any{"nick": nick, "uid": 998877, "avatar180": cover},
			"liveData":    map[string]any{"introduction": title, "gameFullName": category, "screenshot": cover, "uid": "998877"},
			"stream": map[string]any{
				"baseSteamInfoList": []map[string]any{{
					"sCdnType":      "AL",
					"sStreamName":   "stream660000-imgplus",
					"sFlvUrl":       "https://flv.huya.test/live",
					"sFlvUrlSuffix": "flv",
					"sFlvAntiCode":  fm,
				}},
				"flv": map[string]any{
					"rateArray": []map[string]any{
						{"iBitRate": 8000, "sDisplayName": "蓝光8M"},
						{"iBitRate": 4000, "sDisplayName": "蓝光4M"},
					},
				},
			},
		},
	})
}

func huyaDesktopRoomHTML() *http.Response {
	fm := "fm=" + url.QueryEscape(base64.StdEncoding.EncodeToString([]byte("test_$0_$1_$2_$3")))
	streamObj := map[string]any{
		"data": []map[string]any{{
			"gameLiveInfo": map[string]any{"introduction": "虎牙赛事原画", "nick": "虎牙大神", "gameFullName": "英雄联盟"},
			"gameStreamInfoList": []map[string]any{
				{
					"sCdnType":      "AL",
					"sStreamName":   "stream660000-imgplus",
					"sFlvUrl":       "https://flv.huya.test/al",
					"sFlvUrlSuffix": "flv",
					"sFlvAntiCode":  fm,
				},
				{
					"sCdnType":      "TX",
					"sStreamName":   "stream660000-imgplus",
					"sFlvUrl":       "https://flv.huya.test/tx",
					"sFlvUrlSuffix": "flv",
					"sFlvAntiCode":  fm,
				},
			},
		}},
		"vMultiStreamInfo": []map[string]any{
			{"iBitRate": 0, "sDisplayName": "蓝光30M", "iCodecType": 0, "iHEVCBitRate": 0},
			{"iBitRate": 8000, "sDisplayName": "蓝光8M"},
			{"iBitRate": 4000, "sDisplayName": "蓝光4M"},
		},
	}
	b, _ := json.Marshal(streamObj)
	return htmlHTTPResp(fmt.Sprintf(`<script>var hyPlayerConfig = { html5: 1, stream: %s };</script>`, b))
}

func douyuBetardJSON(rid int, showStatus, videoLoop int, nick, title, category, cover string) *http.Response {
	return jsonHTTPResp(map[string]any{
		"room": map[string]any{
			"room_id":         rid,
			"room_name":       title,
			"nickname":        nick,
			"show_status":     showStatus,
			"videoLoop":       videoLoop,
			"second_lvl_name": category,
			"room_pic":        cover,
		},
	})
}

func TestLiveChannelsFeedSortingAndRecommendations(t *testing.T) {
	fb := &fakeLiveBili{
		recRooms: []bili.LiveRoom{
			{RoomID: 7788, Title: "B站热门赛事", UName: "官方赛事台", AreaName: "英雄联盟", Cover: "//i0.hdslb.com/rec.jpg", LiveStatus: 1, Online: 52000},
		},
		batchInfos: map[int64]bili.LiveRoomBaseInfo{
			6: {RoomID: 6, Title: "轮播精选", UName: "哔哩台", AreaName: "综合", Cover: "https://i0.hdslb.com/6.jpg", LiveStatus: 2},
		},
	}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fb })
	swap(t, &newLiveHTTPClient, func(*netproxy.Resolver) *http.Client {
		return &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				u := req.URL.String()
				switch {
				case strings.HasPrefix(u, "https://mp.huya.com/cache.php?") && strings.Contains(u, "id=660000"):
					return huyaMobileRoomJSON("ON", "虎牙主播", "峡谷王者局", "英雄联盟", "https://huyaimg.msstatic.com/660000.jpg"), nil
				case strings.HasPrefix(u, "https://www.douyu.com/betard/9999"):
					return douyuBetardJSON(9999, 2, 0, "斗鱼主播", "今晚休息", "户外", "https://rpic.douyucdn.cn/9999.jpg"), nil
				default:
					return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
			}),
		}
	})

	c := startCore(t, Config{})

	// Seed 3 followed rooms in reverse order (offline Douyu, replay Bili, live Huya) across 2 groups.
	followsPath := filepath.Join(c.env.profileDir, "live-follows.json")
	st, err := live.NewFollowStore(followsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []live.Channel{
		{Platform: live.PlatformDouyu, RoomID: "9999", Name: "斗鱼主播", Group: "户外"},
		{Platform: live.PlatformBili, RoomID: "6", Name: "哔哩台", Group: "娱乐"},
		{Platform: live.PlatformHuya, RoomID: "660000", Name: "虎牙主播", Group: "LOL"},
	} {
		if _, _, err := st.Add(ch); err != nil {
			t.Fatal(err)
		}
	}

	var chResp struct {
		Channels []ChannelTab `json:"channels"`
	}
	if code := call(t, c, "GET", "/api/v1/modes/live/channels", nil, &chResp); code != http.StatusOK {
		t.Fatalf("channels HTTP %d", code)
	}
	gotIDs := make([]string, 0, len(chResp.Channels))
	for _, tab := range chResp.Channels {
		gotIDs = append(gotIDs, tab.ID)
	}
	for _, want := range []string{"live", "all", "huya", "douyu", "bilibili", "douyin", "rec_bili", "rec_dy", "group:LOL", "group:户外", "group:娱乐"} {
		if !slices.Contains(gotIDs, want) {
			t.Fatalf("channels = %v, missing %q", gotIDs, want)
		}
	}

	// "all" sorts StateLive -> StateReplay -> StateOffline with badges and proxied covers.
	var allFeed FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/live/feed?channel=all", nil, &allFeed); code != http.StatusOK {
		t.Fatalf("feed all HTTP %d", code)
	}
	if len(allFeed.Items) != 3 {
		t.Fatalf("feed all len = %d, want 3: %+v", len(allFeed.Items), allFeed.Items)
	}
	if allFeed.Items[0].ID != "huya:660000" || allFeed.Items[0].Badge != "[虎牙] 直播中" || !allFeed.Items[0].IsLive {
		t.Fatalf("first item = %+v, want huya:660000 [虎牙] 直播中", allFeed.Items[0])
	}
	if !strings.Contains(allFeed.Items[0].Cover, "/api/v1/image?") || !strings.Contains(allFeed.Items[0].Cover, "source=live") {
		t.Fatalf("cover was not proxied via ModeLive ImageURL: %q", allFeed.Items[0].Cover)
	}
	if allFeed.Items[1].ID != "bilibili:6" || allFeed.Items[1].Badge != "[B站] 轮播中" {
		t.Fatalf("second item = %+v, want bilibili:6 [B站] 轮播中", allFeed.Items[1])
	}
	if allFeed.Items[2].ID != "douyu:9999" || allFeed.Items[2].Badge != "[斗鱼] 未开播" {
		t.Fatalf("third item = %+v, want douyu:9999 [斗鱼] 未开播", allFeed.Items[2])
	}

	// "live" keeps only broadcasting channels.
	var liveOnly FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/live/feed?channel=live", nil, &liveOnly); code != http.StatusOK {
		t.Fatalf("feed live HTTP %d", code)
	}
	if len(liveOnly.Items) != 1 || liveOnly.Items[0].ID != "huya:660000" {
		t.Fatalf("live tab items = %+v, want only huya:660000", liveOnly.Items)
	}

	// "rec_bili" serves Bilibili LiveRecommend mapped to "bilibili:<id>".
	var recBili FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/live/feed?channel=rec_bili", nil, &recBili); code != http.StatusOK {
		t.Fatalf("feed rec_bili HTTP %d", code)
	}
	if len(recBili.Items) != 1 || recBili.Items[0].ID != "bilibili:7788" || !recBili.HasMore || recBili.NextCursor != "2" {
		t.Fatalf("rec_bili = %+v", recBili)
	}
}

func TestLiveSearchDirectInputKeywordDetailAndFollowToggle(t *testing.T) {
	fb := &fakeLiveBili{
		searchRooms: []bili.LiveRoom{
			{RoomID: 888, Title: "LPL 春季赛官方直播", UName: "英雄联盟赛事", AreaName: "网游", LiveStatus: 1, Online: 100000},
		},
	}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fb })
	swap(t, &newLiveHTTPClient, func(*netproxy.Resolver) *http.Client {
		return &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				u := req.URL.String()
				if strings.HasPrefix(u, "https://mp.huya.com/cache.php?") && strings.Contains(u, "id=660000") {
					return huyaMobileRoomJSON("ON", "Uzi", "韩服排位", "英雄联盟", "https://huyaimg.msstatic.com/uzi.jpg"), nil
				}
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
			}),
		}
	})

	c := startCore(t, Config{})

	// 1. Direct prefixed room ID "hy:660000" resolves immediately at the top of Search.
	var direct searchPage
	if code := call(t, c, "GET", "/api/v1/search?mode=live&q="+url.QueryEscape("hy:660000"), nil, &direct); code != http.StatusOK {
		t.Fatalf("direct search HTTP %d", code)
	}
	if len(direct.Sections) != 1 || len(direct.Sections[0].Items) != 1 {
		t.Fatalf("direct search = %+v", direct)
	}
	top := direct.Sections[0].Items[0]
	if top.Source != ModeLive || top.ID != "huya:660000" || top.Author != "Uzi" || top.Badge != "[虎牙] 直播中" {
		t.Fatalf("direct search top card = %+v", top)
	}

	// 2. Plain keyword searches live rooms concurrently.
	var kw searchPage
	if code := call(t, c, "GET", "/api/v1/search?mode=live&q="+url.QueryEscape("LPL"), nil, &kw); code != http.StatusOK {
		t.Fatalf("keyword search HTTP %d", code)
	}
	if len(kw.Sections) != 1 || len(kw.Sections[0].Items) == 0 || kw.Sections[0].Items[0].ID != "bilibili:888" {
		t.Fatalf("keyword search = %+v", kw)
	}

	// 3. Detail + Follow toggle persists to FollowStore and updates Followed state.
	var det Detail
	if code := call(t, c, "GET", "/api/v1/modes/live/detail?id="+url.QueryEscape("huya:660000"), nil, &det); code != http.StatusOK {
		t.Fatalf("detail HTTP %d", code)
	}
	if !det.CanFollow || det.Followed || det.Card.ID != "huya:660000" {
		t.Fatalf("initial detail = %+v", det)
	}

	var act PlayActions
	if code := call(t, c, "POST", "/api/v1/play/interact", Interaction{
		Source: ModeLive, ID: "huya:660000", Action: "follow", On: true,
	}, &act); code != http.StatusOK || !act.Followed {
		t.Fatalf("follow on: HTTP %d %+v", code, act)
	}
	if code := call(t, c, "GET", "/api/v1/modes/live/detail?id="+url.QueryEscape("huya:660000"), nil, &det); code != http.StatusOK || !det.Followed {
		t.Fatalf("detail after follow = %+v", det)
	}

	if code := call(t, c, "POST", "/api/v1/play/interact", Interaction{
		Source: ModeLive, ID: "huya:660000", Action: "follow", On: false,
	}, &act); code != http.StatusOK || act.Followed {
		t.Fatalf("follow off: HTTP %d %+v", code, act)
	}
	if code := call(t, c, "GET", "/api/v1/modes/live/detail?id="+url.QueryEscape("huya:660000"), nil, &det); code != http.StatusOK || det.Followed {
		t.Fatalf("detail after unfollow = %+v", det)
	}
}

type liveBiliCDN struct {
	fakeLiveBili
	client *http.Client
}

func (f *liveBiliCDN) MediaClient() *http.Client { return f.client }

func (f *liveBiliCDN) LivePlayURL(_ context.Context, room int64, _ int) (bili.LivePlayback, error) {
	return bili.LivePlayback{
		RoomID: room, LiveStatus: 1, Quality: 400,
		URLs: []string{"https://slow.example/live.m3u8", "https://backup.example/live.m3u8"},
	}, nil
}

func TestBiliLivePlayFallsBackOnCDNTimeout(t *testing.T) {
	fb := &liveBiliCDN{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "slow.example" {
			return nil, context.DeadlineExceeded
		}
		return &http.Response{
			Request: r, StatusCode: http.StatusOK,
			Header: http.Header{"Content-Type": {"application/vnd.apple.mpegurl"}},
			Body:   io.NopCloser(strings.NewReader("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nsegment.ts\n")),
		}, nil
	})}}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fb })
	c := startCore(t, Config{})
	for _, req := range []PlayRequest{{Source: ModeBili, ID: "live:123"}, {Source: ModeLive, ID: "bilibili:123"}} {
		var sess PlaySession
		if code := call(t, c, "POST", "/api/v1/play", req, &sess); code != http.StatusOK {
			t.Errorf("%s play HTTP %d", req.Source, code)
			continue
		}
		if !sess.IsLive || sess.StreamType != "hls" || !bytes.HasPrefix(mustGet200(t, sess.StreamURL), []byte("#EXTM3U")) {
			t.Fatalf("%s did not serve the backup playlist", req.Source)
		}
		if req.Source == ModeLive && (len(sess.Routes) != 2 || sess.Routes[0].Active || !sess.Routes[1].Active) {
			t.Errorf("expected backup route active, got %+v", sess.Routes)
		}
	}
}

func TestLivePlayRemuxesHTTPFLVToFMP4HLSAndSwitchesH264FallbackRoute(t *testing.T) {
	avcFLV, err := os.ReadFile(filepath.Join("..", "..", "testdata", "flv", "avc_aac.flv"))
	if err != nil {
		t.Fatal(err)
	}
	hevcFLV, err := os.ReadFile(filepath.Join("..", "..", "testdata", "flv", "hevc_aac.flv"))
	if err != nil {
		t.Fatal(err)
	}
	huyaHEVCFLV := toHuyaAnnexBFLV(t, hevcFLV)

	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	hevcHandler := pacedLiveFLVHandler(huyaHEVCFLV, stop, nil)
	avcHandler := pacedLiveFLVHandler(avcFLV, stop, nil)

	flvSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("codec") == "265" {
			hevcHandler(w, r)
			return
		}
		avcHandler(w, r)
	}))
	t.Cleanup(flvSrv.Close)

	flvTarget, err := url.Parse(flvSrv.URL)
	if err != nil {
		t.Fatal(err)
	}

	swap(t, &newLiveHTTPClient, func(*netproxy.Resolver) *http.Client {
		return &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				u := req.URL.String()
				switch {
				case strings.HasPrefix(u, "https://mp.huya.com/cache.php?"):
					return huyaMobileRoomJSON("ON", "虎牙大神", "虎牙赛事原画", "英雄联盟", ""), nil
				case strings.HasPrefix(u, "https://www.huya.com/660000"):
					return huyaDesktopRoomHTML(), nil
				default:
					return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
			}),
		}
	})
	swap(t, &newLiveStreamClient, func(*liveMode, live.Platform) *http.Client {
		return &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				cloned := req.Clone(req.Context())
				cloned.URL.Scheme = flvTarget.Scheme
				cloned.URL.Host = flvTarget.Host
				cloned.Host = flvTarget.Host
				return http.DefaultTransport.RoundTrip(cloned)
			}),
		}
	})

	c := startCore(t, Config{})

	// 1. Default AutoHighest + SupportsHEVC resolves Huya HEVC FLV, exposes qualities + CDN routes + H.264 fallback route, and remuxes to fMP4-HLS (hvc1).
	var sess PlaySession
	if code := call(t, c, "POST", "/api/v1/play", PlayRequest{Source: ModeLive, ID: "huya:660000"}, &sess); code != http.StatusOK {
		t.Fatalf("play huya:660000 HTTP %d", code)
	}
	if sess.StreamType != "hls" || !strings.HasSuffix(sess.StreamURL, "/stream.m3u8") || !sess.IsLive {
		t.Fatalf("unexpected play session: %+v", sess)
	}
	if len(sess.Qualities) < 2 {
		t.Fatalf("expected Huya qualities, got %+v", sess.Qualities)
	}
	var routeIDs []string
	for _, r := range sess.Routes {
		routeIDs = append(routeIDs, r.ID)
	}
	if !slices.Contains(routeIDs, "AL") || !slices.Contains(routeIDs, "TX") || !slices.Contains(routeIDs, "h264:AL") {
		t.Fatalf("expected AL, TX, and explicit h264:AL fallback route, got %+v", sess.Routes)
	}

	playlist := string(mustGet200(t, sess.StreamURL))
	if !strings.HasPrefix(playlist, "#EXTM3U\n") || !strings.Contains(playlist, `#EXT-X-MAP:URI="flv/init0.mp4"`) {
		t.Fatalf("expected fMP4 #EXTM3U playlist, got:\n%s", playlist)
	}
	segs := regexp.MustCompile(`flv/\d+\.m4s`).FindAllString(playlist, -1)
	if len(segs) == 0 {
		t.Fatalf("expected .m4s segments in playlist:\n%s", playlist)
	}
	baseURL := strings.TrimSuffix(sess.StreamURL, "stream.m3u8")
	hevcInit := mustGet200(t, baseURL+"flv/init0.mp4")
	if !bytes.Contains(hevcInit, []byte("ftyp")) || !bytes.Contains(hevcInit, []byte("hvc1")) {
		t.Fatalf("primary stream init0.mp4 missing hvc1 box")
	}

	// Watch history was recorded on e.hub with Live: true.
	hist := c.env.hub.Recent(10)
	if len(hist) == 0 || hist[0].Source != hubSource(ModeLive) || hist[0].ID != "huya:660000" || !hist[0].Live {
		t.Fatalf("watch history not recorded with Live=true: %+v", hist)
	}

	// 2. Switching to "h264:AL" serves the H.264 FLV fallback remuxed to avc1 fMP4-HLS!
	var fbSess PlaySession
	if code := call(t, c, "POST", "/api/v1/play", PlayRequest{Source: ModeLive, ID: "huya:660000", RouteID: "h264:AL"}, &fbSess); code != http.StatusOK {
		t.Fatalf("play h264:AL HTTP %d", code)
	}
	activeRoute := ""
	for _, r := range fbSess.Routes {
		if r.Active {
			activeRoute = r.ID
		}
	}
	if activeRoute != "h264:AL" {
		t.Fatalf("active route = %q, want h264:AL (routes=%+v)", activeRoute, fbSess.Routes)
	}
	fbPlaylist := string(mustGet200(t, fbSess.StreamURL))
	if !strings.HasPrefix(fbPlaylist, "#EXTM3U\n") {
		t.Fatalf("expected #EXTM3U on fallback route, got:\n%s", fbPlaylist)
	}
	fbBase := strings.TrimSuffix(fbSess.StreamURL, "stream.m3u8")
	avcInit := mustGet200(t, fbBase+"flv/init0.mp4")
	if !bytes.Contains(avcInit, []byte("ftyp")) || !bytes.Contains(avcInit, []byte("avc1")) {
		t.Fatalf("H.264 fallback route init0.mp4 missing avc1 box")
	}
}

func TestLiveDanmakuWSColorFramesAndDouyinWSSignBridge(t *testing.T) {
	fb := &fakeLiveBili{
		roomInfos: map[int64]bili.LiveRoom{
			6: {RoomID: 6, Title: "B站彩色弹幕间", UName: "主播", LiveStatus: 1},
		},
		onConnect: func(onEvent func(bili.LiveEvent)) {
			onEvent(bili.LiveEvent{Kind: bili.LiveEventDanmaku, User: "观众A", Text: "彩色弹幕来了", Color: 0x38BDF8})
			onEvent(bili.LiveEvent{Kind: bili.LiveEventSuperChat, User: "舰长B", Text: "冲冲冲", PriceCNY: 30})
		},
	}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fb })

	c := startCore(t, Config{})
	u := strings.Replace(c.Info().APIBaseURL, "http://", "ws://", 1) +
		"/api/v1/danmaku/ws?token=" + c.Info().Token + "&source=live&roomId=" + url.QueryEscape("bilibili:6")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatalf("dial danmaku ws: %v", err)
	}
	defer conn.CloseNow()

	var first, second DanmakuItem
	if err := wsjson.Read(ctx, conn, &first); err != nil {
		t.Fatalf("read first danmaku: %v", err)
	}
	if err := wsjson.Read(ctx, conn, &second); err != nil {
		t.Fatalf("read second danmaku: %v", err)
	}
	if first.Text != "彩色弹幕来了" || first.Color != "#38BDF8" {
		t.Fatalf("first danmaku = %+v, want #38BDF8", first)
	}
	if !strings.Contains(second.Text, "[SC ¥30]") || second.Color != "#FBBF24" {
		t.Fatalf("second SC danmaku = %+v, want [SC ¥30] #FBBF24", second)
	}

	// Verify DouyinWSSign prefers paired companion WebEval, else falls back to TV NativeReverseBridge on https://live.douyin.com/robots.txt.
	a, err := c.mode(ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	lm := a.(*liveMode)

	// Without companion or bridge, signDouyinWS errors cleanly so livehub falls back to LivePoll.
	if _, err := lm.signDouyinWS(ctx, "1", "2", "stub-abc"); err == nil {
		t.Fatal("expected error when neither companion nor bridge is connected")
	}

	bridgeConn := dialWS(t, c, "/api/v1/native/bridge")
	var gotBridgeURL string
	var gotBlank bool
	go func() {
		for {
			var req bridgeRequest
			if err := wsjson.Read(context.Background(), bridgeConn, &req); err != nil {
				return
			}
			p := req.Params.(map[string]any)
			gotBridgeURL, _ = p["url"].(string)
			gotBlank, _ = p["blank"].(bool)
			_ = wsjson.Write(context.Background(), bridgeConn, map[string]any{
				"id":     req.ID,
				"result": map[string]any{"value": `"DFSzswBridgeBogus123"`, "cookies": ""},
			})
		}
	}()
	for !c.env.bridge.Connected() {
		time.Sleep(10 * time.Millisecond)
	}
	sig, err := lm.signDouyinWS(ctx, "1", "2", "stub-abc")
	if err != nil || sig != "DFSzswBridgeBogus123" {
		t.Fatalf("bridge signDouyinWS = %q, %v", sig, err)
	}
	if gotBridgeURL != "https://live.douyin.com/robots.txt" || !gotBlank {
		t.Fatalf("bridge eval target = %q blank=%v, want https://live.douyin.com/robots.txt blank=true", gotBridgeURL, gotBlank)
	}

	// When paired companion is online, DouyinWSSign prefers companion.WebEval before touching TV WebView.
	c.env.setOffload(fakeCompanionOffloader{val: `"DFSzswCompanionBogus999"`})
	t.Cleanup(func() { c.env.setOffload(nil) })
	compSig, err := lm.signDouyinWS(ctx, "1", "2", "stub-xyz")
	if err != nil || compSig != "DFSzswCompanionBogus999" {
		t.Fatalf("companion signDouyinWS = %q, %v", compSig, err)
	}
}

type fakeCompanionOffloader struct {
	val string
}

func (f fakeCompanionOffloader) Online() bool { return true }
func (f fakeCompanionOffloader) WebEval(_ context.Context, _, _, _, _ string) (WebResult, error) {
	return WebResult{Value: []byte(f.val)}, nil
}
func (f fakeCompanionOffloader) YTPrepare(context.Context, YTPrepare) (YTPrepared, error) {
	return YTPrepared{}, nil
}

func TestPhoneRemoteLiveFollowAndPlayAndCookieImport(t *testing.T) {
	swap(t, &newLiveHTTPClient, func(*netproxy.Resolver) *http.Client {
		return &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				u := req.URL.String()
				if strings.HasPrefix(u, "https://mp.huya.com/cache.php?") && strings.Contains(u, "id=660000") {
					return huyaMobileRoomJSON("ON", "TheShy", "上单教学", "英雄联盟", "https://huyaimg.msstatic.com/theshy.jpg"), nil
				}
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
			}),
		}
	})

	c := startCore(t, Config{EnableRemoteWeb: true, DeviceName: "客厅电视"})
	base, key, _ := strings.Cut(c.Info().RemoteWebURL, "/remote?k=")
	events := dialWS(t, c, "/api/v1/events")

	postRemote := func(path string, body any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", base+"/remote/api/"+path, bytes.NewReader(b))
		req.Header.Set("X-Remote-Key", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// 1. Add to Live Follows via /remote/api/live (auto-matches group "LOL").
	code, followRes := postRemote("live", map[string]any{"text": "hy:660000", "action": "follow"})
	if code != http.StatusOK || followRes["id"] != "huya:660000" || followRes["added"] != true || followRes["group"] != "LOL" {
		t.Fatalf("remote live follow: HTTP %d %+v", code, followRes)
	}
	if toast := readEvent(t, events, EvToast); !strings.Contains(fmt.Sprint(toast["message"]), "TheShy") {
		t.Fatalf("expected follow toast, got %v", toast)
	}

	a, err := c.mode(ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	saved := a.(*liveMode).hub.Follows().List()
	if len(saved) != 1 || saved[0].Platform != live.PlatformHuya || saved[0].RoomID != "660000" || saved[0].Group != "LOL" {
		t.Fatalf("FollowStore after remote follow = %+v", saved)
	}

	// 2. Play Now on TV via /remote/api/live emits EvHandoff to ModeLive!
	code, playRes := postRemote("live", map[string]any{"text": "https://www.huya.com/660000", "action": "play"})
	if code != http.StatusOK || playRes["playing"] != true {
		t.Fatalf("remote live play: HTTP %d %+v", code, playRes)
	}
	handoff := readEvent(t, events, EvHandoff)
	card, _ := handoff["card"].(map[string]any)
	if card["source"] != string(ModeLive) || card["id"] != "huya:660000" || card["isLive"] != true {
		t.Fatalf("handoff event card = %+v", card)
	}

	// 3. Import Huya login cookie via /remote/api/cookie (live:huya).
	code, ckRes := postRemote("cookie", map[string]any{"mode": "live:huya", "data": "yyuid=12345; udb_biztoken=secret"})
	if code != http.StatusOK || ckRes["signedIn"] != true {
		t.Fatalf("remote live:huya cookie import: HTTP %d %+v", code, ckRes)
	}
	if got := readLiveCookieHeader(filepath.Join(c.env.profileDir, "huya-cookies.json")); !strings.Contains(got, "yyuid=12345") {
		t.Fatalf("saved huya-cookies.json header = %q", got)
	}
}

func TestCompanionAdditiveLiveFollowsMerge(t *testing.T) {
	c := startCore(t, Config{DeviceID: "tv-live", DeviceName: "客厅电视"})

	// 1. Seed TV-local follows first (TV user subscribed to huya:660000 with custom group "主机区").
	a, err := c.mode(ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	tvStore := a.(*liveMode).hub.Follows()
	if err := tvStore.SetCustomGroups([]string{"主机区"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tvStore.Add(live.Channel{
		Platform:     live.PlatformHuya,
		RoomID:       "660000",
		Name:         "电视本地备注",
		Group:        "主机区",
		Pinned:       true,
		RemarkLocked: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Desktop exports Douyin/live-follows.json containing overlapping huya:660000 + new douyu:9999 + custom group "赛事台".
	desktopPayload, err := live.ExportBackup([]live.Channel{
		{Platform: live.PlatformHuya, RoomID: "660000", Name: "电脑上的名字", Group: "LOL"},
		{Platform: live.PlatformDouyu, RoomID: "9999", Name: "斗鱼新主播", Group: "赛事台"},
	}, []string{"赛事台"})
	if err != nil {
		t.Fatal(err)
	}

	srv := companion.NewServer(companion.ServerConfig{StateDir: t.TempDir(), Name: "书房电脑"}, companion.Handlers{
		Export: func(context.Context, []string) (companion.Export, error) {
			return companion.Export{Files: []companion.File{
				{Path: "Douyin/live-follows.json", Data: desktopPayload},
				{Path: "Douyin/douyu-cookies.json", Data: []byte(`[{"name":"acf_uid","value":"888","domain":".douyu.com"}]`)},
			}}, nil
		},
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	events := dialWS(t, c, "/api/v1/events")
	code, _ := srv.NewCode()
	if st := call(t, c, "POST", "/api/v1/companion/pair", map[string]any{
		"host": "127.0.0.1", "port": srv.Port(), "code": code,
	}, nil); st != http.StatusOK {
		t.Fatalf("pair HTTP %d", st)
	}
	_ = readEvent(t, events, EvToast)

	// 3. Re-open ModeLive and assert TV-local huya:660000 was NOT clobbered while desktop douyu:9999 & custom groups merged in!
	rebuilt, err := c.mode(ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	mergedStore := rebuilt.(*liveMode).hub.Follows()
	list := mergedStore.List()
	if len(list) != 2 {
		t.Fatalf("merged follows len = %d, want 2: %+v", len(list), list)
	}
	if list[0].Platform != live.PlatformHuya || list[0].RoomID != "660000" || list[0].Name != "电视本地备注" || !list[0].Pinned || list[0].Group != "主机区" {
		t.Fatalf("TV-local follow was clobbered: %+v", list[0])
	}
	if list[1].Platform != live.PlatformDouyu || list[1].RoomID != "9999" || list[1].Name != "斗鱼新主播" || list[1].Group != "赛事台" {
		t.Fatalf("desktop follow missing: %+v", list[1])
	}
	customGroups := mergedStore.CustomGroups()
	if !slices.Contains(customGroups, "主机区") || !slices.Contains(customGroups, "赛事台") {
		t.Fatalf("merged customGroups = %v, want both 主机区 and 赛事台", customGroups)
	}
	if auth := rebuilt.Auth(context.Background()); !auth.SignedIn || !strings.Contains(auth.Account, "斗鱼") {
		t.Fatalf("expected synced douyu-cookies.json to mark ModeLive signedIn, got %+v", auth)
	}
}
