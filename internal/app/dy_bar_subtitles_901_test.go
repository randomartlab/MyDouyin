package app

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// portraitGreen is a 9:16 video of one green frame, which fills the stage's
// height as most Douyin videos do.
type portraitGreen struct{}

func (portraitGreen) Next() (ui.VideoFrame, error) {
	img := image.NewRGBA(image.Rect(0, 0, 90, 160))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{0, 255, 0, 255}), image.Point{}, draw.Src)
	return ui.VideoFrame{Image: img}, nil
}
func (portraitGreen) Rewind() error { return nil }

// #901: subtitles sit at the bottom of the picture. With 沉浸播放 off the bar
// stays through playback, so it sits under the picture instead of over its
// bottom; in 沉浸播放, the default, and in 清屏 it idles out and the picture
// keeps the whole stage.
func TestDouyinBarLeavesSubtitlesUncovered(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	s := p.list[0]
	s.v.Duration = time.Minute
	vp, err := ui.NewVideoPlayer(portraitGreen{})
	if err != nil {
		t.Fatal(err)
	}
	s.loading, s.vp = false, vp
	a := withRoots(&app{pages: []*page{p}})
	tt := newTester(a)
	settle := func() {
		tt.Advance(controlsHideAfter + 300*time.Millisecond)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
	}
	tt.Move(500, 300)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	bar, ok := tt.Find("进度")
	if !ok {
		t.Fatal("no bar at first")
	}
	x := bar.X + bar.W/2
	// pictureBottom is the lowest row, in DIPs, the picture paints in the
	// column under the bar's middle.
	pictureBottom := func() float32 {
		img := tt.Image()
		scale := float32(img.Rect.Dx()) / 1100
		px := int(x * scale)
		for y := img.Rect.Max.Y - 1; y >= img.Rect.Min.Y; y-- {
			c := img.RGBAAt(px, y)
			if int(c.G) > 60 && int(c.G) > 2*int(c.R)+20 && int(c.G) > 2*int(c.B)+20 {
				return float32(y+1) / scale
			}
		}
		return 0
	}
	full := pictureBottom()
	if full < bar.Y+bar.H {
		t.Fatalf("沉浸播放: picture ends at %.0f, above the bar %+v: the stage should be all picture", full, bar)
	}

	// 沉浸播放, the default: idle, the bar goes and the picture shows whole.
	settle()
	if _, ok := tt.Find("进度"); ok {
		t.Fatal("沉浸播放: the bar should idle out during playback")
	}
	if got := pictureBottom(); got != full {
		t.Fatalf("沉浸播放 idle: picture ends at %.0f, want %.0f", got, full)
	}

	// 沉浸播放 off: the bar stays, under the picture.
	a.keepOverlay = true
	tt.Frame()
	settle()
	bar, ok = tt.Find("进度")
	if !ok {
		t.Fatal("沉浸播放 off: the bar should stay")
	}
	if got := pictureBottom(); got > bar.Y+0.5 || got < full-100 {
		t.Fatalf("沉浸播放 off: picture ends at %.0f, bar %+v: the bar covers the picture's bottom (full %.0f)", got, bar, full)
	}

	// 网页全屏 too.
	a.theater = true
	tt.Frame()
	tt.Frame()
	bar, ok = tt.Find("进度")
	if !ok {
		t.Fatal("网页全屏 with 沉浸播放 off: the bar should stay")
	}
	if got := pictureBottom(); got > bar.Y+0.5 {
		t.Fatalf("网页全屏 with 沉浸播放 off: picture ends at %.0f, bar %+v", got, bar)
	}
	a.theater = false

	// 清屏 leaves the video alone: the bar idles out and the picture fills.
	a.setClear(true)
	tt.Frame()
	settle()
	if _, ok := tt.Find("进度"); ok {
		t.Fatal("清屏: the bar should idle out")
	}
	if got := pictureBottom(); got != full {
		t.Fatalf("清屏: picture ends at %.0f, want %.0f", got, full)
	}
}
