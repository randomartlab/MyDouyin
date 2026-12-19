//go:build darwin && !ios

package media

import (
	"context"
	"errors"
	"io"
	"math"
	"sync"
	"time"

	"github.com/ebitengine/purego/objc"
)

type Music struct {
	l          *Live
	start, end time.Duration // the part looped; end 0 for to the end
	loop       bool
	stop       chan struct{}
	done       chan struct{}
	closeOnce  sync.Once

	mu    sync.Mutex
	ended bool
	err   error
}

const musicReadyWait = 15 * time.Second

// OpenMusic opens the music at url paused at start, once AVPlayer can play
// it, as long as ctx lets it wait. It loops over [start, end), end 0 or
// before start meaning to its end. Play starts it.
func OpenMusic(ctx context.Context, url string, opts StreamOptions, start, end time.Duration) (*Music, error) {
	return openMusic(ctx, url, opts, start, end, true, true)
}

func OpenAudio(ctx context.Context, url string, opts StreamOptions) (*Music, error) {
	return openMusic(ctx, url, opts, 0, 0, false, true)
}

// OpenLiveAudio opens a live audio stream (internet radio MP3/AAC or live HLS)
// paused once ready, using vod=false so the proxy skips VOD head preflight and
// AVPlayer treats playlists as live broadcasts.
func OpenLiveAudio(ctx context.Context, url string, opts StreamOptions) (*Music, error) {
	return openMusic(ctx, url, opts, 0, 0, false, false)
}

func openMusic(ctx context.Context, url string, opts StreamOptions, start, end time.Duration, loop, vod bool) (*Music, error) {
	l, err := openStreamOptions(ctx, url, opts, vod, false)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.audioOnly = true
	if !vod && l.player != 0 && l.item != 0 {
		l.player.Send(sel("setAutomaticallyWaitsToMinimizeStalling:"), false)
		l.item.Send(sel("setPreferredForwardBufferDuration:"), float64(1.0))
	}
	l.mu.Unlock()
	if vod {
		l.Pause()
	}
	if !loop {
		start, end = 0, 0
	} else if end <= start {
		end = 0
	}
	m := &Music{l: l, start: max(0, start), end: end, loop: loop, stop: make(chan struct{}), done: make(chan struct{})}
	wait, cancel := context.WithTimeout(ctx, musicReadyWait)
	defer cancel()
	if err := l.waitAudio(wait); err != nil {
		l.Close()
		return nil, err
	}
	if !vod {
		// Pause after AVPlayerItem reaches ReadyToPlay (it stayed muted during load).
		l.Pause()
	}
	// openAsset muted the load; paused now, the music sounds once played, as
	// on Linux and Windows.
	l.SetMuted(false)
	if loop {
		if dur := l.Duration(); dur > 0 {
			if m.start >= dur {
				m.start, m.end = 0, 0
			} else if m.end >= dur {
				m.end = 0
			}
		}
		if m.start > 0 {
			l.Seek(m.start)
		}
	}
	go m.run()
	return m, nil
}

// waitAudio waits for the item to be ready to play, which a stream of sound
// alone is without ever having a picture size (WaitReady's).
func (l *Live) waitAudio(ctx context.Context) error {
	t := time.NewTicker(10 * time.Millisecond)
	defer t.Stop()
	for {
		ok, err := l.audioReady()
		if err != nil || ok {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("media: the music did not load: " + ctx.Err().Error())
		case <-t.C:
		}
	}
}

func (l *Live) audioReady() (bool, error) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false, io.EOF
	}
	l.levelLocked()
	switch objc.Send[int](l.item, sel("status")) {
	case 2:
		return false, itemError(l.item)
	case 1:
		return true, nil
	}
	return false, nil
}

// run services the player as Next does a video's, which nothing calls for
// sound alone: seeks finishing, stalls, the tap, and the loop.
func (m *Music) run() {
	defer close(m.done)
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
		}
		m.mu.Lock()
		ended := m.ended
		m.mu.Unlock()
		if ended {
			continue
		}
		deadline := time.Now().Add(time.Minute)
		_, err, _ := m.l.poll(&deadline)
		switch {
		case err == io.EOF: // played to its end, or closed
			select {
			case <-m.stop:
				return
			default:
			}
			if !m.loop {
				m.l.Pause()
				m.mu.Lock()
				m.ended = true
				m.mu.Unlock()
				continue
			}
			m.l.Seek(m.start)
		case err != nil:
			m.mu.Lock()
			m.err = err
			m.mu.Unlock()
			return
		case m.loop && m.end > 0 && m.Playing() && !m.l.Seeking() && m.l.Position() >= m.end:
			m.l.Seek(m.start)
		}
	}
}

func (m *Music) Play()                   { m.l.Play() }
func (m *Music) Pause()                  { m.l.Pause() }
func (m *Music) SetMuted(muted bool)     { m.l.SetMuted(muted) }
func (m *Music) SetVolume(v float64)     { m.l.SetVolume(v) }
func (m *Music) SetLoudnessNorm(on bool) { m.l.SetLoudnessNorm(on) }
func (m *Music) Position() time.Duration { return m.l.Position() }
func (m *Music) Duration() time.Duration { return m.l.Duration() }

func (m *Music) Seek(at time.Duration) {
	m.l.Seek(max(0, at))
	m.mu.Lock()
	m.ended = false
	m.mu.Unlock()
}

func (m *Music) SetSpeed(rate float64) {
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return
	}
	m.l.SetSpeed(rate)
}

func (m *Music) Ended() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ended
}

// Playing reports whether the music plays, not paused or closed.
func (m *Music) Playing() bool {
	m.l.mu.Lock()
	defer m.l.mu.Unlock()
	return !m.l.closed && !m.l.paused
}

// Err is why the music stopped, nil while it plays or after Close.
func (m *Music) Err() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.err
}

// Close stops the music and lets AVPlayer go. A nil Music has nothing to
// close.
func (m *Music) Close() {
	if m == nil {
		return
	}
	m.closeOnce.Do(func() {
		close(m.stop)
		<-m.done
		m.l.Close()
	})
}
