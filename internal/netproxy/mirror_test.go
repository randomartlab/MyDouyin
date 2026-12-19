package netproxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type fakeRT struct{ got []string }

func (f *fakeRT) RoundTrip(req *http.Request) (*http.Response, error) {
	f.got = append(f.got, req.URL.String())
	if req.URL.Host == releaseHost {
		return nil, errors.New("connection reset by peer")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
}

type funcRT func(*http.Request) (*http.Response, error)

func (f funcRT) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestReleaseMirrorRetriesOnGitHub(t *testing.T) {
	for _, tc := range []struct{ url, want string }{
		{"https://dl.imclawd.tech/mydouyin/update-windows-amd64.json", "https://github.com/margbug01/MyDouyin/releases/latest/download/update-windows-amd64.json"},
		{"https://dl.imclawd.tech/mydouyin/mydouyin-0.2.76-to-0.2.77-windows-amd64.delta", "https://github.com/margbug01/MyDouyin/releases/latest/download/mydouyin-0.2.76-to-0.2.77-windows-amd64.delta"},
		{"https://dl.imclawd.tech/mydouyin/mydouyin-0.3.19-windows-amd64.tar.gz", "https://github.com/margbug01/MyDouyin/releases/latest/download/mydouyin-0.3.19-windows-amd64.tar.gz"},
		{"https://dl.imclawd.tech/mydouyin/tvbox-engine.json", "https://github.com/margbug01/xiugou-tv/releases/latest/download/tvbox-engine.json"},
		{"https://dl.imclawd.tech/mydouyin/SHA256SUMS", "https://github.com/margbug01/MyDouyin/releases/latest/download/SHA256SUMS"},
		{"https://dl.imclawd.tech/mydouyin/mobile-latest.json", "https://github.com/margbug01/MyDouyin/releases/download/mobile-latest/mobile-latest.json"},
		{"https://dl.imclawd.tech/mydouyin/mydouyin-tv-0.4.0-arm64-v8a.apk", "https://github.com/margbug01/MyDouyin/releases/download/mobile-latest/mydouyin-tv-0.4.0-arm64-v8a.apk"},
		{"https://dl.imclawd.tech/mydouyin/mydouyin-tv-api22-0.4.0-armeabi-v7a.apk", "https://github.com/margbug01/MyDouyin/releases/download/mobile-latest/mydouyin-tv-api22-0.4.0-armeabi-v7a.apk"},
		{"https://dl.imclawd.tech/mydouyin/mydouyin-ios-0.4.0-unsigned.ipa", "https://github.com/margbug01/MyDouyin/releases/download/mobile-latest/mydouyin-ios-0.4.0-unsigned.ipa"},
		{"https://dl.imclawd.tech/mydouyin/hg-playback.json", ""},
	} {
		f := &fakeRT{}
		req, _ := http.NewRequest(http.MethodGet, tc.url, nil)
		resp, err := WithReleaseMirror(f).RoundTrip(req)
		if tc.want == "" {
			if err == nil || len(f.got) != 1 {
				t.Errorf("%s: want the original error and no retry, got err=%v requests=%v", tc.url, err, f.got)
			}
			continue
		}
		if err != nil || resp.StatusCode != 200 || len(f.got) != 2 || f.got[1] != tc.want {
			t.Errorf("%s: err=%v requests=%v, want retry on %s", tc.url, err, f.got, tc.want)
		}
	}
}

func TestReleaseMirrorFallsBackWhenPrimaryStallsOrReturnsHTTPError(t *testing.T) {
	const target = "https://dl.imclawd.tech/mydouyin/SHA256SUMS"
	const mirror = "https://github.com/margbug01/MyDouyin/releases/latest/download/SHA256SUMS"

	t.Run("blackholed primary does not starve GitHub mirror under caller deadline", func(t *testing.T) {
		var got []string
		rt := WithReleaseMirror(funcRT(func(req *http.Request) (*http.Response, error) {
			got = append(got, req.URL.String())
			if req.URL.Host == releaseHost {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("sums")), Request: req}, nil
		}))
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		resp, err := rt.RoundTrip(req)
		if err != nil || resp.StatusCode != 200 || len(got) != 2 || got[1] != mirror {
			t.Fatalf("stalled primary: resp=%v err=%v requests=%v, want 200 via %s", resp, err, got, mirror)
		}
		resp.Body.Close()
	})

	t.Run("HTTP 522 from primary falls back to GitHub mirror", func(t *testing.T) {
		var got []string
		rt := WithReleaseMirror(funcRT(func(req *http.Request) (*http.Response, error) {
			got = append(got, req.URL.String())
			if req.URL.Host == releaseHost {
				return &http.Response{StatusCode: 522, Body: io.NopCloser(strings.NewReader("edge timeout")), Request: req}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("sums")), Request: req}, nil
		}))
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		resp, err := rt.RoundTrip(req)
		if err != nil || resp.StatusCode != 200 || len(got) != 2 || got[1] != mirror {
			t.Fatalf("HTTP 522 primary: resp=%v err=%v requests=%v, want 200 via %s", resp, err, got, mirror)
		}
		resp.Body.Close()
	})

	t.Run("primary header timeout does not cancel streaming response body after 200 OK", func(t *testing.T) {
		const apk = "https://dl.imclawd.tech/mydouyin/mydouyin-tv-0.3.1-armeabi-v7a.apk"
		rt := WithReleaseMirror(funcRT(func(req *http.Request) (*http.Response, error) {
			pr, pw := io.Pipe()
			go func() {
				time.Sleep(150 * time.Millisecond)
				if err := req.Context().Err(); err != nil {
					_ = pw.CloseWithError(err)
					return
				}
				_, _ = pw.Write([]byte("apk-bytes"))
				_ = pw.Close()
			}()
			return &http.Response{StatusCode: 200, Body: pr, Request: req}, nil
		}))
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, apk, nil)
		resp, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatalf("RoundTrip error: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || string(body) != "apk-bytes" {
			t.Fatalf("body read after header timeout: body=%q err=%v, want %q", body, err, "apk-bytes")
		}
	})

	t.Run("subsequent release fetches skip dead primary during cooldown", func(t *testing.T) {
		var got []string
		rt := WithReleaseMirror(funcRT(func(req *http.Request) (*http.Response, error) {
			got = append(got, req.URL.String())
			if req.URL.Host == releaseHost {
				return nil, errors.New("connection timed out")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
		}))
		for _, u := range []string{
			"https://dl.imclawd.tech/mydouyin/SHA256SUMS",
			"https://dl.imclawd.tech/mydouyin/update-linux-amd64.json",
		} {
			req, _ := http.NewRequest(http.MethodGet, u, nil)
			resp, err := rt.RoundTrip(req)
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("%s: resp=%v err=%v", u, resp, err)
			}
			resp.Body.Close()
		}
		if len(got) != 3 {
			t.Fatalf("expected cooldown to skip dead primary on follow-up fetch, got %d requests: %v", len(got), got)
		}
	})

	t.Run("mutable release manifests bypass intermediary caches on primary and mirror", func(t *testing.T) {
		var sawHeaders []struct{ url, cc, pragma string }
		rt := WithReleaseMirror(funcRT(func(req *http.Request) (*http.Response, error) {
			sawHeaders = append(sawHeaders, struct{ url, cc, pragma string }{
				url:    req.URL.String(),
				cc:     req.Header.Get("Cache-Control"),
				pragma: req.Header.Get("Pragma"),
			})
			if req.URL.Host == releaseHost && strings.HasSuffix(req.URL.Path, "SHA256SUMS") {
				return nil, errors.New("primary failed")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
		}))
		for _, u := range []string{
			"https://dl.imclawd.tech/mydouyin/update-windows-amd64.json",
			"https://dl.imclawd.tech/mydouyin/mobile-latest.json",
			"https://dl.imclawd.tech/mydouyin/SHA256SUMS",
			"https://dl.imclawd.tech/mydouyin/mobile-latest.json",
			"https://dl.imclawd.tech/mydouyin/mydouyin-0.3.12-windows-amd64.tar.gz",
			"https://dl.imclawd.tech/mydouyin/mydouyin-tv-0.4.0-arm64-v8a.apk",
			"https://dl.imclawd.tech/mydouyin/mydouyin-ios-0.4.0-unsigned.ipa",
		} {
			req, _ := http.NewRequest(http.MethodGet, u, nil)
			resp, err := rt.RoundTrip(req)
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("%s: resp=%v err=%v", u, resp, err)
			}
			resp.Body.Close()
		}
		if len(sawHeaders) != 8 {
			t.Fatalf("expected 8 requests (desktop manifest + primary mobile-latest + primary/mirror sums + mirror mobile-latest + 3 immutable archives), got %+v", sawHeaders)
		}
		for i := range 5 {
			if sawHeaders[i].cc != "no-cache" || sawHeaders[i].pragma != "no-cache" {
				t.Fatalf("manifest request %d missing no-cache headers: %+v", i, sawHeaders[i])
			}
		}
		if sawHeaders[1].url != "https://dl.imclawd.tech/mydouyin/mobile-latest.json" {
			t.Fatalf("mobile-latest.json primary url = %s", sawHeaders[1].url)
		}
		if sawHeaders[4].url != "https://github.com/margbug01/MyDouyin/releases/download/mobile-latest/mobile-latest.json" {
			t.Fatalf("mobile-latest.json mirror url = %s", sawHeaders[4].url)
		}
		for i := 5; i < 8; i++ {
			if sawHeaders[i].cc != "" || sawHeaders[i].pragma != "" {
				t.Fatalf("immutable archive request %d should not force no-cache: %+v", i, sawHeaders[i])
			}
		}
	})
}
