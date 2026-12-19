//go:build !ios && !android

package media

import (
	"bytes"
	"encoding/hex"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fanqieOpusEntryBoxes is what sits in the Opus sample entry of a Fanqie
// AI reading chapter (tone 80) once the proxy decrypted it (#984): dOps
// (mono, pre-skip 312, from 24 kHz), the free box its sinf became, here
// zeroed, and btrt.
func fanqieOpusEntryBoxes(t *testing.T) []byte {
	t.Helper()
	dOps, _ := hex.DecodeString("00000013644f70730001013800005dc0000000")
	btrt, _ := hex.DecodeString("0000001462747274000000000001b66d0001b66b")
	free := make([]byte, 80)
	copy(free, "\x00\x00\x00\x50free")
	return append(append(dOps, free...), btrt...)
}

func TestMP4OpusOpensFanqieSampleEntry(t *testing.T) {
	c, err := newMP4Opus(fanqieOpusEntryBoxes(t))
	if err != nil {
		t.Fatalf("newMP4Opus: %v", err)
	}
	if c.SampleRate() != 48000 {
		t.Fatalf("SampleRate = %d, want 48000", c.SampleRate())
	}
	// A 20 ms CELT silence frame (TOC 0xF8: fullband, 20 ms, mono, one frame).
	out, err := c.Decode(nil, []byte{0xf8, 0xff, 0xfe})
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(out) != 960*2 {
		t.Fatalf("Decode gave %d samples, want 960 stereo frames", len(out))
	}
}

func TestMP4OpusRejectsWhatItCannotDecode(t *testing.T) {
	entry := fanqieOpusEntryBoxes(t)
	for name, mutate := range map[string]func(b []byte) []byte{
		"no dOps":           func(b []byte) []byte { return b[19:] },
		"surround family 1": func(b []byte) []byte { b[18] = 1; return b },
		"no channels":       func(b []byte) []byte { b[9] = 0; return b },
		"three channels":    func(b []byte) []byte { b[9] = 3; return b },
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := newMP4Opus(mutate(bytes.Clone(entry))); err == nil {
				t.Fatal("newMP4Opus succeeded, want an error")
			}
		})
	}
}

// serveFile serves data with byte ranges, as the loopback proxy does, and
// counts the requests.
func serveFile(t *testing.T, data []byte) (string, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/stream.mp4", &requests
}

func readAllSound(t *testing.T, a *mp4Audio) []float32 {
	t.Helper()
	var out []float32
	buf := make([]float32, 4096)
	for {
		n, err := a.Read(buf)
		out = append(out, buf[:n]...)
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
	}
}

// TestMP4AudioPlaysOpusOverHTTP plays a 440 Hz Opus-in-MP4 tone, boxed as
// Fanqie's chapters are, from a server of byte ranges.
func TestMP4AudioPlaysOpusOverHTTP(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "opus", "sine.m4a"))
	if err != nil {
		t.Fatal(err)
	}
	url, requests := serveFile(t, data)
	a, err := openMP4Audio(http.DefaultClient, url)
	if err != nil {
		t.Fatalf("openMP4Audio: %v", err)
	}
	defer a.Close()
	if a.SampleRate() != 48000 || a.Channels() != 2 {
		t.Fatalf("format %d Hz × %d, want 48000 Hz stereo", a.SampleRate(), a.Channels())
	}
	if got := a.Len(); got < 47000 || got > 49000 {
		t.Fatalf("Len = %d frames, want about 1 s at 48 kHz", got)
	}
	pcm := readAllSound(t, a)
	frames := len(pcm) / 2
	if int64(frames) != a.Len() {
		t.Fatalf("decoded %d frames, Len said %d", frames, a.Len())
	}
	// Mono plays in both ears; count the tone's rising zero crossings over
	// its middle half second.
	var sq float64
	crossings := 0
	for i := 12000; i < 36000; i++ {
		l, r := pcm[2*i], pcm[2*i+1]
		if l != r {
			t.Fatalf("frame %d: left %v, right %v; mono should play alike in both", i, l, r)
		}
		sq += float64(l * l)
		if pcm[2*(i-1)] < 0 && l >= 0 {
			crossings++
		}
	}
	if rms := math.Sqrt(sq / 24000); rms < 0.05 {
		t.Fatalf("RMS %.3f, want the tone, not silence", rms)
	}
	if crossings < 215 || crossings > 225 {
		t.Fatalf("%d rising zero crossings in 0.5 s, want about 220 (440 Hz)", crossings)
	}
	if n := requests.Load(); n > 2 {
		t.Fatalf("%d requests for a 5 KB file, want its blocks read once", n)
	}

	// Seeking plays from there as decoding straight through did.
	if err := a.SetPosition(24000); err != nil {
		t.Fatalf("SetPosition: %v", err)
	}
	buf := make([]float32, 2*4800)
	n, err := a.Read(buf)
	if err != nil || n == 0 {
		t.Fatalf("Read after seek: %d, %v", n, err)
	}
	var diff, ref float64
	for i := 0; i < n; i++ {
		d := float64(buf[i] - pcm[2*24000+i])
		diff += d * d
		ref += float64(pcm[2*24000+i] * pcm[2*24000+i])
	}
	if snr := 10 * math.Log10(ref/diff); snr < 20 {
		t.Fatalf("after seeking, %.1f dB from the sound decoded straight through, want over 20", snr)
	}
}

func TestMP4AudioNeedsByteRanges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not ranged"))
	}))
	defer srv.Close()
	_, err := openMP4Audio(http.DefaultClient, srv.URL+"/stream.mp4")
	if err == nil || !strings.Contains(err.Error(), "HTTP 200") {
		t.Fatalf("openMP4Audio = %v, want it to fail on a server without ranges", err)
	}
}
