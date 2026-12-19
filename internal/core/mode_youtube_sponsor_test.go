package core

import (
	"context"
	"slices"
	"testing"
	"time"

	"douyin/internal/yt"
)

// fakeYTSponsor answers SponsorBlock as *yt.Client does, after delay.
type fakeYTSponsor struct {
	*fakeYT
	delay time.Duration
}

func (f *fakeYTSponsor) SkipSegments(ctx context.Context, id string) ([]yt.Segment, error) {
	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return []yt.Segment{{UUID: "u1", Category: "sponsor", Action: "skip", Start: 30 * time.Second, End: 61500 * time.Millisecond}}, nil
}

func TestYouTubePlayCarriesSkipSegments(t *testing.T) {
	m := &ytMode{svc: &fakeYTSponsor{fakeYT: &fakeYT{}}}
	want := []SkipSegment{{ID: "u1", Category: "sponsor", Action: "skip", StartSec: 30, EndSec: 61.5}}
	if got := m.skipSegments("dQw4w9WgXcQ")(); !slices.Equal(got, want) {
		t.Fatalf("segments = %+v, want %+v", got, want)
	}

	// SponsorBlock never holds playback back past ytSegmentsWait.
	swap(t, &ytSegmentsWait, 20*time.Millisecond)
	m.svc = &fakeYTSponsor{fakeYT: &fakeYT{}, delay: time.Second}
	start := time.Now()
	if got := m.skipSegments("dQw4w9WgXcQ")(); got != nil || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("a slow SponsorBlock gave %+v after %v", got, time.Since(start))
	}

	// A YouTube without SponsorBlock (the desktop's fakes) asks nothing.
	m.svc = &fakeYT{}
	if got := m.skipSegments("dQw4w9WgXcQ")(); got != nil {
		t.Fatalf("no SponsorBlock gave %+v", got)
	}
}
