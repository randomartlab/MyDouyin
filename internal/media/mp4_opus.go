//go:build !ios && !android

package media

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sync"

	"github.com/darui3018823/opus"
	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/audio/mp4"
)

// Fanqie's official AI reading is Opus in MP4 (#984). Media Foundation reads
// the track but Windows has no Opus decoder, so its Source Reader fails with
// MF_E_TOPO_CODEC_NOT_FOUND; mygo's MP4 reader with this codec decodes it.
func init() { mp4.RegisterCodec("Opus", newMP4Opus) }

// mp4Opus decodes the packets of an Opus track (RFC 7845's single stream,
// as ISO/IEC 23003-5 boxes it) to stereo at 48 kHz.
type mp4Opus struct {
	dec      *opus.Decoder
	channels int
	gain     float32
}

// newMP4Opus opens the codec of a track from the boxes within its sample
// entry, of which dOps configures it.
func newMP4Opus(config []byte) (mp4.Codec, error) {
	ops := mp4ChildBox(config, "dOps")
	// Version, OutputChannelCount, PreSkip, InputSampleRate, OutputGain,
	// ChannelMappingFamily.
	if len(ops) < 11 {
		return nil, errors.New("mp4: no Opus configuration")
	}
	channels, family := int(ops[1]), ops[10]
	if family != 0 || channels < 1 || channels > 2 {
		return nil, fmt.Errorf("mp4: Opus of %d channels in mapping family %d", channels, family)
	}
	dec, err := opus.NewDecoder(48000, channels)
	if err != nil {
		return nil, err
	}
	gainDB := float64(int16(binary.BigEndian.Uint16(ops[8:]))) / 256 // Q7.8 dB
	return &mp4Opus{dec: dec, channels: channels, gain: float32(math.Pow(10, gainDB/20))}, nil
}

// mp4ChildBox returns the body of the first box of type typ in b, a run of
// boxes, or nil.
func mp4ChildBox(b []byte, typ string) []byte {
	for len(b) >= 8 {
		n := int(binary.BigEndian.Uint32(b))
		if n < 8 || n > len(b) {
			return nil
		}
		if string(b[4:8]) == typ {
			return b[8:n]
		}
		b = b[n:]
	}
	return nil
}

func (c *mp4Opus) SampleRate() int { return 48000 }

// Preroll is 80 ms of 20 ms packets, which RFC 7845 asks to decode before
// the frame sought to.
func (c *mp4Opus) Preroll() int { return 4 }

// PacketFrames is 0: an Opus packet lasts 2.5 to 120 ms.
func (c *mp4Opus) PacketFrames() int { return 0 }

func (c *mp4Opus) Reset() { _ = c.dec.Reset() }

func (c *mp4Opus) Decode(dst []float32, packet []byte) ([]float32, error) {
	pcm, err := c.dec.DecodeFloat32(packet)
	if err != nil {
		return dst, err
	}
	for i := 0; i+c.channels <= len(pcm); i += c.channels {
		l := pcm[i] * c.gain
		r := l
		if c.channels == 2 {
			r = pcm[i+1] * c.gain
		}
		dst = append(dst, l, r)
	}
	return dst, nil
}

// mp4Audio decodes the sound of an MP4 file at a URL in Go, reading it by
// ranges as it plays.
type mp4Audio struct {
	audio.Decoder
	r *httpRangeReader
}

// openMP4Audio opens the first sound track of the MP4 file at rawURL, which
// must serve byte ranges, as the loopback proxy does.
func openMP4Audio(client *http.Client, rawURL string) (*mp4Audio, error) {
	r, err := openHTTPRange(client, rawURL)
	if err != nil {
		return nil, err
	}
	dec, err := mp4.NewDecoder(r)
	if err != nil {
		r.Close()
		return nil, err
	}
	return &mp4Audio{Decoder: dec, r: r}, nil
}

// Close stops the reads of the file, the one in flight too.
func (a *mp4Audio) Close() error {
	a.r.Close()
	return nil
}

// httpRangeBlock is how much one request reads ahead: about 40 s of
// Fanqie's 50 kbps Opus.
const httpRangeBlock = 256 << 10

// httpRangeReader reads a file over HTTP by ranges, a block at a time.
type httpRangeReader struct {
	client *http.Client
	url    string
	size   int64
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	pos      int64 // for Read and Seek
	block    []byte
	blockOff int64
}

// openHTTPRange reads the first block of the file at rawURL, and its size
// from the response.
func openHTTPRange(client *http.Client, rawURL string) (*httpRangeReader, error) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &httpRangeReader{client: client, url: rawURL, ctx: ctx, cancel: cancel, size: -1}
	if err := r.fill(0, httpRangeBlock); err != nil {
		cancel()
		return nil, err
	}
	return r, nil
}

// fetch reads n bytes at off into dst, setting the size from the response
// when it is not known.
func (r *httpRangeReader) fetch(dst []byte, off int64) (int, error) {
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+int64(len(dst))-1))
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := r.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return 0, fmt.Errorf("media: range %d+%d: HTTP %d", off, len(dst), resp.StatusCode)
	}
	start, end, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
	if !ok || start != off || end-start >= int64(len(dst)) || end >= total {
		return 0, fmt.Errorf("media: range %d+%d: Content-Range %q", off, len(dst), resp.Header.Get("Content-Range"))
	}
	if r.size < 0 {
		r.size = total
	}
	return io.ReadFull(resp.Body, dst[:end-start+1])
}

// fill makes the block the n bytes at off, or as many as the file has.
func (r *httpRangeReader) fill(off int64, n int) error {
	if r.size >= 0 {
		n = int(min(int64(n), r.size-off))
	}
	if cap(r.block) < n {
		r.block = make([]byte, n)
	}
	got, err := r.fetch(r.block[:n], off)
	r.block, r.blockOff = r.block[:got], off
	return err
}

func (r *httpRangeReader) ReadAt(p []byte, off int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for n < len(p) {
		at := off + int64(n)
		if at >= r.size {
			return n, io.EOF
		}
		if at < r.blockOff || at >= r.blockOff+int64(len(r.block)) {
			if rest := len(p) - n; rest > httpRangeBlock {
				// More than a block, as the movie header: read it straight.
				rest = int(min(int64(rest), r.size-at))
				got, err := r.fetch(p[n:n+rest], at)
				n += got
				if err != nil {
					return n, err
				}
				continue
			}
			if err := r.fill(at, httpRangeBlock); err != nil {
				return n, err
			}
		}
		n += copy(p[n:], r.block[at-r.blockOff:])
	}
	return n, nil
}

func (r *httpRangeReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	pos := r.pos
	r.mu.Unlock()
	n, err := r.ReadAt(p, pos)
	r.mu.Lock()
	r.pos = pos + int64(n)
	r.mu.Unlock()
	return n, err
}

func (r *httpRangeReader) Seek(offset int64, whence int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.pos
	case io.SeekEnd:
		offset += r.size
	default:
		return 0, errors.New("media: bad whence")
	}
	if offset < 0 {
		return 0, errors.New("media: seek before the start")
	}
	r.pos = offset
	return offset, nil
}

// Close cancels the reads, the one in flight too; later ones fail.
func (r *httpRangeReader) Close() { r.cancel() }
