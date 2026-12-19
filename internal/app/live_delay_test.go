package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	livepkg "douyin/internal/live"
	"douyin/internal/media"
)

func TestMyLiveDelaySettingsPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")

	// Normalize clamps out-of-range values and drops zeros/empty keys.
	norm := normalizeLiveRoomDelays(map[string]int{
		" Bili:1001 ": 12,
		"huya:2002":   99,
		"douyu:3003":  0,
		"douyin:4004": -5,
		"  ":          8,
	})
	if len(norm) != 2 || norm["bili:1001"] != 12 || norm["huya:2002"] != liveMaxPlaybackDelaySec {
		t.Fatalf("normalizeLiveRoomDelays unexpected: %+v", norm)
	}

	// Round-trip via app settings load/save (including mutation after save to guard map cloning).
	key := liveRoomDelayKey(livepkg.PlatformBili, "7788")
	a := &app{settingsFile: path}
	a.settingsSave.liveRoomDelays = map[string]int{key: 15}
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings first save: %v", err)
	}
	a.settingsSave.liveRoomDelays[key] = 20
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings second save: %v", err)
	}

	b := &app{settingsFile: path}
	b.loadSettings(path)
	if got := b.liveRoomDelaySec(livepkg.PlatformBili, "7788"); got != 20 {
		t.Fatalf("reloaded room delay = %d, want 20", got)
	}
	if got := b.liveRoomDelaySec(livepkg.PlatformHuya, "7788"); got != 0 {
		t.Fatalf("unrelated platform delay = %d, want 0", got)
	}
}

func TestMyLiveDelayDanmakuQueueTimingPauseOverloadAndRebase(t *testing.T) {
	t.Run("brief pause rebases and long pause stale-drops normal while preserving SC", func(t *testing.T) {
		var q liveDanmakuDelayQueue
		t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

		q.enqueue(livepkg.DanmakuMsg{ID: "n1", User: "Alice", Text: "hello"}, 5*time.Second, t0)
		q.enqueue(livepkg.DanmakuMsg{ID: "sc1", User: "Bob", Text: "superchat", SuperChat: true}, 5*time.Second, t0.Add(time.Second))

		// Before due time: nothing delivered, nextWait points to t0+5s.
		ready, wait := q.drainDue(t0.Add(3*time.Second), false)
		if len(ready) != 0 || wait != 2*time.Second {
			t.Fatalf("at +3s: ready=%d wait=%v, want 0 / 2s", len(ready), wait)
		}

		// Brief pause for 3s (<= livePauseSuspendAfter): resumes and rebases dueAt by +3s (to t0+8s).
		ready, _ = q.drainDue(t0.Add(4*time.Second), true)
		if len(ready) != 0 {
			t.Fatalf("while paused: ready=%d, want 0", len(ready))
		}
		ready, wait = q.drainDue(t0.Add(7*time.Second), false)
		if len(ready) != 0 || wait != time.Second {
			t.Fatalf("after 3s brief pause at +7s: ready=%d wait=%v, want 0 / 1s", len(ready), wait)
		}
		// At +8s, rebased normal message n1 delivers cleanly instead of being dropped.
		ready, _ = q.drainDue(t0.Add(8*time.Second), false)
		if len(ready) != 1 || ready[0].ID != "n1" {
			t.Fatalf("at +8s after rebase: ready=%+v, want [n1]", ready)
		}

		// Long pause beyond livePauseSuspendAfter does not rebase; stale normal dropped, SC kept.
		q.enqueue(livepkg.DanmakuMsg{ID: "n2", User: "Carol", Text: "stale"}, 2*time.Second, t0.Add(8*time.Second))
		q.drainDue(t0.Add(9*time.Second), true)
		ready, _ = q.drainDue(t0.Add(25*time.Second), false)
		if len(ready) != 1 || ready[0].ID != "sc1" {
			t.Fatalf("after long pause stale drop: ready=%+v, want [sc1]", ready)
		}
	})

	t.Run("sustained overload does not starve normal messages approaching delivery", func(t *testing.T) {
		var q liveDanmakuDelayQueue
		t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

		// Simulate 30s delay at 60 msg/s (1800 normal messages > liveMaxDelayedDanmaku),
		// plus a SuperChat arriving while queue is already full.
		for i := range liveMaxDelayedDanmaku + 300 {
			at := t0.Add(time.Duration(i) * 16 * time.Millisecond)
			q.enqueue(livepkg.DanmakuMsg{ID: fmt.Sprintf("m%d", i), Text: "hi"}, 30*time.Second, at)
		}
		q.enqueue(livepkg.DanmakuMsg{ID: "vip-sc", Text: "keep me", SuperChat: true}, 30*time.Second, t0.Add(29*time.Second))

		// Earliest admitted message m0 must STILL be delivered right at t0+30s (not evicted!).
		ready, _ := q.drainDue(t0.Add(30*time.Second), false)
		if len(ready) == 0 || ready[0].ID != "m0" {
			t.Fatalf("overload starved earliest normal message m0: got %d ready", len(ready))
		}
		// Advance past all remaining messages and verify the SuperChat was retained.
		var sawSC bool
		for step := 1; step <= 60; step++ {
			batch, _ := q.drainDue(t0.Add(30*time.Second+time.Duration(step)*time.Second), false)
			for _, m := range batch {
				if m.ID == "vip-sc" {
					sawSC = true
				}
			}
		}
		if !sawSC {
			t.Fatal("overload dropped SuperChat")
		}
	})
}

type fakeDelayWatchdogEngine struct {
	fakeLiveVideoPlayer
	ready     bool
	buffering bool
	pictures  uint64
}

func (e *fakeDelayWatchdogEngine) PictureCount() uint64 { return e.pictures }
func (e *fakeDelayWatchdogEngine) Ready() bool          { return e.ready }
func (e *fakeDelayWatchdogEngine) Ended() bool          { return false }
func (e *fakeDelayWatchdogEngine) Buffering() bool      { return e.buffering }
func (e *fakeDelayWatchdogEngine) Muted() bool          { return e.muted }

func TestMyLiveDelayWatchdogSuppressesStallWhileBuffering(t *testing.T) {
	eng := &fakeDelayWatchdogEngine{ready: true, pictures: 1}
	delayBuffering := true
	p := &streamPlayer{
		engine:     eng,
		room:       true,
		delayBufFn: func() bool { return delayBuffering },
	}
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	// Simulate 30 seconds of unmuted live playback with frozen first picture while
	// the proxy is intentionally accumulating the 30s delay buffer.
	for sec := 0; sec <= 30; sec++ {
		p.watchState(t0.Add(time.Duration(sec)*time.Second), true, false, false, time.Second, 1)
		if p.err != nil {
			t.Fatalf("unexpected stall error at +%ds during delay buffering: %v", sec, p.err)
		}
	}
	// Once delay buffering completes, a genuine picture stall must still fire after livePictureTimeout.
	delayBuffering = false
	for sec := 31; sec <= 40; sec++ {
		p.watchState(t0.Add(time.Duration(sec)*time.Second), true, false, false, time.Second, 1)
	}
	if p.err == nil {
		t.Fatal("expected stall error once delay buffering finished and picture remained frozen")
	}
}

func TestMyLiveDelaySetReloadRestoreAndDanmakuSync(t *testing.T) {
	env := newMyLiveTestEnv(t)
	var mu sync.Mutex
	var seenDelays []time.Duration
	origOpen := env.a.openLiveStream
	env.a.openLiveStream = func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error) {
		mu.Lock()
		seenDelays = append(seenDelays, opts.LiveDelay)
		mu.Unlock()
		return origOpen(ctx, rawURL, opts, native)
	}
	waitOpenCount := func(want int) time.Duration {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			env.settle()
			mu.Lock()
			n := len(seenDelays)
			var last time.Duration
			if n > 0 {
				last = seenDelays[n-1]
			}
			mu.Unlock()
			if n >= want {
				return last
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d stream opens", want)
		return 0
	}

	env.tt.Key(ui.Cmd, ui.Key5)
	env.settle()
	cell := env.a.ml.cells[0]
	env.a.liveOpenRoomForCell(cell, livepkg.PlatformBili, "10086", "", "", "", "")
	waitOpenCount(1)
	if cell.delaySec != 0 {
		t.Fatalf("initial delaySec = %d, want 0", cell.delaySec)
	}

	// Toggle delay popover via liveToggleDelayMenu (bound to KeyD).
	env.a.liveToggleDelayMenu(cell)
	if cell.menuOpen != "delay" {
		t.Fatalf("menuOpen after toggle = %q, want delay", cell.menuOpen)
	}
	env.a.liveToggleDelayMenu(cell)
	if cell.menuOpen != "" {
		t.Fatalf("menuOpen after second toggle = %q, want empty", cell.menuOpen)
	}

	// Set 5s playback delay: persists, reloads stream with LiveDelay=5s, and holds danmaku.
	env.a.liveSetRoomDelayForCell(cell, 5)
	if lastDelay := waitOpenCount(2); lastDelay != 5*time.Second {
		t.Fatalf("stream opened with LiveDelay = %v, want 5s", lastDelay)
	}
	if cell.delaySec != 5 || env.a.liveRoomDelaySec(livepkg.PlatformBili, "10086") != 5 {
		t.Fatalf("unexpected delay state: cell=%d saved=%d", cell.delaySec, env.a.liveRoomDelaySec(livepkg.PlatformBili, "10086"))
	}

	// Incoming danmaku waits 5s; re-selecting the active preset (5s) must be a no-op and keep queue intact.
	beforeCount := len(cell.messages)
	env.a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{
		Platform: livepkg.PlatformBili,
		ID:       "delayed-1",
		User:     "Viewer",
		Text:     "delayed hello",
	})
	env.a.liveSetRoomDelayForCell(cell, 5) // unchanged preset: must not reset queue or reload
	mu.Lock()
	opensAfterNoop := len(seenDelays)
	mu.Unlock()
	if opensAfterNoop != 2 {
		t.Fatalf("unchanged delay triggered redundant stream reload: opens=%d", opensAfterNoop)
	}

	// Self-sent echo is deduplicated immediately before enqueueing.
	cell.echoed = append(cell.echoed, "self-1")
	env.a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{
		Platform: livepkg.PlatformBili,
		ID:       "self-1",
		User:     "Me",
		Text:     "my msg",
	})

	env.advance(3 * time.Second)
	if len(cell.messages) != beforeCount {
		t.Fatalf("danmaku delivered too early at +3s: got %d msgs, want %d", len(cell.messages), beforeCount)
	}
	env.advance(2500 * time.Millisecond)
	if len(cell.messages) != beforeCount+1 || cell.messages[len(cell.messages)-1].Text != "delayed hello" {
		t.Fatalf("danmaku not delivered after 5s delay (or self-echo leaked): %+v", cell.messages)
	}

	// Reopen another room then return to bili:10086: saved 5s delay is automatically restored.
	env.a.liveOpenRoomForCell(cell, livepkg.PlatformHuya, "22222", "", "", "", "")
	waitOpenCount(3)
	if cell.delaySec != 0 {
		t.Fatalf("different room delaySec = %d, want 0", cell.delaySec)
	}
	env.a.liveOpenRoomForCell(cell, livepkg.PlatformBili, "10086", "", "", "", "")
	if restoredDelay := waitOpenCount(4); restoredDelay != 5*time.Second || cell.delaySec != 5 {
		t.Fatalf("restored room delaySec=%d streamLiveDelay=%v, want 5 / 5s", cell.delaySec, restoredDelay)
	}

	// Resetting delay back to 0 clears persisted entry.
	env.a.liveSetRoomDelayForCell(cell, 0)
	waitOpenCount(5)
	if got := env.a.liveRoomDelaySec(livepkg.PlatformBili, "10086"); got != 0 {
		t.Fatalf("reset delay = %d, want 0", got)
	}
	if len(env.a.settingsSave.liveRoomDelays) != 0 {
		t.Fatalf("expected empty liveRoomDelays map after reset, got %+v", env.a.settingsSave.liveRoomDelays)
	}
}

func TestMyLiveDelaySuperChatFollowsDelayedPicture(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.tt.Key(ui.Cmd, ui.Key5)
	env.settle()
	cell := env.a.ml.cells[0]
	env.a.liveOpenRoomForCell(cell, livepkg.PlatformBili, "10086", "", "", "", "")
	env.settle()
	env.a.liveSetRoomDelayForCell(cell, 10)
	env.settle()

	t0 := env.a.clockNow()
	// 8 s left on the live edge, less than the 10 s delay.
	env.a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{
		ID: "bili:1", Platform: livepkg.PlatformBili, User: "老板", Text: "[SC ¥30] 快结束的",
		SuperChat: true, PriceCNY: 30, DurationSec: 60,
		At: t0.Add(-52 * time.Second), ExpiresAt: t0.Add(8 * time.Second),
	})
	env.a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{
		ID: "bili:2", Platform: livepkg.PlatformBili, User: "粉丝", Text: "[SC ¥50] 被撤回的",
		SuperChat: true, PriceCNY: 50, DurationSec: 60,
		At: t0, ExpiresAt: t0.Add(60 * time.Second),
	})
	env.advance(time.Second)
	env.a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{
		ID: "bili:2", Platform: livepkg.PlatformBili, SuperChat: true, SuperChatDelete: true,
	})

	if vis := cell.sc.Visible(env.a.clockNow()); len(vis) != 0 {
		t.Fatalf("SC shown before the delayed picture reached it: %+v", vis)
	}
	env.advance(9500 * time.Millisecond) // t0+10.5s
	if vis := cell.sc.Visible(env.a.clockNow()); len(vis) != 2 {
		t.Fatalf("at +10.5s want both SCs on the delayed panel, got %+v", vis)
	}
	env.advance(time.Second) // t0+11.5s: the revoke reaches the delayed picture
	if vis := cell.sc.Visible(env.a.clockNow()); len(vis) != 1 || vis[0].ID != "bili:1" {
		t.Fatalf("at +11.5s want only bili:1 after the delayed revoke, got %+v", vis)
	}
	env.advance(6 * time.Second) // t0+17.5s: still inside 8 s + 10 s delay
	if vis := cell.sc.Visible(env.a.clockNow()); len(vis) != 1 {
		t.Fatalf("SC expired on the live-edge clock instead of the delayed one: %+v", vis)
	}
	env.advance(time.Second) // t0+18.5s
	if vis := cell.sc.Visible(env.a.clockNow()); len(vis) != 0 {
		t.Fatalf("SC outlived its delayed expiry: %+v", vis)
	}
}
