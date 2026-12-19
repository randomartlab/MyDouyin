package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"douyin/internal/hg"
)

// #904: Hongguo's 发现 feed serves ~6 cards per ~1.6 s, one page after
// another, so refreshing into a new feed took 10-16 s of 载入中… to fill the
// screen again. A refresh now shows the cards fetched ahead the moment it is
// pressed, none of them shown before, and asks the network for nothing.
func TestHGDiscoverRefreshShowsCardsFetchedAhead(t *testing.T) {
	const winH = 760
	var (
		mu      sync.Mutex
		calls   []string // cursor per call
		blocked chan struct{}
	)
	svc := &stubHGService{discoverFn: func(ctx context.Context, channel, cursor string) (hg.Page[hg.Series], error) {
		mu.Lock()
		calls = append(calls, cursor)
		gate := blocked
		mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return hg.Page[hg.Series]{}, ctx.Err()
			}
		}
		return hgSmallDiscoverPages(channel, cursor), nil
	}}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	l := a.hg.discoverList("推荐")
	waitUntil(t, a, tt, "first page", func() bool { return l.loaded })
	applyUntilQuiet(a, tt.Frame, 500*time.Millisecond)

	before := map[string]bool{}
	for _, s := range l.items {
		before[s.ID] = true
	}
	screen := len(l.items)
	mu.Lock()
	blocked = make(chan struct{})
	callsBefore := len(calls)
	mu.Unlock()
	defer func() {
		mu.Lock()
		close(blocked)
		mu.Unlock()
	}()

	if err := tt.Click("推荐"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if len(l.items) < screen {
		t.Fatalf("refresh showed %d cards at once, want a screenful (%d)", len(l.items), screen)
	}
	for _, s := range l.items {
		if before[s.ID] {
			t.Fatalf("refresh showed %q again", s.Title)
		}
	}
	if _, ok := tt.Find(l.items[0].Title); !ok {
		t.Fatalf("the first fresh card %q is not on screen: %q", l.items[0].Title, tt.Texts())
	}
	if foot, ok := tt.Find("载入中…"); ok && foot.Y < winH {
		t.Fatalf("refresh left 载入中… on screen at %+v", foot)
	}
	mu.Lock()
	for _, cursor := range calls[callsBefore:] {
		if cursor == "" {
			mu.Unlock()
			t.Fatal("refresh restarted the feed from its first page")
		}
	}
	mu.Unlock()
}
