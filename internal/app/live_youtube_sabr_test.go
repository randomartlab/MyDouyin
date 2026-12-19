package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	livepkg "douyin/internal/live"
	"douyin/internal/media"
	"douyin/internal/yt"
)

type liveSABRTestService struct {
	*stubYTService
	ws      *yt.WatchSession
	reloads int
}

func (s *liveSABRTestService) LiveWatch(ctx context.Context, id string) (*yt.WatchSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.reloads++
	return s.ws, nil
}

func liveSABRTestSession(tv bool) *yt.WatchSession {
	return &yt.WatchSession{VideoID: "live0000001", IsLive: true, LiveTV: tv,
		ClientVersion: "test-version", ServerABRURL: "https://rr1.googlevideo.com/sabr?n=original", UstreamerConfig: []byte{1},
		Formats: []yt.Format{
			{Itag: 137, IsVideo: true, MimeType: "video/mp4", Codecs: "avc1", Height: 1080},
			{Itag: 136, IsVideo: true, MimeType: "video/mp4", Codecs: "avc1", Height: 720},
			{Itag: 135, IsVideo: true, MimeType: "video/mp4", Codecs: "avc1", Height: 480},
			{Itag: 248, IsVideo: true, MimeType: "video/webm", Codecs: "vp9", Height: 2160},
			{Itag: 140, IsAudio: true, MimeType: "audio/mp4", Codecs: "mp4a.40.2"},
		},
	}
}

type liveSigningPage struct{}

func (*liveSigningPage) EvalContext(ctx context.Context, _ string) (any, error) {
	return `{"ok":true,"n":"solved"}`, ctx.Err()
}

func TestMyLiveConcurrentSABRSigning(t *testing.T) {
	a := newYTReadyTestApp(t)
	page := &liveSigningPage{}
	const js = "https://www.youtube.com/s/player/test/base.js"
	a.ytWeb.v = &ytSigningView{Page: func() ytSigningPage { return page }, Destroy: func() {}}
	a.ytWeb.lastPage, a.ytWeb.pageReady, a.ytWeb.loadedJSURL = page, true, js
	var wg sync.WaitGroup
	for _, id := range []string{"live0000001", "live0000002", "live0000003", "live0000004"} {
		wg.Go(func() {
			ws := liveSABRTestSession(true)
			ws.VideoID, ws.PlayerJSURL = id, js
			svc := &liveSABRTestService{stubYTService: &stubYTService{}, ws: ws}
			opts, err := a.liveYouTubeSABROptions(t.Context(), svc, ws, "auto")
			if err != nil {
				t.Error(err)
				return
			}
			if n, err := opts.SABR.OnSolveN(t.Context(), "original"); err != nil || n != "solved" {
				t.Errorf("signing %s: %q %v", id, n, err)
			}
			if _, err := opts.SABR.OnReload(t.Context(), ""); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestMyLiveYouTubeSABROptionsAndReload(t *testing.T) {
	for _, tv := range []bool{false, true} {
		ws := liveSABRTestSession(tv)
		svc := &liveSABRTestService{stubYTService: &stubYTService{watchFn: func(context.Context, string) (*yt.WatchSession, error) {
			t.Fatal("ordinary Watch used")
			return nil, nil
		}}, ws: ws}
		a := &app{prepareYTSABR: func(ctx context.Context, _ yt.Service, got *yt.WatchSession) (string, []byte, error) {
			return got.ServerABRURL, []byte("web-po"), ctx.Err()
		}}
		opts, err := a.liveYouTubeSABROptions(t.Context(), svc, ws, "auto")
		if err != nil {
			t.Fatal(err)
		}
		if opts.Headers["Origin"] != "https://www.youtube.com" {
			t.Fatal("live source lost the service's media request headers")
		}
		s := opts.SABR
		if !s.Live || s.Video.Itag != 137 || s.Audio == nil || s.Audio.Itag != 140 || s.ClientVersion != ws.ClientVersion {
			t.Fatal("live source identity/formats lost")
		}
		if tv && (s.ClientNameID != 7 || s.OnMintPo != nil || len(s.PoToken) != 0) {
			t.Fatal("TV source carries WEB identity/token")
		}
		if !tv && (s.ClientNameID != 1 || s.OnMintPo == nil || string(s.PoToken) != "web-po") {
			t.Fatal("WEB preparation lost")
		}
		r, err := s.OnReload(t.Context(), "")
		if err != nil || svc.reloads != 1 || r.StreamingURL != ws.ServerABRURL || (tv && len(r.PoToken) != 0) {
			t.Fatal("live reload failed")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := s.OnReload(ctx, ""); !errors.Is(err, context.Canceled) {
			t.Fatal("reload ignored cancellation")
		}
		for _, change := range []func(*yt.WatchSession){
			func(s *yt.WatchSession) { s.ServerABRURL = "https://outside.example/sabr" },
			func(s *yt.WatchSession) { s.ServerABRURL = "http://rr1.googlevideo.com/sabr" },
			func(s *yt.WatchSession) { s.UstreamerConfig = nil },
			func(s *yt.WatchSession) { s.Formats = s.Formats[1:] },
			func(s *yt.WatchSession) { s.Formats = s.Formats[:3] },
		} {
			next := *ws
			change(&next)
			svc.ws = &next
			if _, err := s.OnReload(t.Context(), ""); err == nil {
				t.Fatal("accepted incompatible or untrusted reload")
			}
		}
		replay := *ws
		replay.IsLive = false
		svc.ws = &replay
		if _, err := s.OnReload(t.Context(), ""); err == nil {
			t.Fatal("a replay replaced the selected live broadcast")
		}
		other := *ws
		other.VideoID = "other000001"
		svc.ws = &other
		if _, err := s.OnReload(t.Context(), ""); err == nil {
			t.Fatal("reload switched broadcasts")
		}
	}
}

func TestMyLiveYouTubeSABRCandidates(t *testing.T) {
	p := livepkg.StreamPlan{Platform: livepkg.PlatformYouTube, HlsURL: "https://example.test/live.m3u8", DesktopSource: liveSABRTestSession(true)}
	c := buildLiveStreamCandidates(p, 0, false)
	if len(c) != 2 || c[0].proto != "HLS" || c[1].proto != "SABR" || c[1].stage != 3 {
		t.Fatal("SABR must follow HLS")
	}
	p.HlsURL = ""
	if c := buildLiveStreamCandidates(p, 3, false); len(c) != 1 || c[0].proto != "SABR" {
		t.Fatal("SABR-only cached retry missing")
	}
	if c := buildLiveStreamCandidates(p, 4, false); len(c) != 0 {
		t.Fatal("exhausted SABR retried")
	}
	if strings.Contains(liveYouTubeError(errLiveNativePlayback), "HLS") {
		t.Fatal("native failure misreported as missing HLS")
	}
}

func TestMyLiveYouTubeManualQualitySelectsExactVideo(t *testing.T) {
	ws := liveSABRTestSession(true)
	svc := &liveSABRTestService{stubYTService: &stubYTService{}, ws: ws}
	a := &app{prepareYTSABR: func(_ context.Context, _ yt.Service, ws *yt.WatchSession) (string, []byte, error) {
		return ws.ServerABRURL, nil, nil
	}}
	for _, tc := range []struct {
		quality string
		itag    int
	}{{"auto", 137}, {"itag:137", 137}, {"itag:136", 136}, {"itag:135", 135}} {
		opts, err := a.liveYouTubeSABROptions(t.Context(), svc, ws, tc.quality)
		if err != nil || opts.SABR.Video.Itag != tc.itag || opts.SABR.Audio.Itag != 140 {
			t.Fatalf("quality %s selected wrong tracks: %v", tc.quality, err)
		}
		if _, err := opts.SABR.OnReload(t.Context(), ""); err != nil || opts.SABR.Video.Itag != tc.itag {
			t.Fatal("reload lost selected video quality")
		}
	}
	if _, err := a.liveYouTubeSABROptions(t.Context(), svc, ws, "itag:248"); err == nil {
		t.Fatal("unsupported manual quality silently changed resolution")
	}
}

func TestMyLiveYouTubeQualityChangeReopensAndClosesPreviousStream(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	a.ensureYT()
	a.prepareYTSABR = func(_ context.Context, _ yt.Service, ws *yt.WatchSession) (string, []byte, error) {
		return ws.ServerABRURL, nil, nil
	}
	key := "youtube:UC1234567890123456789012"
	plan := livepkg.StreamPlan{Platform: livepkg.PlatformYouTube, State: livepkg.StateLive, DesktopSource: liveSABRTestSession(true)}
	var opened []*fakeLiveVideoPlayer
	var itags []int
	a.openLiveStream = func(_ context.Context, _ string, opts media.StreamOptions, _ bool) (players, error) {
		itags = append(itags, opts.SABR.Video.Itag)
		p := &fakeLiveVideoPlayer{}
		opened = append(opened, p)
		return players{vp: p}, nil
	}
	for i, q := range []livepkg.Quality{{ID: "auto", Label: "自动", Active: true}, {ID: "itag:136", Label: "720p", Active: true}, {ID: "itag:135", Label: "480p", Active: true}, {ID: "auto", Label: "自动", Active: true}} {
		plan.Qualities = []livepkg.Quality{q}
		env.backend.plans[key] = plan
		if i == 0 {
			a.liveOpenVideoInSlot(0, liveChanDrag{Platform: livepkg.PlatformYouTube, RoomID: "UC1234567890123456789012", VideoID: "live0000001"})
		} else {
			a.livePickQualityForCell(a.ml.cells[0], q)
		}
		env.settle()
		if a.ml.cells[0].errMsg != "" || a.ml.cells[0].qualityShown() != q.Label || env.backend.lastRequest.QualityID != a.ml.cells[0].qualityID {
			t.Fatal("quality selection or label lost")
		}
		if i > 0 && !opened[i-1].isClosed() {
			t.Fatal("previous quality stream was not released")
		}
	}
	if len(itags) != 4 || itags[0] != 137 || itags[1] != 136 || itags[2] != 135 || itags[3] != 137 {
		t.Fatalf("opened itags=%v", itags)
	}
}

func TestMyLiveYouTubeSABRFallback(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	a.ensureYT()
	a.prepareYTSABR = func(_ context.Context, _ yt.Service, ws *yt.WatchSession) (string, []byte, error) {
		return ws.ServerABRURL, nil, nil
	}
	ws := liveSABRTestSession(true)
	env.backend.plans["youtube:UC1234567890123456789012"] = livepkg.StreamPlan{Platform: livepkg.PlatformYouTube, State: livepkg.StateLive, HlsURL: "https://example.test/fail.m3u8", DesktopSource: ws}
	var calls int
	a.openLiveStream = func(ctx context.Context, u string, opts media.StreamOptions, _ bool) (players, error) {
		calls++
		if opts.SABR == nil {
			return players{}, errors.New("signed secret native failure")
		}
		return players{vp: &fakeLiveVideoPlayer{}}, nil
	}
	a.liveOpenVideoInSlot(0, liveChanDrag{Platform: livepkg.PlatformYouTube, RoomID: "UC1234567890123456789012", VideoID: ws.VideoID})
	env.settle()
	cell := a.ml.cells[0]
	if calls != 2 || cell.activeProto != "SABR" || cell.errMsg != "" || cell.pl.vp == nil {
		t.Fatalf("fallback failed calls=%d proto=%s error=%s", calls, cell.activeProto, cell.errMsg)
	}
	a.liveTogglePlayForCell(cell)
	if !cell.paused {
		t.Fatal("SABR pause ignored")
	}
	cell.releaseStreamOnly()
	if cell.pl.vp != nil {
		t.Fatal("SABR close retained player")
	}
}
