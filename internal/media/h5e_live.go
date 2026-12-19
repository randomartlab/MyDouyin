package media

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The CCTV live streams that the MyCCTV plugin receives from the VDN API are
// H5E-encrypted at the H.264 NAL layer ("cdrm"). Their video packets are valid
// H.264 whose slice data is TEA/G-obfuscated, so a normal player decodes a
// flat grey picture while the audio plays. A platform layer running the
// official module (the desktop app uses a hidden WebView) installs the
// decryptor here. Nothing else in media needs to know where it runs.
var (
	h5eHookMu sync.RWMutex
	h5eHook   func([][]byte) ([][]byte, error)
)

// SetH5EDecryptNals installs the H5E slice-NAL decryptor. Each NAL is a raw
// H.264 NAL unit starting with its header byte (start code removed). The
// returned slice must have the same order; a NAL may shrink when emulation
// prevention bytes are removed. Passing nil clears the hook.
func SetH5EDecryptNals(fn func([][]byte) ([][]byte, error)) {
	h5eHookMu.Lock()
	h5eHook = fn
	h5eHookMu.Unlock()
}

func h5eDecryptNALs(nals [][]byte) ([][]byte, error) {
	h5eHookMu.RLock()
	fn := h5eHook
	h5eHookMu.RUnlock()
	if fn == nil {
		return nil, errors.New("media: H5E decryptor unavailable")
	}
	out, err := fn(nals)
	if err != nil {
		return nil, err
	}
	if len(out) != len(nals) {
		return nil, errors.New("media: H5E decryptor returned the wrong NAL count")
	}
	return out, nil
}

// H5EAvailable reports whether this app can decrypt CCTV H5E live video. The
// plugin host tells plugins through host.config().cctvH5E.
func H5EAvailable() bool {
	h5eHookMu.RLock()
	defer h5eHookMu.RUnlock()
	return h5eHook != nil
}

// cctvH5ESource reports whether a registered stream URL names CCTV's H5E
// encrypted video family. Those are the VDN "cdrm" paths; the public clear
// replacements the plugin also offers never match.
func cctvH5ESource(raw string) bool {
	s := strings.ToLower(raw)
	return strings.Contains(s, "cdrm") || strings.Contains(s, "cctvwbcd")
}

// serveH5ESegment fetches a full live TS segment, decrypts its H5E slices and
// serves the clear TS. It is used only for routes carrying CCTV H5E video.
func (route *proxyRoute) serveH5ESegment(ctx context.Context, w http.ResponseWriter, r *http.Request, target string) {
	upReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	route.applyHeaders(upReq.Header, upReq.URL)
	resp, err := fetch(route.client, upReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		http.Error(w, "upstream HTTP "+http.StatusText(resp.StatusCode), http.StatusBadGateway)
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTSSegmentSize+1))
	if err != nil || len(data) > maxTSSegmentSize {
		http.Error(w, "segment read failed", http.StatusBadGateway)
		return
	}
	if len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b && data[2] == 0x08 {
		zr, err := gzip.NewReader(strings.NewReader(string(data)))
		if err == nil {
			if plain, rerr := io.ReadAll(io.LimitReader(zr, maxTSSegmentSize+1)); rerr == nil && len(plain) <= maxTSSegmentSize {
				data = plain
			}
			_ = zr.Close()
		}
	}
	if off := tsStart(data[:min(len(data), 4096)]); off > 0 {
		data = data[off:]
	}
	route.noteBytes(len(data))
	dec, ok := decryptH5ELiveTS(data)
	if ok {
		data = dec
	}
	route.sampleSegmentAudio(data, "ts")
	serveBytesWithRange(w, r, "video/mp2t", data)
}

type h5eSpan struct {
	pktOff int
	pi     int
	pl     int
}

type h5eNAL struct {
	sc    []byte
	nal   []byte
	slice bool // type 1/5, whose bytes can change
	feed  bool // SPS, and slices over 128 bytes: what the official player hands the module
	out   []byte
}

type h5ePESPlan struct {
	offsets []int
	pesHdr  []byte
	lead    []byte
	nals    []h5eNAL
}

// h5eVideoPID finds the PID whose PES stream_id is a video stream (0xE0-0xEF).
func h5eVideoPID(data []byte) int {
	counts := map[int]int{}
	for off := 0; off+188 <= len(data); off += 188 {
		if data[off] != 0x47 {
			continue
		}
		pid := int(data[off+1]&0x1f)<<8 | int(data[off+2])
		if data[off+1]&0x40 == 0 {
			continue
		}
		afc := (data[off+3] & 0x30) >> 4
		if afc == 0 || afc == 2 {
			continue
		}
		pi := 4
		if afc != 1 {
			pi = 5 + int(data[off+4])
		}
		if pi+4 > 188 {
			continue
		}
		p := data[off+pi : off+pi+4]
		if p[0] == 0 && p[1] == 0 && p[2] == 1 && p[3] >= 0xE0 && p[3] <= 0xEF {
			counts[pid]++
		}
	}
	best, bestN := -1, 0
	for pid, n := range counts {
		if n > bestN {
			best, bestN = pid, n
		}
	}
	return best
}

func h5eParsePES(pes []byte, spans []h5eSpan, offs []int) (h5ePESPlan, bool) {
	plan := h5ePESPlan{offsets: offs}
	baseSkip := 0
	if len(pes) >= 9 && pes[0] == 0 && pes[1] == 0 && pes[2] == 1 {
		baseSkip = 9 + int(pes[8])
	}
	if baseSkip > len(pes) {
		return plan, false
	}
	plan.pesHdr = append([]byte(nil), pes[:baseSkip]...)
	es := pes[baseSkip:]

	type start struct{ pos, n int }
	var starts []start
	for i := 0; i+3 <= len(es); {
		if i+4 <= len(es) && es[i] == 0 && es[i+1] == 0 && es[i+2] == 0 && es[i+3] == 1 {
			starts = append(starts, start{i, 4})
			i += 4
		} else if es[i] == 0 && es[i+1] == 0 && es[i+2] == 1 {
			starts = append(starts, start{i, 3})
			i += 3
		} else {
			i++
		}
	}
	if len(starts) == 0 {
		return plan, false
	}
	plan.lead = append([]byte(nil), es[:starts[0].pos]...)
	hasSlice := false
	for i, st := range starts {
		end := len(es)
		if i+1 < len(starts) {
			end = starts[i+1].pos
		}
		nalStart := st.pos + st.n
		if nalStart >= end {
			continue
		}
		nal := append([]byte(nil), es[nalStart:end]...)
		ntype := nal[0] & 0x1f
		slice := ntype == 1 || ntype == 5
		if slice {
			hasSlice = true
		}
		feed := (slice && len(nal) > 128) || ntype == 7
		plan.nals = append(plan.nals, h5eNAL{sc: append([]byte(nil), es[st.pos:nalStart]...), nal: nal, slice: slice, feed: feed, out: nal})
	}
	if !hasSlice {
		return plan, false
	}
	return plan, true
}

// H5EMediaTag is the media tag the module is initialized with. The official
// player keys both CNTV_InitPlayer and the slice unmasking on it.
const H5EMediaTag = "h5player_player"

// h5eEscapeStartCodes makes a module output safe inside an Annex B stream.
// The official player puts that output in MP4 samples, where the decoder
// reads its 00 00 03 as emulation prevention and an in-NAL 00 00 01 as data;
// only the latter would end the NAL early in a TS, so only 00 00 00-02 gain
// an 03.
func h5eEscapeStartCodes(nal []byte) []byte {
	out := make([]byte, 0, len(nal)+8)
	zeros := 0
	for _, b := range nal {
		if zeros >= 2 && b <= 2 {
			out = append(out, 3)
			zeros = 0
		}
		out = append(out, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

// h5eUnmaskSlice is the official remux pass over a decrypted live slice
// (liveVersion 2, the version every channel served as of 2026-12-16): the 16
// bytes at the middle of the module's output are still XOR-masked with an
// xorshift stream seeded by the FNV-1a hash of the media tag.
func h5eUnmaskSlice(dec []byte) []byte {
	out := append([]byte(nil), dec...)
	tag := []byte(H5EMediaTag)
	s := uint32(2166136261)
	for _, b := range tag {
		s = (s ^ uint32(b)) * 16777619
	}
	mid := len(out) >> 1
	for r := 0; r < 16 && mid+r < len(out); r++ {
		s ^= s << 13
		s ^= s >> 17
		s ^= s << 5
		p := byte(31*(s&255) + uint32(tag[r%len(tag)]))
		out[mid+r] ^= p
	}
	return h5eEscapeStartCodes(out)
}

func h5eNormalizeSPS(nal []byte) []byte {
	out := append([]byte(nil), nal...)
	if len(out) >= 3 && out[0]&0x1f == 7 {
		// profile_idc is byte 1; byte 2 holds the constraint flags plus the
		// two reserved bits. VideoToolbox rejects the live stream's reserved
		// bits (0x02), while the official transmuxer clears them (avc1.640028).
		out[2] &= 0xFC
	}
	return out
}

// decryptH5ELiveTS decrypts every H.264 slice NAL of a live TS segment in
// place and rebuilds each PES with adaptation-field stuffing to absorb the
// shorter payloads. It reports false when nothing could be decrypted, leaving
// the caller to serve the original bytes.
func decryptH5ELiveTS(data []byte) ([]byte, bool) {
	if len(data) < 188 || !H5EAvailable() {
		return data, false
	}
	out := append([]byte(nil), data...)
	vpid := h5eVideoPID(out)
	if vpid < 0 {
		return data, false
	}
	var plans []h5ePESPlan
	var pes []byte
	var spans []h5eSpan
	var offs []int
	flush := func() {
		if len(pes) == 0 {
			return
		}
		if plan, ok := h5eParsePES(pes, spans, offs); ok {
			plans = append(plans, plan)
		}
		pes = nil
		spans = nil
		offs = nil
	}
	for off := 0; off+188 <= len(out); off += 188 {
		if out[off] != 0x47 {
			continue
		}
		pid := int(out[off+1]&0x1f)<<8 | int(out[off+2])
		if pid != vpid {
			continue
		}
		pusi := out[off+1]&0x40 != 0
		afc := (out[off+3] & 0x30) >> 4
		if afc == 0 || afc == 2 {
			continue
		}
		pi := 4
		if afc != 1 {
			pi = 5 + int(out[off+4])
		}
		if pi >= 188 {
			continue
		}
		if pusi {
			flush()
		}
		pes = append(pes, out[off+pi:off+188]...)
		spans = append(spans, h5eSpan{pktOff: off, pi: pi, pl: 188 - pi})
		offs = append(offs, off)
	}
	flush()
	if len(plans) == 0 {
		return data, false
	}

	// Feed the SPS and the slices over 128 bytes in stream order, as the
	// official player does; it leaves smaller slices in the clear. The SPS
	// comes back unchanged and is fed only for the module's state.
	var all [][]byte
	for i := range plans {
		for j := range plans[i].nals {
			if plans[i].nals[j].feed {
				all = append(all, plans[i].nals[j].nal)
			}
		}
	}
	started := time.Now()
	dec, err := h5eDecryptNALs(all)
	if err != nil {
		VideoDiagf("h5e decrypt failed nals=%d: %v", len(all), err)
		return data, false
	}
	VideoDiagf("h5e decrypt nals=%d in %s", len(all), time.Since(started).Round(time.Millisecond))
	k := 0
	changed := false
	for i := range plans {
		for j := range plans[i].nals {
			n := &plans[i].nals[j]
			if !n.feed {
				continue
			}
			raw := dec[k]
			k++
			switch n.nal[0] & 0x1f {
			case 1, 5:
				n.out = h5eUnmaskSlice(raw)
			case 7:
				n.out = h5eNormalizeSPS(n.nal)
			default:
				n.out = raw
			}
			if (n.slice || n.nal[0]&0x1f == 7) && string(n.out) != string(n.nal) {
				changed = true
			}
		}
	}
	if !changed {
		return data, false
	}

	for _, plan := range plans {
		capacity := 0
		for _, sp := range h5eSpansAt(out, plan.offsets) {
			capacity += sp.pl
		}
		es := make([]byte, 0, capacity)
		es = append(es, plan.lead...)
		for _, n := range plan.nals {
			es = append(es, n.sc...)
			es = append(es, n.out...)
		}
		newPES := make([]byte, 0, len(plan.pesHdr)+len(es))
		newPES = append(newPES, plan.pesHdr...)
		newPES = append(newPES, es...)
		if len(newPES) > capacity {
			VideoDiagf("h5e pes kept encrypted: %d > %d", len(newPES), capacity)
			continue
		}
		rem := newPES
		for _, pktOff := range plan.offsets {
			spans := h5eSpansAt(out, []int{pktOff})
			if len(spans) == 0 {
				continue
			}
			sp := spans[0]
			capLen := sp.pl
			take := min(capLen, len(rem))
			if take < capLen {
				h5eExpandAFSteal(out, pktOff, capLen-take)
				spans = h5eSpansAt(out, []int{pktOff})
				if len(spans) == 0 {
					continue
				}
				sp = spans[0]
			}
			n := min(sp.pl, len(rem))
			if n > 0 {
				copy(out[pktOff+sp.pi:], rem[:n])
				rem = rem[n:]
			}
			for j := sp.pi + n; j < 188; j++ {
				out[pktOff+j] = 0xFF
			}
		}
	}
	return out, true
}

func h5eSpansAt(data []byte, offsets []int) []h5eSpan {
	out := make([]h5eSpan, 0, len(offsets))
	for _, off := range offsets {
		if off+188 > len(data) || data[off] != 0x47 {
			continue
		}
		afc := (data[off+3] & 0x30) >> 4
		if afc == 0 || afc == 2 {
			continue
		}
		pi := 4
		if afc != 1 {
			pi = 5 + int(data[off+4])
		}
		if pi >= 188 {
			continue
		}
		out = append(out, h5eSpan{pktOff: off, pi: pi, pl: 188 - pi})
	}
	return out
}

// h5eExpandAFSteal shifts `need` payload bytes of one TS packet into its
// adaptation field, keeping the packet's 188-byte size.
func h5eExpandAFSteal(data []byte, pktOff int, need int) int {
	if need == 0 || pktOff+188 > len(data) {
		return 0
	}
	afc := (data[pktOff+3] & 0x30) >> 4
	if afc == 1 {
		if need < 1 {
			return 0
		}
		if need >= 184 {
			// The whole packet becomes adaptation-field stuffing.
			data[pktOff+3] = (data[pktOff+3] & 0xCF) | 0x20
			data[pktOff+4] = 183
			data[pktOff+5] = 0x00
			for i := 6; i < 188; i++ {
				data[pktOff+i] = 0xFF
			}
			return 184
		}
		afLen := need - 1
		steal := 1 + afLen
		var old [184]byte
		copy(old[:], data[pktOff+4:pktOff+188])
		data[pktOff+3] = (data[pktOff+3] & 0xCF) | 0x30
		data[pktOff+4] = byte(afLen)
		if afLen > 0 {
			data[pktOff+5] = 0x00
			for i := 1; i < afLen; i++ {
				data[pktOff+5+i] = 0xFF
			}
		}
		newPL := 184 - steal
		copy(data[pktOff+5+afLen:], old[:newPL])
		return steal
	}
	if afc == 2 || afc == 3 {
		afLen := int(data[pktOff+4])
		pi := 5 + afLen
		if pi >= 188 {
			return 0
		}
		oldPL := 188 - pi
		add := min(need, oldPL)
		if add == 0 {
			return 0
		}
		if afLen+add > 183 {
			add = 183 - afLen
			if add == 0 {
				return 0
			}
		}
		newAF := afLen + add
		var old [184]byte
		copy(old[:], data[pktOff+pi:pktOff+188])
		for i := 0; i < add; i++ {
			data[pktOff+5+afLen+i] = 0xFF
		}
		data[pktOff+4] = byte(newAF)
		newPL := oldPL - add
		copy(data[pktOff+5+newAF:], old[:newPL])
		if newPL == 0 {
			data[pktOff+3] = (data[pktOff+3] & 0xCF) | 0x20
		} else {
			data[pktOff+3] = (data[pktOff+3] & 0xCF) | 0x30
		}
		return add
	}
	return 0
}
