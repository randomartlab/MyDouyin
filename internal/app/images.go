package app

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
)

// images loads pictures (covers, avatars) by address for the view, a few at
// a time, and keeps those shown lately: a grid scrolled far down lets the
// ones above go, and loads them again if they come back.
type images struct {
	fetch         func(url string) ([]byte, error)
	post          func(func()) // runs on the main thread, where get and sweep run
	m             map[string]*picture
	slots         chan struct{} // downloads at once
	soft          chan struct{}
	decoding      chan struct{} // full-size source images being decoded at once
	cacheDir      string        // optional bounded disk cache of scaled cover bytes
	frame         int
	bytes         int
	releasePixels bool        // true on GPU windows: drop CPU pixels after GPU upload
	failed        func(error) // on the main thread, when a picture fails to load
	keep, budget  int         // past these many pictures or decoded bytes sweep evicts; 0 for keepPictures, pictureBudget
}

type imageLane uint8

const (
	imageLaneMain imageLane = iota
	imageLaneSoft
)

type picture struct {
	bmp       *ui.Bitmap
	loading   bool
	failed    bool   // kept, so a broken address is not asked for every frame
	failedURL string // a renewed signature may work even when the old one failed
	used      int    // the frame that last showed it
	drawn     int    // first frame (1-based) that returned bmp to the view
	released  bool   // ReleasePixels called after GPU upload
	bytes     int
	player    *ui.VideoPlayer // its frames, for a moving one asked for by getMotion; closed as it goes
}

// drop closes p's player, as p leaves the cache.
func (p *picture) drop() {
	if p.player != nil {
		p.player.Close()
	}
}

const (
	keepPictures    = 48
	pictureBudget   = 12 << 20 // decoded pixels; GPU textures may hold another copy
	commentFullEdge = 1600
	wideCoverEdge   = 1760 // 精选's 16:9 cover, whole, for its big card
	pictureEdge     = 720
	coverEdge       = 640 // 精选's and 直播's covers whole: a card 2x wide needs about as much
	thumbEdge       = 320
	commentPicEdge  = 256
	avatarEdge      = 160
	emojiEdge       = 64
	// readLongEdge caps a picture read across (getReadable) on its longer
	// side: the largest texture a D3D11 or Metal device takes.
	readLongEdge = 16384
)

func newImages(fetch func(string) ([]byte, error), post func(func())) *images {
	return &images{fetch: fetch, post: post, m: map[string]*picture{}, slots: make(chan struct{}, 12), soft: make(chan struct{}, 2), decoding: make(chan struct{}, 4)}
}

func (a *app) initFeedImages() {
	a.img = newImages(a.fetchImage, a.post)
	a.img.failed = a.imageFailed
	a.img.cacheDir = a.coverCacheDir()
	a.img.releasePixels = true
	// Two 20-card grids at 640×480 need 47 MiB, plus avatars and posters.
	a.img.keep, a.img.budget = 96, 56<<20
}

// get returns the picture at url decoded up to pictureEdge, nil while it loads
// or if it failed; asking starts the loading. A nil images has none, as in a
// test without a client.
func (im *images) get(url string) *ui.Bitmap {
	return im.getSized(url, pictureEdge)
}

// getSized returns the picture at url scaled to fit within maxEdge pixels on
// its longest side, keeping memory proportional to the display size.
func (im *images) getSized(raw string, maxEdge int) *ui.Bitmap {
	key := raw
	if maxEdge == coverEdge || maxEdge == pictureEdge {
		key = douyinCoverKey(raw)
	}
	return im.getKeyed(key, raw, maxEdge)
}

func (im *images) getSizedSoft(raw string, maxEdge int) *ui.Bitmap {
	return im.show(im.picture(raw, raw, maxEdge, false, false, imageLaneSoft))
}

// warm starts loading, on the soft lane, the picture getKeyed(key, url,
// maxEdge) will ask for, and keeps it this frame. It stays undrawn, so its
// pixels wait in memory rather than being decoded again when it shows.
func (im *images) warm(key, url string, maxEdge int) {
	im.picture(key, url, maxEdge, false, false, imageLaneSoft)
}

// show is p's bitmap for the view, marking it drawn so sweep releases its
// pixels once the GPU has them.
func (im *images) show(p *picture) *ui.Bitmap {
	if p == nil {
		return nil
	}
	if p.bmp != nil && p.drawn == 0 {
		p.drawn = im.frame + 1
	}
	return p.bmp
}

// Douyin rotates signatures, request IDs and CDN shards for the same cover.
// Keep the image path (including its crop) and any rendering parameters.
func douyinCoverKey(raw string) string {
	if !strings.Contains(raw, ".douyinpic.com/") || !strings.Contains(raw, "x-signature=") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.HasSuffix(u.Host, ".douyinpic.com") || u.Path == "" {
		return raw
	}
	q := u.Query()
	q.Del("x-signature")
	q.Del("x-expires")
	q.Del("l")
	u.RawQuery = q.Encode()
	if strings.HasSuffix(u.Host, "-pc-sign.douyinpic.com") {
		u.Host = "pc-sign.douyinpic.com"
	}
	return u.String()
}

// getFull returns the picture at url decoded up to commentFullEdge under a
// distinct cache key so a lightbox never reuses a 256px comment thumbnail,
// and the player of its frames if it moves (getMotion).
func (im *images) getFull(url string) (*ui.Bitmap, *ui.VideoPlayer) {
	return im.getMotion("@full:"+url, url, commentFullEdge)
}

// getReadable returns the picture at url to read at full width: its shorter
// side, not its longer, up to photoEdge, so a long picture (a screenshot, a
// poster) keeps the width it has rather than a few hundred pixels (#740).
func (im *images) getReadable(url string) *ui.Bitmap {
	return im.show(im.picture("@read:"+url, url, photoEdge, false, true, imageLaneMain))
}

func (im *images) getKeyed(key, url string, maxEdge int) *ui.Bitmap {
	return im.show(im.picture(key, url, maxEdge, false, false, imageLaneMain))
}

// getMotion is getKeyed for a picture that may move, a comment's GIF or
// animated WebP (#230): with its still, the player of its frames, which
// ui.Video plays while it shows; nil for a still one.
func (im *images) getMotion(key, url string, maxEdge int) (*ui.Bitmap, *ui.VideoPlayer) {
	if p := im.picture("@motion:"+key, url, maxEdge, true, false, imageLaneMain); p != nil {
		return im.show(p), p.player
	}
	return nil, nil
}

// picture is the picture kept by key, nil until it has loaded or failed;
// asking starts the loading, with a player of its frames if motion. maxEdge
// bounds its longer side, or its shorter one across.
func (im *images) picture(key, url string, maxEdge int, motion, across bool, lane imageLane) *picture {
	if im == nil || url == "" {
		return nil
	}
	if maxEdge <= 0 {
		maxEdge = pictureEdge
	}
	ch := im.slots
	if lane == imageLaneSoft {
		ch = im.soft
	}
	p := im.m[key]
	if p == nil {
		select {
		case ch <- struct{}{}:
		default:
			return nil // the next redraw retries visible pictures; no unbounded map or queue
		}
		p = &picture{loading: true, used: im.frame}
		im.m[key] = p
		go im.load(key, url, p, maxEdge, motion, across, lane)
		return nil
	}
	p.used = im.frame
	if p.failed && p.failedURL != url {
		p.failed = false
	}
	if p.bmp == nil && !p.loading && !p.failed {
		select {
		case ch <- struct{}{}:
		default:
			return nil
		}
		p.loading = true
		go im.load(key, url, p, maxEdge, motion, across, lane)
		return nil
	}
	return p
}

const maxPicturePixels = 16 << 20

// Bilibili can fit an oversized original inside a box without cropping it.
// Copy and save still use fetch directly to get the original file.
func (im *images) fetchForDisplay(raw string) ([]byte, error) {
	data, err := im.fetch(raw)
	if err != nil || !strings.Contains(raw, ".hdslb.com/bfs/") || strings.ContainsAny(raw, "@?#") {
		return data, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err == nil && int64(cfg.Width)*int64(cfg.Height) > maxPicturePixels {
		return im.fetch(raw + "@3840w_3840h.jpg")
	}
	return data, nil
}

// failedAt reports whether the picture asked for by key failed to load.
func (im *images) failedAt(key string) bool {
	if im == nil {
		return false
	}
	p := im.m[key]
	return p != nil && p.failed
}

func (im *images) load(key, url string, p *picture, maxEdge int, motion, across bool, lane imageLane) {
	var bmp *ui.Bitmap
	var player *ui.VideoPlayer
	var encoded []byte
	var err error
	playing := 0 // the bytes the player holds
	cacheDir := im.cacheDir
	if cached := readCoverCache(cacheDir, key, maxEdge); len(cached) > 0 && !motion {
		if b, derr := ui.DecodeBitmap(cached); derr == nil {
			bmp = b
		}
	}
	if bmp == nil {
		var raw []byte
		raw, err = im.fetchForDisplay(url)
		if err == nil {
			im.decoding <- struct{}{}
			bmp, encoded, err = decodePictureBytes(raw, maxEdge, across)
			if motion && err == nil {
				if d, n := motionDecoder(raw); d != nil {
					if player, _ = ui.NewVideoPlayer(d); player != nil {
						player.SetLoop(true)
						playing = n
					}
				}
			}
			<-im.decoding
		}
	}
	if lane == imageLaneSoft {
		<-im.soft
	} else {
		<-im.slots
	}
	im.post(func() {
		if im.m[key] != p {
			if player != nil {
				player.Close()
			}
			return
		}
		p.loading, p.bmp, p.player, p.failed = false, bmp, player, err != nil
		if err != nil {
			p.failedURL = url
			if im.failed != nil {
				im.failed(err)
			}
		}
		if bmp != nil {
			w, h := bmp.Size()
			p.bytes = w*h*4 + playing
			im.bytes += p.bytes
		}
	})
	if err == nil {
		queueCoverWrite(cacheDir, key, maxEdge, encoded)
	}
}

// clear drops all cached pictures and resets accounted bytes so inactive modes
// or left photo albums release decoded bitmaps back to GC.
func (im *images) clear() {
	if im == nil {
		return
	}
	for _, p := range im.m {
		p.drop()
	}
	clear(im.m)
	im.bytes = 0
}

// sweep ends a frame: releases CPU pixels of bitmaps already uploaded to the
// GPU, then evicts the least recently seen pictures until back within budget.
func (im *images) sweep() {
	if im == nil {
		return
	}
	if im.releasePixels {
		for _, p := range im.m {
			if p.bmp != nil && !p.released && p.drawn > 0 && im.frame >= p.drawn {
				p.bmp.ReleasePixels()
				p.released = true
			}
		}
	}
	keep, budget := keepPictures, pictureBudget
	if im.keep > 0 {
		keep, budget = im.keep, im.budget
	}
	if len(im.m) > keep || im.bytes > budget {
		var stale []string
		for key, p := range im.m {
			if !p.loading && p.used < im.frame {
				stale = append(stale, key)
			}
		}
		slices.SortFunc(stale, func(a, b string) int { return cmp.Compare(im.m[a].used, im.m[b].used) })
		for _, key := range stale {
			if len(im.m) <= keep && im.bytes <= budget {
				break
			}
			p := im.m[key]
			im.bytes -= p.bytes
			p.drop()
			delete(im.m, key)
		}
	}
	im.frame++
}

func decodePicture(data []byte) (*ui.Bitmap, error) {
	return decodePictureEdge(data, pictureEdge)
}

func decodePictureEdge(data []byte, maxEdge int) (*ui.Bitmap, error) {
	bmp, _, err := decodePictureEdgeBytes(data, maxEdge)
	return bmp, err
}

func decodePictureEdgeBytes(data []byte, maxEdge int) (*ui.Bitmap, []byte, error) {
	return decodePictureBytes(data, maxEdge, false)
}

// fitPicture is the size a w×h picture decodes to, never scaled up: its
// longer side at most edge or, across, its shorter side at most edge and
// its longer at most readLongEdge.
func fitPicture(w, h, edge int, across bool) (int, int) {
	long, side := max(w, h), max(w, h)
	if across {
		side = min(w, h)
	}
	num, den := 1, 1
	if side > edge {
		num, den = edge, side
	}
	if across && long*num > readLongEdge*den {
		num, den = readLongEdge, long
	}
	if num == den {
		return w, h
	}
	return max(1, w*num/den), max(1, h*num/den)
}

// decodePictureBytes decodes data with its longer side up to maxEdge or,
// across, its shorter side up to maxEdge and its longer up to readLongEdge.
func decodePictureBytes(data []byte, maxEdge int, across bool) (*ui.Bitmap, []byte, error) {
	data = webPPreview(data)
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		rgba, nerr := decodeNativeImage(data, onOff(across, readLongEdge, maxEdge))
		if nerr != nil {
			return nil, nil, err
		}
		var buf bytes.Buffer
		if isOpaqueRGBA(rgba) {
			err = jpeg.Encode(&buf, rgba, &jpeg.Options{Quality: 84})
		} else {
			err = png.Encode(&buf, rgba)
		}
		if err == nil {
			if bmp, derr := ui.DecodeBitmap(buf.Bytes()); derr == nil {
				return bmp, buf.Bytes(), nil
			}
		}
		return ui.NewBitmap(rgba), nil, nil
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxPicturePixels {
		return nil, nil, fmt.Errorf("cover dimensions exceed limit: %dx%d", cfg.Width, cfg.Height)
	}
	w, h := fitPicture(cfg.Width, cfg.Height, maxEdge, across)
	if w == cfg.Width && h == cfg.Height && format != "heic" {
		bmp, derr := ui.DecodeBitmap(data)
		if derr != nil {
			return nil, nil, derr
		}
		return bmp, data, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, nil, err
	}
	small := image.NewRGBA(image.Rect(0, 0, w, h))
	if w == img.Bounds().Dx() && h == img.Bounds().Dy() {
		draw.Copy(small, image.Point{}, img, img.Bounds(), draw.Src, nil)
	} else {
		draw.ApproxBiLinear.Scale(small, small.Bounds(), img, img.Bounds(), draw.Src, nil)
	}
	// Re-encode the downscaled image so ui.DecodeBitmap keeps only compact
	// compressed bytes and ReleasePixels can drop 100% of CPU RGBA pixels.
	var buf bytes.Buffer
	if format == "jpeg" || isOpaqueRGBA(small) {
		err = jpeg.Encode(&buf, small, &jpeg.Options{Quality: 82})
	} else {
		err = png.Encode(&buf, small)
	}
	if err == nil {
		if bmp, derr := ui.DecodeBitmap(buf.Bytes()); derr == nil {
			return bmp, buf.Bytes(), nil
		}
	}
	return ui.NewBitmap(small), nil, nil
}

// webPPreview rewrites the first frame of an animated WebP as a still WebP.
// The shared image cache keeps a single preview, as it does for a GIF.
func webPPreview(data []byte) []byte {
	const frameHeaderSize = 16
	if len(data) < webPHeader || string(data[:4]) != "RIFF" || string(data[8:16]) != "WEBPVP8X" ||
		binary.LittleEndian.Uint32(data[16:20]) != 10 || data[20]&0x02 == 0 {
		return data
	}
	for chunks := data[webPHeader:]; len(chunks) >= 8; {
		size := uint64(binary.LittleEndian.Uint32(chunks[4:8]))
		padded := size + size%2
		if padded > uint64(len(chunks)-8) {
			break
		}
		if string(chunks[:4]) == "ANMF" && size >= frameHeaderSize+8 {
			frame := chunks[8 : 8+size]
			var dims [6]byte // the frame's dimensions, without its canvas offset
			copy(dims[:], frame[6:12])
			return webPStill(nil, data, dims, frame[frameHeaderSize:])
		}
		chunks = chunks[8+padded:]
	}
	return data
}

func isOpaqueRGBA(img *image.RGBA) bool {
	pix := img.Pix
	for i := 3; i < len(pix); i += 4 {
		if pix[i] != 0xff {
			return false
		}
	}
	return true
}
