package media

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
)

const (
	vodCacheChunkSize   int64 = 256 << 10 // 256 KiB fixed chunk index
	vodRouteCacheLimit  int64 = 24 << 20  // 24 MiB per-route LRU budget
	vodGlobalCacheLimit int64 = 64 << 20  // 64 MiB global LRU budget across all routes
	vodCacheMaxReadSpan int64 = 1 << 20   // cap single locked copy span to 1 MiB
	vodCacheHoleScanMax int64 = 64        // scan up to 64 chunks (16 MiB) for next cached chunk
)

var defaultVODCache = newVODCachePool(vodGlobalCacheLimit, vodRouteCacheLimit, vodCacheChunkSize)

type vodCachePool struct {
	mu        sync.Mutex
	globalMax int64
	routeMax  int64
	chunkSize int64
	used      int64
	lruHead   *vodCacheEntry // most recently used
	lruTail   *vodCacheEntry // least recently used
}

type vodRouteCache struct {
	pool    *vodCachePool
	total   int64
	closed  bool
	used    int64
	chunks  map[int64]*vodCacheEntry
	lruHead *vodCacheEntry
	lruTail *vodCacheEntry
	onBytes func(int)
}

type vodCacheEntry struct {
	route        *vodRouteCache
	chunkIdx     int64
	lo, hi       int    // valid byte slice [lo, hi) within the chunk
	data         []byte // len == hi - lo, raw upstream bytes
	gPrev, gNext *vodCacheEntry
	rPrev, rNext *vodCacheEntry
}

func newVODCachePool(globalMax, routeMax, chunkSize int64) *vodCachePool {
	return &vodCachePool{
		globalMax: globalMax,
		routeMax:  routeMax,
		chunkSize: chunkSize,
	}
}

func (p *vodCachePool) newRoute(total int64) *vodRouteCache {
	return &vodRouteCache{
		pool:   p,
		total:  total,
		chunks: make(map[int64]*vodCacheEntry),
	}
}

func (p *vodCachePool) usedBytes() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.used
}

func (rc *vodRouteCache) usedBytes() int64 {
	if rc == nil {
		return 0
	}
	rc.pool.mu.Lock()
	defer rc.pool.mu.Unlock()
	return rc.used
}

func (rc *vodRouteCache) totalSize() int64 {
	if rc == nil {
		return 0
	}
	rc.pool.mu.Lock()
	defer rc.pool.mu.Unlock()
	return rc.total
}

func (rc *vodRouteCache) setTotalSize(total int64) {
	if rc == nil || total <= 0 {
		return
	}
	rc.pool.mu.Lock()
	if !rc.closed && rc.total <= 0 {
		rc.total = total
	}
	rc.pool.mu.Unlock()
}

// Close releases all cached chunks owned by this route immediately.
func (rc *vodRouteCache) Close() {
	if rc == nil {
		return
	}
	p := rc.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	if rc.closed {
		return
	}
	rc.closed = true
	for e := rc.lruHead; e != nil; {
		next := e.rNext
		p.unlinkGlobalLocked(e)
		e.rPrev, e.rNext = nil, nil
		e.data = nil
		e = next
	}
	p.used -= rc.used
	if p.used < 0 {
		p.used = 0
	}
	rc.used = 0
	rc.chunks = nil
	rc.lruHead, rc.lruTail = nil, nil
}

// put stores raw upstream bytes starting at 0-based file offset into the
// chunked LRU cache, enforcing per-route and global memory caps.
func (rc *vodRouteCache) put(offset int64, data []byte) {
	if rc == nil || offset < 0 || len(data) == 0 {
		return
	}
	p := rc.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	if rc.closed || p.routeMax <= 0 || p.globalMax <= 0 {
		return
	}
	pos := offset
	rem := data
	cs := p.chunkSize
	for len(rem) > 0 {
		idx := pos / cs
		lo := int(pos % cs)
		take := min(int(cs)-lo, len(rem))
		hi := lo + take
		slice := rem[:take]

		if e := rc.chunks[idx]; e != nil {
			switch {
			case lo >= e.lo && hi <= e.hi:
				// Already fully covered; keep existing bytes and refresh LRU.
				p.touchLocked(e)
			case lo <= e.hi && hi >= e.lo:
				// Overlapping or adjacent within the chunk: merge into one span.
				newLo := min(lo, e.lo)
				newHi := max(hi, e.hi)
				merged := make([]byte, newHi-newLo)
				copy(merged[e.lo-newLo:], e.data)
				copy(merged[lo-newLo:], slice)
				delta := int64(len(merged) - len(e.data))
				e.lo, e.hi, e.data = newLo, newHi, merged
				rc.used += delta
				p.used += delta
				p.touchLocked(e)
			default:
				// Disjoint range inside the same chunk: replace with latest access.
				cp := make([]byte, take)
				copy(cp, slice)
				delta := int64(len(cp) - len(e.data))
				e.lo, e.hi, e.data = lo, hi, cp
				rc.used += delta
				p.used += delta
				p.touchLocked(e)
			}
		} else {
			cp := make([]byte, take)
			copy(cp, slice)
			e := &vodCacheEntry{
				route:    rc,
				chunkIdx: idx,
				lo:       lo,
				hi:       hi,
				data:     cp,
			}
			rc.chunks[idx] = e
			p.pushFrontLocked(e)
			rc.used += int64(len(cp))
			p.used += int64(len(cp))
		}

		for rc.used > p.routeMax && rc.lruTail != nil {
			p.evictLocked(rc.lruTail)
		}
		for p.used > p.globalMax && p.lruTail != nil {
			p.evictLocked(p.lruTail)
		}

		pos += int64(take)
		rem = rem[take:]
	}
}

// hasAt reports whether offset is currently cached.
func (rc *vodRouteCache) hasAt(offset int64) bool {
	return rc.covers(offset, offset+1)
}

// covers checks the entire buffered span [offset, end), without copying it.
func (rc *vodRouteCache) covers(offset, end int64) bool {
	if rc == nil || offset < 0 || offset >= end {
		return false
	}
	p := rc.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	if rc.closed {
		return false
	}
	for offset < end {
		e := rc.chunks[offset/p.chunkSize]
		rel := int(offset % p.chunkSize)
		if e == nil || rel < e.lo || rel >= e.hi {
			return false
		}
		offset += int64(e.hi - rel)
	}
	return true
}

// readPrefix returns a copy of the longest contiguous cached prefix starting
// at offset, up to min(maxLen, vodCacheMaxReadSpan) bytes.
func (rc *vodRouteCache) readPrefix(offset, maxLen int64) []byte {
	if rc == nil || offset < 0 || maxLen <= 0 {
		return nil
	}
	p := rc.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	if rc.closed {
		return nil
	}
	want := min(maxLen, vodCacheMaxReadSpan)
	cs := p.chunkSize
	pos := offset
	var out []byte
	for want > 0 {
		idx := pos / cs
		rel := int(pos % cs)
		e := rc.chunks[idx]
		if e == nil || rel < e.lo || rel >= e.hi {
			break
		}
		p.touchLocked(e)
		avail := min(int64(e.hi-rel), want)
		startInData := rel - e.lo
		chunkBytes := e.data[startInData : startInData+int(avail)]
		if out == nil {
			out = make([]byte, 0, min(want, cs))
		}
		out = append(out, chunkBytes...)
		pos += avail
		want -= avail
		if rel+int(avail) < int(cs) {
			break
		}
	}
	return out
}

// nextHoleEnd returns the inclusive end offset of the uncached hole starting
// at pos (clamped to end). If a later cached chunk begins within end, the hole
// stops just before that cached chunk so the caller does not re-fetch it.
func (rc *vodRouteCache) nextHoleEnd(pos, end int64) int64 {
	if rc == nil || pos > end {
		return end
	}
	p := rc.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	if rc.closed {
		return end
	}
	cs := p.chunkSize
	startIdx := pos / cs
	endIdx := min(end/cs, startIdx+vodCacheHoleScanMax)
	for idx := startIdx; idx <= endIdx; idx++ {
		e := rc.chunks[idx]
		if e == nil {
			continue
		}
		entryStart := idx*cs + int64(e.lo)
		if entryStart > pos && entryStart <= end {
			return entryStart - 1
		}
	}
	return end
}

func (p *vodCachePool) pushFrontLocked(e *vodCacheEntry) {
	// Global LRU head
	e.gPrev = nil
	e.gNext = p.lruHead
	if p.lruHead != nil {
		p.lruHead.gPrev = e
	} else {
		p.lruTail = e
	}
	p.lruHead = e

	// Route LRU head
	rc := e.route
	e.rPrev = nil
	e.rNext = rc.lruHead
	if rc.lruHead != nil {
		rc.lruHead.rPrev = e
	} else {
		rc.lruTail = e
	}
	rc.lruHead = e
}

func (p *vodCachePool) unlinkGlobalLocked(e *vodCacheEntry) {
	if e.gPrev != nil {
		e.gPrev.gNext = e.gNext
	} else if p.lruHead == e {
		p.lruHead = e.gNext
	}
	if e.gNext != nil {
		e.gNext.gPrev = e.gPrev
	} else if p.lruTail == e {
		p.lruTail = e.gPrev
	}
	e.gPrev, e.gNext = nil, nil
}

func (p *vodCachePool) unlinkRouteLocked(e *vodCacheEntry) {
	rc := e.route
	if e.rPrev != nil {
		e.rPrev.rNext = e.rNext
	} else if rc.lruHead == e {
		rc.lruHead = e.rNext
	}
	if e.rNext != nil {
		e.rNext.rPrev = e.rPrev
	} else if rc.lruTail == e {
		rc.lruTail = e.rPrev
	}
	e.rPrev, e.rNext = nil, nil
}

func (p *vodCachePool) touchLocked(e *vodCacheEntry) {
	if p.lruHead != e {
		p.unlinkGlobalLocked(e)
		e.gNext = p.lruHead
		if p.lruHead != nil {
			p.lruHead.gPrev = e
		} else {
			p.lruTail = e
		}
		p.lruHead = e
	}
	rc := e.route
	if rc.lruHead != e {
		p.unlinkRouteLocked(e)
		e.rNext = rc.lruHead
		if rc.lruHead != nil {
			rc.lruHead.rPrev = e
		} else {
			rc.lruTail = e
		}
		rc.lruHead = e
	}
}

func (p *vodCachePool) evictLocked(e *vodCacheEntry) {
	if e == nil {
		return
	}
	rc := e.route
	delete(rc.chunks, e.chunkIdx)
	p.unlinkGlobalLocked(e)
	p.unlinkRouteLocked(e)
	n := int64(len(e.data))
	rc.used -= n
	p.used -= n
	if rc.used < 0 {
		rc.used = 0
	}
	if p.used < 0 {
		p.used = 0
	}
	e.data = nil
}

// wrapClientWithVODCache returns a shallow copy of base whose Transport caches
// raw upstream Range responses in cache so encrypted (CENC AES-CTR) routes can
// serve backward seeks from memory before applying offset-exact decryption.
func wrapClientWithVODCache(base *http.Client, cache *vodRouteCache) *http.Client {
	if base == nil || cache == nil {
		return base
	}
	rt := base.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	cp := *base
	cp.Transport = &vodCacheTransport{
		base:   rt,
		client: base,
		cache:  cache,
	}
	return &cp
}

type vodCacheTransport struct {
	base   http.RoundTripper
	client *http.Client
	cache  *vodRouteCache
}

func (t *vodCacheTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet ||
		req.Header.Get("If-Range") != "" ||
		req.Header.Get("If-None-Match") != "" ||
		req.Header.Get("If-Modified-Since") != "" {
		return t.base.RoundTrip(req)
	}
	rg := req.Header.Get("Range")
	if total := t.cache.totalSize(); total > 0 && rg != "" {
		if start, end, partial, ok := parseSingleByteRange(rg, total); ok && partial && t.cache.hasAt(start) {
			h := make(http.Header)
			h.Set("Content-Type", "application/octet-stream")
			h.Set("Accept-Ranges", "bytes")
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
			h.Set("Content-Length", strconv.FormatInt(end-start+1, 10))
			return &http.Response{
				StatusCode:    http.StatusPartialContent,
				Status:        fmt.Sprintf("%d %s", http.StatusPartialContent, http.StatusText(http.StatusPartialContent)),
				Proto:         "HTTP/1.1",
				ProtoMajor:    1,
				ProtoMinor:    1,
				Header:        h,
				ContentLength: end - start + 1,
				Request:       req,
				Body: &vodHybridReader{
					ctx:    req.Context(),
					req:    req,
					client: t.client,
					cache:  t.cache,
					pos:    start,
					end:    end,
				},
			}, nil
		}
	}

	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		if rs, _, total, ok := parseContentRange(resp.Header.Get("Content-Range")); ok && total > 0 {
			t.cache.setTotalSize(total)
			resp.Body = &vodTeeReadCloser{
				rc:     resp.Body,
				cache:  t.cache,
				offset: rs,
			}
		}
	case http.StatusOK:
		if resp.ContentLength > 0 {
			t.cache.setTotalSize(resp.ContentLength)
			resp.Body = &vodTeeReadCloser{
				rc:     resp.Body,
				cache:  t.cache,
				offset: 0,
			}
		}
	}
	return resp, nil
}

func parseContentRange(cr string) (start, end, total int64, ok bool) {
	n, err := fmt.Sscanf(cr, "bytes %d-%d/%d", &start, &end, &total)
	if err != nil || n != 3 || start < 0 || end < start || total <= 0 {
		return 0, 0, 0, false
	}
	return start, end, total, true
}

type vodTeeReadCloser struct {
	rc     io.ReadCloser
	cache  *vodRouteCache
	offset int64
}

func (r *vodTeeReadCloser) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	if n > 0 {
		if r.cache.onBytes != nil {
			r.cache.onBytes(n)
		}
		r.cache.put(r.offset, p[:n])
		r.offset += int64(n)
	}
	return n, err
}

func (r *vodTeeReadCloser) Close() error {
	return r.rc.Close()
}

// vodHybridReader serves [pos, end] by pulling cached prefixes directly from
// memory and fetching only uncached holes from upstream.
type vodHybridReader struct {
	ctx    context.Context
	req    *http.Request
	client *http.Client
	cache  *vodRouteCache
	pos    int64
	end    int64
	buf    []byte
	upBody io.ReadCloser
	upEnd  int64
	closed bool
}

func (r *vodHybridReader) Read(p []byte) (int, error) {
	if r.closed || r.pos > r.end {
		return 0, io.EOF
	}
	if len(r.buf) > 0 {
		n := copy(p, r.buf)
		r.buf = r.buf[n:]
		r.pos += int64(n)
		return n, nil
	}
	if r.upBody != nil {
		if r.pos > r.upEnd {
			_ = r.upBody.Close()
			r.upBody = nil
		} else {
			maxRead := min(int64(len(p)), r.upEnd-r.pos+1)
			n, err := r.upBody.Read(p[:maxRead])
			if n > 0 {
				if r.cache.onBytes != nil {
					r.cache.onBytes(n)
				}
				r.cache.put(r.pos, p[:n])
				r.pos += int64(n)
				if r.pos > r.upEnd {
					_ = r.upBody.Close()
					r.upBody = nil
				}
				return n, nil
			}
			_ = r.upBody.Close()
			r.upBody = nil
			if err != nil && err != io.EOF {
				return 0, err
			}
			if r.pos <= r.upEnd {
				return 0, io.ErrUnexpectedEOF
			}
			if r.pos > r.end {
				return 0, io.EOF
			}
		}
	}
	if cached := r.cache.readPrefix(r.pos, r.end-r.pos+1); len(cached) > 0 {
		n := copy(p, cached)
		r.buf = cached[n:]
		r.pos += int64(n)
		return n, nil
	}
	holeEnd := r.cache.nextHoleEnd(r.pos, r.end)
	upReq := r.req.Clone(r.ctx)
	upReq.Header = r.req.Header.Clone()
	upReq.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", r.pos, holeEnd))
	resp, err := fetch(r.client, upReq)
	if err != nil {
		return 0, err
	}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		r.upBody = resp.Body
		r.upEnd = holeEnd
	case http.StatusOK:
		if r.pos > 0 {
			if _, err := io.CopyN(io.Discard, resp.Body, r.pos); err != nil {
				_ = resp.Body.Close()
				return 0, err
			}
		}
		r.upBody = resp.Body
		r.upEnd = holeEnd
	default:
		_ = resp.Body.Close()
		return 0, fmt.Errorf("media: upstream HTTP %d", resp.StatusCode)
	}
	return r.Read(p)
}

func (r *vodHybridReader) Close() error {
	r.closed = true
	r.buf = nil
	if r.upBody != nil {
		err := r.upBody.Close()
		r.upBody = nil
		return err
	}
	return nil
}
