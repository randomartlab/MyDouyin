package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/plugin"
	"douyin/internal/rr"
	"douyin/internal/tvbox"
)

// → tapped again and again in a video's last seconds used to clamp each seek
// to a second before the end. Media Foundation may never confirm a seek that
// close to the end and goes on reporting its target, which every end check
// stands short of, so the episode never ended (#739). fakeHGVideoPlayer
// behaves that way: a seek sets its position, which then stands still.
func TestTailSeeksEndTheEpisode(t *testing.T) {
	t.Parallel()
	const dur = time.Minute
	type mode struct {
		vp       *fakeHGVideoPlayer
		tick     func()
		finished func() bool
		paused   func() *bool
	}
	setup := func(a *app) map[appMode]mode {
		modes := map[appMode]mode{}
		vp := func() *fakeHGVideoPlayer { return &fakeHGVideoPlayer{dur: dur, pos: dur - 3*time.Second} }

		hp := &hgPlayer{pl: players{vp: vp()}, episodes: []hg.Episode{{ID: "1"}, {ID: "2"}}}
		a.hg = &hgApp{player: hp, stack: []*hgPage{{kind: hgPagePlayer}}}
		modes[modeHongguo] = mode{hp.pl.vp.(*fakeHGVideoPlayer), func() { a.hgTick(hp, hp.at(), hp.duration()) }, func() bool { return hp.finished }, func() *bool { return &hp.paused }}

		bp := &biliPlayer{pl: players{vp: vp()}, detail: bili.VideoDetail{Pages: []bili.Page{{Index: 1}, {Index: 2}}}}
		a.bili = &biliApp{player: bp, stack: []*biliPage{{kind: biliPagePlayer}}}
		modes[modeBili] = mode{bp.pl.vp.(*fakeHGVideoPlayer), func() { a.biliTick(bp, bp.at(), bp.duration()) }, func() bool { return bp.finished }, func() *bool { return &bp.paused }}

		rp := &rrPlayer{pl: players{vp: vp()}, detail: rr.DramaDetail{Episodes: []rr.Episode{{}, {}}}}
		a.rr = &rrApp{player: rp, stack: []*rrPage{{kind: rrPagePlayer}}}
		modes[modeRenren] = mode{rp.pl.vp.(*fakeHGVideoPlayer), func() { a.rrTick(rp, rp.at(), rp.duration()) }, func() bool { return rp.finished }, func() *bool { return &rp.paused }}

		tp := &tvPlayer{pl: players{vp: vp()}, detail: tvbox.VodDetail{Routes: []tvbox.PlayRoute{{Episodes: []tvbox.Episode{{Index: 1}, {Index: 2}}}}}}
		a.tv = &tvApp{player: tp, stack: []*tvPage{{kind: tvPagePlayer}}}
		modes[modeTVBox] = mode{tp.pl.vp.(*fakeHGVideoPlayer), func() { a.tvTick(tp, tp.at(), tp.duration()) }, func() bool { return tp.finished }, func() *bool { return &tp.paused }}

		dp := pluginMode("dongpian")
		pl := &pluginPlayer{pl: players{vp: vp()}, episodes: []plugin.EpisodeItem{{ID: "1"}, {ID: "2"}}}
		p := &pluginApp{id: "dongpian", player: pl, stack: []*pluginPage{{kind: pluginPagePlayer}}}
		a.plugins = map[string]*pluginApp{p.id: p}
		modes[dp] = mode{pl.pl.vp.(*fakeHGVideoPlayer), func() { a.pluginTick(p, pl, pl.at(), pl.duration()) }, func() bool { return pl.finished }, func() *bool { return &pl.paused }}
		return modes
	}

	for _, paused := range []bool{false, true} {
		a := withRoots(&app{pages: []*page{stub("推荐", 1)}, autoNext: true})
		modes := setup(a)
		tt := ui.NewTester(func(c *ui.Context) { a.playerKeys(c, false, false) }, 800, 450)
		for m, md := range modes {
			a.mode = m
			*md.paused() = paused
			for i := range 3 { // the second tap is now during playback
				if i == 1 && paused && (*md.paused() || !md.vp.Playing() || md.finished() || md.vp.Position() != dur-time.Second) {
					t.Errorf("mode %v: first paused tap should resume at the last second, playing=%v finished=%v pos=%v", m, md.vp.Playing(), md.finished(), md.vp.Position())
				}
				tt.Key(0, ui.KeyRight)
				tt.Frame()
				md.tick()
			}
			for range 5 { // and then let it play on: the picture stands at the last seek
				md.tick()
			}
			if !md.finished() {
				t.Errorf("mode %v: still playing at %v after → ran into the end; seeks %v", m, md.vp.Position(), md.vp.seeks)
			}
		}
	}
}

// The feed's videos loop: a seek running into the end loops back to the
// start as playing on would, and 连播 takes it for the end (#739).
func TestShortVideoTailSeekLoops(t *testing.T) {
	t.Parallel()
	for _, autoNext := range []bool{true, false} {
		a := &app{autoNext: autoNext}
		s := &slot{v: dy.Video{ID: "v", Duration: 20 * time.Second}, players: players{dec: &paced{}}}
		s.dec.done.Store(int64(17 * time.Second))
		a.seek(s, s.at()+5*time.Second) // → tapped; the engine reports the seek's target
		s.dec.done.Store(s.dec.to.Load() - 1)
		next := false
		for range 5 {
			next = a.watch(s, s.at()) || next
		}
		if next != autoNext || s.at() != 0 {
			t.Errorf("连播 %v: advanced %v at %v; want advanced %v from a loop to 0", autoNext, next, s.at(), autoNext)
		}
	}
}
