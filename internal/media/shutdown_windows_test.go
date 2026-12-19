package media

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestShutdownWaitsForStopCallbacks(t *testing.T) {
	previous := playback
	g := newPlaybackGroup()
	playback = g
	defer func() { playback = previous }()
	entered, release := make(chan struct{}), make(chan struct{})
	var stopped atomic.Int32
	g.stopMTA = func() { stopped.Add(1) }
	g.add(1, func() {
		g.done(1)
		close(entered)
		<-release
	})
	var callers sync.WaitGroup
	for range 8 {
		callers.Go(func() {
			if !ShutdownPlayback(5 * time.Second) {
				t.Error("concurrent shutdown timed out")
			}
		})
	}
	<-entered
	if ShutdownPlayback(20*time.Millisecond) || stopped.Load() != 0 {
		t.Error("MTA released before the stop callback returned")
	}
	close(release)
	callers.Wait()
	if stopped.Load() != 1 || g.add(2, func() {}) {
		t.Fatal("shutdown must release the MTA once and reject new players")
	}
}
