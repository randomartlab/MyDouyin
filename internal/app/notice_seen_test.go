package app

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"douyin/internal/dy"
)

type fakeNoticeServer struct {
	mu           sync.Mutex
	secUID       string
	nickname     string
	unread       int
	noticesJSON  string
	markReadReqs []string
	selfGate     chan struct{}
}

func (s *fakeNoticeServer) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/aweme/v1/web/user/profile/self/":
		s.mu.Lock()
		gate := s.selfGate
		secUID, nick := s.secUID, s.nickname
		s.mu.Unlock()
		if gate != nil {
			<-gate
		}
		_, _ = fmt.Fprintf(w, `{"status_code":0,"user":{"sec_uid":%q,"uid":"100","nickname":%q}}`, secUID, nick)
	case "/aweme/v1/web/user/following/list/", "/aweme/v1/web/watch_later/list/":
		_, _ = io.WriteString(w, `{"status_code":0,"has_more":0}`)
	case "/aweme/v1/web/notice/count/":
		s.mu.Lock()
		u := s.unread
		s.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"status_code":0,"notice_count":[{"group":960,"count":%d}]}`, u)
	case "/aweme/v1/web/notice/":
		s.mu.Lock()
		s.markReadReqs = append(s.markReadReqs, r.URL.Query().Get("is_mark_read"))
		body := s.noticesJSON
		s.mu.Unlock()
		_, _ = io.WriteString(w, body)
	default:
		_, _ = io.WriteString(w, `{"status_code":0}`)
	}
}

func noticeListJSON(items ...struct {
	id   string
	ts   int64
	desc string
}) string {
	out := `{"status_code":0,"has_more":0,"max_time":0,"notice_list_v2":[`
	for i, it := range items {
		if i > 0 {
			out += ","
		}
		out += fmt.Sprintf(`{"nid_str":%q,"type":41,"create_time":%d,"aweme_id":"v1","digg":{"digg_type":1,"from_user":[{"sec_uid":"u-other","nickname":"访客"}],"aweme":{"desc":%q}}}`, it.id, it.ts, it.desc)
	}
	return out + `]}`
}

func newNoticeTestApp(t *testing.T, c *dy.Client, settingsFile string) *app {
	t.Helper()
	none := func() ([]dy.Video, error) { return nil, nil }
	a := withRoots(&app{
		c:            c,
		pages:        []*page{{title: "推荐", next: none}},
		settingsFile: settingsFile,
		posted:       make(chan func(), 64),
	})
	a.feed.next, a.picks.next = none, none
	t.Cleanup(a.flushDiskWriters)
	return a
}

// #461: Opening notifications sends is_mark_read=1 and persists a per-account
// watermark so restarting the app does not re-light the red dot for already-
// viewed notices, while genuinely new notices light it immediately.
func TestNoticeSeenPersistsAcrossRestartsAndDetectsNewNotices(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	settingsFile := filepath.Join(t.TempDir(), "settings.json")

	srv := &fakeNoticeServer{
		secUID:   "sec-acc-1",
		nickname: "大号",
		unread:   3,
		noticesJSON: noticeListJSON(
			struct {
				id   string
				ts   int64
				desc string
			}{id: "n-10", ts: 1700001000, desc: "作品一"},
		),
	}
	c, _ := fakeDouyin(t, srv.handler)

	// Run 1: initial launch lights the red dot with 3.
	a1 := newNoticeTestApp(t, c, settingsFile)
	a1.loadAccount()
	waitPosted(t, a1, func() bool { return a1.me.ID == "sec-acc-1" })
	if a1.unread != 3 {
		t.Fatalf("initial unread = %d, want 3", a1.unread)
	}

	// User opens notifications: clears red dot, sends is_mark_read=1, and saves watermark.
	// Simulate Douyin's /notice/count/ continuing to return 3 even after is_mark_read=1.
	a1.openNotes()
	waitPosted(t, a1, func() bool { return a1.notes != nil && !a1.notes.fetching && len(a1.notes.items) == 1 })
	if a1.unread != 0 {
		t.Fatalf("unread after openNotes = %d, want 0", a1.unread)
	}
	srv.mu.Lock()
	flags := append([]string(nil), srv.markReadReqs...)
	srv.mu.Unlock()
	if len(flags) == 0 || flags[0] != "1" {
		t.Fatalf("openNotes mark_read flags = %v, want first=1", flags)
	}

	// Run 2 (simulated restart): same unread=3 and same latest notice -> red dot stays off.
	a1.flushDiskWriters() // as quitting does
	a2 := newNoticeTestApp(t, c, settingsFile)
	a2.loadAccount()
	waitPosted(t, a2, func() bool { return a2.me.ID == "sec-acc-1" })
	if a2.unread != 0 {
		t.Fatalf("after restart with unchanged notices: unread = %d, want 0", a2.unread)
	}

	// Run 3: server count rises above baseline (3 -> 5) -> red dot lights up with delta (2).
	srv.mu.Lock()
	srv.unread = 5
	srv.mu.Unlock()
	a2.flushDiskWriters() // as quitting does
	a3 := newNoticeTestApp(t, c, settingsFile)
	a3.loadAccount()
	waitPosted(t, a3, func() bool { return a3.me.ID == "sec-acc-1" })
	if a3.unread != 2 {
		t.Fatalf("after count increase 3->5: unread = %d, want 2", a3.unread)
	}

	// Run 4: server count stays at baseline (3), but a newer notice timestamp arrived -> lights up.
	srv.mu.Lock()
	srv.unread = 3
	srv.noticesJSON = noticeListJSON(
		struct {
			id   string
			ts   int64
			desc string
		}{id: "n-11", ts: 1700002000, desc: "新作品"},
		struct {
			id   string
			ts   int64
			desc string
		}{id: "n-10", ts: 1700001000, desc: "作品一"},
	)
	srv.mu.Unlock()
	a3.flushDiskWriters() // as quitting does
	a4 := newNoticeTestApp(t, c, settingsFile)
	a4.loadAccount()
	waitPosted(t, a4, func() bool { return a4.me.ID == "sec-acc-1" })
	if a4.unread != 1 {
		t.Fatalf("after newer notice timestamp at same count: unread = %d, want 1", a4.unread)
	}

	// Run 5: same timestamp as watermark (1700001000) with a newer ID -> lights up.
	srv.mu.Lock()
	srv.unread = 3
	srv.noticesJSON = noticeListJSON(
		struct {
			id   string
			ts   int64
			desc string
		}{id: "n-10b", ts: 1700001000, desc: "同秒新赞"},
		struct {
			id   string
			ts   int64
			desc string
		}{id: "n-10", ts: 1700001000, desc: "作品一"},
	)
	srv.mu.Unlock()
	a4.flushDiskWriters() // as quitting does
	a5 := newNoticeTestApp(t, c, settingsFile)
	a5.loadAccount()
	waitPosted(t, a5, func() bool { return a5.me.ID == "sec-acc-1" })
	if a5.unread != 1 {
		t.Fatalf("after same-second newer notice ID: unread = %d, want 1", a5.unread)
	}

	// Run 6: server unread drops to 0 (clears baseline to 0), then rises to 1 -> lights up.
	srv.mu.Lock()
	srv.unread = 0
	srv.mu.Unlock()
	a5.flushDiskWriters() // as quitting does
	a6 := newNoticeTestApp(t, c, settingsFile)
	a6.loadAccount()
	waitPosted(t, a6, func() bool { return a6.me.ID == "sec-acc-1" })
	if a6.unread != 0 {
		t.Fatalf("unread when server=0: %d, want 0", a6.unread)
	}
	srv.mu.Lock()
	srv.unread = 1
	srv.mu.Unlock()
	a6.flushDiskWriters() // as quitting does
	a7 := newNoticeTestApp(t, c, settingsFile)
	a7.loadAccount()
	waitPosted(t, a7, func() bool { return a7.me.ID == "sec-acc-1" })
	if a7.unread != 1 {
		t.Fatalf("after 0->1 rise: unread = %d, want 1", a7.unread)
	}
}

// #461: Watermarks are isolated per sec_uid and resetAccount clears per-account
// unread tracking so switching accounts neither leaks nor hides red dots.
func TestNoticeSeenPerAccountIsolationAndSwitchReset(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	settingsFile := filepath.Join(t.TempDir(), "settings.json")

	srv := &fakeNoticeServer{
		secUID:   "sec-A",
		nickname: "账号A",
		unread:   4,
		noticesJSON: noticeListJSON(
			struct {
				id   string
				ts   int64
				desc string
			}{id: "a-1", ts: 1700000500, desc: "A作品"},
		),
	}
	c, _ := fakeDouyin(t, srv.handler)

	a := newNoticeTestApp(t, c, settingsFile)
	a.accounts.List = []dy.Account{
		{Session: "", SecUID: "sec-A", Name: "账号A"},
		{Session: "acc-b", SecUID: "sec-B", Name: "账号B"},
	}

	// Account A views notices -> cleared and persisted under sec-A.
	a.loadAccount()
	waitPosted(t, a, func() bool { return a.me.ID == "sec-A" })
	a.openNotes()
	waitPosted(t, a, func() bool { return a.notes != nil && !a.notes.fetching && len(a.notes.items) == 1 })

	// Switch to Account B: resetAccount clears rawUnread / notesOpened / notesReadSynced.
	a.resetAccount()
	if a.unread != 0 || a.rawUnread != 0 || a.notesOpened || a.notesReadSynced {
		t.Fatalf("resetAccount left notice state: unread=%d raw=%d opened=%v synced=%v", a.unread, a.rawUnread, a.notesOpened, a.notesReadSynced)
	}
	a.accounts.Current = "acc-b"
	srv.mu.Lock()
	srv.secUID, srv.nickname, srv.unread = "sec-B", "账号B", 2
	srv.mu.Unlock()

	a.loadAccount()
	waitPosted(t, a, func() bool { return a.me.ID == "sec-B" })
	if a.unread != 2 {
		t.Fatalf("account B unread = %d, want 2 (must not inherit account A watermark)", a.unread)
	}

	// Switch back to Account A: red dot remains cleared.
	a.resetAccount()
	a.accounts.Current = ""
	srv.mu.Lock()
	srv.secUID, srv.nickname, srv.unread = "sec-A", "账号A", 4
	srv.mu.Unlock()
	a.loadAccount()
	waitPosted(t, a, func() bool { return a.me.ID == "sec-A" })
	if a.unread != 0 {
		t.Fatalf("switching back to account A: unread = %d, want 0", a.unread)
	}
}

// #461: Clicking notifications before loadAccount finishes still keeps the red
// dot off and persists the post-read baseline and notice watermark.
func TestOpenNotesBeforeLoadAccountFinishesPersistsWatermark(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	settingsFile := filepath.Join(t.TempDir(), "settings.json")

	gate := make(chan struct{})
	srv := &fakeNoticeServer{
		secUID:   "sec-race",
		nickname: "快手点消息",
		unread:   2,
		selfGate: gate,
		noticesJSON: noticeListJSON(
			struct {
				id   string
				ts   int64
				desc string
			}{id: "n-race", ts: 1700009000, desc: "热评"},
		),
	}
	c, _ := fakeDouyin(t, srv.handler)

	a1 := newNoticeTestApp(t, c, settingsFile)
	a1.loadAccount()

	// Open notifications and finish loading first page before Self() unblocks.
	a1.openNotes()
	waitPosted(t, a1, func() bool { return a1.notes != nil && !a1.notes.fetching && len(a1.notes.items) == 1 })

	close(gate)
	waitPosted(t, a1, func() bool { return a1.me.ID == "sec-race" })
	if a1.unread != 0 {
		t.Fatalf("unread after late loadAccount = %d, want 0", a1.unread)
	}

	// Verify persisted watermark survives restart.
	srv.mu.Lock()
	srv.selfGate = nil
	srv.mu.Unlock()
	a1.flushDiskWriters() // as quitting does
	a2 := newNoticeTestApp(t, c, settingsFile)
	a2.loadAccount()
	waitPosted(t, a2, func() bool { return a2.me.ID == "sec-race" })
	if a2.unread != 0 {
		t.Fatalf("after restart: unread = %d, want 0", a2.unread)
	}
	entry := readNoticeSeenFile(a2.noticeSeenFile())["sec-race"]
	if !entry.Seen || entry.LatestID != "n-race" || entry.LatestTime != time.Unix(1700009000, 0).Unix() || entry.UnreadBaseline != 2 {
		t.Fatalf("persisted entry = %+v, want Seen=true LatestID=n-race UnreadBaseline=2", entry)
	}
}
