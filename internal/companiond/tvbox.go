package companiond

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"douyin/internal/tvbox"
)

const (
	tvboxInspectTimeout     = 10 * time.Second
	tvboxProbeTimeout       = 15 * time.Second
	tvboxSearchProbeTimeout = 8 * time.Second
	tvboxMaxSampleHitTitles = 5
)

// TVBoxProbeSiteResult describes one site's liveness/latency or search test result.
type TVBoxProbeSiteResult struct {
	Key           string   `json:"key"`
	Name          string   `json:"name"`
	Type          int      `json:"type"`
	OK            bool     `json:"ok"`
	LatencyMs     int      `json:"latencyMs"`
	CategoryCount int      `json:"categoryCount,omitempty"`
	HitCount      int      `json:"hitCount,omitempty"`
	SampleHits    []string `json:"sampleHits,omitempty"`
	Error         string   `json:"error,omitempty"`
}

// TVBoxProbeResult is returned by POST /admin/api/tvbox/probe.
type TVBoxProbeResult struct {
	URL             string                 `json:"url"`
	Keyword         string                 `json:"keyword,omitempty"`
	ConfigLatencyMs int                    `json:"configLatencyMs"`
	TotalSites      int                    `json:"totalSites"`
	TestedSites     int                    `json:"testedSites"`
	OKSites         int                    `json:"okSites"`
	FailedSites     int                    `json:"failedSites"`
	Sites           []TVBoxProbeSiteResult `json:"sites"`
}

var javaVersionRe = regexp.MustCompile(`version\s+"([^"]+)"|openjdk\s+([0-9][^\s"]*)`)

// TVBoxSourceView describes one subscription source in /admin/api/tvbox.
type TVBoxSourceView struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Active    bool   `json:"active"`
	SiteCount int    `json:"siteCount"`
}

// TVBoxLiveView describes one live playlist entry from the active subscription.
type TVBoxLiveView struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// TVBoxEngineView describes the headless T3 JVM engine state.
type TVBoxEngineView struct {
	Installed   bool   `json:"installed"`
	Running     bool   `json:"running"`
	JavaFound   bool   `json:"javaFound"`
	JavaVersion string `json:"javaVersion"`
	BaseURL     string `json:"baseUrl"`
	Error       string `json:"error"`
}

// TVBoxLibraryView is one OpenList / WebDAV network-drive library, its
// password and token reported only as set or not.
type TVBoxLibraryView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	BaseURL     string `json:"baseUrl"`
	Username    string `json:"username"`
	RootPath    string `json:"rootPath"`
	PasswordSet bool   `json:"passwordSet"`
	TokenSet    bool   `json:"tokenSet"`
}

// TVBoxLibraryInput adds a library, or edits the one with ID. On an edit an
// empty password or token keeps the saved one and "__clear__" removes it.
type TVBoxLibraryInput struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	BaseURL  string `json:"baseUrl"`
	Username string `json:"username"`
	Password string `json:"password"`
	Token    string `json:"token"`
	RootPath string `json:"rootPath"`
}

// TVBoxView is the JSON payload returned by /admin/api/tvbox and source mutations.
type TVBoxView struct {
	ActiveSourceURL string             `json:"activeSourceUrl"`
	Sources         []TVBoxSourceView  `json:"sources"`
	Libraries       []TVBoxLibraryView `json:"libraries"`
	Lives           []TVBoxLiveView    `json:"lives"`
	TMDBAPIKeySet   bool               `json:"tmdbApiKeySet"`
	Engine          TVBoxEngineView    `json:"engine"`
}

type tvboxManager struct {
	dir    string
	store  *tvbox.Store
	client *tvbox.Client

	mu          sync.Mutex
	siteCounts  map[string]int
	activeURL   string
	activeLives []TVBoxLiveView
	javaPathVer map[string]string
}

func newTVBoxManager(dataDir, proxyURL string) *tvboxManager {
	dir := filepath.Join(dataDir, "Douyin", "tvbox")
	client := tvbox.New(tvbox.Config{
		ProfileDir: dir,
		ProxyURL:   strings.TrimSpace(proxyURL),
	})
	st := tvbox.NewStore(dir)
	saved := st.LoadState()
	if saved.CompanionDir != "" || saved.CompanionJavaPath != "" || saved.CompanionURL != "" {
		client.ConfigureCompanion(saved.CompanionDir, saved.CompanionJavaPath, saved.CompanionURL)
	}
	return &tvboxManager{
		dir:         dir,
		store:       st,
		client:      client,
		siteCounts:  map[string]int{},
		activeLives: []TVBoxLiveView{},
		javaPathVer: map[string]string{},
	}
}

func (m *tvboxManager) Close() {
	if m != nil && m.client != nil {
		_ = m.client.Close()
	}
}

func (m *tvboxManager) SetProxy(raw string) error {
	return m.client.SetProxy(strings.TrimSpace(raw))
}

func (m *tvboxManager) EngineURL(ctx context.Context) (string, error) {
	st, err := m.client.StartCompanion(ctx)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(st.BaseURL) == "" {
		return "", errors.New("安卓源引擎未运行")
	}
	return st.BaseURL, nil
}

func (m *tvboxManager) View(ctx context.Context) TVBoxView {
	state := m.store.LoadState()
	var activeSub *tvbox.Subscription
	for i := range state.Subscriptions {
		if state.Subscriptions[i].ID == state.ActiveSubID {
			activeSub = &state.Subscriptions[i]
			break
		}
	}
	if activeSub == nil && len(state.Subscriptions) > 0 {
		activeSub = &state.Subscriptions[0]
	}

	if activeSub != nil {
		m.mu.Lock()
		_, known := m.siteCounts[activeSub.URL]
		sameActive := m.activeURL == activeSub.URL
		m.mu.Unlock()
		if !known || !sameActive {
			m.inspectSource(ctx, activeSub.URL, state.ActiveDepotURL, true)
		}
	}

	m.mu.Lock()
	sources := make([]TVBoxSourceView, 0, len(state.Subscriptions))
	activeURL := ""
	if activeSub != nil {
		activeURL = activeSub.URL
	}
	for _, sub := range state.Subscriptions {
		isActive := activeSub != nil && sub.ID == activeSub.ID
		sources = append(sources, TVBoxSourceView{
			Name:      sub.Name,
			URL:       sub.URL,
			Active:    isActive,
			SiteCount: m.siteCounts[sub.URL],
		})
	}
	lives := []TVBoxLiveView{}
	if activeURL != "" && m.activeURL == activeURL && len(m.activeLives) > 0 {
		lives = append(lives, m.activeLives...)
	}
	m.mu.Unlock()

	libraries := make([]TVBoxLibraryView, 0, len(state.Libraries))
	for _, l := range state.Libraries {
		libraries = append(libraries, TVBoxLibraryView{
			ID: l.ID, Name: l.Name, Kind: string(l.Kind), BaseURL: l.BaseURL, Username: l.Username, RootPath: l.RootPath,
			PasswordSet: l.Password != "", TokenSet: l.Token != "",
		})
	}

	return TVBoxView{
		ActiveSourceURL: activeURL,
		Sources:         sources,
		Libraries:       libraries,
		Lives:           lives,
		TMDBAPIKeySet:   strings.TrimSpace(state.TMDBKey) != "",
		Engine:          m.engineView(m.client.CompanionStatus(), nil),
	}
}

func (m *tvboxManager) inspectSource(ctx context.Context, subURL, depotURL string, isActive bool) {
	subURL = strings.TrimSpace(subURL)
	if subURL == "" {
		return
	}
	ictx, cancel := context.WithTimeout(ctx, tvboxInspectTimeout)
	defer cancel()
	cfg, err := m.client.LoadConfig(ictx, subURL, depotURL)
	if err != nil || cfg == nil {
		if isActive {
			m.mu.Lock()
			if m.activeURL != subURL {
				m.activeURL = subURL
				m.activeLives = []TVBoxLiveView{}
			}
			m.mu.Unlock()
		}
		return
	}
	lives := make([]TVBoxLiveView, 0, len(cfg.Lives))
	for _, l := range cfg.Lives {
		if strings.TrimSpace(l.URL) == "" && len(l.Channels) == 0 {
			continue
		}
		lives = append(lives, TVBoxLiveView{Name: l.Name, URL: l.URL})
	}
	m.mu.Lock()
	m.siteCounts[subURL] = len(cfg.Sites)
	if isActive {
		m.activeURL = subURL
		m.activeLives = lives
	}
	m.mu.Unlock()
}

func (m *tvboxManager) AddSource(ctx context.Context, name, rawURL string, activate bool) (TVBoxView, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return TVBoxView{}, errBadInput("请填写订阅源地址")
	}
	sub, st, err := m.store.AddSubscription(name, rawURL)
	if err != nil {
		return TVBoxView{}, errBadInput(err.Error())
	}
	if activate && st.ActiveSubID != sub.ID {
		st.ActiveSubID = sub.ID
		st.ActiveDepotURL = ""
		st.ActiveSiteKey = ""
		if err := m.store.SaveState(st); err != nil {
			return TVBoxView{}, err
		}
	}
	isActive := st.ActiveSubID == sub.ID
	m.inspectSource(ctx, sub.URL, "", isActive)
	return m.View(ctx), nil
}

func (m *tvboxManager) ActivateSource(ctx context.Context, rawURL string) (TVBoxView, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return TVBoxView{}, errBadInput("请填写要激活的订阅源地址")
	}
	st := m.store.LoadState()
	var target *tvbox.Subscription
	for i := range st.Subscriptions {
		if st.Subscriptions[i].URL == rawURL {
			target = &st.Subscriptions[i]
			break
		}
	}
	if target == nil {
		return TVBoxView{}, errNotFoundInput("未找到该订阅源")
	}
	st.ActiveSubID = target.ID
	st.ActiveDepotURL = ""
	st.ActiveSiteKey = ""
	if err := m.store.SaveState(st); err != nil {
		return TVBoxView{}, err
	}
	m.inspectSource(ctx, target.URL, "", true)
	return m.View(ctx), nil
}

func (m *tvboxManager) RemoveSource(ctx context.Context, rawURL string) (TVBoxView, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return TVBoxView{}, errBadInput("请填写要删除的订阅源地址")
	}
	st := m.store.LoadState()
	targetID := ""
	for _, sub := range st.Subscriptions {
		if sub.URL == rawURL {
			targetID = sub.ID
			break
		}
	}
	if targetID == "" {
		return TVBoxView{}, errNotFoundInput("未找到该订阅源")
	}
	if _, err := m.store.RemoveSubscription(targetID); err != nil {
		return TVBoxView{}, err
	}
	m.mu.Lock()
	delete(m.siteCounts, rawURL)
	if m.activeURL == rawURL {
		m.activeURL = ""
		m.activeLives = []TVBoxLiveView{}
	}
	m.mu.Unlock()
	return m.View(ctx), nil
}

// SaveLibrary adds or edits an OpenList / WebDAV library. Paired devices
// receive it with tvbox-state.json on their next sync.
func (m *tvboxManager) SaveLibrary(ctx context.Context, in TVBoxLibraryInput) (TVBoxView, error) {
	lib := tvbox.RemoteLibrary{
		ID: strings.TrimSpace(in.ID), Name: strings.TrimSpace(in.Name), Kind: tvbox.RemoteOpenList,
		BaseURL: in.BaseURL, Username: in.Username, RootPath: in.RootPath,
	}
	switch strings.ToLower(strings.TrimSpace(in.Kind)) {
	case "", string(tvbox.RemoteOpenList):
	case string(tvbox.RemoteWebDAV):
		lib.Kind = tvbox.RemoteWebDAV
	default:
		return TVBoxView{}, errBadInput("网盘类型只能是 openlist 或 webdav")
	}
	if lib.ID != "" {
		libs := m.store.LoadState().Libraries
		i := slices.IndexFunc(libs, func(l tvbox.RemoteLibrary) bool { return l.ID == lib.ID })
		if i < 0 {
			return TVBoxView{}, errNotFoundInput("未找到该网盘影库")
		}
		lib.Password, lib.Token = libs[i].Password, libs[i].Token
	}
	lib.Password = patchSecret(lib.Password, in.Password)
	lib.Token = patchSecret(lib.Token, strings.TrimSpace(in.Token))
	if lib.Kind == tvbox.RemoteWebDAV {
		lib.Token = ""
	}
	if u, err := url.Parse(strings.TrimSpace(lib.BaseURL)); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return TVBoxView{}, errBadInput("服务器地址需要以 http:// 或 https:// 开头")
	}
	if _, _, err := m.store.AddLibrary(lib); err != nil {
		return TVBoxView{}, err
	}
	return m.View(ctx), nil
}

// patchSecret is a saved secret after an edit sends next: empty keeps it and
// the clear sentinel removes it.
func patchSecret(saved, next string) string {
	switch {
	case strings.TrimSpace(next) == clearSecretSentinel:
		return ""
	case next == "":
		return saved
	}
	return next
}

func (m *tvboxManager) RemoveLibrary(ctx context.Context, id string) (TVBoxView, error) {
	id = strings.TrimSpace(id)
	if id == "" || !slices.ContainsFunc(m.store.LoadState().Libraries, func(l tvbox.RemoteLibrary) bool { return l.ID == id }) {
		return TVBoxView{}, errNotFoundInput("未找到该网盘影库")
	}
	if _, err := m.store.RemoveLibrary(id); err != nil {
		return TVBoxView{}, err
	}
	return m.View(ctx), nil
}

func (m *tvboxManager) SetTMDBKey(key string) error {
	_, err := m.store.SetTMDBKey(key)
	return err
}

func (m *tvboxManager) ReloadFromDisk() {
	m.mu.Lock()
	m.store = tvbox.NewStore(m.dir)
	m.siteCounts = map[string]int{}
	m.activeURL = ""
	m.activeLives = []TVBoxLiveView{}
	m.mu.Unlock()
}

func (m *tvboxManager) Probe(ctx context.Context, rawURL, keyword string) (TVBoxProbeResult, error) {
	targetURL := strings.TrimSpace(rawURL)
	keyword = strings.TrimSpace(keyword)
	depotURL := ""

	st := m.store.LoadState()
	if targetURL == "" {
		for _, sub := range st.Subscriptions {
			if sub.ID == st.ActiveSubID {
				targetURL = strings.TrimSpace(sub.URL)
				depotURL = strings.TrimSpace(st.ActiveDepotURL)
				break
			}
		}
		if targetURL == "" && len(st.Subscriptions) > 0 {
			targetURL = strings.TrimSpace(st.Subscriptions[0].URL)
		}
	}
	if targetURL == "" {
		return TVBoxProbeResult{}, errBadInput("请先添加或指定要检测的订阅源地址")
	}

	cfgCtx, cfgCancel := context.WithTimeout(ctx, tvboxInspectTimeout)
	cfgStart := time.Now()
	cfg, err := m.client.LoadConfig(cfgCtx, targetURL, depotURL)
	cfgLatencyMs := int(time.Since(cfgStart).Milliseconds())
	cfgCancel()
	if err != nil {
		return TVBoxProbeResult{}, err
	}
	if cfg == nil {
		return TVBoxProbeResult{}, errors.New("订阅源返回空配置")
	}

	m.mu.Lock()
	m.siteCounts[targetURL] = len(cfg.Sites)
	m.mu.Unlock()

	siteByKey := make(map[string]tvbox.Site, len(cfg.Sites))
	for _, s := range cfg.Sites {
		siteByKey[s.Key] = s
	}

	res := TVBoxProbeResult{
		URL:             targetURL,
		Keyword:         keyword,
		ConfigLatencyMs: cfgLatencyMs,
		TotalSites:      len(cfg.Sites),
		Sites:           []TVBoxProbeSiteResult{},
	}

	if keyword == "" {
		pctx, cancel := context.WithTimeout(ctx, tvboxProbeTimeout)
		probes := m.client.ProbeSites(pctx, cfg.Sites, nil)
		cancel()

		res.Sites = make([]TVBoxProbeSiteResult, 0, len(probes))
		for _, p := range probes {
			site := siteByKey[p.SiteKey]
			entry := TVBoxProbeSiteResult{
				Key:           p.SiteKey,
				Name:          firstNonEmpty(p.SiteName, site.Name, p.SiteKey),
				Type:          int(site.Type),
				OK:            p.OK,
				LatencyMs:     p.LatencyMs,
				CategoryCount: p.CategoryCount,
				Error:         strings.TrimSpace(p.Err),
			}
			if entry.OK {
				res.OKSites++
			} else {
				res.FailedSites++
			}
			res.Sites = append(res.Sites, entry)
		}
		res.TestedSites = len(res.Sites)
		return res, nil
	}

	sctx, cancel := context.WithTimeout(ctx, tvboxSearchProbeTimeout)
	searchStart := time.Now()
	latencyByKey := make(map[string]int, len(cfg.Sites))
	hits := m.client.SearchSites(sctx, cfg.Sites, keyword, func(h tvbox.SearchHit) {
		latencyByKey[h.SiteKey] = int(time.Since(searchStart).Milliseconds())
	})
	cancel()

	res.Sites = make([]TVBoxProbeSiteResult, 0, len(hits))
	for _, h := range hits {
		site := siteByKey[h.SiteKey]
		samples := make([]string, 0, min(len(h.Items), tvboxMaxSampleHitTitles))
		for _, item := range h.Items {
			title := strings.TrimSpace(item.Title)
			if title == "" {
				continue
			}
			samples = append(samples, title)
			if len(samples) >= tvboxMaxSampleHitTitles {
				break
			}
		}
		errMsg := strings.TrimSpace(h.Err)
		ok := errMsg == ""
		if ok {
			res.OKSites++
		} else {
			res.FailedSites++
		}
		res.Sites = append(res.Sites, TVBoxProbeSiteResult{
			Key:        h.SiteKey,
			Name:       firstNonEmpty(h.SiteName, site.Name, h.SiteKey),
			Type:       int(site.Type),
			OK:         ok,
			LatencyMs:  latencyByKey[h.SiteKey],
			HitCount:   len(h.Items),
			SampleHits: samples,
			Error:      errMsg,
		})
	}
	res.TestedSites = len(res.Sites)
	return res, nil
}

func (m *tvboxManager) EngineAction(ctx context.Context, action string) (TVBoxEngineView, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "start":
		st, err := m.client.StartCompanion(ctx)
		return m.engineView(st, err), err
	case "stop":
		err := m.client.StopCompanion()
		return m.engineView(m.client.CompanionStatus(), err), err
	case "install":
		st, err := m.client.InstallCompanion(ctx, "", nil)
		return m.engineView(st, err), err
	default:
		return TVBoxEngineView{}, errBadInput("未知引擎操作：" + action)
	}
}

func (m *tvboxManager) engineView(st tvbox.CompanionStatus, actionErr error) TVBoxEngineView {
	javaPath := strings.TrimSpace(st.JavaPath)
	javaVer := strings.TrimSpace(st.JavaVersion)
	if javaPath != "" && javaVer == "" {
		javaVer = m.probeJavaVersion(javaPath)
	}
	errStr := strings.TrimSpace(st.Err)
	if actionErr != nil && errStr == "" {
		errStr = actionErr.Error()
	}
	return TVBoxEngineView{
		Installed:   st.Installed,
		Running:     st.Running,
		JavaFound:   javaPath != "",
		JavaVersion: javaVer,
		BaseURL:     st.BaseURL,
		Error:       errStr,
	}
}

func (m *tvboxManager) probeJavaVersion(javaPath string) string {
	m.mu.Lock()
	if v, ok := m.javaPathVer[javaPath]; ok {
		m.mu.Unlock()
		return v
	}
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, javaPath, "-version")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	ver := ""
	if err := cmd.Run(); err == nil {
		raw := out.String()
		if sub := javaVersionRe.FindStringSubmatch(raw); len(sub) >= 3 {
			ver = firstNonEmpty(sub[1], sub[2])
		} else if line, _, _ := strings.Cut(strings.TrimSpace(raw), "\n"); line != "" {
			ver = strings.TrimSpace(line)
		}
	}

	m.mu.Lock()
	m.javaPathVer[javaPath] = ver
	m.mu.Unlock()
	return ver
}
