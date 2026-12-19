package releasecheck

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}
}

func TestReleaseComparison(t *testing.T) {
	for _, tc := range []struct {
		current, latest string
		newer           bool
	}{
		{"0.3.9", "v0.3.10", true}, {"v1.0.0", "1.0.0", false},
		{"1.0.0", "0.9.9", false}, {"1.0.0-rc.1", "1.0.0", true},
		{"dev", "1.0.0", false}, {"1.0.0", "broken", false},
	} {
		client := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
			return response(200, `{"version":"`+tc.latest+`","notes":" 修复播放 "}`), nil
		})}
		got := fetch(client, "https://example.org", tc.current)
		if got.Current != tc.current || got.Newer != tc.newer || (got.Notes == "修复播放") != tc.newer {
			t.Errorf("%+v returned %+v", tc, got)
		}
	}
}

func TestMirrorCacheAndRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original := http.DefaultTransport
		defer func() { http.DefaultTransport = original }()
		calls := 0
		http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Header.Get("Cache-Control") != "no-cache" {
				t.Error("missing cache bypass")
			}
			switch r.URL.String() {
			case "https://dl.imclawd.tech/mydouyin/companion-latest.json":
				return response(404, ""), nil
			case "https://github.com/margbug01/MyDouyin/releases/latest/download/companion-latest.json":
				if calls == 2 {
					return response(200, `{"version":"1.2.3","packages":{}}`), nil
				}
				<-r.Context().Done()
				return nil, r.Context().Err()
			default:
				t.Fatalf("unexpected URL %s", r.URL)
				return nil, nil
			}
		})
		h := New("1.0.0", "companion-latest.json")
		check := func(path, latest string, want int) {
			t.Helper()
			w := httptest.NewRecorder()
			h(w, httptest.NewRequest("GET", path, nil))
			var got result
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || calls != want || got.Current != "1.0.0" || got.Latest != latest || got.Newer != (latest != "") {
				t.Fatalf("%s: calls=%d, body=%s", path, calls, w.Body)
			}
		}
		check("/", "1.2.3", 2)
		check("/", "1.2.3", 2)
		start := time.Now()
		check("/?force=1", "", 4)
		if time.Since(start) > 5*time.Second {
			t.Fatal("offline check exceeded deadline")
		}
		check("/", "", 4)
		time.Sleep(16 * time.Minute)
		check("/", "", 6)
	})
}
