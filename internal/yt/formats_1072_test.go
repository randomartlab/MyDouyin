package yt

import (
	"encoding/json"
	"slices"
	"testing"
)

// formats4K is the top of what the watch page gave for dQw4w9WgXcQ on
// 2026-12-19: 2K and 4K as VP9 in WebM and AV1 in MP4, H.264 to 1080p.
const formats4K = `{"adaptiveFormats":[
	{"itag":313,"mimeType":"video/webm; codecs=\"vp9\"","width":3840,"height":2160,"fps":25,"bitrate":18076636},
	{"itag":401,"mimeType":"video/mp4; codecs=\"av01.0.12M.08\"","width":3840,"height":2160,"fps":25,"bitrate":17400774},
	{"itag":271,"mimeType":"video/webm; codecs=\"vp9\"","width":2560,"height":1440,"fps":25,"bitrate":8978328},
	{"itag":400,"mimeType":"video/mp4; codecs=\"av01.0.12M.08\"","width":2560,"height":1440,"fps":25,"bitrate":7755221},
	{"itag":137,"mimeType":"video/mp4; codecs=\"avc1.640028\"","width":1920,"height":1080,"fps":25,"bitrate":4334157},
	{"itag":248,"mimeType":"video/webm; codecs=\"vp9\"","width":1920,"height":1080,"fps":25,"bitrate":1549172},
	{"itag":399,"mimeType":"video/mp4; codecs=\"av01.0.08M.08\"","width":1920,"height":1080,"fps":25,"bitrate":1594543},
	{"itag":136,"mimeType":"video/mp4; codecs=\"avc1.4D401F\"","width":1280,"height":720,"fps":25,"bitrate":1058310},
	{"itag":140,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":130677},
	{"itag":251,"mimeType":"audio/webm; codecs=\"opus\"","bitrate":136544}]}`

func parseFormatsJSON(t *testing.T, raw string) []Format {
	t.Helper()
	var sd map[string]any
	if err := json.Unmarshal([]byte(raw), &sd); err != nil {
		t.Fatal(err)
	}
	return parseFormats(sd)
}

// TestYT4KNeedsAV1 is #1072: 2K and 4K show and play where the system
// decodes AV1, and where it does not, 1080p H.264 plays and the heights
// it lacks are named for the hint. VP9 never plays: it comes in WebM.
func TestYT4KNeedsAV1(t *testing.T) {
	f := parseFormatsJSON(t, formats4K)

	if got, want := AvailableHeights(f, true), []int{2160, 1440, 1080, 720}; !slices.Equal(got, want) {
		t.Fatalf("with AV1: heights %v, want %v", got, want)
	}
	if got, want := AvailableHeights(f, false), []int{1080, 720}; !slices.Equal(got, want) {
		t.Fatalf("without AV1: heights %v, want %v", got, want)
	}
	if got, want := AV1OnlyHeights(f), []int{2160, 1440}; !slices.Equal(got, want) {
		t.Fatalf("AV1OnlyHeights = %v, want %v", got, want)
	}

	for _, tc := range []struct {
		name      string
		want      int
		allowAV1  bool
		preferAVC bool
		itag      int
	}{
		{"4K with AV1", 2160, true, false, 401},
		{"2K with AV1", 1440, true, false, 400},
		{"4K without AV1 falls back to 1080p H.264", 2160, false, true, 137},
		{"auto without AV1", 0, false, true, 137},
		{"1080p prefers H.264 when asked", 1080, true, true, 137},
	} {
		v, a := PickFormatsWithAudio(f, tc.want, "", tc.preferAVC, tc.allowAV1)
		if v == nil || v.Itag != tc.itag {
			t.Errorf("%s: picked %+v, want itag %d", tc.name, v, tc.itag)
		}
		if a == nil || a.Itag != 140 {
			t.Errorf("%s: audio %+v, want AAC 140 (Opus is WebM)", tc.name, a)
		}
	}
	for _, x := range f {
		if x.IsVideo && slices.Contains([]int{313, 271, 248}, x.Itag) && (isCompatibleVideo(x, true) || isCompatibleVideo(x, false)) {
			t.Fatalf("VP9 in WebM taken as playable: %+v", x)
		}
	}
}

func TestYT4K60Label(t *testing.T) {
	f := parseFormatsJSON(t, `{"adaptiveFormats":[
		{"itag":401,"mimeType":"video/mp4; codecs=\"av01.0.13M.08\"","width":3840,"height":2160,"fps":60,"bitrate":25000000},
		{"itag":299,"mimeType":"video/mp4; codecs=\"avc1.64002a\"","width":1920,"height":1080,"fps":60,"bitrate":6000000}]}`)
	v, _ := PickFormatsWithAudio(f, 2160, "", false, true)
	if v == nil || v.Itag != 401 || QualityLabel(v.Res(), v.FPS) != "4K60" {
		t.Fatalf("picked %+v", v)
	}
	v, _ = PickFormatsWithAudio(f, 2160, "", true, false)
	if v == nil || v.Itag != 299 || QualityLabel(v.Res(), v.FPS) != "1080P60" {
		t.Fatalf("without AV1 picked %+v", v)
	}
}
