package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DASH acceleration (#453), after Bilibili-thread-ripper: a byte range of a
// DASH track is cut into chunks fetched over several HTTP/1.1 connections
// at once, spread over the track's CDN hosts by how fast each has been, and
// the video subsegments after the one the player asked for are fetched
// ahead into RAM. One long TCP connection to a far CDN node is capped by
// its round trip (a few Mbps from outside mainland China); several are not.

const (
	accelDefaultConns     = 6
	accelDefaultLookahead = 2
	accelMinChunk         = 256 << 10
	accelMaxChunk         = 2 << 20
	accelDefaultChunk     = 512 << 10
	accelChunkTime        = 1500 * time.Millisecond // a chunk should take about this long on one connection
	accelAheadBudget      = 48 << 20                // bytes of video held ahead of the player
	accelSampleMin        = 128 << 10               // smaller reads measure latency, not throughput
	accelPrior            = 256 << 10               // bytes/s assumed of a host not yet measured
)

var (
	accelTTFB         = 10 * time.Second // to the response headers: a cold edge may fetch from its origin first
	accelIdle         = 5 * time.Second  // between body reads: longer and the connection has stalled
	accelHedgeFloor   = 1200 * time.Millisecond
	accelHedgeUnknown = 3 * time.Second
	accelHedgeTick    = 100 * time.Millisecond
	accelCoolBase     = 20 * time.Second
	accelCoolMax      = 5 * time.Minute

	errAccelStall = errors.New("media: DASH connection stalled")
)

// DASHAccelConfig tunes a DASHAccel; zero fields take the defaults.
type DASHAccelConfig struct {
	// Non-nil Nodes seeds a private table. The owner controls expiry.
	Nodes     map[string]DASHNodeStat
	Preferred string
	Conns     int // connections reading at once over the playback's tracks; 0 = 6
	Lookahead int // video subsegments fetched ahead of the player; 0 = 2, below 0 = none
}

// DASHAccel accelerates the DASH tracks of one playback (DASHSource.Accel).
// Its owner closes it when the playback ends, which stops what it fetches
// ahead. Stats reports what it is doing for the player's 加速 panel.
type DASHAccel struct {
	conns     int
	lookahead int
	ctx       context.Context // ends with Close: fetches ahead stop
	cancel    context.CancelFunc
	slots     *slotPool
	nodes     *nodeTable

	wire   atomic.Int64 // bytes read off the network, hedges' included
	active atomic.Int32 // connections reading now
	ready  atomic.Int32 // video subsegments fetched ahead and held

	mu         sync.Mutex
	hosts      []string // hosts fetched from, in order of first use
	clients    map[*http.Client]*http.Client
	transports []*http.Transport
	meterAt    time.Time
	meterBytes int64
	mbps       float64
}

// DASHAccelStats is a snapshot of a DASHAccel.
type DASHAccelStats struct {
	Conns      int     // connections reading now
	Mbps       float64 // download speed of the last second or so
	Prefetched int     // video subsegments fetched ahead and held in RAM
	Nodes      []DASHNodeStat
}

// DASHNodeStat is one CDN host a playback fetched from.
type DASHNodeStat struct {
	Observed time.Time // last measurement or failure, excluding the seed
	Failed   bool      // last request failed, even if cooldown elapsed
	Host     string
	Mbps     float64 // per connection, as measured; 0 before a large enough read
	Cooling  bool    // failed lately: tried again only when no other host is left
}

// NewDASHAccel returns a running DASHAccel.
func NewDASHAccel(cfg DASHAccelConfig) *DASHAccel {
	conns := cfg.Conns
	if conns <= 0 {
		conns = accelDefaultConns
	}
	look := cfg.Lookahead
	switch {
	case look == 0:
		look = accelDefaultLookahead
	case look < 0:
		look = 0
	}
	nodes := &accelNodes
	if cfg.Nodes != nil {
		nodes = &nodeTable{m: make(map[string]*accelNode), preferred: cfg.Preferred, ranked: len(cfg.Nodes) > 0}
		for host, stat := range cfg.Nodes {
			n := nodes.node(host)
			n.bps = stat.Mbps * 1e6 / 8
			if stat.Failed {
				n.fails = 1
				n.coolUntil = time.Now().Add(accelCoolBase)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &DASHAccel{
		nodes:     nodes,
		conns:     conns,
		lookahead: look,
		ctx:       ctx,
		cancel:    cancel,
		slots:     &slotPool{free: conns, videoFree: max(1, conns-1), bgCap: max(1, conns/2)},
		clients:   map[*http.Client]*http.Client{},
	}
}

// Close stops what a fetches ahead and lets go of its idle connections.
// Requests the player still makes are served, without the cache.
func (a *DASHAccel) Close() {
	if a == nil {
		return
	}
	a.cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.transports {
		t.CloseIdleConnections()
	}
}

// Stats reports what a is doing now.
func (a *DASHAccel) Stats() DASHAccelStats {
	if a == nil {
		return DASHAccelStats{}
	}
	now := time.Now()
	wire := a.wire.Load()
	a.mu.Lock()
	if a.meterAt.IsZero() {
		a.meterAt, a.meterBytes = now, wire
	} else if dt := now.Sub(a.meterAt); dt >= 500*time.Millisecond {
		inst := float64(wire-a.meterBytes) * 8 / 1e6 / dt.Seconds()
		a.mbps = 0.5*a.mbps + 0.5*inst
		a.meterAt, a.meterBytes = now, wire
	}
	hosts := slices.Clone(a.hosts)
	st := DASHAccelStats{Conns: int(a.active.Load()), Mbps: a.mbps, Prefetched: int(a.ready.Load())}
	a.mu.Unlock()
	st.Nodes = a.nodes.stats(hosts, now)
	return st
}

func (a *DASHAccel) noteHost(host string) {
	a.mu.Lock()
	if !slices.Contains(a.hosts, host) {
		a.hosts = append(a.hosts, host)
	}
	a.mu.Unlock()
}

// client is base speaking HTTP/1.1 only: over HTTP/2 the parallel requests
// to one host would share one TCP connection, the bottleneck this works
// around.
func (a *DASHAccel) client(base *http.Client) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.clients[base]; ok {
		return c
	}
	c := base
	tr, ok := base.Transport.(*http.Transport)
	if base.Transport == nil {
		tr, ok = http.DefaultTransport.(*http.Transport)
	}
	if ok {
		t := tr.Clone()
		var p http.Protocols
		p.SetHTTP1(true)
		t.Protocols = &p
		t.ForceAttemptHTTP2 = false
		t.TLSNextProto = nil
		if t.TLSClientConfig != nil && len(t.TLSClientConfig.NextProtos) > 0 {
			t.TLSClientConfig.NextProtos = slices.DeleteFunc(slices.Clone(t.TLSClientConfig.NextProtos), func(proto string) bool {
				return proto != "http/1.1"
			})
		}
		t.MaxConnsPerHost = 0
		t.MaxIdleConnsPerHost = max(t.MaxIdleConnsPerHost, 2*a.conns)
		cc := *base
		cc.Transport = t
		c = &cc
		a.transports = append(a.transports, t)
	}
	a.clients[base] = c
	return c
}

// ripSource is one track as a rip fetches it.
type ripSource struct {
	videoWithAudio bool
	client         *http.Client
	headers        map[string]string
	urls           []string
	hosts          []string    // urls' hosts, lowercased
	note           func(int)   // bytes that reach the output, once each
	total          func(int64) // the entity length a Content-Range told
}

func urlHosts(urls []string) []string {
	hosts := make([]string, len(urls))
	for i, raw := range urls {
		if u, err := url.Parse(raw); err == nil {
			hosts[i] = strings.ToLower(u.Host)
		}
	}
	return hosts
}

// rip fetches bytes [start, end] of src in chunks over parallel connections
// and hands them to sink in order. urgent nil is the player waiting; a
// fetch ahead passes its own flag, which a waiting player sets.
func (a *DASHAccel) rip(ctx context.Context, src *ripSource, start, end int64, urgent *atomic.Bool, sink func([]byte) error) error {
	size := end - start + 1
	if size <= 0 {
		return fmt.Errorf("media: invalid DASH range %d-%d", start, end)
	}
	chunk := a.chunkSize(src)
	n := int((size + chunk - 1) / chunk)
	chunk = (size + int64(n) - 1) / int64(n) // even pieces: no runt at the end

	type result struct {
		buf []byte
		err error
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var tail atomic.Bool // every chunk is out: the slowest ones decide when the range is done
	hedgeable := func() bool { return tail.Load() && (urgent == nil || urgent.Load()) }
	results := make([]chan result, n)
	next := 0
	dispatch := func() {
		k := next
		next++
		off := start + int64(k)*chunk
		ln := min(chunk, end-off+1)
		ch := make(chan result, 1)
		results[k] = ch
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := a.slots.acquire(ctx, urgent, src.videoWithAudio)
			if err != nil {
				ch <- result{err: err}
				return
			}
			defer release()
			buf := make([]byte, ln)
			ch <- result{buf, a.piece(ctx, src, off, buf, hedgeable)}
		}()
		if next == n {
			tail.Store(true)
		}
	}
	window := 2 * a.conns // chunks out or done ahead of the one sink waits for
	for emit := range n {
		for next < n && next-emit < window {
			dispatch()
		}
		r := <-results[emit]
		results[emit] = nil
		if r.err != nil {
			return r.err
		}
		if err := sink(r.buf); err != nil {
			return err
		}
	}
	return nil
}

// chunkSize is how much one connection should fetch at a time: about
// accelChunkTime of what src's hosts give a connection.
func (a *DASHAccel) chunkSize(src *ripSource) int64 {
	bps := a.nodes.median(src.hosts)
	if bps <= 0 {
		return accelDefaultChunk
	}
	return min(max(int64(bps*accelChunkTime.Seconds()), accelMinChunk), accelMaxChunk)
}

// piece fills dst with the bytes of src from start, resuming on another
// host where a connection fails partway.
func (a *DASHAccel) piece(ctx context.Context, src *ripSource, start int64, dst []byte, hedgeable func() bool) error {
	got, avoid, misses := 0, -1, 0
	var lastErr error
	for got < len(dst) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if misses > 2*len(src.urls)+1 {
			return lastErr
		}
		i := a.nodes.pick(src.hosts, avoid, false)
		n, err := a.race(ctx, src, i, start+int64(got), dst[got:], hedgeable)
		got += n
		if err != nil {
			lastErr, avoid = err, i
			if n == 0 {
				misses++
			}
		}
	}
	return nil
}

type getResult struct {
	n   int
	err error
}

// race fetches dst from src's URL i; if the range is one of the last of an
// urgent rip and lags far behind what the hosts give, the rest goes to the
// fastest other host too, and the first to finish wins. It returns how many
// bytes of dst are filled from its start.
func (a *DASHAccel) race(ctx context.Context, src *ripSource, i int, from int64, dst []byte, hedgeable func() bool) (int, error) {
	pctx, pcancel := context.WithCancelCause(ctx)
	defer pcancel(nil)
	var pgot atomic.Int64
	pdone := make(chan getResult, 1)
	go func() {
		n, err := a.get(pctx, src, i, from, dst, &pgot, src.note)
		pdone <- getResult{n, err}
	}()

	after := accelHedgeUnknown
	if bps := a.nodes.median(src.hosts); bps > 0 {
		after = max(accelHedgeFloor, 3*time.Duration(float64(len(dst))/bps*float64(time.Second)))
	}
	tick := time.NewTicker(accelHedgeTick)
	defer tick.Stop()
	began := time.Now()

	var (
		hdone   chan getResult // nil until a hedge runs
		hcancel context.CancelFunc
		hbuf    []byte
		hfrom   int
		hedged  bool
	)
	// takeHedge splices the hedge's bytes in after the primary has let go of
	// dst, noting only those the primary had not noted.
	takeHedge := func(pn, hn int) int {
		copy(dst[hfrom:hfrom+hn], hbuf[:hn])
		if src.note != nil && hfrom+hn > pn {
			src.note(hfrom + hn - pn)
		}
		return hfrom + hn
	}
	for {
		select {
		case p := <-pdone:
			if hdone == nil || p.err == nil {
				if hdone != nil {
					hcancel()
					<-hdone
				}
				return p.n, p.err
			}
			h := <-hdone
			if h.err == nil || hfrom+h.n > p.n {
				return takeHedge(p.n, h.n), h.err
			}
			return p.n, p.err
		case h := <-hdone:
			if h.err != nil {
				hdone = nil // the primary goes on alone
				continue
			}
			pcancel(errAccelStall) // another host finished the remaining bytes first
			p := <-pdone
			return takeHedge(p.n, h.n), nil
		case <-tick.C:
			if hedged || !hedgeable() || time.Since(began) < after {
				continue
			}
			hedged = true
			j := a.nodes.pick(src.hosts, i, true)
			if j == i {
				a.nodes.release(src.hosts[j])
				continue
			}
			hfrom = int(pgot.Load())
			hbuf = make([]byte, len(dst)-hfrom)
			var hctx context.Context
			hctx, hcancel = context.WithCancel(ctx)
			defer hcancel()
			hdone = make(chan getResult, 1)
			go func(done chan getResult) {
				n, err := a.get(hctx, src, j, from+int64(hfrom), hbuf, nil, nil)
				done <- getResult{n, err}
			}(hdone)
		}
	}
}

// get reads dst from src's URL i at from, over a connection pick counted,
// and reports how it went to the host table. It returns how many bytes of
// dst arrived, in order, before any error.
func (a *DASHAccel) get(ctx context.Context, src *ripSource, i int, from int64, dst []byte, progress *atomic.Int64, note func(int)) (int, error) {
	host := src.hosts[i]
	a.noteHost(host)
	a.active.Add(1)
	defer a.active.Add(-1)
	actx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(accelTTFB, func() { cancel(errAccelStall) })
	defer timer.Stop()
	began := time.Now()

	n, err := a.read(actx, src, i, from, dst, func(k int) {
		timer.Reset(accelIdle)
		if progress != nil {
			progress.Add(int64(k))
		}
		if note != nil {
			note(k)
		}
	}, timer)
	if err != nil && errors.Is(context.Cause(actx), errAccelStall) && ctx.Err() == nil {
		err = errAccelStall
	}
	a.nodes.finish(host, n, time.Since(began), err, ctx.Err() != nil && context.Cause(ctx) != errAccelStall)
	return n, err
}

func (a *DASHAccel) read(ctx context.Context, src *ripSource, i int, from int64, dst []byte, onRead func(int), timer *time.Timer) (int, error) {
	to := from + int64(len(dst)) - 1
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.urls[i], nil)
	if err != nil {
		return 0, err
	}
	for k, v := range src.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to))
	resp, err := a.client(src.client).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return 0, fmt.Errorf("media: DASH host %s: HTTP %d", src.hosts[i], resp.StatusCode)
	}
	s, e, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
	if !ok || s != from || e != to {
		return 0, fmt.Errorf("media: DASH host %s sent %q for bytes %d-%d", src.hosts[i], resp.Header.Get("Content-Range"), from, to)
	}
	if src.total != nil {
		src.total(total)
	}
	timer.Reset(accelIdle)
	got := 0
	for got < len(dst) {
		n, rerr := resp.Body.Read(dst[got:])
		if n > 0 {
			got += n
			a.wire.Add(int64(n))
			onRead(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return got, rerr
		}
	}
	if got < len(dst) {
		return got, io.ErrUnexpectedEOF
	}
	return got, nil
}

// accelNode is what the playbacks have learned of one CDN host.
type accelNode struct {
	bps       float64 // per connection, smoothed; 0 = not measured
	inflight  int
	fails     int // in a row
	coolUntil time.Time
	observed  time.Time
}

// nodeTable is every host's accelNode, kept across playbacks: a host that
// was fast or refused the last video is likely to do so again.
type nodeTable struct {
	preferred string
	ranked    bool
	mu        sync.Mutex
	m         map[string]*accelNode
}

var accelNodes = nodeTable{m: map[string]*accelNode{}}

func (t *nodeTable) node(host string) *accelNode {
	n := t.m[host]
	if n == nil {
		n = &accelNode{}
		t.m[host] = n
	}
	return n
}

// medianLocked is the median measured speed of hosts, 0 if none is measured.
func (t *nodeTable) medianLocked(hosts []string) float64 {
	var v []float64
	for _, h := range hosts {
		if n := t.m[h]; n != nil && n.bps > 0 {
			v = append(v, n.bps)
		}
	}
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	return v[len(v)/2]
}

func (t *nodeTable) median(hosts []string) float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.medianLocked(hosts)
}

// pick chooses which of hosts serves the next request and counts the
// connection on it. A host never measured and idle goes first, to measure
// it, unless hedge asks for the fastest known. avoid is taken only when no
// other host is left; a cooling host only when every host is cooling, the
// one that recovers first.
func (t *nodeTable) pick(hosts []string, avoid int, hedge bool) int {
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	// Keep unknown hosts in reserve while any ranked host is healthy.
	warm := false
	if t.ranked {
		for i, h := range hosts {
			if n := t.m[h]; i != avoid && n != nil && n.bps > 0 && n.fails == 0 {
				warm = true
				break
			}
		}
	}
	best, bestScore := -1, -1.0
	cool, coolAt := 0, time.Time{}
	for i, h := range hosts {
		n := t.node(h)
		if now.Before(n.coolUntil) {
			if coolAt.IsZero() || n.coolUntil.Before(coolAt) {
				cool, coolAt = i, n.coolUntil
			}
			continue
		}
		var score float64
		switch {
		case i == avoid:
			score = 0
		case warm && (n.bps == 0 || n.fails > 0):
			score = 0
		case h == t.preferred && n.fails == 0:
			score = math.Inf(1)
		case n.bps == 0 && n.inflight == 0 && !hedge:
			score = math.Inf(1)
		case n.bps == 0:
			score = float64(accelPrior) / (1 + float64(n.inflight))
		default:
			score = n.bps / (1 + 0.5*float64(n.inflight))
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 {
		best = cool
	}
	t.node(hosts[best]).inflight++
	return best
}

// release undoes a pick whose request never ran.
func (t *nodeTable) release(host string) {
	t.mu.Lock()
	t.node(host).inflight--
	t.mu.Unlock()
}

// finish records a request: its speed, when it read enough to tell, and a
// cooldown, doubling, when the host failed it. A request its caller gave up
// on was not the host's fault.
func (t *nodeTable) finish(host string, n int, took time.Duration, err error, gaveUp bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	nd := t.node(host)
	nd.inflight--
	if n >= accelSampleMin && took > 0 && (err == nil || took >= 500*time.Millisecond) {
		s := float64(n) / took.Seconds()
		if nd.bps == 0 {
			nd.bps = s
		} else {
			nd.bps = 0.7*nd.bps + 0.3*s
		}
	}
	switch {
	case err == nil:
		if n >= accelSampleMin || nd.fails > 0 {
			nd.observed = time.Now()
		}
		nd.fails, nd.coolUntil = 0, time.Time{}
	case gaveUp:
	default:
		nd.observed = time.Now()
		nd.fails++
		nd.coolUntil = time.Now().Add(min(accelCoolBase<<min(nd.fails-1, 8), accelCoolMax))
	}
}

func (t *nodeTable) stats(hosts []string, now time.Time) []DASHNodeStat {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]DASHNodeStat, 0, len(hosts))
	for _, h := range hosts {
		n := t.node(h)
		out = append(out, DASHNodeStat{Host: h, Observed: n.observed, Failed: n.fails > 0, Mbps: n.bps * 8 / 1e6, Cooling: now.Before(n.coolUntil)})
	}
	return out
}

// slotPool is the connections a DASHAccel may hold at once. The player's
// requests are served first; fetches ahead hold at most bgCap.
type slotPool struct {
	mu        sync.Mutex
	free      int
	videoFree int // leave one slot for audio even while every video chunk is slow
	bg        int
	bgCap     int
	queue     []*slotWaiter
}

type slotWaiter struct {
	video  bool
	urgent *atomic.Bool
	grant  chan bool // true: granted as background
}

func isUrgent(u *atomic.Bool) bool { return u == nil || u.Load() }

func (s *slotPool) acquire(ctx context.Context, urgent *atomic.Bool, video bool) (func(), error) {
	s.mu.Lock()
	bg := !isUrgent(urgent)
	if s.free > 0 && (!video || s.videoFree > 0) && (!bg || s.bg < s.bgCap) {
		s.take(bg, video)
		s.mu.Unlock()
		return func() { s.release(bg, video) }, nil
	}
	w := &slotWaiter{urgent: urgent, video: video, grant: make(chan bool, 1)}
	s.queue = append(s.queue, w)
	s.mu.Unlock()
	select {
	case bg := <-w.grant:
		return func() { s.release(bg, video) }, nil
	case <-ctx.Done():
		s.mu.Lock()
		if i := slices.Index(s.queue, w); i >= 0 {
			s.queue = slices.Delete(s.queue, i, i+1)
			s.mu.Unlock()
			return nil, ctx.Err()
		}
		s.mu.Unlock()
		s.release(<-w.grant, video) // granted as ctx ended
		return nil, ctx.Err()
	}
}

func (s *slotPool) take(bg, video bool) {
	s.free--
	if video {
		s.videoFree--
	}
	if bg {
		s.bg++
	}
}

func (s *slotPool) release(bg, video bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.free++
	if video {
		s.videoFree++
	}
	if bg {
		s.bg--
	}
	s.grantLocked()
}

// kick grants what free slots it can, after a waiter turned urgent.
func (s *slotPool) kick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grantLocked()
}

// grantLocked hands free slots to waiters: urgent ones first, in order.
func (s *slotPool) grantLocked() {
	for s.free > 0 {
		eligible := func(w *slotWaiter) bool { return !w.video || s.videoFree > 0 }
		i := slices.IndexFunc(s.queue, func(w *slotWaiter) bool { return eligible(w) && isUrgent(w.urgent) })
		bgGrant := i < 0
		if bgGrant && s.bg < s.bgCap {
			i = slices.IndexFunc(s.queue, eligible)
		}
		if i < 0 {
			return
		}
		w := s.queue[i]
		s.queue = slices.Delete(s.queue, i, i+1)
		s.take(bgGrant, w.video)
		w.grant <- bgGrant
	}
}

// aheadCache holds the video subsegments fetched ahead of the player.
type aheadCache struct {
	mu      sync.Mutex
	entries map[int]*aheadEntry
}

type aheadEntry struct {
	urgent atomic.Bool // the player waits on it
	done   chan struct{}
	data   []byte // set before done closes
	err    error
	size   int64
	cancel context.CancelFunc
	held   bool // counted in DASHAccel.ready; guarded by aheadCache.mu
}

func (c *aheadCache) dropLocked(a *DASHAccel, k int, e *aheadEntry) {
	e.cancel()
	if e.held {
		a.ready.Add(-1)
		e.held = false
	}
	delete(c.entries, k)
}

// ripSourceOf is ts as p's rips fetch it.
func (p *dashPlan) ripSourceOf(ts *dashTrackState) *ripSource {
	return &ripSource{
		videoWithAudio: ts == p.video && p.audio != nil,
		client:         p.client,
		headers:        p.headers,
		urls:           ts.track.URLs,
		hosts:          ts.hosts,
		note:           p.noteBytes,
		total:          ts.setTotalSize,
	}
}

// aheadSeg is the video subsegment holding all of [start, end], or -1: only
// such a request is answered from, and moves, the cache.
func (p *dashPlan) aheadSeg(ts *dashTrackState, start, end int64) int {
	if ts.ahead == nil || ts.sidx == nil {
		return -1
	}
	refs := ts.sidx.Refs
	i := sort.Search(len(refs), func(i int) bool { return int64(refs[i].Offset+refs[i].Size) > start })
	if i == len(refs) || int64(refs[i].Offset) > start || end >= int64(refs[i].Offset+refs[i].Size) {
		return -1
	}
	return i
}

// fromAhead answers [start, end] of subsegment seg from the cache, waiting
// for it, first in line, if it is still on its way.
func (p *dashPlan) fromAhead(ctx context.Context, ts *dashTrackState, seg int, start, end int64) ([]byte, bool) {
	c := ts.ahead
	c.mu.Lock()
	// Free bandwidth for a forward seek before fetching its target. A
	// concurrent player request may still be reading an earlier segment.
	for k, entry := range c.entries {
		if k < seg && !entry.held && !entry.urgent.Load() {
			c.dropLocked(p.accel, k, entry)
		}
	}
	e := c.entries[seg]
	if e != nil {
		e.urgent.Store(true)
	}
	c.mu.Unlock()
	if e == nil {
		return nil, false
	}
	p.accel.slots.kick()
	select {
	case <-e.done:
	case <-ctx.Done():
		return nil, false
	}
	if e.err != nil {
		return nil, false
	}
	off := int64(ts.sidx.Refs[seg].Offset)
	return bytes.Clone(e.data[start-off : end-off+1]), true // callers decrypt and patch in place
}

// lookahead moves the cache to the player at seg: subsegments behind it or
// past the lookahead go (a seek), the next ones are fetched.
func (p *dashPlan) lookahead(ts *dashTrackState, seg int) {
	a := p.accel
	if a.ctx.Err() != nil || a.lookahead <= 0 {
		return
	}
	refs := ts.sidx.Refs
	last := min(seg+a.lookahead, len(refs)-1)
	c := ts.ahead
	c.mu.Lock()
	defer c.mu.Unlock()
	var held int64
	for k, e := range c.entries {
		if k < seg || k > last {
			c.dropLocked(a, k, e)
			continue
		}
		held += e.size
	}
	for k := seg + 1; k <= last; k++ {
		if c.entries[k] != nil {
			continue
		}
		size := int64(refs[k].Size)
		if size > dashMaxSubsegBytes || held+size > accelAheadBudget {
			break
		}
		held += size
		ctx, cancel := context.WithCancel(a.ctx)
		e := &aheadEntry{done: make(chan struct{}), size: size, cancel: cancel}
		c.entries[k] = e
		go p.fetchAhead(ctx, ts, k, e)
	}
}

func (p *dashPlan) fetchAhead(ctx context.Context, ts *dashTrackState, k int, e *aheadEntry) {
	defer e.cancel()
	start := int64(ts.sidx.Refs[k].Offset)
	buf := make([]byte, 0, e.size)
	err := p.accel.rip(ctx, p.ripSourceOf(ts), start, start+e.size-1, &e.urgent, func(b []byte) error {
		buf = append(buf, b...)
		return nil
	})
	c := ts.ahead
	c.mu.Lock()
	e.data, e.err = buf, err
	if c.entries[k] == e {
		if err == nil {
			e.held = true
			p.accel.ready.Add(1)
		} else {
			delete(c.entries, k) // a later lookahead may try again
		}
	}
	c.mu.Unlock()
	close(e.done)
}

// fetchAccel is fetchRangeFailover through p.accel.
func (p *dashPlan) fetchAccel(ctx context.Context, ts *dashTrackState, start, end int64) ([]byte, error) {
	seg := p.aheadSeg(ts, start, end)
	if seg >= 0 {
		if b, ok := p.fromAhead(ctx, ts, seg, start, end); ok {
			p.lookahead(ts, seg)
			return b, nil
		}
	}
	buf := make([]byte, 0, end-start+1)
	err := p.accel.rip(ctx, p.ripSourceOf(ts), start, end, nil, func(b []byte) error {
		buf = append(buf, b...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if seg >= 0 {
		p.lookahead(ts, seg)
	}
	return buf, nil
}

// serveAccel answers a GET for bytes of a clear track through p.accel, the
// bytes going out as each chunk arrives in order. It reports false, having
// written nothing, where the plain proxy should answer instead.
func (p *dashPlan) serveAccel(ctx context.Context, w http.ResponseWriter, r *http.Request, ts *dashTrackState, contentType string) bool {
	total := ts.getTotalSize()
	if total <= 0 {
		return false
	}
	start, end, partial, ok := parseSingleByteRange(r.Header.Get("Range"), total)
	if !ok {
		return false
	}
	seg := p.aheadSeg(ts, start, end)
	if seg >= 0 {
		if b, ok := p.fromAhead(ctx, ts, seg, start, end); ok {
			writeRangeHeaders(w, contentType, start, end, total, partial)
			_, _ = w.Write(b)
			p.lookahead(ts, seg)
			return true
		}
	}
	wrote := false
	err := p.accel.rip(ctx, p.ripSourceOf(ts), start, end, nil, func(b []byte) error {
		if !wrote {
			writeRangeHeaders(w, contentType, start, end, total, partial)
			wrote = true
		}
		_, err := w.Write(b)
		return err
	})
	if err == nil && seg >= 0 {
		p.lookahead(ts, seg)
	}
	return wrote || ctx.Err() != nil
}

func writeRangeHeaders(w http.ResponseWriter, contentType string, start, end, total int64, partial bool) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	h.Set("Cache-Control", "no-store")
	if !partial {
		w.WriteHeader(http.StatusOK)
		return
	}
	h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	w.WriteHeader(http.StatusPartialContent)
}
