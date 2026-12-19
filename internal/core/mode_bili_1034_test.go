package core

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"

	"douyin/internal/bili"
)

// fakeBiliRecs is B站's 首页 recommendations as #1034 met them: a fresh_idx
// always answers the same cached batch.
type fakeBiliRecs struct {
	fakeBili
	batch func(fresh int) []string

	mu    sync.Mutex
	asked []int
}

func (f *fakeBiliRecs) Recommend(_ context.Context, fresh int) ([]bili.Video, error) {
	f.mu.Lock()
	f.asked = append(f.asked, fresh)
	f.mu.Unlock()
	var out []bili.Video
	for _, id := range f.batch(fresh) {
		out = append(out, bili.Video{AID: 7, BVID: id, Title: "推荐 " + id, Owner: bili.Author{MID: 9, Name: "UP"}})
	}
	return out, nil
}

func (f *fakeBiliRecs) freshAsked() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func biliRecBatch(prefix string, n int) []string {
	var ids []string
	for i := range n {
		ids = append(ids, fmt.Sprintf("BV%s%02d", prefix, i))
	}
	return ids
}

func refreshBiliHome(t *testing.T, c *Core) []string {
	t.Helper()
	var feed FeedPage
	call(t, c, "GET", "/api/v1/modes/bili/feed?channel=home", nil, &feed)
	var ids []string
	for _, it := range feed.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

// Pulling to refresh 首页 again and again brings new videos each time, not
// the same batch back (#1034).
func TestBiliHomeRefreshNeverRepeats1034(t *testing.T) {
	fake := &fakeBiliRecs{batch: func(fresh int) []string { return biliRecBatch(fmt.Sprintf("f%d", fresh), 18) }}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fake })
	c := startCore(t, Config{})

	shown := map[string]int{}
	for r := 1; r <= 5; r++ {
		ids := refreshBiliHome(t, c)
		if len(ids) == 0 {
			t.Fatalf("refresh %d: empty feed", r)
		}
		for _, id := range ids {
			if at, ok := shown[id]; ok {
				t.Fatalf("refresh %d repeats %s from refresh %d", r, id, at)
			}
			shown[id] = r
		}
	}
	if got := fake.freshAsked(); !slices.Equal(got, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("fresh_idx asked = %v, want 1..5", got)
	}
}

// A batch B站 repeats, whole or in part, is left out and topped up from the
// next one; with nothing new at all the feed keeps its last batch.
func TestBiliHomeRefreshDropsRepeatedBatches1034(t *testing.T) {
	fake := &fakeBiliRecs{batch: func(fresh int) []string {
		switch fresh {
		case 1, 2:
			return biliRecBatch("a", 18) // the cached batch, again
		case 3:
			return append(biliRecBatch("a", 10), biliRecBatch("b", 8)...)
		default:
			return biliRecBatch(fmt.Sprintf("f%d", fresh), 18)
		}
	}}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fake })
	c := startCore(t, Config{})

	if got := refreshBiliHome(t, c); !slices.Equal(got, biliRecBatch("a", 18)) {
		t.Fatalf("first load = %v", got)
	}
	// fresh 2 repeats everything and fresh 3 brings 8 new: too few, so fresh 4 tops it up.
	got := refreshBiliHome(t, c)
	if want := append(biliRecBatch("b", 8), biliRecBatch("f4", 18)...); !slices.Equal(got, want) {
		t.Fatalf("second refresh = %v, want %v", got, want)
	}

	same := &fakeBiliRecs{batch: func(int) []string { return biliRecBatch("a", 18) }}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return same })
	c = startCore(t, Config{})
	refreshBiliHome(t, c)
	if got := refreshBiliHome(t, c); len(got) != 18 {
		t.Fatalf("refresh with nothing new = %d cards, want the last batch kept", len(got))
	}
}
