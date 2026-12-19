package media

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStreamProxyNetdiskChunkedZeroRange(t *testing.T) {
	payload := bytes.Repeat([]byte("abcdefghijklm"), 48<<10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		span := r.Header.Get("Range")
		if span == "" || strings.HasPrefix(span, "bytes=0-") {
			w.(http.Flusher).Flush() // 200 without Content-Length
			w.Write(payload)
			return
		}
		var start, end int
		if _, err := fmt.Sscanf(span, "bytes=%d-%d", &start, &end); err != nil || start >= len(payload) {
			w.WriteHeader(416)
			return
		}
		end = min(end, start+(32<<10)-1, len(payload)-1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(206)
		w.Write(payload[start : end+1])
	}))
	defer srv.Close()
	url, release, err := localProxy.register(t.Context(), srv.URL+"/proxy/play", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	head, err := http.Head(url)
	if err != nil {
		t.Fatal(err)
	}
	head.Body.Close()
	if head.ContentLength != int64(len(payload)) || head.Header.Get("Accept-Ranges") != "bytes" {
		t.Errorf("HEAD length=%d ranges=%q", head.ContentLength, head.Header.Get("Accept-Ranges"))
	}
	for _, start := range []int{0, 303333} {
		end := start + 120000
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 206 || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)) || !bytes.Equal(got, payload[start:end+1]) {
			t.Errorf("offset %d: HTTP %d, bytes=%d, err=%v", start, resp.StatusCode, len(got), err)
		}
	}
}

func TestStreamProxyNetdiskIgnoresZeroRange(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 64<<10)
	for _, mode := range []string{"seekable", "ignored", "changed", "changed-after-probe"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "video/mp4")
				if mode == "ignored" || strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
					w.Write(payload)
					return
				}
				data := payload
				if mode == "changed" || mode == "changed-after-probe" && r.Header.Get("Range") == fmt.Sprintf("bytes=%d-%d", len(payload)-2, len(payload)-1) {
					data = append(data, 'x')
				}
				http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(data))
			}))
			defer srv.Close()
			pu, release, err := localProxy.register(t.Context(), srv.URL+"/proxy/play", nil, true)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			for _, start := range []int{0, len(payload) - 2} {
				req, _ := http.NewRequest(http.MethodGet, pu, nil)
				req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, start+1))
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if mode == "changed-after-probe" && start != 0 {
					if resp.StatusCode != http.StatusBadGateway {
						t.Fatalf("combined bytes from files of different lengths: %d", resp.StatusCode)
					}
					return
				}
				if mode == "ignored" || mode == "changed" {
					if resp.StatusCode != http.StatusOK {
						t.Fatal("claimed byte ranges without a stable length and seekable source")
					}
					return
				}
				got, err := io.ReadAll(io.LimitReader(resp.Body, 3))
				if err != nil || resp.StatusCode != 206 || !bytes.Equal(got, payload[start:start+2]) {
					t.Fatalf("offset %d: HTTP %d, bytes %q, err %v", start, resp.StatusCode, got, err)
				}
			}
		})
	}
}

func TestStreamProxyHeadersRangeAndCancel(t *testing.T) {
	t.Parallel()
	payload := strings.Repeat("0123456789abcdef", 64)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://www.douyin.com/" {
			http.Error(w, "missing referer", http.StatusForbidden)
			return
		}
		hits.Add(1)
		http.ServeContent(w, r, "clip.mp4", time.Now(), strings.NewReader(payload))
	}))
	defer srv.Close()

	if _, _, err := localProxy.register(context.Background(), srv.URL+"/clip.mp4", map[string]string{"Referer": "bad\r\nX: 1"}, true); err == nil {
		t.Fatal("accepted CRLF header injection")
	}

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/clip.mp4", map[string]string{"Referer": "https://www.douyin.com/"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(pu, "/stream.mp4") {
		release()
		t.Fatalf("expected .mp4 suffix in proxy URL, got %s", pu)
	}

	req, _ := http.NewRequest(http.MethodGet, pu, nil)
	req.Header.Set("Range", "bytes=16-31")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		release()
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(got) != payload[16:32] {
		release()
		t.Fatalf("range response: status=%d got=%q", resp.StatusCode, string(got))
	}

	// After release, the token must immediately return 404.
	release()
	resp2, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after release, got %d", resp2.StatusCode)
	}
}

// A stream whose server goes quiet without closing (as Media Foundation
// then waits for good, measured on Windows 11, 2026-11-28) ends, so the
// player asks again from where it got to and gets the rest.
func TestStreamProxyEndsAStalledStreamSoThePlayerAsksAgain(t *testing.T) {
	old := upstreamIdle
	upstreamIdle = 200 * time.Millisecond
	t.Cleanup(func() { upstreamIdle = old })

	payload := bytes.Repeat([]byte("0123456789abcdef"), 64<<10) // 1 MiB
	const stallAt = 600 << 10
	var stalled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end := 0, len(payload)-1
		if rg, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok {
			a, b, _ := strings.Cut(rg, "-")
			start, _ = strconv.Atoi(a)
			if b != "" {
				end, _ = strconv.Atoi(b)
			}
			end = min(end, len(payload)-1)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
			w.WriteHeader(http.StatusPartialContent)
		}
		if start < stallAt && end >= stallAt && stalled.CompareAndSwap(false, true) {
			w.Write(payload[start:stallAt])
			w.(http.Flusher).Flush()
			<-r.Context().Done() // quiet, the connection open
			return
		}
		w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/ep.mp4", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	client := &http.Client{Timeout: 5 * time.Second}
	var got []byte
	for asks := 0; len(got) < len(payload); asks++ {
		if asks == 3 {
			t.Fatalf("got %d of %d bytes in 3 asks", len(got), len(payload))
		}
		req, _ := http.NewRequest(http.MethodGet, pu, nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(got)))
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if os.IsTimeout(err) {
			t.Fatalf("the proxy held a stalled stream open (%d bytes in)", len(got)+len(b))
		}
		got = append(got, b...)
	}
	if !stalled.Load() || !bytes.Equal(got, payload) {
		t.Fatalf("stalled=%v, bytes equal=%v", stalled.Load(), bytes.Equal(got, payload))
	}
}

func TestStreamProxyHLSRewriteAndHTTPProxy(t *testing.T) {
	var segReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://live.douyin.com/" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/live/master.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.key\"\n#EXTINF:2.0,\nseg0.ts\n")
		case "/live/key.key":
			io.WriteString(w, "0123456789abcdef")
		case "/live/seg0.ts":
			segReqs.Add(1)
			io.WriteString(w, "TSDATA")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/live/master.m3u8", map[string]string{"Referer": "https://live.douyin.com/"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	resp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	if !strings.Contains(text, "/seg.ts?u=") || !strings.Contains(text, "/seg.key?u=") {
		t.Fatalf("playlist was not rewritten: %s", text)
	}
	route := localProxy.routeOf(pu)
	if route.requests.Load() != 1 || !route.mediaUnreached() {
		t.Fatalf("HLS playlist: requests=%d media=%d", route.requests.Load(), route.mediaRequests.Load())
	}
	// Fetch the rewritten segment URL and verify Referer is injected.
	var segURL string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "http://127.0.0.1:") {
			segURL = strings.TrimSpace(line)
		}
	}
	if segURL == "" {
		t.Fatalf("missing rewritten segment URL in %s", text)
	}
	sresp, err := http.Get(segURL)
	if err != nil {
		t.Fatal(err)
	}
	sdata, _ := io.ReadAll(sresp.Body)
	sresp.Body.Close()
	if string(sdata) != "TSDATA" || segReqs.Load() != 1 {
		t.Fatalf("segment fetch: data=%q reqs=%d", string(sdata), segReqs.Load())
	}

	line, hint := route.stallDiagnostic("no picture")
	want := fmt.Sprintf(`reason="no picture" url=%s listen=%s requests=2 media_requests=1 upstream_bytes=6 self_probe=(ok)`, pu, localProxy.listenAddr())
	if route.mediaUnreached() || !strings.HasPrefix(line, want) || hint != "" {
		t.Fatalf("after HLS segment: %q hint=%q", line, hint)
	}

	// Verify HTTP_PROXY routing through environment variables.
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("Content-Type", "video/mp4")
		io.WriteString(w, "MP4")
	}))
	defer proxySrv.Close()
	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("http_proxy", proxySrv.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	ppu, prelease, err := localProxy.register(context.Background(), "http://mydouyin.test/video.mp4", nil, true)
	if err != nil {
		t.Fatalf("proxied register: %v", err)
	}
	prelease()
	_ = ppu
	if proxyHits.Load() < 1 {
		t.Fatal("proxy server was not used")
	}
}

// Some CMS sources (爱奇艺资源, 2026-12-01) serve HLS segments as .jpeg: a
// 75-byte JFIF image, then the MPEG-TS. Media Foundation takes that for a
// picture and plays nothing; the player must get the bare TS. It asks for
// each segment with "Range: bytes=0-", to which the CDN answers 206, and
// the Cloudflare in front at times gzips it unasked.
func TestStreamProxyStripsFakeImageHeaderFromHLSSegments(t *testing.T) {
	t.Parallel()
	jfif := []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01\x01\x01\x00\x48\x00\x48\x00\x00\xff\xdb\x00\x43\x00\x01\x01\x01\x01\x01\x01\x01\x01\x01\x01\x01\x01\x01\xff\xc4\x00\x15\x00\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x03\xff\xda\x00\x08\x01\x01\x00\x00\x3f\x00\x3f\xff\xd9")
	ts := bytes.Repeat(append([]byte{0x47, 0x40, 0x11, 0x10}, bytes.Repeat([]byte{0xff}, tsPacketSize-4)...), 4)
	disguised := append(append([]byte{}, jfif...), ts...)
	var gzipped bytes.Buffer
	zw := gzip.NewWriter(&gzipped)
	zw.Write(disguised)
	zw.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v/master.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000000\n/v/variant.php\n")
		case "/v/variant.php": // a playlist the rewrite also names seg.ts
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:4.8,\n/v/indexC916.jpeg\n#EXTINF:4.8,\n/v/indexGz.jpeg\n")
		case "/v/indexC916.jpeg":
			w.Header().Set("Content-Type", "image/jpeg")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(disguised))
		case "/v/indexGz.jpeg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Encoding", "gzip")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(gzipped.Bytes()))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/v/master.m3u8", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	addresses := func(u string) []string {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		playlist, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out []string
		for _, line := range strings.Split(string(playlist), "\n") {
			if strings.HasPrefix(line, "http://") {
				out = append(out, line)
			}
		}
		if len(out) == 0 {
			t.Fatalf("no rewritten address in %q", playlist)
		}
		return out
	}
	for i, segURL := range addresses(addresses(pu)[0]) {
		req, _ := http.NewRequest(http.MethodGet, segURL, nil)
		req.Header.Set("Range", "bytes=0-")
		sresp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(sresp.Body)
		sresp.Body.Close()
		if !bytes.Equal(got, ts) {
			t.Fatalf("segment %d: %d bytes starting % x, want the %d TS bytes", i, len(got), got[:min(8, len(got))], len(ts))
		}
		if ct, cl := sresp.Header.Get("Content-Type"), sresp.Header.Get("Content-Length"); ct != "video/mp2t" || cl != strconv.Itoa(len(ts)) {
			t.Fatalf("segment %d: Content-Type %q, Content-Length %q", i, ct, cl)
		}
		if cr := sresp.Header.Get("Content-Range"); sresp.StatusCode != http.StatusPartialContent || cr != fmt.Sprintf("bytes 0-%d/%d", len(ts)-1, len(ts)) {
			t.Fatalf("segment %d: status %d, Content-Range %q", i, sresp.StatusCode, cr)
		}
	}
}

func TestStreamProxyReleaseAbortsBlockedUpstream(t *testing.T) {
	t.Parallel()
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer blocked.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, rel, err := localProxy.register(ctx, blocked.URL+"/hang.mp4", nil, true)
		if rel != nil {
			rel()
		}
		done <- err
	}()
	time.Sleep(80 * time.Millisecond)
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error on cancel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled register hung")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("cancel took too long: %v", time.Since(start))
	}
}

func TestStreamProxyCachesVODHeadAndStreamsTail(t *testing.T) {
	t.Parallel()
	// Payload larger than vodHeadCacheSize so head is served from RAM and tail streams from upstream.
	payload := make([]byte, vodHeadCacheSize+32768)
	for i := range payload {
		payload[i] = byte((i*31 + 7) & 0xff)
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.ServeContent(w, r, "clip.mp4", time.Unix(1700000000, 0), strings.NewReader(string(payload)))
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/clip.mp4", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if hits.Load() != 1 {
		t.Fatalf("preflight hits = %d, want 1", hits.Load())
	}

	// HEAD and initial Range inside cached head must hit RAM without upstream requests.
	hresp, err := http.Head(pu)
	if err != nil {
		t.Fatal(err)
	}
	hresp.Body.Close()
	if hresp.StatusCode != http.StatusOK || hresp.ContentLength != int64(len(payload)) {
		t.Fatalf("HEAD: status=%d len=%d want=%d", hresp.StatusCode, hresp.ContentLength, len(payload))
	}
	req, _ := http.NewRequest(http.MethodGet, pu, nil)
	req.Header.Set("Range", "bytes=0-4095")
	rresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	headChunk, _ := io.ReadAll(rresp.Body)
	rresp.Body.Close()
	if rresp.StatusCode != http.StatusPartialContent || string(headChunk) != string(payload[:4096]) {
		t.Fatalf("head range mismatch: status=%d len=%d", rresp.StatusCode, len(headChunk))
	}
	if hits.Load() != 1 {
		t.Fatalf("HEAD + cached head range made upstream requests: hits=%d, want 1", hits.Load())
	}

	// Full GETs spanning cached head + tail: the first continues the preflight's
	// connection and populates the route cache; a later full GET (seeking back
	// to the start) is served entirely from memory without hitting upstream (#392).
	for i, wantHits := range []int32{1, 1} {
		fresp, err := http.Get(pu)
		if err != nil {
			t.Fatal(err)
		}
		full, _ := io.ReadAll(fresp.Body)
		fresp.Body.Close()
		if fresp.StatusCode != http.StatusOK || len(full) != len(payload) || string(full) != string(payload) {
			t.Fatalf("full stitched GET %d mismatch: status=%d len=%d want=%d", i, fresp.StatusCode, len(full), len(payload))
		}
		if hits.Load() != wantHits {
			t.Fatalf("after full GET %d: hits=%d, want %d", i, hits.Load(), wantHits)
		}
	}
}

// Playing from the start doesn't wait on the upstream a second time once
// the cached head runs out (#28): the bytes past it are already coming.
func TestStreamProxyPlayFromStartDoesNotStallAfterHead(t *testing.T) {
	t.Parallel()
	const ttfb = 600 * time.Millisecond
	var hits atomic.Int32
	payload := bytes.Repeat([]byte("0123456789abcdef"), (2<<20)/16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(ttfb)
		http.ServeContent(w, r, "clip.mp4", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/clip.mp4", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	resp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadFull(resp.Body, make([]byte, vodHeadCacheSize)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var firstPast [1]byte
	if _, err := io.ReadFull(resp.Body, firstPast[:]); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(start); waited >= ttfb/2 {
		t.Fatalf("first byte past the cached head took %v, the upstream's first-byte time is %v", waited, ttfb)
	}
	tail, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	rest := append(firstPast[:], tail...)
	if !bytes.Equal(rest, payload[vodHeadCacheSize:]) {
		t.Fatalf("the bytes past the cached head differ: got %d bytes, want %d", len(rest), len(payload)-vodHeadCacheSize)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("upstream hits = %d, want 1", got)
	}
}

// A preloaded video's held connection may be gone by its turn: the read
// still gets the whole video, from a request of its own.
func TestStreamProxyHeadRestDroppedUpstreamResumes(t *testing.T) {
	t.Parallel()
	payload := bytes.Repeat([]byte("fedcba9876543210"), (1<<20)/16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-" {
			http.ServeContent(w, r, "clip.mp4", time.Unix(1700000000, 0), bytes.NewReader(payload))
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(payload[:vodHeadCacheSize+64<<10])
		w.(http.Flusher).Flush()
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/clip.mp4", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	resp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("read %d bytes, want the whole %d", len(got), len(payload))
	}
}

// MYDOUYIN_NO_HEAD_CACHE=1 has every read go to the upstream, for an A/B
// of the head cache on a user's machine (#40).
func TestStreamProxyNoHeadCacheReadsTheUpstream(t *testing.T) {
	t.Setenv("MYDOUYIN_NO_HEAD_CACHE", "1")
	payload := bytes.Repeat([]byte("0123456789abcdef"), (1<<20)/16)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.ServeContent(w, r, "clip.mp4", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	defer srv.Close()
	pu, release, err := localProxy.register(context.Background(), srv.URL+"/clip.mp4", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	req, _ := http.NewRequest(http.MethodGet, pu, nil)
	req.Header.Set("Range", "bytes=0-4095")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(got, payload[:4096]) {
		t.Fatalf("read %d bytes of the head, want 4096", len(got))
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream hits = %d, want 2: the preflight and the read", hits.Load())
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func captureVideoDiag(t *testing.T) *lockedBuffer {
	t.Helper()
	var buf lockedBuffer
	videoDiag.mu.Lock()
	oldLog := videoDiag.log
	videoDiag.log = log.New(&buf, "", 0)
	videoDiag.mu.Unlock()
	wasOn := videoDiag.on.Swap(true)
	t.Cleanup(func() {
		videoDiag.on.Store(wasOn)
		videoDiag.mu.Lock()
		videoDiag.log = oldLog
		videoDiag.mu.Unlock()
	})
	return &buf
}

// MYDOUYIN_VIDEO_DIAG=1 logs each read of a VOD with where the bytes past
// the head came from: the preflight's body the first time, a request of
// its own after.
func TestStreamProxyVideoDiagLogsReads(t *testing.T) {
	buf := captureVideoDiag(t)
	payload := bytes.Repeat([]byte("0123456789abcdef"), (1<<20)/16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	defer srv.Close()
	pu, release, err := localProxy.register(context.Background(), srv.URL+"/clip.mp4", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// First read covers head + half of the tail via headRest; second read
	// spans the full file so the cached prefix hits RAM and the uncached
	// second half falls back to an upstream Range request.
	halfEnd := vodHeadCacheSize + (len(payload)-vodHeadCacheSize)/2 - 1
	req1, _ := http.NewRequest(http.MethodGet, pu, nil)
	req1.Header.Set("Range", fmt.Sprintf("bytes=0-%d", halfEnd))
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp1.Body)
	resp1.Body.Close()

	resp2, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp2.Body)
	resp2.Body.Close()

	firstTail := strconv.Itoa(halfEnd + 1 - vodHeadCacheSize)
	secondTail := strconv.Itoa(len(payload) - (halfEnd + 1))
	want := []string{
		"headRest=used",
		"bytesFromHeadRest=" + firstTail + " bytesFromFallback=0",
		"headRest=none",
		"bytesFromHeadRest=0 bytesFromFallback=" + secondTail,
	}
	deadline := time.Now().Add(2 * time.Second) // a handler logs as it returns
	for _, w := range want {
		for !strings.Contains(buf.String(), w) {
			if time.Now().After(deadline) {
				t.Fatalf("the diagnostics lack %q:\n%s", w, buf.String())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A stream with its own Client (TikTok's, through TikTok's proxy) is fetched
// through it alone; one without goes as before, never through it.
func TestStreamProxyRouteClient(t *testing.T) {
	t.Parallel()
	payload := strings.Repeat("x", vodHeadCacheSize+4096) // past the head cache: the tail goes upstream
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Now(), strings.NewReader(payload))
	}))
	defer srv.Close()
	var own atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		own.Add(1)
		return http.DefaultTransport.RoundTrip(r)
	})}
	read := func(opts StreamOptions) {
		t.Helper()
		pu, release, err := localProxy.registerOptions(context.Background(), srv.URL+"/clip.mp4", opts, true)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		resp, err := http.Get(pu)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if n, _ := io.Copy(io.Discard, resp.Body); n != int64(len(payload)) {
			t.Fatalf("read %d bytes through the loopback, want %d", n, len(payload))
		}
	}
	read(StreamOptions{})
	if own.Load() != 0 {
		t.Fatalf("a stream without a Client went through another stream's: %d requests", own.Load())
	}
	read(StreamOptions{Client: client})
	if own.Load() != 1 { // the preflight, whose connection the read continues
		t.Fatalf("a stream with a Client made %d requests through it, want 1", own.Load())
	}
}

func TestStreamProxySingleLineURLPlaylist(t *testing.T) {
	t.Parallel()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/proxy/token":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegURL")
			io.WriteString(w, srv.URL+"/real/index.m3u8")
		case "/real/index.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\nseg0.ts\n#EXT-X-ENDLIST\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/proxy/token", nil, true)
	if err != nil {
		t.Fatalf("register single-line URL playlist: %v", err)
	}
	defer release()
	resp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.HasPrefix(string(body), "#EXTM3U") || !strings.Contains(string(body), "/seg.ts?u=") {
		t.Fatalf("rewritten playlist = %q", string(body))
	}
}

func TestStreamProxyRejectsNonMediaTextHead(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ctrl.mp4":
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, `@Headers={"Cookie":"a=b"}###TS:0@Headers={"Referer":"http://pan.quark.cn/"}`)
		case "/err.mp4":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, "<!DOCTYPE html><html><body>403 Forbidden</body></html>")
		case "/fake-ct.mp4":
			// Real binary MP4 mislabeled as text/plain must still pass through.
			w.Header().Set("Content-Type", "text/plain")
			mp4 := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 2, 0, 'i', 's', 'o', 'm', 'i', 's', 'o', '2'}
			http.ServeContent(w, r, "fake-ct.mp4", time.Unix(0, 0), bytes.NewReader(mp4))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if _, rel, err := localProxy.register(context.Background(), srv.URL+"/ctrl.mp4", nil, true); err == nil {
		rel()
		t.Fatal("expected @Headers= text/plain payload to be rejected")
	}
	if _, rel, err := localProxy.register(context.Background(), srv.URL+"/err.mp4", nil, true); err == nil {
		rel()
		t.Fatal("expected HTML error page to be rejected")
	}
	pu, rel, err := localProxy.register(context.Background(), srv.URL+"/fake-ct.mp4", nil, true)
	if err != nil {
		t.Fatalf("binary MP4 mislabeled as text/plain should still pass: %v", err)
	}
	rel()
	_ = pu
}

// testStsd is an stsd box whose sample entries are of types, 0x56 bytes each.
func testStsd(types ...string) []byte {
	b := binary.BigEndian.AppendUint32([]byte("stsd\x00\x00\x00\x00"), uint32(len(types)))
	for _, typ := range types {
		entry := make([]byte, 0x56)
		binary.BigEndian.PutUint32(entry, 0x56)
		copy(entry[4:], typ)
		b = append(b, entry...)
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(b)+4)), b...)
}

func TestHEV1PatchRenamesEveryStsdEntry(t *testing.T) {
	t.Parallel()
	join := func(stsd []byte) []byte {
		return bytes.Join([][]byte{[]byte("ftyp....moov....trak"), stsd, []byte("mdat: hev1 dvhe stay as they are")}, nil)
	}
	src := join(testStsd("avc1", "hev1", "dvhe"))
	want := join(testStsd("avc1", "hvc1", "dvh1"))

	inPlace := bytes.Clone(src)
	patchHEV1InPlace(inPlace)
	if !bytes.Equal(inPlace, want) {
		t.Fatalf("in place:\n got %q\nwant %q", inPlace, want)
	}
	for _, chunk := range []int{1, 7, 33, len(src)} {
		var out bytes.Buffer
		pw := &hev1PatchWriter{dst: &out}
		for rest := src; len(rest) > 0; {
			n := min(chunk, len(rest))
			if _, err := pw.Write(rest[:n]); err != nil {
				t.Fatal(err)
			}
			rest = rest[n:]
		}
		if err := pw.Flush(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.Bytes(), want) {
			t.Fatalf("%d-byte writes:\n got %q\nwant %q", chunk, out.Bytes(), want)
		}
	}
}

// A moov at the end of the file has its stsd past the cached head: the built-in
// player gets it renamed, an external player gets the file as it is.
func TestStreamProxyRenamesHEV1PastTheHeadButNotForExternalPlayers(t *testing.T) {
	defer func(old bool) { rewriteHEV1 = old }(rewriteHEV1)
	rewriteHEV1 = true

	at := vodHeadCacheSize - 20 // the stsd straddles the head and the tail
	file := bytes.Repeat([]byte{'x'}, vodHeadCacheSize+4096)
	want := bytes.Clone(file)
	copy(file[at:], testStsd("hev1", "dvhe"))
	copy(want[at:], testStsd("hvc1", "dvh1"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(file))
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/moov-at-end.mp4", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if got := getText(t, pu); got != string(want) {
		t.Fatalf("built-in player: stsd at %d not renamed (%q)", at, got[at:at+120])
	}

	ext, extRelease, err := ExposeProxy(context.Background(), srv.URL+"/moov-at-end.mp4", StreamOptions{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer extRelease()
	if got := getText(t, ext); got != string(file) {
		t.Fatal("external player did not get the file's own bytes")
	}
}

// failFirstAccept fails its first Accept as Windows' AcceptEx can, with an
// error net/http does not take for temporary.
type failFirstAccept struct {
	net.Listener
	failed atomic.Bool
}

func (l *failFirstAccept) Accept() (net.Conn, error) {
	if !l.failed.Swap(true) {
		return nil, errors.New("AcceptEx: An operation on a socket could not be performed because the system lacked sufficient buffer space")
	}
	return l.Listener.Accept()
}

// A failed accept must not take the loopback proxy down: every stream of
// every mode plays through it, and the player would find nothing at its
// address for as long as the app runs (#193).
func TestStreamProxyServesAfterAFailedAccept(t *testing.T) {
	t.Parallel()
	payload := strings.Repeat("0123456789abcdef", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Now(), strings.NewReader(payload))
	}))
	defer srv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &streamProxy{routes: make(map[string]*proxyRoute), client: srv.Client()}
	p.once.Do(func() {
		p.addr = ln.Addr().String()
		go p.serve(&failFirstAccept{Listener: ln})
	})
	defer ln.Close()

	pu, release, err := p.register(context.Background(), srv.URL+"/clip.mp4", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if got := getText(t, pu); got != payload {
		t.Fatalf("got %d bytes, want the %d of the stream", len(got), len(payload))
	}
}

func TestExposeCoreProxyRemuxesLiveFLVAndPassthroughsVOD(t *testing.T) {
	t.Parallel()
	flv := rewriteFLV(readFLVFixture(t, "hevc_aac.flv"), huyaAnnexBHEVC)
	liveSrv := fastLiveFLV(t, flv)

	// Core live route (vod=false) remuxes HTTP-FLV into an fMP4 #EXTM3U playlist.
	coreURL, coreRelease, err := ExposeCoreProxy(context.Background(), liveSrv.URL+"/room.flv", StreamOptions{
		Headers: map[string]string{"Referer": "https://www.huya.com/"},
	}, false)
	if err != nil {
		t.Fatalf("ExposeCoreProxy live: %v", err)
	}
	t.Cleanup(coreRelease)
	playlist := getText(t, coreURL)
	if !strings.HasPrefix(playlist, "#EXTM3U\n") || !strings.Contains(playlist, `#EXT-X-MAP:URI="flv/init0.mp4"`) {
		t.Fatalf("ExposeCoreProxy live did not serve fMP4 playlist:\n%s", playlist)
	}

	// External desktop player route (ExposeProxy) still passes raw FLV bytes untouched.
	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/x-flv")
		_, _ = w.Write(flv)
	}))
	defer rawSrv.Close()
	extURL, extRelease, err := ExposeProxy(context.Background(), rawSrv.URL+"/room.flv", StreamOptions{}, false)
	if err != nil {
		t.Fatalf("ExposeProxy live: %v", err)
	}
	defer extRelease()
	if got := get(t, extURL); !isFLVHeader(got) {
		t.Fatalf("ExposeProxy live altered FLV bytes: %x", got[:min(16, len(got))])
	}

	// Core VOD route (vod=true) delegates to ExposeProxy passthrough without renaming hev1.
	file := append([]byte(nil), testStsd("hev1", "dvhe")...)
	vodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(file))
	}))
	defer vodSrv.Close()
	vodURL, vodRelease, err := ExposeCoreProxy(context.Background(), vodSrv.URL+"/vod.mp4", StreamOptions{}, true)
	if err != nil {
		t.Fatalf("ExposeCoreProxy vod: %v", err)
	}
	defer vodRelease()
	if got := get(t, vodURL); !bytes.Equal(got, file) {
		t.Fatal("ExposeCoreProxy vod did not preserve passthrough bytes")
	}
}

func TestLoopbackLiveFLVMediaRequests(t *testing.T) {
	flv := rewriteFLV(readFLVFixture(t, "hevc_aac.flv"), huyaAnnexBHEVC)
	srv := fastLiveFLV(t, flv)
	u, release, err := localProxy.register(t.Context(), srv.URL+"/room.flv", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	route := localProxy.routeOf(u)
	playlist := getText(t, u)
	if !strings.Contains(playlist, `URI="flv/init0.mp4"`) || !route.mediaUnreached() {
		t.Fatalf("expected only a playlist request, got %d media requests", route.mediaRequests.Load())
	}
	line, _ := route.stallDiagnostic("waiting")
	if !strings.Contains(line, " requests=1 media_requests=0 upstream_bytes=0 self_probe=(ok)") {
		t.Fatalf("before FLV init: %s", line)
	}
	get(t, strings.TrimSuffix(u, "stream.m3u8")+"flv/init0.mp4")
	if route.mediaUnreached() || route.requests.Load() != 2 || route.mediaRequests.Load() != 1 {
		t.Fatalf("after FLV init: requests=%d media=%d", route.requests.Load(), route.mediaRequests.Load())
	}
}

func TestWinSystemProxyBlocksLoopback(t *testing.T) {
	for _, tc := range []struct {
		enabled               uint64
		server, override, pac string
		want                  bool
	}{
		{1, "127.0.0.1:7890", "", "", true},
		{1, "proxy:8080", "<local>", "", true}, // <local> covers dotless names only.
		{1, "proxy:8080", "127.0.0.1;<local>", "", false},
		{1, "http=proxy:8080;https=proxy:8080", "localhost;127.*", "", false},
		{1, "proxy:8080", "127.0.0.1", "http://proxy/auto.pac", true},
		{0, "", "", "http://proxy/auto.pac", true},
		{0, "proxy:8080", "", "", false},
		{1, "  ", "", "  ", false},
	} {
		if got := winSystemProxyBlocksLoopback(tc.enabled, tc.server, tc.override, tc.pac); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

func TestMFServerNotFoundLogIncludesURLAndListenAddr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\nseg.ts\n#EXT-X-ENDLIST\n"))
	}))
	defer srv.Close()

	pu, rel, err := localProxy.registerOptions(t.Context(), srv.URL+"/live.m3u8", StreamOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer rel()

	var buf lockedBuffer
	prevWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevWriter) })

	prevLogged := serverNotFoundLogged.Swap(false)
	t.Cleanup(func() { serverNotFoundLogged.Store(prevLogged) })

	route := localProxy.routeOf(pu)
	route.logMFPlaybackFailure("video: Media Foundation could not play the video (error 4, 0xc00d0035)")

	got := buf.String()
	for _, want := range []string{
		"MF playback failure:",
		"0xc00d0035",
		"MF server not found:",
		"url=" + pu,
		"listen=" + localProxy.listenAddr(),
		"requests=0 media_requests=0",
		"system_proxy=(",
		"locator_calls=",
		"self_probe=(ok)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q:\n%s", want, got)
		}
	}
}

// #572: When the first loopback listener is unreachable (e.g. blocked by a
// local WFP driver or low-port rule), streamProxy must self-probe and fall back
// to an alternate reachable loopback listener (high IPv4 port or IPv6 [::1]),
// serving streams end-to-end and reporting diagnostics if all candidates fail.
func TestStreamProxyLoopbackSelfProbeFallback(t *testing.T) {
	t.Parallel()
	payload := "loopback-fallback-stream-payload"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Now(), strings.NewReader(payload))
	}))
	defer upstream.Close()

	t.Run("falls back to reachable candidate when first probe fails", func(t *testing.T) {
		var listened []string
		var probed []string
		var opened []net.Listener
		p := &streamProxy{
			routes: make(map[string]*proxyRoute),
			client: upstream.Client(),
			listenFn: func(network, address string) (net.Listener, error) {
				listened = append(listened, network+":"+address)
				ln, err := net.Listen("tcp4", "127.0.0.1:0")
				if err == nil {
					opened = append(opened, ln)
				}
				return ln, err
			},
			probeFn: func(addr string) error {
				probed = append(probed, addr)
				if len(probed) == 1 {
					return errors.New("simulated loopback SynSent timeout")
				}
				return probeLoopbackProxy(addr, time.Second)
			},
		}
		t.Cleanup(func() {
			for _, ln := range opened {
				_ = ln.Close()
			}
		})

		pu, rel, err := p.register(context.Background(), upstream.URL+"/clip.mp4", nil, true)
		if err != nil {
			t.Fatalf("register after fallback: %v", err)
		}
		defer rel()

		if len(listened) != 2 || len(probed) != 2 {
			t.Fatalf("expected 2 listen/probe attempts, got listened=%v probed=%v", listened, probed)
		}
		if got := p.listenAddr(); got != probed[1] {
			t.Fatalf("active addr = %q, want second candidate %q", got, probed[1])
		}
		if !strings.Contains(p.probeStatus(), "ok; startup=fallback=") {
			t.Fatalf("unexpected probeStatus = %q", p.probeStatus())
		}
		if got := getText(t, pu); got != payload {
			t.Fatalf("fallback stream payload = %q, want %q", got, payload)
		}
	})

	t.Run("keeps first listener and records failure diagnostics when all candidates fail", func(t *testing.T) {
		var opened []net.Listener
		p := &streamProxy{
			routes: make(map[string]*proxyRoute),
			client: upstream.Client(),
			listenFn: func(network, address string) (net.Listener, error) {
				ln, err := net.Listen("tcp4", "127.0.0.1:0")
				if err == nil {
					opened = append(opened, ln)
				}
				return ln, err
			},
			probeFn: func(addr string) error {
				return errors.New("loopback blocked")
			},
		}
		t.Cleanup(func() {
			for _, ln := range opened {
				_ = ln.Close()
			}
		})

		if err := p.ensureStarted(); err != nil {
			t.Fatalf("ensureStarted should keep first listener when probes fail: %v", err)
		}
		if p.listenAddr() == "<stopped>" {
			t.Fatal("expected first listener address to remain active")
		}
		status := p.probeStatus()
		if !strings.Contains(status, "loopback blocked") || !strings.Contains(status, "startup=failed(") {
			t.Fatalf("probeStatus = %q, want failure diagnostics", status)
		}
	})

	t.Run("IPv6 loopback candidate serves streams when available", func(t *testing.T) {
		ln6, err := net.Listen("tcp6", "[::1]:0")
		if err != nil {
			t.Skipf("IPv6 loopback unavailable in this environment: %v", err)
		}
		_ = ln6.Close()

		var opened []net.Listener
		var attempts int
		p := &streamProxy{
			routes: make(map[string]*proxyRoute),
			client: upstream.Client(),
			listenFn: func(network, address string) (net.Listener, error) {
				ln, err := net.Listen(network, address)
				if err == nil {
					opened = append(opened, ln)
				}
				return ln, err
			},
			probeFn: func(addr string) error {
				attempts++
				if attempts <= 2 {
					return errors.New("ipv4 loopback blocked")
				}
				return probeLoopbackProxy(addr, time.Second)
			},
		}
		t.Cleanup(func() {
			for _, ln := range opened {
				_ = ln.Close()
			}
		})

		pu, rel, err := p.register(context.Background(), upstream.URL+"/clip.mp4", nil, true)
		if err != nil {
			t.Fatalf("register on IPv6 fallback: %v", err)
		}
		defer rel()
		if !strings.HasPrefix(p.listenAddr(), "[::1]:") {
			t.Fatalf("expected IPv6 loopback addr, got %q", p.listenAddr())
		}
		if got := getText(t, pu); got != payload {
			t.Fatalf("IPv6 fallback stream payload = %q, want %q", got, payload)
		}
	})
}

// #408: a slow VOD stream actively trickle-feeding bytes must complete
// preflight past vodPreflightIdle and keep advancing route.progress().
func TestStreamProxyTracksUpstreamByteProgressOnSlowStream(t *testing.T) {
	oldIdle, oldMax := vodPreflightIdle, vodPreflightMax
	vodPreflightIdle = 120 * time.Millisecond
	vodPreflightMax = 3 * time.Second
	t.Cleanup(func() {
		vodPreflightIdle, vodPreflightMax = oldIdle, oldMax
	})

	payload := bytes.Repeat([]byte("0123456789abcdef"), (vodHeadCacheSize+32<<10)/16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, partial, ok := parseSingleByteRange(r.Header.Get("Range"), int64(len(payload)))
		if !ok {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		if partial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
		}
		fl, _ := w.(http.Flusher)
		const step = 32 << 10
		for pos := start; pos <= end; pos += step {
			hi := min(pos+step, end+1)
			if _, err := w.Write(payload[pos:hi]); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
			time.Sleep(35 * time.Millisecond) // 9 chunks ≈ 315 ms > 120 ms idle
		}
	}))
	defer srv.Close()

	pu, rel, err := localProxy.register(t.Context(), srv.URL+"/slow.mp4", nil, true)
	if err != nil {
		t.Fatalf("slow trickle preflight failed: %v", err)
	}
	defer rel()

	route := localProxy.routeOf(pu)
	b1, t1 := route.progress()
	if b1 < int64(vodHeadCacheSize) || t1.IsZero() {
		t.Fatalf("preflight progress = (%d, %v), want >= %d bytes", b1, t1, vodHeadCacheSize)
	}

	resp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("slow stream read err=%v len=%d want=%d", err, len(got), len(payload))
	}
	b2, t2 := route.progress()
	if b2 <= b1 || t2.Before(t1) {
		t.Fatalf("tail read did not advance progress: before=(%d,%v) after=(%d,%v)", b1, t1, b2, t2)
	}
}

func TestStreamProxyCamouflagedJPEGMP4NormalizesMIMEAndPatchesHEV1(t *testing.T) {
	defer func(old bool) { rewriteHEV1 = old }(rewriteHEV1)
	rewriteHEV1 = true

	ftyp := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 2, 0, 'i', 's', 'o', 'm', 'i', 's', 'o', '2'}
	tailAt := vodHeadCacheSize - 16
	src := bytes.Repeat([]byte{'m'}, vodHeadCacheSize+4096)
	copy(src, ftyp)
	copy(src[tailAt:], testStsd("hev1"))

	wantPatched := bytes.Clone(src)
	copy(wantPatched[tailAt:], testStsd("hvc1"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(src))
	}))
	defer srv.Close()

	camoURL := srv.URL + "/tos-cn-i-xxx/episode1.jpg~tplv-obj.image"
	pu, release, err := localProxy.register(context.Background(), camoURL, nil, true)
	if err != nil {
		t.Fatalf("register camouflaged MP4: %v", err)
	}
	defer release()
	if !strings.HasSuffix(pu, "/stream.mp4") {
		t.Fatalf("proxy URL = %q, want /stream.mp4 suffix", pu)
	}

	hresp, err := http.Head(pu)
	if err != nil {
		t.Fatal(err)
	}
	hresp.Body.Close()
	if gotCT := hresp.Header.Get("Content-Type"); gotCT != "video/mp4" {
		t.Fatalf("HEAD Content-Type = %q, want video/mp4", gotCT)
	}

	resp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if gotCT := resp.Header.Get("Content-Type"); gotCT != "video/mp4" {
		t.Fatalf("GET Content-Type = %q, want video/mp4", gotCT)
	}
	if !bytes.Equal(got, wantPatched) {
		t.Fatalf("expected hev1->hvc1 patched MP4 bytes across head/tail boundary")
	}

	coreURL, coreRel, err := ExposeCoreProxy(context.Background(), camoURL, StreamOptions{}, true)
	if err != nil {
		t.Fatalf("ExposeCoreProxy camouflaged MP4: %v", err)
	}
	defer coreRel()
	cresp, err := http.Get(coreURL)
	if err != nil {
		t.Fatal(err)
	}
	cgot, _ := io.ReadAll(cresp.Body)
	cresp.Body.Close()
	if gotCT := cresp.Header.Get("Content-Type"); gotCT != "video/mp4" {
		t.Fatalf("ExposeCoreProxy Content-Type = %q, want video/mp4", gotCT)
	}
	if !bytes.Equal(cgot, src) {
		t.Fatal("passthrough ExposeCoreProxy should preserve raw MP4 bytes")
	}
}

func TestStreamProxyPreservesByteRangePNGPrefixedHLSSegments(t *testing.T) {
	t.Parallel()
	pngPrefix := make([]byte, 120)
	copy(pngPrefix, "\x89PNG\r\n\x1a\n")
	copy(pngPrefix[112:], "IEND\xaeB`\x82")

	tsPayload := bytes.Repeat(append([]byte{0x47, 0x40, 0x11, 0x10}, bytes.Repeat([]byte{0xaa}, tsPacketSize-4)...), 4)
	fullSegment := append(append([]byte(nil), pngPrefix...), tsPayload...)

	playlist := fmt.Sprintf(
		"#EXTM3U\n#EXT-X-VERSION:4\n#EXT-X-TARGETDURATION:10\n#EXTINF:10.0,\n#EXT-X-BYTERANGE:%d@120\n/vod/segment_000000.png\n#EXT-X-ENDLIST\n",
		len(tsPayload),
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/vod/index.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, playlist)
		case "/vod/segment_000000.png":
			w.Header().Set("Content-Type", "image/png")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(fullSegment))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/vod/index.m3u8", nil, true)
	if err != nil {
		t.Fatalf("register byterange HLS: %v", err)
	}
	defer release()

	presp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	pbody, _ := io.ReadAll(presp.Body)
	presp.Body.Close()
	ptext := string(pbody)
	wantRangeTag := fmt.Sprintf("#EXT-X-BYTERANGE:%d@120", len(tsPayload))
	if !strings.Contains(ptext, wantRangeTag) {
		t.Fatalf("rewritten playlist missing %s:\n%s", wantRangeTag, ptext)
	}

	var segURL string
	for _, line := range strings.Split(ptext, "\n") {
		if strings.HasPrefix(line, "http://") {
			segURL = strings.TrimSpace(line)
		}
	}
	if segURL == "" {
		t.Fatalf("missing rewritten segment URL in:\n%s", ptext)
	}

	// 1. Full GET / Range: bytes=0- must NOT strip the 120-byte PNG prefix when #EXT-X-BYTERANGE is present.
	fullReq, _ := http.NewRequest(http.MethodGet, segURL, nil)
	fullReq.Header.Set("Range", "bytes=0-")
	fresp, err := http.DefaultClient.Do(fullReq)
	if err != nil {
		t.Fatal(err)
	}
	fgot, _ := io.ReadAll(fresp.Body)
	fresp.Body.Close()
	if !bytes.Equal(fgot, fullSegment) {
		t.Fatalf("whole segment len=%d, want %d (must keep 120-byte prefix for #EXT-X-BYTERANGE)", len(fgot), len(fullSegment))
	}
	if !bytes.Equal(fgot[120:120+len(tsPayload)], tsPayload) {
		t.Fatal("byterange slice @120 did not align to TS packets")
	}

	// 2. Explicit #EXT-X-BYTERANGE Range request lands directly on 0x47 TS sync bytes.
	rangeReq, _ := http.NewRequest(http.MethodGet, segURL, nil)
	rangeReq.Header.Set("Range", fmt.Sprintf("bytes=120-%d", 120+len(tsPayload)-1))
	rresp, err := http.DefaultClient.Do(rangeReq)
	if err != nil {
		t.Fatal(err)
	}
	rgot, _ := io.ReadAll(rresp.Body)
	rresp.Body.Close()
	if rresp.StatusCode != http.StatusPartialContent || !bytes.Equal(rgot, tsPayload) {
		t.Fatalf("byterange GET status=%d len=%d want=%d", rresp.StatusCode, len(rgot), len(tsPayload))
	}
	if gotCT := rresp.Header.Get("Content-Type"); gotCT != "video/mp2t" {
		t.Fatalf("byterange segment Content-Type = %q, want video/mp2t", gotCT)
	}
}

func TestStreamProxyByteRangeHLSUpgradesLegacyVersion3(t *testing.T) {
	t.Parallel()
	pngPrefix := make([]byte, 142)
	copy(pngPrefix, "\x89PNG\r\n\x1a\n")
	tsPayload := buildSyntheticTS(tsStreamAVC)
	fullSeg := append(append([]byte(nil), pngPrefix...), tsPayload...)

	playlist := fmt.Sprintf(
		"#EXTM3U\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n#EXT-X-VERSION:3\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-TARGETDURATION:15\n#EXTINF:8.000000,\n#EXT-X-BYTERANGE:%d@142\n/seg0.image\n#EXT-X-ENDLIST\n",
		len(tsPayload),
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Tencent/play":
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, playlist)
		case "/seg0.image":
			w.Header().Set("Content-Type", "image/png")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(fullSeg))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/Tencent/play?auth_key=1.m3u8", nil, true)
	if err != nil {
		t.Fatalf("register disguised m3u8: %v", err)
	}
	defer release()

	resp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	if strings.Contains(text, "#EXT-X-VERSION:3") {
		t.Fatalf("rewritten playlist kept incompatible #EXT-X-VERSION:3 with #EXT-X-BYTERANGE:\n%s", text)
	}
	if !strings.Contains(text, "#EXT-X-VERSION:6") {
		t.Fatalf("rewritten playlist should upgrade to #EXT-X-VERSION:6 when #EXT-X-BYTERANGE and #EXT-X-INDEPENDENT-SEGMENTS are present:\n%s", text)
	}
}

func TestStreamProxyHEVCByteRangePNGSegmentsStripByteRangeAndRemuxRange(t *testing.T) {
	if !enableHEVCToFMP4 {
		t.Skip("HEVC-to-fMP4 remux disabled on this GOOS")
	}
	t.Parallel()
	pngPrefix := make([]byte, 68)
	copy(pngPrefix, "\x89PNG\r\n\x1a\n")
	hevcTS := buildSyntheticTS(tsStreamHEVC)
	// Append trailing garbage after the byte-range slice to ensure only the declared byte range is remuxed.
	trailing := bytes.Repeat([]byte{0xff}, 512)
	fullSeg := append(append(append([]byte(nil), pngPrefix...), hevcTS...), trailing...)

	playlist := fmt.Sprintf(
		"#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-TARGETDURATION:8\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n#EXTINF:8.000000,\n#EXT-X-BYTERANGE:%d@68\n/kj-resources/segment_000000.png\n#EXT-X-ENDLIST\n",
		len(hevcTS),
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runtime/index.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, playlist)
		case "/kj-resources/segment_000000.png":
			w.Header().Set("Content-Type", "image/png")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(fullSeg))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pu, release, err := localProxy.register(context.Background(), srv.URL+"/runtime/index.m3u8", nil, true)
	if err != nil {
		t.Fatalf("register HEVC byterange HLS: %v", err)
	}
	defer release()

	presp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	pbody, _ := io.ReadAll(presp.Body)
	presp.Body.Close()
	ptext := string(pbody)
	if !strings.Contains(ptext, "#EXT-X-MAP:URI=") {
		t.Fatalf("expected HEVC TS playlist to rewrite to fMP4 with #EXT-X-MAP:\n%s", ptext)
	}
	if strings.Contains(ptext, "#EXT-X-BYTERANGE:") {
		t.Fatalf("rewritten fMP4 playlist leaked raw TS #EXT-X-BYTERANGE tag (corrupts moof offset):\n%s", ptext)
	}

	var segURL string
	for _, line := range strings.Split(ptext, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "http://") && strings.Contains(line, "/seg.m4s") {
			segURL = line
		}
	}
	if segURL == "" {
		t.Fatalf("missing seg.m4s URL in rewritten fMP4 playlist:\n%s", ptext)
	}

	sresp, err := http.Get(segURL)
	if err != nil {
		t.Fatal(err)
	}
	sdata, _ := io.ReadAll(sresp.Body)
	sresp.Body.Close()
	if sresp.StatusCode != http.StatusOK {
		t.Fatalf("GET seg.m4s status=%d body=%q", sresp.StatusCode, string(sdata))
	}
	boxes, err := parseBoxes(sdata, 0)
	if err != nil || len(boxes) < 2 || boxes[0].typ != fourCC("moof") || boxes[1].typ != fourCC("mdat") {
		t.Fatalf("seg.m4s boxes=%+v err=%v, want [moof mdat] at offset 0", boxes, err)
	}
}

// #432 / #408: CENC preflight uses an idle-resetting deadline so slow links
// actively streaming moov bytes succeed past cencPreflightIdle while silent
// stalls fail cleanly with context.DeadlineExceeded.
func TestStreamProxyCENCPreflightIdleDeadline(t *testing.T) {
	oldIdle, oldMax := cencPreflightIdle, cencPreflightMax
	cencPreflightIdle = 80 * time.Millisecond
	cencPreflightMax = 3 * time.Second
	t.Cleanup(func() {
		cencPreflightIdle, cencPreflightMax = oldIdle, oldMax
	})

	key := []byte("0123456789abcdef")
	encMP4, wantPlain := encryptSilentMP4(t, key, testEncOpts{ivSize: 8, moovAtStart: true})

	for _, noCache := range []bool{false, true} {
		name := "with_vod_cache"
		if noCache {
			name = "without_vod_cache"
		}
		t.Run("slow_trickle_"+name, func(t *testing.T) {
			if noCache {
				t.Setenv("MYDOUYIN_NO_HEAD_CACHE", "1")
			}
			// Split the probe payload into 8 trickle chunks spaced by 22ms (~176ms
			// total > 80ms cencPreflightIdle, each gap < cencPreflightIdle/3).
			step := max(len(encMP4)/8, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				start, end, partial, ok := parseSingleByteRange(r.Header.Get("Range"), int64(len(encMP4)))
				if !ok {
					http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
					return
				}
				w.Header().Set("Content-Type", "video/mp4")
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
				if partial {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(encMP4)))
					w.WriteHeader(http.StatusPartialContent)
				}
				fl, _ := w.(http.Flusher)
				for pos := start; pos <= end; pos += int64(step) {
					hi := min(pos+int64(step), end+1)
					if _, err := w.Write(encMP4[pos:hi]); err != nil {
						return
					}
					if fl != nil {
						fl.Flush()
					}
					if hi <= end {
						time.Sleep(22 * time.Millisecond)
					}
				}
			}))
			defer srv.Close()

			t0 := time.Now()
			pu, rel, err := localProxy.registerOptions(t.Context(), srv.URL+"/slow-cenc.mp4", StreamOptions{DecryptKey: key}, true)
			elapsed := time.Since(t0)
			if err != nil {
				t.Fatalf("slow trickle CENC preflight failed after %v: %v", elapsed, err)
			}
			defer rel()
			if elapsed < cencPreflightIdle {
				t.Fatalf("elapsed = %v, expected slow trickle >= %v to exercise idle bump", elapsed, cencPreflightIdle)
			}

			route := localProxy.routeOf(pu)
			b, last := route.progress()
			if b < int64(len(encMP4)) || last.IsZero() {
				t.Fatalf("route.progress() = (%d, %v), want >= %d bytes", b, last, len(encMP4))
			}

			resp, err := http.Get(pu)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || !bytes.Equal(got, wantPlain) {
				t.Fatalf("decrypted playback mismatch: err=%v len=%d want=%d", err, len(got), len(wantPlain))
			}
		})

		t.Run("stalled_"+name, func(t *testing.T) {
			if noCache {
				t.Setenv("MYDOUYIN_NO_HEAD_CACHE", "1")
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "video/mp4")
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(encMP4)-1, len(encMP4)))
				w.Header().Set("Content-Length", strconv.Itoa(len(encMP4)))
				w.WriteHeader(http.StatusPartialContent)
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				<-r.Context().Done()
			}))
			defer srv.Close()

			_, rel, err := localProxy.registerOptions(t.Context(), srv.URL+"/stalled-cenc.mp4", StreamOptions{DecryptKey: key}, true)
			if rel != nil {
				rel()
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("stalled CENC preflight err = %v, want context.DeadlineExceeded", err)
			}
		})
	}
}

func TestFetchFastFailsUnhealthyRedirectHostAndAvoidsIt(t *testing.T) {
	oldHop, oldTTL := redirectHopTimeout, redirectBadTTL
	redirectHopTimeout = 120 * time.Millisecond
	redirectBadTTL = time.Minute
	defaultRedirectHealth.reset()
	t.Cleanup(func() {
		redirectHopTimeout = oldHop
		redirectBadTTL = oldTTL
		defaultRedirectHealth.reset()
	})

	var deadHits atomic.Int32
	deadCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadHits.Add(1)
		<-r.Context().Done()
	}))
	defer deadCDN.Close()

	var originHits atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if originHits.Add(1)%2 == 1 {
			http.Redirect(w, r, deadCDN.URL+"/clip", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = io.WriteString(w, "healthy-body")
	}))
	defer origin.Close()

	client := origin.Client()

	// First request hits deadCDN once, times out at redirectHopTimeout, marks it bad,
	// and retries immediately to succeed from origin.
	t0 := time.Now()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL+"/video", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := fetch(client, req)
	if err != nil {
		t.Fatalf("first fetch failed: %v", err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(got) != "healthy-body" {
		t.Fatalf("first fetch body = %q, want healthy-body", got)
	}
	if elapsed := time.Since(t0); elapsed > 2*time.Second {
		t.Fatalf("first fetch took %v, expected fast redirect hop timeout", elapsed)
	}
	if deadHits.Load() != 1 {
		t.Fatalf("deadCDN hits after first fetch = %d, want 1", deadHits.Load())
	}

	// Subsequent requests redirected to deadCDN must reject it in 0 ms without
	// dialing deadCDN again, retrying immediately until healthy.
	for i := range 4 {
		t1 := time.Now()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL+"/video", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := fetch(client, req)
		if err != nil {
			t.Fatalf("fetch #%d failed: %v", i+2, err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(got) != "healthy-body" {
			t.Fatalf("fetch #%d body = %q, want healthy-body", i+2, got)
		}
		if elapsed := time.Since(t1); elapsed > 200*time.Millisecond {
			t.Fatalf("fetch #%d took %v, expected instant unhealthy-redirect skip", i+2, elapsed)
		}
	}
	if got := deadHits.Load(); got != 1 {
		t.Fatalf("deadCDN received %d total requests, want 1 (should stay avoided)", got)
	}
}

// On a slow link each step of the hop to a redirect target (connect, TLS,
// first byte) takes its time, together past redirectHopTimeout: a target that
// keeps answering is slow, not dead, and must play rather than be avoided.
// A phone hotspot under load turned every Douyin and Bilibili CDN into a
// "bad" one this way, and every video failed for minutes (#522).
func TestFetchWaitsForSlowRedirectTargetThatKeepsProgressing(t *testing.T) {
	oldHop, oldTTL := redirectHopTimeout, redirectBadTTL
	redirectHopTimeout = 150 * time.Millisecond
	redirectBadTTL = time.Minute
	defaultRedirectHealth.reset()
	t.Cleanup(func() {
		redirectHopTimeout = oldHop
		redirectBadTTL = oldTTL
		defaultRedirectHealth.reset()
	})

	const step = 100 * time.Millisecond
	slowCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(step)
		_, _ = io.WriteString(w, "slow-body")
	}))
	defer slowCDN.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, slowCDN.URL+"/clip", http.StatusFound)
	}))
	defer origin.Close()

	cdnAddr := strings.TrimPrefix(slowCDN.URL, "http://")
	tr := origin.Client().Transport.(*http.Transport).Clone()
	dial := (&net.Dialer{}).DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == cdnAddr {
			time.Sleep(step)
		}
		return dial(ctx, network, addr)
	}
	client := &http.Client{Transport: tr}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL+"/video", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := fetch(client, req)
	if err != nil {
		t.Fatalf("fetch through a slow but answering CDN: %v", err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(got) != "slow-body" {
		t.Fatalf("body = %q, want slow-body", got)
	}
	if defaultRedirectHealth.isBad(strings.ToLower(cdnAddr), time.Now()) {
		t.Fatal("a slow CDN that answered was marked unhealthy")
	}
}

func TestFetchSelfHealsRecoveredSingleTargetRedirect(t *testing.T) {
	oldHop, oldTTL := redirectHopTimeout, redirectBadTTL
	redirectHopTimeout = 100 * time.Millisecond
	redirectBadTTL = time.Minute
	defaultRedirectHealth.reset()
	t.Cleanup(func() {
		redirectHopTimeout = oldHop
		redirectBadTTL = oldTTL
		defaultRedirectHealth.reset()
	})

	var healthy atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy.Load() {
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, "recovered")
	}))
	defer target.Close()

	var originHits atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		http.Redirect(w, r, target.URL+"/asset", http.StatusFound)
	}))
	defer origin.Close()

	// First fetch fails because target hangs, marking target unhealthy.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL+"/start", nil)
	if resp, err := fetch(origin.Client(), req); err == nil {
		resp.Body.Close()
		t.Fatal("expected initial fetch to fail while target is hung")
	}

	// Target recovers. Next fetch must probe target once after fast-skips and heal it.
	healthy.Store(true)
	req2, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL+"/start", nil)
	resp, err := fetch(origin.Client(), req2)
	if err != nil {
		t.Fatalf("fetch after target recovery failed: %v", err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(got) != "recovered" {
		t.Fatalf("recovered body = %q, want recovered", got)
	}

	// Third fetch should hit origin only once because target is no longer marked bad.
	before := originHits.Load()
	req3, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL+"/start", nil)
	resp3, err := fetch(origin.Client(), req3)
	if err != nil {
		t.Fatalf("third fetch failed: %v", err)
	}
	resp3.Body.Close()
	if delta := originHits.Load() - before; delta != 1 {
		t.Fatalf("origin hits after heal = %d, want 1", delta)
	}
}

func TestStreamProxyFallbackToOriginSourceOnPinnedRedirectFailure(t *testing.T) {
	oldHop, oldTTL := redirectHopTimeout, redirectBadTTL
	redirectHopTimeout = 100 * time.Millisecond
	redirectBadTTL = time.Minute
	defaultRedirectHealth.reset()
	t.Cleanup(func() {
		redirectHopTimeout = oldHop
		redirectBadTTL = oldTTL
		defaultRedirectHealth.reset()
	})

	payload := bytes.Repeat([]byte("0123456789abcdef"), 32<<10) // 512 KiB (> vodHeadCacheSize)

	deadCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer deadCDN.Close()

	healthyCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(payload))
	}))
	defer healthyCDN.Close()

	var pinnedFail atomic.Bool
	pinnedCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pinnedFail.Load() {
			http.Redirect(w, r, deadCDN.URL+"/clip", http.StatusFound)
			return
		}
		http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(payload))
	}))
	defer pinnedCDN.Close()

	var originCalls atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if originCalls.Add(1) == 1 {
			http.Redirect(w, r, pinnedCDN.URL+"/v1", http.StatusFound)
			return
		}
		http.Redirect(w, r, healthyCDN.URL+"/v2", http.StatusFound)
	}))
	defer origin.Close()

	pu, rel, err := localProxy.registerOptions(t.Context(), origin.URL+"/aweme/v1/play/?video_id=1", StreamOptions{
		Client: origin.Client(),
	}, true)
	if err != nil {
		t.Fatalf("registerOptions failed: %v", err)
	}
	defer rel()

	// Drop headRest so the tail Range request must hit upstream.
	route := localProxy.routeOf(pu)
	route.dropHeadRest()
	// Now pinnedCDN always redirects to deadCDN.
	pinnedFail.Store(true)

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, pu, nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", vodHeadCacheSize+1024, vodHeadCacheSize+2047))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("tail range request failed: %v", err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	want := payload[vodHeadCacheSize+1024 : vodHeadCacheSize+2048]
	if resp.StatusCode != http.StatusPartialContent || !bytes.Equal(got, want) {
		t.Fatalf("tail range status=%d len=%d match=%v", resp.StatusCode, len(got), bytes.Equal(got, want))
	}
	if cur := route.currentSource(); !strings.HasPrefix(cur, healthyCDN.URL) {
		t.Fatalf("route source after fallback = %q, want prefix %q", cur, healthyCDN.URL)
	}
}

// Weak-network redirector: each redirect hop and response header arrives within
// vodPreflightIdle even though total wall-clock time exceeds vodPreflightIdle.
func TestStreamProxySlowRedirectorExtendsPreflightIdle(t *testing.T) {
	oldIdle, oldMax := vodPreflightIdle, vodPreflightMax
	vodPreflightIdle = 120 * time.Millisecond
	vodPreflightMax = 3 * time.Second
	t.Cleanup(func() {
		vodPreflightIdle, vodPreflightMax = oldIdle, oldMax
	})

	payload := bytes.Repeat([]byte("redirect-ok-1234"), 2048)
	finalCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(75 * time.Millisecond)
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	defer finalCDN.Close()

	hop2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(75 * time.Millisecond)
		http.Redirect(w, r, finalCDN.URL+"/video.mp4", http.StatusFound)
	}))
	defer hop2.Close()

	hop1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(75 * time.Millisecond)
		http.Redirect(w, r, hop2.URL+"/hop2", http.StatusFound)
	}))
	defer hop1.Close()

	// Total hop latency is ~225 ms > 120 ms vodPreflightIdle, but every hop
	// delivers headers within 75 ms so progress bumps must keep preflight alive.
	pu, rel, err := localProxy.registerOptions(t.Context(), hop1.URL+"/aweme/v1/play/?video_id=slow", StreamOptions{
		Client: hop1.Client(),
	}, true)
	if err != nil {
		t.Fatalf("slow redirector preflight failed: %v", err)
	}
	defer rel()

	resp, err := http.Get(pu)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read after slow redirect err=%v len=%d want=%d", err, len(got), len(payload))
	}
}

// Primary CDN timeout or 403 falls back cleanly to StreamOptions.FallbackSources.
func TestStreamProxyPreflightFallbackSources(t *testing.T) {
	oldIdle, oldMax := vodPreflightIdle, vodPreflightMax
	vodPreflightIdle = 120 * time.Millisecond
	vodPreflightMax = 3 * time.Second
	t.Cleanup(func() {
		vodPreflightIdle, vodPreflightMax = oldIdle, oldMax
	})

	payload := bytes.Repeat([]byte("fallback-cdn-ok!"), 2048)
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	defer healthy.Close()

	hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer hanging.Close()

	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer forbidden.Close()

	for _, tc := range []struct {
		name      string
		primary   string
		fallbacks []string
	}{
		{
			name:      "timeout primary falls back",
			primary:   hanging.URL + "/aweme/v1/play/?video_id=1",
			fallbacks: []string{forbidden.URL + "/dead.mp4", healthy.URL + "/good.mp4"},
		},
		{
			name:      "403 primary falls back",
			primary:   forbidden.URL + "/aweme/v1/play/?video_id=2",
			fallbacks: []string{healthy.URL + "/good.mp4"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pu, rel, err := localProxy.registerOptions(t.Context(), tc.primary, StreamOptions{
				FallbackSources: tc.fallbacks,
				Client:          healthy.Client(),
			}, true)
			if err != nil {
				t.Fatalf("registerOptions with fallback failed: %v", err)
			}
			defer rel()

			route := localProxy.routeOf(pu)
			if cur := route.currentSource(); !strings.HasPrefix(cur, healthy.URL) {
				t.Fatalf("route source = %q, want prefix %q", cur, healthy.URL)
			}
			resp, err := http.Get(pu)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("read fallback stream err=%v len=%d want=%d", err, len(got), len(payload))
			}
		})
	}
}

func TestEncryptedHLSSegmentWithRandomSyncBytesNotTruncated(t *testing.T) {
	t.Parallel()

	ciphertext := make([]byte, 800)
	for i := range ciphertext {
		b := byte((i*73 + 19) & 0xFF)
		if b == 0x47 {
			b = 0x48
		}
		ciphertext[i] = b
	}
	ciphertext[40] = 0x47
	ciphertext[40+tsPacketSize] = 0x47
	ciphertext[40+2*tsPacketSize] = 0x47

	keyBytes := []byte("0123456789abcdef")
	playlist := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXT-X-KEY:METHOD=AES-128,URI=\"enc.key\"\n#EXTINF:4.0,\nseg0.ts\n#EXT-X-ENDLIST\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, playlist)
		case "/enc.key":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(keyBytes)
		case "/seg0.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(ciphertext)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var teed atomic.Int32
	pu, rel, err := localProxy.registerOptions(t.Context(), srv.URL+"/index.m3u8", StreamOptions{
		Client: srv.Client(),
		onSegmentAudio: func([]byte, string) {
			teed.Add(1)
		},
	}, true)
	if err != nil {
		t.Fatalf("registerOptions: %v", err)
	}
	defer rel()

	presp, err := http.Get(pu)
	if err != nil {
		t.Fatalf("GET rewritten playlist: %v", err)
	}
	pbody, _ := io.ReadAll(presp.Body)
	presp.Body.Close()

	var segURL string
	for _, line := range strings.Split(string(pbody), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "http://") && strings.Contains(line, "/seg.ts") {
			segURL = line
			break
		}
	}
	if segURL == "" {
		t.Fatalf("rewritten playlist missing seg.ts URL:\n%s", string(pbody))
	}

	sresp, err := http.Get(segURL)
	if err != nil {
		t.Fatalf("GET seg.ts: %v", err)
	}
	got, _ := io.ReadAll(sresp.Body)
	sresp.Body.Close()

	if sresp.StatusCode != http.StatusOK {
		t.Fatalf("GET seg.ts status = %d", sresp.StatusCode)
	}
	if len(got) != len(ciphertext) || !bytes.Equal(got, ciphertext) {
		t.Fatalf("seg.ts length = %d (want %d), exact match = %v", len(got), len(ciphertext), bytes.Equal(got, ciphertext))
	}
	if teed.Load() != 0 {
		t.Fatalf("encrypted seg.ts unexpectedly teed into onSegmentAudio %d times", teed.Load())
	}
}
