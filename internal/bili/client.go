package bili

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/media"
)

const (
	// DefaultUA intentionally uses pure Chrome without an "Edg/" brand suffix,
	// which triggers elevated -352 risk-control responses on Bilibili Web APIs.
	DefaultUA          = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	defaultBaseURL     = "https://api.bilibili.com"
	defaultAppBaseURL  = "https://app.bilibili.com"
	defaultLiveBaseURL = "https://api.live.bilibili.com"
	defaultSugURL      = "https://s.search.bilibili.com"
	defaultReferer     = "https://www.bilibili.com/"
	liveReferer        = "https://live.bilibili.com/"
	searchReferer      = "https://search.bilibili.com/"

	riskCodeRateLimit = -412
	riskCodeBlocked   = -352
	riskCodeForbidden = -403
	regionEndCode     = 62013

	maxJSONBodyBytes  = 8 << 20
	maxImageBodyBytes = 16 << 20
	maxSegBodyBytes   = 8 << 20
	dmSegmentSeconds  = 360
	dmMaxSegments     = 60   // six hours: the whole of any film or episode
	dmMaxPerSegment   = 3000 // each six minutes its own share, so a busy start never crowds out the rest
)

// mediaHostTimeout bounds each wait on one CDN host: connecting, the TLS
// handshake and the response's headers. Two dead hosts and a live third fit
// in the player's 12 s per stream; Windows resends a lost SYN at 3 s.
const mediaHostTimeout = 5 * time.Second

var htmlTagPattern = regexp.MustCompile(`<[^>]+>`)

// Client calls Bilibili's public and authenticated Web APIs over pure Go net/http.
type Client struct {
	cfg         Config
	http        *http.Client
	mediaHTTP   *http.Client
	baseURL     string
	appBaseURL  string
	liveBaseURL string
	suggestURL  string
	passportURL string
	webURL      string

	mu        sync.RWMutex
	pgcConds  map[int][]PGCFilterGroup
	buvid3    string
	buvid4    string
	session   Session
	activeMID string
	accounts  []SavedAccount
	wbiKey    string
	wbiAt     time.Time
	buvidMu   sync.Mutex
	wbiMu     sync.Mutex

	appAuthMu  sync.Mutex // one Web-to-App token exchange at a time
	appAuthMID string     // account of the last exchange attempt
	appAuthAt  time.Time

	// Test hooks.
	nowFn     func() time.Time
	backoffFn func(ctx context.Context, attempt int) error
}

// New creates a new Bilibili Web API client.
func New(cfg Config) *Client {
	hc := cfg.HTTPClient
	var mediaHC *http.Client
	if hc == nil {
		tr := &http.Transport{
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			ResponseHeaderTimeout: 15 * time.Second,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       60 * time.Second,
		}
		if !cfg.Direct {
			tr.Proxy = http.ProxyFromEnvironment
		}
		hc = &http.Client{
			Transport: tr,
			Timeout:   20 * time.Second,
		}
		// Media streaming uses no whole-request Timeout so long videos can stream
		// continuously through the loopback proxy (which applies per-read idle timeouts).
		mtr := tr.Clone()
		mtr.DialContext = (&net.Dialer{Timeout: mediaHostTimeout, KeepAlive: 30 * time.Second}).DialContext
		mtr.TLSHandshakeTimeout = mediaHostTimeout
		mtr.ResponseHeaderTimeout = mediaHostTimeout
		mediaHC = &http.Client{Transport: mtr}
	} else {
		mediaHC = hc
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = defaultBaseURL
	}
	sug := strings.TrimRight(strings.TrimSpace(cfg.SuggestURL), "/")
	if sug == "" {
		sug = defaultSugURL
	}
	passport := strings.TrimRight(strings.TrimSpace(cfg.PassportURL), "/")
	if passport == "" {
		passport = defaultPassportURL
	}
	web := strings.TrimRight(strings.TrimSpace(cfg.WebURL), "/")
	if web == "" {
		web = defaultWebURL
	}
	liveBase := strings.TrimRight(strings.TrimSpace(cfg.LiveBaseURL), "/")
	if liveBase == "" {
		liveBase = defaultLiveBaseURL
	}
	appBase := strings.TrimRight(strings.TrimSpace(cfg.AppBaseURL), "/")
	if appBase == "" {
		if strings.TrimSpace(cfg.BaseURL) != "" {
			appBase = base
		} else {
			appBase = defaultAppBaseURL
		}
	}
	c := &Client{
		cfg:         cfg,
		http:        hc,
		mediaHTTP:   mediaHC,
		baseURL:     base,
		appBaseURL:  appBase,
		liveBaseURL: liveBase,
		suggestURL:  sug,
		passportURL: passport,
		webURL:      web,
	}
	c.loadSavedDevice()
	c.loadSavedSession()
	return c
}

func (c *Client) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *Client) sleepBackoff(ctx context.Context, attempt int) error {
	if c.backoffFn != nil {
		return c.backoffFn(ctx, attempt)
	}
	d := time.Duration(attempt) * 1500 * time.Millisecond
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) cookieHeader(ctx context.Context) string {
	c.mu.RLock()
	sess := c.session
	c.mu.RUnlock()
	return c.cookieHeaderForSession(ctx, sess)
}

func (c *Client) deviceCookieHeader(ctx context.Context) string {
	return c.cookieHeaderForSession(ctx, Session{})
}

func (c *Client) cookieHeaderForSession(ctx context.Context, sess Session) string {
	b3, b4 := c.ensureBuvid(ctx)
	return buildCookieHeader(b3, b4, sess)
}

func buildCookieHeader(b3, b4 string, sess Session) string {
	var parts []string
	if b3 != "" {
		parts = append(parts, "buvid3="+b3)
	}
	if b4 != "" {
		parts = append(parts, "buvid4="+b4)
	}
	if sess.SESSDATA != "" {
		parts = append(parts, "SESSDATA="+sess.SESSDATA)
	}
	if sess.BiliJCT != "" {
		parts = append(parts, "bili_jct="+sess.BiliJCT)
	}
	if sess.DedeUserID != "" {
		parts = append(parts, "DedeUserID="+sess.DedeUserID)
	}
	if sess.DedeUserIDMd5 != "" {
		parts = append(parts, "DedeUserID__ckMd5="+sess.DedeUserIDMd5)
	}
	if sess.SID != "" {
		parts = append(parts, "sid="+sess.SID)
	}
	if sess.BNut != "" {
		parts = append(parts, "b_nut="+sess.BNut)
	}
	return strings.Join(parts, "; ")
}

type apiEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Msg     string          `json:"msg"`
	Data    json.RawMessage `json:"data"`
}

func (e apiEnvelope) errText() string {
	if s := strings.TrimSpace(e.Message); s != "" && s != "0" {
		return s
	}
	return strings.TrimSpace(e.Msg)
}

type apiError struct {
	Code    int
	Message string
	// Voucher marks Bilibili's risk-control challenge: code 0 whose data is
	// only {"v_voucher": "voucher_..."} instead of the requested payload.
	Voucher bool
}

func (e *apiError) Error() string {
	if e.Voucher {
		return "触发B站风控验证（v_voucher），请稍后重试"
	}
	switch e.Code {
	case riskCodeRateLimit:
		return "当前网络请求过于频繁（B站限流 -412），请稍候再试"
	case riskCodeBlocked:
		return "触发B站访问风控（-352），请稍后重试"
	case -101:
		return "登录状态已失效，请重新扫码登录"
	case -404:
		return "该视频或剧集不存在，或暂未开放观看"
	case -10403:
		if e.Message != "" {
			return "暂无法观看（地区或大会员限制）：" + e.Message
		}
		return "该剧集受地区版权或大会员限制，当前无法播放"
	}
	if e.Message != "" {
		return fmt.Sprintf("B站接口错误 (%d)：%s", e.Code, e.Message)
	}
	return fmt.Sprintf("B站接口错误 (%d)", e.Code)
}

func (c *Client) doRawJSON(ctx context.Context, endpoint string, query map[string]string, referer, cookie string, dst any) error {
	u := endpoint
	if query["w_rid"] != "" {
		u += "?" + wbiEncodeQuery(query)
	} else if len(query) > 0 {
		// WBI strips parentheses, including the upper bound of PGC year ranges.
		values := make(url.Values, len(query))
		for k, v := range query {
			values.Set(k, v)
		}
		u += "?" + values.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBodyBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusPreconditionFailed {
		return &apiError{Code: riskCodeRateLimit}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "<") {
		return &apiError{Code: riskCodeBlocked, Message: "返回了验证页面"}
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("解析响应失败：%w", err)
	}
	return nil
}

// getAPI fetches a Bilibili JSON API on baseURL with optional WBI signing,
// -412 backoff retry, and single WBI key refresh retry on -352/-403.
func (c *Client) getAPI(ctx context.Context, path string, params map[string]string, sign bool, referer string) (json.RawMessage, int, error) {
	return c.getAPIAt(ctx, c.baseURL, path, params, sign, referer)
}

func (c *Client) getAPIAt(ctx context.Context, host, path string, params map[string]string, sign bool, referer string) (json.RawMessage, int, error) {
	return c.getAPIAtWithCookie(ctx, host, path, params, sign, referer, c.cookieHeader(ctx))
}

func (c *Client) getAPIAtWithCookie(ctx context.Context, host, path string, params map[string]string, sign bool, referer, cookie string) (json.RawMessage, int, error) {
	if referer == "" {
		referer = defaultReferer
	}
	refreshedWBI := false

	for attempt := 0; attempt <= 2; attempt++ {
		q := params
		if sign {
			mixin, err := c.ensureWBI(ctx, refreshedWBI)
			if err != nil {
				return nil, -1, err
			}
			q = SignWBI(params, mixin, c.now())
		}
		var env apiEnvelope
		err := c.doRawJSON(ctx, host+path, q, referer, cookie, &env)
		if err != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				if ae.Code == riskCodeRateLimit && attempt < 2 {
					if serr := c.sleepBackoff(ctx, attempt+1); serr != nil {
						return nil, riskCodeRateLimit, serr
					}
					continue
				}
				return nil, ae.Code, err
			}
			return nil, -1, err
		}
		if env.Code == 0 && isVoucherChallenge(env.Data) {
			if attempt < 2 {
				continue
			}
			return nil, riskCodeBlocked, &apiError{Code: riskCodeBlocked, Voucher: true}
		}
		if env.Code == 0 {
			return env.Data, 0, nil
		}
		if env.Code == riskCodeRateLimit && attempt < 2 {
			if serr := c.sleepBackoff(ctx, attempt+1); serr != nil {
				return nil, env.Code, serr
			}
			continue
		}
		if sign && !refreshedWBI && (env.Code == riskCodeBlocked || env.Code == riskCodeForbidden) {
			refreshedWBI = true
			continue
		}
		return env.Data, env.Code, &apiError{Code: env.Code, Message: env.errText()}
	}
	return nil, riskCodeRateLimit, &apiError{Code: riskCodeRateLimit}
}

// isVoucherChallenge reports whether data is exactly {"v_voucher": "..."}.
func isVoucherChallenge(data json.RawMessage) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil || len(obj) != 1 {
		return false
	}
	var v string
	return json.Unmarshal(obj["v_voucher"], &v) == nil && v != ""
}

// searchType calls /x/web-interface/wbi/search/type. When the device cookie
// keeps drawing a v_voucher challenge, it retries once without cookies: search
// is public, and anonymous requests are not challenged.
func (c *Client) searchType(ctx context.Context, params map[string]string) (json.RawMessage, error) {
	const path = "/x/web-interface/wbi/search/type"
	data, _, err := c.getAPI(ctx, path, params, true, searchReferer)
	var ae *apiError
	if errors.As(err, &ae) && ae.Voucher {
		data, _, err = c.getAPIAtWithCookie(ctx, c.baseURL, path, params, true, searchReferer, "")
	}
	return data, err
}

// postAPI sends an authenticated x-www-form-urlencoded POST request to a
// Bilibili JSON API, automatically injecting csrf from the active session.
func (c *Client) postAPI(ctx context.Context, path string, form url.Values, referer string) (json.RawMessage, int, error) {
	if referer == "" {
		referer = defaultReferer
	}
	cookie := c.cookieHeader(ctx)
	csrf := c.csrfToken()
	if form == nil {
		form = url.Values{}
	}
	if csrf != "" && form.Get("csrf") == "" {
		form.Set("csrf", csrf)
	}
	encoded := form.Encode()

	for attempt := 0; attempt <= 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, strings.NewReader(encoded))
		if err != nil {
			return nil, -1, err
		}
		req.Header.Set("User-Agent", DefaultUA)
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Referer", referer)
		req.Header.Set("Origin", defaultWebURL)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, -1, err
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxJSONBodyBytes))
		resp.Body.Close()
		if rerr != nil {
			return nil, -1, rerr
		}
		if resp.StatusCode == http.StatusPreconditionFailed {
			if attempt < 2 {
				if serr := c.sleepBackoff(ctx, attempt+1); serr != nil {
					return nil, riskCodeRateLimit, serr
				}
				continue
			}
			return nil, riskCodeRateLimit, &apiError{Code: riskCodeRateLimit}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, -1, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		var env apiEnvelope
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, -1, fmt.Errorf("解析响应失败：%w", err)
		}
		if env.Code == 0 {
			return env.Data, 0, nil
		}
		if env.Code == riskCodeRateLimit && attempt < 2 {
			if serr := c.sleepBackoff(ctx, attempt+1); serr != nil {
				return nil, env.Code, serr
			}
			continue
		}
		return env.Data, env.Code, &apiError{Code: env.Code, Message: env.errText()}
	}
	return nil, riskCodeRateLimit, &apiError{Code: riskCodeRateLimit}
}

// Recommend fetches Bilibili's original Web homepage recommendation feed.
func (c *Client) Recommend(ctx context.Context, freshIdx int) ([]Video, error) {
	if freshIdx < 1 {
		freshIdx = 1
	}
	params := map[string]string{
		"version":      "1",
		"feed_version": "V8",
		"homepage_ver": "1",
		"ps":           "20",
		"fresh_idx":    itoa(freshIdx),
		"brush":        itoa(freshIdx),
		"fresh_type":   "4",
	}
	data, _, err := c.getAPI(ctx, "/x/web-interface/wbi/index/top/feed/rcmd", params, true, defaultReferer)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Item []rawVideo `json:"item"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]Video, 0, len(payload.Item))
	for _, it := range payload.Item {
		if it.Goto != "" && it.Goto != "av" {
			continue
		}
		v := it.toVideo()
		if v.BVID == "" || v.Title == "" {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// RegionFeed fetches a v2 partition feed (e.g. 1005 动画, 1020 美食).
func (c *Client) RegionFeed(ctx context.Context, tid int, page int) ([]Video, bool, error) {
	if page < 1 {
		page = 1
	}
	params := map[string]string{
		"display_id":  itoa(page),
		"request_cnt": "20",
		"from_region": itoa(tid),
		"device":      "web",
		"plat":        "30",
	}
	data, code, err := c.getAPI(ctx, "/x/web-interface/region/feed/rcmd", params, false, defaultReferer)
	if code == regionEndCode {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var payload struct {
		Archives []rawVideo `json:"archives"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, err
	}
	out := make([]Video, 0, len(payload.Archives))
	for _, it := range payload.Archives {
		v := it.toVideo()
		if v.BVID == "" || v.Title == "" {
			continue
		}
		out = append(out, v)
	}
	return out, len(out) > 0, nil
}

// Popular fetches Bilibili's hot videos feed (/x/web-interface/popular).
func (c *Client) Popular(ctx context.Context, page int) ([]Video, bool, error) {
	if page < 1 {
		page = 1
	}
	params := map[string]string{
		"pn": itoa(page),
		"ps": "20",
	}
	data, _, err := c.getAPI(ctx, "/x/web-interface/popular", params, false, defaultReferer)
	if err != nil {
		return nil, false, err
	}
	var payload struct {
		List   []rawVideo `json:"list"`
		NoMore bool       `json:"no_more"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, err
	}
	out := make([]Video, 0, len(payload.List))
	for _, it := range payload.List {
		v := it.toVideo()
		if v.BVID == "" || v.Title == "" {
			continue
		}
		out = append(out, v)
	}
	return out, !payload.NoMore && len(out) > 0, nil
}

// Ranking sends the web channel's tid (RankCategories.ID) as rid, or 0 for 全站.
func (c *Client) Ranking(ctx context.Context, rid int) ([]Video, error) {
	params := map[string]string{
		"rid":  itoa(rid),
		"type": "all",
	}
	data, _, err := c.getAPI(ctx, "/x/web-interface/ranking/v2", params, true, defaultReferer)
	if err != nil {
		return nil, err
	}
	var payload struct {
		List []rawVideo `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]Video, 0, len(payload.List))
	for _, it := range payload.List {
		v := it.toVideo()
		if v.BVID == "" || v.Title == "" {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// Search queries Bilibili videos by keyword.
func (c *Client) Search(ctx context.Context, keyword string, page int) ([]Video, bool, error) {
	return c.SearchWithOrder(ctx, keyword, page, SearchDefault)
}

// SearchWithOrder asks Bilibili to sort the full result set before paging.
func (c *Client) SearchWithOrder(ctx context.Context, keyword string, page int, order SearchOrder) ([]Video, bool, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, false, nil
	}
	if page < 1 {
		page = 1
	}
	params := map[string]string{
		"search_type": "video",
		"order":       string(order),
		"keyword":     keyword,
		"page":        itoa(page),
	}
	data, err := c.searchType(ctx, params)
	if err != nil {
		return nil, false, err
	}
	if len(data) == 0 || string(data) == "null" {
		return nil, false, nil
	}
	var payload struct {
		NumPages   flexInt64 `json:"numPages"`
		NumResults flexInt64 `json:"numResults"`
		Page       flexInt64 `json:"page"`
		Result     []struct {
			AID         flexInt64 `json:"aid"`
			BVID        string    `json:"bvid"`
			Title       string    `json:"title"`
			Pic         string    `json:"pic"`
			Author      string    `json:"author"`
			MID         flexInt64 `json:"mid"`
			Upic        string    `json:"upic"`
			Duration    string    `json:"duration"`
			PubDate     flexInt64 `json:"pubdate"`
			Play        flexInt64 `json:"play"`
			VideoReview flexInt64 `json:"video_review"`
			Danmaku     flexInt64 `json:"danmaku"`
			Favorites   flexInt64 `json:"favorites"`
			Like        flexInt64 `json:"like"`
			Description string    `json:"description"`
			TypeName    string    `json:"typename"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, err
	}
	out := make([]Video, 0, len(payload.Result))
	for _, it := range payload.Result {
		if it.BVID == "" {
			continue
		}
		dm := int64(it.Danmaku)
		if dm == 0 {
			dm = int64(it.VideoReview)
		}
		var pub time.Time
		if it.PubDate > 0 {
			pub = time.Unix(int64(it.PubDate), 0)
		}
		out = append(out, Video{
			AID:      int64(it.AID),
			BVID:     it.BVID,
			Title:    cleanHTMLText(it.Title),
			Cover:    NormalizeImageURL(it.Pic),
			Duration: parseClockDuration(it.Duration),
			PubDate:  pub,
			Owner: Author{
				MID:    int64(it.MID),
				Name:   strings.TrimSpace(it.Author),
				Avatar: NormalizeImageURL(it.Upic),
			},
			Stat: Stat{
				View:     int64(it.Play),
				Danmaku:  dm,
				Favorite: int64(it.Favorites),
				Like:     int64(it.Like),
			},
			Desc:  cleanHTMLText(it.Description),
			TName: strings.TrimSpace(it.TypeName),
		})
	}
	hasMore := len(out) > 0 && (payload.NumPages == 0 || page < int(payload.NumPages))
	return out, hasMore, nil
}

// Suggest fetches search autocomplete terms for term.
func (c *Client) Suggest(ctx context.Context, term string) ([]string, error) {
	term = strings.TrimSpace(term)
	if term == "" {
		return nil, nil
	}
	cookie := c.cookieHeader(ctx)
	var resp struct {
		Code   int `json:"code"`
		Result struct {
			Tag []struct {
				Value string `json:"value"`
				Term  string `json:"term"`
			} `json:"tag"`
		} `json:"result"`
	}
	if err := c.doRawJSON(ctx, c.suggestURL+"/main/suggest", map[string]string{"term": term}, searchReferer, cookie, &resp); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(resp.Result.Tag))
	seen := make(map[string]bool, len(resp.Result.Tag))
	for _, t := range resp.Result.Tag {
		w := strings.TrimSpace(t.Value)
		if w == "" {
			w = strings.TrimSpace(t.Term)
		}
		if w == "" || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out, nil
}

// HotSearch fetches trending Bilibili search keywords.
func (c *Client) HotSearch(ctx context.Context) ([]HotWord, error) {
	data, _, err := c.getAPI(ctx, "/x/web-interface/wbi/search/square", map[string]string{"limit": "10"}, true, searchReferer)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Trending struct {
			List []struct {
				Keyword  string `json:"keyword"`
				ShowName string `json:"show_name"`
			} `json:"list"`
		} `json:"trending"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]HotWord, 0, len(payload.Trending.List))
	for _, it := range payload.Trending.List {
		kw := strings.TrimSpace(it.Keyword)
		show := strings.TrimSpace(it.ShowName)
		if kw == "" {
			kw = show
		}
		if show == "" {
			show = kw
		}
		if kw == "" {
			continue
		}
		out = append(out, HotWord{Keyword: kw, ShowName: show})
	}
	return out, nil
}

// VideoDetail fetches video metadata, multi-part pages, UGC season info and
// the video's tags. Tags load alongside the view and are left empty when
// their request fails: a video plays without them.
func (c *Client) VideoDetail(ctx context.Context, bvid string) (VideoDetail, error) {
	bvid = strings.TrimSpace(bvid)
	if bvid == "" {
		return VideoDetail{}, errors.New("bili: empty bvid")
	}
	ref := "https://www.bilibili.com/video/" + bvid + "/"
	tagsCh := make(chan []string, 1)
	go func() { tagsCh <- c.videoTags(ctx, bvid, ref) }()
	data, _, err := c.getAPI(ctx, "/x/web-interface/wbi/view", map[string]string{"bvid": bvid}, true, ref)
	if err != nil {
		return VideoDetail{}, err
	}
	var payload struct {
		rawVideo
		rawEpisodeLink
		Pages []struct {
			CID       int64  `json:"cid"`
			Page      int    `json:"page"`
			Part      string `json:"part"`
			Duration  int64  `json:"duration"`
			Dimension struct {
				Width  int `json:"width"`
				Height int `json:"height"`
			} `json:"dimension"`
		} `json:"pages"`
		UGCSeason *struct {
			ID       int64  `json:"id"`
			Title    string `json:"title"`
			Sections []struct {
				Episodes []struct {
					AID   int64  `json:"aid"`
					BVID  string `json:"bvid"`
					CID   int64  `json:"cid"`
					Title string `json:"title"`
					Arc   struct {
						Pic      string `json:"pic"`
						Duration int64  `json:"duration"`
					} `json:"arc"`
				} `json:"episodes"`
			} `json:"sections"`
		} `json:"ugc_season"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return VideoDetail{}, err
	}
	detail := VideoDetail{
		Video:         payload.rawVideo.toVideo(),
		UpowerPreview: bool(payload.UpowerPreview),
		UpowerPlay:    bool(payload.UpowerPlay),
	}
	detail.EPID = payload.episodeID()
	for i, pg := range payload.Pages {
		idx := pg.Page
		if idx <= 0 {
			idx = i + 1
		}
		detail.Pages = append(detail.Pages, Page{
			CID:      pg.CID,
			Index:    idx,
			Part:     strings.TrimSpace(pg.Part),
			Duration: time.Duration(pg.Duration) * time.Second,
			Width:    pg.Dimension.Width,
			Height:   pg.Dimension.Height,
		})
	}
	if detail.CID == 0 && len(detail.Pages) > 0 {
		detail.CID = detail.Pages[0].CID
	}
	if payload.UGCSeason != nil {
		sn := &Season{
			ID:    payload.UGCSeason.ID,
			Title: strings.TrimSpace(payload.UGCSeason.Title),
		}
		for _, sec := range payload.UGCSeason.Sections {
			for _, ep := range sec.Episodes {
				if ep.BVID == "" {
					continue
				}
				sn.Episodes = append(sn.Episodes, SeasonEpisode{
					AID:      ep.AID,
					BVID:     ep.BVID,
					CID:      ep.CID,
					Title:    strings.TrimSpace(ep.Title),
					Cover:    NormalizeImageURL(ep.Arc.Pic),
					Duration: time.Duration(ep.Arc.Duration) * time.Second,
				})
			}
		}
		if len(sn.Episodes) > 0 {
			detail.Season = sn
		}
	}
	detail.Tags = <-tagsCh
	return detail, nil
}

// videoTags lists the names of a video's tags, as bilibili.com shows them
// under the description; nil when the request fails.
func (c *Client) videoTags(ctx context.Context, bvid, ref string) []string {
	data, _, err := c.getAPI(ctx, "/x/web-interface/view/detail/tag", map[string]string{"bvid": bvid}, false, ref)
	if err != nil {
		return nil
	}
	var list []struct {
		Name string `json:"tag_name"`
	}
	if json.Unmarshal(data, &list) != nil {
		return nil
	}
	var out []string
	for _, t := range list {
		if name := strings.TrimSpace(t.Name); name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// VideoShot fetches the frames bilibili.com shows over the progress bar
// where the pointer is (/x/player/videoshot); nil when the video has none.
func (c *Client) VideoShot(ctx context.Context, bvid string, cid int64) (*media.Frames, error) {
	params := map[string]string{"bvid": strings.TrimSpace(bvid), "index": "1"}
	if cid > 0 {
		params["cid"] = strconv.FormatInt(cid, 10)
	}
	data, _, err := c.getAPI(ctx, "/x/player/videoshot", params, false, defaultReferer)
	if err != nil {
		return nil, err
	}
	var shot struct {
		Images []string `json:"image"`
		Cols   int      `json:"img_x_len"`
		Rows   int      `json:"img_y_len"`
		W      int      `json:"img_x_size"`
		H      int      `json:"img_y_size"`
		Index  []int64  `json:"index"`
	}
	if err := json.Unmarshal(data, &shot); err != nil {
		return nil, err
	}
	for i, u := range shot.Images {
		shot.Images[i] = NormalizeImageURL(u)
	}
	return media.VideoshotFrames(shot.Images, shot.Cols, shot.Rows, shot.W, shot.H, shot.Index), nil
}

// Related fetches related recommendations for a video.
func (c *Client) Related(ctx context.Context, bvid string) ([]Video, error) {
	bvid = strings.TrimSpace(bvid)
	if bvid == "" {
		return nil, nil
	}
	ref := "https://www.bilibili.com/video/" + bvid + "/"
	data, _, err := c.getAPI(ctx, "/x/web-interface/archive/related", map[string]string{"bvid": bvid}, false, ref)
	if err != nil {
		return nil, err
	}
	var list []rawVideo
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	out := make([]Video, 0, len(list))
	for _, it := range list {
		v := it.toVideo()
		if v.BVID == "" || v.Title == "" {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// PlayURL resolves a playable stream for (bvid, cid).
// Guests try unsigned DASH for HD and fall back to WBI's 720P MP4.
func (c *Client) PlayURL(ctx context.Context, bvid string, cid int64, qn int) (Playback, error) {
	return c.playURL(ctx, bvid, cid, qn, c.cfg.SDROnly)
}

// ErrNoHDR is HDRPlayURL's answer for a video, or an account, without 真彩 HDR.
var ErrNoHDR = errors.New("bili: no HDR stream")

// SDROnly reports whether PlayURL and PGCPlayURL leave HDR out, for a
// built-in player that shows SDR only.
func (c *Client) SDROnly() bool { return c.cfg.SDROnly }

// HDRPlayURL resolves the 125 真彩 HDR tier that an SDROnly client's PlayURL
// leaves out, for a player that shows HDR itself (外部播放): the PGC
// episode's when epID is set, else bvid's. ErrNoHDR when the video has no
// HDR track or the account may not have it.
func (c *Client) HDRPlayURL(ctx context.Context, bvid string, epID, cid int64) (Playback, error) {
	var (
		pb  Playback
		err error
	)
	if epID > 0 {
		pb, err = c.pgcPlayURL(ctx, epID, cid, 125, false)
	} else {
		pb, err = c.playURL(ctx, bvid, cid, 125, false)
	}
	if err != nil {
		return Playback{}, err
	}
	if pb.DASH == nil || !isHDRQuality(pb.Quality) {
		return Playback{}, ErrNoHDR
	}
	return pb, nil
}

func (c *Client) playURL(ctx context.Context, bvid string, cid int64, qn int, sdrOnly bool) (Playback, error) {
	bvid = strings.TrimSpace(bvid)
	if bvid == "" || cid <= 0 {
		return Playback{}, errors.New("bili: missing bvid or cid")
	}
	for _, vip := range c.vipStreamCandidates() {
		pb, err := c.playURLWithSession(ctx, bvid, cid, qn, sdrOnly, vip.Session, true, true)
		if err == nil && (pb.DASH != nil || strings.TrimSpace(pb.URL) != "") && !vipStreamLooksUnauthed(pb, qn) {
			pb.VIPProviderName = vip.DisplayName()
			pb.VIPProviderMID = parseMIDInt64(vip.MID)
			return pb, nil
		}
	}
	c.mu.RLock()
	sess := c.session
	loggedIn := sessionValid(sess)
	isVIP := c.isActiveVIPLocked()
	c.mu.RUnlock()
	return c.playURLWithSession(ctx, bvid, cid, qn, sdrOnly, sess, loggedIn, isVIP)
}

func (c *Client) playURLWithSession(ctx context.Context, bvid string, cid int64, qn int, sdrOnly bool, sess Session, loggedIn, isVIP bool) (Playback, error) {
	reqQN := qn
	if reqQN <= 0 {
		reqQN = 120
	}
	ref := "https://www.bilibili.com/video/" + bvid + "/"
	params := map[string]string{
		"bvid":  bvid,
		"cid":   strconv.FormatInt(cid, 10),
		"qn":    itoa(reqQN),
		"fnval": "4048",
		"fnver": "0",
		"fourk": "1",
		// asks for volume (measured_i, measured_tp), which is null without it
		"voice_balance": "1",
	}
	fetch := func(path string, sign bool, cookie string) (Playback, error) {
		data, _, err := c.getAPIAtWithCookie(ctx, c.baseURL, path, params, sign, ref, cookie)
		if err != nil {
			return Playback{}, err
		}
		return c.parsePlayURLPayload(data, bvid, cid, qn, ref, loggedIn, isVIP, sdrOnly)
	}
	var guest Playback
	if !loggedIn && reqQN >= 64 {
		params["try_look"] = "1"
		params["qn"] = itoa(max(80, reqQN))
		pb, err := fetch("/x/player/playurl", false, "")
		if err == nil {
			// -1 explicitly probes DASH, even on low-resolution uploads.
			if pb.DASH != nil && (pb.Quality >= 64 || qn == -1) {
				return pb, nil
			}
			guest = pb
		}
		delete(params, "try_look")
	}
	if !loggedIn {
		if qn <= 0 {
			reqQN = 64
		}
		params["qn"] = itoa(reqQN)
		params["fnval"] = "1"
	}
	pb, err := fetch("/x/player/wbi/playurl", true, c.cookieHeaderForSession(ctx, sess))
	if guest.URL != "" && ctx.Err() == nil && (err != nil || guest.Quality > pb.Quality) {
		return guest, nil
	}
	return pb, err
}

// parsePlayURLPayload reads a playurl answer; sdrOnly leaves 125 HDR and 126
// Dolby Vision out of the qualities offered and the tracks picked.
func (c *Client) parsePlayURLPayload(data json.RawMessage, bvid string, cid int64, qn int, ref string, loggedIn, isVIP, sdrOnly bool) (Playback, error) {

	type rawDashSegBase struct {
		Initialization  string `json:"initialization"`
		IndexRange      string `json:"index_range"`
		IndexRangeCamel string `json:"indexRange"`
	}
	type rawDashItem struct {
		ID            int            `json:"id"`
		BaseURL       string         `json:"baseUrl"`
		BaseURLAlt    string         `json:"base_url"`
		BackupURL     []string       `json:"backupUrl"`
		BackupURLAlt  []string       `json:"backup_url"`
		Bandwidth     int            `json:"bandwidth"`
		Codecs        string         `json:"codecs"`
		CodecID       int            `json:"codecid"`
		Width         int            `json:"width"`
		Height        int            `json:"height"`
		FrameRate     string         `json:"frameRate"`
		FrameRateAlt  string         `json:"frame_rate"`
		SegmentBase   rawDashSegBase `json:"SegmentBase"`
		SegmentBaseLo rawDashSegBase `json:"segment_base"`
	}
	toDashMedia := func(it rawDashItem) DASHMedia {
		base := strings.TrimSpace(it.BaseURL)
		if base == "" {
			base = strings.TrimSpace(it.BaseURLAlt)
		}
		backups := it.BackupURL
		if len(backups) == 0 {
			backups = it.BackupURLAlt
		}
		fps := strings.TrimSpace(it.FrameRate)
		if fps == "" {
			fps = strings.TrimSpace(it.FrameRateAlt)
		}
		initR := strings.TrimSpace(it.SegmentBaseLo.Initialization)
		if initR == "" {
			initR = strings.TrimSpace(it.SegmentBase.Initialization)
		}
		idxR := strings.TrimSpace(it.SegmentBaseLo.IndexRange)
		if idxR == "" {
			idxR = strings.TrimSpace(it.SegmentBaseLo.IndexRangeCamel)
		}
		if idxR == "" {
			idxR = strings.TrimSpace(it.SegmentBase.IndexRangeCamel)
		}
		if idxR == "" {
			idxR = strings.TrimSpace(it.SegmentBase.IndexRange)
		}
		return DASHMedia{
			ID:         it.ID,
			URLs:       OrderMediaURLs(base, backups),
			Bandwidth:  it.Bandwidth,
			Codecs:     strings.TrimSpace(it.Codecs),
			CodecID:    it.CodecID,
			Width:      it.Width,
			Height:     it.Height,
			FrameRate:  fps,
			InitRange:  initR,
			IndexRange: idxR,
		}
	}

	type rawDurlEntry struct {
		URL       string   `json:"url"`
		BackupURL []string `json:"backup_url"`
		Length    int64    `json:"length"`
	}
	var payload struct {
		Quality           int            `json:"quality"`
		Timelength        int64          `json:"timelength"`
		IsDRM             bool           `json:"is_drm"`
		AcceptQuality     []int          `json:"accept_quality"`
		AcceptDescription []string       `json:"accept_description"`
		Durl              []rawDurlEntry `json:"durl"`
		Durls             []struct {
			Quality int            `json:"quality"`
			Durl    []rawDurlEntry `json:"durl"`
		} `json:"durls"`
		Dash *struct {
			Duration int64         `json:"duration"`
			Video    []rawDashItem `json:"video"`
			Audio    []rawDashItem `json:"audio"`
			Dolby    *struct {
				Audio []rawDashItem `json:"audio"` // E-AC-3, Dolby Atmos among it (30250)
			} `json:"dolby"`
			Flac *struct {
				Audio *rawDashItem `json:"audio"` // Hi-Res FLAC (30251)
			} `json:"flac"`
		} `json:"dash"`
		Volume *struct {
			MeasuredI  *float64 `json:"measured_i"`  // integrated LUFS
			MeasuredTP *float64 `json:"measured_tp"` // true peak in dBTP
		} `json:"volume"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return Playback{}, err
	}

	headers := map[string]string{
		"User-Agent": DefaultUA,
		"Referer":    ref,
	}
	pb := Playback{
		BVID:         bvid,
		CID:          cid,
		Quality:      payload.Quality,
		QualityLabel: QualityLabel(payload.Quality),
		Duration:     time.Duration(payload.Timelength) * time.Millisecond,
		MediaHeaders: headers,
	}
	if v := payload.Volume; v != nil && v.MeasuredI != nil {
		var peak float64
		if tp := v.MeasuredTP; tp != nil && *tp >= -60 && *tp <= 6 {
			peak = math.Pow(10, *tp/20)
		}
		pb.Loudness = media.NewLoudnessMeta(*v.MeasuredI, peak)
	}

	usable := func(items []rawDashItem) []DASHMedia {
		var out []DASHMedia
		for _, it := range items {
			if m := toDashMedia(it); len(m.URLs) > 0 && m.InitRange != "" && m.IndexRange != "" {
				out = append(out, m)
			}
		}
		return out
	}
	var vTracks []DASHMedia
	if payload.Dash != nil {
		vTracks = usable(payload.Dash.Video)
		if sdrOnly {
			vTracks = dropHDRTracks(vTracks)
		}
	}
	// accept_quality can list tiers without a stream, or omit a delivered 1080P track.
	available := map[int]bool{}
	for _, track := range vTracks {
		available[track.ID] = true
	}
	if len(payload.Durl) > 0 && strings.TrimSpace(payload.Durl[0].URL) != "" {
		available[payload.Quality] = true
	}
	for _, group := range payload.Durls {
		if len(group.Durl) > 0 && strings.TrimSpace(group.Durl[0].URL) != "" {
			available[group.Quality] = true
		}
	}
	seenQN := map[int]bool{}
	for i, aq := range payload.AcceptQuality {
		if seenQN[aq] {
			continue
		}
		seenQN[aq] = true
		if sdrOnly && isHDRQuality(aq) {
			continue
		}
		label := QualityLabel(aq)
		if i < len(payload.AcceptDescription) && strings.TrimSpace(payload.AcceptDescription[i]) != "" {
			label = strings.TrimSpace(payload.AcceptDescription[i])
		}
		pb.AcceptQualities = append(pb.AcceptQualities, QualityOption{
			QN:        aq,
			Label:     label,
			NeedLogin: !loggedIn && aq >= 80 && !available[aq],
			NeedVIP:   aq >= 112 && !isVIP && !available[aq],
		})
	}
	if !loggedIn && !seenQN[80] {
		label := "高清 1080P"
		if !available[80] {
			label += "（登录解锁）"
		}
		pb.AcceptQualities = append([]QualityOption{{
			QN:        80,
			Label:     label,
			NeedLogin: !available[80],
		}}, pb.AcceptQualities...)
	}

	// Resolve best durl entry (either top-level durl or PGC durls array) so it
	// can serve both guest durl playback and last-resort DASH fallback.
	var bestDurl rawDurlEntry
	if len(payload.Durl) > 0 && strings.TrimSpace(payload.Durl[0].URL) != "" {
		bestDurl = payload.Durl[0]
	} else if len(payload.Durls) > 0 {
		bestIdx := -1
		bestQ := -1
		for i, g := range payload.Durls {
			if len(g.Durl) == 0 || strings.TrimSpace(g.Durl[0].URL) == "" {
				continue
			}
			if (qn > 0 && g.Quality == qn) || bestIdx < 0 || (g.Quality > bestQ && (qn <= 0 || g.Quality <= qn)) {
				bestIdx = i
				bestQ = g.Quality
				if qn > 0 && g.Quality == qn {
					break
				}
			}
		}
		if bestIdx >= 0 {
			bestDurl = payload.Durls[bestIdx].Durl[0]
		}
	}
	if strings.TrimSpace(bestDurl.URL) != "" {
		pb.DurlURL = bestDurl.URL
		pb.DurlBackupURLs = append([]string(nil), bestDurl.BackupURL...)
	}

	// Prefer DASH when present and containing valid video byte ranges.
	if len(vTracks) > 0 {
		preferH264 := c.cfg.PreferH264 || !media.SupportsHEVCHardware()
		allowAV1 := !c.cfg.PreferH264 && media.SupportsAV1Hardware()
		aTracks := usable(payload.Dash.Audio)
		if d := payload.Dash.Dolby; d != nil {
			aTracks = append(aTracks, usable(d.Audio)...)
		}
		if f := payload.Dash.Flac; f != nil && f.Audio != nil {
			aTracks = append(aTracks, usable([]rawDashItem{*f.Audio})...)
		}
		ranked := rankDASHVideoTracks(vTracks, qn, preferH264, allowAV1)
		if len(ranked) > 0 {
			selV := ranked[0]
			pb.DASH = &DASHStream{Video: selV}
			for _, fb := range ranked[1:] {
				pb.FallbackDASH = append(pb.FallbackDASH, &DASHStream{Video: fb})
			}
			pb.AudioTracks = rankDASHAudioTracks(aTracks)
			for _, t := range pb.AudioTracks {
				pb.AcceptAudioQualities = append(pb.AcceptAudioQualities, QualityOption{QN: t.ID, Label: AudioQualityLabel(t.ID, t.Codecs)})
			}
			// Windows' muxed fMP4 bridge only carries AAC.
			if runtime.GOOS == "windows" {
				pb = pb.WithAudio(0, AudioTier192K)
			} else {
				pb = pb.WithAudio(0, AudioTierHighest)
			}
			pb.Quality = selV.ID
			pb.QualityLabel = QualityLabel(selV.ID)
			pb.URL = selV.URLs[0]
			if len(selV.URLs) > 1 {
				pb.BackupURLs = append([]string(nil), selV.URLs[1:]...)
			}
			if pb.Duration <= 0 && payload.Dash.Duration > 0 {
				pb.Duration = time.Duration(payload.Dash.Duration) * time.Second
			}
			return pb, nil
		}
	}

	if strings.TrimSpace(bestDurl.URL) == "" {
		if payload.IsDRM {
			return pb, errors.New("bili: 该剧集受 DRM 版权保护，暂不支持播放")
		}
		return pb, errors.New("bili: 未获取到可播放的视频地址")
	}
	pb.URL = bestDurl.URL
	pb.BackupURLs = append([]string(nil), bestDurl.BackupURL...)
	if pb.Duration <= 0 && bestDurl.Length > 0 {
		pb.Duration = time.Duration(bestDurl.Length) * time.Millisecond
	}
	return pb, nil
}

const dashMaxAutoSDRQN = 120 // auto mode caps at 4K SDR (never auto-selects 125 HDR / 126 Dolby Vision / 127 8K)

// isHDRQuality reports whether qn is a PQ/HLG tier: 125 HDR or 126 Dolby Vision.
func isHDRQuality(qn int) bool { return qn == 125 || qn == 126 }

// dropHDRTracks leaves out the HDR and Dolby Vision tracks for a player that
// shows SDR only, keeping them when the video has nothing else.
func dropHDRTracks(tracks []DASHMedia) []DASHMedia {
	var sdr []DASHMedia
	for _, t := range tracks {
		if _, _, isDV := dashCodecKind(t); !isDV && !isHDRQuality(t.ID) {
			sdr = append(sdr, t)
		}
	}
	if len(sdr) == 0 {
		return tracks
	}
	return sdr
}

func dashCodecKind(t DASHMedia) (cid int, isHev1 bool, isDV bool) {
	low := strings.ToLower(strings.TrimSpace(t.Codecs))
	isHev1 = strings.HasPrefix(low, "hev1")
	isDV = strings.HasPrefix(low, "dvh1") || strings.HasPrefix(low, "dvhe")
	cid = t.CodecID
	if cid == 0 {
		switch {
		case strings.HasPrefix(low, "avc"):
			cid = 7
		case strings.HasPrefix(low, "hev"), strings.HasPrefix(low, "hvc"), isDV:
			cid = 12
		case strings.HasPrefix(low, "av01"):
			cid = 13
		}
	}
	return cid, isHev1, isDV
}

func dashCodecRank(t DASHMedia, targetQN int, preferH264 bool) int {
	cid, isHev1, isDV := dashCodecKind(t)
	if isDV {
		return 15 // Dolby Vision only when explicitly requested
	}
	if preferH264 {
		switch cid {
		case 7:
			return 40
		case 12:
			if isHev1 {
				return 20
			}
			return 25
		default:
			return 10
		}
	}
	// macOS Apple Silicon (4K+) and iOS (all tiers): prefer hvc1 ahead of avc1
	// and hev1. On iOS, hvc1 halves mobile bandwidth and avoids AVPlayer's green
	// macroblock decode bug on some Bilibili High@L5.1 vertical avc1 streams.
	if targetQN >= 120 || runtime.GOOS == "ios" {
		switch cid {
		case 12:
			if isHev1 {
				return 25
			}
			return 40
		case 7:
			return 35
		case 13:
			return 10
		}
	}
	switch cid {
	case 7:
		return 40
	case 12:
		if isHev1 {
			return 25
		}
		return 32
	case 13:
		return 10
	default:
		return 5
	}
}

// rankDASHVideoTracks returns the primary DASH video track followed by up to 4
// ordered fallback candidates (same-tier alternate codec, then lower SDR
// hardware-safe AVC/HEVC tiers) so playback auto-recovers from CoreMedia /
// Media Foundation decoder rejections (e.g. -12927 on HDR/Dolby Vision/hev1).
func rankDASHVideoTracks(tracks []DASHMedia, wantQN int, preferH264, allowAV1 bool) []DASHMedia {
	if len(tracks) == 0 {
		return nil
	}
	primary, ok := selectDASHVideo(tracks, wantQN, preferH264, allowAV1)
	if !ok {
		return nil
	}
	out := []DASHMedia{primary}
	seenKey := func(t DASHMedia) string {
		u0 := ""
		if len(t.URLs) > 0 {
			u0 = t.URLs[0]
		}
		return fmt.Sprintf("%d:%d:%s:%s", t.ID, t.CodecID, t.Codecs, u0)
	}
	used := map[string]bool{seenKey(primary): true}

	// Build candidate pool sorted by:
	//  1) Same QN with alternate codec (e.g. 4K avc1 if 4K hev1 fails)
	//  2) Safe SDR tiers <= min(primary.ID, 120), highest QN first, AVC > hvc1 > hev1
	rest := make([]DASHMedia, 0, len(tracks))
	for _, t := range tracks {
		if used[seenKey(t)] {
			continue
		}
		cid, _, _ := dashCodecKind(t)
		if !allowAV1 && cid == 13 {
			continue
		}
		rest = append(rest, t)
	}
	sort.SliceStable(rest, func(i, j int) bool {
		a, b := rest[i], rest[j]
		aSame := a.ID == primary.ID
		bSame := b.ID == primary.ID
		if aSame != bSame {
			return aSame
		}
		aSDR := a.ID <= dashMaxAutoSDRQN
		bSDR := b.ID <= dashMaxAutoSDRQN
		if aSDR != bSDR {
			return aSDR
		}
		if a.ID != b.ID {
			// Prefer descending QN at or below primary.ID
			aLE := a.ID <= primary.ID
			bLE := b.ID <= primary.ID
			if aLE != bLE {
				return aLE
			}
			return a.ID > b.ID
		}
		ra := dashCodecRank(a, a.ID, preferH264)
		rb := dashCodecRank(b, b.ID, preferH264)
		if ra != rb {
			return ra > rb
		}
		return a.Bandwidth > b.Bandwidth
	})

	// Pick at most 1 alternate per distinct (ID, codecKind) up to 4 fallbacks.
	seenPair := map[string]bool{fmt.Sprintf("%d:%d", primary.ID, primary.CodecID): true}
	for _, t := range rest {
		if len(out) >= 5 {
			break
		}
		cid, _, _ := dashCodecKind(t)
		pk := fmt.Sprintf("%d:%d", t.ID, cid)
		if seenPair[pk] {
			continue
		}
		seenPair[pk] = true
		out = append(out, t)
	}
	return out
}

// selectDASHVideo picks the best DASH video track for wantQN (<=0 means highest
// compatible SDR tier up to 4K 120) respecting platform codec compatibility.
func selectDASHVideo(tracks []DASHMedia, wantQN int, preferH264, allowAV1 bool) (DASHMedia, bool) {
	if len(tracks) == 0 {
		return DASHMedia{}, false
	}
	// AV1 only where it is decoded in hardware and carried: not through the
	// Windows MPEG-TS bridge, which takes AVC/HEVC.
	candidates := tracks
	if !allowAV1 {
		filtered := make([]DASHMedia, 0, len(tracks))
		for _, t := range tracks {
			cid, _, _ := dashCodecKind(t)
			if cid != 13 {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) > 0 {
			candidates = filtered
		}
	}

	// Pick target quality tier.
	targetQN := 0
	if wantQN > 0 {
		for _, t := range candidates {
			if t.ID == wantQN {
				targetQN = wantQN
				break
			}
		}
		if targetQN == 0 {
			// Nearest lower tier if exact requested qn isn't authorized; else lowest available.
			bestLower := 0
			lowest := candidates[0].ID
			for _, t := range candidates {
				if t.ID < lowest {
					lowest = t.ID
				}
				if t.ID <= wantQN && t.ID > bestLower {
					bestLower = t.ID
				}
			}
			if bestLower > 0 {
				targetQN = bestLower
			} else {
				targetQN = lowest
			}
		}
	} else {
		// Auto mode: pick highest SDR tier <= 120 (4K) so VIP accounts never
		// hit CoreMedia -12927 on unrequested HDR (125) / Dolby Vision (126) / 8K (127).
		bestAVC := 0
		bestSDR := 0
		bestAny := 0
		for _, t := range candidates {
			cid, _, isDV := dashCodecKind(t)
			if t.ID <= dashMaxAutoSDRQN && !isDV {
				if t.ID > bestSDR {
					bestSDR = t.ID
				}
				if cid == 7 && t.ID > bestAVC {
					bestAVC = t.ID
				}
			}
			if t.ID > bestAny {
				bestAny = t.ID
			}
		}
		switch {
		case preferH264 && bestAVC > 0:
			targetQN = bestAVC
		case bestSDR > 0:
			targetQN = bestSDR
		default:
			targetQN = bestAny
		}
	}

	var best DASHMedia
	found := false
	for _, t := range candidates {
		if t.ID != targetQN {
			continue
		}
		rt := dashCodecRank(t, targetQN, preferH264)
		rb := dashCodecRank(best, targetQN, preferH264)
		if !found || rt > rb || (rt == rb && t.Bandwidth > best.Bandwidth) {
			best = t
			found = true
		}
	}
	return best, found
}

const (
	AudioTierHighest = ""
	AudioTierFLAC    = "flac"
	AudioTier192K    = "192k"
	AudioTier132K    = "132k"
	AudioTier64K     = "64k"
)

// Ordered best first. Bilibili's track IDs don't increase with quality.
var audioTiers = [...]struct {
	tier  string
	id    int
	label string
}{
	{AudioTierHighest, 30250, "杜比全景声"},
	{AudioTierFLAC, 30251, "Hi-Res 无损"},
	{AudioTier192K, 30280, "高音质 192K"},
	{AudioTier132K, 30232, "标准 132K"},
	{AudioTier64K, 30216, "流畅 64K"},
}

func ValidAudioTier(v string) bool {
	for _, t := range audioTiers {
		if t.tier == v {
			return true
		}
	}
	return false
}

func NormalizeAudioTier(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if ValidAudioTier(v) {
		return v
	}
	return AudioTierHighest
}

func audioRank(id int, codecs string) int {
	low := strings.ToLower(codecs)
	switch {
	case strings.HasPrefix(low, "ec-3"), strings.HasPrefix(low, "ac-3"):
		id = 30250
	case strings.HasPrefix(low, "flac"):
		id = 30251
	}
	for i, t := range audioTiers {
		if t.id == id {
			return i
		}
	}
	return len(audioTiers)
}

func AudioQualityLabel(id int, codecs string) string {
	if i := audioRank(id, codecs); i < len(audioTiers) {
		return audioTiers[i].label
	}
	if codecs != "" {
		return codecs
	}
	return itoa(id)
}

func rankDASHAudioTracks(tracks []DASHMedia) []DASHMedia {
	best := make(map[int]DASHMedia, len(tracks))
	for _, t := range tracks {
		if prev, ok := best[t.ID]; !ok || t.Bandwidth > prev.Bandwidth {
			best[t.ID] = t
		}
	}
	out := tracks[:0]
	for _, t := range best {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		ra, rb := audioRank(a.ID, a.Codecs), audioRank(b.ID, b.Codecs)
		if ra == rb {
			return a.Bandwidth > b.Bandwidth
		}
		return ra < rb
	})
	return out
}

// WithAudio applies the user's explicit choice ahead of the default ceiling.
// Keep video fallbacks independent of the original playback.
func (pb Playback) WithAudio(wantAudioQN int, maxTier string) Playback {
	if len(pb.AudioTracks) == 0 || pb.DASH == nil {
		return pb
	}
	limit := audioRank(wantAudioQN, "")
	if wantAudioQN <= 0 {
		tier := NormalizeAudioTier(maxTier)
		for i, t := range audioTiers {
			if t.tier == tier {
				limit = i
				break
			}
		}
	}
	chosen := pb.AudioTracks[0]
	best := audioRank(chosen.ID, chosen.Codecs)
	for _, t := range pb.AudioTracks {
		if wantAudioQN > 0 && t.ID == wantAudioQN {
			chosen = t
			break
		}
		rank := audioRank(t.ID, t.Codecs)
		if (best < limit && rank > best) || (rank >= limit && rank < best) {
			chosen, best = t, rank
		}
	}
	pb.AudioQuality, pb.AudioQualityLabel = chosen.ID, AudioQualityLabel(chosen.ID, chosen.Codecs)
	pb.DASH = &DASHStream{Video: pb.DASH.Video, Audio: &chosen}
	pb.FallbackDASH = slices.Clone(pb.FallbackDASH)
	for i, fb := range pb.FallbackDASH {
		if fb != nil {
			pb.FallbackDASH[i] = &DASHStream{Video: fb.Video, Audio: &chosen}
		}
	}
	return pb
}

// Danmaku concurrently fetches 6-minute protobuf danmaku segments from
// /x/v2/dm/web/seg.so and merges them sorted by timestamp.
func (c *Client) Danmaku(ctx context.Context, cid int64, duration time.Duration) ([]Danmaku, error) {
	if cid <= 0 {
		return nil, nil
	}
	segs := 1
	if duration > 0 {
		secs := int((duration + time.Second - 1) / time.Second)
		segs = (secs + dmSegmentSeconds - 1) / dmSegmentSeconds
		if segs < 1 {
			segs = 1
		}
	}
	if segs > dmMaxSegments {
		segs = dmMaxSegments
	}
	cookie := c.cookieHeader(ctx)
	results := make([][]Danmaku, segs)
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex

	for i := range segs {
		idx := i + 1
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			resp, err := c.requestDanmakuSegment(ctx, cid, idx, cookie)
			if err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				return
			}
			results[i], _ = decodeDanmakuSegment(resp)
		}()
	}
	wg.Wait()

	total := 0
	for _, seg := range results {
		total += len(seg)
	}
	if total == 0 && firstErr != nil {
		return nil, firstErr
	}
	merged := make([]Danmaku, 0, total)
	for _, seg := range results {
		merged = append(merged, seg...)
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].At < merged[j].At
	})
	return merged, nil
}

// DanmakuSegment reads one 1-based six-minute segment of a video.
func (c *Client) DanmakuSegment(ctx context.Context, cid int64, index int) ([]Danmaku, error) {
	if cid <= 0 || index < 1 || index > dmMaxSegments {
		return nil, nil
	}
	resp, err := c.requestDanmakuSegment(ctx, cid, index, c.cookieHeader(ctx))
	if err != nil {
		return nil, err
	}
	items, err := decodeDanmakuSegment(resp)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].At < items[j].At })
	return items, nil
}

func (c *Client) requestDanmakuSegment(ctx context.Context, cid int64, index int, cookie string) (*http.Response, error) {
	u := fmt.Sprintf("%s/x/v2/dm/web/seg.so?type=1&oid=%d&segment_index=%d", c.baseURL, cid, index)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Referer", defaultReferer)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	return c.http.Do(req)
}

func decodeDanmakuSegment(resp *http.Response) ([]Danmaku, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSegBodyBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("bili: danmaku HTTP %d", resp.StatusCode)
	}
	return ParseDanmakuSeg(body, dmMaxPerSegment), nil
}

// Comments fetches read-only video comments via /x/v2/reply/wbi/main.
// sortMode: 3 = hot (default), 2 = latest.
func (c *Client) Comments(ctx context.Context, aid int64, offset string, sortMode int) (CommentPage, error) {
	return c.CommentsByType(ctx, 1, aid, offset, sortMode)
}

func (c *Client) CommentsByType(ctx context.Context, commentType int, oid int64, offset string, sortMode int) (CommentPage, error) {
	if commentType <= 0 || oid <= 0 {
		return CommentPage{}, nil
	}
	if sortMode != 2 && sortMode != 3 {
		sortMode = 3
	}
	pagObj, _ := json.Marshal(struct {
		Offset string `json:"offset"`
	}{Offset: offset})
	params := map[string]string{
		"type":           itoa(commentType),
		"oid":            strconv.FormatInt(oid, 10),
		"mode":           itoa(sortMode),
		"pagination_str": string(pagObj),
		"plat":           "1",
		"web_location":   "1315875",
	}
	data, _, err := c.getAPI(ctx, "/x/v2/reply/wbi/main", params, true, defaultReferer)
	if err != nil {
		return CommentPage{}, err
	}
	var payload struct {
		Cursor struct {
			AllCount        int64 `json:"all_count"`
			IsEnd           bool  `json:"is_end"`
			PaginationReply struct {
				NextOffset string `json:"next_offset"`
			} `json:"pagination_reply"`
		} `json:"cursor"`
		TopReplies []rawReply `json:"top_replies"`
		Replies    []rawReply `json:"replies"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return CommentPage{}, err
	}
	items := make([]Comment, 0, len(payload.TopReplies)+len(payload.Replies))
	if offset == "" {
		for _, rr := range payload.TopReplies {
			cm := rr.toComment()
			cm.Pinned = true
			items = append(items, cm)
		}
	}
	for _, rr := range payload.Replies {
		items = append(items, rr.toComment())
	}
	nextOff := payload.Cursor.PaginationReply.NextOffset
	hasMore := !payload.Cursor.IsEnd && nextOff != "" && nextOff != offset
	guestLimited := !hasMore && payload.Cursor.AllCount > int64(len(items))
	return CommentPage{
		Items:        items,
		NextOffset:   nextOff,
		HasMore:      hasMore,
		Total:        payload.Cursor.AllCount,
		GuestLimited: guestLimited,
	}, nil
}

// Replies fetches sub-replies under a root comment via /x/v2/reply/reply.
func (c *Client) Replies(ctx context.Context, aid, rootRPID int64, page int) (CommentPage, error) {
	return c.RepliesByType(ctx, 1, aid, rootRPID, page)
}

func (c *Client) RepliesByType(ctx context.Context, commentType int, oid, rootRPID int64, page int) (CommentPage, error) {
	if commentType <= 0 || oid <= 0 || rootRPID <= 0 {
		return CommentPage{}, nil
	}
	if page < 1 {
		page = 1
	}
	params := map[string]string{
		"type": itoa(commentType),
		"oid":  strconv.FormatInt(oid, 10),
		"root": strconv.FormatInt(rootRPID, 10),
		"pn":   itoa(page),
		"ps":   "20",
	}
	data, _, err := c.getAPI(ctx, "/x/v2/reply/reply", params, false, defaultReferer)
	if err != nil {
		return CommentPage{}, err
	}
	var payload struct {
		Page struct {
			Num   int   `json:"num"`
			Size  int   `json:"size"`
			Count int64 `json:"count"`
		} `json:"page"`
		Replies []rawReply `json:"replies"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return CommentPage{}, err
	}
	items := make([]Comment, 0, len(payload.Replies))
	for _, rr := range payload.Replies {
		items = append(items, rr.toComment())
	}
	hasMore := int64(page*max(1, payload.Page.Size)) < payload.Page.Count && len(items) > 0
	return CommentPage{
		Items:   items,
		HasMore: hasMore,
		Total:   payload.Page.Count,
	}, nil
}

// ResolveShortLink is where a b23.tv short link points, read off its
// redirects without loading the page at their end. A link that does not
// redirect is where it points itself.
func (c *Client) ResolveShortLink(ctx context.Context, rawURL string) (string, error) {
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	u := rawURL
	for range 5 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", DefaultUA)
		resp, err := hc.Do(req)
		if err != nil {
			return "", err
		}
		resp.Body.Close()
		loc := resp.Header.Get("Location")
		if resp.StatusCode < 300 || resp.StatusCode >= 400 || loc == "" {
			return u, nil
		}
		next, err := resp.Request.URL.Parse(loc)
		if err != nil {
			return "", err
		}
		u = next.String()
		if !IsShortLink(u) {
			return u, nil
		}
	}
	return u, nil
}

// IsShortLink reports whether raw is a Bilibili short link (b23.tv, bili2233.cn).
func IsShortLink(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	return h == "b23.tv" || h == "bili2233.cn"
}

// FetchImage downloads a Bilibili cover or avatar image with the required Referer.
func (c *Client) FetchImage(ctx context.Context, rawURL string) ([]byte, error) {
	u := NormalizeImageURL(rawURL)
	if u == "" {
		return nil, errors.New("bili: empty image url")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Referer", defaultReferer)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("bili image HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxImageBodyBytes))
}

// MediaClient returns an HTTP client without a total request timeout, intended
// for streaming media through internal/media's loopback proxy so Bilibili CDN
// receives exact Chrome UA + Referer headers on both macOS and Windows.
func (c *Client) MediaClient() *http.Client {
	return c.mediaHTTP
}

// --- JSON decoding helpers ---

type rawAuthor struct {
	MID  flexInt64 `json:"mid"`
	Name string    `json:"name"`
	Face string    `json:"face"`
}

type rawRcmdReason struct {
	Content string
}

func (r *rawRcmdReason) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(data, &str); err != nil {
			return err
		}
		r.Content = strings.TrimSpace(str)
		return nil
	}
	var obj struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil // ignore unexpected non-string shapes gracefully
	}
	r.Content = strings.TrimSpace(obj.Content)
	return nil
}

type rawVideo struct {
	ID         flexInt64     `json:"id"`
	AID        flexInt64     `json:"aid"`
	BVID       string        `json:"bvid"`
	CID        flexInt64     `json:"cid"`
	Goto       string        `json:"goto"`
	Title      string        `json:"title"`
	Pic        string        `json:"pic"`
	Cover      string        `json:"cover"` // region/feed/rcmd uses "cover" instead of "pic"
	Duration   flexInt64     `json:"duration"`
	PubDate    flexInt64     `json:"pubdate"`
	Desc       string        `json:"desc"`
	TID        flexInt64     `json:"tid"`
	TName      string        `json:"tname"`
	Owner      rawAuthor     `json:"owner"`
	Author     rawAuthor     `json:"author"` // region/feed/rcmd uses "author" instead of "owner"
	RcmdReason rawRcmdReason `json:"rcmd_reason"`
	// Paid or 充电专属 markers: view has all of them, the archive lists
	// (popular, ranking, related, region) only rights.
	UpowerExclusive  flexBool `json:"is_upower_exclusive"`
	UpowerPreview    flexBool `json:"is_upower_preview"`
	UpowerPlay       flexBool `json:"is_upower_play"`
	ChargeableSeason flexBool `json:"is_chargeable_season"`
	Rights           struct {
		UGCPay flexInt64 `json:"ugc_pay"`
		ArcPay flexInt64 `json:"arc_pay"`
	} `json:"rights"`
	Stat struct {
		View     flexInt64 `json:"view"`
		Danmaku  flexInt64 `json:"danmaku"`
		Reply    flexInt64 `json:"reply"`
		Like     flexInt64 `json:"like"`
		Coin     flexInt64 `json:"coin"`
		Favorite flexInt64 `json:"favorite"`
		Share    flexInt64 `json:"share"`
	} `json:"stat"`
}

func (r rawVideo) toVideo() Video {
	aid := int64(r.AID)
	if aid == 0 {
		aid = int64(r.ID)
	}
	cover := r.Pic
	if cover == "" {
		cover = r.Cover
	}
	owner := r.Owner
	if owner.Name == "" && owner.MID == 0 {
		owner = r.Author
	}
	reason := strings.TrimSpace(r.RcmdReason.Content)
	var pub time.Time
	if r.PubDate > 0 {
		pub = time.Unix(int64(r.PubDate), 0)
	}
	return Video{
		AID:      aid,
		BVID:     strings.TrimSpace(r.BVID),
		CID:      int64(r.CID),
		Title:    cleanHTMLText(r.Title),
		Cover:    NormalizeImageURL(cover),
		Duration: time.Duration(int64(r.Duration)) * time.Second,
		PubDate:  pub,
		Owner: Author{
			MID:    int64(owner.MID),
			Name:   strings.TrimSpace(owner.Name),
			Avatar: NormalizeImageURL(owner.Face),
		},
		Stat: Stat{
			View:     int64(r.Stat.View),
			Danmaku:  int64(r.Stat.Danmaku),
			Reply:    int64(r.Stat.Reply),
			Like:     int64(r.Stat.Like),
			Coin:     int64(r.Stat.Coin),
			Favorite: int64(r.Stat.Favorite),
			Share:    int64(r.Stat.Share),
		},
		Desc:       strings.TrimSpace(r.Desc),
		TID:        int(r.TID),
		TName:      strings.TrimSpace(r.TName),
		RcmdReason: reason,
		PayBadge:   r.payBadge(),
	}
}

// payBadge is bilibili.com's label for a video not everyone may watch in
// full, "" for a free one.
func (r rawVideo) payBadge() string {
	switch {
	case bool(r.UpowerExclusive):
		return "充电专属"
	case bool(r.ChargeableSeason):
		return "付费合集"
	case r.Rights.UGCPay > 0 || r.Rights.ArcPay > 0:
		return "付费"
	}
	return ""
}

type rawReply struct {
	RPID   flexInt64 `json:"rpid"`
	MID    flexInt64 `json:"mid"`
	CTime  flexInt64 `json:"ctime"`
	Like   flexInt64 `json:"like"`
	Action int       `json:"action"`
	RCount flexInt64 `json:"rcount"`
	Member struct {
		Uname     string `json:"uname"`
		Avatar    string `json:"avatar"`
		LevelInfo struct {
			Level int `json:"current_level"`
		} `json:"level_info"`
		VIP struct {
			Status int `json:"vipStatus"`
		} `json:"vip"`
	} `json:"member"`
	Content struct {
		Message string `json:"message"`
		Emote   map[string]struct {
			URL  string `json:"url"`
			Meta struct {
				Size int `json:"size"`
			} `json:"meta"`
		} `json:"emote"`
		Members []struct {
			MID   flexInt64 `json:"mid"`
			Uname string    `json:"uname"`
		} `json:"members"`
		JumpURL map[string]struct {
			PCURL string `json:"pc_url"`
			Extra struct {
				IsWordSearch bool `json:"is_word_search"`
			} `json:"extra"`
		} `json:"jump_url"`
		Pictures []struct {
			Src    string    `json:"img_src"`
			Width  flexInt64 `json:"img_width"`
			Height flexInt64 `json:"img_height"`
		} `json:"pictures"`
	} `json:"content"`
	ReplyControl struct {
		Location string `json:"location"`
	} `json:"reply_control"`
	Replies []rawReply `json:"replies"`
}

func (r rawReply) toComment() Comment {
	var created time.Time
	if r.CTime > 0 {
		created = time.Unix(int64(r.CTime), 0)
	}
	loc := strings.TrimSpace(strings.TrimPrefix(r.ReplyControl.Location, "IP属地："))
	c := Comment{
		RPID:       int64(r.RPID),
		MID:        int64(r.MID),
		Author:     strings.TrimSpace(r.Member.Uname),
		Avatar:     NormalizeImageURL(r.Member.Avatar),
		Level:      r.Member.LevelInfo.Level,
		VIP:        r.Member.VIP.Status == 1,
		Likes:      int64(r.Like),
		Liked:      r.Action == 1,
		ReplyCount: int64(r.RCount),
		Created:    created,
		Location:   loc,
	}
	mentions := make(map[string]int64, len(r.Content.Members))
	for _, m := range r.Content.Members {
		if name := strings.TrimSpace(m.Uname); name != "" && m.MID > 0 {
			mentions[name] = int64(m.MID)
		}
	}
	type parsedEmote struct {
		url  string
		size int
	}
	emotes := make(map[string]parsedEmote, len(r.Content.Emote))
	for name, e := range r.Content.Emote {
		if e.URL != "" {
			emotes[name] = parsedEmote{url: NormalizeImageURL(e.URL), size: e.Meta.Size}
		}
	}
	jumps := make(map[string]CommentSegment, len(r.Content.JumpURL))
	for word, j := range r.Content.JumpURL {
		switch {
		case word == "":
		case j.Extra.IsWordSearch:
			jumps[word] = CommentSegment{Kind: SegmentSearch, Text: word}
		default:
			jumps[word] = CommentSegment{Kind: SegmentURL, Text: word, URL: strings.TrimSpace(j.PCURL)}
		}
	}
	msg := strings.TrimSpace(r.Content.Message)
	c.ReplyTo, c.ReplyToMID, msg = cutReplyTo(msg, mentions)
	c.Content = msg
	emoteURLs := make(map[string]string, len(emotes))
	emoteSizes := make(map[string]int, len(emotes))
	for name, pe := range emotes {
		emoteURLs[name] = pe.url
		if pe.size > 0 {
			emoteSizes[name] = pe.size
		}
	}
	c.Segments = commentSegments(msg, emoteURLs, emoteSizes, mentions, jumps)
	for _, p := range r.Content.Pictures {
		if p.Src != "" {
			c.Pictures = append(c.Pictures, CommentPicture{URL: NormalizeImageURL(p.Src), Width: int(p.Width), Height: int(p.Height)})
		}
	}
	if len(r.Replies) > 0 {
		c.PreviewReplies = make([]Comment, 0, len(r.Replies))
		for _, sub := range r.Replies {
			c.PreviewReplies = append(c.PreviewReplies, sub.toComment())
		}
	}
	return c
}

// cutReplyTo takes the "回复 @name :" a reply starts with off msg, when name
// is one of the users it mentions.
func cutReplyTo(msg string, mentions map[string]int64) (string, int64, string) {
	rest, ok := strings.CutPrefix(msg, "回复 @")
	if !ok {
		return "", 0, msg
	}
	for name, mid := range mentions {
		after, ok := strings.CutPrefix(rest, name)
		if !ok {
			continue
		}
		after = strings.TrimLeft(after, " ")
		if body, ok := strings.CutPrefix(after, ":"); ok {
			return name, mid, strings.TrimSpace(body)
		}
		if body, ok := strings.CutPrefix(after, "："); ok {
			return name, mid, strings.TrimSpace(body)
		}
	}
	return "", 0, msg
}

// commentSegments splits msg into its text, the emotes it names, the
// users it mentions and the words Bilibili links (jumps: to its search, a
// video or a page), or returns nil when it has none.
func commentSegments(msg string, emotes map[string]string, emoteSizes map[string]int, mentions map[string]int64, jumps map[string]CommentSegment) []CommentSegment {
	var segs []CommentSegment
	text := 0
	for i := 0; i < len(msg); {
		var seg CommentSegment
		n := 0
		for word, j := range jumps { // the longest linked word starting here
			if len(word) > n && strings.HasPrefix(msg[i:], word) {
				seg, n = j, len(word)
			}
		}
		switch {
		case n > 0:
		case msg[i] == '[':
			if j := strings.IndexByte(msg[i:], ']'); j > 0 {
				token := msg[i : i+j+1]
				if u := emotes[token]; u != "" {
					seg, n = CommentSegment{Kind: SegmentEmote, Text: token, URL: u, Size: emoteSizes[token]}, j+1
				}
			}
		case msg[i] == '@':
			for name, mid := range mentions {
				if l := len(name) + 1; l > n && strings.HasPrefix(msg[i+1:], name) {
					seg, n = CommentSegment{Kind: SegmentMention, Text: "@" + name, MID: mid}, l
				}
			}
		}
		if n == 0 {
			i++
			continue
		}
		if text < i {
			segs = append(segs, CommentSegment{Text: msg[text:i]})
		}
		segs = append(segs, seg)
		i += n
		text = i
	}
	if segs != nil && text < len(msg) {
		segs = append(segs, CommentSegment{Text: msg[text:]})
	}
	return segs
}

func cleanHTMLText(s string) string {
	if s == "" {
		return ""
	}
	s = htmlTagPattern.ReplaceAllString(s, "")
	return strings.TrimSpace(html.UnescapeString(s))
}

func parseClockDuration(s string) time.Duration {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0
	}
	var total int64
	for _, p := range parts {
		n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil || n < 0 {
			return 0
		}
		total = total*60 + n
	}
	return time.Duration(total) * time.Second
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
