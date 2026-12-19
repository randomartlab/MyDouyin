package app

import (
	"context"
	"slices"
	"sync"
	"testing"

	"douyin/internal/yt"
)

// stubYTChannelTabs opens a channel's tabs as *yt.Client does, keeping each
// tab and page it was asked for.
type stubYTChannelTabs struct {
	*stubYTService
	mu    sync.Mutex
	asked []string
	tabs  map[string][]yt.ChannelTab // a channel's tabs, by its ID
	pages map[yt.ChannelTab]yt.ChannelInfo
}

func (s *stubYTChannelTabs) ChannelTab(_ context.Context, id string, tab yt.ChannelTab, cont string) (yt.ChannelInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, string(tab)+"|"+cont)
	info := yt.ChannelInfo{ID: id, Tab: tab}
	if cont == "" {
		info.Tabs = s.tabs[id]
		if !slices.Contains(info.Tabs, tab) {
			return info, nil
		}
		p := s.pages[tab]
		info.Videos, info.Continuation = p.Videos, p.Continuation
		return info, nil
	}
	info.Videos = s.pages[yt.ChannelTab(cont)].Videos
	return info, nil
}

func (s *stubYTChannelTabs) askedFor() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

const ytNewsID = "UC16niRr50-MSBwiO3YDb3RA"

func newYTChannelTabsStub() *stubYTChannelTabs {
	s := &stubYTChannelTabs{
		tabs: map[string][]yt.ChannelTab{
			ytNewsID: {yt.ChannelHome, yt.ChannelVideos, yt.ChannelShorts, yt.ChannelLive, yt.ChannelPodcasts, yt.ChannelPlaylists},
		},
		pages: map[yt.ChannelTab]yt.ChannelInfo{
			yt.ChannelVideos: {Videos: []yt.Video{{ID: "ZBSjuW46_Ic", Title: "Full report"}}},
			yt.ChannelShorts: {Videos: []yt.Video{{ID: "vwc5AzpnyfA", Title: "Clip one", IsShort: true}}, Continuation: "shorts-2"},
			"shorts-2":       {Videos: []yt.Video{{ID: "jk1cEBOje-A", Title: "Clip two", IsShort: true}}},
			yt.ChannelLive:   {Videos: []yt.Video{{ID: "gmZyQy5P3Jk", Title: "Security Brief LIVE"}}},
			yt.ChannelPodcasts: {Videos: []yt.Video{{ID: "pc8byvEq2Cs", PlaylistID: "PLS3XGZxi7cBVxavyXYaH8jyXjmS4FKCSf",
				Title: "Global News Podcast", PlaylistBadge: "276 集"}}},
		},
	}
	s.stubYTService = &stubYTService{
		hasSession: true,
		channelFn: func(ctx context.Context, id, cont string) (yt.ChannelInfo, error) {
			info, err := s.ChannelTab(ctx, id, yt.ChannelVideos, cont)
			info.Name, info.Subscribed = "BBC News", true
			return info, err
		},
	}
	return s
}

// A channel page lists the tabs the channel has, each pressed showing its
// own list, paged on; 视频 stays the first shown and 已订阅 stays put.
func TestYTChannelTabsSwitchAndPage(t *testing.T) {
	t.Parallel()
	svc := newYTChannelTabsStub()
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytOpenChannel(ytNewsID, "BBC News", "")
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Full report") && tt.HasText("播客") })
	for _, label := range []string{"首页", "视频", "Shorts", "直播", "播客", "播放列表", "已订阅"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("no %q on the channel page: %q", label, tt.Texts())
		}
	}
	st := a.yt.top().channel

	if err := tt.Click("Shorts"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Clip one") })
	if tt.HasText("Full report") || st.tab != yt.ChannelShorts {
		t.Fatalf("Shorts tab shows %q, tab %q", tt.Texts(), st.tab)
	}
	a.ytLoadChannel(st, false) // as the grid does on reaching the end
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Clip two") })

	if err := tt.Click("播客"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Global News Podcast") })
	if v := st.videos.items[0]; v.PlaylistID == "" {
		t.Fatalf("a podcast lost its playlist: %+v", v)
	}
	if _, ok := tt.Find("已订阅"); !ok {
		t.Fatal("switching tabs lost 已订阅")
	}

	svc.mu.Lock()
	svc.pages[yt.ChannelLive] = yt.ChannelInfo{} // the stream ended
	svc.mu.Unlock()
	if err := tt.Click("直播"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("该频道暂无直播") && st.tab == yt.ChannelLive })

	a.ytRefreshKey() // F5 keeps the tab
	waitYTPost(t, a, tt, func() bool { return !st.videos.loading })
	want := []string{"videos|", "shorts|", "shorts|shorts-2", "podcasts|", "streams|", "streams|"}
	if got := svc.askedFor(); !slices.Equal(got, want) {
		t.Fatalf("asked %q, want %q", got, want)
	}
}

// With a service that cannot open tabs, the page stays its uploads alone.
func TestYTChannelWithoutTabsKeepsUploads(t *testing.T) {
	t.Parallel()
	svc := &stubYTService{channelFn: func(_ context.Context, id, _ string) (yt.ChannelInfo, error) {
		return yt.ChannelInfo{ID: id, Tabs: []yt.ChannelTab{yt.ChannelVideos, yt.ChannelShorts},
			Videos: []yt.Video{{ID: "ZBSjuW46_Ic", Title: "Full report"}}}, nil
	}}
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytOpenChannel(ytNewsID, "BBC News", "")
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Full report") })
	if _, ok := tt.Find("Shorts"); ok {
		t.Fatal("tabs show though the service cannot open them")
	}
}

func ytSubsFeedStub() *stubYTService {
	return &stubYTService{
		hasSession: true,
		subsFn: func(_ context.Context, cont string) (yt.FeedPage, error) {
			return yt.FeedPage{
				Items: []yt.Video{
					{ID: "shortshort1", Title: "A clip", IsShort: true},
					{ID: "livelive001", Title: "On air now", IsLive: true},
					{ID: "longlong001", Title: "Full documentary"},
				},
				Channels: []yt.SubChannel{{ID: ytNewsID, Name: "BBC News"}},
			}, nil
		},
	}
}

// 订阅's kinds narrow the feed of every channel; 隐藏 Shorts narrows 全部
// alone, and picking Shorts neither shows it nor changes it.
func TestYTSubKindFilterWithHideShorts(t *testing.T) {
	t.Parallel()
	a := newYT758App(t, ytSubsFeedStub())
	a.ensureYT()
	a.ytSetPrefs(ytPrefs{HideShorts: true})
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytSelectRoot(ytRootSubs)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Full documentary") && tt.HasText("BBC News") })
	shows := func(want ...string) {
		t.Helper()
		for _, title := range []string{"A clip", "On air now", "Full documentary"} {
			if got := tt.HasText(title); got != slices.Contains(want, title) {
				t.Fatalf("%q shown %v, want only %q: %q", title, got, want, tt.Texts())
			}
		}
	}
	shows("On air now", "Full documentary")
	if _, ok := tt.Find("播客"); ok {
		t.Fatal("播客 offered for every channel's feed, which does not tell them apart")
	}
	pick := func(label string, want ...string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		waitYTPost(t, a, tt, func() bool { return !a.yt.subs.loading })
		shows(want...)
	}
	pick("Shorts", "A clip")
	if _, ok := tt.Find("隐藏 Shorts"); ok {
		t.Fatal("隐藏 Shorts offered with Shorts picked")
	}
	pick("直播", "On air now")
	pick("视频", "Full documentary")
	pick("全部", "On air now", "Full documentary")
	if again := readYTPrefs(a.yt.cfg.ProfileDir); !a.yt.prefs.HideShorts || (a.yt.cfg.ProfileDir != "" && !again.HideShorts) {
		t.Fatal("the kinds changed 隐藏 Shorts")
	}
	pick("隐藏 Shorts", "A clip", "On air now", "Full documentary")
}

// For one channel the kinds are its tabs, each loaded as YouTube splits it,
// 播客 among them where it has some; a kind it lacks falls back to 全部.
func TestYTSubKindOneChannelUsesItsTabs(t *testing.T) {
	t.Parallel()
	svc := newYTChannelTabsStub()
	svc.subsFn = ytSubsFeedStub().subsFn
	svc.tabs[ytNewsID] = []yt.ChannelTab{yt.ChannelHome, yt.ChannelVideos, yt.ChannelShorts, yt.ChannelPodcasts}
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytSelectRoot(ytRootSubs)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Full documentary") && tt.HasText("BBC News") })

	if err := tt.Click("直播"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return !a.yt.subs.loading && tt.HasText("On air now") })
	if err := tt.Click("BBC News"); err != nil {
		t.Fatal(err)
	}
	// The channel has no 直播: 订阅 goes back to 全部, its uploads.
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Full report") })
	if slices.ContainsFunc(a.yt.subsFilter.shownKinds(), func(k ytSubsKind) bool { return k.label == "直播" }) || a.yt.subsFilter.shownKind().label != "全部" {
		t.Fatalf("a kind the channel lacks still offered or picked: %q", tt.Texts())
	}

	if err := tt.Click("播客"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Global News Podcast") })
	if tt.HasText("Full report") {
		t.Fatal("uploads show with 播客 picked")
	}
	if err := tt.Click("Shorts"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Clip one") })

	if err := tt.Click("全部频道"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return !a.yt.subs.loading && tt.HasText("A clip") })
	if tt.HasText("Full documentary") {
		t.Fatal("Shorts picked lost on going back to every channel")
	}
	want := []string{"streams|", "videos|", "podcasts|", "shorts|", "shorts|shorts-2"} // the grid pages on by itself
	if got := svc.askedFor(); !slices.Equal(got, want) {
		t.Fatalf("asked %q, want %q", got, want)
	}
}
