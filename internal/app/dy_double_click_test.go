package app

import (
	"testing"
	"time"
)

func TestDouyinDoubleClickSettings(t *testing.T) {
	a := settingsApp(t, `{}`)
	if a.douyinDoubleClick != doubleLike {
		t.Fatal("missing preference should keep double-click to like")
	}
	a.cur().grid = true
	tt := newTesterSized(a, 1280, 920)
	a.openModeSettings(modeDouyin)
	tt.Frame()
	clickScrolled(t, tt, "全屏")
	flushTestSettings(t, a)
	b := &app{}
	b.loadSettings(a.settingsFile)
	if b.douyinDoubleClick != doubleFullscreen {
		t.Fatal("fullscreen preference lost on restart")
	}
	data, err := a.settingsBackupJSON(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	to := settingsApp(t, `{}`)
	if _, err := to.restoreSettings(data); err != nil || to.douyinDoubleClick != doubleFullscreen {
		t.Fatalf("restore double-click preference: %v, %v", to.douyinDoubleClick, err)
	}
}

func TestDouyinDoubleClickActions(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		action                             dyDoubleClick
		paused, late, wantPaused, wantFull bool
	}{
		{"fullscreen", doubleFullscreen, false, false, false, true},
		{"fullscreen paused", doubleFullscreen, true, false, true, true},
		{"late fullscreen", doubleFullscreen, false, true, false, true},
		{"pause once", doublePlayPause, false, false, true, false},
		{"late resume", doublePlayPause, true, true, false, false},
		{"none", doubleNone, false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := stub("推荐", 1)
			s := p.list[0]
			s.v.ID = "42"
			ready(t, s)
			defer s.vp.Close()
			a := withRoots(&app{pages: []*page{p}, paused: tc.paused, douyinDoubleClick: tc.action})
			tt := newTester(a)
			tt.Frame()
			tt.ClickAt(600, 400)
			if tc.action == doubleNone && !a.paused {
				t.Fatal("single click should pause immediately")
			}
			if tc.late {
				tt.Advance(300 * time.Millisecond)
			}
			tt.ClickAt(600, 400)
			tt.Advance(time.Second)
			if a.paused != tc.wantPaused || a.theater != tc.wantFull || s.v.Liked || a.likeHeartSeq != 0 {
				t.Fatalf("paused=%v theater=%v liked=%v hearts=%d", a.paused, a.theater, s.v.Liked, a.likeHeartSeq)
			}
		})
	}
}
