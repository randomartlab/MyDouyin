package hg

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/beilunyang/openhongguo/sdk"
)

func TestResolvePlaybackRecoversRejectedDevice(t *testing.T) {
	const episode = "7100000000000704"
	const stream = "https://cdn.example/recovered.mp4"
	model := simpleVideoModelJSON(t, stream)
	var registrations atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "device_register") {
			n := registrations.Add(1)
			fmt.Fprintf(w, `{"device_id_str":"710000000000000%d","install_id_str":"720000000000000%d"}`, n, n)
			return
		}
		q := r.URL.Query()
		if q.Get("device_id") != "7100000000000002" {
			return
		}
		if q.Get("iid") != "7200000000000002" || q.Get("cdid") == "" || r.Header.Get("X-Medusa") == "" || r.Header.Get("X-Khronos") == "" {
			t.Error("retry did not sign with the registered replacement identity")
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-Tt-Token") != "" || r.Header.Get("Authorization") != "" {
			t.Error("retry sent credentials")
		}
		fmt.Fprintf(w, `{"code":0,"data":{"video_model":%s}}`, model)
	}))
	defer srv.Close()
	cfg := Config{ProfileDir: t.TempDir(), Direct: true, PlaybackConfigURL: "-"}
	c := newHermeticPlaybackClient(t, cfg, srv.URL)
	if err := c.ResetDevice(t.Context()); err != nil {
		t.Fatal(err)
	}
	const callers = 4
	results := make(chan error, callers)
	for range callers {
		go func() {
			pb, err := c.ResolvePlayback(t.Context(), episode)
			if err == nil && (pb.EpisodeID != episode || len(pb.Streams) != 1 || pb.Streams[0].URL != stream) {
				err = errors.New("incorrect stream after recovery")
			}
			results <- err
		}()
	}
	for range callers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	reopened := newHermeticPlaybackClient(t, cfg, srv.URL)
	if _, err := reopened.ResolvePlayback(t.Context(), episode); err != nil {
		t.Errorf("reopened profile: %v", err)
	}
	if n := registrations.Load(); n != 2 {
		t.Errorf("got %d registrations, want initial and one shared recovery", n)
	}
}

func TestResolvePlaybackRecoveryGuards(t *testing.T) {
	for _, tc := range []struct {
		name              string
		status            int
		body              string
		wantErr           error
		wantRegistrations int32
	}{
		{"mixed gateway and failure", 502, "", sdk.ErrAnonymousLimited, 1},
		{"nonempty whitespace", 200, " ", sdk.ErrAnonymousLimited, 1},
		{"rate limit", 429, "", sdk.ErrRateLimited, 1},
		{"authentication", 403, "", sdk.ErrAuthenticationRequired, 1},
		{"failed registration", 200, "", sdk.ErrAnonymousLimited, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var registrations atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.Contains(r.URL.Path, "device_register"):
					if registrations.Add(1) > 1 {
						fmt.Fprint(w, `{}`)
						return
					}
					fmt.Fprint(w, `{"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`)
				case r.URL.Path == defaultLegacyPath:
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.body)
				}
			}))
			defer srv.Close()
			c := newHermeticPlaybackClient(t, Config{Direct: true, PlaybackConfigURL: "-"}, srv.URL)
			if err := c.ResetDevice(t.Context()); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				_, err := c.ResolvePlayback(t.Context(), "7100000000000704")
				if !errors.Is(err, tc.wantErr) {
					t.Errorf("ResolvePlayback error = %v, want %v", err, tc.wantErr)
				}
				if tc.status == http.StatusBadGateway {
					if info := ClassifyError(err); info.Kind != ErrKindNetwork || info.CanResetDevice || !info.Retryable {
						t.Errorf("mixed HTTP 502 and empty responses should suggest retrying: %+v", info)
					}
				}
			}
			if n := registrations.Load(); n != tc.wantRegistrations {
				t.Errorf("registrations = %d, want %d", n, tc.wantRegistrations)
			}
		})
	}
}
