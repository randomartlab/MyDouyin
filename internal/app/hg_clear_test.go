package app

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"douyin/internal/hg"

	"github.com/egoist/mygo/ui"
)

// #330, #357, #524: with the pointer resting on the picture, neither auto-next
// nor 上一集 brings the hidden bar back, in the window, 清屏, 网页全屏 and
// 全屏 alike; moving the pointer still does.
func TestHGAutoNextKeepsClearScreen(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ clear, theater, full bool }{{}, {clear: true}, {theater: true}, {full: true}} {
		svc := &playerStubHGService{
			resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
				return hg.Playback{EpisodeID: epID, Duration: time.Minute, ExpiresAt: time.Now().Add(10 * time.Minute),
					Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}}}, nil
			},
		}
		a, tt, opened, mu := newHGPlayerTestEnv(t, svc, time.Minute)
		a.switchMode(modeHongguo)
		a.setClear(tc.clear)
		a.theater = tc.theater
		a.setFullScreen(tc.full)
		tt.Frame()
		a.hgOpenPlayer(hg.Series{ID: "ser-clear", Title: "沉浸连播剧", EpisodeCount: 2},
			[]hg.Episode{{ID: "ep-1", Index: 1, Duration: time.Minute}, {ID: "ep-2", Index: 2, Duration: time.Minute}}, 0)
		waitUntil(t, a, tt, "ep-1 ready", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading })
		tt.Move(400, 300)
		tt.Frame()
		tt.Advance(controlsHideAfter + 500*time.Millisecond)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		if _, ok := tt.Find("进度"); ok {
			t.Fatalf("%+v: controls still up before the episode ends", tc)
		}

		mu.Lock()
		vp1 := (*opened)[0].player
		mu.Unlock()
		vp1.setErr(io.EOF)
		barShown := false
		tt.Frame()
		waitUntil(t, a, tt, "auto-next to ep-2", func() bool {
			if _, ok := tt.Find("进度"); ok {
				barShown = true
			}
			return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
		})
		tt.Frame()
		if _, ok := tt.Find("进度"); ok {
			barShown = true
		}
		if a.hg.player.epIdx != 1 {
			t.Fatalf("%+v: did not auto-advance to ep-2", tc)
		}
		if barShown {
			t.Fatalf("%+v: auto-next popped the controls up", tc)
		}
		a.hg.player.lastNav = time.Time{}
		a.hgStepEpisode(-1)
		waitUntil(t, a, tt, "back to ep-1", func() bool {
			if _, ok := tt.Find("进度"); ok {
				barShown = true
			}
			return a.hg.player.epIdx == 0 && a.hg.player.pl.vp != nil && !a.hg.player.loading
		})
		tt.Frame()
		if _, ok := tt.Find("进度"); ok || barShown {
			t.Fatalf("%+v: switching episode popped the controls up", tc)
		}
		tt.Move(420, 310)
		tt.Frame()
		if _, ok := tt.Find("进度"); !ok {
			t.Fatalf("%+v: moving the pointer no longer wakes the controls", tc)
		}
	}
}

// #350: in 清屏, the window's buttons hide until hovered while a player
// shows, 红果's and 抖音's alike, and nowhere else.
func TestClearScreenHidesWindowButtonsOverPlayers(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{EpisodeID: epID, Duration: time.Minute, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}}}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, time.Minute)
	a.switchMode(modeHongguo)
	a.setClear(true)
	tt.Frame()
	if a.buttonsHide {
		t.Fatal("清屏 on 红果's home, no player: the buttons hid")
	}
	a.hgOpenPlayer(hg.Series{ID: "ser-buttons", Title: "按钮剧", EpisodeCount: 1}, []hg.Episode{{ID: "ep-1", Index: 1, Duration: time.Minute}}, 0)
	waitUntil(t, a, tt, "ep-1 ready", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil })
	tt.Frame()
	if !a.buttonsHide {
		t.Fatal("清屏 over 红果's player: the buttons still show")
	}
	a.setClear(false)
	tt.Frame()
	if a.buttonsHide {
		t.Fatal("清屏 off: the buttons stayed hidden")
	}

	p := stub("推荐", 1)
	d := withRoots(&app{pages: []*page{p}})
	dt := newTester(d)
	dt.Frame()
	dt.Key(0, ui.KeyJ)
	dt.Frame()
	if !d.clear || !d.buttonsHide {
		t.Fatalf("清屏 over 抖音's player: clear %v, buttons hidden %v", d.clear, d.buttonsHide)
	}
}

// #405: in 红果's 清屏 mode, the series title and bottom bar stay hidden (and
// remain hidden across auto-next), while bullet comments stay controlled solely
// by the 弹 toggle (!a.dmOff).
func TestHGClearScreenKeepsDanmakuControlledByToggle(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
		danmakuFn: func(_ context.Context, _, epID string, _ int64, _ string) (hg.DanmakuPage, error) {
			return hg.DanmakuPage{
				Items: []hg.Danmaku{
					{At: 8 * time.Second, Text: "清屏也要看弹幕-" + epID},
					{At: 9 * time.Second, Text: "高能名场面-" + epID},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	a.setClear(true)
	a.dmOff = false
	tt.Frame()

	a.hgOpenPlayer(hg.Series{ID: "ser-clear-dm", Title: "沉浸弹幕剧", EpisodeCount: 2},
		[]hg.Episode{{ID: "ep-1", Index: 1, Duration: 90 * time.Second}, {ID: "ep-2", Index: 2, Duration: 90 * time.Second}}, 0)
	waitUntil(t, a, tt, "ep-1 stream and danmaku ready", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading && a.hg.player.dmLoaded
	})
	tt.Advance(controlsHideAfter + 500*time.Millisecond)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	mu.Lock()
	vp1 := (*opened)[0].player
	mu.Unlock()
	vp1.setPos(10 * time.Second)
	tt.Frame()

	// (a) 清屏 ON + 弹 ON: stage top overlay and bottom controls stay hidden while bullets render.
	if _, ok := tt.Find("进度"); ok {
		t.Fatal("清屏 ON + 弹 ON: bottom controls should be hidden")
	}
	if tt.HasText("第 1 集") {
		t.Fatalf("清屏 ON + 弹 ON: stage top title overlay should be hidden; texts=%q", tt.Texts())
	}
	if lanes := a.hg.player.dm.lane; len(lanes) != 2 {
		t.Fatalf("清屏 ON + 弹 ON: expected 2 flying bullets, got lanes=%v", lanes)
	}
	withBullets := slices.Clone(tt.Image().Pix)

	// (b) 清屏 ON + 弹 OFF: neither controls/overlay nor bullets render.
	a.dmOff = true
	tt.Frame()
	if _, ok := tt.Find("进度"); ok {
		t.Fatal("清屏 ON + 弹 OFF: bottom controls should stay hidden")
	}
	if tt.HasText("第 1 集") {
		t.Fatalf("清屏 ON + 弹 OFF: stage top title overlay should stay hidden; texts=%q", tt.Texts())
	}
	withoutBullets := tt.Image().Pix
	changed := 0
	for i := 0; i < len(withBullets); i += 4 {
		if withBullets[i] != withoutBullets[i] || withBullets[i+1] != withoutBullets[i+1] || withBullets[i+2] != withoutBullets[i+2] {
			changed++
		}
	}
	if changed < 1000 {
		t.Fatalf("清屏 ON: toggling 弹 OFF should remove bullet pixels, only %d pixels changed", changed)
	}

	// Re-enable 弹 and auto-advance to ep-2: controls stay hidden while ep-2 bullets fly.
	a.dmOff = false
	tt.Frame()
	vp1.setErr(io.EOF)
	barShown := false
	tt.Frame()
	waitUntil(t, a, tt, "auto-next to ep-2 with danmaku", func() bool {
		if _, ok := tt.Find("进度"); ok {
			barShown = true
		}
		return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading && a.hg.player.dmLoaded
	})
	mu.Lock()
	vp2 := (*opened)[len(*opened)-1].player
	mu.Unlock()
	vp2.setPos(10 * time.Second)
	tt.Frame()
	if _, ok := tt.Find("进度"); ok || barShown {
		t.Fatal("清屏 ON + 弹 ON: auto-next popped the controls up")
	}
	if lanes := a.hg.player.dm.lane; len(lanes) != 2 {
		t.Fatalf("清屏 ON + 弹 ON after auto-next: expected 2 flying bullets on ep-2, got lanes=%v", lanes)
	}
}

func TestHGEpisodeSwitchDebouncesLoadingOverlay(t *testing.T) {
	t.Parallel()
	const loadingText = "正在解析播放地址…"
	gateEp2 := make(chan struct{})
	gateEp3 := make(chan struct{})

	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			switch epID {
			case "ep-2":
				<-gateEp2
			case "ep-3":
				<-gateEp3
			case "ep-4":
				return hg.Playback{}, errors.New("playback Boom")
			}
			return hg.Playback{
				EpisodeID: epID,
				Duration:  time.Minute,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, time.Minute)
	a.switchMode(modeHongguo)
	tt.Frame()

	eps := []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: time.Minute},
		{ID: "ep-2", Index: 2, Duration: time.Minute},
		{ID: "ep-3", Index: 3, Duration: time.Minute},
		{ID: "ep-4", Index: 4, Duration: time.Minute},
	}
	a.hgOpenPlayer(hg.Series{ID: "ser-debounce", Title: "防抖连播剧", EpisodeCount: len(eps)}, eps, 0)
	waitUntil(t, a, tt, "ep-1 ready", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	mu.Lock()
	vp1 := (*opened)[0].player
	mu.Unlock()
	vp1.setErr(io.EOF)
	tt.Frame()
	waitUntil(t, a, tt, "ep-2 loading", func() bool {
		return a.hg.player.epIdx == 1 && a.hg.player.loading
	})
	if tt.HasText(loadingText) {
		t.Fatalf("frame 1 of auto-next flashed %q", loadingText)
	}
	tt.Advance(200 * time.Millisecond)
	if tt.HasText(loadingText) {
		t.Fatalf("200ms into auto-next showed %q before 450ms threshold", loadingText)
	}
	flashed := false
	close(gateEp2)
	waitUntil(t, a, tt, "ep-2 ready", func() bool {
		if tt.HasText(loadingText) {
			flashed = true
		}
		return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	tt.Frame()
	if flashed || tt.HasText(loadingText) {
		t.Fatalf("fast 200ms episode switch flashed %q", loadingText)
	}

	tt.Move(400, 300)
	tt.Frame()
	if err := tt.Click("下一集"); err != nil {
		t.Fatalf("click 下一集: %v", err)
	}
	if !a.hg.player.loading || a.hg.player.epIdx != 2 {
		t.Fatalf("expected ep-3 loading, got epIdx=%d loading=%v", a.hg.player.epIdx, a.hg.player.loading)
	}
	if tt.HasText(loadingText) {
		t.Fatalf("frame 1 of manual switch flashed %q", loadingText)
	}
	tt.Advance(440 * time.Millisecond)
	if tt.HasText(loadingText) {
		t.Fatalf("440ms into manual switch showed %q early", loadingText)
	}
	tt.Advance(20 * time.Millisecond)
	if !tt.HasText(loadingText) {
		t.Fatalf("460ms into slow switch did not render %q; texts=%q", loadingText, tt.Texts())
	}
	close(gateEp3)
	waitUntil(t, a, tt, "ep-3 ready", func() bool {
		return a.hg.player.epIdx == 2 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	if tt.HasText(loadingText) {
		t.Fatalf("%q remained on screen after ep-3 finished loading", loadingText)
	}

	a.hg.player.lastNav = time.Time{}
	a.hgStepEpisode(1)
	tt.Frame()
	waitUntil(t, a, tt, "ep-4 error", func() bool {
		return a.hg.player.epIdx == 3 && !a.hg.player.loading
	})
	if tt.HasText(loadingText) {
		t.Fatalf("error state showed %q", loadingText)
	}
	if !tt.HasText("重试") {
		t.Fatalf("playback error did not render retry banner immediately; texts=%q", tt.Texts())
	}
}

// An auto-next keeps the last frame up while the next episode opens. On
// Windows that takes 0.5–1.5s for a short drama, which must not pop
// 「正在解析播放地址…」 every episode; a stall past 2s still says so (#961).
func TestHGAutoNextHidesLoadingOverlayUnlessStalled(t *testing.T) {
	t.Parallel()
	const loadingText = "正在解析播放地址…"
	gates := map[string]chan struct{}{"ep-2": make(chan struct{}), "ep-3": make(chan struct{})}
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			if g := gates[epID]; g != nil {
				<-g
			}
			return hg.Playback{
				EpisodeID: epID,
				Duration:  time.Minute,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, time.Minute)
	a.switchMode(modeHongguo)
	tt.Frame()
	eps := []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: time.Minute},
		{ID: "ep-2", Index: 2, Duration: time.Minute},
		{ID: "ep-3", Index: 3, Duration: time.Minute},
	}
	a.hgOpenPlayer(hg.Series{ID: "ser-961", Title: "短剧连播", EpisodeCount: len(eps)}, eps, 0)
	waitUntil(t, a, tt, "ep-1 ready", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	autoNext := func(idx int) {
		t.Helper()
		mu.Lock()
		vp := (*opened)[len(*opened)-1].player
		mu.Unlock()
		vp.setErr(io.EOF)
		tt.Frame()
		waitUntil(t, a, tt, "auto-next loading", func() bool {
			return a.hg.player.epIdx == idx && a.hg.player.loading
		})
	}

	// A 1.2s switch, typical for Windows: the overlay never shows.
	autoNext(1)
	for range 6 {
		tt.Advance(200 * time.Millisecond)
		if tt.HasText(loadingText) {
			t.Fatalf("auto-next showed %q within a normal 1.2s switch", loadingText)
		}
	}
	close(gates["ep-2"])
	waitUntil(t, a, tt, "ep-2 ready", func() bool {
		if tt.HasText(loadingText) {
			t.Fatalf("auto-next flashed %q as ep-2 opened", loadingText)
		}
		return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	// A real stall still tells the user what is going on.
	autoNext(2)
	tt.Advance(1900 * time.Millisecond)
	if tt.HasText(loadingText) {
		t.Fatalf("auto-next showed %q before 2s", loadingText)
	}
	tt.Advance(200 * time.Millisecond)
	if !tt.HasText(loadingText) {
		t.Fatalf("auto-next stalled 2.1s without %q; texts=%q", loadingText, tt.Texts())
	}
	close(gates["ep-3"])
	waitUntil(t, a, tt, "ep-3 ready", func() bool {
		return a.hg.player.epIdx == 2 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	if tt.HasText(loadingText) {
		t.Fatalf("%q stayed after ep-3 opened", loadingText)
	}
}
