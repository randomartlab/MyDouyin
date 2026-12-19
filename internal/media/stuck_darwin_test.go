//go:build darwin && !ios

package media

import (
	"testing"
	"time"
)

// A playhead that stands still for vodStuckKick is due a kick, once per
// vodStuckKick; one that moves, or was not asked to move, is not (#856).
func TestStuckClock(t *testing.T) {
	t0 := time.Unix(100, 0)
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	var s stuckClock

	if s.due(17*time.Second, at(0)) {
		t.Fatal("due on first look")
	}
	if s.due(17*time.Second, at(vodStuckKick-time.Millisecond)) {
		t.Fatal("due before vodStuckKick")
	}
	if !s.due(17*time.Second, at(vodStuckKick)) {
		t.Fatal("not due after standing vodStuckKick")
	}
	if s.due(17*time.Second, at(vodStuckKick+time.Second)) {
		t.Fatal("due again right after a kick")
	}
	if !s.due(17*time.Second, at(2*vodStuckKick)) {
		t.Fatal("not due again after another vodStuckKick")
	}

	// Moving playback never comes due.
	s = stuckClock{}
	for i := range 20 {
		if s.due(time.Duration(i)*time.Second, at(time.Duration(i)*time.Second)) {
			t.Fatalf("due while moving at step %d", i)
		}
	}

	// A pause in between starts the count again.
	s = stuckClock{}
	s.due(5*time.Second, at(0))
	s.reset()
	if s.due(5*time.Second, at(vodStuckKick)) {
		t.Fatal("due right after reset")
	}
}
