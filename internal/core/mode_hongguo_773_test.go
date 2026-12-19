package core

import (
	"context"
	"net/http"
	"testing"
	"time"

	"douyin/internal/hg"
)

// An episode counts as watched in 选集 once played through or ended, not
// once opened (#773, after #745).
func TestHongguoEpisodesCarryWatchedOncePlayedThrough(t *testing.T) {
	cdn := fakeCDN(t)
	svc := &fakeHGMultiSeasonService{
		cdn:        cdn.URL,
		seriesByID: map[string]hg.Series{"s773": {ID: "s773", Title: "已看剧"}},
		episodesByID: map[string][]hg.Episode{"s773": {
			{ID: "e1", Index: 1, Duration: 90 * time.Second},
			{ID: "e2", Index: 2, Duration: 90 * time.Second},
			{ID: "e3", Index: 3, Duration: 90 * time.Second},
		}},
	}
	swap(t, &newHGService, func(hg.Config) (hg.Service, error) { return svc, nil })
	c := startCore(t, Config{})
	adapter, err := c.mode(ModeHongguo)
	if err != nil {
		t.Fatal(err)
	}
	h := adapter.(*hongguoMode)
	report := func(r ProgressReport) {
		t.Helper()
		r.Source, r.ID, r.DurationSec = ModeHongguo, "s773", 90
		if err := h.Report(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	watched := func(eps []Episode) []bool {
		out := make([]bool, len(eps))
		for i, ep := range eps {
			out[i] = ep.Watched
		}
		return out
	}
	detail := func() []bool {
		t.Helper()
		var d Detail
		if code := call(t, c, "GET", "/api/v1/modes/hongguo/detail?id=s773", nil, &d); code != http.StatusOK {
			t.Fatalf("detail: HTTP %d", code)
		}
		return watched(d.Routes[0].Episodes)
	}
	same := func(got []bool, want ...bool) bool {
		for i := range want {
			if got[i] != want[i] {
				return false
			}
		}
		return len(got) == len(want)
	}

	report(ProgressReport{EpisodeIndex: 0, PositionSec: 10})
	if got := detail(); !same(got, false, false, false) {
		t.Fatalf("opened for 10 s: watched %v, want none", got)
	}
	report(ProgressReport{EpisodeIndex: 0, PositionSec: 86})
	if got := detail(); !same(got, true, false, false) {
		t.Fatalf("left 4 s before its end: watched %v, want episode 1", got)
	}
	// The player ends an episode at its outro, well before the end.
	report(ProgressReport{EpisodeIndex: 1, PositionSec: 60, Finished: true})
	if got := detail(); !same(got, true, true, false) {
		t.Fatalf("ended at its outro: watched %v, want episodes 1 and 2", got)
	}
	session, _ := playAndFetch(t, c, PlayRequest{Source: ModeHongguo, ID: "s773", EpisodeIndex: 2})
	if got := watched(session.Episodes); !same(got, true, true, false) {
		t.Fatalf("play session episodes watched %v, want episodes 1 and 2", got)
	}
}
