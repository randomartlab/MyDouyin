package app

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/media"
)

// A 图文 post (dy.Video.Album) plays as a slideshow: each picture shows for
// albumDwell, then the next; after the last, 连播 goes to the next video and
// otherwise the first picture comes again. Its music, if it has any, loops
// under it (musicPlayer). A 实况 picture plays its clip over it, silent as
// Douyin's are, and shows long enough for the clip to play through.
const (
	albumDwell      = 3500 * time.Millisecond
	maxLiveDwell    = 10 * time.Second // a 实况 picture shows its clip's length, up to this
	albumSegmentMax = 20               // up to this many pictures the progress is a bar each; more, one scrubber and a count
	albumMusicWait  = 8 * time.Second

	// A 2400 px picture decodes to 12–23 MB. Keep albums in their own
	// cache so paging through them doesn't evict the feed's covers.
	photoEdge   = 2400
	photoKeep   = 6
	photoBudget = 96 << 20
)

// musicPlayer plays a 图文 post's music: media.Music, a test's own.
type musicPlayer interface {
	Play()
	Pause()
	Playing() bool
	SetMuted(bool)
	SetVolume(float64)
	SetLoudnessNorm(bool)
	Close()
}

// quieterMusic is music Douyin turned down (image_album_music_info.volume):
// the player's volume times gain.
type quieterMusic struct {
	musicPlayer
	gain float64
}

func (m quieterMusic) SetVolume(v float64) { m.musicPlayer.SetVolume(v * m.gain) }

// openMusic opens a 图文 post's music through the system's player.
func openMusic(ctx context.Context, url string, opts media.StreamOptions, start, end time.Duration) (musicPlayer, error) {
	m, err := media.OpenMusic(ctx, url, opts, start, end)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// prepareAlbum opens s, a 图文 post: its music, if it has any, within
// albumMusicWait; without it the pictures show silent. A post from the disk
// cache is read again first, its addresses signed long ago.
func (a *app) prepareAlbum(ctx context.Context, s *slot) {
	gen, v, cached, open := s.loadGen, s.v, s.cached, a.openMusic
	opts := a.vodOptions(v)
	cancel := s.cancel
	go func() {
		var fresh *dy.Video
		if cached && v.ID != "" && a.c != nil && !a.isTikTok() {
			if fv, err := a.c.Video(v.ID); err == nil && fv.IsAlbum() {
				v, fresh = fv, &fv
			}
		}
		// TikTok's lists leave out the music's address; its item detail has it.
		if a.isTikTok() && a.tt != nil && v.ID != "" && v.Album.MusicURL == "" {
			if fv, err := a.tt.Video(v.ID); err == nil && fv.IsAlbum() && fv.Album.MusicURL != "" {
				v, fresh = fv, &fv
			} else if err != nil {
				log.Printf("tiktok: detail of photo post %s: %v", v.ID, err)
			}
		}
		var music musicPlayer
		var err error
		if al := v.Album; al.MusicURL != "" && open != nil {
			mctx, mcancel := context.WithTimeout(ctx, albumMusicWait)
			music, err = open(mctx, al.MusicURL, opts, al.MusicStart, al.MusicEnd)
			mcancel()
			if g := al.MusicGain(); music != nil && g < 1 {
				music = quieterMusic{music, g}
			}
		}
		a.post(func() {
			if gen != s.loadGen || s.gone {
				if music != nil {
					music.Close()
				}
				cancel()
				return
			}
			if fresh != nil {
				s.v = *fresh
			}
			s.cached, s.loading, s.cancel = false, false, nil
			cancel()
			s.players, s.err = players{album: true, music: music}, nil
			if err != nil && ctx.Err() == nil {
				log.Printf("douyin: music of %s: %v", v.ID, err)
				a.toast = "这条图文的配乐没加载出来"
			}
			a.fill()
		})
	}()
}

// clockNow is the time the slideshows keep: the wall clock, or a test's.
func (a *app) clockNow() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// albumClock is where a slideshow is: the picture shown, and how long it has
// shown while playing.
type albumClock struct {
	idx    int
	since  time.Time     // when it went on playing; zero while paused
	shown  time.Duration // how long idx showed before since
	before time.Duration // how long the post played before idx came, for 已看 and the comments fetched ahead
}

func (c *albumClock) running() bool { return !c.since.IsZero() }

// elapsed is how long the picture shown has shown, playing.
func (c *albumClock) elapsed(now time.Time) time.Duration {
	if c.running() {
		return c.shown + now.Sub(c.since)
	}
	return c.shown
}

// played is how long the post has played on screen, all its pictures.
func (c *albumClock) played(now time.Time) time.Duration { return c.before + c.elapsed(now) }

func (c *albumClock) run(now time.Time) {
	if !c.running() {
		c.since = now
	}
}

func (c *albumClock) stop(now time.Time) {
	if c.running() {
		c.shown += now.Sub(c.since)
		c.since = time.Time{}
	}
}

// show puts picture i on, its dwell from the start.
func (c *albumClock) show(i int, now time.Time) {
	c.before += c.elapsed(now)
	c.idx, c.shown = i, 0
	if c.running() {
		c.since = now
	}
}

// albumOpen reports whether s is a 图文 post prepared to play.
func (s *slot) albumOpen() bool { return s.album && s.v.IsAlbum() }

// opened reports whether s has what plays it: a player, or a 图文 post's
// slideshow (whose music may be none).
func (s *slot) opened() bool { return s.vp != nil || s.album }

// photos is s's pictures; nil for a video.
func (s *slot) photos() []dy.Photo {
	if !s.v.IsAlbum() {
		return nil
	}
	return s.v.Album.Photos
}

// photoAt is s's picture shown, clamped to those it has.
func (s *slot) photoAt() (dy.Photo, int) {
	ps := s.photos()
	if len(ps) == 0 {
		return dy.Photo{}, 0
	}
	i := min(max(s.clock.idx, 0), len(ps)-1)
	return ps[i], i
}

// photo returns picture ph from the pictures' cache, its JPEG if the WebP
// failed; nil while it loads.
func (a *app) photo(ph dy.Photo) *ui.Bitmap {
	bmp := a.photos.getSized(ph.URL, photoEdge)
	if bmp == nil && ph.FallbackURL != "" && ph.FallbackURL != ph.URL && a.photos.failedAt(ph.URL) {
		bmp = a.photos.getSized(ph.FallbackURL, photoEdge)
	}
	return bmp
}

// photoFailed reports whether ph failed to load, WebP and JPEG.
func (a *app) photoFailed(ph dy.Photo) bool {
	return a.photos.failedAt(ph.URL) && (ph.FallbackURL == "" || ph.FallbackURL == ph.URL || a.photos.failedAt(ph.FallbackURL))
}

// prefetchPhotos loads the pictures around the one s shows, the one before
// it and the two after: never all of a post of 100.
func (a *app) prefetchPhotos(s *slot) {
	ps := s.photos()
	if len(ps) == 0 {
		return
	}
	_, i := s.photoAt()
	for _, d := range []int{0, 1, -1, 2} {
		if len(ps) > d && (d >= 0 || len(ps) > 2) {
			a.photo(ps[(i+d+len(ps))%len(ps)])
		}
	}
}

// syncPhotos releases the full-resolution photo cache once the current short
// video is no longer a 图文 post (nor is the next item about to preload one,
// nor is the photo lightbox viewing from it).
func (a *app) syncPhotos(p *page) {
	if a.photos == nil || len(a.photos.m) == 0 {
		return
	}
	if a.picViewer.open && a.picViewer.img == a.photos {
		return
	}
	if p != nil && p.plays() {
		if p.idx >= 0 && p.idx < len(p.list) && p.list[p.idx].v.IsAlbum() {
			return
		}
		if p.idx+1 >= 0 && p.idx+1 < len(p.list) && p.list[p.idx+1].v.IsAlbum() {
			return
		}
	}
	a.photos.clear()
}

// refreshPhotos reads s's post again once its picture shown failed.
func (a *app) refreshPhotos(s *slot) {
	if ph, _ := s.photoAt(); a.photoFailed(ph) {
		a.refreshAlbum(s)
	}
}

// refreshAlbum reads s's post again, once: a picture or a 实况 clip failed,
// the signed addresses of a list loaded long ago, or of the disk cache,
// expired.
func (a *app) refreshAlbum(s *slot) {
	if s.photosFresh || a.c == nil || a.isTikTok() { // a.c reads Douyin, not TikTok
		return
	}
	s.photosFresh = true
	id := s.v.ID
	go func() {
		v, err := a.c.Video(id)
		a.post(func() {
			if err == nil && v.IsAlbum() && s.v.ID == id {
				s.v.Album = v.Album
			}
		})
	}()
}

// albumPlaying reports whether s's slideshow plays: s shown, opened, not paused.
func (a *app) albumPlaying(s *slot) bool {
	if !s.albumOpen() || a.paused || len(a.pages) == 0 {
		return false
	}
	p := a.cur()
	return p.plays() && p.idx < len(p.list) && p.list[p.idx] == s
}

// showPhoto shows s's picture i, which a press chose: its dwell from the start.
func (a *app) showPhoto(s *slot, i int) {
	ps := s.photos()
	if len(ps) == 0 {
		return
	}
	s.clock.show((i%len(ps)+len(ps))%len(ps), a.clockNow())
}

// stepPhoto shows s's next picture (d 1) or the last (-1), round the ends,
// and says so going round: 沉浸播放 hides the count that would tell (#992).
func (a *app) stepPhoto(s *slot, d int) {
	_, i := s.photoAt()
	if n := len(s.photos()); n > 1 {
		switch {
		case i+d >= n:
			a.toast = "已回到第一张"
		case i+d < 0:
			a.toast = "已回到最后一张"
		}
	}
	a.showPhoto(s, i+d)
}

// rewindAlbum has s, a 图文 post put away on its last picture, start again
// from its first: back on it, the last one's dwell would be over at once and
// 连播 would go straight on again, as it did after a swipe away (#806, #992).
func (s *slot) rewindAlbum(now time.Time) {
	if n := len(s.photos()); n > 0 && s.clock.idx >= n-1 {
		s.clock.show(0, now)
	}
}

// tickAlbum moves s's slideshow on as now finds it and returns how long
// until it moves again, 0 for not while it is as it is.
func (a *app) tickAlbum(s *slot, now time.Time) time.Duration {
	if !s.albumOpen() || !s.clock.running() {
		return 0
	}
	n := len(s.photos())
	ph, i := s.photoAt()
	if left := photoDwell(ph) - s.clock.elapsed(now); left > 0 {
		return left
	}
	if left := a.clipLeft(s, i, ph, s.clock.elapsed(now)); left > 0 {
		return left
	}
	p := a.cur()
	switch {
	case i < n-1:
		s.clock.show(i+1, now)
	case a.autoNext && a.hasAutoNext(p) && p.list[p.idx] == s:
		s.clock.stop(now) // once: the step comes after this frame
		a.advanceAfterFrame(p, s)
		return 0
	case n > 1:
		s.clock.show(0, now)
	default:
		return 0 // a single picture stays
	}
	next, _ := s.photoAt()
	return photoDwell(next)
}

// clipLeft is how much longer picture i of s, ph, shown for shown, waits
// for its clip: the clip's length from its first picture, up to
// maxLiveDwell, not from the picture's, as a clip slow to open was cut off
// (a 3 s one that took 2 s showed 1.5 s, #69); while it opens, till
// maxLiveDwell, then the picture goes on still; a replay, to its end.
func (a *app) clipLeft(s *slot, i int, ph dy.Photo, shown time.Duration) time.Duration {
	c := a.clip
	if c == nil || c.s != s || c.idx != i || c.done || c.failed {
		return 0
	}
	const poll = 100 * time.Millisecond
	switch {
	case c.replay:
		return poll
	case c.from < 0:
		return onOff(shown < maxLiveDwell, poll, 0)
	}
	return c.from + min(ph.LiveDuration, maxLiveDwell) - shown
}

// photoDwell is how long ph shows at least: albumDwell, or a 实况
// picture's clip through, up to maxLiveDwell, which clipLeft holds it for
// past this when the clip was slow to start.
func photoDwell(ph dy.Photo) time.Duration {
	if ph.IsLive() {
		return max(albumDwell, min(ph.LiveDuration, maxLiveDwell))
	}
	return albumDwell
}

// liveClip is the 实况 clip of picture idx of s, url: opening while cancel
// is set, then playing in pl, or failed, its picture left still.
type liveClip struct {
	s      *slot
	idx    int
	url    string
	pl     players
	cancel context.CancelFunc
	failed bool
	// from is how long the picture had shown when the clip showed its
	// first picture, -1 before; done is the clip played through once.
	from time.Duration
	done bool
	// replay is a play the 实况 badge asked for: it plays through once
	// whether the slideshow plays or not, timed from started, its first
	// picture, and the slideshow waits for it.
	replay  bool
	started time.Time
}

// clipEndMargin is how early a clip that played through gives way to its
// picture: Media Foundation's loop shows the clip's start again within
// it (a 1.578 s clip went from 1.569 s to 0.056 s, MSI, 2026-12-03).
const clipEndMargin = 100 * time.Millisecond

// clipDone reports whether c, the clip of picture ph, has played through
// once, by the slideshow's clock, which pauses with it. The picture then
// shows still, as a Live Photo does: the clip is Douyin's only 720p one
// and framed apart from the picture, so a loop showed a softer picture
// jumping back to its start, cut off wherever the dwell ended it (#59).
func (a *app) clipDone(c *liveClip, ph dy.Photo) bool {
	if c.done {
		return true
	}
	now := a.clockNow()
	shown := c.s.clock.elapsed(now)
	if c.from < 0 {
		if videoPictureReady(c.pl.vp) && c.pl.vp.Playing() {
			c.from, c.started = shown, now
		}
		return false
	}
	played := shown - c.from
	if c.replay {
		played = now.Sub(c.started)
	}
	c.done = ph.LiveDuration > 0 && played >= ph.LiveDuration-clipEndMargin
	return c.done
}

// replayClip plays the clip of the 实况 picture shown again from its start,
// as Douyin's press on a Live Photo does: the clip is only 2–3 s, and once
// played the picture stays still (#69). The clip opens anew, which starts it
// at 0 on every player, and plays even while the slideshow is paused.
func (a *app) replayClip() {
	c := a.clip
	if c == nil || c.pl.vp == nil {
		return
	}
	s, i, url := c.s, c.idx, c.url
	a.closeClip()
	a.openClip(s, i, url)
	a.clip.replay = true
}

// clipPreload warms at most one upcoming 实况 clip without opening a decoder.
type clipPreload struct {
	slot  *slot
	idx   int
	url   string
	asset *media.WarmVideo
}

func (p *clipPreload) close() {
	if p.asset != nil {
		p.asset.Close()
	}
	*p = clipPreload{}
}

// openLiveClip opens a 实况 clip as a video plays, looping. Its sound
// stays off (play(false)): Douyin's clips carry a silent track, and the
// post's music, played on under it, is its sound.
func (a *app) openLiveClip(ctx context.Context, url string, opts media.StreamOptions, preload *media.WarmVideo) (players, error) {
	if preload != nil {
		defer preload.Close()
	}
	native := a.win != nil && media.NativeAvailable
	var stream *media.Live
	if preload != nil {
		stream, _ = preload.OpenContext(ctx, native)
	}
	if stream == nil {
		var err error
		if stream, err = openVOD(ctx, url, opts, native); err != nil {
			return players{}, err
		}
	}
	return vodPlayers(ctx, stream, native, 0)
}

// clipWanted is the 实况 picture whose clip plays: the current item's
// picture shown, when that is a 实况 one and the picture shows (not 听抖音).
func (a *app) clipWanted() (*slot, dy.Photo, int) {
	if !a.isShortVideo() || a.listen || len(a.pages) == 0 {
		return nil, dy.Photo{}, 0
	}
	p := a.cur()
	if !p.plays() || p.idx >= len(p.list) || !p.list[p.idx].albumOpen() {
		return nil, dy.Photo{}, 0
	}
	s := p.list[p.idx]
	if ph, i := s.photoAt(); ph.IsLive() {
		return s, ph, i
	}
	return nil, dy.Photo{}, 0
}

// syncClip keeps the clip of the 实况 picture shown open, playing while its
// slideshow plays and paused with it, and no other open: another picture,
// item, page or mode, or 听抖音, closes it. Each frame and each sync runs it.
func (a *app) syncClip() {
	s, ph, i := a.clipWanted()
	c := a.clip
	if c != nil && (c.s != s || c.idx != i || c.url != ph.LiveVideoURL) {
		a.closeClip()
		c = nil
	}
	switch {
	case s == nil:
	case c == nil:
		a.openClip(s, i, ph.LiveVideoURL)
	case c.pl.vp == nil: // opening, or failed
	case c.pl.vp.Err() != nil:
		a.clipFailed(c, c.pl.vp.Err())
	case a.clipDone(c, ph):
		if c.pl.vp.Playing() {
			c.pl.pause()
		}
	case (a.albumPlaying(s) || c.replay) != c.pl.vp.Playing():
		if a.albumPlaying(s) || c.replay {
			c.pl.play(s.v.Album.MusicURL == "")
		} else {
			c.pl.pause()
		}
	}
	a.syncClipPreload()
}

// syncClipPreload keeps at most one next 实况 clip warmed without opening a
// second hardware decoder.
func (a *app) syncClipPreload() {
	if !a.isShortVideo() || a.listen || a.paused || len(a.pages) == 0 {
		a.clipPreload.close()
		return
	}
	p := a.cur()
	if !p.plays() || p.idx >= len(p.list) || !p.list[p.idx].albumOpen() {
		a.clipPreload.close()
		return
	}
	s := p.list[p.idx]
	ps := s.photos()
	if len(ps) <= 1 {
		a.clipPreload.close()
		return
	}
	_, i := s.photoAt()
	ni := i + 1
	if ni >= len(ps) {
		if a.autoNext && a.hasAutoNext(p) {
			a.clipPreload.close()
			return
		}
		ni = 0
	}
	next := ps[ni]
	url := next.LiveVideoURL
	if !next.IsLive() || url == "" {
		a.clipPreload.close()
		return
	}
	preload := a.preloadLivePhoto
	if preload == nil {
		if a.win == nil {
			a.clipPreload.close()
			return
		}
		preload = media.PreloadStream
	}
	if a.clipPreload.slot == s && a.clipPreload.idx == ni && a.clipPreload.url == url {
		return
	}
	a.clipPreload.close()
	if strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://") {
		a.clipPreload = clipPreload{slot: s, idx: ni, url: url, asset: preload(context.Background(), url, a.vodOptions(s.v))}
	}
}

// openClip opens picture i's clip of s, url; syncClip plays it once open.
func (a *app) openClip(s *slot, i int, url string) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &liveClip{s: s, idx: i, url: url, cancel: cancel, from: -1}
	a.clip = c
	var preload *media.WarmVideo
	if a.clipPreload.url == url && a.clipPreload.asset != nil {
		preload = a.clipPreload.asset
		a.clipPreload = clipPreload{}
	}
	open := a.openLivePhoto
	if open == nil {
		if preload != nil {
			preload.Close()
		}
		c.failed, c.cancel = true, nil
		cancel()
		return
	}
	opts := a.vodOptions(s.v)
	go func() {
		if preload != nil {
			defer preload.Close()
		}
		pl, err := open(ctx, url, opts, preload)
		a.post(func() {
			cancel()
			if a.clip != c {
				pl.close()
				return
			}
			c.cancel = nil
			if err != nil {
				a.clipFailed(c, err)
				return
			}
			c.pl = pl
			a.syncClip()
		})
	}()
}

// clipFailed leaves c's picture still, and reads its post again in case the
// clip's signed address expired: a fresh one opens anew.
func (a *app) clipFailed(c *liveClip, err error) {
	log.Printf("douyin: 实况 clip %d of %s: %v", c.idx+1, c.s.v.ID, err)
	c.pl.close()
	c.pl, c.failed = players{}, true
	a.refreshAlbum(c.s)
}

// closeClip stops the clip open, or opening, and lets it go.
func (a *app) closeClip() {
	c := a.clip
	if c == nil {
		return
	}
	if c.cancel != nil {
		c.cancel()
	}
	c.pl.close()
	a.clip = nil
}

// clipPlayer is what plays the clip of s's picture shown, nil while none
// does or once it played through.
func (a *app) clipPlayer(s *slot) videoPlayer {
	c := a.clip
	if c == nil || c.s != s || c.done {
		return nil
	}
	if _, i := s.photoAt(); c.idx != i {
		return nil
	}
	return c.pl.vp
}

// albumPicture draws s's picture shown on surface, its 实况 clip once that
// shows a picture; till then the picture, or the cover while it loads,
// over the clip's layer.
func (a *app) albumPicture(c *ui.Context, s *slot, surface *nativeSurface, radius float32) {
	ph, i := s.photoAt()
	a.prefetchPhotos(s)
	a.refreshPhotos(s)
	clip := a.clipPlayer(s)
	if clip != nil {
		surface.video(c, clip, false, ui.Element{}, radius).Fill().Fit(ui.Contain)
		if videoPictureReady(clip) {
			return
		}
	}
	ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGB(0, 0, 0)).PassThrough().Children(func() {
		if bmp := a.photo(ph); bmp != nil {
			ui.Image(c.Key(fmt.Sprint("photo", i)), bmp).Fill().Fit(ui.Contain)
		} else if bmp := a.img.get(s.v.Poster); bmp != nil && i == 0 {
			ui.Image(c, bmp).Fill().Fit(ui.Contain)
		} else {
			ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
				ui.Text(c, tl(onOff(a.photoFailed(ph), "图片没载入", "图片载入中…"))).FontSize(13).TextColor(vid.muted)
			})
		}
	})
}

// livePhotoBadge marks a 实况 picture at the stage's top left, under the
// strip that drags the window in 网页全屏.
func (a *app) livePhotoBadge(c *ui.Context, s *slot) {
	if ph, _ := s.photoAt(); !ph.IsLive() {
		return
	}
	top := float32(14)
	if a.theater && !a.fullScreen() {
		top += theaterDragH
	}
	done := a.clip != nil && a.clip.s == s && a.clip.done
	b := ui.ButtonBase(c.Key("live-photo")).Absolute().Top(top).Left(14).Height(24).PaddingX(9).Gap(4).Radius(12).Row().AlignItems(ui.Center).
		FocusRing(false).Label(tl("再播一遍实况"))
	b.Background(ui.RGBA(0, 0, 0, onOff[float32](b.Hovered(), 0.65, 0.45)))
	b.Children(func() {
		ui.Icon(c, iconLivePhoto).Size(14, 14).TextColor(white)
		ui.Text(c, tl(onOff(done || b.Hovered(), "实况 · 再播一遍", "实况"))).FontSize(12).FontWeight(600).TextColor(white)
	})
	if b.Clicked() {
		a.replayClip()
	}
}

// albumNav is the presses to s's picture before and after, beside the
// picture h tall, which takes the presses on it to pause. It reports whether
// either button is hovered so the stage HUD stays pinned under the pointer.
func (a *app) albumNav(c *ui.Context, s *slot, h, alpha float32, active bool) bool {
	if len(s.photos()) < 2 || a.clear || alpha <= 0.01 && !active {
		return false
	}
	hovered := false
	for _, it := range []struct {
		key   string
		icon  *ui.SVG
		label string
		d     int
	}{{"photo-prev", iconBack, "上一张", -1}, {"photo-next", iconNext, "下一张", 1}} {
		b := ui.ButtonBase(c.Key(it.key)).Absolute().Top(max(0, h/2-20)).Size(40, 40).Radius(20).Center().FocusRing(false).Label(tl(it.label)).Opacity(alpha)
		if !active {
			b.PassThrough()
		}
		if it.d < 0 {
			b.Left(16)
		} else {
			b.Right(84) // clear of the rail
		}
		if b.Hovered() {
			hovered = true
		}
		b.Background(onOff(b.Hovered(), ui.RGBA(0, 0, 0, 0.55), ui.RGBA(0, 0, 0, 0.35)))
		b.Children(func() { ui.Icon(c, it.icon).Size(18, 18).TextColor(white) })
		if b.Clicked() {
			a.stepPhoto(s, it.d)
		}
	}
	return hovered
}

// albumProgress is a slideshow's progress over its bar: a bar for each
// picture, the one shown filling over its dwell, for up to albumSegmentMax
// pictures; for more, one line to press or drag to a picture. Either takes
// a press to its picture.
func (a *app) albumProgress(c *ui.Context, s *slot) {
	n := len(s.photos())
	if n < 2 {
		return
	}
	bar := ui.Box(c.Key("album-progress")).Height(18).Margin(0, 12).Cursor(ui.CursorPointer).Label(tl("图片进度"))
	w := bar.Bounds().W
	at := func(x float32) int {
		if w <= 0 {
			return 0
		}
		return min(n-1, max(0, int(x/w*float32(n))))
	}
	bar.HandleInput(func(ev ui.InputEvent) bool {
		switch {
		case ev.Kind == ui.InputPointerDown && ev.Button == 0:
			a.dragging = n > albumSegmentMax
			a.showPhoto(s, at(ev.X))
			return true
		case ev.Kind == ui.InputPointerMove && a.dragging:
			if i := at(ev.X); i != s.clock.idx {
				a.showPhoto(s, i)
			}
			return true
		case ev.Kind == ui.InputPointerUp:
			a.dragging = false
			return true
		}
		return false
	})
	_, _, hot := bar.PointerPosition()
	clock := s.clock
	ph, _ := s.photoAt()
	dwell := photoDwell(ph)
	playing := clock.running()
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		h := onOff(hot || a.dragging, float32(5), 3)
		y := r.Y + r.H/2 - h/2
		f := min(1, float32(clock.elapsed(a.clockNow()))/float32(dwell))
		if playing {
			p.AnimationFrameRate(progressFPS)
		}
		if n > albumSegmentMax {
			p.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: h}, ui.RGBA(255, 255, 255, 0.3), h/2)
			p.Fill(ui.Rect{X: r.X, Y: y, W: r.W * (float32(clock.idx) + f) / float32(n), H: h}, white, h/2)
			return
		}
		const gap = 4
		segW := (r.W - gap*float32(n-1)) / float32(n)
		for i := range n {
			x := r.X + float32(i)*(segW+gap)
			p.Fill(ui.Rect{X: x, Y: y, W: segW, H: h}, ui.RGBA(255, 255, 255, 0.3), h/2)
			switch {
			case i < clock.idx:
				p.Fill(ui.Rect{X: x, Y: y, W: segW, H: h}, white, h/2)
			case i == clock.idx:
				p.Fill(ui.Rect{X: x, Y: y, W: segW * f, H: h}, white, h/2)
			}
		}
	})
}

// albumControls is a 图文 post's bar: its progress over play, the picture's
// number and the music's name, 连播, 清屏, the pictures whole, 小窗, the
// volume and the fills. A slideshow has no definition, speed, bullet
// comments or captions.
func (a *app) albumControls(c *ui.Context, s *slot, w, alpha float32, active bool) {
	ph, _ := s.photoAt()
	const base = 20 + 32 + 120 + 33 + 32 + 32 + 4*6 + 24
	fit := a.fitSize(c, ph.W, ph.H, w, base, a.commentsPanel(c))
	room := w - base - fit.width()
	fits := func(need float32) bool {
		if w > 0 && room < need {
			return false
		}
		room -= need
		return true
	}
	col := ui.Column(c.Key("controls")).Absolute().Left(0).Right(0).Bottom(0).
		Opacity(alpha).Translate(0, (1-alpha)*8).
		Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.5), 180)
	if !active {
		col.PassThrough()
	}
	col.Children(func() {
		a.albumProgress(c, s)
		ui.Row(c).Height(44).PaddingX(10).Gap(6).AlignItems(ui.Center).Children(func() {
			if iconButton(c.Key("toggle"), onOff(a.paused, iconPlay, iconPause), 16, white, onOff(a.paused, "播放", "暂停")).Clicked() {
				if !a.blurClick.consumeClick(a.clockNow()) {
					a.toggle()
				}
			}
			ui.Text(c, tl(albumCount(s))).FontSize(12).FontWeight(500).TextColor(ui.RGBA(255, 255, 255, 0.85)).Margin(0, 6, 0, 2).
				SingleLine().Shrink(1).MinWidth(0)
			ui.Box(c).Grow(1)
			if fits(75) && toggleChip(c.Key("next"), "连播", a.autoNext).Clicked() {
				a.autoNext = !a.autoNext
			}
			if a.cur().ordered() && fits(75) && toggleChip(c.Key("reverse"), "倒序", a.reverseNext).Clicked() {
				a.reverseNext = !a.reverseNext
			}
			if fits(75) && toggleChip(c.Key("clear"), "清屏", a.clear).Clicked() {
				a.setClear(!a.clear)
			}
			if fits(39) && iconButton(c.Key("photo-full"), iconZoomIn, 17, white, "查看原图").Clicked() {
				a.openPhotoViewer(s)
			}
			if fits(39) && iconButton(c.Key("pip"), iconPip, 17, onOff(a.pipOn, vid.accent, white), onOff(a.pipOn, "关闭小窗", "小窗")).Clicked() {
				a.setPip(!a.pipOn)
			}
			a.volumeButton(c)
			a.fitButton(c, "fit", fit)
			if iconButton(c.Key("theater"), onOff(a.theater && !a.fullScreen(), iconUnfill, iconFillWindow), 16, white, onOff(a.theater && !a.fullScreen(), "退出网页全屏", "网页全屏")).Clicked() {
				a.toggleTheater()
			}
			full := a.fullScreen()
			if iconButton(c.Key("full"), onOff(full, iconShrink, iconExpand), 16, white, onOff(full, "退出全屏", "全屏")).Clicked() {
				a.toggleFullScreen()
			}
		})
	})
}

// albumCount is the bar's 3 / 9, with the music's name after it.
func albumCount(s *slot) string {
	_, i := s.photoAt()
	text := fmt.Sprintf("%d / %d", i+1, len(s.photos()))
	if t := s.v.Album.MusicTitle; t != "" && s.v.Album.MusicURL != "" {
		text += "  ♪ " + t
	}
	return text
}

// openPhotoViewer shows s's pictures whole in the picture viewer, the one
// shown first, to zoom, copy and save; the slideshow waits meanwhile.
func (a *app) openPhotoViewer(s *slot) {
	ps := s.photos()
	pics := make([]dy.CommentPic, len(ps))
	for i, ph := range ps {
		// No Thumb: the viewer would keep it at 256 px under the key the stage reads.
		pics[i] = dy.CommentPic{Origin: firstNonEmptyURL(ph.FallbackURL, ph.URL)}
	}
	_, i := s.photoAt()
	if !a.paused {
		a.toggle()
	}
	a.openPicViewer(a.photos, pics, i)
	a.picViewer.label = "查看原图"
	a.picViewer.saveTitle = "保存图片"
	a.picViewer.saveBase = "photo"
	a.picViewer.fullEdge = photoEdge
}

func firstNonEmptyURL(us ...string) string {
	for _, u := range us {
		if u != "" {
			return u
		}
	}
	return ""
}

// photoSource is the address a picture is saved from: Douyin's download,
// else the JPEG it shows.
func photoSource(ph dy.Photo) string { return firstNonEmptyURL(ph.DownloadURL, ph.FallbackURL, ph.URL) }

// albumDir is the folder in Downloads a post's pictures go to.
func albumDir(platform string, v dy.Video) string {
	name := fileName(platform, v)
	return name[:len(name)-len(filepath.Ext(name))]
}

// photoName is the file of picture i of a post of n in its folder: 01.jpeg,
// 001.jpeg for a post of 100 or more.
func photoName(n, i int, ext string) string {
	width := 2
	if n >= 100 {
		width = 3
	}
	return fmt.Sprintf("%0*d%s", width, i+1, ext)
}

// saveShownPhoto downloads the picture of s shown to its post's folder in
// Downloads, Downloads/抖音-<author>-<id>/, where save puts them all.
func (a *app) saveShownPhoto(s *slot) {
	if s.saved == "保存中…" || !s.v.IsAlbum() {
		return
	}
	downloads, err := downloadsDir()
	if err != nil {
		s.saved = "下载失败：" + err.Error()
		return
	}
	dir := filepath.Join(downloads, albumDir(onOff(a.isTikTok(), platformTikTok, platformDouyin), s.v))
	ps := s.photos()
	_, from := s.photoAt()
	n := len(ps)
	ps = ps[from : from+1]
	fetch := a.fetchImage
	s.saved = "保存中…"
	go func() {
		saved, err := savePhotoFiles(context.Background(), fetch, dir, ps, n, from, nil)
		a.post(func() {
			if err != nil {
				log.Printf("douyin: saved %d of %d pictures of %s: %v", saved, len(ps), s.v.ID, err)
				s.saved = "下载失败：" + err.Error()
			} else {
				s.saved = fmt.Sprintf("已存到 下载/%s（%d 张）", filepath.Base(dir), saved)
			}
			a.toast = s.saved
		})
	}()
}

// savePhotoFiles writes ps, pictures from+0… of a post of n, to dir, each
// from the first of its sources that answers, until ctx is done. done hears
// each one written.
func savePhotoFiles(ctx context.Context, fetch func(string) ([]byte, error), dir string, ps []dy.Photo, n, from int, done func(saved int)) (int, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	for i, ph := range ps {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		var data []byte
		var used string
		var err error
		for _, candidate := range []string{photoSource(ph), ph.FallbackURL, ph.URL} {
			if candidate == "" || candidate == used {
				continue
			}
			used = candidate
			if data, err = fetch(candidate); err == nil {
				break
			}
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, photoName(n, from+i, guessImageExt(used, data))), data, 0o644)
		}
		if err != nil {
			return i, err
		}
		if done != nil {
			done(i + 1)
		}
	}
	return len(ps), nil
}

// saveLiveClip downloads the 实况 clip of s's picture shown to its post's
// folder in Downloads, beside the picture as save names it: 02.mp4
// by 02.jpeg.
func (a *app) saveLiveClip(s *slot) {
	ph, i := s.photoAt()
	if s.saved == "保存中…" || !ph.IsLive() || a.c == nil {
		return
	}
	downloads, err := downloadsDir()
	if err != nil {
		s.saved = "下载失败：" + err.Error()
		return
	}
	dir := filepath.Join(downloads, albumDir("抖音", s.v))
	dst := filepath.Join(dir, photoName(len(s.photos()), i, ".mp4"))
	download := a.c.Download
	s.saved = "保存中…"
	go func() {
		err := download(ph.LiveVideoURL, dst, nil) // a few hundred KB
		a.post(func() {
			if err != nil {
				log.Printf("douyin: 实况 clip %d of %s: %v", i+1, s.v.ID, err)
				s.saved = "下载失败：" + err.Error()
			} else {
				s.saved = "已存到 下载/" + filepath.Base(dir) + "/" + filepath.Base(dst)
			}
			a.toast = s.saved
		})
	}()
}
