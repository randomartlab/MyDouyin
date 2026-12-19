package app

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"slices"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

// openBiliPost opens post from 动态's 综合 in a Bilibili test app whose
// pictures are pic, and returns the picture URLs asked for.
func openBiliPost(t *testing.T, post bili.Video, pic []byte) (*app, *ui.Tester, func() []string) {
	t.Helper()
	a, tt, asked := showBiliPost(t, post, pic)
	if err := tt.Click(post.Title); err != nil {
		t.Fatal(err)
	}
	return a, tt, asked
}

// showBiliPost shows post's card in 动态's 综合, as openBiliPost does
// before it opens it.
func showBiliPost(t *testing.T, post bili.Video, pic []byte) (*app, *ui.Tester, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	svc := &biliPostService{stubBiliService: &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 1, Name: "我"},
		fetchImageFn: func(u string) ([]byte, error) {
			mu.Lock()
			asked = append(asked, u)
			mu.Unlock()
			return pic, nil
		},
	}}
	svc.dynamicFn = func(_ context.Context, q bili.DynamicQuery) (bili.DynamicPage, error) {
		if !q.All {
			return bili.DynamicPage{}, nil
		}
		return bili.DynamicPage{Items: []bili.Video{post}}, nil
	}
	a, tt, _ := newBiliTestApp(t, svc)
	tt.SetSize(1280, 850)
	a.switchMode(modeBili)
	a.biliSelectRoot(biliRootDynamic)
	waitUntil(t, a, tt, "综合", func() bool { return tt.HasText("综合") })
	if err := tt.Click("综合"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, post.Title, func() bool { return tt.HasText(post.Title) })
	return a, tt, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
}

func biliTestPicture(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8(y * 255 / h), G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// #740: a post's long picture keeps its width in the post and in the
// preview, which opens it at a width to read it by, top first, scrolls it
// with the wheel and zooms it with Cmd and the wheel or a pinch.
func TestBiliPostLongPictureReadsAtFullWidth(t *testing.T) {
	t.Parallel()
	const long = "https://i0.hdslb.com/bfs/new_dyn/long.png"
	post := bili.Video{Title: "长图礼包", Owner: bili.Author{MID: 23, Name: "异环"}, Cover: long, Dynamic: &bili.DynamicPost{
		ID: "41", Kind: "draw", CommentType: 11, CommentOID: 91, Title: "长图礼包", Text: "长图正文", Pictures: []string{long},
	}}
	a, tt, asked := openBiliPost(t, post, biliTestPicture(t, 300, 3000))

	// Bounded by its longer side, as before, it was 240×2400.
	waitUntil(t, a, tt, "the long picture decoded", func() bool {
		p := a.bili.img.m["@read:"+long]
		if p == nil || p.bmp == nil {
			return false
		}
		w, h := p.bmp.Size()
		return w == 300 && h == 3000
	})
	if !slices.Contains(asked(), long) {
		t.Fatalf("asked %v, want the original %s", asked(), long)
	}

	if err := tt.Click("查看原图 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	v := &a.picViewer
	canvas, ok := tt.Access("切换图片缩放")
	if !v.open || !ok || canvas.Bounds.W < 590 || canvas.Bounds.H < 600 {
		t.Fatalf("long picture preview %v (open %v)", canvas.Bounds, v.open)
	}
	top := v.panY
	if top <= 0 {
		t.Fatalf("preview opened at %v, not its top", top)
	}
	cx, cy := canvas.Bounds.X+canvas.Bounds.W/2, canvas.Bounds.Y+canvas.Bounds.H/2
	tt.Scroll(cx, cy, 0, 300)
	tt.Frame()
	if v.panY != top-300 || v.zoom != 1 {
		t.Fatalf("wheel: pan %v zoom %v, want pan %v zoom 1", v.panY, v.zoom, top-300)
	}
	tt.HoldModifiers(ui.Cmd)
	tt.Scroll(cx, cy, 0, -80)
	tt.HoldModifiers(0)
	tt.Frame()
	if v.zoom <= 1 {
		t.Fatalf("Cmd+wheel zoom %v", v.zoom)
	}
	z := v.zoom
	tt.Pinch(cx, cy, 1.5)
	tt.Frame()
	if v.zoom <= z {
		t.Fatalf("pinch zoom %v after %v", v.zoom, z)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if v.open || !tt.HasText("长图正文") {
		t.Fatal("Esc did not close just the preview")
	}
}

// #740: a post's pictures in a row of two ask the CDN for squares the cell
// fills on a 2x display, not the 600 px a 3-across row takes.
func TestBiliPostPictureRowAsksForItsWidth(t *testing.T) {
	t.Parallel()
	pics := []string{"https://i0.hdslb.com/bfs/new_dyn/a.jpg", "https://i0.hdslb.com/bfs/new_dyn/b.jpg"}
	post := bili.Video{Title: "两张图", Owner: bili.Author{MID: 23, Name: "异环"}, Cover: pics[0], Dynamic: &bili.DynamicPost{
		ID: "42", Kind: "draw", CommentType: 11, CommentOID: 91, Title: "两张图", Text: "两张图正文", Pictures: pics,
	}}
	a, tt, asked := openBiliPost(t, post, biliTestPicture(t, 64, 64))
	want := pics[1] + "@1000w_1000h_1c.jpg"
	waitUntil(t, a, tt, want, func() bool { return slices.Contains(asked(), want) })
}
