package app

import (
	"context"
	"testing"
	"time"

	"douyin/internal/bili"
)

// #784: the play page shows 「N 人正在看」 under the title and in 详情. A part
// asks once as it shows, then every biliOnlineEvery while it plays and not
// while paused; another part asks at once without the old number, and
// leaving the video drops the ask in flight. A Bangumi episode asks by its
// own bvid and cid.
func TestBiliOnlineViewers(t *testing.T) {
	t.Parallel()
	type ask struct {
		bvid string
		cid  int64
	}
	asks, dropped := make(chan ask, 16), make(chan struct{}, 1)
	svc := &stubBiliService{
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			return bili.VideoDetail{
				Video: bili.Video{AID: 1, BVID: bvid, CID: 11, Title: "在看测试", Stat: bili.Stat{View: 1234}},
				Pages: []bili.Page{{CID: 11, Index: 1, Part: "P1"}, {CID: 12, Index: 2, Part: "P2"}},
			}, nil
		},
		onlineFn: func(ctx context.Context, bvid string, cid int64) (string, error) {
			asks <- ask{bvid, cid}
			if cid == 12 { // answers only as it is dropped
				<-ctx.Done()
				dropped <- struct{}{}
				return "", ctx.Err()
			}
			return "38", nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	clock := time.Unix(1_800_000_000, 0)
	a.now = func() time.Time { return clock }
	a.switchMode(modeBili)
	asked := func(want ask) {
		t.Helper()
		select {
		case got := <-asks:
			if got != want {
				t.Fatalf("asked %v, want %v", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("never asked %v", want)
		}
	}
	notAsked := func(when string) {
		t.Helper()
		select {
		case got := <-asks:
			t.Fatalf("%s: asked %v", when, got)
		default:
		}
	}

	a.biliOpenVideo(bili.Video{AID: 1, BVID: "BV1online001", CID: 11, Title: "在看测试"})
	waitUntil(t, a, tt, "正在看", func() bool { return tt.HasText("38 人正在看") })
	asked(ask{"BV1online001", 11})
	bp := a.bili.player
	waitUntil(t, a, tt, "the ask answered", func() bool { return bp.online.cancel == nil })

	tt.SetSize(1920, 1080)
	for _, label := range []string{"沉浸布局", "详情"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		tt.Frame()
	}
	if !tt.HasText("38 人正在看") {
		t.Fatalf("详情 has no 正在看: %q", tt.Texts())
	}
	notAsked("drawn again")

	clock = clock.Add(biliOnlineEvery)
	tt.Frame()
	asked(ask{"BV1online001", 11})
	waitUntil(t, a, tt, "the second ask answered", func() bool { return bp.online.cancel == nil })

	a.biliTogglePlay()
	clock = clock.Add(3 * biliOnlineEvery)
	tt.Frame()
	notAsked("paused")
	a.biliTogglePlay()
	tt.Frame()
	asked(ask{"BV1online001", 11})
	waitUntil(t, a, tt, "the ask after playing on answered", func() bool { return bp.online.cancel == nil })

	a.biliPlayPart(1)
	tt.Frame()
	asked(ask{"BV1online001", 12})
	if tt.HasText("38 人正在看") {
		t.Fatal("P2 shows P1's 正在看")
	}
	a.biliStopPlayer()
	select {
	case <-dropped:
	case <-time.After(5 * time.Second):
		t.Fatal("leaving the video kept its ask in flight")
	}

	ep := &biliPlayer{
		video: bili.Video{BVID: "BV1wi4y1b7rM"},
		pgc:   &bili.PGCSeason{Episodes: []bili.PGCEpisode{{EPID: 323085, BVID: "BV1wi4y1b7rM", CID: 184593713}}},
	}
	a.biliPollOnline(ep)
	asked(ask{"BV1wi4y1b7rM", 184593713})
}

// #784: in English, 正在看 words B站's rounded count the English way.
func TestBiliOnlineEnglish(t *testing.T) {
	defer setUILang(uiLang())
	setUILang(langEnglish)
	for total, want := range map[string]string{"38": "38 watching now", "1.2万+": "12K+ watching now", "10万+": "100K+ watching now"} {
		if got := tl(biliCountWords(total) + " 人正在看"); got != want {
			t.Errorf("%s: %q, want %q", total, got, want)
		}
	}
}
