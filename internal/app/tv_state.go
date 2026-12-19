package app

import (
	"context"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/tvbox"
)

const (
	tvRequestTimeout       = 20 * time.Second
	tvSpiderInitTimeout    = 90 * time.Second // T3 homeContent: cold JAR download + dex2jar + unidbg init
	tvSpiderRequestTimeout = 45 * time.Second // T3 category/detail/play
	tvConfigTimeout        = 30 * time.Second
	tvSearchTimeout        = 25 * time.Second
	tvSearchMaxSites       = 24
	tvHubSearchSites       = 8
	tvProbeTimeout         = 12 * time.Second
	tvRemotePrefix         = "remote:" // SiteKey of a search hit or history entry from a RemoteLibrary
)

// tvSiteTimeout returns the request timeout for site; type-3 spiders need more
// headroom for JVM launch, cold dex2jar conversion, unidbg init, and netdisk QR prompts.
func tvSiteTimeout(site tvbox.Site, home bool) time.Duration {
	if site.Type == tvbox.SiteSpider {
		if home {
			return tvSpiderInitTimeout
		}
		return tvSpiderRequestTimeout
	}
	return tvRequestTimeout
}

// tvRootKind selects which top-level MyTV tab is active in the dock.
type tvRootKind uint8

const (
	tvRootVod tvRootKind = iota
	tvRootDiscover
	tvRootRemote
	tvRootLive
	tvRootMine
)

// needsConfig reports whether the root shows the subscription's content.
func (r tvRootKind) needsConfig() bool { return r == tvRootVod || r == tvRootLive }

// tvPageKind discriminates pushed sub-pages over a MyTV root.
type tvPageKind uint8

const (
	tvPageSearch tvPageKind = iota
	tvPagePlayer
	tvPageLive
)

// tvPage is one pushed sub-page: aggregated search results or a player. The
// active player itself lives in tvApp.player.
type tvPage struct {
	kind   tvPageKind
	title  string
	search *tvSearchState
}

// tvVodKey identifies a VOD across sites, as search mixes several.
func tvVodKey(v tvbox.Vod) string { return v.SiteKey + "\x1f" + v.ID }

// tvVodList holds a paginated, deduplicated slice of one category's items.
type tvVodList struct {
	items   []tvbox.Vod
	seen    map[string]bool
	page    int
	hasMore bool
	loaded  bool
	loading bool
	err     string
	list    ui.ListState
	gen     int
}

func newTVVodList() *tvVodList {
	return &tvVodList{seen: map[string]bool{}, page: 1, hasMore: true}
}

func (l *tvVodList) reset() {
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

func (l *tvVodList) appendUnique(items []tvbox.Vod) int {
	added := 0
	for _, v := range items {
		k := tvVodKey(v)
		if v.ID != "" {
			if l.seen[k] {
				continue
			}
			l.seen[k] = true
		}
		l.items = append(l.items, v)
		added++
	}
	return added
}

// tvSubBoxes are the focus handles of one 添加订阅 form (tvSubForm).
type tvSubBoxes struct{ name, url, ua ui.Handle }

// tvSearchState is one aggregated search, filled site by site as answers come.
type tvSearchState struct {
	query      string
	hits       []tvbox.SearchHit // sites with items, in arrival order
	remoteHits []tvbox.SearchHit // OpenList / WebDAV libraries with matching files
	total      int               // sites and libraries asked
	done       int               // sites and libraries answered
	site       string            // site filter in 按站查看; "" for all
	mergedMode bool              // 同片归并: one card per title across sources
	list       ui.ListState
	gen        int
	running    bool

	mergedFor   int // len(hits)+len(remoteHits) when mergedCache was built
	mergedCache []tvbox.MergedVod
}

func (s *tvSearchState) allHits() []tvbox.SearchHit {
	return append(append([]tvbox.SearchHit(nil), s.hits...), s.remoteHits...)
}

// items is what 按站查看 shows: every hit's items, or the filtered source's.
func (s *tvSearchState) items() []tvbox.Vod {
	var out []tvbox.Vod
	for _, h := range s.allHits() {
		if s.site != "" && h.SiteKey != s.site {
			continue
		}
		out = append(out, h.Items...)
	}
	return out
}

// merged is what 同片归并 shows: hits of the same title folded into one card.
// Hits only grow, so the merge is redone only when one arrives.
func (s *tvSearchState) merged() []tvbox.MergedVod {
	if n := len(s.hits) + len(s.remoteHits); n != s.mergedFor || (n > 0 && s.mergedCache == nil) {
		s.mergedFor, s.mergedCache = n, tvbox.MergeSearchHits(s.query, s.allHits())
	}
	return s.mergedCache
}

// tvOpenReq is a VOD to open once the subscription has loaded, as a hub
// history entry clicked before MyTV has its sites.
type tvOpenReq struct {
	siteKey  string
	vod      tvbox.Vod
	epIdx    int
	route    string
	progress time.Duration
}

// tvApp holds lazily initialized MyTV state: subscription, sites, browsing,
// search, live channels, dialogs and the active player.
type tvApp struct {
	cfg   tvbox.Config
	svc   tvbox.Service
	store *tvbox.Store
	img   *images

	root  tvRootKind
	stack []*tvPage

	state         tvbox.State
	activeSub     tvbox.Subscription
	activeSubID   string
	activeSiteKey string
	loaded        *tvbox.LoadedConfig
	configLoading bool
	configErr     string
	configGen     int
	diagDismissed bool
	pendingOpen   *tvOpenReq

	extProxyRelease func()

	// DLNA 投屏: renderers found on the LAN, kept across players.
	castBackend  tvCastBackend
	castDevices  []tvbox.CastDevice
	castScanning bool
	castErr      string
	castScanGen  int

	// 片库: home categories + recommended items, active category & filters.
	homeLoading bool
	homeLoaded  bool
	homeErr     string
	homeGen     int
	categories  []tvbox.Category
	homeItems   []tvbox.Vod
	catID       string      // "" = 推荐
	folders     []tvbox.Vod // folders opened inside the category, innermost last
	filterSel   map[string]string
	filtersOpen bool
	vodList     *tvVodList

	// 直播
	liveSrc            int
	liveGroups         []tvbox.LiveGroup
	liveLoading        bool
	liveLoaded         bool
	liveErr            string
	liveGen            int
	liveGroupIdx       int
	liveFilter         string
	liveFiltered       tvLiveFilterCache
	liveFilterBx       ui.Handle
	liveList           ui.ListState
	liveSearchMu       sync.RWMutex
	liveSearchChannels map[string]tvbox.LiveChannel

	searchBox     ui.Handle
	searchFieldEl ui.Element
	mineScroll    ui.ScrollState
	pendingSearch string // a 发现 title to search once a source is added

	// 发现: Douban / TMDB shelves, or a mood's picks.
	discCatID    string
	discMood     string
	discItems    []tvbox.DiscoverItem
	discSeen     map[string]bool
	discPage     int
	discHasMore  bool
	discLoading  bool
	discLoaded   bool
	discErr      string
	discGen      int
	discList     ui.ListState
	discHintGone bool
	tmdbHints    map[string]tvbox.DiscoverItem // (normTitle|isTV) -> clicked TMDB Discover card

	// 网盘: OpenList / WebDAV browsing.
	remoteLibID        string
	remotePath         string
	remoteEntries      []tvbox.RemoteEntry
	remoteLoading      bool
	remoteLoaded       bool
	remoteErr          string
	remoteGen          int
	remoteSearchQuery  string
	remoteSearchBox    ui.Handle
	remoteSearchActive bool
	remoteList         ui.ListState

	// 添加网盘 dialog
	remoteDialogOpen bool
	remKind          tvbox.RemoteKind
	remName          string
	remURL           string
	remUser          string
	remPass          string
	remToken         string
	remRoot          string
	remNameBox       ui.Handle
	remURLBox        ui.Handle
	remUserBox       ui.Handle
	remPassBox       ui.Handle
	remTokenBox      ui.Handle
	remRootBox       ui.Handle
	remErr           string
	remSubmitting    bool // connecting to the library before it is saved

	// 一键测速
	probes   map[string]tvbox.SiteProbe
	probing  bool
	probeGen int

	dmSourceDraft  string
	dmSourceBox    ui.Handle
	dmSourceEdited bool

	// 高级设置
	tmdbDraft  string
	tmdbBox    ui.Handle
	tmdbEdited bool

	// 测试 TMDB Key: the result belongs to tmdbTestKey and shows only while
	// the draft still holds that key.
	tmdbTesting bool
	tmdbTestKey string
	tmdbTestMsg string
	tmdbTestOK  bool
	tmdbTestGen int

	// posterPress is the poster held down with the mouse: a hold of
	// tvLongPressDelay searches its title, as TVBox on Android does.
	posterPress tvLongPress

	configCardGen int // cancels stale config-center detail callbacks (#200)

	// Download link and file chooser state on the Android engine settings card.
	compFilePicking     bool
	compDownloadOpen    bool
	compDownloadLoading bool
	compDownloadURL     string
	compDownloadErr     string
	compLatestChecked   bool
	compLatestVer       string

	// 安卓源引擎（T3 单机）: the cached engine status, the action in flight and
	// its verdict, and the 配置路径 drafts that mirror the saved paths until edited.
	compStatus      tvbox.CompanionStatus
	compPolled      time.Time
	compBusy        bool
	compInstallBusy bool
	compInstallProg string
	compMsg         string
	compOK          bool
	compConfigOpen  bool
	compEdited      bool
	compDirDraft    string
	compJavaDraft   string
	compURLDraft    string
	compPkgDraft    string
	compDirBox      ui.Handle
	compJavaBox     ui.Handle
	compURLBox      ui.Handle
	compPkgBox      ui.Handle
	compDialogs     []*tvCompDialog // the spider's open dialogs, oldest first: the last shows, as on Android
	compActionSeq   int             // negative IDs for FongMi JSON action dialogs (-1, -2, ...)
	compHint        string          // the app the spider said scans its QR code (夸克, UC浏览器…)
	netdiskBusy     bool            // 网盘扫码登录 looking for the config center's login card
	netdiskWant     string          // the app 重新扫码 logs in: its 未登录 button in the spider's list is pressed for the user
	netdiskFor      *tvPlayer       // the player 重新扫码 came from, retried once the login dialogs close
	compUIStarted   bool
	compUICancel    context.CancelFunc

	// Universal in-app netdisk WebView login (quark / baidu / uc / pan115)
	panLoginOpen bool
	panProvider  string
	panSaving    bool
	panErr       string
	panGen       int
	panCancel    context.CancelFunc
	panWV        *mygo.WebView

	// 片源管理 dialog & site popover
	subDialogOpen bool
	formatsOpen   bool // 支持哪些格式？ unfolded
	onboardBoxes  tvSubBoxes
	dialogBoxes   tvSubBoxes
	subName       string
	subURL        string
	subUA         string
	subSubmitting bool
	subErr        string
	editUASubID   string
	editUA        string
	editUABox     ui.Handle
	subScroll     ui.ScrollState
	siteMenuOpen  bool
	siteMenuX     float32
	siteScroll    ui.ScrollState

	player *tvPlayer
}

func newTVApp(cfg tvbox.Config, svc tvbox.Service, store *tvbox.Store) *tvApp {
	t := &tvApp{
		cfg:         cfg,
		svc:         svc,
		store:       store,
		filterSel:   map[string]string{},
		vodList:     newTVVodList(),
		castBackend: tvCastDefault,
	}
	if store != nil {
		t.state = store.LoadState()
	}
	if !t.hasSources() {
		t.root = tvRootDiscover
	}
	if cats := tvbox.DiscoverCategories(); len(cats) > 0 {
		t.discCatID = cats[0].ID
	}
	t.remKind = tvbox.RemoteOpenList
	if cs := t.companion(); cs != nil {
		t.compStatus = cs.ConfigureCompanion(t.state.CompanionDir, t.state.CompanionJavaPath, t.state.CompanionURL)
		t.compPolled = time.Now()
	}
	return t
}

// companion is the local Android T3 engine, nil when the client has none.
func (t *tvApp) companion() tvbox.CompanionService {
	cs, _ := t.svc.(tvbox.CompanionService)
	return cs
}

// cine is the client's discovery, netdisk, inline-config and probe side; nil
// for a client without it.
func (t *tvApp) cine() tvbox.CineService {
	c, _ := t.svc.(tvbox.CineService)
	return c
}

// extra is the Movy 4K / online subtitle / TMDB test backend, nil when the
// service lacks it.
func (t *tvApp) extra() tvbox.ExtraCineService {
	e, _ := t.svc.(tvbox.ExtraCineService)
	return e
}

// hasSources reports whether anything can be searched or played: a saved
// subscription or a netdisk library.
func (t *tvApp) hasSources() bool {
	return len(t.state.Subscriptions) > 0 || len(t.state.Libraries) > 0
}

// hasBuiltinCineFlow reports whether the built-in CineFlow source pack is saved.
func (t *tvApp) hasBuiltinCineFlow() bool {
	for _, s := range t.state.Subscriptions {
		if tvbox.IsBuiltinCineFlowURL(s.URL) {
			return true
		}
	}
	return false
}

// tvUseBuiltinCineFlow adds (or re-activates) the built-in CineFlow 11-site pack.
func (a *app) tvUseBuiltinCineFlow() {
	a.tvAddSubscription(tvbox.BuiltinCineFlowName, tvbox.BuiltinCineFlowURL)
}

func (t *tvApp) initImages(a *app) {
	if t == nil || t.svc == nil {
		return
	}
	svc := t.svc
	im := newImages(func(u string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return svc.FetchImage(ctx, u, nil)
	}, a.post)
	if a.cacheDir != "" {
		im.cacheDir = filepath.Join(a.cacheDir, "tv-covers")
	}
	im.releasePixels = a.win != nil
	t.img = im
	if a.companionClientEngineURL() != "" {
		a.tvApplyCompanionEngine(t)
	}
}

func (a *app) tvEffectiveCompanionConfig(t *tvApp) (dir, javaPath, extURL string) {
	if u := a.companionClientEngineURL(); u != "" {
		return "", "", u
	}
	if t == nil {
		return "", "", ""
	}
	return t.state.CompanionDir, t.state.CompanionJavaPath, t.state.CompanionURL
}

func (a *app) tvApplyCompanionEngine(t *tvApp) {
	if t == nil {
		return
	}
	cs := t.companion()
	if cs == nil {
		return
	}
	dir, javaPath, extURL := a.tvEffectiveCompanionConfig(t)
	t.compStatus = cs.ConfigureCompanion(dir, javaPath, extURL)
	t.compPolled = time.Now()
}

func (a *app) tvSyncCompanionEngine() {
	if a.tv == nil {
		return
	}
	a.tvApplyCompanionEngine(a.tv)
}

func (t *tvApp) top() *tvPage {
	if t == nil || len(t.stack) == 0 {
		return nil
	}
	return t.stack[len(t.stack)-1]
}

func (t *tvApp) inputFocused(c *ui.Context) bool {
	if c.Focused(t.dmSourceBox) || t.player != nil && c.Focused(t.player.dm.input) {
		return true
	}
	for _, h := range []ui.Handle{t.searchBox, t.onboardBoxes.name, t.onboardBoxes.url, t.dialogBoxes.name, t.dialogBoxes.url, t.liveFilterBx, t.remoteSearchBox, t.tmdbBox,
		t.compDirBox, t.compJavaBox, t.compURLBox, t.compPkgBox, t.remNameBox, t.remURLBox, t.remUserBox, t.remPassBox, t.remTokenBox, t.remRootBox} {
		if c.Focused(h) {
			return true
		}
	}
	return false
}

// sites are the subscription's sites this client can query. The backend only
// lists type-3 sites while the local T3 engine can serve them.
func (t *tvApp) sites() []tvbox.Site {
	if t == nil || t.loaded == nil {
		return nil
	}
	out := make([]tvbox.Site, 0, len(t.loaded.Sites))
	for _, s := range t.loaded.Sites {
		if (s.Type.Supported() || s.Type == tvbox.SiteSpider) && s.API != "" {
			out = append(out, s)
		}
	}
	return out
}

func (t *tvApp) site(key string) (tvbox.Site, bool) {
	for _, s := range t.sites() {
		if s.Key == key {
			return s, true
		}
	}
	return tvbox.Site{}, false
}

func (t *tvApp) activeSite() (tvbox.Site, bool) {
	return t.site(t.activeSiteKey)
}

// searchSites are the searchable sites, the active one first, at most limit.
func (t *tvApp) searchSites(limit int) []tvbox.Site {
	var out []tvbox.Site
	if s, ok := t.activeSite(); ok && s.CanSearch() {
		out = append(out, s)
	}
	for _, s := range t.sites() {
		if len(out) >= limit {
			break
		}
		if s.CanSearch() && s.Key != t.activeSiteKey {
			out = append(out, s)
		}
	}
	return out
}

func (t *tvApp) activeCategory() (tvbox.Category, bool) {
	for _, c := range t.categories {
		if c.ID == t.catID {
			return c, true
		}
	}
	return tvbox.Category{}, false
}

func (t *tvApp) releaseExtProxy() {
	if t != nil && t.extProxyRelease != nil {
		t.extProxyRelease()
		t.extProxyRelease = nil
	}
}

func (t *tvApp) saveState() {
	if t.store != nil {
		_ = t.store.SaveState(t.state)
	}
}

func (a *app) tvModalOpen() bool {
	if a.mode != modeTVBox || a.tv == nil {
		return false
	}
	return a.tv.subDialogOpen || a.tv.siteMenuOpen || a.tv.remoteDialogOpen
}

// tvEscape closes the topmost MyTV layer: a dialog, a menu, 网页全屏, then a page.
func (a *app) tvEscape() {
	t := a.tv
	if t == nil {
		return
	}
	switch {
	case t.remoteDialogOpen:
		t.remoteDialogOpen = false
	case t.subDialogOpen:
		t.subDialogOpen = false
	case t.siteMenuOpen:
		t.siteMenuOpen = false
	case a.theater || a.fullScreen():
		a.setFullScreen(false)
	case a.tvPlayerEscape():
	default:
		a.tvPop()
	}
}

// tvEnsureSubLoaded makes sure the active subscription's config is loading or
// loaded even when MyTV is shown in the secondary split pane rather than a.mode.
func (a *app) tvEnsureSubLoaded() bool {
	t := a.ensureTV()
	if t.svc == nil {
		return false
	}
	if t.loaded != nil {
		return true
	}
	if !t.configLoading && t.configErr == "" {
		if sub, ok := t.initialSub(); ok {
			a.tvActivateSub(sub)
		}
	}
	return false
}

// tvEnsureActiveLoaded loads whatever the visible MyTV surface still lacks:
// the subscription's config, the site's home, a category page or live groups.
func (a *app) tvEnsureActiveLoaded() {
	if a.mode != modeTVBox {
		return
	}
	t := a.ensureTV()
	if t.svc == nil {
		return
	}
	// MyTV kept a 外部播放器 of its own before 设置 → 通用 held the one
	// choice (#319): one chosen there carries over once, unless 设置 has one.
	if t.state.ExternalPlayerID != "" || t.state.CustomPlayerPath != "" {
		if a.ext.id == "" {
			a.ext.id = t.state.ExternalPlayerID
			if p := t.state.CustomPlayerPath; p != "" {
				a.ext.path, a.ext.scanned = p, false
			}
		}
		t.state.ExternalPlayerID, t.state.CustomPlayerPath = "", ""
		t.saveState()
	}
	if t.loaded == nil && !t.configLoading && t.configErr == "" {
		if sub, ok := t.initialSub(); ok {
			a.tvActivateSub(sub)
		}
	}
	if top := t.top(); top != nil {
		if top.kind != tvPageSearch {
			a.tvEnsurePlayerResumed()
		}
		return
	}
	switch t.root {
	case tvRootDiscover:
		if !t.discLoaded && !t.discLoading && t.discErr == "" {
			a.tvLoadDiscover(true)
		}
		return
	case tvRootRemote:
		if _, ok := t.remoteLib(); ok && !t.remoteLoaded && !t.remoteLoading && t.remoteErr == "" {
			a.tvBrowseRemote(t.remotePath)
		}
		return
	}
	if t.loaded == nil {
		return
	}
	switch t.root {
	case tvRootVod:
		if !t.homeLoaded && !t.homeLoading && t.homeErr == "" {
			a.tvLoadHome()
		} else if t.listTID() != "" && !t.vodList.loaded && !t.vodList.loading && t.vodList.err == "" {
			a.tvLoadCategory(false)
		}
	case tvRootLive:
		if !t.liveLoaded && !t.liveLoading && t.liveErr == "" && t.liveSrc < len(t.loaded.Lives) {
			a.tvLoadLive(t.liveSrc)
		}
	}
}

// initialSub is the subscription to load on entry: the saved active one, else
// the first saved.
func (t *tvApp) initialSub() (tvbox.Subscription, bool) {
	for _, s := range t.state.Subscriptions {
		if s.ID == t.state.ActiveSubID {
			return s, true
		}
	}
	if len(t.state.Subscriptions) > 0 {
		return t.state.Subscriptions[0], true
	}
	return tvbox.Subscription{}, false
}

func (a *app) tvSelectRoot(root tvRootKind) {
	t := a.ensureTV()
	if len(t.stack) > 0 {
		a.tvStopPlayer()
		t.stack = nil
	}
	if t.root == root {
		switch root {
		case tvRootDiscover:
			a.tvLoadDiscover(true)
			return
		case tvRootRemote:
			a.tvBrowseRemote(t.remotePath)
			return
		}
	}
	if t.root == root && t.loaded != nil {
		switch root {
		case tvRootVod:
			if t.catID == "" {
				a.tvLoadHome()
			} else {
				a.tvLoadCategory(true)
			}
		case tvRootLive:
			a.tvLoadLive(t.liveSrc)
		}
		return
	}
	t.root = root
	a.tvEnsureActiveLoaded()
}

func (a *app) tvPop() {
	t := a.tv
	if t == nil || len(t.stack) == 0 {
		return
	}
	if top := t.top(); top.kind != tvPageSearch {
		a.tvStopPlayer()
	}
	t.stack = t.stack[:len(t.stack)-1]
	a.tvEnsureActiveLoaded()
}

// --- Subscriptions & config ---

func (a *app) tvOpenSubDialog() {
	t := a.ensureTV()
	t.siteMenuOpen = false
	t.subDialogOpen = true
	t.subErr = ""
	t.editUASubID, t.editUA = "", ""
}

func tvLoadSubscription(ctx context.Context, svc tvbox.Service, sub tvbox.Subscription, depot string) (*tvbox.LoadedConfig, error) {
	if loader, ok := svc.(tvbox.SubscriptionLoader); ok {
		return loader.LoadSubscription(ctx, sub, depot)
	}
	return svc.LoadConfig(ctx, sub.URL, depot)
}

// tvAddSubscription loads rawURL and only once it loads saves it as the
// active subscription: an address that does not work leaves the list and the
// subscription in use as they were, its error under the field to fix.
func (a *app) tvAddSubscription(name, rawURL string) {
	a.tvAddSubscriptionWithUA(name, rawURL, "")
}

func (a *app) tvAddSubscriptionWithUA(name, rawURL, userAgent string) {
	t := a.ensureTV()
	rawURL = strings.TrimSpace(rawURL)
	userAgent = strings.TrimSpace(userAgent)
	if rawURL == "" {
		t.subErr = "请填写订阅地址"
		return
	}
	if t.store == nil || t.svc == nil {
		t.subErr = "本地存储不可用"
		return
	}
	t.subSubmitting, t.subErr = true, ""
	svc := t.svc
	reqSub := tvbox.Subscription{Name: strings.TrimSpace(name), URL: rawURL, UserAgent: userAgent}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvConfigTimeout)
		cfg, err := tvLoadSubscription(ctx, svc, reqSub, "")
		cancel()
		if err == nil && cfg == nil {
			err = tvbox.ErrEmptySubscription
		}
		a.post(func() {
			if a.tv != t {
				return
			}
			t.subSubmitting = false
			if err != nil {
				t.subErr = tvErrorText(err)
				if errors.Is(err, fs.ErrNotExist) && !strings.Contains(rawURL, "://") {
					t.subErr = "这不是订阅地址：订阅地址一般以 http:// 或 https:// 开头"
				}
				if !t.subDialogOpen { // added from 发现's banner, with no field to show it under
					a.toast = "添加片源失败：" + t.subErr
				}
				return
			}
			sub, st, err := t.store.AddSubscriptionWithUA(strings.TrimSpace(name), rawURL, userAgent)
			if err != nil {
				t.subErr = "保存订阅失败：" + err.Error()
				return
			}
			t.state = st
			t.subName, t.subURL, t.subUA = "", "", ""
			if t.root == tvRootDiscover {
				t.root = tvRootVod
			}
			a.tvSetActiveSub(sub)
			a.tvApplyConfig(cfg, true)
		})
	}()
}

// tvUpdateSubscriptionUA saves a custom User-Agent (or clears it when empty) on
// subscription id and reloads when it is active.
func (a *app) tvUpdateSubscriptionUA(id, userAgent string) {
	t := a.ensureTV()
	if t.store == nil {
		return
	}
	sub, st, err := t.store.SetSubscriptionUserAgent(id, userAgent)
	if err != nil {
		a.toast = "更新 User-Agent 失败：" + err.Error()
		return
	}
	t.state = st
	t.editUASubID, t.editUA = "", ""
	if sub.UserAgent != "" {
		a.toast = "User-Agent 已更新"
	} else {
		a.toast = "已清除自定义 User-Agent"
	}
	if id == t.activeSubID {
		t.activeSub = sub
		a.tvResetConfig()
		a.tvLoadConfig()
	}
}

// tvLooksInline reports whether the subscription field holds a pasted config
// (名称|接口地址 lines, M3U/TXT, or JSON) rather than one URL or path.
func tvLooksInline(raw string) bool {
	if strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "[") || strings.ContainsAny(raw, "\n|｜") {
		return true
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return strings.Contains(raw, ",http://") || strings.Contains(raw, ",https://")
	}
	return false
}

// tvAddSubscriptionOrText adds what the subscription field holds: a URL or
// path as is, or pasted text validated by the client and saved in MyTV's
// folder, so it reloads like any subscription.
func (a *app) tvAddSubscriptionOrText(name, rawInput string) {
	a.tvAddSubscriptionOrTextWithUA(name, rawInput, "")
}

func (a *app) tvAddSubscriptionOrTextWithUA(name, rawInput, userAgent string) {
	t := a.ensureTV()
	raw := strings.TrimSpace(rawInput)
	userAgent = strings.TrimSpace(userAgent)
	if !tvLooksInline(raw) {
		a.tvAddSubscriptionWithUA(name, raw, userAgent)
		return
	}
	cine, dir := t.cine(), a.tvDir()
	if cine == nil || dir == "" || t.store == nil {
		t.subErr = "本地存储不可用，无法保存粘贴的配置"
		return
	}
	t.subSubmitting, t.subErr = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvConfigTimeout)
		cfg, err := cine.ParseTextConfig(ctx, raw)
		cancel()
		var file string
		if err == nil && (cfg == nil || len(cfg.Sites)+len(cfg.Lives) == 0) {
			err = tvbox.ErrEmptySubscription
		}
		if err == nil {
			file, err = tvWriteInlineConfig(dir, raw, cfg)
		}
		a.post(func() {
			if a.tv != t {
				return
			}
			t.subSubmitting = false
			if err != nil {
				t.subErr = "无法识别粘贴的配置：" + tvErrorText(err)
				return
			}
			defName := fmt.Sprintf("粘贴的配置 · %d 个站点", len(cfg.Sites))
			if len(cfg.Sites) == 0 && len(cfg.Lives) > 0 {
				defName = "粘贴的直播源"
			}
			a.tvAddSubscriptionWithUA(tvFirst(name, defName), file, userAgent)
		})
	}()
}

// tvWriteInlineConfig saves pasted config text under a content-addressed name
// so pasting the same text again finds the same subscription. Pasted M3U/TXT
// playlists and full TVBox JSON objects are stored verbatim to avoid losing
// channel groups, logos, headers, or parse rules; site lists become TVBox JSON.
func tvWriteInlineConfig(dir, raw string, cfg *tvbox.LoadedConfig) (string, error) {
	sum := sha1.Sum([]byte(raw))
	stem := "inline-" + hex.EncodeToString(sum[:6])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if len(cfg.Sites) == 0 && len(cfg.Lives) > 0 {
		file := filepath.Join(dir, stem+".m3u")
		return file, os.WriteFile(file, []byte(raw), 0o644)
	}
	if strings.HasPrefix(raw, "{") {
		file := filepath.Join(dir, stem+".json")
		return file, os.WriteFile(file, []byte(raw), 0o644)
	}
	doc := struct {
		Sites  []tvbox.Site       `json:"sites"`
		Lives  []tvbox.LiveSource `json:"lives,omitempty"`
		Parses []tvbox.ParseRule  `json:"parses,omitempty"`
		Flags  []string           `json:"flags,omitempty"`
	}{cfg.Sites, cfg.Lives, cfg.Parses, cfg.Flags}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	file := filepath.Join(dir, stem+".json")
	return file, os.WriteFile(file, data, 0o644)
}

func (a *app) tvRemoveSubscription(id string) {
	t := a.ensureTV()
	if t.store == nil {
		return
	}
	st, err := t.store.RemoveSubscription(id)
	if err != nil {
		a.toast = "删除订阅失败：" + err.Error()
		return
	}
	t.state = st
	if id != t.activeSubID {
		return
	}
	a.tvResetConfig()
	t.activeSub, t.activeSubID = tvbox.Subscription{}, ""
	if sub, ok := t.initialSub(); ok {
		a.tvActivateSub(sub)
	}
}

// tvResetConfig drops everything loaded from the active subscription.
func (a *app) tvResetConfig() {
	t := a.tv
	a.tvStopPlayer()
	t.stack = nil
	t.configGen++
	t.loaded = nil
	t.configLoading, t.configErr = false, ""
	t.diagDismissed = false
	t.siteMenuOpen = false
	t.resetSite()
	t.liveSrc = 0
	t.resetLive()
	t.probeGen++
	t.probes, t.probing = nil, false
}

func (t *tvApp) resetSite() {
	t.homeGen++
	t.homeLoading, t.homeLoaded, t.homeErr = false, false, ""
	t.categories, t.homeItems = nil, nil
	t.catID = ""
	t.folders = nil
	t.filterSel = map[string]string{}
	t.filtersOpen = false
	t.vodList.reset()
}

func (t *tvApp) resetLive() {
	t.liveGen++
	t.liveGroups = nil
	t.liveFiltered = tvLiveFilterCache{}
	t.liveLoading, t.liveLoaded, t.liveErr = false, false, ""
	t.liveGroupIdx = 0
	t.liveFilter = ""
	t.liveList = ui.ListState{}
}

// tvActivateSub makes sub the active subscription and loads its config.
func (a *app) tvActivateSub(sub tvbox.Subscription) {
	a.tvSetActiveSub(sub)
	a.tvLoadConfig()
}

// tvSetActiveSub makes sub the active subscription, dropping what another
// one loaded.
func (a *app) tvSetActiveSub(sub tvbox.Subscription) {
	t := a.ensureTV()
	if sub.ID != t.activeSubID || sub.URL != t.activeSub.URL || sub.UserAgent != t.activeSub.UserAgent {
		a.tvResetConfig()
	}
	t.activeSub, t.activeSubID = sub, sub.ID
	if t.state.ActiveSubID != sub.ID {
		t.state.ActiveSubID = sub.ID
		t.state.ActiveDepotURL = ""
		t.saveState()
	}
}

func (a *app) tvSelectDepot(url string) {
	t := a.ensureTV()
	if url == t.state.ActiveDepotURL && t.loaded != nil {
		return
	}
	a.tvResetConfig()
	t.state.ActiveDepotURL = url
	t.saveState()
	a.tvLoadConfig()
}

// tvRefreshConfig reloads the active subscription from its URL.
func (a *app) tvRefreshConfig() {
	t := a.ensureTV()
	if t.activeSub.URL == "" {
		return
	}
	a.tvResetConfig()
	a.tvLoadConfig()
}

func (a *app) tvLoadConfig() {
	t := a.tv
	if t == nil || t.svc == nil || t.activeSub.URL == "" {
		return
	}
	t.configGen++
	gen := t.configGen
	t.configLoading, t.configErr = true, ""
	svc, sub, depot := t.svc, t.activeSub, t.state.ActiveDepotURL
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvConfigTimeout)
		cfg, err := tvLoadSubscription(ctx, svc, sub, depot)
		cancel()
		a.post(func() {
			if a.tv != t || t.configGen != gen {
				return
			}
			t.configLoading = false
			if err == nil && cfg == nil {
				err = tvbox.ErrEmptySubscription
			}
			if err != nil {
				t.configErr = tvErrorText(err)
				t.subErr = t.configErr
				return
			}
			a.tvApplyConfig(cfg, false)
		})
	}()
}

// tvApplyConfig shows cfg, the active subscription's config, superseding a
// load under way: its depot and first visible site, then what waited for it
// (a search, a history entry). added is a subscription just added, which
// closes the dialog and opens 直播 when it has nothing else.
func (a *app) tvApplyConfig(cfg *tvbox.LoadedConfig, added bool) {
	t := a.tv
	t.configGen++
	t.configLoading, t.configErr = false, ""
	t.loaded = cfg
	a.tvSyncSavedPanCookies()
	if added && len(cfg.Depots) <= 1 {
		t.subDialogOpen = false
	}
	if added && len(t.sites()) == 0 && len(cfg.Lives) > 0 && t.root == tvRootVod {
		t.root = tvRootLive
	}
	if cfg.ActiveDepot != "" && cfg.ActiveDepot != t.state.ActiveDepotURL {
		t.state.ActiveDepotURL = cfg.ActiveDepot
		t.saveState()
	}
	key := t.state.ActiveSiteKey
	if _, ok := t.site(key); !ok {
		key = ""
		for _, s := range t.sites() {
			if s.Hide == 0 {
				key = s.Key
				break
			}
		}
	}
	t.activeSiteKey = key
	if q := t.pendingSearch; q != "" {
		t.pendingSearch = ""
		a.tvSearch(q)
		return
	}
	if req := t.pendingOpen; req != nil {
		t.pendingOpen = nil
		if _, ok := t.site(req.siteKey); ok {
			a.tvOpenVodAt(req.siteKey, req.vod, req.epIdx, req.route, req.progress)
			return
		}
		a.toast = "订阅中找不到这部影片的站点"
	}
	a.tvEnsureActiveLoaded()
}

// tvSelectSite switches 片库 to another site of the subscription.
func (a *app) tvSelectSite(key string) {
	t := a.ensureTV()
	t.siteMenuOpen = false
	if _, ok := t.site(key); !ok {
		return
	}
	if len(t.stack) > 0 {
		a.tvStopPlayer()
		t.stack = nil
	}
	t.root = tvRootVod
	if key == t.activeSiteKey && t.homeLoaded {
		return
	}
	t.activeSiteKey = key
	t.state.ActiveSiteKey = key
	t.saveState()
	t.resetSite()
	a.tvEnsureActiveLoaded()
}

// --- 片库: home, categories & filters ---

func (a *app) tvLoadHome() {
	t := a.tv
	if t == nil || t.svc == nil {
		return
	}
	site, ok := t.activeSite()
	if !ok {
		return
	}
	t.homeGen++
	gen := t.homeGen
	t.homeLoading, t.homeErr = true, ""
	svc := t.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvSiteTimeout(site, true))
		res, err := svc.Home(ctx, site)
		cancel()
		a.post(func() {
			if a.tv != t || t.homeGen != gen {
				return
			}
			t.homeLoading = false
			if err != nil {
				t.homeErr = tvErrorText(err)
				return
			}
			if res == nil {
				res = &tvbox.HomeResult{}
			}
			t.homeLoaded = true
			t.categories = res.Categories
			t.homeItems = tvTagSite(res.Items, site)
			if _, ok := t.activeCategory(); !ok {
				t.catID = ""
			}
			if t.catID == "" && len(t.homeItems) == 0 && len(t.categories) > 0 {
				t.catID = t.categories[0].ID
			}
			if t.catID != "" {
				a.tvLoadCategory(true)
			}
		})
	}()
}

// tvSelectCategory shows one category ("" for 推荐), with its filters cleared.
func (a *app) tvSelectCategory(id string) {
	t := a.ensureTV()
	if t.catID == id && len(t.folders) == 0 {
		return
	}
	t.catID, t.folders = id, nil
	t.filterSel = map[string]string{}
	t.vodList.reset()
	if id != "" {
		a.tvLoadCategory(true)
	}
}

func (a *app) tvSelectFilter(key, value string) {
	t := a.ensureTV()
	if t.filterSel[key] == value {
		return
	}
	t.filterSel[key] = value
	a.tvLoadCategory(true)
}

// tvFilterQuery is the selection sent to the site: chosen, non-empty values.
func (t *tvApp) tvFilterQuery() map[string]string {
	out := map[string]string{}
	for k, v := range t.filterSel {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// listTID is the category the grid lists: the innermost open folder, else
// the chosen category.
func (t *tvApp) listTID() string {
	if n := len(t.folders); n > 0 {
		return t.folders[n-1].ID
	}
	return t.catID
}

// tvOpenFolder lists folder v of site siteKey in 片库, as TVBox does for an
// item tagged folder, such as a directory of an AList site.
func (a *app) tvOpenFolder(siteKey string, v tvbox.Vod) {
	t := a.ensureTV()
	if t.root != tvRootVod || len(t.stack) > 0 || siteKey != t.activeSiteKey {
		a.tvSelectSite(siteKey)
	}
	t.folders = append(t.folders, v)
	a.tvLoadCategory(true)
}

// tvFolderUp goes back to the first n open folders; 0 is the category itself.
func (a *app) tvFolderUp(n int) {
	t := a.ensureTV()
	if n < 0 || n >= len(t.folders) {
		return
	}
	t.folders = t.folders[:n]
	a.tvLoadCategory(true)
}

func (a *app) tvLoadCategory(reset bool) {
	t := a.tv
	if t == nil || t.svc == nil || t.listTID() == "" {
		return
	}
	site, ok := t.activeSite()
	if !ok {
		return
	}
	l := t.vodList
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading, l.err = true, ""
	gen, page, tid, filters, svc := l.gen, l.page, t.listTID(), t.tvFilterQuery(), t.svc
	if len(t.folders) > 0 {
		filters = nil // a folder is not the category its filters belong to
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvSiteTimeout(site, false))
		res, err := svc.Category(ctx, site, tid, page, filters)
		cancel()
		a.post(func() {
			if a.tv != t || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = tvErrorText(err)
				return
			}
			if res == nil {
				res = &tvbox.PageResult{}
			}
			l.loaded = true
			added := l.appendUnique(tvTagSite(res.Items, site))
			l.page++
			l.hasMore = added > 0 && (res.HasMore || (res.PageCount > 0 && page < res.PageCount))
		})
	}()
}

// tvTagSite fills in each item's site, which a site's own answers leave out.
func tvTagSite(items []tvbox.Vod, site tvbox.Site) []tvbox.Vod {
	out := make([]tvbox.Vod, len(items))
	for i, v := range items {
		if v.SiteKey == "" {
			v.SiteKey = site.Key
		}
		if v.SiteName == "" {
			v.SiteName = site.Name
		}
		out[i] = v
	}
	return out
}

// --- 聚合搜索 ---

func (a *app) tvSearch(q string) {
	t := a.ensureTV()
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	a.query = q
	if a.hub != nil {
		a.hub.RecordSearch(q, hub.TVBox)
	}
	if t.store != nil {
		if st, err := t.store.AddSearchHistory(q); err == nil {
			t.state = st
		}
	}
	if top := t.top(); top != nil && top.kind != tvPageSearch {
		a.tvStopPlayer()
		t.stack = t.stack[:len(t.stack)-1]
	}
	p := t.top()
	if p == nil {
		p = &tvPage{kind: tvPageSearch}
		t.stack = append(t.stack, p)
	}
	p.title = "搜索 · " + q
	// A new state rather than the old one cleared: a poster right-clicked in
	// the results searches while their list is still building from it.
	if old := p.search; old != nil {
		old.gen++ // its searches still running drop their results
	}
	s := &tvSearchState{query: q, mergedMode: true}
	p.search = s
	gen := s.gen
	sites := t.searchSites(tvSearchMaxSites)
	var libs []tvbox.RemoteLibrary
	cine := t.cine()
	if cine != nil {
		libs = t.state.Libraries
	}
	s.total = len(sites) + len(libs)
	if s.total == 0 || t.svc == nil {
		return
	}
	s.running = true
	svc := t.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvSearchTimeout)
		defer cancel()
		var wg sync.WaitGroup
		if len(sites) > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				svc.SearchSites(ctx, sites, q, func(h tvbox.SearchHit) {
					a.post(func() {
						if a.tv != t || s.gen != gen {
							return
						}
						s.done++
						if len(h.Items) > 0 {
							site := tvbox.Site{Key: h.SiteKey, Name: h.SiteName}
							h.Items = tvTagSite(h.Items, site)
							s.hits = append(s.hits, h)
						}
					})
				})
			}()
		}
		for _, lib := range libs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				entries, err := cine.SearchRemote(ctx, lib, q)
				h := tvRemoteHit(lib, entries, err)
				a.post(func() {
					if a.tv == t && s.gen == gen {
						s.done++
						if len(h.Items) > 0 {
							s.remoteHits = append(s.remoteHits, h)
						}
					}
				})
			}()
		}
		wg.Wait()
		a.post(func() {
			if a.tv == t && s.gen == gen {
				s.running = false
				s.done = s.total
			}
		})
	}()
}

// tvForgetSearch removes q from the search history, or all of it when q is "".
func (a *app) tvForgetSearch(q string) {
	t := a.ensureTV()
	if t.store == nil {
		return
	}
	var st tvbox.State
	var err error
	if q == "" {
		st, err = t.store.ClearSearchHistory()
	} else {
		st, err = t.store.RemoveSearchHistory(q)
	}
	if err != nil {
		a.toast = "保存失败：" + err.Error()
		return
	}
	t.state = st
}

// --- 发现 ---

func tvDiscoverKey(it tvbox.DiscoverItem) string {
	return it.Source + "\x1f" + tvFirst(it.ID, it.Title)
}

// tvLoadDiscover loads the next page of the active shelf, or the picks for
// the active mood; reset starts over.
func (a *app) tvLoadDiscover(reset bool) {
	t := a.tv
	if t == nil {
		return
	}
	cine := t.cine()
	if cine == nil {
		t.discErr = "当前客户端不支持发现页"
		return
	}
	if reset {
		t.discGen++
		t.discItems, t.discSeen = nil, map[string]bool{}
		t.discPage, t.discHasMore = 1, true
		t.discLoaded, t.discLoading, t.discErr = false, false, ""
	}
	if t.discLoading || !t.discHasMore {
		return
	}
	t.discLoading = true
	gen, page, cat, mood, key := t.discGen, t.discPage, t.discCatID, t.discMood, t.state.TMDBKey
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvRequestTimeout)
		defer cancel()
		var items []tvbox.DiscoverItem
		var more bool
		var err error
		if mood == "" {
			items, more, err = cine.Discover(ctx, cat, page, key)
		} else { // the client expands a mood into its shelf and keywords
			items, err = cine.SearchDiscover(ctx, mood, key)
		}
		a.post(func() {
			if a.tv != t || t.discGen != gen {
				return
			}
			t.discLoading = false
			if err != nil {
				t.discErr = tvErrorText(err)
				return
			}
			if page == 1 { // here, not on click: a retry runs inside the list
				t.discList = ui.ListState{}
				if t.store != nil {
					items = tvbox.RankDiscoverItems(items, t.store.History(), t.store.Favorites(), t.state.SearchHistory)
				}
			}
			t.discLoaded = true
			added := 0
			for _, it := range items {
				if k := tvDiscoverKey(it); !t.discSeen[k] {
					t.discSeen[k] = true
					t.discItems = append(t.discItems, it)
					added++
				}
			}
			t.discPage++
			t.discHasMore = more && added > 0
		})
	}()
}

func (a *app) tvSelectDiscoverCat(id string) {
	t := a.ensureTV()
	if t.discCatID == id && t.discMood == "" && t.discErr == "" {
		return
	}
	t.discCatID, t.discMood = id, ""
	a.tvLoadDiscover(true)
}

// tvPickMood shows a mood's picks; picking the active mood again goes back to
// the shelf.
func (a *app) tvPickMood(m tvbox.MoodPreset) {
	t := a.ensureTV()
	t.discMood = onOff(t.discMood == m.Label, "", m.Label)
	a.tvLoadDiscover(true)
}

func tvTMDBHintKey(title string, isTV bool) string {
	clean, season, _ := tvbox.ParseVodTitle(title)
	if clean == "" {
		clean = title
	}
	if season > 0 {
		isTV = true
	}
	norm := tvbox.NormalizeTitle(clean)
	if norm == "" {
		return ""
	}
	return fmt.Sprintf("%s|%t", norm, isTV)
}

func (t *tvApp) rememberTMDBHint(item tvbox.DiscoverItem) {
	if t == nil || !strings.EqualFold(item.Source, "tmdb") || strings.TrimSpace(item.ID) == "" {
		return
	}
	key := tvTMDBHintKey(item.Title, item.IsTV)
	if key == "" {
		return
	}
	if t.tmdbHints == nil {
		t.tmdbHints = make(map[string]tvbox.DiscoverItem)
	}
	t.tmdbHints[key] = item
}

func (t *tvApp) lookupTMDBHint(title, year string, isTV bool) *tvbox.EveryfilmMeta {
	if t == nil || len(t.tmdbHints) == 0 {
		return nil
	}
	_, season, parsedYear := tvbox.ParseVodTitle(title)
	if year == "" {
		year = parsedYear
	}
	if season > 0 {
		isTV = true
	}
	item, ok := t.tmdbHints[tvTMDBHintKey(title, isTV)]
	if !ok {
		return nil
	}
	if !isTV && len(year) >= 4 && len(item.Year) >= 4 {
		y1, err1 := strconv.Atoi(year[:4])
		y2, err2 := strconv.Atoi(item.Year[:4])
		if err1 == nil && err2 == nil && (y1-y2 > 1 || y2-y1 > 1) {
			return nil
		}
	}
	typ := "movie"
	if item.IsTV {
		typ = "tv"
	}
	return &tvbox.EveryfilmMeta{
		Type:   typ,
		Title:  strings.TrimSpace(item.Title),
		Year:   strings.TrimSpace(item.Year),
		Rating: strings.TrimSpace(item.Score),
		TMDBID: strings.TrimSpace(item.ID),
	}
}

// tvOpenDiscoverItem searches every source for a 发现 title; with no source
// yet it opens 订阅管理 and searches once one is added.
func (a *app) tvOpenDiscoverItem(item tvbox.DiscoverItem) {
	t := a.ensureTV()
	title := strings.TrimSpace(item.Title)
	if title == "" {
		return
	}
	if strings.EqualFold(item.Source, "tmdb") && strings.TrimSpace(item.ID) != "" {
		t.rememberTMDBHint(item)
	}
	if !t.hasSources() {
		t.pendingSearch = title
		a.tvOpenSubDialog()
		a.toast = "先添加一个片源，就能直接搜索播放「" + title + "」"
		return
	}
	if t.loaded == nil && t.configLoading && len(t.state.Libraries) == 0 {
		t.pendingSearch = title
		a.toast = "订阅载入中，稍后自动搜索「" + title + "」"
		return
	}
	a.query = title
	a.tvSearch(title)
	a.toast = "正在全部片源中搜索「" + title + "」"
}

// --- 网盘 (OpenList / WebDAV) ---

// remoteLib is the library 网盘 shows: the chosen one, else the first.
func (t *tvApp) remoteLib() (tvbox.RemoteLibrary, bool) {
	for _, l := range t.state.Libraries {
		if l.ID == t.remoteLibID {
			return l, true
		}
	}
	if len(t.state.Libraries) > 0 {
		return t.state.Libraries[0], true
	}
	return tvbox.RemoteLibrary{}, false
}

func (t *tvApp) libraryByID(id string) (tvbox.RemoteLibrary, bool) {
	for _, l := range t.state.Libraries {
		if l.ID == id {
			return l, true
		}
	}
	return tvbox.RemoteLibrary{}, false
}

func (a *app) tvSelectRemoteLib(id string) {
	t := a.ensureTV()
	if _, ok := t.libraryByID(id); !ok {
		return
	}
	t.remoteLibID = id
	t.remoteSearchQuery = ""
	a.tvBrowseRemote("")
}

// tvBrowseRemote lists dir, a path on the server, of the active library; ""
// is the library's root folder.
func (a *app) tvBrowseRemote(dir string) {
	t := a.ensureTV()
	lib, ok := t.remoteLib()
	cine := t.cine()
	if !ok || cine == nil {
		return
	}
	dir = path.Clean("/" + tvFirst(dir, lib.RootPath))
	t.remoteGen++
	gen := t.remoteGen
	t.remoteLibID, t.remotePath = lib.ID, dir
	t.remoteLoading, t.remoteErr, t.remoteSearchActive = true, "", false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvRequestTimeout)
		entries, err := cine.BrowseRemote(ctx, lib, dir)
		cancel()
		a.post(func() { a.tvFinishRemote(t, gen, entries, err) })
	}()
}

// tvSearchRemote searches the active library's file names; an empty query
// goes back to the folder.
func (a *app) tvSearchRemote(q string) {
	t := a.ensureTV()
	q = strings.TrimSpace(q)
	lib, ok := t.remoteLib()
	cine := t.cine()
	if !ok || cine == nil {
		return
	}
	if q == "" {
		a.tvBrowseRemote(t.remotePath)
		return
	}
	t.remoteGen++
	gen := t.remoteGen
	t.remoteLoading, t.remoteErr, t.remoteSearchActive = true, "", true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvSearchTimeout)
		entries, err := cine.SearchRemote(ctx, lib, q)
		cancel()
		a.post(func() { a.tvFinishRemote(t, gen, entries, err) })
	}()
}

func (a *app) tvFinishRemote(t *tvApp, gen int, entries []tvbox.RemoteEntry, err error) {
	if a.tv != t || t.remoteGen != gen {
		return
	}
	t.remoteLoading = false
	if err != nil {
		t.remoteErr = tvErrorText(err)
		return
	}
	t.remoteLoaded, t.remoteEntries = true, entries
	t.remoteList = ui.ListState{} // here, not on click: the click runs inside the list
}

func (a *app) tvOpenRemoteDialog() {
	t := a.ensureTV()
	t.siteMenuOpen = false
	t.remoteDialogOpen = true
	t.remErr = ""
	if t.remRoot == "" {
		t.remRoot = "/"
	}
}

// tvAddRemoteLib saves the 添加网盘 form as a library and opens it in 网盘.
func (a *app) tvAddRemoteLib() {
	t := a.ensureTV()
	u := strings.TrimRight(strings.TrimSpace(t.remURL), "/")
	if u != "" && !strings.Contains(u, "://") {
		u = "http://" + u
	}
	switch {
	case u == "":
		t.remErr = "请填写服务器地址"
		return
	case !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://"):
		t.remErr = "服务器地址需要以 http:// 或 https:// 开头"
		return
	case t.store == nil || t.cine() == nil:
		t.remErr = "本地存储不可用"
		return
	}
	kind := onOff(t.remKind == tvbox.RemoteWebDAV, tvbox.RemoteWebDAV, tvbox.RemoteOpenList)
	lib := tvbox.RemoteLibrary{
		Name:     tvFirst(t.remName, kind.Label()+" · "+tvHost(u)),
		Kind:     kind,
		BaseURL:  u,
		Username: strings.TrimSpace(t.remUser),
		Password: t.remPass,
		Token:    onOff(kind == tvbox.RemoteOpenList, strings.TrimSpace(t.remToken), ""),
		RootPath: tvFirst(t.remRoot, "/"),
	}
	t.remSubmitting, t.remErr = true, ""
	cine := t.cine()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvRequestTimeout)
		_, err := cine.BrowseRemote(ctx, lib, "")
		cancel()
		a.post(func() {
			t.remSubmitting = false
			if a.tv != t || !t.remoteDialogOpen { // closed while connecting: given up on
				return
			}
			if err != nil {
				t.remErr = "连不上这个网盘：" + tvErrorText(err)
				return
			}
			a.tvSaveRemoteLib(lib)
		})
	}()
}

// tvSaveRemoteLib saves lib, a library whose root folder just listed, and
// opens it in 网盘.
func (a *app) tvSaveRemoteLib(lib tvbox.RemoteLibrary) {
	t := a.tv
	lib, st, err := t.store.AddLibrary(lib)
	if err != nil {
		t.remErr = "保存网盘失败：" + err.Error()
		return
	}
	t.state = st
	t.remName, t.remURL, t.remUser, t.remPass, t.remToken, t.remRoot, t.remErr = "", "", "", "", "", "/", ""
	t.remoteDialogOpen, t.subDialogOpen = false, false
	a.toast = "已添加网盘「" + lib.Name + "」"
	if q := t.pendingSearch; q != "" {
		t.pendingSearch = ""
		a.tvSearch(q)
		return
	}
	if len(t.stack) > 0 {
		a.tvStopPlayer()
		t.stack = nil
	}
	t.root = tvRootRemote
	a.tvSelectRemoteLib(lib.ID)
}

func (a *app) tvRemoveRemoteLib(id string) {
	t := a.ensureTV()
	if t.store == nil {
		return
	}
	st, err := t.store.RemoveLibrary(id)
	if err != nil {
		a.toast = "删除网盘失败：" + err.Error()
		return
	}
	t.state = st
	if id != t.remoteLibID && t.remoteLibID != "" {
		return
	}
	t.remoteGen++
	t.remoteLibID, t.remotePath, t.remoteEntries = "", "", nil
	t.remoteLoading, t.remoteLoaded, t.remoteErr, t.remoteSearchActive = false, false, "", false
	a.tvEnsureActiveLoaded()
}

func tvHost(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	h, _, _ := strings.Cut(u, "/")
	return h
}

// tvRemoteHit is one library's search answer as a search hit: its video
// files as VODs keyed by path under the library's remote: site key.
func tvRemoteHit(lib tvbox.RemoteLibrary, entries []tvbox.RemoteEntry, err error) tvbox.SearchHit {
	h := tvbox.SearchHit{SiteKey: tvRemotePrefix + lib.ID, SiteName: lib.Name}
	if err != nil {
		h.Err = err.Error()
	}
	for _, e := range entries {
		if !e.IsDir {
			h.Items = append(h.Items, tvRemoteVod(lib, e))
		}
	}
	return h
}

func tvRemoteVod(lib tvbox.RemoteLibrary, e tvbox.RemoteEntry) tvbox.Vod {
	name := tvFirst(e.Name, path.Base(e.Path))
	return tvbox.Vod{
		SiteKey:  tvRemotePrefix + lib.ID,
		SiteName: lib.Name,
		ID:       e.Path,
		Title:    strings.TrimSuffix(name, path.Ext(name)),
		CoverURL: e.CoverURL,
		Remarks:  tvJoin(tvFileExt(name), tvHumanSize(e.Size)),
		TypeName: lib.Kind.Label(),
	}
}

func tvFileExt(name string) string { return strings.ToUpper(strings.TrimPrefix(path.Ext(name), ".")) }

func tvHumanSize(n int64) string {
	if n <= 0 {
		return ""
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

// --- 一键测速 ---

// tvProbeSites measures every site of the subscription, filling probes as
// each one answers.
func (a *app) tvProbeSites() {
	t := a.ensureTV()
	cine := t.cine()
	sites := t.sites()
	if cine == nil || len(sites) == 0 || t.probing {
		return
	}
	t.probeGen++
	gen := t.probeGen
	t.probes, t.probing = map[string]tvbox.SiteProbe{}, true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvProbeTimeout)
		cine.ProbeSites(ctx, sites, func(p tvbox.SiteProbe) {
			a.post(func() {
				if a.tv == t && t.probeGen == gen {
					t.probes[p.SiteKey] = p
				}
			})
		})
		cancel()
		a.post(func() {
			if a.tv == t && t.probeGen == gen {
				t.probing = false
				for _, s := range sites {
					if _, ok := t.probes[s.Key]; !ok {
						t.probes[s.Key] = tvbox.SiteProbe{SiteKey: s.Key, SiteName: s.Name, Err: "timeout"}
					}
				}
			}
		})
	}()
}

// fastestProbe is the index among hits of the fastest reachable probed site,
// or -1 when none was probed.
func (t *tvApp) fastestProbe(hits []tvbox.Vod) int {
	best, bestMs := -1, 0
	for i, v := range hits {
		if p, ok := t.probes[v.SiteKey]; ok && p.OK && (best < 0 || p.LatencyMs < bestMs) {
			best, bestMs = i, p.LatencyMs
		}
	}
	return best
}

// --- 高级设置 ---

func (a *app) tvToggleFilterAds() {
	t := a.ensureTV()
	if t.store == nil {
		return
	}
	on := !t.state.AdsFiltered()
	st, err := t.store.SetFilterAds(on)
	if err != nil {
		a.toast = "保存失败：" + err.Error()
		return
	}
	t.state = st
	a.toast = onOff(on, "已开启 HLS 去广告，下一集起生效", "已关闭 HLS 去广告")
}

func (a *app) tvSaveTMDBKey(raw string) {
	t := a.ensureTV()
	if t.store == nil {
		return
	}
	key := strings.TrimSpace(raw)
	st, err := t.store.SetTMDBKey(key)
	if err != nil {
		a.toast = "保存失败：" + err.Error()
		return
	}
	t.state = st
	t.tmdbDraft, t.tmdbEdited = key, false
	a.toast = onOff(key == "", "已清除 TMDB Key，发现页使用豆瓣热门", "已保存 TMDB Key")
	t.discLoaded, t.discErr = false, ""
	if t.root == tvRootDiscover && len(t.stack) == 0 {
		a.tvLoadDiscover(true)
	}
}

// tvTestTMDBKey checks raw against TMDB without saving it; the verdict shows
// under the key field.
func (a *app) tvTestTMDBKey(raw string) {
	t := a.ensureTV()
	key := strings.TrimSpace(raw)
	t.tmdbTestGen++
	t.tmdbTestKey, t.tmdbTesting, t.tmdbTestOK, t.tmdbTestMsg = key, false, false, ""
	extra := t.extra()
	switch {
	case key == "":
		t.tmdbTestMsg = "请先填写 TMDB Key"
		return
	case extra == nil:
		t.tmdbTestMsg = "当前客户端不支持测试 TMDB Key"
		return
	}
	t.tmdbTesting = true
	gen := t.tmdbTestGen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvRequestTimeout)
		msg, err := extra.TestTMDBKey(ctx, key)
		cancel()
		a.post(func() {
			if a.tv != t || t.tmdbTestGen != gen {
				return
			}
			t.tmdbTesting = false
			if err != nil {
				t.tmdbTestMsg = "✗ " + tvErrorText(err)
				return
			}
			t.tmdbTestOK, t.tmdbTestMsg = true, "✓ "+strings.TrimPrefix(tvFirst(msg, "Key 可用"), "✓ ")
		})
	}()
}

// --- 安卓源引擎（T3 单机）---

const (
	tvCompanionStartTimeout   = 30 * time.Second
	tvCompanionInstallTimeout = 10 * time.Minute
)

// compReady reports whether the engine can serve type-3 sites once asked.
func compReady(st tvbox.CompanionStatus) bool {
	return st.Running || (st.Installed && (st.JavaPath != "" || st.BaseURL != ""))
}

// tvCompanionDone records an engine action's verdict and, when the engine can
// now serve type-3 sites, hot-reloads the active subscription, current site,
// search page, or failed player so changes take effect without restarting the app.
func (a *app) tvCompanionDone(t *tvApp, st tvbox.CompanionStatus, ok bool, msg string, reload bool) {
	t.compStatus, t.compPolled = st, time.Now()
	t.compOK, t.compMsg = ok, msg
	a.toast = msg
	if ok && reload && compReady(st) {
		t.resetSite()
		if top := t.top(); top != nil && top.kind == tvPageSearch && top.search != nil && top.search.query != "" {
			t.pendingSearch = top.search.query
		}
		if t.activeSub.URL != "" {
			a.tvLoadConfig()
		} else if q := t.pendingSearch; q != "" {
			t.pendingSearch = ""
			a.tvSearch(q)
		}
		if tp := t.player; tp.failed() {
			a.tvRetry(tp)
		}
	}
}

// tvRefreshCompanion re-detects the engine with the saved paths.
func (a *app) tvRefreshCompanion() {
	t := a.ensureTV()
	cs := t.companion()
	if cs == nil || t.compInstallBusy {
		return
	}
	dir, javaPath, extURL := a.tvEffectiveCompanionConfig(t)
	st := cs.ConfigureCompanion(dir, javaPath, extURL)
	t.compLatestChecked = false
	t.compStatus, t.compPolled = st, time.Now()
	t.compOK, t.compMsg = st.Err == "", onOff(st.Err == "", "已重新探测安卓源引擎", "")
}

// tvCompanionRun runs one engine action off the UI thread; the busy flag
// blocks a second click until it reports back.
func (a *app) tvCompanionRun(run func(cs tvbox.CompanionService) (tvbox.CompanionStatus, error), okMsg, failMsg string, reload bool) {
	t := a.ensureTV()
	cs := t.companion()
	if cs == nil || t.compBusy || t.compInstallBusy {
		return
	}
	t.compBusy, t.compMsg = true, ""
	go func() {
		st, err := run(cs)
		a.post(func() {
			if a.tv != t {
				return
			}
			t.compBusy = false
			if err != nil {
				a.tvCompanionDone(t, st, false, failMsg+"："+tvErrorText(err), false)
				return
			}
			a.tvCompanionDone(t, st, true, okMsg, reload)
		})
	}()
}

func (a *app) tvStartCompanion() {
	a.tvCompanionRun(func(cs tvbox.CompanionService) (tvbox.CompanionStatus, error) {
		ctx, cancel := context.WithTimeout(context.Background(), tvCompanionStartTimeout)
		defer cancel()
		st, err := cs.StartCompanion(ctx)
		if err != nil {
			st = cs.CompanionStatus()
		}
		return st, err
	}, "安卓源引擎已启动", "启动失败", true)
}

func (a *app) tvStopCompanion() {
	if t := a.tv; t != nil {
		t.compDialogs, t.compHint = nil, ""
	}
	a.tvCompanionRun(func(cs tvbox.CompanionService) (tvbox.CompanionStatus, error) {
		err := cs.StopCompanion()
		return cs.CompanionStatus(), err
	}, "安卓源引擎已停止", "停止失败", false)
}

func (t *tvApp) companionUI() tvbox.CompanionUIService {
	if t == nil || t.svc == nil {
		return nil
	}
	u, _ := t.svc.(tvbox.CompanionUIService)
	return u
}

// tvStartCompanionUI starts a single background long-poller for the T3
// companion's /ui/events bridge (QR scan login dialogs, netdisk pickers, toasts).
func (a *app) tvStartCompanionUI() {
	t := a.tv
	if t == nil || t.compUIStarted {
		return
	}
	uis := t.companionUI()
	if uis == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.compUIStarted = true
	t.compUICancel = cancel
	go func() {
		var cursor int64
		for ctx.Err() == nil {
			pctx, pcancel := context.WithTimeout(ctx, 20*time.Second)
			resp, err := uis.CompanionUIEvents(pctx, cursor, 15000)
			pcancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil || resp == nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(1200 * time.Millisecond):
				}
				continue
			}
			if resp.Reset {
				cursor = 0
			}
			if resp.Cursor > cursor {
				cursor = resp.Cursor
			}
			if len(resp.Events) == 0 {
				continue
			}
			events := resp.Events
			a.post(func() {
				if a.tv != t {
					return
				}
				for _, ev := range events {
					a.tvApplyCompanionUIEvent(t, ev)
				}
			})
		}
	}()
}

// tvCompDialog is an Android dialog a T3 spider has open (or a FongMi JSON
// action dialog synthesized from Spider.action()), its images decoded and
// EditText inputs tracked across frames.
type tvCompDialog struct {
	d            *tvbox.CompanionUIDialog
	imgs         map[int]*ui.Bitmap
	inputs       map[int]string
	serverInputs map[int]string
	handles      map[int]*ui.Handle
	scroll       ui.ScrollState
	actionSite   tvbox.Site
	actionJSON   *tvbox.SpiderActionPayload
}

// qr reports whether the dialog shows a picture, which spiders only do for a
// code to scan.
func (d *tvCompDialog) qr() bool { return d != nil && len(d.imgs) > 0 }

// topDialog is the dialog that shows, nil when none is open.
func (t *tvApp) topDialog() *tvCompDialog {
	if len(t.compDialogs) == 0 {
		return nil
	}
	return t.compDialogs[len(t.compDialogs)-1]
}

func (t *tvApp) dialogByID(id int) *tvCompDialog {
	for _, dlg := range t.compDialogs {
		if dlg != nil && dlg.d != nil && dlg.d.ID == id {
			return dlg
		}
	}
	return nil
}

// tvDropDialog forgets dialog id, uncovering the one under it. With none
// left the scan hint goes too, and a player that sent the user to log in plays
// again.
func (a *app) tvDropDialog(t *tvApp, id int) {
	t.compDialogs = slices.DeleteFunc(t.compDialogs, func(d *tvCompDialog) bool { return d == nil || d.d == nil || d.d.ID == id })
	if len(t.compDialogs) > 0 {
		return
	}
	t.compHint, t.netdiskWant = "", ""
	if tp := t.netdiskFor; tp != nil {
		t.netdiskFor = nil
		if t.player == tp {
			a.tvAfterPanLogin(tp)
		}
	}
}

func tvSyncDialogInputs(dlg *tvCompDialog, node *tvbox.CompanionUINode) {
	if dlg == nil || node == nil {
		return
	}
	if node.Kind == "input" {
		if dlg.inputs == nil {
			dlg.inputs = map[int]string{}
		}
		if dlg.serverInputs == nil {
			dlg.serverInputs = map[int]string{}
		}
		if dlg.handles == nil {
			dlg.handles = map[int]*ui.Handle{}
		}
		if _, exists := dlg.inputs[node.ID]; !exists {
			dlg.inputs[node.ID] = node.Text
			dlg.serverInputs[node.ID] = node.Text
		} else if node.Text != dlg.serverInputs[node.ID] {
			// Reflect remote edits pushed by the spider (e.g. phone QR input).
			dlg.inputs[node.ID] = node.Text
			dlg.serverInputs[node.ID] = node.Text
		}
		if _, ok := dlg.handles[node.ID]; !ok {
			dlg.handles[node.ID] = &ui.Handle{}
		}
	}
	for _, ch := range node.Children {
		tvSyncDialogInputs(dlg, ch)
	}
}

func tvDialogInputsPayload(dlg *tvCompDialog) map[string]string {
	if dlg == nil || len(dlg.inputs) == 0 {
		return nil
	}
	out := make(map[string]string, len(dlg.inputs))
	for id, val := range dlg.inputs {
		out[strconv.Itoa(id)] = val
	}
	return out
}

// tvNodeText collects all visible text inside a dialog node tree, skipping
// decorative chevrons so clickable group rows get clean labels and matching.
func tvNodeText(n *tvbox.CompanionUINode) string {
	if n == nil {
		return ""
	}
	var parts []string
	var walk func(*tvbox.CompanionUINode)
	walk = func(cur *tvbox.CompanionUINode) {
		if cur == nil {
			return
		}
		if s := strings.TrimSpace(cur.Text); s != "" && s != "›" && s != ">" {
			parts = append(parts, s)
		}
		for _, ch := range cur.Children {
			walk(ch)
		}
	}
	walk(n)
	return strings.Join(parts, " ")
}

// tvPanAliases are the names spiders such as 饭太硬's and FishConfig give each netdisk.
var tvPanAliases = [][]string{
	{"夸克", "夸父", "QUARK"},
	{"UC", "优汐"},
	{"百度", "嘟嘟", "BAIDU"},
	{"阿里", "阿狸", "ALI"},
	{"115", "PAN115"},
	{"天翼", "189", "TIANYI"},
	{"移动", "139", "YIDONG"},
	{"迅雷", "XUNLEI"},
	{"123", "PAN123"},
	{"光鸭", "GUANGYA"},
}

func tvMatchesPanApp(text, app string) bool {
	upperApp := strings.ToUpper(strings.TrimSpace(app))
	upperTxt := strings.ToUpper(text)
	if upperApp == "" || upperTxt == "" {
		return false
	}
	for _, names := range tvPanAliases {
		appHit := false
		for _, alias := range names {
			if strings.HasPrefix(upperApp, alias) || strings.Contains(upperApp, alias) {
				appHit = true
				break
			}
		}
		if !appHit {
			continue
		}
		for _, alias := range names {
			if strings.Contains(upperTxt, alias) {
				return true
			}
		}
	}
	return false
}

// tvPanLoginNode finds the clickable login entry of app's netdisk (夸克, UC…)
// inside a spider's login list — both 饭太硬's 「我的夸父- 未登录」 buttons and
// FishConfig's clickable group rows such as 「夸克网盘 扫码登录夸克账号」.
func tvPanLoginNode(n *tvbox.CompanionUINode, app string) *tvbox.CompanionUINode {
	if n == nil {
		return nil
	}
	if n.Clickable {
		txt := tvNodeText(n)
		if !strings.Contains(txt, "清除") && !strings.Contains(txt, "禁用") &&
			(strings.Contains(txt, "未登录") || strings.Contains(txt, "登录") || strings.Contains(txt, "扫码") || strings.Contains(txt, "授权")) &&
			tvMatchesPanApp(txt, app) {
			return n
		}
	}
	for _, ch := range n.Children {
		if hit := tvPanLoginNode(ch, app); hit != nil {
			return hit
		}
	}
	return nil
}

// tvScanAppRe finds the app a spider says scans its code, as in 饭太硬's
// 「网盘源需使用夸克APP扫码登录（扫了无反应的到设置里改下Doh或DNS）」.
var tvScanAppRe = regexp.MustCompile(`(?i)使用\s*(\S+?)\s*app\s*扫码`)

// tvScanApp names the app to scan with: 夸克 → 夸克 App.
func tvScanApp(name string) string {
	if name == "" || name == "网盘" {
		return "网盘 App"
	}
	return name + " App"
}

func (a *app) tvApplyCompanionUIEvent(t *tvApp, ev tvbox.CompanionUIEvent) {
	switch ev.Type {
	case "show", "update":
		if ev.Dialog == nil {
			return
		}
		var dlg *tvCompDialog
		if i := slices.IndexFunc(t.compDialogs, func(o *tvCompDialog) bool { return o != nil && o.d != nil && o.d.ID == ev.Dialog.ID }); i >= 0 {
			dlg = t.compDialogs[i]
			dlg.d = ev.Dialog
			dlg.imgs = map[int]*ui.Bitmap{}
		} else {
			dlg = &tvCompDialog{d: ev.Dialog, imgs: map[int]*ui.Bitmap{}}
			t.compDialogs = append(t.compDialogs, dlg)
		}
		tvDecodeDialogImages(ev.Dialog.Content, dlg.imgs)
		tvSyncDialogInputs(dlg, ev.Dialog.Content)
		if tp := t.player; dlg.qr() && tp != nil && (tp.loading || tp.detailLoading) {
			tp.qrApp = tvFirst(t.compHint, "网盘")
		}
		if t.netdiskWant != "" && !dlg.qr() {
			if n := tvPanLoginNode(dlg.d.Content, t.netdiskWant); n != nil {
				t.netdiskWant = ""
				a.tvSendCompanionInput(map[string]any{"dialog": dlg.d.ID, "type": "click", "view": n.ID})
			}
		}
	case "dismiss":
		if top := t.topDialog(); top != nil && ev.ID == 0 {
			a.tvDropDialog(t, top.d.ID)
		} else {
			a.tvDropDialog(t, ev.ID)
		}
	case "toast":
		msg := strings.TrimSpace(ev.Text)
		// A spider waiting on a scan repeats which app to scan with every few
		// seconds: it goes under the code instead of over and over as toasts.
		if m := tvScanAppRe.FindStringSubmatch(msg); m != nil {
			t.compHint = m[1]
		} else if msg != "" {
			a.toast = msg
		}
	case "openUri":
		// Keep QR/login flows strictly inside the app; never yank open an
		// external browser window on Android deep-link/login URI intents.
	}
}

func tvDecodeDialogImages(node *tvbox.CompanionUINode, out map[int]*ui.Bitmap) {
	if node == nil {
		return
	}
	if node.Kind == "image" && node.PNG != "" {
		if raw, err := base64.StdEncoding.DecodeString(node.PNG); err == nil {
			if bmp, derr := ui.DecodeBitmap(raw); derr == nil && bmp != nil {
				out[node.ID] = bmp
			}
		}
	}
	for _, ch := range node.Children {
		tvDecodeDialogImages(ch, out)
	}
}

func (a *app) tvSendCompanionInput(payload map[string]any) {
	t := a.tv
	if t == nil {
		return
	}
	id, _ := payload["dialog"].(int)
	dlg := t.dialogByID(id)
	if dlg != nil && dlg.actionJSON != nil {
		a.tvHandleJSONActionInput(t, dlg, payload)
		return
	}
	uis := t.companionUI()
	if uis == nil {
		return
	}
	typ, _ := payload["type"].(string)
	if typ == "cancel" {
		a.tvDropDialog(t, id)
	} else if inputs := tvDialogInputsPayload(dlg); len(inputs) > 0 {
		payload["inputs"] = inputs
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = uis.SendCompanionUIInput(ctx, payload)
	}()
}

// tvOpenJSONActionDialog renders a FongMi / OK Spider.action() JSON payload
// (menu, input, multiInput, or image/QR prompt) using the shared companion
// dialog overlay.
func (a *app) tvOpenJSONActionDialog(t *tvApp, site tvbox.Site, fallbackTitle string, p *tvbox.SpiderActionPayload) {
	t.compActionSeq--
	id := t.compActionSeq
	title := tvFirst(strings.TrimSpace(p.Title), strings.TrimSpace(fallbackTitle), "网盘设置")
	d := &tvbox.CompanionUIDialog{
		ID:         id,
		Title:      title,
		Message:    strings.TrimSpace(p.Msg),
		Cancelable: true,
	}
	if len(p.Option) > 0 {
		items := make([]string, 0, len(p.Option))
		for _, opt := range p.Option {
			items = append(items, tvFirst(strings.TrimSpace(opt.Name), strings.TrimSpace(opt.Action)))
		}
		d.List = &tvbox.CompanionUIList{Mode: "list", Items: items}
	}
	var children []*tvbox.CompanionUINode
	nextNodeID := 1
	imgNodeID := 0
	imgURL := tvFirst(strings.TrimSpace(p.ImageURL), strings.TrimSpace(p.QRCode))
	if imgURL != "" {
		imgNodeID = nextNodeID
		nextNodeID++
		children = append(children, &tvbox.CompanionUINode{ID: imgNodeID, Kind: "image"})
	}
	if len(p.Items) > 0 {
		for _, it := range p.Items {
			if lbl := strings.TrimSpace(it.Name); lbl != "" {
				children = append(children, &tvbox.CompanionUINode{ID: nextNodeID, Kind: "text", Text: lbl, Bold: true})
				nextNodeID++
			}
			children = append(children, &tvbox.CompanionUINode{
				ID: nextNodeID, Kind: "input", Text: it.Value, Hint: tvFirst(strings.TrimSpace(it.Tip), strings.TrimSpace(it.Name)),
			})
			nextNodeID++
		}
		d.Buttons = []tvbox.CompanionUIButton{
			{Which: -2, Text: "取消", Enabled: true},
			{Which: -1, Text: "保存", Enabled: true},
		}
	} else if typ := strings.ToLower(strings.TrimSpace(p.Type)); typ == "input" || typ == "edit" {
		children = append(children, &tvbox.CompanionUINode{
			ID: nextNodeID, Kind: "input", Text: p.Value, Hint: tvFirst(strings.TrimSpace(p.Tip), "请输入内容"),
		})
		nextNodeID++
		d.Buttons = []tvbox.CompanionUIButton{
			{Which: -2, Text: "取消", Enabled: true},
			{Which: -1, Text: "保存", Enabled: true},
		}
	}
	if len(children) > 0 {
		d.Content = &tvbox.CompanionUINode{ID: 0, Kind: "group", Axis: "v", Children: children}
	}
	dlg := &tvCompDialog{
		d:          d,
		imgs:       map[int]*ui.Bitmap{},
		actionSite: site,
		actionJSON: p,
	}
	tvSyncDialogInputs(dlg, d.Content)
	t.compDialogs = append(t.compDialogs, dlg)
	if imgURL != "" && imgNodeID != 0 {
		a.tvLoadActionDialogImage(t, dlg, imgNodeID, imgURL)
	}
}

func (a *app) tvLoadActionDialogImage(t *tvApp, dlg *tvCompDialog, nodeID int, rawURL string) {
	if strings.HasPrefix(rawURL, "data:") {
		if _, b64, ok := strings.Cut(rawURL, ","); ok {
			if raw, err := base64.StdEncoding.DecodeString(b64); err == nil {
				if bmp, err := ui.DecodeBitmap(raw); err == nil && bmp != nil {
					dlg.imgs[nodeID] = bmp
				}
			}
		}
		return
	}
	if t.svc == nil || (!strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://")) {
		return
	}
	svc := t.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		data, err := svc.FetchImage(ctx, rawURL, nil)
		cancel()
		if err != nil || len(data) == 0 {
			return
		}
		bmp, err := ui.DecodeBitmap(data)
		if err != nil || bmp == nil {
			return
		}
		a.post(func() {
			if a.tv != t || t.dialogByID(dlg.d.ID) != dlg {
				return
			}
			dlg.imgs[nodeID] = bmp
		})
	}()
}

func (a *app) tvHandleJSONActionInput(t *tvApp, dlg *tvCompDialog, payload map[string]any) {
	p := dlg.actionJSON
	typ, _ := payload["type"].(string)
	switch typ {
	case "cancel":
		a.tvDropDialog(t, dlg.d.ID)
	case "item":
		idx, _ := payload["index"].(int)
		if idx < 0 || idx >= len(p.Option) {
			return
		}
		opt := p.Option[idx]
		a.tvDropDialog(t, dlg.d.ID)
		if opt.Action != "" {
			a.tvRunSpiderAction(dlg.actionSite, tvbox.Vod{Title: opt.Name, Action: opt.Action})
		}
	case "button", "submit":
		if typ == "button" {
			which, _ := payload["which"].(int)
			if which != -1 {
				a.tvDropDialog(t, dlg.d.ID)
				return
			}
		}
		actionID := tvFirst(strings.TrimSpace(p.ActionID), strings.TrimSpace(p.ID))
		req := map[string]string{}
		if actionID != "" {
			req["actionId"] = actionID
		}
		if len(p.Items) > 0 {
			// Match input nodes in order of p.Items.
			var inputIDs []int
			var collect func(*tvbox.CompanionUINode)
			collect = func(n *tvbox.CompanionUINode) {
				if n == nil {
					return
				}
				if n.Kind == "input" {
					inputIDs = append(inputIDs, n.ID)
				}
				for _, ch := range n.Children {
					collect(ch)
				}
			}
			collect(dlg.d.Content)
			for i, it := range p.Items {
				if i < len(inputIDs) {
					key := tvFirst(strings.TrimSpace(it.ID), strings.TrimSpace(it.Name))
					if key != "" {
						req[key] = strings.TrimSpace(dlg.inputs[inputIDs[i]])
					}
				}
			}
		} else {
			for _, val := range dlg.inputs {
				req["value"] = strings.TrimSpace(val)
				break
			}
		}
		raw, _ := json.Marshal(req)
		a.tvDropDialog(t, dlg.d.ID)
		a.tvRunSpiderAction(dlg.actionSite, tvbox.Vod{Title: p.Title, Action: string(raw)})
	}
}

// tvIsConfigCenterSite reports whether s is a TVBox netdisk config/login
// center (e.g. 王二小's 🐮配置┃中心🐮, 饭太硬's 🗂我的云盘┃配置, or 摸鱼's 🍼┆设置┆中心).
func tvIsConfigCenterSite(s tvbox.Site) bool {
	if s.Type != tvbox.SiteSpider {
		return false
	}
	keyLower := strings.ToLower(strings.TrimSpace(s.Key))
	apiLower := strings.ToLower(strings.TrimSpace(s.API))
	lower := keyLower + " " + apiLower + " " + strings.ToLower(s.Name)
	return strings.Contains(s.Name, "配置") ||
		strings.Contains(s.Name, "设置") ||
		strings.Contains(lower, "panconfig") ||
		strings.Contains(lower, "fishconfig") ||
		strings.Contains(lower, "mydrive") ||
		strings.Contains(lower, "wexconfig") ||
		strings.HasSuffix(apiLower, "config") ||
		strings.HasSuffix(keyLower, "config")
}

// tvIsFishConfigSite reports whether s is a csp_FishConfig spider (y456y.com / 摸鱼).
func tvIsFishConfigSite(s tvbox.Site) bool {
	if s.Type != tvbox.SiteSpider {
		return false
	}
	lower := strings.ToLower(s.Key + " " + s.API)
	return strings.Contains(lower, "fishconfig")
}

// tvIsInteractiveConfigCenter reports whether s uses Spider.action() Android
// dialogs for netdisk login instead of port-9978 /proxy?do=pan&action=config.
func tvIsInteractiveConfigCenter(s tvbox.Site) bool {
	if s.Type != tvbox.SiteSpider {
		return false
	}
	lower := strings.ToLower(s.Key + " " + s.API)
	return strings.Contains(lower, "fishconfig") || strings.Contains(lower, "mydrive") || strings.Contains(lower, "mdrive")
}

func tvConfigCenterSite(t *tvApp) (tvbox.Site, bool) {
	if t == nil || t.loaded == nil {
		return tvbox.Site{}, false
	}
	for _, s := range t.loaded.Sites {
		if tvIsConfigCenterSite(s) {
			return s, true
		}
	}
	return tvbox.Site{}, false
}

func tvNeedsNetdiskLogin(msg string) bool {
	lower := strings.ToLower(msg)
	for _, kw := range []string{"cookie", "配置中心", "扫码", "登录", "授权", "token"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// tvOpenConfigCenter jumps from a player error straight to the active
// subscription's netdisk config center so the user can scan QR codes in-app.
func (a *app) tvOpenConfigCenter() {
	t := a.ensureTV()
	site, ok := tvConfigCenterSite(t)
	if !ok {
		a.toast = "当前订阅未找到网盘配置中心"
		return
	}
	for len(t.stack) > 0 {
		a.tvPop()
	}
	t.root = tvRootVod
	a.tvStartCompanionUI()
	a.tvSelectSite(site.Key)
}

// tvOpenNetdiskLogin opens the subscription's netdisk login dialog, as
// 饭太硬's 我的云盘┃配置 → 登入自己网盘 does, without the user finding that
// card; when the config center has none, it opens the config center. want
// names the app whose netdisk to log in to straight away, and from the
// player to play again after.
func (a *app) tvOpenNetdiskLogin(want string, from *tvPlayer) {
	t := a.ensureTV()
	site, ok := tvConfigCenterSite(t)
	if !ok || t.svc == nil || t.netdiskBusy {
		return
	}
	t.netdiskBusy, t.netdiskWant, t.netdiskFor = true, want, from
	a.tvStartCompanionUI()
	svc := t.svc
	go func() {
		// A spider's first call loads and decrypts its jar: 11 s for 饭太硬's.
		ctx, cancel := context.WithTimeout(context.Background(), tvSiteTimeout(site, true))
		card, found := tvFindLoginCard(ctx, svc, site)
		cancel()
		a.post(func() {
			if a.tv != t {
				return
			}
			t.netdiskBusy, t.subDialogOpen = false, false
			if !found {
				a.tvOpenConfigCenter()
				a.toast = "没找到登录入口，已打开「" + site.Name + "」"
				return
			}
			a.tvOpenVodAt(site.Key, card, -1, "", 0)
		})
	}()
}

// tvFindLoginCard is the config center's card that opens its netdisk login
// dialog, on its home or the first page of one of its first categories.
func tvFindLoginCard(ctx context.Context, svc tvbox.Service, site tvbox.Site) (tvbox.Vod, bool) {
	h, err := svc.Home(ctx, site)
	if err != nil {
		return tvbox.Vod{}, false
	}
	if v, ok := tvLoginCard(h.Items); ok {
		return v, true
	}
	for _, cat := range h.Categories[:min(len(h.Categories), 3)] {
		if p, err := svc.Category(ctx, site, cat.ID, 1, nil); err == nil {
			if v, ok := tvLoginCard(p.Items); ok {
				return v, true
			}
		}
	}
	return tvbox.Vod{}, false
}

// tvLoginCard finds a login card: an action named Login…, or one titled
// 登入 / 登录 (the 清除…Cookie cards beside it are neither).
func tvLoginCard(items []tvbox.Vod) (tvbox.Vod, bool) {
	for _, v := range items {
		if strings.Contains(strings.ToLower(v.Action), "login") || strings.Contains(v.Title, "登入") || strings.Contains(v.Title, "登录") {
			return v, true
		}
	}
	return tvbox.Vod{}, false
}

// tvRunSpiderAction runs an action card's spider action() in place without
// opening a video player, letting the companion's /ui/events bridge display
// QR dialogs.
func (a *app) tvRunSpiderAction(site tvbox.Site, v tvbox.Vod) {
	t := a.ensureTV()
	a.tvStartCompanionUI()
	uis := t.companionUI()
	if uis == nil {
		return
	}
	a.toast = "正在打开「" + tvFirst(v.Title, "网盘配置") + "」…"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		msg, err := uis.SpiderAction(ctx, site, v.Action)
		a.post(func() {
			if a.tv != t {
				return
			}
			if err != nil {
				a.toast = "操作失败：" + tvErrorText(err)
				return
			}
			if p, ok := tvbox.ParseSpiderActionPayload(msg); ok {
				if p.Interactive() {
					a.tvOpenJSONActionDialog(t, site, v.Title, p)
					return
				}
				if m := strings.TrimSpace(p.Msg); m != "" {
					a.toast = m
				}
				return
			}
			if msg != "" && msg != "{}" && !strings.HasPrefix(msg, "{") {
				a.toast = msg
			}
		})
	}()
}

func (a *app) tvResetCompanion() {
	a.tvCompanionRun(func(cs tvbox.CompanionService) (tvbox.CompanionStatus, error) {
		ctx, cancel := context.WithTimeout(context.Background(), tvCompanionStartTimeout)
		defer cancel()
		err := cs.ResetCompanion(ctx)
		return cs.CompanionStatus(), err
	}, "已重置爬虫缓存并刷新片源", "重载失败", true)
}

// tvSaveCompanionConfig persists custom engine paths and re-detects with them.
func (a *app) tvSaveCompanionConfig(dir, javaPath, extURL string) {
	t := a.ensureTV()
	cs := t.companion()
	if cs == nil || t.store == nil || t.compInstallBusy {
		return
	}
	st, err := t.store.SetCompanionConfig(dir, javaPath, extURL)
	if err != nil {
		t.compOK, t.compMsg = false, "保存失败："+err.Error()
		a.toast = t.compMsg
		return
	}
	t.state = st
	t.compEdited = false
	effDir, effJava, effURL := a.tvEffectiveCompanionConfig(t)
	cst := cs.ConfigureCompanion(effDir, effJava, effURL)
	a.tvCompanionDone(t, cst, cst.Err == "", tvFirst(cst.Err, "已保存引擎配置"), true)
}

func (a *app) tvCheckCompanionUpdate(t *tvApp) {
	if t == nil || t.svc == nil || t.compLatestChecked {
		return
	}
	checker, ok := t.svc.(tvbox.CompanionVersionChecker)
	if !ok {
		return
	}
	t.compLatestChecked = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvRequestTimeout)
		defer cancel()
		v, err := checker.CompanionLatestVersion(ctx)
		if err != nil || strings.TrimSpace(v) == "" {
			return
		}
		a.post(func() {
			if a.tv == t {
				t.compLatestVer = strings.TrimSpace(v)
			}
		})
	}()
}

func (a *app) tvLoadCompanionDownload(t *tvApp) {
	cs := t.companion()
	if cs == nil || t.compDownloadLoading {
		return
	}
	t.compDownloadLoading, t.compDownloadErr = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvRequestTimeout)
		defer cancel()
		u, err := cs.CompanionDownloadURL(ctx)
		a.post(func() {
			if a.tv != t {
				return
			}
			t.compDownloadLoading = false
			if err != nil {
				t.compDownloadErr = tvErrorText(err)
				return
			}
			t.compDownloadURL = u
		})
	}()
}

func (a *app) tvPickCompanionPackage() {
	t := a.ensureTV()
	if t.compFilePicking || t.compInstallBusy || t.compBusy {
		return
	}
	t.compFilePicking = true
	opts := mygo.OpenDialogOptions{Parent: a.win, Title: tl("选择安卓源引擎安装包"), Filters: []mygo.FileFilter{{Name: "引擎 ZIP 安装包", Extensions: []string{"zip"}}}}
	go func() {
		paths, err := mygo.Dialog.Open(opts)
		a.post(func() {
			if a.tv != t {
				return
			}
			t.compFilePicking = false
			if err != nil {
				a.toast = "无法选择引擎安装包：" + tvErrorText(err)
				return
			}
			if len(paths) > 0 {
				a.tvInstallCompanion(paths[0])
			}
		})
	}()
}

// tvInstallCompanion installs an engine package from a local .zip, an HTTP(S)
// .zip URL, or, when source is empty, the official package for this platform,
// showing progress on the install button.
func (a *app) tvInstallCompanion(source string) {
	t := a.ensureTV()
	cs := t.companion()
	source = strings.TrimSpace(source)
	if cs == nil || t.compInstallBusy || t.compFilePicking || t.compBusy {
		return
	}
	wasInstalled := compReady(cs.CompanionStatus())
	t.compDialogs, t.compHint = nil, ""
	lower := strings.ToLower(source)
	online := source == "" || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
	verb := onOff(online, "下载中", "导入中")
	t.compInstallBusy, t.compInstallProg, t.compMsg = true, verb+"…", ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvCompanionInstallTimeout)
		defer cancel()
		last := ""
		st, err := cs.InstallCompanion(ctx, source, func(done, total int64) {
			// Post only when the shown text changes, so a chatty reader cannot
			// flood the UI queue.
			if s := tvInstallProgress(verb, done, total); s != last {
				last = s
				a.post(func() {
					if a.tv == t && t.compInstallBusy {
						t.compInstallProg = s
					}
				})
			}
		})
		var restartErr error
		if err == nil && wasInstalled && compReady(st) {
			a.post(func() {
				if a.tv == t && t.compInstallBusy {
					t.compInstallProg = "正在重启引擎…"
				}
			})
			sctx, scancel := context.WithTimeout(context.Background(), tvCompanionStartTimeout)
			if st2, serr := cs.StartCompanion(sctx); serr == nil {
				st = st2
			} else {
				restartErr = serr
				st = cs.CompanionStatus()
			}
			scancel()
		}
		a.post(func() {
			if a.tv != t {
				return
			}
			t.compInstallBusy, t.compInstallProg = false, ""
			if err != nil {
				msg := "安装失败：" + tvErrorText(err)
				if online && errors.Is(err, context.DeadlineExceeded) {
					msg = "安装超时。可打开「下载链接」，用浏览器下载后再从文件安装"
				}
				a.tvCompanionDone(t, cs.CompanionStatus(), false, msg, false)
				return
			}
			t.compPkgDraft = ""
			var msg string
			switch {
			case !compReady(st):
				msg = "引擎包已安装，还需要 Java 17+ 运行时"
			case wasInstalled && restartErr != nil:
				msg = "引擎已更新，但重启失败：" + tvErrorText(restartErr) + "，请点「启动引擎」"
			case wasInstalled:
				msg = "安卓源引擎已更新并热重启"
			default:
				msg = "安卓源引擎已安装"
			}
			a.tvCompanionDone(t, st, restartErr == nil, msg, true)
		})
	}()
}

func tvInstallProgress(verb string, done, total int64) string {
	const mb = 1 << 20
	if total > 0 {
		return fmt.Sprintf("%s %.1f / %.1f MB", verb, float64(done)/mb, float64(total)/mb)
	}
	return fmt.Sprintf("%s %.1f MB", verb, float64(done)/mb)
}

// --- 直播 ---

func (a *app) tvLoadLive(idx int) {
	t := a.tv
	if t == nil || t.svc == nil || t.loaded == nil || idx < 0 || idx >= len(t.loaded.Lives) {
		return
	}
	if idx != t.liveSrc {
		t.liveSrc = idx
	}
	t.resetLive()
	gen := t.liveGen
	t.liveLoading = true
	src, svc := t.loaded.Lives[idx], t.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvRequestTimeout)
		groups, err := svc.LoadLive(ctx, src)
		cancel()
		a.post(func() {
			if a.tv != t || t.liveGen != gen {
				return
			}
			t.liveLoading = false
			if err != nil {
				t.liveErr = tvErrorText(err)
				return
			}
			t.liveLoaded = true
			t.liveGroups = groups
			t.liveFiltered = tvLiveFilterCache{}
		})
	}()
}

type tvLiveFilterCache struct {
	filter   string
	channels []tvbox.LiveChannel
}

// liveChannels are the active group's channels matching the filter, or every
// group's when a filter is typed.
func (t *tvApp) liveChannels() []tvbox.LiveChannel {
	if t.liveFilter != "" && t.liveFiltered.filter == t.liveFilter {
		return t.liveFiltered.channels
	}
	q := strings.ToLower(strings.TrimSpace(t.liveFilter))
	if q == "" {
		if t.liveGroupIdx >= 0 && t.liveGroupIdx < len(t.liveGroups) {
			return t.liveGroups[t.liveGroupIdx].Channels
		}
		return nil
	}
	out := tvMatchLiveChannels(t.liveGroups, q)
	t.liveFiltered = tvLiveFilterCache{filter: t.liveFilter, channels: out}
	return out
}

// --- External players ---

func (a *app) tvToggleDefaultExternal() {
	t := a.ensureTV()
	t.state.DefaultExternalPlayer = !t.state.DefaultExternalPlayer
	t.saveState()
	a.toast = onOff(t.state.DefaultExternalPlayer, "点播影片会直接用外部播放器打开，直播仍用内置播放器", "已改回内置播放器播放")
}

// tvErrorText is a calm Chinese message for the client's known errors.
func tvErrorText(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, tvbox.ErrEmptySubscription):
		return "订阅为空或无法解析"
	case errors.Is(err, tvbox.ErrUnsupportedType3):
		return "该站点是安卓 JAR / 脚本爬虫（type 3），在「设置 → MyTV」一键安装安卓源引擎后就能用"
	case errors.Is(err, tvbox.ErrNoPlayableURL):
		if detail, ok := strings.CutPrefix(err.Error(), tvbox.ErrNoPlayableURL.Error()+": "); ok && strings.TrimSpace(detail) != "" {
			return strings.TrimSpace(detail)
		}
		return "站点没有返回可播放的地址"
	case errors.Is(err, tvbox.ErrNeedWebSniff):
		return "该线路需要网页嗅探或解析，建议用外部播放器打开或换一条线路"
	case errors.Is(err, context.DeadlineExceeded):
		return "请求超时，请稍后重试"
	case errors.Is(err, tvbox.ErrNotSubscription):
		return "这个地址打开的不是 TVBox 订阅（可能是普通网页），请确认复制的是订阅链接"
	case errors.Is(err, tvbox.ErrRemoteAuth):
		return "用户名、密码或 Token 不对"
	case errors.Is(err, tvbox.ErrTMDBNotFound):
		return "未匹配到这部影片的 TMDB 条目"
	case errors.Is(err, tvbox.ErrFirewallBlocked):
		return "对方网站的防火墙拦截了当前网络出口（IP），请换一个代理节点或家宽线路"
	}
	var timeout interface{ Timeout() bool }
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	switch code := tvbox.HTTPStatus(err); {
	case (errors.As(err, &timeout) && timeout.Timeout()) || isWinsockErrno(err, 10060):
		return "请求超时，请稍后重试"
	case errors.As(err, &dns):
		return "找不到这个网址的服务器，检查一下地址有没有写错"
	case isConnRefused(err):
		return "服务器拒绝连接，检查地址和端口，确认服务已经启动"
	case isWinsockErrno(err, 10065) || isWinsockErrno(err, 10051):
		return "网络不可达，检查网络和地址"
	case errors.As(err, &cert):
		return "服务器的 HTTPS 证书无效，可以试试把 https:// 换成 http://"
	case errors.Is(err, fs.ErrNotExist):
		return "找不到这个文件或地址"
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return fmt.Sprintf("服务器拒绝访问（HTTP %d），可能需要登录或链接已失效", code)
	case code == http.StatusNotFound:
		return "地址不存在（HTTP 404），检查链接是否完整、是否已失效"
	case code >= 500:
		return fmt.Sprintf("服务器出错了（HTTP %d），稍后再试", code)
	case code >= 400:
		return fmt.Sprintf("服务器拒绝了请求（HTTP %d）", code)
	case errors.As(err, new(*net.OpError)):
		return "连不上服务器，检查网络和地址"
	}
	return strings.TrimPrefix(err.Error(), "tvbox: ")
}

func isConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || isWinsockErrno(err, 10061) // WSAECONNREFUSED on Windows
}

func isWinsockErrno(err error, code uintptr) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && uintptr(errno) == code
}

// --- Hub ---

// tvHubEncodeID names a VOD on the cross-mode timeline: its site and id.
func tvHubEncodeID(siteKey, vodID string) string { return siteKey + "::" + vodID }

func tvHubDecodeID(id string) (siteKey, vodID string, ok bool) {
	siteKey, vodID, ok = strings.Cut(id, "::")
	return siteKey, vodID, ok && siteKey != "" && vodID != ""
}

const tvHubLivePrefix = "tvlive::"

func tvHubEncodeLiveID(group, name string) string {
	return tvHubLivePrefix + strings.TrimSpace(group) + "::" + strings.TrimSpace(name)
}

func tvHubIsLiveID(id string) bool {
	return strings.HasPrefix(id, tvHubLivePrefix)
}

func tvCompactQuery(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		switch r {
		case ' ', '\t', '-', '_':
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func tvLiveMatches(text, ql, qCompact string) bool {
	if text == "" {
		return false
	}
	tl := strings.ToLower(text)
	if strings.Contains(tl, ql) {
		return true
	}
	return qCompact != "" && strings.Contains(tvCompactQuery(tl), qCompact)
}

// tvMatchLiveChannels returns live channels matching q by channel name first,
// then by group name, deduplicated by group + channel name.
func tvMatchLiveChannels(groups []tvbox.LiveGroup, q string) []tvbox.LiveChannel {
	ql := strings.ToLower(strings.TrimSpace(q))
	if ql == "" {
		return nil
	}
	qCompact := tvCompactQuery(ql)
	seen := map[string]bool{}
	var nameHits, groupHits []tvbox.LiveChannel
	for _, g := range groups {
		for _, ch := range g.Channels {
			if strings.TrimSpace(ch.Name) == "" {
				continue
			}
			grp := tvFirst(ch.Group, g.Name)
			key := tvHubEncodeLiveID(grp, ch.Name)
			if seen[key] {
				continue
			}
			nameMatch := tvLiveMatches(ch.Name, ql, qCompact)
			groupMatch := !nameMatch && tvLiveMatches(grp, ql, qCompact)
			if !nameMatch && !groupMatch {
				continue
			}
			seen[key] = true
			matched := ch
			matched.Group = grp
			if nameMatch {
				nameHits = append(nameHits, matched)
			} else {
				groupHits = append(groupHits, matched)
			}
		}
	}
	return append(nameHits, groupHits...)
}

func (t *tvApp) rememberLiveChannel(id string, ch tvbox.LiveChannel) {
	if t == nil || id == "" {
		return
	}
	t.liveSearchMu.Lock()
	if t.liveSearchChannels == nil {
		t.liveSearchChannels = map[string]tvbox.LiveChannel{}
	}
	t.liveSearchChannels[id] = ch
	t.liveSearchMu.Unlock()
}

func (t *tvApp) lookupLiveChannel(it hub.Item) (tvbox.LiveChannel, bool) {
	if t == nil || (!it.Live && !tvHubIsLiveID(it.ID)) {
		return tvbox.LiveChannel{}, false
	}
	t.liveSearchMu.RLock()
	ch, ok := t.liveSearchChannels[it.ID]
	t.liveSearchMu.RUnlock()
	if ok && len(ch.URLs) > 0 {
		return ch, true
	}
	for _, g := range t.liveGroups {
		for _, c := range g.Channels {
			grp := tvFirst(c.Group, g.Name)
			if tvHubEncodeLiveID(grp, c.Name) == it.ID || (it.Title != "" && c.Name == it.Title) {
				matched := c
				matched.Group = grp
				return matched, true
			}
		}
	}
	return ch, ok
}

// tvHubProvider serves MyTV: its local watch history, live channels, and a
// search over the subscription's first searchable sites. The hub calls it off
// the main goroutine, so it holds snapshots taken when it was made.
type tvHubProvider struct {
	t            *tvApp
	store        *tvbox.Store
	svc          tvbox.Service
	sites        []tvbox.Site
	liveGroups   []tvbox.LiveGroup
	lives        []tvbox.LiveSource
	liveSrc      int
	sub          tvbox.Subscription
	hasSub       bool
	depot        string
	onLiveLoaded func(srcIdx int, groups []tvbox.LiveGroup)
}

func newTVHubProvider(a *app, t *tvApp) tvHubProvider {
	p := tvHubProvider{
		t:          t,
		store:      t.store,
		svc:        t.svc,
		sites:      t.searchSites(tvHubSearchSites),
		liveGroups: slices.Clone(t.liveGroups),
		liveSrc:    t.liveSrc,
		depot:      t.state.ActiveDepotURL,
	}
	if t.loaded != nil {
		p.lives = slices.Clone(t.loaded.Lives)
	} else {
		p.sub, p.hasSub = t.initialSub()
	}
	if a != nil {
		p.onLiveLoaded = func(srcIdx int, groups []tvbox.LiveGroup) {
			a.post(func() {
				if a.tv != t || t.liveLoaded || t.liveSrc != srcIdx {
					return
				}
				t.liveLoaded = true
				t.liveLoading = false
				t.liveErr = ""
				t.liveGroups = groups
				t.liveFiltered = tvLiveFilterCache{}
			})
		}
	}
	return p
}

func (p tvHubProvider) Source() hub.Source { return hub.TVBox }

func (p tvHubProvider) Recent(context.Context) ([]hub.Item, error) {
	if p.store == nil {
		return nil, nil
	}
	hist := p.store.History()
	out := make([]hub.Item, 0, len(hist))
	for _, h := range hist {
		if h.SiteKey == "" || h.VodID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:    hub.TVBox,
			ID:        tvHubEncodeID(h.SiteKey, h.VodID),
			Episode:   h.EpisodeIdx + 1,
			Title:     h.Title,
			Author:    tvJoin(h.SiteName, h.EpisodeName),
			Cover:     h.CoverURL,
			Duration:  h.Duration,
			Progress:  h.Position,
			WatchedAt: h.UpdatedAt,
		})
	}
	return out, nil
}

func (p tvHubProvider) Search(ctx context.Context, q string) ([]hub.Item, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	sites, liveGroups, lives, liveSrc := p.sites, p.liveGroups, p.lives, p.liveSrc
	if len(sites) == 0 && len(liveGroups) == 0 && len(lives) == 0 && p.hasSub && p.svc != nil {
		if cfg, err := tvLoadSubscription(ctx, p.svc, p.sub, p.depot); err == nil && cfg != nil {
			for _, s := range cfg.Sites {
				if len(sites) >= tvHubSearchSites {
					break
				}
				if (s.Type.Supported() || s.Type == tvbox.SiteSpider) && s.API != "" && s.CanSearch() {
					sites = append(sites, s)
				}
			}
			lives = cfg.Lives
		}
	}
	if len(liveGroups) == 0 && len(lives) > 0 && p.svc != nil {
		if liveSrc < 0 || liveSrc >= len(lives) {
			liveSrc = 0
		}
		if groups, err := p.svc.LoadLive(ctx, lives[liveSrc]); err == nil && len(groups) > 0 {
			liveGroups = groups
			if p.onLiveLoaded != nil {
				p.onLiveLoaded(liveSrc, groups)
			}
		}
	}
	var out []hub.Item
	for _, ch := range tvMatchLiveChannels(liveGroups, q) {
		id := tvHubEncodeLiveID(ch.Group, ch.Name)
		p.t.rememberLiveChannel(id, ch)
		out = append(out, hub.Item{
			Source: hub.TVBox,
			ID:     id,
			Title:  ch.Name,
			Author: tvJoin("直播", ch.Group),
			Cover:  ch.Logo,
			Live:   true,
		})
	}
	if len(sites) > 0 && p.svc != nil {
		for _, h := range p.svc.SearchSites(ctx, sites, q, nil) {
			for _, v := range h.Items {
				if v.ID == "" {
					continue
				}
				out = append(out, hub.Item{
					Source: hub.TVBox,
					ID:     tvHubEncodeID(tvFirst(v.SiteKey, h.SiteKey), v.ID),
					Title:  v.Title,
					Author: tvJoin(tvFirst(v.SiteName, h.SiteName), v.Year, v.Remarks),
					Cover:  v.CoverURL,
				})
			}
		}
	}
	return out, nil
}

// tvHubOpen resumes a timeline or search entry in MyTV.
func (a *app) tvHubOpen(it hub.Item) {
	t := a.ensureTV()
	if ch, ok := t.lookupLiveChannel(it); ok {
		a.tvOpenLive(ch)
		return
	}
	siteKey, vodID, ok := tvHubDecodeID(it.ID)
	if !ok {
		return
	}
	epIdx, route, pos := max(0, it.Episode-1), "", it.Progress
	if t.store != nil {
		if h, ok := t.store.LookupHistory(siteKey, vodID); ok {
			epIdx, route = h.EpisodeIdx, h.RouteFlag
			if pos == 0 {
				pos = h.Position
			}
		}
	}
	a.tvOpenVodAt(siteKey, tvbox.Vod{SiteKey: siteKey, ID: vodID, Title: it.Title, CoverURL: it.Cover}, epIdx, route, pos)
}

func tvFirst(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func tvJoin(vals ...string) string {
	var parts []string
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " · ")
}
