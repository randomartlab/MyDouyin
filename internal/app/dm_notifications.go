package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo"
)

const (
	dmNoticePrefix = "dy-dm:"
	dmPollInterval = 40 * time.Second
)

// Only the UI thread touches a watch. Both a timer already posted to the
// window and an in-flight fetch must still belong to this login on return.
type dmWatch struct {
	account  string
	timer    *time.Timer
	delay    time.Duration
	ctx      context.Context
	cancel   context.CancelFunc
	baseline time.Time
	seen     map[string]dmCursor
	unread   map[string]int
	total    int
}

// Chats exposes millisecond timestamps but no message IDs. Keep identities
// only for the latest millisecond, so a truncated or reordered inbox can't
// replay older messages. Signed image URLs and display names can change.
type dmCursor struct {
	At   time.Time
	Keys map[string]bool
}

type dmSnapshot struct {
	Baseline time.Time
	Seen     map[string]dmCursor
	Unread   map[string]int
}

// Keep the account snapshots in memory across switches too. A background
// write from the previous login may still be pending when it returns.
func (a *app) dmSnapshotFor(account string) dmSnapshot {
	if a.dmHistory == nil {
		a.dmHistory = make(map[string]dmSnapshot)
		if a.settingsFile != "" {
			file := filepath.Join(filepath.Dir(a.settingsFile), "dm-unread.json")
			var saved map[string]dmSnapshot
			if data, err := os.ReadFile(file); err == nil && json.Unmarshal(data, &saved) == nil && saved != nil {
				a.dmHistory = saved
			}
		}
	}
	s := a.dmHistory[account]
	if s.Baseline.IsZero() || s.Seen == nil || s.Unread == nil {
		s = dmSnapshot{Seen: make(map[string]dmCursor), Unread: make(map[string]int)}
		a.dmHistory[account] = s
	}
	return s
}

func (a *app) bindDMAccount(w *dmWatch, account string) {
	if account == "" || w.account == account {
		return
	}
	w.account = account
	s := a.dmSnapshotFor(account)
	w.baseline, w.seen, w.unread = s.Baseline, s.Seen, s.Unread
	// Settings and counts are written separately. A stale count must never
	// reach the tray, even if the first poll fails or omits the hidden chat.
	before := len(w.unread)
	for id := range a.hiddenDMs[account] {
		delete(w.unread, id)
	}
	if len(w.unread) != before {
		a.saveDMHistory()
	} else {
		a.syncDMCount(w)
	}
}

func (a *app) syncDMCount(w *dmWatch) {
	total := 0
	for _, n := range w.unread {
		total += n
	}
	if w.total != total {
		w.total = total
		a.syncTray()
	}
}

func (a *app) saveDMHistory() {
	if w := a.dmWatch; w != nil && w.account != "" {
		a.dmHistory[w.account] = dmSnapshot{w.baseline, w.seen, w.unread}
		a.syncDMCount(w)
	}
	if a.settingsFile == "" {
		return
	}
	data, err := json.Marshal(a.dmHistory)
	if err != nil {
		log.Printf("douyin: cannot encode DM counts: %v", err)
		return
	}
	a.saveInBackground(filepath.Join(filepath.Dir(a.settingsFile), "dm-unread.json"), "DM counts", data)
}

func (a *app) dmAccount() string {
	if a.isTikTok() {
		if a.dySnap != nil {
			return a.dySnap.me.ID
		}
		return ""
	}
	return a.me.ID
}

func (a *app) dmSignedIn() bool {
	signed, _ := a.douyinAccountState()
	// Launching directly into another service defers Douyin's WebView login
	// check. Chats checks the saved session with Self before reading the IM API.
	return signed || !a.douyinStarted && a.c.SignedIn()
}

func (a *app) stopDMWatch() {
	a.dmLaunch = ""
	if w := a.dmWatch; w != nil {
		a.dmWatch = nil
		if w.timer != nil {
			w.timer.Stop()
		}
		w.cancel()
		if w.total > 0 {
			a.syncTray()
		}
	}
}

// As in bili_window.go, defer binding until after keyActions is built.
// Shortcuts can prompt a login, and the tray menu reaches playerKeys.
var dmLoginChanged func(*app)

func init() { dmLoginChanged = (*app).syncDMWatch }

// syncDMWatch keeps a watch on the inbox while Douyin is signed in, whether
// or not desktop notifications are on: its count is 私信's unread badge,
// which tells of new messages without Messages opened first (#764).
func (a *app) syncDMWatch() {
	if a.quitting {
		a.stopDMWatch()
		return
	}
	if a.acctBusy {
		return
	}
	if !a.dmSignedIn() {
		a.stopDMWatch()
		return
	}
	owner := a.dmAccount()
	if w := a.dmWatch; w != nil && owner != "" && w.account != "" && owner != w.account {
		a.stopDMWatch()
	}
	if a.dmWatch == nil {
		ctx, cancel := context.WithCancel(context.Background())
		a.dmWatch = &dmWatch{ctx: ctx, cancel: cancel}
	}
	a.bindDMAccount(a.dmWatch, owner)
	if a.dmWatch.timer == nil && !a.dmFetching {
		a.refreshDMs(nil)
	}
}

func (a *app) finishDMPoll(w *dmWatch, account string, chats []dy.Chat, err error, started time.Time) {
	if !a.dmSignedIn() {
		a.stopDMWatch()
		return
	}
	if w.timer != nil {
		w.timer.Stop()
	}
	if err != nil || account == "" {
		w.delay = min(5*time.Minute, 2*max(dmPollInterval, w.delay))
	} else {
		w.delay = dmPollInterval
		a.bindDMAccount(w, account) // Self may have resolved the owner during this fetch.
		a.receiveDMs(w, chats, started)
	}
	var timer *time.Timer
	timer = time.AfterFunc(w.delay, func() {
		a.post(func() {
			if a.dmWatch == w && w.timer == timer {
				w.timer = nil
				a.syncDMWatch()
			}
		})
	})
	w.timer = timer
	if err == nil && account != "" && a.dmLaunch != "" {
		id := a.dmLaunch
		a.dmLaunch = ""
		a.openDMNotice(id)
	}
}

func (a *app) readingDM() string {
	d := a.dms
	if d == nil || d.open < 0 || d.open >= len(d.chats) || a.mode != modeDouyin || a.settingsOpen || a.loginOpen || a.theater {
		return ""
	}
	if a.screenLocked || a.inTray || a.awayMainMin || a.awayMainOff || a.bossHidden || a.stealth.hidMain {
		return ""
	}
	if a.win != nil && (!a.win.IsVisible() || a.win.IsMinimized() || !a.win.IsFocused()) {
		return ""
	}
	return d.chats[d.open].ID
}

func (a *app) receiveDMs(w *dmWatch, chats []dy.Chat, started time.Time) {
	first := w.baseline.IsZero()
	if first {
		w.baseline = started.Truncate(time.Millisecond)
	}
	changed := first
	reading := a.readingDM()
	if w.unread[reading] > 0 {
		delete(w.unread, reading)
		changed = true
	}
	var count, conversations int
	var target, name string
	var latest dy.Message
	for _, ch := range chats {
		if ch.ID == "" {
			continue
		}
		_, hidden := a.hiddenDMs[w.account][ch.ID]
		cursor := w.seen[ch.ID]
		// Later syncs can fill gaps in the history even for known chats.
		n := 0
		var last dy.Message
		for _, m := range ch.Msgs {
			if m.Tip || m.Time.IsZero() || m.Time.Before(w.baseline) || m.Time.Before(cursor.At) {
				continue
			}
			if m.Time.After(cursor.At) || cursor.Keys == nil {
				cursor = dmCursor{m.Time, make(map[string]bool)}
			}
			// Persist a fingerprint, never the message body.
			key := "mine"
			if !m.Mine {
				key = fmt.Sprintf("%x", sha256.Sum256([]byte(m.Sender.ID+"\x00"+m.Text+"\x00"+m.Share.ID)))
			}
			if cursor.Keys[key] {
				continue
			}
			cursor.Keys[key] = true
			w.seen[ch.ID] = cursor
			changed = true
			// Chats has no read receipt. A reply on another device covers
			// messages through that reply, including earlier ones in this poll.
			if m.Mine {
				delete(w.unread, ch.ID)
				n = 0
			} else if !first && !hidden && reading != ch.ID {
				n++
				last = m
			}
		}
		if n > 0 {
			w.unread[ch.ID] += n
			count += n
			conversations++
			if !last.Time.Before(latest.Time) {
				target, latest = ch.ID, last
				name = cmp.Or(ch.Peer.Name, last.Sender.Name, tl("抖音私信"))
			}
		}
	}
	if changed {
		a.saveDMHistory()
	}
	if count == 0 || !a.dmPrefs.Enabled || a.dmPrefs.quietAt(a.clockNow()) {
		return
	}
	preview := cmp.Or(latest.Text, latest.Share.Title)
	if preview == "" {
		preview = tl(onOff(latest.Sticker != nil, "[表情]", "[分享]"))
	}
	preview = strings.Join(strings.Fields(preview), " ")
	if text := []rune(preview); len(text) > 100 {
		preview = string(text[:100]) + "…"
	}
	if sender := latest.Sender.Name; sender != "" && sender != name {
		preview = sender + ": " + preview
	}
	title := name
	if conversations > 1 {
		target = ""
		title = fmt.Sprintf(tl("%d 个会话 · %d 条新私信"), conversations, count)
		preview = name + ": " + preview
	} else if count > 1 {
		title = fmt.Sprintf(tl("%s · %d 条新私信"), name, count)
	}
	opts := mygo.NotificationOptions{ID: dmNoticePrefix + w.account + ":" + target, Title: rawStr(title), Body: rawStr(preview)}
	if a.dmNotify != nil {
		a.dmNotify(opts)
	} else if a.win != nil && mygo.NotificationsSupported() {
		go func() {
			if err := mygo.NewNotification(opts).ShowContext(w.ctx); err != nil && !errors.Is(err, mygo.ErrNotificationsDenied) && !errors.Is(err, context.Canceled) {
				log.Printf("douyin: DM notification: %v", err)
			}
		}()
	}
}

func (a *app) readDMs(id string) {
	w := a.dmWatch
	if w == nil || id == "" || w.unread[id] == 0 {
		return
	}
	delete(w.unread, id)
	a.saveDMHistory()
}

func (a *app) openDMNotice(id string) bool {
	rest, ok := strings.CutPrefix(id, dmNoticePrefix)
	if !ok {
		return false
	}
	owner, target, ok := strings.Cut(rest, ":")
	if !ok || owner == "" || a.quitting {
		return false
	}
	account := a.dmAccount()
	if account == "" && a.dmWatch != nil {
		account = a.dmWatch.account
	}
	if account == "" && a.dmPrefs.Enabled && (a.acctBusy || a.dmSignedIn()) {
		a.dmLaunch = id
		return true
	}
	if a.acctBusy || account != owner || !a.dmSignedIn() {
		return false
	}
	if _, hidden := a.hiddenDMs[owner][target]; hidden {
		return false
	}
	a.showFromTray()
	a.settingsOpen = false
	a.switchMainMode(modeDouyin)
	if a.theater {
		a.setFullScreen(false)
	}
	a.openDMTarget(target)
	a.redraw()
	return true
}

func (a *app) openDMTarget(target string) {
	a.sheet, a.notes = nil, nil
	d := a.dms
	if d == nil || d.account != a.me.ID && a.me.ID != "" {
		d = &dms{open: -1, loading: true, account: a.me.ID}
		a.dms = d
	}
	d.jump = target
	if target == "" {
		a.closeChat(d)
	} else if a.selectDMTarget(d) {
		return
	} else {
		d.loading = true
		d.sync.at = time.Time{}
	}
	a.refreshDMs(d)
}

func (a *app) selectDMTarget(d *dms) bool {
	i := slices.IndexFunc(d.chats, func(ch dy.Chat) bool { return ch.ID == d.jump })
	if i < 0 {
		return false
	}
	a.openChat(d, i)
	return true
}
