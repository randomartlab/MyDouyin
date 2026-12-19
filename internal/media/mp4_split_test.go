package media

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The player needs bytes just past the probe while the rest of the first
// 2 MiB block is still in flight. Both tracks must see those bytes.
func TestMP4SplitStartsOnPreflightConnection(t *testing.T) {
	data, _ := mp4SplitFixture("mp4a", false, 3<<20)
	var hits atomic.Int32
	gate := make(chan struct{})
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		from, to := 0, len(data)-1
		if r.Header.Get("Range") != "bytes=0-" {
			fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &from, &to)
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, len(data)))
		w.Header().Set("Content-Length", fmt.Sprint(to-from+1))
		w.WriteHeader(http.StatusPartialContent)
		cut := min(to+1, vodHeadCacheSize+(64<<10))
		w.Write(data[from:cut])
		w.(http.Flusher).Flush()
		select {
		case <-gate:
			w.Write(data[cut : to+1])
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(cdn.Close)
	proxyURL, route := openMP4SplitTestRoute(t, cdn)
	route.mp4.active.Store(true)
	base := strings.TrimSuffix(proxyURL, "stream.mp4")
	// Bound the old implementation's wait so the failing run also finishes.
	timer := time.AfterFunc(500*time.Millisecond, func() { close(gate) })
	defer func() {
		if timer.Stop() {
			close(gate)
		}
	}()
	start := time.Now()
	for _, leaf := range []string{mp4SplitVideo, mp4SplitAudio} {
		if got := readMP4ProxyRange(t, base+leaf, vodHeadCacheSize, vodHeadCacheSize+4095); !bytes.Equal(got, data[vodHeadCacheSize:vodHeadCacheSize+4096]) {
			t.Fatal("wrong startup bytes")
		}
	}
	t.Logf("both track reads in %v, upstream requests %d", time.Since(start), hits.Load())
	select {
	case <-gate:
		t.Error("first samples waited for the entire block")
	default:
	}
	if hits.Load() != 1 {
		t.Error("did not continue the preflight response")
	}
}

func TestSlowMP4PlaysMuxedOverOneContinuousResponse(t *testing.T) {
	t.Run("cold", func(t *testing.T) { testSlowMP4(t, false) })
	t.Run("preloaded fallback", func(t *testing.T) { testSlowMP4(t, true) })
}

func testSlowMP4(t *testing.T, warm bool) {
	old := splitAudioSupported
	splitAudioSupported = true
	t.Cleanup(func() { splitAudioSupported = old })
	data, _ := mp4SplitFixture("mp4a", false, 3<<20)
	var hits, sent atomic.Int64
	closed := make(chan struct{})
	const chunk = 16 << 10
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/expired" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		hit := hits.Add(1)
		if warm && hit == 1 && r.Header.Get("Range") != fmt.Sprintf("bytes=0-%d", vodHeadCacheSize-1) {
			t.Errorf("unbounded preload %q", r.Header.Get("Range"))
		}
		if (!warm && hit == 1) || (warm && hit == 2) {
			defer close(closed)
		}
		start, end, _, _ := parseSingleByteRange(r.Header.Get("Range"), int64(len(data)))
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", fmt.Sprint(end-start+1))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
		w.WriteHeader(http.StatusPartialContent)
		for pos := start; pos <= end; pos += chunk {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(chunk * time.Second / (150 << 10)):
			}
			n, err := w.Write(data[pos:min(pos+chunk, end+1)])
			sent.Add(int64(n))
			if err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
	}))
	defer cdn.Close()
	proxy := &streamProxy{routes: make(map[string]*proxyRoute), client: cdn.Client()}
	source, opts, wantHits := cdn.URL+"/stream.mp4", StreamOptions{SplitMP4Audio: true}, int64(1)
	if warm {
		opts.FallbackSources = []string{source}
		source, opts, wantHits = cdn.URL+"/expired", opts.forPreload(), 2
	}
	pu, release, err := proxy.registerOptions(t.Context(), source, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	route := proxy.routeOf(pu)
	if route.mp4 != nil {
		t.Error("started separate audio despite a block taking longer than the audio stall budget")
	}
	live := &Live{route: route}
	if live.CanPreload(time.Second, 100*time.Second) {
		t.Error("next video started with less than a head buffered")
	}
	if got := readMP4ProxyRange(t, pu, 0, chunk-1); !bytes.Equal(got, data[:chunk]) || hits.Load() != 1 {
		t.Fatal("cached prefix was not reused")
	}
	for i := 0; i < 3; i++ {
		pos := vodHeadCacheSize + i*chunk
		if got := readMP4ProxyRange(t, pu, pos, pos+chunk-1); !bytes.Equal(got, data[pos:pos+chunk]) {
			t.Fatal("wrong media bytes")
		}
	}
	if !live.CanPreload(time.Second, 100*time.Second) {
		t.Error("did not allow preload after buffer filled")
	}
	release()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("old stream still downloading after release")
	}
	n, _ := route.progress()
	t.Logf("CDN requests=%d sent=%d consumed=%d", hits.Load(), sent.Load(), n)
	if hits.Load() != wantHits || n != vodHeadCacheSize+3*chunk {
		t.Error("sequential reads reopened the CDN response or miscounted progress")
	}
}

func TestMP4SplitSharesRanges(t *testing.T) {
	data, soundType := mp4SplitFixture("mp4a", false, 2*(mp4SplitBlock+vodHeadCacheSize))
	var chunks atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-" {
			chunks.Add(1)
		}
		http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(cdn.Close)
	proxyURL, route := openMP4SplitTestRoute(t, cdn)
	route.dropHeadRest()
	route.mp4.active.Store(true)
	base := strings.TrimSuffix(proxyURL, "stream.mp4")

	// Both native readers ask for overlapping bytes. The audio range lands
	// near the end, and the video range includes the patched trak type.
	seek := len(data) - 100
	for _, leaf := range []string{mp4SplitAudio, mp4SplitVideo} {
		t.Run(leaf, func(t *testing.T) {
			t.Parallel()
			if got := readMP4ProxyRange(t, base+leaf, seek, seek+79); !bytes.Equal(got, data[seek:seek+80]) {
				t.Fatal("wrong bytes after seeking into mdat")
			}
			want := bytes.Clone(data[soundType-3 : soundType+7])
			if leaf == mp4SplitVideo {
				copy(want[3:], "free")
			}
			if got := readMP4ProxyRange(t, base+leaf, soundType-3, soundType+6); !bytes.Equal(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
	t.Cleanup(func() {
		if n := chunks.Load(); n != 1 {
			t.Errorf("overlapping seek made %d upstream requests, want one", n)
		}
	})
}

func TestMP4SplitWithMovieIndexBeyondPreflight(t *testing.T) {
	for _, tc := range []struct {
		name string
		moov int
	}{
		{"past the preflight head", vodHeadCacheSize + 4096},
		// Douyin's index grows about 48 KB a minute: an hour is 3 MB (#943).
		{"an hour-long Douyin video", 3 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, soundType := mp4SplitFixture("mp4a", false, 2*vodHeadCacheSize)
			padding := buildMP4Box("free", make([]byte, tc.moov))
			data = bytes.Join([][]byte{data[:soundType-4], padding, data[soundType-4:]}, nil)
			moov := data[binary.BigEndian.Uint32(data):]
			binary.BigEndian.PutUint32(moov, binary.BigEndian.Uint32(moov)+uint32(len(padding)))
			soundType += len(padding)
			cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(data))
			}))
			t.Cleanup(cdn.Close)
			proxyURL, route := openMP4SplitTestRoute(t, cdn)
			route.dropHeadRest()
			route.mp4.active.Store(true)
			base := strings.TrimSuffix(proxyURL, "stream.mp4")
			video := get(t, base+mp4SplitVideo)
			wantVideo := bytes.Clone(data)
			copy(wantVideo[soundType:], "free")
			if !bytes.Equal(video, wantVideo) {
				t.Fatal("video response did not remove only the audio track from the extended moov")
			}
			if audio := get(t, base+mp4SplitAudio); !bytes.Equal(audio, data) {
				t.Fatal("audio response changed the original MP4")
			}
		})
	}
}

// Hongguo sends its episodes as single CENC MP4s. Split, they keep their
// pitch at any speed on Windows (#223): both tracks read the bytes the
// proxy decrypts, which is what stream.mp4 gives.
func TestMP4SplitDecryptedCENC(t *testing.T) {
	data, soundType := mp4SplitFixture("mp4a", false, 2*(mp4SplitBlock+vodHeadCacheSize))
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(cdn.Close)
	old := splitAudioSupported
	splitAudioSupported = true
	defer func() { splitAudioSupported = old }()
	proxy := &streamProxy{routes: make(map[string]*proxyRoute), client: cdn.Client()}
	proxyURL, release, err := proxy.registerOptions(t.Context(), cdn.URL+"/stream.mp4", StreamOptions{SplitMP4Audio: true, DecryptKey: []byte("0123456789abcdef")}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	route := proxy.routeOf(proxyURL)
	if route.mp4 == nil {
		t.Fatal("encrypted progressive AAC MP4 was not split")
	}
	route.mp4.active.Store(true)
	base := strings.TrimSuffix(proxyURL, "stream.mp4")
	wantVideo := bytes.Clone(data)
	copy(wantVideo[soundType:], "free")
	if got := get(t, base+mp4SplitVideo); !bytes.Equal(got, wantVideo) {
		t.Fatal("video response is not the decrypted file without its audio track")
	}
	if got := get(t, base+mp4SplitAudio); !bytes.Equal(got, data) {
		t.Fatal("audio response is not the decrypted file")
	}
}

func TestMP4SplitRevertsToOriginalCDNResponse(t *testing.T) {
	data, _ := mp4SplitFixture("mp4a", false, 2*(mp4SplitBlock+vodHeadCacheSize))
	changed := bytes.Clone(data)
	changed[8] = 'X'
	var updated atomic.Bool
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if updated.Load() {
			w.Header().Set("ETag", `"new"`)
			http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(changed))
			return
		}
		w.Header().Set("ETag", `"old"`)
		http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(cdn.Close)
	proxyURL, route := openMP4SplitTestRoute(t, cdn)
	route.dropHeadRest()
	route.mp4.active.Store(true)
	updated.Store(true)
	base := strings.TrimSuffix(proxyURL, "stream.mp4")
	resp, err := http.Get(base + mp4SplitVideo)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if err == nil {
		t.Fatal("video response accepted a different revision of the source")
	}
	if got := get(t, proxyURL); !bytes.Equal(got, changed) {
		t.Fatal("fallback did not serve the unmodified, current source")
	}
}

func TestMP4SplitRequiresProgressiveAAC(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name       string
		codec      string
		fragmented bool
	}{
		{"non-AAC", "Opus", false},
		{"fragmented", "mp4a", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			data, _ := mp4SplitFixture(test.codec, test.fragmented, 2*(mp4SplitBlock+vodHeadCacheSize))
			if patch, ok := mp4AudioTrackPatch(data[:vodHeadCacheSize], uint64(len(data))); ok {
				t.Fatalf("unsupported MP4 offered a patch at %d", patch.offset)
			}
		})
	}
}

// A Douyin video over 16 MiB splits too, so it keeps its pitch at 2x (#78):
// the two readers going through it together fetch it about once, and hold
// no more than mp4SplitKeep blocks.
func TestMP4SplitLargeFileHoldsAWindow(t *testing.T) {
	data, _ := mp4SplitFixture("mp4a", false, 40<<20)
	var fetched atomic.Int64
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-" {
			var from, to int64
			fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &from, &to)
			fetched.Add(to - from + 1)
		}
		http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(cdn.Close)
	proxyURL, route := openMP4SplitTestRoute(t, cdn)
	route.dropHeadRest()
	route.mp4.active.Store(true)
	base := strings.TrimSuffix(proxyURL, "stream.mp4")

	const step = 1 << 20
	for at := 0; at < len(data); at += step {
		end := min(at+step, len(data)) - 1
		for _, leaf := range []string{mp4SplitAudio, mp4SplitVideo} {
			got := readMP4ProxyRange(t, base+leaf, at, end)
			if at > vodHeadCacheSize && !bytes.Equal(got, data[at:end+1]) {
				t.Fatalf("%s: wrong bytes at %d", leaf, at)
			}
		}
	}
	if n := fetched.Load(); n > int64(len(data)) {
		t.Errorf("reading %d bytes twice fetched %d upstream, want each block once", len(data), n)
	}
	route.mp4.mu.Lock()
	held := len(route.mp4.blocks)
	route.mp4.mu.Unlock()
	if held > mp4SplitKeep {
		t.Errorf("holding %d blocks, want at most %d", held, mp4SplitKeep)
	}
	// Back at the start, a block let go is fetched again.
	from := vodHeadCacheSize + 100
	if got := readMP4ProxyRange(t, base+mp4SplitAudio, from, from+99); !bytes.Equal(got, data[from:from+100]) {
		t.Fatal("wrong bytes after seeking back to a dropped block")
	}
}

// A mid-block CDN drop resumes from the last published byte instead of
// truncating the 206 response and permanently failing mp4Split (#393).
func TestMP4SplitRetriesMidBlockDrop(t *testing.T) {
	data, _ := mp4SplitFixture("mp4a", false, mp4SplitBlock+vodHeadCacheSize)
	blockStart := vodHeadCacheSize
	blockEnd := blockStart + mp4SplitBlock - 1
	cutLen := mp4SplitBlock/2 + 123

	var rangeHits atomic.Int32
	var secondFrom atomic.Int64
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if rng == "bytes=0-" {
			http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(data))
			return
		}
		var from, to int
		if _, err := fmt.Sscanf(rng, "bytes=%d-%d", &from, &to); err != nil {
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		hit := rangeHits.Add(1)
		if hit == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			fmt.Fprintf(rw, "HTTP/1.1 206 Partial Content\r\nContent-Type: video/mp4\r\nContent-Range: bytes %d-%d/%d\r\nContent-Length: %d\r\n\r\n",
				from, to, len(data), to-from+1)
			_, _ = rw.Write(data[from : from+cutLen])
			_ = rw.Flush()
			_ = conn.Close()
			return
		}
		secondFrom.Store(int64(from))
		http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(cdn.Close)

	proxyURL, route := openMP4SplitTestRoute(t, cdn)
	route.dropHeadRest()
	route.mp4.active.Store(true)
	base := strings.TrimSuffix(proxyURL, "stream.mp4")

	got := readMP4ProxyRange(t, base+mp4SplitVideo, blockStart, blockEnd)
	if !bytes.Equal(got, data[blockStart:blockEnd+1]) {
		t.Fatalf("got %d bytes that differ from expected block", len(got))
	}
	if route.mp4.failed.Load() {
		t.Fatal("mp4Split marked failed despite successful mid-block resume")
	}
	if hits := rangeHits.Load(); hits != 2 {
		t.Fatalf("upstream range requests = %d, want 2", hits)
	}
	wantResume := int64(blockStart + cutLen)
	if gotFrom := secondFrom.Load(); gotFrom != wantResume {
		t.Fatalf("retry requested bytes from %d, want %d", gotFrom, wantResume)
	}
}

// Disabling mp4Split before native fallback makes stream.mp4 bypass split
// blocks even when mp4Split.failed is still false (#393).
func TestMP4SplitDisableRoutesStreamMP4Directly(t *testing.T) {
	data, _ := mp4SplitFixture("mp4a", false, mp4SplitBlock+vodHeadCacheSize)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "stream.mp4", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(cdn.Close)

	proxyURL, route := openMP4SplitTestRoute(t, cdn)
	route.dropHeadRest()
	route.mp4.active.Store(true)
	route.mp4.disable()

	if route.mp4.active.Load() {
		t.Fatal("mp4Split remained active after disable")
	}
	if route.mp4.playCtx.Err() == nil {
		t.Fatal("mp4Split playCtx remained live after disable")
	}
	got := get(t, proxyURL)
	if !bytes.Equal(got, data) {
		t.Fatal("stream.mp4 did not return unmodified source after mp4Split.disable")
	}
	route.mp4.mu.Lock()
	blocks := len(route.mp4.blocks)
	route.mp4.mu.Unlock()
	if blocks != 0 {
		t.Fatalf("stream.mp4 allocated %d mp4Split blocks after disable, want 0", blocks)
	}
}

// #408: a 2 MiB mp4Split block downloaded at 50-150 KB/s takes longer than
// mp4SplitRangeTimeout in total wall-clock time; active byte progress must
// reset the inactivity timer so the block succeeds without failing mp4Split.
func TestMP4SplitSlowStreamSurvivesPastIdleTimeout(t *testing.T) {
	oldTimeout := mp4SplitRangeTimeout
	mp4SplitRangeTimeout = 140 * time.Millisecond
	t.Cleanup(func() { mp4SplitRangeTimeout = oldTimeout })

	data, _ := mp4SplitFixture("mp4a", false, vodHeadCacheSize+256<<10)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, partial, ok := parseSingleByteRange(r.Header.Get("Range"), int64(len(data)))
		if !ok {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		if partial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.WriteHeader(http.StatusPartialContent)
		}
		fl, _ := w.(http.Flusher)
		// Send the initial head quickly, then trickle the tail slower than mp4SplitRangeTimeout total.
		pos := start
		if pos < vodHeadCacheSize {
			hi := min(int64(vodHeadCacheSize), end+1)
			_, _ = w.Write(data[pos:hi])
			if fl != nil {
				fl.Flush()
			}
			pos = hi
		}
		const chunk = 32 << 10
		for pos <= end {
			hi := min(pos+chunk, end+1)
			if _, err := w.Write(data[pos:hi]); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
			pos = hi
			time.Sleep(40 * time.Millisecond) // ~8 chunks ≈ 320 ms > 140 ms idle
		}
	}))
	defer cdn.Close()

	proxyURL, route := openMP4SplitTestRoute(t, cdn)
	route.mp4.active.Store(true)
	base := proxyURL[:strings.LastIndexByte(proxyURL, '/')+1]
	blockStart := len(route.mp4.head)
	blockEnd := len(data) - 1

	got := readMP4ProxyRange(t, base+mp4SplitVideo, blockStart, blockEnd)
	if !bytes.Equal(got, data[blockStart:blockEnd+1]) {
		t.Fatalf("slow mp4Split block mismatch: got %d bytes, want %d", len(got), blockEnd-blockStart+1)
	}
	if route.mp4.failed.Load() {
		t.Fatal("mp4Split marked failed despite continuous slow progress")
	}
	if total, lastAt := route.progress(); total < int64(len(data)) || lastAt.IsZero() {
		t.Fatalf("route progress = (%d, %v), want >= %d", total, lastAt, len(data))
	}
}

// A moov the link cannot bring before the preflight's deadline is not waited
// for: the video plays unsplit at once, on the connection its head came on,
// instead of after the whole deadline on a new one (#522).
func TestMP4SplitSkipsMoovTheLinkCannotBringInTime(t *testing.T) {
	oldMax := vodPreflightMax
	vodPreflightMax = 2 * time.Second
	t.Cleanup(func() { vodPreflightMax = oldMax })

	small, _ := mp4SplitFixture("mp4a", false, 6)
	ftypEnd := int(binary.BigEndian.Uint32(small))
	moovEnd := ftypEnd + int(binary.BigEndian.Uint32(small[ftypEnd:]))
	moov := append(bytes.Clone(small[ftypEnd:moovEnd]), buildMP4Box("free", make([]byte, 1<<20))...)
	binary.BigEndian.PutUint32(moov, uint32(len(moov)))
	data := append(append(bytes.Clone(small[:ftypEnd]), moov...), small[moovEnd:]...)

	// 256 KiB/s: the head comes in a second, the 1 MiB moov would take four more.
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, _, ok := parseSingleByteRange(r.Header.Get("Range"), int64(len(data)))
		if !ok {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
		w.WriteHeader(http.StatusPartialContent)
		const chunk = 16 << 10
		for pos := start; pos <= end; pos += chunk {
			if _, err := w.Write(data[pos:min(pos+chunk, end+1)]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(chunk * time.Second / (256 << 10))
		}
	}))
	defer cdn.Close()

	old := splitAudioSupported
	splitAudioSupported = true
	defer func() { splitAudioSupported = old }()
	proxy := &streamProxy{routes: make(map[string]*proxyRoute), client: cdn.Client()}
	t0 := time.Now()
	proxyURL, release, err := proxy.registerOptions(t.Context(), cdn.URL+"/stream.mp4", StreamOptions{SplitMP4Audio: true}, true)
	took := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	route := proxy.routeOf(proxyURL)
	if took >= vodPreflightMax {
		t.Fatalf("preflight took %v, the whole deadline, for a moov it could not read", took)
	}
	if route.mp4 != nil {
		t.Fatal("split a file whose moov was not read")
	}
	if route.headRest == nil {
		t.Fatal("dropped the connection the video was coming on")
	}
}

func openMP4SplitTestRoute(t *testing.T, cdn *httptest.Server) (string, *proxyRoute) {
	t.Helper()
	old := splitAudioSupported
	splitAudioSupported = true
	defer func() { splitAudioSupported = old }()
	proxy := &streamProxy{routes: make(map[string]*proxyRoute), client: cdn.Client()}
	proxyURL, release, err := proxy.registerOptions(t.Context(), cdn.URL+"/stream.mp4", StreamOptions{SplitMP4Audio: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	route := proxy.routeOf(proxyURL)
	if route.mp4 == nil {
		t.Fatal("proxy did not recognize the progressive AAC MP4")
	}
	return proxyURL, route
}

func readMP4ProxyRange(t *testing.T, target string, from, to int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-%d/", from, to)) {
		t.Fatalf("bad range response: HTTP %d %q", resp.StatusCode, resp.Header.Get("Content-Range"))
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func mp4SplitFixture(audioCodec string, fragmented bool, mdatSize int) (data []byte, audioType int) {
	track := func(handler, codec string, entry []byte) []byte {
		hdlr := buildMP4FullBox("hdlr", 0, 0, append(make([]byte, 4), handler...))
		stsd := buildMP4FullBox("stsd", 0, 0, append([]byte{0, 0, 0, 1}, buildMP4Box(codec, entry)...))
		// One sample: a progressive file to the CENC proxy too.
		stsz := buildMP4FullBox("stsz", 0, 0, []byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 6})
		stsc := buildMP4FullBox("stsc", 0, 0, []byte{0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1})
		stco := buildMP4FullBox("stco", 0, 0, []byte{0, 0, 0, 1, 0, 0, 0, 0})
		minf := buildMP4Box("minf", buildMP4Box("stbl", bytes.Join([][]byte{stsd, stsz, stsc, stco}, nil)))
		return buildMP4Box("trak", buildMP4Box("mdia", append(hdlr, minf...)))
	}
	ftyp := buildMP4Box("ftyp", []byte("isom\x00\x00\x00\x01isom"))
	videoTrack := track("vide", "avc1", make([]byte, 78))
	audioTrack := track("soun", audioCodec, append(make([]byte, 28), buildESDS([2]byte{0x11, 0x90})...))
	moovBody := append(videoTrack, audioTrack...)
	if fragmented {
		moovBody = append(moovBody, buildMP4Box("mvex", nil)...)
	}
	data = append(ftyp, buildMP4Box("moov", moovBody)...)
	data = append(data, buildMP4Box("mdat", bytes.Repeat([]byte("sample"), mdatSize/6))...)
	return data, len(ftyp) + 8 + len(videoTrack) + 4
}
