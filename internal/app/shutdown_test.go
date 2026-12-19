package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
)

func TestShutdownBeforeDestroy(t *testing.T) {
	for _, first := range []string{"close", "quit", "destroy"} {
		t.Run(first, func(t *testing.T) {
			factory, _ := fakeTrayFactory()
			a := withRoots(&app{pages: []*page{stub("推荐", 1)}, newTray: factory})
			a.loadSettings(filepath.Join(t.TempDir(), "settings.json"))
			a.closeToTray, a.trayKeepsPlaying = true, true
			music := &fakeMusic{playing: true}
			s := a.cur().list[0]
			s.music = music
			var hide mygo.CloseEvent
			a.onMainClose(&hide)
			if !hide.DefaultPrevented() || !a.inTray || !music.Playing() || a.web.closed {
				t.Fatal("hiding to tray tore down playback or the signing page")
			}
			stops := 0
			a.stopReleases = func() {
				stops++
				if _, err := os.Stat(a.settingsFile); err != nil {
					t.Errorf("settings not saved before teardown: %v", err)
				}
				if !a.web.closed || !a.ttWeb.closed || !a.ytWeb.closed || !a.guestSigner.closed {
					t.Error("a web view can still open during shutdown")
				}
				var nested mygo.CloseEvent
				a.onMainClose(&nested)
				if !nested.DefaultPrevented() {
					t.Error("reentrant close can destroy the window during teardown")
				}
			}
			a.alwaysShowTray = true
			if err := os.Remove(a.settingsFile); err != nil {
				t.Fatal(err)
			}
			a.followAway(true)
			var closeEvent mygo.CloseEvent
			switch first {
			case "close":
				a.closeToTray = false
				a.onMainClose(&closeEvent)
			case "quit":
				a.beforeQuit(&mygo.QuitEvent{})
			case "destroy":
				a.shutdownBeforeDestroy()
			}
			if closeEvent.DefaultPrevented() || !music.shut || a.tray != nil || a.awayStop != nil {
				t.Fatal("exit returned before playback, tray and background ticks stopped")
			}
			a.beforeQuit(&mygo.QuitEvent{})
			a.onMainClose(&closeEvent)
			a.shutdownBeforeDestroy()
			if closeEvent.DefaultPrevented() || stops != 1 {
				t.Fatalf("quit was blocked or repeated teardown, stops = %d", stops)
			}
		})
	}
}
