package app

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// feedGridSized is 推荐 as covers, n titled 推荐视频i, in a window w by h.
func feedGridSized(t *testing.T, n, w, h int) (*app, *ui.Tester) {
	t.Helper()
	feed := stub("推荐", n)
	for i, s := range feed.list {
		s.v.ID, s.v.Desc, s.loading = fmt.Sprint("v", i), fmt.Sprint("推荐视频", i), false
	}
	a := withRoots(&app{pages: []*page{feed}, posted: make(chan func(), 8), signedIn: true})
	a.setFeedGrid(true)
	return a, newTesterSized(a, w, h)
}

// cardRects are where the cards titled prefix0 to prefix(n-1) show, each
// placed from the first's top left.
func cardRects(t *testing.T, tt *ui.Tester, prefix string, n int) []ui.Rect {
	t.Helper()
	tt.Frame()
	var out []ui.Rect
	var x0, y0 float32
	for i := range n {
		r, ok := tt.Find(fmt.Sprint(prefix, i))
		if !ok {
			t.Fatalf("no card %s%d: %q", prefix, i, tt.Texts())
		}
		if i == 0 {
			x0, y0 = r.X, r.Y
		}
		out = append(out, ui.Rect{X: r.X - x0, Y: r.Y - y0, W: r.W, H: r.H})
	}
	return out
}

// #1036: 推荐 与精选一致 lays its cards out as 精选 does, card for card: the
// same shape, columns, gaps and first card, whichever 精选首卡布局 is chosen;
// 横屏 4:3, the nearest of the others, has no big first card.
func TestRecommendGridMatchesFeatured1036(t *testing.T) {
	t.Parallel()
	const n = 11
	for _, layout := range []pickLayout{pickFeatured, pickAuto, pickUniform} {
		for _, w := range []int{1100, 2200} {
			picks := picksApp(n)
			picks.setPickLayout(layout)
			pt := newTesterSized(picks, w, 2600)
			want := cardRects(t, pt, "精选视频", n)

			feed, ft := feedGridSized(t, n, w, 2600)
			feed.setPickLayout(layout)
			feed.setFeedCardRatio(feedRatioPicks)
			got := cardRects(t, ft, "推荐视频", n)
			shot(t, ft, fmt.Sprintf("feed-grid-picks-%s-%d.png", layout, w))
			for i := range n {
				g, p := got[i], want[i]
				if abs32(g.X-p.X) > 0.5 || abs32(g.Y-p.Y) > 0.5 || abs32(g.W-p.W) > 0.5 || abs32(g.H-p.H) > 0.5 {
					t.Fatalf("%q, %d wide: card %d at %+v, 精选's at %+v", layout, w, i, g, p)
				}
			}
			if layout == pickFeatured && w == 1100 {
				feed.setFeedCardRatio("4:3")
				if r := cardRects(t, ft, "推荐视频", 2); abs32(r[0].W-r[1].W) > 0.5 {
					t.Fatalf("横屏 4:3: first card %v wide, second %v", r[0].W, r[1].W)
				}
			}
		}
	}
}

func abs32(f float32) float32 { return max(f, -f) }

// #1036: 与精选一致's big first card takes the video's 16:9 cover as 精选's
// does, not its upright one stretched across it.
func TestRecommendGridPicksWideCover1036(t *testing.T) {
	t.Parallel()
	a, tt := feedGridSized(t, 9, 1100, 1400)
	a.img = newImages(nil, nil)
	solid := func(c color.RGBA) *picture {
		im := image.NewRGBA(image.Rect(0, 0, 160, 90))
		draw.Draw(im, im.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
		return &picture{bmp: ui.NewBitmap(im)}
	}
	s := a.feed.list[0]
	s.v.Cover, s.v.WideCover = "https://cdn.invalid/upright0.png", "https://cdn.invalid/wide0.png"
	a.img.m[s.v.Cover], a.img.m[s.v.WideCover] = solid(color.RGBA{G: 200, A: 255}), solid(color.RGBA{R: 200, A: 255})
	a.setFeedCardRatio(feedRatioPicks)
	tt.Frame()
	tt.Frame()
	r, ok := tt.Find("推荐视频0")
	if !ok {
		t.Fatalf("no card: %q", tt.Texts())
	}
	if c := tt.Image().RGBAAt(int(r.X+r.W/2), int(r.Y+r.H/3)); c.R < 150 || c.G > 60 {
		t.Fatalf("the big card shows %v, want its 16:9 cover", c)
	}
}

// #1036: 推荐's top bar keeps its refresh and its view, but no 卡片比例:
// that is in 抖音's settings only.
func TestRecommendGridTopBarHasNoRatio1036(t *testing.T) {
	t.Parallel()
	a, tt := feedGridSized(t, 6, 1280, 900)
	tt.Frame()
	if _, ok := tt.Find("切换为单视频沉浸流"); !ok || !a.feedGrid() {
		t.Fatalf("no grid toggle: %q", tt.Texts())
	}
	for _, label := range append([]string{"推荐网格卡片比例"}, feedCardRatioLabels()...) {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("the top bar shows %s", label)
		}
	}
}

// #1036: 抖音's settings offer the four 推荐网格卡片比例, each shaping the grid
// at once and kept for the next launch.
func TestFeedGridCardRatioSettings1036(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := fullDouyinDockApp(t, true)
	a.loadSettings(file)
	tt := newTesterSized(a, 1280, 900)
	a.openModeSettings(modeDouyin)
	tt.Frame()
	clickScrolled(t, tt, "多视频网格")
	tt.Frame()
	for _, tc := range []struct {
		label, value string
		shape        coverShape
		picks        bool
	}{
		{"横屏 16:9", "16:9", liveCovers, false},
		{"与精选一致", feedRatioPicks, landscapeCovers, true},
		{"横屏 4:3", "4:3", landscapeCovers, false},
		{"与精选一致", feedRatioPicks, landscapeCovers, true},
		{"竖屏 3:4", "", portraitCovers, false},
	} {
		clickScrolled(t, tt, tc.label)
		tt.Frame()
		shot(t, tt, "settings-feed-ratio.png")
		if a.feedRatio != tc.value || a.feed.covers != tc.shape || a.picksLayout(a.feed) != tc.picks {
			t.Fatalf("%s: ratio %q, covers %v, as 精选 %v", tc.label, a.feedRatio, a.feed.covers, a.picksLayout(a.feed))
		}
		flushTestSettings(t, a)
		next := fullDouyinDockApp(t, true)
		next.loadSettings(file)
		if next.feedRatio != tc.value || !next.feedGrid() || next.feed.covers != tc.shape {
			t.Fatalf("%s reloaded: ratio %q, grid %v, covers %v", tc.label, next.feedRatio, next.feedGrid(), next.feed.covers)
		}
		flushTestSettings(t, next)
	}
}
