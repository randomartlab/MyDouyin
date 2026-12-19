package hg

import (
	"context"
	"io"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/beilunyang/openhongguo/adapters/filestore"
)

type livePlaybackTransport struct {
	http.RoundTripper
	t     *testing.T
	calls int
}

func (tr *livePlaybackTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	tr.calls++
	resp, err := tr.RoundTripper.RoundTrip(r)
	if err == nil {
		tr.t.Logf("%s HTTP %d length=%d", r.URL.Path, resp.StatusCode, resp.ContentLength)
	}
	return resp, err
}

func TestLiveHongguoPlayback(t *testing.T) {
	if os.Getenv("HG_LIVE_PLAYBACK") != "1" {
		t.Skip("set HG_LIVE_PLAYBACK=1 for live playback verification")
	}
	// Allow three two-minute intervals plus time for API and media requests.
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Minute)
	defer cancel()
	// Pin one route to reproduce failures without recovery, config refresh,
	// or another route masking the result. Check two separate batches.
	route := PlaybackRoute(os.Getenv("HG_LIVE_ROUTE"))
	cfg := DefaultPlaybackConfig()
	if route != "" {
		if cfg.PathFor(route) == "" {
			t.Fatal("invalid HG_LIVE_ROUTE")
		}
		cfg.Routes = []PlaybackRoute{route}
	}
	c, err := New(Config{ProfileDir: t.TempDir(), Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	// A new device can mask a failure on the next episode. Test a copy only.
	var originalDevice string
	if path := os.Getenv("HG_LIVE_PROFILE"); path != "" {
		profile, err := filestore.New(path).Load(ctx)
		if err != nil || profile == nil || profile.DeviceID == "" || profile.InstallID == "" {
			t.Fatal("invalid HG_LIVE_PROFILE")
		}
		if err := c.profiles.Save(ctx, profile); err != nil {
			t.Fatal(err)
		}
		originalDevice = profile.DeviceID
	}
	tr := &livePlaybackTransport{RoundTripper: c.fallbackClient.Transport, t: t}
	c.fallbackClient.Transport = tr
	id := os.Getenv("HG_LIVE_SERIES")
	if id == "" {
		d, err := c.Search(ctx, "总裁", "", SearchShortPlay)
		if err != nil || len(d.Items) == 0 {
			t.Fatalf("search: %v", err)
		}
		for _, s := range d.Items {
			if s.EpisodeCount >= 10 && (s.ContentType == ContentTypeShortPlay || s.ContentType == ContentTypeShortSeries) {
				id = s.ID
				break
			}
		}
		if id == "" {
			id = d.Items[0].ID
		}
	}
	eps, err := c.ListEpisodes(ctx, id)
	if first := os.Getenv("HG_LIVE_EPISODE"); err == nil && first != "" {
		start := slices.IndexFunc(eps, func(ep Episode) bool { return ep.ID == first })
		if start < 0 {
			t.Fatal("HG_LIVE_EPISODE not found in series")
		}
		eps = eps[start:]
	}
	if err != nil || len(eps) < 10 {
		t.Fatalf("series=%s episodes=%d err=%v", id, len(eps), err)
	}
	t.Logf("series=%s episodes=%d type=%d", id, len(eps), eps[0].ContentType)
	dev, err := c.fallbackIdentity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var interval time.Duration
	if delay := os.Getenv("HG_LIVE_INTERVAL"); delay != "" {
		interval, err = time.ParseDuration(delay)
		if err != nil {
			t.Fatal(err)
		}
	}
	eps = eps[:10]
	if route != "" {
		eps = []Episode{eps[0], eps[playbackBatchSize]}
		t.Logf("testing only %s", route)
	}
	success, changes := 0, 0
	for i, ep := range eps {
		if interval > 0 && (i == 1 || i == 5 || i == 9) {
			select {
			case <-time.After(interval):
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		var pb Playback
		if route != "" {
			pb, err = c.resolveLocalPlayback(ctx, ep.ID, ep.ContentType, cfg)
			if isTerminalPlaybackError(err) {
				t.Fatalf("episode %d stopped: %T", ep.Index, err)
			}
		} else {
			pb, err = c.ResolvePlayback(ctx, ep.ID)
		}
		next, e := c.fallbackIdentity(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if (originalDevice != "" && next.DeviceID != originalDevice) || (route != "" && next.DeviceID != dev.DeviceID) {
			t.Fatalf("episode %d required a different device", ep.Index)
		}
		if next.DeviceID != dev.DeviceID {
			changes++
			dev = next
		}
		if err != nil || pb.EpisodeID != ep.ID || !HasDecodableStream(pb) {
			t.Errorf("episode %d failed: %T", ep.Index, err)
			continue
		}
		if os.Getenv("HG_LIVE_MEDIA") == "1" {
			_, urls := SelectStream(pb, "", false)
			if len(urls) == 0 {
				t.Fatalf("episode %d has no playable URL", ep.Index)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, urls[0], nil)
			if err != nil {
				t.Fatal("invalid stream URL")
			}
			req.Header.Set("Range", "bytes=0-1023")
			resp, err := c.MediaClient().Do(req)
			if err != nil {
				t.Errorf("episode %d media request failed: %T", ep.Index, err)
				continue
			}
			n, err := io.CopyN(io.Discard, resp.Body, 1024)
			resp.Body.Close()
			if err != nil || (resp.StatusCode != 200 && resp.StatusCode != 206) {
				t.Errorf("episode %d media HTTP %d bytes=%d", ep.Index, resp.StatusCode, n)
				continue
			}
		}
		success++
		t.Logf("episode %d ok streams=%d", ep.Index, len(pb.Streams))
	}
	t.Logf("success=%d/%d requests=%d device changes=%d", success, len(eps), tr.calls, changes)
}
