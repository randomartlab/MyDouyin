package yt

import (
	"encoding/json"
	"testing"
)

func TestVideoWatchedPercent(t *testing.T) {
	var doc any
	if err := json.Unmarshal([]byte(`[
		{"videoRenderer":{"videoId":"M7lc1UVf-VE","title":"Legacy","lengthText":{"simpleText":"1:40"},"thumbnailOverlays":[
			{"thumbnailOverlayResumePlaybackRenderer":{"percentDurationWatched":32}}]}},
		{"gridVideoRenderer":{"videoId":"dQw4w9WgXcQ","title":"Grid","thumbnailOverlays":[
			{"thumbnailOverlayResumePlaybackRenderer":{"percentDurationWatched":"100"}},
			{"thumbnailOverlayTimeStatusRenderer":{"text":{"simpleText":"2:05"}}}]}},
		{"lockupViewModel":{"contentType":"LOCKUP_CONTENT_TYPE_VIDEO","contentId":"LXb3EKWsInQ","metadata":{"lockupMetadataViewModel":{"title":{"content":"Lockup"}}},
			"contentImage":{"thumbnailViewModel":{"overlays":[{"thumbnailBottomOverlayViewModel":{
				"badges":[{"thumbnailBadgeViewModel":{"text":"1:02:03"}}],
				"progressBar":{"thumbnailOverlayProgressBarViewModel":{"startPercent":45}}}}]}}}},
		{"tileRenderer":{"contentType":"TILE_CONTENT_TYPE_VIDEO","contentId":"abcdefghijk","metadata":{"tileMetadataRenderer":{"title":"TV"}},
			"header":{"tileHeaderRenderer":{"thumbnailOverlays":[{"thumbnailOverlayTimeStatusRenderer":{"text":"3:00"}},
				{"thumbnailOverlayResumePlaybackRenderer":{"percentDurationWatched":72}}]}}}},
		{"videoRenderer":{"videoId":"aaaaaaaaaaa","title":"Negative","thumbnailOverlays":[{"thumbnailOverlayResumePlaybackRenderer":{"percentDurationWatched":-1}}]}},
		{"lockupViewModel":{"contentId":"bbbbbbbbbbb","metadata":{"lockupMetadataViewModel":{"title":"Overflow"}},"contentImage":{"thumbnailViewModel":{"overlays":[{"thumbnailOverlayProgressBarViewModel":{"startPercent":100.5}}]}}}},
		{"videoRenderer":{"videoId":"ccccccccccc","title":"Malformed","thumbnailOverlays":[{"thumbnailOverlayResumePlaybackRenderer":{"percentDurationWatched":"45%"}}]}}
	]`), &doc); err != nil {
		t.Fatal(err)
	}
	items, _ := collectVideosAndContinuation(doc)
	want := []struct{ percent, duration int }{{32, 100}, {100, 125}, {45, 3723}, {72, 180}, {}, {}, {}}
	if len(items) != len(want) {
		t.Fatalf("items = %+v", items)
	}
	for i, v := range items {
		if v.WatchedPercent != want[i].percent || v.DurationSec != want[i].duration {
			t.Errorf("%s: %d%% of %ds, want %+v", v.Title, v.WatchedPercent, v.DurationSec, want[i])
		}
	}
}
