package yt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"douyin/internal/media"
	"douyin/internal/netproxy"
	"douyin/internal/tiktok"
)

const (
	DefaultUA            = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	defaultBaseURL       = "https://www.youtube.com"
	defaultSuggestURL    = "https://suggestqueries-clients6.youtube.com"
	defaultClientVersion = "2.20261125.00.00"
	maxJSONBytes         = 12 << 20
	maxImageBytes        = 16 << 20
)

var (
	ErrNeedLogin = errors.New("yt: 请先登录 YouTube 账号")
	reSuggestJS  = regexp.MustCompile(`^[^(]+\((.*)\)\s*;?\s*$`)
)

// Client calls YouTube's InnerTube Web APIs over pure Go net/http routed
// through netproxy (explicit overseas proxy -> OS system proxy -> env proxy).
type Client struct {
	cfg        Config
	proxy      netproxy.Resolver
	http       *http.Client
	mediaHTTP  *http.Client
	baseURL    string
	suggestURL string

	mu              sync.RWMutex
	oauthMu         sync.Mutex
	sessionSaveMu   sync.Mutex
	session         persistedSession
	sessionGen      uint64 // incremented under mu on session replacement
	visitorData     string
	clientVersion   string
	playerJSURL     string
	sts             int
	tvClientID      string
	tvClientSecret  string
	tvClientVersion string
	pendingDeviceID string
	transCache      map[string]string
	transCooldown   [3]time.Time
	owners          map[string]owner // by author name, see FillOwners
	accounts        []SavedAccount   // the logins kept, see accounts.go
	activeID        string           // the saved account the session is
	hidden          Hidden           // see hidden.go
	hiddenSaveMu    sync.Mutex       // one write of youtube-hidden.json at a time

	nowFn func() time.Time
}

// New creates a new YouTube InnerTube client.
func New(cfg Config) *Client {
	c := &Client{
		cfg:           cfg,
		baseURL:       strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		suggestURL:    strings.TrimRight(strings.TrimSpace(cfg.SuggestURL), "/"),
		clientVersion: defaultClientVersion,
		transCache:    make(map[string]string),
		owners:        make(map[string]owner),
	}
	if c.baseURL == "" {
		c.baseURL = defaultBaseURL
	}
	if c.suggestURL == "" {
		c.suggestURL = defaultSuggestURL
	}
	if cfg.ProxyURL != "" {
		_ = c.proxy.Set(cfg.ProxyURL)
	}
	if cfg.HTTPClient != nil {
		c.http = cfg.HTTPClient
		c.mediaHTTP = cfg.HTTPClient
	} else {
		tr := netproxy.NewTransport(c.proxy.Proxy)
		c.http = &http.Client{Transport: tr, Timeout: 20 * time.Second}
		// Media streaming uses no whole-request timeout; internal/media enforces per-read idle timeouts.
		c.mediaHTTP = &http.Client{Transport: tr}
	}
	c.loadSavedSession()
	c.loadSavedAccounts()
	c.loadHidden()
	return c
}

func (c *Client) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *Client) SetProxy(raw string) error {
	if err := c.proxy.Set(raw); err != nil {
		return err
	}
	if tr, ok := c.http.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
	return nil
}

func (c *Client) MediaClient() *http.Client { return c.mediaHTTP }

func (c *Client) MediaHeaders() map[string]string {
	return map[string]string{
		"User-Agent": DefaultUA,
		"Origin":     defaultBaseURL,
		"Referer":    defaultBaseURL + "/",
	}
}

func (c *Client) HasSession() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return hasOAuthSession(c.session.OAuth)
}

func (c *Client) CurrentAccount() Account {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.session.Account
}

func (c *Client) webContext() map[string]any {
	c.mu.RLock()
	ver := c.clientVersion
	vis := c.visitorData
	c.mu.RUnlock()
	cl := map[string]any{
		"clientName":    "WEB",
		"clientVersion": ver,
		"hl":            "zh-CN",
		"gl":            "US",
	}
	if vis != "" {
		cl["visitorData"] = vis
	}
	return map[string]any{"client": cl}
}

func (c *Client) postInnerTube(ctx context.Context, path string, body map[string]any) (map[string]any, error) {
	if body == nil {
		body = map[string]any{}
	}
	body["context"] = c.webContext()
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	u := c.baseURL + "/youtubei/v1/" + strings.TrimPrefix(path, "/") + "?prettyPrint=false"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Origin", defaultBaseURL)
	req.Header.Set("Referer", defaultBaseURL+"/")
	req.Header.Set("X-YouTube-Client-Name", "1")
	req.Header.Set("Cookie", consentCookie)
	c.mu.RLock()
	req.Header.Set("X-YouTube-Client-Version", c.clientVersion)
	c.mu.RUnlock()
	c.applyVisitorHeader(req)

	resp, err := c.doSensitive(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("yt: %s HTTP %d", path, resp.StatusCode)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("yt: decode %s: %w", path, err)
	}
	if vis := asString(getPath(out, "responseContext", "visitorData")); vis != "" {
		c.mu.Lock()
		if c.visitorData == "" {
			c.visitorData = vis
		}
		c.mu.Unlock()
	}
	return out, nil
}

// Home returns the signed-in account's recommendations (FEwhat_to_watch),
// less what it hid (Hidden). YouTube gives anonymous visitors, and
// accounts with watch history paused, an empty home, so they get the topic
// channels interleaved instead.
func (c *Client) Home(ctx context.Context, continuation string) (FeedPage, error) {
	return c.dropHidden(c.home(ctx, continuation))
}

func (c *Client) home(ctx context.Context, continuation string) (FeedPage, error) {
	if p, ok, err := c.relatedFeed(ctx, continuation); ok {
		return p, err
	}
	if !c.HasSession() && continuation == "" {
		return c.topicWall(ctx)
	}
	body := map[string]any{"browseId": BrowseHome}
	if continuation != "" {
		body = map[string]any{"continuation": continuation}
	}
	doc, err := c.postAuthInnerTube(ctx, "browse", body)
	if err != nil {
		return FeedPage{}, err
	}
	items, cont := collectVideosAndContinuation(doc)
	if len(items) == 0 && continuation == "" {
		return c.topicWall(ctx)
	}
	return FeedPage{Items: items, Continuation: cont, HasMore: cont != ""}, nil
}

// TopicFeed returns a topic channel's wall. The wall is a fixed set of
// shelves with no continuation, so once it runs out the feed carries on
// through the related videos of its first video. The live channel stops at
// its wall: what YouTube relates to a live stream is mostly not live. What
// the account hid (Hidden) is left out.
func (c *Client) TopicFeed(ctx context.Context, browseID, continuation string) (FeedPage, error) {
	return c.dropHidden(c.topicFeed(ctx, browseID, continuation))
}

func (c *Client) topicFeed(ctx context.Context, browseID, continuation string) (FeedPage, error) {
	if p, ok, err := c.relatedFeed(ctx, continuation); ok {
		return p, err
	}
	items, cont, err := c.browseTopic(ctx, browseID, continuation)
	if err != nil {
		return FeedPage{}, err
	}
	if browseID == LiveChannelID {
		return FeedPage{Items: items, Continuation: cont, HasMore: cont != ""}, nil
	}
	return withRelatedTail(items, cont), nil
}

func (c *Client) browseTopic(ctx context.Context, browseID, continuation string) ([]Video, string, error) {
	body := map[string]any{"browseId": browseID}
	if continuation != "" {
		body = map[string]any{"continuation": continuation}
	}
	doc, err := c.postInnerTube(ctx, "browse", body)
	if err != nil {
		return nil, "", err
	}
	items, cont := collectVideosAndContinuation(doc)
	return items, cont, nil
}

// homeTopics are the topic walls an empty home is made of.
var homeTopics = ExploreChannels[:4]

// topicWall interleaves the first pages of homeTopics, so a home without
// recommendations mixes music, news, learning and sports.
func (c *Client) topicWall(ctx context.Context) (FeedPage, error) {
	lists := make([][]Video, len(homeTopics))
	errs := make([]error, len(homeTopics))
	var wg sync.WaitGroup
	for i, t := range homeTopics {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lists[i], _, errs[i] = c.browseTopic(ctx, t.ID, "")
		}()
	}
	wg.Wait()
	var items []Video
	seen := map[string]bool{}
	for i := 0; ; i++ {
		more := false
		for _, l := range lists {
			if i >= len(l) {
				continue
			}
			more = true
			if v := l[i]; !seen[v.CardKey()] {
				seen[v.CardKey()] = true
				items = append(items, v)
			}
		}
		if !more {
			break
		}
	}
	if len(items) == 0 {
		return FeedPage{}, errors.Join(errs...)
	}
	return withRelatedTail(items, ""), nil
}

// Continuations of a feed that goes on through related videos: the first
// names the seed video, the next ones carry the sidebar's own token.
const (
	relatedSeedPrefix = "related:"
	relatedNextPrefix = "related+:"
)

// withRelatedTail gives a page that has no continuation of its own one into
// the related videos of one of its ordinary videos, picked at random so that
// home and a topic, or two refreshes, do not run down the same sidebar.
func withRelatedTail(items []Video, cont string) FeedPage {
	if cont == "" {
		var seeds []string
		for _, v := range items {
			if !v.IsLive && !v.IsShort {
				seeds = append(seeds, v.ID)
			}
		}
		if len(seeds) > 0 {
			cont = relatedSeedPrefix + seeds[rand.IntN(len(seeds))]
		}
	}
	return FeedPage{Items: items, Continuation: cont, HasMore: cont != ""}
}

// relatedFeed serves a related-video continuation; ok is false for any other
// token, which the caller then sends to its own endpoint.
func (c *Client) relatedFeed(ctx context.Context, token string) (page FeedPage, ok bool, err error) {
	var root any
	switch {
	case strings.HasPrefix(token, relatedSeedPrefix):
		doc, err := c.postInnerTube(ctx, "next", map[string]any{"videoId": strings.TrimPrefix(token, relatedSeedPrefix)})
		if err != nil {
			return FeedPage{}, true, err
		}
		root = getPath(doc, "contents", "twoColumnWatchNextResults", "secondaryResults")
	case strings.HasPrefix(token, relatedNextPrefix):
		doc, err := c.postInnerTube(ctx, "next", map[string]any{"continuation": strings.TrimPrefix(token, relatedNextPrefix)})
		if err != nil {
			return FeedPage{}, true, err
		}
		root = doc
	default:
		return FeedPage{}, false, nil
	}
	items, cont := collectVideosAndContinuation(root)
	if cont != "" {
		cont = relatedNextPrefix + cont
	}
	return FeedPage{Items: items, Continuation: cont, HasMore: cont != ""}, true, nil
}

func (c *Client) authBrowseFeed(ctx context.Context, browseID, continuation string) (FeedPage, error) {
	body := map[string]any{"browseId": browseID}
	if continuation != "" {
		body = map[string]any{"continuation": continuation}
	}
	doc, err := c.postAuthInnerTube(ctx, "browse", body)
	if err != nil {
		return FeedPage{}, err
	}
	if browseID == BrowseSubs {
		dropRankedShelves(doc)
	}
	items, cont := collectVideosAndContinuation(doc)
	page := FeedPage{Items: items, Continuation: cont, HasMore: cont != ""}
	if browseID == BrowseSubs {
		page.Items = slices.DeleteFunc(items, func(v Video) bool { return v.PlaylistID != "" })
		page.Channels = parseSubChannels(doc)
	}
	return page, nil
}

var reChannelID = regexp.MustCompile(`UC[A-Za-z0-9_-]{22}`)

// parseSubChannels reads the TV subscriptions page's tabs after 全部, one a
// channel, whose browse params hold its ID in a protobuf.
func parseSubChannels(doc map[string]any) []SubChannel {
	var out []SubChannel
	for _, tab := range findAll(doc, "tabRenderer") {
		raw, _ := url.QueryUnescape(asString(getPath(tab, "endpoint", "browseEndpoint", "params")))
		b, err := decodeBase64Flexible(raw)
		id := reChannelID.FindString(string(b))
		if err != nil || id == "" {
			continue
		}
		out = append(out, SubChannel{ID: id, Name: textOf(tab["title"]), Avatar: bestThumbnail(tab["thumbnail"])})
	}
	return out
}

// dropRankedShelves takes the TV subscriptions page's 最相关 shelf out of
// node. It ranks days-old uploads that the newest-first rows below it also
// carry, so left in it buries the newest uploads under older ones. Those rows
// have no header and the Shorts shelf names its type.
func dropRankedShelves(node any) {
	switch x := node.(type) {
	case map[string]any:
		if sh := asMap(x["shelfRenderer"]); sh != nil && sh["headerRenderer"] != nil && sh["tvhtml5ShelfRendererType"] == nil {
			delete(x, "shelfRenderer")
		}
		for _, v := range x {
			dropRankedShelves(v)
		}
	case []any:
		for _, v := range x {
			dropRankedShelves(v)
		}
	}
}

func (c *Client) Subscriptions(ctx context.Context, continuation string) (FeedPage, error) {
	if !c.HasSession() {
		return FeedPage{}, ErrNeedLogin
	}
	return c.authBrowseFeed(ctx, BrowseSubs, continuation)
}

func (c *Client) LibraryFeed(ctx context.Context, browseID, continuation string) (FeedPage, error) {
	if !c.HasSession() {
		return FeedPage{}, ErrNeedLogin
	}
	return c.authBrowseFeed(ctx, browseID, continuation)
}

func (c *Client) Search(ctx context.Context, query, continuation string) (FeedPage, error) {
	return c.SearchFiltered(ctx, query, SearchFilter{}, continuation)
}

func (c *Client) Suggest(ctx context.Context, query string) ([]string, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	u := c.suggestURL + "/complete/search?client=youtube&ds=yt&hl=zh-CN&gl=US&ie=utf-8&oe=utf-8&q=" + url.QueryEscape(q)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUA)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("yt: suggest HTTP %d", resp.StatusCode)
	}
	s := strings.TrimSpace(string(body))
	if m := reSuggestJS.FindStringSubmatch(s); len(m) > 1 {
		s = m[1]
	}
	var top []any
	if err := json.Unmarshal([]byte(s), &top); err != nil || len(top) < 2 {
		return nil, nil
	}
	var out []string
	for _, entry := range asSlice(top[1]) {
		if arr := asSlice(entry); len(arr) > 0 {
			if txt := strings.TrimSpace(asString(arr[0])); txt != "" {
				out = append(out, txt)
			}
		}
	}
	return out, nil
}

// fetchPage gets a www.youtube.com page's HTML as the anonymous visitor.
func (c *Client) fetchPage(ctx context.Context, path string) (string, error) {
	return c.fetchPageAs(ctx, path, "")
}

// doSensitive keeps cookies, authorization headers and replayable OAuth
// bodies on the original request, including on 307 and 308 responses.
func (c *Client) doSensitive(req *http.Request) (*http.Response, error) {
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := hc.Do(req)
	if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		return nil, fmt.Errorf("yt: unexpected redirect (HTTP %d)", resp.StatusCode)
	}
	return resp, err
}

// fetchPageAs gets a page's HTML with cookie as its Cookie header, or as
// the anonymous visitor when cookie is "".
func (c *Client) fetchPageAs(ctx context.Context, path, cookie string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en-US;q=0.8,en;q=0.7")
	do := c.http.Do
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
		do = c.doSensitive
	} else {
		// As /youtubei sends it: without consent an EU exit gets the consent page.
		req.Header.Set("Cookie", consentCookie)
		c.applyVisitorHeader(req)
	}
	resp, err := do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("yt: %s HTTP %d", path, resp.StatusCode)
	}
	return string(raw), nil
}

// pageSigning reads what a page, whose ytcfg is ytCfg, carries to sign
// playback with.
func (c *Client) pageSigning(htmlStr string, ytCfg map[string]any, ytCfgRaw string) PageSigning {
	s := PageSigning{BgChallenge: extractBotGuardChallenge(htmlStr), YTCfgRaw: ytCfgRaw}
	jsPath := asString(ytCfg["PLAYER_JS_URL"])
	if jsPath == "" {
		jsPath = asString(getPath(ytCfg, "WEB_PLAYER_CONTEXT_CONFIGS", "WEB_PLAYER_CONTEXT_CONFIG_ID_KEVLAR_WATCH", "jsUrl"))
	}
	if jsPath == "" {
		if m := rePlayerJSURL.FindStringSubmatch(htmlStr); len(m) > 1 {
			jsPath = strings.ReplaceAll(m[1], `\/`, "/")
		}
	}
	if strings.HasPrefix(jsPath, "/") {
		jsPath = c.baseURL + jsPath
	}
	s.PlayerJSURL = jsPath
	return s
}

// SetSigning records the loaded player script URL and signatureTimestamp so
// Watch can call /youtubei/v1/player directly instead of downloading /watch HTML.
func (c *Client) SetSigning(playerJSURL string, sts int) {
	c.mu.Lock()
	if playerJSURL != "" {
		c.playerJSURL = playerJSURL
	}
	if sts > 0 {
		c.sts = sts
	}
	c.mu.Unlock()
}

// FastWatchReady reports whether signatureTimestamp is known so lightweight
// /youtubei/v1/player lookups (including hover prefetches) can run without
// downloading a full /watch HTML page.
func (c *Client) FastWatchReady() bool {
	c.mu.RLock()
	ok := c.sts > 0
	c.mu.RUnlock()
	return ok
}

// HomeSigning reads the home page's signing material, to get playback
// signing ready before any video is opened.
func (c *Client) HomeSigning(ctx context.Context) (PageSigning, error) {
	htmlStr, err := c.fetchPage(ctx, "/?hl=zh-CN")
	if err != nil {
		return PageSigning{}, err
	}
	ytCfg, ytCfgRaw := extractYTCfg(htmlStr)
	signing := c.pageSigning(htmlStr, ytCfg, ytCfgRaw)
	c.mu.Lock()
	if ver := asString(ytCfg["INNERTUBE_CLIENT_VERSION"]); ver != "" {
		c.clientVersion = ver
	}
	if vis := asString(ytCfg["VISITOR_DATA"]); vis != "" {
		c.visitorData = vis
	}
	if signing.PlayerJSURL != "" {
		c.playerJSURL = signing.PlayerJSURL
	}
	c.mu.Unlock()
	return signing, nil
}

// watchPage is a watch page and what Watch reads first from it.
type watchPage struct {
	html     string
	ytCfg    map[string]any
	ytCfgRaw string
	player   map[string]any // ytInitialPlayerResponse
}

func playability(player map[string]any) string {
	return asString(getPath(player, "playabilityStatus", "status"))
}

// wantsSignIn reports whether this playability status is YouTube's bot check:
// LOGIN_REQUIRED outright, or the same challenge returned as UNPLAYABLE ("The
// page needs to be reloaded." is what a bot-checked signed-in session gets),
// which happens on flagged IPs even with valid credentials. Treating only
// LOGIN_REQUIRED as a sign-in wall hides the verify button and skips the
// web-cookies retry exactly when they would help.
func wantsSignIn(player map[string]any) bool {
	switch playability(player) {
	case "LOGIN_REQUIRED":
		return true
	case "UNPLAYABLE":
		reason := strings.ToLower(asString(getPath(player, "playabilityStatus", "reason")))
		return strings.Contains(reason, "not a bot") ||
			strings.Contains(reason, "not a robot") ||
			strings.Contains(reason, "needs to be reloaded") ||
			strings.Contains(reason, "机器人") ||
			strings.Contains(reason, "重新加载") ||
			strings.Contains(reason, "重新整理")
	}
	return false
}

// loadWatchPage gets the watch page as the anonymous visitor, and again
// with the web sign-in when YouTube wants one and there is one.
func (c *Client) loadWatchPage(ctx context.Context, path string) (watchPage, error) {
	wp, err := c.readWatchPage(ctx, path, "")
	if err != nil || !wantsSignIn(wp.player) || c.cfg.WebCookies == nil {
		return wp, err
	}
	cookie := c.cfg.WebCookies()
	if cookie == "" {
		return wp, nil
	}
	if signed, err := c.readWatchPage(ctx, path, cookie); err == nil {
		return signed, nil
	}
	return wp, nil
}

func (c *Client) readWatchPage(ctx context.Context, path, cookie string) (watchPage, error) {
	htmlStr, err := c.fetchPageAs(ctx, path, cookie)
	if err != nil {
		return watchPage{}, err
	}
	wp := watchPage{html: htmlStr}
	wp.ytCfg, wp.ytCfgRaw = extractYTCfg(htmlStr)
	prRaw := extractJSONObject(htmlStr, "var ytInitialPlayerResponse = ")
	if prRaw == nil {
		prRaw = extractJSONObject(htmlStr, "ytInitialPlayerResponse = ")
	}
	if prRaw == nil {
		return watchPage{}, errors.New("yt: 未能在页面中找到视频播放数据")
	}
	if err := json.Unmarshal(prRaw, &wp.player); err != nil {
		return watchPage{}, fmt.Errorf("yt: parse playerResponse: %w", err)
	}
	return wp, nil
}

func populateWatchFromPlayer(sess *WatchSession, playerResp map[string]any) {
	id := sess.VideoID
	status := playability(playerResp)
	if status != "" && status != "OK" {
		reason := asString(getPath(playerResp, "playabilityStatus", "reason"))
		if reason == "" {
			reason = status
		}
		sess.PlayabilityErr = reason
		sess.NeedSignIn = wantsSignIn(playerResp)
	}

	vd := asMap(playerResp["videoDetails"])
	durSec := asInt(vd["lengthSeconds"])
	detail := VideoDetail{
		Video: Video{
			ID:           id,
			Title:        asString(vd["title"]),
			Author:       asString(vd["author"]),
			ChannelID:    asString(vd["channelId"]),
			Cover:        normalizeThumb(id, bestThumbnail(vd["thumbnail"])),
			DurationSec:  durSec,
			DurationText: formatDurationSec(durSec),
			IsLive:       vd["isLive"] == true,
		},
		FullDescription: asString(vd["shortDescription"]),
	}
	sess.IsLive = detail.IsLive
	sess.Detail = detail

	sd := asMap(playerResp["streamingData"])
	sess.ServerABRURL = asString(sd["serverAbrStreamingUrl"])
	sess.HLSManifestURL = asString(sd["hlsManifestUrl"])
	sess.Formats = parseFormats(sd)
	if cfgStr := asString(getPath(playerResp, "playerConfig", "mediaCommonConfig", "mediaUstreamerRequestConfig", "videoPlaybackUstreamerConfig")); cfgStr != "" {
		if b, derr := decodeBase64Flexible(cfgStr); derr == nil {
			sess.UstreamerConfig = b
		}
	}
	sess.Subtitles = parseCaptions(playerResp)
	sess.Loudness = audioConfigLoudness(asMap(getPath(playerResp, "playerConfig", "audioConfig")))
	// 160×90 frames, as Bilibili's: the level below is too small to read, the one above 3×3 a sheet.
	sess.Frames = media.StoryboardFrames(asString(getPath(playerResp, "storyboards", "playerStoryboardSpecRenderer", "spec")),
		time.Duration(durSec)*time.Second, 160)
}

// audioConfigLoudness reads a track's loudness from playerConfig.audioConfig,
// as in {"loudnessDb":0.99,"perceptualLoudnessDb":-13.01}: loudnessDb is
// relative to YouTube's -14 LUFS target, perceptualLoudnessDb is absolute.
func audioConfigLoudness(ac map[string]any) media.LoudnessMeta {
	if db, ok := ac["loudnessDb"].(float64); ok {
		return media.NewLoudnessMeta(-14+db, 0)
	}
	if lufs, ok := ac["perceptualLoudnessDb"].(float64); ok {
		return media.NewLoudnessMeta(lufs, 0)
	}
	return media.LoudnessMeta{}
}

// watchViaPlayer asks /player for id. ok is false when Watch should read
// the watch page instead; sess is then /player's bot check, if it was one,
// the answer to give should the watch page not load.
func (c *Client) watchViaPlayer(ctx context.Context, id string, sts int, jsURL string) (sess *WatchSession, ok bool) {
	playerResp, err := c.postInnerTube(ctx, "player", map[string]any{
		"videoId": id,
		"playbackContext": map[string]any{
			"contentPlaybackContext": map[string]any{
				"signatureTimestamp": sts,
			},
		},
	})
	if err != nil {
		return nil, false
	}
	c.mu.RLock()
	cver, vis := c.clientVersion, c.visitorData
	c.mu.RUnlock()
	sess = &WatchSession{
		VideoID:        id,
		ClientVersion:  cver,
		VisitorData:    vis,
		PlayerJSURL:    jsURL,
		DetailPending:  true,
		AccountPending: c.hasOAuth(),
	}
	populateWatchFromPlayer(sess, playerResp)
	if sess.PlayabilityErr == "" && (sess.ServerABRURL != "" || sess.HLSManifestURL != "") {
		sess.Detail.Chapters = parseChapters(nil, sess.Detail.FullDescription)
		return sess, true
	}
	if sess.NeedSignIn {
		// /player's bot check is not the watch page's: on the same exit the
		// anonymous watch page often still plays, web sign-in or not (#1071).
		sess.DetailPending = false
		sess.AccountPending = false
		return sess, false
	}
	// Stale signatureTimestamp or rejected /player payload: clear sts and fall back to /watch.
	c.mu.Lock()
	if c.sts == sts {
		c.sts = 0
	}
	c.mu.Unlock()
	return nil, false
}

// Watch fetches playback metadata for videoID. When signatureTimestamp is
// known from base.js, it calls /youtubei/v1/player directly (~15-60 KB JSON)
// and leaves sidebar/account details to WatchDetail; otherwise it falls back
// to /watch HTML. Neither path blocks playback on TV OAuth state.
func (c *Client) Watch(ctx context.Context, videoID string) (*WatchSession, error) {
	id := ExtractVideoID(videoID)
	if id == "" {
		return nil, fmt.Errorf("yt: 无效视频 ID %q", videoID)
	}

	c.mu.RLock()
	sts, jsURL := c.sts, c.playerJSURL
	c.mu.RUnlock()
	var botCheck *WatchSession
	if sts > 0 {
		sess, ok := c.watchViaPlayer(ctx, id, sts, jsURL)
		if ok {
			return sess, nil
		}
		botCheck = sess
	}

	wp, err := c.loadWatchPage(ctx, "/watch?v="+id+"&hl=zh-CN")
	if err != nil {
		if botCheck != nil {
			return botCheck, nil
		}
		return nil, err
	}
	htmlStr, ytCfg, playerResp := wp.html, wp.ytCfg, wp.player
	signing := c.pageSigning(htmlStr, ytCfg, wp.ytCfgRaw)

	var initData map[string]any
	if idRaw := extractJSONObject(htmlStr, "var ytInitialData = "); idRaw != nil {
		_ = json.Unmarshal(idRaw, &initData)
	}

	sess := &WatchSession{
		VideoID:        id,
		ClientVersion:  asString(ytCfg["INNERTUBE_CLIENT_VERSION"]),
		VisitorData:    asString(ytCfg["VISITOR_DATA"]),
		YTCfgRaw:       signing.YTCfgRaw,
		BgChallenge:    signing.BgChallenge,
		PlayerJSURL:    signing.PlayerJSURL,
		AccountPending: c.hasOAuth(),
	}
	if sess.ClientVersion == "" {
		sess.ClientVersion = defaultClientVersion
	} else {
		c.mu.Lock()
		c.clientVersion = sess.ClientVersion
		if sess.VisitorData != "" {
			c.visitorData = sess.VisitorData
		}
		if signing.PlayerJSURL != "" {
			c.playerJSURL = signing.PlayerJSURL
		}
		c.mu.Unlock()
	}

	populateWatchFromPlayer(sess, playerResp)
	if initData != nil {
		parseWatchInitialData(initData, &sess.Detail)
		sess.Detail.Chapters = parseChapters(initData, sess.Detail.FullDescription)
	}
	return sess, nil
}

// WatchDetail fetches the non-blocking watch page metadata (likes, channel
// subscriber count, chapters, related videos, comments token) via WEB /next
// and the signed-in account's liked/subscribed state via TV /next concurrently.
func (c *Client) WatchDetail(ctx context.Context, videoID, channelID string, needPage bool) (VideoDetail, error) {
	return c.watchDetail(ctx, videoID, channelID, "", needPage)
}

func (c *Client) WatchDetailInPlaylist(ctx context.Context, videoID, channelID, playlistID string) (VideoDetail, error) {
	return c.watchDetail(ctx, videoID, channelID, playlistID, true)
}

func (c *Client) watchDetail(ctx context.Context, videoID, channelID, playlistID string, needPage bool) (VideoDetail, error) {
	id := ExtractVideoID(videoID)
	if id == "" {
		return VideoDetail{}, fmt.Errorf("yt: 无效视频 ID %q", videoID)
	}
	needTV := c.hasOAuth()
	if !needPage && !needTV {
		return VideoDetail{}, nil
	}

	var (
		wg      sync.WaitGroup
		pageDoc map[string]any
		pageErr error
		tvDoc   map[string]any
	)
	nextBody := func() map[string]any {
		body := map[string]any{"videoId": id}
		if playlistID != "" {
			body["playlistId"] = playlistID
		}
		return body
	}
	if needPage {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pageDoc, pageErr = c.postInnerTube(ctx, "next", nextBody())
		}()
	}
	if needTV {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tvDoc, _ = c.postTVInnerTube(ctx, "next", nextBody())
		}()
	}
	wg.Wait()

	detail := VideoDetail{Video: Video{ID: id, ChannelID: channelID, PlaylistID: playlistID}}
	if pageDoc != nil {
		parseWatchInitialData(pageDoc, &detail)
		detail.Chapters = parseChapters(pageDoc, detail.FullDescription)
	}
	if tvDoc != nil {
		if playlistID != "" {
			// The TV request carries the signed-in account's personalized mix.
			if list := parseTVPlaylist(tvDoc, playlistID); len(list.Items) > 0 {
				detail.Playlist = list
			}
		}
		detail.Liked = tvLiked(tvDoc, id)
		detail.Subscribed = tvSubscribed(tvDoc, detail.ChannelID)
	}
	if pageDoc == nil && tvDoc == nil && pageErr != nil {
		return VideoDetail{}, pageErr
	}
	return detail, nil
}

func (c *Client) Comments(ctx context.Context, token string) (CommentPage, error) {
	if strings.TrimSpace(token) == "" {
		return CommentPage{}, nil
	}
	doc, err := c.postInnerTube(ctx, "next", map[string]any{"continuation": token})
	if err != nil {
		return CommentPage{}, err
	}
	return parseCommentsResponse(doc), nil
}

// Channel returns a channel's uploads (its 视频 tab), with whether the
// account follows it on the first page.
func (c *Client) Channel(ctx context.Context, channelID, continuation string) (ChannelInfo, error) {
	info, err := c.ChannelTab(ctx, channelID, ChannelVideos, continuation)
	if err != nil {
		return ChannelInfo{}, err
	}
	if continuation == "" && c.hasOAuth() {
		if tv, err := c.postTVInnerTube(ctx, "browse", map[string]any{"browseId": channelID}); err == nil {
			info.Subscribed = tvSubscribed(tv, channelID)
		}
	}
	return info, nil
}

// tvLiked reads the account's like of videoID from a TVHTML5 next response.
func tvLiked(doc map[string]any, videoID string) bool {
	for _, b := range findAll(doc, "likeButtonRenderer") {
		if asString(getPath(b, "target", "videoId")) == videoID {
			return asString(b["likeStatus"]) == "LIKE"
		}
	}
	return false
}

// tvSubscribed reads whether the account follows channelID from a TVHTML5
// next or browse response.
func tvSubscribed(doc map[string]any, channelID string) bool {
	for _, b := range findAll(doc, "subscribeButtonRenderer") {
		if asString(b["channelId"]) == channelID {
			return b["subscribed"] == true
		}
	}
	return false
}

// findAll returns every object stored under key anywhere in node.
func findAll(node any, key string) []map[string]any {
	var out []map[string]any
	var walk func(any)
	walk = func(n any) {
		switch x := n.(type) {
		case map[string]any:
			for k, v := range x {
				if k == key {
					if m := asMap(v); m != nil {
						out = append(out, m)
					}
				}
				walk(v)
			}
		case []any:
			for _, v := range x {
				walk(v)
			}
		}
	}
	walk(node)
	return out
}

const (
	iosClientVersion = "20.10.4"
	iosUA            = "com.google.ios.youtube/20.10.4 (iPhone16,2; U; CPU iOS 18_3_2 like Mac OS X;)"
)

func (c *Client) tryFetchSubtitleURL(ctx context.Context, baseURL, ua string) []SubtitleCue {
	if strings.TrimSpace(baseURL) == "" {
		return nil
	}
	for _, fmtParam := range []string{"json3", "vtt"} {
		u := baseURL
		if strings.Contains(u, "?") {
			u += "&fmt=" + fmtParam
		} else {
			u += "?fmt=" + fmtParam
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", ua)
		resp, err := c.http.Do(req)
		if err != nil {
			continue
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if rerr != nil || resp.StatusCode != http.StatusOK || len(body) == 0 {
			continue
		}
		if fmtParam == "json3" {
			if cues := parseJSON3Subtitles(body); len(cues) > 0 {
				return cues
			}
		} else {
			vttCues := tiktok.ParseWebVTT(string(body))
			if len(vttCues) > 0 {
				out := make([]SubtitleCue, len(vttCues))
				for i, vc := range vttCues {
					out[i] = SubtitleCue{Start: vc.Start, End: vc.End, Text: vc.Text}
				}
				return out
			}
		}
	}
	return nil
}

func (c *Client) fetchIOSCaptionTracks(ctx context.Context, videoID string) []SubtitleTrack {
	if videoID == "" {
		return nil
	}
	payload := map[string]any{
		"videoId": videoID,
		"context": map[string]any{
			"client": map[string]any{
				"clientName":    "IOS",
				"clientVersion": iosClientVersion,
				"hl":            "en",
				"gl":            "US",
			},
		},
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/youtubei/v1/player?prettyPrint=false", bytes.NewReader(rawBody))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", iosUA)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil
	}
	return parseCaptions(doc)
}

// FetchAdvertisedSubtitles reads exactly the supplied track and never invokes
// the multi-client fallback used by FetchSubtitles.
func (c *Client) FetchAdvertisedSubtitles(ctx context.Context, track SubtitleTrack) ([]SubtitleCue, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(track.BaseURL) == "" {
		return nil, nil
	}
	cues := c.tryFetchSubtitleURL(ctx, track.BaseURL, DefaultUA)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(cues) == 0 {
		return nil, errors.New("yt: 无法读取所选字幕轨")
	}
	return cues, nil
}

func (c *Client) FetchSubtitles(ctx context.Context, track SubtitleTrack) ([]SubtitleCue, error) {
	if strings.TrimSpace(track.BaseURL) == "" {
		return nil, nil
	}
	if cues := c.tryFetchSubtitleURL(ctx, track.BaseURL, DefaultUA); len(cues) > 0 {
		return cues, nil
	}
	// WEB timedtext URLs carrying exp=xpe return HTTP 200 with an empty body
	// without a caption-bound PO token; IOS InnerTube player returns open
	// timedtext URLs with full JSON3/WebVTT payloads.
	if uObj, err := url.Parse(track.BaseURL); err == nil {
		if vid := ExtractVideoID(uObj.Query().Get("v")); vid != "" {
			iosTracks := c.fetchIOSCaptionTracks(ctx, vid)
			var picked *SubtitleTrack
			for i := range iosTracks {
				if strings.EqualFold(iosTracks[i].Lang, track.Lang) && iosTracks[i].Auto == track.Auto {
					picked = &iosTracks[i]
					break
				}
			}
			if picked == nil {
				for i := range iosTracks {
					if strings.EqualFold(iosTracks[i].Lang, track.Lang) {
						picked = &iosTracks[i]
						break
					}
				}
			}
			if picked == nil && len(iosTracks) > 0 {
				picked = &iosTracks[0]
			}
			if picked != nil {
				if cues := c.tryFetchSubtitleURL(ctx, picked.BaseURL, iosUA); len(cues) > 0 {
					return cues, nil
				}
			}
		}
	}
	return nil, errors.New("yt: 无法获取字幕内容")
}

func (c *Client) SetLiked(ctx context.Context, videoID string, like bool) error {
	if !c.HasSession() {
		return ErrNeedLogin
	}
	ep := "like/like"
	if !like {
		ep = "like/removelike"
	}
	_, err := c.postAuthInnerTube(ctx, ep, map[string]any{
		"target": map[string]any{"videoId": videoID},
	})
	return err
}

func (c *Client) SetSubscribed(ctx context.Context, channelID string, subscribe bool) error {
	if !c.HasSession() {
		return ErrNeedLogin
	}
	ep := "subscription/subscribe"
	if !subscribe {
		ep = "subscription/unsubscribe"
	}
	_, err := c.postAuthInnerTube(ctx, ep, map[string]any{
		"channelIds": []string{channelID},
	})
	return err
}

// Logout signs the active account out and forgets it; another saved
// account, if any, takes its place.
func (c *Client) Logout() error {
	c.mu.RLock()
	id := c.activeID
	c.mu.RUnlock()
	if id != "" {
		return c.RemoveAccount(id)
	}
	c.mu.Lock()
	c.replaceSessionLocked(persistedSession{})
	c.mu.Unlock()
	return c.saveSession()
}

func parseAccountFromDoc(doc map[string]any) Account {
	var acc Account
	var firstItem Account
	var walk func(node any)
	walk = func(node any) {
		switch x := node.(type) {
		case map[string]any:
			if hdr := asMap(x["activeAccountHeaderRenderer"]); hdr != nil {
				acc.Name = textOf(hdr["accountName"])
				acc.Handle = textOf(hdr["channelHandle"])
				acc.Avatar = bestThumbnail(hdr["accountPhoto"])
			}
			for _, key := range []string{"accountItem", "accountItemRenderer"} {
				if item := asMap(x[key]); item != nil {
					cand := Account{
						Name:   textOf(item["accountName"]),
						Handle: textOf(item["channelHandle"]),
						Avatar: bestThumbnail(item["accountPhoto"]),
					}
					if cand.Handle == "" {
						cand.Handle = textOf(item["accountByline"])
					}
					if cand.Name != "" {
						if firstItem.Name == "" {
							firstItem = cand
						}
						if item["isSelected"] == true && acc.Name == "" {
							acc = cand
						}
					}
				}
			}
			if acc.ChannelID == "" {
				if bid := asString(getPath(x, "navigationEndpoint", "browseEndpoint", "browseId")); strings.HasPrefix(bid, "UC") {
					acc.ChannelID = bid
				}
			}
			for _, v := range x {
				walk(v)
			}
		case []any:
			for _, it := range x {
				walk(it)
			}
		}
	}
	walk(doc)
	if acc.Name == "" {
		acc = firstItem
	}
	return acc
}

func (c *Client) Account(ctx context.Context) (Account, error) {
	tok, gen := c.oauthSession()
	if !hasOAuthSession(tok) {
		return Account{}, ErrNeedLogin
	}
	return c.accountForSession(ctx, gen, true)
}

func (c *Client) accountForSession(ctx context.Context, gen uint64, retryUnauthorized bool) (Account, error) {
	// Both profile endpoints and their 401 retries belong to the initiating login.
	accessToken := func(ctx context.Context, forceRefresh bool) (string, error) {
		if forceRefresh && !retryUnauthorized {
			return "", ErrNeedLogin
		}
		tok, currentGen := c.oauthSession()
		if currentGen != gen {
			return "", ErrNeedLogin
		}
		return c.accessTokenForSession(ctx, forceRefresh, tok, gen)
	}
	var acc Account
	if doc, err := c.postTVWithToken(ctx, "account/accounts_list", map[string]any{}, accessToken); err == nil {
		acc = parseAccountFromDoc(doc)
	}
	if acc.Name == "" {
		if doc, err := c.postTVWithToken(ctx, "account/account_menu", map[string]any{"deviceTheme": "DEVICE_THEME_SUPPORTED"}, accessToken); err == nil {
			acc = parseAccountFromDoc(doc)
		}
	}
	c.mu.Lock()
	if c.sessionGen != gen {
		c.mu.Unlock()
		return Account{}, ErrNeedLogin
	}
	if acc.Name == "" {
		cached := c.session.Account
		c.mu.Unlock()
		if cached.Name != "" {
			return cached, nil
		}
		return Account{}, ErrNeedLogin
	}
	c.session.Account = acc
	c.mu.Unlock()
	_ = c.saveSession()
	return acc, nil
}

func (c *Client) Image(ctx context.Context, rawURL string) ([]byte, error) {
	u := strings.TrimSpace(rawURL)
	if strings.HasPrefix(u, "//") {
		u = "https:" + u
	}
	if u == "" {
		return nil, errors.New("yt: empty image url")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUA)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("yt: image HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxImageBytes))
}

func (c *Client) FetchText(ctx context.Context, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", DefaultUA)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("yt: fetch %s HTTP %d", rawURL, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes))
	return string(b), err
}

const (
	waaAPIKey     = "AIzaSyDyT5W0Jh49F30Pqqtyfdf7pDLFKLJoAnw"
	waaRequestKey = "O43z0dpjhgX20SCx4KAo"
)

// WaaCreate fetches a BotGuard challenge from YouTube's WAA endpoint when the
// watch page did not embed one inline.
func (c *Client) WaaCreate(ctx context.Context) (*BotGuardChallenge, error) {
	u := c.baseURL + "/api/jnn/v1/Create"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(`["`+waaRequestKey+`"]`))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json+protobuf")
	req.Header.Set("x-goog-api-key", waaAPIKey)
	req.Header.Set("x-user-agent", "grpc-web-javascript/0.1")
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Origin", defaultBaseURL)
	req.Header.Set("Referer", defaultBaseURL+"/")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("yt: WAA Create HTTP %d", resp.StatusCode)
	}
	var raw []any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	var data []any
	if len(raw) > 1 {
		if scrambled, ok := raw[1].(string); ok && scrambled != "" {
			if buf, derr := decodeBase64Flexible(scrambled); derr == nil && len(buf) > 0 {
				for i := range buf {
					buf[i] += 97
				}
				_ = json.Unmarshal(buf, &data)
			}
		}
	}
	if len(data) == 0 && len(raw) > 0 {
		data = asSlice(raw[0])
	}
	if len(data) < 6 {
		return nil, errors.New("yt: invalid WAA Create payload")
	}
	ch := &BotGuardChallenge{
		Program:    asString(data[4]),
		GlobalName: asString(data[5]),
	}
	for _, s := range asSlice(data[1]) {
		if str, ok := s.(string); ok && str != "" {
			ch.InterpreterJS = str
			break
		}
	}
	for _, s := range asSlice(data[2]) {
		if str, ok := s.(string); ok && str != "" {
			if strings.HasPrefix(str, "//") {
				str = "https:" + str
			}
			ch.InterpreterURL = str
			break
		}
	}
	if ch.Program == "" || ch.GlobalName == "" {
		return nil, errors.New("yt: WAA Create missing program/globalName")
	}
	return ch, nil
}

// WaaGenerateIT exchanges a BotGuard VM snapshot response for a long-lived
// integrityToken (typically 12h TTL) used by WebPoMinter to mint video poTokens.
// userAgent is navigator.userAgent of the page the snapshot ran in: YouTube
// checks the two agree, and poTokens minted under a mismatched one are only
// trusted for about a minute of a video.
func (c *Client) WaaGenerateIT(ctx context.Context, botguardResp, userAgent string) (integrityToken string, ttlSecs int, err error) {
	payload, _ := json.Marshal([]string{waaRequestKey, botguardResp})
	u := c.baseURL + "/api/jnn/v1/GenerateIT"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(payload))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json+protobuf")
	req.Header.Set("x-goog-api-key", waaAPIKey)
	req.Header.Set("x-user-agent", "grpc-web-javascript/0.1")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Origin", defaultBaseURL)
	req.Header.Set("Referer", defaultBaseURL+"/")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("yt: WAA GenerateIT HTTP %d", resp.StatusCode)
	}
	var arr []any
	if err := json.Unmarshal(body, &arr); err != nil || len(arr) == 0 {
		return "", 0, errors.New("yt: invalid WAA GenerateIT payload")
	}
	tok := asString(arr[0])
	if tok == "" {
		return "", 0, errors.New("yt: empty integrityToken")
	}
	ttl := 3600
	if len(arr) > 1 {
		if t := asInt(arr[1]); t > 60 {
			ttl = t
		}
	}
	return tok, ttl, nil
}
