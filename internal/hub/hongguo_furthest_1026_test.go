package hub

import (
	"testing"
	"time"
)

// #1026: the phone's ep 90 arriving by sync stays over the desktop's newer
// ep 60, in the log and in the merged 继续观看 list, in either order.
func TestHongguoSyncKeepsTheFurtherRecord(t *testing.T) {
	desktop := Item{Source: Hongguo, ID: "s", Title: "剧", Episode: 60, Progress: 5 * time.Second, WatchedAt: at(2)}
	phone := Item{Source: Hongguo, ID: "s", Cover: "c", Episode: 90, Progress: 20 * time.Second, WatchedAt: at(1)}

	l, _ := OpenLog("")
	l.Record(desktop)
	l.RecordBatch([]Item{phone})
	if got := l.Recent(0)[0]; got.Episode != 90 || got.Progress != 20*time.Second || got.Title != "剧" || got.Cover != "c" {
		t.Fatalf("log after the phone's sync = %+v, want ep 90 @ 20s with both sides' metadata", got)
	}

	l2, _ := OpenLog("")
	l2.Record(phone)
	l2.RecordBatch([]Item{desktop})
	if got := l2.Recent(0)[0]; got.Episode != 90 || got.Progress != 20*time.Second {
		t.Fatalf("phone log after the desktop's sync = %+v, want ep 90 @ 20s", got)
	}

	for _, got := range [][]Item{Merge([]Item{desktop}, []Item{phone}), Merge([]Item{phone}, []Item{desktop})} {
		if len(got) != 1 || got[0].Episode != 90 || got[0].Progress != 20*time.Second {
			t.Fatalf("merged = %+v, want ep 90 @ 20s", got)
		}
	}
}

func TestHongguoSyncKeepsTheFurtherPositionInOneEpisode(t *testing.T) {
	early := Item{Source: Hongguo, ID: "s", Episode: 7, Progress: 30 * time.Second, WatchedAt: at(2)}
	late := Item{Source: Hongguo, ID: "s", Episode: 7, Progress: 90 * time.Second, WatchedAt: at(1)}
	l, _ := OpenLog("")
	l.Record(early)
	l.RecordBatch([]Item{late})
	if got := l.Recent(0)[0]; got.Progress != 90*time.Second {
		t.Fatalf("progress = %v, want 90s", got.Progress)
	}
}

// A play here, and a rewind chosen by hand, still go back.
func TestHongguoRewindsStillGoBack(t *testing.T) {
	l, _ := OpenLog("")
	l.Record(Item{Source: Hongguo, ID: "s", Episode: 90, WatchedAt: at(1)})
	l.Record(Item{Source: Hongguo, ID: "s", Episode: 10, WatchedAt: at(2)})
	if got := l.Recent(0)[0]; got.Episode != 10 {
		t.Fatalf("a play here = ep %d, want 10", got.Episode)
	}

	synced := Item{Source: Hongguo, ID: "s", Episode: 90, WatchedAt: at(1)}
	rewound := Item{Source: Hongguo, ID: "s", Episode: 10, WatchedAt: at(3), RewoundAt: at(2)}
	if got := Merge([]Item{synced}, []Item{rewound}); got[0].Episode != 10 {
		t.Fatalf("rewind after the synced record = ep %d, want 10", got[0].Episode)
	}
	if got := Merge([]Item{{Source: Hongguo, ID: "s", Episode: 90, WatchedAt: at(3)}}, []Item{{Source: Hongguo, ID: "s", Episode: 10, WatchedAt: at(4), RewoundAt: at(2)}}); got[0].Episode != 90 {
		t.Fatalf("record made after the rewind = ep %d, want 90", got[0].Episode)
	}
}
