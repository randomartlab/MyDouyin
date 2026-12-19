package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
)

// autoScrollPanelTester builds body as the window's root builds a page: the
// middle button's autoscroll hears the root's input and runs after it.
func autoScrollPanelTester(a *app, body func(c *ui.Context)) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		if a.autoScroll.on() {
			c.OnShortcut(0, ui.KeyEscape, a.autoScroll.stop)
		}
		root := ui.Box(c).Fill()
		root.ObserveInput(func(ev ui.InputEvent) { a.autoScrollInput(c, ev) })
		root.Children(func() {
			ui.Column(c).Fill().Children(func() { body(c) })
			a.autoScrollFrame(c, root)
		})
	}, 420, 640)
}

// middleClick clicks the middle button at (x, y).
func middleClick(tt *ui.Tester, x, y float32) {
	tt.PressButton(2, x, y)
	tt.ReleaseButton(2, x, y)
	tt.Frame()
}

// checkPanelAutoScroll middle-clicks the panel at (x, y) and moves the
// pointer below and above the anchor: first, the first row in view, must go
// down, then back up.
func checkPanelAutoScroll(t *testing.T, a *app, tt *ui.Tester, x, y float32, first func() int) {
	t.Helper()
	middleClick(tt, x, y)
	if a.autoScroll.phase != autoScrollOn {
		t.Fatalf("a middle click on the panel left autoscroll in phase %v", a.autoScroll.phase)
	}
	autoScrollRun(tt, x, y, 300*time.Millisecond)
	if f := first(); f != 0 {
		t.Fatalf("the pointer on the anchor scrolled the panel to row %d", f)
	}
	autoScrollRun(tt, x, y+160, 600*time.Millisecond)
	down := first()
	if down == 0 {
		t.Fatal("the pointer below the anchor left the panel at its top")
	}
	autoScrollRun(tt, x, y-160, 300*time.Millisecond)
	if f := first(); f >= down {
		t.Fatalf("the pointer above the anchor left the panel at row %d, from %d", f, down)
	}
}

func TestAutoScrollDouyinComments1050(t *testing.T) {
	sh := &sheet{done: true}
	for i := range 80 {
		sh.items = append(sh.items, dy.Comment{ID: fmt.Sprint(i), Author: fmt.Sprintf("用户%d", i), Text: fmt.Sprintf("第 %d 条评论", i)})
	}
	a, tt := findTestApp(t, sh)
	a.middleClick = pictureTheater
	tt.Frame()
	a.comments(a.shownVideo())
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	row, ok := tt.Find("第 2 条评论")
	if !ok {
		t.Fatalf("comments not shown: %q", tt.Texts())
	}
	x, y := row.X+row.W/2, row.Y+row.H/2
	first := func() int { f, _ := sh.list.Visible(); return f }

	checkPanelAutoScroll(t, a, tt, x, y, first)
	if a.theater {
		t.Fatal("a middle click in the comments did the picture's 切换网页全屏 (#963)")
	}

	// Esc ends it, and only it: the comments stay open where they are.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	at := first()
	autoScrollRun(tt, x, y+200, 300*time.Millisecond)
	if a.autoScroll.on() || a.sheet != sh || first() != at {
		t.Fatalf("Esc: autoscroll on %v, comments open %v, row %d from %d", a.autoScroll.on(), a.sheet == sh, first(), at)
	}

	// A primary click ends it.
	middleClick(tt, x, y)
	tt.ClickAt(x, y)
	tt.Frame()
	if a.autoScroll.on() {
		t.Fatal("a primary click left autoscroll on")
	}

	// The next video ends it.
	middleClick(tt, x, y)
	if !a.autoScroll.on() {
		t.Fatal("a middle click did not start autoscroll again")
	}
	a.step(1)
	tt.Frame()
	tt.Frame()
	if a.autoScroll.on() || a.sheet == sh {
		t.Fatalf("the next video: autoscroll on %v, same comments %v", a.autoScroll.on(), a.sheet == sh)
	}

	// The picture, left of the comments, keeps its middle click: no autoscroll.
	middleClick(tt, x/3, 380)
	if a.autoScroll.on() || !a.theater {
		t.Fatalf("a middle click on the picture: autoscroll on %v, 网页全屏 %v", a.autoScroll.on(), a.theater)
	}
}

func TestAutoScrollBiliComments1050(t *testing.T) {
	a := &app{posted: make(chan func(), 8)}
	b := &biliApp{}
	feed := func(oid int64) biliCommentPanel {
		f := newBiliCommentFeed(oid)
		f.loaded = true
		for i := range 60 {
			f.items = append(f.items, bili.Comment{RPID: int64(i + 1), Author: fmt.Sprintf("观众%d", i), Content: fmt.Sprintf("B 站评论 %d", i)})
		}
		return biliCommentPanel{biliCommentComposer: &biliCommentComposer{}, comments: f}
	}
	panel := feed(1)
	tt := autoScrollPanelTester(a, func(c *ui.Context) { a.biliCommentsDrawerBody(c, b, panel) })
	tt.Frame()
	tt.Frame()
	first := func() int { f, _ := panel.comments.list.Visible(); return f }
	checkPanelAutoScroll(t, a, tt, 200, 200, first)

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.autoScroll.on() {
		t.Fatal("Esc left autoscroll on")
	}
	middleClick(tt, 200, 200)
	tt.ClickAt(200, 200)
	tt.Frame()
	if a.autoScroll.on() {
		t.Fatal("a primary click left autoscroll on")
	}

	// Another video's comments end it.
	middleClick(tt, 200, 200)
	panel = feed(2)
	tt.Frame()
	if a.autoScroll.on() {
		t.Fatal("another video's comments left autoscroll on")
	}
}

func TestAutoScrollHGComments1050(t *testing.T) {
	a := &app{hg: &hgApp{svc: &stubHGService{}}, posted: make(chan func(), 8)}
	hp := &hgPlayer{series: hg.Series{ID: "s"}, episodes: []hg.Episode{{ID: "ep1"}, {ID: "ep2"}}}
	hp.epComments = newHGCommentFeed("s", "ep1")
	hp.epComments.loaded = true
	for i := range 60 {
		hp.epComments.items = append(hp.epComments.items, hg.Comment{ID: fmt.Sprint(i), Text: fmt.Sprintf("红果评论 %d", i)})
	}
	tt := autoScrollPanelTester(a, func(c *ui.Context) { a.hgCommentsDrawerBody(c, a.hg, hp) })
	tt.Frame()
	tt.Frame()
	feed := hp.epComments
	first := func() int { f, _ := feed.list.Visible(); return f }
	checkPanelAutoScroll(t, a, tt, 200, 250, first)

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.autoScroll.on() {
		t.Fatal("Esc left autoscroll on")
	}
	middleClick(tt, 200, 250)
	tt.ClickAt(200, 250)
	tt.Frame()
	if a.autoScroll.on() {
		t.Fatal("a primary click left autoscroll on")
	}

	// The next episode's comments end it.
	middleClick(tt, 200, 250)
	hp.epIdx = 1
	tt.Frame()
	if a.autoScroll.on() || hp.epComments == feed {
		t.Fatalf("the next episode: autoscroll on %v, same comments %v", a.autoScroll.on(), hp.epComments == feed)
	}
}
