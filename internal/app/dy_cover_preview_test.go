package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// coverFeed is 推荐 as covers, each with a poster, card 2's caption long.
func coverFeed(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	a, tt := feedApp(t, 6)
	for i, s := range a.feed.list {
		s.v.Poster = fmt.Sprintf("https://cdn.invalid/poster%d.png", i)
	}
	a.feed.list[2].v.Desc = "推荐视频2 " + strings.Repeat("一段很长很长的视频文案，", 30)
	a.setFeedGrid(true)
	tt.Frame()
	return a, tt
}

func rightClickCard(t *testing.T, tt *ui.Tester, desc string) {
	t.Helper()
	r, ok := tt.Find(desc)
	if !ok {
		t.Fatalf("no card %s: %q", desc, tt.Texts())
	}
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
}

func TestDyCoverPreviewLayout(t *testing.T) {
	for _, tc := range []struct {
		name                string
		w, h, iw, ih, turns int
		long                bool
	}{
		{"landscape", 1100, 760, 160, 90, 0, false},
		{"portrait", 1100, 760, 90, 160, 0, true},
		{"quarter", 1100, 760, 160, 90, 1, false},
		{"three-quarters", 480, 360, 90, 160, 3, true},
		{"small", 480, 400, 90, 160, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := stub("推荐", 1)
			p.grid = true
			s := p.list[0]
			s.v.ID, s.v.Poster, s.v.Desc = "v", "poster", "海边日落"
			if tc.long {
				s.v.Desc += strings.Repeat("傍晚的海面泛着金光，远处的渔船正驶向港口。", 24)
			}
			cover := image.NewRGBA(image.Rect(0, 0, tc.iw, tc.ih))
			draw.Draw(cover, cover.Bounds(), image.NewUniform(color.RGBA{R: 220, G: 90, B: 45, A: 255}), image.Point{}, draw.Src)
			a := withRoots(&app{pages: []*page{p}, img: newImages(nil, nil)})
			a.markNotInterested = func(string) error { return nil }
			a.img.m["@full:"+s.v.Poster] = &picture{bmp: ui.NewBitmap(cover)}
			a.openDyPreview(p, s)
			tt := ui.NewTester(a.dyPreviewDialog, tc.w, tc.h)
			for range tc.turns {
				tt.Key(0, ui.KeyR)
				tt.Frame()
			}
			tt.Frame()
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing %s", label)
				}
				return r
			}
			panel, close := find("视频快捷预览"), find("关闭快捷预览")
			right, bottom := panel.X+panel.W, panel.Y+panel.H
			if panel.X < 0 || panel.Y < 0 || right > float32(tc.w) || bottom > float32(tc.h) || close.Y > panel.Y+12 || close.X+close.W < right-12 {
				t.Fatalf("panel %+v, close %+v", panel, close)
			}
			// Measure the rendered cover down the middle and across both edges.
			img := tt.Image()
			painted := func(x, y int) bool {
				px := img.RGBAAt(x, y)
				return px.R > 190 && px.B < 70
			}
			end := int(panel.Y) + 2
			for end < tc.h && painted(tc.w/2, end) {
				end++
			}
			height := float32(end) - panel.Y
			ratio := float32(tc.iw) / float32(tc.ih)
			if tc.turns%2 == 1 {
				ratio = 1 / ratio
			}
			if math.Abs(float64(height*ratio-panel.W)) > 3 || !painted(int(panel.X)+3, tc.h/2) || !painted(int(right)-3, tc.h/2) {
				t.Fatalf("cover height %.1f at ratio %.3f does not fill %+v", height, ratio, panel)
			}
			caption := find(s.v.Desc)
			prev := caption.X + caption.W
			for _, label := range []string{"镜像与旋转", "不感兴趣", "复制链接", "下载封面"} {
				b := find(label)
				if b.X < prev || b.X+b.W > right || b.Y < float32(end) || b.Y+b.H > bottom {
					t.Fatalf("%s outside footer or overlapping: %+v, caption %+v, panel %+v", label, b, caption, panel)
				}
				prev = b.X + b.W
			}
			footer := bottom - float32(end)
			if footer > 96 || !tc.long && (footer > 52 || caption.H > 24) || height < 2*footer {
				t.Fatalf("footer %.1f, caption %+v and cover height %.1f", footer, caption, height)
			}
			if tc.long {
				// Find returns the clipped viewport, so compare the visible text
				// inside it, excluding the scrollbar on the right.
				textPixels := func() []byte {
					r := image.Rect(0, 0, int(caption.W)-10, int(caption.H))
					text := image.NewRGBA(r)
					draw.Draw(text, r, tt.Image(), image.Pt(int(caption.X), int(caption.Y)), draw.Src)
					return text.Pix
				}
				before := textPixels()
				tt.Scroll(caption.X+10, bottom-20, 0, 90)
				tt.Frame()
				if bytes.Equal(before, textPixels()) || find("视频快捷预览") != panel {
					t.Fatal("long caption did not scroll independently")
				}
			}
		})
	}
}

// #917: a right click on a card opens its preview with the whole caption,
// playing nothing; with the preview turned off it opens the old menu.
func TestDyPreviewOpensOrFallsBack(t *testing.T) {
	t.Parallel()
	a, tt := coverFeed(t)
	desc := a.feed.list[2].v.Desc
	before := countText(tt, desc)
	rightClickCard(t, tt, desc)
	shot(t, tt, "dy-cover-preview.png")
	if !a.dyPreview.open || a.dyPreview.slot != a.feed.list[2] || a.feed.plays() || len(tt.Menu()) != 0 {
		t.Fatalf("right click: open %v, plays %v, menu %q", a.dyPreview.open, a.feed.plays(), tt.Menu())
	}
	if countText(tt, desc) <= before || !tt.HasText("镜像与旋转") || !tt.HasText("复制链接") || !tt.HasText("下载封面") {
		t.Fatalf("preview lacks its caption or actions: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	a.dyPreview.off = true
	tt.Frame()
	rightClickCard(t, tt, "推荐视频1")
	if a.dyPreview.open || !slices.Contains(tt.Menu(), "下载封面") {
		t.Fatalf("turned off: preview open %v, menu %q", a.dyPreview.open, tt.Menu())
	}
	tt.CloseMenu()
}

// #917: R turns the cover a quarter clockwise, held a quarter each
// rotationHoldDelay, and Shift+R sets it upright and unmirrored; 镜像与旋转's
// menu turns and mirrors it as it shows on screen.
func TestDyPreviewOrientation(t *testing.T) {
	t.Parallel()
	a, tt := coverFeed(t)
	rightClickCard(t, tt, "推荐视频1")
	d := &a.dyPreview
	tt.Key(0, ui.KeyR)
	tt.Frame()
	if d.turns != 1 {
		t.Fatalf("R: %d quarters", d.turns)
	}
	tt.KeyDown(ui.KeyR)
	tt.Frame()
	tt.KeyRepeat(0, ui.KeyR)
	tt.Frame()
	if d.turns != 2 {
		t.Fatalf("R held briefly: %d quarters, want 2", d.turns)
	}
	tt.Advance(rotationHoldDelay)
	tt.KeyRepeat(0, ui.KeyR)
	tt.Frame()
	tt.KeyUp(ui.KeyR)
	if d.turns != 3 || a.videoRotation.turns != 0 {
		t.Fatalf("R held: %d quarters, the stage's video turned %d", d.turns, a.videoRotation.turns)
	}
	d.flipH = true
	tt.Key(ui.Shift, ui.KeyR)
	tt.Frame()
	if d.turns != 0 || d.flipH {
		t.Fatalf("Shift+R: %d quarters, mirrored %v", d.turns, d.flipH)
	}

	choose := func(label string) {
		t.Helper()
		for _, l := range []string{"镜像与旋转", label} {
			if err := tt.Click(l); err != nil {
				t.Fatalf("%s: %v; texts %q", l, err, tt.Texts())
			}
			tt.Frame()
		}
	}
	for _, step := range []struct {
		label        string
		turns        int
		flipH, flipV bool
	}{
		{"逆时针旋转 90°", 3, false, false},
		{"旋转 180°", 1, false, false},
		{"顺时针旋转 90°", 2, false, false},
		{"水平镜像翻转", 2, true, false},
		{"顺时针旋转 90°", 3, true, false},
		{"水平镜像翻转", 3, true, true}, // turned a quarter, side to side is the cover's top to bottom
		{"垂直镜像翻转", 3, false, true},
		{"恢复默认方向", 0, false, false},
	} {
		choose(step.label)
		if d.turns != step.turns || d.flipH != step.flipH || d.flipV != step.flipV || d.menu {
			t.Fatalf("%s: %d quarters, mirrored %v/%v, menu %v; want %+v", step.label, d.turns, d.flipH, d.flipV, d.menu, step)
		}
	}
	if !d.open {
		t.Fatal("the menu closed the preview")
	}
}

// #917: 复制链接 copies the video's page, 下载封面 saves its poster, and
// 不感兴趣 tells Douyin, closes the preview and takes the card away.
func TestDyPreviewActions(t *testing.T) {
	dir := coverTestDir(t)
	data := makeJPEG(6, 7)
	client, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/poster3.png" {
			http.Error(w, "wrong image", http.StatusNotFound)
			return
		}
		_, _ = w.Write(data)
	})
	oldCopy := copyText
	defer func() { copyText = oldCopy }()
	var copied []string
	copyText = func(s string) error { copied = append(copied, s); return nil }

	a, tt := coverFeed(t)
	a.c = client
	sent := make(chan string, 1)
	a.markNotInterested = func(id string) error { sent <- id; return nil }
	rightClickCard(t, tt, "推荐视频3")
	if err := tt.Click("复制链接"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Equal(copied, []string{"https://www.douyin.com/video/v3"}) || a.toast != "已复制视频链接" && !tt.HasText("已复制视频链接") {
		t.Fatalf("copied %q, toast %q", copied, a.toast)
	}
	if err := tt.Click("下载封面"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "抖音-推荐视频3-v3.jpg")
	waitUntil(t, a, tt, "saved cover", func() bool { return tt.HasText("已保存封面：" + path) })
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) || !a.dyPreview.open {
		t.Fatalf("saved %v, preview open %v", err, a.dyPreview.open)
	}

	if err := tt.Click("不感兴趣"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := <-sent; got != "v3" {
		t.Fatalf("marked %q, want v3", got)
	}
	if _, shown := tt.Find("推荐视频3"); a.dyPreview.open || len(a.feed.list) != 5 || shown || a.feed.plays() {
		t.Fatalf("after 不感兴趣: open %v, %d cards, plays %v", a.dyPreview.open, len(a.feed.list), a.feed.plays())
	}
}

// #917: Escape, ×, and a click beside the preview each close it and
// nothing else: the grid stays, playing nothing.
func TestDyPreviewDismiss(t *testing.T) {
	t.Parallel()
	a, tt := coverFeed(t)
	for _, dismiss := range []func(){
		func() { tt.Key(0, ui.KeyEscape) },
		func() {
			if err := tt.Click("关闭快捷预览"); err != nil {
				t.Fatal(err)
			}
		},
		func() { tt.ClickAt(6, 890) },
	} {
		rightClickCard(t, tt, "推荐视频1")
		if !a.dyPreview.open {
			t.Fatal("no preview")
		}
		dismiss()
		tt.Frame()
		if a.dyPreview.open || a.feed.plays() || !a.feedGrid() || len(a.pages) != 1 {
			t.Fatalf("dismissed: open %v, plays %v, grid %v, %d pages", a.dyPreview.open, a.feed.plays(), a.feedGrid(), len(a.pages))
		}
	}
}
