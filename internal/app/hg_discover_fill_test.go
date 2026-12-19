package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/hg"
)

// hgSmallDiscoverPages serves Discover as Hongguo's cell/change feed does:
// six cards a page, with a next cursor that never runs out (#904).
func hgSmallDiscoverPages(channel, cursor string) hg.Page[hg.Series] {
	page := 0
	if n, ok := strings.CutPrefix(cursor, "p"); ok {
		page, _ = strconv.Atoi(n)
	}
	items := make([]hg.Series, hgSmallDiscoverPageSize)
	for i := range items {
		items[i] = hg.Series{
			ID:    fmt.Sprintf("%d%03d%d", len(channel), page, i),
			Title: fmt.Sprintf("%s第%d页剧%d", channel, page, i),
			Score: "1万热度",
		}
	}
	return hg.Page[hg.Series]{Items: items, HasMore: true, Cursor: "p" + strconv.Itoa(page+1)}
}

const hgSmallDiscoverPageSize = 6

// applyUntilQuiet applies results until none arrives for quiet.
func applyUntilQuiet(a *app, frame func(), quiet time.Duration) {
	for {
		select {
		case fn := <-a.posted:
			fn()
			frame()
		case <-time.After(quiet):
			return
		}
	}
}

// Hongguo's Discover pages hold ~6 cards and take ~1.3 s each, strictly one
// after another (#904). The grid must stop asking once its cards reach past
// the window, not chain pages until rows far below the fold are filled.
func TestHGDiscoverStopsLoadingOnceScreenIsFull(t *testing.T) {
	const winH = 760
	svc := &stubHGService{discoverFn: func(_ context.Context, channel, cursor string) (hg.Page[hg.Series], error) {
		return hgSmallDiscoverPages(channel, cursor), nil
	}}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	l := a.hg.discoverList("推荐")
	waitUntil(t, a, tt, "first page", func() bool { return l.loaded })
	applyUntilQuiet(a, tt.Frame, 500*time.Millisecond)

	if l.loading {
		t.Fatal("still loading after the screen filled")
	}
	// A card the list did not build lies past its overscan, below the window.
	first, _ := tt.Find(l.items[0].Title)
	if last, ok := tt.Find(l.items[len(l.items)-1].Title); ok && last.Y+first.H < winH {
		t.Fatalf("screen not filled: %d cards, last card at %+v", len(l.items), last)
	}
	// The page before the last one must have ended near the window; any page
	// asked for after the cards already reached well below it was wasted.
	prev, ok := tt.Find(l.items[len(l.items)-1-hgSmallDiscoverPageSize].Title)
	if !ok || prev.Y+first.H > winH+autoLoadMargin {
		t.Fatalf("loaded %d cards for an %d px window: a page ending at %+v was already off screen", len(l.items), winH, prev)
	}
	t.Logf("screen filled with %d cards", len(l.items))

	// Scrolling to the end still pages on.
	before := len(l.items)
	for range 3 {
		tt.Wheel(600, 400, 0, 5000)
		tt.Advance(time.Second)
		tt.Frame()
		applyUntilQuiet(a, tt.Frame, 200*time.Millisecond)
	}
	if len(l.items) <= before {
		t.Fatalf("scrolling to the end loaded nothing: %d cards", len(l.items))
	}
}

// Switching tabs and pressing the current one again to refresh, faster than
// the pages come, leaves each tab with its own newest page however late the
// pages it replaced answer.
func TestHGDiscoverRapidTabSwitchKeepsNewestPagePerTab(t *testing.T) {
	var (
		mu    sync.Mutex
		block bool
		calls []string // channel per call number
		gates = map[int]chan struct{}{}
	)
	svc := &stubHGService{discoverFn: func(ctx context.Context, channel, _ string) (hg.Page[hg.Series], error) {
		mu.Lock()
		n := len(calls)
		calls = append(calls, channel)
		var gate chan struct{}
		if block {
			gate = make(chan struct{})
			gates[n] = gate
		}
		mu.Unlock()
		if gate != nil {
			<-gate
		}
		items := []hg.Series{{ID: fmt.Sprintf("9%03d", n), Title: fmt.Sprintf("%s第%d次", channel, n)}}
		return hg.Page[hg.Series]{Items: items}, nil
	}}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	waitUntil(t, a, tt, "tabs loaded", func() bool {
		for _, ch := range hgDiscoverChannels {
			if !a.hg.discoverList(ch).loaded {
				return false
			}
		}
		return true
	})
	mu.Lock()
	block = true
	mu.Unlock()

	clicks := []string{"真人剧", "真人剧", "真人剧", "漫剧", "漫剧", "推荐", "漫剧"}
	for _, tab := range clicks {
		if err := tt.Click(tab); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	mu.Lock()
	newest := map[string]int{}
	var order []int
	for n := range gates {
		newest[calls[n]] = max(newest[calls[n]], n)
		order = append(order, n)
	}
	mu.Unlock()
	if len(order) != 3 || newest["真人剧"] == 0 || newest["漫剧"] == 0 {
		t.Fatalf("want two 真人剧 refreshes and one 漫剧 refresh, got calls %v", order)
	}
	// Answer newest first, so a superseded page lands last.
	slices.Sort(order)
	for _, n := range slices.Backward(order) {
		mu.Lock()
		close(gates[n])
		mu.Unlock()
		applyUntilQuiet(a, tt.Frame, 100*time.Millisecond)
	}
	for ch, n := range newest {
		l := a.hg.discoverList(ch)
		if l.loading || len(l.items) != 1 || l.items[0].ID != fmt.Sprintf("9%03d", n) {
			t.Fatalf("%s: loading=%v items=%+v, want only call %d", ch, l.loading, l.items, n)
		}
	}
	if a.hg.discChannel != "漫剧" || !tt.HasText(fmt.Sprintf("漫剧第%d次", newest["漫剧"])) {
		t.Fatalf("漫剧 not showing its newest page: %q", tt.Texts())
	}
}
