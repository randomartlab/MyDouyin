package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func TestDouyinQualitySettingsAndBar(t *testing.T) {
	a := settingsApp(t, `{}`)
	s := a.cur().list[0]
	s.v.Qualities = []dy.Quality{{Name: "1080P"}, {Name: "720P"}}
	ready(t, s)
	tt := newTesterSized(a, 1280, 920)
	a.openModeSettings(modeDouyin)
	tt.Frame()
	clickScrolled(t, tt, "视频清晰度选择")
	tt.Frame()
	clickScrolled(t, tt, "8K")
	if s.vp != nil {
		t.Fatal("video still playing the old stream")
	}
	ready(t, s)
	clickScrolled(t, tt, "直播清晰度选择")
	tt.Frame()
	clickScrolled(t, tt, "原画")
	if s.vp == nil {
		t.Fatal("live preference interrupted the video")
	}
	flushTestSettings(t, a)
	b := &app{}
	b.loadSettings(a.settingsFile)
	if b.quality != "8K" || b.liveQuality != "原画" {
		t.Fatalf("after restart: video %q live %q", b.quality, b.liveQuality)
	}
	a.settingsOpen = false
	tt.Frame()
	pick := func(shown, label string) {
		t.Helper()
		if err := tt.Click("清晰度：" + shown); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		item, ok := tt.AccessByRole(ui.RoleMenuItemRadio, label)
		if !ok {
			t.Fatalf("missing quality %s", label)
		}
		r := item.Bounds
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	pick("1080P", "1080P")
	s.v.Live = &dy.Live{Streams: []dy.LiveStream{{Name: "超清"}, {Name: "高清"}}}
	s.v.Qualities = []dy.Quality{{Name: "超清"}, {Name: "高清"}}
	ready(t, s)
	tt.Frame()
	pick("超清", "高清")
	a.openModeSettings(modeDouyin)
	tt.Frame()
	if !tt.HasText("1080P") || !tt.HasText("高清") || tt.HasText("8K") || tt.HasText("原画") {
		t.Fatalf("settings after bar picks: video %q live %q", a.quality, a.liveQuality)
	}
	ready(t, s)
	clickScrolled(t, tt, "直播清晰度选择")
	tt.Frame()
	clickScrolled(t, tt, "最高画质")
	if s.vp != nil || a.liveQuality != "最高画质" {
		t.Fatal("live player did not switch to highest quality")
	}
}

func TestDouyinQualityPreferences(t *testing.T) {
	v := dy.Video{PlayURL: "auto", Qualities: []dy.Quality{{Name: "4K", URL: "high"}, {Name: "720P", URL: "low"}}}
	for pref, want := range map[string]string{"最高画质": "high", "8K": "high", "1080P": "low", "智能": "auto"} {
		if got := videoQuality(v, pref).URL; got != want {
			t.Errorf("video %s: %q, want %q", pref, got, want)
		}
	}
	v = dy.Video{Live: &dy.Live{DefaultQuality: "标清", Streams: []dy.LiveStream{
		{Name: "蓝光", URL: "high", H264: true}, {Name: "高清", URL: "mid", H264: true}, {Name: "标清", URL: "low", H264: true},
	}}}
	for pref, want := range map[string]string{"最高画质": "high", "原画": "high", "超清": "mid", "智能": "low"} {
		if got := liveCandidates(v, pref, true); len(got) == 0 || got[0] != want {
			t.Errorf("live %s: %v, want %q first", pref, got, want)
		}
	}
}
