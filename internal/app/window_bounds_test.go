package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
)

// #925's display: 2560×1600 px at 150%, a 48 DIP taskbar below.
var (
	issue925Monitor = mygo.Rectangle{Width: 1707, Height: 1067}
	issue925Work    = mygo.Rectangle{Width: 1707, Height: 1019}
)

func TestOversizedWindowTellsCapturedFramesFromSnappedWindows(t *testing.T) {
	for _, tc := range []struct {
		name string
		b    mygo.Rectangle
		work mygo.Rectangle
		want bool
	}{
		{"#925's window-state.json", mygo.Rectangle{X: -116, Y: 59, Width: 1721, Height: 1081}, issue925Work, true},
		{"#925's, the taskbar hiding", mygo.Rectangle{X: -116, Y: 59, Width: 1721, Height: 1081}, issue925Monitor, true},
		{"full screen kept maximized (#757)", mygo.Rectangle{X: -7, Y: -7, Width: 1721, Height: 1081}, issue925Work, true},
		{"wider than the work area by more than its borders", mygo.Rectangle{Width: 1760, Height: 900}, issue925Work, true},
		{"the launch size", mygo.Rectangle{X: 213, Y: 99, Width: 1280, Height: 820}, issue925Work, false},
		{"snapped to the left half", mygo.Rectangle{X: -7, Width: 868, Height: 1026}, issue925Work, false},
		{"stretched to the work area's height", mygo.Rectangle{X: 300, Width: 1200, Height: 1026}, issue925Work, false},
		{"snapped, the taskbar hiding", mygo.Rectangle{X: -7, Width: 868, Height: 1074}, issue925Monitor, false},
		{"as wide as the work area with its borders", mygo.Rectangle{X: -7, Width: 1721, Height: 900}, issue925Work, false},
		{"no display", mygo.Rectangle{Width: 4000, Height: 3000}, mygo.Rectangle{}, false},
	} {
		if got := oversizedWindow(tc.b, tc.work); got != tc.want {
			t.Errorf("%s: oversizedWindow(%+v, %+v) = %v, want %v", tc.name, tc.b, tc.work, got, tc.want)
		}
	}
}

func TestHealedWindowBoundsFitTheirDisplay(t *testing.T) {
	for _, tc := range []struct {
		name string
		work mygo.Rectangle
		want mygo.Rectangle
	}{
		{"#925's display", issue925Work, mygo.Rectangle{X: 213, Y: 99, Width: 1280, Height: 820}},
		{"a secondary display to the right", mygo.Rectangle{X: 1707, Y: 0, Width: 1920, Height: 1040}, mygo.Rectangle{X: 1707 + 320, Y: 110, Width: 1280, Height: 820}},
		{"a display above the primary", mygo.Rectangle{X: 0, Y: -1080, Width: 1920, Height: 1040}, mygo.Rectangle{X: 320, Y: -1080 + 110, Width: 1280, Height: 820}},
		{"a small display", mygo.Rectangle{Width: 1280, Height: 680}, mygo.Rectangle{X: 64, Y: 30, Width: 1152, Height: 620}},
		{"smaller than the least window", mygo.Rectangle{Width: 800, Height: 560}, mygo.Rectangle{Width: 800, Height: 560}},
	} {
		got := healedWindowBounds(tc.work)
		if got != tc.want {
			t.Errorf("%s: healedWindowBounds(%+v) = %+v, want %+v", tc.name, tc.work, got, tc.want)
		}
		if got.X < tc.work.X || got.Y < tc.work.Y || got.X+got.Width > tc.work.X+tc.work.Width || got.Y+got.Height > tc.work.Y+tc.work.Height {
			t.Errorf("%s: %+v is outside the work area %+v", tc.name, got, tc.work)
		}
		if oversizedWindow(got, tc.work) {
			t.Errorf("%s: healed bounds %+v still count as oversized", tc.name, got)
		}
	}
}

func TestFitWindowBoundsHealsOnlyWindowsOversizedWindows(t *testing.T) {
	corrupt := mygo.Rectangle{X: -116, Y: 59, Width: 1721, Height: 1081}
	if r, ok := fitWindowBounds("windows", corrupt, issue925Work); !ok || r != healedWindowBounds(issue925Work) {
		t.Fatalf("Windows kept #925's oversized bounds: %+v, %v", r, ok)
	}
	sane := mygo.Rectangle{X: 40, Y: 30, Width: 1400, Height: 900}
	if r, ok := fitWindowBounds("windows", sane, issue925Work); ok || r != sane {
		t.Fatalf("Windows moved a window that fits: %+v, %v", r, ok)
	}
	for _, goos := range []string{"darwin", "linux"} {
		if r, ok := fitWindowBounds(goos, corrupt, issue925Work); ok || r != corrupt {
			t.Fatalf("%s moved a window the system places itself: %+v, %v", goos, r, ok)
		}
	}
}

// #968: quit maximized, window-state.json keeps a maximized frame as the
// main window's normal bounds (#925's file, maximized or not), and the next
// launch must open a real maximized window over sane normal bounds.
func TestHealWindowStateFileReopensAMaximizedFrameMaximized(t *testing.T) {
	const pip = `"pip": {"x": 1300, "y": 700, "width": 360, "height": 203, "pixelX": 1950, "pixelY": 1050, "pixelWidth": 540, "pixelHeight": 305}`
	for _, tc := range []struct {
		name, main string
		work       mygo.Rectangle
	}{
		{"quit maximized (#968)", `{"x": -116, "y": 59, "width": 1721, "height": 1081, "maximized": true, "pixelX": -174, "pixelY": 88, "pixelWidth": 2582, "pixelHeight": 1622}`, issue925Work},
		{"#925's file, without maximized", `{"x": -116, "y": 59, "width": 1721, "height": 1081, "pixelX": -174, "pixelY": 88, "pixelWidth": 2582, "pixelHeight": 1622}`, issue925Work},
		{"the zoomed frame kept as normal, the taskbar hiding", `{"x": -7, "y": -7, "width": 1721, "height": 1081, "pixelX": -11, "pixelY": -11, "pixelWidth": 2582, "pixelHeight": 1622}`, issue925Monitor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "window-state.json")
			writeTestFile(t, path, `{"main": `+tc.main+`, `+pip+`}`)
			if err := healWindowStateFile("windows", path, func(mygo.Rectangle) mygo.Rectangle { return tc.work }); err != nil {
				t.Fatal(err)
			}
			states := readWindowStates(t, path)
			want := healedWindowBounds(tc.work)
			if got := states["main"]; got != (mygo.WindowState{X: want.X, Y: want.Y, Width: want.Width, Height: want.Height, Maximized: true}) {
				t.Fatalf("main = %+v, want maximized over normal bounds %+v and no oversized pixels", got, want)
			}
			if got := states["pip"]; got != (mygo.WindowState{X: 1300, Y: 700, Width: 360, Height: 203, PixelX: 1950, PixelY: 1050, PixelWidth: 540, PixelHeight: 305}) {
				t.Fatalf("pip changed: %+v", got)
			}
		})
	}
}

func TestHealWindowStateFileLeavesSaneStatesAlone(t *testing.T) {
	work := func(mygo.Rectangle) mygo.Rectangle { return issue925Work }
	for _, tc := range []struct{ name, goos, file string }{
		{"maximized over the launch size", "windows", `{"main": {"x": 213, "y": 99, "width": 1280, "height": 820, "maximized": true, "pixelX": 320, "pixelY": 149, "pixelWidth": 1920, "pixelHeight": 1230}}`},
		{"snapped to the left half", "windows", `{"main": {"x": -7, "y": 0, "width": 868, "height": 1026}}`},
		{"macOS keeps its own", "darwin", `{"main": {"x": -116, "y": 59, "width": 1721, "height": 1081, "maximized": true}}`},
		{"no main window", "windows", `{"pip": {"x": -116, "y": 59, "width": 1721, "height": 1081}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "window-state.json")
			writeTestFile(t, path, tc.file)
			if err := healWindowStateFile(tc.goos, path, work); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != tc.file {
				t.Fatalf("file rewritten: %q, %v", got, err)
			}
		})
	}
	missing := filepath.Join(t.TempDir(), "window-state.json")
	if err := healWindowStateFile("windows", missing, work); err != nil {
		t.Fatalf("a first launch, without window-state.json: %v", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("a first launch got a window-state.json: %v", err)
	}
}

func readWindowStates(t *testing.T, path string) map[string]mygo.WindowState {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var states map[string]mygo.WindowState
	if err := json.Unmarshal(data, &states); err != nil {
		t.Fatal(err)
	}
	return states
}
