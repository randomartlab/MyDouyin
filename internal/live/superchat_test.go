package live

import (
	"testing"
	"time"
)

func TestSuperChatStoreLifecycle(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var st SuperChatStore

	// Upsert two active items; newest appears first.
	if !st.Upsert(DanmakuMsg{
		ID:          "bili:1",
		Platform:    PlatformBili,
		User:        "Alice",
		Text:        "[SC ¥30] 加油",
		SuperChat:   true,
		PriceCNY:    30,
		DurationSec: 60,
		At:          now,
		ExpiresAt:   now.Add(60 * time.Second),
	}, now) {
		t.Fatal("expected first SC upsert to report newly added")
	}
	if !st.Upsert(DanmakuMsg{
		ID:          "huya:2",
		Platform:    PlatformHuya,
		User:        "Bob",
		Text:        "冲冲冲",
		SuperChat:   true,
		PriceCNY:    100,
		DurationSec: 120,
		At:          now.Add(5 * time.Second),
		ExpiresAt:   now.Add(125 * time.Second),
	}, now.Add(5*time.Second)) {
		t.Fatal("expected second SC upsert to report newly added")
	}

	vis := st.Visible(now.Add(10 * time.Second))
	if len(vis) != 2 || vis[0].ID != "huya:2" || vis[1].ID != "bili:1" {
		t.Fatalf("unexpected visible order: %+v", vis)
	}
	if vis[1].Text != "加油" {
		t.Fatalf("expected [SC ¥30] prefix stripped, got %q", vis[1].Text)
	}

	// Duplicate ID updates in place without duplicating.
	if st.Upsert(DanmakuMsg{
		ID:          "bili:1",
		Platform:    PlatformBili,
		User:        "Alice",
		Text:        "加油更新",
		SuperChat:   true,
		PriceCNY:    30,
		DurationSec: 60,
		At:          now,
		ExpiresAt:   now.Add(60 * time.Second),
	}, now.Add(12*time.Second)) {
		t.Fatal("duplicate upsert should not report newly added")
	}
	if got := len(st.Visible(now.Add(12 * time.Second))); got != 2 {
		t.Fatalf("expected 2 items after dedup, got %d", got)
	}

	// Delete revokes item and blocks stale re-insertion.
	if !st.Delete("bili:1") {
		t.Fatal("expected delete to remove bili:1")
	}
	if st.Upsert(DanmakuMsg{
		ID:        "bili:1",
		Platform:  PlatformBili,
		User:      "Alice",
		Text:      "stale",
		SuperChat: true,
		PriceCNY:  30,
		At:        now,
		ExpiresAt: now.Add(60 * time.Second),
	}, now.Add(15*time.Second)) {
		t.Fatal("revoked SC should not be re-inserted")
	}

	// Local clear hides existing items but allows subsequent new SCs.
	st.ClearLocal()
	if got := len(st.Visible(now.Add(20 * time.Second))); got != 0 {
		t.Fatalf("expected 0 visible after ClearLocal, got %d", got)
	}
	if !st.Upsert(DanmakuMsg{
		ID:          "douyu:3",
		Platform:    PlatformDouyu,
		User:        "Carol",
		Text:        "新留言",
		SuperChat:   true,
		PriceCNY:    19.9,
		DurationSec: 30,
		At:          now.Add(25 * time.Second),
		ExpiresAt:   now.Add(55 * time.Second),
	}, now.Add(25*time.Second)) {
		t.Fatal("expected new SC after ClearLocal to be visible")
	}
	vis = st.Visible(now.Add(30 * time.Second))
	if len(vis) != 1 || vis[0].ID != "douyu:3" || FormatSuperChatPrice(vis[0].PriceCNY) != "¥19.9" {
		t.Fatalf("unexpected visible after new SC: %+v", vis)
	}

	// Expiry removes item once past ExpiresAt.
	if got := len(st.Visible(now.Add(60 * time.Second))); got != 0 {
		t.Fatalf("expected 0 items after expiry, got %d", got)
	}
}
