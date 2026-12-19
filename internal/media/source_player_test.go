//go:build windows || (darwin && !ios) || (linux && !android)

package media

import (
	"errors"
	"image"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSourceReaderFallback(t *testing.T) {
	dash := func(codec string) StreamOptions {
		return StreamOptions{DASH: &DASHSource{Video: DASHTrack{Codecs: codec}}}
	}
	for _, tc := range []struct {
		name, route string
		opts        StreamOptions
		want        bool
	}{
		{"MP4", "stream.mp4", StreamOptions{}, true},
		{"DASH AVC", "stream.m3u8", dash("AVC1.640033"), true},
		{"DASH avc3", "stream.m3u8", dash("avc3.42E01E"), true},
		{"DASH unspecified", "stream.m3u8", dash(""), true},
		{"DASH HEVC", "stream.m3u8", dash("hvc1"), false},
		{"DASH AV1", "stream.m3u8", dash("av01"), false},
		{"HLS", "stream.m3u8", StreamOptions{}, false},
		{"FLV", "stream.flv", StreamOptions{}, false},
		{"SABR", "stream.mp4", StreamOptions{SABR: &SABRSource{}}, false},
		{"explicit", "stream.mp4", StreamOptions{SourceReader: true}, false},
		{"caller retries", "stream.mp4", StreamOptions{ManualReaderFallback: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if sourceReaderCandidate(true, tc.route, tc.opts) != tc.want || sourceReaderCandidate(false, tc.route, tc.opts) {
				t.Fatalf("want VOD fallback=%v, never live", tc.want)
			}
		})
	}
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{errors.New("video: Media Foundation could not play the video (error 4, 0xc00d5212)"), true},
		{errors.New("video: cannot open: 0XC00D36B4"), true},
		{errors.New("0xc00d52120"), false},
		{errors.New("0xc00d0035"), false},
		{nil, false},
	} {
		if sourceReaderRejection(tc.err) != tc.want {
			t.Errorf("%v: want rejection=%v", tc.err, tc.want)
		}
	}
	// #772: a system proxy kept Media Engine from the loopback proxy; the
	// Source Reader plays a file Go downloaded and opens no URL.
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{errors.New("video: Media Foundation could not play the video (error 4, 0xc00d0035)"), true},
		{errors.New("video: Media Foundation could not play the video (error 4, 0xc00d5212)"), true},
		{errors.New("0xc00d00350"), false},
		{errors.New("video: Media Foundation could not play the video (error 2, 0xc00d0005)"), false},
		{nil, false},
	} {
		if readerRecovers(tc.err) != tc.want {
			t.Errorf("%v: want reader retry=%v", tc.err, tc.want)
		}
	}
}

type sourceClip struct {
	i      int
	block  chan struct{}
	closed chan struct{}
}

func (d *sourceClip) Duration() time.Duration { return 3 * time.Second }
func (d *sourceClip) Next() (ui.VideoFrame, error) {
	if d.i == 3 {
		return ui.VideoFrame{}, io.EOF
	}
	if d.i > 0 && d.block != nil {
		<-d.block
	}
	d.i++
	return ui.VideoFrame{Image: image.NewRGBA(image.Rect(0, 0, 2, 2)), Duration: time.Second}, nil
}
func (d *sourceClip) Rewind() error { d.i = 0; return nil }
func (d *sourceClip) Seek(at time.Duration) (time.Duration, error) {
	d.i = min(2, int(at/time.Second))
	return time.Duration(d.i) * time.Second, nil
}
func (d *sourceClip) Close() error { close(d.closed); return nil }

func TestSourcePlayerControls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &sourceClip{closed: make(chan struct{})}
		p, err := NewSourcePlayer(d)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		tt := ui.NewTester(func(c *ui.Context) { p.Draw(c).Fill() }, 4, 4)
		tt.Frame()
		synctest.Wait()
		p.Pause()
		p.Seek(1500 * time.Millisecond)
		tt.Advance(3 * time.Second)
		if p.Playing() || p.Position() != 1500*time.Millisecond || p.Duration() != 3*time.Second {
			t.Fatalf("paused at %v of %v", p.Position(), p.Duration())
		}
		p.SetRate(2)
		p.Play()
		tt.Frame()
		synctest.Wait()
		tt.Advance(250 * time.Millisecond)
		if p.Position() != 2*time.Second || p.PictureCount() != 3 {
			t.Fatalf("after seek at 2x: %v, %d pictures", p.Position(), p.PictureCount())
		}
		synctest.Wait()
		tt.Advance(500 * time.Millisecond)
		if !p.Ended() || p.Playing() || p.Err() != nil {
			t.Fatalf("end: %v, %v", p.Position(), p.Err())
		}
		p.SetLoop(true)
		p.Play()
		tt.Frame()
		for range 3 {
			synctest.Wait()
			tt.Advance(500 * time.Millisecond)
		}
		if p.Ended() || !p.Playing() || p.Position() != 0 || p.PictureCount() != 7 {
			t.Fatalf("loop: %v, %d pictures, %v", p.Position(), p.PictureCount(), p.Err())
		}
	})
}

func TestSourcePlayerCloseDuringDecode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &sourceClip{closed: make(chan struct{}), block: make(chan struct{})}
		p, err := NewSourcePlayer(d)
		if err != nil {
			t.Fatal(err)
		}
		tt := ui.NewTester(func(c *ui.Context) { p.Draw(c).Fill() }, 4, 4)
		tt.Frame()
		synctest.Wait()
		p.Close()
		p.Close()
		synctest.Wait()
		select {
		case <-d.closed:
			t.Fatal("closed reader during Next")
		default:
		}
		close(d.block)
		synctest.Wait()
		select {
		case <-d.closed:
		default:
			t.Fatal("reader still open after Next returned")
		}
	})
}
