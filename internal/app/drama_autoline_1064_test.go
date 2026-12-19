package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/media"
	"douyin/internal/plugin"
	"douyin/internal/rr"
	"douyin/internal/tvbox"
	"github.com/egoist/mygo/ui"
)

// #1064: 影视剧集自动换线路 is on in a new settings.json and in one written
// before it existed, and its off persists.
func TestDramaAutoLineSettingDefaultsOnAndPersists(t *testing.T) {
	dir := t.TempDir()
	fresh := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	fresh.loadSettings(filepath.Join(dir, "new.json"))
	if !fresh.dramaAutoLine() {
		t.Fatal("a new settings.json turned 自动换线路 off")
	}
	legacy := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacy, []byte(`{"autoNext":true,"turnToastsOff":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := &app{}
	old.loadSettings(legacy)
	if !old.dramaAutoLine() {
		t.Fatal("a settings.json from before 自动换线路 turned it off")
	}
	old.dramaAutoLineOff = true
	flushTestSettings(t, old)
	if b, _ := os.ReadFile(legacy); !strings.Contains(string(b), `"dramaAutoLineOff": true`) && !strings.Contains(string(b), `"dramaAutoLineOff":true`) {
		t.Fatalf("off not saved: %s", b)
	}
	reloaded := &app{}
	reloaded.loadSettings(legacy)
	if reloaded.dramaAutoLine() {
		t.Fatal("自动换线路 off not persisted")
	}
	reloaded.dramaAutoLineOff = false
	flushTestSettings(t, reloaded)
	again := &app{}
	again.loadSettings(legacy)
	if !again.dramaAutoLine() {
		t.Fatal("自动换线路 back on not persisted")
	}
}

// darkPluginVideo is a stream that opened but has shown no picture.
type darkPluginVideo struct{ *fakePluginClockVideo }

func (darkPluginVideo) PictureReady() bool { return false }

// pluginLineRig opens the fake 懂片帝's lines as how says: "fail" to open,
// "dark" with no picture, else playing. Its clock moves only by step.
type pluginLineRig struct {
	t     *testing.T
	a     *app
	tt    *ui.Tester
	p     *pluginApp
	clock time.Time

	mu     sync.Mutex
	opened []string
}

const (
	dpPrimary = "https://cdn.example.com/bytevod-lv3/" // + episode token
	dp4K      = "https://cdn.example.com/tk_4k.mp4"
	dpMD      = "https://play.example.com/index.m3u8"
	dpS       = "https://cdn.example.com/tk_s.mp4"
)

func newPluginLineRig(t *testing.T, autoOff bool, how func(url string) string) *pluginLineRig {
	r := &pluginLineRig{t: t, clock: time.Unix(1_800_000_000, 0)}
	r.a = withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 256),
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
		openPluginStream: func(_ context.Context, rawURL string, _ media.StreamOptions, _ bool) (players, error) {
			r.mu.Lock()
			r.opened = append(r.opened, rawURL)
			r.mu.Unlock()
			switch how(rawURL) {
			case "fail":
				return players{}, errors.New("media: simulated dead line")
			case "dark":
				return players{vp: darkPluginVideo{newFakePluginClockVideo(20 * time.Minute)}}, nil
			}
			return players{vp: newFakePluginClockVideo(20 * time.Minute)}, nil
		},
	})
	r.a.now = func() time.Time { return r.clock }
	r.a.dramaAutoLineOff = autoOff
	registerFakeDPPlugin(r.a)
	r.tt = newTester(r.a)
	r.a.switchMode(pluginMode("dongpian"))
	r.tt.Frame()
	r.p = r.a.ensurePlugin("dongpian")
	r.a.pluginOpenCardFor(r.p, plugin.CatalogCard{ID: "av_fanren_s1", Title: "凡人修仙传"})
	return r
}

func (r *pluginLineRig) pl() *pluginPlayer { return r.p.player }

// settle runs what the player posted until cond holds.
func (r *pluginLineRig) settle(what string, cond func() bool) {
	r.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		for len(r.a.posted) > 0 {
			(<-r.a.posted)()
		}
		r.tt.Frame()
		if r.pl() != nil && cond() {
			return
		}
	}
	r.t.Fatalf("timed out waiting for %s; texts=%q", what, r.tt.Texts())
}

// step moves the clock on by d and lets the player see it.
func (r *pluginLineRig) step(d time.Duration) {
	r.clock = r.clock.Add(d)
	for len(r.a.posted) > 0 {
		(<-r.a.posted)()
	}
	if pl := r.pl(); pl != nil {
		r.a.pluginTick(r.p, pl, pl.at(), pl.duration())
	}
	r.tt.Frame()
}

func (r *pluginLineRig) urls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.opened...)
}

func (r *pluginLineRig) playing(url string) bool {
	pl := r.pl()
	return !pl.loading && pl.pl.vp != nil && pl.stream.StreamURL == url
}

func TestPluginAutoLineMovesOnFromALineWithNoPicture(t *testing.T) {
	r := newPluginLineRig(t, false, func(u string) string {
		if strings.HasPrefix(u, dpPrimary) {
			return "dark"
		}
		return "ok"
	})
	r.settle("primary opened", func() bool { return r.pl().pl.vp != nil && !r.pl().loading })
	r.step(0)
	r.step(4900 * time.Millisecond)
	if got := r.urls(); len(got) != 1 {
		t.Fatalf("moved on before 5 s: %q", got)
	}
	r.step(200 * time.Millisecond)
	if !r.tt.HasText(autoLineStatus("专享4K-Y")) {
		t.Fatalf("no notice of the switch: %q", r.tt.Texts())
	}
	r.settle("next line playing", func() bool { return r.playing(dp4K) })
	r.step(10 * time.Second)
	if got := r.urls(); len(got) != 2 || got[1] != dp4K || r.pl().errMsg != "" {
		t.Fatalf("opened %q err %q", got, r.pl().errMsg)
	}
}

func TestPluginAutoLineStopsOnceEveryLineFailed(t *testing.T) {
	r := newPluginLineRig(t, false, func(string) string { return "fail" })
	r.settle("every line failed", func() bool { return r.pl().errMsg != "" })
	for range 3 {
		r.step(10 * time.Second)
	}
	got := r.urls()
	seen := map[string]int{}
	for _, u := range got {
		seen[u]++
	}
	if len(got) != 3 || seen[dp4K] != 1 || seen[dpMD] != 1 || !strings.Contains(r.pl().errMsg, "3 条线路都试过了") {
		t.Fatalf("opened %q, error %q", got, r.pl().errMsg)
	}
}

func TestPluginAutoLineStopsAfterOneRoundWithNoPicture(t *testing.T) {
	r := newPluginLineRig(t, false, func(string) string { return "dark" })
	r.settle("primary opened", func() bool { return r.pl().pl.vp != nil && !r.pl().loading })
	for range 12 {
		r.step(0)
		r.step(dramaLineWait)
		r.settle("line settled", func() bool { return !r.pl().loading })
	}
	got := r.urls()
	if len(got) != 3 || got[1] != dp4K || got[2] != dpMD || r.pl().pl.vp != nil || !strings.Contains(r.pl().errMsg, "条线路都试过了") {
		t.Fatalf("opened %q, vp %v, error %q", got, r.pl().pl.vp, r.pl().errMsg)
	}
}

func TestPluginAutoLineOffKeepsTheLine(t *testing.T) {
	r := newPluginLineRig(t, true, func(u string) string {
		if strings.HasPrefix(u, dpPrimary) {
			return "fail"
		}
		return "ok"
	})
	r.settle("primary failed", func() bool { return r.pl().errMsg != "" })
	r.step(10 * time.Second)
	if got := r.urls(); len(got) != 1 || strings.Contains(r.pl().errMsg, "条线路都试过了") {
		t.Fatalf("switched with 自动换线路 off: %q %q", got, r.pl().errMsg)
	}

	dark := newPluginLineRig(t, true, func(string) string { return "dark" })
	dark.settle("primary opened", func() bool { return dark.pl().pl.vp != nil && !dark.pl().loading })
	dark.step(0)
	dark.step(time.Minute)
	if got := dark.urls(); len(got) != 1 {
		t.Fatalf("switched a dark line with 自动换线路 off: %q", got)
	}
}

func TestPluginAutoLineWaitStopsForPauseAndAPickedLine(t *testing.T) {
	r := newPluginLineRig(t, false, func(u string) string {
		if u == dp4K {
			return "ok"
		}
		return "dark"
	})
	r.settle("primary opened", func() bool { return r.pl().pl.vp != nil && !r.pl().loading })
	r.step(0)
	r.step(3 * time.Second)
	r.a.pluginTogglePlayFor(r.p) // the user pauses
	if !r.pl().paused {
		t.Fatal("not paused")
	}
	r.step(time.Minute)
	if got := r.urls(); len(got) != 1 {
		t.Fatalf("switched while paused: %q", got)
	}
	r.a.pluginTogglePlayFor(r.p)
	r.step(0)
	r.step(3 * time.Second)

	// The user picks 魔都资源: its own wait starts, the old one is gone.
	r.a.pluginSelectLine(r.p, r.pl(), r.pl().lines[2])
	r.settle("picked line playing", func() bool { return r.playing(dpMD) })
	r.step(0)
	r.step(3 * time.Second)
	if got := r.urls(); len(got) != 2 {
		t.Fatalf("switched within the picked line's 5 s: %q", got)
	}
	// The round goes on from the picked line, round to 1080P-官方S (the
	// primary's address, dark again), then 专享4K-Y.
	r.step(2100 * time.Millisecond)
	r.settle("1080P-官方S", func() bool { return len(r.urls()) == 3 && !r.pl().loading })
	r.step(0)
	r.step(dramaLineWait)
	r.settle("专享4K-Y", func() bool { return r.playing(dp4K) })
	if got := r.urls(); len(got) != 4 || !strings.HasPrefix(got[2], dpPrimary) || got[3] != dp4K {
		t.Fatalf("opened %q", got)
	}
}

// tvRouteService plays each route's episode at its own address.
type tvRouteService struct{ *fakeTVService }

func (s tvRouteService) Play(ctx context.Context, site tvbox.Site, flag, epURL string) (*tvbox.PlayResult, error) {
	res, err := s.fakeTVService.Play(ctx, site, flag, epURL)
	if res != nil {
		res.URL = "http://cdn/" + epURL + ".m3u8"
	}
	return res, err
}

type darkHGVideo struct{ *fakeHGVideoPlayer }

func (darkHGVideo) PictureReady() bool { return false }

func newTVLineApp(t *testing.T, autoOff bool, dark func(url string) bool) (*app, *ui.Tester, *time.Time, func() []string) {
	svc := newFakeTVService()
	svc.play.Subs = nil
	// 备用 lists its episodes the other way round.
	svc.detail.Routes = append(svc.detail.Routes, tvbox.PlayRoute{Flag: "备用", Episodes: []tvbox.Episode{{Name: "第2集", URL: "b2"}, {Name: "第1集", URL: "b1"}}})
	a, tt, _ := newTVTestApp(t, tvRouteService{svc})
	clock := time.Unix(1_800_000_000, 0)
	a.now = func() time.Time { return clock }
	a.dramaAutoLineOff = autoOff
	var mu sync.Mutex
	var opened []string
	a.openTVStream = func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool, _ bool) (players, error) {
		mu.Lock()
		opened = append(opened, rawURL)
		mu.Unlock()
		fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 40 * time.Minute, volume: 1, speed: 1}
		if dark(rawURL) {
			return players{vp: darkHGVideo{fp}}, nil
		}
		return players{vp: fp}, nil
	}
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	return a, tt, &clock, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), opened...)
	}
}

func tvStep(a *app, tt *ui.Tester, clock *time.Time, d time.Duration) {
	*clock = clock.Add(d)
	if tp := a.tv.player; tp != nil {
		a.tvTick(tp, tp.at(), tp.duration())
	}
	tt.Frame()
}

func TestTVAutoLineMovesOnFromARouteWithNoPicture(t *testing.T) {
	a, tt, clock, opened := newTVLineApp(t, false, func(u string) bool { return strings.Contains(u, "/q") || strings.Contains(u, "/o") })
	a.tvOpenVodAt("alist", tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"}, 0, "夸克原画", 0)
	waitTV(t, a, tt, "opened", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tvStep(a, tt, clock, 0)
	tvStep(a, tt, clock, 4900*time.Millisecond)
	if got := opened(); len(got) != 1 {
		t.Fatalf("moved on before 5 s: %q", got)
	}
	tvStep(a, tt, clock, 200*time.Millisecond)
	if !tt.HasText(autoLineStatus("115直连")) {
		t.Fatalf("no notice of the switch: %q", tt.Texts())
	}
	// 115直连 shows nothing either; 备用's 第1集 is its second episode.
	waitTV(t, a, tt, "115直连", func() bool { return a.tv.player.pl.vp != nil && a.tv.player.routeIdx == 1 })
	tvStep(a, tt, clock, 0)
	tvStep(a, tt, clock, dramaLineWait)
	waitTV(t, a, tt, "备用", func() bool { return a.tv.player.pl.vp != nil && a.tv.player.routeIdx == 2 })
	tvStep(a, tt, clock, 0)
	tvStep(a, tt, clock, time.Minute)
	got := opened()
	if strings.Join(got, ",") != "http://cdn/q1.m3u8,http://cdn/o1.m3u8,http://cdn/b1.m3u8" || a.tv.player.errMsg != "" || a.tv.player.epIdx != 1 {
		t.Fatalf("opened %q, episode %d, error %q", got, a.tv.player.epIdx, a.tv.player.errMsg)
	}
}

func TestTVAutoLineStopsAfterOneRoundAndOff(t *testing.T) {
	a, tt, clock, opened := newTVLineApp(t, false, func(string) bool { return true })
	a.tvOpenVodAt("alist", tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"}, 0, "夸克原画", 0)
	for range 8 {
		waitTV(t, a, tt, "route settled", func() bool { return a.tv.player != nil && !a.tv.player.loading })
		tvStep(a, tt, clock, 0)
		tvStep(a, tt, clock, dramaLineWait)
	}
	if got := opened(); len(got) != 3 || a.tv.player.pl.vp != nil || !strings.Contains(a.tv.player.errMsg, "3 条线路都试过了") {
		t.Fatalf("opened %q, error %q", got, a.tv.player.errMsg)
	}
	// A route picked by hand starts a new round.
	a.tvPlayEpisode(0, 0, 0)
	waitTV(t, a, tt, "picked route", func() bool { return a.tv.player.pl.vp != nil })
	if got := opened(); len(got) != 4 || a.tv.player.errMsg != "" {
		t.Fatalf("a picked route did not play: %q %q", got, a.tv.player.errMsg)
	}

	off, offTT, offClock, offOpened := newTVLineApp(t, true, func(string) bool { return true })
	off.tvOpenVodAt("alist", tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"}, 0, "夸克原画", 0)
	waitTV(t, off, offTT, "opened", func() bool { return off.tv.player != nil && off.tv.player.pl.vp != nil })
	tvStep(off, offTT, offClock, 0)
	tvStep(off, offTT, offClock, time.Minute)
	if got := offOpened(); len(got) != 1 {
		t.Fatalf("switched with 自动换线路 off: %q", got)
	}
}

// 人人视频's lines are its main CDN and its backup: a main line with no
// picture for 5 s moves to the backup once, and a dark backup stops there.
func TestRRAutoLineMovesToTheBackupOnce(t *testing.T) {
	for _, tc := range []struct {
		name       string
		off        bool
		backupDark bool
		want       []string
		stopped    bool
	}{
		{name: "backup plays", want: []string{"main", "ali"}},
		{name: "backup dark too", backupDark: true, want: []string{"main", "ali"}, stopped: true},
		{name: "off", off: true, want: []string{"main"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &stubRRService{
				dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
					return rr.DramaDetail{
						Drama:    rr.Drama{ID: dramaID, Title: "绝命毒师"},
						Episodes: []rr.Episode{{ID: "ep1", SID: "438434", EpisodeNo: 1, Title: "试播集"}},
					}, nil
				},
				resolvePlayFn: func(_ context.Context, dramaID, sid, quality string, ali bool) (rr.Playback, error) {
					return rr.Playback{DramaID: dramaID, EpisodeSID: sid, Quality: "HD", URL: "https://cdn.example/" + onOff(ali, "ali", "main"), Duration: 45 * time.Minute}, nil
				},
			}
			var mu sync.Mutex
			var opened []string
			a, tt, _ := newRRTestApp(t, svc, func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
				name := strings.TrimPrefix(rawURL, "https://cdn.example/")
				mu.Lock()
				opened = append(opened, name)
				mu.Unlock()
				fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 45 * time.Minute, volume: 1, speed: 1}
				if name == "main" || tc.backupDark {
					return players{vp: darkHGVideo{fp}}, nil
				}
				return players{vp: fp}, nil
			})
			clock := time.Unix(1_800_000_000, 0)
			a.now = func() time.Time { return clock }
			a.dramaAutoLineOff = tc.off
			a.switchMode(modeRenren)
			a.rrOpenDrama(rr.Drama{ID: "d1", Title: "绝命毒师"})
			tick := func(d time.Duration) {
				clock = clock.Add(d)
				if rp := a.rr.player; rp != nil {
					a.rrTick(rp, rp.at(), rp.duration())
				}
			}
			for range 4 {
				waitRRPost(t, a, tt, func() bool {
					rp := a.rr.player
					return rp != nil && !rp.loading && (rp.pl.vp != nil || rp.errMsg != "")
				})
				tick(0)
				tick(dramaLineWait)
			}
			waitRRPost(t, a, tt, func() bool { return !a.rr.player.loading })
			mu.Lock()
			got := strings.Join(opened, ",")
			mu.Unlock()
			rp := a.rr.player
			if got != strings.Join(tc.want, ",") || tc.stopped != (rp.pl.vp == nil && strings.Contains(rp.errMsg, "2 条线路都试过了")) {
				t.Fatalf("opened %s, vp %v, error %q", got, rp.pl.vp, rp.errMsg)
			}
		})
	}
}
