//go:build windows || (darwin && !ios) || (linux && !android && !mydouyin_web)

package media

import (
	"image"
	"io"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// SourcePlayer presents user-selected video independently of the desktop's
// animation preference. The embedded player keeps the usual controls and
// supports callers that draw Live.Player directly with ui.Video. Only one
// view drives the decoder, either Draw or ui.Video.
type SourcePlayer struct {
	*ui.VideoPlayer
	dec                  *sourceFrames
	bitmap               *ui.Bitmap
	stream               func(<-chan struct{}, chan<- sourceFrame)
	frames               chan sourceFrame
	stop, done           chan struct{}
	last                 time.Time
	pos, end             time.Duration
	pictures             uint64
	drawn, ended, closed bool
	err                  error
}

type sourceFrame struct {
	ui.VideoFrame
	err error
}

// Source Reader returns a new RGBA buffer per sample. Retain the first and
// seek pictures mygo reads synchronously so Draw need not decode them twice.
type sourceFrames struct {
	ui.VideoSeeker
	current ui.VideoFrame
	at      time.Duration
	done    <-chan struct{}
}

func (d *sourceFrames) Seek(at time.Duration) (time.Duration, error) {
	start, err := d.VideoSeeker.Seek(at)
	d.at = start
	return start, err
}

func (d *sourceFrames) Next() (ui.VideoFrame, error) {
	f, err := d.VideoSeeker.Next()
	d.current = f
	return f, err
}

func (d *sourceFrames) Duration() time.Duration {
	if v, ok := d.VideoSeeker.(interface{ Duration() time.Duration }); ok {
		return v.Duration()
	}
	return 0
}

func (d *sourceFrames) Close() error {
	if d.done != nil {
		<-d.done
	}
	if v, ok := d.VideoSeeker.(io.Closer); ok {
		return v.Close()
	}
	return nil
}

// NewSourcePlayer decodes the first picture immediately. The decoder must
// supply independent images, as Windows' VideoDecoder does.
func NewSourcePlayer(dec ui.VideoSeeker) (*SourcePlayer, error) {
	d := &sourceFrames{VideoSeeker: dec}
	vp, err := ui.NewVideoPlayer(d)
	if err != nil {
		return nil, err
	}
	return &SourcePlayer{VideoPlayer: vp, dec: d, bitmap: ui.NewBitmap(d.current.Image), pictures: 1, end: d.current.Duration}, nil
}

func (p *SourcePlayer) start() {
	// One queued frame and one in Next. Neither the reader nor a full
	// channel can block a draw or keep a closed player alive.
	frames := make(chan sourceFrame, 1)
	stop, done := make(chan struct{}), make(chan struct{})
	p.frames, p.stop, p.done = frames, stop, done
	dec := p.dec.VideoSeeker
	go func() {
		defer close(done)
		if p.stream != nil {
			p.stream(stop, frames)
			return
		}
		for {
			select {
			case <-stop:
				return
			default:
			}
			f, err := dec.Next()
			select {
			case <-stop:
				return
			case frames <- sourceFrame{f, err}:
			}
			if err != nil {
				return
			}
		}
	}()
}

// The standalone drama preview draws Live.Player directly. Until Draw
// takes over, its mygo clock and errors are authoritative.
func (p *SourcePlayer) Position() time.Duration {
	if !p.drawn {
		return p.VideoPlayer.Position()
	}
	return min(p.pos, p.end)
}

func (p *SourcePlayer) PictureCount() uint64 {
	if !p.drawn {
		return p.VideoPlayer.PictureCount()
	}
	return p.pictures
}

func (p *SourcePlayer) Ended() bool {
	if !p.drawn {
		return p.VideoPlayer.Ended()
	}
	return p.ended && p.err == nil && !p.closed
}

func (p *SourcePlayer) Err() error {
	if !p.drawn {
		return p.VideoPlayer.Err()
	}
	return p.err
}

func (p *SourcePlayer) Playing() bool   { return !p.ended && !p.closed && p.VideoPlayer.Playing() }
func (p *SourcePlayer) Buffering() bool { return p.Playing() && p.pos >= p.end }

func (p *SourcePlayer) Pause() {
	p.last = time.Time{}
	p.VideoPlayer.Pause()
}

func (p *SourcePlayer) Play() {
	if p.ended && !p.closed {
		p.Seek(0)
	}
	p.VideoPlayer.Play()
}

func (p *SourcePlayer) Seek(at time.Duration) {
	if p.closed {
		return
	}
	if p.stop != nil {
		close(p.stop)
		<-p.done
		p.stop, p.frames, p.done = nil, nil, nil
	}
	p.last = time.Time{}
	p.VideoPlayer.Seek(at)
	p.err, p.ended = p.VideoPlayer.Err(), p.VideoPlayer.Ended()
	if p.err == nil {
		p.pos = p.VideoPlayer.Position()
		p.end = p.dec.at + p.dec.current.Duration
		p.bitmap.Update(p.dec.current.Image)
		p.pictures++
	}
}

func (p *SourcePlayer) Close() {
	if p.closed {
		return
	}
	p.closed = true
	if p.stop != nil {
		close(p.stop)
		p.dec.done = p.done
	}
	p.VideoPlayer.Close()
}

// CurrentImage borrows the presented Source Reader frame on the UI thread.
func (p *SourcePlayer) CurrentImage() *image.RGBA {
	img, _ := p.dec.current.Image.(*image.RGBA)
	return img
}

// Draw advances at most to the last decoded sample. A stalled reader must
// leave Position still so the audio synchronizer and watchdog see the stall.
func (p *SourcePlayer) Draw(c *ui.Context) ui.Element {
	p.drawn = true
	if p.Playing() {
		now := c.Now()
		if !p.last.IsZero() {
			p.pos += time.Duration(float64(max(0, now.Sub(p.last))) * p.Rate())
		}
		p.last = now
		if p.frames == nil {
			p.start()
		}
		var due ui.VideoFrame
		for p.pos >= p.end {
			select {
			case f := <-p.frames:
				if f.err != nil {
					if f.err == io.EOF && p.Loop() {
						due = ui.VideoFrame{}
						p.Seek(0)
						p.last = now
						if p.Playing() {
							p.start()
						}
					} else {
						p.ended = true
						if f.err != io.EOF {
							p.err = f.err
						}
					}
					break
				}
				due = f.VideoFrame
				p.end += f.Duration
				continue
			default:
				p.pos = p.end
			}
			break
		}
		if due.Image != nil {
			p.dec.current = due
			p.bitmap.Update(due.Image)
			p.pictures++
		}
		if p.Playing() {
			c.After(max(time.Second/120, time.Duration(float64(p.end-p.pos)/p.Rate())))
		}
	}
	return ui.Image(c, p.bitmap)
}

func sourceReaderCandidate(vod bool, proxyURL string, opts StreamOptions) bool {
	if !vod || opts.SourceReader || opts.ManualReaderFallback || opts.SABR != nil {
		return false
	}
	if opts.DASH == nil {
		return strings.HasSuffix(proxyURL, ".mp4")
	}
	codec := strings.ToLower(strings.TrimSpace(opts.DASH.Video.Codecs))
	return codec == "" || strings.HasPrefix(codec, "avc1") || strings.HasPrefix(codec, "avc3")
}

// sourceReaderRejection reports a codec Media Foundation rejected.
func sourceReaderRejection(err error) bool {
	return hasHRESULT(err, "0xc00d5212", "0xc00d36b4")
}

// readerRecovers reports a Media Engine failure the Source Reader recovers
// from by playing a file Go downloaded, which opens no URL: a rejected codec,
// or a loopback proxy Media Foundation's network source never reached
// (0xc00d0035, NS_E_SERVER_NOT_FOUND), as behind a system proxy that the
// engine's no-proxy locator does not keep it from (#258, #772).
func readerRecovers(err error) bool {
	return sourceReaderRejection(err) || hasHRESULT(err, "0xc00d0035")
}

func hasHRESULT(err error, codes ...string) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, code := range codes {
		if _, rest, ok := strings.Cut(msg, code); ok && (rest == "" || !strings.ContainsRune("0123456789abcdef", rune(rest[0]))) {
			return true
		}
	}
	return false
}
