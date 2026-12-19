package app

import (
	"log"
	"runtime"
	"time"

	"github.com/egoist/mygo"
)

// stealth is 隐身模式 (#370): while on, the window the video plays in, the
// main one or 小窗, turns invisible and lets the mouse through to what is
// under it as the pointer leaves it, and shows again as the pointer comes
// back over its screen bounds. On for this run alone, so that no launch
// starts with a window that vanishes.
type stealth struct {
	on         bool
	hid        stealthWindow // the window made invisible, nil while it shows
	shadow     bool          // its shadow before, to give back
	hidMain    bool          // Windows task switcher entry hidden by stealth
	raised     stealthMain   // temporarily topmost while hovering the revealed main window
	outAt      time.Time     // when the pointer was first seen out of it, zero while in
	stop       chan struct{} // ends the look at the pointer every stealthTick
	resume     func()        // resumes main playback paused by stealth hide
	sideResume func()        // resumes in-window split playback paused by stealth hide

	acc, keyErr string // its key taken system wide, and why one was not
}

// stealthWindow is what stealth does with a window: *mygo.Window.
type stealthWindow interface {
	Bounds() mygo.Rectangle
	IsMinimized() bool
	HasShadow() bool
	SetOpacity(float64)
	SetIgnoreMouseEvents(bool)
	SetHasShadow(bool)
}

// Windows also hides the main window's entry in the task switcher.
type stealthMain interface {
	stealthWindow
	IsVisible() bool
	Hide()
	ShowInactive()
	Minimize()
	SetAlwaysOnTop(bool)
}

const (
	stealthTick = 100 * time.Millisecond
	// stealthDelay is how long the pointer stays out before the window goes:
	// one brushing its edge, or going over the edge as it resizes, keeps it.
	stealthDelay = 150 * time.Millisecond
	// stealthMargin is the DIPs round the window still over it: the resize
	// border, which Windows leaves outside the frame it gives.
	stealthMargin = 6
)

// step is a look at the pointer at p: w, the window the video plays in now
// (nil for none), goes once p has been out of it stealthDelay, and comes
// back, at opacity(w), as p is over it, as stealth goes off or holds (老板键,
// the tray, a dialog of the app's, the window minimized), or for another
// window, 小窗 opening or closing.
func (st *stealth) step(w stealthWindow, p mygo.Point, hold bool, now time.Time, opacity func(stealthWindow) float64) {
	idle := !st.on || hold || w == nil || w.IsMinimized()
	over := w != nil && overWindow(w.Bounds(), p)
	if st.hid != nil && (idle || st.hid != w || over) {
		st.hid.SetIgnoreMouseEvents(false)
		st.hid.SetHasShadow(st.shadow)
		st.hid.SetOpacity(opacity(st.hid))
		st.hid = nil
	}
	if idle || over {
		st.outAt = time.Time{}
		return
	}
	if st.hid != nil {
		return
	}
	if st.outAt.IsZero() {
		st.outAt = now
	}
	if now.Sub(st.outAt) < stealthDelay {
		return
	}
	st.hid, st.shadow, st.outAt = w, w.HasShadow(), time.Time{}
	w.SetOpacity(0)
	w.SetIgnoreMouseEvents(true)
	w.SetHasShadow(false)
}

// hides reports whether w is the window stealth made invisible, whose
// opacity it gives back itself.
func (st *stealth) hides(w *mygo.Window) bool {
	return w != nil && st.hid == stealthWindow(w)
}

func overWindow(b mygo.Rectangle, p mygo.Point) bool {
	return p.X >= b.X-stealthMargin && p.X < b.X+b.Width+stealthMargin &&
		p.Y >= b.Y-stealthMargin && p.Y < b.Y+b.Height+stealthMargin
}

// stealthTarget is the window the video plays in: 小窗 while open.
func (a *app) stealthTarget() stealthWindow {
	switch {
	case a.pip != nil:
		return a.pip
	case a.win != nil:
		return a.win
	}
	return nil
}

// shownOpacity is w's opacity while it shows: 小窗's and a pinned window's
// 透明度, as syncAlwaysOnTop gives them.
func (a *app) shownOpacity(w stealthWindow) float64 {
	if a.pip != nil && w == stealthWindow(a.pip) {
		return 1 - a.seeThrough
	}
	return 1 - onOff(a.alwaysOnTop, a.seeThrough, 0)
}

// stealthStep looks at the pointer, on the main thread.
func (a *app) stealthStep() {
	hold := a.bossHidden || a.inTray || a.quitting || a.dl.pickingDir || a.ext.picking || a.dragging || a.pipPress.down
	var p mygo.Point
	if a.stealth.on && !hold {
		p = mygo.Screen.CursorScreenPoint()
	}
	var main stealthMain
	if runtime.GOOS == "windows" && a.win != nil {
		main = a.win
	}
	a.stealthApply(a.stealthTarget(), main, p, hold, time.Now())
}

// stealthApply runs one stealth state step and syncs playback pause/resume on
// hide and reveal transitions (#370).
func (a *app) stealthApply(w stealthWindow, main stealthMain, p mygo.Point, hold bool, now time.Time) {
	wasHid := a.stealth.hid
	a.stealth.step(w, p, hold, now, a.shownOpacity)
	nowHid := a.stealth.hid
	if raised := a.stealth.raised; raised != nil && (!a.stealth.on || hold || w != raised || nowHid != nil || raised.IsMinimized()) {
		a.stealth.raised = nil
		raised.SetAlwaysOnTop(a.alwaysOnTop)
	}
	if wasHid == nowHid {
		return
	}
	switch {
	case wasHid == nil && nowHid != nil:
		a.stealthPausePlayback(nowHid)
		// The Windows switcher can show even a transparent window's last
		// thumbnail. The main window owns our entry, including during PiP.
		if main != nil && main.IsVisible() {
			a.stealth.hidMain = true
			main.Hide()
		}
	case wasHid != nil && nowHid == nil:
		if a.stealth.hidMain && main != nil && !a.inTray && !a.bossHidden && !a.quitting && !main.IsVisible() {
			if main.IsMinimized() {
				main.Minimize()
			} else {
				main.ShowInactive()
				// Showing without activation can leave us below a fullscreen app.
				// Raise only on pointer return, never when restoring PiP's owner.
				if wasHid == main && w == main && a.stealth.on && !hold {
					main.SetAlwaysOnTop(true)
					a.stealth.raised = main
				}
			}
		}
		a.stealth.hidMain = false
		keepPaused := a.bossHidden || a.inTray || a.quitting || (w != nil && w.IsMinimized())
		a.stealthRestorePlayback(keepPaused)
	}
	a.syncFollowAway()
	a.redraw()
}

func (a *app) stealthPausePlayback(hiddenWin stealthWindow) {
	if a.stealth.resume == nil && (!a.isShortVideo() || (len(a.pages) > 0 && a.cur().plays())) {
		a.stealth.resume = a.pausePlayback()
	}
	if a.stealth.sideResume == nil && a.win != nil && hiddenWin == stealthWindow(a.win) && a.splitWin == nil {
		if sp, ok := a.sidePlayback(); ok && !sp.paused && sp.vp != nil && sp.vp.Playing() {
			sp.toggle()
			a.stealth.sideResume = sp.toggle
		}
	}
}

func (a *app) stealthRestorePlayback(keepPaused bool) {
	resume, sideResume := a.stealth.resume, a.stealth.sideResume
	a.stealth.resume, a.stealth.sideResume = nil, nil
	if keepPaused {
		if a.bossHidden && a.bossResume == nil && resume != nil {
			a.bossResume = resume
		}
		return
	}
	if resume != nil && a.playToggle() == nil {
		resume()
	}
	if sideResume != nil {
		if sp, ok := a.sidePlayback(); ok && sp.paused {
			sideResume()
		}
	}
}

// toggleStealth is the player's 隐身 button and its key: on, the pointer
// is looked at every stealthTick; off, the window shows as it was.
func (a *app) toggleStealth() {
	st := &a.stealth
	st.on = !st.on
	if !st.on {
		if st.stop != nil {
			close(st.stop)
			st.stop = nil
		}
		a.stealthStep()
		a.toast = "隐身模式已关闭"
		return
	}
	a.toast = "隐身模式已开启：鼠标移出窗口就隐藏并暂停，移回来就恢复"
	if a.win == nil { // a test's view
		return
	}
	stop := make(chan struct{})
	st.stop = stop
	go func() {
		t := time.NewTicker(stealthTick)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				mygo.RunOnMain(func() {
					if a.stealth.stop == stop { // not one stopped meanwhile
						a.stealthStep()
					}
				})
			}
		}
	}()
}

// stealthKeyNote is what 快捷键 says of 隐身模式's key.
const stealthKeyNote = "开关隐身模式，在别的程序里也能按；隐身时鼠标移回窗口原来的位置也会出现"

// applyStealthKey takes 隐身模式's key system wide, as bound, as
// applyBossKey does 老板键's: a window that lets the mouse through has
// mostly lost the keyboard too.
func (a *app) applyStealthKey() {
	if a.win == nil {
		return
	}
	st := &a.stealth
	want := ""
	if ks := a.bound(actStealth).combos; len(ks) > 0 {
		want = ks[0].accelerator()
	}
	if want == st.acc && st.keyErr == "" {
		return
	}
	if st.acc != "" {
		mygo.GlobalShortcut.Unregister(st.acc)
	}
	st.acc, st.keyErr = "", ""
	if want == "" {
		return
	}
	if err := mygo.GlobalShortcut.Register(want, func() { a.toggleStealth(); a.redraw() }); err != nil {
		log.Printf("douyin: 隐身模式 %s: %v", want, err)
		st.keyErr = "这个键被别的程序占用了，换一个"
		return
	}
	st.acc = want
}
