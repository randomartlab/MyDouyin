package media

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/egoist/mygo/audio"
)

var playback = newPlaybackGroup()

type playbackGroup struct {
	mu        sync.Mutex
	active    map[any]func()
	jobs      sync.WaitGroup
	mtaOnce   sync.Once
	stopMTA   func()
	mfOnce    sync.Once
	mfErr     error
	mfStarted bool
	drained   chan struct{}
}

func newPlaybackGroup() *playbackGroup {
	return &playbackGroup{active: make(map[any]func()), drained: make(chan struct{})}
}

func (g *playbackGroup) add(key any, stop func()) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active == nil {
		return false
	}
	g.jobs.Add(1)
	if stop != nil {
		g.active[key] = stop
	}
	return true
}

// Standalone readers and hardware probes have no player to stop. Admit them
// under the same lock that closes registration before jobs.Wait starts.
func (g *playbackGroup) beginJob() func() {
	if !g.add(nil, nil) {
		return nil
	}
	return g.jobs.Done
}

func (g *playbackGroup) done(key any) {
	g.mu.Lock()
	delete(g.active, key)
	g.mu.Unlock()
	g.jobs.Done()
}

// The opener stays counted until the fully initialized player has its own
// slot. A queued window update may never run once WM_CLOSE arrives.
func (g *playbackGroup) opening(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	if !g.add(&cancel, cancel) {
		cancel()
		return ctx, nil
	}
	return ctx, func() {
		cancel()
		g.done(&cancel)
	}
}

func ShutdownPlayback(timeout time.Duration) bool {
	g := playback
	g.mu.Lock()
	active := g.active
	g.active = nil
	g.mu.Unlock()
	if active != nil {
		for _, stop := range active {
			// The player can unregister before its stop callback unwinds.
			g.jobs.Go(stop)
		}
		go func() {
			g.jobs.Wait()
			g.mtaOnce.Do(func() {})
			if g.stopMTA != nil {
				g.stopMTA()
			}
			close(g.drained)
		}()
	}
	select {
	case <-g.drained:
		return true
	case <-time.After(timeout):
		return false
	}
}

type audioSource interface {
	audio.Decoder
	io.Closer
}

type playbackAudio struct {
	audioSource
	group *playbackGroup
	boost *softBoost // the volume over 1, which the player's own would clip (#922)
}

func newAudioPlayer(d audioSource, boost *softBoost) *audio.Player {
	playback.jobs.Add(1)
	return audio.NewPlayer(&playbackAudio{d, playback, boost})
}

// Read is the source's sound, boosted on mygo/audio's decoder goroutine.
func (d *playbackAudio) Read(buf []float32) (int, error) {
	n, err := d.audioSource.Read(buf)
	if n > 0 {
		d.boost.applyInterleaved(buf[:n], d.Channels(), float64(d.SampleRate()))
	}
	return n, err
}

// mygo/audio calls this on its decoder goroutine after its last Read.
func (d *playbackAudio) Close() error {
	defer d.group.jobs.Done()
	return d.audioSource.Close()
}
