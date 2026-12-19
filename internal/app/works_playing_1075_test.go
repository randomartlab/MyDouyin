package app

import (
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// worksPlayingGrid shows TA的作品 with six works, the second playing, and
// settles the panel's motion.
func worksPlayingGrid(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	tt := newTester(a)
	works := make([]dy.Video, 6)
	for i := range works {
		works[i] = dy.Video{ID: fmt.Sprint("w", i), AuthorID: "au", Author: "作者", Desc: fmt.Sprint("作品", i)}
	}
	sh := &sheet{done: true, v: works[1], tab: sheetTabAuthor}
	f := sh.feed(sheetTabAuthor)
	f.items, f.done, f.profile = works, true, &dy.User{}
	a.sheet = sh
	for range 3 {
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
	}
	tt.Frame()
	return a, tt
}

// cellBounds is the card of TA的作品 labelled desc.
func cellBounds(t *testing.T, tt *ui.Tester, desc string) ui.Rect {
	t.Helper()
	info, ok := tt.Access(desc)
	if !ok || info.Bounds.W == 0 {
		t.Fatalf("no card %q on screen", desc)
	}
	return info.Bounds
}

// region is r of the window's picture, in device pixels.
func region(tt *ui.Tester, r ui.Rect) (*image.RGBA, image.Rectangle) {
	img := tt.Image()
	s := float32(img.Bounds().Dx()) / 1100
	return img, image.Rect(int(r.X*s), int(r.Y*s), int((r.X+r.W)*s), int((r.Y+r.H)*s))
}

// luminance is the mean brightness of r, 0 to 255.
func luminance(tt *ui.Tester, r ui.Rect) float64 {
	img, px := region(tt, r)
	var sum, n float64
	for y := px.Min.Y; y < px.Max.Y; y++ {
		for x := px.Min.X; x < px.Max.X; x++ {
			c := img.RGBAAt(x, y)
			sum += 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
			n++
		}
	}
	return sum / n
}

// brightPixels counts the near white pixels of r.
func brightPixels(tt *ui.Tester, r ui.Rect) int {
	img, px := region(tt, r)
	n := 0
	for y := px.Min.Y; y < px.Max.Y; y++ {
		for x := px.Min.X; x < px.Max.X; x++ {
			if c := img.RGBAAt(x, y); c.R > 220 && c.G > 220 && c.B > 220 {
				n++
			}
		}
	}
	return n
}

// flat reports whether r is one even color, nothing drawn on it.
func flat(tt *ui.Tester, r ui.Rect) bool {
	img, px := region(tt, r)
	first := img.RGBAAt(px.Min.X, px.Min.Y)
	for y := px.Min.Y; y < px.Max.Y; y++ {
		for x := px.Min.X; x < px.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if d := int(c.R) + int(c.G) + int(c.B) - int(first.R) - int(first.G) - int(first.B); d > 30 || d < -30 {
				return false
			}
		}
	}
	return true
}

// snapshot is r's pixels, to tell whether a drawing moved.
func snapshot(tt *ui.Tester, r ui.Rect) string {
	img, px := region(tt, r)
	var b strings.Builder
	for y := px.Min.Y; y < px.Max.Y; y++ {
		for x := px.Min.X; x < px.Max.X; x++ {
			c := img.RGBAAt(x, y)
			b.Write([]byte{c.R, c.G, c.B})
		}
	}
	return b.String()
}

// accentAt reports whether the pixel at x, y is the theme's accent.
func accentAt(tt *ui.Tester, x, y float32) bool {
	img, px := region(tt, ui.Rect{X: x, Y: y, W: 1, H: 1})
	got := img.RGBAAt(px.Min.X, px.Min.Y)
	want := pal.accent
	near := func(a, b uint8) bool { d := int(a) - int(b); return d > -40 && d < 40 }
	return near(got.R, want.R) && near(got.G, want.G) && near(got.B, want.B)
}

// #1075: The card playing in TA的作品 stands out from the rest at a glance:
// darker, ringed in the accent, with bars over 播放中; no other card has any
// of it.
func TestWorksPlayingCardStandsOut(t *testing.T) {
	_, tt := worksPlayingGrid(t)
	shot(t, tt, "works-playing-1075.png")
	n := 0
	for _, s := range tt.Texts() {
		if s == "播放中" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("播放中 shows %d times, want once: %q", n, tt.Texts())
	}
	playing, other := cellBounds(t, tt, "作品1"), cellBounds(t, tt, "作品0")
	label, _ := tt.Find("播放中")
	if label.X < playing.X || label.X+label.W > playing.X+playing.W || label.Y < playing.Y || label.Y+label.H > playing.Y+playing.H {
		t.Fatalf("播放中 at %+v, outside the card playing %+v", label, playing)
	}
	top := func(r ui.Rect) ui.Rect { return ui.Rect{X: r.X + 6, Y: r.Y + 6, W: r.W - 12, H: r.H / 4} }
	if lp, lo := luminance(tt, top(playing)), luminance(tt, top(other)); lp > lo*0.6 {
		t.Fatalf("the card playing is %.0f bright, the next %.0f: not darker enough to stand out", lp, lo)
	}
	if !accentAt(tt, playing.X+1, playing.Y+playing.H/2) || accentAt(tt, other.X+1, other.Y+other.H/2) {
		t.Fatal("the accent ring should edge the card playing and no other")
	}
	bars := ui.Rect{X: label.X + label.W/2 - 10, Y: label.Y - 22, W: 20, H: 18}
	if n := brightPixels(tt, bars); n < 20 {
		t.Fatalf("no bars over 播放中: %d bright pixels", n)
	}
	otherBars := bars
	otherBars.X += other.X - playing.X
	if !flat(tt, otherBars) {
		t.Fatal("bars on a card not playing")
	}
}

// #1075: The bars bounce while the video plays, repainting on their own, and
// stand still asking for no frames while it is paused.
func TestWorksPlayingBarsMoveOnlyWhilePlaying(t *testing.T) {
	a, tt := worksPlayingGrid(t)
	label, _ := tt.Find("播放中")
	bars := ui.Rect{X: label.X + label.W/2 - 10, Y: label.Y - 22, W: 20, H: 18}
	before := snapshot(tt, bars)
	if !tt.FramePending() {
		t.Fatal("playing, the bars ask for no frame")
	}
	tt.Advance(130 * time.Millisecond)
	tt.Frame()
	if snapshot(tt, bars) == before {
		t.Fatal("playing, the bars did not move")
	}

	a.paused = true
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	still := snapshot(tt, bars)
	if tt.FramePending() {
		t.Fatal("paused, the bars still ask for frames")
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if snapshot(tt, bars) != still {
		t.Fatal("paused, the bars moved")
	}
	if !tt.HasText("播放中") {
		t.Fatal("paused, 播放中 went")
	}
}

func TestWorksPlayingBarHeights(t *testing.T) {
	at := time.Unix(1786357800, 0)
	if playingBarHeights(at, false) != playingBarHeights(at.Add(time.Second), false) {
		t.Fatal("still bars change with time")
	}
	a, b := playingBarHeights(at, true), playingBarHeights(at.Add(70*time.Millisecond), true)
	if a == b {
		t.Fatal("moving bars stay put")
	}
	for _, h := range [][3]float32{a, b, playingBarHeights(at, false)} {
		for _, f := range h {
			if f < 0.3 || f > 1 {
				t.Fatalf("bar height %v out of 0.3..1", f)
			}
		}
	}
}
