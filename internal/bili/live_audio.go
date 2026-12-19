package bili

import (
	"encoding/binary"
	"errors"
	"io"
	"net/http"
)

// LiveAudioClient presents Bilibili's audio-only FLV as streaming AAC to the
// media proxy. Its regular FLV remuxer requires a video keyframe to start.
func LiveAudioClient(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	c := *client
	transport := c.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	c.Transport = liveAudioTransport{transport}
	return &c
}

type liveAudioTransport struct{ http.RoundTripper }

var errLiveAudio = errors.New("bili: expected an audio-only AAC stream")

func (t liveAudioTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(req)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 || req.Method == http.MethodHead {
		return resp, err
	}
	var header [9]byte
	if _, err = io.ReadFull(resp.Body, header[:]); err != nil || string(header[:5]) != "FLV\x01\x04" || binary.BigEndian.Uint32(header[5:]) != 9 {
		resp.Body.Close()
		return nil, errLiveAudio
	}
	resp.Body = &liveAAC{ReadCloser: resp.Body}
	resp.ContentLength = -1
	resp.Header.Del("Content-Length")
	resp.Header.Set("Content-Type", "audio/aac")
	return resp, nil
}

type liveAAC struct {
	io.ReadCloser
	config  [2]byte
	frame   [8191]byte // ADTS uses a 13-bit frame length, header included.
	pending []byte
}

func (r *liveAAC) Read(p []byte) (int, error) {
	for len(r.pending) == 0 {
		// PreviousTagSize followed by the 11-byte FLV tag header.
		var h [15]byte
		if _, err := io.ReadFull(r.ReadCloser, h[:]); err != nil {
			return 0, err
		}
		n := int(h[5])<<16 | int(h[6])<<8 | int(h[7])
		if h[4] == 18 { // script metadata
			if _, err := io.CopyN(io.Discard, r.ReadCloser, int64(n)); err != nil {
				return 0, err
			}
			continue
		}
		if h[4] != 8 || n < 3 || n+5 > len(r.frame) {
			return 0, errLiveAudio
		}
		// Leave seven bytes before the AAC payload for its ADTS header.
		f := r.frame[:n+5]
		if _, err := io.ReadFull(r.ReadCloser, f[5:]); err != nil {
			return 0, err
		}
		if f[5]>>4 != 10 {
			return 0, errLiveAudio
		}
		if f[6] == 0 && n >= 4 { // AudioSpecificConfig
			copy(r.config[:], f[7:])
			continue
		}
		profile := r.config[0] >> 3
		freq := (r.config[0]&7)<<1 | r.config[1]>>7
		channels := r.config[1] >> 3 & 15
		if f[6] != 1 || profile != 2 || freq > 12 || channels == 0 || channels > 7 {
			return 0, errLiveAudio
		}
		f[0], f[1] = 0xff, 0xf1
		f[2] = (profile-1)<<6 | freq<<2 | channels>>2
		f[3] = channels<<6 | byte(len(f)>>11)
		f[4], f[5], f[6] = byte(len(f)>>3), byte(len(f)<<5)|0x1f, 0xfc
		r.pending = f
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
