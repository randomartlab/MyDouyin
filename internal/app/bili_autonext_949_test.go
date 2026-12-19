package app

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

// B 站 has its own 连播 (#949): a settings file from before it did takes
// 抖音's, and once set the two are kept and read back apart.
func TestBiliAutoNextSettingIsItsOwn(t *testing.T) {
	t.Parallel()
	for _, auto := range []bool{false, true} {
		legacy := settingsApp(t, onOff(auto, `{"autoNext":true}`, `{"autoNext":false}`))
		if legacy.autoNext != auto || legacy.biliAutoNext != auto {
			t.Fatalf("legacy autoNext=%v: 抖音 %v B 站 %v, want both %v", auto, legacy.autoNext, legacy.biliAutoNext, auto)
		}
	}
	for _, dy := range []bool{false, true} {
		a := settingsApp(t, `{"autoNext":true}`)
		a.autoNext, a.biliAutoNext = dy, !dy
		flushTestSettings(t, a)
		next := &app{}
		next.loadSettings(a.settingsFile)
		if next.autoNext != dy || next.biliAutoNext != !dy {
			t.Fatalf("after restart: 抖音 %v B 站 %v, want %v / %v", next.autoNext, next.biliAutoNext, dy, !dy)
		}
	}
}

// The settings page has a switch for each, and turning one leaves the other.
func TestBiliAutoNextSettingsSwitch(t *testing.T) {
	t.Parallel()
	a := settingsApp(t, `{"autoNext":true}`)
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	if !tt.HasText("播完自动连播") || !tt.HasText("B 站连播开关") {
		t.Fatalf("播放与弹幕 page: %q", tt.Texts())
	}
	click(t, tt, "B 站连播开关")
	tt.Frame()
	if !a.autoNext || a.biliAutoNext {
		t.Fatalf("after the B 站 switch: 抖音 %v B 站 %v, want on / off", a.autoNext, a.biliAutoNext)
	}
	click(t, tt, "连播开关")
	tt.Frame()
	if a.autoNext || a.biliAutoNext {
		t.Fatalf("after the 抖音 switch: 抖音 %v B 站 %v, want off / off", a.autoNext, a.biliAutoNext)
	}
	flushTestSettings(t, a)
}

// A two-part video goes on to P2 by B 站's 连播 alone, whatever 抖音's is;
// the bar's 连播 and Shift+K turn B 站's, not 抖音's.
func TestBiliAutoNextIndependentOfDouyin(t *testing.T) {
	t.Parallel()
	videos := makeBiliTestVideos("sep", 2)
	first := videos[0]
	for _, biliOn := range []bool{false, true} {
		t.Run(onOff(biliOn, "bili-on", "bili-off"), func(t *testing.T) {
			svc := newBiliPlaylistTestService(videos, nil, nil)
			svc.detailFn = func(context.Context, string) (bili.VideoDetail, error) {
				return bili.VideoDetail{Video: first, Pages: []bili.Page{{Index: 1, CID: 1}, {Index: 2, CID: 2}}}, nil
			}
			a, tt, _ := newBiliTestApp(t, svc)
			a.switchMode(modeBili)
			a.autoNext, a.biliAutoNext = !biliOn, biliOn
			a.biliOpenVideo(first)
			waitUntil(t, a, tt, "P1 playing", func() bool {
				bp := a.bili.player
				return bp != nil && bp.detailLoaded && bp.currentCID() == 1 && bp.pl.vp != nil && bp.pl.vp.Playing()
			})
			bp := a.bili.player
			vp := bp.pl.vp.(*fakeHGVideoPlayer)
			vp.setPos(vp.Duration())
			tt.Frame()
			for len(a.posted) > 0 {
				(<-a.posted)()
			}
			tt.Frame()
			if biliOn {
				waitUntil(t, a, tt, "P2 playing", func() bool { return a.bili.player.currentCID() == 2 })
			} else if bp.currentCID() != 1 || !bp.paused {
				t.Fatalf("B 站 连播 off, 抖音 on: CID %d paused %v, want a pause on P1", bp.currentCID(), bp.paused)
			}

			tt.Key(ui.Shift, ui.KeyK)
			tt.Frame()
			if a.biliAutoNext == biliOn || a.autoNext != !biliOn || !tt.HasText(onOff(biliOn, "已关闭 B 站连播", "已开启 B 站连播")) {
				t.Fatalf("Shift+K: B 站 %v 抖音 %v; %q", a.biliAutoNext, a.autoNext, tt.Texts())
			}
			click(t, tt, "连播")
			tt.Frame()
			if a.biliAutoNext != biliOn || a.autoNext != !biliOn {
				t.Fatalf("bar 连播: B 站 %v 抖音 %v, want %v / %v", a.biliAutoNext, a.autoNext, biliOn, !biliOn)
			}
		})
	}
}
