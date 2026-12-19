package app

import (
	"slices"
	"testing"

	"douyin/internal/dy"
)

// #888: 原画 of an anchor who pushes HEVC is, on the web, Douyin's H.264
// re-encode of the push, which smears as the picture moves. Where HEVC
// decodes, choosing 原画 plays the push itself, its re-encode and that's HLS
// right behind it should the push not play; elsewhere nothing changes.
func TestLiveOriginalPlaysBeforeTheReencode(t *testing.T) {
	orig := liveOriginalPlays
	t.Cleanup(func() { liveOriginalPlays = orig })
	v := dy.Video{Live: &dy.Live{
		HLS:            "https://hls.test/stream-1_sd/index.m3u8",
		DefaultQuality: "高清",
		Streams: []dy.LiveStream{
			{Name: "原画", SDKKey: "origin", H264: true, Codec: "h264",
				FLV: "https://flv.test/stream-1_or4.flv?sign=a", URL: "https://hls.test/stream-1_or4/index.m3u8",
				OriginalFLV: "https://flv.test/stream-1.flv?sign=a"},
			{Name: "超清", SDKKey: "hd", H264: true, Codec: "h264", FLV: "https://flv.test/stream-1_hd.flv", URL: "https://hls.test/stream-1_hd/index.m3u8"},
			{Name: "高清", SDKKey: "sd", H264: true, Codec: "h264", FLV: "https://flv.test/stream-1_sd.flv", URL: "https://hls.test/stream-1_sd/index.m3u8"},
		},
	}}

	liveOriginalPlays = func() bool { return true }
	got := liveCandidates(v, "原画", true)
	want := []string{"https://flv.test/stream-1.flv?sign=a", "https://flv.test/stream-1_or4.flv?sign=a", "https://hls.test/stream-1_or4/index.m3u8"}
	if len(got) < 3 || !slices.Equal(got[:3], want) {
		t.Fatalf("HEVC decodes: 原画 plays %v first, want the push then its re-encode %v", got, want)
	}
	if !slices.Contains(liveCandidates(v, "最高画质", true), want[0]) {
		t.Fatal("最高画质 should reach the push too")
	}
	if slices.Contains(liveCandidates(v, "超清", true), want[0]) {
		t.Fatal("超清 is no push: it must not play the push")
	}

	liveOriginalPlays = func() bool { return false }
	if got := liveCandidates(v, "原画", true); slices.Contains(got, want[0]) || got[0] != want[1] {
		t.Fatalf("HEVC does not decode: 原画 should play the H.264 re-encode as before, got %v", got)
	}
}
