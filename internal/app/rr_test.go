package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/media"
	"douyin/internal/rr"
)

type rrResolveCall struct {
	dramaID     string
	episodeSID  string
	quality     string
	retryAliCDN bool
}

type stubRRService struct {
	mu sync.Mutex

	categoriesFn     func(ctx context.Context) ([]rr.Channel, error)
	homePageFn       func(ctx context.Context, position string, pageNum int) (rr.HomePage, error)
	recommendFlowFn  func(ctx context.Context, flow rr.InfoFlow, position int) (rr.FlowPage, error)
	filterPanelFn    func(ctx context.Context) ([]rr.FilterRow, error)
	filterSearchFn   func(ctx context.Context, q rr.FilterQuery) (rr.Page[rr.Drama], error)
	rankHomeFn       func(ctx context.Context) ([]rr.RankContainer, error)
	rankListFn       func(ctx context.Context, topID int64, pageNum, pageSize int) (rr.Page[rr.Drama], error)
	hotSearchFn      func(ctx context.Context) ([]rr.HotSearchItem, error)
	searchFn         func(ctx context.Context, keyword, searchAfter string, size int) (rr.Page[rr.Drama], error)
	suggestFn        func(ctx context.Context, prefix string) ([]string, error)
	dramaPageFn      func(ctx context.Context, dramaID, quality string, forceAliCDN bool) (rr.DramaDetail, error)
	dramaIntroFn     func(ctx context.Context, dramaID string) (string, error)
	dramaSecondaryFn func(ctx context.Context, dramaID string) ([]rr.Season, bool, int, error)
	dramaRecommendFn func(ctx context.Context, dramaID string) ([]rr.Drama, error)
	resolvePlayFn    func(ctx context.Context, dramaID, episodeSID, quality string, retryAliCDN bool) (rr.Playback, error)
	danmakuFn        func(ctx context.Context, episodeSID string, choiceOnly bool) ([]rr.Danmaku, error)
	commentsFn       func(ctx context.Context, dramaID string, page, rows int, sort string) (rr.CommentPage, error)
	commentRepliesFn func(ctx context.Context, commentID string, page, rows int) (rr.CommentPage, error)
	qrStartFn        func(ctx context.Context) (rr.QRSession, error)
	qrPollFn         func(ctx context.Context, mark string) (rr.QRPollResult, error)
	sendSMSCodeFn    func(ctx context.Context, mobile, captchaRID string) error
	loginWithSMSFn   func(ctx context.Context, mobile, code string) (rr.Account, error)
	saveTokenFn      func(ctx context.Context, token string) (rr.Account, error)
	profileFn        func(ctx context.Context) (rr.Account, bool, error)
	logoutFn         func(ctx context.Context) error
	historyFn        func(ctx context.Context, pageNum, pageSize int) (rr.Page[rr.HistoryItem], error)
	saveHistoryFn    func(ctx context.Context, item rr.HistoryItem) error
	favoritesFn      func(ctx context.Context, pageNum, pageSize int) (rr.Page[rr.Drama], error)
	setFavoriteFn    func(ctx context.Context, dramaID string, fav bool) error

	loggedIn bool
	account  rr.Account

	dramaPageCalls []string
	resolveCalls   []rrResolveCall
	savedHistory   []rr.HistoryItem
	savedTokens    []string
	qrStartCalls   int
	logoutCalls    int
}

var _ rr.Service = (*stubRRService)(nil)

func (s *stubRRService) Categories(ctx context.Context) ([]rr.Channel, error) {
	s.mu.Lock()
	fn := s.categoriesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (s *stubRRService) HomePage(ctx context.Context, position string, pageNum int) (rr.HomePage, error) {
	s.mu.Lock()
	fn := s.homePageFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, position, pageNum)
	}
	return rr.HomePage{}, nil
}

func (s *stubRRService) RecommendFlow(ctx context.Context, flow rr.InfoFlow, position int) (rr.FlowPage, error) {
	s.mu.Lock()
	fn := s.recommendFlowFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, flow, position)
	}
	return rr.FlowPage{}, nil
}

func (s *stubRRService) FilterPanel(ctx context.Context) ([]rr.FilterRow, error) {
	s.mu.Lock()
	fn := s.filterPanelFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (s *stubRRService) FilterSearch(ctx context.Context, q rr.FilterQuery) (rr.Page[rr.Drama], error) {
	s.mu.Lock()
	fn := s.filterSearchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, q)
	}
	return rr.Page[rr.Drama]{}, nil
}

func (s *stubRRService) RankHome(ctx context.Context) ([]rr.RankContainer, error) {
	s.mu.Lock()
	fn := s.rankHomeFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (s *stubRRService) RankList(ctx context.Context, topID int64, pageNum, pageSize int) (rr.Page[rr.Drama], error) {
	s.mu.Lock()
	fn := s.rankListFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, topID, pageNum, pageSize)
	}
	return rr.Page[rr.Drama]{}, nil
}

func (s *stubRRService) HotSearch(ctx context.Context) ([]rr.HotSearchItem, error) {
	s.mu.Lock()
	fn := s.hotSearchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (s *stubRRService) Search(ctx context.Context, keyword, searchAfter string, size int) (rr.Page[rr.Drama], error) {
	s.mu.Lock()
	fn := s.searchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyword, searchAfter, size)
	}
	return rr.Page[rr.Drama]{}, nil
}

func (s *stubRRService) Suggest(ctx context.Context, prefix string) ([]string, error) {
	s.mu.Lock()
	fn := s.suggestFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, prefix)
	}
	return nil, nil
}

func (s *stubRRService) DramaPage(ctx context.Context, dramaID, quality string, forceAliCDN bool) (rr.DramaDetail, error) {
	s.mu.Lock()
	s.dramaPageCalls = append(s.dramaPageCalls, dramaID)
	fn := s.dramaPageFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, dramaID, quality, forceAliCDN)
	}
	return rr.DramaDetail{Drama: rr.Drama{ID: dramaID}}, nil
}

func (s *stubRRService) DramaIntro(ctx context.Context, dramaID string) (string, error) {
	s.mu.Lock()
	fn := s.dramaIntroFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, dramaID)
	}
	return "", nil
}

func (s *stubRRService) DramaSecondary(ctx context.Context, dramaID string) ([]rr.Season, bool, int, error) {
	s.mu.Lock()
	fn := s.dramaSecondaryFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, dramaID)
	}
	return nil, false, 0, nil
}

func (s *stubRRService) DramaRecommend(ctx context.Context, dramaID string) ([]rr.Drama, error) {
	s.mu.Lock()
	fn := s.dramaRecommendFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, dramaID)
	}
	return nil, nil
}

func (s *stubRRService) ResolvePlay(ctx context.Context, dramaID, episodeSID, quality string, retryAliCDN bool) (rr.Playback, error) {
	s.mu.Lock()
	s.resolveCalls = append(s.resolveCalls, rrResolveCall{
		dramaID:     dramaID,
		episodeSID:  episodeSID,
		quality:     quality,
		retryAliCDN: retryAliCDN,
	})
	fn := s.resolvePlayFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, dramaID, episodeSID, quality, retryAliCDN)
	}
	return rr.Playback{
		DramaID:    dramaID,
		EpisodeSID: episodeSID,
		Quality:    rrFirstNonEmpty(quality, "HD"),
		URL:        "https://cdn.example/" + dramaID + "/" + episodeSID + ".mp4",
		Duration:   45 * time.Minute,
	}, nil
}

func (s *stubRRService) Danmaku(ctx context.Context, episodeSID string, choiceOnly bool) ([]rr.Danmaku, error) {
	s.mu.Lock()
	fn := s.danmakuFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, episodeSID, choiceOnly)
	}
	return nil, nil
}

func (s *stubRRService) Comments(ctx context.Context, dramaID string, page, rows int, sort string) (rr.CommentPage, error) {
	s.mu.Lock()
	fn := s.commentsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, dramaID, page, rows, sort)
	}
	return rr.CommentPage{}, nil
}

func (s *stubRRService) CommentReplies(ctx context.Context, commentID string, page, rows int) (rr.CommentPage, error) {
	s.mu.Lock()
	fn := s.commentRepliesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, commentID, page, rows)
	}
	return rr.CommentPage{}, nil
}

func (s *stubRRService) QRStart(ctx context.Context) (rr.QRSession, error) {
	s.mu.Lock()
	s.qrStartCalls++
	fn := s.qrStartFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return rr.QRSession{Mark: "qr-mark-1", Content: "PC_QR_CODE::qr-mark-1"}, nil
}

func (s *stubRRService) QRPoll(ctx context.Context, mark string) (rr.QRPollResult, error) {
	s.mu.Lock()
	fn := s.qrPollFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mark)
	}
	return rr.QRPollResult{Status: rr.QRWaiting, Message: "等待扫码"}, nil
}

func (s *stubRRService) SendSMSCode(ctx context.Context, mobile, captchaRID string) error {
	s.mu.Lock()
	fn := s.sendSMSCodeFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mobile, captchaRID)
	}
	return nil
}

func (s *stubRRService) LoginWithSMS(ctx context.Context, mobile, code string) (rr.Account, error) {
	s.mu.Lock()
	fn := s.loginWithSMSFn
	s.mu.Unlock()
	if fn != nil {
		acc, err := fn(ctx, mobile, code)
		if err == nil {
			s.mu.Lock()
			s.loggedIn = true
			s.account = acc
			s.mu.Unlock()
		}
		return acc, err
	}
	acc := rr.Account{ID: "u-sms", Nickname: "短信用户", Mobile: mobile, Token: "tok-sms"}
	s.mu.Lock()
	s.loggedIn = true
	s.account = acc
	s.mu.Unlock()
	return acc, nil
}

func (s *stubRRService) SaveToken(ctx context.Context, token string) (rr.Account, error) {
	s.mu.Lock()
	s.savedTokens = append(s.savedTokens, token)
	fn := s.saveTokenFn
	s.mu.Unlock()
	if fn != nil {
		acc, err := fn(ctx, token)
		if err == nil {
			s.mu.Lock()
			s.loggedIn = true
			s.account = acc
			s.mu.Unlock()
		}
		return acc, err
	}
	acc := rr.Account{ID: "u-tok", Nickname: "Token用户", Token: token}
	s.mu.Lock()
	s.loggedIn = true
	s.account = acc
	s.mu.Unlock()
	return acc, nil
}

func (s *stubRRService) Profile(ctx context.Context) (rr.Account, bool, error) {
	s.mu.Lock()
	fn := s.profileFn
	acc, ok := s.account, s.loggedIn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return acc, ok, nil
}

func (s *stubRRService) Logout(ctx context.Context) error {
	s.mu.Lock()
	s.logoutCalls++
	s.loggedIn = false
	s.account = rr.Account{}
	fn := s.logoutFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

func (s *stubRRService) LoggedIn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loggedIn
}

func (s *stubRRService) CurrentAccount() rr.Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.account
}

func (s *stubRRService) History(ctx context.Context, pageNum, pageSize int) (rr.Page[rr.HistoryItem], error) {
	s.mu.Lock()
	fn := s.historyFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, pageNum, pageSize)
	}
	return rr.Page[rr.HistoryItem]{}, nil
}

func (s *stubRRService) SaveHistory(ctx context.Context, item rr.HistoryItem) error {
	s.mu.Lock()
	s.savedHistory = append(s.savedHistory, item)
	fn := s.saveHistoryFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, item)
	}
	return nil
}

func (s *stubRRService) Favorites(ctx context.Context, pageNum, pageSize int) (rr.Page[rr.Drama], error) {
	s.mu.Lock()
	fn := s.favoritesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, pageNum, pageSize)
	}
	return rr.Page[rr.Drama]{}, nil
}

func (s *stubRRService) SetFavorite(ctx context.Context, dramaID string, fav bool) error {
	s.mu.Lock()
	fn := s.setFavoriteFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, dramaID, fav)
	}
	return nil
}

func (s *stubRRService) Image(context.Context, string) ([]byte, error) { return nil, nil }
func (s *stubRRService) MediaClient() *http.Client                     { return nil }
func (s *stubRRService) MediaHeaders() map[string]string {
	return map[string]string{"Referer": rr.DefaultWebReferer}
}

func (s *stubRRService) resolveSnapshot() []rrResolveCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]rrResolveCall(nil), s.resolveCalls...)
}

func (s *stubRRService) dramaPageSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.dramaPageCalls...)
}

func (s *stubRRService) savedHistorySnapshot() []rr.HistoryItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]rr.HistoryItem(nil), s.savedHistory...)
}

func newRRTestApp(t *testing.T, svc rr.Service, openFn func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error)) (*app, *ui.Tester, *biliOpenedPlayers) {
	t.Helper()
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	opened := &biliOpenedPlayers{}
	if openFn == nil {
		openFn = func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
			fp := &fakeHGVideoPlayer{
				url:    rawURL,
				opts:   opts,
				dur:    45 * time.Minute,
				volume: 1,
				speed:  1,
			}
			opened.add(fp)
			return players{vp: fp}, nil
		}
	}
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: settingsPath,
		volume:       1,
		newRRService: func(rr.Config) rr.Service { return svc },
		openRRStream: openFn,
	})
	a.openHubLog()
	tt := newTester(a)
	t.Cleanup(func() { a.rrClose() })
	return a, tt, opened
}

func waitRRPost(t *testing.T, a *app, tt *ui.Tester, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for {
			select {
			case fn := <-a.posted:
				fn()
			default:
				goto drained
			}
		}
	drained:
		if tt != nil {
			tt.Frame()
		}
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for MyRenren async state")
}

func TestRRModeSwitchPersistenceAndSuspend(t *testing.T) {
	t.Parallel()
	initCalls := 0
	svc := &stubRRService{
		dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
			return rr.DramaDetail{
				Drama: rr.Drama{ID: dramaID, Title: "绝命毒师"},
				Episodes: []rr.Episode{
					{ID: "ep1", SID: "438434", EpisodeNo: 1, Title: "试播集"},
				},
				InitialPlay: &rr.Playback{
					DramaID:    dramaID,
					EpisodeSID: "438434",
					Quality:    "HD",
					URL:        "https://cdn.example/ep1.mp4",
					Duration:   45 * time.Minute,
				},
			}, nil
		},
	}

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	opened := &biliOpenedPlayers{}
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: settingsPath,
		volume:       1,
		newRRService: func(rr.Config) rr.Service {
			initCalls++
			return svc
		},
		openRRStream: func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
			fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 45 * time.Minute, volume: 1, speed: 1}
			opened.add(fp)
			return players{vp: fp}, nil
		},
	})
	a.openHubLog()
	tt := newTester(a)
	t.Cleanup(func() { a.rrClose() })

	// Lazy initialization: staying in Douyin mode must not touch MyRenren.
	tt.Frame()
	if a.rr != nil || initCalls != 0 {
		t.Fatalf("expected lazy RR init in Douyin mode, got rr=%v calls=%d", a.rr, initCalls)
	}

	// Switch to MyRenren and verify branding, palette, and persisted settings.
	a.switchMode(modeRenren)
	if a.mode != modeRenren {
		t.Fatalf("mode = %v, want modeRenren", a.mode)
	}
	if got := a.windowTitle(); got != "MyRenren" {
		t.Fatalf("windowTitle = %q, want MyRenren", got)
	}
	if got := a.brandLogo(); got != renrenLogo {
		t.Fatalf("brandLogo = %v, want renrenLogo", got)
	}
	if p := paletteFor(true, modeRenren); p.accent != renrenAccent {
		t.Fatalf("dark accent = %v, want %v", p.accent, renrenAccent)
	}
	if p := paletteFor(false, modeRenren); p.accent != renrenAccent {
		t.Fatalf("light accent = %v, want %v", p.accent, renrenAccent)
	}
	if initCalls != 1 {
		t.Fatalf("initCalls = %d, want 1", initCalls)
	}

	flushTestSettings(t, a)
	reloaded := &app{}
	reloaded.loadSettings(settingsPath)
	if reloaded.mode != modeRenren {
		t.Fatalf("reloaded mode = %v, want modeRenren", reloaded.mode)
	}

	// Start playback, advance position, then switch away to Douyin.
	a.rrOpenDrama(rr.Drama{ID: "58458", Title: "绝命毒师"})
	waitRRPost(t, a, tt, func() bool {
		return opened.len() == 1 && a.rr.player != nil && a.rr.player.pl.vp != nil
	})
	fp0 := opened.at(0)
	fp0.setPos(75 * time.Second)

	a.switchMode(modeDouyin)
	tt.Frame()
	if a.rr.player.pl.vp != nil {
		t.Fatal("expected switchMode(modeDouyin) to suspend and release active RR player")
	}
	fp0.mu.Lock()
	closed0 := fp0.closed
	fp0.mu.Unlock()
	if !closed0 {
		t.Fatal("expected released video player to be closed")
	}
	if top := a.rr.top(); top == nil || top.kind != rrPagePlayer {
		t.Fatalf("expected player page preserved on stack, top=%+v", top)
	}
	if a.rr.player.resume != 75*time.Second {
		t.Fatalf("saved resume = %v, want 1m15s", a.rr.player.resume)
	}
	if recent := a.hub.Recent(1); len(recent) != 1 || recent[0].Source != hub.Renren || recent[0].Progress != 75*time.Second {
		t.Fatalf("hub checkpoint on suspend = %+v", recent)
	}

	// Returning to MyRenren resumes playback from the saved position.
	a.switchMode(modeRenren)
	waitRRPost(t, a, tt, func() bool {
		return opened.len() == 2 && a.rr.player != nil && a.rr.player.pl.vp != nil
	})
	fp1 := opened.at(1)
	if got := fp1.Position(); got != 75*time.Second {
		t.Fatalf("resumed player position = %v, want 1m15s", got)
	}
}

// The 短剧 channel is a 猜你喜欢 flow and nothing else: its dramas show on
// entry, and 加载更多 goes on from where the last batch ended.
func TestRRHomeShowsInfoFlowChannel(t *testing.T) {
	t.Parallel()
	var asked []int
	svc := &stubRRService{
		categoriesFn: func(context.Context) ([]rr.Channel, error) {
			return []rr.Channel{{ID: "4495", Name: "短剧", Position: "CHANNEL_PLAYLET"}}, nil
		},
		homePageFn: func(_ context.Context, _ string, pageNum int) (rr.HomePage, error) {
			return rr.HomePage{Page: pageNum, Flow: &rr.InfoFlow{ComponentID: "6972", Name: "猜你喜欢", Playlet: true}}, nil
		},
		recommendFlowFn: func(_ context.Context, flow rr.InfoFlow, position int) (rr.FlowPage, error) {
			if flow.ComponentID != "6972" || !flow.Playlet {
				t.Errorf("flow = %+v", flow)
			}
			asked = append(asked, position)
			if position == 0 {
				return rr.FlowPage{Items: []rr.Drama{{ID: "61481", Title: "阎王出山", DramaType: "PLAYLET"}}, Next: 20, HasMore: true}, nil
			}
			return rr.FlowPage{Items: []rr.Drama{{ID: "61482", Title: "千金归来", DramaType: "PLAYLET"}}, Next: 40}, nil
		},
	}
	a, tt, _ := newRRTestApp(t, svc, nil)
	a.switchMode(modeRenren)
	waitRRPost(t, a, tt, func() bool { return tt.HasText("阎王出山") })
	if !tt.HasText("猜你喜欢") || tt.HasText("该频道暂无推荐内容") {
		t.Fatalf("短剧 channel texts = %q", tt.Texts())
	}
	if err := tt.Click("加载更多"); err != nil {
		t.Fatal(err)
	}
	waitRRPost(t, a, tt, func() bool { return tt.HasText("千金归来") && tt.HasText("已展示全部推荐内容") })
	if len(asked) != 2 || asked[0] != 0 || asked[1] != 20 {
		t.Fatalf("flow positions asked = %v, want [0 20]", asked)
	}
}

func TestRRBrowseHomeFilterRankAndSearch(t *testing.T) {
	t.Parallel()
	svc := &stubRRService{
		categoriesFn: func(context.Context) ([]rr.Channel, error) {
			return []rr.Channel{
				{ID: "ch-rec", Name: "精选", Position: "RECOMMEND"},
				{ID: "ch-us", Name: "美剧", Position: "US"},
			}, nil
		},
		homePageFn: func(_ context.Context, position string, pageNum int) (rr.HomePage, error) {
			return rr.HomePage{
				Page:    pageNum,
				HasMore: false,
				Banners: []rr.Banner{
					{ID: "bn1", DramaID: "58458", Title: "首页巨幕热播"},
				},
				Sections: []rr.Section{
					{
						ID:   "sec-hot",
						Name: "本周必看美剧",
						Items: []rr.Drama{
							{ID: "58458", Title: "绝命毒师", Area: "美国", Year: "2008", Score: "9.7"},
						},
					},
				},
			}, nil
		},
		filterPanelFn: func(context.Context) ([]rr.FilterRow, error) {
			return []rr.FilterRow{
				{
					Type: "dramaType",
					Name: "类型",
					Options: []rr.FilterOption{
						{Name: "全部", Value: ""},
						{Name: "电视剧", Value: "TV"},
					},
				},
				{
					Type: "area",
					Name: "地区",
					Options: []rr.FilterOption{
						{Name: "全部", Value: ""},
						{Name: "美国", Value: "美国"},
					},
				},
			}, nil
		},
		filterSearchFn: func(_ context.Context, q rr.FilterQuery) (rr.Page[rr.Drama], error) {
			if q.Area == "美国" {
				return rr.Page[rr.Drama]{
					Items: []rr.Drama{{ID: "60002", Title: "风骚律师", Area: "美国"}},
				}, nil
			}
			return rr.Page[rr.Drama]{
				Items: []rr.Drama{{ID: "60001", Title: "黑镜", Area: "英国"}},
			}, nil
		},
		rankHomeFn: func(context.Context) ([]rr.RankContainer, error) {
			return []rr.RankContainer{
				{
					ID:   1,
					Name: "热播榜",
					Boards: []rr.RankBoard{
						{ID: 101, Name: "全部热播"},
						{ID: 102, Name: "美剧热播"},
					},
				},
			}, nil
		},
		rankListFn: func(_ context.Context, topID int64, _, _ int) (rr.Page[rr.Drama], error) {
			if topID == 102 {
				return rr.Page[rr.Drama]{
					Items: []rr.Drama{{ID: "70002", Title: "权力的游戏"}},
				}, nil
			}
			return rr.Page[rr.Drama]{
				Items: []rr.Drama{{ID: "70001", Title: "怪奇物语"}},
			}, nil
		},
		searchFn: func(_ context.Context, keyword, _ string, _ int) (rr.Page[rr.Drama], error) {
			return rr.Page[rr.Drama]{
				Items: []rr.Drama{
					{ID: "58458", Title: "绝命毒师 第一季"},
					{ID: "58458", Title: "绝命毒师 重复条目"},
					{ID: "58459", Title: "绝命毒师 第二季"},
				},
			}, nil
		},
	}

	a, tt, _ := newRRTestApp(t, svc, nil)
	a.switchMode(modeRenren)

	// Home: channels + banners + shelves load via rrEnsureActiveLoaded.
	waitRRPost(t, a, tt, func() bool {
		if !a.rr.chanLoaded || len(a.rr.channels) != 2 {
			return false
		}
		feed := a.rr.homeFeed(rrChannelFeedKey(a.rr.channels[0]))
		return feed.loaded && len(feed.banners) == 1 && len(feed.sections) == 1
	})
	if !tt.HasText("本周必看美剧") || !tt.HasText("绝命毒师") {
		t.Fatalf("expected home shelf rendered, texts=%q", tt.Texts())
	}

	// Filter: panel + initial search results, then re-query on filter selection.
	a.rrSelectRoot(rrRootFilter)
	waitRRPost(t, a, tt, func() bool {
		return a.rr.filterLoaded && a.rr.filterList.loaded && len(a.rr.filterList.items) == 1
	})
	if got := a.rr.filterList.items[0].Title; got != "黑镜" {
		t.Fatalf("initial filter result = %q, want 黑镜", got)
	}
	a.rrSelectFilterOption("area", "美国")
	waitRRPost(t, a, tt, func() bool {
		return a.rr.filterList.loaded && len(a.rr.filterList.items) == 1 && a.rr.filterList.items[0].Title == "风骚律师"
	})

	// Rank: two-level containers + active board list, plus switching sub-board.
	a.rrSelectRoot(rrRootRank)
	waitRRPost(t, a, tt, func() bool {
		return a.rr.rankLoaded && len(a.rr.rankContainers) == 1 &&
			a.rr.rankList(101).loaded && len(a.rr.rankList(101).items) == 1
	})
	if got := a.rr.rankList(101).items[0].Title; got != "怪奇物语" {
		t.Fatalf("board 101 item = %q, want 怪奇物语", got)
	}
	a.rrSelectRankBoard(1)
	waitRRPost(t, a, tt, func() bool {
		return a.rr.rankList(102).loaded && len(a.rr.rankList(102).items) == 1
	})
	if got := a.rr.rankList(102).items[0].Title; got != "权力的游戏" {
		t.Fatalf("board 102 item = %q, want 权力的游戏", got)
	}

	// Search: pushes search page, records in shared hub, deduplicates results by drama ID.
	a.rrSearch("绝命毒师")
	waitRRPost(t, a, tt, func() bool {
		top := a.rr.top()
		return top != nil && top.kind == rrPageSearch && top.search.loaded
	})
	top := a.rr.top()
	if top.query != "绝命毒师" || len(top.search.items) != 2 {
		t.Fatalf("search page = query:%q items:%+v, want 2 deduplicated items", top.query, top.search.items)
	}
	if top.search.items[0].ID != "58458" || top.search.items[1].ID != "58459" {
		t.Fatalf("unexpected deduplicated search IDs: %+v", top.search.items)
	}
	searches := a.hub.Searches(5)
	if len(searches) == 0 || searches[0].Text != "绝命毒师" || searches[0].Source != hub.Renren {
		t.Fatalf("hub searches = %+v, want 绝命毒师 from renren", searches)
	}
	if !tt.HasText("绝命毒师 第一季") {
		t.Fatalf("expected search card rendered, texts=%q", tt.Texts())
	}
}

func TestRRZeroRedundantResolvePlayAndCDNFailover(t *testing.T) {
	t.Parallel()
	t.Run("InitialPlaySkipsResolvePlay", func(t *testing.T) {
		svc := &stubRRService{
			dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
				return rr.DramaDetail{
					Drama: rr.Drama{ID: dramaID, Title: "绝命毒师"},
					Episodes: []rr.Episode{
						{ID: "1", SID: "438434", EpisodeNo: 1, Title: "第1集"},
					},
					InitialPlay: &rr.Playback{
						DramaID:    dramaID,
						EpisodeSID: "438434",
						Quality:    "HD",
						URL:        "https://cdn-primary.example/438434.mp4",
						Duration:   45 * time.Minute,
						Headers:    map[string]string{"X-Test": "1"},
					},
				}, nil
			},
		}

		a, tt, opened := newRRTestApp(t, svc, nil)
		a.switchMode(modeRenren)
		a.rrOpenDrama(rr.Drama{ID: "58458", Title: "绝命毒师"})

		waitRRPost(t, a, tt, func() bool {
			return opened.len() == 1 && a.rr.player != nil && a.rr.player.pl.vp != nil
		})
		if got := svc.dramaPageSnapshot(); len(got) != 1 || got[0] != "58458" {
			t.Fatalf("DramaPage calls = %v, want [58458]", got)
		}
		if got := svc.resolveSnapshot(); len(got) != 0 {
			t.Fatalf("expected zero ResolvePlay calls when InitialPlay succeeds, got %+v", got)
		}
		fp := opened.at(0)
		if fp.url != "https://cdn-primary.example/438434.mp4" {
			t.Fatalf("opened URL = %q, want primary InitialPlay URL", fp.url)
		}
		if fp.opts.Headers["Referer"] != rr.DefaultWebReferer || fp.opts.Headers["X-Test"] != "1" {
			t.Fatalf("merged headers = %+v", fp.opts.Headers)
		}
	})

	t.Run("CDNFailoverRetriesOnceWithAliCDN", func(t *testing.T) {
		svc := &stubRRService{
			dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
				return rr.DramaDetail{
					Drama: rr.Drama{ID: dramaID, Title: "绝命毒师"},
					Episodes: []rr.Episode{
						{ID: "1", SID: "438434", EpisodeNo: 1},
					},
					InitialPlay: &rr.Playback{
						DramaID:    dramaID,
						EpisodeSID: "438434",
						Quality:    "HD",
						URL:        "https://cdn-primary.example/438434.mp4",
						Duration:   45 * time.Minute,
					},
				}, nil
			},
			resolvePlayFn: func(_ context.Context, dramaID, epSID, quality string, retryAliCDN bool) (rr.Playback, error) {
				if !retryAliCDN {
					return rr.Playback{}, errors.New("expected retryAliCDN=true")
				}
				return rr.Playback{
					DramaID:    dramaID,
					EpisodeSID: epSID,
					Quality:    quality,
					URL:        "https://cdn-ali.example/438434.mp4",
					Duration:   45 * time.Minute,
				}, nil
			},
		}

		var openMu sync.Mutex
		var attempted []string
		opened := &biliOpenedPlayers{}
		a, tt, _ := newRRTestApp(t, svc, func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
			openMu.Lock()
			attempted = append(attempted, rawURL)
			attemptNo := len(attempted)
			openMu.Unlock()
			if attemptNo == 1 {
				return players{}, errors.New("403 forbidden")
			}
			fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 45 * time.Minute, volume: 1, speed: 1}
			opened.add(fp)
			return players{vp: fp}, nil
		})
		a.switchMode(modeRenren)
		a.rrOpenDrama(rr.Drama{ID: "58458", Title: "绝命毒师"})

		waitRRPost(t, a, tt, func() bool {
			return opened.len() == 1 && a.rr.player != nil && a.rr.player.pl.vp != nil && !a.rr.player.loading
		})
		if a.rr.player.errMsg != "" {
			t.Fatalf("unexpected player error after CDN failover: %q", a.rr.player.errMsg)
		}
		if a.rr.player.pb.URL != "https://cdn-ali.example/438434.mp4" {
			t.Fatalf("active URL = %q, want ali CDN URL", a.rr.player.pb.URL)
		}
		calls := svc.resolveSnapshot()
		if len(calls) != 1 || !calls[0].retryAliCDN || calls[0].dramaID != "58458" || calls[0].episodeSID != "438434" {
			t.Fatalf("ResolvePlay calls = %+v, want single retryAliCDN=true failover call", calls)
		}
		openMu.Lock()
		gotAttempts := append([]string(nil), attempted...)
		openMu.Unlock()
		if len(gotAttempts) != 2 || gotAttempts[0] != "https://cdn-primary.example/438434.mp4" || gotAttempts[1] != "https://cdn-ali.example/438434.mp4" {
			t.Fatalf("stream attempts = %v", gotAttempts)
		}
	})
}

func TestRRQualityGatingVIPPreRollAndWebRestriction(t *testing.T) {
	t.Parallel()
	t.Run("QualityGatingAndPlayableSwitch", func(t *testing.T) {
		qSD := rr.QualityOption{Code: "SD", Label: "标清", CanPlay: true}
		qLogin := rr.QualityOption{Code: "HD", Label: "高清", CanPlay: false, CanShowLogin: true}
		qVIP := rr.QualityOption{Code: "AI4K", Label: "4K", CanPlay: false, CanShowVip: true}
		qPlayable := rr.QualityOption{Code: "AI_OD", Label: "超清", CanPlay: true}

		svc := &stubRRService{
			dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
				return rr.DramaDetail{
					Drama:    rr.Drama{ID: dramaID, Title: "绝命毒师"},
					Episodes: []rr.Episode{{ID: "1", SID: "438434", EpisodeNo: 1}},
					InitialPlay: &rr.Playback{
						DramaID:    dramaID,
						EpisodeSID: "438434",
						Quality:    "SD",
						URL:        "https://cdn.example/sd.mp4",
						Duration:   45 * time.Minute,
						Qualities:  []rr.QualityOption{qSD, qLogin, qVIP, qPlayable},
					},
				}, nil
			},
			resolvePlayFn: func(_ context.Context, dramaID, epSID, quality string, _ bool) (rr.Playback, error) {
				return rr.Playback{
					DramaID:    dramaID,
					EpisodeSID: epSID,
					Quality:    quality,
					URL:        "https://cdn.example/" + strings.ToLower(quality) + ".mp4",
					Duration:   45 * time.Minute,
					Qualities:  []rr.QualityOption{qSD, qLogin, qVIP, qPlayable},
				}, nil
			},
		}

		a, tt, opened := newRRTestApp(t, svc, nil)
		a.switchMode(modeRenren)
		a.rrOpenDrama(rr.Drama{ID: "58458", Title: "绝命毒师"})
		waitRRPost(t, a, tt, func() bool {
			return opened.len() == 1 && a.rr.player != nil && a.rr.player.pl.vp != nil
		})
		rp := a.rr.player
		opened.at(0).setPos(40 * time.Second)

		// Login-gated quality while signed out opens login modal instead of calling ResolvePlay.
		a.rrSetQuality(rp, qLogin)
		if !a.rr.loginOpen {
			t.Fatal("expected login modal opened for CanShowLogin quality while signed out")
		}
		if len(svc.resolveSnapshot()) != 0 {
			t.Fatalf("unexpected ResolvePlay for login-gated quality: %+v", svc.resolveSnapshot())
		}
		a.rrCloseLogin()

		// VIP-gated quality while non-VIP sets toast without calling ResolvePlay.
		a.toast = ""
		a.rrSetQuality(rp, qVIP)
		if a.rr.loginOpen {
			t.Fatal("VIP-gated quality should not open login modal")
		}
		if !strings.Contains(a.toast, "VIP") {
			t.Fatalf("expected VIP toast, got %q", a.toast)
		}
		if len(svc.resolveSnapshot()) != 0 {
			t.Fatalf("unexpected ResolvePlay for VIP-gated quality: %+v", svc.resolveSnapshot())
		}

		// Playable quality calls ResolvePlay with that quality code and preserves playback position.
		a.rrSetQuality(rp, qPlayable)
		waitRRPost(t, a, tt, func() bool {
			return opened.len() == 2 && rp.pl.vp != nil && rp.pb.Quality == "AI_OD"
		})
		calls := svc.resolveSnapshot()
		if len(calls) != 1 || calls[0].quality != "AI_OD" || calls[0].retryAliCDN {
			t.Fatalf("ResolvePlay calls = %+v, want single AI_OD call", calls)
		}
		if got := opened.at(1).Position(); got != 40*time.Second {
			t.Fatalf("position after quality switch = %v, want 40s", got)
		}
	})

	t.Run("VIPPreRollSkip", func(t *testing.T) {
		makeSvc := func(vip bool) *stubRRService {
			return &stubRRService{
				loggedIn: true,
				account:  rr.Account{ID: "u1", Nickname: "会员测试", IsVIP: vip},
				dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
					return rr.DramaDetail{
						Drama:    rr.Drama{ID: dramaID, Title: "带贴片剧集"},
						Episodes: []rr.Episode{{ID: "1", SID: "438434", EpisodeNo: 1}},
						InitialPlay: &rr.Playback{
							DramaID:        dramaID,
							EpisodeSID:     "438434",
							Quality:        "HD",
							URL:            "https://cdn.example/preroll.mp4",
							Duration:       45 * time.Minute,
							StartingLength: 18 * time.Second,
						},
					}, nil
				},
			}
		}

		// VIP skips baked-in pre-roll when starting fresh.
		aVIP, ttVIP, openedVIP := newRRTestApp(t, makeSvc(true), nil)
		aVIP.switchMode(modeRenren)
		aVIP.rrOpenDrama(rr.Drama{ID: "58458"})
		waitRRPost(t, aVIP, ttVIP, func() bool {
			return openedVIP.len() == 1 && aVIP.rr.player != nil && aVIP.rr.player.pl.vp != nil
		})
		if !aVIP.rr.player.skippedAd || openedVIP.at(0).Position() != 18*time.Second {
			t.Fatalf("VIP pre-roll skip failed: skippedAd=%v pos=%v", aVIP.rr.player.skippedAd, openedVIP.at(0).Position())
		}

		// Non-VIP starts from 0 without skipping.
		aFree, ttFree, openedFree := newRRTestApp(t, makeSvc(false), nil)
		aFree.switchMode(modeRenren)
		aFree.rrOpenDrama(rr.Drama{ID: "58458"})
		waitRRPost(t, aFree, ttFree, func() bool {
			return openedFree.len() == 1 && aFree.rr.player != nil && aFree.rr.player.pl.vp != nil
		})
		if aFree.rr.player.skippedAd || openedFree.at(0).Position() != 0 {
			t.Fatalf("non-VIP should not skip pre-roll: skippedAd=%v pos=%v", aFree.rr.player.skippedAd, openedFree.at(0).Position())
		}
	})

	t.Run("AuthorityRestrictedTrailerFallback", func(t *testing.T) {
		svc := &stubRRService{
			dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
				return rr.DramaDetail{
					Drama:               rr.Drama{ID: dramaID, Title: "网页受限电影"},
					AuthorityRestricted: 2,
					Trailers: []rr.Trailer{
						{ID: "tr1", Title: "官方预告片", URL: "https://cdn.example/trailer.mp4", Duration: 2 * time.Minute},
					},
				}, nil
			},
		}

		a, tt, opened := newRRTestApp(t, svc, nil)
		a.switchMode(modeRenren)
		a.rrOpenDrama(rr.Drama{ID: "99001", Title: "网页受限电影"})

		waitRRPost(t, a, tt, func() bool {
			return opened.len() == 1 && a.rr.player != nil && a.rr.player.pl.vp != nil
		})
		rp := a.rr.player
		if !rp.playingTrailer || rp.trailerTitle != "官方预告片" {
			t.Fatalf("expected trailer fallback, playingTrailer=%v title=%q", rp.playingTrailer, rp.trailerTitle)
		}
		if opened.at(0).url != "https://cdn.example/trailer.mp4" {
			t.Fatalf("trailer URL = %q, want https://cdn.example/trailer.mp4", opened.at(0).url)
		}
		if len(svc.resolveSnapshot()) != 0 {
			t.Fatalf("expected zero ResolvePlay calls for trailer fallback, got %+v", svc.resolveSnapshot())
		}
		if !tt.HasText("该片源在网页端受限，仅提供预告片") {
			t.Fatalf("expected restricted banner rendered, texts=%q", tt.Texts())
		}

		// Restricted drama without any trailer surfaces an error without opening a stream.
		svcNoTr := &stubRRService{
			dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
				return rr.DramaDetail{
					Drama:               rr.Drama{ID: dramaID, Title: "无预告受限剧"},
					AuthorityRestricted: 2,
				}, nil
			},
		}
		aNo, ttNo, openedNo := newRRTestApp(t, svcNoTr, nil)
		aNo.switchMode(modeRenren)
		aNo.rrOpenDrama(rr.Drama{ID: "99002", Title: "无预告受限剧"})
		waitRRPost(t, aNo, ttNo, func() bool {
			return aNo.rr.player != nil && aNo.rr.player.detailLoaded
		})
		if aNo.rr.player.playingTrailer || openedNo.len() != 0 || aNo.rr.player.errMsg == "" {
			t.Fatalf("expected error without stream, playingTrailer=%v opened=%d err=%q",
				aNo.rr.player.playingTrailer, openedNo.len(), aNo.rr.player.errMsg)
		}
	})
}

func TestRRSkipIntroOutro(t *testing.T) {
	play := func(id, sid string) rr.Playback {
		return rr.Playback{DramaID: id, EpisodeSID: sid, URL: "https://cdn.example/" + sid + ".mp4", OpeningLength: 82 * time.Second}
	}
	svc := &stubRRService{
		dramaPageFn: func(_ context.Context, id, _ string, _ bool) (rr.DramaDetail, error) {
			first := play(id, "a")
			return rr.DramaDetail{Drama: rr.Drama{ID: id}, InitialPlay: &first,
				Episodes: []rr.Episode{{SID: "a", EpisodeNo: 1}, {SID: "b", EpisodeNo: 2}}}, nil
		},
		resolvePlayFn: func(_ context.Context, id, sid, _ string, _ bool) (rr.Playback, error) {
			return play(id, sid), nil
		},
	}
	a, tt, opened := newRRTestApp(t, svc, nil)
	a.switchMode(modeRenren)
	d := rr.Drama{ID: "series", Title: "追剧"}
	open := func(resume time.Duration) {
		a.rrOpenDramaAt(d, "a", 1, resume)
		waitRRPost(t, a, tt, func() bool { return a.rr.player.pl.vp != nil })
	}
	set := func(labels ...string) {
		t.Helper()
		bar, _ := tt.Find("进度")
		tt.Move(bar.X+10, bar.Y+bar.H/2)
		tt.Advance(5 * time.Second) // allow the stacked skip notices to clear the toolbar
		tt.Frame()
		for _, label := range append([]string{"片头片尾"}, labels...) {
			if err := tt.Click(label); err != nil {
				t.Fatalf("click %s: %v", label, err)
			}
			tt.Frame()
		}
	}
	open(0)
	opened.at(0).setPos(47 * time.Second)
	tt.Frame()
	set("片尾 90s", "以当前进度设为片头（0:47）")
	open(0)
	if got := opened.at(1).Position(); got != 47*time.Second {
		t.Fatalf("reopened at %v, want saved intro instead of server length", got)
	}
	tt.Frame()
	opened.at(1).setPos(44 * time.Minute)
	waitRRPost(t, a, tt, func() bool { return a.rr.player.epIdx == 1 && a.rr.player.pl.vp != nil })
	if got := opened.at(2).Position(); got != 47*time.Second {
		t.Fatalf("next episode started at %v", got)
	}
	open(12 * time.Second)
	if got := opened.at(3).Position(); got != 12*time.Second {
		t.Fatalf("resume inside intro was overridden: %v", got)
	}
	set("使用平台片头时长（1:22）")
	open(0)
	if got := opened.at(4).Position(); got != 82*time.Second {
		t.Fatalf("provider intro started at %v", got)
	}
	set("清除片头片尾设置")
	open(0)
	if got := opened.at(5).Position(); got != 0 {
		t.Fatalf("cleared intro still active: %v", got)
	}
}

func TestRREpisodeStepDanmakuCommentsAndCheckpoint(t *testing.T) {
	t.Parallel()
	svc := &stubRRService{
		dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
			return rr.DramaDetail{
				Drama: rr.Drama{ID: dramaID, Title: "绝命毒师"},
				Episodes: []rr.Episode{
					{ID: "1", SID: "438434", EpisodeNo: 1, Title: "第一集"},
					{ID: "2", SID: "438435", EpisodeNo: 2, Title: "第二集"},
				},
				InitialPlay: &rr.Playback{
					DramaID:    dramaID,
					EpisodeSID: "438434",
					Quality:    "HD",
					URL:        "https://cdn.example/ep1.mp4",
					Duration:   45 * time.Minute,
				},
			}, nil
		},
		resolvePlayFn: func(_ context.Context, dramaID, epSID, quality string, _ bool) (rr.Playback, error) {
			return rr.Playback{
				DramaID:    dramaID,
				EpisodeSID: epSID,
				Quality:    rrFirstNonEmpty(quality, "HD"),
				URL:        "https://cdn.example/" + epSID + ".mp4",
				Duration:   46 * time.Minute,
			}, nil
		},
		danmakuFn: func(_ context.Context, epSID string, choiceOnly bool) ([]rr.Danmaku, error) {
			if choiceOnly {
				return []rr.Danmaku{
					{ID: "dm-c1", At: 5 * time.Second, Text: "精选高能名场面"},
				}, nil
			}
			return []rr.Danmaku{
				{ID: "dm-2", At: 20 * time.Second, Text: "老白太狠了-" + epSID},
				{ID: "dm-1", At: 3 * time.Second, Text: "前排打卡-" + epSID},
			}, nil
		},
		commentsFn: func(_ context.Context, _ string, _, _ int, sort string) (rr.CommentPage, error) {
			if sort == "createTime" {
				return rr.CommentPage{
					Total: 2,
					Items: []rr.Comment{
						{ID: "c-new-1", Author: "新观众", Content: "刚刷完最新评论", ReplyCount: 2},
					},
				}, nil
			}
			return rr.CommentPage{
				Total: 2,
				Items: []rr.Comment{
					{ID: "c-hot-1", Author: "热评王", Content: "神剧天花板", ReplyCount: 1},
				},
			}, nil
		},
		commentRepliesFn: func(_ context.Context, commentID string, _, _ int) (rr.CommentPage, error) {
			return rr.CommentPage{
				Items: []rr.Comment{
					{ID: "rep-1", Author: "楼中楼网友", Content: "同意 " + commentID},
				},
			}, nil
		},
	}

	a, tt, opened := newRRTestApp(t, svc, nil)
	a.switchMode(modeRenren)
	a.rrOpenDrama(rr.Drama{ID: "58458", Title: "绝命毒师"})

	waitRRPost(t, a, tt, func() bool {
		rp := a.rr.player
		return opened.len() == 1 && rp != nil && rp.pl.vp != nil &&
			rp.dmLoaded && rp.comments != nil && rp.comments.loaded
	})
	rp := a.rr.player

	// Initial danmaku loaded with choiceOnly=false and sorted chronologically.
	if rp.dmChoiceOnly || len(rp.danmaku) != 2 || rp.danmaku[0].At != 3*time.Second || rp.danmaku[1].At != 20*time.Second {
		t.Fatalf("initial danmaku = choice:%v items:%+v", rp.dmChoiceOnly, rp.danmaku)
	}
	// Toggle danmaku to curated (choiceOnly=true), then back to all.
	a.rrSetDanmakuChoice(rp, true)
	waitRRPost(t, a, tt, func() bool {
		return rp.dmLoaded && rp.dmChoiceOnly && len(rp.danmaku) == 1 && rp.danmaku[0].Text == "精选高能名场面"
	})
	a.rrSetDanmakuChoice(rp, false)
	waitRRPost(t, a, tt, func() bool {
		return rp.dmLoaded && !rp.dmChoiceOnly && len(rp.danmaku) == 2
	})

	// Comments loaded with default sort "likeCount"; switch to "createTime" via drawer UI and expand replies.
	if rp.comments.sort != "likeCount" || len(rp.comments.items) != 1 || rp.comments.items[0].ID != "c-hot-1" {
		t.Fatalf("initial comments = sort:%q items:%+v", rp.comments.sort, rp.comments.items)
	}
	rp.drawerOpen = true
	rp.drawerTab = rrPlayerTabComments
	tt.Frame()
	if err := tt.Click("最新"); err != nil {
		t.Fatalf("click 最新 sort: %v, texts=%q", err, tt.Texts())
	}
	waitRRPost(t, a, tt, func() bool {
		return rp.comments.loaded && rp.comments.sort == "createTime" && len(rp.comments.items) == 1 && rp.comments.items[0].ID == "c-new-1"
	})
	if err := tt.Click("共 2 条回复 ›"); err != nil {
		t.Fatalf("click reply thread: %v, texts=%q", err, tt.Texts())
	}
	waitRRPost(t, a, tt, func() bool {
		th := rp.comments.threads["c-new-1"]
		return th != nil && th.open && th.loaded && len(th.items) == 1
	})
	if !tt.HasText("同意 c-new-1") {
		t.Fatalf("expected expanded reply rendered, texts=%q", tt.Texts())
	}

	// Step to next episode: calls ResolvePlay and reloads danmaku for ep2 SID.
	a.rrStepEpisode(1)
	waitRRPost(t, a, tt, func() bool {
		return opened.len() == 2 && rp.epIdx == 1 && rp.pl.vp != nil && rp.dmLoaded &&
			len(rp.danmaku) == 2 && strings.HasSuffix(rp.danmaku[0].Text, "438435")
	})
	rCalls := svc.resolveSnapshot()
	if len(rCalls) != 1 || rCalls[0].dramaID != "58458" || rCalls[0].episodeSID != "438435" {
		t.Fatalf("ResolvePlay calls after rrStepEpisode(1) = %+v", rCalls)
	}

	// Checkpoint while signed out: writes hub.Renren locally, does NOT call SaveHistory.
	fp2 := opened.at(1)
	fp2.setPos(125 * time.Second)
	a.rrCheckpoint(true)
	hubItems := a.hub.Recent(5)
	if len(hubItems) != 1 {
		t.Fatalf("hub items = %+v, want 1", hubItems)
	}
	if it := hubItems[0]; it.Source != hub.Renren || it.ID != "58458" || it.Episode != 2 || it.Ref != 438435 || it.Progress != 125*time.Second {
		t.Fatalf("hub checkpoint item = %+v", it)
	}
	if hist := svc.savedHistorySnapshot(); len(hist) != 0 {
		t.Fatalf("expected no cloud SaveHistory while signed out, got %+v", hist)
	}

	// Checkpoint while signed in: updates local hub AND reports to svc.SaveHistory.
	a.rr.signedIn = true
	fp2.setPos(140 * time.Second)
	a.rrCheckpoint(true)
	waitRRPost(t, a, tt, func() bool {
		return len(svc.savedHistorySnapshot()) == 1
	})
	saved := svc.savedHistorySnapshot()[0]
	if saved.DramaID != "58458" || saved.EpisodeSID != "438435" || saved.EpisodeNo != 2 || saved.Position != 140*time.Second {
		t.Fatalf("cloud SaveHistory item = %+v", saved)
	}
	if it := a.hub.Recent(1)[0]; it.Progress != 140*time.Second {
		t.Fatalf("updated hub checkpoint progress = %v, want 2m20s", it.Progress)
	}
}

func TestRRAuthSMSCaptchaQRAndWebLogin(t *testing.T) {
	t.Parallel()
	t.Run("SMSLoginWithCaptchaRetryAndPlayerRefresh", func(t *testing.T) {
		var mu sync.Mutex
		var sendCalls []string
		var loginMobile, loginCode string

		svc := &stubRRService{
			dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
				return rr.DramaDetail{
					Drama: rr.Drama{ID: dramaID, Title: "绝命毒师"},
					Episodes: []rr.Episode{
						{ID: "1", SID: "438434", EpisodeNo: 1, Title: "第一集"},
					},
					InitialPlay: &rr.Playback{
						DramaID:    dramaID,
						EpisodeSID: "438434",
						Quality:    "HD",
						URL:        "https://cdn.example/ep1.mp4",
						Duration:   45 * time.Minute,
					},
				}, nil
			},
			sendSMSCodeFn: func(_ context.Context, mobile, rid string) error {
				mu.Lock()
				sendCalls = append(sendCalls, mobile+":"+rid)
				mu.Unlock()
				if rid == "" {
					return rr.ErrCaptchaRequired
				}
				if rid != "shumei-rid-42" {
					return rr.ErrCaptchaInvalid
				}
				return nil
			},
			loginWithSMSFn: func(_ context.Context, mobile, code string) (rr.Account, error) {
				mu.Lock()
				loginMobile, loginCode = mobile, code
				mu.Unlock()
				return rr.Account{ID: "u-sms", Nickname: "美剧老粉", Mobile: mobile, IsVIP: true}, nil
			},
		}

		a, tt, opened := newRRTestApp(t, svc, nil)
		a.switchMode(modeRenren)
		waitRRPost(t, a, tt, func() bool { return a.rr != nil && a.rr.authChecked })

		// Open a drama at 42s before signing in so we verify post-login refresh.
		a.rrOpenDrama(rr.Drama{ID: "58458", Title: "绝命毒师"})
		waitRRPost(t, a, tt, func() bool {
			return opened.len() == 1 && a.rr.player != nil && a.rr.player.pl.vp != nil
		})
		opened.at(0).setPos(42 * time.Second)

		// Opening login defaults to native SMS sign-in without eagerly calling QRStart
		// and exposes no manual F12 token copy-paste UI.
		a.rrOpenLogin()
		tt.Frame()
		if !a.rr.loginOpen || a.rr.loginMode != rrLoginSMS {
			t.Fatalf("loginOpen=%v mode=%v, want open+rrLoginSMS", a.rr.loginOpen, a.rr.loginMode)
		}
		svc.mu.Lock()
		qrStarts := svc.qrStartCalls
		svc.mu.Unlock()
		if qrStarts != 0 {
			t.Fatalf("expected lazy QRStart on SMS default tab, got %d calls", qrStarts)
		}
		if tt.HasText("网页端 Token 登录") || tt.HasText("F12") {
			t.Fatalf("legacy manual token copy-paste UI should be removed, texts=%q", tt.Texts())
		}

		// Sending SMS without rid triggers ErrCaptchaRequired -> inline Shumei captcha state.
		a.rr.mobileDraft = "+86 138 0013 8000"
		tt.Frame()
		if err := tt.Click("获取验证码"); err != nil {
			t.Fatalf("click 获取验证码: %v, texts=%q", err, tt.Texts())
		}
		waitRRPost(t, a, tt, func() bool {
			return a.rr.captchaOpen && !a.rr.smsSending
		})
		if a.rr.mobileDraft != "13800138000" {
			t.Fatalf("normalized mobileDraft = %q, want 13800138000", a.rr.mobileDraft)
		}
		if !tt.HasText("安全滑块验证") {
			t.Fatalf("expected inline captcha section rendered, texts=%q", tt.Texts())
		}

		// Completing Shumei slider delivers rid and automatically resends SMS.
		a.rrSendSMS("shumei-rid-42")
		waitRRPost(t, a, tt, func() bool {
			return !a.rr.captchaOpen && !a.rr.smsSending && a.rr.smsCountdown == rrSMSCountdownSeconds
		})

		// Submitting SMS code signs in, closes the modal, and refreshes the active player at 42s.
		a.rr.smsCodeDraft = "654321"
		tt.Frame()
		if err := tt.Click("登录"); err != nil {
			t.Fatalf("click 登录: %v, texts=%q", err, tt.Texts())
		}
		waitRRPost(t, a, tt, func() bool {
			return a.rr.signedIn && !a.rr.loginOpen && !a.rr.smsLoggingIn &&
				len(svc.dramaPageSnapshot()) == 2 && opened.len() == 2 &&
				a.rr.player != nil && a.rr.player.pl.vp != nil
		})

		mu.Lock()
		gotCalls := append([]string(nil), sendCalls...)
		gotMob, gotCode := loginMobile, loginCode
		mu.Unlock()
		if len(gotCalls) != 2 || gotCalls[0] != "13800138000:" || gotCalls[1] != "13800138000:shumei-rid-42" {
			t.Fatalf("SendSMSCode calls = %v", gotCalls)
		}
		if gotMob != "13800138000" || gotCode != "654321" {
			t.Fatalf("LoginWithSMS = (%q, %q), want (13800138000, 654321)", gotMob, gotCode)
		}
		if a.rr.account.ID != "u-sms" || !a.rr.account.IsVIP || a.rr.mobileDraft != "" || a.rr.smsCodeDraft != "" {
			t.Fatalf("post-SMS state: account=%+v mobile=%q code=%q", a.rr.account, a.rr.mobileDraft, a.rr.smsCodeDraft)
		}
		if gotPos := opened.at(1).Position(); gotPos != 42*time.Second {
			t.Fatalf("refreshed player resume position = %v, want 42s", gotPos)
		}
	})

	t.Run("QRLoginLazyTabSwitchAndLogout", func(t *testing.T) {
		var pollMu sync.Mutex
		polls := 0
		allowSuccess := make(chan struct{})

		svc := &stubRRService{
			qrStartFn: func(context.Context) (rr.QRSession, error) {
				return rr.QRSession{Mark: "mark-42", Content: "PC_QR_CODE::mark-42"}, nil
			},
			qrPollFn: func(_ context.Context, mark string) (rr.QRPollResult, error) {
				pollMu.Lock()
				polls++
				pollMu.Unlock()
				if mark != "mark-42" {
					return rr.QRPollResult{}, errors.New("unexpected qr mark")
				}
				select {
				case <-allowSuccess:
					return rr.QRPollResult{
						Status:  rr.QRSuccess,
						Message: "登录成功",
						Account: rr.Account{ID: "u88", Nickname: "美剧达人", Level: 6, IsVIP: true},
					}, nil
				default:
					return rr.QRPollResult{Status: rr.QRWaiting, Message: "等待扫码"}, nil
				}
			},
		}

		a, tt, _ := newRRTestApp(t, svc, nil)
		a.switchMode(modeRenren)
		waitRRPost(t, a, tt, func() bool { return a.rr != nil && a.rr.authChecked })

		a.rr.qrPollInterval = 15 * time.Millisecond
		a.rrOpenLogin()
		tt.Frame()
		if err := tt.Click("安卓扫码登录"); err != nil {
			t.Fatalf("click 安卓扫码登录: %v, texts=%q", err, tt.Texts())
		}
		waitRRPost(t, a, tt, func() bool {
			pollMu.Lock()
			gotPolls := polls
			pollMu.Unlock()
			return a.rr.loginOpen && a.rr.loginMode == rrLoginQR &&
				a.rr.qrMark == "mark-42" && a.rr.qrBmp != nil &&
				a.rr.qrStatus == rr.QRWaiting && gotPolls >= 1
		})

		close(allowSuccess)
		waitRRPost(t, a, tt, func() bool {
			return a.rr.signedIn && !a.rr.loginOpen && a.rr.account.ID == "u88"
		})
		if a.rr.account.Nickname != "美剧达人" || !a.rr.account.IsVIP {
			t.Fatalf("unexpected QR account = %+v", a.rr.account)
		}

		a.rrLogout()
		waitRRPost(t, a, tt, func() bool {
			return !a.rr.signedIn && !a.rr.logoutBusy
		})
		if a.rr.account != (rr.Account{}) {
			t.Fatalf("expected cleared account after logout, got %+v", a.rr.account)
		}
		svc.mu.Lock()
		logoutCalls := svc.logoutCalls
		svc.mu.Unlock()
		if logoutCalls != 1 {
			t.Fatalf("logoutCalls = %d, want 1", logoutCalls)
		}
	})

	t.Run("ExtractWebTokenAndInAppWebFallbackMode", func(t *testing.T) {
		now := time.UnixMilli(1700000000000)
		cases := []struct {
			raw  string
			want string
		}{
			{`{"value":"rrtv-json-tok","exp":1700003600000}`, "rrtv-json-tok"},
			{`{"value":"rrtv-expired","exp":1699999000000}`, ""},
			{`{"token":"rrtv-alt-tok"}`, "rrtv-alt-tok"},
			{`"Bearer rrtv-bearer"`, "rrtv-bearer"},
			{`null`, ""},
			{``, ""},
		}
		for _, tc := range cases {
			if got := rrExtractWebTokenAt(tc.raw, now); got != tc.want {
				t.Errorf("rrExtractWebTokenAt(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		}

		a, tt, _ := newRRTestApp(t, &stubRRService{}, nil)
		a.switchMode(modeRenren)
		waitRRPost(t, a, tt, func() bool { return a.rr != nil && a.rr.authChecked })

		a.rrOpenLogin()
		tt.Frame()
		if err := tt.Click("应用内网页登录"); err != nil {
			t.Fatalf("click 应用内网页登录: %v, texts=%q", err, tt.Texts())
		}
		tt.Frame()
		if a.rr.loginMode != rrLoginWeb {
			t.Fatalf("loginMode = %v, want rrLoginWeb", a.rr.loginMode)
		}
		if err := tt.Click("返回手机号登录"); err != nil {
			t.Fatalf("click 返回手机号登录: %v, texts=%q", err, tt.Texts())
		}
		tt.Frame()
		if a.rr.loginMode != rrLoginSMS {
			t.Fatalf("loginMode after back = %v, want rrLoginSMS", a.rr.loginMode)
		}
	})
}

func TestRRHubIntegrationSearchAndOpenItem(t *testing.T) {
	t.Parallel()
	svc := &stubRRService{
		searchFn: func(_ context.Context, keyword, _ string, _ int) (rr.Page[rr.Drama], error) {
			return rr.Page[rr.Drama]{
				Items: []rr.Drama{
					{
						ID:        "58458",
						Title:     "绝命毒师",
						DramaType: "TV",
						Area:      "美国",
						Year:      "2008",
						CoverURL:  "https://img.example/bb.jpg",
					},
				},
			}, nil
		},
		dramaPageFn: func(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
			return rr.DramaDetail{
				Drama: rr.Drama{ID: dramaID, Title: "绝命毒师"},
				Episodes: []rr.Episode{
					{ID: "1", SID: "438434", EpisodeNo: 1},
					{ID: "2", SID: "438435", EpisodeNo: 2},
					{ID: "3", SID: "438436", EpisodeNo: 3},
				},
				InitialPlay: &rr.Playback{
					DramaID:    dramaID,
					EpisodeSID: "438434",
					Quality:    "HD",
					URL:        "https://cdn.example/ep1.mp4",
					Duration:   45 * time.Minute,
				},
			}, nil
		},
		resolvePlayFn: func(_ context.Context, dramaID, epSID, quality string, _ bool) (rr.Playback, error) {
			return rr.Playback{
				DramaID:    dramaID,
				EpisodeSID: epSID,
				Quality:    rrFirstNonEmpty(quality, "HD"),
				URL:        "https://cdn.example/" + epSID + ".mp4",
				Duration:   47 * time.Minute,
			}, nil
		},
		historyFn: func(_ context.Context, _, _ int) (rr.Page[rr.HistoryItem], error) {
			return rr.Page[rr.HistoryItem]{
				Items: []rr.HistoryItem{
					{
						DramaID:    "58458",
						EpisodeSID: "438436",
						EpisodeNo:  3,
						Title:      "绝命毒师",
						Position:   95 * time.Second,
						Duration:   47 * time.Minute,
						UpdatedAt:  time.Now(),
					},
				},
			}, nil
		},
	}

	a, tt, opened := newRRTestApp(t, svc, nil)

	// Ensure hub wires hub.Renren into hubProviders and hub.SearchAll returns Renren hits.
	a.hubEnsure(hub.Renren)
	ps := a.hubProviders()
	hasRenren := false
	for _, p := range ps {
		if p.Source() == hub.Renren {
			hasRenren = true
			break
		}
	}
	if !hasRenren {
		t.Fatalf("hubProviders() missing hub.Renren: %+v", ps)
	}

	var secMu sync.Mutex
	var rrSection hub.Section
	hub.SearchAll(context.Background(), ps, "绝命毒师", 6, func(s hub.Section) {
		if s.Source == hub.Renren {
			secMu.Lock()
			rrSection = s
			secMu.Unlock()
		}
	})
	if rrSection.Err != "" || len(rrSection.Items) != 1 {
		t.Fatalf("SearchAll Renren section = %+v", rrSection)
	}
	if hit := rrSection.Items[0]; hit.Source != hub.Renren || hit.ID != "58458" || hit.Title != "绝命毒师" || !strings.Contains(hit.Author, "美国") {
		t.Fatalf("SearchAll Renren item = %+v", hit)
	}

	// Signed-in Renren cloud history flows through hub.RecentAll with Episode & Ref intact.
	a.rr.signedIn = true
	recent, errs := hub.RecentAll(context.Background(), ps)
	if len(errs) != 0 || len(recent) != 1 {
		t.Fatalf("RecentAll = items:%+v errs:%v", recent, errs)
	}
	if rec := recent[0]; rec.Source != hub.Renren || rec.ID != "58458" || rec.Episode != 3 || rec.Ref != 438436 || rec.Progress != 95*time.Second {
		t.Fatalf("RecentAll Renren item = %+v", rec)
	}

	// Opening a hub.Renren item with Episode & Ref switches to modeRenren, selects that episode, and resumes at Progress.
	a.hubUI.open = true
	a.hubOpenItem(hub.Item{
		Source:   hub.Renren,
		ID:       "58458",
		Title:    "绝命毒师",
		Episode:  3,
		Ref:      438436,
		Progress: 95 * time.Second,
	})
	if a.hubUI.open {
		t.Fatal("expected hub panel closed by hubOpenItem")
	}
	if a.mode != modeRenren {
		t.Fatalf("mode = %v, want modeRenren", a.mode)
	}
	waitRRPost(t, a, tt, func() bool {
		return opened.len() == 1 && a.rr.player != nil && a.rr.player.pl.vp != nil && !a.rr.player.loading
	})
	rp := a.rr.player
	if rp.epIdx != 2 || rp.currentEpisodeSID() != "438436" || rp.currentEpisodeNo() != 3 {
		t.Fatalf("opened episode = idx:%d sid:%q no:%d, want idx:2 sid:438436 no:3", rp.epIdx, rp.currentEpisodeSID(), rp.currentEpisodeNo())
	}
	fp := opened.at(0)
	if fp.url != "https://cdn.example/438436.mp4" {
		t.Fatalf("opened URL = %q, want ep3 URL", fp.url)
	}
	if got := fp.Position(); got != 95*time.Second {
		t.Fatalf("resumed position = %v, want 1m35s", got)
	}
	calls := svc.resolveSnapshot()
	if len(calls) != 1 || calls[0].episodeSID != "438436" {
		t.Fatalf("ResolvePlay calls = %+v, want single call for ep3 SID 438436", calls)
	}
}

func TestRRSearchSharedQueryAndClear(t *testing.T) {
	var searchMu sync.Mutex
	var searched []string
	sugStarted := make(chan struct{})
	sugCanceled := make(chan struct{})
	var sugOnce sync.Once

	svc := &stubRRService{
		searchFn: func(_ context.Context, keyword, _ string, _ int) (rr.Page[rr.Drama], error) {
			searchMu.Lock()
			searched = append(searched, keyword)
			searchMu.Unlock()
			return rr.Page[rr.Drama]{
				Items: []rr.Drama{{ID: "58458", Title: keyword + " 第一季"}},
			}, nil
		},
		suggestFn: func(ctx context.Context, prefix string) ([]string, error) {
			if prefix == "黑镜" {
				sugOnce.Do(func() {
					close(sugStarted)
					<-ctx.Done()
					close(sugCanceled)
				})
				return []string{"黑镜第一季"}, nil
			}
			return nil, nil
		},
	}

	a := newHubApp(t)
	a.newRRService = func(rr.Config) rr.Service { return svc }
	t.Cleanup(func() { a.rrClose() })
	tt := newTester(a)

	if err := tt.Click("搜索"); err != nil {
		t.Fatalf("focus Douyin search: %v", err)
	}
	tt.Type("绝命毒师")
	tt.Frame()

	a.switchMode(modeRenren)
	tt.Frame()
	if err := tt.Click("搜索人人视频"); err != nil {
		t.Fatalf("focus Renren search: %v", err)
	}
	tt.Key(0, ui.KeyEnter)
	waitRRPost(t, a, tt, func() bool {
		top := a.rr.top()
		return top != nil && top.kind == rrPageSearch && top.search.loaded
	})
	if !tt.HasText("绝命毒师 第一季") {
		t.Fatalf("expected Renren search result rendered, texts=%q", tt.Texts())
	}
	searchMu.Lock()
	gotSearched := append([]string(nil), searched...)
	searchMu.Unlock()
	if len(gotSearched) != 1 || gotSearched[0] != "绝命毒师" {
		t.Fatalf("Renren Search calls = %v, want [绝命毒师]", gotSearched)
	}
	if got := a.hub.Searches(1); len(got) != 1 || got[0].Text != "绝命毒师" || got[0].Source != hub.Renren {
		t.Fatalf("hub searches = %+v, want 绝命毒师 from renren", got)
	}

	a.rr.suggestDelay = 10 * time.Millisecond
	if err := tt.Click("清空搜索"); err != nil {
		t.Fatalf("click 清空搜索: %v", err)
	}
	tt.Frame()
	if a.query != "" {
		t.Fatalf("a.query after first clear = %q, want empty", a.query)
	}
	if err := tt.Click("搜索人人视频"); err != nil {
		t.Fatalf("refocus Renren search: %v", err)
	}
	tt.Type("黑镜")
	tt.Frame()
	select {
	case <-sugStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for rrSuggest to start")
	}
	if err := tt.Click("清空搜索"); err != nil {
		t.Fatalf("click 清空搜索 during suggest: %v", err)
	}
	tt.Frame()
	if a.query != "" {
		t.Fatalf("a.query after clear = %q, want empty", a.query)
	}
	select {
	case <-sugCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("clearing search did not cancel the pending request")
	}
	if err := tt.Click("搜索人人视频"); err != nil {
		t.Fatalf("refocus Renren search after clear: %v", err)
	}
	tt.Frame()
	if tt.HasText("黑镜第一季") {
		t.Fatalf("stale suggestion survived clear, texts=%q", tt.Texts())
	}

	tt.Type("风骚律师")
	tt.Frame()
	a.switchMode(modeBili)
	tt.Frame()
	if err := tt.Click("搜索"); err != nil {
		t.Fatalf("focus Bili search: %v", err)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := a.hub.Searches(1); len(got) != 1 || got[0].Text != "风骚律师" || got[0].Source != hub.Bili {
		t.Fatalf("Bili searched %+v, want 风骚律师 from bili", got)
	}
}

func TestRRSearchRecentDropdownAndKeepFocus(t *testing.T) {
	svc := &stubRRService{
		hotSearchFn: func(context.Context) ([]rr.HotSearchItem, error) {
			return []rr.HotSearchItem{
				{DramaID: "900", Title: "怪奇物语", Score: "9.1"},
			}, nil
		},
	}

	a := newHubApp(t)
	a.newRRService = func(rr.Config) rr.Service { return svc }
	t.Cleanup(func() { a.rrClose() })
	a.hub.RecordSearch("绝命毒师", hub.Douyin)
	a.hub.RecordSearch("风骚律师", hub.Bili)

	tt := newTester(a)
	a.switchMode(modeRenren)
	waitRRPost(t, a, tt, func() bool {
		return a.rr != nil && a.rr.hotLoaded
	})

	if err := tt.Click("搜索人人视频"); err != nil {
		t.Fatalf("focus Renren search: %v", err)
	}
	tt.Frame()
	if !tt.Focused("搜索人人视频") {
		t.Fatal("expected 搜索人人视频 to be focused")
	}
	for _, want := range []string{"搜索历史", "绝命毒师", "风骚律师", "人人视频热搜", "怪奇物语"} {
		if !tt.HasText(want) {
			t.Fatalf("dropdown missing %q, texts=%q", want, tt.Texts())
		}
	}

	if err := tt.Click("删除 绝命毒师"); err != nil {
		t.Fatalf("click 删除 绝命毒师: %v, texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !tt.Focused("搜索人人视频") {
		t.Fatal("deleting one recent entry dropped focus from 搜索人人视频")
	}
	if tt.HasText("绝命毒师") || !tt.HasText("风骚律师") || !tt.HasText("搜索历史") {
		t.Fatalf("after deleting one recent entry, texts=%q", tt.Texts())
	}
	if got := a.hub.Searches(5); len(got) != 1 || got[0].Text != "风骚律师" {
		t.Fatalf("hub searches after single delete = %+v", got)
	}

	if err := tt.Click("清空搜索历史"); err != nil {
		t.Fatalf("click 清空搜索历史: %v, texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !tt.Focused("搜索人人视频") {
		t.Fatal("clearing recent searches dropped focus from 搜索人人视频")
	}
	if len(a.hub.Searches(0)) != 0 || tt.HasText("搜索历史") || tt.HasText("风骚律师") {
		t.Fatalf("after clearing recent searches: hub=%+v texts=%q", a.hub.Searches(0), tt.Texts())
	}
	if !tt.HasText("人人视频热搜") || !tt.HasText("怪奇物语") {
		t.Fatalf("expected hot search to remain visible in open dropdown, texts=%q", tt.Texts())
	}
}

func TestRRSearchPickRecentSuggestAndHubEverywhere(t *testing.T) {
	svc := &stubRRService{
		searchFn: func(_ context.Context, keyword, _ string, _ int) (rr.Page[rr.Drama], error) {
			return rr.Page[rr.Drama]{
				Items: []rr.Drama{{ID: "d-" + keyword, Title: keyword + " 精选剧集"}},
			}, nil
		},
		suggestFn: func(_ context.Context, prefix string) ([]string, error) {
			return []string{prefix + "第一季", prefix + "全集"}, nil
		},
	}

	a := newHubApp(t)
	a.newRRService = func(rr.Config) rr.Service { return svc }
	t.Cleanup(func() { a.rrClose() })
	a.hub.RecordSearch("黑镜", hub.Hongguo)

	tt := newTester(a)
	a.switchMode(modeRenren)
	tt.Frame()

	if err := tt.Click("搜索人人视频"); err != nil {
		t.Fatalf("focus Renren search: %v", err)
	}
	tt.Frame()
	if err := tt.Click("黑镜"); err != nil {
		t.Fatalf("pick recent 黑镜: %v, texts=%q", err, tt.Texts())
	}
	waitRRPost(t, a, tt, func() bool {
		top := a.rr.top()
		return top != nil && top.kind == rrPageSearch && top.search.loaded
	})
	if a.query != "黑镜" {
		t.Fatalf("a.query = %q, want 黑镜", a.query)
	}
	if !tt.HasText("黑镜 精选剧集") {
		t.Fatalf("expected search results for picked recent row, texts=%q", tt.Texts())
	}
	if got := a.hub.Searches(1); len(got) != 1 || got[0].Text != "黑镜" || got[0].Source != hub.Renren {
		t.Fatalf("hub searches after picking recent row = %+v", got)
	}

	a.rr.suggestDelay = 10 * time.Millisecond
	if err := tt.Click("清空搜索"); err != nil {
		t.Fatalf("click 清空搜索: %v", err)
	}
	tt.Frame()
	if err := tt.Click("搜索人人视频"); err != nil {
		t.Fatalf("focus Renren search for suggest: %v", err)
	}
	tt.Type("老友记")
	waitRRPost(t, a, tt, func() bool {
		return tt.HasText("老友记第一季")
	})
	if !tt.HasText("在所有来源中搜索「老友记」") {
		t.Fatalf("expected hub search row in dropdown, texts=%q", tt.Texts())
	}

	if err := tt.Click("在所有来源中搜索"); err != nil {
		t.Fatalf("click 在所有来源中搜索: %v, texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !a.hubUI.open || a.hubUI.mode != hubPanelSearch || a.hubUI.query != "老友记" {
		t.Fatalf("hubUI = %+v, want open search panel for 老友记", a.hubUI)
	}
	waitRRPost(t, a, tt, func() bool {
		return len(a.hubUI.pending) == 0
	})
	if !tt.HasText("人人视频") || !tt.HasText("老友记 精选剧集") {
		t.Fatalf("expected Renren section in hub search panel, texts=%q", tt.Texts())
	}
}

func TestRRSeasonSwitcherLabelsAndNavigation(t *testing.T) {
	t.Parallel()
	const secondaryJSON = `{"code":"0000","msg":"Success","data":{"dramaSeriesList":[` +
		`{"dramaId":39634,"dramaType":"TV","name":"终极名单","seriesName":"第一季","cover":""},` +
		`{"dramaId":53657,"dramaType":"TV","name":"终极名单：黑狼","seriesName":"黑狼","cover":""},` +
		`{"dramaId":58458,"dramaType":"TV","name":"终极名单","seriesName":"第二季","cover":""}` +
		`],"favorite":false,"likeCount":120}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/m-station/app/category":
			_, _ = io.WriteString(w, `{"code":"0000","msg":"Success","data":[]}`)
		case "/m-station/app/page":
			_, _ = io.WriteString(w, `{"code":"0000","msg":"Success","data":{"bannerTop":[],"sections":[],"isEnd":true}}`)
		case "/m-station/top/hot/search":
			_, _ = io.WriteString(w, `{"code":"0000","msg":"Success","data":{"content":[]}}`)
		case "/m-station/drama/secondary":
			_, _ = io.WriteString(w, secondaryJSON)
		case "/m-station/drama/intro":
			_, _ = io.WriteString(w, `{"code":"0000","msg":"Success","data":{"intro":"前海豹突击队员展开调查。"}}`)
		case "/m-station/drama/recommend":
			_, _ = io.WriteString(w, `{"code":"0000","msg":"Success","data":{"content":[]}}`)
		case "/m-station/comment/list":
			_, _ = io.WriteString(w, `{"code":"0000","msg":"Success","data":{"total":0,"isEnd":true,"content":[]}}`)
		case "/m-station/drama/page":
			switch r.URL.Query().Get("dramaId") {
			case "39634":
				_, _ = io.WriteString(w, `{"code":"0000","msg":"Success","data":{`+
					`"dramaInfo":{"dramaId":39634,"title":"终极名单","dramaType":"TV"},`+
					`"episodeList":[{"id":101,"sid":"101","episodeNo":1,"title":"第1集"},{"id":102,"sid":"102","episodeNo":2,"title":"第2集"}],`+
					`"watchInfo":{"m3u8":{"url":"https://cdn.example/39634-ep1.mp4","currentQuality":"HD","episodeSid":"101","mainDuration":"2700"}}}}`)
			case "53657":
				_, _ = io.WriteString(w, `{"code":"0000","msg":"Success","data":{`+
					`"dramaInfo":{"dramaId":53657,"title":"终极名单：黑狼","dramaType":"TV"},`+
					`"episodeList":[{"id":201,"sid":"201","episodeNo":1,"title":"第1集"},{"id":202,"sid":"202","episodeNo":2,"title":"第2集"}],`+
					`"watchInfo":{"m3u8":{"url":"https://cdn.example/53657-ep1.mp4","currentQuality":"HD","episodeSid":"201","mainDuration":"2700"}}}}`)
			default:
				_, _ = io.WriteString(w, `{"code":"0000","msg":"Success","data":{`+
					`"dramaInfo":{"dramaId":58458,"title":"终极名单 第二季","dramaType":"TV"},`+
					`"episodeList":[{"id":301,"sid":"301","episodeNo":1,"title":"第1集"},{"id":302,"sid":"302","episodeNo":2,"title":"第2集"}],`+
					`"watchInfo":{"m3u8":{"url":"https://cdn.example/58458-ep1.mp4","currentQuality":"HD","episodeSid":"301","mainDuration":"2700"}}}}`)
			}
		default:
			if strings.HasPrefix(r.URL.Path, "/v1/produce/danmu/") {
				_, _ = io.WriteString(w, `[]`)
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := rr.New(rr.Config{
		ProfileDir: t.TempDir(),
		APIBase:    srv.URL,
		DanmuBase:  srv.URL,
		Direct:     true,
	})
	a, tt, _ := newRRTestApp(t, svc, nil)
	a.switchMode(modeRenren)
	a.rrOpenDrama(rr.Drama{ID: "58458", Title: "终极名单 第二季"})

	waitRRPost(t, a, tt, func() bool {
		rp := a.rr.player
		return rp != nil && rp.drama.ID == "58458" && rp.detailLoaded && rp.secondaryLoaded
	})

	a.rr.player.drawerOpen = true
	a.rr.player.drawerTab = rrPlayerTabEpisodes
	tt.Frame()

	for _, want := range []string{"第一季", "黑狼", "第二季"} {
		if !tt.HasText(want) {
			t.Fatalf("episodes drawer missing season label %q, texts=%q", want, tt.Texts())
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, want); !ok {
			t.Fatalf("episodes drawer missing season pill button %q, texts=%q", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"终极名单", "终极名单：黑狼"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, unwanted); ok {
			t.Fatalf("season pill button leaked show title %q instead of season label, texts=%q", unwanted, tt.Texts())
		}
	}

	// Clicking "第一季" navigates to drama 39634 with provisional show title "终极名单" (not "第一季").
	if err := tt.Click("第一季"); err != nil {
		t.Fatalf("click 第一季: %v, texts=%q", err, tt.Texts())
	}
	rp := a.rr.player
	if rp == nil || rp.drama.ID != "39634" {
		t.Fatalf("player after clicking 第一季 = %+v, want drama ID 39634", rp)
	}
	if rp.drama.Title != "终极名单" {
		t.Fatalf("provisional title after clicking 第一季 = %q, want %q", rp.drama.Title, "终极名单")
	}
	if top := a.rr.top(); top == nil || top.title != "终极名单" {
		t.Fatalf("page title after clicking 第一季 = %+v, want %q", top, "终极名单")
	}

	waitRRPost(t, a, tt, func() bool {
		rp := a.rr.player
		return rp != nil && rp.drama.ID == "39634" && rp.detailLoaded && rp.secondaryLoaded
	})

	// Clicking "黑狼" navigates to drama 53657 with provisional show title "终极名单：黑狼" (not "黑狼").
	a.rr.player.drawerOpen = true
	a.rr.player.drawerTab = rrPlayerTabEpisodes
	tt.Frame()
	if err := tt.Click("黑狼"); err != nil {
		t.Fatalf("click 黑狼: %v, texts=%q", err, tt.Texts())
	}
	rp = a.rr.player
	if rp == nil || rp.drama.ID != "53657" {
		t.Fatalf("player after clicking 黑狼 = %+v, want drama ID 53657", rp)
	}
	if rp.drama.Title != "终极名单：黑狼" {
		t.Fatalf("provisional title after clicking 黑狼 = %q, want %q", rp.drama.Title, "终极名单：黑狼")
	}
	if top := a.rr.top(); top == nil || top.title != "终极名单：黑狼" {
		t.Fatalf("page title after clicking 黑狼 = %+v, want %q", top, "终极名单：黑狼")
	}
}

func TestRRLiveAVFoundationPlayback(t *testing.T) {
	t.Parallel()
	if os.Getenv("DY_RR_LIVE") != "1" {
		t.Skip("set DY_RR_LIVE=1 to verify live Renren Video native playback")
	}
	if !media.NativeAvailable {
		t.Skip("native system media framework unavailable")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	c := rr.New(rr.Config{Direct: true, PreferAliCDN: true})
	t0 := time.Now()
	det, err := c.DramaPage(ctx, "58458", "AI4K", true)
	if err != nil {
		t.Fatalf("DramaPage(58458): %v", err)
	}
	if det.InitialPlay == nil || det.InitialPlay.URL == "" {
		t.Fatalf("DramaPage(58458) returned empty InitialPlay: %+v", det)
	}
	pb := det.InitialPlay
	t.Logf("DramaPage OK in %v: title=%q eps=%d quality=%s dur=%v",
		time.Since(t0).Round(time.Millisecond), det.Drama.Title, len(det.Episodes), pb.Quality, pb.Duration)

	hdrs := rrPlayerMergeHeaders(c.MediaHeaders(), pb.Headers)
	t1 := time.Now()
	lv, err := media.OpenVideoWithOptions(ctx, pb.URL, media.StreamOptions{
		Headers: hdrs,
		Client:  c.MediaClient(),
	})
	if err != nil {
		t.Fatalf("OpenVideoWithOptions: %v", err)
	}
	defer lv.Close()
	w, h, err := lv.WaitReady()
	if err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	lv.SetMuted(true)
	lv.Play()

	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if lv.Position() > 250*time.Millisecond {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("Native playback OK in %v: %dx%d pos=%v",
		time.Since(t1).Round(time.Millisecond), w, h, lv.Position().Round(time.Millisecond))
	if w <= 0 || h <= 0 || lv.Position() <= 0 {
		t.Fatalf("playback did not decode active frames: %dx%d pos=%v", w, h, lv.Position())
	}

	t2 := time.Now()
	lv.Seek(120 * time.Second)
	seekDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(seekDeadline) {
		if !lv.Seeking() && lv.Position() >= 118*time.Second {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("Native seek OK in %v: pos=%v seeking=%v",
		time.Since(t2).Round(time.Millisecond), lv.Position().Round(time.Millisecond), lv.Seeking())
	if lv.Position() < 115*time.Second {
		t.Fatalf("seek did not reach ~120s: pos=%v seeking=%v", lv.Position(), lv.Seeking())
	}
}

// A failed hot search waits for a root re-click instead of restarting every
// frame.
func TestRRHotSearchFailureWaitsForRetry(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	calls := 0
	svc := &stubRRService{
		hotSearchFn: func(context.Context) ([]rr.HotSearchItem, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return nil, errors.New("network down")
		},
	}
	hotCalls := func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
	a, tt, _ := newRRTestApp(t, svc, nil)
	a.switchMode(modeRenren)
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
	a.rrSelectRoot(a.rr.root)
	pump()
	if got := hotCalls(); got != 2 {
		t.Fatalf("hot search calls after a root re-click = %d, want 2", got)
	}
}
