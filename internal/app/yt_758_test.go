package app

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"douyin/internal/yt"
)

// stubYTPlaylists is a signed-in account with playlists of its own.
type stubYTPlaylists struct {
	*stubYTService
	lists []yt.OwnPlaylist
}

func (s *stubYTPlaylists) Playlists(context.Context, string) ([]yt.OwnPlaylist, error) {
	return s.lists, nil
}

func newYT758App(t *testing.T, svc yt.Service) *app {
	t.Helper()
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
		newYTService: func(yt.Config) yt.Service { return svc },
	})
	t.Cleanup(func() { a.ytClose() })
	return a
}

// stubYTSearch searches as *yt.Client does, keeping each filter it was given.
type stubYTSearch struct {
	*stubYTService
	mu  sync.Mutex
	got []yt.SearchFilter
}

func (s *stubYTSearch) SearchFiltered(_ context.Context, q string, f yt.SearchFilter, cont string) (yt.FeedPage, error) {
	s.mu.Lock()
	s.got = append(s.got, f)
	s.mu.Unlock()
	return yt.FeedPage{Items: []yt.Video{{ID: "aaaaaaaaaaa", Title: q + " " + f.Type}}}, nil
}

func (s *stubYTSearch) last() yt.SearchFilter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got[len(s.got)-1]
}

func TestYTSearchFilters(t *testing.T) {
	t.Parallel()
	svc := &stubYTSearch{stubYTService: &stubYTService{}}
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytSearch("lofi")
	waitYTPost(t, a, tt, func() bool { return tt.HasText("lofi ") && tt.HasText("播放量") })
	for _, pill := range []string{"Shorts", "播放量", "本周"} {
		if err := tt.Click(pill); err != nil {
			t.Fatal(err)
		}
		waitYTPost(t, a, tt, func() bool { return !a.yt.top().results.loading })
	}
	want := yt.SearchFilter{Upload: "week", Sort: "views", Type: "shorts"}
	if got := svc.last(); got != want || !tt.HasText("lofi shorts") {
		t.Fatalf("searched with %+v, want %+v", got, want)
	}
	a.ytRefreshKey() // F5 keeps the filter
	waitYTPost(t, a, tt, func() bool { return !a.yt.top().results.loading })
	if got := svc.last(); got != want {
		t.Fatalf("F5 searched with %+v, want %+v", got, want)
	}
}

func TestYTMineListsOwnPlaylists(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var browsed []string
	svc := &stubYTPlaylists{
		stubYTService: &stubYTService{
			hasSession: true,
			libraryFn: func(_ context.Context, bid, cont string) (yt.FeedPage, error) {
				mu.Lock()
				browsed = append(browsed, bid+"|"+cont)
				mu.Unlock()
				if bid == "VLPLtrade" && cont == "" {
					return yt.FeedPage{Items: []yt.Video{{ID: "aaaaaaaaaaa", Title: "Trade one"}}, Continuation: "p2", HasMore: true}, nil
				}
				if bid == "VLPLtrade" {
					return yt.FeedPage{Items: []yt.Video{{ID: "bbbbbbbbbbb", Title: "Trade two"}}}, nil
				}
				return yt.FeedPage{}, nil
			},
		},
		lists: []yt.OwnPlaylist{{ID: yt.WatchLaterID, Title: "稍后观看"}, {ID: "PLtrade", Title: "交易"}},
	}
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytSelectRoot(ytRootMine)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("交易") })
	if n := len(a.yt.mineTabs()); n != 4 {
		t.Fatalf("我的 tabs = %+v, want 稍后观看 once and 交易 after the fixed three", a.yt.mineTabs())
	}
	if err := tt.Click("交易"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Trade one") })
	a.ytLoadMine(a.yt.mineTab, false)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Trade two") })
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(browsed, "VLPLtrade|") || !slices.Contains(browsed, "VLPLtrade|p2") {
		t.Fatalf("browsed %q, want the playlist's first page and then its next", browsed)
	}
}

func TestYTSubsHideShortsAndPickAChannel(t *testing.T) {
	t.Parallel()
	svc := &stubYTService{
		hasSession: true,
		subsFn: func(_ context.Context, cont string) (yt.FeedPage, error) {
			if cont == "" {
				return yt.FeedPage{
					Items:        []yt.Video{{ID: "shortshort1", Title: "A Short", IsShort: true}},
					Continuation: "older", HasMore: true,
					Channels: []yt.SubChannel{{ID: "UCNs0aV5i7TRwQzOyUseS_ww", Name: "KyleX"}},
				}, nil
			}
			return yt.FeedPage{Items: []yt.Video{{ID: "longlong001", Title: "A long one"}}}, nil
		},
		channelFn: func(_ context.Context, id, _ string) (yt.ChannelInfo, error) {
			return yt.ChannelInfo{ID: id, Videos: []yt.Video{{ID: "kylexvideo1", Title: "Kyle's upload"}}}, nil
		},
	}
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytSelectRoot(ytRootSubs)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("A Short") && tt.HasText("KyleX") })
	if err := tt.Click("隐藏 Shorts"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("A long one") })
	if tt.HasText("A Short") {
		t.Fatal("a Short shows with Shorts hidden")
	}
	if err := tt.Click("KyleX"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Kyle's upload") })
	if tt.HasText("A long one") {
		t.Fatal("another channel's video shows with KyleX picked")
	}
}

func TestYTHideShortsLastsAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	y := newYTApp(yt.Config{ProfileDir: dir})
	a := &app{yt: y}
	a.ytSetPrefs(ytPrefs{HideShorts: true})
	if again := newYTApp(yt.Config{ProfileDir: dir}); !again.prefs.HideShorts {
		t.Fatal("隐藏 Shorts was not kept for the next run")
	}
}

// stubYTSponsor answers SponsorBlock as *yt.Client does.
type stubYTSponsor struct {
	*stubYTService
	segs []yt.Segment
}

func (s *stubYTSponsor) SkipSegments(context.Context, string) ([]yt.Segment, error) {
	return s.segs, nil
}

func TestYTSponsorSkipsUndoesAndOffers(t *testing.T) {
	svc := &stubYTSponsor{stubYTService: &stubYTService{}, segs: []yt.Segment{
		{UUID: "intro", Category: "intro", Action: "skip", Start: 0, End: 5 * time.Second},
		{UUID: "ad", Category: "sponsor", Action: "skip", Start: 30 * time.Second, End: 61 * time.Second},
	}}
	a := &app{posted: make(chan func(), 16), yt: newYTApp(yt.Config{})}
	a.yt.svc = svc
	yp := &ytPlayer{video: yt.Video{ID: "dQw4w9WgXcQ", DurationSec: 300}}
	a.yt.player = yp

	if a.ytSponsorTick(yp, 31*time.Second) || yp.sponsor.bvid != "" {
		t.Fatal("空降助手 asked SponsorBlock while turned off")
	}
	a.yt.prefs.Sponsor = true
	a.ytSponsorTick(yp, 31*time.Second) // asks
	deadline := time.Now().Add(2 * time.Second)
	for len(yp.sponsor.segs) == 0 && time.Now().Before(deadline) {
		select {
		case fn := <-a.posted:
			fn()
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(yp.sponsor.segs) != 2 {
		t.Fatalf("segments = %+v", yp.sponsor.segs)
	}

	// 赞助广告 is skipped as it comes, by default.
	if !a.ytSponsorTick(yp, 31*time.Second) || yp.seekTo != 61*time.Second || yp.sponsor.undo.name != "赞助广告" {
		t.Fatalf("no skip: seekTo %v undo %+v", yp.seekTo, yp.sponsor.undo)
	}
	marks := a.ytSponsorMarks(yp, 300*time.Second)
	if len(marks) != 2 || sponsorMarkAt(marks, 0.15, 600) != "赞助广告" {
		t.Fatalf("progress bar marks = %+v", marks)
	}

	// 撤销 goes back, and the segment is left to play.
	a.ytSponsorUndo(yp)
	if yp.seekTo != 31*time.Second || a.ytSponsorTick(yp, 32*time.Second) {
		t.Fatalf("after 撤销: seekTo %v", yp.seekTo)
	}

	// 片头 is only offered, by default.
	if a.ytSponsorTick(yp, 2*time.Second) || yp.sponsor.offer != "intro" {
		t.Fatalf("片头 offer = %q", yp.sponsor.offer)
	}
}

// stubYTHiding hides as *yt.Client does, keeping what it was asked.
type stubYTHiding struct {
	*stubYTService
	mu            sync.Mutex
	notInterested []string
	blocked       []yt.SubChannel
	removed       []string
}

func (s *stubYTHiding) NotInterested(_ context.Context, v yt.Video, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notInterested = append(s.notInterested, v.ID+"|"+v.FeedbackToken)
	return nil
}

func (s *stubYTHiding) BlockChannel(id, name string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocked = slices.DeleteFunc(s.blocked, func(c yt.SubChannel) bool { return c.ID == id })
	if on {
		s.blocked = append(s.blocked, yt.SubChannel{ID: id, Name: name})
	}
	return nil
}

func (s *stubYTHiding) Hidden() yt.Hidden {
	s.mu.Lock()
	defer s.mu.Unlock()
	return yt.Hidden{Channels: slices.Clone(s.blocked)}
}

func (s *stubYTHiding) RemoveFromHistory(_ context.Context, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removed = append(s.removed, token)
	return nil
}

func TestYTCardMenuHidesAndRemovesHistory(t *testing.T) {
	t.Parallel()
	svc := &stubYTHiding{stubYTService: &stubYTService{
		hasSession: true,
		homeFn: func(context.Context, string) (yt.FeedPage, error) {
			return yt.FeedPage{Items: []yt.Video{
				{ID: "aaaaaaaaaaa", Title: "Dull pick", FeedbackToken: "tok-ni", ChannelID: "UCann"},
				{ID: "bbbbbbbbbbb", Title: "Loud pick", ChannelID: "UCbob", Author: "Bob"},
				{ID: "ccccccccccc", Title: "Keep pick", ChannelID: "UCcat"},
			}}, nil
		},
		libraryFn: func(_ context.Context, bid, _ string) (yt.FeedPage, error) {
			if bid != yt.BrowseHistory {
				return yt.FeedPage{}, nil
			}
			return yt.FeedPage{Items: []yt.Video{{ID: "ddddddddddd", Title: "Seen it", FeedbackToken: "tok-h"}}}, nil
		},
	}}
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Dull pick") })

	choose := func(card, item string) {
		t.Helper()
		if err := tt.RightClick(card); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem(item); err != nil {
			t.Fatalf("%v, menu %q", err, tt.Menu())
		}
		tt.Frame()
	}
	choose("Dull pick", "不感兴趣")
	choose("Loud pick", "不看此频道")
	waitYTPost(t, a, tt, func() bool { return !tt.HasText("Dull pick") && !tt.HasText("Loud pick") && tt.HasText("Keep pick") })
	svc.mu.Lock()
	ni, blocked := slices.Clone(svc.notInterested), slices.Clone(svc.blocked)
	svc.mu.Unlock()
	if !slices.Equal(ni, []string{"aaaaaaaaaaa|tok-ni"}) || len(blocked) != 1 || blocked[0] != (yt.SubChannel{ID: "UCbob", Name: "Bob"}) {
		t.Fatalf("不感兴趣 %q, blocked %+v", ni, blocked)
	}

	a.ytSelectRoot(ytRootMine)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Seen it") && tt.HasText("清空本地观看记录") })
	choose("Seen it", "从观看记录中移除")
	waitYTPost(t, a, tt, func() bool { return !tt.HasText("Seen it") })
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if !slices.Equal(svc.removed, []string{"tok-h"}) {
		t.Fatalf("history removal sent %q", svc.removed)
	}
}
