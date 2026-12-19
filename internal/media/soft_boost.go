package media

import (
	"math"
	"sync/atomic"
)

// softBoost is the volume over 1 of sound the app has as PCM on its way to
// the speakers (#922): an AVPlayer tap's on macOS, mygo/audio's split sound
// and music on Windows. The players' own volumes stop at 1 (AVPlayer's) or
// clip there (mygo/audio's mixer), so the rest is a gain under the
// levelling's peak limiter, which never reaches full scale.
//
// Set may be called from any goroutine; the apply methods from the one
// audio thread that owns the sound.
type softBoost struct {
	gain atomic.Uint64 // float64 bits; 0 (never set) and 1 or less pass the sound as is
	proc LoudnessProcessor
	rate float64 // proc's; 0 before the first block it boosted
}

// Set takes the volume asked for and keeps what it has over 1, up to
// MaxVolumeBoost.
func (b *softBoost) Set(volume float64) {
	if math.IsNaN(volume) {
		return
	}
	b.gain.Store(math.Float64bits(clamp(volume, 1, MaxVolumeBoost)))
}

func (b *softBoost) load() float64 {
	if g := math.Float64frombits(b.gain.Load()); g > 1 {
		return g
	}
	return 1
}

// ready reports whether the block at rate needs boosting, readying the
// processor for it without allocating: it runs on the audio thread. Once
// boosted it goes on until it has ramped back to 1.
func (b *softBoost) ready(rate float64) (float64, bool) {
	g := b.load()
	if g <= 1 && !b.proc.Boosting() {
		return g, false
	}
	if b.rate != rate {
		b.proc.Reset(rate, 2, LoudnessMeta{})
		b.rate = rate
	}
	return g, true
}

// applyInterleaved boosts frames of interleaved PCM in place.
func (b *softBoost) applyInterleaved(pcm []float32, channels int, rate float64) {
	if channels <= 0 || len(pcm) < channels {
		return
	}
	if g, ok := b.ready(rate); ok {
		b.proc.BoostInterleaved(pcm, len(pcm)/channels, channels, g)
	}
}

// applyNonInterleaved boosts frames samples of each channel slice in place.
func (b *softBoost) applyNonInterleaved(chans [][]float32, frames int, rate float64) {
	if frames <= 0 || len(chans) == 0 {
		return
	}
	if g, ok := b.ready(rate); ok {
		b.proc.BoostNonInterleaved(chans, frames, g)
	}
}
