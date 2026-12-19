package media

import (
	"bufio"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxLiveDelay caps per-room extra live playback delay to keep in-memory segment
// retention bounded across multi-pane playback.
const MaxLiveDelay = 30 * time.Second

const (
	maxDelayedFragWindow = 120 // >= 36 s even at 300 ms fMP4 fragments
	maxDelayedTSWindow   = 32  // >= 64 s of 2 s TS segments
	maxHLSDelayHistory   = 120 // bounded retained HLS segments per rendition
	maxHLSDelayTracks    = 16  // max independent renditions/variants per route
	delayBufferGrace     = 5 * time.Second
)

// ClampLiveDelay constrains d to [0, MaxLiveDelay].
func ClampLiveDelay(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	if d > MaxLiveDelay {
		return MaxLiveDelay
	}
	return d
}

func (r *proxyRoute) delayBuffering() bool {
	if r == nil || r.liveDelay <= 0 {
		return false
	}
	if !r.liveDelayStart.IsZero() && time.Since(r.liveDelayStart) >= r.liveDelay+delayBufferGrace {
		return false
	}
	if r.flv != nil {
		return r.flv.isDelayBuffering()
	}
	if r.hlsDelays != nil {
		return r.hlsDelays.isDelayBuffering()
	}
	return false
}

func (p *flvPlan) setDelay(d time.Duration) {
	if p == nil {
		return
	}
	ms := ClampLiveDelay(d).Milliseconds()
	p.mu.Lock()
	p.delayMs = ms
	p.delayReady = ms <= 0
	p.hasPublishedSeq = false
	p.lastPublishedSeq = 0
	p.mu.Unlock()
}

func (p *flvPlan) isDelayBuffering() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.live && p.delayMs > 0 && !p.complete && !p.delayReady
}

func (p *flvPlan) avgSegDurMsLocked(fallback int64) int64 {
	if len(p.segs) == 0 {
		return fallback
	}
	var sum int64
	for _, s := range p.segs {
		sum += max(s.dur, 1)
	}
	return max(sum/int64(len(p.segs)), 100)
}

func (p *flvPlan) fragWindowCap() int {
	if p.delayMs <= 0 {
		return fragWindow
	}
	segMs := min(fragTarget, p.avgSegDurMsLocked(fragTarget))
	extra := int((p.delayMs + segMs - 1) / segMs)
	return min(fragWindow+extra+4, maxDelayedFragWindow)
}

func (p *flvPlan) tsWindowCap() int {
	if p.delayMs <= 0 {
		return flvLiveWindow
	}
	segMs := min(flvLiveTarget, p.avgSegDurMsLocked(flvLiveTarget))
	extra := int((p.delayMs + segMs - 1) / segMs)
	return min(flvLiveWindow+extra+2, maxDelayedTSWindow)
}

// visibleSegsLocked returns the slice of segments exposed in the live HLS playlist
// and the corresponding EXT-X-DISCONTINUITY-SEQUENCE. When delayMs == 0 it returns
// p.segs unchanged. Published tail sequence advances monotonically.
func (p *flvPlan) visibleSegsLocked() ([]flvSeg, int) {
	if !p.live || p.delayMs <= 0 || len(p.segs) == 0 {
		return p.segs, p.dropDisc
	}
	// Walk backwards from the live edge to find the newest segment that has at
	// least delayMs of media buffered behind it.
	var tail int64
	endIdx := -1
	for i := len(p.segs) - 1; i >= 0; i-- {
		if tail >= p.delayMs {
			endIdx = i
			break
		}
		tail += max(p.segs[i].dur, 1)
	}
	win := flvLiveWindow
	if p.frag {
		win = fragWindow
	}
	var startIdx int
	if endIdx < 0 {
		// Still building initial delay buffer: pin to the single earliest segment
		// so the playlist is valid immediately and never regresses when delayMs is reached.
		p.delayReady = false
		endIdx = 0
		startIdx = 0
	} else {
		p.delayReady = true
		startIdx = max(0, endIdx-win+1)
	}
	// Enforce monotonic published tail sequence.
	if p.hasPublishedSeq && p.segs[endIdx].seq < p.lastPublishedSeq {
		for i := endIdx; i < len(p.segs); i++ {
			if p.segs[i].seq >= p.lastPublishedSeq {
				endIdx = i
				break
			}
		}
		if p.segs[endIdx].seq < p.lastPublishedSeq {
			endIdx = len(p.segs) - 1
		}
		startIdx = max(0, endIdx-win+1)
	}
	p.hasPublishedSeq = true
	p.lastPublishedSeq = p.segs[endIdx].seq

	dropDisc := p.dropDisc
	for i := 0; i < startIdx; i++ {
		if p.segs[i].disc {
			dropDisc++
		}
	}
	return p.segs[startIdx : endIdx+1], dropDisc
}

type hlsDelaySeg struct {
	seq       int64
	durSec    float64
	extinf    string
	uri       string
	disc      bool
	keyLine   string
	mapLine   string
	byteRange string
}

// hlsDelayStore maintains independent bounded delay histories per HLS media
// playlist rendition/variant so audio, video, and quality switches never mix.
type hlsDelayStore struct {
	mu       sync.Mutex
	delaySec float64
	tracks   map[string]*hlsDelayBuffer
	lastSeen map[string]int64
	tick     int64
}

func newHLSDelayStore(delay time.Duration) *hlsDelayStore {
	d := ClampLiveDelay(delay)
	if d <= 0 {
		return nil
	}
	return &hlsDelayStore{
		delaySec: d.Seconds(),
		tracks:   make(map[string]*hlsDelayBuffer, 4),
		lastSeen: make(map[string]int64, 4),
	}
}

func (s *hlsDelayStore) apply(playlist string, base *url.URL) string {
	if s == nil || strings.Contains(playlist, "#EXT-X-STREAM-INF:") || strings.Contains(playlist, "#EXT-X-ENDLIST") {
		return playlist
	}
	if !strings.Contains(playlist, "#EXTINF:") {
		return playlist
	}
	key := hlsPlaylistKey(base)
	s.mu.Lock()
	s.tick++
	buf := s.tracks[key]
	if buf == nil {
		if len(s.tracks) >= maxHLSDelayTracks {
			var oldestKey string
			var oldestTick int64
			for k, t := range s.lastSeen {
				if oldestKey == "" || t < oldestTick {
					oldestKey, oldestTick = k, t
				}
			}
			if oldestKey != "" {
				delete(s.tracks, oldestKey)
				delete(s.lastSeen, oldestKey)
			}
		}
		buf = newHLSDelayBuffer(time.Duration(s.delaySec * float64(time.Second)))
		s.tracks[key] = buf
	}
	s.lastSeen[key] = s.tick
	s.mu.Unlock()
	return buf.apply(playlist, base)
}

func (s *hlsDelayStore) isDelayBuffering() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	if len(s.tracks) == 0 {
		s.mu.Unlock()
		return true
	}
	bufs := make([]*hlsDelayBuffer, 0, len(s.tracks))
	for _, b := range s.tracks {
		bufs = append(bufs, b)
	}
	s.mu.Unlock()
	for _, b := range bufs {
		if b.isDelayBuffering() {
			return true
		}
	}
	return false
}

var volatileHLSQueryKeys = map[string]struct{}{
	"token": {}, "sig": {}, "sign": {}, "signature": {},
	"exp": {}, "expire": {}, "expires": {},
	"wstime": {}, "wssecret": {}, "txtime": {}, "txsecret": {},
	"auth_key": {}, "t": {}, "ts": {}, "timestamp": {},
	"_": {}, "nonce": {}, "hdnts": {}, "hdnea": {},
}

// hlsPlaylistKey returns a stable identity for a media playlist URL, stripping
// volatile signing query parameters while keeping path and variant selectors.
func hlsPlaylistKey(u *url.URL) string {
	if u == nil {
		return "default"
	}
	q := u.Query()
	var kept []string
	for k, vals := range q {
		if _, volatile := volatileHLSQueryKeys[strings.ToLower(k)]; volatile {
			continue
		}
		for _, v := range vals {
			kept = append(kept, k+"="+v)
		}
	}
	sort.Strings(kept)
	if len(kept) == 0 {
		return strings.ToLower(u.Host) + u.Path
	}
	return strings.ToLower(u.Host) + u.Path + "?" + strings.Join(kept, "&")
}

// hlsDelayBuffer accumulates live HLS media playlist segments in sequence order
// and emits a delayed sliding playlist window behind the live edge.
type hlsDelayBuffer struct {
	mu               sync.Mutex
	delaySec         float64
	version          int
	targetDur        int
	windowSize       int
	segs             []hlsDelaySeg
	dropDisc         int
	hasDiscBase      bool
	hasPublishedSeq  bool
	lastPublishedSeq int64
	delayReady       bool
}

func newHLSDelayBuffer(delay time.Duration) *hlsDelayBuffer {
	d := ClampLiveDelay(delay)
	if d <= 0 {
		return nil
	}
	return &hlsDelayBuffer{
		delaySec:   d.Seconds(),
		version:    3,
		targetDur:  2,
		windowSize: 6,
	}
}

func (b *hlsDelayBuffer) isDelayBuffering() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.delaySec > 0 && !b.delayReady
}

// resolveHLSAttrURI resolves URI="..." inside #EXT-X-KEY or #EXT-X-MAP against base.
func resolveHLSAttrURI(line string, base *url.URL) string {
	if base == nil {
		return line
	}
	idx := strings.Index(line, `URI="`)
	if idx < 0 {
		return line
	}
	valStart := idx + len(`URI="`)
	endRel := strings.IndexByte(line[valStart:], '"')
	if endRel < 0 {
		return line
	}
	rawURI := line[valStart : valStart+endRel]
	ref, err := url.Parse(rawURI)
	if err != nil {
		return line
	}
	resolved := base.ResolveReference(ref).String()
	return line[:valStart] + resolved + line[valStart+endRel:]
}

// materializeByteRange converts implicit "#EXT-X-BYTERANGE:<len>" into explicit
// "<len>@<offset>" using the previous offset for the same URI so history trimming
// preserves valid byte ranges.
func materializeByteRange(rawLine, uri string, nextOffset map[string]int64) string {
	if rawLine == "" {
		return ""
	}
	spec := strings.TrimSpace(strings.TrimPrefix(rawLine, "#EXT-X-BYTERANGE:"))
	if spec == "" {
		return rawLine
	}
	if at := strings.IndexByte(spec, '@'); at >= 0 {
		length, err1 := strconv.ParseInt(strings.TrimSpace(spec[:at]), 10, 64)
		offset, err2 := strconv.ParseInt(strings.TrimSpace(spec[at+1:]), 10, 64)
		if err1 == nil && err2 == nil && length >= 0 && offset >= 0 {
			nextOffset[uri] = offset + length
			return fmt.Sprintf("#EXT-X-BYTERANGE:%d@%d", length, offset)
		}
		return rawLine
	}
	length, err := strconv.ParseInt(spec, 10, 64)
	if err != nil || length < 0 {
		return rawLine
	}
	offset := nextOffset[uri]
	nextOffset[uri] = offset + length
	return fmt.Sprintf("#EXT-X-BYTERANGE:%d@%d", length, offset)
}

// apply merges a fetched upstream playlist into the delay history and returns
// a delayed media playlist. Master playlists and VOD playlists pass through untouched.
func (b *hlsDelayBuffer) apply(playlist string, base *url.URL) string {
	if b == nil || strings.Contains(playlist, "#EXT-X-STREAM-INF:") || strings.Contains(playlist, "#EXT-X-ENDLIST") {
		return playlist
	}
	if !strings.Contains(playlist, "#EXTINF:") {
		return playlist
	}

	version := 3
	targetDur := 0
	mediaSeq := int64(0)
	discSeq := 0
	hasDiscSeq := false
	var curKey, curMap, curByteRange, curExtinf string
	var curDur float64
	var curDisc bool
	var parsed []hlsDelaySeg
	byteOffsets := map[string]int64{}

	sc := bufio.NewScanner(strings.NewReader(playlist))
	sc.Buffer(make([]byte, 32*1024), maxPlaylistBytes)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimRight(sc.Text(), "\r"))
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "#EXT-X-VERSION:"):
			if v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-VERSION:"))); err == nil && v > 0 {
				version = v
			}
		case strings.HasPrefix(line, "#EXT-X-TARGETDURATION:"):
			if v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-TARGETDURATION:"))); err == nil && v > 0 {
				targetDur = v
			}
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
			if v, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:")), 10, 64); err == nil && v >= 0 {
				mediaSeq = v
			}
		case strings.HasPrefix(line, "#EXT-X-DISCONTINUITY-SEQUENCE:"):
			if v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-DISCONTINUITY-SEQUENCE:"))); err == nil && v >= 0 {
				discSeq = v
				hasDiscSeq = true
			}
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			curKey = resolveHLSAttrURI(line, base)
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			curMap = resolveHLSAttrURI(line, base)
		case strings.HasPrefix(line, "#EXT-X-BYTERANGE:"):
			curByteRange = line
		case line == "#EXT-X-DISCONTINUITY":
			curDisc = true
		case strings.HasPrefix(line, "#EXTINF:"):
			curExtinf = line
			rawDur := strings.TrimPrefix(line, "#EXTINF:")
			if comma := strings.IndexByte(rawDur, ','); comma >= 0 {
				rawDur = rawDur[:comma]
			}
			if d, err := strconv.ParseFloat(strings.TrimSpace(rawDur), 64); err == nil && d > 0 {
				curDur = d
			}
		case strings.HasPrefix(line, "#"):
			// ignore other tags
		default:
			if curExtinf == "" {
				continue
			}
			uri := line
			if base != nil {
				if ref, err := url.Parse(line); err == nil {
					uri = base.ResolveReference(ref).String()
				}
			}
			dur := curDur
			if dur <= 0 {
				dur = float64(max(targetDur, 2))
			}
			br := materializeByteRange(curByteRange, uri, byteOffsets)
			parsed = append(parsed, hlsDelaySeg{
				seq:       mediaSeq + int64(len(parsed)),
				durSec:    dur,
				extinf:    curExtinf,
				uri:       uri,
				disc:      curDisc,
				keyLine:   curKey,
				mapLine:   curMap,
				byteRange: br,
			})
			curExtinf = ""
			curDur = 0
			curDisc = false
			curByteRange = ""
		}
	}
	if len(parsed) == 0 {
		return playlist
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if version > b.version {
		b.version = version
	}
	if targetDur > b.targetDur {
		b.targetDur = targetDur
	}
	if len(parsed) > b.windowSize {
		b.windowSize = min(len(parsed), 10)
	}

	if len(b.segs) == 0 {
		b.segs = append(b.segs, parsed...)
		if hasDiscSeq {
			b.dropDisc = discSeq
			b.hasDiscBase = true
		}
	} else {
		firstOld := b.segs[0].seq
		lastOld := b.segs[len(b.segs)-1].seq
		firstNew := parsed[0].seq
		lastNew := parsed[len(parsed)-1].seq
		// Timeline rollback or forward discontinuity gap: reset history cleanly
		// so downstream sequence numbers stay contiguous and never freeze.
		rollback := firstNew < firstOld || lastNew < lastOld
		forwardGap := firstNew > lastOld+1
		if rollback || forwardGap {
			if hasDiscSeq {
				b.dropDisc = discSeq
				b.hasDiscBase = true
			} else {
				b.dropDisc++
			}
			b.segs = append(b.segs[:0], parsed...)
			b.hasPublishedSeq = false
			b.lastPublishedSeq = 0
			b.delayReady = false
		} else {
			for _, seg := range parsed {
				if seg.seq > lastOld {
					b.segs = append(b.segs, seg)
					lastOld = seg.seq
				}
			}
		}
	}

	// Trim retained history based on accumulated actual segment durations rather
	// than targetDur alone, so 1-second playlists can still hold a full 30 s delay.
	minWindowDur := 0.0
	for i := max(0, len(b.segs)-b.windowSize); i < len(b.segs); i++ {
		minWindowDur += b.segs[i].durSec
	}
	needDur := b.delaySec + minWindowDur + 10.0
	var keepDur float64
	keepFrom := 0
	for i := len(b.segs) - 1; i >= 0; i-- {
		keepDur += b.segs[i].durSec
		if keepDur >= needDur && len(b.segs)-i >= b.windowSize+2 {
			keepFrom = i
			break
		}
	}
	if len(b.segs)-keepFrom > maxHLSDelayHistory {
		keepFrom = len(b.segs) - maxHLSDelayHistory
	}
	if keepFrom > 0 {
		for _, s := range b.segs[:keepFrom] {
			if s.disc {
				b.dropDisc++
			}
		}
		b.segs = append(b.segs[:0:0], b.segs[keepFrom:]...)
	}

	// Select delayed window with monotonic tail publication.
	var tail float64
	endIdx := -1
	for i := len(b.segs) - 1; i >= 0; i-- {
		if tail >= b.delaySec {
			endIdx = i
			break
		}
		tail += b.segs[i].durSec
	}
	var startIdx int
	if endIdx < 0 {
		b.delayReady = false
		endIdx = 0
		startIdx = 0
	} else {
		b.delayReady = true
		startIdx = max(0, endIdx-b.windowSize+1)
	}
	if b.hasPublishedSeq && b.segs[endIdx].seq < b.lastPublishedSeq {
		for i := endIdx; i < len(b.segs); i++ {
			if b.segs[i].seq >= b.lastPublishedSeq {
				endIdx = i
				break
			}
		}
		if b.segs[endIdx].seq < b.lastPublishedSeq {
			endIdx = len(b.segs) - 1
		}
		startIdx = max(0, endIdx-b.windowSize+1)
	}
	b.hasPublishedSeq = true
	b.lastPublishedSeq = b.segs[endIdx].seq

	vis := b.segs[startIdx : endIdx+1]
	dropDisc := b.dropDisc
	for i := 0; i < startIdx; i++ {
		if b.segs[i].disc {
			dropDisc++
		}
	}
	// If the first emitted segment itself starts a discontinuity, represent it via
	// EXT-X-DISCONTINUITY-SEQUENCE rather than dropping it silently.
	if len(vis) > 0 && vis[0].disc {
		dropDisc++
	}

	var out strings.Builder
	out.Grow(len(playlist) + 128)
	fmt.Fprintf(&out, "#EXTM3U\n#EXT-X-VERSION:%d\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:%d\n",
		b.version, max(b.targetDur, 1), vis[0].seq)
	if dropDisc > 0 || b.hasDiscBase {
		fmt.Fprintf(&out, "#EXT-X-DISCONTINUITY-SEQUENCE:%d\n", dropDisc)
	}
	var lastKey, lastMap string
	for i, s := range vis {
		if s.disc && i > 0 {
			out.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		if s.keyLine != "" && s.keyLine != lastKey {
			out.WriteString(s.keyLine)
			out.WriteByte('\n')
			lastKey = s.keyLine
		}
		if s.mapLine != "" && s.mapLine != lastMap {
			out.WriteString(s.mapLine)
			out.WriteByte('\n')
			lastMap = s.mapLine
		}
		if s.byteRange != "" {
			out.WriteString(s.byteRange)
			out.WriteByte('\n')
		}
		out.WriteString(s.extinf)
		out.WriteByte('\n')
		out.WriteString(s.uri)
		out.WriteByte('\n')
	}
	return out.String()
}
