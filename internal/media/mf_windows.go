//go:build windows

// Windows decodes and renders video natively via Media Foundation:
//   - Live / VOD streams use mygo/ui/video (IMFMediaEngine in D3D11 frame-server
//     mode with DXVA hardware decoding and zero-copy shared GPU textures),
//     paired with an in-memory loopback HTTP/HLS header proxy (proxy.go).
//   - Local File / VideoDecoder / AudioDecoder use Windows' built-in
//     IMFSourceReader (mfreadwrite.dll + mfplat.dll).
//
// Zero external FFmpeg executables or DLLs are required.
package media

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

// NativeAvailable is false on Windows because ui.Video draws directly inside
// MyGo's D3D11 GPU compositor using shared DXGI textures (no separate OS
// overlay view like macOS's AVPlayerLayer).
const NativeAvailable = false

// ErrNoSystemPlayer reports a Windows without the Media Foundation that
// plays video: an N or KN edition without its Media Feature Pack.
var ErrNoSystemPlayer = video.ErrUnsupported

// PreferH264 prefers H.264 HLS live variants so playback works out of the box
// on every Windows 10/11 machine without optional Store codec extensions.
const PreferH264 = true

// A live FLV's first playlist (flv_fmp4.go) starts at the newest keyframe
// of the CDN's GOP cache with 3 s after it: Media Foundation buffers about
// 3 s from the first segment before it plays, which it would otherwise wait
// for as the stream comes.
const (
	fragStartBack = 3000 // ms
	fragStartHold = 0    // ms
)

const sampleRate = 48000

// WarmVideo pre-registers a loopback proxy route (buffering the initial head
// bytes and optional CENC decryption plan in RAM) without creating a Media
// Foundation engine or D3D11 device until Open is called.
type WarmVideo struct {
	mu       sync.Mutex
	done     chan struct{}
	cancel   context.CancelFunc
	proxyURL string
	release  func()
	err      error
	closed   bool
	opened   bool

	source string
	opts   StreamOptions
}

func PreloadVideo(source string, headers map[string]string) *WarmVideo {
	return PreloadStream(context.Background(), source, StreamOptions{Headers: headers})
}

func PreloadStream(ctx context.Context, source string, opts StreamOptions) *WarmVideo {
	if source == "" {
		return nil
	}
	norm, isLocal, err := normalizeLocalSource(source)
	if err != nil || isLocal {
		return nil
	}
	if len(opts.DecryptKey) != 0 && len(opts.DecryptKey) != 16 {
		return nil
	}
	wctx, cancel := context.WithCancel(ctx)
	w := &WarmVideo{
		done:   make(chan struct{}),
		cancel: cancel,
		source: norm,
	}
	w.opts = opts.forPreload()
	go func() {
		defer close(w.done)
		pu, rel, rerr := localProxy.registerOptions(wctx, norm, w.opts, true)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			if rel != nil {
				rel()
			}
			return
		}
		w.proxyURL, w.release, w.err = pu, rel, rerr
		w.mu.Unlock()
	}()
	return w
}

func (w *WarmVideo) Close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	cancel := w.cancel
	rel := w.release
	w.release = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if rel != nil {
		rel()
	}
}

func (w *WarmVideo) OpenContext(ctx context.Context, _ bool) (*Live, error) {
	if w == nil {
		return nil, errors.New("media: nil warm video")
	}
	ctx, finish := playback.opening(ctx)
	if finish == nil {
		return nil, context.Canceled
	}
	defer finish()
	select {
	case <-w.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	w.mu.Lock()
	if w.closed || w.opened {
		w.mu.Unlock()
		return nil, errors.New("media: video preload already consumed or closed")
	}
	if w.err != nil || w.proxyURL == "" {
		err := w.err
		w.mu.Unlock()
		if err == nil {
			err = errors.New("media: video preload failed")
		}
		return nil, err
	}
	w.opened = true
	pu, rel := w.proxyURL, w.release
	w.release = nil
	w.mu.Unlock()

	if w.opts.preloadHead && urlExt(pu, "") == ".mp4" {
		localProxy.routeOf(pu).finishPreloadedMP4(ctx)
	}
	return trackLive(openWithReaderFallback(ctx, w.source, pu, rel, true, w.opts))
}

// A preload stops at 256 KiB even halfway through moov. Finish the index
// only when opening the video, before either player sees the route. Otherwise
// MF plays both tracks and stalls the picture on every rate change (#716).
func (r *proxyRoute) finishPreloadedMP4(ctx context.Context) {
	if r == nil || r.mp4 != nil || r.slowMP4 || r.passthrough || r.plan != nil ||
		!r.headRanges || len(r.headData) != vodHeadCacheSize || r.headTotal <= vodHeadCacheSize {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, vodPreflightIdle)
	defer cancel()
	tail := &mp4IndexTail{ctx: ctx, route: r}
	moov, head := mp4ProgressiveMoov(r.headData, uint64(r.headTotal), tail, mp4SplitMaxHead)
	if tail.body == nil {
		return
	}
	tail.body.Close()
	if moov.size != 0 {
		r.mp4 = newMP4Split(r, head, r.headTotal, r.openMP4Range)
	}
}

// Open one range lazily. A complete but unsupported index or a trailing
// moov needs no extra request.
type mp4IndexTail struct {
	ctx   context.Context
	route *proxyRoute
	body  io.ReadCloser
}

func (t *mp4IndexTail) Read(p []byte) (int, error) {
	if t.body == nil {
		r := t.route
		body, err := r.openMP4Range(t.ctx, int64(len(r.headData)), min(r.headTotal, mp4SplitMaxHead)-1)
		if err != nil {
			return 0, err
		}
		t.body = body
	}
	n, err := t.body.Read(p)
	t.route.noteBytes(n)
	return n, err
}

// Both presenters share Live's seek, rate, audio and shutdown protocol.
type windowsPlayer interface {
	Play()
	Pause()
	Close()
	Seek(time.Duration)
	Position() time.Duration
	Duration() time.Duration
	PictureCount() uint64
	Ready() bool
	Buffering() bool
	Ended() bool
	Err() error
	Size() (int, int)
	SetLoop(bool) *ui.VideoPlayer
	SetMuted(bool) *ui.VideoPlayer
	SetRate(float64) *ui.VideoPlayer
	SetVolume(float64) *ui.VideoPlayer
}

// Live wraps a Media Foundation player or a Source Reader presenter
// and owns any loopback proxy route created for custom HTTP headers / HLS.
//
// mu guards Live's own fields only: every call on vp runs with mu unlocked.
// Media Foundation can run the UI thread's window messages inside an engine
// call, and a frame drawn there calls back into the same Live on the same
// thread (#177), which would wait on mu forever.
type Live struct {
	mu          sync.Mutex
	vp          windowsPlayer
	cancelRoute func()
	fallback    *readerFallback
	group       *playbackGroup
	vod         bool
	paused      bool
	closed      bool
	speed       float64
	vpReady     bool // true once Sync has seen vp.Ready() on the current player
	ratePending bool // re-apply l.speed once Media Foundation finishes loading (#507)
	muted       bool
	pendingSeek time.Duration
	hasPending  bool
	seeking     bool
	seekTarget  time.Duration
	seekSince   time.Time
	// heldCheck looks, 1.5 s after a seek, for one Media Foundation never
	// confirmed: the position held at its target while new pictures came
	// (#310). seekPictures is the player's picture count at the seek.
	heldCheck     bool
	seekPictures  uint64
	subtitleInput subtitleLocation
	route         *proxyRoute // loopback proxy route for upstream byte-progress tracking (#408)
	diagRoute     *proxyRoute // cleared after logging an asynchronous Media Engine failure

	// pins counts the calls on a player under way with mu unlocked
	// (unlockPinned); afterPins closes the players and sounds let go of
	// meanwhile, once the last of them returns (unpin).
	pins      int
	afterPins []func()

	// split plays the sound of a stream the proxy split (SplitAudio); nil
	// while Media Foundation plays it with the picture.
	split    *splitAudio
	restored bool // native player took over from split audio
	loop     bool

	// Loudness levelling (loudness_windows.go): the leveler drives the
	// engine's volume, from LoudnessMeta or, without it, from the peaks
	// the process's audio session meters.
	userVol     float64
	normEnabled bool
	meta        LoudnessMeta
	leveler     *ScalarLeveler
	appliedVol  float64       // the volume last handed the engine
	lastEffVol  atomic.Uint64 // appliedVol's bits, for the meter
	boost       softBoost     // the split sound's volume over 1 (#922)
	meterStop   chan struct{} // closes the meter loop; nil while none runs
}

func trackLive(l *Live, err error) (*Live, error) {
	if err != nil {
		return nil, err
	}
	l.group = playback
	if !l.group.add(l, func() { l.Close() }) {
		l.group = nil
		l.Close()
		return nil, context.Canceled
	}
	return l, nil
}

func newLive(vp windowsPlayer, release func(), vod bool, opts StreamOptions) *Live {
	l := &Live{
		vp:          vp,
		cancelRoute: release,
		vod:         vod,
		paused:      true,
		speed:       1,
		muted:       true,
		userVol:     1,
		normEnabled: opts.LoudnessNorm,
		meta:        opts.Loudness,
		leveler:     NewScalarLeveler(opts.Loudness),
	}
	l.lastEffVol.Store(math.Float64bits(1))
	if l.normEnabled {
		vp.SetVolume(l.volumeLocked()) // l is not shared yet
	}
	noteLiveOpen()
	VideoDiagf("player open vod=%v", vod)
	return l
}

// lockOpen locks mu, or reports false, with mu unlocked, once l is closed.
func (l *Live) lockOpen() bool {
	l.mu.Lock()
	if l.closed || l.vp == nil {
		l.mu.Unlock()
		return false
	}
	return true
}

// unlockPinned unlocks mu and returns l's player for the caller's calls on
// it, which end with unpin: a Close meanwhile leaves the player open until
// then. Call it with mu held, on an open l.
func (l *Live) unlockPinned() windowsPlayer {
	l.pins++
	vp := l.vp
	l.mu.Unlock()
	return vp
}

// unpin ends a call unlockPinned began and, once no call is left, closes
// what l let go of meanwhile.
func (l *Live) unpin() {
	l.mu.Lock()
	l.pins--
	var later []func()
	if l.pins == 0 {
		later, l.afterPins = l.afterPins, nil
	}
	l.mu.Unlock()
	for _, f := range later {
		f()
	}
}

// The Open functions wait for a stream's first answer through the loopback
// proxy, as long as ctx lets them.
func OpenLiveWithOptions(ctx context.Context, source string, opts StreamOptions) (*Live, error) {
	return openStreamOptions(ctx, source, opts, false)
}
func OpenNative(ctx context.Context, source string, headers map[string]string, vod bool) (*Live, error) {
	return openStreamOptions(ctx, source, StreamOptions{Headers: headers}, vod)
}
func OpenVideo(ctx context.Context, source string, headers map[string]string) (*Live, error) {
	return openStreamOptions(ctx, source, StreamOptions{Headers: headers}, true)
}
func OpenVideoWithOptions(ctx context.Context, source string, opts StreamOptions) (*Live, error) {
	return openStreamOptions(ctx, source, opts, true)
}
func OpenNativeWithOptions(ctx context.Context, source string, opts StreamOptions, vod bool) (*Live, error) {
	return openStreamOptions(ctx, source, opts, vod)
}

func openStreamOptions(ctx context.Context, source string, opts StreamOptions, vod bool) (*Live, error) {
	ctx, finish := playback.opening(ctx)
	if finish == nil {
		return nil, context.Canceled
	}
	defer finish()
	if source == "" && opts.DASH == nil && opts.SABR == nil {
		return nil, errors.New("media: empty stream address")
	}
	if len(opts.DecryptKey) != 0 && len(opts.DecryptKey) != 16 {
		return nil, errors.New("media: decrypt key must be 16 bytes")
	}
	var (
		norm    string
		isLocal bool
		err     error
	)
	if opts.DASH == nil && opts.SABR == nil {
		norm, isLocal, err = normalizeLocalSource(source)
		if err != nil {
			return nil, err
		}
	}
	if isLocal {
		if len(opts.DecryptKey) != 0 {
			return nil, errors.New("media: encrypted local files are not supported")
		}
		if _, err := validateHTTPHeaders(opts.Headers); err != nil {
			return nil, err
		}
		vp, err := openVideoFile(norm)
		if err != nil {
			return nil, err
		}
		l := newLive(vp, nil, vod, opts)
		l.subtitleInput.url = norm
		return trackLive(l, nil)
	}
	if vod && opts.SourceReader {
		return trackLive(openSourceReaderStream(ctx, source, opts))
	}
	opts.mfRawMP2 = !vod
	proxyURL, rel, err := localProxy.registerOptions(ctx, norm, opts, vod)
	if err != nil {
		return nil, err
	}
	return trackLive(openWithReaderFallback(ctx, source, proxyURL, rel, vod, opts))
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

// Player returns the underlying mygo/ui/video player so ui.Video presents the
// hardware-decoded D3D11 shared textures directly without CPU pixel copies.
func (l *Live) Player() *ui.VideoPlayer {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p, ok := l.vp.(*SourcePlayer); ok {
		return p.VideoPlayer
	}
	vp, _ := l.vp.(*ui.VideoPlayer)
	return vp
}

func (l *Live) SourcePlayer() *SourcePlayer {
	l.mu.Lock()
	defer l.mu.Unlock()
	p, _ := l.vp.(*SourcePlayer)
	return p
}

func (l *Live) UsedSourceReader() bool { return l.SourcePlayer() != nil }
func (l *Live) IsLiveStream() bool     { return !l.vod }

// A split video (including its native replacement) can report a duration
// before MF presents its opening picture at zero (#849). Other streams may
// be audio only and never present a picture (#437).
func (l *Live) seekOnMetadata() bool { return l.split == nil && !l.restored }

// Sync applies deferred seeks and settles them as the playhead advances.
func (l *Live) Sync() {
	if !l.lockOpen() {
		return
	}
	hasSplit := l.split != nil
	metadata := l.hasPending && l.seekOnMetadata()
	needPos := l.seeking || hasSplit || l.heldCheck
	wasParked := hasSplit && l.split.parked
	vp := l.unlockPinned()
	defer l.unpin()
	err := vp.Err()
	unseen := false
	if native, ok := vp.(*ui.VideoPlayer); ok {
		if l.retryReader(native, err) || l.restoreNative(native, err) {
			return // the next frame syncs the player it opened
		}
		unseen = video.Unseen(native)
	}
	vpReady := vp.Ready()
	// Unseen requires MF's loaded-data event even without a window.
	ready := vpReady || unseen || metadata && vp.Duration() > 0
	var (
		pos         time.Duration
		dur         time.Duration
		pictures    uint64
		vpEnded     bool
		vpBuffering bool
	)
	if needPos {
		pos, pictures = vp.Position(), vp.PictureCount()
	}
	if hasSplit {
		vpEnded, vpBuffering = vp.Ended(), vp.Buffering()
		if !wasParked || !unseen {
			dur = vp.Duration()
		}
	}
	now := time.Now()

	l.mu.Lock()
	if l.closed || l.vp != vp {
		l.mu.Unlock()
		return
	}
	if l.diagRoute != nil && err != nil {
		l.diagRoute.logMFPlaybackFailure(err.Error())
		l.diagRoute = nil
	}
	if vpReady {
		l.vpReady = true
	}
	applyRate := 0.0
	if l.ratePending && vpReady && !l.paused {
		l.ratePending = false
		applyRate = l.speed
	}
	vol := -1.0
	if l.normEnabled {
		vol = l.levelLocked()
	}
	seekTo := time.Duration(-1)
	if l.hasPending && ready {
		seekTo = l.pendingSeek
		l.hasPending = false
		l.seeking, l.seekTarget, l.seekSince = true, seekTo, now
		l.heldCheck, l.seekPictures = true, pictures
	} else if needPos && l.seeking && !l.hasPending {
		diff := pos - l.seekTarget
		if diff < 0 {
			diff = -diff
		}
		if diff < 1500*time.Millisecond || now.Sub(l.seekSince) > 1500*time.Millisecond {
			if diff >= 1500*time.Millisecond {
				// A seek the picture never followed reads as a bar that does
				// nothing (#310): app.log tells it apart from one that landed.
				log.Printf("player: a seek to %v had not landed after 1.5 s: the picture at %v, %s", l.seekTarget.Round(time.Millisecond), pos.Round(time.Millisecond), l.playsAs())
			}
			l.seeking = false
		}
	}
	if l.heldCheck && !l.hasPending && now.Sub(l.seekSince) > 1500*time.Millisecond {
		l.heldCheck = false
		// Media Foundation reports a seek's target as the position until it
		// confirms the seek, so the check above takes one it never confirms
		// for one that landed, while the picture plays on elsewhere.
		if n := pictures - l.seekPictures; pos == l.seekTarget && n >= 10 {
			log.Printf("player: a seek to %v had not landed after 1.5 s: Media Foundation never confirmed it, %d new pictures showed meanwhile, %s", l.seekTarget.Round(time.Millisecond), n, l.playsAs())
		}
	}
	var splitDone *splitAudio
	var pausePicture, resumePicture bool
	if l.split != nil {
		switch l.split.state() {
		case splitOn:
			switch {
			case unseen && !l.paused && !l.seeking && !l.hasPending && l.split.p != nil:
				l.split.enterParkedLocked(l, now)
			case !unseen && l.split.parked:
				target := l.split.exitParkedLocked(l, now, dur)
				if seekTo < 0 && !l.hasPending && !l.seeking {
					seekTo = target
				}
			default:
				waiting := l.split.waitingAudio
				l.split.syncVideoLocked(l, pos, dur, vpEnded, vpBuffering, now)
				pausePicture = !waiting && l.split.waitingAudio
				resumePicture = waiting && !l.split.waitingAudio && !l.paused && !vpEnded
			}
		case splitOff:
			// Media Foundation plays the sound, as the proxy now serves it.
			splitDone, l.split = l.split, nil
		}
	}
	l.mu.Unlock()

	if vol >= 0 {
		vp.SetVolume(vol)
	}
	if seekTo >= 0 {
		vp.Seek(seekTo)
	}
	if pausePicture {
		vp.Pause()
	} else if resumePicture {
		vp.Play()
	}
	if applyRate > 0 {
		vp.SetRate(applyRate)
		VideoDiagf("player rate %v (ready)", applyRate)
	}
	if splitDone != nil {
		splitDone.close()
	}
}

func (l *Live) Position() time.Duration {
	if !l.lockOpen() {
		return 0
	}
	if l.hasPending {
		at := l.pendingSeek
		l.mu.Unlock()
		return at
	}
	if l.split != nil && l.split.parked && l.split.p != nil {
		pos, ended := l.split.p.Position(), l.split.parkedEnded
		if !ended {
			l.mu.Unlock()
			return pos
		}
		vp := l.unlockPinned()
		defer l.unpin()
		return max(pos, vp.Duration())
	}
	vp := l.unlockPinned()
	defer l.unpin()
	pos := vp.Position()
	if vp.Ended() {
		l.mu.Lock()
		if !l.closed && l.vp == vp && l.split != nil && l.split.drainingTailLocked(l, time.Now()) {
			pos = max(pos, l.split.p.Position())
		}
		l.mu.Unlock()
	}
	return pos
}

// Duration returns the total VOD duration reported by Media Foundation (or the
// split audio track when it is longer), or 0 when unknown or playing a live
// stream.
func (l *Live) Duration() time.Duration {
	if !l.lockOpen() {
		return 0
	}
	if !l.vod {
		l.mu.Unlock()
		return 0
	}
	var splitDur time.Duration
	if l.split != nil && l.split.p != nil {
		splitDur = l.split.p.Duration()
	}
	vp := l.unlockPinned()
	defer l.unpin()
	return max(vp.Duration(), splitDur)
}

// Ended reports whether a non-looping VOD stream has finished playback,
// waiting for split audio to drain its trailing samples after the muted video
// track reaches its last frame (#398).
func (l *Live) Ended() bool {
	if !l.lockOpen() {
		return false
	}
	if !l.vod || l.loop {
		l.mu.Unlock()
		return false
	}
	if l.split != nil && l.split.parked {
		ended := l.split.parkedEnded
		l.mu.Unlock()
		return ended
	}
	vp := l.unlockPinned()
	defer l.unpin()
	if !vp.Ended() {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.vp != vp {
		return false
	}
	return l.split == nil || !l.split.drainingTailLocked(l, time.Now())
}

func (l *Live) Play() {
	if !l.lockOpen() {
		return
	}
	l.paused = false
	if !l.vpReady && l.speed != 1 {
		l.ratePending = true
	}
	if l.split != nil && l.split.audioEnded && !l.split.parked {
		l.split.audioEnded = false
		l.split.tailSince = time.Time{}
	}
	waiting := l.split != nil && l.split.waitingAudio
	muted, speed := l.muted, l.speed
	vol := l.volumeLocked()
	vp := l.unlockPinned()
	defer l.unpin()
	vp.SetMuted(muted)
	vp.SetVolume(vol)
	vp.SetRate(speed)
	if !waiting {
		vp.Play()
	}
	VideoDiagf("player play muted=%v rate=%v", muted, speed)
}

func (l *Live) Pause() {
	if !l.lockOpen() {
		return
	}
	l.paused = true
	if l.split != nil {
		// Here, not in Sync: a window out of sight may build no frame
		// till the video plays again.
		l.split.parked = false
		l.split.parkedEnded = false
		l.split.wakeUntil = time.Time{}
		l.split.waitingAudio = false
		l.split.resetPace()
		l.split.playAt = time.Time{}
		l.split.resumed.pause(time.Now())
		if l.split.p != nil {
			l.split.p.Pause()
		}
	}
	l.syncMeterLocked()
	vp := l.unlockPinned()
	defer l.unpin()
	vp.Pause()
	VideoDiagf("player pause")
}

func (l *Live) SetSpeed(speed float64) {
	if math.IsNaN(speed) || math.IsInf(speed, 0) || speed <= 0 {
		return
	}
	if !l.lockOpen() {
		return
	}
	if l.speed == speed {
		l.mu.Unlock()
		return
	}
	l.speed = speed
	if l.split != nil {
		l.split.resumed.changed = true
		l.split.onSpeedChange(speed)
		l.split.pacedDiag = false
		if l.split.p != nil {
			l.split.setSpeed(speed)
		}
	}
	// A paused player takes the speed when it plays: the preloaded ones
	// would each make Media Foundation change rate on the UI thread (#26).
	playing := !l.paused
	if playing {
		l.ratePending = !l.vpReady && speed != 1
	} else {
		l.ratePending = false
	}
	vp := l.unlockPinned()
	defer l.unpin()
	if playing {
		vp.SetRate(speed)
	}
}

func (l *Live) SetMuted(muted bool) {
	if !l.lockOpen() {
		return
	}
	l.muted = muted
	vol := l.volumeLocked()
	vp := l.unlockPinned()
	defer l.unpin()
	vp.SetMuted(muted)
	vp.SetVolume(vol)
}

func (l *Live) SetVolume(volume float64) {
	if math.IsNaN(volume) || math.IsInf(volume, 0) {
		return
	}
	if !l.lockOpen() {
		return
	}
	l.userVol = max(0, min(MaxVolumeBoost, volume))
	vol := l.volumeLocked()
	vp := l.unlockPinned()
	defer l.unpin()
	vp.SetVolume(vol)
}

func (l *Live) Seeking() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hasPending || l.seeking
}

func (l *Live) Seek(at time.Duration) {
	if !l.lockOpen() {
		return
	}
	vp := l.unlockPinned()
	defer l.unpin()
	ready, dur, pictures := vp.Ready(), vp.Duration(), vp.PictureCount()
	at = max(0, at)
	if dur > 0 {
		at = min(at, max(0, dur-time.Millisecond))
	}
	VideoDiagf("player seek %v ready=%v", at, ready)
	now := time.Now()

	l.mu.Lock()
	if l.closed || l.vp != vp {
		l.mu.Unlock()
		return
	}
	if l.split != nil {
		l.split.resumed.jumped = true
		l.split.onSeek()
		l.split.pacedDiag = false
		l.split.audioEnded = false
		l.split.tailSince = time.Time{}
		if l.split.split != nil {
			l.split.split.setPlayhead(at)
		}
		if l.split.p != nil {
			switch {
			case l.split.parked:
				l.split.parkedEnded = false
				l.split.seek(at, now)
				if !l.paused {
					l.split.p.Play()
				}
			case l.split.mp4 != nil:
				l.split.p.Pause()
				l.split.seek(at, now)
			default:
				l.split.p.Pause()
				if l.split.dec != nil && l.split.dec.canSeekBuffered(at) {
					l.split.seek(at, now)
				}
			}
		}
	}
	ready = ready || l.seekOnMetadata() && dur > 0
	if !ready {
		l.pendingSeek = at
	}
	l.hasPending = !ready
	l.seeking, l.seekTarget, l.seekSince = true, at, now
	l.heldCheck, l.seekPictures = ready, pictures
	l.mu.Unlock()
	if ready {
		vp.Seek(at)
	}
}

func (l *Live) Rewind() error {
	l.Seek(0)
	return nil
}

func (l *Live) Frame() (ui.VideoFrame, error) {
	if !l.lockOpen() {
		return ui.VideoFrame{}, io.EOF
	}
	if l.vod && l.split != nil && l.split.parked && l.split.parkedEnded && !l.loop {
		l.mu.Unlock()
		return ui.VideoFrame{}, io.EOF
	}
	vod, loop := l.vod, l.loop
	fallback := l.fallback
	if fallback != nil && fallback.cancel != nil {
		err := fallback.err
		l.mu.Unlock()
		return ui.VideoFrame{Duration: time.Second / 30}, err
	}
	// Sync owns split errors until the native player takes over. Cancelling
	// the old split reads can itself make Media Foundation fail (#522).
	split := l.split != nil && l.split.native != ""
	if split && (l.split.restoring || l.split.restoreErr != nil) {
		err := l.split.restoreErr
		l.mu.Unlock()
		return ui.VideoFrame{Duration: time.Second / 30}, err
	}
	vp := l.unlockPinned()
	defer l.unpin()
	if err := vp.Err(); err != nil && !split {
		if fallback != nil && readerRecovers(err) { // Sync starts the retry
			return ui.VideoFrame{Duration: time.Second / 30}, nil
		}
		return ui.VideoFrame{}, err
	}
	if !vod && !loop && vp.Ended() {
		return ui.VideoFrame{}, io.ErrUnexpectedEOF
	}
	if vod && vp.Ended() { // a looping player never ends
		l.mu.Lock()
		draining := !l.closed && l.vp == vp && l.split != nil && l.split.drainingTailLocked(l, time.Now())
		l.mu.Unlock()
		if draining {
			return ui.VideoFrame{Duration: time.Second / 30}, nil
		}
		return ui.VideoFrame{}, io.EOF
	}
	return ui.VideoFrame{Duration: time.Second / 30}, nil
}

// SetLoop has the video play again from its start each time it ends.
func (l *Live) SetLoop(loop bool) {
	if !l.lockOpen() {
		return
	}
	l.loop = loop
	if loop && l.split != nil {
		l.split.audioEnded = false
		l.split.tailSince = time.Time{}
		if l.split.parked && l.split.parkedEnded && !l.paused && l.split.p != nil {
			l.split.parkedEnded = false
			l.split.seek(0, time.Now())
			l.split.p.Play()
		}
	}
	vp := l.unlockPinned()
	defer l.unpin()
	vp.SetLoop(loop)
}

func (l *Live) Next() (ui.VideoFrame, error) {
	return l.Frame()
}

func (l *Live) WaitReady() (int, int, error) {
	if !l.lockOpen() {
		return 0, 0, io.EOF
	}
	vp := l.unlockPinned()
	defer l.unpin()
	if err := vp.Err(); err != nil {
		return 0, 0, err
	}
	w, h := vp.Size()
	return w, h, nil
}

func (l *Live) UntilEnd() time.Duration {
	if !l.lockOpen() {
		return time.Hour
	}
	if !l.vod {
		l.mu.Unlock()
		return time.Hour
	}
	if l.split != nil && l.split.parked && l.split.p != nil {
		if l.split.parkedEnded {
			l.mu.Unlock()
			return 0
		}
		pos := l.split.p.Position()
		vp := l.unlockPinned()
		defer l.unpin()
		dur := vp.Duration()
		if dur <= 0 {
			return time.Hour
		}
		return max(0, dur-pos)
	}
	vp := l.unlockPinned()
	defer l.unpin()
	dur := vp.Duration()
	pos := vp.Position()
	if vp.Ended() {
		l.mu.Lock()
		draining := !l.closed && l.vp == vp && l.split != nil && l.split.drainingTailLocked(l, time.Now())
		var aRem time.Duration
		if draining {
			if adur := l.split.p.Duration(); adur > 0 {
				aRem = adur - l.split.p.Position()
			}
			if aRem <= 0 {
				aRem = 100 * time.Millisecond
			}
		}
		l.mu.Unlock()
		if draining {
			return aRem
		}
		return 0
	}
	if dur <= 0 {
		return time.Hour
	}
	return max(0, dur-pos)
}

func mfDirectProxyCalls() uint64 { return video.DirectProxyCalls() }

func (l *Live) UsePixels() error { return nil }

func (l *Live) Snapshot() (*image.RGBA, error) {
	return nil, errors.New("media: Windows video renders directly in the window")
}

// ensureMTAAnchor keeps at least one OS thread initialized in the process COM
// MTA so Media Foundation engines created on short-lived MTA workers never lose
// their apartment when a worker exits.
func ensureMTAAnchor() {
	g := playback
	g.mtaOnce.Do(func() {
		ready, stop, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		g.stopMTA = func() {
			close(stop)
			<-done
		}
		go func() {
			defer close(done)
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			if hr, _, _ := procCoInitializeEx.Call(0, 0); hr == 0 || hr == 1 {
				defer procCoUninitialize.Call()
			}
			close(ready)
			<-stop
			// All jobs have drained. Balance only this group's MFStartup on
			// the anchor before CoUninitialize, never on an MF worker.
			if g.mfStarted {
				if hr, _, _ := procMFShutdown.Call(); mfFailed(hr) {
					log.Printf("media: MFShutdown failed (%#x)", uint32(hr))
				}
			}
		}()
		<-ready
	})
}

// runInMTA runs fn on a locked OS thread initialized into the process MTA.
// mygo/ui/video's newEngine calls CoInitializeEx(COINIT_APARTMENTTHREADED);
// entering MTA first makes that call return RPC_E_CHANGED_MODE and keeps
// IMFMediaEngine in the MTA instead of a dead background STA with no Win32
// message loop.
func runInMTA(fn func()) {
	ensureMTAAnchor()
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		hr, _, _ := procCoInitializeEx.Call(0, 0) // COINIT_MULTITHREADED
		if hr == 0 || hr == 1 {                   // S_OK or S_FALSE
			defer procCoUninitialize.Call()
		}
		fn()
	}()
	<-done
}

func openVideoURL(pu string) (*ui.VideoPlayer, error) {
	var (
		vp  *ui.VideoPlayer
		err error
	)
	runInMTA(func() {
		vp, err = video.OpenURL(pu)
		if err == nil {
			vp.SetMuted(true)
			vp.Pause()
		}
	})
	return vp, err
}

func openVideoFile(path string) (*ui.VideoPlayer, error) {
	var (
		vp  *ui.VideoPlayer
		err error
	)
	runInMTA(func() {
		vp, err = video.Open(path)
		if err == nil {
			vp.SetMuted(true)
			vp.Pause()
		}
	})
	return vp, err
}

func (l *Live) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	noteLiveClose()
	l.syncMeterLocked()
	// Detach under mu so concurrent setup/control calls immediately become no-ops.
	vp, split, cancelRoute := l.vp, l.split, l.cancelRoute
	fallback := l.fallback
	l.fallback = nil
	l.vp, l.split, l.cancelRoute, l.route, l.diagRoute = nil, nil, nil, nil, nil
	// The engine shuts down on the thread of the last call on it: this one,
	// the UI thread for a player it showed, unless a call is still under way
	// (unlockPinned). mygo's VideoPlayer has no lock, and the frame after this
	// still sweeps the old player (unseen -> Pause), so closing it from
	// another goroutine could free the engine under that Pause.
	l.afterPins = append(l.afterPins, func() {
		if split != nil {
			split.close()
		}
		if fallback != nil {
			fallback.close()
		}
		// Release an idle reader immediately. A busy reader closes after Next.
		if p, ok := vp.(*SourcePlayer); ok {
			if v, ok := p.dec.VideoSeeker.(*VideoDecoder); ok && v.mu.TryLock() {
				v.closeLocked()
				v.mu.Unlock()
			}
		}
		if vp != nil {
			closeWindowsPlayer(vp)
		}
		if l.group != nil {
			l.group.done(l)
		}
	})
	l.pins++
	l.mu.Unlock()
	defer l.unpin()
	// Cancel the loopback proxy route first so a read the engine is blocked
	// on fails at once.
	if cancelRoute != nil {
		cancelRoute()
	}
	return nil
}

// --- Windows Media Foundation IMFSourceReader for media.Open(path) ---

// PROPVARIANT for VT_I8 (signed 64-bit integer) / VT_UI8 (unsigned 64-bit).
type propVariant struct {
	vt  uint16
	r1  uint16
	r2  uint16
	r3  uint16
	val int64
	pad int64
}

var (
	dllOle32       = syscall.NewLazyDLL("ole32.dll")
	dllMFPlat      = syscall.NewLazyDLL("mfplat.dll")
	dllMFReadWrite = syscall.NewLazyDLL("mfreadwrite.dll")

	procCoInitializeEx              = dllOle32.NewProc("CoInitializeEx")
	procCoUninitialize              = dllOle32.NewProc("CoUninitialize")
	procPropVariantClear            = dllOle32.NewProc("PropVariantClear")
	procMFStartup                   = dllMFPlat.NewProc("MFStartup")
	procMFShutdown                  = dllMFPlat.NewProc("MFShutdown")
	procMFCreateAttributes          = dllMFPlat.NewProc("MFCreateAttributes")
	procMFCreateMediaType           = dllMFPlat.NewProc("MFCreateMediaType")
	procMFCreateSourceReaderFromURL = dllMFReadWrite.NewProc("MFCreateSourceReaderFromURL")

	guidNull = mfGUID{}

	// Verified against Windows SDK mfapi.h / mfidl.h / mfreadwrite.h.
	mfMTMajorType = mfGUID{0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}}
	mfMTSubtype   = mfGUID{0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}}
	mfMTFrameSize = mfGUID{0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}}
	// MF_MT_MINIMUM_DISPLAY_APERTURE: the picture without the rows a decoder
	// pads it with to whole macroblocks (an MFVideoArea).
	mfMTMinimumDisplayAperture = mfGUID{0xd7388766, 0x18fe, 0x48c6, [8]byte{0xa1, 0x77, 0xee, 0x89, 0x48, 0x67, 0xc8, 0xc4}}
	mfMTFrameRate              = mfGUID{0xc459a2e8, 0x3d2c, 0x4e44, [8]byte{0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0}}
	mfMTDefaultStride          = mfGUID{0x644b4e48, 0x1e02, 0x4516, [8]byte{0xb0, 0xeb, 0xc0, 0x1c, 0xa9, 0xd4, 0x9a, 0xc6}}
	mfMTAudioSamplesPerSec     = mfGUID{0x5faeeae7, 0x0290, 0x4c31, [8]byte{0x9e, 0x8a, 0xc5, 0x34, 0xf6, 0x8d, 0x9d, 0xba}}
	mfMTAudioNumChannels       = mfGUID{0x37e48bf5, 0x645e, 0x4c5b, [8]byte{0x89, 0xde, 0xad, 0xa9, 0xe2, 0x9b, 0x69, 0x6a}}
	mfMTAudioBitsPerSample     = mfGUID{0xf2deb57f, 0x40fa, 0x4764, [8]byte{0xaa, 0x33, 0xed, 0x4f, 0x2d, 0x1f, 0xf6, 0x69}}
	mfPDDuration               = mfGUID{0x6c990d33, 0xbb8e, 0x477a, [8]byte{0x85, 0x98, 0x0d, 0x5d, 0x96, 0xfc, 0xd8, 0x8a}}

	mfSourceReaderEnableVideoProcessing = mfGUID{0xfb394f3d, 0xccf1, 0x42ee, [8]byte{0xbb, 0xb3, 0xf9, 0xb8, 0x45, 0xd5, 0x68, 0x1d}}

	mfMediaTypeVideo   = mfGUID{0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfMediaTypeAudio   = mfGUID{0x73647561, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFormatRGB32 = mfGUID{0x00000016, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfAudioFormatFloat = mfGUID{0x00000003, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
)

const (
	// COM vtable slots
	vtRelease = 2

	// IMFAttributes (inherits IUnknown: 0..2)
	vtAttrGetUINT32 = 7
	vtAttrGetUINT64 = 8
	vtAttrGetBlob   = 15
	vtAttrSetUINT32 = 21
	vtAttrSetGUID   = 24

	// IMFSourceReader (inherits IUnknown: 0..2)
	vtSRSetStreamSelection       = 4
	vtSRGetNativeMediaType       = 5
	vtSRGetCurrentMediaType      = 6
	vtSRSetCurrentMediaType      = 7
	vtSRSetCurrentPosition       = 8
	vtSRReadSample               = 9
	vtSRGetPresentationAttribute = 12

	// IMFSample (inherits IMFAttributes: 0..32)
	vtSampleGetDuration            = 37
	vtSampleConvertToContiguousBuf = 41

	// IMFMediaBuffer (inherits IUnknown: 0..2)
	vtBufLock   = 3
	vtBufUnlock = 4

	// IMFSourceReader stream indices and flags
	mfFirstVideoStream = 0xFFFFFFFC
	mfFirstAudioStream = 0xFFFFFFFD
	mfAllStreams       = 0xFFFFFFFE
	mfMediaSource      = 0xFFFFFFFF

	mfStreamFlagError              = 0x00000001
	mfStreamFlagEOS                = 0x00000002
	mfStreamFlagNativeTypeChanged  = 0x00000010
	mfStreamFlagCurrentTypeChanged = 0x00000020

	vtI8  = 20
	vtUI8 = 21
)

func mfCPtr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func mfFailed(hr uintptr) bool {
	return int32(uint32(hr)) < 0
}

//go:uintptrescapes
func mfCall(obj uintptr, slot int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(mfCPtr(obj))
	fn := *(*uintptr)(unsafe.Add(mfCPtr(vtbl), uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	var a [12]uintptr
	a[0] = obj
	n := copy(a[1:], args)
	r, _, _ := syscall.SyscallN(fn, a[:n+1]...)
	return r
}

func mfRelease(p *uintptr) {
	if *p != 0 {
		mfCall(*p, vtRelease)
		*p = 0
	}
}

func ensureMF() error {
	g := playback
	g.mfOnce.Do(func() {
		ensureMTAAnchor()
		for _, p := range []*syscall.LazyProc{
			procCoInitializeEx, procPropVariantClear,
			procMFStartup, procMFShutdown, procMFCreateAttributes, procMFCreateMediaType,
			procMFCreateSourceReaderFromURL,
		} {
			if err := p.Find(); err != nil {
				g.mfErr = fmt.Errorf("media: Media Foundation unavailable: %w", err)
				return
			}
		}
		const mfVersion, mfStartupFull = 0x00020070, 0
		if hr, _, _ := procMFStartup.Call(mfVersion, mfStartupFull); mfFailed(hr) {
			g.mfErr = fmt.Errorf("media: MFStartup failed (%#x)", uint32(hr))
			return
		}
		g.mfStarted = true
	})
	return g.mfErr
}

// A canceled open or shutdown can release an engine on a Go worker
// that never entered COM. Keep the UI thread's existing STA intact.
func closeWindowsPlayer(vp windowsPlayer) {
	if leave, err := enterMediaCOM(); err == nil {
		defer leave()
	} else {
		VideoDiagf("player close: %v", err)
	}
	vp.Close()
}

// Media calls move between Go workers. Balance S_OK and S_FALSE
// on the same thread, leaving an existing STA (RPC_E_CHANGED_MODE) alone.
func enterMediaCOM() (func(), error) {
	runtime.LockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, 0)
	switch uint32(hr) {
	case 0, 1:
		return func() {
			procCoUninitialize.Call()
			runtime.UnlockOSThread()
		}, nil
	case 0x80010106:
		return runtime.UnlockOSThread, nil
	default:
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("media: CoInitializeEx failed (%#x)", uint32(hr))
	}
}

// The caller stays in COM through reader setup and any failure cleanup.
func createSourceReader(path string, enableVideoProc bool) (uintptr, error) {
	if err := ensureMF(); err != nil {
		return 0, err
	}
	return createSourceReaderOnThread(path, enableVideoProc)
}

func createSourceReaderOnThread(path string, enableVideoProc bool) (uintptr, error) {
	var attrs uintptr
	if enableVideoProc {
		if hr, _, _ := procMFCreateAttributes.Call(uintptr(unsafe.Pointer(&attrs)), 1); !mfFailed(hr) {
			mfCall(attrs, vtAttrSetUINT32, uintptr(unsafe.Pointer(&mfSourceReaderEnableVideoProcessing)), 1)
			defer mfRelease(&attrs)
		}
	}
	if isLoopbackURL(path) {
		if reader, ok, err := createLoopbackSourceReader(path, attrs); ok {
			return reader, err
		}
	}
	u16, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var reader uintptr
	hr, _, _ := procMFCreateSourceReaderFromURL.Call(
		uintptr(unsafe.Pointer(u16)),
		attrs,
		uintptr(unsafe.Pointer(&reader)),
	)
	runtime.KeepAlive(u16)
	if mfFailed(hr) || reader == 0 {
		return 0, &mfOpenError{path: path, hr: uint32(hr)}
	}
	return reader, nil
}

type File struct {
	W, H     int
	Duration time.Duration
	fps      float64
	source   string
	hasAudio bool
}

func Open(path string) (*File, error) {
	finish := playback.beginJob()
	if finish == nil {
		return nil, context.Canceled
	}
	defer finish()
	norm, _, err := normalizeLocalSource(path)
	if err != nil {
		return nil, err
	}
	leave, err := enterMediaCOM()
	if err != nil {
		return nil, err
	}
	defer leave()
	reader, err := createSourceReader(norm, false)
	if err != nil {
		return nil, err
	}
	defer mfRelease(&reader)

	f := &File{source: norm, fps: 30}

	var vmt uintptr
	if hr := mfCall(reader, vtSRGetNativeMediaType, mfFirstVideoStream, 0, uintptr(unsafe.Pointer(&vmt))); !mfFailed(hr) && vmt != 0 {
		var sz uint64
		if !mfFailed(mfCall(vmt, vtAttrGetUINT64, uintptr(unsafe.Pointer(&mfMTFrameSize)), uintptr(unsafe.Pointer(&sz)))) {
			f.W = int(sz >> 32)
			f.H = int(uint32(sz))
		}
		var rate uint64
		if !mfFailed(mfCall(vmt, vtAttrGetUINT64, uintptr(unsafe.Pointer(&mfMTFrameRate)), uintptr(unsafe.Pointer(&rate)))) {
			num, den := float64(rate>>32), float64(uint32(rate))
			if den > 0 && num/den >= 1 {
				f.fps = min(num/den, 60)
			}
		}
		mfRelease(&vmt)
	}
	if f.W <= 0 || f.H <= 0 || f.W > 8192 || f.H > 8192 || int64(f.W)*int64(f.H) > 33554432 {
		return nil, errors.New("media: missing or oversized video track")
	}

	var amt uintptr
	if hr := mfCall(reader, vtSRGetNativeMediaType, mfFirstAudioStream, 0, uintptr(unsafe.Pointer(&amt))); !mfFailed(hr) && amt != 0 {
		f.hasAudio = true
		mfRelease(&amt)
	}

	f.Duration = presentationDuration(reader)
	return f, nil
}

// presentationDuration is how long the reader's source says it lasts, 0 if
// it does not say.
func presentationDuration(reader uintptr) time.Duration {
	var d time.Duration
	var pv propVariant
	if hr := mfCall(reader, vtSRGetPresentationAttribute, mfMediaSource, uintptr(unsafe.Pointer(&mfPDDuration)), uintptr(unsafe.Pointer(&pv))); !mfFailed(hr) {
		if (pv.vt == vtUI8 || pv.vt == vtI8) && pv.val > 0 {
			d = time.Duration(pv.val) * 100 // 100ns units
		}
		procPropVariantClear.Call(uintptr(unsafe.Pointer(&pv)))
	}
	return d
}

func (f *File) Close() {}

type VideoDecoder struct {
	mu      sync.Mutex
	f       *File
	reader  uintptr
	soft    *hevcMP4
	w, h    int // the size of the pictures the reader puts out now
	rows    int // the rows of each in its buffer, the decoder's padding with them
	stride  int32
	at      time.Duration
	queued  ui.VideoFrame
	closed  bool
	onClose func()
}

func (f *File) Video() (*VideoDecoder, error) {
	finish := playback.beginJob()
	if finish == nil {
		return nil, context.Canceled
	}
	return &VideoDecoder{f: f, onClose: finish}, nil
}

func (v *VideoDecoder) openLocked() error {
	if v.reader != 0 {
		return nil
	}
	reader, err := createSourceReader(v.f.source, true)
	if err != nil {
		return err
	}
	mfCall(reader, vtSRSetStreamSelection, mfAllStreams, 0)
	mfCall(reader, vtSRSetStreamSelection, mfFirstVideoStream, 1)

	var mt uintptr
	if hr, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&mt))); mfFailed(hr) {
		mfRelease(&reader)
		return fmt.Errorf("media: MFCreateMediaType failed (%#x)", uint32(hr))
	}
	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&mfMTMajorType)), uintptr(unsafe.Pointer(&mfMediaTypeVideo)))
	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&mfMTSubtype)), uintptr(unsafe.Pointer(&mfVideoFormatRGB32)))
	hr := mfCall(reader, vtSRSetCurrentMediaType, mfFirstVideoStream, 0, mt)
	mfRelease(&mt)
	if mfFailed(hr) {
		mfRelease(&reader)
		return fmt.Errorf("media: set RGB32 output failed (%#x)", uint32(hr))
	}

	v.reader = reader
	v.refreshFormatLocked()
	if v.at > 0 {
		_ = v.seekLocked(v.at)
	}
	return nil
}

// refreshFormatLocked reads the size and stride of the pictures the reader
// puts out, which change with the stream's resolution.
func (v *VideoDecoder) refreshFormatLocked() {
	v.w, v.h, v.rows, v.stride = v.f.W, v.f.H, v.f.H, int32(v.f.W*4)
	var cur uintptr
	if mfFailed(mfCall(v.reader, vtSRGetCurrentMediaType, mfFirstVideoStream, uintptr(unsafe.Pointer(&cur)))) || cur == 0 {
		return
	}
	defer mfRelease(&cur)
	var sz uint64
	if !mfFailed(mfCall(cur, vtAttrGetUINT64, uintptr(unsafe.Pointer(&mfMTFrameSize)), uintptr(unsafe.Pointer(&sz)))) {
		if w, h := int(sz>>32), int(uint32(sz)); w > 0 && h > 0 && w <= 8192 && h <= 8192 {
			v.w, v.h, v.rows, v.stride = w, h, h, int32(w*4)
		}
	}
	// The frame size counts the padding: 640x368 for a 640x360 video. Its
	// offset is 0 in what Media Foundation decodes.
	var area struct {
		offX, offY [2]uint16 // MFOffset: fract, value
		cx, cy     int32
	}
	var n uint32
	if !mfFailed(mfCall(cur, vtAttrGetBlob, uintptr(unsafe.Pointer(&mfMTMinimumDisplayAperture)), uintptr(unsafe.Pointer(&area)), unsafe.Sizeof(area), uintptr(unsafe.Pointer(&n)))) &&
		area.cx > 0 && area.cy > 0 && int(area.cx) <= v.w && int(area.cy) <= v.h {
		v.w, v.h = int(area.cx), int(area.cy)
	}
	var s uint32
	if !mfFailed(mfCall(cur, vtAttrGetUINT32, uintptr(unsafe.Pointer(&mfMTDefaultStride)), uintptr(unsafe.Pointer(&s)))) && s != 0 {
		v.stride = int32(s)
	}
}

func (v *VideoDecoder) seekLocked(at time.Duration) error {
	pv := propVariant{vt: vtI8, val: max(0, at.Nanoseconds()/100)}
	hr := mfCall(v.reader, vtSRSetCurrentPosition, uintptr(unsafe.Pointer(&guidNull)), uintptr(unsafe.Pointer(&pv)))
	if mfFailed(hr) {
		return fmt.Errorf("media: seek failed (%#x)", uint32(hr))
	}
	return nil
}

func (v *VideoDecoder) Duration() time.Duration { return v.f.Duration }

func (v *VideoDecoder) Rewind() error { return v.RewindTo(0) }

func (v *VideoDecoder) RewindTo(at time.Duration) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return io.ErrClosedPipe
	}
	if v.soft != nil {
		_, err := v.soft.Seek(at)
		return err
	}
	v.queued = ui.VideoFrame{}
	v.at = max(0, at)
	if v.reader != 0 {
		leave, err := enterMediaCOM()
		if err != nil {
			return err
		}
		defer leave()
		return v.seekLocked(v.at)
	}
	return nil
}

// Seek positions the Source Reader at the preceding keyframe, then selects
// the frame covering at by its presentation timestamp. MyGo asks Next for
// that frame immediately after Seek.
func (v *VideoDecoder) Seek(at time.Duration) (time.Duration, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return 0, io.ErrClosedPipe
	}
	if v.soft != nil {
		return v.soft.Seek(at)
	}
	leave, err := enterMediaCOM()
	if err != nil {
		return 0, err
	}
	defer leave()
	v.queued = ui.VideoFrame{}
	if err := v.openLocked(); err != nil {
		return 0, err
	}
	if err := v.seekLocked(at); err != nil {
		return 0, err
	}
	f, ts, err := v.readFrameLocked(at)
	v.queued = f
	return ts, err
}

func (v *VideoDecoder) Next() (ui.VideoFrame, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return ui.VideoFrame{}, io.EOF
	}
	if v.soft != nil {
		return v.soft.Next()
	}
	if v.queued.Image != nil {
		f := v.queued
		v.queued = ui.VideoFrame{}
		return f, nil
	}
	leave, err := enterMediaCOM()
	if err != nil {
		return ui.VideoFrame{}, err
	}
	defer leave()
	if err := v.openLocked(); err != nil {
		return ui.VideoFrame{}, err
	}
	f, _, err := v.readFrameLocked(0)
	return f, err
}

func (v *VideoDecoder) readFrameLocked(target time.Duration) (ui.VideoFrame, time.Duration, error) {
	defer logStalledRead("video", target)()
	// Keep just the last pre-target sample in case the video track ends
	// before the requested position (the audio track can be longer).
	var last uintptr
	var lastAt, lastDur time.Duration
	defer mfRelease(&last)
	for {
		var streamIdx, flags uint32
		var ts int64
		var sample uintptr
		hr := mfCall(v.reader, vtSRReadSample, mfFirstVideoStream, 0,
			uintptr(unsafe.Pointer(&streamIdx)),
			uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&ts)),
			uintptr(unsafe.Pointer(&sample)))
		if mfFailed(hr) {
			return ui.VideoFrame{}, 0, fmt.Errorf("media: ReadSample failed (%#x)", uint32(hr))
		}
		if flags&mfStreamFlagError != 0 { // the reader stops: no sample comes again
			mfRelease(&sample)
			return ui.VideoFrame{}, 0, errors.New("media: the video stream failed to decode")
		}
		if flags&(mfStreamFlagNativeTypeChanged|mfStreamFlagCurrentTypeChanged) != 0 {
			mfRelease(&last)
			v.refreshFormatLocked()
		}
		if sample == 0 && flags&mfStreamFlagEOS == 0 {
			continue
		}

		at, dur := time.Duration(ts)*100, time.Duration(0)
		if sample != 0 {
			var dur100 int64
			_ = mfCall(sample, vtSampleGetDuration, uintptr(unsafe.Pointer(&dur100)))
			dur = time.Duration(dur100) * 100
			if dur <= 0 {
				dur = time.Duration(float64(time.Second) / v.f.fps)
			}
			if flags&mfStreamFlagEOS == 0 && target > 0 && at+dur <= target {
				mfRelease(&last)
				last, lastAt, lastDur = sample, at, dur
				continue
			}
		} else if last != 0 {
			sample, at, dur = last, lastAt, lastDur
			last = 0
		} else {
			return ui.VideoFrame{}, 0, io.EOF
		}

		var buf uintptr
		hr = mfCall(sample, vtSampleConvertToContiguousBuf, uintptr(unsafe.Pointer(&buf)))
		mfRelease(&sample)
		if mfFailed(hr) || buf == 0 {
			continue
		}

		var dataPtr uintptr
		var maxLen, curLen uint32
		hr = mfCall(buf, vtBufLock, uintptr(unsafe.Pointer(&dataPtr)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen)))
		if mfFailed(hr) || dataPtr == 0 {
			mfRelease(&buf)
			continue
		}

		w, h := v.w, v.h
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		stride := int(v.stride)
		absStride := stride
		if absStride < 0 {
			absStride = -absStride
		}
		if absStride < w*4 {
			absStride = w * 4
		}
		srcBytes := unsafe.Slice((*byte)(mfCPtr(dataPtr)), int(curLen))
		for y := 0; y < h; y++ {
			srcY := y
			if stride < 0 { // bottom-up: the buffer's first row is the padded picture's last
				srcY = v.rows - 1 - y
			}
			rowStart := srcY * absStride
			if rowStart+w*4 > len(srcBytes) {
				break
			}
			srcRow := srcBytes[rowStart : rowStart+w*4]
			dstRow := img.Pix[y*img.Stride : y*img.Stride+w*4]
			for x := 0; x < w*4; x += 4 {
				// RGB32 in memory is B, G, R, X.
				dstRow[x] = srcRow[x+2]
				dstRow[x+1] = srcRow[x+1]
				dstRow[x+2] = srcRow[x]
				dstRow[x+3] = 255
			}
		}
		mfCall(buf, vtBufUnlock)
		mfRelease(&buf)
		return ui.VideoFrame{Image: img, Duration: dur}, at, nil
	}
}

func (v *VideoDecoder) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.closeLocked()
	return nil
}

func (v *VideoDecoder) closeLocked() {
	if v.closed {
		return
	}
	v.closed = true
	if v.soft != nil {
		v.soft.file.Close()
		v.soft = nil
	}
	// onClose releases the shutdown waiter's last reference. Leave COM first.
	if v.onClose != nil {
		defer v.onClose()
	}
	if leave, err := enterMediaCOM(); err == nil {
		defer leave()
	}
	mfRelease(&v.reader)
}

type AudioDecoder struct {
	mu      sync.Mutex
	f       *File
	reader  uintptr
	at      time.Duration
	pending []float32
	eos     bool
	closed  bool
	finish  func()
}

func (f *File) Audio() (*AudioDecoder, error) {
	if !f.hasAudio {
		return nil, errors.New("media: no audio track")
	}
	finish := playback.beginJob()
	if finish == nil {
		return nil, context.Canceled
	}
	return &AudioDecoder{f: f, finish: finish}, nil
}

func (a *AudioDecoder) SampleRate() int { return sampleRate }
func (a *AudioDecoder) Channels() int   { return 2 }
func (a *AudioDecoder) Len() int64 {
	if a.f.Duration <= 0 {
		return -1
	}
	return int64(a.f.Duration.Seconds() * sampleRate)
}

func (a *AudioDecoder) openLocked() error {
	if a.reader != 0 {
		return nil
	}
	reader, err := createSourceReader(a.f.source, false)
	if err != nil {
		return err
	}
	if err := configureAudioReader(reader); err != nil {
		mfRelease(&reader)
		return err
	}

	a.reader = reader
	if a.at > 0 {
		_ = a.seekLocked(a.at)
	}
	return nil
}

// configureAudioReader selects the first audio stream on reader and configures
// float32 stereo PCM output at sampleRate.
func configureAudioReader(reader uintptr) error {
	mfCall(reader, vtSRSetStreamSelection, mfAllStreams, 0)
	mfCall(reader, vtSRSetStreamSelection, mfFirstAudioStream, 1)

	var mt uintptr
	if hr, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&mt))); mfFailed(hr) {
		return fmt.Errorf("media: MFCreateMediaType failed (%#x)", uint32(hr))
	}
	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&mfMTMajorType)), uintptr(unsafe.Pointer(&mfMediaTypeAudio)))
	mfCall(mt, vtAttrSetGUID, uintptr(unsafe.Pointer(&mfMTSubtype)), uintptr(unsafe.Pointer(&mfAudioFormatFloat)))
	mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&mfMTAudioNumChannels)), 2)
	mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&mfMTAudioSamplesPerSec)), sampleRate)
	mfCall(mt, vtAttrSetUINT32, uintptr(unsafe.Pointer(&mfMTAudioBitsPerSample)), 32)
	hr := mfCall(reader, vtSRSetCurrentMediaType, mfFirstAudioStream, 0, mt)
	mfRelease(&mt)
	if mfFailed(hr) {
		return fmt.Errorf("media: set float32 audio output failed (%#x)", uint32(hr))
	}
	return nil
}

func (a *AudioDecoder) seekLocked(at time.Duration) error {
	a.pending = a.pending[:0]
	a.eos = false
	pv := propVariant{vt: vtI8, val: max(0, at.Nanoseconds()/100)}
	hr := mfCall(a.reader, vtSRSetCurrentPosition, uintptr(unsafe.Pointer(&guidNull)), uintptr(unsafe.Pointer(&pv)))
	if mfFailed(hr) {
		return fmt.Errorf("media: audio seek failed (%#x)", uint32(hr))
	}
	return nil
}

func (a *AudioDecoder) SetPosition(frame int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return io.ErrClosedPipe
	}
	a.at = time.Duration(float64(max(0, frame)) / sampleRate * float64(time.Second))
	a.eos = false
	if a.reader != 0 {
		leave, err := enterMediaCOM()
		if err != nil {
			return err
		}
		defer leave()
		return a.seekLocked(a.at)
	}
	return nil
}

func (a *AudioDecoder) Read(samples []float32) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return 0, io.EOF
	}
	samples = samples[:len(samples)&^1]
	if len(samples) == 0 {
		return 0, nil
	}
	if len(a.pending) > 0 {
		n := copy(samples, a.pending)
		a.pending = a.pending[n:]
		return n, nil
	}
	if a.eos {
		return 0, io.EOF
	}
	leave, err := enterMediaCOM()
	if err != nil {
		return 0, err
	}
	defer leave()
	if err := a.openLocked(); err != nil {
		return 0, err
	}
	defer logStalledRead("audio", a.at)()
	for {
		if a.eos {
			return 0, io.EOF
		}
		var streamIdx, flags uint32
		var ts int64
		var sample uintptr
		hr := mfCall(a.reader, vtSRReadSample, mfFirstAudioStream, 0,
			uintptr(unsafe.Pointer(&streamIdx)),
			uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&ts)),
			uintptr(unsafe.Pointer(&sample)))
		if mfFailed(hr) {
			return 0, fmt.Errorf("media: audio ReadSample failed (%#x)", uint32(hr))
		}
		if flags&mfStreamFlagError != 0 {
			mfRelease(&sample)
			return 0, errors.New("media: the audio stream failed to decode")
		}
		if flags&mfStreamFlagEOS != 0 {
			if sample == 0 {
				return 0, io.EOF
			}
			a.eos = true
		}
		if sample == 0 {
			continue
		}
		var buf uintptr
		hr = mfCall(sample, vtSampleConvertToContiguousBuf, uintptr(unsafe.Pointer(&buf)))
		mfRelease(&sample)
		if mfFailed(hr) || buf == 0 {
			continue
		}
		var dataPtr uintptr
		var maxLen, curLen uint32
		hr = mfCall(buf, vtBufLock, uintptr(unsafe.Pointer(&dataPtr)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen)))
		if mfFailed(hr) || dataPtr == 0 {
			mfRelease(&buf)
			continue
		}
		raw := unsafe.Slice((*byte)(mfCPtr(dataPtr)), int(curLen))
		total := (len(raw) / 4) &^ 1
		if total == 0 {
			mfCall(buf, vtBufUnlock)
			mfRelease(&buf)
			continue
		}
		n := min(total, len(samples))
		for i := 0; i < n; i++ {
			samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
		}
		if total > n {
			rem := total - n
			if cap(a.pending) < rem {
				a.pending = make([]float32, rem)
			} else {
				a.pending = a.pending[:rem]
			}
			for i := 0; i < rem; i++ {
				a.pending[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[(n+i)*4:]))
			}
		}
		mfCall(buf, vtBufUnlock)
		mfRelease(&buf)
		return n, nil
	}
}

// sourceReaderStall is how long a Source Reader read may take before it is
// logged: on some AMD machines a read waits on the decoder forever with no
// CPU in use, and nothing else tells which read it was (#52).
const sourceReaderStall = 5 * time.Second

// logStalledRead logs a read of what, after a seek to seek (0 for none),
// that outlasts sourceReaderStall: once as it does and once when it
// returns. Call the result as the read returns.
func logStalledRead(what string, seek time.Duration) func() {
	start := time.Now()
	t := time.AfterFunc(sourceReaderStall, func() {
		log.Printf("Source Reader: %s read (seek %v) has waited %v", what, seek, sourceReaderStall)
	})
	return func() {
		if !t.Stop() {
			log.Printf("Source Reader: %s read (seek %v) returned after %v", what, seek, time.Since(start).Round(time.Millisecond))
		}
	}
}

func (a *AudioDecoder) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	a.pending = nil
	if a.finish != nil {
		defer a.finish()
	}
	if leave, err := enterMediaCOM(); err == nil {
		defer leave()
	}
	mfRelease(&a.reader)
	return nil
}
