//go:build darwin && !ios

package media

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A split MP4 the service gave no loudness for measures as BS.1770 measures
// its tone, from its first seconds, read with the headers its player sends.
func TestMeasureMP4Loudness(t *testing.T) {
	dir := t.TempDir()
	makeTone(t, dir, "loud", 0.5, false)
	makeTone(t, dir, "quiet", 0.0631, false)
	files := http.FileServer(http.Dir(dir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://example.test/" {
			http.Error(w, "no referer", http.StatusForbidden)
			return
		}
		files.ServeHTTP(w, r)
	}))
	defer srv.Close()
	headers := map[string]string{"Referer": "https://example.test/"}
	for name, amp := range map[string]float64{"loud": 0.5, "quiet": 0.0631} {
		meta, err := measureMP4Loudness(t.Context(), http.DefaultClient, srv.URL+"/"+name+".mp4", headers)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%s: %.2f LUFS, peak %.3f, tone %.2f LUFS", name, meta.LUFS, meta.Peak, toneLUFS(amp))
		if !meta.Valid || math.Abs(meta.LUFS-toneLUFS(amp)) > 1 {
			t.Errorf("%s: measured %+v, want %.1f LUFS ± 1", name, meta, toneLUFS(amp))
		}
	}
	if _, err := measureMP4Loudness(t.Context(), http.DefaultClient, srv.URL+"/loud.mp4", nil); err == nil {
		t.Error("measured a stream that refused the request")
	}
}

// A split MP4 with 音量均衡 and no loudness from its service attaches no
// tap, which stalls the picture at each change of rate: its own loudness
// sets the player's volume. Levelling turned on after it opened does too.
func TestLoudnessSplitMP4LevelsWithoutTap(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	dir := t.TempDir()
	makeTone(t, dir, "loud", 0.5, false)
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	want := scalarGainDB(toneLUFS(0.5))
	for _, later := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled later %v", later), func(t *testing.T) {
			l, err := OpenNativeWithOptions(t.Context(), srv.URL+"/loud.mp4", StreamOptions{SplitMP4Audio: true, LoudnessNorm: !later}, true)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			l.SetVolume(testVolume)
			l.SetMuted(false)
			l.Play()
			if later {
				l.SetLoudnessNorm(true)
			}
			var g float64
			for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(33 * time.Millisecond) {
				if _, err := l.Frame(); err != nil {
					t.Fatal(err)
				}
				l.Sync()
				if tapOf(l) != nil {
					t.Fatal("a tap was attached to a split MP4")
				}
				if g = playerGainDB(l); math.Abs(g-want) < 0.5 {
					break
				}
			}
			t.Logf("player at %+.2f dB, want %+.2f dB", g, want)
			if math.Abs(g-want) >= 0.5 {
				t.Errorf("player at %+.2f dB, want %+.2f dB", g, want)
			}
		})
	}
}

// Holding → and letting go changes a split MP4's rate with 音量均衡 on and no
// loudness from its service: the picture goes on as it does unlevelled.
// With a tap, half the changes left 96–179 ms without a picture at 60 fps.
func TestLiveSplitMP4LevelledRateChangesKeepPictures(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	if raceEnabled() {
		t.Skip("the race detector slows the picture loop")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	tone := "0.5*sin(2*PI*997*t)"
	args := []string{"-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=60",
		"-f", "lavfi", "-i", "aevalsrc=" + tone + "|" + tone + ":s=48000",
		"-t", "30", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "60",
		"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", filepath.Join(dir, "clip.mp4")}
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	l, err := OpenVideoWithOptions(t.Context(), srv.URL+"/clip.mp4", StreamOptions{SplitMP4Audio: true, LoudnessNorm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetVolume(testVolume)
	l.SetMuted(false)
	l.Play()
	next := func() time.Time {
		if _, err := l.Next(); err != nil {
			t.Fatal(err)
		}
		l.Sync()
		return time.Now()
	}
	var last time.Time
	for range 120 {
		last = next()
	}
	var gaps []time.Duration
	for i := range 16 {
		rate := 1.0
		if i%2 == 0 {
			rate = 2
		}
		start := time.Now()
		l.SetSpeed(rate)
		var gap time.Duration
		for last.Sub(start) < 600*time.Millisecond {
			now := next()
			gap = max(gap, now.Sub(last))
			last = now
		}
		gaps = append(gaps, gap)
	}
	slices.Sort(gaps)
	t.Logf("tap %v; largest gap after each change of rate: %v", tapOf(l) != nil, gaps)
	if tapOf(l) != nil {
		t.Error("a tap was attached to a split MP4")
	}
	if worst := gaps[len(gaps)-1]; worst > 90*time.Millisecond {
		t.Errorf("a change of rate left %v without a picture, want at most 90 ms", worst)
	}
}
