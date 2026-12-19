//go:build windows

package media

import (
	"testing"
	"time"

	"github.com/egoist/mygo/audio"
)

func TestSplitBlockedReadAfterResume(t *testing.T) {
	for _, tc := range []struct {
		name   string
		step   time.Duration
		mp4    bool
		parked bool
	}{
		{name: "smooth", step: time.Second / 30},
		{name: "segment", step: 300 * time.Millisecond},
		{name: "mp4", step: 300 * time.Millisecond, mp4: true},
		{name: "background", parked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, _ := reenteringLive(t)
			dec := &delayedPCM{silentPCMDecoder{frames: 518 * sampleRate}, make(chan struct{})}
			defer close(dec.ready)
			ap := audio.NewPlayer(dec)
			ap.SetVolume(0)
			ap.SetPreservesPitch(true)
			const at = 3*time.Minute + 31*time.Second
			ap.Seek(at)
			s := &splitAudio{native: "fallback", p: ap}
			if tc.mp4 {
				s.mp4 = &mp4Sound{}
			} else {
				s.split = fakeSplitSource{dur: 518 * time.Second}
			}
			l.split = s
			l.SetSpeed(2)
			l.Pause()
			l.Play()
			start := time.Now().Add(3 * time.Minute)
			v := at
			for dt := time.Duration(0); dt <= 14560*time.Millisecond; dt += 10 * time.Millisecond {
				if tc.parked {
					s.enterParkedLocked(l, start.Add(dt))
				} else {
					// MF can stand past splitStall and then advance past splitResync.
					if !s.waitingAudio {
						v = at + 2*(dt/tc.step)*tc.step
					}
					s.syncVideoLocked(l, v, 518*time.Second, false, false, start.Add(dt))
				}
				if s.failed() {
					if dt < 8*time.Second || dt > 8100*time.Millisecond {
						t.Fatalf("native fallback after %v of playback", dt)
					}
					if ap.Position() != at {
						t.Fatalf("sound advanced to %v without PCM", ap.Position())
					}
					return
				}
			}
			t.Fatalf("no native fallback after 14.56s without PCM, video %v, sound %v", v, ap.Position())
		})
	}
}

type loadingVideo struct {
	windowsPlayer
	ready bool
	seeks []time.Duration
}

func (p *loadingVideo) Ready() bool             { return p.ready }
func (p *loadingVideo) Duration() time.Duration { return 518 * time.Second }
func (p *loadingVideo) Seek(at time.Duration)   { p.seeks = append(p.seeks, at) }

// A native audio-only stream never presents a picture (#437).
func TestNativeAudioSeekWithDuration(t *testing.T) {
	l, _ := reenteringLive(t)
	vp := &loadingVideo{windowsPlayer: l.vp}
	l.vp = vp
	l.Seek(time.Minute)
	if len(vp.seeks) != 1 || vp.seeks[0] != time.Minute {
		t.Fatalf("audio-only seeks %v, want [1m0s]", vp.seeks)
	}
}

func TestSplitResumeWaitsForFirstPicture(t *testing.T) {
	l, _ := reenteringLive(t)
	vp := &loadingVideo{windowsPlayer: l.vp}
	l.vp = vp
	ap := audio.NewPlayer(&silentPCMDecoder{frames: 518 * sampleRate})
	l.split = &splitAudio{split: fakeSplitSource{dur: vp.Duration()}, p: ap, native: "fallback"}
	const at = 3*time.Minute + 31*time.Second + 606862800*time.Nanosecond
	l.Seek(at)
	l.Play()
	l.Sync()
	if len(vp.seeks) != 0 || l.Position() != at {
		t.Fatalf("before first picture: seeks %v, position %v", vp.seeks, l.Position())
	}
	vp.ready = true
	l.Sync()
	if len(vp.seeks) != 1 || vp.seeks[0] != at {
		t.Fatalf("first picture: seeks %v, want [%v]", vp.seeks, at)
	}
}
