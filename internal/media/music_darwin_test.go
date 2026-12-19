//go:build darwin && !ios

package media

import (
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
)

// writeToneWAV writes secs of a 440 Hz stereo tone, 16-bit 44.1 kHz.
func writeToneWAV(t *testing.T, path string, secs float64) {
	t.Helper()
	const rate = 44100
	n := int(secs * rate)
	data := make([]byte, 44+n*4)
	copy(data, "RIFF")
	binary.LittleEndian.PutUint32(data[4:], uint32(36+n*4))
	copy(data[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(data[16:], 16)
	binary.LittleEndian.PutUint16(data[20:], 1)
	binary.LittleEndian.PutUint16(data[22:], 2)
	binary.LittleEndian.PutUint32(data[24:], rate)
	binary.LittleEndian.PutUint32(data[28:], rate*4)
	binary.LittleEndian.PutUint16(data[32:], 4)
	binary.LittleEndian.PutUint16(data[34:], 16)
	copy(data[36:], "data")
	binary.LittleEndian.PutUint32(data[40:], uint32(n*4))
	for i := range n {
		v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/rate))
		binary.LittleEndian.PutUint16(data[44+i*4:], uint16(v))
		binary.LittleEndian.PutUint16(data[46+i*4:], uint16(v))
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// musicServer serves dir as Douyin's CDN serves music: by Range, and only
// with the page's Referer; an extensionless name goes as audio/mp4.
func musicServer(t *testing.T, dir string) *httptest.Server {
	files := http.FileServer(http.Dir(dir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://www.douyin.com/" {
			http.Error(w, "no referer", http.StatusForbidden)
			return
		}
		if filepath.Ext(r.URL.Path) == "" {
			w.Header().Set("Content-Type", "audio/mp4")
		}
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var musicOpts = StreamOptions{Headers: map[string]string{"Referer": "https://www.douyin.com/"}}

// watchLoop plays m for d and reports the furthest position seen and
// whether it went back to the loop's start at least once.
func watchLoop(m *Music, d time.Duration) (furthest time.Duration, wrapped bool) {
	var last time.Duration
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		at := m.Position()
		if at+150*time.Millisecond < last {
			wrapped = true
		}
		last, furthest = at, max(furthest, at)
	}
	return furthest, wrapped
}

// Music with no picture opens without waiting for a picture size, plays,
// loops over its part, and closes.
func TestMusicOpenLoopClose(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	t.Parallel()
	dir := t.TempDir()
	writeToneWAV(t, filepath.Join(dir, "tone.wav"), 2)
	srv := musicServer(t, dir)

	start := time.Now()
	m, err := OpenMusic(t.Context(), srv.URL+"/tone.wav", musicOpts, 300*time.Millisecond, 900*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("opened in %v: it waited for a picture", took)
	}
	if m.Playing() {
		t.Fatal("playing before Play")
	}
	m.SetMuted(true)
	m.Play()
	if !m.Playing() {
		t.Fatal("not playing after Play")
	}
	furthest, wrapped := watchLoop(m, 2500*time.Millisecond)
	if !wrapped || furthest > 1100*time.Millisecond {
		t.Fatalf("loop over 0.3–0.9 s: furthest %v, went back %v", furthest, wrapped)
	}
	m.Pause()
	at := m.Position()
	time.Sleep(300 * time.Millisecond)
	if m.Playing() || m.Position()-at > 50*time.Millisecond {
		t.Fatalf("paused, it went from %v to %v", at, m.Position())
	}
	if err := m.Err(); err != nil {
		t.Fatal(err)
	}
	m.Close()
	m.Close() // twice is once
	if m.Playing() {
		t.Fatal("playing after Close")
	}
}

// An extensionless AAC (audio/mp4), as half of Douyin's music is, plays to
// its end and loops from the start.
func TestMusicExtensionlessM4ALoops(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	t.Parallel()
	if _, err := exec.LookPath("afconvert"); err != nil {
		t.Skip("afconvert not found")
	}
	dir := t.TempDir()
	wav := filepath.Join(dir, "tone.wav")
	writeToneWAV(t, wav, 1)
	if out, err := exec.Command("afconvert", "-f", "m4af", "-d", "aac", wav, filepath.Join(dir, "music")).CombinedOutput(); err != nil {
		t.Fatalf("afconvert: %v\n%s", err, out)
	}
	srv := musicServer(t, dir)
	m, err := OpenMusic(t.Context(), srv.URL+"/music", musicOpts, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if d := m.Duration(); d < 900*time.Millisecond || d > 1200*time.Millisecond {
		t.Fatalf("duration %v, want about 1 s", d)
	}
	m.SetMuted(true)
	m.Play()
	if _, wrapped := watchLoop(m, 2500*time.Millisecond); !wrapped {
		t.Fatal("it did not loop at its end")
	}
}

// Without the Referer the CDN refuses it: OpenMusic says so rather than
// waiting the whole of its bound.
func TestMusicRefusedFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeToneWAV(t, filepath.Join(dir, "tone.wav"), 1)
	srv := musicServer(t, dir)
	start := time.Now()
	if m, err := OpenMusic(t.Context(), srv.URL+"/tone.wav", StreamOptions{}, 0, 0); err == nil {
		m.Close()
		t.Fatal("opened music the server refused")
	}
	if took := time.Since(start); took >= musicReadyWait {
		t.Fatalf("failed after %v", took)
	}
}

func TestOpenAudioEndsWithoutLoopAndResumesAfterSeek(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeToneWAV(t, filepath.Join(dir, "clip.wav"), 0.6)
	srv := musicServer(t, dir)

	m, err := OpenAudio(t.Context(), srv.URL+"/clip.wav", musicOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if m.Ended() || m.Playing() {
		t.Fatalf("initial state: ended=%v playing=%v", m.Ended(), m.Playing())
	}
	m.SetMuted(true)
	m.SetSpeed(2.5)
	m.Play()

	waitEnded := func() bool {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if m.Ended() {
				return true
			}
			time.Sleep(25 * time.Millisecond)
		}
		return false
	}
	if !waitEnded() {
		t.Fatalf("OpenAudio did not reach Ended(); pos=%v dur=%v err=%v", m.Position(), m.Duration(), m.Err())
	}
	if m.Playing() {
		t.Fatal("expected paused once non-looping audio reached EOF")
	}

	m.Seek(100 * time.Millisecond)
	if m.Ended() {
		t.Fatal("Seek did not clear Ended()")
	}
	m.Play()
	if !waitEnded() {
		t.Fatalf("OpenAudio did not reach Ended() after Seek+Play; pos=%v dur=%v err=%v", m.Position(), m.Duration(), m.Err())
	}
}

// OpenAudio hands back music that sounds once played, as it does on Linux and
// Windows: callers such as Fanqie's chapter reader only set the volume.
func TestOpenAudioComesBackUnmuted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeToneWAV(t, filepath.Join(dir, "clip.wav"), 0.6)
	srv := musicServer(t, dir)

	m, err := OpenAudio(t.Context(), srv.URL+"/clip.wav", musicOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if objc.Send[bool](m.l.player, sel("isMuted")) {
		t.Fatal("OpenAudio returned a muted player; Play would advance silently")
	}
}

func TestOpenLiveAudioSkipsVODPreflightAndInfersExtension(t *testing.T) {
	t.Parallel()
	var sawRange bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			sawRange = true
		}
		switch r.URL.Path {
		case "/live/mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte{0xff, 0xfb, 0x90, 0x00, 0x00, 0x00, 0x00, 0x00})
		case "/live/aac":
			w.Header().Set("Content-Type", "audio/aacp")
			_, _ = w.Write([]byte{0xff, 0xf1, 0x50, 0x80, 0x02, 0x1f, 0xfc})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	uMP3, relMP3, err := localProxy.registerOptions(t.Context(), srv.URL+"/live/mp3", StreamOptions{Client: srv.Client()}, false)
	if err != nil {
		t.Fatalf("registerOptions live mp3: %v", err)
	}
	relMP3()
	if got := urlExt(uMP3, ""); got != ".mp3" {
		t.Fatalf("live extensionless audio/mpeg proxy URL = %q (ext %q), want .mp3", uMP3, got)
	}

	uAAC, relAAC, err := localProxy.registerOptions(t.Context(), srv.URL+"/live/aac", StreamOptions{Client: srv.Client()}, false)
	if err != nil {
		t.Fatalf("registerOptions live aac: %v", err)
	}
	relAAC()
	if got := urlExt(uAAC, ""); got != ".aac" {
		t.Fatalf("live extensionless audio/aacp proxy URL = %q (ext %q), want .aac", uAAC, got)
	}
	if sawRange {
		t.Fatal("live audio preflight unexpectedly sent Range header")
	}

	dir := t.TempDir()
	writeToneWAV(t, filepath.Join(dir, "live.wav"), 1.5)
	wavSrv := musicServer(t, dir)
	opts := StreamOptions{Headers: musicOpts.Headers, Client: wavSrv.Client()}
	m, err := OpenLiveAudio(t.Context(), wavSrv.URL+"/live.wav", opts)
	if err != nil {
		t.Fatalf("OpenLiveAudio: %v", err)
	}
	defer m.Close()
	if m.Playing() {
		t.Fatal("OpenLiveAudio should return paused until Play()")
	}
	m.SetMuted(true)
	m.Play()
	if !m.Playing() {
		t.Fatal("OpenLiveAudio not playing after Play()")
	}
}
