package app

import (
	"context"
	"strings"
	"sync"
	"time"

	"douyin/internal/dy"
	"douyin/internal/media"
)

var videoHeaders = map[string]string{
	"Referer":    "https://www.douyin.com/",
	"User-Agent": "Mozilla/5.0",
}

var liveHeaders = map[string]string{
	"Referer":    "https://live.douyin.com/",
	"User-Agent": "Mozilla/5.0",
}

const (
	prewarmMaxConcurrent = 3
	prewarmTTL           = 5 * time.Minute
	prewarmMaxEntries    = 256
	prewarmListCount     = 3
)

type nextVideo struct {
	slot  *slot
	url   string
	asset *media.WarmVideo
}

// A list refresh may rebuild the slot. A different signed URL still needs a
// new route, since the old one would also use its old signature for seeks.
func (n *nextVideo) matches(s *slot, url string) bool {
	return n.slot != nil && n.url == url && (n.slot == s || s.v.ID != "" && n.slot.v.ID == s.v.ID)
}

func (n *nextVideo) close() {
	if n.asset != nil {
		n.asset.Close()
	}
	*n = nextVideo{}
}

// connPrewarm bounds and deduplicates background HEAD requests that warm
// keep-alive TLS connections for upcoming videos without downloading bodies (#392).
type connPrewarm struct {
	mu   sync.Mutex
	seen map[string]time.Time
	sem  chan struct{}
	fn   func(context.Context, string, media.StreamOptions) error
}

func (w *connPrewarm) start(rawURL string, opts media.StreamOptions, now time.Time) bool {
	if !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "http://") {
		return false
	}
	w.mu.Lock()
	if w.seen == nil {
		w.seen = make(map[string]time.Time)
	}
	if w.sem == nil {
		w.sem = make(chan struct{}, prewarmMaxConcurrent)
	}
	if at, ok := w.seen[rawURL]; ok && now.Sub(at) < prewarmTTL {
		w.mu.Unlock()
		return false
	}
	if len(w.seen) >= prewarmMaxEntries {
		for k, at := range w.seen {
			if now.Sub(at) >= prewarmTTL {
				delete(w.seen, k)
			}
		}
		if len(w.seen) >= prewarmMaxEntries {
			clear(w.seen)
		}
	}
	w.seen[rawURL] = now
	sem := w.sem
	fn := w.fn
	w.mu.Unlock()

	if fn == nil {
		fn = media.PrewarmConnection
	}
	select {
	case sem <- struct{}{}:
	default:
		// Concurrency cap reached; allow retry later rather than blocking the UI frame.
		w.mu.Lock()
		delete(w.seen, rawURL)
		w.mu.Unlock()
		return false
	}
	go func() {
		defer func() { <-sem }()
		_ = fn(context.Background(), rawURL, opts)
	}()
	return true
}

func (a *app) prewarmSlot(s *slot) {
	if s == nil || s.v.Live != nil || s.opened() || len(s.photos()) > 0 {
		return
	}
	rawURL := videoQuality(s.v, a.quality).URL
	if !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "http://") {
		return
	}
	a.prewarm.start(rawURL, a.vodOptions(s.v), a.clockNow())
}

// prewarmListHead warms connections for the first maxCount playable VOD entries
// starting at start right after a fresh list batch arrives (#392).
func (a *app) prewarmListHead(p *page, start, maxCount int) {
	if p == nil || maxCount <= 0 {
		return
	}
	warmed := 0
	for i := start; i < len(p.list) && warmed < maxCount; i++ {
		s := p.list[i]
		if s == nil || s.v.Live != nil || s.opened() || len(s.photos()) > 0 {
			continue
		}
		rawURL := videoQuality(s.v, a.quality).URL
		if !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "http://") {
			continue
		}
		if a.prewarm.start(rawURL, a.vodOptions(s.v), a.clockNow()) {
			warmed++
		}
	}
}

func (a *app) preloadPosters(p *page, step int) {
	if a.img == nil || a.img.fetch == nil || p == nil || !p.plays() {
		return
	}
	for _, idx := range []int{p.idx, p.idx + step, p.idx + 2*step} {
		if idx < 0 || idx >= len(p.list) {
			continue
		}
		if poster := p.list[idx].v.Poster; poster != "" {
			a.img.get(poster)
		}
	}
}

func (a *app) preloadNextVideo(p *page) {
	if p != nil && p.plays() {
		a.preloadPosters(p, a.autoStep(p))
	}
	if p == nil || a.paused || !p.plays() || !a.hasAutoNext(p) || p.idx+a.autoStep(p) < 0 {
		a.preload.close()
		return
	}
	step := a.autoStep(p)
	current, next := p.list[p.idx], p.list[p.idx+step]
	if current.v.Live != nil || !current.opened() || current.vp != nil && current.vp.Err() != nil {
		a.preload.close()
		return
	}
	if sp, ok := current.vp.(*streamPlayer); ok && sp.engine != nil && a.mode == modeDouyin && !sp.preloadReady {
		if !a.preload.matches(next, videoQuality(next.v, a.quality).URL) || !a.preload.asset.Ready() {
			a.preload.close()
		}
		return
	}
	// Warm the connection for the video two steps ahead (idx + 2*step) via a
	// lightweight HEAD request without downloading its body (#392).
	if idx2 := p.idx + 2*step; idx2 >= 0 && idx2 < len(p.list) {
		a.prewarmSlot(p.list[idx2])
	}
	if next.v.Live != nil || next.opened() {
		a.preload.close()
		return
	}
	if ps := next.photos(); len(ps) > 0 { // a 图文 post has no stream: its first picture
		a.preload.close()
		a.photo(ps[0])
		return
	}
	if a.win == nil { // no player to warm a stream for
		a.preload.close()
		return
	}
	vq := videoQuality(next.v, a.quality)
	url := vq.URL
	if a.preload.matches(next, url) {
		return
	}
	a.preload.close()
	if strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://") {
		opts := a.vodOptions(next.v)
		opts.FallbackSources = vq.BackupURLs
		a.preload = nextVideo{slot: next, url: url, asset: media.PreloadStream(context.Background(), url, opts)}
	}
}

// vodOptions is videoOptions with the loudness v was measured at and 音量均衡.
// An on-demand 抖音 or TikTok video plays its sound apart (#33), so that a
// held → does not stall it.
func (a *app) vodOptions(v dy.Video) media.StreamOptions {
	return a.vodOptionsFunc()(v)
}

// vodOptionsFunc is vodOptions as videoOptionsFunc is videoOptions.
func (a *app) vodOptionsFunc() func(dy.Video) media.StreamOptions {
	video := a.videoOptionsFunc()
	split := a.mode == modeDouyin || a.mode == modeTikTok
	return func(v dy.Video) media.StreamOptions {
		opts := video(v)
		opts.SplitMP4Audio = split && v.Live == nil && !v.IsAlbum()
		opts.Loudness, opts.LoudnessNorm = v.Loudness, loudnessNormNow.Load()
		return opts
	}
}
