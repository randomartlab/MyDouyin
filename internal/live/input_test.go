package live

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makeHTTPResp(status int, headers map[string]string, body string) *http.Response {
	hdr := make(http.Header)
	for k, v := range headers {
		hdr.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestParseInputPrefixedAndShareTitles(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		fallback Platform
		wantOK   bool
		wantPlat Platform
		wantRoom string
		wantURL  string
		wantName string
	}{
		{
			name:     "hy colon prefix",
			raw:      "hy:660000",
			wantOK:   true,
			wantPlat: PlatformHuya,
			wantRoom: "660000",
			wantURL:  "https://www.huya.com/660000",
		},
		{
			name:     "huya chinese space prefix",
			raw:      "虎牙 660000",
			wantOK:   true,
			wantPlat: PlatformHuya,
			wantRoom: "660000",
			wantURL:  "https://www.huya.com/660000",
		},
		{
			name:     "douyu compact numeric prefix",
			raw:      "斗鱼9999",
			wantOK:   true,
			wantPlat: PlatformDouyu,
			wantRoom: "9999",
			wantURL:  "https://www.douyu.com/9999",
		},
		{
			name:     "douyu fullword colon prefix",
			raw:      "斗鱼房间号：728",
			wantOK:   true,
			wantPlat: PlatformDouyu,
			wantRoom: "728",
			wantURL:  "https://www.douyu.com/728",
		},
		{
			name:     "bili bl prefix",
			raw:      "bl:123",
			wantOK:   true,
			wantPlat: PlatformBili,
			wantRoom: "123",
			wantURL:  "https://live.bilibili.com/123",
		},
		{
			name:     "douyin compact numeric prefix",
			raw:      "抖音123",
			wantOK:   true,
			wantPlat: PlatformDouyin,
			wantRoom: "123",
			wantURL:  "https://live.douyin.com/123",
		},
		{
			name:     "huya vanity slug url with share title",
			raw:      "【DANK1NG的虎牙直播间】快来看 https://www.huya.com/dank1ng，精彩不断！",
			wantOK:   true,
			wantPlat: PlatformHuya,
			wantRoom: "dank1ng",
			wantURL:  "https://www.huya.com/dank1ng",
			wantName: "DANK1NG",
		},
		{
			name:     "bare domain huya url",
			raw:      "m.huya.com/660000",
			wantOK:   true,
			wantPlat: PlatformHuya,
			wantRoom: "660000",
			wantURL:  "https://www.huya.com/660000",
		},
		{
			name:     "douyu topic with rid query",
			raw:      "https://www.douyu.com/topic/s14?rid=288016",
			wantOK:   true,
			wantPlat: PlatformDouyu,
			wantRoom: "288016",
			wantURL:  "https://www.douyu.com/288016",
		},
		{
			name:     "douyu room share path",
			raw:      "https://www.douyu.com/room/share/728",
			wantOK:   true,
			wantPlat: PlatformDouyu,
			wantRoom: "728",
			wantURL:  "https://www.douyu.com/728",
		},
		{
			name:     "bilibili blanc path",
			raw:      "https://live.bilibili.com/blanc/6?liteVersion=true",
			wantOK:   true,
			wantPlat: PlatformBili,
			wantRoom: "6",
			wantURL:  "https://live.bilibili.com/6",
		},
		{
			name:     "bilibili video falls back to web",
			raw:      "https://www.bilibili.com/video/BV1xx411c7mD",
			wantOK:   true,
			wantPlat: PlatformWeb,
			wantRoom: "www.bilibili.com/video/BV1xx411c7mD",
			wantURL:  "https://www.bilibili.com/video/BV1xx411c7mD",
			wantName: "B站视频",
		},
		{
			name:     "douyin follow live path",
			raw:      "https://www.douyin.com/follow/live/88990011",
			wantOK:   true,
			wantPlat: PlatformDouyin,
			wantRoom: "88990011",
			wantURL:  "https://live.douyin.com/88990011",
		},
		{
			name:     "bare room id with fallback",
			raw:      "660000",
			fallback: PlatformHuya,
			wantOK:   true,
			wantPlat: PlatformHuya,
			wantRoom: "660000",
			wantURL:  "https://www.huya.com/660000",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseInput(tc.raw, tc.fallback)
			if got.OK != tc.wantOK {
				t.Fatalf("OK = %v, want %v (reason=%q)", got.OK, tc.wantOK, got.Reason)
			}
			if got.Platform != tc.wantPlat {
				t.Fatalf("Platform = %q, want %q", got.Platform, tc.wantPlat)
			}
			if got.RoomID != tc.wantRoom {
				t.Fatalf("RoomID = %q, want %q", got.RoomID, tc.wantRoom)
			}
			if tc.wantURL != "" && got.URL != tc.wantURL {
				t.Fatalf("URL = %q, want %q", got.URL, tc.wantURL)
			}
			if tc.wantName != "" && got.SuggestedName != tc.wantName {
				t.Fatalf("SuggestedName = %q, want %q", got.SuggestedName, tc.wantName)
			}
		})
	}
}

func TestParseInputShortAndNeedsPlatformFlags(t *testing.T) {
	bare := ParseInput("660000", "")
	if bare.OK || !bare.NeedsPlatform || bare.RoomID != "660000" {
		t.Fatalf("unexpected bare room parse: %+v", bare)
	}

	dyShort := ParseInput("8.97 复制打开抖音，看看【某某的直播】 https://v.douyin.com/iRNBho6/ 快来！", "")
	if dyShort.OK || !dyShort.NeedsShortResolve || dyShort.PlatformHint != PlatformDouyin {
		t.Fatalf("unexpected douyin short link parse: %+v", dyShort)
	}
	if dyShort.ShortURL != "https://v.douyin.com/iRNBho6/" || dyShort.SuggestedName != "某某" {
		t.Fatalf("unexpected shortURL=%q suggestedName=%q", dyShort.ShortURL, dyShort.SuggestedName)
	}

	douyuTopic := ParseInput("https://www.douyu.com/topic/lpl2026", "")
	if douyuTopic.OK || !douyuTopic.NeedsShortResolve || douyuTopic.PlatformHint != PlatformDouyu {
		t.Fatalf("unexpected douyu topic parse: %+v", douyuTopic)
	}
}

func TestResolveInputOfflineDouyinShortLinkAndReflowFallback(t *testing.T) {
	var seenUAs []string
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			seenUAs = append(seenUAs, req.Header.Get("User-Agent"))
			switch req.URL.String() {
			case "https://v.douyin.com/iOffline1/":
				return makeHTTPResp(http.StatusFound, map[string]string{
					"Location": "https://webcast.amemv.com/douyin/webcast/reflow/7399887766?u_code=abc",
				}, ""), nil
			case "https://webcast.amemv.com/douyin/webcast/reflow/7399887766?u_code=abc":
				// Offline Douyin rooms redirect to the live plaza root, losing room_id on auto-redirect.
				return makeHTTPResp(http.StatusFound, map[string]string{
					"Location": "https://live.douyin.com/",
				}, ""), nil
			case "https://live.douyin.com/":
				return makeHTTPResp(http.StatusOK, nil, "<html>plaza</html>"), nil
			case "https://webcast.amemv.com/webcast/room/reflow/info/?type_id=0&live_id=1&room_id=7399887766&app_id=1128":
				return makeHTTPResp(http.StatusOK, map[string]string{
					"Content-Type": "application/json",
				}, `{"data":{"room":{"owner":{"web_rid":"5566778899","nickname":"下播主播A"}}}}`), nil
			default:
				t.Fatalf("unexpected request url: %s", req.URL.String())
				return nil, nil
			}
		}),
	}

	got, err := ResolveInput(context.Background(), client, "复制打开抖音 https://v.douyin.com/iOffline1/", "")
	if err != nil {
		t.Fatalf("ResolveInput error: %v", err)
	}
	if !got.OK || got.Platform != PlatformDouyin || got.RoomID != "5566778899" {
		t.Fatalf("unexpected resolved input: %+v", got)
	}
	if got.URL != "https://live.douyin.com/5566778899" {
		t.Fatalf("URL = %q", got.URL)
	}
	if got.SuggestedName != "下播主播A" {
		t.Fatalf("SuggestedName = %q, want 下播主播A", got.SuggestedName)
	}
	for i, ua := range seenUAs {
		if ua != MobileUA {
			t.Fatalf("hop %d User-Agent = %q, want MobileUA", i, ua)
		}
	}
}

func TestResolveInputReverseVisitedScanAndDouyuHTMLFallback(t *testing.T) {
	client1 := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://v.douyin.com/iDirectWebRid/":
				return makeHTTPResp(http.StatusFound, map[string]string{
					"Location": "https://live.douyin.com/1029384756",
				}, ""), nil
			case "https://live.douyin.com/1029384756":
				return makeHTTPResp(http.StatusFound, map[string]string{
					"Location": "https://live.douyin.com/",
				}, ""), nil
			case "https://live.douyin.com/":
				return makeHTTPResp(http.StatusOK, nil, "<html>plaza</html>"), nil
			default:
				t.Fatalf("unexpected url: %s", req.URL.String())
				return nil, nil
			}
		}),
	}
	got1, err := ResolveInput(context.Background(), client1, "【小王】 https://v.douyin.com/iDirectWebRid/", "")
	if err != nil {
		t.Fatalf("ResolveInput 1 error: %v", err)
	}
	if !got1.OK || got1.Platform != PlatformDouyin || got1.RoomID != "1029384756" || got1.SuggestedName != "小王" {
		t.Fatalf("unexpected got1: %+v", got1)
	}

	client2 := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://c.douyu.com/s/xyz":
				return makeHTTPResp(http.StatusFound, map[string]string{
					"Location": "https://www.douyu.com/topic/worlds",
				}, ""), nil
			case "https://www.douyu.com/topic/worlds":
				return makeHTTPResp(http.StatusOK, nil, `<script>var $ROOM = {}; $ROOM.room_id = 288016;</script>`), nil
			default:
				t.Fatalf("unexpected url: %s", req.URL.String())
				return nil, nil
			}
		}),
	}
	got2, err := ResolveInput(context.Background(), client2, "https://c.douyu.com/s/xyz", "")
	if err != nil {
		t.Fatalf("ResolveInput 2 error: %v", err)
	}
	if !got2.OK || got2.Platform != PlatformDouyu || got2.RoomID != "288016" {
		t.Fatalf("unexpected got2: %+v", got2)
	}

	_, err = ResolveInput(context.Background(), client2, "288016", "")
	if !errors.Is(err, ErrNeedsPlatform) {
		t.Fatalf("expected ErrNeedsPlatform, got %v", err)
	}
}

func TestResolveInputEightHopCap(t *testing.T) {
	hops := 0
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			hops++
			return makeHTTPResp(http.StatusFound, map[string]string{
				"Location": "https://b23.tv/loop",
			}, ""), nil
		}),
	}
	_, _ = ResolveInput(context.Background(), client, "https://b23.tv/start", "")
	if hops != maxShortLinkHops {
		t.Fatalf("hops = %d, want %d", hops, maxShortLinkHops)
	}
}

func TestParseInputStreamerKeywordsAreNotBareRoomIDs(t *testing.T) {
	for _, kw := range []string{"ishowspeed", "IShowSpeed", "faker", "uzi", "LOL", "abcdefghijk", "youtube live"} {
		if IsDirectLinkOrCommand(kw) {
			t.Errorf("unexpected direct link or command %q", kw)
		}
		for _, fb := range []Platform{"", PlatformDouyin, PlatformHuya, PlatformYouTube, PlatformTwitch} {
			got := ParseInput(kw, fb)
			if got.OK || got.NeedsPlatform {
				t.Fatalf("ParseInput(%q, %q) = %+v, want plain search keyword (OK=false, NeedsPlatform=false)", kw, fb, got)
			}
		}
	}
	num := ParseInput("660000", "")
	if num.OK || !num.NeedsPlatform || num.RoomID != "660000" {
		t.Fatalf("ParseInput(660000) = %+v, want numeric bare room NeedsPlatform=true", num)
	}
	cmd := ParseInput("hy:dank1ng", "")
	if !cmd.OK || cmd.Platform != PlatformHuya || cmd.RoomID != "dank1ng" {
		t.Fatalf("ParseInput(hy:dank1ng) = %+v, want Huya dank1ng", cmd)
	}
}

func TestParseInputTwitch(t *testing.T) {
	cases := []struct {
		raw      string
		wantPlat Platform
		wantRoom string
	}{
		{"https://www.twitch.tv/Shroud", PlatformTwitch, "shroud"},
		{"twitch.tv/xqc/videos", PlatformTwitch, "xqc"},
		{"https://m.twitch.tv/pokimane", PlatformTwitch, "pokimane"},
		{"https://www.twitch.tv/popout/kai_cenat/chat?popout=", PlatformTwitch, "kai_cenat"},
		{"https://player.twitch.tv/?channel=Esl_CSGO&parent=x", PlatformTwitch, "esl_csgo"},
		{"快来看 https://www.twitch.tv/lirik 直播", PlatformTwitch, "lirik"},
		{"twitch:Shroud", PlatformTwitch, "shroud"},
		{"tw summit1g", PlatformTwitch, "summit1g"},
		// Site pages and clips are no channel: they stay web pages.
		{"https://www.twitch.tv/directory/category/just-chatting", PlatformWeb, ""},
		{"https://www.twitch.tv/videos/2345678901", PlatformWeb, ""},
		{"https://clips.twitch.tv/FunnyClipSlug", PlatformWeb, ""},
		{"https://www.twitch.tv/", PlatformWeb, ""},
	}
	for _, tc := range cases {
		p := ParseInput(tc.raw, "")
		if !p.OK || p.Platform != tc.wantPlat {
			t.Errorf("ParseInput(%q) = %+v, want %s", tc.raw, p, tc.wantPlat)
			continue
		}
		if tc.wantPlat == PlatformTwitch && (p.RoomID != tc.wantRoom || p.URL != "https://www.twitch.tv/"+tc.wantRoom) {
			t.Errorf("ParseInput(%q) room %q url %q, want %q", tc.raw, p.RoomID, p.URL, tc.wantRoom)
		}
	}
	if !IsDirectLinkOrCommand("twitch:shroud") || !IsLivePlatform(PlatformTwitch) {
		t.Error("twitch: commands and the platform are live")
	}
	// A plain name stays a keyword: search finds the channel (its exact login first).
	if p := ParseInput("shroud", ""); p.OK {
		t.Errorf("plain keyword parsed as %+v", p)
	}
}

func TestParseYouTubeLinks(t *testing.T) {
	const video = "XyZ_12-aBcD"
	const channel = "UCabcdefghijklmnopqrstuv"
	for _, tc := range []struct {
		raw      string
		platform Platform
		room     string
		video    string
		url      string
	}{
		{"https://www.youtube.com/watch?si=abc&v=" + video + "&t=30", PlatformYouTube, video, video, "https://www.youtube.com/watch?v=" + video},
		{"https://m.youtube.com/live/" + video + "?feature=share", PlatformYouTube, video, video, "https://www.youtube.com/watch?v=" + video},
		{"快来看 youtu.be/" + video + "，开播啦", PlatformYouTube, video, video, "https://www.youtube.com/watch?v=" + video},
		{"yt:" + video, PlatformYouTube, video, video, "https://www.youtube.com/watch?v=" + video},
		{"youtube.com/channel/" + channel + "/live/", PlatformYouTube, channel, "", "https://www.youtube.com/channel/" + channel + "/live"},
		{"https://youtube.com/channel/" + channel, PlatformYouTube, channel, "", "https://www.youtube.com/channel/" + channel + "/live"},
		{"YouTube：" + channel, PlatformYouTube, channel, "", "https://www.youtube.com/channel/" + channel + "/live"},
		{"https://www.youtube.com/@Test.Name/live?x=123", PlatformYouTube, "@Test.Name", "", "https://www.youtube.com/@Test.Name/live"},
		{"youtube.com/@Test.Name", PlatformYouTube, "@Test.Name", "", "https://www.youtube.com/@Test.Name/live"},
		{"yt:@中文", PlatformYouTube, "@中文", "", "https://www.youtube.com/@%E4%B8%AD%E6%96%87/live"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			if !IsDirectLinkOrCommand(tc.raw) {
				t.Fatal("not recognized as a direct link or command")
			}
			got := ParseInput(tc.raw, PlatformDouyin)
			if !got.OK || got.Platform != tc.platform || got.RoomID != tc.room || got.VideoID != tc.video || got.URL != tc.url {
				t.Fatalf("unexpected input %+v", got)
			}
			if again := ParseInput(got.URL, ""); again != got {
				t.Errorf("canonical URL changed parsed input to %+v", again)
			}
		})
	}
	if got := ParseInput("【主播】 https://youtube.com/@SomeBody/live", ""); got.SuggestedName != "主播" || got.RoomID != "@SomeBody" {
		t.Fatalf("share title lost: %+v", got)
	}
	for _, raw := range []string{"https://youtube.com/watch?v=" + video, "youtu.be/" + video} {
		if got := ParseInput(raw, PlatformWeb); !got.OK || got.Platform != PlatformWeb || got.VideoID != "" {
			t.Fatalf("explicit web override lost: %+v", got)
		}
	}
	for _, raw := range []string{channel, "@Test.Name"} {
		if got := ParseInput(raw, PlatformYouTube); !got.OK || got.Platform != PlatformYouTube || got.RoomID != raw {
			t.Errorf("explicit YouTube channel %q = %+v", raw, got)
		}
	}
}

func TestYouTubeNonRoomLinksAndLookalikesStayWeb(t *testing.T) {
	for _, raw := range []string{
		"https://youtube.com/", "https://youtube.com/shorts/abcdefghijk", "youtube.com/embed/abcdefghijk",
		"youtube.com/watch?v=abcdefghij", "youtube.com/watch?v=abcdefghijkl", "youtube.com/watch?v=@handle",
		"youtube.com/live/abcdefghijk/more", "youtube.com/channel/abcdefghijk", "youtube.com/channel/UCshort/live",
		"youtube.com/@name/videos", "youtube.com/@name/streams", "youtube.com/@bad%2Flive", "youtu.be/abcdefghijk/extra",
		"https://tv.youtube.com/watch?v=abcdefghijk", "https://music.youtube.com/watch?v=abcdefghijk",
		"https://notyoutube.com/watch?v=abcdefghijk", "notyoutube.com/@name", "youtube.com.example.com/@name",
		"https://youtu.be.example.com/abcdefghijk", "https://youtube.com@example.org/@name",
	} {
		if got := ParseInput(raw, ""); !got.OK || got.Platform != PlatformWeb || got.VideoID != "" {
			t.Errorf("ParseInput(%q) = %+v, want web", raw, got)
		}
	}
	for _, raw := range []string{"yt:short", "youtube:@"} {
		if got := ParseInput(raw, ""); got.OK || got.NeedsShortResolve {
			t.Errorf("invalid command %q parsed as %+v", raw, got)
		}
	}
}
