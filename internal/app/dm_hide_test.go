package app

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func dmInbox(t *testing.T, file, account string, chats []dy.Chat) (*app, *ui.Tester) {
	t.Helper()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 1)})
	a.loadSettings(file)
	a.me.ID = account
	a.fetchDMs = func() ([]dy.Chat, error) { return chats, nil }
	a.openDMs()
	drain(t, a, func() bool { return !a.dms.loading })
	t.Cleanup(func() {
		if err := a.flushSettings(); err != nil {
			t.Error(err)
		}
	})
	return a, newTester(a)
}

func hideDMRow(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok {
		t.Fatalf("missing conversation %s in %q", name, tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	click(t, tt, "隐藏此会话")
	if tt.HasText(name) || tt.HasText("返回私信列表") {
		t.Fatalf("hide opened or left %s visible: %q", name, tt.Texts())
	}
}

func TestDMHidePersistsPerAccount(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	chats := []dy.Chat{
		{ID: "shared", Peer: dy.User{Name: "同学群"}, Group: true, Msgs: []dy.Message{{Time: time.Now().Add(-time.Hour)}}},
		{ID: "other", Peer: dy.User{Name: "小明"}},
	}
	a, tt := dmInbox(t, file, "A", chats)
	before := time.Now().UnixMilli()
	hideDMRow(t, tt, "同学群")
	if a.dms.open != -1 || !tt.HasText("小明") || !tt.HasText("已隐藏 1 个会话 · 全部恢复") {
		t.Fatalf("after hide: open %d, %q", a.dms.open, tt.Texts())
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	b, other := dmInbox(t, file, "B", chats)
	if b.hiddenDMs["A"]["shared"] < before || !other.HasText("同学群") || other.HasText("已隐藏 1 个会话 · 全部恢复") {
		t.Fatalf("account B: %v, %q", b.hiddenDMs, other.Texts())
	}
	b.me.ID = "A"
	b.openDMs()
	drain(t, b, func() bool { return !b.dms.loading })
	other.Frame()
	if other.HasText("同学群") || !other.HasText("已隐藏 1 个会话 · 全部恢复") {
		t.Fatalf("back to A: %q", other.Texts())
	}
	click(t, other, "小明")
	if b.dms.open < 0 || b.dms.chats[b.dms.open].ID != "other" {
		t.Fatal("clicking the first visible row opened the wrong conversation")
	}
}

func TestDMHideNewMessage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	latest := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	// #553 still resurfaces direct conversations. Groups wait for Restore all (#958).
	ch := dy.Chat{ID: "friend", Peer: dy.User{Name: "小明"}, Msgs: []dy.Message{{Time: latest, Text: "之前的消息"}}}
	a, tt := dmInbox(t, file, "A", []dy.Chat{ch})
	hideDMRow(t, tt, "小明")
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	poll := func() {
		t.Helper()
		a.dms.sync.at = time.Now().Add(-accountCooldown)
		tt.Frame()
		drain(t, a, func() bool { return !a.dms.sync.busy })
		tt.Frame()
	}
	poll()
	if tt.HasText("小明") || a.hiddenDMs["A"][ch.ID] != latest.UnixMilli() {
		t.Fatal("a refresh with the same timestamp undid the hide")
	}
	ch.Msgs = append(ch.Msgs, dy.Message{Time: latest.Add(time.Millisecond), Text: "新消息"})
	a.fetchDMs = func() ([]dy.Chat, error) { return []dy.Chat{ch}, nil }
	poll()
	if !tt.HasText("新消息") || tt.HasText("已隐藏 1 个会话 · 全部恢复") {
		t.Fatalf("after new message: %q", tt.Texts())
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	var saved app
	saved.loadSettings(file)
	if len(saved.hiddenDMs["A"]) != 0 {
		t.Fatalf("stale hide after restart: %v", saved.hiddenDMs)
	}
}

func TestDMHideGroupUnread(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	group := dy.Chat{ID: "group", Group: true, Peer: dy.User{Name: "同学群"}}
	friend := dy.Chat{ID: "friend", Peer: dy.User{Name: "小明"}}
	a, notices := dmTestApp(t)
	a.loadSettings(file)
	a.dmPrefs.Enabled = true
	now := a.clockNow()
	a.now = func() time.Time { return now }
	t.Cleanup(a.flushDiskWriters)
	tr := &fakeTray{}
	a.newTray = func() (trayHandle, error) { return tr, nil }
	a.setAlwaysShowTray(true)
	pollTestDMs(t, a, group, friend)
	group.Msgs = []dy.Message{{Time: now, Text: "before hide"}}
	pollTestDMs(t, a, group, friend)
	a.openDMs()
	drain(t, a, func() bool { return !a.dmFetching })
	tt := newTester(a)
	if a.dmUnread() != 1 || len(*notices) != 1 || tr.tip != "MyDouyin (1 条未读私信)" {
		t.Fatal("group did not notify before hiding")
	}
	hideDMRow(t, tt, "同学群")
	if a.dmUnread() != 0 || countText(tt, "1") != 0 || tr.tip != "MyDouyin" || !bytes.Equal(tr.icon, trayPNG) {
		t.Fatalf("after hide: unread %d, tray %q, labels %q", a.dmUnread(), tr.tip, tt.Texts())
	}
	for _, text := range []string{"hidden", "still hidden"} {
		now = now.Add(time.Second)
		group.Msgs = append(group.Msgs, dy.Message{Time: now, Text: text})
		pollTestDMs(t, a, group, friend)
		tt.Frame()
		if tt.HasText("同学群") || !tt.HasText("已隐藏 1 个会话 · 全部恢复") || a.dmUnread() != 0 || len(*notices) != 1 || !bytes.Equal(tr.icon, trayPNG) {
			t.Fatalf("%s: unread %d, notices %v, rows %q", text, a.dmUnread(), *notices, tt.Texts())
		}
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	a.stopDMWatch()
	a.flushDiskWriters()

	b, fresh := dmTestApp(t)
	b.loadSettings(file)
	b.now = func() time.Time { return now }
	t.Cleanup(b.flushDiskWriters)
	now = now.Add(time.Second)
	group.Msgs = append(group.Msgs, dy.Message{Time: now, Text: "offline"})
	pollTestDMs(t, b, group, friend)
	b.openDMs()
	drain(t, b, func() bool { return !b.dmFetching })
	tt = newTester(b)
	if tt.HasText("同学群") || countText(tt, "1") != 0 || b.dmUnread() != 0 || b.trayDMUnread() != 0 || len(*fresh) != 0 || b.openDMNotice("dy-dm:A:group") {
		t.Fatal("hidden group resurfaced or notified after restart")
	}
	now = now.Add(time.Second)
	friend.Msgs = []dy.Message{{Time: now, Text: "visible"}}
	pollTestDMs(t, b, group, friend)
	tt.Frame()
	if b.dmUnread() != 1 || len(*fresh) != 1 || (*fresh)[0].ID != "dy-dm:A:friend" || countText(tt, "1") != 2 {
		t.Fatalf("visible chat lost badge or notification: %q, %v", tt.Texts(), *fresh)
	}

	// This message arrived before the click but the server hasn't returned it yet.
	now = now.Add(time.Second)
	group.Msgs = append(group.Msgs, dy.Message{Time: now, Text: "delayed"})
	now = now.Add(time.Second)
	click(t, tt, "已隐藏 1 个会话 · 全部恢复")
	pollTestDMs(t, b, group, friend)
	tt.Frame()
	if !tt.HasText("同学群") || !tt.HasText("delayed") || b.dmUnread() != 1 || len(*fresh) != 1 {
		t.Fatalf("restore replayed hidden messages: %d unread, notices %v", b.dmUnread(), *fresh)
	}
	now = now.Add(time.Millisecond)
	group.Msgs = append(group.Msgs, dy.Message{Time: now, Text: "after restore"})
	pollTestDMs(t, b, group, friend)
	if b.dmUnread() != 2 || len(*fresh) != 2 || (*fresh)[1].Body != "after restore" {
		t.Fatal("new group messages did not resume after manual restore")
	}
	if err := b.flushSettings(); err != nil {
		t.Fatal(err)
	}
}

func TestDMHideStaleUnreadOnRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a, _ := dmTestApp(t)
	a.settingsFile = file
	pollTestDMs(t, a)
	msg := dy.Message{Time: a.clockNow(), Text: "unread"}
	group := dy.Chat{ID: "group", Group: true, Msgs: []dy.Message{msg}}
	friend := dy.Chat{ID: "friend", Msgs: []dy.Message{msg}}
	pollTestDMs(t, a, group, friend)
	if a.dmUnread() != 2 {
		t.Fatal("expected both conversations to be unread before hiding")
	}
	a.stopDMWatch()
	a.flushDiskWriters()
	// Simulate an interruption after settings reached disk but before the
	// separate count file was updated. The first poll omits the group.
	a.setHiddenDMs("A", map[string]int64{group.ID: msg.Time.UnixMilli()})
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	b, notices := dmTestApp(t)
	b.loadSettings(file)
	t.Cleanup(b.flushDiskWriters)
	pollTestDMs(t, b, friend)
	if b.dmUnread() != 1 || b.trayDMUnread() != 1 || len(*notices) != 0 {
		t.Fatalf("stale counts at login: unread %d, tray %d, notices %v", b.dmUnread(), b.trayDMUnread(), *notices)
	}
	b.openDMTarget(friend.ID)
	drain(t, b, func() bool { return !b.dmFetching })
	if b.dmUnread() != 0 || b.trayDMUnread() != 0 {
		t.Fatal("hidden group still counts after reading the visible chat")
	}
}

func TestDMHidePollKeepsOpenDraft(t *testing.T) {
	chats := []dy.Chat{{ID: "one", Peer: dy.User{Name: "小明"}}, {ID: "two", Peer: dy.User{Name: "小红"}}}
	a, tt := dmInbox(t, filepath.Join(t.TempDir(), "settings.json"), "A", chats)
	hideDMRow(t, tt, "小明")
	incoming := chats[0]
	incoming.Msgs = []dy.Message{{Time: time.Now().Add(time.Minute), Text: "到了"}}
	a.fetchDMs = func() ([]dy.Chat, error) { return []dy.Chat{incoming}, nil }
	d := a.dms
	d.sync.at = time.Now().Add(-accountCooldown)
	tt.Frame()
	click(t, tt, "小红")
	click(t, tt, "私信回复内容")
	tt.Type("写了一半")
	tt.Frame()
	drain(t, a, func() bool { return !d.sync.busy })
	tt.Frame()
	if d.open < 0 || d.open >= len(d.chats) || d.chats[d.open].ID != "two" || d.draft != "写了一半" {
		t.Fatalf("poll changed open chat or draft: %d, %q", d.open, d.draft)
	}
	click(t, tt, "返回私信列表")
	if !tt.HasText("到了") || !tt.HasText("小红") {
		t.Fatalf("after poll: %q", tt.Texts())
	}
}

func TestDMHideMenuRestoreAll(t *testing.T) {
	defer setUILang(uiLang())
	file := filepath.Join(t.TempDir(), "settings.json")
	chats := []dy.Chat{{ID: "one", Peer: dy.User{Name: "小明"}}, {ID: "two", Peer: dy.User{Name: "小红"}}}
	a, tt := dmInbox(t, file, "A", chats)
	if err := tt.RightClick("小明"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("隐藏此会话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("小明") || !tt.HasText("已隐藏 1 个会话 · 全部恢复") {
		t.Fatalf("after menu hide: %q", tt.Texts())
	}
	hideDMRow(t, tt, "小红")
	if !tt.HasText("已隐藏 2 个会话 · 全部恢复") {
		t.Fatalf("all hidden: %q", tt.Texts())
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	setUILang(langEnglish)
	tt.Frame()
	if english("隐藏此会话") != "Hide this conversation" || english("已隐藏 1 个会话 · 全部恢复") != "1 hidden chat · Restore all" {
		t.Fatal("missing English hide or restore label")
	}
	click(t, tt, "2 hidden chats · Restore all")
	if !tt.HasText("小明") || !tt.HasText("小红") || tt.HasText("2 hidden chats · Restore all") {
		t.Fatalf("after restore: %q", tt.Texts())
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	var saved app
	saved.loadSettings(file)
	if len(saved.hiddenDMs["A"]) != 0 {
		t.Fatalf("restore did not persist: %v", saved.hiddenDMs)
	}
}
