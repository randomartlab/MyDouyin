//go:build darwin && !ios

package media

import (
	"hash/fnv"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
)

// A live stream gives pictures as they come, about as often as its frame
// rate says, with something on them; closed, it gives no more. Skipped
// unless DY_TEST_HLS names a stream on air.
func TestLive(t *testing.T) {
	t.Parallel()
	url := os.Getenv("DY_TEST_HLS")
	if url == "" {
		t.Skip("DY_TEST_HLS not set")
	}
	l, err := OpenLiveWithOptions(t.Context(), url, StreamOptions{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now() // it plays, silent, from the start
	var first time.Time
	bright := 0
	const n = 60
	for i := range n {
		f, err := l.Next()
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = time.Now()
			t.Logf("first picture after %v: %v", first.Sub(start).Round(time.Millisecond), f.Image.Bounds())
		}
		if i == n/2 {
			for _, p := range f.Image.(*image.RGBA).Pix {
				bright += int(p)
			}
		}
	}
	per := time.Since(first) / (n - 1)
	t.Logf("%d pictures, one every %v", n, per.Round(time.Millisecond))
	if per < 10*time.Millisecond || per > 120*time.Millisecond || bright < 1000000 {
		t.Fatalf("one every %v, brightness %d", per, bright)
	}
	// Paused for longer than the 20 s it waits for a picture, it does not give up.
	l.Pause()
	got := make(chan error, 1)
	go func() { _, err := l.Next(); got <- err }()
	select {
	case err := <-got:
		t.Fatalf("paused, Next returned %v", err)
	case <-time.After(22 * time.Second):
	}
	l.Play()
	if err := <-got; err != nil {
		t.Fatalf("played again: %v", err)
	}
	l.Close()
	if _, err := l.Next(); err != io.EOF {
		t.Fatalf("after Close: %v", err)
	}
}

// A short video keeps the quick start a feed wants; a long or 4K one gets
// the longer buffer and lets AVPlayer wait to fill it rather than stall.
func TestLiveBuffersLongAndLargeVideos(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	t.Parallel()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	for name, src := range map[string][]string{
		"long": {"testsrc=size=64x64:rate=1", "-t", "360"},
		"4k":   {"testsrc=size=3840x2160:rate=1", "-t", "2"},
	} {
		args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", src[0], src[1], src[2],
			"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-movflags", "+faststart", filepath.Join(dir, name+".mp4")}
		if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %s: %v\n%s", name, err, out)
		}
	}
	short, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path   string
		waits  bool
		buffer float64
	}{
		{short, false, quickForwardBuffer},
		{filepath.Join(dir, "long.mp4"), true, longForwardBuffer},
		{filepath.Join(dir, "4k.mp4"), true, longForwardBuffer},
	} {
		l, err := OpenNative(t.Context(), "file://"+c.path, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := l.WaitReady(); err != nil {
			t.Fatal(err)
		}
		l.Play()
		if _, err := l.Frame(); err != nil {
			t.Fatal(err)
		}
		var waits bool
		var buffer float64
		func() {
			defer autorelease()()
			l.mu.Lock()
			defer l.mu.Unlock()
			waits = objc.Send[bool](l.player, sel("automaticallyWaitsToMinimizeStalling"))
			buffer = objc.Send[float64](l.item, sel("preferredForwardBufferDuration"))
		}()
		l.Close()
		if waits != c.waits || buffer != c.buffer {
			t.Errorf("%s: waits to minimize stalling %v, forward buffer %g s; want %v, %g s", filepath.Base(c.path), waits, buffer, c.waits, c.buffer)
		}
	}
}

// DY_TEST_BOOST_DIR holds a local 60 fps clip.mp4 (at least 60 seconds)
// and its two tracks copied to video.mp4 and audio.mp4. Measure new pictures
// across each rate change, including the gap from the last picture before it.
func TestLiveBoostFrameIntervals(t *testing.T) {
	dir := os.Getenv("DY_TEST_BOOST_DIR")
	if dir == "" {
		t.Skip("DY_TEST_BOOST_DIR not set")
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	for _, source := range []string{"muxed", "separate"} {
		for _, boost := range []int{2, 3} {
			t.Run(source+"/"+strconv.Itoa(boost)+"x", func(t *testing.T) {
				var l *Live
				var err error
				if source == "separate" {
					l, err = openDASH(srv.URL+"/index.m3u8", &dashPlan{audio: &dashTrackState{}}, true)
				} else {
					l, err = OpenVideo(t.Context(), srv.URL+"/clip.mp4", nil)
				}
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
				l.SetMuted(false)
				l.Play()
				next := func() time.Time {
					if _, err := l.Next(); err != nil {
						t.Fatal(err)
					}
					return time.Now()
				}
				var last time.Time
				for range 35 {
					last = next()
				}
				for i := range 40 {
					rate := 1
					if i%2 == 0 {
						rate = boost
					}
					pos, start := l.Position(), time.Now()
					l.SetSpeed(float64(rate))
					call := time.Since(start)
					var gap time.Duration
					for last.Sub(start) < 480*time.Millisecond+time.Duration(i%5)*7*time.Millisecond {
						now := next()
						gap = max(gap, now.Sub(last))
						last = now
					}
					speed := float64(l.Position()-pos) / float64(last.Sub(start))
					t.Logf("rate=%d gap=%v SetSpeed=%v measured=%.2fx", rate, gap, call, speed)
					if speed <= 0 {
						t.Fatal("playback did not advance")
					}
				}
			})
		}
	}
}

// An episode that autoplays at 2.5× or 3× gets its rate before AVPlayer
// can show it: AVPlayer must not be handed more than 2× until the item is
// ready and a layer or pixel output takes its pictures, or the layer keeps
// the first picture as the sound plays on. Once both hold it plays at the
// rate asked (#195).
func TestLiveTakesFastRatesOnceReady(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	t.Parallel()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	onMain := func(t *testing.T, fn func()) {
		t.Helper()
		done := make(chan struct{})
		block := objc.NewBlock(func(_ objc.Block) { fn(); close(done) })
		defer block.Release()
		func() {
			defer autorelease()()
			objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("main queue did not run the operation")
		}
	}
	newLayer := func(t *testing.T, l *Live) {
		t.Helper()
		var layer *Layer
		var err error
		onMain(t, func() { layer, err = l.NewLayer() })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { onMain(t, layer.Close) })
	}
	state := func(l *Live) (status int, rate float32) {
		defer autorelease()()
		l.mu.Lock()
		defer l.mu.Unlock()
		return objc.Send[int](l.item, sel("status")), objc.Send[float32](l.player, sel("rate"))
	}
	wantRate := func(t *testing.T, l *Live, want float32, when string) {
		t.Helper()
		if _, rate := state(l); rate != want {
			t.Fatalf("%s: plays at %g×, want %g×", when, rate, want)
		}
	}
	open := func(t *testing.T, url string) *Live {
		t.Helper()
		l, err := OpenNative(t.Context(), url, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	openReady := func(t *testing.T) *Live {
		t.Helper()
		l := open(t, "file://"+path)
		if _, _, err := l.WaitReady(); err != nil {
			t.Fatal(err)
		}
		return l
	}
	start := func(l *Live, speed float64) {
		l.Pause()
		l.SetSpeed(speed)
		l.Play()
	}

	// The app waits for the item, plays it, and attaches the layer a frame later.
	t.Run("ready item waits for its layer", func(t *testing.T) {
		l := openReady(t)
		start(l, 3)
		wantRate(t, l, 2, "ready without a layer")
		if _, err := l.Frame(); err != nil {
			t.Fatal(err)
		}
		wantRate(t, l, 2, "ready without a layer, polled")
		newLayer(t, l)
		wantRate(t, l, 3, "ready with a layer")
	})

	t.Run("ready item waits for its pixel output", func(t *testing.T) {
		l := openReady(t)
		start(l, 3)
		wantRate(t, l, 2, "ready without pixel output")
		if err := l.UsePixels(); err != nil {
			t.Fatal(err)
		}
		wantRate(t, l, 3, "ready with pixel output")
	})

	// YouTube attaches the layer before the item is ready.
	t.Run("layered item waits until ready", func(t *testing.T) {
		release := make(chan struct{})
		unlock := sync.OnceFunc(func() { close(release) })
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
				http.ServeFile(w, r, path)
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(srv.Close)
		defer unlock()
		l := open(t, srv.URL+"/fast.mp4")
		start(l, 3)
		if status, _ := state(l); status == 1 {
			t.Fatal("the item was ready before its server answered")
		}
		wantRate(t, l, 2, "not ready")
		newLayer(t, l)
		wantRate(t, l, 2, "not ready with a layer")
		unlock()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			status, _ := state(l)
			if _, err := l.Frame(); err != nil {
				t.Fatal(err)
			}
			if status == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the item never became ready")
			}
		}
		wantRate(t, l, 3, "ready with a layer")
	})

	t.Run("2x plays at once", func(t *testing.T) {
		l := openReady(t)
		start(l, 2)
		wantRate(t, l, 2, "ready without a layer")
	})
}

// biliDASH serves a Bilibili-like DASH pair of secs seconds, hev1 HEVC with
// its sound apart, each with one sidx at its head; served counts the bytes
// sent of the video track, whose size is videoSize.
func biliDASH(t *testing.T, secs int) (src *DASHSource, client *http.Client, served *atomic.Int64, videoSize int64) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	ffmpeg := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v\n%s", err, out)
		}
	}
	mp4 := filepath.Join(dir, "src.mp4")
	ffmpeg("-f", "lavfi", "-i", "testsrc2=size=320x180:rate=30", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-t", strconv.Itoa(secs), "-c:v", "libx265", "-x265-params", "log-level=error", "-tag:v", "hev1", "-g", "30", "-pix_fmt", "yuv420p", "-c:a", "aac", mp4)
	for _, m := range []string{"v", "a"} {
		ffmpeg("-i", mp4, "-map", "0:"+m, "-c", "copy", "-f", "mp4",
			"-movflags", "+frag_keyframe+empty_moov+default_base_moof+global_sidx+faststart", "-frag_duration", "1000000", filepath.Join(dir, m+".mp4"))
	}
	st, err := os.Stat(filepath.Join(dir, "v.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	served = new(atomic.Int64)
	files := http.FileServer(http.Dir(dir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v.mp4" {
			w = countingWriter{w, served}
		}
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return &DASHSource{
		Video: DASHTrack{URLs: []string{srv.URL + "/v.mp4"}, Width: 320, Height: 180},
		Audio: &DASHTrack{URLs: []string{srv.URL + "/a.mp4"}},
	}, srv.Client(), served, st.Size()
}

type countingWriter struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (w countingWriter) Write(b []byte) (int, error) {
	w.n.Add(int64(len(b)))
	return w.ResponseWriter.Write(b)
}

// MyBili's DASH starts as HLS, reading its tracks from their heads, not to
// their ends as a composition must before it plays: 9 s for a 31-minute
// video (#303).
func TestLiveDASHStartsWithoutReadingTracksWhole(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	t.Parallel()
	src, client, served, size := biliDASH(t, 120)
	l, err := OpenVideoWithOptions(t.Context(), src.Video.URLs[0], StreamOptions{Client: client, DASH: src})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if _, err := l.Next(); err != nil {
		t.Fatal(err)
	}
	if n := served.Load(); n > size/4 {
		t.Fatalf("read %d of the video track's %d bytes to start", n, size)
	}
}

// With FastRates, MyBili's DASH plays at 3× every picture, not the one or
// so a second it shows as HLS, which AVPlayer plays no faster than 2× (#284).
func TestLiveDASHPlaysEveryPictureAt3x(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	t.Parallel()
	src, client, _, _ := biliDASH(t, 12)
	l, err := OpenVideoWithOptions(t.Context(), src.Video.URLs[0], StreamOptions{Client: client, DASH: src, FastRates: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if _, err := l.Next(); err != nil {
		t.Fatal(err)
	}
	l.Pause()
	l.SetSpeed(3)
	l.Play()
	time.Sleep(500 * time.Millisecond)
	from, start := l.Position(), time.Now()
	seen := make(map[uint64]bool)
	for time.Since(start) < 2*time.Second {
		f, err := l.Next()
		if err != nil {
			t.Fatal(err)
		}
		h := fnv.New64a()
		h.Write(f.Image.(*image.RGBA).Pix)
		seen[h.Sum64()] = true
	}
	secs := time.Since(start).Seconds()
	pictures, clock := float64(len(seen))/secs, (l.Position()-from).Seconds()/secs
	t.Logf("at 3×: %.1f pictures a second, the clock at %.2f×", pictures, clock)
	if pictures < 60 || clock < 2.7 {
		t.Fatalf("at 3×: %.1f pictures a second, the clock at %.2f×; want about 90 and 3×", pictures, clock)
	}
}

// #437: OpenNative + WaitReady on an audio-only VOD stream (such as a song in
// MyTV) must return (0, 0, nil) once ready rather than waiting 20 s and failing
// with errLiveNoPicture, while a video stream still returns its picture size.
func TestWaitReadyAudioOnlyVOD(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	wav := filepath.Join(dir, "song.wav")
	writeToneWAV(t, wav, 1)

	start := time.Now()
	audio, err := OpenNative(t.Context(), "file://"+wav, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer audio.Close()
	w, h, err := audio.WaitReady()
	if err != nil {
		t.Fatalf("audio-only WaitReady failed after %v: %v", time.Since(start), err)
	}
	if w != 0 || h != 0 {
		t.Fatalf("audio-only WaitReady size = %dx%d, want 0x0", w, h)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("audio-only WaitReady took %v, expected immediate readiness", took)
	}

	videoPath, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	vid, err := OpenNative(t.Context(), "file://"+videoPath, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer vid.Close()
	vw, vh, err := vid.WaitReady()
	if err != nil {
		t.Fatalf("video WaitReady failed: %v", err)
	}
	if vw != 160 || vh != 90 {
		t.Fatalf("video WaitReady size = %dx%d, want 160x90", vw, vh)
	}
}
