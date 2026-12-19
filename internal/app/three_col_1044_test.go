package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// newThreeColGridEnv is newThreeColEnv's videos as a grid of covers, the
// first of them clicked and playing.
func newThreeColGridEnv(t *testing.T, on bool) *threeColEnv {
	t.Helper()
	e := newThreeColEnv(t, on, 1600, 900, portrait916, portrait916)
	p := e.a.cur()
	p.title, p.grid, p.playing = "精选", true, true
	e.settle()
	return e
}

func (e *threeColEnv) escape() {
	e.tt.Key(0, ui.KeyEscape)
	e.settle()
}

// backOnGrid reports whether the page shows its covers again, nothing at
// the side.
func (e *threeColEnv) backOnGrid() bool {
	return !e.a.cur().playing && e.a.sheet == nil && !e.threeShows()
}

// #1044: three columns playing a video picked from a grid, Esc goes back to
// the grid rather than closing the comments they open again at once.
func TestThreeCol1044EscapeGoesBackToGrid(t *testing.T) {
	t.Parallel()
	e := newThreeColGridEnv(t, true)
	if !e.leftOfPicture(t, "相关 v0") || !e.rightOfPicture(t, "评论 v0") {
		t.Fatalf("no three columns: %q", e.tt.Texts())
	}
	e.escape()
	if !e.backOnGrid() {
		t.Fatalf("Esc: playing %v, sheet %v, three %v", e.a.cur().playing, e.a.sheet != nil, e.threeShows())
	}
}

// #1044: TA的作品 at the right, Esc goes back to 评论 first, the video
// playing on; Esc again goes back to the grid.
func TestThreeCol1044EscapeFromAuthorWorks(t *testing.T) {
	t.Parallel()
	e := newThreeColGridEnv(t, true)
	e.tt.Key(0, ui.KeyF)
	e.settle()
	if !e.rightOfPicture(t, "作品 v0") {
		t.Fatalf("F: no TA的作品: %q", e.tt.Texts())
	}
	e.escape()
	if !e.a.cur().playing || !e.rightOfPicture(t, "评论 v0") || !e.leftOfPicture(t, "相关 v0") {
		t.Fatalf("Esc on TA的作品: playing %v, texts %q", e.a.cur().playing, e.tt.Texts())
	}
	e.escape()
	if !e.backOnGrid() {
		t.Fatalf("Esc on 评论: playing %v, sheet %v, three %v", e.a.cur().playing, e.a.sheet != nil, e.threeShows())
	}
}

// #1044: three columns off, Esc closes the comments X opened, the video
// playing on, and goes back to the grid the next time, as before.
func TestThreeCol1044EscapeWithoutThreeColumns(t *testing.T) {
	t.Parallel()
	e := newThreeColGridEnv(t, false)
	e.tt.Key(0, ui.KeyX)
	e.settle()
	if !e.tt.HasText("评论 v0") || e.threeShows() {
		t.Fatalf("X: three %v, texts %q", e.threeShows(), e.tt.Texts())
	}
	e.escape()
	if !e.a.cur().playing || e.a.sheet != nil {
		t.Fatalf("Esc: playing %v, sheet %v", e.a.cur().playing, e.a.sheet != nil)
	}
	e.escape()
	if !e.backOnGrid() {
		t.Fatalf("Esc again: playing %v, sheet %v", e.a.cur().playing, e.a.sheet != nil)
	}
}
