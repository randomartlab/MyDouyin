package media

import (
	"math"
	"sync"
	"time"
)

// Loudness levelling (issue #21). Two levellers share one model:
//
//   - LoudnessProcessor runs on decoded float32 PCM inside a real-time audio
//     callback: K-weighted (ITU-R BS.1770-4) energy, a smoothed AGC gain and a
//     soft-knee limiter, with no heap allocation and no locks.
//   - ScalarLeveler drives a player whose only control is a [0, 1] volume. It
//     keeps normal and quiet streams at full user volume (no static headroom
//     cut, matching YouTube's -14 LUFS ceiling model) and cuts streams louder
//     than LoudnessTargetLUFS down to target (#464).
const (
	LoudnessTargetLUFS       = -14.0
	LoudnessScalarHeadroomDB = 0.0
	LoudnessPCMMaxBoostDB    = 9.0
	LoudnessPCMMaxCutDB      = 18.0
	LoudnessLimiterCeiling   = 0.89125 // -1.0 dBFS: the limiter's knee
	LoudnessSilenceGateDBFS  = -50.0
	MaxVolumeGain            = 3.0 // 300%: MyLive's own ceiling (#386, #778)
	MaxVolumeBoost           = 5.0 // 500%: the most any player boosts, as 设置 allows (#922)
)

const (
	loudnessMaxChannels = 8
	// loudnessLimiterMax is where the limiter's curve flattens out (-0.1 dBFS),
	// so even a blast far over full scale stays under 0.99.
	loudnessLimiterMax = 0.98855

	loudnessAttack  = 0.150 // seconds, while the gain falls
	loudnessRelease = 1.8   // seconds, while the gain rises
	// loudnessEnergyTau smooths block energy over about the BS.1770 momentary
	// window, so the gain follows the programme rather than each beat.
	loudnessEnergyTau = 0.400
	// Full-band peak protection keeps K-weighted AGC boost from driving
	// unweighted low-frequency peaks into softLimit's per-sample waveshaper.
	// loudnessPeakHold spans a full 20 Hz period (two half-cycles), so steady
	// bass holds a constant linear gain without intra-cycle modulation.
	loudnessPeakHold       = 0.050
	loudnessPeakRelease    = 0.250
	loudnessAGCPeakRelease = 6.0

	scalarMinGain     = 0.08
	scalarPeakAttack  = 0.120
	scalarPeakRelease = 2.0
	// scalarCrestDB is the peak-to-loudness ratio ObservePeak assumes for
	// typical programme: a -14 LUFS stream peaks near -2 dBFS.
	scalarCrestDB  = 12.0
	scalarPeakGate = 0.003 // about -50 dBFS
)

// LoudnessMeta is what is known of a stream's loudness before it plays: from
// the service's metadata or from measuring its first decoded audio.
type LoudnessMeta struct {
	Valid bool
	LUFS  float64 // integrated loudness, e.g. -14.0, -7.5
	Peak  float64 // linear sample or true peak in (0, 2]; 0 means unknown
}

// NewLoudnessMeta validates measured values: a loudness outside [-60, 0] LUFS
// is not trusted, and a peak that is not positive is unknown.
func NewLoudnessMeta(lufs, peak float64) LoudnessMeta {
	if math.IsNaN(lufs) || lufs < -60 || lufs > 0 {
		return LoudnessMeta{}
	}
	if math.IsNaN(peak) || peak <= 0 {
		peak = 0
	}
	return LoudnessMeta{Valid: true, LUFS: lufs, Peak: min(peak, 2.0)}
}

// MetadataGainLinear is the gain that brings meta to targetLUFS, held within
// [-maxCutDB, +maxBoostDB] and, when the peak is known, low enough that the
// peak stays under the limiter's knee.
func MetadataGainLinear(meta LoudnessMeta, targetLUFS, maxBoostDB, maxCutDB float64) float64 {
	if !meta.Valid {
		return 1
	}
	g := dbToLinear(clamp(targetLUFS-meta.LUFS, -maxCutDB, maxBoostDB))
	if meta.Peak > 0 && g*meta.Peak > LoudnessLimiterCeiling {
		g = LoudnessLimiterCeiling / meta.Peak
	}
	return g
}

// MeasureLUFSInterleaved measures the integrated loudness (BS.1770-4, with its
// absolute and relative gates) and the sample peak of interleaved PCM. ok is
// false for no audio, an unsupported layout, or audio below the silence gate.
func MeasureLUFSInterleaved(pcm []float32, sampleRate float64, channels int) (lufs float64, peak float64, ok bool) {
	if sampleRate <= 0 || channels < 1 || channels > loudnessMaxChannels {
		return 0, 0, false
	}
	frames := len(pcm) / channels
	if frames == 0 {
		return 0, 0, false
	}
	var f kWeightFilter
	f.init(sampleRate)

	// Energy per 100 ms step; a gating block is four steps (400 ms, 75% overlap).
	step := max(1, int(math.Round(sampleRate/10)))
	steps := make([]float64, 0, frames/step+1)
	var sum float64
	n := 0
	for i := range frames {
		for c := range channels {
			v := pcm[i*channels+c]
			peak = max(peak, math.Abs(float64(v)))
			y := f.process(c, float64(v))
			sum += y * y
		}
		if n++; n == step {
			steps = append(steps, sum)
			sum, n = 0, 0
		}
	}
	var blocks []float64 // mean square per block, summed over channels
	if len(steps) < 4 {
		// Shorter than one gating block: measure all of it as one.
		for _, s := range steps {
			sum += s
		}
		blocks = append(blocks, sum/float64(frames))
	} else {
		for i := 0; i+4 <= len(steps); i++ {
			blocks = append(blocks, (steps[i]+steps[i+1]+steps[i+2]+steps[i+3])/float64(4*step))
		}
	}
	gated := func(threshold float64) float64 {
		var s float64
		var k int
		for _, b := range blocks {
			if b > 0 && msToLUFS(b) > threshold {
				s += b
				k++
			}
		}
		if k == 0 {
			return math.Inf(-1)
		}
		return msToLUFS(s / float64(k))
	}
	lufs = gated(-70)
	if !math.IsInf(lufs, -1) {
		lufs = gated(lufs - 10)
	}
	if lufs < LoudnessSilenceGateDBFS {
		return 0, peak, false
	}
	return lufs, peak, true
}

// LoudnessProcessor levels float32 PCM in place toward LoudnessTargetLUFS. Its
// Process methods are safe to call from a real-time audio thread: they neither
// allocate nor block. One processor serves one stream, from one thread.
type LoudnessProcessor struct {
	sampleRate     float64
	filter         kWeightFilter
	gainDB         float64
	energy         float64 // smoothed K-weighted mean square, summed over channels
	primed         bool    // energy holds a measurement
	agcPeak        float64 // slow full-band peak envelope capping AGC boost
	peakEnv        float64 // fast-attack, hold-then-release full-band peak envelope
	peakHold       int     // remaining hold frames before peakEnv releases
	peakHoldFrames int     // hold duration in frames for sampleRate
	peakReleaseMul float64 // per-frame decay multiplier for peakEnv
	boost          float64 // BoostInterleaved's gain at the end of the last block; 0 before one
}

func NewLoudnessProcessor() *LoudnessProcessor {
	p := &LoudnessProcessor{}
	p.Reset(48000, 2, LoudnessMeta{})
	return p
}

// Reset readies p for a new stream, starting at the gain meta calls for.
func (p *LoudnessProcessor) Reset(sampleRate float64, channels int, meta LoudnessMeta) {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	p.sampleRate = sampleRate
	p.filter.init(sampleRate)
	p.gainDB = linearToDB(MetadataGainLinear(meta, LoudnessTargetLUFS, LoudnessPCMMaxBoostDB, LoudnessPCMMaxCutDB))
	p.energy, p.primed = 0, false
	p.agcPeak = 0
	if meta.Valid && meta.Peak > 0 && !math.IsInf(meta.Peak, 0) {
		p.agcPeak = meta.Peak
	}
	p.peakEnv, p.peakHold = 0, 0
	p.peakHoldFrames = max(1, int(math.Round(sampleRate*loudnessPeakHold)))
	p.peakReleaseMul = math.Exp(-1 / (sampleRate * loudnessPeakRelease))
	p.boost = 0
}

// BoostInterleaved multiplies frames frames of interleaved PCM in place by
// boost, up to MaxVolumeBoost, its gain moving there from the last block's
// across this one, under the levelling's peak limiter: the volume above 1
// that AVPlayer's own cannot give (#778). It does no levelling.
func (p *LoudnessProcessor) BoostInterleaved(pcm []float32, frames, channels int, boost float64) {
	if channels <= 0 {
		return
	}
	frames = min(frames, len(pcm)/channels)
	boost = clamp(boost, 0, MaxVolumeBoost)
	if frames <= 0 || math.IsNaN(boost) {
		return
	}
	from := p.boostFrom(boost)
	step := (boost - from) / float64(frames)
	for i := range frames {
		base := i * channels
		var rawPeak float64
		for c := range channels {
			rawPeak = max(rawPeak, math.Abs(finitePCM(pcm[base+c])))
		}
		g := p.frameGain(rawPeak, from+step*float64(i+1), false)
		for c := range channels {
			k := base + c
			pcm[k] = float32(softLimit(finitePCM(pcm[k]) * g))
		}
	}
	p.boost = boost
}

// BoostNonInterleaved is BoostInterleaved for a slice per channel, as an
// AVPlayer tap hands its audio (#922).
func (p *LoudnessProcessor) BoostNonInterleaved(chans [][]float32, frames int, boost float64) {
	for _, ch := range chans {
		frames = min(frames, len(ch))
	}
	boost = clamp(boost, 0, MaxVolumeBoost)
	if frames <= 0 || len(chans) == 0 || math.IsNaN(boost) {
		return
	}
	from := p.boostFrom(boost)
	step := (boost - from) / float64(frames)
	for i := range frames {
		var rawPeak float64
		for _, ch := range chans {
			rawPeak = max(rawPeak, math.Abs(finitePCM(ch[i])))
		}
		g := p.frameGain(rawPeak, from+step*float64(i+1), false)
		for _, ch := range chans {
			ch[i] = float32(softLimit(finitePCM(ch[i]) * g))
		}
	}
	p.boost = boost
}

// boostFrom is the gain the last block ended at, or boost before any.
func (p *LoudnessProcessor) boostFrom(boost float64) float64 {
	if p.boost == 0 {
		return boost
	}
	return p.boost
}

// Boosting reports whether the last block was boosted over 1, so a caller
// that stops at 1 still ramps down to it first.
func (p *LoudnessProcessor) Boosting() bool { return p.boost > 1 }

// CurrentGain is the linear gain applied at the end of the last block.
func (p *LoudnessProcessor) CurrentGain() float64 {
	g := dbToLinear(p.gainDB)
	if p.peakEnv*g > LoudnessLimiterCeiling {
		return LoudnessLimiterCeiling / p.peakEnv
	}
	return g
}

func finitePCM(v float32) float64 {
	if v >= -1e6 && v <= 1e6 {
		return float64(v)
	}
	return 0
}

// ProcessNonInterleaved levels frames samples of each channel slice in place.
func (p *LoudnessProcessor) ProcessNonInterleaved(chans [][]float32, frames int) {
	for _, ch := range chans {
		frames = min(frames, len(ch))
	}
	if frames <= 0 || len(chans) == 0 {
		return
	}
	measured := min(len(chans), loudnessMaxChannels)
	var ms, blockPeak float64
	for c, ch := range chans[:measured] {
		var sum float64
		for _, v := range ch[:frames] {
			fv := finitePCM(v)
			blockPeak = max(blockPeak, math.Abs(fv))
			y := p.filter.process(c, fv)
			sum += y * y
		}
		ms += sum / float64(frames)
	}
	for _, ch := range chans[measured:] {
		for _, v := range ch[:frames] {
			blockPeak = max(blockPeak, math.Abs(finitePCM(v)))
		}
	}
	from, to, silent := p.advance(ms, blockPeak, frames)
	step := (to - from) / float64(frames)
	var gEnd float64
	for i := range frames {
		var rawPeak float64
		for _, ch := range chans {
			rawPeak = max(rawPeak, math.Abs(finitePCM(ch[i])))
		}
		g := p.frameGain(rawPeak, from+step*float64(i+1), silent)
		gEnd = g
		for _, ch := range chans {
			ch[i] = float32(softLimit(finitePCM(ch[i]) * g))
		}
	}
	p.syncGainAfterLimit(gEnd, to)
}

// ProcessInterleaved levels frames frames of interleaved PCM in place.
func (p *LoudnessProcessor) ProcessInterleaved(pcm []float32, frames, channels int) {
	if channels <= 0 {
		return
	}
	frames = min(frames, len(pcm)/channels)
	if frames <= 0 {
		return
	}
	measured := min(channels, loudnessMaxChannels)
	var sum, blockPeak float64
	for i := range frames {
		base := i * channels
		for c := range measured {
			fv := finitePCM(pcm[base+c])
			blockPeak = max(blockPeak, math.Abs(fv))
			y := p.filter.process(c, fv)
			sum += y * y
		}
		for c := measured; c < channels; c++ {
			blockPeak = max(blockPeak, math.Abs(finitePCM(pcm[base+c])))
		}
	}
	from, to, silent := p.advance(sum/float64(frames), blockPeak, frames)
	step := (to - from) / float64(frames)
	var gEnd float64
	for i := range frames {
		base := i * channels
		var rawPeak float64
		for c := range channels {
			rawPeak = max(rawPeak, math.Abs(finitePCM(pcm[base+c])))
		}
		g := p.frameGain(rawPeak, from+step*float64(i+1), silent)
		gEnd = g
		for c := range channels {
			k := base + c
			pcm[k] = float32(softLimit(finitePCM(pcm[k]) * g))
		}
	}
	p.syncGainAfterLimit(gEnd, to)
}

// advance takes one block's K-weighted mean square and unweighted peak and
// moves the AGC gain, returning the linear gain before and after the block.
func (p *LoudnessProcessor) advance(ms, blockPeak float64, frames int) (from, to float64, silent bool) {
	from = dbToLinear(p.gainDB)
	if ms <= 0 || msToLUFS(ms) < LoudnessSilenceGateDBFS {
		return from, from, true // silence: hold, so the noise floor is never raised
	}
	dt := float64(frames) / p.sampleRate
	if p.primed {
		p.energy += (ms - p.energy) * (1 - math.Exp(-dt/loudnessEnergyTau))
	} else {
		p.energy, p.primed = ms, true
	}
	if blockPeak >= p.agcPeak {
		p.agcPeak = blockPeak
	} else {
		p.agcPeak *= math.Exp(-dt / loudnessAGCPeakRelease)
		if blockPeak > p.agcPeak {
			p.agcPeak = blockPeak
		}
	}
	want := clamp(LoudnessTargetLUFS-msToLUFS(p.energy), -LoudnessPCMMaxCutDB, LoudnessPCMMaxBoostDB)
	if p.agcPeak > 0 {
		headroomDB := linearToDB(LoudnessLimiterCeiling / p.agcPeak)
		want = min(want, max(headroomDB, -LoudnessPCMMaxCutDB))
	}
	p.gainDB = smoothDB(p.gainDB, want, dt, loudnessAttack, loudnessRelease)
	return from, dbToLinear(p.gainDB), false
}

// frameGain bounds agcGain using a stereo-linked peak-hold envelope so
// full-band bass crests are scaled linearly rather than waveshaped.
func (p *LoudnessProcessor) frameGain(rawPeak, agcGain float64, silent bool) float64 {
	if rawPeak >= p.peakEnv {
		p.peakEnv = rawPeak
		p.peakHold = p.peakHoldFrames
	} else if p.peakHold > 0 {
		p.peakHold--
	} else if !silent {
		p.peakEnv *= p.peakReleaseMul
		if p.peakEnv < 1e-12 {
			p.peakEnv = 0
		}
	}
	if p.peakEnv*agcGain > LoudnessLimiterCeiling {
		return LoudnessLimiterCeiling / p.peakEnv
	}
	return agcGain
}

// syncGainAfterLimit pulls gainDB down to the gain actually applied when the
// peak limiter engaged, avoiding AGC windup and block-boundary steps.
func (p *LoudnessProcessor) syncGainAfterLimit(gEnd, to float64) {
	if gEnd < to && gEnd > 0 {
		p.gainDB = max(linearToDB(gEnd), -LoudnessPCMMaxCutDB)
	}
}

// softLimit passes samples up to LoudnessLimiterCeiling untouched and bends
// louder ones smoothly toward loudnessLimiterMax, which they never reach.
func softLimit(y float64) float64 {
	a := math.Abs(y)
	if a <= LoudnessLimiterCeiling {
		return y
	}
	const knee = loudnessLimiterMax - LoudnessLimiterCeiling
	return math.Copysign(LoudnessLimiterCeiling+knee*math.Tanh((a-LoudnessLimiterCeiling)/knee), y)
}

// ScalarLeveler levels a stream through a [0, 1] volume control. Its gain is
// the factor to multiply the user's volume by. It is safe for concurrent use.
type ScalarLeveler struct {
	mu     sync.Mutex
	gainDB float64
}

func NewScalarLeveler(meta LoudnessMeta) *ScalarLeveler {
	s := &ScalarLeveler{}
	s.Reset(meta)
	return s
}

// Reset starts a new stream at the gain meta calls for, or at the nominal
// headroom when meta is not valid.
func (s *ScalarLeveler) Reset(meta LoudnessMeta) {
	g := -LoudnessScalarHeadroomDB
	if meta.Valid {
		g = scalarGainDB(meta.LUFS)
	}
	s.mu.Lock()
	s.gainDB = g
	s.mu.Unlock()
}

// SetMeta adopts metadata that arrived after the stream started: a valid
// measurement of the whole stream outranks what has been observed so far.
func (s *ScalarLeveler) SetMeta(meta LoudnessMeta) {
	if meta.Valid {
		s.Reset(meta)
	}
}

// ObserveLUFS moves the gain toward what a stream measured at lufs over the
// last dt needs. Silence leaves it where it is.
func (s *ScalarLeveler) ObserveLUFS(lufs float64, dt time.Duration) float64 {
	if math.IsNaN(lufs) || lufs < LoudnessSilenceGateDBFS {
		return s.Gain()
	}
	return s.observe(scalarGainDB(lufs), dt, loudnessAttack, loudnessRelease)
}

// ObservePeak moves the gain from the stream's peak before any volume over the
// last dt, for players that can only meter peaks. Silence leaves it as is.
func (s *ScalarLeveler) ObservePeak(preGainPeak float64, dt time.Duration) float64 {
	if math.IsNaN(preGainPeak) || preGainPeak < scalarPeakGate {
		return s.Gain()
	}
	return s.observe(scalarGainDB(linearToDB(preGainPeak)-scalarCrestDB), dt, scalarPeakAttack, scalarPeakRelease)
}

func (s *ScalarLeveler) observe(want float64, dt time.Duration, attack, release float64) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gainDB = smoothDB(s.gainDB, want, dt.Seconds(), attack, release)
	return dbToLinear(s.gainDB)
}

func (s *ScalarLeveler) Gain() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return dbToLinear(s.gainDB)
}

// EffectiveVolume is the volume to hand the player for the user's volume.
// When levelling is disabled, userVol may exceed 1.0 up to MaxVolumeGain for
// backends that support software gain (splitAudio / GStreamer volume).
func (s *ScalarLeveler) EffectiveVolume(userVol float64, enabled bool) float64 {
	if !enabled {
		return clamp(userVol, 0, MaxVolumeGain)
	}
	return clamp(userVol*s.Gain(), 0, 1)
}

// scalarGainDB is the scalar gain, in dB, for a stream at lufs.
func scalarGainDB(lufs float64) float64 {
	return clamp(LoudnessTargetLUFS-lufs-LoudnessScalarHeadroomDB, linearToDB(scalarMinGain), 0)
}

// kWeightFilter is the BS.1770-4 K-weighting: a high shelf for the head's
// acoustic effect, then the RLB high-pass, with state for each channel.
type kWeightFilter struct {
	shelf, highpass biquad
	state           [loudnessMaxChannels][2]biquadState
}

type biquad struct{ b0, b1, b2, a1, a2 float64 }

type biquadState struct{ s1, s2 float64 } // transposed direct form II

// init designs both stages for sampleRate with the bilinear transform; at
// 48 kHz they match the coefficients in BS.1770-4 Tables 1 and 2.
func (f *kWeightFilter) init(sampleRate float64) {
	const (
		shelfF0   = 1681.974450955533
		shelfGain = 3.999843853973347 // dB
		shelfQ    = 0.7071752369554196
		hpF0      = 38.13547087602444
		hpQ       = 0.5003270373238773
	)
	k := math.Tan(math.Pi * shelfF0 / sampleRate)
	vh := math.Pow(10, shelfGain/20)
	vb := math.Pow(vh, 0.4996667741545416)
	a0 := 1 + k/shelfQ + k*k
	f.shelf = biquad{
		b0: (vh + vb*k/shelfQ + k*k) / a0,
		b1: 2 * (k*k - vh) / a0,
		b2: (vh - vb*k/shelfQ + k*k) / a0,
		a1: 2 * (k*k - 1) / a0,
		a2: (1 - k/shelfQ + k*k) / a0,
	}
	k = math.Tan(math.Pi * hpF0 / sampleRate)
	a0 = 1 + k/hpQ + k*k
	f.highpass = biquad{
		b0: 1, b1: -2, b2: 1,
		a1: 2 * (k*k - 1) / a0,
		a2: (1 - k/hpQ + k*k) / a0,
	}
	f.state = [loudnessMaxChannels][2]biquadState{}
}

func (f *kWeightFilter) process(ch int, x float64) float64 {
	st := &f.state[ch]
	return f.highpass.process(&st[1], f.shelf.process(&st[0], x))
}

func (q *biquad) process(s *biquadState, x float64) float64 {
	y := q.b0*x + s.s1
	s.s1 = q.b1*x - q.a1*y + s.s2
	s.s2 = q.b2*x - q.a2*y
	return y
}

// smoothDB moves cur toward want over dt seconds, with the attack time
// constant when the gain falls and the release one when it rises.
func smoothDB(cur, want, dt, attack, release float64) float64 {
	if dt <= 0 {
		return cur
	}
	tau := release
	if want < cur {
		tau = attack
	}
	return cur + (want-cur)*(1-math.Exp(-dt/tau))
}

func msToLUFS(ms float64) float64 { return -0.691 + 10*math.Log10(ms) }

func dbToLinear(db float64) float64 { return math.Pow(10, db/20) }

func linearToDB(g float64) float64 { return 20 * math.Log10(g) }

func clamp(v, lo, hi float64) float64 { return min(max(v, lo), hi) }
