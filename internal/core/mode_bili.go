package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"douyin/internal/hub"
	"douyin/internal/media"
)

func init() { constructors[ModeBili] = newBiliMode }

// newBiliService builds MyBili's client; tests swap in a fake.
var newBiliService = func(c bili.Config) tvBiliService { return bili.New(c) }

type tvBiliService interface {
	bili.CollectionService
	DanmakuSegment(context.Context, int64, int) ([]bili.Danmaku, error)
}

// biliMode is MyBili: B站's feeds, videos, Bangumi and live rooms through
// internal/bili, as the desktop's ensureBili configures it.
type biliMode struct {
	base
	e   *env
	cfg bili.Config

	mu  sync.Mutex
	svc tvBiliService
	// refs maps an episode's Ref (a part's cid, a Bangumi episode's ep id)
	// to the aid and cid the progress report and danmaku need.
	refs        map[int64]biliRef
	details     *adaptCache[bili.VideoDetail]
	seasons     *adaptCache[bili.PGCSeason]
	collections *adaptCache[Detail]
	danmaku     *adaptCache[[]bili.Danmaku]
	shots       *adaptCache[*SeekPreview] // by bvid:cid
	lastReport  map[int64]time.Time
	home        biliHomeRecs
}

// biliHomeRecs is the session's 首页 recommendation state (#1034). B站 answers
// the same fresh_idx with the same cached batch, so a refresh, whose cursor
// is "", must not go back to fresh_idx 1: fresh only moves forward, and
// seen keeps what was shown so a batch B站 repeats is dropped, as the
// desktop's homeBatch and seen do.
type biliHomeRecs struct {
	fresh int
	seen  map[string]bool
	order []string // seen's keys, oldest first
}

const (
	biliHomeSeenCap  = 400 // recent recommendations a refresh steers clear of
	biliHomeMinCards = 12  // fewer new cards than this tops up from the next batch
	biliHomeTries    = 3
)

// biliRef is what a report needs of a part: its aid and cid, and for a
// Bangumi episode its season, ep id and season_type, which B站 keeps the
// season's progress by.
type biliRef struct {
	aid, cid   int64
	season, ep int64
	seasonKind int
}

func pgcRef(s bili.PGCSeason, ep bili.PGCEpisode) biliRef {
	return biliRef{aid: ep.AID, cid: ep.CID, season: s.SeasonID, ep: ep.EPID, seasonKind: s.Kind}
}

func newBiliMode(e *env) (adapter, error) {
	cfg := bili.Config{ProfileDir: e.profileDir, Direct: true}
	return &biliMode{
		e: e, cfg: cfg, svc: newBiliService(cfg),
		refs:        map[int64]biliRef{},
		details:     newAdaptCache[bili.VideoDetail](32),
		seasons:     newAdaptCache[bili.PGCSeason](16),
		collections: newAdaptCache[Detail](8),
		danmaku:     newAdaptCache[[]bili.Danmaku](20),
		shots:       newAdaptCache[*SeekPreview](8),
		lastReport:  map[int64]time.Time{},
	}, nil
}

func (b *biliMode) service() tvBiliService {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.svc
}

func (b *biliMode) Info(context.Context) ModeInfo {
	return ModeInfo{Ready: true, SignedIn: b.service().LoggedIn()}
}

const (
	biliChHome    = "home"
	biliChDynamic = "dynamic"
	biliChHot     = "hot"
	biliChPGC     = "pgc"
	biliChLive    = "live"
	biliChMine    = "mine"
)

func (b *biliMode) Channels(context.Context) ([]ChannelTab, error) {
	return []ChannelTab{
		{ID: biliChHome, Title: "首页", Kind: "grid"},
		{ID: biliChDynamic, Title: "动态", Kind: "grid"},
		{ID: biliChHot, Title: "热门", Kind: "grid"},
		{ID: biliChPGC, Title: "番剧", Kind: "grid"},
		{ID: biliChLive, Title: "直播", Kind: "live"},
		{ID: biliChMine, Title: "我的", Kind: "mine"},
	}, nil
}

func biliPartitionFilter(key, label string, ps []bili.Partition) FilterGroup {
	g := FilterGroup{Key: key, Label: label}
	for _, p := range ps {
		v := strconv.Itoa(p.ID)
		if p.ID == 0 {
			v = ""
		}
		g.Options = append(g.Options, FilterOption{Value: v, Label: p.Name})
	}
	return g
}

func (b *biliMode) Feed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	svc := b.service()
	page := max(1, adaptAtoi(q.Cursor))
	if id, ok := strings.CutPrefix(q.Channel, "author:"); ok {
		return b.authorFeed(ctx, svc, strings.TrimSpace(id), page)
	}
	var (
		vs   []bili.Video
		more bool
		err  error
		out  FeedPage
	)
	switch q.Channel {
	case biliChHome, "":
		out.Filters = []FilterGroup{biliPartitionFilter("tid", "分区", bili.HomePartitions)}
		if tid := adaptAtoi(q.Filter.Get("tid")); tid > 0 {
			vs, more, err = svc.RegionFeed(ctx, tid, page)
		} else {
			var fresh int
			vs, fresh, err = b.recommend(ctx, svc, adaptAtoi(q.Cursor))
			page, more = fresh, len(vs) > 0
		}
	case biliChDynamic:
		if !svc.LoggedIn() {
			return FeedPage{}, ErrNeedLogin("登录哔哩哔哩后查看动态")
		}
		out.Filters = []FilterGroup{{
			Key:   "type",
			Label: "动态",
			Options: []FilterOption{
				{Value: "all", Label: "综合"},
				{Value: "video", Label: "视频"},
			},
		}}
		all := strings.TrimSpace(q.Filter.Get("type")) != "video"
		dp, derr := svc.DynamicVideos(ctx, bili.DynamicQuery{
			Offset:      q.Cursor,
			All:         all,
			IncludeText: all,
		})
		if derr != nil {
			return FeedPage{}, derr
		}
		out.Items = b.dynamicCards(dp.Items)
		out.NextCursor, out.HasMore = dp.NextOffset, dp.HasMore && dp.NextOffset != ""
		return out, nil
	case biliChHot:
		// "" is 热门; every rank board, 全站 (0) too, goes by its number.
		rank := FilterGroup{Key: "rid", Label: "排行榜", Options: []FilterOption{{Value: "", Label: "热门"}}}
		for _, p := range bili.RankCategories {
			rank.Options = append(rank.Options, FilterOption{Value: strconv.Itoa(p.ID), Label: p.Name + "排行"})
		}
		out.Filters = []FilterGroup{rank}
		if rid := q.Filter.Get("rid"); rid != "" {
			vs, err = svc.Ranking(ctx, adaptAtoi(rid))
		} else {
			vs, more, err = svc.Popular(ctx, page)
		}
	case biliChPGC:
		out.Filters = []FilterGroup{biliPartitionFilter("type", "类型", bili.PGCCategories)}
		st := max(1, adaptAtoi(q.Filter.Get("type")))
		filters, ok := svc.(bili.PGCFilterService)
		var groups []bili.PGCFilterGroup
		if ok {
			groups, _ = filters.PGCConditions(ctx, st)
		}
		if len(groups) == 0 {
			groups = bili.DefaultPGCConditions(st)
		}
		for _, g := range groups {
			group := FilterGroup{Key: g.Key, Label: g.Label}
			for _, o := range g.Options {
				group.Options = append(group.Options, FilterOption(o))
			}
			out.Filters = append(out.Filters, group)
		}
		query := bili.PGCIndexQuery{SeasonType: st, Page: page, Order: q.Filter.Get("order"), Sort: q.Filter.Get("sort"),
			IsFinish: q.Filter.Get("is_finish"), SeasonStatus: q.Filter.Get("season_status"), Area: q.Filter.Get("area"),
			Year: q.Filter.Get("year"), StyleID: q.Filter.Get("style_id")}
		var ss []bili.PGCSeason
		if ok && (query.Order != "" || query.IsFinish != "" || query.SeasonStatus != "" || query.Area != "" || query.Year != "" || query.StyleID != "") {
			ss, more, err = filters.PGCIndexFiltered(ctx, query)
		} else {
			ss, more, err = svc.PGCIndex(ctx, st, page)
		}
		if err != nil {
			return FeedPage{}, err
		}
		for _, s := range ss {
			out.Items = append(out.Items, b.seasonCard(s))
		}
		if more {
			out.NextCursor, out.HasMore = strconv.Itoa(page+1), true
		}
		return out, nil
	case biliChLive:
		rooms, lmore, lerr := svc.LiveRecommend(ctx, page)
		if lerr != nil {
			return FeedPage{}, lerr
		}
		for _, r := range rooms {
			out.Items = append(out.Items, b.liveCard(r))
		}
		if lmore {
			out.NextCursor, out.HasMore = strconv.Itoa(page+1), true
		}
		return out, nil
	case biliChMine:
		return b.mine(ctx, svc, q.Filter.Get("tab"))
	default:
		return FeedPage{}, errNotFound("未知频道：" + q.Channel)
	}
	if err != nil {
		return FeedPage{}, err
	}
	out.Items = b.videoCards(vs)
	if more {
		out.NextCursor, out.HasMore = strconv.Itoa(page+1), true
	}
	return out, nil
}

// recommend is a batch of 首页 recommendations not shown this session. Each
// call asks B站 for the next fresh_idx, at least cursor, and tops up from
// the batch after it while too few cards are new. When B站 has nothing new
// the last batch comes back as it is, so a refresh never blanks the feed.
// fresh is the last fresh_idx asked for.
func (b *biliMode) recommend(ctx context.Context, svc tvBiliService, cursor int) (out []bili.Video, fresh int, err error) {
	var last []bili.Video
	for try := 0; try < biliHomeTries && len(out) < biliHomeMinCards; try++ {
		b.mu.Lock()
		fresh = max(cursor, b.home.fresh+1)
		b.home.fresh = fresh
		b.mu.Unlock()
		vs, rerr := svc.Recommend(ctx, fresh)
		if rerr != nil && try == 0 {
			return nil, fresh, rerr
		}
		if rerr != nil || len(vs) == 0 {
			break
		}
		last = vs
		b.mu.Lock()
		out = append(out, b.home.unseen(vs)...)
		b.mu.Unlock()
	}
	if len(out) == 0 {
		out = last
	}
	return out, fresh, nil
}

// unseen keeps the videos of vs h has not seen, and marks them seen.
func (h *biliHomeRecs) unseen(vs []bili.Video) []bili.Video {
	if h.seen == nil {
		h.seen = map[string]bool{}
	}
	var out []bili.Video
	for _, v := range vs {
		if h.seen[v.BVID] {
			continue
		}
		h.seen[v.BVID] = true
		h.order = append(h.order, v.BVID)
		out = append(out, v)
	}
	if n := len(h.order) - biliHomeSeenCap; n > 0 {
		for _, id := range h.order[:n] {
			delete(h.seen, id)
		}
		h.order = slices.Clone(h.order[n:])
	}
	return out
}

// authorFeed is an uploader's page: page 1 with their card as the hero
// (kept when the card fails but the videos come), later pages by number.
func (b *biliMode) authorFeed(ctx context.Context, svc bili.CollectionService, id string, page int) (FeedPage, error) {
	mid, err := strconv.ParseInt(id, 10, 64)
	if err != nil || mid <= 0 {
		return FeedPage{}, errBadRequest("缺少作者 ID")
	}
	var (
		prof    bili.SpaceProfile
		profErr error
		wg      sync.WaitGroup
	)
	if page == 1 {
		wg.Add(1)
		go func() { defer wg.Done(); prof, profErr = svc.SpaceProfile(ctx, mid) }()
	}
	vs, more, _, err := svc.SpaceVideos(ctx, mid, page, "pubdate", "")
	wg.Wait()
	out := FeedPage{Items: b.videoCards(vs)}
	if more {
		out.NextCursor, out.HasMore = strconv.Itoa(page+1), true
	}
	if page > 1 {
		return out, err
	}
	switch {
	case profErr == nil && prof.Name != "":
		sub := strings.TrimSpace(prof.Sign)
		if sub == "" {
			sub = joinNonEmpty(" · ", biliCount(prof.Fans, "粉丝"), biliCount(prof.ArchiveCount, "投稿"))
		}
		out.Hero = authorHero(b.e, ModeBili, id, prof.Name, bili.NormalizeImageURL(prof.Avatar), sub,
			creatorExtra(prof.IsFollowing, svc.LoggedIn(), prof.Sign, prof.Fans, prof.Likes, prof.ArchiveCount))
	case err == nil && len(vs) > 0:
		o := vs[0].Owner
		out.Hero = authorHero(b.e, ModeBili, id, o.Name, bili.NormalizeImageURL(o.Avatar), "",
			creatorExtra(false, svc.LoggedIn(), "", 0, 0, 0))
	case err == nil:
		err = profErr
	}
	if err != nil && out.Hero == nil {
		return FeedPage{}, err
	}
	return out, nil
}

func biliCount(n int64, unit string) string {
	if n <= 0 {
		return ""
	}
	return adaptCount(n) + unit
}

func (b *biliMode) mine(ctx context.Context, svc bili.CollectionService, tab string) (FeedPage, error) {
	if !svc.LoggedIn() {
		return FeedPage{}, ErrNeedLogin("登录哔哩哔哩后查看我的")
	}
	if tab == "collections" {
		cards, err := b.collectedCards(ctx, svc)
		return FeedPage{Items: cards}, err
	}
	var (
		wg          sync.WaitGroup
		hist        bili.HistoryPage
		later       []bili.Video
		favs        []bili.Video
		collections []MediaCard
		favName     = "收藏"
		herr        error
	)
	wg.Add(4)
	go func() { defer wg.Done(); collections, _ = b.collectedCards(ctx, svc) }()
	go func() { defer wg.Done(); hist, herr = svc.History(ctx, bili.HistoryCursor{}) }()
	go func() { defer wg.Done(); later, _ = svc.WatchLater(ctx) }()
	go func() {
		defer wg.Done()
		fs, err := svc.FavFolders(ctx, 0)
		if err != nil || len(fs) == 0 {
			return
		}
		favName = fs[0].Title
		favs, _, _ = svc.FavResources(ctx, fs[0].ID, 1)
	}()
	wg.Wait()
	if herr != nil && len(collections) == 0 {
		return FeedPage{}, herr
	}
	var hcards []MediaCard
	for _, it := range hist.Items {
		var c MediaCard
		if it.Business == "pgc" && it.SeasonID > 0 {
			c = b.seasonCard(bili.PGCSeason{SeasonID: it.SeasonID, Title: it.Video.Title, Cover: it.Video.Cover})
			c.Aspect, c.Ref, c.Subtitle = Aspect16x9, it.EPID, it.PartTitle
		} else if it.Video.BVID != "" {
			c = b.videoCard(it.Video)
		} else {
			continue
		}
		c.ProgressSec = int(it.Progress.Seconds())
		if it.Progress < 0 {
			c.ProgressSec = c.DurationSec
		}
		if !it.ViewAt.IsZero() {
			at := it.ViewAt.UTC()
			c.WatchedAt = &at
		}
		hcards = append(hcards, c)
	}
	shelves := []Shelf{{ID: "history", Title: "历史记录", Aspect: Aspect16x9, Items: adaptCards(hcards)}}
	if len(later) > 0 {
		shelves = append(shelves, Shelf{ID: "later", Title: "稍后再看", Aspect: Aspect16x9, Items: b.videoCards(later)})
	}
	if len(favs) > 0 {
		shelves = append(shelves, Shelf{ID: "fav", Title: favName, Aspect: Aspect16x9, Items: b.videoCards(favs)})
	}
	if len(collections) > 0 {
		shelves = append(shelves, Shelf{ID: "collections", Title: "收藏的合集与订阅", Aspect: Aspect16x9, Items: collections})
	}
	return FeedPage{Shelves: shelves}, nil
}

func (b *biliMode) collectedCards(ctx context.Context, svc bili.CollectionService) ([]MediaCard, error) {
	folders, err := svc.CollectedFolders(ctx)
	if err != nil {
		return nil, err
	}
	cards := make([]MediaCard, 0, len(folders))
	for _, f := range folders {
		cards = append(cards, b.collectionCard(f))
	}
	return cards, nil
}

func (b *biliMode) collectionCard(f bili.Collection) MediaCard {
	prefix, badge := "fav_folder:", "订阅夹"
	if f.Season {
		prefix, badge = "ugc_season:", "合集"
	}
	if f.Count > 0 {
		badge += fmt.Sprintf(" · 共%d集", f.Count)
	}
	return MediaCard{Source: ModeBili, ID: prefix + adaptID(f.ID), Title: f.Title, Author: f.Owner.Name,
		AuthorID: adaptID(f.Owner.MID), Cover: b.e.ImageURL(ModeBili, f.Cover), Aspect: Aspect16x9, CoverFormat: "auto",
		Badge: badge, TotalEpisodes: f.Count, Extra: map[string]any{}}
}

func (b *biliMode) collectionDetail(ctx context.Context, id string, f bili.Collection) (Detail, error) {
	svc := b.service()
	if !svc.LoggedIn() {
		return Detail{}, ErrNeedLogin("登录哔哩哔哩后查看合集")
	}
	if d, ok := b.collections.get(id); ok {
		return d, nil
	}
	info, vs, err := svc.CollectionVideos(ctx, f)
	if err != nil {
		return Detail{}, err
	}
	if len(vs) == 0 {
		return Detail{}, errNotFound("合集内没有可播放的视频")
	}
	info.Title = adaptFirst(info.Title, vs[0].Title)
	info.Cover = adaptFirst(info.Cover, vs[0].Cover)
	info.Count = len(vs)
	eps := make([]Episode, 0, len(vs))
	for i, v := range vs {
		// Folder entries often omit cid. A negative aid is stable across
		// reordering and cannot collide with a part cid or a PGC episode id.
		ref := v.CID
		if ref == 0 {
			ref = -v.AID
		}
		eps = append(eps, Episode{
			Index: i, ID: v.BVID, Ref: ref, Title: adaptFirst(v.Title, fmt.Sprintf("第%d集", i+1)),
			DurationSec: int(v.Duration.Seconds()), Extra: map[string]any{},
		})
	}
	d := collectionDetail(b.collectionCard(info), eps)
	b.collections.put(id, d)
	return d, nil
}

func (b *biliMode) dynamicCards(vs []bili.Video) []MediaCard {
	out := make([]MediaCard, 0, len(vs))
	for _, v := range vs {
		if v.BVID != "" || v.EPID > 0 {
			c := b.videoCard(v)
			if v.EPID > 0 {
				c.ID, c.Ref, c.Badge = "ep"+strconv.FormatInt(v.EPID, 10), v.EPID, v.TName
			}
			if c.Badge == "" && v.TName == "转发" {
				c.Badge = "转发"
			}
			out = append(out, c)
			continue
		}
		if c, ok := b.dynamicPostCard(v); ok {
			out = append(out, c)
		}
	}
	return out
}

func (b *biliMode) proxyBiliImages(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		if proxied := b.e.ImageURL(ModeBili, bili.NormalizeImageURL(u)); proxied != "" {
			out = append(out, proxied)
		}
	}
	return out
}

func biliDynamicTimeText(v bili.Video) (shortTime, fullTime string) {
	if t := strings.TrimSpace(v.PubText); t != "" {
		return t, t
	}
	if !v.PubDate.IsZero() {
		return v.PubDate.Format("2006-01-02"), v.PubDate.Format("2006-01-02 15:04")
	}
	return "", ""
}

func (b *biliMode) dynamicPostCard(v bili.Video) (MediaCard, bool) {
	post := v.Dynamic
	postID := ""
	if post != nil {
		postID = strings.TrimSpace(post.ID)
	}
	if postID == "" {
		postID = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v.Link), "https://t.bilibili.com/"))
	}
	if postID == "" {
		return MediaCard{}, false
	}

	kind := "word"
	if post != nil && post.Kind != "" {
		kind = post.Kind
	} else if v.TName == "转发" {
		kind = "forward"
	} else if v.Cover != "" {
		kind = "draw"
	}

	var pics, origPics []string
	if post != nil {
		pics = b.proxyBiliImages(post.Pictures)
		origPics = b.proxyBiliImages(post.OrigPictures)
	}
	if len(pics) == 0 && len(origPics) == 0 && v.Cover != "" {
		pics = b.proxyBiliImages([]string{v.Cover})
	}

	imageCount := len(pics)
	if imageCount == 0 {
		imageCount = len(origPics)
	}

	badge := "动态"
	switch {
	case kind == "forward" && imageCount > 1:
		badge = fmt.Sprintf("转发 · %d图", imageCount)
	case kind == "forward" && imageCount == 1:
		badge = "转发图文"
	case kind == "forward":
		badge = "转发动态"
	case imageCount > 1:
		badge = fmt.Sprintf("图文 · %d图", imageCount)
	case imageCount == 1:
		badge = "图文"
	}

	shortTime, fullTime := biliDynamicTimeText(v)
	var subParts []string
	if name := strings.TrimSpace(v.Owner.Name); name != "" {
		subParts = append(subParts, name)
	}
	if shortTime != "" {
		subParts = append(subParts, shortTime)
	}

	cover := ""
	if v.Cover != "" {
		cover = b.e.ImageURL(ModeBili, bili.ResizeImageURL(bili.NormalizeImageURL(v.Cover), 640, 360))
	}

	text := strings.TrimSpace(v.Desc)
	postTitle := ""
	topic := ""
	if post != nil {
		postTitle = strings.TrimSpace(post.Title)
		topic = strings.TrimSpace(post.Topic)
		if t := strings.TrimSpace(post.Text); t != "" {
			text = t
		}
	}
	if text == "" && kind != "forward" {
		text = strings.TrimSpace(v.Title)
	}

	extra := map[string]any{
		"kind":        "dynamic",
		"dynamicType": kind,
		"dynamicId":   postID,
	}
	if post != nil && post.BodyRef.OpusID != "" {
		extra["opusId"] = post.BodyRef.OpusID
		if post.BodyRef.CVID != "" {
			extra["cvid"] = post.BodyRef.CVID
		}
	}
	if avatar := b.e.ImageURL(ModeBili, bili.NormalizeImageURL(v.Owner.Avatar)); avatar != "" {
		extra["authorAvatar"] = avatar
	}
	if fullTime != "" {
		extra["pubTime"] = fullTime
	}
	if postTitle != "" {
		extra["postTitle"] = postTitle
	}
	if text != "" {
		extra["text"] = text
	}
	if topic != "" {
		extra["topic"] = topic
	}
	if len(pics) > 0 {
		extra["images"] = pics
	}
	if link := strings.TrimSpace(v.Link); link != "" {
		extra["link"] = link
	}
	if post != nil && kind == "forward" {
		if ft := strings.TrimSpace(post.ForwardText); ft != "" {
			extra["forwardText"] = ft
		}
		if name := strings.TrimSpace(post.OrigAuthor.Name); name != "" {
			extra["origAuthor"] = name
		}
		if post.OrigAuthor.MID > 0 {
			extra["origAuthorId"] = adaptID(post.OrigAuthor.MID)
		}
		if avatar := b.e.ImageURL(ModeBili, bili.NormalizeImageURL(post.OrigAuthor.Avatar)); avatar != "" {
			extra["origAuthorAvatar"] = avatar
		}
		if ot := strings.TrimSpace(post.OrigTitle); ot != "" {
			extra["origTitle"] = ot
		}
		if otxt := strings.TrimSpace(post.OrigText); otxt != "" {
			extra["origText"] = otxt
		}
		if len(origPics) > 0 {
			extra["origImages"] = origPics
		}
		if bvid := strings.TrimSpace(post.OrigBVID); bvid != "" {
			extra["origBvid"] = bvid
		}
		if oc := b.e.ImageURL(ModeBili, bili.ResizeImageURL(bili.NormalizeImageURL(post.OrigCover), 640, 360)); oc != "" {
			extra["origCover"] = oc
		}
	}

	title := strings.TrimSpace(v.Title)
	if title == "" {
		switch kind {
		case "forward":
			title = "转发动态"
		case "draw":
			title = "图文动态"
		default:
			title = "文字动态"
		}
	}

	return MediaCard{
		Source:      ModeBili,
		ID:          "dyn:" + postID,
		Title:       title,
		Subtitle:    strings.Join(subParts, " · "),
		Author:      strings.TrimSpace(v.Owner.Name),
		AuthorID:    adaptID(v.Owner.MID),
		Cover:       cover,
		CoverFormat: "auto",
		Aspect:      Aspect16x9,
		Badge:       badge,
		Extra:       extra,
	}, true
}

func (b *biliMode) videoCards(vs []bili.Video) []MediaCard {
	out := make([]MediaCard, 0, len(vs))
	for _, v := range vs {
		if v.BVID != "" {
			out = append(out, b.videoCard(v))
		}
	}
	return out
}

func (b *biliMode) videoCard(v bili.Video) MediaCard {
	sub := v.PubText
	if !v.PubDate.IsZero() {
		sub = v.PubDate.Format("2006-01-02")
	}
	if v.Stat.View > 0 {
		sub = strings.TrimPrefix(sub+" · "+adaptCount(v.Stat.View)+"播放", " · ")
	}
	extra := map[string]any{"aid": v.AID}
	if avatar := b.e.ImageURL(ModeBili, bili.NormalizeImageURL(v.Owner.Avatar)); avatar != "" {
		extra["authorAvatar"] = avatar
	}
	// Counts for the card's cover overlay and player detail header, as the Bilibili app shows them.
	if v.Stat.View > 0 {
		extra["viewCount"] = adaptCount(v.Stat.View)
	}
	if v.Stat.Danmaku > 0 {
		extra["danmakuCount"] = adaptCount(v.Stat.Danmaku)
	}
	if !v.PubDate.IsZero() {
		extra["pubTime"] = v.PubDate.Local().Format("2006年1月2日 15:04")
	} else if t := strings.TrimSpace(v.PubText); t != "" {
		extra["pubTime"] = t
	}
	if v.Stat.Like > 0 {
		extra["likeCount"] = v.Stat.Like
	}
	if v.Stat.Coin > 0 {
		extra["coinCount"] = v.Stat.Coin
	}
	if v.Stat.Favorite > 0 {
		extra["favoriteCount"] = v.Stat.Favorite
	}
	if v.Stat.Share > 0 {
		extra["shareCount"] = v.Stat.Share
	}
	if v.Stat.Reply > 0 {
		extra["commentCount"] = v.Stat.Reply
	}
	return MediaCard{
		Source: ModeBili, ID: v.BVID, Title: v.Title, Subtitle: sub,
		Author: v.Owner.Name, AuthorID: adaptID(v.Owner.MID),
		Cover:       b.e.ImageURL(ModeBili, bili.ResizeImageURL(bili.NormalizeImageURL(v.Cover), 640, 360)),
		CoverFormat: "auto", Aspect: Aspect16x9, Badge: v.RcmdReason,
		DurationSec: int(v.Duration.Seconds()), Extra: extra,
	}
}

// biliSeasonKey is a Bangumi season's id, "ss" and its number, as the hub
// and the desktop name it.
func biliSeasonKey(id int64) string { return "ss" + strconv.FormatInt(id, 10) }

func (b *biliMode) seasonCard(s bili.PGCSeason) MediaCard {
	return MediaCard{
		Source: ModeBili, ID: biliSeasonKey(s.SeasonID), Title: s.Title, Subtitle: s.IndexShow,
		Cover:       b.e.ImageURL(ModeBili, bili.NormalizeImageURL(s.Cover)),
		CoverFormat: "auto", Aspect: Aspect3x4, Badge: s.Badge, Score: s.Score,
		TotalEpisodes: len(s.Episodes), Extra: map[string]any{"seasonType": s.SeasonType},
	}
}

func biliLiveKey(room int64) string { return "live:" + strconv.FormatInt(room, 10) }

func (b *biliMode) liveCard(r bili.LiveRoom) MediaCard {
	cover := r.Cover
	if cover == "" {
		cover = r.Face
	}
	sub := r.AreaName
	if r.Online > 0 {
		sub = strings.TrimPrefix(sub+" · "+adaptCount(r.Online)+"人气", " · ")
	}
	return MediaCard{
		Source: ModeBili, ID: biliLiveKey(r.RoomID), Title: r.Title, Subtitle: sub,
		Author: r.UName, AuthorID: adaptID(r.UID),
		Cover:       b.e.ImageURL(ModeBili, bili.NormalizeImageURL(cover)),
		CoverFormat: "auto", Aspect: Aspect16x9, Badge: "直播", IsLive: r.LiveStatus == 1,
		Extra: map[string]any{"roomId": r.RoomID},
	}
}

type biliTarget struct {
	collection bili.Collection
	bvid       string
	season     int64
	ep         int64
	room       int64
}

func parseBiliID(id string) (biliTarget, error) {
	id = strings.TrimSpace(id)
	switch {
	case strings.HasPrefix(id, "ugc_season:"), strings.HasPrefix(id, "fav_folder:"):
		prefix, raw, _ := strings.Cut(id, ":")
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return biliTarget{collection: bili.Collection{ID: n, Season: prefix == "ugc_season"}}, nil
		}
	case strings.HasPrefix(id, "live:"):
		n, _ := strconv.ParseInt(id[5:], 10, 64)
		if n > 0 {
			return biliTarget{room: n}, nil
		}
	case strings.HasPrefix(id, "ss"):
		n, _ := strconv.ParseInt(id[2:], 10, 64)
		if n > 0 {
			return biliTarget{season: n}, nil
		}
	case strings.HasPrefix(id, "ep"):
		n, _ := strconv.ParseInt(id[2:], 10, 64)
		if n > 0 {
			return biliTarget{ep: n}, nil
		}
	default:
		if bv := bili.ExtractBVID(id); bv != "" {
			return biliTarget{bvid: bv}, nil
		}
	}
	return biliTarget{}, errBadRequest("无法识别的 B站 id：" + id)
}

func (b *biliMode) detail(ctx context.Context, bvid string) (bili.VideoDetail, error) {
	if d, ok := b.details.get(bvid); ok {
		return d, nil
	}
	d, err := b.service().VideoDetail(ctx, bvid)
	if err != nil {
		return d, err
	}
	b.details.put(bvid, d)
	b.mu.Lock()
	for _, p := range d.Pages {
		b.refs[p.CID] = biliRef{aid: d.AID, cid: p.CID}
	}
	b.mu.Unlock()
	return d, nil
}

func (b *biliMode) season(ctx context.Context, t biliTarget) (bili.PGCSeason, error) {
	key := fmt.Sprintf("%d/%d", t.season, t.ep)
	if s, ok := b.seasons.get(key); ok {
		return s, nil
	}
	s, err := b.service().PGCSeasonDetail(ctx, t.season, t.ep)
	if err != nil {
		return s, err
	}
	b.seasons.put(key, s)
	b.mu.Lock()
	if len(b.refs) > 4096 {
		b.refs = map[int64]biliRef{}
	}
	for _, ep := range s.Episodes {
		b.refs[ep.EPID] = pgcRef(s, ep)
	}
	b.mu.Unlock()
	return s, nil
}

func (b *biliMode) pgcEpisodes(s bili.PGCSeason) []Episode {
	eps := make([]Episode, 0, len(s.Episodes))
	for i, ep := range s.Episodes {
		title := strings.TrimSpace(ep.Title + " " + ep.LongTitle)
		if _, err := strconv.Atoi(ep.Title); err == nil {
			title = strings.TrimSpace("第" + ep.Title + "话 " + ep.LongTitle)
		}
		eps = append(eps, Episode{
			Index: i, ID: "ep" + strconv.FormatInt(ep.EPID, 10), Title: title, Ref: ep.EPID,
			DurationSec: int(ep.Duration.Seconds()), Extra: map[string]any{"badge": ep.Badge, "bvid": ep.BVID},
		})
	}
	return eps
}

func biliPartEpisodes(d bili.VideoDetail) []Episode {
	eps := make([]Episode, 0, len(d.Pages))
	for i, p := range d.Pages {
		title := p.Part
		if title == "" {
			title = fmt.Sprintf("P%d", i+1)
		}
		eps = append(eps, Episode{Index: i, ID: strconv.FormatInt(p.CID, 10), Title: title, Ref: p.CID, DurationSec: int(p.Duration.Seconds())})
	}
	return eps
}

func biliSeasonEpisodes(s *bili.Season) []Episode {
	eps := make([]Episode, 0, len(s.Episodes))
	for i, se := range s.Episodes {
		eps = append(eps, Episode{Index: i, ID: se.BVID, Title: se.Title, Ref: se.CID, DurationSec: int(se.Duration.Seconds()), Extra: map[string]any{"bvid": se.BVID}})
	}
	return eps
}

const (
	biliRouteParts  = "route-0"
	biliRouteSeason = "season"
)

func (b *biliMode) Detail(ctx context.Context, q DetailQuery) (Detail, error) {
	if id, ok := strings.CutPrefix(q.ID, "dyn:"); ok {
		svc, ok := b.service().(bili.PostBodyService)
		if !ok {
			return Detail{}, ErrUnsupported("动态正文暂不可用")
		}
		opusID, _ := q.Extra["opusId"].(string)
		if opusID == "" {
			opusID = id
		}
		cvid, _ := q.Extra["cvid"].(string)
		body, err := svc.PostBody(ctx, bili.PostRef{OpusID: opusID, CVID: cvid})
		if err != nil {
			return Detail{}, err
		}
		body.Images = b.proxyBiliImages(body.Images)
		return Detail{Card: MediaCard{ID: q.ID, Source: ModeBili, Title: body.Title}, PostBody: &body}, nil
	}
	t, err := parseBiliID(q.ID)
	if err != nil {
		return Detail{}, err
	}
	svc := b.service()
	switch {
	case t.collection.ID > 0:
		return b.collectionDetail(ctx, q.ID, t.collection)
	case t.room > 0:
		r, err := svc.LiveRoomInfo(ctx, t.room)
		if err != nil {
			return Detail{}, err
		}
		if r.RoomID == 0 {
			r.RoomID = t.room
		}
		card := b.liveCard(r)
		return Detail{
			Card: card, Description: r.ParentAreaName + " · " + r.AreaName,
			Routes:        []Route{{ID: biliRouteParts, Name: "直播", Episodes: []Episode{{Index: 0, ID: card.ID, Title: r.Title}}}},
			ResumeRouteID: biliRouteParts, CanFollow: r.UID > 0,
		}, nil
	case t.season > 0 || t.ep > 0:
		s, err := b.season(ctx, t)
		if err != nil {
			return Detail{}, err
		}
		card := b.seasonCard(s)
		d := Detail{
			Card: card, Description: s.Evaluate, Area: s.Areas,
			Routes:        []Route{{ID: biliRouteParts, Name: "正片", Episodes: b.pgcEpisodes(s)}},
			ResumeRouteID: biliRouteParts,
		}
		if t.ep > 0 {
			for i, ep := range s.Episodes {
				if ep.EPID == t.ep {
					d.ResumeEpisodeIndex = i
				}
			}
		}
		return d, nil
	}
	v, err := b.detail(ctx, t.bvid)
	if err != nil {
		return Detail{}, err
	}
	d := Detail{
		Card: b.videoCard(v.Video), Description: biliDescription(v.Desc),
		Routes:        []Route{{ID: biliRouteParts, Name: "选集", Episodes: biliPartEpisodes(v)}},
		ResumeRouteID: biliRouteParts, CanCollect: true, CanFollow: v.Owner.MID > 0,
	}
	if len(v.Tags) > 0 {
		d.Tags = append([]string(nil), v.Tags...)
	} else if v.TName != "" {
		d.Tags = []string{v.TName}
	}
	if !v.PubDate.IsZero() {
		d.Year = strconv.Itoa(v.PubDate.Year())
	}
	if v.Season != nil && len(v.Season.Episodes) > 1 {
		d.Routes = append(d.Routes, Route{ID: biliRouteSeason, Name: "合集·" + v.Season.Title, Episodes: biliSeasonEpisodes(v.Season)})
		if d.Card.Extra == nil {
			d.Card.Extra = map[string]any{}
		}
		d.Card.Extra["seasonTitle"] = v.Season.Title
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var (
		wg       sync.WaitGroup
		rel      []bili.Video
		relErr   error
		prof     bili.SpaceProfile
		profErr  error
		vidRel   bili.VideoRelation
		vidRelOK bool
		followed bool
	)
	wg.Add(1)
	go func() { defer wg.Done(); rel, relErr = svc.Related(rctx, t.bvid) }()
	if v.Owner.MID > 0 {
		wg.Add(1)
		go func() { defer wg.Done(); prof, profErr = svc.SpaceProfile(rctx, v.Owner.MID) }()
	}
	if svc.LoggedIn() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r, err := svc.VideoRelation(rctx, t.bvid); err == nil {
				vidRel, vidRelOK = r, true
			}
			if v.Owner.MID > 0 {
				followed, _ = svc.AuthorRelation(rctx, v.Owner.MID)
			}
		}()
	}
	wg.Wait()
	if relErr == nil {
		d.Related = b.videoCards(rel)
	}
	if profErr == nil {
		if d.Card.Extra == nil {
			d.Card.Extra = map[string]any{}
		}
		if s := biliCount(prof.Fans, "粉丝"); s != "" {
			d.Card.Extra["authorFans"] = s
		}
		if s := biliCount(prof.ArchiveCount, "视频"); s != "" {
			d.Card.Extra["authorVideos"] = s
		}
		if prof.VIPLabel != "" {
			d.Card.Extra["authorVip"] = true
		}
	}
	if vidRelOK {
		d.Collected = vidRel.Favorited
	}
	if followed {
		d.Followed = true
	}
	return d, nil
}

func (b *biliMode) commentImages(pictures []bili.CommentPicture) []string {
	urls := make([]string, len(pictures))
	for i, pic := range pictures {
		urls[i] = pic.URL
	}
	return b.proxyBiliImages(urls)
}

// commentAID is the aid (and uploader MID, when known) whose comment thread id
// (a video, a season or an episode) shows.
func (b *biliMode) commentAID(ctx context.Context, id string) (int64, int64, error) {
	t, err := parseBiliID(id)
	if err != nil {
		return 0, 0, err
	}
	var aid, ownerMID int64
	switch {
	case t.bvid != "":
		d, err := b.detail(ctx, t.bvid)
		if err != nil {
			return 0, 0, err
		}
		aid, ownerMID = d.AID, d.Owner.MID
	case t.season > 0 || t.ep > 0:
		s, err := b.season(ctx, t)
		if err != nil {
			return 0, 0, err
		}
		if t.ep > 0 {
			for _, ep := range s.Episodes {
				if ep.EPID == t.ep && ep.AID > 0 {
					aid = ep.AID
					break
				}
			}
		}
		if aid <= 0 && len(s.Episodes) > 0 {
			aid = s.Episodes[0].AID
		}
	}
	if aid <= 0 {
		return 0, 0, ErrUnsupported("这里没有评论")
	}
	return aid, ownerMID, nil
}

func (b *biliMode) Comments(ctx context.Context, id, cursor string) (CommentPage, error) {
	aid, ownerMID, err := b.commentAID(ctx, id)
	if err != nil {
		return CommentPage{}, err
	}
	p, err := b.service().Comments(ctx, aid, cursor, 3)
	if err != nil {
		return CommentPage{}, err
	}
	out := CommentPage{
		Items: []Comment{}, NextCursor: p.NextOffset, HasMore: p.HasMore && p.NextOffset != "",
		CanPost: true, Total: p.Total,
	}
	for _, c := range p.Items {
		out.Items = append(out.Items, b.comment(c, ownerMID))
	}
	return out, nil
}

func (b *biliMode) comment(c bili.Comment, ownerMID int64) Comment {
	item := Comment{
		ID: adaptID(c.RPID), Author: c.Author, Avatar: c.Avatar, Text: c.Content, Images: b.commentImages(c.Pictures),
		TimeText: adaptTimeText(c.Created), Location: c.Location, LikeCount: c.Likes, Liked: c.Liked, ReplyCount: c.ReplyCount,
		Pinned: c.Pinned, Level: c.Level, VIP: c.VIP, IsAuthor: ownerMID > 0 && c.MID == ownerMID,
		ReplyTo: c.ReplyTo, Segments: b.commentSegments(c.Segments),
	}
	for _, reply := range c.PreviewReplies {
		item.Replies = append(item.Replies, CommentReply{
			ID: adaptID(reply.RPID), Author: reply.Author, Avatar: reply.Avatar, ReplyTo: reply.ReplyTo,
			Text: reply.Content, TimeText: adaptTimeText(reply.Created), Location: reply.Location,
			LikeCount: reply.Likes, Liked: reply.Liked, Images: b.commentImages(reply.Pictures),
			Segments: b.commentSegments(reply.Segments),
		})
	}
	return item
}

var biliSegmentKinds = map[bili.CommentSegmentKind]string{
	bili.SegmentText: "text", bili.SegmentEmote: "emote", bili.SegmentMention: "mention",
	bili.SegmentURL: "url", bili.SegmentSearch: "search",
}

// commentSegments is nil for plain text, so the wire omits it. An emote's
// picture goes through the image proxy; a link keeps its own address.
func (b *biliMode) commentSegments(in []bili.CommentSegment) []CommentSegment {
	if !slices.ContainsFunc(in, func(s bili.CommentSegment) bool { return s.Kind != bili.SegmentText }) {
		return nil
	}
	out := make([]CommentSegment, 0, len(in))
	for _, s := range in {
		seg := CommentSegment{Kind: biliSegmentKinds[s.Kind], Text: s.Text, URL: s.URL, Size: s.Size}
		if s.Kind == bili.SegmentEmote {
			seg.URL = b.e.ImageURL(ModeBili, s.URL)
		}
		out = append(out, seg)
	}
	return out
}

// CommentReplies pages the replies under root comment replyID; the cursor is
// the 1-based page number.
func (b *biliMode) CommentReplies(ctx context.Context, id, replyID, cursor string) (CommentPage, error) {
	root, _ := strconv.ParseInt(replyID, 10, 64)
	if root <= 0 {
		return CommentPage{}, errBadRequest("replyId 无效")
	}
	aid, ownerMID, err := b.commentAID(ctx, id)
	if err != nil {
		return CommentPage{}, err
	}
	page := max(1, adaptAtoi(cursor))
	p, err := b.service().Replies(ctx, aid, root, page)
	if err != nil {
		return CommentPage{}, err
	}
	out := CommentPage{Items: []Comment{}, HasMore: p.HasMore, CanPost: true, Total: p.Total}
	if p.HasMore {
		out.NextCursor = strconv.Itoa(page + 1)
	}
	for _, c := range p.Items {
		out.Items = append(out.Items, b.comment(c, ownerMID))
	}
	return out, nil
}

func (b *biliMode) LikeComment(ctx context.Context, req CommentLikeRequest) error {
	svc := b.service()
	if !svc.LoggedIn() {
		return ErrNeedLogin("登录哔哩哔哩后才能给评论点赞")
	}
	rpid, _ := strconv.ParseInt(req.CommentID, 10, 64)
	if rpid <= 0 {
		return errBadRequest("commentId 无效")
	}
	aid, _, err := b.commentAID(ctx, req.ID)
	if err != nil {
		return err
	}
	return svc.LikeComment(ctx, aid, rpid, req.Like)
}

func (b *biliMode) Emotes(ctx context.Context) ([]EmotePackage, error) {
	pkgs, err := b.service().EmotePanel(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]EmotePackage, 0, len(pkgs))
	for _, p := range pkgs {
		pkg := EmotePackage{ID: strconv.FormatInt(p.ID, 10), Title: p.Title, Icon: b.e.ImageURL(ModeBili, p.Icon), Text: p.Text}
		for _, e := range p.Emotes {
			em := Emote{Text: e.Text}
			if e.URL != "" {
				em.URL = b.e.ImageURL(ModeBili, e.URL)
			}
			pkg.Emotes = append(pkg.Emotes, em)
		}
		out = append(out, pkg)
	}
	return out, nil
}

// PostComment comments on the thread id shows; ReplyID is the thread's root
// comment and ReplyToReplyID the reply answered (the root when empty).
func (b *biliMode) PostComment(ctx context.Context, req CommentPostRequest) (Comment, error) {
	svc := b.service()
	if !svc.LoggedIn() {
		return Comment{}, ErrNeedLogin("登录哔哩哔哩后才能发表评论")
	}
	aid, ownerMID, err := b.commentAID(ctx, req.ID)
	if err != nil {
		return Comment{}, err
	}
	root, _ := strconv.ParseInt(req.ReplyID, 10, 64)
	parent, _ := strconv.ParseInt(req.ReplyToReplyID, 10, 64)
	if parent == 0 && root > 0 {
		parent = root
	}
	c, err := svc.PostComment(ctx, aid, root, parent, req.Text)
	if err != nil {
		return Comment{}, err
	}
	return b.comment(c, ownerMID), nil
}

func (b *biliMode) Search(ctx context.Context, q, cursor string) (SearchSection, error) {
	svc := b.service()
	page := max(1, adaptAtoi(cursor))
	var (
		seasons []bili.PGCSeason
		wg      sync.WaitGroup
	)
	if page == 1 {
		wg.Add(1)
		go func() { defer wg.Done(); seasons, _, _ = svc.SearchPGC(ctx, q, 1) }()
	}
	vs, more, err := svc.Search(ctx, q, page)
	wg.Wait()
	if err != nil {
		return SearchSection{}, err
	}
	var out SearchSection
	for i, s := range seasons {
		if i == 4 {
			break
		}
		out.Items = append(out.Items, b.seasonCard(s))
	}
	out.Items = append(out.Items, b.videoCards(vs)...)
	if more {
		out.NextCursor = strconv.Itoa(page + 1)
	}
	return out, nil
}

func (b *biliMode) Suggest(ctx context.Context, q string) ([]string, error) {
	return b.service().Suggest(ctx, q)
}

func (b *biliMode) Hot(ctx context.Context) ([]string, error) {
	ws, err := b.service().HotSearch(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ws))
	for _, w := range ws {
		out = append(out, adaptFirst(w.ShowName, w.Keyword))
	}
	return out, nil
}

// biliAttemptTimeout bounds one stream candidate when another follows it.
const biliAttemptTimeout = 12 * time.Second

func (b *biliMode) Play(ctx context.Context, scope *PlayScope, req PlayRequest) (PlaySession, error) {
	t, err := parseBiliID(req.ID)
	if err != nil {
		return PlaySession{}, err
	}
	if t.room > 0 {
		return b.playLive(ctx, scope, t.room, req)
	}
	if t.season > 0 || t.ep > 0 {
		return b.playPGC(ctx, scope, t, req)
	}
	return b.playVideo(ctx, scope, t, req)
}

func (b *biliMode) playVideo(ctx context.Context, scope *PlayScope, t biliTarget, req PlayRequest) (PlaySession, error) {
	var collection Detail
	var ep Episode
	if t.collection.ID > 0 {
		var err error
		collection, err = b.collectionDetail(ctx, req.ID, t.collection)
		if err != nil {
			return PlaySession{}, err
		}
		ep = collectionEpisode(collection, req)
		t.bvid = ep.ID
	}
	bvid := t.bvid
	svc := b.service()
	d, err := b.detail(ctx, bvid)
	if err != nil {
		return PlaySession{}, err
	}
	routes := []RouteRef{{ID: biliRouteParts, Name: "选集", Active: true}}
	hasSeason := d.Season != nil && len(d.Season.Episodes) > 1
	if hasSeason {
		routes = append(routes, RouteRef{ID: biliRouteSeason, Name: "合集"})
	}
	episodes := biliPartEpisodes(d)
	part := min(max(req.EpisodeIndex, 0), max(len(d.Pages)-1, 0))
	inSeason := t.collection.ID == 0 && req.RouteID == biliRouteSeason && hasSeason
	cur := 0
	cid, _ := strconv.ParseInt(req.EpisodeID, 10, 64)
	if t.collection.ID > 0 {
		part = 0
	} else if inSeason {
		episodes = biliSeasonEpisodes(d.Season)
		// Explicit season picks carry a BVID. Switching from 选集 carries
		// the playing part's CID, whose index has no meaning in the season.
		cur = min(max(req.EpisodeIndex, 0), len(episodes)-1)
		part = 0
		for i, se := range d.Season.Episodes {
			picked := req.EpisodeID != "" && se.BVID == req.EpisodeID
			current := se.BVID == bvid || (d.AID > 0 && se.AID == d.AID)
			if picked || (cid > 0 && current) {
				cur = i
				break
			}
		}
		if se := d.Season.Episodes[cur]; se.BVID != "" && se.BVID != bvid {
			if d, err = b.detail(ctx, se.BVID); err != nil {
				return PlaySession{}, err
			}
		}
		routes[0].Active, routes[1].Active = false, true
	}
	if cid > 0 && t.collection.ID == 0 {
		for i, p := range d.Pages {
			if p.CID == cid {
				part = i
				break
			}
		}
	}
	if len(d.Pages) == 0 {
		return PlaySession{}, ErrUpstream(errors.New("这个视频没有可播放的分P"))
	}
	pg := d.Pages[part]
	if inSeason {
		episodes[cur].ID, episodes[cur].Ref = d.BVID, pg.CID
	} else {
		cur = part
	}
	b.rememberRef(pg.CID, d.AID, pg.CID)

	var (
		info    bili.PlayerInfo
		rel     bili.VideoRelation
		follow  bool
		wg      sync.WaitGroup
		infoErr error
	)
	sctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	wg.Add(1)
	go func() { defer wg.Done(); info, infoErr = svc.PlayerInfo(sctx, d.BVID, pg.CID) }()
	if svc.LoggedIn() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, _ = svc.VideoRelation(sctx, d.BVID)
			if d.Owner.MID > 0 {
				follow, _ = svc.AuthorRelation(sctx, d.Owner.MID)
			}
		}()
	}
	pb, err := svc.PlayURL(ctx, d.BVID, pg.CID, adaptAtoi(req.Quality))
	if err != nil {
		return PlaySession{}, err
	}
	pb = pb.WithAudio(adaptAtoi(req.AudioQuality), b.e.settings.Get().BiliAudioQuality)
	s, err := b.openPlayback(ctx, scope, svc, pb)
	if err != nil {
		return PlaySession{}, err
	}
	wg.Wait()

	s.ID, s.Title, s.Author, s.AuthorID = req.ID, d.Title, d.Owner.Name, adaptID(d.Owner.MID)
	s.Description = biliDescription(d.Desc)
	s.AuthorAvatar = b.e.ImageURL(ModeBili, bili.NormalizeImageURL(d.Owner.Avatar))
	s.Cover = b.e.ImageURL(ModeBili, bili.NormalizeImageURL(d.Cover))
	if len(d.Pages) > 1 {
		s.Subtitle = pg.Part
	}
	if pg.Width > 0 && pg.Height > 0 {
		s.AspectRatio = float64(pg.Width) / float64(pg.Height)
		s.IsVertical = pg.Height > pg.Width
	}
	if s.DurationSec == 0 {
		s.DurationSec = int(pg.Duration.Seconds())
	}
	if infoErr == nil {
		s.ResumePositionSec = int(info.LastPlayTime.Seconds())
		s.Subtitles = b.subtitles(scope, svc, info.Subtitles)
		for _, ch := range info.Chapters {
			s.Chapters = append(s.Chapters, Chapter{
				Title: ch.Title, StartSec: int(ch.From.Seconds()), EndSec: int(ch.To.Seconds()),
				Cover: b.e.ImageURL(ModeBili, bili.NormalizeImageURL(ch.Image)),
			})
		}
	}
	if t.collection.ID > 0 {
		setCollection(&s, collection, ep)
		s.AuthorID = adaptID(d.Owner.MID)
		if ep.Ref != 0 {
			b.rememberRef(ep.Ref, d.AID, pg.CID)
		}
	} else {
		// The phone lists 选集 and 合集 side by side, so the inactive one comes along (#699).
		if hasSeason && inSeason {
			routes[0].Episodes = biliPartEpisodes(d)
		} else if hasSeason {
			routes[1].Episodes = biliSeasonEpisodes(d.Season)
		}
		s.Episodes, s.CurrentEpisodeIndex, s.Routes = episodes, cur, routes
	}
	s.Danmaku = DanmakuInfo{Supported: true, Mode: "vod", Endpoint: biliDanmakuEndpoint(d.BVID, part)}
	s.SeekPreviewEndpoint = b.seekPreviewEndpoint(d.BVID, part)
	s.Actions = PlayActions{
		CanLike: true, Liked: rel.Liked, CanCollect: true, Collected: rel.Favorited,
		CanFollow: d.Owner.MID > 0, Followed: follow, Coined: rel.Coins > 0,
		LikeCount: d.Stat.Like, CoinCount: d.Stat.Coin, FavoriteCount: d.Stat.Favorite, ShareCount: d.Stat.Share,
		CommentCount: d.Stat.Reply,
	}
	return s, nil
}

// Bili shows "-" for a video posted without a description.
func biliDescription(desc string) string {
	if desc == "-" {
		return ""
	}
	return desc
}

func biliDanmakuEndpoint(id string, ep int) string {
	return "/api/v1/danmaku?" + url.Values{"source": {string(ModeBili)}, "id": {id}, "ep": {strconv.Itoa(ep)}}.Encode()
}

// seekPreviewEndpoint is where the phone gets part ep of id's seek preview
// (#861): B站's videoshot, as the desktop's player shows it.
func (b *biliMode) seekPreviewEndpoint(id string, ep int) string {
	if id == "" {
		return ""
	}
	return "/api/v1/seek-preview?" + url.Values{"source": {string(ModeBili)}, "id": {id}, "ep": {strconv.Itoa(ep)}}.Encode()
}

// SeekPreview is part ep of id's videoshot frames, their sheets through the
// image proxy; nil when B站 has none for it.
func (b *biliMode) SeekPreview(ctx context.Context, id string, ep int) (*SeekPreview, error) {
	t, err := parseBiliID(id)
	if err != nil {
		return nil, err
	}
	var (
		bvid string
		cid  int64
	)
	switch {
	case t.room > 0:
		return nil, nil
	case t.season > 0 || t.ep > 0:
		s, err := b.season(ctx, t)
		if err != nil {
			return nil, err
		}
		if ep < 0 || ep >= len(s.Episodes) {
			return nil, errBadRequest("没有这一集")
		}
		bvid, cid = s.Episodes[ep].BVID, s.Episodes[ep].CID
	default:
		d, err := b.detail(ctx, t.bvid)
		if err != nil {
			return nil, err
		}
		if ep < 0 || ep >= len(d.Pages) {
			return nil, errBadRequest("没有这一P")
		}
		bvid, cid = d.BVID, d.Pages[ep].CID
	}
	if bvid == "" {
		return nil, nil
	}
	key := bvid + ":" + strconv.FormatInt(cid, 10)
	if p, ok := b.shots.get(key); ok {
		return p, nil
	}
	f, err := b.service().VideoShot(ctx, bvid, cid)
	if err != nil {
		return nil, err
	}
	p := seekPreviewOf(f, func(u string) string { return b.e.ImageURL(ModeBili, u) })
	b.shots.put(key, p)
	return p, nil
}

func (b *biliMode) rememberRef(ref, aid, cid int64) {
	b.mu.Lock()
	b.refs[ref] = biliRef{aid: aid, cid: cid}
	b.mu.Unlock()
}

func (b *biliMode) playPGC(ctx context.Context, scope *PlayScope, t biliTarget, req PlayRequest) (PlaySession, error) {
	svc := b.service()
	s, err := b.season(ctx, t)
	if err != nil {
		return PlaySession{}, err
	}
	if len(s.Episodes) == 0 {
		return PlaySession{}, ErrUpstream(errors.New("这部番剧还没有可播放的剧集"))
	}
	idx := min(max(req.EpisodeIndex, 0), len(s.Episodes)-1)
	want := t.ep
	if strings.HasPrefix(req.EpisodeID, "ep") {
		want, _ = strconv.ParseInt(req.EpisodeID[2:], 10, 64)
	}
	if want > 0 && req.EpisodeIndex == 0 {
		for i, ep := range s.Episodes {
			if ep.EPID == want {
				idx = i
			}
		}
	}
	ep := s.Episodes[idx]
	pb, err := svc.PGCPlayURL(ctx, ep.EPID, ep.CID, adaptAtoi(req.Quality))
	if err != nil {
		return PlaySession{}, err
	}
	pb = pb.WithAudio(adaptAtoi(req.AudioQuality), b.e.settings.Get().BiliAudioQuality)
	out, err := b.openPlayback(ctx, scope, svc, pb)
	if err != nil {
		return PlaySession{}, err
	}
	eps := b.pgcEpisodes(s)
	out.ID, out.Title, out.Subtitle = biliSeasonKey(s.SeasonID), s.Title, eps[idx].Title
	out.Cover = b.e.ImageURL(ModeBili, bili.NormalizeImageURL(s.Cover))
	if out.DurationSec == 0 {
		out.DurationSec = int(ep.Duration.Seconds())
	}
	out.Episodes, out.CurrentEpisodeIndex = eps, idx
	out.Routes = []RouteRef{{ID: biliRouteParts, Name: "正片", Active: true}}
	out.Danmaku = DanmakuInfo{Supported: true, Mode: "vod", Endpoint: biliDanmakuEndpoint(out.ID, idx)}
	if ep.BVID != "" {
		out.SeekPreviewEndpoint = b.seekPreviewEndpoint(out.ID, idx)
	}
	return out, nil
}

// openPlayback registers pb's stream on scope the way the desktop opens it:
// each DASH candidate in turn (bridged to HLS), then the single-file durl,
// then the plain URL and its backups.
func (b *biliMode) openPlayback(ctx context.Context, scope *PlayScope, svc bili.Service, pb bili.Playback) (PlaySession, error) {
	s := PlaySession{AspectRatio: 16.0 / 9, DurationSec: int(pb.Duration.Seconds())}
	s.setVolumeGain(pb.Loudness)
	active := pb.Quality
	var (
		streamURL string
		lastErr   error
	)
	if pb.DASH != nil {
		cands := append([]*bili.DASHStream{pb.DASH}, pb.FallbackDASH...)
		for i, cand := range cands {
			src := biliMediaDASH(cand)
			if src == nil {
				continue
			}
			src.Duration = pb.Duration
			actx, cancel := ctx, context.CancelFunc(func() {})
			if i < len(cands)-1 || pb.DurlURL != "" {
				actx, cancel = context.WithTimeout(ctx, biliAttemptTimeout)
			}
			u, err := scope.Stream(actx, cand.Video.URLs[0], media.StreamOptions{Headers: pb.MediaHeaders, Client: svc.MediaClient(), DASH: src}, true)
			cancel()
			if err == nil {
				streamURL, s.StreamType, active = u, "hls", cand.Video.ID
				if streamURL != "" {
					for _, aq := range pb.AcceptAudioQualities {
						s.AudioQualities = append(s.AudioQualities, Quality{ID: strconv.Itoa(aq.QN), Label: aq.Label, Active: aq.QN == pb.AudioQuality})
					}
				}
				break
			}
			lastErr = err
		}
	}
	if streamURL == "" {
		primary, backups := pb.URL, pb.BackupURLs
		if pb.DASH != nil {
			primary, backups = pb.DurlURL, pb.DurlBackupURLs
		}
		if urls := bili.OrderMediaURLs(primary, backups); len(urls) > 0 {
			u, err := scope.Stream(ctx, urls[0], media.StreamOptions{Headers: pb.MediaHeaders, Client: svc.MediaClient()}, true)
			if err != nil {
				return PlaySession{}, err
			}
			streamURL, s.StreamType = u, adaptStreamType(urls[0])
		}
	}
	if streamURL == "" {
		if lastErr == nil {
			lastErr = errors.New("未获取到可播放的视频地址")
		}
		return PlaySession{}, ErrUpstream(lastErr)
	}
	s.StreamURL = streamURL
	for _, q := range pb.AcceptQualities {
		label := q.Label
		if label == "" {
			label = bili.QualityLabel(q.QN)
		}
		if q.NeedVIP {
			label += " 大会员"
		}
		s.Qualities = append(s.Qualities, Quality{ID: strconv.Itoa(q.QN), Label: label, Active: q.QN == active})
	}
	return s, nil
}

func biliMediaDASH(ds *bili.DASHStream) *media.DASHSource {
	if ds == nil || len(ds.Video.URLs) == 0 {
		return nil
	}
	src := &media.DASHSource{Video: media.DASHTrack{
		URLs: append([]string(nil), ds.Video.URLs...), InitRange: ds.Video.InitRange, IndexRange: ds.Video.IndexRange,
		Bandwidth: ds.Video.Bandwidth, Codecs: ds.Video.Codecs, Width: ds.Video.Width, Height: ds.Video.Height, FrameRate: ds.Video.FrameRate,
	}}
	if a := ds.Audio; a != nil && len(a.URLs) > 0 {
		src.Audio = &media.DASHTrack{URLs: append([]string(nil), a.URLs...), InitRange: a.InitRange, IndexRange: a.IndexRange, Bandwidth: a.Bandwidth, Codecs: a.Codecs}
	}
	return src
}

// subtitles registers each AI/CC track, and a 中英双语 one when both are
// there.
func (b *biliMode) subtitles(scope *PlayScope, svc bili.Service, tracks []bili.SubtitleTrack) []Subtitle {
	var out []Subtitle
	var zh, en *bili.SubtitleTrack
	for i := range tracks {
		tr := tracks[i]
		if tr.URL == "" {
			continue
		}
		lang := strings.ToLower(strings.TrimPrefix(tr.Lang, "ai-"))
		switch {
		case zh == nil && strings.HasPrefix(lang, "zh"):
			zh = &tracks[i]
		case en == nil && strings.HasPrefix(lang, "en"):
			en = &tracks[i]
		}
		u := tr.URL
		out = append(out, Subtitle{
			ID: adaptID(tr.ID), Label: adaptFirst(tr.Label, tr.Lang), Lang: tr.Lang, Format: "vtt",
			URL: scope.Subtitle("vtt", func(ctx context.Context) (string, error) {
				cues, err := svc.FetchSubtitle(ctx, u)
				if err != nil {
					return "", err
				}
				return biliVTT(cues), nil
			}),
		})
	}
	if zh != nil && en != nil {
		zu, eu := zh.URL, en.URL
		out = append([]Subtitle{{
			ID: "zh-en", Label: "中英双语", Lang: "zh-Hans", Format: "vtt", Bilingual: true,
			URL: scope.Subtitle("vtt", func(ctx context.Context) (string, error) {
				zc, err := svc.FetchSubtitle(ctx, zu)
				if err != nil {
					return "", err
				}
				ec, err := svc.FetchSubtitle(ctx, eu)
				if err != nil {
					return "", err
				}
				return biliVTT(biliMergeCues(zc, ec)), nil
			}),
		}}, out...)
	}
	return out
}

// biliMergeCues puts under each primary cue the secondary text that
// overlaps it most.
func biliMergeCues(primary, secondary []bili.SubtitleCue) []bili.SubtitleCue {
	out := make([]bili.SubtitleCue, 0, len(primary))
	for _, p := range primary {
		var best string
		var bestOverlap time.Duration
		for _, s := range secondary {
			if ov := min(p.To, s.To) - max(p.From, s.From); ov > bestOverlap {
				best, bestOverlap = s.Text, ov
			}
		}
		if best != "" {
			p.Text += "\n" + best
		}
		out = append(out, p)
	}
	return out
}

func biliVTT(cues []bili.SubtitleCue) string {
	var sb strings.Builder
	sb.WriteString("WEBVTT\n\n")
	for _, c := range cues {
		fmt.Fprintf(&sb, "%s --> %s\n%s\n\n", adaptVTTTime(c.From), adaptVTTTime(c.To), strings.TrimSpace(c.Text))
	}
	return sb.String()
}

// openBiliLiveStream tries the same-quality lines in playback order. Share one
// startup budget across CDNs and leave time for another format if one stalls.
func openBiliLiveStream(ctx context.Context, scope *PlayScope, urls []string, opts media.StreamOptions) (string, int, error) {
	if len(urls) == 0 {
		return "", 0, errors.New("未获取到直播流地址")
	}
	if len(urls) > 1 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, biliAttemptTimeout)
		defer cancel()
	}
	last := len(urls) - 1
	for i, raw := range urls[:last] {
		attempt, stop := context.WithTimeout(ctx, 4*time.Second)
		u, err := scope.Stream(attempt, raw, opts, false)
		stop()
		if err == nil {
			return u, i, nil
		}
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
	}
	u, err := scope.Stream(ctx, urls[last], opts, false)
	return u, last, err
}

func (b *biliMode) playLive(ctx context.Context, scope *PlayScope, room int64, req PlayRequest) (PlaySession, error) {
	svc := b.service()
	pb, err := svc.LivePlayURL(ctx, room, adaptAtoi(req.Quality))
	if err != nil {
		return PlaySession{}, err
	}
	if pb.LiveStatus != 1 && len(pb.URLs) == 0 {
		return PlaySession{}, ErrUnsupported("主播还没有开播")
	}
	u, _, err := openBiliLiveStream(ctx, scope, pb.URLs, media.StreamOptions{Headers: pb.MediaHeaders, Client: svc.MediaClient()})
	if err != nil {
		return PlaySession{}, err
	}
	s := PlaySession{
		ID: biliLiveKey(room), Title: pb.Title, Author: pb.UName, Subtitle: pb.AreaName,
		Cover: b.e.ImageURL(ModeBili, pb.Face), IsLive: true, AspectRatio: 16.0 / 9,
		StreamURL: u, StreamType: adaptStreamType(u),
		Routes: []RouteRef{{ID: biliRouteParts, Name: "直播", Active: true}},
		Danmaku: DanmakuInfo{Supported: true, Mode: "live",
			WSEndpoint: "/api/v1/danmaku/ws?" + url.Values{"source": {string(ModeBili)}, "roomId": {strconv.FormatInt(room, 10)}}.Encode()},
		Actions: PlayActions{LikeCount: pb.Online},
	}
	for _, q := range pb.AcceptQualities {
		s.Qualities = append(s.Qualities, Quality{ID: strconv.Itoa(q.QN), Label: q.Label, Active: q.QN == pb.Quality})
	}
	return s, nil
}

func (b *biliMode) LiveDanmaku(ctx context.Context, roomID string, connected func(), send func(DanmakuItem)) error {
	room, _ := strconv.ParseInt(roomID, 10, 64)
	if room <= 0 {
		return errBadRequest("缺少 roomId")
	}
	stop, err := b.service().LiveConnect(ctx, room, func(ev bili.LiveEvent) {
		if (ev.Kind == bili.LiveEventDanmaku || ev.Kind == bili.LiveEventSuperChat) && ev.Text != "" {
			send(DanmakuItem{Text: ev.Text, Color: adaptColor(ev.Color), Mode: 1, Size: 25})
		}
	})
	if err != nil {
		return err
	}
	connected()
	<-ctx.Done()
	stop()
	return nil
}

// adaptDanmakuSeg is the span of one danmaku segment (the seg parameter,
// from 0), as B站 slices its own.
const adaptDanmakuSeg = 6 * time.Minute

func (b *biliMode) Danmaku(ctx context.Context, id string, ep, seg int) ([]DanmakuItem, error) {
	t, err := parseBiliID(id)
	if err != nil {
		return nil, err
	}
	var (
		cid int64
		dur time.Duration
	)
	switch {
	case t.room > 0:
		return nil, ErrUnsupported("直播弹幕走 WebSocket")
	case t.season > 0 || t.ep > 0:
		s, err := b.season(ctx, t)
		if err != nil {
			return nil, err
		}
		if ep < 0 || ep >= len(s.Episodes) {
			return nil, errBadRequest("没有这一集")
		}
		cid, dur = s.Episodes[ep].CID, s.Episodes[ep].Duration
	default:
		d, err := b.detail(ctx, t.bvid)
		if err != nil {
			return nil, err
		}
		if ep < 0 || ep >= len(d.Pages) {
			return nil, errBadRequest("没有这一P")
		}
		cid, dur = d.Pages[ep].CID, d.Pages[ep].Duration
	}
	if seg < 0 || seg > int((1<<63-1)/adaptDanmakuSeg)-1 {
		return nil, nil
	}
	from, to := time.Duration(seg)*adaptDanmakuSeg, time.Duration(seg+1)*adaptDanmakuSeg
	if (dur <= 0 && seg > 0) || (dur > 0 && from >= dur) {
		return nil, nil
	}
	key := strconv.FormatInt(cid, 10) + ":" + strconv.Itoa(seg)
	items, ok := b.danmaku.get(key)
	if !ok {
		items, err = b.service().DanmakuSegment(ctx, cid, seg+1)
		if err != nil {
			return nil, err
		}
		b.danmaku.put(key, items)
	}
	out := make([]DanmakuItem, 0, len(items))
	for _, d := range items {
		if d.At < from || d.At >= to || d.Text == "" {
			continue
		}
		mode := d.Mode
		if mode != 4 && mode != 5 {
			mode = 1
		}
		out = append(out, DanmakuItem{TimeSec: d.At.Seconds(), Text: d.Text, Color: adaptColor(d.Color), Mode: mode, Size: 25})
	}
	return out, nil
}

func (b *biliMode) Interact(ctx context.Context, in Interaction) (PlayActions, error) {
	svc := b.service()
	if !svc.LoggedIn() {
		return PlayActions{}, ErrNeedLogin("登录哔哩哔哩后才能" + biliActionName(in.Action))
	}
	var t biliTarget
	if in.ID != "" { // a creator page follows with only the author's mid
		var err error
		if t, err = parseBiliID(in.ID); err != nil {
			return PlayActions{}, err
		}
	}
	if t.bvid == "" {
		if in.Action == "follow" && in.AuthorID != "" {
			mid, _ := strconv.ParseInt(in.AuthorID, 10, 64)
			if err := svc.FollowAuthor(ctx, mid, in.On); err != nil {
				return PlayActions{}, err
			}
			return PlayActions{CanFollow: true, Followed: in.On}, nil
		}
		return PlayActions{}, ErrUnsupported("这里不支持" + biliActionName(in.Action))
	}
	d, err := b.detail(ctx, t.bvid)
	if err != nil {
		return PlayActions{}, err
	}
	mid := d.Owner.MID
	if in.AuthorID != "" {
		mid, _ = strconv.ParseInt(in.AuthorID, 10, 64)
	}
	switch in.Action {
	case "like":
		err = svc.LikeVideo(ctx, t.bvid, in.On)
	case "coin":
		err = svc.CoinVideo(ctx, t.bvid, 1, false)
	case "triple":
		_, err = svc.TripleVideo(ctx, t.bvid)
	case "collect":
		err = b.collect(ctx, svc, d.AID, in.On)
	case "follow":
		err = svc.FollowAuthor(ctx, mid, in.On)
	default:
		return PlayActions{}, errBadRequest("未知操作：" + in.Action)
	}
	if err != nil {
		return PlayActions{}, err
	}
	out := PlayActions{
		CanLike: true, CanCollect: true, CanFollow: mid > 0,
		LikeCount: d.Stat.Like, CoinCount: d.Stat.Coin, FavoriteCount: d.Stat.Favorite, ShareCount: d.Stat.Share,
		CommentCount: d.Stat.Reply,
	}
	if rel, err := svc.VideoRelation(ctx, t.bvid); err == nil {
		out.Liked, out.Collected, out.Coined = rel.Liked, rel.Favorited, rel.Coins > 0
	}
	if mid > 0 {
		out.Followed, _ = svc.AuthorRelation(ctx, mid)
	}
	return out, nil
}

// collect adds aid to the default (first) folder, or takes it out of every
// folder holding it.
func (b *biliMode) collect(ctx context.Context, svc bili.Service, aid int64, on bool) error {
	fs, err := svc.FavFolders(ctx, aid)
	if err != nil {
		return err
	}
	var add, del []int64
	for _, f := range fs {
		if !on && f.Contains {
			del = append(del, f.ID)
		}
	}
	if on && len(fs) > 0 {
		add = []int64{fs[0].ID}
	}
	if len(add) == 0 && len(del) == 0 {
		return nil
	}
	return svc.FavoriteVideo(ctx, aid, add, del)
}

func biliActionName(a string) string {
	switch a {
	case "like":
		return "点赞"
	case "coin":
		return "投币"
	case "triple":
		return "三连"
	case "collect":
		return "收藏"
	case "follow":
		return "关注"
	}
	return a
}

// biliReportEvery is how often a part's progress goes to B站, as on the
// desktop.
const biliReportEvery = 15 * time.Second

func (b *biliMode) Report(ctx context.Context, r ProgressReport) error {
	svc := b.service()
	if !svc.LoggedIn() || r.PositionSec <= 0 {
		return nil
	}
	b.mu.Lock()
	ref, ok := b.refs[r.Ref]
	b.mu.Unlock()
	if !ok {
		t, err := parseBiliID(r.ID)
		if err != nil {
			return err
		}
		if t.bvid != "" {
			d, err := b.detail(ctx, t.bvid)
			if err != nil {
				return err
			}
			if r.EpisodeIndex >= 0 && r.EpisodeIndex < len(d.Pages) {
				ref = biliRef{aid: d.AID, cid: d.Pages[r.EpisodeIndex].CID}
			}
		} else if t.season > 0 {
			s, err := b.season(ctx, t)
			if err != nil {
				return err
			}
			if r.EpisodeIndex >= 0 && r.EpisodeIndex < len(s.Episodes) {
				ref = pgcRef(s, s.Episodes[r.EpisodeIndex])
			}
		}
	}
	if ref.aid <= 0 || ref.cid <= 0 {
		return nil
	}
	now := time.Now()
	b.mu.Lock()
	last := b.lastReport[ref.cid]
	if !r.Finished && now.Sub(last) < biliReportEvery {
		b.mu.Unlock()
		return nil
	}
	b.lastReport[ref.cid] = now
	b.mu.Unlock()
	return svc.ReportProgress(ctx, bili.WatchProgress{
		AID: ref.aid, CID: ref.cid, SeasonID: ref.season, EPID: ref.ep, Kind: ref.seasonKind,
		Progress: time.Duration(r.PositionSec) * time.Second,
		Duration: time.Duration(r.DurationSec) * time.Second,
	})
}

func (b *biliMode) Image(ctx context.Context, raw string) ([]byte, string, bool, error) {
	data, err := b.service().FetchImage(ctx, raw)
	if err != nil {
		return nil, "", false, err
	}
	return data, http.DetectContentType(data), true, nil
}

func (b *biliMode) Auth(context.Context) AuthState {
	svc := b.service()
	return AuthState{SignedIn: svc.LoggedIn(), Account: svc.CurrentAccount().Name, CanQR: true, CanImport: true}
}

func (b *biliMode) QRStart(ctx context.Context) (QRStart, error) {
	qr, err := b.service().QRGenerate(ctx)
	if err != nil {
		return QRStart{}, err
	}
	return QRStart{SessionID: qr.Key, QRURL: qr.URL, ExpiresInSec: 180, Hint: "打开哔哩哔哩 App 扫码登录"}, nil
}

func (b *biliMode) QRPoll(ctx context.Context, id string) (QRPoll, error) {
	if id == "" {
		return QRPoll{}, errBadRequest("缺少 sessionId")
	}
	r, err := b.service().QRPoll(ctx, id)
	if err != nil {
		return QRPoll{}, err
	}
	switch r.Status {
	case bili.QRScanned:
		return QRPoll{Status: QRScanned, Message: adaptFirst(r.Message, "已扫码，请在手机上确认")}, nil
	case bili.QRExpired:
		return QRPoll{Status: QRExpired, Message: adaptFirst(r.Message, "二维码已过期")}, nil
	case bili.QRSuccess:
		b.details.clear()
		b.collections.clear()
		return QRPoll{Status: QRConfirmed, Account: r.Account.Name}, nil
	}
	return QRPoll{Status: QRWaiting, Message: r.Message}, nil
}

func (b *biliMode) Logout(ctx context.Context) error {
	b.details.clear()
	b.collections.clear()
	return b.service().Logout(ctx)
}

// ImportAuth takes a bilibili-session.json, a JSON map of cookies, or a
// Cookie header in a JSON string, writes the session file the client reads,
// and rebuilds the client over it.
func (b *biliMode) ImportAuth(ctx context.Context, raw []byte) (AuthState, error) {
	s, err := parseBiliSession(raw)
	if err != nil {
		return AuthState{}, err
	}
	if b.cfg.ProfileDir == "" {
		return AuthState{}, errBadRequest("没有可写的配置目录")
	}
	data, _ := json.MarshalIndent(s, "", "  ")
	if err := writeFileAtomic(filepath.Join(b.cfg.ProfileDir, "bilibili-session.json"), data); err != nil {
		return AuthState{}, err
	}
	svc := newBiliService(b.cfg)
	if _, ok, err := svc.NavAccount(ctx); err != nil || !ok {
		_ = os.Remove(filepath.Join(b.cfg.ProfileDir, "bilibili-session.json"))
		b.mu.Lock()
		b.svc = newBiliService(b.cfg)
		b.mu.Unlock()
		if err == nil {
			err = errors.New("Cookie 已失效")
		}
		return AuthState{}, ErrNeedLogin("导入的哔哩哔哩登录无效：" + err.Error())
	}
	b.mu.Lock()
	b.svc = svc
	b.mu.Unlock()
	b.details.clear()
	b.collections.clear()
	return b.Auth(ctx), nil
}

func parseBiliSession(raw []byte) (bili.Session, error) {
	var s bili.Session
	if json.Unmarshal(raw, &s) == nil && s.SESSDATA != "" {
		return s, biliSessionOK(s)
	}
	cookies := map[string]string{}
	var header string
	if json.Unmarshal(raw, &header) != nil {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return s, errBadRequest("登录数据不是 JSON")
		}
		if c, ok := m["cookie"].(string); ok {
			header = c
		}
		for k, v := range m {
			if str, ok := v.(string); ok {
				cookies[k] = str
			}
		}
	}
	for _, part := range strings.Split(header, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok {
			cookies[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	s = bili.Session{
		SESSDATA: cookies["SESSDATA"], BiliJCT: cookies["bili_jct"],
		DedeUserID: cookies["DedeUserID"], DedeUserIDMd5: cookies["DedeUserID__ckMd5"],
		RefreshToken: cookies["refresh_token"],
	}
	return s, biliSessionOK(s)
}

func biliSessionOK(s bili.Session) error {
	if s.SESSDATA == "" || s.BiliJCT == "" {
		return errBadRequest("缺少 SESSDATA 或 bili_jct")
	}
	return nil
}

func (b *biliMode) Recent(ctx context.Context) ([]hub.Item, error) {
	svc := b.service()
	if !svc.LoggedIn() {
		return nil, nil
	}
	page, err := svc.History(ctx, bili.HistoryCursor{})
	if err != nil {
		return nil, err
	}
	out := make([]hub.Item, 0, len(page.Items))
	for _, it := range page.Items {
		pos := it.Progress
		if pos < 0 {
			pos = it.Video.Duration
		}
		item := hub.Item{
			Source: hub.Bili, ID: it.Video.BVID, Title: it.Video.Title, Author: it.Video.Owner.Name,
			UID: adaptID(it.Video.Owner.MID), Cover: it.Video.Cover, Duration: it.Video.Duration,
			Progress: pos, WatchedAt: it.ViewAt,
		}
		if it.Business == "pgc" {
			if it.SeasonID <= 0 {
				continue
			}
			item.ID, item.Ref, item.Author, item.UID = biliSeasonKey(it.SeasonID), it.EPID, "", ""
		}
		if item.ID != "" {
			out = append(out, item)
		}
	}
	return out, nil
}

func (b *biliMode) Trim() {
	b.details.clear()
	b.collections.clear()
	b.seasons.clear()
	b.danmaku.clear()
	b.shots.clear()
}

// --- helpers the three adapters share ---

// adaptCache is a small LRU of what a mode fetched, for a few minutes.
type adaptCache[V any] struct {
	mu    sync.Mutex
	max   int
	order []string
	m     map[string]adaptEntry[V]
}

type adaptEntry[V any] struct {
	v  V
	at time.Time
}

const adaptCacheTTL = 5 * time.Minute

func newAdaptCache[V any](n int) *adaptCache[V] {
	return &adaptCache[V]{max: n, m: map[string]adaptEntry[V]{}}
}

func (c *adaptCache[V]) get(k string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || time.Since(e.at) > adaptCacheTTL {
		var zero V
		return zero, false
	}
	return e.v, true
}

func (c *adaptCache[V]) put(k string, v V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[k]; !ok {
		c.order = append(c.order, k)
	}
	c.m[k] = adaptEntry[V]{v: v, at: time.Now()}
	for len(c.order) > c.max {
		delete(c.m, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *adaptCache[V]) clear() {
	c.mu.Lock()
	c.order, c.m = nil, map[string]adaptEntry[V]{}
	c.mu.Unlock()
}

func adaptAtoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func adaptID(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

func adaptFirst(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func adaptCards(cs []MediaCard) []MediaCard {
	if cs == nil {
		return []MediaCard{}
	}
	return cs
}

func adaptColor(c uint32) string {
	if c == 0 {
		c = 0xFFFFFF
	}
	return fmt.Sprintf("#%06X", c&0xFFFFFF)
}

func adaptCount(n int64) string {
	switch {
	case n >= 100_000_000:
		return strconv.FormatFloat(float64(n)/100_000_000, 'f', 1, 64) + "亿"
	case n >= 10_000:
		return strconv.FormatFloat(float64(n)/10_000, 'f', 1, 64) + "万"
	}
	return strconv.FormatInt(n, 10)
}

func adaptTimeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

func adaptVTTTime(d time.Duration) string {
	ms := d.Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3_600_000, ms/60_000%60, ms/1000%60, ms%1000)
}

// adaptStreamType is how the player opens a stream URL: HLS for a
// playlist, else one progressive file.
func adaptStreamType(u string) string {
	if p, err := url.Parse(u); err == nil && strings.HasSuffix(strings.ToLower(p.Path), ".m3u8") {
		return "hls"
	}
	return "progressive"
}
