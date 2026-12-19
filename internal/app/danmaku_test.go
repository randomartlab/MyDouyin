package app

import (
	"fmt"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/rr"

	"github.com/egoist/mygo/ui"
)

func TestDanmakuFieldPruneBounded(t *testing.T) {
	t.Parallel()
	a := &app{}
	var f dmField

	const total = 10000
	list := make([]dy.Danmaku, total)
	for i := range total {
		list[i] = dy.Danmaku{
			At:   time.Duration(i) * 100 * time.Millisecond,
			Text: fmt.Sprintf("弹幕内容-%d", i),
		}
	}

	const flightDur = 8 * time.Second
	for step := 1; step <= total/10; step++ {
		at := time.Duration(step) * time.Second
		flyDanmakuIn(a, &f, list, sameDanmaku, at, 1280, 720, flightDur, dmPointer{})
		if len(f.lane) > dmPruneLaneLimit {
			t.Fatalf("at %v: len(f.lane) = %d, want <= %d", at, len(f.lane), dmPruneLaneLimit)
		}
		if len(f.group) > dmPruneLaneLimit {
			t.Fatalf("at %v: len(f.group) = %d, want <= %d", at, len(f.group), dmPruneLaneLimit)
		}
		if len(f.repeat) > dmPruneRepeatLimit {
			t.Fatalf("at %v: len(f.repeat) = %d, want <= %d", at, len(f.repeat), dmPruneRepeatLimit)
		}
	}

	// Verify held comments are preserved by prune until released.
	heldDM := dy.Danmaku{At: 0, Text: "悬停保留弹幕"}
	f.lane[heldDM] = 0
	f.group[heldDM] = &dmGroup{d: dmBullet{At: heldDM.At, Text: heldDM.Text}, n: 1}
	f.held = map[any]*dmHeld{heldDM: {since: time.Second, still: true}}
	f.prune(2000*time.Second, flightDur)
	if _, ok := f.lane[heldDM]; !ok {
		t.Fatal("prune removed held comment from f.lane")
	}
	if _, ok := f.group[heldDM]; !ok {
		t.Fatal("prune removed held comment from f.group")
	}
	delete(f.held, heldDM)
	f.prune(2000*time.Second, flightDur)
	if _, ok := f.lane[heldDM]; ok {
		t.Fatal("prune failed to remove expired unheld comment from f.lane")
	}
	if _, ok := f.group[heldDM]; ok {
		t.Fatal("prune failed to remove expired unheld comment from f.group")
	}
}

func TestBiliLiveDanmakuTrimPrunesField(t *testing.T) {
	t.Parallel()
	a := &app{}
	lp := &biliLivePlayer{
		startedAt: time.Now().Add(-20 * time.Minute),
	}

	const total = biliLiveMaxMessages * 4
	for i := range total {
		// Advance startedAt backwards so each event has a monotonically increasing `at`.
		lp.startedAt = lp.startedAt.Add(-200 * time.Millisecond)
		a.biliHandleLiveEvent(lp, bili.LiveEvent{
			Kind:  bili.LiveEventDanmaku,
			User:  "观众",
			Text:  fmt.Sprintf("直播弹幕-%d", i),
			Color: 0xFFFFFF,
		})
		if i%20 == 0 {
			a.biliLiveFly(lp, 1280, 720, 0, dmPointer{})
		}
	}

	if len(lp.bullets) > biliLiveMaxMessages {
		t.Fatalf("len(lp.bullets) = %d, want <= %d", len(lp.bullets), biliLiveMaxMessages)
	}
	if len(lp.screenDMs) > biliLiveMaxMessages {
		t.Fatalf("len(lp.screenDMs) = %d, want <= %d", len(lp.screenDMs), biliLiveMaxMessages)
	}
	if len(lp.dm.lane) > biliLiveMaxMessages {
		t.Fatalf("len(lp.dm.lane) = %d, want <= %d", len(lp.dm.lane), biliLiveMaxMessages)
	}
	if len(lp.dm.group) > biliLiveMaxMessages {
		t.Fatalf("len(lp.dm.group) = %d, want <= %d", len(lp.dm.group), biliLiveMaxMessages)
	}
	if len(lp.dm.repeat) > dmPruneRepeatLimit {
		t.Fatalf("len(lp.dm.repeat) = %d, want <= %d", len(lp.dm.repeat), dmPruneRepeatLimit)
	}
}

func TestDanmakuClearCanvasesOnModeSwitchAndStop(t *testing.T) {
	t.Parallel()
	a, _, _ := newBiliTestApp(t, &stubBiliService{})
	seedCaches := func() {
		sh := a.danmakuText("测试弹幕画布释放")
		if a.dmSprites.m == nil {
			a.dmSprites.m = map[any]*dmSprite{}
		}
		a.dmSprites.m[sh] = &dmSprite{sh: sh}
		a.danmakuBadge(2)
		a.danmakuBadge(12)
		if len(a.dmSprites.m) == 0 || len(a.dmBadges) == 0 {
			t.Fatal("failed to seed dmSprites and dmBadges")
		}
	}
	assertCleared := func(what string) {
		t.Helper()
		if len(a.dmSprites.m) != 0 {
			t.Fatalf("%s left %d dmSprites retained", what, len(a.dmSprites.m))
		}
		if len(a.dmBadges) != 0 {
			t.Fatalf("%s left %d dmBadges retained", what, len(a.dmBadges))
		}
	}

	// Direct clearDanmakuCanvases clears both sprites and badges.
	seedCaches()
	a.clearDanmakuCanvases()
	assertCleared("clearDanmakuCanvases")

	// Switching modes clears both sprites and badges.
	seedCaches()
	a.switchMode(modeBili)
	assertCleared("switchMode")

	// Stopping players clears both sprites and badges.
	seedCaches()
	a.biliStopPlayer()
	assertCleared("biliStopPlayer")

	seedCaches()
	a.biliStopLive()
	assertCleared("biliStopLive")

	seedCaches()
	a.rrStopPlayer()
	assertCleared("rrStopPlayer")

	seedCaches()
	a.hgStopPlayer()
	assertCleared("hgStopPlayer")
}

func TestHGFeedReplacementReleasesDanmakuCanvases(t *testing.T) {
	comments := []hg.Danmaku{
		{At: time.Second, Text: "重叠弹幕"},
		{At: 1100 * time.Millisecond, Text: "重叠弹幕"},
	}
	old := &hgPlayer{
		series:   hg.Series{ID: "old"},
		episodes: []hg.Episode{{ID: "old-ep"}},
		feed:     true,
		pl:       players{vp: &fakeHGVideoPlayer{dur: time.Minute, pos: 2 * time.Second}},
		danmaku:  comments,
	}
	a := withRoots(&app{mode: modeHongguo, pages: []*page{stub("feed", 1)}, hg: &hgApp{player: old}})
	now := time.Now()
	a.now = func() time.Time { return now }
	tt := ui.NewTesterWith(func(c *ui.Context) { a.hgStage(c, a.hg, a.hg.player) }, 640, 360, ui.TesterOptions{Now: now})
	a.now = tt.Now
	sh := a.danmakuText(comments[0].Text)
	badgeKey := dmBadgeKey{n: 2, size: a.danmakuStyle().Size}
	sprite, badge := a.dmSprites.m[sh], a.dmBadges[badgeKey]
	if sprite == nil || sprite.cv == nil || badge == nil || badge.cv == nil {
		t.Fatal("first drama did not paint sprite and badge canvases")
	}

	a.hgFeedOpen(hg.Series{ID: "next"})
	next := a.hg.player
	if next == old || next.series.ID != "next" || !next.feed {
		t.Fatal("刷剧 did not replace the drama player")
	}
	if len(a.dmSprites.m) != 0 || len(a.dmBadges) != 0 {
		t.Errorf("replacing the drama retained %d sprites and %d badges", len(a.dmSprites.m), len(a.dmBadges))
	}

	next.episodes = []hg.Episode{{ID: "next-ep"}}
	next.pl.vp = &fakeHGVideoPlayer{dur: time.Minute, pos: 2 * time.Second}
	next.danmaku = comments
	tt.Frame()
	newSprite, newBadge := a.dmSprites.m[sh], a.dmBadges[badgeKey]
	if newSprite == nil || newSprite.cv == nil || newSprite.cv == sprite.cv ||
		newBadge == nil || newBadge.cv == nil || newBadge.cv == badge.cv {
		t.Fatal("the new drama did not paint with fresh sprite and badge canvases")
	}
}

// delayedSeekPlayer keeps the pre-seek clock visible until the test completes the seek.
type delayedSeekPlayer struct{ fakeHGVideoPlayer }

func (p *delayedSeekPlayer) Seek(target time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seeks = append(p.seeks, target)
	p.seeking = true
}

func (p *delayedSeekPlayer) completeSeek() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pos = p.seeks[len(p.seeks)-1]
	p.seeking = false
}

func TestLongVideoReplayResetsDanmakuLanes(t *testing.T) {
	const end = 12 * time.Minute
	opening := dy.Danmaku{At: time.Second, Text: "片头弹幕"}
	comments := []dy.Danmaku{opening}
	for i := range 24 { // more than the 640×360 layer's lanes
		comments = append(comments, dy.Danmaku{At: end - time.Second, Text: fmt.Sprintf("片尾弹幕-%d", i)})
	}

	for _, name := range []string{"Bilibili", "Hongguo", "Renren"} {
		t.Run(name, func(t *testing.T) {
			vp := &delayedSeekPlayer{fakeHGVideoPlayer: fakeHGVideoPlayer{dur: end}}
			a := withRoots(&app{pages: []*page{stub("feed", 1)}, dmMergeOff: true})
			var dm *dmField
			var replay func()
			var stage func(*ui.Context)
			switch name {
			case "Bilibili":
				bp := &biliPlayer{video: bili.Video{BVID: "BV1replay"}, pl: players{vp: vp}, finished: true, paused: true}
				for _, d := range comments {
					bp.danmaku = append(bp.danmaku, bili.Danmaku{At: d.At, Text: d.Text})
				}
				a.mode, a.bili = modeBili, &biliApp{player: bp}
				dm, replay = &bp.dm, a.biliTogglePlay
				stage = func(c *ui.Context) { a.biliStage(c, a.bili, bp, false) }
			case "Hongguo":
				hp := &hgPlayer{episodes: []hg.Episode{{ID: "ep1"}}, pl: players{vp: vp}, finished: true, paused: true}
				for _, d := range comments {
					hp.danmaku = append(hp.danmaku, hg.Danmaku{At: d.At, Text: d.Text})
				}
				a.mode, a.hg = modeHongguo, &hgApp{player: hp}
				dm, replay = &hp.dm, a.hgTogglePlay
				stage = func(c *ui.Context) { a.hgStage(c, a.hg, hp) }
			case "Renren":
				rp := &rrPlayer{drama: rr.Drama{ID: "rr1"}, pl: players{vp: vp}, finished: true, paused: true}
				for _, d := range comments {
					rp.danmaku = append(rp.danmaku, rr.Danmaku{At: d.At, Text: d.Text})
				}
				a.mode, a.rr = modeRenren, &rrApp{player: rp}
				dm, replay = &rp.dm, a.rrTogglePlay
				stage = func(c *ui.Context) { a.rrStage(c, a.rr, rp, false) }
			}

			now := time.Now()
			a.now = func() time.Time { return now }
			tt := ui.NewTesterWith(stage, 640, 360, ui.TesterOptions{Now: now})
			a.now = tt.Now
			vp.setPos(end)
			tt.Frame()
			if dm.lanes == 0 {
				t.Fatal("ending danmaku never laid out")
			}
			for lane, tail := range dm.tail[:dm.lanes] {
				if !tail.used || tail.at != end-time.Second {
					t.Fatalf("closing comments did not fill lane %d", lane)
				}
			}

			replay()
			if !vp.Seeking() || vp.Position() != end || len(vp.seeks) != 1 || vp.seeks[0] != 0 {
				t.Fatal("replay did not start a pending seek from the end to zero")
			}
			tt.Frame() // The old position is still visible when the overlay paints.
			vp.completeSeek()
			tt.Frame()
			vp.setPos(2 * time.Second)
			tt.Advance(2 * time.Second)

			lane, placed := dm.lane[opening]
			withDanmaku := tt.Image()
			a.dmOff = true
			tt.Frame()
			withoutDanmaku := tt.Image()
			pixels := 0
			laneY := dmTop + max(0, lane)*a.dmLaneHeight()
			for y := laneY; y < laneY+a.dmLaneHeight(); y++ {
				for x := 0; x < withDanmaku.Bounds().Dx(); x++ {
					if withDanmaku.RGBAAt(x, y) != withoutDanmaku.RGBAAt(x, y) {
						pixels++
					}
				}
			}
			if !placed || lane < 0 || lane >= dm.lanes || pixels == 0 {
				t.Fatalf("opening danmaku after replay: placed=%v lane=%d painted pixels=%d", placed, lane, pixels)
			}
			t.Logf("opening danmaku after replay: lane=%d painted pixels=%d", lane, pixels)
		})
	}
}

func TestDanmakuColorSpritesAndSameColorCount(t *testing.T) {
	t.Parallel()
	a := &app{dmMergeOff: true}
	var f dmField

	// 0 and 0xffffff normalize to the exact same default white sprite cache key.
	whiteBullets := []dmBullet{
		{At: 0, Text: "默认白弹幕", Color: 0, Seq: 1},
		{At: 0, Text: "默认白弹幕", Color: 0xffffff, Seq: 2},
	}
	ttWhite := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.danmakuLayer(c, "dm-white-key", false, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				return flyDanmakuBullets(a, &f, whiteBullets, 2*time.Second, w, h, pt)
			})
		})
	}, 800, 200)
	_ = ttWhite.Image()
	shWhite := a.danmakuText("默认白弹幕")
	if danmakuSpriteCacheKey(shWhite, 0) != danmakuSpriteCacheKey(shWhite, 0xffffff) {
		t.Fatal("expected Color 0 and 0xffffff to share the default white cache key")
	}
	if len(a.dmSprites.m) != 1 || a.dmSprites.m[shWhite] == nil {
		t.Fatalf("expected 1 shared white sprite in cache, got %d", len(a.dmSprites.m))
	}

	// Distinct RGB colors generate distinct sprite keys and render non-white RGB fills.
	a.clearDanmakuCanvases()
	f = dmField{}
	colored := []dmBullet{
		{At: 0, Text: "彩色弹幕渲染", Color: 0xffffff, Seq: 1},
		{At: 0, Text: "彩色弹幕渲染", Color: 0xff4d4f, Seq: 2},
		{At: 0, Text: "彩色弹幕渲染", Color: 0x38bdf8, Seq: 3},
	}
	ttColor := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.danmakuLayer(c, "dm-rgb", false, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				return flyDanmakuBullets(a, &f, colored, 2*time.Second, w, h, pt)
			})
		})
	}, 800, 220)
	img := ttColor.Image()
	shColor := a.danmakuText("彩色弹幕渲染")
	kWhite := danmakuSpriteCacheKey(shColor, 0)
	kRed := danmakuSpriteCacheKey(shColor, 0xff4d4f)
	kBlue := danmakuSpriteCacheKey(shColor, 0x38bdf8)
	if kWhite == kRed || kWhite == kBlue || kRed == kBlue {
		t.Fatalf("expected distinct sprite keys: white=%v red=%v blue=%v", kWhite, kRed, kBlue)
	}
	if len(a.dmSprites.m) != 3 || a.dmSprites.m[kWhite] == nil || a.dmSprites.m[kRed] == nil || a.dmSprites.m[kBlue] == nil {
		t.Fatalf("expected 3 cached color sprites, got %d", len(a.dmSprites.m))
	}

	scale := float32(img.Bounds().Dx()) / 800
	laneH := a.dmLaneHeight()
	countBand := func(lane int) (whitePx, redPx, bluePx int) {
		y0 := int(float32(dmTop+lane*laneH) * scale)
		y1 := min(img.Bounds().Dy(), int(float32(dmTop+(lane+1)*laneH)*scale))
		for y := y0; y < y1; y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				px := img.RGBAAt(x, y)
				switch {
				case px.R > 210 && px.G > 210 && px.B > 210:
					whitePx++
				case px.R > 190 && px.G < 120 && px.B < 120:
					redPx++
				case px.B > 190 && px.G > 130 && px.R < 100:
					bluePx++
				}
			}
		}
		return
	}
	if w0, r0, b0 := countBand(0); w0 == 0 || r0 != 0 || b0 != 0 {
		t.Fatalf("lane 0 (white): white=%d red=%d blue=%d", w0, r0, b0)
	}
	if w1, r1, _ := countBand(1); r1 == 0 || w1 != 0 {
		t.Fatalf("lane 1 (0xff4d4f): expected red text without white fill, got red=%d white=%d", r1, w1)
	}
	if w2, _, b2 := countBand(2); b2 == 0 || w2 != 0 {
		t.Fatalf("lane 2 (0x38bdf8): expected sky-blue text without white fill, got blue=%d white=%d", b2, w2)
	}

	// When dmMergeText (同色括号) is active, the "(3)" suffix inherits the bullet's RGB color.
	countRedPixels := func(bullets []dmBullet) (redPx, whitePx, spanX int) {
		ma := &app{dmMergeText: true}
		var mf dmField
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
				ma.danmakuLayer(c, "dm-merge-rgb", false, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
					return flyDanmakuBullets(ma, &mf, bullets, 2*time.Second, w, h, pt)
				})
			})
		}, 800, 140)
		mimg := tt.Image()
		w := mimg.Bounds().Dx()
		minX, maxX := w, -1
		for i := 0; i < len(mimg.Pix); i += 4 {
			r, g, b := mimg.Pix[i], mimg.Pix[i+1], mimg.Pix[i+2]
			if r > 190 && g < 120 && b < 120 {
				redPx++
				x := (i / 4) % w
				minX = min(minX, x)
				maxX = max(maxX, x)
			} else if r > 210 && g > 210 && b > 210 {
				whitePx++
			}
		}
		if maxX >= minX {
			spanX = maxX - minX + 1
		}
		return
	}
	mergedRed := []dmBullet{
		{At: 0, Text: "高能", Color: 0xff4d4f, Seq: 1},
		{At: 100 * time.Millisecond, Text: "高能", Color: 0xff4d4f, Seq: 2},
		{At: 200 * time.Millisecond, Text: "高能", Color: 0xff4d4f, Seq: 3},
	}
	singleRedPx, _, singleSpanX := countRedPixels(mergedRed[:1])
	mergedRedPx, mergedWhitePx, mergedSpanX := countRedPixels(mergedRed)
	if mergedRedPx <= singleRedPx+singleRedPx/8 || mergedSpanX <= singleSpanX+12 || mergedWhitePx != 0 {
		t.Fatalf("expected colored 同色括号 count pixels: singleRed=%d (span=%d) mergedRed=%d (span=%d) white=%d",
			singleRedPx, singleSpanX, mergedRedPx, mergedSpanX, mergedWhitePx)
	}
}

func TestDanmakuIdenticalAtDistinctSeqNoCollision(t *testing.T) {
	t.Parallel()
	bullets := []dmBullet{
		{At: time.Second, Text: "666", Color: 0xff4d4f, Seq: 1},
		{At: time.Second, Text: "666", Color: 0x38bdf8, Seq: 2},
	}

	// Merge off: both identical-"666" bullets at the exact same At appear on separate lanes.
	aOff := &app{dmMergeOff: true}
	var fOff dmField
	flyingOff, _ := flyDanmakuBullets(aOff, &fOff, bullets, 2*time.Second, 1280, 720, dmPointer{})
	if len(flyingOff) != 2 {
		t.Fatalf("merge off: got %d flying bullets, want 2: %+v", len(flyingOff), flyingOff)
	}
	if flyingOff[0].y == flyingOff[1].y {
		t.Fatalf("merge off: identical-At bullets collided on y=%v", flyingOff[0].y)
	}
	flyingOffLater, _ := flyDanmakuBullets(aOff, &fOff, bullets, 3*time.Second, 1280, 720, dmPointer{})
	if len(flyingOffLater) != 2 || flyingOffLater[0].y != flyingOff[0].y || flyingOffLater[1].y != flyingOff[1].y {
		t.Fatalf("merge off later frame lost separate lanes: %+v", flyingOffLater)
	}

	// Merge on: identical-"666" bullets at the exact same At fold cleanly into ×2.
	aOn := &app{dmMergeOff: false}
	var fOn dmField
	flyingOn, _ := flyDanmakuBullets(aOn, &fOn, bullets, 2*time.Second, 1280, 720, dmPointer{})
	if len(flyingOn) != 1 || flyingOn[0].n != 2 {
		t.Fatalf("merge on: got %+v, want 1 folded bullet with n=2", flyingOn)
	}

	// Bilibili live apply preserves monotonic Seq, Color, and Mode.
	lp := &biliLivePlayer{startedAt: time.Now().Add(-2 * time.Second)}
	aOff.biliLiveApply(lp, bili.Danmaku{At: time.Second, Mode: 5, Color: 0xff4d4f, Text: "666"})
	aOff.biliLiveApply(lp, bili.Danmaku{At: time.Second, Mode: 5, Color: 0x38bdf8, Text: "666"})
	if len(lp.bullets) != 2 || lp.bullets[0].Seq == lp.bullets[1].Seq || lp.bullets[0].Mode != 5 || lp.bullets[0].Color != 0xff4d4f {
		t.Fatalf("biliLiveApply bullets = %+v", lp.bullets)
	}
}

func TestDanmakuPinnedTopAndBottomLanes(t *testing.T) {
	t.Parallel()
	a := &app{dmMergeOff: true}
	var f dmField
	bullets := []dmBullet{
		{At: time.Second, Text: "顶部置顶公告一", Mode: 5, Seq: 1},
		{At: 1500 * time.Millisecond, Text: "顶部置顶公告二", Mode: 5, Seq: 2},
		{At: time.Second, Text: "底部置顶字幕一", Mode: 4, Seq: 3},
		{At: 1500 * time.Millisecond, Text: "底部置顶字幕二", Mode: 4, Seq: 4},
		{At: time.Second, Text: "正常向右向左滚动弹幕", Mode: 1, Seq: 5},
	}

	bySeq := func(at time.Duration) map[uint64]dmFlying {
		flying, _ := flyDanmakuBulletsIn(a, &f, bullets, at, 1280, 720, 8*time.Second, dmPointer{})
		m := make(map[uint64]dmFlying, len(flying))
		for _, fl := range flying {
			m[fl.bullet.Seq] = fl
		}
		return m
	}

	f1 := bySeq(1600 * time.Millisecond)
	f2 := bySeq(2800 * time.Millisecond)
	f3 := bySeq(4900 * time.Millisecond)
	if len(f1) != 5 || len(f2) != 5 {
		t.Fatalf("expected all 5 bullets active during dwell window: at 1.6s=%d at 2.8s=%d", len(f1), len(f2))
	}

	for _, seq := range []uint64{1, 2, 3, 4} {
		wantX := (1280 - a.danmakuText(f1[seq].bullet.Text).w) / 2
		if f1[seq].x != wantX || f2[seq].x != wantX {
			t.Fatalf("seq %d moved horizontally: x(1.6s)=%v x(2.8s)=%v want=%v", seq, f1[seq].x, f2[seq].x, wantX)
		}
	}
	// Top pinned stacks downward from dmTop; scrolling bullet also gets top scrolling lane independently.
	if f1[1].y != float32(dmTop) || f1[2].y <= f1[1].y || f1[5].y != float32(dmTop) {
		t.Fatalf("unexpected top/scroll y layout: top1=%v top2=%v scroll=%v", f1[1].y, f1[2].y, f1[5].y)
	}
	// Bottom pinned sits near bottom of frame and stacks upward.
	if f1[3].y < 720/2 || f1[4].y >= f1[3].y {
		t.Fatalf("unexpected bottom pinned y layout: bot1=%v bot2=%v", f1[3].y, f1[4].y)
	}
	// Scrolling bullet moves right-to-left over time.
	if !(f3[5].x < f2[5].x && f2[5].x < f1[5].x) {
		t.Fatalf("scrolling bullet did not move left: %v -> %v -> %v", f1[5].x, f2[5].x, f3[5].x)
	}
	// At 5.1s (4.1s after At=1s), the 4s dwell of seq 1 and seq 3 has expired while seq 2, 4 (At=1.5s) and scrolling seq 5 remain.
	f4 := bySeq(5100 * time.Millisecond)
	if _, ok := f4[1]; ok {
		t.Fatalf("top pinned seq 1 lingered past 4s dwell: %+v", f4[1])
	}
	if _, ok := f4[3]; ok {
		t.Fatalf("bottom pinned seq 3 lingered past 4s dwell: %+v", f4[3])
	}
	if _, ok := f4[2]; !ok {
		t.Fatal("top pinned seq 2 (age 3.6s) disappeared early")
	}
	if _, ok := f4[4]; !ok {
		t.Fatal("bottom pinned seq 4 (age 3.6s) disappeared early")
	}
	if _, ok := f4[5]; !ok {
		t.Fatal("scrolling seq 5 (age 4.1s of 8s) disappeared early")
	}
}

func TestLiveChatDrawerHeadless(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("feed", 1)}})
	var (
		list    ui.ListState
		draft   string
		box     ui.Handle
		sent    []string
		canSend = true
		hint    = "当前平台暂不支持发送弹幕"
		closed  bool
	)
	items := []liveChatItem{
		{Key: 1, Kind: liveChatMessage, Badge: "粉丝团", BadgeColor: 0x38bdf8, User: "阿珍", UserColor: 0xf472b6, Text: "彩色弹幕来了", Color: 0x4ade80},
		{Key: 2, Kind: liveChatGift, User: "阿强", GiftName: "小电视飞船", GiftNum: 2},
		{Key: 3, Kind: liveChatSuperChat, User: "榜一大哥", Text: "今晚冲上国服第一", Price: 100},
		{Key: 4, Kind: liveChatMessage, User: "斗鱼水友", Text: "[SC] 跨平台醒目留言"},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		a.liveChatDrawer(c, liveChatDrawerSpec{
			Key:          "test-live-chat",
			Connected:    true,
			OnlineLabel:  "人气 8.8万",
			OnClose:      func() { closed = true },
			List:         &list,
			Items:        items,
			CanSend:      func() bool { return canSend },
			OnSend:       func() { sent = append(sent, draft); draft = "" },
			Draft:        &draft,
			Input:        &box,
			ReadOnlyHint: hint,
		})
	}, 360, 560)
	tt.Frame()

	for _, want := range []string{
		"直播互动",
		"弹幕已连接",
		"人气 8.8万",
		"彩色弹幕来了",
		"阿强 投喂了 小电视飞船 ×2",
		"榜一大哥",
		"SC ¥100",
		"今晚冲上国服第一",
		"斗鱼水友",
		"[SC]",
		"跨平台醒目留言",
	} {
		if !tt.HasText(want) {
			t.Fatalf("drawer missing %q in texts %q", want, tt.Texts())
		}
	}

	if err := tt.Click("直播弹幕输入框"); err != nil {
		t.Fatal(err)
	}
	tt.Type("前排打卡")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(sent) != 1 || sent[0] != "前排打卡" || draft != "" {
		t.Fatalf("composer send: sent=%q draft=%q", sent, draft)
	}

	// Read-only platform mode hides composer input/button and displays hint.
	canSend = false
	tt.Frame()
	if _, ok := tt.Access("发送"); ok {
		t.Fatal("expected send button hidden when CanSend() is false")
	}
	if !tt.HasText("当前平台暂不支持发送弹幕") {
		t.Fatalf("expected read-only hint in %q", tt.Texts())
	}

	// Empty hint hides the bottom bar completely; close button triggers OnClose.
	hint = ""
	tt.Frame()
	if tt.HasText("当前平台暂不支持发送弹幕") {
		t.Fatal("expected read-only hint hidden when ReadOnlyHint is empty")
	}
	if err := tt.Click("收起互动栏"); err != nil {
		t.Fatal(err)
	}
	if !closed {
		t.Fatal("expected close button to invoke OnClose")
	}
}

// #476 / #512: seeking by >= 2s (+12s or -12s) releases held state, carries
// visibly flying bullets across the seek at their exact lanes and X positions
// instead of wiping the screen, and avoids plastering [target - flightDur, target)
// mid-screen; < 2s micro-deltas stay smooth without flashing and never resurrect
// already-expired items.
func TestDanmakuSeekRebuildAndMicroDelta(t *testing.T) {
	t.Parallel()
	const (
		w         float32 = 1280
		h         float32 = 720
		flightDur         = 8 * time.Second
	)
	a := &app{}
	var f dmField

	list := []dmBullet{
		{At: 2 * time.Second, Text: "片头老弹幕", Seq: 1},
		{At: 6 * time.Second, Text: "悬停弹幕", Seq: 2},
		{At: 6100 * time.Millisecond, Text: "重复刷屏", Seq: 3},
		{At: 6300 * time.Millisecond, Text: "重复刷屏", Seq: 4},
		{At: 6500 * time.Millisecond, Text: "旧置顶", Mode: dmModeTop, Seq: 5},
		{At: 10 * time.Second, Text: "旧窗尾弹幕", Seq: 6},
		{At: 17 * time.Second, Text: "新段左半屏", Seq: 7},
		{At: 18 * time.Second, Text: "新段正中间", Seq: 8},
		{At: 18100 * time.Millisecond, Text: "新段正中间", Seq: 9},
		{At: 20 * time.Second, Text: "新段右半屏", Seq: 10},
		{At: 21 * time.Second, Text: "新段刚进场", Seq: 11},
		{At: 22500 * time.Millisecond, Text: "新段后续一", Seq: 12},
		{At: 25 * time.Second, Text: "新段后续二", Seq: 13},
	}

	byText := func(flying []dmFlying) map[string]dmFlying {
		m := make(map[string]dmFlying, len(flying))
		for _, fl := range flying {
			m[fl.bullet.Text] = fl
		}
		return m
	}

	// Play at 10s and hover "悬停弹幕" so f has active lanes, fold groups, and a held item.
	at10, _ := flyDanmakuBulletsIn(a, &f, list, 10*time.Second, w, h, flightDur, dmPointer{})
	m10 := byText(at10)
	heldItem, ok := m10["悬停弹幕"]
	if !ok {
		t.Fatalf("at 10s: missing 悬停弹幕 in %+v", m10)
	}
	flyDanmakuBulletsIn(a, &f, list, 10*time.Second, w, h, flightDur, dmPointer{x: heldItem.x + 10, y: heldItem.y + 5, over: true})
	if len(f.held) != 1 || len(f.group) == 0 {
		t.Fatalf("expected held and folded state before seek: held=%d group=%d", len(f.held), len(f.group))
	}

	// 1. Seek +12s (10s -> 22s): clears held/fold maps, carries active bullets
	// at exact pre-seek lanes & X positions, and does not plaster [14s, 22s).
	if !f.seek(22 * time.Second) {
		t.Fatal("seek +12s did not trigger seek transition")
	}
	if len(f.held) != 0 || len(f.lane) != 0 || len(f.group) != 0 || len(f.repeat) != 0 {
		t.Fatalf("seek +12s left stale state: held=%d lane=%d group=%d repeat=%d", len(f.held), len(f.lane), len(f.group), len(f.repeat))
	}
	at22, _ := flyDanmakuBulletsIn(a, &f, list, 22*time.Second, w, h, flightDur, dmPointer{})
	m22 := byText(at22)
	if _, leaked := m22["片头老弹幕"]; leaked {
		t.Fatalf("seek +12s resurrected already-exited 片头老弹幕: %+v", m22["片头老弹幕"])
	}
	for _, carried := range []string{"悬停弹幕", "重复刷屏", "旧置顶", "旧窗尾弹幕"} {
		got, exists := m22[carried]
		if !exists {
			t.Fatalf("seek +12s dropped in-flight comment %q: %+v", carried, m22)
		}
		if got.y != m10[carried].y {
			t.Fatalf("seek +12s changed lane of %q: %.1f -> %.1f", carried, m10[carried].y, got.y)
		}
		if d := got.x - m10[carried].x; d < -0.5 || d > 0.5 {
			t.Fatalf("seek +12s jumped %q: x=%.2f want %.2f", carried, got.x, m10[carried].x)
		}
	}
	if m22["重复刷屏"].n != 2 {
		t.Fatalf("seek +12s lost repeat count of carried 重复刷屏: %+v", m22["重复刷屏"])
	}
	for _, hist := range []string{"新段左半屏", "新段正中间", "新段右半屏", "新段刚进场"} {
		if _, plastered := m22[hist]; plastered {
			t.Fatalf("seek +12s plastered historical comment %q mid-screen: %+v", hist, m22[hist])
		}
	}

	// 2. Micro-deltas (< 2s) do NOT flush existing lanes or resurrect expired items.
	// Advance past 22.5s so "新段后续一" spawns, then to 31s so it exits while "新段后续二" (At=25s) flies.
	flyDanmakuBulletsIn(a, &f, list, 23*time.Second, w, h, flightDur, dmPointer{})
	at31, _ := flyDanmakuBulletsIn(a, &f, list, 31*time.Second, w, h, flightDur, dmPointer{})
	m31 := byText(at31)
	if _, exists := m31["新段后续一"]; exists {
		t.Fatalf("at 31s: 新段后续一 should have exited, got %+v", m31["新段后续一"])
	}
	keepY := m31["新段后续二"].y
	if f.seek(30 * time.Second) {
		t.Fatal("seek -1s micro-delta should not trigger seek transition")
	}
	at30, _ := flyDanmakuBulletsIn(a, &f, list, 30*time.Second, w, h, flightDur, dmPointer{})
	m30 := byText(at30)
	if _, resurrected := m30["新段后续一"]; resurrected {
		t.Fatalf("-1s micro-delta resurrected expired 新段后续一: %+v", m30["新段后续一"])
	}
	if m30["新段后续二"].y != keepY {
		t.Fatalf("-1s micro-delta changed lane of 新段后续二: %.0f -> %.0f", keepY, m30["新段后续二"].y)
	}
	// Forward micro-delta +1.2s (30s -> 31.2s) also stays un-flashed.
	if f.seek(31200 * time.Millisecond) {
		t.Fatal("seek +1.2s micro-delta should not trigger seek transition")
	}
	at312, _ := flyDanmakuBulletsIn(a, &f, list, 31200*time.Millisecond, w, h, flightDur, dmPointer{})
	m312 := byText(at312)
	if m312["新段后续二"].y != keepY {
		t.Fatalf("+1.2s micro-delta changed lane of 新段后续二")
	}

	// 3. Seek -12s (31.2s -> 19s via backward jump in flyDanmakuBulletsIn):
	// clears held state, carries "新段后续二" smoothly at its exact X & lane,
	// and does not plaster [11s, 19s) mid-screen.
	flyDanmakuBulletsIn(a, &f, list, 31200*time.Millisecond, w, h, flightDur, dmPointer{x: m312["新段后续二"].x + 5, y: keepY + 5, over: true})
	back19, _ := flyDanmakuBulletsIn(a, &f, list, 19*time.Second, w, h, flightDur, dmPointer{})
	mBack := byText(back19)
	if len(f.held) != 0 {
		t.Fatalf("seek -12s kept stale held state: %+v", f.held)
	}
	carried, ok := mBack["新段后续二"]
	if !ok {
		t.Fatalf("seek -12s dropped in-flight 新段后续二: %+v", mBack)
	}
	if carried.y != keepY {
		t.Fatalf("seek -12s changed lane of 新段后续二: %.1f -> %.1f", keepY, carried.y)
	}
	if d := carried.x - m312["新段后续二"].x; d < -0.5 || d > 0.5 {
		t.Fatalf("seek -12s jumped 新段后续二: x=%.2f want %.2f", carried.x, m312["新段后续二"].x)
	}
	for _, hist := range []string{"新段左半屏", "新段正中间"} {
		if _, plastered := mBack[hist]; plastered {
			t.Fatalf("seek -12s plastered historical comment %q mid-screen", hist)
		}
	}
}

// #476 / #512: inside danmakuLayer, a sudden +14s clock jump within one frame
// releases held state and carries active comments smoothly instead of wiping
// the screen or plastering [target - flightDur, target) mid-screen.
func TestDanmakuLayerSeekJumpRebuildsInPlace(t *testing.T) {
	t.Parallel()
	a := &app{}
	var f dmField
	list := []dy.Danmaku{
		{At: 2 * time.Second, Text: "早段弹幕"},
		{At: 16 * time.Second, Text: "跳转后中屏弹幕"},
		{At: 20500 * time.Millisecond, Text: "跳转后进场弹幕"},
	}
	curAt := 6 * time.Second
	var lastFlying []dmFlying
	now := time.Now()
	a.now = func() time.Time { return now }
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.danmakuLayer(c, "dm-seek-jump", true, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				flying, next := flyDanmakuArea(a, &f, list, sameDanmaku, curAt, w, h, pt)
				lastFlying = flying
				return flying, next
			})
		})
	}, 1280, 400, ui.TesterOptions{Now: now})
	a.now = tt.Now
	_ = tt.Image()
	if len(lastFlying) != 1 || lastFlying[0].d.Text != "早段弹幕" {
		t.Fatalf("initial frame: got %+v", lastFlying)
	}
	beforeX, beforeY := lastFlying[0].x, lastFlying[0].y
	// Hold 早段弹幕, then jump +14s (6s -> 20s) in a single animation frame.
	f.held = map[any]*dmHeld{list[0]: {since: curAt, still: true}}
	curAt = 20 * time.Second
	tt.Advance(time.Second / 30)
	_ = tt.Image()
	if len(f.held) != 0 {
		t.Fatalf("wall-clock +14s jump did not clear held comment: %+v", f.held)
	}
	if len(lastFlying) != 1 || lastFlying[0].d.Text != "早段弹幕" {
		t.Fatalf("after +14s jump: expected carried 早段弹幕 without mid-screen plastering, got %+v", lastFlying)
	}
	if lastFlying[0].y != beforeY {
		t.Fatalf("after +14s jump: lane y=%.1f, want %.1f", lastFlying[0].y, beforeY)
	}
	if d := lastFlying[0].x - beforeX; d < -0.5 || d > 0.5 {
		t.Fatalf("after +14s jump: x=%.2f, want carried %.2f", lastFlying[0].x, beforeX)
	}
	// Advance 1s in playback: carried 早段弹幕 moves left and new >=20s comment enters from right edge.
	curAt = 21 * time.Second
	tt.Advance(time.Second)
	_ = tt.Image()
	got := map[string]dmFlying{}
	for _, fl := range lastFlying {
		got[fl.d.Text] = fl
	}
	if _, plastered := got["跳转后中屏弹幕"]; plastered {
		t.Fatalf("historical comment plastered after jump: %+v", got)
	}
	if got["早段弹幕"].x >= beforeX {
		t.Fatalf("carried 早段弹幕 did not keep flying left: %.2f -> %.2f", beforeX, got["早段弹幕"].x)
	}
	if _, ok := got["跳转后进场弹幕"]; !ok {
		t.Fatalf("new comment at >=20s did not enter from right edge: %+v", got)
	}
}

// #476 / #512: during an in-flight Bilibili seek (bp.seeking && bp.isSeeking()),
// biliFly keeps currently flying danmaku smoothly on screen without blanking or
// plastering historical [target - flightDur, target) comments, and continues
// seamlessly once the seek completes.
func TestBiliMidSeekDanmakuRendersTargetWithoutBlankFlash(t *testing.T) {
	t.Parallel()
	vp := &delayedSeekPlayer{fakeHGVideoPlayer: fakeHGVideoPlayer{dur: 2 * time.Minute, pos: 5 * time.Second}}
	bp := &biliPlayer{
		video: bili.Video{BVID: "BV1seek"},
		pl:    players{vp: vp},
		danmaku: []bili.Danmaku{
			{At: 1 * time.Second, Text: "起播弹幕"},
			{At: 26 * time.Second, Text: "目标中屏弹幕"},
			{At: 30500 * time.Millisecond, Text: "目标新进场弹幕"},
		},
	}
	a := withRoots(&app{mode: modeBili, pages: []*page{stub("推荐", 1)}, bili: &biliApp{player: bp}})

	before, _ := a.biliFly(bp, 1280, 720, 0, dmPointer{})
	if len(before) != 1 || before[0].d.Text != "起播弹幕" {
		t.Fatalf("before seek: got %+v", before)
	}

	// Start async seek from 5s to 30s; vp.Seeking() is true while vp.Position() still reports 5s.
	a.biliSeek(bp, 30*time.Second)
	if !bp.seeking || !bp.isSeeking() {
		t.Fatal("expected pending async seek")
	}
	midSeek, poll := a.biliFly(bp, 1280, 720, 0, dmPointer{})
	if poll != seekPollEvery {
		t.Fatalf("mid-seek poll=%v, want %v", poll, seekPollEvery)
	}
	if len(midSeek) != 1 || midSeek[0].d.Text != "起播弹幕" {
		t.Fatalf("mid-seek blanked or plastered wrong danmaku: %+v", midSeek)
	}
	if midSeek[0].y != before[0].y || midSeek[0].x != before[0].x {
		t.Fatalf("mid-seek jumped carried bullet: before=%+v mid=%+v", before[0], midSeek[0])
	}

	// Complete seek at 30s: carried bullet stays at exact x & lane; advancing to 31s moves it left and spawns >=30s bullets.
	vp.completeSeek()
	bp.seeking = false
	after, _ := a.biliFly(bp, 1280, 720, 0, dmPointer{})
	if len(after) != 1 || after[0].d.Text != "起播弹幕" || after[0].y != before[0].y || after[0].x != before[0].x {
		t.Fatalf("post-seek transition jumped: mid=%+v after=%+v", midSeek, after)
	}
	vp.setPos(31 * time.Second)
	later, _ := a.biliFly(bp, 1280, 720, 0, dmPointer{})
	mLater := map[string]dmFlying{}
	for _, fl := range later {
		mLater[fl.d.Text] = fl
	}
	if _, plastered := mLater["目标中屏弹幕"]; plastered {
		t.Fatalf("historical target-window bullet plastered mid-screen: %+v", mLater)
	}
	if mLater["起播弹幕"].x >= before[0].x {
		t.Fatalf("carried 起播弹幕 failed to continue left: %.2f -> %.2f", before[0].x, mLater["起播弹幕"].x)
	}
	if _, ok := mLater["目标新进场弹幕"]; !ok {
		t.Fatalf("new >=30s bullet did not enter after seek: %+v", mLater)
	}
}

// #476: a small backward micro-delta (< 2s) must not resurrect an expired
// pinned bullet onto a lane now occupied by a newer pinned bullet.
func TestDanmakuBackwardMicroDeltaDoesNotResurrectPinned(t *testing.T) {
	t.Parallel()
	a := &app{dmMergeOff: true}
	var f dmField
	bullets := []dmBullet{
		{At: 2 * time.Second, Text: "已过期顶置", Mode: dmModeTop, Seq: 1},
		{At: 6100 * time.Millisecond, Text: "新顶置", Mode: dmModeTop, Seq: 2},
	}
	// At 6.5s, seq 1 (dwell 4s -> ends at 6s) has expired and seq 2 holds lane 0.
	at65, _ := flyDanmakuBulletsIn(a, &f, bullets, 6500*time.Millisecond, 1280, 720, 8*time.Second, dmPointer{})
	if len(at65) != 1 || at65[0].bullet.Seq != 2 {
		t.Fatalf("at 6.5s: got %+v, want only seq 2", at65)
	}
	// Step back by -0.8s to 5.7s (< 2s micro-delta): seq 1 must NOT resurrect.
	at57, _ := flyDanmakuBulletsIn(a, &f, bullets, 5700*time.Millisecond, 1280, 720, 8*time.Second, dmPointer{})
	if len(at57) != 0 {
		t.Fatalf("at 5.7s (-0.8s micro-delta): resurrected expired pinned bullet %+v", at57)
	}
}

func makeHighDensityDanmaku(n int, step time.Duration) []dy.Danmaku {
	out := make([]dy.Danmaku, n)
	for i := range n {
		out[i] = dy.Danmaku{
			At:   time.Duration(i) * step,
			Text: fmt.Sprintf("高能#%03d", i),
		}
	}
	return out
}

// #495: fullscreen high-density playback (140+ simultaneous unique flying
// bullets) must not evict active sprites mid-frame or re-bake canvases across
// consecutive frames.
func TestDanmakuHighDensityFullscreenNoRedundantBakes(t *testing.T) {
	t.Parallel()
	const (
		bulletCount = 160
		step        = 25 * time.Millisecond
		refresh     = time.Second / 60
	)
	list := makeHighDensityDanmaku(bulletCount, step)
	a := &app{dmMergeOff: true}
	a.setDanmakuStyle(danmakuStyle{Speed: 1, Size: 18, Weight: 700, Stroke: dmStrokeThick, Opacity: 1, Area: 1})
	var f dmField
	at := 5 * time.Second
	var lastFlying []dmFlying
	start := time.Unix(1700000000, 0)
	a.now = func() time.Time { return start }
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.danmakuLayer(c, "dm-hd", true, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				flying, next := flyDanmakuArea(a, &f, list, sameDanmaku, at, w, h, pt)
				lastFlying = flying
				return flying, next
			})
		})
	}, 2560, 1440, ui.TesterOptions{Now: start})
	a.now = tt.Now

	if len(lastFlying) < 140 {
		t.Fatalf("frame 1 flying=%d, want >= 140 simultaneous unique bullets", len(lastFlying))
	}
	// Snapshot frame-1 shapes, canvases, and bake count for every flying bullet.
	frame1Shapes := make(map[string]*dmShaped, len(lastFlying))
	frame1Canvases := make(map[string]*ui.Canvas, len(lastFlying))
	for _, fl := range lastFlying {
		sh := a.danmakuText(fl.d.Text)
		sp := a.dmSprites.m[danmakuSpriteCacheKey(sh, fl.bullet.Color)]
		if sp == nil || sp.cv == nil {
			t.Fatalf("frame 1 missing cached sprite for %q (cache len=%d)", fl.d.Text, len(a.dmSprites.m))
		}
		frame1Shapes[fl.d.Text] = sh
		frame1Canvases[fl.d.Text] = sp.cv
	}
	bakesAfterFrame1 := a.dmSprites.bakes

	const followFrames = 10
	for i := 1; i <= followFrames; i++ {
		at += refresh
		tt.Advance(refresh)
		if len(lastFlying) < 140 {
			t.Fatalf("frame %d flying=%d, want >= 140", i+1, len(lastFlying))
		}
		for _, fl := range lastFlying {
			sh := a.danmakuText(fl.d.Text)
			if prev := frame1Shapes[fl.d.Text]; prev != nil && sh != prev {
				t.Fatalf("frame %d reshaped active bullet %q", i+1, fl.d.Text)
			}
			sp := a.dmSprites.m[danmakuSpriteCacheKey(sh, fl.bullet.Color)]
			if sp == nil || sp.cv == nil {
				t.Fatalf("frame %d evicted active sprite for %q", i+1, fl.d.Text)
			}
			if prev := frame1Canvases[fl.d.Text]; prev != nil && sp.cv != prev {
				t.Fatalf("frame %d re-baked active sprite canvas for %q", i+1, fl.d.Text)
			}
		}
	}
	if extra := a.dmSprites.bakes - bakesAfterFrame1; extra != 0 {
		t.Fatalf("observed %d redundant NewCanvas bakes across %d consecutive frames (%d simultaneous bullets)", extra, followFrames, len(lastFlying))
	}
}

// #495: even when simultaneous unique bullets briefly exceed dmMaxSprites,
// active-frame sprites are never evicted mid-frame and the cache trims back
// once the flying count drops.
func TestDanmakuSpriteCacheWorkingSetAboveCapAndTrim(t *testing.T) {
	t.Parallel()
	const (
		burstCount = dmMaxSprites + 44
		keepCount  = 10
		refresh    = time.Second / 60
	)
	a := &app{dmMergeOff: true}
	burst := make([]dmFlying, burstCount)
	for i := range burstCount {
		text := fmt.Sprintf("全屏弹幕#%03d", i)
		burst[i] = dmFlying{
			d:      dy.Danmaku{At: time.Second, Text: text},
			bullet: dmBullet{At: time.Second, Text: text, Seq: uint64(i + 1)},
			x:      float32(10 + (i%12)*100),
			y:      float32(dmTop + (i%20)*30),
			n:      1,
		}
	}
	active := burst
	start := time.Unix(1700000000, 0)
	a.now = func() time.Time { return start }
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.danmakuLayer(c, "dm-burst", true, func(w, h float32, _ time.Duration, _ dmPointer) ([]dmFlying, time.Duration) {
				return active, -1
			})
		})
	}, 1280, 720, ui.TesterOptions{Now: start})
	a.now = tt.Now

	if len(a.dmSprites.m) < burstCount {
		t.Fatalf("frame 1 retained %d sprites, want >= %d to hold active burst", len(a.dmSprites.m), burstCount)
	}
	frame1Canvases := make(map[string]*ui.Canvas, burstCount)
	for _, fl := range burst {
		sh := a.danmakuText(fl.d.Text)
		sp := a.dmSprites.m[danmakuSpriteCacheKey(sh, fl.bullet.Color)]
		if sp == nil || sp.cv == nil {
			t.Fatalf("frame 1 evicted active burst bullet %q", fl.d.Text)
		}
		frame1Canvases[fl.d.Text] = sp.cv
	}
	bakesAfterFrame1 := a.dmSprites.bakes

	for frame := 2; frame <= 4; frame++ {
		tt.Advance(refresh)
		if extra := a.dmSprites.bakes - bakesAfterFrame1; extra != 0 {
			t.Fatalf("frame %d triggered %d redundant bakes during %d-bullet burst", frame, extra, burstCount)
		}
	}

	// Drop flying count to keepCount: the completed low-density frame lets the
	// next frame trim evicted off-screen sprites back down to dmMaxSprites
	// without disturbing the still-flying bullets.
	active = burst[:keepCount]
	tt.Advance(refresh) // paints only the 10 active bullets
	tt.Advance(refresh) // trims sprites unused in the previous completed frame
	if len(a.dmSprites.m) > dmMaxSprites {
		t.Fatalf("cache did not trim after burst subsided: len=%d, want <= %d", len(a.dmSprites.m), dmMaxSprites)
	}
	if extra := a.dmSprites.bakes - bakesAfterFrame1; extra != 0 {
		t.Fatalf("trimming after burst caused %d redundant bakes for remaining bullets", extra)
	}
	for _, fl := range active {
		sh := a.danmakuText(fl.d.Text)
		sp := a.dmSprites.m[danmakuSpriteCacheKey(sh, fl.bullet.Color)]
		if sp == nil || sp.cv != frame1Canvases[fl.d.Text] {
			t.Fatalf("remaining active bullet %q lost its cached canvas during trim", fl.d.Text)
		}
	}
}

// #495: LRU eviction in danmakuShapeCache keeps active on-screen bullets from
// losing their *dmShaped identity (and GPU sprite cache entry) when high-volume
// background texts overflow the cache capacity.
func TestDanmakuShapeCacheLRUProtectsActiveBullets(t *testing.T) {
	t.Parallel()
	const (
		activeCount  = 40
		churnPerStep = 300
		steps        = 5 // 1500 churned texts > dmShapeCacheCap (1024)
		refresh      = time.Second / 60
	)
	a := &app{dmMergeOff: true}
	active := make([]dmFlying, activeCount)
	for i := range activeCount {
		text := fmt.Sprintf("常驻弹幕#%02d", i)
		active[i] = dmFlying{
			d:      dy.Danmaku{At: time.Second, Text: text},
			bullet: dmBullet{At: time.Second, Text: text, Seq: uint64(i + 1)},
			x:      float32(20 + (i%4)*180),
			y:      float32(dmTop + (i/4)*30),
			n:      1,
		}
	}
	start := time.Unix(1700000000, 0)
	a.now = func() time.Time { return start }
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.danmakuLayer(c, "dm-lru", true, func(w, h float32, _ time.Duration, _ dmPointer) ([]dmFlying, time.Duration) {
				return active, -1
			})
		})
	}, 960, 400, ui.TesterOptions{Now: start})
	a.now = tt.Now

	frame1Shapes := make([]*dmShaped, activeCount)
	frame1Canvases := make([]*ui.Canvas, activeCount)
	for i, fl := range active {
		sh := a.danmakuText(fl.d.Text)
		sp := a.dmSprites.m[danmakuSpriteCacheKey(sh, fl.bullet.Color)]
		if sp == nil || sp.cv == nil {
			t.Fatalf("frame 1 missing sprite for %q", fl.d.Text)
		}
		frame1Shapes[i] = sh
		frame1Canvases[i] = sp.cv
	}
	bakesAfterFrame1 := a.dmSprites.bakes

	churnSeq := 0
	for step := range steps {
		for range churnPerStep {
			a.danmakuText(fmt.Sprintf("背景刷屏弹幕-%d", churnSeq))
			churnSeq++
		}
		tt.Advance(refresh)
		if len(a.dmShapes.items) > dmShapeCacheCap {
			t.Fatalf("step %d: shape cache grew to %d, want <= %d", step, len(a.dmShapes.items), dmShapeCacheCap)
		}
	}
	if extra := a.dmSprites.bakes - bakesAfterFrame1; extra != 0 {
		t.Fatalf("LRU shape churn caused %d redundant sprite bakes for active bullets", extra)
	}
	for i, fl := range active {
		sh := a.danmakuText(fl.d.Text)
		if sh != frame1Shapes[i] {
			t.Fatalf("active bullet %q was evicted from danmakuShapeCache after %d churned texts", fl.d.Text, churnSeq)
		}
		sp := a.dmSprites.m[danmakuSpriteCacheKey(sh, fl.bullet.Color)]
		if sp == nil || sp.cv != frame1Canvases[i] {
			t.Fatalf("active bullet %q lost its cached GPU canvas after shape churn", fl.d.Text)
		}
	}
}

func BenchmarkDanmakuFullscreenHighDensity(b *testing.B) {
	const (
		bulletCount = 160
		step        = 25 * time.Millisecond
		refresh     = time.Second / 60
	)
	list := makeHighDensityDanmaku(bulletCount, step)
	a := &app{dmMergeOff: true}
	a.setDanmakuStyle(danmakuStyle{Speed: 1, Size: 18, Weight: 700, Stroke: dmStrokeThick, Opacity: 1, Area: 1})
	var f dmField
	at := 5 * time.Second
	var lastFlying []dmFlying
	start := time.Unix(1700000000, 0)
	a.now = func() time.Time { return start }
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.danmakuLayer(c, "dm-hd-bench", true, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				flying, next := flyDanmakuArea(a, &f, list, sameDanmaku, at, w, h, pt)
				lastFlying = flying
				return flying, next
			})
		})
	}, 1920, 800, ui.TesterOptions{Now: start})
	a.now = tt.Now
	if len(lastFlying) < 140 {
		b.Fatalf("expected >= 140 simultaneous bullets, got %d", len(lastFlying))
	}

	bakesBefore := a.dmSprites.bakes
	b.ResetTimer()
	b.ReportAllocs()
	for i := range b.N {
		at = 5*time.Second + time.Duration(i%30)*refresh
		tt.Advance(refresh)
	}
	b.StopTimer()
	extraBakes := a.dmSprites.bakes - bakesBefore
	b.ReportMetric(float64(len(lastFlying)), "flying/op")
	b.ReportMetric(float64(extraBakes)/float64(b.N), "bakes/op")
	if extraBakes != 0 {
		b.Fatalf("steady-state benchmark performed %d redundant sprite bakes over %d frames", extraBakes, b.N)
	}
}
