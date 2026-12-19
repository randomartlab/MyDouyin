package app

import (
	"testing"
	"time"

	"douyin/internal/dy"
)

// heldStill counts the comments f holds still under the pointer.
func heldStill(f *dmField) int {
	n := 0
	for _, h := range f.held {
		if h.still {
			n++
		}
	}
	return n
}

// #889: in full screen the whole screen is the stage, so the pointer left
// resting after the 全屏 click sits over the comments. While the controls show,
// the comment under it stands on its pill, as hovering one does. Once they
// hide, so does the cursor: a pointer no one sees holds nothing, and the
// comment it held flies on rather than standing frozen until the mouse moves.
func TestDanmakuHiddenCursorHoldsNothing(t *testing.T) {
	p := stub("推荐", 1)
	s := p.list[0]
	ready(t, s)
	s.dec = &paced{}
	s.danmaku = []dy.Danmaku{{At: 0, Text: "全屏停住的弹幕"}}
	a := withRoots(&app{pages: []*page{p}, mode: modeDouyin})
	a.setFullScreen(true)
	tt := newTesterSized(a, 2560, 1440)
	a.now = tt.Now
	start := tt.Now()
	play := func(d time.Duration) {
		for end := tt.Now().Add(d); tt.Now().Before(end); {
			tt.Advance(time.Millisecond)
			s.dec.done.Store(int64(tt.Now().Sub(start)))
		}
	}
	// The pointer rests in the first lane, where the comment flies in from the
	// right edge and reaches it in about 1.5 s, before the controls hide.
	tt.Frame()
	pb := a.pictureBounds
	tt.Move(pb.X+pb.W-500, pb.Y+dmTop+float32(a.dmLaneHeight())/2)
	play(2 * time.Second)
	if heldStill(&s.dm) != 1 {
		t.Fatalf("with the controls showing, the comment under the pointer stands: held %d", heldStill(&s.dm))
	}
	play(controlsHideAfter)
	if !a.stageHUD.activeAt.IsZero() && tt.Now().Sub(a.stageHUD.activeAt) < controlsHideAfter {
		t.Fatal("the controls should have hidden by now")
	}
	if n := heldStill(&s.dm); n != 0 {
		t.Fatalf("with the controls and the cursor hidden, %d comment(s) stand frozen under the unseen pointer", n)
	}
	// It flies on and leaves the screen within its flight, not stuck at the pointer.
	play(flight)
	if len(s.dm.held) != 0 || heldStill(&s.dm) != 0 {
		t.Fatalf("the let-go comment never finished its flight: held %d", len(s.dm.held))
	}
}
