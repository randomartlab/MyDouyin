package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/hg"
)

func TestHGTrackEpisodeUpdates(t *testing.T) {
	var count, calls atomic.Int32
	count.Store(40)
	s := hg.Series{ID: "4001", Title: "追光", EpisodeCount: 40}
	svc := &stubHGService{batchFn: func(ctx context.Context, ids []string) ([]hg.Series, error) {
		calls.Add(1)
		return []hg.Series{{ID: s.ID, EpisodeCount: int(count.Load())}, {ID: "4002", EpisodeCount: 80, Finished: true}}, nil
	}}
	a, tt := newHGTestApp(t, svc)
	h := a.ensureHG()
	if err := h.hist.RecordProgress(s, hg.Episode{ID: "ep40", Index: 40}, time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, series := range []hg.Series{s, {ID: "4002", Title: "老剧"}} {
		if _, err := h.hist.ToggleFavorite(series); err != nil {
			t.Fatal(err)
		}
	}
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "first check", func() bool { return calls.Load() > 0 && !h.updates.busy })
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	read := func(id string, seen, latest int) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(a.hgDir(), "hg-track-updates.json"))
		if err != nil {
			t.Fatal(err)
		}
		var snapshots map[string]hgTrackSnapshot
		if err := json.Unmarshal(data, &snapshots); err != nil {
			t.Fatal(err)
		}
		if got := snapshots[id]; got.SeenEpisodes != seen || got.LatestEpisodes != latest || got.CheckedAt.IsZero() {
			t.Fatalf("%s snapshot = %+v", id, got)
		}
	}
	read("4002", 80, 80)
	read(s.ID, 40, 40)
	if tt.HasText("更新至80集") || tt.HasText("1 部追剧有更新") {
		t.Fatal(tt.Texts())
	}
	count.Store(45)
	tt.Advance(10 * time.Minute)
	tt.Frame()
	if calls.Load() != 1 || h.updates.busy {
		t.Fatal("checked again during cooldown")
	}
	tt.Advance(6 * time.Minute)
	tt.Frame()
	waitUntil(t, a, tt, "episode badge", func() bool { return tt.HasText("更新至45集") })
	read(s.ID, 40, 45)
	dots := 0
	for _, text := range tt.Texts() {
		if text == "1 部追剧有更新" {
			dots++
		}
	}
	if dots != 2 || tt.HasText("共40集") {
		t.Fatal(tt.Texts())
	}
	newer, okNew := tt.Find("老剧")
	updated, okUpdated := tt.Find(s.Title)
	if !okNew || !okUpdated || newer.Y >= updated.Y {
		t.Errorf("update displaced the newer favorite: newer=%v updated=%v", newer, updated)
	}
	if err := tt.Click("有更新 (1)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(s.Title) || tt.HasText("老剧") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("最近观看 (1)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("有更新 (1)") || !tt.HasText(s.Title) {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("我的追剧 (2)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("有更新 (1)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("瀑布流视图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("更新至45集") || tt.HasText("老剧") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("继续观看"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.hgPlaying() || tt.HasText("1 部追剧有更新") {
		t.Fatal(tt.Texts())
	}
	read(s.ID, 45, 45)
	restarted, view := newHGTestApp(t, svc)
	restarted.settingsFile = a.settingsFile
	restarted.switchMode(modeHongguo)
	restarted.hgSelectRoot(hgRootTrack)
	view.Frame()
	if !view.HasText("有更新 (0)") || !view.HasText("共45集") || view.HasText("更新至45集") || view.HasText("1 部追剧有更新") {
		t.Fatal(view.Texts())
	}
}

func TestHGTrackSeasonUpdates(t *testing.T) {
	var released atomic.Bool
	s := hg.Series{ID: "5001", Title: "漫剧第一季", EpisodeCount: 40, Finished: true, MultiSeason: true}
	svc := &stubHGService{
		batchFn: func(_ context.Context, ids []string) ([]hg.Series, error) { return []hg.Series{s}, nil },
		seasonsFn: func(_ context.Context, id string) ([]hg.Season, error) {
			next := hg.Season{SeriesID: "5002", Title: "漫剧第二季", ReleaseStatus: hg.ReleaseUpcoming}
			if released.Load() {
				next.ReleaseStatus = hg.ReleaseReleased
				next.EpisodeCount = 3
			}
			return []hg.Season{{SeriesID: s.ID, EpisodeCount: 40}, next}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSetFavorite(s, true)
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	waitUntil(t, a, tt, "season check", func() bool { return tt.HasText("检查更新") })
	if tt.HasText("有新季") {
		t.Fatal("upcoming season counted as released")
	}
	released.Store(true)
	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "season badge", func() bool { return tt.HasText("有新季") })
	if err := tt.Click("有更新 (1)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(s.Title); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("1 部追剧有更新") {
		t.Fatal(tt.Texts())
	}
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "same season", func() bool { return !a.hg.updates.busy })
	if tt.HasText("有新季") {
		t.Fatal("same season notified twice")
	}
}

func TestHGTrackChecksRotate(t *testing.T) {
	var batches [][]string
	svc := &stubHGService{batchFn: func(_ context.Context, ids []string) ([]hg.Series, error) {
		batches = append(batches, slices.Clone(ids))
		return nil, nil // Removed titles are omitted by GetSeriesBatch.
	}}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	for _, id := range []string{"1001", "1002", "1003", "1004", "1005", "1006", "1007", "1008", "1009", "1010", "1011"} {
		a.hgSetFavorite(hg.Series{ID: id, Title: id}, true)
	}
	tt.Frame()
	waitUntil(t, a, tt, "first batch", func() bool { return !a.hg.updates.busy })
	tt.Advance(16 * time.Minute)
	tt.Frame()
	waitUntil(t, a, tt, "second batch", func() bool { return !a.hg.updates.busy })
	if len(batches) != 2 || len(batches[0]) != 10 || slices.Contains(batches[0], batches[1][0]) {
		t.Fatalf("batches: %v", batches)
	}
}
