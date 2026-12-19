package media

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testRate = 48000

// sine is a stereo 1 kHz sine at amp; at 1 kHz K-weighting cancels BS.1770's
// -0.691 offset, so a stereo sine at amp measures 20*log10(amp) LUFS.
func sine(amp float64, frames, start int) [][]float32 {
	l, r := make([]float32, frames), make([]float32, frames)
	for i := range frames {
		v := float32(amp * math.Sin(2*math.Pi*1000*float64(start+i)/testRate))
		l[i], r[i] = v, v
	}
	return [][]float32{l, r}
}

// play feeds chans through p in 10 ms render blocks.
func play(p *LoudnessProcessor, chans [][]float32) {
	const block = testRate / 100
	for i := 0; i < len(chans[0]); i += block {
		end := min(i+block, len(chans[0]))
		p.ProcessNonInterleaved([][]float32{chans[0][i:end], chans[1][i:end]}, end-i)
	}
}

func interleave(chans [][]float32) []float32 {
	out := make([]float32, 0, len(chans)*len(chans[0]))
	for i := range chans[0] {
		for _, ch := range chans {
			out = append(out, ch[i])
		}
	}
	return out
}

func lufsOf(t *testing.T, chans [][]float32) float64 {
	t.Helper()
	l, _, ok := MeasureLUFSInterleaved(interleave(chans), testRate, len(chans))
	if !ok {
		t.Fatal("no loudness measured")
	}
	return l
}

func peakOf(chans [][]float32) float64 {
	var p float64
	for _, ch := range chans {
		for _, v := range ch {
			p = max(p, math.Abs(float64(v)))
		}
	}
	return p
}

func tail(chans [][]float32, frames int) [][]float32 {
	n := len(chans[0])
	return [][]float32{chans[0][n-frames:], chans[1][n-frames:]}
}

func TestLoudnessKWeightCoefficients48k(t *testing.T) {
	t.Parallel()
	var f kWeightFilter
	f.init(48000)
	// ITU-R BS.1770-4 Table 1 (pre-filter) and Table 2 (RLB filter).
	want := []float64{1.53512485958697, -2.69169618940638, 1.19839281085285, -1.69065929318241, 0.73248077421585,
		1, -2, 1, -1.99004745483398, 0.99007225036621}
	got := []float64{f.shelf.b0, f.shelf.b1, f.shelf.b2, f.shelf.a1, f.shelf.a2,
		f.highpass.b0, f.highpass.b1, f.highpass.b2, f.highpass.a1, f.highpass.a2}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-8 {
			t.Errorf("coefficient %d = %.14f, want %.14f", i, got[i], want[i])
		}
	}
}

func TestLoudnessLoudConverges(t *testing.T) {
	t.Parallel()
	p := NewLoudnessProcessor()
	p.Reset(testRate, 2, LoudnessMeta{})
	s := sine(dbToLinear(-6), testRate/2, 0)
	play(p, s)
	got := lufsOf(t, tail(s, testRate/10))
	t.Logf("-6 LUFS in, after 500 ms: %.2f LUFS out, gain %.2f dB", got, linearToDB(p.CurrentGain()))
	if math.Abs(got-LoudnessTargetLUFS) > 1.5 {
		t.Fatalf("output %.2f LUFS after 500 ms, want %.1f ± 1.5", got, LoudnessTargetLUFS)
	}
}

func TestLoudnessQuietBoosts(t *testing.T) {
	t.Parallel()
	p := NewLoudnessProcessor()
	p.Reset(testRate, 2, LoudnessMeta{})
	s := sine(dbToLinear(-26), 3*testRate, 0)
	play(p, s)
	t.Logf("-26 LUFS in, after 3 s: gain %.3f, peak %.3f, last 100 ms %.2f LUFS", p.CurrentGain(), peakOf(s), lufsOf(t, tail(s, testRate/10)))
	if p.CurrentGain() <= 1.5 {
		t.Fatalf("gain %.3f, want > 1.5", p.CurrentGain())
	}
	if peakOf(s) > 0.99 {
		t.Fatalf("peak %.3f, want <= 0.99", peakOf(s))
	}
}

func TestLoudnessBlastIsLimitedAndCut(t *testing.T) {
	t.Parallel()
	p := NewLoudnessProcessor()
	p.Reset(testRate, 2, LoudnessMeta{})
	play(p, sine(dbToLinear(-16), testRate, 0))
	before := p.CurrentGain()

	// Start the blast on a crest: 1.26 before any gain.
	blast := sine(dbToLinear(-16+18), testRate/5, testRate+12)
	first := [][]float32{blast[0][:1], blast[1][:1]}
	p.ProcessNonInterleaved(first, 1)
	if v := math.Abs(float64(first[0][0])); v >= 0.99 {
		t.Fatalf("first blast sample %.4f, want < 0.99", v)
	}
	play(p, [][]float32{blast[0][1:], blast[1][1:]})
	cut := linearToDB(p.CurrentGain() / before)
	t.Logf("+18 dB blast: peak %.4f, gain %.2f dB after 200 ms", peakOf(blast), cut)
	if peakOf(blast) >= 0.99 {
		t.Fatalf("blast peak %.4f, want < 0.99", peakOf(blast))
	}
	if cut > -6 {
		t.Fatalf("gain moved %.2f dB in 200 ms of blast, want at least 6 dB down", cut)
	}
}

func TestLoudnessSilenceHoldsGain(t *testing.T) {
	t.Parallel()
	p := NewLoudnessProcessor()
	p.Reset(testRate, 2, LoudnessMeta{})
	play(p, sine(dbToLinear(-6), testRate, 0))
	held := p.CurrentGain()

	rng := rand.New(rand.NewPCG(1, 2))
	amp := dbToLinear(-65) * math.Sqrt(3) // uniform noise with -65 dBFS RMS
	noise := [][]float32{make([]float32, 5*testRate), make([]float32, 5*testRate)}
	for _, ch := range noise {
		for i := range ch {
			ch[i] = float32(amp * (2*rng.Float64() - 1))
		}
	}
	// The first block still holds the K-filter's tail of the sine.
	play(p, [][]float32{noise[0][:testRate/100], noise[1][:testRate/100]})
	settled := p.CurrentGain()
	play(p, [][]float32{noise[0][testRate/100:], noise[1][testRate/100:]})
	t.Logf("gain %.6f after the sine, %.6f after its tail, %.6f after 5 s of silence", held, settled, p.CurrentGain())
	if p.CurrentGain() != settled {
		t.Fatalf("gain drifted from %.6f to %.6f over 5 s of silence", settled, p.CurrentGain())
	}
}

func TestLoudnessProcessDoesNotAllocate(t *testing.T) {
	p := NewLoudnessProcessor()
	p.Reset(testRate, 2, NewLoudnessMeta(-10, 0.9))
	s := sine(0.9, 4096, 0)
	if n := testing.AllocsPerRun(100, func() { p.ProcessNonInterleaved(s, 4096) }); n != 0 {
		t.Fatalf("ProcessNonInterleaved allocates %v times per call", n)
	}
	pcm := interleave(s)
	if n := testing.AllocsPerRun(100, func() { p.ProcessInterleaved(pcm, 4096, 2) }); n != 0 {
		t.Fatalf("ProcessInterleaved allocates %v times per call", n)
	}
}

func TestMeasureLUFSInterleaved(t *testing.T) {
	t.Parallel()
	for _, dbfs := range []float64{0, -16} {
		got, peak, ok := MeasureLUFSInterleaved(interleave(sine(dbToLinear(dbfs), 3*testRate, 0)), testRate, 2)
		t.Logf("%g dBFS stereo 1 kHz sine: %.3f LUFS, peak %.4f", dbfs, got, peak)
		if !ok || math.Abs(got-dbfs) > 0.5 {
			t.Errorf("%g dBFS sine measured %.3f LUFS (ok=%v), want %g ± 0.5", dbfs, got, ok, dbfs)
		}
	}
	if _, _, ok := MeasureLUFSInterleaved(nil, testRate, 2); ok {
		t.Error("empty input measured")
	}
	if _, _, ok := MeasureLUFSInterleaved(interleave(sine(dbToLinear(-60), testRate, 0)), testRate, 2); ok {
		t.Error("audio below the silence gate measured")
	}
}

func TestScalarLeveler(t *testing.T) {
	t.Parallel()
	nominal := dbToLinear(-LoudnessScalarHeadroomDB)
	s := NewScalarLeveler(LoudnessMeta{})
	for _, v := range []float64{0, 0.137, 0.5, 1, 1.5, 2.5, MaxVolumeGain} {
		if got := s.EffectiveVolume(v, false); got != v {
			t.Errorf("disabled EffectiveVolume(%v) = %v", v, got)
		}
	}
	if got := s.EffectiveVolume(MaxVolumeGain+1, false); got != MaxVolumeGain {
		t.Errorf("disabled EffectiveVolume(>max) = %v, want %v", got, MaxVolumeGain)
	}
	if got := s.EffectiveVolume(1, true); math.Abs(got-nominal) > 1e-9 {
		t.Errorf("no metadata: volume %v, want nominal %v", got, nominal)
	}
	// When levelling is enabled without metadata, volume stays at full scale
	// (no static headroom cut) and clamps cleanly at 1.0 for boost values > 1.
	if got := s.EffectiveVolume(2.0, true); got < 0.99 || got > 1.0 {
		t.Errorf("no metadata at 200%%: volume %v, want near 1.0", got)
	}

	loud := NewScalarLeveler(NewLoudnessMeta(-7.5, 1.0)).Gain()
	quiet := NewScalarLeveler(NewLoudnessMeta(-22, 0.3)).Gain()
	t.Logf("seeded gain: -7.5 LUFS %.3f, -22 LUFS %.3f, nominal %.3f", loud, quiet, nominal)
	if want := nominal * dbToLinear(LoudnessTargetLUFS+7.5); math.Abs(loud-want) > 1e-9 {
		t.Errorf("-7.5 LUFS seeded gain %.3f, want %.3f", loud, want)
	}
	if quiet < nominal || quiet > 1 {
		t.Errorf("-22 LUFS seeded gain %.3f, want in [%.3f, 1]", quiet, nominal)
	}

	tick := 50 * time.Millisecond
	l := NewScalarLeveler(NewLoudnessMeta(LoudnessTargetLUFS, 0))
	for range 5 { // 250 ms of a -4 LUFS blast, which wants 10 dB less
		l.ObserveLUFS(-4, tick)
	}
	if cut := linearToDB(l.Gain() / nominal); cut > -7 {
		t.Errorf("ObserveLUFS: 250 ms of a 10 dB blast cut %.2f dB, want at least 7", cut)
	}
	held := l.Gain()
	for range 100 {
		l.ObserveLUFS(-65, tick)
	}
	if l.Gain() != held {
		t.Errorf("ObserveLUFS: silence moved gain %v → %v", held, l.Gain())
	}

	pk := NewScalarLeveler(NewLoudnessMeta(LoudnessTargetLUFS, 0))
	for range 6 { // 300 ms of full-scale peaks read as a -12 LUFS stream
		pk.ObservePeak(1.0, tick)
	}
	wantPeakDB := scalarGainDB(-scalarCrestDB)
	if got := linearToDB(pk.Gain()); math.Abs(got-wantPeakDB) > 0.5 {
		t.Errorf("ObservePeak: gain %.2f dB after 300 ms of full-scale peaks, want %.1f ± 0.5", got, wantPeakDB)
	}
	held = pk.Gain()
	for range 100 {
		pk.ObservePeak(0.001, tick)
	}
	if pk.Gain() != held {
		t.Errorf("ObservePeak: silence moved gain %v → %v", held, pk.Gain())
	}
}

// Regression for #464: enabling 音量均衡 on Windows (ScalarLeveler) must not
// crush normal -14 LUFS, quiet, or unmeasured desktop streams, and toggling it
// off must not cause a jarring volume jump on normal content.
func TestLoudnessNormDoesNotCrushNormalDesktopAudio(t *testing.T) {
	t.Parallel()
	const userVol = 0.8

	for _, tc := range []struct {
		name string
		meta LoudnessMeta
	}{
		{"unmeasured", LoudnessMeta{}},
		{"standard_-14_LUFS", NewLoudnessMeta(-14.0, 0.9)},
		{"moderate_-16_LUFS", NewLoudnessMeta(-16.0, 0.8)},
		{"quiet_-22_LUFS", NewLoudnessMeta(-22.0, 0.4)},
	} {
		s := NewScalarLeveler(tc.meta)
		off := s.EffectiveVolume(userVol, false)
		on := s.EffectiveVolume(userVol, true)
		if math.Abs(on-off) > 1e-9 {
			t.Errorf("%s: EffectiveVolume(on)=%.4f vs off=%.4f (%.2f dB drop), want 0 dB drop", tc.name, on, off, linearToDB(on/off))
		}
	}

	// Loud -6 LUFS streams are still attenuated cleanly down to -14 LUFS (-8 dB).
	loud := NewScalarLeveler(NewLoudnessMeta(-6.0, 1.0))
	gotDB := linearToDB(loud.EffectiveVolume(userVol, true) / userVol)
	if math.Abs(gotDB-(-8.0)) > 0.1 {
		t.Errorf("loud -6 LUFS stream gain = %+.2f dB, want -8.0 dB", gotDB)
	}

	// Normal speech/video peaking at -2 dBFS (~ -14 LUFS) stays at full volume under WASAPI peak metering.
	metered := NewScalarLeveler(LoudnessMeta{})
	for range 60 {
		metered.ObservePeak(dbToLinear(-2.0), 50*time.Millisecond)
	}
	if got := metered.EffectiveVolume(userVol, true); math.Abs(got-userVol) > 0.02 {
		t.Errorf("metered -2 dBFS stream volume = %.4f, want ~%.4f", got, userVol)
	}
}

// TestLoudnessEBUR128Live renders a loud and a quiet programme through the
// processor and has ffmpeg's EBU R128 meter judge both input and output.
func TestLoudnessEBUR128Live(t *testing.T) {
	t.Parallel()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		dbfs float64
	}{{"loud", -6}, {"quiet", -24}} {
		// 20 s of 1 kHz with a slow ±3 dB swell, so the level keeps moving.
		frames := 20 * testRate
		in := [][]float32{make([]float32, frames), make([]float32, frames)}
		for i := range frames {
			ts := float64(i) / testRate
			v := float32(dbToLinear(c.dbfs+3*math.Sin(2*math.Pi*0.5*ts)) * math.Sin(2*math.Pi*1000*ts))
			in[0][i], in[1][i] = v, v
		}
		ownIn, _, _ := MeasureLUFSInterleaved(interleave(in), testRate, 2)
		inPath := filepath.Join(dir, c.name+"-in.wav")
		writeFloatWAV(t, inPath, interleave(in))

		p := NewLoudnessProcessor()
		p.Reset(testRate, 2, LoudnessMeta{})
		play(p, in)
		outPath := filepath.Join(dir, c.name+"-out.wav")
		writeFloatWAV(t, outPath, interleave(in))

		inI, inTP := ebur128(t, ffmpeg, inPath)
		outI, outTP := ebur128(t, ffmpeg, outPath)
		t.Logf("%s: in  I %.1f LUFS (ours %.2f) TP %.1f dBTP; out I %.1f LUFS TP %.1f dBTP", c.name, inI, ownIn, inTP, outI, outTP)
		if math.Abs(ownIn-inI) > 0.5 {
			t.Errorf("%s: MeasureLUFSInterleaved %.2f, ffmpeg %.1f", c.name, ownIn, inI)
		}
		if math.Abs(outI-LoudnessTargetLUFS) > 2 {
			t.Errorf("%s: output %.1f LUFS, want %.0f ± 2", c.name, outI, LoudnessTargetLUFS)
		}
		if outTP > -0.5 {
			t.Errorf("%s: output true peak %.1f dBTP, want <= -0.5", c.name, outTP)
		}
	}
}

var (
	ebuI  = regexp.MustCompile(`I:\s+(-?[\d.]+) LUFS`)
	ebuTP = regexp.MustCompile(`True peak:\s+Peak:\s+(-?[\d.]+|-inf) dBFS`)
)

func ebur128(t *testing.T, ffmpeg, path string) (integrated, truePeak float64) {
	t.Helper()
	out, err := exec.Command(ffmpeg, "-hide_banner", "-nostats", "-i", path, "-af", "ebur128=peak=true", "-f", "null", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
	_, summary, ok := strings.Cut(string(out), "Summary:")
	i, tp := ebuI.FindStringSubmatch(summary), ebuTP.FindStringSubmatch(summary)
	if !ok || i == nil || tp == nil {
		t.Fatalf("no ebur128 summary in:\n%s", out)
	}
	integrated, _ = strconv.ParseFloat(i[1], 64)
	truePeak, _ = strconv.ParseFloat(tp[1], 64)
	return integrated, truePeak
}

// writeFloatWAV writes 48 kHz stereo float32 PCM as a WAVE_FORMAT_IEEE_FLOAT file.
func writeFloatWAV(t *testing.T, path string, pcm []float32) {
	t.Helper()
	const channels = 2
	data := uint32(len(pcm) * 4)
	b := make([]byte, 0, 44+data)
	b = append(b, "RIFF"...)
	b = binary.LittleEndian.AppendUint32(b, 36+data)
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, 3) // IEEE float
	b = binary.LittleEndian.AppendUint16(b, channels)
	b = binary.LittleEndian.AppendUint32(b, testRate)
	b = binary.LittleEndian.AppendUint32(b, testRate*channels*4)
	b = binary.LittleEndian.AppendUint16(b, channels*4)
	b = binary.LittleEndian.AppendUint16(b, 32)
	b = append(b, "data"...)
	b = binary.LittleEndian.AppendUint32(b, data)
	for _, v := range pcm {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkLoudnessProcess(b *testing.B) {
	p := NewLoudnessProcessor()
	p.Reset(testRate, 2, LoudnessMeta{})
	src := sine(dbToLinear(-6), 4096, 0)
	s := [][]float32{make([]float32, 4096), make([]float32, 4096)}
	b.ReportAllocs()
	for b.Loop() {
		copy(s[0], src[0])
		copy(s[1], src[1])
		p.ProcessNonInterleaved(s, 4096)
	}
}

func TestLoudnessProcessorSurvivesNonFiniteDecoderGlitchOnSeek(t *testing.T) {
	t.Parallel()
	checkFinite := func(name string, buf []float32) {
		t.Helper()
		for i, v := range buf {
			fv := float64(v)
			if math.IsNaN(fv) || math.IsInf(fv, 0) {
				t.Fatalf("%s sample[%d] is non-finite: %v", name, i, v)
			}
		}
	}

	p := NewLoudnessProcessor()
	p.Reset(testRate, 2, LoudnessMeta{})
	before := sine(dbToLinear(-22), testRate/2, 0)
	play(p, before)

	glitch := sine(dbToLinear(-22), 480, testRate/2)
	glitch[0][10] = float32(math.NaN())
	glitch[1][20] = float32(math.Inf(1))
	glitch[0][30] = float32(math.Inf(-1))
	p.ProcessNonInterleaved(glitch, 480)
	checkFinite("non-interleaved glitch L", glitch[0])
	checkFinite("non-interleaved glitch R", glitch[1])

	after := sine(dbToLinear(-22), testRate/2, testRate/2+480)
	play(p, after)
	checkFinite("non-interleaved after L", after[0])
	checkFinite("non-interleaved after R", after[1])
	g := p.CurrentGain()
	if math.IsNaN(g) || math.IsInf(g, 0) || g <= 1.0 {
		t.Fatalf("non-interleaved CurrentGain() = %v, want finite > 1.0", g)
	}
	if pk := peakOf(after); pk <= 0.05 {
		t.Fatalf("non-interleaved output peak = %v, want > 0.05", pk)
	}

	pi := NewLoudnessProcessor()
	pi.Reset(testRate, 2, LoudnessMeta{})
	ibefore := interleave(sine(dbToLinear(-22), testRate/2, 0))
	pi.ProcessInterleaved(ibefore, testRate/2, 2)

	iglitch := interleave(sine(dbToLinear(-22), 480, testRate/2))
	iglitch[14] = float32(math.NaN())
	iglitch[29] = float32(math.Inf(1))
	iglitch[44] = float32(math.Inf(-1))
	pi.ProcessInterleaved(iglitch, 480, 2)
	checkFinite("interleaved glitch", iglitch)

	iafter := interleave(sine(dbToLinear(-22), testRate/2, testRate/2+480))
	pi.ProcessInterleaved(iafter, testRate/2, 2)
	checkFinite("interleaved after", iafter)
	gi := pi.CurrentGain()
	if math.IsNaN(gi) || math.IsInf(gi, 0) || gi <= 1.0 {
		t.Fatalf("interleaved CurrentGain() = %v, want finite > 1.0", gi)
	}
	var ipk float64
	for _, v := range iafter {
		ipk = max(ipk, math.Abs(float64(v)))
	}
	if ipk <= 0.05 {
		t.Fatalf("interleaved output peak = %v, want > 0.05", ipk)
	}
}

// dftAmp returns the peak sinusoidal amplitude of x at frequency freqHz (exact
// when freqHz*len(x)/testRate is an integer).
func dftAmp(x []float32, freqHz float64) float64 {
	var re, im float64
	w := 2 * math.Pi * freqHz / testRate
	for i, v := range x {
		ang := w * float64(i)
		fv := float64(v)
		re += fv * math.Cos(ang)
		im += fv * math.Sin(ang)
	}
	return 2 * math.Hypot(re, im) / float64(len(x))
}

func playBlockSize(p *LoudnessProcessor, chans [][]float32, block int) {
	n := len(chans[0])
	buf := make([][]float32, len(chans))
	for i := 0; i < n; i += block {
		end := min(i+block, n)
		for c := range chans {
			buf[c] = chans[c][i:end]
		}
		p.ProcessNonInterleaved(buf, end-i)
	}
}

func measureBassVoiceDistortion(sig []float32, bassHz, voiceHz float64) (bassFund, bassTHD, voiceFund, voiceIMD float64) {
	bassFund = dftAmp(sig, bassHz)
	var harmSq float64
	for _, k := range []float64{2, 3, 4, 5, 7} {
		a := dftAmp(sig, k*bassHz)
		harmSq += a * a
	}
	if bassFund > 0 {
		bassTHD = math.Sqrt(harmSq) / bassFund
	}
	voiceFund = dftAmp(sig, voiceHz)
	var imdSq float64
	for _, k := range []float64{1, 2, 3, 4} {
		for _, sign := range []float64{-1, 1} {
			a := dftAmp(sig, voiceHz+sign*k*bassHz)
			imdSq += a * a
		}
	}
	if voiceFund > 0 {
		voiceIMD = math.Sqrt(imdSq) / voiceFund
	}
	return bassFund, bassTHD, voiceFund, voiceIMD
}

func TestLoudnessHeavyBassNoClippingDistortion(t *testing.T) {
	t.Parallel()

	t.Run("sustained_subbass_with_voice", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			channels int
			bassHz   float64
		}{
			{"stereo_20Hz", 2, 20.0},
			{"mono_28Hz", 1, 28.0},
		} {
			const voiceHz = 1000.0
			frames := 8 * testRate
			in := make([][]float32, tc.channels)
			for c := range in {
				in[c] = make([]float32, frames)
			}
			for i := range frames {
				ts := float64(i) / testRate
				v := float32(0.82*math.Sin(2*math.Pi*tc.bassHz*ts) + 0.05*math.Sin(2*math.Pi*voiceHz*ts))
				for c := range in {
					in[c][i] = v
				}
			}
			inLUFS, inPeak, _ := MeasureLUFSInterleaved(interleave(in), testRate, tc.channels)
			p := NewLoudnessProcessor()
			p.Reset(testRate, tc.channels, LoudnessMeta{})
			playBlockSize(p, in, 4096)
			w := in[0][frames-testRate:]
			bf, thd, vf, imd := measureBassVoiceDistortion(w, tc.bassHz, voiceHz)
			outPeak := peakOf([][]float32{w})
			t.Logf("[%s] in %.2f LUFS peak %.3f -> gain %+.2f dB, outPeak %.4f, bass %.3f THD %.2f%%, voice %.3f IMD %.2f%%",
				tc.name, inLUFS, inPeak, linearToDB(p.CurrentGain()), outPeak, bf, thd*100, vf, imd*100)
			if outPeak > LoudnessLimiterCeiling+0.005 {
				t.Errorf("[%s] outPeak %.4f exceeds ceiling %.5f", tc.name, outPeak, LoudnessLimiterCeiling)
			}
			if thd > 0.01 || imd > 0.01 {
				t.Errorf("[%s] excessive distortion: THD=%.2f%% IMD=%.2f%% (want <= 1%%)", tc.name, thd*100, imd*100)
			}
		}
	})

	t.Run("pulsed_808_bass_with_voice", func(t *testing.T) {
		// High-crest-factor Douyin BGM: 48 Hz heavy bass bursts (200 ms every 3 s)
		// over continuous -24 LUFS 1 kHz voice, peaking at 0.91.
		const bassHz, voiceHz = 48.0, 1000.0
		period := 3 * testRate   // 3.0 s
		burstLen := testRate / 5 // 200 ms
		frames := 4 * period     // 12 s
		in := [][]float32{make([]float32, frames), make([]float32, frames)}
		for i := range frames {
			ts := float64(i) / testRate
			pos := i % period
			var bass float64
			if pos < burstLen {
				env := 1.0
				fade := testRate / 100
				if pos < fade {
					env = 0.5 * (1 - math.Cos(math.Pi*float64(pos)/float64(fade)))
				} else if pos >= burstLen-fade {
					env = 0.5 * (1 - math.Cos(math.Pi*float64(burstLen-pos)/float64(fade)))
				}
				bass = 0.85 * env * math.Sin(2*math.Pi*bassHz*ts)
			}
			v := float32(bass + 0.06*math.Sin(2*math.Pi*voiceHz*ts))
			in[0][i], in[1][i] = v, v
		}
		inLUFS, inPeak, _ := MeasureLUFSInterleaved(interleave(in), testRate, 2)
		for _, tc := range []struct {
			name string
			meta LoudnessMeta
		}{
			{"no_meta", LoudnessMeta{}},
			{"douyin_meta", NewLoudnessMeta(inLUFS, inPeak)},
		} {
			buf := [][]float32{append([]float32(nil), in[0]...), append([]float32(nil), in[1]...)}
			p := NewLoudnessProcessor()
			p.Reset(testRate, 2, tc.meta)
			playBlockSize(p, buf, 4096)
			// Analyze the flat-top middle of the last bass burst (0.125s = 6 cycles of 48 Hz, 125 cycles of 1000 Hz).
			start := 3*period + testRate/25 // +40 ms into burst
			w := buf[0][start : start+testRate/8]
			bf, thd, vf, imd := measureBassVoiceDistortion(w, bassHz, voiceHz)
			outPeak := peakOf([][]float32{w})
			t.Logf("[%s] in %.2f LUFS peak %.3f -> endGain %+.2f dB, burstPeak %.4f, bass %.3f THD %.2f%%, voice %.3f IMD %.2f%%",
				tc.name, inLUFS, inPeak, linearToDB(p.CurrentGain()), outPeak, bf, thd*100, vf, imd*100)
			if outPeak > LoudnessLimiterCeiling+0.005 {
				t.Errorf("[%s] burstPeak %.4f exceeds ceiling %.5f", tc.name, outPeak, LoudnessLimiterCeiling)
			}
			if thd > 0.02 || imd > 0.03 {
				t.Errorf("[%s] excessive distortion: THD=%.2f%% IMD=%.2f%%", tc.name, thd*100, imd*100)
			}
		}
	})

	t.Run("quiet_to_bass_drop_48Hz", func(t *testing.T) {
		const bassHz, voiceHz = 48.0, 1000.0
		quietFrames := 3 * testRate
		dropFrames := 2 * testRate
		frames := quietFrames + dropFrames
		src := [][]float32{make([]float32, frames), make([]float32, frames)}
		for i := range frames {
			ts := float64(i) / testRate
			v := 0.06 * math.Sin(2*math.Pi*voiceHz*ts)
			if i >= quietFrames {
				v += 0.78 * math.Sin(2*math.Pi*bassHz*ts)
			}
			src[0][i], src[1][i] = float32(v), float32(v)
		}

		// Non-interleaved path (macOS AVPlayer tap).
		ni := [][]float32{append([]float32(nil), src[0]...), append([]float32(nil), src[1]...)}
		pNI := NewLoudnessProcessor()
		pNI.Reset(testRate, 2, LoudnessMeta{})
		playBlockSize(pNI, ni, 4096)

		// Interleaved path (Windows Music / interleaved audio callbacks).
		il := interleave(src)
		pIL := NewLoudnessProcessor()
		pIL.Reset(testRate, 2, LoudnessMeta{})
		for i := 0; i < frames; i += 4096 {
			n := min(4096, frames-i)
			pIL.ProcessInterleaved(il[i*2:(i+n)*2], n, 2)
		}
		ilLeft := make([]float32, frames)
		for i := range frames {
			ilLeft[i] = il[i*2]
		}

		// Analyze 25 ms..150 ms after the bass drop (6000 frames = 0.125s = exact 6 cycles of 48 Hz).
		start := quietFrames + testRate/40
		for _, tc := range []struct {
			name string
			out  []float32
		}{
			{"non_interleaved", ni[0]},
			{"interleaved", ilLeft},
		} {
			w := tc.out[start : start+testRate/8]
			bf, thd, vf, imd := measureBassVoiceDistortion(w, bassHz, voiceHz)
			outPeak := peakOf([][]float32{w})
			t.Logf("[%s] after drop 25..150ms: outPeak %.4f, bass %.3f THD %.2f%%, voice %.3f IMD %.2f%%",
				tc.name, outPeak, bf, thd*100, vf, imd*100)
			if outPeak > LoudnessLimiterCeiling+0.005 {
				t.Errorf("[%s] outPeak %.4f exceeds ceiling %.5f", tc.name, outPeak, LoudnessLimiterCeiling)
			}
			if thd > 0.02 || imd > 0.03 {
				t.Errorf("[%s] excessive post-drop distortion: THD=%.2f%% IMD=%.2f%%", tc.name, thd*100, imd*100)
			}
		}
		// Both paths must behave identically on identical stereo audio.
		for i := range frames {
			if diff := math.Abs(float64(ni[0][i] - ilLeft[i])); diff > 1e-6 {
				t.Fatalf("non-interleaved vs interleaved diverged at frame %d: %v vs %v", i, ni[0][i], ilLeft[i])
			}
		}
	})
}

// #778: a boost over 1 raises a quiet stream by its full gain, keeps a loud
// one under the limiter's ceiling, and moves between boosts without a step.
func TestBoostRaisesQuietAndLimitsLoud(t *testing.T) {
	const rate, frames = 48000, 1024
	interleave := func(amp float64, block int) []float32 {
		pcm := make([]float32, 2*frames)
		for i := range frames {
			v := float32(amp * math.Sin(2*math.Pi*997*float64(block*frames+i)/rate))
			pcm[2*i], pcm[2*i+1] = v, v
		}
		return pcm
	}
	peak := func(pcm []float32) float64 {
		var p float64
		for _, v := range pcm {
			p = max(p, math.Abs(float64(v)))
		}
		return p
	}
	p := NewLoudnessProcessor()
	p.Reset(rate, 2, LoudnessMeta{})
	var quiet float64
	for b := range 50 {
		pcm := interleave(0.1, b)
		p.BoostInterleaved(pcm, frames, 2, 3)
		quiet = peak(pcm)
	}
	if math.Abs(quiet-0.3) > 0.005 {
		t.Fatalf("0.1 boosted 3 times peaks at %.4f, want 0.3", quiet)
	}
	var loud float64
	for b := range 50 {
		pcm := interleave(0.9, b)
		p.BoostInterleaved(pcm, frames, 2, 3)
		loud = max(loud, peak(pcm))
	}
	if loud > loudnessLimiterMax || loud < LoudnessLimiterCeiling-0.01 {
		t.Fatalf("0.9 boosted 3 times peaks at %.4f, want limited near %.3f", loud, LoudnessLimiterCeiling)
	}

	// From 1 to 3 over a block: no sample jumps more than the tone itself moves.
	p.Reset(rate, 2, LoudnessMeta{})
	prev := float32(0)
	for b := range 4 {
		boost := 1.0
		if b >= 2 {
			boost = 3
		}
		pcm := interleave(0.1, b)
		p.BoostInterleaved(pcm, frames, 2, boost)
		for i := 0; i < len(pcm); i += 2 {
			if d := math.Abs(float64(pcm[i] - prev)); d > 0.3*2*math.Pi*997/rate+1e-3 {
				t.Fatalf("block %d frame %d jumps %.4f", b, i/2, d)
			}
			prev = pcm[i]
		}
	}
}
