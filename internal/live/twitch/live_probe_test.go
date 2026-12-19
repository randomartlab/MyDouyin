package twitch

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"douyin/internal/live"
)

// TWITCH_LIVE=1 go test -run TestLiveTwitch ./internal/live/twitch -v
// probes the real Twitch: the busiest live channel found by search, its
// stream plan and first chat lines. Offline runs skip it.
func TestLiveTwitch(t *testing.T) {
	if os.Getenv("TWITCH_LIVE") == "" {
		t.Skip("set TWITCH_LIVE=1 to probe twitch.tv")
	}
	c := NewClient(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()

	rooms, err := c.SearchRooms(ctx, os.Getenv("TWITCH_QUERY")+"just chatting", 10)
	if err != nil {
		t.Fatal(err)
	}
	var pick live.SearchRoom
	for _, rm := range rooms {
		if rm.State == live.StateLive && rm.Online > pick.Online {
			pick = rm
		}
	}
	t.Logf("search: %d rooms, live pick %q (%d viewers)", len(rooms), pick.RoomID, pick.Online)
	if pick.RoomID == "" {
		t.Skip("no live channel in the search results")
	}
	st, err := c.CheckStatus(ctx, pick.RoomID)
	if err != nil || st.State != live.StateLive {
		t.Fatalf("status %+v %v", st, err)
	}
	plan, err := c.ResolveStream(ctx, live.StreamRequest{Platform: live.PlatformTwitch, RoomID: pick.RoomID, AutoHighest: true})
	if err != nil || plan.HlsURL == "" || len(plan.Qualities) == 0 {
		t.Fatalf("plan %+v %v", plan, err)
	}
	var labels []string
	for _, q := range plan.Qualities {
		labels = append(labels, q.Label)
	}
	t.Logf("plan: %q by %q in %q, qualities %s", plan.Title, plan.Anchor, plan.Category, strings.Join(labels, " | "))

	cctx, ccancel := context.WithTimeout(ctx, 15*time.Second)
	defer ccancel()
	var n int
	online := false
	cctx = live.WithDanmakuStatus(cctx, func(on bool, _ error) { online = online || on })
	_ = c.ConnectDanmaku(cctx, pick.RoomID, func(m live.DanmakuMsg) {
		if n++; n <= 3 {
			t.Logf("chat: %s: %s (#%06x)", m.User, m.Text, m.Color)
		}
		if n >= 5 {
			ccancel()
		}
	})
	t.Logf("chat online=%v, %d messages", online, n)
	if !online {
		t.Error("chat never joined")
	}
}
