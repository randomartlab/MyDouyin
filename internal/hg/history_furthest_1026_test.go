package hg

import (
	"strconv"
	"testing"
	"time"
)

// #1026: the desktop watched to episode 60, the phone went on to episode 90,
// then the desktop pressed 继续播放 on its stale record. Sync must keep 90 on
// both devices, whichever record carries the newer time.
func TestMergeCloudHistoryKeepsFurthestProgressWhateverTheTime(t *testing.T) {
	t.Parallel()
	series := Series{ID: "s1026", Title: "多端进度", EpisodeCount: 100}
	base := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)

	cases := []struct {
		name               string
		localEp, cloudEp   int
		localPos, cloudPos time.Duration
		localAt, cloudAt   time.Time
		wantEp             int
		wantPos            time.Duration
	}{
		{"phone at 90 ignores the desktop's newer 60", 90, 60, 20 * time.Second, 5 * time.Second, base, base.Add(time.Hour), 90, 20 * time.Second},
		{"desktop's newer 60 takes the phone's older 90", 60, 90, 5 * time.Second, 20 * time.Second, base.Add(time.Hour), base, 90, 20 * time.Second},
		{"same episode keeps 90s over a newer 30s", 7, 7, 90 * time.Second, 30 * time.Second, base, base.Add(time.Hour), 7, 90 * time.Second},
		{"same episode takes an older 90s over 30s", 7, 7, 30 * time.Second, 90 * time.Second, base.Add(time.Hour), base, 7, 90 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := NewHistoryStore("")
			s.now = func() time.Time { return tc.localAt }
			ep := Episode{ID: epID(tc.localEp), Index: tc.localEp, Duration: 120 * time.Second}
			if err := s.RecordProgress(series, ep, tc.localPos); err != nil {
				t.Fatal(err)
			}
			s.MergeCloudHistory([]CloudProgress{{
				Series: series, EpisodeID: epID(tc.cloudEp), EpisodeIndex: tc.cloudEp,
				Position: tc.cloudPos, Duration: 120 * time.Second, UpdatedAt: tc.cloudAt,
			}})
			got, _ := s.Get(series.ID)
			if got.EpisodeIndex != tc.wantEp || got.Position != tc.wantPos {
				t.Fatalf("after sync = ep %d @ %v, want ep %d @ %v", got.EpisodeIndex, got.Position, tc.wantEp, tc.wantPos)
			}
		})
	}
}

// Choosing an earlier episode by hand (选集, 从头播放) is the one way back,
// and later sync of the records it went back from must not undo it.
func TestRewindByHandSurvivesOlderFurtherCloudRecords(t *testing.T) {
	t.Parallel()
	series := Series{ID: "s1026r", Title: "重看", EpisodeCount: 100}
	base := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	now := base
	s, _ := NewHistoryStore("")
	s.now = func() time.Time { return now }
	if err := s.RecordProgress(series, Episode{ID: epID(90), Index: 90}, 20*time.Second); err != nil {
		t.Fatal(err)
	}

	now = base.Add(time.Hour)
	if err := s.Rewind(series, Episode{ID: epID(10), Index: 10}, 0); err != nil {
		t.Fatal(err)
	}
	now = base.Add(time.Hour + time.Minute)
	if err := s.RecordProgress(series, Episode{ID: epID(10), Index: 10}, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	s.MergeCloudHistory([]CloudProgress{{Series: series, EpisodeID: epID(90), EpisodeIndex: 90, Position: 20 * time.Second, UpdatedAt: base}})
	if got, _ := s.Get(series.ID); got.EpisodeIndex != 10 || got.Position != 30*time.Second {
		t.Fatalf("older ep 90 undid the rewind: ep %d @ %v", got.EpisodeIndex, got.Position)
	}

	// Another device watching further after the rewind still moves this one on.
	s.MergeCloudHistory([]CloudProgress{{Series: series, EpisodeID: epID(12), EpisodeIndex: 12, Position: 5 * time.Second, UpdatedAt: base.Add(2 * time.Hour)}})
	if got, _ := s.Get(series.ID); got.EpisodeIndex != 12 {
		t.Fatalf("newer further ep 12 after the rewind = ep %d, want 12", got.EpisodeIndex)
	}
}

// The account can list one series under two book types; the further row is
// the series' progress, not the newer one.
func TestMergeCloudProgressRecordsKeepsTheFurtherRow(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	ahead := CloudProgress{Series: Series{ID: "s"}, EpisodeIndex: 90, Position: 10 * time.Second, UpdatedAt: base}
	behind := CloudProgress{Series: Series{ID: "s", Title: "标题"}, EpisodeIndex: 60, Position: 50 * time.Second, UpdatedAt: base.Add(time.Hour)}
	for _, got := range []CloudProgress{MergeCloudProgressRecords(ahead, behind), MergeCloudProgressRecords(behind, ahead)} {
		if got.EpisodeIndex != 90 || got.Position != 10*time.Second || got.Series.Title != "标题" {
			t.Fatalf("merged = %+v, want ep 90 @ 10s with the other row's title", got)
		}
	}
	sameEp := CloudProgress{Series: Series{ID: "s"}, EpisodeIndex: 90, Position: 30 * time.Second, UpdatedAt: base.Add(time.Hour)}
	if got := MergeCloudProgressRecords(sameEp, ahead); got.Position != 30*time.Second {
		t.Fatalf("same episode = %v, want the further 30s", got.Position)
	}
}

func epID(i int) string { return "ep-" + strconv.Itoa(i) }
