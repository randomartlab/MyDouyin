package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type errReadCloser struct {
	err    error
	closed atomic.Bool
}

func (e *errReadCloser) Read([]byte) (int, error) { return 0, e.err }
func (e *errReadCloser) Close() error {
	e.closed.Store(true)
	return nil
}

func TestStreamProxyEnsureLoopbackAliveRebindsAfterClose(t *testing.T) {
	payload := "rebound-loopback-stream-payload"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Now(), strings.NewReader(payload))
	}))
	defer upstream.Close()

	p := &streamProxy{
		routes: make(map[string]*proxyRoute),
		client: upstream.Client(),
	}
	t.Cleanup(func() {
		p.mu.Lock()
		srv, ln := p.srv, p.ln
		p.mu.Unlock()
		if srv != nil {
			_ = srv.Close()
		}
		if ln != nil {
			_ = ln.Close()
		}
	})

	addr1, err := p.EnsureLoopbackAlive()
	if err != nil || addr1 == "" {
		t.Fatalf("initial EnsureLoopbackAlive: addr=%q err=%v", addr1, err)
	}
	if err := probeLoopbackProxy(addr1, time.Second); err != nil {
		t.Fatalf("initial /_health probe failed: %v", err)
	}

	// Simulate XNU socket reclamation during iOS background suspension by
	// closing the underlying listener.
	p.mu.RLock()
	oldLn := p.ln
	p.mu.RUnlock()
	if oldLn == nil {
		t.Fatal("expected active listener on streamProxy")
	}
	_ = oldLn.Close()
	if err := probeLoopbackProxy(addr1, 250*time.Millisecond); err == nil {
		t.Fatalf("expected /_health to fail after listener close on %s", addr1)
	}

	// Case 1: previous port is free -> rebinds cleanly and answers /_health.
	addr2, err := p.EnsureLoopbackAlive()
	if err != nil || addr2 == "" {
		t.Fatalf("EnsureLoopbackAlive after close: addr=%q err=%v", addr2, err)
	}
	if err := probeLoopbackProxy(addr2, time.Second); err != nil {
		t.Fatalf("recovered /_health probe on %s failed: %v", addr2, err)
	}

	// Case 2: previous port is occupied -> falls back to an ephemeral port.
	p.mu.RLock()
	ln2 := p.ln
	p.mu.RUnlock()
	_ = ln2.Close()
	blocker, err := net.Listen("tcp4", addr2)
	if err != nil {
		t.Fatalf("occupy previous port %s: %v", addr2, err)
	}
	defer blocker.Close()

	addr3, err := p.EnsureLoopbackAlive()
	if err != nil || addr3 == "" {
		t.Fatalf("EnsureLoopbackAlive with occupied port: addr=%q err=%v", addr3, err)
	}
	if addr3 == addr2 {
		t.Fatalf("expected new ephemeral port when %s is occupied", addr2)
	}
	if err := probeLoopbackProxy(addr3, time.Second); err != nil {
		t.Fatalf("fallback /_health probe on %s failed: %v", addr3, err)
	}

	pu, rel, err := p.register(context.Background(), upstream.URL+"/clip.mp4", nil, true)
	if err != nil {
		t.Fatalf("register after rebind: %v", err)
	}
	defer rel()
	if !strings.Contains(pu, addr3) {
		t.Fatalf("proxy URL %q does not use rebound addr %q", pu, addr3)
	}
	if got := getText(t, pu); got != payload {
		t.Fatalf("stream after rebind = %q, want %q", got, payload)
	}
}

func TestStreamProxyHeadRestZeroByteErrorFallsBackToRange(t *testing.T) {
	total := vodHeadCacheSize + 16*1024
	file := make([]byte, total)
	for i := range file {
		file[i] = byte((i*31 + 7) & 0xff)
	}
	var rangeReqs atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rng := r.Header.Get("Range"); rng != "" && rng != "bytes=0-" {
			rangeReqs.Add(1)
		}
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "clip.mp4", time.Unix(1700000000, 0), bytes.NewReader(file))
	}))
	defer upstream.Close()

	t.Run("range starting at headLen falls back without premature headers", func(t *testing.T) {
		pu, rel, err := localProxy.registerOptions(context.Background(), upstream.URL+"/clip.mp4", StreamOptions{
			Client: upstream.Client(),
		}, true)
		if err != nil {
			t.Fatalf("register: %v", err)
		}
		defer rel()

		route := localProxy.routeOf(pu)
		dead := &errReadCloser{err: errors.New("simulated ECONNRESET after backgrounding")}
		route.mu.Lock()
		if route.headRest != nil {
			_ = route.headRest.Close()
		}
		route.headRest = dead
		route.headRestAt = int64(len(route.headData))
		route.mu.Unlock()

		beforeRanges := rangeReqs.Load()
		tailStart := vodHeadCacheSize
		tailEnd := total - 1
		req, _ := http.NewRequest(http.MethodGet, pu, nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", tailStart, tailEnd))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET tail range: %v", err)
		}
		got, rerr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if rerr != nil {
			t.Fatalf("read tail range: %v", rerr)
		}
		if resp.StatusCode != http.StatusPartialContent {
			t.Fatalf("status = %d, want 206", resp.StatusCode)
		}
		if !bytes.Equal(got, file[tailStart:tailEnd+1]) {
			t.Fatalf("tail bytes mismatch: got %d bytes, want %d", len(got), tailEnd-tailStart+1)
		}
		if !dead.closed.Load() {
			t.Fatal("dead headRest was not closed")
		}
		if rangeReqs.Load() <= beforeRanges {
			t.Fatal("expected fallback upstream Range request after dead headRest")
		}
	})

	t.Run("SuspendLoopback drops headRest while preserving route for resume reads", func(t *testing.T) {
		pu, rel, err := localProxy.registerOptions(context.Background(), upstream.URL+"/clip.mp4", StreamOptions{
			Client: upstream.Client(),
		}, true)
		if err != nil {
			t.Fatalf("register: %v", err)
		}
		defer rel()

		route := localProxy.routeOf(pu)
		probeRest := &errReadCloser{err: errors.New("should have been closed on suspend")}
		route.mu.Lock()
		if route.headRest != nil {
			_ = route.headRest.Close()
		}
		route.headRest = probeRest
		route.headRestAt = int64(len(route.headData))
		route.mu.Unlock()

		SuspendLoopback()

		if !probeRest.closed.Load() {
			t.Fatal("SuspendLoopback did not close active headRest")
		}
		if localProxy.routeOf(pu) == nil {
			t.Fatal("SuspendLoopback deleted registered route")
		}
		got := get(t, pu)
		if !bytes.Equal(got, file) {
			t.Fatalf("full GET after SuspendLoopback: got %d bytes, want %d", len(got), len(file))
		}
	})
}

func TestExposeCoreProxyIOSRewritesHEV1ToHVC1(t *testing.T) {
	oldPassthrough := coreVODPassthrough
	oldRewrite := rewriteHEV1
	coreVODPassthrough = false
	rewriteHEV1 = true
	t.Cleanup(func() {
		coreVODPassthrough = oldPassthrough
		rewriteHEV1 = oldRewrite
	})

	ftyp := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 2, 0, 'i', 's', 'o', 'm', 'i', 's', 'o', '2'}
	src := bytes.Repeat([]byte{'a'}, vodHeadCacheSize+4096)
	copy(src, ftyp)
	copy(src[128:], testStsd("hev1", "dvhe"))
	tailAt := vodHeadCacheSize - 16
	copy(src[tailAt:], testStsd("hev1"))

	want := bytes.Clone(src)
	copy(want[128:], testStsd("hvc1", "dvh1"))
	copy(want[tailAt:], testStsd("hvc1"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "hevc.mp4", time.Unix(1700000000, 0), bytes.NewReader(src))
	}))
	defer srv.Close()

	u, rel, err := ExposeCoreProxy(context.Background(), srv.URL+"/hevc.mp4", StreamOptions{}, true)
	if err != nil {
		t.Fatalf("ExposeCoreProxy iOS VOD: %v", err)
	}
	defer rel()

	route := localProxy.routeOf(u)
	if route == nil {
		t.Fatal("expected active route")
	}
	if route.passthrough {
		t.Fatal("expected passthrough=false for iOS VOD")
	}
	if !route.renamesHEV1("/stream.mp4", "video/mp4") {
		t.Fatal("expected route.renamesHEV1=true for iOS VOD MP4")
	}

	got := get(t, u)
	if !bytes.Equal(got, want) {
		t.Fatal("ExposeCoreProxy iOS VOD did not rewrite hev1/dvhe to hvc1/dvh1")
	}
}
