package app

import (
	"context"
	"testing"
	"time"

	"douyin/internal/hg"
)

// Typing in the search bar leaves the drama playing; submitting the search
// opens the results with nothing playing behind them (#899).
func TestHGSearchSubmitStopsPlaybackTypingDoesNot(t *testing.T) {
	const duration = 2 * time.Minute
	eps := []hg.Episode{{ID: "s899-1", Index: 1, Duration: duration}, {ID: "s899-2", Index: 2, Duration: duration}}
	series := hg.Series{ID: "s899", Title: "搜索暂停短剧", EpisodeCount: 2}
	for _, feed := range []bool{false, true} {
		t.Run(onOff(feed, "feed", "player"), func(t *testing.T) {
			svc := &playerStubHGService{resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
				return hg.Playback{EpisodeID: epID, Duration: duration,
					Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4"}}}, nil
			}}
			svc.episodesFn = func(context.Context, string) ([]hg.Episode, error) { return eps, nil }
			a, tt, opened, mu := newHGPlayerTestEnv(t, svc, duration)
			a.switchMode(modeHongguo)
			if feed {
				a.hg.feed, a.hg.feedIdx = []hg.Series{series}, 0
				a.hgSelectRoot(hgRootFeed)
			} else {
				a.hgOpenPlayer(series, eps, 0)
			}
			tt.Frame()
			playing := func() bool {
				mu.Lock()
				defer mu.Unlock()
				for _, o := range *opened {
					if o.player.Playing() {
						return true
					}
				}
				return false
			}
			waitUntil(t, a, tt, "drama playing", playing)

			a.query = "龙王"
			a.hgSuggest()
			tt.Frame()
			if !playing() {
				t.Fatal("typing a search paused the drama")
			}

			a.hgSearch(a.query)
			tt.Frame()
			if top := a.hg.top(); top == nil || top.kind != hgPageSearch {
				t.Fatalf("search results not shown: top=%+v", top)
			}
			if playing() {
				t.Fatal("drama kept playing behind the search results")
			}

			a.hgPop()
			tt.Frame()
			if feed {
				waitUntil(t, a, tt, "刷剧 again on the drama", func() bool {
					return a.hg.player != nil && a.hg.player.series.ID == series.ID && playing()
				})
			} else if a.hg.top() != nil || playing() {
				t.Fatalf("Back from results: top=%+v playing=%v", a.hg.top(), playing())
			}
		})
	}
}
