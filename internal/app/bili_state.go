package app

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hub"
)

// biliRootKind selects which top-level MyBili tab is active in the dock.
type biliRootKind uint8

const (
	biliRootHome biliRootKind = iota
	biliRootDynamic
	biliRootPopular
	biliRootRank
	biliRootPGC
	biliRootLive
	biliRootLiveFollowing
	biliRootMine
)

func (r biliRootKind) title() string {
	switch r {
	case biliRootDynamic:
		return "动态"
	case biliRootPopular:
		return "热门"
	case biliRootRank:
		return "排行榜"
	case biliRootPGC:
		return "番剧"
	case biliRootLive:
		return "直播"
	case biliRootLiveFollowing:
		return "关注直播"
	case biliRootMine:
		return "我的"
	default:
		return "首页"
	}
}

// biliPageKind discriminates pushed sub-pages over a MyBili root.
type biliPageKind uint8

const (
	biliPageSearch biliPageKind = iota
	biliPagePlayer
	biliPageSpace
	biliPageDynamic
	biliPageLive
)

const (
	biliRequestTimeout = 20 * time.Second
	biliSuggestDelay   = 300 * time.Millisecond
)

// biliVideoList holds a paginated, BVID-deduplicated slice of Bilibili videos.
type biliVideoList struct {
	items   []bili.Video
	seen    map[string]bool
	page    int // next 1-based cursor / fresh_idx to request
	hasMore bool
	loaded  bool
	loading bool
	err     string
	list    ui.ListState
	gen     int

	framed       bool                        // cards in bordered boxes, stats in pills (动态)
	allowDislike bool                        // show ⋯ dislike / block menu on cards (首页 / 热门)
	side         float32                     // the width a panel beside the grid takes from it
	onOpen       func(idx int, v bili.Video) // optional custom card opener (e.g. fav folder playlist)
	isSelected   func(v bili.Video) bool     // non-nil when batch selection mode is active
}

func newBiliVideoList() *biliVideoList {
	return &biliVideoList{seen: map[string]bool{}, page: 1, hasMore: true}
}

func (l *biliVideoList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[string]bool{}
	l.page = 1
	l.hasMore = true
	l.loaded = false
	l.loading = false
	l.err = ""
	l.list = ui.ListState{}
}

func (l *biliVideoList) appendUnique(items []bili.Video) int {
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	added := 0
	for _, v := range items {
		key := v.BVID
		if key == "" && v.AID > 0 {
			key = fmt.Sprintf("aid:%d", v.AID)
		}
		if key != "" {
			if l.seen[key] {
				continue
			}
			l.seen[key] = true
		}
		l.items = append(l.items, v)
		added++
	}
	return added
}

func (l *biliVideoList) removeByAIDs(aids map[int64]bool) int {
	if l == nil || len(aids) == 0 {
		return 0
	}
	kept := l.items[:0]
	removed := 0
	for _, v := range l.items {
		if v.AID > 0 && aids[v.AID] {
			if v.BVID != "" {
				delete(l.seen, v.BVID)
			}
			delete(l.seen, fmt.Sprintf("aid:%d", v.AID))
			removed++
			continue
		}
		kept = append(kept, v)
	}
	l.items = kept
	return removed
}

type biliUserList struct {
	items   []bili.SearchUser
	seen    map[int64]bool
	page    int
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	list    ui.ListState
}

func newBiliUserList() *biliUserList {
	return &biliUserList{seen: map[int64]bool{}, page: 1, hasMore: true}
}

func (l *biliUserList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[int64]bool{}
	l.page = 1
	l.hasMore = true
	l.loaded = false
	l.loading = false
	l.err = ""
	l.list = ui.ListState{}
}

func (l *biliUserList) appendUnique(items []bili.SearchUser) {
	if l.seen == nil {
		l.seen = map[int64]bool{}
	}
	for _, u := range items {
		if u.MID > 0 {
			if l.seen[u.MID] {
				continue
			}
			l.seen[u.MID] = true
		}
		l.items = append(l.items, u)
	}
}

// biliPage is one pushed sub-page in MyBili (search, video/PGC player, UP space, live room).
type biliPage struct {
	kind        biliPageKind
	title       string
	query       string
	searchTab   int
	searchOrder bili.SearchOrder
	results     *biliVideoList
	pgcResults  *biliPGCList
	liveResults *biliLiveList
	userResults *biliUserList
	video       bili.Video
	space       *biliSpaceState
	post        *biliPostState
	live        bili.LiveRoom
}

// Keep the cursor and unfiltered cards in Mine. The search grid only needs
// to scan newly appended pages until the query or history generation changes.
type biliHistorySearch struct {
	query, applied string
	gen, scanned   int
	view           biliHistoryState
	nextPage       time.Time
}

func (s *biliHistorySearch) filter(h *biliHistoryState, now time.Time) {
	reset := s.applied != s.query || s.gen != h.gen
	if reset {
		s.applied, s.gen, s.scanned = s.query, h.gen, 0
		s.view = biliHistoryState{}
	}
	if reset || s.scanned < len(h.items) || s.view.cursor != h.cursor {
		words := strings.Fields(strings.ToLower(s.query))
		for _, it := range h.items[s.scanned:] {
			if matchesHistory(words, it.Video.Title, it.Video.Owner.Name) {
				s.view.items = append(s.view.items, it)
			}
		}
		s.scanned, s.view.cursor = len(h.items), h.cursor
		s.nextPage = now.Add(400 * time.Millisecond)
	}
	s.view.loaded, s.view.loading, s.view.hasMore, s.view.err = h.loaded, h.loading, h.hasMore, h.err
}

// biliApp holds lazily initialized MyBili state, caches, and services.
type biliApp struct {
	svc bili.Service
	cfg bili.Config
	img *images

	preview *biliPreview
	sponsor *bili.SponsorClient // 空降助手's, made when first asked (#278)

	root  biliRootKind
	stack []*biliPage

	// Original Bilibili homepage: active partition (0 = 推荐, >0 = v2 tid)
	// and per-partition video lists.
	partitionID      int
	homeLists        map[int]*biliVideoList
	homeBatch        int // monotonic fresh_idx across "换一换" clicks for 推荐
	channelsExpanded bool

	// Personalized feed source & dislike/block filter (#429, #428)
	prefsLoaded bool
	recSrc      string
	filter      *biliDislikeFilter
	filterOpen  bool
	cardMenuKey string

	// Multi-P / collection / PGC download picker state (#349)
	dlPickerOpen     bool
	dlPickerSource   biliDownloadSourceKind
	dlPickerSelected map[string]bool

	// Dynamic feed (followed uploaders)
	dynamic *biliDynamicState

	// Popular feed
	popular *biliVideoList

	// Partition ranking lists (rid -> list)
	rankRID   int
	rankLists map[int]*biliVideoList

	// Bangumi / PGC index (season_type -> list), or biliPGCMine: 我的追番,
	// its 追番 or 追剧 (pgcFollowList) list showing (#301)
	pgcType       int
	pgcLists      map[int]*biliPGCList
	pgcFollowList int
	pgcFollows    map[int]*biliPGCList

	// Live lobby & active live room controller
	liveLobby     *biliLiveList
	liveFollowing *biliLiveList
	live          *biliLivePlayer

	// Personal library (history / favorites / watch later)
	mine          *biliMineState
	historySearch biliHistorySearch

	// Search & suggest & hot words
	searchBox     ui.Handle
	revealSearch  bool
	searchFieldEl ui.Element
	sugs          []string
	sugFor        string
	suggestDelay  time.Duration
	hot           []bili.HotWord
	hotLoaded     bool
	hotLoading    bool
	hotFailed     bool // waits for a root re-click, not the next frame

	// Active 16:9 video / PGC player controller in the main window, plus
	// independent video player windows opened in multi-window mode (#541).
	player    *biliPlayer
	windows   []*biliWindow
	nextWinID uint64
	focusSeq  uint64

	// Authentication & QR login state
	authChecked    bool
	acctGen        int
	signedIn       bool
	account        bili.Account
	loginOpen      bool
	accountOpen    bool
	qrLoading      bool
	qrKey          string
	qrURL          string
	qrBmp          *ui.Bitmap
	qrStatus       bili.QRStatus
	qrMsg          string
	qrErr          string
	qrGen          int
	qrCancel       context.CancelFunc
	qrPollInterval time.Duration
	logoutBusy     bool
}

func newBiliApp(cfg bili.Config) *biliApp {
	pop := newBiliVideoList()
	pop.allowDislike = true
	return &biliApp{
		cfg:           cfg,
		root:          biliRootHome,
		homeLists:     map[int]*biliVideoList{},
		dynamic:       &biliDynamicState{seen: map[string]bool{}, hasMore: true},
		popular:       pop,
		rankLists:     map[int]*biliVideoList{},
		pgcType:       1,
		pgcLists:      map[int]*biliPGCList{},
		pgcFollowList: bili.PGCFollowAnime,
		liveLobby:     newBiliLiveList(),
		liveFollowing: newBiliLiveList(),
		mine:          newBiliMineState(),
		suggestDelay:  biliSuggestDelay,
	}
}

func (b *biliApp) initImages(a *app) {
	if b == nil || b.svc == nil {
		return
	}
	svc := b.svc
	im := newImages(func(u string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		defer cancel()
		return svc.FetchImage(ctx, u)
	}, a.post)
	if a.cacheDir != "" {
		im.cacheDir = filepath.Join(a.cacheDir, "bili-covers")
	}
	im.releasePixels = a.win != nil
	im.keep, im.budget = biliPictureKeep, biliPictureBudget
	b.img = im
}

// MyBili keeps more pictures than the other modes' default (keepPictures,
// pictureBudget): its 首页 shows some 30 covers of 672x378, about 1 MB each,
// which beyond the default would all go while a video's page shows, to be
// decoded again, one after another, on the way back (#349). 40 MiB / 80 items
// holds the full home grid plus a watch page's avatars and recommendations
// without retaining 80 MiB of off-screen GPU textures.
const (
	biliPictureKeep   = 80
	biliPictureBudget = 40 << 20
)

func (b *biliApp) top() *biliPage {
	if b == nil || len(b.stack) == 0 {
		return nil
	}
	return b.stack[len(b.stack)-1]
}

func (b *biliApp) homeList(tid int) *biliVideoList {
	l := b.homeLists[tid]
	if l == nil {
		l = newBiliVideoList()
		l.allowDislike = true
		b.homeLists[tid] = l
	}
	return l
}

func (b *biliApp) rankList(rid int) *biliVideoList {
	l := b.rankLists[rid]
	if l == nil {
		l = newBiliVideoList()
		l.hasMore = false
		b.rankLists[rid] = l
	}
	return l
}

func (a *app) biliEnsureActiveLoaded() {
	if a.mode != modeBili {
		return
	}
	b := a.ensureBili()
	if b == nil || b.svc == nil {
		return
	}
	if !b.authChecked {
		a.biliCheckAuth()
	}
	a.biliLoadHotSearch()
	if top := b.top(); top != nil {
		if top.kind == biliPagePlayer {
			a.biliEnsurePlayerResumed()
		}
		return
	}
	switch b.root {
	case biliRootHome:
		l := b.homeList(b.partitionID)
		if !l.loaded && !l.loading && l.err == "" {
			a.biliLoadHome(b.partitionID, false)
		}
	case biliRootDynamic:
		if b.signedIn && b.dynamic != nil && !b.dynamic.loaded && !b.dynamic.loading && b.dynamic.err == "" {
			a.biliLoadDynamic(false)
		}
	case biliRootPopular:
		if !b.popular.loaded && !b.popular.loading && b.popular.err == "" {
			a.biliLoadPopular(false)
		}
	case biliRootRank:
		l := b.rankList(b.rankRID)
		if !l.loaded && !l.loading && l.err == "" {
			a.biliLoadRank(b.rankRID)
		}
	case biliRootPGC:
		if l := b.pgcActiveList(); !l.loaded && !l.loading && l.err == "" {
			a.biliLoadPGCActive(false)
		}
	case biliRootLive, biliRootLiveFollowing:
		if l := b.activeLiveList(); !l.loaded && !l.loading && l.err == "" {
			a.biliLoadLiveLobby(false)
		}
	case biliRootMine:
		a.biliEnsureMineLoaded()
	}
}

func (a *app) biliSelectRoot(root biliRootKind) {
	b := a.ensureBili()
	if b == nil {
		return
	}
	if len(b.stack) > 0 {
		a.biliStopPlayer()
		a.biliStopLive()
		b.stack = nil
	}
	if b.root == root {
		a.biliRefreshRoot(b) // re-clicking the active root fetches a fresh batch
		return
	}
	if b.root == biliRootMine && b.mine != nil {
		b.mine.resetFavBatch()
	}
	b.root = root
	if root == biliRootLiveFollowing {
		b.liveFollowing.reset()
	}
	a.biliEnsureActiveLoaded()
}

// biliRefreshRoot fetches the root tab showing anew, as re-clicking it does.
func (a *app) biliRefreshRoot(b *biliApp) {
	if b.hotFailed {
		b.hotFailed = false
		a.biliLoadHotSearch()
	}
	switch b.root {
	case biliRootHome:
		a.biliRefreshHome(b.partitionID)
	case biliRootDynamic:
		a.biliLoadDynamic(true)
	case biliRootPopular:
		a.biliLoadPopular(true)
	case biliRootRank:
		a.biliLoadRank(b.rankRID)
	case biliRootPGC:
		a.biliLoadPGCActive(true)
	case biliRootLive, biliRootLiveFollowing:
		a.biliLoadLiveLobby(true)
	case biliRootMine:
		if b.mine != nil {
			b.mine.resetAll()
			a.biliEnsureMineLoaded()
		}
	}
}

// biliRefreshKey is F5 (#351): the root tab or the search results showing
// load anew. A video or a live room is not reloaded under the viewer.
func (a *app) biliRefreshKey() {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	switch top := b.top(); {
	case top == nil:
		a.biliRefreshRoot(b)
	case top.kind == biliPageSearch:
		a.biliLoadActiveSearchTab(top, true)
	case top.kind == biliPageDynamic:
		a.biliLoadComments(top.post.panel.comments, true)
	case top.kind == biliPageSpace && top.space != nil:
		if top.space.showPosts {
			top.space.posts.resetFeed()
			a.biliLoadPosts(top.space.posts)
		} else {
			a.biliLoadSpaceVideos(top.space, true)
		}
	}
}

// biliOpenMineTab navigates directly to a specific personal library tab
// (history, favorites, or watch later) from the Bilibili Web top header.
func (a *app) biliOpenMineTab(tab int) {
	b := a.ensureBili()
	if b == nil {
		return
	}
	if b.mine == nil {
		b.mine = newBiliMineState()
	}
	sameTab := len(b.stack) == 0 && b.root == biliRootMine && b.mine.tab == tab
	if len(b.stack) > 0 {
		a.biliStopPlayer()
		a.biliStopLive()
		b.stack = nil
	}
	b.root = biliRootMine
	if b.mine.tab != tab {
		b.mine.resetFavBatch()
	}
	b.mine.tab = tab
	if sameTab {
		switch tab {
		case biliMineTabHistory:
			a.biliLoadHistory(true)
		case biliMineTabFavorites:
			b.mine.foldersLoaded = false
			if b.mine.activeFolderID > 0 {
				a.biliLoadFavFolderVideos(b.mine.activeFolderID, true)
			} else {
				a.biliLoadMineFolders()
			}
		case biliMineTabWatchLater:
			a.biliLoadWatchLater()
		}
		return
	}
	a.biliEnsureMineLoaded()
}

func (a *app) biliSelectPartition(tid int) {
	b := a.ensureBili()
	if b == nil {
		return
	}
	if b.partitionID == tid {
		a.biliRefreshHome(tid)
		return
	}
	b.partitionID = tid
	l := b.homeList(tid)
	if !l.loaded && !l.loading {
		a.biliLoadHome(tid, false)
	}
}

// biliRefreshHome implements Bilibili's iconic "换一换" action: replaces the
// current grid with a brand-new batch while advancing the upstream cursor so
// recommendations keep rotating without repeating the previous screen.
func (a *app) biliRefreshHome(tid int) {
	b := a.ensureBili()
	if b == nil || b.svc == nil {
		return
	}
	l := b.homeList(tid)
	nextPage := l.page
	if tid == 0 {
		b.homeBatch++
		nextPage = b.homeBatch
	} else if nextPage <= 1 && l.loaded {
		nextPage = 2
	}
	l.reset()
	l.page = max(1, nextPage)
	a.biliLoadHome(tid, false)
}

func (a *app) biliLoadHome(tid int, reset bool) {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	a.biliEnsurePrefsLoaded(b)
	l := b.homeList(tid)
	if reset {
		l.reset()
	}
	if l.loading {
		return
	}
	if !reset && l.loaded && !l.hasMore {
		return
	}
	l.loading = true
	l.err = ""
	gen := l.gen
	reqPage := max(1, l.page)
	svc := b.svc
	recSrc := a.biliRecSource(b)
	filterSnap := b.filter.cloneSnapshot()
	alreadyHave := len(l.items)
	existingSeen := make(map[string]bool, len(l.seen))
	for k, v := range l.seen {
		existingSeen[k] = v
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		var (
			items    []bili.Video
			hasMore  bool
			err      error
			nextPage = reqPage
		)
		const maxAutoPages = 3
		for tries := 0; tries < maxAutoPages; tries++ {
			var (
				raw      []bili.Video
				pageMore bool
				pageErr  error
			)
			if tid == 0 {
				pull := alreadyHave == 0 && tries == 0
				if recSrc == biliRecSourceApp {
					raw, pageErr = svc.AppRecommend(ctx, nextPage, pull)
					if pageErr != nil || len(raw) == 0 {
						webRaw, webErr := svc.Recommend(ctx, nextPage)
						if webErr == nil && len(webRaw) > 0 {
							raw, pageErr = webRaw, nil
						} else if pageErr == nil {
							raw, pageErr = webRaw, webErr
						}
					}
				} else {
					raw, pageErr = svc.Recommend(ctx, nextPage)
				}
				pageMore = len(raw) > 0
			} else {
				raw, pageMore, pageErr = svc.RegionFeed(ctx, tid, nextPage)
			}
			if pageErr != nil {
				if len(items) == 0 {
					err = pageErr
				}
				break
			}
			nextPage++
			hasMore = pageMore
			if len(raw) == 0 {
				break
			}
			kept, removed := filterSnap.filterItems(raw)
			for _, v := range kept {
				if v.BVID != "" {
					if existingSeen[v.BVID] {
						continue
					}
					existingSeen[v.BVID] = true
				}
				items = append(items, v)
			}
			if !hasMore || removed == 0 || alreadyHave+len(items) >= biliSparseMinCards {
				break
			}
		}
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			if b.filter != nil {
				items, _ = b.filter.filterItems(items)
			}
			l.appendUnique(items)
			l.page = nextPage
			if tid == 0 && b.homeBatch < nextPage-1 {
				b.homeBatch = nextPage - 1
			}
			l.hasMore = hasMore
		})
	}()
}

func (a *app) biliLoadPopular(reset bool) {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	a.biliEnsurePrefsLoaded(b)
	l := b.popular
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
	svc := b.svc
	filterSnap := b.filter.cloneSnapshot()
	alreadyHave := len(l.items)
	existingSeen := make(map[string]bool, len(l.seen))
	for k, v := range l.seen {
		existingSeen[k] = v
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		var (
			items    []bili.Video
			hasMore  bool
			err      error
			nextPage = reqPage
		)
		const maxAutoPages = 3
		for tries := 0; tries < maxAutoPages; tries++ {
			raw, pageMore, pageErr := svc.Popular(ctx, nextPage)
			if pageErr != nil {
				if len(items) == 0 {
					err = pageErr
				}
				break
			}
			nextPage++
			hasMore = pageMore
			if len(raw) == 0 {
				break
			}
			kept, removed := filterSnap.filterItems(raw)
			for _, v := range kept {
				if v.BVID != "" {
					if existingSeen[v.BVID] {
						continue
					}
					existingSeen[v.BVID] = true
				}
				items = append(items, v)
			}
			if !hasMore || removed == 0 || alreadyHave+len(items) >= biliSparseMinCards {
				break
			}
		}
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			if b.filter != nil {
				items, _ = b.filter.filterItems(items)
			}
			l.appendUnique(items)
			l.page = nextPage
			l.hasMore = hasMore
		})
	}()
}

func (a *app) biliSelectRank(rid int) {
	b := a.ensureBili()
	if b == nil {
		return
	}
	b.rankRID = rid
	l := b.rankList(rid)
	if !l.loaded && !l.loading {
		a.biliLoadRank(rid)
	}
}

func (a *app) biliLoadRank(rid int) {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	l := b.rankList(rid)
	if l.loading {
		return
	}
	l.reset()
	l.hasMore = false
	l.loading = true
	gen := l.gen
	svc := b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, err := svc.Ranking(ctx, rid)
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			l.appendUnique(items)
			l.hasMore = false
		})
	}()
}

func (a *app) biliLoadHotSearch() {
	b := a.bili
	if b == nil || b.svc == nil || b.hotLoaded || b.hotLoading || b.hotFailed {
		return
	}
	b.hotLoading = true
	svc := b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		words, err := svc.HotSearch(ctx)
		cancel()
		a.post(func() {
			if a.bili != b {
				return
			}
			b.hotLoading = false
			b.hotFailed = err != nil
			if err == nil {
				b.hot = words
				b.hotLoaded = true
			}
		})
	}()
}

func (a *app) biliSuggest() {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	a.scheduleSuggestions(b.suggestDelay, biliRequestTimeout, b.svc.Suggest, func(q string, words []string) {
		if a.bili == b {
			b.sugs, b.sugFor = words, q
		}
	})
}

var (
	biliSSPattern    = regexp.MustCompile(`(?i)\bss(\d+)\b`)
	biliEPPattern    = regexp.MustCompile(`(?i)\bep(\d+)\b`)
	biliLivePattern  = regexp.MustCompile(`(?i)live\.bilibili\.com/(?:h5/)?(\d+)`)
	biliSpacePattern = regexp.MustCompile(`(?i)space\.bilibili\.com/(\d+)`)
)

// biliOpenLink opens in the app what raw names on Bilibili that the app
// shows: a video, an uploader's space, a live room, a series episode or
// season, as a link or as typed into search. It reports whether it did; a
// link to anywhere else, Bilibili's other pages included, it leaves alone.
func (a *app) biliOpenLink(raw string) bool {
	q := strings.TrimSpace(raw)
	if u, err := url.Parse(q); err == nil && u.Host != "" {
		h := strings.ToLower(u.Host)
		if h != "bilibili.com" && !strings.HasSuffix(h, ".bilibili.com") {
			return false
		}
	}
	id := func(m []string) int64 {
		if len(m) != 2 {
			return 0
		}
		n, _ := strconv.ParseInt(m[1], 10, 64)
		return n
	}
	if u, err := url.Parse(q); err == nil && strings.EqualFold(u.Host, "search.bilibili.com") && u.Query().Get("keyword") != "" {
		a.biliSearchWord(u.Query().Get("keyword"))
	} else if bvid := bili.ExtractBVID(q); bvid != "" {
		a.biliOpenVideo(bili.Video{BVID: bvid, Title: bvid})
	} else if rid := id(biliLivePattern.FindStringSubmatch(q)); rid > 0 {
		a.biliOpenLive(bili.LiveRoom{RoomID: rid, Title: fmt.Sprintf("直播间 %d", rid)})
	} else if mid := id(biliSpacePattern.FindStringSubmatch(q)); mid > 0 {
		a.biliOpenSpace(mid, "", "")
	} else if eid := id(biliEPPattern.FindStringSubmatch(q)); eid > 0 {
		a.biliOpenPGC(0, eid, fmt.Sprintf("番剧 ep%d", eid), "")
	} else if sid := id(biliSSPattern.FindStringSubmatch(q)); sid > 0 {
		a.biliOpenPGC(sid, 0, fmt.Sprintf("番剧 ss%d", sid), "")
	} else {
		return false
	}
	return true
}

// biliFollowLink takes a link clicked or pasted in the app where it points:
// into the app for what biliOpenLink shows, a b23.tv short link read
// through to where it leads first, and anywhere else to the browser.
func (a *app) biliFollowLink(raw string) {
	if a.biliOpenLink(raw) {
		return
	}
	b := a.ensureBili()
	if !bili.IsShortLink(raw) || b == nil || b.svc == nil {
		a.openInBrowser(raw)
		return
	}
	svc := b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		to, err := svc.ResolveShortLink(ctx, raw)
		a.post(func() {
			if err != nil || to == "" {
				to = raw
			}
			if !a.biliOpenLink(to) {
				a.openInBrowser(to)
			}
		})
	}()
}

// openInBrowser opens raw, a page the app does not show, in the browser.
func (a *app) openInBrowser(raw string) {
	open := a.openExternalURL
	if open == nil {
		open = mygo.Shell.OpenExternal
	}
	if err := open(raw); err != nil {
		a.toast = "打不开浏览器：" + err.Error()
	}
}

// biliSearch submits a keyword search, or opens what the input names when
// it is a Bilibili link, short link or ID (biliOpenLink, biliFollowLink).
func (a *app) biliSearch(raw string) {
	b := a.ensureBili()
	if b == nil {
		return
	}
	q := strings.TrimSpace(raw)
	if q == "" {
		return
	}
	a.query = q
	a.cancelSuggestions()
	b.sugs, b.sugFor = nil, ""

	if a.biliOpenLink(q) {
		return
	}
	if bili.IsShortLink(q) {
		a.biliFollowLink(q)
		return
	}
	if a.hub != nil {
		a.hub.RecordSearch(q, hub.Bili)
	}

	if top := b.top(); top != nil && (top.kind == biliPagePlayer || top.kind == biliPageLive) {
		a.biliStopPlayer()
		a.biliStopLive()
		b.stack = b.stack[:len(b.stack)-1]
	}
	if top := b.top(); top != nil && top.kind == biliPageSearch {
		if top.query != q {
			top.searchOrder = bili.SearchDefault
		}
		top.query = q
		top.title = "搜索 · " + q
		top.results.reset()
		if top.pgcResults == nil {
			top.pgcResults = newBiliPGCList()
		} else {
			top.pgcResults.reset()
		}
		if top.liveResults == nil {
			top.liveResults = newBiliLiveList()
		} else {
			top.liveResults.reset()
		}
		if top.userResults == nil {
			top.userResults = newBiliUserList()
		} else {
			top.userResults.reset()
		}
		a.biliLoadActiveSearchTab(top, false)
		return
	}
	a.biliPushSearch(b, q)
}

// biliSearchWord searches for q from a word linked in a comment: the search
// opens over the video, which waits paused to be come back to, as an
// uploader's space opened from a comment does.
func (a *app) biliSearchWord(q string) {
	b := a.ensureBili()
	if b == nil || strings.TrimSpace(q) == "" {
		return
	}
	a.biliFocusMainForBrowse()
	a.biliHidePlayer()
	a.biliStopLive()
	a.biliPushSearch(b, strings.TrimSpace(q))
}

// biliPushSearch opens the results for q on a page of their own.
func (a *app) biliPushSearch(b *biliApp, q string) {
	p := &biliPage{
		kind:        biliPageSearch,
		searchOrder: bili.SearchDefault,
		title:       "搜索 · " + q,
		query:       q,
		results:     newBiliVideoList(),
		pgcResults:  newBiliPGCList(),
		liveResults: newBiliLiveList(),
		userResults: newBiliUserList(),
	}
	b.stack = append(b.stack, p)
	a.biliLoadActiveSearchTab(p, false)
}

func (a *app) biliLoadActiveSearchTab(p *biliPage, reset bool) {
	if p == nil {
		return
	}
	switch p.searchTab {
	case biliSearchTabPGC:
		a.biliLoadSearchPGC(p, reset)
	case biliSearchTabLive:
		a.biliLoadSearchLive(p, reset)
	case biliSearchTabUser:
		a.biliLoadSearchUsers(p, reset)
	default:
		a.biliLoadSearch(p, reset)
	}
}

func (a *app) biliLoadSearchPGC(p *biliPage, reset bool) {
	b := a.bili
	if b == nil || b.svc == nil || p == nil || p.pgcResults == nil {
		return
	}
	l := p.pgcResults
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen, reqPage, q, svc := l.gen, max(1, l.page), p.query, b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, hasMore, err := svc.SearchPGC(ctx, q, reqPage)
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.appendUnique(items)
			l.page = reqPage + 1
			l.hasMore = hasMore
		})
	}()
}

func (a *app) biliLoadSearchLive(p *biliPage, reset bool) {
	b := a.bili
	if b == nil || b.svc == nil || p == nil || p.liveResults == nil {
		return
	}
	l := p.liveResults
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen, reqPage, q, svc := l.gen, max(1, l.page), p.query, b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, hasMore, err := svc.SearchLive(ctx, q, reqPage)
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.appendUnique(items)
			l.page = reqPage + 1
			l.hasMore = hasMore
		})
	}()
}

func (a *app) biliLoadSearchUsers(p *biliPage, reset bool) {
	b := a.bili
	if b == nil || b.svc == nil || p == nil || p.userResults == nil {
		return
	}
	l := p.userResults
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen, reqPage, q, svc := l.gen, max(1, l.page), p.query, b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, hasMore, err := svc.SearchUsers(ctx, q, reqPage)
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.appendUnique(items)
			l.page = reqPage + 1
			l.hasMore = hasMore
		})
	}()
}

func (a *app) biliLoadSearch(p *biliPage, reset bool) {
	b := a.bili
	if b == nil || b.svc == nil || p == nil || p.results == nil {
		return
	}
	l := p.results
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
	q, order := p.query, p.searchOrder
	svc := b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, hasMore, err := svc.SearchWithOrder(ctx, q, reqPage, order)
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			l.appendUnique(items)
			l.page = reqPage + 1
			l.hasMore = hasMore
		})
	}()
}

func (a *app) biliPop() {
	b := a.bili
	if b == nil || len(b.stack) == 0 {
		return
	}
	top := b.stack[len(b.stack)-1]
	if top.kind == biliPagePlayer {
		a.biliStopPlayer()
	} else if top.kind == biliPageLive {
		a.biliStopLive()
	}
	b.stack = b.stack[:len(b.stack)-1]
	a.biliEnsureActiveLoaded()
}

func biliFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
