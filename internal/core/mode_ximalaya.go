package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/hub"
	"douyin/internal/media"
	"douyin/internal/xm"
)

func init() { constructors[ModeXimalaya] = newXimalayaMode }

var newXMService = func(c xm.Config) xm.Service { return xm.New(c) }

type xmAlbumBundle struct {
	Album      xm.Album
	Tracks     []xm.Track
	TotalCount int
}

type ximalayaMode struct {
	base
	e   *env
	svc xm.Service

	bundles *adaptCache[xmAlbumBundle]

	mu           sync.Mutex
	homeChannels []xm.HomeChannel
	categories   []xm.Category
	rankBoards   []xm.RankBoard
	activeTracks map[string]string
	lastReport   map[string]time.Time

	// Lite listen-time ledger: quotaTracks remembers which tracks ResolvePlay
	// authorized through listen-time. listenTrack/listenLastPos/listenLastAt
	// hold the metering baseline of the track currently being reported on,
	// and listenAcc the consumed seconds not yet debited.
	quotaTracks   map[string]bool
	listenTrack   string
	listenLastPos int
	listenLastAt  time.Time
	listenAcc     int

	// maintainRunning guards the once-per-day upkeep goroutine so rapid
	// playback requests never overlap two passes.
	maintainRunning bool
}

func newXimalayaMode(e *env) (adapter, error) {
	return &ximalayaMode{
		e:            e,
		svc:          newXMService(xm.Config{ProfileDir: e.profileDir, Direct: true}),
		bundles:      newAdaptCache[xmAlbumBundle](16),
		activeTracks: map[string]string{},
		lastReport:   map[string]time.Time{},
		quotaTracks:  map[string]bool{},
	}, nil
}

func (x *ximalayaMode) Info(context.Context) ModeInfo {
	return ModeInfo{Ready: true, SignedIn: x.svc.LoggedIn()}
}

func (x *ximalayaMode) Close() { _ = x.svc.Close() }

func (x *ximalayaMode) Trim() {
	x.bundles.clear()
	x.svc.Trim()
	x.mu.Lock()
	x.homeChannels = nil
	x.categories = nil
	x.rankBoards = nil
	clear(x.activeTracks)
	x.mu.Unlock()
}

const (
	xmChHome      = "home"
	xmChPrefix    = "hc:"
	xmChFilter    = "filter"
	xmChRank      = "rank"
	xmChMine      = "mine"
	xmRouteTracks = "tracks"
	xmPageSize    = 30
	xmTrackPageSz = 200
	xmMaxTrackPgs = 25
)

func (x *ximalayaMode) Channels(ctx context.Context) ([]ChannelTab, error) {
	out := []ChannelTab{{ID: xmChHome, Title: "推荐", Kind: "shelves"}}
	for _, ch := range x.loadHomeChannels(ctx) {
		if ch.PageID <= 0 || ch.Title == "" || ch.Title == "推荐" {
			continue
		}
		out = append(out, ChannelTab{
			ID:    xmChPrefix + strconv.Itoa(ch.PageID),
			Title: ch.Title,
			Kind:  "shelves",
		})
	}
	return append(out,
		ChannelTab{ID: xmChFilter, Title: "分类库", Kind: "grid"},
		ChannelTab{ID: xmChRank, Title: "榜单", Kind: "grid"},
		ChannelTab{ID: xmChMine, Title: "订阅", Kind: "mine"},
	), nil
}

func (x *ximalayaMode) loadHomeChannels(ctx context.Context) []xm.HomeChannel {
	x.mu.Lock()
	chs := x.homeChannels
	x.mu.Unlock()
	if chs != nil {
		return chs
	}
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	chs, err := x.svc.HomeChannels(cctx)
	if err != nil {
		return nil
	}
	x.mu.Lock()
	x.homeChannels = chs
	x.mu.Unlock()
	return chs
}

func (x *ximalayaMode) loadCategories(ctx context.Context) []xm.Category {
	x.mu.Lock()
	cats := x.categories
	x.mu.Unlock()
	if cats != nil {
		return cats
	}
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cats, err := x.svc.Categories(cctx)
	if err != nil {
		return nil
	}
	x.mu.Lock()
	x.categories = cats
	x.mu.Unlock()
	return cats
}

func (x *ximalayaMode) loadRankBoards(ctx context.Context) ([]xm.RankBoard, error) {
	x.mu.Lock()
	boards := x.rankBoards
	x.mu.Unlock()
	if len(boards) > 0 {
		return boards, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	boards, err := x.svc.RankBoards(cctx)
	if err != nil {
		return nil, err
	}
	if len(boards) > 0 {
		x.mu.Lock()
		x.rankBoards = boards
		x.mu.Unlock()
	}
	return boards, nil
}

func (x *ximalayaMode) Feed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	switch {
	case q.Channel == xmChHome || q.Channel == "":
		return x.homeFeed(ctx, 0, q)
	case strings.HasPrefix(q.Channel, xmChPrefix):
		pageID := adaptAtoi(strings.TrimPrefix(q.Channel, xmChPrefix))
		return x.homeFeed(ctx, pageID, q)
	case q.Channel == xmChFilter:
		return x.filterFeed(ctx, q)
	case q.Channel == xmChRank:
		return x.rankFeed(ctx, q)
	case q.Channel == xmChMine:
		return x.mineFeed(ctx)
	}
	return FeedPage{}, errNotFound("喜马拉雅没有这个频道：" + q.Channel)
}

func (x *ximalayaMode) homeFeed(ctx context.Context, pageID int, q FeedQuery) (FeedPage, error) {
	tabID := adaptAtoi(q.Filter.Get("tab"))
	hf, err := x.svc.HomeFeed(ctx, pageID, tabID)
	if err != nil {
		return FeedPage{}, xmError(err)
	}
	var out FeedPage
	if len(hf.Tabs) > 0 {
		g := FilterGroup{Key: "tab", Label: "频道", Options: []FilterOption{{Value: "", Label: "全部"}}}
		for _, tb := range hf.Tabs {
			g.Options = append(g.Options, FilterOption{Value: strconv.Itoa(tb.TabID), Label: tb.Title})
		}
		out.Filters = []FilterGroup{g}
	}
	for _, s := range hf.Shelves {
		if len(s.Items) == 0 {
			continue
		}
		out.Shelves = append(out.Shelves, Shelf{
			ID:     adaptFirst(s.ID, s.Title),
			Title:  s.Title,
			Aspect: Aspect3x4,
			Items:  x.albumCards(s.Items),
		})
	}
	if len(hf.Items) > 0 && (len(out.Shelves) == 0 || out.Shelves[0].ID != "recommend") {
		out.Shelves = append(out.Shelves, Shelf{
			ID:     "feed",
			Title:  "精选推荐",
			Aspect: Aspect3x4,
			Items:  x.albumCards(hf.Items),
		})
	}
	return out, nil
}

func (x *ximalayaMode) filterFeed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	catGroup := FilterGroup{
		Key:     "category",
		Label:   "分类",
		Options: []FilterOption{{Value: "", Label: "全部"}},
	}
	for _, cat := range x.loadCategories(ctx) {
		catGroup.Options = append(catGroup.Options, FilterOption{
			Value: strconv.Itoa(cat.ID),
			Label: cat.Title,
		})
	}
	sortGroup := FilterGroup{
		Key:   "sort",
		Label: "排序",
		Options: []FilterOption{
			{Value: "1", Label: "综合最火"},
			{Value: "2", Label: "最新更新"},
			{Value: "3", Label: "播放最多"},
		},
	}

	catID := adaptAtoi(q.Filter.Get("category"))
	sortBy := adaptAtoi(q.Filter.Get("sort"))
	if sortBy < 1 || sortBy > 3 {
		sortBy = 1
	}
	page := max(1, adaptAtoi(q.Cursor))
	pg, err := x.svc.CategoryAlbums(ctx, catID, sortBy, page, xmPageSize)
	if err != nil {
		return FeedPage{}, xmError(err)
	}
	out := FeedPage{
		Filters: []FilterGroup{catGroup, sortGroup},
		Items:   x.albumCards(pg.Items),
	}
	if pg.HasMore {
		out.NextCursor, out.HasMore = strconv.Itoa(page+1), true
	}
	return out, nil
}

func (x *ximalayaMode) rankFeed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	boards, err := x.loadRankBoards(ctx)
	if err != nil {
		return FeedPage{}, xmError(err)
	}
	if len(boards) == 0 {
		return FeedPage{Items: []MediaCard{}}, nil
	}
	g := FilterGroup{Key: "board", Label: "榜单"}
	for _, b := range boards {
		g.Options = append(g.Options, FilterOption{Value: b.ID, Label: b.Title})
	}
	sel := adaptFirst(q.Filter.Get("board"), boards[0].ID)
	typeID, clusterID := boards[0].TypeID, boards[0].ClusterID
	for _, b := range boards {
		if b.ID == sel {
			typeID, clusterID = b.TypeID, b.ClusterID
			break
		}
	}
	albums, err := x.svc.RankAlbums(ctx, typeID, clusterID)
	if err != nil {
		return FeedPage{}, xmError(err)
	}
	cards := x.albumCards(albums)
	for i := range cards {
		cards[i].Badge = adaptFirst(strconv.Itoa(i+1), cards[i].Badge)
	}
	return FeedPage{
		Filters: []FilterGroup{g},
		Items:   cards,
	}, nil
}

func (x *ximalayaMode) mineFeed(ctx context.Context) (FeedPage, error) {
	var (
		wg   sync.WaitGroup
		subs []xm.Album
		hist []xm.HistoryEntry
		serr error
		herr error
	)
	wg.Add(2)
	go func() { defer wg.Done(); subs, serr = x.svc.Subscriptions(ctx) }()
	go func() { defer wg.Done(); hist, herr = x.svc.History(ctx, 1, xmPageSize) }()
	wg.Wait()
	if serr != nil && herr != nil && len(subs) == 0 {
		return FeedPage{}, xmError(serr)
	}

	seenHist := make(map[string]bool, len(hist))
	var hcards []MediaCard
	for _, it := range hist {
		if it.AlbumID == "" {
			continue
		}
		seenHist[it.AlbumID] = true
		c := x.albumCard(xm.Album{
			ID:       it.AlbumID,
			Title:    adaptFirst(it.AlbumTitle, it.TrackTitle, it.AlbumID),
			Author:   it.Author,
			CoverURL: it.CoverURL,
		})
		c.Episode = max(it.OrderNo, 1)
		c.Ref = xmTrackRef(it.TrackID)
		c.ProgressSec, c.DurationSec = it.PositionSec, it.DurationSec
		if it.TrackTitle != "" {
			c.Subtitle = "听到 " + it.TrackTitle
		} else if it.OrderNo > 0 {
			c.Subtitle = fmt.Sprintf("听到第 %d 集", it.OrderNo)
		}
		if !it.UpdatedAt.IsZero() {
			at := it.UpdatedAt.UTC()
			c.WatchedAt = &at
		}
		hcards = append(hcards, c)
	}
	if x.e != nil && x.e.hub != nil {
		for _, it := range x.e.hub.Recent(60) {
			if it.Source != hub.Ximalaya || it.ID == "" || seenHist[it.ID] {
				continue
			}
			seenHist[it.ID] = true
			hcards = append(hcards, x.itemToCard(it))
		}
	}

	return FeedPage{
		Shelves: []Shelf{
			{ID: "subs", Title: "我的订阅", Aspect: Aspect3x4, Items: x.albumCards(subs)},
			{ID: "history", Title: "收听历史", Aspect: Aspect3x4, Items: adaptCards(hcards)},
		},
	}, nil
}

func (x *ximalayaMode) itemToCard(it hub.Item) MediaCard {
	c := x.albumCard(xm.Album{
		ID:       it.ID,
		Title:    adaptFirst(it.Title, it.ID),
		Author:   it.Author,
		CoverURL: it.Cover,
	})
	c.Episode = it.Episode
	c.Ref = it.Ref
	c.DurationSec = int(it.Duration.Seconds())
	c.ProgressSec = int(it.Progress.Seconds())
	if it.Episode > 0 {
		c.Subtitle = fmt.Sprintf("听到第 %d 集", it.Episode)
	}
	if !it.WatchedAt.IsZero() {
		at := it.WatchedAt.UTC()
		c.WatchedAt = &at
	}
	return c
}

func (x *ximalayaMode) albumCards(as []xm.Album) []MediaCard {
	out := make([]MediaCard, 0, len(as))
	for _, a := range as {
		if a.ID != "" {
			out = append(out, x.albumCard(a))
		}
	}
	return out
}

func (x *ximalayaMode) albumCard(a xm.Album) MediaCard {
	var badge string
	switch {
	case a.IsVIP:
		badge = "VIP"
	case a.IsPaid:
		badge = "付费"
	case a.IsFinished:
		badge = "已完结"
	}
	var subParts []string
	if a.Category != "" {
		subParts = append(subParts, a.Category)
	}
	if a.TrackCount > 0 {
		subParts = append(subParts, fmt.Sprintf("%d集", a.TrackCount))
	} else if a.LastUptrackTitle != "" {
		subParts = append(subParts, a.LastUptrackTitle)
	}
	if a.PlayCount > 0 {
		subParts = append(subParts, adaptCount(a.PlayCount)+"播放")
	}
	var score string
	if a.Score > 0 {
		score = strconv.FormatFloat(a.Score, 'f', 1, 64)
	}
	return MediaCard{
		Source:        ModeXimalaya,
		ID:            a.ID,
		Title:         a.Title,
		Subtitle:      strings.Join(subParts, " · "),
		Author:        a.Author,
		AuthorID:      a.AuthorUID,
		Cover:         x.e.ImageURL(ModeXimalaya, xm.NormalizeImageURL(a.CoverURL)),
		CoverFormat:   "auto",
		Aspect:        Aspect3x4,
		Badge:         badge,
		Score:         score,
		TotalEpisodes: a.TrackCount,
		Extra:         map[string]any{},
	}
}

func xmTrackRef(trackID string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(trackID), 10, 64)
	return n
}

func xmError(err error) error {
	switch {
	case errors.Is(err, xm.ErrNeedLogin):
		return ErrNeedLogin("需要登录喜马拉雅")
	case errors.Is(err, xm.ErrVIPRequired):
		return ErrNeedLogin("该声音需要喜马拉雅 VIP 或已购账号才能收听完整版")
	case errors.Is(err, xm.ErrInsufficientQuota):
		return ErrUpstream(errors.New("免费听时已用完且领取失败"))
	case errors.Is(err, xm.ErrQRExpired):
		return errBadRequest("二维码已过期，请刷新重试")
	}
	return err
}

func splitXMTargetID(raw string) (albumID, trackID string) {
	s := strings.TrimSpace(raw)
	if tid, ok := strings.CutPrefix(s, "sound:"); ok {
		return "", strings.TrimSpace(tid)
	}
	if a, t, ok := strings.Cut(s, ":"); ok {
		return strings.TrimSpace(a), strings.TrimSpace(t)
	}
	return s, ""
}

func (x *ximalayaMode) loadAlbumBundle(ctx context.Context, rawID string) (xmAlbumBundle, string, error) {
	albumID, focusTrackID := splitXMTargetID(rawID)
	if albumID == "" && focusTrackID == "" {
		return xmAlbumBundle{}, "", errBadRequest("缺少专辑或声音 id")
	}

	if albumID == "" && focusTrackID != "" {
		tr, err := x.svc.TrackInfo(ctx, focusTrackID)
		if err != nil {
			return xmAlbumBundle{}, "", xmError(err)
		}
		if tr.AlbumID == "" {
			alb := xm.Album{
				ID:         "sound:" + tr.ID,
				Title:      adaptFirst(tr.AlbumTitle, tr.Title),
				Author:     tr.Author,
				CoverURL:   tr.CoverURL,
				Intro:      tr.Intro,
				TrackCount: 1,
			}
			return xmAlbumBundle{Album: alb, Tracks: []xm.Track{tr}, TotalCount: 1}, tr.ID, nil
		}
		albumID = tr.AlbumID
	}

	if cached, ok := x.bundles.get(albumID); ok {
		return cached, focusTrackID, nil
	}

	var (
		wg       sync.WaitGroup
		alb      xm.Album
		p1       xm.TrackPage
		albErr   error
		trackErr error
	)
	wg.Add(2)
	go func() { defer wg.Done(); alb, albErr = x.svc.AlbumDetail(ctx, albumID) }()
	go func() { defer wg.Done(); p1, trackErr = x.svc.AlbumTracks(ctx, albumID, 1, xmTrackPageSz, true) }()
	wg.Wait()

	if albErr != nil && trackErr != nil {
		return xmAlbumBundle{}, "", xmError(albErr)
	}
	if alb.ID == "" {
		alb.ID = albumID
	}

	tracks := slices.Clone(p1.Items)
	if trackErr == nil && p1.MaxPage > 1 {
		lastPage := min(p1.MaxPage, xmMaxTrackPgs)
		extraPages := make([][]xm.Track, lastPage-1)
		sem := make(chan struct{}, 4)
		var pwg sync.WaitGroup
		for pg := 2; pg <= lastPage; pg++ {
			pwg.Add(1)
			go func(pageNum int) {
				defer pwg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if tp, err := x.svc.AlbumTracks(ctx, albumID, pageNum, xmTrackPageSz, true); err == nil {
					extraPages[pageNum-2] = tp.Items
				}
			}(pg)
		}
		pwg.Wait()
		for _, list := range extraPages {
			tracks = append(tracks, list...)
		}
	}

	total := max(alb.TrackCount, p1.TotalCount, len(tracks))
	if trackErr == nil && p1.MaxPage > xmMaxTrackPgs {
		total = len(tracks)
	}
	alb.TrackCount = total
	if alb.Title == "" && len(tracks) > 0 {
		alb.Title = adaptFirst(tracks[0].AlbumTitle, tracks[0].Title)
	}
	if alb.CoverURL == "" && len(tracks) > 0 {
		alb.CoverURL = tracks[0].CoverURL
	}
	if alb.Author == "" && len(tracks) > 0 {
		alb.Author = tracks[0].Author
	}

	bundle := xmAlbumBundle{
		Album:      alb,
		Tracks:     tracks,
		TotalCount: total,
	}
	if len(tracks) > 0 {
		x.bundles.put(albumID, bundle)
	}
	return bundle, focusTrackID, nil
}

func xmEpisodes(albumID string, tracks []xm.Track) []Episode {
	eps := make([]Episode, 0, len(tracks))
	for i, tr := range tracks {
		title := strings.TrimSpace(tr.Title)
		if title == "" {
			title = fmt.Sprintf("第%d集", max(tr.OrderNo, i+1))
		}
		if tr.IsPaid && !tr.IsFree && !tr.IsAuthorized {
			title += " · VIP"
		}
		eps = append(eps, Episode{
			Index:       i,
			ID:          tr.ID,
			Title:       title,
			Ref:         xmTrackRef(tr.ID),
			DurationSec: tr.DurationSec,
			Extra: map[string]any{
				"albumId": albumID,
				"isPaid":  tr.IsPaid,
			},
		})
	}
	return eps
}

func (x *ximalayaMode) Detail(ctx context.Context, q DetailQuery) (Detail, error) {
	bundle, focusTrackID, err := x.loadAlbumBundle(ctx, q.ID)
	if err != nil {
		return Detail{}, err
	}
	alb := bundle.Album
	eps := xmEpisodes(alb.ID, bundle.Tracks)

	statusTag := "连载中"
	if alb.IsFinished {
		statusTag = "已完结"
	}
	var tags []string
	for _, t := range []string{alb.Category, statusTag} {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	if bundle.TotalCount > 0 {
		tags = append(tags, fmt.Sprintf("共%d集", bundle.TotalCount))
	}
	if alb.PlayCount > 0 {
		tags = append(tags, adaptCount(alb.PlayCount)+"播放")
	}

	routes := xmRoutes(eps)
	resumeRoute := xmRouteTracks
	if len(routes) > 0 {
		resumeRoute = routes[0].ID
	}
	det := Detail{
		Card:          x.albumCard(alb),
		Description:   alb.Intro,
		Tags:          tags,
		Year:          alb.UpdatedAt,
		Actors:        nonEmpty(alb.Author),
		Routes:        routes,
		ResumeRouteID: resumeRoute,
		CanCollect:    true,
		Collected:     x.svc.IsSubscribed(alb.ID),
	}
	if focusTrackID != "" {
		if idx := slices.IndexFunc(bundle.Tracks, func(t xm.Track) bool { return t.ID == focusTrackID }); idx >= 0 {
			det.ResumeEpisodeIndex = idx
			det.ResumeRouteID = xmRouteIDForIndex(routes, idx)
		}
	}
	return det, nil
}

func xmRoutes(eps []Episode) []Route {
	if len(eps) <= xmTrackPageSz {
		return []Route{{ID: xmRouteTracks, Name: "选集", Episodes: eps}}
	}
	var routes []Route
	for start := 0; start < len(eps); start += xmTrackPageSz {
		end := min(start+xmTrackPageSz, len(eps))
		chunk := start/xmTrackPageSz + 1
		routes = append(routes, Route{
			ID:       fmt.Sprintf("%s:%d", xmRouteTracks, chunk),
			Name:     fmt.Sprintf("第 %d-%d 集", start+1, end),
			Episodes: eps[start:end],
		})
	}
	return routes
}

func xmRouteIDForIndex(routes []Route, idx int) string {
	for _, rt := range routes {
		for _, ep := range rt.Episodes {
			if ep.Index == idx {
				return rt.ID
			}
		}
	}
	if len(routes) > 0 {
		return routes[0].ID
	}
	return xmRouteTracks
}

func (x *ximalayaMode) setActiveTrack(albumID, trackID string) {
	if albumID == "" || trackID == "" {
		return
	}
	x.mu.Lock()
	x.activeTracks[albumID] = trackID
	x.mu.Unlock()
}

func (x *ximalayaMode) activeTrack(albumID string) string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.activeTracks[albumID]
}

func (x *ximalayaMode) Play(ctx context.Context, scope *PlayScope, req PlayRequest) (PlaySession, error) {
	bundle, focusTrackID, err := x.loadAlbumBundle(ctx, req.ID)
	if err != nil {
		return PlaySession{}, err
	}
	eps := xmEpisodes(bundle.Album.ID, bundle.Tracks)

	var track xm.Track
	idx := 0
	targetTrackID := adaptFirst(req.EpisodeID, focusTrackID)
	if _, tid := splitXMTargetID(targetTrackID); tid != "" {
		targetTrackID = tid
	}
	switch {
	case targetTrackID != "":
		if i := slices.IndexFunc(bundle.Tracks, func(t xm.Track) bool { return t.ID == targetTrackID }); i >= 0 {
			idx = i
			track = bundle.Tracks[i]
		} else {
			tr, terr := x.svc.TrackInfo(ctx, targetTrackID)
			if terr != nil {
				return PlaySession{}, xmError(terr)
			}
			track = tr
			idx = max(req.EpisodeIndex, 0)
		}
	case len(bundle.Tracks) > 0:
		idx = min(max(req.EpisodeIndex, 0), len(bundle.Tracks)-1)
		track = bundle.Tracks[idx]
	default:
		return PlaySession{}, ErrUpstream(errors.New("该专辑暂无可播放声音"))
	}

	x.setActiveTrack(bundle.Album.ID, track.ID)

	// Once-per-day listen-time upkeep, best-effort in the background: the
	// client records the day per account, so repeated playback does not
	// repeat the pass. It must never block or fail playback.
	if x.svc.MaintainDue() {
		x.mu.Lock()
		owed := !x.maintainRunning
		x.maintainRunning = true
		x.mu.Unlock()
		if owed {
			go func() {
				mctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				_, _ = x.svc.Maintain(mctx)
				cancel()
				x.mu.Lock()
				x.maintainRunning = false
				x.mu.Unlock()
			}()
		}
	}

	playSrc, err := x.svc.ResolvePlay(ctx, track.ID)
	if err != nil {
		return PlaySession{}, xmError(err)
	}
	// Record the quota flag for every resolve, not only quota ones: the same
	// track can lose its listen-time authorization (another account signs
	// in, or the account turns VIP), and a stale flag would debit paid
	// listening time for playback the server never traded quota for.
	x.mu.Lock()
	if playSrc.RequiresQuota {
		x.quotaTracks[track.ID] = true
	} else {
		delete(x.quotaTracks, track.ID)
	}
	x.mu.Unlock()
	if playSrc.URL == "" {
		return PlaySession{}, ErrUpstream(errors.New("未获取到音频播放地址"))
	}

	streamURL, err := scope.Stream(ctx, playSrc.URL, media.StreamOptions{Client: x.svc.MediaClient()}, true)
	if err != nil {
		return PlaySession{}, err
	}

	epTitle := track.Title
	if idx >= 0 && idx < len(eps) {
		epTitle = eps[idx].Title
	}
	durSec := max(playSrc.DurationSec, track.DurationSec)
	coverRaw := xm.NormalizeImageURL(adaptFirst(track.CoverURL, bundle.Album.CoverURL))

	var qualities []Quality
	if playSrc.Quality != "" {
		qualities = []Quality{{ID: playSrc.Quality, Label: xmQualityLabel(playSrc.Quality), Active: true}}
	}

	sess := PlaySession{
		ID:                  bundle.Album.ID,
		Title:               adaptFirst(bundle.Album.Title, track.Title, bundle.Album.ID),
		Subtitle:            epTitle,
		Author:              adaptFirst(bundle.Album.Author, track.Author),
		Cover:               x.e.ImageURL(ModeXimalaya, coverRaw),
		AspectRatio:         16.0 / 9,
		StreamURL:           streamURL,
		StreamType:          adaptStreamType(playSrc.URL),
		DurationSec:         durSec,
		ResumePositionSec:   x.resumePosition(ctx, bundle.Album.ID, track.ID),
		Qualities:           qualities,
		Routes:              []RouteRef{{ID: xmRouteTracks, Name: "选集", Active: true}},
		Episodes:            eps,
		CurrentEpisodeIndex: idx,
		Actions: PlayActions{
			CanCollect: true,
			Collected:  x.svc.IsSubscribed(bundle.Album.ID),
			LikeCount:  track.Likes,
		},
	}
	if idx+1 < len(eps) {
		next := x.albumCard(bundle.Album)
		next.Episode = idx + 2
		next.Subtitle = eps[idx+1].Title
		sess.NextCard = &next
	}
	return sess, nil
}

func xmQualityLabel(q string) string {
	switch strings.ToLower(q) {
	case "m4a_128", "m4a_hq", "m4a_pay":
		return "高清 M4A"
	case "m4a_64":
		return "标准 M4A"
	case "mp3_64":
		return "标准 MP3"
	case "mp3_32", "m4a_24":
		return "流畅"
	default:
		return strings.ToUpper(q)
	}
}

func (x *ximalayaMode) resumePosition(ctx context.Context, albumID, trackID string) int {
	// Cross-device resume: the local hub and the cloud each carry a resume
	// clock; whichever is NEWER wins, so a phone-side position overtakes the
	// box's stale local one and vice versa. The hub alone was never enough:
	// nothing the phone plays touches it.
	var pos int
	var posAt time.Time
	if x.e != nil && x.e.hub != nil {
		if it, ok := x.e.hub.Get(hub.Ximalaya, albumID); ok && it.Ref == xmTrackRef(trackID) && it.Unfinished() {
			pos = int(it.Progress.Seconds())
			posAt = it.WatchedAt
		}
	}
	hctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	entry, found, err := x.svc.HistoryEntryFor(hctx, albumID)
	cancel()
	if err == nil && found && entry.TrackID == trackID && entry.PositionSec > 0 &&
		entry.UpdatedAt.After(posAt) &&
		(entry.DurationSec <= 0 || entry.PositionSec < entry.DurationSec-3) {
		pos = entry.PositionSec
	}
	if pos > 0 {
		return pos
	}
	// Signed-out or a merge the server never confirmed: fall back to the
	// local-store scan for this album as before.
	lctx, lcancel := context.WithTimeout(ctx, 3*time.Second)
	hist, herr := x.svc.History(lctx, 1, 30)
	lcancel()
	if herr != nil {
		return 0
	}
	for _, h := range hist {
		if h.AlbumID == albumID && h.TrackID == trackID && h.PositionSec > 0 {
			if h.DurationSec <= 0 || h.PositionSec < h.DurationSec-3 {
				return h.PositionSec
			}
		}
	}
	return 0
}

func (x *ximalayaMode) Comments(ctx context.Context, id, cursor string) (CommentPage, error) {
	page := max(1, adaptAtoi(cursor))
	albumID, trackID := splitXMTargetID(id)
	if trackID == "" {
		trackID = x.activeTrack(albumID)
	}
	if trackID == "" {
		if b, ok := x.bundles.get(albumID); ok && len(b.Tracks) > 0 {
			trackID = b.Tracks[0].ID
		}
	}

	if trackID == "" && albumID != "" {
		if b, _, berr := x.loadAlbumBundle(ctx, albumID); berr == nil && len(b.Tracks) > 0 {
			trackID = b.Tracks[0].ID
		}
	}
	if trackID == "" {
		return CommentPage{Items: []Comment{}}, nil
	}

	pg, err := x.svc.TrackComments(ctx, trackID, page)
	if err != nil {
		return CommentPage{}, xmError(err)
	}

	out := CommentPage{Items: make([]Comment, 0, len(pg.Items))}
	for _, c := range pg.Items {
		var ts time.Time
		if c.CreatedAt > 0 {
			ts = time.Unix(c.CreatedAt, 0)
		}
		out.Items = append(out.Items, Comment{
			ID:         c.ID,
			Author:     c.User,
			Avatar:     c.AvatarURL,
			Text:       c.Content,
			TimeText:   adaptTimeText(ts),
			LikeCount:  c.Likes,
			ReplyCount: int64(c.ReplyCount),
		})
	}
	if pg.HasMore {
		out.NextCursor, out.HasMore = strconv.Itoa(page+1), true
	}
	return out, nil
}

func (x *ximalayaMode) Search(ctx context.Context, q, cursor string) (SearchSection, error) {
	page := max(1, adaptAtoi(cursor))
	pg, err := x.svc.SearchAlbums(ctx, q, page, 20)
	if err != nil {
		return SearchSection{}, xmError(err)
	}
	out := SearchSection{Items: x.albumCards(pg.Items)}
	if pg.HasMore {
		out.NextCursor = strconv.Itoa(page + 1)
	}
	return out, nil
}

func (x *ximalayaMode) Hot(ctx context.Context) ([]string, error) {
	return x.svc.HotWords(ctx)
}

const (
	xmReportEvery      = 15 * time.Second
	xmListenFlushSec   = 60
	xmListenMaxStepSec = 60
)

func (x *ximalayaMode) Report(ctx context.Context, p ProgressReport) error {
	if syncHistory := x.recordProgress(p); syncHistory != nil {
		return syncHistory(ctx)
	}
	return nil
}

// recordProgress advances the local ledger before the HTTP acknowledgement.
// The returned work only syncs history and can run off the request path.
func (x *ximalayaMode) recordProgress(p ProgressReport) func(context.Context) error {
	if p.PositionSec <= 0 {
		return nil
	}
	albumID, trackID := splitXMTargetID(p.ID)
	if p.Ref > 0 && trackID == "" {
		trackID = strconv.FormatInt(p.Ref, 10)
	}
	orderNo := p.EpisodeIndex + 1
	var trackTitle, albumTitle, author, cover string
	albumTitle = p.Card.Title
	author = p.Card.Author
	cover = rawCover(p.Card.Cover)

	if b, ok := x.bundles.get(albumID); ok {
		albumTitle = adaptFirst(albumTitle, b.Album.Title)
		author = adaptFirst(author, b.Album.Author)
		cover = adaptFirst(cover, b.Album.CoverURL)
		if p.EpisodeIndex >= 0 && p.EpisodeIndex < len(b.Tracks) {
			tr := b.Tracks[p.EpisodeIndex]
			trackID = adaptFirst(trackID, tr.ID)
			trackTitle = tr.Title
			if tr.OrderNo > 0 {
				orderNo = tr.OrderNo
			}
		}
	}
	if trackID == "" {
		trackID = x.activeTrack(albumID)
	}
	if albumID == "" || trackID == "" {
		return nil
	}

	now := time.Now()

	// Lite listen-time metering for quota-authorized tracks. ProgressReport
	// carries only positions, so consumed seconds are approximated: a
	// positive position step under xmListenMaxStepSec counts as listening
	// (reports only arrive while playback progresses), a bigger jump is a
	// seek and not counted, and a rewind or track switch resets the
	// baseline. Pauses and playback speed cannot be told apart here — the
	// known limit of position-based metering on this path.
	x.mu.Lock()
	flush := 0
	if x.listenTrack != trackID {
		// The previous track's leftover seconds leave the ledger with it;
		// the report below is fire-and-forget like every report on this path.
		flush = x.listenAcc
		x.listenAcc = 0
		x.listenTrack = trackID
		x.listenLastPos = p.PositionSec
		x.listenLastAt = now
	} else if x.quotaTracks[trackID] {
		if delta := p.PositionSec - x.listenLastPos; delta > 0 && delta < xmListenMaxStepSec {
			x.listenAcc += delta
		}
		x.listenLastPos = p.PositionSec
		x.listenLastAt = now
	}
	if x.listenAcc >= xmListenFlushSec || (p.Finished && x.listenAcc > 0) {
		flush += x.listenAcc
		x.listenAcc = 0
	}
	x.mu.Unlock()
	if flush > 0 {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = x.svc.ReportListen(ctx, flush)
			cancel()
		}()
	}

	key := albumID + "/" + trackID
	x.mu.Lock()
	last := x.lastReport[key]
	if !p.Finished && now.Sub(last) < xmReportEvery {
		x.mu.Unlock()
		return nil
	}
	x.lastReport[key] = now
	x.mu.Unlock()

	entry := xm.HistoryEntry{
		AlbumID:     albumID,
		AlbumTitle:  albumTitle,
		CoverURL:    cover,
		Author:      author,
		TrackID:     trackID,
		TrackTitle:  trackTitle,
		OrderNo:     orderNo,
		PositionSec: p.PositionSec,
		DurationSec: p.DurationSec,
		UpdatedAt:   now,
	}
	return func(ctx context.Context) error { return x.svc.ReportHistory(ctx, entry) }
}

func (x *ximalayaMode) Interact(ctx context.Context, in Interaction) (PlayActions, error) {
	on := in.On
	switch in.Action {
	case "collect":
	case "uncollect":
		on = false
	default:
		return PlayActions{}, ErrUnsupported("喜马拉雅仅支持订阅收藏")
	}
	albumID, _ := splitXMTargetID(in.ID)
	if albumID == "" {
		return PlayActions{}, errBadRequest("缺少专辑 id")
	}
	alb := xm.Album{ID: albumID}
	if b, ok := x.bundles.get(albumID); ok {
		alb = b.Album
	}
	if err := x.svc.SetSubscribed(ctx, alb, on); err != nil {
		return PlayActions{}, xmError(err)
	}
	return PlayActions{CanCollect: true, Collected: on}, nil
}

func (x *ximalayaMode) Auth(context.Context) AuthState {
	sess := x.svc.CurrentSession()
	return AuthState{
		SignedIn:  x.svc.LoggedIn(),
		Account:   sess.Nickname,
		CanQR:     true,
		CanImport: true,
	}
}

func (x *ximalayaMode) QRStart(ctx context.Context) (QRStart, error) {
	qr, err := x.svc.QRStart(ctx)
	if err != nil {
		return QRStart{}, xmError(err)
	}
	exp := qr.ExpiresIn
	if exp <= 0 {
		exp = 120
	}
	return QRStart{
		SessionID:       qr.ID,
		QRURL:           qr.DataURL,
		ExpiresInSec:    exp,
		PollIntervalSec: 2,
		Hint:            "打开喜马拉雅 App 扫码登录",
	}, nil
}

func (x *ximalayaMode) QRPoll(ctx context.Context, sessionID string) (QRPoll, error) {
	if strings.TrimSpace(sessionID) == "" {
		return QRPoll{}, errBadRequest("缺少 sessionId")
	}
	res, err := x.svc.QRPoll(ctx, sessionID)
	if errors.Is(err, xm.ErrQRExpired) {
		return QRPoll{Status: QRExpired, Message: "二维码已过期"}, nil
	}
	if err != nil {
		return QRPoll{}, xmError(err)
	}
	switch res.Status {
	case xm.QROK:
		x.bundles.clear()
		return QRPoll{Status: QRConfirmed, Account: res.Session.Nickname}, nil
	case xm.QRExpired:
		return QRPoll{Status: QRExpired, Message: adaptFirst(res.Message, "二维码已过期")}, nil
	default:
		return QRPoll{Status: QRWaiting, Message: res.Message}, nil
	}
}

func (x *ximalayaMode) ImportAuth(ctx context.Context, raw []byte) (AuthState, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return AuthState{}, errBadRequest("缺少登录凭证")
	}
	if _, err := x.svc.ImportCookie(ctx, s); err != nil {
		if errors.Is(err, xm.ErrNeedLogin) {
			return AuthState{}, errBadRequest("未找到有效的 1&_token Cookie")
		}
		return AuthState{}, xmError(err)
	}
	x.bundles.clear()
	return x.Auth(ctx), nil
}

func (x *ximalayaMode) Logout(ctx context.Context) error {
	x.bundles.clear()
	return x.svc.Logout(ctx)
}

func (x *ximalayaMode) Recent(ctx context.Context) ([]hub.Item, error) {
	hist, err := x.svc.History(ctx, 1, 50)
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(hist))
	for _, h := range hist {
		if h.AlbumID == "" {
			continue
		}
		out = append(out, hub.Item{
			Source:    hub.Ximalaya,
			ID:        h.AlbumID,
			Episode:   max(h.OrderNo, 1),
			Ref:       xmTrackRef(h.TrackID),
			Title:     adaptFirst(h.AlbumTitle, h.TrackTitle),
			Author:    h.Author,
			Cover:     h.CoverURL,
			Duration:  time.Duration(h.DurationSec) * time.Second,
			Progress:  time.Duration(h.PositionSec) * time.Second,
			WatchedAt: h.UpdatedAt,
		})
	}
	return out, nil
}
