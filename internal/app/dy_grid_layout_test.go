package app

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// picksApp is 精选 showing n covers, card i titled 精选视频i.
func picksApp(n int) *app {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.picks = stub("精选", n)
	a.picks.grid = true
	for i, s := range a.picks.list {
		s.v.ID, s.v.Desc = fmt.Sprint(i), fmt.Sprint("精选视频", i)
		s.loading = false
	}
	a.root(a.picks)
	return a
}

// cardWidth is how wide the card titled desc shows.
func cardWidth(t *testing.T, tt *ui.Tester, desc string) float32 {
	t.Helper()
	r, ok := tt.Find(desc)
	if !ok {
		t.Fatalf("no card %s: %q", desc, tt.Texts())
	}
	return r.W
}

// #906: 统一等大 lays 精选's first video out as the others, plays nothing
// until the pointer rests on a card, and stops the big card's preview the
// moment it is chosen; 放大突出 keeps the big card that plays silent.
func TestPickLayoutUniform(t *testing.T) {
	t.Parallel()
	a := picksApp(9)
	tt := newTesterSized(a, 1100, 1400)
	ready(t, a.picks.list[0])
	a.sync()
	tt.Frame()
	if !a.picks.list[0].vp.Playing() || cardWidth(t, tt, "精选视频0") < 1.5*cardWidth(t, tt, "精选视频1") {
		t.Fatalf("放大突出: big card playing %v, widths %v / %v", a.picks.list[0].vp.Playing(), cardWidth(t, tt, "精选视频0"), cardWidth(t, tt, "精选视频1"))
	}

	a.setPickLayout(pickUniform)
	tt.Frame()
	tt.Advance(pickHoverDelay + 50*time.Millisecond)
	tt.Frame()
	if a.picks.list[0].vp != nil || a.pickPrev.idx != -1 || tt.HasText("预览打开声音") {
		t.Fatalf("统一等大: card %d previews, first card's player kept %v", a.pickPrev.idx, a.picks.list[0].vp != nil)
	}
	shot(t, tt, "picks-uniform.png")
	if w0, w1 := cardWidth(t, tt, "精选视频0"), cardWidth(t, tt, "精选视频1"); w0 != w1 {
		t.Fatalf("统一等大: first card %v wide, second %v", w0, w1)
	}

	r, _ := tt.Find("精选视频0")
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	tt.Advance(pickHoverDelay + 50*time.Millisecond)
	tt.Frame()
	if a.pickPrev.idx != 0 {
		t.Fatalf("resting on the first card: card %d previews", a.pickPrev.idx)
	}
	tt.Move(4, 1380)
	tt.Frame()
	tt.Advance(pickHoverDelay + 50*time.Millisecond)
	tt.Frame()
	if a.pickPrev.idx != -1 || a.picks.list[0].vp != nil {
		t.Fatalf("the pointer gone: card %d previews, player kept %v", a.pickPrev.idx, a.picks.list[0].vp != nil)
	}

	a.setPickLayout(pickFeatured)
	tt.Frame()
	if a.pickPrev.idx != 0 || cardWidth(t, tt, "精选视频0") < 1.5*cardWidth(t, tt, "精选视频1") {
		t.Fatalf("back to 放大突出: card %d previews", a.pickPrev.idx)
	}
}

// #906: 自动 shows 精选's big card in a wide window and uniform cards in a
// narrow one, the narrow one previewing nothing at rest.
func TestPickLayoutAuto(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		width int
		big   bool
	}{{1100, false}, {2200, true}} {
		a := picksApp(12)
		a.setPickLayout(pickAuto)
		tt := newTesterSized(a, tc.width, 1400)
		tt.Frame()
		tt.Frame()
		w0, w1 := cardWidth(t, tt, "精选视频0"), cardWidth(t, tt, "精选视频1")
		if big := w0 > 1.5*w1; big != tc.big || (a.pickPrev.idx == 0) != tc.big {
			t.Fatalf("%d wide: widths %v / %v, card %d previews; want big %v", tc.width, w0, w1, a.pickPrev.idx, tc.big)
		}
	}
}

// feedApp is 推荐 with n videos titled 推荐视频i, its first playing.
func feedApp(t *testing.T, n int) (*app, *ui.Tester) {
	t.Helper()
	feed := stub("推荐", n)
	for i, s := range feed.list {
		s.v.ID, s.v.Desc = fmt.Sprint("v", i), fmt.Sprint("推荐视频", i)
		s.loading = false
	}
	a := withRoots(&app{pages: []*page{feed}, posted: make(chan func(), 8), signedIn: true})
	ready(t, feed.list[0])
	tt := newTesterSized(a, 1280, 900)
	a.now = tt.Now
	a.sync()
	tt.Frame()
	return a, tt
}

// #907: 多视频网格 shows 推荐 as covers, the video that played paused; a
// cover plays its video, which steps on through 推荐; Escape brings the
// covers back; 单视频沉浸流 plays on from the video last watched.
func TestFeedGridBrowse(t *testing.T) {
	t.Parallel()
	a, tt := feedApp(t, 8)
	p := a.feed
	first := p.list[0]
	if !first.vp.Playing() {
		t.Fatal("the stream does not play")
	}
	if err := tt.Click("切换为多视频网格"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	shot(t, tt, "feed-grid.png")
	if p.plays() || first.vp.Playing() || !tt.HasText("推荐视频3") {
		t.Fatalf("grid: plays %v, the stream's video playing %v, texts %q", p.plays(), first.vp.Playing(), tt.Texts())
	}

	if err := tt.Click("推荐视频3"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !p.plays() || p.idx != 3 || a.paused {
		t.Fatalf("after a click: plays %v idx %d paused %v", p.plays(), p.idx, a.paused)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if p.idx != 4 {
		t.Fatalf("stepping down: idx %d", p.idx)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if p.plays() || len(a.pages) != 1 || !tt.HasText("推荐视频3") {
		t.Fatalf("after Escape: plays %v, %d pages, texts %q", p.plays(), len(a.pages), tt.Texts())
	}

	if err := tt.Click("切换为单视频沉浸流"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !p.plays() || p.idx != 4 || a.paused {
		t.Fatalf("back to the stream: plays %v idx %d paused %v", p.plays(), p.idx, a.paused)
	}
}

// #907: a 推荐 cover's 不感兴趣 tells Douyin and takes the card away at once.
func TestFeedGridDislike(t *testing.T) {
	t.Parallel()
	a, tt := feedApp(t, 6)
	sent := make(chan string, 1)
	a.markNotInterested = func(id string) error { sent <- id; return nil }
	a.setFeedGrid(true)
	tt.Frame()
	r, ok := tt.Find("推荐视频2")
	if !ok {
		t.Fatalf("no card: %q", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	shot(t, tt, "feed-grid-dislike.png")
	if err := tt.Click("不感兴趣"); err != nil {
		t.Fatalf("不感兴趣: %v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if got := <-sent; got != "v2" {
		t.Fatalf("marked %q, want v2", got)
	}
	if len(a.feed.list) != 5 || tt.HasText("推荐视频2") || a.feed.plays() {
		t.Fatalf("after 不感兴趣: %d cards, plays %v, texts %q", len(a.feed.list), a.feed.plays(), tt.Texts())
	}
	waitFor(t, a, tt, func() bool { return a.toast == "" })
}

// #906, #907: both choices are in 抖音's settings and kept for the next launch.
func TestGridLayoutSettingsPersist(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := fullDouyinDockApp(t, true)
	a.loadSettings(file)
	if a.pickLayout != pickFeatured || a.feedGrid() {
		t.Fatalf("defaults: layout %q, grid %v", a.pickLayout, a.feedGrid())
	}
	tt := newTesterSized(a, 1280, 900)
	a.openModeSettings(modeDouyin)
	tt.Frame()
	for _, label := range []string{"统一等大", "多视频网格"} {
		clickScrolled(t, tt, label)
		tt.Frame()
	}
	if a.pickLayout != pickUniform || !a.feedGrid() || a.feed.plays() {
		t.Fatalf("after settings: layout %q, grid %v", a.pickLayout, a.feedGrid())
	}
	flushTestSettings(t, a)
	next := fullDouyinDockApp(t, true)
	next.loadSettings(file)
	if next.pickLayout != pickUniform || !next.feedGrid() {
		t.Fatalf("reloaded: layout %q, grid %v", next.pickLayout, next.feedGrid())
	}
}

// #913: 关闭预览 stops the big card's preview at once and plays nothing,
// at rest or under the pointer.
func TestGridPreviewOff(t *testing.T) {
	t.Parallel()
	a := picksApp(9)
	tt := newTesterSized(a, 1100, 1400)
	ready(t, a.picks.list[0])
	a.sync()
	tt.Frame()
	if !a.picks.list[0].vp.Playing() {
		t.Fatal("开启: the big card does not play")
	}
	a.setGridPreview(gridPreviewOff)
	tt.Frame()
	if a.picks.list[0].vp != nil || a.pickPrev.idx != -1 || tt.HasText("预览打开声音") {
		t.Fatalf("关闭预览: card %d previews, first card's player kept %v", a.pickPrev.idx, a.picks.list[0].vp != nil)
	}
	for _, desc := range []string{"精选视频0", "精选视频2"} {
		r, _ := tt.Find(desc)
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		tt.Advance(pickHoverDelay + 50*time.Millisecond)
		tt.Frame()
		if a.pickPrev.idx != -1 || a.pickPrev.hover != -1 || tt.FramePending() {
			t.Fatalf("resting on %s: card %d previews, hover %d, timer %v", desc, a.pickPrev.idx, a.pickPrev.hover, tt.FramePending())
		}
	}
	for i, s := range a.picks.list {
		if s.vp != nil || a.previews(a.picks, i) {
			t.Fatalf("关闭预览: card %d has a player", i)
		}
	}
}

// #913: 仅悬停预览 keeps the big card still at rest, even 放大突出, and
// previews the card the pointer rests on.
func TestGridPreviewHover(t *testing.T) {
	t.Parallel()
	a := picksApp(9)
	a.setGridPreview(gridPreviewHover)
	tt := newTesterSized(a, 1100, 1400)
	tt.Frame()
	tt.Advance(pickHoverDelay + 50*time.Millisecond)
	tt.Frame()
	if a.pickPrev.idx != -1 || cardWidth(t, tt, "精选视频0") < 1.5*cardWidth(t, tt, "精选视频1") {
		t.Fatalf("仅悬停预览 at rest: card %d previews", a.pickPrev.idx)
	}
	for i, desc := range []string{"精选视频0", "精选视频2"} {
		r, _ := tt.Find(desc)
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		tt.Advance(pickHoverDelay + 50*time.Millisecond)
		tt.Frame()
		if want := i * 2; a.pickPrev.idx != want {
			t.Fatalf("resting on %s: card %d previews, want %d", desc, a.pickPrev.idx, want)
		}
	}
	tt.Move(4, 1380)
	tt.Frame()
	tt.Advance(pickHoverDelay + 50*time.Millisecond)
	tt.Frame()
	if a.pickPrev.idx != -1 {
		t.Fatalf("the pointer gone: card %d previews", a.pickPrev.idx)
	}
}

// #913, #917: 精选视频自动预览 and 右键视频弹出快捷预览 are in 抖音's settings,
// 开启 and on by default, and kept for the next launch.
func TestGridPreviewSettingsPersist(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := fullDouyinDockApp(t, true)
	a.loadSettings(file)
	if a.gridPreview != gridPreviewOn || a.dyPreview.off {
		t.Fatalf("defaults: preview %q, quick preview off %v", a.gridPreview, a.dyPreview.off)
	}
	tt := newTesterSized(a, 1280, 900)
	a.openModeSettings(modeDouyin)
	tt.Frame()
	for _, label := range []string{"仅悬停预览", "右键视频弹出快捷预览开关"} {
		clickScrolled(t, tt, label)
		tt.Frame()
	}
	if a.gridPreview != gridPreviewHover || !a.dyPreview.off {
		t.Fatalf("after settings: preview %q, quick preview off %v", a.gridPreview, a.dyPreview.off)
	}
	flushTestSettings(t, a)
	next := fullDouyinDockApp(t, true)
	next.loadSettings(file)
	if next.gridPreview != gridPreviewHover || !next.dyPreview.off {
		t.Fatalf("reloaded: preview %q, quick preview off %v", next.gridPreview, next.dyPreview.off)
	}
}

// #964: 推荐网格卡片比例 shapes 推荐's cover cards 3:4, 16:9 or 4:3 as they
// show; wide cards fit fewer to a row and take the video's own picture,
// filled and cropped, rather than its upright cover.
func TestFeedGridCardRatio(t *testing.T) {
	t.Parallel()
	a, tt := feedApp(t, 8)
	a.img = newImages(nil, nil)
	solid := func(c color.RGBA) *picture {
		im := image.NewRGBA(image.Rect(0, 0, 90, 160))
		draw.Draw(im, im.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
		return &picture{bmp: ui.NewBitmap(im)}
	}
	green, red := color.RGBA{G: 200, A: 255}, color.RGBA{R: 200, A: 255}
	s := a.feed.list[1]
	s.v.Cover, s.v.Poster = "https://cdn.invalid/cover1.png", "https://cdn.invalid/poster1.png"
	a.img.m[s.v.Cover], a.img.m[s.v.Poster] = solid(green), solid(red)
	a.setFeedGrid(true)
	tt.Move(4, 890)
	tt.Frame()

	card := func() ui.Rect {
		t.Helper()
		tt.Frame()
		r, ok := tt.Find("推荐视频1")
		if !ok {
			t.Fatalf("no card: %q", tt.Texts())
		}
		return r
	}
	coverColor := func(r ui.Rect, coverH float32) color.RGBA {
		return tt.Image().RGBAAt(int(r.X+r.W/2), int(r.Y+coverH/2))
	}
	portrait := card()
	shot(t, tt, "feed-grid-3x4.png")
	textH := portrait.H - portrait.W*4/3 // what the card shows under its cover
	if c := coverColor(portrait, portrait.W*4/3); c.G < 150 || c.R > 60 {
		t.Fatalf("竖屏 3:4 shows %v, want the upright cover", c)
	}
	for _, tc := range []struct {
		label, shot string
		ratio       float32
	}{{"横屏 16:9", "feed-grid-16x9.png", 16.0 / 9}, {"横屏 4:3", "feed-grid-4x3.png", 4.0 / 3}} {
		// 推荐网格卡片比例 is in 抖音's settings only (#1036), whose clicks
		// TestFeedGridCardRatioSettings1036 drives.
		a.setFeedCardRatio(feedCardRatioOf(tc.label))
		tt.Frame()
		tt.Advance(time.Second)
		shot(t, tt, tc.shot)
		r := card()
		coverH := r.H - textH
		if got := r.W / coverH; got < tc.ratio-0.02 || got > tc.ratio+0.02 {
			t.Fatalf("%s: cover %vx%v is %.3f wide, want %.3f", tc.label, r.W, coverH, got, tc.ratio)
		}
		if r.W <= portrait.W {
			t.Fatalf("%s: card %v wide, no wider than 3:4's %v, so no fewer to a row", tc.label, r.W, portrait.W)
		}
		if c := coverColor(r, coverH); c.R < 150 || c.G > 60 {
			t.Fatalf("%s shows %v, want the video's own picture", tc.label, c)
		}
		if c := tt.Image().RGBAAt(int(r.X+r.W-12), int(r.Y+coverH/2)); c.R < 150 || c.G > 60 {
			t.Fatalf("%s: the picture leaves the card's right edge %v, want it filled", tc.label, c)
		}
	}
}

// #964: 推荐网格卡片比例 is 竖屏 3:4 at first, set in 抖音's settings, and
// kept for the next launch.
func TestFeedGridCardRatioPersists(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := fullDouyinDockApp(t, true)
	a.loadSettings(file)
	if a.feedRatio != "" {
		t.Fatalf("default ratio %q, want 竖屏 3:4", a.feedRatio)
	}
	tt := newTesterSized(a, 1280, 900)
	a.openModeSettings(modeDouyin)
	tt.Frame()
	for _, label := range []string{"多视频网格", "横屏 16:9"} {
		clickScrolled(t, tt, label)
		tt.Frame()
	}
	if a.feedRatio != "16:9" || a.feed.covers != liveCovers {
		t.Fatalf("after settings: ratio %q, covers %v", a.feedRatio, a.feed.covers)
	}
	flushTestSettings(t, a)
	next := fullDouyinDockApp(t, true)
	next.loadSettings(file)
	if next.feedRatio != "16:9" || !next.feedGrid() || next.feed.covers != liveCovers {
		t.Fatalf("reloaded: ratio %q, grid %v, covers %v", next.feedRatio, next.feedGrid(), next.feed.covers)
	}
	flushTestSettings(t, next)
}
