package app

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/fq"
	"douyin/internal/media"
	"douyin/internal/tvbox"
)

// The player's keys are Douyin's web player's: → or D tapped goes on 5 s;
// held past boostHoldDelay, it plays at 2x until let go of, and the
// speed chosen stays as it was; Z likes.
func TestPlayerKeys(t *testing.T) {
	t.Parallel()
	a, tt, s := newPlayingShortVideo(t)
	a.setLiked = func(string, bool) error { return nil }

	for _, key := range []ui.Key{ui.KeyRight, ui.KeyD} {
		s.seeking, s.seekTarget = false, 0
		tt.Key(0, key)
		tt.Frame()
		tt.Frame()
		if !s.seeking || s.seekTarget != 5*time.Second || a.rate() != 1.5 {
			t.Fatalf("%v tapped: seeking %v to %v at %gx; want to 5s at 1.5x", key, s.seeking, s.seekTarget, a.rate())
		}

		s.seeking, s.seekTarget = false, 0
		tt.KeyDown(key)
		tt.Frame()
		tt.Advance(boostHoldDelay)
		tt.Frame()
		if a.rate() != 2 || math.Float64frombits(a.speedBits.Load()) != 2 || a.playSpeed() != 1.5 {
			t.Fatalf("%v held: playing at %gx (decoders %g), speed chosen %g; want 2x over 1.5", key, a.rate(), math.Float64frombits(a.speedBits.Load()), a.playSpeed())
		}
		tt.KeyUp(key)
		tt.Frame()
		if a.rate() != 1.5 || math.Float64frombits(a.speedBits.Load()) != 1.5 || s.seeking {
			t.Fatalf("%v let go of: playing at %gx, seeking %v; want 1.5x where it was", key, a.rate(), s.seeking)
		}
	}

	tt.Key(0, ui.KeyZ)
	tt.Frame()
	if !s.v.Liked {
		t.Fatal("Z did not like the video")
	}
}

// newPlayingShortVideo is 推荐 playing a short video at 1.5x.
func newPlayingShortVideo(t *testing.T) (*app, *ui.Tester, *slot) {
	t.Helper()
	if runtime.GOOS == "linux" {
		t.Skip("offline media.Open decoding is not implemented on Linux")
	}
	f, err := media.Open("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	vd, err := f.Video()
	if err != nil {
		t.Fatal(err)
	}
	var speed atomic.Uint64
	s := &slot{v: dy.Video{ID: "a", Duration: time.Minute}, players: players{dec: &paced{VideoDecoder: vd, speed: &speed}}}
	t.Cleanup(func() { s.dec.Close() })
	ready(t, s)
	p := &page{title: "推荐", done: true, list: []*slot{s}}
	a := withRoots(&app{pages: []*page{p}, speeds: [modeCount]float64{modeDouyin: 1.5}})
	tt := newTester(a)
	tt.Frame()
	return a, tt, s
}

// Keys bound in 快捷键 replace the defaults: 播放/暂停 on P, and 前进 on .,
// which keeps 前进's hold to play at 2x.
func TestReboundPlayerKeys(t *testing.T) {
	t.Parallel()
	a, tt, s := newPlayingShortVideo(t)
	a.bindKey(actPlayPause, keyCombo{0, ui.KeyP})
	a.bindKey(actSeekForward, keyCombo{0, ui.KeyPeriod})

	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if a.paused {
		t.Fatal("Space still pauses")
	}
	tt.Key(0, ui.KeyP)
	tt.Frame()
	if !a.paused {
		t.Fatal("P did not pause")
	}
	tt.Key(0, ui.KeyP)
	tt.Frame()

	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	if s.seeking {
		t.Fatal("→ still seeks")
	}
	tt.Key(0, ui.KeyPeriod)
	tt.Frame()
	tt.Frame()
	if !s.seeking || s.seekTarget != 5*time.Second {
		t.Fatalf(". tapped: seeking %v to %v", s.seeking, s.seekTarget)
	}
	s.seeking, s.seekTarget = false, 0
	tt.KeyDown(ui.KeyPeriod)
	tt.Frame()
	tt.Advance(boostHoldDelay)
	tt.Frame()
	if a.rate() != 2 {
		t.Fatalf(". held: %gx", a.rate())
	}
	tt.KeyUp(ui.KeyPeriod)
	tt.Frame()
	if a.rate() != 1.5 || s.seeking {
		t.Fatalf(". let go of: %gx, seeking %v", a.rate(), s.seeking)
	}
}

func TestRecommendDefaultPreservesCustomP(t *testing.T) {
	t.Parallel()
	b := resolveKeys(map[string]string{"playPause": "P"})
	if b[actPlayPause].name != "P" || len(b[actRecommend].combos) != 0 {
		t.Fatalf("custom P = %q, recommend = %q", b[actPlayPause].name, b[actRecommend].name)
	}
}

// MyTV's player takes rebound keys: 播放/暂停, 网页全屏 and 加速.
func TestReboundKeysMyTV(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.play.Subs = nil
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	a.bindKey(actPlayPause, keyCombo{0, ui.KeyP})
	a.bindKey(actTheater, keyCombo{0, ui.KeyT})
	a.bindKey(actSpeedUp, keyCombo{0, ui.KeyEqual})
	for _, k := range []ui.Key{ui.KeyP, ui.KeyT, ui.KeyEqual} {
		tt.Key(0, k)
		tt.Frame()
	}
	if !a.tv.player.paused || !a.theater || a.playSpeed() != 1.25 {
		t.Fatalf("P, T, =: paused %v, 网页全屏 %v, %gx", a.tv.player.paused, a.theater, a.playSpeed())
	}
}

// 哔哩哔哩's player seeks with 前进's keys too, and holding one plays at 2x
// with the top-center boost capsule shown until release (#472, #475).
func TestReboundSeekBili(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	a.bindKey(actSeekForward, keyCombo{0, ui.KeyPeriod})
	tt.KeyDown(ui.KeyPeriod)
	tt.Frame()
	tt.Advance(boostHoldDelay)
	tt.Frame()
	if a.rate() != 2 {
		t.Fatalf(". held in 哔哩哔哩: %gx", a.rate())
	}
	if !tt.HasText("2 倍速播放中 ▸▸") {
		t.Fatalf(". held in 哔哩哔哩: missing boost capsule in texts %q", tt.Texts())
	}
	tt.KeyUp(ui.KeyPeriod)
	tt.Frame()
	if a.rate() != 1 {
		t.Fatalf(". let go of: %gx", a.rate())
	}
	if tt.HasText("2 倍速播放中 ▸▸") {
		t.Fatalf(". let go of in 哔哩哔哩: boost capsule stayed visible in texts %q", tt.Texts())
	}
}

// ] and [ change the speed by 调速步进 within 0.25x to 4x and \ goes back to
// 1x, each saying so; a live room keeps to 1x; ⌘⇧[ stays 透明度's.
func TestSpeedKeys(t *testing.T) {
	// Keep the presses within speedSettle even with the race detector:
	// avoid waiting on other views and rasterizing a full window per key.
	a := withRoots(&app{pages: []*page{stub("推荐", 2)}})
	a.speedStep = 0.1
	tt := newTesterSized(a, 400, 300)
	tt.Frame()
	// The stage's indicator: its label alone, the speed button's being "倍速：…".
	says := func(value string) bool { return tt.HasText("倍速") && tt.HasText(value) }

	before := a.speedBits.Load()
	for range 3 {
		tt.Key(0, ui.KeyBracketRight)
		tt.Frame()
	}
	// The indicator says each press at once; the players wait for the last.
	if a.playSpeed() != 1.3 || a.speedBits.Load() != before || !says("1.3x") {
		t.Fatalf("] ×3 by 0.1, pressing: %gx, players at %gx", a.playSpeed(), math.Float64frombits(a.speedBits.Load()))
	}
	tt.Advance(speedSettle)
	tt.Frame()
	if a.playSpeed() != 1.3 || math.Float64frombits(a.speedBits.Load()) != 1.3 || !says("1.3x") {
		t.Fatalf("] ×3 by 0.1: %gx, texts %q", a.playSpeed(), tt.Texts())
	}
	tt.Key(0, ui.KeyBackslash)
	tt.Frame()
	if a.playSpeed() != 1 || !says("1x") {
		t.Fatalf("\\: %gx, texts %q", a.playSpeed(), tt.Texts())
	}
	a.speedStep = 0.5
	for range 10 {
		tt.Key(0, ui.KeyBracketLeft)
		tt.Frame()
	}
	if a.playSpeed() != minSpeed {
		t.Fatalf("[ ×10 by 0.5: %gx, want %g", a.playSpeed(), minSpeed)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
	tt.Frame()
	if a.playSpeed() != minSpeed || a.seeThrough == 0 {
		t.Fatalf("⌘⇧]: speed %g, 透明度 %g", a.playSpeed(), a.seeThrough)
	}

	a.cur().list[0].v.Live = &dy.Live{}
	tt.Key(0, ui.KeyBracketRight)
	tt.Frame()
	if a.playSpeed() != minSpeed || !tt.HasText("直播不能调倍速") {
		t.Fatalf("] on a live room: %gx, texts %q", a.playSpeed(), tt.Texts())
	}
}

// MyTV's player takes the speed keys too, down to 0.5x, which its menu
// offers; its live channels keep to 1x.
func TestSpeedKeysMyTV(t *testing.T) {
	svc := newFakeTVService()
	svc.play.Subs = nil
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	_, _, _, fp := opened.last()
	tt.SetSize(400, 300) // Same timing constraint as TestSpeedKeys.
	for range 2 {
		tt.Key(0, ui.KeyBracketLeft)
		tt.Frame()
	}
	fp.mu.Lock()
	got := fp.speed
	fp.mu.Unlock()
	if got != 1 {
		t.Fatalf("[ ×2 in MyTV, pressing: player at %g; want 1 until the presses stop", got)
	}
	tt.Advance(speedSettle)
	tt.Frame()
	fp.mu.Lock()
	got = fp.speed
	fp.mu.Unlock()
	if a.playSpeed() != 0.5 || got != 0.5 {
		t.Fatalf("[ ×2 in MyTV: speed %g, player at %g; want 0.5", a.playSpeed(), got)
	}

	a.tvPop()
	a.tvSelectRoot(tvRootLive)
	waitTV(t, a, tt, "live groups", func() bool { return a.tv.liveLoaded })
	a.tvOpenLive(tvbox.LiveChannel{Name: "浙江卫视", URLs: []string{"http://good/zj.m3u8"}})
	waitTV(t, a, tt, "live", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tt.Key(0, ui.KeyBackslash)
	tt.Frame()
	if a.playSpeed() != 0.5 || !tt.HasText("直播不能调倍速") {
		t.Fatalf("\\ on live: speed %g, texts %q", a.playSpeed(), tt.Texts())
	}
}

// S and W go to the next and previous video as ↓ and ↑ do, and type in the
// search box rather than switching under it.
func TestWASDSteps(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	tt := newTester(a)
	tt.Frame()
	p := a.cur()

	tt.Key(0, ui.KeyS)
	tt.Frame()
	if p.idx != 1 {
		t.Fatalf("S: at video %d; want 1", p.idx)
	}
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyW)
	tt.Frame()
	if p.idx != 0 {
		t.Fatalf("W: at video %d; want 0", p.idx)
	}

	a.lastNav = time.Time{}
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("ws")
	tt.Frame()
	if p.idx != 0 || a.query != "ws" {
		t.Fatalf("typing ws in the search box: at video %d, query %q; want 0 and ws", p.idx, a.query)
	}
}

func TestShortcutSeekStartBindings(t *testing.T) {
	t.Parallel()
	if got := english("回到开头 00:00"); hasHan(got) || !strings.Contains(got, "00:00") {
		t.Fatalf("English indicator = %q", got)
	}
	defaults := resolveKeys(nil)
	for id := range actCount {
		for _, k := range keyActions[id].keys {
			if owners := keyOwners(&defaults, id, actNone, k); len(owners) != 0 {
				t.Errorf("%s default %v also bound to %v", keyActions[id].id, k, owners)
			}
		}
	}
	if b := resolveKeys(map[string]string{"clear": "0"}); len(b[actSeekStart].combos) != 0 || b[actClear].name != "0" {
		t.Fatal("new default stole a custom 0 binding")
	}

	a, tt, s := newPlayingShortVideo(t)
	s.dec.done.Store(int64(42 * time.Second))
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if s.seeking || tt.HasText("回到开头") {
		t.Fatal("window zoom reset triggered seek")
	}
	tt.Key(0, ui.Key0)
	tt.Frame()
	if !s.seeking || s.seekTarget != 0 || !tt.HasText("回到开头") || !tt.HasText("00:00") {
		t.Fatalf("0: seeking=%v target=%v texts=%q", s.seeking, s.seekTarget, tt.Texts())
	}
	s.seeking = false
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.Key0)
	tt.Type("0")
	tt.Frame()
	if s.seeking || a.query != "0" {
		t.Fatalf("typing 0: seeking=%v query=%q", s.seeking, a.query)
	}
}

func TestShortcutSeekStartShortVideos(t *testing.T) {
	t.Parallel()
	a, _, s := newPlayingShortVideo(t)
	tt := ui.NewTester(func(c *ui.Context) { a.playerKeys(c, false, false) }, 800, 450)
	for _, tc := range []struct {
		mode  appMode
		video dy.Video
		want  bool
	}{
		{modeTikTok, dy.Video{ID: "clip"}, true},
		{modeDouyin, dy.Video{ID: localIDPrefix + "clip"}, true},
		{modeDouyin, dy.Video{Live: &dy.Live{}}, false},
		{modeTikTok, dy.Video{Album: &dy.PhotoAlbum{Photos: []dy.Photo{{}, {}}}}, false},
	} {
		a.mode, s.v, a.indicator = tc.mode, tc.video, indicator{}
		s.seeking, s.seekTarget = false, 42*time.Second
		tt.Frame()
		tt.Key(0, ui.Key0)
		tt.Frame()
		if s.seeking != tc.want || (s.seekTarget == 0) != tc.want || (a.indicator.label == "回到开头") != tc.want {
			t.Errorf("mode=%v id=%q: target=%v indicator=%+v", tc.mode, tc.video.ID, s.seekTarget, a.indicator)
		}
	}
}

func TestShortcutSeekStartPip(t *testing.T) {
	t.Parallel()
	a, _, s := newPlayingShortVideo(t)
	a.setPip(true)
	pt := newPipTester(a, 480, 270)
	pt.Frame()
	a.seek(s, 42*time.Second)
	pt.Key(0, ui.Key0)
	pt.Frame()
	if s.seekTarget != 0 || !pt.HasText("回到开头 00:00") {
		t.Fatalf("pip 0: target=%v texts=%q", s.seekTarget, pt.Texts())
	}
}

func TestShortcutSeekStartPlayers(t *testing.T) {
	t.Parallel()
	const mid = 42 * time.Second
	video := map[appMode]*fakeHGVideoPlayer{}
	player := func(mode appMode) players {
		video[mode] = &fakeHGVideoPlayer{dur: time.Minute, pos: mid}
		return players{vp: video[mode]}
	}
	audio := newFakeXMAudioPlayer("audio", time.Minute)
	audio.Seek(mid)
	dp := pluginMode("dongpian")
	plugin := &pluginApp{id: "dongpian", player: &pluginPlayer{pl: player(dp)}, stack: []*pluginPage{{kind: pluginPagePlayer}}}
	a := withRoots(&app{
		pages:   []*page{stub("推荐", 1)},
		hg:      &hgApp{player: &hgPlayer{pl: player(modeHongguo)}, stack: []*hgPage{{kind: hgPagePlayer}}},
		bili:    &biliApp{player: &biliPlayer{pl: player(modeBili)}, stack: []*biliPage{{kind: biliPagePlayer}}},
		yt:      &ytApp{player: &ytPlayer{pl: player(modeYouTube)}, stack: []*ytPage{{kind: ytPagePlayer}}},
		rr:      &rrApp{player: &rrPlayer{pl: player(modeRenren)}, stack: []*rrPage{{kind: rrPagePlayer}}},
		tv:      &tvApp{player: &tvPlayer{pl: player(modeTVBox)}, stack: []*tvPage{{kind: tvPagePlayer}}},
		xm:      &xmApp{player: xmPlayerState{active: true, audio: audio}},
		plugins: map[string]*pluginApp{plugin.id: plugin},
	})
	tt := ui.NewTester(func(c *ui.Context) { a.playerKeys(c, false, false) }, 800, 450)
	for _, mode := range []appMode{modeHongguo, modeBili, modeYouTube, modeRenren, modeTVBox, dp, modeXimalaya} {
		a.mode, a.indicator = mode, indicator{}
		tt.Frame()
		tt.Key(0, ui.Key0)
		tt.Frame()
		pos := audio.Position()
		if mode != modeXimalaya {
			pos = video[mode].Position()
		}
		if pos != 0 || a.indicator.label != "回到开头" || a.indicator.value != "00:00" {
			t.Errorf("mode %v: pos=%v indicator=%+v", mode, pos, a.indicator)
		}
	}

	a.mode = modeBili
	vp := video[modeBili]
	a.bindKey(actSeekStart, keyCombo{0, ui.KeyHome})
	vp.setPos(mid)
	tt.Frame()
	tt.Key(0, ui.Key0)
	tt.KeyRepeat(0, ui.KeyHome)
	tt.Frame()
	if vp.Position() != mid {
		t.Fatal("old binding or auto-repeat triggered seek")
	}
	tt.Key(0, ui.KeyHome)
	tt.Frame()
	if vp.Position() != 0 {
		t.Fatal("Home did not seek after rebinding")
	}

	a.keys = defaultBindings
	a.bili.top().kind = biliPageLive
	a.tv.top().kind, a.tv.player.live = tvPageLive, true
	a.yt.player.video.IsLive, plugin.player.stream.IsLive = true, true
	for _, mode := range []appMode{modeBili, modeTVBox, modeYouTube, dp, modeLive} {
		a.mode, a.indicator = mode, indicator{}
		if video[mode] != nil {
			video[mode].setPos(mid)
		}
		tt.Frame()
		tt.Key(0, ui.Key0)
		tt.Frame()
		if a.indicator.label != "" || (video[mode] != nil && video[mode].Position() != mid) {
			t.Errorf("live mode %v: unexpected seek or indicator %+v", mode, a.indicator)
		}
	}
}

func TestForwardDoesNotRestartFinishedOrUnloadedPlayer(t *testing.T) {
	t.Parallel()
	bp := &biliPlayer{paused: true}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, bili: &biliApp{player: bp, stack: []*biliPage{{kind: biliPagePlayer}}}})
	a.mode = modeBili
	tt := ui.NewTester(func(c *ui.Context) { a.playerKeys(c, false, false) }, 800, 450)
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if !bp.paused || a.fwd.held {
		t.Fatal("tap before load changed playback")
	}
	vp := &fakeHGVideoPlayer{dur: time.Minute, pos: time.Minute}
	bp.pl.vp, bp.finished = vp, true
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if !bp.paused || !bp.finished || vp.Playing() || vp.Position() != time.Minute {
		t.Fatalf("tap after completion: paused=%v finished=%v position=%v", bp.paused, bp.finished, vp.Position())
	}
}

func TestShortVideoPausedForward(t *testing.T) {
	t.Parallel()
	a, tt, s := newPlayingShortVideo(t)
	a.toggle()
	tt.KeyDown(ui.KeyRight)
	tt.Advance(boostHoldDelay)
	if a.paused || a.rate() != 2 || s.seeking {
		t.Fatalf("hold: paused=%v rate=%g seeking=%v", a.paused, a.rate(), s.seeking)
	}
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if a.paused || a.rate() != 1.5 || s.seeking {
		t.Fatalf("release: paused=%v rate=%g seeking=%v", a.paused, a.rate(), s.seeking)
	}
	a.toggle()
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if !a.paused || s.seekTarget != 0 || a.indicator.label != "快退" {
		t.Fatalf("←: paused=%v target=%v indicator=%v", a.paused, s.seekTarget, a.indicator.label)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if a.paused || s.seekTarget != 5*time.Second {
		t.Fatalf("tap: paused=%v target=%v", a.paused, s.seekTarget)
	}
}

func TestSeekKeysIndicator(t *testing.T) {
	t.Parallel()
	a, tt, s := newPlayingShortVideo(t)

	// Short tap → seeks +5s and shows 快进 +5秒 indicator.
	s.seeking, s.seekTarget = false, 0
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if !s.seeking || s.seekTarget != 5*time.Second {
		t.Fatalf("→ tapped: seeking %v to %v; want 5s", s.seeking, s.seekTarget)
	}
	if !tt.HasText("快进") || !tt.HasText("+5秒") {
		t.Fatalf("→ tapped: expected 快进 +5秒 indicator, texts %q", tt.Texts())
	}

	// Short tap ← seeks -5s and shows 快退 -5秒 indicator.
	beforeGen := s.dmGen
	s.seeking, s.seekTarget = false, time.Second
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if s.dmGen <= beforeGen || s.seekTarget != 0 {
		t.Fatalf("← tapped: dmGen %d (want > %d), seekTarget %v (want 0)", s.dmGen, beforeGen, s.seekTarget)
	}
	tt.Frame()
	if !tt.HasText("快退") || !tt.HasText("-5秒") {
		t.Fatalf("← tapped: expected 快退 -5秒 indicator, texts %q", tt.Texts())
	}

	// Holding → for 2x boost and releasing should not trigger 快进 +5秒 indicator.
	a.indicator = indicator{}
	s.seeking, s.seekTarget = false, 0
	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(boostHoldDelay)
	tt.Frame()
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if s.seeking || a.indicator.label != "" {
		t.Fatalf("→ held release: seeking %v, indicator %+v; want no seek/indicator", s.seeking, a.indicator)
	}
}

// #475: holding → uses the player-owned boostHoldDelay (300ms), independent of
// OS key repeat: 350ms hold with zero repeat events enters 2x without seeking;
// <300ms hold seeks +5s on release even if an early OS repeat arrives; release
// from 2x restores the prior speed with zero seek.
func TestForwardHoldTimerIndependentOfOSRepeat(t *testing.T) {
	t.Parallel()
	a, tt, s := newPlayingShortVideo(t)

	// (a) 350ms hold with zero OS repeat events enters 2x boost without seeking.
	s.seeking, s.seekTarget = false, 0
	a.indicator = indicator{}
	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	if a.fwd.boosted || a.rate() != 1.5 || s.seeking {
		t.Fatalf("at 250ms hold: boosted=%v rate=%gx seeking=%v; want no boost/seek before %v", a.fwd.boosted, a.rate(), s.seeking, boostHoldDelay)
	}
	tt.Advance(100 * time.Millisecond) // 350ms total, zero KeyRepeat events
	if !a.fwd.boosted || a.rate() != 2 || s.seeking || !tt.HasText("2 倍速播放中 ▸▸") {
		t.Fatalf("at 350ms hold without repeat: boosted=%v rate=%gx seeking=%v texts=%q", a.fwd.boosted, a.rate(), s.seeking, tt.Texts())
	}

	// (c) Releasing from 2x restores original speed with zero seek and hides capsule.
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if a.fwd.boosted || a.fwd.held || a.rate() != 1.5 || s.seeking || a.indicator.label != "" || tt.HasText("2 倍速播放中 ▸▸") {
		t.Fatalf("release from 2x: boosted=%v held=%v rate=%gx seeking=%v indicator=%+v", a.fwd.boosted, a.fwd.held, a.rate(), s.seeking, a.indicator)
	}

	// (b) <300ms tap seeks +5s on release, even if an early OS KeyRepeat arrives at 150ms.
	s.seeking, s.seekTarget = false, 0
	a.indicator = indicator{}
	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(150 * time.Millisecond)
	tt.KeyRepeat(0, ui.KeyRight)
	tt.Frame()
	if a.fwd.boosted || a.rate() != 1.5 || s.seeking {
		t.Fatalf("early OS repeat at 150ms triggered boost: boosted=%v rate=%gx seeking=%v", a.fwd.boosted, a.rate(), s.seeking)
	}
	tt.Advance(80 * time.Millisecond) // 230ms total (< 300ms)
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if a.fwd.boosted || !s.seeking || s.seekTarget != 5*time.Second || a.rate() != 1.5 {
		t.Fatalf("<300ms release: boosted=%v seeking=%v target=%v rate=%gx; want +5s seek at 1.5x", a.fwd.boosted, s.seeking, s.seekTarget, a.rate())
	}
}

// #472: every long-video player stage shows the top-center 2x boost capsule
// while boosted and hides it when released.
func TestBoostBadgeAcrossLongVideoStages(t *testing.T) {
	t.Parallel()
	const badge = "2 倍速播放中 ▸▸"
	cases := []struct {
		name  string
		stage func(a *app, vp *fakeHGVideoPlayer) func(*ui.Context)
	}{
		{
			name: "Bilibili",
			stage: func(a *app, vp *fakeHGVideoPlayer) func(*ui.Context) {
				bp := &biliPlayer{pl: players{vp: vp}}
				a.mode, a.bili = modeBili, &biliApp{player: bp}
				return func(c *ui.Context) { a.biliStage(c, a.bili, bp, false) }
			},
		},
		{
			name: "YouTube",
			stage: func(a *app, vp *fakeHGVideoPlayer) func(*ui.Context) {
				yp := &ytPlayer{pl: players{vp: vp}}
				a.mode, a.yt = modeYouTube, &ytApp{player: yp}
				return func(c *ui.Context) { a.ytStage(c, a.yt, yp) }
			},
		},
		{
			name: "Renren",
			stage: func(a *app, vp *fakeHGVideoPlayer) func(*ui.Context) {
				rp := &rrPlayer{pl: players{vp: vp}}
				a.mode, a.rr = modeRenren, &rrApp{player: rp}
				return func(c *ui.Context) { a.rrStage(c, a.rr, rp, false) }
			},
		},
		{
			name: "MyTV",
			stage: func(a *app, vp *fakeHGVideoPlayer) func(*ui.Context) {
				tp := &tvPlayer{pl: players{vp: vp}}
				a.mode, a.tv = modeTVBox, &tvApp{player: tp}
				return func(c *ui.Context) { a.tvStage(c, a.tv, tp) }
			},
		},
		{
			name: "Plugin",
			stage: func(a *app, vp *fakeHGVideoPlayer) func(*ui.Context) {
				pl := &pluginPlayer{pl: players{vp: vp}}
				pa := &pluginApp{id: "test", player: pl}
				return func(c *ui.Context) { a.pluginStage(c, pa, pl, false) }
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vp := &fakeHGVideoPlayer{dur: time.Minute}
			a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
			render := tc.stage(a, vp)
			tt := ui.NewTester(func(c *ui.Context) {
				testViewMu.Lock()
				defer testViewMu.Unlock()
				render(c)
			}, 800, 450)
			tt.Frame()
			if tt.HasText(badge) {
				t.Fatalf("%s: boost capsule visible before boost", tc.name)
			}
			a.fwd.boosted = true
			tt.Frame()
			if !tt.HasText(badge) {
				t.Fatalf("%s: boost capsule missing while boosted; texts=%q", tc.name, tt.Texts())
			}
			a.fwd.boosted = false
			tt.Frame()
			if tt.HasText(badge) {
				t.Fatalf("%s: boost capsule remained visible after release", tc.name)
			}
		})
	}
}

func TestShortVideoShortcutsBlockedByModals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		open func(a *app)
	}{
		{"settings", func(a *app) { a.settingsOpen = true }},
		{"hub", func(a *app) { a.hubUI.open = true }},
		{"login", func(a *app) { a.loginOpen = true }},
		{"group", func(a *app) { a.group = groupPreview{open: true, data: &groupDetails{loading: true}} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
			tt := newTester(a)
			tt.Frame()
			tc.open(a)
			tt.Frame()

			p := a.cur()
			a.lastNav = time.Time{}
			tt.Key(0, ui.KeyDown)
			tt.Frame()
			if p.idx != 1-1 {
				t.Fatalf("%s open: Down stepped to idx %d, want 0", tc.name, p.idx)
			}

			a.lastNav = time.Time{}
			tt.Key(0, ui.KeyUp)
			tt.Frame()
			if p.idx != 0 {
				t.Fatalf("%s open: Up stepped to idx %d, want 0", tc.name, p.idx)
			}

			wasPaused := a.paused
			tt.Key(0, ui.KeySpace)
			tt.Frame()
			if a.paused != wasPaused {
				t.Fatalf("%s open: Space toggled paused %v -> %v", tc.name, wasPaused, a.paused)
			}
		})
	}
}

// 红果's keys and 循环切换模式, added later (#194), take no key a user had
// already bound elsewhere.
func TestNewDefaultsYieldToCustomKeys(t *testing.T) {
	t.Parallel()
	b := resolveKeys(map[string]string{"clear": "N", "theater": "M"})
	if b[actClear].name != "N" || len(b[actHGNextDrama].combos) != 0 || b[actTheater].name != "M" || len(b[actCycleMode].combos) != 0 {
		t.Fatalf("clear %q 换一部 %q theater %q 循环切换模式 %q", b[actClear].name, b[actHGNextDrama].name, b[actTheater].name, b[actCycleMode].name)
	}
	if d := resolveKeys(nil); d[actHGNextDrama].name != "N" || d[actCycleMode].name != "M" || d[actSplit].name != "T" {
		t.Fatalf("defaults: 换一部 %q 循环切换模式 %q 分屏 %q", d[actHGNextDrama].name, d[actCycleMode].name, d[actSplit].name)
	}
	if b := resolveKeys(map[string]string{"like": "T"}); b[actLike].name != "T" || len(b[actSplit].combos) != 0 { // #288
		t.Fatalf("T bound to 点赞 before 分屏 had it: 点赞 %q 分屏 %q", b[actLike].name, b[actSplit].name)
	}
}

// #331: a mouse's side button binds in 快捷键 as a key does, and then does
// its action rather than going back; the settings read it back.
func TestMouseSideButtonBinds(t *testing.T) {
	t.Parallel()
	a, tt, _ := newPlayingShortVideo(t)
	a.settingsFile = filepath.Join(t.TempDir(), "settings.json")
	a.pages = append(a.pages, stub("@作者", 1))
	a.pages[1].list = a.pages[0].list
	a.openSettings(settingsKeys)
	tt.Frame()
	tvClickScrolled(t, a, tt, "修改打开/关闭评论的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if a.keyRec != nil || !a.settingsOpen || a.bound(actComments).name != "鼠标侧键（后退）" {
		t.Fatalf("side button while recording: recording %v, 设置 open %v, 评论 %q", a.keyRec, a.settingsOpen, a.bound(actComments).name)
	}
	a.settingsOpen = false
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if a.sheet == nil || len(a.pages) != 2 {
		t.Fatalf("side button bound to 评论: comments open %v, %d pages; want them open, nothing gone back", a.sheet != nil, len(a.pages))
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.bound(actComments).name != "鼠标侧键（后退）" {
		t.Fatalf("read back: %v", next.keyOverrides)
	}
}

// #391: Space single tap pauses/resumes; double tap within doubleClickWait
// likes without unliking, bursts a centered heart, keeps playback state, and
// a third quick tap repeats the heart without pausing.
func TestSpaceDoubleTapLikesShortVideo(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 2)
	p.list[0].v = dy.Video{ID: "v1", Author: "作者", Likes: 10}
	p.list[1].v = dy.Video{ID: "live1", Author: "主播", Live: &dy.Live{RoomID: "r1"}}
	ready(t, p.list[0])
	ready(t, p.list[1])

	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 8)})
	sent := make(chan bool, 4)
	a.setLiked = func(id string, on bool) error {
		if id != "v1" {
			t.Errorf("unexpected setLiked id %q", id)
		}
		sent <- on
		return nil
	}
	tt := newTester(a)
	tt.Frame()
	s := p.list[0]

	// 1. Single tap pauses, waiting past doubleClickWait and tapping again resumes without liking.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.paused || s.v.Liked || len(sent) != 0 {
		t.Fatalf("single tap pause: paused=%v liked=%v sent=%d", a.paused, s.v.Liked, len(sent))
	}
	tt.Advance(doubleClickWait + 20*time.Millisecond)
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if a.paused || s.v.Liked || len(sent) != 0 {
		t.Fatalf("single tap resume: paused=%v liked=%v sent=%d", a.paused, s.v.Liked, len(sent))
	}
	tt.Advance(doubleClickWait + 20*time.Millisecond)

	// 2. Double tap while playing: likes v1, bursts centered heart, stays playing.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if a.paused || !s.v.Liked || s.v.Likes != 11 || len(sent) != 1 || !<-sent {
		t.Fatalf("double tap while playing: paused=%v liked=%v likes=%d sent=%d", a.paused, s.v.Liked, s.v.Likes, len(sent))
	}
	if a.likeHeart.slot != s || !a.likeHeart.centered || a.pictureBounds.W <= 0 || a.likeHeart.x != a.pictureBounds.W/2 || a.likeHeart.y != a.pictureBounds.H/2 {
		t.Fatalf("centered likeHeart = %+v bounds = %+v", a.likeHeart, a.pictureBounds)
	}
	heartID := a.likeHeart.id

	// 3. Third quick tap keeps playing, does not unlike, and bursts another heart.
	tt.Advance(100 * time.Millisecond)
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if a.paused || !s.v.Liked || s.v.Likes != 11 || len(sent) != 0 || a.likeHeart.id <= heartID {
		t.Fatalf("third quick tap: paused=%v liked=%v likes=%d sent=%d heartID=%d->%d", a.paused, s.v.Liked, s.v.Likes, len(sent), heartID, a.likeHeart.id)
	}

	// 4. Double tap on an already-liked video while paused keeps it paused and does not unlike.
	tt.Advance(doubleClickWait + 20*time.Millisecond)
	tt.Key(0, ui.KeySpace) // single tap -> pause
	tt.Frame()
	if !a.paused {
		t.Fatal("expected single tap to pause before paused double-tap check")
	}
	tt.Advance(doubleClickWait + 20*time.Millisecond)
	heartID = a.likeHeart.id
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	tt.Advance(80 * time.Millisecond)
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.paused || !s.v.Liked || s.v.Likes != 11 || len(sent) != 0 || a.likeHeart.id <= heartID {
		t.Fatalf("double tap while paused: paused=%v liked=%v likes=%d sent=%d", a.paused, s.v.Liked, s.v.Likes, len(sent))
	}

	// 5. Live room in short-video feed: Space toggles immediately with no like.
	a.play(p, 1)
	a.paused = false
	tt.Frame()
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.paused || len(sent) != 0 {
		t.Fatalf("live room Space: paused=%v sent=%d", a.paused, len(sent))
	}
}

// #391: Holding Space produces auto-repeat events and must never trigger a
// false double-tap like; only two real press-release-press taps count.
func TestSpaceHoldRepeatDoesNotFalseDoubleTapLike(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	p.list[0].v = dy.Video{ID: "v1", Author: "作者", Likes: 5}
	ready(t, p.list[0])

	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 8)})
	var likedCalls atomic.Int32
	a.setLiked = func(string, bool) error {
		likedCalls.Add(1)
		return nil
	}
	tt := newTester(a)
	tt.Frame()
	s := p.list[0]

	// Hold Space down and emit multiple auto-repeat frames within doubleClickWait.
	tt.KeyDown(ui.KeySpace)
	tt.Frame()
	if !a.paused {
		t.Fatal("initial KeyDown did not pause")
	}
	for range 4 {
		tt.Advance(30 * time.Millisecond)
		tt.KeyRepeat(0, ui.KeySpace)
		tt.Frame()
	}
	if !a.paused || s.v.Liked || likedCalls.Load() != 0 || a.likeHeart.slot != nil {
		t.Fatalf("held Space triggered false double-tap: paused=%v liked=%v calls=%d heart=%+v", a.paused, s.v.Liked, likedCalls.Load(), a.likeHeart)
	}

	// Release Space and perform a genuine second press within doubleClickWait -> likes and restores playing state.
	tt.KeyUp(ui.KeySpace)
	tt.Frame()
	tt.Advance(40 * time.Millisecond)
	tt.KeyDown(ui.KeySpace)
	tt.Frame()
	tt.KeyUp(ui.KeySpace)
	tt.Frame()
	if a.paused || !s.v.Liked || likedCalls.Load() != 1 || a.likeHeart.slot != s {
		t.Fatalf("real second tap after release failed: paused=%v liked=%v calls=%d heart=%+v", a.paused, s.v.Liked, likedCalls.Load(), a.likeHeart)
	}
}

// #391: Non-short-video modes keep instant Space play/pause with no delay.
func TestSpaceNonShortVideoInstantToggle(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.play.Subs = nil
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	if a.tv.player.paused {
		t.Fatal("expected MyTV player to start playing")
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.tv.player.paused {
		t.Fatal("MyTV Space did not pause immediately")
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if a.tv.player.paused || a.likeHeart.slot != nil {
		t.Fatalf("MyTV second Space: paused=%v likeHeart=%+v", a.tv.player.paused, a.likeHeart)
	}
}

func TestFQCommentAndParaBubbleShortcuts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const (
		bookID = "7400000000000000487"
		ch1ID  = "7400000000000001487"
	)
	var summaryHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "段评测试书", "作者甲", "第一章 测试", "", "", []string{"第一段内容。"}, nil))
		case "/novel/commentapi/idea/list/" + ch1ID + "/v1/":
			summaryHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code":0,"data":{"data":{"0":{"count":42,"is_author_comment":false}}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	a, tt := newFQTestApp(t, srv)
	a.loadSettings(settingsPath)
	tt.SetSize(1080, 720)
	a.switchMode(modeFanqie)

	// Start with paragraph bubbles OFF so chapter load skips summary fetch until Shift+C enables it.
	a.fqSetParaBubblesOff(true)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil && a.fq.reader.itemID == ch1ID }, "chapter load")
	tt.Frame()
	if summaryHits.Load() != 0 {
		t.Fatalf("expected 0 summary requests while bubbles off, got %d", summaryHits.Load())
	}

	// Shift+C turns paragraph bubbles ON, shows toast, lazy-loads summary, and persists setting.
	tt.Key(ui.Shift, ui.KeyC)
	tt.Frame()
	if a.fq.paraBubblesOff {
		t.Fatal("Shift+C did not turn paragraph bubbles on")
	}
	if !tt.HasText("已开启段评气泡") {
		t.Fatalf("expected toast 已开启段评气泡, texts=%q", tt.Texts())
	}
	waitFQ(t, a, tt, func() bool { return a.fq.reader.comments.summary != nil }, "lazy comment summary load")
	tt.Frame()
	if _, ok := tt.Find("段评 42"); !ok {
		t.Fatalf("expected 段评 42 bubble after Shift+C enable, texts=%q", tt.Texts())
	}

	// Second Shift+C turns paragraph bubbles OFF, shows toast, hides bubble, and saves fqParaBubbles=false.
	tt.Key(ui.Shift, ui.KeyC)
	tt.Frame()
	if !a.fq.paraBubblesOff || !tt.HasText("已关闭段评气泡") {
		t.Fatalf("after second Shift+C: off=%v texts=%q", a.fq.paraBubblesOff, tt.Texts())
	}
	if _, ok := tt.Find("段评 42"); ok {
		t.Fatal("expected 段评 42 bubble hidden after Shift+C disable")
	}
	flushTestSettings(t, a)
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"fqParaBubbles": false`) {
		t.Fatalf("expected fqParaBubbles=false persisted in settings.json:\n%s", raw)
	}

	// Default C toggles comments panel open and closed.
	tt.Key(0, ui.KeyC)
	tt.Frame()
	if !a.fq.reader.comments.open {
		t.Fatal("default C did not open comments panel")
	}
	tt.Key(0, ui.KeyC)
	tt.Frame()
	if a.fq.reader.comments.open {
		t.Fatal("second C did not close comments panel")
	}

	// Custom rebinding in Settings works for both actFQComments and actFQParaBubbles.
	a.bindKey(actFQComments, keyCombo{0, ui.KeyU})
	a.bindKey(actFQParaBubbles, keyCombo{ui.Shift, ui.KeyU})
	tt.Frame()

	// Old defaults no longer trigger.
	tt.Key(0, ui.KeyC)
	tt.Key(ui.Shift, ui.KeyC)
	tt.Frame()
	if a.fq.reader.comments.open || !a.fq.paraBubblesOff {
		t.Fatalf("old defaults still fired after rebinding: open=%v bubblesOff=%v", a.fq.reader.comments.open, a.fq.paraBubblesOff)
	}

	// New custom keys trigger both actions.
	tt.Key(0, ui.KeyU)
	tt.Frame()
	if !a.fq.reader.comments.open {
		t.Fatal("rebound U did not open comments panel")
	}
	tt.Key(0, ui.KeyU)
	tt.Frame()
	if a.fq.reader.comments.open {
		t.Fatal("rebound U did not close comments panel")
	}
	tt.Key(ui.Shift, ui.KeyU)
	tt.Frame()
	if a.fq.paraBubblesOff || !tt.HasText("已开启段评气泡") {
		t.Fatalf("rebound Shift+U did not toggle bubbles on: off=%v texts=%q", a.fq.paraBubblesOff, tt.Texts())
	}

	// Persist and verify reload of custom bindings.
	flushTestSettings(t, a)
	reloaded := &app{}
	reloaded.loadSettings(settingsPath)
	if reloaded.bound(actFQComments).name != "U" || reloaded.bound(actFQParaBubbles).name != "Shift + U" {
		t.Fatalf("reloaded bindings mismatch: comments=%q bubbles=%q",
			reloaded.bound(actFQComments).name, reloaded.bound(actFQParaBubbles).name)
	}

	// Verify 设置 → 快捷键 → 番茄小说阅读 displays both actions.
	a.openSettings(settingsKeys)
	tt.Frame()
	if err := tt.Click("番茄阅读"); err != nil {
		t.Fatalf("click 番茄阅读 scope filter in settings: %v", err)
	}
	tt.Frame()
	if !tt.HasText("番茄小说阅读") || !tt.HasText("打开/收起评论面板") || !tt.HasText("开启/关闭段评气泡") {
		t.Fatalf("settings shortcut group missing new Fanqie comment actions: %q", tt.Texts())
	}
}
