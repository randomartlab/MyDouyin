package app

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

type fakeGlobalShortcutHost struct {
	callbacks map[string]func()
	reject    map[string]bool
}

func newFakeGlobalShortcutHost() *fakeGlobalShortcutHost {
	return &fakeGlobalShortcutHost{
		callbacks: map[string]func(){},
		reject:    map[string]bool{},
	}
}

func (f *fakeGlobalShortcutHost) Register(acc string, fn func()) error {
	if f.reject[acc] {
		return errors.New("already registered by another application")
	}
	if _, exists := f.callbacks[acc]; exists {
		return errors.New("accelerator already registered")
	}
	f.callbacks[acc] = fn
	return nil
}

func (f *fakeGlobalShortcutHost) Unregister(acc string) {
	delete(f.callbacks, acc)
}

func TestPipPinToggle(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 2)
	for _, s := range p.list {
		ready(t, s)
	}
	a := withRoots(&app{pages: []*page{p}})
	if a.pipUnpinned || !a.pipPinned() {
		t.Fatalf("PiP should default to pinned: pipUnpinned=%v pipPinned=%v", a.pipUnpinned, a.pipPinned())
	}

	a.setPip(true)
	pt := newPipTester(a, 480, 270)
	pt.Move(240, 120)
	pt.Frame()

	if _, ok := pt.Access("取消置顶"); !ok {
		t.Fatalf("expected pinned PiP bar to show 取消置顶; texts=%q", pt.Texts())
	}
	if err := pt.Click("取消置顶"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if !a.pipUnpinned || a.pipPinned() {
		t.Fatalf("clicking 取消置顶 should unpin PiP: pipUnpinned=%v pipPinned=%v", a.pipUnpinned, a.pipPinned())
	}
	if _, ok := pt.Access("窗口置顶"); !ok {
		t.Fatalf("expected unpinned PiP bar to show 窗口置顶; texts=%q", pt.Texts())
	}

	// Playback controls continue working while PiP is unpinned.
	if err := pt.Click("暂停"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if !a.paused {
		t.Fatal("expected PiP 暂停 button to pause playback while unpinned")
	}
	if err := pt.Click("播放"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if a.paused {
		t.Fatal("expected PiP 播放 button to resume playback while unpinned")
	}
	if err := pt.Click("下一个"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if p.idx != 1 || !a.pipUnpinned {
		t.Fatalf("expected PiP 下一个 to advance while preserving unpinned state: idx=%d pipUnpinned=%v", p.idx, a.pipUnpinned)
	}

	// Clicking 窗口置顶 re-pins PiP, and Cmd+Shift+T toggles it from the keyboard.
	if err := pt.Click("窗口置顶"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if a.pipUnpinned || !a.pipPinned() {
		t.Fatalf("clicking 窗口置顶 should re-pin PiP: pipUnpinned=%v pipPinned=%v", a.pipUnpinned, a.pipPinned())
	}
	pt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	pt.Frame()
	if !a.pipUnpinned {
		t.Fatal("expected Cmd+Shift+T in PiP to unpin PiP")
	}
}

func TestShortcutGlobalPlayPause(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	host := newFakeGlobalShortcutHost()
	p := stub("推荐", 1)
	ready(t, p.list[0])
	a := withRoots(&app{pages: []*page{p}, globalKeys: host})
	stubOfflineServices(a)
	a.loadSettings(file)
	t.Cleanup(func() {
		a.hgClose()
		a.settingsSave.cancel()
	})

	if a.bound(actGlobalPlay).name != "未设置" || len(host.callbacks) != 0 {
		t.Fatalf("expected 全局播放 / 暂停 unbound by default: bound=%q registered=%d", a.bound(actGlobalPlay).name, len(host.callbacks))
	}

	a.openSettings(settingsKeys)
	tt := newTester(a)
	tt.Frame()

	if !tt.HasText("全局播放 / 暂停") {
		t.Fatalf("expected Settings → Shortcuts to list 全局播放 / 暂停; texts=%q", tt.Texts())
	}

	tvClickScrolled(t, a, tt, "修改全局播放 / 暂停的快捷键")
	tt.Frame()

	// Plain keys without Ctrl/Alt/Super or F1-F12 are rejected so typing in other apps is unaffected.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if a.keyRec == nil || !tt.HasText("全局播放 / 暂停在别的程序里也生效") || len(a.bound(actGlobalPlay).combos) != 0 {
		t.Fatalf("expected plain Space to be rejected for 全局播放 / 暂停: rec=%+v texts=%q", a.keyRec, tt.Texts())
	}

	// Binding Ctrl+Alt+P succeeds and registers the OS global shortcut.
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyP)
	tt.Frame()
	cb := host.callbacks["Ctrl+Alt+P"]
	if a.keyRec != nil || cb == nil {
		t.Fatalf("expected Ctrl+Alt+P registered for 全局播放 / 暂停: rec=%+v callbacks=%v", a.keyRec, host.callbacks)
	}

	a.settingsOpen = false
	tt.Frame()

	// Firing the global shortcut toggles active playback in the main window without hiding it.
	cb()
	if !a.paused || a.bossHidden || a.inTray {
		t.Fatalf("first global play/pause press: paused=%v bossHidden=%v inTray=%v", a.paused, a.bossHidden, a.inTray)
	}
	cb()
	if a.paused || a.bossHidden || a.inTray {
		t.Fatalf("second global play/pause press: paused=%v bossHidden=%v inTray=%v", a.paused, a.bossHidden, a.inTray)
	}

	// Firing the global shortcut in PiP mode pauses and resumes PiP playback without closing PiP.
	a.setPip(true)
	cb()
	if !a.paused || !a.pipOn || a.bossHidden {
		t.Fatalf("global play/pause in PiP (pause): paused=%v pipOn=%v bossHidden=%v", a.paused, a.pipOn, a.bossHidden)
	}
	cb()
	if a.paused || !a.pipOn || a.bossHidden {
		t.Fatalf("global play/pause in PiP (resume): paused=%v pipOn=%v bossHidden=%v", a.paused, a.pipOn, a.bossHidden)
	}
	a.setPip(false)

	// Firing the global shortcut in another active player mode (Hongguo) toggles its episode playback.
	a.mode = modeHongguo
	a.ensureHG()
	a.hg.stack = []*hgPage{{kind: hgPagePlayer}}
	a.hg.player = &hgPlayer{
		episodes: []hg.Episode{{ID: "ep-1", Index: 1}},
		pl:       players{vp: p.list[0].vp},
	}
	cb()
	if !a.hg.player.paused {
		t.Fatal("expected global play/pause to pause active Hongguo playback")
	}
	cb()
	if a.hg.player.paused {
		t.Fatal("expected global play/pause to resume paused Hongguo playback")
	}

	// Swapping the bound global shortcut onto 老板键 unregisters first without self-conflict,
	// and OS conflicts report globalPlayErr in Settings → Shortcuts.
	a.bindKey(actBoss, keyCombo{ui.Ctrl | ui.Alt, ui.KeyP})
	if a.bossErr != "" || host.callbacks["Ctrl+Alt+P"] == nil || a.globalPlayAcc != "" {
		t.Fatalf("expected swapping Ctrl+Alt+P onto 老板键 to succeed cleanly: bossErr=%q globalPlayAcc=%q", a.bossErr, a.globalPlayAcc)
	}

	host.reject["F8"] = true
	a.bindKey(actGlobalPlay, keyCombo{0, ui.KeyF8})
	a.openSettings(settingsKeys)
	tt.Frame()
	if a.globalPlayErr == "" || !tt.HasText("这个键被别的程序占用了，换一个") {
		t.Fatalf("expected OS registration conflict message in Settings → Shortcuts: err=%q texts=%q", a.globalPlayErr, tt.Texts())
	}

	// Resetting shortcuts and quitting clean up registered global accelerators.
	delete(host.reject, "F8")
	a.bindKey(actGlobalPlay, keyCombo{0, ui.KeyF8})
	if host.callbacks["F8"] == nil {
		t.Fatal("expected F8 registered for 全局播放 / 暂停")
	}
	a.resetKeys()
	if len(host.callbacks) != 0 || a.globalPlayAcc != "" || a.bossAcc != "" {
		t.Fatalf("expected resetKeys to unregister global shortcuts: callbacks=%v globalPlayAcc=%q bossAcc=%q", host.callbacks, a.globalPlayAcc, a.bossAcc)
	}
	a.bindKey(actGlobalPlay, keyCombo{0, ui.KeyF9})
	a.unregisterGlobalKeys()
	if len(host.callbacks) != 0 || a.globalPlayAcc != "" {
		t.Fatalf("expected unregisterGlobalKeys to clear global shortcuts on quit: callbacks=%v globalPlayAcc=%q", host.callbacks, a.globalPlayAcc)
	}
}
