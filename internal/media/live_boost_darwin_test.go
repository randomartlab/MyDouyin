//go:build darwin && !ios

package media

import (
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

// cutterLog is the cutter after the boost: it keeps what it is given.
type cutterLog struct {
	frames []flvFrame
	broken int
}

func (c *cutterLog) add(f flvFrame, _ frameReader) (bool, error) {
	c.frames = append(c.frames, f)
	return false, nil
}

func (c *cutterLog) broke() { c.broken++ }

type audioTracks struct{ a *InitTrackMeta }

func (t audioTracks) next() (flvFrame, error)               { panic("not read") }
func (t audioTracks) tracks() (video, audio *InitTrackMeta) { return nil, t.a }

// boostFixture is ffmpeg's AAC-LC of 3 s, 48 kHz stereo: silence, then from
// 1.000 s a 997 Hz tone at amp, as a live stream's frames, 1024 samples apart.
func boostFixture(t *testing.T, amp string) (*InitTrackMeta, []flvFrame) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "tone.aac")
	tone := "if(gte(t\\,1)\\," + amp + "*sin(2*PI*997*t)\\,0)"
	cmd := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "aevalsrc="+tone+"|"+tone+":s=48000:d=3",
		"-c:a", "aac", "-b:a", "192k", "-f", "adts", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, b)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	cfg, raw := adtsFrames(data, 1<<20)
	meta := &InitTrackMeta{Timescale: 1000}
	if err := parseASC(cfg.asc[:], meta); err != nil {
		t.Fatal(err)
	}
	frames := make([]flvFrame, len(raw))
	for i, r := range raw {
		ts := int64(math.Round(float64(i) * 1024 * 1000 / 48000))
		frames[i] = flvFrame{dts: ts, pts: ts, data: r}
	}
	return meta, frames
}

// onsetMS decodes frames as one stream and returns when the tone starts, on
// the frames' own clock, and the tone's RMS and peak after it.
func onsetMS(t *testing.T, meta *InitTrackMeta, frames []flvFrame) (at, rms, peak float64) {
	t.Helper()
	asc := [2]byte{meta.AudioObjectType<<3 | meta.SampleRateIndex>>1, meta.SampleRateIndex<<7 | meta.ChannelConfig<<3}
	raw := make([][]byte, len(frames))
	for i, f := range frames {
		raw[i] = f.data
	}
	pcm, err := decodeAAC(aacConfigInfo{sampleRate: 48000, channels: 2, asc: asc}, raw)
	if err != nil {
		t.Fatal(err)
	}
	onset := -1
	for i := 0; i < len(pcm); i += 2 {
		if math.Abs(float64(pcm[i])) > 0.02 {
			onset = i / 2
			break
		}
	}
	if onset < 0 {
		t.Fatal("no tone decoded")
	}
	var sum float64
	n := 0
	for i := 2 * (onset + 4800); i < len(pcm)-2*4800; i += 2 { // its steady middle
		v := float64(pcm[i])
		sum += v * v
		peak = max(peak, math.Abs(v))
		n++
	}
	return float64(frames[0].dts) + float64(onset)*1000/48000, math.Sqrt(sum / float64(n)), peak
}

// #778: the boost raises the sound by its gain, keeps each packet at the time
// of the sound it holds, so the tone starts when it did, and passes the
// sound untouched until a boost over 1 is asked for.
func TestLiveBoostRaisesAACInStep(t *testing.T) {
	meta, frames := boostFixture(t, "0.1")
	inAt, inRMS, _ := onsetMS(t, meta, frames)
	tracks := audioTracks{meta}

	for _, tc := range []struct {
		name   string
		from   int // the frame the boost is asked for at
		boost  float64
		gainDB float64
	}{
		{"untouched", 0, 1, 0},
		{"from the start", 0, 2, 6.02},
		{"asked for mid-stream", 30, 2, 6.02},
		{"300%", 0, 3, 9.54},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &flvPlan{live: true}
			log := &cutterLog{}
			cut, done := boostLive(p, log)
			defer done()
			for i, f := range frames {
				if i == tc.from {
					p.setBoost(tc.boost)
				}
				if _, err := cut.add(f, tracks); err != nil {
					t.Fatal(err)
				}
			}
			out := log.frames
			if tc.boost <= 1 {
				if len(out) != len(frames) || &out[10].data[0] != &frames[10].data[0] {
					t.Fatalf("passed %d of %d frames, or not as they were", len(out), len(frames))
				}
				return
			}
			for i := 1; i < len(out); i++ {
				if d := out[i].dts - out[i-1].dts; d <= 0 || d > 23 {
					t.Fatalf("frame %d at %d ms after %d ms: the sound's times break", i, out[i].dts, out[i-1].dts)
				}
			}
			at, rms, peak := onsetMS(t, meta, out)
			gain := 20 * math.Log10(rms/inRMS)
			t.Logf("%d frames in, %d out; tone at %.2f ms (was %.2f), %+.2f dB, peak %.3f", len(frames), len(out), at, inAt, gain, peak)
			if math.Abs(at-inAt) > 2 {
				t.Errorf("tone starts at %.2f ms, was %.2f: the sound left the picture", at, inAt)
			}
			if math.Abs(gain-tc.gainDB) > 0.5 {
				t.Errorf("gain %+.2f dB, want %+.2f", gain, tc.gainDB)
			}
			if peak > loudnessLimiterMax {
				t.Errorf("peak %.3f past the limiter", peak)
			}
		})
	}
}

// #778: a loud stream at 300% is held under full scale, re-encoded and all,
// so turning it up never clips.
func TestLiveBoostLimitsLoudAAC(t *testing.T) {
	meta, frames := boostFixture(t, "0.8")
	p := &flvPlan{live: true}
	p.setBoost(3)
	log := &cutterLog{}
	cut, done := boostLive(p, log)
	defer done()
	for _, f := range frames {
		if _, err := cut.add(f, audioTracks{meta}); err != nil {
			t.Fatal(err)
		}
	}
	_, _, peak := onsetMS(t, meta, log.frames)
	t.Logf("0.8 at 300%%: peak %.3f", peak)
	if peak >= 1 {
		t.Fatalf("peak %.3f: clipped", peak)
	}
}

// #778, end to end: a live FLV room through the proxy into AVPlayer, at 250%.
// AVPlayer's volume stays at 1, the sound in the fragments AVPlayer fetches
// comes 2.5 times louder, and the picture keeps coming.
func TestLiveRoomPlaysPastFullVolume(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	file := filepath.Join(t.TempDir(), "room.flv")
	cmd := exec.Command("ffmpeg", "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=128x72:rate=25",
		"-f", "lavfi", "-i", "aevalsrc=0.1*sin(2*PI*997*t)|0.1*sin(2*PI*997*t):s=48000",
		"-t", "30", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "25",
		"-c:a", "aac", "-b:a", "128k", "-f", "flv", file)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, b)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// On air: the first second at once, as a CDN's GOP cache, the rest as it is made.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/x-flv")
		per := len(data) / 300 // 30 s in 0.1 s steps
		w.Write(data[:10*per])
		w.(http.Flusher).Flush()
		for off := 10 * per; off < len(data); off += per {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			w.Write(data[off:min(off+per, len(data))])
			w.(http.Flusher).Flush()
		}
	}))
	defer srv.Close()
	l, err := OpenLiveWithOptions(t.Context(), srv.URL+"/live/room.flv", StreamOptions{Client: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetVolume(1)
	l.SetMuted(false)
	l.Play()
	p := l.route.flv
	if p == nil || !p.live {
		t.Fatal("the room is not a live FLV plan")
	}
	audio := &InitTrackMeta{TrackID: 2, Timescale: 48000}
	// latestRMS decodes the sound of the newest fragment.
	latestRMS := func() float64 {
		t.Helper()
		p.mu.Lock()
		seg := p.segs[len(p.segs)-1].data
		p.mu.Unlock()
		samples, err := ParseMoofSegment(seg, audio)
		if err != nil || len(samples) < 8 {
			t.Fatalf("fragment's sound: %d samples, %v", len(samples), err)
		}
		raw := make([][]byte, len(samples))
		for i, s := range samples {
			raw[i] = s.Data
		}
		pcm, err := decodeAAC(aacConfigInfo{sampleRate: 48000, channels: 2, asc: [2]byte{0x11, 0x90}}, raw)
		if err != nil {
			t.Fatal(err)
		}
		var sum float64
		for _, v := range pcm[len(pcm)/4:] { // past the decoder's start
			sum += float64(v) * float64(v)
		}
		return math.Sqrt(sum / float64(len(pcm)-len(pcm)/4))
	}
	play := func(d time.Duration) {
		t.Helper()
		for end := time.Now().Add(d); time.Now().Before(end); {
			if _, err := l.Next(); err != nil {
				t.Fatal(err)
			}
		}
	}
	play(3 * time.Second)
	before := latestRMS()
	l.SetVolume(2.5)
	if v := playerVolume(l); v != 1 {
		t.Fatalf("AVPlayer at %.2f, want 1: it goes no higher", v)
	}
	if g := p.boostGain(); g != 2.5 {
		t.Fatalf("the room's sound boosted %.2f, want 2.5", g)
	}
	play(4 * time.Second)
	after := latestRMS()
	gain := 20 * math.Log10(after/before)
	t.Logf("fragment RMS %.4f at 100%%, %.4f at 250%%: %+.2f dB", before, after, gain)
	if math.Abs(gain-7.96) > 1 {
		t.Fatalf("%+.2f dB louder at 250%%, want +7.96", gain)
	}
	l.SetVolume(0.4)
	if v := playerVolume(l); math.Abs(v-0.4) > 1e-6 || p.boostGain() != 1 {
		t.Fatalf("at 40%% AVPlayer is at %.2f and the boost %.2f, want 0.4 and 1", v, p.boostGain())
	}
}

func playerVolume(l *Live) float64 {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	return float64(objc.Send[float32](l.player, sel("volume")))
}

// #778: a room that reconnects while boosted starts its new connection's
// sound afresh, boosted as before.
func TestLiveBoostAcrossReconnect(t *testing.T) {
	meta, frames := boostFixture(t, "0.1")
	_, inRMS, _ := onsetMS(t, meta, frames)
	p := &flvPlan{live: true}
	p.setBoost(2)
	log := &cutterLog{}
	cut, done := boostLive(p, log)
	defer done()
	for i, f := range frames {
		if i == 40 {
			cut.broke()
		}
		if _, err := cut.add(f, audioTracks{meta}); err != nil {
			t.Fatal(err)
		}
	}
	if log.broken != 1 {
		t.Fatalf("the cutter saw %d breaks, want 1", log.broken)
	}
	var after []flvFrame
	for _, f := range log.frames {
		if f.dts >= frames[40].dts {
			after = append(after, f)
		}
	}
	_, rms, _ := onsetMS(t, meta, after)
	if g := 20 * math.Log10(rms/inRMS); math.Abs(g-6.02) > 0.5 {
		t.Fatalf("after the reconnect %+.2f dB, want +6.02", g)
	}
}
