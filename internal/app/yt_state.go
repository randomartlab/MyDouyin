package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/yt"
)

type ytRootKind uint8

const (
	ytRootHome ytRootKind = iota
	ytRootExplore
	ytRootSubs
	ytRootLive
	ytRootMine
)

func (r ytRootKind) title() string {
	switch r {
	case ytRootExplore:
		return "探索"
	case ytRootSubs:
		return "订阅"
	case ytRootLive:
		return "直播"
	case ytRootMine:
		return "我的"
	default:
		return "首页"
	}
}

type ytPageKind uint8

const (
	ytPageSearch ytPageKind = iota
	ytPagePlayer
	ytPageChannel
)

const (
	ytRequestTimeout = 25 * time.Second
	ytSuggestDelay   = 300 * time.Millisecond
)

type ytVideoList struct {
	items   []yt.Video
	seen    map[string]bool
	cont    string
	hasMore bool
	loaded  bool
	loading bool
	err     string
	list    ui.ListState
	gen     int
	// loadedAt is when its first page came: a root list shown again
	// listStaleAfter later loads anew (#1010).
	loadedAt time.Time
}

func newYTVideoList() *ytVideoList {
	return &ytVideoList{seen: map[string]bool{}, hasMore: true}
}

func (l *ytVideoList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[string]bool{}
	l.cont = ""
	l.hasMore = true
	l.loaded = false
	l.loading = false
	l.err = ""
	l.list = ui.ListState{}
	l.loadedAt = time.Time{}
}

func (l *ytVideoList) appendUnique(items []yt.Video) int {
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	added := 0
	for _, v := range items {
		if v.ID != "" {
			if l.seen[v.CardKey()] {
				continue
			}
			l.seen[v.CardKey()] = true
		}
		l.items = append(l.items, v)
		added++
	}
	return added
}

type ytChannelState struct {
	info    yt.ChannelInfo
	tab     yt.ChannelTab // the tab shown, "" for 视频 until the page says otherwise
	videos  *ytVideoList
	loaded  bool
	loading bool
	err     string
	gen     int
	subBusy bool
}

type ytPage struct {
	kind    ytPageKind
	title   string
	query   string
	filter  yt.SearchFilter // a search's 筛选
	results *ytVideoList
	video   yt.Video
	channel *ytChannelState
}

type ytApp struct {
	svc yt.Service
	cfg yt.Config
	img *images

	root  ytRootKind
	stack []*ytPage

	home        *ytVideoList
	exploreIdx  int
	exploreList map[int]*ytVideoList
	subs        *ytVideoList
	subsFilter  ytSubsFilter
	prefs       ytPrefs
	live        *ytVideoList
	mineTab     int                     // an index into mineTabs
	mineLists   map[string]*ytVideoList // by browse ID
	playlists   ytPlaylistsState

	searchBox     ui.Handle
	searchFieldEl ui.Element
	sugs          []string
	sugFor        string
	suggestDelay  time.Duration

	player   *ytPlayer
	prefetch ytWatchPrefetch

	downloads           []*ytDownloadJob
	downloadsOpen       bool
	downloadOptions     *ytDownloadOptions
	downloadOptionsOpen bool

	authChecked       bool
	accountGen        int
	signedIn          bool
	account           yt.Account
	loginOpen         bool
	accountOpen       bool
	authLoading       bool
	authDeviceCode    string
	authUserCode      string
	authActivateURL   string
	authQRBmp         *ui.Bitmap
	authStatus        yt.DeviceAuthStatus
	authMsg           string
	authErr           string
	authGen           int
	authCancel        context.CancelFunc
	verify            *mygo.WebView // Google's sign-in, while YouTube wants one (ytOpenVerify)
	authPollInterval  time.Duration
	authBrowserOpened bool
	logoutBusy        bool
}

func newYTApp(cfg yt.Config) *ytApp {
	y := &ytApp{
		cfg:          cfg,
		root:         ytRootHome,
		home:         newYTVideoList(),
		exploreList:  map[int]*ytVideoList{},
		subs:         newYTVideoList(),
		live:         newYTVideoList(),
		mineLists:    map[string]*ytVideoList{},
		suggestDelay: ytSuggestDelay,
	}
	y.loadPrefs()
	return y
}

func (y *ytApp) initImages(a *app) {
	if y == nil || y.svc == nil {
		return
	}
	svc := y.svc
	im := newImages(func(u string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return svc.Image(ctx, u)
	}, a.post)
	if a.cacheDir != "" {
		im.cacheDir = filepath.Join(a.cacheDir, "yt-covers")
	}
	im.releasePixels = a.win != nil
	y.img = im
}

func (y *ytApp) top() *ytPage {
	if y == nil || len(y.stack) == 0 {
		return nil
	}
	return y.stack[len(y.stack)-1]
}

func (y *ytApp) exploreFeed(idx int) *ytVideoList {
	if idx < 0 || idx >= len(yt.ExploreChannels) {
		idx = 0
	}
	l := y.exploreList[idx]
	if l == nil {
		l = newYTVideoList()
		y.exploreList[idx] = l
	}
	return l
}

// ytSubsFilter is what 订阅 shows: every channel, or one of those the
// subscriptions' first page names, and which kind of upload.
type ytSubsFilter struct {
	channel  string // its ID, "" for every channel
	channels []yt.SubChannel
	kind     string          // a ytSubsKinds label, "" for 全部
	tabs     []yt.ChannelTab // the tabs of channel's page, once it loaded
}

// ytSubsKind is a kind of upload 订阅 can be narrowed to: what YouTube's
// channel tabs split uploads into.
type ytSubsKind struct {
	label string
	// tab is the channel tab holding the kind, for one channel; keep picks
	// it out of the feed of every channel, nil for 全部, where 隐藏 Shorts
	// decides.
	tab  yt.ChannelTab
	keep func(yt.Video) bool
}

var ytSubsKinds = []ytSubsKind{
	{"全部", yt.ChannelVideos, nil},
	{"视频", yt.ChannelVideos, func(v yt.Video) bool { return !v.IsShort && !v.IsLive && v.PlaylistID == "" }},
	{"Shorts", yt.ChannelShorts, func(v yt.Video) bool { return v.IsShort }},
	{"直播", yt.ChannelLive, func(v yt.Video) bool { return v.IsLive }},
	{"播客", yt.ChannelPodcasts, func(v yt.Video) bool { return false }},
}

// shownKinds are the kinds 订阅 offers: 播客 only for one channel that has
// them, as the feed of every channel does not tell them apart, and for one
// channel only the kinds its page has tabs for.
func (f *ytSubsFilter) shownKinds() []ytSubsKind {
	var out []ytSubsKind
	for i, k := range ytSubsKinds {
		has := k.tab != yt.ChannelPodcasts
		if f.channel != "" && len(f.tabs) > 0 {
			has = slices.Contains(f.tabs, k.tab)
		}
		if i == 0 || has {
			out = append(out, k)
		}
	}
	return out
}

// shownKind is the kind 订阅 is narrowed to: the one picked while offered,
// else 全部.
func (f *ytSubsFilter) shownKind() ytSubsKind {
	for _, k := range f.shownKinds() {
		if k.label == f.kind {
			return k
		}
	}
	return ytSubsKinds[0]
}

// ytChannelTabber opens any tab of a channel's page, as *yt.Client does.
type ytChannelTabber interface {
	ChannelTab(ctx context.Context, channelID string, tab yt.ChannelTab, continuation string) (yt.ChannelInfo, error)
}

// ytChannelFetch is what loads tab of channel id: Channel for 视频, which
// also says whether the account follows it, ChannelTab for the others.
func ytChannelFetch(svc yt.Service, id string, tab yt.ChannelTab) func(ctx context.Context, cont string) (yt.ChannelInfo, error) {
	if ct, ok := svc.(ytChannelTabber); ok && tab != "" && tab != yt.ChannelVideos {
		return func(ctx context.Context, cont string) (yt.ChannelInfo, error) {
			return ct.ChannelTab(ctx, id, tab, cont)
		}
	}
	return func(ctx context.Context, cont string) (yt.ChannelInfo, error) { return svc.Channel(ctx, id, cont) }
}

const ytPrefsFile = "youtube-prefs.json"

// ytPrefs are YouTube's choices kept from run to run, in the profile
// beside its session.
type ytPrefs struct {
	HideShorts bool `json:"hideShorts,omitempty"` // 订阅 without Shorts
	Sponsor    bool `json:"sponsor,omitempty"`    // 空降助手 on YouTube videos (SponsorBlock)
}

// readYTPrefs are the choices kept in profile dir, none without them.
func readYTPrefs(dir string) ytPrefs {
	var p ytPrefs
	if dir == "" {
		return p
	}
	raw, err := os.ReadFile(filepath.Join(dir, ytPrefsFile))
	if err == nil {
		if err := json.Unmarshal(raw, &p); err != nil {
			log.Printf("youtube: read %s: %v", ytPrefsFile, err)
		}
	}
	return p
}

func (y *ytApp) loadPrefs() { y.prefs = readYTPrefs(y.cfg.ProfileDir) }

// ytSetPrefs keeps p as YouTube's choices.
func (a *app) ytSetPrefs(p ytPrefs) {
	y := a.yt
	y.prefs = p
	if y.cfg.ProfileDir == "" {
		return
	}
	raw, err := json.Marshal(p)
	if err == nil {
		err = writeFileAtomic(y.cfg.ProfileDir, filepath.Join(y.cfg.ProfileDir, ytPrefsFile), raw)
	}
	if err != nil {
		a.toast = "无法保存 YouTube 设置：" + err.Error()
	}
}

// ytOwnPlaylists lists the account's own playlists, as *yt.Client does.
type ytOwnPlaylists interface {
	Playlists(ctx context.Context, videoID string) ([]yt.OwnPlaylist, error)
}

// ytPlaylistsState is the account's own playlists, 我的's tabs after its
// fixed ones.
type ytPlaylistsState struct {
	lists   []yt.OwnPlaylist
	loading bool
	gen     int
}

// ytMineTab is a tab of 我的: a library feed or a playlist, by browse ID.
type ytMineTab struct{ browseID, title string }

var ytMineFixed = []ytMineTab{
	{yt.BrowseHistory, "观看历史"}, {yt.BrowseWatchLater, "稍后观看"}, {yt.BrowseLiked, "赞过的视频"},
}

// mineTabs are 我的's tabs: history, 稍后观看, liked, then each playlist.
func (y *ytApp) mineTabs() []ytMineTab {
	tabs := slices.Clone(ytMineFixed)
	for _, p := range y.playlists.lists {
		tabs = append(tabs, ytMineTab{"VL" + p.ID, p.Title})
	}
	return tabs
}

func (y *ytApp) mineTabAt(tab int) ytMineTab {
	tabs := y.mineTabs()
	if tab < 0 || tab >= len(tabs) {
		return tabs[0]
	}
	return tabs[tab]
}

func (y *ytApp) mineFeed(tab int) *ytVideoList {
	id := y.mineTabAt(tab).browseID
	l := y.mineLists[id]
	if l == nil {
		l = newYTVideoList()
		y.mineLists[id] = l
	}
	return l
}

func ytFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func (a *app) ytModalOpen() bool {
	if a.mode != modeYouTube || a.yt == nil {
		return false
	}
	return a.yt.loginOpen || a.yt.accountOpen || a.yt.verify != nil
}

func (a *app) ytSelectRoot(root ytRootKind) {
	y := a.ensureYT()
	if y == nil {
		return
	}
	a.ytStopPlayer()
	if a.theater || a.fullScreen() { // the root page plays nothing to fill the window with
		a.setFullScreen(false)
	}
	y.stack = nil
	y.root = root
	a.ytRefreshStale()
	a.ytEnsureActiveLoaded()
}

// activeList is the list the root page shows.
func (y *ytApp) activeList() *ytVideoList {
	switch y.root {
	case ytRootExplore:
		return y.exploreFeed(y.exploreIdx)
	case ytRootSubs:
		return y.subs
	case ytRootLive:
		return y.live
	case ytRootMine:
		return y.mineFeed(y.mineTab)
	}
	return y.home
}

// ytReloadActive loads the root page's list anew, from its top.
func (a *app) ytReloadActive() {
	y := a.yt
	if y == nil {
		return
	}
	switch y.root {
	case ytRootHome:
		a.ytLoadHome(true)
	case ytRootExplore:
		a.ytLoadExplore(y.exploreIdx, true)
	case ytRootSubs:
		a.ytLoadSubs(true)
	case ytRootLive:
		a.ytLoadLive(true)
	case ytRootMine:
		a.ytLoadMine(y.mineTab, true)
	}
}

// ytRefreshStale loads the root page's list anew where it shows and was
// loaded listStaleAfter ago or more, as on coming back to YouTube (#1010).
// A page over the root, as a video playing, keeps it as it is.
func (a *app) ytRefreshStale() {
	y := a.yt
	if y == nil || y.top() != nil {
		return
	}
	l := y.activeList()
	if l.loading || l.err != "" || l.loadedAt.IsZero() || a.clockNow().Sub(l.loadedAt) < listStaleAfter {
		return
	}
	a.ytReloadActive()
}

// ytRefreshKey is F5 and ⌘R (Ctrl+R) in YouTube (#1010): the list or the
// search showing loads anew, as its 刷新 does; a video playing plays on.
func (a *app) ytRefreshKey() {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	switch top := y.top(); {
	case top == nil:
		a.ytReloadActive()
	case top.kind == ytPageSearch:
		a.ytLoadSearch(top, true)
	case top.kind == ytPageChannel && top.channel != nil:
		a.ytLoadChannel(top.channel, true)
	}
}

func (a *app) ytPop() {
	y := a.yt
	if y == nil || len(y.stack) == 0 {
		return
	}
	top := y.top()
	if top != nil && top.kind == ytPagePlayer {
		a.ytStopPlayer()
	}
	y.stack = y.stack[:len(y.stack)-1]
}

func (a *app) ytEnsureActiveLoaded() {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	if !y.authChecked {
		y.authChecked = true
		if y.svc.HasSession() {
			y.signedIn = true
			y.account = y.svc.CurrentAccount()
			a.ytRefreshAccount()
		}
	}
	if top := y.top(); top != nil {
		if top.kind == ytPagePlayer && y.player != nil && y.player.pl.vp == nil && !y.player.loading && y.player.errMsg == "" {
			a.ytLoadWatchAndPlay(y.player, y.player.resume)
		}
		return
	}
	switch y.root {
	case ytRootHome:
		if !y.home.loaded && !y.home.loading && y.home.err == "" {
			a.ytLoadHome(true)
		}
	case ytRootExplore:
		l := y.exploreFeed(y.exploreIdx)
		if !l.loaded && !l.loading && l.err == "" {
			a.ytLoadExplore(y.exploreIdx, true)
		}
	case ytRootSubs:
		if !y.subs.loaded && !y.subs.loading && y.subs.err == "" {
			a.ytLoadSubs(true)
		}
	case ytRootLive:
		if !y.live.loaded && !y.live.loading && y.live.err == "" {
			a.ytLoadLive(true)
		}
	case ytRootMine:
		l := y.mineFeed(y.mineTab)
		if !l.loaded && !l.loading && l.err == "" {
			a.ytLoadMine(y.mineTab, true)
		}
	}
}

func (a *app) ytLoadFeed(l *ytVideoList, reset bool, fetchFn func(ctx context.Context, cont string) (yt.FeedPage, error)) {
	y := a.yt
	if y == nil || l == nil || y.svc == nil {
		return
	}
	if reset {
		l.reset()
	} else if l.loading || !l.hasMore {
		return
	}
	l.loading = true
	l.err = ""
	gen := l.gen
	cont := l.cont
	svc := y.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ytRequestTimeout)
		page, err := fetchFn(ctx, cont)
		cancel()
		a.post(func() {
			if a.yt != y || l.gen != gen {
				return
			}
			l.loading = false
			l.loaded = true
			if err != nil {
				if errors.Is(err, yt.ErrNeedLogin) {
					l.err = "请先点击右上角「登录」授权 YouTube 账号"
				} else {
					l.err = err.Error()
				}
				return
			}
			if l.loadedAt.IsZero() {
				l.loadedAt = a.clockNow()
			}
			added := l.appendUnique(page.Items)
			l.cont = page.Continuation
			l.hasMore = page.HasMore && page.Continuation != "" && added > 0
		})
		if err != nil {
			return
		}
		// The page shows first: the avatars come after, when the feed lacks them.
		owned := slices.Clone(page.Items)
		svc.FillOwners(context.Background(), owned)
		a.post(func() {
			if a.yt != y || l.gen != gen {
				return
			}
			byID := make(map[string]yt.Video, len(owned))
			for _, v := range owned {
				byID[v.CardKey()] = v
			}
			for i := range l.items {
				if v, ok := byID[l.items[i].CardKey()]; ok && l.items[i].AuthorAvatar == "" {
					l.items[i].AuthorAvatar = v.AuthorAvatar
					l.items[i].ChannelID = ytFirstNonEmpty(l.items[i].ChannelID, v.ChannelID)
				}
			}
		})
	}()
}

func (a *app) ytLoadHome(reset bool) {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	svc := y.svc
	a.ytLoadFeed(y.home, reset, svc.Home)
}

func (a *app) ytLoadExplore(idx int, reset bool) {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	if idx < 0 || idx >= len(yt.ExploreChannels) {
		idx = 0
	}
	y.exploreIdx = idx
	ch := yt.ExploreChannels[idx]
	svc := y.svc
	a.ytLoadFeed(y.exploreFeed(idx), reset, func(ctx context.Context, cont string) (yt.FeedPage, error) {
		return svc.TopicFeed(ctx, ch.ID, cont)
	})
}

func (a *app) ytLoadSubs(reset bool) {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	svc, hide, channel, kind := y.svc, y.prefs.HideShorts, y.subsFilter.channel, y.subsFilter.shownKind()
	keep := kind.keep
	if keep == nil {
		keep = func(v yt.Video) bool { return !hide || !v.IsShort }
	}
	fetch := svc.Subscriptions
	if channel != "" {
		if _, ok := svc.(ytChannelTabber); ok {
			keep = func(yt.Video) bool { return true } // the tab holds the kind and nothing else
		}
		channelPage := ytChannelFetch(svc, channel, kind.tab)
		fetch = func(ctx context.Context, cont string) (yt.FeedPage, error) {
			ch, err := channelPage(ctx, cont)
			if tabs := ch.Tabs; len(tabs) > 0 {
				a.post(func() { a.ytSubsChannelTabs(y, channel, tabs) })
			}
			return yt.FeedPage{Items: ch.Videos, Continuation: ch.Continuation, HasMore: ch.Continuation != ""}, err
		}
	}
	a.ytLoadFeed(y.subs, reset, func(ctx context.Context, cont string) (yt.FeedPage, error) {
		p, err := yt.FilterFeed(ctx, cont, fetch, keep)
		if chs := p.Channels; len(chs) > 0 {
			a.post(func() {
				if a.yt == y {
					y.subsFilter.channels = chs
				}
			})
		}
		return p, err
	})
}

// ytSubsChannelTabs keeps the tabs of the channel 订阅 shows, and goes back
// to 全部 should it lack the kind picked.
func (a *app) ytSubsChannelTabs(y *ytApp, channel string, tabs []yt.ChannelTab) {
	f := &y.subsFilter
	if a.yt != y || f.channel != channel {
		return
	}
	f.tabs = tabs
	if f.kind != "" && f.shownKind().label != f.kind {
		f.kind = ""
		a.ytLoadSubs(true)
	}
}

func (a *app) ytLoadLive(reset bool) {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	svc := y.svc
	a.ytLoadFeed(y.live, reset, func(ctx context.Context, cont string) (yt.FeedPage, error) {
		return svc.TopicFeed(ctx, yt.LiveChannelID, cont)
	})
}

func (a *app) ytLoadMine(tab int, reset bool) {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	if reset || y.playlists.gen == 0 {
		a.ytLoadPlaylists()
	}
	y.mineTab = tab
	bid := y.mineTabAt(tab).browseID
	svc := y.svc
	a.ytLoadFeed(y.mineFeed(tab), reset, func(ctx context.Context, cont string) (yt.FeedPage, error) {
		return svc.LibraryFeed(ctx, bid, cont)
	})
}

// ytLoadPlaylists lists the account's own playlists for 我的's tabs, but for
// 稍后观看, which has its own.
func (a *app) ytLoadPlaylists() {
	y := a.yt
	pl, ok := y.svc.(ytOwnPlaylists)
	if !ok || y.playlists.loading {
		return
	}
	y.playlists.gen++
	y.playlists.loading = true
	gen := y.playlists.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ytRequestTimeout)
		lists, err := pl.Playlists(ctx, "")
		cancel()
		a.post(func() {
			if a.yt != y || y.playlists.gen != gen {
				return
			}
			y.playlists.loading = false
			if err != nil {
				return // 我的 keeps its fixed tabs
			}
			showing := y.mineTabAt(y.mineTab).browseID
			y.playlists.lists = slices.DeleteFunc(lists, func(p yt.OwnPlaylist) bool { return p.ID == yt.WatchLaterID })
			y.mineTab = max(0, slices.IndexFunc(y.mineTabs(), func(t ytMineTab) bool { return t.browseID == showing }))
		})
	}()
}

func (a *app) ytSearch(raw string) {
	y := a.ensureYT()
	if y == nil || y.svc == nil {
		return
	}
	q := strings.TrimSpace(raw)
	if q == "" {
		return
	}
	a.cancelSuggestions()
	y.sugs, y.sugFor = nil, ""
	// Direct video ID or YouTube watch/youtu.be/shorts URL opens the player directly.
	if vid := yt.ExtractVideoID(q); vid != "" {
		a.ytOpenVideo(yt.Video{ID: vid, Title: vid})
		return
	}
	if a.hub != nil {
		a.hub.RecordSearch(q, hub.YouTube)
	}
	a.ytStopPlayer()
	res := newYTVideoList()
	p := &ytPage{
		kind:    ytPageSearch,
		title:   "搜索：" + q,
		query:   q,
		results: res,
	}
	if top := y.top(); top != nil && top.kind == ytPageSearch {
		y.stack[len(y.stack)-1] = p
	} else {
		y.stack = append(y.stack, p)
	}
	a.ytLoadSearch(p, true)
}

// ytSearchFilterer narrows a search as YouTube's 筛选 does, as *yt.Client does.
type ytSearchFilterer interface {
	SearchFiltered(ctx context.Context, query string, f yt.SearchFilter, continuation string) (yt.FeedPage, error)
}

// ytLoadSearch loads search page p's results by its query and filter: anew,
// or with reset false their next page.
func (a *app) ytLoadSearch(p *ytPage, reset bool) {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	svc, q, f := y.svc, p.query, p.filter
	a.ytLoadFeed(p.results, reset, func(ctx context.Context, cont string) (yt.FeedPage, error) {
		if fs, ok := svc.(ytSearchFilterer); ok {
			return fs.SearchFiltered(ctx, q, f, cont)
		}
		return svc.Search(ctx, q, cont)
	})
}

func (a *app) ytSuggest() {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	a.scheduleSuggestions(y.suggestDelay, 6*time.Second, y.svc.Suggest, func(q string, words []string) {
		if a.yt == y {
			y.sugs, y.sugFor = words, q
		}
	})
}

func (a *app) ytOpenChannel(channelID, name, avatar string) {
	if strings.TrimSpace(channelID) == "" {
		return
	}
	y := a.ensureYT()
	if y == nil || y.svc == nil {
		return
	}
	a.ytStopPlayer()
	st := &ytChannelState{
		info: yt.ChannelInfo{
			ID:     channelID,
			Name:   name,
			Avatar: avatar,
		},
		videos: newYTVideoList(),
	}
	p := &ytPage{
		kind:    ytPageChannel,
		title:   ytFirstNonEmpty(name, "频道主页"),
		channel: st,
	}
	y.stack = append(y.stack, p)
	a.ytLoadChannel(st, true)
}

func (a *app) ytLoadChannel(st *ytChannelState, reset bool) {
	y := a.yt
	if y == nil || y.svc == nil || st == nil {
		return
	}
	if reset {
		st.gen++
		st.videos.reset()
		st.loading = true
		st.err = ""
	} else if st.videos.loading || !st.videos.hasMore {
		return
	}
	st.videos.loading = true // the grid asks for more meanwhile, first page included
	gen := st.gen
	cont := st.videos.cont
	tab := st.tab
	fetch := ytChannelFetch(y.svc, st.info.ID, tab)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ytRequestTimeout)
		info, err := fetch(ctx, cont)
		cancel()
		a.post(func() {
			if a.yt != y || st.gen != gen {
				return
			}
			st.loading = false
			st.loaded = true
			st.videos.loading = false
			st.videos.loaded = true
			if err != nil {
				st.err = err.Error()
				st.videos.err = err.Error()
				return
			}
			if reset {
				if tab == "" || tab == yt.ChannelVideos { // only Channel asks
					st.info.Subscribed = info.Subscribed
				}
				if len(info.Tabs) > 0 {
					st.info.Tabs = info.Tabs
				}
				if tab == "" && info.Tab != "" {
					st.tab = info.Tab // a channel without uploads opens on its home
				}
				if info.Name != "" {
					st.info.Name = info.Name
				}
				if info.Handle != "" {
					st.info.Handle = info.Handle
				}
				if info.Avatar != "" {
					st.info.Avatar = info.Avatar
				}
				if info.Banner != "" {
					st.info.Banner = info.Banner
				}
				if info.SubCountText != "" {
					st.info.SubCountText = info.SubCountText
				}
				if info.Description != "" {
					st.info.Description = info.Description
				}
			}
			added := st.videos.appendUnique(info.Videos)
			st.videos.cont = info.Continuation
			st.videos.hasMore = info.Continuation != "" && added > 0
		})
	}()
}

func (a *app) ytRefreshAccount() {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	svc, gen := y.svc, y.accountGen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		acc, err := svc.Account(ctx)
		cancel()
		a.post(func() {
			if a.yt != y || y.accountGen != gen || y.logoutBusy {
				return
			}
			if err != nil {
				if errors.Is(err, yt.ErrNeedLogin) && !svc.HasSession() {
					a.ytSyncSession()
				}
				return
			}
			y.signedIn = true
			y.account = acc
		})
	}()
}

func (a *app) ytSyncSession() {
	y := a.yt
	y.accountGen++
	y.signedIn = y.svc.HasSession()
	y.account = yt.Account{}
	if y.signedIn {
		y.account = y.svc.CurrentAccount()
	}
	y.accountOpen = false
	y.subs.reset()
	y.subsFilter = ytSubsFilter{}
	for _, ml := range y.mineLists {
		ml.reset()
	}
	y.playlists = ytPlaylistsState{gen: y.playlists.gen + 1}
	y.mineTab = 0
	a.liveReloadPlatformCells("youtube")
	a.ytLoadHome(true)
}

func (a *app) ytLogout() {
	y := a.yt
	if y == nil || y.svc == nil || y.logoutBusy {
		return
	}
	y.logoutBusy = true
	a.ytCloseVerify()
	session := a.overseas.session
	svc := y.svc
	go func() {
		err := svc.Logout()
		clearOverseasCookies(session, "youtube.com")
		a.post(func() {
			if a.yt != y {
				return
			}
			y.logoutBusy = false
			a.ytSyncSession()
			switch {
			case err != nil:
				a.toast = "YouTube 退出失败，请检查账号状态"
			case y.signedIn:
				a.toast = "已切换到其他已保存的 YouTube 账号"
			default:
				a.toast = "已退出 YouTube 登录"
			}
		})
	}()
}

func (a *app) ytToggleChannelSubscribe(st *ytChannelState) {
	y := a.yt
	if y == nil || y.svc == nil || st == nil || st.subBusy || st.info.ID == "" {
		return
	}
	if !y.signedIn {
		a.ytOpenLogin()
		return
	}
	want := !st.info.Subscribed
	st.subBusy = true
	cid := st.info.ID
	svc := y.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		err := svc.SetSubscribed(ctx, cid, want)
		cancel()
		a.post(func() {
			if a.yt != y {
				return
			}
			st.subBusy = false
			if err != nil {
				a.toast = "订阅操作失败：" + err.Error()
				return
			}
			st.info.Subscribed = want
			a.toast = onOff(want, "已订阅频道", "已取消订阅")
		})
	}()
}
