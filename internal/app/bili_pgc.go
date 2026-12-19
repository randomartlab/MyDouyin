package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hub"
)

type biliPGCList struct {
	query             bili.PGCIndexQuery // filters used to load this category, excluding the cursor
	conditions        []bili.PGCFilterGroup
	conditionsPending bool
	items             []bili.PGCSeason
	seen              map[int64]bool
	page              int
	hasMore           bool
	loaded            bool
	loading           bool
	err               string
	gen               int
	list              ui.ListState
}

func newBiliPGCList() *biliPGCList {
	return &biliPGCList{seen: map[int64]bool{}, page: 1, hasMore: true}
}

func (l *biliPGCList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[int64]bool{}
	l.page = 1
	l.hasMore = true
	l.loaded = false
	l.loading = false
	l.err = ""
	l.list = ui.ListState{}
}

func (l *biliPGCList) appendUnique(items []bili.PGCSeason) {
	if l.seen == nil {
		l.seen = map[int64]bool{}
	}
	for _, s := range items {
		if s.SeasonID > 0 {
			if l.seen[s.SeasonID] {
				continue
			}
			l.seen[s.SeasonID] = true
		}
		l.items = append(l.items, s)
	}
}

func (b *biliApp) pgcList(seasonType int) *biliPGCList {
	if b.pgcLists == nil {
		b.pgcLists = map[int]*biliPGCList{}
	}
	l := b.pgcLists[seasonType]
	if l == nil {
		l = newBiliPGCList()
		b.pgcLists[seasonType] = l
	}
	return l
}

func (a *app) biliSelectPGCType(seasonType int) {
	b := a.ensureBili()
	if b == nil {
		return
	}
	b.pgcType = seasonType
	if seasonType != biliPGCMine {
		l := b.pgcList(seasonType)
		a.biliPGCConditions(b, seasonType, l)
		if !l.conditionsPending {
			a.validatePGCFilters(l.conditions)
		}
		if l.query != a.pgcQuery {
			a.biliLoadPGCIndex(seasonType, true)
			return
		}
	}
	if l := b.pgcActiveList(); !l.loaded && !l.loading {
		a.biliLoadPGCActive(false)
	}
}

// biliPGCMine is pgcType for 我的追番, the PGC page's tab of the seasons the
// viewer follows on B站 (#301).
const biliPGCMine = -1

func (b *biliApp) pgcFollowsOf(list int) *biliPGCList {
	if b.pgcFollows == nil {
		b.pgcFollows = map[int]*biliPGCList{}
	}
	l := b.pgcFollows[list]
	if l == nil {
		l = newBiliPGCList()
		b.pgcFollows[list] = l
	}
	return l
}

// pgcActiveList is the list the PGC page shows: a catalog's, or under
// 我的追番 the follow list picked.
func (b *biliApp) pgcActiveList() *biliPGCList {
	if b.pgcType == biliPGCMine {
		return b.pgcFollowsOf(b.pgcFollowList)
	}
	return b.pgcList(max(1, b.pgcType))
}

func (a *app) biliLoadPGCActive(reset bool) {
	if b := a.bili; b != nil && b.pgcType == biliPGCMine {
		a.biliLoadPGCFollows(b.pgcFollowList, reset)
		return
	}
	if b := a.bili; b != nil {
		a.biliLoadPGCIndex(max(1, b.pgcType), reset)
	}
}

// biliOpenPGCFollows opens 我的追番 from elsewhere, as 我的 does.
func (a *app) biliOpenPGCFollows() {
	b := a.ensureBili()
	if b == nil {
		return
	}
	b.pgcType = biliPGCMine
	a.biliSelectRoot(biliRootPGC)
}

// biliLoadPGCFollows loads the next page of the viewer's 追番 or 追剧, each
// season's 看到 from B站, or else from this machine's timeline.
func (a *app) biliLoadPGCFollows(list int, reset bool) {
	b := a.bili
	if b == nil || b.svc == nil || !b.signedIn {
		return
	}
	l := b.pgcFollowsOf(list)
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen, reqPage, svc := l.gen, max(1, l.page), b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, hasMore, err := svc.PGCFollows(ctx, list, reqPage)
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			for i := range items {
				if items[i].Progress == "" {
					items[i].Progress = a.pgcLocalProgress(items[i].SeasonID)
				}
			}
			l.loaded = true
			l.appendUnique(items)
			l.page = reqPage + 1
			l.hasMore = hasMore
		})
	}()
}

// pgcLocalProgress is where this machine last saw the season played, as
// B站's follow list words it; empty when it never did.
func (a *app) pgcLocalProgress(season int64) string {
	it, ok := a.hub.Get(hub.Bili, biliSeasonID(season))
	if !ok || it.Episode <= 0 || it.Progress <= 0 {
		return ""
	}
	return fmt.Sprintf("看到第%s话 %s", fmt.Sprint(it.Episode), biliClock(it.Progress))
}

// biliPGCFollowsBody is 我的追番: 追番 and 追剧 one tap apart, each a poster
// grid that opens a season where it was left.
func (a *app) biliPGCFollowsBody(c *ui.Context, b *biliApp, inset float32) {
	if !b.signedIn {
		a.biliLoginRequiredCard(c, "pgc-follows", "登录后查看我的追番", "扫码登录后，这里列出你在 B 站追的番剧和影视，点开接着上次看")
		return
	}
	ui.Row(c.Key("bili-pgc-follow-lists")).Padding(12, inset+barGutter, 0, inset).Gap(8).AlignItems(ui.Center).Children(func() {
		for _, k := range []struct {
			list int
			name string
		}{{bili.PGCFollowAnime, "追番"}, {bili.PGCFollowShows, "追剧"}} {
			on := b.pgcFollowList == k.list
			btn := ui.ButtonBase(c.Key(fmt.Sprintf("bpgcf:%d", k.list))).Height(28).PaddingX(14).Radius(14).Center().
				FocusRing(false).AccessSelected(on).Label(tl(k.name))
			btn.Background(onOff(on, pal.accent.Alpha(0.14), onOff(btn.Hovered(), pal.pillHoverBg, pal.pillBg))).
				Border(1, onOff(on, pal.accent.Alpha(0.5), pal.pillBorder))
			btn.Children(func() {
				ui.Text(c, tl(k.name)).FontSize(12.5).FontWeight(onOff(on, 600, 500)).TextColor(onOff(on, pal.accent, pal.text)).SingleLine()
			})
			if btn.Clicked() && !on {
				a.biliSelectPGCFollowList(k.list)
			}
		}
	})
	list := b.pgcFollowList
	l := b.pgcFollowsOf(list)
	empty := onOff(list == bili.PGCFollowAnime, "还没有追番，在番剧播放页点「+ 追番」就会出现在这里", "还没有追剧，在影视播放页点「+ 追剧」就会出现在这里")
	a.biliPGCGrid(c, b, fmt.Sprintf("pgcf:%d", list), l, empty, func() {
		a.biliLoadPGCFollows(list, false)
	}, func() {
		a.biliLoadPGCFollows(list, len(l.items) == 0)
	})
}

func (a *app) biliSelectPGCFollowList(list int) {
	b := a.bili
	b.pgcFollowList = list
	if l := b.pgcFollowsOf(list); !l.loaded && !l.loading {
		a.biliLoadPGCFollows(list, false)
	}
}

// pgcFollowLabel is the season page's 追番 button, 追剧 for a film or a show.
func pgcFollowLabel(kind int, following bool) string {
	if bili.PGCFollowListOf(kind) == bili.PGCFollowAnime {
		return onOff(following, "已追番", "+ 追番")
	}
	return onOff(following, "已追剧", "+ 追剧")
}

// biliPGCFollowButton follows the season playing, once B站 has said whether
// it already is.
func (a *app) biliPGCFollowButton(c *ui.Context, bp *biliPlayer) {
	if bp == nil || bp.pgc == nil || bp.pgc.SeasonID <= 0 || !bp.pgcStatusIn {
		return
	}
	if followPill(c, "bili-pgc-follow", pgcFollowLabel(bp.pgc.Kind, bp.pgcStatus.Follow), bp.pgcStatus.Follow, bp.pgcFollowBusy) {
		a.biliToggleFollowPGC(bp)
	}
}

// biliToggleFollowPGC follows or unfollows the season playing at once, and
// takes it back if B站 says no. Done, 我的追番 loads afresh.
func (a *app) biliToggleFollowPGC(bp *biliPlayer) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.pgc == nil || bp.pgc.SeasonID <= 0 || bp.pgcFollowBusy {
		return
	}
	b := a.bili
	target := !bp.pgcStatus.Follow
	bp.pgcStatus.Follow, bp.pgcFollowBusy = target, true
	sid, svc := bp.pgc.SeasonID, b.svc
	anime := bili.PGCFollowListOf(bp.pgc.Kind) == bili.PGCFollowAnime
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.FollowPGC(ctx, sid, target)
		cancel()
		a.post(func() {
			if a.bili != b {
				return
			}
			if b.ownsPlayer(bp) {
				bp.pgcFollowBusy = false
				if err != nil {
					bp.pgcStatus.Follow = !target
				}
			}
			switch {
			case err != nil:
				a.biliNotify(bp, fmt.Sprintf(onOff(anime, "追番操作失败：%s", "追剧操作失败：%s"), err.Error()))
				return
			case target:
				a.biliNotify(bp, onOff(anime, "追番成功，可在「我的追番」找到", "追剧成功，可在「我的追番」找到"))
			default:
				a.biliNotify(bp, onOff(anime, "已取消追番", "已取消追剧"))
			}
			for _, l := range b.pgcFollows {
				l.reset()
			}
		})
	}()
}

func (a *app) biliLoadPGCIndex(seasonType int, reset bool) {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	if seasonType <= 0 {
		seasonType = 1
	}
	l := b.pgcList(seasonType)
	a.biliPGCConditions(b, seasonType, l)
	if reset || l.query != a.pgcQuery {
		l.reset()
		l.query = a.pgcQuery
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen, reqPage, svc := l.gen, max(1, l.page), b.svc
	query := l.query
	query.SeasonType, query.Page = seasonType, reqPage
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		var items []bili.PGCSeason
		var hasMore bool
		var err error
		if filters, ok := svc.(bili.PGCFilterService); ok {
			items, hasMore, err = filters.PGCIndexFiltered(ctx, query)
		} else {
			items, hasMore, err = svc.PGCIndex(ctx, seasonType, reqPage)
		}
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			l.appendUnique(items)
			l.page = reqPage + 1
			l.hasMore = hasMore
		})
	}()
}

// biliOpenPGC opens a Bangumi / Guochuang / Documentary / Movie season inside
// the unified 16:9 MyBili player with full episode list, DASH playback, danmaku,
// subtitles, and comments. A season named without an episode picks up where
// it was last left (#302); an episode named plays as asked.
func (a *app) biliOpenPGC(seasonID, epID int64, title, cover string) {
	a.biliOpenPGCAt(seasonID, epID, title, cover, 0)
}

func (a *app) biliNewPGCPlayer(owner *biliWindow, seasonID, epID int64, title, cover string, resume time.Duration) *biliPlayer {
	v := bili.Video{
		BVID:  fmt.Sprintf("ss%d", seasonID),
		Title: biliFirstNonEmpty(title, fmt.Sprintf("番剧 ss%d", seasonID)),
		Cover: cover,
	}
	return &biliPlayer{
		owner:         owner,
		video:         v,
		detail:        bili.VideoDetail{Video: v},
		drawerTab:     biliDrawerTabComments,
		autoTab:       true,
		activeSubIdx:  -1,
		resume:        max(0, resume),
		comments:      newBiliCommentFeed(0),
		pgcSeasonID:   seasonID,
		pgcWantEPID:   epID,
		pgcAuto:       epID <= 0 && resume <= 0,
		detailLoading: true,
	}
}

func (a *app) biliOpenPGCAt(seasonID, epID int64, title, cover string, resume time.Duration) {
	if seasonID <= 0 && epID <= 0 {
		return
	}
	if a.biliShouldOpenInWindow() {
		a.biliOpenPGCInWindow(nil, seasonID, epID, title, cover, resume)
		return
	}
	a.biliOpenPGCInMain(seasonID, epID, title, cover, resume)
}

func (a *app) biliOpenPGCInMain(seasonID, epID int64, title, cover string, resume time.Duration) {
	b := a.ensureBili()
	a.biliReleasePlayer()
	a.biliReleaseLive()

	bp := a.biliNewPGCPlayer(nil, seasonID, epID, title, cover, resume)
	p := &biliPage{
		kind:  biliPagePlayer,
		title: bp.video.Title,
		video: bp.video,
	}
	if top := b.top(); top != nil && top.kind == biliPagePlayer {
		b.stack[len(b.stack)-1] = p
	} else {
		b.stack = append(b.stack, p)
	}
	b.player = bp
	a.biliResetSpeedToDefault(nil)
	a.biliLoadPGCDetail(bp)
}

func (a *app) biliLoadPGCDetail(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil {
		return
	}
	bp.detailGen++
	bp.detailLoading = true
	bp.detailErr = ""
	bp.pgcStarted = false
	bp.pgcStatusIn = !b.signedIn // nothing to ask B站 for
	gen, sid, eid, svc := bp.detailGen, bp.pgcSeasonID, bp.pgcWantEPID, b.svc
	if b.signedIn && sid > 0 {
		a.biliLoadPGCStatus(bp, sid)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		season, err := svc.PGCSeasonDetail(ctx, sid, eid)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || bp.detailGen != gen {
				return
			}
			bp.detailLoading = false
			if err != nil {
				bp.detailErr = err.Error()
				return
			}
			bp.detailLoaded = true
			bp.pgc = &season
			bp.epGridInit = false
			bp.video.Title = biliFirstNonEmpty(season.Title, bp.video.Title)
			bp.video.Cover = biliFirstNonEmpty(season.Cover, bp.video.Cover)
			bp.video.Desc = season.Evaluate
			if bp.owner != nil {
				bp.owner.syncTitle()
			} else if top := b.top(); top != nil && top.kind == biliPagePlayer {
				top.title = bp.video.Title
			}
			if len(season.Episodes) == 0 {
				bp.errMsg = "该番剧暂无可播放正片"
				return
			}
			if !bp.pgcStatusIn && sid <= 0 && season.SeasonID > 0 {
				a.biliLoadPGCStatus(bp, season.SeasonID) // opened by an episode: its season is known now
			}
			a.biliStartPGC(bp)
		})
	}()
}

// biliPGCStatusTimeout bounds how long a season opened by itself waits for
// B站 to say where it was left before it plays from what this machine knows.
const biliPGCStatusTimeout = 4 * time.Second

// biliLoadPGCStatus asks B站 what it keeps of the viewer and the season:
// where they stopped, and whether they follow it.
func (a *app) biliLoadPGCStatus(bp *biliPlayer, sid int64) {
	b := a.bili
	gen, svc := bp.detailGen, b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliPGCStatusTimeout)
		st, err := svc.PGCUserStatus(ctx, sid)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || bp.detailGen != gen {
				return
			}
			bp.pgcStatusIn = true
			if err == nil {
				bp.pgcStatus = st
			}
			a.biliStartPGC(bp)
		})
	}()
}

// biliStartPGC plays the season's first episode once its detail is in: the
// one asked for, or, for a season opened by itself, once B站 has answered,
// where it was last left.
func (a *app) biliStartPGC(bp *biliPlayer) {
	if bp.pgcStarted || bp.pgc == nil || len(bp.pgc.Episodes) == 0 || (bp.pgcAuto && !bp.pgcStatusIn) {
		return
	}
	bp.pgcStarted = true
	idx, at := 0, bp.resume
	switch {
	case bp.pgcWantEPID > 0:
		for i, ep := range bp.pgc.Episodes {
			if ep.EPID == bp.pgcWantEPID {
				idx = i
				break
			}
		}
	case bp.pgcAuto:
		var local *hub.Item
		if it, ok := a.hub.Get(hub.Bili, biliSeasonID(bp.pgc.SeasonID)); ok {
			local = &it
		}
		var cloud *bili.PGCUserStatus
		if bp.pgcStatus.LastEPID > 0 {
			cloud = &bp.pgcStatus
		}
		if spot, ok := pgcResumeAt(bp.pgc.Episodes, local, cloud); ok {
			idx, at = spot.idx, spot.at
			bp.resumeHint = biliResumeHint{idx: idx, at: at, pending: true}
		}
	}
	a.biliPlayPGCEpisodeFor(bp, idx, at)
}

// pgcWatchedMargin is how near its end an episode counts as watched through,
// so that picking up never lands on its last seconds.
const pgcWatchedMargin = 5 * time.Second

// pgcSpot is an episode of a season and a place in it.
type pgcSpot struct {
	idx int
	at  time.Duration
}

// pgcResumeAt is where a season picks up, from the last place this machine
// (local, the hub's timeline) and B站 (cloud) saw it played. Neither says
// when for both, so the later episode stands, as a season is watched
// forward; within one episode the further place, as hub.Merge keeps it. An
// episode watched through (or within pgcWatchedMargin of its end) moves on
// to the start of the next, or, the last, to its own start. ok is false
// when there is nothing to pick up: the season starts from its beginning.
func pgcResumeAt(eps []bili.PGCEpisode, local *hub.Item, cloud *bili.PGCUserStatus) (pgcSpot, bool) {
	find := func(epid int64) int {
		for i, ep := range eps {
			if epid > 0 && ep.EPID == epid {
				return i
			}
		}
		return -1
	}
	best := pgcSpot{idx: -1}
	consider := func(s pgcSpot) {
		switch {
		case s.idx < 0:
		case s.idx > best.idx:
			best = s
		case s.idx == best.idx && best.at >= 0 && (s.at < 0 || s.at > best.at):
			best.at = s.at // negative, watched through, is furthest
		}
	}
	if local != nil {
		idx := find(local.Ref)
		if idx < 0 && local.Ref == 0 && local.Episode > 0 && local.Episode <= len(eps) {
			idx = local.Episode - 1
		}
		at := local.Progress
		if local.Duration > 0 && at >= local.Duration-pgcWatchedMargin {
			at = -1
		}
		consider(pgcSpot{idx, at})
	}
	if cloud != nil {
		consider(pgcSpot{find(cloud.LastEPID), cloud.LastTime})
	}
	if best.idx < 0 {
		return pgcSpot{}, false
	}
	if d := eps[best.idx].Duration; best.at < 0 || (d > 0 && best.at >= d-pgcWatchedMargin) {
		best.at = 0
		if best.idx+1 < len(eps) {
			best.idx++
		}
	}
	return best, best.idx > 0 || best.at > 0
}

// biliResumeHint is 已为您定位到上次播放, said over the stage for
// biliResumeHintFor once what picked up where it was left shows: an episode
// of a season (idx, #302), or a video's part (cid, #360). 从头播放 is beside it.
type biliResumeHint struct {
	idx     int
	cid     int64
	at      time.Duration
	pending bool // not shown yet: waits for the picture
	until   time.Time
}

const biliResumeHintFor = 6 * time.Second

// biliResumeHintOverlay says where playback picked up, at the stage's lower
// left, across from 空降助手's prompts.
func (a *app) biliResumeHintOverlay(c *ui.Context, bp *biliPlayer, controls bool) {
	h := &bp.resumeHint
	text := bp.resumeHintText()
	if text == "" || (!h.pending && h.until.IsZero()) || (bp.owner == nil && a.pipOn) {
		return
	}
	now := time.Now()
	if h.pending {
		if !videoPictureReady(bp.pl.vp) {
			return
		}
		h.pending, h.until = false, now.Add(biliResumeHintFor)
	}
	if !h.until.After(now) {
		*h = biliResumeHint{}
		return
	}
	c.After(h.until.Sub(now))
	ui.Row(c.Key("bili-pgc-resume")).Absolute().Left(16).Bottom(onOff(controls, rotationVODBottom+rotationButtonSize+10, 24)).
		Height(32).PaddingStart(12).Gap(4).Radius(8).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.7)).Children(func() {
		ui.Text(c, tl(text)).FontSize(12.5).TextColor(ui.RGBA(255, 255, 255, 0.85)).SingleLine()
		if biliStagePill(c, "bili-pgc-from-start", "从头播放", true) {
			a.biliResumeFromStart(bp)
		}
	})
}

// resumeHintText is the hint's words while what it is about plays, "" else.
func (bp *biliPlayer) resumeHintText() string {
	h := bp.resumeHint
	var where string
	switch {
	case bp.pgc != nil:
		if h.cid != 0 || h.idx != bp.pgcEpIdx || h.idx >= len(bp.pgc.Episodes) {
			return ""
		}
		ep := bp.pgc.Episodes[h.idx]
		where = biliFirstNonEmpty(pgcEpisodeNo(ep), strings.TrimSpace(ep.LongTitle), fmt.Sprintf("EP%d", ep.EPID))
	case h.cid > 0 && h.cid == bp.currentCID():
		if part, ok := bp.currentPart(); ok && len(bp.detail.Pages) > 1 {
			where = fmt.Sprintf("P%d", part.Index)
		}
	default:
		return ""
	}
	switch {
	case where != "" && h.at > 0:
		return fmt.Sprintf("已为您定位到上次播放 %s %s", where, biliClock(h.at))
	case where != "":
		return fmt.Sprintf("已为您定位到上次播放 %s", where)
	}
	return fmt.Sprintf("已为您定位到上次播放 %s", biliClock(h.at))
}

// biliResumeFromStart is 从头播放: what picked up, from its start.
func (a *app) biliResumeFromStart(bp *biliPlayer) {
	bp.resumeHint = biliResumeHint{}
	if bp.pl.vp != nil || bp.pgc == nil {
		a.biliSeek(bp, 0)
		return
	}
	a.biliPlayPGCEpisodeFor(bp, bp.pgcEpIdx, 0)
}

func (a *app) biliPlayPGCEpisode(idx int) {
	a.biliPlayPGCEpisodeAt(idx, 0)
}

func (a *app) biliPlayPGCEpisodeAt(idx int, resume time.Duration) {
	if a.bili == nil {
		return
	}
	a.biliPlayPGCEpisodeFor(a.bili.player, idx, resume)
}

func (a *app) biliPlayPGCEpisodeFor(bp *biliPlayer, idx int, resume time.Duration) {
	if a.bili == nil || bp == nil || bp.pgc == nil {
		return
	}
	eps := bp.pgc.Episodes
	if idx < 0 || idx >= len(eps) {
		return
	}
	if bp.pl.vp != nil { // before the first episode plays there is no place to keep
		a.biliReportProgress(bp, bp.currentPos(), true)
	}
	if idx != bp.resumeHint.idx {
		bp.resumeHint = biliResumeHint{}
	}
	bp.releasePlayer()
	bp.pgcEpIdx = idx
	if idx > 0 {
		gridMode := bp.epGridMode
		if !bp.epGridInit {
			gridMode = len(eps) > 12
		}
		row := idx
		if gridMode {
			row = idx / 5
		}
		bp.partsList.ScrollTo(row, ui.Center)
	}
	ep := eps[idx]
	bp.video.AID = ep.AID
	bp.video.CID = ep.CID
	if ep.BVID != "" {
		bp.video.BVID = ep.BVID
	}
	if ep.Duration > 0 {
		bp.video.Duration = ep.Duration
	}
	if bp.owner != nil {
		bp.owner.syncTitle()
	}
	bp.pb = bili.Playback{}
	bp.errMsg = ""
	bp.finished = false
	bp.paused = false
	bp.dragging = false
	bp.resume = max(0, resume)
	bp.lastAt = 0
	bp.lastReportSec = 0
	bp.danmaku = nil
	bp.dm = dmField{}
	bp.dmLoaded = false
	bp.dmLoading = false
	bp.dmGen++
	bp.dmList = ui.ListState{}
	bp.infoLoaded = false
	bp.infoLoading = false
	bp.infoGen++
	bp.subtitles = nil
	bp.needLoginSubtitle = false
	bp.activeSubIdx = -1
	bp.subCues = nil
	bp.subGen++
	bp.chapters = nil
	bp.rel = bili.VideoRelation{}
	bp.relLoaded = false
	a.biliResetSpeedToDefault(bp)
	bp.relGen++
	bp.related = nil
	bp.relatedLoaded = false
	bp.relatedLoading = false
	bp.relatedGen++
	bp.cmReplyRoot = 0
	bp.cmReplyParent = 0
	bp.cmReplyToName = ""

	a.biliLoadStream(bp, ep.CID, bp.resume)
	a.biliLoadDanmaku(bp, ep.CID, ep.Duration)
	if strings.HasPrefix(ep.BVID, "BV") {
		a.biliLoadPlayerInfo(bp, ep.CID)
		a.biliLoadRelations(bp)
	}
	if ep.AID > 0 {
		bp.comments = newBiliCommentFeed(ep.AID)
		a.biliLoadComments(bp.comments, false)
	}
}

func (a *app) biliPGCConditions(b *biliApp, st int, l *biliPGCList) {
	if l.conditions != nil {
		return
	}
	l.conditions = bili.DefaultPGCConditions(st)
	svc, ok := b.svc.(bili.PGCFilterService)
	if !ok {
		return
	}
	l.conditionsPending = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		defer cancel()
		groups, err := svc.PGCConditions(ctx, st)
		a.post(func() {
			if a.bili != b || b.pgcLists[st] != l {
				return
			}
			l.conditionsPending = false
			if err == nil && len(groups) > 0 {
				l.conditions = groups
			}
			if b.pgcType == st && a.validatePGCFilters(l.conditions) {
				a.biliLoadPGCIndex(st, true)
			}
		})
	}()
}

func (a *app) pgcFields() map[string]*string {
	q := &a.pgcQuery
	return map[string]*string{"order": &q.Order, "is_finish": &q.IsFinish, "season_status": &q.SeasonStatus, "area": &q.Area, "year": &q.Year, "style_id": &q.StyleID}
}

// Preserve shared choices across categories, but never leave an invisible filter active.
func (a *app) validatePGCFilters(groups []bili.PGCFilterGroup) bool {
	before := a.pgcQuery
	fields := a.pgcFields()
	for _, g := range groups {
		if v := fields[g.Key]; v != nil {
			for _, opt := range g.Options {
				if opt.Value == *v {
					delete(fields, g.Key)
					break
				}
			}
		}
	}
	for _, v := range fields {
		*v = ""
	}
	return before != a.pgcQuery
}

func (a *app) biliPGCFilterRows(c *ui.Context, b *biliApp) {
	l := b.pgcList(b.pgcType)
	a.biliPGCConditions(b, b.pgcType, l)
	fields := a.pgcFields()
	active := false
	for k, v := range fields {
		if k != "order" && *v != "" {
			active = true
		}
	}
	for _, g := range l.conditions {
		v := fields[g.Key]
		if v == nil || (g.Key != "order" && !a.pgcFilterOpen) {
			continue
		}
		ui.Row(c.Key("bili-pgc-row:" + g.Key)).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl(g.Label)).FontSize(12).FontWeight(600).TextColor(pal.faint).Width(48).SingleLine()
			ui.ScrollHorizontal(c.Key("bili-pgc-options:" + g.Key)).Grow(1).MinWidth(0).Height(30 + barGutter).PaddingBottom(barGutter).Gap(4).AlignItems(ui.Center).Children(func() {
				for i, o := range g.Options {
					selected := *v == o.Value || (*v == "" && i == 0)
					if tvFilterChip(c, "bili-pgc:"+g.Key+":"+o.Value, o.Label, selected) && *v != o.Value {
						*v = o.Value
						a.biliLoadPGCIndex(b.pgcType, true)
					}
				}
			})
			if g.Key == "order" && len(l.conditions) > 1 && tvFilterChip(c, "bili-pgc-toggle", onOff(a.pgcFilterOpen, "收起筛选", "筛选"), a.pgcFilterOpen || active) {
				a.pgcFilterOpen = !a.pgcFilterOpen
			}
		})
	}
}

func (a *app) biliPGCView(c *ui.Context, b *biliApp) {
	if b.pgcType == 0 {
		b.pgcType = 1
	}
	winW, _ := a.roomSize(c)
	inset := biliFeedMargin(winW - a.pageLeft())
	ui.Column(c.Key("bili-pgc-header")).Padding(8, inset+barGutter, 0, inset).Children(func() {
		ui.Row(c.Key("bili-pgc-cats")).Height(42).Gap(22).AlignItems(ui.Center).Children(func() {
			for _, pc := range bili.PGCCategories {
				if a.biliUnderlineTab(c, fmt.Sprintf("bpgc:%d", pc.ID), pc.Name, b.pgcType == pc.ID) {
					a.biliSelectPGCType(pc.ID)
				}
			}
			ui.Spacer(c)
			if a.biliUnderlineTab(c, "bpgc:mine", "我的追番", b.pgcType == biliPGCMine) {
				a.biliSelectPGCType(biliPGCMine)
			}
			ui.Text(c, tl("番剧影视索引")).FontSize(12).TextColor(pal.faint).SingleLine()
		})
		if b.pgcType != biliPGCMine {
			a.biliPGCFilterRows(c, b)
		}
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
	})
	if b.pgcType == biliPGCMine {
		a.biliPGCFollowsBody(c, b, inset)
		return
	}

	l := b.pgcList(b.pgcType)
	a.biliPGCGrid(c, b, fmt.Sprintf("pgc:%d", b.pgcType), l, "暂无番剧影视内容", func() {
		a.biliLoadPGCIndex(b.pgcType, false)
	}, func() {
		a.biliLoadPGCIndex(b.pgcType, len(l.items) == 0)
	})
}

// biliPGCGrid renders a responsive 4..6 column 3:4 portrait poster grid for
// Bangumi / Guochuang / Documentary / Movies.
func (a *app) biliPGCGrid(c *ui.Context, b *biliApp, key string, l *biliPGCList, emptyText string, onMore, onRetry func()) {
	if l == nil {
		return
	}
	w, _ := a.roomSize(c)
	inset := biliFeedMargin(w - a.pageLeft())
	inner := max(480, w-a.pageLeft()-inset*2-barGutter)
	cols := max(4, min(6, int((inner+18)/(178+18))))
	items := l.items
	nRows := 0
	if len(items) > 0 {
		nRows = (len(items) + cols - 1) / cols
	}
	totalRows := nRows + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nRows {
			return "pgc-foot"
		}
		return row
	}

	a.registerBackToTopList(&l.list)
	ui.List(c.Key("bili-pgc-grid:"+key), &l.list, totalRows, func(row int) {
		if row >= nRows-2 && l.hasMore && !l.loading && l.err == "" && onMore != nil {
			onMore()
		}
		if row == nRows {
			ui.Column(c.Key("bpgc-foot")).Padding(16, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if l.err != "" {
					a.biliErrorBanner(c, key, l.err, onRetry)
					return
				}
				txt := ""
				switch {
				case l.loading:
					txt = "载入中…"
				case l.loaded && len(items) == 0:
					txt = emptyText
				case l.loaded && !l.hasMore:
					txt = "没有更多了"
				}
				if txt != "" {
					ui.Text(c, tl(txt)).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		start := row * cols
		ui.Row(c).Padding(0, barGutter+inset, 22, inset).Gap(18).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(items) {
					a.biliPGCCard(c.Key(fmt.Sprintf("pgcc:%d:%d", idx, items[idx].SeasonID)), b, items[idx]).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(12, 0, 0, 0)
}

func (a *app) biliPGCCard(c *ui.Context, b *biliApp, s bili.PGCSeason) ui.Element {
	card := ui.ButtonBase(c).Column().AlignItems(ui.Stretch).Justify(ui.Start).Gap(7).FocusRing(false).Label(tl(s.Title))
	a.coverMenu(card, b.img, s.Cover, platformBili, s.Title, fmt.Sprint(s.SeasonID))
	card.Children(func() {
		poster := ui.Box(c).AspectRatio(3.0/4.0).Radius(6).Clip().Background(pal.well).
			Border(1, onOff(card.Hovered(), pal.cardHoverBd, pal.cardBorder))
		poster.Children(func() {
			if bmp := b.img.getSized(bili.ResizeImageURL(s.Cover, 360, 480), coverEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
			}
			if s.Badge != "" {
				ui.Box(c).Absolute().Top(6).Right(6).Padding(2, 6).Radius(4).Background(pal.accent).Children(func() {
					ui.Text(c, tl(s.Badge)).FontSize(10).FontWeight(700).TextColor(white).SingleLine()
				})
			}
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(20, 8, 6, 8).Gap(6).AlignItems(ui.Center).
				Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.78), 180).Children(func() {
				if s.IndexShow != "" {
					ui.Text(c, tl(s.IndexShow)).FontSize(11).FontWeight(500).TextColor(white).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Spacer(c)
				}
				if s.Score != "" {
					ui.Text(c, tl(s.Score)).FontSize(12).FontWeight(800).TextColor(ui.Hex("#ffb020")).SingleLine()
				}
			})
		})
		ui.Text(c, tl(s.Title)).FontSize(14).FontWeight(500).
			TextColor(onOff(card.Hovered(), pal.accent, pal.strong)).MaxLines(2)
		if s.Progress != "" { // 我的追番: where it was left, which a click picks up at
			ui.Text(c, tl(s.Progress)).FontSize(12).TextColor(pal.accent.Alpha(0.85)).SingleLine()
		} else if sub := biliFirstNonEmpty(s.SeasonType, s.Areas); sub != "" {
			ui.Text(c, tl(sub)).FontSize(12).TextColor(pal.faint).SingleLine()
		}
	})
	if card.Clicked() {
		a.biliOpenPGC(s.SeasonID, 0, s.Title, s.Cover)
	}
	return card
}

// pgcEpisodeNo is the episode's number as B站 shows it, 第3话, or its
// title when it has no number (正片, SP).
func pgcEpisodeNo(ep bili.PGCEpisode) string {
	t := strings.TrimSpace(ep.Title)
	if isNumericEpTitle(t) {
		return "第" + t + "话"
	}
	return t
}

func pgcEpisodeLabel(ep bili.PGCEpisode) string {
	lt := strings.TrimSpace(ep.LongTitle)
	prefix := pgcEpisodeNo(ep)
	if prefix != "" && lt != "" && prefix != lt {
		return prefix + "  " + lt
	}
	if lt != "" {
		return lt
	}
	if prefix != "" {
		return prefix
	}
	return fmt.Sprintf("EP%d", ep.EPID)
}

func isNumericEpTitle(s string) bool {
	if s == "" {
		return false
	}
	hasDigit := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			hasDigit = true
			continue
		}
		if r == '.' {
			continue
		}
		return false
	}
	return hasDigit
}
