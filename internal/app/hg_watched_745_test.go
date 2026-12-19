package app

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"douyin/internal/hg"
)

// The episode drawer marks 看过 the episodes played through: to the end, or
// within 5 s of it, here or by the account's record. One opened for a few
// seconds keeps its resume position and stays unmarked (#745).
func TestHGEpisodeDrawerMarksPlayedThrough(t *testing.T) {
	svc := &playerStubHGService{resolveFn: func(_ context.Context, id string) (hg.Playback, error) {
		return hg.Playback{EpisodeID: id, Duration: time.Minute, Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + id + ".mp4"}}}, nil
	}}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, time.Minute)
	a.switchMode(modeHongguo)
	tt.Frame()
	series := hg.Series{ID: "s", Title: "短剧", EpisodeCount: 6}
	var eps []hg.Episode
	for i := 1; i <= 6; i++ {
		eps = append(eps, hg.Episode{ID: fmt.Sprintf("s%d", i), Index: i, Duration: time.Minute})
	}
	hist := a.hg.hist
	for _, r := range []struct {
		ep  int
		pos time.Duration
	}{{1, 20 * time.Second}, {2, 57 * time.Second}, {3, 3 * time.Second}} {
		if err := hist.RecordProgress(series, eps[r.ep-1], r.pos); err != nil {
			t.Fatal(err)
		}
	}
	if err := hist.FinishEpisode(series.ID, eps[0]); err != nil { // 1 played on to its end
		t.Fatal(err)
	}
	// The account's record, newer than this device's: 5 played to 58 s, then
	// 4 opened for 2 s.
	cloud := func(ep int, pos time.Duration, later time.Duration) {
		a.hg.auth.histBy = map[string]hg.CloudProgress{series.ID: {Series: series, EpisodeID: eps[ep-1].ID, EpisodeIndex: ep, Position: pos, Duration: time.Minute, UpdatedAt: time.Now().Add(later)}}
	}
	marked := func() (out []int) {
		cell := 0 // the episode cell the texts are in
		for _, s := range tt.Texts() {
			var n int
			if _, err := fmt.Sscanf(s, "第%d集", &n); err == nil {
				cell = n
			} else if s == "看过" && cell > 0 {
				out = append(out, cell)
			}
		}
		return out
	}

	cloud(5, 58*time.Second, time.Hour)
	a.hgOpenPlayer(series, eps, 5)
	hp := a.hg.player
	hp.showEpisodes()
	waitUntil(t, a, tt, "episode 6 playing", func() bool { return hp.pl.vp != nil && !hp.loading })
	if got := marked(); !slices.Equal(got, []int{1, 2, 5}) {
		t.Fatalf("看过 on %v, want [1 2 5]; texts %q", got, tt.Texts())
	}
	if e, _ := hist.Get(series.ID); e.Positions["s3"] != 3*time.Second {
		t.Fatalf("episode 3 resumes at %v, want 3s", e.Positions["s3"])
	}

	cloud(4, 2*time.Second, 2*time.Hour)
	tt.Frame()
	if got := marked(); !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("after the account opened 4: 看过 on %v, want [1 2]", got)
	}
}
