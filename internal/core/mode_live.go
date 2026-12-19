package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hub"
	"douyin/internal/live"
	"douyin/internal/live/livehub"
	"douyin/internal/media"
	"douyin/internal/netproxy"
)

func init() { constructors[ModeLive] = newLiveMode }

// newLiveHTTPClient builds ModeLive's HTTP client: through resolver's
// overseas proxy for the overseas platforms (live.Overseas), and with a nil
// resolver, which takes only the system proxy, for the domestic ones and link
// resolution. Tests swap in a mock transport.
var newLiveHTTPClient = func(resolver *netproxy.Resolver) *http.Client {
	tr := netproxy.NewTransport(resolver.Proxy)
	tr.TLSClientConfig = &tls.Config{CipherSuites: live.LegacyCipherSuites()}
	return &http.Client{
		Timeout:   12 * time.Second,
		Transport: tr,
	}
}

// newLiveStreamClient returns an optional timeout-free HTTP client for
// PlayScope.Stream; nil uses internal/media's default streaming transport.
var newLiveStreamClient = func(m *liveMode, p live.Platform) *http.Client {
	if p == live.PlatformBili && m.bili != nil {
		return m.bili.MediaClient()
	}
	if live.Overseas(p) {
		return m.overseasMedia
	}
	return nil
}

const (
	liveChLive    = "live"
	liveChAll     = "all"
	liveChHuya    = "huya"
	liveChDouyu   = "douyu"
	liveChBili    = "bilibili"
	liveChDouyin  = "douyin"
	liveChRecBili = "rec_bili"
	liveChRecDY   = "rec_dy"
	liveGroupPref = "group:"

	liveH264RouteID     = "h264-fallback"
	liveH264RoutePrefix = "h264:"
	douyinSignPageURL   = "https://live.douyin.com/robots.txt"
)

type liveMode struct {
	base
	e     *env
	proxy netproxy.Resolver // the overseas proxy (SetProxy)
	// overseasMedia streams the overseas platforms' media through proxy.
	overseasMedia *http.Client
	hub           *livehub.Hub
	bili          bili.Service
	dy            *dy.Client
	dyPages       *cursorPages[dy.Video]
}

func newLiveMode(e *env) (adapter, error) {
	m := &liveMode{
		e:       e,
		dyPages: newCursorPages[dy.Video](),
	}
	if e.settings != nil {
		_ = m.proxy.Set(e.settings.Get().ProxyURL)
	}
	m.overseasMedia = &http.Client{Transport: netproxy.NewTransport(m.proxy.Proxy)}

	var biliSvc bili.Service
	if a, err := e.peerMode(ModeBili); err == nil {
		if bm, ok := a.(*biliMode); ok {
			biliSvc = bm.service()
		}
	}
	if biliSvc == nil {
		biliSvc = newBiliService(bili.Config{ProfileDir: e.profileDir, Direct: true})
	}

	var dyCli *dy.Client
	if a, err := e.peerMode(ModeDouyin); err == nil {
		if dm, ok := a.(*dyMode); ok {
			dyCli = dm.c
		}
	}
	if dyCli == nil {
		if c, err := dy.New(); err == nil {
			c.SetWeb(e.Web("douyin"))
			dyCli = c
		}
	}

	m.bili = biliSvc
	m.dy = dyCli

	followsPath := ""
	if e.profileDir != "" {
		followsPath = filepath.Join(e.profileDir, "live-follows.json")
	}
	lh, err := livehub.New(livehub.Config{
		HTTPClient:         newLiveHTTPClient(nil),
		OverseasHTTPClient: newLiveHTTPClient(&m.proxy),
		FollowsPath:        followsPath,
		HuyaCookies:        func() string { return readLiveCookieHeader(filepath.Join(e.profileDir, "huya-cookies.json")) },
		DouyuCookies:       func() string { return readLiveCookieHeader(filepath.Join(e.profileDir, "douyu-cookies.json")) },
		Bili:               biliSvc,
		Douyin:             dyCli,
		DouyinWSSign:       m.signDouyinWS,
	})
	if err != nil {
		return nil, err
	}
	m.hub = lh
	return m, nil
}

func (m *liveMode) Info(context.Context) ModeInfo {
	st := m.Auth(context.Background())
	return ModeInfo{Ready: true, SignedIn: st.SignedIn}
}

func (m *liveMode) SetProxy(raw string) error {
	return m.proxy.Set(raw)
}

func (m *liveMode) Trim() {
	m.dyPages.clear()
}

func (m *liveMode) Close() {
	m.dyPages.pending.Wait()
}

// signDouyinWS signs Douyin live WebSocket X-MS-STUB -> X-Bogus using the
// paired desktop companion first, falling back to Android TV's WebView over
// NativeReverseBridge at https://live.douyin.com/robots.txt. If neither can
// sign, returning an error lets livehub fall back to LivePoll gracefully.
func (m *liveMode) signDouyinWS(ctx context.Context, _, _, stub string) (string, error) {
	stub = strings.TrimSpace(stub)
	if stub == "" {
		return "", errors.New("live: empty douyin ws stub")
	}
	stubJSON, _ := json.Marshal(stub)
	desktopJS := `const ac = window.byted_acrawler || window.BDMS;
if (!ac || typeof ac.frontierSign !== "function") return "";
const res = ac.frontierSign({ "X-MS-STUB": ` + string(stubJSON) + ` });
return (res && res["X-Bogus"]) ? String(res["X-Bogus"]) : "";`

	if o := m.e.companion(); o != nil {
		sctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		r, err := o.WebEval(sctx, "douyin", "eval", douyinSignPageURL, desktopJS)
		cancel()
		if err == nil {
			if sig := decodeQuotedString(r.Value); sig != "" {
				return sig, nil
			}
		}
	}

	if m.e.bridge == nil || !m.e.bridge.Connected() {
		return "", errNoBridge
	}
	bridgeJS := `const loadScript = (src) => new Promise((resolve, reject) => {
  const s = document.createElement("script");
  s.src = src;
  s.crossOrigin = "anonymous";
  s.onload = () => resolve(true);
  s.onerror = () => reject(new Error("webmssdk load failed"));
  (document.head || document.documentElement).appendChild(s);
});
let ac = window.byted_acrawler || window.BDMS;
if (!ac || typeof ac.frontierSign !== "function") {
  try {
    await loadScript("https://lf-c-flwb.bytetos.com/obj/rc-client-security/c-webmssdk/1.0.0.53/webmssdk.es5.js");
  } catch (_) {
    await loadScript("https://lf-c-flwb.bytetos.com/obj/rc-client-security/c-webmssdk/1.0.0.20/webmssdk.es5.js");
  }
  for (let i = 0; i < 40; i++) {
    ac = window.byted_acrawler || window.BDMS;
    if (ac && typeof ac.frontierSign === "function") break;
    await new Promise(r => setTimeout(r, 50));
  }
}
if (!ac || typeof ac.frontierSign !== "function") return "";
const res = ac.frontierSign({ "X-MS-STUB": ` + string(stubJSON) + ` });
return (res && res["X-Bogus"]) ? String(res["X-Bogus"]) : "";`

	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, err := bridgeEval(sctx, m.e.bridge, douyinSignPageURL, bridgeJS, true)
	if err != nil {
		return "", err
	}
	sig := decodeQuotedString(r.Value)
	if sig == "" {
		return "", errors.New("live: empty frontierSign result")
	}
	return sig, nil
}

func decodeQuotedString(raw []byte) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" || trimmed == `""` {
		return ""
	}
	return strings.Trim(trimmed, `"`)
}

func encodeLiveRoomID(p live.Platform, roomID string) string {
	return string(p) + ":" + strings.TrimSpace(roomID)
}

// The shared follow store can also contain channels playable only on desktop.
func isTVLivePlatform(p live.Platform) bool {
	return live.IsLivePlatform(p) && !live.IsDesktopOnly(p)
}

func isDesktopLiveInput(raw string) bool {
	if prefix, _, ok := strings.Cut(raw, ":"); ok {
		p := live.Platform(strings.ToLower(strings.TrimSpace(prefix)))
		if live.IsLivePlatform(p) {
			return live.IsDesktopOnly(p)
		}
	}
	return live.IsDesktopOnly(live.ParseInput(raw, "").Platform)
}

func parseLiveRoomID(id string) (live.Platform, string, error) {
	pRaw, rid, ok := strings.Cut(strings.TrimSpace(id), ":")
	if !ok {
		return "", "", errBadRequest("直播间 ID 格式无效：" + id)
	}
	p := live.Platform(strings.ToLower(strings.TrimSpace(pRaw)))
	rid = strings.TrimSpace(rid)
	if !isTVLivePlatform(p) || rid == "" {
		return "", "", errBadRequest("不支持的直播平台或房间号：" + id)
	}
	return p, rid, nil
}

func (m *liveMode) resolveRoomTarget(ctx context.Context, id string, extra map[string]any) (live.Platform, string, error) {
	if p, rid, err := parseLiveRoomID(id); err == nil {
		return p, rid, nil
	}
	candidates := []string{strings.TrimSpace(id)}
	if u, ok := extra["url"].(string); ok && strings.TrimSpace(u) != "" {
		candidates = append([]string{strings.TrimSpace(u)}, candidates...)
	}
	for _, raw := range candidates {
		if raw == "" {
			continue
		}
		parsed, err := m.hub.ResolveInput(ctx, raw, "")
		if err == nil && isPlayableParsedLive(parsed) {
			return parsed.Platform, parsed.RoomID, nil
		}
	}
	return "", "", errBadRequest("无法识别直播间：" + id)
}

func isPlayableParsedLive(p live.ParsedInput) bool {
	if !p.OK || !isTVLivePlatform(p.Platform) || strings.TrimSpace(p.RoomID) == "" {
		return false
	}
	if p.Platform == live.PlatformDouyin && strings.EqualFold(strings.TrimSpace(p.RoomID), "home") {
		return false
	}
	return true
}

func livePlatformLabel(p live.Platform) string {
	switch p {
	case live.PlatformHuya:
		return "虎牙"
	case live.PlatformDouyu:
		return "斗鱼"
	case live.PlatformBili:
		return "B站"
	case live.PlatformDouyin:
		return "抖音"
	case live.PlatformTwitch:
		return "Twitch"
	default:
		return string(p)
	}
}

func liveStateLabel(s live.LiveState) string {
	switch s {
	case live.StateLive:
		return "直播中"
	case live.StateReplay:
		return "轮播中"
	default:
		return "未开播"
	}
}

func liveStateRank(s live.LiveState) int {
	switch s {
	case live.StateLive:
		return 0
	case live.StateReplay:
		return 1
	case live.StateOffline:
		return 2
	default:
		return 3
	}
}

func liveBadge(p live.Platform, s live.LiveState) string {
	return fmt.Sprintf("[%s] %s", livePlatformLabel(p), liveStateLabel(s))
}

func normalizeLiveCoverURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	return raw
}

func (m *liveMode) Channels(context.Context) ([]ChannelTab, error) {
	tabs := []ChannelTab{
		{ID: liveChLive, Title: "开播中", Kind: "live"},
		{ID: liveChAll, Title: "全部关注", Kind: "live"},
		{ID: liveChHuya, Title: "虎牙", Kind: "live"},
		{ID: liveChDouyu, Title: "斗鱼", Kind: "live"},
		{ID: liveChBili, Title: "B站", Kind: "live"},
		{ID: liveChDouyin, Title: "抖音", Kind: "live"},
		{ID: liveChRecBili, Title: "B站热门", Kind: "live"},
		{ID: liveChRecDY, Title: "抖音热门", Kind: "live"},
	}
	if fs := m.hub.Follows(); fs != nil {
		channels := fs.List()
		populated := make(map[string]bool)
		for _, ch := range channels {
			if isTVLivePlatform(ch.Platform) && strings.TrimSpace(ch.Group) != "" && ch.Group != "全部" {
				populated[ch.Group] = true
			}
		}
		for _, g := range fs.Groups() {
			if g != "" && g != "全部" && populated[g] {
				tabs = append(tabs, ChannelTab{
					ID:    liveGroupPref + g,
					Title: g,
					Kind:  "live",
				})
			}
		}
	}
	return tabs, nil
}

func (m *liveMode) Feed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	ch := strings.TrimSpace(q.Channel)
	if ch == "" {
		ch = liveChLive
	}
	switch ch {
	case liveChRecBili:
		return m.feedRecBili(ctx, q.Cursor)
	case liveChRecDY:
		return m.feedRecDouyin(ctx, q.Cursor)
	case liveChLive, liveChAll, liveChHuya, liveChDouyu, liveChBili, liveChDouyin:
		return m.feedFollowed(ctx, ch, "")
	default:
		if g, ok := strings.CutPrefix(ch, liveGroupPref); ok && g != "" {
			return m.feedFollowed(ctx, "", g)
		}
		if fs := m.hub.Follows(); fs != nil && slices.Contains(fs.Groups(), ch) {
			return m.feedFollowed(ctx, "", ch)
		}
		return FeedPage{}, errNotFound("未知直播频道：" + ch)
	}
}

func (m *liveMode) feedRecBili(ctx context.Context, cursor string) (FeedPage, error) {
	if m.bili == nil {
		return FeedPage{Items: []MediaCard{}}, nil
	}
	page := max(1, adaptAtoi(cursor))
	rooms, more, err := m.bili.LiveRecommend(ctx, page)
	if err != nil {
		return FeedPage{}, err
	}
	items := make([]MediaCard, 0, len(rooms))
	for _, r := range rooms {
		if r.RoomID <= 0 {
			continue
		}
		items = append(items, m.biliRoomCard(r))
	}
	out := FeedPage{Items: items}
	if more {
		out.NextCursor, out.HasMore = strconv.Itoa(page+1), true
	}
	return out, nil
}

func (m *liveMode) feedRecDouyin(ctx context.Context, cursor string) (FeedPage, error) {
	if m.dy == nil {
		return FeedPage{Items: []MediaCard{}}, nil
	}
	vs, next, err := m.dyPages.page(ctx, "rec_dy", cursor, m.dy.LiveRooms)
	if err != nil {
		return FeedPage{}, dyErr(err)
	}
	items := make([]MediaCard, 0, len(vs))
	for _, v := range vs {
		if c, ok := m.douyinVideoLiveCard(v); ok {
			items = append(items, c)
		}
	}
	return FeedPage{Items: items, NextCursor: next, HasMore: next != ""}, nil
}

func (m *liveMode) feedFollowed(ctx context.Context, tab, group string) (FeedPage, error) {
	fs := m.hub.Follows()
	if fs == nil {
		return FeedPage{Items: []MediaCard{}}, nil
	}
	all := fs.List()
	filtered := make([]live.Channel, 0, len(all))
	for _, ch := range all {
		if !isTVLivePlatform(ch.Platform) {
			continue
		}
		if group != "" && ch.Group != group {
			continue
		}
		switch tab {
		case liveChHuya:
			if ch.Platform != live.PlatformHuya {
				continue
			}
		case liveChDouyu:
			if ch.Platform != live.PlatformDouyu {
				continue
			}
		case liveChBili:
			if ch.Platform != live.PlatformBili {
				continue
			}
		case liveChDouyin:
			if ch.Platform != live.PlatformDouyin {
				continue
			}
		}
		filtered = append(filtered, ch)
	}
	if len(filtered) == 0 {
		return FeedPage{Items: []MediaCard{}}, nil
	}

	statuses := m.hub.CheckStatuses(ctx, filtered)
	type entry struct {
		ch live.Channel
		st live.RoomStatus
	}
	entries := make([]entry, 0, len(filtered))
	for _, ch := range filtered {
		st, ok := statuses[ch.ID]
		if !ok {
			st = statuses[encodeLiveRoomID(ch.Platform, ch.RoomID)]
		}
		if st.Platform == "" {
			st = live.RoomStatus{Platform: ch.Platform, RoomID: ch.RoomID, State: live.StateOffline}
		}
		if tab == liveChLive && st.State != live.StateLive {
			continue
		}
		entries = append(entries, entry{ch: ch, st: st})
	}

	slices.SortStableFunc(entries, func(a, b entry) int {
		if ra, rb := liveStateRank(a.st.State), liveStateRank(b.st.State); ra != rb {
			return ra - rb
		}
		if a.ch.Pinned != b.ch.Pinned {
			if a.ch.Pinned {
				return -1
			}
			return 1
		}
		return 0
	})

	items := make([]MediaCard, 0, len(entries))
	for _, ent := range entries {
		ch := ent.ch
		items = append(items, m.statusCard(ch.Platform, ch.RoomID, ent.st, &ch))
	}
	return FeedPage{Items: items}, nil
}

func (m *liveMode) statusCard(p live.Platform, roomID string, st live.RoomStatus, ch *live.Channel) MediaCard {
	rid := strings.TrimSpace(roomID)
	if rid == "" {
		rid = strings.TrimSpace(st.RoomID)
	}
	var chName, chGroup string
	var remarkLocked bool
	if ch != nil {
		chName = strings.TrimSpace(ch.Name)
		chGroup = strings.TrimSpace(ch.Group)
		remarkLocked = ch.RemarkLocked
	}
	author := firstNonEmptyString(st.Anchor, chName, livePlatformLabel(p)+" "+rid)
	if remarkLocked && chName != "" {
		author = chName
	}
	title := firstNonEmptyString(st.Title, chName, author)
	sub := firstNonEmptyString(st.Category, chGroup)
	rawCover := normalizeLiveCoverURL(firstNonEmptyString(st.Cover, st.Avatar))
	state := st.State
	if state == "" {
		state = live.StateOffline
	}
	extra := map[string]any{
		"platform": string(p),
		"roomId":   rid,
		"state":    string(state),
	}
	if chGroup != "" {
		extra["group"] = chGroup
	}
	if rawCover != "" {
		extra["rawCover"] = rawCover
	}
	return MediaCard{
		Source:      ModeLive,
		ID:          encodeLiveRoomID(p, rid),
		Title:       title,
		Subtitle:    sub,
		Author:      author,
		Cover:       m.e.ImageURL(ModeLive, rawCover),
		CoverFormat: "auto",
		Aspect:      Aspect16x9,
		Badge:       liveBadge(p, state),
		IsLive:      true,
		Extra:       extra,
	}
}

func (m *liveMode) biliRoomCard(r bili.LiveRoom) MediaCard {
	rid := strconv.FormatInt(r.RoomID, 10)
	cover := normalizeLiveCoverURL(firstNonEmptyString(r.Cover, r.Face))
	sub := strings.TrimSpace(r.AreaName)
	if r.Online > 0 {
		sub = strings.TrimPrefix(sub+" · "+adaptCount(r.Online)+"人气", " · ")
	}
	state := live.StateOffline
	switch r.LiveStatus {
	case 1:
		state = live.StateLive
	case 2:
		state = live.StateReplay
	}
	return MediaCard{
		Source:      ModeLive,
		ID:          encodeLiveRoomID(live.PlatformBili, rid),
		Title:       firstNonEmptyString(r.Title, r.UName, "B站 "+rid),
		Subtitle:    sub,
		Author:      r.UName,
		AuthorID:    adaptID(r.UID),
		Cover:       m.e.ImageURL(ModeLive, cover),
		CoverFormat: "auto",
		Aspect:      Aspect16x9,
		Badge:       liveBadge(live.PlatformBili, state),
		IsLive:      true,
		Extra: map[string]any{
			"platform": "bilibili",
			"roomId":   rid,
			"group":    "B站热门",
		},
	}
}

func (m *liveMode) douyinVideoLiveCard(v dy.Video) (MediaCard, bool) {
	if v.Live == nil {
		return MediaCard{}, false
	}
	webRID := strings.TrimSpace(firstNonEmptyString(v.Live.WebRID, v.Live.RoomID))
	if webRID == "" {
		return MediaCard{}, false
	}
	cover := normalizeLiveCoverURL(firstNonEmptyString(v.Cover, v.Avatar))
	state := live.StateLive
	if v.Live.Ended {
		state = live.StateOffline
	}
	return MediaCard{
		Source:      ModeLive,
		ID:          encodeLiveRoomID(live.PlatformDouyin, webRID),
		Title:       firstNonEmptyString(v.Desc, v.Author, "抖音 "+webRID),
		Subtitle:    "抖音直播",
		Author:      v.Author,
		AuthorID:    v.AuthorUID,
		Cover:       m.e.ImageURL(ModeLive, cover),
		CoverFormat: "auto",
		Aspect:      Aspect16x9,
		Badge:       liveBadge(live.PlatformDouyin, state),
		IsLive:      true,
		Extra: map[string]any{
			"platform": "douyin",
			"roomId":   webRID,
			"group":    "抖音热门",
		},
	}, true
}

func (m *liveMode) Search(ctx context.Context, q, cursor string) (SearchSection, error) {
	q = strings.TrimSpace(q)
	if q == "" || isDesktopLiveInput(q) {
		return SearchSection{Source: ModeLive, Label: modeMeta[ModeLive].Label, Items: []MediaCard{}}, nil
	}

	seen := map[string]bool{}
	var items []MediaCard
	appendCard := func(c MediaCard) {
		if c.ID == "" || seen[c.ID] {
			return
		}
		seen[c.ID] = true
		items = append(items, c)
	}

	// 1. Direct room URL, share text, or prefixed ID (hy:660000, 斗鱼9999, v.douyin.com/...).
	if cursor == "" {
		if p, rid, perr := parseLiveRoomID(q); perr == nil {
			st, err := m.hub.CheckStatus(ctx, p, rid)
			if err != nil {
				st = live.RoomStatus{Platform: p, RoomID: rid, State: live.StateUnknown}
			}
			_, ch := m.findFollowed(p, rid)
			appendCard(m.statusCard(p, rid, st, ch))
			return SearchSection{Source: ModeLive, Label: modeMeta[ModeLive].Label, Items: items}, nil
		}
		if parsed, err := m.hub.ResolveInput(ctx, q, ""); err == nil && isPlayableParsedLive(parsed) {
			st, serr := m.hub.CheckStatus(ctx, parsed.Platform, parsed.RoomID)
			if serr != nil {
				st = live.RoomStatus{
					Platform: parsed.Platform,
					RoomID:   parsed.RoomID,
					Title:    parsed.SuggestedName,
					Anchor:   parsed.SuggestedName,
					Category: parsed.SuggestedCategory,
					State:    live.StateUnknown,
				}
			} else if st.Title == "" && parsed.SuggestedName != "" {
				st.Title = parsed.SuggestedName
			}
			_, ch := m.findFollowed(parsed.Platform, parsed.RoomID)
			appendCard(m.statusCard(parsed.Platform, parsed.RoomID, st, ch))
			return SearchSection{Source: ModeLive, Label: modeMeta[ModeLive].Label, Items: items}, nil
		}

		// Include matching followed streamers at the top of page 1.
		if fs := m.hub.Follows(); fs != nil {
			qLower := strings.ToLower(q)
			var matched []live.Channel
			for _, ch := range fs.List() {
				if !isTVLivePlatform(ch.Platform) {
					continue
				}
				if strings.Contains(strings.ToLower(ch.Name), qLower) ||
					strings.Contains(strings.ToLower(ch.RoomID), qLower) ||
					strings.Contains(strings.ToLower(ch.Group), qLower) {
					matched = append(matched, ch)
				}
			}
			if len(matched) > 0 {
				sts := m.hub.CheckStatuses(ctx, matched)
				for _, ch := range matched {
					chCopy := ch
					st := sts[ch.ID]
					if st.Platform == "" {
						st = live.RoomStatus{Platform: ch.Platform, RoomID: ch.RoomID, State: live.StateUnknown}
					}
					appendCard(m.statusCard(ch.Platform, ch.RoomID, st, &chCopy))
				}
			}
		}
	}

	// 2. Concurrent keyword search across Bilibili Live and Douyin Live.
	page, dyCursor := parseLiveSearchCursor(cursor)
	var (
		wg       sync.WaitGroup
		biliList []bili.LiveRoom
		biliMore bool
		biliErr  error
		dyList   []dy.Video
		dyNext   string
		dySearch error
	)

	if m.bili != nil && (cursor == "" || page > 0) {
		bPage := max(1, page)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					biliErr = fmt.Errorf("bili search unavailable: %v", r)
				}
			}()
			biliList, biliMore, biliErr = m.bili.SearchLive(ctx, q, bPage)
		}()
	}

	if m.dy != nil && (cursor == "" || dyCursor != "") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dyList, dyNext, dySearch = m.dyPages.page(ctx, "live_search:"+q, dyCursor, func() dy.Pager[dy.Video] {
				return m.dy.SearchLive(q)
			})
		}()
	}

	wg.Wait()

	for _, r := range biliList {
		if r.RoomID > 0 {
			appendCard(m.biliRoomCard(r))
		}
	}
	for _, v := range dyList {
		if c, ok := m.douyinVideoLiveCard(v); ok {
			appendCard(c)
		}
	}

	if len(items) == 0 && biliErr != nil && dySearch != nil {
		return SearchSection{}, biliErr
	}
	if items == nil {
		items = []MediaCard{}
	}

	var nextPage int
	if biliMore {
		nextPage = max(1, page) + 1
	}
	return SearchSection{
		Source:     ModeLive,
		Label:      modeMeta[ModeLive].Label,
		Items:      items,
		NextCursor: encodeLiveSearchCursor(nextPage, dyNext),
	}, nil
}

func parseLiveSearchCursor(cursor string) (biliPage int, dyCursor string) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return 1, ""
	}
	bPart, dPart, ok := strings.Cut(cursor, "|")
	if !ok {
		return adaptAtoi(cursor), ""
	}
	return adaptAtoi(bPart), dPart
}

func encodeLiveSearchCursor(biliPage int, dyCursor string) string {
	if biliPage <= 0 && dyCursor == "" {
		return ""
	}
	var bStr string
	if biliPage > 0 {
		bStr = strconv.Itoa(biliPage)
	}
	return bStr + "|" + dyCursor
}

func (m *liveMode) findFollowed(p live.Platform, roomID string) (bool, *live.Channel) {
	fs := m.hub.Follows()
	if fs == nil {
		return false, nil
	}
	targetKey := live.ChannelDedupKey(live.Channel{Platform: p, RoomID: roomID})
	for _, ch := range fs.List() {
		if live.ChannelDedupKey(ch) == targetKey {
			cp := ch
			return true, &cp
		}
	}
	return false, nil
}

func (m *liveMode) Detail(ctx context.Context, dq DetailQuery) (Detail, error) {
	p, rid, err := m.resolveRoomTarget(ctx, dq.ID, dq.Extra)
	if err != nil {
		return Detail{}, err
	}
	followed, ch := m.findFollowed(p, rid)
	st, serr := m.hub.CheckStatus(ctx, p, rid)
	if serr != nil {
		if !followed {
			return Detail{}, ErrUpstream(serr)
		}
		st = live.RoomStatus{Platform: p, RoomID: rid, State: live.StateOffline}
	}
	card := m.statusCard(p, rid, st, ch)

	var tags []string
	for _, t := range []string{livePlatformLabel(p), strings.TrimSpace(st.Category)} {
		if t != "" && !slices.Contains(tags, t) {
			tags = append(tags, t)
		}
	}
	if ch != nil && ch.Group != "" && !slices.Contains(tags, ch.Group) {
		tags = append(tags, ch.Group)
	}

	var descParts []string
	if card.Author != "" {
		descParts = append(descParts, "主播："+card.Author)
	}
	if st.Category != "" {
		descParts = append(descParts, "分区："+st.Category)
	}
	descParts = append(descParts, "房间号："+rid, "状态："+liveStateLabel(st.State))

	var actors []string
	if card.Author != "" {
		actors = []string{card.Author}
	}

	return Detail{
		Card:        card,
		Description: strings.Join(descParts, " · "),
		Tags:        tags,
		Area:        livePlatformLabel(p),
		Actors:      actors,
		Routes: []Route{{
			ID:   "live",
			Name: livePlatformLabel(p) + "直播",
			Episodes: []Episode{{
				Index: 0,
				ID:    card.ID,
				Title: firstNonEmptyString(st.Title, "进入直播间"),
				Extra: map[string]any{},
			}},
		}},
		Related:   []MediaCard{},
		CanFollow: true,
		Followed:  followed,
	}, nil
}

func (m *liveMode) Interact(ctx context.Context, in Interaction) (PlayActions, error) {
	if in.Action != "follow" && in.Action != "collect" {
		return PlayActions{}, ErrUnsupported("聚合直播仅支持关注/取消关注主播")
	}
	fs := m.hub.Follows()
	if fs == nil {
		return PlayActions{}, ErrUnsupported("关注存储未初始化")
	}
	p, rid, err := parseLiveRoomID(in.ID)
	if err != nil {
		return PlayActions{}, err
	}
	if in.On {
		st, _ := m.hub.CheckStatus(ctx, p, rid)
		name := firstNonEmptyString(st.Anchor, st.Title, livePlatformLabel(p)+" "+rid)
		groups := fs.Groups()
		group := live.MatchGroup(st.Category, st.Title, name, groups)
		if group == "" {
			group = live.FallbackGroup(groups)
		}
		if _, _, err := fs.Add(live.Channel{
			Platform: p,
			RoomID:   rid,
			Name:     name,
			Group:    group,
			URL:      live.CanonicalURL(p, rid),
		}); err != nil {
			return PlayActions{}, err
		}
		return PlayActions{CanFollow: true, Followed: true}, nil
	}

	targetKey := live.ChannelDedupKey(live.Channel{Platform: p, RoomID: rid})
	for _, ch := range fs.List() {
		if live.ChannelDedupKey(ch) == targetKey {
			if _, err := fs.Remove(ch.ID); err != nil {
				return PlayActions{}, err
			}
		}
	}
	return PlayActions{CanFollow: true, Followed: false}, nil
}

func h264FallbackRouteID(lineID string) string {
	if strings.TrimSpace(lineID) == "" {
		return liveH264RouteID
	}
	return liveH264RoutePrefix + strings.TrimSpace(lineID)
}

func parseRequestedLiveRoute(routeID string) (lineID string, preferH264Fallback bool) {
	r := strings.TrimSpace(routeID)
	switch {
	case r == "" || r == "live":
		return "", false
	case r == liveH264RouteID:
		return "", true
	case strings.HasPrefix(r, liveH264RoutePrefix):
		return strings.TrimPrefix(r, liveH264RoutePrefix), true
	default:
		return r, false
	}
}

func (m *liveMode) Play(ctx context.Context, scope *PlayScope, req PlayRequest) (PlaySession, error) {
	p, rid, err := m.resolveRoomTarget(ctx, req.ID, req.Extra)
	if err != nil {
		return PlaySession{}, err
	}
	lineID, useH264Fallback := parseRequestedLiveRoute(req.RouteID)
	plan, err := m.hub.ResolveStream(ctx, live.StreamRequest{
		Platform:     p,
		RoomID:       rid,
		QualityID:    strings.TrimSpace(req.Quality),
		LineID:       lineID,
		AutoHighest:  strings.TrimSpace(req.Quality) == "",
		SupportsHEVC: true,
	})
	if err != nil {
		return PlaySession{}, ErrUpstream(err)
	}

	var activeLine live.Line
	for _, l := range plan.Lines {
		if l.Active {
			activeLine = l
			break
		}
	}
	if activeLine.ID == "" && len(plan.Lines) > 0 {
		activeLine = plan.Lines[0]
	}

	fallbackURL := strings.TrimSpace(plan.FlvFallbackURL)
	if fallbackURL == "" && activeLine.FallbackURL != "" {
		fallbackURL = strings.TrimSpace(activeLine.FallbackURL)
	}
	hasDistinctH264Fallback := fallbackURL != ""
	if hasDistinctH264Fallback {
		for _, l := range plan.Lines {
			if strings.TrimSpace(l.URL) == fallbackURL {
				hasDistinctH264Fallback = false
				break
			}
		}
	}

	var streamURL string
	if useH264Fallback && fallbackURL != "" {
		streamURL = fallbackURL
	} else {
		streamURL = strings.TrimSpace(activeLine.URL)
		if streamURL == "" {
			streamURL = firstNonEmptyString(plan.FlvURL, plan.FlvFallbackURL, plan.HlsURL)
		}
	}
	if plan.State != live.StateLive || streamURL == "" {
		return PlaySession{}, &Error{
			Status:  http.StatusBadGateway,
			Code:    "room_offline",
			Message: livePlatformLabel(p) + "直播间当前未开播",
			Action:  ActionRetry,
		}
	}

	headers := map[string]string{}
	for k, v := range plan.Headers {
		headers[k] = v
	}
	for k, v := range activeLine.Headers {
		headers[k] = v
	}
	if headers["Referer"] == "" && plan.Referer != "" {
		headers["Referer"] = plan.Referer
	}

	opts := media.StreamOptions{Headers: headers, Client: newLiveStreamClient(m, p)}
	var proxiedURL string
	if p == live.PlatformBili && lineID == "" && len(plan.Lines) > 1 {
		urls := make([]string, len(plan.Lines))
		for i, line := range plan.Lines {
			urls[i] = line.URL
		}
		var picked int
		proxiedURL, picked, err = openBiliLiveStream(ctx, scope, urls, opts)
		if err == nil && picked != 0 {
			plan.Lines[0].Active = false
			plan.Lines[picked].Active = true
		}
	} else {
		proxiedURL, err = scope.Stream(ctx, streamURL, opts, false)
	}
	if err != nil {
		return PlaySession{}, ErrUpstream(err)
	}

	qualities := make([]Quality, 0, len(plan.Qualities))
	for _, q := range plan.Qualities {
		qualities = append(qualities, Quality{
			ID:     q.ID,
			Label:  q.Label,
			Active: q.Active,
		})
	}

	routes := make([]RouteRef, 0, len(plan.Lines)+1)
	for _, l := range plan.Lines {
		routes = append(routes, RouteRef{
			ID:     l.ID,
			Name:   firstNonEmptyString(l.Label, l.ID),
			Active: l.Active && !(useH264Fallback && hasDistinctH264Fallback),
		})
	}
	if hasDistinctH264Fallback {
		fbName := "H.264 兼容线路"
		if activeLine.Label != "" {
			fbName = activeLine.Label + " (H.264 兼容)"
		}
		routes = append(routes, RouteRef{
			ID:     h264FallbackRouteID(activeLine.ID),
			Name:   fbName,
			Active: useH264Fallback,
		})
	}
	if len(routes) == 0 {
		routes = []RouteRef{{ID: "default", Name: livePlatformLabel(p) + "主线", Active: true}}
	}

	followed, ch := m.findFollowed(p, rid)
	canonicalID := encodeLiveRoomID(p, rid)
	author := firstNonEmptyString(plan.Anchor, func() string {
		if ch != nil {
			return ch.Name
		}
		return ""
	}(), livePlatformLabel(p)+" "+rid)
	title := firstNonEmptyString(plan.Title, author)
	sub := firstNonEmptyString(plan.Category, livePlatformLabel(p)+"直播")

	rawCoverURL := ""
	if rawC, ok := req.Extra["rawCover"].(string); ok {
		rawCoverURL = normalizeLiveCoverURL(rawC)
	}
	if m.e.hub != nil {
		m.e.hub.Record(hub.Item{
			Source:    hubSource(ModeLive),
			ID:        canonicalID,
			Title:     title,
			Author:    author,
			Cover:     rawCoverURL,
			Live:      true,
			WatchedAt: time.Now(),
		})
	}

	streamType := adaptStreamType(proxiedURL)
	return PlaySession{
		ID:          canonicalID,
		Title:       title,
		Subtitle:    sub,
		Author:      author,
		Cover:       m.e.ImageURL(ModeLive, rawCoverURL),
		IsLive:      true,
		AspectRatio: 16.0 / 9.0,
		StreamURL:   proxiedURL,
		StreamType:  streamType,
		Qualities:   qualities,
		Routes:      routes,
		Episodes:    []Episode{},
		Subtitles:   []Subtitle{},
		Danmaku: DanmakuInfo{
			Supported:  true,
			Mode:       "live",
			WSEndpoint: "/api/v1/danmaku/ws?" + url.Values{"source": {string(ModeLive)}, "roomId": {canonicalID}}.Encode(),
		},
		Actions: PlayActions{
			CanFollow: true,
			Followed:  followed,
		},
	}, nil
}

func (m *liveMode) LiveDanmaku(ctx context.Context, roomID string, connected func(), send func(DanmakuItem)) error {
	p, rid, err := parseLiveRoomID(roomID)
	if err != nil {
		return err
	}
	connected()
	err = m.hub.ConnectDanmaku(ctx, p, rid, func(msg live.DanmakuMsg) {
		if msg.SuperChatBackfill || msg.SuperChatDelete {
			return
		}
		text := strings.TrimSpace(msg.Text)
		if text == "" {
			return
		}
		color := ""
		if msg.Color != 0 {
			color = fmt.Sprintf("#%06X", msg.Color&0xFFFFFF)
		}
		send(DanmakuItem{
			Text:  text,
			Color: color,
			Mode:  int(msg.Mode),
			Size:  25,
		})
	})
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (m *liveMode) Image(ctx context.Context, rawURL string) ([]byte, string, bool, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", false, nil
	}
	host := strings.ToLower(u.Hostname())
	var ref string
	var proxy *netproxy.Resolver // direct but for the overseas platforms
	switch {
	case live.OverseasImageHost(host):
		ref, proxy = "https://www.twitch.tv/", &m.proxy
	case strings.Contains(host, "hdslb.com") || strings.Contains(host, "bilibili.com"):
		ref = "https://www.bilibili.com/"
	case strings.Contains(host, "huyaimg.com") || strings.Contains(host, "msstatic.com") || strings.Contains(host, "huya.com"):
		ref = "https://www.huya.com/"
	case strings.Contains(host, "douyucdn.cn") || strings.Contains(host, "douyu.com"):
		ref = "https://www.douyu.com/"
	case strings.Contains(host, "douyinpic.com") || strings.Contains(host, "byteimg.com") || strings.Contains(host, "douyin.com"):
		ref = "https://live.douyin.com/"
	default:
		return nil, "", false, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", false, nil
	}
	req.Header.Set("User-Agent", live.DesktopUA)
	req.Header.Set("Referer", ref)
	resp, err := newLiveHTTPClient(proxy).Do(req)
	if err != nil {
		return nil, "", true, ErrUpstream(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", true, &Error{Status: http.StatusBadGateway, Code: "upstream", Message: "图片加载失败：" + resp.Status, Action: ActionRetry}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes))
	if err != nil {
		return nil, "", true, ErrUpstream(err)
	}
	return data, resp.Header.Get("Content-Type"), true, nil
}

func (m *liveMode) Auth(context.Context) AuthState {
	var parts []string
	if readLiveCookieHeader(filepath.Join(m.e.profileDir, "huya-cookies.json")) != "" {
		parts = append(parts, "虎牙")
	}
	if readLiveCookieHeader(filepath.Join(m.e.profileDir, "douyu-cookies.json")) != "" {
		parts = append(parts, "斗鱼")
	}
	return AuthState{
		SignedIn:  len(parts) > 0,
		Account:   strings.Join(parts, " / "),
		CanQR:     false,
		CanImport: true,
	}
}

func (m *liveMode) ImportAuth(_ context.Context, raw []byte) (AuthState, error) {
	platform, header, normalized, err := parseLiveAuthImport(raw)
	if err != nil {
		return AuthState{}, err
	}
	if header == "" {
		return AuthState{}, errBadRequest("未解析到有效的虎牙或斗鱼 Cookie")
	}
	fileName := "huya-cookies.json"
	if platform == live.PlatformDouyu {
		fileName = "douyu-cookies.json"
	}
	if err := writeFileAtomic(filepath.Join(m.e.profileDir, fileName), normalized); err != nil {
		return AuthState{}, err
	}
	return m.Auth(context.Background()), nil
}

func (m *liveMode) Logout(context.Context) error {
	_ = os.Remove(filepath.Join(m.e.profileDir, "huya-cookies.json"))
	_ = os.Remove(filepath.Join(m.e.profileDir, "douyu-cookies.json"))
	return nil
}

func hasLiveCookieFiles(profileDir string) bool {
	if profileDir == "" {
		return false
	}
	return readLiveCookieHeader(filepath.Join(profileDir, "huya-cookies.json")) != "" ||
		readLiveCookieHeader(filepath.Join(profileDir, "douyu-cookies.json")) != ""
}

func readLiveCookieHeader(path string) string {
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	_, hdr, _, err := parseLiveCookiePayload(data)
	if err != nil {
		return ""
	}
	return hdr
}

func parseLiveAuthImport(raw []byte) (live.Platform, string, []byte, error) {
	var env struct {
		Platform string          `json:"platform"`
		Cookie   string          `json:"cookie"`
		Cookies  json.RawMessage `json:"cookies"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", "", nil, errBadRequest("Cookie 内容为空")
	}
	var explicit live.Platform
	payload := trimmed
	if trimmed[0] == '{' && json.Unmarshal(trimmed, &env) == nil && (env.Platform != "" || env.Cookie != "" || len(env.Cookies) > 0) {
		switch strings.ToLower(strings.TrimSpace(env.Platform)) {
		case "huya", "hy", "虎牙":
			explicit = live.PlatformHuya
		case "douyu", "dy", "斗鱼":
			explicit = live.PlatformDouyu
		}
		switch {
		case len(env.Cookies) > 0:
			payload = env.Cookies
		case env.Cookie != "":
			b, _ := json.Marshal(env.Cookie)
			payload = b
		}
	}
	inferred, hdr, cs, err := parseLiveCookiePayload(payload)
	if err != nil {
		return "", "", nil, errBadRequest("Cookie 格式不对：" + err.Error())
	}
	p := explicit
	if p == "" {
		p = inferred
	}
	if p != live.PlatformHuya && p != live.PlatformDouyu {
		return "", "", nil, errBadRequest("无法识别是虎牙还是斗鱼 Cookie（请导入含 .huya.com / yyuid 或 .douyu.com / acf_uid 的 Cookie）")
	}
	norm, err := json.Marshal(cs)
	if err != nil {
		return "", "", nil, err
	}
	return p, hdr, norm, nil
}

func parseLiveCookiePayload(raw []byte) (live.Platform, string, []dy.Cookie, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", "", nil, errors.New("empty cookies")
	}
	var cs []dy.Cookie
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &cs); err != nil {
			return "", "", nil, err
		}
	case '{':
		var obj struct {
			Cookie  string      `json:"cookie"`
			Cookies []dy.Cookie `json:"cookies"`
		}
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return "", "", nil, err
		}
		if len(obj.Cookies) > 0 {
			cs = obj.Cookies
		} else if strings.TrimSpace(obj.Cookie) != "" {
			cs = parsePlainCookieText(obj.Cookie)
		}
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", "", nil, err
		}
		cs = parsePlainCookieText(s)
	default:
		cs = parsePlainCookieText(string(trimmed))
	}
	if len(cs) == 0 {
		return "", "", nil, errors.New("未找到有效 Cookie 键值对")
	}

	var pairs []string
	var platform live.Platform
	clean := make([]dy.Cookie, 0, len(cs))
	for _, c := range cs {
		name := strings.TrimSpace(c.Name)
		val := strings.TrimSpace(c.Value)
		if name == "" || val == "" {
			continue
		}
		clean = append(clean, c)
		pairs = append(pairs, name+"="+val)
		dom := strings.ToLower(c.Domain)
		lname := strings.ToLower(name)
		switch {
		case strings.Contains(dom, "huya.com"), lname == "yyuid", lname == "udb_biztoken", lname == "udb_passdata":
			if platform == "" {
				platform = live.PlatformHuya
			}
		case strings.Contains(dom, "douyu.com"), strings.HasPrefix(lname, "acf_"), lname == "dy_did":
			if platform == "" {
				platform = live.PlatformDouyu
			}
		}
	}
	return platform, strings.Join(pairs, "; "), clean, nil
}

// parsePlainCookieText parses Cookie header strings ("k1=v1; k2=v2" or
// "Cookie: ..."), Netscape cookies.txt tab-separated lines, or newline-delimited
// key=value pairs for Huya and Douyu without enforcing TikTok session cookie names.
func parsePlainCookieText(raw string) []dy.Cookie {
	var out []dy.Cookie
	seen := map[string]int{}
	add := func(c dy.Cookie) {
		c.Name = strings.TrimSpace(c.Name)
		c.Value = strings.TrimSpace(c.Value)
		if c.Name == "" || c.Value == "" {
			return
		}
		if c.Path == "" {
			c.Path = "/"
		}
		if idx, ok := seen[c.Name]; ok {
			out[idx] = c
			return
		}
		seen[c.Name] = len(out)
		out = append(out, c)
	}
	for line := range strings.SplitSeq(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "# ") || line == "#" {
			continue
		}
		if strings.HasPrefix(line, "#HttpOnly_") {
			line = strings.TrimPrefix(line, "#HttpOnly_")
		}
		if cols := strings.Split(line, "\t"); len(cols) >= 7 {
			add(dy.Cookie{Domain: cols[0], Path: cols[2], Name: cols[5], Value: cols[6]})
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "cookie:") {
			line = strings.TrimSpace(line[len("cookie:"):])
		}
		for part := range strings.SplitSeq(line, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
			if !ok {
				continue
			}
			add(dy.Cookie{Name: k, Value: strings.Trim(strings.TrimSpace(v), `"`)})
		}
	}
	return out
}
