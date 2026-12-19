//go:build darwin && !ios

package media

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo/ui"
)

func TestLayerReleasesPixelsAndNativeObjects(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	live, err := OpenNative(t.Context(), "file://"+path, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if w, h, err := live.WaitReady(); err != nil || w != 160 || h != 90 {
		t.Fatalf("ready: %dx%d %v", w, h, err)
	}
	live.Pause() // as app.build leaves it: the layer must still get a picture
	onMain := func(fn func()) {
		t.Helper()
		done := make(chan struct{})
		block := objc.NewBlock(func(_ objc.Block) { fn(); close(done) })
		defer block.Release()
		func() {
			defer autorelease()()
			objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("main queue did not execute video-layer operation")
		}
	}
	var layer *Layer
	onMain(func() { layer, err = live.NewLayer() })
	if err != nil {
		t.Fatal(err)
	}
	defer onMain(layer.Close)
	if live.out != 0 || live.frame != nil {
		t.Fatal("native layer retained the RGBA output or pixels")
	}
	for end := time.Now().Add(3 * time.Second); !layer.Ready(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("paused native layer never got its first picture")
		}
	}
	live.Seek(250 * time.Millisecond)
	live.Play()
	deadline := time.Now().Add(2 * time.Second)
	for live.Seeking() && time.Now().Before(deadline) {
		f, err := live.Frame()
		if err != nil {
			t.Fatal(err)
		}
		if f.Image != nil {
			t.Fatal("native presentation allocated an RGBA frame")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if live.Seeking() || live.Position() < 200*time.Millisecond {
		t.Fatal("seek without pixel output did not resume")
	}
	if sample := live.SampleFrame(); sample == nil || sample.Rect.Dx() != 160 || sample.Rect.Dy() != 90 {
		t.Fatal("auto crop could not sample the playing native layer")
	}
	for _, paused := range []bool{false, true} {
		if paused {
			live.Pause()
		} else {
			live.Play()
		}
		image, err := live.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if image.Bounds().Dx() != 160 || image.Bounds().Dy() != 90 {
			t.Fatalf("snapshot dimensions: %v", image.Bounds())
		}
		if live.out != 0 || live.frame != nil {
			t.Fatal("capture left a permanent pixel output")
		}
	}
	lib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	var initWeak func(unsafe.Pointer, objc.ID) objc.ID
	var loadWeak func(unsafe.Pointer) objc.ID
	var destroyWeak func(unsafe.Pointer)
	purego.RegisterLibFunc(&initWeak, lib, "objc_initWeak")
	purego.RegisterLibFunc(&loadWeak, lib, "objc_loadWeak")
	purego.RegisterLibFunc(&destroyWeak, lib, "objc_destroyWeak")
	var weak [2]objc.ID
	func() {
		defer autorelease()()
		initWeak(unsafe.Pointer(&weak[0]), layer.layer)
		initWeak(unsafe.Pointer(&weak[1]), live.item)
	}()
	defer func() { destroyWeak(unsafe.Pointer(&weak[0])); destroyWeak(unsafe.Pointer(&weak[1])) }()
	onMain(layer.Close)
	if err := live.UsePixels(); err != nil {
		t.Fatal(err)
	}
	live.Seek(100 * time.Millisecond)
	live.Play()
	if f, err := live.Next(); err != nil || f.Image == nil {
		t.Fatalf("pixel fallback failed: %v", err)
	}
	live.Close()
	deadline = time.Now().Add(3 * time.Second)
	for {
		alive := func() bool {
			defer autorelease()()
			return loadWeak(unsafe.Pointer(&weak[0])) != 0 || loadWeak(unsafe.Pointer(&weak[1])) != 0
		}()
		if !alive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native layer or player item outlived Close")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// A picture shown whole keeps no mask, whose offscreen pass would keep HDR
// video from reaching the display directly; a viewport cropping it gets one.
func TestLayerMasksOnlyWhenCropped(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	live, err := OpenNative(t.Context(), "file://"+path, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if _, _, err := live.WaitReady(); err != nil {
		t.Fatal(err)
	}
	onMain := func(fn func()) {
		t.Helper()
		done := make(chan struct{})
		block := objc.NewBlock(func(_ objc.Block) { defer close(done); defer autorelease()(); fn() })
		defer block.Release()
		func() {
			defer autorelease()()
			objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("main queue did not execute video-layer operation")
		}
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		t.Fatal(err)
	}
	var layer *Layer
	onMain(func() { layer, err = live.NewLayer() })
	if err != nil {
		t.Fatal(err)
	}
	defer onMain(layer.Close)
	// Mounted as PlaceIn mounts it, in a host beside MyGo's surface, but
	// with no window or backing layer: AppKit, loaded late into the test
	// process, cannot make layer-backed views.
	const window = 1
	var parent objc.ID
	onMain(func() {
		rect := layerRect{W: 400, H: 300}
		parent = objc.ID(objc.GetClass("NSView")).Send(sel("alloc")).Send(sel("initWithFrame:"), rect)
		layer.surface = objc.ID(objc.GetClass("NSView")).Send(sel("alloc")).Send(sel("initWithFrame:"), rect)
		layer.view = objc.ID(objc.GetClass("NSView")).Send(sel("alloc")).Send(sel("initWithFrame:"), rect)
		parent.Send(sel("addSubview:"), layer.view)
		parent.Send(sel("addSubview:"), layer.surface)
		layer.window = window
	})
	defer onMain(func() { parent.Send(sel("release")) })
	whole := ui.Rect{X: 0, Y: 0, W: 400, H: 225}
	for _, step := range []struct {
		clip   ui.Rect
		radius float32
		turns  int
		bounds layerRect
		mask   layerRect
	}{
		{whole, 0, 0, layerRect{W: 400, H: 225}, layerRect{}},
		{ui.Rect{Y: 100, W: 400, H: 125}, 0, 0, layerRect{W: 400, H: 225}, layerRect{W: 400, H: 125}},
		{ui.Rect{Y: 100, W: 400, H: 125}, 0, 1, layerRect{W: 225, H: 400}, layerRect{X: 100, W: 125, H: 400}},
		{whole, 12, 0, layerRect{W: 400, H: 225}, layerRect{}},
	} {
		var bounds, maskFrame layerRect
		onMain(func() {
			if err = layer.PlaceIn(window, whole, step.clip, false, step.radius, step.turns); err == nil {
				bounds = objc.Send[layerRect](layer.layer, sel("bounds"))
				if mask := layer.layer.Send(sel("mask")); mask != 0 {
					maskFrame = objc.Send[layerRect](mask, sel("frame"))
				}
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if bounds != step.bounds || maskFrame != step.mask {
			t.Fatalf("%d°, clip %v: bounds %v, mask %v, want %v and %v", step.turns*90, step.clip, bounds, maskFrame, step.bounds, step.mask)
		}
	}
	// Mirrored (#923): the layer's x flips before it turns, and its mask, in
	// the layer's own space, flips with it.
	for _, step := range []struct {
		clip   ui.Rect
		turns  int
		bounds layerRect
		mask   layerRect
	}{
		{ui.Rect{X: 100, W: 300, H: 225}, 0, layerRect{W: 400, H: 225}, layerRect{W: 300, H: 225}},
		{ui.Rect{Y: 100, W: 400, H: 125}, 1, layerRect{W: 225, H: 400}, layerRect{W: 125, H: 400}},
	} {
		var bounds, maskFrame layerRect
		var m layerAffine
		onMain(func() {
			if err = layer.PlaceInFit(window, whole, step.clip, ui.Contain, 0, step.turns, true); err == nil {
				bounds = objc.Send[layerRect](layer.layer, sel("bounds"))
				m = objc.Send[layerAffine](layer.layer, sel("affineTransform"))
				if mask := layer.layer.Send(sel("mask")); mask != 0 {
					maskFrame = objc.Send[layerRect](mask, sel("frame"))
				}
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if bounds != step.bounds || maskFrame != step.mask {
			t.Fatalf("mirrored %d°, clip %v: bounds %v, mask %v, want %v and %v", step.turns*90, step.clip, bounds, maskFrame, step.bounds, step.mask)
		}
		if det := m.A*m.D - m.B*m.C; det >= 0 {
			t.Fatalf("mirrored %d°: transform %+v keeps the picture's handedness", step.turns*90, m)
		}
	}
	onMain(func() {
		if objc.Send[bool](layer.layer, sel("respondsToSelector:"), sel("preferredDynamicRange")) {
			if r := layer.layer.Send(sel("preferredDynamicRange")); r == 0 || objc.Send[string](r, sel("UTF8String")) != "high" {
				err = errors.New("the video layer does not ask for the display's HDR headroom")
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNeedsOrderAbovePagesMultiLayerZeroChurn(t *testing.T) {
	t.Parallel()
	const (
		web1    objc.ID = 10
		web2    objc.ID = 11
		layer1  objc.ID = 21
		layer2  objc.ID = 22
		layer3  objc.ID = 23
		layer4  objc.ID = 24
		surface objc.ID = 99
		overlay objc.ID = 100
	)
	active := map[objc.ID]struct{}{
		layer1: {},
		layer2: {},
		layer3: {},
		layer4: {},
	}

	// 4 simultaneous layers already above web views and below surface: zero restacking across frames.
	steady := []objc.ID{web1, layer1, layer2, layer3, layer4, surface, overlay}
	for frame := range 10 {
		for _, v := range []objc.ID{layer1, layer2, layer3, layer4} {
			if needsOrderAbovePages(steady, surface, v, active) {
				t.Fatalf("frame %d: layer %d unexpectedly asked to restack in steady state %v", frame, v, steady)
			}
		}
	}

	// Also zero churn when there are no web page views at all.
	noPages := []objc.ID{layer1, layer2, layer3, layer4, surface}
	for _, v := range []objc.ID{layer1, layer2, layer3, layer4} {
		if needsOrderAbovePages(noPages, surface, v, active) {
			t.Fatalf("layer %d unexpectedly asked to restack with no web pages", v)
		}
	}

	// A lazy WebKit page inserted below surface triggers a single migration pass, then zero churn.
	subviews := []objc.ID{web1, layer1, layer2, layer3, layer4, web2, surface}
	restacks := 0
	for range 4 {
		for _, v := range []objc.ID{layer1, layer2, layer3, layer4} {
			if needsOrderAbovePages(subviews, surface, v, active) {
				restacks++
				// Simulate parent.addSubview:positioned:-1 relativeTo:surface.
				subviews = slices.DeleteFunc(subviews, func(id objc.ID) bool { return id == v })
				surfIdx := slices.Index(subviews, surface)
				subviews = slices.Insert(subviews, surfIdx, v)
			}
		}
	}
	if restacks != 4 {
		t.Fatalf("expected exactly 4 restacks to clear lazy web view, got %d (subviews=%v)", restacks, subviews)
	}
	want := []objc.ID{web1, web2, layer1, layer2, layer3, layer4, surface}
	if !slices.Equal(subviews, want) {
		t.Fatalf("subviews = %v, want %v", subviews, want)
	}

	// Detached or misplaced above surface must reorder.
	if !needsOrderAbovePages([]objc.ID{web1, layer2, surface}, surface, layer1, active) {
		t.Fatal("detached layer view did not request ordering")
	}
	if !needsOrderAbovePages([]objc.ID{web1, surface, layer1}, surface, layer1, active) {
		t.Fatal("layer view above surface did not request ordering")
	}

	// Closing layer2 removes it from active set; remaining 3 layers stay churn-free.
	afterClose := map[objc.ID]struct{}{layer1: {}, layer3: {}, layer4: {}}
	closedSubviews := []objc.ID{web1, web2, layer1, layer3, layer4, surface}
	for _, v := range []objc.ID{layer1, layer3, layer4} {
		if needsOrderAbovePages(closedSubviews, surface, v, afterClose) {
			t.Fatalf("remaining layer %d churned after peer close", v)
		}
	}
}

// #558: AVPlayerLayer can report isReadyForDisplay before PlaceIn mounts it or
// while hidden. Hidden must stay true until PlaceIn mounts/unhides atomically
// with updated geometry, and Close must tear down cleanly without leaking.
func TestLayerVisibilityLifecycleAcrossMountHideUnhideAndClose(t *testing.T) {
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	live, err := OpenNative(t.Context(), "file://"+path, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if _, _, err := live.WaitReady(); err != nil {
		t.Fatal(err)
	}
	onMain := func(fn func()) {
		t.Helper()
		done := make(chan struct{})
		block := objc.NewBlock(func(_ objc.Block) { defer close(done); defer autorelease()(); fn() })
		defer block.Release()
		func() {
			defer autorelease()()
			objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("main queue did not execute video-layer operation")
		}
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		t.Fatal(err)
	}
	var layer *Layer
	onMain(func() { layer, err = live.NewLayer() })
	if err != nil {
		t.Fatal(err)
	}
	defer onMain(layer.Close)

	// Unmounted layer must report Hidden() even after AVPlayerLayer reports Ready().
	for end := time.Now().Add(3 * time.Second); !layer.Ready(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("native layer never reported Ready")
		}
	}
	if !layer.Hidden() || layer.VisibleIn(1) {
		t.Fatalf("unmounted ready layer reported hidden=%v visible=%v, want hidden=true visible=false", layer.Hidden(), layer.VisibleIn(1))
	}

	const window = 1
	var parent objc.ID
	onMain(func() {
		rect := layerRect{W: 400, H: 300}
		parent = objc.ID(objc.GetClass("NSView")).Send(sel("alloc")).Send(sel("initWithFrame:"), rect)
		layer.surface = objc.ID(objc.GetClass("NSView")).Send(sel("alloc")).Send(sel("initWithFrame:"), rect)
		layer.view = objc.ID(objc.GetClass("NSView")).Send(sel("alloc")).Send(sel("initWithFrame:"), rect)
		parent.Send(sel("addSubview:"), layer.view)
		parent.Send(sel("addSubview:"), layer.surface)
		layer.window = window
	})
	defer onMain(func() { parent.Send(sel("release")) })

	first := ui.Rect{X: 0, Y: 0, W: 400, H: 225}
	onMain(func() {
		err = layer.PlaceIn(window, first, first, false, 12, 0)
	})
	if err != nil {
		t.Fatal(err)
	}
	if layer.Hidden() || !layer.VisibleIn(window) || !layer.Ready() {
		t.Fatalf("mounted layer state: hidden=%v visible=%v ready=%v", layer.Hidden(), layer.VisibleIn(window), layer.Ready())
	}

	// Hide marks the layer hidden immediately even though isReadyForDisplay stays true.
	onMain(func() { layer.Hide(window) })
	if !layer.Hidden() || layer.VisibleIn(window) {
		t.Fatalf("hidden layer state: hidden=%v visible=%v", layer.Hidden(), layer.VisibleIn(window))
	}

	// Re-placing while hidden must update bounds and unhide atomically.
	second := ui.Rect{X: 10, Y: 20, W: 320, H: 180}
	var gotBounds layerRect
	var isCAHidden bool
	onMain(func() {
		if err = layer.PlaceIn(window, second, second, true, 0, 0); err == nil {
			gotBounds = objc.Send[layerRect](layer.layer, sel("bounds"))
			isCAHidden = objc.Send[bool](layer.layer, sel("isHidden"))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if layer.Hidden() || isCAHidden || !layer.VisibleIn(window) {
		t.Fatalf("unhidden layer state: hidden=%v caHidden=%v visible=%v", layer.Hidden(), isCAHidden, layer.VisibleIn(window))
	}
	if want := (layerRect{W: 320, H: 180}); gotBounds != want {
		t.Fatalf("unhidden layer bounds = %v, want %v", gotBounds, want)
	}

	onMain(layer.Close)
	if !layer.Hidden() || layer.VisibleIn(window) || layer.Ready() {
		t.Fatalf("closed layer state: hidden=%v visible=%v ready=%v", layer.Hidden(), layer.VisibleIn(window), layer.Ready())
	}
}
