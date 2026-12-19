package core

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"douyin/internal/media"
	"douyin/internal/yt"
)

func TestYTProgressSurvivesRestart(t *testing.T) {
	data := t.TempDir()
	ws := fakeWatch()
	ws.Detail.DurationSec = 200
	swap(t, &newYTService, func(yt.Config) yt.Service { return &fakeYT{ws: ws} })
	open := func() (*Core, *ytMode) {
		t.Helper()
		c, err := Start(data, t.TempDir(), Config{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Stop)
		c.env.setOffload(fakeCompanionOffloader{})
		a, err := c.mode(ModeYouTube)
		if err != nil {
			t.Fatal(err)
		}
		m := a.(*ytMode)
		m.stream = func(*PlayScope, context.Context, string, media.StreamOptions, bool) (string, error) {
			return "http://localhost/test.m3u8", nil
		}
		return c, m
	}
	c, m := open()
	v := ws.Detail.Video
	v.WatchedPercent = 70
	if got := m.card(v).ProgressSec; got != 140 {
		t.Errorf("server progress = %d, want 140", got)
	}
	r := ProgressReport{Source: ModeYouTube, ID: v.ID, DurationSec: 200, PositionSec: 82}
	if err := m.Report(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if got := m.card(v).ProgressSec; got != 82 {
		t.Errorf("local progress = %d, want 82", got)
	}
	c.Stop()
	c, m = open()
	play := func(want int) {
		t.Helper()
		scope := newScope(c.env)
		defer scope.release()
		s, err := m.Play(t.Context(), scope, PlayRequest{ID: v.ID, Source: ModeYouTube})
		if err != nil || s.ResumePositionSec != want {
			t.Fatalf("resume = %d, want %d, error = %v", s.ResumePositionSec, want, err)
		}
	}
	play(82)
	ws.IsLive, ws.HLSManifestURL = true, "http://localhost/live.m3u8"
	play(0)
	ws.IsLive, ws.HLSManifestURL = false, ""
	if got := m.card(yt.Video{ID: v.ID}); got.DurationSec != 200 || got.ProgressSec != 82 {
		t.Errorf("local duration missing: %+v", got)
	}
	for _, tc := range []struct{ pos, duration, resume int }{
		{20, 200, 20}, {2, 200, 0}, {189, 200, 189}, {190, 200, 0}, {55, 60, 0}, {60, 60, 0},
	} {
		r.PositionSec, r.DurationSec = tc.pos, tc.duration
		ws.Detail.DurationSec = tc.duration
		if err := m.Report(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		play(tc.resume)
	}
	r.PositionSec, r.Finished = 32, true
	if err := m.Report(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	play(0)
	if got := m.card(ws.Detail.Video).ProgressSec; got != 60 {
		t.Errorf("completed progress = %d, want 60", got)
	}
	r.Finished, r.Flush, r.SessionID = false, true, "session"
	if status := call(t, c, http.MethodPost, "/api/v1/play/progress", r, nil); status != http.StatusOK {
		t.Fatalf("progress status = %d", status)
	}
	play(32)
	c.Stop()
	c, m = open()
	r.PositionSec = 45
	if err := m.Report(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	play(32)
	c.env.hub.Clear(hubSource(ModeYouTube))
	play(0)
	if got := m.card(v).ProgressSec; got != 140 {
		t.Errorf("server progress after clearing history = %d, want 140", got)
	}
}

func TestYTCardProgressBoundaries(t *testing.T) {
	m := &ytMode{}
	for _, v := range []yt.Video{
		{WatchedPercent: 40}, {DurationSec: 90, WatchedPercent: -1}, {DurationSec: 90, WatchedPercent: 101},
		{DurationSec: 90, WatchedPercent: 40, IsLive: true}, {DurationSec: 90, WatchedPercent: 40, PlaylistID: "PL1"},
	} {
		if got := m.card(v).ProgressSec; got != 0 {
			t.Errorf("progress for %+v = %d", v, got)
		}
	}
}

func TestYTConcurrentProgress(t *testing.T) {
	c := startYTCore(t)
	a, err := c.mode(ModeYouTube)
	if err != nil {
		t.Fatal(err)
	}
	m := a.(*ytMode)
	var wg sync.WaitGroup
	for i, id := range []string{"M7lc1UVf-VE", "LXb3EKWsInQ", "dQw4w9WgXcQ"} {
		wg.Go(func() {
			r := ProgressReport{ID: id, DurationSec: 100, PositionSec: 30 + i, Flush: true}
			if err := m.Report(t.Context(), r); err != nil {
				t.Error(err)
			}
			if got := m.card(yt.Video{ID: id}).ProgressSec; got != r.PositionSec {
				t.Errorf("%s progress = %d", id, got)
			}
		})
	}
	wg.Wait()
}
