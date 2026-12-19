package media

import (
	"testing"
	"time"
)

func TestShutdownWaitsForStandaloneMediaJobs(t *testing.T) {
	previous := playback
	playback = newPlaybackGroup()
	defer func() { playback = previous }()

	stopped := make(chan struct{})
	playback.stopMTA = func() { close(stopped) }
	probe, reader := playback.beginJob(), playback.beginJob()
	if probe == nil || reader == nil {
		t.Fatal("standalone work rejected before shutdown")
	}
	if ShutdownPlayback(20 * time.Millisecond) {
		t.Error("shutdown passed a hardware probe and reader")
	}
	if late := playback.beginJob(); late != nil {
		late()
		t.Error("new work accepted after shutdown started")
	}
	probe()
	select {
	case <-stopped:
		t.Error("MTA stopped with a reader outstanding")
	default:
	}
	reader()
	if !ShutdownPlayback(5 * time.Second) {
		t.Fatal("shutdown timed out after the last reader closed")
	}
	select {
	case <-stopped:
	default:
		t.Error("shutdown returned before the MTA stopped")
	}
}
