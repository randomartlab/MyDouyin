package app

import "testing"

// fakeSizedWindow is a window that keeps what the layout asks of it.
type fakeSizedWindow struct {
	maximized, fullScreen, minimized bool
	sizes                            [][2]int
}

func (w *fakeSizedWindow) IsMaximized() bool       { return w.maximized }
func (w *fakeSizedWindow) IsFullScreen() bool      { return w.fullScreen }
func (w *fakeSizedWindow) IsMinimized() bool       { return w.minimized }
func (w *fakeSizedWindow) SetMinimumSize(int, int) {}
func (w *fakeSizedWindow) SetSize(width, height int) {
	w.sizes = append(w.sizes, [2]int{width, height})
}

// #1007: a window maximized while 推荐 plays, then restored too small for
// the regular layout (网页全屏 comes on by itself), goes back to the size
// the user gave the normal window once 网页全屏 is left by hand, not to the
// maximized frame: a normal window that large hangs past the screen, its
// edges out of reach of a drag until full screen and back healed it.
func TestWindowSize1007LeavingTheaterRestoresTheNormalWindowsSize(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	win := &fakeSizedWindow{}
	a.syncWindowSize(win, 1200, 800, 1) // the user's window
	win.maximized = true
	a.syncWindowSize(win, 1920, 1040, 1)
	win.maximized = false
	a.syncWindowSize(win, 900, 560, 1) // restored, smaller than the regular layout needs
	if !a.theater || !a.autoTheater {
		t.Fatalf("shrunk while playing: theater %v, auto %v, want 网页全屏 on its own", a.theater, a.autoTheater)
	}
	if len(win.sizes) != 0 {
		t.Fatalf("in 网页全屏 the window was sized %v", win.sizes)
	}

	a.escape() // out of 网页全屏, as Esc or a back press does
	a.syncWindowSize(win, 900, 560, 1)
	if want := [][2]int{{1200, 800}}; len(win.sizes) != 1 || win.sizes[0] != want[0] {
		t.Fatalf("out of 网页全屏 the window was sized %v, want %v", win.sizes, want)
	}
}

// #1007: a maximized window whose view is smaller than the regular layout
// (a small display, or 界面大小 zoomed) keeps its maximized state when
// 网页全屏 is left: sizing it would have left a maximized window of a
// normal window's size, which no drag on its edges resizes.
func TestWindowSize1007MaximizedWindowIsNeverSized(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	win := &fakeSizedWindow{}
	a.syncWindowSize(win, 1200, 800, 1)
	win.maximized = true
	a.syncWindowSize(win, 1024, 550, 1.25)
	if !a.theater {
		t.Fatal("a maximized window too small for the layout: no 网页全屏 while playing")
	}
	a.escape()
	for range 3 {
		a.syncWindowSize(win, 1024, 550, 1.25)
	}
	if len(win.sizes) != 0 {
		t.Fatalf("the maximized window was sized %v", win.sizes)
	}

	win.maximized = false // restored by the user: the layout sizes it again
	a.syncWindowSize(win, 1024, 550, 1.25)
	if want := [2]int{1500, 1000}; len(win.sizes) != 1 || win.sizes[0] != want {
		t.Fatalf("restored, the window was sized %v, want %v", win.sizes, want)
	}
}

// A full-screen window's frame is not the regular layout's size either.
func TestWindowSize1007FullScreenFrameIsNotTheRegularSize(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	win := &fakeSizedWindow{}
	a.syncWindowSize(win, 1200, 800, 1)
	win.fullScreen = true
	a.syncWindowSize(win, 1920, 1080, 1) // a frame before 网页全屏 follows full screen
	if a.regularSize != [2]int{1200, 800} {
		t.Fatalf("regular size = %v after full screen, want the normal window's 1200x800", a.regularSize)
	}
}
