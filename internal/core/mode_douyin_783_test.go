package core

import (
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/hub"
)

// A Douyin video swiped back to, or opened again from 观看历史, goes on
// where it stopped, as the player reports it (#783). One barely started or
// already watched through starts from the beginning.
func TestDouyinPlayResumesWhereItStopped(t *testing.T) {
	c := startCore(t, Config{})
	m := newTestDYMode(t, &fakeDYAPI{}, false)
	m.e.hub = c.env.hub
	c.modes[ModeDouyin].a = m
	m.videos.put("v1", dy.Video{ID: "v1", Desc: "猫", PlayURL: fakeCDN(t).URL + "/ok/v1.mp4", Duration: 90 * time.Second})
	resume := func() int {
		t.Helper()
		s, _ := playAndFetch(t, c, PlayRequest{Source: ModeDouyin, ID: "v1"})
		return s.ResumePositionSec
	}
	report := func(pos int) {
		t.Helper()
		call(t, c, "POST", "/api/v1/play/progress", ProgressReport{Source: ModeDouyin, ID: "v1", PositionSec: pos, DurationSec: 90, Card: MediaCard{Source: ModeDouyin, ID: "v1"}}, nil)
	}
	if got := resume(); got != 0 {
		t.Fatalf("never watched: resume at %d", got)
	}
	report(40) // swiped away 40 s in
	if got := resume(); got != 40 {
		t.Fatalf("swiped back: resume at %d, want 40", got)
	}
	report(0) // swiped on before the player started
	if got := resume(); got != 40 {
		t.Fatalf("after a report from before playback started: resume at %d, want 40", got)
	}
	report(2)
	if got := resume(); got != 0 {
		t.Fatalf("barely started: resume at %d, want 0", got)
	}
	report(88)
	if got := resume(); got != 0 {
		t.Fatalf("watched through: resume at %d, want 0", got)
	}
}

// A 合集 resumes the episode it stopped in, and only that one.
func TestDouyinCollectionResumesItsOwnEpisode(t *testing.T) {
	c := startCore(t, Config{})
	m := newTestDYMode(t, &mixAPI{cdn: fakeCDN(t).URL}, true)
	m.e.hub = c.env.hub
	c.modes[ModeDouyin].a = m
	c.env.hub.Record(hub.Item{Source: hub.Douyin, ID: "mix:2", Episode: 2, Progress: 19 * time.Second, WatchedAt: time.Now()})
	for ep, want := range []int{0, 19, 0} {
		s, _ := playAndFetch(t, c, PlayRequest{Source: ModeDouyin, ID: "mix:2", EpisodeIndex: ep})
		if s.CurrentEpisodeIndex != ep || s.ResumePositionSec != want {
			t.Fatalf("episode %d: playing %d, resume at %d, want %d", ep, s.CurrentEpisodeIndex, s.ResumePositionSec, want)
		}
	}
}
