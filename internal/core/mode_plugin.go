package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"douyin/internal/bili"
	"douyin/internal/hub"
	"douyin/internal/media"
	"douyin/internal/plugin"
)

const (
	pluginPageSize            = 24
	pluginShortPageSize       = 12
	pluginAISearchTimeout     = 6 * time.Second
	pluginCoreLiveOpenTimeout = 12 * time.Second

	// Aspect1x1 is the square card shape used by audio / radio stations.
	Aspect1x1 = "1:1"
)

var (
	pluginCoreDirectOnce sync.Once
	pluginCoreDirectInst *http.Client
)

func pluginCoreDirectClient() *http.Client {
	pluginCoreDirectOnce.Do(func() {
		pluginCoreDirectInst = &http.Client{
			Transport: &http.Transport{
				Proxy: nil,
				DialContext: (&net.Dialer{
					Timeout:   2500 * time.Millisecond,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				ResponseHeaderTimeout: 5 * time.Second,
				MaxIdleConns:          32,
				MaxIdleConnsPerHost:   16,
				IdleConnTimeout:       60 * time.Second,
			},
		}
	})
	return pluginCoreDirectInst
}

func isDomesticPluginMediaHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return false
	}
	if host == "cn" || strings.HasSuffix(host, ".cn") {
		return true
	}
	for _, suf := range []string{
		"qingting.fm",
		"myalicdn.com",
		"hndt.com",
		"xmcdn.com",
		"ximalaya.com",
		"fm891.net",
		"alicdn.com",
	} {
		if host == suf || strings.HasSuffix(host, "."+suf) {
			return true
		}
	}
	return false
}

func isLoopbackPluginMediaURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func openPluginCoreStream(ctx context.Context, scope *PlayScope, rawURL string, headers map[string]string, base *http.Client, seekable bool) (string, error) {
	if seekable || isLoopbackPluginMediaURL(rawURL) {
		return scope.Stream(ctx, rawURL, media.StreamOptions{Headers: headers, Client: base}, seekable)
	}
	direct := pluginCoreDirectClient()
	var clients []*http.Client
	if isDomesticPluginMediaHost(rawURL) {
		clients = []*http.Client{direct}
		if base != nil && base != direct {
			clients = append(clients, base)
		}
	} else {
		clients = []*http.Client{base}
		if base != direct {
			clients = append(clients, direct)
		}
	}
	var lastErr error
	for _, cl := range clients {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		attemptCtx, cancel := context.WithTimeout(ctx, pluginCoreLiveOpenTimeout)
		su, err := scope.Stream(attemptCtx, rawURL, media.StreamOptions{Headers: headers, Client: cl}, false)
		cancel()
		if err == nil {
			return su, nil
		}
		lastErr = err
	}
	return "", lastErr
}

// PluginInfo summarizes an installed or built-in plugin on GET /api/v1/plugins.
type PluginInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Label        string   `json:"label"`
	Version      string   `json:"version,omitempty"`
	Group        string   `json:"group"`
	AccentColor  string   `json:"accentColor"`
	IsVertical   bool     `json:"isVertical,omitempty"`
	Builtin      bool     `json:"builtin"`
	Capabilities []string `json:"capabilities"`
	IconURL      string   `json:"iconUrl,omitempty"`
	Layout       string   `json:"layout,omitempty"`
}

func toPluginInfo(m plugin.Manifest) PluginInfo {
	caps := slices.Clone(m.Capabilities)
	if caps == nil {
		caps = []string{}
	}
	iconURL := ""
	if len(m.PNGBytes) > 0 || len(m.IconBytes) > 0 {
		iconURL = "/api/v1/modes/" + m.ID + "/icon"
	}
	name := strings.TrimSpace(m.Name)
	label := strings.TrimSpace(m.Label)
	if name == "" {
		name = label
	}
	if label == "" {
		label = name
	}
	return PluginInfo{
		ID:           m.ID,
		Name:         name,
		Label:        label,
		Version:      m.Version,
		Group:        m.EffectiveGroup(),
		AccentColor:  m.EffectiveAccent(),
		IsVertical:   m.IsVertical,
		Builtin:      m.Builtin,
		Capabilities: caps,
		IconURL:      iconURL,
		Layout:       m.Layout,
	}
}

type pluginWorkBundle struct {
	Detail   plugin.WorkDetail
	Episodes []plugin.EpisodeItem
}

type pluginPlayMeta struct {
	title        string
	posterURL    string
	contentKind  string
	remarks      string
	episodeID    string
	episodeToken string
	episodeNum   int
	episodeTitle string
	providerID   string
	isLive       bool
}

type pluginMode struct {
	base
	e    *env
	reg  *plugin.Registry
	mode Mode
	inst plugin.Instance

	bundles *adaptCache[pluginWorkBundle]
	danmaku *adaptCache[[]plugin.DanmakuItem]

	mu          sync.Mutex
	activePlays map[string]pluginPlayMeta
}

func newPluginMode(e *env, reg *plugin.Registry, id string) (adapter, error) {
	if reg == nil {
		return nil, errors.New("plugin registry not initialized")
	}
	inst, err := reg.Open(id)
	if err != nil {
		return nil, err
	}
	return &pluginMode{
		e:           e,
		reg:         reg,
		mode:        Mode(id),
		inst:        inst,
		bundles:     newAdaptCache[pluginWorkBundle](24),
		danmaku:     newAdaptCache[[]plugin.DanmakuItem](8),
		activePlays: map[string]pluginPlayMeta{},
	}, nil
}

func (p *pluginMode) manifest() plugin.Manifest {
	if p.reg != nil {
		if m, ok := p.reg.Manifest(string(p.mode)); ok {
			return m
		}
	}
	return p.inst.Manifest()
}

func (p *pluginMode) hist() *plugin.HistoryStore {
	return p.inst.History()
}

func (p *pluginMode) label() string {
	m := p.manifest()
	return adaptFirst(m.Label, m.Name, string(p.mode))
}

func (p *pluginMode) Info(ctx context.Context) ModeInfo {
	m := p.manifest()
	return ModeInfo{
		Ready:      true,
		SignedIn:   p.Auth(ctx).SignedIn,
		NeedsLogin: false,
		NeedsProxy: m.Network.ProxyPolicy == "proxy",
	}
}

func (p *pluginMode) SetProxy(raw string) error {
	proxyURL := strings.TrimSpace(raw)
	m := p.manifest()
	return p.inst.Reconfigure(plugin.RuntimeConfig{
		BaseURL:    m.Network.BaseURL,
		ProfileDir: p.e.profileDir,
		ProxyURL:   proxyURL,
		Direct:     strings.EqualFold(m.Network.ProxyPolicy, "direct") || (!strings.EqualFold(m.Network.ProxyPolicy, "system") && proxyURL == ""),
	})
}

func (p *pluginMode) Trim() {
	p.bundles.clear()
	p.danmaku.clear()
	p.mu.Lock()
	clear(p.activePlays)
	p.mu.Unlock()
}

func (p *pluginMode) Close() {
	if h := p.hist(); h != nil {
		_ = h.Flush()
	}
}

func (p *pluginMode) channelSpecs(ctx context.Context) ([]plugin.ChannelSpec, error) {
	specs, err := p.inst.Channels(ctx)
	if err != nil && !errors.Is(err, plugin.ErrUnsupported) {
		return nil, err
	}
	if len(specs) == 0 {
		specs = p.manifest().Channels
	}
	return specs, nil
}

func (p *pluginMode) Channels(ctx context.Context) ([]ChannelTab, error) {
	specs, err := p.channelSpecs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ChannelTab, 0, len(specs))
	for _, sp := range specs {
		kind := strings.TrimSpace(sp.Kind)
		if kind == "" {
			kind = "grid"
		} else if kind == "calendar" {
			kind = "shelves"
		}
		out = append(out, ChannelTab{
			ID:    sp.ID,
			Title: adaptFirst(sp.Title, sp.ID),
			Kind:  kind,
		})
	}
	return out, nil
}

func (p *pluginMode) Feed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	if id, ok := strings.CutPrefix(q.Channel, "author:"); ok {
		return p.authorFeed(ctx, id, q)
	}
	specs, err := p.channelSpecs(ctx)
	if err != nil {
		return FeedPage{}, err
	}
	chID := strings.TrimSpace(q.Channel)
	var chosen *plugin.ChannelSpec
	if chID == "" {
		if len(specs) > 0 {
			chosen = &specs[0]
		} else {
			return p.homeFeed(ctx, q.Cursor)
		}
	} else {
		for i := range specs {
			if specs[i].ID == chID {
				chosen = &specs[i]
				break
			}
		}
		if chosen == nil {
			if len(specs) == 0 && chID == "home" {
				return p.homeFeed(ctx, q.Cursor)
			}
			return FeedPage{}, errNotFound("未知频道：" + q.Channel)
		}
	}

	switch {
	case chosen.ID == "calendar" || chosen.Kind == "calendar":
		return p.calendarFeed(ctx, q)
	case chosen.Kind == "short_feed" || chosen.ID == "short":
		return p.shortFeed(ctx, q)
	case chosen.Kind == "shelves" || chosen.ID == "home":
		return p.homeFeed(ctx, q.Cursor)
	default:
		return p.catalogFeed(ctx, *chosen, q)
	}
}

func (p *pluginMode) isAudioPlugin() bool {
	return p.manifest().IsAudio()
}

func (p *pluginMode) cardAspect(contentKind string) string {
	kind := strings.ToLower(strings.TrimSpace(contentKind))
	if kind == "short_drama" || p.manifest().IsVertical {
		return Aspect9x16
	}
	if kind == "radio" || p.isAudioPlugin() {
		return Aspect1x1
	}
	// A TV channel's poster is its wide logo frame.
	if kind == "tv_live" {
		return Aspect16x9
	}
	// A note community's covers are portrait; each card's own shape rides in posterAspect.
	if p.manifest().Layout == plugin.LayoutWaterfall {
		return Aspect3x4
	}
	return Aspect2x3
}

func (p *pluginMode) homeFeed(ctx context.Context, cursor string) (FeedPage, error) {
	hf, err := p.inst.HomeFeed(ctx, cursor)
	if err != nil {
		return FeedPage{}, err
	}
	var out FeedPage
	for _, sec := range hf.Sections {
		// TV opens works only; a list card (a reader plugin's category) has no page there.
		sec.Cards = slices.DeleteFunc(slices.Clone(sec.Cards), func(c plugin.CatalogCard) bool { return c.ContentKind == plugin.ContentKindList })
		if len(sec.Cards) == 0 {
			continue
		}
		shelfAspect := p.cardAspect(sec.Cards[0].ContentKind)
		out.Shelves = append(out.Shelves, Shelf{
			ID:     adaptFirst(sec.ID, sec.Title),
			Title:  adaptFirst(sec.Title, sec.ID),
			Aspect: shelfAspect,
			Items:  p.catalogCards(sec.Cards),
		})
	}
	if hf.HasMore && hf.NextCursor != "" {
		out.NextCursor = hf.NextCursor
		out.HasMore = true
	}
	return out, nil
}

func (p *pluginMode) shortFeed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	defaultSort := "latest"
	if opts := p.manifest().ShortSortOptions; len(opts) > 0 && strings.TrimSpace(opts[0].Value) != "" {
		defaultSort = strings.TrimSpace(opts[0].Value)
	}
	sortBy := adaptFirst(q.Filter.Get("sort"), defaultSort)
	sf, err := p.inst.ShortDramaFeed(ctx, sortBy, q.Cursor, pluginShortPageSize)
	if err != nil {
		return FeedPage{}, err
	}
	items := make([]MediaCard, 0, len(sf.Items))
	for _, it := range sf.Items {
		id := adaptFirst(it.Card.ID, it.Entry.Token)
		if id == "" {
			continue
		}
		rawCoverURL := adaptFirst(it.Card.PosterURL, it.Card.BackdropURL)
		items = append(items, MediaCard{
			Source:      p.mode,
			ID:          id,
			Title:       adaptFirst(it.Card.Title, it.Entry.DisplayName, id),
			Subtitle:    adaptFirst(it.Card.Remarks, it.Entry.DisplayName, pluginCardMeta(it.Card)),
			Author:      strings.Join(it.Card.Actors, " / "),
			Cover:       p.e.ImageURL(p.mode, rawCoverURL),
			CoverFormat: "auto",
			Aspect:      Aspect9x16,
			Badge:       adaptFirst(it.Card.Remarks, "短剧"),
			Score:       it.Card.Score,
			IsVertical:  true,
			Extra: map[string]any{
				"contentKind":  "short_drama",
				"token":        it.Entry.Token,
				"episodeId":    it.Entry.EpisodeID,
				"episodeTitle": it.Entry.DisplayName,
				"providerId":   it.Entry.ProviderID,
				"title":        it.Card.Title,
				"cover":        rawCoverURL,
			},
		})
	}
	out := FeedPage{Items: items}
	if sf.HasMore && sf.NextCursor != "" {
		out.NextCursor = sf.NextCursor
		out.HasMore = true
	}
	return out, nil
}

func defaultPluginBrowseFilters() []FilterGroup {
	return []FilterGroup{
		{
			Key:   "sort",
			Label: "排序",
			Options: []FilterOption{
				{Value: "trending", Label: "近期热播"},
				{Value: "heat_desc", Label: "最高热度"},
				{Value: "updated_desc", Label: "最近更新"},
				{Value: "year_desc", Label: "最新年份"},
			},
		},
		{
			Key:   "area",
			Label: "地区",
			Options: []FilterOption{
				{Value: "", Label: "全部"},
				{Value: "中国大陆", Label: "中国大陆"},
				{Value: "中国香港", Label: "中国香港"},
				{Value: "中国台湾", Label: "中国台湾"},
				{Value: "美国", Label: "美国"},
				{Value: "日本", Label: "日本"},
				{Value: "韩国", Label: "韩国"},
				{Value: "英国", Label: "英国"},
			},
		},
		{
			Key:   "year",
			Label: "年份",
			Options: []FilterOption{
				{Value: "", Label: "全部"},
				{Value: "2026", Label: "2026"},
				{Value: "2025", Label: "2025"},
				{Value: "2024", Label: "2024"},
				{Value: "2023", Label: "2023"},
				{Value: "2022", Label: "2022"},
			},
		},
	}
}

func convertPluginFilters(in []plugin.FilterGroup) []FilterGroup {
	out := make([]FilterGroup, 0, len(in))
	for _, g := range in {
		opts := make([]FilterOption, 0, len(g.Options))
		for _, o := range g.Options {
			opts = append(opts, FilterOption{Value: o.Value, Label: o.Label})
		}
		out = append(out, FilterGroup{Key: g.Key, Label: g.Label, Options: opts})
	}
	return out
}

func pluginFilterVal(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "全部" {
		return ""
	}
	return v
}

func (p *pluginMode) catalogFiltersFor(spec plugin.ChannelSpec) []FilterGroup {
	if len(spec.Filters) > 0 {
		return convertPluginFilters(spec.Filters)
	}
	if m := p.manifest(); len(m.CatalogFilters) > 0 {
		groups := convertPluginFilters(m.CatalogFilters)
		if spec.ID != "" && spec.ID != "catalog" {
			// When the channel tab itself selects a fixed content kind (such as
			// "movie" or "series"), omit the redundant "kind" filter group.
			filtered := make([]FilterGroup, 0, len(groups))
			for _, g := range groups {
				if g.Key == "kind" && slices.ContainsFunc(g.Options, func(o FilterOption) bool { return o.Value == spec.ID }) {
					continue
				}
				filtered = append(filtered, g)
			}
			return filtered
		}
		return groups
	}
	return defaultPluginBrowseFilters()
}

func (p *pluginMode) catalogFeed(ctx context.Context, spec plugin.ChannelSpec, q FeedQuery) (FeedPage, error) {
	page := max(1, adaptAtoi(q.Cursor))
	var filterMap map[string]string
	if len(q.Filter) > 0 {
		filterMap = make(map[string]string, len(q.Filter))
		for k := range q.Filter {
			if v := pluginFilterVal(q.Filter.Get(k)); v != "" {
				filterMap[k] = v
			}
		}
	}
	browseKind := spec.ID
	if browseKind == "catalog" {
		browseKind = pluginFilterVal(q.Filter.Get("kind"))
	}
	pg, err := p.inst.BrowseCatalog(ctx, plugin.BrowseQuery{
		Kind:    browseKind,
		Genre:   pluginFilterVal(q.Filter.Get("genre")),
		Area:    pluginFilterVal(q.Filter.Get("area")),
		Year:    pluginFilterVal(q.Filter.Get("year")),
		Sort:    adaptFirst(q.Filter.Get("sort"), "trending"),
		Page:    page,
		Limit:   pluginPageSize,
		Filters: filterMap,
	})
	if err != nil {
		return FeedPage{}, err
	}
	out := FeedPage{
		Filters: p.catalogFiltersFor(spec),
		Items:   p.catalogCards(pg.Cards),
	}
	if pg.HasMore {
		out.NextCursor = strconv.Itoa(page + 1)
		out.HasMore = true
	}
	return out, nil
}

func (p *pluginMode) calendarFeed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	defaultKind := "all"
	if ks := p.manifest().CalendarKinds; len(ks) > 0 && strings.TrimSpace(ks[0].Value) != "" {
		defaultKind = strings.TrimSpace(ks[0].Value)
	}
	kind := adaptFirst(q.Filter.Get("kind"), defaultKind)
	days, err := p.inst.WatchCalendar(ctx, kind)
	if err != nil {
		return FeedPage{}, err
	}
	var out FeedPage
	for _, day := range days {
		if len(day.Cards) == 0 {
			continue
		}
		out.Shelves = append(out.Shelves, Shelf{
			ID:     adaptFirst(day.Day, day.Label),
			Title:  adaptFirst(day.Label, day.Day),
			Aspect: Aspect2x3,
			Items:  p.catalogCards(day.Cards),
		})
	}
	return out, nil
}

func (p *pluginMode) catalogCards(cs []plugin.CatalogCard) []MediaCard {
	out := make([]MediaCard, 0, len(cs))
	for _, c := range cs {
		if c.ID != "" {
			out = append(out, p.catalogCard(c))
		}
	}
	return out
}

func pluginCardMeta(c plugin.CatalogCard) string {
	var parts []string
	if c.Year > 0 {
		parts = append(parts, strconv.Itoa(c.Year))
	}
	if a := strings.TrimSpace(c.Area); a != "" {
		parts = append(parts, a)
	}
	if len(c.Genres) > 0 {
		parts = append(parts, strings.Join(c.Genres[:min(2, len(c.Genres))], "/"))
	}
	return strings.Join(parts, " · ")
}

func (p *pluginMode) catalogCard(c plugin.CatalogCard) MediaCard {
	isVert := c.ContentKind == "short_drama" || p.manifest().IsVertical
	aspect := p.cardAspect(c.ContentKind)
	kind := strings.ToLower(strings.TrimSpace(c.ContentKind))
	author := strings.Join(c.Directors, " / ")
	if author == "" && len(c.Actors) > 0 {
		author = strings.Join(c.Actors[:min(3, len(c.Actors))], " / ")
	}
	rawCoverURL := adaptFirst(c.PosterURL, c.BackdropURL)
	card := MediaCard{
		Source:      p.mode,
		ID:          c.ID,
		Title:       c.Title,
		Subtitle:    adaptFirst(pluginCardMeta(c), c.Remarks),
		Author:      author,
		AuthorID:    c.AuthorID,
		Cover:       p.e.ImageURL(p.mode, rawCoverURL),
		CoverFormat: "auto",
		Aspect:      aspect,
		Badge:       c.Remarks,
		Score:       c.Score,
		IsLive:      kind == "tv_live" || kind == "radio" || plugin.IsLiveURLKind(kind),
		IsVertical:  isVert,
		Extra: map[string]any{
			"contentKind": c.ContentKind,
			"workId":      c.WorkID,
		},
	}
	if c.AuthorToken != "" {
		card.Extra["authorToken"] = c.AuthorToken
	}
	if c.PosterAspect > 0 {
		card.Extra["posterAspect"] = c.PosterAspect
	}
	// A note community's heat is the note's likes, which its waterfall shows.
	if c.HeatValue > 0 && p.manifest().Layout == plugin.LayoutWaterfall {
		card.Extra["likeCount"] = int64(c.HeatValue)
	}
	if c.AvatarURL != "" {
		card.Extra["authorAvatar"] = p.e.ImageURL(p.mode, c.AvatarURL)
	}
	return card
}

func encodePluginEpisodeID(token, epID string) string {
	token = strings.TrimSpace(token)
	epID = strings.TrimSpace(epID)
	switch {
	case token != "" && epID != "":
		return token + "|" + epID
	case token != "":
		return token
	case epID != "":
		return "|" + epID
	default:
		return ""
	}
}

func decodePluginEpisodeID(raw string) (token, epID string) {
	s := strings.TrimSpace(raw)
	if tok, eid, ok := strings.Cut(s, "|"); ok {
		return strings.TrimSpace(tok), strings.TrimSpace(eid)
	}
	return s, ""
}

func (p *pluginMode) loadBundle(ctx context.Context, variantID string) (pluginWorkBundle, error) {
	variantID = strings.TrimSpace(variantID)
	if variantID == "" {
		return pluginWorkBundle{}, errBadRequest("缺少 id")
	}
	if cached, ok := p.bundles.get(variantID); ok {
		return cached, nil
	}
	var (
		wg     sync.WaitGroup
		det    plugin.WorkDetail
		eps    []plugin.EpisodeItem
		detErr error
		epsErr error
	)
	wg.Add(2)
	go func() { defer wg.Done(); det, detErr = p.inst.Detail(ctx, variantID) }()
	go func() { defer wg.Done(); eps, epsErr = p.inst.AllEpisodes(ctx, variantID) }()
	wg.Wait()
	if detErr != nil && epsErr != nil {
		return pluginWorkBundle{}, detErr
	}
	if det.Card.ID == "" {
		det.Card.ID = variantID
	}
	bundle := pluginWorkBundle{Detail: det, Episodes: eps}
	if len(eps) > 0 {
		p.bundles.put(variantID, bundle)
	}
	return bundle, nil
}

func pluginEpisodes(items []plugin.EpisodeItem) []Episode {
	out := make([]Episode, 0, len(items))
	for i, ep := range items {
		title := strings.TrimSpace(ep.Title)
		if title == "" {
			title = fmt.Sprintf("第%d集", max(ep.Number, i+1))
		}
		out = append(out, Episode{
			Index: i,
			ID:    encodePluginEpisodeID(ep.Token, ep.ID),
			Title: title,
			Extra: map[string]any{
				"token":     ep.Token,
				"episodeId": ep.ID,
			},
		})
	}
	return out
}

func (p *pluginMode) routeSpecs() []plugin.RouteSpec {
	if rs := p.manifest().Routes; len(rs) > 0 {
		return rs
	}
	return []plugin.RouteSpec{{ID: "auto", Name: "智能优选", ProviderID: ""}}
}

func (p *pluginMode) buildRoutes(eps []Episode) []Route {
	specs := p.routeSpecs()
	routes := make([]Route, 0, len(specs))
	for _, sp := range specs {
		routes = append(routes, Route{
			ID:       sp.ID,
			Name:     adaptFirst(sp.Name, sp.ID),
			Episodes: eps,
		})
	}
	return routes
}

func (p *pluginMode) findRoute(routeID string) plugin.RouteSpec {
	routeID = strings.TrimSpace(routeID)
	specs := p.routeSpecs()
	for _, sp := range specs {
		if sp.ID == routeID {
			return sp
		}
	}
	return specs[0]
}

func (p *pluginMode) routeIDForProvider(providerID string) string {
	providerID = strings.TrimSpace(providerID)
	specs := p.routeSpecs()
	if providerID == "" {
		return specs[0].ID
	}
	for _, sp := range specs {
		if sp.ProviderID != "" && sp.ProviderID == providerID {
			return sp.ID
		}
	}
	if strings.HasPrefix(providerID, "official-") || strings.HasPrefix(providerID, "byte") {
		return specs[0].ID
	}
	for _, sp := range specs {
		if sp.ID == "direct" {
			return "direct"
		}
	}
	return specs[0].ID
}

func (p *pluginMode) routeRefs(activeRouteID string) []RouteRef {
	specs := p.routeSpecs()
	out := make([]RouteRef, 0, len(specs))
	for _, sp := range specs {
		out = append(out, RouteRef{
			ID:     sp.ID,
			Name:   adaptFirst(sp.Name, sp.ID),
			Active: sp.ID == activeRouteID,
		})
	}
	return out
}

func (p *pluginMode) Detail(ctx context.Context, q DetailQuery) (Detail, error) {
	bundle, err := p.loadBundle(ctx, q.ID)
	if err != nil {
		return Detail{}, err
	}
	det := bundle.Detail
	eps := pluginEpisodes(bundle.Episodes)
	card := p.catalogCard(det.Card)
	totalEps := max(det.TotalEpisodeCount, det.CurrentEpisodeCount, len(eps))
	card.TotalEpisodes = totalEps
	if det.EpisodeProgressText != "" && card.Badge == "" {
		card.Badge = det.EpisodeProgressText
	}

	tags := slices.Clone(det.Card.Genres)
	if det.EpisodeProgressText != "" && !slices.Contains(tags, det.EpisodeProgressText) {
		tags = append(tags, det.EpisodeProgressText)
	}
	year := ""
	if det.Card.Year > 0 {
		year = strconv.Itoa(det.Card.Year)
	}

	relAspect := p.cardAspect(det.Card.ContentKind)
	related := make([]MediaCard, 0, len(det.Variants))
	for _, v := range det.Variants {
		if v.ID == "" || v.ID == det.Card.ID {
			continue
		}
		related = append(related, MediaCard{
			Source:      p.mode,
			ID:          v.ID,
			Title:       adaptFirst(v.Title, det.Card.Title, v.ID),
			Subtitle:    adaptFirst(v.Remarks, v.Season),
			Cover:       p.e.ImageURL(p.mode, adaptFirst(det.Card.PosterURL, det.Card.BackdropURL)),
			CoverFormat: "auto",
			Aspect:      relAspect,
			Badge:       adaptFirst(v.Season, "同系列"),
			IsVertical:  p.manifest().IsVertical,
			Extra:       map[string]any{},
		})
	}

	resumeRoute := p.routeSpecs()[0].ID
	resumeEpIdx := 0
	resumePos := 0
	if hStore := p.hist(); hStore != nil {
		if h, ok := hStore.Get(det.Card.ID); ok {
			resumePos = resumeSec(int(h.PositionSec), int(h.DurationSec))
			resumeRoute = p.routeIDForProvider(h.ProviderID)
			if i := slices.IndexFunc(bundle.Episodes, func(e plugin.EpisodeItem) bool {
				return (h.EpisodeID != "" && e.ID == h.EpisodeID) || (h.EpisodeToken != "" && e.Token == h.EpisodeToken)
			}); i >= 0 {
				resumeEpIdx = i
			} else if h.EpisodeNum > 0 && len(bundle.Episodes) > 0 {
				resumeEpIdx = min(h.EpisodeNum-1, len(bundle.Episodes)-1)
			}
		}
	}

	out := Detail{
		Description:        adaptFirst(det.Description, det.Card.Description),
		Year:               year,
		Area:               det.Card.Area,
		Actors:             det.Card.Actors,
		Routes:             p.buildRoutes(eps),
		ResumeRouteID:      resumeRoute,
		ResumeEpisodeIndex: resumeEpIdx,
		ResumePositionSec:  resumePos,
		Related:            related,
	}
	if s := det.Social; s != nil {
		card.Author = adaptFirst(card.Author, s.AuthorName)
		card.AuthorID = adaptFirst(card.AuthorID, s.AuthorID)
		for _, tag := range s.Tags {
			if tag = strings.TrimSpace(tag); tag != "" && !slices.Contains(tags, tag) {
				tags = append(tags, tag)
			}
		}
		// The note page's bar opens on the site's counts and the viewer's own like.
		card.Extra["likeCount"], card.Extra["collectCount"], card.Extra["commentCount"] = s.Likes, s.Collects, s.Comments
		if s.TimeText != "" {
			card.Extra["pubTime"] = s.TimeText
		}
		if s.Location != "" {
			card.Extra["location"] = s.Location
		}
		if s.AuthorAvatar != "" && card.Extra["authorAvatar"] == nil {
			card.Extra["authorAvatar"] = p.e.ImageURL(p.mode, s.AuthorAvatar)
		}
		if s.AuthorToken != "" && card.Extra["authorToken"] == nil {
			card.Extra["authorToken"] = s.AuthorToken
		}
		if p.manifest().HasCapability(plugin.CapInteract) {
			card.Extra["liked"] = s.Liked
			out.CanCollect, out.Collected = true, s.Collected
			out.CanFollow, out.Followed = s.AuthorID != "", s.Following
		}
	}
	if strings.EqualFold(det.Card.ContentKind, plugin.ContentKindGallery) || len(det.Images) > 0 {
		out.PostBody = p.galleryPostBody(det)
	}
	out.Card, out.Tags = card, tags
	return out, nil
}

// galleryPostBody is a photo note as the post reader (Web player.js, Android
// DynamicPostDialog) draws it: each picture an image block indexing Images,
// then the text, a paragraph per line.
func (p *pluginMode) galleryPostBody(det plugin.WorkDetail) *bili.PostBody {
	body := &bili.PostBody{Title: det.Card.Title, Blocks: []bili.PostBlock{}}
	for _, img := range det.Images {
		u := p.e.ImageURL(p.mode, strings.TrimSpace(img.URL))
		if u == "" {
			continue
		}
		block := bili.PostBlock{Kind: "image", ImageIndex: len(body.Images)}
		if img.Width > 0 && img.Height > 0 {
			block.Ratio = float32(img.Width) / float32(img.Height)
		}
		body.Images = append(body.Images, u)
		body.Blocks = append(body.Blocks, block)
	}
	for _, line := range strings.Split(adaptFirst(det.Description, det.Card.Description), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			body.Blocks = append(body.Blocks, bili.PostBlock{Kind: "paragraph", Runs: []bili.PostRun{{Text: line}}})
		}
	}
	return body
}

func pluginExtraString(extra map[string]any, key string) string {
	if extra == nil {
		return ""
	}
	v, ok := extra[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func pluginURLStreamType(streamURL string) string {
	u, err := url.Parse(strings.TrimSpace(streamURL))
	if err != nil {
		return ""
	}
	lp := strings.ToLower(u.Path)
	switch {
	case strings.HasSuffix(lp, ".m3u8"):
		return "hls"
	case strings.HasSuffix(lp, ".mpd"):
		return "dash"
	case strings.HasSuffix(lp, ".mp3"):
		return "mp3"
	case strings.HasSuffix(lp, ".aac"):
		return "aac"
	case strings.HasSuffix(lp, ".m4a"):
		return "m4a"
	case strings.HasSuffix(lp, ".flv"):
		return "flv"
	default:
		return ""
	}
}

func pluginStreamType(urlKind, streamURL string) string {
	switch strings.ToLower(strings.TrimSpace(urlKind)) {
	case "m3u8", "hls", "live_hls":
		return "hls"
	case "dash", "mpd":
		return "dash"
	case "mp3":
		return "mp3"
	case "aac":
		return "aac"
	case "m4a":
		return "m4a"
	case "flv":
		return "flv"
	case "mp4":
		if adaptStreamType(streamURL) == "hls" {
			return "hls"
		}
		return "mp4"
	case "live_audio", "audio_live", "audio", "ogg", "flac":
		if t := pluginURLStreamType(streamURL); t != "" {
			return t
		}
		return "progressive"
	case "live":
		if t := pluginURLStreamType(streamURL); t != "" {
			return t
		}
		return ""
	default:
		if t := pluginURLStreamType(streamURL); t != "" {
			return t
		}
		return adaptStreamType(streamURL)
	}
}

func pluginQualities(res plugin.ResolvedStream) []Quality {
	seen := map[string]bool{}
	var out []Quality
	for _, l := range res.Lines {
		id := strings.TrimSpace(l.ProviderID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, Quality{
			ID:     id,
			Label:  adaptFirst(l.Label, l.Quality, id),
			Active: id == res.ProviderID,
		})
	}
	if len(out) == 0 && res.ProviderID != "" {
		out = append(out, Quality{
			ID:     res.ProviderID,
			Label:  adaptFirst(res.Label, res.ProviderID),
			Active: true,
		})
	}
	return out
}

func (p *pluginMode) danmakuEndpoint(variantID, realEpID string, epIdx int) string {
	targetID := variantID
	if realEpID != "" {
		targetID = variantID + "|" + realEpID
	}
	return "/api/v1/danmaku?" + url.Values{
		"source": {string(p.mode)},
		"id":     {targetID},
		"ep":     {strconv.Itoa(epIdx)},
	}.Encode()
}

func (p *pluginMode) supportsDanmaku() bool {
	m := p.manifest()
	return len(m.Capabilities) == 0 || m.HasCapability(plugin.CapDanmaku)
}

func (p *pluginMode) resolveStream(ctx context.Context, token, preferredProvider string) (plugin.ResolvedStream, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return plugin.ResolvedStream{}, errBadRequest("缺少剧集播放凭证")
	}
	if preferredProvider == "direct" {
		res, err := p.inst.ResolvePlayable(ctx, token, "direct")
		if err == nil {
			if isPluginDirectLine(res.ProviderID, res.Lines) && res.StreamURL != "" {
				return res, nil
			}
			if dl, ok := pickPluginDirectLine(res.Lines); ok {
				res.StreamURL = dl.URL
				res.URLKind = adaptFirst(dl.URLKind, "m3u8")
				res.ProviderID = dl.ProviderID
				res.Label = dl.Label
				return res, nil
			}
			if res.StreamURL != "" {
				return res, nil
			}
		}
		if epRes, eerr := p.inst.ResolveEpisode(ctx, token); eerr == nil {
			if dl, ok := pickPluginDirectLine(epRes.Lines); ok {
				return plugin.ResolvedStream{
					StreamURL:        dl.URL,
					URLKind:          adaptFirst(dl.URLKind, "m3u8"),
					ProviderID:       dl.ProviderID,
					Label:            dl.Label,
					EpisodeID:        epRes.EpisodeID,
					EpisodeToken:     adaptFirst(epRes.EpisodeToken, token),
					DisplayName:      epRes.DisplayName,
					NextEpisodeToken: epRes.NextEpisodeToken,
					Lines:            epRes.Lines,
				}, nil
			}
		}
		if err != nil {
			return plugin.ResolvedStream{}, err
		}
	}
	res, err := p.inst.ResolvePlayable(ctx, token, preferredProvider)
	if err != nil {
		return plugin.ResolvedStream{}, err
	}
	if strings.TrimSpace(res.StreamURL) == "" {
		return plugin.ResolvedStream{}, ErrUpstream(errors.New("未返回可播放的视频地址"))
	}
	return res, nil
}

func (p *pluginMode) resolveAndOpenStream(ctx context.Context, scope *PlayScope, token, preferredProvider string) (plugin.ResolvedStream, string, error) {
	res, err := p.resolveStream(ctx, token, preferredProvider)
	if err != nil {
		return plugin.ResolvedStream{}, "", err
	}
	mc := p.inst.MediaClient()
	seekable := !res.IsLiveStream()
	streamURL, err := openPluginCoreStream(ctx, scope, res.StreamURL, res.Headers, mc, seekable)
	if err == nil || preferredProvider != "" || ctx.Err() != nil {
		return res, streamURL, err
	}

	triedURL := strings.TrimSpace(res.StreamURL)
	triedProvider := strings.TrimSpace(res.ProviderID)
	triedLabel := strings.TrimSpace(res.Label)
	maxAttempts := 3
	if !seekable {
		maxAttempts = 5
	}
	attempts := 0
	for _, ln := range res.Lines {
		if ctx.Err() != nil || attempts >= maxAttempts {
			break
		}
		if triedProvider != "" && strings.EqualFold(strings.TrimSpace(ln.ProviderID), triedProvider) && ln.ResolveRequired {
			if triedLabel == "" || strings.TrimSpace(ln.Label) == "" || strings.EqualFold(strings.TrimSpace(ln.Label), triedLabel) {
				continue
			}
		}
		cand := ln
		if ln.ResolveRequired {
			ticket := strings.TrimPrefix(strings.TrimSpace(ln.URL), "resolve://")
			if ticket == "" {
				continue
			}
			attempts++
			resolved, rerr := p.inst.ResolveLine(ctx, ticket)
			if rerr != nil || strings.TrimSpace(resolved.URL) == "" {
				continue
			}
			if resolved.ProviderID == "" {
				resolved.ProviderID = ln.ProviderID
			}
			if resolved.Label == "" {
				resolved.Label = ln.Label
			}
			cand = resolved
		} else {
			if strings.TrimSpace(cand.URL) == "" || strings.TrimSpace(cand.URL) == triedURL {
				continue
			}
			attempts++
		}
		candSeekable := seekable && !cand.IsLiveStream()
		su, serr := openPluginCoreStream(ctx, scope, cand.URL, res.Headers, mc, candSeekable)
		if serr == nil {
			res.StreamURL = cand.URL
			if cand.URLKind != "" {
				res.URLKind = cand.URLKind
			}
			if cand.IsLiveStream() {
				res.IsLive = true
			}
			if cand.ProviderID != "" {
				res.ProviderID = cand.ProviderID
			}
			if cand.Label != "" {
				res.Label = cand.Label
			}
			return res, su, nil
		}
	}
	return res, "", err
}

func isPluginDirectLine(providerID string, lines []plugin.LineOption) bool {
	if providerID == "direct" {
		return true
	}
	for _, l := range lines {
		if l.ProviderID == providerID && !l.ResolveRequired && l.URL != "" {
			return true
		}
	}
	return false
}

func pickPluginDirectLine(lines []plugin.LineOption) (plugin.LineOption, bool) {
	for _, l := range lines {
		if !l.ResolveRequired && strings.TrimSpace(l.URL) != "" {
			return l, true
		}
	}
	return plugin.LineOption{}, false
}

func (p *pluginMode) rememberPlay(variantID string, meta pluginPlayMeta) {
	if variantID == "" {
		return
	}
	p.mu.Lock()
	p.activePlays[variantID] = meta
	p.mu.Unlock()
}

// resumePosition is where the episode goes on from, by the newer of the plugin's own
// history and the shared one when either was last on this episode.
func (p *pluginMode) resumePosition(variantID, episodeID, token string, epIdx int) int {
	var pos, dur int
	var at time.Time
	wantNum := epIdx + 1

	if hStore := p.hist(); hStore != nil {
		if h, ok := hStore.Get(variantID); ok {
			sameEp := (episodeID != "" && h.EpisodeID == episodeID) ||
				(token != "" && h.EpisodeToken == token) ||
				(h.EpisodeNum == wantNum)
			if sameEp {
				pos, dur, at = int(h.PositionSec), int(h.DurationSec), h.UpdatedAt
			}
		}
	}
	if p.e != nil && p.e.hub != nil {
		if it, ok := p.e.hub.Get(hub.Source(p.mode), variantID); ok && !it.Live {
			sameEp := it.Episode == 0 || it.Episode == wantNum
			if sameEp && (at.IsZero() || it.WatchedAt.After(at)) {
				pos, dur = int(it.Progress.Seconds()), int(it.Duration.Seconds())
			}
		}
	}
	return resumeSec(pos, dur)
}

func (p *pluginMode) Play(ctx context.Context, scope *PlayScope, req PlayRequest) (PlaySession, error) {
	routeSpec := p.findRoute(req.RouteID)
	preferredProvider := adaptFirst(strings.TrimSpace(req.Quality), routeSpec.ProviderID)

	tokFromEp, epIDFromEp := decodePluginEpisodeID(req.EpisodeID)
	tokFromExtra := pluginExtraString(req.Extra, "token")
	epIDFromExtra := pluginExtraString(req.Extra, "episodeId")

	if tokFromEp == "" && req.EpisodeIndex == 0 && tokFromExtra != "" {
		if preferredProvider == "" {
			preferredProvider = pluginExtraString(req.Extra, "providerId")
		}
		res, streamURL, err := p.resolveAndOpenStream(ctx, scope, tokFromExtra, preferredProvider)
		if err != nil {
			return PlaySession{}, err
		}
		variantID := adaptFirst(req.ID, tokFromExtra)
		realEpID := adaptFirst(res.EpisodeID, epIDFromExtra)
		title := adaptFirst(pluginExtraString(req.Extra, "title"), res.DisplayName, variantID)
		epTitle := adaptFirst(res.DisplayName, pluginExtraString(req.Extra, "episodeTitle"), "第1集")
		rawCoverURL := pluginExtraString(req.Extra, "cover")

		isLive := res.IsLiveStream()
		p.rememberPlay(variantID, pluginPlayMeta{
			title:        title,
			posterURL:    rawCoverURL,
			contentKind:  "short_drama",
			episodeID:    realEpID,
			episodeToken: tokFromExtra,
			episodeNum:   1,
			episodeTitle: epTitle,
			providerID:   res.ProviderID,
			isLive:       isLive,
		})

		resumePos := 0
		if !isLive {
			resumePos = p.resumePosition(variantID, realEpID, tokFromExtra, 0)
		}
		sess := PlaySession{
			ID:                variantID,
			Title:             title,
			Subtitle:          epTitle,
			Cover:             p.e.ImageURL(p.mode, rawCoverURL),
			IsLive:            isLive,
			IsVertical:        true,
			AspectRatio:       9.0 / 16.0,
			StreamURL:         streamURL,
			StreamType:        pluginStreamType(res.URLKind, res.StreamURL),
			ResumePositionSec: resumePos,
			Qualities:         pluginQualities(res),
			Routes:            p.routeRefs(routeSpec.ID),
			Episodes:          []Episode{},
		}
		if realEpID != "" && p.supportsDanmaku() {
			sess.Danmaku = DanmakuInfo{
				Supported: true,
				Mode:      "vod",
				Endpoint:  p.danmakuEndpoint(variantID, realEpID, 0),
			}
		}
		return sess, nil
	}

	variantID := strings.TrimSpace(req.ID)
	if tokFromEp == "" && strings.Contains(variantID, "|") {
		tokFromEp, epIDFromEp = decodePluginEpisodeID(variantID)
	}

	bundle, bundleErr := p.loadBundle(ctx, variantID)
	if bundleErr != nil && tokFromEp == "" {
		return PlaySession{}, bundleErr
	}

	var (
		idx     = max(req.EpisodeIndex, 0)
		token   = tokFromEp
		epID    = epIDFromEp
		epTitle string
		eps     []Episode
	)
	if len(bundle.Episodes) > 0 {
		eps = pluginEpisodes(bundle.Episodes)
		if token != "" || epID != "" {
			if i := slices.IndexFunc(bundle.Episodes, func(e plugin.EpisodeItem) bool {
				return (token != "" && e.Token == token) || (epID != "" && e.ID == epID)
			}); i >= 0 {
				idx = i
			}
		}
		idx = min(max(idx, 0), len(bundle.Episodes)-1)
		chosen := bundle.Episodes[idx]
		token = adaptFirst(token, chosen.Token)
		epID = adaptFirst(epID, chosen.ID)
		epTitle = eps[idx].Title
	}
	if token == "" {
		return PlaySession{}, ErrUpstream(errors.New("未获取到剧集播放凭证"))
	}

	res, streamURL, err := p.resolveAndOpenStream(ctx, scope, token, preferredProvider)
	if err != nil {
		return PlaySession{}, err
	}

	card := bundle.Detail.Card
	realEpID := adaptFirst(res.EpisodeID, epID)
	title := adaptFirst(card.Title, res.DisplayName, variantID)
	subtitle := adaptFirst(epTitle, res.DisplayName)
	rawCoverURL := adaptFirst(card.PosterURL, card.BackdropURL)
	isVert := card.ContentKind == "short_drama" || p.manifest().IsVertical
	aspectRatio := 16.0 / 9.0
	if isVert {
		aspectRatio = 9.0 / 16.0
	}
	author := strings.Join(card.Directors, " / ")
	if author == "" && len(card.Actors) > 0 {
		author = strings.Join(card.Actors[:min(3, len(card.Actors))], " / ")
	}

	isLive := res.IsLiveStream()
	p.rememberPlay(variantID, pluginPlayMeta{
		title:        title,
		posterURL:    rawCoverURL,
		contentKind:  card.ContentKind,
		remarks:      card.Remarks,
		episodeID:    realEpID,
		episodeToken: token,
		episodeNum:   idx + 1,
		episodeTitle: subtitle,
		providerID:   res.ProviderID,
		isLive:       isLive,
	})

	resumePos := 0
	if !isLive {
		resumePos = p.resumePosition(variantID, realEpID, token, idx)
	}
	sess := PlaySession{
		ID:                  variantID,
		Title:               title,
		Subtitle:            subtitle,
		Author:              author,
		Cover:               p.e.ImageURL(p.mode, rawCoverURL),
		IsLive:              isLive,
		IsVertical:          isVert,
		AspectRatio:         aspectRatio,
		StreamURL:           streamURL,
		StreamType:          pluginStreamType(res.URLKind, res.StreamURL),
		ResumePositionSec:   resumePos,
		Qualities:           pluginQualities(res),
		Routes:              p.routeRefs(routeSpec.ID),
		Episodes:            eps,
		CurrentEpisodeIndex: idx,
	}
	if isLive {
		sess.Description = adaptFirst(bundle.Detail.Description, card.Description)
		sess.Subtitle = adaptFirst(card.Remarks, subtitle)
	}
	if s := bundle.Detail.Social; s != nil {
		sess.Author = adaptFirst(s.AuthorName, author)
		sess.AuthorID = s.AuthorID
		sess.AuthorAvatar = p.e.ImageURL(p.mode, s.AuthorAvatar)
		sess.Actions = p.noteActions(*s)
	}
	if realEpID != "" && p.supportsDanmaku() {
		sess.Danmaku = DanmakuInfo{
			Supported: true,
			Mode:      "vod",
			Endpoint:  p.danmakuEndpoint(variantID, realEpID, idx),
		}
	}
	if idx+1 < len(eps) {
		next := p.catalogCard(card)
		next.Episode = idx + 2
		next.Subtitle = eps[idx+1].Title
		sess.NextCard = &next
	}
	return sess, nil
}

func (p *pluginMode) Danmaku(ctx context.Context, id string, ep, seg int) ([]DanmakuItem, error) {
	if !p.supportsDanmaku() {
		return []DanmakuItem{}, nil
	}
	if seg < 0 || seg > int((1<<63-1)/adaptDanmakuSeg)-1 {
		return []DanmakuItem{}, nil
	}
	var realEpID string
	if _, eid, ok := strings.Cut(strings.TrimSpace(id), "|"); ok && strings.TrimSpace(eid) != "" {
		realEpID = strings.TrimSpace(eid)
	} else if eid, ok := strings.CutPrefix(strings.TrimSpace(id), "ep:"); ok && strings.TrimSpace(eid) != "" {
		realEpID = strings.TrimSpace(eid)
	} else {
		bundle, err := p.loadBundle(ctx, id)
		if err != nil {
			return nil, err
		}
		if ep < 0 || ep >= len(bundle.Episodes) {
			return nil, errBadRequest("没有这一集")
		}
		realEpID = bundle.Episodes[ep].ID
	}
	if realEpID == "" {
		return []DanmakuItem{}, nil
	}
	all, ok := p.danmaku.get(realEpID)
	if !ok {
		var err error
		if all, err = p.inst.Danmaku(ctx, realEpID); err != nil {
			if errors.Is(err, plugin.ErrUnsupported) {
				return []DanmakuItem{}, nil
			}
			return nil, err
		}
		p.danmaku.put(realEpID, all)
	}
	fromSec := (time.Duration(seg) * adaptDanmakuSeg).Seconds()
	toSec := (time.Duration(seg+1) * adaptDanmakuSeg).Seconds()
	out := []DanmakuItem{}
	for _, it := range all {
		text := strings.TrimSpace(it.Text)
		sec := it.TimeMs / 1000.0
		if text == "" || sec < fromSec || sec >= toSec {
			continue
		}
		mode := it.Mode
		if mode != 4 && mode != 5 {
			mode = 1
		}
		out = append(out, DanmakuItem{
			TimeSec: sec,
			Text:    text,
			Color:   adaptColor(it.Color),
			Mode:    mode,
			Size:    25,
		})
	}
	slices.SortStableFunc(out, func(a, b DanmakuItem) int {
		switch {
		case a.TimeSec < b.TimeSec:
			return -1
		case a.TimeSec > b.TimeSec:
			return 1
		default:
			return 0
		}
	})
	return out, nil
}

func (p *pluginMode) Search(ctx context.Context, q, cursor string) (SearchSection, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return SearchSection{Items: []MediaCard{}}, nil
	}
	page := max(1, adaptAtoi(cursor))
	pg, err := p.inst.BrowseCatalog(ctx, plugin.BrowseQuery{
		Query: q,
		Page:  page,
		Limit: pluginPageSize,
	})
	cards := p.catalogCards(pg.Cards)
	seen := make(map[string]bool, len(cards))
	for _, c := range cards {
		seen[c.ID] = true
	}

	if page == 1 && p.manifest().HasCapability(plugin.CapAISearch) && (len(cards) < 3 || utf8.RuneCountInString(q) >= 10) {
		aiCtx, cancel := context.WithTimeout(ctx, pluginAISearchTimeout)
		aiRes, aiErr := p.inst.AISearch(aiCtx, q, nil)
		cancel()
		if aiErr == nil {
			snippet := pluginAnswerSnippet(aiRes.Answer, 48)
			for _, ac := range aiRes.Cards {
				if ac.ID == "" || seen[ac.ID] {
					continue
				}
				seen[ac.ID] = true
				mc := p.catalogCard(ac)
				mc.Badge = "AI找片"
				if snippet != "" {
					if mc.Subtitle == "" {
						mc.Subtitle = snippet
					} else {
						mc.Subtitle = mc.Subtitle + " · " + snippet
					}
				}
				cards = append(cards, mc)
			}
		}
	}

	if err != nil && len(cards) == 0 {
		return SearchSection{}, err
	}
	var nextCursor string
	if pg.HasMore {
		nextCursor = strconv.Itoa(page + 1)
	}
	return SearchSection{
		Items:      adaptCards(cards),
		NextCursor: nextCursor,
	}, nil
}

func (p *pluginMode) aiSearch(ctx context.Context, prompt string) (string, []MediaCard, error) {
	res, err := p.inst.AISearch(ctx, prompt, nil)
	if err != nil {
		return "", nil, err
	}
	return res.Answer, adaptCards(p.catalogCards(res.Cards)), nil
}

func pluginAnswerSnippet(answer string, maxRunes int) string {
	flat := strings.Join(strings.Fields(strings.TrimSpace(answer)), " ")
	if flat == "" || maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(flat) <= maxRunes {
		return flat
	}
	runes := []rune(flat)
	return string(runes[:maxRunes]) + "…"
}

func (p *pluginMode) Suggest(ctx context.Context, q string) ([]string, error) {
	items, err := p.inst.Suggest(ctx, strings.TrimSpace(q))
	if err != nil {
		if errors.Is(err, plugin.ErrUnsupported) {
			return nil, nil
		}
		return nil, err
	}
	return pluginSuggestionLabels(items), nil
}

func (p *pluginMode) Hot(ctx context.Context) ([]string, error) {
	items, err := p.inst.Suggest(ctx, "")
	if err != nil {
		if errors.Is(err, plugin.ErrUnsupported) {
			return nil, nil
		}
		return nil, err
	}
	return pluginSuggestionLabels(items), nil
}

func pluginSuggestionLabels(items []plugin.Suggestion) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		label := strings.TrimSpace(it.Label)
		if label != "" && !slices.Contains(out, label) {
			out = append(out, label)
		}
	}
	return out
}

func (p *pluginMode) Report(_ context.Context, r ProgressReport) error {
	hStore := p.hist()
	if hStore == nil {
		return nil
	}
	variantID := adaptFirst(r.ID, r.Card.ID)
	if variantID == "" || r.PositionSec < 0 {
		return nil
	}
	epNum := max(r.EpisodeIndex+1, 1)

	p.mu.Lock()
	meta := p.activePlays[variantID]
	p.mu.Unlock()

	prev, _ := hStore.Get(variantID)
	var epID, epToken, epTitle, providerID string
	if meta.episodeNum == epNum {
		epID = meta.episodeID
		epToken = meta.episodeToken
		epTitle = meta.episodeTitle
		providerID = meta.providerID
	}
	if (epID == "" || epToken == "") && p.bundles != nil {
		if b, ok := p.bundles.get(variantID); ok && r.EpisodeIndex >= 0 && r.EpisodeIndex < len(b.Episodes) {
			ep := b.Episodes[r.EpisodeIndex]
			epID = adaptFirst(epID, ep.ID)
			epToken = adaptFirst(epToken, ep.Token)
			epTitle = adaptFirst(epTitle, ep.Title)
		}
	}
	if prev.EpisodeNum == epNum {
		epID = adaptFirst(epID, prev.EpisodeID)
		epToken = adaptFirst(epToken, prev.EpisodeToken)
		epTitle = adaptFirst(epTitle, prev.EpisodeTitle)
	}
	providerID = adaptFirst(providerID, meta.providerID, prev.ProviderID)

	posSec := float64(r.PositionSec)
	durSec := float64(r.DurationSec)
	if meta.isLive {
		posSec = 0
		durSec = 0
	}
	hStore.Put(plugin.HistoryEntry{
		VariantID:    variantID,
		Title:        adaptFirst(r.Card.Title, meta.title, prev.Title, variantID),
		PosterURL:    adaptFirst(rawCover(r.Card.Cover), meta.posterURL, prev.PosterURL),
		ContentKind:  adaptFirst(meta.contentKind, prev.ContentKind),
		Remarks:      adaptFirst(r.Card.Badge, meta.remarks, prev.Remarks),
		EpisodeID:    epID,
		EpisodeToken: epToken,
		EpisodeNum:   epNum,
		EpisodeTitle: epTitle,
		ProviderID:   providerID,
		PositionSec:  posSec,
		DurationSec:  durSec,
		UpdatedAt:    time.Now().UTC(),
	})
	return hStore.Flush()
}

func (p *pluginMode) Recent(context.Context) ([]hub.Item, error) {
	hStore := p.hist()
	if hStore == nil {
		return nil, nil
	}
	entries := hStore.List()
	out := make([]hub.Item, 0, len(entries))
	for _, e := range entries {
		if e.VariantID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:    hub.Source(p.mode),
			ID:        e.VariantID,
			Episode:   max(e.EpisodeNum, 1),
			Title:     e.Title,
			Cover:     e.PosterURL,
			Duration:  time.Duration(e.DurationSec * float64(time.Second)),
			Progress:  time.Duration(e.PositionSec * float64(time.Second)),
			WatchedAt: e.UpdatedAt,
		})
	}
	return out, nil
}

func (p *pluginMode) Auth(ctx context.Context) AuthState {
	actx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	st, err := p.inst.AuthStatus(actx)
	signedIn := err == nil && st.SignedIn
	account := ""
	if signedIn {
		account = adaptFirst(st.Nickname, st.UserID)
	}
	m := p.manifest()
	canImport := len(m.Capabilities) == 0 || m.HasCapability(plugin.CapCookieAuth)
	canQR := m.HasCapability(plugin.CapQRLogin)
	if _, ok := p.inst.(plugin.QRAuthenticator); !ok {
		canQR = false
	}
	return AuthState{
		SignedIn:  signedIn,
		Account:   account,
		CanQR:     canQR,
		CanImport: canImport,
	}
}

func (p *pluginMode) QRStart(ctx context.Context) (QRStart, error) {
	qa, ok := p.inst.(plugin.QRAuthenticator)
	if !ok || !p.manifest().HasCapability(plugin.CapQRLogin) {
		return QRStart{}, ErrUnsupported(p.label() + "不支持直接扫码登录，请用手机扫码助手导入 Cookie，或在左侧「桌面伴侣」一键同步电脑登录")
	}
	s, err := qa.QRSessionStart(ctx)
	if err != nil {
		return QRStart{}, err
	}
	return QRStart{
		SessionID:       s.SessionID,
		QRURL:           s.QRURL,
		ExpiresInSec:    s.ExpiresInSec,
		PollIntervalSec: s.PollIntervalSec,
		Hint:            adaptFirst(s.Hint, "打开"+p.label()+" App 扫码登录"),
	}, nil
}

func (p *pluginMode) QRPoll(ctx context.Context, sessionID string) (QRPoll, error) {
	qa, ok := p.inst.(plugin.QRAuthenticator)
	if !ok || !p.manifest().HasCapability(plugin.CapQRLogin) {
		return QRPoll{}, ErrUnsupported(p.label() + "不支持扫码登录")
	}
	r, err := qa.QRSessionPoll(ctx, sessionID)
	if err != nil {
		return QRPoll{}, err
	}
	switch strings.ToLower(strings.TrimSpace(r.Status)) {
	case QRConfirmed:
		return QRPoll{Status: QRConfirmed, Account: r.Account, Message: r.Message}, nil
	case QRScanned:
		return QRPoll{Status: QRScanned, Message: adaptFirst(r.Message, "已扫码，请在手机上确认")}, nil
	case QRExpired:
		return QRPoll{Status: QRExpired, Message: adaptFirst(r.Message, "二维码已过期，请刷新")}, nil
	case QRFailed:
		return QRPoll{Status: QRFailed, Message: adaptFirst(r.Message, "扫码登录失败")}, nil
	default:
		return QRPoll{Status: QRWaiting, Message: adaptFirst(r.Message, "等待扫码…")}, nil
	}
}

func (p *pluginMode) ImportAuth(ctx context.Context, raw []byte) (AuthState, error) {
	if m := p.manifest(); len(m.Capabilities) > 0 && !m.HasCapability(plugin.CapCookieAuth) {
		return AuthState{}, ErrUnsupported(p.label() + "不支持导入 Cookie 登录")
	}
	cookieStr, err := extractPluginCookie(raw)
	if err != nil {
		return AuthState{}, errBadRequest(err.Error())
	}
	if err := p.inst.ImportCookie(cookieStr); err != nil {
		if errors.Is(err, plugin.ErrUnsupported) {
			return AuthState{}, ErrUnsupported(p.label() + "不支持导入 Cookie 登录")
		}
		return AuthState{}, errBadRequest("导入" + p.label() + " Cookie 失败：" + err.Error())
	}
	p.Trim()
	return p.Auth(ctx), nil
}

func extractPluginCookie(raw []byte) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "", errors.New("缺少 Cookie 内容")
	}
	var asStr string
	if json.Unmarshal([]byte(trimmed), &asStr) == nil {
		trimmed = strings.TrimSpace(asStr)
	}
	type cookieKV struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if strings.HasPrefix(trimmed, "[") {
		var arr []cookieKV
		if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
			return "", errors.New("Cookie JSON 数组格式无效")
		}
		var pairs []string
		for _, c := range arr {
			k, v := strings.TrimSpace(c.Name), strings.TrimSpace(c.Value)
			if k != "" && v != "" {
				pairs = append(pairs, k+"="+v)
			}
		}
		if len(pairs) == 0 {
			return "", errors.New("Cookie 数组里没有有效的键值")
		}
		return strings.Join(pairs, "; "), nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj struct {
			Cookie  string     `json:"cookie"`
			Cookies []cookieKV `json:"cookies"`
		}
		if json.Unmarshal([]byte(trimmed), &obj) == nil {
			if c := strings.TrimSpace(obj.Cookie); c != "" {
				return c, nil
			}
			if len(obj.Cookies) > 0 {
				var pairs []string
				for _, c := range obj.Cookies {
					k, v := strings.TrimSpace(c.Name), strings.TrimSpace(c.Value)
					if k != "" && v != "" {
						pairs = append(pairs, k+"="+v)
					}
				}
				if len(pairs) > 0 {
					return strings.Join(pairs, "; "), nil
				}
			}
		}
		var flat map[string]string
		if json.Unmarshal([]byte(trimmed), &flat) == nil && len(flat) > 0 {
			var pairs []string
			for k, v := range flat {
				k, v = strings.TrimSpace(k), strings.TrimSpace(v)
				if k != "" && v != "" {
					pairs = append(pairs, k+"="+v)
				}
			}
			if len(pairs) > 0 {
				return strings.Join(pairs, "; "), nil
			}
		}
		return "", errors.New("Cookie JSON 对象里缺少 cookie 字段")
	}
	return trimmed, nil
}

func (p *pluginMode) Logout(ctx context.Context) error {
	p.Trim()
	return p.inst.Logout(ctx)
}

// modeIcon serves GET /api/v1/modes/{mode}/icon.
func (c *Core) modeIcon(w http.ResponseWriter, r *http.Request) {
	pm, ok := c.pluginManifest(Mode(strings.TrimSpace(r.PathValue("mode"))))
	if !ok {
		writeError(w, errNotFound("图标不存在"))
		return
	}
	switch {
	case len(pm.PNGBytes) > 0:
		writeImage(w, "image/png", pm.PNGBytes)
	case len(pm.IconBytes) > 0:
		writeImage(w, "image/svg+xml", pm.IconBytes)
	default:
		writeError(w, errNotFound("图标不存在"))
	}
}

// modeAISearch serves POST /api/v1/modes/{mode}/ai_search.
func (c *Core) modeAISearch(r *http.Request) (any, error) {
	m, a, err := c.pathMode(r)
	if err != nil {
		return nil, err
	}
	pm, ok := a.(*pluginMode)
	if !ok || !pm.manifest().HasCapability(plugin.CapAISearch) {
		return nil, ErrUnsupported(c.modeMetaOf(m).Label + "不支持 AI 智能找片")
	}
	var body struct {
		Prompt string `json:"prompt"`
		Query  string `json:"query"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	prompt := adaptFirst(strings.TrimSpace(body.Prompt), strings.TrimSpace(body.Query))
	if prompt == "" {
		return nil, errBadRequest("缺少 prompt")
	}
	answer, items, err := pm.aiSearch(r.Context(), prompt)
	if err != nil {
		return nil, err
	}
	return map[string]any{"answer": answer, "items": items}, nil
}

// listPlugins serves GET /api/v1/plugins.
func (c *Core) listPlugins(*http.Request) (any, error) {
	c.syncPluginModes()
	var list []PluginInfo
	if c.plugins != nil {
		for _, m := range c.plugins.ContentManifests() {
			list = append(list, toPluginInfo(m))
		}
	}
	if list == nil {
		list = []PluginInfo{}
	}
	return map[string]any{"plugins": list}, nil
}

// installPlugin serves POST /api/v1/plugins.
func (c *Core) installPlugin(r *http.Request) (any, error) {
	if c.plugins == nil {
		return nil, ErrUnsupported("插件注册表未启用")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		return nil, errBadRequest("请求没有传完：" + err.Error())
	}
	bundle, err := decodePluginBundle(raw)
	if err != nil {
		return nil, errBadRequest(err.Error())
	}
	info, err := c.installBundle(bundle)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "plugin": info}, nil
}

func (c *Core) installBundle(bundle plugin.Bundle) (PluginInfo, error) {
	c.profileMu.Lock()
	defer c.profileMu.Unlock()
	m, err := c.plugins.Install(bundle)
	if err != nil {
		return PluginInfo{}, errBadRequest(err.Error())
	}
	c.syncPluginModes()
	c.env.settings.updateAllModes(c.allModes())
	return toPluginInfo(m), nil
}

// removePlugin serves DELETE /api/v1/plugins/{id}.
func (c *Core) removePlugin(r *http.Request) (any, error) {
	if c.plugins == nil {
		return nil, ErrUnsupported("插件注册表未启用")
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		return nil, errBadRequest("缺少插件 id")
	}
	c.profileMu.Lock()
	defer c.profileMu.Unlock()
	if _, ok := c.plugins.Manifest(id); !ok {
		return nil, errNotFound("未知插件：" + id)
	}
	if l := c.lazyModeOf(Mode(id)); l != nil {
		l.reset()
	}
	if err := c.plugins.Uninstall(id); err != nil {
		return nil, errBadRequest(err.Error())
	}
	c.syncPluginModes()
	c.env.settings.updateAllModes(c.allModes())
	return map[string]bool{"ok": true}, nil
}

// verifyPlugin serves POST /api/v1/plugins/{id}/verify.
func (c *Core) verifyPlugin(r *http.Request) (any, error) {
	if c.plugins == nil {
		return nil, ErrUnsupported("插件注册表未启用")
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		return nil, errBadRequest("缺少插件 id")
	}
	probeNetwork := r.URL.Query().Get("probeNetwork") == "true"
	var body struct {
		ProbeNetwork *bool `json:"probeNetwork"`
	}
	if raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096)); len(bytesTrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, errBadRequest("请求格式不对：" + err.Error())
		}
		if body.ProbeNetwork != nil {
			probeNetwork = *body.ProbeNetwork
		}
	}
	inst, err := c.plugins.Open(id)
	if err != nil {
		return nil, errNotFound("未知插件：" + id)
	}
	return plugin.Verify(r.Context(), inst, probeNetwork), nil
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func decodePluginBundle(raw []byte) (plugin.Bundle, error) {
	var b plugin.Bundle
	if err := json.Unmarshal(raw, &b); err == nil && len(bytesTrimSpace(b.ManifestJSON)) > 0 && json.Valid(b.ManifestJSON) {
		return b, nil
	}
	var flex struct {
		ID           string                     `json:"id"`
		ManifestJSON json.RawMessage            `json:"manifestJson"`
		Manifest     json.RawMessage            `json:"manifest"`
		Files        map[string]json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(raw, &flex); err != nil {
		return plugin.Bundle{}, fmt.Errorf("插件包 JSON 格式无效：%w", err)
	}
	mraw := bytesTrimSpace(flex.ManifestJSON)
	if len(mraw) == 0 {
		mraw = bytesTrimSpace(flex.Manifest)
	}
	if len(mraw) == 0 {
		return plugin.Bundle{}, errors.New("缺少 manifestJson")
	}
	var manifestBytes []byte
	if mraw[0] == '{' {
		manifestBytes = mraw
	} else {
		var s string
		if err := json.Unmarshal(mraw, &s); err != nil {
			return plugin.Bundle{}, errors.New("manifestJson 格式无效")
		}
		trimmed := strings.TrimSpace(s)
		if strings.HasPrefix(trimmed, "{") {
			manifestBytes = []byte(trimmed)
		} else if dec, err := base64.StdEncoding.DecodeString(trimmed); err == nil && json.Valid(dec) {
			manifestBytes = dec
		} else {
			return plugin.Bundle{}, errors.New("manifestJson 不是合法的 JSON")
		}
	}
	files := make(map[string][]byte, len(flex.Files))
	for name, val := range flex.Files {
		var b64 []byte
		if json.Unmarshal(val, &b64) == nil {
			files[name] = b64
			continue
		}
		var s string
		if err := json.Unmarshal(val, &s); err != nil {
			return plugin.Bundle{}, fmt.Errorf("文件 %q 内容格式无效", name)
		}
		files[name] = []byte(s)
	}
	return plugin.Bundle{
		ID:           strings.TrimSpace(flex.ID),
		ManifestJSON: manifestBytes,
		Files:        files,
	}, nil
}

// --- reader capability (manifest "reader") ---

// chapterReader exposes the instance when it implements plugin.ChapterReader.
func (p *pluginMode) chapterReader() (plugin.ChapterReader, error) {
	r, ok := p.inst.(plugin.ChapterReader)
	if !ok {
		return nil, ErrUnsupported("该插件不支持章节阅读")
	}
	return r, nil
}

// Chapter reads one text chapter through the plugin's readChapter hook.
func (p *pluginMode) Chapter(ctx context.Context, bookID, itemID string) (ReadChapter, error) {
	r, err := p.chapterReader()
	if err != nil {
		return ReadChapter{}, err
	}
	cc, err := r.ReadChapter(ctx, bookID, itemID)
	if err != nil {
		return ReadChapter{}, err
	}
	// The clients here draw no pictures: a picture inside the text (U+FFFC,
	// a rare character set as an image) would show as a box.
	paras := make([]string, len(cc.Paragraphs))
	for i, s := range cc.Paragraphs {
		paras[i] = strings.ReplaceAll(s, "\uFFFC", "")
	}
	return ReadChapter{
		BookID: cc.BookID, ItemID: cc.ItemID, Title: cc.Title,
		Paragraphs: paras, Locked: cc.Locked, Notice: cc.Notice,
		Index: cc.Index, Total: cc.Total, PrevID: cc.PrevID, NextID: cc.NextID,
		Paragraph: cc.Paragraph,
	}, nil
}

// SaveProgress uploads the reading position through the plugin hook.
func (p *pluginMode) SaveProgress(ctx context.Context, rp ReadProgress) error {
	r, err := p.chapterReader()
	if err != nil {
		return err
	}
	return r.SaveChapterProgress(ctx, plugin.ChapterProgress{
		BookID: rp.BookID, ItemID: rp.ItemID, Paragraph: rp.Paragraph, Offset: rp.Offset,
	})
}

// --- social capabilities (manifest "comments", "comment_post", emojis hook) ---

// pluginUnsupported answers a hook the plugin does not export (a script
// runtime implements every optional interface) as unsupported, not as an
// upstream failure.
func pluginUnsupported(err error, msg string) error {
	if errors.Is(err, plugin.ErrUnsupported) {
		return ErrUnsupported(msg)
	}
	return err
}

func (p *pluginMode) commenter() (plugin.Commenter, error) {
	cm, ok := p.inst.(plugin.Commenter)
	if !ok || !p.manifest().HasCapability(plugin.CapComments) {
		return nil, ErrUnsupported(p.label() + "没有评论")
	}
	return cm, nil
}

func (p *pluginMode) commentPoster() (plugin.CommentPoster, bool) {
	cp, ok := p.inst.(plugin.CommentPoster)
	return cp, ok && p.manifest().HasCapability(plugin.CapCommentPost)
}

func (p *pluginMode) proxyImages(raw []string) []string {
	var out []string
	for _, u := range raw {
		if proxied := p.e.ImageURL(p.mode, strings.TrimSpace(u)); proxied != "" {
			out = append(out, proxied)
		}
	}
	return out
}

func (p *pluginMode) comment(c plugin.CommentItem) Comment {
	out := Comment{
		ID: c.ID, Author: c.Author, Avatar: p.e.ImageURL(p.mode, c.Avatar), Text: c.Text,
		TimeText: c.TimeText, Location: c.Location, LikeCount: c.LikeCount, Liked: c.Liked,
		ReplyCount: c.ReplyCount, Pinned: c.Pinned, IsAuthor: c.IsAuthor, Images: p.proxyImages(c.Images),
	}
	for _, r := range c.Replies {
		out.Replies = append(out.Replies, CommentReply{
			ID: r.ID, Author: r.Author, Avatar: p.e.ImageURL(p.mode, r.Avatar), ReplyTo: r.ReplyTo,
			Text: r.Text, TimeText: r.TimeText, Location: r.Location, LikeCount: r.LikeCount,
			Liked: r.Liked, Images: p.proxyImages(r.Images),
		})
	}
	return out
}

func (p *pluginMode) Comments(ctx context.Context, id, cursor string) (CommentPage, error) {
	cm, err := p.commenter()
	if err != nil {
		return CommentPage{}, err
	}
	page, err := cm.Comments(ctx, id, cursor, "", "")
	if err != nil {
		return CommentPage{}, pluginUnsupported(err, p.label()+"没有评论")
	}
	_, canPost := p.commentPoster()
	out := CommentPage{
		Items: make([]Comment, 0, len(page.Comments)), NextCursor: page.Cursor,
		HasMore: page.HasMore && page.Cursor != "", CanPost: canPost,
	}
	for _, c := range page.Comments {
		out.Items = append(out.Items, p.comment(c))
	}
	return out, nil
}

// CommentReplies pages the replies under root comment replyID; the cursor is
// the plugin's reply cursor.
func (p *pluginMode) CommentReplies(ctx context.Context, id, replyID, cursor string) (CommentPage, error) {
	cm, err := p.commenter()
	if err != nil {
		return CommentPage{}, err
	}
	page, err := cm.Comments(ctx, id, "", replyID, cursor)
	if err != nil {
		return CommentPage{}, pluginUnsupported(err, p.label()+"没有评论")
	}
	_, canPost := p.commentPoster()
	out := CommentPage{
		Items: make([]Comment, 0, len(page.Replies)), NextCursor: page.ReplyCursor,
		HasMore: page.ReplyHasMore && page.ReplyCursor != "", CanPost: canPost,
	}
	for _, r := range page.Replies {
		c := p.comment(r.CommentItem)
		c.ReplyTo = r.ReplyTo
		out.Items = append(out.Items, c)
	}
	return out, nil
}

// PostComment comments on work req.ID; a reply targets ReplyToReplyID, or the
// thread's root ReplyID when it answers the root itself.
func (p *pluginMode) PostComment(ctx context.Context, req CommentPostRequest) (Comment, error) {
	msg := p.label() + "暂不支持发表评论"
	cp, ok := p.commentPoster()
	if !ok {
		return Comment{}, ErrUnsupported(msg)
	}
	c, err := cp.PostComment(ctx, plugin.CommentPostInput{
		WorkID: req.ID, Text: req.Text, TargetCommentID: adaptFirst(req.ReplyToReplyID, req.ReplyID),
	})
	if err != nil {
		return Comment{}, pluginUnsupported(err, msg)
	}
	return p.comment(c), nil
}

// Emotes is the site's emoji names as one panel tab, in name order.
func (p *pluginMode) Emotes(ctx context.Context) ([]EmotePackage, error) {
	msg := p.label() + "没有表情面板"
	em, ok := p.inst.(plugin.Emojier)
	if !ok {
		return nil, ErrUnsupported(msg)
	}
	pics, err := em.Emojis(ctx)
	if err != nil {
		return nil, pluginUnsupported(err, msg)
	}
	if len(pics) == 0 {
		return []EmotePackage{}, nil
	}
	pkg := EmotePackage{ID: string(p.mode), Title: p.label(), Emotes: make([]Emote, 0, len(pics))}
	for _, name := range slices.Sorted(maps.Keys(pics)) {
		pkg.Emotes = append(pkg.Emotes, Emote{Text: name, URL: p.e.ImageURL(p.mode, pics[name])})
	}
	return []EmotePackage{pkg}, nil
}

// noteActions is a social note's like / collect / follow bar.
func (p *pluginMode) noteActions(s plugin.NoteSocial) PlayActions {
	can := p.manifest().HasCapability(plugin.CapInteract)
	return PlayActions{
		CanLike: can, Liked: s.Liked, LikeCount: s.Likes,
		CanCollect: can, Collected: s.Collected, FavoriteCount: s.Collects,
		CanFollow: can && s.AuthorID != "", Followed: s.Following,
		ShareCount: s.Shares, CommentCount: s.Comments,
	}
}

// Interact likes or collects a work, or follows its author: from a work page
// the plugin finds the author of work in.ID, from a creator page (id "",
// author:<id> or user:<id>) it is given user:<id>.
func (p *pluginMode) Interact(ctx context.Context, in Interaction) (PlayActions, error) {
	msg := p.label() + "不支持互动"
	ia, ok := p.inst.(plugin.Interactor)
	if !ok || !p.manifest().HasCapability(plugin.CapInteract) {
		return PlayActions{}, ErrUnsupported(msg)
	}
	switch in.Action {
	case plugin.InteractLike, plugin.InteractCollect, plugin.InteractFollow:
	default:
		return PlayActions{}, ErrUnsupported(p.label() + "不支持这个操作：" + in.Action)
	}
	id := strings.TrimSpace(in.ID)
	if in.Action == plugin.InteractFollow && (id == "" || strings.HasPrefix(id, "author:") || strings.HasPrefix(id, "user:")) {
		uid := strings.TrimSpace(in.AuthorID)
		if uid == "" {
			_, rest, _ := strings.Cut(id, ":")
			uid, _, _ = strings.Cut(rest, ":")
		}
		if uid == "" {
			return PlayActions{}, errBadRequest("缺少作者 ID")
		}
		if err := ia.Interact(ctx, plugin.UserList(plugin.NoteUser{ID: uid}), in.Action, in.On); err != nil {
			return PlayActions{}, pluginUnsupported(err, msg)
		}
		return PlayActions{CanFollow: true, Followed: in.On}, nil
	}
	if id == "" {
		return PlayActions{}, errBadRequest("缺少 id")
	}
	if err := ia.Interact(ctx, id, in.Action, in.On); err != nil {
		return PlayActions{}, pluginUnsupported(err, msg)
	}
	return p.noteActions(p.noteSocialAfter(ctx, id, in)), nil
}

// noteSocialAfter is work id's social state once in took: the plugin's fresh
// detail (it drops its own cache on interact), else the cached one, with in
// applied over a site that has not caught up yet. A cached bundle keeps it.
func (p *pluginMode) noteSocialAfter(ctx context.Context, id string, in Interaction) plugin.NoteSocial {
	var s plugin.NoteSocial
	b, cached := p.bundles.get(id)
	if cached && b.Detail.Social != nil {
		s = *b.Detail.Social
	}
	if det, err := p.inst.Detail(ctx, id); err == nil && det.Social != nil {
		s = *det.Social
	}
	s.AuthorID = adaptFirst(s.AuthorID, in.AuthorID)
	switch in.Action {
	case plugin.InteractLike:
		s.Likes, s.Liked = recount(s.Likes, s.Liked, in.On), in.On
	case plugin.InteractCollect:
		s.Collects, s.Collected = recount(s.Collects, s.Collected, in.On), in.On
	case plugin.InteractFollow:
		s.Following = in.On
	}
	if cached {
		b.Detail.Social = &s
		p.bundles.put(id, b)
	}
	return s
}

// recount is count after its flag goes from was to on.
func recount(count int64, was, on bool) int64 {
	switch {
	case on && !was:
		return count + 1
	case was && !on && count > 0:
		return count - 1
	}
	return count
}

// authorFeed is a creator's page (author:<id>, or author:<id>:<token> with
// the site's token, also taken from filter token): their works through the
// plugin's UserList, headed on the first page by their profile.
func (p *pluginMode) authorFeed(ctx context.Context, rawID string, q FeedQuery) (FeedPage, error) {
	authorID, token, _ := strings.Cut(strings.TrimSpace(rawID), ":")
	if authorID = strings.TrimSpace(authorID); authorID == "" {
		return FeedPage{}, errBadRequest("缺少作者 ID")
	}
	token = adaptFirst(q.Filter.Get("token"), token)
	page := max(1, adaptAtoi(q.Cursor))
	var (
		prof    plugin.UserProfile
		profErr error
		wg      sync.WaitGroup
	)
	if pr, ok := p.inst.(plugin.Profiler); ok && page == 1 {
		wg.Add(1)
		go func() { defer wg.Done(); prof, profErr = pr.UserProfile(ctx, authorID) }()
	}
	pg, err := p.inst.BrowseCatalog(ctx, plugin.BrowseQuery{
		Page: page, Limit: pluginPageSize,
		Filters: map[string]string{"list": plugin.UserList(plugin.NoteUser{ID: authorID, Token: token})},
	})
	wg.Wait()
	out := FeedPage{Items: p.catalogCards(pg.Cards)}
	if pg.HasMore {
		out.NextCursor, out.HasMore = strconv.Itoa(page+1), true
	}
	if page > 1 {
		return out, err
	}
	canFollow := p.manifest().HasCapability(plugin.CapInteract)
	switch {
	case profErr == nil && prof.Name != "":
		sub := adaptFirst(prof.Desc, joinNonEmpty(" · ", biliCount(prof.Fans, "粉丝"), prof.Location))
		out.Hero = authorHero(p.e, p.mode, authorID, prof.Name, prof.Avatar, sub,
			creatorExtra(prof.Following, canFollow, prof.Desc, prof.Fans, prof.Liked, 0))
	case err == nil && len(pg.Cards) > 0:
		c := pg.Cards[0]
		out.Hero = authorHero(p.e, p.mode, authorID, adaptFirst(c.Actors...), c.AvatarURL, "",
			creatorExtra(false, canFollow, "", 0, 0, 0))
	case err == nil && !errors.Is(profErr, plugin.ErrUnsupported):
		err = profErr
	}
	if err != nil && out.Hero == nil {
		return FeedPage{}, err
	}
	return out, nil
}
