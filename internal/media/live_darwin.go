//go:build darwin && !ios

package media

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"math"
	"net/url"
	"path"
	"strings"
	"structs"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo/ui"
)

// PreferH264 prefers H.264 HLS live variants compatible with system decoders.
const PreferH264 = true

// A live FLV's first playlist (flv_fmp4.go) starts at the newest keyframe of
// the CDN's GOP cache that already has 2 s after it and holds 2 s: AVPlayer
// plays what it is given at once, then waits on its next reload, which stalled
// it 0.4 to 0.5 s in 3 of 6 rooms at 1.2 s and none at 2 s. Reusing the CDN's
// GOP cache avoids waiting 2 s in real time before the first frame (#419).
const (
	fragStartBack = 2000 // ms
	fragStartHold = 2000 // ms
)

// SupportsHEVCHardware reports whether VideoToolbox decodes HEVC in
// hardware, as every Apple silicon Mac does.
func SupportsHEVCHardware() bool { return hevcHardware() }

// SupportsAV1Hardware reports whether VideoToolbox decodes AV1 in hardware,
// as Macs from M3 on do. AVPlayer plays AV1 in fMP4 HLS there.
func SupportsAV1Hardware() bool { return av1Hardware() }

// SABRSupportsAV1 reports whether a YouTube SABR stream in AV1 plays: as
// SupportsAV1Hardware, AVPlayer taking its tracks as they come.
func SABRSupportsAV1() bool { return av1Hardware() }

var (
	hevcHardware = sync.OnceValue(func() bool { return vtHardwareDecodes("hvc1") })
	av1Hardware  = sync.OnceValue(func() bool { return vtHardwareDecodes("av01") })
)

func vtHardwareDecodes(codec string) bool {
	h, err := purego.Dlopen("/System/Library/Frameworks/VideoToolbox.framework/VideoToolbox", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return false
	}
	var supported func(codecType uint32) bool
	purego.RegisterLibFunc(&supported, h, "VTIsHardwareDecodeSupported")
	return supported(uint32(codec[0])<<24 | uint32(codec[1])<<16 | uint32(codec[2])<<8 | uint32(codec[3]))
}

// Buffering of on-demand video. A short one plays from the 3 s it has as soon
// as it can, which a feed swiped every few seconds wants. A long or 4K one
// plays from a longer buffer and waits for the network when AVPlayer judges
// it should, rather than stall again every few seconds.
const (
	quickForwardBuffer = 3  // seconds
	longForwardBuffer  = 30 // seconds, bounding the memory the buffer takes
	longVOD            = 5 * time.Minute
	largeVODPixels     = 2560 * 1440
)

// AVPlayerTimeControlStatusWaitingToPlayAtSpecifiedRate
const waitingToPlay = 1

// vodStuckKick is how long an on-demand video asked to play may stand still
// before it is paused and played again, which recovers an AVPlayer that
// keeps its rate but stopped moving (#856).
const vodStuckKick = 3 * time.Second

// stuckClock tells when a playhead that should move has stood still for
// vodStuckKick.
type stuckClock struct {
	pos   time.Duration
	since time.Time
}

// due notes the playhead at pos and reports whether it has stood there for
// vodStuckKick, starting the count again when it has.
func (s *stuckClock) due(pos time.Duration, now time.Time) bool {
	if s.since.IsZero() || pos != s.pos {
		s.pos, s.since = pos, now
		return false
	}
	if now.Sub(s.since) < vodStuckKick {
		return false
	}
	s.since = now
	return true
}

// reset forgets the playhead: it is not asked to move.
func (s *stuckClock) reset() { s.since = time.Time{} }

// maxRateUnready is the fastest rate played before AVPlayer can show it.
// Past 2× AVPlayer must wait until the item is ready and a video layer or
// pixel output is attached. Handed 2.5× or 3× before then, as the next
// episode of an autoplay was, the sound played on at that rate while the
// picture kept its first frame until a seek set the rate again (#195).
const maxRateUnready = 2

// Live plays HLS or an on-demand video with AVPlayer, which plays its
// sound itself, and hands its pictures to ui.VideoPlayer as they come due:
// both follow AVPlayer's clock, so they keep together.
type Live struct {
	player, item, out objc.ID
	release           func()
	route             *proxyRoute
	subtitleInput     subtitleLocation

	mu        sync.Mutex // Close against a Next on the player's goroutine
	closed    bool
	last      float64 // the host time of the last picture handed out
	vod       bool
	tuned     bool // the buffer suits the length and size, known once the item is ready
	waits     bool // AVPlayer waits to minimize stalling: a long or large video
	stuck     stuckClock
	paused    bool
	speed     float32
	capped    bool // playing at maxRateUnready until the item is ready and shown
	layered   bool // an AVPlayerLayer shows the video
	audioOnly bool
	seekDone  *time.Duration // latest target while an AVPlayer seek is outstanding
	quickSeek bool
	frame     *image.RGBA

	// Loudness levelling (loudness_darwin.go): the tap on a progressive
	// stream's audio, or the leveler on the player's volume until it runs.
	userVol     float64
	normEnabled bool
	meta        LoudnessMeta
	leveler     *ScalarLeveler
	hls         bool      // AVPlayer runs no tap on it
	tap         *tapState // nil until the item is ready
	tapDone     bool      // tap attached, or never will be
	tapSkip     bool      // levelling goes by the volume, not a tap; a boost still takes one
	tapApplied  bool      // the volume last set counted the tap as levelling
	lastObs     time.Time // when the leveler last observed a segment; zero before the first
	// measure reads a split MP4's loudness the service did not give, once
	// levelling wants it; stopMeasure ends that read.
	measure     func(context.Context) (LoudnessMeta, error)
	stopMeasure context.CancelFunc
}

var (
	liveOnce         sync.Once
	caCurrentTime    func() float64
	clsPlayer        objc.Class
	clsPlayerItem    objc.Class
	clsItemOutput    objc.Class
	errLiveNoPicture = errors.New("media: the stream sent no picture for 20 s")
)

func liveInit() {
	h, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	purego.RegisterLibFunc(&caCurrentTime, h, "CACurrentMediaTime")
	clsPlayer, clsPlayerItem = objc.GetClass("AVPlayer"), objc.GetClass("AVPlayerItem")
	clsItemOutput = objc.GetClass("AVPlayerItemVideoOutput")
}

// ErrNoSystemPlayer is Windows': AVFoundation comes with every macOS, and
// nothing here returns it.
var ErrNoSystemPlayer = errors.New("media: the system has no media framework that plays video")

// The Open functions return at once, AVPlayer loading in the background,
// but for a stream to decrypt, which waits for the loopback proxy's first
// answer as long as ctx lets it.

// OpenLiveWithOptions starts the live stream at url, playing silent: a
// player asks for its first picture as it is made, which a paused stream
// never sends.
func OpenLiveWithOptions(ctx context.Context, url string, opts StreamOptions) (*Live, error) {
	return openStreamOptions(ctx, url, opts, false, true)
}

// OpenVideo streams an MP4 using AVPlayer's range loading and audio clock.
func OpenVideo(ctx context.Context, url string, headers map[string]string) (*Live, error) {
	return openStream(url, headers, true, true)
}

// OpenNative opens a stream for NewLayer without any pixel output: one attached
// even briefly makes the decoder keep a BGRA pool (~120 MB at 1080p) for the
// item's life. Wait with WaitReady instead of Next.
func OpenNative(ctx context.Context, url string, headers map[string]string, vod bool) (*Live, error) {
	return openStream(url, headers, vod, false)
}

// OpenVideoWithOptions streams an MP4 with custom HTTP headers and optional
// ISO-BMFF CENC streaming decryption.
func OpenVideoWithOptions(ctx context.Context, url string, opts StreamOptions) (*Live, error) {
	return openStreamOptions(ctx, url, opts, true, true)
}

// OpenNativeWithOptions opens a stream for NewLayer with custom HTTP headers
// and optional ISO-BMFF CENC streaming decryption.
func OpenNativeWithOptions(ctx context.Context, url string, opts StreamOptions, vod bool) (*Live, error) {
	return openStreamOptions(ctx, url, opts, vod, false)
}

func urlNeedsDarwinProxy(rawURL string, vod bool) bool {
	isHTTP := strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://")
	if !isHTTP {
		return false
	}
	ext := urlExt(rawURL, "")
	if ext == ".m3u8" || ext == ".mpd" || ext == ".mkv" || ext == ".webm" || isFLVURL(rawURL) ||
		ext == "" || (!vod && ext == ".ts") {
		return true
	}
	if u, err := url.Parse(rawURL); err == nil {
		lp := strings.ToLower(u.Path)
		switch path.Ext(lp) {
		case ".image", ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp":
			return true
		}
		if strings.Contains(lp, "/m3u8/") || strings.Contains(strings.ToLower(u.RawQuery), ".m3u8") {
			return true
		}
	}
	return false
}

func streamNeedsDarwinProxy(rawURL string, opts StreamOptions, vod bool) bool {
	return len(opts.DecryptKey) != 0 || opts.Client != nil || opts.DASH != nil || opts.SABR != nil || opts.FilterAds || opts.LiveDelay > 0 || urlNeedsDarwinProxy(rawURL, vod)
}

func openStreamOptions(ctx context.Context, url string, opts StreamOptions, vod, pixels bool) (*Live, error) {
	if opts.SABR != nil && opts.SABR.Live {
		vod = false // a broadcast's playlist grows from a few segments: AVPlayer must treat it as live
	}
	ext := urlExt(url, "")
	if !streamNeedsDarwinProxy(url, opts, vod) { // AVFoundation fetches it itself
		l, err := openStream(url, opts.Headers, vod, pixels)
		if err == nil {
			l.setLoudness(opts, ext == ".m3u8", url, opts.Headers)
		}
		return l, err
	}
	probe := &segmentProbe{}
	opts.onSegmentAudio = probe.feed
	proxyURL, release, err := localProxy.registerOptions(ctx, url, opts, vod)
	if err != nil {
		return nil, err
	}
	var l *Live
	route := localProxy.routeOf(proxyURL)
	if opts.FastRates && vod && route != nil && route.dash != nil && route.dash.mode == dashModeSplitFMP4 {
		if l, err = openDASH(proxyURL, route.dash, pixels); err != nil {
			VideoDiagf("DASH composition: %v; playing it as HLS", err)
		}
	}
	if l == nil {
		l, err = openStream(proxyURL, nil, vod, pixels)
	}
	if err != nil {
		release()
		return nil, err
	}
	l.release = release
	l.route = route
	// A DASH composition keeps the levelling it had as HLS: no tap.
	l.setLoudness(opts, urlExt(proxyURL, "") == ".m3u8", proxyURL, nil)
	probe.attach(l)
	return l, nil
}

// BytesProgress returns total upstream bytes received on this stream's
// loopback proxy route and the timestamp of the last received chunk (#408).
func (l *Live) BytesProgress() (int64, time.Time) {
	return l.loopbackRoute().progress()
}

func (l *Live) loopbackRoute() *proxyRoute {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.route
}

func (l *Live) LoopbackMediaUnreached() bool {
	return l.loopbackRoute().mediaUnreached()
}

func (l *Live) LoopbackStallDiagnostic(reason string) (diagLine, userHint string) {
	return l.loopbackRoute().stallDiagnostic(reason)
}

// openDASH plays the DASH stream the proxy serves at proxyURL from its two
// tracks, each served whole as a file, joined in a composition. AVPlayer
// plays an HLS item without an I-frame playlist no faster than 2×: at 2.5×
// or 3× it stops, and each restart shows one more picture (#284). A
// composition of files plays at any rate, every picture, but AVFoundation
// reads a fragmented track to its end before it gives it: 114 MB and 9 s
// for a 31-minute 480P video (#303), hence only for StreamOptions.FastRates.
func openDASH(proxyURL string, p *dashPlan, pixels bool) (*Live, error) {
	defer autorelease()()
	base := proxyURL[:strings.LastIndexByte(proxyURL, '/')+1]
	comp := objc.ID(objc.GetClass("AVMutableComposition")).Send(sel("composition"))
	tracks := [][2]string{{dashVideoFile, "vide"}}
	if p.audio != nil {
		tracks = append(tracks, [2]string{dashAudioFile, "soun"})
	}
	for _, t := range tracks {
		asset, err := videoAsset(base+t[0], nil)
		if err != nil {
			return nil, err
		}
		// Loads the track from the file head the proxy already holds.
		src := asset.Send(sel("tracksWithMediaType:"), nsString(t[1])).Send(sel("firstObject"))
		if src == 0 {
			return nil, fmt.Errorf("media: DASH %s has no %s track", t[0], t[1])
		}
		r := objc.Send[cmTimeRange](src, sel("timeRange"))
		dst := comp.Send(sel("addMutableTrackWithMediaType:preferredTrackID:"), nsString(t[1]), int32(0))
		if dst == 0 || !objc.Send[bool](dst, sel("insertTimeRange:ofTrack:atTime:error:"), r, src, r.Start, unsafe.Pointer(nil)) {
			return nil, fmt.Errorf("media: DASH %s does not go in a composition", t[0])
		}
	}
	l, err := openAsset(comp, true, pixels)
	if err == nil {
		l.subtitleInput = subtitleLocation{proxyURL, nil} // subtitles read the HLS
	}
	return l, err
}

func openStream(url string, headers map[string]string, vod, pixels bool) (*Live, error) {
	defer autorelease()()
	asset, err := videoAsset(url, headers)
	if err != nil {
		return nil, err
	}
	l, err := openAsset(asset, vod, pixels)
	if err == nil {
		l.hls = urlExt(url, "") == ".m3u8"
		l.subtitleInput = subtitleLocation{url, headers}
	}
	return l, err
}

func videoAsset(url string, headers map[string]string) (objc.ID, error) {
	if url == "" {
		return 0, errors.New("media: empty stream address")
	}
	u := objc.ID(clsURL).Send(sel("URLWithString:"), nsString(url))
	if u == 0 {
		return 0, errors.New("media: bad stream address")
	}
	h := nsDict()
	for k, v := range headers {
		h.Send(sel("setObject:forKey:"), nsString(v), nsString(k))
	}
	// Without AVURLAssetUsesNoPersistentCacheKey, which WebKit sets too, the
	// player downloads the whole MP4 at once into $TMPDIR/MediaCache: 466 MB
	// fetched and 424 MB written for two 225 MB videos watched 8 s each. With
	// it, it reads ahead about 40 MB in memory and nothing goes to disk.
	yes := objc.ID(objc.GetClass("NSNumber")).Send(sel("numberWithBool:"), true)
	return objc.ID(clsAsset).Send(sel("URLAssetWithURL:options:"), u,
		nsDict("AVURLAssetHTTPHeaderFieldsKey", h, "AVURLAssetUsesNoPersistentCacheKey", yes)), nil
}

func openAsset(asset objc.ID, vod, pixels bool) (*Live, error) {
	liveOnce.Do(liveInit)
	l := &Live{vod: vod, speed: 1, userVol: 1, leveler: NewScalarLeveler(LoudnessMeta{})}
	l.item = objc.ID(clsPlayerItem).Send(sel("playerItemWithAsset:"), asset)
	if pixels {
		l.out = newPixelOutput()
	}
	if l.item == 0 || pixels && l.out == 0 {
		l.out.Send(sel("release"))
		return nil, errors.New("media: cannot open the stream")
	}
	l.item.Send(sel("retain"))
	if pixels {
		l.item.Send(sel("addOutput:"), l.out)
	}
	l.player = objc.ID(clsPlayer).Send(sel("playerWithPlayerItem:"), l.item)
	l.player.Send(sel("retain"))
	l.player.Send(sel("setMuted:"), true)
	if vod {
		l.player.Send(sel("setAutomaticallyWaitsToMinimizeStalling:"), false)
		l.item.Send(sel("setPreferredForwardBufferDuration:"), float64(quickForwardBuffer))
		l.player.Send(sel("play"))
	} else {
		// Start with the first decodable segment. AVPlayer still handles rebuffering.
		l.player.Send(sel("playImmediatelyAtRate:"), l.speed)
	}
	noteLiveOpen()
	return l, nil
}

// Play and Pause the stream, its sound with it; SetMuted silences it.
// Each method drains its own pool: callers include goroutines whose threads
// never drain one, and a single autoreleased item would outlive Close.
func (l *Live) Play() {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed && (l.vod || l.paused) {
		l.paused = false
		if l.seekDone == nil {
			l.setRateLocked()
		}
	}
}

// setRateLocked plays at l.speed, or at maxRateUnready while the item is
// not ready or nothing shows its video, which poll, NewLayer and UsePixels
// raise once both hold.
func (l *Live) setRateLocked() {
	rate := l.speed
	l.capped = rate > maxRateUnready && (objc.Send[int](l.item, sel("status")) != 1 || !l.audioOnly && l.out == 0 && !l.layered)
	if l.capped {
		rate = maxRateUnready
	}
	l.player.Send(sel("setRate:"), rate)
}

func (l *Live) Pause() {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.paused = true
		l.player.Send(sel("pause"))
	}
}

func (l *Live) SetSpeed(speed float64) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.speed = float32(speed)
	if !l.closed && !l.paused && l.seekDone == nil {
		l.setRateLocked()
	}
}

func (l *Live) Position() time.Duration {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		if l.seekDone != nil {
			return *l.seekDone
		}
		if t := objc.Send[cmTime](l.player, sel("currentTime")); t.valid() {
			return t.dur()
		}
	}
	return 0
}

// Duration returns the total VOD duration reported by AVPlayerItem, or 0 when
// unknown or playing a live stream.
func (l *Live) Duration() time.Duration {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed && l.vod && l.item != 0 {
		if end := objc.Send[cmTime](l.item, sel("duration")); end.valid() && end.Flags&(4|8|16) == 0 {
			if d := end.dur(); d > 0 {
				return d
			}
		}
	}
	return 0
}

func (l *Live) Seeking() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.closed && l.seekDone != nil
}

func (l *Live) Seek(at time.Duration) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed && l.vod {
		at = max(0, at)
		if l.seekDone != nil {
			*l.seekDone = at
			return
		}
		l.seekDone = &at
		l.seekLocked(at)
	}
}

// AVPlayer cancels unfinished seeks when given another. Finish one decode
// and chase only the newest target, even if no Frame poll is due.
func (l *Live) seekLocked(at time.Duration) {
	l.last = 0
	l.stuck.reset()
	t := cmTime{Value: int64(at), Timescale: int32(time.Second), Flags: 1}
	zero := cmTime{Timescale: 1, Flags: 1}
	// Allow a nearby keyframe ahead, never a landing behind the bar.
	// Paused positioning, resume before readiness and rewinds stay exact.
	after := zero
	if l.quickSeek && at > 0 && !l.paused && l.tuned {
		after = cmTime{Value: 1, Timescale: 4, Flags: 1}
	}
	completed := objc.NewBlock(func(_ objc.Block, finished bool) {
		// AVFoundation can call back while Seek or Close still holds mu.
		go l.finishSeek(at, finished)
	})
	defer completed.Release()
	l.player.Send(sel("seekToTime:toleranceBefore:toleranceAfter:completionHandler:"), t, zero, after, completed)
}

func (l *Live) finishSeek(at time.Duration, finished bool) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if at != *l.seekDone {
		l.seekLocked(*l.seekDone)
		return
	}
	l.seekDone = nil
	if finished && !l.paused {
		l.setRateLocked()
	}
}

func (l *Live) SetMuted(m bool) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.player.Send(sel("setMuted:"), m)
	}
}

// SetVolume sets the stream's sound, from 0 to MaxVolumeBoost. AVPlayer's
// volume does up to 1; a proxied live stream's sound takes the rest on its
// way to the segments (live_boost_darwin.go), as soon as they reach the
// player, and a progressive stream's in a tap (#922). HLS stops at 1.
func (l *Live) SetVolume(v float64) {
	if math.IsNaN(v) {
		return
	}
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.userVol = clamp(v, 0, MaxVolumeBoost)
	if !l.closed {
		l.applyVolumeLocked()
	}
}

// SetLoudnessNorm turns loudness levelling on or off.
func (l *Live) SetLoudnessNorm(enabled bool) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.normEnabled = enabled
	if l.tap != nil {
		l.tap.enabled.Store(enabled)
	}
	if !l.closed {
		if enabled {
			l.measureLocked()
		}
		l.levelLocked()
		l.applyVolumeLocked()
	}
}

// SetLoudnessMeta adopts the stream's loudness learnt after it opened. A tap
// already running starts from it the next time AVPlayer prepares it.
func (l *Live) SetLoudnessMeta(meta LoudnessMeta) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.meta = meta
	l.leveler.SetMeta(meta)
	if l.tap != nil {
		l.tap.meta.Store(&meta)
	}
	if !l.closed {
		l.applyVolumeLocked()
	}
}

// setLoudness takes opts' levelling for a Live just opened from url with
// headers.
func (l *Live) setLoudness(opts StreamOptions, hls bool, url string, headers map[string]string) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.hls = hls
	// An AVAudioMix tap stalls the picture at each change of rate, as when
	// → is held and let go: a split MP4 levels on AVPlayer's volume by its
	// loudness, the service's or, without one, its first seconds'.
	l.quickSeek = opts.SplitMP4Audio && !hls
	l.tapSkip = l.quickSeek
	if l.quickSeek && !opts.Loudness.Valid {
		l.measure = func(ctx context.Context) (LoudnessMeta, error) {
			return measureMP4Loudness(ctx, localProxy.client, url, headers)
		}
	}
	l.normEnabled = opts.LoudnessNorm
	l.meta = opts.Loudness
	l.leveler.Reset(opts.Loudness)
	if l.normEnabled {
		l.measureLocked()
		l.levelLocked()
		l.applyVolumeLocked()
	}
}

// measureLocked starts reading the loudness the stream lacks, once.
func (l *Live) measureLocked() {
	measure := l.measure
	if measure == nil || l.closed {
		return
	}
	l.measure = nil
	ctx, cancel := context.WithCancel(context.Background())
	l.stopMeasure = cancel
	go func() {
		defer cancel()
		meta, err := measure(ctx)
		if err != nil {
			if ctx.Err() == nil {
				VideoDiagf("loudness of the split MP4 unknown: %v", err)
			}
			return
		}
		l.adoptMeasuredLoudness(meta)
	}()
}

// adoptMeasuredLoudness levels by meta, read from the stream itself, unless
// a loudness came meanwhile.
func (l *Live) adoptMeasuredLoudness(meta LoudnessMeta) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.meta.Valid {
		return
	}
	l.meta = meta
	l.leveler.Reset(meta)
	l.applyVolumeLocked()
}

// applyVolumeLocked hands AVPlayer the user's volume, levelled by the
// leveler unless the tap levels the audio itself.
func (l *Live) applyVolumeLocked() {
	l.tapApplied = l.tap != nil && l.tap.active.Load()
	l.player.Send(sel("setVolume:"), float32(l.leveler.EffectiveVolume(min(l.userVol, 1), l.normEnabled && !l.tapApplied)))
	if l.tap != nil {
		l.tap.boost.Set(l.userVol)
	}
	if l.route != nil && l.route.flv != nil && l.route.flv.live {
		l.route.flv.setBoost(max(l.userVol, 1))
	}
}

// levelLocked attaches the tap once the item is ready, and gives the user's
// volume back to the player once the tap has audio.
func (l *Live) levelLocked() {
	if l.wantTapLocked() {
		l.tap, l.tapDone = attachLoudnessTap(l.item, l.meta, l.normEnabled)
		if l.tap != nil {
			l.tap.boost.Set(l.userVol)
		}
	}
	if l.tap != nil && l.tap.active.Load() != l.tapApplied {
		l.applyVolumeLocked()
	}
}

// wantTapLocked reports a tap to attach: to level, or to boost over 1.
func (l *Live) wantTapLocked() bool {
	return !l.tapDone && !l.hls && (l.normEnabled && !l.tapSkip || l.userVol > 1)
}

// observeSegmentAudio levels an HLS stream by the loudness of a segment the
// proxy sampled, while nothing better is known.
func (l *Live) observeSegmentAudio(data []byte, kind string) {
	l.mu.Lock()
	want := !l.closed && l.normEnabled && !l.meta.Valid && (l.tap == nil || !l.tap.active.Load())
	l.mu.Unlock()
	if !want {
		return
	}
	lufs, ok := segmentLoudness(data, kind)
	if !ok {
		return
	}
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.meta.Valid {
		return
	}
	now := time.Now()
	if l.lastObs.IsZero() { // the first measurement replaces the headroom's guess
		l.leveler.Reset(NewLoudnessMeta(lufs, 0))
	} else {
		l.leveler.ObserveLUFS(lufs, min(now.Sub(l.lastObs), 4*time.Second))
	}
	l.lastObs = now
	l.applyVolumeLocked()
}

// Frame returns the picture due now, or no image when none is due yet.
// Like Next, it reuses its image; the caller must finish drawing before polling again.
func (l *Live) Frame() (ui.VideoFrame, error) {
	deadline := time.Now().Add(20 * time.Second)
	f, err, _ := l.poll(&deadline)
	return f, err
}

// Next waits for the stream's next picture to come due and returns it,
// lasting as long as the one before it did, so the player shows each as it
// comes. It gives up after 20 s without one, not counting while paused.
func (l *Live) Next() (ui.VideoFrame, error) {
	deadline := time.Now().Add(20 * time.Second)
	for {
		if f, err, ok := l.poll(&deadline); ok {
			return f, err
		}
		if time.Now().After(deadline) {
			return ui.VideoFrame{}, errLiveNoPicture
		}
		time.Sleep(4 * time.Millisecond)
	}
}

// poll is one look for a due picture. It drains its own autorelease pool:
// AVPlayer's getters autorelease the item, and this goroutine's OS thread has
// no pool that ever drains, so without it the item, its asset and its HTTP
// cache (tens of MB a video) were never freed.
func (l *Live) poll(deadline *time.Time) (ui.VideoFrame, error, bool) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return ui.VideoFrame{}, io.EOF, true
	}
	l.levelLocked()
	status := objc.Send[int](l.item, sel("status"))
	if status == 2 { // failed
		return ui.VideoFrame{}, itemError(l.item), true
	}
	if l.capped && status == 1 && (l.audioOnly || l.out != 0 || l.layered) && !l.paused && l.seekDone == nil {
		l.setRateLocked()
	}
	at := objc.Send[cmTime](l.player, sel("currentTime"))
	if l.vod && !l.paused && l.seekDone == nil {
		end := objc.Send[cmTime](l.item, sel("duration"))
		if at.valid() && end.valid() && end.dur() > 0 && at.dur() >= end.dur() {
			return ui.VideoFrame{}, io.EOF, true
		}
		if status == 1 && !l.tuned {
			l.tuneBufferLocked(end)
		}
		// A stall stops a quick-start video (rate 0, not waiting): start it
		// again. A long one waiting for its buffer is left to wait.
		if status == 1 && objc.Send[float32](l.player, sel("rate")) == 0 &&
			objc.Send[int](l.player, sel("timeControlStatus")) != waitingToPlay {
			l.setRateLocked()
		}
		l.kickStuckLocked(status, at)
	} else {
		l.stuck.reset()
	}
	if l.paused {
		*deadline = time.Now().Add(20 * time.Second)
	}
	if l.out == 0 { // AVPlayerLayer owns presentation; only service the clock and seeks.
		return ui.VideoFrame{}, nil, false
	}
	now := caCurrentTime()
	t := objc.Send[cmTime](l.out, sel("itemTimeForHostTime:"), now)
	var img *image.RGBA
	if l.seekDone == nil && objc.Send[bool](l.out, sel("hasNewPixelBufferForItemTime:"), t) {
		if pb := uintptr(l.out.Send(sel("copyPixelBufferForItemTime:itemTimeForDisplay:"), t, unsafe.Pointer(nil))); pb != 0 {
			l.frame = bgra(pb, l.frame)
			img = l.frame
			cfRelease(pb)
		}
	}
	if img != nil {
		dur := time.Second / 30
		if l.last > 0 {
			// A stalled/hidden view must not display its next frame for the whole gap.
			dur = min(max(time.Duration((now-l.last)*float64(time.Second)), 5*time.Millisecond), 100*time.Millisecond)
		}
		l.last = now
		return ui.VideoFrame{Image: img, Duration: dur}, nil, true
	}
	return ui.VideoFrame{}, nil, false
}

// tuneBufferLocked gives a ready item that turns out long or 4K the longer
// buffer, which AVPlayer then waits to fill when the network falls behind.
func (l *Live) tuneBufferLocked(end cmTime) {
	l.tuned = true
	size := objc.Send[struct {
		_    structs.HostLayout
		W, H float64
	}](l.item, sel("presentationSize"))
	long := end.valid() && end.Flags&(4|8|16) == 0 && end.dur() >= longVOD
	if long || size.W*size.H >= largeVODPixels {
		l.item.Send(sel("setPreferredForwardBufferDuration:"), float64(longForwardBuffer))
		l.player.Send(sel("setAutomaticallyWaitsToMinimizeStalling:"), true)
		l.waits = true
	}
}

// kickStuckLocked pauses and plays again a ready video that keeps a rate but
// has stood still for vodStuckKick: on macOS 15 the picture froze, then the
// sound, until the user did just that (#856). A long video waiting on an
// empty buffer is left to wait for it.
func (l *Live) kickStuckLocked(status int, at cmTime) {
	if status != 1 || !at.valid() || objc.Send[float32](l.player, sel("rate")) == 0 {
		l.stuck.reset()
		return
	}
	if !l.stuck.due(at.dur(), time.Now()) {
		return
	}
	empty := objc.Send[bool](l.item, sel("isPlaybackBufferEmpty"))
	if l.waits && empty {
		return
	}
	reason := ""
	if r := l.player.Send(sel("reasonForWaitingToPlay")); r != 0 {
		reason = objc.Send[string](r, sel("UTF8String"))
	}
	log.Printf("media: playback stood at %v for %v, pausing and playing again: timeControlStatus=%d reason=%q bufferEmpty=%v likelyToKeepUp=%v",
		at.dur().Round(time.Millisecond), vodStuckKick, objc.Send[int](l.player, sel("timeControlStatus")), reason,
		empty, objc.Send[bool](l.item, sel("isPlaybackLikelyToKeepUp")))
	l.player.Send(sel("pause"))
	l.setRateLocked()
}

// WaitReady waits until the item can play and returns its picture size, for
// streams opened without pixels. Audio-only VOD items have no picture and
// return (0, 0, nil) once ready (#437).
func (l *Live) WaitReady() (int, int, error) {
	var audioOnlySince time.Time
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		w, h, audioOnly, isHLS, err := l.ready()
		if err != nil || w > 0 && h > 0 {
			return w, h, err
		}
		if audioOnly {
			if !isHLS {
				l.markAudioOnly()
				return 0, 0, nil
			}
			if audioOnlySince.IsZero() {
				audioOnlySince = time.Now()
			} else if time.Since(audioOnlySince) >= 500*time.Millisecond {
				l.markAudioOnly()
				return 0, 0, nil
			}
		} else {
			audioOnlySince = time.Time{}
		}
	}
	return 0, 0, errLiveNoPicture
}

func (l *Live) markAudioOnly() {
	l.mu.Lock()
	if !l.closed {
		l.audioOnly = true
	}
	l.mu.Unlock()
}

// Player returns nil on macOS, where Live presents through AVPlayerLayer or
// AVPlayerItemVideoOutput rather than mygo/ui/video.
func (l *Live) Player() *ui.VideoPlayer     { return nil }
func (l *Live) SourcePlayer() *SourcePlayer { return nil }
func (l *Live) UsedSourceReader() bool      { return false }
func (l *Live) Sync() {
	l.mu.Lock()
	need := !l.closed && (l.wantTapLocked() || l.tap != nil && l.tap.active.Load() != l.tapApplied)
	l.mu.Unlock()
	if !need {
		return
	}
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.levelLocked()
	}
}

// SetLoop does nothing: AVPlayer's video loops as its streamPlayer rewinds
// it at the end.
func (l *Live) SetLoop(bool) {}

func (l *Live) ready() (int, int, bool, bool, error) {
	defer autorelease()()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, 0, false, false, io.EOF
	}
	l.levelLocked()
	switch objc.Send[int](l.item, sel("status")) {
	case 2:
		return 0, 0, false, false, itemError(l.item)
	case 1:
		sz := objc.Send[struct {
			_    structs.HostLayout
			W, H float64
		}](l.item, sel("presentationSize"))
		w, h := int(sz.W), int(sz.H)
		if w > 0 && h > 0 {
			return w, h, false, l.hls, nil
		}
		return 0, 0, l.vod && itemAudioOnly(l.item), l.hls, nil
	}
	return 0, 0, false, l.hls, nil
}

func itemAudioOnly(item objc.ID) bool {
	tracks := item.Send(sel("tracks"))
	if tracks == 0 {
		return false
	}
	hasAudio := false
	for i := range objc.Send[int](tracks, sel("count")) {
		at := tracks.Send(sel("objectAtIndex:"), i).Send(sel("assetTrack"))
		if at == 0 {
			continue
		}
		mt := at.Send(sel("mediaType"))
		if mt == 0 {
			continue
		}
		if objc.Send[bool](mt, sel("isEqualToString:"), nsString("vide")) {
			return false
		}
		if objc.Send[bool](mt, sel("isEqualToString:"), nsString("soun")) {
			hasAudio = true
		}
	}
	return hasAudio
}

func noCompatibleDisplayVideo(nserr objc.ID) bool {
	// AVErrorNoCompatibleAlternatesForExternalDisplay.
	return objc.Send[int](nserr, sel("code")) == -11868 &&
		objc.Send[string](nserr.Send(sel("domain")), sel("UTF8String")) == "AVFoundationErrorDomain"
}

func itemError(item objc.ID) error {
	if item != 0 {
		if nserr := item.Send(sel("error")); nserr != 0 {
			var parts []string
			incompatibleDisplay := noCompatibleDisplayVideo(nserr)
			if desc := nserr.Send(sel("localizedDescription")); desc != 0 {
				if msg := objc.Send[string](desc, sel("UTF8String")); msg != "" {
					parts = append(parts, msg)
				}
			}
			if uiDict := nserr.Send(sel("userInfo")); uiDict != 0 {
				if under := uiDict.Send(sel("objectForKey:"), nsString("NSUnderlyingError")); under != 0 {
					incompatibleDisplay = incompatibleDisplay || noCompatibleDisplayVideo(under)
					if uDesc := under.Send(sel("localizedDescription")); uDesc != 0 {
						if uMsg := objc.Send[string](uDesc, sel("UTF8String")); uMsg != "" && (len(parts) == 0 || uMsg != parts[0]) {
							parts = append(parts, uMsg)
						}
					}
				}
			}
			if elog := item.Send(sel("errorLog")); elog != 0 {
				if evs := elog.Send(sel("events")); evs != 0 {
					if last := evs.Send(sel("lastObject")); last != 0 {
						if cmt := last.Send(sel("errorComment")); cmt != 0 {
							if s := objc.Send[string](cmt, sel("UTF8String")); s != "" {
								parts = append(parts, s)
							}
						}
					}
				}
			}
			if len(parts) > 0 {
				msg := parts[0]
				for _, p := range parts[1:] {
					msg += " (" + p + ")"
				}
				if incompatibleDisplay {
					return fmt.Errorf("%w: %s", ErrNoCompatibleDisplayVideo, msg)
				}
				return errors.New("media: " + msg)
			}
			if incompatibleDisplay {
				return ErrNoCompatibleDisplayVideo
			}
		}
	}
	return errors.New("media: the stream failed to play")
}

// Rewind loops a video; live rooms have no start to go back to.
func (l *Live) Rewind() error {
	if l.vod {
		l.Seek(0)
		l.Play()
	}
	return nil
}

// Close stops the stream and its sound, and lets them go.
func (l *Live) Close() error {
	defer autorelease()()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	noteLiveClose()
	if l.stopMeasure != nil {
		l.stopMeasure()
	}
	rel := l.release
	l.release = nil
	l.player.Send(sel("pause"))
	if l.tap != nil {
		l.tap.enabled.Store(false)
		l.item.Send(sel("setAudioMix:"), objc.ID(0))
	}
	l.item.Send(sel("cancelPendingSeeks"))
	l.item.Send(sel("asset")).Send(sel("cancelLoading"))
	l.item.Send(sel("removeOutput:"), l.out)
	l.player.Send(sel("replaceCurrentItemWithPlayerItem:"), objc.ID(0))
	l.player.Send(sel("release"))
	l.out.Send(sel("release"))
	l.item.Send(sel("release"))
	l.frame = nil
	l.mu.Unlock()
	if rel != nil {
		rel()
	}
	return nil
}

// bgra copies a BGRA pixel buffer into an RGBA image.
func bgra(pb uintptr, img *image.RGBA) *image.RGBA {
	cvPixelBufferLock(pb, 1)
	defer cvPixelBufferUnlock(pb, 1)
	w, h, stride := int(cvPixelBufferWidth(pb)), int(cvPixelBufferHeight(pb)), int(cvPixelBufferStride(pb))
	src := unsafe.Slice((*byte)(cvPixelBufferBase(pb)), stride*h)
	if img == nil || img.Rect.Dx() != w || img.Rect.Dy() != h {
		img = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	for y := 0; y < h; y++ {
		s, d := src[y*stride:y*stride+w*4], img.Pix[y*img.Stride:]
		for x := 0; x < w*4; x += 4 {
			d[x], d[x+1], d[x+2], d[x+3] = s[x+2], s[x+1], s[x], 255
		}
	}
	return img
}
