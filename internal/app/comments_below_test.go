package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// #207: 互动面板位置 下方, chosen in 设置, opens 抖音's comments under the video
// across the window; the divider between them sizes them and is kept, the
// wheel over them scrolls them rather than going to the next video, and
// closing them gives the video its room back.
func TestCommentsBelowTheVideo(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 3)
	a := withRoots(&app{pages: []*page{p}, settingsFile: t.TempDir() + "/settings.json"})
	tt := newTester(a)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; texts %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("设置")
	click("播放与弹幕")
	tvClickScrolled(t, a, tt, "互动面板位置选择")
	tt.Frame()
	tvClickScrolled(t, a, tt, "下方")
	tt.Frame()
	click("关闭设置")
	if !a.commentsBelow {
		t.Fatal("互动面板位置 下方 not chosen")
	}

	items := make([]dy.Comment, 30)
	for i := range items {
		items[i] = dy.Comment{ID: string(rune('a' + i)), Author: "网友", Text: "楼下评论"}
	}
	items[0].Text = "第一条评论"
	a.notes, a.dms = nil, nil
	a.sheet = &sheet{done: true, v: p.list[0].v, items: items}
	tt.Frame()
	tt.Frame()
	shot(t, tt, "comments-below.png")
	split, ok := tt.Access("互动面板分隔条")
	divY := split.Bounds.Y + split.Bounds.H - a.commentsH - 6 // the divider, in the gap over the comments
	first, ok2 := tt.Find("第一条评论")
	if !ok || !ok2 || first.Y <= divY {
		t.Fatalf("split %+v (%v), first comment %+v (%v): the comments should open under the video", split.Bounds, ok, first, ok2)
	}
	if right := split.Bounds.X + split.Bounds.W; right > 1100-16+1 {
		t.Fatalf("the video and its comments run to x %v, past the page's edge", right)
	}
	closeBtn, _ := tt.Find("关闭评论")
	if w, _ := tt.Find("第一条评论"); closeBtn.X-w.X < sideW(1100) {
		t.Fatalf("the comments under the video span %v px, no wider than beside it", closeBtn.X-w.X)
	}

	h := a.commentsH
	x, y := split.Bounds.X+split.Bounds.W/2, divY
	tt.Press(x, y)
	tt.Move(x, y-80)
	tt.Release(x, y-80)
	tt.Frame()
	if a.commentsH < h+60 {
		t.Fatalf("dragging the divider up 80 px: comments %v px high, were %v", a.commentsH, h)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if !next.commentsBelow || next.commentsH != a.commentsH {
		t.Fatalf("read back: below %v, height %v; want true, %v", next.commentsBelow, next.commentsH, a.commentsH)
	}

	first, _ = tt.Find("第一条评论")
	tt.Scroll(first.X+20, first.Y, 0, 120)
	tt.Frame()
	if p.idx != 0 {
		t.Fatalf("the wheel over the comments went to video %d", p.idx)
	}
	tt.Scroll(x, split.Bounds.Y+40, 0, 120)
	tt.Frame()
	if p.idx != 1 {
		t.Fatalf("the wheel over the video stays at video %d", p.idx)
	}

	click("关闭评论")
	if _, ok := tt.Access("互动面板分隔条"); ok || a.sheet != nil {
		t.Fatal("closed, the comments still split the room")
	}
}

// #226: beside the video, dragging the comments' left edge widens them and
// narrows the video; the width is kept, and a double click puts back the
// one that follows the window.
func TestCommentsWidthBesideTheVideo(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 3)
	a := withRoots(&app{pages: []*page{p}, settingsFile: t.TempDir() + "/settings.json"})
	tt := newTester(a)
	a.sheet = &sheet{done: true, v: p.list[0].v, items: []dy.Comment{{ID: "a", Author: "网友", Text: "第一条评论"}}}
	settle := func() {
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
		tt.Advance(videoSheetMotion.Duration)
	}
	settle()
	panelX := func() float32 {
		t.Helper()
		edge, ok := tt.Access("评论区宽度分隔条")
		if !ok {
			t.Fatalf("no edge to drag beside the video: %q", tt.Texts())
		}
		return edge.Bounds.X
	}
	x0 := panelX()
	if got := 1100 - 16 - x0; got != sideW(1100) {
		t.Fatalf("the comments open %v wide, want sideW's %v", got, sideW(1100))
	}
	tt.Press(x0+4, 300)
	tt.Move(x0-60, 300)
	tt.Move(x0-120, 300)
	tt.Release(x0-120, 300)
	settle()
	shot(t, tt, "comments-wide.png")
	if got := 1100 - 16 - panelX(); got < sideW(1100)+100 || a.commentsW != got {
		t.Fatalf("dragged 120 px left: comments %v wide, kept %v", got, a.commentsW)
	}
	if close, _ := tt.Find("关闭评论"); close.X+close.W > 1100-16+1 {
		t.Fatalf("the wider comments run past the page's edge: %+v", close)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.commentsW != a.commentsW {
		t.Fatalf("read back width %v, want %v", next.commentsW, a.commentsW)
	}

	x := panelX() + 4
	tt.ClickAt(x, 300)
	tt.ClickAt(x, 300)
	settle()
	if a.commentsW != 0 || 1100-16-panelX() != sideW(1100) {
		t.Fatalf("double click: kept %v, %v wide", a.commentsW, 1100-16-panelX())
	}
}

// The comments' edge stays under the pointer: dragged past the widest they go
// and back to where the press began, they are as wide as they were.
func TestCommentsEdgeFollowsThePointerBack(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 3)
	a := withRoots(&app{pages: []*page{p}, settingsFile: t.TempDir() + "/settings.json"})
	tt := newTester(a)
	a.sheet = &sheet{done: true, v: p.list[0].v, items: []dy.Comment{{ID: "a", Author: "网友", Text: "第一条评论"}}}
	settle := func() {
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
		tt.Advance(videoSheetMotion.Duration)
	}
	settle()
	edgeX := func() float32 {
		t.Helper()
		edge, ok := tt.Access("评论区宽度分隔条")
		if !ok {
			t.Fatalf("no edge to drag beside the video: %q", tt.Texts())
		}
		return edge.Bounds.X
	}
	x0 := edgeX()
	tt.Press(x0+4, 300)
	for x := x0 + 4; x > x0-600; x -= 50 { // far past the widest the comments go
		tt.Move(x, 300)
	}
	if w := 1100 - 16 - edgeX(); w > commentsMaxW {
		t.Fatalf("the comments went %v wide, past the widest, %v", w, commentsMaxW)
	}
	for x := x0 - 600; x < x0+4; x += 50 {
		tt.Move(x, 300)
	}
	tt.Move(x0+4, 300)
	tt.Release(x0+4, 300)
	settle()
	if got := edgeX(); got < x0-1 || got > x0+1 {
		t.Fatalf("back where the press began, the edge is at %v, want %v", got, x0)
	}
}

// B 站's panel, its comments among its tabs, opens under the video too.
func TestBiliPanelBelowTheVideo(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	a.commentsBelow = true
	a.bili.player.drawerOpen = true
	tt.Frame()
	tt.Frame()
	shot(t, tt, "bili-below.png")
	split, ok := tt.Access("互动面板分隔条")
	divY := split.Bounds.Y + split.Bounds.H - a.commentsH - 6
	stage, ok2 := tt.Access("bili-stage")
	tabs, ok3 := tt.Find("相关推荐")
	if !ok || !ok3 || tabs.Y <= divY {
		t.Fatalf("split %+v (%v), the panel's tabs %+v (%v): the panel should open under the video", split.Bounds, ok, tabs, ok3)
	}
	_, _ = stage, ok2
	a.bili.player.drawerOpen = false
	tt.Frame()
	if _, ok := tt.Access("互动面板分隔条"); ok {
		t.Fatal("the panel closed, the room is still split")
	}
}

// #299: with the comments under the video, the rail's 评论 closes them while
// the frame lays out the video, before the panel under it; that frame still
// lays out the panel it decided on, rather than one closed under it, and the
// next gives the video its room back.
func TestCommentsBelowClosedFromTheRail(t *testing.T) {
	t.Parallel()
	for _, theater := range []bool{false, true} {
		p := stub("推荐", 1)
		p.list[0].v = dy.Video{ID: "v0", Author: "作者", AuthorID: "sec-a", Comments: 1}
		a := withRoots(&app{pages: []*page{p}, commentsBelow: true, theater: theater})
		tt := newTester(a)
		tt.SetSize(1280, 820)
		tt.Frame()
		r := railButton(t, tt, "评论")
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		if _, ok := tt.Access("互动面板分隔条"); a.sheet == nil || !ok {
			t.Fatalf("theater %v: 评论 left sheet=%v, split %v; want the comments under the video", theater, a.sheet != nil, ok)
		}
		r = railButton(t, tt, "评论")
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		if _, ok := tt.Access("互动面板分隔条"); a.sheet != nil || ok {
			t.Fatalf("theater %v: 评论 again left sheet=%v, split %v; want them closed", theater, a.sheet != nil, ok)
		}
	}
}

// B 站's side panel: X opens and closes it (#349), and its left edge drags
// it wider, kept apart from 抖音's comments' width; a double click puts
// back the default.
func TestBiliDrawerKeyAndWidth(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	a.settingsFile = t.TempDir() + "/settings.json"
	tt.SetSize(1500, 900)
	a.setFullScreen(true) // 网页全屏: the panel beside the video, at the window's right
	tt.Frame()
	bp := a.bili.player
	open := bp.drawerOpen
	tt.Key(0, ui.KeyX)
	tt.Frame()
	if bp.drawerOpen == open {
		t.Fatal("X left the side panel as it was")
	}
	if !bp.drawerOpen {
		tt.Key(0, ui.KeyX)
		tt.Frame()
	}
	edgeX := func() float32 {
		t.Helper()
		edge, ok := tt.Access("侧栏宽度分隔条")
		if !ok {
			t.Fatalf("no edge to drag: %q", tt.Texts())
		}
		return edge.Bounds.X
	}
	x0 := edgeX() // inside the panel's 1 px border
	if got := 1500 - 16 - x0 + 1; got != sideW(1500) {
		t.Fatalf("the panel opens %v wide, want sideW's %v", got, sideW(1500))
	}
	tt.Press(x0+4, 400)
	tt.Move(x0-60, 400)
	tt.Move(x0-150, 400)
	tt.Release(x0-150, 400)
	tt.Frame()
	if got := 1500 - 16 - edgeX() + 1; (got < sideW(1500)+140 || got > sideW(1500)+155) || a.biliDrawerW != got || a.commentsW != 0 {
		t.Fatalf("dragged 150 px left: the panel %v wide, kept %v (抖音's %v)", got, a.biliDrawerW, a.commentsW)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.biliDrawerW != a.biliDrawerW {
		t.Fatalf("read back width %v, want %v", next.biliDrawerW, a.biliDrawerW)
	}
	x := edgeX() + 4
	tt.ClickAt(x, 400)
	tt.ClickAt(x, 400)
	tt.Frame()
	if a.biliDrawerW != 0 || edgeX() != x0 {
		t.Fatalf("double click: kept %v, the edge at %v, want %v", a.biliDrawerW, edgeX(), x0)
	}
}
