package app

import (
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// Middle-button autoscroll over the video grids (#863) and the lists of the
// panels beside a video: comments, works, related videos, subtitles, danmaku
// (#1050). As browsers have it, a middle click on a grid drops an anchor
// there, and the grid scrolls toward the pointer, the faster the farther the
// pointer is from the anchor. A press of any button, Esc, another page,
// another panel tab or video, or the window going to the back ends it.
// Held down and dragged away from the anchor, the middle button's release
// ends it too.

const (
	autoScrollDead     = 10                    // DIPs about the anchor that scroll nothing
	autoScrollDrag     = 12                    // DIPs a held middle button moves for its release to end the mode
	autoScrollMaxSpeed = 4800                  // DIPs a second
	autoScrollMaxStep  = 50 * time.Millisecond // a late frame scrolls as far as one on time
	autoScrollAnchorR  = 15
)

type autoScrollPhase uint8

const (
	autoScrollOff  autoScrollPhase = iota
	autoScrollHeld                 // the middle press that started it is still down
	autoScrollOn                   // released by the anchor: on until the next press
)

// autoScroll is the mode, in the window's DIPs.
type autoScroll struct {
	phase   autoScrollPhase
	anchor  ui.Point
	dragged bool // held, the pointer went past autoScrollDrag
	target  *ui.ScrollState
	last    time.Time // the frame it last scrolled at
}

func (s *autoScroll) on() bool { return s.phase != autoScrollOff }

func (s *autoScroll) stop() { *s = autoScroll{} }

// press takes a press of button at a: any press ends the mode, and a middle
// press over a grid, under, starts it there.
func (s *autoScroll) press(button int, a ui.Point, under *ui.ScrollState) {
	if s.on() {
		s.stop()
		return
	}
	if button == 2 && under != nil {
		*s = autoScroll{phase: autoScrollHeld, anchor: a, target: under}
	}
}

// release takes the release of button at a: the middle button's, by the
// anchor, leaves the mode on; dragged away, or canceled, it ends it.
func (s *autoScroll) release(button int, a ui.Point, canceled bool) {
	if s.phase != autoScrollHeld || button != 2 {
		return
	}
	if canceled || s.dragged || s.far(a) {
		s.stop()
		return
	}
	s.phase = autoScrollOn
}

func (s *autoScroll) far(p ui.Point) bool {
	return math.Hypot(float64(p.X-s.anchor.X), float64(p.Y-s.anchor.Y)) > autoScrollDrag
}

// step moves the mode to the frame at now with the pointer at p, and returns
// how far the grid scrolls down meanwhile.
func (s *autoScroll) step(p ui.Point, now time.Time) float32 {
	if s.phase == autoScrollHeld && s.far(p) {
		s.dragged = true
	}
	dt := time.Duration(0)
	if !s.last.IsZero() {
		dt = max(0, min(now.Sub(s.last), autoScrollMaxStep))
	}
	s.last = now
	return autoScrollSpeed(p.Y-s.anchor.Y) * float32(dt.Seconds())
}

// autoScrollSpeed is how fast, in DIPs a second, the grid scrolls with the
// pointer d below the anchor (above it, negative, up): nothing within
// autoScrollDead, then faster and faster with the distance.
func autoScrollSpeed(d float32) float32 {
	e := float32(math.Abs(float64(d))) - autoScrollDead
	if e <= 0 {
		return 0
	}
	v := min(6*e+e*e/20, autoScrollMaxSpeed)
	if d < 0 {
		return -v
	}
	return v
}

// scrollables are the grids the pages built this pass (registerBackToTopList
// and registerBackToTopScroll) and the panels' lists (addList), which
// autoscroll moves. A List scrolls by a
// ScrollState tracking it, which the frame attaches after the pages built.
type scrollables struct {
	lists   []*ui.ListState
	scrolls []*ui.ScrollState
	targets []*ui.ScrollState // the last pass's: scrolls, then the tracks of shown
	shown   []*ui.ListState   // the lists built
	tracks  map[*ui.ListState]*listTrack
	spare   []*listTrack
	pass    uint64
}

type listTrack struct {
	ui.ScrollState
	pass uint64
}

func (s *scrollables) addList(l *ui.ListState) {
	if !slices.Contains(s.lists, l) {
		s.lists = append(s.lists, l)
	}
}

func (s *scrollables) addScroll(sc *ui.ScrollState) {
	if !slices.Contains(s.scrolls, sc) {
		s.scrolls = append(s.scrolls, sc)
	}
}

// under returns the grid at a in the last frame, the one built last where
// they overlap.
func (s *scrollables) under(c *ui.Context, a ui.Point) *ui.ScrollState {
	for i := len(s.targets) - 1; i >= 0; i-- {
		if t := s.targets[i]; t.Bounds(c).Contains(a.X, a.Y) {
			return t
		}
	}
	return nil
}

// track returns the ScrollState tracking l, built as e, and whether it starts
// afresh.
func (s *scrollables) track(l *ui.ListState, e ui.Element) (*listTrack, bool) {
	tr := s.tracks[l]
	switch {
	case tr != nil && e.Bounds() != (ui.Rect{}):
		return tr, false
	case tr == nil:
		if n := len(s.spare); n > 0 {
			tr, s.spare = s.spare[n-1], s.spare[:n-1]
		} else {
			tr = new(listTrack)
		}
		if s.tracks == nil {
			s.tracks = map[*ui.ListState]*listTrack{}
		}
		s.tracks[l] = tr
	}
	// A list built anew (empty Bounds) shows from 0 until it lays its place
	// out: a track left elsewhere would move it there.
	tr.X, tr.Y = 0, 0
	return tr, true
}

// autoScrollInput takes the window's input, as root observes it, for the
// mode.
func (a *app) autoScrollInput(c *ui.Context, ev ui.InputEvent) {
	at := ui.Point{X: ev.X, Y: ev.Y}
	switch ev.Kind {
	case ui.InputPointerDown:
		a.autoScroll.press(ev.Button, at, a.scrollables.under(c, at))
	case ui.InputPointerUp:
		a.autoScroll.release(ev.Button, at, ev.Canceled)
	case ui.InputKeyDown:
		if ev.Key == ui.KeyEscape {
			a.autoScroll.stop()
		}
	}
}

// autoScrollFrame runs the mode in a pass, after the pages built their grids:
// it tracks the lists, scrolls the grid, and shows the anchor over root.
func (a *app) autoScrollFrame(c *ui.Context, root ui.Element) {
	sc, as := &a.scrollables, &a.autoScroll
	sc.pass++
	sc.targets, sc.shown = append(sc.targets[:0], sc.scrolls...), sc.shown[:0]
	for _, l := range sc.lists {
		e := c.Resolve(l.Handle)
		if !e.Valid() {
			continue
		}
		tr, fresh := sc.track(l, e)
		if fresh && as.target == &tr.ScrollState {
			as.stop()
		}
		tr.pass = sc.pass
		sc.targets, sc.shown = append(sc.targets, &tr.ScrollState), append(sc.shown, l)
	}
	for l, tr := range sc.tracks {
		if tr.pass != sc.pass {
			delete(sc.tracks, l)
			sc.spare = append(sc.spare, tr)
		}
	}
	if as.on() && (!c.WindowActive() || !slices.Contains(sc.targets, as.target)) {
		as.stop()
	}
	px, py, _ := root.PointerPosition()
	if as.on() {
		t := as.target
		t.Y = max(0, min(t.Y+as.step(ui.Point{X: px, Y: py}, c.Now()), t.MaxY))
		c.AnimationFrame()
	}
	// Attached after the scroll, the list takes the new place in this pass.
	for i, l := range sc.shown {
		c.Resolve(l.Handle).TrackScroll(sc.targets[len(sc.scrolls)+i])
	}
	sc.lists, sc.scrolls = sc.lists[:0], sc.scrolls[:0]
	if as.on() {
		autoScrollAnchor(c, as.anchor, autoScrollSpeed(py-as.anchor.Y))
	}
}

// autoScrollAnchor draws the anchor at a, a dot between arrows up and down,
// the one the grid scrolls toward at speed in the accent, over a layer that
// takes the pointer from what is under it while the mode is on.
func autoScrollAnchor(c *ui.Context, a ui.Point, speed float32) {
	up, down := pal.strong, pal.strong
	switch {
	case speed < 0:
		up = pal.accent
	case speed > 0:
		down = pal.accent
	}
	ui.Box(c.Key("autoscroll")).Absolute().Top(0).Left(0).Right(0).Bottom(0).ZIndex(90).
		Cursor(ui.CursorResizeNS).
		HandleInput(func(ev ui.InputEvent) bool {
			return ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputPointerUp || ev.Kind == ui.InputPointerMove
		}).
		Children(func() {
			d := float32(2 * autoScrollAnchorR)
			ui.Box(c.Key("autoscroll-anchor")).Absolute().Left(a.X-autoScrollAnchorR).Top(a.Y-autoScrollAnchorR).Size(d, d).
				Radius(autoScrollAnchorR).Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 4, 12, -2, pal.dockShadow).
				Draw(func(p *ui.Painter, r ui.Rect) {
					cx, cy := r.X+r.W/2, r.Y+r.H/2
					var dot, n, s ui.Path
					p.FillPath(dot.Circle(cx, cy, 2.5), pal.strong)
					p.FillPath(n.MoveTo(cx, r.Y+5).LineTo(cx+4.5, r.Y+10).LineTo(cx-4.5, r.Y+10).Close(), up)
					p.FillPath(s.MoveTo(cx, r.Y+r.H-5).LineTo(cx+4.5, r.Y+r.H-10).LineTo(cx-4.5, r.Y+r.H-10).Close(), down)
				})
		})
}
