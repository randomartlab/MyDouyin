package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/hub"
	"douyin/internal/media"
)

// hgRootKind selects which top-level MyHongguo destination is active in the dock.
type hgRootKind uint8

const (
	hgRootOrbit hgRootKind = iota
	hgRootDiscover
	hgRootRank
	hgRootFilter
	hgRootNew
	hgRootTrack
	hgRootFeed // 刷剧 (hg_feed.go)
)

func (r hgRootKind) title() string {
	switch r {
	case hgRootOrbit:
		return "引力场"
	case hgRootDiscover:
		return "发现"
	case hgRootRank:
		return "榜单"
	case hgRootFilter:
		return "分类"
	case hgRootNew:
		return "上新"
	case hgRootTrack:
		return "追剧"
	case hgRootFeed:
		return "刷剧"
	default:
		return "引力场"
	}
}

// hgPageKind discriminates pushed sub-pages over a Hongguo root.
type hgPageKind uint8

const (
	hgPageRoot hgPageKind = iota
	hgPageSearch
	hgPageDetail
	hgPagePerson
	hgPagePlayer
)

var (
	hgDiscoverChannels = []string{"推荐", "真人剧", "漫剧"}
	hgSearchFilters    = []struct {
		label string
		value hg.SearchFilter
	}{
		{label: "全部", value: hg.SearchAll},
		{label: "真人剧", value: hg.SearchShortPlay},
		{label: "漫剧", value: hg.SearchComic},
		{label: "AI剧", value: hg.SearchAIComic},
		{label: "影视剧", value: hg.SearchFilm},
	}
)

const (
	hgRequestTimeout   = 20 * time.Second
	hgSuggestDelay     = 300 * time.Millisecond
	hgEpisodeGroupSize = 30
	hgDetailCacheMax   = 16
	hgDetailCacheTTL   = 5 * time.Minute
)

type hgDetailCacheEntry struct {
	series        hg.Series
	episodes      []hg.Episode
	seasons       []hg.Season
	recommends    []hg.Series
	related       hg.RelatedWorks
	relatedLoaded bool
	isComic       bool
	recFallback   bool
	epLoaded      bool
	savedAt       time.Time
}

// hgSeriesList stores a paginated, deduplicated list of series for a grid view.
type hgSeriesList struct {
	items   []hg.Series
	seen    map[string]bool
	cursor  string
	hasMore bool
	loaded  bool
	loading bool
	stale   bool // seeded from disk cache, awaiting live background refresh
	err     hg.ErrorInfo
	list    ui.ListState
	gen     int
	// footRows is how many card rows were above the grid's foot when it was
	// last built; until a frame lays it out below new rows, where it showed
	// before says nothing about where it is now.
	footRows int
	// full is whether the grid's cards last reached past the window, and
	// screenful how many cards that first took.
	full      bool
	screenful int
	// ahead holds 发现 cards fetched past the screen, not shown yet: the feed
	// serves ~6 cards per ~1.6 s, strictly one page after another, so a
	// refresh that started a new feed took 10 s and more to fill the screen
	// again (#904). A refresh or the end of the grid shows them at once.
	ahead       []hg.Series
	aheadFailed bool
}

func newHGSeriesList() *hgSeriesList {
	return &hgSeriesList{seen: map[string]bool{}}
}

func (l *hgSeriesList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[string]bool{}
	l.cursor = ""
	l.hasMore = false
	l.loaded = false
	l.loading = false
	l.stale = false
	l.err = hg.ErrorInfo{}
	l.list = ui.ListState{}
	l.footRows = 0
	l.full, l.screenful = false, 0
	l.ahead, l.aheadFailed = nil, false
}

func (l *hgSeriesList) appendUnique(items []hg.Series) int {
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	added := 0
	for _, s := range items {
		if s.ID != "" {
			if l.seen[s.ID] {
				continue
			}
			l.seen[s.ID] = true
		}
		l.items = append(l.items, s)
		added++
	}
	return added
}

type hgSearchState struct {
	query   string
	filter  hg.SearchFilter
	results map[hg.SearchFilter]*hgSeriesList
	ctx     context.Context
	cancel  context.CancelFunc
}

func (s *hgSearchState) active() *hgSeriesList {
	return s.results[s.filter]
}

// hgPage represents a pushed MyHongguo sub-page on top of the active root.
type hgPage struct {
	kind  hgPageKind
	title string

	search *hgSearchState // hgPageSearch

	// hgPageDetail
	seriesID       string
	series         hg.Series
	episodes       []hg.Episode
	seasons        []hg.Season
	recommends     []hg.Series
	related        hg.RelatedWorks
	relatedLoaded  bool
	relatedLoading bool
	relatedGen     int
	isComic        bool
	recFallback    bool
	recGen         int
	reviews        *hgCommentFeed
	detailScroll   commentScroll
	epGroup        int
	loading        bool
	epLoading      bool
	epLoaded       bool
	seasonsLoading bool
	recLoading     bool
	err            hg.ErrorInfo
	epErr          hg.ErrorInfo
	prefetchEpID   string
	prefetchPB     *hg.Playback
	prefetchCh     <-chan *hg.Playback
	prefetchURL    string
	prefetchWarm   *media.WarmVideo
	prefetchGen    int

	// hgPagePerson
	userID        string
	person        hg.Person
	personLoading bool
	personErr     hg.ErrorInfo
	works         *hgSeriesList

	// hgPagePlayer (PR-5 hook)
	epIdx int

	gen int
}

// hgApp holds lazily initialized MyHongguo state, caches, and services.
type hgApp struct {
	svc  hg.Service
	hist *hg.HistoryStore
	cfg  hg.Config
	err  string
	img  *images

	root               hgRootKind
	stack              []*hgPage
	categoriesRestored bool
	orbit              hgOrbitState
	share              *hgShare
	shareChats         func() ([]dy.Chat, error)

	// Discover
	discChannel string
	discPages   map[string]*hgSeriesList

	// 刷剧 (hg_feed.go)
	feed     []hg.Series
	feedIdx  int
	feedSeen map[string]bool
	feedNav  time.Time  // the last move to another drama
	feedFrom hgRootKind // where Back from 刷剧 goes

	// Rank
	rankContent  string
	rankBoard    string
	rankContents []hg.RankContent
	rankItems    []hg.RankItem
	rankSeen     map[string]bool
	rankCursor   string
	rankHasMore  bool
	rankLoaded   bool
	rankLoading  bool
	rankErr      hg.ErrorInfo
	rankList     ui.ListState
	rankGen      int

	// Filter
	filterGenre        string
	filterRows         []hg.FilterRow
	filterSelected     map[string]string
	filterFolded       bool // the rows folded to one of what is picked, for more of the grid (#155)
	filterResult       *hgSeriesList
	filterPanelLoaded  bool
	filterPanelLoading bool
	filterPanelErr     hg.ErrorInfo
	filterPanelGen     int

	// New releases
	newDate   string
	newDays   []hg.NewReleaseDay
	newResult *hgSeriesList
	newFilter hgNewFilterState

	// Track (favorites, watch history & reservations)
	trackTab            int  // 0 = 我的追剧, 1 = 最近观看, 2 = 我的预约
	trackPicked         bool // the user tapped a tab; until then an empty 我的追剧 yields to 最近观看
	trackFilter         int  // the pill of hgWatchPills picked over 我的追剧 and 最近观看
	trackSourceFilter   int  // the pill of hgFavSourcePills picked over 我的追剧
	resFilter           int  // the pill of hgResPills picked over 我的预约
	trackList           ui.ListState
	trackWaterfallList  ui.ListState
	trackRev            uint64
	trackWaterfallCols  int
	trackWaterfallDense bool
	resRev              uint64
	trackCache          hgTrackCache
	updates             hgTrackUpdates
	trackWaterfall      bool            // cached copy of settingsSave.hgTrackWaterfall for showsGrid()
	trackExpanded       map[string]bool // keyed by "<tab>:<groupKey>", whether multi-season group is expanded

	// Reservations of series to come, and the check whether they are out.
	res              *hg.ReservationStore
	resChecking      bool
	resCheckedAt     time.Time
	resErr           string
	resList          ui.ListState
	resWaterfallList ui.ListState

	// Search & suggest (the box's text is the app's one a.query)
	searchBox    ui.Handle
	hot          hg.HotSearch
	hotLoaded    bool
	hotLoading   bool
	hotFailed    bool // waits for hgRetryIfErrored, not the next frame
	sugs         []string
	sugFor       string
	suggestDelay time.Duration

	// Cached actor name -> userID mappings discovered from rankings.
	actorIDs map[string]string

	// Short-lived in-memory detail cache for instant reopening of recent dramas.
	detailCache map[string]*hgDetailCacheEntry

	// Active episode player controller (PR-5).
	player *hgPlayer

	// Signed-in Hongguo account and its cloud data (hg_sync.go).
	auth hgAuth
}

func newHGApp(cfg hg.Config) *hgApp {
	return &hgApp{
		cfg:            cfg,
		updates:        loadHGTrackUpdates(cfg.ProfileDir),
		discChannel:    hgDiscoverChannels[0],
		discPages:      map[string]*hgSeriesList{},
		feedSeen:       map[string]bool{},
		rankSeen:       map[string]bool{},
		filterSelected: map[string]string{},
		filterResult:   newHGSeriesList(),
		newResult:      newHGSeriesList(),
		trackExpanded:  map[string]bool{},
		suggestDelay:   hgSuggestDelay,
		actorIDs:       map[string]string{},
		detailCache:    map[string]*hgDetailCacheEntry{},
	}
}

func (h *hgApp) initImages(a *app) {
	if h == nil || h.svc == nil || h.img != nil {
		return
	}
	svc := h.svc
	h.img = newImages(func(rawURL string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return svc.Image(ctx, rawURL)
	}, a.post)
	h.img.cacheDir = a.coverCacheDir()
	if a.win != nil {
		h.img.releasePixels = true
	}
}

func (h *hgApp) top() *hgPage {
	if h == nil || len(h.stack) == 0 {
		return nil
	}
	return h.stack[len(h.stack)-1]
}

func (h *hgApp) discoverList(channel string) *hgSeriesList {
	if channel == "" {
		channel = hgDiscoverChannels[0]
	}
	if h.discPages == nil {
		h.discPages = map[string]*hgSeriesList{}
	}
	l := h.discPages[channel]
	if l == nil {
		l = newHGSeriesList()
		h.discPages[channel] = l
	}
	return l
}

func (h *hgApp) activeRankBoards() []hg.RankBoard {
	for _, rc := range h.rankContents {
		if rc.ID == h.rankContent {
			return rc.Boards
		}
	}
	if len(h.rankContents) > 0 {
		return h.rankContents[0].Boards
	}
	return nil
}

func (p *hgPage) closePrefetch() {
	if p == nil {
		return
	}
	if p.prefetchWarm != nil {
		p.prefetchWarm.Close()
		p.prefetchWarm = nil
	}
	p.prefetchEpID = ""
	p.prefetchPB = nil
	p.prefetchCh = nil
	p.prefetchURL = ""
	p.prefetchGen++
}

func (h *hgApp) closeStackPrefetch() {
	for _, p := range h.stack {
		p.closePrefetch()
	}
}

func (h *hgApp) discardStack() {
	h.closeStackPrefetch()
	for _, p := range h.stack {
		if p.search != nil {
			p.search.cancel()
		}
	}
	h.stack = nil
}

func (h *hgApp) saveDetailCache(p *hgPage) {
	if h == nil || p == nil || p.seriesID == "" {
		return
	}
	if h.detailCache == nil {
		h.detailCache = map[string]*hgDetailCacheEntry{}
	}
	e := h.detailCache[p.seriesID]
	if e == nil {
		if len(h.detailCache) >= hgDetailCacheMax {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range h.detailCache {
				if oldestKey == "" || v.savedAt.Before(oldestTime) {
					oldestKey, oldestTime = k, v.savedAt
				}
			}
			if oldestKey != "" {
				delete(h.detailCache, oldestKey)
			}
		}
		e = &hgDetailCacheEntry{}
		h.detailCache[p.seriesID] = e
	}
	e.series = p.series
	if len(p.episodes) > 0 {
		e.episodes = slices.Clone(p.episodes)
		e.epLoaded = true
	} else if p.epLoaded {
		e.epLoaded = true
	}
	if len(p.seasons) > 0 {
		e.seasons = slices.Clone(p.seasons)
	}
	if len(p.recommends) > 0 {
		e.recommends = slices.Clone(p.recommends)
	}
	if p.relatedLoaded {
		e.related = p.related.Clone()
		e.relatedLoaded = true
	}
	e.isComic = p.isComic
	e.recFallback = p.recFallback
	e.savedAt = time.Now()
}

func (a *app) hgPop() {
	if a.hg == nil || len(a.hg.stack) == 0 {
		return
	}
	last := a.hg.stack[len(a.hg.stack)-1]
	leftFeed := last.kind == hgPagePlayer && a.hg.player != nil && a.hg.player.feed
	if last.kind == hgPagePlayer {
		a.hgStopPlayer()
	}
	last.closePrefetch()
	last.gen++
	if last.search != nil {
		last.search.cancel()
	}
	if last.works != nil {
		last.works.gen++
	}
	a.hg.stack[len(a.hg.stack)-1] = nil
	a.hg.stack = a.hg.stack[:len(a.hg.stack)-1]
	if a.hg.root == hgRootFeed && len(a.hg.stack) == 0 {
		if leftFeed {
			a.hg.root = a.hg.feedFrom
		} else { // back from 看完整 (#251): 刷剧 again on the drama it left
			a.hgFeedEnsure()
		}
	}
}

func (a *app) hgSaveCategories() {
	if err := a.flushSettings(); err != nil {
		a.toast = "设置没存上：" + err.Error()
	}
}

func (a *app) hgSelectRoot(r hgRootKind) {
	h := a.ensureHG()
	h.trackWaterfall = a.hgTrackWaterfallValue()
	a.hgCheckAuth()
	if h.player != nil {
		a.hgStopPlayer()
	}
	if r == hgRootFeed {
		if h.root == hgRootFeed {
			h.feedIdx = len(h.feed) // 刷剧 again: another drama
		} else {
			h.feedFrom = h.root
		}
	}
	if h.root != r {
		h.discardStack()
		h.root = r
		if r == hgRootNew && h.newDate != "" {
			// An empty date asks the service for today's releases.
			h.newDate = ""
			a.hgLoadNewReleases(true)
			return
		}
		a.hgEnsureRootLoaded()
		if r == hgRootTrack {
			a.hgRefreshCloud()
		}
		return
	}
	if len(h.stack) > 0 {
		h.discardStack()
		a.hgEnsureRootLoaded()
		return
	}
	if r == hgRootOrbit {
		a.hgCycleOrbit()
		return
	}
	a.hgRefreshRoot()
}

func (a *app) hgEnsureActiveLoaded() {
	if a.hg == nil {
		return
	}
	a.hg.trackWaterfall = a.hgTrackWaterfallValue()
	a.hgCheckAuth()
	a.hgLoadHotSearch()
	if top := a.hg.top(); top != nil {
		if top.kind == hgPagePlayer {
			a.hgEnsurePlayerResumed()
		}
		return
	}
	a.hgEnsureRootLoaded()
}

func (a *app) hgEnsureRootLoaded() {
	h := a.hg
	if h == nil || h.svc == nil {
		return
	}
	if !h.categoriesRestored {
		h.newFilter.kind = a.settingsSave.hgNewKind
		h.rankContent = a.settingsSave.hgRankContent
		h.orbit.source = a.settingsSave.hgOrbitSource
		h.categoriesRestored = true
	}
	switch h.root {
	case hgRootOrbit:
		a.hgEnsureOrbitLoaded()
	case hgRootDiscover:
		l := h.discoverList(h.discChannel)
		if !l.loaded && !l.loading && l.err.Kind == hg.ErrKindNone {
			a.hgLoadDiscover(h.discChannel, true)
		}
	case hgRootRank:
		if !h.rankLoaded && !h.rankLoading && h.rankErr.Kind == hg.ErrKindNone {
			a.hgLoadRank(true)
		}
	case hgRootFilter:
		if !h.filterPanelLoaded && !h.filterPanelLoading && h.filterPanelErr.Kind == hg.ErrKindNone {
			a.hgLoadFilterPanel(h.filterGenre)
		} else if h.filterPanelLoaded && !h.filterResult.loaded && !h.filterResult.loading && h.filterResult.err.Kind == hg.ErrKindNone {
			a.hgLoadFilterResults(true)
		}
	case hgRootNew:
		if !h.newResult.loaded && !h.newResult.loading && h.newResult.err.Kind == hg.ErrKindNone {
			a.hgLoadNewReleases(true)
		}
	case hgRootTrack:
		// Local HistoryStore; read directly on render.
	case hgRootFeed:
		a.hgFeedEnsure()
	}
}

func (a *app) hgRefreshRoot() {
	h := a.hg
	if h == nil || h.svc == nil {
		return
	}
	switch h.root {
	case hgRootOrbit:
		a.hgCycleOrbit()
	case hgRootDiscover:
		a.hgLoadDiscover(h.discChannel, true)
	case hgRootRank:
		a.hgLoadRank(true)
	case hgRootFilter:
		if !h.filterPanelLoaded {
			a.hgLoadFilterPanel(h.filterGenre)
		} else {
			a.hgLoadFilterResults(true)
		}
	case hgRootNew:
		a.hgLoadNewReleases(true)
	case hgRootTrack:
		h.trackList = ui.ListState{}
		h.trackWaterfallList = ui.ListState{}
		h.resWaterfallList = ui.ListState{}
		a.hgRefreshCloud()
		if a.fq != nil && a.fq.authStatus.Authenticated && !a.fq.authStatus.Expired {
			a.fqSyncCloudShelf(true)
		}
	}
}

func (a *app) hgRetryIfErrored() {
	if a.mode != modeHongguo || a.hg == nil || a.hg.svc == nil {
		return
	}
	h := a.hg
	if h.hotFailed {
		h.hotFailed = false
		a.hgLoadHotSearch()
	}
	if p := h.top(); p != nil {
		switch p.kind {
		case hgPageSearch:
			if p.search.active().err.Kind != hg.ErrKindNone {
				a.hgLoadSearch(p)
			}
		case hgPageDetail:
			if p.err.Kind != hg.ErrKindNone || p.epErr.Kind != hg.ErrKindNone {
				a.hgLoadDetail(p)
			}
		case hgPagePerson:
			if p.personErr.Kind != hg.ErrKindNone || (p.works != nil && p.works.err.Kind != hg.ErrKindNone) {
				a.hgLoadPerson(p)
			}
		case hgPagePlayer:
			if h.player != nil && (h.player.errInfo.Kind != hg.ErrKindNone || h.player.listErr.Kind != hg.ErrKindNone) {
				a.hgRetryPlayback()
			}
		}
		return
	}
	switch h.root {
	case hgRootOrbit:
		a.hgRetryOrbit(h)
	case hgRootDiscover:
		l := h.discoverList(h.discChannel)
		if l.err.Kind != hg.ErrKindNone {
			a.hgLoadDiscover(h.discChannel, len(l.items) == 0)
		}
	case hgRootRank:
		if h.rankErr.Kind != hg.ErrKindNone {
			a.hgLoadRank(len(h.rankItems) == 0)
		}
	case hgRootFilter:
		if h.filterPanelErr.Kind != hg.ErrKindNone {
			a.hgLoadFilterPanel(h.filterGenre)
		} else if h.filterResult.err.Kind != hg.ErrKindNone {
			a.hgLoadFilterResults(len(h.filterResult.items) == 0)
		}
	case hgRootNew:
		if h.newResult.err.Kind != hg.ErrKindNone {
			a.hgLoadNewReleases(len(h.newResult.items) == 0)
		}
	case hgRootFeed:
		for _, ch := range hgDiscoverChannels {
			if l := h.discoverList(ch); l.err.Kind != hg.ErrKindNone {
				a.hgLoadDiscover(ch, len(l.items) == 0)
			}
		}
	}
}

func (a *app) hgSelectDiscoverChannel(ch string) {
	h := a.ensureHG()
	if ch == "" {
		ch = hgDiscoverChannels[0]
	}
	if h.discChannel == ch {
		a.hgLoadDiscover(ch, true)
		return
	}
	h.discChannel = ch
	l := h.discoverList(ch)
	if !l.loaded && !l.loading {
		a.hgLoadDiscover(ch, true)
	}
}

func (a *app) hgPrefetchDiscoverCovers(h *hgApp, channel string) {
	if a.mode != modeHongguo || h == nil || h.img == nil {
		return
	}
	l := h.discoverList(channel)
	n := min(len(l.items), 12)
	for i := range n {
		h.img.getSized(l.items[i].CoverURL, coverEdge)
	}
}

func (a *app) hgResetDiscover() {
	h := a.hg
	for _, l := range h.discPages {
		l.reset()
	}
	h.orbit.offset, h.orbit.pendingAdvance = 0, false
	h.feed, h.feedIdx = nil, 0
	clear(h.feedSeen)
	if hp := h.player; hp != nil && hp.feed {
		// The active player still occupies the first slot when swiping down.
		h.feed = []hg.Series{hp.series}
		h.feedSeen[hp.series.ID] = true
	}
	if a.mode != modeHongguo {
		return
	}
	switch h.root {
	case hgRootDiscover:
		a.hgLoadDiscover(h.discChannel, true)
	case hgRootOrbit:
		a.hgEnsureOrbitLoaded()
	case hgRootFeed:
		a.hgFeedLoadMore()
	}
}

func (a *app) hgLoadDiscover(channel string, reset bool) {
	h := a.hg
	if h == nil || h.svc == nil {
		return
	}
	l := h.discoverList(channel)
	if len(l.ahead) > 0 && !l.stale {
		a.hgShowDiscoverAhead(h, channel, l, reset)
		return
	}
	a.hgFetchDiscover(h, channel, l, reset, false)
}

// hgShowDiscoverAhead shows the cards fetched ahead: in place of the grid's
// on a refresh, else after them. The feed goes on from where they end.
func (a *app) hgShowDiscoverAhead(h *hgApp, channel string, l *hgSeriesList, refresh bool) {
	shown := l.ahead
	l.ahead, l.aheadFailed = nil, false
	if refresh {
		// A page still on its way is the one after these: it stays ahead.
		l.items = shown
		l.list = ui.ListState{}
		l.footRows, l.full = 0, false
	} else {
		l.items = append(l.items, shown...)
	}
	l.err = hg.ErrorInfo{}
	a.hgPrefetchDiscoverCovers(h, channel)
	a.saveHGDiscoverCache(channel, l.items)
	a.onHGOrbitChannelLoaded(h, channel)
	a.hgHydrateDiscover(h, channel, l, l.gen, hgMissingScoreIDs(shown))
}

// hgPrefetchDiscover fetches the next 发现 page into the cards held ahead
// once the grid is full, until they make a screenful.
func (a *app) hgPrefetchDiscover(h *hgApp, channel string) {
	l := h.discoverList(channel)
	if !l.full || l.screenful == 0 || len(l.ahead) >= l.screenful || !l.hasMore || l.loading || l.stale ||
		l.aheadFailed || l.err.Kind != hg.ErrKindNone {
		return
	}
	a.hgFetchDiscover(h, channel, l, false, true)
}

func (a *app) hgFetchDiscover(h *hgApp, channel string, l *hgSeriesList, reset, intoAhead bool) {
	bgRefresh := reset && l.stale && len(l.items) > 0
	if bgRefresh {
		if l.loading {
			return
		}
		l.gen++
	} else if reset {
		l.reset()
	} else if l.loading || (!l.hasMore && l.loaded) {
		return
	}
	l.loading = true
	l.err = hg.ErrorInfo{}
	gen, cursor, svc := l.gen, l.cursor, h.svc
	if bgRefresh {
		cursor = ""
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		page, err := svc.Discover(ctx, channel, cursor)
		cancel()
		a.post(func() {
			if a.hg != h || l.gen != gen {
				return
			}
			l.loading = false
			if intoAhead {
				if err != nil {
					l.aheadFailed = true
					return
				}
				for _, s := range page.Items {
					if s.ID == "" || !l.seen[s.ID] {
						l.seen[s.ID] = true
						l.ahead = append(l.ahead, s)
						if h.img != nil && a.mode == modeHongguo {
							h.img.getSized(s.CoverURL, coverEdge)
						}
					}
				}
				l.hasMore = page.HasMore && page.Cursor != "" && page.Cursor != cursor
				l.cursor = page.Cursor
				return
			}
			if err != nil {
				l.err = hg.ClassifyError(err)
				if bgRefresh {
					l.stale = false
					l.loaded = true
				}
				return
			}
			if bgRefresh {
				l.items = nil
				l.seen = map[string]bool{}
				l.stale = false
			}
			l.loaded = true
			l.err = hg.ErrorInfo{}
			prevLen := len(l.items)
			l.appendUnique(page.Items)
			nextCursor := page.Cursor
			l.hasMore = page.HasMore && nextCursor != "" && nextCursor != cursor
			l.cursor = nextCursor
			a.hgPrefetchDiscoverCovers(h, channel)
			a.saveHGDiscoverCache(channel, l.items)
			a.onHGOrbitChannelLoaded(h, channel)
			a.hgHydrateDiscover(h, channel, l, gen, hgMissingScoreIDs(l.items[prevLen:]))
		})
	}()
}

const (
	hgDiscoverHydrateBatchSize = 10
	hgDiscoverHydrateTimeout   = 10 * time.Second
)

func hgMissingScoreIDs(items []hg.Series) []string {
	var ids []string
	for _, s := range items {
		if s.ID != "" && strings.TrimSpace(s.Score) == "" {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// hgHydrateDiscover fills missing heat/score (and episode/category metadata) for
// Discover items in the background via GetSeriesBatch (#400). Hongguo's Discover
// feed omits hot_score, while multi_video_detail returns it per 10-item batch.
func (a *app) hgHydrateDiscover(h *hgApp, channel string, l *hgSeriesList, gen int, ids []string) {
	if h == nil || h.svc == nil || l == nil || len(ids) == 0 {
		return
	}
	svc := h.svc
	go func() {
		for chunk := range slices.Chunk(ids, hgDiscoverHydrateBatchSize) {
			ctx, cancel := context.WithTimeout(context.Background(), hgDiscoverHydrateTimeout)
			got, err := svc.GetSeriesBatch(ctx, chunk)
			cancel()
			if err != nil || len(got) == 0 {
				continue
			}
			byID := make(map[string]hg.Series, len(got))
			for _, s := range got {
				if s.ID != "" {
					byID[s.ID] = s
				}
			}
			if len(byID) == 0 {
				continue
			}
			a.post(func() {
				if a.hg != h || l.gen != gen {
					return
				}
				changed := false
				for i := range l.items {
					detail, ok := byID[l.items[i].ID]
					if !ok {
						continue
					}
					merged := mergeHGDiscoverMeta(l.items[i], detail)
					if merged.Score != l.items[i].Score ||
						merged.EpisodeCount != l.items[i].EpisodeCount ||
						merged.StatusText != l.items[i].StatusText ||
						merged.Category != l.items[i].Category ||
						merged.ReleaseStatus != l.items[i].ReleaseStatus {
						l.items[i] = merged
						changed = true
					}
				}
				if changed {
					a.saveHGDiscoverCache(channel, l.items)
				}
			})
		}
	}()
}

// mergeHGDiscoverMeta enriches a Discover summary card with batch detail
// metadata without replacing existing non-empty display fields.
func mergeHGDiscoverMeta(base, detail hg.Series) hg.Series {
	out := base
	if out.Score == "" && detail.Score != "" {
		out.Score = detail.Score
	}
	if out.EpisodeCount == 0 && detail.EpisodeCount > 0 {
		out.EpisodeCount = detail.EpisodeCount
	}
	if out.ReleaseStatus == hg.ReleaseUnknown && detail.ReleaseStatus != hg.ReleaseUnknown {
		out.ReleaseStatus = detail.ReleaseStatus
	}
	if out.StatusText == "" && detail.StatusText != "" {
		out.StatusText = detail.StatusText
	}
	if !out.IsUpcoming() && detail.Finished {
		out.Finished = true
	}
	if out.Category == "" && detail.Category != "" {
		out.Category = detail.Category
	}
	if len(out.Tags) == 0 && len(detail.Tags) > 0 {
		out.Tags = detail.Tags
	}
	if len(out.Actors) == 0 && len(detail.Actors) > 0 {
		out.Actors = detail.Actors
	}
	if out.ContentType == 0 && detail.ContentType != 0 {
		out.ContentType = detail.ContentType
	}
	return out
}

func (a *app) hgLoadHotSearch() {
	h := a.hg
	if h == nil || h.svc == nil || h.hotLoaded || h.hotLoading || h.hotFailed {
		return
	}
	h.hotLoading = true
	svc := h.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		hot, err := svc.HotSearch(ctx)
		cancel()
		a.post(func() {
			if a.hg != h {
				return
			}
			h.hotLoading = false
			h.hotFailed = err != nil
			if err == nil {
				h.hot = hot
				h.hotLoaded = true
			}
		})
	}()
}

func (a *app) hgSuggest() {
	h := a.hg
	if h == nil || h.svc == nil {
		return
	}
	if strings.TrimSpace(a.query) == h.sugFor {
		a.cancelSuggestions()
		return
	}
	a.scheduleSuggestions(h.suggestDelay, hgRequestTimeout, h.svc.Suggest, func(q string, words []string) {
		if a.hg == h {
			h.sugs, h.sugFor = words, q
		}
	})
}

func (a *app) hgSearch(query string) {
	a.hgSearchWithFilter(query, hg.SearchAll, false)
}

// hgSearchFiltered opens hgPageSearch directly on filter without dispatching an
// intermediate hg.SearchAll request first.
func (a *app) hgSearchFiltered(query string, filter hg.SearchFilter) {
	a.hgSearchWithFilter(query, filter, true)
}

func (a *app) hgSearchWithFilter(query string, filter hg.SearchFilter, forceFilter bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return
	}
	if a.hub != nil {
		a.hub.RecordSearch(q, hub.Hongguo)
	}
	a.cancelSuggestions()
	h := a.ensureHG()
	a.query = q
	if top := h.top(); top != nil && top.kind == hgPagePlayer {
		// The results open in the drama's place, as in the other modes,
		// not over it still playing (#899).
		a.hgLeavePlayerPage()
	}
	p := h.top()
	if p == nil || p.search == nil {
		p = &hgPage{kind: hgPageSearch}
		h.stack = append(h.stack, p)
	} else if p.search.query == q {
		if forceFilter && p.search.filter != filter {
			a.hgSetSearchFilter(p, filter)
		}
		l := p.search.active()
		if l == nil {
			l = newHGSeriesList()
			p.search.results[p.search.filter] = l
		}
		if !l.loading && (!l.loaded || l.err.Kind != hg.ErrKindNone) {
			a.hgLoadSearch(p)
		}
		return
	} else {
		p.search.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.title = "搜索：" + q
	p.search = &hgSearchState{
		query:   q,
		filter:  filter,
		results: map[hg.SearchFilter]*hgSeriesList{filter: newHGSeriesList()},
		ctx:     ctx,
		cancel:  cancel,
	}
	a.hgLoadSearch(p)
}

func (a *app) hgSetSearchFilter(p *hgPage, filter hg.SearchFilter) {
	s := p.search
	if s.filter == filter {
		return
	}
	s.filter = filter
	if s.active() == nil {
		s.results[filter] = newHGSeriesList()
		a.hgLoadSearch(p)
	}
}

func (a *app) hgLoadSearch(p *hgPage) {
	h := a.hg
	if h == nil || h.svc == nil || h.top() != p {
		return
	}
	s := p.search
	l := s.active()
	if l.loading || (l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = hg.ErrorInfo{}
	filter, cursor, svc := s.filter, l.cursor, h.svc
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, hgRequestTimeout)
		defer cancel()
		page, err := svc.Search(ctx, s.query, cursor, filter)
		a.post(func() {
			if a.hg != h || s.ctx.Err() != nil {
				return
			}
			l.loading = false
			if err != nil {
				l.err = hg.ClassifyError(err)
				return
			}
			l.loaded = true
			added := l.appendUnique(page.Items)
			// Past a few pages 红果 answers the same results again, still
			// saying has_more: a page with nothing new ends the list.
			l.hasMore = page.HasMore && page.Cursor != "" && page.Cursor != cursor && added > 0
			l.cursor = page.Cursor
			if cursor == "" && l.hasMore && a.mode == modeHongguo && h.top() == p && s.filter == filter {
				a.hgLoadSearch(p)
			}
		})
	}()
}

func (a *app) hgSelectRankContent(rc hg.RankContent) {
	h := a.hg
	if h == nil {
		return
	}
	h.rankContent = rc.ID
	a.settingsSave.hgRankContent = rc.ID
	a.hgSaveCategories()
	board := ""
	for _, rb := range rc.Boards {
		if rb.Selected {
			board = rb.ID
			break
		}
	}
	if board == "" && len(rc.Boards) > 0 {
		board = rc.Boards[0].ID
	}
	h.rankBoard = board
	a.hgLoadRank(true)
}

func (a *app) hgSelectRankBoard(boardID string) {
	h := a.hg
	if h == nil {
		return
	}
	h.rankBoard = boardID
	a.hgLoadRank(true)
}

func (a *app) hgLoadRank(reset bool) {
	h := a.hg
	if h == nil || h.svc == nil {
		return
	}
	if reset {
		h.rankGen++
		h.rankItems = nil
		h.rankSeen = map[string]bool{}
		h.rankCursor = ""
		h.rankHasMore = false
		h.rankLoaded = false
		h.rankLoading = false
		h.rankErr = hg.ErrorInfo{}
		h.rankList = ui.ListState{}
	} else if h.rankLoading || (!h.rankHasMore && h.rankLoaded) {
		return
	}
	h.rankLoading = true
	h.rankErr = hg.ErrorInfo{}
	gen, content, board, cursor, svc := h.rankGen, h.rankContent, h.rankBoard, h.rankCursor, h.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		page, err := svc.ShortRank(ctx, content, board, cursor)
		cancel()
		a.post(func() {
			if a.hg != h || h.rankGen != gen {
				return
			}
			h.rankLoading = false
			if err != nil {
				h.rankErr = hg.ClassifyError(err)
				return
			}
			h.rankLoaded = true
			h.rankErr = hg.ErrorInfo{}
			if len(page.Contents) > 0 {
				h.rankContents = page.Contents
			}
			if page.Content != "" {
				h.rankContent = page.Content
			} else if h.rankContent == "" {
				for _, rc := range h.rankContents {
					if rc.Selected {
						h.rankContent = rc.ID
						break
					}
				}
				if h.rankContent == "" && len(h.rankContents) > 0 {
					h.rankContent = h.rankContents[0].ID
				}
			}
			if page.Board != "" {
				h.rankBoard = page.Board
			} else if h.rankBoard == "" {
				boards := h.activeRankBoards()
				for _, rb := range boards {
					if rb.Selected {
						h.rankBoard = rb.ID
						break
					}
				}
				if h.rankBoard == "" && len(boards) > 0 {
					h.rankBoard = boards[0].ID
				}
			}
			if h.rankSeen == nil {
				h.rankSeen = map[string]bool{}
			}
			for _, it := range page.Items {
				key := rankItemKey(it)
				if key != "" {
					if h.rankSeen[key] {
						continue
					}
					h.rankSeen[key] = true
				}
				if it.UserID != "" {
					if name := hgFirstNonEmpty(it.Actor, it.Title); name != "" {
						if h.actorIDs == nil {
							h.actorIDs = map[string]string{}
						}
						h.actorIDs[name] = it.UserID
					}
				}
				h.rankItems = append(h.rankItems, it)
			}
			nextCursor := page.Cursor
			h.rankHasMore = page.HasMore && nextCursor != "" && nextCursor != cursor
			h.rankCursor = nextCursor
		})
	}()
}

func rankItemKey(it hg.RankItem) string {
	if it.SeriesID != "" {
		return "s:" + it.SeriesID
	}
	if it.UserID != "" {
		return "u:" + it.UserID
	}
	if it.Title != "" {
		return fmt.Sprintf("t:%d:%s", it.Position, it.Title)
	}
	return ""
}

func (a *app) hgLoadFilterPanel(genre string) {
	h := a.hg
	if h == nil || h.svc == nil {
		return
	}
	h.filterPanelGen++
	h.filterPanelLoading = true
	h.filterPanelErr = hg.ErrorInfo{}
	gen, svc := h.filterPanelGen, h.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		rows, err := svc.ShortFilterPanel(ctx, genre)
		cancel()
		a.post(func() {
			if a.hg != h || h.filterPanelGen != gen {
				return
			}
			h.filterPanelLoading = false
			if err != nil {
				h.filterPanelErr = hg.ClassifyError(err)
				return
			}
			h.filterPanelLoaded = true
			h.filterPanelErr = hg.ErrorInfo{}
			h.filterRows = rows
			if h.filterSelected == nil {
				h.filterSelected = map[string]string{}
			}
			for _, row := range rows {
				if _, exists := h.filterSelected[row.Key]; exists {
					continue
				}
				for _, opt := range row.Options {
					if opt.Selected {
						h.filterSelected[row.Key] = opt.Value
						if row.Key == "genre" && h.filterGenre == "" {
							h.filterGenre = opt.Value
						}
						break
					}
				}
			}
			a.hgLoadFilterResults(true)
		})
	}()
}

func (a *app) hgSelectFilterOption(rowKey, value string) {
	h := a.hg
	if h == nil {
		return
	}
	if h.filterSelected == nil {
		h.filterSelected = map[string]string{}
	}
	if h.filterSelected[rowKey] == value {
		return
	}
	h.filterSelected[rowKey] = value
	if rowKey == "genre" {
		h.filterGenre = value
	}
	a.hgLoadFilterResults(true)
}

func (a *app) hgLoadFilterResults(reset bool) {
	h := a.hg
	if h == nil || h.svc == nil {
		return
	}
	l := h.filterResult
	if l == nil {
		l = newHGSeriesList()
		h.filterResult = l
	}
	if reset {
		l.reset()
	} else if l.loading || (!l.hasMore && l.loaded) {
		return
	}
	l.loading = true
	l.err = hg.ErrorInfo{}
	gen, genre, cursor, svc := l.gen, h.filterGenre, l.cursor, h.svc
	sel := maps.Clone(h.filterSelected)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		page, err := svc.ShortFilter(ctx, genre, sel, cursor)
		cancel()
		a.post(func() {
			if l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = hg.ClassifyError(err)
				return
			}
			l.loaded = true
			l.err = hg.ErrorInfo{}
			l.appendUnique(page.Items)
			nextCursor := page.Cursor
			l.hasMore = page.HasMore && nextCursor != "" && nextCursor != cursor
			l.cursor = nextCursor
		})
	}()
}

func (a *app) hgSelectNewDate(date string) {
	h := a.hg
	if h == nil {
		return
	}
	if h.newDate == date && h.newResult.loaded {
		return
	}
	h.newDate = date
	a.hgLoadNewReleases(true)
}

func (a *app) hgLoadNewReleases(reset bool) {
	h := a.hg
	if h == nil || h.svc == nil {
		return
	}
	l := h.newResult
	if l == nil {
		l = newHGSeriesList()
		h.newResult = l
	}
	if reset {
		l.reset()
		h.newFilter.onReset()
	} else if l.loading || (!l.hasMore && l.loaded) {
		return
	}
	l.loading = true
	l.err = hg.ErrorInfo{}
	gen, date, cursor, svc := l.gen, h.newDate, l.cursor, h.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		page, err := svc.NewReleases(ctx, date, cursor)
		cancel()
		a.post(func() {
			if l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = hg.ClassifyError(err)
				return
			}
			l.loaded = true
			l.err = hg.ErrorInfo{}
			if len(page.Days) > 0 {
				h.newDays = page.Days
				if h.newDate == "" {
					for _, d := range page.Days {
						if d.Selected {
							h.newDate = d.Date
							break
						}
					}
					if h.newDate == "" {
						h.newDate = page.Days[0].Date
					}
				}
			}
			l.appendUnique(page.Items)
			nextCursor := page.Cursor
			l.hasMore = page.HasMore && nextCursor != "" && nextCursor != cursor
			l.cursor = nextCursor
			a.hgOnNewReleasesUpdated()
		})
	}()
}

func (a *app) hgOpenDetail(seed hg.Series) {
	if seed.ID == "" {
		return
	}
	h := a.ensureHG()
	a.hgCheckAuth()
	a.hgSeenRelease(seed.ID)
	h.seenTrackUpdate(seed.ID, seed.EpisodeCount)
	title := seed.Title
	if title == "" {
		title = "剧集详情"
	}
	p := &hgPage{
		kind:     hgPageDetail,
		title:    title,
		seriesID: seed.ID,
		series:   seed,
		isComic:  hgInferComicContext(h, seed),
		reviews:  newHGCommentFeed(seed.ID, ""),
	}
	if cached := h.detailCache[seed.ID]; cached != nil && time.Since(cached.savedAt) < hgDetailCacheTTL {
		p.series = mergeHGSeries(p.series, cached.series)
		if cached.series.ContentType != 0 && p.series.ContentType == 0 {
			p.series.ContentType = cached.series.ContentType
		}
		if cached.isComic || hgIsComicSeries(p.series) {
			p.isComic = true
		}
		if p.series.Title != "" {
			p.title = p.series.Title
		}
		if len(cached.episodes) > 0 {
			p.episodes = slices.Clone(cached.episodes)
			p.epLoaded = true
			if h.hist != nil {
				if entry, ok := hgMergedProgress(h, seed.ID); ok {
					p.epGroup = hgResumeEpisodeIndex(p.episodes, entry) / hgEpisodeGroupSize
				}
			}
		} else if cached.epLoaded {
			p.epLoaded = true
		}
		if len(cached.seasons) > 0 {
			p.seasons = slices.Clone(cached.seasons)
		}
		if len(cached.recommends) > 0 && cached.isComic == p.isComic {
			p.recommends = slices.Clone(cached.recommends)
			p.recFallback = cached.recFallback
		}
		if cached.relatedLoaded {
			p.related = cached.related.Clone()
			p.relatedLoaded = true
		}
	}
	h.stack = append(h.stack, p)
	if len(p.episodes) > 0 {
		a.hgPrefetchDetailTargetEpisode(p)
	}
	a.hgLoadDetail(p)
}

func (a *app) hgSwitchSeason(p *hgPage, s hg.Season) {
	if p == nil || p.kind != hgPageDetail || s.SeriesID == "" || s.SeriesID == p.seriesID {
		return
	}
	p.closePrefetch()
	p.seriesID = s.SeriesID
	a.hg.seenTrackUpdate(s.SeriesID, s.EpisodeCount)
	statusText := s.StatusText
	if s.IsUpcoming() && statusText == "待上线" {
		statusText = ""
	}
	prevContentType := p.series.ContentType
	p.series = hg.Series{
		ID:            s.SeriesID,
		Title:         hgFirstNonEmpty(s.Title, p.series.Title),
		CoverURL:      hgFirstNonEmpty(s.CoverURL, p.series.CoverURL),
		EpisodeCount:  s.EpisodeCount,
		ReleaseStatus: s.ReleaseStatus,
		StatusText:    statusText,
		ContentType:   prevContentType,
	}
	for i := range p.seasons {
		p.seasons[i].Current = p.seasons[i].SeriesID == s.SeriesID
	}
	p.title = hgFirstNonEmpty(s.Title, "剧集详情")
	p.episodes = nil
	p.epLoaded = false
	p.recommends = nil
	p.recFallback = false
	p.related = hg.RelatedWorks{}
	p.relatedLoaded = false
	p.relatedLoading = false
	p.relatedGen++
	if a.hg != nil {
		if cached := a.hg.detailCache[s.SeriesID]; cached != nil && cached.relatedLoaded && time.Since(cached.savedAt) < hgDetailCacheTTL {
			p.related = cached.related.Clone()
			p.relatedLoaded = true
		}
	}
	p.reviews = newHGCommentFeed(s.SeriesID, "")
	p.epGroup = 0
	a.hgLoadDetail(p)
}

func (a *app) hgPrefetchDetailTargetEpisode(p *hgPage) {
	h := a.hg
	if h == nil || h.svc == nil || p == nil || p.kind != hgPageDetail || len(p.episodes) == 0 {
		return
	}
	idx := 0
	if h.hist != nil && p.seriesID != "" {
		if entry, ok := hgMergedProgress(h, p.seriesID); ok {
			idx = hgResumeEpisodeIndex(p.episodes, entry)
		}
	}
	if idx < 0 || idx >= len(p.episodes) {
		idx = 0
	}
	ep := p.episodes[idx]
	if ep.ID == "" {
		return
	}
	if p.prefetchEpID == ep.ID && (p.prefetchCh != nil || (p.prefetchPB != nil && !hg.IsExpired(*p.prefetchPB, time.Now()))) {
		return
	}
	p.closePrefetch()
	p.prefetchEpID = ep.ID
	pending := make(chan *hg.Playback, 1)
	p.prefetchCh = pending
	gen, epID, svc, quality := p.prefetchGen, ep.ID, h.svc, a.quality
	prewarm := a.win != nil && a.openHGStream == nil && !a.hgSourceReader
	go func() {
		pb, err := hgResolvePrefetch(svc, epID, pending)
		a.post(func() {
			if a.hg != h || p.prefetchGen != gen || p.prefetchEpID != epID {
				return
			}
			p.prefetchCh = nil
			if err == nil {
				p.prefetchPB = &pb
				if prewarm {
					p.prefetchURL, p.prefetchWarm = hgStartPrewarm(pb, quality, svc.MediaClient())
				}
			}
		})
	}()
}

func (a *app) hgFetchDetailEpisodes(p *hgPage, gen int, id string) {
	h := a.hg
	if h == nil || h.svc == nil || p == nil || id == "" {
		return
	}
	p.epLoading = true
	p.epErr = hg.ErrorInfo{}
	svc := h.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		eps, err := svc.ListEpisodes(ctx, id)
		cancel()
		a.post(func() {
			if p.gen != gen {
				return
			}
			p.epLoading = false
			if err != nil {
				if p.series.IsUpcoming() && hg.ClassifyError(err).Kind == hg.ErrKindAnonymousLimited {
					p.epLoaded = true
					p.epErr = hg.ErrorInfo{}
					h.saveDetailCache(p)
					return
				}
				p.epErr = hg.ClassifyError(err)
				return
			}
			p.epLoaded = true
			p.epErr = hg.ErrorInfo{}
			p.episodes = eps
			if len(eps) == 0 && hgWatched(h, id) {
				p.epErr = hgEpisodesMissing
			}
			if len(eps) > 0 {
				if p.series.EpisodeCount == 0 {
					p.series.EpisodeCount = len(eps)
				}
				if p.series.IsUpcoming() || p.series.ReleaseStatus == hg.ReleaseUnknown {
					p.series.ReleaseStatus = hg.ReleaseReleased
				}
			} else if p.series.ReleaseStatus == hg.ReleaseUnknown && !hgWatched(h, id) {
				p.series.ReleaseStatus = hg.ReleaseUpcoming
			}
			if h.hist != nil {
				if entry, ok := hgMergedProgress(h, id); ok {
					idx := hgResumeEpisodeIndex(eps, entry)
					p.epGroup = idx / hgEpisodeGroupSize
				}
			}
			h.saveDetailCache(p)
			a.hgPrefetchDetailTargetEpisode(p)
		})
	}()
}

func (a *app) hgLoadDetail(p *hgPage) {
	h := a.hg
	if h == nil || h.svc == nil || p == nil || p.seriesID == "" {
		return
	}
	p.gen++
	p.loading = true
	p.epLoading = false
	p.epLoaded = false
	p.seasonsLoading = true
	p.recLoading = true
	p.relatedLoading = true
	p.err = hg.ErrorInfo{}
	p.epErr = hg.ErrorInfo{}
	gen, id, svc := p.gen, p.seriesID, h.svc
	hgSettleRelease(h, &p.series)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		detail, err := svc.GetSeries(ctx, id)
		cancel()
		a.post(func() {
			if p.gen != gen {
				return
			}
			p.loading = false
			if err != nil {
				p.relatedLoading = false
				p.err = hg.ClassifyError(err)
				return
			}
			p.err = hg.ErrorInfo{}
			p.series = mergeHGSeries(p.series, detail)
			hgSettleRelease(h, &p.series)
			if h.top() == p {
				h.seenTrackUpdate(id, detail.EpisodeCount)
			}
			if detail.ContentType != 0 {
				p.series.ContentType = detail.ContentType
			}
			if !p.isComic && hgIsComicSeries(p.series) {
				p.isComic = true
				a.hgLoadDetailRecommends(p, gen, id)
			}
			if p.series.Title != "" {
				p.title = p.series.Title
			}
			if p.series.IsUpcoming() && len(p.episodes) == 0 {
				p.epLoading = false
				p.epLoaded = true
				p.epErr = hg.ErrorInfo{}
			} else if !p.epLoading && !p.epLoaded && len(p.episodes) == 0 {
				a.hgFetchDetailEpisodes(p, gen, id)
			}
			h.saveDetailCache(p)
			a.hgLoadDetailRelated(p, gen, id)
		})
	}()

	if !p.series.IsUpcoming() || len(p.episodes) > 0 {
		a.hgFetchDetailEpisodes(p, gen, id)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		seasons, err := svc.Seasons(ctx, id)
		cancel()
		a.post(func() {
			if p.gen != gen {
				return
			}
			p.seasonsLoading = false
			if err == nil {
				if len(seasons) > 1 || len(p.seasons) <= 1 {
					p.seasons = seasons
				}
				for i := range p.seasons {
					p.seasons[i].Current = p.seasons[i].SeriesID == p.seriesID
					if p.seasons[i].Current && p.series.ReleaseStatus == hg.ReleaseUnknown && p.seasons[i].ReleaseStatus != hg.ReleaseUnknown {
						p.series.ReleaseStatus = p.seasons[i].ReleaseStatus
					}
				}
				hgPruneDetailRecommends(p)
				h.saveDetailCache(p)
			}
		})
	}()

	a.hgLoadDetailRecommends(p, gen, id)

	if p.reviews == nil || p.reviews.seriesID != id {
		p.reviews = newHGCommentFeed(id, "")
	}
	a.hgLoadCommentFeed(p.reviews, true)
}

func mergeHGSeries(base, detail hg.Series) hg.Series {
	out := base
	if detail.ID != "" {
		out.ID = detail.ID
	}
	if detail.Title != "" {
		out.Title = detail.Title
	}
	if detail.CoverURL != "" {
		out.CoverURL = detail.CoverURL
	}
	if detail.Abstract != "" {
		out.Abstract = detail.Abstract
	}
	if detail.Score != "" {
		out.Score = detail.Score
	}
	if detail.Category != "" {
		out.Category = detail.Category
	}
	if detail.ReleaseStatus != hg.ReleaseUnknown {
		out.ReleaseStatus = detail.ReleaseStatus
	}
	if detail.StatusText != "" {
		keepBaseUpcomingNote := out.IsUpcoming() &&
			base.StatusText != "" && base.StatusText != "暂未上线" && base.StatusText != "待上线" &&
			(detail.StatusText == "暂未上线" || detail.StatusText == "待上线")
		if !keepBaseUpcomingNote {
			out.StatusText = detail.StatusText
		}
	}
	if detail.AlbumID != "" {
		out.AlbumID = detail.AlbumID
	}
	if detail.EpisodeCount > 0 {
		out.EpisodeCount = detail.EpisodeCount
	}
	if detail.FollowCount > 0 {
		out.FollowCount = detail.FollowCount
	}
	if out.IsUpcoming() {
		out.Finished = false
	} else if detail.Finished {
		out.Finished = true
	}
	if len(detail.Actors) > 0 {
		out.Actors = detail.Actors
	}
	if len(detail.Tags) > 0 {
		out.Tags = detail.Tags
	}
	if detail.RelatedNovel != nil {
		rn := *detail.RelatedNovel
		if len(detail.RelatedNovel.Tags) > 0 {
			rn.Tags = append([]string(nil), detail.RelatedNovel.Tags...)
		}
		out.RelatedNovel = &rn
	}
	return out
}

func hgResumeEpisodeIndex(episodes []hg.Episode, entry hg.WatchEntry) int {
	if len(episodes) == 0 {
		return 0
	}
	if entry.EpisodeID != "" {
		for i, ep := range episodes {
			if ep.ID == entry.EpisodeID {
				return i
			}
		}
	}
	if entry.EpisodeIndex > 0 {
		for i, ep := range episodes {
			if ep.Index == entry.EpisodeIndex {
				return i
			}
		}
		if entry.EpisodeIndex-1 < len(episodes) {
			return entry.EpisodeIndex - 1
		}
	}
	return 0
}

// hgIsFavorited tells whether seriesID is in 追剧: on this device or on the
// signed-in account's shelf.
func hgIsFavorited(h *hgApp, seriesID string) bool {
	if h == nil || seriesID == "" {
		return false
	}
	if h.hist != nil && h.hist.IsFavorited(seriesID) {
		return true
	}
	return h.auth.signedIn && slices.ContainsFunc(h.auth.favs, func(f hg.CloudFavorite) bool { return f.Series.ID == seriesID })
}

func (a *app) hgToggleFavorite(series hg.Series) {
	a.hgSetFavorite(series, !hgIsFavorited(a.ensureHG(), series.ID))
}

// hgSetFavorite puts series in 追剧 or takes it out, on this device and on
// the signed-in account.
func (a *app) hgSetFavorite(series hg.Series, on bool) {
	h := a.ensureHG()
	if h.hist == nil || series.ID == "" {
		return
	}
	if h.hist.IsFavorited(series.ID) != on {
		h.trackRev++
		if _, err := h.hist.ToggleFavorite(series); err != nil {
			a.toast = "追剧操作失败：" + err.Error()
			return
		}
	}
	if on {
		if h.updates.byID == nil {
			h.updates = loadHGTrackUpdates(h.cfg.ProfileDir)
		}
		h.updates.byID[series.ID] = hgTrackSnapshot{SeenEpisodes: series.EpisodeCount, LatestEpisodes: series.EpisodeCount, Finished: series.Finished || series.ReleaseStatus == hg.ReleaseFinished}
	} else {
		delete(h.updates.byID, series.ID)
	}
	h.saveTrackUpdates()
	a.toast = onOff(on, "已加入追剧", "已取消追剧")
	a.hgSyncFavorite(series, on)
}

// hgRemoveHistory takes a series out of 最近观看 on this device. A record
// the account keeps stays there, but out of this list until the series is
// played again (#348).
func (a *app) hgRemoveHistory(seriesID string, inCloud bool) {
	h := a.ensureHG()
	if h.hist == nil || seriesID == "" {
		return
	}
	h.trackRev++
	if err := h.hist.RemoveHistory(seriesID); err != nil {
		a.toast = "删除观看记录失败：" + err.Error()
		return
	}
	a.forgetHubItem(hub.Item{Source: hub.Hongguo, ID: seriesID})
	a.toast = onOff(inCloud, "已从本机的最近观看移除，红果账号里的记录不变", "已删除观看记录")
}

func (a *app) hgOpenPerson(userID, name, avatarURL string) {
	userID = strings.TrimSpace(userID)
	name = strings.TrimSpace(name)
	if userID == "" && name == "" {
		return
	}
	h := a.ensureHG()
	if userID == "" && name != "" {
		userID = h.actorIDs[name]
	}
	title := hgFirstNonEmpty(name, "演员主页")
	p := &hgPage{
		kind:   hgPagePerson,
		title:  title,
		userID: userID,
		person: hg.Person{
			UserID:    userID,
			Name:      name,
			AvatarURL: avatarURL,
		},
		works: newHGSeriesList(),
	}
	h.stack = append(h.stack, p)
	a.hgLoadPerson(p)
}

func (a *app) hgLoadPerson(p *hgPage) {
	h := a.hg
	if h == nil || h.svc == nil || p == nil || p.kind != hgPagePerson {
		return
	}
	p.gen++
	p.personErr = hg.ErrorInfo{}
	if p.userID != "" {
		p.personLoading = true
		gen, uid, svc := p.gen, p.userID, h.svc
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
			person, err := svc.Person(ctx, uid)
			cancel()
			a.post(func() {
				if p.gen != gen {
					return
				}
				p.personLoading = false
				if err != nil {
					p.personErr = hg.ClassifyError(err)
					return
				}
				p.personErr = hg.ErrorInfo{}
				if person.UserID != "" {
					p.person.UserID = person.UserID
				}
				if person.Name != "" {
					p.person.Name = person.Name
					p.title = person.Name
				}
				if person.AvatarURL != "" {
					p.person.AvatarURL = person.AvatarURL
				}
				if person.Intro != "" {
					p.person.Intro = person.Intro
				}
				if person.WorksCount > 0 {
					p.person.WorksCount = person.WorksCount
				}
			})
		}()
	}
	a.hgLoadPersonWorks(p, true)
}

func (a *app) hgLoadPersonWorks(p *hgPage, reset bool) {
	h := a.hg
	if h == nil || h.svc == nil || p == nil || p.works == nil {
		return
	}
	l := p.works
	if reset {
		l.reset()
	} else if l.loading || (!l.hasMore && l.loaded) {
		return
	}
	l.loading = true
	l.err = hg.ErrorInfo{}
	gen, uid, name, cursor, svc := l.gen, p.userID, p.person.Name, l.cursor, h.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		var (
			page hg.Page[hg.Series]
			err  error
		)
		if uid != "" {
			page, err = svc.PersonWorks(ctx, uid, cursor)
		} else {
			page, err = svc.Search(ctx, name, cursor, hg.SearchAll)
		}
		cancel()
		a.post(func() {
			if l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = hg.ClassifyError(err)
				return
			}
			l.loaded = true
			l.err = hg.ErrorInfo{}
			added := l.appendUnique(page.Items)
			nextCursor := page.Cursor
			l.hasMore = page.HasMore && nextCursor != "" && nextCursor != cursor && added > 0 // as hgLoadSearch
			l.cursor = nextCursor
		})
	}()
}

func hgFirstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
