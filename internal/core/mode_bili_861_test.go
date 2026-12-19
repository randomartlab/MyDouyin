package core

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/media"
)

// fakeBiliShots is fakeBili with B站's videoshot (#861).
type fakeBiliShots struct {
	fakeBili
	calls []string
}

func (f *fakeBiliShots) VideoShot(_ context.Context, bvid string, cid int64) (*media.Frames, error) {
	f.calls = append(f.calls, bvid)
	if cid != 12 {
		return nil, nil
	}
	return media.VideoshotFrames([]string{"https://i0.hdslb.com/bfs/videoshot/12-0.jpg", "https://i0.hdslb.com/bfs/videoshot/12-1.jpg"},
		10, 10, 160, 90, []int64{0, 0, 4, 8}), nil
}

func TestBiliSeekPreview861(t *testing.T) {
	cdn := fakeCDN(t)
	fake := &fakeBiliShots{fakeBili: fakeBili{cdn: cdn.URL}}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fake })
	c := startCore(t, Config{})

	s, _ := playAndFetch(t, c, PlayRequest{Source: ModeBili, ID: fakeBV, EpisodeIndex: 1})
	if s.SeekPreviewEndpoint != "/api/v1/seek-preview?ep=1&id="+fakeBV+"&source=bili" {
		t.Fatalf("seekPreviewEndpoint = %q", s.SeekPreviewEndpoint)
	}
	var p SeekPreview
	if code := call(t, c, "GET", s.SeekPreviewEndpoint, nil, &p); code != http.StatusOK {
		t.Fatalf("seek-preview: HTTP %d", code)
	}
	if p.Count != 3 || p.Cols != 10 || p.Rows != 10 || p.Width != 160 || p.Height != 90 || len(p.Sheets) != 2 {
		t.Fatalf("preview = %+v", p)
	}
	if want := []int64{0, 4000, 8000}; len(p.TimesMs) != 3 || p.TimesMs[1] != want[1] || p.TimesMs[2] != want[2] {
		t.Fatalf("timesMs = %v", p.TimesMs)
	}
	if !strings.Contains(p.Sheets[0], "/api/v1/image?") || !strings.Contains(p.Sheets[0], "source=bili") {
		t.Fatalf("sheet not proxied: %q", p.Sheets[0])
	}
	call(t, c, "GET", s.SeekPreviewEndpoint, nil, &p)
	if len(fake.calls) != 1 {
		t.Fatalf("videoshot fetched %d times, want once (cached)", len(fake.calls))
	}

	// A part without frames answers an empty preview, not an error.
	var none SeekPreview
	if code := call(t, c, "GET", "/api/v1/seek-preview?source=bili&id="+fakeBV+"&ep=0", nil, &none); code != http.StatusOK || none.Count != 0 || none.Sheets == nil {
		t.Fatalf("no frames: HTTP %d %+v", code, none)
	}
}

func TestSeekPreviewOfInterval861(t *testing.T) {
	f := &media.Frames{URLs: []string{"a"}, N: 4, Cols: 2, Rows: 2, W: 10, H: 20, Interval: 2500 * time.Millisecond}
	p := seekPreviewOf(f, func(u string) string { return "p:" + u })
	if p.IntervalMs != 2500 || p.TimesMs != nil || p.Sheets[0] != "p:a" || p.Count != 4 {
		t.Fatalf("preview = %+v", p)
	}
	if seekPreviewOf(nil, nil) != nil {
		t.Fatal("nil frames should give nil")
	}
}
