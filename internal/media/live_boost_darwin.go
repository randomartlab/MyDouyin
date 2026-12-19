//go:build darwin && !ios

package media

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"unsafe"
)

// A live stream's volume over 1 on macOS (#778). AVPlayer's volume stops at
// 1, and it runs no audio tap on HLS, which every proxied live stream is, so
// MyLive's 100–300% did nothing. Once a boost over 1 is asked for, the
// stream's AAC goes through AudioToolbox on its way to the segments: decoded,
// boosted under the levelling's peak limiter, encoded again, each packet at
// the time of the sound it holds, so the picture stays in step. Until then
// it passes untouched. The player's own volume still does 0–1, at once.

const (
	acPrimeInfoProperty   = 0x7072696d // 'prim'
	acEncodeBitRate       = 0x62726174 // 'brat'
	acMaxOutputPacketSize = 0x786f7073 // 'xops'
	acNeedMore            = 0x6d6f7265 // 'more', our own status: no more input for now
	mpeg4ObjectAACLC      = 2

	// boostPreroll is the frames the decoder starts on before the first it
	// boosts, for the overlap that frame's sound is made with.
	boostPreroll = 2
)

// liveBoost is the stage between a live stream's frames and its cutter.
type liveBoost struct {
	next   liveCutter
	p      *flvPlan
	codec  *boostCodec // nil while the sound passes untouched
	recent []flvFrame  // the latest frames passed, for the decoder to start on
	failed bool        // the codec would not start on this connection's sound
}

func boostLive(p *flvPlan, cut liveCutter) (liveCutter, func()) {
	b := &liveBoost{next: cut, p: p}
	return b, b.close
}

func (b *liveBoost) add(f flvFrame, d frameReader) (bool, error) {
	if f.video {
		return b.next.add(f, d)
	}
	if b.codec == nil {
		if b.failed || b.p.boostGain() <= 1 {
			b.recent = append(b.recent, f)
			if len(b.recent) > boostPreroll {
				b.recent = b.recent[1:]
			}
			return b.next.add(f, d)
		}
		_, a := d.tracks()
		c, err := newBoostCodec(a)
		if err != nil {
			VideoDiagf("live boost: %v; the sound stays at full volume at most", err)
			b.failed = true
			return b.next.add(f, d)
		}
		for _, r := range b.recent {
			c.decode(r.data)
		}
		b.codec = c
	}
	out, err := b.codec.process(f, b.p.boostGain())
	if err != nil {
		VideoDiagf("live boost: %v; the sound goes on untouched", err)
		b.close()
		b.failed = true
		return b.next.add(f, d)
	}
	var ended bool
	for _, g := range out {
		e, err := b.next.add(g, d)
		ended = ended || e
		if err != nil {
			return ended, err
		}
	}
	return ended, nil
}

// broke starts the next connection passing its sound, as a new stream:
// its times start over, and its config may differ.
func (b *liveBoost) broke() {
	b.close()
	b.recent, b.failed = b.recent[:0], false
	b.next.broke()
}

func (b *liveBoost) close() {
	if b.codec != nil {
		b.codec.dispose()
		b.codec = nil
	}
}

// boostCodec decodes, boosts and encodes one connection's AAC-LC.
type boostCodec struct {
	dec, enc  uintptr
	decID     uint64
	encID     uint64
	channels  int
	rate      float64
	prime     int64 // the encoder's leading frames: packet k holds input from k*1024-prime
	proc      LoudnessProcessor
	times     []int64 // ms of the frames whose sound the encoder took, from frame first on
	first     int64
	packets   int64 // the encoder's packets so far
	out       []byte
	outDesc   audioStreamPacketDescription
	frameMS   float64
	lastStamp int64
}

var pcmFeeds sync.Map // uint64 -> *pcmFeed

func newBoostCodec(a *InitTrackMeta) (*boostCodec, error) {
	if a == nil || a.Codec != "aac" || a.AudioObjectType != mpeg4ObjectAACLC || a.ChannelConfig < 1 || a.ChannelConfig > 2 || int(a.SampleRateIndex) >= len(aacSampleRates) {
		return nil, errors.New("not AAC-LC mono or stereo")
	}
	loudnessOnce.Do(loudnessInit)
	if loudnessErr != nil {
		return nil, loudnessErr
	}
	ch := uint32(a.ChannelConfig)
	rate := float64(aacSampleRates[a.SampleRateIndex])
	pcm := audioStreamBasicDescription{
		SampleRate: rate, FormatID: fourccLPCM,
		FormatFlags:    audioFlagIsFloat | audioFlagIsPacked,
		BytesPerPacket: 4 * ch, FramesPerPacket: 1, BytesPerFrame: 4 * ch,
		ChannelsPerFrame: ch, BitsPerChannel: 32,
	}
	aac := audioStreamBasicDescription{SampleRate: rate, FormatID: fourccAAC, FormatFlags: mpeg4ObjectAACLC, FramesPerPacket: aacFrameSamples, ChannelsPerFrame: ch}
	c := &boostCodec{channels: int(ch), rate: rate, prime: 2112, frameMS: aacFrameSamples * 1000 / rate}
	if st := acNew(&aac, &pcm, &c.dec); st != 0 || c.dec == 0 {
		return nil, fmt.Errorf("AAC decoder: %d", st)
	}
	asc := [2]byte{a.AudioObjectType<<3 | a.SampleRateIndex>>1, a.SampleRateIndex<<7 | a.ChannelConfig<<3}
	cookie := buildESDS(asc)[12:]
	acSetProp(c.dec, acMagicCookieProperty, uint32(len(cookie)), unsafe.Pointer(&cookie[0]))
	if st := acNew(&pcm, &aac, &c.enc); st != 0 || c.enc == 0 {
		acDispose(c.dec)
		return nil, fmt.Errorf("AAC encoder: %d", st)
	}
	bitrate := uint32(96000 * ch)
	acSetProp(c.enc, acEncodeBitRate, 4, unsafe.Pointer(&bitrate))
	var prime [2]uint32 // AudioConverterPrimeInfo: leading, trailing
	if size := uint32(8); acGetProp(c.enc, acPrimeInfoProperty, &size, unsafe.Pointer(&prime)) == 0 {
		c.prime = int64(prime[0])
	}
	maxOut := uint32(768 * ch)
	if size := uint32(4); acGetProp(c.enc, acMaxOutputPacketSize, &size, unsafe.Pointer(&maxOut)) != 0 || maxOut == 0 {
		maxOut = 768 * ch
	}
	c.out = make([]byte, maxOut)
	c.proc.Reset(rate, int(ch), LoudnessMeta{})
	c.decID, c.encID = aacFeedLast.Add(1), aacFeedLast.Add(1)
	aacFeeds.Store(c.decID, &aacFeed{channels: ch})
	pcmFeeds.Store(c.encID, &pcmFeed{channels: int(ch)})
	c.lastStamp = math.MinInt64
	return c, nil
}

// decode returns data's sound, which the decoder may hold back for frames
// it has yet to see.
func (c *boostCodec) decode(data []byte) []float32 {
	v, _ := aacFeeds.Load(c.decID)
	feed := v.(*aacFeed)
	feed.frames, feed.next = [][]byte{data}, 0
	ch := uint32(c.channels)
	var pcm []float32
	chunk := make([]float32, 2*aacFrameSamples*c.channels)
	for {
		packets := uint32(len(chunk)) / ch
		abl := audioBufferList1{NumberBuffers: 1, NumberChannels: ch, DataByteSize: uint32(len(chunk)) * 4, Data: unsafe.Pointer(&chunk[0])}
		st := acFillBuffer(c.dec, acInputProcPtr, uintptr(c.decID), &packets, &abl, 0)
		pcm = append(pcm, chunk[:packets*ch]...)
		if st != 0 || packets == 0 {
			return pcm
		}
	}
}

// process takes f's sound at boost and returns the packets the encoder gave,
// each at the time of the sound it holds.
func (c *boostCodec) process(f flvFrame, boost float64) ([]flvFrame, error) {
	pcm := c.decode(f.data)
	frames := len(pcm) / c.channels
	if frames == 0 {
		return nil, nil
	}
	c.times = append(c.times, f.dts)
	c.proc.BoostInterleaved(pcm, frames, c.channels, boost)
	v, _ := pcmFeeds.Load(c.encID)
	feed := v.(*pcmFeed)
	feed.pcm = append(feed.pcm, pcm...)
	var out []flvFrame
	for {
		packets := uint32(1)
		abl := audioBufferList1{NumberBuffers: 1, NumberChannels: uint32(c.channels), DataByteSize: uint32(len(c.out)), Data: unsafe.Pointer(&c.out[0])}
		st := acFillBuffer(c.enc, pcmInputProcPtr, uintptr(c.encID), &packets, &abl, uintptr(unsafe.Pointer(&c.outDesc)))
		if packets == 0 {
			if st != 0 && st != acNeedMore {
				return out, fmt.Errorf("AAC encode: %d", st)
			}
			return out, nil
		}
		k := c.packets
		c.packets++
		size := abl.DataByteSize
		if c.outDesc.DataByteSize != 0 {
			size = c.outDesc.DataByteSize
		}
		if ts, ok := c.stamp(k); ok {
			out = append(out, flvFrame{dts: ts, pts: ts, data: append([]byte(nil), c.out[:size]...)})
		}
	}
}

// stamp is the time, in ms, of encoder packet k: that of the input frame its
// first sample came from, and how far into it. Priming that holds no input
// gets none.
func (c *boostCodec) stamp(k int64) (int64, bool) {
	s := k*aacFrameSamples - c.prime
	j := s / aacFrameSamples
	if s < 0 && s%aacFrameSamples != 0 {
		j--
	}
	off := float64(s - j*aacFrameSamples)
	var at float64
	switch {
	case j < -1:
		return 0, false
	case j == -1:
		at = float64(c.times[0]) - c.frameMS
	default:
		i := j - c.first
		if i < 0 || i >= int64(len(c.times)) {
			return 0, false
		}
		at = float64(c.times[i])
		if i > 0 { // the times before this packet's frame are done with
			c.times, c.first = c.times[i:], j
		}
	}
	ts := int64(math.Round(at + off*1000/c.rate))
	if ts <= c.lastStamp {
		ts = c.lastStamp + 1
	}
	c.lastStamp = ts
	return ts, true
}

func (c *boostCodec) dispose() {
	acDispose(c.dec)
	acDispose(c.enc)
	aacFeeds.Delete(c.decID)
	pcmFeeds.Delete(c.encID)
}

// pcmFeed is the encoder's input: interleaved float32 PCM.
type pcmFeed struct {
	pcm      []float32
	hand     []float32 // what the encoder took last, which it may read until it asks again
	channels int
}

// pcmInputProc hands the encoder what PCM there is, or says there is none
// for now, which leaves it as it is for the next call.
func pcmInputProc(conv, packets, bufferList, descOut, userData uintptr) int32 {
	v, ok := pcmFeeds.Load(uint64(userData))
	if !ok {
		*ptrAt[uint32](packets) = 0
		return acNeedMore
	}
	f := v.(*pcmFeed)
	n := min(int(*ptrAt[uint32](packets)), len(f.pcm)/f.channels)
	if n == 0 {
		*ptrAt[uint32](packets) = 0
		return acNeedMore
	}
	f.hand = append(f.hand[:0], f.pcm[:n*f.channels]...)
	f.pcm = f.pcm[n*f.channels:]
	abl := ptrAt[audioBufferList1](bufferList)
	abl.NumberBuffers = 1
	abl.NumberChannels = uint32(f.channels)
	abl.DataByteSize = uint32(n * f.channels * 4)
	abl.Data = unsafe.Pointer(&f.hand[0])
	*ptrAt[uint32](packets) = uint32(n)
	return 0
}
