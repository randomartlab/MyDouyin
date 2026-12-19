package app

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"io"
	"log"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"douyin/internal/media"
	"github.com/egoist/mygo/ui"
)

type streamFrames struct{ n int }

func (d *streamFrames) Next() (ui.VideoFrame, error) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{R: uint8(d.n), A: 255})
	d.n++
	return ui.VideoFrame{Image: img, Duration: 500 * time.Millisecond}, nil
}
func (d *streamFrames) Rewind() error { d.n = 0; return nil }
func (d *streamFrames) Seek(at time.Duration) (time.Duration, error) {
	d.n = int(at / (time.Second / 2))
	return time.Duration(d.n) * (time.Second / 2), nil
}

func TestStreamSourceReaderWithReducedMotion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		vp, err := media.NewSourcePlayer(&streamFrames{})
		if err != nil {
			t.Fatal(err)
		}
		defer vp.Close()
		vp.SetMuted(false)
		vp.Play()
		p := &streamPlayer{engine: vp}
		tt := ui.NewTesterWith(func(c *ui.Context) {
			video(c, p).Fill()
		}, 4, 4, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Now: time.Unix(1, 0)})
		tt.Frame()
		for i := 1; i <= 52; i++ {
			synctest.Wait()
			tt.Advance(500 * time.Millisecond)
			if err := p.Err(); err != nil {
				t.Fatalf("position=%v pictures=%d: %v", vp.Position(), vp.PictureCount(), err)
			}
			if vp.Muted() || vp.Position() != time.Duration(i)*time.Second/2 || vp.PictureCount() != uint64(i+1) || tt.Image().RGBAAt(2, 2).R != uint8(i) {
				t.Fatalf("tick %d: position=%v pictures=%d pixel=%v", i, vp.Position(), vp.PictureCount(), tt.Image().RGBAAt(2, 2))
			}
		}
	})
}

func TestStreamPlayerDrawsAndLoops(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow playback/wall-clock test in short mode")
	}
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	live, err := media.OpenVideo(t.Context(), "file://"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	p, err := newStreamPlayer(live, true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	tt := ui.NewTester(func(c *ui.Context) { video(c, p).Fill() }, 160, 90)
	tt.Frame()
	first := tt.Image().RGBAAt(80, 45)
	bitmap := p.bitmap
	changed, looped := false, false
	previous := live.Position()
	end := time.Now().Add(4 * time.Second)
	for time.Now().Before(end) && (!changed || !looped) {
		time.Sleep(16 * time.Millisecond)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		at := live.Position()
		changed = changed || tt.Image().RGBAAt(80, 45) != first
		looped = looped || at+500*time.Millisecond < previous
		previous = at
		if p.Err() != nil {
			t.Fatal(p.Err())
		}
		if p.bitmap != bitmap {
			t.Fatal("created a new bitmap while playing")
		}
	}
	if !changed || !looped {
		t.Fatalf("picture changed=%v looped=%v", changed, looped)
	}
	pl := players{vp: p, live: live}
	pl.pause()
	tt.Frame()
	frozen := tt.Image().RGBAAt(80, 45)
	// Looping seeks and their last decoded picture complete asynchronously after Pause.
	stableSince := time.Now()
	end = time.Now().Add(time.Second)
	for time.Now().Before(end) && (live.Seeking() || time.Since(stableSince) < 100*time.Millisecond) {
		time.Sleep(10 * time.Millisecond)
		tt.Advance(10 * time.Millisecond)
		tt.Frame()
		if picture := tt.Image().RGBAAt(80, 45); picture != frozen || live.Seeking() {
			frozen, stableSince = picture, time.Now()
		}
	}
	if live.Seeking() || time.Since(stableSince) < 100*time.Millisecond {
		t.Fatal("paused picture did not settle after the loop")
	}
	time.Sleep(100 * time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if p.Playing() || tt.Image().RGBAAt(80, 45) != frozen {
		t.Fatal("paused picture kept moving")
	}
	pl.play(false)
	if !p.Playing() {
		t.Fatal("player did not resume")
	}
}

type liveEndEngine struct {
	*ui.VideoPlayer
	ended bool
}

func (e *liveEndEngine) Ended() bool { return e.ended }

func TestStreamLiveEnded(t *testing.T) {
	for _, muted := range []bool{false, true} {
		vp, err := ui.NewVideoPlayer(still{})
		if err != nil {
			t.Fatal(err)
		}
		defer vp.Close()
		vp.SetMuted(muted)
		e := &liveEndEngine{VideoPlayer: vp}
		p := &streamPlayer{room: true, engine: e}
		tt := ui.NewTester(p.watch, 4, 4)
		tt.Frame()
		if err := p.Err(); err != nil {
			t.Fatal(err)
		}
		e.ended = true
		tt.Frame()
		if err := p.Err(); err != io.ErrUnexpectedEOF {
			t.Errorf("muted=%v: ended live error = %v, want unexpected EOF", muted, err)
		}
	}
}

func TestLivePictureTimeoutAfterWindowReturns(t *testing.T) {
	t.Parallel()
	vp, err := ui.NewVideoPlayer(still{})
	if err != nil {
		t.Fatal(err)
	}
	defer vp.Close()
	p := &streamPlayer{room: true, engine: vp}
	now := time.Now()
	p.watchState(now, true, false, true, 0, 0)
	now = now.Add(time.Minute) // no draws while minimized
	for i := 0; i <= 5; i++ {
		p.Play() // a feed sync during playback must not restart the timer
		p.watchState(now.Add(time.Duration(i)*time.Second), true, false, true, time.Duration(i+60)*time.Second, 0)
		if i < 5 && p.Err() != nil {
			t.Fatalf("timed out after %d visible seconds", i)
		}
	}
	if p.Err() != errLivePictureStalled {
		t.Fatalf("frozen picture with advancing audio: %v", p.Err())
	}
}

func TestStreamWatchDoesNotFailWhileAdvancingAndClearsRecoveredTimeout(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	p := &streamPlayer{}

	// Engine reports ready+buffering (e.g. Media Foundation waiting event without
	// a matching playing event), while playback position keeps advancing past 20s.
	for i := 0; i <= 50; i++ {
		now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
		pos := time.Duration(i) * 500 * time.Millisecond
		p.watchState(now, true, true, true, pos, 0)
		if p.Err() != nil {
			t.Fatalf("step %d (%v): false error while position advanced: %v", i, now.Sub(t0), p.Err())
		}
	}

	// Genuine stall (position frozen while buffering for >20s) must still fail.
	stallStart := t0.Add(26 * time.Second)
	for i := 0; i <= 45; i++ {
		now := stallStart.Add(time.Duration(i) * 500 * time.Millisecond)
		p.watchState(now, true, true, true, 25*time.Second, 0)
	}
	if p.Err() != errNoPicture {
		t.Fatalf("expected errNoPicture after genuine stall, got %v", p.Err())
	}

	// Once playback resumes (not buffering, or position advances), the transient
	// timeout error must clear so the error overlay does not stay over playing video.
	p.watchState(stallStart.Add(23*time.Second), true, false, true, 26*time.Second, 0)
	if p.Err() != nil {
		t.Fatalf("expected errNoPicture to clear once playback resumed, got %v", p.Err())
	}
}

// Media Foundation waiting on a stream that stopped sending reports no
// buffering (measured on Windows 11, 2026-11-28): a video with sound whose
// position stands still fails all the same, while a muted one, which MyGo
// may hold still, does not.
func TestStreamWatchFailsAStillVideoWithSoundThatReportsNoBuffering(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	for _, mustAdvance := range []bool{true, false} {
		p := &streamPlayer{}
		for i := 0; i <= 50; i++ {
			p.watchState(t0.Add(time.Duration(i)*500*time.Millisecond), true, false, mustAdvance, 37*time.Second, 0)
		}
		if got := p.Err() == errNoPicture; got != mustAdvance {
			t.Errorf("mustAdvance=%v: still for 25 s gave %v", mustAdvance, p.Err())
		}
	}
}

// #310: a seek Media Foundation never confirms holds the position at its
// target while the video plays on. New pictures keep it playing: it must
// not fail as showing no picture and reopen from the start every 20 s.
func TestStreamWatchKeepsAVideoShowingNewPicturesAtAHeldPosition(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 7, 17, 28, 0, 0, time.UTC)
	p := &streamPlayer{}
	for i := 0; i <= 60; i++ {
		p.watchState(t0.Add(time.Duration(i)*500*time.Millisecond), true, false, true, 42*time.Second, uint64(15*i))
		if p.Err() != nil {
			t.Fatalf("after %v of new pictures at a held position: %v", time.Duration(i)*500*time.Millisecond, p.Err())
		}
	}
}

// stallFor has p play for d with no new picture, drawn every half second
// as the feed draws it.
func stallFor(p *streamPlayer, from time.Time, d time.Duration) {
	for at := time.Duration(0); at <= d; at += 500 * time.Millisecond {
		p.watchState(from.Add(at), false, false, true, 0, 0)
	}
}

func TestStreamLiveLoopbackTimeoutAndRecovery(t *testing.T) {
	vp, err := ui.NewVideoPlayer(still{})
	if err != nil {
		t.Fatal(err)
	}
	defer vp.Close()
	vp.SetMuted(false)
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	const hint = "请检查代理软件是否绕过本地回环地址（127.0.0.1）"
	p := &streamPlayer{
		room: true, engine: vp,
		unreachedFn: func() bool { return true },
		stallDiagFn: func(reason string) (string, string) {
			if reason != errNoPicture.Error() {
				t.Errorf("stall reason = %q", reason)
			}
			return "requests=1 media_requests=0 self_probe=(ok)", hint
		},
	}
	start := time.Now()
	stallFor(p, start, 5500*time.Millisecond)
	if err := p.Err(); err != nil {
		t.Fatalf("failed before 6 s: %v", err)
	}
	p.watchState(start.Add(6*time.Second), false, true, false, 0, 0)
	if err := p.Err(); !errors.Is(err, errNoPicture) || err.Error() != hint {
		t.Fatalf("expected loopback hint wrapping errNoPicture at 6 s, got %v", err)
	}
	p.watchState(start.Add(7*time.Second), false, true, false, 0, 0)
	if got := buf.String(); strings.Count(got, "player stall:") != 1 || !strings.Contains(got, "wait=6s room=true ready=false buffering=true pos=0s pictures=0 requests=1 media_requests=0 self_probe=(ok)") {
		t.Fatalf("stall log = %q", got)
	}
	p.watchState(start.Add(8*time.Second), true, false, true, time.Second, 1)
	if err := p.Err(); err != nil {
		t.Fatalf("error after first picture: %v", err)
	}
}

func TestStreamLiveMediaRequestKeepsOriginalTimeout(t *testing.T) {
	start := time.Now()
	unreached := true
	p := &streamPlayer{room: true, unreachedFn: func() bool { return unreached }}
	stallFor(p, start, 5500*time.Millisecond)
	unreached = false
	stallFor(p, start.Add(6*time.Second), 13500*time.Millisecond)
	if err := p.Err(); err != nil {
		t.Fatalf("failed before 20 s despite a media request: %v", err)
	}
	p.watchState(start.Add(20*time.Second), false, false, true, 0, 0)
	if p.Err() != errNoPicture {
		t.Fatalf("error at 20 s = %v", p.Err())
	}
}

func TestStreamStallLogOncePerEpisode(t *testing.T) {
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	p := &streamPlayer{}
	start := time.Now()
	stallFor(p, start, 22*time.Second)
	if !errors.Is(p.Err(), errNoPicture) || strings.Count(buf.String(), "player stall:") != 1 {
		t.Fatalf("VOD stall error=%v log=%q", p.Err(), buf.String())
	}
	p.watchState(start.Add(23*time.Second), true, false, true, time.Second, 1)
	stallFor(p, start.Add(24*time.Second), 22*time.Second)
	if strings.Count(buf.String(), "player stall:") != 2 {
		t.Fatalf("second stall log=%q", buf.String())
	}
}

type failedEngine struct {
	*ui.VideoPlayer
	err error
}

func (e failedEngine) Err() error  { return e.err }
func (e failedEngine) Ready() bool { return false }

// #772: Media Foundation failed the last DASH candidate with 0xc00d0035 and
// showed that error; 20 s later the stall timer logged "player stall" and
// replaced it with "no picture for 20 s".
func TestStreamWatchLeavesAFailedEngineError(t *testing.T) {
	vp, err := ui.NewVideoPlayer(still{})
	if err != nil {
		t.Fatal(err)
	}
	defer vp.Close()
	vp.SetMuted(false)
	vp.Play()
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	mfErr := errors.New("video: Media Foundation could not play the video (error 4, 0xc00d0035)")
	p := &streamPlayer{
		engine:      failedEngine{VideoPlayer: vp, err: mfErr},
		stallDiagFn: func(string) (string, string) { return "url=<test>", "" },
	}
	tt := ui.NewTester(p.watch, 4, 4)
	for range 50 {
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
	}
	if err := p.Err(); err != mfErr {
		t.Fatalf("error after 25 s = %v, want the engine's", err)
	}
	if strings.Contains(buf.String(), "player stall:") {
		t.Fatalf("logged a stall for a failed engine: %q", buf.String())
	}
}

// #121: an on-demand stream that stops sending on a reused connection
// waits out timeouts past the 20 s before 重新加载 shows. The feed opens it
// again on its own after 10 s with no picture, once: a reopened stream
// that stalls as well shows 重新加载.
func TestFeedReopensVideoThatShowsNoPicture(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a real stream")
	}
	t.Parallel()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	p := stub("推荐", 1)
	s := p.list[0]
	s.loading = false
	s.v.PlayURL = "file://" + path
	live, err := media.OpenVideo(t.Context(), s.v.PlayURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	stalled := &streamPlayer{live: live}
	s.live, s.vp = live, stalled
	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 16)})
	defer a.release(s)

	t0 := time.Now()
	stallFor(stalled, t0, 9*time.Second)
	if a.switchStream(s) {
		t.Fatal("reopened a video that waited 9 s, within a slow start")
	}
	stallFor(stalled, t0.Add(9500*time.Millisecond), 500*time.Millisecond)
	if !a.switchStream(s) {
		t.Fatal("a video with no picture for 10 s was not reopened")
	}
	for s.vp == nil || s.vp == stalled {
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatalf("video was not reopened: vp=%v err=%v", s.vp, s.err)
		}
	}
	if !stalled.closed {
		t.Fatal("the stalled player was left open")
	}

	again, ok := s.vp.(*streamPlayer)
	if !ok {
		t.Fatalf("reopened player %T", s.vp)
	}
	stallFor(again, t0.Add(12*time.Second), 10*time.Second)
	if a.switchStream(s) {
		t.Fatal("reopened again right after a reopen: 重新加载 never shows")
	}
}

// #408: on a 50-150 KB/s link, actively downloading initial MP4 bytes must
// NOT be killed at 10 s by reloadStalledVideo or failed at 20 s by errNoPicture,
// while a truly dead 0-byte connection still triggers reloadStalledVideo at 10 s
// and a stream that stops receiving bytes (or hits vodSlowMaxWait) still recovers.
func TestReloadStalledVideoRespectsActiveByteProgress(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	// 1) Dead stream (0 new bytes after initial 256 KiB preflight): reopens at 10 s.
	deadBytes := int64(256 << 10)
	deadPlayer := &streamPlayer{
		progressFn: func() (int64, time.Time) { return deadBytes, t0 },
	}
	deadPage := stub("推荐", 1)
	deadSlot := deadPage.list[0]
	deadSlot.vp = deadPlayer
	deadApp := withRoots(&app{pages: []*page{deadPage}, posted: make(chan func(), 4)})

	stallFor(deadPlayer, t0, 9500*time.Millisecond)
	if deadApp.reloadStalledVideo(deadSlot) {
		t.Fatal("dead stream reopened before 10 s")
	}
	deadPlayer.watchState(t0.Add(10*time.Second), false, true, true, 0, 0)
	if !deadApp.reloadStalledVideo(deadSlot) {
		t.Fatal("dead 0-byte stream was not reopened at 10 s")
	}

	// 2) Slow stream trickle-feeding ~64 KB/s (32 KiB every 500 ms): survives past 10 s and 25 s.
	var slowBytes int64 = 256 << 10
	slowAt := t0
	slowPlayer := &streamPlayer{
		progressFn: func() (int64, time.Time) { return slowBytes, slowAt },
	}
	slowPage := stub("推荐", 1)
	slowSlot := slowPage.list[0]
	slowSlot.vp = slowPlayer
	slowApp := withRoots(&app{pages: []*page{slowPage}, posted: make(chan func(), 4)})

	for i := 0; i <= 50; i++ { // 0..25 s
		now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
		if i > 0 {
			slowBytes += 32 << 10 // 64 KB/s
			slowAt = now
		}
		slowPlayer.watchState(now, false, true, true, 0, 0)
		if slowApp.reloadStalledVideo(slowSlot) {
			t.Fatalf("slow trickle stream killed at %v despite active byte progress", now.Sub(t0))
		}
		if slowPlayer.Err() != nil {
			t.Fatalf("slow trickle stream failed at %v with %v", now.Sub(t0), slowPlayer.Err())
		}
	}

	// 3) Once the slow stream stops receiving bytes for 10 s, reloadStalledVideo fires.
	stallStart := t0.Add(25*time.Second + 500*time.Millisecond)
	for at := time.Duration(0); at < 9500*time.Millisecond; at += 500 * time.Millisecond {
		slowPlayer.watchState(stallStart.Add(at), false, true, true, 0, 0)
		if slowApp.reloadStalledVideo(slowSlot) {
			t.Fatalf("stalled after trickle reopened too early at +%v", at)
		}
	}
	slowPlayer.watchState(t0.Add(35*time.Second), false, true, true, 0, 0)
	if !slowApp.reloadStalledVideo(slowSlot) {
		t.Fatal("stream that went silent for 10 s after trickling was not reopened")
	}

	// 4) Hard ceiling: even continuous bytes without any picture for 60 s triggers reload.
	var capBytes int64 = 256 << 10
	capAt := t0
	capPlayer := &streamPlayer{
		progressFn: func() (int64, time.Time) { return capBytes, capAt },
	}
	capPage := stub("推荐", 1)
	capSlot := capPage.list[0]
	capSlot.vp = capPlayer
	capApp := withRoots(&app{pages: []*page{capPage}, posted: make(chan func(), 4)})
	for i := 0; i <= 120; i++ { // 0..60 s
		now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
		if i > 0 {
			capBytes += 16 << 10
			capAt = now
		}
		capPlayer.watchState(now, false, true, true, 0, 0)
		if now.Sub(t0) < vodSlowMaxWait && capApp.reloadStalledVideo(capSlot) {
			t.Fatalf("reopened before vodSlowMaxWait at %v", now.Sub(t0))
		}
	}
	if !capApp.reloadStalledVideo(capSlot) {
		t.Fatal("stream with no picture for vodSlowMaxWait (60 s) was not reopened")
	}
}

// #437: an audio-only VOD stream (e.g. music played in MyTV) never produces a
// video frame, so ready stays false while position advances continuously. It
// must not trigger errNoPicture at 20 s or vodStallReload at 10 s, yet a
// stalled audio-only stream or stalled VOD/live stream must still fail.
func TestStreamWatchAudioOnlyPlaybackAndStall(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	t.Run("audio-only advancing past 20s stays healthy and fails if stalled", func(t *testing.T) {
		t.Parallel()
		p := &streamPlayer{}
		for i := 0; i <= 60; i++ { // 0..30 s
			now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
			pos := time.Duration(i) * 500 * time.Millisecond
			p.watchState(now, false, false, true, pos, 0)
			if p.Err() != nil {
				t.Fatalf("step %d (%v): unexpected error on advancing audio-only stream: %v", i, now.Sub(t0), p.Err())
			}
			if wait := pictureWait(p); wait >= vodStallReload {
				t.Fatalf("step %d (%v): pictureWait=%v reached vodStallReload on advancing audio-only stream", i, now.Sub(t0), wait)
			}
		}

		// Stalling mid-song (position stops advancing for 20 s) must still report errNoPicture.
		stallStart := t0.Add(30*time.Second + 500*time.Millisecond)
		for at := time.Duration(0); at < noPictureFor-500*time.Millisecond; at += 500 * time.Millisecond {
			p.watchState(stallStart.Add(at), false, false, true, 30*time.Second, 0)
			if p.Err() != nil {
				t.Fatalf("audio-only stall failed too early at +%v: %v", at, p.Err())
			}
		}
		p.watchState(t0.Add(50*time.Second), false, false, true, 30*time.Second, 0)
		if p.Err() != errNoPicture {
			t.Fatalf("audio-only stall at 20 s: got %v, want %v", p.Err(), errNoPicture)
		}

		// Resuming audio playback clears the transient errNoPicture.
		p.watchState(t0.Add(50*time.Second+500*time.Millisecond), false, false, true, 30*time.Second+500*time.Millisecond, 0)
		if p.Err() != nil {
			t.Fatalf("expected errNoPicture to clear when audio resumed, got %v", p.Err())
		}
	})

	t.Run("stalled VOD without advancing position still reloads at 10s and fails at 20s", func(t *testing.T) {
		t.Parallel()
		p := &streamPlayer{}
		pg := stub("推荐", 1)
		slot := pg.list[0]
		slot.vp = p
		a := withRoots(&app{pages: []*page{pg}, posted: make(chan func(), 4)})

		stallFor(p, t0, 9500*time.Millisecond)
		if a.reloadStalledVideo(slot) {
			t.Fatal("stalled VOD reopened before 10 s")
		}
		p.watchState(t0.Add(10*time.Second), false, false, true, 0, 0)
		if !a.reloadStalledVideo(slot) {
			t.Fatal("stalled VOD did not trigger vodStallReload at 10 s")
		}
		for at := 10*time.Second + 500*time.Millisecond; at <= noPictureFor; at += 500 * time.Millisecond {
			p.watchState(t0.Add(at), false, false, true, 0, 0)
		}
		if p.Err() != errNoPicture {
			t.Fatalf("stalled VOD at 20 s: got %v, want %v", p.Err(), errNoPicture)
		}
	})

	t.Run("live room with advancing audio clock still fails on frozen or missing picture", func(t *testing.T) {
		t.Parallel()
		vp, err := ui.NewVideoPlayer(still{})
		if err != nil {
			t.Fatal(err)
		}
		defer vp.Close()

		// Frozen ready live room picture with advancing audio clock fails at 5 s.
		frozen := &streamPlayer{room: true, engine: vp}
		for i := 0; i <= 10; i++ {
			now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
			pos := time.Duration(i+1) * 500 * time.Millisecond
			frozen.watchState(now, true, false, true, pos, 0)
			if now.Sub(t0) < livePictureTimeout && frozen.Err() != nil {
				t.Fatalf("frozen live room failed early at %v: %v", now.Sub(t0), frozen.Err())
			}
		}
		if frozen.Err() != errLivePictureStalled {
			t.Fatalf("frozen live room at 5 s: got %v, want %v", frozen.Err(), errLivePictureStalled)
		}

		// Unready live room with advancing audio clock (no video ever arrived) still fails at 20 s.
		unready := &streamPlayer{room: true, engine: vp}
		for i := 0; i <= 40; i++ {
			now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
			pos := time.Duration(i+1) * 500 * time.Millisecond
			unready.watchState(now, false, false, true, pos, 0)
		}
		if unready.Err() != errNoPicture {
			t.Fatalf("unready live room at 20 s: got %v, want %v", unready.Err(), errNoPicture)
		}
	})
}
