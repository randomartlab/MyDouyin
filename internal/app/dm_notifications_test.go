package app

import (
	"bytes"
	"errors"
	"image/png"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

func dmTestApp(t *testing.T) (*app, *[]mygo.NotificationOptions) {
	t.Helper()
	var notices []mygo.NotificationOptions
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, signedIn: true, me: dy.User{ID: "A"}, posted: make(chan func(), 16), paused: true})
	a.dmPrefs = dmNotificationSettings{Enabled: true, Start: "23:00", End: "08:00"}
	a.dmNotify = func(n mygo.NotificationOptions) { notices = append(notices, n) }
	a.now = func() time.Time { return time.Date(2026, 8, 5, 12, 0, 0, 0, time.Local) }
	t.Cleanup(a.stopDMWatch)
	return a, &notices
}

func pollTestDMs(t *testing.T, a *app, chats ...dy.Chat) {
	t.Helper()
	a.fetchDMs = func() ([]dy.Chat, error) { return chats, nil }
	if a.dmWatch == nil {
		a.syncDMWatch()
	} else {
		a.refreshDMs(nil)
	}
	drain(t, a, func() bool { return !a.dmFetching })
}

func TestDMNotificationBatch(t *testing.T) {
	a, notices := dmTestApp(t)
	now := a.clockNow()
	chat := dy.Chat{ID: "0:1:2", Peer: dy.User{Name: "Li"}, Msgs: []dy.Message{{Text: "history", Time: now.Add(-time.Hour)}}}
	pollTestDMs(t, a, chat)
	if len(*notices) != 0 || a.dmUnread() != 0 {
		t.Fatal("notified on first sync")
	}
	a.hiddenDMs = hiddenDMs{"A": {"hidden": now.UnixMilli()}}
	hidden := dy.Chat{ID: "hidden", Msgs: []dy.Message{{Time: now.Add(time.Second), Text: "hidden"}}}
	old := dy.Chat{ID: "old", Msgs: []dy.Message{{Time: now.Add(-time.Hour), Text: "older conversation"}}}
	chat.Msgs = append(chat.Msgs,
		dy.Message{Text: "history missing from first sync", Time: now.Add(-time.Minute)},
		dy.Message{Mine: true, Time: now}, dy.Message{Tip: true, Time: now},
		dy.Message{Text: "first", Time: now}, dy.Message{Text: "last", Time: now.Add(time.Second)})
	pollTestDMs(t, a, hidden, chat, old)
	pollTestDMs(t, a, chat, hidden)
	if len(*notices) != 1 || a.dmUnread() != 2 {
		t.Fatalf("single conversation: %+v, unread %d", *notices, a.dmUnread())
	}
	n := (*notices)[0]
	if n.ID != "dy-dm:A:0:1:2" || !strings.Contains(n.Title, "Li · 2") || n.Body != "last" {
		t.Fatalf("single chat payload: %+v", n)
	}
	chat.Msgs = append(chat.Msgs, dy.Message{Text: "same millisecond", Time: now.Add(time.Second)})
	other := dy.Chat{ID: "new", Peer: dy.User{Name: "Chen"}, Msgs: []dy.Message{{Time: now.Add(-time.Minute)}, {Time: now.Add(2 * time.Second), Share: dy.Share{Title: "shared work"}}}}
	pollTestDMs(t, a, other, chat)
	pollTestDMs(t, a, chat, other)
	if len(*notices) != 2 || a.dmUnread() != 4 {
		t.Fatalf("multi: %+v, unread %d", *notices, a.dmUnread())
	}
	n = (*notices)[1]
	if n.ID != "dy-dm:A:" || n.Title != "2 个会话 · 2 条新私信" || n.Body != "Chen: shared work" {
		t.Fatalf("summary payload: %+v", n)
	}
	// A summary opens the list without reading either conversation (#958).
	if !a.openDMNotice(n.ID) || a.dms == nil || a.dms.open != -1 || a.dmUnread() != 4 {
		t.Fatal("summary did not open inbox with all four messages unread")
	}
	drain(t, a, func() bool { return !a.dmFetching })
}

func TestDMNotificationForegroundAndJump(t *testing.T) {
	a, notices := dmTestApp(t)
	chat := dy.Chat{ID: "chat:42", Peer: dy.User{Name: "Li"}}
	other := dy.Chat{ID: "other", Peer: dy.User{Name: "Chen"}}
	pollTestDMs(t, a, chat, other)
	a.openDMs()
	drain(t, a, func() bool { return !a.dmFetching })
	a.openChat(a.dms, 0)
	a.dms.draft = "draft"
	for i, state := range []string{"front", "unfocused", "minimized", "tray", "other chat", "other mode"} {
		a.awayMainOff, a.awayMainMin, a.inTray = state == "unfocused", state == "minimized", state == "tray"
		if state == "other chat" {
			a.openChat(a.dms, 1)
		}
		if state == "other mode" {
			a.mode = modeBili
			a.dms = nil
		}
		chat.Msgs = append(chat.Msgs, dy.Message{Time: a.clockNow().Add(time.Duration(i) * time.Second), Text: state})
		pollTestDMs(t, a, chat, other)
		if len(*notices) != i || a.dmUnread() != i {
			t.Fatalf("%s: %v unread %d", state, *notices, a.dmUnread())
		}
		if i == 0 && (a.dms.draft != "draft" || a.dms.chats[0].Msgs[0].Text != "front") {
			t.Fatal("foreground delivery lost draft or content")
		}
	}
	other.Msgs = []dy.Message{{Time: a.clockNow().Add(time.Minute), Text: "also unread"}}
	pollTestDMs(t, a, other, chat)
	a.inTray, a.awayMainMin, a.settingsOpen = true, true, true
	if !a.openDMNotice((*notices)[0].ID) {
		t.Fatal("click rejected")
	}
	drain(t, a, func() bool { return !a.dmFetching })
	if a.inTray || a.awayMainMin || a.settingsOpen || a.mode != modeDouyin || a.dms == nil || a.dms.open != 1 || a.dms.chats[a.dms.open].ID != chat.ID || a.dmUnread() != 1 {
		t.Fatalf("jump: mode %v, tray %v, inbox %+v, unread %d", a.mode, a.inTray, a.dms, a.dmUnread())
	}
	tt := newTester(a)
	tt.Frame()
	if !tt.HasText("other mode") || !tt.HasText("返回私信列表") {
		t.Fatalf("jump did not render chat: %q", tt.Texts())
	}
	click(t, tt, "返回私信列表")
	if a.dmUnread() != 1 {
		t.Fatal("return to inbox read Chen's message")
	}
	click(t, tt, "Chen")
	if a.dmUnread() != 0 {
		t.Fatal("opening the last unread chat left unread badge")
	}
}

func TestDMNotificationSessionAndBackoff(t *testing.T) {
	a, notices := dmTestApp(t)
	var calls atomic.Int32
	gate := make(chan struct{})
	a.fetchDMs = func() ([]dy.Chat, error) {
		calls.Add(1)
		<-gate
		return nil, errors.New("offline")
	}
	a.syncDMWatch()
	a.openDMs()
	a.syncDMWatch()
	close(gate)
	drain(t, a, func() bool { return !a.dmFetching })
	if calls.Load() != 1 || a.dmWatch.delay <= dmPollInterval || a.dms.msg != "offline" {
		t.Fatalf("concurrent requests %d, delay %s, error %q", calls.Load(), a.dmWatch.delay, a.dms.msg)
	}
	chat := dy.Chat{ID: "chat", Msgs: []dy.Message{{Text: "old", Time: a.clockNow()}}}
	pollTestDMs(t, a, chat)
	if len(*notices) != 0 || a.dmWatch.delay != dmPollInterval {
		t.Fatal("first success after failure was not a baseline")
	}
	gate = make(chan struct{})
	a.fetchDMs = func() ([]dy.Chat, error) {
		<-gate
		return []dy.Chat{{ID: "chat", Msgs: []dy.Message{{Text: "stale", Time: a.clockNow().Add(time.Hour)}}}}, nil
	}
	a.refreshDMs(nil)
	a.resetAccount()
	a.signedIn, a.me.ID = true, "B"
	a.fetchDMs = func() ([]dy.Chat, error) { return []dy.Chat{chat}, nil }
	a.syncDMWatch()
	close(gate)
	drain(t, a, func() bool { return !a.dmFetching })
	if len(*notices) != 0 || a.dmWatch.account != "B" || a.dmWatch.baseline.IsZero() || a.openDMNotice("dy-dm:A:chat") {
		t.Fatal("stale delivery or failed to seed new login")
	}
	chat.Msgs = append(chat.Msgs, dy.Message{Text: "after switch", Time: a.clockNow().Add(time.Minute)})
	pollTestDMs(t, a, chat)
	if len(*notices) != 1 || (*notices)[0].ID != "dy-dm:B:chat" {
		t.Fatalf("new account: %+v", *notices)
	}
	// Desktop notifications off keeps the watch, 私信's badge, and takes the tray's mark (#764).
	a.dmPrefs.Enabled = false
	a.syncDMWatch()
	if a.dmWatch == nil || a.dmWatch.account != "B" || a.trayDMUnread() != 0 {
		t.Fatal("notifications off stopped the inbox watch or kept the tray's mark")
	}
	a.resetAccount()
	if a.dmWatch != nil {
		t.Fatal("logout left the inbox watched")
	}
}

func TestDMNotificationTimerAndLaunch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, notices := dmTestApp(t)
		a.me.ID = ""
		a.acctBusy = true
		if !a.openDMNotice("dy-dm:A:chat") {
			t.Fatal("launch click lost before login")
		}
		a.acctBusy, a.me.ID = false, "A"
		var calls atomic.Int32
		a.fetchDMs = func() ([]dy.Chat, error) {
			n := calls.Add(1)
			return []dy.Chat{{ID: "chat", Msgs: []dy.Message{{Time: a.clockNow().Add(time.Duration(n) * time.Second), Text: "new"}}}}, nil
		}
		dmLoginChanged(a)
		drain(t, a, func() bool { return !a.dmFetching })
		if a.dms == nil || a.dms.open != 0 || calls.Load() != 1 || len(*notices) != 0 {
			t.Fatal("cold click did not use baseline fetch")
		}
		a.mode, a.dySnap, a.me.ID, a.signedIn = modeTikTok, &platformSnapshot{signedIn: true, me: dy.User{ID: "A"}}, "TikTok", false
		a.dms = nil
		time.Sleep(dmPollInterval)
		synctest.Wait()
		drain(t, a, func() bool { return len(*notices) == 1 })
		if calls.Load() != 2 || (*notices)[0].ID != "dy-dm:A:chat" {
			t.Fatal("timer stopped or used TikTok identity")
		}
		a.quitting = true
		a.stopDMWatch()
		time.Sleep(2 * dmPollInterval)
		synctest.Wait()
		if len(a.posted) > 0 || calls.Load() != 2 {
			t.Fatal("timer survived quit")
		}
	})
}

func TestDMNotificationTray(t *testing.T) {
	for _, linux := range []bool{false, true} {
		t.Run(onOff(linux, "indicator", "native"), func(t *testing.T) {
			a, notices := dmTestApp(t)
			tr := &fakeTray{}
			a.newTray = func() (trayHandle, error) {
				if linux {
					return &indicatorTray{trayHandle: tr}, nil
				}
				return tr, nil
			}
			a.setAlwaysShowTray(true)
			a.dmPrefs.Quiet, a.dmPrefs.Start, a.dmPrefs.End = true, "12:00", "14:00"
			pollTestDMs(t, a)
			chat := dy.Chat{ID: "x", Msgs: []dy.Message{{Text: "hello", Time: a.clockNow()}}}
			pollTestDMs(t, a, chat)
			icon, err := png.Decode(bytes.NewReader(tr.icon))
			if err != nil || bytes.Equal(tr.icon, trayPNG) || tr.tip != "MyDouyin (1 条未读私信)" || len(*notices) != 0 {
				t.Fatalf("badge %v, tooltip %q, notices %v", err, tr.tip, *notices)
			}
			r, g, b, _ := icon.At(24, 7).RGBA()
			if r <= g || r <= b {
				t.Fatal("missing red dot")
			}
			items := a.trayMenuItems()
			if linux {
				menu := tr.menu
				a.refreshTrayMenu()
				if tr.menu != menu || tr.onRightClick != nil {
					t.Fatal("indicator menu rebuilt without a change")
				}
				items = tr.menu.Items()
			}
			if items[0].Label != "1 条未读私信" {
				t.Fatal("missing unread menu item")
			}
			trIcon := bytes.Clone(tr.icon)
			a.inTray = true
			items[0].Click(nil, nil)
			drain(t, a, func() bool { return !a.dmFetching })
			if a.inTray || a.dms == nil || a.dms.open != -1 || !bytes.Equal(tr.icon, trIcon) || tr.tip != "MyDouyin (1 条未读私信)" {
				t.Fatal("tray click should open the list with the unread mark intact")
			}
			a.openChat(a.dms, 0)
			if a.inTray || a.dms == nil || !bytes.Equal(tr.icon, trayPNG) || tr.tip != "MyDouyin" || linux && tr.menu.Items()[0].Label == items[0].Label {
				t.Fatal("opening the chat failed to restore empty tray state")
			}
			a.dms = nil
			chat.Msgs = append(chat.Msgs, dy.Message{Time: a.clockNow().Add(time.Minute), Text: "new"})
			pollTestDMs(t, a, chat)
			if a.dmUnread() != 1 {
				t.Fatal("new unread missing")
			}
			a.resetAccount()
			if a.dmUnread() != 0 || !bytes.Equal(tr.icon, trayPNG) || tr.tip != "MyDouyin" {
				t.Fatal("logout left badge")
			}
		})
	}
}

func TestDMNotificationSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if a.dmPrefs.Enabled || a.dmPrefs.Start != "23:00" || a.dmPrefs.End != "08:00" {
		t.Fatalf("defaults: %+v", a.dmPrefs)
	}
	tt := newTester(a)
	tt.SetRegion(i18n.Region{Locale: "en-GB", HourCycle: 24})
	a.openModeSettings(modeDouyin)
	tt.Frame()
	click(t, tt, "抖音私信桌面通知开关")
	click(t, tt, "私信免打扰开关")
	for _, text := range []string{"免打扰开始时间", "免打扰结束时间"} {
		if _, ok := tt.Find(text); !ok {
			t.Fatalf("missing %s: %q", text, tt.Texts())
		}
	}
	if !a.dmPrefs.Enabled || !a.dmPrefs.Quiet {
		t.Fatal("toggles did not update")
	}
	click(t, tt, "23")
	tt.Key(0, ui.KeyDown)
	if a.dmPrefs.Start != "22:00" {
		t.Fatalf("time input did not update: %+v", a.dmPrefs)
	}
	a.dmPrefs.End = "14:30"
	a.saveSettings()
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	var b app
	b.loadSettings(file)
	if b.dmPrefs != a.dmPrefs {
		t.Fatalf("saved %+v, loaded %+v", a.dmPrefs, b.dmPrefs)
	}
	p := b.dmPrefs
	for _, tc := range []struct {
		start, end, at string
		want           bool
	}{
		{"23:00", "08:00", "22:59", false}, {"23:00", "08:00", "23:00", true}, {"23:00", "08:00", "07:59", true}, {"23:00", "08:00", "08:00", false},
		{"12:15", "14:30", "12:14", false}, {"12:15", "14:30", "12:15", true}, {"12:15", "14:30", "14:29", true}, {"12:15", "14:30", "14:30", false}, {"12:15", "12:15", "12:15", false},
	} {
		p.Start, p.End = tc.start, tc.end
		now, _ := time.Parse("15:04", tc.at)
		if p.quietAt(now) != tc.want {
			t.Errorf("quiet hours %+v", tc)
		}
	}
	p.Start, p.End = "24:00", "9:99"
	p.normalize()
	if p.Start != "23:00" || p.End != "08:00" {
		t.Fatalf("malformed times: %+v", p)
	}
}

// #764: with desktop notifications off, as they are by default, signing in
// still watches the inbox: a friend's new messages put their count on 私信
// while the user browses, without opening Messages first. There is no
// desktop notification and no tray mark, which that setting promises, and
// only opening the conversation clears the count (#958).
func TestDMUnreadBadgeWithoutDesktopNotifications(t *testing.T) {
	a, notices := dmTestApp(t)
	a.dmPrefs.Enabled = false
	tr := &fakeTray{}
	a.newTray = func() (trayHandle, error) { return tr, nil }
	a.setAlwaysShowTray(true)
	tt := newTester(a)
	chat := dy.Chat{ID: "x", Peer: dy.User{Name: "Li"}, Msgs: []dy.Message{{Text: "old", Time: a.clockNow().Add(-time.Hour)}}}
	pollTestDMs(t, a, chat) // the login's first look: what is there already is no news
	if a.dmWatch == nil {
		t.Fatal("signed in, nothing watches the inbox")
	}
	chat.Msgs = append(chat.Msgs, dy.Message{Text: "在吗", Time: a.clockNow().Add(time.Minute)}, dy.Message{Text: "看这个", Time: a.clockNow().Add(2 * time.Minute)})
	pollTestDMs(t, a, chat)
	tt.Frame()
	btn, ok := tt.Access("私信")
	if !ok {
		t.Fatalf("no 私信 button: %q", tt.Texts())
	}
	badge, ok := tt.Find("2")
	if !ok || badge.X < btn.Bounds.X || badge.X > btn.Bounds.X+btn.Bounds.W || badge.Y > btn.Bounds.Y+btn.Bounds.H {
		t.Fatalf("no unread count on 私信 (%+v): badge %+v %v", btn.Bounds, badge, ok)
	}
	if len(*notices) != 0 || strings.Contains(tr.tip, "未读") || tr.icon != nil && !bytes.Equal(tr.icon, trayPNG) {
		t.Fatalf("notifications off, yet notices %v, tray tip %q", *notices, tr.tip)
	}
	click(t, tt, "私信")
	drain(t, a, func() bool { return !a.dmFetching })
	tt.Frame()
	if a.dmUnread() != 2 {
		t.Fatalf("opening Messages changed the unread count to %d", a.dmUnread())
	}
	click(t, tt, "Li")
	if a.dmUnread() != 0 {
		t.Fatalf("opening Li's chat left %d unread", a.dmUnread())
	}
}

func TestDMUnreadRows(t *testing.T) {
	a, _ := dmTestApp(t)
	a.dmPrefs.Enabled = false
	pollTestDMs(t, a)
	long := strings.Repeat("会话", 30)
	chat := dy.Chat{ID: "x", Peer: dy.User{Name: long}}
	for i := range 100 {
		chat.Msgs = append(chat.Msgs, dy.Message{Time: a.clockNow().Add(time.Duration(i) * time.Second), Text: long + "摘要"})
	}
	other := dy.Chat{ID: "y", Peer: dy.User{Name: "Chen"}, Msgs: chat.Msgs[:2]}
	pollTestDMs(t, a, chat, other)
	a.openDMs()
	drain(t, a, func() bool { return !a.dmFetching })
	tt := ui.NewTester(func(c *ui.Context) {
		if a.dms != nil {
			a.dmPanel(c, a.dms)
		}
	}, 360, 610)
	for _, pair := range [][2]string{{long, "99+"}, {"Chen", "2"}} {
		row, found := tt.Access(pair[0])
		badge, ok := tt.Find(pair[1])
		r := row.Bounds
		if !found || !ok || badge.X < r.X || badge.X+badge.W > r.X+r.W || badge.Y < r.Y || badge.Y+badge.H > r.Y+r.H {
			t.Fatalf("badge %q %+v outside row %+v: %q", pair[1], badge, r, tt.Texts())
		}
	}
	r, _ := tt.Find("99+")
	tt.Move(r.X, r.Y)
	tt.Frame()
	badge, ok := tt.Find("99+")
	hide, visible := tt.Find("隐藏此会话")
	summary, found := tt.Find(long + "摘要")
	if !ok || !visible || !found || badge != r || summary.X+summary.W > hide.X || hide.X+hide.W > badge.X {
		t.Fatalf("hover: summary %+v, badge %+v, hide %+v", summary, badge, hide)
	}
	click(t, tt, "99+")
	click(t, tt, "返回私信列表")
	if tt.HasText("99+") || a.dmUnread() != 2 {
		t.Fatalf("after reading one chat: %d unread, %q", a.dmUnread(), tt.Texts())
	}
	click(t, tt, "关闭私信")
	if a.dms != nil || a.dmUnread() != 2 {
		t.Fatal("closing the panel lost the other chat's count")
	}
}

func TestDMUnreadRestartAndAccountSwitch(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	start := func() (*app, *[]mygo.NotificationOptions) {
		a, notices := dmTestApp(t)
		a.settingsFile = file
		t.Cleanup(a.flushDiskWriters)
		return a, notices
	}
	a, _ := start()
	now := a.clockNow()
	chat := dy.Chat{ID: "x", Msgs: []dy.Message{{Time: now.Add(-time.Hour), Text: "history"}}}
	pollTestDMs(t, a, chat)
	chat.Msgs = append(chat.Msgs, dy.Message{Time: now, Text: "unread"})
	pollTestDMs(t, a, chat)
	a.stopDMWatch()
	a.flushDiskWriters()

	b, notices := start()
	other := dy.Chat{ID: "y", Msgs: []dy.Message{{Time: now.Add(time.Minute), Text: "offline"}}}
	pollTestDMs(t, b, chat, other)
	if b.dmUnread() != 2 || len(*notices) != 1 || (*notices)[0].Body != "offline" {
		t.Fatalf("restart: unread %d, notices %+v", b.dmUnread(), *notices)
	}
	b.openDMTarget("x")
	drain(t, b, func() bool { return !b.dmFetching })
	if b.dmUnread() != 1 {
		t.Fatal("opening restored chat also read offline message")
	}
	b.resetAccount()
	b.signedIn, b.me.ID = true, "B"
	pollTestDMs(t, b, chat, other)
	if b.dmUnread() != 0 || len(*notices) != 1 {
		t.Fatal("account B inherited A's unread messages")
	}
	b.flushDiskWriters()

	c, fresh := start()
	chat.Msgs = append(chat.Msgs, dy.Message{Time: now, Text: "same millisecond"})
	pollTestDMs(t, c, chat, other)
	if c.dmUnread() != 2 || len(*fresh) != 1 || (*fresh)[0].Body != "same millisecond" {
		t.Fatalf("back to A: unread %d, notices %+v", c.dmUnread(), *fresh)
	}
}

func TestDMUnreadReplyFromPhone(t *testing.T) {
	a, notices := dmTestApp(t)
	now := a.clockNow()
	pollTestDMs(t, a)
	chat := dy.Chat{ID: "x", Msgs: []dy.Message{{Time: now, Text: "first"}}}
	pollTestDMs(t, a, chat)
	chat.Msgs = append(chat.Msgs, dy.Message{Time: now.Add(time.Second), Text: "second"}, dy.Message{Time: now.Add(2 * time.Second), Mine: true})
	pollTestDMs(t, a, chat)
	if a.dmUnread() != 0 || len(*notices) != 1 {
		t.Fatalf("answered messages still unread: %d, notices %+v", a.dmUnread(), *notices)
	}
	chat.Msgs = append(chat.Msgs, dy.Message{Time: now.Add(3 * time.Second), Text: "after reply"})
	pollTestDMs(t, a, chat)
	pollTestDMs(t, a, chat)
	if a.dmUnread() != 1 || len(*notices) != 2 || (*notices)[1].Body != "after reply" {
		t.Fatalf("after reply: unread %d, notices %+v", a.dmUnread(), *notices)
	}
}
