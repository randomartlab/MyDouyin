//go:build darwin && !ios

package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// A split MP4 plays with no tap, which would stall its picture at every
// change of rate (live_darwin.go setLoudness). When the service gives no
// loudness for it, its first seconds of AAC give one: read once, decoded
// with AudioToolbox, they level it on the player's volume, as a measured
// 抖音 video is.
const (
	mp4LoudnessFrames  = 470     // about 10 s of AAC at 48 kHz
	mp4LoudnessSpan    = 2 << 20 // the most media read past the file's index
	mp4LoudnessTimeout = 20 * time.Second
)

// measureMP4Loudness reads the fast-start MP4 at rawURL up to its first
// seconds of AAC and measures them.
func measureMP4Loudness(ctx context.Context, client *http.Client, rawURL string, headers map[string]string) (LoudnessMeta, error) {
	ctx, cancel := context.WithTimeout(ctx, mp4LoudnessTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return LoudnessMeta{}, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Range", "bytes=0-")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := fetch(client, req)
	if err != nil {
		return LoudnessMeta{}, err
	}
	defer resp.Body.Close()
	total := resp.ContentLength
	switch resp.StatusCode {
	case http.StatusPartialContent:
		var ok bool
		if total, ok = parseContentRangeTotal(resp.Header.Get("Content-Range")); !ok {
			return LoudnessMeta{}, errors.New("media: no size in the MP4's Content-Range")
		}
	case http.StatusOK:
	default:
		return LoudnessMeta{}, fmt.Errorf("media: HTTP %d", resp.StatusCode)
	}
	if total <= 0 {
		return LoudnessMeta{}, errors.New("media: MP4 of unknown size")
	}
	head, err := io.ReadAll(io.LimitReader(resp.Body, vodHeadCacheSize))
	if err != nil {
		return LoudnessMeta{}, err
	}
	moov, head := mp4ProgressiveMoov(head, uint64(total), resp.Body, mp4SplitMaxHead)
	if moov.size == 0 {
		return LoudnessMeta{}, errors.New("media: no MP4 index before its media")
	}
	cfg, samples, err := mp4LeadingAAC(head, moov, min(uint64(total), moov.end()+mp4LoudnessSpan))
	if err != nil {
		return LoudnessMeta{}, err
	}
	end := samples[len(samples)-1].offset + samples[len(samples)-1].size
	if have := uint64(len(head)); end > have {
		head = append(head, make([]byte, end-have)...)
		if _, err := io.ReadFull(resp.Body, head[have:]); err != nil {
			return LoudnessMeta{}, err
		}
	}
	frames := make([][]byte, len(samples))
	for i, s := range samples {
		frames[i] = head[s.offset : s.offset+s.size]
	}
	pcm, err := decodeAAC(cfg, frames)
	if err != nil {
		return LoudnessMeta{}, err
	}
	lufs, peak, ok := MeasureLUFSInterleaved(pcm, float64(cfg.sampleRate), int(cfg.channels))
	if meta := NewLoudnessMeta(lufs, peak); ok && meta.Valid {
		return meta, nil
	}
	return LoudnessMeta{}, errors.New("media: the MP4's first seconds are silent")
}

// mp4LeadingAAC finds, in the moov of head, the AAC track and the first of
// its frames that end by maxEnd, in order. HE-AAC decodes as its AAC-LC
// core, which carries all but the top octave a loudness weighs least.
func mp4LeadingAAC(head []byte, moov mp4Box, maxEnd uint64) (aacConfigInfo, []sampleLoc, error) {
	tracks, err := parseBoxes(moov.payload(head, 0), moov.payloadOffset())
	if err != nil {
		return aacConfigInfo{}, nil, err
	}
	for _, track := range tracks {
		if track.typ != fourCC("trak") {
			continue
		}
		mdia := mp4Child(head, track, fourCC("mdia"))
		if hdlr := mp4Child(head, mdia, fourCC("hdlr")).payload(head, 0); len(hdlr) < 12 || string(hdlr[8:12]) != "soun" {
			continue
		}
		stbl := mp4Child(head, mp4Child(head, mdia, fourCC("minf")), fourCC("stbl"))
		var meta InitTrackMeta
		if err := parseInitStsd(mp4Child(head, stbl, fourCC("stsd")).payload(head, 0), &meta); err != nil {
			return aacConfigInfo{}, nil, err
		}
		aot := meta.AudioObjectType
		if aot == 5 || aot == 29 {
			aot = mpeg4ObjectAACLC
		}
		if meta.Codec != "aac" || aot != mpeg4ObjectAACLC || meta.ChannelConfig < 1 || meta.ChannelConfig > 2 || int(meta.SampleRateIndex) >= len(aacSampleRates) {
			return aacConfigInfo{}, nil, errors.New("media: the MP4's sound is not AAC mono or stereo")
		}
		sizes, err := parseStsz(mp4Child(head, stbl, fourCC("stsz")).payload(head, 0))
		if err != nil {
			return aacConfigInfo{}, nil, err
		}
		var chunks []uint64
		if co64 := mp4Child(head, stbl, fourCC("co64")); co64.size != 0 {
			chunks, err = parseCo64(co64.payload(head, 0))
		} else {
			chunks, err = parseStco(mp4Child(head, stbl, fourCC("stco")).payload(head, 0))
		}
		if err != nil {
			return aacConfigInfo{}, nil, err
		}
		stsc, err := parseStsc(mp4Child(head, stbl, fourCC("stsc")).payload(head, 0))
		if err != nil {
			return aacConfigInfo{}, nil, err
		}
		all, _ := buildProgressiveSamples(sizes[:min(len(sizes), mp4LoudnessFrames)], chunks, stsc)
		var samples []sampleLoc
		for _, s := range all {
			if s.size == 0 || s.offset+s.size > maxEnd || s.offset < moov.end() {
				break
			}
			samples = append(samples, s)
		}
		if len(samples) == 0 {
			return aacConfigInfo{}, nil, errors.New("media: the MP4's first sound lies past what is read")
		}
		idx := meta.SampleRateIndex
		return aacConfigInfo{
			audioObjectType: aot,
			freqIdx:         idx,
			sampleRate:      aacSampleRates[idx],
			channels:        uint16(meta.ChannelConfig),
			asc:             [2]byte{aot<<3 | idx>>1, idx<<7 | meta.ChannelConfig<<3},
		}, samples, nil
	}
	return aacConfigInfo{}, nil, errors.New("media: the MP4 has no sound")
}
