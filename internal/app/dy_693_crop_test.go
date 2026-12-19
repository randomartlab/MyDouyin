package app

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/media"
	"github.com/egoist/mygo/ui"
)

func pkPicture(box image.Rectangle, gray uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 120, 200))
	for y := range 200 {
		for x := range 120 {
			g := gray + uint8((x+y)%5)
			c := color.RGBA{g, g, g, 255}
			if image.Pt(x, y).In(box) {
				c = color.RGBA{180 + uint8(x%70), uint8(y % 80), 90, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestDyScaleContentBounds(t *testing.T) {
	full := image.Rect(0, 0, 120, 200)
	for _, tc := range []struct {
		name string
		box  image.Rectangle
		gray uint8
	}{
		{"black", image.Rect(0, 45, 120, 155), 0},
		{"gray PK", image.Rect(0, 55, 120, 125), 46},
		{"sides", image.Rect(18, 0, 96, 200), 0},
		{"asymmetric", image.Rect(10, 28, 100, 112), 57},
		{"watermark", image.Rect(0, 45, 120, 145), 38},
		{"full bleed", full, 0},
		{"sliver", image.Rect(0, 96, 120, 104), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := pkPicture(tc.box, tc.gray)
			want := tc.box
			switch tc.name {
			case "black":
				for _, bar := range []image.Rectangle{image.Rect(0, 0, 120, 45), image.Rect(0, 155, 120, 200)} {
					draw.Draw(img, bar, image.Black, image.Point{}, draw.Src)
				}
			case "watermark":
				draw.Draw(img, image.Rect(2, 3, 14, 16), image.White, image.Point{}, draw.Src)
			case "sliver":
				want = full
			}
			if got := detectContentBounds(img); got != want {
				t.Fatalf("got %v, want %v", got, want)
			}
		})
	}
}

type pkDecoder struct{ quadrantVideo }

func (pkDecoder) Seek(at time.Duration) (time.Duration, error) { return at, nil }

func TestDyScaleSmartCropStability(t *testing.T) {
	frame := pkPicture(image.Rect(10, 30, 110, 110), 46)
	player, err := media.NewSourcePlayer(pkDecoder{quadrantVideo{frame}})
	if err != nil {
		t.Fatal(err)
	}
	defer player.Close()
	vp := &streamPlayer{engine: player, paused: true}
	a := &app{}
	a.dyZoom().crop = &dyCropState{}
	tt := ui.NewTester(func(c *ui.Context) {
		stage := ui.Box(c.Key("stage")).Fill().Clip().Background(ui.RGB(0, 0, 0))
		stage.Children(func() { a.renderStageVideo(c, vp, stage, 0) })
	}, 300, 160)
	tt.Frame()
	if a.effectiveVideoZoom() != 1 {
		t.Fatal("cropped a single sample")
	}
	tt.Advance(1300 * time.Millisecond)
	tt.Frame()
	img := tt.Image()
	if a.effectiveVideoZoom() != 2.5 || a.dyZoom().panY != 60 {
		t.Fatalf("asymmetric crop %+v", a.dyZoom())
	}
	for _, pt := range []image.Point{{52, 2}, {248, 157}} {
		if img.RGBAAt(pt.X, pt.Y).R < 170 {
			t.Fatalf("missing content at %v", pt)
		}
	}
	if img.RGBAAt(45, 80).R != 0 {
		t.Fatal("encoded gray border leaked outside content")
	}
	for _, box := range []image.Rectangle{image.Rect(10, 31, 110, 111), frame.Rect, frame.Rect} {
		copy(frame.Pix, pkPicture(box, 46).Pix)
		tt.Advance(1300 * time.Millisecond)
		tt.Frame()
		if box.Min.Y == 31 && a.dyZoom().panY != 60 {
			t.Fatal("one-pixel change moved content")
		}
	}
	if a.effectiveVideoZoom() != 1 || a.dyZoom().panY != 0 {
		t.Fatal("did not return to fit after PK ended")
	}
}

func TestDyZoomLiveControlsAndDrag(t *testing.T) {
	p := stub("推荐", 2)
	p.list[0].v.Live = &dy.Live{RoomID: "693"}
	img := pkPicture(image.Rect(0, 60, 120, 140), 45)
	player, err := media.NewSourcePlayer(pkDecoder{quadrantVideo{img}})
	if err != nil {
		t.Fatal(err)
	}
	defer player.Close()
	p.list[0].vp = &streamPlayer{engine: player, room: true, paused: true}
	a := withRoots(&app{pages: []*page{p}, paused: true})
	tt := newTester(a)
	tt.Frame()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
		tt.Frame()
	}
	click("画面：适应")
	click("放大一级")
	click("放大一级")
	click("缩小一级")
	if a.effectiveVideoZoom() != 1.1 {
		t.Fatalf("zoom %v", a.effectiveVideoZoom())
	}
	click("上")
	click("左")
	if a.dyZoom().panX != -24 || a.dyZoom().panY != -24 {
		t.Fatalf("pan %+v", a.dyZoom())
	}
	click("下")
	click("右")
	if a.dyZoom().panX != 0 || a.dyZoom().panY != 0 {
		t.Fatal("opposing pan steps did not cancel")
	}
	click("重置缩放")
	if a.effectiveVideoZoom() != 1 {
		t.Fatal("reset did not restore fit")
	}
	click("200%")
	tt.Press(500, 300)
	tt.Move(525, 365)
	tt.Release(532, 378)
	tt.Frame()
	if p.idx != 0 || !a.paused || a.dyZoom().panX != 32 || a.dyZoom().panY != 78 {
		t.Fatalf("drag switched or paused live stream: index %d paused %v zoom %+v", p.idx, a.paused, a.dyZoom())
	}
	click("画面：200%")
	click("智能去黑边")
	if a.dyZoom().crop == nil {
		t.Fatal("auto crop not enabled")
	}
	click("画面：智能去黑边")
	click("智能去黑边")
	if a.dyZoom().crop != nil || a.effectiveVideoZoom() != 1 {
		t.Fatal("auto crop not disabled")
	}
}
