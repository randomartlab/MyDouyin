package app

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/media"
)

func TestDyScaleMenuLiveVODAndAlbum(t *testing.T) {
	t.Parallel()

	t.Run("live", func(t *testing.T) {
		p := stub("推荐", 1)
		p.list[0].v.Live = &dy.Live{RoomID: "room-455", Viewers: "1.2万"}
		p.list[0].v.Qualities = []dy.Quality{{Name: "蓝光"}}
		ready(t, p.list[0])
		a := withRoots(&app{pages: []*page{p}, paused: true})
		tt := newTester(a)
		tt.SetSize(1280, 820)
		tt.Frame()
		tt.Frame()

		if _, ok := tt.Find("画面：适应"); !ok {
			t.Fatalf("live controls missing 画面 chip; texts=%q", tt.Texts())
		}
		if err := tt.Click("画面：适应"); err != nil {
			t.Fatalf("click 画面 chip in live: %v", err)
		}
		tt.Frame()
		if !a.scaleOpen {
			t.Fatal("clicking 画面 chip did not open scale menu in live")
		}
		for _, opt := range []string{"适应", "铺满", "拉伸", "125%", "150%", "175%", "200%"} {
			if _, ok := tt.Find(opt); !ok {
				t.Fatalf("scale menu missing option %q", opt)
			}
		}

		if err := tt.Click("铺满"); err != nil {
			t.Fatalf("choose 铺满: %v", err)
		}
		tt.Frame()
		if a.dyScale != dyScaleCover || a.scaleOpen {
			t.Fatalf("after 铺满: mode=%v open=%v", a.dyScale, a.scaleOpen)
		}
		if !tt.HasText("画面 · 铺满") {
			t.Fatalf("wide live chip should show active mode, texts=%q", tt.Texts())
		}

		if err := tt.Click("画面：铺满"); err != nil {
			t.Fatalf("reopen scale menu: %v", err)
		}
		tt.Frame()
		if err := tt.Click("150%"); err != nil {
			t.Fatalf("choose 150%%: %v", err)
		}
		tt.Frame()
		if a.dyScale != dyScale150 || a.scaleOpen || !tt.HasText("画面 · 150%") {
			t.Fatalf("after 150%%: mode=%v open=%v texts=%q", a.dyScale, a.scaleOpen, tt.Texts())
		}

		// Narrow stage collapses chip text to compact "画面" while keeping active mode.
		tt.SetSize(820, 620)
		tt.Frame()
		tt.Frame()
		if _, ok := tt.Find("画面：150%"); !ok {
			t.Fatalf("compact live controls missing 画面 chip; texts=%q", tt.Texts())
		}
		if tt.HasText("画面 · 150%") || !tt.HasText("画面") {
			t.Fatalf("narrow stage should show compact 画面 chip, texts=%q", tt.Texts())
		}
	})

	t.Run("vod", func(t *testing.T) {
		p := stub("推荐", 1)
		p.list[0].v.Duration = 2 * time.Minute
		ready(t, p.list[0])
		a := withRoots(&app{pages: []*page{p}, paused: true})
		tt := newTester(a)
		tt.SetSize(1280, 820)
		tt.Frame()
		tt.Frame()

		for _, tc := range []struct {
			click string
			want  dyScaleMode
		}{
			{"铺满", dyScaleCover},
			{"拉伸", dyScaleStretch},
			{"125%", dyScale125},
			{"150%", dyScale150},
			{"175%", dyScale175},
			{"200%", dyScale200},
			{"适应", dyScaleFit},
		} {
			curLabel := "画面：" + a.dyScale.option().label
			if err := tt.Click(curLabel); err != nil {
				t.Fatalf("open scale menu (%s): %v", curLabel, err)
			}
			tt.Frame()
			if err := tt.Click(tc.click); err != nil {
				t.Fatalf("select %s: %v", tc.click, err)
			}
			tt.Frame()
			if a.dyScale != tc.want || a.scaleOpen {
				t.Fatalf("after %s: mode=%v open=%v, want %v", tc.click, a.dyScale, a.scaleOpen, tc.want)
			}
		}
	})

	t.Run("album", func(t *testing.T) {
		p := stub("推荐", 1)
		p.list[0].v.Album = &dy.PhotoAlbum{Photos: []dy.Photo{{URL: "https://example.com/1.jpg"}, {URL: "https://example.com/2.jpg"}}}
		a := withRoots(&app{pages: []*page{p}, paused: true, scaleOpen: true})
		tt := newTester(a)
		tt.SetSize(1280, 820)
		tt.Frame()
		tt.Frame()

		if a.scaleOpen {
			t.Fatal("scaleOpen should close on photo albums")
		}
		if _, ok := tt.Find("画面：适应"); ok {
			t.Fatal("photo album controls must not show 画面 chip")
		}
	})
}

func TestDyScaleRenderingAndClipping(t *testing.T) {
	t.Parallel()

	// Build a 9:16 (90x160) portrait PK frame: baked-in black bars at top/bottom,
	// horizontal red (left co-host) + blue (right co-host) band in the middle.
	black := color.RGBA{A: 255}
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}

	frame := image.NewRGBA(image.Rect(0, 0, 90, 160))
	for y := range 160 {
		for x := range 90 {
			c := black
			if y >= 48 && y < 112 {
				if x < 45 {
					c = red
				} else {
					c = blue
				}
			}
			frame.SetRGBA(x, y, c)
		}
	}
	vp, err := ui.NewVideoPlayer(quadrantVideo{frame})
	if err != nil {
		t.Fatal(err)
	}
	defer vp.Close()

	mode := dyScaleFit
	rot := videoRotation{player: vp}
	surface := nativeSurface{rotation: &rot}
	// Stage is 240x160 at (40, 20) surrounded by a green border in a 320x200 window.
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.Hex("#00ff00")).Children(func() {
			stage := ui.Box(c.Key("stage")).Absolute().Left(40).Top(20).Size(240, 160).Clip().Background(ui.RGB(0, 0, 0))
			stage.Children(func() {
				renderScaledVideo(c, &surface, vp, mode, stage, 0)
			})
		})
	}, 320, 200)

	render := func(m dyScaleMode, turns int) *image.RGBA {
		mode = m
		rot.turns = turns
		tt.Frame()
		tt.Frame()
		return tt.Image()
	}

	assertBorderUntouched := func(img *image.RGBA, label string) {
		t.Helper()
		for _, pt := range []image.Point{{10, 100}, {300, 100}, {160, 5}, {160, 190}} {
			if got := img.RGBAAt(pt.X, pt.Y); got != green {
				t.Fatalf("%s: video bled outside stage at %v: got %v, want %v", label, pt, got, green)
			}
		}
	}

	// 1. 适应 (Contain): 90x160 centered inside 240x160 -> x in [115, 205), top/bottom black bars visible.
	img := render(dyScaleFit, 0)
	assertBorderUntouched(img, "fit")
	if got := img.RGBAAt(60, 100); got != black {
		t.Fatalf("fit left pillarbox = %v, want black", got)
	}
	if got := img.RGBAAt(135, 30); got != black {
		t.Fatalf("fit top baked bar = %v, want black", got)
	}
	if got := img.RGBAAt(135, 100); got != red {
		t.Fatalf("fit center-left = %v, want red", got)
	}
	if got := img.RGBAAt(185, 100); got != blue {
		t.Fatalf("fit center-right = %v, want blue", got)
	}

	// 2. 铺满 (Cover): expands width to 240 and crops top/bottom baked black bars cleanly.
	img = render(dyScaleCover, 0)
	assertBorderUntouched(img, "cover")
	if got := img.RGBAAt(60, 35); got != red {
		t.Fatalf("cover top-left = %v, want red (baked bars cropped)", got)
	}
	if got := img.RGBAAt(260, 165); got != blue {
		t.Fatalf("cover bottom-right = %v, want blue (baked bars cropped)", got)
	}

	// 3. 拉伸 (FillBox): stretches horizontally to fill stage width while keeping vertical black bars.
	img = render(dyScaleStretch, 0)
	assertBorderUntouched(img, "stretch")
	if got := img.RGBAAt(60, 100); got != red {
		t.Fatalf("stretch far-left middle = %v, want red", got)
	}
	if got := img.RGBAAt(260, 100); got != blue {
		t.Fatalf("stretch far-right middle = %v, want blue", got)
	}
	if got := img.RGBAAt(60, 30); got != black {
		t.Fatalf("stretch top baked bar = %v, want black", got)
	}

	// 4. 150% zoom: enlarges centered Contain (135x240) and clips strictly to stage.
	img = render(dyScale150, 0)
	assertBorderUntouched(img, "150%")
	if got := img.RGBAAt(100, 100); got != red {
		t.Fatalf("150%% expanded left = %v, want red", got)
	}
	if got := img.RGBAAt(220, 100); got != blue {
		t.Fatalf("150%% expanded right = %v, want blue", got)
	}
	if got := img.RGBAAt(135, 60); got != red {
		t.Fatalf("150%% expanded vertical band = %v, want red", got)
	}

	// 5. 200% zoom: enlarges to 480x320 (larger than window) and still never bleeds outside stage.
	img = render(dyScale200, 0)
	assertBorderUntouched(img, "200%")
	if got := img.RGBAAt(80, 100); got != red {
		t.Fatalf("200%% expanded left = %v, want red", got)
	}
	if got := img.RGBAAt(240, 100); got != blue {
		t.Fatalf("200%% expanded right = %v, want blue", got)
	}
	if got := img.RGBAAt(135, 45); got != red {
		t.Fatalf("200%% expanded top band = %v, want red", got)
	}

	// 6. 90° rotation + 150% zoom: rotates and enlarges while remaining clipped to stage.
	img = render(dyScale150, 1)
	assertBorderUntouched(img, "150% rotated 90")
	if got := img.RGBAAt(160, 75); got != red {
		t.Fatalf("150%% rotated 90° upper-center = %v, want red", got)
	}
	if got := img.RGBAAt(160, 125); got != blue {
		t.Fatalf("150%% rotated 90° lower-center = %v, want blue", got)
	}
}

func TestDyScaleMenuMutualExclusionAndEscape(t *testing.T) {
	t.Parallel()

	p := stub("推荐", 1)
	p.list[0].v.Duration = 3 * time.Minute
	p.list[0].v.Qualities = []dy.Quality{{Name: "1080P"}, {Name: "720P"}}
	p.list[0].v.Chapters = []dy.Chapter{{At: 0, Title: "开场"}, {At: time.Minute, Title: "正片"}}
	ready(t, p.list[0])

	a := withRoots(&app{pages: []*page{p}, paused: true})
	tt := newTester(a)
	tt.SetSize(1400, 820)
	tt.Frame()
	tt.Frame()

	// Open scale menu, then dismiss with Escape.
	if err := tt.Click("画面：适应"); err != nil {
		t.Fatalf("open scale menu: %v", err)
	}
	tt.Frame()
	if !a.scaleOpen {
		t.Fatal("scale menu did not open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.scaleOpen {
		t.Fatal("Escape did not close scale menu")
	}

	// Opening each sibling menu closes scale menu, and reopening scale closes it.
	for _, sibling := range []struct {
		name  string
		label string
		open  func() bool
	}{
		{"quality", "清晰度：智能", func() bool { return a.qualityOpen }},
		{"speed", "倍速：倍速", func() bool { return a.speedOpen }},
		{"chapters", "章节要点", func() bool { return a.chaptersOpen }},
		{"subtitle", "字幕：字幕", func() bool { return a.subtitleOpen }},
	} {
		if err := tt.Click("画面：适应"); err != nil {
			t.Fatalf("reopen scale before %s: %v", sibling.name, err)
		}
		tt.Frame()
		if !a.scaleOpen {
			t.Fatalf("scale menu not open before %s", sibling.name)
		}
		if err := tt.Click(sibling.label); err != nil {
			t.Fatalf("click sibling %s (%s): %v", sibling.name, sibling.label, err)
		}
		tt.Frame()
		if a.scaleOpen || !sibling.open() {
			t.Fatalf("after opening %s: scaleOpen=%v siblingOpen=%v", sibling.name, a.scaleOpen, sibling.open())
		}
		// Clicking 画面 again closes the sibling menu and opens scale.
		if err := tt.Click("画面：适应"); err != nil {
			t.Fatalf("click scale to close %s: %v", sibling.name, err)
		}
		tt.Frame()
		if !a.scaleOpen || sibling.open() {
			t.Fatalf("reopening scale did not close %s: scaleOpen=%v siblingOpen=%v", sibling.name, a.scaleOpen, sibling.open())
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
	}
}

func TestNativeBackgroundZoomedStageRoundsClipCorners(t *testing.T) {
	t.Parallel()

	surface := nativeSurface{player: &streamPlayer{layer: &media.Layer{}}, radius: 12}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Background(ui.Hex("#ff0000")).ZIndex(-2)
			surface.background(c, ui.Hex("#181818"))
			// Stage viewport at (40, 20) size 120x100; zoomed video element is 180x150 centered over it.
			surface.viewport = ui.Box(c).Absolute().Left(40).Top(20).Size(120, 100)
			surface.element = ui.Box(c).Absolute().Left(10).Top(-5).Size(180, 150)
		})
	}, 200, 160)
	tt.Frame()
	img := tt.Image()
	bg := img.RGBAAt(5, 5)
	// Outside stage viewport must stay opaque (no transparent hole from enlarged element).
	for _, pt := range [][2]int{{20, 70}, {180, 70}, {100, 10}, {100, 140}} {
		if got := img.RGBAAt(pt[0], pt[1]); got != bg {
			t.Fatalf("zoomed element leaked outside stage at %v: got %v, want %v", pt, got, bg)
		}
	}
	// Rounded stage corners at clip corners must stay masked with bg.
	for _, pt := range [][2]int{{41, 21}, {158, 21}, {41, 118}, {158, 118}} {
		if got := img.RGBAAt(pt[0], pt[1]); got != bg {
			t.Fatalf("zoomed stage corner not rounded at %v: got %v, want %v", pt, got, bg)
		}
	}
	// Interior of stage stays transparent so the native video layer shows through.
	if got := img.RGBAAt(100, 70); got.R < 250 || got.G > 5 {
		t.Fatalf("stage interior painted over: %v", got)
	}
}

func TestDyScaleEnglishTranslation(t *testing.T) {
	prev := uiLang()
	setUILang(langEnglish)
	t.Cleanup(func() { setUILang(prev) })

	for zh, want := range map[string]string{
		"画面":      "Scale",
		"画面 · 铺满": "Scale · Fill",
		"画面 · 拉伸": "Scale · Stretch",
		"画面 · 150%": "Scale · 150%",
		"画面：适应":   "Scale: Fit",
		"画面：拉伸":   "Scale: Stretch",
	} {
		if got := tl(zh); got != want {
			t.Fatalf("tl(%q) = %q, want %q", zh, got, want)
		}
	}
}

func TestDyCtrlWheelAndPinchZoom(t *testing.T) {
	t.Parallel()

	p := stub("推荐", 3)
	for _, s := range p.list {
		s.v.Duration = time.Minute
		ready(t, s)
	}
	a := withRoots(&app{pages: []*page{p}, paused: true})
	tt := newTester(a)
	tt.SetSize(1280, 820)
	tt.Frame()
	tt.Frame()

	cx, cy := float32(640), float32(410)
	// Ctrl+Wheel up zooms in without advancing p.idx.
	tt.HoldModifiers(ui.Ctrl)
	tt.Wheel(cx, cy, 0, -120)
	tt.Frame()
	if p.idx != 0 {
		t.Fatalf("Ctrl+Wheel up advanced feed slot: idx=%d, want 0", p.idx)
	}
	if got := a.effectiveVideoZoom(); got < 1.09 || got > 1.11 {
		t.Fatalf("after Ctrl+Wheel up: zoom=%v, want ~1.1", got)
	}
	if !tt.HasText("画面缩放：110%") {
		t.Fatalf("after Ctrl+Wheel up: missing toast 画面缩放：110%%, texts=%q", tt.Texts())
	}

	// Super+Wheel up (macOS Cmd+Wheel) zooms further without advancing p.idx.
	tt.HoldModifiers(ui.Super)
	tt.Wheel(cx, cy, 0, -120)
	tt.Frame()
	if p.idx != 0 {
		t.Fatalf("Super+Wheel up advanced feed slot: idx=%d, want 0", p.idx)
	}
	if got := a.effectiveVideoZoom(); got < 1.19 || got > 1.21 {
		t.Fatalf("after Super+Wheel up: zoom=%v, want ~1.2", got)
	}

	// Trackpad pinch zooms continuously without advancing p.idx.
	tt.HoldModifiers(0)
	tt.Pinch(cx, cy, 1.5)
	tt.Frame()
	if p.idx != 0 {
		t.Fatalf("InputZoom advanced feed slot: idx=%d, want 0", p.idx)
	}
	if got := a.effectiveVideoZoom(); got < 1.79 || got > 1.81 {
		t.Fatalf("after InputZoom 1.5x: zoom=%v, want ~1.8", got)
	}

	// Ctrl+Wheel down zooms back out without stepping to previous slot.
	tt.HoldModifiers(ui.Ctrl)
	tt.Wheel(cx, cy, 0, 120)
	tt.Frame()
	if p.idx != 0 {
		t.Fatalf("Ctrl+Wheel down moved feed slot: idx=%d, want 0", p.idx)
	}
	if got := a.effectiveVideoZoom(); got < 1.69 || got > 1.71 {
		t.Fatalf("after Ctrl+Wheel down: zoom=%v, want ~1.7", got)
	}

	// Plain wheel without Ctrl/Super still advances the feed.
	tt.HoldModifiers(0)
	tt.Wheel(cx, cy, 0, 120)
	tt.Frame()
	if p.idx != 1 {
		t.Fatalf("plain wheel did not advance feed: idx=%d, want 1", p.idx)
	}

	// Clicking 画面 -> 重置缩放 resets zoom back to 100%.
	if err := tt.Click("画面：170%"); err != nil {
		t.Fatalf("open scale menu at 170%%: %v", err)
	}
	tt.Frame()
	if err := tt.Click("重置缩放"); err != nil {
		t.Fatalf("click 重置缩放: %v", err)
	}
	tt.Frame()
	if a.effectiveVideoZoom() != 1 || a.hasCustomZoom() {
		t.Fatalf("after reset: zoom=%v custom=%v", a.effectiveVideoZoom(), a.hasCustomZoom())
	}
}
