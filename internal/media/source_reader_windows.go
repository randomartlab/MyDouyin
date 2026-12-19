//go:build windows

package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

const sourceReaderMaxFile = 512 << 20

// Media Engine can reject a codec in SetSource or later in its error event.
// Keep the original request for that event, including headers and CENC keys.
func openWithReaderFallback(ctx context.Context, source, proxyURL string, release func(), vod bool, opts StreamOptions) (*Live, error) {
	l, err := openProxiedVideo(ctx, proxyURL, release, vod, opts)
	if !sourceReaderCandidate(vod, proxyURL, opts) {
		return l, err
	}
	open := func(ctx context.Context) (*Live, error) {
		log.Print("Media Engine could not play the video, trying Source Reader")
		return openSourceReaderStream(ctx, source, opts)
	}
	if err == nil {
		l.fallback = &readerFallback{open: open}
	} else if ctx.Err() == nil && readerRecovers(err) {
		return open(ctx)
	}
	return l, err
}

// Live.mu protects the handoff. Only Sync replaces a player, so a query
// such as Frame cannot close the engine the view is about to draw.
type readerFallback struct {
	open   func(context.Context) (*Live, error)
	cancel context.CancelFunc
	ready  *Live
	err    error
}

func (r *readerFallback) close() {
	if r.cancel != nil {
		r.cancel()
	}
	if r.ready != nil {
		r.ready.Close()
	}
}

func (l *Live) retryReader(old *ui.VideoPlayer, cause error) bool {
	if !readerRecovers(cause) {
		return false
	}
	l.mu.Lock()
	r := l.fallback
	if l.closed || l.vp != old || r == nil {
		l.mu.Unlock()
		return false
	}
	if r.cancel == nil {
		// Sync logs a failure only when nothing retries it.
		if route := l.diagRoute; route != nil {
			l.diagRoute = nil
			defer route.logMFPlaybackFailure(cause.Error()) // after l.mu
		}
		// The opening context expires as soon as OpenVideo returns. Live.Close
		// owns this operation, including shutdown while the download runs.
		ctx, cancel := context.WithCancel(context.Background())
		r.cancel = cancel
		if l.split != nil && l.split.p != nil {
			l.split.p.Pause()
		}
		playback.jobs.Go(func() {
			defer cancel()
			reader, err := r.open(ctx)
			l.mu.Lock()
			if l.fallback == r {
				r.ready, r.err = reader, err
				l.mu.Unlock()
				return
			}
			l.mu.Unlock()
			if reader != nil {
				reader.Close()
			}
		})
	}
	reader := r.ready
	if reader == nil {
		l.mu.Unlock()
		return true
	}
	// Transfer the two decoders together. Keep the original proxy alive
	// for subtitle consumers that already hold its URL.
	vp, split := reader.vp, l.split
	l.vp, l.split, l.fallback = vp, reader.split, nil
	reader.vp, reader.split = nil, nil
	l.afterPins = append(l.afterPins, func() {
		closeWindowsPlayer(old)
		if split != nil {
			split.close()
		}
		reader.Close()
	})
	if l.seeking && !l.hasPending {
		l.pendingSeek, l.hasPending = l.seekTarget, true
	}
	l.vpReady, l.ratePending = true, false
	loop, muted, paused, speed := l.loop, l.muted, l.paused, l.speed
	vol := l.volumeLocked()
	l.mu.Unlock()
	vp.SetLoop(loop)
	vp.SetMuted(muted)
	vp.SetVolume(vol)
	vp.SetRate(speed)
	if !paused {
		vp.Play()
	}
	return true
}

func openSourceReaderStream(ctx context.Context, source string, opts StreamOptions) (*Live, error) {
	opts.SourceReader = true
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	proxyURL, release, err := localProxy.registerOptions(ctx, source, opts, true)
	if err != nil {
		return nil, err
	}
	defer release()
	file, err := os.CreateTemp("", "mydouyin-source-reader-*.mp4")
	if err != nil {
		return nil, err
	}
	path := file.Name()
	route := localProxy.routeOf(proxyURL)
	kind := "MP4"
	start := time.Now()
	switch {
	case route != nil && route.dash != nil:
		kind = "DASH"
		err = writeSourceReaderDASH(ctx, file, route.dash)
	case strings.HasSuffix(proxyURL, ".mp4"):
		err = copySourceReaderMP4(ctx, file, proxyURL)
	default:
		err = errors.New("media: Source Reader fallback requires MP4 or DASH")
	}
	var size int64
	if info, statErr := file.Stat(); statErr == nil {
		size = info.Size()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	log.Printf("Source Reader: wrote %s %d bytes in %v (error=%v)", kind, size, time.Since(start).Round(time.Millisecond), err)
	var live *Live
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		runInMTA(func() { live, err = openSourceReaderFile(path, opts) })
	}
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		live.Close()
		return nil, err
	}
	return live, nil
}

func copySourceReaderMP4(ctx context.Context, dst io.Writer, proxyURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, proxyURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("media: Source Reader download returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > sourceReaderMaxFile {
		return errors.New("media: Source Reader file exceeds 512 MiB")
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, sourceReaderMaxFile+1))
	if n > sourceReaderMaxFile {
		return errors.New("media: Source Reader file exceeds 512 MiB")
	}
	return err
}

func writeSourceReaderDASH(ctx context.Context, dst io.Writer, p *dashPlan) error {
	v := p.video
	var aInit []byte
	var aMeta *InitTrackMeta
	if p.audio != nil {
		aInit, aMeta = p.audio.initBytes, p.audio.meta
	}
	dur := time.Duration(float64(v.cumDur[len(v.cumDur)-1]) / float64(v.sidx.Timescale) * float64(time.Second))
	init, err := buildDASHMuxedInit(v.initBytes, v.meta, aInit, aMeta, v.track.Width, v.track.Height, dur)
	if err != nil {
		return err
	}
	if _, err := dst.Write(init); err != nil {
		return err
	}
	total := len(init)
	for i := range v.sidx.Refs {
		if err := ctx.Err(); err != nil {
			return err
		}
		videoSamples, audioSamples, err := p.loadSegmentSamples(ctx, i, true)
		if err != nil {
			return err
		}
		fragment, err := muxDASHSegmentToFMP4(uint32(i+1), v.meta, videoSamples, aMeta, audioSamples)
		if err != nil {
			return err
		}
		total += len(fragment)
		if total > sourceReaderMaxFile {
			return errors.New("media: Source Reader file exceeds 512 MiB")
		}
		if _, err := dst.Write(fragment); err != nil {
			return err
		}
	}
	return nil
}

// Subtitle readers receive only the path, and may outlive the player.
var sourceFiles = struct {
	sync.Mutex
	refs map[string]int
}{refs: make(map[string]int)}

func retainSubtitleSource(path string) bool {
	sourceFiles.Lock()
	defer sourceFiles.Unlock()
	if sourceFiles.refs[path] == 0 {
		return false
	}
	sourceFiles.refs[path]++
	return true
}

func releaseSourceFile(path string) {
	sourceFiles.Lock()
	defer sourceFiles.Unlock()
	sourceFiles.refs[path]--
	if sourceFiles.refs[path] != 0 {
		return
	}
	delete(sourceFiles.refs, path)
	if err := os.Remove(path); err != nil {
		VideoDiagf("remove Source Reader file: %v", err)
	}
}

func openSourceReaderFile(path string, opts StreamOptions) (*Live, error) {
	start := time.Now()
	f, err := Open(path)
	if err != nil {
		return nil, err
	}
	log.Printf("Source Reader: file %dx%d %.0f fps, %v, audio=%v", f.W, f.H, f.fps, f.Duration.Round(time.Millisecond), f.hasAudio)
	dec, err := f.Video()
	if err != nil {
		return nil, err
	}
	var sound *mp4Sound
	if f.hasAudio {
		a, err := f.Audio()
		if err != nil {
			dec.Close()
			return nil, err
		}
		first := make([]float32, a.Channels())
		n, err := a.Read(first)
		if err != nil || n == 0 {
			a.Close()
			dec.Close()
			return nil, fmt.Errorf("media: Source Reader could not decode the audio track (samples=%d, error=%v)", n, err)
		}
		sound = &mp4Sound{AudioDecoder: a, first: first[:n]}
	}
	vp, err := NewSourcePlayer(dec)
	if sourceReaderRejection(err) {
		// Keep the native HRESULT for codec repair if the file isn't a
		// supported HEVC track or software decoding also rejects it.
		soft, fallbackErr := openHEVCMP4(path)
		if fallbackErr == nil {
			dec.soft = soft
			vp, fallbackErr = NewSourcePlayer(dec)
			if fallbackErr == nil {
				vp.stream = func(stop <-chan struct{}, frames chan<- sourceFrame) {
					dec.mu.Lock()
					defer dec.mu.Unlock()
					if !dec.closed {
						soft.stream(stop, frames)
					}
				}
				log.Print("Source Reader: using built-in HEVC decoder")
				err = nil
			}
		}
		if fallbackErr != nil {
			VideoDiagf("software HEVC fallback: %v", fallbackErr)
		}
	}
	if err != nil {
		dec.Close()
		if sound != nil {
			sound.Close()
		}
		return nil, err
	}
	w, h := vp.Size()
	log.Printf("Source Reader: first picture %dx%d after %v", w, h, time.Since(start).Round(time.Millisecond))
	vp.Pause()
	vp.SetMuted(true)
	sourceFiles.Lock()
	sourceFiles.refs[path] = 1
	if sound != nil {
		sourceFiles.refs[path]++
	}
	sourceFiles.Unlock()
	finish := dec.onClose
	dec.onClose = func() {
		releaseSourceFile(path)
		finish()
	}
	live := newLive(vp, nil, true, opts)
	live.subtitleInput.url = path
	if sound != nil {
		sound.onClose = func() { releaseSourceFile(path) }
		live.split = &splitAudio{mp4: sound, p: newAudioPlayer(sound, &live.boost)}
		live.split.p.SetPreservesPitch(true)
		vp.SetVolume(live.volumeLocked()) // live is not shared yet
	}
	return live, nil
}
