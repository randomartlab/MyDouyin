package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/media"
	"douyin/internal/tvbox"
)

// fakeTVService is a scripted tvbox.Service recording what the app asked.
type fakeTVService struct {
	mu         sync.Mutex
	cfg        *tvbox.LoadedConfig
	home       *tvbox.HomeResult
	pages      map[string][]tvbox.Vod // tid -> items, one page
	detail     *tvbox.VodDetail
	play       *tvbox.PlayResult
	hits       []tvbox.SearchHit
	groups     []tvbox.LiveGroup
	cues       []tvbox.SubtitleCue
	loadedURLs []string
	catCalls   []string // tid|page|filters
	playCalls  []string // flag|url
	subFetches []string

	// CineService
	disc        map[string][]tvbox.DiscoverItem // shelf id, or "mood:"+label
	probeMs     map[string]int                  // site key -> latency; missing fails
	remote      map[string][]tvbox.RemoteEntry  // folder -> entries
	remoteFound []tvbox.RemoteEntry
	remotePlay  *tvbox.RemotePlayResult
	cineCalls   []string
	detailCalls []string // site|id

	// ExtraCineService
	everyfilm    *tvbox.EveryfilmMeta
	everyfilmErr error
	tmdbMeta     *tvbox.EveryfilmMeta
	tmdbErr      error
	movy         *tvbox.MovyResult
	movyErr      error
	onlineSubs   []tvbox.SubtitleTrack
	subHeaders   []map[string]string // per FetchSubtitle call

	siteLog []string // home:key / search:keys

	// CompanionService: compSt is what the engine reports now; StartCompanion
	// and InstallCompanion move it to compNext. installGate, when set, holds
	// InstallCompanion after its first progress report.
	compSt          tvbox.CompanionStatus
	compNext        tvbox.CompanionStatus
	compLog         []string
	compDownloadURL string
	installGate     chan struct{}
}

func (f *fakeTVService) logSite(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.siteLog = append(f.siteLog, s)
}

func (f *fakeTVService) logComp(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.compLog = append(f.compLog, s)
}

func (f *fakeTVService) logs() (site, comp string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.siteLog, ","), strings.Join(f.compLog, ",")
}

func (f *fakeTVService) setComp(st tvbox.CompanionStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.compSt = st
}

func (f *fakeTVService) CompanionStatus() tvbox.CompanionStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.compSt
}
func (f *fakeTVService) ConfigureCompanion(dir, java, url string) tvbox.CompanionStatus {
	f.logComp("configure:" + dir + "|" + java + "|" + url)
	return f.CompanionStatus()
}
func (f *fakeTVService) StartCompanion(context.Context) (tvbox.CompanionStatus, error) {
	f.logComp("start")
	f.setComp(f.compNext)
	return f.CompanionStatus(), nil
}
func (f *fakeTVService) StopCompanion() error {
	f.logComp("stop")
	st := f.CompanionStatus()
	st.Running, st.Port, st.BaseURL = false, 0, ""
	f.setComp(st)
	return nil
}
func (f *fakeTVService) ResetCompanion(context.Context) error {
	f.logComp("reset")
	return nil
}
func (f *fakeTVService) CompanionDownloadURL(context.Context) (string, error) {
	return f.compDownloadURL, nil
}
func (f *fakeTVService) InstallCompanion(_ context.Context, src string, onProgress func(done, total int64)) (tvbox.CompanionStatus, error) {
	f.logComp("install:" + src)
	onProgress(5<<20, 10<<20)
	if f.installGate != nil {
		<-f.installGate
	}
	onProgress(10<<20, 10<<20)
	f.setComp(f.compNext)
	return f.CompanionStatus(), nil
}
func (f *fakeTVService) Close() error {
	f.logComp("close")
	return nil
}

// LoadConfig reads a local JSON file as MyTV's pasted configs are saved, and
// answers cfg for any URL.
func (f *fakeTVService) LoadConfig(_ context.Context, subURL, depot string) (*tvbox.LoadedConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadedURLs = append(f.loadedURLs, subURL+"|"+depot)
	if tvbox.IsBuiltinCineFlowURL(subURL) {
		return tvbox.BuiltinCineFlowConfig(), nil
	}
	if data, err := os.ReadFile(subURL); err == nil {
		var doc struct {
			Sites []tvbox.Site `json:"sites"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, err
		}
		return &tvbox.LoadedConfig{SourceURL: subURL, Sites: doc.Sites}, nil
	}
	if depot != "" {
		cfg := *f.cfg
		cfg.ActiveDepot = depot
		return &cfg, nil
	}
	return f.cfg, nil
}

func (f *fakeTVService) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cineCalls = append(f.cineCalls, s)
}

func (f *fakeTVService) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cineCalls...)
}

func (f *fakeTVService) Discover(_ context.Context, cat string, page int, _ string) ([]tvbox.DiscoverItem, bool, error) {
	f.record(fmt.Sprintf("discover:%s:%d", cat, page))
	return f.disc[cat], false, nil
}
func (f *fakeTVService) SearchDiscover(_ context.Context, q, _ string) ([]tvbox.DiscoverItem, error) {
	f.record("mood:" + q)
	return f.disc["mood:"+q], nil
}

// ParseTextConfig reads 名称|接口地址 lines as T4 sites.
func (f *fakeTVService) ParseTextConfig(_ context.Context, raw string) (*tvbox.LoadedConfig, error) {
	cfg := &tvbox.LoadedConfig{}
	for _, line := range strings.Split(raw, "\n") {
		if name, api, ok := strings.Cut(strings.TrimSpace(line), "|"); ok {
			cfg.Sites = append(cfg.Sites, tvbox.Site{Key: name, Name: name, Type: tvbox.SiteT4, API: api, Searchable: 1})
		}
	}
	return cfg, nil
}
func (f *fakeTVService) ProbeSites(_ context.Context, sites []tvbox.Site, onDone func(tvbox.SiteProbe)) []tvbox.SiteProbe {
	var out []tvbox.SiteProbe
	for _, s := range sites {
		ms, ok := f.probeMs[s.Key]
		p := tvbox.SiteProbe{SiteKey: s.Key, SiteName: s.Name, OK: ok, LatencyMs: ms}
		if !ok {
			p.Err = "timeout"
		}
		onDone(p)
		out = append(out, p)
	}
	return out
}
func (f *fakeTVService) BrowseRemote(_ context.Context, lib tvbox.RemoteLibrary, dir string) ([]tvbox.RemoteEntry, error) {
	f.record("browse:" + dir)
	return f.remote[dir], nil
}
func (f *fakeTVService) SearchRemote(_ context.Context, _ tvbox.RemoteLibrary, q string) ([]tvbox.RemoteEntry, error) {
	f.record("rsearch:" + q)
	return f.remoteFound, nil
}
func (f *fakeTVService) PlayRemote(_ context.Context, lib tvbox.RemoteLibrary, p string) (*tvbox.RemotePlayResult, error) {
	f.record("rplay:" + lib.Username + "@" + p)
	r := *f.remotePlay
	return &r, nil
}
func (f *fakeTVService) Home(_ context.Context, site tvbox.Site) (*tvbox.HomeResult, error) {
	f.logSite("home:" + site.Key)
	return f.home, nil
}
func (f *fakeTVService) Category(_ context.Context, _ tvbox.Site, tid string, page int, filters map[string]string) (*tvbox.PageResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var kv []string
	for k, v := range filters {
		kv = append(kv, k+"="+v)
	}
	f.catCalls = append(f.catCalls, tid+"|"+string(rune('0'+page))+"|"+strings.Join(kv, ","))
	if page > 1 {
		return &tvbox.PageResult{Page: page}, nil
	}
	return &tvbox.PageResult{Items: f.pages[tid], Page: 1, PageCount: 2, HasMore: true}, nil
}
func (f *fakeTVService) Detail(_ context.Context, site tvbox.Site, id string) (*tvbox.VodDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.detailCalls = append(f.detailCalls, site.Key+"|"+id)
	return f.detail, nil
}
func (f *fakeTVService) Search(context.Context, tvbox.Site, string, int) (*tvbox.PageResult, error) {
	return &tvbox.PageResult{}, nil
}
func (f *fakeTVService) SearchSites(_ context.Context, sites []tvbox.Site, _ string, onHit func(tvbox.SearchHit)) []tvbox.SearchHit {
	keys := make([]string, len(sites))
	for i, s := range sites {
		keys[i] = s.Key
	}
	f.logSite("search:" + strings.Join(keys, "+"))
	for _, h := range f.hits {
		if onHit != nil {
			onHit(h)
		}
	}
	return f.hits
}
func (f *fakeTVService) Play(_ context.Context, _ tvbox.Site, flag, epURL string) (*tvbox.PlayResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.playCalls = append(f.playCalls, flag+"|"+epURL)
	res := *f.play
	return &res, nil
}
func (f *fakeTVService) LoadLive(context.Context, tvbox.LiveSource) ([]tvbox.LiveGroup, error) {
	return f.groups, nil
}
func (f *fakeTVService) FetchImage(context.Context, string, map[string]string) ([]byte, error) {
	return nil, errors.New("no images in tests")
}
func (f *fakeTVService) FetchSubtitle(_ context.Context, tr tvbox.SubtitleTrack, hdrs map[string]string) ([]tvbox.SubtitleCue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subFetches = append(f.subFetches, tr.URL)
	f.subHeaders = append(f.subHeaders, hdrs)
	return f.cues, nil
}

func (f *fakeTVService) LookupEveryfilm(_ context.Context, title, year string, isTV bool) (*tvbox.EveryfilmMeta, error) {
	f.record(fmt.Sprintf("everyfilm:%s|%s|%v", title, year, isTV))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.everyfilmErr != nil {
		return nil, f.everyfilmErr
	}
	if f.everyfilm == nil {
		return nil, tvbox.ErrEveryfilmNotFound
	}
	m := *f.everyfilm
	return &m, nil
}
func (f *fakeTVService) LookupTMDB(_ context.Context, key, title, year string, isTV bool) (*tvbox.EveryfilmMeta, error) {
	f.record(fmt.Sprintf("tmdbLookup:%s|%s|%s|%v", key, title, year, isTV))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tmdbErr != nil {
		return nil, f.tmdbErr
	}
	if f.tmdbMeta == nil {
		return nil, tvbox.ErrTMDBNotFound
	}
	m := *f.tmdbMeta
	return &m, nil
}
func (f *fakeTVService) FetchMovy4K(_ context.Context, tmdbID int, imdbID, title, _ string, isTV bool, provider string, season, episode int) (*tvbox.MovyResult, error) {
	f.record(fmt.Sprintf("movy:%d|%s|%s|%v|%s|%d|%d", tmdbID, imdbID, title, isTV, provider, season, episode))
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.movy, f.movyErr
}
func (f *fakeTVService) SearchOnlineSubtitles(_ context.Context, q tvbox.OnlineSubQuery) ([]tvbox.SubtitleTrack, error) {
	f.record(fmt.Sprintf("subs:%s|%s|%s|%s|%v|%d|%d", q.Title, q.Year, q.TMDBID, q.IMDbID, q.IsTV, q.Season, q.Episode))
	return f.onlineSubs, nil
}
func (f *fakeTVService) TestTMDBKey(_ context.Context, key string) (string, error) {
	f.record("tmdb:" + key)
	if key == "good-v4" {
		return "v4 Read Access Token 可用", nil
	}
	return "", errors.New("TMDB 返回 401：Key 无效")
}
func (f *fakeTVService) MediaClient() *http.Client     { return http.DefaultClient }
func (f *fakeTVService) LiveMediaClient() *http.Client { return http.DefaultClient }

func (f *fakeTVService) snapshot() (loaded, cats, plays, subs []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.loadedURLs...), append([]string(nil), f.catCalls...),
		append([]string(nil), f.playCalls...), append([]string(nil), f.subFetches...)
}

// tvTestSites are what the decoder keeps without a T3 engine: the type-3 site
// is only counted in Diag.SkippedType3, as tvbox's decoder does.
var tvTestSites = []tvbox.Site{
	{Key: "alist", Name: "Alist T4", Type: tvbox.SiteT4, API: "http://nas/t4/tok", Searchable: 1},
	{Key: "cms", Name: "量子CMS", Type: tvbox.SiteCMSJSON, API: "http://cms/api", Searchable: 1},
}

func newFakeTVService() *fakeTVService {
	return &fakeTVService{
		cfg: &tvbox.LoadedConfig{
			Sites: tvTestSites,
			Lives: []tvbox.LiveSource{{Name: "IPTV", URL: "http://live/iptv.m3u"}},
			Diag:  tvbox.LoadDiagnostics{TotalSites: 3, SupportedSites: 2, SkippedType3: 1},
		},
		home: &tvbox.HomeResult{
			Categories: []tvbox.Category{
				{ID: "1", Name: "电影", Filters: []tvbox.Filter{{Key: "area", Name: "地区", Options: []tvbox.FilterOption{{Name: "全部", Value: ""}, {Name: "美国", Value: "US"}}}}},
				{ID: "2", Name: "剧集"},
			},
			Items: []tvbox.Vod{{ID: "h1", Title: "首页推荐"}},
		},
		pages: map[string][]tvbox.Vod{
			"1": {{ID: "m1", Title: "电影一"}, {ID: "m1", Title: "电影一 重复"}, {ID: "m2", Title: "电影二"}},
		},
		detail: &tvbox.VodDetail{
			Vod: tvbox.Vod{ID: "v1", Title: "漫长的季节", Year: "2023", Content: "简介"},
			Routes: []tvbox.PlayRoute{
				{Flag: "夸克原画", Episodes: []tvbox.Episode{{Name: "第1集", URL: "q1"}, {Name: "第2集", URL: "q2"}}},
				{Flag: "115直连", Episodes: []tvbox.Episode{{Name: "第1集", URL: "o1"}, {Name: "第2集", URL: "o2"}}},
			},
		},
		play: &tvbox.PlayResult{
			URL:     "http://cdn/ep.m3u8",
			Headers: map[string]string{"Referer": "http://nas/"},
			Subs:    []tvbox.SubtitleTrack{{URL: "http://sub/en.srt", Lang: "en"}, {URL: "http://sub/zh.ass", Name: "简体中文"}},
		},
		cues: []tvbox.SubtitleCue{{Start: 0, End: time.Hour, Text: "你好"}},
		groups: []tvbox.LiveGroup{
			{Name: "央视", Channels: []tvbox.LiveChannel{{Name: "CCTV-1", URLs: []string{"http://bad/1.m3u8", "http://good/1.m3u8"}}}},
			{Name: "卫视", Channels: []tvbox.LiveChannel{{Name: "浙江卫视", URLs: []string{"http://good/zj.m3u8"}}}},
		},
	}
}

type tvOpened struct {
	mu   sync.Mutex
	urls []string
	vod  []bool
	hdrs []map[string]string
	fps  []*fakeHGVideoPlayer
}

func (o *tvOpened) last() (string, bool, map[string]string, *fakeHGVideoPlayer) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := len(o.urls) - 1
	if n < 0 {
		return "", false, nil, nil
	}
	return o.urls[n], o.vod[n], o.hdrs[n], o.fps[n]
}

func newTVTestApp(t *testing.T, svc tvbox.Service) (*app, *ui.Tester, *tvOpened) {
	t.Helper()
	opened := &tvOpened{}
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 256),
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
		volume:       1,
		newTVService: func(tvbox.Config) tvbox.Service { return svc },
		openTVStream: func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool, vod bool) (players, error) {
			if strings.Contains(rawURL, "bad") {
				return players{}, errors.New("connection refused")
			}
			fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 40 * time.Minute, volume: 1, speed: 1}
			opened.mu.Lock()
			opened.urls = append(opened.urls, rawURL)
			opened.vod = append(opened.vod, vod)
			opened.hdrs = append(opened.hdrs, opts.Headers)
			opened.fps = append(opened.fps, fp)
			opened.mu.Unlock()
			return players{vp: fp}, nil
		},
	})
	stubOfflineServices(a)
	a.openHubLog()
	tt := newTester(a)
	t.Cleanup(func() {
		a.tvClose()
		a.hgClose()
		a.settingsSave.cancel()
		if a.hub != nil {
			_ = a.hub.Flush()
		}
	})
	return a, tt, opened
}

func waitTV(t *testing.T, a *app, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
	drain:
		for {
			select {
			case fn := <-a.posted:
				fn()
			default:
				break drain
			}
		}
		if tt != nil {
			tt.Frame()
		}
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for MyTV: %s", what)
}

var (
	_ tvbox.CineService      = (*fakeTVService)(nil)
	_ tvbox.ExtraCineService = (*fakeTVService)(nil)
	_ tvbox.CompanionService = (*fakeTVService)(nil)
)

func TestTVModeWiring(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"tvbox", "TV", " mytv "} {
		if got := parseAppMode(s); got != modeTVBox {
			t.Fatalf("parseAppMode(%q) = %v", s, got)
		}
	}
	a := &app{mode: modeTVBox}
	if modeTVBox.String() != "tvbox" || a.windowTitle() != "MyTV" || a.brandLogo() != tvboxLogo {
		t.Fatalf("mode identity: %s %s", modeTVBox.String(), a.windowTitle())
	}
	if paletteFor(true, modeTVBox).accent != tvboxAccent || hubSourceColor(hub.TVBox) != tvboxAccent {
		t.Fatal("MyTV accent not applied")
	}
	if hub.TVBox.Label() != "影视" || !hubPortrait(hub.TVBox) {
		t.Fatal("hub source label/portrait")
	}
	found := false
	for _, s := range hub.Sources() {
		found = found || s == hub.TVBox
	}
	if !found {
		t.Fatal("hub.Sources lacks TVBox")
	}
}

// Importing a subscription from the onboarding card loads the config, picks
// the first supported site, its home, and a category with filters.
func TestTVImportBrowseCategoryAndFilter(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	tt.Frame()
	if a.tv.root != tvRootDiscover {
		t.Fatalf("root without subscriptions = %v, want 发现", a.tv.root)
	}
	if err := tt.Click("片库"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("先添加一个片源"); !ok {
		t.Fatal("片库 shows no onboarding card without subscriptions")
	}

	a.tvAddSubscription("家里 NAS", "http://nas/t4/tok")
	tv := a.tv
	waitTV(t, a, tt, "home loaded", func() bool { return tv.homeLoaded })
	if loaded, _, _, _ := svc.snapshot(); len(loaded) != 1 || loaded[0] != "http://nas/t4/tok|" {
		t.Fatalf("LoadConfig calls = %v", loaded)
	}
	if tv.activeSiteKey != "alist" || len(tv.sites()) != 2 {
		t.Fatalf("site = %q, supported = %d", tv.activeSiteKey, len(tv.sites()))
	}
	if _, ok := tt.Find("有 1 个安卓站点（JAR / 脚本，type 3）暂时用不了，装好安卓源引擎就能用"); !ok {
		t.Fatal("diagnostics banner missing")
	}
	if st := tvbox.NewStore(a.tvDir()).LoadState(); st.ActiveSubID == "" || len(st.Subscriptions) != 1 {
		t.Fatalf("subscription not persisted: %+v", st)
	}

	a.tvSelectCategory("1")
	waitTV(t, a, tt, "category page", func() bool { return tv.vodList.loaded })
	if n := len(tv.vodList.items); n != 2 {
		t.Fatalf("category items = %d, want 2 after dedupe", n)
	}
	a.tvSelectFilter("area", "US")
	waitTV(t, a, tt, "filtered page", func() bool { return tv.vodList.loaded && !tv.vodList.loading })
	_, cats, _, _ := svc.snapshot()
	if !strings.Contains(strings.Join(cats, " "), "1|1|area=US") {
		t.Fatalf("no filtered first page among Category calls %v", cats)
	}
}

// Search streams hits per site and filters by site pill.
func TestTVAggregatedSearch(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.hits = []tvbox.SearchHit{
		{SiteKey: "alist", SiteName: "Alist T4", Items: []tvbox.Vod{{ID: "a1", Title: "繁花"}, {ID: "a2", Title: "繁花 4K"}}},
		{SiteKey: "cms", SiteName: "量子CMS", Items: []tvbox.Vod{{ID: "c1", Title: "繁花"}}},
	}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })

	a.tvSearch("繁花")
	s := a.tv.top().search
	waitTV(t, a, tt, "search done", func() bool { return !s.running })
	if got := len(s.items()); got != 3 || s.items()[2].SiteName != "量子CMS" {
		t.Fatalf("search items = %+v", s.items())
	}
	s.site = "cms"
	if got := s.items(); len(got) != 1 || got[0].SiteKey != "cms" {
		t.Fatalf("filtered items = %+v", got)
	}
	if rec := a.hub.Searches(5); len(rec) == 0 || rec[0].Text != "繁花" || rec[0].Source != hub.TVBox {
		t.Fatalf("search not recorded in hub: %+v", rec)
	}
}

// A folder item (vod_tag folder), as an AList T4 site lists, opens as a
// folder in 片库 rather than as a video; its path goes back up, and a file
// inside plays.
func TestTVFolderBrowsing(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.home.Items = []tvbox.Vod{{ID: "/每日更新", Title: "每日更新", Folder: true}}
	svc.pages["/每日更新"] = []tvbox.Vod{{ID: "/每日更新/剧A", Title: "剧A", Folder: true}}
	svc.pages["/每日更新/剧A"] = []tvbox.Vod{{ID: "v1", Title: "第01集"}}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	tv := a.tv
	waitTV(t, a, tt, "home", func() bool { _, ok := tt.Find("每日更新"); return ok })
	open := func(label, want string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		waitTV(t, a, tt, want, func() bool { _, ok := tt.Find(want); return ok && !tv.vodList.loading })
		if tv.player != nil {
			t.Fatalf("%s opened the player", label)
		}
	}
	open("每日更新", "剧A")
	open("剧A", "第01集")
	if err := tt.Click("‹ 上一级"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "back up", func() bool { _, ok := tt.Find("剧A"); return ok && len(tv.folders) == 1 })
	open("剧A", "第01集")
	if err := tt.Click("第01集"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "file plays", func() bool { return tv.player != nil })
	if got := strings.Join(svc.catCalls, " "); !strings.Contains(got, "/每日更新|1|") || !strings.Contains(got, "/每日更新/剧A|1|") {
		t.Fatalf("category calls = %s", got)
	}
}

// Holding a poster down, or right-clicking it, searches its title across
// sources instead of opening it, as TVBox does on Android.
func TestTVPosterLongPressSearchesTitle(t *testing.T) {
	t.Parallel()
	for _, right := range []bool{false, true} {
		svc := newFakeTVService()
		a, tt, _ := newTVTestApp(t, svc)
		a.switchMode(modeTVBox)
		a.tvAddSubscription("", "http://nas/t4/tok")
		tv := a.tv
		waitTV(t, a, tt, "home", func() bool { _, ok := tt.Find("首页推荐"); return ok })
		if right {
			if err := tt.RightClick("首页推荐"); err != nil {
				t.Fatal(err)
			}
		} else {
			r, _ := tt.Find("首页推荐")
			x, y := r.X+r.W/2, r.Y+r.H/2
			tt.Press(x, y)
			tvFrames(a, tt, 1)
			tt.Advance(tvLongPressDelay)
			tvFrames(a, tt, 1)
			tt.Release(x, y)
		}
		tvFrames(a, tt, 2)
		if top := tv.top(); top == nil || top.kind != tvPageSearch || top.search.query != "首页推荐" || tv.player != nil {
			t.Fatalf("right=%v: top=%+v player=%v", right, top, tv.player != nil)
		}
	}
}

// Right-clicking a poster in the search results searches again from inside
// the results list, which must not tear down the list mid-frame.
func TestTVRightClickInSearchResultsSearchesAgain(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.hits = []tvbox.SearchHit{{SiteKey: "cms", SiteName: "量子CMS", Items: []tvbox.Vod{{ID: "c1", Title: "复仇者联盟"}, {ID: "c2", Title: "复仇者联盟2"}}}}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	for _, merged := range []bool{true, false} {
		a.tvSearch("复仇者")
		s := a.tv.top().search
		s.mergedMode = merged
		waitTV(t, a, tt, "results", func() bool { _, ok := tt.Find("复仇者联盟2"); return ok && !s.running })
		if err := tt.RightClick("复仇者联盟2"); err != nil {
			t.Fatal(err)
		}
		tvFrames(a, tt, 2)
		if top := a.tv.top(); top.kind != tvPageSearch || top.search.query != "复仇者联盟2" {
			t.Fatalf("merged=%v: query=%q", merged, top.search.query)
		}
	}
}

func TestTVNetdiskCannotOpen(t *testing.T) {
	for _, tc := range []struct {
		original, transcode string
		postOpen            bool
	}{
		{"原画 / 直链", "夸克智能转码", false},
		{"夸克直链", "夸克智能转码", true},
		{"夸克R原畫#0102", "夸克智#0102", true},
	} {
		t.Run(tc.original, func(t *testing.T) {
			svc := newFakeTVService()
			svc.detail.Routes = []tvbox.PlayRoute{
				{Flag: tc.original, Episodes: []tvbox.Episode{{Name: "第1集", URL: "q1"}, {Name: "第2集", URL: "q2"}}},
				{Flag: tc.transcode, Episodes: []tvbox.Episode{{Name: "EP02.mkv", URL: "t2"}, {Name: "EP01.mkv", URL: "t1"}}},
			}
			a, tt, opened := newTVTestApp(t, svc)
			a.switchMode(modeTVBox)
			a.tvAddSubscription("", "http://nas/t4/tok")
			waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
			failure := errors.New("FailedToBecomeReadyForPlayback: Cannot Open (OSStatus -12847)")
			if !tc.postOpen {
				open := a.openTVStream
				a.openTVStream = func(ctx context.Context, url string, opts media.StreamOptions, muted, vod bool) (players, error) {
					_, _, plays, _ := svc.snapshot()
					if len(plays) == 1 {
						return players{}, failure
					}
					return open(ctx, url, opts, muted, vod)
				}
			}
			a.tvOpenVodAt("alist", svc.detail.Vod, 1, tc.original, 4*time.Minute)
			if tc.postOpen {
				waitTV(t, a, tt, "original", func() bool { return a.tv.player.pl.vp != nil })
				_, _, _, fp := opened.last()
				fp.setErr(failure)
			}
			waitTV(t, a, tt, "transcode", func() bool { return a.tv.player.pl.vp != nil || a.tv.player.errMsg != "" })
			_, _, plays, _ := svc.snapshot()
			_, _, _, next := opened.last()
			if strings.Join(plays, ",") != tc.original+"|q2,"+tc.transcode+"|t2" || next == nil || next.Position() != 4*time.Minute {
				t.Fatalf("expected same episode at 4m on transcode, got %v", plays)
			}
		})
	}
}

func TestTVNetdiskTranscodeAfterPlayerError(t *testing.T) {
	svc := newFakeTVService()
	svc.detail.Routes = append(svc.detail.Routes,
		tvbox.PlayRoute{Flag: "夸克转码", Episodes: []tvbox.Episode{{Name: "第1集", URL: "wrong"}}},
		tvbox.PlayRoute{Flag: "夸父智能转码", Episodes: []tvbox.Episode{{Name: "第2集", URL: "t2"}}},
	)
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVodAt("alist", svc.detail.Vod, 1, "夸克原画", 0)
	waitTV(t, a, tt, "original", func() bool { return a.tv.player.pl.vp != nil })
	_, _, _, fp := opened.last()
	fp.Seek(6 * time.Minute)
	fp.setErr(errors.New("stream failed"))
	waitTV(t, a, tt, "transcoded", func() bool { return a.tv.player.pl.vp != nil && a.tv.player.pl.vp != fp })
	_, _, plays, _ := svc.snapshot()
	_, _, _, next := opened.last()
	if strings.Join(plays, ",") != "夸克原画|q2,夸父智能转码|t2" || next.Position() != 6*time.Minute {
		t.Fatalf("unexpected routes %v or position %v", plays, next.Position())
	}
}

func TestTVNetdiskTranscodeFallback(t *testing.T) {
	svc := newFakeTVService()
	svc.detail.Routes = append(svc.detail.Routes,
		tvbox.PlayRoute{Flag: "115智能转码", Episodes: []tvbox.Episode{{Name: "第2集", URL: "other"}}},
		tvbox.PlayRoute{Flag: "夸克智能转码", Episodes: []tvbox.Episode{{Name: "第2集.mp4", URL: "t2"}, {Name: "第1集", URL: "t1"}}},
	)
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	open := a.openTVStream
	attempts := 0
	a.openTVStream = func(ctx context.Context, url string, opts media.StreamOptions, muted, vod bool) (players, error) {
		attempts++
		if attempts != 2 {
			return players{}, errors.New("Cannot Open (-12847)")
		}
		return open(ctx, url, opts, muted, vod)
	}
	a.tvOpenVodAt("alist", svc.detail.Vod, 1, "夸克原画", 8*time.Minute)
	waitTV(t, a, tt, "fallback", func() bool { return a.tv.player.pl.vp != nil || a.tv.player.errMsg != "" })
	_, _, plays, _ := svc.snapshot()
	if got := strings.Join(plays, ","); got != "夸克原画|q2,夸克智能转码|t2" {
		t.Fatalf("wrong fallback: %s", got)
	}
	if _, _, _, fp := opened.last(); fp == nil || fp.Position() != 8*time.Minute {
		t.Fatal("lost resume position")
	}
	// 自动换线路 goes on to 115直连's 第1集, by its name, though the
	// transcoded route lists it second (#1064); 115智能转码 has no 第1集.
	a.tvPlayEpisode(0, 0, 0)
	waitTV(t, a, tt, "every route failed", func() bool { return a.tv.player.errMsg != "" })
	_, _, plays, _ = svc.snapshot()
	if got := strings.Join(plays[2:], ","); got != "夸克原画|q1,夸克智能转码|t1,115直连|o1" {
		t.Fatalf("expected one new attempt per route after switching episodes, got %s", got)
	}
}

// Opening a VOD resolves the first route's episode with its headers, loads
// the Chinese subtitle, saves progress, and moves to the next episode at the end.
func TestTVPlayEpisodeSubtitleCheckpointAutoNext(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })

	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节", CoverURL: "http://img/v1.jpg"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil && len(a.tv.player.cues) > 0 })
	tp := a.tv.player
	url, vod, hdrs, fp := opened.last()
	if url != "http://cdn/ep.m3u8" || !vod || hdrs["Referer"] != "http://nas/" {
		t.Fatalf("opened %q vod=%v headers=%v", url, vod, hdrs)
	}
	if _, _, plays, subs := svc.snapshot(); plays[0] != "夸克原画|q1" || subs[0] != "http://sub/zh.ass" {
		t.Fatalf("play=%v subs=%v", plays, subs)
	}
	if !a.tvPlaying() || tvbox.ActiveSubtitle(tp.cues, time.Minute) != "你好" {
		t.Fatal("player page or subtitle not active")
	}

	fp.setPos(10 * time.Minute)
	a.tvCheckpoint(true)
	h, ok := a.tv.store.LookupHistory("alist", "v1")
	if !ok || h.Position != 10*time.Minute || h.RouteFlag != "夸克原画" || h.EpisodeIdx != 0 {
		t.Fatalf("history = %+v ok=%v", h, ok)
	}
	if rec := a.hub.Recent(1); len(rec) != 1 || rec[0].ID != tvHubEncodeID("alist", "v1") || rec[0].Source != hub.TVBox {
		t.Fatalf("hub record = %+v", rec)
	}

	fp.setPos(40 * time.Minute)
	waitTV(t, a, tt, "auto next", func() bool { return a.tv.player.epIdx == 1 && a.tv.player.pl.vp != nil })
	if _, _, plays, _ := svc.snapshot(); plays[len(plays)-1] != "夸克原画|q2" {
		t.Fatalf("auto-next play = %v", plays)
	}
}

// A hub history entry opens MyTV at its saved route, episode and position,
// waiting for the subscription to load first.
func TestTVHubProviderAndOpenItem(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	_ = a.tv.store.SaveHistory(tvbox.HistoryEntry{SiteKey: "alist", SiteName: "Alist T4", VodID: "v1", Title: "漫长的季节",
		RouteFlag: "115直连", EpisodeIdx: 1, EpisodeName: "第2集", Position: 5 * time.Minute, Duration: 40 * time.Minute, UpdatedAt: time.Now()})

	var p hub.Provider
	for _, pr := range a.hubProviders() {
		if pr.Source() == hub.TVBox {
			p = pr
		}
	}
	if p == nil {
		t.Fatal("no TVBox hub provider")
	}
	recent, _ := p.Recent(context.Background())
	if len(recent) != 1 || recent[0].Episode != 2 || recent[0].Progress != 5*time.Minute {
		t.Fatalf("recent = %+v", recent)
	}
	svc.hits = []tvbox.SearchHit{{SiteKey: "cms", SiteName: "量子CMS", Items: []tvbox.Vod{{ID: "c::9", Title: "繁花"}}}}
	found, _ := p.Search(context.Background(), "繁花")
	if len(found) != 1 {
		t.Fatalf("search = %+v", found)
	}
	if sk, id, ok := tvHubDecodeID(found[0].ID); !ok || sk != "cms" || id != "c::9" {
		t.Fatalf("decode %q = %q %q %v", found[0].ID, sk, id, ok)
	}

	a.switchMode(modeRenren)
	a.tv.loaded = nil // as on a fresh launch, before the config is back
	a.hubOpenItem(recent[0])
	if a.mode != modeTVBox {
		t.Fatalf("mode = %v", a.mode)
	}
	waitTV(t, a, tt, "resumed", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player
	url, _, _, fp := opened.last()
	if tp.routeIdx != 1 || tp.epIdx != 1 || url != "http://cdn/ep.m3u8" {
		t.Fatalf("route=%d ep=%d url=%s", tp.routeIdx, tp.epIdx, url)
	}
	if len(fp.seeks) == 0 || fp.seeks[0] != 5*time.Minute {
		t.Fatalf("seeks = %v", fp.seeks)
	}
}

// #319: MyTV's 外部播放 opens the player 设置 → 通用 chose, though it was
// chosen before MyTV opened and MyTV's own old choice says IINA.
func TestTVUsesTheExternalPlayerSettingsChose(t *testing.T) {
	t.Parallel()
	a, tt, _ := newTVTestApp(t, newFakeTVService())
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "iina", Name: "IINA"}, {ID: "mpv", Name: "mpv"}}, true
	a.ext.id = "mpv"
	a.ensureTV().state.ExternalPlayerID = "iina"
	a.switchMode(modeTVBox)
	tvFrames(a, tt, 1)
	if got := a.tvHandoffLabel(); got != "用 mpv 打开" {
		t.Fatalf("label = %q", got)
	}
	if a.ext.id != "mpv" {
		t.Fatalf("MyTV's old choice overrode 设置's: %q", a.ext.id)
	}
}

// A player chosen in MyTV before 设置 → 通用 held the one choice carries over
// once: 清空 in 设置 afterwards does not bring it back.
func TestTVOldExternalPlayerChoiceCarriesOver(t *testing.T) {
	t.Parallel()
	a, tt, _ := newTVTestApp(t, newFakeTVService())
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "iina", Name: "IINA"}, {ID: "mpv", Name: "mpv"}}, true
	a.ensureTV().state.ExternalPlayerID = "mpv"
	a.switchMode(modeTVBox)
	tvFrames(a, tt, 1)
	if a.ext.id != "mpv" || a.tvHandoffLabel() != "用 mpv 打开" {
		t.Fatalf("id %q, label %q", a.ext.id, a.tvHandoffLabel())
	}
	if st := tvbox.NewStore(a.tvDir()).LoadState(); st.ExternalPlayerID != "" {
		t.Fatalf("MyTV still keeps %q", st.ExternalPlayerID)
	}
	a.ext.id = ""
	tvFrames(a, tt, 1)
	if a.ext.id != "" {
		t.Fatalf("the old choice came back: %q", a.ext.id)
	}
}

// Handoff exposes header-protected streams on the loopback proxy, launches
// the chosen player and pauses the built-in one; without a player it copies.
func TestTVExternalPlayerHandoff(t *testing.T) {
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "http://nas/" {
			http.Error(w, "no referer", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(make([]byte, 1024))
	}))
	defer src.Close()

	svc := newFakeTVService()
	svc.play.URL = src.URL + "/ep.mp4"
	svc.play.Subs = nil
	a, tt, _ := newTVTestApp(t, svc)
	type launch struct {
		player tvbox.ExternalPlayer
		url    string
		hdrs   map[string]string
	}
	launched := make(chan launch, 1)
	a.launchExternalPlayer = func(p tvbox.ExternalPlayer, url, _ string, h map[string]string) error {
		launched <- launch{p, url, h}
		return nil
	}
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player

	var copied []string
	oldCopy := copyText
	copyText = func(s string) error { copied = append(copied, s); return nil }
	defer func() { copyText = oldCopy }()
	a.ext.players, a.ext.scanned = nil, true
	a.tvHandoff(tp, false)
	if len(copied) != 1 || copied[0] != svc.play.URL {
		t.Fatalf("copied = %v", copied)
	}

	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "mpv", Name: "mpv"}, {ID: "iina", Name: "IINA"}}, true
	a.ext.id = "iina"
	if a.tvHandoffLabel() != "用 IINA 打开" {
		t.Fatalf("label = %q", a.tvHandoffLabel())
	}
	a.tvHandoff(tp, false)
	var got launch
	select {
	case got = <-launched:
	case <-time.After(5 * time.Second):
		t.Fatal("external player not launched")
	}
	if got.player.ID != "iina" || !strings.HasPrefix(got.url, "http://127.0.0.1") || len(got.hdrs) != 0 {
		t.Fatalf("launch = %+v", got)
	}
	resp, err := http.Get(got.url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("loopback proxy status = %d", resp.StatusCode)
	}
	waitTV(t, a, tt, "proxy kept", func() bool { return a.tv.extProxyRelease != nil })
	if !tp.paused {
		t.Fatal("built-in player kept playing after the external player opened")
	}
}

// With 默认使用外部播放器打开 on, a VOD episode goes straight to the external
// player without opening the built-in one, stays handed off across a mode
// switch, switches back on request, and live channels still play built in.
func TestTVDefaultExternalPlayer(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.play.Headers, svc.play.Subs = nil, nil
	a, tt, opened := newTVTestApp(t, svc)
	launched := make(chan string, 4)
	a.launchExternalPlayer = func(p tvbox.ExternalPlayer, url, _ string, _ map[string]string) error {
		launched <- p.Name + "|" + url
		return nil
	}
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "iina", Name: "IINA"}}, true
	a.openSettings(settingsWatch)
	a.settingsExtAdvOpen = true
	tvFrames(a, tt, 1)
	tvClickScrolled(t, a, tt, "默认使用外部播放器打开开关")
	a.settingsOpen = false
	if !tvbox.NewStore(a.tvDir()).LoadState().DefaultExternalPlayer {
		t.Fatal("toggle not persisted")
	}

	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"})
	waitTV(t, a, tt, "handed off", func() bool { return a.tv.player != nil && a.tv.player.ext == tvExtHanded })
	tp := a.tv.player
	if got := <-launched; got != "IINA|http://cdn/ep.m3u8" {
		t.Fatalf("launched %q", got)
	}
	if n := len(opened.urls); n != 0 || tp.pl.vp != nil {
		t.Fatalf("built-in player opened %d streams", n)
	}
	if !tt.HasText("已交由 IINA 打开") {
		t.Fatalf("stage placeholder missing: %v", tt.Texts())
	}
	if h, ok := a.tv.store.LookupHistory("alist", "v1"); !ok || h.EpisodeIdx != 0 {
		t.Fatalf("history = %+v ok=%v", h, ok)
	}

	a.switchMode(modeDouyin)
	a.switchMode(modeTVBox)
	if tp.loading || len(launched) != 0 || tp.ext != tvExtHanded {
		t.Fatal("returning to MyTV launched the external player again")
	}

	if err := tt.Click("改用内置播放器"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "built-in", func() bool { return tp.pl.vp != nil })
	if url, vod, _, _ := opened.last(); url != "http://cdn/ep.m3u8" || !vod || len(launched) != 0 {
		t.Fatalf("built-in opened %q vod=%v", url, vod)
	}

	a.tvPlayEpisode(0, 1, 0)
	waitTV(t, a, tt, "next episode handed off", func() bool { return tp.ext == tvExtHanded && tp.epIdx == 1 })
	<-launched

	a.tvPop()
	a.tvSelectRoot(tvRootLive)
	waitTV(t, a, tt, "live groups", func() bool { return a.tv.liveLoaded })
	a.tvOpenLive(tvbox.LiveChannel{Name: "浙江卫视", URLs: []string{"http://good/zj.m3u8"}})
	waitTV(t, a, tt, "live built-in", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	if url, vod, _, _ := opened.last(); url != "http://good/zj.m3u8" || vod || len(launched) != 0 {
		t.Fatalf("live opened %q vod=%v launched=%d", url, vod, len(launched))
	}
}

// A missing or failing external player falls back to the built-in one, but
// the failure of a launch the user has moved on from changes nothing.
func TestTVDefaultExternalPlayerFallback(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.play.Headers, svc.play.Subs = nil, nil
	a, tt, opened := newTVTestApp(t, svc)
	ep1, ep2 := make(chan error), make(chan error)
	a.launchExternalPlayer = func(_ tvbox.ExternalPlayer, _, title string, _ map[string]string) error {
		if strings.HasSuffix(title, "第2集") {
			return <-ep2
		}
		return <-ep1
	}
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvToggleDefaultExternal()

	a.ext.players, a.ext.scanned = nil, true
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "no player: built-in", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player
	if !tt.HasText("没有找到外部播放器，已改用内置播放器") || tp.ext != tvExtBuiltIn {
		t.Fatalf("texts %v ext=%d", tt.Texts(), tp.ext)
	}

	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "mpv", Name: "mpv"}}, true
	a.tvPlayEpisode(0, 1, 0)
	waitTV(t, a, tt, "launching ep2", func() bool { return tp.loading && tp.pl.vp == nil && tp.res != nil })
	opens := len(opened.urls)
	a.tvPlayEpisode(0, 0, 0) // the user picks another episode while ep2 launches
	waitTV(t, a, tt, "launching ep1", func() bool { return tp.loading && tp.res != nil && tp.epIdx == 0 })
	ep2 <- errors.New("ep2 crashed")
	waitTV(t, a, tt, "stale failure", func() bool { return tt.HasText("外部播放器启动失败：ep2 crashed") })
	if tt.HasText("ep2 crashed，已改用内置播放器") || tp.ext != tvExtAuto || len(opened.urls) != opens {
		t.Fatal("a stale launch failure opened the built-in player")
	}

	ep1 <- errors.New("exec: mpv not found")
	waitTV(t, a, tt, "fallback", func() bool { return tp.pl.vp != nil })
	if !tt.HasText("mpv not found，已改用内置播放器") || tp.ext != tvExtBuiltIn || len(opened.urls) != opens+1 {
		t.Fatalf("texts %v ext=%d", tt.Texts(), tp.ext)
	}
}

// A live channel opens as a live stream, falls over to its next line when one
// fails, and switches lines by hand.
func TestTVLivePlaybackFailover(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvSelectRoot(tvRootLive)
	waitTV(t, a, tt, "live groups", func() bool { return a.tv.liveLoaded })
	if chs := a.tv.liveChannels(); len(chs) != 1 || chs[0].Name != "CCTV-1" {
		t.Fatalf("channels = %+v", chs)
	}
	a.tv.liveFilter = "浙江"
	if chs := a.tv.liveChannels(); len(chs) != 1 || chs[0].Name != "浙江卫视" {
		t.Fatalf("filtered channels = %+v", chs)
	}
	a.tv.liveFilter = ""

	a.tvOpenLive(a.tv.liveChannels()[0])
	waitTV(t, a, tt, "live playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	url, vod, _, _ := opened.last()
	if !a.tvLivePlaying() || url != "http://good/1.m3u8" || vod || a.tv.player.lineIdx != 1 {
		t.Fatalf("live url=%s vod=%v line=%d", url, vod, a.tv.player.lineIdx)
	}
	a.tvEscape()
	if a.tvLivePlaying() || a.tv.player != nil {
		t.Fatal("escape did not leave the live page")
	}
}

// End-to-end verification using the real pure-Go tvbox.Client, real tvbox.Store
// on disk, real media.ExposeProxy, and a real local HTTP server mimicking
// alist-tvbox's /t4/{t4token} API + header-protected MP4 + SRT subtitle + M3U live.
func TestTVRealEndToEndAlistT4Flow(t *testing.T) {
	t.Parallel()
	mp4Bytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "silent.mp4"))
	if err != nil {
		t.Fatalf("read silent.mp4: %v", err)
	}
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/t4/secret123":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{
				"sites": [
					{"key":"csp_FishPanSou","name":"盘搜","type":4,"api":"%s/t4/secret123/v/FishPanSou","searchable":1,"quickSearch":1,"filterable":1},
					{"key":"pg_only","name":"PG老源","type":3,"api":"csp_PgOnly","jar":"./pg.jar"}
				],
				"lives": [{"name":"自建直播","url":"./live.m3u"}]
			}`, srvURL)
		case "/t4/secret123/v/FishPanSou":
			w.Header().Set("Content-Type", "application/json")
			q := r.URL.Query()
			switch {
			case q.Get("play") != "":
				fmt.Fprintf(w, `{
					"parse":0,
					"url":["原画","%s/p/vod/ep1.mp4","备用","%s/p/vod/ep1.mp4"],
					"header":{"Referer":"https://pan.quark.cn/"},
					"subs":[{"name":"中文字幕","lang":"zh","format":"text/srt","url":"%s/subs/ep1.srt"}]
				}`, srvURL, srvURL, srvURL)
			case q.Get("ids") != "":
				fmt.Fprintf(w, `{
					"list":[{
						"vod_id":"quark-101","vod_name":"星际穿越","vod_year":"2014","vod_area":"美国",
						"vod_remarks":"4K原画","vod_content":"<p>穿越虫洞</p>",
						"vod_play_from":"夸克网盘$$$115网盘",
						"vod_play_url":"第1集$ep1-id#第2集$ep2-id$$$原画$115-ep1"
					}]
				}`)
			case q.Get("wd") != "":
				fmt.Fprintf(w, `{"list":[{"vod_id":"quark-101","vod_name":"星际穿越","vod_remarks":"4K原画"}]}`)
			case q.Get("t") != "":
				// Verify base64url ext filter round-trip from UI -> tvbox.Client -> server.
				if ext := q.Get("ext"); ext != "" {
					raw, derr := base64.RawURLEncoding.DecodeString(ext)
					if derr != nil {
						http.Error(w, "bad ext", http.StatusBadRequest)
						return
					}
					var m map[string]string
					_ = json.Unmarshal(raw, &m)
					if m["year"] != "2014" {
						http.Error(w, "unexpected filter", http.StatusBadRequest)
						return
					}
				}
				fmt.Fprintf(w, `{"page":1,"pagecount":1,"total":1,"list":[{"vod_id":"quark-101","vod_name":"星际穿越","vod_remarks":"4K原画"}]}`)
			default:
				fmt.Fprintf(w, `{
					"class":[{"type_id":"movie","type_name":"电影"}],
					"filters":{"movie":[{"key":"year","name":"年份","value":[{"n":"全部","v":""},{"n":"2014","v":"2014"}]}]},
					"list":[{"vod_id":"quark-101","vod_name":"星际穿越","vod_remarks":"4K原画"}]
				}`)
			}
		case "/p/vod/ep1.mp4":
			if r.Header.Get("Referer") != "https://pan.quark.cn/" {
				http.Error(w, "missing referer", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Accept-Ranges", "bytes")
			http.ServeContent(w, r, "ep1.mp4", time.Now(), strings.NewReader(string(mp4Bytes)))
		case "/subs/ep1.srt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			io.WriteString(w, "1\n00:00:01,000 --> 00:00:05,500\n不要温和地走进那个良夜\n")
		case "/t4/live.m3u":
			io.WriteString(w, "#EXTM3U\n#EXTINF:-1 group-title=\"央视\",CCTV-1\n"+srvURL+"/p/vod/ep1.mp4\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	a, tt, opened := newTVTestApp(t, tvbox.New(tvbox.Config{}))
	dir := filepath.Dir(a.settingsFile)

	a.switchMode(modeTVBox)
	a.tvAddSubscription("本地 Alist T4", srvURL+"/t4/secret123")
	waitTV(t, a, tt, "real config loaded", func() bool { return a.tv.loaded != nil && a.tv.homeLoaded })

	if a.tv.loaded.Diag.SkippedType3 != 1 || len(a.tv.sites()) != 1 || a.tv.sites()[0].Key != "csp_FishPanSou" {
		t.Fatalf("unexpected loaded config: sites=%+v diag=%+v", a.tv.sites(), a.tv.loaded.Diag)
	}

	// Category + base64url filter round-trip.
	a.tvSelectCategory("movie")
	waitTV(t, a, tt, "category loaded", func() bool { return a.tv.vodList.loaded && len(a.tv.vodList.items) == 1 })
	a.tvSelectFilter("year", "2014")
	waitTV(t, a, tt, "filtered category loaded", func() bool { return a.tv.vodList.loaded && !a.tv.vodList.loading && len(a.tv.vodList.items) == 1 })

	// Open VOD -> Detail -> Play (multi-stream + header + real SRT subtitle).
	a.tvOpenVod(a.tv.vodList.items[0])
	waitTV(t, a, tt, "real playback + subtitle loaded", func() bool {
		tp := a.tv.player
		return tp != nil && tp.pl.vp != nil && len(tp.cues) == 1
	})
	tp := a.tv.player
	if len(tp.detail.Routes) != 2 || len(tp.res.Streams) != 2 {
		t.Fatalf("routes=%d streams=%d", len(tp.detail.Routes), len(tp.res.Streams))
	}
	if sub := tvbox.ActiveSubtitle(tp.cues, 2*time.Second); sub != "不要温和地走进那个良夜" {
		t.Fatalf("subtitle = %q", sub)
	}
	openedURL, openedVod, openedHeaders, _ := opened.last()
	if openedURL != srvURL+"/p/vod/ep1.mp4" || !openedVod || openedHeaders["Referer"] != "https://pan.quark.cn/" {
		t.Fatalf("opened url=%q vod=%v headers=%v", openedURL, openedVod, openedHeaders)
	}

	// Real external player handoff through media.ExposeProxy serving silent.mp4 without caller needing Referer.
	var handedURL string
	var handMu sync.Mutex
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "iina", Name: "IINA", Path: "/Applications/IINA.app"}}, true
	a.launchExternalPlayer = func(_ tvbox.ExternalPlayer, u, _ string, _ map[string]string) error {
		handMu.Lock()
		handedURL = u
		handMu.Unlock()
		return nil
	}
	a.tvHandoff(tp, false)
	waitTV(t, a, tt, "handoff proxy ready", func() bool {
		handMu.Lock()
		defer handMu.Unlock()
		return handedURL != "" && a.tv.extProxyRelease != nil
	})
	handMu.Lock()
	proxyURL := handedURL
	handMu.Unlock()
	if !strings.HasPrefix(proxyURL, "http://127.0.0.1:") {
		t.Fatalf("expected loopback proxy url, got %q", proxyURL)
	}
	resp, err := http.Get(proxyURL)
	if err != nil {
		t.Fatalf("GET proxy url: %v", err)
	}
	gotMP4, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(gotMP4) != len(mp4Bytes) {
		t.Fatalf("proxy status=%d bytes=%d want=%d", resp.StatusCode, len(gotMP4), len(mp4Bytes))
	}

	// Verify real live M3U relative URL loading.
	a.tvPop()
	a.tvSelectRoot(tvRootLive)
	waitTV(t, a, tt, "live loaded", func() bool { return a.tv.liveLoaded && len(a.tv.liveGroups) == 1 })
	if a.tv.liveGroups[0].Name != "央视" || len(a.tv.liveGroups[0].Channels) != 1 {
		t.Fatalf("live groups = %+v", a.tv.liveGroups)
	}

	// Verify real Store persistence survives closing & reloading from disk.
	a.tvClose()
	reloadedStore := tvbox.NewStore(filepath.Join(dir, "tvbox"))
	st := reloadedStore.LoadState()
	if len(st.Subscriptions) != 1 || st.Subscriptions[0].URL != srvURL+"/t4/secret123" {
		t.Fatalf("persisted state = %+v", st)
	}
}

// With no source, MyTV opens on 发现: shelves and moods load Douban picks,
// and a poster asks for a source, then searches for it once one is added.
func TestTVDiscoverAndMoodSearch(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.disc = map[string][]tvbox.DiscoverItem{
		"movie_hot": {{ID: "d1", Source: "douban", Title: "流浪地球2", Score: "8.3", Year: "2023"}},
		"tv_hot":    {{ID: "d2", Source: "douban", Title: "繁花", Score: "8.7", IsTV: true}},
		"mood:下饭":   {{ID: "d9", Source: "douban", Title: "请回答1988", Score: "9.7", IsTV: true}},
	}
	svc.hits = []tvbox.SearchHit{{SiteKey: "alist", SiteName: "Alist T4", Items: []tvbox.Vod{{ID: "a9", Title: "请回答1988"}}}}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	tv := a.tv
	waitTV(t, a, tt, "发现 loaded", func() bool { return tv.discLoaded && len(tv.discItems) == 1 })
	for _, s := range []string{"还没有片源，现在只能浏览片单。添加片源后，点海报就能直接播放", "流浪地球2", "★ 8.3", "热门电影"} {
		if _, ok := tt.Find(s); !ok {
			t.Fatalf("发现 does not show %q", s)
		}
	}

	if err := tt.Click("热门剧集"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "剧集 shelf", func() bool { return len(tv.discItems) == 1 && tv.discItems[0].Title == "繁花" })
	if err := tt.Click("下饭"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "下饭 picks", func() bool { return len(tv.discItems) == 1 && tv.discItems[0].Title == "请回答1988" })
	if got := strings.Join(svc.calls(), " "); !strings.Contains(got, "discover:tv_hot:1") || !strings.Contains(got, "mood:下饭") {
		t.Fatalf("cine calls = %s", got)
	}

	if err := tt.Click("请回答1988"); err != nil {
		t.Fatal(err)
	}
	const hint = "先添加一个片源，就能直接搜索播放「请回答1988」"
	if !tv.subDialogOpen || (!tt.HasText(hint) && a.toast != hint) {
		t.Fatalf("no source: dialog=%v toast=%q", tv.subDialogOpen, a.toast)
	}
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "pending search", func() bool {
		top := tv.top()
		return top != nil && top.kind == tvPageSearch && !top.search.running && len(top.search.merged()) == 1
	})
	if q := tv.top().search.query; q != "请回答1988" {
		t.Fatalf("searched %q", q)
	}
}

// 同片归并 folds one title from two sites into a card with 2 个片源; the player
// lists both, and switching keeps the episode.
func TestTVMergedSearchAndSwitchAltSource(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.hits = []tvbox.SearchHit{
		{SiteKey: "alist", SiteName: "Alist T4", Items: []tvbox.Vod{{ID: "a1", Title: "漫长的季节"}}},
		{SiteKey: "cms", SiteName: "量子CMS", Items: []tvbox.Vod{{ID: "c1", Title: "漫长的季节"}, {ID: "c2", Title: "繁花"}}},
	}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })

	a.tvSearch("漫长的季节")
	s := a.tv.top().search
	waitTV(t, a, tt, "search done", func() bool { return !s.running })
	if ms := s.merged(); len(ms) != 2 || len(ms[0].Hits) != 2 {
		t.Fatalf("merged = %+v", ms)
	}
	if _, ok := tt.Find("2 个片源"); !ok {
		t.Fatal("merged card has no 2 个片源 badge")
	}
	if err := tt.Click("按站查看"); err != nil {
		t.Fatal(err)
	}
	if tt.Frame(); s.mergedMode || len(s.items()) != 3 {
		t.Fatalf("按站查看 mode=%v items=%d", s.mergedMode, len(s.items()))
	}
	if err := tt.Click("同片归并"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if err := tt.Click("漫长的季节"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player
	if len(tp.altSources) != 2 || tp.altIdx != 0 || tp.site.Key != "alist" {
		t.Fatalf("alts=%d idx=%d site=%s", len(tp.altSources), tp.altIdx, tp.site.Key)
	}
	a.tvPlayEpisode(tp.routeIdx, 1, 0)
	waitTV(t, a, tt, "episode 2", func() bool { return tp.epIdx == 1 && tp.pl.vp != nil })
	tt.Frame()
	if _, ok := tt.Find("片源 (2)"); !ok {
		t.Fatal("drawer has no 片源 row")
	}
	if err := tt.Click("量子CMS"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "switched source", func() bool {
		nt := a.tv.player
		return nt != tp && nt != nil && nt.pl.vp != nil
	})
	nt := a.tv.player
	if nt.site.Key != "cms" || nt.epIdx != 1 || nt.altIdx != 1 || len(nt.altSources) != 2 {
		t.Fatalf("after switch site=%s ep=%d alt=%d/%d", nt.site.Key, nt.epIdx, nt.altIdx, len(nt.altSources))
	}
	svc.mu.Lock()
	details := append([]string(nil), svc.detailCalls...)
	svc.mu.Unlock()
	if details[len(details)-1] != "cms|c1" {
		t.Fatalf("detail calls = %v", details)
	}
	if _, _, plays, _ := svc.snapshot(); plays[len(plays)-1] != "夸克原画|q2" {
		t.Fatalf("plays = %v", plays)
	}
	if n := len(a.tv.stack); n != 2 {
		t.Fatalf("stack depth %d, want search + player", n)
	}
}

// A WebDAV library added in 网盘 persists, browses folder by folder with a
// breadcrumb, and plays a file with its auth header and sibling subtitle;
// global search finds its files too.
func TestTVRemoteLibraryBrowseAndPlay(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	movie := tvbox.RemoteEntry{Path: "/影视/电影/星际穿越.2014.mkv", Name: "星际穿越.2014.mkv", Size: 3_650_722_201}
	svc.remote = map[string][]tvbox.RemoteEntry{
		"/影视":    {{Path: "/影视/电影", Name: "电影", IsDir: true}},
		"/影视/电影": {{Path: "/影视/电影/科幻", Name: "科幻", IsDir: true}, movie},
	}
	svc.remoteFound = []tvbox.RemoteEntry{movie}
	svc.remotePlay = &tvbox.RemotePlayResult{
		URL:     "http://dav/影视/电影/星际穿越.2014.mkv",
		Headers: map[string]string{"Authorization": "Basic dTpw"},
		Subs:    []tvbox.SubtitleTrack{{URL: "http://dav/影视/电影/星际穿越.2014.zh.srt", Name: "星际穿越.2014.zh", Format: "srt"}},
	}
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvSelectRoot(tvRootRemote)
	tt.Frame()
	if err := tt.Click("添加 OpenList / WebDAV"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("WebDAV"); err != nil {
		t.Fatal(err)
	}
	tv := a.tv
	tv.remURL, tv.remUser, tv.remPass, tv.remRoot = "http://dav/", "u", "p", "/影视"
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "root listed", func() bool { return tv.remoteLoaded && tv.remotePath == "/影视" })
	st := tvbox.NewStore(a.tvDir()).LoadState()
	if len(st.Libraries) != 1 || st.Libraries[0].Kind != tvbox.RemoteWebDAV || st.Libraries[0].RootPath != "/影视" {
		t.Fatalf("libraries = %+v", st.Libraries)
	}
	if err := tt.Click("电影"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "folder listed", func() bool { return tv.remotePath == "/影视/电影" && len(tv.remoteEntries) == 2 })
	for _, s := range []string{"根目录", "3.4 GB", "MKV", "科幻"} {
		if _, ok := tt.Find(s); !ok {
			t.Fatalf("网盘 does not show %q", s)
		}
	}

	if err := tt.Click("星际穿越.2014.mkv"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "remote playing", func() bool { return tv.player != nil && tv.player.pl.vp != nil && len(tv.player.cues) > 0 })
	url, vod, hdrs, fp := opened.last()
	if url != svc.remotePlay.URL || !vod || hdrs["Authorization"] != "Basic dTpw" {
		t.Fatalf("opened %q vod=%v headers=%v", url, vod, hdrs)
	}
	if _, _, _, subs := svc.snapshot(); len(subs) == 0 || subs[0] != svc.remotePlay.Subs[0].URL {
		t.Fatalf("subtitle fetches = %v", subs)
	}
	if got := strings.Join(svc.calls(), " "); !strings.Contains(got, "rplay:u@/影视/电影/星际穿越.2014.mkv") {
		t.Fatalf("cine calls = %s", got)
	}
	fp.setPos(5 * time.Minute)
	a.tvCheckpoint(true)
	libKey := tvRemotePrefix + st.Libraries[0].ID
	if h, ok := tv.store.LookupHistory(libKey, movie.Path); !ok || h.Position != 5*time.Minute {
		t.Fatalf("remote history = %+v %v", h, ok)
	}

	a.tvPop()
	tt.Frame()
	if err := tt.Click("根目录"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "breadcrumb up", func() bool { return tv.remotePath == "/影视" && tv.remoteLoaded && !tv.remoteLoading })

	a.tvSearch("星际穿越")
	s := tv.top().search
	waitTV(t, a, tt, "remote search", func() bool { return !s.running })
	ms := s.merged()
	if len(ms) != 1 || ms[0].Hits[0].SiteKey != libKey {
		t.Fatalf("merged = %+v", ms)
	}
	a.tvOpenMergedVod(ms[0])
	waitTV(t, a, tt, "search hit plays", func() bool { return tv.player != nil && tv.player.pl.vp != nil })
	if _, _, _, fp := opened.last(); len(fp.seeks) == 0 || fp.seeks[0] != 5*time.Minute {
		t.Fatalf("remote hit did not resume: seeks=%v", fp.seeks)
	}
}

// 一键测速 fills latencies as sites answer; HLS 去广告 reaches the stream
// options of VOD only, and persists.
func TestTVSiteProbeAndFilterAds(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.probeMs = map[string]int{"alist": 72}
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "home", func() bool { return a.tv.homeLoaded })
	tv := a.tv
	tv.siteMenuOpen = true
	tt.Frame()
	if err := tt.Click("一键测速"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "probed", func() bool { return !tv.probing && len(tv.probes) == 2 })
	if p := tv.probes["alist"]; !p.OK || p.LatencyMs != 72 || tv.probes["cms"].OK {
		t.Fatalf("probes = %+v", tv.probes)
	}
	for _, s := range []string{"72 ms", "超时"} {
		if _, ok := tt.Find(s); !ok {
			t.Fatalf("site menu does not show %q", s)
		}
	}
	tv.siteMenuOpen = false

	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "playing", func() bool { return tv.player != nil && tv.player.pl.vp != nil })
	if _, _, _, fp := opened.last(); !fp.opts.FilterAds {
		t.Fatal("VOD opened without the default ad filter")
	}
	a.tvToggleFilterAds()
	if tv.state.AdsFiltered() || tvbox.NewStore(a.tvDir()).LoadState().AdsFiltered() {
		t.Fatal("ad filter not turned off and saved")
	}
	first := tv.player
	a.tvPlayEpisode(first.routeIdx, 1, 0)
	waitTV(t, a, tt, "episode 2", func() bool { return first.epIdx == 1 && first.pl.vp != nil })
	if _, _, _, fp := opened.last(); fp.opts.FilterAds {
		t.Fatal("ad filter still on after turning it off")
	}
	a.tvToggleFilterAds()
	a.tvOpenLive(tvbox.LiveChannel{Name: "CCTV-1", URLs: []string{"http://good/1.m3u8"}})
	waitTV(t, a, tt, "live", func() bool { return tv.player != nil && tv.player.live && tv.player.pl.vp != nil })
	if _, _, _, fp := opened.last(); fp.opts.FilterAds {
		t.Fatal("live stream got the VOD ad filter")
	}
}

// Picking another 仓库 of a multi-repo subscription, from the site menu or
// from 片源管理, loads that repo; it used to crash MyTV (#87).
func TestTVSwitchDepot(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.cfg.Depots = []tvbox.Depot{{Name: "仓库甲", URL: "http://repo/a"}, {Name: "仓库乙", URL: "http://repo/b"}, {Name: "仓库丙", URL: "http://repo/c"}}
	svc.cfg.ActiveDepot = "http://repo/a"
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("多仓库", "http://repo/index.json")
	tv := a.tv
	waitTV(t, a, tt, "home loaded", func() bool { return tv.homeLoaded })

	switchTo := func(name, url string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		waitTV(t, a, tt, name+" loaded", func() bool {
			return tv.loaded != nil && tv.loaded.ActiveDepot == url && tv.homeLoaded
		})
		if st := tvbox.NewStore(a.tvDir()).LoadState(); st.ActiveDepotURL != url {
			t.Fatalf("saved depot = %q, want %q", st.ActiveDepotURL, url)
		}
	}

	site, _ := tv.activeSite()
	if err := tt.Click("切换站点：" + site.Name); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	switchTo("仓库乙", "http://repo/b")

	a.tvOpenSubDialog()
	tt.Frame()
	switchTo("仓库甲", "http://repo/a")

	if loaded, _, _, _ := svc.snapshot(); strings.Join(loaded, " ") != "http://repo/index.json| http://repo/index.json|http://repo/b http://repo/index.json|http://repo/a" {
		t.Fatalf("LoadConfig calls = %v", loaded)
	}
}

// Pasting 名称|接口地址 lines in 订阅管理 saves them as a config file that loads
// like any subscription and survives a restart.
func TestTVInlineTextConfigImport(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvOpenSubDialog()
	const pasted = "家里 T4|http://nas/t4/a\n量子|http://cms/api.php/provide/vod"
	a.tv.subURL = pasted
	tt.Frame()
	if err := tt.Click("添加"); err != nil {
		t.Fatal(err)
	}
	tv := a.tv
	waitTV(t, a, tt, "pasted config loaded", func() bool { return tv.loaded != nil && len(tv.sites()) == 2 })
	if tv.sites()[0].Key != "家里 T4" || tv.sites()[1].API != "http://cms/api.php/provide/vod" {
		t.Fatalf("sites = %+v", tv.sites())
	}
	st := tvbox.NewStore(a.tvDir()).LoadState()
	if len(st.Subscriptions) != 1 || st.Subscriptions[0].Name != "粘贴的配置 · 2 个站点" {
		t.Fatalf("subscriptions = %+v", st.Subscriptions)
	}
	file := st.Subscriptions[0].URL
	if filepath.Dir(file) != a.tvDir() || !strings.HasPrefix(filepath.Base(file), "inline-") {
		t.Fatalf("saved at %q", file)
	}
	if tv.subURL != "" || tv.subErr != "" {
		t.Fatalf("form not cleared: url=%q err=%q", tv.subURL, tv.subErr)
	}

	a.tvAddSubscriptionOrText("", pasted)
	waitTV(t, a, tt, "re-paste", func() bool { return !tv.subSubmitting })
	if n := len(tvbox.NewStore(a.tvDir()).LoadState().Subscriptions); n != 1 {
		t.Fatalf("pasting the same text again made %d subscriptions", n)
	}

	a.tvClose()
	a.switchMode(modeRenren)
	a.switchMode(modeTVBox)
	waitTV(t, a, tt, "reloaded after restart", func() bool { return a.tv.loaded != nil && len(a.tv.sites()) == 2 })
}

// End-to-end integration test against the real tvbox.Client and media.ExposeProxy:
// pasted M3U live groups survive reload and switch to 直播; fullwidth pipe site
// import works; OpenList remote library accepts bare host:port, browses, and
// plays with sibling subtitle; VOD HLS ad burst is stripped via FilterAds proxy.
func TestTVRealCineFlowEndToEnd(t *testing.T) {
	t.Parallel()
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/list":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			p, _ := body["path"].(string)
			w.Header().Set("Content-Type", "application/json")
			if p == "/剧集" {
				io.WriteString(w, `{"code":200,"message":"success","data":{"total":2,"content":[{"name":"第1集.mp4","size":2048,"is_dir":false,"sign":"s1"},{"name":"第1集.chs.srt","size":64,"is_dir":false,"sign":"sub1"}]}}`)
			} else {
				io.WriteString(w, `{"code":200,"message":"success","data":{"total":1,"content":[{"name":"剧集","is_dir":true}]}}`)
			}
		case "/api/fs/get":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"code":200,"message":"success","data":{"name":"第1集.mp4","is_dir":false,"raw_url":"%s/hls/ad-vod.m3u8"}}`, srvURL)
		case "/d/剧集/第1集.chs.srt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			io.WriteString(w, "1\n00:00:01,000 --> 00:00:04,000\n网盘同名字幕正常\n")
		case "/hls/ad-vod.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:20\n"+
				"#EXTINF:20.0,\nseg0.ts\n#EXTINF:20.0,\nseg1.ts\n"+
				"#EXT-X-DISCONTINUITY\n#EXTINF:5.0,\nad0.ts\n#EXTINF:5.0,\nad1.ts\n#EXT-X-DISCONTINUITY\n"+
				"#EXTINF:20.0,\nseg2.ts\n#EXTINF:20.0,\nseg3.ts\n#EXT-X-ENDLIST\n")
		case "/cms":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"class":[{"type_id":"1","type_name":"电影"}],"list":[{"vod_id":"1","vod_name":"测试影片"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	a, tt, _ := newTVTestApp(t, tvbox.New(tvbox.Config{}))
	a.switchMode(modeTVBox)

	// 1) Pasted #EXTM3U playlist preserves groups and auto-switches to 直播.
	a.tvAddSubscriptionOrText("", "#EXTM3U\n#EXTINF:-1 group-title=\"央视\",CCTV-1\n"+srvURL+"/hls/ad-vod.m3u8\n#EXTINF:-1 group-title=\"卫视\",湖南卫视\n"+srvURL+"/hls/ad-vod.m3u8\n")
	waitTV(t, a, tt, "pasted m3u loaded", func() bool { return a.tv.loaded != nil && a.tv.liveLoaded && len(a.tv.liveGroups) == 2 })
	if a.tv.root != tvRootLive || a.tv.liveGroups[0].Name != "央视" || a.tv.liveGroups[1].Name != "卫视" {
		t.Fatalf("root=%v groups=%+v", a.tv.root, a.tv.liveGroups)
	}

	// 2) Fullwidth pipe single-line import is recognized as inline text and loads CMS home.
	a.tvAddSubscriptionOrText("", "全角测源｜"+srvURL+"/cms")
	waitTV(t, a, tt, "fullwidth site loaded", func() bool {
		return a.tv.loaded != nil && len(a.tv.sites()) == 1 && a.tv.sites()[0].Name == "全角测源"
	})

	// 3) OpenList library added with bare host:port (no http://) browses and plays with sibling subtitle.
	a.tvOpenRemoteDialog()
	a.tv.remName = "本地OpenList"
	a.tv.remURL = strings.TrimPrefix(srvURL, "http://")
	a.tv.remRoot = "/"
	a.tvAddRemoteLib()
	waitTV(t, a, tt, "openlist root", func() bool { return a.tv.remoteLoaded && len(a.tv.remoteEntries) == 1 })
	a.tvBrowseRemote("/剧集")
	waitTV(t, a, tt, "openlist dir", func() bool {
		return a.tv.remotePath == "/剧集" && len(a.tv.remoteEntries) == 1 && !a.tv.remoteLoading
	})
	lib, _ := a.tv.remoteLib()
	a.tvOpenRemoteFile(lib, a.tv.remoteEntries[0])
	waitTV(t, a, tt, "openlist play + subtitle", func() bool {
		tp := a.tv.player
		return tp != nil && tp.pl.vp != nil && len(tp.cues) == 1
	})
	if sub := tvbox.ActiveSubtitle(a.tv.player.cues, 2*time.Second); sub != "网盘同名字幕正常" {
		t.Fatalf("remote subtitle = %q", sub)
	}

	// 4) Real media.ExposeProxy strips the short discontinuity ad burst when FilterAds=true.
	proxied, release, err := media.ExposeProxy(context.Background(), srvURL+"/hls/ad-vod.m3u8", media.StreamOptions{
		Client:    a.tv.svc.MediaClient(),
		FilterAds: true,
	}, true)
	if err != nil {
		t.Fatalf("ExposeProxy: %v", err)
	}
	defer release()
	resp, err := http.Get(proxied)
	if err != nil {
		t.Fatalf("GET proxied m3u8: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	var keptSegs []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "http://") {
			continue
		}
		if seg, err := url.Parse(line); err == nil {
			if dec, err := base64.RawURLEncoding.DecodeString(seg.Query().Get("u")); err == nil {
				keptSegs = append(keptSegs, filepath.Base(string(dec)))
			}
		}
	}
	if strings.Join(keptSegs, ",") != "seg0.ts,seg1.ts,seg2.ts,seg3.ts" || strings.Contains(text, "#EXT-X-DISCONTINUITY") {
		t.Fatalf("FilterAds proxy kept=%v, want seg0..seg3 without discontinuity:\n%s", keptSegs, text)
	}
}

func TestTVOpenListDirectoryPlaylist(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		content := `[{"name":"剧集","is_dir":true}]`
		switch r.URL.Path {
		case "/api/fs/list":
			if req.Path == "/剧集" {
				content = `[{"name":"第10集.mp4"},{"name":"第2集.srt"},{"name":"第2集.mp4"},{"name":"子文件夹.mp4","is_dir":true},{"name":"第11集.mp4"},{"name":"README.txt"},{"name":"第1集.mp4"}]`
			}
			fmt.Fprintf(w, `{"code":200,"data":{"content":%s}}`, content)
		case "/api/fs/get":
			fmt.Fprintf(w, `{"code":200,"data":{"raw_url":%q}}`, "/stream"+(&url.URL{Path: req.Path}).EscapedPath())
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt, opened := newTVTestApp(t, tvbox.New(tvbox.Config{}))
	a.switchMode(modeTVBox)
	a.tvOpenRemoteDialog()
	a.tv.remURL = srv.URL
	a.tvAddRemoteLib()
	waitTV(t, a, tt, "OpenList root", func() bool { return a.tv.remoteLoaded && !a.tv.remoteLoading })
	if err := tt.Click("剧集"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "OpenList folder", func() bool { return a.tv.remotePath == "/剧集" && !a.tv.remoteLoading })
	lib, _ := a.tv.remoteLib()
	site := tvRemotePrefix + lib.ID
	clicked := "/剧集/第2集.mp4"
	if err := a.tv.store.SaveHistory(tvbox.HistoryEntry{SiteKey: site, VodID: clicked, Position: 5 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("第2集.mp4"); err != nil {
		t.Fatal(err)
	}
	waitPlaying := func(name string) *fakeHGVideoPlayer {
		t.Helper()
		want := "/剧集/" + name + ".mp4"
		waitTV(t, a, tt, name, func() bool {
			raw, _, _, _ := opened.last()
			u, _ := url.Parse(raw)
			tp := a.tv.player
			return tp != nil && tp.pl.vp != nil && tp.vod.ID == want && u != nil && u.Path == "/stream"+want
		})
		if page := a.tv.top(); page == nil || page.title != name {
			t.Fatalf("player page = %+v, want title %s", page, name)
		}
		_, _, _, fp := opened.last()
		return fp
	}
	fp := waitPlaying("第2集")
	tp := a.tv.player
	if tp.epIdx != 1 || tp.resume != 5*time.Minute {
		t.Fatalf("start index=%d, resume=%s", tp.epIdx, tp.resume)
	}
	checkOrder := func(want ...string) {
		t.Helper()
		var got []string
		for _, ep := range tp.episodes() {
			got = append(got, ep.Name)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("playlist = %v, want %v", got, want)
		}
	}
	checkOrder("第1集.mp4", "第2集.mp4", "第10集.mp4", "第11集.mp4")
	fp.setPos(40 * time.Minute)
	fp = waitPlaying("第10集")
	fp.setPos(6 * time.Minute)
	if !tp.drawerOpen {
		if err := tt.Click("展开侧栏"); err != nil {
			t.Fatal(err)
		}
	}
	if err := tt.Click("正序"); err != nil {
		t.Fatal(err)
	}
	checkOrder("第11集.mp4", "第10集.mp4", "第2集.mp4", "第1集.mp4")
	if tp.epIdx != 1 || tp.pl.vp != fp || tp.currentPos() != 6*time.Minute {
		t.Fatalf("reversing changed the active file or position: index=%d pos=%s", tp.epIdx, tp.currentPos())
	}
	fp.setPos(40 * time.Minute)
	waitPlaying("第2集")
	if err := tt.Click("倒序"); err != nil {
		t.Fatal(err)
	}
	checkOrder("第1集.mp4", "第2集.mp4", "第10集.mp4", "第11集.mp4")
	for _, id := range []string{clicked, "/剧集/第10集.mp4"} {
		h, ok := a.tv.store.LookupHistory(site, id)
		if !ok || h.EpisodeIdx != 0 || h.Position != 40*time.Minute {
			t.Fatalf("history for %s = %+v, found=%t", id, h, ok)
		}
	}
}

// A subscription or netdisk that does not work is never saved: the list and
// the subscription in use stay as they were, and the error says in Chinese
// what to fix.
func TestTVBadSourcesLeaveWorkingOneInPlace(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tv.json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"sites":[{"key":"cms","name":"测试站","type":1,"api":"http://%s/cms"}]}`, r.Host)
		case "/page":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html><body>欢迎</body></html>")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := "http://" + ln.Addr().String() // nothing listens there once closed
	ln.Close()

	a, tt, _ := newTVTestApp(t, tvbox.New(tvbox.Config{}))
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", srv.URL+"/tv.json")
	waitTV(t, a, tt, "working subscription", func() bool { return a.tv.loaded != nil })
	good := a.tv.activeSubID

	for _, c := range []struct{ in, want string }{
		{"你好这是什么", "这不是订阅地址"},
		{refused + "/tv.json", "服务器拒绝连接"},
		{srv.URL + "/page", "不是 TVBox 订阅"},
		{srv.URL + "/gone.json", "HTTP 404"},
	} {
		a.tvAddSubscription("", c.in)
		waitTV(t, a, tt, "rejected "+c.in, func() bool { return !a.tv.subSubmitting })
		if !strings.Contains(a.tv.subErr, c.want) {
			t.Errorf("adding %q: error %q, want it to say %q", c.in, a.tv.subErr, c.want)
		}
	}
	st := tvbox.NewStore(a.tvDir()).LoadState()
	if len(st.Subscriptions) != 1 || st.ActiveSubID != good || a.tv.activeSubID != good || a.tv.loaded == nil {
		t.Fatalf("after bad addresses: subscriptions=%+v active=%q (want %q) loaded=%v", st.Subscriptions, st.ActiveSubID, good, a.tv.loaded != nil)
	}

	a.tvOpenRemoteDialog()
	a.tv.remURL = strings.TrimPrefix(refused, "http://")
	a.tvAddRemoteLib()
	waitTV(t, a, tt, "netdisk rejected", func() bool { return !a.tv.remSubmitting })
	if !a.tv.remoteDialogOpen || !strings.Contains(a.tv.remErr, "服务器拒绝连接") {
		t.Fatalf("dialog open=%v error=%q", a.tv.remoteDialogOpen, a.tv.remErr)
	}
	if n := len(tvbox.NewStore(a.tvDir()).LoadState().Libraries); n != 0 {
		t.Fatalf("an unreachable netdisk was saved: %d libraries", n)
	}
}

// fakeTVUI is fakeTVService with the T3 engine's dialog bridge and the
// netdisk cookie writer: it records what MyTV sends back, and holds Play while
// playGate is open, as a spider does while its login code waits for a scan.
type fakeTVUI struct {
	*fakeTVService
	mu       sync.Mutex
	inputs   []string
	actions  []string
	playGate chan struct{}
	playErr  error
}

func (f *fakeTVUI) CompanionUIEvents(context.Context, int64, int) (*tvbox.CompanionUIEventsResp, error) {
	return nil, nil
}
func (f *fakeTVUI) SendCompanionUIInput(_ context.Context, p map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs = append(f.inputs, fmt.Sprint(p["type"], ":", p["dialog"]))
	return nil
}
func (f *fakeTVUI) SpiderAction(_ context.Context, s tvbox.Site, action string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, s.Key+":"+action)
	return "{}", nil
}
func (f *fakeTVUI) Play(ctx context.Context, s tvbox.Site, flag, u string) (*tvbox.PlayResult, error) {
	f.mu.Lock()
	gate, err := f.playGate, f.playErr
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if err != nil {
		return nil, err
	}
	return f.fakeTVService.Play(ctx, s, flag, u)
}
func (f *fakeTVUI) QuarkQRGenerate(context.Context) (string, string, error)      { return "", "", nil }
func (f *fakeTVUI) QuarkQRPoll(context.Context, string) (string, string, error)  { return "", "", nil }
func (f *fakeTVUI) PushCompanionPanCookie(context.Context, string, string) error { return nil }
func (f *fakeTVUI) ClearCompanionPanCookie(context.Context, string) error        { return nil }

func (f *fakeTVUI) log() (inputs, actions string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.inputs, ","), strings.Join(f.actions, ",")
}

// tvTestSpiders are 饭太硬's netdisk config center and a netdisk site.
var tvTestSpiders = []tvbox.Site{
	{Key: "MDrive", Name: "🗂我的云盘┃配置", Type: tvbox.SiteSpider, API: "csp_MyDriveGuard"},
	{Key: "玩偶", Name: "👽玩偶哥哥┃4K弹幕", Type: tvbox.SiteSpider, API: "csp_WoGGGuard"},
}

// tvQRDialog is a spider's login code dialog: one picture.
func tvQRDialog(t *testing.T, id int) *tvbox.CompanionUIDialog {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return &tvbox.CompanionUIDialog{ID: id, Content: &tvbox.CompanionUINode{ID: 100 + id, Kind: "group", Children: []*tvbox.CompanionUINode{
		{ID: 200 + id, Kind: "image", PNG: base64.StdEncoding.EncodeToString(b.Bytes())},
	}}}
}

const tvTestScanHint = "网盘源需使用夸克APP扫码登录（扫了无反应的到设置里改下Doh或DNS）"

// A spider's login code opens over its netdisk list, as 饭太硬's 登入自己网盘
// does: the code says which app scans it instead of toasting that every few
// seconds, and once it expires the list it came from is back.
func TestTVSpiderDialogsStackWithScanHint(t *testing.T) {
	t.Parallel()
	svc := &fakeTVUI{fakeTVService: newFakeTVService()}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	tv := a.tv
	list := &tvbox.CompanionUIDialog{ID: 1, Content: &tvbox.CompanionUINode{ID: 2, Kind: "group", Children: []*tvbox.CompanionUINode{
		{ID: 5, Kind: "button", Text: "我的夸父- 未登录", Clickable: true},
	}}}
	for _, ev := range []tvbox.CompanionUIEvent{
		{Type: "show", Dialog: list},
		{Type: "toast", Text: tvTestScanHint},
		{Type: "show", Dialog: tvQRDialog(t, 2)},
		{Type: "update", Dialog: list}, // the spider refreshes the list under the code
		{Type: "toast", Text: tvTestScanHint},
	} {
		a.tvApplyCompanionUIEvent(tv, ev)
	}
	tvFrames(a, tt, 1)
	if !tt.HasText("打开夸克 App，扫一扫上面的二维码，在手机上确认登录") || tt.HasText("我的夸父- 未登录") {
		t.Fatal("the code, with the app that scans it, is not what shows")
	}
	if a.toast == tvTestScanHint {
		t.Fatal("the scan hint was toasted")
	}

	a.tvApplyCompanionUIEvent(tv, tvbox.CompanionUIEvent{Type: "toast", Text: "登录超时，请重新扫码"})
	if a.toast != "登录超时，请重新扫码" {
		t.Fatalf("toast = %q, want the timeout", a.toast)
	}
	a.tvApplyCompanionUIEvent(tv, tvbox.CompanionUIEvent{Type: "dismiss", ID: 2})
	tvFrames(a, tt, 1)
	if !tt.HasText("我的夸父- 未登录") {
		t.Fatal("the netdisk list is not back after the code expired")
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "list cancelled", func() bool { in, _ := svc.log(); return in == "cancel:1" })
	if tv.topDialog() != nil {
		t.Fatal("a dialog still shows after closing the last one")
	}
}

func TestTVNetdiskDetailRetry(t *testing.T) {
	for _, login := range []bool{false, true} {
		t.Run(fmt.Sprintf("login=%t", login), func(t *testing.T) {
			svc := &fakeTVUI{fakeTVService: newFakeTVService()}
			svc.cfg.Sites = append(slices.Clone(tvTestSites), tvTestSpiders...)
			svc.pages["2"] = []tvbox.Vod{{ID: "login", Title: "登入自己网盘", Action: "LoginShow"}}
			svc.detail = &tvbox.VodDetail{}
			if login {
				svc.detail.Routes = []tvbox.PlayRoute{{Flag: "夸克原画#0102"}, {Flag: "百度原画#0103"}}
			}
			a, tt, _ := newTVTestApp(t, svc)
			a.switchMode(modeTVBox)
			a.tvAddSubscription("", "http://nas/t4/tok")
			waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
			a.tvOpenVod(tvbox.Vod{SiteKey: "玩偶", ID: "disk", Title: "火旺"})
			waitTV(t, a, tt, "empty detail", func() bool { return a.tv.player.detailErr != "" })
			tvFrames(a, tt, 2)
			if !tt.HasText("打开内置配置中心") || login && !tt.HasText("百度原画#0103") {
				t.Fatalf("no setup path: %v", tt.Texts())
			}
			svc.fakeTVService.mu.Lock()
			svc.detail = &tvbox.VodDetail{Routes: []tvbox.PlayRoute{{Flag: "夸克原画#0102", Episodes: []tvbox.Episode{{Name: "[1.13GB] E01.iso", URL: "q1"}}}}}
			svc.fakeTVService.mu.Unlock()
			if login {
				if err := tt.Click("打开内置配置中心"); err != nil {
					t.Fatal(err)
				}
				waitTV(t, a, tt, "login", func() bool { _, act := svc.log(); return act == "MDrive:LoginShow" })
				a.tvApplyCompanionUIEvent(a.tv, tvbox.CompanionUIEvent{Type: "show", Dialog: tvQRDialog(t, 1)})
				a.tvApplyCompanionUIEvent(a.tv, tvbox.CompanionUIEvent{Type: "dismiss", ID: 1})
			} else if err := tt.Click("重试"); err != nil {
				t.Fatal(err)
			}
			waitTV(t, a, tt, "reloaded episode", func() bool { return a.tv.player.pl.vp != nil && tt.HasText("E01") })
			if _, _, plays, _ := svc.snapshot(); strings.Join(plays, ",") != "夸克原画#0102|q1" {
				t.Fatalf("play = %v", plays)
			}
		})
	}
}

func TestTVNetdiskUnlockAnotherRoute(t *testing.T) {
	svc := &fakeTVUI{fakeTVService: newFakeTVService()}
	svc.cfg.Sites = append(slices.Clone(tvTestSites), tvTestSpiders...)
	svc.pages["2"] = []tvbox.Vod{{ID: "login", Title: "登入自己网盘", Action: "LoginShow"}}
	ready := tvbox.PlayRoute{Flag: "夸克原画#0102", Episodes: []tvbox.Episode{{Name: "E01.iso", URL: "q1"}}}
	svc.detail = &tvbox.VodDetail{Routes: []tvbox.PlayRoute{{Flag: "百度原画#0103"}, ready}}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "玩偶", ID: "disk", Title: "火旺"})
	waitTV(t, a, tt, "ready drive", func() bool { return a.tv.player.pl.vp != nil })
	if err := tt.Click("百度原画#0103 · 网盘配置"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "login", func() bool { _, act := svc.log(); return act == "MDrive:LoginShow" })
	svc.fakeTVService.mu.Lock()
	svc.detail = &tvbox.VodDetail{Routes: []tvbox.PlayRoute{ready, {Flag: "百度原画#0103", Episodes: []tvbox.Episode{{Name: "E01.iso", URL: "b1"}}}}}
	svc.fakeTVService.mu.Unlock()
	a.tvApplyCompanionUIEvent(a.tv, tvbox.CompanionUIEvent{Type: "show", Dialog: tvQRDialog(t, 2)})
	a.tvApplyCompanionUIEvent(a.tv, tvbox.CompanionUIEvent{Type: "dismiss", ID: 2})
	waitTV(t, a, tt, "selected drive", func() bool {
		_, _, plays, _ := svc.snapshot()
		return strings.Join(plays, ",") == "夸克原画#0102|q1,百度原画#0103|b1"
	})
}

// When playing a netdisk title pops the spider's login code and it expires,
// the error offers 重新扫码 rather than a config page the spider does not
// have. 饭太硬's spider shows that code once per run, so 重新扫码 opens its
// config center's login list and presses 我的夸父 for the user; closing the
// dialogs once logged in plays again.
func TestTVPlayQRLoginOffersRescan(t *testing.T) {
	t.Parallel()
	svc := &fakeTVUI{fakeTVService: newFakeTVService(), playGate: make(chan struct{}),
		playErr: fmt.Errorf("%w: 未扫码登录无法观看", tvbox.ErrNoPlayableURL)}
	svc.cfg.Sites = append(slices.Clone(tvTestSites), tvTestSpiders...)
	svc.pages["2"] = []tvbox.Vod{{ID: "0000", Title: "登入自己网盘", Action: "LoginShow"}}
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	tv := a.tv
	a.tvOpenVod(tvbox.Vod{SiteKey: "玩偶", ID: "92199", Title: "从邪恶中拯救我"})
	waitTV(t, a, tt, "resolving", func() bool { return tv.player != nil && tv.player.detailLoaded && tv.player.loading })
	for _, ev := range []tvbox.CompanionUIEvent{
		{Type: "toast", Text: tvTestScanHint},
		{Type: "show", Dialog: tvQRDialog(t, 1)},
		{Type: "toast", Text: "登录超时，请重新扫码"},
		{Type: "dismiss", ID: 1},
	} {
		a.tvApplyCompanionUIEvent(tv, ev)
	}
	close(svc.playGate)
	waitTV(t, a, tt, "failed", func() bool { return tv.player.errMsg != "" })
	tvFrames(a, tt, 1)
	if !tt.HasText("用夸克 App 扫一扫") {
		t.Fatal("the error does not say to scan with 夸克")
	}
	if _, ok := tt.Find("打开内置配置中心"); ok {
		t.Fatal("offered the config page 饭太硬's spider does not serve")
	}

	if err := tt.Click("重新扫码"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "login list asked for", func() bool { _, act := svc.log(); return act == "MDrive:LoginShow" })
	list := &tvbox.CompanionUIDialog{ID: 2, Content: &tvbox.CompanionUINode{ID: 20, Kind: "group", Children: []*tvbox.CompanionUINode{
		{ID: 21, Kind: "button", Text: "我的优汐- 未登录", Clickable: true},
		{ID: 22, Kind: "button", Text: "我的夸父- 未登录", Clickable: true},
	}}}
	a.tvApplyCompanionUIEvent(tv, tvbox.CompanionUIEvent{Type: "show", Dialog: list})
	waitTV(t, a, tt, "夸父 pressed", func() bool { in, _ := svc.log(); return in == "click:2" })
	if tv.player.errMsg == "" {
		t.Fatal("played again before the user logged in")
	}

	// The user scans the fresh code, then closes the list.
	svc.mu.Lock()
	svc.playGate, svc.playErr = nil, nil
	svc.mu.Unlock()
	a.tvApplyCompanionUIEvent(tv, tvbox.CompanionUIEvent{Type: "show", Dialog: tvQRDialog(t, 3)})
	a.tvApplyCompanionUIEvent(tv, tvbox.CompanionUIEvent{Type: "dismiss", ID: 3})
	tvFrames(a, tt, 1)
	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "playing after the scan", func() bool {
		url, _, _, _ := opened.last()
		return url == svc.play.URL && tv.player.errMsg == ""
	})
}

// 片源管理's 扫码登录 finds the config center's login card in its categories,
// past the 清除…Cookie cards, and runs it, closing the dialog for the one the
// spider opens.
func TestTVNetdiskLoginRunsConfigCenterCard(t *testing.T) {
	t.Parallel()
	svc := &fakeTVUI{fakeTVService: newFakeTVService()}
	svc.cfg.Sites = append(slices.Clone(tvTestSites), tvTestSpiders...)
	svc.pages["2"] = []tvbox.Vod{
		{ID: "2222", Title: "清除夸父Cookie", Action: "quarkClean"},
		{ID: "0000", Title: "登入自己网盘", Action: "LoginShow"},
	}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenSubDialog()
	tvFrames(a, tt, 1)
	if err := tt.Click("扫码登录"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "login card run", func() bool { _, act := svc.log(); return act == "MDrive:LoginShow" })
	if a.tv.subDialogOpen {
		t.Fatal("片源管理 stayed open over the login dialog")
	}
}

// 饭太硬's 我的云盘┃配置 lists the user's netdisk files beside its config
// cards: a file has no action and plays from its detail, resuming where
// 继续观看 left it (#200).
func TestTVConfigCenterFilePlays(t *testing.T) {
	t.Parallel()
	svc := &fakeTVUI{fakeTVService: newFakeTVService()}
	svc.cfg.Sites = append(slices.Clone(tvTestSites), tvTestSpiders...)
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVodAt("MDrive", tvbox.Vod{SiteKey: "MDrive", ID: "夸父@fid1", Title: "[1.73GB] 1080p 1.mp4"}, 1, "", 0)
	waitTV(t, a, tt, "playing", func() bool {
		svc.fakeTVService.mu.Lock()
		defer svc.fakeTVService.mu.Unlock()
		return len(svc.playCalls) > 0
	})
	if got := svc.playCalls[len(svc.playCalls)-1]; got != "夸克原画|q2" {
		t.Fatalf("played %q, want episode 2 of the file", got)
	}
}

// 王二小's 🐮配置┃中心🐮 cards have no action either: their detail pops the
// spider's dialog and has nothing to play, so no player opens.
func TestTVConfigCenterCardRunsDetail(t *testing.T) {
	t.Parallel()
	svc := &fakeTVUI{fakeTVService: newFakeTVService()}
	svc.cfg.Sites = append(slices.Clone(tvTestSites), tvbox.Site{Key: "Wexconfig", Name: "🐮配置┃中心🐮", Type: tvbox.SiteSpider, API: "csp_PanConfigGuard"})
	svc.detail = &tvbox.VodDetail{Vod: tvbox.Vod{ID: "quark", Title: "设置成功后刷新配置中心"}}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "Wexconfig", ID: "quark", Title: "夸克扫码登录"})
	waitTV(t, a, tt, "detail run", func() bool {
		svc.fakeTVService.mu.Lock()
		defer svc.fakeTVService.mu.Unlock()
		return slices.Contains(svc.detailCalls, "Wexconfig|quark")
	})
	tvFrames(a, tt, 2)
	if a.tv.player != nil {
		t.Fatal("a config card opened the player")
	}
	if strings.HasPrefix(a.toast, "操作失败") || strings.Contains(a.toast, "没有可播放") {
		t.Fatalf("toast %q", a.toast)
	}
}

// 片源管理 opens over an empty 片库, whose onboarding card has its own 添加订阅
// form: the two forms show at once and must not share their fields.
func TestTVSubDialogOverOnboarding(t *testing.T) {
	t.Parallel()
	a, tt, _ := newTVTestApp(t, newFakeTVService())
	a.switchMode(modeTVBox)
	a.tvSelectRoot(tvRootVod)
	tt.Frame()
	a.tvOpenSubDialog()
	tt.Frame()
	if !tt.HasText("先添加一个片源") || !tt.HasText("片源管理") {
		t.Fatal("onboarding card or 片源管理 not shown")
	}
}

func TestTVOneClickCineFlowSources(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	tt.Frame()
	if err := tt.Click("片库"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("一键接入内置片源"); err != nil {
		t.Fatalf("click builtin CineFlow button: %v", err)
	}
	waitTV(t, a, tt, "cineflow builtin loaded", func() bool {
		return a.tv.loaded != nil && len(a.tv.sites()) == 11 && a.tv.homeLoaded
	})
	st := tvbox.NewStore(a.tvDir()).LoadState()
	if len(st.Subscriptions) != 1 || st.Subscriptions[0].URL != tvbox.BuiltinCineFlowURL || !a.tv.hasBuiltinCineFlow() {
		t.Fatalf("builtin subscription = %+v", st.Subscriptions)
	}
}

// tvFrames runs n frames, applying what background work posted.
func tvFrames(a *app, tt *ui.Tester, n int) {
	for range n {
	drain:
		for {
			select {
			case fn := <-a.posted:
				fn()
			default:
				break drain
			}
		}
		tt.Frame()
	}
}

func (f *fakeHGVideoPlayer) seekLog() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.seeks...)
}

func (f *fakeHGVideoPlayer) setDur(d time.Duration) {
	f.mu.Lock()
	f.dur = d
	f.mu.Unlock()
}

// Searches land in the history newest first; on 发现 a tag searches again,
// its × forgets it, and 清空 forgets them all, on disk too.
func TestTVSearchHistoryCloud(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.disc = map[string][]tvbox.DiscoverItem{"movie_hot": {{ID: "d1", Source: "douban", Title: "流浪地球2"}}}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	tv := a.tv

	for _, q := range []string{"繁花", "漫长的季节", " 繁花 "} {
		a.tvSearch(q)
	}
	want := []string{"繁花", "漫长的季节"}
	if got := tv.state.SearchHistory; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("history = %v, want %v", got, want)
	}
	if got := tvbox.NewStore(a.tvDir()).LoadState().SearchHistory; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("saved history = %v", got)
	}

	a.tvSelectRoot(tvRootDiscover)
	waitTV(t, a, tt, "发现 with history", func() bool { _, ok := tt.Find("漫长的季节"); return tv.discLoaded && ok })
	if err := tt.Click("漫长的季节"); err != nil {
		t.Fatal(err)
	}
	if top := tv.top(); top == nil || top.kind != tvPageSearch || top.search.query != "漫长的季节" || tv.state.SearchHistory[0] != "漫长的季节" {
		t.Fatalf("tag did not search again: top=%+v history=%v", top, tv.state.SearchHistory)
	}

	a.tvPop()
	tvFrames(a, tt, 2)
	if err := tt.Click("删除搜索记录 繁花"); err != nil {
		t.Fatal(err)
	}
	if got := tv.state.SearchHistory; len(got) != 1 || got[0] != "漫长的季节" {
		t.Fatalf("after ×: %v", got)
	}
	tvFrames(a, tt, 1)
	if err := tt.Click("清空搜索历史"); err != nil {
		t.Fatal(err)
	}
	tvFrames(a, tt, 1)
	if len(tv.state.SearchHistory) != 0 || len(tvbox.NewStore(a.tvDir()).LoadState().SearchHistory) != 0 || tt.HasText("搜索历史") {
		t.Fatalf("清空 left %v", tv.state.SearchHistory)
	}
}

// A rule set from the 片头片尾 menu is saved per title: reaching the outro
// moves to the next episode, which starts past the intro once; dragging back
// into the intro stays there; the last episode plays its outro.
func TestTVSkipIntroOutro(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })

	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	_, _, _, fp := opened.last()
	for _, label := range []string{"片头片尾", "片头 90s", "片尾 120s"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tvFrames(a, tt, 1)
	}
	if r := tvbox.NewStore(a.tvDir()).GetSkipRule("alist", "v1"); r != (tvbox.SkipRule{IntroSec: 90, OutroSec: 120}) {
		t.Fatalf("saved rule = %+v", r)
	}
	if s := fp.seekLog(); len(s) != 0 {
		t.Fatalf("episode already playing was seeked: %v", s)
	}

	fp.setPos(40*time.Minute - 100*time.Second)
	sawOutro := false
	waitTV(t, a, tt, "outro skipped", func() bool {
		sawOutro = sawOutro || tt.HasText("已跳过片尾，播放下一集")
		return a.tv.player.epIdx == 1 && a.tv.player.pl.vp != nil
	})
	if !sawOutro {
		t.Fatal("no 已跳过片尾 toast")
	}
	tp := a.tv.player
	_, _, _, fp2 := opened.last()
	tvFrames(a, tt, 1)
	if s := fp2.seekLog(); len(s) != 1 || s[0] != 90*time.Second || !tt.HasText("已跳过片头 1:30") {
		t.Fatalf("intro: seeks=%v texts=%v", s, tt.Texts())
	}

	a.tvSeek(tp, 10*time.Second)
	tvFrames(a, tt, 3)
	if s := fp2.seekLog(); len(s) != 2 || fp2.Position() != 10*time.Second {
		t.Fatalf("intro skipped twice: seeks=%v pos=%v", s, fp2.Position())
	}

	fp2.setPos(40*time.Minute - 100*time.Second)
	tvFrames(a, tt, 3)
	if tp.epIdx != 1 || tp.finished || a.tv.player != tp {
		t.Fatalf("last episode skipped its outro: ep=%d finished=%v", tp.epIdx, tp.finished)
	}
}

// When the player reports no duration at first, the start is settled once it
// does: a position saved at the very end starts over past the intro instead
// of ending at once, and a resume seek the player dropped is sent again.
func TestTVStartWaitsForDuration(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, opened := newTVTestApp(t, svc)
	open := a.openTVStream
	a.openTVStream = func(ctx context.Context, rawURL string, opts media.StreamOptions, native, vod bool) (players, error) {
		pl, err := open(ctx, rawURL, opts, native, vod)
		if fp, ok := pl.vp.(*fakeHGVideoPlayer); ok {
			fp.setDur(0)
		}
		return pl, err
	}
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	if _, err := a.ensureTV().store.SetSkipRule("alist", "v1", tvbox.SkipRule{IntroSec: 90}); err != nil {
		t.Fatal(err)
	}

	end := 40*time.Minute - 500*time.Millisecond
	a.tvOpenVodAt("alist", tvbox.Vod{ID: "v1", Title: "漫长的季节"}, 1, "", end)
	waitTV(t, a, tt, "opened", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player
	_, _, _, fp := opened.last()
	tvFrames(a, tt, 2)
	if s := fp.seekLog(); len(s) != 1 || s[0] != end {
		t.Fatalf("early seeks = %v", s)
	}
	fp.setDur(40 * time.Minute)
	waitTV(t, a, tt, "start settled", func() bool { s := fp.seekLog(); return len(s) == 2 && s[1] == 90*time.Second })
	tvFrames(a, tt, 2)
	if tp.finished || tp.paused || !tt.HasText("已跳过片头 1:30") {
		t.Fatalf("finished=%v paused=%v texts=%v", tp.finished, tp.paused, tt.Texts())
	}

	a.tvPlayEpisode(0, 0, 20*time.Minute)
	waitTV(t, a, tt, "episode 1", func() bool { _, _, _, f := opened.last(); return f != fp && tp.pl.vp != nil })
	_, _, _, fp = opened.last()
	tvFrames(a, tt, 1)
	fp.setPos(0) // the player dropped the seek sent before it was ready
	fp.setDur(40 * time.Minute)
	waitTV(t, a, tt, "resume re-sent", func() bool { return fp.Position() == 20*time.Minute })
	if s := fp.seekLog(); len(s) != 2 || s[0] != 20*time.Minute || s[1] != 20*time.Minute {
		t.Fatalf("resume seeks = %v", s)
	}
}

// 投屏 scans the LAN when opened; picking a renderer serves the stream through
// a LAN proxy for that host and pauses the built-in player. Changing episode
// frees the proxy and sends the new one; 断开投屏 and closing the player stop
// the renderer and free the proxy.
func TestTVCastSession(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })

	var mu sync.Mutex
	var exposed, played, stopped []string
	released := 0
	log := func() (e, p, s []string, r int) {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(exposed), slices.Clone(played), slices.Clone(stopped), released
	}
	dev := tvbox.CastDevice{ID: "uuid:tv1", Name: "客厅电视", Host: "192.168.1.50"}
	a.tv.castBackend = tvCastBackend{
		discover: func(context.Context) ([]tvbox.CastDevice, error) { return []tvbox.CastDevice{dev}, nil },
		expose: func(_ context.Context, src string, opts media.StreamOptions, vod bool, host string) (string, func(), error) {
			mu.Lock()
			defer mu.Unlock()
			exposed = append(exposed, fmt.Sprintf("%s|%s|%s|%v", src, host, opts.Headers["Referer"], vod))
			return fmt.Sprintf("http://192.168.1.2:9000/%d.m3u8", len(exposed)), func() {
				mu.Lock()
				released++
				mu.Unlock()
			}, nil
		},
		play: func(_ context.Context, d tvbox.CastDevice, u, title string) error {
			mu.Lock()
			played = append(played, d.ID+"|"+u+"|"+title)
			mu.Unlock()
			return nil
		},
		stop: func(_ context.Context, d tvbox.CastDevice) error {
			mu.Lock()
			stopped = append(stopped, d.ID)
			mu.Unlock()
			return nil
		},
	}

	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player
	_, _, _, fp := opened.last()
	if err := tt.Click("投屏"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "renderer listed", func() bool { _, ok := tt.Find("客厅电视"); return ok })
	if err := tt.Click("客厅电视"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "casting", func() bool { return tp.cast != nil && !tp.cast.pending })
	e, p, _, _ := log()
	if len(e) != 1 || e[0] != "http://cdn/ep.m3u8|192.168.1.50|http://nas/|true" ||
		len(p) != 1 || p[0] != "uuid:tv1|http://192.168.1.2:9000/1.m3u8|"+tvJoin("漫长的季节", "第1集") {
		t.Fatalf("exposed=%v played=%v", e, p)
	}
	tvFrames(a, tt, 1)
	if !tp.paused || fp.Playing() || !tt.HasText("已投屏到 客厅电视") {
		t.Fatalf("paused=%v playing=%v texts=%v", tp.paused, fp.Playing(), tt.Texts())
	}
	if _, ok := tt.Find("投屏中"); !ok {
		t.Fatal("bar does not show 投屏中")
	}

	a.tvStepEpisode(1)
	waitTV(t, a, tt, "renderer follows", func() bool {
		_, p, _, _ := log()
		return tp.epIdx == 1 && tp.cast != nil && !tp.cast.pending && len(p) == 2
	})
	_, p, s, r := log()
	_, _, _, fp2 := opened.last()
	if r != 1 || len(s) != 0 || !strings.HasSuffix(p[1], "/2.m3u8|"+tvJoin("漫长的季节", "第2集")) || fp2.Playing() {
		t.Fatalf("follow: released=%d stopped=%v played=%v playing=%v", r, s, p, fp2.Playing())
	}

	tvFrames(a, tt, 1)
	if err := tt.Click("投屏中"); err != nil {
		t.Fatal(err)
	}
	tvFrames(a, tt, 1)
	if err := tt.Click("断开投屏"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "stopped", func() bool { _, _, s, _ := log(); return len(s) == 1 })
	if _, _, _, r := log(); r != 2 || tp.cast != nil {
		t.Fatalf("disconnect: released=%d cast=%+v", r, tp.cast)
	}

	a.tvCastTo(tp, dev)
	waitTV(t, a, tt, "cast again", func() bool { return tp.cast != nil && !tp.cast.pending })
	a.tvStopPlayer()
	waitTV(t, a, tt, "closed", func() bool { _, _, s, r := log(); return len(s) == 2 && r == 3 })
}

// The wheel scrolls the 按站查看 search grid and the site's 推荐 grid: their
// list state lives on across frames, not in a copy made while drawing.
func TestTVGridsScrollWithWheel(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	var found, home []tvbox.Vod
	for i := range 60 {
		found = append(found, tvbox.Vod{ID: fmt.Sprintf("s%d", i), Title: fmt.Sprintf("搜索结果%02d", i)})
		home = append(home, tvbox.Vod{ID: fmt.Sprintf("h%d", i), Title: fmt.Sprintf("首页推荐%02d", i)})
	}
	svc.hits = []tvbox.SearchHit{{SiteKey: "alist", SiteName: "Alist T4", Items: found}}
	svc.home.Items = home
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	tv := a.tv

	wheel := func(first string, visible func() int) {
		t.Helper()
		r, ok := tt.Find(first)
		if !ok {
			t.Fatalf("%q not shown", first)
		}
		tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 1500)
		tvFrames(a, tt, 3)
		if _, still := tt.Find(first); still || visible() == 0 {
			t.Fatalf("wheel did not scroll past %q: first visible row %d", first, visible())
		}
	}

	a.tvSearch("搜索结果")
	s := tv.top().search
	waitTV(t, a, tt, "search done", func() bool { return !s.running })
	if err := tt.Click("按站查看"); err != nil {
		t.Fatal(err)
	}
	tvFrames(a, tt, 2)
	wheel("搜索结果00", func() int { f, _ := s.list.Visible(); return f })

	a.tvSelectRoot(tvRootVod)
	waitTV(t, a, tt, "推荐 grid", func() bool { _, ok := tt.Find("首页推荐00"); return tv.homeLoaded && ok })
	wheel("首页推荐00", func() int { f, _ := tv.vodList.list.Visible(); return f })
}

// 4K 海外源 looks up the title's IDs once, plays the Movy stream at the same
// position with its headers, qualities and Chinese subtitle, and a failed
// match leaves the playing stream alone.
func TestTVMovy4KSwitch(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.everyfilm = &tvbox.EveryfilmMeta{TMDBID: "210024", IMDbID: "tt27349135"}
	svc.movy = &tvbox.MovyResult{Provider: "Movy", Streams: []tvbox.MovyStream{
		{Quality: "2160p", Height: 2160, URL: "http://movy/2160.m3u8", Provider: "Vidlink", Headers: map[string]string{"Referer": "https://vidlink.example/"}},
		{Quality: "1080p", Height: 1080, URL: "http://movy/1080.m3u8"},
		{Height: 720, URL: "http://movy/720.m3u8"},
	}, Subs: []tvbox.SubtitleTrack{{URL: "http://movy/en.vtt", Lang: "en"}, {URL: "http://movy/zh.vtt", Name: "中文"}}}
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player
	a.tvPlayEpisode(tp.routeIdx, 1, 0)
	waitTV(t, a, tt, "episode 2", func() bool { return tp.epIdx == 1 && tp.pl.vp != nil })
	_, _, _, siteFP := opened.last()
	siteFP.setPos(5 * time.Minute)

	if err := tt.Click("4K 海外源"); err != nil {
		t.Fatal(err)
	}
	want := "已切换 4K 海外源（Movy · 2160p）"
	sawToast := false
	waitTV(t, a, tt, "4K playing", func() bool {
		sawToast = sawToast || a.toast == want || tt.HasText(want)
		url, _, _, _ := opened.last()
		return url == "http://movy/2160.m3u8" && tp.pl.vp != nil && len(tp.cues) > 0
	})
	if !sawToast {
		t.Fatalf("no toast %q", want)
	}
	calls := strings.Join(svc.calls(), "\n")
	for _, c := range []string{"everyfilm:漫长的季节|2023|true", "movy:210024|tt27349135|漫长的季节|true||1|2"} {
		if !strings.Contains(calls, c) {
			t.Fatalf("calls %q lack %q", calls, c)
		}
	}
	_, vod, hdrs, fp := opened.last()
	if !vod || hdrs["Referer"] != "https://vidlink.example/" || !slices.Contains(fp.seekLog(), 5*time.Minute) {
		t.Fatalf("4K opened vod=%v headers=%v seeks=%v", vod, hdrs, fp.seekLog())
	}
	if _, _, _, subs := svc.snapshot(); subs[len(subs)-1] != "http://movy/zh.vtt" {
		t.Fatalf("subtitle fetches = %v", subs)
	}

	for _, label := range []string{"画质：2160p", "720p"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tvFrames(a, tt, 1)
	}
	waitTV(t, a, tt, "720p", func() bool { url, _, _, _ := opened.last(); return url == "http://movy/720.m3u8" && tp.pl.vp != nil })

	svc.mu.Lock()
	svc.movyErr = errors.New("upstream 502")
	svc.mu.Unlock()
	playing := tp.pl.vp
	n := len(svc.calls())
	if err := tt.Click("4K 海外源"); err != nil {
		t.Fatal(err)
	}
	sawFail := false
	waitTV(t, a, tt, "4K failure", func() bool {
		sawFail = sawFail || strings.HasPrefix(a.toast, "4K 海外源匹配失败") || tt.HasText("4K 海外源匹配失败：upstream 502")
		return len(svc.calls()) > n && !tp.movyLoading
	})
	if url, _, _, _ := opened.last(); !sawFail || tp.pl.vp != playing || url != "http://movy/720.m3u8" || tp.errMsg != "" {
		t.Fatalf("failed match: toast=%v url=%s err=%q", sawFail, url, tp.errMsg)
	}
	if got := strings.Count(strings.Join(svc.calls(), "\n"), "everyfilm:"); got != 1 {
		t.Fatalf("every.film looked up %d times, want once", got)
	}
}

func TestTVMovy4KTMDBFallbackSeasonAndDiscoverHint(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.everyfilmErr = errors.New("every.film unreachable")
	svc.movy = &tvbox.MovyResult{
		Provider: "Miami",
		Streams: []tvbox.MovyStream{
			{Quality: "2160p", Height: 2160, URL: "http://movy/2160.m3u8"},
		},
	}
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tv.state.TMDBKey = "good-v4"

	// 1) Noisy movie title falls back to LookupTMDB when every.film fails.
	svc.detail = &tvbox.VodDetail{
		Vod: tvbox.Vod{ID: "dune2", Title: "沙丘2 [4K中字]", Year: "2024"},
		Routes: []tvbox.PlayRoute{
			{Flag: "HD", Episodes: []tvbox.Episode{{Name: "正片", URL: "d1"}}},
		},
	}
	svc.tmdbMeta = &tvbox.EveryfilmMeta{TMDBID: "693134", OriginalTitle: "Dune: Part Two", Year: "2024"}
	a.tvOpenVod(tvbox.Vod{SiteKey: "cms", ID: "dune2", Title: "沙丘2 [4K中字]", Year: "2024"})
	waitTV(t, a, tt, "dune2 playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })

	if err := tt.Click("4K 海外源"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "dune2 4K", func() bool {
		u, _, _, _ := opened.last()
		return u == "http://movy/2160.m3u8" && a.tv.player.movy4K
	})
	calls := strings.Join(svc.calls(), "\n")
	for _, want := range []string{
		"everyfilm:沙丘2|2024|false",
		"tmdbLookup:good-v4|沙丘2|2024|false",
		"movy:693134||沙丘2|false||1|1",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("calls %q missing %q", calls, want)
		}
	}

	// 2) Multi-season TV title ("怪奇物语 第四季") resolves via TMDB and passes season 4 to FetchMovy4K.
	svc.mu.Lock()
	svc.detail = &tvbox.VodDetail{
		Vod: tvbox.Vod{ID: "st4", Title: "怪奇物语 第四季", Year: "2022"},
		Routes: []tvbox.PlayRoute{
			{Flag: "线路1", Episodes: []tvbox.Episode{{Name: "第01集", URL: "s1"}, {Name: "第02集", URL: "s2"}}},
		},
	}
	svc.tmdbMeta = &tvbox.EveryfilmMeta{TMDBID: "66732", Type: "tv", OriginalTitle: "Stranger Things", Year: "2016"}
	svc.mu.Unlock()
	a.tvOpenVod(tvbox.Vod{SiteKey: "cms", ID: "st4", Title: "怪奇物语 第四季", Year: "2022"})
	waitTV(t, a, tt, "st4 playing", func() bool {
		return a.tv.player != nil && a.tv.player.vod.ID == "st4" && a.tv.player.pl.vp != nil
	})
	tp := a.tv.player
	a.tvPlayEpisode(tp.routeIdx, 1, 0)
	waitTV(t, a, tt, "st4 ep2", func() bool { return tp.epIdx == 1 && tp.pl.vp != nil && !tp.movy4K })

	if err := tt.Click("4K 海外源"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "st4 4K", func() bool { return tp.movy4K && !tp.movyLoading })
	calls = strings.Join(svc.calls(), "\n")
	for _, want := range []string{
		"tmdbLookup:good-v4|怪奇物语|2022|true",
		"movy:66732||怪奇物语|true||4|2",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("calls %q missing %q", calls, want)
		}
	}

	// 3) Clicking a TMDB card on Discover remembers its exact TMDB ID for matched domestic search hits.
	a.tvOpenDiscoverItem(tvbox.DiscoverItem{
		Source: "tmdb",
		ID:     "872585",
		Title:  "奥本海默",
		Year:   "2023",
		IsTV:   false,
	})
	beforeHint := len(svc.calls())
	svc.mu.Lock()
	svc.detail = &tvbox.VodDetail{
		Vod: tvbox.Vod{ID: "opp", Title: "奥本海默 HD中字", Year: "2023"},
		Routes: []tvbox.PlayRoute{
			{Flag: "HD", Episodes: []tvbox.Episode{{Name: "正片", URL: "op1"}}},
		},
	}
	svc.mu.Unlock()
	a.tvOpenVod(tvbox.Vod{SiteKey: "cms", ID: "opp", Title: "奥本海默 HD中字", Year: "2023"})
	waitTV(t, a, tt, "opp playing", func() bool {
		return a.tv.player != nil && a.tv.player.vod.ID == "opp" && a.tv.player.pl.vp != nil
	})
	if err := tt.Click("4K 海外源"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "opp 4K", func() bool { return a.tv.player.movy4K && !a.tv.player.movyLoading })
	recentCalls := strings.Join(svc.calls()[beforeHint:], "\n")
	if !strings.Contains(recentCalls, "movy:872585||奥本海默|false||1|1") {
		t.Fatalf("discover hint did not feed FetchMovy4K: %q", recentCalls)
	}
	if strings.Contains(recentCalls, "everyfilm:") || strings.Contains(recentCalls, "tmdbLookup:") {
		t.Fatalf("discover hint should skip network ID lookup, got: %q", recentCalls)
	}

	// 4) Without a TMDB key, an every.film network failure surfaces an actionable metadata error instead of "没有 TMDB ID".
	a.tv.state.TMDBKey = ""
	svc.mu.Lock()
	svc.everyfilmErr = context.DeadlineExceeded
	svc.detail = &tvbox.VodDetail{
		Vod: tvbox.Vod{ID: "dpw", Title: "死侍与金刚狼（4K国英双语）", Year: "2024"},
		Routes: []tvbox.PlayRoute{
			{Flag: "HD", Episodes: []tvbox.Episode{{Name: "正片", URL: "dp1"}}},
		},
	}
	svc.mu.Unlock()
	a.tvOpenVod(tvbox.Vod{SiteKey: "cms", ID: "dpw", Title: "死侍与金刚狼（4K国英双语）", Year: "2024"})
	waitTV(t, a, tt, "dpw playing", func() bool {
		return a.tv.player != nil && a.tv.player.vod.ID == "dpw" && a.tv.player.pl.vp != nil
	})
	n := len(svc.calls())
	if err := tt.Click("4K 海外源"); err != nil {
		t.Fatal(err)
	}
	wantToast := "4K 海外源匹配失败：元数据查询失败（请求超时，请稍后重试）"
	sawMetaFail := false
	waitTV(t, a, tt, "dpw metadata failure", func() bool {
		sawMetaFail = sawMetaFail || a.toast == wantToast || tt.HasText(wantToast)
		return len(svc.calls()) > n && !a.tv.player.movyLoading && sawMetaFail
	})
}

// The 字幕 button shows for VOD without site subtitles; 在线搜索字幕 adds the
// web's tracks once each, and a picked one loads without the stream's headers.
func TestTVOnlineSubtitleSearch(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.play.Subs = nil
	svc.onlineSubs = []tvbox.SubtitleTrack{
		{URL: "http://subs/zh.srt", Name: "简体中文 · SubHD", Lang: "zh"},
		{URL: "http://subs/en.srt", Name: "English", Lang: "en"},
		{URL: "http://subs/zh.srt", Name: "重复"},
	}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player
	tp.meta = &tvbox.EveryfilmMeta{TMDBID: "210024", IMDbID: "tt27349135"}

	for _, label := range []string{"字幕：字幕关", "在线搜索字幕"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tvFrames(a, tt, 1)
	}
	waitTV(t, a, tt, "online subs", func() bool { return !tp.onlineSubLoading && len(tp.res.Subs) == 2 })
	if !slices.Contains(svc.calls(), "subs:漫长的季节|2023|210024|tt27349135|true|1|1") {
		t.Fatalf("calls = %v", svc.calls())
	}
	if !tp.subMenuOpen {
		if err := tt.Click("字幕：字幕关"); err != nil {
			t.Fatal(err)
		}
	}
	tvFrames(a, tt, 1)
	if err := tt.Click("简体中文 · SubHD"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "online subtitle shown", func() bool { return tp.subIdx == 0 && len(tp.cues) > 0 })
	svc.mu.Lock()
	fetched, hdrs := svc.subFetches[len(svc.subFetches)-1], svc.subHeaders[len(svc.subHeaders)-1]
	svc.mu.Unlock()
	if fetched != "http://subs/zh.srt" || hdrs != nil {
		t.Fatalf("fetched %s with headers %v", fetched, hdrs)
	}

	a.tvSearchOnlineSubs(tp)
	waitTV(t, a, tt, "second search", func() bool { return !tp.onlineSubLoading })
	if len(tp.res.Subs) != 2 {
		t.Fatalf("subs after a repeat search = %d", len(tp.res.Subs))
	}
}

// 测试 checks the typed TMDB key without saving it; the verdict sits under the
// field and goes away once the key is edited.
func TestTVTMDBKeyTest(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	tv := a.tv
	tvOpenSettings(t, a, tt)
	if _, ok := tt.Find("免费申请"); !ok {
		t.Fatal("no link to apply for a TMDB key")
	}
	tv.tmdbDraft, tv.tmdbEdited = " good-v4 ", true
	tvClickScrolled(t, a, tt, "测试")
	ok := "✓ v4 Read Access Token 可用"
	waitTV(t, a, tt, "key ok", func() bool { return tt.HasText(ok) })

	tv.tmdbDraft = "bad"
	tvFrames(a, tt, 1)
	if tt.HasText(ok) {
		t.Fatal("verdict for the old key still shown")
	}
	tvClickScrolled(t, a, tt, "测试")
	waitTV(t, a, tt, "key rejected", func() bool { return tt.HasText("✗ TMDB 返回 401：Key 无效") })
	if calls := strings.Join(svc.calls(), ","); !strings.Contains(calls, "tmdb:good-v4,") || !strings.HasSuffix(calls, "tmdb:bad") {
		t.Fatalf("calls = %s", calls)
	}
	if tv.state.TMDBKey != "" {
		t.Fatalf("testing saved the key %q", tv.state.TMDBKey)
	}
}

// tvLoads counts LoadConfig calls, so a test can see a subscription reload.
func tvLoads(svc *fakeTVService) int {
	loaded, _, _, _ := svc.snapshot()
	return len(loaded)
}

// With the T3 engine ready, the backend lists type-3 sites: they browse,
// join aggregated search and its site filter, and 订阅管理 counts them.
func TestTVCompanionT3SitesVisible(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	spider := tvbox.Site{Key: "jar", Name: "JAR 站", Type: tvbox.SiteSpider, API: "csp_X", Jar: "./x.jar", Searchable: 1}
	svc.cfg.Sites = append(slices.Clone(tvTestSites), spider)
	svc.cfg.Diag = tvbox.LoadDiagnostics{TotalSites: 3, SupportedSites: 3, EnabledType3: 1}
	svc.compSt = tvbox.CompanionStatus{Installed: true, Running: true, JavaPath: "/usr/bin/java", Port: 18080, BaseURL: "http://127.0.0.1:18080"}
	svc.hits = []tvbox.SearchHit{
		{SiteKey: "jar", SiteName: "JAR 站", Items: []tvbox.Vod{{ID: "j1", Title: "繁花"}}},
		{SiteKey: "cms", SiteName: "量子CMS", Items: []tvbox.Vod{{ID: "c1", Title: "繁花"}}},
	}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	tv := a.tv
	waitTV(t, a, tt, "home", func() bool { return tv.homeLoaded })
	if got := len(tv.sites()); got != 3 {
		t.Fatalf("sites = %d, want the T3 site too", got)
	}
	if _, ok := tt.Find("安装安卓源引擎"); ok {
		t.Fatal("T3 shortcut shown with nothing skipped")
	}

	a.tvSelectSite("jar")
	waitTV(t, a, tt, "T3 home", func() bool { return tv.activeSiteKey == "jar" && tv.homeLoaded })
	if site, _ := svc.logs(); !strings.Contains(site, "home:jar") {
		t.Fatalf("T3 home not requested: %s", site)
	}

	a.tvSearch("繁花")
	s := tv.top().search
	waitTV(t, a, tt, "search", func() bool { return !s.running })
	if site, _ := svc.logs(); !strings.Contains(site, "search:") || !strings.Contains(site[strings.LastIndex(site, "search:"):], "jar") {
		t.Fatalf("T3 site left out of search: %s", site)
	}
	s.site = "jar"
	if got := s.items(); len(got) != 1 || got[0].SiteKey != "jar" {
		t.Fatalf("filtered to T3 = %+v", got)
	}

	tv.subDialogOpen = true
	tvFrames(a, tt, 1)
	if want := "支持 3 个站源 · 1 个直播源 · 已启用 1 个 T3 源"; !tt.HasText(want) {
		t.Fatalf("订阅管理 lacks %q", want)
	}
}

// 启动引擎 starts the engine and reloads the subscription; 重载爬虫 and 停止
// reach ResetCompanion and StopCompanion.
func TestTVCompanionStartResetStop(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.compSt = tvbox.CompanionStatus{Installed: true, JavaPath: "/usr/bin/java", HasUnidbg: true}
	svc.compNext = tvbox.CompanionStatus{Installed: true, Running: true, JavaPath: "/usr/bin/java", JavaVersion: "17.0.9",
		Port: 18080, BaseURL: "http://127.0.0.1:18080", HasUnidbg: true}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	tv := a.tv
	waitTV(t, a, tt, "config", func() bool { return tv.loaded != nil && !tv.configLoading })
	tvOpenSettings(t, a, tt)
	if !tt.HasText("已就绪（打开 T3 源自动启动）") || !tt.HasText("加固解密") {
		t.Fatal("ready engine not shown")
	}
	if _, ok := tt.Find("保存配置"); ok {
		t.Fatal("path settings unfolded for a ready engine")
	}

	loads := tvLoads(svc)
	tvClickScrolled(t, a, tt, "启动引擎")
	waitTV(t, a, tt, "running", func() bool {
		return tt.HasText("运行中 · 127.0.0.1:18080") && tt.HasText("Java 17.0.9") && tvLoads(svc) == loads+1
	})

	tvClickScrolled(t, a, tt, "重载爬虫")
	waitTV(t, a, tt, "reset", func() bool { return !tv.compBusy && tt.HasText("已重置爬虫缓存") })
	tvClickScrolled(t, a, tt, "停止")
	waitTV(t, a, tt, "stopped", func() bool { return !tv.compBusy && tt.HasText("已就绪（打开 T3 源自动启动）") })
	if _, comp := svc.logs(); !strings.HasSuffix(comp, ",start,reset,stop") {
		t.Fatalf("engine calls = %s", comp)
	}
}

// 保存配置 persists custom paths, re-detects with them and reloads; leaving
// MyTV closes the engine.
func TestTVCompanionSaveConfigAndClose(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	tv := a.tv
	waitTV(t, a, tt, "config", func() bool { return tv.loaded != nil && !tv.configLoading })
	tvOpenSettings(t, a, tt)
	if !tt.HasText("未安装") {
		t.Fatal("missing engine not shown")
	}
	// Most subscriptions never need the engine, so its paths stay folded
	// until asked for.
	if _, ok := tt.Find("保存配置"); ok {
		t.Fatal("path settings unfolded before asked for")
	}
	tvClickScrolled(t, a, tt, "手动配置")
	tvFrames(a, tt, 1)

	tv.compDirDraft, tv.compJavaDraft, tv.compURLDraft, tv.compEdited = "/opt/engine", "/opt/jdk/bin/java", "http://127.0.0.1:18080", true
	svc.setComp(tvbox.CompanionStatus{Installed: true, BaseURL: "http://127.0.0.1:18080"})
	loads := tvLoads(svc)
	tvClickScrolled(t, a, tt, "保存配置")
	st := tvbox.NewStore(a.tvDir()).LoadState()
	if st.CompanionDir != "/opt/engine" || st.CompanionJavaPath != "/opt/jdk/bin/java" || st.CompanionURL != "http://127.0.0.1:18080" {
		t.Fatalf("saved = %q %q %q", st.CompanionDir, st.CompanionJavaPath, st.CompanionURL)
	}
	waitTV(t, a, tt, "reloaded", func() bool { return tvLoads(svc) == loads+1 && tt.HasText("已就绪（打开 T3 源自动启动）") })
	if _, comp := svc.logs(); !strings.HasSuffix(comp, ",configure:/opt/engine|/opt/jdk/bin/java|http://127.0.0.1:18080") {
		t.Fatalf("engine calls = %s", comp)
	}

	a.tvClose()
	if _, comp := svc.logs(); !strings.HasSuffix(comp, ",close") {
		t.Fatalf("engine not closed with MyTV: %s", comp)
	}
}

// The skipped-T3 banner starts installing the official engine package and
// opens its settings, where the install shows live progress.
func TestTVCompanionInstallFromBanner(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.installGate = make(chan struct{})
	svc.compNext = tvbox.CompanionStatus{Installed: true, JavaPath: "/usr/bin/java", HasPyShell: true}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	tv := a.tv
	waitTV(t, a, tt, "home", func() bool { return tv.homeLoaded })
	tvFrames(a, tt, 1)
	loads := tvLoads(svc)
	if err := tt.Click("安装安卓源引擎"); err != nil {
		t.Fatal(err)
	}
	tvFrames(a, tt, 1)
	if !a.settingsOpen || a.settingsPage != settingsModes || a.settingsModeGroup != modeGroupVOD || !a.settingsTVAdvOpen {
		t.Fatalf("banner shortcut: settings=%v page=%v group=%v advOpen=%v", a.settingsOpen, a.settingsPage, a.settingsModeGroup, a.settingsTVAdvOpen)
	}
	waitTV(t, a, tt, "progress", func() bool { return tt.HasText("下载中 5.0 / 10.0 MB") })
	close(svc.installGate)
	waitTV(t, a, tt, "installed", func() bool {
		return !tv.compInstallBusy && tt.HasText("安卓源引擎已安装") && tt.HasText("Python") && tvLoads(svc) == loads+1
	})
	if _, comp := svc.logs(); !strings.HasSuffix(comp, ",install:") {
		t.Fatalf("engine calls = %s, want the official package", comp)
	}
}

// 一键安装 on the settings page installs the official package with no path,
// and once installed with a local engine dir offers 更新引擎 which hot-restarts
// the new engine and clears stale site errors without restarting the app.
func TestTVCompanionOneClickInstall(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.compNext = tvbox.CompanionStatus{Installed: true, EngineDir: "/engine", JavaPath: "/engine/jre/bin/java"}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	tv := a.tv
	tvOpenSettings(t, a, tt)
	tvClickScrolled(t, a, tt, "一键安装")
	waitTV(t, a, tt, "installed", func() bool { return !tv.compInstallBusy && tt.HasText("安卓源引擎已安装") })
	if _, comp := svc.logs(); !strings.HasSuffix(comp, ",install:") {
		t.Fatalf("engine calls = %s, want the official package", comp)
	}
	svc.compNext.Running = true
	tv.homeErr = "old dex2jar error"
	tv.homeLoaded = false
	tvClickScrolled(t, a, tt, "更新引擎")
	waitTV(t, a, tt, "updated and restarted", func() bool {
		return !tv.compInstallBusy && tv.compStatus.Running && tt.HasText("安卓源引擎已更新并热重启")
	})
	if _, comp := svc.logs(); !strings.HasSuffix(comp, ",install:,start") {
		t.Fatalf("engine calls = %s, want install followed by automatic start", comp)
	}
	if tv.homeErr != "" {
		t.Fatalf("stale site homeErr not cleared after hot-reload: %q", tv.homeErr)
	}
}

func TestTVCompanionDownloadLinks(t *testing.T) {
	const primary = "https://engine.example/tvbox-engine.zip"
	const mirror = "https://github.com/margbug01/xiugou-tv/releases"
	svc := newFakeTVService()
	svc.compDownloadURL = primary
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	tvOpenSettings(t, a, tt)
	tvClickScrolled(t, a, tt, "下载链接")
	waitTV(t, a, tt, "independent download link", func() bool { return tt.HasText(primary) })
	if !tt.HasText("从文件安装") {
		t.Fatal("the local import action is missing next to the download actions")
	}
	oldCopy := copyText
	defer func() { copyText = oldCopy }()
	var copied string
	copyText = func(s string) error { copied = s; return nil }
	if err := tt.Click("复制链接"); err != nil {
		t.Fatal(err)
	}
	if copied != primary {
		t.Fatalf("copied %q, want %q", copied, primary)
	}
	tvClickScrolled(t, a, tt, "浏览器下载")
	tvClickScrolled(t, a, tt, "GitHub 备用下载")
	if got := tt.OpenedURLs(); !slices.Equal(got, []string{primary, mirror}) {
		t.Fatalf("opened URLs = %v", got)
	}
}

type versionedFakeTVService struct {
	*fakeTVService
	latestVer string
}

func (v *versionedFakeTVService) CompanionLatestVersion(context.Context) (string, error) {
	return v.latestVer, nil
}

func TestTVSiteTimeoutAndCompanionUpdateBanner(t *testing.T) {
	t.Parallel()
	spider := tvbox.Site{Key: "moyu", Type: tvbox.SiteSpider}
	cms := tvbox.Site{Key: "cms", Type: tvbox.SiteCMSJSON}
	if got := tvSiteTimeout(spider, true); got != tvSpiderInitTimeout {
		t.Fatalf("spider home timeout = %v, want %v", got, tvSpiderInitTimeout)
	}
	if got := tvSiteTimeout(spider, false); got != tvSpiderRequestTimeout {
		t.Fatalf("spider non-home timeout = %v, want %v", got, tvSpiderRequestTimeout)
	}
	if got := tvSiteTimeout(cms, true); got != tvRequestTimeout {
		t.Fatalf("cms home timeout = %v, want %v", got, tvRequestTimeout)
	}

	base := newFakeTVService()
	base.compSt = tvbox.CompanionStatus{
		Installed:      true,
		EngineDir:      "/engine",
		JavaPath:       "/engine/jre/bin/java",
		PackageVersion: "1.3.1",
	}
	base.compNext = tvbox.CompanionStatus{
		Installed:      true,
		Running:        true,
		EngineDir:      "/engine",
		JavaPath:       "/engine/jre/bin/java",
		PackageVersion: "1.3.3",
	}
	svc := &versionedFakeTVService{fakeTVService: base, latestVer: "1.3.3"}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	tv := a.tv
	tvOpenSettings(t, a, tt)
	waitTV(t, a, tt, "engine update hint", func() bool {
		return tt.HasText("v1.3.1") && tt.HasText("发现新版安卓源引擎（v1.3.3），请点击「更新引擎」升级")
	})

	// Upgrading clears the outdated hint and displays the new package version tag.
	tvClickScrolled(t, a, tt, "更新引擎")
	waitTV(t, a, tt, "engine updated to 1.3.3", func() bool {
		return !tv.compInstallBusy && tt.HasText("v1.3.3") && !tt.HasText("发现新版安卓源引擎（v1.3.3）")
	})
	if got := english("发现新版安卓源引擎（v1.3.3），请点击「更新引擎」升级"); !strings.Contains(got, "1.3.3") || hasHan(got) {
		t.Fatalf("english update banner = %q", got)
	}
}

// tvOpenSettings opens 设置 from MyTV as its gear does, which lands on
// 各模式专属 → 影视剧集 with MyTV's advanced section expanded for engine/TMDB tests.
func tvOpenSettings(t *testing.T, a *app, tt *ui.Tester) {
	t.Helper()
	a.settingsOpen = true
	a.settingsTVAdvOpen = true
	tvFrames(a, tt, 1)
	if a.settingsPage != settingsModes || a.settingsModeGroup != modeGroupVOD {
		t.Fatalf("设置 opened on page %v group %v from MyTV, want 各模式专属/影视剧集", a.settingsPage, a.settingsModeGroup)
	}
}

// tvClickScrolled scrolls a dialog near its top, as a user would, until label
// is on screen, then clicks it.
func tvClickScrolled(t *testing.T, a *app, tt *ui.Tester, label string) {
	t.Helper()
	for range 60 {
		err := tt.Click(label)
		if err == nil {
			return
		}
		if msg := err.Error(); !strings.Contains(msg, "outside the window") && !strings.Contains(msg, "no visible area") {
			t.Fatal(err)
		}
		tt.Scroll(550, 200, 0, 80)
		tt.Advance(100 * time.Millisecond)
		tvFrames(a, tt, 1)
	}
	t.Fatalf("could not scroll %q into view", label)
}

// 4K mode carries across episodes and falls back to the site when an episode
// is missing overseas; 站内源 switches back at the same position, and the
// 服务器 picker pins one node.
func TestTVMovyNodeAndEpisodeCarry(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.everyfilm = &tvbox.EveryfilmMeta{TMDBID: "210024", IMDbID: "tt27349135"}
	svc.movy = &tvbox.MovyResult{Provider: "Miami", Streams: []tvbox.MovyStream{
		{Quality: "2160p", Height: 2160, URL: "http://movy/2160.m3u8", Headers: map[string]string{"Referer": "https://movy.example/"}},
		{Quality: "1080p", Height: 1080, URL: "http://movy/1080.m3u8"},
	}}
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "漫长的季节"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tp := a.tv.player

	// pin Miami through the server picker before switching
	for _, label := range []string{"服务器：自动", "Miami"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tvFrames(a, tt, 1)
	}
	if tp.movyNode != "Miami" {
		t.Fatalf("movyNode = %q, want Miami", tp.movyNode)
	}

	// the first 4K fetch carries the pinned node
	if err := tt.Click("4K 海外源"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "4K playing", func() bool {
		url, _, _, _ := opened.last()
		return url == "http://movy/2160.m3u8" && tp.movy4K
	})
	if got := svc.calls(); !slices.ContainsFunc(got, func(c string) bool {
		return strings.HasPrefix(c, "movy:210024|tt27349135|漫长的季节|true|Miami|1|1")
	}) {
		t.Fatalf("pinned fetch calls = %v", got)
	}

	// repicking mid-4K refetches on the new pin
	n := len(svc.calls())
	for _, label := range []string{"服务器：Miami", "自动"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tvFrames(a, tt, 1)
	}
	waitTV(t, a, tt, "auto refetch", func() bool {
		return slices.ContainsFunc(svc.calls()[n:], func(c string) bool {
			return strings.HasPrefix(c, "movy:210024|tt27349135|漫长的季节|true||")
		}) && !tp.movyLoading
	})
	if tp.movyNode != "" {
		t.Fatalf("movyNode = %q, want auto", tp.movyNode)
	}

	// picking episode 2 while in 4K fetches the movy stream again, not the site
	n = len(svc.calls())
	if err := tt.Click("第2集"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "episode 2 in 4K", func() bool {
		url, _, _, _ := opened.last()
		return tp.epIdx == 1 && url == "http://movy/2160.m3u8" && tp.movy4K
	})
	got := svc.calls()[n:]
	if !slices.ContainsFunc(got, func(c string) bool { return strings.HasPrefix(c, "movy:210024") }) {
		t.Fatalf("episode carry did not refetch movy: %v", got)
	}
	if slices.ContainsFunc(got, func(c string) bool { return strings.HasPrefix(c, "play:") }) {
		t.Fatalf("episode carry resolved the site instead: %v", got)
	}

	// episode 2 missing overseas: falls back to the site stream with a toast
	svc.mu.Lock()
	svc.movyErr = errors.New("tvbox: 4K 海外源 Miami 没有这部影片")
	svc.mu.Unlock()
	a.tvPlayEpisode(tp.routeIdx, 0, 0)
	waitTV(t, a, tt, "fallback", func() bool {
		url, vod, _, _ := opened.last()
		return tp.epIdx == 0 && !tp.movy4K && vod && url != "http://movy/2160.m3u8"
	})
	if !strings.Contains(a.toast, "已切回站内源") && !tt.HasText("已切回站内源") {
		t.Fatalf("no fallback toast, toast = %q", a.toast)
	}

	// explicit 站内源 at the same position
	svc.mu.Lock()
	svc.movyErr = nil
	svc.mu.Unlock()
	if err := tt.Click("4K 海外源"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "4K again", func() bool { return tp.movy4K && tp.pl.vp != nil })
	_, _, _, fp := opened.last()
	fp.setPos(3 * time.Minute)
	if err := tt.Click("站内源"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "back on site", func() bool {
		_, vod, _, _ := opened.last()
		return !tp.movy4K && vod && tp.pl.vp != nil
	})
	_, _, _, fp2 := opened.last()
	if !slices.Contains(fp2.seekLog(), 3*time.Minute) {
		t.Fatalf("back-to-site lost the position, seeks = %v", fp2.seekLog())
	}
}

func TestTVNeedsExternalPlayerAutoHandoff(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.play.Headers, svc.play.Subs = nil, nil
	a, tt, _ := newTVTestApp(t, svc)
	a.openTVStream = func(_ context.Context, _ string, _ media.StreamOptions, _, _ bool) (players, error) {
		return players{}, fmt.Errorf("%w: MKV audio is A_TRUEHD", media.ErrNeedsExternalPlayer)
	}
	launched := make(chan string, 2)
	a.launchExternalPlayer = func(p tvbox.ExternalPlayer, url, _ string, _ map[string]string) error {
		launched <- p.Name + "|" + url
		return nil
	}
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "iina", Name: "IINA"}}, true

	// With an external player available, ErrNeedsExternalPlayer hands off automatically.
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "蓝光原盘"})
	waitTV(t, a, tt, "auto handoff", func() bool { return a.tv.player != nil && a.tv.player.ext == tvExtHanded })
	if got := <-launched; got != "IINA|http://cdn/ep.m3u8" {
		t.Fatalf("launched = %q", got)
	}

	// Without an external player (or after switching back to built-in), it shows a clear hint instead of looping.
	a.ext.players, a.ext.scanned = nil, true
	a.tvUseBuiltIn(a.tv.player)
	waitTV(t, a, tt, "error hint", func() bool { return a.tv.player.errMsg != "" })
	if !strings.Contains(a.tv.player.errMsg, "A_TRUEHD") || !strings.Contains(a.tv.player.errMsg, "外部播放器") {
		t.Fatalf("errMsg = %q", a.tv.player.errMsg)
	}
}

// A MyTV video Windows has no decoder for offers the free HEVC extension,
// as 红果 does, and plays again once it is in.
func TestTVOffersHEVCInstall(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.play.Subs = nil
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	_, _, _, fp := opened.last()
	fp.setErr(errors.New("video: Media Foundation could not play the video (error 4, 0xc00d5212)"))
	tt.Frame()
	if !tt.HasText("HEVC 视频扩展") {
		t.Fatalf("no install offer: %q", tt.Texts())
	}
	installed := false
	a.installHEVCExt = func(context.Context, bool, func(int)) (bool, error) {
		installed = true
		return false, nil
	}
	if err := tt.Click("一键安装"); err != nil {
		t.Fatal(err)
	}
	waitTV(t, a, tt, "played again", func() bool {
		_, _, _, again := opened.last()
		return installed && again != fp && a.tv.player.pl.vp != nil
	})
}

// A subtitle shows in the menu as its language and source over the release
// it was made for, both inside its own item, however long the release: a
// wrapped label used to spill over the items under it.
func TestTVSubtitleMenuItemsKeepApart(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	zhRelease := "Marvel.Studios'.Avengers.Age.of.Ultron.2015.WEB-DSNP"
	enRelease := "Avengers.Age.of.Ultron.2015.UHD.BluRay.2160p.DTS-HD.MA.7.1.HEVC.REMUX-FraMeSToR"
	svc.play.Subs = []tvbox.SubtitleTrack{
		{URL: "http://s/1.srt", Name: "简体中文 · " + zhRelease + " · subf2m"},
		{URL: "http://s/2.srt", Name: "英文 · " + enRelease + " · subf2m"},
	}
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	if err := tt.Click("字幕：字幕"); err != nil { // the first track picked
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tvFrames(a, tt, 2)
	items := map[string]ui.Rect{}
	var order []ui.Rect
	for _, in := range tt.AccessAll() {
		if in.Role == ui.RoleMenuItemRadio {
			items[in.Name] = in.Bounds
			order = append(order, in.Bounds)
		}
	}
	for i := 1; i < len(order); i++ {
		if order[i].Y < order[i-1].Y+order[i-1].H {
			t.Fatalf("item %d %v over item %d %v", i, order[i], i-1, order[i-1])
		}
	}
	inside := func(r, in ui.Rect) bool {
		return r.X >= in.X && r.Y >= in.Y && r.X+r.W <= in.X+in.W+0.5 && r.Y+r.H <= in.Y+in.H+0.5
	}
	for _, s := range svc.play.Subs {
		item, ok := items[s.Name]
		if !ok {
			t.Fatalf("no item for %q", s.Name)
		}
		lang, _, _ := strings.Cut(s.Name, " · ")
		release := strings.TrimSuffix(strings.TrimPrefix(s.Name, lang+" · "), " · subf2m")
		for _, text := range []string{lang + " · subf2m", tvBreakDots.Replace(release)} {
			r, ok := tt.Find(text)
			if !ok || !inside(r, item) {
				t.Fatalf("%q at %v (shown %v), outside its item %v", text, r, ok, item)
			}
		}
	}
}

// 字幕大小 in the subtitle menu makes the subtitles larger, and is kept.
func TestTVSubtitleSize(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "subtitles", func() bool { return a.tv.player != nil && len(a.tv.player.cues) > 0 })
	tt.SetSize(1380, 994)
	tvFrames(a, tt, 2)
	before, ok := tt.Find("你好")
	if !ok {
		t.Fatalf("no subtitle shown: %q", tt.Texts())
	}
	if err := tt.Click("字幕：字幕"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tvFrames(a, tt, 1)
	if err := tt.Click("字幕大小：特大"); err != nil {
		t.Fatal(err)
	}
	tvFrames(a, tt, 2)
	after, _ := tt.Find("你好")
	if after.H < before.H*1.4 {
		t.Fatalf("subtitle %v high, before %v", after.H, before.H)
	}
	if a.current().SubtitleSize != 1.5 {
		t.Fatalf("saved 字幕大小 %v", a.current().SubtitleSize)
	}
}

func TestTVExplainErrWindowsWinsock(t *testing.T) {
	t.Parallel()
	refused := fmt.Errorf("connectex: %w", syscall.Errno(10061))
	if got := tvErrorText(refused); !strings.Contains(got, "拒绝连接") {
		t.Fatalf("WSAECONNREFUSED = %q", got)
	}
	timedOut := fmt.Errorf("connectex: %w", syscall.Errno(10060))
	if got := tvErrorText(timedOut); !strings.Contains(got, "超时") {
		t.Fatalf("WSAETIMEDOUT = %q", got)
	}
	hostUnreach := fmt.Errorf("connectex: %w", syscall.Errno(10065))
	if got := tvErrorText(hostUnreach); !strings.Contains(got, "网络不可达") {
		t.Fatalf("WSAEHOSTUNREACH = %q", got)
	}
	netUnreach := fmt.Errorf("connectex: %w", syscall.Errno(10051))
	if got := tvErrorText(netUnreach); !strings.Contains(got, "网络不可达") {
		t.Fatalf("WSAENETUNREACH = %q", got)
	}
}

// TestTVErrorTextFirewallBlocked: a source whose firewall refuses the
// address says to change the proxy node, not that a link expired.
func TestTVErrorTextFirewallBlocked(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("tvbox: 4K 海外源（Vegas）：%w", tvbox.ErrFirewallBlocked)
	if got := tvErrorText(err); !strings.Contains(got, "防火墙") || !strings.Contains(got, "代理节点") {
		t.Fatalf("tvErrorText = %q", got)
	}
}

func TestTVManualExternalPlayerFailureKeepsPlaying(t *testing.T) {
	svc := newFakeTVService()
	a, tt, opened := newTVTestApp(t, svc)
	launchAttempted := make(chan struct{}, 1)
	a.launchExternalPlayer = func(_ tvbox.ExternalPlayer, _, _ string, _ map[string]string) error {
		launchAttempted <- struct{}{}
		return errors.New("boom")
	}
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })

	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1", Title: "测试"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	_, _, _, fp := opened.last()
	a.ext.players, a.ext.scanned = []tvbox.ExternalPlayer{{ID: "mpv", Name: "mpv", Path: "/usr/bin/mpv"}}, true
	a.ext.id = "mpv"

	a.tvHandoff(a.tv.player, false)
	select {
	case <-launchAttempted:
	case <-time.After(3 * time.Second):
		t.Fatal("external player was not launched")
	}
	deadline := time.After(3 * time.Second)
	for !strings.Contains(a.toast, "外部播放器启动失败") {
		select {
		case fn := <-a.posted:
			fn()
		case <-deadline:
			t.Fatalf("handoff failure was not reported: toast=%q", a.toast)
		}
	}

	if a.tv.player.paused || !fp.Playing() {
		t.Fatalf("manual handoff failure paused playback: paused=%v playing=%v", a.tv.player.paused, fp.Playing())
	}
}

func TestTVSubscriptionCustomUserAgentAndLivePlayback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var mu sync.Mutex
	wantUA := "DesktopCustomUA/1.0"
	var seenPlaylistUAs []string

	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live.m3u" {
			mu.Lock()
			seenPlaylistUAs = append(seenPlaylistUAs, r.Header.Get("User-Agent"))
			expect := wantUA
			mu.Unlock()
			if r.Header.Get("User-Agent") != expect {
				http.Error(w, "forbidden ua", http.StatusForbidden)
				return
			}
			fmt.Fprintf(w, "#EXTM3U\n#EXTINF:-1 group-title=\"央视\",CCTV-1\n%s/live/cctv1.m3u8\n", base)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	base = srv.URL

	svc := tvbox.New(tvbox.Config{ProfileDir: t.TempDir()})
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)

	a.tvAddSubscriptionWithUA("自定义UA直播", base+"/live.m3u", "DesktopCustomUA/1.0")
	waitTV(t, a, tt, "config loaded with custom UA", func() bool {
		return a.tv.loaded != nil && len(a.tv.loaded.Lives) == 1 && len(a.tv.state.Subscriptions) == 1
	})
	sub := a.tv.state.Subscriptions[0]
	if sub.UserAgent != "DesktopCustomUA/1.0" {
		t.Fatalf("persisted subscription UA = %q", sub.UserAgent)
	}

	// Open live channel and verify media.StreamOptions carries the custom User-Agent.
	a.tvLoadLive(0)
	waitTV(t, a, tt, "live groups loaded", func() bool { return a.tv.liveLoaded && len(a.tv.liveGroups) == 1 })
	a.tvOpenLive(a.tv.liveGroups[0].Channels[0])
	waitTV(t, a, tt, "live stream opened", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	_, _, gotHdrs, _ := opened.last()
	if got := gotHdrs["User-Agent"]; got != "DesktopCustomUA/1.0" {
		t.Fatalf("live StreamOptions.Headers[User-Agent] = %q, want DesktopCustomUA/1.0", got)
	}

	// Update UA on existing subscription and confirm reload uses the new UA.
	mu.Lock()
	wantUA = "DesktopUpdatedUA/2.0"
	mu.Unlock()
	a.tvUpdateSubscriptionUA(sub.ID, "DesktopUpdatedUA/2.0")
	waitTV(t, a, tt, "config reloaded with updated UA", func() bool {
		return a.tv.loaded != nil && !a.tv.configLoading && a.tv.activeSub.UserAgent == "DesktopUpdatedUA/2.0"
	})

	mu.Lock()
	uas := append([]string(nil), seenPlaylistUAs...)
	mu.Unlock()
	if len(uas) < 2 || uas[0] != "DesktopCustomUA/1.0" || uas[len(uas)-1] != "DesktopUpdatedUA/2.0" {
		t.Fatalf("seenPlaylistUAs = %v", uas)
	}
}
