package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/rr"
)

const (
	rrRequestTimeout = 20 * time.Second
	rrSuggestDelay   = 300 * time.Millisecond
	rrFilterPageSize = 24
	rrRankPageSize   = 20
	rrSearchPageSize = 20
	rrMinePageSize   = 24
)

// rrRootKind selects which top-level MyRenren tab is active in the dock.
type rrRootKind uint8

const (
	rrRootHome rrRootKind = iota
	rrRootFilter
	rrRootRank
	rrRootMine
)

func (r rrRootKind) title() string {
	switch r {
	case rrRootFilter:
		return "分类"
	case rrRootRank:
		return "榜单"
	case rrRootMine:
		return "我的"
	default:
		return "首页"
	}
}

// rrPageKind discriminates pushed sub-pages over a MyRenren root.
type rrPageKind uint8

const (
	rrPageSearch rrPageKind = iota
	rrPagePlayer
)

// rrLoginMode selects the active Renren Video sign-in flow in the login modal.
type rrLoginMode uint8

const (
	rrLoginSMS rrLoginMode = iota
	rrLoginQR
	rrLoginWeb
)

// rrDramaList holds a paginated, ID-deduplicated slice of Renren dramas.
type rrDramaList struct {
	items   []rr.Drama
	seen    map[string]bool
	page    int
	cursor  string
	hasMore bool
	loaded  bool
	loading bool
	err     string
	list    ui.ListState
	gen     int
}

func newRRDramaList() *rrDramaList {
	return &rrDramaList{seen: map[string]bool{}, page: 1, hasMore: true}
}

func (l *rrDramaList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[string]bool{}
	l.page = 1
	l.cursor = ""
	l.hasMore = true
	l.loaded = false
	l.loading = false
	l.err = ""
	l.list = ui.ListState{}
}

func (l *rrDramaList) appendUnique(items []rr.Drama) int {
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	added := 0
	for _, d := range items {
		if d.ID != "" {
			if l.seen[d.ID] {
				continue
			}
			l.seen[d.ID] = true
		}
		l.items = append(l.items, d)
		added++
	}
	return added
}

func (l *rrDramaList) removeByID(id string) {
	if id == "" {
		return
	}
	dst := l.items[:0]
	for _, d := range l.items {
		if d.ID != id {
			dst = append(dst, d)
		}
	}
	l.items = dst
	delete(l.seen, id)
}

// rrHomeFeed holds one channel's hero banners, curated shelves, and scroll state.
// Once the shelves' pages run out, it goes on with the channel's 猜你喜欢 flow,
// whose dramas gather in flowItems.
type rrHomeFeed struct {
	banners   []rr.Banner
	sections  []rr.Section
	seenSec   map[string]bool
	page      int
	pagesDone bool
	flow      *rr.InfoFlow
	flowPos   int
	flowItems []rr.Drama
	flowSeen  map[string]bool
	hasMore   bool
	loaded    bool
	loading   bool
	err       string
	list      ui.ListState
	auto      autoPager
	gen       int
}

func newRRHomeFeed() *rrHomeFeed {
	return &rrHomeFeed{seenSec: map[string]bool{}, page: 1, hasMore: true}
}

func (f *rrHomeFeed) reset() {
	f.gen++
	f.banners = nil
	f.sections = nil
	f.seenSec = map[string]bool{}
	f.page = 1
	f.pagesDone = false
	f.flow = nil
	f.flowPos = 0
	f.flowItems = nil
	f.flowSeen = nil
	f.hasMore = true
	f.loaded = false
	f.loading = false
	f.err = ""
	f.list = ui.ListState{}
}

func (f *rrHomeFeed) appendSections(sections []rr.Section) int {
	if f.seenSec == nil {
		f.seenSec = map[string]bool{}
	}
	added := 0
	for _, sec := range sections {
		if len(sec.Items) == 0 {
			continue
		}
		if sec.ID != "" {
			if f.seenSec[sec.ID] {
				continue
			}
			f.seenSec[sec.ID] = true
		}
		f.sections = append(f.sections, sec)
		added++
	}
	return added
}

func (f *rrHomeFeed) appendFlow(items []rr.Drama) int {
	if f.flowSeen == nil {
		f.flowSeen = map[string]bool{}
	}
	added := 0
	for _, d := range items {
		if f.flowSeen[d.ID] {
			continue
		}
		f.flowSeen[d.ID] = true
		f.flowItems = append(f.flowItems, d)
		added++
	}
	return added
}

// shelves is what the home view draws: the curated shelves, then the flow.
func (f *rrHomeFeed) shelves() []rr.Section {
	if f.flow == nil || len(f.flowItems) == 0 {
		return f.sections
	}
	flow := rr.Section{ID: "flow:" + f.flow.ComponentID, Name: f.flow.Name, Items: f.flowItems}
	return append(f.sections[:len(f.sections):len(f.sections)], flow)
}

// rrPage is one pushed sub-page in MyRenren (search results or watch player).
type rrPage struct {
	kind   rrPageKind
	title  string
	query  string
	search *rrDramaList
	player *rrPlayer
}

// rrApp holds lazily initialized MyRenren state, feeds, search, and auth state.
type rrApp struct {
	cfg rr.Config
	svc rr.Service
	img *images

	root  rrRootKind
	stack []*rrPage

	// Home channels & per-channel shelf feeds
	channels    []rr.Channel
	chanLoaded  bool
	chanLoading bool
	chanErr     string
	chanIdx     int
	homeFeeds   map[string]*rrHomeFeed

	// Multi-dimensional category filter
	filterRows    []rr.FilterRow
	filterLoaded  bool
	filterLoading bool
	filterErr     string
	filterSel     map[string]string
	filterList    *rrDramaList

	// Two-level leaderboards (container -> boards)
	rankContainers   []rr.RankContainer
	rankLoaded       bool
	rankLoading      bool
	rankErr          string
	rankContainerIdx int
	rankBoardIdx     int
	rankLists        map[int64]*rrDramaList

	hotSearch     []rr.HotSearchItem
	hotLoaded     bool
	hotLoading    bool
	hotFailed     bool // waits for a root re-click, not the next frame
	searchBox     ui.Handle
	searchFieldEl ui.Element
	suggests      []string
	sugFor        string
	suggestDelay  time.Duration

	// Personal library (0 = 观看历史, 1 = 我的收藏)
	mineTab        int
	historyItems   []rr.HistoryItem
	historySeen    map[string]bool
	historyPage    int
	historyHasMore bool
	historyLoaded  bool
	historyLoading bool
	historyErr     string
	historyList    ui.ListState
	historyGen     int
	favList        *rrDramaList

	// Active drama player controller (implemented in rr_player.go)
	player *rrPlayer

	// Authentication (native SMS + embedded Shumei slider, Android QR scan, and
	// automatic in-app WebView login fallback — zero copy-paste)
	authChecked          bool
	signedIn             bool
	account              rr.Account
	loginOpen            bool
	accountOpen          bool
	loginMode            rrLoginMode
	qrMark               string
	qrBmp                *ui.Bitmap
	qrStatus             rr.QRStatus
	qrLoading            bool
	qrErr                string
	qrMsg                string
	qrGen                int
	qrCancel             context.CancelFunc
	qrPollInterval       time.Duration
	mobileBox            ui.Handle
	mobileDraft          string
	smsCodeBox           ui.Handle
	smsCodeDraft         string
	smsSending           bool
	smsLoggingIn         bool
	smsErr               string
	smsInfo              string
	smsCountdown         int
	smsTimer             *time.Timer
	smsTimerGen          int
	captchaOpen          bool
	captchaWeb           *mygo.WebView
	captchaGen           int
	captchaCancel        context.CancelFunc
	captchaErr           string
	webLogin             *mygo.WebView
	webLoginGen          int
	webLoginCancel       context.CancelFunc
	webLoginStatus       string
	webLoginErr          string
	webLoginSaving       bool
	webLoginPollInterval time.Duration
	logoutBusy           bool
}

func newRRApp(cfg rr.Config) *rrApp {
	return &rrApp{
		cfg:            cfg,
		root:           rrRootHome,
		homeFeeds:      map[string]*rrHomeFeed{},
		filterSel:      map[string]string{},
		filterList:     newRRDramaList(),
		rankLists:      map[int64]*rrDramaList{},
		suggestDelay:   rrSuggestDelay,
		historySeen:    map[string]bool{},
		historyPage:    1,
		historyHasMore: true,
		favList:        newRRDramaList(),
	}
}

func (r *rrApp) initImages(a *app) {
	if r == nil || r.svc == nil {
		return
	}
	svc := r.svc
	im := newImages(func(u string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return svc.Image(ctx, u)
	}, a.post)
	if a.cacheDir != "" {
		im.cacheDir = filepath.Join(a.cacheDir, "rr-covers")
	}
	im.releasePixels = a.win != nil
	r.img = im
}

func (r *rrApp) top() *rrPage {
	if r == nil || len(r.stack) == 0 {
		return nil
	}
	return r.stack[len(r.stack)-1]
}

func (r *rrApp) push(p *rrPage) {
	if r == nil || p == nil {
		return
	}
	r.stack = append(r.stack, p)
}

func (r *rrApp) activeChannel() (rr.Channel, bool) {
	if r == nil || len(r.channels) == 0 {
		return rr.Channel{}, false
	}
	if r.chanIdx < 0 || r.chanIdx >= len(r.channels) {
		r.chanIdx = 0
	}
	return r.channels[r.chanIdx], true
}

func rrChannelFeedKey(ch rr.Channel) string {
	return rrFirstNonEmpty(ch.Position, ch.ID, ch.Name)
}

func (r *rrApp) homeFeed(key string) *rrHomeFeed {
	if r.homeFeeds == nil {
		r.homeFeeds = map[string]*rrHomeFeed{}
	}
	f := r.homeFeeds[key]
	if f == nil {
		f = newRRHomeFeed()
		r.homeFeeds[key] = f
	}
	return f
}

func (r *rrApp) activeRankContainer() (rr.RankContainer, bool) {
	if r == nil || len(r.rankContainers) == 0 {
		return rr.RankContainer{}, false
	}
	if r.rankContainerIdx < 0 || r.rankContainerIdx >= len(r.rankContainers) {
		r.rankContainerIdx = 0
	}
	return r.rankContainers[r.rankContainerIdx], true
}

func (r *rrApp) activeRankBoard() (rr.RankBoard, bool) {
	rc, ok := r.activeRankContainer()
	if !ok || len(rc.Boards) == 0 {
		return rr.RankBoard{}, false
	}
	if r.rankBoardIdx < 0 || r.rankBoardIdx >= len(rc.Boards) {
		r.rankBoardIdx = 0
	}
	return rc.Boards[r.rankBoardIdx], true
}

func (r *rrApp) rankList(topID int64) *rrDramaList {
	if r.rankLists == nil {
		r.rankLists = map[int64]*rrDramaList{}
	}
	l := r.rankLists[topID]
	if l == nil {
		l = newRRDramaList()
		r.rankLists[topID] = l
	}
	return l
}

func (r *rrApp) resetHistory() {
	r.historyGen++
	r.historyItems = nil
	r.historySeen = map[string]bool{}
	r.historyPage = 1
	r.historyHasMore = true
	r.historyLoaded = false
	r.historyLoading = false
	r.historyErr = ""
	r.historyList = ui.ListState{}
}

func (r *rrApp) resetMine() {
	r.resetHistory()
	if r.favList != nil {
		r.favList.reset()
	}
}

func (a *app) rrEnsureActiveLoaded() {
	if a.mode != modeRenren {
		return
	}
	r := a.ensureRR()
	if r == nil || r.svc == nil {
		return
	}
	if !r.authChecked {
		a.rrCheckAuth()
	}
	a.rrLoadHotSearch()
	if top := r.top(); top != nil {
		if top.kind == rrPagePlayer {
			a.rrEnsurePlayerResumed()
		}
		return
	}
	switch r.root {
	case rrRootHome:
		if !r.chanLoaded && !r.chanLoading && r.chanErr == "" {
			a.rrLoadChannels()
		} else if ch, ok := r.activeChannel(); ok {
			feed := r.homeFeed(rrChannelFeedKey(ch))
			if !feed.loaded && !feed.loading && feed.err == "" {
				a.rrLoadHome(ch, false)
			}
		}
	case rrRootFilter:
		if !r.filterLoaded && !r.filterLoading && r.filterErr == "" {
			a.rrLoadFilterPanel()
		} else if r.filterLoaded && r.filterList != nil && !r.filterList.loaded && !r.filterList.loading && r.filterList.err == "" {
			a.rrLoadFilterResults(false)
		}
	case rrRootRank:
		if !r.rankLoaded && !r.rankLoading && r.rankErr == "" {
			a.rrLoadRankHome()
		} else if bd, ok := r.activeRankBoard(); ok {
			l := r.rankList(bd.ID)
			if !l.loaded && !l.loading && l.err == "" {
				a.rrLoadRankList(bd.ID, false)
			}
		}
	case rrRootMine:
		a.rrEnsureMineLoaded()
	}
}

func (a *app) rrSelectRoot(root rrRootKind) {
	r := a.ensureRR()
	if r == nil {
		return
	}
	if len(r.stack) > 0 {
		a.rrStopPlayer()
		r.stack = nil
	}
	if r.root == root {
		if r.hotFailed {
			r.hotFailed = false
			a.rrLoadHotSearch()
		}
		switch root {
		case rrRootHome:
			if !r.chanLoaded || len(r.channels) == 0 {
				a.rrLoadChannels()
			} else if ch, ok := r.activeChannel(); ok {
				a.rrLoadHome(ch, true)
			}
		case rrRootFilter:
			if !r.filterLoaded || len(r.filterRows) == 0 {
				a.rrLoadFilterPanel()
			} else {
				a.rrLoadFilterResults(true)
			}
		case rrRootRank:
			if !r.rankLoaded || len(r.rankContainers) == 0 {
				a.rrLoadRankHome()
			} else if bd, ok := r.activeRankBoard(); ok {
				a.rrLoadRankList(bd.ID, true)
			}
		case rrRootMine:
			if r.signedIn {
				if r.mineTab == 1 {
					a.rrLoadFavorites(true)
				} else {
					a.rrLoadHistory(true)
				}
			}
		}
		return
	}
	r.root = root
	a.rrEnsureActiveLoaded()
}

func (a *app) rrOpenMineTab(tab int) {
	r := a.ensureRR()
	if r == nil {
		return
	}
	if tab < 0 || tab > 1 {
		tab = 0
	}
	same := len(r.stack) == 0 && r.root == rrRootMine && r.mineTab == tab
	if len(r.stack) > 0 {
		a.rrStopPlayer()
		r.stack = nil
	}
	r.root = rrRootMine
	r.mineTab = tab
	if !r.signedIn {
		return
	}
	if same {
		if tab == 1 {
			a.rrLoadFavorites(true)
		} else {
			a.rrLoadHistory(true)
		}
		return
	}
	a.rrEnsureMineLoaded()
}

func (a *app) rrPop() {
	r := a.rr
	if r == nil || len(r.stack) == 0 {
		return
	}
	top := r.stack[len(r.stack)-1]
	if top.kind == rrPagePlayer {
		a.rrStopPlayer()
	}
	r.stack = r.stack[:len(r.stack)-1]
	a.rrEnsureActiveLoaded()
}

// --- Home channels & shelves ---

func (a *app) rrLoadChannels() {
	r := a.rr
	if r == nil || r.svc == nil || r.chanLoading {
		return
	}
	r.chanLoading = true
	r.chanErr = ""
	svc := r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		chs, err := svc.Categories(ctx)
		cancel()
		a.post(func() {
			if a.rr != r {
				return
			}
			r.chanLoading = false
			if err != nil {
				r.chanErr = err.Error()
				return
			}
			r.chanLoaded = true
			r.chanErr = ""
			r.channels = chs
			if r.chanIdx < 0 || r.chanIdx >= len(r.channels) {
				r.chanIdx = 0
			}
			if ch, ok := r.activeChannel(); ok {
				feed := r.homeFeed(rrChannelFeedKey(ch))
				if !feed.loaded && !feed.loading {
					a.rrLoadHome(ch, true)
				}
			}
		})
	}()
}

func (a *app) rrSelectChannel(idx int) {
	r := a.ensureRR()
	if r == nil || idx < 0 || idx >= len(r.channels) {
		return
	}
	if r.chanIdx == idx {
		a.rrLoadHome(r.channels[idx], true)
		return
	}
	r.chanIdx = idx
	ch := r.channels[idx]
	feed := r.homeFeed(rrChannelFeedKey(ch))
	if !feed.loaded && !feed.loading {
		a.rrLoadHome(ch, false)
	}
}

func (a *app) rrLoadHome(ch rr.Channel, reset bool) {
	r := a.rr
	if r == nil || r.svc == nil {
		return
	}
	feed := r.homeFeed(rrChannelFeedKey(ch))
	if reset {
		feed.reset()
	}
	if feed.loading || (!reset && feed.loaded && !feed.hasMore) {
		return
	}
	feed.loading = true
	feed.err = ""
	gen := feed.gen
	svc := r.svc

	if feed.pagesDone && feed.flow != nil {
		flow, from := *feed.flow, feed.flowPos
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
			fp, err := svc.RecommendFlow(ctx, flow, from)
			cancel()
			a.post(func() {
				if a.rr != r || feed.gen != gen {
					return
				}
				feed.loading = false
				if err != nil {
					feed.err = err.Error()
					return
				}
				added := feed.appendFlow(fp.Items)
				feed.flowPos = fp.Next
				feed.hasMore = fp.HasMore && added > 0
			})
		}()
		return
	}

	reqPage := max(1, feed.page)
	pos := ch.Position
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		hp, err := svc.HomePage(ctx, pos, reqPage)
		cancel()
		a.post(func() {
			if a.rr != r || feed.gen != gen {
				return
			}
			feed.loading = false
			if err != nil {
				feed.err = err.Error()
				return
			}
			feed.loaded = true
			feed.err = ""
			if reqPage == 1 || (len(feed.banners) == 0 && len(hp.Banners) > 0) {
				feed.banners = hp.Banners
			}
			added := feed.appendSections(hp.Sections)
			nextPage := reqPage + 1
			if hp.Page >= reqPage {
				nextPage = hp.Page + 1
			}
			feed.page = nextPage
			if hp.Flow != nil {
				feed.flow = hp.Flow
			}
			feed.pagesDone = !hp.HasMore || added == 0
			feed.hasMore = !feed.pagesDone || feed.flow != nil
			if feed.pagesDone && feed.flow != nil && len(feed.flowItems) == 0 {
				// The flow's first batch follows the last shelf straight away:
				// the 短剧 channel has nothing else to show or scroll.
				a.rrLoadHome(ch, false)
			}
		})
	}()
}

// --- Multi-dimensional filter ---

func (a *app) rrLoadFilterPanel() {
	r := a.rr
	if r == nil || r.svc == nil || r.filterLoading {
		return
	}
	r.filterLoading = true
	r.filterErr = ""
	svc := r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		rows, err := svc.FilterPanel(ctx)
		cancel()
		a.post(func() {
			if a.rr != r {
				return
			}
			r.filterLoading = false
			if err != nil {
				r.filterErr = err.Error()
				return
			}
			r.filterLoaded = true
			r.filterErr = ""
			r.filterRows = rows
			if r.filterSel == nil {
				r.filterSel = map[string]string{}
			}
			for _, row := range rows {
				if _, exists := r.filterSel[row.Type]; !exists && len(row.Options) > 0 {
					r.filterSel[row.Type] = row.Options[0].Value
				}
			}
			a.rrLoadFilterResults(true)
		})
	}()
}

func (a *app) rrSelectFilterOption(rowType, val string) {
	r := a.ensureRR()
	if r == nil {
		return
	}
	if r.filterSel == nil {
		r.filterSel = map[string]string{}
	}
	if r.filterSel[rowType] == val {
		return
	}
	r.filterSel[rowType] = val
	a.rrLoadFilterResults(true)
}

func (r *rrApp) rrHasCustomFilter() bool {
	for _, row := range r.filterRows {
		if len(row.Options) == 0 {
			continue
		}
		if r.filterSel[row.Type] != row.Options[0].Value {
			return true
		}
	}
	return false
}

func (a *app) rrResetFilters() {
	r := a.rr
	if r == nil {
		return
	}
	if r.filterSel == nil {
		r.filterSel = map[string]string{}
	}
	for _, row := range r.filterRows {
		if len(row.Options) > 0 {
			r.filterSel[row.Type] = row.Options[0].Value
		} else {
			delete(r.filterSel, row.Type)
		}
	}
	a.rrLoadFilterResults(true)
}

func (r *rrApp) rrBuildFilterQuery(page int) rr.FilterQuery {
	q := rr.FilterQuery{
		Page: max(1, page),
		Rows: rrFilterPageSize,
	}
	for k, v := range r.filterSel {
		if v == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "dramatype", "type":
			q.DramaType = v
		case "area", "region":
			q.Area = v
		case "year":
			q.Year = v
		case "plottype", "plot":
			q.PlotType = v
		case "sort", "order":
			q.Sort = v
		case "contentlabel", "label":
			q.ContentLabel = v
		}
	}
	return q
}

func (a *app) rrLoadFilterResults(reset bool) {
	r := a.rr
	if r == nil || r.svc == nil {
		return
	}
	if r.filterList == nil {
		r.filterList = newRRDramaList()
	}
	l := r.filterList
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen := l.gen
	reqPage := max(1, l.page)
	q := r.rrBuildFilterQuery(reqPage)
	svc := r.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		pg, err := svc.FilterSearch(ctx, q)
		cancel()
		a.post(func() {
			if a.rr != r || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			added := l.appendUnique(pg.Items)
			l.page = reqPage + 1
			l.hasMore = pg.HasMore && added > 0
		})
	}()
}

// --- Two-level leaderboards ---

func (a *app) rrLoadRankHome() {
	r := a.rr
	if r == nil || r.svc == nil || r.rankLoading {
		return
	}
	r.rankLoading = true
	r.rankErr = ""
	svc := r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		containers, err := svc.RankHome(ctx)
		cancel()
		a.post(func() {
			if a.rr != r {
				return
			}
			r.rankLoading = false
			if err != nil {
				r.rankErr = err.Error()
				return
			}
			r.rankLoaded = true
			r.rankErr = ""
			r.rankContainers = containers
			if r.rankContainerIdx < 0 || r.rankContainerIdx >= len(r.rankContainers) {
				r.rankContainerIdx = 0
			}
			r.rankBoardIdx = 0
			if bd, ok := r.activeRankBoard(); ok {
				l := r.rankList(bd.ID)
				if !l.loaded && !l.loading {
					a.rrLoadRankList(bd.ID, true)
				}
			}
		})
	}()
}

func (a *app) rrSelectRankContainer(idx int) {
	r := a.ensureRR()
	if r == nil || idx < 0 || idx >= len(r.rankContainers) {
		return
	}
	if r.rankContainerIdx == idx {
		if bd, ok := r.activeRankBoard(); ok {
			a.rrLoadRankList(bd.ID, true)
		}
		return
	}
	r.rankContainerIdx = idx
	r.rankBoardIdx = 0
	if bd, ok := r.activeRankBoard(); ok {
		l := r.rankList(bd.ID)
		if !l.loaded && !l.loading {
			a.rrLoadRankList(bd.ID, false)
		}
	}
}

func (a *app) rrSelectRankBoard(idx int) {
	r := a.ensureRR()
	rc, ok := r.activeRankContainer()
	if !ok || idx < 0 || idx >= len(rc.Boards) {
		return
	}
	bd := rc.Boards[idx]
	if r.rankBoardIdx == idx {
		a.rrLoadRankList(bd.ID, true)
		return
	}
	r.rankBoardIdx = idx
	l := r.rankList(bd.ID)
	if !l.loaded && !l.loading {
		a.rrLoadRankList(bd.ID, false)
	}
}

func (a *app) rrLoadRankList(topID int64, reset bool) {
	r := a.rr
	if r == nil || r.svc == nil || topID == 0 {
		return
	}
	l := r.rankList(topID)
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen := l.gen
	reqPage := max(1, l.page)
	svc := r.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		pg, err := svc.RankList(ctx, topID, reqPage, rrRankPageSize)
		cancel()
		a.post(func() {
			if a.rr != r || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			added := l.appendUnique(pg.Items)
			l.page = reqPage + 1
			l.hasMore = pg.HasMore && added > 0
		})
	}()
}

// --- Search, suggestions & hot search ---

func (a *app) rrLoadHotSearch() {
	r := a.rr
	if r == nil || r.svc == nil || r.hotLoaded || r.hotLoading || r.hotFailed {
		return
	}
	r.hotLoading = true
	svc := r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		items, err := svc.HotSearch(ctx)
		cancel()
		a.post(func() {
			if a.rr != r {
				return
			}
			r.hotLoading = false
			r.hotFailed = err != nil
			if err == nil {
				r.hotSearch = items
				r.hotLoaded = true
			}
		})
	}()
}

func (a *app) rrSuggest() {
	r := a.rr
	if r == nil || r.svc == nil {
		return
	}
	a.scheduleSuggestions(r.suggestDelay, 8*time.Second, r.svc.Suggest, func(q string, words []string) {
		if a.rr == r {
			r.suggests, r.sugFor = words, q
		}
	})
}

func (a *app) rrSearch(q string) {
	r := a.ensureRR()
	if r == nil {
		return
	}
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	a.query = q
	a.cancelSuggestions()
	r.suggests, r.sugFor = nil, ""

	if a.hub != nil {
		a.hub.RecordSearch(q, hub.Renren)
	}

	if top := r.top(); top != nil && top.kind == rrPagePlayer {
		a.rrStopPlayer()
		r.stack = r.stack[:len(r.stack)-1]
	}
	if top := r.top(); top != nil && top.kind == rrPageSearch {
		top.query = q
		top.title = "搜索 · " + q
		if top.search == nil {
			top.search = newRRDramaList()
		} else {
			top.search.reset()
		}
		a.rrLoadSearch(top, true)
		return
	}
	p := &rrPage{
		kind:   rrPageSearch,
		title:  "搜索 · " + q,
		query:  q,
		search: newRRDramaList(),
	}
	r.push(p)
	a.rrLoadSearch(p, true)
}

func (a *app) rrLoadSearch(p *rrPage, reset bool) {
	r := a.rr
	if r == nil || r.svc == nil || p == nil || p.search == nil {
		return
	}
	l := p.search
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen := l.gen
	cursor := l.cursor
	q := p.query
	svc := r.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		pg, err := svc.Search(ctx, q, cursor, rrSearchPageSize)
		cancel()
		a.post(func() {
			if a.rr != r || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			added := l.appendUnique(pg.Items)
			l.cursor = pg.NextCursor
			l.page++
			l.hasMore = pg.HasMore && pg.NextCursor != "" && added > 0
		})
	}()
}

// --- Mine: watch history & favorites ---

func (a *app) rrEnsureMineLoaded() {
	r := a.rr
	if r == nil || r.svc == nil || !r.signedIn {
		return
	}
	if r.mineTab == 1 {
		if r.favList == nil {
			r.favList = newRRDramaList()
		}
		if !r.favList.loaded && !r.favList.loading && r.favList.err == "" {
			a.rrLoadFavorites(true)
		}
		return
	}
	if !r.historyLoaded && !r.historyLoading && r.historyErr == "" {
		a.rrLoadHistory(true)
	}
}

func (a *app) rrLoadHistory(reset bool) {
	r := a.rr
	if r == nil || r.svc == nil || !r.signedIn {
		return
	}
	if reset {
		r.resetHistory()
	}
	if r.historyLoading || (!reset && r.historyLoaded && !r.historyHasMore) {
		return
	}
	r.historyLoading = true
	r.historyErr = ""
	gen := r.historyGen
	reqPage := max(1, r.historyPage)
	svc := r.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		pg, err := svc.History(ctx, reqPage, rrMinePageSize)
		cancel()
		a.post(func() {
			if a.rr != r || r.historyGen != gen {
				return
			}
			r.historyLoading = false
			if err != nil {
				if errors.Is(err, rr.ErrNeedLogin) {
					r.signedIn = false
					r.account = rr.Account{}
					r.historyErr = "登录状态已失效，请重新登录"
					return
				}
				r.historyErr = err.Error()
				return
			}
			r.historyLoaded = true
			r.historyErr = ""
			if r.historySeen == nil {
				r.historySeen = map[string]bool{}
			}
			added := 0
			for _, it := range pg.Items {
				key := it.DramaID + ":" + it.EpisodeSID
				if it.DramaID != "" {
					if r.historySeen[key] {
						continue
					}
					r.historySeen[key] = true
				}
				r.historyItems = append(r.historyItems, it)
				added++
			}
			r.historyPage = reqPage + 1
			r.historyHasMore = pg.HasMore && added > 0
		})
	}()
}

func (a *app) rrLoadFavorites(reset bool) {
	r := a.rr
	if r == nil || r.svc == nil || !r.signedIn {
		return
	}
	if r.favList == nil {
		r.favList = newRRDramaList()
	}
	l := r.favList
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen := l.gen
	reqPage := max(1, l.page)
	svc := r.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		pg, err := svc.Favorites(ctx, reqPage, rrMinePageSize)
		cancel()
		a.post(func() {
			if a.rr != r || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				if errors.Is(err, rr.ErrNeedLogin) {
					r.signedIn = false
					r.account = rr.Account{}
					l.err = "登录状态已失效，请重新登录"
					return
				}
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			added := l.appendUnique(pg.Items)
			l.page = reqPage + 1
			l.hasMore = pg.HasMore && added > 0
		})
	}()
}

func (a *app) rrRemoveFavorite(d rr.Drama) {
	r := a.rr
	if r == nil || r.svc == nil || !r.signedIn || d.ID == "" {
		return
	}
	svc := r.svc
	id := d.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		err := svc.SetFavorite(ctx, id, false)
		cancel()
		a.post(func() {
			if a.rr != r {
				return
			}
			if err != nil {
				a.toast = "取消收藏失败：" + err.Error()
				return
			}
			if r.favList != nil {
				r.favList.removeByID(id)
			}
			a.toast = "已取消收藏"
		})
	}()
}

func rrFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
