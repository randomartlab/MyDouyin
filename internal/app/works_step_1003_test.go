package app

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// worksStepEnv is 推荐 playing w1, the author's, before rec1 and rec2, with
// the panel beside it on TA的作品, the author's works w0 w1 w2 loaded.
func worksStepEnv(t *testing.T, off bool) (*app, *ui.Tester, *page) {
	t.Helper()
	rec := stub("推荐", 3)
	rec.list[0].v = dy.Video{ID: "w1", AuthorID: "au", Author: "作者"}
	rec.list[1].v = dy.Video{ID: "rec1", AuthorID: "other", Author: "别人"}
	rec.list[2].v = dy.Video{ID: "rec2", AuthorID: "other", Author: "别人"}
	a := withRoots(&app{pages: []*page{rec}, worksStepOff: off, posted: make(chan func(), 64)})
	a.comments(rec.list[0])
	f := a.sheet.feed(sheetTabAuthor)
	f.items, f.done = []dy.Video{{ID: "w0", AuthorID: "au"}, rec.list[0].v, {ID: "w2", AuthorID: "au"}}, true
	tt := newTester(a)
	a.pickSheetTab(a.sheet, sheetTabAuthor)
	for range 4 {
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
	}
	return a, tt, rec
}

func nowPlaying(a *app) string {
	p := a.cur()
	return p.list[p.idx].v.ID
}

// #1003: with TA的作品 open, the wheel over the video and 上一个 / 下一个
// step along the author's works from the video playing, no 正在播放 pressed,
// the panel staying on TA的作品 and 推荐 where it was.
func TestWorksStep1003WheelAndKeysStepWorks(t *testing.T) {
	a, tt, rec := worksStepEnv(t, false)
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.cur() == rec || nowPlaying(a) != "w2" {
		t.Fatalf("wheel down played %q on %q, want w2 of the author", nowPlaying(a), a.cur().title)
	}
	if a.sheet == nil || a.sheet.tab != sheetTabAuthor || a.sheet.v.ID != "w2" {
		t.Fatalf("the panel left TA的作品 or the video: %+v", a.sheet)
	}
	for _, step := range []struct {
		key  ui.Key
		want string
	}{{ui.KeyUp, "w1"}, {ui.KeyUp, "w0"}, {ui.KeyDown, "w1"}} {
		a.lastNav = time.Time{}
		tt.Key(0, step.key)
		tt.Frame()
		if nowPlaying(a) != step.want {
			t.Fatalf("key %v played %q, want %q", step.key, nowPlaying(a), step.want)
		}
	}
	if rec.idx != 0 {
		t.Fatalf("推荐 moved to %d while the works played", rec.idx)
	}
}

// #1003: off TA的作品, by its 评论 tab or with the panel closed, the next step
// goes on in 推荐 from the video it was left on; the panel stays as it is.
func TestWorksStep1003LeavingWorksResumesFeed(t *testing.T) {
	for _, leave := range []string{"评论", "Esc"} {
		t.Run(leave, func(t *testing.T) {
			a, tt, rec := worksStepEnv(t, false)
			tt.Wheel(400, 300, 0, 40)
			tt.Frame()
			if nowPlaying(a) != "w2" {
				t.Fatalf("wheel down played %q, want w2", nowPlaying(a))
			}
			if leave == "Esc" {
				tt.Key(0, ui.KeyEscape)
			} else {
				a.pickSheetTab(a.sheet, sheetTabComments)
			}
			tt.Frame()
			a.lastNav = time.Time{}
			tt.Key(0, ui.KeyDown)
			tt.Frame()
			if a.cur() != rec || rec.idx != 1 || nowPlaying(a) != "rec1" {
				t.Fatalf("after %s, 下一个 played %q on %q (idx %d), want rec1 on 推荐", leave, nowPlaying(a), a.cur().title, rec.idx)
			}
			switch {
			case leave == "Esc" && a.sheet != nil:
				t.Fatal("the closed panel opened again")
			case leave == "评论" && (a.sheet == nil || a.sheet.tab != sheetTabComments || a.sheet.v.ID != "rec1"):
				t.Fatalf("the comments did not follow to rec1: %+v", a.sheet)
			}
		})
	}
}

// #1003: turned off, TA的作品 open leaves the wheel and the keys on 推荐
// until 正在播放 is pressed, as before.
func TestWorksStep1003OffKeepsFeed(t *testing.T) {
	a, tt, rec := worksStepEnv(t, true)
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.cur() != rec || nowPlaying(a) != "rec1" {
		t.Fatalf("off, the wheel played %q on %q, want rec1 on 推荐", nowPlaying(a), a.cur().title)
	}
}

// #1003: a video of the author's not among the works loaded steps to the
// next older work down and the next newer one up, by publish time, past
// the pinned one; with no time to go by, or the works by 最热, to the first.
func TestWorksStep1003EntersWorksAroundUnlistedVideo(t *testing.T) {
	day := 24 * time.Hour
	at := time.Unix(1790000000, 0)
	works := []dy.Video{
		{ID: "pin", Pinned: true, Created: at.Add(-90 * day)},
		{ID: "n2", Created: at.Add(2 * day)},
		{ID: "n1", Created: at.Add(day)},
		{ID: "o1", Created: at.Add(-day)},
		{ID: "o2", Created: at.Add(-2 * day)},
	}
	for _, c := range []struct {
		name    string
		created time.Time
		hot     bool
		d       int
		want    string
	}{
		{"down", at, false, 1, "o1"},
		{"up", at, false, -1, "n1"},
		{"no time", time.Time{}, false, 1, "pin"},
		{"最热", at, true, -1, "pin"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := stub("推荐", 2)
			rec.list[0].v = dy.Video{ID: "v", AuthorID: "au", Author: "作者", Created: c.created}
			a := withRoots(&app{pages: []*page{rec}, posted: make(chan func(), 64)})
			sh := &sheet{done: true, v: rec.list[0].v, tab: sheetTabAuthor}
			f := sh.feed(sheetTabAuthor)
			f.items, f.done = slices.Clone(works), true
			if c.hot {
				f.order.latest = map[string]int{} // 最热
			}
			a.sheet = sh
			a.step(c.d)
			if a.cur() == rec || nowPlaying(a) != c.want {
				t.Fatalf("step %d played %q on %q, want %s", c.d, nowPlaying(a), a.cur().title, c.want)
			}
		})
	}
}

// #1003: while the works are still on their way, a step waits for them
// rather than going on in 推荐.
func TestWorksStep1003WaitsForWorksLoading(t *testing.T) {
	rec := stub("推荐", 2)
	rec.list[0].v = dy.Video{ID: "v", AuthorID: "au", Author: "作者"}
	a := withRoots(&app{pages: []*page{rec}, posted: make(chan func(), 64)})
	sh := &sheet{done: true, v: rec.list[0].v, tab: sheetTabAuthor}
	sh.feed(sheetTabAuthor).busy = true
	a.sheet = sh
	a.step(1)
	if a.cur() != rec || rec.idx != 0 {
		t.Fatalf("stepped to %q on %q while the works loaded", nowPlaying(a), a.cur().title)
	}
}

// #1003: in three columns, F turns the right column to TA的作品, where 下一个
// steps the author's works; F again turns it back to the comments, and
// 下一个 goes on in 推荐.
func TestWorksStep1003ThreeColF(t *testing.T) {
	e := newThreeColEnv(t, true, 1600, 900, portrait916, portrait916)
	rec := e.a.cur()
	down := func() {
		e.a.lastNav = time.Time{}
		e.tt.Key(0, ui.KeyDown)
		e.settle()
	}
	e.tt.Key(0, ui.KeyF)
	e.settle()
	down()
	if e.a.cur() == rec || nowPlaying(e.a) != "wv0" || e.a.sheet == nil || e.a.sheet.tab != sheetTabAuthor {
		t.Fatalf("F then 下一个 played %q on %q, panel %+v; want wv0 of the author", nowPlaying(e.a), e.a.cur().title, e.a.sheet)
	}
	e.tt.Key(0, ui.KeyF)
	e.settle()
	if e.a.sheet == nil || e.a.sheet.tab != sheetTabComments {
		t.Fatalf("F again: panel %+v, want the comments", e.a.sheet)
	}
	down()
	if sh := e.a.sheet; e.a.cur() != rec || rec.idx != 1 || sh == nil || sh.tab != sheetTabComments || sh.v.ID != "v1" || !e.leftOfPicture(t, "相关推荐") {
		t.Fatalf("back on 评论, 下一个 played %q on %q (idx %d), panel %+v, texts %q; want v1 on 推荐 beside its comments",
			nowPlaying(e.a), e.a.cur().title, rec.idx, sh, e.tt.Texts())
	}
}

// #1003: on by default; settings.json keeps it turned off, and on again.
func TestWorksStep1003SettingPersists(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	saved := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	saved.loadSettings(file)
	if saved.worksStepOff {
		t.Fatal("a new settings.json turned 打开「TA的作品」时优先切换作者作品 off")
	}
	saved.worksStepOff = true
	flushTestSettings(t, saved)
	reloaded := &app{}
	reloaded.loadSettings(file)
	if !reloaded.worksStepOff {
		t.Fatal("off not persisted")
	}
	reloaded.worksStepOff = false
	flushTestSettings(t, reloaded)
	again := &app{}
	again.loadSettings(file)
	if again.worksStepOff {
		t.Fatal("back on not persisted")
	}
}
