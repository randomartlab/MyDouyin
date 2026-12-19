package core

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

// trustImageHosts lets a test fetch covers from its httptest servers, which
// listen on loopback, and from names no DNS knows.
func trustImageHosts(t *testing.T) {
	t.Helper()
	swap(t, &imageAddrOK, func(netip.Addr, bool) bool { return true })
	swap(t, &imageLookup, func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	})
}

// fakeImageDNS answers each lookup with the next entry of answers, the last
// one repeating.
func fakeImageDNS(t *testing.T, answers ...string) {
	t.Helper()
	var n atomic.Int32
	swap(t, &imageLookup, func(context.Context, string, string) ([]netip.Addr, error) {
		i := min(int(n.Add(1))-1, len(answers)-1)
		var out []netip.Addr
		for _, a := range strings.Split(answers[i], ",") {
			out = append(out, netip.MustParseAddr(a))
		}
		return out, nil
	})
}

// countingCDN is a cover server that counts the requests it receives.
func countingCDN(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if h != nil {
			h(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "\x89PNG\r\n\x1a\nsecret")
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func imageStatus(t *testing.T, c *Core, m Mode, target string) (int, string) {
	t.Helper()
	resp, body := coverBytes(t, c, c.env.ImageURL(m, target), "")
	return resp.StatusCode, string(body)
}

func wantImageBlocked(t *testing.T, c *Core, m Mode, target string) {
	t.Helper()
	code, body := imageStatus(t, c, m, target)
	if code != http.StatusBadRequest || !strings.Contains(body, errImageBlocked.Message) {
		t.Fatalf("%s %s: %d %s, want 400 %q", m, target, code, body, errImageBlocked.Message)
	}
}

func TestImageRefusesLocalAndPrivateTargets(t *testing.T) {
	c := startCore(t, Config{})
	srv, hits := countingCDN(t, nil)
	port := srv.URL[strings.LastIndexByte(srv.URL, ':'):]
	for _, target := range []string{
		srv.URL + "/loopback",
		"http://localhost" + port + "/",
		"http://10.0.0.1/", "http://172.16.0.1/", "http://192.168.1.1/",
		"http://100.64.0.1/",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://0.0.0.0" + port + "/",
		"http://[::1]" + port + "/",
		"http://[fc00::1]/", "http://[fd00:ec2::254]/", "http://[fe80::1]/",
		"http://[::ffff:127.0.0.1]" + port + "/",
	} {
		for _, m := range []Mode{"", ModeDouyin, ModeYouTube, ModeBili, ModeLive} {
			wantImageBlocked(t, c, m, target)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("a local target was fetched %d times", hits.Load())
	}
}

func TestImageRefusesNamesResolvingToPrivateAddresses(t *testing.T) {
	c := startCore(t, Config{})
	srv, hits := countingCDN(t, nil)
	port := srv.URL[strings.LastIndexByte(srv.URL, ':'):]
	for _, answer := range []string{"127.0.0.1", "192.168.1.20", "8.8.8.8,10.1.2.3", "fc00::7", "169.254.169.254"} {
		fakeImageDNS(t, answer)
		wantImageBlocked(t, c, ModeDouyin, "http://covers.example"+port+"/a.jpg")
	}
	if hits.Load() != 0 {
		t.Fatalf("fetched %d times", hits.Load())
	}
}

// The dial resolves again and connects only to what that lookup checked, so a
// name that turns private after the first check is still refused.
func TestImageDialPinsCheckedAddresses(t *testing.T) {
	c := startCore(t, Config{})
	srv, hits := countingCDN(t, nil)
	port := srv.URL[strings.LastIndexByte(srv.URL, ':'):]
	swap(t, &imageAddrOK, func(a netip.Addr, lan bool) bool {
		return a == netip.MustParseAddr("203.0.113.7") || !a.IsLoopback() && !a.IsPrivate()
	})
	fakeImageDNS(t, "203.0.113.7", "127.0.0.1")
	wantImageBlocked(t, c, ModeDouyin, "http://rebind.example"+port+"/a.jpg")
	if hits.Load() != 0 {
		t.Fatalf("rebound name was fetched %d times", hits.Load())
	}
}

func TestImageRedirectsAreCheckedPerHop(t *testing.T) {
	swap(t, &constructors, maps.Clone(constructors))
	constructors[ModeYouTube] = func(*env) (adapter, error) { return base{}, nil }
	t.Cleanup(func() {
		_ = imageProxy.Set("")
		closeIdleImageConnections()
	})
	c := startCore(t, Config{})
	internal, internalHits := countingCDN(t, nil)
	internalHost := strings.TrimPrefix(internal.URL, "http://")
	// Only the "public" CDN name is let through; internal.example and every
	// literal private address keep the production policy.
	public := netip.MustParseAddr("127.0.0.1")
	swap(t, &imageAddrOK, func(a netip.Addr, lan bool) bool { return a == public })
	swap(t, &imageLookup, func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host == "cdn.example" {
			return []netip.Addr{public}, nil
		}
		return []netip.Addr{netip.MustParseAddr("10.9.8.7")}, nil
	})
	var hops atomic.Int32
	origin, _ := countingCDN(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal":
			http.Redirect(w, r, "http://internal.example:"+internal.URL[strings.LastIndexByte(internal.URL, ':')+1:]+"/", http.StatusFound)
		case "/literal":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		case "/scheme":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		case "/loop":
			hops.Add(1)
			http.Redirect(w, r, "/loop", http.StatusFound)
		}
	})
	originPort := origin.URL[strings.LastIndexByte(origin.URL, ':'):]
	for _, path := range []string{"/internal", "/literal", "/scheme"} {
		code, body := imageStatus(t, c, ModeDouyin, "http://cdn.example"+originPort+path)
		if code != http.StatusBadRequest {
			t.Fatalf("redirect %s: %d %s, want 400", path, code, body)
		}
	}
	code, _ := imageStatus(t, c, ModeDouyin, "http://cdn.example"+originPort+"/loop")
	if code != http.StatusBadRequest || hops.Load() != maxImageRedirects {
		t.Fatalf("redirect loop: %d after %d hops, want 400 after %d", code, hops.Load(), maxImageRedirects)
	}

	// The proxied client cannot pin the proxy's lookup, so it checks each hop.
	proxy, _ := countingCDN(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == internalHost {
			_, _ = io.WriteString(w, "secret")
			return
		}
		http.Redirect(w, r, "http://"+internalHost+"/", http.StatusFound)
	})
	var st Settings
	if code := call(t, c, http.MethodPut, "/api/v1/settings", map[string]any{"proxyUrl": proxy.URL}, &st); code != http.StatusOK {
		t.Fatalf("PUT settings proxyUrl: %d", code)
	}
	fakeImageDNS(t, "198.51.100.4")
	swap(t, &imageAddrOK, func(a netip.Addr, lan bool) bool { return a == netip.MustParseAddr("198.51.100.4") })
	if code, body := imageStatus(t, c, ModeYouTube, "http://yt.example/cover.jpg"); code != http.StatusBadRequest {
		t.Fatalf("proxied redirect to loopback: %d %s, want 400", code, body)
	}
	if internalHits.Load() != 0 {
		t.Fatalf("internal target fetched %d times", internalHits.Load())
	}
}

// TVBox reaches its local engine and NAS libraries on the LAN, but never the
// cloud metadata service.
func TestTVBoxCoversReachLANButNotMetadata(t *testing.T) {
	c := startCore(t, Config{})
	srv, hits := countingCDN(t, nil)
	if code, body := imageStatus(t, c, ModeTVBox, srv.URL+"/openlist-thumb.png"); code != http.StatusOK || hits.Load() != 1 {
		t.Fatalf("LAN TVBox cover: %d %s, hits=%d", code, body, hits.Load())
	}
	for _, target := range []string{"http://169.254.169.254/latest/meta-data/", "http://[fd00:ec2::254]/", "http://0.0.0.0/"} {
		wantImageBlocked(t, c, ModeTVBox, target)
	}
	fakeImageDNS(t, "169.254.169.254")
	wantImageBlocked(t, c, ModeTVBox, "http://metadata.example/")
}
