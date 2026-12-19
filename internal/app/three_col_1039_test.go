package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// noFrameYet is a video whose player has not decoded a frame: Douyin's size
// for it, or none.
func noFrameYet(w, h int) threeColVideo { return threeColVideo{meta: [2]int{w, h}} }

func (e *threeColEnv) threeShows() bool { return e.tt.HasText("左栏宽度分隔条") }

func (e *threeColEnv) next() {
	e.a.lastNav = time.Time{}
	e.a.step(1)
	e.settle()
}

// #1039: a 16:9 video, before its first frame, is landscape by Douyin's
// 1920×1080: no left column, no 相关推荐 asked, no comments opened.
func TestThreeCol1039LandscapeBeforeFirstFrame(t *testing.T) {
	t.Parallel()
	e := newThreeColEnv(t, true, 1600, 900, noFrameYet(1920, 1080))
	if e.threeShows() || e.a.sheet != nil || e.related[0].Load() != 0 {
		t.Fatalf("1920×1080 before its frame: three %v, sheet %v, 相关推荐 asked %d", e.threeShows(), e.a.sheet != nil, e.related[0].Load())
	}
}

// #1039: a video of no size known waits for its first frame: 1080×1920
// brings the three columns then.
func TestThreeCol1039UnsizedWaitsForFirstFrame(t *testing.T) {
	t.Parallel()
	e := newThreeColEnv(t, true, 1600, 900, noFrameYet(0, 0))
	if e.threeShows() || e.a.sheet != nil || e.related[0].Load() != 0 {
		t.Fatalf("unsized: three %v, sheet %v, 相关推荐 asked %d", e.threeShows(), e.a.sheet != nil, e.related[0].Load())
	}
	vp, err := ui.NewVideoPlayer(sizedFrames{1080, 1920})
	if err != nil {
		t.Fatal(err)
	}
	e.a.cur().list[0].vp = vp
	e.settle()
	if !e.leftOfPicture(t, "相关 v0") || !e.rightOfPicture(t, "评论 v0") {
		t.Fatalf("1080×1920 decoded: texts %q", e.tt.Texts())
	}
}

// #1039: the comments the three columns opened close as a landscape video
// folds them away; the comments the user opened, or switched since, stay.
func TestThreeCol1039LandscapeClosesCommentsItOpened(t *testing.T) {
	t.Parallel()
	t.Run("opened by three columns", func(t *testing.T) {
		t.Parallel()
		e := newThreeColEnv(t, true, 1600, 900, portrait916, noFrameYet(1920, 1080))
		if !e.rightOfPicture(t, "评论 v0") {
			t.Fatalf("portrait: no comments: %q", e.tt.Texts())
		}
		e.next()
		if e.threeShows() || e.a.sheet != nil || e.tt.HasText("评论 v1") || e.related[1].Load() != 0 {
			t.Fatalf("landscape: three %v, sheet %v, 相关推荐 asked %d, texts %q", e.threeShows(), e.a.sheet != nil, e.related[1].Load(), e.tt.Texts())
		}
	})
	t.Run("opened by the user", func(t *testing.T) {
		t.Parallel()
		e := newThreeColEnv(t, false, 1600, 900, portrait916, noFrameYet(1920, 1080))
		e.tt.Key(0, ui.KeyX)
		e.a.threeCol = true
		e.settle()
		if !e.leftOfPicture(t, "相关 v0") || !e.rightOfPicture(t, "评论 v0") {
			t.Fatalf("portrait: %q", e.tt.Texts())
		}
		e.next()
		if e.threeShows() || !e.tt.HasText("评论 v1") {
			t.Fatalf("landscape: three %v, texts %q", e.threeShows(), e.tt.Texts())
		}
	})
	t.Run("switched by the user", func(t *testing.T) {
		t.Parallel()
		e := newThreeColEnv(t, true, 1600, 900, portrait916, noFrameYet(1920, 1080))
		e.tt.Key(0, ui.KeyF)
		e.settle()
		e.tt.Key(0, ui.KeyF)
		e.settle()
		e.next()
		if e.threeShows() || !e.tt.HasText("评论 v1") {
			t.Fatalf("landscape: three %v, texts %q", e.threeShows(), e.tt.Texts())
		}
	})
}

// #1039: narrowing the window folds the three columns and the comments they
// opened; widening it again brings both back.
func TestThreeCol1039NarrowClosesCommentsItOpened(t *testing.T) {
	t.Parallel()
	e := newThreeColEnv(t, true, 1600, 900, portrait916)
	e.tt.SetSize(960, 720)
	e.settle()
	if e.threeShows() || e.a.sheet != nil {
		t.Fatalf("960×720: three %v, sheet %v", e.threeShows(), e.a.sheet != nil)
	}
	e.tt.SetSize(1600, 900)
	e.settle()
	if !e.leftOfPicture(t, "相关 v0") || !e.rightOfPicture(t, "评论 v0") {
		t.Fatalf("wide again: %q", e.tt.Texts())
	}
}
