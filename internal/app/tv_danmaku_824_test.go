package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"douyin/internal/tvbox"
)

func TestTVDanmakuRowsShowEpisodes(t *testing.T) {
	t.Parallel()
	const work = "余红旧事(2026)【电视剧】from iqiyi"
	rows := tvDanmakuRows([]tvbox.DanmakuEpisode{
		{ID: "1", Work: work, Title: "【qiyi】余红旧事 第1集"},
		{ID: "2", Work: work, Title: "【qiyi】余红旧事 第2集"},
		{ID: "3", Work: "余红旧事(2026)【电视剧】from tencent", Title: "【qq】余红旧事_第1集 重逢"},
		{ID: "4", Work: "", Title: "弹幕直链"},
		{ID: "5", Work: "余红旧事", Title: "余红旧事"},
	})
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%d:%s", r.match, r.label))
	}
	want := []string{
		"-1:" + work, "0:第1集", "1:第2集",
		"-1:余红旧事(2026)【电视剧】from tencent", "2:第1集 重逢",
		"3:弹幕直链",
		"-1:余红旧事", "4:余红旧事",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("rows\n got %q\nwant %q", got, want)
	}
}

func TestMarqueeOffset(t *testing.T) {
	t.Parallel()
	const over = 80 // glides 2s at 40 DIP/s
	for _, c := range []struct {
		at   time.Duration
		x    float32
		next time.Duration
	}{
		{0, 0, marqueeHold},
		{marqueeHold + time.Second, -40, 0},
		{marqueeHold + 2*time.Second, -over, marqueeEndHold},
		{marqueeHold + 2*time.Second + marqueeEndHold, 0, marqueeHold}, // starts over
	} {
		if x, next := marqueeOffset(c.at, over, false); x != c.x || next != c.next {
			t.Errorf("at %v: x %v next %v, want %v %v", c.at, x, next, c.x, c.next)
		}
	}
	if x, next := marqueeOffset(time.Second, 0, false); x != 0 || next >= 0 {
		t.Errorf("fitting label moved: %v %v", x, next)
	}
	if x, next := marqueeOffset(0, over, true); x != -over || next >= 0 {
		t.Errorf("reduced motion: %v %v, want its end at rest", x, next)
	}
}

// #824: the picker names each work once and lists its episodes by number,
// a long one glides only while hovered, and 弹幕设置 in the same picker
// changes how MyTV draws its comments and saves it.
func TestTVDanmakuPickerEpisodesAndStyle(t *testing.T) {
	const work = "余红旧事(2026)【电视剧】from iqiyi"
	long := "【qiyi】余红旧事 第3集 一个很长很长很长很长很长很长的分集标题无论窗口多宽都会超出弹幕菜单宽度"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/search/episodes":
			fmt.Fprintf(w, `{"animes":[{"animeTitle":%q,"episodes":[{"episodeId":31,"episodeTitle":"【qiyi】余红旧事 第1集"},{"episodeId":32,"episodeTitle":"【qiyi】余红旧事 第2集"},{"episodeId":33,"episodeTitle":%q}]}]}`, work, long)
		case "/api/v2/comment/32":
			fmt.Fprint(w, `{"comments":[{"p":"1,5,65280,user","m":"GREENGREENGREEN"}]}`)
		default:
			http.Error(w, "not found", 404)
		}
	}))
	defer srv.Close()
	fake := newFakeTVService()
	fake.detail = &tvbox.VodDetail{Vod: tvbox.Vod{ID: "v1", Title: "余红旧事"}, Routes: []tvbox.PlayRoute{{Flag: "夸克原画", Episodes: []tvbox.Episode{{Name: "HD", URL: "q1"}}}}}
	svc := danmakuTestTV{fake, tvbox.New(tvbox.Config{})}
	a, tt, opened := newTVTestApp(t, svc)
	defer a.tvStopPlayer()
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tv.dmSourceDraft = srv.URL
	a.tvSaveDanmakuSource(a.tv)
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "余红旧事"})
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
	click("搜索弹幕")
	waitTV(t, a, tt, "matches", func() bool { return tt.HasText("第2集") })
	for _, s := range []string{work, "第1集", "第2集"} {
		if r, ok := tt.Find(s); !ok || r.W <= 0 {
			t.Fatalf("%q not shown in %q", s, tt.Texts())
		}
	}
	if tt.HasText(work + " · 【qiyi】余红旧事 第1集") {
		t.Fatal("rows still repeat the work before each episode")
	}

	// The long one glides while hovered, and asks for no frames once left.
	r, ok := tt.Find("第3集 一个很长很长很长很长很长很长的分集标题无论窗口多宽都会超出弹幕菜单宽度")
	if !ok {
		t.Fatalf("long episode missing: %q", tt.Texts())
	}
	tt.Move(r.X+20, r.Y+r.H/2)
	tvFrames(a, tt, 2)
	if tp.dm.glideRow < 0 || !tt.FramePending() {
		t.Fatalf("hovered long label does not glide: row %d pending %v", tp.dm.glideRow, tt.FramePending())
	}
	tt.Move(r.X+20, r.Y-200)
	tvFrames(a, tt, 2)
	tt.Advance(3 * time.Second)
	tvFrames(a, tt, 2)
	if tp.dm.glideRow != -1 || tt.FramePending() {
		t.Fatalf("left label still asks for frames: row %d pending %v", tp.dm.glideRow, tt.FramePending())
	}

	if !tp.dm.open {
		click("选择弹幕") // the bar hid, and its menus with it
	}
	click("第2集")
	waitTV(t, a, tt, "episode 2 danmaku", func() bool { return tp.dm.selected.ID == "32" && len(tp.dm.bullets) == 1 })
	tt.Advance(time.Second)
	green := func() int {
		tvFrames(a, tt, 1)
		im := tt.Image()
		n := 0
		for y := 0; y < im.Bounds().Dy()/2; y++ {
			for x := 0; x < im.Bounds().Dx(); x++ {
				if p := im.RGBAAt(x, y); p.G > 190 && p.R < 60 && p.B < 60 {
					n++
				}
			}
		}
		return n
	}
	if green() == 0 {
		t.Fatal("no danmaku drawn before changing its style")
	}

	click("选择弹幕")
	click("弹幕设置")
	for _, s := range []string{"不透明度", "显示区域", "字号", "占上方黑边"} {
		if !tt.HasText(s) {
			t.Fatalf("弹幕设置 lacks %q: %q", s, tt.Texts())
		}
	}
	sl, ok := tt.Find("弹幕不透明度")
	if !ok {
		t.Fatalf("no opacity slider: %q", tt.Texts())
	}
	tt.ClickAt(sl.X+1, sl.Y+sl.H/2)
	tvFrames(a, tt, 2)
	if got := a.danmakuStyle().Opacity; got != dmMinOpacity {
		t.Fatalf("opacity %v after dragging to its start", got)
	}
	click("选择弹幕") // close the picker so it covers nothing
	if tp.dm.open {
		t.Fatal("picker did not close")
	}
	if n := green(); n != 0 {
		t.Fatalf("MyTV still draws its comments at full opacity: %d green pixels", n)
	}
	st := a.danmakuStyle()
	st.Opacity = 1
	a.setDanmakuStyle(st)
	if green() == 0 {
		t.Fatal("comments gone for another reason than their opacity")
	}
	st.Opacity = dmMinOpacity
	a.setDanmakuStyle(st)
	tvFrames(a, tt, 1)
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(a.settingsFile)
	if err != nil || !strings.Contains(string(b), `"danmakuOpacity": 0.1`) {
		t.Fatalf("opacity not saved: %s %v", b, err)
	}
}
