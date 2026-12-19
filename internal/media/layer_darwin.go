//go:build darwin && !ios

package media

import (
	"errors"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo/ui"
)

// Layer displays a Live directly with AVPlayerLayer. All its methods run on
// the main thread, and Close must run before its host window is destroyed.
type Layer struct {
	layer, view, mask, surface objc.ID
	window                     uintptr
	frame                      [8]float64
	fit                        ui.Fit
	hidden, masked             bool
	radius                     float32
	turns                      int
	mirrored                   bool
	gravities                  [3]objc.ID
}

type layerRect struct {
	_          structs.HostLayout
	X, Y, W, H float64
}

type layerPoint struct {
	_    structs.HostLayout
	X, Y float64
}

type layerAffine struct {
	_                  structs.HostLayout
	A, B, C, D, TX, TY float64
}

// NewLayer switches the stream from pixel output to native presentation.
func (l *Live) NewLayer() (*Layer, error) {
	defer autorelease()()
	if !objc.Send[bool](objc.ID(objc.GetClass("NSThread")), sel("isMainThread")) {
		return nil, errors.New("media: create the video layer on the main thread")
	}
	handle, err := purego.Dlopen("/System/Library/Frameworks/AVFoundation.framework/AVFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, err
	}
	defer purego.Dlclose(handle)
	var gravities [3]objc.ID
	var copyPointer func(*objc.ID, uintptr, uintptr) uintptr
	purego.RegisterLibFunc(&copyPointer, purego.RTLD_DEFAULT, "memcpy")
	for i, name := range []string{"AVLayerVideoGravityResizeAspect", "AVLayerVideoGravityResizeAspectFill", "AVLayerVideoGravityResize"} {
		address, err := purego.Dlsym(handle, name)
		if err != nil {
			return nil, err
		}
		copyPointer(&gravities[i], address, unsafe.Sizeof(gravities[i]))
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, errors.New("media: stream already closed")
	}
	layer := objc.ID(objc.GetClass("AVPlayerLayer")).Send(sel("playerLayerWithPlayer:"), l.player)
	if layer == 0 {
		return nil, errors.New("media: cannot create AVPlayerLayer")
	}
	layer.Send(sel("retain"))
	layer.Send(sel("setZPosition:"), float64(-1))
	layer.Send(sel("setMasksToBounds:"), true)
	// PlaceIn attaches the mask only while a viewport crops the picture: a
	// mask renders the layer offscreen, which keeps HDR video from reaching
	// the display directly.
	mask := objc.ID(objc.GetClass("CALayer")).Send(sel("new"))
	mask.Send(sel("setBackgroundColor:"), objc.ID(objc.GetClass("NSColor")).Send(sel("whiteColor")).Send(sel("CGColor")))
	layer.Send(sel("setBackgroundColor:"), objc.ID(objc.GetClass("NSColor")).Send(sel("blackColor")).Send(sel("CGColor")))
	if high := dynamicRangeHigh(); high != 0 && objc.Send[bool](layer, sel("respondsToSelector:"), sel("setPreferredDynamicRange:")) {
		layer.Send(sel("setPreferredDynamicRange:"), high) // macOS 14: show HDR video with the display's headroom
	}
	if l.out != 0 {
		l.item.Send(sel("removeOutput:"), l.out)
		l.out.Send(sel("release"))
		l.out = 0
	}
	l.frame = nil
	l.layered = true
	if l.capped && !l.paused && l.seekDone == nil {
		l.setRateLocked()
	}
	return &Layer{layer: layer, mask: mask, gravities: gravities}, nil
}

// Place uses the content view's DIPs, as MyGo's Element.Draw does.
func (v *Layer) Place(window uintptr, x, y, w, h float64, cover bool) error {
	r := ui.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}
	return v.PlaceIn(window, r, r, cover, 12, 0)
}

// PlaceIn clips a full picture to its scroll viewport without changing its aspect ratio.
func (v *Layer) PlaceIn(window uintptr, picture, clip ui.Rect, cover bool, radius float32, turns int) error {
	fit := ui.Contain
	if cover {
		fit = ui.Cover
	}
	return v.PlaceInFit(window, picture, clip, fit, radius, turns, false)
}

// PlaceInFit places and clips the layer using the requested video fit mode
// (Contain, Cover, or FillBox for stretch), the picture mirrored side to
// side if mirrored, then turned turns quarters clockwise.
func (v *Layer) PlaceInFit(window uintptr, picture, clip ui.Rect, fit ui.Fit, radius float32, turns int, mirrored bool) error {
	defer autorelease()()
	x, y, w, h := float64(picture.X), float64(picture.Y), float64(picture.W), float64(picture.H)
	mx, my, mw, mh := float64(clip.X-picture.X), float64(clip.Y-picture.Y), float64(clip.W), float64(clip.H)
	bw, bh := w, h
	switch turns {
	case 1:
		bw, bh = h, w
		mx, my, mw, mh = my, w-mx-mw, mh, mw
	case 2:
		mx, my = w-mx-mw, h-my-mh
	case 3:
		bw, bh = h, w
		mx, my, mw, mh = h-my-mh, mx, mh, mw
	}
	if mirrored { // the mask is in the layer's own space, before the mirror
		mx = bw - mx - mw
	}
	my = bh - my - mh
	if v.layer == 0 {
		return errors.New("media: video layer closed")
	}
	moved := v.window != window
	wasHidden := v.hidden
	var host, surface, parent, oldView, oldSurface objc.ID
	if moved {
		surface = findSurface(objc.ID(window).Send(sel("contentView")))
		if surface == 0 {
			return errors.New("media: MyGo native surface not found")
		}
		parent = surface.Send(sel("superview"))
		if parent == 0 {
			return errors.New("media: MyGo surface has no native parent")
		}
		// Give video its own view, as native WebKit embedding does. AVPlayerLayer
		// must not mutate the same backing layer that the Metal UI renderer owns.
		cls, err := videoHostClass()
		if err != nil {
			return err
		}
		bounds := objc.Send[layerRect](surface, sel("frame"))
		host = objc.ID(cls).Send(sel("alloc")).Send(sel("initWithFrame:"), bounds)
		if host == 0 {
			return errors.New("media: cannot create native video host")
		}
		host.Send(sel("setWantsLayer:"), true)
		host.Send(sel("setAutoresizingMask:"), uint(18)) // width and height sizeable
		oldView, oldSurface = v.view, v.surface
	} else {
		if err := v.orderAbovePages(); err != nil {
			return err
		}
	}
	view := v.view
	if moved {
		view = host
	}
	viewLayer := view.Send(sel("layer"))
	flipped := objc.Send[bool](viewLayer, sel("isGeometryFlipped"))
	if !flipped {
		bounds := objc.Send[layerRect](view, sel("bounds"))
		y = bounds.H - y - h
	}
	frame := [8]float64{x, y, w, h, mx, my, mw, mh}
	geometryChanged := moved || v.frame != frame || v.fit != fit || v.radius != radius || v.turns != turns || v.mirrored != mirrored
	if !geometryChanged && !wasHidden {
		return nil
	}
	// Apply mount, geometry, and visibility in one disabled-action transaction so
	// Core Animation never flashes an unpositioned, old-bounds, or fading layer.
	transaction := objc.ID(objc.GetClass("CATransaction"))
	transaction.Send(sel("begin"))
	transaction.Send(sel("setDisableActions:"), true)
	if moved {
		unregisterLayerView(oldView)
		registerLayerView(host)
		v.layer.Send(sel("removeFromSuperlayer"))
		if oldView != 0 {
			oldView.Send(sel("removeFromSuperview"))
		}
		v.surface = surface.Send(sel("retain"))
		v.view = host
		parent.Send(sel("addSubview:positioned:relativeTo:"), host, int(-1), surface)
		viewLayer.Send(sel("addSublayer:"), v.layer)
		v.window = window
	}
	if geometryChanged {
		v.layer.Send(sel("setBounds:"), layerRect{W: bw, H: bh})
		v.layer.Send(sel("setPosition:"), layerPoint{X: x + w/2, Y: y + h/2})
		if moved || v.turns != turns || v.mirrored != mirrored {
			cos := [4]float64{1, 0, -1, 0}[turns]
			sin := [4]float64{0, -1, 0, 1}[turns]
			if flipped {
				sin = -sin
			}
			m := layerAffine{A: cos, B: sin, C: -sin, D: cos}
			if mirrored { // x mirrored first: the rotation's first row negated
				m.A, m.B = -m.A, -m.B
			}
			v.layer.Send(sel("setAffineTransform:"), m)
		}
		if cropped := clip != picture; cropped {
			v.mask.Send(sel("setFrame:"), layerRect{X: mx, Y: my, W: mw, H: mh})
			if !v.masked {
				v.layer.Send(sel("setMask:"), v.mask)
			}
			v.masked = true
		} else if v.masked {
			v.layer.Send(sel("setMask:"), objc.ID(0))
			v.masked = false
		}
		v.layer.Send(sel("setCornerRadius:"), float64(radius))
		gravity := v.gravities[0]
		switch fit {
		case ui.Cover:
			gravity = v.gravities[1]
		case ui.FillBox:
			gravity = v.gravities[2]
		}
		v.layer.Send(sel("setVideoGravity:"), gravity)
		v.frame, v.fit, v.radius, v.turns, v.mirrored = frame, fit, radius, turns, mirrored
	}
	if v.hidden {
		v.layer.Send(sel("setHidden:"), false)
		v.hidden = false
	}
	transaction.Send(sel("commit"))
	if moved {
		if oldView != 0 {
			oldView.Send(sel("release"))
		}
		if oldSurface != 0 {
			oldSurface.Send(sel("release"))
		}
	}
	if moved || wasHidden {
		// Commit newly mounted/unhidden layers to WindowServer before the next
		// frame uncovers the transparent hole over them (#558).
		transaction.Send(sel("flush"))
	}
	return nil
}

// videoHostClass is the class of the view that holds the picture: an NSView
// the pointer goes through. The view spans the window above the web views,
// where only the surface's holes let the pointer reach it. A plain NSView
// answers hitTest: there, even with its picture hidden, and WebKit then takes
// its page as covered and drops every mouse move (the click still lands), so
// Douyin's captcha sees clicks without one move and fails as [5014][502]
// (#363, #300).
var videoHostClass = sync.OnceValues(func() (objc.Class, error) {
	return objc.RegisterClass("MyDouyinVideoHostView", objc.GetClass("NSView"), nil, nil, []objc.MethodDef{{
		Cmd: sel("hitTest:"),
		Fn:  func(objc.ID, objc.SEL, layerPoint) objc.ID { return 0 },
	}})
})

// dynamicRangeHigh is QuartzCore's CADynamicRangeHigh, or 0 before macOS 14.
func dynamicRangeHigh() objc.ID {
	handle, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return 0
	}
	defer purego.Dlclose(handle)
	address, err := purego.Dlsym(handle, "CADynamicRangeHigh")
	if err != nil {
		return 0
	}
	return **(**objc.ID)(unsafe.Pointer(&address))
}

var (
	layerViewsMu sync.Mutex
	layerViews   = map[objc.ID]struct{}{}
)

func registerLayerView(view objc.ID) {
	if view == 0 {
		return
	}
	layerViewsMu.Lock()
	layerViews[view] = struct{}{}
	layerViewsMu.Unlock()
}

func unregisterLayerView(view objc.ID) {
	if view == 0 {
		return
	}
	layerViewsMu.Lock()
	delete(layerViews, view)
	layerViewsMu.Unlock()
}

func needsOrderAbovePages(subviews []objc.ID, surface, myView objc.ID, layerViews map[objc.ID]struct{}) bool {
	if surface == 0 || myView == 0 {
		return true
	}
	surfaceIdx, myIdx, lastPageIdx := -1, -1, -1
	for i, view := range subviews {
		if view == surface {
			surfaceIdx = i
			break
		}
		if view == myView {
			myIdx = i
			continue
		}
		if _, ok := layerViews[view]; !ok {
			lastPageIdx = i
		}
	}
	if surfaceIdx < 0 || myIdx < 0 {
		return true
	}
	return myIdx <= lastPageIdx
}

// Keep video above a lazily-created WebKit view but below the native UI.
func (v *Layer) orderAbovePages() error {
	parent := v.surface.Send(sel("superview"))
	if parent == 0 {
		return errors.New("media: video host detached")
	}
	views := parent.Send(sel("subviews"))
	n := objc.Send[uint](views, sel("count"))
	var scratch [16]objc.ID
	subviews := scratch[:0]
	hasSurface := false
	for i := uint(0); i < n; i++ {
		view := views.Send(sel("objectAtIndex:"), i)
		subviews = append(subviews, view)
		if view == v.surface {
			hasSurface = true
		}
	}
	if !hasSurface {
		return errors.New("media: video surface detached")
	}
	layerViewsMu.Lock()
	reorder := needsOrderAbovePages(subviews, v.surface, v.view, layerViews)
	layerViewsMu.Unlock()
	if !reorder {
		return nil
	}
	if v.view.Send(sel("superview")) != parent {
		v.view.Send(sel("setFrame:"), objc.Send[layerRect](v.surface, sel("frame")))
	}
	parent.Send(sel("addSubview:positioned:relativeTo:"), v.view, int(-1), v.surface)
	return nil
}

// shortcut: MyGo 0.8.1 has no native-view handle API; fail if its surface class changes.
func findSurface(view objc.ID) objc.ID {
	if view == 0 {
		return 0
	}
	if cls := objc.GetClass("MyGoSurfaceView"); cls != 0 && objc.Send[bool](view, sel("isKindOfClass:"), cls) {
		return view
	}
	children := view.Send(sel("subviews"))
	for i, n := uint(0), objc.Send[uint](children, sel("count")); i < n; i++ {
		if found := findSurface(children.Send(sel("objectAtIndex:"), i)); found != 0 {
			return found
		}
	}
	return 0
}

func (v *Layer) Ready() bool {
	defer autorelease()()
	return v.layer != 0 && objc.Send[bool](v.layer, sel("isReadyForDisplay"))
}

func (v *Layer) VisibleIn(window uintptr) bool {
	return window != 0 && v.layer != 0 && v.window == window && !v.hidden
}

func (v *Layer) AttachedTo(window uintptr) bool {
	return v.layer != 0 && v.window == window
}

// Hidden reports whether the layer is hidden or not yet mounted in a window.
func (v *Layer) Hidden() bool {
	return v.layer == 0 || v.hidden || v.window == 0
}

// Hide hides only this host's picture; another window may be presenting it.
func (v *Layer) Hide(window uintptr) {
	defer autorelease()()
	if v.layer != 0 && v.window == window && !v.hidden {
		transaction := objc.ID(objc.GetClass("CATransaction"))
		transaction.Send(sel("begin"))
		transaction.Send(sel("setDisableActions:"), true)
		v.layer.Send(sel("setHidden:"), true)
		transaction.Send(sel("commit"))
		v.hidden = true
	}
}

func (v *Layer) Close() {
	defer autorelease()()
	if v.layer == 0 {
		return
	}
	unregisterLayerView(v.view)
	transaction := objc.ID(objc.GetClass("CATransaction"))
	transaction.Send(sel("begin"))
	transaction.Send(sel("setDisableActions:"), true)
	v.layer.Send(sel("setHidden:"), true)
	v.layer.Send(sel("setPlayer:"), objc.ID(0))
	v.layer.Send(sel("removeFromSuperlayer"))
	v.layer.Send(sel("setMask:"), objc.ID(0))
	if v.view != 0 {
		v.view.Send(sel("removeFromSuperview"))
	}
	transaction.Send(sel("commit"))
	v.mask.Send(sel("release"))
	v.layer.Send(sel("release"))
	v.view.Send(sel("release"))
	v.surface.Send(sel("release"))
	v.layer, v.view, v.mask, v.surface, v.window, v.hidden = 0, 0, 0, 0, 0, false
}
