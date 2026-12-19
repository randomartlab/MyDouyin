//go:build windows

package media

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/egoist/mygo/audio"
)

// Music plays a 图文 post's music: sound alone, looped over its part. On
// Windows IMFSourceReader decodes it through the loopback proxy, which adds
// the CDN's Referer, and mygo/audio plays the PCM: no IMFMediaEngine, no
// D3D11 device for a sound without a picture.
type Music struct {
	p       *audio.Player
	norm    *atomic.Bool // 音量均衡, read by the decoder ahead of the player
	boost   *softBoost   // the volume over 1 (#922)
	ended   atomic.Bool
	release func()
	group   *playbackGroup

	mu     sync.Mutex
	vol    float64
	muted  bool
	closed bool
}

// OpenMusic opens the music at source paused at start, once Media Foundation
// has read its head. It loops over [start, end), end 0 or before start
// meaning to its end. Play starts it.
func OpenMusic(ctx context.Context, source string, opts StreamOptions, start, end time.Duration) (*Music, error) {
	return openAudio(ctx, source, opts, true, true, start, end)
}

func OpenAudio(ctx context.Context, source string, opts StreamOptions) (*Music, error) {
	return openAudio(ctx, source, opts, true, false, 0, 0)
}

// OpenLiveAudio opens a live audio stream using vod=false so the loopback proxy
// skips VOD head preflight buffering.
func OpenLiveAudio(ctx context.Context, source string, opts StreamOptions) (*Music, error) {
	return openAudio(ctx, source, opts, false, false, 0, 0)
}

func openAudio(ctx context.Context, source string, opts StreamOptions, vod, loop bool, start, end time.Duration) (*Music, error) {
	ctx, finish := playback.opening(ctx)
	if finish == nil {
		return nil, context.Canceled
	}
	defer finish()
	if source == "" {
		return nil, errors.New("media: empty music address")
	}
	ensureMTAAnchor()
	proxyURL, release, err := localProxy.registerOptions(ctx, source, opts, vod)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, release)
	dec, dur, err := openSoundDecoder(proxyURL)
	stop()
	if err != nil {
		release()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		release()
		dec.Close()
		return nil, err
	}
	norm := &atomic.Bool{}
	norm.Store(opts.LoudnessNorm)
	proc := NewLoudnessProcessor()
	proc.Reset(float64(dec.SampleRate()), 2, opts.Loudness)
	boost := &softBoost{}
	p := newAudioPlayer(&levelledAudio{audioSource: dec, proc: proc, on: norm}, boost)
	m := &Music{p: p, norm: norm, boost: boost, release: release, vol: 1, group: playback}
	if loop {
		start = max(0, start)
		if end <= start {
			end = 0
		}
		if dur > 0 {
			if start >= dur {
				start, end = 0, 0
			} else if end >= dur {
				end = 0
			}
		}
		p.SetLoopRange(start, end)
		if start > 0 {
			p.Seek(start)
		}
	} else {
		p.SetLoop(false)
		p.SetPreservesPitch(true)
		p.OnEnd(func() { m.ended.Store(true) })
	}
	m.apply()
	if !m.group.add(m, m.Close) {
		m.group = nil
		m.Close()
		return nil, context.Canceled
	}
	return m, nil
}

// openSoundDecoder opens source's sound as openAudioDecoder does, or in Go
// where Windows has no decoder for it: Opus in MP4, as Fanqie's AI reading
// is (#984). It returns the decoder and how long the sound lasts.
func openSoundDecoder(source string) (audioSource, time.Duration, error) {
	dec, err := openAudioDecoder(source)
	if err == nil {
		return dec, dec.f.Duration, nil
	}
	if !sourceReaderRejection(err) {
		return nil, 0, err
	}
	soft, serr := openMP4Audio(http.DefaultClient, source)
	if serr != nil {
		return nil, 0, fmt.Errorf("%w; in Go: %w", err, serr)
	}
	log.Printf("media: Windows has no decoder for the sound (%v), decoding it in Go", err)
	return soft, time.Duration(soft.Len()) * time.Second / time.Duration(soft.SampleRate()), nil
}

// openAudioDecoder opens source's first audio stream as float32 48 kHz
// stereo, reading its length, so that the player's first Read does not wait
// for the network.
func openAudioDecoder(source string) (*AudioDecoder, error) {
	leave, err := enterMediaCOM()
	if err != nil {
		return nil, err
	}
	defer leave()
	reader, err := createSourceReader(source, false)
	if err != nil {
		return nil, err
	}
	var amt uintptr
	hr := mfCall(reader, vtSRGetNativeMediaType, mfFirstAudioStream, 0, uintptr(unsafe.Pointer(&amt)))
	if mfFailed(hr) || amt == 0 {
		mfRelease(&reader)
		return nil, errors.New("media: the music has no audio track")
	}
	mfRelease(&amt)
	f := &File{source: source, hasAudio: true, Duration: presentationDuration(reader)}
	if err := configureAudioReader(reader); err != nil {
		mfRelease(&reader)
		return nil, err
	}
	return &AudioDecoder{f: f, reader: reader}, nil
}

// levelledAudio levels the decoded PCM toward LoudnessTargetLUFS while 音量
// 均衡 is on, as the macOS tap does AVPlayer's.
type levelledAudio struct {
	audioSource
	proc *LoudnessProcessor
	on   *atomic.Bool
}

func (l *levelledAudio) Read(samples []float32) (int, error) {
	n, err := l.audioSource.Read(samples)
	if n > 0 && l.on.Load() {
		l.proc.ProcessInterleaved(samples[:n], n/2, 2)
	}
	return n, err
}

func (m *Music) apply() {
	v := min(m.vol, 1)
	if m.muted {
		v = 0
	}
	m.p.SetVolume(v)
	m.boost.Set(m.vol)
}

func (m *Music) Play() { m.p.Play() }

func (m *Music) Pause() { m.p.Pause() }

func (m *Music) SetMuted(muted bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.muted = muted
	m.apply()
}

// SetVolume sets the music's sound, from 0 to MaxVolumeBoost: the player's
// volume to 1, its boost the rest.
func (m *Music) SetVolume(v float64) {
	if math.IsNaN(v) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vol = clamp(v, 0, MaxVolumeBoost)
	m.apply()
}

func (m *Music) SetLoudnessNorm(on bool) { m.norm.Store(on) }

func (m *Music) Position() time.Duration { return m.p.Position() }
func (m *Music) Duration() time.Duration { return m.p.Duration() }
func (m *Music) Playing() bool           { return m.p.Playing() }
func (m *Music) Ended() bool             { return m.ended.Load() }

func (m *Music) Seek(at time.Duration) {
	m.p.Seek(max(0, at))
	m.ended.Store(false)
}

func (m *Music) SetSpeed(rate float64) {
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return
	}
	m.p.SetPreservesPitch(true)
	m.p.SetSpeed(rate)
}

// Err is why the music stopped: mygo/audio's output failing, nil otherwise.
func (m *Music) Err() error { return audio.Err() }

// Close stops the music and frees its decoder and proxy route. A nil Music
// has nothing to close.
func (m *Music) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.mu.Unlock()
	m.release()
	m.p.Close()
	if m.group != nil {
		m.group.done(m)
	}
}
