package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/dy"
	"douyin/internal/hub"
	"douyin/internal/media"
	"douyin/internal/rr"
)

const (
	rrPlayerDrawerDefaultMinW = 1060
	rrPlayerEpisodeGroupSize  = 30
	rrPlayerLocalSaveEvery    = 5 * time.Second
	rrPlayerCloudSaveEvery    = 15 * time.Second
	rrPlayerCommentRows       = 20

	rrPlayerTabEpisodes  = 0
	rrPlayerTabComments  = 1
	rrPlayerTabDanmaku   = 2
	rrPlayerTabRecommend = 3
)

// rrPlayerSpeeds are the playback speed choices for MyRenren (0.5x..2x).
var rrPlayerSpeeds = []float64{2, 1.5, 1.25, 1, 0.75, 0.5}

// rrReplyThread holds an expandable comment reply thread.
type rrReplyThread struct {
	open    bool
	items   []rr.Comment
	seen    map[string]bool
	page    int
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	auto    autoPager
}

func (th *rrReplyThread) appendUnique(items []rr.Comment) int {
	if th.seen == nil {
		th.seen = map[string]bool{}
	}
	added := 0
	for _, it := range items {
		if it.ID != "" {
			if th.seen[it.ID] {
				continue
			}
			th.seen[it.ID] = true
		}
		th.items = append(th.items, it)
		added++
	}
	return added
}

// rrCommentFeed holds paginated drama comments, sort mode, and reply threads.
type rrCommentFeed struct {
	dramaID  string
	sort     string // "likeCount" (热门) or "createTime" (最新)
	items    []rr.Comment
	seen     map[string]bool
	page     int
	total    int
	hasMore  bool
	loaded   bool
	loading  bool
	err      string
	gen      int
	threads  map[string]*rrReplyThread
	unfolded map[string]bool
	list     ui.ListState
}

func newRRCommentFeed(dramaID string) *rrCommentFeed {
	return &rrCommentFeed{
		dramaID: dramaID,
		sort:    "likeCount",
		seen:    map[string]bool{},
		page:    1,
		hasMore: true,
		threads: map[string]*rrReplyThread{},
	}
}

func (f *rrCommentFeed) reset(dramaID, sortMode string) {
	f.gen++
	f.dramaID = dramaID
	if sortMode != "" {
		f.sort = sortMode
	}
	f.items = nil
	f.seen = map[string]bool{}
	f.page = 1
	f.total = 0
	f.hasMore = true
	f.loaded = false
	f.loading = false
	f.err = ""
	f.threads = map[string]*rrReplyThread{}
	f.unfolded = nil
	f.list = ui.ListState{}
}

func (f *rrCommentFeed) appendUnique(items []rr.Comment) int {
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	added := 0
	for _, it := range items {
		if it.ID != "" {
			if f.seen[it.ID] {
				continue
			}
			f.seen[it.ID] = true
		}
		f.items = append(f.items, it)
		added++
	}
	return added
}

// rrPlayer manages active 16:9 Renren Video playback, episode & season
// selection, quality gating, danmaku overlay & list, comments, and recommendations.
type rrPlayer struct {
	drama  rr.Drama
	detail rr.DramaDetail

	epIdx      int
	wantEpSID  string
	wantEpNo   int
	epGroup    int
	epGridMode bool
	epGridInit bool
	partsList  ui.ListState

	detailLoading   bool
	detailLoaded    bool
	detailErr       string
	detailGen       int
	secondaryLoaded bool

	pb             rr.Playback
	playingTrailer bool
	trailerTitle   string
	wantQuality    string // "", "SD", "HD", "AI_OD", "AI4K"
	skippedAd      bool
	autoRetried    bool         // the backup CDN was tried since the user last picked an episode or quality
	watch          pictureWatch // the stream playing waits for its picture (#1064)
	pl             players
	loading        bool
	status         string
	cancel         context.CancelFunc
	loadGen        int
	errMsg         string
	errNeedLogin   bool
	paused         bool
	resume         time.Duration
	lastAt         time.Duration
	seekTo         time.Duration
	seeking        bool
	seekWait       seekWait
	finished       bool
	dragging       bool
	dragAt         float32

	hud            hgStageHUD
	skip           dramaSkip
	qualityOpen    bool
	speedOpen      bool
	volumeOpen     bool
	subtitleOpen   bool
	dmSettingsOpen bool

	drawerOpen bool
	drawerW    float32
	drawerInit bool
	drawerFull theaterDrawer
	drawerTab  int
	descOpen   bool
	footScroll ui.ScrollState

	favBusy bool

	danmaku      []rr.Danmaku
	dm           dmField
	dmChoiceOnly bool
	dmLoaded     bool
	dmLoading    bool
	dmErr        string
	dmGen        int
	dmList       ui.ListState

	comments   *rrCommentFeed
	recItems   []rr.Drama
	recLoaded  bool
	recLoading bool
	recErr     string
	recGen     int
	recList    ui.ListState

	lastLocalWall  time.Time
	lastLocalSec   int64
	lastCloudWall  time.Time
	lastCloudSec   int64
	lastCloudEpSID string
}

func (rp *rrPlayer) currentEpisode() (rr.Episode, bool) {
	if rp == nil || rp.epIdx < 0 || rp.epIdx >= len(rp.detail.Episodes) {
		return rr.Episode{}, false
	}
	return rp.detail.Episodes[rp.epIdx], true
}

func (rp *rrPlayer) currentEpisodeSID() string {
	if ep, ok := rp.currentEpisode(); ok {
		if sid := strings.TrimSpace(ep.SID); sid != "" {
			return sid
		}
		if id := strings.TrimSpace(ep.ID); id != "" {
			return id
		}
	}
	if sid := strings.TrimSpace(rp.pb.EpisodeSID); sid != "" {
		return sid
	}
	return strings.TrimSpace(rp.wantEpSID)
}

func (rp *rrPlayer) currentEpisodeNo() int {
	if ep, ok := rp.currentEpisode(); ok {
		if ep.EpisodeNo > 0 {
			return ep.EpisodeNo
		}
		return rp.epIdx + 1
	}
	if rp.wantEpNo > 0 {
		return rp.wantEpNo
	}
	return 0
}

func (rp *rrPlayer) releasePlayer() {
	if rp == nil {
		return
	}
	if rp.cancel != nil {
		rp.cancel()
		rp.cancel = nil
	}
	rp.loading = false
	rp.loadGen++
	rp.pl.close()
	rp.pl = players{}
	rp.seeking = false
}

func (rp *rrPlayer) isSeeking() bool {
	if rp == nil {
		return false
	}
	if rp.pl.live != nil {
		return rp.pl.live.Seeking()
	}
	if cp, ok := rp.pl.vp.(hgClockPlayer); ok {
		return cp.Seeking()
	}
	return false
}

func (rp *rrPlayer) at() time.Duration {
	if rp == nil {
		return 0
	}
	switch {
	case rp.pl.live != nil:
		if p, ok := rp.pl.vp.(*streamPlayer); ok {
			p.update()
		}
		return rp.pl.live.Position()
	case rp.pl.vp != nil:
		if cp, ok := rp.pl.vp.(hgClockPlayer); ok {
			return cp.Position()
		}
	case rp.pl.dec != nil:
		return time.Duration(rp.pl.dec.done.Load())
	}
	return rp.resume
}

func (rp *rrPlayer) currentPos() time.Duration {
	if rp == nil {
		return 0
	}
	if rp.seeking && rp.isSeeking() {
		return rp.seekTo
	}
	return rp.at()
}

func (rp *rrPlayer) duration() time.Duration {
	if rp == nil {
		return 0
	}
	if rp.pl.vp != nil {
		if sp, ok := rp.pl.vp.(*streamPlayer); ok && sp.engine != nil && sp.engine.Duration() > 0 {
			return sp.engine.Duration()
		}
		if cp, ok := rp.pl.vp.(hgClockPlayer); ok && cp.Duration() > 0 {
			return cp.Duration()
		}
	}
	if rp.pb.Duration > 0 {
		return rp.pb.Duration
	}
	if rp.playingTrailer && len(rp.detail.Trailers) > 0 && rp.detail.Trailers[0].Duration > 0 {
		return rp.detail.Trailers[0].Duration
	}
	return 0
}

func (rp *rrPlayer) ended(at, dur time.Duration) bool {
	if rp == nil || rp.pl.vp == nil || rp.paused || rp.finished {
		return false
	}
	if rp.seeking && rp.isSeeking() {
		return false
	}
	if errors.Is(rp.pl.vp.Err(), io.EOF) {
		return true
	}
	if sp, ok := rp.pl.vp.(*streamPlayer); ok && sp.engine != nil && sp.engine.Ended() {
		return true
	}
	if dur > 2*time.Second && at >= dur-300*time.Millisecond {
		return true
	}
	if dur > 5*time.Second && at+time.Second < rp.lastAt && rp.lastAt > dur-5*time.Second {
		return true
	}
	return false
}

func (rp *rrPlayer) applyVolume(gain float64, muted bool) {
	if rp == nil {
		return
	}
	if rp.pl.live != nil {
		rp.pl.live.SetLoudnessNorm(loudnessNormNow.Load())
		rp.pl.live.SetMuted(muted)
		rp.pl.live.SetVolume(gain)
	}
	if cp, ok := rp.pl.vp.(hgClockPlayer); ok {
		cp.SetMuted(muted)
		cp.SetVolume(gain)
	}
}

func (rp *rrPlayer) applySpeed(speed float64) {
	if rp == nil || speed <= 0 {
		return
	}
	if rp.pl.live != nil {
		rp.pl.live.SetSpeed(speed)
	}
	if cp, ok := rp.pl.vp.(hgClockPlayer); ok {
		cp.SetSpeed(speed)
	}
}

func (rp *rrPlayer) playMedia(gain float64, muted bool) {
	if rp == nil || rp.pl.vp == nil {
		return
	}
	rp.pl.vp.Play()
	rp.applyVolume(gain, muted)
	if rp.pl.live != nil {
		rp.pl.live.Play()
	}
}

func (rp *rrPlayer) pauseMedia() {
	if rp == nil || rp.pl.vp == nil {
		return
	}
	rp.pl.vp.Pause()
	if rp.pl.live != nil {
		rp.pl.live.Pause()
	}
}

func (rp *rrPlayer) jump(t time.Duration) {
	rp.seekMedia(t)
	rp.seekWait.start()
}

func (rp *rrPlayer) seekMedia(t time.Duration) {
	if rp == nil {
		return
	}
	if rp.pl.live != nil {
		rp.pl.live.Seek(t)
	}
	if cp, ok := rp.pl.vp.(hgClockPlayer); ok {
		cp.Seek(t)
	}
	rp.seekTo = t
	rp.seeking = true
	rp.lastAt = t
	rp.resume = t
	rp.finished = false
}

// --- App-Level Player Lifecycle & Controls ---

func (a *app) rrPlaying() bool {
	if a.mode != modeRenren || a.rr == nil {
		return false
	}
	top := a.rr.top()
	return top != nil && top.kind == rrPagePlayer
}

func (a *app) rrApplyVolume(gain float64, muted bool) {
	if a.rr != nil && a.rr.player != nil {
		a.rr.player.applyVolume(gain, muted)
	}
}

func (a *app) rrApplySpeed(speed float64) {
	if a.rr != nil && a.rr.player != nil {
		a.rr.player.applySpeed(speed)
	}
}

func (a *app) rrStopPlayer() {
	if a.rr != nil && a.rr.player != nil {
		a.rrCheckpoint(true)
		rp := a.rr.player
		rp.releasePlayer()
		rp.detailGen++
		rp.dmGen++
		rp.recGen++
		if rp.comments != nil {
			rp.comments.gen++
		}
		a.rr.player = nil
	}
	a.clearDanmakuCanvases()
	a.dropPicture(modeRenren)
	if a.theater || a.fullScreen() {
		a.setFullScreen(false)
	}
}

// rrEnsurePlayerResumed restarts playback at the saved resume position when
// returning to MyRenren after rrSuspend released the active player.
func (a *app) rrEnsurePlayerResumed() {
	r := a.rr
	if r == nil || r.player == nil {
		return
	}
	rp := r.player
	if rp.pl.vp != nil || rp.loading || rp.detailLoading || rp.errMsg != "" || rp.finished {
		return
	}
	if rp.playingTrailer && strings.TrimSpace(rp.pb.URL) != "" {
		a.rrOpenPlayback(rp, rp.pb, rp.resume, true)
		return
	}
	if !rp.detailLoaded {
		a.rrLoadDramaPage(rp)
		return
	}
	if sid := rp.currentEpisodeSID(); sid != "" {
		a.rrResolveAndPlay(rp, sid, rp.wantQuality, rp.resume, false)
	}
}

func (a *app) rrPlayerEscape() bool {
	if a.rr == nil || a.rr.player == nil {
		return false
	}
	rp := a.rr.player
	if rp.skip.open || rp.qualityOpen || rp.speedOpen || rp.volumeOpen || rp.subtitleOpen || rp.dmSettingsOpen {
		rp.qualityOpen = false
		rp.speedOpen = false
		rp.volumeOpen = false
		rp.subtitleOpen = false
		rp.dmSettingsOpen = false
		rp.skip.open = false
		return true
	}
	return false
}

func (a *app) rrCheckpoint(force bool) {
	r := a.rr
	if r == nil || r.player == nil {
		return
	}
	rp := r.player
	if rp.drama.ID == "" || rp.playingTrailer {
		return
	}
	pos := rp.currentPos()
	if pos <= 0 {
		return
	}
	dur := rp.duration()
	epSID := rp.currentEpisodeSID()
	epNo := rp.currentEpisodeNo()
	sec := int64(pos / time.Second)
	now := time.Now()

	// Record local hub timeline entry (throttled on regular ticks).
	if force || rp.lastLocalWall.IsZero() || now.Sub(rp.lastLocalWall) >= rrPlayerLocalSaveEvery {
		rp.lastLocalWall = now
		rp.lastLocalSec = sec
		a.recordItem(hub.Item{
			Source:   hub.Renren,
			ID:       rp.drama.ID,
			Episode:  epNo,
			Ref:      rrPlayerParseInt64(epSID),
			Title:    rrFirstNonEmpty(rp.drama.Title, rp.drama.ID),
			Cover:    rp.drama.CoverURL,
			Duration: dur,
			Progress: pos,
		})
	}

	// Report cloud watch progress when signed in.
	if r.svc == nil || !r.signedIn || epSID == "" || sec <= 0 {
		return
	}
	if !force {
		if !rp.lastCloudWall.IsZero() && now.Sub(rp.lastCloudWall) < rrPlayerCloudSaveEvery {
			return
		}
		diff := sec - rp.lastCloudSec
		if diff < 0 {
			diff = -diff
		}
		if rp.lastCloudEpSID == epSID && rp.lastCloudSec > 0 && diff < 5 {
			return
		}
	} else if rp.lastCloudEpSID == epSID && rp.lastCloudSec == sec {
		return
	}

	rp.lastCloudWall = now
	rp.lastCloudSec = sec
	rp.lastCloudEpSID = epSID
	item := rr.HistoryItem{
		DramaID:    rp.drama.ID,
		EpisodeSID: epSID,
		EpisodeNo:  epNo,
		Title:      rrFirstNonEmpty(rp.drama.Title, rp.drama.ID),
		CoverURL:   rp.drama.CoverURL,
		DramaType:  rp.drama.DramaType,
		Quality:    rrFirstNonEmpty(rp.pb.Quality, rp.wantQuality),
		Position:   pos,
		Duration:   dur,
		Finished:   dur > 2*time.Second && pos >= dur-3*time.Second,
		UpdatedAt:  now,
	}
	svc := r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = svc.SaveHistory(ctx, item)
		cancel()
	}()
}

func (a *app) rrTogglePlay() {
	if a.rr == nil || a.rr.player == nil {
		return
	}
	rp := a.rr.player
	if rp.pl.vp == nil {
		return
	}
	if rp.finished {
		rp.finished = false
		a.rrSeek(rp, 0)
		rp.paused = false
		rp.playMedia(a.sound(modeRenren))
		return
	}
	rp.paused = !rp.paused
	if rp.paused {
		a.rrCheckpoint(true)
		rp.pauseMedia()
	} else {
		volumeNow.Store(a.loudness())
		rp.playMedia(a.sound(modeRenren))
	}
}

func (a *app) rrSeek(rp *rrPlayer, target time.Duration) {
	if rp == nil || rp.pl.vp == nil {
		return
	}
	dur := rp.duration()
	if a.rr != nil && seekRunsOut(rp.paused, rp.currentPos(), target, dur) {
		if !rp.finished {
			a.rrFinish(rp)
		}
		return
	}
	if dur > time.Second {
		target = max(0, min(target, dur-time.Second))
	} else {
		target = max(0, target)
	}
	rp.skip.pendingIntro = 0
	rp.jump(target)
	rp.dm.seek(target)
}

func (a *app) rrSeekRelative(d time.Duration) {
	if a.rr == nil || a.rr.player == nil {
		return
	}
	rp := a.rr.player
	if rp.pl.vp == nil {
		return
	}
	a.rrSeek(rp, rp.currentPos()+d)
}

func (a *app) rrStepEpisode(delta int) {
	if a.rr == nil || a.rr.player == nil || delta == 0 {
		return
	}
	rp := a.rr.player
	if len(rp.detail.Episodes) <= 1 || rp.playingTrailer {
		return
	}
	next := rp.epIdx + delta
	if next < 0 || next >= len(rp.detail.Episodes) {
		return
	}
	a.rrPlayEpisode(next)
}

// rrOpenDrama opens drama d at its initial episode from the beginning.
func (a *app) rrOpenDrama(d rr.Drama) {
	a.rrOpenDramaAt(d, "", 0, 0)
}

// rrOpenDramaAt opens drama d at a specific episode/position, loading
// DramaPage first and reusing its InitialPlay directly to avoid redundant
// ResolvePlay calls, while loading Intro, Secondary, Recommend, and Comments
// in parallel.
func (a *app) rrOpenDramaAt(d rr.Drama, epSID string, epNo int, resume time.Duration) {
	if strings.TrimSpace(d.ID) == "" {
		return
	}
	r := a.ensureRR()
	if r == nil {
		return
	}

	replacingPlayer := false
	if top := r.top(); top != nil && top.kind == rrPagePlayer {
		replacingPlayer = true
	}
	if replacingPlayer {
		if r.player != nil {
			a.rrCheckpoint(true)
			old := r.player
			old.releasePlayer()
			old.detailGen++
			old.dmGen++
			old.recGen++
			if old.comments != nil {
				old.comments.gen++
			}
			r.player = nil
		}
		a.dropPicture(modeRenren)
	} else {
		a.rrStopPlayer()
	}

	rp := &rrPlayer{
		skip:      a.loadDramaSkip("renren", d.ID),
		drama:     d,
		detail:    rr.DramaDetail{Drama: d},
		epIdx:     -1,
		wantEpSID: strings.TrimSpace(epSID),
		wantEpNo:  epNo,
		resume:    max(0, resume),
		drawerTab: rrPlayerTabEpisodes,
		comments:  newRRCommentFeed(d.ID),
	}
	pg := &rrPage{
		kind:   rrPagePlayer,
		title:  rrFirstNonEmpty(d.Title, d.ID),
		player: rp,
	}
	if replacingPlayer {
		r.stack[len(r.stack)-1] = pg
	} else {
		r.push(pg)
	}
	r.player = rp

	// Load drama page (episodes + initial stream) first, and auxiliary metadata in parallel.
	a.rrLoadDramaPage(rp)
	a.rrLoadIntro(rp)
	a.rrLoadSecondary(rp)
	a.rrLoadRecommend(rp)
	a.rrLoadComments(rp.comments, false)
}

// --- Async Data Loaders & Playback Pipeline ---

func (a *app) rrLoadDramaPage(rp *rrPlayer) {
	r := a.rr
	if r == nil || r.svc == nil || rp == nil || rp.drama.ID == "" {
		return
	}
	rp.detailGen++
	rp.detailLoading = true
	rp.detailErr = ""
	rp.errMsg = ""
	rp.errNeedLogin = false
	rp.status = "正在获取剧集信息…"

	gen := rp.detailGen
	dramaID := rp.drama.ID
	wantQ := rp.wantQuality
	svc := r.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		detail, err := svc.DramaPage(ctx, dramaID, wantQ, true)
		cancel()
		a.post(func() {
			if a.rr != r || r.player != rp || rp.detailGen != gen {
				return
			}
			rp.detailLoading = false
			if err != nil {
				rp.detailErr = rrPlayerErrorText(err)
				rp.errMsg = rp.detailErr
				rp.errNeedLogin = errors.Is(err, rr.ErrNeedLogin)
				return
			}
			rp.detailLoaded = true
			rp.detailErr = ""

			// Preserve concurrently loaded intro/seasons/favorite metadata if DramaPage omitted them.
			prevIntro := rp.detail.Intro
			prevSeasons := rp.detail.Seasons
			prevFav := rp.detail.Favorite
			prevLikes := rp.detail.LikeCount
			rp.detail = detail
			if strings.TrimSpace(rp.detail.Intro) == "" && prevIntro != "" {
				rp.detail.Intro = prevIntro
			}
			if len(rp.detail.Seasons) == 0 && len(prevSeasons) > 0 {
				rp.detail.Seasons = prevSeasons
			}
			if rp.secondaryLoaded {
				rp.detail.Favorite = prevFav
				if prevLikes > rp.detail.LikeCount {
					rp.detail.LikeCount = prevLikes
				}
			}
			rp.mergeDramaMetadata(detail.Drama)
			if top := r.top(); top != nil && top.kind == rrPagePlayer && rp.drama.Title != "" {
				top.title = rp.drama.Title
			}
			if rp.comments != nil && detail.DiscussionCount > rp.comments.total {
				rp.comments.total = detail.DiscussionCount
			}

			// Handle web-restricted dramas honestly (trailer fallback or unavailable message).
			if detail.AuthorityRestricted > 1 {
				rp.playingTrailer = false
				rp.trailerTitle = ""
				if len(detail.Trailers) > 0 && strings.TrimSpace(detail.Trailers[0].URL) != "" {
					tr := detail.Trailers[0]
					rp.playingTrailer = true
					rp.trailerTitle = tr.Title
					pb := rr.Playback{
						DramaID:  rp.drama.ID,
						URL:      tr.URL,
						Duration: tr.Duration,
					}
					a.rrOpenPlayback(rp, pb, 0, true)
				} else {
					rp.errMsg = "该片源在网页端受限，暂无可播放预告片"
				}
				return
			}

			// Match requested episode or initial episode.
			idx := rrPlayerPickEpisodeIndex(detail.Episodes, rp.wantEpSID, rp.wantEpNo, detail.InitialPlay)
			rp.epIdx = idx
			if idx >= 0 {
				rp.epGroup = idx / rrPlayerEpisodeGroupSize
			}
			if len(detail.Episodes) <= 1 && len(rp.detail.Seasons) <= 1 && rp.drawerTab == rrPlayerTabEpisodes {
				rp.drawerTab = rrPlayerTabComments
			}

			targetSID := rp.currentEpisodeSID()
			if targetSID != "" {
				a.rrLoadDanmaku(rp, targetSID)
			}

			// Zero redundant ResolvePlay calls: reuse detail.InitialPlay directly when it
			// matches the target episode (or no specific episode was requested).
			initPB := detail.InitialPlay
			canUseInitial := initPB != nil && strings.TrimSpace(initPB.URL) != "" &&
				((rp.wantEpSID == "" && rp.wantEpNo <= 0) ||
					targetSID == "" ||
					strings.EqualFold(strings.TrimSpace(initPB.EpisodeSID), targetSID))
			if canUseInitial {
				if initPB.PlayRestricted > 1 {
					rp.pb = *initPB
					rp.errMsg = "该集在网页端受限，暂不支持播放"
					return
				}
				a.rrOpenPlayback(rp, *initPB, rp.resume, false)
				return
			}
			if targetSID == "" {
				rp.errMsg = "未获取到可播放的剧集流"
				return
			}
			a.rrResolveAndPlay(rp, targetSID, rp.wantQuality, rp.resume, false)
		})
	}()
}

func (rp *rrPlayer) mergeDramaMetadata(src rr.Drama) {
	if src.Title != "" {
		rp.drama.Title = src.Title
	}
	if src.EnName != "" {
		rp.drama.EnName = src.EnName
	}
	if src.Subtitle != "" {
		rp.drama.Subtitle = src.Subtitle
	}
	if src.CoverURL != "" {
		rp.drama.CoverURL = src.CoverURL
	}
	if src.DramaType != "" {
		rp.drama.DramaType = src.DramaType
	}
	if src.Area != "" {
		rp.drama.Area = src.Area
	}
	if src.Year != "" {
		rp.drama.Year = src.Year
	}
	if src.Score != "" {
		rp.drama.Score = src.Score
	}
	if src.StatusText != "" {
		rp.drama.StatusText = src.StatusText
	}
	if src.SerialStatus != "" {
		rp.drama.SerialStatus = src.SerialStatus
	}
	if src.PlotType != "" {
		rp.drama.PlotType = src.PlotType
	}
	if src.FeeMode != "" {
		rp.drama.FeeMode = src.FeeMode
	}
	if src.CornerMark != "" {
		rp.drama.CornerMark = src.CornerMark
	}
	if src.Brief != "" {
		rp.drama.Brief = src.Brief
	}
	if src.Actors != "" {
		rp.drama.Actors = src.Actors
	}
	if src.Director != "" {
		rp.drama.Director = src.Director
	}
	if src.EpisodeTotal > 0 {
		rp.drama.EpisodeTotal = src.EpisodeTotal
	}
	if len(src.Tags) > 0 {
		rp.drama.Tags = src.Tags
	}
}

func (a *app) rrLoadIntro(rp *rrPlayer) {
	r := a.rr
	if r == nil || r.svc == nil || rp == nil || rp.drama.ID == "" {
		return
	}
	gen, dramaID, svc := rp.detailGen, rp.drama.ID, r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		intro, err := svc.DramaIntro(ctx, dramaID)
		cancel()
		if err != nil || strings.TrimSpace(intro) == "" {
			return
		}
		a.post(func() {
			if a.rr != r || r.player != rp || rp.detailGen != gen {
				return
			}
			rp.detail.Intro = strings.TrimSpace(intro)
		})
	}()
}

func (a *app) rrLoadSecondary(rp *rrPlayer) {
	r := a.rr
	if r == nil || r.svc == nil || rp == nil || rp.drama.ID == "" {
		return
	}
	gen, dramaID, svc := rp.detailGen, rp.drama.ID, r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		seasons, fav, likes, err := svc.DramaSecondary(ctx, dramaID)
		cancel()
		if err != nil {
			return
		}
		a.post(func() {
			if a.rr != r || r.player != rp || rp.detailGen != gen {
				return
			}
			rp.secondaryLoaded = true
			if len(seasons) > 0 {
				rp.detail.Seasons = seasons
			}
			rp.detail.Favorite = fav
			if likes > 0 {
				rp.detail.LikeCount = likes
			}
		})
	}()
}

func (a *app) rrLoadRecommend(rp *rrPlayer) {
	r := a.rr
	if r == nil || r.svc == nil || rp == nil || rp.drama.ID == "" || rp.recLoading {
		return
	}
	rp.recLoading = true
	rp.recErr = ""
	rp.recGen++
	gen, dramaID, svc := rp.recGen, rp.drama.ID, r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		items, err := svc.DramaRecommend(ctx, dramaID)
		cancel()
		a.post(func() {
			if a.rr != r || r.player != rp || rp.recGen != gen {
				return
			}
			rp.recLoading = false
			rp.recLoaded = true
			if err != nil {
				rp.recErr = rrPlayerErrorText(err)
				return
			}
			rp.recItems = items
		})
	}()
}

func (a *app) rrPlayEpisode(idx int) {
	r := a.rr
	if r == nil || r.player == nil {
		return
	}
	rp := r.player
	if idx < 0 || idx >= len(rp.detail.Episodes) {
		return
	}
	if rp.pl.vp != nil && !rp.finished {
		a.rrCheckpoint(true)
	}
	rp.releasePlayer()

	rp.epIdx = idx
	rp.epGroup = idx / rrPlayerEpisodeGroupSize
	rp.playingTrailer = false
	rp.trailerTitle = ""
	rp.skippedAd = false
	rp.autoRetried = false
	rp.errMsg = ""
	rp.errNeedLogin = false
	rp.finished = false
	rp.paused = false
	rp.dragging = false
	rp.resume = 0
	rp.lastAt = 0
	rp.lastCloudSec = 0
	rp.lastCloudEpSID = ""

	ep := rp.detail.Episodes[idx]
	epSID := rrFirstNonEmpty(ep.SID, ep.ID)
	rp.wantEpSID = epSID
	rp.wantEpNo = ep.EpisodeNo

	rp.danmaku = nil
	rp.dm = dmField{}
	rp.dmLoaded = false
	rp.dmLoading = false
	rp.dmErr = ""
	rp.dmGen++
	rp.dmList = ui.ListState{}

	if epSID == "" {
		rp.errMsg = "该集缺少播放标识"
		return
	}
	a.rrResolveAndPlay(rp, epSID, rp.wantQuality, 0, false)
	a.rrLoadDanmaku(rp, epSID)
}

func (a *app) rrResolveAndPlay(rp *rrPlayer, epSID, quality string, resume time.Duration, retryAliCDN bool) {
	r := a.rr
	if r == nil || r.svc == nil || rp == nil || rp.drama.ID == "" || strings.TrimSpace(epSID) == "" {
		return
	}
	if rp.cancel != nil {
		rp.cancel()
		rp.cancel = nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	rp.cancel = cancel
	rp.loading = true
	rp.loadGen++
	rp.errMsg = ""
	rp.errNeedLogin = false
	rp.status = onOff(retryAliCDN, "正在切换备用线路重试…", "正在解析播放流…")
	noFailover := retryAliCDN || !a.dramaAutoLine()

	gen := rp.loadGen
	pauseOnOpen := a.pauseOnOpen()
	dramaID := rp.drama.ID
	svc := r.svc
	native := a.win != nil && media.NativeAvailable
	openFn := a.openRRStream
	if openFn == nil {
		openFn = a.openHGStreamDefault
	}

	go func() {
		rctx, rcancel := context.WithTimeout(ctx, rrRequestTimeout)
		pb, err := svc.ResolvePlay(rctx, dramaID, epSID, quality, retryAliCDN)
		rcancel()

		var pl players
		if err == nil {
			if pb.PlayRestricted > 1 {
				err = rr.ErrPlayRestricted
			} else if strings.TrimSpace(pb.URL) == "" {
				err = errors.New("未返回可播放的视频地址")
			} else {
				pl, pb, err = a.rrOpenStreamWithFailover(ctx, svc, openFn, native, dramaID, epSID, quality, pb, noFailover, func(msg string) {
					a.post(func() {
						if a.rr == r && r.player == rp && rp.loadGen == gen {
							rp.status = msg
						}
					})
				})
			}
		}

		a.post(func() {
			a.rrFinishStreamLoad(r, rp, gen, ctx, cancel, pb, pl, resume, pauseOnOpen(), err)
		})
	}()
}

// rrOpenPlayback opens an already-resolved Playback (such as DramaDetail.InitialPlay
// or a trailer) without invoking svc.ResolvePlay unless CDN stream opening fails.
func (a *app) rrOpenPlayback(rp *rrPlayer, pb rr.Playback, resume time.Duration, skipAliRetry bool) {
	r := a.rr
	if r == nil || r.svc == nil || rp == nil || strings.TrimSpace(pb.URL) == "" {
		return
	}
	if rp.cancel != nil {
		rp.cancel()
		rp.cancel = nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	rp.cancel = cancel
	rp.loading = true
	rp.loadGen++
	rp.errMsg = ""
	rp.errNeedLogin = false
	rp.status = onOff(rp.playingTrailer, "正在加载预告片…", "正在打开视频流…")

	gen := rp.loadGen
	pauseOnOpen := a.pauseOnOpen()
	dramaID := rp.drama.ID
	epSID := rrFirstNonEmpty(pb.EpisodeSID, rp.currentEpisodeSID())
	quality := rrFirstNonEmpty(rp.wantQuality, pb.Quality)
	skipAliRetry = skipAliRetry || !a.dramaAutoLine()
	svc := r.svc
	native := a.win != nil && media.NativeAvailable
	openFn := a.openRRStream
	if openFn == nil {
		openFn = a.openHGStreamDefault
	}

	go func() {
		pl, finalPB, err := a.rrOpenStreamWithFailover(ctx, svc, openFn, native, dramaID, epSID, quality, pb, skipAliRetry, func(msg string) {
			a.post(func() {
				if a.rr == r && r.player == rp && rp.loadGen == gen {
					rp.status = msg
				}
			})
		})
		a.post(func() {
			a.rrFinishStreamLoad(r, rp, gen, ctx, cancel, finalPB, pl, resume, pauseOnOpen(), err)
		})
	}()
}

// rrOpenStreamWithFailover opens pb.URL via media proxy headers/client, and on
// failure automatically retries once through svc.ResolvePlay(..., retryAliCDN=true).
func (a *app) rrOpenStreamWithFailover(
	ctx context.Context,
	svc rr.Service,
	openFn func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error),
	native bool,
	dramaID, epSID, quality string,
	pb rr.Playback,
	aliRetried bool,
	onStatus func(string),
) (players, rr.Playback, error) {
	opts := media.StreamOptions{
		Headers: rrPlayerMergeHeaders(svc.MediaHeaders(), pb.Headers),
		Client:  svc.MediaClient(),
	}
	pl, err := openFn(ctx, pb.URL, opts, native)
	if err == nil || ctx.Err() != nil || aliRetried || dramaID == "" || epSID == "" {
		return pl, pb, err
	}

	if onStatus != nil {
		onStatus("主线路失败，正在切换备用 CDN 重试…")
	}
	rctx, rcancel := context.WithTimeout(ctx, rrRequestTimeout)
	retryPB, rerr := svc.ResolvePlay(rctx, dramaID, epSID, quality, true)
	rcancel()
	if rerr != nil || strings.TrimSpace(retryPB.URL) == "" {
		return players{}, pb, err
	}
	if retryPB.PlayRestricted > 1 {
		return players{}, retryPB, rr.ErrPlayRestricted
	}
	retryOpts := media.StreamOptions{
		Headers: rrPlayerMergeHeaders(svc.MediaHeaders(), retryPB.Headers),
		Client:  svc.MediaClient(),
	}
	pl2, err2 := openFn(ctx, retryPB.URL, retryOpts, native)
	if err2 != nil {
		return players{}, retryPB, err2
	}
	return pl2, retryPB, nil
}

func (a *app) rrFinishStreamLoad(
	r *rrApp,
	rp *rrPlayer,
	gen int,
	ctx context.Context,
	cancel context.CancelFunc,
	pb rr.Playback,
	pl players,
	resume time.Duration,
	paused bool,
	err error,
) {
	if a.rr != r || r.player != rp || rp.loadGen != gen || ctx.Err() != nil {
		pl.close()
		cancel()
		return
	}
	rp.loading = false
	rp.cancel = nil
	rp.status = ""
	cancel()

	// Preserve resolved quality list even if stream open fails so users can switch quality.
	if pb.Quality != "" || len(pb.Qualities) > 0 {
		rp.pb = pb
	}
	if err != nil {
		pl.close()
		rp.errMsg = rrPlayerErrorText(err)
		rp.errNeedLogin = errors.Is(err, rr.ErrNeedLogin)
		return
	}
	rp.pb = pb
	rp.pl = pl
	rp.watch = pictureWatch{}
	rp.errMsg = ""
	rp.errNeedLogin = false
	rp.finished = false

	startPos := max(0, resume)
	dur := rp.duration()
	if dur > 2*time.Second && startPos >= dur-time.Second {
		startPos = 0
	}
	fresh := !rp.playingTrailer && startPos == 0
	// Official VIP skip-ad behavior: skip baked-in pre-roll when starting fresh.
	if fresh && pb.StartingLength > 0 && r.account.IsVIP && !rp.skippedAd && (dur <= 2*time.Second || pb.StartingLength < dur-time.Second) {
		startPos = pb.StartingLength
		rp.skippedAd = true
	}
	startPos = a.dramaStart(&rp.skip, fresh, startPos, dur)
	speed := a.speedOf(modeRenren)
	rp.applySpeed(speed)
	if startPos > 0 {
		rp.seekMedia(startPos)
	} else {
		rp.lastAt = 0
		rp.resume = 0
	}
	volumeNow.Store(a.loudness())
	rp.paused = paused
	if rp.paused {
		rp.pauseMedia()
	} else {
		rp.playMedia(a.sound(modeRenren))
	}
}

func (a *app) rrRetryPlayback(rp *rrPlayer) {
	if rp == nil {
		return
	}
	if rp.detailErr != "" && !rp.detailLoaded {
		a.rrLoadDramaPage(rp)
		return
	}
	if rp.detail.AuthorityRestricted > 1 {
		if len(rp.detail.Trailers) > 0 && strings.TrimSpace(rp.detail.Trailers[0].URL) != "" {
			tr := rp.detail.Trailers[0]
			rp.playingTrailer = true
			rp.trailerTitle = tr.Title
			a.rrOpenPlayback(rp, rr.Playback{DramaID: rp.drama.ID, URL: tr.URL, Duration: tr.Duration}, 0, true)
			return
		}
		a.rrLoadDramaPage(rp)
		return
	}
	pos := rp.resume
	if rp.pl.vp != nil {
		pos = rp.currentPos()
	}
	epSID := rp.currentEpisodeSID()
	if epSID == "" {
		a.rrLoadDramaPage(rp)
		return
	}
	rp.releasePlayer()
	rp.autoRetried = false
	rp.errMsg = ""
	rp.errNeedLogin = false
	a.rrResolveAndPlay(rp, epSID, rp.wantQuality, pos, true)
}

func (a *app) rrSetQuality(rp *rrPlayer, q rr.QualityOption) {
	r := a.rr
	if r == nil || rp == nil {
		return
	}
	if !q.CanPlay {
		if q.CanShowLogin && !r.signedIn {
			a.toast = "登录后可切换该画质"
			a.rrOpenLogin()
			return
		}
		if q.CanShowVip && !r.account.IsVIP {
			a.toast = "该画质需人人视频 VIP 会员"
			return
		}
		a.toast = "当前账号暂不可切换该画质"
		return
	}
	if strings.EqualFold(rp.pb.Quality, q.Code) && rp.pl.vp != nil {
		return
	}
	rp.wantQuality = q.Code
	pos := rp.currentPos()
	rp.releasePlayer()
	rp.autoRetried = false
	a.toast = "清晰度：" + rrFirstNonEmpty(q.Label, rrPlayerQualityLabel(q.Code), q.Code)
	a.rrResolveAndPlay(rp, rp.currentEpisodeSID(), q.Code, pos, false)
}

func (a *app) rrToggleFavorite(rp *rrPlayer) {
	r := a.rr
	if r == nil || r.svc == nil || rp == nil || rp.drama.ID == "" || rp.favBusy {
		return
	}
	if !r.signedIn {
		a.toast = "登录后可收藏剧集"
		a.rrOpenLogin()
		return
	}
	want := !rp.detail.Favorite
	rp.favBusy = true
	dramaID := rp.drama.ID
	svc := r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		err := svc.SetFavorite(ctx, dramaID, want)
		cancel()
		a.post(func() {
			if a.rr != r || r.player != rp {
				return
			}
			rp.favBusy = false
			if err != nil {
				a.toast = "操作失败：" + rrPlayerErrorText(err)
				return
			}
			rp.detail.Favorite = want
			if r.favList != nil {
				if want {
					r.favList.reset()
				} else {
					r.favList.removeByID(dramaID)
				}
			}
			a.toast = onOff(want, "已加入追剧收藏", "已取消收藏")
		})
	}()
}

// --- Danmaku & Comments Async Loaders ---

func (a *app) rrLoadDanmaku(rp *rrPlayer, epSID string) {
	r := a.rr
	if r == nil || r.svc == nil || rp == nil || strings.TrimSpace(epSID) == "" {
		return
	}
	rp.dmGen++
	rp.dmLoading = true
	rp.dmErr = ""
	gen := rp.dmGen
	choiceOnly := rp.dmChoiceOnly
	svc := r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		items, err := svc.Danmaku(ctx, epSID, choiceOnly)
		cancel()
		if err == nil {
			items = rrPlayerNormalizeDanmaku(items)
		}
		a.post(func() {
			if a.rr != r || r.player != rp || rp.dmGen != gen {
				return
			}
			rp.dmLoading = false
			rp.dmLoaded = true
			if err != nil {
				rp.dmErr = rrPlayerErrorText(err)
				return
			}
			rp.dmErr = ""
			rp.danmaku = items
			rp.dm = dmField{}
		})
	}()
}

func (a *app) rrSetDanmakuChoice(rp *rrPlayer, choiceOnly bool) {
	if rp == nil || rp.dmChoiceOnly == choiceOnly {
		return
	}
	rp.dmChoiceOnly = choiceOnly
	rp.danmaku = nil
	rp.dm = dmField{}
	rp.dmLoaded = false
	rp.dmLoading = false
	rp.dmErr = ""
	rp.dmList = ui.ListState{}
	if epSID := rp.currentEpisodeSID(); epSID != "" {
		a.rrLoadDanmaku(rp, epSID)
	}
}

func (a *app) rrLoadComments(f *rrCommentFeed, reset bool) {
	r := a.rr
	if r == nil || r.svc == nil || f == nil || f.dramaID == "" {
		return
	}
	if reset {
		f.reset(f.dramaID, f.sort)
	}
	if f.loading || (!reset && f.loaded && !f.hasMore) {
		return
	}
	f.loading = true
	f.err = ""
	gen, dramaID, reqPage, sortMode, svc := f.gen, f.dramaID, max(1, f.page), f.sort, r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		page, err := svc.Comments(ctx, dramaID, reqPage, rrPlayerCommentRows, sortMode)
		cancel()
		a.post(func() {
			if a.rr != r || f.gen != gen {
				return
			}
			f.loading = false
			if err != nil {
				f.err = rrPlayerErrorText(err)
				return
			}
			f.loaded = true
			f.err = ""
			added := f.appendUnique(page.Items)
			f.page = reqPage + 1
			f.hasMore = page.HasMore && added > 0
			if page.Total > f.total {
				f.total = page.Total
			}
		})
	}()
}

func (a *app) rrToggleReplyThread(f *rrCommentFeed, commentID string) {
	if f == nil || commentID == "" {
		return
	}
	th := f.threads[commentID]
	if th == nil {
		th = &rrReplyThread{seen: map[string]bool{}, page: 1, hasMore: true}
		f.threads[commentID] = th
	}
	th.open = !th.open
	if th.open && !th.loaded && !th.loading {
		a.rrLoadReplies(f, commentID, th)
	}
}

func (a *app) rrLoadReplies(f *rrCommentFeed, commentID string, th *rrReplyThread) {
	r := a.rr
	if r == nil || r.svc == nil || f == nil || th == nil || commentID == "" || th.loading || (th.loaded && !th.hasMore) {
		return
	}
	th.loading = true
	th.err = ""
	gen, reqPage, svc := th.gen, max(1, th.page), r.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rrRequestTimeout)
		page, err := svc.CommentReplies(ctx, commentID, reqPage, rrPlayerCommentRows)
		cancel()
		a.post(func() {
			if a.rr != r || th.gen != gen {
				return
			}
			th.loading = false
			if err != nil {
				th.err = rrPlayerErrorText(err)
				return
			}
			th.loaded = true
			th.err = ""
			added := th.appendUnique(page.Items)
			th.page = reqPage + 1
			th.hasMore = page.HasMore && added > 0
		})
	}()
}

// --- Playback Tick (Auto-Advance, Mid-Stream Failover, Progress Checkpoint) ---

func (a *app) rrTick(rp *rrPlayer, at, dur time.Duration) {
	r := a.rr
	if r == nil || rp == nil || rp.pl.vp == nil {
		return
	}
	// The main line failing as it plays, or playing dramaLineWait with no
	// picture, gives way to the backup CDN once: 自动换线路 (#1064).
	verr := rp.pl.vp.Err()
	failed := verr != nil && !errors.Is(verr, io.EOF)
	stalled := !rp.loading && a.dramaAutoLine() && rp.watch.stalled(a.clockNow(), rp.pl.vp, rp.paused)
	if (failed || stalled) && !rp.loading && a.dramaAutoLine() && !rp.playingTrailer && rp.currentEpisodeSID() != "" {
		if !rp.autoRetried {
			rp.autoRetried = true
			pos := rp.resume
			rp.releasePlayer()
			a.rrResolveAndPlay(rp, rp.currentEpisodeSID(), rp.wantQuality, pos, true)
			rp.status = autoLineStatus("备用线路")
			return
		}
		if stalled {
			rp.releasePlayer()
			rp.errMsg = allLinesTried(2, "都没有画面")
			return
		}
	}
	if rp.seeking {
		if rp.isSeeking() {
			return
		}
		rp.seeking = false
		rp.lastAt = at
		return
	}
	if intro := a.takeDramaIntro(&rp.skip, at, dur); intro > 0 {
		rp.seekMedia(intro)
		return
	}
	if rp.paused || rp.finished {
		return
	}
	skipOutro := rp.hasNext() && rp.skip.inOutro(at, dur)
	if skipOutro || rp.ended(at, dur) {
		if skipOutro {
			a.toast = "已跳过片尾，播放下一集"
		}
		a.rrFinish(rp)
		return
	}
	rp.lastAt = at
	rp.resume = at
	a.rrCheckpoint(false)
}

func (rp *rrPlayer) hasNext() bool {
	return !rp.playingTrailer && rp.epIdx >= 0 && rp.epIdx+1 < len(rp.detail.Episodes)
}

// rrFinish ends the episode playing: the next one plays, or it stops at the
// end. Playback reaching the end calls it, and so does a seek that runs into
// the end (#739).
func (a *app) rrFinish(rp *rrPlayer) {
	r := a.rr
	rp.finished = true
	a.rrCheckpoint(true)
	if rp.hasNext() {
		nextIdx := rp.epIdx + 1
		a.post(func() {
			if a.rr == r && r.player == rp && rp.epIdx+1 == nextIdx {
				a.rrPlayEpisode(nextIdx)
			}
		})
	} else {
		rp.paused = true
		rp.pauseMedia()
	}
}

// --- 16:9 Widescreen Watch Page View ---

func (a *app) rrPlayerView(c *ui.Context, r *rrApp, pg *rrPage) {
	if r == nil {
		return
	}
	rp := r.player
	if rp == nil && pg != nil {
		rp = pg.player
		r.player = rp
	}
	if rp == nil {
		return
	}

	winW, winH := a.roomSize(c)
	if !rp.drawerInit {
		rp.drawerOpen = rp.drawerFull.start(a.theater, winW >= rrPlayerDrawerDefaultMinW)
		rp.drawerInit = true
	}
	rp.drawerFull.follow(a.theater, &rp.drawerOpen)

	below := a.commentsBelow && rp.drawerOpen // 互动面板位置 下方: the panel under the video (#325)
	if a.theater && below {
		a.theaterBelow(c, "rr-theater-below", func() { a.rrStage(c, r, rp, false) }, func() { a.rrDrawer(c, r, rp, winW-32) })
		return
	}
	if a.theater {
		ui.Row(c.Key("rr-player-row")).Grow(1).AlignItems(ui.Stretch).Children(func() {
			a.rrStage(c, r, rp, false)
			if rp.drawerOpen {
				a.theaterSide(c, "rr-theater-drawer", sideW(winW), func() { a.rrDrawer(c, r, rp, sideW(winW)) })
			}
		})
		return
	}

	inset := rrPageInset(winW)
	watchMain := func() {
		ui.Column(c.Key("rr-watch-main")).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.rrWatchHeader(c, r, rp)
			if rp.detail.AuthorityRestricted > 1 {
				a.rrRestrictedBanner(c, rp)
			}
			a.rrStage(c, r, rp, true)
			a.rrDanmakuFooterBar(c, r, rp)
			a.rrWatchToolbarAndDesc(c, rp, winH)
		})
	}
	if below {
		ui.Column(c.Key("rr-player-below")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Children(func() {
			a.belowSplit(c, "rr-below", 360, watchMain, func() { a.rrDrawer(c, r, rp, winW-2*inset) })
		})
		return
	}
	ui.Row(c.Key("rr-player-row")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Gap(18).AlignItems(ui.Stretch).Children(func() {
		watchMain()
		if rp.drawerOpen {
			a.rrDrawer(c, r, rp, sideW(winW))
		}
	})
}

func (a *app) rrWatchHeader(c *ui.Context, r *rrApp, rp *rrPlayer) {
	ui.Column(c.Key("rr-watch-head")).Padding(0, 2, 10, 2).Gap(5).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl(rrFirstNonEmpty(rp.drama.Title, rp.drama.ID))).FontSize(18.5).FontWeight(700).
				TextColor(pal.strong).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			if rp.playingTrailer {
				ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(ui.Hex("#f59e0b").Alpha(0.18)).Children(func() {
					ui.Text(c, tl(rrFirstNonEmpty(rp.trailerTitle, "预告片"))).FontSize(11.5).FontWeight(600).
						TextColor(ui.Hex("#f59e0b")).SingleLine().MaxWidth(220)
				})
			} else if ep, ok := rp.currentEpisode(); ok {
				ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(pal.accent.Alpha(0.14)).Children(func() {
					ui.Text(c, tl(rrPlayerEpisodeLabel(ep, rp.epIdx))).FontSize(11.5).FontWeight(600).
						TextColor(pal.accent).SingleLine().MaxWidth(240)
				})
			}
		})
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if rp.drama.Score != "" && rp.drama.Score != "0" && rp.drama.Score != "0.0" {
				ui.Text(c, tl("★ "+rp.drama.Score+"分")).FontSize(12).FontWeight(600).TextColor(ui.Hex("#ff9f43")).SingleLine()
			}
			if lbl := rp.drama.DramaTypeLabel(); lbl != "" {
				ui.Row(c).Height(19).PaddingX(7).Radius(4).AlignItems(ui.Center).Background(pal.pillBg).Children(func() {
					ui.Text(c, tl(lbl)).FontSize(11).TextColor(pal.muted).SingleLine()
				})
			}
			var metaParts []string
			if rp.drama.Year != "" {
				metaParts = append(metaParts, rp.drama.Year)
			}
			if rp.drama.Area != "" {
				metaParts = append(metaParts, rp.drama.Area)
			}
			if st := rrFirstNonEmpty(rp.drama.StatusText, rp.drama.SerialStatus); st != "" {
				metaParts = append(metaParts, st)
			}
			if rp.drama.PlotType != "" {
				metaParts = append(metaParts, rp.drama.PlotType)
			}
			if len(metaParts) > 0 {
				ui.Text(c, tl(strings.Join(metaParts, " · "))).FontSize(12).TextColor(pal.faint).SingleLine().Shrink(1).MinWidth(0)
			}
			if rp.drama.EnName != "" && !strings.EqualFold(rp.drama.EnName, rp.drama.Title) {
				ui.Text(c, tl(rp.drama.EnName)).FontSize(11.5).TextColor(pal.faint).SingleLine().MaxWidth(220)
			}
		})
	})
}

func (a *app) rrRestrictedBanner(c *ui.Context, rp *rrPlayer) {
	msg := "该片源在网页端受限，仅提供预告片"
	if len(rp.detail.Trailers) == 0 || strings.TrimSpace(rp.detail.Trailers[0].URL) == "" {
		msg = "该片源在网页端受限，暂无可播放预告片"
	}
	ui.Row(c.Key("rr-restricted-banner")).Margin(0, 0, 8, 0).Padding(7, 12).Gap(8).Radius(8).
		AlignItems(ui.Center).Background(ui.Hex("#f59e0b").Alpha(0.14)).Border(1, ui.Hex("#f59e0b").Alpha(0.35)).Children(func() {
		ui.Text(c, tl(msg)).FontSize(12.5).FontWeight(500).TextColor(ui.Hex("#f59e0b")).SingleLine().Grow(1)
	})
}

func (a *app) rrPreviewBadge(c *ui.Context, key string) {
	btn := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(10).Radius(13).Center().FocusRing(false).Label(tl("未登录试看5分钟，登录看完整版"))
	btn.Background(onOff(btn.Hovered(), pal.accent.Alpha(0.24), pal.accent.Alpha(0.14))).
		Border(1, pal.accent.Alpha(0.4)).Children(func() {
		ui.Text(c, tl("未登录试看5分钟 · 登录看完整版")).FontSize(11.5).FontWeight(600).TextColor(pal.accent).SingleLine()
	})
	if btn.Clicked() {
		a.rrOpenLogin()
	}
}

func (a *app) rrDanmakuFooterBar(c *ui.Context, r *rrApp, rp *rrPlayer) {
	ui.Row(c.Key("rr-dm-footer")).Height(44).Padding(0, 12, 0, 14).Gap(10).AlignItems(ui.Center).
		Radius(0, 0, 8, 8).Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		dmStat := fmt.Sprintf("已装填 %d 条弹幕", len(rp.danmaku))
		if rp.dmLoading {
			dmStat = "正在装填弹幕…"
		} else if rp.dmChoiceOnly {
			dmStat = fmt.Sprintf("精选弹幕 %d 条", len(rp.danmaku))
		}
		ui.Text(c, tl(dmStat)).FontSize(12).TextColor(pal.muted).SingleLine().Shrink(0)

		ui.Box(c).Width(1).Height(16).Background(pal.hairline)

		on := !a.dmHidden(modeRenren)
		dmToggle := ui.ButtonBase(c.Key("rr-bar-dm-toggle")).Height(26).PaddingX(8).Radius(6).Center().FocusRing(false).Label(tl("弹幕开关"))
		if on {
			dmToggle.Background(pal.accent.Alpha(0.14)).Border(1, pal.accent.Alpha(0.35))
		} else {
			dmToggle.Background(onOff(dmToggle.Hovered(), pal.hover, pal.pillBg)).Border(1, pal.hairline)
		}
		dmToggle.Children(func() {
			ui.Text(c, tl(onOff(on, "弹 开", "弹 关"))).FontSize(11.5).FontWeight(600).
				TextColor(onOff(on, pal.accent, pal.muted)).SingleLine()
		})
		if dmToggle.Clicked() {
			a.toggleDanmaku(modeRenren)
			if !a.dmHidden(modeRenren) && !rp.dmLoaded && !rp.dmLoading {
				if sid := rp.currentEpisodeSID(); sid != "" {
					a.rrLoadDanmaku(rp, sid)
				}
			}
		}

		// All / Curated (全部/精选) danmaku toggle.
		ui.Row(c.Key("rr-bar-dm-mode")).Height(26).Padding(2).Gap(2).Radius(6).
			Background(pal.pillBg).Border(1, pal.hairline).AlignItems(ui.Center).Children(func() {
			for _, m := range []struct {
				choice bool
				key    string
				label  string
			}{
				{false, "rr-dm-all", "全部弹幕"},
				{true, "rr-dm-choice", "精选弹幕"},
			} {
				active := rp.dmChoiceOnly == m.choice
				btn := ui.ButtonBase(c.Key(m.key)).Height(22).PaddingX(8).Radius(4).Center().FocusRing(false).Label(tl(m.label))
				if active {
					btn.Background(pal.accent.Alpha(0.18))
				} else if btn.Hovered() {
					btn.Background(pal.hover)
				}
				btn.Children(func() {
					ui.Text(c, tl(m.label)).FontSize(11).FontWeight(onOff(active, 600, 400)).
						TextColor(onOff(active, pal.accent, pal.muted)).SingleLine()
				})
				if btn.Clicked() {
					a.rrSetDanmakuChoice(rp, m.choice)
				}
			}
		})

		ui.Spacer(c)

		if rp.pb.FiveMinutePreview && !r.signedIn {
			a.rrPreviewBadge(c, "rr-foot-preview")
		} else if rp.playingTrailer {
			ui.Text(c, tl("预告片预览")).FontSize(11.5).TextColor(pal.faint).SingleLine()
		}
	})
}

func (a *app) rrWatchToolbarAndDesc(c *ui.Context, rp *rrPlayer, winH float32) {
	shrink := onOff[float32](a.commentsBelow && rp.drawerOpen, 1, 0) // over the panel, it gives the video room and scrolls (#325)
	ui.Scroll(c.Key("rr-watch-foot:"+rp.drama.ID)).MaxHeight(watchFootMaxHeight(winH, rp.descOpen)).Shrink(shrink).MinHeight(0).FillWidth().
		AlignItems(ui.Stretch).Padding(14, 2, 0, 2).Gap(12).TrackScroll(&rp.footScroll).Children(func() {
		intro := strings.TrimSpace(rrFirstNonEmpty(rp.detail.Intro, rp.drama.Brief))
		var text func(int) ui.Element
		if intro != "" {
			text = func(lines int) ui.Element {
				return ui.Text(c, tl(intro)).FontSize(13).LineHeight(1.5).TextColor(pal.muted).MaxLines(lines).Selectable()
			}
		}
		var more func()
		if rp.drama.Director != "" || rp.drama.Actors != "" || len(rp.drama.Tags) > 0 {
			more = func() {
				if rp.drama.Director != "" {
					ui.Text(c, tl("导演："+rp.drama.Director)).FontSize(12).TextColor(pal.faint).Selectable()
				}
				if rp.drama.Actors != "" {
					ui.Text(c, tl("主演："+rp.drama.Actors)).FontSize(12).TextColor(pal.faint).Selectable()
				}
				if len(rp.drama.Tags) > 0 {
					ui.Row(c).Gap(6).Margin(2, 0, 0, 0).Children(func() {
						for i, tag := range rp.drama.Tags[:min(8, len(rp.drama.Tags))] {
							ui.Row(c.Key(fmt.Sprintf("rr-tag:%d", i))).Height(20).PaddingX(7).Radius(4).
								AlignItems(ui.Center).Background(pal.pillBg).Children(func() {
								ui.Text(c, tl(tag)).FontSize(11).TextColor(pal.muted).SingleLine()
							})
						}
					})
				}
			}
		}
		if text != nil || more != nil {
			watchDesc(c, "rr-desc", &rp.descOpen, &rp.footScroll, text, more)
		}

		ui.Row(c.Key("rr-watch-actions")).Gap(8).AlignItems(ui.Center).Children(func() {
			favWord := onOff(rp.detail.Favorite, "已追剧", "追剧收藏")
			if watchStat(c, "rr-act-fav", iconStar, "追剧收藏", favWord, rp.detail.Favorite, rp.favBusy).Clicked() {
				a.rrToggleFavorite(rp)
			}
			if rp.detail.LikeCount > 0 {
				ui.Row(c).Gap(5).PaddingX(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconHeart).Size(16, 16).TextColor(pal.faint)
					ui.Text(c, tl(biliCount(int64(rp.detail.LikeCount)))).FontSize(13).TextColor(pal.muted).SingleLine()
				})
			}
			if len(rp.detail.Seasons) > 1 {
				if watchQuiet(c, "rr-act-seasons", iconLayers, fmt.Sprintf("共 %d 季", len(rp.detail.Seasons))).Clicked() {
					rp.drawerOpen = true
					rp.drawerTab = rrPlayerTabEpisodes
				}
			}
			ui.Spacer(c)
			if !rp.drawerOpen && openSideButton(c, "rr-open-sidebar") {
				rp.drawerOpen = true
			}
		})
	})
}

// --- 16:9 Stage, Danmaku Overlay, HUD Controls ---

func (a *app) rrStage(c *ui.Context, r *rrApp, rp *rrPlayer, attachFooter bool) {
	radius := float32(8)
	if a.theater && !rp.drawerOpen {
		radius = 0
	}
	box := ui.Box(c.Key("rr-stage")).Grow(1).MinHeight(240).Clip().Background(ui.RGB(0, 0, 0))
	if attachFooter && !a.theater {
		box.Radius(8, 8, 0, 0)
	} else {
		box.Radius(radius)
	}
	if nativePlayer(rp.pl.vp) {
		box.Background(ui.Color{})
	}

	box.Children(func() {
		picture := ui.Box(c.Key("rr-picture")).Absolute().Top(0).Left(0).Right(0).Bottom(0).HandleInput(a.videoInput(a.rrTogglePlay))

		bounds := box.Bounds()
		now := c.Now()
		px, py, over := box.PointerPosition()
		overBar := over && bounds.H > 0 && py >= bounds.H-96
		overOverlay := over && !a.clear && rp.hud.overlayHovered
		pinned := rp.paused || rp.dragging || rp.errMsg != "" ||
			rp.skip.open || rp.qualityOpen || rp.speedOpen || rp.volumeOpen || rp.subtitleOpen || rp.dmSettingsOpen || overBar || overOverlay
		wantControls, hideIn := rp.hud.want(now, px, py, over, pinned)
		a.clearStage = true
		if hideIn > 0 {
			c.After(hideIn)
		}
		alpha := box.AnimateTo("rr-controls-alpha", onOff(wantControls, float32(1), float32(0)), ui.Animation{Duration: 200 * time.Millisecond})
		if !wantControls {
			box.Cursor(ui.CursorNone)
			picture.Cursor(ui.CursorNone)
		}

		picture.Children(func() {
			if rp.pl.vp != nil {
				a.mainVideo.video(c, rp.pl.vp, false, ui.Element{}, radius).Fill().Fit(ui.Contain)
			}
			if !videoPictureReady(rp.pl.vp) && r != nil && r.img != nil && rp.drama.CoverURL != "" {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGB(0, 0, 0)).PassThrough().Children(func() {
					if bmp := r.img.get(rp.drama.CoverURL); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain).PassThrough()
					}
				})
			}
			if rp.paused && rp.pl.vp != nil && rp.errMsg == "" {
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
					ui.Icon(c, iconPlay).Size(60, 60).TextColor(white).Opacity(0.85)
				})
			}
		})

		at := rp.at()
		dur := rp.duration()
		a.rrTick(rp, at, dur)

		if !a.clear && !rp.playingTrailer && !a.dmHidden(modeRenren) {
			top, height := a.danmakuBand(rp.pl.vp, bounds)
			ui.Box(c.Key("rr-danmaku-band")).Absolute().Top(top).Left(0).Right(0).Height(height).PassThrough().Children(func() {
				a.danmakuLayer(c, "rr-danmaku-layer", !rp.paused, func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
					if overBar || rp.hud.overlayHovered || !wantControls { // a hidden cursor holds none (#889)
						pt = dmPointer{}
					}
					return a.rrFly(rp, w, h, late, pt)
				})
			})
		}
		if rp.pl.vp != nil && !rp.paused {
			c.After(500 * time.Millisecond)
		}

		a.rrStageStatusOverlay(c, rp)
		a.boostBadge(c)
		a.stageIndicator(c)
		a.drawStageClock(c, a.fullScreen(), alpha)
		subBottom := onOff(wantControls, float32(78), 28)
		a.syncAndDrawAISubtitle(c, "rr", rp.aiSubSource(), at, rp.paused, false, subBottom, bounds.H)

		if a.theater && !a.fullScreen() {
			ui.Box(c.Key("rr-theater-drag")).Absolute().Top(0).Left(0).Right(0).Height(theaterDragH).DragWindow()
		}
		overlayHovered := false
		if !a.clear && (a.theater || a.fullScreen()) {
			overlayHovered = a.rrStageTopOverlay(c, r, rp, alpha, wantControls)
		}
		rp.hud.overlayHovered = overlayHovered
		if overOverlay && !overlayHovered {
			c.After(controlsHideAfter)
		}

		a.rrControls(c, r, rp, at, dur, bounds.W, alpha, wantControls)
		if !a.clear && rp.pl.vp != nil {
			a.miniProgress(c, "rr-mini-progress", rp.at, dur, !rp.paused, alpha, pal.accent)
		}
	})
}

func (a *app) rrStageTopOverlay(c *ui.Context, r *rrApp, rp *rrPlayer, alpha float32, active bool) bool {
	if alpha <= 0.01 && !active {
		return false
	}
	padL, padR := a.windowButtonsInset(c, 16)
	row := ui.Row(c.Key("rr-stage-top")).Absolute().Top(0).Left(0).Right(0).Padding(14, padR, 28, padL).Gap(10).
		AlignItems(ui.Center).Opacity(alpha).
		Gradient(ui.RGBA(0, 0, 0, 0.56), ui.RGBA(0, 0, 0, 0), 180)
	if !active {
		row.PassThrough()
	} else if a.theater && !a.fullScreen() {
		row.DragWindow()
	}
	hovered := false
	row.Children(func() {
		if a.theater {
			back := iconButton(c.Key("rr-theater-back"), iconBack, 18, white, "退出网页全屏")
			if back.Hovered() {
				hovered = true
			}
			if back.Clicked() {
				a.setFullScreen(false)
			}
		}
		ui.Text(c, tl(rrFirstNonEmpty(rp.drama.Title, rp.drama.ID))).FontSize(15).FontWeight(700).TextColor(white).SingleLine().Shrink(1).MinWidth(0)
		if rp.playingTrailer {
			ui.Row(c).Height(24).PaddingX(9).Radius(12).AlignItems(ui.Center).Background(ui.Hex("#f59e0b").Alpha(0.28)).Children(func() {
				ui.Text(c, tl("预告片")).FontSize(12).FontWeight(600).TextColor(white).SingleLine()
			})
		} else if ep, ok := rp.currentEpisode(); ok {
			ui.Row(c).Height(24).PaddingX(9).Radius(12).AlignItems(ui.Center).Background(ui.RGBA(255, 255, 255, 0.16)).Children(func() {
				ui.Text(c, tl(rrPlayerEpisodeLabel(ep, rp.epIdx))).FontSize(12).FontWeight(600).TextColor(white).SingleLine().MaxWidth(240)
			})
		}
		ui.Spacer(c)
		if rp.pb.FiveMinutePreview && !r.signedIn {
			btn := ui.ButtonBase(c.Key("rr-stage-preview")).Height(26).PaddingX(10).Radius(13).Center().FocusRing(false).Label(tl("登录看完整版"))
			if btn.Hovered() {
				hovered = true
			}
			btn.Background(onOff(btn.Hovered(), pal.accent, pal.accent.Alpha(0.85))).Children(func() {
				ui.Text(c, tl("未登录试看5分钟 · 登录看完整版")).FontSize(11.5).FontWeight(600).TextColor(white).SingleLine()
			})
			if btn.Clicked() {
				a.rrOpenLogin()
			}
		}
	})
	return hovered
}

func (a *app) rrStageStatusOverlay(c *ui.Context, rp *rrPlayer) {
	errMsg := rp.errMsg
	if errMsg == "" && rp.pl.vp != nil && rp.pl.vp.Err() != nil && !errors.Is(rp.pl.vp.Err(), io.EOF) {
		errMsg = rp.pl.vp.Err().Error()
	}
	if errMsg == "" && rp.detailErr != "" && rp.pl.vp == nil && !rp.loading {
		errMsg = rp.detailErr
	}
	rp.pl.logShown("renren", rp.drama.ID, errMsg)
	if errMsg != "" {
		ui.Column(c.Key("rr-player-err")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Padding(24).Gap(12).
			Background(ui.RGBA(0, 0, 0, 0.68)).ZIndex(14).Children(func() {
			ui.Text(c, tl(errMsg)).FontSize(13.5).TextColor(white).MaxLines(4).TextAlign(ui.Center)
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if rp.errNeedLogin && ui.Button(c.Key("rr-err-login"), tl("登录人人视频")).Clicked() {
					a.rrOpenLogin()
				}
				if ui.Button(c.Key("rr-err-retry"), tl("重试")).Clicked() {
					a.rrRetryPlayback(rp)
				}
			})
		})
		return
	}
	if rp.seekWait.spinning(c, rp.pl.vp != nil && !rp.paused && !rp.finished, rp.currentPos()) {
		seekSpinner(c, "rr-seek-wait")
	}
	if rp.loading || (rp.detailLoading && rp.pl.vp == nil) {
		ui.Column(c.Key("rr-player-loading")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().ZIndex(13).Children(func() {
			ui.Row(c).Padding(10, 16).Radius(10).Background(ui.RGBA(0, 0, 0, 0.62)).PassThrough().Children(func() {
				ui.Text(c, tl(rrFirstNonEmpty(rp.status, "正在解析人人视频播放流…"))).FontSize(13).TextColor(white).PassThrough()
			})
		})
	}
}

const (
	rrPlayerBarDrawer = iota
	rrPlayerBarNav
	rrPlayerBarSplit    // 分屏 (#166)
	rrPlayerBarExt      // 外部播放 (#201)
	rrPlayerBarDownload // 下载这一集 (#1082)
	rrPlayerBarDanmaku
	rrPlayerBarQuality
	rrPlayerBarSkip
	rrPlayerBarSpeed
	rrPlayerBarSubtitle
	rrPlayerBarDanmakuSet
	rrPlayerBarClear
	rrPlayerBarRotate
)

const rrPlayerBarBase = 20 + 32 + 110 + 33 + 32 + 32 + 5*4 + 8

func (a *app) rrControls(c *ui.Context, r *rrApp, rp *rrPlayer, at, dur time.Duration, w, alpha float32, active bool) {
	if alpha <= 0.01 && !active {
		return
	}
	canSkip := !rp.playingTrailer
	hasMulti := len(rp.detail.Episodes) > 1 && !rp.playingTrailer
	hasQuality := len(rp.pb.Qualities) > 0 || rp.pb.Quality != ""
	winW, _ := a.roomSize(c)
	fit := a.fitFor(c, rp.pl.vp, w, rrPlayerBarBase, a.drawerPanel(&rp.drawerOpen, sideW(winW)))
	show := fitBar(w-fit.width(), rrPlayerBarBase, []float32{
		rrPlayerBarDrawer:     onOff(uiEnglish.Load(), float32(112), 61),
		rrPlayerBarSkip:       onOff(canSkip, dramaSkipWidth(), 0),
		rrPlayerBarNav:        onOff(hasMulti, float32(70), 0),
		rrPlayerBarDanmaku:    onOff(!rp.playingTrailer, onOff(uiEnglish.Load(), float32(84), 36), 0),
		rrPlayerBarQuality:    onOff(hasQuality && !rp.playingTrailer, float32(82), 0),
		rrPlayerBarSplit:      36,
		rrPlayerBarExt:        36,
		rrPlayerBarSpeed:      49,
		rrPlayerBarSubtitle:   49,
		rrPlayerBarDanmakuSet: onOff(!rp.playingTrailer, float32(34), 0),
		rrPlayerBarClear:      73,
		rrPlayerBarRotate:     onOff(a.canShowRotateButton(), float32(rotationButtonSize+4), 0),
		rrPlayerBarDownload:   onOff(!rp.playingTrailer, float32(36), 0),
	})
	col := ui.Column(c.Key("rr-controls")).Absolute().Left(0).Right(0).Bottom(0).
		Opacity(alpha).Translate(0, (1-alpha)*8).
		Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.65), 180)
	if !active {
		col.PassThrough()
	}
	col.Children(func() {
		a.rrProgress(c, rp, at, dur)
		ui.Row(c).Height(44).PaddingX(10).Gap(4).AlignItems(ui.Center).Children(func() {
			icon, label := iconPause, "暂停"
			if rp.paused {
				icon, label = iconPlay, "播放"
			}
			if iconButton(c.Key("rr-toggle"), icon, 16, white, label).Clicked() {
				a.rrTogglePlay()
			}
			if hasMulti && show[rrPlayerBarNav] {
				curIdx, total := rp.epIdx, len(rp.detail.Episodes)
				prev := iconButton(c.Key("rr-prev-ep"), iconBack, 15, onOff(curIdx > 0, white, vid.faint), "上一集")
				if curIdx <= 0 {
					prev.Disabled(true)
				} else if prev.Clicked() {
					a.rrStepEpisode(-1)
				}
				next := iconButton(c.Key("rr-next-ep"), iconNext, 15, onOff(curIdx+1 < total, white, vid.faint), "下一集")
				if curIdx+1 >= total {
					next.Disabled(true)
				} else if next.Clicked() {
					a.rrStepEpisode(1)
				}
			}

			shown := at
			if rp.dragging {
				shown = time.Duration(float64(dur) * float64(rp.dragAt))
			}
			playerClock(c, biliClock(shown), biliClock(dur)).Margin(0, 6, 0, 4)

			if !rp.playingTrailer && show[rrPlayerBarDanmaku] && chip(c.Key("rr-dm"), "弹", !a.dmHidden(modeRenren)).Label(tl(onOff(a.dmHidden(modeRenren), "开启弹幕", "关闭弹幕"))).Clicked() {
				a.toggleDanmaku(modeRenren)
				a.rrEnsureDanmaku(rp)
			}
			if !rp.playingTrailer && show[rrPlayerBarDanmakuSet] {
				a.danmakuSettingsButton(c, "rr-dm-set", &rp.dmSettingsOpen, func() {
					rp.qualityOpen, rp.speedOpen, rp.volumeOpen, rp.subtitleOpen = false, false, false, false
					rp.skip.open = false
				})
			}

			ui.Box(c).Grow(1)

			if show[rrPlayerBarClear] && toggleChip(c.Key("rr-clear"), "清屏", a.clear).Clicked() {
				a.setClear(!a.clear)
			}
			if show[rrPlayerBarSubtitle] {
				a.rrSubtitleMenu(c, rp)
			}
			if hasQuality && !rp.playingTrailer && show[rrPlayerBarQuality] {
				a.rrQualityMenu(c, r, rp)
			}
			if show[rrPlayerBarSpeed] {
				a.rrSpeedMenu(c, rp)
			}
			if canSkip {
				a.dramaSkipMenu(c, show[rrPlayerBarSkip], "rr-skip", &rp.skip, at, dur, rp.pb.OpeningLength, func() { a.rrPlayerEscape() })
			}
			a.rrVolumeButton(c, rp)
			a.fitButton(c, "rr-fit", fit)

			if show[rrPlayerBarExt] {
				a.extPlayerButton(c, "rr-ext", a.rrHandoff)
			}
			if !rp.playingTrailer && show[rrPlayerBarDownload] {
				a.rrDownloadButton(c, rp)
			}
			if show[rrPlayerBarSplit] {
				a.splitButton(c)
			}
			if iconButton(c.Key("rr-theater"), onOff(a.theater && !a.fullScreen(), iconUnfill, iconFillWindow), 16, white, onOff(a.theater && !a.fullScreen(), "退出网页全屏", "网页全屏")).Clicked() {
				a.toggleTheater()
			}
			full := a.fullScreen()
			if show[rrPlayerBarRotate] {
				a.rotateVideoButton(c)
			}
			if iconButton(c.Key("rr-full"), onOff(full, iconShrink, iconExpand), 16, white, onOff(full, "退出全屏", "全屏")).Clicked() {
				a.toggleFullScreen()
			}
			if show[rrPlayerBarDrawer] && chip(c.Key("rr-drawer-toggle"), onOff(rp.drawerOpen, "收起栏", "展开栏"), rp.drawerOpen).Label(tl("切换侧栏")).Clicked() {
				rp.drawerOpen = !rp.drawerOpen
			}
		})
	})
}

func (a *app) rrProgress(c *ui.Context, rp *rrPlayer, at, dur time.Duration) {
	bar := ui.Box(c.Key("rr-progress")).Height(18).Margin(0, 12).Cursor(ui.CursorPointer).Label(tl("进度"))
	w := bar.Bounds().W
	frac := func(x float32) float32 {
		if w <= 0 {
			return 0
		}
		return max(0, min(1, x/w))
	}
	bar.HandleInput(func(ev ui.InputEvent) bool {
		switch {
		case ev.Kind == ui.InputPointerDown && ev.Button == 0 && dur > 0 && rp.pl.vp != nil:
			rp.dragging, rp.dragAt = true, frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerMove && rp.dragging:
			rp.dragAt = frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerUp && rp.dragging:
			rp.dragging = false
			if !ev.Canceled {
				a.rrSeek(rp, time.Duration(float64(dur)*float64(frac(ev.X))))
			}
			return true
		}
		return false
	})

	f := float32(0)
	if dur > 0 {
		f = min(1, float32(at)/float32(dur))
	}
	if rp.dragging {
		f = rp.dragAt
	}
	px, _, over := bar.PointerPosition()
	hot := over || rp.dragging
	pointer := frac(px)
	if rp.dragging {
		pointer = rp.dragAt
	}
	accent := pal.accent
	bar.Draw(func(p *ui.Painter, rect ui.Rect) {
		f := f
		if rp.pl.vp != nil && !rp.dragging && dur > 0 {
			f = min(1, float32(rp.at())/float32(dur))
			if !rp.paused {
				p.AnimationFrameRate(progressFPS)
			}
		}
		h := float32(3)
		if hot {
			h = 5
		}
		y := rect.Y + rect.H/2 - h/2
		p.Fill(ui.Rect{X: rect.X - 1, Y: y - 1, W: rect.W + 2, H: h + 2}, ui.RGBA(0, 0, 0, 0.25), h/2+1)
		p.Fill(ui.Rect{X: rect.X, Y: y, W: rect.W, H: h}, ui.RGBA(255, 255, 255, 0.3), h/2)
		if hot && !rp.dragging && pointer > f {
			p.Fill(ui.Rect{X: rect.X, Y: y, W: rect.W * pointer, H: h}, ui.RGBA(255, 255, 255, 0.5), h/2)
		}
		p.Fill(ui.Rect{X: rect.X, Y: y, W: rect.W * f, H: h}, accent, h/2)
		if hot {
			const k = 13
			p.Fill(ui.Rect{X: rect.X + rect.W*f - k/2, Y: y + h/2 - k/2, W: k, H: k}, white, k/2)
		}
	})
	if hot && dur > 0 && w > 0 {
		bar.Children(func() {
			hoverAt := time.Duration(float64(dur) * float64(pointer))
			seekTip(c, nil, nil, w, pointer, hoverAt, biliClock(hoverAt)) // 人人 gives no preview frames
		})
	}
}

func (rp *rrPlayer) aiSubKey() string {
	if rp == nil || rp.drama.ID == "" {
		return ""
	}
	return "rr:" + rp.drama.ID + ":" + rp.currentEpisodeSID()
}

func (rp *rrPlayer) aiSubSource() aisub.StreamSource {
	if rp == nil || rp.drama.ID == "" {
		return aisub.StreamSource{}
	}
	return aisub.StreamSource{
		Key:      rp.aiSubKey(),
		URL:      rp.pb.URL,
		Headers:  rp.pb.Headers,
		Duration: rp.duration(),
		Media:    rp.pl.live,
	}
}

func (a *app) rrSubtitleMenu(c *ui.Context, rp *rrPlayer) {
	label := onOff(a.aiSub.on, "AI 字幕", "字幕")
	btn := chip(c.Key("rr-subtitle"), label, a.aiSub.on)
	btn.Label(tl("字幕：" + label))
	if btn.Clicked() {
		rp.subtitleOpen = !rp.subtitleOpen
		if rp.subtitleOpen {
			rp.qualityOpen, rp.speedOpen, rp.volumeOpen, rp.dmSettingsOpen = false, false, false, false
			rp.skip.open = false
		}
	}
	barMenu(c, "rr-subtitle-menu", btn, &rp.subtitleOpen, 184, func() {
		if choice(c, "关闭字幕", !a.aiSub.on).Clicked() {
			rp.subtitleOpen = false
			a.setAISubEnabled(false)
		}
		a.aiSubMenuItems(c, "rr-sub", func() { rp.subtitleOpen = false }, nil)
		a.subtitleSizeRow(c, "rr-sub-size")
	})
}

// rrFly is the bullet comments flying over rp's picture, w×h, for a frame
// late as danmakuLayer gives it.
func (a *app) rrFly(rp *rrPlayer, w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
	if rp.seeking && rp.isSeeking() {
		flying, _ := flyDanmakuArea(a, &rp.dm, rp.danmaku, func(d rr.Danmaku) dy.Danmaku {
			return dy.Danmaku{At: d.At, Text: d.Text}
		}, rp.seekTo, w, h, dmPointer{})
		return flying, seekPollEvery
	}
	rate := a.rateOf(modeRenren)
	t := rp.at() - time.Duration(float64(late)*rate)
	flying, next := flyDanmakuArea(a, &rp.dm, rp.danmaku, func(d rr.Danmaku) dy.Danmaku {
		return dy.Danmaku{At: d.At, Text: d.Text}
	}, t, w, h, pt)
	if next > 0 {
		next = time.Duration(float64(next) / rate)
	}
	return flying, next
}

// rrEnsureDanmaku loads rp's bullet comments once they are on and not
// loaded yet.
func (a *app) rrEnsureDanmaku(rp *rrPlayer) {
	if a.dmHidden(modeRenren) || rp.dmLoaded || rp.dmLoading {
		return
	}
	if sid := rp.currentEpisodeSID(); sid != "" {
		a.rrLoadDanmaku(rp, sid)
	}
}

// qualityOptions is what rp's definition menu offers: the episode's, or the
// one it plays in.
func (rp *rrPlayer) qualityOptions() []rr.QualityOption {
	if len(rp.pb.Qualities) == 0 && rp.pb.Quality != "" {
		return []rr.QualityOption{{Code: rp.pb.Quality, Label: rrPlayerActiveQualityLabel(rp.pb), CanPlay: true}}
	}
	return rp.pb.Qualities
}

// rrQualityText is opt as the menu lists it, marked where r's account needs
// a login or VIP for it.
func rrQualityText(r *rrApp, opt rr.QualityOption) string {
	disp := rrFirstNonEmpty(opt.Label, rrPlayerQualityLabel(opt.Code), opt.Code)
	if !opt.CanPlay {
		if opt.CanShowLogin && !r.signedIn && !strings.Contains(disp, "登录") {
			disp += " · 登录"
		} else if opt.CanShowVip && !r.account.IsVIP && !strings.Contains(disp, "VIP") {
			disp += " · VIP"
		}
	}
	return disp
}

func (a *app) rrQualityMenu(c *ui.Context, r *rrApp, rp *rrPlayer) {
	label := rrPlayerActiveQualityLabel(rp.pb)
	btn := chip(c.Key("rr-quality"), label, rp.pb.Quality != "")
	btn.Label(tl("清晰度：" + label))
	if btn.Clicked() {
		rp.qualityOpen = !rp.qualityOpen
		if rp.qualityOpen {
			rp.speedOpen, rp.volumeOpen, rp.subtitleOpen, rp.dmSettingsOpen = false, false, false, false
			rp.skip.open = false
		}
	}
	barMenu(c, "rr-quality-menu", btn, &rp.qualityOpen, 172, func() {
		for _, opt := range rp.qualityOptions() {
			active := opt.Code != "" && strings.EqualFold(opt.Code, rp.pb.Quality)
			if choice(c, rrQualityText(r, opt), active).Clicked() {
				rp.qualityOpen = false
				a.rrSetQuality(rp, opt)
			}
		}
	})
}

func (a *app) rrSpeedMenu(c *ui.Context, rp *rrPlayer) {
	sp := a.speedOf(modeRenren)
	label := "倍速"
	if math.Abs(sp-1) > 0.01 {
		label = strconv.FormatFloat(sp, 'f', -1, 64) + "x"
	}
	btn := chip(c.Key("rr-speed"), label, math.Abs(sp-1) > 0.01)
	btn.Label(tl("倍速：" + label))
	if btn.Clicked() {
		rp.speedOpen = !rp.speedOpen
		if rp.speedOpen {
			rp.qualityOpen, rp.volumeOpen, rp.subtitleOpen, rp.dmSettingsOpen = false, false, false, false
			rp.skip.open = false
		}
	}
	barMenu(c, "rr-speed-menu", btn, &rp.speedOpen, 84, func() {
		for _, s := range rrPlayerSpeeds {
			name := strconv.FormatFloat(s, 'f', -1, 64) + "x"
			if choice(c, name, math.Abs(s-sp) < 0.01).Clicked() {
				rp.speedOpen = false
				a.setSpeed(modeRenren, s)
			}
		}
	})
}

func (a *app) rrVolumeButton(c *ui.Context, rp *rrPlayer) {
	icon := iconVolume
	if a.muted || a.volume == 0 {
		icon = iconMuted
	}
	btn := iconButton(c.Key("rr-volume"), icon, 17, white, "音量").HandleInput(a.volumeWheel(a.nudgeVolume))
	if btn.Clicked() {
		rp.volumeOpen = !rp.volumeOpen
		if rp.volumeOpen {
			rp.qualityOpen, rp.speedOpen, rp.subtitleOpen, rp.dmSettingsOpen = false, false, false, false
			rp.skip.open = false
		}
	}
	a.volumeMenu(c, "rr-volume-menu", btn, &rp.volumeOpen, a.nudgeVolume, func() {
		if v, ok := a.volumeControl(c, "rr-volume", "音量大小", a.loudness(), new(bool)); ok {
			a.setVolume(v, false)
		}
		m := iconButton(c.Key("rr-mute"), onOff(a.muted, iconMuted, iconVolume), 15, vid.text, onOff(a.muted, "取消静音", "静音")).AlignSelf(ui.Center)
		if m.Clicked() {
			if a.volume == 0 {
				a.volume = 0.5
			}
			a.setVolume(a.volume, !a.muted)
		}
	}, nil)
}

// --- Right Drawer (4 Tabs: 选集 / 评论 / 弹幕 / 推荐) ---

func (a *app) rrDrawer(c *ui.Context, r *rrApp, rp *rrPlayer, width float32) {
	rp.drawerW = width
	a.panelWidth(ui.Column(c.Key("rr-drawer")), width).MinHeight(0).Radius(12).Clip().
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		// Drama summary header card.
		ui.Row(c.Key("rr-drawer-head")).Padding(12, 12, 12, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			if rp.drama.CoverURL != "" {
				ui.Box(c).Size(44, 58).Radius(6).Clip().Background(pal.well).Shrink(0).Children(func() {
					if r != nil && r.img != nil {
						if bmp := r.img.getSized(rp.drama.CoverURL, thumbEdge); bmp != nil {
							ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
						}
					}
				})
			}
			ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(rrFirstNonEmpty(rp.drama.Title, rp.drama.ID))).FontSize(14).FontWeight(700).TextColor(pal.strong).SingleLine()
				var meta []string
				if rp.drama.Score != "" && rp.drama.Score != "0" && rp.drama.Score != "0.0" {
					meta = append(meta, "★ "+rp.drama.Score)
				}
				if st := rrFirstNonEmpty(rp.drama.StatusText, rp.drama.SerialStatus, rp.drama.Area); st != "" {
					meta = append(meta, st)
				}
				if len(meta) > 0 {
					ui.Text(c, tl(strings.Join(meta, " · "))).FontSize(12).TextColor(pal.muted).SingleLine()
				}
			})
			if iconButton(c.Key("rr-drawer-close"), iconClose, 14, pal.muted, "收起侧栏").Clicked() {
				rp.drawerOpen = false
			}
		})

		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)

		ui.Column(c.Key("rr-drawer-main")).Grow(1).MinHeight(0).Children(func() {
			epLbl := "选集"
			if len(rp.detail.Episodes) > 0 {
				epLbl = fmt.Sprintf("选集 %d", len(rp.detail.Episodes))
			}
			cmLbl := "评论"
			if rp.comments != nil && rp.comments.total > 0 {
				cmLbl = "评论 " + biliCount(int64(rp.comments.total))
			}
			dmLbl := "弹幕"
			if len(rp.danmaku) > 0 {
				dmLbl = "弹幕 " + biliCount(int64(len(rp.danmaku)))
			}
			tabs := []struct {
				idx   int
				key   string
				label string
			}{
				{rrPlayerTabEpisodes, "ep", epLbl},
				{rrPlayerTabComments, "cm", cmLbl},
				{rrPlayerTabDanmaku, "dm", dmLbl},
				{rrPlayerTabRecommend, "rec", "推荐"},
			}
			if a.subPanel.sidebar {
				tabs = append(tabs, struct {
					idx        int
					key, label string
				}{subPanelTab, "subs", "字幕"})
			} else if rp.drawerTab == subPanelTab {
				rp.drawerTab = rrPlayerTabComments
			}
			pick := func(idx int) {
				rp.drawerTab = idx
				switch idx {
				case rrPlayerTabComments:
					if rp.comments != nil && !rp.comments.loaded && !rp.comments.loading {
						a.rrLoadComments(rp.comments, false)
					}
				case rrPlayerTabDanmaku:
					if !rp.dmLoaded && !rp.dmLoading {
						if sid := rp.currentEpisodeSID(); sid != "" {
							a.rrLoadDanmaku(rp, sid)
						}
					}
				case rrPlayerTabRecommend:
					if !rp.recLoaded && !rp.recLoading {
						a.rrLoadRecommend(rp)
					}
				}
			}
			ids := make([]int, len(tabs))
			for i, tb := range tabs {
				ids[i] = tb.idx
			}
			panelTabKeys(a, c, ids, rp.drawerTab, pick)
			ui.Row(c.Key("rr-drawer-tabs")).Height(42).PaddingX(14).Gap(16).AlignItems(ui.Center).Children(func() {
				for _, tb := range tabs {
					if a.rrUnderlineTab(c, "rr-dtab:"+tb.key, tb.label, rp.drawerTab == tb.idx) {
						pick(tb.idx)
					}
				}
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.hairline)

			switch rp.drawerTab {
			case rrPlayerTabEpisodes:
				a.rrEpisodesDrawerBody(c, rp)
			case rrPlayerTabDanmaku:
				a.rrDanmakuDrawerBody(c, rp)
			case rrPlayerTabRecommend:
				a.rrRecommendDrawerBody(c, r, rp)
			case subPanelTab:
				a.subtitlePanel(c, "rr-subs")
			default:
				a.rrCommentsDrawerBody(c, r, rp)
			}
		})
	})
}

func (a *app) rrEpisodesDrawerBody(c *ui.Context, rp *rrPlayer) {
	// Multi-season switcher pills when the series spans sibling seasons.
	if len(rp.detail.Seasons) > 1 {
		ui.Column(c.Key("rr-seasons-box")).Padding(10, 14, 8, 14).Gap(6).Children(func() {
			ui.Text(c, tl("剧集季数")).FontSize(11.5).FontWeight(600).TextColor(pal.faint)
			ui.Row(c.Key("rr-seasons-wrap")).Wrap().Gap(6).Children(func() {
				for i, sn := range rp.detail.Seasons {
					active := sn.DramaID == rp.drama.ID
					lbl := rrFirstNonEmpty(sn.Label, sn.Title, fmt.Sprintf("第%d季", i+1))
					btn := ui.ButtonBase(c.Key(fmt.Sprintf("rrsn:%d:%s", i, sn.DramaID))).Height(28).PaddingX(10).Radius(6).
						Center().FocusRing(false).Label(tl(lbl))
					switch {
					case active:
						btn.Background(pal.accent.Alpha(0.16)).Border(1, pal.accent.Alpha(0.45))
					case btn.Hovered():
						btn.Background(pal.pillHoverBg).Border(1, pal.cardBorder)
					default:
						btn.Background(pal.pillBg).Border(1, pal.cardBorder)
					}
					btn.Children(func() {
						ui.Text(c, tl(lbl)).FontSize(12).FontWeight(onOff(active, 600, 400)).
							TextColor(onOff(active, pal.accent, pal.text)).SingleLine().MaxWidth(150)
					})
					if btn.Clicked() && !active && sn.DramaID != "" {
						a.rrOpenDrama(rr.Drama{
							ID:        sn.DramaID,
							Title:     rrFirstNonEmpty(sn.Title, sn.Label, rp.drama.Title),
							CoverURL:  rrFirstNonEmpty(sn.CoverURL, rp.drama.CoverURL),
							DramaType: rrFirstNonEmpty(sn.DramaType, rp.drama.DramaType),
						})
					}
				}
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
	}

	eps := rp.detail.Episodes
	if len(eps) == 0 {
		ui.Column(c.Key("rr-ep-empty")).Grow(1).Center().Padding(20).Gap(10).Children(func() {
			switch {
			case rp.detailLoading:
				ui.Text(c, tl("正在加载剧集列表…")).FontSize(12.5).TextColor(pal.faint)
			case rp.detailErr != "":
				a.rrErrorBanner(c, "ep", rp.detailErr, func() { a.rrLoadDramaPage(rp) })
			default:
				ui.Text(c, tl("暂无分集信息")).FontSize(12.5).TextColor(pal.faint)
			}
		})
		return
	}

	if !rp.epGridInit {
		rp.epGridMode = len(eps) > 12
		rp.epGridInit = true
	}

	nGroups := (len(eps) + rrPlayerEpisodeGroupSize - 1) / rrPlayerEpisodeGroupSize
	if rp.epGroup >= nGroups {
		rp.epGroup = max(0, nGroups-1)
	}

	// Header row: episode progress + Locate + Grid/List toggle.
	ui.Row(c.Key("rr-ep-head")).Padding(10, 14, 6, 14).Gap(6).AlignItems(ui.Center).Children(func() {
		headTxt := fmt.Sprintf("选集（%d/%d）", max(1, rp.epIdx+1), len(eps))
		ui.Text(c, tl(headTxt)).FontSize(12).FontWeight(600).TextColor(pal.faint).Grow(1).SingleLine()
		if rp.epIdx >= 0 && (rp.epGroup != rp.epIdx/rrPlayerEpisodeGroupSize || rp.epIdx > 0) {
			loc := ui.ButtonBase(c.Key("rr-ep-locate")).Height(22).PaddingX(7).Radius(5).Center().FocusRing(false).Label(tl("定位当前集"))
			loc.Background(onOff(loc.Hovered(), pal.pillHoverBg, pal.pillBg)).Children(func() {
				ui.Text(c, tl("定位")).FontSize(11).TextColor(pal.muted).SingleLine()
			})
			if loc.Clicked() {
				rp.epGroup = rp.epIdx / rrPlayerEpisodeGroupSize
				relIdx := rp.epIdx - rp.epGroup*rrPlayerEpisodeGroupSize
				row := relIdx
				if rp.epGridMode {
					row = relIdx / 5
				}
				rp.partsList.ScrollTo(row, ui.Center)
			}
		}
		modeBtn := ui.ButtonBase(c.Key("rr-ep-mode")).Height(22).PaddingX(8).Radius(5).Center().FocusRing(false).Label(tl("切换视图"))
		modeBtn.Background(onOff(modeBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).Children(func() {
			ui.Text(c, tl(onOff(rp.epGridMode, "列表", "网格"))).FontSize(11).FontWeight(500).TextColor(pal.muted).SingleLine()
		})
		if modeBtn.Clicked() {
			rp.epGridMode = !rp.epGridMode
			rp.partsList = ui.ListState{}
		}
	})

	// Episode range pills when > 30 episodes.
	if nGroups > 1 {
		ui.Row(c.Key("rr-ep-groups")).Wrap().Padding(0, 14, 6, 14).Gap(6).Children(func() {
			for g := range nGroups {
				from := g*rrPlayerEpisodeGroupSize + 1
				to := min((g+1)*rrPlayerEpisodeGroupSize, len(eps))
				active := g == rp.epGroup
				lbl := fmt.Sprintf("%d-%d", from, to)
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("rrgrp:%d", g))).Height(24).PaddingX(8).Radius(5).
					Center().FocusRing(false).Label(tl(lbl))
				if active {
					btn.Background(pal.accent.Alpha(0.16)).Border(1, pal.accent.Alpha(0.4))
				} else {
					btn.Background(onOff(btn.Hovered(), pal.pillHoverBg, pal.pillBg))
				}
				btn.Children(func() {
					ui.Text(c, tl(lbl)).FontSize(11.5).FontWeight(onOff(active, 600, 400)).
						TextColor(onOff(active, pal.accent, pal.muted)).SingleLine()
				})
				if btn.Clicked() {
					rp.epGroup = g
					rp.partsList = ui.ListState{}
				}
			}
		})
	}

	groupStart := rp.epGroup * rrPlayerEpisodeGroupSize
	groupEnd := min(groupStart+rrPlayerEpisodeGroupSize, len(eps))
	sliceEps := eps[groupStart:groupEnd]

	if rp.epGridMode {
		const cols = 5
		nRows := (len(sliceEps) + cols - 1) / cols
		rp.partsList.KeepOffset = true
		rp.partsList.Key = func(row int) any { return fmt.Sprintf("g%d:%d", rp.epGroup, row) }
		ui.List(c.Key(fmt.Sprintf("rr-ep-grid:%s:%d", rp.drama.ID, rp.epGroup)), &rp.partsList, nRows, func(row int) {
			rowStart := row * cols
			ui.Row(c).Padding(4, 14).Gap(8).AlignItems(ui.Center).Children(func() {
				for j := range cols {
					rel := rowStart + j
					if rel >= len(sliceEps) {
						ui.Box(c).Grow(1).Basis(0).MinWidth(0)
						continue
					}
					idx := groupStart + rel
					ep := sliceEps[rel]
					active := idx == rp.epIdx && !rp.playingTrailer
					vip := rrPlayerIsVIPFee(ep.FeeMode)
					shortNum := rrPlayerEpisodeShort(ep, idx)
					cell := ui.ButtonBase(c.Key(fmt.Sprintf("rrepg:%d:%s", idx, rrFirstNonEmpty(ep.SID, ep.ID)))).
						Height(42).Radius(6).Clip().Grow(1).Basis(0).MinWidth(0).Center().FocusRing(false).
						Label(tl(rrPlayerEpisodeLabel(ep, idx)))
					switch {
					case active:
						cell.Background(pal.accent)
					case cell.Hovered():
						cell.Background(pal.pillHoverBg).Border(1, pal.accent.Alpha(0.45))
					default:
						cell.Background(pal.pillBg).Border(1, pal.cardBorder)
					}
					cell.Children(func() {
						num := ui.Text(c, tl(shortNum)).FontSize(12).FontWeight(onOff(active, 700, 500)).
							TextColor(onOff(active, white, pal.text)).SingleLine()
						if vip {
							num.Padding(6, 0, 0, 0)
							ui.Box(c).Absolute().Top(0).Right(0).Padding(1, 3).Radius(0, 6, 0, 4).
								Background(onOff(active, ui.RGBA(0, 0, 0, 0.28), ui.Hex("#f59e0b"))).Children(func() {
								ui.Text(c, "VIP").FontSize(8).FontWeight(700).TextColor(white).SingleLine()
							})
						}
					})
					if cell.Clicked() && !active {
						a.rrPlayEpisode(idx)
					}
				}
			})
		}).Grow(1).Padding(2, 0, 12, 0)
		return
	}

	rp.partsList.KeepOffset = true
	rp.partsList.Key = func(row int) any {
		ep := sliceEps[row]
		return fmt.Sprintf("l%d:%s", groupStart+row, rrFirstNonEmpty(ep.SID, ep.ID))
	}
	ui.List(c.Key(fmt.Sprintf("rr-ep-list:%s:%d", rp.drama.ID, rp.epGroup)), &rp.partsList, len(sliceEps), func(row int) {
		idx := groupStart + row
		ep := sliceEps[row]
		active := idx == rp.epIdx && !rp.playingTrailer
		vip := rrPlayerIsVIPFee(ep.FeeMode)
		title := rrPlayerEpisodeLabel(ep, idx)
		btn := ui.ButtonBase(c.Key(fmt.Sprintf("rrepl:%d:%s", idx, rrFirstNonEmpty(ep.SID, ep.ID)))).
			Row().FillWidth().Padding(9, 12).Gap(8).Radius(8).AlignItems(ui.Center).Justify(ui.Start).
			FocusRing(false).Label(tl(title))
		switch {
		case active:
			btn.Background(pal.accent.Alpha(0.12))
		case btn.Hovered():
			btn.Background(pal.hover)
		}
		btn.Children(func() {
			tc := pal.text
			if active {
				tc = pal.accent
			} else if btn.Hovered() {
				tc = pal.strong
			}
			ui.Text(c, tl(title)).FontSize(13.5).FontWeight(onOff(active, 600, 400)).TextColor(tc).
				SingleLine().Grow(1).Shrink(1).MinWidth(0)
			if vip {
				ui.Row(c).Height(18).PaddingX(5).Radius(4).AlignItems(ui.Center).Background(ui.Hex("#f59e0b").Alpha(0.18)).Children(func() {
					ui.Text(c, "VIP").FontSize(10).FontWeight(700).TextColor(ui.Hex("#f59e0b")).SingleLine()
				})
			}
			if active {
				ui.Text(c, tl("正在播放")).FontSize(11.5).FontWeight(600).TextColor(pal.accent).SingleLine()
			}
		})
		if btn.Clicked() && !active {
			a.rrPlayEpisode(idx)
		}
	}).Grow(1).Padding(4, 8, 12, 8)
}

func (a *app) rrCommentsDrawerBody(c *ui.Context, r *rrApp, rp *rrPlayer) {
	f := rp.comments
	if f == nil {
		return
	}
	ui.Row(c.Key("rr-cm-sort")).Height(36).PaddingX(16).Gap(14).AlignItems(ui.Center).Children(func() {
		for _, s := range []struct {
			mode       string
			key, label string
		}{{"likeCount", "rrcm-hot", "热门"}, {"createTime", "rrcm-new", "最新"}} {
			on := f.sort == s.mode
			btn := ui.ButtonBase(c.Key(s.key)).Height(28).Center().FocusRing(false).Label(tl(s.label))
			tc := pal.faint
			if on {
				tc = pal.strong
			} else if btn.Hovered() {
				tc = pal.text
			}
			btn.Children(func() {
				ui.Text(c, tl(s.label)).FontSize(13.5).FontWeight(onOff(on, 600, 500)).TextColor(tc).SingleLine()
			})
			if btn.Clicked() && !on {
				f.sort = s.mode
				a.rrLoadComments(f, true)
			}
		}
	})

	if f.err != "" && len(f.items) == 0 {
		ui.Column(c.Key("rr-cm-err")).Grow(1).Padding(12, 14).Children(func() {
			a.rrErrorBanner(c, "comments", f.err, func() {
				a.rrLoadComments(f, true)
			})
		})
		return
	}

	nItems := len(f.items)
	totalRows := nItems + 1
	f.list.KeepOffset = true
	f.list.Key = func(row int) any {
		if row == nItems {
			return "rrcm-foot"
		}
		return rrFirstNonEmpty(f.items[row].ID, fmt.Sprintf("rrcm:%d", row))
	}

	ui.List(c.Key(fmt.Sprintf("rr-cm-list:%s:%s", f.dramaID, f.sort)), &f.list, totalRows, func(row int) {
		if row >= nItems-2 && f.hasMore && !f.loading && f.err == "" {
			a.rrLoadComments(f, false)
		}
		if row == nItems {
			ui.Column(c.Key("rrcm-foot")).Padding(12, 14, 20, 14).AlignItems(ui.Center).Gap(6).Children(func() {
				switch {
				case f.loading:
					ui.Text(c, tl("正在加载评论…")).FontSize(12).TextColor(pal.faint)
				case f.err != "":
					a.rrErrorBanner(c, "comments-more", f.err, func() { a.rrLoadComments(f, false) })
				case f.loaded && nItems == 0 && rp.detail.CommentRestricted:
					ui.Text(c, tl("该剧集评论区暂未开放")).FontSize(12).TextColor(pal.faint)
				case f.loaded && nItems == 0:
					ui.Text(c, tl("暂无评论")).FontSize(12).TextColor(pal.faint)
				case f.loaded && !f.hasMore:
					ui.Text(c, tl("没有更多评论了")).FontSize(11.5).TextColor(pal.faint)
				}
			})
			return
		}
		a.rrCommentItem(c, r, f, f.items[row], row)
	}).Grow(1)
}

func (a *app) rrCommentItem(c *ui.Context, r *rrApp, f *rrCommentFeed, cm rr.Comment, idx int) {
	cmKey := rrFirstNonEmpty(cm.ID, fmt.Sprintf("%d", idx))
	ui.Column(c.Key("rrcm:"+cmKey)).Padding(14, cmPadX, 0, cmPadX).Children(func() {
		ui.Row(c).Gap(cmGap).AlignItems(ui.Start).Children(func() {
			a.rrAvatar(c, r, cm.Avatar, rrFirstNonEmpty(cm.Author, "人人网友"), cmAvatar)
			ui.Column(c).Gap(6).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(rrFirstNonEmpty(cm.Author, "人人网友"))).FontSize(cmText - 2).FontWeight(600).
					TextColor(pal.muted).SingleLine()
				a.rrCommentBodyText(c, f, cmKey, cm.Content, cmText)
				a.rrCommentMetaRow(c, cm)
				a.rrCommentReplies(c, r, f, cm)
			})
		})
		ui.Box(c).Height(1).Background(pal.hairline).Margin(14, 0, 0, cmAvatar+cmGap)
	})
}

func (a *app) rrCommentBodyText(c *ui.Context, f *rrCommentFeed, cmKey, content string, size float32) {
	if strings.TrimSpace(content) == "" {
		return
	}
	long := biliCommentLong(content)
	folded := long && !f.unfolded[cmKey]
	lines := 0
	if folded {
		lines = biliFoldLines
	}
	ui.Text(c, tl(content)).FontSize(size).LineHeight(cmLineHeight).TextColor(pal.text).MaxLines(lines).Selectable()
	if long && biliTextButton(c, "rrcm-fold:"+cmKey, onOff(folded, "展开", "收起")) {
		if f.unfolded == nil {
			f.unfolded = map[string]bool{}
		}
		f.unfolded[cmKey] = folded
	}
}

func (a *app) rrCommentMetaRow(c *ui.Context, cm rr.Comment) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		when := ""
		if !cm.CreatedAt.IsZero() {
			when = ago(cm.CreatedAt, time.Now())
		}
		ui.Text(c, tl(when)).FontSize(cmSmall).TextColor(pal.faint).SingleLine().Grow(1).Shrink(1).MinWidth(0)
		if cm.Likes > 0 {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, onOff(cm.Liked, iconHeartFill, iconHeart)).Size(13, 13).TextColor(onOff(cm.Liked, pal.accent, pal.faint))
				ui.Text(c, tl(biliCount(int64(cm.Likes)))).FontSize(cmSmall).TextColor(onOff(cm.Liked, pal.accent, pal.faint)).SingleLine()
			})
		}
	})
}

func (a *app) rrCommentReplies(c *ui.Context, r *rrApp, f *rrCommentFeed, cm rr.Comment) {
	if cm.ID == "" && len(cm.Replies) == 0 {
		return
	}
	th := f.threads[cm.ID]
	open := th != nil && th.open
	subs := cm.Replies
	if open && len(th.items) > 0 {
		subs = th.items
	}
	more := !open && cm.ReplyCount > len(subs)
	if len(subs) == 0 && !open {
		if more && cm.ID != "" && biliTextButton(c, "rrcm-rep:"+cm.ID, fmt.Sprintf("共 %d 条回复 ›", cm.ReplyCount)) {
			a.rrToggleReplyThread(f, cm.ID)
		}
		return
	}
	ui.Column(c.Key("rrcm-th:"+cm.ID)).Margin(4, 0, 0, 0).Padding(10, 12, 8, 12).Gap(10).Radius(8).
		Background(pal.hover).Children(func() {
		for i, sub := range subs {
			subKey := rrFirstNonEmpty(sub.ID, fmt.Sprintf("%s:%d", cm.ID, i))
			ui.Row(c.Key("rrcr:" + subKey)).Gap(10).AlignItems(ui.Start).Children(func() {
				a.rrAvatar(c, r, sub.Avatar, rrFirstNonEmpty(sub.Author, "人人网友"), cmReplyAvatar)
				ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(rrFirstNonEmpty(sub.Author, "人人网友"))).FontSize(cmReplyText - 2).FontWeight(600).
						TextColor(pal.muted).SingleLine()
					a.rrCommentBodyText(c, f, "r:"+subKey, sub.Content, cmReplyText)
					a.rrCommentMetaRow(c, sub)
				})
			})
		}
		row := ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			switch {
			case open && th.loading:
				ui.Text(c, tl("正在加载回复…")).FontSize(cmLink).TextColor(pal.faint)
			case open && th.err != "":
				ui.Text(c, tl(th.err)).FontSize(cmLink).TextColor(pal.accent).Shrink(1)
				if biliTextButton(c, "rrcm-retry:"+cm.ID, "重试") {
					a.rrLoadReplies(f, cm.ID, th)
				}
			case open && th.hasMore:
				if biliTextButton(c, "rrcm-more:"+cm.ID, "加载更多回复") {
					a.rrLoadReplies(f, cm.ID, th)
				}
			}
			if (more || open) && cm.ID != "" {
				lbl := fmt.Sprintf("共 %d 条回复 ›", max(cm.ReplyCount, len(subs)))
				if open {
					lbl = "收起回复"
				}
				if biliTextButton(c, "rrcm-rep:"+cm.ID, lbl) {
					a.rrToggleReplyThread(f, cm.ID)
				}
			}
		})
		if open {
			th.auto.load(c, row, len(th.items), th.hasMore && !th.loading && th.err == "", func() { a.rrLoadReplies(f, cm.ID, th) })
		}
	})
}

func (a *app) rrDanmakuDrawerBody(c *ui.Context, rp *rrPlayer) {
	// Header: loaded count + All / Curated (全部/精选) switcher.
	ui.Row(c.Key("rr-dm-head")).Height(40).PaddingX(14).Gap(8).AlignItems(ui.Center).Children(func() {
		lbl := fmt.Sprintf("共 %d 条弹幕", len(rp.danmaku))
		if rp.dmLoading {
			lbl = "正在加载弹幕…"
		}
		ui.Text(c, tl(lbl)).FontSize(12).FontWeight(600).TextColor(pal.faint).Grow(1).SingleLine()

		ui.Row(c.Key("rr-dm-seg")).Height(26).Padding(2).Gap(2).Radius(6).
			Background(pal.pillBg).Border(1, pal.hairline).AlignItems(ui.Center).Children(func() {
			for _, m := range []struct {
				choice bool
				key    string
				label  string
			}{
				{false, "rr-dmtab-all", "全部"},
				{true, "rr-dmtab-choice", "精选"},
			} {
				active := rp.dmChoiceOnly == m.choice
				btn := ui.ButtonBase(c.Key(m.key)).Height(22).PaddingX(8).Radius(4).Center().FocusRing(false).Label(tl(m.label))
				if active {
					btn.Background(pal.accent.Alpha(0.18))
				} else if btn.Hovered() {
					btn.Background(pal.hover)
				}
				btn.Children(func() {
					ui.Text(c, tl(m.label)).FontSize(11.5).FontWeight(onOff(active, 600, 400)).
						TextColor(onOff(active, pal.accent, pal.muted)).SingleLine()
				})
				if btn.Clicked() {
					a.rrSetDanmakuChoice(rp, m.choice)
				}
			}
		})
	})
	ui.Box(c).FillWidth().Height(1).Background(pal.hairline)

	if rp.dmErr != "" && len(rp.danmaku) == 0 {
		ui.Column(c.Key("rr-dm-err")).Grow(1).Padding(14).Children(func() {
			a.rrErrorBanner(c, "danmaku", rp.dmErr, func() {
				if sid := rp.currentEpisodeSID(); sid != "" {
					a.rrLoadDanmaku(rp, sid)
				}
			})
		})
		return
	}

	if len(rp.danmaku) == 0 {
		ui.Column(c.Key("rr-dm-empty")).Grow(1).Center().Padding(20).Children(func() {
			msg := onOff(rp.dmChoiceOnly, "本集暂无精选弹幕", "本集暂无弹幕")
			if rp.dmLoading {
				msg = "正在加载弹幕…"
			}
			ui.Text(c, tl(msg)).FontSize(12.5).TextColor(pal.faint)
		})
		return
	}

	at := rp.currentPos()
	rp.dmList.KeepOffset = true
	rp.dmList.Key = func(row int) any {
		d := rp.danmaku[row]
		if d.ID != "" {
			return d.ID
		}
		return fmt.Sprintf("%d:%d", row, d.At.Milliseconds())
	}
	a.scrollables.addList(&rp.dmList)
	ui.List(c.Key("rr-dm-list"), &rp.dmList, len(rp.danmaku), func(row int) {
		d := rp.danmaku[row]
		near := at > 0 && d.At >= at-2*time.Second && d.At <= at+3*time.Second
		itemBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rrdm:%d", row))).Row().Padding(6, 12).Gap(10).
			AlignItems(ui.Start).FocusRing(false).Label(fmt.Sprintf("%s %s", biliClock(d.At), d.Text))
		switch {
		case itemBtn.Hovered():
			itemBtn.Background(pal.hover)
		case near:
			itemBtn.Background(pal.accent.Alpha(0.08))
		}
		itemBtn.Children(func() {
			ui.Text(c, tl(biliClock(d.At))).FontSize(11).FontWeight(500).
				TextColor(onOff(near, pal.accent, pal.faint)).Width(42).SingleLine()
			ui.Text(c, tl(d.Text)).FontSize(12).TextColor(onOff(near, pal.strong, pal.text)).
				MaxLines(2).Grow(1).Shrink(1).MinWidth(0)
		})
		if itemBtn.Clicked() {
			a.rrSeek(rp, d.At)
		}
	}).Grow(1).Padding(4, 8, 8, 8)
}

func (a *app) rrRecommendDrawerBody(c *ui.Context, r *rrApp, rp *rrPlayer) {
	if rp.recErr != "" && len(rp.recItems) == 0 {
		ui.Column(c.Key("rr-rec-err")).Grow(1).Padding(14).Children(func() {
			a.rrErrorBanner(c, "rec", rp.recErr, func() {
				a.rrLoadRecommend(rp)
			})
		})
		return
	}
	if len(rp.recItems) == 0 {
		ui.Column(c.Key("rr-rec-empty")).Grow(1).Center().Padding(20).Children(func() {
			msg := "暂无相关推荐"
			if rp.recLoading {
				msg = "正在加载相关推荐…"
			}
			ui.Text(c, tl(msg)).FontSize(12.5).TextColor(pal.faint)
		})
		return
	}
	rp.recList.KeepOffset = true
	rp.recList.Key = func(row int) any { return rp.recItems[row].ID }
	ui.List(c.Key("rr-rec-list"), &rp.recList, len(rp.recItems), func(row int) {
		d := rp.recItems[row]
		var cover *ui.Bitmap
		if r != nil && r.img != nil && d.CoverURL != "" {
			cover = r.img.getSized(d.CoverURL, thumbEdge)
		}
		badge := ""
		if d.Score != "" && d.Score != "0" && d.Score != "0.0" {
			badge = d.Score + "分"
		} else if d.CornerMark != "" {
			badge = d.CornerMark
		}
		if sideRow(c, "rrrec:"+d.ID, rrFirstNonEmpty(d.Title, d.ID), d.CoverURL != "", cover, badge, rp.drawerW, false, func() {
			var parts []string
			if lbl := d.DramaTypeLabel(); lbl != "" {
				parts = append(parts, lbl)
			}
			if d.Year != "" {
				parts = append(parts, d.Year)
			}
			if d.Area != "" {
				parts = append(parts, d.Area)
			}
			if len(parts) > 0 {
				ui.Text(c, tl(strings.Join(parts, " · "))).FontSize(12).TextColor(pal.faint).SingleLine()
			}
			if st := rrFirstNonEmpty(d.StatusText, d.SerialStatus, d.Subtitle); st != "" {
				ui.Text(c, tl(st)).FontSize(11.5).TextColor(pal.faint).SingleLine()
			}
		}).Clicked() {
			a.rrOpenDrama(d)
		}
	}).Grow(1).Padding(4, 8, 12, 8)
}

// --- Pure Domain Helpers ---

func rrPlayerMergeHeaders(base, extra map[string]string) map[string]string {
	out := map[string]string{
		"Referer":    rr.DefaultWebReferer,
		"User-Agent": rr.DefaultUserAgent,
	}
	for k, v := range base {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	for k, v := range extra {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	if strings.TrimSpace(out["Referer"]) == "" {
		out["Referer"] = rr.DefaultWebReferer
	}
	return out
}

func rrPlayerPickEpisodeIndex(eps []rr.Episode, wantSID string, wantNo int, initial *rr.Playback) int {
	if len(eps) == 0 {
		return -1
	}
	if wantSID != "" {
		for i, ep := range eps {
			if strings.EqualFold(strings.TrimSpace(ep.SID), wantSID) || strings.EqualFold(strings.TrimSpace(ep.ID), wantSID) {
				return i
			}
		}
	}
	if wantNo > 0 {
		for i, ep := range eps {
			if ep.EpisodeNo == wantNo {
				return i
			}
		}
		if wantNo >= 1 && wantNo <= len(eps) {
			return wantNo - 1
		}
	}
	if initial != nil && strings.TrimSpace(initial.EpisodeSID) != "" {
		initSID := strings.TrimSpace(initial.EpisodeSID)
		for i, ep := range eps {
			if strings.EqualFold(strings.TrimSpace(ep.SID), initSID) || strings.EqualFold(strings.TrimSpace(ep.ID), initSID) {
				return i
			}
		}
	}
	return 0
}

func rrPlayerNormalizeDanmaku(items []rr.Danmaku) []rr.Danmaku {
	out := make([]rr.Danmaku, 0, len(items))
	for _, d := range items {
		text := strings.TrimSpace(d.Text)
		if text == "" {
			continue
		}
		d.Text = text
		if d.At < 0 {
			d.At = 0
		}
		out = append(out, d)
	}
	slices.SortStableFunc(out, func(a, b rr.Danmaku) int {
		return cmp.Compare(a.At, b.At)
	})
	return out
}

func rrPlayerQualityLabel(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "SD":
		return "标清"
	case "HD":
		return "高清"
	case "AI_OD":
		return "超清"
	case "AI4K":
		return "4K"
	default:
		return strings.TrimSpace(code)
	}
}

func rrPlayerActiveQualityLabel(pb rr.Playback) string {
	for _, q := range pb.Qualities {
		if q.Code != "" && strings.EqualFold(q.Code, pb.Quality) && strings.TrimSpace(q.Label) != "" {
			return q.Label
		}
	}
	return rrFirstNonEmpty(pb.QualityDesc, rrPlayerQualityLabel(pb.Quality), "清晰度")
}

func rrPlayerEpisodeLabel(ep rr.Episode, idx int) string {
	no := ep.EpisodeNo
	if no <= 0 {
		no = idx + 1
	}
	base := fmt.Sprintf("第 %d 集", no)
	if t := strings.TrimSpace(ep.Text); t != "" {
		if _, err := strconv.Atoi(t); err == nil {
			base = fmt.Sprintf("第 %s 集", t)
		} else {
			base = t
		}
	}
	if title := strings.TrimSpace(ep.Title); title != "" && title != base && title != ep.Text {
		return base + " · " + title
	}
	return base
}

func rrPlayerEpisodeShort(ep rr.Episode, idx int) string {
	if t := strings.TrimSpace(ep.Text); t != "" {
		return t
	}
	if ep.EpisodeNo > 0 {
		return strconv.Itoa(ep.EpisodeNo)
	}
	return strconv.Itoa(idx + 1)
}

func rrPlayerIsVIPFee(feeMode string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(feeMode)), "vip")
}

func rrPlayerErrorText(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, rr.ErrNeedLogin):
		return "需要登录人人视频账号后观看"
	case errors.Is(err, rr.ErrVIPRequired):
		return "该内容需人人视频 VIP 会员"
	case errors.Is(err, rr.ErrPlayRestricted):
		return "该片源在网页端受限，暂不支持播放"
	case errors.Is(err, rr.ErrRateLimited):
		return "请求过于频繁，请稍后重试"
	default:
		return err.Error()
	}
}

func rrPlayerParseInt64(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
