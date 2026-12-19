package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/media"
	"douyin/internal/rr"
	"douyin/internal/tvbox"
	"douyin/internal/yt"
)

// #185: 红果's 外部播放 hands the episode to mpv where the built-in player got
// to, with the options 设置 holds (filled in by a preset),
// through the loopback proxy that decrypts it, and pauses the built-in one.
func TestHGHandoffOpensTheEpisodeInMpv(t *testing.T) {
	t.Parallel()
	const keyHex = "00112233445566778899aabbccddeeff"
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Protected: true, KeyHex: keyHex, Duration: 120 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "1080p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 1080}},
			}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 120*time.Second)
	var (
		lmu      sync.Mutex
		exposed  media.StreamOptions
		source   string
		launched []string
	)
	a.exposeStream = func(_ context.Context, src string, opts media.StreamOptions, vod bool) (string, func(), error) {
		lmu.Lock()
		defer lmu.Unlock()
		source, exposed = src, opts
		return "http://127.0.0.1:5000/s/tok/stream.mp4", func() {}, nil
	}
	a.launchExternalPlayer = func(p tvbox.ExternalPlayer, u, title string, _ map[string]string) error {
		_, args, err := tvbox.BuildExternalPlayerArgs(p, u, title, nil)
		lmu.Lock()
		defer lmu.Unlock()
		launched = args
		return err
	}
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "mpv", Name: "mpv", Path: "/usr/bin/mpv"}}, true

	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-x", Title: "漫剧", EpisodeCount: 1}, []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: 120 * time.Second},
	}, 0)
	waitUntil(t, a, tt, "episode playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	mu.Lock()
	builtIn := (*opened)[0].player
	mu.Unlock()
	builtIn.setPos(65 * time.Second)

	// 设置 → 播放与弹幕 holds the unified 外部播放器 and its collapsible 4K 超分 / 插帧 presets (#201):
	// the first preset (RTX 超分 on Windows, Anime4K elsewhere) fills 启动参数,
	// which the settings keep.
	a.openSettings(settingsWatch)
	tt.Frame()
	if !tt.HasText("外部播放器") {
		t.Fatalf("设置 → 播放与弹幕 has no 外部播放器: %q", tt.Texts())
	}
	if err := tt.Click("外部播放器高级选项（4K 超分 / 插帧）"); err != nil {
		t.Fatalf("expand external player advanced: %v; %q", err, tt.Texts())
	}
	tt.Frame()
	shot(t, tt, "ext-settings.png")
	rtx := extPresets(runtime.GOOS)[0]
	if err := tt.Click("填入"); err != nil {
		t.Fatalf("no preset to fill in: %v; %q", err, tt.Texts())
	}
	tt.Frame()
	if a.ext.args != rtx.args || a.current().ExtPlayerArgs != rtx.args {
		t.Fatalf("启动参数 %q, kept %q; want %q", a.ext.args, a.current().ExtPlayerArgs, rtx.args)
	}
	a.settingsOpen = false
	tt.Move(400, 400)
	tt.Frame()

	shot(t, tt, "ext-bar.png")
	if err := tt.Click("用 mpv 打开"); err != nil {
		t.Fatalf("外部播放: %v; %q", err, tt.Texts())
	}
	waitUntil(t, a, tt, "mpv launched", func() bool {
		lmu.Lock()
		defer lmu.Unlock()
		return launched != nil
	})
	want := append([]string{"--start=65"}, splitArgs(rtx.args)...)
	want = append(want, "--force-media-title=漫剧 第1集", "--", "http://127.0.0.1:5000/s/tok/stream.mp4")
	key, _ := hex.DecodeString(keyHex)
	lmu.Lock()
	defer lmu.Unlock()
	if !slices.Equal(launched, want) {
		t.Fatalf("mpv started with %q\nwant %q", launched, want)
	}
	if source != "https://cdn.example/ep-1.mp4" || !bytes.Equal(exposed.DecryptKey, key) {
		t.Fatalf("proxied %q with key %x", source, exposed.DecryptKey)
	}
	if !a.hg.player.paused || builtIn.Playing() {
		t.Fatal("the built-in player plays on beside mpv")
	}
}

func TestHGHandoffSeries(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.URL.Path)
	}))
	defer origin.Close()
	svc := &playerStubHGService{resolveFn: func(_ context.Context, id string) (hg.Playback, error) {
		return hg.Playback{EpisodeID: id, Duration: time.Minute, Streams: []hg.Stream{{URL: origin.URL + "/" + id + ".mp4", Codec: "h264"}}}, nil
	}}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, time.Minute)
	a.switchMode(modeHongguo)
	tt.Frame()
	eps := make([]hg.Episode, 100)
	for i := range eps {
		eps[i] = hg.Episode{ID: fmt.Sprint(i + 1), Index: i + 1, Duration: time.Minute}
	}
	a.hgOpenPlayer(hg.Series{ID: "series", Title: "漫剧", EpisodeCount: len(eps)}, eps, 41)
	waitUntil(t, a, tt, "episode 42", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading })
	mu.Lock()
	(*opened)[0].player.setPos(12 * time.Second)
	mu.Unlock()
	a.exposeStream = func(_ context.Context, src string, _ media.StreamOptions, _ bool) (string, func(), error) {
		return src, func() {}, nil
	}
	var args []string
	a.launchExternalPlayer = func(p tvbox.ExternalPlayer, u, title string, _ map[string]string) error {
		var err error
		_, args, err = tvbox.BuildExternalPlayerArgs(p, u, title, nil)
		return err
	}
	launch := func(kind string) {
		a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: kind, Name: kind, Path: kind}}, true
		a.hgHandoff()
		waitUntil(t, a, tt, "series opened", func() bool { return !a.ext.handing })
	}
	defer func() {
		if a.ext.release != nil {
			a.ext.release()
		}
	}()
	get := func(u string, code int) string {
		t.Helper()
		res, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != code {
			t.Fatalf("status %d, want %d, err %v", res.StatusCode, code, err)
		}
		return string(b)
	}
	launch("mpv")
	var urls []string
	for _, arg := range args {
		if u, ok := strings.CutPrefix(arg, "--playlist="); ok {
			for line := range strings.Lines(get(u, 200)) {
				if strings.HasPrefix(line, "http://") {
					urls = append(urls, strings.TrimSpace(line))
				}
			}
		} else if strings.HasPrefix(arg, "http://") {
			urls = append(urls, arg)
		}
	}
	if len(urls) != 100 || !slices.Contains(args, "--playlist-start=41") || !slices.Contains(args, "--start=12") {
		t.Fatalf("mpv got %d entries, expected 100 starting at episode 42, 12s", len(urls))
	}
	if svc.resolveCount("100") != 0 || svc.totalResolves() > 2 {
		t.Fatal("resolved future episodes before playback")
	}
	if get(urls[41], 200) != "/42.mp4" || get(urls[42], 200) != "/43.mp4" || get(urls[99], 200) != "/100.mp4" {
		t.Fatal("wrong episode in external queue")
	}
	if get(urls[99], 200) != "/100.mp4" || svc.resolveCount("100") != 1 {
		t.Fatal("a repeated request should reuse the episode stream")
	}
	launch("vlc")
	get(urls[42], 404)
	list := get(args[len(args)-1], 200)
	if !strings.HasPrefix(list, "#EXTM3U") || strings.Count(list, "#EXTINF:") != 59 || !strings.Contains(list, "漫剧 第42集") || strings.Count(list, "#EXTVLCOPT:start-time=12") != 1 {
		t.Fatal("expected VLC playlist from episode 42 to 100 with one resume point")
	}
}

func TestSplitArgsKeepsQuotes(t *testing.T) {
	got := splitArgs(`--glsl-shaders-append="~~/shaders/a b.glsl"  --fs`)
	if want := []string{"--glsl-shaders-append=~~/shaders/a b.glsl", "--fs"}; !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
	if !strings.Contains(extPresets("darwin")[1].args, "/tmp/mpvsocket") {
		t.Fatal("SVP on macOS listens at /tmp/mpvsocket")
	}
}

// handoffs records what 外部播放 exposes and launches: each stream's source,
// options and whether it is on demand, mpv's command line, and whether its
// loopback route was let go.
type handoffs struct {
	mu    sync.Mutex
	calls []handoffCall
}

type handoffCall struct {
	src      string
	opts     media.StreamOptions
	vod      bool
	args     []string
	released bool
}

func recordHandoffs(a *app) *handoffs {
	h := &handoffs{}
	a.exposeStream = func(_ context.Context, src string, opts media.StreamOptions, vod bool) (string, func(), error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		i := len(h.calls)
		h.calls = append(h.calls, handoffCall{src: src, opts: opts, vod: vod})
		return fmt.Sprintf("http://127.0.0.1:5000/s/tok%d/stream.m3u8", i), func() {
			h.mu.Lock()
			h.calls[i].released = true
			h.mu.Unlock()
		}, nil
	}
	a.launchExternalPlayer = func(p tvbox.ExternalPlayer, u, title string, _ map[string]string) error {
		_, args, err := tvbox.BuildExternalPlayerArgs(p, u, title, nil)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.calls[len(h.calls)-1].args = args
		return err
	}
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "mpv", Name: "mpv", Path: "/usr/bin/mpv"}}, true
	return h
}

// click presses 外部播放 on the bar and waits for mpv to start: the n-th
// handoff, as it was made.
func (h *handoffs) click(t *testing.T, a *app, tt *ui.Tester, n int) handoffCall {
	t.Helper()
	tt.Move(500, 400)
	tt.Advance(300 * time.Millisecond) // the controls fade in
	tt.Frame()
	tt.Frame()
	if err := tt.Click("用 mpv 打开"); err != nil {
		t.Fatalf("外部播放: %v; %q", err, tt.Texts())
	}
	waitUntil(t, a, tt, "mpv launched and its route kept, the one before let go", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.calls) == n && h.calls[n-1].args != nil && a.ext.release != nil && (n == 1 || h.calls[n-2].released)
	})
	return h.call(n - 1)
}

func (h *handoffs) call(i int) handoffCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls[i]
}

func wantMpv(t *testing.T, got []string, start, title, u string) {
	t.Helper()
	var want []string
	if start != "" {
		want = append(want, "--start="+start)
	}
	want = append(want, "--force-media-title="+title, "--", u)
	if !slices.Equal(got, want) {
		t.Fatalf("mpv started with %q\nwant %q", got, want)
	}
}

// #201: B 站's 外部播放 hands mpv the DASH tracks the built-in player plays,
// with B 站's Referer, from where it got to, and pauses it; handing over
// again lets the first loopback route go.
func TestBiliHandoffHandsTheDASHTracksFromWhereItPlays(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{loggedIn: true}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		return bili.VideoDetail{
			Video: bili.Video{AID: 200, BVID: bvid, CID: 2001, Title: "4K 测试片", Duration: 3 * time.Minute},
			Pages: []bili.Page{{CID: 2001, Index: 1, Part: "正片", Duration: 3 * time.Minute}},
		}, nil
	}
	svc.playURLFn = func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
		return bili.Playback{
			BVID: bvid, CID: cid, Quality: 80, QualityLabel: "1080P", URL: "https://upos.bilivideo.com/v1080.m4s", Duration: 3 * time.Minute,
			DASH: &bili.DASHStream{
				Video: bili.DASHMedia{ID: 80, URLs: []string{"https://upos.bilivideo.com/v1080.m4s", "https://bak.bilivideo.com/v1080.m4s"}, InitRange: "0-983", IndexRange: "984-1527", Codecs: "avc1.640032", Width: 1920, Height: 1080},
				Audio: &bili.DASHMedia{ID: 30280, URLs: []string{"https://upos.bilivideo.com/a192.m4s"}, InitRange: "0-600", IndexRange: "601-900", Codecs: "mp4a.40.2"},
			},
			MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
		}, nil
	}
	a, tt, opened := newBiliTestApp(t, svc)
	h := recordHandoffs(a)
	a.switchMode(modeBili)
	a.biliOpenVideo(bili.Video{AID: 200, BVID: "BV1dash000001", CID: 2001, Title: "4K 测试片"})
	waitUntil(t, a, tt, "video playing", func() bool { return a.bili.player != nil && a.bili.player.pl.vp != nil && !a.bili.player.loading })
	builtIn := opened.at(0)
	builtIn.setPos(95 * time.Second)
	extFits(t, tt, true)

	first := h.click(t, a, tt, 1)
	wantMpv(t, first.args, "95", "4K 测试片", "http://127.0.0.1:5000/s/tok0/stream.m3u8")
	d := first.opts.DASH
	if first.src != "https://upos.bilivideo.com/v1080.m4s" || !first.vod || d == nil || d.Audio == nil ||
		!slices.Equal(d.Video.URLs, []string{"https://upos.bilivideo.com/v1080.m4s", "https://bak.bilivideo.com/v1080.m4s"}) ||
		d.Video.IndexRange != "984-1527" || d.Audio.URLs[0] != "https://upos.bilivideo.com/a192.m4s" || d.Duration != 3*time.Minute {
		t.Fatalf("handed over %q vod=%v DASH %+v", first.src, first.vod, d)
	}
	if first.opts.Headers["Referer"] != "https://www.bilibili.com/" {
		t.Fatalf("headers %v", first.opts.Headers)
	}
	if !a.bili.player.paused || builtIn.Playing() {
		t.Fatal("the built-in player plays on beside mpv")
	}

	a.biliTogglePlay()
	builtIn.setPos(100 * time.Second)
	second := h.click(t, a, tt, 2)
	wantMpv(t, second.args, "100", "4K 测试片", "http://127.0.0.1:5000/s/tok1/stream.m3u8")
	if !h.call(0).released || second.released {
		t.Fatal("handing over again should let the first route go and keep the second")
	}
}

// sdrOnlyBili is B 站 as on Windows: the built-in player shows SDR only,
// and HDRPlayURL fetches 真彩 HDR for 外部播放.
type sdrOnlyBili struct {
	*stubBiliService
	hdrFn    func(ctx context.Context) (bili.Playback, error)
	hdrCalls []string
}

func (s *sdrOnlyBili) SDROnly() bool { return true }

func (s *sdrOnlyBili) HDRPlayURL(ctx context.Context, bvid string, epID, cid int64) (bili.Playback, error) {
	s.mu.Lock()
	s.hdrCalls = append(s.hdrCalls, fmt.Sprintf("%s/%d/%d", bvid, epID, cid))
	s.mu.Unlock()
	return s.hdrFn(ctx)
}

// #334: where the built-in player shows SDR only, 外部播放 hands a 大会员 on
// 自动 the video's 真彩 HDR, and the 4K SDR it plays when the video has no
// HDR, the request fails, or 720P was picked by hand. A second click while
// HDR is being fetched hands nothing more over.
func TestBiliHandoffUpgradesToHDRWhereBuiltInIsSDROnly(t *testing.T) {
	t.Parallel()
	hdrPB := bili.Playback{
		Quality: 125, Duration: 3 * time.Minute,
		DASH: &bili.DASHStream{
			Video: bili.DASHMedia{ID: 125, URLs: []string{"https://upos.bilivideo.com/hdr125.m4s"}, InitRange: "0-999", IndexRange: "1000-1500", Codecs: "hvc1.2.4.L153.90", Width: 3840, Height: 2160},
			Audio: &bili.DASHMedia{ID: 30280, URLs: []string{"https://upos.bilivideo.com/a192.m4s"}, InitRange: "0-600", IndexRange: "601-900", Codecs: "mp4a.40.2"},
		},
		MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/video/BV1uV4y1d7K2/"},
	}
	for _, tc := range []struct {
		name     string
		hdr      func(context.Context) (bili.Playback, error)
		wantQN   int
		wantSrc  string
		wantCall bool
	}{
		{"hdr", func(context.Context) (bili.Playback, error) { return hdrPB, nil }, 0, "https://upos.bilivideo.com/hdr125.m4s", true},
		{"no hdr", func(context.Context) (bili.Playback, error) { return bili.Playback{}, bili.ErrNoHDR }, 0, "https://upos.bilivideo.com/4k.m4s", true},
		{"error", func(context.Context) (bili.Playback, error) { return bili.Playback{}, errors.New("HTTP 412") }, 0, "https://upos.bilivideo.com/4k.m4s", true},
		{"720P by hand", func(context.Context) (bili.Playback, error) { return hdrPB, nil }, 64, "https://upos.bilivideo.com/4k.m4s", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub := &stubBiliService{loggedIn: true, account: bili.Account{MID: 77, VIPType: 2}}
			stub.playURLFn = func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
				return bili.Playback{
					BVID: bvid, CID: cid, Quality: 120, URL: "https://upos.bilivideo.com/4k.m4s", Duration: 3 * time.Minute,
					DASH: &bili.DASHStream{
						Video: bili.DASHMedia{ID: 120, URLs: []string{"https://upos.bilivideo.com/4k.m4s"}, InitRange: "0-999", IndexRange: "1000-1500", Codecs: "avc1.640033", Width: 3840, Height: 2160},
						Audio: &bili.DASHMedia{ID: 30280, URLs: []string{"https://upos.bilivideo.com/a192.m4s"}, InitRange: "0-600", IndexRange: "601-900", Codecs: "mp4a.40.2"},
					},
				}, nil
			}
			gate := make(chan struct{})
			svc := &sdrOnlyBili{stubBiliService: stub, hdrFn: func(ctx context.Context) (bili.Playback, error) {
				<-gate
				return tc.hdr(ctx)
			}}
			a, tt, opened := newBiliTestApp(t, svc)
			h := recordHandoffs(a)
			a.switchMode(modeBili)
			a.biliOpenVideo(bili.Video{AID: 200, BVID: "BV1uV4y1d7K2", CID: 2001, Title: "HDR 测试片"})
			waitUntil(t, a, tt, "video playing", func() bool { return a.bili.player != nil && a.bili.player.pl.vp != nil && !a.bili.player.loading })
			opened.at(0).setPos(30 * time.Second)
			a.bili.player.wantQN = tc.wantQN

			a.biliHandoff()
			a.biliHandoff() // a double click, while HDR is on its way
			close(gate)
			waitUntil(t, a, tt, "mpv launched", func() bool {
				h.mu.Lock()
				defer h.mu.Unlock()
				return len(h.calls) == 1 && h.calls[0].args != nil && !a.ext.handing
			})
			got := h.call(0)
			if got.src != tc.wantSrc || got.opts.DASH == nil || got.opts.DASH.Video.URLs[0] != tc.wantSrc || got.opts.DASH.Audio == nil {
				t.Fatalf("handed over %q DASH %+v, want %s", got.src, got.opts.DASH, tc.wantSrc)
			}
			if tc.wantSrc == hdrPB.DASH.Video.URLs[0] && got.opts.Headers["Referer"] != hdrPB.MediaHeaders["Referer"] {
				t.Fatalf("HDR stream went over with headers %v", got.opts.Headers)
			}
			wantMpv(t, got.args, "30", "HDR 测试片", "http://127.0.0.1:5000/s/tok0/stream.m3u8")
			svc.mu.Lock()
			calls := svc.hdrCalls
			svc.mu.Unlock()
			if tc.wantCall != (len(calls) == 1) || len(calls) > 1 || (tc.wantCall && calls[0] != "BV1uV4y1d7K2/0/2001") {
				t.Fatalf("HDR requests %q, want one: %v", calls, tc.wantCall)
			}
			if a.bili.player.pb.Quality != 120 {
				t.Fatalf("the built-in player moved to qn=%d", a.bili.player.pb.Quality)
			}
		})
	}
}

// #201: a B 站 live room goes to mpv at the address the built-in player
// opened, as a live stream, with no start: mpv joins at the head.
func TestBiliLiveHandoffJoinsAtTheHead(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.livePlayURLFn = func(_ context.Context, roomID int64, _ int) (bili.LivePlayback, error) {
		return bili.LivePlayback{
			RoomID: roomID, LiveStatus: 1, Quality: 10000, QualityLabel: "原画",
			URLs:         []string{"https://dead.example/live.flv", "https://cn-gotcha.example/live.flv"},
			MediaHeaders: map[string]string{"Referer": "https://live.bilibili.com/"},
		}, nil
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.openBiliStream = func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
		if strings.Contains(rawURL, "dead") {
			return players{}, errors.New("HTTP 403")
		}
		return players{vp: &fakeHGVideoPlayer{url: rawURL, opts: opts, volume: 1, speed: 1}}, nil
	}
	h := recordHandoffs(a)
	a.switchMode(modeBili)
	a.biliOpenLive(bili.LiveRoom{RoomID: 7, Title: "深夜电台", UName: "主播"})
	waitUntil(t, a, tt, "live playing", func() bool { return a.bili.live != nil && a.bili.live.pl.vp != nil && !a.bili.live.loading })
	extFits(t, tt, false)

	got := h.click(t, a, tt, 1)
	wantMpv(t, got.args, "", "深夜电台 - 主播", "http://127.0.0.1:5000/s/tok0/stream.m3u8")
	if got.src != "https://cn-gotcha.example/live.flv" || got.vod || got.opts.Headers["Referer"] != "https://live.bilibili.com/" {
		t.Fatalf("handed over %q vod=%v headers %v", got.src, got.vod, got.opts.Headers)
	}
	if !a.bili.live.paused {
		t.Fatal("the built-in player plays on beside mpv")
	}
}

// #201: YouTube's 外部播放 hands over the SABR stream the built-in player
// plays, signed and with its PO token, from where it got to; a live
// stream's HLS goes over with no start.
func TestYTHandoffHandsTheStreamItPlays(t *testing.T) {
	t.Parallel()
	for _, live := range []bool{false, true} {
		t.Run(map[bool]string{false: "sabr", true: "live"}[live], func(t *testing.T) {
			t.Parallel()
			opened := &biliOpenedPlayers{}
			svc := &stubYTService{
				watchFn: func(_ context.Context, id string) (*yt.WatchSession, error) {
					ws := &yt.WatchSession{
						VideoID: id, ServerABRURL: "https://rr1.googlevideo.com/videoplayback?n=rawN", UstreamerConfig: []byte("cfg"),
						Formats: []yt.Format{
							{Itag: 137, IsVideo: true, MimeType: "video/mp4", Codecs: "avc1.640028", Height: 1080, Width: 1920},
							{Itag: 140, IsAudio: true, MimeType: "audio/mp4", Codecs: "mp4a.40.2"},
						},
						Detail: yt.VideoDetail{Video: yt.Video{ID: id, Title: "Go 1.27 talk", DurationSec: 600}},
					}
					if live {
						ws.IsLive, ws.HLSManifestURL = true, "https://manifest.googlevideo.com/live.m3u8"
					}
					return ws, nil
				},
			}
			a := withRoots(&app{
				pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 128),
				settingsFile: filepath.Join(t.TempDir(), "settings.json"), volume: 1,
				newYTService: func(yt.Config) yt.Service { return svc },
				ext:          extPlayback{players: []tvbox.ExternalPlayer{{ID: "mpv", Name: "mpv", Path: "/usr/bin/mpv"}}, scanned: true},
				prepareYTSABR: func(_ context.Context, _ yt.Service, ws *yt.WatchSession) (string, []byte, error) {
					return strings.Replace(ws.ServerABRURL, "rawN", "solvedN", 1), []byte("po-token"), nil
				},
				openYTStream: func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
					fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 10 * time.Minute, volume: 1, speed: 1}
					opened.add(fp)
					return players{vp: fp}, nil
				},
			})
			t.Cleanup(a.ytClose)
			tt := newTester(a)
			h := recordHandoffs(a)
			a.switchMode(modeYouTube)
			a.ytOpenVideo(yt.Video{ID: "M7lc1UVf-VE", Title: "Go 1.27 talk"})
			waitUntil(t, a, tt, "video playing", func() bool { return a.yt.player.pl.vp != nil && !a.yt.player.loading })
			opened.at(0).setPos(40 * time.Second)
			extFits(t, tt, true)
			tt.SetSize(1400, 760)
			tt.Frame()

			got := h.click(t, a, tt, 1)
			if live {
				wantMpv(t, got.args, "", "Go 1.27 talk", "http://127.0.0.1:5000/s/tok0/stream.m3u8")
				if got.src != "https://manifest.googlevideo.com/live.m3u8" || got.vod || got.opts.SABR != nil {
					t.Fatalf("handed over %q vod=%v", got.src, got.vod)
				}
			} else {
				wantMpv(t, got.args, "40", "Go 1.27 talk", "http://127.0.0.1:5000/s/tok0/stream.m3u8")
				s := got.opts.SABR
				if !got.vod || s == nil || !strings.Contains(s.StreamingURL, "n=solvedN") || string(s.PoToken) != "po-token" ||
					s.Video.Itag != 137 || s.Audio == nil || s.Audio.Itag != 140 || s.OnReload == nil || s.OnBackoff != nil {
					t.Fatalf("handed over SABR %+v vod=%v", s, got.vod)
				}
				if opened.at(0).opts.SABR.OnBackoff == nil {
					t.Fatal("the handoff took the built-in player's ad countdown away")
				}
			}
			if got.opts.Headers["Origin"] != "https://www.youtube.com" || !a.yt.player.paused {
				t.Fatalf("headers %v, built-in paused=%v", got.opts.Headers, a.yt.player.paused)
			}
		})
	}
}

// #201: 人人's 外部播放 hands mpv the episode's address with 人人's headers
// and the episode's own, from where the built-in player got to.
func TestRRHandoffHandsTheEpisodeWithItsHeaders(t *testing.T) {
	t.Parallel()
	svc := &stubRRService{
		dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
			return rr.DramaDetail{Drama: rr.Drama{ID: dramaID, Title: "绝命毒师"}, Episodes: []rr.Episode{{SID: "e1", EpisodeNo: 1}, {SID: "e2", EpisodeNo: 2}}}, nil
		},
		resolvePlayFn: func(_ context.Context, dramaID, epSID, quality string, _ bool) (rr.Playback, error) {
			return rr.Playback{
				DramaID: dramaID, EpisodeSID: epSID, Quality: "HD", Duration: 45 * time.Minute,
				URL:     "https://vod.rrys.example/" + dramaID + "/index.m3u8",
				Headers: map[string]string{"X-Play-Token": "tok"},
			}, nil
		},
	}
	a, tt, opened := newRRTestApp(t, svc, nil)
	h := recordHandoffs(a)
	a.switchMode(modeRenren)
	a.rrOpenDrama(rr.Drama{ID: "58458", Title: "绝命毒师"})
	waitUntil(t, a, tt, "episode playing", func() bool { return a.rr.player != nil && a.rr.player.pl.vp != nil && !a.rr.player.loading })
	opened.at(0).setPos(125 * time.Second)
	extFits(t, tt, true)

	got := h.click(t, a, tt, 1)
	wantMpv(t, got.args, "125", "绝命毒师 第1集", "http://127.0.0.1:5000/s/tok0/stream.m3u8")
	if got.src != "https://vod.rrys.example/58458/index.m3u8" || !got.vod ||
		got.opts.Headers["X-Play-Token"] != "tok" || got.opts.Headers["Referer"] != rr.DefaultWebReferer {
		t.Fatalf("handed over %q vod=%v headers %v", got.src, got.vod, got.opts.Headers)
	}
	if !a.rr.player.paused {
		t.Fatal("the built-in player plays on beside mpv")
	}
}

// #332: a program picked with 选择程序, the only one in the list, goes with
// 设置 → 通用's 清空, and the settings forget it.
func TestExtPlayerClearDropsTheProgramPickedByHand(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "mpvnet.exe")
	if err := os.WriteFile(bin, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	a.loadSettings(filepath.Join(t.TempDir(), "settings.json"))
	a.ext.id, a.ext.path = tvbox.CustomPlayerID, bin // as 选择程序 leaves them
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	shot(t, tt, "ext-custom.png")
	if !tt.HasText("mpvnet（自选）") || a.saved.ExtPlayerPath != bin {
		t.Fatalf("picked program not shown or kept (%q): %q", a.saved.ExtPlayerPath, tt.Texts())
	}
	if err := tt.Click("清空"); err != nil {
		t.Fatalf("清空: %v; %q", err, tt.Texts())
	}
	tt.Frame()
	shot(t, tt, "ext-cleared.png")
	if tt.HasText("mpvnet（自选）") || tt.HasText("清空") {
		t.Fatalf("still shows the picked program: %q", tt.Texts())
	}
	if p, ok := a.extPlayer(); ok && p.ID == tvbox.CustomPlayerID {
		t.Fatalf("外部播放 still opens %+v", p)
	}
	if a.saved.ExtPlayer != "" || a.saved.ExtPlayerPath != "" {
		t.Fatalf("settings keep %q at %q", a.saved.ExtPlayer, a.saved.ExtPlayerPath)
	}
}

// extFits lays the player out from wide to narrow: 外部播放 shows on the
// widest bar, and wherever it shows it keeps clear of the time, which keeps
// its width (a live bar, timed false, has none), and of the buttons beside it
// that always show.
func extFits(t *testing.T, tt *ui.Tester, timed bool) {
	t.Helper()
	defer tt.SetSize(1100, 760)
	clock := func() ui.Rect {
		for _, s := range tt.Texts() {
			if strings.Contains(s, " / ") && strings.Count(s, ":") >= 2 {
				r, _ := tt.Find(s)
				return r
			}
		}
		if timed {
			t.Fatalf("no time on the bar: %q", tt.Texts())
		}
		return ui.Rect{}
	}
	overlap := func(p, q ui.Rect) bool {
		return p.W > 0 && q.W > 0 && p.X < q.X+q.W && q.X < p.X+p.W && p.Y < q.Y+q.H && q.Y < p.Y+p.H
	}
	var clockW float32
	for i, w := range []int{1400, 1100, 900, 760, 640, 560} {
		tt.SetSize(w, 760)
		tt.Move(float32(w)/2, 400)
		tt.Advance(300 * time.Millisecond) // the controls fade in
		tt.Frame()
		tt.Frame() // YouTube's bar fits 外部播放 to the room it measured
		shot(t, tt, fmt.Sprintf("ext-bar-%s-%d.png", strings.ReplaceAll(t.Name(), "/", "-"), w))
		c := clock()
		if i == 0 {
			clockW = c.W
		}
		ext, ok := tt.Access("用 mpv 打开")
		shown := ok && ext.Bounds.W > 0
		if i == 0 && !shown {
			t.Fatalf("外部播放 is not on the bar at %d wide: %q", w, tt.Texts())
		}
		if !shown {
			continue // the bar as it was before 外部播放
		}
		if c.W < clockW-0.5 {
			t.Fatalf("at %d wide, beside 外部播放, the time is %.1f wide, %.1f at 1400", w, c.W, clockW)
		}
		if overlap(ext.Bounds, c) || ext.Bounds.X+ext.Bounds.W > float32(w) {
			t.Fatalf("at %d wide 外部播放 %+v runs into the time %+v or past the window", w, ext.Bounds, c)
		}
		for _, name := range []string{"音量", "分屏", "全屏"} {
			if other, ok := tt.Access(name); ok && overlap(ext.Bounds, other.Bounds) {
				t.Fatalf("at %d wide 外部播放 %+v runs into %s %+v", w, ext.Bounds, name, other.Bounds)
			}
		}
	}
}

// #546: composable TV picture enhancement flags (super resolution, picture
// enhancement, 60/90/120fps and SVP 4 interpolation) merge cleanly without
// conflicting flags, respect OS capabilities, and only attach to mpv.
func TestComposeExtEnhanceArgs(t *testing.T) {
	t.Parallel()
	if got := composeExtEnhanceArgs("windows", extEnhance{}); len(got) != 0 {
		t.Fatalf("zero enhance = %q, want empty", got)
	}
	if got := composeExtEnhanceArgs("darwin", extEnhance{Upscale: "bogus", Picture: "bad", Interp: "240"}); len(got) != 0 {
		t.Fatalf("invalid enhance = %q, want empty", got)
	}

	for _, fps := range []string{"60", "90", "120"} {
		got := composeExtEnhanceArgs("darwin", extEnhance{Upscale: "hq", Picture: "vivid", Interp: fps})
		want := []string{
			"--vo=gpu-next",
			"--scale=ewa_lanczossharp", "--cscale=ewa_lanczossharp", "--dscale=mitchell",
			"--sharpen=0.25", "--contrast=4", "--saturation=8", "--deband=yes",
			"--video-sync=display-resample", "--interpolation", "--tscale=oversample", "--display-fps-override=" + fps,
		}
		if !slices.Equal(got, want) {
			t.Fatalf("darwin hq+vivid+%sfps:\ngot  %q\nwant %q", fps, got, want)
		}
	}

	winMerged := composeExtEnhanceArgs("windows", extEnhance{Upscale: "rtx", Picture: "rtx_hdr", Interp: "120"})
	wantWinMerged := []string{
		"--vo=gpu-next",
		"--hwdec=d3d11va", "--gpu-api=d3d11",
		"--vf=d3d11vpp=scale=2:scaling-mode=nvidia:nvidia-true-hdr",
		"--video-sync=display-resample", "--interpolation", "--tscale=oversample", "--display-fps-override=120",
	}
	if !slices.Equal(winMerged, wantWinMerged) {
		t.Fatalf("windows rtx+rtx_hdr+120:\ngot  %q\nwant %q", winMerged, wantWinMerged)
	}

	winSVP := composeExtEnhanceArgs("windows", extEnhance{Upscale: "rtx", Interp: "svp"})
	if !slices.Contains(winSVP, "--hwdec=d3d11va-copy") || slices.Contains(winSVP, "--hwdec=auto-copy") || !slices.Contains(winSVP, "--input-ipc-server=mpvpipe") {
		t.Fatalf("windows rtx+svp should use d3d11va-copy and mpvpipe, got %q", winSVP)
	}

	macRTX := composeExtEnhanceArgs("darwin", extEnhance{Upscale: "rtx", Picture: "rtx_hdr", Interp: "svp"})
	for _, flag := range macRTX {
		if strings.Contains(flag, "d3d11") {
			t.Fatalf("macOS must omit d3d11 flags: %q", macRTX)
		}
	}
	if !slices.Contains(macRTX, "--input-ipc-server=/tmp/mpvsocket") {
		t.Fatalf("macOS svp missing /tmp/mpvsocket: %q", macRTX)
	}

	// Non-mpv players keep only manual args, never mpv-specific enhancement flags.
	a := &app{}
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{
		{ID: "vlc", Name: "VLC", Path: "/usr/bin/vlc"},
		{ID: "mpv", Name: "mpv", Path: "/usr/bin/mpv"},
	}, true
	a.ext.id = "vlc"
	a.ext.args = "--fullscreen"
	a.ext.enhance = extEnhance{Upscale: "hq", Picture: "cinema", Interp: "90"}
	p, ok := a.extPlayer()
	if !ok || !slices.Equal(p.Args, []string{"--fullscreen"}) {
		t.Fatalf("vlc player args = %q (ok=%v), want [--fullscreen]", p.Args, ok)
	}
	a.ext.id = "mpv"
	p, ok = a.extPlayer()
	if !ok || !slices.Contains(p.Args, "--display-fps-override=90") || p.Args[len(p.Args)-1] != "--fullscreen" {
		t.Fatalf("mpv player args = %q (ok=%v), want enhance args before --fullscreen", p.Args, ok)
	}
}

// #546: TV enhancement choices in Settings persist to settings.json and
// compose into mpv launch arguments without breaking manual 启动参数.
func TestExtEnhanceSettingsPersistenceAndMpvArgs(t *testing.T) {
	t.Parallel()
	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	a.loadSettings(cfgPath)
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "mpv", Name: "mpv", Path: "/usr/bin/mpv"}}, true
	tt := newTester(a)

	a.openSettings(settingsWatch)
	tt.Frame()
	if err := tt.Click("外部播放器高级选项（4K 超分 / 插帧）"); err != nil {
		t.Fatalf("expand ext-adv: %v", err)
	}
	tt.Frame()
	// Scroll the settings body down enough to bring the three TV enhancement rows into view.
	for range 3 {
		tt.Scroll(640, 420, 0, 100)
		tt.Frame()
	}
	for _, label := range []string{"画质超分", "清晰增强", "120 帧"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v; texts=%q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	want := extEnhance{Upscale: "hq", Picture: "vivid", Interp: "120"}
	if a.ext.enhance != want {
		t.Fatalf("a.ext.enhance = %+v, want %+v", a.ext.enhance, want)
	}
	if a.saved.ExtEnhance != want {
		t.Fatalf("saved.ExtEnhance = %+v, want %+v", a.saved.ExtEnhance, want)
	}
	flushTestSettings(t, a)

	reloaded := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	reloaded.loadSettings(cfgPath)
	if reloaded.ext.enhance != want {
		t.Fatalf("reloaded.ext.enhance = %+v, want %+v", reloaded.ext.enhance, want)
	}
}

// #546: Douyin short videos (VOD, local file, live room) expose 外部播放 on the
// player control bar, hand off with composed mpv enhancement flags, pause the
// built-in player, and hide the button on image albums.
func TestDouyinHandoffVODLocalLiveAndAlbum(t *testing.T) {
	t.Parallel()
	t.Run("vod_with_enhance_and_fit", func(t *testing.T) {
		p := stub("推荐", 1)
		p.list[0].v.Desc = "航拍延时测试\n第二行简介"
		p.list[0].v.Author = "航拍君"
		p.list[0].v.PlayURL = "https://cdn.douyin.example/v1080.mp4"
		p.list[0].v.Qualities = []dy.Quality{{Name: "1080P", URL: "https://cdn.douyin.example/v1080.mp4", BackupURLs: []string{"https://bak.douyin.example/v1080.mp4"}}}
		p.list[0].vp = &fakeHGVideoPlayer{playing: true}
		p.list[0].resume = 42 * time.Second
		p.list[0].v.Duration = 90 * time.Second

		a := withRoots(&app{pages: []*page{p}, quality: "1080P", posted: make(chan func(), 16)})
		a.ext.enhance = extEnhance{Upscale: "hq", Picture: "vivid", Interp: "60"}
		h := recordHandoffs(a)
		tt := newTester(a)
		tt.SetSize(1400, 760)
		tt.Move(700, 400)
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		tt.Frame()
		extFits(t, tt, true)

		got := h.click(t, a, tt, 1)
		if got.src != "https://cdn.douyin.example/v1080.mp4" || !got.vod {
			t.Fatalf("handoff src=%q vod=%v", got.src, got.vod)
		}
		if !slices.Equal(got.opts.FallbackSources, []string{"https://bak.douyin.example/v1080.mp4"}) {
			t.Fatalf("fallback sources = %q", got.opts.FallbackSources)
		}
		if got.opts.Headers["Referer"] != videoHeaders["Referer"] {
			t.Fatalf("headers = %v", got.opts.Headers)
		}
		wantPrefix := append([]string{"--start=42"}, composeExtEnhanceArgs(runtime.GOOS, a.ext.enhance)...)
		wantArgs := append(wantPrefix, "--force-media-title=航拍延时测试", "--", "http://127.0.0.1:5000/s/tok0/stream.m3u8")
		if !slices.Equal(got.args, wantArgs) {
			t.Fatalf("mpv args:\ngot  %q\nwant %q", got.args, wantArgs)
		}
		if !a.paused {
			t.Fatal("built-in Douyin player did not pause on external handoff")
		}
	})

	t.Run("local_file_direct_without_proxy", func(t *testing.T) {
		localFile := filepath.Join(t.TempDir(), "clip.mp4")
		localHTTP := "http://127.0.0.1:41234/local/clip.mp4"
		p := stub("本地", 1)
		p.list[0].v = dy.Video{ID: localIDPrefix + localFile, PlayURL: localHTTP, Duration: 60 * time.Second}
		p.list[0].vp = &fakeHGVideoPlayer{playing: true}
		p.list[0].resume = 15 * time.Second

		a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 16)})
		a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "mpv", Name: "mpv", Path: "/usr/bin/mpv"}}, true
		var (
			mu          sync.Mutex
			proxyCalled bool
			launchedURL string
			launchedArg []string
		)
		a.exposeStream = func(context.Context, string, media.StreamOptions, bool) (string, func(), error) {
			mu.Lock()
			proxyCalled = true
			mu.Unlock()
			return "", nil, errors.New("unexpected proxy")
		}
		a.launchExternalPlayer = func(pl tvbox.ExternalPlayer, u, title string, _ map[string]string) error {
			_, args, err := tvbox.BuildExternalPlayerArgs(pl, u, title, nil)
			mu.Lock()
			launchedURL, launchedArg = u, args
			mu.Unlock()
			return err
		}
		tt := newTester(a)
		a.dyHandoff()
		waitUntil(t, a, tt, "local mpv launched", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return launchedURL != ""
		})
		mu.Lock()
		defer mu.Unlock()
		if proxyCalled {
			t.Fatal("local file should bypass loopback HTTP proxy")
		}
		if launchedURL != localHTTP {
			t.Fatalf("launchedURL = %q, want %q", launchedURL, localHTTP)
		}
		if !slices.Contains(launchedArg, "--start=15") || !slices.Contains(launchedArg, "--force-media-title=clip.mp4") {
			t.Fatalf("unexpected local args: %q", launchedArg)
		}
	})

	t.Run("live_room_and_album_hidden", func(t *testing.T) {
		p := stub("直播", 2)
		p.list[0].v = dy.Video{
			ID: "live1", Author: "测试主播",
			Live: &dy.Live{
				RoomID: "1001", Viewers: "1.2万",
				HLS: "https://pull.douyin.example/room1001.m3u8",
			},
		}
		p.list[0].vp = &fakeHGVideoPlayer{playing: true}
		p.list[1].v = dy.Video{ID: "alb1", Author: "图文作者", Album: &dy.PhotoAlbum{Photos: []dy.Photo{{URL: "https://img.example/1.jpg"}}}}

		a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 16)})
		h := recordHandoffs(a)
		tt := newTester(a)
		tt.SetSize(1400, 760)
		got := h.click(t, a, tt, 1)
		if got.src != "https://pull.douyin.example/room1001.m3u8" || got.vod {
			t.Fatalf("live handoff src=%q vod=%v", got.src, got.vod)
		}
		if got.opts.Headers["Referer"] != liveHeaders["Referer"] {
			t.Fatalf("live headers = %v", got.opts.Headers)
		}
		wantMpv(t, got.args, "", "测试主播 直播", "http://127.0.0.1:5000/s/tok0/stream.m3u8")

		// Switch to image album: external video handoff button must not appear.
		p.idx = 1
		a.paused = false
		tt.Move(700, 400)
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		tt.Frame()
		if _, ok := tt.Access("用 mpv 打开"); ok {
			t.Fatal("image album should not show 外部播放 button")
		}
		a.dyHandoff()
		if len(h.calls) != 1 {
			t.Fatalf("dyHandoff on album triggered handoff: %d calls", len(h.calls))
		}
	})
}
