package app

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func singleSearchFixture(t *testing.T) (*app, *page, *ui.Tester) {
	t.Helper()
	a := newHubApp(t)
	p := stub("搜索：旅行", 12)
	p.grid, p.query, p.verifyPath = true, "旅行", dy.SearchGeneralVerifyPath("旅行", dy.SearchFilter{})
	for i, s := range p.list {
		s.v.ID = fmt.Sprint(i)
		s.v.Author = fmt.Sprintf("旅行者%d", i)
		s.v.Created = time.Now().Add(-24 * time.Hour)
		s.v.Desc = fmt.Sprintf("海边日记 %d  #旅行 #看海", i)
		s.v.Likes, s.v.Comments = 12345, 56
		s.v.Duration = 2 * time.Second
	}
	a.query = p.query
	a.open(p)
	tt := newTesterSized(a, 1100, 1420)
	tt.Frame()
	return a, p, tt
}

func searchClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%s: %v %q", label, err, tt.Texts())
	}
	tt.Frame()
}

func TestSearchSingleLayoutAndPager(t *testing.T) {
	a, p, tt := singleSearchFixture(t)
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 {
			t.Fatalf("missing %s: %q", label, tt.Texts())
		}
		return r
	}
	grid := func() {
		t.Helper()
		one, two := find(p.list[0].v.Desc), find(p.list[1].v.Desc)
		if one.Y != two.Y || one.X+one.W > two.X {
			t.Fatalf("grid cards: %+v %+v", one, two)
		}
	}
	grid()
	searchClick(t, tt, "单列")
	for _, width := range []int{1100, 740} {
		tt.SetSize(width, 1420)
		tt.Frame()
		one, two := find(p.list[0].v.Desc), find(p.list[1].v.Desc)
		stage, open := find("在列表中播放"), find("打开播放器")
		if one.X != two.X || one.Y+one.H > stage.Y || stage.Y+stage.H > open.Y || open.Y+open.H > two.Y || stage.W < 400 || stage.X+stage.W > float32(width) {
			t.Fatalf("width %d: first=%+v stage=%+v open=%+v next=%+v", width, one, stage, open, two)
		}
		if toggle, filter := find("单列"), find("搜索分类"); toggle.X+toggle.W > filter.X || filter.X+filter.W > float32(width) {
			t.Fatalf("header: %+v %+v", toggle, filter)
		}
	}
	searchClick(t, tt, "多列")
	grid()
	searchClick(t, tt, "单列")
	if p.verifyPath != dy.SearchGeneralVerifyPath("旅行", dy.SearchFilter{}) || len(p.list) != 12 || p.query != "旅行" {
		t.Fatal("switching layout changed the search")
	}
	p.done = false
	p.next = func() ([]dy.Video, error) { return []dy.Video{{ID: "next", Desc: "下一页"}}, nil }
	p.gridList.ScrollToEnd()
	tt.Frame()
	drainPost(t, a)
	p.done = true
	tt.Frame()
	if len(p.list) != 13 || p.list[12].v.ID != "next" {
		t.Fatal("scrolling the feed did not append the next page")
	}
	p.next = nil
	p.gridList.ScrollTo(0, ui.Start)
	tt.Frame()
	first := p.list[0]
	ready(t, first)
	searchClick(t, tt, "在列表中播放")
	searchClick(t, tt, "搜索分类")
	searchClick(t, tt, "直播")
	if tt.HasText("单列") || !p.isLiveOnly() || first.vp != nil {
		t.Fatal("switching to live results retained inline playback or layout controls")
	}
	searchClick(t, tt, "搜索分类")
	searchClick(t, tt, "视频")
	other := stub("搜索：摄影", 2)
	other.grid, other.query = true, "摄影"
	a.open(other)
	tt.Frame()
	if !a.searchVideos || !tt.HasText("在列表中播放") {
		t.Fatal("next search lost the chosen layout or video tab")
	}
}

func TestSearchSinglePlayback(t *testing.T) {
	a, p, tt := singleSearchFixture(t)
	searchClick(t, tt, "单列")
	one, two := p.list[0], p.list[1]
	start := func(s *slot) {
		t.Helper()
		ready(t, s)
		searchClick(t, tt, "在列表中播放")
		if s.vp == nil || !s.vp.Playing() || p.plays() {
			t.Fatalf("%s did not play inline", s.v.Desc)
		}
	}
	start(one)
	searchClick(t, tt, "暂停")
	if one.vp.Playing() {
		t.Fatal("pause left the player running")
	}
	searchClick(t, tt, "播放")
	searchClick(t, tt, "静音")
	if !one.vp.Playing() || !tt.HasText("取消静音") || !tt.HasText("进度") {
		t.Fatalf("inline controls: %q", tt.Texts())
	}
	searchClick(t, tt, "取消静音")
	start(two)
	if one.vp != nil {
		t.Fatal("first player retained after playing second result")
	}
	p.gridList.ScrollToEnd()
	tt.Frame()
	tt.Frame()
	if two.vp != nil {
		t.Fatal("offscreen player retained")
	}
	p.gridList.ScrollTo(0, ui.Start)
	tt.Frame()
	tt.Frame()
	start(one)
	searchClick(t, tt, "多列")
	if one.vp != nil {
		t.Fatal("grid retained inline player")
	}
	searchClick(t, tt, "单列")
	start(one)
	vp := one.vp
	searchClick(t, tt, "打开播放器")
	if !p.plays() || a.searchInline != nil || one.vp != vp {
		t.Fatal("stage did not take over the same player")
	}
	a.back()
	tt.Frame()
	searchClick(t, tt, "在列表中播放")
	searchClick(t, tt, "查看评论")
	if a.sheet == nil || a.sheet.v.ID != one.v.ID || !p.plays() || a.searchInline != nil {
		t.Fatal("comments did not open for the playing result")
	}
	a.back()
	tt.Frame()
	searchClick(t, tt, "在列表中播放")
	a.switchMode(modeBili)
	if one.vp != nil || a.searchInline != nil {
		t.Fatal("mode switch retained inline player")
	}
	a.switchMode(modeDouyin)
	tt.Frame()
	start(one)
	a.back()
	if one.vp != nil || a.cur() == p {
		t.Fatal("leaving search retained inline player")
	}
}

func TestSearchSingleLocalVideo(t *testing.T) {
	if testing.Short() {
		t.Skip("real-time video decoding")
	}
	a, p, tt := singleSearchFixture(t)
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	s := p.list[0]
	s.loading, s.v.PlayURL = false, "file://"+path
	tt.SetSize(1100, 800)
	searchClick(t, tt, "单列")
	searchClick(t, tt, "在列表中播放")
	drainPost(t, a)
	if s.err != nil || s.vp == nil {
		t.Fatalf("opening video: %v", s.err)
	}
	waitFor(t, a, tt, func() bool { return s.at() > 100*time.Millisecond && videoPictureReady(s.vp) })
	stage, ok := tt.Find("暂停列表播放")
	if !ok {
		t.Fatal("no inline video surface")
	}
	searchClick(t, tt, "暂停")
	r, ok := tt.Find("进度")
	if !ok {
		t.Fatal("no seek bar")
	}
	// silent.mp4 fades from black to white. Sample away from the pause icon
	// at two fixed playback positions so rendering speed cannot affect the test.
	brightness := func(fraction float32) int {
		t.Helper()
		tt.ClickAt(r.X+r.W*fraction, r.Y+r.H/2)
		target := time.Duration(float64(s.v.Duration) * float64(fraction))
		waitFor(t, a, tt, func() bool {
			return (s.at()-target).Abs() < 80*time.Millisecond && !s.live.Seeking()
		})
		return int(tt.Image().RGBAAt(int(stage.X+stage.W/4), int(stage.Y+stage.H/2)).R)
	}
	if first, second := brightness(0.05), brightness(0.5); second < first+40 {
		t.Fatalf("inline picture did not advance after seeking: %d to %d", first, second)
	}
	shot(t, tt, "search-single.png")
	a.shutdownBeforeDestroy()
	if s.vp != nil || s.live != nil {
		t.Fatal("window close retained inline video")
	}
}
