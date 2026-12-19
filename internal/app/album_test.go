package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/media"
)

// fakeMusic is a 图文 post's music that plays nothing, keeping what it was told.
type fakeMusic struct {
	mu                   sync.Mutex
	url                  string
	start, end           time.Duration
	playing, muted, shut bool
	vol                  float64
	norm                 bool
}

func (m *fakeMusic) Play()                  { m.mu.Lock(); m.playing = true; m.mu.Unlock() }
func (m *fakeMusic) Pause()                 { m.mu.Lock(); m.playing = false; m.mu.Unlock() }
func (m *fakeMusic) Playing() bool          { m.mu.Lock(); defer m.mu.Unlock(); return m.playing }
func (m *fakeMusic) SetMuted(b bool)        { m.mu.Lock(); m.muted = b; m.mu.Unlock() }
func (m *fakeMusic) SetVolume(v float64)    { m.mu.Lock(); m.vol = v; m.mu.Unlock() }
func (m *fakeMusic) SetLoudnessNorm(b bool) { m.mu.Lock(); m.norm = b; m.mu.Unlock() }
func (m *fakeMusic) Close()                 { m.mu.Lock(); m.playing, m.shut = false, true; m.mu.Unlock() }

// albumPhotos is n pictures at x.test, WebP first and the JPEG after, as
// Douyin's url_list gives them.
func albumPhotos(id string, n int) []dy.Photo {
	ps := make([]dy.Photo, n)
	for i := range ps {
		u := fmt.Sprintf("https://x.test/%s/%d~tplv-dy-aweme-images-v2:3000:3000:q75", id, i)
		ps[i] = dy.Photo{URL: u + ".webp", FallbackURL: u + ".jpeg", W: 900, H: 1200}
	}
	return ps
}

func albumVideo(id string, n int, music string) dy.Video {
	ps := albumPhotos(id, n)
	return dy.Video{ID: id, Author: "作者", AuthorUID: "u" + id, AwemeType: 68, Cover: ps[0].URL, Poster: ps[0].URL,
		Album: &dy.PhotoAlbum{Photos: ps, MusicURL: music, MusicTitle: onOff(music != "", "夜曲", ""), MusicStart: time.Second, MusicEnd: 9 * time.Second}}
}

// pngBytes is a w by h picture.
func pngBytes(w, h int) []byte {
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)))
	return buf.Bytes()
}

// albumServer answers Douyin's comments and detail, and serves every picture
// as a PNG, but those whose path holds broken: their WebP does not decode.
func albumServer(t *testing.T, detail func(id string) string) (*dy.Client, func() []string) {
	pic := pngBytes(40, 50)
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/comment/list/"):
			fmt.Fprint(w, `{"status_code":0,"comments":[],"has_more":0,"total":0}`)
		case strings.Contains(r.URL.Path, "/aweme/detail/") && detail != nil:
			fmt.Fprint(w, detail(r.URL.Query().Get("aweme_id")))
		case strings.Contains(r.URL.Path, "broken") && strings.HasSuffix(r.URL.Path, ".webp"):
			w.Write([]byte("RIFF....WEBPnot really"))
		case strings.Contains(r.URL.Path, "missing"):
			http.Error(w, "gone", http.StatusNotFound)
		default:
			w.Write(pic)
		}
	})
	return c, func() []string {
		var ps []string
		for _, u := range asked() {
			ps = append(ps, u.Path)
		}
		return ps
	}
}

// newAlbumApp is 推荐 showing vs, the first a 图文 post, opened as the window
// would: its music, if any, a fakeMusic.
func newAlbumApp(t *testing.T, vs ...dy.Video) (*app, *ui.Tester, *fakeMusic) {
	t.Helper()
	return newAlbumAppWith(t, nil, vs...)
}

// newAlbumAppWith is newAlbumApp with setup run on the app before it opens
// the first post.
func newAlbumAppWith(t *testing.T, setup func(*app), vs ...dy.Video) (*app, *ui.Tester, *fakeMusic) {
	t.Helper()
	c, _ := albumServer(t, nil)
	p := &page{title: "推荐", done: true}
	for _, v := range vs {
		p.list = append(p.list, &slot{v: v})
	}
	a := withRoots(&app{pages: []*page{p}, c: c, signedIn: true, posted: make(chan func(), 256)})
	a.img = newImages(a.fetchImage, a.post)
	a.photos = newImages(a.fetchImage, a.post)
	a.photos.keep, a.photos.budget = photoKeep, photoBudget
	a.sendWatched = func(string, string, int) error { return nil }
	fm := &fakeMusic{}
	a.openMusic = func(_ context.Context, url string, _ media.StreamOptions, start, end time.Duration) (musicPlayer, error) {
		fm.url, fm.start, fm.end = url, start, end
		return fm, nil
	}
	tt := newTester(a)
	a.now = tt.Now
	if setup != nil {
		setup(a)
	}
	a.fill()
	s := p.list[0]
	waitFor(t, a, tt, func() bool { return s.albumOpen() && a.photo(s.photos()[0]) != nil })
	return a, tt, fm
}

// run runs what a posted and frames d on.
func run(a *app, tt *ui.Tester, d time.Duration) {
	for end := tt.Now().Add(d); tt.Now().Before(end); {
		for drained := false; !drained; {
			select {
			case fn := <-a.posted:
				fn()
			default:
				drained = true
			}
		}
		tt.Advance(min(100*time.Millisecond, end.Sub(tt.Now())))
	}
	tt.Frame()
}

// A 图文 post plays its pictures one after another with its music under
// them, looping to the first; a pause holds both.
func TestAlbumSlideshow(t *testing.T) {
	t.Parallel()
	a, tt, fm := newAlbumApp(t, albumVideo("p", 3, "https://x.test/m.mp3"))
	s := a.cur().list[0]
	if fm.url != "https://x.test/m.mp3" || fm.start != time.Second || fm.end != 9*time.Second || !fm.Playing() || fm.muted {
		t.Fatalf("music %+v", fm)
	}
	if !tt.HasText("1 / 3  ♪ 夜曲") {
		t.Fatalf("bar: %q", tt.Texts())
	}
	for _, want := range []int{1, 2, 0} {
		run(a, tt, albumDwell)
		if s.clock.idx != want {
			t.Fatalf("after a dwell: picture %d, want %d", s.clock.idx, want)
		}
	}
	tt.ClickAt(400, 300) // the picture
	run(a, tt, 2*albumDwell)
	if !a.paused || fm.Playing() || s.clock.idx != 0 {
		t.Fatalf("paused %v: music playing %v, picture %d", a.paused, fm.Playing(), s.clock.idx)
	}
	tt.Key(0, ui.KeySpace)
	run(a, tt, albumDwell)
	if a.paused || !fm.Playing() || s.clock.idx != 1 {
		t.Fatalf("played again %v: music playing %v, picture %d", !a.paused, fm.Playing(), s.clock.idx)
	}
}

// The presses beside the picture, ← → A D and a sideways swipe go through
// the pictures, each its dwell anew; up and down go through the list.
func TestAlbumNavigation(t *testing.T) {
	t.Parallel()
	a, tt, _ := newAlbumApp(t, albumVideo("p", 4, ""), albumVideo("q", 2, ""))
	s := a.cur().list[0]
	at := func(want int, how string) {
		t.Helper()
		tt.Frame()
		if s.clock.idx != want {
			t.Fatalf("%s: picture %d, want %d", how, s.clock.idx, want)
		}
	}
	tt.Move(500, 300) // the presses show with the pointer over the picture
	tt.Frame()
	if err := tt.Click("下一张"); err != nil {
		t.Fatal(err)
	}
	at(1, "下一张")
	if err := tt.Click("上一张"); err != nil {
		t.Fatal(err)
	}
	at(0, "上一张")
	tt.Key(0, ui.KeyLeft)
	at(3, "← round the start")
	tt.Key(0, ui.KeyRight)
	at(0, "→ round the end")
	tt.Key(0, ui.KeyD)
	at(1, "D")
	tt.Key(0, ui.KeyA)
	at(0, "A")
	run(a, tt, albumDwell-time.Second)
	tt.Key(0, ui.KeyRight)
	run(a, tt, 2*time.Second)
	at(1, "a press starts the dwell anew")

	tt.Scroll(500, 300, 40, 2)
	at(2, "a sideways swipe")
	tt.Advance(300 * time.Millisecond) // the swipe over
	if a.cur().idx != 0 {
		t.Fatal("a sideways swipe stepped the list")
	}
	tt.Scroll(500, 300, 0, 40)
	tt.Frame()
	if a.cur().idx != 1 {
		t.Fatalf("a swipe down: list at %d, want 1", a.cur().idx)
	}
}

// pressProgress presses the album's progress at frac of its width, then
// moves to frac2, and lets go.
func pressProgress(t *testing.T, tt *ui.Tester, frac, frac2 float32) {
	t.Helper()
	var r ui.Rect
	for _, in := range tt.AccessAll() {
		if in.Name == "图片进度" {
			r = in.Bounds
		}
	}
	if r.W == 0 {
		t.Fatalf("no progress in %q", tt.Texts())
	}
	tt.Press(r.X+r.W*frac, r.Y+r.H/2)
	tt.Frame()
	tt.Move(r.X+r.W*frac2, r.Y+r.H/2)
	tt.Frame()
	tt.Release(r.X+r.W*frac2, r.Y+r.H/2)
	tt.Frame()
}

// Up to 20 pictures have a bar each, which a press goes to; more have one
// line, which a drag goes along, and the count.
func TestAlbumProgress(t *testing.T) {
	t.Parallel()
	a, tt, _ := newAlbumApp(t, albumVideo("p", 5, ""))
	s := a.cur().list[0]
	tt.Move(500, 300)
	pressProgress(t, tt, 0.7, 0.1)
	if s.clock.idx != 3 {
		t.Fatalf("pressed at 70%% of 5 bars: picture %d, want 3 (a drag does not move it)", s.clock.idx)
	}

	a, tt, _ = newAlbumApp(t, albumVideo("q", 30, ""))
	s = a.cur().list[0]
	tt.Move(500, 300)
	pressProgress(t, tt, 0.1, 0.52)
	if s.clock.idx != 15 || !tt.HasText("16 / 30") {
		t.Fatalf("dragged to 52%% of 30: picture %d, want 15; bar %q", s.clock.idx, tt.Texts())
	}
}

// With 连播 the last picture's dwell goes to the next video, the post's
// music closed with it.
func TestAlbumAutoNext(t *testing.T) {
	t.Parallel()
	a, tt, fm := newAlbumApp(t, albumVideo("p", 2, "https://x.test/m.mp3"), albumVideo("q", 2, ""))
	a.autoNext = true
	run(a, tt, 2*albumDwell+500*time.Millisecond)
	if a.cur().idx != 1 || !fm.shut {
		t.Fatalf("list at %d, music closed %v", a.cur().idx, fm.shut)
	}
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyUp)
	run(a, tt, albumDwell/2)
	if p := a.cur(); p.idx != 0 || p.list[0].clock.idx != 0 {
		t.Fatalf("after ↑: post %d, picture %d, want first picture of first post", p.idx, p.list[0].clock.idx)
	}
	run(a, tt, albumDwell)
	if p := a.cur(); p.idx != 0 || p.list[0].clock.idx != 1 {
		t.Fatalf("after another dwell: post %d, picture %d, want second picture of first post", p.idx, p.list[0].clock.idx)
	}
}

// A silent post plays as long and is as watched: its comments fetched a
// second in, Douyin told of it as a 图文 post two seconds in.
func TestAlbumSilentWatched(t *testing.T) {
	t.Parallel()
	a, tt, fm := newAlbumApp(t, albumVideo("p", 3, ""))
	s := a.cur().list[0]
	if s.music != nil || fm.url != "" {
		t.Fatalf("a silent post opened music %q", fm.url)
	}
	run(a, tt, 1200*time.Millisecond)
	if s.comments == nil || s.reported {
		t.Fatalf("1.2 s in: comments %v, reported %v", s.comments != nil, s.reported)
	}
	run(a, tt, time.Second)
	if !s.reported || len(a.watched) != 1 || a.watched[0].AwemeType != 68 {
		t.Fatalf("2.2 s in: reported %v, queued %+v", s.reported, a.watched)
	}
}

// The pictures keep a cache of their own, the one shown and those around it
// at most, which leaves the covers' alone.
func TestAlbumPhotoCache(t *testing.T) {
	t.Parallel()
	a, tt, _ := newAlbumApp(t, albumVideo("p", 12, ""))
	s := a.cur().list[0]
	cover := "https://x.test/cover.jpeg"
	for range 12 {
		a.img.get(cover)
		tt.Key(0, ui.KeyRight)
		run(a, tt, 200*time.Millisecond)
	}
	if n := len(a.photos.m); n > photoKeep {
		t.Fatalf("%d pictures kept, want at most %d", n, photoKeep)
	}
	for k := range a.img.m { // the first picture is the post's cover too, at a cover's size
		if strings.Contains(k, "/p/") && k != s.v.Poster {
			t.Fatalf("a picture in the covers' cache: %s", k)
		}
	}
	if a.img.m[cover] == nil || a.img.m[cover].bmp == nil {
		t.Fatal("the cover was let go")
	}
	if ph, _ := s.photoAt(); a.photo(ph) == nil {
		t.Fatal("the picture shown is not loaded")
	}
}

// A WebP that does not decode shows its JPEG.
func TestAlbumWebPFallsBackToJPEG(t *testing.T) {
	t.Parallel()
	v := albumVideo("p", 2, "")
	v.Album.Photos[1].URL = "https://x.test/broken/1.webp"
	v.Album.Photos[1].FallbackURL = "https://x.test/broken/1.jpeg"
	a, tt, _ := newAlbumApp(t, v)
	tt.Key(0, ui.KeyRight)
	ph := v.Album.Photos[1]
	waitFor(t, a, tt, func() bool { return a.photo(ph) != nil })
	if !a.photos.failedAt(ph.URL) || a.photos.m[ph.FallbackURL] == nil {
		t.Fatal("the JPEG did not stand in for the WebP")
	}
}

// A post from the disk cache is read again before it opens, and one whose
// picture shown fails (its signed address expired) is read again then.
func TestAlbumRefreshesExpiredAddresses(t *testing.T) {
	t.Parallel()
	detail := func(id string) string {
		img := `{"width":900,"height":1200,"url_list":["https://x.test/fresh/` + id + `.webp","https://x.test/fresh/` + id + `.jpeg"]}`
		return `{"status_code":0,"aweme_detail":{"aweme_id":"` + id + `","aweme_type":68,"images":[` + img + `,` + img + `]}}`
	}
	c, _ := albumServer(t, detail)
	stale := albumVideo("p", 2, "")
	broken := albumVideo("q", 2, "")
	for i := range broken.Album.Photos {
		broken.Album.Photos[i].URL, broken.Album.Photos[i].FallbackURL = "https://x.test/broken/q.webp", "https://x.test/broken/q.webp"
	}
	p := &page{title: "推荐", done: true, list: []*slot{{v: stale, cached: true}, {v: broken}}}
	a := withRoots(&app{pages: []*page{p}, c: c, posted: make(chan func(), 256)})
	a.photos = newImages(a.fetchImage, a.post)
	tt := newTester(a)
	a.now = tt.Now
	a.fill()
	waitFor(t, a, tt, func() bool { return p.list[0].albumOpen() })
	if u := p.list[0].v.Album.Photos[0].URL; u != "https://x.test/fresh/p.webp" || p.list[0].cached {
		t.Fatalf("the cached post shows %s", u)
	}
	a.lastNav = time.Time{}
	a.step(1)
	waitFor(t, a, tt, func() bool { return strings.Contains(p.list[1].v.Album.Photos[0].URL, "/fresh/") })
}

// Cards say 图文 · n where a video's say its length, 精选's big card shows
// the cover and opens nothing.
func TestAlbumCards(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
	a.picks.list = []*slot{{v: albumVideo("p", 9, "https://x.test/m.mp3")}, {v: albumVideo("q", 1, "")}, {v: dy.Video{ID: "v", Duration: 15 * time.Second}}}
	a.picks.done = true
	opened := 0
	a.openMusic = func(context.Context, string, media.StreamOptions, time.Duration, time.Duration) (musicPlayer, error) {
		opened++
		return &fakeMusic{}, nil
	}
	tt := newTester(a)
	a.root(a.picks)
	tt.Frame()
	texts := tt.Texts()
	if !slices.Contains(texts, "图文 · 9") || !slices.Contains(texts, "图文") || !slices.Contains(texts, "00:15") || slices.Contains(texts, "00:00") {
		t.Fatalf("cards: %q", texts)
	}
	if s := a.picks.list[0]; s.loading || s.opened() || opened != 0 {
		t.Fatalf("the big card opened the post: loading %v, opened %v, music %d", s.loading, s.opened(), opened)
	}
}

// Before the next item, a 图文 post's first picture loads; a video's stream
// warms as before, which a window does.
func TestPreloadNextAlbum(t *testing.T) {
	t.Parallel()
	c, _ := albumServer(t, nil)
	cur := &slot{v: dy.Video{ID: "v"}}
	ready(t, cur)
	next := &slot{v: albumVideo("p", 3, "")}
	p := &page{title: "推荐", done: true, list: []*slot{cur, next}}
	a := &app{pages: []*page{p}, c: c, posted: make(chan func(), 64)}
	a.photos = newImages(a.fetchImage, a.post)
	a.preloadNextVideo(p)
	first := next.photos()[0]
	if a.photos.m[first.URL] == nil || a.photos.m[next.photos()[1].URL] != nil {
		t.Fatalf("loading %v, want the first picture alone", keysOf(a.photos.m))
	}
	if a.preload.asset != nil {
		t.Fatal("a stream warmed for a 图文 post")
	}
}

func keysOf(m map[string]*picture) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// 小窗 shows the picture shown, and goes on to the next as the main window does.
func TestPipShowsAlbum(t *testing.T) {
	t.Parallel()
	a, tt, _ := newAlbumApp(t, albumVideo("p", 3, ""))
	s := a.cur().list[0]
	a.pipOn = true
	pip := newPipTester(a, 320, 180)
	a.now = pip.Now
	s.clock.since = pip.Now() // its clock now pip's
	pip.Frame()
	if pip.HasText("在主窗口里选一个视频播放") {
		t.Fatal("小窗 shows no post")
	}
	pip.Advance(albumDwell + 100*time.Millisecond) // the main window draws nothing meanwhile
	if s.clock.idx != 1 {
		t.Fatalf("小窗 alone: picture %d, want 1", s.clock.idx)
	}
	_ = tt
}

// A 图文 post's link is its /note/ page.
func TestAlbumLink(t *testing.T) {
	t.Parallel()
	if u := videoURL(albumVideo("7", 2, "")); u != "https://www.douyin.com/note/7" {
		t.Fatal(u)
	}
	if u := videoURL(dy.Video{ID: "8"}); u != "https://www.douyin.com/video/8" {
		t.Fatal(u)
	}
}

// 保存全部图片 puts every picture in Downloads/抖音-<author>-<id>/; 保存当前
// 图片 the one shown.
func TestSaveAlbumPhotos(t *testing.T) {
	a, tt, _ := newAlbumApp(t, albumVideo("p", 3, ""))
	home := t.TempDir()
	useDownloads(t, filepath.Join(home, "Downloads"))
	s := a.cur().list[0]
	dir := filepath.Join(home, "Downloads", "抖音-作者-p")
	a.save(s)
	waitFor(t, a, tt, func() bool { return strings.HasPrefix(s.saved, "已存到") })
	names := func() []string {
		es, _ := os.ReadDir(dir)
		var ns []string
		for _, e := range es {
			ns = append(ns, e.Name())
		}
		return ns
	}
	if got := names(); !slices.Equal(got, []string{"01.jpeg", "02.jpeg", "03.jpeg"}) {
		t.Fatalf("saved %q (%s)", got, s.saved)
	}
	os.RemoveAll(dir)
	tt.Key(0, ui.KeyRight)
	s.saved = ""
	a.saveShownPhoto(s)
	waitFor(t, a, tt, func() bool { return strings.HasPrefix(s.saved, "已存到") })
	if got := names(); !slices.Equal(got, []string{"02.jpeg"}) {
		t.Fatalf("saved the one shown as %q", got)
	}
	os.RemoveAll(dir)
	s.v.Album.Photos[1].DownloadURL = "https://x.test/missing/1.jpeg"
	s.v.Album.Photos[1].FallbackURL = "https://x.test/missing/1.jpeg"
	s.saved = ""
	a.saveShownPhoto(s)
	waitFor(t, a, tt, func() bool { return strings.HasPrefix(s.saved, "已存到") })
	if got := names(); !slices.Equal(got, []string{"02.webp"}) {
		t.Fatalf("fallback saved as %q, want [02.webp]", got)
	}
}

// Hovering the album nav buttons pins the stage HUD; 查看原图 pauses and opens
// the viewer at photoEdge with photo labels instead of comment labels.
func TestAlbumNavPinsHUDAndPhotoViewer(t *testing.T) {
	t.Parallel()
	a, tt, fm := newAlbumApp(t, albumVideo("p", 3, "https://x.test/m.mp3"))
	tt.Move(500, 300)
	tt.Frame()
	var nextBounds ui.Rect
	for _, in := range tt.AccessAll() {
		if in.Name == "下一张" {
			nextBounds = in.Bounds
		}
	}
	if nextBounds.W == 0 {
		t.Fatal("下一张 button not found")
	}
	tt.Move(nextBounds.X+nextBounds.W/2, nextBounds.Y+nextBounds.H/2)
	tt.Frame()
	if !a.stageHUD.overlayHovered {
		t.Fatal("hovering 下一张 did not pin stage HUD")
	}
	if err := tt.Click("查看原图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.picViewer.open || !a.paused || fm.Playing() {
		t.Fatalf("viewer open=%v paused=%v music=%v", a.picViewer.open, a.paused, fm.Playing())
	}
	if a.picViewer.label != "查看原图" || a.picViewer.saveTitle != "保存图片" || a.picViewer.fullEdge != photoEdge {
		t.Fatalf("viewer metadata: label=%q saveTitle=%q fullEdge=%d", a.picViewer.label, a.picViewer.saveTitle, a.picViewer.fullEdge)
	}
}

// 收藏 tells Douyin it is a 图文 post (aweme_type 68).
func TestCollectAlbum(t *testing.T) {
	t.Parallel()
	a, tt, _ := newAlbumApp(t, albumVideo("p", 2, ""))
	var kinds []int
	a.setSaved = func(v dy.Video, _ bool) error { kinds = append(kinds, v.AwemeType); return nil }
	tt.Key(0, ui.KeyC)
	waitFor(t, a, tt, func() bool { return len(kinds) == 1 })
	if kinds[0] != 68 {
		t.Fatalf("aweme_type %d", kinds[0])
	}
}

// Another page over the post holds its music and its slideshow, where they
// were; back, both go on; another root lets the music go. The computer stays
// awake while it plays, not while it is paused.
func TestAlbumLifecycle(t *testing.T) {
	t.Parallel()
	a, tt, fm := newAlbumApp(t, albumVideo("p", 3, "https://x.test/m.mp3"))
	held := 0
	a.keepAwake = func(string, bool) func() { held++; return func() { held-- } }
	s := a.cur().list[0]
	tt.Frame()
	if held != 1 {
		t.Fatalf("playing, %d holds on sleep", held)
	}
	a.toggle()
	tt.Frame()
	if held != 0 {
		t.Fatalf("paused, %d holds on sleep", held)
	}
	a.toggle()
	run(a, tt, time.Second)
	a.open(stub("搜索", 1))
	run(a, tt, 2*albumDwell)
	if fm.Playing() || s.clock.running() || s.clock.idx != 0 || fm.shut {
		t.Fatalf("held: music playing %v closed %v, slideshow running %v at %d", fm.Playing(), fm.shut, s.clock.running(), s.clock.idx)
	}
	a.back()
	run(a, tt, albumDwell-time.Second+100*time.Millisecond)
	if !fm.Playing() || s.clock.idx != 1 {
		t.Fatalf("back: music playing %v, picture %d, want 1", fm.Playing(), s.clock.idx)
	}
	a.setVolume(0.3, false)
	if fm.vol != 0.3 {
		t.Fatalf("volume %g", fm.vol)
	}
	a.root(a.picks)
	if !fm.shut {
		t.Fatal("another root left the music open")
	}
}

// B and the speed keys say why they do nothing on a 图文 post.
func TestAlbumKeysSayWhy(t *testing.T) {
	t.Parallel()
	a, tt, _ := newAlbumApp(t, albumVideo("p", 2, ""))
	for key, want := range map[ui.Key]string{ui.KeyB: "图文不支持弹幕", ui.KeyBracketRight: "图文不能调倍速"} {
		dmOff, speed := a.dmOff, a.playSpeed()
		tt.Key(0, key)
		tt.Frame()
		if a.indicator.label != want || a.dmOff != dmOff || a.playSpeed() != speed {
			t.Fatalf("%v: indicator %q, danmaku off %v, speed %g", key, a.indicator.label, a.dmOff, a.playSpeed())
		}
	}
}

// redFrames is what a 实况 clip shows in these tests: red. Its player
// closes it, a moment after the player is closed.
type redFrames struct{ closed atomic.Bool }

func (*redFrames) Next() (ui.VideoFrame, error) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+3] = 255, 255
	}
	return ui.VideoFrame{Image: img}, nil
}
func (*redFrames) Rewind() error  { return nil }
func (f *redFrames) Close() error { f.closed.Store(true); return nil }

// fakeClip is a 实况 clip opened: its player, which shows red, and whether
// it was let go.
type fakeClip struct {
	vp  *ui.VideoPlayer
	dec *redFrames
	url string
}

func (f *fakeClip) Playing() bool { return f.vp.Playing() }
func (f *fakeClip) shut() bool    { return f.dec.closed.Load() }

// clipOpener opens fakeClips: those of fail's addresses fail, and with gate
// each open waits for it, for its context too unless deaf.
type clipOpener struct {
	mu        sync.Mutex
	opened    []*fakeClip
	tries     []string
	preloaded []*media.WarmVideo
	fail      map[string]bool
	gate      chan struct{}
	deaf      bool
}

func (o *clipOpener) open(ctx context.Context, url string, _ media.StreamOptions, preload *media.WarmVideo) (players, error) {
	o.mu.Lock()
	o.tries = append(o.tries, url)
	o.preloaded = append(o.preloaded, preload)
	o.mu.Unlock()
	if o.gate != nil {
		if o.deaf {
			<-o.gate
		} else {
			select {
			case <-o.gate:
			case <-ctx.Done():
				return players{}, ctx.Err()
			}
		}
	}
	o.mu.Lock()
	fail := o.fail[url]
	o.mu.Unlock()
	if fail {
		return players{}, fmt.Errorf("media: %s: 403", url)
	}
	dec := &redFrames{}
	vp, err := ui.NewVideoPlayer(dec)
	if err != nil {
		return players{}, err
	}
	vp.Pause()
	f := &fakeClip{vp: vp, dec: dec, url: url}
	o.mu.Lock()
	o.opened = append(o.opened, f)
	o.mu.Unlock()
	return players{vp: vp}, nil
}

// clips is the clips opened, open is those not let go.
func (o *clipOpener) clips() (all, open []*fakeClip) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, f := range o.opened {
		if !f.shut() {
			open = append(open, f)
		}
	}
	return slices.Clone(o.opened), open
}

// byURL is the clip opened of url, nil for none.
func (o *clipOpener) byURL(url string) *fakeClip {
	all, _ := o.clips()
	for _, f := range all {
		if f.url == url {
			return f
		}
	}
	return nil
}

// liveAlbum is albumVideo with picture i of each in lives a 实况 one, its
// clip as long as lives says.
func liveAlbum(id string, n int, music string, lives map[int]time.Duration) dy.Video {
	v := albumVideo(id, n, music)
	for i, d := range lives {
		v.Album.Photos[i].LiveVideoURL = fmt.Sprintf("https://x.test/live/%s/%d.mp4", id, i)
		v.Album.Photos[i].LiveDuration = d
	}
	return v
}

// showsClip reports whether tt shows a clip (red) at x, y.
func showsClip(tt *ui.Tester, x, y int) bool {
	c := tt.Image().RGBAAt(x, y)
	return c.R > 200 && c.G < 60 && c.B < 60
}

// A 实况 picture plays its clip, silent, the music going on under it, and
// shows the 实况 badge; it shows the clip through, up to maxLiveDwell,
// before the next. A still picture opens no clip, and leaving the 实况 one
// lets its clip go.
func TestLivePhotoPlaysClip(t *testing.T) {
	t.Parallel()
	o := &clipOpener{}
	v := liveAlbum("p", 4, "https://x.test/m.mp3", map[int]time.Duration{1: 5 * time.Second, 2: 30 * time.Second})
	a, tt, fm := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, v)
	s := a.cur().list[0]
	run(a, tt, 200*time.Millisecond)
	if all, _ := o.clips(); len(all) != 0 || tt.HasText("实况") || showsClip(tt, 400, 300) {
		t.Fatalf("a still picture: %d clips, badge %v", len(all), tt.HasText("实况"))
	}
	run(a, tt, albumDwell)
	waitFor(t, a, tt, func() bool { return showsClip(tt, 400, 300) })
	all, open := o.clips()
	if s.clock.idx != 1 || len(all) != 1 || all[0].url != v.Album.Photos[1].LiveVideoURL || !all[0].Playing() {
		t.Fatalf("on picture %d: %d clips", s.clock.idx, len(all))
	}
	if !tt.HasText("实况") || !showsClip(tt, 400, 300) || !fm.Playing() || fm.muted || len(open) != 1 {
		t.Fatalf("实况 picture: badge %v, clip shown %v, music playing %v muted %v", tt.HasText("实况"), showsClip(tt, 400, 300), fm.Playing(), fm.muted)
	}
	run(a, tt, albumDwell) // past a still's dwell, within the clip's 5 s
	if s.clock.idx != 1 {
		t.Fatalf("cut off at %v: picture %d", albumDwell, s.clock.idx)
	}
	run(a, tt, 5*time.Second-albumDwell)
	waitFor(t, a, tt, func() bool {
		all, open := o.clips()
		return s.clock.idx == 2 && len(all) == 2 && len(open) == 1 && all[0].shut() && open[0] == all[1]
	})
	all, open = o.clips()
	if s.clock.idx != 2 || len(all) != 2 || !all[0].shut() || open[0] != all[1] {
		t.Fatalf("after 5 s: picture %d, %d clips, first let go %v", s.clock.idx, len(all), all[0].shut())
	}
	shown := s.clock.elapsed(tt.Now())
	run(a, tt, maxLiveDwell-shown-200*time.Millisecond) // a 30 s clip shows 10 s
	if s.clock.idx != 2 {
		t.Fatalf("a 30 s clip left after %v", s.clock.elapsed(tt.Now()))
	}
	run(a, tt, 400*time.Millisecond)
	waitFor(t, a, tt, func() bool { _, open := o.clips(); return len(open) == 0 })
	if s.clock.idx != 3 || a.clip != nil || tt.HasText("实况") || showsClip(tt, 400, 300) {
		t.Fatalf("a still after: picture %d, badge %v", s.clock.idx, tt.HasText("实况"))
	}
}

// A 实况 clip shorter than its picture's dwell plays once; then the
// picture shows still, the clip paused, till the next picture (#59).
func TestLivePhotoClipPlaysOnce(t *testing.T) {
	t.Parallel()
	o := &clipOpener{}
	a, tt, _ := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, liveAlbum("p", 2, "https://x.test/m.mp3", map[int]time.Duration{0: 2 * time.Second}))
	s := a.cur().list[0]
	waitFor(t, a, tt, func() bool { return showsClip(tt, 400, 300) })
	run(a, tt, 2*time.Second-clipEndMargin-200*time.Millisecond)
	if !showsClip(tt, 400, 300) {
		t.Fatal("the clip gave way before playing through")
	}
	run(a, tt, 400*time.Millisecond)
	_, open := o.clips()
	if s.clock.idx != 0 || showsClip(tt, 400, 300) || len(open) != 1 || open[0].Playing() {
		t.Fatalf("played through: picture %d, clip shown %v, %d open, playing %v", s.clock.idx, showsClip(tt, 400, 300), len(open), len(open) == 1 && open[0].Playing())
	}
}

// A clip slow to open still plays through before the next picture, its
// length counted from its first picture, not from the picture's: a 3 s clip
// that took 2 s to open showed for 1.5 s (#69). One that never opens gives
// way at maxLiveDwell.
func TestLivePhotoWaitsForSlowClip(t *testing.T) {
	t.Parallel()
	o := &clipOpener{gate: make(chan struct{})}
	a, tt, _ := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, liveAlbum("p", 3, "", map[int]time.Duration{0: 3 * time.Second, 1: 3 * time.Second}))
	s := a.cur().list[0]
	run(a, tt, 2*time.Second) // opening
	close(o.gate)
	waitFor(t, a, tt, func() bool { return showsClip(tt, 400, 300) })
	run(a, tt, 3*time.Second-clipEndMargin-200*time.Millisecond)
	if s.clock.idx != 0 || !showsClip(tt, 400, 300) {
		t.Fatalf("cut off %v into the clip: picture %d", 3*time.Second-clipEndMargin-200*time.Millisecond, s.clock.idx)
	}
	o.gate, o.deaf = make(chan struct{}), true // picture 2's clip never opens
	defer close(o.gate)
	run(a, tt, 500*time.Millisecond)
	if s.clock.idx != 1 {
		t.Fatalf("after the clip: picture %d, want the next", s.clock.idx)
	}
	waitFor(t, a, tt, func() bool { return a.clip != nil && a.clip.idx == 1 })
	run(a, tt, maxLiveDwell-s.clock.elapsed(tt.Now())-200*time.Millisecond)
	if s.clock.idx != 1 {
		t.Fatalf("gave up on the clip after %v: picture %d", s.clock.elapsed(tt.Now()), s.clock.idx)
	}
	run(a, tt, 400*time.Millisecond)
	if s.clock.idx != 2 {
		t.Fatalf("a clip that never opens held its picture past %v", maxLiveDwell)
	}
}

// The 实况 badge plays a clip played through again from its start (#69):
// paused, it plays once and the picture shows still again, the slideshow
// still paused; playing, the picture waits for it to end before the next.
func TestLivePhotoReplay(t *testing.T) {
	t.Parallel()
	o := &clipOpener{}
	a, tt, _ := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, liveAlbum("p", 2, "", map[int]time.Duration{0: 2 * time.Second}))
	s := a.cur().list[0]
	waitFor(t, a, tt, func() bool { return showsClip(tt, 400, 300) })
	run(a, tt, 2*time.Second)
	if showsClip(tt, 400, 300) || !tt.HasText("实况 · 再播一遍") {
		t.Fatalf("played through: clip shown %v, texts %q", showsClip(tt, 400, 300), tt.Texts())
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if err := tt.Click("再播一遍实况"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return showsClip(tt, 400, 300) })
	all, open := o.clips()
	if len(all) != 2 || len(open) != 1 || open[0] != all[1] || !open[0].Playing() || s.clock.running() {
		t.Fatalf("replay paused: %d clips, %d open, slideshow running %v", len(all), len(open), s.clock.running())
	}
	run(a, tt, 2*time.Second)
	if showsClip(tt, 400, 300) || open[0].Playing() || s.clock.idx != 0 || s.clock.running() {
		t.Fatalf("after the replay: clip shown %v, picture %d, slideshow running %v", showsClip(tt, 400, 300), s.clock.idx, s.clock.running())
	}
	tt.Key(0, ui.KeySpace) // playing again, 1.5 s of the picture's 3.5 s left
	tt.Frame()
	run(a, tt, albumDwell-2*time.Second-300*time.Millisecond)
	if err := tt.Click("再播一遍实况"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return showsClip(tt, 400, 300) })
	run(a, tt, time.Second) // past the dwell, within the replay
	if s.clock.idx != 0 || !showsClip(tt, 400, 300) {
		t.Fatalf("the replay was cut off: picture %d", s.clock.idx)
	}
	run(a, tt, 1500*time.Millisecond)
	if s.clock.idx != 1 {
		t.Fatalf("after the replay: picture %d, want the next", s.clock.idx)
	}
}

// A pause, by Space, a press on the picture or 查看原图, holds the clip, the
// slideshow and the music together; playing again plays them together. 清屏
// hides the badge.
func TestLivePhotoPausesWithSlideshow(t *testing.T) {
	t.Parallel()
	o := &clipOpener{}
	a, tt, fm := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, liveAlbum("p", 2, "https://x.test/m.mp3", map[int]time.Duration{0: 3 * time.Second}))
	s := a.cur().list[0]
	waitFor(t, a, tt, func() bool { _, open := o.clips(); return len(open) == 1 && open[0].Playing() })
	clip := func() *fakeClip { _, open := o.clips(); return open[0] }
	together := func(how string, playing bool) {
		t.Helper()
		if clip().Playing() != playing || fm.Playing() != playing || s.clock.running() != playing {
			t.Fatalf("%s: clip %v, music %v, slideshow %v; want all %v", how, clip().Playing(), fm.Playing(), s.clock.running(), playing)
		}
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	together("Space", false)
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	together("Space again", true)
	tt.ClickAt(400, 300)
	tt.Advance(time.Second) // past a double click
	together("a press on the picture", false)
	tt.ClickAt(400, 300)
	tt.Advance(time.Second)
	together("another press", true)
	tt.Move(500, 300)
	tt.Frame()
	if err := tt.Click("查看原图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	together("查看原图", false)
	a.picViewer.open = false
	a.toggle()
	tt.Frame()
	together("played again", true)
	a.clear = true
	tt.Frame()
	if tt.HasText("实况") {
		t.Fatal("清屏 shows the 实况 badge")
	}
	if all, _ := o.clips(); len(all) != 1 {
		t.Fatalf("pausing opened %d clips, want the one", len(all))
	}
}

// 听抖音, the next item, a page over the post and another root each let the
// clip go, none left open; coming back opens it again.
func TestLivePhotoClipLetGo(t *testing.T) {
	t.Parallel()
	o := &clipOpener{}
	a, tt, _ := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open },
		liveAlbum("p", 2, "", map[int]time.Duration{0: 2 * time.Second}), albumVideo("q", 2, ""))
	opened := func() int { _, open := o.clips(); return len(open) }
	waitFor(t, a, tt, func() bool { return opened() == 1 })
	gone := func(how string) {
		t.Helper()
		run(a, tt, 100*time.Millisecond)
		if a.clip != nil {
			t.Fatalf("%s: a clip open", how)
		}
		waitFor(t, a, tt, func() bool { return opened() == 0 })
	}
	back := func(how string) {
		t.Helper()
		waitFor(t, a, tt, func() bool { return opened() == 1 })
	}
	if err := tt.Click("听抖音"); err != nil {
		t.Fatal(err)
	}
	gone("听抖音")
	if err := tt.Click("听抖音"); err != nil {
		t.Fatal(err)
	}
	back("听抖音 off")
	a.lastNav = time.Time{}
	a.step(1)
	gone("the next item")
	a.lastNav = time.Time{}
	a.step(-1)
	back("back to it")
	a.open(stub("搜索", 1))
	gone("a page over it")
	a.back()
	back("back from the page")
	a.root(a.picks)
	gone("another root")
	if all, open := o.clips(); len(all) != 4 || len(open) != 0 {
		t.Fatalf("%d clips opened, %d left open", len(all), len(open))
	}
}

// Leaving a 实况 picture while its clip opens stops the open; one that opens
// anyway after is let go at once.
func TestLivePhotoOpenCancelled(t *testing.T) {
	t.Parallel()
	o := &clipOpener{gate: make(chan struct{})}
	a, tt, _ := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, liveAlbum("p", 3, "", map[int]time.Duration{0: 2 * time.Second, 2: 2 * time.Second}))
	waitFor(t, a, tt, func() bool { o.mu.Lock(); defer o.mu.Unlock(); return len(o.tries) == 1 })
	tt.Key(0, ui.KeyRight) // to a still while the clip opens: its context is done
	run(a, tt, 200*time.Millisecond)
	if all, _ := o.clips(); len(all) != 0 || a.clip != nil {
		t.Fatalf("%d clips opened, clip %v", len(all), a.clip)
	}
	o.deaf = true // the next open does not hear its cancel
	tt.Key(0, ui.KeyRight)
	waitFor(t, a, tt, func() bool { o.mu.Lock(); defer o.mu.Unlock(); return len(o.tries) == 2 })
	tt.Key(0, ui.KeyRight) // round to picture 0, which opens anew
	close(o.gate)
	waitFor(t, a, tt, func() bool {
		late, now := o.byURL("https://x.test/live/p/2.mp4"), o.byURL("https://x.test/live/p/0.mp4")
		return late != nil && late.shut() && now != nil && now.Playing()
	})
	if _, open := o.clips(); len(open) != 1 {
		t.Fatalf("%d clips open, want picture 0's", len(open))
	}
}

// A clip that does not open leaves its picture still, with no error over
// it; the post is read again, and the fresh address opens.
func TestLivePhotoClipFailsQuietly(t *testing.T) {
	t.Parallel()
	detail := func(id string) string {
		still := fmt.Sprintf(`{"width":900,"height":1200,"url_list":["https://x.test/%s/1.webp","https://x.test/%s/1.jpeg"]}`, id, id)
		live := strings.TrimSuffix(strings.ReplaceAll(still, "/1.", "/0."), "}") + `,"video":{"duration":2000,"play_addr":{"url_list":["https://x.test/fresh/0.mp4"]}}}`
		return `{"status_code":0,"aweme_detail":{"aweme_id":"` + id + `","aweme_type":68,"images":[` + live + `,` + still + `]}}`
	}
	c, _ := albumServer(t, detail)
	v := liveAlbum("p", 2, "", map[int]time.Duration{0: 2 * time.Second})
	o := &clipOpener{fail: map[string]bool{v.Album.Photos[0].LiveVideoURL: true}}
	a, tt, _ := newAlbumAppWith(t, func(a *app) { a.c, a.openLivePhoto = c, o.open }, v)
	s := a.cur().list[0]
	waitFor(t, a, tt, func() bool { _, open := o.clips(); return len(open) == 1 })
	o.mu.Lock()
	tries := slices.Clone(o.tries)
	o.mu.Unlock()
	if !slices.Equal(tries, []string{"https://x.test/live/p/0.mp4", "https://x.test/fresh/0.mp4"}) {
		t.Fatalf("tried %q", tries)
	}
	if s.err != nil || tt.HasText("图片没载入") || !s.albumOpen() {
		t.Fatalf("a failed clip: err %v, texts %q", s.err, tt.Texts())
	}
	o.mu.Lock()
	o.fail["https://x.test/fresh/0.mp4"] = true // fails again: read once, then the picture stays
	o.mu.Unlock()
	tt.Key(0, ui.KeyRight)
	tt.Key(0, ui.KeyLeft)
	run(a, tt, time.Second)
	if o.mu.Lock(); len(o.tries) != 3 {
		t.Fatalf("tried %q, want one more", o.tries)
	}
	o.mu.Unlock()
	waitFor(t, a, tt, func() bool {
		return a.photo(s.photos()[0]) != nil && !showsClip(tt, 400, 300)
	})
	if s.err != nil || tt.HasText("图片没载入") {
		t.Fatalf("the picture did not stay: err %v, texts %q", s.err, tt.Texts())
	}
}

// Douyin's music volume turns the music down under the player's volume.
func TestLivePhotoMusicVolume(t *testing.T) {
	t.Parallel()
	v := liveAlbum("p", 2, "https://x.test/m.mp3", map[int]time.Duration{0: 2 * time.Second})
	v.Album.MusicVolume = 50
	o := &clipOpener{}
	a, _, fm := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, v)
	a.setVolume(0.8, false)
	if fm.vol != 0.4 {
		t.Fatalf("music at %g, want 0.4", fm.vol)
	}
	a.setVolume(0.8, true)
	if fm.vol != 0 {
		t.Fatalf("muted music at %g", fm.vol)
	}
}

// 小窗 shows a 实况 picture's clip once it opens, the picture till then.
func TestPipShowsLivePhoto(t *testing.T) {
	t.Parallel()
	o := &clipOpener{gate: make(chan struct{})}
	a, _, _ := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, liveAlbum("p", 2, "", map[int]time.Duration{0: 2 * time.Second}))
	a.pipOn = true
	pip := newPipTester(a, 320, 180)
	pip.Frame()
	if showsClip(pip, 160, 90) || pip.HasText("在主窗口里选一个视频播放") {
		t.Fatal("小窗 shows a clip still opening")
	}
	close(o.gate)
	waitFor(t, a, pip, func() bool {
		_, open := o.clips()
		return len(open) == 1 && open[0].Playing() && showsClip(pip, 160, 90)
	})
}

// Cards of a post with a 实况 picture say 实况.
func TestLivePhotoCards(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		v    dy.Video
		want string
	}{
		{liveAlbum("p", 3, "", map[int]time.Duration{1: time.Second}), "实况 · 3"},
		{liveAlbum("q", 1, "", map[int]time.Duration{0: time.Second}), "实况"},
		{albumVideo("r", 3, ""), "图文 · 3"},
	} {
		if got := lengthLabel(tc.v); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.v.ID, got, tc.want)
		}
	}
}

// 更多's 保存实况视频, on a 实况 picture alone, puts its clip beside the
// picture in Downloads/抖音-<author>-<id>/.
func TestSaveLiveClip(t *testing.T) {
	o := &clipOpener{}
	a, tt, _ := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, liveAlbum("p", 3, "", map[int]time.Duration{1: 2 * time.Second}))
	home := t.TempDir()
	useDownloads(t, filepath.Join(home, "Downloads"))
	s := a.cur().list[0]
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("保存实况视频") {
		t.Fatal("保存实况视频 on a still picture")
	}
	a.moreOpen = false
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if err := tt.Click("更多"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("保存实况视频"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return strings.HasPrefix(s.saved, "已存到") })
	got, err := os.ReadFile(filepath.Join(home, "Downloads", "抖音-作者-p", "02.mp4"))
	if err != nil || len(got) == 0 || s.saved != "已存到 下载/抖音-作者-p/02.mp4" {
		t.Fatalf("saved %q: %d bytes, %v", s.saved, len(got), err)
	}
}

// Auto-advancing onto or off a 实况 slide updates the badge and clip in the
// same frame as the bottom counter instead of lagging by one timer tick.
func TestLivePhotoSameFrameTransition(t *testing.T) {
	t.Parallel()
	o := &clipOpener{gate: make(chan struct{})}
	defer close(o.gate)
	v := liveAlbum("p", 3, "https://x.test/m.mp3", map[int]time.Duration{1: 4 * time.Second})
	a, tt, _ := newAlbumAppWith(t, func(a *app) { a.openLivePhoto = o.open }, v)
	s := a.cur().list[0]
	// Jump virtual time directly past slide 0's dwell without stepping extra frames.
	s.clock.since = tt.Now().Add(-albumDwell)
	tt.Frame()
	if s.clock.idx != 1 || !tt.HasText("实况") || a.clip == nil || a.clip.idx != 1 {
		t.Fatalf("after advancing to live slide: idx=%d badge=%v clip=%+v", s.clock.idx, tt.HasText("实况"), a.clip)
	}
	// Advance directly from the live slide to still slide 2 in one frame, its
	// clip still opening: past maxLiveDwell, which an opening clip waits for.
	s.clock.since = tt.Now().Add(-maxLiveDwell)
	tt.Frame()
	if s.clock.idx != 2 || tt.HasText("实况") || a.clip != nil {
		t.Fatalf("after advancing to still slide: idx=%d badge=%v clip=%+v", s.clock.idx, tt.HasText("实况"), a.clip)
	}
}

// clipPreloader records preloadLivePhoto calls and backs each WarmVideo with a
// local HTTP request that unblocks when WarmVideo.Close cancels its context.
type clipPreloader struct {
	mu      sync.Mutex
	urls    []string
	assets  []*media.WarmVideo
	started []chan struct{}
	closed  []*atomic.Bool
	ts      *httptest.Server
}

func newClipPreloader(t *testing.T) *clipPreloader {
	t.Helper()
	stop := make(chan struct{})
	p := &clipPreloader{}
	p.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var idx int
		fmt.Sscanf(r.URL.Path, "/%d.mp4", &idx)
		p.mu.Lock()
		var ch chan struct{}
		var flag *atomic.Bool
		if idx >= 0 && idx < len(p.started) {
			ch, flag = p.started[idx], p.closed[idx]
		}
		p.mu.Unlock()
		if ch != nil {
			select {
			case <-ch:
			default:
				close(ch)
			}
		}
		select {
		case <-r.Context().Done():
			if flag != nil {
				flag.Store(true)
			}
		case <-stop:
		}
	}))
	t.Cleanup(func() {
		close(stop)
		p.ts.Close()
	})
	return p
}

func (p *clipPreloader) preload(ctx context.Context, url string, opts media.StreamOptions) *media.WarmVideo {
	p.mu.Lock()
	idx := len(p.urls)
	p.urls = append(p.urls, url)
	ch := make(chan struct{})
	flag := &atomic.Bool{}
	p.started = append(p.started, ch)
	p.closed = append(p.closed, flag)
	p.mu.Unlock()

	opts.Client = p.ts.Client()
	w := media.PreloadStream(ctx, fmt.Sprintf("%s/%d.mp4", p.ts.URL, idx), opts)
	p.mu.Lock()
	p.assets = append(p.assets, w)
	p.mu.Unlock()
	return w
}

func (p *clipPreloader) snapshot() ([]string, []*media.WarmVideo) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.urls), slices.Clone(p.assets)
}

func (p *clipPreloader) waitStarted(t *testing.T, idx int) {
	t.Helper()
	p.mu.Lock()
	ch := p.started[idx]
	p.mu.Unlock()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("preload %d did not start", idx)
	}
}

func (p *clipPreloader) isClosed(idx int) bool {
	p.mu.Lock()
	flag := p.closed[idx]
	p.mu.Unlock()
	return flag.Load()
}

// Viewing slide 0 (still or live) when slide 1 is a 实况 photo preloads slide
// 1 once without opening a second decoder; advancing to slide 1 consumes that
// WarmVideo and closes it once open completes.
func TestLivePhotoPreloadsNextSlide(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		lives map[int]time.Duration
	}{
		{"still-to-live", map[int]time.Duration{1: 3 * time.Second}},
		{"live-to-live", map[int]time.Duration{0: 3 * time.Second, 1: 3 * time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &clipOpener{}
			pl := newClipPreloader(t)
			v := liveAlbum("p", 3, "", tc.lives)
			a, tt, _ := newAlbumAppWith(t, func(a *app) {
				a.openLivePhoto = o.open
				a.preloadLivePhoto = pl.preload
			}, v)
			run(a, tt, 300*time.Millisecond)

			urls, assets := pl.snapshot()
			wantURL := v.Album.Photos[1].LiveVideoURL
			if !slices.Equal(urls, []string{wantURL}) || len(assets) != 1 || assets[0] == nil {
				t.Fatalf("slide 0 preloads = %q (assets=%d), want [%q]", urls, len(assets), wantURL)
			}
			pl.waitStarted(t, 0)
			if pl.isClosed(0) {
				t.Fatal("preloaded asset was closed while still on slide 0")
			}

			// Advancing to slide 1 consumes the preloaded asset and closes it when done.
			tt.Key(0, ui.KeyRight)
			waitFor(t, a, tt, func() bool {
				_, open := o.clips()
				return len(open) == 1 && open[0].url == wantURL && open[0].Playing()
			})
			waitFor(t, a, tt, func() bool { return pl.isClosed(0) })

			o.mu.Lock()
			gotPreload := o.preloaded[len(o.preloaded)-1]
			o.mu.Unlock()
			if gotPreload != assets[0] {
				t.Fatalf("openLivePhoto got preload %p, want %p", gotPreload, assets[0])
			}
			// Slide 2 is still, so nothing new was preloaded and slide 1 was not re-preloaded.
			urls2, _ := pl.snapshot()
			if !slices.Equal(urls2, []string{wantURL}) || a.clipPreload.asset != nil {
				t.Fatalf("after advancing to slide 1: preloads=%q active=%v", urls2, a.clipPreload.asset != nil)
			}
		})
	}
}

// Pausing, entering 听抖音, or leaving the album immediately cancels/closes
// the preloaded WarmVideo.
func TestLivePhotoPreloadCancelled(t *testing.T) {
	t.Parallel()
	o := &clipOpener{}
	pl := newClipPreloader(t)
	v := liveAlbum("p", 2, "", map[int]time.Duration{1: 3 * time.Second})
	a, tt, _ := newAlbumAppWith(t, func(a *app) {
		a.openLivePhoto = o.open
		a.preloadLivePhoto = pl.preload
	}, v, albumVideo("q", 2, ""))

	// Slide 0 preloads slide 1.
	pl.waitStarted(t, 0)

	// Pausing cancels/closes the preload immediately.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if a.clipPreload.asset != nil {
		t.Fatal("pause left clipPreload active")
	}
	waitFor(t, a, tt, func() bool { return pl.isClosed(0) })

	// Resuming preloads slide 1 again.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	pl.waitStarted(t, 1)

	// Entering 听抖音 cancels/closes the preload immediately.
	if err := tt.Click("听抖音"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.clipPreload.asset != nil {
		t.Fatal("听抖音 left clipPreload active")
	}
	waitFor(t, a, tt, func() bool { return pl.isClosed(1) })

	// Leaving 听抖音 preloads slide 1 again.
	if err := tt.Click("听抖音"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	pl.waitStarted(t, 2)

	// Stepping to the next post cancels/closes the preload immediately.
	a.lastNav = time.Time{}
	a.step(1)
	tt.Frame()
	if a.clipPreload.asset != nil {
		t.Fatal("leaving album left clipPreload active")
	}
	waitFor(t, a, tt, func() bool { return pl.isClosed(2) })
}

// On the last slide with autoNext enabled and a next post in feed, it does not
// wrap-preload slide 0; with autoNext disabled, it wraps and preloads slide 0.
func TestLivePhotoPreloadAutoNextLastSlide(t *testing.T) {
	t.Parallel()
	o := &clipOpener{}
	pl := newClipPreloader(t)
	v := liveAlbum("p", 2, "", map[int]time.Duration{0: 3 * time.Second})
	a, tt, _ := newAlbumAppWith(t, func(a *app) {
		a.autoNext = true
		a.openLivePhoto = o.open
		a.preloadLivePhoto = pl.preload
	}, v, albumVideo("q", 2, ""))

	// Move to last slide (slide 1, still). With autoNext=true and a next post,
	// it will advance to post "q" rather than wrapping to slide 0.
	tt.Key(0, ui.KeyRight)
	run(a, tt, 200*time.Millisecond)
	if urls, _ := pl.snapshot(); len(urls) != 0 || a.clipPreload.asset != nil {
		t.Fatalf("autoNext=true on last slide preloaded %q", urls)
	}

	// Turning autoNext off allows wrapping back to slide 0, so slide 0 preloads.
	a.autoNext = false
	tt.Frame()
	urls, _ := pl.snapshot()
	if !slices.Equal(urls, []string{v.Album.Photos[0].LiveVideoURL}) || a.clipPreload.asset == nil {
		t.Fatalf("autoNext=false on last slide preloaded %q (asset=%v)", urls, a.clipPreload.asset != nil)
	}
}

// #992: going round a post's ends says so, as 沉浸播放 hides the count that
// would tell; a step within them says nothing.
func TestAlbumWrapSaysSo992(t *testing.T) {
	t.Parallel()
	a, tt, _ := newAlbumApp(t, albumVideo("p", 3, ""))
	s := a.cur().list[0]
	for _, want := range []int{1, 2} {
		tt.Key(0, ui.KeyRight)
		tt.Frame()
		if s.clock.idx != want || tt.HasText("已回到第一张") || tt.HasText("已回到最后一张") {
			t.Fatalf("→ to picture %d (want %d) said %q", s.clock.idx, want, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if s.clock.idx != 0 || !tt.HasText("已回到第一张") {
		t.Fatalf("→ past the last: picture %d, %q", s.clock.idx, tt.Texts())
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if s.clock.idx != 2 || !tt.HasText("已回到最后一张") {
		t.Fatalf("← before the first: picture %d, %q", s.clock.idx, tt.Texts())
	}
}

// #992: with 连播 on, a post swiped away on its last picture starts again
// from its first when the list comes back to it, rather than going straight
// on with the dwell it had left.
func TestAlbumReturnAfterSwipeAway992(t *testing.T) {
	t.Parallel()
	a, tt, _ := newAlbumApp(t, albumVideo("p", 2, "https://x.test/m.mp3"), albumVideo("q", 2, ""))
	a.autoNext = true
	s := a.cur().list[0]
	run(a, tt, 2*albumDwell-300*time.Millisecond)
	if a.cur().idx != 0 || s.clock.idx != 1 {
		t.Fatalf("before the swipe: post %d, picture %d, want the last picture of the first", a.cur().idx, s.clock.idx)
	}
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyDown)
	run(a, tt, time.Second)
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyUp)
	run(a, tt, time.Second)
	if p := a.cur(); p.idx != 0 || s.clock.idx != 0 {
		t.Fatalf("a second after ↑: post %d, picture %d, want the first picture of the first post", p.idx, s.clock.idx)
	}
	run(a, tt, albumDwell)
	if p := a.cur(); p.idx != 0 || s.clock.idx != 1 {
		t.Fatalf("a dwell on: post %d, picture %d, want the second picture of the first post", p.idx, s.clock.idx)
	}
}
