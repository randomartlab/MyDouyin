package companion

import (
	"context"
	"testing"
	"time"

	"douyin/internal/hub"
)

// #1026: the desktop's stale 继续播放 left ep 60 on its timeline after the
// phone reached ep 90. Syncing both ways keeps ep 90 on both, and again.
func TestHistorySyncKeepsTheFurthestDramaBothWays(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	desk, _ := hub.OpenLog("")
	desk.Record(hub.Item{Source: hub.Hongguo, ID: "s", Title: "剧", Episode: 60, Progress: 5 * time.Second, WatchedAt: t0.Add(time.Hour)})
	desk.Record(hub.Item{Source: hub.Hongguo, ID: "same", Episode: 7, Progress: 30 * time.Second, WatchedAt: t0.Add(time.Hour)})
	_, c := startPair(t, Handlers{History: desk})

	phone, _ := hub.OpenLog("")
	phone.Record(hub.Item{Source: hub.Hongguo, ID: "s", Episode: 90, Progress: 20 * time.Second, WatchedAt: t0})
	phone.Record(hub.Item{Source: hub.Hongguo, ID: "same", Episode: 7, Progress: 90 * time.Second, WatchedAt: t0})

	for range 2 {
		merged, err := c.SyncHistory(context.Background(), phone.Recent(0))
		if err != nil {
			t.Fatal(err)
		}
		phone.RecordBatch(merged)
		for name, l := range map[string]*hub.Log{"desktop": desk, "phone": phone} {
			if it, _ := l.Get(hub.Hongguo, "s"); it.Episode != 90 || it.Progress != 20*time.Second || it.Title != "剧" {
				t.Fatalf("%s s = %+v, want ep 90 @ 20s", name, it)
			}
			if it, _ := l.Get(hub.Hongguo, "same"); it.Episode != 7 || it.Progress != 90*time.Second {
				t.Fatalf("%s same = %+v, want ep 7 @ 90s", name, it)
			}
		}
	}
}
