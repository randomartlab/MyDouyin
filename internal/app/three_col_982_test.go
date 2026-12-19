package app

import (
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/dy"

	"github.com/egoist/mygo/ui"
)

// sizedFrames is a video whose every frame is w×h.
type sizedFrames struct{ w, h int }

func (f sizedFrames) Next() (ui.VideoFrame, error) {
	return ui.VideoFrame{Image: image.NewRGBA(image.Rect(0, 0, f.w, f.h))}, nil
}
func (sizedFrames) Rewind() error { return nil }

// threeColVideo is a video as Douyin sized it, meta, and as its player
// decodes it, frame; a frame of 0×0 has no player yet.
type threeColVideo struct{ meta, frame [2]int }

// threeColEnv is 抖音's 推荐 playing the videos given, each with a comment, TA的作品 and a page of 相关推荐, which counts how often it
// is asked: once for the page and once more finding its end.
type threeColEnv struct {
	a       *app
	tt      *ui.Tester
	related []*atomic.Int32 // asks of each video's 相关推荐
}

func newThreeColEnv(t *testing.T, on bool, winW, winH int, videos ...threeColVideo) *threeColEnv {
	t.Helper()
	p := &page{title: "推荐", done: true}
	e := &threeColEnv{}
	for i, tv := range videos {
		id := fmt.Sprintf("v%d", i)
		s := &slot{v: dy.Video{ID: id, Author: "作者", AuthorID: "au", Desc: "视频 " + id, Duration: time.Minute, W: tv.meta[0], H: tv.meta[1]}}
		if tv.frame[0] > 0 {
			vp, err := ui.NewVideoPlayer(sizedFrames{tv.frame[0], tv.frame[1]})
			if err != nil {
				t.Fatal(err)
			}
			s.vp = vp
		}
		asked := new(atomic.Int32)
		e.related = append(e.related, asked)
		s.comments = &sheet{v: s.v, done: true, total: 1, items: []dy.Comment{{ID: "c" + id, Text: "评论 " + id}}}
		s.comments.author = &sheetFeed{done: true, items: []dy.Video{{ID: "w" + id, Desc: "作品 " + id, Author: "作者", W: 720, H: 1280}}, profile: &dy.User{Name: "作者"}}
		s.comments.rel = &sheetFeed{next: func() ([]dy.Video, error) {
			if asked.Add(1) > 1 {
				return nil, nil // the end
			}
			return []dy.Video{{ID: "r" + id, Desc: "相关 " + id, Author: "别人", W: 720, H: 1280}}, nil
		}}
		p.list = append(p.list, s)
	}
	e.a = withRoots(&app{pages: []*page{p}, posted: make(chan func(), 16)})
	e.a.threeCol = on
	e.tt = newTesterSized(e.a, winW, winH)
	e.settle()
	return e
}

// settle draws until the window is still, what the frames asked for
// loaded and their panels slid in.
func (e *threeColEnv) settle() {
	for range 4 {
		e.tt.Frame()
		for len(e.a.posted) > 0 {
			(<-e.a.posted)()
		}
		e.tt.Advance(videoSheetMotion.Duration)
	}
	e.tt.Frame()
}

func (e *threeColEnv) find(t *testing.T, text string) (ui.Rect, bool) {
	t.Helper()
	return e.tt.Find(text)
}

func (e *threeColEnv) leftOfPicture(t *testing.T, text string) bool {
	t.Helper()
	r, ok := e.find(t, text)
	return ok && r.X+r.W <= e.a.pictureBounds.X
}

func (e *threeColEnv) rightOfPicture(t *testing.T, text string) bool {
	t.Helper()
	r, ok := e.find(t, text)
	return ok && r.X >= e.a.pictureBounds.X+e.a.pictureBounds.W
}

var (
	portrait916  = threeColVideo{meta: [2]int{720, 1280}, frame: [2]int{90, 160}}
	landscape169 = threeColVideo{meta: [2]int{1280, 720}, frame: [2]int{160, 90}}
)

// #982: off, as by default, the page is as it was: no panel opens on its
// own and 相关推荐 is never asked for.
func TestThreeCol982OffByDefault(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"volume":0.5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := &app{}
	probe.loadSettings(file)
	if probe.threeCol {
		t.Fatal("三栏 is on by default")
	}
	e := newThreeColEnv(t, false, 1600, 900, portrait916)
	if e.a.sheet != nil || e.tt.HasText("左栏宽度分隔条") || e.tt.HasText("评论 v0") || e.related[0].Load() != 0 {
		t.Fatalf("off: sheet %v, texts %q, 相关推荐 asked %d times", e.a.sheet != nil, e.tt.Texts(), e.related[0].Load())
	}
}

// #982: on, a wide window playing a portrait video shows 相关推荐 left of
// the picture, asked for once, the comments right of it, the picture whole
// between them; the next video brings its own 相关推荐.
func TestThreeCol982WidePortraitShowsThreeColumns(t *testing.T) {
	t.Parallel()
	e := newThreeColEnv(t, true, 1600, 900, portrait916, portrait916)
	if !e.leftOfPicture(t, "相关 v0") || !e.rightOfPicture(t, "评论 v0") {
		t.Fatalf("1600×900 portrait: picture %+v, texts %q", e.a.pictureBounds, e.tt.Texts())
	}
	if pb := e.a.pictureBounds; pb.W < pb.H*9/16-1 {
		t.Fatalf("the stage %+v is narrower than its 9:16 picture", pb)
	}
	if e.tt.HasText("关闭评论") {
		t.Fatal("three columns offer to close the comments")
	}
	e.settle()
	if n := e.related[0].Load(); n != 2 {
		t.Fatalf("相关推荐 of v0 asked %d times, want its page and its end", n)
	}

	e.a.step(1)
	e.settle()
	if !e.leftOfPicture(t, "相关 v1") || !e.rightOfPicture(t, "评论 v1") || e.related[1].Load() != 2 || e.related[0].Load() != 2 {
		t.Fatalf("next video: texts %q, asked v0 %d v1 %d", e.tt.Texts(), e.related[0].Load(), e.related[1].Load())
	}
}

// #982: a landscape video or a window too narrow folds the left column
// away, the picture keeping its room; a portrait video in a wide window
// again brings it back.
func TestThreeCol982FoldsAwayForLandscapeOrNarrow(t *testing.T) {
	t.Parallel()
	e := newThreeColEnv(t, true, 1600, 900, portrait916, landscape169)
	if !e.leftOfPicture(t, "相关 v0") {
		t.Fatalf("portrait: no left column: %q", e.tt.Texts())
	}
	portraitW := e.a.pictureBounds.W

	e.a.step(1)
	e.settle()
	if e.tt.HasText("左栏宽度分隔条") || e.tt.HasText("相关 v1") || e.a.pictureBounds.W <= portraitW {
		t.Fatalf("16:9: left column still shows (%q) or the picture %v no wider than %v", e.tt.Texts(), e.a.pictureBounds.W, portraitW)
	}

	// Left, v0 lets its player go: its 720×1280 from Douyin keeps it portrait.
	e.a.lastNav = time.Time{}
	e.a.step(-1)
	e.settle()
	if !e.leftOfPicture(t, "左栏宽度分隔条") {
		t.Fatalf("back to v0: no left column: %q", e.tt.Texts())
	}

	e.tt.SetSize(960, 720)
	e.settle()
	if e.tt.HasText("左栏宽度分隔条") {
		t.Fatalf("960×720: the left column still shows: %q", e.tt.Texts())
	}
	e.tt.SetSize(1600, 900)
	e.settle()
	if !e.leftOfPicture(t, "左栏宽度分隔条") {
		t.Fatalf("wide again: no left column: %q", e.tt.Texts())
	}
}

// #982: F or the avatar shows TA的作品 in the right column in place, the
// left column and the video staying as they were; F again, or 评论, goes
// back to the comments.
func TestThreeCol982AuthorWorksInPlace(t *testing.T) {
	t.Parallel()
	e := newThreeColEnv(t, true, 1600, 900, portrait916)
	p := e.a.cur()
	picture := e.a.pictureBounds
	check := func(what string, works bool) {
		t.Helper()
		e.settle()
		shows := onOff(works, "作品 v0", "评论 v0")
		if !e.rightOfPicture(t, shows) || !e.leftOfPicture(t, "相关 v0") || p.idx != 0 || e.a.paused || e.a.pictureBounds != picture {
			t.Fatalf("%s: want %s at the right; picture %+v (was %+v), idx %d, paused %v, texts %q",
				what, shows, e.a.pictureBounds, picture, p.idx, e.a.paused, e.tt.Texts())
		}
	}
	e.tt.Key(0, ui.KeyF)
	check("F", true)
	e.tt.Key(0, ui.KeyF)
	check("F again", false)
	if err := e.tt.Click("TA的作品"); err != nil {
		t.Fatal(err)
	}
	check("the avatar", true)
	tab, ok := e.find(t, "评论 1")
	if !ok {
		t.Fatalf("no 评论 tab: %q", e.tt.Texts())
	}
	e.tt.ClickAt(tab.X+tab.W/2, tab.Y+tab.H/2)
	check("the 评论 tab", false)
}

// #982: 设置 → 播放与弹幕 → 画面与交互 turns it on, and settings.json keeps
// it with the left column's width.
func TestThreeCol982SettingsPersist(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	tvClickScrolled(t, a, tt, "竖屏宽屏三栏布局开关")
	tt.Frame()
	if !a.threeCol {
		t.Fatal("the switch did not turn it on")
	}
	a.threeColLeftW = 360
	flushTestSettings(t, a)
	raw, err := os.ReadFile(file)
	var saved settings
	if err != nil || json.Unmarshal(raw, &saved) != nil || !saved.ThreeCol || saved.ThreeColLeftWidth != 360 {
		t.Fatalf("saved %+v, read error %v", saved, err)
	}
	next := &app{}
	next.loadSettings(file)
	if !next.threeCol || next.threeColLeftW != 360 {
		t.Fatalf("reloaded: on %v, left %v", next.threeCol, next.threeColLeftW)
	}
}

// #982: a video in a 合集 has the left column switch between 相关推荐 and
// 合集, the comments staying at the right.
func TestThreeCol982LeftColumnMix(t *testing.T) {
	t.Parallel()
	e := newThreeColEnv(t, true, 1600, 900, portrait916)
	s := e.a.cur().list[0]
	s.v.Mix = dy.Mix{ID: "m982", Name: "三栏合集"}
	s.comments.v = s.v
	s.comments.mix = &sheetFeed{done: true, items: []dy.Video{{ID: "e1", Desc: "合集第一集", Author: "作者"}}}
	e.settle()
	tab, ok := e.find(t, "合集")
	if !ok || !e.leftOfPicture(t, "相关 v0") || tab.X+tab.W > e.a.pictureBounds.X {
		t.Fatalf("no 合集 tab in the left column: %q", e.tt.Texts())
	}
	e.tt.ClickAt(tab.X+tab.W/2, tab.Y+tab.H/2)
	e.settle()
	if !e.leftOfPicture(t, "合集第一集") || e.tt.HasText("相关 v0") || !e.rightOfPicture(t, "评论 v0") {
		t.Fatalf("合集 picked: texts %q", e.tt.Texts())
	}
}
