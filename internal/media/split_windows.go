//go:build windows

package media

import (
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

// splitSource is the timeline of a split stream's audio.ts: a VOD HLS
// stream's segments (hlsSplit) or a DASH stream's audio subsegments
// (dashPlan).
type splitSource interface {
	current() splitState
	locate(t time.Duration) (int, time.Duration)
	length() time.Duration
	leadOf(i int) time.Duration
	setPlayhead(t time.Duration)
	// restore ends audio.ts and has the route serve the stream's own sound
	// again, as restoreNative opens it.
	restore()
}

// splitAudio is the sound of a split stream (StreamOptions.SplitAudio):
// mygo/audio plays it, time-stretched, while Media Foundation plays the
// picture without sound, which then changes speed without a stall (#26).
// The picture keeps the time: the sound follows it, a little faster or
// slower while it is near, from where the picture is when it is not.
type splitAudio struct {
	split splitSource
	base  string // the route's audio.ts
	p     *audio.Player
	dec   *splitDecoder // what p decodes from audio.ts
	mp4   *mp4Sound
	// native is the stream with its sound, which Media Foundation plays
	// once the split one fails (restoreNative); "" for none.
	native string

	// Clock sync state for following the video playhead without rewinding
	// over already-played dialogue during continuous forward playback (#507).
	splitSync
	lastA   time.Duration
	lastAAt time.Time
	speed   float64   // what p plays at
	seekAt  time.Time // when p was last sent where the picture is
	// pacedDiag records whether we already logged an adaptive-pace slowdown
	// for the current slow stretch, to keep diag logs concise.
	pacedDiag bool
	// playAt starts a stretch of playback. A user pause ends it.
	// stalled tells the sound stood for splitMute during playback (#259).
	playAt       time.Time
	stalled      bool
	waitingAudio bool
	// resumed watches the sound come back after a long pause (#347).
	resumed resumeWatch

	// parked is true while the video-only MF engine is dormant/paused for
	// unseen power-saving (#372): s.p drives the clock, looping, and end
	// detection until the window shows again and vp seeks to s.p's position.
	parked      bool
	parkedEnded bool
	audioEnded  bool      // s.p fired OnEnd for a non-looping stream (#398)
	tailSince   time.Time // when video reached its end while waiting for s.p to finish (#398)
	wakeUntil   time.Time
	endOff      func()

	// Asynchronous native fallback state, guarded by Live.mu (#393).
	restoreErr error
	restoring  bool            // background openVideoURL(native) is in flight
	restoredVP *ui.VideoPlayer // ready native player awaiting UI-thread swap in Sync
	restorePos time.Duration   // position captured before tearing down split playback
}

func (s *splitAudio) state() splitState {
	if s.mp4 != nil {
		return splitOn
	}
	return s.split.current()
}

func (s *splitAudio) attachEnd(l *Live) {
	if s.p == nil || s.endOff != nil {
		return
	}
	s.endOff = s.p.OnEnd(func() { l.onSplitAudioEnd(s) })
}

func (l *Live) onSplitAudioEnd(s *splitAudio) {
	l.mu.Lock()
	if l.closed || l.split != s || l.paused {
		l.mu.Unlock()
		return
	}
	if s.parked {
		if l.loop {
			s.seek(0, time.Now())
			s.p.Play()
			l.mu.Unlock()
			return
		}
		s.parkedEnded = true
		s.audioEnded = true
		l.mu.Unlock()
		return
	}
	if !l.loop {
		s.audioEnded = true
	}
	l.mu.Unlock()
}

func (l *Live) onVideoUnseen(vp *ui.VideoPlayer) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.vp != vp || l.split == nil || l.paused || l.seeking || l.hasPending {
		return
	}
	if l.split.state() != splitOn || l.split.p == nil {
		return
	}
	l.split.enterParkedLocked(l, time.Now())
}

// enterParkedLocked switches a split-audio stream to audio-master mode while
// the video-only MF engine is dormant/paused (#372).
func (s *splitAudio) enterParkedLocked(l *Live, now time.Time) {
	s.parked = true
	s.wakeUntil = time.Time{}
	s.attachEnd(l)
	s.setSpeed(l.speed)
	if !s.p.Playing() && !s.parkedEnded {
		atEnd := (s.mp4 != nil && s.mp4.ended.Load()) || (s.p.Duration() > 0 && s.p.Position() >= s.p.Duration()-splitResync)
		switch {
		case atEnd && l.loop:
			s.seek(0, now)
			s.p.Play()
		case atEnd:
			s.parkedEnded = true
		default:
			s.p.Play()
		}
	}
	s.checkSound(now, s.parkedEnded)
	if s.split != nil {
		s.split.setPlayhead(s.lastA)
	}
}

// exitParkedLocked hands clock leadership back to the restored video engine
// and returns the audio position the video should seek to immediately (#372).
func (s *splitAudio) exitParkedLocked(l *Live, now time.Time, dur time.Duration) time.Duration {
	s.parked = false
	wasEnded := s.parkedEnded
	s.parkedEnded = false
	target := s.p.Position()
	if wasEnded && !l.loop && dur > 0 {
		target = max(target, dur-time.Millisecond)
	}
	s.resetAfterWake(target, now)
	s.pacedDiag = false
	s.wakeUntil = now.Add(1500 * time.Millisecond)
	return target
}

// drainingTailLocked reports whether split audio is still playing trailing
// dialogue after the muted video track reached its end (#398).
func (s *splitAudio) drainingTailLocked(l *Live, now time.Time) bool {
	if s == nil || s.p == nil || s.parked || l.paused || l.loop {
		return false
	}
	if s.audioEnded || !s.p.Playing() || s.failed() {
		return false
	}
	if s.tailSince.IsZero() {
		s.tailSince = now
	}
	return now.Sub(s.tailSince) < splitTailMax
}

// syncLocked, from Live.Sync, starts the sound once the proxy split the
// stream, and keeps it with the picture, which is at v.
func (s *splitAudio) syncLocked(l *Live, v time.Duration) {
	s.syncVideoLocked(l, v, 0, false, false, time.Now())
}

func (s *splitAudio) syncVideoLocked(l *Live, v, vDur time.Duration, vEnded, vBuffering bool, now time.Time) {
	if s.p == nil {
		s.dec = &splitDecoder{split: s.split, base: s.base}
		s.p = newAudioPlayer(s.dec, &l.boost)
		s.p.SetPreservesPitch(true)
		s.p.SetVolume(l.splitVolumeLocked())
		s.speed = 0
	}
	s.attachEnd(l)
	if s.split != nil {
		s.split.setPlayhead(v)
	}
	if !s.wakeUntil.IsZero() {
		if l.paused || l.seeking || l.hasPending {
			s.wakeUntil = time.Time{}
		} else if now.Before(s.wakeUntil) {
			if v != s.lastV {
				s.lastV, s.lastVAt = v, now
			}
			if d := v - s.p.Position(); d >= -splitResync && d <= splitResync {
				s.wakeUntil = time.Time{}
			} else {
				s.setSpeed(l.speed)
				return
			}
		} else {
			s.wakeUntil = time.Time{}
		}
	}
	if l.paused || l.seeking || l.hasPending {
		s.waitingAudio = false
		s.tailSince = time.Time{}
		if l.seeking || l.hasPending {
			s.onSeek()
			s.pacedDiag = false
		} else {
			s.resetPace()
		}
		if s.p.Playing() {
			s.p.Pause()
		}
		s.playAt = time.Time{}
		return
	}
	nearVideoEnd := l.vod && !l.loop && !vBuffering &&
		(vEnded || (vDur > splitEndMargin && v >= vDur-splitEndMargin))
	if s.waitForSound(v, now, nearVideoEnd, l.speed) {
		return
	}
	if vEnded && l.vod && !l.loop {
		if v != s.lastV {
			s.lastV, s.lastVAt = v, now
		}
		if s.tailSince.IsZero() {
			s.tailSince = now
		}
		if s.audioEnded || !s.p.Playing() {
			return
		}
		// Let split audio finish trailing dialogue at the user's speed instead
		// of pausing on the still last frame or seeking back to v (#398).
		if a := s.p.Position(); a != s.lastA {
			s.lastA, s.lastAAt = a, now
		}
		s.setSpeed(l.speed)
		return
	}
	s.tailSince = time.Time{}
	s.observe(v, l.speed, now)
	if rate, slower := s.effectiveRate(l.speed); slower {
		if !s.pacedDiag {
			s.pacedDiag = true
			VideoDiagf("split sound pace %.2fx (target %.2fx) at v=%v", rate, l.speed, v)
		}
	} else {
		s.pacedDiag = false
	}
	if now.Sub(s.lastVAt) > splitStall {
		if nearVideoEnd {
			if s.p.Playing() {
				if a := s.p.Position(); a != s.lastA {
					s.lastA, s.lastAAt = a, now
				}
				s.setSpeed(l.speed)
			}
			return
		}
		s.resetPace()
		if s.p.Playing() {
			s.p.Pause()
		}
		s.playAt = time.Time{}
		return
	}
	if !s.p.Playing() {
		// MF reports the seek target while still fetching it. Starting sound
		// there would play a burst of dialogue over a frozen picture (#475).
		if s.needResync && !l.seekSince.IsZero() && v == l.seekTarget && !vEnded {
			return
		}
		if s.audioEnded && l.vod && !l.loop {
			return
		}
		if s.mp4 != nil && s.mp4.ended.Load() && v >= s.p.Duration()-splitResync {
			return // the sound finished before the video looped
		}
		dec := s.decide(v, s.p.Position(), l.speed, false, false, nearVideoEnd)
		if dec.action == splitActionPause {
			return
		}
		sought := dec.action == splitActionSeek
		if sought {
			s.seek(v, now)
		}
		s.setSpeed(dec.speed)
		s.p.Play()
		s.playAt = now
		s.resumed.resume(now, v, s.p.Position(), l.speed, sought)
		return
	}
	if line := s.resumed.report(now, v, s.lastA); line != "" {
		log.Print(line)
	}
	sounds := now.Sub(s.lastAAt) < 100*time.Millisecond
	dec := s.decide(v, s.lastA, l.speed, true, sounds, nearVideoEnd)
	switch dec.action {
	case splitActionPause:
		VideoDiagf("split sound hold at %v waiting for video %v", s.p.Position(), v)
		s.p.Pause()
		s.playAt = time.Time{}
	case splitActionSeek:
		s.seek(v, now)
		s.setSpeed(dec.speed)
	default:
		s.setSpeed(dec.speed)
	}
}

// checkSound also runs while the picture is parked and audio drives the clock.
func (s *splitAudio) checkSound(now time.Time, nearEnd bool) (stood time.Duration, active bool) {
	if a := s.p.Position(); a != s.lastA {
		s.lastA, s.lastAAt = a, now
	}
	end := s.p.Duration()
	if s.native == "" || nearEnd || !s.p.Playing() || end > 0 && s.lastA >= end-time.Second {
		return 0, false
	}
	if s.playAt.IsZero() {
		s.playAt = now
	}
	stood = min(now.Sub(s.lastAAt), now.Sub(s.playAt), now.Sub(s.seekAt))
	if stood > splitMute {
		s.stalled = true
		log.Printf("split: the sound stood %v at %v: Media Foundation plays the stream's own", splitMute, s.lastA.Round(time.Second))
	}
	return stood, true
}

// When both clocks stop together, keep reading sound. Pausing it for the
// still picture would seek it forward on each video burst, moving Position
// and restarting the timeout even when no samples arrived (#522, #849).
func (s *splitAudio) waitForSound(v time.Duration, now time.Time, nearEnd bool, speed float64) bool {
	stood, active := s.checkSound(now, nearEnd)
	if s.stalled {
		return true
	}
	gap := v - s.lastA
	// Once sound moves again, let it catch up before resuming the picture.
	if s.waitingAudio && active && gap > splitLeadResume {
		return true
	}
	wait := active && stood > splitStall && gap >= -splitLeadResume
	if wait && !s.waitingAudio {
		s.resetPace()
		s.setSpeed(speed)
	} else if !wait && s.waitingAudio {
		s.lastV, s.lastVAt = v, now
	}
	s.waitingAudio = wait
	return wait
}

func (s *splitAudio) seek(v time.Duration, now time.Time) {
	VideoDiagf("split sound to %v from %v", v, s.p.Position())
	s.resumed.sought()
	s.audioEnded = false
	s.tailSince = time.Time{}
	s.p.Seek(v)
	s.seekAt = now
	s.lastA, s.lastAAt = s.p.Position(), time.Time{}
}

func (s *splitAudio) setSpeed(r float64) {
	if d := r - s.speed; d > 0.002 || d < -0.002 {
		s.p.SetSpeed(r)
		s.speed = r
	}
}

func (s *splitAudio) close() {
	if s.endOff != nil {
		s.endOff()
		s.endOff = nil
	}
	if s.p != nil {
		s.p.Close()
	}
	if s.restoredVP != nil {
		closeWindowsPlayer(s.restoredVP)
		s.restoredVP = nil
	}
}

// playsAs says for app.log how l plays: the sound with the picture, or
// apart from it, and where the sound is. Call it with l.mu held.
func (l *Live) playsAs() string {
	s := l.split
	if s == nil {
		return "the sound with the picture"
	}
	kind := "segment split"
	if s.mp4 != nil {
		kind = "MP4 split"
	}
	if s.p == nil {
		return kind + ", its sound not started"
	}
	return fmt.Sprintf("%s, the sound at %v", kind, s.p.Position().Round(time.Millisecond))
}

// failed tells the split sound stopped early or stalled during playback.
func (s *splitAudio) failed() bool {
	if s.stalled {
		return true
	}
	if s.mp4 != nil {
		return s.mp4.failed.Load() || s.mp4.proxy != nil && s.mp4.proxy.failed.Load()
	}
	return s.dec != nil && s.dec.failed.Load()
}

// openDASHSplit plays the picture of the DASH stream at base without its
// sound, and the sound, from audio.ts, through mygo/audio, which keeps its
// pitch at any speed (#223). It returns nil, closing what it opened, when
// either does not start: the muxed stream plays as before.
func openDASHSplit(original, base string, release func(), opts StreamOptions, p *dashPlan) *Live {
	dec := &splitDecoder{split: p, base: base + "audio.ts"}
	sound := make(chan error, 1)
	go func() { sound <- dec.prime() }()
	vp, err := openVideoURL(base + dashSplitVideo)
	if err != nil {
		VideoDiagf("DASH split video open: %v", err)
	}
	if serr := <-sound; serr != nil || err != nil {
		if serr != nil {
			VideoDiagf("DASH split audio: %v", serr)
		}
		dec.Close()
		if vp != nil {
			closeWindowsPlayer(vp)
		}
		return nil
	}
	l := newLive(vp, release, true, opts)
	l.split = &splitAudio{split: p, dec: dec, p: newAudioPlayer(dec, &l.boost), native: original}
	l.split.p.SetPreservesPitch(true)
	l.split.attachEnd(l)
	video.OnUnseen(vp, func() { l.onVideoUnseen(vp) })
	vp.SetVolume(l.volumeLocked()) // l is not shared yet
	return l
}

// restoreNative, from Sync, has Media Foundation play the stream's own
// sound and picture again once the split ones failed, and reports whether
// it handled this frame (either swapping in the restored player or waiting
// on an in-flight background open). Opening the native player runs off the
// UI thread so a slow or stalled upstream never freezes the window (#393).
func (l *Live) restoreNative(old *ui.VideoPlayer, oldErr error) bool {
	l.mu.Lock()
	s := l.split
	if l.closed || l.vp != old || s == nil {
		l.mu.Unlock()
		return false
	}
	if vp := s.restoredVP; vp != nil {
		oldPos := s.restorePos
		s.restoredVP = nil
		s.restoring = false
		return l.installRestoredNativeLocked(old, s, vp, oldPos)
	}
	if s.restoring || s.restoreErr != nil {
		l.mu.Unlock()
		return true
	}
	if s.native == "" || !s.failed() && audio.Err() == nil && oldErr == nil {
		l.mu.Unlock()
		return false
	}
	native := s.native
	route := l.diagRoute
	lastV := s.lastV
	parkedPos := time.Duration(-1)
	if s.parked && s.p != nil {
		parkedPos = s.p.Position()
	}
	if s.p != nil && s.p.Playing() {
		s.p.Pause()
	}
	s.restoring = true
	l.mu.Unlock()

	oldPos := parkedPos
	if oldPos < 0 {
		oldPos = old.Position()
		if oldPos <= 0 && oldErr != nil && lastV > 0 {
			oldPos = lastV
		}
	}

	l.mu.Lock()
	if l.closed || l.split != s || l.vp != old {
		s.restoring = false
		l.mu.Unlock()
		return false
	}
	s.restorePos = oldPos
	l.mu.Unlock()

	VideoDiagf("split sound failed, restoring native playback")
	playback.jobs.Go(func() { l.openRestoredNative(s, native, route) })
	return true
}

// openNativeVideoURL opens the fallback native stream; tests may wrap it to
// inject deterministic latency before delegating to openVideoURL.
var openNativeVideoURL = openVideoURL

func (l *Live) openRestoredNative(s *splitAudio, native string, route *proxyRoute) {
	l.mu.Lock()
	stale := l.closed || l.split != s
	l.mu.Unlock()
	if stale {
		return
	}
	if s.split != nil {
		s.split.restore() // before the player opens: its segments must have their sound
	}
	if s.mp4 != nil && s.mp4.proxy != nil {
		s.mp4.proxy.disable() // before openVideoURL: stream.mp4 must bypass the split cache
		if s.mp4.proxy.route != nil {
			route = s.mp4.proxy.route
		}
	}
	if route != nil {
		route.setPlayerURL(native)
	}
	vp, err := openNativeVideoURL(native)
	if err != nil {
		VideoDiagf("native playback: %v", err)
		l.mu.Lock()
		if !l.closed && l.split == s {
			s.restoreErr = err
			s.restoring = false
		}
		l.mu.Unlock()
		return
	}
	l.mu.Lock()
	if l.closed || l.split != s {
		l.mu.Unlock()
		closeWindowsPlayer(vp)
		return
	}
	s.restoredVP = vp
	l.mu.Unlock()
}

func (l *Live) installRestoredNativeLocked(old *ui.VideoPlayer, s *splitAudio, vp *ui.VideoPlayer, oldPos time.Duration) bool {
	if !l.hasPending {
		l.pendingSeek = oldPos
		if l.seeking {
			l.pendingSeek = l.seekTarget
		}
	}
	l.hasPending = l.pendingSeek > 0
	l.seeking = l.hasPending
	l.vp, l.split = vp, nil
	l.restored = true
	l.vpReady = false
	l.ratePending = !l.paused && l.speed != 1
	l.afterPins = append(l.afterPins, func() {
		closeWindowsPlayer(old)
		s.close()
	})
	loop, muted, paused, speed := l.loop, l.muted, l.paused, l.speed
	vol := l.volumeLocked()
	l.unlockPinned()
	defer l.unpin()
	vp.SetLoop(loop)
	vp.SetMuted(muted)
	vp.SetVolume(vol)
	if !paused {
		vp.SetRate(speed)
		vp.Play()
	}
	return true
}

// splitDecoder decodes audio.ts with Media Foundation, from the segment a
// position is in. It keeps what it decoded last, as the player decodes about
// a second ahead of what it plays: catching up with the picture, a seek
// lands in that, or a little ahead, without opening the stream again.
type splitDecoder struct {
	split splitSource
	base  string
	// failed: the sound stopped short of its end, which, for a stream
	// with a native one to go back to, ends the split (restoreNative).
	failed atomic.Bool

	mu      sync.Mutex
	dec     *AudioDecoder
	pos     int64     // the frame Read gives next, counted from the start
	decNext int64     // the frame dec decodes next
	hist    []float32 // the frames up to decNext, from histAt
	histAt  int64
	pending []float32 // of hist, the frames from pos, given before dec's
	buf     []float32
}

const (
	splitSkipMax = 15 * sampleRate // ahead of what is decoded, a seek decodes to it
	splitHistMax = 3 * sampleRate  // frames kept
)

func (d *splitDecoder) SampleRate() int { return sampleRate }
func (d *splitDecoder) Channels() int   { return 2 }
func (d *splitDecoder) Len() int64 {
	return int64(d.split.length().Seconds() * sampleRate)
}

// canSeekBuffered reports whether SetPosition(at) can reposition purely in
// memory without opening a new audio.ts HTTP stream. It uses TryLock so a
// caller on the UI thread (Live.Seek) never blocks behind an active Read (#475).
func (d *splitDecoder) canSeekBuffered(at time.Duration) bool {
	if d == nil || at < 0 || !d.mu.TryLock() {
		return false
	}
	defer d.mu.Unlock()
	if d.dec == nil {
		return false
	}
	frame := int64(at.Seconds() * sampleRate)
	// Leave a small margin below splitSkipMax so minor duration-to-frame
	// rounding differences in audio.Player.Seek never cross into openLocked.
	return frame >= d.histAt && frame <= d.decNext+splitSkipMax-sampleRate/10
}

func (d *splitDecoder) SetPosition(frame int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec != nil && frame >= d.histAt && frame <= d.decNext+splitSkipMax {
		d.pos = frame
		d.pending = nil
		if frame < d.decNext {
			d.pending = append([]float32(nil), d.hist[2*(frame-d.histAt):]...)
		}
		return nil
	}
	return d.openLocked(frame)
}

func (d *splitDecoder) openLocked(frame int64) error {
	if d.dec != nil {
		d.dec.Close()
		d.dec = nil
	}
	ensureMTAAnchor()
	at := time.Duration(frame) * time.Second / sampleRate
	i, start := d.split.locate(at)
	dec, err := openAudioDecoder(fmt.Sprintf("%s?from=%d", d.base, i))
	if err != nil {
		VideoDiagf("split audio open %d: %v", i, err)
		d.failed.Store(true)
		return err
	}
	d.dec = dec
	d.pos = frame
	// The sound may begin before the picture in the segment: what the
	// picture begins with is at at-start past where the sound does.
	d.decNext = frame - max(0, int64((at-start+d.split.leadOf(i)).Seconds()*sampleRate))
	d.hist, d.histAt, d.pending = d.hist[:0], d.decNext, nil
	return nil
}

// decode reads dec into dst, keeping what it read.
func (d *splitDecoder) decode(dst []float32) (int, error) {
	n, err := d.dec.Read(dst)
	d.hist = append(d.hist, dst[:n]...)
	d.decNext += int64(n / 2)
	if over := len(d.hist)/2 - splitHistMax; over > 0 {
		d.hist = append(d.hist[:0], d.hist[2*over:]...)
		d.histAt += int64(over)
	}
	if err != nil && (!errors.Is(err, io.EOF) || splitShortEOF(d.decNext, d.Len())) {
		d.failed.Store(true)
	}
	return n, err
}

// splitShortEOF reports whether an audio EOF arrived far enough before the
// container's declared length to indicate a truncated stream rather than a
// shorter audio track (e.g. a trailing video hold frame) (#398).
func splitShortEOF(got, total int64) bool {
	if total <= 0 {
		return false
	}
	tol := max(int64(sampleRate/4), min(int64(2*sampleRate), total/4))
	return got < total-tol
}

// prime decodes the sound's first frames, which tells it plays, and goes
// back to its start.
func (d *splitDecoder) prime() error {
	first := make([]float32, 2*1024)
	if n, err := d.Read(first); n == 0 {
		return fmt.Errorf("no first frames: %v", err)
	}
	return d.SetPosition(0)
}

func (d *splitDecoder) Read(samples []float32) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec == nil {
		if err := d.openLocked(d.pos); err != nil {
			return 0, err
		}
	}
	if len(d.pending) > 0 {
		n := copy(samples, d.pending)
		n -= n % 2
		d.pending = d.pending[n:]
		d.pos += int64(n / 2)
		return n, nil
	}
	for d.decNext < d.pos {
		if len(d.buf) < 4096 {
			d.buf = make([]float32, 4096)
		}
		if _, err := d.decode(d.buf[:min(int64(len(d.buf)), 2*(d.pos-d.decNext))]); err != nil {
			return 0, err
		}
	}
	n, err := d.decode(samples)
	d.pos += int64(n / 2)
	return n, err
}

func (d *splitDecoder) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec != nil {
		d.dec.Close()
		d.dec = nil
	}
	return nil
}
