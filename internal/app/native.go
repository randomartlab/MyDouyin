package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"time"
)

// Each window owns one presentation slot. A frame hides its old picture first;
// only an element actually painted in this frame can show it again.
type nativeSurface struct {
	window            *mygo.Window
	player            *streamPlayer
	prevWindow        *mygo.Window
	prevPlayer        *streamPlayer
	element, viewport ui.Element
	cover             bool
	rotation          *videoRotation
	unrotatedCapture  bool
	// off keeps the picture out of this frame: it sits above the window's
	// web views, and one showing in a dialog (Douyin's verification) would
	// show the video in its place.
	off               bool
	radius            float32
	root, frame, clip ui.Rect // last painted geometry, valid outside the build pass
	// Deferred teardown/hide of a previously visible native layer on the same
	// window: Metal (presentsWithTransaction=false) paints an opaque cover/slide
	// over the transparent stage hole first, then Core Animation removes/hides
	// the old AVPlayerLayer on the next frame so the window background never
	// flashes through (#558).
	retiring     *streamPlayer
	retireFrames int
	hidingWin    *mygo.Window
	hidingPlayer *streamPlayer
	hideFrames   int
	// wheel, if set, sees the wheel over the background before the
	// background swallows it: the window's Ctrl + wheel zoom (#965).
	wheel func(ui.InputEvent) bool
}

func (s *nativeSurface) closeRetiring() {
	if s.retiring != nil {
		p := s.retiring
		s.retiring, s.retireFrames = nil, 0
		p.Close()
	}
}

func (s *nativeSurface) flushHiding() {
	if s.hidingPlayer != nil {
		if s.hidingWin != nil && s.hidingPlayer.layer != nil && s.hidingPlayer != s.player {
			s.hidingPlayer.layer.Hide(s.hidingWin.NativeHandle())
		}
		s.hidingWin, s.hidingPlayer, s.hideFrames = nil, nil, 0
	}
}

// retire takes ownership of closing a currently visible native player after
// the next UI frame has covered its transparent stage hole. Audio and playback
// stop immediately so AVPlayerLayer stays frozen on its last frame with no
// sound bleed or resource accumulation across rapid swipes (#558).
func (s *nativeSurface) retire(p *streamPlayer) bool {
	if p == nil || !p.native || p.layer == nil || s.window == nil {
		return false
	}
	if s.player != p && s.prevPlayer != p {
		return false
	}
	if !p.layer.VisibleIn(s.window.NativeHandle()) {
		return false
	}
	return s.retireVisible(p)
}

func (s *nativeSurface) retireVisible(p *streamPlayer) bool {
	p.Pause()
	if p.live != nil {
		p.live.SetMuted(true)
		p.live.Pause()
	}
	if s.retiring != p {
		s.closeRetiring()
	}
	if s.hidingPlayer == p {
		s.hidingWin, s.hidingPlayer, s.hideFrames = nil, nil, 0
	}
	if s.player == p {
		s.player = nil
	}
	if s.prevPlayer == p {
		s.prevWindow, s.prevPlayer = nil, nil
	}
	s.retiring = p
	s.retireFrames = 2
	return true
}

func (s *nativeSurface) hide() {
	if s.window != nil && s.player != nil && s.player.layer != nil {
		s.player.layer.Hide(s.window.NativeHandle())
	}
	if s.prevWindow != nil && s.prevPlayer != nil && s.prevPlayer.layer != nil {
		s.prevPlayer.layer.Hide(s.prevWindow.NativeHandle())
	}
	s.prevWindow, s.prevPlayer = nil, nil
	s.closeRetiring()
	s.flushHiding()
}

func (s *nativeSurface) begin(w *mygo.Window) {
	if s.player != nil {
		s.prevWindow, s.prevPlayer = s.window, s.player
	}
	s.window, s.player, s.element, s.viewport = w, nil, ui.Element{}, ui.Element{}
}

// end hides the previous frame's video layer only if this frame did not
// keep presenting the same player in the same window, avoiding per-frame
// hide/unhide churn on AVPlayerLayer. On same-window transitions (when !s.off),
// hide and retired-player close wait one presented frame so Metal covers the
// transparent hole before Core Animation removes the layer (#558).
func (s *nativeSurface) end() {
	if s.off {
		if s.prevWindow != nil && s.prevPlayer != nil && s.prevPlayer.layer != nil {
			s.prevPlayer.layer.Hide(s.prevWindow.NativeHandle())
		}
		s.prevWindow, s.prevPlayer = nil, nil
		s.closeRetiring()
		s.flushHiding()
		return
	}
	if s.hidingPlayer != nil && s.hidingPlayer == s.player && s.hidingWin == s.window {
		s.hidingWin, s.hidingPlayer, s.hideFrames = nil, nil, 0
	}
	if s.prevWindow != nil && s.prevPlayer != nil && s.prevPlayer.layer != nil {
		if s.player != s.prevPlayer || s.window != s.prevWindow {
			if s.window != s.prevWindow {
				s.prevPlayer.layer.Hide(s.prevWindow.NativeHandle())
			} else {
				if s.hidingPlayer != s.prevPlayer {
					s.flushHiding()
				}
				s.hidingWin, s.hidingPlayer, s.hideFrames = s.prevWindow, s.prevPlayer, 2
			}
		}
	}
	s.prevWindow, s.prevPlayer = nil, nil
	if s.retiring != nil {
		s.retireFrames--
		if s.retireFrames <= 0 {
			s.closeRetiring()
		}
	}
	if s.hidingPlayer != nil {
		s.hideFrames--
		if s.hideFrames <= 0 {
			s.flushHiding()
		}
	}
}

func nativePlayer(p videoPlayer) bool {
	s, ok := p.(*streamPlayer)
	return ok && s.native && !s.closed
}

func nativeVideoReady(p videoPlayer) bool {
	return nativePlayer(p) && videoPictureReady(p)
}

func videoPictureReady(p videoPlayer) bool {
	if s, ok := p.(*streamPlayer); ok {
		if s.engine != nil {
			return s.engine.Ready()
		}
		if s.native {
			return s.layer != nil && !s.layer.Hidden() && s.layer.Ready()
		}
		return s.bitmap != nil
	}
	if r, ok := p.(interface{ PictureReady() bool }); ok { // a player that tells
		return r.PictureReady()
	}
	return p != nil
}

type nativeFitLayer interface {
	PlaceInFit(window uintptr, picture, clip ui.Rect, fit ui.Fit, radius float32, turns int, mirrored bool) error
}

func (s *nativeSurface) video(c *ui.Context, p videoPlayer, cover bool, viewport ui.Element, radius float32) ui.Element {
	return s.videoFit(c, p, onOff(cover, ui.Cover, ui.Contain), viewport, radius)
}

func (s *nativeSurface) videoFit(c *ui.Context, p videoPlayer, fit ui.Fit, viewport ui.Element, radius float32) ui.Element {
	var o orientation
	if s.rotation != nil && !s.unrotatedCapture {
		o = s.rotation.of(p)
	}
	cover := fit == ui.Cover
	stream, ok := p.(*streamPlayer)
	if !ok || !stream.native || s.window == nil {
		return orientedVideo(c, p, o, fit)
	}
	if s.off {
		return ui.Box(c)
	}
	stream.enableNative()
	if stream.layer == nil {
		return orientedVideo(c, p, o, fit)
	}
	stream.update()
	s.player, s.cover, s.viewport, s.radius = stream, cover, viewport, radius
	box := ui.Box(c)
	s.element = box
	window, layer := s.window, stream.layer
	zoom := c.Zoom()
	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		// Playback can end or switch after this element is built, before it paints.
		if s.player != stream || s.window != window || stream.layer != layer {
			return
		}
		clip := videoIntersection(r, painter.Visible())
		if viewport.Valid() {
			if vb := viewport.Bounds(); vb.W > 0 && vb.H > 0 {
				clip = videoIntersection(clip, vb)
			}
		}
		if clip.W <= 0 || clip.H <= 0 {
			return
		}
		// MyGo paints in zoomed content coordinates; the native layer uses window points.
		toWindow := func(rect ui.Rect) ui.Rect {
			return ui.Rect{X: rect.X * zoom, Y: rect.Y * zoom, W: rect.W * zoom, H: rect.H * zoom}
		}
		var err error
		turns, mirrored := o.layer()
		if fl, ok := any(layer).(nativeFitLayer); ok {
			err = fl.PlaceInFit(window.NativeHandle(), toWindow(r), toWindow(clip), fit, radius*zoom, turns, mirrored)
		} else {
			err = layer.PlaceIn(window.NativeHandle(), toWindow(r), toWindow(clip), cover, radius*zoom, turns)
		}
		if err != nil {
			stream.fallback(err)
			s.player = nil
			window.Invalidate()
			return
		}
		s.frame, s.clip = r, clip
		stream.bitmap = nil
	})
	// AVPlayerLayer advances independently. UI wakes for seeking/readiness, the
	// progress clock, or real danmaku; it no longer redraws every decoded frame.
	delay := 500 * time.Millisecond
	if !videoPictureReady(stream) {
		delay = 16 * time.Millisecond
	} else if stream.live.Seeking() || stream.Playing() && stream.live.UntilEnd() < time.Second {
		delay = 30 * time.Millisecond
	}
	c.After(delay)
	return box
}

func videoIntersection(a, b ui.Rect) ui.Rect {
	x, y := max(a.X, b.X), max(a.Y, b.Y)
	return ui.Rect{X: x, Y: y, W: max(0, min(a.X+a.W, b.X+b.W)-x), H: max(0, min(a.Y+a.H, b.Y+b.H)-y)}
}

func (s *nativeSurface) bounds() (ui.Rect, ui.Rect) {
	frame := s.element.Bounds()
	clip := videoIntersection(frame, s.root)
	if s.viewport.Valid() {
		clip = videoIntersection(clip, s.viewport.Bounds())
	}
	return frame, clip
}

// Paint after the hidden web view's hole, before controls. Everything outside
// the video stays opaque, including rounded corners: login/write pages cannot
// show through a transparent parent, and scroll clipping stays aligned on resize.
func (s *nativeSurface) background(c *ui.Context, color ui.Color) {
	ui.Box(c.Key("video-bg")).Absolute().Top(0).Left(0).Right(0).Bottom(0).ZIndex(-1).HandleInput(func(ev ui.InputEvent) bool {
		if s.wheel != nil && s.wheel(ev) {
			return true
		}
		return ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputPointerUp || ev.Kind == ui.InputScroll
	}).Draw(func(p *ui.Painter, r ui.Rect) {
		s.root = r
		if s.retiring != nil || s.hidingPlayer != nil {
			p.After(16 * time.Millisecond)
		}
		if s.player == nil || s.player.layer == nil {
			p.Fill(r, color, 0)
			return
		}
		frame, clip := s.bounds()
		s.frame, s.clip = frame, clip
		if clip.W <= 0 || clip.H <= 0 {
			p.Fill(r, color, 0)
			return
		}
		p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: clip.Y - r.Y}, color, 0)
		p.Fill(ui.Rect{X: r.X, Y: clip.Y + clip.H, W: r.W, H: r.Y + r.H - clip.Y - clip.H}, color, 0)
		p.Fill(ui.Rect{X: r.X, Y: clip.Y, W: clip.X - r.X, H: clip.H}, color, 0)
		p.Fill(ui.Rect{X: clip.X + clip.W, Y: clip.Y, W: r.X + r.W - clip.X - clip.W, H: clip.H}, color, 0)
		cornerBox := frame
		if s.viewport.Valid() && frame.X < clip.X && frame.Y < clip.Y && frame.X+frame.W > clip.X+clip.W && frame.Y+frame.H > clip.Y+clip.H {
			cornerBox = clip
		}
		radius := min(s.radius, cornerBox.W/2, cornerBox.H/2)
		if radius <= 0 {
			return
		}
		p.Clip(clip, 0, func() {
			for _, corner := range [][4]float32{{cornerBox.X, cornerBox.Y, 1, 1}, {cornerBox.X + cornerBox.W, cornerBox.Y, -1, 1}, {cornerBox.X, cornerBox.Y + cornerBox.H, 1, -1}, {cornerBox.X + cornerBox.W, cornerBox.Y + cornerBox.H, -1, -1}} {
				x, y, sx, sy := corner[0], corner[1], corner[2], corner[3]
				var path ui.Path
				path.MoveTo(x, y).LineTo(x+sx*radius, y).CubeTo(x+sx*radius*0.447715, y, x, y+sy*radius*0.447715, x, y+sy*radius).Close()
				p.FillPath(&path, color)
			}
		})
	})
}
