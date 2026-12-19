//go:build windows || (darwin && !ios) || (linux && !android && !mydouyin_web)

package media

import (
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/gen2brain/h265/hevc"
)

// hevcMP4 reads the clear, fast-start file already downloaded for Source
// Reader. Audio still runs through the regular split player. Hongguo's
// constant-rate tracks have one picture per sample, reordered by the decoder.
type hevcMP4 struct {
	file                  *os.File
	meta                  InitTrackMeta
	samples               []sampleLoc
	keys                  []int
	step                  time.Duration
	dec                   hevc.Decoder
	pending               []*hevc.Picture
	input, output, target int
	buf                   []byte
}

var errHEVCTrack = errors.New("media: unsupported HEVC MP4 track")

func openHEVCMP4(path string) (*hevcMP4, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	d := &hevcMP4{file: f}
	if err := d.index(); err != nil {
		f.Close()
		return nil, err
	}
	d.dec.FrameSizeLimit(2048 * 1152)
	d.dec.Threads(4)
	if _, err := d.Seek(0); err != nil {
		f.Close()
		return nil, err
	}
	return d, nil
}

func (d *hevcMP4) index() error {
	stat, err := d.file.Stat()
	if err != nil {
		return err
	}
	total := uint64(stat.Size())
	// The preflight parser expects the prefix through the first moov header.
	prefix := make([]byte, min(total, 4096))
	if _, err := io.ReadFull(d.file, prefix); err != nil {
		return err
	}
	moov, head := mp4ProgressiveMoov(prefix, total, d.file, mp4SplitMaxHead)
	tracks, err := parseBoxes(moov.payload(head, 0), moov.payloadOffset())
	if err != nil {
		return err
	}
	for _, track := range tracks {
		if track.typ != fourCC("trak") {
			continue
		}
		mdia := mp4Child(head, track, fourCC("mdia"))
		hdlr := mp4Child(head, mdia, fourCC("hdlr")).payload(head, 0)
		if len(hdlr) < 12 || string(hdlr[8:12]) != "vide" {
			continue
		}
		mdhd := mp4Child(head, mdia, fourCC("mdhd")).payload(head, 0)
		stbl := mp4Child(head, mp4Child(head, mdia, fourCC("minf")), fourCC("stbl"))
		box := func(name string) []byte { return mp4Child(head, stbl, fourCC(name)).payload(head, 0) }
		if parseInitStsd(box("stsd"), &d.meta) != nil || d.meta.Codec != "hevc" {
			return errHEVCTrack
		}
		be := binary.BigEndian.Uint32
		stsz, stts := box("stsz"), box("stts")
		if len(stsz) < 12 || be(stsz[8:]) > 1<<20 || len(stts) != 16 || be(stts[4:]) != 1 || be(stts[8:]) != be(stsz[8:]) {
			return errHEVCTrack
		}
		if len(mdhd) < 16 || mdhd[0] != 0 || be(mdhd[12:]) == 0 {
			return errHEVCTrack
		}
		d.step = time.Second * time.Duration(be(stts[12:])) / time.Duration(be(mdhd[12:]))
		if d.step < time.Second/120 || d.step > time.Second {
			return errHEVCTrack
		}
		sizes, err := parseStsz(stsz)
		if err != nil {
			return err
		}
		chunks, err := parseStco(box("stco"))
		if err != nil {
			return err
		}
		mapping, err := parseStsc(box("stsc"))
		if err != nil {
			return err
		}
		d.samples, _ = buildProgressiveSamples(sizes, chunks, mapping)
		if len(d.samples) == 0 || len(d.samples) != len(sizes) {
			return errHEVCTrack
		}
		for _, s := range d.samples {
			if s.descIdx != 1 || s.size == 0 || s.size > 16<<20 || s.offset+s.size > total {
				return errHEVCTrack
			}
		}
		stss := box("stss")
		if len(stss) < 12 || uint64(be(stss[4:]))*4 != uint64(len(stss)-8) || be(stss[8:]) != 1 {
			return errHEVCTrack
		}
		for i := 8; i < len(stss); i += 4 {
			k := int(be(stss[i:])) - 1
			if k < 0 || k >= len(sizes) || len(d.keys) > 0 && k <= d.keys[len(d.keys)-1] {
				return errHEVCTrack
			}
			d.keys = append(d.keys, k)
		}
		return nil
	}
	return errHEVCTrack
}

func (d *hevcMP4) Seek(at time.Duration) (time.Duration, error) {
	d.target = int(min(max(0, at)/d.step, time.Duration(len(d.samples)-1)))
	key := 0
	for _, k := range d.keys {
		if k > d.target {
			break
		}
		key = k
	}
	d.input, d.output = key, key
	d.pending = nil
	d.dec.Reset()
	for _, set := range [][][]byte{d.meta.VPS, d.meta.SPS, d.meta.PPS} {
		for _, raw := range set {
			if err := d.decode(raw); err != nil {
				return 0, err
			}
		}
	}
	return time.Duration(d.target) * d.step, nil
}

func (d *hevcMP4) decode(raw []byte) error {
	nal, ok := hevc.ParseNAL(raw)
	if !ok {
		return errHEVCTrack
	}
	pics, err := d.dec.DecodeNAL(nal)
	d.pending = append(d.pending, pics...)
	return err
}

func (d *hevcMP4) readSample() error {
	if d.input == len(d.samples) {
		d.pending = d.dec.Flush()
		d.input++
		return nil
	}
	if d.input > len(d.samples) {
		return io.EOF
	}
	s := d.samples[d.input]
	d.input++
	if cap(d.buf) < int(s.size) {
		d.buf = make([]byte, s.size)
	}
	b := d.buf[:s.size]
	if _, err := d.file.ReadAt(b, int64(s.offset)); err != nil {
		return err
	}
	for len(b) > 0 {
		n := d.meta.NALLengthSize
		if len(b) < n {
			return errHEVCTrack
		}
		var size uint64
		for _, v := range b[:n] {
			size = size<<8 | uint64(v)
		}
		b = b[n:]
		if size == 0 || size > uint64(len(b)) {
			return errHEVCTrack
		}
		if err := d.decode(b[:size]); err != nil {
			return err
		}
		b = b[size:]
	}
	return nil
}

func (d *hevcMP4) Next() (ui.VideoFrame, error) {
	p, err := d.nextPicture()
	if err != nil {
		return ui.VideoFrame{}, err
	}
	defer p.Release()
	return ui.VideoFrame{Image: hevcRGBA(p), Duration: d.step}, nil
}

// Bursts of expensive pictures around scene changes can exhaust a second
// of video. Queue the decoded 4:2:0 planes (about 107 MiB at 1080p), and
// convert in display order. Only the decoder goroutine touches its pool.
func (d *hevcMP4) stream(stop <-chan struct{}, frames chan<- sourceFrame) {
	const ahead = 36
	pictures := make(chan *hevc.Picture, ahead)
	recycle := make(chan *hevc.Picture, ahead+1)
	var wg sync.WaitGroup
	var err error
	wg.Go(func() {
		defer close(pictures)
		for {
			select {
			case <-stop:
				return
			default:
			}
			for len(recycle) > 0 {
				(<-recycle).Release()
			}
			p, e := d.nextPicture()
			if e != nil {
				err = e
				return
			}
			select {
			case <-stop:
				return
			case pictures <- p:
			}
		}
	})
	defer wg.Wait()
	for p := range pictures {
		f := ui.VideoFrame{Image: hevcRGBA(p), Duration: d.step}
		// Recycling is optional. Never wait for a decoder that has exited.
		select {
		case recycle <- p:
		default:
		}
		select {
		case <-stop:
			return
		case frames <- sourceFrame{VideoFrame: f}:
		}
	}
	select {
	case <-stop:
	case frames <- sourceFrame{err: err}:
	}
}

func (d *hevcMP4) nextPicture() (*hevc.Picture, error) {
	for {
		for len(d.pending) == 0 {
			if err := d.readSample(); err != nil {
				return nil, err
			}
		}
		p := d.pending[0]
		d.pending = d.pending[1:]
		d.output++
		if d.output <= d.target {
			p.Release()
			continue
		}
		if p.Corrupt || p.ChromaFormat != 1 || p.BitDepth != 8 || p.BitDepthC != 8 || p.FullRange {
			p.Release()
			return nil, errHEVCTrack
		}
		return p, nil
	}
}

// BT.709 studio range. image.YCbCr's conversion assumes full-range JPEG.
func hevcRGBA(p *hevc.Picture) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, p.CropW, p.CropH))
	clip := func(v int) uint8 { return uint8(max(0, min(255, (v+128)>>8))) }
	rows := func(start, end int) {
		for y := start; y < end; y++ {
			y0 := (y+p.CropY)*p.StrideY + p.CropX
			c0 := (y + p.CropY) / 2 * p.StrideC
			row := img.Pix[y*img.Stride:]
			for x := 0; x < p.CropW; x++ {
				c := c0 + (x+p.CropX)/2
				l, u, v := 298*(int(p.Y[y0+x])-16), int(p.Cb[c])-128, int(p.Cr[c])-128
				row[4*x+3] = 255
				row[4*x] = clip(l + 459*v)
				row[4*x+1] = clip(l - 55*u - 136*v)
				row[4*x+2] = clip(l + 541*u)
			}
		}
	}
	if p.CropW*p.CropH < 640*480 {
		rows(0, p.CropH)
	} else {
		var wg sync.WaitGroup
		for i := range 3 {
			wg.Go(func() { rows(i*p.CropH/4, (i+1)*p.CropH/4) })
		}
		rows(3*p.CropH/4, p.CropH)
		wg.Wait()
	}
	return img
}
