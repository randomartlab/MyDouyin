package media

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// biliLikeDASH is a clear DASH pair shaped like Bilibili's (measured on four
// public videos, 2026-12-18): 30 fps AVC at timescale 16000 in 5 s
// subsegments of 150 frames, whose edit list cuts the first composition
// offset off; AAC at 48 kHz in subsegments of 235 frames. vStep shifts the
// video's tfdt from subsegment 20 on against its sidx, as one measured
// video's did by 268 ticks.
type biliLikeDASH struct {
	video, audio           []byte
	vInitR, vIdxR          string
	aInitR, aIdxR          string
	vElst, aElst           int64
	vFrames, aFrames       int
	vSegFrames, aSegFrames int
	vStep                  int64
}

func biliFrameDur(i int) uint32 { return []uint32{533, 533, 534}[i%3] }

func buildBiliLikeDASH(vSegs, aSegs int, vElst, aElst int32, vStep int64) biliLikeDASH {
	d := biliLikeDASH{vElst: int64(vElst), aElst: int64(aElst), vSegFrames: 150, aSegFrames: 235, vStep: vStep}
	type ref = struct{ size, dur uint32 }

	vInit := makeSynthVideoInit(16000, vElst)
	var vFrags []byte
	var vRefs []ref
	var bdt uint64
	for s := range vSegs {
		var samples []synthSample
		var dur uint32
		for j := range d.vSegFrames {
			f := s*d.vSegFrames + j
			nal := byte(0x41)
			if j == 0 {
				nal = 0x65
			}
			samples = append(samples, synthSample{dur: biliFrameDur(f), cto: vElst, data: makeAVCCSample(binary.BigEndian.AppendUint32([]byte{nal}, uint32(f)))})
			dur += biliFrameDur(f)
		}
		tfdt := bdt
		if s >= 20 {
			tfdt = uint64(int64(bdt) + vStep)
		}
		frag := makeSynthFragment(1, tfdt, samples)
		vFrags = append(vFrags, frag...)
		vRefs = append(vRefs, ref{uint32(len(frag)), dur})
		bdt += uint64(dur)
	}
	vSidx := makeSynthSIDX(0, 16000, 0, 0, vRefs)
	d.vInitR = fmt.Sprintf("0-%d", len(vInit)-1)
	d.vIdxR = fmt.Sprintf("%d-%d", len(vInit), len(vInit)+len(vSidx)-1)
	d.video = append(append(vInit, vSidx...), vFrags...)
	d.vFrames = vSegs * d.vSegFrames

	aInit := makeSynthAudioInit(48000, aElst)
	var aFrags []byte
	var aRefs []ref
	bdt = 0
	for s := range aSegs {
		var samples []synthSample
		for j := range d.aSegFrames {
			samples = append(samples, synthSample{dur: aacFrameSamples, data: binary.BigEndian.AppendUint32([]byte{0xA0}, uint32(s*d.aSegFrames+j))})
		}
		frag := makeSynthFragment(2, bdt, samples)
		aFrags = append(aFrags, frag...)
		aRefs = append(aRefs, ref{uint32(len(frag)), uint32(d.aSegFrames * aacFrameSamples)})
		bdt += uint64(d.aSegFrames * aacFrameSamples)
	}
	aSidx := makeSynthSIDX(0, 48000, 0, 0, aRefs)
	d.aInitR = fmt.Sprintf("0-%d", len(aInit)-1)
	d.aIdxR = fmt.Sprintf("%d-%d", len(aInit), len(aInit)+len(aSidx)-1)
	d.audio = append(append(aInit, aSidx...), aFrags...)
	d.aFrames = aSegs * d.aSegFrames
	return d
}

type tsAudioPES struct {
	pts    int64
	frames []uint32 // the frame indexes its ADTS frames carry
}

// splitAudioPES returns the audio PES packets of an audio.ts, failing on any
// continuity counter that does not follow the one before on its PID.
func splitAudioPES(t *testing.T, ts []byte) []tsAudioPES {
	t.Helper()
	next := map[uint16]byte{}
	var raw [][]byte
	for pkt := range slices.Chunk(ts, tsPacketSize) {
		pid := binary.BigEndian.Uint16(pkt[1:3]) & 0x1fff
		cc := pkt[3] & 15
		if want, seen := next[pid]; seen && cc != want {
			t.Fatalf("PID %d continuity counter %d, want %d", pid, cc, want)
		}
		next[pid] = (cc + 1) & 15
		payload, ok := tsPayload(pkt)
		if !ok || pid != tsPIDAudio {
			continue
		}
		if pkt[1]&0x40 != 0 {
			raw = append(raw, nil)
		}
		if len(raw) > 0 {
			raw[len(raw)-1] = append(raw[len(raw)-1], payload...)
		}
	}
	var out []tsAudioPES
	for _, p := range raw {
		pts, _, es, ok := parsePES(p)
		if !ok {
			t.Fatal("bad audio PES")
		}
		pes := tsAudioPES{pts: pts}
		for len(es) >= 7 {
			n := int(es[3]&0x03)<<11 | int(es[4])<<3 | int(es[5])>>5
			if n < 12 || n > len(es) {
				t.Fatalf("bad ADTS frame length %d", n)
			}
			pes.frames = append(pes.frames, binary.BigEndian.Uint32(es[8:12]))
			es = es[n:]
		}
		out = append(out, pes)
	}
	return out
}

// #1060 audit: the Windows split sound counts the frames Media Foundation
// decodes from audio.ts (AudioDecoder.Read ignores their timestamps) from
// where locate says a subsegment begins, while the picture's clock is the
// video-only fMP4's PTS. Across 30+ subsegment seams, with or without an
// AAC priming edit, every frame must arrive once, in order, on one
// continuous transport stream, at the PTS that puts it on the same
// timeline as the picture: no seam may add or drop a frame, which would
// shift the sound against the picture for the rest of the stream.
func TestDASHSplitTimelineAcrossSeams1060(t *testing.T) {
	old := splitAudioSupported
	splitAudioSupported = true
	t.Cleanup(func() { splitAudioSupported = old })

	for _, c := range []struct {
		name         string
		vElst, aElst int32
		vStep        int64
	}{
		{"measured: video edit 2133, audio none", 2133, 0, 0},
		{"audio priming edit 1024, video tfdt step -268", 2000, 1024, -268},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := buildBiliLikeDASH(34, 35, c.vElst, c.aElst, c.vStep)
			cdn := newDASHTestCDN(t, map[string][]byte{"/v.m4s": d.video, "/a.m4s": d.audio})
			proxy := &streamProxy{routes: map[string]*proxyRoute{}, client: cdn.Client()}
			u, release, err := proxy.registerOptions(context.Background(), "", StreamOptions{Client: cdn.Client(), SplitAudio: true, DASH: &DASHSource{
				Video:          DASHTrack{URLs: []string{cdn.URL + "/v.m4s"}, InitRange: d.vInitR, IndexRange: d.vIdxR, Codecs: "avc1.640033", Width: 1920, Height: 1080},
				Audio:          &DASHTrack{URLs: []string{cdn.URL + "/a.m4s"}, InitRange: d.aInitR, IndexRange: d.aIdxR, Codecs: "mp4a.40.2"},
				ForceMuxedFMP4: true,
			}}, true)
			if err != nil {
				t.Fatalf("registerOptions: %v", err)
			}
			t.Cleanup(release)
			base := strings.TrimSuffix(u, "stream.m3u8")
			plan := proxy.routeOf(u).dash
			if plan == nil || plan.videoOnlyInit == nil {
				t.Fatal("no DASH split plan")
			}
			plan.setPlayhead(time.Hour) // serve audio.ts to its end at once

			// The media time of audio frame i and of video frame f: each
			// track's own time less its own edit, the timeline both share.
			aTime := func(i int) float64 { return float64(int64(i)*aacFrameSamples-d.aElst) / 48000 }
			vRaw := func(f int) int64 {
				var t int64
				for i := range f {
					t += int64(biliFrameDur(i))
				}
				if f/d.vSegFrames >= 20 {
					t += d.vStep
				}
				return t + d.vElst // its PTS: decode time plus composition offset
			}

			segs := len(plan.audio.sidx.Refs)
			if n := segs - 1; n < 30 {
				t.Fatalf("%d seams, want 30 or more", n)
			}
			for k := range segs {
				i, at := plan.locate(plan.audioTime(plan.audio.cumDur[k]))
				if i != k || math.Abs(at.Seconds()-aTime(k*d.aSegFrames)) > 1e-6 {
					t.Fatalf("locate(start of %d) = %d at %v, want %d at %.6fs", k, i, at, k, aTime(k*d.aSegFrames))
				}
				if i, _ := plan.locate(plan.audioTime(plan.audio.cumDur[k+1]) - time.Microsecond); i != k {
					t.Fatalf("locate(just before the end of %d) = %d", k, i)
				}
			}

			for _, from := range []int{0, 1, 17, segs - 2, segs - 1} {
				code, ts := httpGetRange(t, fmt.Sprintf("%saudio.ts?from=%d", base, from), "")
				if code != http.StatusOK {
					t.Fatalf("audio.ts?from=%d: status %d", from, code)
				}
				want := from * d.aSegFrames
				for _, pes := range splitAudioPES(t, ts) {
					if wantPTS := tsBasePTS90k + int64(math.Round(aTime(want)*90000)); pes.pts != wantPTS {
						t.Fatalf("from=%d: PES of frame %d at PTS %d, want %d", from, want, pes.pts, wantPTS)
					}
					for _, f := range pes.frames {
						if int(f) != want {
							t.Fatalf("from=%d: frame %d where %d belongs (a seam dropped or repeated one)", from, f, want)
						}
						want++
					}
				}
				if want != d.aFrames {
					t.Fatalf("from=%d: audio.ts ends at frame %d of %d", from, want, d.aFrames)
				}
				_, at := plan.locate(plan.audioTime(plan.audio.cumDur[from]))
				if first := aTime(from * d.aSegFrames); math.Abs(at.Seconds()-first) > 1e-6 {
					t.Fatalf("from=%d: the decoder counts from %v, its first frame is at %.6fs", from, at, first)
				}
			}

			for _, seg := range []int{0, 1, 19, 20, 33} {
				code, raw := httpGetRange(t, fmt.Sprintf("%svseg_%d.m4s", base, seg), "")
				if code != http.StatusOK {
					t.Fatalf("vseg_%d: status %d", seg, code)
				}
				frag := parseMuxedFragment(t, raw, 16000, 48000)
				if len(frag.video) != d.vSegFrames || len(frag.audio) != 0 {
					t.Fatalf("vseg_%d: %d video and %d audio samples", seg, len(frag.video), len(frag.audio))
				}
				for j, s := range frag.video {
					f := seg*d.vSegFrames + j
					if got, want := s.PTS, vRaw(f)-d.vElst; got != want {
						t.Fatalf("vseg_%d frame %d presented at %d, want %d (%.6fs on the sound's timeline)", seg, f, got, want, float64(want)/16000)
					}
				}
			}
		})
	}
}

// splitClockSim plays a split stream through splitSync the way
// splitAudio.syncVideoLocked drives mygo/audio (split_windows.go): the
// picture's clock is Media Foundation's (system time, positions in frames),
// the sound's the audio device's, which runs skew faster, heard only
// latency after each Play or seek, with speed changes under 0.2% ignored
// (splitAudio.setSpeed).
type splitClockSim struct {
	t                *testing.T
	s                splitSync
	now              time.Time
	speed            float64 // the user's
	paused           bool
	v                float64 // the picture, seconds
	a                float64 // what is heard, seconds of the source
	aPlaying         bool
	aSpeed           float64
	heardFrom        time.Time
	lastA            time.Duration
	lastAAt          time.Time
	seeks, playSeeks int
}

const (
	simTick    = time.Second / 60
	simSkew    = 300e-6 // the audio device's clock against the system's
	simLatency = 60 * time.Millisecond
	simFrame   = time.Second / 30
)

func (m *splitClockSim) vPos() time.Duration {
	return time.Duration(m.v*float64(time.Second)) / simFrame * simFrame
}

func (m *splitClockSim) aPos() time.Duration {
	return time.Duration(m.a*float64(time.Second)) / (10 * time.Millisecond) * (10 * time.Millisecond)
}

func (m *splitClockSim) setSpeed(r float64) {
	if d := r - m.aSpeed; d > 0.002 || d < -0.002 {
		m.aSpeed = r
	}
}

func (m *splitClockSim) play() {
	m.aPlaying = true
	m.heardFrom = m.now.Add(simLatency)
}

func (m *splitClockSim) seekSound(v time.Duration) {
	m.a = v.Seconds()
	m.lastA, m.lastAAt = m.aPos(), time.Time{}
	m.heardFrom = m.now.Add(simLatency)
}

func (m *splitClockSim) pause() { // Live.Pause
	m.paused = true
	m.aPlaying = false
	m.s.resetPace()
}

func (m *splitClockSim) resume() { m.paused = false } // Live.Play: the next sync starts the sound

func (m *splitClockSim) setUserSpeed(r float64) { // Live.SetSpeed
	m.speed = r
	m.s.onSpeedChange(r)
	m.setSpeed(r)
}

// step advances both clocks by one frame of the window and syncs.
func (m *splitClockSim) step() {
	m.now = m.now.Add(simTick)
	if !m.paused {
		m.v += simTick.Seconds() * m.speed
	}
	if m.aPlaying && !m.now.Before(m.heardFrom) {
		m.a += simTick.Seconds() * m.aSpeed * (1 + simSkew)
	}
	if m.paused {
		return
	}
	v := m.vPos()
	if a := m.aPos(); a != m.lastA {
		m.lastA, m.lastAAt = a, m.now
	}
	if !m.aPlaying {
		dec := m.s.decide(v, m.aPos(), m.speed, false, false, false)
		if dec.action == splitActionPause {
			return
		}
		if dec.action == splitActionSeek {
			m.seeks++
			m.seekSound(v)
		}
		m.setSpeed(dec.speed)
		m.play()
		return
	}
	m.s.observe(v, m.speed, m.now)
	sounds := m.now.Sub(m.lastAAt) < 100*time.Millisecond
	switch dec := m.s.decide(v, m.lastA, m.speed, true, sounds, false); dec.action {
	case splitActionPause:
		m.aPlaying = false
	case splitActionSeek:
		m.seeks++
		m.playSeeks++
		m.seekSound(v)
		m.setSpeed(dec.speed)
	default:
		m.setSpeed(dec.speed)
	}
}

// #1060 audit: the sound of a split stream keeps with the picture over six
// minutes of a device clock 300 ppm fast (108 ms apart unchecked), long
// pauses, and speed changes, with nothing accumulating: past each change's
// settling, picture minus sound stays within lip-sync tolerance, the
// last minute no wider than the second, and continuous playback never
// seeks the sound.
func TestSplitSyncLongPlaybackDoesNotAccumulateDrift1060(t *testing.T) {
	m := &splitClockSim{t: t, now: time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC), speed: 1, aSpeed: 1, v: 12.3, a: 12.3}
	m.s.onSeek() // the stream opened at its resume position
	events := map[time.Duration]func(){
		60 * time.Second:  m.pause,
		72 * time.Second:  m.resume,
		120 * time.Second: func() { m.setUserSpeed(1.5) },
		150 * time.Second: func() { m.setUserSpeed(2) },
		180 * time.Second: func() { m.setUserSpeed(1) },
		200 * time.Second: m.pause,
		201 * time.Second: m.resume,
		240 * time.Second: func() { m.setUserSpeed(0.75) },
		270 * time.Second: func() { m.setUserSpeed(1) },
	}
	const settle = 4 * time.Second
	var lastEvent time.Duration
	var worst [7]time.Duration // per minute, past settling
	for at := time.Duration(0); at < 6*time.Minute; at += simTick {
		if ev, ok := events[at]; ok {
			ev()
			lastEvent = at
		}
		m.step()
		if m.paused || at-lastEvent < settle || at < settle {
			continue
		}
		d := m.vPos() - time.Duration(m.a*float64(time.Second))
		d = max(d, -d)
		worst[at/time.Minute] = max(worst[at/time.Minute], d)
		if d > 45*time.Millisecond {
			t.Fatalf("at %v (%.2fx): picture minus sound %v, past lip-sync tolerance", at, m.speed, m.vPos()-time.Duration(m.a*float64(time.Second)))
		}
	}
	if worst[5] > worst[1]+5*time.Millisecond {
		t.Fatalf("drift grows: worst %v in minute 2, %v in minute 6", worst[1], worst[5])
	}
	if m.playSeeks != 0 {
		t.Fatalf("the sound was sought %d times while playing on", m.playSeeks)
	}
	t.Logf("worst |picture − sound| per minute past settling: %v; seeks on resume %d", worst[:6], m.seeks)
}

// #922 audit: the boost over 100% changes neither how many samples the
// split sound gives nor where they are: a click stays on its sample at
// 300%, through blocks of the size mygo/audio reads and a boost turned
// off mid-stream, so it cannot move the sound against the picture.
func TestSoftBoostKeepsSamplesInPlace1060(t *testing.T) {
	const frames, block = 48000, 1024
	pcm := make([]float32, 2*frames)
	var clicks []int
	for f := 0; f < frames; f += 4801 {
		pcm[2*f], pcm[2*f+1] = 0.2, -0.2
		clicks = append(clicks, f)
	}
	var b softBoost
	b.Set(3)
	n := 0
	for off := 0; off < len(pcm); off += 2 * block {
		if off >= len(pcm)/2 {
			b.Set(1) // the boost turned off: it ramps back to 1 in place
		}
		buf := pcm[off:min(off+2*block, len(pcm))]
		b.applyInterleaved(buf, 2, 48000)
		n += len(buf)
	}
	if n != len(pcm) {
		t.Fatalf("boosted %d samples of %d", n, len(pcm))
	}
	for f := range frames {
		click := slices.Contains(clicks, f)
		if l := pcm[2*f]; click != (l != 0) {
			t.Fatalf("frame %d: %v, want a click=%v", f, l, click)
		}
	}
	if pcm[0] <= 0.2 {
		t.Fatalf("first click %v, not boosted", pcm[0])
	}
}
