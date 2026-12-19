package app

import (
	"fmt"
	"testing"

	"douyin/internal/tvbox"
)

// #826: in a short window a long 片源 list must not squeeze 线路 and 选集
// out of the drawer; one wheel over the 片源 pills scrolls the whole column
// until the last route and the last episode show and play when clicked.
func TestTVDrawerScrollsSourcesRoutesAndEpisodesTogether(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	var eps []tvbox.Episode
	for i := range 12 {
		eps = append(eps, tvbox.Episode{Name: fmt.Sprintf("E%02d", i+1), URL: fmt.Sprintf("u%d", i+1)})
	}
	svc.detail = &tvbox.VodDetail{
		Vod: tvbox.Vod{ID: "v1", Title: "疾风劲草"},
		Routes: []tvbox.PlayRoute{
			{Flag: "咕噜4K", Episodes: eps},
			{Flag: "旋风VIP", Episodes: eps},
			{Flag: "暴风资源", Episodes: eps},
		},
	}
	a, tt, _ := newTVTestApp(t, svc)
	tt.SetSize(1264, 697)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })

	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "疾风劲草"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player
	for i := range 17 {
		tp.altSources = append(tp.altSources, tvbox.Vod{SiteKey: fmt.Sprintf("s%d", i), SiteName: fmt.Sprintf("片源站%02d丨4K秒播 · 精选", i), ID: "v1", Title: "疾风劲草"})
	}
	tp.drawerOpen, tp.drawerTab = true, tvDrawerEpisodes
	tvFrames(a, tt, 3)

	shown := func(s string) bool {
		r, ok := tt.Find(s)
		return ok && r.W > 0 && r.H > 0 && r.Y+r.H <= 697
	}
	first, ok := tt.Find("片源站00丨4K秒播 · 精选")
	if !ok || !shown("片源站00丨4K秒播 · 精选") {
		t.Fatal("片源 pills not shown")
	}
	if shown("E12") {
		t.Fatal("window is tall enough to show every episode; the test no longer covers a crowded drawer")
	}
	for i := 0; i < 10 && !shown("E12"); i++ {
		tt.Scroll(first.X+first.W/2, first.Y+first.H/2, 0, 300)
		tvFrames(a, tt, 2)
	}
	for _, s := range []string{"选集 12", "暴风资源 · 12", "E12"} {
		if !shown(s) {
			r, _ := tt.Find(s)
			t.Fatalf("%q never scrolled into view: %+v", s, r)
		}
	}
	if err := tt.Click("E12"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "episode 12", func() bool { return a.tv.player.epIdx == 11 && a.tv.player.pl.vp != nil })
}
