package app

import (
	"image"
	"time"

	"douyin/internal/media"
	"github.com/egoist/mygo/ui"
)

// Scan from each edge against its own background color. A logo can occupy
// up to an eighth of a line. Two consecutive changed lines end a bar.
func detectContentBounds(img *image.RGBA) image.Rectangle {
	r := img.Bounds()
	w, h := r.Dx(), r.Dy()
	if min(w, h) < 24 {
		return r
	}
	bar := func(vertical, reverse bool) int {
		depth, span := h, w
		if vertical {
			depth, span = w, h
		}
		pixel := func(d, s int) int {
			if reverse {
				d = depth - 1 - d
			}
			if vertical {
				d, s = s, d
			}
			return d*img.Stride + s*4
		}
		base := pixel(0, span/2)
		step, across := (depth+255)/256, (span+95)/96
		changed := false
		for d := 0; d < depth; d += step {
			different := 0
			for s := 0; s < span; s += across {
				i := pixel(d, s)
				for k := range 3 {
					delta := int(img.Pix[i+k]) - int(img.Pix[base+k])
					if delta < -16 || delta > 16 {
						different++
						break
					}
				}
			}
			active := different*across*8 > span
			if changed && active {
				if d-step < max(2, depth/50) {
					return 0
				}
				return d - step
			}
			changed = active
		}
		return 0
	}
	box := r
	box.Min.X += bar(true, false)
	box.Max.X -= bar(true, true)
	box.Min.Y += bar(false, false)
	box.Max.Y -= bar(false, true)
	if box.Dx()*4 < w || box.Dy()*4 < h || box.Dx()*box.Dy()*8 < w*h {
		return r
	}
	return box
}

type dyCropState struct {
	player                   videoPlayer
	next                     time.Time
	pending                  <-chan *image.RGBA
	frame, active, candidate image.Rectangle
}

func (s *dyCropState) observe(img *image.RGBA) {
	if img == nil || img.Bounds().Empty() {
		return
	}
	if img.Bounds() != s.frame {
		s.frame, s.active, s.candidate = img.Bounds(), img.Bounds(), image.Rectangle{}
	}
	box := detectContentBounds(img)
	near := func(b image.Rectangle) bool {
		margin := max(1, min(s.frame.Dx(), s.frame.Dy())/64)
		return !b.Empty() && box.In(b.Inset(-margin)) && b.In(box.Inset(-margin))
	}
	switch {
	case near(s.active):
		s.candidate = image.Rectangle{}
	case near(s.candidate):
		s.active, s.candidate = box, image.Rectangle{}
	default:
		s.candidate = box
	}
}

func (s *dyCropState) sample(c *ui.Context, vp videoPlayer) bool {
	if s.pending != nil {
		select {
		case img := <-s.pending:
			s.pending = nil
			s.observe(img)
		default:
			c.After(50 * time.Millisecond)
			return true
		}
	}
	if c.Now().Before(s.next) {
		c.After(s.next.Sub(c.Now()))
		return true
	}
	s.next = c.Now().Add(1200 * time.Millisecond)
	p, ok := vp.(*streamPlayer)
	if !ok {
		return false
	}
	if src, ok := p.engine.(*media.SourcePlayer); ok {
		s.observe(src.CurrentImage())
		c.After(s.next.Sub(c.Now()))
		return true
	}
	reader, ok := any(p.live).(interface{ SampleFrame() *image.RGBA })
	if !ok || p.live == nil {
		return false
	}
	// Switching players or leaving smart mode discards this channel. A late
	// AVPlayer sample can neither block nor alter the next video's framing.
	result := make(chan *image.RGBA, 1)
	s.pending = result
	go func() { result <- reader.SampleFrame() }()
	c.After(50 * time.Millisecond)
	return true
}

func (a *app) renderSmartCrop(c *ui.Context, vp videoPlayer, viewport ui.Element, radius float32) bool {
	st := a.dyZoom()
	s := st.crop
	if s.player != vp {
		*s = dyCropState{player: vp}
	}
	if !s.sample(c, vp) {
		a.resetVideoZoom()
		a.toast = tl("当前播放器不支持智能去黑边，请手动缩放")
		return false
	}
	st.zoom, st.panX, st.panY = 1, 0, 0
	if s.active == s.frame || !viewport.Valid() {
		return false
	}
	stage := viewport.LayoutBounds()
	w, h := vp.Size()
	if min(stage.W, stage.H) <= 0 || min(w, h) <= 0 {
		return false
	}
	box, size := s.active.Sub(s.frame.Min), s.frame.Size()
	o := a.videoRotation.of(vp) // the box as the picture shows: mirrored, then turned
	if o.flipH {
		box = image.Rect(size.X-box.Max.X, box.Min.Y, size.X-box.Min.X, box.Max.Y)
	}
	if o.flipV {
		box = image.Rect(box.Min.X, size.Y-box.Max.Y, box.Max.X, size.Y-box.Min.Y)
	}
	for range o.turns {
		box = image.Rect(size.Y-box.Max.Y, box.Min.X, size.Y-box.Min.Y, box.Max.X)
		size.X, size.Y = size.Y, size.X
		w, h = h, w
	}
	// Fit the content, then clip the full-size video to it. Even when one
	// dimension has spare room, encoded gray margins must stay invisible.
	fw, fh := float32(w), float32(h)
	sx, sy := fw/float32(size.X), fh/float32(size.Y)
	cw, ch := float32(box.Dx())*sx, float32(box.Dy())*sy
	scale := min(stage.W/cw, stage.H/ch)
	left, top := float32(box.Min.X)*sx, float32(box.Min.Y)*sy
	st.zoom = scale / min(stage.W/fw, stage.H/fh)
	st.panX, st.panY = ((fw-cw)/2-left)*scale, ((fh-ch)/2-top)*scale
	clip := ui.Box(c.Key("dy-crop")).Absolute().Clip().PassThrough().
		Left((stage.W-cw*scale)/2).Top((stage.H-ch*scale)/2).Size(cw*scale, ch*scale)
	clip.Children(func() {
		a.mainVideo.videoFit(c, vp, ui.Contain, clip, radius).Fit(ui.Contain).
			Absolute().Left(-left*scale).Top(-top*scale).Size(fw*scale, fh*scale)
	})
	return true
}
