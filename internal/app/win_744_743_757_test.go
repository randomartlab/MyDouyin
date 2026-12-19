package app

import (
	"path/filepath"
	"testing"
	"time"
)

// #744: with 自动暂停, a search result playing in the single-column list
// pauses as the app is left (Alt+Tab, or minimized, which mygo now tells
// as a blur) and plays on as it comes back; one the user paused stays
// paused, and a locked screen pauses it too.
func TestLeavingTheAppPausesSearchInline(t *testing.T) {
	a, p, tt := singleSearchFixture(t)
	searchClick(t, tt, "单列")
	one := p.list[0]
	ready(t, one)
	searchClick(t, tt, "在列表中播放")
	if a.searchInline != one || one.vp == nil || !one.vp.Playing() || p.plays() {
		t.Fatal("the result did not play inline")
	}
	a.blurAction = blurPause

	a.leftApp()
	if !a.paused || one.vp.Playing() {
		t.Fatal("left the app, the result plays on in the list")
	}
	a.cameBack()
	if a.paused || !one.vp.Playing() {
		t.Fatal("came back, the result stays paused")
	}

	searchClick(t, tt, "暂停") // the user pauses it
	a.leftApp()
	a.cameBack()
	if !a.paused || one.vp.Playing() {
		t.Fatal("came back, the result the user paused plays")
	}

	searchClick(t, tt, "播放")
	a.pauseOnScreenLock()
	if !a.paused || one.vp.Playing() {
		t.Fatal("the screen locked, the result plays on in the list")
	}
}

// #757: 全屏时使用最大化窗口形态 is kept in settings.json for the next
// launch, and a settings backup carries it to another computer.
func TestFullScreenMaximizedSetting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a := &app{}
	a.loadSettings(filepath.Join(dir, "settings.json"))
	if a.fullScreenMaximized {
		t.Fatal("on by default")
	}
	a.fullScreenMaximized = true
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if !next.fullScreenMaximized {
		t.Fatal("not read back after a restart")
	}

	b, err := a.settingsBackupJSON(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	other := &app{}
	other.loadSettings(filepath.Join(dir, "other.json"))
	if _, err := other.restoreSettings(b); err != nil {
		t.Fatal(err)
	}
	if !other.fullScreenMaximized {
		t.Fatal("not restored from a settings backup")
	}
}
