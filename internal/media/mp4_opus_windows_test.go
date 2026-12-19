//go:build windows

package media

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestOpenSoundDecoderPlaysOpusMP4 opens Opus in MP4, as Fanqie's AI reading
// is, the way OpenAudio does (#984): Media Foundation where Windows has an
// Opus decoder, Go where it fails with MF_E_TOPO_CODEC_NOT_FOUND.
func TestOpenSoundDecoderPlaysOpusMP4(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "opus", "sine.m4a"))
	if err != nil {
		t.Fatal(err)
	}
	url, _ := serveFile(t, data)
	dec, dur, err := openSoundDecoder(url)
	if err != nil {
		t.Fatalf("openSoundDecoder: %v", err)
	}
	defer dec.Close()
	_, inGo := dec.(*mp4Audio)
	t.Logf("decoded by %T (in Go: %v), %v", dec, inGo, dur)
	if dur < 900*time.Millisecond || dur > 1100*time.Millisecond {
		t.Fatalf("duration %v, want about 1 s", dur)
	}
	buf := make([]float32, 2*24000)
	got := 0
	for got < len(buf) {
		n, err := dec.Read(buf[got:])
		got += n
		if err != nil {
			break
		}
	}
	var sq float64
	for _, s := range buf[:got] {
		sq += float64(s * s)
	}
	if got < len(buf)/2 || math.Sqrt(sq/float64(got)) < 0.05 {
		t.Fatalf("read %d samples of RMS %.3f, want the tone", got, math.Sqrt(sq/float64(max(got, 1))))
	}
}
