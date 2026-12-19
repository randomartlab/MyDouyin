package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo"
)

type fakeTray struct {
	onClick      func()
	onRightClick func()
	menu         *mygo.Menu
	icon         []byte
	tip          string
	popUps       int
	hidden       bool
	destroyed    bool
}

func (f *fakeTray) OnClick(fn func()) func() {
	f.onClick = fn
	return func() { f.onClick = nil }
}

func (f *fakeTray) OnRightClick(fn func()) func() {
	f.onRightClick = fn
	return func() { f.onRightClick = nil }
}

func (f *fakeTray) SetIcon(icon []byte, _ bool) error { f.icon = icon; return nil }
func (f *fakeTray) SetToolTip(tip string)             { f.tip = tip }
func (f *fakeTray) SetMenu(m *mygo.Menu)              { f.menu = m }
func (f *fakeTray) SetVisible(on bool)                { f.hidden = !on }
func (f *fakeTray) PopUpMenu()                        { f.popUps++ }
func (f *fakeTray) Destroy()                          { f.destroyed = true }

func fakeTrayFactory() (func() (trayHandle, error), *[]*fakeTray) {
	var created []*fakeTray
	return func() (trayHandle, error) {
		tr := &fakeTray{}
		created = append(created, tr)
		return tr, nil
	}, &created
}

func TestIndicatorTrayMenu(t *testing.T) {
	factory, created := fakeTrayFactory()
	p := stub("推荐", 1)
	ready(t, p.list[0])
	a := withRoots(&app{pages: []*page{p}, newTray: func() (trayHandle, error) {
		tr, err := factory()
		return &indicatorTray{trayHandle: tr}, err
	}})
	a.setAlwaysShowTray(true)
	tr := (*created)[0]
	item := func(label string) *mygo.MenuItem {
		if tr.menu == nil {
			t.Fatal("no menu mounted for the indicator host")
		}
		for _, it := range tr.menu.Items() {
			if it.Label == tl(label) {
				return it
			}
		}
		return nil
	}
	if item("暂停") == nil || item("隐藏到托盘") == nil || item("退出") == nil {
		t.Fatal("missing initial tray actions")
	}
	menu := tr.menu
	a.syncTray()
	a.redraw()
	if tr.menu != menu {
		t.Fatal("unchanged state replaced the native menu")
	}
	item("隐藏到托盘").Click(nil, nil)
	if item("隐藏到托盘") != nil || item("播放") == nil || tr.hidden {
		t.Fatal("hidden window did not retain its paused tray menu")
	}
	item("播放").Click(nil, nil)
	item("静音").Click(nil, nil)
	if item("暂停") == nil || item("取消静音") == nil {
		t.Fatal("hidden tray actions left stale labels")
	}
	item("打开 MyDouyin").Click(nil, nil)
	if item("隐藏到托盘") == nil {
		t.Fatal("show did not restore the hide action")
	}
	defer setUILang(uiLang())
	setUILang(langEnglish)
	a.redraw()
	if item("暂停") == nil || item("退出") == nil {
		t.Fatal("menu language did not follow the window")
	}
	a.setAlwaysShowTray(false)
	if !tr.hidden || tr.destroyed {
		t.Fatal("disabling should make the indicator passive")
	}
	a.setVolume(0.5, false)
	a.setAlwaysShowTray(true)
	if len(*created) != 1 || tr.hidden || tr.destroyed || item("静音") == nil {
		t.Fatal("re-enabling should reuse the indicator with current actions")
	}
	a.quitting = true
	a.syncTray()
	if !tr.destroyed || a.tray != nil {
		t.Fatal("quit did not release the indicator")
	}
}

func TestAlwaysShowTrayLifecycle(t *testing.T) {
	factory, created := fakeTrayFactory()
	a := withRoots(&app{
		pages:   []*page{stub("推荐", 1)},
		newTray: factory,
	})

	// Default (alwaysShowTray == false): launch sync creates no tray icon.
	a.syncTray()
	if len(*created) != 0 || a.tray != nil {
		t.Fatalf("expected no tray by default, got created=%d tray=%v", len(*created), a.tray)
	}

	// Hide to tray creates an icon; restore removes it when alwaysShowTray is off.
	if !a.hideToTray() {
		t.Fatal("hideToTray() returned false")
	}
	if len(*created) != 1 || a.tray == nil || !a.inTray {
		t.Fatalf("after hideToTray: created=%d tray=%v inTray=%v", len(*created), a.tray, a.inTray)
	}
	first := (*created)[0]
	a.showFromTray()
	if a.inTray || a.tray != nil || !first.destroyed {
		t.Fatalf("restore with alwaysShowTray=false should remove tray: inTray=%v tray=%v destroyed=%v", a.inTray, a.tray, first.destroyed)
	}

	// Live toggle ON creates tray icon immediately while window is visible.
	a.setAlwaysShowTray(true)
	if len(*created) != 2 || a.tray == nil {
		t.Fatalf("setAlwaysShowTray(true) did not create tray: created=%d tray=%v", len(*created), a.tray)
	}
	resident := (*created)[1]
	resident.onRightClick()
	if resident.popUps != 1 || resident.menu != nil {
		t.Fatal("popup tray should clear its menu after right click")
	}

	// Hide and restore keep the resident tray icon intact.
	if !a.hideToTray() {
		t.Fatal("hideToTray() failed with resident tray")
	}
	if len(*created) != 2 || resident.destroyed {
		t.Fatalf("hideToTray should reuse resident tray: created=%d destroyed=%v", len(*created), resident.destroyed)
	}
	resident.onClick()
	if a.inTray || a.tray != resident || resident.destroyed {
		t.Fatalf("tray click restore with alwaysShowTray=true failed: inTray=%v sameTray=%v destroyed=%v", a.inTray, a.tray == resident, resident.destroyed)
	}

	// Disabling alwaysShowTray while hidden in tray keeps tray until restore.
	if !a.hideToTray() {
		t.Fatal("second hideToTray() failed")
	}
	a.setAlwaysShowTray(false)
	if a.tray != resident || resident.destroyed {
		t.Fatalf("disabling alwaysShowTray while hidden must keep tray: sameTray=%v destroyed=%v", a.tray == resident, resident.destroyed)
	}
	a.showFromTray()
	if a.tray != nil || !resident.destroyed {
		t.Fatalf("restoring after disabling alwaysShowTray should destroy tray: tray=%v destroyed=%v", a.tray, resident.destroyed)
	}

	// Live toggle ON then OFF while visible destroys tray immediately.
	a.setAlwaysShowTray(true)
	if len(*created) != 3 || a.tray == nil {
		t.Fatalf("re-enabling alwaysShowTray failed: created=%d tray=%v", len(*created), a.tray)
	}
	third := (*created)[2]
	a.setAlwaysShowTray(false)
	if a.tray != nil || !third.destroyed {
		t.Fatalf("setAlwaysShowTray(false) while visible should destroy tray: tray=%v destroyed=%v", a.tray, third.destroyed)
	}

	// Quit tears down resident tray cleanly and refuses creating a new one.
	a.setAlwaysShowTray(true)
	if len(*created) != 4 || a.tray == nil {
		t.Fatalf("enable before quit failed: created=%d tray=%v", len(*created), a.tray)
	}
	fourth := (*created)[3]
	a.quitting = true
	a.syncTray()
	if a.tray != nil || !fourth.destroyed {
		t.Fatalf("quit should destroy resident tray: tray=%v destroyed=%v", a.tray, fourth.destroyed)
	}
	if a.makeTray() || len(*created) != 4 {
		t.Fatalf("makeTray while quitting should fail: created=%d", len(*created))
	}
}

func TestAlwaysShowTrayStartupPersistence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	a.setAlwaysShowTray(true)
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings: %v", err)
	}

	factory, created := fakeTrayFactory()
	reloaded := withRoots(&app{
		pages:   []*page{stub("推荐", 1)},
		newTray: factory,
	})
	reloaded.loadSettings(file)
	if !reloaded.alwaysShowTray {
		t.Fatal("alwaysShowTray did not persist across reload")
	}
	if len(*created) != 1 || reloaded.tray == nil || (*created)[0].destroyed {
		t.Fatalf("expected tray created on launch with alwaysShowTray=true: created=%d tray=%v", len(*created), reloaded.tray)
	}
}

func TestTrayMenuActionsVisibleAndHidden(t *testing.T) {
	factory, created := fakeTrayFactory()
	p := stub("推荐", 1)
	ready(t, p.list[0])
	quitCalled := false
	a := withRoots(&app{
		pages:   []*page{p},
		volume:  0.8,
		newTray: factory,
		quit:    func() { quitCalled = true },
	})
	a.setAlwaysShowTray(true)

	findItem := func(label string) *mygo.MenuItem {
		for _, item := range a.trayMenuItems() {
			if item.Label == label {
				return item
			}
		}
		return nil
	}
	menuLabels := func() []string {
		var out []string
		for _, item := range a.trayMenuItems() {
			if item.Label != "" {
				out = append(out, item.Label)
			}
		}
		return out
	}

	// Visible window: menu offers play/pause, mute, show, hide to tray, and quit.
	labels := menuLabels()
	for _, want := range []string{tl("暂停"), tl("静音"), tl("打开 MyDouyin"), tl("隐藏到托盘"), tl("退出")} {
		if !slices.Contains(labels, want) {
			t.Fatalf("visible trayMenuItems() = %v, missing %q", labels, want)
		}
	}

	// Play/pause toggles playback state and updates menu label.
	findItem(tl("暂停")).Click(nil, nil)
	if !a.paused {
		t.Fatal("clicking tray 暂停 did not pause playback")
	}
	if findItem(tl("播放")) == nil {
		t.Fatalf("expected tray 播放 after pause, got %v", menuLabels())
	}
	findItem(tl("播放")).Click(nil, nil)
	if a.paused {
		t.Fatal("clicking tray 播放 did not resume playback")
	}

	// Mute toggles audio state and updates menu label.
	findItem(tl("静音")).Click(nil, nil)
	if !a.muted {
		t.Fatal("clicking tray 静音 did not mute")
	}
	if findItem(tl("取消静音")) == nil {
		t.Fatalf("expected tray 取消静音 after mute, got %v", menuLabels())
	}
	findItem(tl("取消静音")).Click(nil, nil)
	if a.muted {
		t.Fatal("clicking tray 取消静音 did not unmute")
	}

	// Hide to tray hides window, pauses playback, and omits 隐藏到托盘 while hidden.
	findItem(tl("隐藏到托盘")).Click(nil, nil)
	if !a.inTray || !a.paused {
		t.Fatalf("隐藏到托盘 failed: inTray=%v paused=%v", a.inTray, a.paused)
	}
	if findItem(tl("隐藏到托盘")) != nil {
		t.Fatalf("hidden tray menu should omit 隐藏到托盘: %v", menuLabels())
	}

	// Show restores window and keeps resident tray icon.
	findItem(tl("打开 MyDouyin")).Click(nil, nil)
	if a.inTray || a.tray == nil || (*created)[0].destroyed {
		t.Fatalf("打开 MyDouyin failed: inTray=%v tray=%v destroyed=%v", a.inTray, a.tray, (*created)[0].destroyed)
	}

	// Quit invokes app.quit cleanly.
	findItem(tl("退出")).Click(nil, nil)
	if !quitCalled {
		t.Fatal("clicking tray 退出 did not call quit")
	}
}

// #785: minimized to the tray, 切走窗口时 still decides what plays. 自动暂停
// pauses it and coming back plays it on, unless the user paused it first;
// 自动小窗播放 opens 小窗 in place of the tray, closed as the window comes
// back; 不处理 pauses as the tray did. 缩到托盘时继续播放 overrides each and
// plays on in the tray, and closing to the tray pauses without 小窗 or resume.
func TestMinimizeToTrayFollowsBlurAction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                 string
		blur                 string
		keepPlaying, paused  bool // as the window goes
		inTray, pip, playing bool // after going
		playsBack            bool // after coming back
	}{
		{name: "自动暂停", blur: blurPause, inTray: true, playsBack: true},
		{name: "自动暂停, paused by the user", blur: blurPause, paused: true, inTray: true},
		{name: "自动小窗播放", blur: blurPip, pip: true, playing: true, playsBack: true},
		{name: "自动小窗播放, nothing playing", blur: blurPip, paused: true, inTray: true},
		{name: "不处理", blur: blurKeep, inTray: true},
		{name: "自动暂停, keep playing", blur: blurPause, keepPlaying: true, inTray: true, playing: true, playsBack: true},
		{name: "自动小窗播放, keep playing", blur: blurPip, keepPlaying: true, inTray: true, playing: true, playsBack: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			factory, _ := fakeTrayFactory()
			a := withRoots(&app{pages: []*page{stub("推荐", 2)}, newTray: factory})
			newTester(a).Frame()
			a.minimizeToTray, a.trayKeepsPlaying, a.blurAction = true, tc.keepPlaying, tc.blur
			if tc.paused {
				a.toggle()
			}

			a.minimizedToTray()
			a.leftApp() // the minimize's blur, once settled
			if a.inTray != tc.inTray || a.pipOn != tc.pip || a.paused == tc.playing {
				t.Fatalf("minimized: in the tray %v, 小窗 %v, paused %v", a.inTray, a.pipOn, a.paused)
			}

			if a.inTray {
				a.showFromTray()
			}
			a.cameBack() // the window's focus
			if a.inTray || a.pipOn || a.paused == tc.playsBack {
				t.Fatalf("came back: in the tray %v, 小窗 %v, paused %v", a.inTray, a.pipOn, a.paused)
			}
		})
	}
}

func TestExternalTrayRestore(t *testing.T) {
	factory, _ := fakeTrayFactory()
	a := withRoots(&app{pages: []*page{stub("推荐", 2)}, newTray: factory})
	newTester(a).Frame()
	a.minimizeToTray, a.blurAction = true, blurPause
	a.minimizedToTray()
	a.cameBack() // Dock activated the window without a tray click
	if a.inTray || a.tray != nil || a.paused {
		t.Fatal("external restore left tray or pause active")
	}
	a.leftApp()
	if !a.paused {
		t.Fatal("switching away again did not pause")
	}
}

func TestPauseOnOpenWhileAway(t *testing.T) {
	for _, tc := range []struct {
		name             string
		tray, keep, want bool
	}{
		{"blur", false, false, true}, {"tray", true, false, true}, {"keep playing", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			factory, _ := fakeTrayFactory()
			hp := &hgPlayer{}
			a := withRoots(&app{
				pages: []*page{stub("推荐", 2)}, mode: modeHongguo, newTray: factory,
				hg: &hgApp{player: hp, stack: []*hgPage{{kind: hgPagePlayer}}},
			})
			a.minimizeToTray, a.trayKeepsPlaying, a.blurAction = tc.tray, tc.keep, blurPause
			pause := a.pauseOnOpen()
			if tc.tray {
				a.minimizedToTray()
			}
			a.leftApp()
			vp := &fakeHGVideoPlayer{}
			hp.pl.vp = vp
			hp.paused = pause()
			if hp.paused != tc.want {
				t.Fatalf("opened paused=%v, want %v", hp.paused, tc.want)
			}
			a.cameBack()
			if tc.want && !vp.Playing() {
				t.Fatal("focus did not resume the newly opened episode")
			}
			if pause() {
				t.Fatal("stream opening after return still paused")
			}
		})
	}
}

// #785: closing to the tray is not leaving the app: it pauses, opens no
// 小窗 and plays nothing on as the window comes back, whatever 切走窗口时.
func TestCloseToTrayIgnoresBlurAction(t *testing.T) {
	t.Parallel()
	for _, blur := range []string{blurPause, blurPip} {
		factory, _ := fakeTrayFactory()
		a := withRoots(&app{pages: []*page{stub("推荐", 2)}, newTray: factory})
		newTester(a).Frame()
		a.closeToTray, a.blurAction = true, blur
		if !a.keepInTray() || !a.hideToTray() || !a.paused || a.pipOn {
			t.Fatalf("%s: closed: paused %v, 小窗 %v", blur, a.paused, a.pipOn)
		}
		a.showFromTray()
		a.cameBack()
		if !a.paused {
			t.Fatalf("%s: came back from a close, the video plays", blur)
		}
	}
}

// #744 and #785: a search result playing in the single-column list is let
// go as the window is minimized to the tray, so 自动暂停 has nothing to play
// on as it comes back.
func TestMinimizeToTraySearchInline(t *testing.T) {
	a, p, tt := singleSearchFixture(t)
	factory, _ := fakeTrayFactory()
	a.newTray = factory
	searchClick(t, tt, "单列")
	one := p.list[0]
	ready(t, one)
	searchClick(t, tt, "在列表中播放")
	a.minimizeToTray, a.blurAction = true, blurPause

	a.minimizedToTray()
	if !a.inTray || a.searchInline != nil || a.blurResume != nil {
		t.Fatalf("minimized: in the tray %v, inline %v, resume set %v", a.inTray, a.searchInline != nil, a.blurResume != nil)
	}
	a.showFromTray()
	a.cameBack()
	if a.searchInline != nil || (one.vp != nil && one.vp.Playing()) {
		t.Fatal("came back, the let-go result plays")
	}
}
