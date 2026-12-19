package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/media"
	"douyin/internal/xm"
)

const (
	xmRequestTimeout  = 20 * time.Second
	xmImageMaxBytes   = 8 << 20
	xmAlbumPageSize   = 24
	xmTrackPageSize   = 200
	xmCheckpointEvery = 15 * time.Second
	xmMaxContentW     = 1480
	xmListenFlushSec  = 60
	xmListenMaxTickDt = 5 * time.Second
	xmCardMinW        = 156
	xmCardGap         = 18
	xmPlayerBarH      = 76
)

var (
	xmIconHeadphones = strokeIcon(`<path d="M3 18v-6a9 9 0 0 1 18 0v6"/><path d="M21 19a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2h3zM3 19a2 2 0 0 0 2 2h1a2 2 0 0 0 2-2v-3a2 2 0 0 0-2-2H3z"/>`)
	xmIconManuscript = strokeIcon(`<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/><path d="M8 13h8"/><path d="M8 17h6"/>`)
	xmIconPrevTrack  = fillIcon(`<path d="M6 5h2.2v14H6zM18 5.6v12.8c0 .7-.8 1.1-1.4.7L8.8 12.7c-.5-.4-.5-1.1 0-1.4l7.8-6.4c.6-.4 1.4 0 1.4.7z"/>`)
	xmIconNextTrack  = fillIcon(`<path d="M15.8 5H18v14h-2.2zM6 5.6v12.8c0 .7.8 1.1 1.4.7l7.8-6.4c.5-.4.5-1.1 0-1.4L7.4 4.9C6.8 4.5 6 4.9 6 5.6z"/>`)
)

var xmSpeedPresets = []float64{0.75, 1.0, 1.25, 1.5, 2.0, 2.5, 3.0}

var xmCategorySorts = []struct {
	code  int
	label string
}{
	{1, "综合"},
	{2, "最新"},
	{3, "最热"},
}

type xmAudioPlayer interface {
	Play()
	Pause()
	Seek(time.Duration)
	SetSpeed(float64)
	Ended() bool
	Playing() bool
	Position() time.Duration
	Duration() time.Duration
	SetMuted(bool)
	SetVolume(float64)
	SetLoudnessNorm(bool)
	Err() error
	Close()
}

// openXMAudioStream opens rawURL as a Ximalaya track's player. A failed
// open is a nil player: a nil *media.Music in the interface would pass the
// callers' nil checks and panic in Close (#940).
func openXMAudioStream(ctx context.Context, rawURL string, opts media.StreamOptions) (xmAudioPlayer, error) {
	m, err := media.OpenAudio(ctx, rawURL, opts)
	if err != nil {
		return nil, err
	}
	return m, nil
}

type xmRootKind uint8

const (
	xmRootRecommend xmRootKind = iota
	xmRootCategory
	xmRootRank
	xmRootSub
)

var xmRoots = []struct {
	key   string
	icon  *ui.SVG
	label string
	root  xmRootKind
	tab   xmSubTab
}{
	{key: "rec", icon: iconCompass, label: "推荐", root: xmRootRecommend},
	{key: "cat", icon: iconGrid, label: "分类", root: xmRootCategory},
	{key: "rank", icon: iconTrend, label: "榜单", root: xmRootRank},
	{key: "sub", icon: iconUser, label: "我的", root: xmRootSub, tab: xmSubAll},
	{key: "hist", icon: iconHistory, label: "历史", root: xmRootSub, tab: xmSubHistory},
}

type xmSubTab uint8

const (
	xmSubAll xmSubTab = iota
	xmSubAlbums
	xmSubHistory
)

type xmSearchTab uint8

const (
	xmSearchTabAlbums xmSearchTab = iota
	xmSearchTabTracks
)

type xmPageKind uint8

const (
	xmPageSearch xmPageKind = iota
	xmPageDetail
)

type xmPage struct {
	kind   xmPageKind
	title  string
	search *xmSearchState
	detail *xmDetailState
}

type xmAlbumList struct {
	items   []xm.Album
	seen    map[string]bool
	page    int
	hasMore bool
	loaded  bool
	loading bool
	err     string
	list    ui.ListState
	gen     int
}

func newXMAlbumList() *xmAlbumList {
	return &xmAlbumList{seen: map[string]bool{}, hasMore: true}
}

func (l *xmAlbumList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[string]bool{}
	l.page = 0
	l.hasMore = true
	l.loaded = false
	l.loading = false
	l.err = ""
	l.list = ui.ListState{}
}

func (l *xmAlbumList) appendUnique(items []xm.Album) int {
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	added := 0
	for _, al := range items {
		id := strings.TrimSpace(al.ID)
		if id != "" {
			if l.seen[id] {
				continue
			}
			l.seen[id] = true
		}
		l.items = append(l.items, al)
		added++
	}
	return added
}

type xmTrackList struct {
	items   []xm.Track
	seen    map[string]bool
	page    int
	hasMore bool
	loaded  bool
	loading bool
	err     string
	list    ui.ListState
	gen     int
}

func newXMTrackList() *xmTrackList {
	return &xmTrackList{seen: map[string]bool{}, hasMore: true}
}

func (l *xmTrackList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[string]bool{}
	l.page = 0
	l.hasMore = true
	l.loaded = false
	l.loading = false
	l.err = ""
	l.list = ui.ListState{}
}

func (l *xmTrackList) appendUnique(items []xm.Track) int {
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	added := 0
	for _, tr := range items {
		id := strings.TrimSpace(tr.ID)
		if id != "" {
			if l.seen[id] {
				continue
			}
			l.seen[id] = true
		}
		l.items = append(l.items, tr)
		added++
	}
	return added
}

type xmSearchState struct {
	keyword string
	tab     xmSearchTab
	albums  *xmAlbumList
	tracks  *xmTrackList
}

type xmDetailState struct {
	albumID       string
	album         xm.Album
	detailLoaded  bool
	detailLoading bool
	detailErr     string
	introOpen     bool

	ascending     bool
	orderToggled  bool
	page          int
	maxPage       int
	totalTracks   int
	tracks        []xm.Track
	tracksLoaded  bool
	tracksLoading bool
	tracksErr     string
	subBusy       bool

	detailGen int
	tracksGen int
	list      ui.ListState
}

type xmPlayerState struct {
	active       bool
	album        xm.Album
	track        xm.Track
	source       xm.PlaySource
	audio        xmAudioPlayer
	loading      bool
	paused       bool
	ended        bool
	advancing    bool
	errMsg       string
	resume       time.Duration
	lastPos      time.Duration
	lastDur      time.Duration
	lastReportAt time.Time
	loadGen      int
	cancel       context.CancelFunc

	// Lite listen-time ledger: listenAcc accumulates speed-weighted played
	// seconds not yet reported, listenDebt holds seconds whose report failed
	// and must be retried, listenLastTick is the wall clock of the previous
	// xmTick. All three are main-thread only; failures re-enter through a.post.
	listenAcc      float64
	listenDebt     int
	listenLastTick time.Time

	queue          []xm.Track
	queueIdx       int
	queueAlbumID   string
	queuePage      int
	queueMaxPage   int
	queuePageSize  int
	queueAscending bool
	advanceGen     int

	bgStop chan struct{}
}

func (pl *xmPlayerState) position() time.Duration {
	if pl.audio != nil {
		if pos := pl.audio.Position(); pos >= 0 {
			pl.lastPos = pos
			return pos
		}
	}
	if pl.lastPos > 0 {
		return pl.lastPos
	}
	return pl.resume
}

func (pl *xmPlayerState) duration() time.Duration {
	if pl.audio != nil {
		if dur := pl.audio.Duration(); dur > 0 {
			pl.lastDur = dur
			return dur
		}
	}
	if pl.lastDur > 0 {
		return pl.lastDur
	}
	if pl.source.DurationSec > 0 {
		return time.Duration(pl.source.DurationSec) * time.Second
	}
	if pl.track.DurationSec > 0 {
		return time.Duration(pl.track.DurationSec) * time.Second
	}
	return 0
}

type xmManuscriptDrawer struct {
	trackID string
	text    string
	loaded  bool
	loading bool
	err     string
	gen     int
	scroll  ui.ScrollState
}

type xmCommentsDrawer struct {
	trackID string
	items   []xm.Comment
	page    int
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	list    ui.ListState
}

type xmApp struct {
	cfg   xm.Config
	svc   xm.Service
	img   *images
	root  xmRootKind
	stack []*xmPage

	maintaining bool

	searchBox     ui.Handle
	searchFieldEl ui.Element
	hotWords      []string
	hotLoaded     bool
	hotLoading    bool

	channels        []xm.HomeChannel
	channelIdx      int
	tabID           int
	channelsLoaded  bool
	channelsLoading bool
	channelsErr     string
	feed            xm.HomeFeed
	feedLoaded      bool
	feedLoading     bool
	feedErr         string
	feedGen         int
	feedList        ui.ListState

	cats        []xm.Category
	catID       int
	catSort     int
	catsLoaded  bool
	catsLoading bool
	catsErr     string
	catAlbums   *xmAlbumList

	boards        []xm.RankBoard
	boardIdx      int
	boardsLoaded  bool
	boardsLoading bool
	boardsErr     string
	rankAlbums    []xm.Album
	rankLoaded    bool
	rankLoading   bool
	rankErr       string
	rankGen       int
	rankList      ui.ListState

	subTab      xmSubTab
	subs        []xm.Album
	subsLoaded  bool
	subsLoading bool
	subsErr     string
	subsGen     int
	hist        []xm.HistoryEntry
	histLoaded  bool
	histLoading bool
	histErr     string
	histGen     int
	subList     ui.ListState

	player         xmPlayerState
	manuscriptOpen bool
	manuscript     xmManuscriptDrawer
	commentsOpen   bool
	comments       xmCommentsDrawer

	signedIn    bool
	session     xm.Session
	accountOpen bool
	logoutBusy  bool
	auth        xmAuthState
}

func newXMApp(cfg xm.Config, svc xm.Service) *xmApp {
	x := &xmApp{
		cfg:       cfg,
		svc:       svc,
		catSort:   1,
		catAlbums: newXMAlbumList(),
	}
	if svc != nil {
		x.signedIn = svc.LoggedIn()
		x.session = svc.CurrentSession()
	}
	return x
}

func (x *xmApp) initImages(a *app) {
	if x == nil {
		return
	}
	var hc *http.Client
	if x.svc != nil {
		hc = x.svc.MediaClient()
	}
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	im := newImages(func(rawURL string) ([]byte, error) {
		norm := xm.NormalizeImageURL(rawURL)
		u, err := url.Parse(strings.TrimSpace(norm))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, errors.New("xm: invalid image url")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", xm.DefaultWebUserAgent)
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("xm image http %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, xmImageMaxBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > xmImageMaxBytes {
			return nil, errors.New("xm: image too large")
		}
		return data, nil
	}, a.post)
	if a.cacheDir != "" {
		im.cacheDir = filepath.Join(a.cacheDir, "xm-covers")
	}
	im.releasePixels = a.win != nil
	x.img = im
}

func (x *xmApp) top() *xmPage {
	if x == nil || len(x.stack) == 0 {
		return nil
	}
	return x.stack[len(x.stack)-1]
}

func (x *xmApp) inputFocused(c *ui.Context) bool {
	if x == nil {
		return false
	}
	return c.Focused(x.searchBox) || c.Focused(x.auth.cookieBox)
}

func xmFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func xmPageInset(listW float32) float32 {
	if listW > xmMaxContentW+40 {
		return (listW - xmMaxContentW) / 2
	}
	return 16
}

func xmAlbumCols(listW, inset float32) int {
	inner := max(340, listW-inset*2-barGutter)
	return max(2, min(7, int((inner+xmCardGap)/(xmCardMinW+xmCardGap))))
}

func (a *app) xmListW(c *ui.Context) float32 {
	w, _ := a.roomSize(c)
	return max(320, w-a.pageLeft())
}

func xmDurationClock(sec int) string {
	if sec <= 0 {
		return "0:00"
	}
	return fmtClock(time.Duration(sec) * time.Second)
}

func xmFormatSpeed(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	s = strings.TrimRight(s, "0")
	if strings.HasSuffix(s, ".") {
		s += "0"
	}
	return s + "x"
}

func (a *app) xmEnsureActiveLoaded() {
	x := a.xm
	if x == nil || x.svc == nil {
		return
	}
	x.signedIn = x.svc.LoggedIn()
	x.session = x.svc.CurrentSession()
	a.xmEnsureMaintain()
	a.xmEnsureHotWords()

	pl := &x.player
	if pl.active && pl.audio == nil && !pl.loading && !pl.paused && !pl.ended && pl.track.ID != "" {
		a.xmOpenTrackStream(pl.album, pl.track, pl.resume, false)
	}

	if top := x.top(); top != nil {
		switch top.kind {
		case xmPageSearch:
			a.xmEnsureSearchLoaded(top.search)
		case xmPageDetail:
			a.xmEnsureDetailLoaded(top.detail)
		}
		return
	}
	switch x.root {
	case xmRootRecommend:
		a.xmEnsureRecommendLoaded()
	case xmRootCategory:
		a.xmEnsureCategoryLoaded()
	case xmRootRank:
		a.xmEnsureRankLoaded(false)
	case xmRootSub:
		a.xmEnsureSubLoaded(false)
	}
}

// xmEnsureMaintain kicks the once-per-day listen-time upkeep in the
// background when the account is signed in and a pass is still owed. The
// client itself records the day per account, so repeated activation of the
// ximalaya module does not repeat the pass.
func (a *app) xmEnsureMaintain() {
	x := a.xm
	if x == nil || x.svc == nil || x.maintaining || !x.signedIn {
		return
	}
	if !x.svc.MaintainDue() {
		return
	}
	x.maintaining = true
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		rep, err := svc.Maintain(ctx)
		cancel()
		a.post(func() {
			x.maintaining = false
			switch {
			case err == nil && rep.ToppedUp:
				a.toast = fmt.Sprintf("听时余额已补足：%d 分钟", rep.BalanceAfter/60)
			case err != nil && errors.Is(err, xm.ErrRewardRejected):
				a.toast = "听时领取被服务端拒绝，明天自动重试"
			}
		})
	}()
}

func (a *app) xmSelectRoot(root xmRootKind) {
	x := a.ensureXM()
	same := len(x.stack) == 0 && x.root == root
	x.stack = nil
	x.root = root
	if same {
		switch root {
		case xmRootRecommend:
			a.xmLoadHomeFeed(true)
		case xmRootCategory:
			x.catAlbums.reset()
			a.xmLoadCategoryAlbums(true)
		case xmRootRank:
			a.xmEnsureRankLoaded(true)
		case xmRootSub:
			a.xmEnsureSubLoaded(true)
		}
		return
	}
	a.xmEnsureActiveLoaded()
}

func (a *app) xmSelectSubTab(tab xmSubTab) {
	x := a.ensureXM()
	same := len(x.stack) == 0 && x.root == xmRootSub && x.subTab == tab
	x.stack = nil
	x.root = xmRootSub
	if x.subTab != tab {
		x.subTab = tab
		x.subList = ui.ListState{}
	}
	if same {
		a.xmEnsureSubLoaded(true)
		return
	}
	a.xmEnsureActiveLoaded()
}

func (a *app) xmPop() bool {
	x := a.xm
	if x == nil || len(x.stack) == 0 {
		return false
	}
	x.stack = x.stack[:len(x.stack)-1]
	a.xmEnsureActiveLoaded()
	return true
}

func (a *app) xmEscape() {
	x := a.xm
	if x == nil {
		return
	}
	if x.auth.open {
		a.xmCloseLogin()
		return
	}
	if x.accountOpen {
		x.accountOpen = false
		return
	}
	if x.manuscriptOpen {
		x.manuscriptOpen = false
		return
	}
	if x.commentsOpen {
		x.commentsOpen = false
		return
	}
	a.xmPop()
}

func (a *app) xmEnsureHotWords() {
	x := a.xm
	if x == nil || x.svc == nil || x.hotLoaded || x.hotLoading {
		return
	}
	x.hotLoading = true
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		words, err := svc.HotWords(ctx)
		cancel()
		a.post(func() {
			if a.xm != x {
				return
			}
			x.hotLoading = false
			if err == nil {
				x.hotLoaded = true
				x.hotWords = words
			}
		})
	}()
}

func (a *app) xmEnsureRecommendLoaded() {
	x := a.xm
	if x == nil || x.svc == nil {
		return
	}
	if !x.channelsLoaded && !x.channelsLoading {
		x.channelsLoading = true
		x.channelsErr = ""
		svc := x.svc
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
			chs, err := svc.HomeChannels(ctx)
			cancel()
			a.post(func() {
				if a.xm != x {
					return
				}
				x.channelsLoading = false
				if err != nil {
					x.channelsErr = err.Error()
				} else {
					x.channelsLoaded = true
					x.channels = chs
					if x.channelIdx >= len(x.channels) {
						x.channelIdx = 0
					}
				}
				a.xmLoadHomeFeed(false)
			})
		}()
		return
	}
	if !x.feedLoaded && !x.feedLoading && x.feedErr == "" {
		a.xmLoadHomeFeed(false)
	}
}

func (a *app) xmLoadHomeFeed(force bool) {
	x := a.xm
	if x == nil || x.svc == nil {
		return
	}
	if x.feedLoading && !force {
		return
	}
	pageID := 0
	if x.channelIdx >= 0 && x.channelIdx < len(x.channels) {
		pageID = x.channels[x.channelIdx].PageID
	}
	tabID := x.tabID
	x.feedGen++
	gen := x.feedGen
	x.feedLoading = true
	x.feedErr = ""
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		feed, err := svc.HomeFeed(ctx, pageID, tabID)
		cancel()
		a.post(func() {
			if a.xm != x || x.feedGen != gen {
				return
			}
			x.feedLoading = false
			if err != nil {
				x.feedErr = err.Error()
				return
			}
			x.feedLoaded = true
			x.feed = feed
		})
	}()
}

func (a *app) xmEnsureCategoryLoaded() {
	x := a.xm
	if x == nil || x.svc == nil {
		return
	}
	if !x.catsLoaded && !x.catsLoading {
		x.catsLoading = true
		x.catsErr = ""
		svc := x.svc
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
			cats, err := svc.Categories(ctx)
			cancel()
			a.post(func() {
				if a.xm != x {
					return
				}
				x.catsLoading = false
				if err != nil {
					x.catsErr = err.Error()
					return
				}
				x.catsLoaded = true
				x.cats = cats
				if x.catID == 0 && len(cats) > 0 {
					x.catID = cats[0].ID
				}
				a.xmLoadCategoryAlbums(true)
			})
		}()
		return
	}
	if !x.catAlbums.loaded && !x.catAlbums.loading && x.catAlbums.err == "" {
		a.xmLoadCategoryAlbums(false)
	}
}

func (a *app) xmLoadCategoryAlbums(reset bool) {
	x := a.xm
	if x == nil || x.svc == nil {
		return
	}
	l := x.catAlbums
	if reset {
		l.reset()
	}
	if l.loading || (!l.hasMore && l.loaded) {
		return
	}
	nextPage := l.page + 1
	gen := l.gen
	catID := x.catID
	sortCode := x.catSort
	if sortCode <= 0 {
		sortCode = 1
	}
	l.loading = true
	l.err = ""
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		res, err := svc.CategoryAlbums(ctx, catID, sortCode, nextPage, xmAlbumPageSize)
		cancel()
		a.post(func() {
			if a.xm != x || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.page = nextPage
			added := l.appendUnique(res.Items)
			l.hasMore = res.HasMore && added > 0
		})
	}()
}

func (a *app) xmEnsureRankLoaded(force bool) {
	x := a.xm
	if x == nil || x.svc == nil {
		return
	}
	if len(x.boards) == 0 {
		if x.boardsLoading || (!force && (x.boardsLoaded || x.boardsErr != "")) {
			return
		}
		x.boardsLoading = true
		x.boardsErr = ""
		svc := x.svc
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
			boards, err := svc.RankBoards(ctx)
			cancel()
			a.post(func() {
				if a.xm != x {
					return
				}
				x.boardsLoading = false
				if err != nil {
					x.boardsErr = err.Error()
					return
				}
				x.boardsLoaded = true
				x.boards = boards
				x.rankLoaded = len(boards) == 0
				if x.boardIdx >= len(boards) {
					x.boardIdx = 0
				}
				a.xmLoadRankAlbums(true)
			})
		}()
		return
	}
	if force || (!x.rankLoaded && x.rankErr == "") {
		a.xmLoadRankAlbums(force)
	}
}

func (a *app) xmLoadRankAlbums(force bool) {
	x := a.xm
	if x == nil || x.svc == nil || len(x.boards) == 0 {
		return
	}
	if x.rankLoading && !force {
		return
	}
	if x.boardIdx < 0 || x.boardIdx >= len(x.boards) {
		x.boardIdx = 0
	}
	board := x.boards[x.boardIdx]
	x.rankGen++
	gen := x.rankGen
	x.rankLoading = true
	x.rankErr = ""
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		items, err := svc.RankAlbums(ctx, board.TypeID, board.ClusterID)
		cancel()
		a.post(func() {
			if a.xm != x || x.rankGen != gen {
				return
			}
			x.rankLoading = false
			if err != nil {
				x.rankErr = err.Error()
				return
			}
			x.rankLoaded = true
			x.rankAlbums = items
		})
	}()
}

func (a *app) xmEnsureSubLoaded(force bool) {
	x := a.xm
	if x == nil || x.svc == nil {
		return
	}
	svc := x.svc
	if force || (!x.subsLoaded && !x.subsLoading) {
		x.subsGen++
		gen := x.subsGen
		x.subsLoading = true
		x.subsErr = ""
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
			subs, err := svc.Subscriptions(ctx)
			cancel()
			a.post(func() {
				if a.xm != x || x.subsGen != gen {
					return
				}
				x.subsLoading = false
				if err != nil {
					x.subsErr = err.Error()
					return
				}
				x.subsLoaded = true
				x.subs = subs
			})
		}()
	}
	if force || (!x.histLoaded && !x.histLoading) {
		x.histGen++
		gen := x.histGen
		x.histLoading = true
		x.histErr = ""
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
			hist, err := svc.History(ctx, 1, 50)
			cancel()
			a.post(func() {
				if a.xm != x || x.histGen != gen {
					return
				}
				x.histLoading = false
				if err != nil {
					x.histErr = err.Error()
					return
				}
				x.histLoaded = true
				x.hist = a.xmMergeHubHistory(hist)
			})
		}()
	}
}

func (a *app) xmMergeHubHistory(base []xm.HistoryEntry) []xm.HistoryEntry {
	out := slices.Clone(base)
	if a.hub == nil {
		return out
	}
	byAlbum := make(map[string]int, len(out))
	for i, e := range out {
		if e.AlbumID != "" {
			byAlbum[e.AlbumID] = i
		}
	}
	for _, it := range a.hub.Recent(0) {
		if it.Source != hub.Ximalaya || it.ID == "" {
			continue
		}
		tid := ""
		if it.Ref > 0 {
			tid = strconv.FormatInt(it.Ref, 10)
		}
		he := xm.HistoryEntry{
			AlbumID:     it.ID,
			AlbumTitle:  it.Title,
			CoverURL:    it.Cover,
			Author:      it.Author,
			TrackID:     tid,
			OrderNo:     it.Episode,
			PositionSec: int(it.Progress.Seconds()),
			DurationSec: int(it.Duration.Seconds()),
			UpdatedAt:   it.WatchedAt,
		}
		if idx, exists := byAlbum[it.ID]; exists {
			cur := out[idx]
			if he.UpdatedAt.After(cur.UpdatedAt) {
				if he.TrackTitle == "" && he.TrackID == cur.TrackID {
					he.TrackTitle = cur.TrackTitle
				}
				if he.CoverURL == "" {
					he.CoverURL = cur.CoverURL
				}
				if he.Author == "" {
					he.Author = cur.Author
				}
				out[idx] = he
			}
			continue
		}
		byAlbum[it.ID] = len(out)
		out = append(out, he)
	}
	slices.SortStableFunc(out, func(x, y xm.HistoryEntry) int {
		switch {
		case x.UpdatedAt.After(y.UpdatedAt):
			return -1
		case y.UpdatedAt.After(x.UpdatedAt):
			return 1
		default:
			return 0
		}
	})
	return out
}

func (a *app) xmHistoryForAlbum(albumID string) (xm.HistoryEntry, bool) {
	if albumID == "" {
		return xm.HistoryEntry{}, false
	}
	if a.xm != nil {
		for _, h := range a.xm.hist {
			if h.AlbumID == albumID {
				return h, true
			}
		}
	}
	if a.hub != nil {
		for _, it := range a.hub.Recent(0) {
			if it.Source == hub.Ximalaya && it.ID == albumID {
				tid := ""
				if it.Ref > 0 {
					tid = strconv.FormatInt(it.Ref, 10)
				}
				return xm.HistoryEntry{
					AlbumID:     it.ID,
					AlbumTitle:  it.Title,
					CoverURL:    it.Cover,
					Author:      it.Author,
					TrackID:     tid,
					OrderNo:     it.Episode,
					PositionSec: int(it.Progress.Seconds()),
					DurationSec: int(it.Duration.Seconds()),
					UpdatedAt:   it.WatchedAt,
				}, true
			}
		}
	}
	return xm.HistoryEntry{}, false
}

func (a *app) xmSearch(raw string) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return
	}
	x := a.ensureXM()
	a.query = q
	if a.hub != nil {
		a.hub.RecordSearch(q, hub.Ximalaya)
	}
	st := &xmSearchState{
		keyword: q,
		tab:     xmSearchTabAlbums,
		albums:  newXMAlbumList(),
		tracks:  newXMTrackList(),
	}
	if top := x.top(); top != nil && top.kind == xmPageSearch {
		top.title = "搜索"
		top.search = st
	} else {
		x.stack = append(x.stack, &xmPage{kind: xmPageSearch, title: "搜索", search: st})
	}
	a.xmEnsureSearchLoaded(st)
}

func (a *app) xmEnsureSearchLoaded(st *xmSearchState) {
	if st == nil {
		return
	}
	switch st.tab {
	case xmSearchTabAlbums:
		if !st.albums.loaded && !st.albums.loading && st.albums.err == "" {
			a.xmLoadSearchAlbums(st, false)
		}
	case xmSearchTabTracks:
		if !st.tracks.loaded && !st.tracks.loading && st.tracks.err == "" {
			a.xmLoadSearchTracks(st, false)
		}
	}
}

func (a *app) xmLoadSearchAlbums(st *xmSearchState, reset bool) {
	x := a.xm
	if x == nil || x.svc == nil || st == nil {
		return
	}
	l := st.albums
	if reset {
		l.reset()
	}
	if l.loading || (!l.hasMore && l.loaded) {
		return
	}
	nextPage := l.page + 1
	gen := l.gen
	kw := st.keyword
	l.loading = true
	l.err = ""
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		res, err := svc.SearchAlbums(ctx, kw, nextPage, xmAlbumPageSize)
		cancel()
		a.post(func() {
			if a.xm != x || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.page = nextPage
			added := l.appendUnique(res.Items)
			l.hasMore = res.HasMore && added > 0
		})
	}()
}

func (a *app) xmLoadSearchTracks(st *xmSearchState, reset bool) {
	x := a.xm
	if x == nil || x.svc == nil || st == nil {
		return
	}
	l := st.tracks
	if reset {
		l.reset()
	}
	if l.loading || (!l.hasMore && l.loaded) {
		return
	}
	nextPage := l.page + 1
	gen := l.gen
	kw := st.keyword
	l.loading = true
	l.err = ""
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		res, err := svc.SearchTracks(ctx, kw, nextPage, 30)
		cancel()
		a.post(func() {
			if a.xm != x || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.page = nextPage
			added := l.appendUnique(res.Items)
			l.hasMore = res.HasMore && added > 0
		})
	}()
}

func (a *app) xmOpenAlbum(al xm.Album) {
	id := strings.TrimSpace(al.ID)
	if id == "" {
		return
	}
	x := a.ensureXM()
	x.manuscriptOpen = false
	x.commentsOpen = false
	if top := x.top(); top != nil && top.kind == xmPageDetail && top.detail != nil && top.detail.albumID == id {
		return
	}
	asc := true
	if al.HasRecordDesc && al.IsRecordDesc {
		asc = false
	}
	d := &xmDetailState{
		albumID:   id,
		album:     al,
		ascending: asc,
		page:      1,
	}
	x.stack = append(x.stack, &xmPage{kind: xmPageDetail, title: "专辑详情", detail: d})
	a.xmEnsureDetailLoaded(d)
}

func (a *app) xmEnsureDetailLoaded(d *xmDetailState) {
	if d == nil {
		return
	}
	if !d.detailLoaded && !d.detailLoading && d.detailErr == "" {
		a.xmLoadAlbumDetail(d)
	}
	if !d.tracksLoaded && !d.tracksLoading && d.tracksErr == "" {
		a.xmLoadAlbumTracks(d, d.page, false)
	}
}

func (a *app) xmLoadAlbumDetail(d *xmDetailState) {
	x := a.xm
	if x == nil || x.svc == nil || d == nil {
		return
	}
	d.detailGen++
	gen := d.detailGen
	d.detailLoading = true
	d.detailErr = ""
	svc := x.svc
	albumID := d.albumID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		det, err := svc.AlbumDetail(ctx, albumID)
		cancel()
		a.post(func() {
			if a.xm != x || d.detailGen != gen {
				return
			}
			d.detailLoading = false
			if err != nil {
				d.detailErr = err.Error()
				return
			}
			d.detailLoaded = true
			d.album = xmMergeUIAlbum(d.album, det)
			if !d.orderToggled && det.HasRecordDesc && det.IsRecordDesc && d.ascending {
				d.ascending = false
				a.xmLoadAlbumTracks(d, 1, true)
			}
		})
	}()
}

func xmMergeUIAlbum(base, over xm.Album) xm.Album {
	if over.ID != "" {
		base.ID = over.ID
	}
	if over.Title != "" {
		base.Title = over.Title
	}
	if over.Author != "" {
		base.Author = over.Author
	}
	if over.AuthorUID != "" {
		base.AuthorUID = over.AuthorUID
	}
	if over.CoverURL != "" {
		base.CoverURL = over.CoverURL
	}
	if len(over.Intro) > len(base.Intro) {
		base.Intro = over.Intro
	}
	if over.Category != "" {
		base.Category = over.Category
	}
	if over.TrackCount > 0 {
		base.TrackCount = over.TrackCount
	}
	if over.PlayCount > base.PlayCount {
		base.PlayCount = over.PlayCount
	}
	if over.Score > 0 {
		base.Score = over.Score
	}
	base.IsFinished = base.IsFinished || over.IsFinished
	base.IsPaid = base.IsPaid || over.IsPaid
	base.IsVIP = base.IsVIP || over.IsVIP
	if over.HasRecordDesc {
		base.IsRecordDesc = over.IsRecordDesc
		base.HasRecordDesc = true
	}
	if over.LastUptrackTitle != "" {
		base.LastUptrackTitle = over.LastUptrackTitle
	}
	if over.UpdatedAt != "" {
		base.UpdatedAt = over.UpdatedAt
	}
	return base
}

func (a *app) xmLoadAlbumTracks(d *xmDetailState, page int, force bool) {
	x := a.xm
	if x == nil || x.svc == nil || d == nil {
		return
	}
	if page < 1 {
		page = 1
	}
	if d.tracksLoading && !force {
		return
	}
	d.page = page
	d.tracksGen++
	gen := d.tracksGen
	d.tracksLoading = true
	d.tracksErr = ""
	asc := d.ascending
	albumID := d.albumID
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		tp, err := svc.AlbumTracks(ctx, albumID, page, xmTrackPageSize, asc)
		cancel()
		a.post(func() {
			if a.xm != x || d.tracksGen != gen {
				return
			}
			d.tracksLoading = false
			if err != nil {
				d.tracksErr = err.Error()
				return
			}
			d.tracksLoaded = true
			d.tracks = tp.Items
			if tp.Page > 0 {
				d.page = tp.Page
			}
			if tp.TotalCount > 0 {
				d.totalTracks = tp.TotalCount
			}
			if tp.MaxPage > 0 {
				d.maxPage = tp.MaxPage
			} else if d.totalTracks > 0 {
				d.maxPage = (d.totalTracks + xmTrackPageSize - 1) / xmTrackPageSize
			}
		})
	}()
}

func (a *app) xmToggleDetailOrder(d *xmDetailState) {
	if d == nil {
		return
	}
	d.ascending = !d.ascending
	d.orderToggled = true
	d.tracksLoaded = false
	a.xmLoadAlbumTracks(d, 1, true)
}

func (a *app) xmToggleSubscribed(d *xmDetailState) {
	x := a.ensureXM()
	if x == nil || x.svc == nil || d == nil || d.subBusy {
		return
	}
	want := !x.svc.IsSubscribed(d.albumID)
	al := d.album
	if al.ID == "" {
		al.ID = d.albumID
	}
	d.subBusy = true
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		err := svc.SetSubscribed(ctx, al, want)
		cancel()
		a.post(func() {
			if a.xm != x {
				return
			}
			d.subBusy = false
			if err != nil {
				a.toast = "订阅操作失败：" + err.Error()
				return
			}
			a.toast = onOff(want, "已订阅专辑", "已取消订阅")
			x.subsLoaded = false
			if len(x.stack) == 0 && x.root == xmRootSub {
				a.xmEnsureSubLoaded(true)
			}
		})
	}()
}

func (a *app) xmStartOrResumeDetail(d *xmDetailState) {
	x := a.ensureXM()
	if d == nil || x.svc == nil {
		return
	}
	pl := &x.player
	if pl.active && pl.album.ID == d.albumID && pl.track.ID != "" {
		if pl.paused || pl.audio == nil {
			a.xmSetPaused(false)
		}
		return
	}
	if hist, ok := a.xmHistoryForAlbum(d.albumID); ok && hist.TrackID != "" {
		for idx, tr := range d.tracks {
			if tr.ID == hist.TrackID {
				a.xmPlayFromDetail(d, idx, time.Duration(hist.PositionSec)*time.Second)
				return
			}
		}
		a.xmPlayAlbumTrackByID(d.album, hist.TrackID, hist.TrackTitle, hist.OrderNo, time.Duration(hist.PositionSec)*time.Second)
		return
	}
	if len(d.tracks) > 0 {
		a.xmPlayFromDetail(d, 0, 0)
		return
	}
	a.xmPlayFirstAlbumTrack(d.album, 1, 0)
}

func (a *app) xmPlaying() bool {
	return a.xm != nil && a.xm.player.active
}

func (a *app) xmActivelyPlaying() bool {
	if a.xm == nil {
		return false
	}
	pl := &a.xm.player
	return pl.active && !pl.paused && pl.audio != nil && pl.audio.Playing()
}

// xmBgActive reports whether Ximalaya playback should stay ticked while the
// user is in another mode (playing, pending end-of-track advance, or loading).
func (a *app) xmBgActive() bool {
	if a.xm == nil {
		return false
	}
	pl := &a.xm.player
	if !pl.active || pl.paused {
		return false
	}
	if pl.loading || pl.advancing {
		return true
	}
	return pl.audio != nil && !pl.ended && (pl.audio.Playing() || pl.audio.Ended())
}

// otherModeAudioPlaying reports whether another mode (or split side pane) is
// actively outputting audio so background Ximalaya pauses instead of clashing.
func (a *app) otherModeAudioPlaying() bool {
	if sp, ok := a.sidePlayback(); ok && !sp.paused && sp.vp != nil && sp.vp.Playing() {
		return true
	}
	switch {
	case a.isShortVideo():
		if !a.paused && len(a.pages) > 0 && a.cur().plays() {
			return true
		}
	case a.hgPlaying():
		if hp := a.hg.player; hp != nil && !hp.paused && !hp.finished {
			return true
		}
	case a.biliPlaying():
		if bp := a.bili.player; bp != nil && !bp.paused && !bp.finished {
			return true
		}
	case a.biliLivePlaying():
		if lp := a.bili.live; lp != nil && !lp.paused {
			return true
		}
	case a.ytPlaying():
		if yp := a.yt.player; yp != nil && !yp.paused && !yp.finished {
			return true
		}
	case a.rrPlaying():
		if rp := a.rr.player; rp != nil && !rp.paused && !rp.finished {
			return true
		}
	case a.tvPlaying() || a.tvLivePlaying():
		if tp := a.tv.player; tp != nil && !tp.paused && !tp.finished {
			return true
		}
	case a.mode == modeLive && a.liveAnyCellPlaying():
		return true
	case a.mode == modeFanqie && a.fq != nil && a.fq.tts.state.Playing && !a.fq.tts.state.Paused:
		return true
	case a.pluginPlaying():
		if p := a.activePlugin(); p != nil && p.player != nil && !p.player.paused && !p.player.finished {
			return true
		}
	}
	return false
}

// xmSyncBgLoop runs a lightweight background tick while Ximalaya plays outside
// modeXimalaya so progress checkpoints, listen-time metering, auto-next, and
// conflict detection against other modes' video players keep working (#463).
func (a *app) xmSyncBgLoop() {
	x := a.xm
	if x == nil {
		return
	}
	want := a.mode != modeXimalaya && a.xmBgActive()
	pl := &x.player
	switch {
	case want && pl.bgStop == nil:
		stop := make(chan struct{})
		pl.bgStop = stop
		go func() {
			t := time.NewTicker(minimizedTick)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					a.post(a.xmBgTick)
				}
			}
		}()
	case !want && pl.bgStop != nil:
		close(pl.bgStop)
		pl.bgStop = nil
	}
}

func (a *app) xmStopBgLoop() {
	if a.xm == nil || a.xm.player.bgStop == nil {
		return
	}
	close(a.xm.player.bgStop)
	a.xm.player.bgStop = nil
}

func (a *app) xmBgTick() {
	if a.mode == modeXimalaya || !a.xmBgActive() {
		a.xmSyncBgLoop()
		return
	}
	if a.otherModeAudioPlaying() {
		a.xmSetPaused(true)
		return
	}
	a.xmTick()
	a.xmSyncBgLoop()
}

func (a *app) xmSuspendAudio() {
	if a.xm == nil {
		return
	}
	a.xmStopBgLoop()
	pl := &a.xm.player
	if pl.cancel != nil {
		pl.cancel()
		pl.cancel = nil
	}
	if pl.audio != nil {
		if !pl.ended {
			pl.resume = pl.position()
		}
		pl.audio.Close()
		pl.audio = nil
	}
	pl.loading = false
}

func (a *app) xmStopAudio() {
	if a.xm == nil {
		return
	}
	a.xmCheckpoint(true)
	a.xmSuspendAudio()
	a.xm.player.active = false
	a.xm.player.paused = true
	a.syncNowPlaying()
	a.syncAwake()
	a.syncFollowAway()
}

func (a *app) xmPlayFromDetail(d *xmDetailState, idx int, resume time.Duration) {
	x := a.ensureXM()
	if d == nil || idx < 0 || idx >= len(d.tracks) {
		return
	}
	a.xmCheckpoint(true)
	pl := &x.player
	pl.queue = slices.Clone(d.tracks)
	pl.queueIdx = idx
	pl.queueAlbumID = d.albumID
	pl.queuePage = max(1, d.page)
	pl.queueMaxPage = d.maxPage
	pl.queuePageSize = xmTrackPageSize
	pl.queueAscending = d.ascending
	tr := d.tracks[idx]
	if tr.AlbumID == "" {
		tr.AlbumID = d.albumID
	}
	if tr.AlbumTitle == "" {
		tr.AlbumTitle = d.album.Title
	}
	if tr.CoverURL == "" {
		tr.CoverURL = d.album.CoverURL
	}
	if tr.Author == "" {
		tr.Author = d.album.Author
	}
	a.xmOpenTrackStream(d.album, tr, resume, false)
}

func (a *app) xmPlayStandaloneTrack(tr xm.Track, resume time.Duration) {
	x := a.ensureXM()
	a.xmCheckpoint(true)
	pl := &x.player
	pl.queue = []xm.Track{tr}
	pl.queueIdx = 0
	pl.queueAlbumID = tr.AlbumID
	pl.queuePage = 1
	pl.queueMaxPage = 1
	pl.queuePageSize = xmTrackPageSize
	pl.queueAscending = true
	al := xm.Album{
		ID:       tr.AlbumID,
		Title:    xmFirstNonEmpty(tr.AlbumTitle, tr.Title),
		Author:   tr.Author,
		CoverURL: tr.CoverURL,
	}
	a.xmOpenTrackStream(al, tr, resume, false)
	if tr.AlbumID != "" {
		a.xmHydrateQueueForTrack(al, tr.ID, tr.OrderNo)
	}
}

func (a *app) xmPlayAlbumTrackByID(al xm.Album, trackID, trackTitle string, orderNo int, resume time.Duration) {
	x := a.ensureXM()
	if x.svc == nil || trackID == "" {
		return
	}
	a.xmCheckpoint(true)
	tr := xm.Track{
		ID:         trackID,
		AlbumID:    al.ID,
		AlbumTitle: al.Title,
		Title:      trackTitle,
		Author:     al.Author,
		CoverURL:   al.CoverURL,
		OrderNo:    orderNo,
	}
	pl := &x.player
	pl.queue = []xm.Track{tr}
	pl.queueIdx = 0
	pl.queueAlbumID = al.ID
	pl.queuePage = max(1, (max(1, orderNo)-1)/xmTrackPageSize+1)
	pl.queueMaxPage = 0
	pl.queuePageSize = xmTrackPageSize
	pl.queueAscending = true
	a.xmOpenTrackStream(al, tr, resume, false)
	if al.ID != "" {
		a.xmHydrateQueueForTrack(al, trackID, orderNo)
	}
}

func (a *app) xmPlayFirstAlbumTrack(al xm.Album, episode int, resume time.Duration) {
	x := a.ensureXM()
	if x.svc == nil || al.ID == "" {
		return
	}
	a.xmCheckpoint(true)
	pl := &x.player
	pl.active = true
	pl.loading = true
	pl.errMsg = ""
	pl.album = al
	pl.loadGen++
	gen := pl.loadGen
	targetOrder := max(1, episode)
	targetPage := (targetOrder-1)/xmTrackPageSize + 1
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		det, _ := svc.AlbumDetail(ctx, al.ID)
		tp, err := svc.AlbumTracks(ctx, al.ID, targetPage, xmTrackPageSize, true)
		cancel()
		a.post(func() {
			if a.xm != x || pl.loadGen != gen {
				return
			}
			if det.ID != "" {
				al = xmMergeUIAlbum(al, det)
			}
			if err != nil || len(tp.Items) == 0 {
				pl.loading = false
				if err != nil {
					pl.errMsg = err.Error()
				} else {
					pl.errMsg = "该专辑暂无可播放声音"
				}
				return
			}
			pick := 0
			for i, item := range tp.Items {
				if item.OrderNo == targetOrder {
					pick = i
					break
				}
			}
			pl.queue = tp.Items
			pl.queueIdx = pick
			pl.queueAlbumID = al.ID
			pl.queuePage = max(1, tp.Page)
			pl.queueMaxPage = tp.MaxPage
			pl.queuePageSize = xmTrackPageSize
			pl.queueAscending = true
			a.xmOpenTrackStream(al, tp.Items[pick], resume, false)
		})
	}()
}

func (a *app) xmHydrateQueueForTrack(al xm.Album, trackID string, orderNo int) {
	x := a.xm
	if x == nil || x.svc == nil || al.ID == "" {
		return
	}
	page := max(1, (max(1, orderNo)-1)/xmTrackPageSize+1)
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		det, _ := svc.AlbumDetail(ctx, al.ID)
		tp, err := svc.AlbumTracks(ctx, al.ID, page, xmTrackPageSize, true)
		cancel()
		if err != nil || len(tp.Items) == 0 {
			return
		}
		a.post(func() {
			if a.xm != x || x.player.track.ID != trackID {
				return
			}
			pl := &x.player
			if det.ID != "" {
				pl.album = xmMergeUIAlbum(pl.album, det)
			}
			for i, item := range tp.Items {
				if item.ID == trackID {
					pl.queue = tp.Items
					pl.queueIdx = i
					pl.queueAlbumID = al.ID
					pl.queuePage = max(1, tp.Page)
					pl.queueMaxPage = tp.MaxPage
					pl.queuePageSize = xmTrackPageSize
					pl.queueAscending = true
					if pl.track.Title == "" {
						pl.track = item
						a.syncNowPlaying()
					}
					break
				}
			}
		})
	}()
}

func (a *app) xmOpenTrackStream(al xm.Album, tr xm.Track, resume time.Duration, startPaused bool) {
	x := a.ensureXM()
	if x.svc == nil || strings.TrimSpace(tr.ID) == "" {
		return
	}
	pl := &x.player
	// Flush the outgoing track's un-reported listen seconds before they mix
	// with the next track's ledger. The report is fire-and-forget: losing a
	// few seconds on a failed switch-time report beats threading debt
	// bookkeeping across tracks.
	if flush := int(pl.listenAcc) + pl.listenDebt; flush > 0 && x.svc != nil {
		svc := x.svc
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = svc.ReportListen(ctx, flush)
			cancel()
		}()
	}
	if pl.cancel != nil {
		pl.cancel()
		pl.cancel = nil
	}
	if pl.audio != nil {
		pl.audio.Close()
		pl.audio = nil
	}
	if al.ID == "" {
		al.ID = tr.AlbumID
	}
	if al.Title == "" {
		al.Title = tr.AlbumTitle
	}
	if al.CoverURL == "" {
		al.CoverURL = tr.CoverURL
	}
	if al.Author == "" {
		al.Author = tr.Author
	}
	if tr.AlbumID == "" {
		tr.AlbumID = al.ID
	}
	if tr.AlbumTitle == "" {
		tr.AlbumTitle = al.Title
	}
	if tr.CoverURL == "" {
		tr.CoverURL = al.CoverURL
	}
	if tr.Author == "" {
		tr.Author = al.Author
	}

	pl.loadGen++
	gen := pl.loadGen
	ctx, cancel := context.WithCancel(context.Background())
	pl.cancel = cancel
	pl.active = true
	pl.album = al
	pl.track = tr
	pl.source = xm.PlaySource{}
	pl.loading = true
	pl.paused = startPaused
	pl.ended = false
	pl.advancing = false
	pl.errMsg = ""
	pl.resume = max(0, resume)
	pl.lastPos = max(0, resume)
	pl.lastDur = time.Duration(max(0, tr.DurationSec)) * time.Second
	pl.lastReportAt = time.Time{}
	pl.listenAcc = 0
	pl.listenDebt = 0
	pl.listenLastTick = time.Time{}

	if x.manuscriptOpen && x.manuscript.trackID != tr.ID {
		a.xmLoadManuscript(tr.ID, true)
	}
	if x.commentsOpen && x.comments.trackID != tr.ID {
		a.xmLoadComments(tr.ID, true)
	}

	shouldPauseOnOpen := a.pauseOnOpen()
	svc := x.svc
	openFn := a.openXMAudio
	if openFn == nil {
		openFn = openXMAudioStream
	}
	normOn := a.loudnessNorm

	// Snapshot the local resume clock for the cloud comparison: the cloud
	// entry may only override what the user did HERE when it is newer.
	var localHistAt time.Time
	for _, h := range x.hist {
		if h.AlbumID == al.ID {
			localHistAt = h.UpdatedAt
			break
		}
	}

	go func() {
		rctx, rcancel := context.WithTimeout(ctx, xmRequestTimeout)
		needInfo := strings.TrimSpace(tr.Title) == ""
		var freshInfo xm.Track
		if needInfo {
			freshInfo, _ = svc.TrackInfo(rctx, tr.ID)
		}
		// Cross-device resume: the cloud lookup runs inside the resolve's
		// dead time, so a fresh phone-side position costs nothing. A newer
		// cloud entry for the SAME track overrides the local resume; a
		// different track does not hijack the user's explicit pick.
		var cloudEntry xm.HistoryEntry
		cloudDone := make(chan struct{})
		go func() {
			defer close(cloudDone)
			entry, found, err := svc.HistoryEntryFor(rctx, al.ID)
			if err == nil && found {
				cloudEntry = entry
			}
		}()
		src, err := svc.ResolvePlay(rctx, tr.ID)
		<-cloudDone
		rcancel()
		if ctx.Err() != nil {
			return
		}
		useCloud := cloudEntry.TrackID == tr.ID &&
			cloudEntry.PositionSec > 0 &&
			cloudEntry.UpdatedAt.After(localHistAt)
		if err != nil {
			a.post(func() {
				if a.xm != x || pl.loadGen != gen {
					return
				}
				pl.loading = false
				pl.errMsg = xmFriendlyPlayErr(err)
				a.syncNowPlaying()
				a.xmSyncBgLoop()
			})
			return
		}

		opts := media.StreamOptions{
			Headers: map[string]string{
				"User-Agent": xm.DefaultWebUserAgent,
			},
			Client:       svc.MediaClient(),
			LoudnessNorm: normOn,
		}
		actx, acancel := context.WithTimeout(ctx, xmRequestTimeout)
		aud, aerr := openFn(actx, src.URL, opts)
		acancel()
		if ctx.Err() != nil {
			if aud != nil {
				aud.Close()
			}
			return
		}
		a.post(func() {
			if a.xm != x || pl.loadGen != gen || !pl.active {
				if aud != nil {
					aud.Close()
				}
				return
			}
			pl.loading = false
			if freshInfo.ID != "" {
				if pl.track.Title == "" {
					pl.track.Title = freshInfo.Title
				}
				if pl.track.OrderNo == 0 {
					pl.track.OrderNo = freshInfo.OrderNo
				}
				if pl.track.DurationSec == 0 {
					pl.track.DurationSec = freshInfo.DurationSec
				}
				if pl.track.CoverURL == "" {
					pl.track.CoverURL = freshInfo.CoverURL
				}
				if pl.track.Author == "" {
					pl.track.Author = freshInfo.Author
				}
			}
			pl.source = src
			if src.DurationSec > 0 && pl.lastDur <= 0 {
				pl.lastDur = time.Duration(src.DurationSec) * time.Second
			}
			if aerr != nil {
				pl.errMsg = aerr.Error()
				a.syncNowPlaying()
				a.xmSyncBgLoop()
				return
			}
			pl.audio = aud
			gain, muted := a.sound(modeXimalaya)
			aud.SetLoudnessNorm(a.loudnessNorm)
			aud.SetMuted(muted)
			aud.SetVolume(gain)
			aud.SetSpeed(a.rateOf(modeXimalaya))
			if useCloud {
				pl.resume = time.Duration(cloudEntry.PositionSec) * time.Second
				pl.lastPos = pl.resume
			}
			if pl.resume > 0 {
				if dur := pl.duration(); dur <= 0 || pl.resume < dur-2*time.Second {
					aud.Seek(pl.resume)
					pl.lastPos = pl.resume
				} else {
					pl.resume = 0
					pl.lastPos = 0
				}
			}
			if startPaused || pl.paused || shouldPauseOnOpen() || (a.mode != modeXimalaya && (modeAutoPlaysOnEnter(a.mode) || a.otherModeAudioPlaying())) {
				pl.paused = true
				aud.Pause()
			} else {
				pl.paused = false
				aud.Play()
			}
			pl.lastReportAt = time.Now()
			a.xmCheckpoint(false)
			a.syncNowPlaying()
			a.xmSyncBgLoop()
			a.syncAwake()
			a.syncFollowAway()
		})
	}()
}

func xmFriendlyPlayErr(err error) string {
	switch {
	case errors.Is(err, xm.ErrVIPRequired):
		return "该集为 VIP / 付费专享，请先登录已购或会员账号"
	case errors.Is(err, xm.ErrNeedLogin):
		return "该集需要登录后收听"
	case errors.Is(err, xm.ErrNoPlayURL):
		return "未获取到可播放的音频地址"
	case errors.Is(err, xm.ErrInsufficientQuota):
		return "免费听时已用完且领取失败，请稍后再试"
	case errors.Is(err, xm.ErrRewardRejected):
		return "听时领取被服务端拒绝，请稍后再试"
	default:
		return err.Error()
	}
}

func (a *app) xmTogglePlay() {
	if a.xm == nil || !a.xm.player.active {
		return
	}
	a.xmSetPaused(!a.xm.player.paused)
}

func (a *app) xmSetPaused(paused bool) {
	x := a.xm
	if x == nil || !x.player.active {
		return
	}
	pl := &x.player
	pl.paused = paused
	if pl.audio == nil {
		if !paused && !pl.loading && pl.track.ID != "" {
			resume := pl.resume
			if pl.ended {
				resume = 0
			}
			a.xmOpenTrackStream(pl.album, pl.track, resume, false)
		}
		a.syncNowPlaying()
		a.xmSyncBgLoop()
		a.syncFollowAway()
		return
	}
	if paused {
		pl.audio.Pause()
		pl.resume = pl.position()
		a.xmCheckpoint(true)
	} else {
		if pl.ended {
			pl.ended = false
			pl.audio.Seek(0)
			pl.lastPos = 0
		}
		gain, muted := a.sound(modeXimalaya)
		pl.audio.SetLoudnessNorm(a.loudnessNorm)
		pl.audio.SetMuted(muted)
		pl.audio.SetVolume(gain)
		pl.audio.SetSpeed(a.rateOf(modeXimalaya))
		pl.audio.Play()
	}
	a.syncNowPlaying()
	a.xmSyncBgLoop()
	a.syncAwake()
	a.syncFollowAway()
}

func (a *app) xmSeek(target time.Duration) {
	x := a.xm
	if x == nil || !x.player.active {
		return
	}
	pl := &x.player
	if dur := pl.duration(); dur > 0 {
		target = min(dur, target)
	}
	target = max(0, target)
	pl.resume = target
	pl.lastPos = target
	pl.ended = false
	if pl.audio != nil {
		pl.audio.Seek(target)
	}
	a.syncNowPlaying()
}

func (a *app) xmSeekRelative(delta time.Duration) {
	if a.xm == nil || !a.xm.player.active {
		return
	}
	a.xmSeek(a.xm.player.position() + delta)
}

func (a *app) xmApplyVolume(gain float64, muted bool) {
	if a.xm == nil || a.xm.player.audio == nil {
		return
	}
	aud := a.xm.player.audio
	aud.SetLoudnessNorm(a.loudnessNorm)
	aud.SetMuted(muted)
	aud.SetVolume(gain)
}

func (a *app) xmApplySpeed(rate float64) {
	if a.xm == nil {
		return
	}
	if a.xm.player.audio != nil {
		a.xm.player.audio.SetSpeed(rate)
	}
	a.syncNowPlaying()
}

func (a *app) xmSetSpeed(rate float64) {
	a.speeds[modeXimalaya] = clampSpeed(rate)
	a.xmApplySpeed(a.rateOf(modeXimalaya))
	a.saveSettings()
}

func (pl *xmPlayerState) canStep(delta int) bool {
	if !pl.active || len(pl.queue) == 0 {
		return false
	}
	next := pl.queueIdx + delta
	if next >= 0 && next < len(pl.queue) {
		return true
	}
	if pl.queueAlbumID == "" {
		return false
	}
	if delta > 0 {
		return pl.queueMaxPage > pl.queuePage
	}
	return pl.queuePage > 1
}

func (a *app) xmStepTrack(delta int) {
	x := a.xm
	if x == nil || !x.player.active || delta == 0 {
		return
	}
	pl := &x.player
	nextIdx := pl.queueIdx + delta
	if nextIdx >= 0 && nextIdx < len(pl.queue) {
		a.xmCheckpoint(true)
		pl.queueIdx = nextIdx
		a.xmOpenTrackStream(pl.album, pl.queue[nextIdx], 0, false)
		return
	}
	if pl.queueAlbumID == "" || x.svc == nil || pl.advancing {
		return
	}
	var nextPage int
	if delta > 0 {
		if pl.queueMaxPage > 0 && pl.queuePage >= pl.queueMaxPage {
			return
		}
		nextPage = max(1, pl.queuePage) + 1
	} else {
		if pl.queuePage <= 1 {
			return
		}
		nextPage = pl.queuePage - 1
	}

	a.xmCheckpoint(true)
	pl.advancing = true
	pl.advanceGen++
	gen := pl.advanceGen
	albumID := pl.queueAlbumID
	pageSize := pl.queuePageSize
	if pageSize <= 0 {
		pageSize = xmTrackPageSize
	}
	asc := pl.queueAscending
	al := pl.album
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		tp, err := svc.AlbumTracks(ctx, albumID, nextPage, pageSize, asc)
		cancel()
		a.post(func() {
			if a.xm != x || pl.advanceGen != gen {
				return
			}
			pl.advancing = false
			if err != nil || len(tp.Items) == 0 {
				if err != nil {
					a.toast = "加载下一分页失败：" + err.Error()
				}
				a.xmSyncBgLoop()
				return
			}
			pl.queue = tp.Items
			pl.queuePage = nextPage
			if tp.MaxPage > 0 {
				pl.queueMaxPage = tp.MaxPage
			}
			pick := 0
			if delta < 0 {
				pick = len(tp.Items) - 1
			}
			pl.queueIdx = pick
			if top := x.top(); top != nil && top.kind == xmPageDetail && top.detail != nil &&
				top.detail.albumID == albumID && top.detail.ascending == asc {
				top.detail.page = nextPage
				top.detail.tracks = tp.Items
				top.detail.tracksLoaded = true
				if tp.MaxPage > 0 {
					top.detail.maxPage = tp.MaxPage
				}
			}
			a.xmOpenTrackStream(al, tp.Items[pick], 0, false)
		})
	}()
}

func (a *app) xmTick() {
	x := a.xm
	if x == nil || !x.player.active || x.player.audio == nil {
		return
	}
	pl := &x.player
	aud := pl.audio
	if err := aud.Err(); err != nil && pl.errMsg == "" {
		pl.errMsg = err.Error()
		a.syncNowPlaying()
	}
	_ = pl.position()
	_ = pl.duration()

	// Lite listen-time metering, wall-clock based so seeks never mint
	// billable seconds: only playback of quota-authorized content accrues,
	// weighted by playback speed. The dt cap keeps tick gaps (machine sleep,
	// frames paused) from being debited as listening time; real listening
	// across such a gap is under-counted, never over-counted.
	now := time.Now()
	if !pl.paused && aud.Playing() && pl.source.RequiresQuota && !pl.listenLastTick.IsZero() {
		dt := now.Sub(pl.listenLastTick)
		if dt > xmListenMaxTickDt {
			dt = xmListenMaxTickDt
		}
		if dt > 0 {
			pl.listenAcc += dt.Seconds() * a.rateOf(modeXimalaya)
		}
	}
	pl.listenLastTick = now

	ended := aud.Ended() && !pl.ended
	if ended || pl.listenAcc >= xmListenFlushSec {
		a.xmFlushListen(x)
	}

	if ended {
		pl.ended = true
		dur := pl.duration()
		if dur > 0 {
			pl.lastPos = dur
		}
		a.xmCheckpoint(true)
		a.syncNowPlaying()
		a.xmStepTrack(1)
		a.xmSyncBgLoop()
		return
	}

	if !pl.paused && aud.Playing() {
		if pl.lastReportAt.IsZero() || now.Sub(pl.lastReportAt) >= xmCheckpointEvery {
			pl.lastReportAt = now
			a.xmCheckpoint(false)
		}
	}
}

// xmFlushListen reports the accrued listen seconds plus any debt left over
// from a failed report. The seconds leave the ledger before the report
// flies; a failure posts them back into listenDebt on the main thread so
// the next flush retries them instead of losing or double-counting them.
func (a *app) xmFlushListen(x *xmApp) {
	pl := &x.player
	whole := int(pl.listenAcc)
	total := whole + pl.listenDebt
	if total <= 0 || x.svc == nil {
		return
	}
	pl.listenAcc -= float64(whole)
	pl.listenDebt = 0
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := svc.ReportListen(ctx, total)
		cancel()
		if err != nil {
			a.post(func() { pl.listenDebt += total })
		}
	}()
}

func (a *app) xmCheckpoint(forceCloud bool) {
	x := a.xm
	if x == nil || !x.player.active || x.player.track.ID == "" {
		return
	}
	pl := &x.player
	albumID := xmFirstNonEmpty(pl.album.ID, pl.track.AlbumID)
	if albumID == "" {
		return
	}
	pos := pl.position()
	dur := pl.duration()
	now := time.Now()
	ref, _ := strconv.ParseInt(strings.TrimSpace(pl.track.ID), 10, 64)
	orderNo := pl.track.OrderNo
	if orderNo <= 0 && pl.queueIdx >= 0 {
		orderNo = (max(1, pl.queuePage)-1)*max(1, pl.queuePageSize) + pl.queueIdx + 1
	}
	albumTitle := xmFirstNonEmpty(pl.album.Title, pl.track.AlbumTitle, pl.track.Title)
	author := xmFirstNonEmpty(pl.album.Author, pl.track.Author)
	cover := xmFirstNonEmpty(pl.album.CoverURL, pl.track.CoverURL)

	a.recordItem(hub.Item{
		Source:    hub.Ximalaya,
		ID:        albumID,
		Episode:   orderNo,
		Ref:       ref,
		Title:     albumTitle,
		Author:    author,
		Cover:     cover,
		Duration:  dur,
		Progress:  pos,
		WatchedAt: now,
	})

	entry := xm.HistoryEntry{
		AlbumID:     albumID,
		AlbumTitle:  albumTitle,
		CoverURL:    cover,
		Author:      author,
		TrackID:     pl.track.ID,
		TrackTitle:  pl.track.Title,
		OrderNo:     orderNo,
		PositionSec: int(pos.Seconds()),
		DurationSec: int(dur.Seconds()),
		UpdatedAt:   now,
	}
	x.hist = slices.DeleteFunc(x.hist, func(h xm.HistoryEntry) bool { return h.AlbumID == albumID })
	x.hist = append([]xm.HistoryEntry{entry}, x.hist...)

	if x.svc != nil && (forceCloud || pos > 0) {
		svc := x.svc
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = svc.ReportHistory(ctx, entry)
			cancel()
		}()
	}
}

// xmMediaSession is Ximalaya as the system's media controls show it: in
// modeXimalaya, and from other modes it plays on in, unless their own video
// or sound plays or they auto-play their own (modeAutoPlaysOnEnter).
func (a *app) xmMediaSession() (mediaSession, bool) {
	x := a.xm
	if x == nil {
		return mediaSession{}, false
	}
	pl := &x.player
	if !pl.active || pl.track.ID == "" ||
		(a.mode != modeXimalaya && (modeAutoPlaysOnEnter(a.mode) || a.otherModeAudioPlaying() || (pl.audio == nil && !pl.loading && !pl.advancing))) {
		return mediaSession{}, false
	}
	playing := !(pl.paused || pl.loading || pl.ended || pl.audio == nil)
	return mediaSession{
		title:   xmFirstNonEmpty(pl.track.Title, pl.album.Title, tl("喜马拉雅")),
		artist:  xmFirstNonEmpty(pl.track.Author, pl.album.Author, tl("喜马拉雅")),
		album:   xmFirstNonEmpty(pl.album.Title, pl.track.AlbumTitle),
		at:      pl.position(),
		dur:     pl.duration(),
		rate:    a.rateOf(modeXimalaya),
		playing: playing,
		toggle:  func() { a.xmSetPaused(playing) },
		stop:    a.xmStopAudio,
		step:    a.xmStepTrack,
		canPrev: pl.canStep(-1),
		canNext: pl.canStep(1),
		seek:    a.xmSeek,
	}, true
}

func (a *app) xmToggleManuscript() {
	x := a.xm
	if x == nil || !x.player.active || x.player.track.ID == "" {
		return
	}
	if x.manuscriptOpen {
		x.manuscriptOpen = false
		return
	}
	x.commentsOpen = false
	x.manuscriptOpen = true
	a.xmLoadManuscript(x.player.track.ID, false)
}

func (a *app) xmLoadManuscript(trackID string, force bool) {
	x := a.xm
	if x == nil || x.svc == nil || trackID == "" {
		return
	}
	m := &x.manuscript
	if !force && m.trackID == trackID && (m.loaded || m.loading) {
		return
	}
	m.gen++
	gen := m.gen
	m.trackID = trackID
	m.text = ""
	m.loaded = false
	m.loading = true
	m.err = ""
	m.scroll = ui.ScrollState{}
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		txt, err := svc.TrackManuscript(ctx, trackID)
		cancel()
		a.post(func() {
			if a.xm != x || m.gen != gen {
				return
			}
			m.loading = false
			if err != nil {
				m.err = err.Error()
				return
			}
			m.loaded = true
			m.text = strings.TrimSpace(txt)
		})
	}()
}

func (a *app) xmToggleComments() {
	x := a.xm
	if x == nil || !x.player.active || x.player.track.ID == "" {
		return
	}
	if x.commentsOpen {
		x.commentsOpen = false
		return
	}
	x.manuscriptOpen = false
	x.commentsOpen = true
	a.xmLoadComments(x.player.track.ID, false)
}

func (a *app) xmLoadComments(trackID string, reset bool) {
	x := a.xm
	if x == nil || x.svc == nil || trackID == "" {
		return
	}
	cm := &x.comments
	if cm.trackID != trackID || reset {
		cm.gen++
		cm.trackID = trackID
		cm.items = nil
		cm.page = 0
		cm.hasMore = true
		cm.loaded = false
		cm.loading = false
		cm.err = ""
		cm.list = ui.ListState{}
	}
	if cm.loading || (!cm.hasMore && cm.loaded) {
		return
	}
	nextPage := cm.page + 1
	gen := cm.gen
	cm.loading = true
	cm.err = ""
	svc := x.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), xmRequestTimeout)
		cp, err := svc.TrackComments(ctx, trackID, nextPage)
		cancel()
		a.post(func() {
			if a.xm != x || cm.gen != gen {
				return
			}
			cm.loading = false
			if err != nil {
				cm.err = err.Error()
				return
			}
			cm.loaded = true
			cm.page = nextPage
			cm.items = append(cm.items, cp.Items...)
			cm.hasMore = cp.HasMore && len(cp.Items) > 0
		})
	}()
}

func (a *app) xmHubOpen(it hub.Item) {
	if it.ID == "" {
		return
	}
	al := xm.Album{
		ID:       it.ID,
		Title:    it.Title,
		Author:   it.Author,
		CoverURL: it.Cover,
	}
	a.xmOpenAlbum(al)
	switch {
	case it.Ref > 0:
		a.xmPlayAlbumTrackByID(al, strconv.FormatInt(it.Ref, 10), "", it.Episode, it.Progress)
	case it.Episode > 0 || it.Progress > 0:
		a.xmPlayFirstAlbumTrack(al, max(1, it.Episode), it.Progress)
	}
}

func (a *app) xmView(c *ui.Context) {
	x := a.ensureXM()
	a.xmEnsureActiveLoaded()
	a.xmTick()
	if a.xmActivelyPlaying() {
		c.After(250 * time.Millisecond)
	}

	_, winH := a.roomSize(c)
	ui.Box(c.Key("xm-root")).Fill().Background(pal.bg).Children(func() {
		a.xmDock(c, x, winH)
		a.topRight(c)

		ui.Column(c.Key("xm-shell")).Fill().Children(func() {
			a.xmTopBar(c, x)
			ui.Column(c.Key("xm-main-body")).Grow(1).MinHeight(0).PaddingStart(a.pageLeft()).Children(func() {
				if top := x.top(); top != nil {
					switch top.kind {
					case xmPageSearch:
						a.xmSearchView(c, x, top.search)
					case xmPageDetail:
						a.xmDetailView(c, x, top.detail)
					}
				} else {
					switch x.root {
					case xmRootCategory:
						a.xmCategoryView(c, x)
					case xmRootRank:
						a.xmRankView(c, x)
					case xmRootSub:
						a.xmSubView(c, x)
					default:
						a.xmRecommendView(c, x)
					}
				}
			})
			if x.player.active {
				a.xmPlayerBar(c, x)
			}
		})

		if x.manuscriptOpen || x.commentsOpen {
			a.xmSideDrawer(c, x)
		}
	})
}

func (a *app) xmDock(c *ui.Context, x *xmApp, winH float32) {
	dock, look := a.dockFrame(c, "xm-dock", winH, len(xmRoots), 0)
	dock.Children(func() {
		for _, it := range xmRoots {
			on := len(x.stack) == 0 && x.root == it.root
			if on && it.root == xmRootSub {
				if it.tab == xmSubHistory {
					on = x.subTab == xmSubHistory
				} else {
					on = x.subTab != xmSubHistory
				}
			}
			if dockRow(c, "xm-dock:"+it.key, it.icon, it.label, on, pal.accent, look, "") {
				if it.root == xmRootSub {
					a.xmSelectSubTab(it.tab)
				} else {
					a.xmSelectRoot(it.root)
				}
			}
		}
	})
}

func (a *app) xmTopBar(c *ui.Context, x *xmApp) {
	ui.Row(c.Key("xm-topbar")).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(4).
		AlignItems(ui.Center).DragWindow().Children(func() {
		a.topLeft(c, "xm-top-left", func() {
			if top := x.top(); top != nil {
				if iconButton(c.Key("xm-back"), iconBack, 18, pal.muted, "返回").Clicked() {
					a.xmPop()
				}
				switch top.kind {
				case xmPageDetail:
					if top.detail != nil && strings.TrimSpace(top.detail.album.Title) != "" {
						rawText(c, top.detail.album.Title).FontSize(15).FontWeight(600).
							TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(240)
					} else {
						ui.Text(c, tl("专辑详情")).FontSize(15).FontWeight(600).
							TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(240)
					}
				default:
					ui.Text(c, tl(top.title)).FontSize(15).FontWeight(600).
						TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(240)
				}
			} else {
				a.brandSwitcher(c)
			}
		})

		left, fieldW := a.searchField(c)
		a.xmSearchField(c, x, ui.Row(c.Key("xm-search-field")).Absolute().Top(10).Left(left).Width(fieldW), fieldW >= searchIconW)
	})
}

func (a *app) xmSearchField(c *ui.Context, x *xmApp, field ui.Element, showLabel bool) {
	focused := c.Focused(x.searchBox)
	field.Height(36).Radius(10).Padding(0, 4, 0, 14).Gap(6).AlignItems(ui.Center).
		Background(onOff(focused, pal.searchFocus, pal.searchTint)).
		Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).
		Shadow(0, 6, 18, -8, pal.searchShadow)
	x.searchFieldEl = field
	field.Children(func() {
		in := ui.TextInputBase(c.Key("xm-search"), &a.query).Bind(&x.searchBox).Grow(1).MinWidth(0).
			Placeholder(tl("搜索专辑、有声书、播客、声音…")).FontSize(13.5).Label(tl("搜索喜马拉雅"))
		if in.Submitted() && !in.Composing() {
			a.xmSearch(a.query)
		}
		if a.query != "" {
			if iconButton(c.Key("xm-search-clear"), iconClose, 12, pal.muted, "清空搜索").Clicked() {
				a.query = ""
			}
		}
		ui.Box(c).Width(1).Height(16).Background(pal.hairline)
		goBtn := ui.ButtonBase(c.Key("xm-go")).Height(30).PaddingX(12).Gap(5).Radius(7).
			AlignItems(ui.Center).FocusRing(false).Label(tl("搜索按钮"))
		if goBtn.Hovered() {
			goBtn.Background(pal.hover)
		}
		goBtn.Children(func() {
			ui.Icon(c, iconSearch).Size(14, 14).TextColor(onOff(goBtn.Hovered(), pal.accent, pal.text))
			if showLabel {
				ui.Text(c, tl("搜索")).FontSize(13).FontWeight(600).
					TextColor(onOff(goBtn.Hovered(), pal.accent, pal.text)).SingleLine()
			}
		})
		if goBtn.Clicked() {
			a.xmSearch(a.query)
		}
	})
}

func (a *app) xmSearchList(c *ui.Context) {
	x := a.xm
	if x == nil {
		return
	}
	q := strings.TrimSpace(a.query)
	history := a.searchHistory(hub.Ximalaya)
	hasRecent := len(history.Searches(1)) > 0
	hasHot := len(x.hotWords) > 0
	if q == "" && !hasRecent && !hasHot {
		return
	}
	left, width := a.searchField(c)
	top := float32(topBarHeight - 4)
	if x.searchFieldEl.Valid() {
		if b := x.searchFieldEl.Bounds(); b.W > 100 {
			left, width, top = b.X, b.W, b.Y+b.H+4
		}
	}
	ui.Column(c.Key("xm-sug-list")).Absolute().Top(top).Left(left).Width(width).Padding(8, 6).Gap(4).Radius(10).
		Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 30, -6, pal.cardShadow).ZIndex(60).Children(func() {
		if q == "" && hasHot {
			ui.Text(c, tl("热门搜索")).FontSize(11.5).FontWeight(600).TextColor(pal.faint).Padding(2, 8, 2, 8)
			ui.Row(c.Key("xm-hot-chips")).Padding(2, 8, 6, 8).Gap(6).Wrap().Children(func() {
				limit := min(10, len(x.hotWords))
				for i := range limit {
					w := strings.TrimSpace(x.hotWords[i])
					if w == "" {
						continue
					}
					chip := ui.Box(c.Key(fmt.Sprintf("xm-hot:%d:%s", i, w))).Height(26).PaddingX(10).Radius(13).
						Center().Cursor(ui.CursorPointer).Label(rawStr(w)).KeepFocus()
					chip.Background(onOff(chip.Hovered(), pal.tabHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
					chip.HandleInput(func(ev ui.InputEvent) bool {
						if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
							a.query = w
							a.xmSearch(w)
							return true
						}
						return false
					})
					chip.Children(func() {
						rawText(c, w).FontSize(12).TextColor(pal.text).SingleLine()
					})
				}
			})
		}
		if q == "" && hasRecent {
			a.hubRecentRows(c, history, func(w string) {
				a.query = w
				a.xmSearch(w)
			})
		}
		if q != "" && hasHot {
			ql := strings.ToLower(q)
			shown := 0
			for _, w := range x.hotWords {
				if !strings.Contains(strings.ToLower(w), ql) {
					continue
				}
				word := w
				row := ui.Row(c.Key("xm-hot-match:" + word)).Height(30).PaddingX(8).Gap(8).Radius(7).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(rawStr(word)).KeepFocus()
				if row.Hovered() {
					row.Background(pal.hover)
				}
				row.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						a.query = word
						a.xmSearch(word)
						return true
					}
					return false
				})
				row.Children(func() {
					ui.Icon(c, iconSearch).Size(12, 12).TextColor(pal.faint)
					rawText(c, word).FontSize(13).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				})
				shown++
				if shown >= 5 {
					break
				}
			}
		}
		if a.hub != nil {
			a.hubEverywhereRow(c, q)
		}
	})
}

func (a *app) xmRecommendView(c *ui.Context, x *xmApp) {
	winW := a.xmListW(c)
	inset := xmPageInset(winW)
	cols := xmAlbumCols(winW, inset)

	ui.Row(c.Key("xm-rec-hdr")).Padding(10, inset+barGutter, 6, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("发现与推荐")).FontSize(20).FontWeight(700).TextColor(pal.strong).SingleLine()
		ui.Spacer(c)
		if refreshIconButton(c.Key("xm-rec-refresh"), 14, pal.muted, "刷新推荐").Clicked() {
			a.xmLoadHomeFeed(true)
		}
	})

	if len(x.channels) > 0 {
		ui.Row(c.Key("xm-rec-channels")).Padding(2, inset+barGutter, 6, inset).Gap(6).Wrap().Children(func() {
			for i, ch := range x.channels {
				idx := i
				title := xmFirstNonEmpty(ch.Title, fmt.Sprintf("#%d", ch.PageID))
				if fqFilterChip(c, fmt.Sprintf("xm-ch:%d:%d", idx, ch.PageID), title, x.channelIdx == idx, true).Clicked() {
					if x.channelIdx != idx {
						x.channelIdx = idx
						x.tabID = 0
						x.feedLoaded = false
						x.feedList = ui.ListState{}
						a.xmLoadHomeFeed(true)
					}
				}
			}
		})
	}

	if len(x.feed.Tabs) > 1 {
		ui.Row(c.Key("xm-rec-tabs")).Padding(0, inset+barGutter, 8, inset).Gap(6).Wrap().Children(func() {
			for _, tb := range x.feed.Tabs {
				tid := tb.TabID
				title := xmFirstNonEmpty(tb.Title, fmt.Sprintf("#%d", tid))
				if fqFilterChip(c, fmt.Sprintf("xm-ftab:%d", tid), title, x.tabID == tid, true).Clicked() {
					if x.tabID != tid {
						x.tabID = tid
						x.feedList = ui.ListState{}
						a.xmLoadHomeFeed(true)
					}
				}
			}
		})
	}

	type recRow struct {
		shelfTitle string
		albums     []xm.Album
	}
	var rows []recRow
	for _, sh := range x.feed.Shelves {
		if len(sh.Items) == 0 {
			continue
		}
		if strings.TrimSpace(sh.Title) != "" {
			rows = append(rows, recRow{shelfTitle: sh.Title})
		}
		for i := 0; i < len(sh.Items); i += cols {
			rows = append(rows, recRow{albums: sh.Items[i:min(i+cols, len(sh.Items))]})
		}
	}
	if len(x.feed.Items) > 0 {
		if len(x.feed.Shelves) > 0 {
			rows = append(rows, recRow{shelfTitle: tl("猜你喜欢")})
		}
		for i := 0; i < len(x.feed.Items); i += cols {
			rows = append(rows, recRow{albums: x.feed.Items[i:min(i+cols, len(x.feed.Items))]})
		}
	}

	total := len(rows) + 1
	x.feedList.KeepOffset = true
	x.feedList.Key = func(row int) any {
		if row == len(rows) {
			return "xm-rec-foot"
		}
		r := rows[row]
		if r.shelfTitle != "" {
			return fmt.Sprintf("sh:%d:%s", row, r.shelfTitle)
		}
		return fmt.Sprintf("rg:%d:%d:%s", cols, row, r.albums[0].ID)
	}
	ui.List(c.Key("xm-rec-list"), &x.feedList, total, func(row int) {
		if row == len(rows) {
			errMsg := xmFirstNonEmpty(x.feedErr, x.channelsErr)
			a.fqListFooter(c, "xm-rec", x.feedLoading || x.channelsLoading, x.feedLoaded, len(rows), false, errMsg, "暂无推荐内容", nil, func() {
				if !x.channelsLoaded {
					a.xmEnsureRecommendLoaded()
				} else {
					a.xmLoadHomeFeed(true)
				}
			})
			return
		}
		r := rows[row]
		if r.shelfTitle != "" {
			ui.Row(c).Padding(12, inset+barGutter, 8, inset).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(3.5).Height(15).Radius(2).Background(pal.accent)
				rawText(c, r.shelfTitle).FontSize(16).FontWeight(700).TextColor(pal.strong).SingleLine()
			})
			return
		}
		ui.Row(c).Padding(4, inset+barGutter, 18, inset).Gap(xmCardGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				if j < len(r.albums) {
					al := r.albums[j]
					a.xmAlbumCard(c.Key(fmt.Sprintf("rec:%d:%d:%s", row, j, al.ID)), x, al, 0).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1)
}

func (a *app) xmCategoryView(c *ui.Context, x *xmApp) {
	winW := a.xmListW(c)
	inset := xmPageInset(winW)

	ui.Row(c.Key("xm-cat-hdr")).Padding(10, inset+barGutter, 6, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("全部分类")).FontSize(20).FontWeight(700).TextColor(pal.strong).SingleLine()
		ui.Spacer(c)
		for _, srt := range xmCategorySorts {
			code := srt.code
			if fqFilterChip(c, fmt.Sprintf("xm-cat-sort:%d", code), srt.label, x.catSort == code, false).Clicked() {
				if x.catSort != code {
					x.catSort = code
					a.xmLoadCategoryAlbums(true)
				}
			}
		}
	})

	if len(x.cats) > 0 {
		ui.Row(c.Key("xm-cat-pills")).Padding(2, inset+barGutter, 10, inset).Gap(6).Wrap().Children(func() {
			for _, cat := range x.cats {
				cid := cat.ID
				label := xmFirstNonEmpty(cat.Title, cat.Name, fmt.Sprintf("#%d", cid))
				if fqFilterChip(c, fmt.Sprintf("xm-cat:%d", cid), label, x.catID == cid, true).Clicked() {
					if x.catID != cid {
						x.catID = cid
						a.xmLoadCategoryAlbums(true)
					}
				}
			}
		})
	} else if x.catsErr != "" {
		ui.Box(c).Padding(4, inset+barGutter, 8, inset).Children(func() {
			a.fqErrorBanner(c, "xm-cats", x.catsErr, func() { a.xmEnsureCategoryLoaded() })
		})
	}

	a.xmAlbumGrid(c, x, "cat", x.catAlbums, "该分类下暂无专辑",
		func() { a.xmLoadCategoryAlbums(false) },
		func() { a.xmLoadCategoryAlbums(false) },
	)
}

func (a *app) xmRankView(c *ui.Context, x *xmApp) {
	winW := a.xmListW(c)
	inset := xmPageInset(winW)
	cols := xmAlbumCols(winW, inset)

	ui.Row(c.Key("xm-rank-hdr")).Padding(10, inset+barGutter, 6, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("热门榜单")).FontSize(20).FontWeight(700).TextColor(pal.strong).SingleLine()
		ui.Spacer(c)
		if refreshIconButton(c.Key("xm-rank-refresh"), 14, pal.muted, "刷新榜单").Clicked() {
			a.xmEnsureRankLoaded(true)
		}
	})

	if len(x.boards) > 0 {
		ui.ScrollHorizontal(c.Key("xm-rank-pills")).Height(42+barGutter).Padding(6, inset+barGutter, barGutter, inset).Gap(6).AlignItems(ui.Center).Children(func() {
			for i, bd := range x.boards {
				idx := i
				title := xmFirstNonEmpty(bd.Title, bd.ID)
				if fqFilterChip(c, fmt.Sprintf("xm-bd:%d:%s", idx, bd.ID), title, x.boardIdx == idx, true).Clicked() {
					if x.boardIdx != idx {
						x.boardIdx = idx
						x.rankLoaded = false
						x.rankList = ui.ListState{}
						a.xmLoadRankAlbums(true)
					}
				}
			}
		})
	}

	nRows := 0
	if len(x.rankAlbums) > 0 {
		nRows = (len(x.rankAlbums) + cols - 1) / cols
	}
	total := nRows + 1
	x.rankList.KeepOffset = true
	x.rankList.Key = func(row int) any {
		if row == nRows {
			return "xm-rank-foot"
		}
		return fmt.Sprintf("rk:%d:%d", cols, row)
	}
	ui.List(c.Key("xm-rank-grid"), &x.rankList, total, func(row int) {
		if row == nRows {
			errMsg := xmFirstNonEmpty(x.rankErr, x.boardsErr)
			a.fqListFooter(c, "xm-rank", x.rankLoading || x.boardsLoading, x.rankLoaded, len(x.rankAlbums), false, errMsg, "暂无榜单数据", nil, func() {
				a.xmEnsureRankLoaded(true)
			})
			return
		}
		start := row * cols
		ui.Row(c).Padding(4, inset+barGutter, 20, inset).Gap(xmCardGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(x.rankAlbums) {
					al := x.rankAlbums[idx]
					a.xmAlbumCard(c.Key(fmt.Sprintf("rank:%d:%s", idx+1, al.ID)), x, al, idx+1).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1)
}

func (a *app) xmSubView(c *ui.Context, x *xmApp) {
	winW := a.xmListW(c)
	inset := xmPageInset(winW)
	cols := xmAlbumCols(winW, inset)

	ui.Row(c.Key("xm-sub-hdr")).Padding(10, inset+barGutter, 8, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		hdrTitle := onOff(x.subTab == xmSubHistory, "收听历史", "我的")
		ui.Text(c, tl(hdrTitle)).FontSize(20).FontWeight(700).TextColor(pal.strong).SingleLine()
		if x.subTab != xmSubHistory && len(x.subs) > 0 {
			ui.Row(c).Height(22).PaddingX(8).Radius(11).AlignItems(ui.Center).Background(pal.hover).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("%d 张专辑", len(x.subs)))).FontSize(11.5).FontWeight(600).TextColor(pal.muted).SingleLine()
			})
		}
		ui.Spacer(c)
		for _, st := range []struct {
			tab   xmSubTab
			label string
		}{
			{xmSubAll, "全部"},
			{xmSubAlbums, "已订阅"},
			{xmSubHistory, "收听历史"},
		} {
			tb := st.tab
			if fqFilterChip(c, fmt.Sprintf("xm-sub-tab:%d", tb), st.label, x.subTab == tb, false).Clicked() {
				x.subTab = tb
				x.subList = ui.ListState{}
			}
		}
		if refreshIconButton(c.Key("xm-sub-refresh"), 14, pal.muted, "刷新订阅").Clicked() {
			a.xmEnsureSubLoaded(true)
		}
	})

	showSubs := x.subTab != xmSubHistory
	showHist := x.subTab != xmSubAlbums

	if !x.subsLoading && !x.histLoading &&
		((!showSubs || len(x.subs) == 0) && (!showHist || len(x.hist) == 0)) &&
		x.subsErr == "" && x.histErr == "" {
		ui.Column(c.Key("xm-sub-empty")).Grow(1).Center().Gap(12).Padding(32).Children(func() {
			ui.Box(c).Size(64, 64).Radius(20).Center().Background(pal.accent.Alpha(0.12)).Children(func() {
				ui.Icon(c, xmIconHeadphones).Size(28, 28).TextColor(pal.accent)
			})
			emptyTitle := onOff(x.subTab == xmSubHistory, "暂无收听记录", "还没有订阅专辑")
			ui.Text(c, tl(emptyTitle)).FontSize(16.5).FontWeight(700).TextColor(pal.strong)
			ui.Text(c, tl("订阅喜欢的有声书与播客，未登录保存在本地，登录后自动与云端合并")).FontSize(13).TextColor(pal.muted).TextAlign(ui.Center)
			cta := ui.ButtonBase(c.Key("xm-sub-go-rec")).Row().Height(36).PaddingX(18).Gap(7).Radius(18).
				AlignItems(ui.Center).FocusRing(false).Background(pal.accent).Label(tl("去发现好节目"))
			if cta.Hovered() {
				cta.Opacity(0.92)
			}
			cta.Children(func() {
				ui.Icon(c, iconCompass).Size(15, 15).TextColor(white)
				ui.Text(c, tl("去发现好节目")).FontSize(13.5).FontWeight(600).TextColor(white).SingleLine()
			})
			if cta.Clicked() {
				a.xmSelectRoot(xmRootRecommend)
			}
		})
		return
	}

	type subRow struct {
		heading string
		subs    []xm.Album
		hist    *xm.HistoryEntry
	}
	var rows []subRow
	if showSubs && len(x.subs) > 0 {
		if x.subTab == xmSubAll {
			rows = append(rows, subRow{heading: "已订阅"})
		}
		for i := 0; i < len(x.subs); i += cols {
			rows = append(rows, subRow{subs: x.subs[i:min(i+cols, len(x.subs))]})
		}
	}
	if showHist && len(x.hist) > 0 {
		if x.subTab == xmSubAll {
			rows = append(rows, subRow{heading: "收听历史"})
		}
		for i := range x.hist {
			h := x.hist[i]
			rows = append(rows, subRow{hist: &h})
		}
	}

	total := len(rows) + 1
	x.subList.KeepOffset = true
	x.subList.Key = func(row int) any {
		if row == len(rows) {
			return "xm-sub-foot"
		}
		r := rows[row]
		if r.heading != "" {
			return "hdr:" + r.heading
		}
		if r.hist != nil {
			return "hist:" + r.hist.AlbumID + ":" + r.hist.TrackID
		}
		return fmt.Sprintf("sub:%d:%d:%s", cols, row, r.subs[0].ID)
	}
	ui.List(c.Key("xm-sub-list"), &x.subList, total, func(row int) {
		if row == len(rows) {
			errMsg := xmFirstNonEmpty(x.subsErr, x.histErr)
			a.fqListFooter(c, "xm-sub", x.subsLoading || x.histLoading, x.subsLoaded || x.histLoaded, len(rows), false, errMsg, "暂无内容", nil, func() {
				a.xmEnsureSubLoaded(true)
			})
			return
		}
		r := rows[row]
		if r.heading != "" {
			ui.Row(c).Padding(10, inset+barGutter, 8, inset).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(3.5).Height(15).Radius(2).Background(pal.accent)
				ui.Text(c, tl(r.heading)).FontSize(15.5).FontWeight(700).TextColor(pal.strong).SingleLine()
			})
			return
		}
		if r.hist != nil {
			a.xmHistoryRow(c, x, *r.hist, inset)
			return
		}
		ui.Row(c).Padding(4, inset+barGutter, 18, inset).Gap(xmCardGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				if j < len(r.subs) {
					al := r.subs[j]
					a.xmAlbumCard(c.Key(fmt.Sprintf("sub:%d:%d:%s", row, j, al.ID)), x, al, 0).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1)
}

func (a *app) xmHistoryRow(c *ui.Context, x *xmApp, h xm.HistoryEntry, inset float32) {
	al := xm.Album{
		ID:       h.AlbumID,
		Title:    h.AlbumTitle,
		Author:   h.Author,
		CoverURL: h.CoverURL,
	}
	ui.Box(c.Key("xm-hist-wrap:"+h.AlbumID)).Padding(3, inset+barGutter, 3, inset).Children(func() {
		b := ui.ButtonBase(c.Key("xm-hist:"+h.AlbumID)).Row().Padding(10, 12).Gap(14).Radius(12).
			AlignItems(ui.Center).FocusRing(false).Label(rawStr(xmFirstNonEmpty(h.AlbumTitle, h.TrackTitle, h.AlbumID)))
		hovered := b.Hovered()
		b.Background(onOff(hovered, pal.hover, pal.raised)).Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder))
		b.Children(func() {
			cov := ui.Box(c).Size(56, 56).Radius(9).Clip().Background(pal.well).Border(1, pal.cardBorder).Shrink(0)
			cov.Children(func() {
				a.xmCoverImage(c, x, h.CoverURL, h.AlbumTitle, thumbEdge)
			})
			ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				rawText(c, xmFirstNonEmpty(h.AlbumTitle, h.TrackTitle, h.AlbumID)).FontSize(14.5).FontWeight(600).
					TextColor(onOff(hovered, pal.accent, pal.strong)).SingleLine()
				if h.TrackTitle != "" || h.OrderNo > 0 {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						if h.OrderNo > 0 {
							ui.Text(c, tl(fmt.Sprintf("第 %d 集", h.OrderNo))).FontSize(12).TextColor(pal.accent).FontWeight(600).SingleLine()
						}
						if h.TrackTitle != "" {
							rawText(c, h.TrackTitle).FontSize(12.5).TextColor(pal.muted).SingleLine().Grow(1).Shrink(1).MinWidth(0)
						}
					})
				}
				if h.PositionSec > 0 {
					prog := xmDurationClock(h.PositionSec)
					if h.DurationSec > 0 {
						prog += " / " + xmDurationClock(h.DurationSec)
					}
					ui.Text(c, tl("收听至 "+prog)).FontSize(11.5).TextColor(pal.faint).SingleLine()
				}
			})
			ui.Row(c).Height(30).PaddingX(12).Gap(5).Radius(15).AlignItems(ui.Center).
				Background(pal.accent.Alpha(onOff[float32](hovered, 0.22, 0.12))).Shrink(0).Children(func() {
				ui.Icon(c, iconPlay).Size(11, 11).TextColor(pal.accent)
				ui.Text(c, tl("继续收听")).FontSize(12).FontWeight(600).TextColor(pal.accent).SingleLine()
			})
		})
		if b.Clicked() {
			a.xmOpenAlbum(al)
			if h.TrackID != "" {
				a.xmPlayAlbumTrackByID(al, h.TrackID, h.TrackTitle, h.OrderNo, time.Duration(h.PositionSec)*time.Second)
			} else {
				a.xmPlayFirstAlbumTrack(al, max(1, h.OrderNo), time.Duration(h.PositionSec)*time.Second)
			}
		}
	})
}

func (a *app) xmSearchView(c *ui.Context, x *xmApp, st *xmSearchState) {
	if st == nil {
		return
	}
	winW := a.xmListW(c)
	inset := xmPageInset(winW)

	ui.Row(c.Key("xm-search-hdr")).Padding(10, inset+barGutter, 10, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		rawText(c, st.keyword).FontSize(18).FontWeight(700).TextColor(pal.strong).SingleLine().Shrink(1).MinWidth(0)
		ui.Spacer(c)
		if fqFilterChip(c, "xm-search-tab:albums", "专辑", st.tab == xmSearchTabAlbums, false).Clicked() {
			st.tab = xmSearchTabAlbums
			a.xmEnsureSearchLoaded(st)
		}
		if fqFilterChip(c, "xm-search-tab:tracks", "声音", st.tab == xmSearchTabTracks, false).Clicked() {
			st.tab = xmSearchTabTracks
			a.xmEnsureSearchLoaded(st)
		}
	})

	if st.tab == xmSearchTabAlbums {
		a.xmAlbumGrid(c, x, "search:"+st.keyword, st.albums, "未找到相关专辑",
			func() { a.xmLoadSearchAlbums(st, false) },
			func() { a.xmLoadSearchAlbums(st, false) },
		)
		return
	}

	l := st.tracks
	total := len(l.items) + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == len(l.items) {
			return "xm-strack-foot"
		}
		return "str:" + l.items[row].ID
	}
	ui.List(c.Key("xm-search-tracks:"+st.keyword), &l.list, total, func(row int) {
		if row == len(l.items) {
			a.fqListFooter(c, "xm-stracks", l.loading, l.loaded, len(l.items), l.hasMore, l.err, "未找到相关声音",
				func() { a.xmLoadSearchTracks(st, false) },
				func() { a.xmLoadSearchTracks(st, false) },
			)
			return
		}
		tr := l.items[row]
		isPlaying := x.player.active && x.player.track.ID == tr.ID
		ui.Box(c.Key("xm-str:"+tr.ID)).Padding(2, inset+barGutter, 2, inset).Children(func() {
			b := ui.ButtonBase(c.Key("play")).Row().Height(54).Padding(0, 12).Gap(12).Radius(10).
				AlignItems(ui.Center).FocusRing(false).Label(rawStr(xmFirstNonEmpty(tr.Title, tr.ID)))
			switch {
			case isPlaying:
				b.Background(pal.accent.Alpha(onOff[float32](b.Hovered(), 0.18, 0.11)))
			case b.Hovered():
				b.Background(pal.hover)
			}
			b.Children(func() {
				cov := ui.Box(c).Size(38, 38).Radius(7).Clip().Background(pal.well).Shrink(0)
				cov.Children(func() {
					a.xmCoverImage(c, x, tr.CoverURL, tr.Title, thumbEdge)
				})
				ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					rawText(c, xmFirstNonEmpty(tr.Title, tr.ID)).FontSize(13.5).FontWeight(onOff(isPlaying, 600, 500)).
						TextColor(onOff(isPlaying, pal.accent, pal.text)).SingleLine()
					sub := xmFirstNonEmpty(tr.AlbumTitle, tr.Author)
					if sub != "" {
						rawText(c, sub).FontSize(11.5).TextColor(pal.muted).SingleLine()
					}
				})
				if tr.IsPaid && !tr.IsAuthorized {
					xmPaidBadge(c, "VIP")
				}
				if tr.DurationSec > 0 {
					ui.Text(c, rawStr(xmDurationClock(tr.DurationSec))).FontSize(12).FontFeatures("tnum").TextColor(pal.faint).SingleLine()
				}
			})
			if b.Clicked() {
				a.xmPlayStandaloneTrack(tr, 0)
			}
		})
	}).Grow(1)
}

func (a *app) xmDetailView(c *ui.Context, x *xmApp, d *xmDetailState) {
	if d == nil {
		return
	}
	winW := a.xmListW(c)
	inset := xmPageInset(winW)
	narrow := winW < 580

	const headRows = 2
	tracks := d.tracks
	trackEnd := headRows + len(tracks)
	total := trackEnd + 1

	d.list.KeepOffset = true
	d.list.Key = func(row int) any {
		switch {
		case row == 0:
			return "xm-hero"
		case row == 1:
			return "xm-toolbar"
		case row == trackEnd:
			return "xm-foot"
		default:
			tr := tracks[row-headRows]
			return fmt.Sprintf("tr:%d:%s", row-headRows, tr.ID)
		}
	}

	ui.List(c.Key("xm-detail:"+d.albumID), &d.list, total, func(row int) {
		switch {
		case row == 0:
			a.xmDetailHero(c, x, d, inset, narrow)
		case row == 1:
			a.xmDetailToolbar(c, d, inset)
		case row == trackEnd:
			ui.Column(c.Key("xm-detail-foot")).Padding(16, inset+barGutter, 32, inset).AlignItems(ui.Center).Gap(8).Children(func() {
				switch {
				case d.tracksLoading:
					ui.Text(c, tl("正在加载声音列表…")).FontSize(12.5).TextColor(pal.faint)
				case d.tracksErr != "":
					a.fqErrorBanner(c, "xm-tracks", d.tracksErr, func() { a.xmLoadAlbumTracks(d, d.page, true) })
				case d.tracksLoaded && len(tracks) == 0:
					ui.Text(c, tl("该专辑暂无声音")).FontSize(13).TextColor(pal.faint)
				case len(tracks) > 0:
					countN := d.totalTracks
					if countN <= 0 {
						countN = len(tracks)
					}
					ui.Text(c, tl(fmt.Sprintf("共 %d 集", countN))).FontSize(12).TextColor(pal.faint)
				}
			})
		default:
			idx := row - headRows
			a.xmTrackRow(c, x, d, idx, tracks[idx], inset)
		}
	}).Grow(1)
}

func (a *app) xmDetailHero(c *ui.Context, x *xmApp, d *xmDetailState, inset float32, narrow bool) {
	al := d.album
	subscribed := x.svc != nil && x.svc.IsSubscribed(d.albumID)
	hist, hasHist := a.xmHistoryForAlbum(d.albumID)
	isPlayingThisAlbum := x.player.active && x.player.album.ID == d.albumID

	ui.Column(c.Key("xm-hero")).Padding(14, inset+barGutter, 12, inset).Gap(12).Children(func() {
		if d.detailErr != "" && !d.detailLoaded {
			a.fqErrorBanner(c, "xm-detail-err", d.detailErr, func() { a.xmLoadAlbumDetail(d) })
		}
		ui.Row(c).Padding(onOff[float32](narrow, 14, 20)).Gap(onOff[float32](narrow, 14, 22)).Radius(16).AlignItems(ui.Start).
			Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
			covEdge := onOff[float32](narrow, 104, 156)
			cov := ui.Box(c).Size(covEdge, covEdge).Radius(14).Clip().Background(pal.well).
				Border(1, pal.cardBorder).Shrink(0)
			cov.Children(func() {
				a.xmCoverImage(c, x, al.CoverURL, al.Title, coverEdge)
			})

			ui.Column(c).Gap(10).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					rawText(c, xmFirstNonEmpty(al.Title, d.albumID)).FontSize(21).FontWeight(700).
						TextColor(pal.strong).LineHeight(1.25).Shrink(1).MinWidth(0)
					if al.IsFinished {
						ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(fqOKColor.Alpha(0.14)).Children(func() {
							ui.Text(c, tl("已完结")).FontSize(11).FontWeight(600).TextColor(fqOKColor).SingleLine()
						})
					}
					if al.IsVIP || al.IsPaid {
						xmPaidBadge(c, onOff(al.IsVIP, "VIP", "付费"))
					}
				})

				ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
					if al.Author != "" {
						rawText(c, al.Author).FontSize(13.5).FontWeight(500).TextColor(pal.text).SingleLine()
					}
					if al.Category != "" {
						ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(pal.hover).Children(func() {
							rawText(c, al.Category).FontSize(11.5).TextColor(pal.muted).SingleLine()
						})
					}
					if al.Score > 0 {
						ui.Text(c, tl(fmt.Sprintf("%.1f 分", al.Score))).FontSize(12.5).FontWeight(700).TextColor(ui.Hex("#e6a23c")).SingleLine()
					}
				})

				trackTotal := max(al.TrackCount, d.totalTracks)
				if al.PlayCount > 0 || trackTotal > 0 || al.LastUptrackTitle != "" {
					ui.Row(c).Gap(14).AlignItems(ui.Center).Wrap().Children(func() {
						if al.PlayCount > 0 {
							ui.Text(c, tl(count(int(al.PlayCount))+"次播放")).FontSize(12.5).TextColor(pal.muted).SingleLine()
						}
						if trackTotal > 0 {
							ui.Text(c, tl(fmt.Sprintf("共 %d 集", trackTotal))).FontSize(12.5).TextColor(pal.muted).SingleLine()
						}
						if al.LastUptrackTitle != "" {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
								ui.Text(c, tl("更新：")).FontSize(12.5).TextColor(pal.faint).SingleLine()
								rawText(c, al.LastUptrackTitle).FontSize(12.5).TextColor(pal.muted).SingleLine().Shrink(1).MinWidth(0)
							})
						}
					})
				}

				if intro := strings.TrimSpace(al.Intro); intro != "" {
					txt := rawText(c, intro).FontSize(13).LineHeight(1.52).TextColor(pal.muted)
					if !d.introOpen {
						txt.MaxLines(3)
					}
					if utf8.RuneCountInString(intro) > 110 || strings.Count(intro, "\n") >= 3 {
						toggleLbl := onOff(d.introOpen, "收起简介", "展开简介")
						ui.Row(c).Children(func() {
							tb := ui.ButtonBase(c.Key("xm-intro-toggle")).FocusRing(false).Label(tl(toggleLbl))
							tb.Children(func() {
								ui.Text(c, tl(toggleLbl)).FontSize(12).FontWeight(500).TextColor(pal.accent)
							})
							if tb.Clicked() {
								d.introOpen = !d.introOpen
							}
						})
					}
				} else if d.detailLoading {
					ui.Text(c, tl("正在加载专辑详情…")).FontSize(12.5).TextColor(pal.faint)
				}

				ui.Row(c).Gap(10).Margin(4, 0, 0, 0).AlignItems(ui.Center).Wrap().Children(func() {
					playLabel := "开始播放"
					switch {
					case isPlayingThisAlbum && !x.player.paused:
						playLabel = "播放中"
					case isPlayingThisAlbum && x.player.paused:
						playLabel = "继续收听"
					case hasHist && hist.OrderNo > 0:
						playLabel = fmt.Sprintf("继续收听（第 %d 集）", hist.OrderNo)
					case hasHist && hist.TrackID != "":
						playLabel = "继续收听"
					}
					primary := ui.ButtonBase(c.Key("xm-detail-play")).Row().Height(36).PaddingX(18).Gap(7).Radius(10).
						AlignItems(ui.Center).FocusRing(false).Background(pal.accent).Label(tl(playLabel))
					if primary.Hovered() {
						primary.Opacity(0.92)
					}
					primary.Children(func() {
						ui.Icon(c, onOff(isPlayingThisAlbum && !x.player.paused, iconPause, iconPlay)).Size(13, 13).TextColor(white)
						ui.Text(c, tl(playLabel)).FontSize(13.5).FontWeight(600).TextColor(white).SingleLine()
					})
					if primary.Clicked() {
						if isPlayingThisAlbum && !x.player.paused {
							a.xmSetPaused(true)
						} else {
							a.xmStartOrResumeDetail(d)
						}
					}

					subLabel := onOff(subscribed, "已订阅", "订阅")
					subIcon := onOff(subscribed, iconCheck, fqIconPlus)
					if fqActionPill(c, "xm-detail-sub", subIcon, subLabel, subscribed).Disabled(d.subBusy).Clicked() {
						a.xmToggleSubscribed(d)
					}
				})
			})
		})
	})
}

func (a *app) xmDetailToolbar(c *ui.Context, d *xmDetailState, inset float32) {
	trackTotal := max(d.totalTracks, d.album.TrackCount)
	maxPage := d.maxPage
	if maxPage <= 0 && trackTotal > xmTrackPageSize {
		maxPage = (trackTotal + xmTrackPageSize - 1) / xmTrackPageSize
	}

	ui.Column(c.Key("xm-toolbar")).Padding(4, inset+barGutter, 10, inset).Gap(8).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(3.5).Height(16).Radius(2).Background(pal.accent)
			ui.Text(c, tl("声音列表")).FontSize(16.5).FontWeight(700).TextColor(pal.strong).SingleLine()
			if trackTotal > 0 {
				ui.Text(c, tl(fmt.Sprintf("共 %d 集", trackTotal))).FontSize(12.5).TextColor(pal.muted).SingleLine()
			}
			ui.Spacer(c)

			orderLbl := onOff(d.ascending, "正序", "倒序")
			ob := ui.ButtonBase(c.Key("xm-order-toggle")).Row().Height(28).PaddingX(10).Gap(5).Radius(8).
				AlignItems(ui.Center).FocusRing(false).Border(1, pal.hairline).Label(tl(orderLbl))
			ob.Background(onOff(ob.Hovered(), pal.hover, pal.pillBg))
			ob.Children(func() {
				ui.Icon(c, fqIconSort).Size(12.5, 12.5).TextColor(onOff(!d.ascending, pal.accent, pal.muted))
				ui.Text(c, tl(orderLbl)).FontSize(12).FontWeight(500).TextColor(onOff(!d.ascending, pal.accent, pal.text)).SingleLine()
			})
			if ob.Clicked() {
				a.xmToggleDetailOrder(d)
			}

			if refreshIconButton(c.Key("xm-tracks-refresh"), 13.5, pal.muted, "刷新列表").Clicked() {
				a.xmLoadAlbumDetail(d)
				a.xmLoadAlbumTracks(d, d.page, true)
			}
		})

		if maxPage > 1 {
			ui.Row(c.Key("xm-range-pills")).Gap(6).Wrap().Children(func() {
				limit := min(maxPage, 24)
				for p := 1; p <= limit; p++ {
					pg := p
					lbl := xmPageRangeLabel(pg, xmTrackPageSize, trackTotal, d.ascending)
					if fqFilterChip(c, fmt.Sprintf("xm-page:%d", pg), lbl, d.page == pg, true).Clicked() {
						if d.page != pg {
							a.xmLoadAlbumTracks(d, pg, true)
						}
					}
				}
				if maxPage > 24 {
					opts := make([]string, maxPage)
					selected := ""
					for p := 1; p <= maxPage; p++ {
						lbl := xmPageRangeLabel(p, xmTrackPageSize, trackTotal, d.ascending)
						opts[p-1] = lbl
						if p == d.page {
							selected = lbl
						}
					}
					if selected == "" && len(opts) > 0 {
						selected = opts[0]
					}
					if trSelect(c.Key("xm-page-select"), &selected, opts).Width(116).Label(tl("选择选集区间")).Changed() {
						if idx := slices.Index(opts, selected); idx >= 0 && idx+1 != d.page {
							a.xmLoadAlbumTracks(d, idx+1, true)
						}
					}
				}
			})
		}
	})
}

func xmPageRangeLabel(page, pageSize, trackTotal int, ascending bool) string {
	if !ascending && trackTotal > 0 {
		high := max(1, trackTotal-(page-1)*pageSize)
		low := max(1, trackTotal-page*pageSize+1)
		return fmt.Sprintf("%d-%d", high, low)
	}
	start := (page-1)*pageSize + 1
	end := page * pageSize
	if trackTotal > 0 && end > trackTotal {
		end = trackTotal
	}
	return fmt.Sprintf("%d-%d", start, end)
}

func (a *app) xmTrackRow(c *ui.Context, x *xmApp, d *xmDetailState, idx int, tr xm.Track, inset float32) {
	isCurrent := x.player.active && x.player.track.ID != "" && x.player.track.ID == tr.ID
	orderNo := tr.OrderNo
	if orderNo <= 0 {
		offset := (max(1, d.page)-1)*xmTrackPageSize + idx
		if !d.ascending && max(d.totalTracks, d.album.TrackCount) > 0 {
			orderNo = max(1, max(d.totalTracks, d.album.TrackCount)-offset)
		} else {
			orderNo = offset + 1
		}
	}

	ui.Box(c).Padding(1, inset+barGutter, 1, inset).Children(func() {
		b := ui.ButtonBase(c.Key("xm-tr:"+tr.ID)).Row().Height(44).Padding(0, 14).Gap(12).
			Radius(9).AlignItems(ui.Center).FocusRing(false).Label(rawStr(xmFirstNonEmpty(tr.Title, tr.ID)))
		switch {
		case isCurrent:
			b.Background(pal.accent.Alpha(onOff[float32](b.Hovered(), 0.19, 0.12)))
		case b.Hovered():
			b.Background(pal.hover)
		}
		b.Children(func() {
			if isCurrent {
				ui.Icon(c, onOff(x.player.paused, iconPause, iconPlay)).Size(12, 12).TextColor(pal.accent).Shrink(0)
			} else {
				ui.Text(c, fmt.Sprintf("%d", orderNo)).FontSize(12).FontFeatures("tnum").
					TextColor(pal.faint).Width(38).SingleLine()
			}
			rawText(c, xmFirstNonEmpty(tr.Title, tr.ID)).FontSize(13.5).
				FontWeight(onOff(isCurrent, 600, 400)).
				TextColor(onOff(isCurrent, pal.accent, pal.text)).
				SingleLine().Grow(1).Shrink(1).MinWidth(0)
			if isCurrent && x.player.loading {
				ui.Text(c, tl("加载中…")).FontSize(11).TextColor(pal.accent).SingleLine()
			}
			if tr.IsPaid && !tr.IsAuthorized {
				xmPaidBadge(c, "VIP")
			}
			if tr.DurationSec > 0 {
				ui.Text(c, rawStr(xmDurationClock(tr.DurationSec))).FontSize(12).FontFeatures("tnum").
					TextColor(onOff(isCurrent, pal.accent, pal.faint)).SingleLine()
			}
		})
		if b.Clicked() {
			if isCurrent {
				a.xmTogglePlay()
			} else {
				a.xmPlayFromDetail(d, idx, 0)
			}
		}
	})
}

func xmPaidBadge(c *ui.Context, label string) {
	ui.Row(c).Height(19).PaddingX(6).Gap(3).Radius(5).AlignItems(ui.Center).
		Background(ui.Hex("#e6a23c").Alpha(0.16)).Shrink(0).Children(func() {
		ui.Icon(c, fqIconLock).Size(10, 10).TextColor(ui.Hex("#e6a23c"))
		ui.Text(c, tl(label)).FontSize(10.5).FontWeight(700).TextColor(ui.Hex("#e6a23c")).SingleLine()
	})
}

func (a *app) xmPlayerBar(c *ui.Context, x *xmApp) {
	pl := &x.player
	pos := pl.position()
	dur := pl.duration()
	winW, _ := a.roomSize(c)
	compact := winW < 940

	ui.Column(c.Key("xm-player-bar-wrap")).ZIndex(40).Background(pal.raised).Children(func() {
		ui.Box(c).Height(1).Background(pal.cardBorder)
		ui.Row(c.Key("xm-player-bar")).Height(xmPlayerBarH).Padding(0, 18, 0, a.pageLeft()+16).Gap(onOff[float32](compact, 10, 16)).
			AlignItems(ui.Center).Children(func() {
			infoBtn := ui.ButtonBase(c.Key("xm-bar-album")).Row().Gap(11).Padding(6, 8).Radius(10).
				Width(onOff[float32](compact, 200, 268)).Shrink(1).MinWidth(140).
				AlignItems(ui.Center).FocusRing(false).
				Label(tl("打开正在播放的专辑")).Tooltip(tl("点击查看专辑详情"))
			if infoBtn.Hovered() {
				infoBtn.Background(pal.hover)
			}
			infoBtn.Children(func() {
				cov := ui.Box(c).Size(46, 46).Radius(9).Clip().Background(pal.well).Border(1, pal.cardBorder).Shrink(0)
				cov.Children(func() {
					a.xmCoverImage(c, x, xmFirstNonEmpty(pl.track.CoverURL, pl.album.CoverURL), pl.track.Title, thumbEdge)
				})
				ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						rawText(c, xmFirstNonEmpty(pl.track.Title, pl.album.Title, tl("准备播放…"))).
							FontSize(13.5).FontWeight(600).TextColor(pal.strong).SingleLine().Grow(1).Shrink(1).MinWidth(0)
						if pl.source.IsTrial {
							ui.Row(c).Height(17).PaddingX(5).Radius(4).AlignItems(ui.Center).Background(pal.accent.Alpha(0.16)).Shrink(0).Children(func() {
								ui.Text(c, tl("试听")).FontSize(10).FontWeight(700).TextColor(pal.accent).SingleLine()
							})
						} else if q := strings.TrimSpace(pl.source.Quality); q != "" && !compact {
							ui.Row(c).Height(17).PaddingX(5).Radius(4).AlignItems(ui.Center).Background(pal.hover).Shrink(0).Children(func() {
								rawText(c, q).FontSize(10).FontWeight(600).TextColor(pal.muted).SingleLine()
							})
						}
					})
					if pl.errMsg != "" {
						rawText(c, pl.errMsg).FontSize(11.5).TextColor(pal.accent).SingleLine()
					} else {
						sub := xmFirstNonEmpty(pl.album.Title, pl.track.AlbumTitle, pl.album.Author, pl.track.Author)
						if pl.loading {
							ui.Text(c, tl("正在解析音频…")).FontSize(11.5).TextColor(pal.muted).SingleLine()
						} else if sub != "" {
							rawText(c, sub).FontSize(11.5).TextColor(pal.muted).SingleLine()
						}
					}
				})
			})
			if infoBtn.Clicked() && pl.album.ID != "" {
				a.xmOpenAlbum(pl.album)
			}

			ui.Row(c.Key("xm-bar-transport")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				canPrev := pl.canStep(-1)
				prevBtn := iconButton(c.Key("xm-prev"), xmIconPrevTrack, 16, onOff(canPrev, pal.text, pal.faint), "上一集")
				prevBtn.Disabled(!canPrev)
				if canPrev && prevBtn.Clicked() {
					a.xmStepTrack(-1)
				}

				playLbl := onOff(pl.paused, "播放", "暂停")
				playBtn := ui.ButtonBase(c.Key("xm-play-toggle")).Size(38, 38).Radius(19).Center().
					FocusRing(false).Background(pal.accent).Label(tl(playLbl))
				if playBtn.Hovered() {
					playBtn.Opacity(0.9)
				}
				playBtn.Children(func() {
					ui.Icon(c, onOff(pl.paused, iconPlay, iconPause)).Size(15, 15).TextColor(white)
				})
				if playBtn.Clicked() {
					a.xmTogglePlay()
				}

				canNext := pl.canStep(1)
				nextBtn := iconButton(c.Key("xm-next"), xmIconNextTrack, 16, onOff(canNext, pal.text, pal.faint), "下一集")
				nextBtn.Disabled(!canNext)
				if canNext && nextBtn.Clicked() {
					a.xmStepTrack(1)
				}
			})

			ui.Row(c.Key("xm-bar-progress")).Grow(1).MinWidth(140).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, rawStr(fmtClock(pos))).FontSize(11.5).FontFeatures("tnum").TextColor(pal.muted).SingleLine().Shrink(0)
				maxSec := max(1.0, dur.Seconds())
				sec := min(maxSec, max(0.0, pos.Seconds()))
				if ui.Slider(c.Key("xm-seek"), &sec, 0, maxSec).Step(1).Grow(1).MinWidth(70).
					Disabled(dur <= 0).Label(tl("播放进度")).Changed() {
					a.xmSeek(time.Duration(sec * float64(time.Second)))
				}
				ui.Text(c, rawStr(fmtClock(dur))).FontSize(11.5).FontFeatures("tnum").TextColor(pal.faint).SingleLine().Shrink(0)
			})

			curSpeed := a.speedOf(modeXimalaya)
			speedVals := slices.Clone(xmSpeedPresets)
			hasExact := false
			for _, sv := range speedVals {
				if math.Abs(sv-curSpeed) < 0.005 {
					curSpeed = sv
					hasExact = true
					break
				}
			}
			if !hasExact {
				speedVals = append(speedVals, curSpeed)
				slices.Sort(speedVals)
			}
			speedOpts := make([]string, len(speedVals))
			selectedSpeed := xmFormatSpeed(curSpeed)
			for i, sv := range speedVals {
				speedOpts[i] = xmFormatSpeed(sv)
			}
			if trSelect(c.Key("xm-speed"), &selectedSpeed, speedOpts).Width(78).Label(tl("播放倍速")).Changed() {
				if idx := slices.Index(speedOpts, selectedSpeed); idx >= 0 {
					a.xmSetSpeed(speedVals[idx])
				}
			}

			if fqActionPill(c, "xm-btn-manuscript", xmIconManuscript, "文稿", x.manuscriptOpen).Clicked() {
				a.xmToggleManuscript()
			}
			if fqActionPill(c, "xm-btn-comments", iconChat, "评论", x.commentsOpen).Clicked() {
				a.xmToggleComments()
			}

			if !compact {
				silent := a.muted || a.volume <= 0.001
				if iconButton(c.Key("xm-mute"), onOff(silent, iconMuted, iconVolume), 16, pal.muted, onOff(silent, "取消静音", "静音")).Clicked() {
					if silent {
						v := a.volume
						if v <= 0.01 {
							v = 0.7
						}
						a.setVolume(v, false)
					} else {
						a.setVolume(a.volume, true)
					}
				}
				vol := a.loudness()
				if ui.Slider(c.Key("xm-vol"), &vol, 0, a.maxVolume()).Step(0.02).Width(76).Label(tl("音量")).Changed() {
					a.setVolume(vol, vol <= 0.001)
				}
			}
		})
	})
}

func (a *app) xmSideDrawer(c *ui.Context, x *xmApp) {
	winW, _ := a.roomSize(c)
	bottomOffset := float32(0)
	if x.player.active {
		bottomOffset = xmPlayerBarH
	}
	drawerW := min(float32(420), max(300, winW-a.pageLeft()-24))

	ui.Box(c.Key("xm-drawer-backdrop")).Absolute().Top(topBarHeight).Left(0).Right(0).Bottom(bottomOffset).ZIndex(48).
		Background(ui.RGBA(0, 0, 0, 0.22)).
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown {
				x.manuscriptOpen = false
				x.commentsOpen = false
				return true
			}
			return false
		})

	ui.Column(c.Key("xm-side-drawer")).Absolute().Top(topBarHeight+8).Right(14).Bottom(bottomOffset+10).Width(drawerW).
		Radius(16).Clip().Background(pal.popover).Border(1, pal.popoverBd).
		Shadow(0, 20, 48, -12, pal.cardShadow).ZIndex(50).Children(func() {
		if x.manuscriptOpen {
			a.xmManuscriptPanel(c, x)
			return
		}
		a.xmCommentsPanel(c, x)
	})
}

func (a *app) xmManuscriptPanel(c *ui.Context, x *xmApp) {
	m := &x.manuscript
	ui.Row(c.Key("xm-ms-head")).Height(46).Padding(0, 12, 0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, xmIconManuscript).Size(15, 15).TextColor(pal.accent)
		ui.Text(c, tl("声音文稿")).FontSize(14.5).FontWeight(700).TextColor(pal.strong).Grow(1).SingleLine()
		if iconButton(c.Key("xm-ms-close"), iconClose, 15, pal.muted, "关闭文稿").Clicked() {
			x.manuscriptOpen = false
		}
	})
	ui.Box(c).Height(1).Background(pal.hairline)
	ui.Scroll(c.Key("xm-ms-scroll:"+m.trackID)).Grow(1).MinHeight(0).TrackScroll(&m.scroll).
		Padding(14, 18, 22, 18).Gap(10).Children(func() {
		switch {
		case m.loading:
			ui.Text(c, tl("正在加载文稿…")).FontSize(13).TextColor(pal.faint)
		case m.err != "":
			a.fqErrorBanner(c, "xm-ms", m.err, func() { a.xmLoadManuscript(x.player.track.ID, true) })
		case m.loaded && m.text == "":
			ui.Text(c, tl("本集暂无文稿")).FontSize(13).TextColor(pal.faint)
		default:
			rawText(c, m.text).FontSize(14).LineHeight(1.68).TextColor(pal.text)
		}
	})
}

func (a *app) xmCommentsPanel(c *ui.Context, x *xmApp) {
	cm := &x.comments
	ui.Row(c.Key("xm-cm-head")).Height(46).Padding(0, 12, 0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconChat).Size(15, 15).TextColor(pal.accent)
		ui.Text(c, tl("声音评论")).FontSize(14.5).FontWeight(700).TextColor(pal.strong).Grow(1).SingleLine()
		if iconButton(c.Key("xm-cm-close"), iconClose, 15, pal.muted, "关闭评论").Clicked() {
			x.commentsOpen = false
		}
	})
	ui.Box(c).Height(1).Background(pal.hairline)
	total := len(cm.items) + 1
	cm.list.KeepOffset = true
	cm.list.Key = func(row int) any {
		if row == len(cm.items) {
			return "xm-cm-foot"
		}
		return fmt.Sprintf("cm:%d:%s", row, cm.items[row].ID)
	}
	more := func() { a.xmLoadComments(cm.trackID, false) }
	loadOnListEnd(&cm.list, len(cm.items) > 0 && cm.hasMore && !cm.loading && cm.err == "", more)
	ui.List(c.Key("xm-cm-list:"+cm.trackID), &cm.list, total, func(row int) {
		if row == len(cm.items) {
			a.fqListFooter(c, "xm-cm", cm.loading, cm.loaded, len(cm.items), cm.hasMore, cm.err, "暂无评论", more, more)
			return
		}
		item := cm.items[row]
		ui.Column(c).Padding(10, 16, 0, 16).Gap(6).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				a.xmAvatar(c, x, item.AvatarURL, item.User, 26)
				rawText(c, xmFirstNonEmpty(item.User, tl("听友"))).FontSize(12.5).FontWeight(600).
					TextColor(pal.muted).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				if item.Likes > 0 {
					ui.Text(c, tl(count(int(item.Likes)))).FontSize(11.5).TextColor(pal.faint).SingleLine()
				}
			})
			rawText(c, item.Content).FontSize(13.5).LineHeight(1.5).TextColor(pal.text)
			if item.CreatedAt > 0 {
				ts := time.Unix(item.CreatedAt, 0)
				if item.CreatedAt >= 1e12 {
					ts = time.UnixMilli(item.CreatedAt)
				}
				ui.Text(c, tl(ago(ts, time.Now()))).FontSize(11).TextColor(pal.faint).SingleLine()
			}
			ui.Box(c).Height(1).Margin(4, 0, 0, 0).Background(pal.hairline)
		})
	}).Grow(1)
}

func (a *app) xmAlbumGrid(c *ui.Context, x *xmApp, key string, l *xmAlbumList, emptyText string, onMore, onRetry func()) {
	winW := a.xmListW(c)
	inset := xmPageInset(winW)
	cols := xmAlbumCols(winW, inset)
	nRows := 0
	if len(l.items) > 0 {
		nRows = (len(l.items) + cols - 1) / cols
	}
	total := nRows + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nRows {
			return "foot:" + key
		}
		return fmt.Sprintf("ag:%s:%d:%d", key, cols, row)
	}
	ui.List(c.Key("xm-grid:"+key), &l.list, total, func(row int) {
		if row == nRows {
			a.fqListFooter(c, "xm-"+key, l.loading, l.loaded, len(l.items), l.hasMore, l.err, emptyText, onMore, onRetry)
			return
		}
		start := row * cols
		ui.Row(c).Padding(4, inset+barGutter, 20, inset).Gap(xmCardGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(l.items) {
					al := l.items[idx]
					a.xmAlbumCard(c.Key(fmt.Sprintf("%d:%s", idx, al.ID)), x, al, 0).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1)
}

func (a *app) xmAlbumCard(c *ui.Context, x *xmApp, al xm.Album, rankNum int) ui.Element {
	btn := ui.ButtonBase(c).Column().AlignItems(ui.Stretch).Justify(ui.Start).
		Gap(7).FocusRing(false).Label(rawStr(xmFirstNonEmpty(al.Title, al.ID)))
	hovered := btn.Hovered()
	btn.Children(func() {
		cover := ui.Box(c).AspectRatio(1.0).Radius(12).Clip().Background(pal.well).
			Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder)).
			AnimatePose(ui.Pose{Y: onOff(hovered, float32(-2), 0)}, ui.Snappy)
		if hovered {
			cover.Shadow(0, 10, 24, -8, pal.cardShadow)
		}
		cover.Children(func() {
			a.xmCoverImage(c, x, al.CoverURL, al.Title, coverEdge)
			if rankNum > 0 {
				rankBg := ui.RGBA(15, 20, 30, 0.78)
				switch rankNum {
				case 1:
					rankBg = pal.accent
				case 2:
					rankBg = ui.Hex("#ff8c42")
				case 3:
					rankBg = ui.Hex("#e6a23c")
				}
				ui.Row(c).Absolute().Top(8).Left(8).Height(22).PaddingX(8).Radius(7).
					AlignItems(ui.Center).Background(rankBg).Children(func() {
					ui.Text(c, fmt.Sprintf("#%d", rankNum)).FontSize(11.5).FontWeight(700).TextColor(white).SingleLine()
				})
			}
			if al.IsVIP || al.IsPaid {
				ui.Row(c).Absolute().Top(8).Right(8).Height(20).PaddingX(6).Radius(6).
					AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.68)).Children(func() {
					ui.Text(c, tl(onOff(al.IsVIP, "VIP", "付费"))).FontSize(10).FontWeight(700).TextColor(ui.Hex("#ffd166")).SingleLine()
				})
			}
			if al.PlayCount > 0 || al.TrackCount > 0 {
				ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(22, 8, 6, 8).Gap(6).AlignItems(ui.Center).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.80), 180).Children(func() {
					if al.PlayCount > 0 {
						ui.Text(c, tl(count(int(al.PlayCount)))).FontSize(10.5).FontWeight(600).TextColor(white).SingleLine()
					}
					ui.Spacer(c)
					if al.TrackCount > 0 {
						ui.Text(c, tl(fmt.Sprintf("%d 集", al.TrackCount))).FontSize(10.5).TextColor(white.Alpha(0.88)).SingleLine()
					}
				})
			}
		})
		ui.Column(c).Gap(2).Children(func() {
			rawText(c, xmFirstNonEmpty(al.Title, al.ID)).FontSize(13.5).FontWeight(600).LineHeight(1.32).
				TextColor(onOff(hovered, pal.accent, pal.text)).MaxLines(2)
			meta := xmFirstNonEmpty(al.Author, al.Category)
			if meta != "" {
				rawText(c, meta).FontSize(11.5).TextColor(pal.muted).SingleLine()
			}
		})
	})
	if btn.Clicked() {
		a.xmOpenAlbum(al)
	}
	return btn
}

func (a *app) xmCoverImage(c *ui.Context, x *xmApp, coverURL, title string, maxEdge int) {
	if x != nil && x.img != nil && strings.TrimSpace(coverURL) != "" {
		if bmp := x.img.getSized(xm.NormalizeImageURL(coverURL), maxEdge); bmp != nil {
			ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
			return
		}
	}
	ui.Column(c).Fill().Center().Gap(4).Padding(8).Children(func() {
		ui.Icon(c, xmIconHeadphones).Size(22, 22).TextColor(pal.faint)
		if t := strings.TrimSpace(title); t != "" {
			rawText(c, t).FontSize(10.5).TextColor(pal.faint).TextAlign(ui.Center).MaxLines(2)
		}
	})
}

func (a *app) xmAvatar(c *ui.Context, x *xmApp, avatarURL, name string, size float32) {
	ui.Box(c).Size(size, size).Radius(size / 2).Clip().Center().Background(pal.accent.Alpha(0.16)).Shrink(0).Children(func() {
		if x != nil && x.img != nil && strings.TrimSpace(avatarURL) != "" {
			if bmp := x.img.getSized(xm.NormalizeImageURL(avatarURL), int(size*2)); bmp != nil {
				ui.Image(c, bmp).Fill().Fit(ui.Cover)
				return
			}
		}
		initial := "喜"
		if r, _ := utf8.DecodeRuneInString(strings.TrimSpace(name)); r != utf8.RuneError && r != 0 {
			initial = string(r)
		}
		rawText(c, initial).FontSize(size * 0.48).FontWeight(700).TextColor(pal.accent)
	})
}
