//go:build windows

package media

import (
	"bytes"
	"context"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"
)

type endedWindowsPlayer struct{ windowsPlayer }

func (endedWindowsPlayer) Err() error  { return nil }
func (endedWindowsPlayer) Ended() bool { return true }

func TestWindowsLiveFrameEnded(t *testing.T) {
	for _, tc := range []struct {
		vod, loop bool
		want      error
	}{
		{false, false, io.ErrUnexpectedEOF},
		{true, false, io.EOF},
		{false, true, nil},
	} {
		l := &Live{vp: endedWindowsPlayer{}, vod: tc.vod, loop: tc.loop}
		if _, err := l.Frame(); err != tc.want {
			t.Errorf("vod=%v loop=%v: Frame error = %v, want %v", tc.vod, tc.loop, err, tc.want)
		}
	}
}

// A large fast-start index must not turn a preloaded Douyin clip into a
// muxed MF player, which stops delivering pictures on boost and release.
func TestWindowsBoostAfterPreload(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg required to generate a fast-start MP4")
	}
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x90:r=30",
		"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo", "-f", "ffmetadata", "-i", "pipe:0", "-map_metadata", "2",
		"-t", "3", "-c:v", "libx264", "-c:a", "aac", "-movflags", "+faststart", filepath.Join(dir, "clip.mp4"))
	cmd.Stdin = strings.NewReader(";FFMETADATA1\ncomment=" + strings.Repeat("x", vodHeadCacheSize) + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	cdn := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer cdn.Close()
	warm := PreloadStream(t.Context(), cdn.URL+"/clip.mp4", StreamOptions{SplitMP4Audio: true})
	defer warm.Close()
	<-warm.done
	if warm.err != nil {
		t.Fatal(warm.err)
	}
	if n, _ := localProxy.routeOf(warm.proxyURL).progress(); n != vodHeadCacheSize {
		t.Fatalf("background preload read %d bytes, want %d", n, vodHeadCacheSize)
	}
	l, err := warm.OpenContext(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.split == nil || l.split.mp4 == nil {
		t.Fatal("preloaded MP4 handed both tracks to Media Foundation")
	}
}

func TestWindowsMFOpenAndDecodeSilentMP4(t *testing.T) {
	t.Parallel()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.W <= 0 || f.H <= 0 || f.Duration < time.Second {
		t.Fatalf("unexpected metadata: %+v", f)
	}
	if _, err := f.Audio(); err == nil {
		t.Fatal("silent.mp4 should not report an audio track")
	}
	vd, err := f.Video()
	if err != nil {
		t.Fatal(err)
	}
	defer vd.Close()
	first, err := vd.Next()
	if err != nil || first.Image == nil {
		t.Fatalf("first frame: %v", err)
	}
	if err := vd.RewindTo(time.Second); err != nil {
		t.Fatal(err)
	}
	second, err := vd.Next()
	if err != nil || second.Image == nil {
		t.Fatalf("post-seek frame: %v", err)
	}
}

func TestWindowsSourceReaderPlaybackSeeksAndCleansUp(t *testing.T) {
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, path)
	}))
	defer srv.Close()
	dir := t.TempDir()
	t.Setenv("TMP", dir)
	l, err := OpenVideoWithOptions(t.Context(), srv.URL+"/clip.mp4", StreamOptions{SourceReader: true})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	w, h, err := l.WaitReady()
	if err != nil || w == 0 || h == 0 || l.Duration() < time.Second {
		t.Fatalf("first frame %dx%d, duration %v: %v", w, h, l.Duration(), err)
	}
	seek := 1250 * time.Millisecond
	l.Seek(seek)
	l.Sync()
	if pos := l.Position(); pos < seek || pos > seek+100*time.Millisecond || l.Seeking() || l.Player().Err() != nil {
		t.Fatalf("seek position %v, seeking %t, error %v", pos, l.Seeking(), l.Player().Err())
	}
	l.Close()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("temporary files after close: %v, error %v", entries, err)
	}
}

// Media Foundation can dispatch a close from inside a player call (#177).
// Its Source Reader file must outlive that call, including any final seek.
func TestWindowsSourceReaderCloseDuringPlayerCall(t *testing.T) {
	data, err := os.ReadFile("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "playing.mp4")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var l *Live
	runInMTA(func() { l, err = openSourceReaderFile(path, StreamOptions{}) })
	if err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	l.unlockPinned()
	l.Close()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("source removed during active player call: %v", err)
	}
	l.unpin()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("source still present after final player call: %v", err)
	}
}

func isolatePlayback(t *testing.T) {
	t.Helper()
	previous := playback
	playback = newPlaybackGroup()
	t.Cleanup(func() {
		if !ShutdownPlayback(5 * time.Second) {
			t.Error("media tasks still running")
		}
		playback = previous
	})
}

func sourceReaderWithAudio(t *testing.T) (*Live, string) {
	t.Helper()
	isolatePlayback(t)
	d, err := openFLVReader(bytes.NewReader(readFLVFixture(t, "avc_aac.flv")))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "playing.mp4")
	if err := os.WriteFile(path, muxFramesToFMP4(t, d), 0600); err != nil {
		t.Fatal(err)
	}
	var l *Live
	runInMTA(func() { l, err = openSourceReaderFile(path, StreamOptions{}) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if l.split == nil || l.split.mp4 == nil {
		t.Fatal("fixture has no audio decoder")
	}
	return l, path
}

func TestWindowsSourceReaderWaitsForSubtitles(t *testing.T) {
	l, path := sourceReaderWithAudio(t)
	emitted := false
	err := decodeSubtitlePCM(t.Context(), path, 0, func(time.Duration, []int16) bool {
		emitted = true
		l.Close()
		if ShutdownPlayback(20 * time.Millisecond) {
			t.Error("shutdown finished while subtitles were decoding")
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("source removed during subtitle decode: %v", err)
		}
		return false
	})
	if err != nil || !emitted {
		t.Fatalf("reading subtitle audio: %v, emitted=%v", err, emitted)
	}
	if !ShutdownPlayback(5 * time.Second) {
		t.Fatal("shutdown did not finish after subtitle decoding")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("source still present after subtitle shutdown: %v", err)
	}
}

func TestWindowsSourceReaderWaitsForBackgroundAudio(t *testing.T) {
	l, path := sourceReaderWithAudio(t)
	a := l.split.mp4.AudioDecoder
	a.mu.Lock()
	closed := make(chan struct{})
	go func() {
		l.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		a.mu.Unlock()
		t.Fatal("switching videos waited for the audio thread")
	}
	if ShutdownPlayback(20 * time.Millisecond) {
		t.Error("shutdown finished while the audio decoder was blocked")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("source removed before audio shutdown: %v", err)
	}
	a.mu.Unlock()
	if !ShutdownPlayback(5 * time.Second) {
		t.Fatal("shutdown did not finish after the audio decoder returned")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("source still present after audio shutdown: %v", err)
	}
}

type shutdownProbe struct {
	windowsPlayer
	apartment chan uint32
}

func (p shutdownProbe) Close() {
	// S_FALSE means this worker already entered the MTA before Close.
	hr, _, _ := procCoInitializeEx.Call(0, 0)
	if hr == 0 || hr == 1 {
		procCoUninitialize.Call()
	}
	p.apartment <- uint32(hr)
}

func TestWindowsReaderLeavesCOMBeforeShutdownNotification(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	probe := shutdownProbe{apartment: make(chan uint32, 2)}
	probe.Close()
	if hr := <-probe.apartment; hr != 0 {
		t.Skipf("thread already has a COM apartment (%#x)", hr)
	}
	v := &VideoDecoder{onClose: probe.Close}
	v.Close()
	v.Close()
	if len(probe.apartment) != 1 || <-probe.apartment != 0 {
		t.Fatal("reader must signal shutdown once, after leaving COM")
	}
}

func TestWindowsShutdownReleasesPlayerInCOM(t *testing.T) {
	isolatePlayback(t)
	probe := shutdownProbe{apartment: make(chan uint32, 2)}
	l, err := trackLive(&Live{vp: probe}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ShutdownPlayback(5 * time.Second) {
		t.Fatal("shutdown timed out")
	}
	l.Close()
	if n := len(probe.apartment); n != 1 {
		t.Fatalf("player closed %d times", n)
	}
	if hr := <-probe.apartment; hr != 1 {
		t.Fatalf("CoInitializeEx during release = %#x, want S_FALSE", hr)
	}
}

func TestWindowsShutdownClosesUnclaimedPlayerAndCancelsOpen(t *testing.T) {
	isolatePlayback(t)
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	l, err := OpenVideoWithOptions(t.Context(), path, StreamOptions{LoudnessNorm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetMuted(false)
	l.Play()
	entered := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := OpenVideo(ctx, srv.URL+"/hang.mp4", nil)
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !ShutdownPlayback(2*time.Second) || l.Player() != nil {
		t.Fatal("shutdown left a player or an open request alive")
	}
	if err := <-result; err == nil || ctx.Err() != nil {
		t.Fatalf("open was not canceled by shutdown: %v (caller: %v)", err, ctx.Err())
	}
	if _, err := OpenVideo(ctx, path, nil); err != context.Canceled {
		t.Fatalf("new open after shutdown: %v", err)
	}
}

func TestWindowsMFLiveStreamWithHeaders(t *testing.T) {
	t.Parallel()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://www.douyin.com/" {
			http.Error(w, "missing referer", http.StatusForbidden)
			return
		}
		http.ServeFile(w, r, path)
	}))
	defer srv.Close()

	if _, err := OpenVideo(t.Context(), srv.URL+"/clip.mp4", map[string]string{"Referer": "x\r\nInjected: 1"}); err == nil {
		t.Fatal("accepted header injection")
	}
	l, err := OpenVideo(t.Context(), srv.URL+"/clip.mp4", map[string]string{"Referer": "https://www.douyin.com/"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Player() == nil {
		t.Fatal("expected mygo/ui/video engine player on Windows")
	}
	l.SetSpeed(1.5)
	l.SetMuted(true)
	l.SetVolume(0.5)
	l.Play()
	l.Pause()
	l.Seek(500 * time.Millisecond)
	if !l.Seeking() {
		t.Fatal("expected seeking state right after Seek")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Frame(); err != io.EOF {
		t.Fatalf("expected EOF after close, got %v", err)
	}
}

// A cancel closes the stream from a goroutine of its own while the one that
// opened it may still set it up: what it calls after Close does nothing.
func TestWindowsLiveCallsAfterCloseDoNothing(t *testing.T) {
	t.Parallel()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	l, err := OpenVideo(t.Context(), "file://"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	l.SetLoop(true)
	l.SetSpeed(1.5)
	l.SetMuted(false)
	l.SetVolume(0.5)
	l.Seek(time.Second)
	l.Play()
	l.Pause()
	l.Sync()
	if l.Player() != nil || l.Position() != 0 || l.UntilEnd() != time.Hour {
		t.Fatal("a closed stream still answers")
	}
}

// Opening waits for the stream's first answer only as long as ctx lets it.
func TestWindowsOpenVideoStopsWithItsContext(t *testing.T) {
	t.Parallel()
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer stalled.Close()
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	if _, err := OpenVideo(ctx, stalled.URL+"/hang.mp4", nil); err == nil {
		t.Fatal("opened a stream that never answered")
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("OpenVideo returned %v after its cancel", took)
	}
}

// reenteringDecoder stands in for Media Foundation running the UI thread's
// window messages inside an engine call (#177): the player calls its
// Duration and Seek on the caller's goroutine, where frame draws a frame that
// calls the Live again before the engine call returns.
type reenteringDecoder struct {
	frame func()
	depth int
}

func (d *reenteringDecoder) Next() (ui.VideoFrame, error) {
	return ui.VideoFrame{Image: image.NewRGBA(image.Rect(0, 0, 4, 4)), Duration: time.Second / 30}, nil
}
func (d *reenteringDecoder) Rewind() error { return nil }
func (d *reenteringDecoder) Seek(at time.Duration) (time.Duration, error) {
	d.reenter()
	return at, nil
}
func (d *reenteringDecoder) Duration() time.Duration {
	d.reenter()
	return 10 * time.Second
}
func (d *reenteringDecoder) reenter() {
	if d.frame != nil && d.depth == 0 {
		d.depth++
		d.frame()
		d.depth--
	}
}

func reenteringLive(t *testing.T) (*Live, *reenteringDecoder) {
	t.Helper()
	dec := &reenteringDecoder{}
	vp, err := ui.NewVideoPlayer(dec)
	if err != nil {
		t.Fatal(err)
	}
	l := newLive(vp, nil, true, StreamOptions{LoudnessNorm: true})
	t.Cleanup(func() { l.Close() })
	return l, dec
}

// within fails t when fn does not return in time: the window hangs.
func within(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: a frame drawn inside an engine call waits on the Live forever", what)
	}
}

// A frame the engine draws inside a call, as the picture-in-picture view
// does, gets its answers (#177).
func TestWindowsLiveAnswersAFrameDrawnInsideAnEngineCall(t *testing.T) {
	l, dec := reenteringLive(t)
	frames := 0
	dec.frame = func() {
		l.Sync()
		l.Position()
		l.Duration()
		l.Seeking()
		l.SetVolume(0.5)
		frames++
	}
	within(t, "Seek, Sync, Duration, UntilEnd", func() {
		l.Seek(time.Second)
		l.Sync()
		l.Duration()
		l.UntilEnd()
	})
	if frames == 0 {
		t.Fatal("no engine call drew a frame")
	}
}

// A frame drawn inside an engine call may close the Live, as leaving the
// video does: the player stays open until the call on it returns.
func TestWindowsLiveClosedInsideAnEngineCallClosesAfterIt(t *testing.T) {
	l, dec := reenteringLive(t)
	vp := l.Player()
	vp.Play() // a player plays until it ends, which Close makes it
	openInside := false
	dec.frame = func() {
		l.Close()
		openInside = vp.Playing()
	}
	within(t, "Seek", func() { l.Seek(time.Second) })
	if !openInside {
		t.Fatal("Close shut the player while a call on it was under way")
	}
	if vp.Playing() {
		t.Fatal("the player is still open after the call on it returned")
	}
	if l.Player() != nil {
		t.Fatal("a closed stream still answers")
	}
}

type silentPCMDecoder struct {
	frames int64
	pos    int64
}

func (d *silentPCMDecoder) SampleRate() int { return sampleRate }
func (d *silentPCMDecoder) Channels() int   { return 2 }
func (d *silentPCMDecoder) Len() int64      { return d.frames }
func (d *silentPCMDecoder) SetPosition(frame int64) error {
	d.pos = max(0, min(frame, d.frames))
	return nil
}
func (d *silentPCMDecoder) Read(buf []float32) (int, error) {
	if d.pos >= d.frames {
		return 0, io.EOF
	}
	rem := int(d.frames-d.pos) * 2
	n := min(len(buf), rem)
	n -= n % 2
	clear(buf[:n])
	d.pos += int64(n / 2)
	if d.pos >= d.frames {
		return n, io.EOF
	}
	return n, nil
}

type fakeSplitSource struct{ dur time.Duration }

func (fakeSplitSource) current() splitState                       { return splitOn }
func (fakeSplitSource) locate(time.Duration) (int, time.Duration) { return 0, 0 }
func (f fakeSplitSource) length() time.Duration                   { return f.dur }
func (fakeSplitSource) leadOf(int) time.Duration                  { return 0 }
func (fakeSplitSource) setPlayhead(time.Duration)                 {}
func (fakeSplitSource) restore()                                  {}

type trackingSplitSource struct {
	fakeSplitSource
	playhead time.Duration
}

func (f *trackingSplitSource) setPlayhead(t time.Duration) { f.playhead = t }

// Split-audio streams switch to audio-master mode while the video-only MF
// engine is dormant/unseen (#372): audio keeps playing & loops seamlessly,
// Position follows audio, restoring returns audio's exact position without
// pausing audio during seek settle, and non-looping end reports EOF.
func TestSplitAudioParkedLoopAndRestoreSync(t *testing.T) {
	l, _ := reenteringLive(t)
	l.paused = false
	l.loop = true

	dec := &silentPCMDecoder{frames: int64(sampleRate) * 4 / 10} // 400ms clip
	ap := audio.NewPlayer(dec)
	ap.SetVolume(0)
	l.split = &splitAudio{
		split: fakeSplitSource{dur: 400 * time.Millisecond},
		p:     ap,
	}
	l.split.attachEnd(l)

	// Enter parked mode while unseen: audio starts and loops across 400ms EOF.
	l.mu.Lock()
	l.split.enterParkedLocked(l, time.Now())
	l.mu.Unlock()

	time.Sleep(650 * time.Millisecond)
	if !ap.Playing() {
		t.Fatal("looping split audio stopped while parked across EOF")
	}
	pos := l.Position()
	if pos < 0 || pos > 450*time.Millisecond {
		t.Fatalf("parked Position() = %v, want within [0, 450ms]", pos)
	}

	// Simulate restore: exitParkedLocked returns audio position & sets wakeUntil
	// so syncLocked does not stall-pause audio while vp.Seek lands.
	l.mu.Lock()
	target := l.split.exitParkedLocked(l, time.Now(), 400*time.Millisecond)
	l.split.syncLocked(l, 0) // stale vp position before seek lands
	l.mu.Unlock()
	if target < 0 || target > 450*time.Millisecond {
		t.Fatalf("exitParkedLocked target = %v", target)
	}
	if !ap.Playing() {
		t.Fatal("split audio paused during restore wakeUntil settle window")
	}

	// Non-looping audio end while parked reports UntilEnd == 0 and Frame == io.EOF.
	l.SetLoop(false)
	l.mu.Lock()
	l.split.enterParkedLocked(l, time.Now())
	l.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		l.mu.Lock()
		ended := l.split.parkedEnded
		l.mu.Unlock()
		if ended {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	l.mu.Lock()
	ended := l.split.parkedEnded
	l.mu.Unlock()
	if !ended {
		t.Fatal("non-looping split audio did not mark parkedEnded at EOF")
	}
	if rem := l.UntilEnd(); rem != 0 {
		t.Fatalf("UntilEnd() = %v after parkedEnded, want 0", rem)
	}
	if _, err := l.Frame(); err != io.EOF {
		t.Fatalf("Frame() err = %v after parkedEnded, want io.EOF", err)
	}
}

// #440: entering parked mode while a looping split-audio stream is briefly
// paused mid-video must resume from the current position rather than seeking
// back to 0 (which would look like a loop and skip the video prematurely).
// When the audio already reached the end before parking, it loops back to 0.
func TestSplitAudioParkedMidVideoDoesNotJumpToZero(t *testing.T) {
	l, _ := reenteringLive(t)
	l.paused = false
	l.loop = true

	dec := &silentPCMDecoder{frames: int64(sampleRate) * 2} // 2s clip
	ap := audio.NewPlayer(dec)
	ap.SetVolume(0)
	l.split = &splitAudio{
		split: fakeSplitSource{dur: 2 * time.Second},
		p:     ap,
	}
	l.split.attachEnd(l)

	// Paused mid-video at 1s: enterParkedLocked resumes from ~1s, not 0.
	ap.Seek(time.Second)
	l.mu.Lock()
	l.split.enterParkedLocked(l, time.Now())
	l.mu.Unlock()
	if !ap.Playing() {
		t.Fatal("enterParkedLocked did not start mid-video looping split audio")
	}
	if pos := l.Position(); pos < 900*time.Millisecond {
		t.Fatalf("mid-video enterParkedLocked jumped backward to %v, want >= 900ms", pos)
	}

	// Paused at the end (>= dur - splitResync): enterParkedLocked loops to 0.
	ap.Pause()
	ap.Seek(1900 * time.Millisecond)
	l.mu.Lock()
	l.split.enterParkedLocked(l, time.Now())
	l.mu.Unlock()
	if !ap.Playing() {
		t.Fatal("enterParkedLocked did not restart at-end looping split audio")
	}
	if pos := l.Position(); pos > 500*time.Millisecond {
		t.Fatalf("at-end enterParkedLocked did not seek to 0: pos = %v", pos)
	}
}

// #439: a newly opened non-looping split-audio stream started while unseen
// transitions into parked audio-master mode via onVideoUnseen, plays audio to
// completion, and reports Ended() == true and Frame() == io.EOF with no UI
// frame ever rendered.
func TestSplitAudioNewlyOpenedUnseenPlaysAndEnds(t *testing.T) {
	l, _ := reenteringLive(t)
	l.loop = false

	dec := &silentPCMDecoder{frames: int64(sampleRate) * 3 / 10} // 300ms clip
	ap := audio.NewPlayer(dec)
	ap.SetVolume(0)
	l.split = &splitAudio{
		split: fakeSplitSource{dur: 300 * time.Millisecond},
		p:     ap,
	}
	l.split.attachEnd(l)

	l.SetMuted(false)
	l.Play()
	l.onVideoUnseen(l.Player())

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if l.Ended() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !l.Ended() {
		t.Fatal("newly opened unseen split-audio stream did not report Ended() after audio EOF")
	}
	if _, err := l.Frame(); err != io.EOF {
		t.Fatalf("Frame() err = %v after unseen audio EOF, want io.EOF", err)
	}
}

// #475: splitDecoder.canSeekBuffered identifies in-memory seek targets without
// blocking behind an active Read, and Live.Seek updates the split playhead and
// pauses non-parked DASH/HLS split audio immediately.
func TestSplitDecoderCanSeekBufferedAndLiveSeekUpdatesPlayhead(t *testing.T) {
	d := &splitDecoder{
		dec:     &AudioDecoder{},
		histAt:  2 * sampleRate,
		decNext: 10 * sampleRate,
	}
	if !d.canSeekBuffered(15 * time.Second) {
		t.Fatal("expected +5s ahead of decNext to be buffered-seekable")
	}
	if !d.canSeekBuffered(2 * time.Second) {
		t.Fatal("expected histAt boundary to be buffered-seekable")
	}
	if d.canSeekBuffered(1 * time.Second) {
		t.Fatal("expected target before histAt not to be buffered-seekable")
	}
	if d.canSeekBuffered(30 * time.Second) {
		t.Fatal("expected target beyond splitSkipMax not to be buffered-seekable")
	}
	// Mutex held (simulated active Read): TryLock fails cleanly instead of blocking.
	d.mu.Lock()
	if d.canSeekBuffered(15 * time.Second) {
		d.mu.Unlock()
		t.Fatal("canSeekBuffered returned true while mutex was held")
	}
	d.mu.Unlock()

	l, _ := reenteringLive(t)
	src := &trackingSplitSource{fakeSplitSource: fakeSplitSource{dur: 60 * time.Second}}
	ap := audio.NewPlayer(&silentPCMDecoder{frames: int64(sampleRate) * 60})
	ap.SetVolume(0)
	ap.Play()
	l.split = &splitAudio{
		split: src,
		p:     ap,
	}
	l.Seek(5 * time.Second)
	if src.playhead != 5*time.Second {
		t.Fatalf("Live.Seek playhead = %v, want 5s", src.playhead)
	}
	if ap.Playing() {
		t.Fatal("Live.Seek did not pause non-parked split audio")
	}
}
