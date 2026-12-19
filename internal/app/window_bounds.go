package app

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
)

// mainStateKey is the main window's key in mygo's window-state.json.
const mainStateKey = "main"

// windowOverhang is, in DIPs, how far past its display's work area a sane
// normal window on Windows may reach (#925). Its bounds take in the
// invisible resize borders, about 8 DIPs a side: snapped to an edge or
// stretched to the work area's height, a window overhangs the work area by
// one border below and one each side. A maximized or full-screen frame
// kept as the normal bounds overhangs the monitor itself by a border above
// and below, as window-state.json's 2582×1622 px did on a 2560×1600 one.
const windowOverhang = 12

// oversizedWindow reports whether normal bounds b are larger than a
// window on work can be, short of maximizing.
func oversizedWindow(b, work mygo.Rectangle) bool {
	if work.Width <= 0 || work.Height <= 0 {
		return false
	}
	return b.Height > work.Height+windowOverhang || b.Width > work.Width+2*windowOverhang
}

// healedWindowBounds is a normal window for work: the launch size, smaller
// on a small display, centered in it.
func healedWindowBounds(work mygo.Rectangle) mygo.Rectangle {
	w := min(launchWinW, max(minWinW, work.Width*9/10), work.Width)
	h := min(launchWinH, max(minWinH, work.Height*9/10), work.Height)
	return mygo.Rectangle{X: work.X + (work.Width-w)/2, Y: work.Y + (work.Height-h)/2, Width: w, Height: h}
}

// fitWindowBounds is where a normal window with bounds b on work goes,
// and whether it has to move: an oversized one comes back at the launch
// size. Only Windows restores and keeps such bounds.
func fitWindowBounds(goos string, b, work mygo.Rectangle) (mygo.Rectangle, bool) {
	if goos != "windows" || !oversizedWindow(b, work) {
		return b, false
	}
	return healedWindowBounds(work), true
}

// healWindowBounds gives the main window normal bounds that fit its
// display, if Windows left it larger (#925): window-state.json kept a
// maximized or full-screen frame as its normal bounds, which it restores
// at launch and which Restore and leaving full screen go back to. The
// fitted bounds are what window-state.json keeps from then on.
func (a *app) healWindowBounds(goos string) {
	w := a.win
	if w == nil || w.IsMaximized() || w.IsFullScreen() || w.IsMinimized() || !w.IsVisible() {
		return
	}
	b := w.Bounds()
	if r, ok := fitWindowBounds(goos, b, mygo.Screen.DisplayMatching(b).WorkArea); ok {
		w.SetBounds(r)
	}
}

// healMainWindowState heals the main window's saved state before the
// window opens with it (#968). Normal bounds larger than their display are
// a maximized or full-screen frame kept as the normal bounds (#925), which
// healWindowBounds cannot reach while the window opens maximized: mygo
// maximizes it from those bounds, and they stay saved as long as the user
// quits maximized. Such a window was filling the screen when it was last
// seen, so it opens maximized again, its normal bounds the launch size
// centered on its display, which Restore then goes back to. workOf gives
// the work area of the display with the most of a rectangle. It reports
// whether it changed states.
func healMainWindowState(goos string, states map[string]mygo.WindowState, workOf func(mygo.Rectangle) mygo.Rectangle) bool {
	st, ok := states[mainStateKey]
	if !ok {
		return false
	}
	normal := mygo.Rectangle{X: st.X, Y: st.Y, Width: st.Width, Height: st.Height}
	r, heal := fitWindowBounds(goos, normal, workOf(normal))
	if !heal {
		return false
	}
	// The pixels were the oversized frame's: without them mygo places the
	// window by its DIPs.
	states[mainStateKey] = mygo.WindowState{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height, Maximized: true, FullScreen: st.FullScreen}
	return true
}

// healWindowStateFile applies healMainWindowState to the window-state.json
// at path, rewriting it only when the main window's state changed.
func healWindowStateFile(goos, path string, workOf func(mygo.Rectangle) mygo.Rectangle) error {
	data, err := readFileWithRetry(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var states map[string]mygo.WindowState
	if err := json.Unmarshal(data, &states); err != nil {
		return nil // mygo ignores a damaged file too, and replaces it
	}
	if !healMainWindowState(goos, states, workOf) {
		return nil
	}
	if data, err = json.MarshalIndent(states, "", "  "); err != nil {
		return err
	}
	return writeFileAtomicSynced(path, data, 0o644)
}

// healLaunchWindowState runs healWindowStateFile on mygo's window-state.json
// before the main window is created from it.
func healLaunchWindowState(goos string) {
	if goos != "windows" {
		return
	}
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return
	}
	err = healWindowStateFile(goos, filepath.Join(dir, "window-state.json"), func(r mygo.Rectangle) mygo.Rectangle {
		return mygo.Screen.DisplayMatching(r).WorkArea
	})
	if err != nil {
		log.Printf("window state: %v", err)
	}
}

// healWindowBoundsLater is healWindowBounds once the window settled, for
// Restore and leaving full screen, whose events come as Windows still
// resizes the window.
func (a *app) healWindowBoundsLater() {
	go mygo.RunOnMain(func() { a.healWindowBounds(runtime.GOOS) })
}
