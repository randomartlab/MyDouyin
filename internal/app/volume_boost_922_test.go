package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// 超 100% 音量增益 is off by default: the volume stops at 100%. Turned on it
// goes to the ceiling chosen, which settings.json keeps; a lower ceiling, or
// turning it off, brings the volume down to it (#922).
func TestVolumeBoostSetting(t *testing.T) {
	t.Parallel()
	a := settingsApp(t, `{"autoNext":true,"volume":0.6}`)
	if a.volumeBoost || a.maxVolume() != 1 || a.volume != 0.6 {
		t.Fatalf("defaults: boost %v max %v volume %v", a.volumeBoost, a.maxVolume(), a.volume)
	}
	a.setVolume(3, false)
	if a.volume != 1 {
		t.Fatalf("boost off: volume %v, want held at 1", a.volume)
	}

	a.setVolumeBoost(true, 500)
	a.setVolume(4.5, false)
	if a.volume != 4.5 {
		t.Fatalf("500%%: volume %v, want 4.5", a.volume)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if !next.volumeBoost || next.maxVolume() != 5 || next.volume != 4.5 {
		t.Fatalf("after restart: boost %v max %v volume %v", next.volumeBoost, next.maxVolume(), next.volume)
	}

	next.setVolumeBoost(true, 200)
	if next.volume != 2 {
		t.Fatalf("ceiling 200%%: volume %v, want 2", next.volume)
	}
	next.setVolumeBoost(false, 200)
	if next.volume != 1 || next.maxVolume() != 1 {
		t.Fatalf("boost off: volume %v max %v, want 1", next.volume, next.maxVolume())
	}

	odd := settingsApp(t, `{"volumeBoost":true,"volumeMax":999,"volume":9}`)
	if odd.maxVolume() != float64(defaultVolumeMax)/100 || odd.volume != odd.maxVolume() {
		t.Fatalf("volumeMax 999: max %v volume %v, want the default %d%%", odd.maxVolume(), odd.volume, defaultVolumeMax)
	}
}

// 设置 → 播放与弹幕 turns it on and offers the ceilings once on.
func TestVolumeBoostSettingsRow(t *testing.T) {
	t.Parallel()
	a := settingsApp(t, `{}`)
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	if !tt.HasText("超 100% 音量增益") || tt.HasText("音量上限选择") {
		t.Fatalf("off: %q", tt.Texts())
	}
	tvClickScrolled(t, a, tt, "超 100% 音量增益开关")
	tt.Frame()
	if !a.volumeBoost || a.maxVolume() != 3 || !tt.HasText("音量上限选择") {
		t.Fatalf("on: boost %v max %v; %q", a.volumeBoost, a.maxVolume(), tt.Texts())
	}
	tvClickScrolled(t, a, tt, "500%")
	tt.Frame()
	if a.maxVolume() != 5 {
		t.Fatalf("500%% picked: max %v", a.maxVolume())
	}
	flushTestSettings(t, a)
}

// In a player, the keys go past 100% to the ceiling and the player gets the
// gain; muting and unmuting comes back to it, and the volume menu's 100%
// button brings it back to 100%.
func TestVolumeBoostReachesThePlayer(t *testing.T) {
	t.Parallel()
	videos := makeBiliTestVideos("vol", 1)
	a, tt, _ := newBiliTestApp(t, newBiliPlaylistTestService(videos, nil, nil))
	a.setVolumeBoost(true, 300)
	a.switchMode(modeBili)
	a.biliOpenVideo(videos[0])
	waitUntil(t, a, tt, "playing", func() bool {
		bp := a.bili.player
		return bp != nil && bp.detailLoaded && bp.pl.vp != nil && bp.pl.vp.Playing()
	})
	vp := a.bili.player.pl.vp.(*fakeHGVideoPlayer)
	gain := func() float64 {
		vp.mu.Lock()
		defer vp.mu.Unlock()
		return onOff(vp.muted, 0, vp.volume)
	}
	for range 30 {
		tt.Key(ui.Shift, ui.KeyEqual)
		tt.Frame()
	}
	if a.volume != 3 || gain() != 3 {
		t.Fatalf("after 30 volume-ups: volume %v, the player's %v; want 3", a.volume, gain())
	}
	tt.Key(ui.Shift, ui.KeyM)
	tt.Frame()
	if gain() != 0 {
		t.Fatalf("muted: the player's %v", gain())
	}
	tt.Key(ui.Shift, ui.KeyM)
	tt.Frame()
	if a.volume != 3 || gain() != 3 {
		t.Fatalf("unmuted: volume %v, the player's %v; want 3 again", a.volume, gain())
	}

	click(t, tt, "音量")
	tt.Frame()
	if !tt.HasText("300") {
		t.Fatalf("volume menu: %q", tt.Texts())
	}
	click(t, tt, "重置为 100%")
	tt.Frame()
	if a.volume != 1 || a.muted || gain() != 1 || tt.HasText("重置为 100%") {
		t.Fatalf("after 100%%: volume %v muted %v, the player's %v; %q", a.volume, a.muted, gain(), tt.Texts())
	}
}
