package app

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/beilunyang/openhongguo/sdk"
	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
	"douyin/internal/hub"
)

type stubHGService struct {
	mu sync.Mutex

	discoverFn    func(ctx context.Context, channel, cursor string) (hg.Page[hg.Series], error)
	searchFn      func(ctx context.Context, query, cursor string, filter hg.SearchFilter) (hg.Page[hg.Series], error)
	suggestFn     func(ctx context.Context, prefix string) ([]string, error)
	hotSearchFn   func(ctx context.Context) (hg.HotSearch, error)
	shortRankFn   func(ctx context.Context, content, board, cursor string) (hg.ShortRankPage, error)
	filterPanelFn func(ctx context.Context, genre string) ([]hg.FilterRow, error)
	filterFn      func(ctx context.Context, genre string, selected map[string]string, cursor string) (hg.Page[hg.Series], error)
	newReleasesFn func(ctx context.Context, date, cursor string) (hg.NewReleasePage, error)
	getSeriesFn   func(ctx context.Context, seriesID string) (hg.Series, error)
	batchFn       func(ctx context.Context, seriesIDs []string) ([]hg.Series, error)
	episodesFn    func(ctx context.Context, seriesID string) ([]hg.Episode, error)
	seasonsFn     func(ctx context.Context, seriesID string) ([]hg.Season, error)
	recommendFn   func(ctx context.Context, seriesID string) ([]hg.Series, error)

	personFn         func(ctx context.Context, userID string) (hg.Person, error)
	personWorksFn    func(ctx context.Context, userID, cursor string) (hg.Page[hg.Series], error)
	epCommentsFn     func(ctx context.Context, seriesID, episodeID, cursor string) (hg.CommentPage, error)
	epRepliesFn      func(ctx context.Context, seriesID, episodeID, commentID, cursor string) (hg.CommentPage, error)
	seriesCommentsFn func(ctx context.Context, seriesID, cursor string) (hg.CommentPage, error)
	seriesRepliesFn  func(ctx context.Context, seriesID, commentID, cursor string) (hg.CommentPage, error)
	resetFn          func(ctx context.Context) error
	mediaClient      *http.Client

	discoverCalls []string
	hotCalls      int
	searchCalls   []struct {
		query, cursor string
		filter        hg.SearchFilter
	}
}

func (s *stubHGService) Discover(ctx context.Context, channel, cursor string) (hg.Page[hg.Series], error) {
	s.mu.Lock()
	s.discoverCalls = append(s.discoverCalls, channel+":"+cursor)
	fn := s.discoverFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, channel, cursor)
	}
	return hg.Page[hg.Series]{}, nil
}

func (s *stubHGService) Search(ctx context.Context, query, cursor string, filter hg.SearchFilter) (hg.Page[hg.Series], error) {
	s.mu.Lock()
	s.searchCalls = append(s.searchCalls, struct {
		query, cursor string
		filter        hg.SearchFilter
	}{query, cursor, filter})
	fn := s.searchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, query, cursor, filter)
	}
	return hg.Page[hg.Series]{}, nil
}

func (s *stubHGService) Suggest(ctx context.Context, prefix string) ([]string, error) {
	s.mu.Lock()
	fn := s.suggestFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, prefix)
	}
	return nil, nil
}

func (s *stubHGService) HotSearch(ctx context.Context) (hg.HotSearch, error) {
	s.mu.Lock()
	s.hotCalls++
	fn := s.hotSearchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return hg.HotSearch{}, nil
}

func (s *stubHGService) ShortRank(ctx context.Context, content, board, cursor string) (hg.ShortRankPage, error) {
	s.mu.Lock()
	fn := s.shortRankFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, content, board, cursor)
	}
	return hg.ShortRankPage{}, nil
}

func (s *stubHGService) ShortFilterPanel(ctx context.Context, genre string) ([]hg.FilterRow, error) {
	s.mu.Lock()
	fn := s.filterPanelFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, genre)
	}
	return nil, nil
}

func (s *stubHGService) ShortFilter(ctx context.Context, genre string, selected map[string]string, cursor string) (hg.Page[hg.Series], error) {
	s.mu.Lock()
	fn := s.filterFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, genre, selected, cursor)
	}
	return hg.Page[hg.Series]{}, nil
}

func (s *stubHGService) NewReleases(ctx context.Context, date, cursor string) (hg.NewReleasePage, error) {
	s.mu.Lock()
	fn := s.newReleasesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, date, cursor)
	}
	return hg.NewReleasePage{}, nil
}

func (s *stubHGService) GetSeries(ctx context.Context, seriesID string) (hg.Series, error) {
	s.mu.Lock()
	fn := s.getSeriesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seriesID)
	}
	return hg.Series{ID: seriesID}, nil
}

func (s *stubHGService) GetSeriesBatch(ctx context.Context, seriesIDs []string) ([]hg.Series, error) {
	s.mu.Lock()
	fn := s.batchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seriesIDs)
	}
	return nil, nil
}

func (s *stubHGService) ListEpisodes(ctx context.Context, seriesID string) ([]hg.Episode, error) {
	s.mu.Lock()
	fn := s.episodesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seriesID)
	}
	return nil, nil
}

func (s *stubHGService) Seasons(ctx context.Context, seriesID string) ([]hg.Season, error) {
	s.mu.Lock()
	fn := s.seasonsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seriesID)
	}
	return nil, nil
}

func (s *stubHGService) SeriesRecommend(ctx context.Context, seriesID string) ([]hg.Series, error) {
	s.mu.Lock()
	fn := s.recommendFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seriesID)
	}
	return nil, nil
}

func (s *stubHGService) Person(ctx context.Context, userID string) (hg.Person, error) {
	s.mu.Lock()
	fn := s.personFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, userID)
	}
	return hg.Person{UserID: userID}, nil
}

func (s *stubHGService) PersonWorks(ctx context.Context, userID, cursor string) (hg.Page[hg.Series], error) {
	s.mu.Lock()
	fn := s.personWorksFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, userID, cursor)
	}
	return hg.Page[hg.Series]{}, nil
}

func (s *stubHGService) ResolvePlayback(context.Context, string) (hg.Playback, error) {
	return hg.Playback{}, nil
}

func (s *stubHGService) ListDanmaku(context.Context, string, string, int64, string) (hg.DanmakuPage, error) {
	return hg.DanmakuPage{}, nil
}

func (s *stubHGService) ListEpisodeComments(ctx context.Context, seriesID, episodeID, cursor string) (hg.CommentPage, error) {
	s.mu.Lock()
	fn := s.epCommentsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seriesID, episodeID, cursor)
	}
	return hg.CommentPage{}, nil
}

func (s *stubHGService) ListEpisodeReplies(ctx context.Context, seriesID, episodeID, commentID, cursor string) (hg.CommentPage, error) {
	s.mu.Lock()
	fn := s.epRepliesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seriesID, episodeID, commentID, cursor)
	}
	return hg.CommentPage{}, nil
}

func (s *stubHGService) ListSeriesComments(ctx context.Context, seriesID, cursor string) (hg.CommentPage, error) {
	s.mu.Lock()
	fn := s.seriesCommentsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seriesID, cursor)
	}
	return hg.CommentPage{}, nil
}

func (s *stubHGService) ListSeriesReplies(ctx context.Context, seriesID, commentID, cursor string) (hg.CommentPage, error) {
	s.mu.Lock()
	fn := s.seriesRepliesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seriesID, commentID, cursor)
	}
	return hg.CommentPage{}, nil
}

func (s *stubHGService) ResetDevice(ctx context.Context) error {
	s.mu.Lock()
	fn := s.resetFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

func (s *stubHGService) Image(context.Context, string) ([]byte, error) { return nil, nil }
func (s *stubHGService) MediaClient() *http.Client                     { return s.mediaClient }
func (s *stubHGService) Reconfigure(hg.Config) error                   { return nil }

func newHGTestApp(t *testing.T, svc hg.Service) (*app, *ui.Tester) {
	t.Helper()
	dir := t.TempDir()
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 64),
		settingsFile: filepath.Join(dir, "settings.json"),
		hgDirect:     true,
		newHGService: func(hg.Config) (hg.Service, error) {
			return svc, nil
		},
	})
	return a, newTester(a)
}

func waitUntil(t *testing.T, a *app, tt *ui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case fn := <-a.posted:
			fn()
			tt.Frame()
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			t.Fatalf("timed out waiting for %s; texts=%q", desc, tt.Texts())
		}
	}
}

func TestHGLazyDiscoverHotSearchAndThemes(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, cursor string) (hg.Page[hg.Series], error) {
			return hg.Page[hg.Series]{
				Items: []hg.Series{
					{ID: "s1", Title: "逆袭龙王", Category: "都市", EpisodeCount: 80, Score: "2550万热度"},
				},
			}, nil
		},
		hotSearchFn: func(context.Context) (hg.HotSearch, error) {
			return hg.HotSearch{
				Guesses: []string{"战神归来"},
				Boards: []hg.HotBoard{{
					Name:  "短剧热搜榜",
					Items: []hg.HotItem{{Word: "闪婚总裁", Score: "1800万"}},
				}},
			}, nil
		},
	}

	a, tt := newHGTestApp(t, svc)
	tt.Frame()
	if a.hg != nil {
		t.Fatal("expected lazy HG init to stay nil in Douyin mode")
	}

	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	waitUntil(t, a, tt, "discover and hot search loaded", func() bool {
		return a.hg != nil && a.hg.hotLoaded && a.hg.discoverList("推荐").loaded
	})

	if !tt.HasText("逆袭龙王") || !tt.HasText("全80集") || !tt.HasText("2550万热度") {
		t.Fatalf("discover card missing expected text: %q", tt.Texts())
	}

	// Focus search box to verify HotSearch dropdown renders guesses and board.
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("猜你想搜") || !tt.HasText("战神归来") || !tt.HasText("闪婚总裁") {
		t.Fatalf("hot search dropdown missing items: %q", tt.Texts())
	}

	// Render cleanly in both light and dark themes.
	a.orbit.theme = "light"
	tt.Frame()
	a.orbit.theme = "dark"
	tt.Frame()
	if !tt.HasText("逆袭龙王") {
		t.Fatalf("dark theme frame lost content: %q", tt.Texts())
	}
}

func TestHGDiscoverChannelCacheAndDeduplication(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, cursor string) (hg.Page[hg.Series], error) {
			switch channel {
			case "推荐":
				if cursor == "" {
					return hg.Page[hg.Series]{
						Items: []hg.Series{
							{ID: "r1", Title: "推荐一"},
							{ID: "r2", Title: "推荐二"},
						},
						Cursor:  "c2",
						HasMore: true,
					}, nil
				}
				return hg.Page[hg.Series]{
					Items: []hg.Series{
						{ID: "r2", Title: "推荐二-重复"},
						{ID: "r3", Title: "推荐三"},
					},
					HasMore: false,
				}, nil
			case "漫剧":
				return hg.Page[hg.Series]{
					Items: []hg.Series{{ID: "m1", Title: "漫剧之王"}},
				}, nil
			}
			return hg.Page[hg.Series]{}, nil
		},
	}

	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	waitUntil(t, a, tt, "推荐 paginated and deduplicated", func() bool {
		l := a.hg.discoverList("推荐")
		return l.loaded && !l.loading && !l.hasMore
	})

	recList := a.hg.discoverList("推荐")
	if len(recList.items) != 3 {
		t.Fatalf("expected 3 deduplicated items in 推荐, got %d: %+v", len(recList.items), recList.items)
	}
	if recList.items[0].ID != "r1" || recList.items[1].ID != "r2" || recList.items[2].ID != "r3" {
		t.Fatalf("unexpected dedup order: %+v", recList.items)
	}

	// Switch to 漫剧 (already warmed by orbit startup), then back to 推荐:
	// both channels must reuse their in-memory cache without extra Discover calls.
	svc.mu.Lock()
	recCallsBefore := len(svc.discoverCalls)
	svc.mu.Unlock()

	if err := tt.Click("漫剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "漫剧 loaded", func() bool {
		return a.hg.discoverList("漫剧").loaded
	})
	if !tt.HasText("漫剧之王") {
		t.Fatalf("expected 漫剧 content, got %q", tt.Texts())
	}

	if err := tt.Click("推荐"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("推荐一") || !tt.HasText("推荐三") {
		t.Fatalf("cached 推荐 items not visible after switch back: %q", tt.Texts())
	}
	svc.mu.Lock()
	totalCalls := len(svc.discoverCalls)
	svc.mu.Unlock()
	if totalCalls != recCallsBefore {
		t.Fatalf("expected cached channel switches to trigger 0 extra Discover calls, got %d -> %d (%v)", recCallsBefore, totalCalls, svc.discoverCalls)
	}
}

func TestHGRankBoardSwitchSeriesAndActorNavigation(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		shortRankFn: func(_ context.Context, content, board, cursor string) (hg.ShortRankPage, error) {
			contents := []hg.RankContent{
				{
					ID:       "drama",
					Name:     "短剧",
					Selected: true,
					Boards: []hg.RankBoard{
						{ID: "hot", Name: "热播榜", Selected: true},
						{ID: "new", Name: "新剧榜"},
					},
				},
				{
					ID:   "actor",
					Name: "演员",
					Boards: []hg.RankBoard{
						{ID: "star", Name: "人气榜", Selected: true},
					},
				},
			}
			switch {
			case content == "actor":
				return hg.ShortRankPage{
					Contents: contents,
					Content:  "actor",
					Board:    "star",
					Items: []hg.RankItem{
						{Position: 1, UserID: "u99", Actor: "柯淳", Score: "999万", Intro: "人气男主"},
					},
				}, nil
			case board == "new":
				return hg.ShortRankPage{
					Contents: contents,
					Content:  "drama",
					Board:    "new",
					Items: []hg.RankItem{
						{Position: 1, SeriesID: "s-new", Title: "新晋爆款", Score: "500万", EpisodeCount: 60},
					},
				}, nil
			default:
				return hg.ShortRankPage{
					Contents: contents,
					Content:  "drama",
					Board:    "hot",
					Items: []hg.RankItem{
						{Position: 1, SeriesID: "s-hot", Title: "热播第一", Score: "3000万", EpisodeCount: 100},
					},
				}, nil
			}
		},
		getSeriesFn: func(_ context.Context, id string) (hg.Series, error) {
			return hg.Series{ID: id, Title: "新晋爆款", Abstract: "详情简介", EpisodeCount: 60}, nil
		},
		personFn: func(_ context.Context, uid string) (hg.Person, error) {
			return hg.Person{UserID: uid, Name: "柯淳", WorksCount: 12, Intro: "代表作多多"}, nil
		},
		personWorksFn: func(_ context.Context, uid, cursor string) (hg.Page[hg.Series], error) {
			return hg.Page[hg.Series]{
				Items: []hg.Series{{ID: "w1", Title: "好一个乖乖女"}},
			}, nil
		},
	}

	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	tt.Frame()
	if err := tt.Click("榜单"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "rank hot loaded", func() bool {
		return a.hg.rankLoaded && !a.hg.rankLoading && len(a.hg.rankItems) == 1
	})
	if !tt.HasText("热播第一") {
		t.Fatalf("expected 热播第一 in rank view: %q", tt.Texts())
	}

	// Switch to 新剧榜 and click series -> hgPageDetail.
	if err := tt.Click("新剧榜"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "rank new board loaded", func() bool {
		return a.hg.rankBoard == "new" && a.hg.rankLoaded && !a.hg.rankLoading
	})
	if err := tt.Click("新晋爆款"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if top := a.hg.top(); top == nil || top.kind != hgPageDetail || top.seriesID != "s-new" {
		t.Fatalf("expected hgPageDetail for s-new, got %+v", top)
	}

	// Pop back to rank, switch to 演员 tab, click actor -> hgPagePerson.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("演员"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "actor rank loaded", func() bool {
		return a.hg.rankContent == "actor" && a.hg.rankLoaded && !a.hg.rankLoading
	})
	if err := tt.Click("柯淳"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "person works loaded", func() bool {
		top := a.hg.top()
		return top != nil && top.kind == hgPagePerson && top.works.loaded && !top.personLoading
	})
	if !tt.HasText("好一个乖乖女") || !tt.HasText("12 部作品") {
		t.Fatalf("person page missing expected profile/works: %q", tt.Texts())
	}
}

func TestHGFilterPanelReloadAndDropStaleGen(t *testing.T) {
	t.Parallel()
	releaseFirst := make(chan struct{})
	firstEntered := make(chan struct{})

	svc := &stubHGService{
		filterPanelFn: func(context.Context, string) ([]hg.FilterRow, error) {
			return []hg.FilterRow{
				{
					Key:  "theme",
					Name: "题材",
					Options: []hg.FilterOption{
						{Name: "全部题材", Value: "", Selected: true},
						{Name: "古装", Value: "ancient"},
						{Name: "悬疑", Value: "mystery"},
					},
				},
			}, nil
		},
		filterFn: func(_ context.Context, genre string, selected map[string]string, cursor string) (hg.Page[hg.Series], error) {
			switch selected["theme"] {
			case "ancient":
				close(firstEntered)
				<-releaseFirst
				return hg.Page[hg.Series]{
					Items: []hg.Series{{ID: "old", Title: "过期古装剧"}},
				}, nil
			case "mystery":
				return hg.Page[hg.Series]{
					Items: []hg.Series{{ID: "new", Title: "最新悬疑剧"}},
				}, nil
			default:
				return hg.Page[hg.Series]{
					Items: []hg.Series{{ID: "all", Title: "默认精选剧"}},
				}, nil
			}
		},
	}

	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	tt.Frame()
	if err := tt.Click("分类"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "filter panel and initial results loaded", func() bool {
		return a.hg.filterPanelLoaded && a.hg.filterResult.loaded
	})
	if !tt.HasText("默认精选剧") {
		t.Fatalf("expected initial filter item: %q", tt.Texts())
	}

	// Click 古装 (slow request), wait until it is in flight, then click 悬疑 (fast request).
	if err := tt.Click("古装"); err != nil {
		t.Fatal(err)
	}
	<-firstEntered
	if err := tt.Click("悬疑"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "mystery filter loaded", func() bool {
		return a.hg.filterResult.loaded && !a.hg.filterResult.loading && len(a.hg.filterResult.items) == 1
	})
	if a.hg.filterResult.items[0].ID != "new" {
		t.Fatalf("expected mystery result, got %+v", a.hg.filterResult.items)
	}

	// Now unblock stale 古装 request and drain its posted callback: must be dropped!
	close(releaseFirst)
	deadline := time.After(2 * time.Second)
	select {
	case fn := <-a.posted:
		fn()
		tt.Frame()
	case <-deadline:
		t.Fatal("stale filter response never posted")
	}
	if len(a.hg.filterResult.items) != 1 || a.hg.filterResult.items[0].ID != "new" || tt.HasText("过期古装剧") {
		t.Fatalf("stale filter response overwrote newer results: %+v", a.hg.filterResult.items)
	}
}

func TestSearchSuggestionsCancelOnModeSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var requests []string
		svc := &stubHGService{suggestFn: func(_ context.Context, q string) ([]string, error) {
			requests = append(requests, q)
			return []string{q + "第二季"}, nil
		}}
		a := withRoots(&app{mode: modeHongguo, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
		a.hg = &hgApp{svc: svc}
		for _, ch := range "搜索联想连续输入" {
			a.query += string(ch)
			a.hgSuggest()
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if !slices.Equal(requests, []string{"搜索联想连续输入"}) || len(a.posted) != 1 {
			t.Fatalf("before the UI drains: requests=%v, window updates=%d", requests, len(a.posted))
		}
		result := <-a.posted
		a.switchMode(modeDouyin)
		result()
		if len(a.hg.sugs) != 0 {
			t.Fatalf("stale suggestions after leaving Hongguo: %v", a.hg.sugs)
		}
	})
}

// A press near the top of the dropdown searches this mode: the row that
// searches every source comes after the suggestions (#172).
func TestHGSearchDropdownPutsEverySourceBelowSuggestions(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		suggestFn: func(_ context.Context, prefix string) ([]string, error) {
			return []string{prefix + "第二季", prefix + "第三季"}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.hub, _ = hub.OpenLog("")
	a.switchMode(modeHongguo)
	a.hg.suggestDelay = 10 * time.Millisecond
	tt.Frame()
	// 引力场 has a popover of its own; the shared dropdown is on the other pages.
	if err := tt.Click("发现"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("聚宝仙盆")
	tt.Frame()
	waitUntil(t, a, tt, "suggest loaded", func() bool { return tt.HasText("聚宝仙盆第三季") })

	first, ok1 := tt.Find("聚宝仙盆第二季")
	last, ok2 := tt.Find("聚宝仙盆第三季")
	everywhere, ok3 := tt.Find("在所有来源中搜索")
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("dropdown rows missing: %q", tt.Texts())
	}
	if !(first.Y < last.Y && last.Y < everywhere.Y) {
		t.Fatalf("row order: suggestions at y=%v,%v, every source at y=%v", first.Y, last.Y, everywhere.Y)
	}
}

func TestHGSearchSuggestFilterAndEscape(t *testing.T) {
	t.Parallel()
	secondPage := make(chan struct{}, 1)
	t.Cleanup(func() { close(secondPage) })
	svc := &stubHGService{
		suggestFn: func(_ context.Context, prefix string) ([]string, error) {
			return []string{prefix + "总裁", prefix + "战神"}, nil
		},
		searchFn: func(_ context.Context, query, cursor string, filter hg.SearchFilter) (hg.Page[hg.Series], error) {
			if filter == hg.SearchComic {
				return hg.Page[hg.Series]{Items: []hg.Series{{ID: "sm1", Title: "霸总漫剧版"}}}, nil
			}
			first := hg.Series{ID: "sa1", Title: "霸总真人版"}
			if cursor == "next" {
				<-secondPage
				return hg.Page[hg.Series]{Items: []hg.Series{first, {ID: "sa2", Title: "霸总第二页"}}}, nil
			}
			return hg.Page[hg.Series]{Items: []hg.Series{first}, HasMore: true, Cursor: "next"}, nil
		},
	}

	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hg.suggestDelay = 10 * time.Millisecond
	tt.Frame()

	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("霸总")
	tt.Frame()

	waitUntil(t, a, tt, "suggest loaded", func() bool {
		return a.hg.sugFor == "霸总" && len(a.hg.sugs) == 2
	})
	if !tt.HasText("霸总总裁") || !tt.HasText("霸总战神") {
		t.Fatalf("expected suggest dropdown items: %q", tt.Texts())
	}

	// Submit search via Enter -> pushes hgPageSearch.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	waitUntil(t, a, tt, "second search page requested", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.searchCalls) == 2
	})
	if !tt.HasText("霸总真人版") || tt.HasText("霸总第二页") {
		t.Fatalf("first page should display while the second is pending: %q", tt.Texts())
	}
	secondPage <- struct{}{}
	waitUntil(t, a, tt, "second search page appended without scrolling", func() bool {
		return tt.HasText("霸总第二页")
	})

	// The filter has its own results and cursor.
	if err := tt.Click("漫剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "filtered search loaded", func() bool {
		top := a.hg.top()
		return top != nil && top.search.filter == hg.SearchComic && top.search.active().loaded
	})
	if !tt.HasText("霸总漫剧版") {
		t.Fatalf("expected filtered search result 霸总漫剧版: %q", tt.Texts())
	}

	if err := tt.Click("全部"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("霸总真人版") || !tt.HasText("霸总第二页") || tt.HasText("霸总漫剧版") {
		t.Fatalf("returning to 全部 did not restore both pages: %q", tt.Texts())
	}
	svc.mu.Lock()
	calls := slices.Clone(svc.searchCalls)
	svc.mu.Unlock()
	if len(calls) != 3 || calls[0].filter != hg.SearchAll || calls[0].cursor != "" || calls[1].filter != hg.SearchAll || calls[1].cursor != "next" || calls[2].filter != hg.SearchComic || calls[2].cursor != "" {
		t.Fatalf("first page, prefetch and category requests = %+v", calls)
	}

	// Escape pops back to root.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(a.hg.stack) != 0 {
		t.Fatalf("Escape did not pop hgPageSearch: stack=%d", len(a.hg.stack))
	}
}

// 红果 answers its first few search pages, then the same results again with
// has_more still set: a page with nothing new ends the list instead of
// asking again every time the end shows.
func TestHGSearchEndsWhenPagesRepeat(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		searchFn: func(_ context.Context, _, cursor string, _ hg.SearchFilter) (hg.Page[hg.Series], error) {
			if cursor == "" {
				return hg.Page[hg.Series]{Items: []hg.Series{{ID: "s1", Title: "万妖图录传第一季"}}, HasMore: true, Cursor: "6"}, nil
			}
			n, _ := strconv.Atoi(cursor)
			return hg.Page[hg.Series]{
				Items:   []hg.Series{{ID: "s1", Title: "万妖图录传第一季"}, {ID: "s2", Title: "万妖图录传第二季"}},
				HasMore: true, Cursor: strconv.Itoa(n + 20),
			}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgSearch("万妖图录")
	waitUntil(t, a, tt, "the list ends", func() bool { return tt.HasText("没有更多了") })
	for range 5 { // the end in view asks for nothing more
		tt.Frame()
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(20 * time.Millisecond):
		}
	}
	svc.mu.Lock()
	calls := len(svc.searchCalls)
	svc.mu.Unlock()
	if calls != 3 || !tt.HasText("万妖图录传第二季") {
		t.Fatalf("search requests = %d, want 3: first, the one that adds 第二季, the one that adds nothing", calls)
	}
}

func TestHGDetailFavoritePersistencePlayerAndTrackView(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(context.Context, string, string) (hg.Page[hg.Series], error) {
			return hg.Page[hg.Series]{
				Items: []hg.Series{{ID: "d1", Title: "太奶奶驾到", EpisodeCount: 45}},
			}, nil
		},
		getSeriesFn: func(_ context.Context, id string) (hg.Series, error) {
			return hg.Series{
				ID:           id,
				Title:        "太奶奶驾到",
				Score:        "9.6分",
				StatusText:   "全45集",
				Category:     "喜剧",
				Abstract:     "穿越喜剧爆款",
				Actors:       []string{"李柯以"},
				EpisodeCount: 45,
			}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			eps := make([]hg.Episode, 45)
			for i := range eps {
				eps[i] = hg.Episode{ID: "ep-" + string(rune('a'+i%26)), Index: i + 1}
			}
			return eps, nil
		},
		seasonsFn: func(_ context.Context, id string) ([]hg.Season, error) {
			return []hg.Season{
				{SeriesID: "d1", Label: "第一季", Title: "太奶奶驾到", Current: true},
				{SeriesID: "d2", Label: "第二季", Title: "太奶奶驾到2"},
			}, nil
		},
	}

	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	waitUntil(t, a, tt, "discover loaded", func() bool {
		return a.hg.discoverList("推荐").loaded
	})

	if err := tt.Click("太奶奶驾到"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "detail loaded", func() bool {
		top := a.hg.top()
		return top != nil && top.kind == hgPageDetail && !top.loading && !top.epLoading && !top.seasonsLoading
	})

	for _, want := range []string{"太奶奶驾到", "9.6分", "全45集", "第一季", "第二季", "1-30", "31-45"} {
		if !tt.HasText(want) {
			t.Fatalf("detail view missing %q: %q", want, tt.Texts())
		}
	}

	// Click 追剧 -> persists to HistoryStore.
	if err := tt.Click("追剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.hg.hist.IsFavorited("d1") || !tt.HasText("已追剧") {
		t.Fatalf("expected series d1 favorited: fav=%v texts=%q", a.hg.hist.IsFavorited("d1"), tt.Texts())
	}

	// Verify persistence on disk by reopening HistoryStore.
	reopened, err := hg.NewHistoryStore(filepath.Join(a.hgDir(), "hongguo-history.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.IsFavorited("d1") {
		t.Fatal("favorite was not persisted to hongguo-history.json")
	}

	// Clicking 开始播放 navigates cleanly to hgPagePlayer (PR-5 hook).
	if err := tt.Click("开始播放"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if top := a.hg.top(); top == nil || top.kind != hgPagePlayer || top.series.ID != "d1" || len(top.episodes) != 45 {
		t.Fatalf("expected hgPagePlayer, got %+v", top)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Navigate to 追剧 root view and confirm favorited drama shows up.
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	if !tt.HasText("太奶奶驾到") || !tt.HasText("我的追剧 (1)") {
		t.Fatalf("追剧 root view missing favorited series: %q", tt.Texts())
	}
}

func TestHGErrorBannerAnonymousLimitedAndResetRetry(t *testing.T) {
	t.Parallel()
	fail := true
	var mu sync.Mutex
	svc := &stubHGService{
		discoverFn: func(context.Context, string, string) (hg.Page[hg.Series], error) {
			mu.Lock()
			shouldFail := fail
			mu.Unlock()
			if shouldFail {
				return hg.Page[hg.Series]{}, sdk.ErrAnonymousLimited
			}
			return hg.Page[hg.Series]{
				Items: []hg.Series{{ID: "ok1", Title: "恢复后的剧集"}},
			}, nil
		},
		resetFn: func(context.Context) error {
			mu.Lock()
			fail = false
			mu.Unlock()
			return nil
		},
	}

	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	waitUntil(t, a, tt, "discover error classified", func() bool {
		return a.hg.discoverList("推荐").err.Kind == hg.ErrKindAnonymousLimited
	})

	errInfo := a.hg.discoverList("推荐").err
	if !errInfo.CanResetDevice || !errInfo.CanOpenSettings {
		t.Fatalf("expected CanResetDevice & CanOpenSettings true, got %+v", errInfo)
	}
	for _, want := range []string{"重试", "重置匿名设备", "红果设置"} {
		if !tt.HasText(want) {
			t.Fatalf("error banner missing action %q: %q", want, tt.Texts())
		}
	}

	// Clicking 重置匿名设备 resets device and automatically retries the failing view.
	if err := tt.Click("重置匿名设备"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "discover recovered after reset", func() bool {
		l := a.hg.discoverList("推荐")
		return l.loaded && l.err.Kind == hg.ErrKindNone && len(l.items) == 1
	})
	if !tt.HasText("恢复后的剧集") {
		t.Fatalf("expected recovered series after reset: %q", tt.Texts())
	}
}

func TestHGDetailPageRendersSeriesReviewsAndReplies(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		getSeriesFn: func(_ context.Context, id string) (hg.Series, error) {
			return hg.Series{ID: id, Title: "测试剧评剧", EpisodeCount: 1}, nil
		},
		episodesFn: func(_ context.Context, _ string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: "ep-1", Index: 1}}, nil
		},
		seriesCommentsFn: func(_ context.Context, _ string, _ string) (hg.CommentPage, error) {
			return hg.CommentPage{
				Total:      18,
				Score:      "9.5",
				ScoreCount: 2300,
				Items: []hg.Comment{
					{ID: "rev-1", Author: "资深剧迷", Score: "10", Text: "制作精良值得追", Likes: 66, ReplyCount: 1},
				},
			}, nil
		},
		seriesRepliesFn: func(_ context.Context, _, commentID, _ string) (hg.CommentPage, error) {
			if commentID != "rev-1" {
				return hg.CommentPage{}, nil
			}
			return hg.CommentPage{
				Total: 1,
				Items: []hg.Comment{{ID: "srep-1", Author: "附议者", Text: "确实上头", Likes: 4}},
			}, nil
		},
	}

	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenDetail(hg.Series{ID: "7100000000000999", Title: "测试剧评剧"})
	waitUntil(t, a, tt, "detail reviews loaded", func() bool {
		top := a.hg.top()
		return top != nil && top.reviews != nil && len(top.reviews.items) == 1
	})
	tt.Frame()
	if !tt.HasText("9.5 分") || !tt.HasText("制作精良值得追") {
		t.Fatalf("expected detail page review & score rendered, texts=%q", tt.Texts())
	}
	if err := tt.Click("展开 1 条回复"); err != nil {
		t.Fatalf("expected expand button on detail review: %v, texts=%q", err, tt.Texts())
	}
	waitUntil(t, a, tt, "detail review reply loaded", func() bool {
		th := a.hg.top().reviews.threads["rev-1"]
		return th != nil && len(th.items) == 1
	})
	tt.Frame()
	if !tt.HasText("确实上头") {
		t.Fatalf("expected detail review reply rendered, texts=%q", tt.Texts())
	}
}

func TestHGDetailUpcomingSeasonSwitchAndNewReleaseNote(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var epCalls []string
	svc := &stubHGService{
		getSeriesFn: func(_ context.Context, id string) (hg.Series, error) {
			switch id {
			case "s4":
				return hg.Series{
					ID:            "s4",
					Title:         "保镖第四季",
					StatusText:    "暂未上线",
					ReleaseStatus: hg.ReleaseUpcoming,
					Abstract:      "第四季剧情预告",
				}, nil
			case "nr-up":
				return hg.Series{
					ID:            "nr-up",
					Title:         "许你向阳",
					StatusText:    "暂未上线",
					ReleaseStatus: hg.ReleaseUpcoming,
					Abstract:      "即将上线新剧",
				}, nil
			default:
				return hg.Series{
					ID:            id,
					Title:         "保镖第三季",
					StatusText:    "全100集",
					EpisodeCount:  100,
					Finished:      true,
					ReleaseStatus: hg.ReleaseFinished,
				}, nil
			}
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			mu.Lock()
			epCalls = append(epCalls, id)
			mu.Unlock()
			if id == "s4" || id == "nr-up" {
				return nil, nil
			}
			return []hg.Episode{{ID: "ep-1", Index: 1}, {ID: "ep-2", Index: 2}}, nil
		},
		seasonsFn: func(_ context.Context, id string) ([]hg.Season, error) {
			if id == "nr-up" {
				return []hg.Season{{SeriesID: "nr-up", Label: "第1季", Title: "许你向阳", EpisodeCount: 0, ReleaseStatus: hg.ReleaseUpcoming, StatusText: "待上线", Current: true}}, nil
			}
			return []hg.Season{
				{SeriesID: "s3", Label: "第3季", Title: "保镖第三季", EpisodeCount: 100, ReleaseStatus: hg.ReleaseFinished, Current: id == "s3"},
				{SeriesID: "s4", Label: "第4季", Title: "保镖第四季", EpisodeCount: 0, ReleaseStatus: hg.ReleaseUpcoming, StatusText: "待上线", Current: id == "s4"},
			}, nil
		},
	}

	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	tt.Frame()

	a.hgOpenDetail(hg.Series{ID: "s3", Title: "保镖第三季", EpisodeCount: 100})
	waitUntil(t, a, tt, "s3 detail loaded", func() bool {
		top := a.hg.top()
		return top != nil && top.kind == hgPageDetail && !top.loading && !top.epLoading && !top.seasonsLoading
	})
	tt.Frame()
	if !tt.HasText("第4季 · 待上线") {
		t.Fatalf("expected upcoming season pill label, texts=%q", tt.Texts())
	}

	// Switch to upcoming season 4: no ListEpisodes call, no loading/error text, CTA disabled to 暂未上线.
	if err := tt.Click("第4季 · 待上线"); err != nil {
		t.Fatalf("click upcoming season pill failed: %v, texts=%q", err, tt.Texts())
	}
	waitUntil(t, a, tt, "s4 detail loaded", func() bool {
		top := a.hg.top()
		return top != nil && top.seriesID == "s4" && !top.loading && !top.seasonsLoading
	})
	tt.Frame()

	mu.Lock()
	calledS4 := slices.Contains(epCalls, "s4")
	mu.Unlock()
	if calledS4 {
		t.Fatalf("ListEpisodes should not be called for known upcoming season s4: calls=%v", epCalls)
	}
	if tt.HasText("正在加载剧集列表…") || tt.HasText("开始播放") || tt.HasText("更新至0集") {
		t.Fatalf("unexpected loading/play/0-ep text on upcoming season: %q", tt.Texts())
	}
	for _, want := range []string{"保镖第四季", "暂未上线", "该季暂未上线，上线后即可观看", "追剧"} {
		if !tt.HasText(want) {
			t.Fatalf("upcoming season detail missing %q: %q", want, tt.Texts())
		}
	}
	top := a.hg.top()
	if len(top.seasons) != 2 || top.seasons[0].Current || !top.seasons[1].Current {
		t.Fatalf("season current flags wrong after switch: %+v", top.seasons)
	}

	// Opening an upcoming NewReleases card preserves its specific release date note.
	a.hgOpenDetail(hg.Series{
		ID:            "nr-up",
		Title:         "许你向阳",
		StatusText:    "预计12月4日上线",
		ReleaseStatus: hg.ReleaseUpcoming,
	})
	waitUntil(t, a, tt, "new release upcoming detail loaded", func() bool {
		top := a.hg.top()
		return top != nil && top.seriesID == "nr-up" && !top.loading
	})
	tt.Frame()
	for _, want := range []string{"预计12月4日上线", "该剧暂未上线（预计12月4日上线），上线后即可观看"} {
		if !tt.HasText(want) {
			t.Fatalf("upcoming new release detail missing %q: %q", want, tt.Texts())
		}
	}
}

// Watching without tapping 追剧 must still leave the drama findable: the 追剧
// page opens on 最近观看 while 我的追剧 is empty, and a tab the user picks sticks.
func TestHGTrackOpensOnRecentWithoutFavorites(t *testing.T) {
	t.Parallel()
	a, tt := newHGTestApp(t, &stubHGService{})
	a.switchMode(modeHongguo)
	tt.Frame()
	s := hg.Series{ID: "watched-only", Title: "只看没追的剧", EpisodeCount: 10}
	if err := a.hg.hist.RecordProgress(s, hg.Episode{ID: "ep-3", Index: 3}, 40*time.Second); err != nil {
		t.Fatal(err)
	}

	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	if !tt.HasText("只看没追的剧") {
		t.Fatalf("watched drama not shown on 追剧 page: %q", tt.Texts())
	}

	if err := tt.Click("我的追剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("只看没追的剧") {
		t.Fatalf("picking 我的追剧 should show favorites only: %q", tt.Texts())
	}
}

// #155: 收起筛选 folds the filter rows to one of what is picked, the 全部
// options left out, and 展开筛选 in its place, or a pick, unfolds them.
func TestHGFilterFold(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		filterPanelFn: func(context.Context, string) ([]hg.FilterRow, error) {
			return []hg.FilterRow{
				{Key: "theme", Options: []hg.FilterOption{{Name: "全部题材", Value: "", Selected: true}, {Name: "古装", Value: "ancient"}}},
				{Key: "sort", Options: []hg.FilterOption{{Name: "全部推荐", Value: "0", Selected: true}, {Name: "最高热度", Value: "2"}}},
			}, nil
		},
		filterFn: func(context.Context, string, map[string]string, string) (hg.Page[hg.Series], error) {
			return hg.Page[hg.Series]{Items: []hg.Series{{ID: "1", Title: "某部剧"}}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	tt.Frame()
	if err := tt.Click("分类"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "filter loaded", func() bool { return a.hg.filterPanelLoaded && a.hg.filterResult.loaded })
	if err := tt.Click("古装"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "古装 loaded", func() bool { return a.hg.filterResult.loaded && !a.hg.filterResult.loading })

	if err := tt.Click("收起筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("古装") || tt.HasText("全部题材") || tt.HasText("最高热度") || !tt.HasText("某部剧") {
		t.Fatalf("folded: %q", tt.Texts())
	}
	if err := tt.Click("展开筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("全部题材") || !tt.HasText("最高热度") {
		t.Fatalf("unfolded: %q", tt.Texts())
	}
	tt.Click("收起筛选")
	tt.Frame()
	if err := tt.Click("古装"); err != nil { // the pick unfolds too
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("全部题材") {
		t.Fatalf("a pick clicked, still folded: %q", tt.Texts())
	}
}

// A failed hot search waits for a reset or settings change instead of
// restarting every frame (#203).
func TestHGHotSearchFailureWaitsForRetry(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		hotSearchFn: func(context.Context) (hg.HotSearch, error) {
			return hg.HotSearch{}, errors.New("DNS name not found")
		},
	}
	hotCalls := func() int {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.hotCalls
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	pump := func() {
		for range 20 {
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(10 * time.Millisecond):
			}
			tt.Frame()
		}
	}

	pump()
	if got := hotCalls(); got != 1 {
		t.Fatalf("hot search calls after a failure = %d, want 1", got)
	}
	a.hgRetryIfErrored()
	pump()
	if got := hotCalls(); got != 2 {
		t.Fatalf("hot search calls after a retry = %d, want 2", got)
	}
}
