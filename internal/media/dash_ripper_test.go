package media

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// rangeLog records the Range headers one test CDN host was asked for.
type rangeLog struct {
	mu     sync.Mutex
	ranges []string
}

func (l *rangeLog) add(r string) {
	l.mu.Lock()
	l.ranges = append(l.ranges, r)
	l.mu.Unlock()
}

func (l *rangeLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.ranges...)
}

func (l *rangeLog) has(r string) bool {
	for _, x := range l.list() {
		if x == r {
			return true
		}
	}
	return false
}

// accelHost serves data with Range support, logging each request; serve,
// when set, answers instead.
func accelHost(t *testing.T, data []byte, serve func(w http.ResponseWriter, r *http.Request) bool) (*httptest.Server, *rangeLog) {
	t.Helper()
	log := &rangeLog{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r.Header.Get("Range"))
		if serve != nil && serve(w, r) {
			return
		}
		http.ServeContent(w, r, "v.m4s", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(srv.Close)
	return srv, log
}

// gauge counts the requests a set of test hosts serve at once.
type gauge struct{ cur, peak atomic.Int32 }

func (g *gauge) enter() {
	n := g.cur.Add(1)
	for p := g.peak.Load(); n > p && !g.peak.CompareAndSwap(p, n); p = g.peak.Load() {
	}
}

// slowHost is accelHost taking 20 ms over each request, counted in g.
func slowHost(t *testing.T, data []byte, g *gauge) (*httptest.Server, *rangeLog) {
	return accelHost(t, data, func(w http.ResponseWriter, r *http.Request) bool {
		g.enter()
		defer g.cur.Add(-1)
		time.Sleep(20 * time.Millisecond)
		return false
	})
}

func accelBlob(n int, seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// buildBigDASHVideo is a video-only DASH file of segs subsegments of about
// segBytes each, with its init and index ranges.
func buildBigDASHVideo(segs, segBytes int) (file []byte, initR, idxR string) {
	vInit := makeSynthVideoInit(16000, 0)
	var frags [][]byte
	var refs []struct{ size, dur uint32 }
	for i := range segs {
		nal := append([]byte{0x65, 0x88}, accelBlob(segBytes, uint64(i+1))...)
		f := makeSynthFragment(1, uint64(i)*16000, []synthSample{{dur: 16000, data: makeAVCCSample(nal)}})
		frags = append(frags, f)
		refs = append(refs, struct{ size, dur uint32 }{uint32(len(f)), 16000})
	}
	sidx := makeSynthSIDX(0, 16000, 0, 0, refs)
	file = append(append([]byte{}, vInit...), sidx...)
	for _, f := range frags {
		file = append(file, f...)
	}
	return file, fmt.Sprintf("0-%d", len(vInit)-1), fmt.Sprintf("%d-%d", len(vInit), len(vInit)+len(sidx)-1)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func segRange(t *testing.T, base string, k int) (rng string, off, n int64) {
	t.Helper()
	_, vm3u8 := httpGetRange(t, base+"video.m3u8", "")
	_, segs := hlsByteRanges(t, string(vm3u8))
	if k >= len(segs) {
		t.Fatalf("segment %d of %d", k, len(segs))
	}
	off, n = segs[k][0], segs[k][1]
	return fmt.Sprintf("%d-%d", off, off+n-1), off, n
}

// A player reading through an accelerated plan gets the file byte for byte,
// while the bytes come from every one of the track's hosts.
func TestDASHAccelSpreadsRangesOverHosts(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("split fMP4 HLS is only default on non-Windows platforms")
	}
	file, initR, idxR := buildBigDASHVideo(4, 1500<<10)
	var urls []string
	var logs []*rangeLog
	var first *httptest.Server
	g := &gauge{}
	for range 4 {
		srv, log := slowHost(t, file, g)
		if first == nil {
			first = srv
		}
		urls = append(urls, srv.URL+"/v.m4s")
		logs = append(logs, log)
	}
	accel := NewDASHAccel(DASHAccelConfig{Conns: 6, Lookahead: -1})
	t.Cleanup(accel.Close)
	base := registerTestDASH(t, first, &DASHSource{
		Video: DASHTrack{URLs: urls, InitRange: initR, IndexRange: idxR, Codecs: "avc1.64001f", Width: 1920, Height: 1080},
		Accel: accel,
	})

	rng, off, n := segRange(t, base, 1)
	code, body := httpGetRange(t, base+"video.m4s", rng)
	if code != http.StatusPartialContent || !bytes.Equal(body, file[off:off+n]) {
		t.Fatalf("segment 1: HTTP %d, %d bytes, equal=%v", code, len(body), bytes.Equal(body, file[off:off+n]))
	}
	// A range past any one subsegment (video.mp4 above 2×) streams too.
	from, to := int64(777), int64(len(file)-1)
	code, body = httpGetRange(t, base+"video.mp4", fmt.Sprintf("%d-", from))
	if code != http.StatusPartialContent || !bytes.Equal(body, file[from:to+1]) {
		t.Fatalf("open range: HTTP %d, %d bytes of %d, equal=%v", code, len(body), to-from+1, bytes.Equal(body, file[from:to+1]))
	}
	for i, l := range logs {
		if len(l.list()) == 0 {
			t.Errorf("host %d was never asked", i)
		}
	}
	if p := g.peak.Load(); p < 3 {
		t.Errorf("at most %d requests ran at once", p)
	}
}

// A host refusing the file is tried once and then left alone; a connection
// that drops halfway through a chunk resumes where it stopped, on another
// host, and the output is still exact, each byte noted once.
func TestDASHAccelSkipsDeadHostAndResumesDroppedChunk(t *testing.T) {
	t.Parallel()
	data := accelBlob(3<<20, 7)
	dead, deadLog := accelHost(t, data, func(w http.ResponseWriter, r *http.Request) bool {
		http.Error(w, "region blocked", http.StatusForbidden)
		return true
	})
	var drops atomic.Int32
	dropper, dropLog := accelHost(t, data, func(w http.ResponseWriter, r *http.Request) bool {
		var s, e int64
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &s, &e); err != nil {
			return false
		}
		drops.Add(1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(data)))
		w.Header().Set("Content-Length", fmt.Sprint(e-s+1))
		w.WriteHeader(http.StatusPartialContent)
		half := s + (e-s+1)/2
		_, _ = w.Write(data[s:half])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // the connection drops mid-body
	})
	good1, log1 := accelHost(t, data, nil)
	good2, log2 := accelHost(t, data, nil)

	accel := NewDASHAccel(DASHAccelConfig{Conns: 4, Lookahead: -1})
	t.Cleanup(accel.Close)
	urls := []string{dead.URL + "/v", dropper.URL + "/v", good1.URL + "/v", good2.URL + "/v"}
	var noted atomic.Int64
	src := &ripSource{client: http.DefaultClient, urls: urls, hosts: urlHosts(urls), note: func(n int) { noted.Add(int64(n)) }}
	start, end := int64(1000), int64(len(data)-501)
	var out []byte
	if err := accel.rip(context.Background(), src, start, end, nil, func(b []byte) error {
		out = append(out, b...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, data[start:end+1]) {
		t.Fatalf("output differs from the file (%d bytes, want %d)", len(out), end-start+1)
	}
	if got, want := noted.Load(), end-start+1; got != want {
		t.Errorf("noted %d bytes, want %d", got, want)
	}
	deadHits := len(deadLog.list())
	if deadHits < 1 || deadHits > 2 {
		t.Errorf("the 403 host was asked %d times on cold start, want 1..2", deadHits)
	}
	// Once cooled down, subsequent rips must not ask the 403 host at all.
	if err := accel.rip(context.Background(), src, start, start+600<<10, nil, func([]byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if after := len(deadLog.list()); after != deadHits {
		t.Errorf("cooled 403 host was asked again after cooldown (%d -> %d)", deadHits, after)
	}
	if drops.Load() == 0 {
		t.Fatal("the dropping host was never asked")
	}
	// Each dropped chunk resumes on a good host at the byte the drop stopped
	// at, not from the chunk's start.
	good := append(log1.list(), log2.list()...)
	for _, r := range dropLog.list() {
		var s, e int64
		fmt.Sscanf(r, "bytes=%d-%d", &s, &e)
		want := fmt.Sprintf("bytes=%d-%d", s+(e-s+1)/2, e)
		if !slices.Contains(good, want) {
			t.Errorf("dropped %s did not resume as %s: %v", r, want, good)
		}
	}
}

// A last chunk crawling on a slow host is raced on a fast one; the fast copy
// wins, long before the slow host would finish, and no byte is noted twice.
func TestDASHAccelHedgesStraggler(t *testing.T) {
	oldFloor, oldUnknown := accelHedgeFloor, accelHedgeUnknown
	accelHedgeFloor, accelHedgeUnknown = 50*time.Millisecond, 150*time.Millisecond
	t.Cleanup(func() { accelHedgeFloor, accelHedgeUnknown = oldFloor, oldUnknown })

	data := accelBlob(300<<10, 11)
	slow, _ := accelHost(t, data, func(w http.ResponseWriter, r *http.Request) bool {
		var s, e int64
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &s, &e)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(data)))
		w.Header().Set("Content-Length", fmt.Sprint(e-s+1))
		w.WriteHeader(http.StatusPartialContent)
		for p := s; p <= e; p += 4 << 10 { // 4 KiB every 50 ms: 80 KiB/s
			_, err := w.Write(data[p:min(p+4<<10, e+1)])
			if err != nil {
				return true
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return true
			case <-time.After(50 * time.Millisecond):
			}
		}
		return true
	})
	fast, fastLog := accelHost(t, data, nil)

	accel := NewDASHAccel(DASHAccelConfig{Conns: 2, Lookahead: -1})
	t.Cleanup(accel.Close)
	urls := []string{slow.URL + "/v", fast.URL + "/v"}
	var noted atomic.Int64
	src := &ripSource{client: http.DefaultClient, urls: urls, hosts: urlHosts(urls), note: func(n int) { noted.Add(int64(n)) }}
	began := time.Now()
	var out []byte
	if err := accel.rip(context.Background(), src, 0, int64(len(data)-1), nil, func(b []byte) error {
		out = append(out, b...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	took := time.Since(began)
	if !bytes.Equal(out, data) {
		t.Fatal("output differs from the file")
	}
	if took > 2*time.Second { // the slow host alone takes about 3.7 s
		t.Errorf("took %v: the straggler was not hedged", took)
	}
	if len(fastLog.list()) == 0 {
		t.Error("the fast host never got the hedge")
	}
	if got := noted.Load(); got != int64(len(data)) {
		t.Errorf("noted %d bytes, want %d", got, len(data))
	}
}

func TestDASHAccelSplitAudioWhileVideoIsSlow(t *testing.T) {
	t.Parallel()
	video, vi, vx := buildBigDASHVideo(1, 3<<20)
	_, audio, _, _, ai, ax := buildSynthDASHFiles()
	var slow atomic.Bool
	unblock := make(chan struct{})
	v, requests := accelHost(t, video, func(w http.ResponseWriter, r *http.Request) bool {
		if slow.Load() {
			select {
			case <-unblock:
			case <-r.Context().Done():
			}
		}
		return false
	})
	a, _ := accelHost(t, audio, nil)
	accel := NewDASHAccel(DASHAccelConfig{})
	defer accel.Close()
	p, err := newDASHPlan(t.Context(), v.Client(), &DASHSource{
		Video:          DASHTrack{URLs: []string{v.URL}, InitRange: vi, IndexRange: vx},
		Audio:          &DASHTrack{URLs: []string{a.URL}, InitRange: ai, IndexRange: ax},
		ForceMuxedFMP4: true,
		Accel:          accel,
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := len(requests.list())
	slow.Store(true)
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		p.serve(t.Context(), w, httptest.NewRequest("GET", "/vseg_0.m4s", nil), "vseg_0.m4s")
		done <- w.Code
	}()
	defer func() {
		close(unblock)
		if code := <-done; code != http.StatusOK {
			t.Errorf("video returned HTTP %d", code)
		}
	}()
	waitFor(t, "parallel video requests", func() bool { return len(requests.list())-before >= accelDefaultConns-1 })
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	p.serve(ctx, w, httptest.NewRequest("GET", "/audio.ts", nil), "audio.ts")
	if w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatalf("audio blocked behind %d video requests: HTTP %d", len(requests.list())-before, w.Code)
	}
}

// After the player reads a video subsegment, the next ones are fetched
// before it asks; asking then costs no request upstream. A seek drops what
// was fetched behind it, and a closed accelerator fetches nothing ahead.
func TestDASHAccelFetchesAheadOfPlayer(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("split fMP4 HLS is only default on non-Windows platforms")
	}
	file, initR, idxR := buildBigDASHVideo(6, 300<<10)
	srv, log := accelHost(t, file, nil)
	accel := NewDASHAccel(DASHAccelConfig{Conns: 4, Lookahead: 2})
	base := registerTestDASH(t, srv, &DASHSource{
		Video: DASHTrack{URLs: []string{srv.URL + "/v.m4s"}, InitRange: initR, IndexRange: idxR, Codecs: "avc1.64001f"},
		Accel: accel,
	})
	asked := func(off, n int64) bool { return log.has(fmt.Sprintf("bytes=%d-%d", off, off+n-1)) }

	rng0, _, _ := segRange(t, base, 0)
	if code, _ := httpGetRange(t, base+"video.m4s", rng0); code != http.StatusPartialContent {
		t.Fatalf("segment 0: HTTP %d", code)
	}
	_, off1, n1 := segRange(t, base, 1)
	_, off2, n2 := segRange(t, base, 2)
	waitFor(t, "segments 1 and 2 fetched ahead", func() bool { return accel.Stats().Prefetched == 2 })
	if !asked(off1, n1) || !asked(off2, n2) {
		t.Fatalf("upstream was not asked for segments 1 and 2: %v", log.list())
	}

	before := len(log.list())
	rng1, _, _ := segRange(t, base, 1)
	code, body := httpGetRange(t, base+"video.m4s", rng1)
	if code != http.StatusPartialContent || !bytes.Equal(body, file[off1:off1+n1]) {
		t.Fatalf("segment 1 from the cache: HTTP %d, equal=%v", code, bytes.Equal(body, file[off1:off1+n1]))
	}
	for _, r := range log.list()[before:] {
		if r == fmt.Sprintf("bytes=%d-%d", off1, off1+n1-1) {
			t.Fatal("segment 1 was fetched again though it was held")
		}
	}

	rng5, off5, n5 := segRange(t, base, 5) // seek to the end
	if code, body := httpGetRange(t, base+"video.m4s", rng5); code != http.StatusPartialContent || !bytes.Equal(body, file[off5:off5+n5]) {
		t.Fatalf("segment 5: HTTP %d", code)
	}
	waitFor(t, "the cache dropped what the seek left behind", func() bool { return accel.Stats().Prefetched == 0 })

	accel.Close()
	_, off4, n4 := segRange(t, base, 4)
	rng3, _, _ := segRange(t, base, 3)
	if code, _ := httpGetRange(t, base+"video.m4s", rng3); code != http.StatusPartialContent {
		t.Fatalf("segment 3 after Close: HTTP %d", code)
	}
	time.Sleep(200 * time.Millisecond)
	if asked(off4, n4) {
		t.Fatal("a closed accelerator fetched ahead")
	}
}

func TestDASHAccelSeekReleasesSlowPrefetch(t *testing.T) {
	t.Parallel()
	file, initR, idxR := buildBigDASHVideo(6, 32<<10)
	_, idxEnd, _ := ParseByteRange(idxR)
	segSize := (int64(len(file)) - idxEnd - 1) / 6
	var waiting atomic.Bool
	srv, _ := accelHost(t, file, func(w http.ResponseWriter, r *http.Request) bool {
		var start int64
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &start)
		if start < idxEnd+1+segSize || start >= idxEnd+1+5*segSize {
			return false
		}
		waiting.Store(true)
		<-r.Context().Done()
		return true
	})
	accel := NewDASHAccel(DASHAccelConfig{Conns: 1})
	defer accel.Close()
	p, err := newDASHPlan(t.Context(), srv.Client(), &DASHSource{
		Video:          DASHTrack{URLs: []string{srv.URL}, InitRange: initR, IndexRange: idxR},
		ForceMuxedFMP4: true,
		Accel:          accel,
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.muxedSegment(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "prefetch after segment 0", waiting.Load)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := p.muxedSegment(ctx, 5); err != nil {
		t.Fatalf("seek waited for skipped segments: %v", err)
	}
}

// The player's requests never queue behind fetches ahead: those hold at
// most half the connections, and a free one goes to the player first.
func TestDASHAccelSlotsServePlayerFirst(t *testing.T) {
	t.Parallel()
	s := &slotPool{free: 2, bgCap: 1}
	var bg atomic.Bool
	ctx := context.Background()
	releaseBG, err := s.acquire(ctx, &bg, false)
	if err != nil {
		t.Fatal(err)
	}
	waiting := make(chan struct{})
	go func() {
		release, err := s.acquire(ctx, &bg, false) // over bgCap: waits
		if err == nil {
			close(waiting)
			release()
		}
	}()
	quick, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	releaseFG, err := s.acquire(quick, nil, false)
	if err != nil {
		t.Fatalf("the player waited behind fetches ahead: %v", err)
	}
	select {
	case <-waiting:
		t.Fatal("a second fetch ahead got a connection past its cap")
	case <-time.After(50 * time.Millisecond):
	}
	releaseFG()
	releaseBG()
	select {
	case <-waiting:
	case <-time.After(time.Second):
		t.Fatal("the waiting fetch ahead never got a connection")
	}
}

func TestDASHAccelHTTPSBaseClientSpeaksHTTP11(t *testing.T) {
	t.Parallel()
	data := accelBlob(128<<10, 19)
	var protoMajor atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protoMajor.Store(int32(r.ProtoMajor))
		http.ServeContent(w, r, "v.m4s", time.Time{}, bytes.NewReader(data))
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)

	baseTr := srv.Client().Transport.(*http.Transport).Clone()
	baseTr.ForceAttemptHTTP2 = true
	base := &http.Client{Transport: baseTr.Clone()}

	accel := NewDASHAccel(DASHAccelConfig{Conns: 2, Lookahead: -1})
	t.Cleanup(accel.Close)
	urls := []string{srv.URL + "/v.m4s"}
	src := &ripSource{client: base, urls: urls, hosts: urlHosts(urls)}

	var out []byte
	if err := accel.rip(context.Background(), src, 0, int64(len(data)-1), nil, func(b []byte) error {
		out = append(out, b...)
		return nil
	}); err != nil {
		t.Fatalf("rip against HTTP/2-capable TLS server: %v", err)
	}
	if !bytes.Equal(out, data) {
		t.Fatalf("output differs from file (%d bytes, want %d)", len(out), len(data))
	}
	if got := protoMajor.Load(); got != 1 {
		t.Errorf("upstream saw HTTP/%d, want HTTP/1", got)
	}
	resp, err := base.Get(srv.URL + "/v.m4s")
	if err != nil {
		t.Fatalf("base client GET after accel: %v", err)
	}
	resp.Body.Close()
	if resp.ProtoMajor != 2 {
		t.Errorf("base client negotiated HTTP/%d after accel cloned it, want HTTP/2", resp.ProtoMajor)
	}
}

func TestDASHAccelWarmRanking(t *testing.T) {
	data := accelBlob(2<<20, 916)
	var blocked atomic.Bool
	fast, hits := accelHost(t, data, func(w http.ResponseWriter, r *http.Request) bool {
		if blocked.Load() {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		return false
	})
	backup, fallback := accelHost(t, data, nil)
	unknown, probes := accelHost(t, data, nil)
	urls := []string{unknown.URL, backup.URL, fast.URL}
	hosts := urlHosts(urls)
	src := &ripSource{urls: urls, hosts: hosts}
	cfg := DASHAccelConfig{Nodes: map[string]DASHNodeStat{hosts[2]: {Mbps: 0.5}, hosts[1]: {Mbps: 0.01}}}
	a := NewDASHAccel(cfg)
	defer a.Close()
	read := func(a *DASHAccel) {
		t.Helper()
		var out bytes.Buffer
		err := a.rip(t.Context(), src, 0, int64(len(data)-1), nil, func(b []byte) error { _, err := out.Write(b); return err })
		if err != nil || !bytes.Equal(out.Bytes(), data) {
			t.Fatalf("read %d bytes: %v", out.Len(), err)
		}
	}
	read(a)
	if len(hits.list()) == 0 || len(fallback.list()) != 0 || len(probes.list()) != 0 {
		t.Fatal("warm start probed other hosts")
	}
	blocked.Store(true)
	read(a)
	if len(fallback.list()) == 0 || len(probes.list()) != 0 || !a.Stats().Nodes[0].Failed {
		t.Fatal("failed host did not yield to ranked backup")
	}
	blocked.Store(false)
	before := len(hits.list())
	cfg.Preferred = hosts[1]
	pinned := NewDASHAccel(cfg)
	defer pinned.Close()
	read(pinned)
	if len(hits.list()) != before || len(probes.list()) != 0 {
		t.Fatal("manual preference ignored")
	}
}
