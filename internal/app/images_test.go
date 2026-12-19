package app

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"sync/atomic"
	"testing"
	"time"
)

// A picture loads once however often it is asked for, a failed one is not
// asked for again, and a full cache keeps recent pictures ahead of older ones.
func TestImages(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	var fetches atomic.Int32
	done := make(chan func(), 1000)
	im := newImages(func(url string) ([]byte, error) {
		fetches.Add(1)
		if url == "bad" {
			return nil, errors.New("404")
		}
		return buf.Bytes(), nil
	}, func(fn func()) { done <- fn })
	settle := func(n int) {
		for range n {
			(<-done)()
		}
	}

	if im.get("a") != nil || im.get("a") != nil || im.get("bad") != nil {
		t.Fatal("a picture before it loaded")
	}
	settle(2)
	if im.get("a") == nil || im.get("bad") != nil {
		t.Fatal("after loading: a missing, or bad there")
	}
	if n := fetches.Load(); n != 2 {
		t.Fatalf("%d fetches for a, a, bad, a, bad", n)
	}

	im.sweep() // few pictures: all stay
	for i := range keepPictures + 10 {
		im.get(fmt.Sprint("k", i))
		settle(1)
	}
	im.get("a")
	im.sweep()
	im.get("a")
	im.get("k0")
	im.sweep()
	if len(im.m) != keepPictures || im.m["a"] == nil || im.m["bad"] != nil {
		t.Fatalf("after sweeping %d pictures", len(im.m))
	}
	var none *images
	if none.get("a") != nil {
		t.Fatal("a nil images had a picture")
	}
	none.sweep()
}

func TestFeedCoversSurvivePlaybackAndTabSwitch(t *testing.T) {
	const perTab = 20
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
	a.initFeedImages()
	raw := makeJPEG(640, 480)
	var fetches atomic.Int32
	a.img.fetch = func(string) ([]byte, error) { fetches.Add(1); return raw, nil }
	a.follow, a.friends = stub("关注", perTab), stub("朋友", perTab)
	for _, p := range []*page{a.follow, a.friends} {
		p.grid = true
		for i, s := range p.list {
			s.v.ID = fmt.Sprintf("%s%d", p.title, i)
			s.v.Desc, s.v.Cover = s.v.ID, "https://p3-pc-sign.douyinpic.com/"+s.v.ID+".webp"
		}
	}
	tt := newTesterSized(a, 2000, 1680)
	show := func(p *page) {
		t.Helper()
		a.root(p)
		tt.Frame()
		waitUntil(t, a, tt, p.title, func() bool {
			for _, s := range p.list {
				if pic := a.img.m[s.v.Cover]; pic == nil || pic.bmp == nil {
					return false
				}
			}
			return true
		})
	}
	check := func(p *page) {
		t.Helper()
		tt.Frame()
		for _, s := range p.list {
			if a.img.getSized(s.v.Cover, coverEdge) == nil {
				t.Fatalf("%s cover missing on return to %s", s.v.ID, p.title)
			}
		}
	}
	show(a.follow)
	if err := tt.Click("关注0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.follow.playing {
		t.Fatal("card did not open")
	}
	a.back()
	check(a.follow)
	show(a.friends)
	a.root(a.follow)
	check(a.follow)
	a.root(a.friends)
	check(a.friends)
	if got := fetches.Load(); got != 2*perTab {
		t.Fatalf("%d fetches for %d covers", got, 2*perTab)
	}
}

func TestFeedCoverSignedURL(t *testing.T) {
	const base = "https://p3-pc-sign.douyinpic.com/tos-cn/item~tplv-cover.webp?"
	const expired = base + "x-expires=0&x-signature=expired&l=0"
	const first = base + "x-expires=1&x-signature=old&l=1"
	const next = "https://p9-pc-sign.douyinpic.com/tos-cn/item~tplv-cover.webp?x-expires=2&x-signature=new&l=2"
	a := &app{cacheDir: t.TempDir(), posted: make(chan func(), 4)}
	a.initFeedImages()
	var fetches atomic.Int32
	raw := makeJPEG(320, 240)
	a.img.fetch = func(u string) ([]byte, error) {
		fetches.Add(1)
		if u == expired {
			return nil, errors.New("expired")
		}
		if u != first {
			return nil, errors.New("unexpected cover URL")
		}
		return raw, nil
	}
	load := func(u string) {
		t.Helper()
		a.img.getSized(u, coverEdge)
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("cover did not load")
		}
	}
	load(expired)
	load(first)
	if a.img.getSized(next, coverEdge) == nil {
		t.Fatal("renewed signature missed the memory cache")
	}
	waitCoverFile(t, coverCacheFile(a.coverCacheDir(), douyinCoverKey(first), coverEdge))
	a.img.clear()
	load(next)
	if a.img.getSized(next, coverEdge) == nil || fetches.Load() != 2 {
		t.Fatal("renewed signature missed the disk cache")
	}
}

func TestAnimatedWebPShowsFirstFrame(t *testing.T) {
	t.Parallel()
	const redThenBlue = "524946468400000057454250565038580a00000002000000030000030000" +
		"414e494d06000000ffffffff0000414e4d46280000000000000000000300" +
		"00030000fa0000025650384c0f0000002f03c000000710e58ffe0722a2ff" +
		"0100414e4d4628000000000000000000030000030000fa0000005650384c" +
		"0f0000002f03c000000710d1fefe0722a2ff0100"
	data, err := hex.DecodeString(redThenBlue)
	if err != nil {
		t.Fatal(err)
	}
	bmp, preview, err := decodePictureEdgeBytes(data, emojiEdge)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := bmp.Size(); w != 4 || h != 4 {
		t.Fatalf("preview size %dx%d", w, h)
	}
	img, _, err := image.Decode(bytes.NewReader(preview))
	if err != nil {
		t.Fatal(err)
	}
	r, _, b, _ := img.At(0, 0).RGBA()
	if r <= b {
		t.Fatalf("preview is missing the red first frame: r=%d b=%d", r, b)
	}
}

func TestImagesSizedAndReleasePixels(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 800, 800)))
	done := make(chan func(), 4)
	im := newImages(func(string) ([]byte, error) { return buf.Bytes(), nil }, func(fn func()) { done <- fn })
	im.releasePixels = true

	if im.getSized("av", avatarEdge) != nil {
		t.Fatal("returned picture before load")
	}
	(<-done)()
	im.sweep() // frame 0 -> 1
	bmp := im.getSized("av", avatarEdge)
	if bmp == nil {
		t.Fatal("missing loaded avatar")
	}
	if w, h := bmp.Size(); w != avatarEdge || h != avatarEdge {
		t.Fatalf("avatar scaled to %dx%d, want %dx%d", w, h, avatarEdge, avatarEdge)
	}
	im.sweep() // frame 1 -> 2 (drawn=2; GPU paints frame 1 after sweep)
	if im.m["av"].released {
		t.Fatal("released pixels before GPU upload frame")
	}
	im.getSized("av", avatarEdge)
	im.sweep() // frame 2 -> 3 (frame >= drawn -> ReleasePixels called)
	if !im.m["av"].released {
		t.Fatal("did not release CPU pixels after GPU upload frame")
	}
}

func TestImagesFullUsesHigherResolutionThanThumbnail(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1200, 900)))
	done := make(chan func(), 4)
	im := newImages(func(string) ([]byte, error) { return buf.Bytes(), nil }, func(fn func()) { done <- fn })

	im.getSized("same", commentPicEdge)
	(<-done)()
	thumb := im.getSized("same", commentPicEdge)
	if w, _ := thumb.Size(); w != commentPicEdge {
		t.Fatalf("thumb width %d, want %d", w, commentPicEdge)
	}

	im.getFull("same")
	(<-done)()
	full, _ := im.getFull("same")
	if full == nil {
		t.Fatal("missing full image")
	}
	if w, h := full.Size(); w != 1200 || h != 900 {
		t.Fatalf("full size %dx%d, want 1200x900", w, h)
	}
}
