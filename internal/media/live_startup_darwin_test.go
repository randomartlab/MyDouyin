//go:build darwin && !ios

package media

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
)

// TestLiveFLVStartupLatency verifies that a macOS live FLV stream with a CDN
// GOP cache serves its first playlist and reaches AVPlayer WaitReady promptly
// without stalling on initial playback (#419).
func TestLiveFLVStartupLatency(t *testing.T) {
	t.Parallel()
	file := readFLVFixture(t, "avc_aac.flv")
	for _, tc := range []struct {
		name  string
		burst int64
	}{
		{"gop2000", 2000},
		{"gop2500", 2500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(cdnFLV(file, flvConn{0, 8000, tc.burst}))
			defer srv.Close()

			opened := time.Now()
			live, err := OpenNativeWithOptions(t.Context(), srv.URL+"/live/room.flv", StreamOptions{}, false)
			if err != nil {
				t.Fatalf("OpenNativeWithOptions: %v", err)
			}
			defer live.Close()

			w, h, err := live.WaitReady()
			readyAfter := time.Since(opened)
			if err != nil {
				t.Fatalf("WaitReady failed after %v: %v", readyAfter, err)
			}
			if w <= 0 || h <= 0 {
				t.Fatalf("WaitReady returned %dx%d", w, h)
			}

			// Let AVPlayer play for 3 s past ready to confirm zero stalls on the first reload.
			var stalls int
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				time.Sleep(100 * time.Millisecond)
				var failed error
				func() {
					defer autorelease()()
					live.mu.Lock()
					defer live.mu.Unlock()
					if objc.Send[int](live.item, sel("status")) == 2 {
						failed = itemError(live.item)
					}
				}()
				if failed != nil {
					t.Fatalf("playback failed after ready: %v", failed)
				}
			}
			func() {
				defer autorelease()()
				live.mu.Lock()
				defer live.mu.Unlock()
				if al := live.item.Send(sel("accessLog")); al != 0 {
					evs := al.Send(sel("events"))
					for i := range objc.Send[int](evs, sel("count")) {
						stalls += objc.Send[int](evs.Send(sel("objectAtIndex:"), i), sel("numberOfStalls"))
					}
				}
			}()

			t.Logf("macOS live FLV (%s) WaitReady=%v (%dx%d), stalls=%d", tc.name, readyAfter.Round(time.Millisecond), w, h, stalls)
			if stalls > 0 {
				t.Errorf("AVPlayer stalled %d time(s) during initial 3s playback", stalls)
			}
			if readyAfter > 1200*time.Millisecond {
				t.Errorf("WaitReady took %v, want <= 1.2s when CDN sends %dms GOP cache", readyAfter.Round(time.Millisecond), tc.burst)
			}
		})
	}
}

func TestDarwinDisguisedImageURLAndQueryM3U8UseLoopbackProxy(t *testing.T) {
	t.Parallel()
	if !urlNeedsDarwinProxy("https://p6-volc-community-sign.byteimg.com/tos-cn-i-tlddhu82om/32c8d.jpg~tplv-tlddhu82om-image.image?rk3s=1", true) {
		t.Fatal("expected disguised .image VOD URL to require loopback proxy on macOS")
	}
	if !urlNeedsDarwinProxy("https://110.42.52.12/doapi/m3u8/U0NEMuLlKq?auth_key=1792733408151693775.m3u8", true) {
		t.Fatal("expected query-param .m3u8 VOD URL to require loopback proxy on macOS")
	}
	if urlNeedsDarwinProxy("https://cdn.example.com/video/episode1.mp4", true) {
		t.Fatal("clean .mp4 VOD URL without options should still allow direct AVFoundation open")
	}
}

func TestDarwinExtensionlessVODUsesLoopbackProxy(t *testing.T) {
	t.Parallel()
	for _, u := range []string{
		"https://www.douyin.com/aweme/v1/play/?video_id=v0d00fg10000&line=0",
		"https://v11-weba.douyinvod.com/4ce45dd11464ea45c317f84321d2e056/6b195159/video/tos/cn/tos-cn-ve-15/o8qeNL0Z",
	} {
		if !urlNeedsDarwinProxy(u, true) {
			t.Fatalf("urlNeedsDarwinProxy(%q, true) = false, want true", u)
		}
		if !streamNeedsDarwinProxy(u, StreamOptions{}, true) {
			t.Fatalf("streamNeedsDarwinProxy(%q, {}, true) = false, want true", u)
		}
	}
	if streamNeedsDarwinProxy("https://cdn.example.com/video/episode1.mp4", StreamOptions{}, true) {
		t.Fatal("streamNeedsDarwinProxy(clean .mp4) = true, want false")
	}
}
