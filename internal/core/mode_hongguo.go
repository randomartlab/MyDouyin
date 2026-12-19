package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/fq"
	"douyin/internal/hg"
	"douyin/internal/hub"
	"douyin/internal/media"
)

func init() { constructors[ModeHongguo] = newHongguoMode }

// newHGService builds MyHongguo's catalog client; tests swap in a fake.
var newHGService = func(c hg.Config) (hg.Service, error) { return hg.New(c) }

// newHGAccount is the signed-in side over svc, nil when svc cannot hold an
// account (no profile directory, or not the real client).
var newHGAccount = func(svc hg.Service, profileDir string) hgAccount {
	if c, ok := svc.(*hg.Client); ok && profileDir != "" {
		return hg.NewAccountService(c)
	}
	return nil
}

// hgAccount is what MyHongguo uses of *hg.AccountService.
type hgAccount interface {
	LoggedIn() bool
	CurrentAccount() hg.Account
	Logout() error
	QRGenerate(ctx context.Context) (hg.QRCode, error)
	QRPoll(ctx context.Context, attemptID string) (hg.QRPollResult, error)
	QRComplete(ctx context.Context, attemptID string) (hg.Account, error)
	UploadCloudProgress(ctx context.Context, p hg.CloudProgress) error
	SetCloudFavorite(ctx context.Context, seriesID string, add bool) ([]hg.CloudFavorite, error)
	CloudFavorites(ctx context.Context) ([]hg.CloudFavorite, error)
	CloudHistory(ctx context.Context, bookType, offset, limit int) (hg.CloudHistoryPage, error)
	CloudReservations(ctx context.Context, online bool) ([]hg.CloudReservation, error)
	DeleteCloudReservations(ctx context.Context, itemIDs []string, online bool) ([]hg.CloudReservation, error)
}

type hgPendingProgress struct {
	progress hg.CloudProgress
	urgent   bool
}

// hongguoMode is MyHongguo: 红果短剧 through internal/hg, with the desktop's
// local watch history (hongguo-history.json) and the official QR account.
type hongguoMode struct {
	base
	e    *env
	svc  hg.Service
	hist *hg.HistoryStore
	acct hgAccount

	series   *adaptCache[hg.Series]
	episodes *adaptCache[[]hg.Episode]
	seasons  *adaptCache[[]hg.Season]

	mu            sync.Mutex
	lastUpload    map[string]time.Time
	pendingUpload map[string]hgPendingProgress
	uploadTimer   *time.Timer
	uploadBusy    bool
	uploadRetries int
	closed        bool
	cloudSyncedAt time.Time
	cloudSyncDone chan struct{}
	cloudFavs     map[string]hg.Series
}

func newHongguoMode(e *env) (adapter, error) {
	svc, err := newHGService(hg.Config{ProfileDir: e.profileDir})
	if err != nil {
		return nil, err
	}
	histPath := ""
	if e.profileDir != "" {
		histPath = filepath.Join(e.profileDir, "hongguo-history.json")
	}
	hist, err := hg.NewHistoryStore(histPath)
	if err != nil {
		hist, _ = hg.NewHistoryStore("")
	}
	return &hongguoMode{
		e: e, svc: svc, hist: hist, acct: newHGAccount(svc, e.profileDir),
		series:        newAdaptCache[hg.Series](64),
		episodes:      newAdaptCache[[]hg.Episode](16),
		seasons:       newAdaptCache[[]hg.Season](32),
		lastUpload:    map[string]time.Time{},
		pendingUpload: map[string]hgPendingProgress{},
		cloudFavs:     map[string]hg.Series{},
	}, nil
}

func (h *hongguoMode) signedIn() bool { return h.acct != nil && h.acct.LoggedIn() }

func (h *hongguoMode) isFavorited(seriesID string) bool {
	if h.hist.IsFavorited(seriesID) {
		return true
	}
	h.mu.Lock()
	_, cloud := h.cloudFavs[seriesID]
	h.mu.Unlock()
	return cloud && h.signedIn()
}

func (h *hongguoMode) cachedSeasons(id string) []hg.Season {
	seasons, _ := h.seasons.get(id)
	return seasons
}

// syncCloudHistory pulls the signed-in account's watch history at most once
// per hgCloudSyncTTL (unless force is true), coalesces concurrent callers, and
// merges newer/further-ahead cloud records into h.hist on disk (#505).
func (h *hongguoMode) syncCloudHistory(ctx context.Context, force bool) error {
	if !h.signedIn() {
		return nil
	}
	h.mu.Lock()
	if !force && !h.cloudSyncedAt.IsZero() && time.Since(h.cloudSyncedAt) < hgCloudSyncTTL {
		h.mu.Unlock()
		return nil
	}
	if done := h.cloudSyncDone; done != nil {
		h.mu.Unlock()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	done := make(chan struct{})
	h.cloudSyncDone = done
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		h.cloudSyncDone = nil
		h.mu.Unlock()
		close(done)
	}()

	cloud, err := hg.ReadCloudHistory(ctx, h.acct)
	if err != nil {
		return err
	}
	if h.hist.MergeCloudHistory(cloud) > 0 {
		_ = h.hist.Flush()
	}
	h.mu.Lock()
	h.cloudSyncedAt = time.Now()
	h.mu.Unlock()
	return nil
}

func (h *hongguoMode) syncCloudFavorites(ctx context.Context) error {
	if !h.signedIn() {
		return nil
	}
	cloud, err := h.acct.CloudFavorites(ctx)
	if err != nil {
		return err
	}
	favSet := make(map[string]hg.Series, len(cloud))
	for _, f := range cloud {
		favSet[f.Series.ID] = f.Series
	}
	h.mu.Lock()
	h.cloudFavs = favSet
	h.mu.Unlock()
	return nil
}

func (h *hongguoMode) Info(context.Context) ModeInfo {
	return ModeInfo{Ready: true, SignedIn: h.signedIn()}
}

const (
	hgChRecommend = "recommend"
	hgChDiscover  = "discover"
	hgChLive      = "live_action"
	hgChComic     = "comic"
	hgChRank      = "rank"
	hgChTrack     = "track"
)

// hgDiscoverChannel is the Discover channel each tab reads, as the
// desktop's hgDiscoverChannels. 刷剧 and 推荐 read the same one: 刷剧
// plays it drama after drama, 推荐 shows it as posters.
var hgDiscoverChannel = map[string]string{hgChRecommend: "推荐", hgChDiscover: "推荐", hgChLive: "真人剧", hgChComic: "漫剧"}

// Channels keeps 刷剧 on the "recommend" ID the phone and iOS clients have
// always swiped (#896); 推荐's posters moved to "discover" (#935).
func (h *hongguoMode) Channels(context.Context) ([]ChannelTab, error) {
	return []ChannelTab{
		{ID: hgChRecommend, Title: "刷剧", Kind: "short_feed"},
		{ID: hgChDiscover, Title: "推荐", Kind: "grid"},
		{ID: hgChLive, Title: "真人剧", Kind: "grid"},
		{ID: hgChComic, Title: "漫剧", Kind: "grid"},
		{ID: hgChRank, Title: "榜单", Kind: "grid"},
		{ID: hgChTrack, Title: "追剧", Kind: "mine"},
	}, nil
}

func (h *hongguoMode) Feed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	ch := q.Channel
	if ch == "" {
		ch = hgChRecommend
	}
	if name, ok := hgDiscoverChannel[ch]; ok {
		var p hg.Page[hg.Series]
		var err error
		theme := q.Filter.Get("theme")
		if ch == hgChDiscover && theme != "" && theme != "all" {
			key, value, ok := strings.Cut(theme, ":")
			if !ok || !slices.Contains(hgThemeRows, key) || strings.TrimSpace(value) == "" {
				return FeedPage{}, errBadRequest("无效的红果题材")
			}
			p, err = h.svc.ShortFilter(ctx, "", map[string]string{key: value}, q.Cursor)
		} else {
			p, err = h.svc.Discover(ctx, name, q.Cursor)
		}
		if err != nil {
			return FeedPage{}, hgError(err)
		}
		more := p.HasMore && p.Cursor != "" && p.Cursor != q.Cursor
		out := FeedPage{Items: h.cards(p.Items), NextCursor: hgNext(more, p.Cursor), HasMore: more}
		if ch == hgChDiscover && theme == "all" && q.Cursor == "" {
			panelCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if rows, err := h.svc.ShortFilterPanel(panelCtx, ""); err == nil {
				out.Filters = hgThemeFilters(rows)
			}
		}
		return out, nil
	}
	switch ch {
	case hgChRank:
		return h.rank(ctx, q)
	case hgChTrack:
		return h.track(ctx, q.Filter)
	}
	return FeedPage{}, errNotFound("未知频道：" + q.Channel)
}

var hgThemeRows = []string{"category_dim_theme", "category_dim_role", "category_dim_epoch"}

// Keep the original dimension in each value so ShortFilter gets the right key.
func hgThemeFilters(rows []hg.FilterRow) []FilterGroup {
	options := []FilterOption{{Value: "all", Label: "全部"}}
	labels := map[string]bool{"全部": true}
	for _, key := range hgThemeRows {
		i := slices.IndexFunc(rows, func(row hg.FilterRow) bool { return row.Key == key })
		if i < 0 {
			continue
		}
		values := make(map[string]bool)
		for _, opt := range rows[i].Options {
			name, value := strings.TrimSpace(opt.Name), strings.TrimSpace(opt.Value)
			if name == "" || value == "" || labels[name] || values[value] {
				continue
			}
			labels[name], values[value] = true, true
			options = append(options, FilterOption{Value: key + ":" + value, Label: name})
		}
	}
	if len(options) == 1 {
		return nil
	}
	return []FilterGroup{{Key: "theme", Label: "题材", Options: options}}
}

func hgNext(more bool, cursor string) string {
	if !more {
		return ""
	}
	return cursor
}

// rank is 榜单: the content and board filters come from the site's page.
func (h *hongguoMode) rank(ctx context.Context, q FeedQuery) (FeedPage, error) {
	p, err := h.svc.ShortRank(ctx, q.Filter.Get("content"), q.Filter.Get("board"), q.Cursor)
	if err != nil {
		return FeedPage{}, hgError(err)
	}
	out := FeedPage{NextCursor: hgNext(p.HasMore, p.Cursor), HasMore: p.HasMore && p.Cursor != "", Items: []MediaCard{}}
	content := FilterGroup{Key: "content", Label: "内容"}
	board := FilterGroup{Key: "board", Label: "榜单"}
	for _, c := range p.Contents {
		content.Options = append(content.Options, FilterOption{Value: c.ID, Label: c.Name})
		if c.ID == p.Content || (p.Content == "" && c.Selected) {
			for _, b := range c.Boards {
				board.Options = append(board.Options, FilterOption{Value: b.ID, Label: b.Name})
			}
		}
	}
	for _, g := range []FilterGroup{content, board} {
		if len(g.Options) > 0 {
			out.Filters = append(out.Filters, g)
		}
	}
	// ShortRank's Score is usually heat. Series details carry the user
	// rating, falling back to heat when no rating was published.
	var missing []string
	for _, it := range p.Items {
		if rating, _ := hgRating(it.Score); it.SeriesID == "" || rating != "" {
			continue
		}
		if _, ok := h.series.get(it.SeriesID); !ok {
			missing = append(missing, it.SeriesID)
		}
	}
	if len(missing) > 0 {
		// Optional enrichment must not hold up the board on a slow connection.
		detailCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		series, _ := h.svc.GetSeriesBatch(detailCtx, missing)
		cancel()
		for _, s := range series {
			h.series.put(s.ID, s)
		}
	}
	for _, it := range p.Items {
		if it.SeriesID == "" {
			continue
		}
		c := h.card(hg.Series{ID: it.SeriesID, Title: it.Title, CoverURL: it.CoverURL, Score: it.Score, Abstract: it.Intro, EpisodeCount: it.EpisodeCount})
		rating, numeric := hgRating(it.Score)
		if rating == "" {
			if numeric {
				c.Score = ""
			}
			if s, ok := h.series.get(it.SeriesID); ok {
				rating, _ = hgRating(s.Score)
			}
		}
		if rating != "" {
			c.Extra["rating"] = rating
		}
		c.Author, c.AuthorID = it.Actor, it.UserID
		if it.Position > 0 {
			c.Badge = "TOP " + strconv.Itoa(it.Position)
		}
		out.Items = append(out.Items, c)
	}
	return out, nil
}

func hgRating(text string) (string, bool) {
	value := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), "分"))
	n, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return "", false
	}
	if n > 0 && n <= 10 {
		return value, true
	}
	return "", true
}

type hgMergedFav struct {
	entry       hg.WatchEntry
	shelfIndex  int
	contentType int
	inHG        bool
	inFQ        bool
	// resume is a later season of a followed drama, watched but not
	// followed: listed beside the seasons followed so a click resumes it
	// (#937), never standing in for them (#1078).
	resume bool
}

func (h *hongguoMode) hydrateFanqieVideoFavorites(ctx context.Context, fqSvc *fq.Service, favs []fq.CloudVideoFavorite) []fq.CloudVideoFavorite {
	if len(favs) == 0 || fqSvc == nil || h.svc == nil {
		return favs
	}
	var missing []string
	for _, vf := range favs {
		if vf.SeriesID != "" && (vf.Title == "" || vf.CoverURL == "" || vf.EpisodeCount == 0) {
			missing = append(missing, vf.SeriesID)
		}
	}
	if len(missing) == 0 {
		return favs
	}
	const batchSize = 20
	var patches []fq.CloudVideoFavorite
	for i := 0; i < len(missing); i += batchSize {
		end := min(i+batchSize, len(missing))
		seriesList, err := h.svc.GetSeriesBatch(ctx, missing[i:end])
		if err != nil {
			continue
		}
		for _, s := range seriesList {
			if s.ID == "" {
				continue
			}
			patches = append(patches, fq.CloudVideoFavorite{
				SeriesID:     s.ID,
				Title:        s.Title,
				CoverURL:     s.CoverURL,
				Abstract:     s.Abstract,
				EpisodeCount: s.EpisodeCount,
				ContentType:  s.ContentType,
			})
		}
	}
	if len(patches) == 0 {
		return favs
	}
	if fqSvc.HydrateVideoFavorites(patches) > 0 {
		return fqSvc.ListVideoFavorites()
	}
	return favs
}

func (h *hongguoMode) fanqiePeer() *fanqieMode {
	if a := h.e.loadedPeerMode(ModeFanqie); a != nil {
		fm, _ := a.(*fanqieMode)
		return fm
	}
	if h.e.profileDir == "" {
		return nil
	}
	fqDir := filepath.Join(h.e.profileDir, "fanqie")
	if !hgPathExists(filepath.Join(fqDir, "fanqie-shelf.json")) && !hgPathExists(filepath.Join(fqDir, "fanqie-session.json")) {
		return nil
	}
	a, err := h.e.peerMode(ModeFanqie)
	if err != nil {
		return nil
	}
	fm, _ := a.(*fanqieMode)
	return fm
}

func hgPathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (h *hongguoMode) loadFanqieVideoFavorites(ctx context.Context) []fq.CloudVideoFavorite {
	fm := h.fanqiePeer()
	if fm == nil {
		return nil
	}
	favs := fm.videoFavoritesForMerge(ctx)
	if len(favs) == 0 {
		return nil
	}
	return h.hydrateFanqieVideoFavorites(ctx, fm.svc, favs)
}

func (h *hongguoMode) track(ctx context.Context, filter url.Values) (FeedPage, error) {
	tab := filter.Get("track")
	options := []FilterOption{{Value: "favorites", Label: "我的追剧"}, {Value: "recent", Label: "最近观看"}}
	signedIn := h.signedIn()
	if signedIn {
		options = append(options, FilterOption{Value: "reservations", Label: "我的预约"})
	}
	out := FeedPage{Items: []MediaCard{}, Filters: []FilterGroup{{Key: "track", Label: "追剧", Options: options}}}
	var err error
	switch tab {
	case "", "favorites":
		var extraFilters []FilterGroup
		out.Items, extraFilters, err = h.trackFavorites(ctx, signedIn, filter.Get("source"))
		out.Filters = append(out.Filters, extraFilters...)
	case "recent":
		out.Items, err = h.trackRecent(ctx, signedIn)
	case "reservations":
		if !signedIn {
			return FeedPage{}, ErrNeedLogin("登录红果短剧后查看预约")
		}
		out.Items, err = h.trackReservations(ctx)
	default:
		return FeedPage{}, errBadRequest("未知追剧标签：" + tab)
	}
	return out, hgError(err)
}

func (h *hongguoMode) trackFavorites(ctx context.Context, signedIn bool, sourceFilter string) ([]MediaCard, []FilterGroup, error) {
	local := h.hist.Favorites()
	records := make(map[string]hgMergedFav, len(local))
	for i, e := range local {
		records[e.SeriesID] = hgMergedFav{entry: e, inHG: true, shelfIndex: i}
	}
	var cloudErr error
	if signedIn {
		cloud, err := h.acct.CloudFavorites(ctx)
		if err != nil {
			cloudErr = err
		} else {
			favSet := make(map[string]hg.Series, len(cloud))
			for _, f := range cloud {
				if f.Series.ID == "" {
					continue
				}
				favSet[f.Series.ID] = f.Series
			}
			h.mu.Lock()
			h.cloudFavs = favSet
			h.mu.Unlock()
			for i, f := range cloud {
				if f.Series.ID == "" {
					continue
				}
				rec := records[f.Series.ID]
				rec.shelfIndex = i - len(cloud) // Phone shelf precedes device-only favorites.
				if !rec.inHG {
					rec.entry, _ = h.hist.Get(f.Series.ID)
				}
				if f.CollectedAt.After(rec.entry.UpdatedAt) {
					rec.entry.UpdatedAt = f.CollectedAt
				}
				rec.entry = hgTrackMetadata(rec.entry, f.Series)
				rec.contentType = cmp.Or(rec.contentType, f.Series.ContentType)
				rec.inHG = true
				records[f.Series.ID] = rec
			}
		}
	}
	// Keep existing shelf progress for standalone favorites. Use the latest
	// account history to find watched seasons beyond the shelf.
	if signedIn && len(records) > 0 {
		_ = h.syncCloudHistory(ctx, false)
	}
	favorites := make([]hg.WatchEntry, 0, len(records))
	for _, rec := range records {
		favorites = append(favorites, rec.entry)
	}
	resumes := map[string]hgMergedFav{}
	for id, latest := range hg.FavoriteResumes(favorites, h.hist.Recent(), h.cachedSeasons) {
		if _, followed := records[latest.SeriesID]; followed || id == latest.SeriesID {
			continue
		}
		rec, origin := resumes[latest.SeriesID], records[id]
		if !rec.resume || origin.shelfIndex < rec.shelfIndex {
			rec.shelfIndex = origin.shelfIndex
		}
		rec.entry, rec.contentType, rec.inHG, rec.resume = latest, cmp.Or(rec.contentType, origin.contentType), true, true
		resumes[latest.SeriesID] = rec
	}
	maps.Copy(records, resumes)
	fqFavs := h.loadFanqieVideoFavorites(ctx)
	if cloudErr != nil && len(local) == 0 && len(fqFavs) == 0 {
		return nil, nil, cloudErr
	}
	for _, vf := range fqFavs {
		if vf.SeriesID == "" {
			continue
		}
		rec, exists := records[vf.SeriesID]
		if !exists {
			rec.shelfIndex = len(local)
			rec.entry, _ = h.hist.Get(vf.SeriesID)
		}
		vfTime := vf.UpdatedAt
		if vf.CollectedAt.After(vfTime) {
			vfTime = vf.CollectedAt
		}
		if vfTime.After(rec.entry.UpdatedAt) {
			rec.entry.UpdatedAt = vfTime
		}
		rec.entry = hgTrackMetadata(rec.entry, hg.Series{
			ID:           vf.SeriesID,
			Title:        firstNonEmptyString(vf.Title, "剧集 "+vf.SeriesID),
			CoverURL:     vf.CoverURL,
			EpisodeCount: vf.EpisodeCount,
		})
		rec.contentType = cmp.Or(rec.contentType, vf.ContentType)
		rec.inFQ, rec.resume = true, false
		records[vf.SeriesID] = rec
	}

	ordered := slices.Collect(maps.Values(records))
	slices.SortFunc(ordered, func(a, b hgMergedFav) int {
		if sourceFilter != "fanqie" && a.shelfIndex != b.shelfIndex {
			return cmp.Compare(a.shelfIndex, b.shelfIndex)
		}
		if a.resume != b.resume { // A drama resumes ahead of its seasons followed.
			if a.resume {
				return -1
			}
			return 1
		}
		return cmp.Or(b.entry.UpdatedAt.Compare(a.entry.UpdatedAt), strings.Compare(a.entry.SeriesID, b.entry.SeriesID))
	})
	favCard := func(r hgMergedFav) MediaCard {
		card := h.entryCard(r.entry)
		if r.resume {
			card.Subtitle = strings.TrimSuffix("续看 · "+card.Subtitle, " · ")
		}
		return card
	}
	hasFQ := slices.ContainsFunc(ordered, func(r hgMergedFav) bool { return r.inFQ })
	if !hasFQ {
		out := make([]MediaCard, 0, len(ordered))
		for _, r := range ordered {
			out = append(out, favCard(r))
		}
		return out, nil, nil
	}

	extraFilters := []FilterGroup{{
		Key:   "source",
		Label: "来源",
		Options: []FilterOption{
			{Value: "all", Label: "全部"},
			{Value: "hongguo", Label: "红果"},
			{Value: "fanqie", Label: "番茄"},
		},
	}}
	out := make([]MediaCard, 0, len(ordered))
	for _, r := range ordered {
		switch sourceFilter {
		case "hongguo":
			if !r.inHG {
				continue
			}
		case "fanqie":
			if !r.inFQ {
				continue
			}
		}
		card := favCard(r)
		if r.contentType > 0 {
			card.Extra["contentType"] = r.contentType
		}
		switch {
		case r.inHG && r.inFQ:
			card.Badge = "两端"
			card.Extra["favSource"] = "both"
		case r.inFQ:
			card.Badge = "番茄"
			card.Extra["favSource"] = "fanqie"
			card.Extra["fanqieOnly"] = true
		default:
			card.Badge = "红果"
			card.Extra["favSource"] = "hongguo"
		}
		out = append(out, card)
	}
	return out, extraFilters, nil
}

func (h *hongguoMode) trackRecent(ctx context.Context, signedIn bool) ([]MediaCard, error) {
	var cloudErr error
	if signedIn {
		cloudErr = h.syncCloudHistory(ctx, true)
	}
	local := h.hist.Recent()
	if cloudErr != nil && len(local) == 0 {
		return nil, cloudErr
	}
	entries := make(map[string]hg.WatchEntry, len(local))
	for _, e := range local {
		entries[e.SeriesID] = e
	}
	return h.trackCards(entries), nil
}

func hgTrackMetadata(e hg.WatchEntry, s hg.Series) hg.WatchEntry {
	e.SeriesID = s.ID
	e.AlbumID = cmp.Or(e.AlbumID, s.AlbumID)
	e.Title = cmp.Or(e.Title, s.Title)
	e.CoverURL = cmp.Or(e.CoverURL, s.CoverURL)
	e.EpisodeCount = cmp.Or(e.EpisodeCount, s.EpisodeCount)
	return e
}

func (h *hongguoMode) trackCards(entries map[string]hg.WatchEntry) []MediaCard {
	out := make([]MediaCard, 0, len(entries))
	ordered := slices.Collect(maps.Values(entries))
	slices.SortFunc(ordered, func(a, b hg.WatchEntry) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), strings.Compare(a.SeriesID, b.SeriesID))
	})
	for _, e := range ordered {
		out = append(out, h.entryCard(e))
	}
	return out
}

func hgCoreSeriesDone(e hg.WatchEntry) bool {
	if e.EpisodeCount <= 0 || e.EpisodeIndex < e.EpisodeCount {
		return false
	}
	return e.EpisodeCount > 1 || e.Finished || (e.Duration > 0 && e.Position >= e.Duration-5*time.Second)
}

func (h *hongguoMode) trackReservations(ctx context.Context) ([]MediaCard, error) {
	upcoming, upcomingErr := h.acct.CloudReservations(ctx, false)
	online, onlineErr := h.acct.CloudReservations(ctx, true)
	if len(upcoming)+len(online) == 0 {
		return []MediaCard{}, errors.Join(upcomingErr, onlineErr)
	}
	out := make([]MediaCard, 0, len(upcoming)+len(online))
	seen := make(map[string]bool)
	for _, r := range slices.Concat(online, upcoming) {
		id := strings.TrimPrefix(r.Series.ID, "reservation:")
		if seen[id] {
			continue
		}
		seen[id] = true
		card := h.card(r.Series)
		card.Badge = "已预约"
		card.Subtitle = r.PublishText
		if r.Online {
			card.Badge = "已上线"
			if e, ok := h.hist.Get(r.Series.ID); ok {
				if e.EpisodeCount <= 0 {
					e.EpisodeCount = r.Series.EpisodeCount
				}
				if hgCoreSeriesDone(e) {
					card.Subtitle = "已看完"
				}
			}
		} else if card.Subtitle == "" && !r.PublishAt.IsZero() {
			card.Subtitle = r.PublishAt.Local().Format("1月2日上线")
		}
		card.Extra["isReservation"] = true
		card.Extra["reservationOnline"] = r.Online
		card.Extra["subscribeItemId"] = cmp.Or(r.ItemID, id)
		if !r.Playable {
			card.Extra["reservationOnly"] = true
		}
		out = append(out, card)
	}
	return out, nil
}

func (h *hongguoMode) DeleteReservation(ctx context.Context, itemID, seriesID string, online bool) error {
	if !h.signedIn() {
		return ErrNeedLogin("需要登录红果账号")
	}
	target := strings.TrimSpace(itemID)
	if target == "" {
		target = strings.TrimPrefix(strings.TrimSpace(seriesID), "reservation:")
	}
	if target == "" {
		return errBadRequest("缺少预约 ID")
	}
	_, err := h.acct.DeleteCloudReservations(ctx, []string{target}, online)
	return hgError(err)
}

func (h *hongguoMode) SyncNow(ctx context.Context) error {
	var histErr, favErr error
	if h.signedIn() {
		h.flushPendingUploads(ctx)
		histErr = h.syncCloudHistory(ctx, true)
		favErr = h.syncCloudFavorites(ctx)
	}
	if fm := h.fanqiePeer(); fm != nil && fm.Auth(ctx).SignedIn {
		fm.syncCloudShelf(ctx, true)
	}
	if histErr != nil {
		return hgError(histErr)
	}
	return hgError(favErr)
}

func (h *hongguoMode) flushPendingUploads(ctx context.Context) {
	if !h.signedIn() {
		return
	}
	h.mu.Lock()
	if h.uploadTimer != nil {
		h.uploadTimer.Stop()
		h.uploadTimer = nil
	}
	if len(h.pendingUpload) == 0 {
		h.mu.Unlock()
		return
	}
	batch := make([]hgPendingProgress, 0, len(h.pendingUpload))
	for _, item := range h.pendingUpload {
		batch = append(batch, item)
	}
	clear(h.pendingUpload)
	h.mu.Unlock()

	for _, item := range batch {
		if ctx.Err() != nil {
			h.requeuePending(item)
			continue
		}
		if err := h.acct.UploadCloudProgress(ctx, item.progress); err != nil {
			h.requeuePending(item)
			continue
		}
		h.mu.Lock()
		h.lastUpload[item.progress.Series.ID+"/"+item.progress.EpisodeID] = time.Now()
		h.uploadRetries = 0
		h.mu.Unlock()
	}
}

func (h *hongguoMode) requeuePending(item hgPendingProgress) {
	h.mu.Lock()
	if !h.closed {
		if _, newer := h.pendingUpload[item.progress.Series.ID]; !newer {
			h.pendingUpload[item.progress.Series.ID] = item
		}
	}
	h.mu.Unlock()
}

func (h *hongguoMode) RemoveHistory(id string) error {
	if id == "" || h.hist == nil {
		return nil
	}
	return h.hist.RemoveHistory(id)
}

func (h *hongguoMode) entryCard(e hg.WatchEntry) MediaCard {
	c := h.card(hg.Series{ID: e.SeriesID, Title: e.Title, CoverURL: e.CoverURL, EpisodeCount: e.EpisodeCount})
	c.Episode, c.ProgressSec = e.EpisodeIndex, int(e.Position.Seconds())
	if e.EpisodeIndex > 0 {
		c.Subtitle = "看到第" + strconv.Itoa(e.EpisodeIndex) + "集"
	}
	if !e.UpdatedAt.IsZero() {
		at := e.UpdatedAt.UTC()
		c.WatchedAt = &at
	}
	return c
}

func (h *hongguoMode) cards(ss []hg.Series) []MediaCard {
	out := make([]MediaCard, 0, len(ss))
	for _, s := range ss {
		if s.ID != "" {
			out = append(out, h.card(s))
		}
	}
	return out
}

// hgCoverFormat describes the upstream cover before content negotiation.
func hgCoverFormat(u string) string {
	if strings.Contains(strings.ToLower(u), "heic") {
		return "heic"
	}
	return "auto"
}

func hgContentTypeLabel(contentType int) string {
	switch contentType {
	case hg.ContentTypeMotionComic, hg.ContentTypeUnrealShortPlay:
		return "漫剧"
	case hg.ContentTypeShortSeries, hg.ContentTypeShortPlay:
		return "真人剧"
	default:
		return ""
	}
}

func (h *hongguoMode) card(s hg.Series) MediaCard {
	badge := s.Category
	if s.IsUpcoming() {
		badge = "待上线"
	}
	extra := map[string]any{"contentType": s.ContentType}
	if label := hgContentTypeLabel(s.ContentType); label != "" {
		extra["contentTypeLabel"] = label
	}
	if abstract := strings.TrimSpace(s.Abstract); abstract != "" {
		extra["abstract"] = abstract
	}
	if len(s.Tags) > 0 {
		extra["tags"] = s.Tags
	}
	if s.FollowCount > 0 {
		extra["followCount"] = s.FollowCount
	}
	return MediaCard{
		Source: ModeHongguo, ID: s.ID, Title: s.Title, Subtitle: s.DisplayStatus(),
		Author: strings.Join(s.Actors, " "), Cover: h.e.ImageURL(ModeHongguo, s.CoverURL),
		CoverFormat: hgCoverFormat(s.CoverURL), Aspect: Aspect3x4, Badge: badge, Score: s.Score,
		TotalEpisodes: s.EpisodeCount, IsVertical: true, Extra: extra,
	}
}

// hgError turns the client's failures into what the TV can act on.
func hgError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, hg.ErrNotLoggedIn) {
		return ErrNeedLogin("需要登录红果账号")
	}
	info := hg.ClassifyError(err)
	switch info.Kind {
	case hg.ErrKindContentUnavailable, hg.ErrKindCodecUnsupported:
		return ErrUnsupported(adaptFirst(info.Message, err.Error()))
	case hg.ErrKindNone:
		return err
	}
	if info.Message != "" {
		return &Error{Status: http.StatusBadGateway, Code: "upstream", Message: info.Message, Action: ActionRetry}
	}
	return err
}

func (h *hongguoMode) getSeries(ctx context.Context, id string) (hg.Series, error) {
	if s, ok := h.series.get(id); ok {
		return s, nil
	}
	s, err := h.svc.GetSeries(ctx, id)
	if err != nil {
		return s, hgError(err)
	}
	if s.ID == "" {
		s.ID = id
	}
	h.series.put(id, s)
	return s, nil
}

func (h *hongguoMode) listEpisodes(ctx context.Context, id string) ([]hg.Episode, error) {
	if eps, ok := h.episodes.get(id); ok {
		return eps, nil
	}
	eps, err := h.svc.ListEpisodes(ctx, id)
	if err != nil {
		return nil, hgError(err)
	}
	h.episodes.put(id, eps)
	return eps, nil
}

// seriesAndEpisodes reads both at once.
func (h *hongguoMode) seriesAndEpisodes(ctx context.Context, id string) (hg.Series, []hg.Episode, error) {
	if id == "" {
		return hg.Series{}, nil, errBadRequest("缺少 id")
	}
	var (
		s    hg.Series
		eps  []hg.Episode
		serr error
		eerr error
		wg   sync.WaitGroup
	)
	wg.Add(2)
	go func() { defer wg.Done(); s, serr = h.getSeries(ctx, id) }()
	go func() { defer wg.Done(); eps, eerr = h.listEpisodes(ctx, id) }()
	wg.Wait()
	if serr != nil {
		return s, nil, serr
	}
	return s, eps, eerr
}

// hgEpisodes lists eps, marking those hist counts as played through (#773).
func hgEpisodes(eps []hg.Episode, hist hg.WatchEntry) []Episode {
	out := make([]Episode, 0, len(eps))
	for i, ep := range eps {
		num := ep.Index
		if num <= 0 {
			num = i + 1
		}
		title := ep.Title
		if title == "" {
			title = "第" + strconv.Itoa(max(ep.Index, i+1)) + "集"
		}
		out = append(out, Episode{
			Index: i, ID: ep.ID, Title: title, DurationSec: int(ep.Duration.Seconds()),
			Watched: hist.HasWatched(ep.ID, num),
		})
	}
	return out
}

const hgRoute = "route-0"

func (h *hongguoMode) Detail(ctx context.Context, q DetailQuery) (Detail, error) {
	var (
		s   hg.Series
		eps []hg.Episode
		err error
		wg  sync.WaitGroup
	)
	if h.signedIn() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hctx, cancel := context.WithTimeout(ctx, hgCloudHydrateBudget)
			defer cancel()
			_ = h.syncCloudHistory(hctx, false)
		}()
	}
	s, eps, err = h.seriesAndEpisodes(ctx, q.ID)
	wg.Wait()
	if err != nil {
		return Detail{}, err
	}
	hist, _ := h.hist.Get(s.ID)
	d := Detail{
		Card: h.card(s), Description: s.Abstract, Tags: s.Tags, Actors: s.Actors,
		Routes:        []Route{{ID: hgRoute, Name: "选集", Episodes: hgEpisodes(eps, hist)}},
		ResumeRouteID: hgRoute, CanCollect: true, Collected: h.isFavorited(s.ID),
	}
	if !s.PublishAt.IsZero() {
		d.Year = strconv.Itoa(s.PublishAt.Year())
	}
	idx := slices.IndexFunc(eps, func(ep hg.Episode) bool { return ep.ID == hist.EpisodeID })
	if idx < 0 {
		idx = hist.EpisodeIndex - 1
	}
	if idx >= 0 && idx < len(eps) {
		d.ResumeEpisodeIndex = idx
		d.ResumePositionSec = int(hist.ResumePosition(eps[idx]).Seconds())
		d.Card.Episode, d.Card.ProgressSec = idx+1, d.ResumePositionSec
	}
	var seasons []hg.Season
	d.Related, seasons = h.relatedWorks(ctx, s)
	if len(seasons) >= 2 {
		items := make([]map[string]any, 0, len(seasons))
		for i, sn := range seasons {
			label := adaptFirst(sn.Label, "第"+strconv.Itoa(i+1)+"季")
			items = append(items, map[string]any{
				"id":           strings.TrimSpace(sn.SeriesID),
				"title":        strings.TrimSpace(sn.Title),
				"label":        label,
				"seasonNumber": i + 1,
				"cover":        h.e.ImageURL(ModeHongguo, sn.CoverURL),
				"episodeCount": sn.EpisodeCount,
				"upcoming":     sn.IsUpcoming(),
				"statusText":   sn.DisplayStatus(),
				"current":      sn.Current || strings.TrimSpace(sn.SeriesID) == s.ID,
			})
		}
		if d.Card.Extra == nil {
			d.Card.Extra = map[string]any{}
		}
		d.Card.Extra["seasons"] = items
	}
	return d, nil
}

func (h *hongguoMode) relatedWorks(ctx context.Context, s hg.Series) ([]MediaCard, []hg.Season) {
	preloaded, _ := h.seasons.get(s.ID)
	rel := hg.ResolveRelated(ctx, h.svc, s, hg.RelatedOptions{
		PreloadedSeasons: preloaded,
		Timeout:          hg.DefaultRelatedTimeout,
	})
	if len(rel.Seasons) > 0 {
		h.seasons.put(s.ID, rel.Seasons)
	}
	var out []MediaCard
	for _, ad := range rel.OtherAdaptations() {
		if ad.Kind == hg.AdaptationSeason {
			out = append(out, h.seasonAdaptationCard(ad))
		} else {
			out = append(out, h.versionAdaptationCard(ad))
		}
	}
	for _, rec := range rel.Recommends {
		out = append(out, h.card(rec))
	}
	return out, rel.Seasons
}

func (h *hongguoMode) seasonAdaptationCard(ad hg.Adaptation) MediaCard {
	series := ad.Series
	c := h.card(series)
	c.Badge = adaptFirst(ad.SeasonLabel, "同系列")
	c.Extra["adaptationKind"] = "season"
	c.Extra["seasonLabel"] = ad.SeasonLabel
	if series.IsUpcoming() {
		c.Badge = "待上线"
		c.Extra["reservationOnly"] = true
	}
	status := series.DisplayStatus()
	switch {
	case status != "" && ad.SeasonLabel != "" && !strings.Contains(status, "同系列"):
		c.Subtitle = "同系列 · " + status
	case status != "":
		c.Subtitle = status
	default:
		c.Subtitle = "同系列"
	}
	return c
}

func (h *hongguoMode) versionAdaptationCard(ad hg.Adaptation) MediaCard {
	s := ad.Series
	c := h.card(s)
	if ad.Kind == hg.AdaptationSameNovel {
		c.Badge = "同原著不同版"
	} else {
		c.Badge = "同名不同版"
	}
	if len(s.Actors) > 0 {
		actors := strings.Join(s.Actors[:min(3, len(s.Actors))], " / ")
		c.Author = actors
		if status := s.DisplayStatus(); status != "" {
			c.Subtitle = actors + " · " + status
		} else {
			c.Subtitle = "主演：" + actors
		}
	}
	return c
}

func (h *hongguoMode) adaptComment(c hg.Comment) Comment {
	avatar := c.AvatarURL
	if h.e != nil && avatar != "" {
		avatar = h.e.ImageURL(ModeHongguo, avatar)
	}
	return Comment{
		ID:         c.ID,
		Author:     c.Author,
		Avatar:     avatar,
		Text:       c.Text,
		TimeText:   adaptTimeText(c.CreatedAt),
		ReplyTo:    c.ReplyTo,
		Score:      c.Score,
		LikeCount:  c.Likes,
		ReplyCount: c.ReplyCount,
	}
}

func (h *hongguoMode) Comments(ctx context.Context, id, cursor string) (CommentPage, error) {
	var p hg.CommentPage
	var err error
	trimmed := strings.TrimSpace(id)
	if seriesID, epID, ok := strings.Cut(trimmed, ":"); ok && seriesID != "" && epID != "" {
		p, err = h.svc.ListEpisodeComments(ctx, seriesID, epID, cursor)
	} else {
		p, err = h.svc.ListSeriesComments(ctx, trimmed, cursor)
	}
	if err != nil {
		return CommentPage{}, hgError(err)
	}
	out := CommentPage{
		Items:      make([]Comment, 0, len(p.Items)),
		Total:      p.Total,
		NextCursor: hgNext(p.HasMore, p.Cursor),
		HasMore:    p.HasMore && p.Cursor != "",
	}
	for _, c := range p.Items {
		out.Items = append(out.Items, h.adaptComment(c))
	}
	return out, nil
}

func (h *hongguoMode) CommentReplies(ctx context.Context, id, replyID, cursor string) (CommentPage, error) {
	replyID = strings.TrimSpace(replyID)
	if replyID == "" {
		return CommentPage{}, errBadRequest("缺少 replyId")
	}
	var p hg.CommentPage
	var err error
	trimmed := strings.TrimSpace(id)
	if seriesID, epID, ok := strings.Cut(trimmed, ":"); ok && seriesID != "" && epID != "" {
		p, err = h.svc.ListEpisodeReplies(ctx, seriesID, epID, replyID, cursor)
	} else {
		p, err = h.svc.ListSeriesReplies(ctx, trimmed, replyID, cursor)
	}
	if err != nil {
		return CommentPage{}, hgError(err)
	}
	out := CommentPage{
		Items:      make([]Comment, 0, len(p.Items)),
		Total:      p.Total,
		NextCursor: hgNext(p.HasMore, p.Cursor),
		HasMore:    p.HasMore && p.Cursor != "",
	}
	for _, c := range p.Items {
		out.Items = append(out.Items, h.adaptComment(c))
	}
	return out, nil
}

func (h *hongguoMode) Search(ctx context.Context, q, cursor string) (SearchSection, error) {
	p, err := h.svc.Search(ctx, q, cursor, hg.SearchAll)
	if err != nil {
		return SearchSection{}, hgError(err)
	}
	return SearchSection{Items: h.cards(p.Items), NextCursor: hgNext(p.HasMore, p.Cursor)}, nil
}

func (h *hongguoMode) Suggest(ctx context.Context, q string) ([]string, error) {
	return h.svc.Suggest(ctx, q)
}

func (h *hongguoMode) Hot(ctx context.Context) ([]string, error) {
	hs, err := h.svc.HotSearch(ctx)
	if err != nil {
		return nil, err
	}
	out := append([]string(nil), hs.Guesses...)
	for _, b := range hs.Boards {
		for _, it := range b.Items {
			if it.Word != "" && !slices.Contains(out, it.Word) {
				out = append(out, it.Word)
			}
		}
	}
	return out, nil
}

// hgAttemptTimeout bounds one DASH rendition when another follows it.
const hgAttemptTimeout = 12 * time.Second

// hgPreferH264 picks an H.264 rendition where Hongguo offers one, as the
// desktop does (media.PreferH264, which internal/media leaves undefined on
// Android): every TV decodes it, not every TV decodes HEVC.
const hgPreferH264 = true

func (h *hongguoMode) Play(ctx context.Context, scope *PlayScope, req PlayRequest) (PlaySession, error) {
	var syncWG sync.WaitGroup
	if h.signedIn() {
		syncWG.Add(1)
		go func() {
			defer syncWG.Done()
			hctx, cancel := context.WithTimeout(ctx, hgCloudHydrateBudget)
			defer cancel()
			_ = h.syncCloudHistory(hctx, false)
		}()
	}
	s, eps, err := h.seriesAndEpisodes(ctx, req.ID)
	if err != nil {
		syncWG.Wait()
		return PlaySession{}, err
	}
	syncWG.Wait()
	if len(eps) == 0 {
		if s.IsUpcoming() {
			return PlaySession{}, ErrUnsupported("这部剧还没上线")
		}
		return PlaySession{}, ErrUpstream(errors.New("没有可播放的剧集"))
	}
	idx := min(max(req.EpisodeIndex, 0), len(eps)-1)
	if req.EpisodeID != "" {
		if i := slices.IndexFunc(eps, func(ep hg.Episode) bool { return ep.ID == req.EpisodeID }); i >= 0 {
			idx = i
		}
	}
	ep := eps[idx]
	pb, err := h.svc.ResolvePlayback(ctx, ep.ID)
	if err != nil {
		return PlaySession{}, hgError(err)
	}
	if codec := hg.UnsupportedCodec(pb); codec != "" {
		return PlaySession{}, hgError(&hg.UnsupportedCodecError{Codec: codec})
	}
	var key []byte
	if pb.Protected {
		if key, err = hg.DecodeKeyHex(pb.KeyHex); err != nil {
			return PlaySession{}, ErrUpstream(err)
		}
	}
	hist, _ := h.hist.Get(s.ID)
	out := PlaySession{
		ID: s.ID, Title: s.Title, Author: strings.Join(s.Actors, " "),
		Cover: h.e.ImageURL(ModeHongguo, s.CoverURL), IsVertical: true, AspectRatio: 9.0 / 16,
		DurationSec: int(adaptFirstDur(pb.Duration, ep.Duration).Seconds()),
		Routes:      []RouteRef{{ID: hgRoute, Name: "选集", Active: true}},
		Episodes:    hgEpisodes(eps, hist), CurrentEpisodeIndex: idx,
		Danmaku: DanmakuInfo{Supported: true, Mode: "vod",
			Endpoint: "/api/v1/danmaku?" + url.Values{"source": {string(ModeHongguo)}, "id": {s.ID}, "ep": {strconv.Itoa(idx)}}.Encode()},
		Actions: PlayActions{CanCollect: true, Collected: h.isFavorited(s.ID), FavoriteCount: s.FollowCount},
	}
	out.Subtitle = out.Episodes[idx].Title
	quality := req.Quality
	if quality == "" {
		legacyHEVC, _ := req.Extra["legacyHevc"].(bool)
		quality = hg.PreferredDefinition(pb, h.e.settings.Get().HongguoResolution, legacyHEVC)
	}
	chosen, err := h.openStream(ctx, scope, pb, quality, key, &out)
	if err != nil {
		return PlaySession{}, err
	}
	out.VideoCodec = chosen.Codec
	if chosen.Width > 0 && chosen.Height > 0 {
		out.AspectRatio = float64(chosen.Width) / float64(chosen.Height)
		out.IsVertical = chosen.Height > chosen.Width
	}
	seen := map[string]bool{}
	for _, st := range hg.OrderedStreams(pb, "", hgPreferH264) {
		def := adaptFirst(st.Definition, st.Quality)
		if def == "" || seen[def] {
			continue
		}
		seen[def] = true
		out.Qualities = append(out.Qualities, Quality{ID: def, Label: def, Active: def == adaptFirst(chosen.Definition, chosen.Quality)})
	}
	ep.Duration = adaptFirstDur(pb.Duration, ep.Duration)
	out.ResumePositionSec = int(hist.ResumePosition(ep).Seconds())
	// An episode picked from a list (the request names it) before the one
	// history resumes is the user going back: the one way the series'
	// synced progress goes back (#1026). Cards and the feed name none.
	if ep.Index <= 0 {
		ep.Index = idx + 1
	}
	if req.EpisodeID != "" && ep.Index < hist.EpisodeIndex {
		_ = h.hist.Rewind(s, ep, hist.ResumePosition(ep))
	}
	if idx+1 < len(eps) {
		next := h.card(s)
		next.Episode, next.Subtitle = idx+2, out.Episodes[idx+1].Title
		out.NextCard = &next
	} else if next, ok := h.nextSeasonCard(ctx, s.ID); ok {
		out.NextCard = &next
	}
	return out, nil
}

// hgNextSeasonTimeout bounds the best-effort season lookup on a season's final episode.
const hgNextSeasonTimeout = 3 * time.Second

func (h *hongguoMode) listSeasons(ctx context.Context, id string) ([]hg.Season, bool) {
	if id == "" {
		return nil, false
	}
	if seasons, ok := h.seasons.get(id); ok {
		return seasons, true
	}
	sctx, cancel := context.WithTimeout(ctx, hgNextSeasonTimeout)
	defer cancel()
	seasons, err := safeHGSeasons(sctx, h.svc, id)
	if err != nil {
		return nil, false
	}
	h.seasons.put(id, seasons)
	return seasons, true
}

func safeHGSeasons(ctx context.Context, svc hg.Service, id string) (seasons []hg.Season, err error) {
	if svc == nil || id == "" {
		return nil, nil
	}
	defer func() {
		if recover() != nil {
			seasons, err = nil, nil
		}
	}()
	return svc.Seasons(ctx, id)
}

func hgSeasonPlayable(sn hg.Season) bool {
	id := strings.TrimSpace(sn.SeriesID)
	if id == "" || strings.HasPrefix(id, "reservation:") {
		return false
	}
	if sn.IsUpcoming() {
		return false
	}
	if sn.EpisodeCount <= 0 && !sn.ReleaseStatus.IsReleased() {
		return false
	}
	status := strings.TrimSpace(sn.StatusText)
	for _, marker := range []string{"预约", "待上线", "暂未上线", "未上线"} {
		if strings.Contains(status, marker) {
			return false
		}
	}
	return true
}

// hgNextPlayableSeason returns the immediate next playable season after currentID
// in season order, refusing upcoming/reservation entries and cyclic back-references.
func hgNextPlayableSeason(seasons []hg.Season, currentID string) (hg.Season, bool) {
	if currentID == "" || len(seasons) < 2 {
		return hg.Season{}, false
	}
	cur := slices.IndexFunc(seasons, func(sn hg.Season) bool { return strings.TrimSpace(sn.SeriesID) == currentID })
	if cur < 0 {
		return hg.Season{}, false
	}
	seen := make(map[string]bool, cur+1)
	for _, sn := range seasons[:cur+1] {
		if id := strings.TrimSpace(sn.SeriesID); id != "" {
			seen[id] = true
		}
	}
	for _, cand := range seasons[cur+1:] {
		id := strings.TrimSpace(cand.SeriesID)
		if id == "" || id == currentID {
			continue
		}
		if seen[id] {
			return hg.Season{}, false
		}
		if !hgSeasonPlayable(cand) {
			return hg.Season{}, false
		}
		return cand, true
	}
	return hg.Season{}, false
}

func (h *hongguoMode) nextSeasonCard(ctx context.Context, seriesID string) (MediaCard, bool) {
	seasons, ok := h.listSeasons(ctx, seriesID)
	if !ok {
		return MediaCard{}, false
	}
	next, ok := hgNextPlayableSeason(seasons, seriesID)
	if !ok {
		return MediaCard{}, false
	}
	series := hg.Series{
		ID:            strings.TrimSpace(next.SeriesID),
		Title:         adaptFirst(next.Title, next.Label),
		CoverURL:      next.CoverURL,
		EpisodeCount:  next.EpisodeCount,
		ReleaseStatus: next.ReleaseStatus,
		StatusText:    next.StatusText,
	}
	c := h.card(series)
	c.Episode = 1
	c.Badge = adaptFirst(next.Label, "下一季")
	c.Subtitle = "第1集"
	return c, true
}

func adaptFirstDur(ds ...time.Duration) time.Duration {
	for _, d := range ds {
		if d > 0 {
			return d
		}
	}
	return 0
}

// openStream registers pb as the desktop opens it: with a separate audio
// track each rendition in turn as split DASH (CENC-decrypted, bridged to
// HLS), else the best single stream with its decrypt key.
func (h *hongguoMode) openStream(ctx context.Context, scope *PlayScope, pb hg.Playback, quality string, key []byte, out *PlaySession) (hg.Stream, error) {
	ordered := hg.OrderedStreams(pb, quality, hgPreferH264)
	if len(ordered) == 0 {
		return hg.Stream{}, ErrUpstream(errors.New("没有可用的播放流地址"))
	}
	if audio := hgURLs(pb.AudioURL, pb.AudioBackupURL); len(audio) > 0 {
		var lastErr error
		for i, st := range ordered {
			video := hgURLs(st.URL, st.BackupURL)
			if len(video) == 0 {
				continue
			}
			src := &media.DASHSource{
				Video: media.DASHTrack{URLs: video, InitRange: st.InitRange, IndexRange: st.IndexRange, Bandwidth: int(st.Bitrate),
					Codecs: st.Codec, Width: st.Width, Height: st.Height, DecryptKey: key},
				Audio:    &media.DASHTrack{URLs: audio, InitRange: pb.AudioInitRange, IndexRange: pb.AudioIndexRange, DecryptKey: key},
				Duration: pb.Duration,
			}
			actx, cancel := ctx, context.CancelFunc(func() {})
			if i < len(ordered)-1 {
				actx, cancel = context.WithTimeout(ctx, hgAttemptTimeout)
			}
			u, err := scope.Stream(actx, video[0], media.StreamOptions{Client: h.svc.MediaClient(), DASH: src}, true)
			cancel()
			if err == nil {
				out.StreamURL, out.StreamType = u, "hls"
				return st, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = errors.New("没有可用的播放流地址")
		}
		return hg.Stream{}, ErrUpstream(lastErr)
	}
	chosen, cands := hg.SelectStream(pb, quality, hgPreferH264)
	if len(cands) == 0 {
		return hg.Stream{}, ErrUpstream(errors.New("没有可用的播放流地址"))
	}
	u, err := scope.Stream(ctx, cands[0], media.StreamOptions{Client: h.svc.MediaClient(), DecryptKey: key}, true)
	if err != nil {
		return hg.Stream{}, err
	}
	out.StreamURL, out.StreamType = u, "progressive"
	if chosen.HLS || adaptStreamType(cands[0]) == "hls" {
		out.StreamType = "hls"
	}
	return chosen, nil
}

func hgURLs(urls ...string) []string {
	var out []string
	for _, raw := range urls {
		if u := strings.TrimSpace(raw); u != "" && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// hgDanmakuPages bounds how many pages one segment reads.
const hgDanmakuPages = 5

func (h *hongguoMode) Danmaku(ctx context.Context, id string, ep, seg int) ([]DanmakuItem, error) {
	eps, err := h.listEpisodes(ctx, id)
	if err != nil {
		return nil, err
	}
	if ep < 0 || ep >= len(eps) {
		return nil, errBadRequest("没有这一集")
	}
	from, to := time.Duration(seg)*adaptDanmakuSeg, time.Duration(seg+1)*adaptDanmakuSeg
	out := []DanmakuItem{}
	seen := map[string]bool{}
	cursor := ""
	for range hgDanmakuPages {
		p, err := h.svc.ListDanmaku(ctx, id, eps[ep].ID, from.Milliseconds(), cursor)
		if err != nil {
			if len(out) > 0 {
				break
			}
			return nil, hgError(err)
		}
		past := false
		for _, d := range p.Items {
			text := strings.TrimSpace(d.Text)
			if d.At >= to {
				past = true
			}
			if text == "" || d.At < from || d.At >= to || seen[d.ID+text] {
				continue
			}
			seen[d.ID+text] = true
			out = append(out, DanmakuItem{TimeSec: d.At.Seconds(), Text: text, Color: "#FFFFFF", Mode: 1, Size: 25})
		}
		if past || !p.HasMore || p.Cursor == "" || p.Cursor == cursor {
			break
		}
		cursor = p.Cursor
	}
	slices.SortStableFunc(out, func(a, b DanmakuItem) int {
		switch {
		case a.TimeSec < b.TimeSec:
			return -1
		case a.TimeSec > b.TimeSec:
			return 1
		}
		return 0
	})
	return out, nil
}

// Interact is 追剧 (collect): on this device, and on the account when signed
// in, as the desktop's hgToggleFavorite and hgSyncFavorite.
func (h *hongguoMode) Interact(ctx context.Context, in Interaction) (PlayActions, error) {
	if in.Action != "collect" {
		return PlayActions{}, ErrUnsupported("红果短剧只支持追剧")
	}
	s, err := h.getSeries(ctx, in.ID)
	if err != nil {
		return PlayActions{}, err
	}
	// A season is followed by its own id only: never by another season of
	// its drama (#1078).
	if h.hist.IsFavorited(s.ID) != in.On {
		if _, err := h.hist.ToggleFavorite(s); err != nil {
			return PlayActions{}, err
		}
	}
	if h.signedIn() {
		_, _ = h.acct.SetCloudFavorite(ctx, s.ID, in.On)
		h.mu.Lock()
		if in.On {
			h.cloudFavs[s.ID] = s
		} else {
			delete(h.cloudFavs, s.ID)
		}
		h.mu.Unlock()
	}
	return PlayActions{CanCollect: true, Collected: h.isFavorited(s.ID), FavoriteCount: s.FollowCount}, nil
}

// Progress upload and cloud-sync timing bounds (vars so tests can shorten them).
var (
	hgUploadEvery        = 15 * time.Second
	hgUploadRetryDelay   = 15 * time.Second
	hgCloudSyncTTL       = 45 * time.Second
	hgCloudHydrateBudget = 3 * time.Second
)

const hgUploadMaxRetries = 5

func hgCooldownWait(acct hgAccount) time.Duration {
	type cooldownReporter interface {
		ReportCooldownRemaining() time.Duration
	}
	if cr, ok := acct.(cooldownReporter); ok {
		if rem := cr.ReportCooldownRemaining(); rem > 0 {
			return rem + time.Second
		}
	}
	return hgUploadRetryDelay
}

func (h *hongguoMode) schedulePendingUploadLocked(delay time.Duration) {
	if h.closed || len(h.pendingUpload) == 0 {
		return
	}
	if delay < 10*time.Millisecond {
		delay = 10 * time.Millisecond
	}
	if h.uploadTimer != nil {
		h.uploadTimer.Stop()
	}
	h.uploadTimer = time.AfterFunc(delay, func() {
		h.drainPendingUploads()
	})
}

func (h *hongguoMode) drainPendingUploads() {
	for {
		if !h.signedIn() {
			return
		}
		now := time.Now()
		var (
			picked   hgPendingProgress
			hasPick  bool
			nextWait time.Duration
		)
		h.mu.Lock()
		if h.closed || h.uploadBusy || len(h.pendingUpload) == 0 {
			h.mu.Unlock()
			return
		}
		for id, item := range h.pendingUpload {
			key := id + "/" + item.progress.EpisodeID
			last := h.lastUpload[key]
			if !item.urgent && !last.IsZero() && now.Sub(last) < hgUploadEvery {
				rem := hgUploadEvery - now.Sub(last)
				if nextWait == 0 || rem < nextWait {
					nextWait = rem
				}
				continue
			}
			picked = item
			hasPick = true
			delete(h.pendingUpload, id)
			h.lastUpload[key] = now
			h.uploadBusy = true
			break
		}
		if !hasPick {
			if nextWait > 0 {
				h.schedulePendingUploadLocked(nextWait)
			}
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := h.acct.UploadCloudProgress(ctx, picked.progress)
		cancel()

		h.mu.Lock()
		h.uploadBusy = false
		if err != nil {
			if _, newer := h.pendingUpload[picked.progress.Series.ID]; !newer {
				h.pendingUpload[picked.progress.Series.ID] = picked
			}
			if errors.Is(err, hg.ErrReportCooling) {
				h.schedulePendingUploadLocked(hgCooldownWait(h.acct))
			} else if h.uploadRetries < hgUploadMaxRetries {
				delay := min(hgUploadRetryDelay<<min(h.uploadRetries, 3), 5*time.Minute)
				h.uploadRetries++
				h.schedulePendingUploadLocked(delay)
			}
			h.mu.Unlock()
			return
		}
		h.uploadRetries = 0
		more := len(h.pendingUpload) > 0
		h.mu.Unlock()
		if !more {
			return
		}
	}
}

// Report keeps the progress in the local history on disk immediately, and
// uploads it to the account when signed in, retaining and retrying any
// progress skipped by throttle or cooldown (#505).
func (h *hongguoMode) Report(ctx context.Context, r ProgressReport) error {
	return h.report(ctx, r, false)
}

func (h *hongguoMode) report(ctx context.Context, r ProgressReport, asyncUpload bool) error {
	// Android identifies the playing episode even after the catalog cache was evicted.
	s, _ := h.series.get(r.ID)
	s.ID = r.ID
	eps, cached := h.episodes.get(r.ID)
	if !cached && r.EpisodeID == "" {
		var err error
		s, eps, err = h.seriesAndEpisodes(ctx, r.ID)
		if err != nil {
			return err
		}
	}
	count := r.Card.TotalEpisodes
	ep := hg.Episode{ID: r.EpisodeID}
	if len(eps) > 0 {
		count = len(eps)
	}
	if r.EpisodeIndex < 0 || (count > 0 && r.EpisodeIndex >= count) {
		return errBadRequest("无效的分集序号")
	}
	if len(eps) > 0 {
		ep = eps[r.EpisodeIndex]
		if r.EpisodeID != "" && r.EpisodeID != ep.ID {
			return errBadRequest("分集 ID 与序号不匹配")
		}
	} else if ep.ID == "" {
		return errBadRequest("缺少分集 ID")
	}
	if s.Title == "" {
		s.Title = r.Card.Title
	}
	if s.CoverURL == "" {
		s.CoverURL = rawCover(r.Card.Cover)
	}
	if s.EpisodeCount <= 0 {
		s.EpisodeCount = count
	}
	if ep.Index <= 0 {
		ep.Index = r.EpisodeIndex + 1
	}
	dur := adaptFirstDur(time.Duration(r.DurationSec)*time.Second, ep.Duration)
	ep.Duration = dur
	pos := time.Duration(r.PositionSec) * time.Second
	uploadPos := pos
	if r.Finished && uploadPos <= 0 && dur > 0 {
		uploadPos = dur
	}
	if err := h.hist.RecordProgress(s, ep, uploadPos); err != nil {
		return err
	}
	if r.Finished {
		if r.EpisodeIndex == count-1 {
			h.hist.FinishSeriesAsync(s.ID, ep)
		} else {
			h.hist.FinishEpisodeAsync(s.ID, ep)
		}
		if err := h.hist.Flush(); err != nil {
			return err
		}
	}
	if !h.signedIn() || (uploadPos <= 0 && !r.Finished) {
		return nil
	}
	now := time.Now()
	bookType := hg.BookTypeForContent(ep.ContentType)
	if bookType == 0 {
		bookType = hg.BookTypeForContent(s.ContentType)
	}
	p := hg.CloudProgress{
		Series: s, EpisodeID: ep.ID, EpisodeIndex: ep.Index, Position: uploadPos,
		Duration: dur, UpdatedAt: now,
		EpisodeCount: s.EpisodeCount, BookType: bookType,
	}
	urgent := r.Finished || r.Flush
	key := s.ID + "/" + ep.ID
	h.mu.Lock()
	h.uploadRetries = 0
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	last := h.lastUpload[key]
	throttled := !urgent && !last.IsZero() && now.Sub(last) < hgUploadEvery
	if asyncUpload || throttled || h.uploadBusy {
		h.pendingUpload[s.ID] = hgPendingProgress{progress: p, urgent: urgent}
		wait := hgUploadRetryDelay
		if throttled {
			wait = hgUploadEvery - now.Sub(last)
		} else if urgent || asyncUpload {
			wait = 10 * time.Millisecond
		}
		h.schedulePendingUploadLocked(wait)
		h.mu.Unlock()
		return nil
	}
	delete(h.pendingUpload, s.ID)
	h.lastUpload[key] = now
	h.uploadBusy = true
	h.mu.Unlock()

	err := h.acct.UploadCloudProgress(ctx, p)

	h.mu.Lock()
	h.uploadBusy = false
	if err != nil {
		if _, newer := h.pendingUpload[s.ID]; !newer {
			h.pendingUpload[s.ID] = hgPendingProgress{progress: p, urgent: urgent}
		}
		if errors.Is(err, hg.ErrReportCooling) {
			h.schedulePendingUploadLocked(hgCooldownWait(h.acct))
		} else {
			h.uploadRetries = 1
			h.schedulePendingUploadLocked(hgUploadRetryDelay)
		}
	} else if len(h.pendingUpload) > 0 {
		h.schedulePendingUploadLocked(10 * time.Millisecond)
	}
	h.mu.Unlock()
	return err
}

func (h *hongguoMode) Image(ctx context.Context, raw string) ([]byte, string, bool, error) {
	data, err := h.svc.Image(ctx, raw)
	if err != nil {
		return nil, "", false, err
	}
	return data, hgImageType(data), true, nil
}

// hgImageType names HEIC, which http.DetectContentType does not know.
func hgImageType(data []byte) string {
	if len(data) >= 12 && bytes.Equal(data[4:8], []byte("ftyp")) {
		switch string(data[8:12]) {
		case "heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1":
			return "image/heic"
		case "avif", "avis":
			return "image/avif"
		}
	}
	return http.DetectContentType(data)
}

func (h *hongguoMode) Auth(context.Context) AuthState {
	st := AuthState{CanQR: h.acct != nil}
	if h.signedIn() {
		st.SignedIn, st.Account = true, h.acct.CurrentAccount().Name
	}
	return st
}

// QRStart's code comes from Hongguo as an image, so qrUrl carries it as a
// data: URL for the TV to show as it is.
func (h *hongguoMode) QRStart(ctx context.Context) (QRStart, error) {
	if h.acct == nil {
		return QRStart{}, ErrUnsupported("红果账号需要可写的配置目录")
	}
	qr, err := h.acct.QRGenerate(ctx)
	if err != nil {
		return QRStart{}, hgError(err)
	}
	exp := 120
	if !qr.ExpiresAt.IsZero() {
		exp = max(int(time.Until(qr.ExpiresAt).Seconds()), 0)
	}
	return QRStart{
		SessionID: qr.AttemptID, QRURL: hgDataURL(qr.ImageBytes), ExpiresInSec: exp,
		Hint: "打开红果短剧 App 扫码登录",
	}, nil
}

func hgDataURL(img []byte) string {
	if len(img) == 0 {
		return ""
	}
	return "data:" + http.DetectContentType(img) + ";base64," + base64.StdEncoding.EncodeToString(img)
}

func (h *hongguoMode) QRPoll(ctx context.Context, id string) (QRPoll, error) {
	if h.acct == nil {
		return QRPoll{}, ErrUnsupported("红果账号需要可写的配置目录")
	}
	if id == "" {
		return QRPoll{}, errBadRequest("缺少 sessionId")
	}
	res, err := h.acct.QRPoll(ctx, id)
	if errors.Is(err, hg.ErrQRAttemptGone) {
		return QRPoll{Status: QRExpired, Message: "二维码已失效，请刷新"}, nil
	}
	if err != nil {
		return QRPoll{}, hgError(err)
	}
	switch res.Status {
	case hg.QRScanned:
		return QRPoll{Status: QRScanned, Message: "已扫码，请在手机确认"}, nil
	case hg.QRRefreshed:
		// The poll has no field for the new image: the TV asks for a new code.
		return QRPoll{Status: QRExpired, Message: "二维码已更新，请重新获取"}, nil
	case hg.QRExpired:
		return QRPoll{Status: QRExpired, Message: "二维码已过期"}, nil
	case hg.QRCancelled:
		return QRPoll{Status: QRExpired, Message: "已在手机上取消，请刷新二维码"}, nil
	case hg.QRConfirmed:
		acc, err := h.acct.QRComplete(ctx, id)
		if err != nil {
			return QRPoll{Status: QRFailed, Message: err.Error()}, nil
		}
		go func() {
			sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = h.syncCloudHistory(sctx, true)
			_ = h.syncCloudFavorites(sctx)
		}()
		return QRPoll{Status: QRConfirmed, Account: acc.Name}, nil
	}
	return QRPoll{Status: QRWaiting, Message: "请使用红果短剧 App 扫码登录"}, nil
}

func (h *hongguoMode) Logout(context.Context) error {
	h.mu.Lock()
	h.cloudSyncedAt = time.Time{}
	clear(h.cloudFavs)
	clear(h.pendingUpload)
	if h.uploadTimer != nil {
		h.uploadTimer.Stop()
		h.uploadTimer = nil
	}
	h.mu.Unlock()
	if h.acct == nil {
		return nil
	}
	return h.acct.Logout()
}

func (h *hongguoMode) Recent(ctx context.Context) ([]hub.Item, error) {
	if h.signedIn() {
		hctx, cancel := context.WithTimeout(ctx, hgCloudHydrateBudget)
		_ = h.syncCloudHistory(hctx, false)
		cancel()
	}
	entries := h.hist.Recent()
	out := make([]hub.Item, 0, len(entries))
	for _, e := range entries {
		out = append(out, hub.Item{
			Source: hub.Hongguo, ID: e.SeriesID, Episode: e.EpisodeIndex, TotalEpisodes: e.EpisodeCount, Title: e.Title,
			Cover: e.CoverURL, Duration: e.Duration, Progress: e.Position, WatchedAt: e.UpdatedAt, RewoundAt: e.RewoundAt,
		})
	}
	return out, nil
}

func (h *hongguoMode) Trim() {
	h.series.clear()
	h.episodes.clear()
	h.seasons.clear()
}

func (h *hongguoMode) Close() {
	h.mu.Lock()
	h.closed = true
	if h.uploadTimer != nil {
		h.uploadTimer.Stop()
		h.uploadTimer = nil
	}
	pending := make([]hg.CloudProgress, 0, len(h.pendingUpload))
	for _, item := range h.pendingUpload {
		pending = append(pending, item.progress)
	}
	clear(h.pendingUpload)
	h.mu.Unlock()

	if len(pending) > 0 && h.signedIn() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		for _, p := range pending {
			_ = h.acct.UploadCloudProgress(ctx, p)
		}
		cancel()
	}
	_ = h.hist.Flush()
}

func (c *Core) hongguo() (*hongguoMode, error) {
	a, err := c.modeLocked(ModeHongguo)
	if err != nil {
		return nil, err
	}
	h, ok := a.(*hongguoMode)
	if !ok {
		return nil, ErrUnsupported("红果短剧尚未接入")
	}
	return h, nil
}

func (c *Core) hgDeleteReservation(r *http.Request) (any, error) {
	h, err := c.hongguo()
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	onlineRaw := strings.ToLower(strings.TrimSpace(q.Get("online")))
	online := onlineRaw == "true" || onlineRaw == "1"
	if err := h.DeleteReservation(r.Context(), q.Get("itemId"), q.Get("seriesId"), online); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

func (c *Core) hgSync(r *http.Request) (any, error) {
	h, err := c.hongguo()
	if err != nil {
		return nil, err
	}
	if err := h.SyncNow(r.Context()); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}
