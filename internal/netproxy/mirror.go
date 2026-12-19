package netproxy

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// releaseHost and releasePath are where MyDouyin publishes its signed
// release files (Cloudflare R2). Some mainland networks reset or blackhole
// connections to it (#87, #446), so a GET of a known file that stalls, fails,
// or returns an HTTP 4xx/5xx status is tried again on GitHub, where every
// release is published too. Signatures and SHA-256 sums are checked by the
// callers, so the file's origin does not matter.
const (
	releaseHost          = "dl.imclawd.tech"
	releasePath          = "/mydouyin/"
	primaryHeaderTimeout = 5 * time.Second
	primaryCooldown      = time.Minute
)

// releaseMirrors maps a file name prefix to the GitHub repository and release
// tag (empty means releases/latest) that carries the same file. Specific
// mobile prefixes must appear before the generic "mydouyin-" desktop prefix so
// mobile releases (--latest=false) never collide with desktop's releases/latest.
var releaseMirrors = []struct {
	prefix, repo, tag string
	exact             bool
}{
	{"mobile-latest.json", "margbug01/MyDouyin", "mobile-latest", true},
	{"mydouyin-tv-", "margbug01/MyDouyin", "mobile-latest", false},
	{"mydouyin-ios-", "margbug01/MyDouyin", "mobile-latest", false},
	{"companion-latest.json", "margbug01/MyDouyin", "", true},
	{"update-", "margbug01/MyDouyin", "", false},
	{"mydouyin-", "margbug01/MyDouyin", "", false},
	{"SHA256SUMS", "margbug01/MyDouyin", "", false}, // the TV's legacy update check (#304)
	{"tvbox-engine", "margbug01/xiugou-tv", "", false},
}

// WithReleaseMirror wraps rt so a GET of a release file that fails to
// connect is fetched from the GitHub release instead.
func WithReleaseMirror(rt http.RoundTripper) http.RoundTripper {
	return &releaseMirror{rt: rt}
}

type releaseMirror struct {
	rt               http.RoundTripper
	skipPrimaryUntil atomic.Int64
}

func (m *releaseMirror) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.Context().Err() != nil {
		return m.rt.RoundTrip(req)
	}
	alt := githubMirror(req.URL)
	if alt == nil {
		return m.rt.RoundTrip(req)
	}
	noCache := isMutableReleaseManifest(req.URL)
	if time.Now().UnixNano() < m.skipPrimaryUntil.Load() {
		return m.roundTripMirror(req, alt, noCache)
	}
	timeout := primaryHeaderTimeout
	if deadline, ok := req.Context().Deadline(); ok {
		if half := time.Until(deadline) / 2; half > 0 && half < timeout {
			timeout = half
		}
	}
	primaryCtx, cancelPrimary := context.WithCancel(req.Context())
	timer := time.AfterFunc(timeout, cancelPrimary)
	primaryReq := req.Clone(primaryCtx)
	if noCache {
		setNoCacheHeaders(primaryReq)
	}
	resp, err := m.rt.RoundTrip(primaryReq)
	timer.Stop()
	if err == nil && primaryCtx.Err() == nil && resp.StatusCode < http.StatusBadRequest {
		resp.Body = cancelOnCloseBody{ReadCloser: resp.Body, cancel: cancelPrimary}
		return resp, nil
	}
	cancelPrimary()
	if req.Context().Err() != nil {
		return resp, err
	}
	if err != nil || resp.StatusCode >= http.StatusInternalServerError {
		m.skipPrimaryUntil.Store(time.Now().Add(primaryCooldown).UnixNano())
	}
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	return m.roundTripMirror(req, alt, noCache)
}

func (m *releaseMirror) roundTripMirror(req *http.Request, alt *url.URL, noCache bool) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.URL, r.Host = alt, ""
	if noCache {
		setNoCacheHeaders(r)
	}
	return m.rt.RoundTrip(r)
}

func setNoCacheHeaders(req *http.Request) {
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
}

func isMutableReleaseManifest(u *url.URL) bool {
	if u.Host != releaseHost || !strings.HasPrefix(u.Path, releasePath) {
		return false
	}
	name := strings.TrimPrefix(u.Path, releasePath)
	return name == "SHA256SUMS" ||
		name == "mobile-latest.json" || name == "companion-latest.json" ||
		(strings.HasPrefix(name, "update-") && strings.HasSuffix(name, ".json"))
}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func githubMirror(u *url.URL) *url.URL {
	if u.Host != releaseHost || !strings.HasPrefix(u.Path, releasePath) {
		return nil
	}
	name := strings.TrimPrefix(u.Path, releasePath)
	if name == "" || strings.Contains(name, "/") {
		return nil
	}
	for _, m := range releaseMirrors {
		if m.exact {
			if name != m.prefix {
				continue
			}
		} else if !strings.HasPrefix(name, m.prefix) {
			continue
		}
		path := "/" + m.repo + "/releases/latest/download/" + name
		if m.tag != "" {
			path = "/" + m.repo + "/releases/download/" + m.tag + "/" + name
		}
		return &url.URL{Scheme: "https", Host: "github.com", Path: path}
	}
	return nil
}
