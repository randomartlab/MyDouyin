package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func TestDanmakuWindowAndLoop(t *testing.T) {
	t.Parallel()
	a := &app{}
	s := &slot{danmaku: []dy.Danmaku{{At: time.Second, Text: "past"}, {At: 35 * time.Second, Text: "visible"}, {At: 50 * time.Second, Text: "next"}}, dmTo: 64 * time.Second, lastAt: 60 * time.Second}
	a.loadDanmaku(s, 40*time.Second)
	if len(s.danmaku) != 2 || s.danmaku[0].Text != "visible" {
		t.Fatal("old bullet comments retained or visible ones lost")
	}
	a.watch(s, 0)
	if len(s.danmaku) != 0 || s.dmTo != 0 || s.dmGen != 1 {
		t.Fatal("loop did not restart the bounded bullet-comment window")
	}
}

func TestDanmakuReloadKeepsFlyingComments(t *testing.T) {
	t.Parallel()
	a := &app{}
	for _, at := range []time.Duration{0, 7 * time.Second, 32 * time.Second, 33 * time.Second, 64 * time.Second, 65 * time.Second} {
		for _, reload := range []string{"seek", "resume"} {
			s := &slot{v: dy.Video{Duration: time.Minute * 5}, resume: at}
			if reload == "seek" {
				s.dec = &paced{}
				a.seek(s, at)
			} else {
				a.release(s)
			}
			start := max(0, at-flight)
			if s.dmTo > start || s.dmTo+32*time.Second <= start {
				t.Errorf("%s at %v: starts loading at %v, missing flying comments from %v", reload, at, s.dmTo, start)
			}
		}
	}
}

func TestDanmakuSkipsMissedWindows(t *testing.T) {
	t.Parallel()
	a := &app{dmOff: true}
	s := &slot{dmTo: 32 * time.Second, dmLoading: true, v: dy.Video{Duration: time.Hour}}
	a.loadDanmaku(s, 10*time.Minute)
	if s.dmTo != 32*time.Second {
		t.Fatal("moved the window while its request was still in flight")
	}
	s.dmLoading = false
	a.loadDanmaku(s, 10*time.Minute)
	if s.dmTo != 576*time.Second {
		t.Fatalf("after leaving danmaku off: next window starts at %v, want 9m36s", s.dmTo)
	}
}

func TestSeekingDoesNotAutoAdvance(t *testing.T) {
	t.Parallel()
	a := &app{autoNext: true}
	s := &slot{lastAt: 42 * time.Second, seekTarget: 42 * time.Second, seeking: true}
	if a.watch(s, time.Second) || a.watch(s, 42*time.Second) {
		t.Fatal("async seek mistaken for end of video")
	}
	if !a.watch(s, 0) {
		t.Fatal("real loop no longer advances")
	}
}

func TestProfileSelectionBeforeQueuedAutoNext(t *testing.T) {
	t.Parallel()
	p := stub("@作者", 3)
	p.grid, p.playing = true, true
	p.list[0].v.Desc = "第一条作品"
	p.list[1].v.Desc = "第二条作品"
	p.list[2].v.Desc = "第三条作品"
	a := withRoots(&app{pages: []*page{stub("推荐", 1), p}, autoNext: true, posted: make(chan func(), 8)})
	s := p.list[0]
	ready(t, s)
	defer s.vp.Close()
	tt := newTester(a)
	for range 3 {
		tt.Wheel(650, 300, 0, -40)
	}
	if p.idx != 0 {
		t.Fatalf("scrolled past first work to %d", p.idx)
	}
	// The old video's clock wrapped, but navigation wins before its queued update runs.
	s.lastAt = 30 * time.Second
	tt.Frame()
	var advance func()
	select {
	case advance = <-a.posted:
	default:
		t.Fatal("loop did not schedule auto-next")
	}
	a.back()
	tt.Frame()
	if err := tt.Click("第二条作品"); err != nil {
		t.Fatal(err)
	}
	advance()
	tt.Frame()
	if p.idx != 1 || !p.playing {
		t.Fatalf("queued auto-next overrode clicked work: index %d", p.idx)
	}
	tt.Wheel(650, 300, 0, -40)
	if p.idx != 0 {
		t.Fatalf("cannot scroll back from selected work: index %d", p.idx)
	}
}

func TestPlaybackShowsCoverUntilFirstPicture(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	s := p.list[0]
	s.v.Poster = "cover"
	cover := image.NewRGBA(image.Rect(0, 0, 160, 90))
	draw.Draw(cover, cover.Bounds(), image.NewUniform(color.RGBA{R: 230, B: 180, A: 255}), image.Point{}, draw.Src)
	a := withRoots(&app{pages: []*page{p}, img: newImages(nil, nil)})
	a.img.m[s.v.Poster] = &picture{bmp: ui.NewBitmap(cover)}
	tt := newTester(a)
	tt.Frame()
	coverVisible := func() bool {
		pixel := tt.Image().RGBAAt(650, 380)
		return pixel.R > 200 && pixel.B > 150 && pixel.G < 20
	}
	if !coverVisible() || tt.HasText("视频载入中") {
		t.Fatal("loading stage should show the cover without a loading label")
	}
	tt.ClickAt(650, 380)
	tt.Advance(doubleClickWait)
	if !a.paused {
		t.Fatal("cover intercepted the playback click")
	}
	ready(t, s)
	defer s.vp.Close()
	tt.Frame()
	if coverVisible() {
		t.Fatal("cover remained over the first picture")
	}
}

func TestPlaybackErrorCanRetry(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	s := p.list[0]
	s.loading = false
	s.err = errors.New("network error")
	a := &app{pages: []*page{p}, posted: make(chan func(), 1)}
	tt := newTester(a)
	if !tt.HasText("视频暂时无法播放") {
		t.Fatal("playback error invisible")
	}
	if err := tt.Click("重新加载"); err != nil {
		t.Fatal(err)
	}
	if !s.loading || s.err != nil {
		t.Fatal("retry did not clear failed state")
	}
	a.release(s)
	select {
	case fn := <-a.posted:
		fn()
	case <-time.After(time.Second):
		t.Fatal("canceled retry did not return")
	}
}

func TestNavigationKeepsPlayer(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	a := &app{pages: []*page{p}, paused: true}
	s := p.list[0]
	ready(t, s)
	s.dec = &paced{}
	s.dec.done.Store(int64(42 * time.Second))
	// The still decoder is closed by VideoPlayer; dec supplies only the clock.
	before := s.vp
	a.open(&page{title: "合集", grid: true, done: true})
	if s.vp != before || s.vp.Playing() || s.at() != 42*time.Second {
		t.Fatal("opening a collection lost the player or position")
	}
	a.open(&page{title: "作者", grid: true, done: true})
	a.back()
	a.back()
	if s.vp != before || s.loading || !a.paused || s.at() != 42*time.Second {
		t.Fatal("return did not preserve player, pause, and progress")
	}
	a.release(s)
	if s.resume != 42*time.Second {
		t.Fatalf("released progress = %v", s.resume)
	}
}

func TestOnlyOneHeldPlayer(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 3)
	a := &app{pages: []*page{p}}
	for _, s := range p.list {
		ready(t, s)
	}
	a.hold(p.list[0])
	a.hold(p.list[1])
	if p.list[0].vp != nil || a.held != p.list[1] {
		t.Fatal("more than one held player")
	}
	p.idx = 2
	a.fill()
	if p.list[0].vp != nil || p.list[1].vp == nil || p.list[2].vp == nil {
		t.Fatal("wrong playback budget")
	}
	for _, s := range p.list {
		a.release(s)
	}
}

func TestReleaseCancelsLoadingAndAllowsRetry(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	s := &slot{loading: true, cancel: cancel, err: errors.New("failed"), loadGen: 4, dmLoading: true, danmaku: nil}
	a := &app{}
	a.release(s)
	if ctx.Err() == nil || s.loading || s.err != nil || s.loadGen != 5 || s.dmLoading {
		t.Fatal("release left stale loading/error state")
	}
	if _, err := a.build(ctx, s.v, a.vodOptionsFunc(), "", 0, 0, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled build: %v", err)
	}
}

func TestPicturesBoundDecodedSizeAndMemory(t *testing.T) {
	t.Parallel()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1920, 1080))); err != nil {
		t.Fatal(err)
	}
	bmp, err := decodePicture(data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if w, h := bmp.Size(); w != 720 || h != 405 {
		t.Fatalf("cover size %dx%d", w, h)
	}
	im := newImages(nil, nil)
	im.frame = 1
	im.m["old"] = &picture{bmp: bmp, bytes: pictureBudget, used: 0}
	im.m["shown"] = &picture{bmp: bmp, bytes: 720 * 405 * 4, used: 1}
	im.bytes = pictureBudget + 720*405*4
	im.sweep()
	if im.m["old"] != nil || im.m["shown"] == nil || im.bytes != 720*405*4 {
		t.Fatal("byte budget did not evict offscreen pictures")
	}
}

func TestPicturesDoNotQueueOffscreenDownloads(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	gate := make(chan struct{})
	done := make(chan func(), 16)
	im := newImages(func(string) ([]byte, error) { calls.Add(1); <-gate; return nil, errors.New("test") }, func(fn func()) { done <- fn })
	limit := cap(im.slots)
	for i := 0; i < 100; i++ {
		im.get(string(rune(i + 1)))
	}
	if len(im.slots) != limit {
		t.Fatalf("active downloads %d, want %d", len(im.slots), limit)
	}
	close(gate)
	for range limit {
		select {
		case fn := <-done:
			fn()
		case <-time.After(time.Second):
			t.Fatal("image load did not finish")
		}
	}
	if int(calls.Load()) != limit {
		t.Fatalf("downloads queued for hidden images: %d, want %d", calls.Load(), limit)
	}
}

// Measure real decoder allocation using the same 1080p frame repeatedly.
func BenchmarkPictureDecode(b *testing.B) {
	var data bytes.Buffer
	png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1920, 1080)))
	for _, tc := range []struct {
		name   string
		decode func([]byte) (*ui.Bitmap, error)
	}{{"original", ui.DecodeBitmap}, {"bounded", decodePicture}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				bmp, err := tc.decode(data.Bytes())
				if err != nil {
					b.Fatal(err)
				}
				w, h := bmp.Size()
				b.ReportMetric(float64(w*h*4), "retained-pixel-bytes")
			}
		})
	}
}

// #153: a minimized window builds no frame, yet 连播 moves on as the video
// loops, not once the window shows again.
func TestMinimizedFeedMovesOnAsVideoLoops(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 2)
	a := withRoots(&app{pages: []*page{p}, autoNext: true, posted: make(chan func(), 8)})
	s := p.list[0]
	ready(t, s)
	defer s.vp.Close()
	s.resume = 9 * time.Second // where it plays, with no sound or stream to tell
	a.followVideo()
	s.resume = 200 * time.Millisecond
	a.followVideo()
	select {
	case advance := <-a.posted:
		advance()
	default:
		t.Fatal("the video looped while minimized and 连播 did not move on")
	}
	if p.idx != 1 {
		t.Fatalf("playing video %d, want the next one", p.idx)
	}
}

// #229: 倒序连播 goes up an author's works as each video ends, stops at the
// first, and leaves a feed going down; its chip shows by 连播 in the author's
// page alone and is kept.
func TestReverseAutoNextInAuthorWorks(t *testing.T) {
	t.Parallel()
	works := stub("@作者", 3)
	works.authorID, works.idx = "au", 1
	a := withRoots(&app{pages: []*page{works}, autoNext: true, reverseNext: true, posted: make(chan func(), 8), settingsFile: t.TempDir() + "/settings.json"})
	ends := func(p *page) {
		t.Helper()
		s := p.list[p.idx]
		if s.vp == nil {
			ready(t, s)
			vp := s.vp
			t.Cleanup(func() { vp.Close() })
		}
		s.resume = 9 * time.Second
		a.followVideo()
		s.resume = 200 * time.Millisecond
		a.followVideo()
		select {
		case advance := <-a.posted:
			advance()
		default:
			t.Fatal("the video looped and 连播 did not move")
		}
	}
	ends(works)
	if works.idx != 0 {
		t.Fatalf("倒序连播 from work 1 went to %d, want 0", works.idx)
	}
	ends(works)
	if works.idx != 0 || a.toast == "" {
		t.Fatalf("at the first work: playing %d, toast %q", works.idx, a.toast)
	}
	a.toast = ""

	tt := newTester(a)
	tt.Frame()
	openBarMore(t, tt)
	if err := tt.Click("倒序"); err != nil {
		t.Fatalf("no 倒序 chip in the author's works: %v; %q", err, tt.Texts())
	}
	tt.Frame()
	if a.reverseNext {
		t.Fatal("the 倒序 chip did not turn it off")
	}
	tt.Click("倒序")
	tt.Frame()
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if !next.reverseNext {
		t.Fatal("倒序连播 not kept")
	}

	feed := stub("推荐", 2)
	a.pages = []*page{feed}
	tt.Frame()
	if _, ok := tt.Access("倒序"); ok {
		t.Fatal("a feed shows the 倒序 chip")
	}
	ends(feed)
	if feed.idx != 1 {
		t.Fatalf("倒序连播 turned a feed around: playing %d, want 1", feed.idx)
	}
}

// #220: 切走窗口时, chosen in 设置 and kept, pauses what plays as the app is
// left and plays it on as it comes back, leaving what the user paused
// paused; 自动小窗播放 plays it on in 小窗, which coming back closes, and
// with 小窗 open nothing more happens.
func TestLeavingTheAppPausesOrOpensPip(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	p := stub("推荐", 2)
	a := withRoots(&app{pages: []*page{p}})
	a.loadSettings(file)
	tt := newTester(a)
	a.openSettings(settingsLook)
	tt.Frame()
	if err := tt.Click("自动暂停"); err != nil {
		t.Fatalf("自动暂停: %v; %q", err, tt.Texts())
	}
	tt.Frame()
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if a.blurAction != blurPause || next.blurAction != blurPause {
		t.Fatalf("自动暂停 chosen %q, read back %q", a.blurAction, next.blurAction)
	}

	a.leftApp()
	if !a.paused {
		t.Fatal("left the app, the video plays on")
	}
	a.cameBack()
	if a.paused {
		t.Fatal("came back, the video stays paused")
	}
	a.toggle() // the user pauses it
	a.leftApp()
	a.cameBack()
	if !a.paused {
		t.Fatal("came back, the video the user paused plays")
	}

	a.toggle()
	a.blurAction = blurPip
	a.leftApp()
	if !a.pipOn {
		t.Fatal("left the app, 小窗 did not open")
	}
	a.blurAction = blurPause
	a.leftApp() // 小窗's own going: nothing more
	if a.paused {
		t.Fatal("with 小窗 open, leaving paused it")
	}
	a.cameBack()
	if a.pipOn || a.paused {
		t.Fatalf("came back: 小窗 %v, paused %v", a.pipOn, a.paused)
	}
}
