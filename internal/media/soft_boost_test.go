package media

import (
	"math"
	"testing"
)

// boostBlocks runs amp's 1 kHz tone through b, interleaved or a slice per
// channel, in 10 ms blocks for secs seconds, and returns the last second's
// peak and the loudest sample of all.
func boostBlocks(b *softBoost, amp float64, interleaved bool, secs int) (lastPeak, maxPeak float64) {
	const block = testRate / 100
	for i := range secs * 100 {
		chans := sine(amp, block, i*block)
		var out []float32
		if interleaved {
			out = interleave(chans)
			b.applyInterleaved(out, 2, testRate)
		} else {
			b.applyNonInterleaved(chans, block, testRate)
			out = append(chans[0], chans[1]...)
		}
		for _, v := range out {
			a := math.Abs(float64(v))
			maxPeak = max(maxPeak, a)
			if i >= (secs-1)*100 {
				lastPeak = max(lastPeak, a)
			}
		}
	}
	return lastPeak, maxPeak
}

// Over 100% the sound really is louder, as many times as asked up to 500%,
// and however loud the source, never reaches full scale: the limiter bends
// it under loudnessLimiterMax rather than clipping (#922).
func TestSoftBoostRaisesUpTo500PercentWithoutClipping(t *testing.T) {
	t.Parallel()
	for _, interleaved := range []bool{true, false} {
		for _, gain := range []float64{3, MaxVolumeBoost} {
			b := &softBoost{}
			b.Set(gain)
			quiet, _ := boostBlocks(b, 0.1, interleaved, 2)
			if want := 0.1 * gain; math.Abs(quiet-want) > 0.01 {
				t.Errorf("interleaved=%v %g×: a 0.1 tone peaks at %.4f, want %.2f", interleaved, gain, quiet, want)
			}
			for _, amp := range []float64{0.5, 1} {
				b := &softBoost{}
				b.Set(gain)
				last, most := boostBlocks(b, amp, interleaved, 2)
				if most >= loudnessLimiterMax || last < LoudnessLimiterCeiling-0.02 {
					t.Errorf("interleaved=%v %g×: a %.1f tone peaks at %.4f (max %.4f), want limited near %.3f and under %.5f",
						interleaved, gain, amp, last, most, LoudnessLimiterCeiling, loudnessLimiterMax)
				}
			}
		}
	}
	b := &softBoost{}
	b.Set(9)
	if got, _ := boostBlocks(b, 0.1, true, 1); math.Abs(got-0.1*MaxVolumeBoost) > 0.01 {
		t.Errorf("asked for 900%%: a 0.1 tone peaks at %.4f, want it held at %g×", got, MaxVolumeBoost)
	}
}

// At 100% or less, or never set, the sound passes as it is; back at 100%
// from a boost it ramps down, then passes as it is again.
func TestSoftBoostPassesAtFullVolume(t *testing.T) {
	t.Parallel()
	for _, set := range []float64{0, 0.4, 1, math.NaN()} {
		b := &softBoost{}
		if set != 0 {
			b.Set(set)
		}
		chans := sine(0.95, testRate/100, 0)
		want := append([]float32(nil), chans[0]...)
		b.applyNonInterleaved(chans, len(want), testRate)
		for i := range want {
			if chans[0][i] != want[i] {
				t.Fatalf("Set(%v): sample %d %v, want %v untouched", set, i, chans[0][i], want[i])
			}
		}
	}
	b := &softBoost{}
	b.Set(4)
	boostBlocks(b, 0.1, true, 1)
	b.Set(1)
	if got, _ := boostBlocks(b, 0.1, true, 2); math.Abs(got-0.1) > 1e-6 {
		t.Errorf("back at 100%%: a 0.1 tone peaks at %.6f, want 0.1", got)
	}
}
