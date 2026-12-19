package app

import (
	"encoding/json"
	"os"
	"path/filepath"

	"douyin/internal/dy"
)

// noticeSeenEntry remembers the Douyin notification watermark last viewed by
// an account so the red dot stays cleared across app restarts even when
// Douyin's /notice/count/ keeps returning counts for un-fetched notice groups
// or ignores read-ack (#461).
type noticeSeenEntry struct {
	Seen           bool   `json:"seen,omitempty"`
	UnreadBaseline int    `json:"unread_baseline"`
	LatestTime     int64  `json:"latest_time,omitempty"`
	LatestID       string `json:"latest_id,omitempty"`
}

func (a *app) currentAccountID() string {
	if a.me.ID != "" {
		return a.me.ID
	}
	for _, acc := range a.accounts.List {
		if acc.Session == a.accounts.Current && acc.SecUID != "" {
			return acc.SecUID
		}
	}
	return ""
}

func (a *app) noticeSeenFile() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(a.settingsFile), "notice-seen.json")
}

func readNoticeSeenFile(file string) map[string]noticeSeenEntry {
	out := map[string]noticeSeenEntry{}
	if file == "" {
		return out
	}
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func (a *app) ensureNoticeSeen() map[string]noticeSeenEntry {
	if a.noticeSeen == nil {
		a.noticeSeen = readNoticeSeenFile(a.noticeSeenFile())
	}
	return a.noticeSeen
}

func (a *app) saveNoticeSeen() {
	file := a.noticeSeenFile()
	if file == "" || a.noticeSeen == nil {
		return
	}
	if len(a.accounts.List) > 0 {
		keep := map[string]bool{}
		if a.me.ID != "" {
			keep[a.me.ID] = true
		}
		for _, acc := range a.accounts.List {
			if acc.SecUID != "" {
				keep[acc.SecUID] = true
			}
		}
		for id := range a.noticeSeen {
			if !keep[id] {
				delete(a.noticeSeen, id)
			}
		}
	}
	b, _ := json.Marshal(a.noticeSeen)
	a.saveInBackground(file, "notice seen", b)
}

func (a *app) markNoticesSeen(accountID string, rawUnread int, ns []dy.Notice) {
	if accountID == "" {
		return
	}
	m := a.ensureNoticeSeen()
	entry := m[accountID]
	entry.Seen = true
	if rawUnread >= 0 {
		entry.UnreadBaseline = rawUnread
	}
	if latestTime, latestID := newestNoticeMark(ns); latestTime > entry.LatestTime || (latestTime == entry.LatestTime && latestID != "" && latestID != entry.LatestID) {
		entry.LatestTime = latestTime
		entry.LatestID = latestID
	}
	m[accountID] = entry
	a.saveNoticeSeen()
}

func (a *app) applyLoadedUnread(accountID string, rawUnread int, topNotices []dy.Notice) int {
	if rawUnread <= 0 {
		if accountID != "" {
			m := a.ensureNoticeSeen()
			if entry, ok := m[accountID]; ok && entry.Seen && entry.UnreadBaseline != 0 {
				entry.UnreadBaseline = 0
				m[accountID] = entry
				a.saveNoticeSeen()
			}
		}
		return 0
	}
	if accountID == "" {
		return rawUnread
	}
	m := a.ensureNoticeSeen()
	entry, ok := m[accountID]
	if !ok || !entry.Seen {
		return rawUnread
	}
	if rawUnread > entry.UnreadBaseline {
		return rawUnread - entry.UnreadBaseline
	}
	if rawUnread < entry.UnreadBaseline {
		entry.UnreadBaseline = rawUnread
		m[accountID] = entry
		a.saveNoticeSeen()
	}
	if len(topNotices) > 0 && (entry.LatestTime > 0 || entry.LatestID != "") {
		if n := countNewerNotices(topNotices, entry.LatestTime, entry.LatestID); n > 0 {
			return n
		}
	}
	return 0
}

func newestNoticeMark(ns []dy.Notice) (int64, string) {
	var bestTime int64
	var bestID string
	for _, n := range ns {
		t := n.Time.Unix()
		if t < 0 {
			t = 0
		}
		if t > bestTime || (t == bestTime && bestID == "" && n.ID != "") {
			bestTime, bestID = t, n.ID
		}
	}
	return bestTime, bestID
}

// countNewerNotices counts notices in ns (newest first) strictly newer than
// the watermark (lastTime, lastID).
func countNewerNotices(ns []dy.Notice, lastTime int64, lastID string) int {
	nNew := 0
	for _, n := range ns {
		t := n.Time.Unix()
		if t < 0 {
			t = 0
		}
		if lastID != "" && n.ID == lastID {
			break
		}
		if lastTime > 0 {
			if t < lastTime {
				break
			}
			if t == lastTime {
				if lastID != "" && n.ID != "" {
					nNew++
					continue
				}
				break
			}
			nNew++
			continue
		}
		if lastID != "" && n.ID != "" {
			nNew++
		}
	}
	return nNew
}

// unreadBesidesLikes is unread less the likes among top's newest unread,
// for 点赞不计入通知红点 (#766). Unread ones past top, which the count has
// but the page does not, still count.
func unreadBesidesLikes(top []dy.Notice, unread int) int {
	n := unread
	for _, x := range top[:min(unread, len(top))] {
		if x.Kind == dy.NoticeLike {
			n--
		}
	}
	return n
}
