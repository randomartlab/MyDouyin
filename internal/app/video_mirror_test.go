package app

import (
	"image"
	"image/color"
	"slices"
	"testing"
	"time"

	"douyin/internal/media"
	"github.com/egoist/mygo/ui"
)

// shown is where the quarters of a 2×2 picture, 0 1 over 2 3, show as o
// shows it: mirrored by flipH and flipV, then turned clockwise.
func shown(o orientation) [4]int {
	q := [4]int{0, 1, 2, 3}
	if o.flipH {
		q = [4]int{q[1], q[0], q[3], q[2]}
	}
	if o.flipV {
		q = [4]int{q[2], q[3], q[0], q[1]}
	}
	for range o.turns {
		q = [4]int{q[2], q[0], q[3], q[1]}
	}
	return q
}

// #923: a mirror flips the picture as it shows on screen, whichever way it
// is turned, and a native layer, which takes mirrored side to side and a
// turn alone, shows every orientation as MyGo paints it.
func TestOrientationMirrorsOnScreenAndMapsToLayers(t *testing.T) {
	for turns := range 4 {
		for _, horizontal := range []bool{true, false} {
			o := orientation{turns: turns}
			before := shown(o)
			o.mirror(horizontal)
			after := shown(o)
			want := [4]int{before[1], before[0], before[3], before[2]}
			if !horizontal {
				want = [4]int{before[2], before[3], before[0], before[1]}
			}
			if after != want {
				t.Fatalf("%d°, mirror(horizontal=%v): shows %v, want %v", turns*90, horizontal, after, want)
			}
			o.mirror(horizontal)
			if shown(o) != before {
				t.Fatalf("%d°: mirroring twice shows %v, want %v", turns*90, shown(o), before)
			}
		}
		for _, flips := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
			o := orientation{turns: turns, flipH: flips[0], flipV: flips[1]}
			lt, mirrored := o.layer()
			if got := shown(orientation{turns: lt, flipH: mirrored}); got != shown(o) {
				t.Fatalf("%+v as a layer (%d quarters, mirrored %v) shows %v, want %v", o, lt, mirrored, got, shown(o))
			}
		}
	}
	o := orientation{turns: 3, flipH: true, flipV: true}
	if o.reset(); o != (orientation{}) {
		t.Fatalf("reset left %+v", o)
	}
}

func TestOrientedVideoPaintsMirrors(t *testing.T) {
	colors := [4]color.RGBA{{R: 255, A: 255}, {G: 255, A: 255}, {B: 255, A: 255}, {R: 255, G: 255, A: 255}}
	frame := image.NewRGBA(image.Rect(0, 0, 40, 80))
	for y := range 80 {
		for x := range 40 {
			frame.SetRGBA(x, y, colors[(y/40)*2+x/20])
		}
	}
	vp, err := ui.NewVideoPlayer(quadrantVideo{frame})
	if err != nil {
		t.Fatal(err)
	}
	defer vp.Close()
	var o orientation
	tt := ui.NewTester(func(c *ui.Context) {
		orientedVideo(c, vp, o, ui.Contain).Fill().Fit(ui.Contain)
	}, 320, 180)
	for _, step := range []struct {
		label string
		do    func()
	}{
		{"flipped side to side", func() { o.mirror(true) }},
		{"flipped back", func() { o.mirror(true) }},
		{"turned a quarter", func() { o.turn(1) }},
		{"turned, flipped side to side", func() { o.mirror(true) }},
		{"turned, flipped both ways", func() { o.mirror(false) }},
		{"turned half round, flipped both ways", func() { o.turn(1) }},
		{"flipped top to bottom", func() { o.reset(); o.mirror(false) }},
	} {
		step.do()
		tt.Frame()
		tt.Frame()
		img := tt.Image()
		want := shown(o)
		for i, pt := range [4]image.Point{{130, 60}, {190, 60}, {130, 120}, {190, 120}} {
			if got := img.RGBAAt(pt.X, pt.Y); got != colors[want[i]] {
				t.Fatalf("%s (%+v): quarter %d at %v = %v, want %v", step.label, o, i, pt, got, colors[want[i]])
			}
		}
	}
}

// #923: 镜像与旋转 in the rotate button's right-click menu, shortcuts that
// start unbound, a switch to another video setting it back upright and
// unmirrored unless the orientation is locked, and Shift+R resetting the
// mirror with the rotation.
func TestVideoMirrorControls(t *testing.T) {
	p := stub("推荐", 3)
	for i, s := range p.list {
		s.v.ID = string(rune('1' + i))
		ready(t, s)
	}
	a := withRoots(&app{pages: []*page{p}, paused: true})
	tt := newTester(a)
	tt.Frame()
	want := func(label string, o orientation) {
		t.Helper()
		tt.Frame()
		if a.videoRotation.orientation != o {
			t.Fatalf("%s: %+v, want %+v", label, a.videoRotation.orientation, o)
		}
	}
	choose := func(item string) {
		t.Helper()
		if err := tt.RightClick("旋转画面"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.ChooseMenuItem(item); err != nil {
			t.Fatalf("%v, menu %q", err, tt.Menu())
		}
	}
	if err := tt.RightClick("旋转画面"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, item := range []string{"顺时针旋转 90°", "逆时针旋转 90°", "旋转 180°", "水平镜像翻转", "垂直镜像翻转", "恢复默认方向", "锁定方向"} {
		if !slices.Contains(tt.Menu(), item) {
			t.Fatalf("the rotate button's menu %q has no %s", tt.Menu(), item)
		}
	}
	if err := tt.ChooseMenuItem("水平镜像翻转"); err != nil {
		t.Fatal(err)
	}
	want("mirrored side to side", orientation{flipH: true})
	if a.videoRotation.keep {
		t.Fatal("mirroring locked the orientation")
	}
	tt.Key(0, ui.KeyR)
	want("turned after mirroring", orientation{turns: 1, flipH: true})
	choose("垂直镜像翻转")
	want("turned, then flipped top to bottom on screen", orientation{turns: 1, flipH: false})
	tt.Key(ui.Shift, ui.KeyR)
	want("Shift+R", orientation{})

	choose("水平镜像翻转")
	tt.Key(0, ui.KeyDown)
	want("next video", orientation{})
	if p.idx != 1 {
		t.Fatal("Down did not advance to the next video")
	}

	choose("水平镜像翻转")
	choose("锁定方向")
	if !a.videoRotation.keep {
		t.Fatal("锁定方向 did not lock the orientation")
	}
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyDown)
	if p.idx != 2 {
		t.Fatal("Down did not advance with the orientation locked")
	}
	if p.list[p.idx].vp == nil {
		ready(t, p.list[p.idx])
	}
	want("next video, locked", orientation{flipH: true})
	choose("恢复默认方向")
	want("恢复默认方向", orientation{})
	if !a.videoRotation.keep {
		t.Fatal("恢复默认方向 unlocked the orientation")
	}

	if len(defaultBindings[actMirrorH].combos) != 0 || len(defaultBindings[actMirrorV].combos) != 0 {
		t.Fatalf("mirror shortcuts are bound by default: %v, %v", defaultBindings[actMirrorH], defaultBindings[actMirrorV])
	}
	a.bindKey(actMirrorH, keyCombo{ui.Alt, ui.KeyH})
	a.bindKey(actMirrorV, keyCombo{ui.Alt, ui.KeyV})
	tt.Key(ui.Alt, ui.KeyH)
	want("bound horizontal key", orientation{flipH: true})
	tt.Key(ui.Alt, ui.KeyV)
	want("bound vertical key", orientation{flipH: true, flipV: true})
}

func TestVideoMirrorShortcutsListedUnderPlayback(t *testing.T) {
	for _, g := range keyGroups {
		if g.title != "播放" {
			continue
		}
		at := slices.Index(g.acts, actResetRotation)
		if at < 0 || !slices.Contains(g.acts[at:], actMirrorH) || !slices.Contains(g.acts[at:], actMirrorV) {
			t.Fatalf("播放's keys %v do not list the mirror shortcuts after 画面回正", g.acts)
		}
		return
	}
	t.Fatal("no 播放 group")
}

func TestVideoMirrorEnglish(t *testing.T) {
	prev := uiLang()
	setUILang(langEnglish)
	t.Cleanup(func() { setUILang(prev) })
	for zh, want := range map[string]string{
		"水平镜像翻转": "Flip horizontally",
		"垂直镜像翻转": "Flip vertically",
		"画面回正":   "Reset rotation & mirroring",
		"锁定方向":   "Lock orientation",
		"旋转画面 · 90°（长按锁定角度） · 已镜像 · 右键：镜像与旋转": "Rotate · 90° (hold to lock the angle) · mirrored · right-click: mirror & rotate",
	} {
		if got := tl(zh); got != want {
			t.Fatalf("tl(%q) = %q, want %q", zh, got, want)
		}
	}
}

// #923: 智能去黑边 crops the picture as it shows, mirrored: content off
// center to one side pans the other way once the picture is flipped.
func TestSmartCropFollowsMirror(t *testing.T) {
	panFor := func(flipH bool) float32 {
		t.Helper()
		frame := pkPicture(image.Rect(0, 30, 100, 110), 46)
		player, err := media.NewSourcePlayer(pkDecoder{quadrantVideo{frame}})
		if err != nil {
			t.Fatal(err)
		}
		defer player.Close()
		vp := &streamPlayer{engine: player, paused: true}
		a := &app{}
		a.videoRotation.player, a.videoRotation.flipH = vp, flipH
		a.dyZoom().crop = &dyCropState{}
		tt := ui.NewTester(func(c *ui.Context) {
			stage := ui.Box(c.Key("stage")).Fill().Clip().Background(ui.RGB(0, 0, 0))
			stage.Children(func() { a.renderStageVideo(c, vp, stage, 0) })
		}, 300, 160)
		tt.Frame()
		tt.Advance(1300 * time.Millisecond)
		tt.Frame()
		if a.effectiveVideoZoom() <= 1 {
			t.Fatalf("mirrored %v: no crop, zoom %v", flipH, a.effectiveVideoZoom())
		}
		return a.dyZoom().panX
	}
	plain, mirrored := panFor(false), panFor(true)
	if plain == 0 || mirrored != -plain {
		t.Fatalf("pan %v unmirrored, %v mirrored; want opposite, nonzero", plain, mirrored)
	}
}
