package app

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

type rotationTarget struct {
	item any
	part int
}

// orientation is how a picture shows: mirrored by flipH and flipV, then
// turned turns quarters clockwise. Mirroring follows the screen, as
// dy_cover_preview's does: turned a quarter, a horizontal flip still flips
// the picture side to side as it shows (#917, #923).
type orientation struct {
	turns        int
	flipH, flipV bool
}

// turn turns the picture q quarters clockwise, counterclockwise for q < 0.
func (o *orientation) turn(q int) { o.turns = ((o.turns+q)%4 + 4) % 4 }

// mirror flips the picture as it shows, side to side (horizontal) or top
// to bottom. Turned a quarter, the picture's own axes have swapped on
// screen.
func (o *orientation) mirror(horizontal bool) {
	if horizontal == (o.turns%2 == 0) {
		o.flipH = !o.flipH
	} else {
		o.flipV = !o.flipV
	}
}

func (o *orientation) reset() { *o = orientation{} }

// orient mirrors, then turns, el as o shows it.
func (o orientation) orient(el ui.Element) ui.Element {
	if o.flipH || o.flipV {
		el = el.Scale(onOff[float32](o.flipH, -1, 1), onOff[float32](o.flipV, -1, 1))
	}
	if o.turns != 0 {
		el = el.Rotate(float32(o.turns * 90))
	}
	return el
}

// layer is o as a native video layer takes it: mirrored side to side or
// not, then turned. Mirrored top to bottom is mirrored side to side and
// turned half round; mirrored both ways, turned half round alone.
func (o orientation) layer() (turns int, mirrored bool) {
	if o.flipV {
		return (o.turns + 2) % 4, !o.flipH
	}
	return o.turns, o.flipH
}

// orientChoices are 镜像与旋转's choices, for the cover preview (#917) and
// the stage's video (#923).
var orientChoices = []struct {
	label string
	do    func(o *orientation)
}{
	{"顺时针旋转 90°", func(o *orientation) { o.turn(1) }},
	{"逆时针旋转 90°", func(o *orientation) { o.turn(-1) }},
	{"旋转 180°", func(o *orientation) { o.turn(2) }},
	{"水平镜像翻转", func(o *orientation) { o.mirror(true) }},
	{"垂直镜像翻转", func(o *orientation) { o.mirror(false) }},
	{"恢复默认方向", (*orientation).reset},
}

// videoRotation is how the stage's video shows (#164, #923). A video it
// switches to shows upright and unmirrored, unless keep locks the
// orientation, mirroring included.
type videoRotation struct {
	target rotationTarget
	player videoPlayer
	orientation
	keep       bool
	pressSince time.Time
	pressFired bool
}

func (r *videoRotation) show(target rotationTarget, player videoPlayer) {
	if target != r.target || player != r.player {
		r.pressSince = time.Time{}
		r.pressFired = false
	}
	if target != r.target && !r.keep {
		r.reset()
	}
	r.target, r.player = target, player
}

// change does do to the orientation of the video showing, if one is.
func (r *videoRotation) change(do func(o *orientation)) {
	if r.player != nil {
		do(&r.orientation)
	}
}

// of is how p shows: upright and unmirrored unless it is the stage's.
func (r *videoRotation) of(p videoPlayer) orientation {
	if p != nil && p == r.player {
		return r.orientation
	}
	return orientation{}
}

func (a *app) rotationVideo() (rotationTarget, videoPlayer) {
	switch {
	case a.hgPlaying() && a.hg.player != nil:
		p := a.hg.player
		vp := p.pl.vp
		if a.pipOn {
			vp = nil
		}
		return rotationTarget{p, p.epIdx}, vp
	case a.biliPlaying() && a.bili.player != nil:
		p := a.bili.player
		vp := p.pl.vp
		if a.pipOn { // 小窗 plays it: no button over 小窗播放中 (#297)
			vp = nil
		}
		if p.pgc != nil {
			return rotationTarget{p, p.pgcEpIdx}, vp
		}
		return rotationTarget{p, p.partIdx}, vp
	case a.biliLivePlaying() && a.bili.live != nil:
		p := a.bili.live
		if a.pipOn {
			return rotationTarget{p, 0}, nil
		}
		return rotationTarget{p, 0}, p.pl.vp
	case a.ytPlaying() && a.yt.player != nil:
		p := a.yt.player
		return rotationTarget{p, 0}, p.pl.vp
	case a.rrPlaying() && a.rr.player != nil:
		p := a.rr.player
		return rotationTarget{p, p.epIdx}, p.pl.vp
	case (a.tvPlaying() || a.tvLivePlaying()) && a.tv.player != nil:
		p := a.tv.player
		return rotationTarget{p, p.epIdx}, p.pl.vp
	case a.pluginPlaying():
		if p := a.activePlugin(); p != nil && p.player != nil {
			pl := p.player
			if pl.isAudioStage() {
				return rotationTarget{}, nil
			}
			return rotationTarget{pl, pl.epIdx}, pl.pl.vp
		}
	}
	if s := a.shownVideo(); s != nil && !s.v.IsAlbum() {
		if a.listen || a.pipOn {
			return rotationTarget{s, 0}, nil
		}
		return rotationTarget{s, 0}, s.vp
	}
	return rotationTarget{}, nil
}

func rotatedVideoSize[T int | float32](w, h T, turns int) (T, T) {
	if turns%2 != 0 {
		return h, w
	}
	return w, h
}

func orientedVideo(c *ui.Context, player videoPlayer, o orientation, fit ui.Fit) ui.Element {
	if o.turns%2 == 0 {
		return o.orient(video(c, player).Fit(fit))
	}
	stage := ui.Box(c.Key("rotated-video")).Clip()
	last := stage.LayoutBounds()
	stage.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W != last.W || r.H != last.H {
			p.After(0)
		}
	})
	stage.Children(func() {
		w, h := rotatedVideoSize(last.W, last.H, o.turns)
		o.orient(video(c, player).Absolute().Left((last.W-w)/2).Top((last.H-h)/2).Size(w, h).Fit(fit))
	})
	return stage
}

const (
	rotationVODBottom  float32 = 64
	rotationButtonSize         = 32
	rotationHoldDelay          = 500 * time.Millisecond
)

var iconRotateVideo = strokeIcon(`<rect x="4" y="8" width="12" height="12" rx="2"/><path d="M10 4h5a5 5 0 0 1 5 5v3m-3-3 3 3 3-3"/>`)
var iconRotationLock = strokeIcon(`<path d="M16 10a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h3M10 4h5a5 5 0 0 1 5 5v3m-3-3 3 3 3-3"/><rect x="12" y="17" width="9" height="5" rx="1"/><path d="M14 17v-1a2.5 2.5 0 0 1 5 0v1"/>`)

func (a *app) canShowRotateButton() bool {
	return a.videoRotation.target.item != nil && !a.pipOn && !a.listen
}

func (a *app) rotateVideoButton(c *ui.Context) {
	r := &a.videoRotation
	if !a.canShowRotateButton() {
		r.pressSince = time.Time{}
		r.pressFired = false
		return
	}
	disabled := r.player == nil
	color := onOff(r.keep, vid.accent, white)
	if disabled {
		color = vid.faint
	}
	turns, mirrored := r.layer()
	tip := fmt.Sprintf(onOff(r.keep, "旋转画面 · %d°（已锁定，长按解锁）", "旋转画面 · %d°（长按锁定角度）"), turns*90)
	if mirrored {
		tip += " · 已镜像"
	}
	b := iconButton(c.Key("rotate-video"), onOff(r.keep, iconRotationLock, iconRotateVideo), rotationButtonSize-16, color, "旋转画面").
		Tooltip(tl(tip + " · 右键：镜像与旋转"))
	if disabled {
		b.Disabled(true)
		r.pressSince = time.Time{}
		r.pressFired = false
		return
	}
	b.ContextMenu(func(m *ui.Menu) { // 镜像与旋转, the bar left as it was (#923)
		for _, o := range orientChoices {
			if m.Item(tl(o.label)).Chosen() {
				r.change(o.do)
			}
		}
		m.Separator()
		if m.Item(tl("锁定方向")).Checked(r.keep).Chosen() {
			r.keep = !r.keep
		}
	})
	clicked := b.Clicked()
	btn, down := b.PressedButton()
	primaryDown := down && btn == 0
	if b.Pressed() {
		if r.pressSince.IsZero() {
			r.pressSince = c.Now()
		}
		if !r.pressFired {
			remaining := rotationHoldDelay - c.Now().Sub(r.pressSince)
			if remaining > 0 {
				c.After(remaining)
			} else {
				r.keep = !r.keep
				r.pressFired = true
				c.After(0)
			}
		}
		return
	}
	if primaryDown {
		r.pressSince = time.Time{}
		return
	}
	if clicked && !r.pressFired {
		r.change(func(o *orientation) { o.turn(1) })
	}
	r.pressSince = time.Time{}
	r.pressFired = false
}
