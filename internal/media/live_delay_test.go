package media

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClampLiveDelay(t *testing.T) {
	if got := ClampLiveDelay(-5 * time.Second); got != 0 {
		t.Fatalf("negative delay = %v, want 0", got)
	}
	if got := ClampLiveDelay(0); got != 0 {
		t.Fatalf("zero delay = %v, want 0", got)
	}
	if got := ClampLiveDelay(10 * time.Second); got != 10*time.Second {
		t.Fatalf("10s delay = %v, want 10s", got)
	}
	if got := ClampLiveDelay(90 * time.Second); got != MaxLiveDelay {
		t.Fatalf("90s delay = %v, want %v", got, MaxLiveDelay)
	}
}

func TestFLVPlanDelaySlidingWindowTSAndFMP4(t *testing.T) {
	t.Run("TS live delay monotonic and buffering state", func(t *testing.T) {
		p := &flvPlan{live: true, grew: make(chan struct{})}
		p.setDelay(6 * time.Second)
		pushTS := func(seg flvSeg) {
			p.mu.Lock()
			p.segs = append(p.segs, seg)
			p.dropLocked(len(p.segs) - p.tsWindowCap())
			p.mu.Unlock()
		}

		// Add 2 segments (4s total < 6s delay): should pin to single earliest segment 0
		// so playlist never regresses when tail reaches 6s, and report delayBuffering=true.
		for i := range 2 {
			pushTS(flvSeg{seq: i, dur: 2000})
		}
		pl := p.playlist(false)
		if !p.isDelayBuffering() {
			t.Fatal("expected isDelayBuffering=true while accumulating initial delay")
		}
		if !strings.Contains(pl, "#EXT-X-MEDIA-SEQUENCE:0\n") || !strings.Contains(pl, "flv/0.ts\n") {
			t.Fatalf("initial buffered playlist missing segment 0:\n%s", pl)
		}
		if strings.Contains(pl, "flv/1.ts\n") {
			t.Fatalf("initial buffered playlist should pin to single earliest segment to prevent regression:\n%s", pl)
		}

		// Add up to 12 segments (24s total, 2s each). With 6s delay behind live edge,
		// tail >= 6000ms holds back seqs 9,10,11 (3*2000=6000ms), exposing endIdx=8.
		for i := 2; i < 12; i++ {
			pushTS(flvSeg{seq: i, dur: 2000, disc: i == 2})
		}
		pl = p.playlist(false)
		if p.isDelayBuffering() {
			t.Fatal("expected isDelayBuffering=false once delay buffer is full")
		}
		if strings.Contains(pl, "flv/9.ts\n") || strings.Contains(pl, "flv/10.ts\n") || strings.Contains(pl, "flv/11.ts\n") {
			t.Fatalf("delayed TS playlist leaked live edge segments:\n%s", pl)
		}
		if !strings.Contains(pl, "flv/8.ts\n") {
			t.Fatalf("delayed TS playlist missing expected delayed edge flv/8.ts:\n%s", pl)
		}
		// flvLiveWindow is 8, so exposed seqs are 1..8 -> MEDIA-SEQUENCE:1.
		if !strings.Contains(pl, "#EXT-X-MEDIA-SEQUENCE:1\n") {
			t.Fatalf("expected MEDIA-SEQUENCE:1, got:\n%s", pl)
		}
		if !strings.Contains(pl, "#EXT-X-DISCONTINUITY\n") {
			t.Fatalf("expected discontinuity marker preserved inside window:\n%s", pl)
		}

		// Advance further so seq 2 (discontinuity) moves ahead of visible startIdx;
		// EXT-X-DISCONTINUITY-SEQUENCE must increment to 1.
		for i := 12; i < 16; i++ {
			pushTS(flvSeg{seq: i, dur: 2000})
		}
		pl = p.playlist(false)
		if !strings.Contains(pl, "#EXT-X-DISCONTINUITY-SEQUENCE:1\n") {
			t.Fatalf("expected DISCONTINUITY-SEQUENCE:1 once disc fell behind window:\n%s", pl)
		}
	})

	t.Run("fMP4 frag live delay", func(t *testing.T) {
		p := &flvPlan{live: true, frag: true, started: true, grew: make(chan struct{})}
		p.setDelay(4 * time.Second)
		if capWin := p.fragWindowCap(); capWin <= fragWindow {
			t.Fatalf("fragWindowCap() = %d, want > %d when delayed", capWin, fragWindow)
		}
		// 400ms fragments; 25 fragments = 10s. 4s delay holds back 10 fragments (15..24),
		// so newest exposed fragment is seq 14.
		for i := range 25 {
			p.addFrag(flvSeg{seq: i, dur: 400, init: 0})
		}
		pl := p.playlist(false)
		if strings.Contains(pl, "flv/15.m4s\n") || strings.Contains(pl, "flv/24.m4s\n") {
			t.Fatalf("delayed fMP4 playlist leaked live edge fragments:\n%s", pl)
		}
		if !strings.Contains(pl, "flv/14.m4s\n") {
			t.Fatalf("delayed fMP4 playlist missing expected edge flv/14.m4s:\n%s", pl)
		}
	})
}

func TestHLSDelayBufferDurationByteRangeAndReset(t *testing.T) {
	// 1-second segments at full 30-second delay must retain enough history by actual duration.
	buf := newHLSDelayBuffer(30 * time.Second)
	if buf == nil {
		t.Fatal("expected non-nil hlsDelayBuffer")
	}
	base, _ := url.Parse("https://cdn.example.com/live/sub/stream.m3u8")

	// Master and VOD playlists pass through untouched.
	master := "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=3000000\n720p.m3u8\n"
	if got := buf.apply(master, base); got != master {
		t.Fatalf("master playlist modified:\n%s", got)
	}
	vod := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1.0,\nseg0.ts\n#EXT-X-ENDLIST\n"
	if got := buf.apply(vod, base); got != vod {
		t.Fatalf("VOD playlist modified:\n%s", got)
	}

	makeOneSec := func(start, count int) string {
		var b strings.Builder
		fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:4\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-DISCONTINUITY-SEQUENCE:2\n#EXT-X-MAP:URI=\"init.mp4\"\n", start)
		for i := start; i < start+count; i++ {
			if i == start {
				b.WriteString("#EXT-X-BYTERANGE:100@0\n")
			} else {
				b.WriteString("#EXT-X-BYTERANGE:100\n")
			}
			fmt.Fprintf(&b, "#EXTINF:1.0,\nseg%d.m4s\n", i)
		}
		return b.String()
	}

	var out string
	for start := 100; start <= 135; start++ {
		out = buf.apply(makeOneSec(start, 4), base)
	}
	// Retained seqs 100..138 (39 segs = 39s). With 30s delay, seqs 109..138 (30s) are held back,
	// so newest visible segment is seg108.m4s.
	if buf.isDelayBuffering() {
		t.Fatal("expected isDelayBuffering=false after 39s of 1s segments accumulated")
	}
	if strings.Contains(out, "seg109.m4s") || strings.Contains(out, "seg138.m4s") {
		t.Fatalf("30s delayed 1s-segment playlist leaked live edge:\n%s", out)
	}
	if !strings.Contains(out, "https://cdn.example.com/live/sub/seg108.m4s\n") {
		t.Fatalf("30s delayed 1s-segment playlist missing seg108.m4s:\n%s", out)
	}
	if !strings.Contains(out, `#EXT-X-MAP:URI="https://cdn.example.com/live/sub/init.mp4"`) {
		t.Fatalf("expected resolved EXT-X-MAP URI:\n%s", out)
	}
	if !strings.Contains(out, "#EXT-X-DISCONTINUITY-SEQUENCE:2\n") {
		t.Fatalf("expected upstream DISCONTINUITY-SEQUENCE:2 preserved:\n%s", out)
	}
	if !strings.Contains(out, "#EXT-X-BYTERANGE:100@0\n") {
		t.Fatalf("expected explicit materialized BYTERANGE offset:\n%s", out)
	}

	// Forward sequence gap (e.g. missed segments 139..150 -> jump to 155) resets cleanly instead of faking continuity.
	gapOut := buf.apply(makeOneSec(155, 3), base)
	if !strings.Contains(gapOut, "#EXT-X-MEDIA-SEQUENCE:155\n") {
		t.Fatalf("expected clean reset on forward sequence gap:\n%s", gapOut)
	}
}

func TestHLSDelayStoreMultiRenditionAndProxyFirstGet(t *testing.T) {
	// 1. Concurrent multi-rendition isolation with rotating signed URLs.
	store := newHLSDelayStore(4 * time.Second)
	var wg sync.WaitGroup
	for _, kind := range []string{"video", "audio"} {
		k := kind
		wg.Add(1)
		go func() {
			defer wg.Done()
			for step := range 8 {
				u, _ := url.Parse(fmt.Sprintf("https://cdn.example.com/%s/index.m3u8?quality=1080p&token=rot-%d", k, step))
				pl := fmt.Sprintf("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:%d\n#EXTINF:2.0,\n%s-%d.ts\n#EXTINF:2.0,\n%s-%d.ts\n#EXTINF:2.0,\n%s-%d.ts\n",
					step, k, step, k, step+1, k, step+2)
				out := store.apply(pl, u)
				other := "audio"
				if k == "audio" {
					other = "video"
				}
				if strings.Contains(out, other+"-") {
					t.Errorf("rendition %s contaminated with %s segments:\n%s", k, other, out)
				}
			}
		}()
	}
	wg.Wait()

	// 2. End-to-end streamProxy preflight + first GET + subsequent GETs:
	// the very first GET (served from preflight cache) must already be delayed!
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(hits.Add(1))
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		start := 50 + (n - 1)
		fmt.Fprintf(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:%d\n", start)
		for i := start; i < start+5; i++ {
			fmt.Fprintf(w, "#EXTINF:2.0,\nseg%d.ts\n", i)
		}
	}))
	defer srv.Close()

	proxyURL, release, err := localProxy.registerOptions(t.Context(), srv.URL+"/live/index.m3u8", StreamOptions{
		LiveDelay: 6 * time.Second,
	}, false)
	if err != nil {
		t.Fatalf("registerOptions failed: %v", err)
	}
	defer release()

	// First GET hits preflight cache: upstream returned 50..54 (10s). With 6s delay,
	// seg52, seg53, seg54 (6s) must be held back -> newest visible is seg51 (NOT seg54!).
	resp1, err := http.Get(proxyURL)
	if err != nil {
		t.Fatalf("first GET failed: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	pl1 := string(body1)
	if strings.Contains(pl1, "seg54.ts") || strings.Contains(pl1, "seg53.ts") {
		t.Fatalf("first cached GET bypassed live delay:\n%s", pl1)
	}
	if !strings.Contains(pl1, "#EXT-X-MEDIA-SEQUENCE:50\n") {
		t.Fatalf("first cached GET missing delayed sequence 50:\n%s", pl1)
	}

	// Second GET fetches upstream 51..55 -> delayed edge advances monotonically to seg52.
	resp2, err := http.Get(proxyURL)
	if err != nil {
		t.Fatalf("second GET failed: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	pl2 := string(body2)
	if strings.Contains(pl2, "seg55.ts") || strings.Contains(pl2, "seg54.ts") {
		t.Fatalf("second GET leaked live edge:\n%s", pl2)
	}
}
