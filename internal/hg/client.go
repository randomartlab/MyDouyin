package hg

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/beilunyang/openhongguo/adapters/filestore"
	"github.com/beilunyang/openhongguo/adapters/memstore"
	"github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
	"golang.org/x/net/http/httpproxy"

	"douyin/internal/netproxy"
)

const (
	defaultProfileFile = "hongguo-device.json"
	remoteProfileFile  = "hongguo-device-remote.json"
	maxResponseBytes   = 8 << 20
	maxImageBytes      = 16 << 20
	maxEpisodePages    = 30
	// maxContentTypes bounds the episode content-type hints; the map is
	// dropped whole when it fills, as a lost hint only costs a retry.
	maxContentTypes = 4096
)

var _ Service = (*Client)(nil)

type Client struct {
	mu  sync.RWMutex
	cfg Config
	clientRuntime
	account         *AccountService
	commentOrigin   string
	commentDeviceID string
	commentIID      string

	// contentTypes maps episode and series ids to their content type, as
	// listings saw it, so playback can ask for a PUGC video under 1001.
	contentTypes map[string]int
	nextEpisode  map[string]string

	// Waiting prefetches can consume the preceding request's batch or cancel.
	playbackGate chan struct{}
	batch        playbackBatch
	recovery     playbackRecovery
	// fallbackBase is the playback fallback's API origin; tests point it
	// at a local server.
	fallbackBase string
	// routeHealth remembers recently working/failing local playback routes
	// so healthy fast routes are tried first on subsequent episodes.
	routeHealth playbackRouteHealth
}

// clientRuntime is what Reconfigure rebuilds from a Config.
type clientRuntime struct {
	profilePath       string
	remoteProfilePath string
	// profiles is the local SDK's device store, so the playback fallback
	// signs as the device the SDK registered, on disk or in memory.
	profiles       sdk.ProfileStore
	sdk            *sdk.Client
	remoteSDK      *sdk.Client
	imgClient      *http.Client
	commentClient  *http.Client
	mediaClient    *http.Client
	fallbackClient *http.Client
	playbackCfg    *playbackConfigStore
}

func New(cfg Config) (*Client, error) {
	rt, err := buildRuntime(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, clientRuntime: rt, commentOrigin: defaultCommentOrigin, playbackGate: make(chan struct{}, 1)}, nil
}

func (c *Client) noteContentType(id string, contentType int) {
	if id == "" || contentType <= 0 {
		return
	}
	c.mu.Lock()
	if c.contentTypes == nil || len(c.contentTypes) >= maxContentTypes {
		c.contentTypes = make(map[string]int)
	}
	c.contentTypes[id] = contentType
	c.mu.Unlock()
}

func (c *Client) contentType(id string) int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.contentTypes[id]
}

func (c *Client) Reconfigure(cfg Config) error {
	rt, err := buildRuntime(cfg)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.cfg = cfg
	c.clientRuntime = rt
	if c.commentOrigin == "" {
		c.commentOrigin = defaultCommentOrigin
	}
	c.mu.Unlock()
	c.routeHealth.reset()
	return nil
}

func (c *Client) sdkClient() *sdk.Client {
	c.mu.RLock()
	sc := c.sdk
	c.mu.RUnlock()
	return sc
}

func (c *Client) playbackClients() (local *sdk.Client, remote *sdk.Client) {
	c.mu.RLock()
	local, remote = c.sdk, c.remoteSDK
	c.mu.RUnlock()
	return local, remote
}

func (c *Client) imageClient() *http.Client {
	c.mu.RLock()
	hc := c.imgClient
	c.mu.RUnlock()
	return hc
}

// MediaClient returns an HTTP client for video stream fetches through the
// loopback proxy, honoring cfg.Direct without a total request timeout.
func (c *Client) MediaClient() *http.Client {
	c.mu.RLock()
	hc := c.mediaClient
	c.mu.RUnlock()
	return hc
}

func (c *Client) playbackConfigStore() *playbackConfigStore {
	c.mu.RLock()
	store := c.playbackCfg
	c.mu.RUnlock()
	return store
}

// CurrentPlaybackConfig returns the active signed/default playback route and
// signing parameters.
func (c *Client) CurrentPlaybackConfig() PlaybackConfig {
	return c.playbackConfigStore().Current()
}

// RefreshPlaybackConfig fetches, verifies, and activates the latest signed
// remote playback config immediately.
func (c *Client) RefreshPlaybackConfig(ctx context.Context) (PlaybackConfig, error) {
	return c.playbackConfigStore().RefreshNow(ctx)
}

func buildRuntime(cfg Config) (clientRuntime, error) {
	signerURL := strings.TrimSpace(cfg.SignerURL)
	signerToken := strings.TrimSpace(cfg.SignerToken)
	localPath, remotePath := resolveProfilePaths(cfg)
	localStore := newProfileStore(localPath)

	transport := newSDKTransport(cfg.Direct)

	localSC, err := sdk.NewClient(sdk.Options{
		Transport:     transport,
		ProfileStore:  localStore,
		RetryAttempts: 2,
	})
	if err != nil {
		return clientRuntime{}, err
	}

	var remoteSC *sdk.Client
	if signerURL != "" {
		remoteSC, err = sdk.NewClient(sdk.Options{
			Transport:     transport,
			ProfileStore:  newProfileStore(remotePath),
			SignerURL:     signerURL,
			SignerToken:   signerToken,
			RetryAttempts: 2,
		})
		if err != nil {
			return clientRuntime{}, err
		}
	}

	var playbackCfgPath string
	if dir := strings.TrimSpace(cfg.ProfileDir); dir != "" {
		playbackCfgPath = filepath.Join(dir, playbackConfigFile)
	}
	playbackCfg := newPlaybackConfigStore(
		cfg.PlaybackConfigURL,
		cfg.PlaybackConfigPublicKey,
		playbackCfgPath,
		newPlaybackConfigHTTPClient(),
	)

	return clientRuntime{
		profilePath:       localPath,
		remoteProfilePath: remotePath,
		profiles:          localStore,
		sdk:               localSC,
		remoteSDK:         remoteSC,
		imgClient:         newImageHTTPClient(cfg.Direct),
		commentClient:     newCommentHTTPClient(cfg.Direct),
		mediaClient:       newMediaHTTPClient(cfg.Direct),
		fallbackClient:    newFallbackHTTPClient(cfg.Direct),
		playbackCfg:       playbackCfg,
	}, nil
}

func resolveProfilePaths(cfg Config) (localPath, remotePath string) {
	dir := strings.TrimSpace(cfg.ProfileDir)
	if dir == "" {
		return "", ""
	}
	localPath = filepath.Join(dir, defaultProfileFile)
	if strings.TrimSpace(cfg.SignerURL) != "" {
		remotePath = filepath.Join(dir, remoteProfileFile)
	}
	return localPath, remotePath
}

type resilientProfileStore struct {
	inner *filestore.Store
}

func newProfileStore(path string) sdk.ProfileStore {
	if path == "" {
		return memstore.New()
	}
	return &resilientProfileStore{inner: filestore.New(path)}
}

func (s *resilientProfileStore) Load(ctx context.Context) (*sdk.DeviceProfile, error) {
	p, err := s.inner.Load(ctx)
	if err == nil || errors.Is(err, sdk.ErrProfileNotFound) || ctx.Err() != nil {
		return p, err
	}
	if isCorruptJSONError(err) {
		if rerr := s.inner.Reset(ctx); rerr == nil {
			return nil, sdk.ErrProfileNotFound
		}
	}
	return nil, err
}

func (s *resilientProfileStore) Save(ctx context.Context, p *sdk.DeviceProfile) error {
	return s.inner.Save(ctx, p)
}

func (s *resilientProfileStore) Reset(ctx context.Context) error {
	return s.inner.Reset(ctx)
}

func isCorruptJSONError(err error) bool {
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	return errors.As(err, &syn) || errors.As(err, &typ) || errors.Is(err, io.ErrUnexpectedEOF)
}

func newSDKTransport(direct bool) *rawHTTPTransport {
	tr := newHTTPTransport(direct)
	tr.DisableCompression = true
	return &rawHTTPTransport{
		direct: direct,
		client: &http.Client{Timeout: 30 * time.Second, Transport: tr},
	}
}

func newImageHTTPClient(direct bool) *http.Client {
	return &http.Client{Timeout: 15 * time.Second, Transport: newHTTPTransport(direct)}
}

func newFallbackHTTPClient(direct bool) *http.Client {
	return &http.Client{Timeout: 20 * time.Second, Transport: newHTTPTransport(direct)}
}

func newPlaybackConfigHTTPClient() *http.Client {
	return &http.Client{
		Timeout:   playbackConfigFetchTimeout,
		Transport: cloneDefaultHTTPTransport(),
	}
}

func newMediaHTTPClient(direct bool) *http.Client {
	return &http.Client{Transport: netproxy.NewTransport(hongguoProxy(direct))}
}

func newHTTPTransport(direct bool) *http.Transport {
	tr := cloneDefaultHTTPTransport()
	tr.Proxy = hongguoProxy(direct)
	return tr
}

func hongguoProxy(direct bool) func(*http.Request) (*url.URL, error) {
	if direct {
		return nil
	}
	return func(req *http.Request) (*url.URL, error) {
		cfg := httpproxy.FromEnvironment()
		proxy := &cfg.HTTPProxy
		if req.URL.Scheme == "https" {
			proxy = &cfg.HTTPSProxy
		}
		if *proxy == "" {
			if p := netproxy.System(req.URL.Scheme); p != nil {
				*proxy = p.String()
			}
		}
		return cfg.ProxyFunc()(req.URL)
	}
}

func cloneDefaultHTTPTransport() *http.Transport {
	var tr *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		tr = dt.Clone()
	} else {
		tr = &http.Transport{}
	}
	if tr.MaxIdleConns < 32 {
		tr.MaxIdleConns = 32
	}
	if tr.MaxIdleConnsPerHost < 16 {
		tr.MaxIdleConnsPerHost = 16
	}
	return tr
}

// The SDK replaces transport errors with a redacted URL. Keep the cause's
// category in the log without copying URLs, proxy addresses, or credentials.
func anonymousNetworkError(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var timeout interface{ Timeout() bool }
	var op *net.OpError
	var errno syscall.Errno
	var request *url.Error
	switch {
	case errors.As(err, &timeout) && timeout.Timeout():
		return "network timeout"
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed before the response was complete"
	case errors.As(err, &dns):
		if dns.IsNotFound {
			return "DNS name not found"
		}
		return "DNS lookup failed"
	case errors.As(err, &cert):
		return fmt.Sprintf("TLS certificate verification failed (%T)", cert.Err)
	case errors.As(err, &record):
		return "invalid TLS record"
	case errors.As(err, &alert):
		return alert.Error()
	case errors.As(err, &op) && errors.As(err, &errno):
		return fmt.Sprintf("%s %s: %s (errno %d)", op.Op, op.Net, errno.Error(), errno)
	case errors.As(err, &request):
		return fmt.Sprintf("request failed (%T)", request.Err)
	default:
		return fmt.Sprintf("request failed (%T)", err)
	}
}

type rawHTTPTransport struct {
	client *http.Client
	direct bool
}

func (t *rawHTTPTransport) Do(ctx context.Context, req *sdk.Request) (*sdk.Response, error) {
	if req == nil {
		return nil, errors.New("hg: nil request")
	}
	for name, value := range req.Headers {
		if strings.EqualFold(name, "Authorization") || (strings.EqualFold(name, "Cookie") && !guestCookieAllowed(value)) {
			return nil, fmt.Errorf("%w: credential header refused", sdk.ErrAuthenticationRequired)
		}
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	hreq, err := http.NewRequestWithContext(ctx, method, req.URL, bytes.NewReader(req.Body))
	if err != nil {
		return nil, err
	}
	for k, v := range req.Headers {
		hreq.Header.Set(k, v)
	}
	resp, err := t.client.Do(hreq)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			mode := "system"
			if t.direct {
				mode = "direct"
			}
			log.Printf("hongguo: anonymous %s %s (proxy=%s): %s", method, hreq.URL.Hostname(), mode, anonymousNetworkError(err))
		}
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	headers := make(map[string]string, len(resp.Header))
	captureNewReleaseContentTypes(ctx, req.URL, body)
	captureRaw(ctx, req.URL, body)
	for k, values := range resp.Header {
		if strings.EqualFold(k, "Set-Cookie") || strings.EqualFold(k, "Cookie") {
			continue
		}
		if len(values) > 0 {
			headers[k] = values[0]
		}
	}
	cookies := make(map[string]string)
	for _, cookie := range resp.Cookies() {
		if cookie.Name != "" {
			cookies[cookie.Name] = cookie.Value
		}
	}
	return &sdk.Response{
		StatusCode: resp.StatusCode,
		Headers:    headers,
		Body:       body,
		Cookies:    cookies,
	}, nil
}

func guestCookieAllowed(value string) bool {
	lower := strings.ToLower(value)
	if strings.Contains(lower, "session") || strings.Contains(lower, "odin_tt") {
		return false
	}
	return strings.Contains(value, "passport_csrf_token=;") &&
		strings.Contains(value, "install_id=") &&
		strings.Contains(value, "ttreq=")
}

type SearchFilter string

const (
	SearchAll       SearchFilter = ""
	SearchShortPlay SearchFilter = sdk.SearchFilterShortPlay
	SearchComic     SearchFilter = sdk.SearchFilterComic
	SearchAIComic   SearchFilter = sdk.SearchFilterAIComic
	SearchFilm      SearchFilter = sdk.SearchFilterFilm
)

func (c *Client) Search(ctx context.Context, query, cursor string, filter SearchFilter) (Page[Series], error) {
	opts := sdk.SearchOptions{Cursor: cursor}
	if filter != SearchAll {
		opts.Filters = []string{string(filter)}
	}
	ctx, rc := withRawCapture(ctx, searchTabPath)
	page, err := c.sdkClient().Search(ctx, query, opts)
	if err != nil {
		return Page[Series]{}, err
	}
	out := mapSummaryPage(page)
	out.Items = withSearchAlbums(out.Items, searchAlbums(rc.bytes()))
	for _, s := range out.Items {
		c.noteContentType(s.ID, s.ContentType)
	}
	return out, nil
}

func (c *Client) Suggest(ctx context.Context, prefix string) ([]string, error) {
	items, err := c.sdkClient().Suggest(ctx, prefix)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		word := strings.TrimSpace(firstNonEmpty(item.Text, item.Keyword))
		if word == "" {
			continue
		}
		if _, ok := seen[word]; ok {
			continue
		}
		seen[word] = struct{}{}
		out = append(out, word)
	}
	return out, nil
}

func (c *Client) HotSearch(ctx context.Context) (HotSearch, error) {
	hot, err := c.sdkClient().HotSearch(ctx)
	if err != nil {
		return HotSearch{}, err
	}
	return mapHotSearch(hot), nil
}

func (c *Client) ShortRank(ctx context.Context, content, board, cursor string) (ShortRankPage, error) {
	page, err := c.sdkClient().ShortRank(ctx, sdk.ShortRankQuery{
		Content: content,
		Board:   board,
		Cursor:  cursor,
	})
	if err != nil {
		return ShortRankPage{}, err
	}
	return mapShortRank(page), nil
}

func (c *Client) ShortFilterPanel(ctx context.Context, genre string) ([]FilterRow, error) {
	rows, err := c.sdkClient().ShortFilterPanel(ctx, genre)
	if err != nil {
		return nil, err
	}
	return mapFilterRows(rows, genre), nil
}

func (c *Client) ShortFilter(ctx context.Context, genre string, selected map[string]string, cursor string) (Page[Series], error) {
	selections := buildShortFilterSelections(genre, selected)
	page, err := c.sdkClient().ShortFilter(ctx, sdk.ShortFilterQuery{
		Selections: selections,
		Cursor:     cursor,
	})
	if err != nil {
		return Page[Series]{}, err
	}
	if page == nil {
		return Page[Series]{}, nil
	}
	return Page[Series]{
		Items:   mapSeriesSummaries(page.Items),
		Cursor:  page.Cursor,
		HasMore: page.HasMore,
	}, nil
}

func (c *Client) NewReleases(ctx context.Context, date, cursor string) (NewReleasePage, error) {
	ctx, captured := withNewReleaseCTCapture(ctx)
	page, err := c.sdkClient().NewReleases(ctx, sdk.NewReleaseQuery{
		Date:   date,
		Cursor: cursor,
	})
	if err != nil {
		return NewReleasePage{}, err
	}
	res := mapNewReleasePage(page, date)
	for i := range res.Items {
		if res.Items[i].ContentType == 0 {
			if ct := captured.byID[res.Items[i].ID]; ct != 0 {
				res.Items[i].ContentType = ct
			}
		}
		if res.Items[i].ContentType != 0 {
			c.noteContentType(res.Items[i].ID, res.Items[i].ContentType)
		}
	}
	return res, nil
}

func (c *Client) GetSeries(ctx context.Context, seriesID string) (Series, error) {
	sc := c.sdkClient()
	series, err := sc.GetSeries(ctx, seriesID)
	if err != nil {
		return Series{}, err
	}
	settleAlbum(ctx, sc, series)
	s := mapSeriesDetail(series)
	c.noteContentType(s.ID, s.ContentType)
	return s, nil
}

// GetSeriesBatch loads several series at once, those found in the order of
// seriesIDs. Invalid non-numeric IDs are skipped so one unexpected entry never
// fails the whole batch.
func (c *Client) GetSeriesBatch(ctx context.Context, seriesIDs []string) ([]Series, error) {
	valid := make([]string, 0, len(seriesIDs))
	seen := make(map[string]struct{}, len(seriesIDs))
	for _, id := range seriesIDs {
		id = strings.TrimSpace(id)
		if !isValidSeriesID(id) {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		valid = append(valid, id)
	}
	if len(valid) == 0 {
		return nil, nil
	}
	sc := c.sdkClient()
	details, err := sc.GetSeriesBatch(ctx, valid)
	if err != nil {
		return nil, err
	}
	out := make([]Series, 0, len(details))
	for _, d := range details {
		if d.Series != nil {
			settleAlbum(ctx, sc, d.Series)
			s := mapSeriesDetail(d.Series)
			c.noteContentType(s.ID, s.ContentType)
			out = append(out, s)
		}
	}
	return out, nil
}

func isValidSeriesID(id string) bool {
	if len(id) < 4 || len(id) > 25 {
		return false
	}
	for i := range len(id) {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
}

func (c *Client) ListEpisodes(ctx context.Context, seriesID string) ([]Episode, error) {
	sc := c.sdkClient()
	var (
		cursor string
		seen   = make(map[string]struct{})
		out    []Episode
	)
	for pageNum := 0; pageNum < maxEpisodePages; pageNum++ {
		page, err := sc.ListEpisodes(ctx, seriesID, sdk.EpisodeOptions{Cursor: cursor})
		if err != nil && pageNum == 0 && errors.Is(err, sdk.ErrAnonymousLimited) {
			if page, err = episodesElsewhere(ctx, sc, seriesID, err); page == nil && err == nil {
				return nil, nil // an announced season with none yet
			}
		}
		if err != nil {
			return nil, err
		}
		if page == nil {
			break
		}
		for _, ep := range page.Items {
			if ep.ID != "" {
				if _, ok := seen[ep.ID]; ok {
					continue
				}
				seen[ep.ID] = struct{}{}
			}
			idx := ep.Number
			if idx <= 0 {
				idx = len(out) + 1
			}
			title := strings.TrimSpace(ep.Title)
			if title == "" {
				title = fmt.Sprintf("第%d集", idx)
			}
			ct := cmp.Or(int(ep.ContentType), c.contentType(seriesID))
			c.noteContentType(ep.ID, ct)
			out = append(out, Episode{
				ID:          ep.ID,
				Index:       idx,
				Title:       title,
				Duration:    ep.Duration,
				CoverURL:    ep.CoverURL,
				ContentType: ct,
			})
		}
		if !page.HasMore || page.Cursor == "" || page.Cursor == cursor {
			break
		}
		cursor = page.Cursor
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Index < out[j].Index
	})
	c.rememberEpisodes(out)
	return out, nil
}

// episodesElsewhere answers for a series whose video_detail listed no
// episodes, which openhongguo calls ErrAnonymousLimited: the player's batch
// detail, a separate endpoint, lists them or says there are none. A 合集
// lists its videos only in album_detail. Only when the batch cannot answer
// does video_detail's own count decide, though that count comes from the
// same kind of answer that listed none (#924). nil, nil is a series with no
// episodes.
func episodesElsewhere(ctx context.Context, sc *sdk.Client, seriesID string, limited error) (*sdk.Page[model.Episode], error) {
	if details, err := sc.GetSeriesBatch(ctx, []string{seriesID}); err == nil && len(details) == 1 && details[0].Series != nil {
		switch {
		case len(details[0].Episodes) > 0:
			return &sdk.Page[model.Episode]{Items: details[0].Episodes}, nil
		case int(details[0].Series.ContentType) == ContentTypeAlbum:
			album, err := albumDetail(ctx, sc, seriesID)
			if err != nil || len(album.Episodes) == 0 {
				return nil, limited
			}
			return &sdk.Page[model.Episode]{Items: album.Episodes}, nil
		case details[0].Series.EpisodeCount == 0:
			return nil, nil
		}
		return nil, limited
	}
	if series, err := sc.GetSeries(ctx, seriesID); err == nil && series != nil && series.EpisodeCount == 0 {
		return nil, nil
	}
	return nil, limited
}

func (c *Client) Seasons(ctx context.Context, seriesID string) ([]Season, error) {
	album, err := c.sdkClient().Seasons(ctx, seriesID)
	if err != nil {
		return nil, err
	}
	if album == nil {
		return nil, nil
	}
	out := make([]Season, 0, len(album.Seasons))
	for _, s := range album.Seasons {
		label := strings.TrimSpace(s.Title)
		if s.Index > 0 {
			label = fmt.Sprintf("第%d季", s.Index)
		}
		releaseStatus := ReleaseReleased
		statusText := ""
		if s.EpisodeCount <= 0 {
			releaseStatus = ReleaseUpcoming
			statusText = "待上线"
		} else if s.SeriesID == seriesID {
			if s.Status == model.SeriesEnd {
				releaseStatus = ReleaseFinished
			} else {
				releaseStatus = ReleaseOngoing
			}
		}
		out = append(out, Season{
			SeriesID:      s.SeriesID,
			Title:         s.Title,
			Label:         label,
			CoverURL:      s.CoverURL,
			EpisodeCount:  s.EpisodeCount,
			ReleaseStatus: releaseStatus,
			StatusText:    statusText,
			Current:       s.SeriesID == seriesID,
		})
	}
	return out, nil
}

func (c *Client) SeriesRecommend(ctx context.Context, seriesID string) ([]Series, error) {
	rec, err := c.sdkClient().SeriesRecommend(ctx, seriesID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, nil
	}
	return mapSeriesSummaries(rec.Items), nil
}

func (c *Client) Person(ctx context.Context, userID string) (Person, error) {
	p, err := c.sdkClient().Person(ctx, userID)
	if err != nil {
		return Person{}, err
	}
	if p == nil {
		return Person{}, nil
	}
	intro := strings.TrimSpace(p.Description)
	if intro == "" {
		meta := append(append([]string(nil), p.Tags...), p.Labels...)
		intro = strings.Join(compactStrings(meta), " · ")
	}
	return Person{
		UserID:    firstNonEmpty(p.UserID, userID),
		Name:      p.Name,
		AvatarURL: p.AvatarURL,
		Intro:     intro,
	}, nil
}

func (c *Client) PersonWorks(ctx context.Context, userID, cursor string) (Page[Series], error) {
	page, err := c.sdkClient().PersonWorks(ctx, userID, cursor)
	if err != nil {
		return Page[Series]{}, err
	}
	if page == nil {
		return Page[Series]{}, nil
	}
	items := make([]Series, 0, len(page.Items))
	for _, w := range page.Items {
		cat := ""
		if len(w.Tags) > 0 {
			cat = w.Tags[0]
		}
		items = append(items, Series{
			ID:           w.SeriesID,
			Title:        w.Title,
			CoverURL:     w.CoverURL,
			Abstract:     w.Description,
			Score:        formatHeat(w.Heat),
			Category:     cat,
			EpisodeCount: w.EpisodeCount,
			Tags:         compactStrings(w.Tags),
		})
	}
	return Page[Series]{
		Items:   items,
		Cursor:  page.Cursor,
		HasMore: page.HasMore,
	}, nil
}

func shouldFallbackToRemoteSigner(err error) bool {
	return errors.Is(err, sdk.ErrAnonymousLimited) ||
		errors.Is(err, sdk.ErrSignatureRejected) ||
		errors.Is(err, sdk.ErrDeviceRejected) ||
		errors.Is(err, sdk.ErrSignerUnavailable)
}

func resolvePlaybackWith(ctx context.Context, sc *sdk.Client, episodeID string) (*model.Playback, error) {
	pb, err := sc.ResolvePlayback(ctx, episodeID, sdk.PlaybackOptions{})
	if err != nil {
		if !errors.Is(err, sdk.ErrDRMProtected) || pb == nil {
			return nil, err
		}
	}
	if pb == nil {
		return nil, fmt.Errorf("hg: empty playback response")
	}
	return pb, nil
}

const maxLocalBudgetWithRemote = 10 * time.Second

// ResolvePlayback resolves episodeID through the unified local playback route
// table (hgsign + signed PlaybackConfig), refreshes the signed remote config
// once on gateway failure, and renews the guest once if every route returned
// an empty 200. The optional remote signer remains the last fallback.
func (c *Client) ResolvePlayback(ctx context.Context, episodeID string) (Playback, error) {
	if strings.TrimSpace(episodeID) == "" {
		return Playback{}, errors.New("hg: empty episode ID")
	}
	if err := ctx.Err(); err != nil {
		return Playback{}, err
	}

	select {
	case c.playbackGate <- struct{}{}:
	case <-ctx.Done():
		return Playback{}, ctx.Err()
	}
	c.mu.RLock()
	localSC, remoteSC := c.sdk, c.remoteSDK
	cfgStore := c.playbackCfg
	fallbackBase := c.fallbackBase
	cfgURL := strings.TrimSpace(c.cfg.PlaybackConfigURL)
	ct := c.contentTypes[episodeID]
	c.mu.RUnlock()

	if fallbackBase == "" && cfgStore != nil {
		cfgStore.MaybeRefreshAsync()
	}

	localCtx := ctx
	var localCancel context.CancelFunc
	if remoteSC != nil {
		budget := maxLocalBudgetWithRemote
		if deadline, ok := ctx.Deadline(); ok {
			if half := time.Until(deadline) / 2; half > 0 && half < budget {
				budget = half
			}
		}
		localCtx, localCancel = context.WithTimeout(ctx, budget)
	}

	cfg := cfgStore.Current()
	pb, err := c.resolveLocalPlayback(localCtx, episodeID, ct, cfg)
	var gateway *PlaybackGatewayError
	if errors.As(err, &gateway) && localCtx.Err() == nil && (fallbackBase == "" || cfgURL != "") && cfgStore != nil {
		if newCfg, changed := cfgStore.RefreshOnFailure(localCtx); changed {
			c.routeHealth.reset()
			cfg = newCfg
			pb, err = c.resolveLocalPlayback(localCtx, episodeID, ct, cfg)
		}
	}
	if errors.As(err, &gateway) && localCtx.Err() == nil && c.recoverPlaybackDevice(localCtx, localSC, gateway) {
		c.batch = playbackBatch{}
		c.routeHealth.reset()
		pb, err = c.resolveLocalPlayback(localCtx, episodeID, ct, cfg)
	}
	<-c.playbackGate
	if localCancel != nil {
		localCancel()
	}
	if err == nil {
		return pb, nil
	}

	if remoteSC != nil && ctx.Err() == nil &&
		(shouldFallbackToRemoteSigner(err) || errors.Is(err, context.DeadlineExceeded)) {
		if rpb, rerr := c.resolveRemotePlayback(ctx, remoteSC, episodeID); rerr == nil {
			return rpb, nil
		} else {
			err = rerr
		}
	}
	return Playback{}, err
}

func (c *Client) resolveRemotePlayback(ctx context.Context, remoteSC *sdk.Client, episodeID string) (Playback, error) {
	pb, err := resolvePlaybackWith(ctx, remoteSC, episodeID)
	if err != nil {
		return Playback{}, err
	}
	out := mapPlayback(pb, episodeID)
	if pb.Protected {
		key, kerr := sdk.ContentKey(pb)
		if kerr != nil {
			return Playback{}, kerr
		}
		out.KeyHex = key.Hex
		out.Protected = true
	}
	return out, nil
}

func (c *Client) ListDanmaku(ctx context.Context, seriesID, episodeID string, startMs int64, cursor string) (DanmakuPage, error) {
	opts := sdk.DanmakuOptions{}
	if cursor != "" {
		opts.Cursor = cursor
	} else {
		if startMs < 0 {
			startMs = 0
		}
		opts.StartMs = startMs
	}
	page, err := c.sdkClient().ListDanmaku(ctx, seriesID, episodeID, opts)
	if err != nil {
		return DanmakuPage{}, err
	}
	if page == nil {
		return DanmakuPage{}, nil
	}
	items := make([]Danmaku, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, Danmaku{
			ID:        item.ID,
			At:        time.Duration(item.OffsetMS) * time.Millisecond,
			Text:      item.Text,
			Likes:     item.Likes,
			PlusOnes:  item.PlusOnes,
			CreatedAt: item.CreatedAt,
		})
	}
	return DanmakuPage{
		Items:   items,
		Cursor:  page.Cursor,
		HasMore: page.HasMore,
		Total:   int(page.Total),
	}, nil
}

func (c *Client) ResetDevice(ctx context.Context) error {
	select {
	case c.playbackGate <- struct{}{}:
		defer func() { <-c.playbackGate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	c.batch = playbackBatch{}
	c.routeHealth.reset()
	localSC, remoteSC := c.playbackClients()
	err := localSC.ResetDevice(ctx)
	if remoteSC != nil {
		if rerr := remoteSC.ResetDevice(ctx); err == nil && rerr != nil {
			err = rerr
		}
	}
	return err
}

func (c *Client) Image(ctx context.Context, rawURL string) ([]byte, error) {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("hg: invalid image url")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.imageClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("hg: image request failed with HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxImageBytes {
		return nil, fmt.Errorf("hg: image exceeds %d byte limit", maxImageBytes)
	}
	return data, nil
}

func mapSummaryPage(page *sdk.Page[model.SeriesSummary]) Page[Series] {
	if page == nil {
		return Page[Series]{}
	}
	return Page[Series]{
		Items:   mapSeriesSummaries(page.Items),
		Cursor:  page.Cursor,
		HasMore: page.HasMore,
	}
}

func mapSeriesSummaries(items []model.SeriesSummary) []Series {
	out := make([]Series, 0, len(items))
	for _, item := range items {
		out = append(out, Series{
			ID:           item.ID,
			Title:        item.Title,
			CoverURL:     item.CoverURL,
			Abstract:     item.Description,
			Category:     item.Category,
			EpisodeCount: item.EpisodeCount,
		})
	}
	return out
}

func mapSeriesDetail(m *model.Series) Series {
	if m == nil {
		return Series{}
	}
	releaseStatus := ReleaseOngoing
	finished := false
	if m.EpisodeCount <= 0 {
		releaseStatus = ReleaseUpcoming
	} else if m.Status == model.SeriesEnd {
		releaseStatus = ReleaseFinished
		finished = true
	}
	statusText := strings.TrimSpace(m.RightText)
	if isZeroEpisodeStatusText(statusText) {
		statusText = ""
	}
	s := Series{
		ID:            m.ID,
		Title:         m.Title,
		CoverURL:      m.CoverURL,
		Abstract:      m.Description,
		Category:      m.Category,
		StatusText:    statusText,
		AlbumID:       m.RelatedAlbumID,
		MultiSeason:   m.IsMultiSeason,
		EpisodeCount:  m.EpisodeCount,
		Finished:      finished,
		ReleaseStatus: releaseStatus,
		ContentType:   int(m.ContentType),
		FollowCount:   m.FollowCount,
		RelatedNovel:  mapRelatedNovel(m.Novel, m.RelatedNovelBookID),
	}

	var actors []string
	var tags []string
	if m.Category != "" {
		tags = append(tags, m.Category)
	}
	for _, row := range m.Rows {
		text := strings.TrimSpace(row.Text)
		if text == "" {
			continue
		}
		switch row.Kind {
		case model.InfoCategory:
			if s.Category == "" {
				s.Category = text
			}
			tags = append(tags, text)
		case model.InfoScore:
			if s.Score == "" {
				s.Score = text
			}
		case model.InfoTags, model.InfoPlotTag:
			tags = append(tags, splitList(text)...)
		case model.InfoTwoActors:
			actors = append(actors, parseActors(text)...)
		case model.InfoCreationStatus:
			if s.StatusText == "" && !isZeroEpisodeStatusText(text) {
				s.StatusText = text
			}
		}
	}
	if s.Score == "" && m.Heat > 0 {
		s.Score = formatHeat(m.Heat)
	}
	if s.StatusText == "" {
		if s.IsUpcoming() {
			s.StatusText = "暂未上线"
		} else {
			s.StatusText = formatSeriesStatus(m.Status, m.EpisodeCount)
		}
	}
	s.Actors = compactStrings(actors)
	s.Tags = compactStrings(tags)
	return s
}

func mapRelatedNovel(novel *model.Novel, fallbackBookID string) *RelatedNovel {
	var bookID string
	if novel != nil {
		bookID = cleanNovelBookID(novel.BookID)
	}
	if bookID == "" {
		bookID = cleanNovelBookID(fallbackBookID)
	}
	if bookID == "" {
		return nil
	}
	if novel == nil {
		return &RelatedNovel{
			BookID: bookID,
			Status: -1,
		}
	}
	return &RelatedNovel{
		BookID:     bookID,
		Title:      strings.TrimSpace(novel.Title),
		ShortTitle: strings.TrimSpace(novel.ShortTitle),
		Status:     int(novel.Status),
		Tags:       compactStrings(novel.Tags),
		Reads:      novel.Reads,
		CoverURL:   strings.TrimSpace(novel.CoverURL),
	}
}

func cleanNovelBookID(raw string) string {
	id := strings.TrimSpace(raw)
	if id == "" || id == "0" {
		return ""
	}
	return id
}

func mapHotSearch(hot *model.HotSearch) HotSearch {
	if hot == nil {
		return HotSearch{}
	}
	guesses := make([]string, 0, len(hot.Guesses))
	for _, g := range hot.Guesses {
		if title := strings.TrimSpace(g.Title); title != "" {
			guesses = append(guesses, title)
		}
	}
	boards := make([]HotBoard, 0, len(hot.Boards))
	for _, b := range hot.Boards {
		items := make([]HotItem, 0, len(b.Items)+len(b.Topics))
		for _, it := range b.Items {
			word := strings.TrimSpace(it.Title)
			if word == "" {
				continue
			}
			items = append(items, HotItem{
				Word:     word,
				SeriesID: it.SeriesID,
				Score:    firstNonEmpty(it.SearchScore, it.Heat, it.Tag),
			})
		}
		for _, tp := range b.Topics {
			word := strings.TrimSpace(firstNonEmpty(tp.Query, tp.Title))
			if word == "" {
				continue
			}
			items = append(items, HotItem{
				Word:  word,
				Score: tp.Heat,
			})
		}
		boards = append(boards, HotBoard{
			Name:  b.Name,
			Items: items,
		})
	}
	return HotSearch{
		Guesses: compactStrings(guesses),
		Boards:  boards,
	}
}

func mapShortRank(page *model.ShortRanking) ShortRankPage {
	if page == nil {
		return ShortRankPage{}
	}
	contents := make([]RankContent, 0, len(page.Contents))
	for _, rc := range page.Contents {
		boards := make([]RankBoard, 0, len(rc.Boards))
		for _, rb := range rc.Boards {
			boards = append(boards, RankBoard{
				ID:       rb.ID,
				Name:     rb.Name,
				Selected: rb.Selected,
			})
		}
		contents = append(contents, RankContent{
			ID:       rc.ID,
			Name:     rc.Name,
			Selected: rc.Selected,
			Boards:   boards,
		})
	}
	items := make([]RankItem, 0, len(page.Items))
	for _, it := range page.Items {
		pos := it.Position
		if pos == 0 {
			pos = it.Rank
		}
		intro := strings.TrimSpace(it.Intro)
		if intro == "" && len(it.Details) > 0 {
			intro = strings.Join(compactStrings(it.Details), " · ")
		}
		items = append(items, RankItem{
			Position:     pos,
			SeriesID:     it.SeriesID,
			Title:        it.Title,
			CoverURL:     it.CoverURL,
			Score:        it.Score,
			Actor:        it.Actor,
			UserID:       it.UserID,
			AvatarURL:    it.AvatarURL,
			Intro:        intro,
			EpisodeCount: it.EpisodeCount,
			Promoted:     it.Promoted,
		})
	}
	return ShortRankPage{
		Contents: contents,
		Content:  page.Content,
		Board:    page.Board,
		Cursor:   page.Cursor,
		HasMore:  page.HasMore,
		Items:    items,
	}
}

// mapFilterRows maps 红果's 分类 rows, each led by its no-choice: 红果 names
// a row by it, "全部主题", and lists no option for it, so one goes first,
// or a choice once made could not be taken back (#55).
func mapFilterRows(rows []model.FilterRow, genre string) []FilterRow {
	out := make([]FilterRow, 0, len(rows))
	for _, row := range rows {
		opts := make([]FilterOption, 0, len(row.Options)+1)
		if len(row.Options) > 0 && row.Options[0].Value != "" {
			name := row.Name
			if !strings.HasPrefix(name, "全部") {
				name = "全部" + name
			}
			opts = append(opts, FilterOption{Name: name})
		}
		for _, opt := range row.Options {
			opts = append(opts, FilterOption{Name: opt.Name, Value: opt.Value})
		}
		for i := range opts {
			if row.Key == "genre" {
				opts[i].Selected = opts[i].Value == genre
			} else {
				opts[i].Selected = i == 0 && opts[i].Value == ""
			}
		}
		out = append(out, FilterRow{
			Key:     row.Key,
			Name:    row.Name,
			Options: opts,
		})
	}
	return out
}

func buildShortFilterSelections(genre string, selected map[string]string) map[string][]string {
	var out map[string][]string
	for k, v := range selected {
		val := strings.TrimSpace(v)
		if k == "" || val == "" {
			continue
		}
		if out == nil {
			out = make(map[string][]string)
		}
		out[k] = []string{val}
	}
	g := strings.TrimSpace(genre)
	if g != "" && (out == nil || len(out["genre"]) == 0) {
		if out == nil {
			out = make(map[string][]string)
		}
		out["genre"] = []string{g}
	}
	return out
}

func mapNewReleasePage(page *model.NewReleasePage, reqDate string) NewReleasePage {
	if page == nil {
		return NewReleasePage{}
	}
	activeDate := firstNonEmpty(page.Date, reqDate)
	days := make([]NewReleaseDay, 0, len(page.Dates))
	for _, d := range page.Dates {
		days = append(days, NewReleaseDay{
			Date:     d,
			Label:    formatReleaseDayLabel(d),
			Selected: d != "" && d == activeDate,
		})
	}
	items := make([]Series, 0, len(page.Items))
	for _, nr := range page.Items {
		cat := ""
		if len(nr.Categories) > 0 {
			cat = nr.Categories[0]
		}
		status := strings.TrimSpace(nr.Note)
		releaseStatus := ReleaseUpcoming
		if nr.Online {
			releaseStatus = ReleaseReleased
			if status == "" {
				status = "已上线"
			}
		} else if status == "" {
			if !nr.PublishAt.IsZero() {
				status = nr.PublishAt.Format("01-02上线")
			} else {
				status = "暂未上线"
			}
		}
		items = append(items, Series{
			ID:            nr.SeriesID,
			Title:         nr.Title,
			CoverURL:      nr.CoverURL,
			Abstract:      nr.Description,
			Score:         nr.Heat,
			Category:      cat,
			StatusText:    status,
			EpisodeCount:  nr.EpisodeCount,
			ReleaseStatus: releaseStatus,
			Tags:          compactStrings(nr.Categories),
			PublishAt:     nr.PublishAt,
		})
	}
	return NewReleasePage{
		Days:    days,
		Items:   items,
		Cursor:  page.Cursor,
		HasMore: page.HasMore,
	}
}

func mapPlayback(pb *model.Playback, fallbackEpisodeID string) Playback {
	streams := make([]Stream, 0, len(pb.Streams))
	for _, s := range pb.Streams {
		streams = append(streams, Stream{
			Definition: s.Definition,
			Quality:    s.Quality,
			Codec:      s.Codec,
			URL:        s.URL,
			BackupURL:  s.BackupURL,
			Encryption: s.Encryption,
			Width:      s.Width,
			Height:     s.Height,
			Bitrate:    s.Bitrate,
			Size:       s.Size,
			HLS:        s.HLS,
			Dash:       s.Dash,
			Protected:  s.Protected,
		})
	}
	var expiresAt time.Time
	if pb.ExpiresAt > 0 {
		expiresAt = time.Unix(pb.ExpiresAt, 0)
	}
	return Playback{
		EpisodeID: firstNonEmpty(pb.EpisodeID, fallbackEpisodeID),
		VideoID:   pb.VideoID,
		AudioURL:  pb.AudioURL,
		Duration:  time.Duration(pb.DurationSeconds) * time.Second,
		ExpiresAt: expiresAt,
		Protected: pb.Protected,
		Streams:   streams,
	}
}

func formatReleaseDayLabel(yyyymmdd string) string {
	t, err := time.Parse("20060102", yyyymmdd)
	if err != nil {
		return yyyymmdd
	}
	return fmt.Sprintf("%d月%d日", t.Month(), t.Day())
}

func formatSeriesStatus(status model.SeriesStatus, epCount int) string {
	switch status {
	case model.SeriesEnd:
		if epCount > 0 {
			return fmt.Sprintf("全%d集", epCount)
		}
		return "已完结"
	case model.SeriesUpdating:
		if epCount > 0 {
			return fmt.Sprintf("更新至%d集", epCount)
		}
		return "连载中"
	case model.SeriesUpdatedToday:
		return "今日更新"
	case model.SeriesUpdateStopped:
		return "已停更"
	default:
		return ""
	}
}

func formatHeat(heat int64) string {
	if heat <= 0 {
		return ""
	}
	if heat >= 10000 {
		return fmt.Sprintf("%.1f万热度", float64(heat)/10000.0)
	}
	return fmt.Sprintf("%d热度", heat)
}

func parseActors(raw string) []string {
	s := strings.TrimSpace(raw)
	for _, prefix := range []string{"演员·", "主演·", "演员:", "演员：", "主演:", "主演："} {
		s = strings.TrimPrefix(s, prefix)
	}
	return splitList(s)
}

func splitList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case ' ', '\t', '、', '/', ',', '，', '·', '|':
			return true
		default:
			return false
		}
	})
	return compactStrings(fields)
}

func compactStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		v := strings.TrimSpace(item)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
