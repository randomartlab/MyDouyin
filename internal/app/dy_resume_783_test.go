package app

import (
	"errors"
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/hub"
)

// A Douyin video opened from 观看历史 goes on where its progress bar says it
// stopped, as do those stepped to from it; one barely started or watched
// through starts over (#783).
func TestHubDouyinHistoryResumesWhereItStopped(t *testing.T) {
	a := newHubApp(t)
	a.hubUI = hubUIState{open: true, items: []hub.Item{
		{Source: hub.Douyin, ID: "1", Duration: 90 * time.Second, Progress: 40 * time.Second},
		{Source: hub.Douyin, ID: "2", Duration: 90 * time.Second, Progress: 88 * time.Second},
		{Source: hub.Douyin, ID: "3", Duration: 90 * time.Second, Progress: time.Second},
	}}
	a.hubOpenShort(a.hubUI.items[0], func(string) (dy.Video, error) { return dy.Video{}, errors.New("offline") })
	drainPost(t, a)
	p := a.cur()
	if len(p.list) != 3 || p.idx != 0 {
		t.Fatalf("page = %d videos at %d", len(p.list), p.idx)
	}
	for i, want := range []time.Duration{40 * time.Second, 0, 0} {
		if got := p.list[i].resume; got != want {
			t.Errorf("video %s resumes at %v, want %v", p.list[i].v.ID, got, want)
		}
	}
}
