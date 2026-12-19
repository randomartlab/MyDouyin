package app

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

func TestBiliShortcutDefaultsHaveNoConflicts(t *testing.T) {
	t.Parallel()
	d := resolveKeys(nil)

	var biliGroup []keyActionID
	for _, g := range keyGroups {
		if g.title == "哔哩哔哩" {
			biliGroup = g.acts
			break
		}
	}
	if len(biliGroup) == 0 {
		t.Fatal("哔哩哔哩 shortcut group missing")
	}

	biliActs := []keyActionID{
		actBiliDrawer, actBiliFullscreen, actBiliTheater,
		actBiliLike, actBiliTriple, actBiliCoin, actBiliFav,
		actBiliDanmaku, actBiliMute, actBiliLater, actBiliFollow,
		actBiliPrev, actBiliNext, actBiliBack,
	}
	for _, id := range biliActs {
		if !slices.Contains(biliGroup, id) {
			t.Fatalf("action %s missing from 哔哩哔哩 keyGroups", keyActions[id].id)
		}
		if len(d[id].combos) == 0 {
			t.Fatalf("action %s lost its default binding", keyActions[id].id)
		}
		for _, k := range d[id].combos {
			if owners := keyOwners(&d, id, actNone, k); len(owners) > 0 {
				t.Fatalf("default %s (%v) conflicts with %v", keyActions[id].id, k, owners)
			}
			if what, reserved := reservedKey(k); reserved {
				t.Fatalf("default %s (%v) hits reserved key %q", keyActions[id].id, k, what)
			}
		}
	}

	// Custom bindings take precedence over newly introduced MyBili defaults.
	custom := resolveKeys(map[string]string{
		"clear":   "Q", // scopePlayer -> clears actBiliLike (Q)
		"theater": "N", // scopePlayer -> clears actBiliNext (N / PageDown)
	})
	if len(custom[actBiliLike].combos) != 0 {
		t.Fatalf("actBiliLike = %v, want cleared when custom clear uses Q", custom[actBiliLike].combos)
	}
	if len(custom[actBiliNext].combos) != 0 {
		t.Fatalf("actBiliNext = %v, want cleared when custom theater uses N", custom[actBiliNext].combos)
	}
}

func TestBiliPlayerShortcutsTriggerActions(t *testing.T) {
	t.Parallel()
	var (
		likeCalls   atomic.Int32
		coinCalls   atomic.Int32
		tripleCalls atomic.Int32
		laterCalls  atomic.Int32
		followCalls atomic.Int32
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 42, Name: "测试用户"},
		navFn: func(context.Context) (bili.Account, bool, error) {
			return bili.Account{MID: 42, Name: "测试用户"}, true, nil
		},
		likeVideoFn: func(_ context.Context, _ string, _ bool) error {
			likeCalls.Add(1)
			return nil
		},
		coinVideoFn: func(_ context.Context, _ string, count int, _ bool) error {
			if count != 1 {
				t.Errorf("coin count = %d, want 1", count)
			}
			coinCalls.Add(1)
			return nil
		},
		tripleVideoFn: func(context.Context, string) (bili.VideoRelation, error) {
			tripleCalls.Add(1)
			return bili.VideoRelation{Liked: true, Coins: 2, Favorited: true}, nil
		},
		favFoldersFn: func(context.Context, int64) ([]bili.FavFolder, error) {
			return []bili.FavFolder{{ID: 101, Title: "默认收藏夹", Count: 5}}, nil
		},
		addWatchLaterFn: func(context.Context, string) error {
			laterCalls.Add(1)
			return nil
		},
		followAuthorFn: func(context.Context, int64, bool) error {
			followCalls.Add(1)
			return nil
		},
	}

	a, tt := newBiliPlayingApp(t, svc)
	bp := a.bili.player
	if bp == nil {
		t.Fatal("expected active biliPlayer")
	}

	// Q likes, second Q unlikes.
	tt.Key(0, ui.KeyQ)
	tt.Frame()
	waitUntil(t, a, tt, "liked via Q", func() bool { return bp.rel.Liked && likeCalls.Load() == 1 })
	tt.Key(0, ui.KeyQ)
	tt.Frame()
	waitUntil(t, a, tt, "unliked via Q", func() bool { return !bp.rel.Liked && likeCalls.Load() == 2 })

	// C coins 1 coin.
	tt.Key(0, ui.KeyC)
	tt.Frame()
	waitUntil(t, a, tt, "coined via C", func() bool { return bp.rel.Coins == 1 && coinCalls.Load() == 1 })

	// E opens favorite folder modal; Esc closes it.
	tt.Key(0, ui.KeyE)
	tt.Frame()
	if !bp.favOpen {
		t.Fatal("E did not open favorite dialog")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if bp.favOpen {
		t.Fatal("Esc did not close favorite dialog")
	}

	// Shift+Q triggers triple.
	tt.Key(ui.Shift, ui.KeyQ)
	tt.Frame()
	waitUntil(t, a, tt, "triple via Shift+Q", func() bool {
		return tripleCalls.Load() == 1 && bp.rel.Liked && bp.rel.Coins == 2 && bp.rel.Favorited
	})

	// B toggles danmaku; Shift+M toggles mute; L adds watch later; G follows uploader.
	dmBefore := a.dmHidden(modeBili)
	tt.Key(0, ui.KeyB)
	tt.Frame()
	if a.dmHidden(modeBili) == dmBefore {
		t.Fatal("B did not toggle danmaku")
	}

	mutedBefore := a.muted
	tt.Key(ui.Shift, ui.KeyM)
	tt.Frame()
	if a.muted == mutedBefore {
		t.Fatal("Shift+M did not toggle mute")
	}

	tt.Key(0, ui.KeyL)
	tt.Frame()
	waitUntil(t, a, tt, "watch later via L", func() bool { return laterCalls.Load() == 1 })

	tt.Key(0, ui.KeyG)
	tt.Frame()
	waitUntil(t, a, tt, "follow via G", func() bool { return bp.following && followCalls.Load() == 1 })

	// F enters fullscreen/theater; Shift+T toggles theater.
	a.theater = false
	tt.Frame()
	tt.Key(0, ui.KeyF)
	tt.Frame()
	if !a.theater {
		t.Fatal("F did not enter fullscreen/theater")
	}
	tt.Key(ui.Shift, ui.KeyT)
	tt.Frame()
	if a.theater {
		t.Fatal("Shift+T did not toggle theater off")
	}

	// X toggles drawer.
	drawerBefore := bp.drawerOpen
	tt.Key(0, ui.KeyX)
	tt.Frame()
	if bp.drawerOpen == drawerBefore {
		t.Fatal("X did not toggle drawer")
	}
}

func TestBiliShortcutsBlockedInTextInputs(t *testing.T) {
	t.Parallel()
	var likeCalls atomic.Int32
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 42, Name: "测试用户"},
		navFn: func(context.Context) (bili.Account, bool, error) {
			return bili.Account{MID: 42, Name: "测试用户"}, true, nil
		},
		likeVideoFn: func(context.Context, string, bool) error {
			likeCalls.Add(1)
			return nil
		},
	}

	a, tt := newBiliPlayingApp(t, svc)
	bp := a.bili.player
	stackBefore := len(a.bili.stack)
	dmBefore := a.dmHidden(modeBili)

	// Focus the top search box and press shortcut keys.
	if err := tt.Click("搜索"); err != nil {
		t.Fatalf("focus search box: %v", err)
	}
	tt.Type("qceb")
	tt.Key(0, ui.KeyBackspace)
	tt.Key(ui.Alt, ui.KeyLeft)
	tt.Frame()
	if likeCalls.Load() != 0 || a.dmHidden(modeBili) != dmBefore || bp.favOpen || len(a.bili.stack) != stackBefore {
		t.Fatalf("search box leaked shortcuts: likes=%d dmOff=%v favOpen=%v stack=%d",
			likeCalls.Load(), a.dmHidden(modeBili), bp.favOpen, len(a.bili.stack))
	}
	if a.query != "qce" {
		t.Fatalf("search box query = %q, want %q", a.query, "qce")
	}

	// Focus the danmaku input box and verify shortcuts do not fire while typing.
	if err := tt.Click("弹幕输入框"); err != nil {
		t.Fatalf("focus danmaku input: %v", err)
	}
	tt.Type("qceb")
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if likeCalls.Load() != 0 || a.dmHidden(modeBili) != dmBefore || bp.favOpen || len(a.bili.stack) != stackBefore {
		t.Fatalf("danmaku box leaked shortcuts: likes=%d dmOff=%v favOpen=%v stack=%d",
			likeCalls.Load(), a.dmHidden(modeBili), bp.favOpen, len(a.bili.stack))
	}
	if bp.dmDraft != "qce" {
		t.Fatalf("danmaku draft = %q, want %q", bp.dmDraft, "qce")
	}

	// Switch to comments tab, focus comment composer, and verify shortcuts stay blocked.
	bp.drawerOpen = true
	bp.drawerTab = biliDrawerTabComments
	tt.Frame()
	if err := tt.Click("评论输入框"); err != nil {
		t.Fatalf("focus comment input: %v", err)
	}
	tt.Type("qceb")
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if likeCalls.Load() != 0 || a.dmHidden(modeBili) != dmBefore || bp.favOpen || len(a.bili.stack) != stackBefore {
		t.Fatalf("comment box leaked shortcuts: likes=%d dmOff=%v favOpen=%v stack=%d",
			likeCalls.Load(), a.dmHidden(modeBili), bp.favOpen, len(a.bili.stack))
	}
	if bp.cmDraft != "qce" {
		t.Fatalf("comment draft = %q, want %q", bp.cmDraft, "qce")
	}
}

func TestBiliBackShortcutAcrossPagesAndRebinding(t *testing.T) {
	t.Parallel()
	var likeCalls atomic.Int32
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 42, Name: "测试用户"},
		navFn: func(context.Context) (bili.Account, bool, error) {
			return bili.Account{MID: 42, Name: "测试用户"}, true, nil
		},
		likeVideoFn: func(context.Context, string, bool) error {
			likeCalls.Add(1)
			return nil
		},
		spaceProfileFn: func(_ context.Context, mid int64) (bili.SpaceProfile, error) {
			return bili.SpaceProfile{MID: mid, Name: "讲师甲", Fans: 1000}, nil
		},
		spaceVideosFn: func(context.Context, int64, int, string, string) ([]bili.Video, bool, bool, error) {
			return []bili.Video{{AID: 301, BVID: "BV1sp0000001", CID: 3101, Title: "空间视频", Duration: time.Minute}}, false, false, nil
		},
	}

	a, tt := newBiliPlayingApp(t, svc)
	a.settingsFile = filepath.Join(t.TempDir(), "settings.json")

	// Navigate: player -> UP space -> space video (stack depth = 3).
	a.biliOpenSpace(9, "讲师甲", "")
	tt.Frame()
	waitUntil(t, a, tt, "space loaded", func() bool {
		top := a.bili.top()
		return top != nil && top.kind == biliPageSpace && top.space.videos.loaded
	})
	if len(a.bili.stack) != 2 {
		t.Fatalf("stack depth = %d, want 2", len(a.bili.stack))
	}

	// Default back shortcut (Alt+Left) pops UP space back to player.
	tt.Key(ui.Alt, ui.KeyLeft)
	tt.Frame()
	if top := a.bili.top(); top == nil || top.kind != biliPagePlayer || len(a.bili.stack) != 1 {
		t.Fatalf("after Alt+Left: top=%+v stack=%d, want player depth 1", top, len(a.bili.stack))
	}

	// macOS Cmd+[ or Backspace pops player back to home.
	if runtime.GOOS == "darwin" {
		tt.Key(ui.Cmd, ui.KeyBracketLeft)
	} else {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Frame()
	if a.bili.top() != nil {
		t.Fatalf("after back key from player: top=%+v, want nil (home)", a.bili.top())
	}

	// Re-open video, rebind 点赞 / 取消点赞 to U and 返回上一页 to K via Settings -> 快捷键.
	a.biliOpenVideo(bili.Video{AID: 300, BVID: "BV1cm0000001", CID: 3001, Title: "评论区测试片", Duration: time.Minute})
	tt.Frame()
	waitUntil(t, a, tt, "reopened player", func() bool { return a.bili.player != nil && a.bili.player.detailLoaded })

	a.openSettings(settingsKeys)
	tt.Frame()
	tvClickScrolled(t, a, tt, "修改点赞 / 取消点赞的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyU)
	tt.Frame()
	tvClickScrolled(t, a, tt, "修改返回上一页的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyK)
	tt.Frame()
	if a.bound(actBiliLike).name != "U" || a.bound(actBiliBack).name != "K" {
		t.Fatalf("rebound names: like=%q back=%q, want U / K", a.bound(actBiliLike).name, a.bound(actBiliBack).name)
	}
	a.settingsOpen = false
	tt.Frame()

	// Old default Q no longer likes; new key U likes.
	tt.Key(0, ui.KeyQ)
	tt.Frame()
	if likeCalls.Load() != 0 {
		t.Fatalf("old key Q still liked (%d calls)", likeCalls.Load())
	}
	tt.Key(0, ui.KeyU)
	tt.Frame()
	waitUntil(t, a, tt, "rebound U liked", func() bool { return likeCalls.Load() == 1 })

	// Old default Alt+Left no longer pops; new key K pops back to home.
	tt.Key(ui.Alt, ui.KeyLeft)
	tt.Frame()
	if !a.biliPlaying() {
		t.Fatal("old back key Alt+Left still popped after rebind")
	}
	tt.Key(0, ui.KeyK)
	tt.Frame()
	if a.bili.top() != nil {
		t.Fatalf("rebound back key K did not pop: top=%+v", a.bili.top())
	}

	// Settings persistence round-trip.
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.bound(actBiliLike).name != "U" || next.bound(actBiliBack).name != "K" {
		t.Fatalf("persisted bindings: like=%q back=%q, want U / K", next.bound(actBiliLike).name, next.bound(actBiliBack).name)
	}
}
