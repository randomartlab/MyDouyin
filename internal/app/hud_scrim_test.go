package app

import (
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAlbumCaptionProgressSeam(t *testing.T) {
	v := albumVideo("album", 2, "")
	v.Desc = "标题"
	a, tt, _ := newAlbumApp(t, v)
	a.photos.m[v.Album.Photos[0].URL] = solidCover(color.RGBA{255, 255, 255, 255})
	tt.Advance(time.Second)
	tt.Frame()
	tt.Frame()
	bar, ok := tt.Find("图片进度")
	if !ok {
		t.Fatal("missing album progress")
	}
	img := tt.Image()
	x, y := int(bar.X+bar.W/2), int(bar.Y)
	above, below := int(img.RGBAAt(x, y-2).R), int(img.RGBAAt(x, y+2).R)
	if above < 80 || above > 180 || above-below > 12 || below-above > 12 {
		t.Fatalf("white photo across caption/progress seam: %d -> %d", above, below)
	}
}

func TestExpandedCaptionKeepsPictureBright(t *testing.T) {
	p := stub("推荐", 1)
	s := p.list[0]
	s.v.Desc = strings.Repeat("标题 #旅行\n", 32)
	a := withRoots(&app{pages: []*page{p}})
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Size(640, 480).Background(white).Children(func() {
			a.caption(c, p, s, 480, 1, true)
		})
	}, 640, 480)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("展开"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("收起"); !ok {
		t.Fatal("caption did not expand")
	}
	img := tt.Image()
	for _, x := range []int{320, 600} {
		if px := img.RGBAAt(x, 400); px.R != 255 {
			t.Errorf("expanded caption darkened empty picture at x=%d: %v", x, px)
		}
	}
}
