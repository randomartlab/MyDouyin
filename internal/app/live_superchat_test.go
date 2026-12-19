package app

import (
	"testing"
	"time"

	livepkg "douyin/internal/live"
)

func TestMyLiveSuperChatPanelBackfillLiveDeleteAndClear(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	a := &app{now: func() time.Time { return now }}
	l := newLiveApp()
	a.ml = l
	cell := l.cells[0]
	cell.platform = livepkg.PlatformBili
	cell.roomID = "10001"
	cell.state = livepkg.StateLive

	// 1. Backfill SC populates SC store without spamming chat drawer or scrolling bullets.
	a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{
		ID:                "bili:10",
		Platform:          livepkg.PlatformBili,
		User:              "历史粉",
		Text:              "[SC ¥30] 进房前发的",
		SuperChat:         true,
		SuperChatBackfill: true,
		PriceCNY:          30,
		DurationSec:       60,
		At:                now,
		ExpiresAt:         now.Add(60 * time.Second),
	})
	if len(cell.messages) != 0 || len(cell.bullets) != 0 {
		t.Fatalf("backfill SC should not append to chat/bullets: msgs=%d bullets=%d", len(cell.messages), len(cell.bullets))
	}
	if vis := cell.sc.Visible(now); len(vis) != 1 || vis[0].ID != "bili:10" {
		t.Fatalf("expected 1 backfilled SC in store, got %+v", vis)
	}

	// 2. Real-time SC enters SC store, chat drawer, and scrolling bullets once; duplicates do not spam.
	liveSC := livepkg.DanmakuMsg{
		ID:          "huya:20",
		Platform:    livepkg.PlatformHuya,
		User:        "新老板",
		Text:        "精彩操作",
		SuperChat:   true,
		PriceCNY:    100,
		DurationSec: 120,
		At:          now.Add(5 * time.Second),
		ExpiresAt:   now.Add(125 * time.Second),
	}
	a.liveHandleDanmakuForCell(cell, liveSC)
	a.liveHandleDanmakuForCell(cell, liveSC) // duplicate push / WUP refresh must not spam chat/bullets
	if len(cell.messages) != 1 || len(cell.bullets) != 1 {
		t.Fatalf("real-time SC should appear once in chat and bullets: msgs=%d bullets=%d", len(cell.messages), len(cell.bullets))
	}
	if vis := cell.sc.Visible(now.Add(5 * time.Second)); len(vis) != 2 || vis[0].ID != "huya:20" {
		t.Fatalf("expected 2 SCs newest-first, got %+v", vis)
	}

	// 3. Delete event removes SC from store without adding blank chat entries.
	a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{
		ID:              "bili:10",
		Platform:        livepkg.PlatformBili,
		SuperChat:       true,
		SuperChatDelete: true,
	})
	if len(cell.messages) != 1 {
		t.Fatalf("delete event should not append to chat messages, got %d", len(cell.messages))
	}
	if vis := cell.sc.Visible(now.Add(6 * time.Second)); len(vis) != 1 || vis[0].ID != "huya:20" {
		t.Fatalf("expected bili:10 deleted, got %+v", vis)
	}

	// 4. Esc prefers focused/visible cell and ignores hidden slots when another slot is maximized.
	l.cells[1].scOpen = true
	l.maximizedSlot = 0
	cell.scOpen = true
	a.liveEscape()
	if cell.scOpen {
		t.Fatal("expected liveEscape to close focused cell's expanded SC panel")
	}
	if !l.cells[1].scOpen {
		t.Fatal("hidden slot SC state should remain untouched when slot 0 is maximized")
	}
	a.liveEscape()
	if l.maximizedSlot != -1 {
		t.Fatalf("second Esc should exit maximize instead of targeting hidden slot, got maximizedSlot=%d", l.maximizedSlot)
	}

	// 5. Clearing room resets SC store.
	cell.clearRoom()
	if vis := cell.sc.Visible(now.Add(6 * time.Second)); len(vis) != 0 {
		t.Fatalf("expected SC store reset on clearRoom, got %+v", vis)
	}
}
