package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"douyin/internal/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestTVDanmakuSettingsBackup(t *testing.T) {
	dir := t.TempDir()
	a := &app{mode: modeTVBox, tv: newTVApp(tvbox.Config{}, nil, tvbox.NewStore(dir))}
	tt := ui.NewTester(func(c *ui.Context) { s := settingsUI{c: c}; a.tvChannelRows(c, s.row) }, 760, 360)
	tt.Frame()
	if !tt.HasText("自定义弹幕源") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("弹幕源地址"); err != nil {
		t.Fatal(err)
	}
	const source = "https://example.org/api/v2?lang=zh"
	tt.Type(source)
	tt.Frame()
	if err := tt.Click("保存弹幕源"); err != nil {
		t.Fatal(err)
	}
	if got := tvbox.NewStore(dir).LoadState().DanmakuSource; got != source {
		t.Fatalf("saved %q draft %q", got, a.tv.dmSourceDraft)
	}
	payload, err := a.tvboxStateBackupPayload()
	if err != nil || len(payload) == 0 {
		t.Fatal(err)
	}
	b := &app{tv: newTVApp(tvbox.Config{}, nil, tvbox.NewStore(t.TempDir()))}
	if err := b.restoreTVBoxStateBackup(payload); err != nil || b.tv.store.LoadState().DanmakuSource != source || b.tv.state.DanmakuSource != source {
		t.Fatal("source-only restore", err)
	}
	b.tv.dmSourceDraft = "file:///tmp/file.xml"
	b.tvSaveDanmakuSource(b.tv)
	if b.tv.store.LoadState().DanmakuSource != source {
		t.Fatal("invalid URL replaced saved source")
	}
	b.tv.dmSourceDraft = "https://example.org/feed?token=private"
	b.tvSaveDanmakuSource(b.tv)
	if backup, err := b.tvboxStateBackupPayload(); err != nil || len(backup) > 0 {
		t.Fatal("private link backed up")
	}
	b.tv.dmSourceDraft = ""
	b.tvSaveDanmakuSource(b.tv)
	if b.tv.store.LoadState().DanmakuSource != "" {
		t.Fatal("source not cleared")
	}
}

type danmakuTestTV struct {
	*fakeTVService
	tvDanmakuService
}

func TestTVDanmakuPlayer(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/search/episodes":
			if !strings.Contains(r.URL.Query().Get("anime"), "2023") {
				t.Error("edited search ignored")
			}
			fmt.Fprint(w, `{"animes":[{"animeTitle":"季节","episodes":[{"episodeId":21,"episodeTitle":"第一集"},{"episodeId":22,"episodeTitle":"第二集"},{"episodeId":23,"episodeTitle":"第三集"}]}]}`)
		case "/api/v2/comment/21":
			fmt.Fprint(w, `{"comments":[{"p":"1,5,65280,user","m":"GREEN"}]}`)
		case "/api/v2/comment/22":
			fmt.Fprint(w, `<i><d p="1,5,25,16711680,0">RED</d></i>`)
		case "/api/v2/comment/23":
			close(started)
			<-r.Context().Done()
			close(canceled)
		default:
			http.Error(w, "not found", 404)
		}
	}))
	defer srv.Close()
	svc := danmakuTestTV{newFakeTVService(), tvbox.New(tvbox.Config{})}
	a, tt, opened := newTVTestApp(t, svc)
	defer a.tvStopPlayer()
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tv.dmSourceDraft = srv.URL
	a.tvSaveDanmakuSource(a.tv)
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"})
	waitTV(t, a, tt, "player", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player
	_, _, _, fp := opened.last()
	fp.setPos(2 * time.Second)
	tp.paused = true
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatalf("%s: %v %q", s, err, tt.Texts())
		}
		tvFrames(a, tt, 2)
		tt.Advance(300 * time.Millisecond)
	}
	click("选择弹幕")
	if tp.dm.query != "漫长的季节" {
		t.Fatalf("title %q", tp.dm.query)
	}
	if err := tt.Click("弹幕片名"); err != nil {
		t.Fatal(err)
	}
	tt.Type("2023")
	tt.Frame()
	click("搜索弹幕")
	waitTV(t, a, tt, "matches", func() bool { return tt.HasText("季节") && tt.HasText("第一集") })
	click("第一集")
	waitTV(t, a, tt, "green", func() bool { return tp.dm.selected.ID == "21" })
	tt.Advance(time.Second)
	green := func() int {
		tt.Frame()
		im := tt.Image()
		count := 0
		for y := 0; y < im.Bounds().Dy()/2; y++ {
			for x := 0; x < im.Bounds().Dx(); x++ {
				p := im.RGBAAt(x, y)
				if p.G > 190 && p.R < 60 && p.B < 60 {
					count++
				}
			}
		}
		return count
	}
	if n := green(); n == 0 {
		t.Fatalf("no green danmaku at %v, field %+v", tp.at(), tp.dm.field)
	} else {
		t.Logf("green pixels at 2s = %d", n)
	}
	a.now = tt.Now
	a.tvTogglePlay()
	for second := 3; second <= 6; second++ {
		fp.setPos(time.Duration(second) * time.Second)
		tt.Advance(time.Second)
	}
	if green() != 0 {
		t.Fatal("pinned comment outlived its display interval")
	}
	a.tvSeek(tp, 0)
	tt.Frame()
	fp.setPos(time.Second)
	tt.Advance(time.Second)
	fp.setPos(2 * time.Second)
	tt.Advance(time.Second)
	a.tvTogglePlay()
	tt.Advance(300 * time.Millisecond)
	if green() == 0 {
		t.Fatal("comment did not replay after seeking")
	}
	click("选择弹幕")
	click("关闭弹幕")
	if !a.dmHidden(modeTVBox) || green() != 0 {
		t.Fatal("toggle did not hide bullets")
	}
	click("开启弹幕")
	if green() == 0 {
		t.Fatal("toggle did not restore bullets")
	}
	click("第二集")
	waitTV(t, a, tt, "red", func() bool { return tp.dm.selected.ID == "22" })
	tt.Advance(time.Second)
	if green() != 0 || tp.dm.bullets[0].Text != "RED" {
		t.Fatal("episode did not switch")
	}
	click("选择弹幕")
	click("清除弹幕")
	if len(tp.dm.bullets) > 0 {
		t.Fatal("still loaded")
	}
	click("加载弹幕直链")
	waitTV(t, a, tt, "feed error", func() bool { return tt.HasText("弹幕源请求失败") })
	click("第三集")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request never started")
	}
	a.tvStepEpisode(1)
	waitTV(t, a, tt, "next episode", func() bool { return tp.epIdx == 1 && tp.pl.vp != nil })
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("old episode request was not canceled")
	}
	if tp.dm.open || len(tp.dm.matches) > 0 || len(tp.dm.bullets) > 0 || tp.dm.cancel != nil {
		t.Fatal("episode retained old danmaku")
	}
}
