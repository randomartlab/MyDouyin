package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	livepkg "douyin/internal/live"
	"douyin/internal/media"
	"douyin/internal/yt"
)

func TestMyLiveYouTubePlatformFilterVisibleAndSelectable(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()
	if !env.tt.HasText("YouTube") {
		t.Fatal("MyLive is missing its YouTube platform filter")
	}
	if err := env.tt.Click("YouTube"); err != nil {
		t.Fatal(err)
	}
	env.settle()
	if env.a.ml.platformFilter != livepkg.PlatformYouTube {
		t.Fatalf("YouTube filter selected %q", env.a.ml.platformFilter)
	}
}

type liveHubVideoService struct{ liveService }

func (s liveHubVideoService) ResolveInput(context.Context, string, livepkg.Platform) (livepkg.ParsedInput, error) {
	return livepkg.ParsedInput{OK: true, Platform: livepkg.PlatformYouTube, RoomID: "UC1234567890123456789012", VideoID: "AbC00000001"}, nil
}

func TestMyLiveHubVideoHistoryAndSnapshot(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	env.settle()
	l := a.ml
	for _, id := range []string{"UC123456789012345678901A", "UC123456789012345678901a"} {
		ch, _, err := l.follows.Add(livepkg.Channel{Platform: livepkg.PlatformYouTube, RoomID: id})
		if err != nil {
			t.Fatal(err)
		}
		l.statuses[ch.ID] = livepkg.RoomStatus{Title: "Snapshot"}
	}
	p := newLiveHubProvider(a)
	clear(l.statuses)
	items, err := p.Search(t.Context(), "Snapshot")
	if err != nil || len(items) != 2 {
		t.Fatalf("snapshot or case-sensitive IDs lost: %+v %v", items, err)
	}
	p.svc = liveHubVideoService{p.svc}
	items, err = p.Search(t.Context(), "https://youtu.be/AbC00000001")
	if err != nil || len(items) != 1 || !strings.Contains(items[0].Title, "AbC00000001") {
		t.Fatalf("lookup used the wrong broadcast: %+v %v", items, err)
	}
	a.liveHubOpen(items[0])
	env.settle()
	history, err := p.Recent(t.Context())
	if err != nil || len(history) == 0 || history[0].ID != items[0].ID || env.backend.lastRequest.VideoID != "AbC00000001" {
		t.Fatalf("history or playback lost broadcast: %+v %v", history, err)
	}
	if old, ok := liveDecodeHubID("youtube:UC1234567890123456789012"); !ok || old.VideoID != "" || old.RoomID != "UC1234567890123456789012" {
		t.Fatal("legacy history lost")
	}
}

func TestMyLiveYouTubePinnedBroadcastAndNetwork(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	l := a.ml
	overseas := l.overseasMedia
	if overseas == nil || overseas.Timeout != 0 || overseas == l.overseasClient {
		t.Fatal("HLS must use a dedicated overseas media client without an overall timeout")
	}
	var gotClient *http.Client
	a.openLiveStream = func(_ context.Context, _ string, opts media.StreamOptions, _ bool) (players, error) {
		gotClient = opts.Client
		return players{vp: &fakeLiveVideoPlayer{playing: true}}, nil
	}
	r := liveChanDrag{Platform: livepkg.PlatformYouTube, RoomID: "UC1234567890123456789012", VideoID: "live0000001", Title: "First"}
	a.liveOpenVideoInSlot(0, r)
	env.settle()
	if gotClient != overseas || env.backend.lastRequest.VideoID != r.VideoID || l.cells[0].videoID != r.VideoID {
		t.Fatalf("pinned broadcast or proxy lost: client %p, request %+v", gotClient, env.backend.lastRequest)
	}
	if env.backend.activeDanmakuCount(r.Platform, r.VideoID) != 1 || !l.cells[0].wsOnline {
		t.Fatal("YouTube chat did not connect to the selected broadcast")
	}
	l.chatOpen = true
	env.settle()
	if !env.tt.HasText(tl("等待直播间实时弹幕…")) || env.tt.HasText(tl("正在连接直播弹幕服务器…")) {
		t.Fatal("empty connected YouTube chat still shows a connecting state")
	}
	r2 := r
	r2.VideoID = "live0000002"
	if l.cells[0].matchesBroadcast(r2) || liveSearchKey(livepkg.SearchRoom{Platform: r.Platform, RoomID: r.RoomID, VideoID: r.VideoID}) == liveSearchKey(livepkg.SearchRoom{Platform: r2.Platform, RoomID: r2.RoomID, VideoID: r2.VideoID}) {
		t.Fatal("simultaneous broadcasts were conflated")
	}
	a.liveApplyDrop(liveDropSplitRight, r2)
	env.settle()
	if l.cells[1].videoID != r2.VideoID || l.cells[0].videoID != r.VideoID {
		t.Fatal("drag/drop changed the selected broadcast")
	}
	if env.backend.activeDanmakuCount(r2.Platform, r2.VideoID) != 1 || env.backend.activeDanmakuCount(r.Platform, r.VideoID) != 1 {
		t.Fatal("simultaneous broadcasts did not keep independent video chat receivers")
	}
	if got := l.cells[0].liveWatchURL(); !strings.HasSuffix(got, "v="+r.VideoID) {
		// The stub's RealRoomID is the channel; it must not shadow a valid VideoID.
		t.Fatalf("watch URL = %s", got)
	}
}

func TestMyLiveYouTubeSignedURLNotDisplayed(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	a.openLiveStream = func(context.Context, string, media.StreamOptions, bool) (players, error) {
		return players{}, errors.New("GET https://cdn.example.test/live?token=secret: failed")
	}
	a.liveOpenVideoInSlot(0, liveChanDrag{Platform: livepkg.PlatformYouTube, RoomID: "UC1234567890123456789012", VideoID: "live0000001"})
	env.settle()
	cell := a.ml.cells[0]
	if cell.errMsg == "" || strings.Contains(cell.errMsg, "secret") || strings.Contains(cell.errMsg, "cdn.example") {
		t.Fatalf("unsafe player error: %q", cell.errMsg)
	}
	if !env.tt.HasText(tl("在浏览器中观看")) {
		t.Fatal("no browser fallback")
	}
	if liveYouTubeError(context.DeadlineExceeded) == context.DeadlineExceeded.Error() {
		t.Fatal("missing timeout guidance")
	}
	if strings.Contains(liveYouTubeError(errors.New("https://cdn.test?token=secret")), "secret") {
		t.Fatal("unknown YouTube errors expose request data")
	}
}

type restrictedYouTubeResolver struct{ liveService }

func (r restrictedYouTubeResolver) ResolveInput(_ context.Context, raw string, fallback livepkg.Platform) (livepkg.ParsedInput, error) {
	return livepkg.ParseInput(raw, fallback), livepkg.ErrExternalPlayback
}

func TestMyLiveRestrictedYouTubeInputHasBrowserFallback(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	l := a.ml
	l.svc = restrictedYouTubeResolver{l.svc}
	count := len(l.follows.List())
	l.rawInput = "https://youtu.be/live0000001"
	a.liveSubmitInput()
	env.settle()
	if l.inputBrowserURL != "https://www.youtube.com/watch?v=live0000001" || !env.tt.HasText(tl("在浏览器中观看")) {
		t.Fatalf("restricted input has no browser action: %q, %v", l.inputBrowserURL, env.tt.Texts())
	}
	if len(l.follows.List()) != count || a.livePlaying() {
		t.Fatal("restricted video was followed without resolving a stable channel")
	}
	l.rawInput = "huya:660000"
	a.liveSubmitInput()
	env.settle()
	if l.inputBrowserURL != "" {
		t.Fatal("new input retained an old YouTube browser target")
	}
}

func TestMyLiveYouTubeInputUsesSharedAccountForPlaybackGuidance(t *testing.T) {
	svc := &stubYTService{watchFn: func(_ context.Context, id string) (*yt.WatchSession, error) {
		return &yt.WatchSession{VideoID: id, NeedSignIn: true}, nil
	}}
	env := newLiveAccountEnv(t, svc)
	a, l := env.a, env.a.ml
	l.svc = l.hub // use the real input parser and YouTube provider
	const link = "https://www.youtube.com/watch?v=live0000001"
	l.rawInput = link
	a.liveSubmitInput()
	env.settle()
	if l.inputBrowserURL != link || !strings.Contains(l.inputHint, "网页登录验证") {
		t.Fatalf("missing signed-out guidance: %q", l.inputHint)
	}
	svc.mu.Lock()
	svc.hasSession = true
	svc.mu.Unlock()
	a.liveReloadPlatformCells(livepkg.PlatformYouTube)
	env.settle()
	if l.inputHint != "账号状态已更新，请重新解析直播链接" || l.rawInput != link {
		t.Fatalf("stale sign-in request after authorization: %q", l.inputHint)
	}
	if err := env.tt.Click(tl("重新解析")); err != nil {
		t.Fatal(err)
	}
	env.settle()
	if !strings.Contains(l.inputHint, "账号已授权") || strings.Contains(l.inputHint, "请登录") || l.inputBrowserURL != link || !env.tt.HasText(tl("在浏览器中观看")) || !a.livePlatformLoggedIn(l, livepkg.PlatformYouTube) {
		t.Fatalf("verification was confused with account sign-in: %q, %q", l.inputHint, l.inputBrowserURL)
	}
}

func TestLiveOverseasCoverDomains(t *testing.T) {
	for _, host := range []string{"i.ytimg.com", "ytimg.com", "yt3.ggpht.com", "YouTube.com"} {
		if !liveOverseasImage(host) {
			t.Errorf("overseas image routed domestically: %s", host)
		}
	}
	for _, host := range []string{"ytimg.com.evil.test", "evilggpht.com", "www.huya.com", "i0.hdslb.com", ""} {
		if liveOverseasImage(host) {
			t.Errorf("unrelated image routed overseas: %s", host)
		}
	}
}

func TestMyLiveYouTubeDelayKeysPreserveChannelCase(t *testing.T) {
	const upperID = "UCAbcdefghijklmnopqrstuv"
	const lowerID = "UCabcdefghijklmnopqrstuv"
	upperKey := liveRoomDelayKey(livepkg.PlatformYouTube, upperID)
	lowerKey := liveRoomDelayKey(livepkg.PlatformYouTube, lowerID)
	if upperKey == lowerKey {
		t.Fatalf("different YouTube channels share delay key %q", upperKey)
	}
	got := normalizeLiveRoomDelays(map[string]int{
		" YouTube:" + upperID + " ": 3,
		"youtube:" + lowerID:        7,
	})
	if len(got) != 2 || got[upperKey] != 3 || got[lowerKey] != 7 {
		t.Fatalf("normalization merged YouTube channel delays: %#v", got)
	}
}

func TestMyLiveYouTubeIndependentBroadcastsShareChannelIdentity(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	r := liveChanDrag{Platform: livepkg.PlatformYouTube, RoomID: "UC1234567890123456789012", VideoID: "live0000001"}
	w1 := a.liveOpenVideoInWindow(r)
	r.VideoID = "live0000002"
	w2 := a.liveOpenVideoInWindow(r)
	env.settle()
	if w1 == w2 || len(a.ml.windows) != 2 {
		t.Fatal("different live broadcasts reused the same independent window")
	}
	if !a.ml.isChannelPlaying(livepkg.Channel{Platform: r.Platform, RoomID: r.RoomID}) || a.ml.findBroadcastWindow(r) != w2 {
		t.Fatal("channel follow identity was confused with selected broadcast identity")
	}
}
