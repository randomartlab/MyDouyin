package app

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"runtime"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// tray.png is logo.png at 32 pixels, the size a tray icon is drawn at.
//
//go:embed tray.png
var trayPNG []byte

var unreadTrayPNG = sync.OnceValue(func() []byte {
	src, err := png.Decode(bytes.NewReader(trayPNG))
	if err != nil {
		return trayPNG
	}
	icon := image.NewRGBA(src.Bounds())
	draw.Draw(icon, icon.Bounds(), src, image.Point{}, draw.Src)
	// White keyline keeps the red dot distinct over both halves of the logo.
	for y := 0; y < 15; y++ {
		for x := 17; x < 32; x++ {
			r2 := (x-24)*(x-24) + (y-7)*(y-7)
			switch {
			case r2 <= 30:
				icon.SetRGBA(x, y, color.RGBA{243, 42, 69, 255})
			case r2 <= 49:
				icon.Set(x, y, color.White)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, icon); err != nil {
		return trayPNG
	}
	return buf.Bytes()
})

// keepInTray decides what closing the main window does: with 关闭窗口时缩到
// 托盘 on it keeps the app (true), the video paused unless 缩到托盘时继续播放
// is on; off, or once a quit is under way, the window closes and the app
// with it.
func (a *app) keepInTray() bool {
	if !a.closeToTray || a.quitting {
		return false
	}
	a.pauseForTray()
	return true
}

// pauseForTray pauses what plays as the window goes to the tray, unless
// 缩到托盘时继续播放 keeps it playing, as for music (#362).
func (a *app) pauseForTray() {
	a.blurAutoPause, a.blurResume = false, nil
	if !a.trayKeepsPlaying {
		a.pausePlayback()
	}
	a.syncFollowAway()
}

// minimizedToTray runs as the main window is minimized: with 最小化窗口时缩
// 到托盘 on (#362) the window goes on to the tray. Minimizing is leaving the
// app, so 切走窗口时 still decides what plays (#785): 自动暂停 pauses it to
// play on as the window comes back, 自动小窗播放 opens 小窗 instead of the
// tray, the window left minimized for 小窗 to return to. 缩到托盘时继续播放
// overrides both and plays on in the tray; with 不处理, or nothing for 小窗
// to play, the tray pauses as a close does. 小窗 minimizes the window
// itself, and 老板键 and a quit hide it their own way. Without a tray the
// window stays minimized, and the blur that follows does 切走窗口时.
func (a *app) minimizedToTray() {
	if !a.minimizeToTray || a.pipOn || a.bossHidden || a.quitting || a.inTray {
		return
	}
	follow := !a.trayKeepsPlaying
	if follow && a.blurAction == blurPip {
		if a.leaveAs(blurPip); a.pipOn {
			return
		}
	}
	if !a.hideToTray() {
		return
	}
	if follow && a.blurAction == blurPause {
		a.leaveAs(blurPause)
	} else {
		a.pauseForTray()
	}
}

// pausePlayback pauses the player showing, if it plays, and returns what
// plays it on again; nil when nothing played.
func (a *app) pausePlayback() func() {
	toggle := a.playToggle()
	if toggle != nil {
		toggle()
	}
	return toggle
}

// playToggle is what pauses the player showing, nil while none plays.
func (a *app) playToggle() func() {
	var toggle func()
	switch {
	case a.isShortVideo():
		if !a.paused {
			toggle = a.toggle
		}
	case a.hgPlaying():
		if hp := a.hg.player; hp != nil && !hp.paused && !hp.finished {
			toggle = a.hgTogglePlay
		}
	case a.biliPlaying():
		if bp := a.bili.player; bp != nil && !bp.paused && !bp.finished {
			toggle = a.biliTogglePlay
		}
	case a.biliLivePlaying():
		if lp := a.bili.live; lp != nil && !lp.paused {
			toggle = a.biliToggleLivePlay
		}
	case a.ytPlaying():
		if yp := a.yt.player; yp != nil && !yp.paused && !yp.finished {
			toggle = a.ytTogglePlay
		}
	case a.rrPlaying():
		if rp := a.rr.player; rp != nil && !rp.paused && !rp.finished {
			toggle = a.rrTogglePlay
		}
	case a.tvPlaying() || a.tvLivePlaying():
		if tp := a.tv.player; tp != nil && !tp.paused && !tp.finished {
			toggle = a.tvTogglePlay
		}
	case a.pluginPlaying():
		if p := a.activePlugin(); p != nil && p.player != nil && !p.player.paused && !p.player.finished {
			toggle = a.pluginTogglePlay
		}
	}
	if toggle == nil && a.xmActivelyPlaying() {
		toggle = a.xmTogglePlay
	}
	return toggle
}

// What leaving the app for another's window does to what plays, as
// 切走窗口时 chooses (#220): nothing, a pause, or 小窗.
const (
	blurKeep  = ""
	blurPause = "pause"
	blurPip   = "pip"
)

var blurActions = []struct{ value, label string }{{blurKeep, "不处理"}, {blurPause, "自动暂停"}, {blurPip, "自动小窗播放"}}

// blurSettle is how long after the main window loses the keyboard the app
// looks whether it is still the active one: a window or a menu of its own
// that took the keyboard is not leaving it.
const blurSettle = 150 * time.Millisecond

// blurResumeClickWindow is how long after cameBack auto-resumes playback that
// the window-activating pointer click on a video surface or play/pause button
// is absorbed instead of immediately pausing playback again (#510).
const blurResumeClickWindow = 200 * time.Millisecond

// blurResumeDoubleWindow bounds how long after an absorbed click 1 on a
// long-video surface its paired click 2 (ev.Clicks == 2) skips videoInput's
// undo-toggle so double-clicking an unfocused video enters full screen while
// staying playing.
const blurResumeDoubleWindow = time.Second

// blurResumeClick tracks the single window-activating click paired with
// cameBack's auto-resume across both OS event orderings (focus-before-press and
// press-before-focus).
const (
	blurPressNone uint8 = iota
	blurPressPending
	blurPressAbsorbed
)

type blurResumeClick struct {
	armedAt  time.Time // non-zero while cameBack's auto-resume can still absorb a click
	press    uint8     // active primary press state on a video surface
	doubleAt time.Time // when videoInput absorbed click 1 so click 2 skips its undo-toggle
}

func (b *blurResumeClick) reset() { *b = blurResumeClick{} }

// cancelArmed clears an unused post-focus window (for example after a keyboard
// toggle) without disturbing a pointer press already held before cameBack.
func (b *blurResumeClick) cancelArmed() {
	b.armedAt = time.Time{}
	b.doubleAt = time.Time{}
}

func blurWithin(now, since time.Time, limit time.Duration) bool {
	if since.IsZero() {
		return false
	}
	d := now.Sub(since)
	return d >= 0 && d <= limit
}

func (b *blurResumeClick) arm(now time.Time) {
	b.doubleAt = time.Time{}
	if b.press == blurPressPending {
		b.press = blurPressAbsorbed
		b.armedAt = time.Time{}
		return
	}
	b.armedAt = now
}

func (b *blurResumeClick) onPointerDown(now time.Time, clicks int, blurPaused bool) {
	if clicks <= 1 {
		b.doubleAt = time.Time{}
	}
	b.press = blurPressNone
	if !b.armedAt.IsZero() {
		within := blurWithin(now, b.armedAt, blurResumeClickWindow)
		b.armedAt = time.Time{}
		if within && clicks <= 1 {
			b.press = blurPressAbsorbed
			return
		}
	}
	if blurPaused && clicks <= 1 {
		b.press = blurPressPending
	}
}

func (b *blurResumeClick) onPointerUp(now time.Time, clicks int, canceled, trackDouble bool) bool {
	absorbed := b.press == blurPressAbsorbed
	b.press = blurPressNone
	if absorbed {
		if !canceled && trackDouble {
			b.doubleAt = now
		}
		return true
	}
	if !canceled && trackDouble && clicks == 2 && blurWithin(now, b.doubleAt, blurResumeDoubleWindow) {
		b.doubleAt = time.Time{}
		return true
	}
	return false
}

func (b *blurResumeClick) consumeClick(now time.Time) bool {
	if b.armedAt.IsZero() {
		return false
	}
	within := blurWithin(now, b.armedAt, blurResumeClickWindow)
	b.armedAt = time.Time{}
	return within
}

// leftApp runs as the user goes to another app (#220): with 自动暂停 it
// pauses what plays, with 自动小窗播放 it plays it on in 小窗, where
// there is one. 小窗 open already, 老板键 and a quit are left alone.
func (a *app) leftApp() {
	// The tray decided what plays there as the window went (minimizedToTray).
	if a.pipOn || a.stealth.hidMain || a.bossHidden || a.inTray || a.quitting {
		return
	}
	a.leaveAs(a.blurAction)
}

// leaveAs does one of 切走窗口时's choices to what plays as the app is left.
func (a *app) leaveAs(action string) {
	a.blurClick.reset()
	switch action {
	case blurPause:
		a.blurAutoPause = true
		if a.blurResume == nil && (!a.isShortVideo() || a.shortPlays()) {
			a.blurResume = a.pausePlayback()
		}
	case blurPip:
		pip := a.isShortVideo() && a.cur().plays() || a.hgPlaying() || a.biliPlaying() || a.biliLivePlaying() // what 小窗 plays
		if pip && a.playToggle() != nil {
			a.setPip(true)
			a.blurPip = a.pipOn
		}
	}
	a.syncFollowAway()
}

// shortPlays reports whether the Douyin surface shows a video to play or
// pause: the stage, or a search result playing in the single-column list
// (#744), both of which a.toggle pauses.
func (a *app) shortPlays() bool {
	return len(a.pages) > 0 && a.cur().plays() || a.searchInline != nil
}

// cameBack undoes leftApp as the main window has the keyboard again: what
// it paused plays on, unless it plays already, and the 小窗 it opened
// closes, the video back in the main window. What the user paused stays.
func (a *app) cameBack() {
	a.restoreExternalTray()
	a.blurAutoPause = false
	if resume := a.blurResume; resume != nil {
		a.blurResume = nil
		if a.playToggle() == nil {
			resume()
			a.blurClick.arm(a.clockNow())
		}
	}
	if a.blurPip {
		a.blurPip = false
		a.setPip(false)
	}
	a.syncFollowAway()
	if a.mode.isPlugin() { // back from reading on the phone, perhaps
		a.pluginCameBack(a.activePlugin())
	}
}

func (a *app) pauseOnScreenLock() {
	a.blurResume = nil
	a.screenLocked = true
	a.screenLocks++
	if !a.isShortVideo() || a.shortPlays() {
		a.pausePlayback()
	}
	if sp, ok := a.sidePlayback(); ok && !sp.paused && sp.vp != nil && sp.vp.Playing() {
		sp.toggle()
	}
	a.syncFollowAway()
	a.syncAwake()
	a.redraw()
}

// pauseOnOpen captures whether playback should start paused when a stream
// finishes opening, even if the screen has unlocked by then.
func (a *app) pauseOnOpen() func() bool {
	if a.reopeningPaused {
		return func() bool { return true }
	}
	locked, locks := a.screenLocked, a.screenLocks
	return func() bool {
		if locked || locks != a.screenLocks || a.bossHidden {
			return true
		}
		if a.blurAutoPause {
			if a.blurResume == nil {
				a.blurResume = a.playToggle()
			}
			return true
		}
		return a.inTray && !a.trayKeepsPlaying
	}
}

// bossKey is 老板键 (#48): it pauses and hides the window and its Dock or
// taskbar icon at once, behind the tray; pressed again, it brings the
// window back and plays on what it paused.
func (a *app) bossKey() {
	if a.bossHidden {
		resume := a.bossResume
		a.showFromTray()
		mygo.App.Focus() // the app was in the background as the key came
		if resume != nil {
			resume()
		}
		a.redraw()
		return
	}
	a.bossHidden, a.bossResume = true, a.pausePlayback()
	if !a.hideToTray() {
		a.bossHidden, a.bossResume = false, nil
	}
}

// globalPlayKeyNote is what 快捷键 says of 全局播放 / 暂停's key.
const globalPlayKeyNote = "暂停或继续当前播放，不隐藏窗口；在别的程序里也能按"

type globalShortcutHost interface {
	Register(acc string, fn func()) error
	Unregister(acc string)
}

func (a *app) globalShortcuts() globalShortcutHost {
	if a.globalKeys != nil {
		return a.globalKeys
	}
	if a.win != nil {
		return mygo.GlobalShortcut
	}
	return nil
}

func (a *app) boundAccelerator(id keyActionID) string {
	if ks := a.bound(id).combos; len(ks) > 0 {
		return ks[0].accelerator()
	}
	return ""
}

func (a *app) mainPlayControl() (toggle func(), playing bool) {
	if ls, lcell := a.livePipCell(); lcell != nil {
		return func() { a.liveToggleCellPlay(ls) }, !lcell.paused
	}
	switch {
	case a.isShortVideo():
		if p := a.cur(); p != nil && p.plays() {
			return a.toggle, !a.paused
		}
	case a.hgPlaying():
		hp := a.hg.player
		return a.hgTogglePlay, hp != nil && !hp.paused && !hp.finished
	case a.biliPlaying():
		bp := a.bili.player
		return a.biliTogglePlay, bp != nil && !bp.paused && !bp.finished
	case a.biliLivePlaying():
		lp := a.bili.live
		return a.biliToggleLivePlay, lp != nil && !lp.paused
	case a.ytPlaying():
		yp := a.yt.player
		return a.ytTogglePlay, yp != nil && !yp.paused && !yp.finished
	case a.rrPlaying():
		rp := a.rr.player
		return a.rrTogglePlay, rp != nil && !rp.paused && !rp.finished
	case a.tvPlaying() || a.tvLivePlaying():
		tp := a.tv.player
		return a.tvTogglePlay, tp != nil && !tp.paused && !tp.finished
	case a.pluginPlaying():
		p := a.activePlugin()
		return a.pluginTogglePlay, p != nil && p.player != nil && !p.player.paused && !p.player.finished
	case a.mode == modeLive && a.livePlaying():
		playing := false
		if a.ml != nil {
			if idx := a.ml.focusedPlaySlot(); idx >= 0 && idx < len(a.ml.cells) {
				playing = !a.ml.cells[idx].paused
			}
		}
		return a.liveToggleFocusedPlay, playing
	case a.mode == modeXimalaya && a.xmPlaying():
		return a.xmTogglePlay, !a.xm.player.paused
	}
	if a.xmPlaying() {
		return a.xmTogglePlay, !a.xm.player.paused
	}
	if a.fq != nil && a.fq.tts.engine != nil && a.fq.tts.state.Active {
		return a.fq.tts.engine.Toggle, !a.fq.tts.state.Paused
	}
	return nil, false
}

// globalPlayPause pauses or resumes active playback across the main window,
// 小窗, and split playback without hiding or focusing any window (#531).
func (a *app) globalPlayPause() {
	if a.bossHidden {
		return
	}
	a.blurResume = nil
	mainToggle, mainPlaying := a.mainPlayControl()
	var sideToggle func()
	sidePlaying := false
	if sp, ok := a.sidePlayback(); ok && sp.toggle != nil {
		sideToggle, sidePlaying = sp.toggle, !sp.paused
	}
	switch {
	case mainPlaying && sidePlaying:
		a.globalPausedBoth, a.globalPausedSide = true, false
		mainToggle()
		sideToggle()
	case mainPlaying:
		a.globalPausedBoth, a.globalPausedSide = false, false
		mainToggle()
	case sidePlaying:
		a.globalPausedBoth, a.globalPausedSide = false, true
		sideToggle()
	case a.globalPausedBoth && mainToggle != nil && sideToggle != nil:
		a.globalPausedBoth = false
		mainToggle()
		sideToggle()
	case a.globalPausedSide && sideToggle != nil:
		a.globalPausedSide = false
		sideToggle()
	case mainToggle != nil:
		mainToggle()
	case sideToggle != nil:
		sideToggle()
	default:
		return
	}
	a.syncFollowAway()
	a.syncAwake()
	a.redraw()
}

// applyBossKey syncs 老板键, 全局播放 / 暂停 and 全局静音's system-wide
// shortcuts, unregistering changed bindings first so swapping keys between
// global actions never collides with an old registration (#48, #531, #981).
func (a *app) applyBossKey() {
	gs := a.globalShortcuts()
	if gs == nil {
		return
	}
	wantBoss := a.boundAccelerator(actBoss)
	wantPlay := a.boundAccelerator(actGlobalPlay)
	wantMute := a.boundAccelerator(actGlobalMute)
	if a.bossAcc != "" && a.bossAcc != wantBoss {
		gs.Unregister(a.bossAcc)
		a.bossAcc = ""
	}
	if a.globalPlayAcc != "" && a.globalPlayAcc != wantPlay {
		gs.Unregister(a.globalPlayAcc)
		a.globalPlayAcc = ""
	}
	if a.globalMuteAcc != "" && a.globalMuteAcc != wantMute {
		gs.Unregister(a.globalMuteAcc)
		a.globalMuteAcc = ""
	}
	sync := func(want string, acc, keyErr *string, label string, fn func()) {
		if want == *acc && *keyErr == "" {
			return
		}
		if *acc != "" {
			gs.Unregister(*acc)
		}
		*acc, *keyErr = "", ""
		if want == "" {
			return
		}
		if err := gs.Register(want, fn); err != nil {
			log.Printf("douyin: %s %s: %v", label, want, err)
			*keyErr = "这个键被别的程序占用了，换一个"
			return
		}
		*acc = want
	}
	sync(wantBoss, &a.bossAcc, &a.bossErr, "老板键", a.bossKey)
	sync(wantPlay, &a.globalPlayAcc, &a.globalPlayErr, "全局播放 / 暂停", a.globalPlayPause)
	sync(wantMute, &a.globalMuteAcc, &a.globalMuteErr, "全局静音 / 取消静音", a.toggleGlobalMute)
}

func (a *app) unregisterGlobalKeys() {
	gs := a.globalShortcuts()
	if gs == nil {
		return
	}
	for _, acc := range []*string{&a.bossAcc, &a.globalPlayAcc, &a.globalMuteAcc, &a.stealth.acc} {
		if *acc != "" {
			gs.Unregister(*acc)
			*acc = ""
		}
	}
}

// trayHandle is the subset of *mygo.Tray used by desktop tray lifecycle and
// menu management, allowing deterministic unit tests without a native GUI loop.
type trayHandle interface {
	OnClick(fn func()) func()
	OnRightClick(fn func()) func()
	SetMenu(m *mygo.Menu)
	SetIcon([]byte, bool) error
	SetToolTip(string)
	SetVisible(bool)
	PopUpMenu()
	Destroy()
}

// Linux SNI hosts read the exported menu without firing OnRightClick.
// Keep the same indicator registered while passive so its ID stays stable.
type indicatorTray struct {
	trayHandle
	hidden  bool
	refresh func()
}

func defaultNewTray() (trayHandle, error) {
	tr, err := mygo.NewTray(mygo.TrayOptions{Icon: trayPNG, ToolTip: "MyDouyin"})
	if err == nil && runtime.GOOS == "linux" {
		return &indicatorTray{trayHandle: tr}, nil
	}
	return tr, err
}

// Unread DMs keep the tray visible until read, even when the user hasn't
// enabled a permanent tray icon or hidden the main window (#503, #691).
func (a *app) syncTray() {
	switch {
	case a.quitting:
		a.destroyTray()
	case a.alwaysShowTray || a.inTray || a.trayDMUnread() > 0:
		a.makeTray()
		a.refreshTrayMenu()
	default:
		if tr, ok := a.tray.(*indicatorTray); ok {
			a.refreshTrayMenu()
			if !tr.hidden {
				tr.hidden = true
				tr.SetVisible(false)
			}
			return
		}
		a.destroyTray()
	}
}

func (a *app) setAlwaysShowTray(on bool) {
	a.alwaysShowTray = on
	a.syncTray()
}

func (a *app) destroyTray() {
	if a.tray == nil {
		return
	}
	tray := a.tray
	a.tray = nil
	a.trayDMCount = 0
	tray.Destroy()
}

// hideWindowToTray hides a visible main window into the tray and pauses
// playback unless 缩到托盘时继续播放 is enabled (#503).
func (a *app) hideWindowToTray() {
	if a.inTray || a.quitting {
		return
	}
	if a.hideToTray() {
		a.pauseForTray()
	}
}

// onTrayClick handles left-clicking the tray icon: it restores a hidden window
// or focuses an already-visible window without removing a resident tray icon.
func (a *app) onTrayClick() {
	a.showFromTray()
}

// hideToTray hides the window, and its Dock icon, behind a tray icon whose
// click brings them back and whose menu quits, and reports whether it did:
// without a tray nothing could bring the window back, which stays. What
// plays there is followed as in a minimized window.
func (a *app) hideToTray() bool {
	if !a.makeTray() {
		return false
	}
	if a.searchInline != nil {
		a.release(a.searchInline)
	}
	a.setPip(false)
	if a.win != nil {
		a.win.Hide()
		mygo.App.Dock.Hide()
	}
	// Persist debounced settings when hiding to tray so an installer closing
	// the main window and later terminating the tray process cannot lose them (#504).
	if err := a.flushSettings(); err != nil {
		log.Printf("settings: flush on hide to tray: %v", err)
	}
	a.inTray = true
	a.releaseIdleWebViews()
	a.scheduleHeapTrim()
	a.syncFollowAway()
	return true
}

// makeTray makes the tray icon once, and reports whether there is one.
func (a *app) makeTray() bool {
	if a.quitting {
		return false
	}
	if a.tray != nil {
		if tr, ok := a.tray.(*indicatorTray); ok {
			tr.refresh()
			if tr.hidden {
				tr.hidden = false
				tr.SetVisible(true)
			}
		}
		return true
	}
	create := a.newTray
	if create == nil {
		if a.win == nil {
			return false
		}
		create = defaultNewTray
	}
	tray, err := create()
	if err != nil {
		log.Printf("douyin: tray: %v", err)
		return false
	}
	a.tray = tray
	tray.OnClick(a.onTrayClick)
	if tr, ok := tray.(*indicatorTray); ok {
		var last trayMenuState
		mounted := false
		tr.refresh = func() {
			s := a.trayState()
			if mounted && s == last {
				return
			}
			last, mounted = s, true
			tr.SetMenu(mygo.NewMenu(s.items(a)))
		}
		tr.refresh()
		return true
	}
	tray.OnRightClick(func() {
		tray.SetMenu(mygo.NewMenu(a.trayMenuItems()))
		defer tray.SetMenu(nil)
		tray.PopUpMenu()
	})
	return true
}

func (a *app) trayPlayControl() (toggle func(), playing bool, ok bool) {
	if a.isShortVideo() {
		if len(a.pages) == 0 || a.cur() == nil || !a.cur().plays() {
			return nil, false, false
		}
		return a.toggle, !a.paused, true
	}
	toggle = a.playPause(false, false)
	if toggle == nil {
		return nil, false, false
	}
	return toggle, a.trayIsPlaying(), true
}

func (a *app) trayIsPlaying() bool {
	if a.playToggle() != nil {
		return true
	}
	if a.mode == modeLive && a.livePlaying() && a.ml != nil {
		slotIdx := a.ml.focusedPlaySlot()
		if slotIdx >= 0 && slotIdx < len(a.ml.cells) {
			return !a.ml.cells[slotIdx].paused
		}
	}
	return false
}

func (a *app) trayIsMuted() bool {
	if a.mode == modeLive && a.livePlaying() && a.ml != nil {
		slotIdx := a.ml.focusedPlaySlot()
		if slotIdx >= 0 && slotIdx < len(a.ml.cells) {
			return a.liveEffectiveCellMuted(a.ml, slotIdx)
		}
	}
	return a.muted
}

type trayMenuState struct {
	english, canHide, muted bool
	canPlay, playing        bool
	xm, prev, next          bool
	title, subtitle         string
	unread                  int
}

func (a *app) trayState() trayMenuState {
	s := trayMenuState{unread: a.trayDMUnread(), english: uiEnglish.Load(), canHide: !a.inTray && !a.bossHidden, muted: a.trayIsMuted(), xm: a.xmPlaying()}
	if s.xm {
		pl := &a.xm.player
		s.title = xmFirstNonEmpty(pl.track.Title, pl.album.Title, tl("喜马拉雅"))
		if pl.track.Title != "" {
			s.subtitle = xmFirstNonEmpty(pl.album.Title, pl.track.Author)
		}
		s.prev, s.next = pl.canStep(-1), pl.canStep(1)
		s.canPlay, s.playing = true, a.xmActivelyPlaying()
	} else {
		_, s.playing, s.canPlay = a.trayPlayControl()
	}
	return s
}

// dmUnread is the new messages not read yet, 私信's badge.
func (a *app) dmUnread() int {
	if a.dmWatch == nil {
		return 0
	}
	return a.dmWatch.total
}

// trayDMUnread is the tray's mark of them, which only desktop notifications
// promise (their settings row).
func (a *app) trayDMUnread() int {
	if !a.dmPrefs.Enabled {
		return 0
	}
	return a.dmUnread()
}

func (a *app) refreshTrayMenu() {
	if a.tray == nil || a.quitting {
		return
	}
	n, english := a.trayDMUnread(), uiEnglish.Load()
	if n != a.trayDMCount || n > 0 && english != a.trayDMEnglish {
		if (n > 0) != (a.trayDMCount > 0) {
			icon := trayPNG
			if n > 0 {
				icon = unreadTrayPNG()
			}
			if err := a.tray.SetIcon(icon, false); err != nil {
				log.Printf("douyin: tray icon: %v", err)
			}
		}
		tip := "MyDouyin"
		if n > 0 {
			tip += " (" + fmt.Sprintf(tl("%d 条未读私信"), n) + ")"
		}
		a.tray.SetToolTip(tip)
		a.trayDMCount, a.trayDMEnglish = n, english
	}
	if tr, ok := a.tray.(*indicatorTray); ok && !tr.hidden {
		tr.refresh()
	}
}

func (a *app) trayMenuItems() []*mygo.MenuItem {
	return a.trayState().items(a)
}

func (s trayMenuState) items(a *app) []*mygo.MenuItem {
	var items []*mygo.MenuItem
	if s.unread > 0 {
		id := dmNoticePrefix + a.dmWatch.account + ":"
		items = append(items, &mygo.MenuItem{
			Label: rawStr(fmt.Sprintf(tl("%d 条未读私信"), s.unread)),
			Click: func(*mygo.MenuItem, *mygo.Window) { a.openDMNotice(id) },
		}, mygo.Separator())
	}
	if s.xm {
		items = append(items, &mygo.MenuItem{
			Label:    rawStr(s.title),
			Subtitle: rawStr(s.subtitle),
			Disabled: true,
		})
	}
	if s.canPlay {
		items = append(items, &mygo.MenuItem{
			Label: tl(onOff(s.playing, "暂停", "播放")),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				// The active player can change without changing the labels.
				if a.xmPlaying() {
					a.xmTogglePlay()
				} else if toggle, _, ok := a.trayPlayControl(); ok {
					toggle()
				}
				a.redraw()
			},
		})
	}
	if s.xm {
		if s.prev {
			items = append(items, &mygo.MenuItem{
				Label: tl("上一集"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					a.xmStepTrack(-1)
					a.redraw()
				},
			})
		}
		if s.next {
			items = append(items, &mygo.MenuItem{
				Label: tl("下一集"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					a.xmStepTrack(1)
					a.redraw()
				},
			})
		}
		items = append(items, &mygo.MenuItem{
			Label: tl("停止"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				a.xmStopAudio()
				a.redraw()
			},
		})
	}
	muteLabel := "静音"
	if s.muted {
		muteLabel = "取消静音"
	}
	items = append(items,
		&mygo.MenuItem{
			Label: tl(muteLabel),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				a.cliMute()
				a.redraw()
			},
		},
		mygo.Separator(),
		&mygo.MenuItem{Label: tl("打开 MyDouyin"), Click: func(*mygo.MenuItem, *mygo.Window) { a.showFromTray() }},
	)
	if s.canHide {
		items = append(items, &mygo.MenuItem{
			Label: tl("隐藏到托盘"),
			Click: func(*mygo.MenuItem, *mygo.Window) { a.hideWindowToTray() },
		})
	}
	items = append(items,
		mygo.Separator(),
		&mygo.MenuItem{Label: tl("退出"), Click: func(*mygo.MenuItem, *mygo.Window) {
			if a.quit != nil {
				a.quit()
			}
		}},
	)
	return items
}

// A Dock can restore or activate the window without a tray click.
// Never call Show or Focus from inside those notifications.
func (a *app) restoreExternalTray() {
	if !a.inTray || a.bossHidden || a.quitting || (a.win != nil && (!a.win.IsVisible() || a.win.IsMinimized())) {
		return
	}
	a.inTray = false
	if a.win != nil {
		mygo.App.Dock.Show()
	}
	a.syncTray()
	a.syncFollowAway()
}

// showFromTray brings the window back from the tray, restored if it went
// there minimized, and tears down the tray icon unless 托盘图标常驻 is on.
func (a *app) showFromTray() {
	a.bossHidden, a.bossResume, a.inTray = false, nil, false
	if a.win != nil {
		mygo.App.Dock.Show()
		a.win.Show()
		a.win.Restore()
		mygo.App.Focus()
		a.win.Focus()
	}
	a.awayMainOff = false
	a.awayMainMin = a.win != nil && a.win.IsMinimized()
	a.syncFollowAway()
	a.syncTray()
}
