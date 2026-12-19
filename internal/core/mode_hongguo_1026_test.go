package core

import (
	"testing"
	"time"

	"douyin/internal/hg"
)

// #1026: on the phone, an episode picked from the list (the request names
// it) behind history is the one way back, and stays back; a card or the
// feed opening an earlier episode is not, so sync moves it on again.
func TestHongguoPickedEarlierEpisodeIsTheOneRewind(t *testing.T) {
	cdn := fakeCDN(t)
	swap(t, &newHGService, func(hg.Config) (hg.Service, error) { return &fakeHG{cdn: cdn.URL}, nil })
	c := startCore(t, Config{})
	adapter, err := c.mode(ModeHongguo)
	if err != nil {
		t.Fatal(err)
	}
	h := adapter.(*hongguoMode)

	call(t, c, "POST", "/api/v1/play/progress", ProgressReport{Source: ModeHongguo, ID: "s1", EpisodeIndex: 1, PositionSec: 42, DurationSec: 95}, nil)
	reached, _ := h.hist.Get("s1")

	playAndFetch(t, c, PlayRequest{Source: ModeHongguo, ID: "s1", EpisodeIndex: 0})
	if e, _ := h.hist.Get("s1"); e.EpisodeIndex != 2 || !e.RewoundAt.IsZero() {
		t.Fatalf("a card opening ep 1 = ep %d rewound %v, want ep 2 and no rewind", e.EpisodeIndex, e.RewoundAt)
	}

	playAndFetch(t, c, PlayRequest{Source: ModeHongguo, ID: "s1", EpisodeIndex: 0, EpisodeID: "e1"})
	e, _ := h.hist.Get("s1")
	if e.EpisodeIndex != 1 || e.RewoundAt.IsZero() {
		t.Fatalf("picking ep 1 = ep %d rewound %v, want ep 1 rewound", e.EpisodeIndex, e.RewoundAt)
	}
	h.hist.MergeCloudHistory([]hg.CloudProgress{{Series: hg.Series{ID: "s1"}, EpisodeID: "e2", EpisodeIndex: 2, Position: 42 * time.Second, UpdatedAt: reached.UpdatedAt}})
	if e, _ := h.hist.Get("s1"); e.EpisodeIndex != 1 {
		t.Fatalf("the account's ep 2 from before the pick undid it: ep %d", e.EpisodeIndex)
	}
	items, err := h.Recent(t.Context())
	if err != nil || len(items) != 1 || items[0].Episode != 1 || items[0].RewoundAt.IsZero() {
		t.Fatalf("Recent = %+v, %v; want ep 1 carrying its rewind", items, err)
	}
}
