package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/hg"
	"douyin/internal/hub"
	"douyin/internal/media"
	"douyin/internal/tvbox"
)

const (
	tvDrawerEpisodes   = 0
	tvDrawerDetail     = 1
	tvEpisodeGroupSize = 30
	tvEpisodeGroupMin  = 40 // fewer episodes show in one list
	tvSaveEvery        = 5 * time.Second
)

// tvExtMode is where a VOD episode plays when 默认使用外部播放器打开 is on.
type tvExtMode uint8

const (
	tvExtAuto    tvExtMode = iota // follow the setting
	tvExtHanded                   // the external player has it; the built-in one stays closed
	tvExtBuiltIn                  // the built-in player, chosen by hand or after a failed handoff
)

// tvTrackProvider exposes container audio tracks and live-collected embedded
// subtitles from the active playback stream (implemented by *media.Live).
type tvTrackProvider interface {
	MKVTracks() (audio []media.AudioTrack, activeAudio uint64, subs []media.SubtitleTrack)
	MKVSubtitleAt(trackNum uint64, at time.Duration) string
}

// tvPlayer is MyTV's active player: a VOD episode on one route, or a live
// channel on one of its lines. Both share the stage, controls and drawer.
type tvPlayer struct {
	live bool

	// VOD
	site          tvbox.Site
	vod           tvbox.Vod
	detail        tvbox.VodDetail
	detailLoading bool
	detailLoaded  bool
	detailErr     string
	detailGen     int
	routeIdx      int
	epIdx         int
	epGroup       int
	wantRoute     string
	pendingRoute  string // selected before the spider returned its episodes
	wantEp        int
	favorite      bool

	// 片源: the same title on other sites or netdisks, from 同片归并.
	altSources  []tvbox.Vod
	altIdx      int
	triedRoutes map[int]bool
	triedAlts   map[int]bool
	watch       pictureWatch // the route playing waits for its picture (#1064)

	// OpenList / WebDAV files resolve without a site. Directory episodes
	// keep their own cover, title and history, keyed by server path.
	remoteLib     *tvbox.RemoteLibrary
	remoteFiles   map[string]tvbox.RemoteEntry
	remoteReverse bool

	// Live
	channel   tvbox.LiveChannel
	lineIdx   int
	lineTries int

	res       *tvbox.PlayResult
	streamIdx int

	pl       players
	loading  bool
	status   string
	cancel   context.CancelFunc
	loadGen  int
	errMsg   string
	qrApp    string // the app a spider's QR login asked for while resolving, "网盘" when it named none; it asks once
	paused   bool
	finished bool
	seeking  bool
	dragging bool
	resume   time.Duration
	lastAt   time.Duration
	seekTo   time.Duration
	seekWait seekWait
	dragAt   float32

	dm            tvDanmaku
	hud           hgStageHUD
	speedOpen     bool
	volumeOpen    bool
	streamOpen    bool
	audioMenuOpen bool
	subMenuOpen   bool
	castOpen      bool

	// 片头片尾: the title's skip rule, and where a freshly opened stream
	// starts, settled once its duration is known (AVPlayer reports 0 at first).
	skip         dramaSkip
	introDone    bool // the intro was skipped once this episode
	startPending bool
	startAt      time.Duration

	cast *tvCast // the DLNA session, nil when not casting

	ext     tvExtMode
	extName string // the external player the episode was handed to

	drawerOpen   bool
	drawerInit   bool
	drawerFull   theaterDrawer
	drawerTab    int
	epScroll     ui.ScrollState
	detailScroll ui.ScrollState
	liveList     ui.ListState

	cues       []tvbox.SubtitleCue
	cueIndex   tvbox.SubtitleIndex
	subIdx     int // -1 off
	subLoading bool
	subGen     int

	// Container-embedded MKV tracks (multi-audio + live-extracted text subtitles).
	audioTracks   []media.AudioTrack
	audioTrackNum uint64
	wantAudioNum  uint64
	embedSubs     []media.SubtitleTrack
	embedSubNum   uint64 // active embedded subtitle track number; 0 = off
	embedSubAuto  bool   // true once initial auto-selection ran or user chose/cleared

	// 4K 海外源 and 在线字幕: the title's every.film IDs, looked up once and
	// shared by both. onlineSubs marks tracks from the open web, fetched
	// without the stream's request headers.
	meta             *tvbox.EveryfilmMeta
	movyLoading      bool
	movyGen          int
	movyNode         string // the pinned upstream server, "" = auto
	movyNodeUsed     string // the node serving the current 4K picture
	movy4K           bool   // the current picture is the Movy 4K stream
	movyNodeOpen     bool
	onlineSubLoading bool
	onlineSubs       map[string]bool

	hintDismissed bool
	lastSave      time.Time
}

func (tp *tvPlayer) failed() bool {
	return tp != nil && (tp.errMsg != "" || tp.detailErr != "")
}

func (tp *tvPlayer) route() (tvbox.PlayRoute, bool) {
	if tp == nil || tp.routeIdx < 0 || tp.routeIdx >= len(tp.detail.Routes) {
		return tvbox.PlayRoute{}, false
	}
	return tp.detail.Routes[tp.routeIdx], true
}

func (tp *tvPlayer) episodes() []tvbox.Episode {
	r, _ := tp.route()
	return r.Episodes
}

func (tp *tvPlayer) episode() (tvbox.Episode, bool) {
	eps := tp.episodes()
	if tp.epIdx < 0 || tp.epIdx >= len(eps) {
		return tvbox.Episode{}, false
	}
	return eps[tp.epIdx], true
}

// sourceLabel names where the VOD comes from: the site's protocol or the
// netdisk's kind.
func (tp *tvPlayer) sourceLabel() string {
	if tp.remoteLib != nil {
		return tvJoin(tp.site.Name, tp.remoteLib.Kind.Label())
	}
	return tvJoin(tp.site.Name, tp.site.Type.Label())
}

func (tp *tvPlayer) title() string {
	if tp.live {
		return tp.channel.Name
	}
	return tvFirst(tp.vod.Title, tp.detail.Vod.Title, tp.vod.ID)
}

var tvEpSeasonRe = regexp.MustCompile(`(?i)\bs0*([1-9]\d?)e0*([1-9]\d?\d?)\b`)

func (tp *tvPlayer) year() string {
	if y := tvFirst(tp.vod.Year, tp.detail.Vod.Year); y != "" {
		return y
	}
	for _, s := range []string{tp.vod.Title, tp.detail.Vod.Title} {
		if _, _, y := tvbox.ParseVodTitle(s); y != "" {
			return y
		}
	}
	return ""
}

func (tp *tvPlayer) explicitSeason() int {
	for _, s := range []string{tp.vod.Title, tp.detail.Vod.Title} {
		if _, season, _ := tvbox.ParseVodTitle(s); season > 0 {
			return season
		}
	}
	return 0
}

// series reports whether the VOD has episodes or names a season, so lookups ask for a TV show.
func (tp *tvPlayer) series() bool {
	return tp.remoteLib == nil && (len(tp.episodes()) > 1 || tp.explicitSeason() > 0)
}

// seasonEpisode is the 1-based season and episode sent upstream; a movie is 1/1.
func (tp *tvPlayer) seasonEpisode() (int, int) {
	if tp.series() {
		season := tp.explicitSeason()
		if season <= 0 {
			if ep, ok := tp.episode(); ok {
				if m := tvEpSeasonRe.FindStringSubmatch(ep.Name); m != nil {
					s, _ := strconv.Atoi(m[1])
					e, _ := strconv.Atoi(m[2])
					if s > 0 && e > 0 {
						return s, e
					}
				}
			}
			season = 1
		}
		return season, max(1, tp.epIdx+1)
	}
	return 1, 1
}

// streamURL is the address playing (or to play): the chosen quality, the
// resolved URL, or the live line.
func (tp *tvPlayer) streamURL() string {
	if tp.live {
		if tp.lineIdx >= 0 && tp.lineIdx < len(tp.channel.URLs) {
			return tp.channel.URLs[tp.lineIdx]
		}
		return ""
	}
	if tp.res == nil {
		return ""
	}
	if tp.streamIdx >= 0 && tp.streamIdx < len(tp.res.Streams) && tp.res.Streams[tp.streamIdx].URL != "" {
		return tp.res.Streams[tp.streamIdx].URL
	}
	return tp.res.URL
}

func (tp *tvPlayer) headers() map[string]string {
	if tp.live {
		return tp.channel.Headers
	}
	if tp.res == nil {
		return nil
	}
	return tp.res.Headers
}

func (tp *tvPlayer) stageKey() string {
	if tp.live {
		return fmt.Sprintf("live:%s:%d", tp.channel.Name, tp.lineIdx)
	}
	return fmt.Sprintf("%s:%s:%d:%d", tp.site.Key, tp.vod.ID, tp.routeIdx, tp.vodEpisodeIndex())
}

func (tp *tvPlayer) resetContainerTracks() {
	tp.audioMenuOpen = false
	tp.audioTracks, tp.audioTrackNum, tp.wantAudioNum = nil, 0, 0
	tp.embedSubs, tp.embedSubNum, tp.embedSubAuto = nil, 0, false
}

func (tp *tvPlayer) trackProvider() tvTrackProvider {
	if tp == nil {
		return nil
	}
	if tp.pl.live != nil {
		return tp.pl.live
	}
	if p, ok := tp.pl.vp.(tvTrackProvider); ok {
		return p
	}
	return nil
}

func (tp *tvPlayer) hasSubtitleActive() bool {
	return (tp.subIdx >= 0 && len(tp.cues) > 0) || tp.embedSubNum != 0
}

func (tp *tvPlayer) activeSubtitle(at time.Duration) string {
	if tp.embedSubNum != 0 {
		if prov := tp.trackProvider(); prov != nil {
			return prov.MKVSubtitleAt(tp.embedSubNum, at)
		}
		return ""
	}
	if tp.subIdx >= 0 && len(tp.cues) > 0 {
		return tp.cueIndex.Active(at)
	}
	return ""
}

func (tp *tvPlayer) releasePlayer() {
	if tp == nil {
		return
	}
	if tp.cancel != nil {
		tp.cancel()
		tp.cancel = nil
	}
	tp.dm.stop()
	tp.loading = false
	tp.loadGen++
	tp.pl.close()
	tp.pl = players{}
	tp.seeking = false
}

func (tp *tvPlayer) isSeeking() bool {
	if tp.pl.live != nil {
		return tp.pl.live.Seeking()
	}
	if cp, ok := tp.pl.vp.(hgClockPlayer); ok {
		return cp.Seeking()
	}
	return false
}

func (tp *tvPlayer) at() time.Duration {
	switch {
	case tp.pl.live != nil:
		if p, ok := tp.pl.vp.(*streamPlayer); ok {
			p.update()
		}
		return tp.pl.live.Position()
	case tp.pl.vp != nil:
		if cp, ok := tp.pl.vp.(hgClockPlayer); ok {
			return cp.Position()
		}
	}
	return tp.resume
}

func (tp *tvPlayer) currentPos() time.Duration {
	if tp.seeking && tp.isSeeking() {
		return tp.seekTo
	}
	return tp.at()
}

func (tp *tvPlayer) duration() time.Duration {
	if tp.live || tp.pl.vp == nil {
		return 0
	}
	if tp.pl.live != nil {
		if d := tp.pl.live.Duration(); d > 0 {
			return d
		}
	}
	if sp, ok := tp.pl.vp.(*streamPlayer); ok && sp.engine != nil && sp.engine.Duration() > 0 {
		return sp.engine.Duration()
	}
	if cp, ok := tp.pl.vp.(hgClockPlayer); ok {
		return cp.Duration()
	}
	return 0
}

func (tp *tvPlayer) ended(at, dur time.Duration) bool {
	if tp.live || tp.pl.vp == nil || tp.paused || tp.finished || (tp.seeking && tp.isSeeking()) {
		return false
	}
	if errors.Is(tp.pl.vp.Err(), io.EOF) {
		return true
	}
	if sp, ok := tp.pl.vp.(*streamPlayer); ok && sp.engine != nil && sp.engine.Ended() {
		return true
	}
	return dur > 2*time.Second && at >= dur-300*time.Millisecond
}

func (tp *tvPlayer) applyVolume(gain float64, muted bool) {
	if tp.pl.live != nil {
		tp.pl.live.SetLoudnessNorm(loudnessNormNow.Load())
		tp.pl.live.SetMuted(muted)
		tp.pl.live.SetVolume(gain)
	}
	if cp, ok := tp.pl.vp.(hgClockPlayer); ok {
		cp.SetMuted(muted)
		cp.SetVolume(gain)
	}
}

func (tp *tvPlayer) applySpeed(speed float64) {
	if tp.live || speed <= 0 {
		return
	}
	if tp.pl.live != nil {
		tp.pl.live.SetSpeed(speed)
	}
	if cp, ok := tp.pl.vp.(hgClockPlayer); ok {
		cp.SetSpeed(speed)
	}
}

func (tp *tvPlayer) playMedia(gain float64, muted bool) {
	if tp.pl.vp == nil {
		return
	}
	tp.pl.vp.Play()
	tp.applyVolume(gain, muted)
	if tp.pl.live != nil {
		tp.pl.live.Play()
	}
}

func (tp *tvPlayer) pauseMedia() {
	if tp.pl.vp == nil {
		return
	}
	tp.pl.vp.Pause()
	if tp.pl.live != nil {
		tp.pl.live.Pause()
	}
}

func (tp *tvPlayer) seekMedia(t time.Duration) {
	if tp.pl.live != nil {
		tp.pl.live.Seek(t)
	}
	if cp, ok := tp.pl.vp.(hgClockPlayer); ok {
		cp.Seek(t)
	}
	tp.dm.field.seek(t)
	tp.seekTo, tp.seeking = t, true
	tp.lastAt, tp.resume = t, t
	tp.finished = false
}

// --- App-level lifecycle & controls ---

func (a *app) tvPlaying() bool {
	if a.mode != modeTVBox || a.tv == nil {
		return false
	}
	top := a.tv.top()
	return top != nil && top.kind == tvPagePlayer
}

func (a *app) tvLivePlaying() bool {
	if a.mode != modeTVBox || a.tv == nil {
		return false
	}
	top := a.tv.top()
	return top != nil && top.kind == tvPageLive
}

func (a *app) tvApplyVolume(gain float64, muted bool) {
	if a.tv != nil && a.tv.player != nil {
		a.tv.player.applyVolume(gain, muted)
	}
}

func (a *app) tvApplySpeed(speed float64) {
	if a.tv != nil && a.tv.player != nil {
		a.tv.player.applySpeed(speed)
	}
}

func (a *app) tvStopPlayer() {
	if a.tv != nil && a.tv.player != nil {
		a.tvCheckpoint(true)
		tp := a.tv.player
		a.tvCastStop(tp)
		tp.releasePlayer()
		tp.detailGen++
		tp.subGen++
		a.tv.player = nil
	}
	a.dropPicture(modeTVBox)
	if a.theater || a.fullScreen() {
		a.setFullScreen(false)
	}
}

// tvEnsurePlayerResumed reopens the stream at its saved position when
// returning to MyTV after tvSuspend released it.
func (a *app) tvEnsurePlayerResumed() {
	t := a.tv
	if t == nil || t.player == nil {
		return
	}
	tp := t.player
	if tp.pl.vp != nil || tp.loading || tp.detailLoading || tp.failed() || tp.finished || tp.ext == tvExtHanded {
		return
	}
	switch {
	case tp.live || tp.res != nil:
		a.tvOpenStream(tp, tp.resume)
	case !tp.detailLoaded:
		a.tvLoadDetail(tp)
	default: // suspended while the address was resolving
		a.tvPlayEpisode(tp.routeIdx, max(0, tp.epIdx), tp.resume)
	}
}

func (a *app) tvPlayerEscape() bool {
	if a.tv == nil || a.tv.player == nil {
		return false
	}
	tp := a.tv.player
	if tp.menuOpen() {
		a.tvCloseMenus(tp)
		return true
	}
	return false
}

// tvCheckpoint saves the VOD episode and position to MyTV's history and the
// cross-mode timeline, at most every tvSaveEvery unless forced.
func (a *app) tvCheckpoint(force bool) {
	t := a.tv
	if t == nil || t.player == nil || t.player.live {
		return
	}
	tp := t.player
	ep, ok := tp.episode()
	if !ok || tp.vod.ID == "" {
		return
	}
	pos := tp.currentPos()
	if pos <= 0 && tp.ext != tvExtHanded {
		return
	}
	now := time.Now()
	if !force && !tp.lastSave.IsZero() && now.Sub(tp.lastSave) < tvSaveEvery {
		return
	}
	tp.lastSave = now
	route, _ := tp.route()
	dur := tp.duration()
	epIdx := tp.vodEpisodeIndex()
	if t.store != nil {
		_ = t.store.SaveHistory(tvbox.HistoryEntry{
			SiteKey:     tp.site.Key,
			SiteName:    tp.site.Name,
			VodID:       tp.vod.ID,
			Title:       tp.title(),
			CoverURL:    tp.vod.CoverURL,
			RouteFlag:   route.Flag,
			EpisodeIdx:  epIdx,
			EpisodeName: ep.Name,
			Position:    pos,
			Duration:    dur,
			UpdatedAt:   now,
		})
	}
	a.recordItem(hub.Item{
		Source:   hub.TVBox,
		ID:       tvHubEncodeID(tp.site.Key, tp.vod.ID),
		Episode:  epIdx + 1,
		Title:    tp.title(),
		Author:   tvJoin(tp.site.Name, ep.Name),
		Cover:    tp.vod.CoverURL,
		Duration: dur,
		Progress: pos,
	})
}

// vodEpisodeIndex identifies the episode within its VOD. Each remote file
// is its own VOD regardless of its position in the directory playlist.
func (tp *tvPlayer) vodEpisodeIndex() int {
	if tp.remoteLib != nil {
		return 0
	}
	return tp.epIdx
}

func (a *app) tvTogglePlay() {
	if a.tv == nil || a.tv.player == nil {
		return
	}
	tp := a.tv.player
	if tp.pl.vp == nil {
		return
	}
	if tp.finished {
		tp.finished = false
		tp.dm.field = dmField{}
		tp.seekMedia(0)
		tp.seekWait.start()
		tp.paused = false
		tp.playMedia(a.sound(modeTVBox))
		return
	}
	tp.paused = !tp.paused
	if tp.paused {
		a.tvCheckpoint(true)
		tp.pauseMedia()
	} else {
		volumeNow.Store(a.loudness())
		tp.playMedia(a.sound(modeTVBox))
	}
}

func (a *app) tvSeek(tp *tvPlayer, target time.Duration) {
	if tp == nil || tp.live || tp.pl.vp == nil {
		return
	}
	dur := tp.duration()
	if a.tv != nil && seekRunsOut(tp.paused, tp.currentPos(), target, dur) {
		if !tp.finished {
			a.tvFinish(tp)
		}
		return
	}
	if dur > time.Second {
		target = min(target, dur-time.Second)
	}
	tp.seekMedia(max(0, target))
	tp.seekWait.start()
}

func (a *app) tvSeekRelative(d time.Duration) {
	if a.tv != nil && a.tv.player != nil {
		tp := a.tv.player
		a.tvSeek(tp, tp.currentPos()+d)
	}
}

func (a *app) tvStepEpisode(delta int) {
	if a.tv == nil || a.tv.player == nil || a.tv.player.live {
		return
	}
	tp := a.tv.player
	next := tp.epIdx + delta
	if next >= 0 && next < len(tp.episodes()) {
		a.tvPlayEpisode(tp.routeIdx, next, 0)
	}
}

// --- Opening a VOD ---

// tvOpenVod opens v, resuming its saved episode and position if any.
func (a *app) tvOpenVod(v tvbox.Vod) {
	t := a.ensureTV()
	epIdx, route, pos := -1, "", time.Duration(0)
	if t.store != nil {
		if h, ok := t.store.LookupHistory(v.SiteKey, v.ID); ok {
			epIdx, route, pos = h.EpisodeIdx, h.RouteFlag, h.Position
		}
	}
	a.tvOpenVodAt(v.SiteKey, v, epIdx, route, pos)
}

// tvOpenVodAt opens v on siteKey at episode epIdx of route (or the first
// route) from progress, waiting for the subscription when it is not loaded.
func (a *app) tvOpenVodAt(siteKey string, v tvbox.Vod, epIdx int, route string, progress time.Duration) {
	t := a.ensureTV()
	if v.Folder && v.ID != "" {
		// Posted: the click comes from inside the poster list, whose state
		// opening the folder resets.
		a.post(func() { a.tvOpenFolder(siteKey, v) })
		return
	}
	if v.ID == "" || v.ID == "msearchdetail" || v.ID == "no_data" {
		// Recommendation walls (e.g. 豆瓣 / 片单) emit items with empty vod_id;
		// clicking them jumps to global search across playable sites.
		if title := strings.TrimSpace(v.Title); title != "" {
			a.tvSearch(title)
		}
		return
	}
	if libID, ok := strings.CutPrefix(siteKey, tvRemotePrefix); ok {
		lib, ok := t.libraryByID(libID)
		if !ok {
			a.toast = "网盘「" + tvFirst(v.SiteName, libID) + "」已被移除"
			return
		}
		a.tvOpenRemoteAt(lib, tvbox.RemoteEntry{LibraryID: lib.ID, LibraryName: lib.Name, Path: v.ID, Name: path.Base(v.ID), CoverURL: v.CoverURL}, progress, nil)
		return
	}
	if t.loaded == nil {
		if len(t.state.Subscriptions) == 0 && t.activeSub.URL == "" {
			a.toast = "请先添加 TVBox 订阅"
			return
		}
		t.pendingOpen = &tvOpenReq{siteKey: siteKey, vod: v, epIdx: epIdx, route: route, progress: progress}
		a.tvEnsureActiveLoaded()
		a.tvEnsureSubLoaded()
		return
	}
	site, ok := t.site(siteKey)
	if !ok {
		a.toast = "当前订阅中没有站点「" + tvFirst(v.SiteName, siteKey) + "」"
		return
	}
	if v.Action != "" {
		a.tvRunSpiderAction(site, v)
		return
	}
	v.SiteKey = site.Key
	v.SiteName = tvFirst(v.SiteName, site.Name)
	tp := &tvPlayer{
		site:      site,
		vod:       v,
		epIdx:     -1,
		wantRoute: route,
		wantEp:    epIdx,
		resume:    max(0, progress),
		subIdx:    -1,
	}
	if t.store != nil {
		tp.favorite = t.store.IsFavorite(site.Key, v.ID)
	}
	if tvIsConfigCenterSite(site) {
		a.tvOpenConfigCard(tp)
		return
	}
	a.tvPushPlayer(&tvPage{kind: tvPagePlayer, title: tp.title()}, tp)
	a.tvLoadDetail(tp)
}

// tvOpenConfigCard opens a config center's card that has no action. 王二小's
// 🐮配置┃中心🐮 cards do their work in the spider's detail, which pops its
// dialog and has nothing to play; the netdisk files 饭太硬's 我的云盘┃配置
// lists beside its config cards play. So the detail decides: the player
// opens only when it has episodes.
func (a *app) tvOpenConfigCard(tp *tvPlayer) {
	t := a.tv
	svc := t.svc
	if svc == nil {
		return
	}
	t.configCardGen++
	gen := t.configCardGen
	a.tvStartCompanionUI()
	a.toast = "正在打开「" + tvFirst(tp.vod.Title, "网盘配置") + "」…"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		d, err := svc.Detail(ctx, tp.site, tp.vod.ID)
		cancel()
		a.post(func() {
			if a.tv != t || t.configCardGen != gen {
				return
			}
			if err != nil {
				a.toast = "操作失败：" + tvErrorText(err)
				return
			}
			if d == nil || !slices.ContainsFunc(d.Routes, func(r tvbox.PlayRoute) bool { return len(r.Episodes) > 0 }) {
				return
			}
			a.tvPushPlayer(&tvPage{kind: tvPagePlayer, title: tp.title()}, tp)
			a.tvShowDetail(tp, d, nil)
		})
	}()
}

// tvOpenMergedVod opens one title found on several sources: the one watched
// before, else the fastest probed site, else the first; the others become
// the player's 片源.
func (a *app) tvOpenMergedVod(m tvbox.MergedVod) {
	t := a.ensureTV()
	if len(m.Hits) == 0 {
		return
	}
	pick := -1
	if t.store != nil {
		for i, v := range m.Hits {
			if _, ok := t.store.LookupHistory(v.SiteKey, v.ID); ok {
				pick = i
				break
			}
		}
	}
	if pick < 0 {
		pick = max(0, t.fastestProbe(m.Hits))
	}
	prev := t.player
	a.tvOpenVod(m.Hits[pick])
	if tp := t.player; tp != nil && tp != prev && len(m.Hits) > 1 {
		tp.altSources, tp.altIdx = m.Hits, pick
	}
}

// tvSwitchAltSource plays the same title from another 片源, at the same
// episode and position.
func (a *app) tvSwitchAltSource(tp *tvPlayer, idx int) {
	t := a.tv
	if t == nil || tp == nil || idx < 0 || idx >= len(tp.altSources) || idx == tp.altIdx {
		return
	}
	alts, v := tp.altSources, tp.altSources[idx]
	ep, pos := max(0, tp.epIdx), tp.currentPos()
	if tp.epIdx < 0 {
		ep, pos = max(0, tp.wantEp), tp.resume
	}
	a.tvOpenVodAt(v.SiteKey, v, ep, "", pos)
	if nt := t.player; nt != nil && nt != tp {
		nt.altSources, nt.altIdx = alts, idx
		nt.drawerOpen, nt.drawerInit, nt.drawerTab = tp.drawerOpen, true, tvDrawerEpisodes
	}
}

func (a *app) tvSwitchFallback(tp *tvPlayer, route, ep int, resume time.Duration) {
	if tp.triedRoutes == nil {
		tp.triedRoutes = map[int]bool{}
	}
	tp.triedRoutes[tp.routeIdx] = true
	builtIn := tp.ext == tvExtBuiltIn
	a.tvPlayEpisodeCore(tp, route, ep, resume, false)
	if builtIn {
		tp.ext = tvExtBuiltIn
	}
	tp.status = autoLineStatus(tvFirst(tp.detail.Routes[route].Flag, fmt.Sprintf("线路 %d", route+1)))
}

// Keep season numbers when matching filenames, but allow EP02 and 第2集
// on routes that omit the season. A duplicate episode number is ambiguous.
func tvEpisodeNumbers(name string) (season, episode int) {
	if m := tvEpSeasonEpRe.FindStringSubmatch(name); m != nil {
		season, _ = strconv.Atoi(m[1])
		episode, _ = strconv.Atoi(m[2])
	} else if m := tvEpShortEpRe.FindStringSubmatch(name); m != nil {
		episode, _ = strconv.Atoi(m[1])
	} else if m := tvEpLeadNumRe.FindStringSubmatch(name); m != nil && len(m[1]) <= 3 {
		episode, _ = strconv.Atoi(m[1])
	}
	return season, episode
}

// Transcoded episodes can arrive in a different order, or omit a file.
func (tp *tvPlayer) transcodeEpisode(eps []tvbox.Episode) int {
	current, ok := tp.episode()
	if !ok {
		return -1
	}
	name := tvCleanEpisodeRaw(current.Name)
	match := -1
	for i, ep := range eps {
		if name == "" || !strings.EqualFold(tvCleanEpisodeRaw(ep.Name), name) {
			continue
		}
		if match >= 0 {
			return -1
		}
		match = i
	}
	if match >= 0 {
		return match
	}
	if season, number := tvEpisodeNumbers(name); number > 0 {
		for i, ep := range eps {
			s, n := tvEpisodeNumbers(tvCleanEpisodeRaw(ep.Name))
			if n != number || season != 0 && s != 0 && season != s {
				continue
			}
			if match >= 0 {
				return -1
			}
			match = i
		}
		return match
	}
	if !tp.series() && len(eps) == 1 {
		// A single movie may be labelled 正片 on one route and by title on the other.
		for _, s := range []string{name, tvCleanEpisodeRaw(eps[0].Name)} {
			if tvEpShortEpRe.MatchString(s) || tvEpSeasonEpRe.MatchString(s) || tvEpLeadNumRe.MatchString(s) {
				return -1
			}
		}
		return 0
	}
	return match
}

var tvOriginalRoute = regexp.MustCompile(`原[画畫]|直[链鏈连連]`)

func tvTranscodeRoute(flag string) bool {
	name, _, _ := strings.Cut(flag, "#")
	return strings.Contains(name, "转码") || strings.Contains(name, "轉碼") || strings.HasSuffix(name, "智") && tvMatchesPanApp(name, "夸克")
}

func (a *app) tvTryTranscode(tp *tvPlayer, resume time.Duration) bool {
	if tp.live || tp.remoteLib != nil || tp.movy4K || tp.cast != nil {
		return false
	}
	src, ok := tp.route()
	if !ok || !tvOriginalRoute.MatchString(src.Flag) || tvTranscodeRoute(src.Flag) {
		return false
	}
	name, group, _ := strings.Cut(src.Flag, "#")
	bare := strings.Trim(tvOriginalRoute.ReplaceAllString(name, ""), " /、-_") == ""
	route, episode := -1, -1
	for i, r := range tp.detail.Routes {
		if tp.triedRoutes[i] || !tvTranscodeRoute(r.Flag) {
			continue
		}
		target, otherGroup, _ := strings.Cut(r.Flag, "#")
		if group != "" && otherGroup != "" && group != otherGroup {
			continue
		}
		if !bare && !tvMatchesPanApp(target, name) {
			continue
		}
		if match := tp.transcodeEpisode(r.Episodes); match >= 0 {
			if route >= 0 { // A bare direct link must have a unique counterpart.
				return false
			}
			route, episode = i, match
			if !bare {
				break
			}
		}
	}
	if route < 0 {
		return false
	}
	a.tvSwitchFallback(tp, route, episode, resume)
	return true
}

// tvFallbackVOD plays the episode on the next route of the site not tried
// since the user last picked a route or an episode, in the routes' order
// after the one playing, then on an untried 片源: 自动换线路 (#1064). It
// reports false when that is off, or nothing is left to try.
func (a *app) tvFallbackVOD(tp *tvPlayer, resume time.Duration) bool {
	if tp == nil || tp.remoteLib != nil || !a.dramaAutoLine() {
		return false
	}
	// Routes may list episodes in another order: the episode is the one of
	// the same name or number.
	routes := tp.detail.Routes
	if i := nextLine(len(routes), tp.routeIdx, func(i int) bool {
		return tp.triedRoutes[i] || tvTranscodeRoute(routes[i].Flag) || tp.transcodeEpisode(routes[i].Episodes) < 0
	}); i >= 0 {
		a.tvSwitchFallback(tp, i, tp.transcodeEpisode(routes[i].Episodes), resume)
		return true
	}
	if len(tp.altSources) <= 1 {
		return false
	}
	tried := tp.triedAlts
	if tried == nil {
		tried = map[int]bool{}
	}
	tried[tp.altIdx] = true
	if len(tried) >= 4 {
		return false
	}
	for off := 1; off < len(tp.altSources); off++ {
		next := (tp.altIdx + off) % len(tp.altSources)
		if tried[next] {
			continue
		}
		name := tvFirst(tp.altSources[next].SiteName, tp.altSources[next].SiteKey)
		a.tvSwitchAltSource(tp, next)
		if nt := a.tv.player; nt != nil && nt != tp {
			nt.triedAlts = tried
			nt.status = fmt.Sprintf("当前片源不可用，正在切换 %s…", name)
		}
		return true
	}
	return false
}

// tvOpenRemoteFile plays a video file of a netdisk library, resuming where
// it was left.
func (a *app) tvOpenRemoteFile(lib tvbox.RemoteLibrary, e tvbox.RemoteEntry) {
	t := a.ensureTV()
	var pos time.Duration
	if t.store != nil {
		if h, ok := t.store.LookupHistory(tvRemotePrefix+lib.ID, e.Path); ok {
			pos = h.Position
		}
	}
	var entries []tvbox.RemoteEntry
	if lib.Kind == tvbox.RemoteOpenList && t.remoteLoaded && !t.remoteLoading && !t.remoteSearchActive &&
		t.remoteLibID == lib.ID && t.remotePath == path.Dir(e.Path) {
		entries = t.remoteEntries
	}
	a.tvOpenRemoteAt(lib, e, pos, entries)
}

// tvOpenRemoteAt opens a netdisk file in its directory playlist, if available.
func (a *app) tvOpenRemoteAt(lib tvbox.RemoteLibrary, e tvbox.RemoteEntry, resume time.Duration, entries []tvbox.RemoteEntry) {
	t := a.ensureTV()
	if t.cine() == nil {
		a.toast = "当前客户端不支持网盘播放"
		return
	}
	v := tvRemoteVod(lib, e)
	v.Remarks = ""
	route := tvbox.PlayRoute{Flag: lib.Kind.Label()}
	start := -1
	var files map[string]tvbox.RemoteEntry
	if len(entries) > 1 {
		files = make(map[string]tvbox.RemoteEntry, len(entries))
		// BrowseRemote already filters non-video files and sorts by name.
		for _, entry := range entries {
			if entry.IsDir {
				continue
			}
			if entry.Path == e.Path {
				start = len(route.Episodes)
			}
			files[entry.Path] = entry
			route.Episodes = append(route.Episodes, tvbox.Episode{Name: entry.Name, URL: entry.Path})
		}
	}
	if start < 0 {
		start, files = 0, nil
		route.Episodes = []tvbox.Episode{{Name: tvFirst(e.Name, path.Base(e.Path)), URL: e.Path}}
	}
	tp := &tvPlayer{
		site:         tvbox.Site{Key: v.SiteKey, Name: lib.Name},
		vod:          v,
		remoteLib:    &lib,
		remoteFiles:  files,
		detailLoaded: true,
		detail:       tvbox.VodDetail{Vod: v, Routes: []tvbox.PlayRoute{route}},
		epIdx:        -1,
		subIdx:       -1,
	}
	if t.store != nil {
		tp.favorite = t.store.IsFavorite(v.SiteKey, v.ID)
	}
	a.tvPushPlayer(&tvPage{kind: tvPagePlayer, title: v.Title}, tp)
	a.tvPlayEpisode(0, start, resume)
}

// tvPushPlayer shows tp on page pg, replacing a player already on top.
func (a *app) tvPushPlayer(pg *tvPage, tp *tvPlayer) {
	t := a.tv
	t.configCardGen++
	t.siteMenuOpen = false
	if top := t.top(); top != nil && top.kind != tvPageSearch {
		if t.player != nil {
			a.tvCheckpoint(true)
			a.tvCastStop(t.player)
			t.player.releasePlayer()
			t.player.detailGen++
			t.player.subGen++
		}
		a.dropPicture(modeTVBox)
		t.stack[len(t.stack)-1] = pg
	} else {
		a.tvStopPlayer()
		t.stack = append(t.stack, pg)
	}
	t.player = tp
}

func (a *app) tvLoadDetail(tp *tvPlayer) {
	t := a.tv
	if t == nil || t.svc == nil {
		return
	}
	tp.detailGen++
	gen, want := tp.detailGen, tp.pendingRoute
	tp.pendingRoute = ""
	tp.detailLoading, tp.detailErr = true, ""
	svc, site, id := t.svc, tp.site, tp.vod.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvSiteTimeout(site, false))
		d, err := svc.Detail(ctx, site, id)
		cancel()
		a.post(func() {
			if a.tv != t || t.player != tp || tp.detailGen != gen {
				return
			}
			if want != "" && tp.detailLoaded {
				// Keep the current stream if login was cancelled or the drive is still empty.
				if err != nil || d == nil || !slices.ContainsFunc(d.Routes, func(r tvbox.PlayRoute) bool {
					return r.Flag == want && len(r.Episodes) > 0
				}) {
					tp.detailLoading = false
					a.toast = "片源未返回剧集。若是网盘资源，请在配置中心登录对应网盘后重试。"
					return
				}
				tp.resume = tp.currentPos()
			}
			if want != "" {
				tp.wantRoute = want
			}
			a.tvShowDetail(tp, d, err)
		})
	}()
}

// tvShowDetail shows the detail fetched for the current player tp and plays
// its wanted episode.
func (a *app) tvShowDetail(tp *tvPlayer, d *tvbox.VodDetail, err error) {
	tp.detailLoading = false
	if err == nil && d == nil {
		err = tvbox.ErrNoPlayableURL
	}
	if err != nil {
		tp.detailErr = tvErrorText(err)
		return
	}
	tp.detail = *d
	tp.vod = tvMergeVod(tp.vod, d.Vod)
	if tp.meta == nil && a.tv != nil {
		tp.meta = a.tv.lookupTMDBHint(tp.title(), tp.year(), tp.series())
	}
	routeIdx := tvbox.PickDefaultRoute(d.Routes, tp.wantRoute)
	tp.detailLoaded = len(d.Routes) > 0 && len(d.Routes[routeIdx].Episodes) > 0
	if !tp.detailLoaded {
		tp.detailErr = "这部影片没有可播放的剧集"
		if tp.site.Type == tvbox.SiteSpider {
			tp.detailErr = "片源未返回剧集。若是网盘资源，请在配置中心登录对应网盘后重试。"
		}
		return
	}
	epIdx, resume := tp.wantEp, tp.resume
	if epIdx < 0 || epIdx >= len(d.Routes[routeIdx].Episodes) {
		epIdx, resume = 0, 0
	}
	a.tvPlayEpisode(routeIdx, epIdx, resume)
}

// tvMergeVod keeps what the list knew where the detail leaves it out.
func tvMergeVod(base, d tvbox.Vod) tvbox.Vod {
	out := d
	out.SiteKey, out.SiteName = base.SiteKey, tvFirst(d.SiteName, base.SiteName)
	out.ID = tvFirst(d.ID, base.ID)
	out.Title = tvFirst(d.Title, base.Title)
	out.CoverURL = tvFirst(d.CoverURL, base.CoverURL)
	out.Remarks = tvFirst(d.Remarks, base.Remarks)
	out.Year = tvFirst(d.Year, base.Year)
	out.Area = tvFirst(d.Area, base.Area)
	out.TypeName = tvFirst(d.TypeName, base.TypeName)
	return out
}

// tvPlayEpisode plays episode epIdx of route routeIdx from resume. Watching
// in 4K carries over to the new episode; when that episode has no 4K stream
// it falls back to the site.
func (a *app) tvPlayEpisode(routeIdx, epIdx int, resume time.Duration) {
	t := a.tv
	if t == nil || t.player == nil {
		return
	}
	tp := t.player
	tp.triedRoutes = nil
	a.tvPlayEpisodeCore(tp, routeIdx, epIdx, resume, tp.movy4K || tp.movyLoading)
}

// tvPlayEpisodeCore resets for the episode and resolves it — in 4K when the
// caller keeps the overseas mode, from the site otherwise.
func (a *app) tvPlayEpisodeCore(tp *tvPlayer, routeIdx, epIdx int, resume time.Duration, keepMovy bool) {
	t := a.tv
	if t == nil || t.player != tp {
		return
	}
	if routeIdx < 0 || routeIdx >= len(tp.detail.Routes) || epIdx < 0 || epIdx >= len(tp.detail.Routes[routeIdx].Episodes) {
		return
	}
	if tp.pl.vp != nil && !tp.finished {
		a.tvCheckpoint(true)
	}
	tp.releasePlayer()
	if epIdx != tp.epIdx || routeIdx != tp.routeIdx {
		tp.dm = tvDanmaku{}
	}
	ep := tp.detail.Routes[routeIdx].Episodes[epIdx]
	if file, ok := tp.remoteFiles[ep.URL]; ok && file.Path != tp.vod.ID {
		tp.vod = tvRemoteVod(*tp.remoteLib, file)
		tp.vod.Remarks = ""
		tp.detail.Vod = tp.vod
		tp.favorite = t.store != nil && t.store.IsFavorite(tp.site.Key, tp.vod.ID)
		if page := t.top(); page != nil && page.kind == tvPagePlayer {
			page.title = tp.title()
		}
	}
	if tp.detailLoading {
		tp.detailGen++
		tp.detailLoading = false
	}
	tp.pendingRoute = ""
	tp.routeIdx, tp.epIdx = routeIdx, epIdx
	tp.epGroup = epIdx / tvEpisodeGroupSize
	tp.wantRoute, tp.wantEp = tp.detail.Routes[routeIdx].Flag, epIdx
	tp.res, tp.streamIdx = nil, 0
	tp.cues, tp.subIdx, tp.subLoading = nil, -1, false
	tp.cueIndex = tvbox.SubtitleIndex{}
	tp.subGen++
	tp.resetContainerTracks()
	tp.errMsg, tp.finished, tp.paused, tp.dragging = "", false, false, false
	tp.hintDismissed = false
	tp.resume, tp.lastAt, tp.lastSave = max(0, resume), 0, time.Time{}
	tp.introDone, tp.startPending = false, false
	tp.movy4K, tp.movyLoading = false, false
	tp.movyGen++
	tp.ext, tp.extName = tvExtAuto, ""
	if t.store != nil {
		site, id := tp.site.Key, tp.vod.ID
		tp.skip = dramaSkip{SkipRule: t.store.GetSkipRule(site, id), save: func(rule tvbox.SkipRule) error {
			state, err := t.store.SetSkipRule(site, id, rule)
			if err == nil {
				t.state = state
			}
			return err
		}}
	}
	if c := tp.cast; c != nil { // the renderer follows to this episode once it opens
		c.releaseProxy()
		tp.cast = &tvCast{dev: c.dev, gen: c.gen + 1}
	}
	if keepMovy {
		a.tvFetchMovy4K(tp, true)
		return
	}
	a.tvResolve(tp)
}

// tvResolve asks the site for the episode's playable address, then opens it.
func (a *app) tvResolve(tp *tvPlayer) {
	t := a.tv
	ep, ok := tp.episode()
	if t == nil || t.svc == nil || !ok {
		return
	}
	route, _ := tp.route()
	if tp.cancel != nil {
		tp.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	tp.cancel = cancel
	tp.loadGen++
	gen := tp.loadGen
	tp.loading, tp.status, tp.errMsg = true, "正在解析播放地址…", ""
	svc, site, cine, lib := t.svc, tp.site, t.cine(), tp.remoteLib
	if site.Type == tvbox.SiteSpider {
		a.tvStartCompanionUI()
	}
	go func() {
		rctx, rcancel := context.WithTimeout(ctx, tvSiteTimeout(site, false))
		var res *tvbox.PlayResult
		var err error
		if lib != nil && cine != nil {
			var r *tvbox.RemotePlayResult
			if r, err = cine.PlayRemote(rctx, *lib, ep.URL); r != nil {
				res = &tvbox.PlayResult{URL: r.URL, Headers: r.Headers, Subs: r.Subs, NeedExternalHint: r.NeedExternalHint}
			}
		} else {
			res, err = svc.Play(rctx, site, route.Flag, ep.URL)
		}
		rcancel()
		a.post(func() {
			if a.tv != t || t.player != tp || tp.loadGen != gen || ctx.Err() != nil {
				return
			}
			tp.loading, tp.cancel, tp.status = false, nil, ""
			cancel()
			if err == nil && res == nil {
				err = tvbox.ErrNoPlayableURL
			}
			if err != nil {
				if a.tvTryTranscode(tp, tp.resume) || a.tvFallbackVOD(tp, tp.resume) {
					return
				}
				tp.errMsg = a.tvRoutesFailed(tp, tvErrorText(err))
				return
			}
			tp.res = res
			if res.Message != "" {
				a.toast = res.Message
			}
			if len(res.Subs) > 0 {
				a.tvLoadSubtitle(tp, tvPickSubtitle(res.Subs))
			}
			if tp.streamURL() == "" {
				if a.tvTryTranscode(tp, tp.resume) || a.tvFallbackVOD(tp, tp.resume) {
					return
				}
				tp.errMsg = a.tvRoutesFailed(tp, tvErrorText(onOff(res.Parse || res.JX, tvbox.ErrNeedWebSniff, tvbox.ErrNoPlayableURL)))
				return
			}
			if res.Parse && !tvbox.IsDirectMediaURL(tp.streamURL()) {
				if a.tvTryTranscode(tp, tp.resume) || a.tvFallbackVOD(tp, tp.resume) {
					return
				}
				tp.errMsg = tvErrorText(tvbox.ErrNeedWebSniff)
				return
			}
			a.tvOpenStream(tp, tp.resume)
		})
	}()
}

// tvOpenStream opens tp's current stream address in the built-in player, or
// hands a VOD episode to the external one when 默认使用外部播放器打开 is on.
func (a *app) tvOpenStream(tp *tvPlayer, resume time.Duration) {
	a.tvOpenStreamCore(tp, resume, false)
}

func (a *app) tvOpenStreamCore(tp *tvPlayer, resume time.Duration, keepPaused bool) {
	t := a.tv
	if t == nil || t.svc == nil {
		return
	}
	url := tp.streamURL()
	if url == "" {
		tp.errMsg = tvErrorText(tvbox.ErrNoPlayableURL)
		return
	}
	if t.state.DefaultExternalPlayer && !tp.live && tp.cast == nil && tp.ext != tvExtBuiltIn {
		tp.resume = max(0, resume)
		a.tvHandoff(tp, true)
		return
	}
	tp.releasePlayer()
	ctx, cancel := context.WithCancel(context.Background())
	tp.cancel = cancel
	gen := tp.loadGen
	pauseOnOpen := a.pauseOnOpen()
	tp.loading, tp.errMsg = true, ""
	tp.status = onOff(tp.live, "正在连接直播源…", "正在打开视频流…")
	openFn := a.openTVStream
	if openFn == nil {
		openFn = openStreamPlayers
	}
	native := a.win != nil && media.NativeAvailable
	// SplitAudio: a change of speed would stall a video Media Foundation
	// plays with its sound (#26).
	client := onOff(tp.live, t.svc.LiveMediaClient(), t.svc.MediaClient())
	opts := media.StreamOptions{
		Headers:    tp.headers(),
		Client:     client,
		FilterAds:  !tp.live && t.state.AdsFiltered(),
		SplitAudio: !tp.live,
		AudioTrack: tp.wantAudioNum,
	}
	vod := !tp.live
	go func() {
		pl, err := openFn(ctx, url, opts, native, vod)
		a.post(func() { a.tvFinishStream(tp, gen, ctx, cancel, pl, resume, keepPaused || pauseOnOpen(), err) })
	}()
}

func (a *app) tvFinishStream(tp *tvPlayer, gen int, ctx context.Context, cancel context.CancelFunc, pl players, resume time.Duration, paused bool, err error) {
	t := a.tv
	if t == nil || t.player != tp || tp.loadGen != gen || ctx.Err() != nil {
		pl.close()
		cancel()
		return
	}
	tp.loading, tp.cancel, tp.status = false, nil, ""
	cancel()
	if err != nil {
		pl.close()
		if tp.live && tp.lineTries+1 < len(tp.channel.URLs) {
			tp.lineTries++
			tp.lineIdx = (tp.lineIdx + 1) % len(tp.channel.URLs)
			a.tvOpenStream(tp, 0)
			tp.status = fmt.Sprintf("线路 %d 不可用，正在切换线路 %d…", (tp.lineIdx+len(tp.channel.URLs)-1)%len(tp.channel.URLs)+1, tp.lineIdx+1)
			return
		}
		if a.tvTryTranscode(tp, resume) {
			return
		}
		if !tp.live && errors.Is(err, media.ErrNeedsExternalPlayer) {
			if _, ok := a.extPlayer(); ok && tp.ext != tvExtBuiltIn {
				tp.resume = max(0, resume)
				a.tvHandoff(tp, true)
				return
			}
			reason := strings.TrimPrefix(err.Error(), media.ErrNeedsExternalPlayer.Error()+": ")
			tp.errMsg = "内置播放器暂不支持此片源（" + reason + "），请点击「" + a.tvHandoffLabel() + "」使用外部播放器"
			return
		}
		if !tp.live && a.tvFallbackVOD(tp, resume) {
			return
		}
		tp.errMsg = "播放失败：" + tvErrorText(err)
		if !tp.live {
			tp.errMsg = a.tvRoutesFailed(tp, tp.errMsg)
		}
		return
	}
	tp.pl = pl
	tp.watch = pictureWatch{}
	tp.errMsg, tp.finished, tp.lineTries = "", false, 0
	a.tvSyncMKVTracks(tp)
	tp.applySpeed(a.speedOf(modeTVBox))
	tp.lastAt, tp.resume = 0, 0
	tp.startAt, tp.startPending = max(0, resume), !tp.live
	if !a.tvApplyStart(tp, tp.duration()) && resume > 0 && !tp.live {
		tp.seekMedia(resume) // checked again once the duration is known
	}
	volumeNow.Store(a.loudness())
	if c := tp.cast; c != nil {
		tp.paused = true // the renderer plays it
		if !c.pending && c.src != tp.streamURL() {
			a.tvCastTo(tp, c.dev)
		}
		return
	}
	tp.paused = paused
	if tp.paused {
		tp.pauseMedia()
	} else {
		tp.playMedia(a.sound(modeTVBox))
	}
}

// tvApplyStart settles where a freshly opened VOD stream starts once dur is
// known: the saved position (again, if the player dropped the early seek),
// else past the intro, else from the top. It reports whether it ran.
func (a *app) tvApplyStart(tp *tvPlayer, dur time.Duration) bool {
	if !tp.startPending || dur <= 0 {
		return false
	}
	tp.startPending = false
	resume := tp.startAt
	if resume >= dur-time.Second { // finished last time: start over
		resume = 0
	}
	intro := tvSec(tp.skip.IntroSec)
	at := tp.at()
	if resume == 0 && tp.startAt > 0 {
		at = 0 // the early seek's position no longer counts
	}
	switch {
	case resume > 0:
		if at+3*time.Second < resume {
			tp.seekMedia(resume)
		}
	case intro > 0 && !tp.introDone && tp.cast == nil && dur > intro+15*time.Second && at < intro:
		tp.introDone = true
		a.tvSeek(tp, intro)
		a.toast = "已跳过片头 " + tvClock(intro)
	case tp.startAt > 0: // the early seek went to a finished position
		a.tvSeek(tp, 0)
	}
	return true
}

// tvSelectStream switches to another quality of the resolved episode,
// keeping the position.
func (a *app) tvSelectStream(tp *tvPlayer, idx int) {
	if tp == nil || tp.res == nil || idx < 0 || idx >= len(tp.res.Streams) || idx == tp.streamIdx {
		return
	}
	pos := tp.currentPos()
	tp.streamIdx = idx
	tp.resetContainerTracks()
	a.tvOpenStream(tp, pos)
}

// tvSyncMKVTracks reads audio and embedded subtitle tracks from an active MKV
// playback stream and auto-enables a Chinese, forced, or default embedded
// subtitle when no external or AI subtitle is active.
func (a *app) tvSyncMKVTracks(tp *tvPlayer) {
	prov := tp.trackProvider()
	if prov == nil || tp.live {
		tp.audioTracks, tp.audioTrackNum, tp.embedSubs, tp.embedSubNum = nil, 0, nil, 0
		return
	}
	audio, activeAudio, subs := prov.MKVTracks()
	tp.audioTracks = audio
	tp.audioTrackNum = activeAudio
	tp.embedSubs = subs
	if tp.embedSubNum != 0 && !slices.ContainsFunc(subs, func(s media.SubtitleTrack) bool { return s.TrackNum == tp.embedSubNum }) {
		tp.embedSubNum = 0
	}
	if len(subs) > 0 && tp.subIdx < 0 && !a.aiSub.manualOn && !tp.embedSubAuto {
		tp.embedSubAuto = true
		if pick := tvPickEmbeddedSubtitle(subs); pick != 0 {
			tp.embedSubNum = pick
		}
	}
}

// tvPickEmbeddedSubtitle prefers a Chinese embedded subtitle (default/forced
// first), else a forced or default track, else 0.
func tvPickEmbeddedSubtitle(subs []media.SubtitleTrack) uint64 {
	var zhDefault, zhFirst, forced, def uint64
	for _, s := range subs {
		l := strings.ToLower(s.Language + " " + s.Name + " " + s.Label)
		isZH := false
		for _, k := range []string{"zh", "chi", "zho", "chs", "cht", "中", "简", "繁"} {
			if strings.Contains(l, k) {
				isZH = true
				break
			}
		}
		if isZH {
			if zhFirst == 0 {
				zhFirst = s.TrackNum
			}
			if (s.Default || s.Forced) && zhDefault == 0 {
				zhDefault = s.TrackNum
			}
		}
		if s.Forced && forced == 0 {
			forced = s.TrackNum
		}
		if s.Default && def == 0 {
			def = s.TrackNum
		}
	}
	switch {
	case zhDefault != 0:
		return zhDefault
	case zhFirst != 0:
		return zhFirst
	case forced != 0:
		return forced
	case def != 0:
		return def
	default:
		return 0
	}
}

// tvSelectAudioTrack switches the active MKV audio track by reopening the
// current stream with AudioTrack set, preserving playback position and pause
// state.
func (a *app) tvSelectAudioTrack(tp *tvPlayer, trackNum uint64) {
	if tp == nil || tp.live || trackNum == 0 || trackNum == tp.audioTrackNum {
		return
	}
	pos := tp.currentPos()
	wasPaused := tp.paused
	tp.wantAudioNum = trackNum
	a.tvOpenStreamCore(tp, pos, wasPaused)
}

func (a *app) tvSelectEmbeddedSubtitle(tp *tvPlayer, trackNum uint64) {
	if tp == nil {
		return
	}
	a.tvLoadSubtitle(tp, -1)
	tp.embedSubNum = trackNum
	tp.embedSubAuto = true
}

// tvSwitchMovy4K plays the episode from the Movy 4K overseas upstream,
// looking up the title's TMDB / IMDb IDs first. The current picture keeps
// playing until a stream is found.
func (a *app) tvSwitchMovy4K(tp *tvPlayer) {
	a.tvFetchMovy4K(tp, false)
}

// tvFetchMovy4K is the switch's fetch core, shared with episode changes in
// 4K mode: those fall back to the site's stream when the episode is missing
// overseas instead of leaving a dead picture.
func (a *app) tvFetchMovy4K(tp *tvPlayer, episodeFallback bool) {
	t := a.tv
	if t == nil || tp == nil || tp.live || tp.movyLoading {
		return
	}
	extra := t.extra()
	if extra == nil {
		a.toast = "当前客户端不支持 4K 海外源"
		return
	}
	rawTitle, year, series, key := tp.title(), tp.year(), tp.series(), tp.stageKey()
	queryTitle, parsedSeason, parsedYear := tvbox.ParseVodTitle(rawTitle)
	if queryTitle == "" {
		queryTitle = rawTitle
	}
	if year == "" && parsedYear != "" {
		year = parsedYear
	}
	if parsedSeason > 0 {
		series = true
	}
	if tp.meta == nil {
		tp.meta = t.lookupTMDBHint(rawTitle, year, series)
	}
	tp.movyLoading = true
	tp.movyGen++
	gen := tp.movyGen
	meta := tp.meta
	tmdbKey := strings.TrimSpace(t.state.TMDBKey)
	node := tp.movyNode
	season, ep := tp.seasonEpisode()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*tvRequestTimeout)
		defer cancel()
		var tmdbID int
		var imdbID string
		if meta != nil {
			tmdbID, _ = strconv.Atoi(meta.TMDBID)
			imdbID = meta.IMDbID
		}
		var lookupErr error
		if tmdbID <= 0 {
			if m, err := extra.LookupEveryfilm(ctx, queryTitle, year, series); err == nil && m != nil {
				meta = m
				tmdbID, _ = strconv.Atoi(m.TMDBID)
				imdbID = m.IMDbID
			} else if err != nil {
				lookupErr = err
			}
		}
		if tmdbID <= 0 && tmdbKey != "" {
			if m, err := extra.LookupTMDB(ctx, tmdbKey, queryTitle, year, series); err == nil && m != nil {
				if meta == nil {
					meta = m
				} else {
					cp := *meta
					cp.TMDBID = tvFirst(cp.TMDBID, m.TMDBID)
					cp.OriginalTitle = tvFirst(cp.OriginalTitle, m.OriginalTitle)
					cp.Year = tvFirst(cp.Year, m.Year)
					meta = &cp
				}
				tmdbID, _ = strconv.Atoi(meta.TMDBID)
				imdbID = meta.IMDbID
				lookupErr = nil
			} else if err != nil {
				lookupErr = err
			}
		}
		var res *tvbox.MovyResult
		var err error
		if tmdbID <= 0 {
			if lookupErr != nil && !errors.Is(lookupErr, tvbox.ErrEveryfilmNotFound) && !errors.Is(lookupErr, tvbox.ErrTMDBNotFound) {
				err = fmt.Errorf("元数据查询失败（%s）", tvErrorText(lookupErr))
			} else {
				err = tvbox.ErrTMDBNotFound
			}
		} else {
			res, err = extra.FetchMovy4K(ctx, tmdbID, imdbID, queryTitle, year, series, node, season, ep)
		}
		a.post(func() {
			if a.tv != t || t.player != tp {
				return
			}
			if meta != nil && (tp.meta == nil || tp.meta.TMDBID == "") {
				tp.meta = meta
			}
			if tp.movyGen != gen || tp.stageKey() != key {
				return
			}
			tp.movyLoading = false
			if err != nil {
				if episodeFallback {
					a.toast = "本集没有 4K 海外源，已切回站内源"
					a.tvResolve(tp)
					return
				}
				a.toast = "4K 海外源匹配失败：" + tvErrorText(err)
				return
			}
			if !a.tvPlayMovy(tp, res) {
				if episodeFallback {
					a.toast = "本集没有 4K 海外源，已切回站内源"
					a.tvResolve(tp)
					return
				}
				a.toast = "没有找到「" + rawTitle + "」的 4K 海外源"
			}
		})
	}()
}

// tvBackToSiteSource leaves the 4K stream for the site's one, picking the
// picture up where it was.
func (a *app) tvBackToSiteSource(tp *tvPlayer) {
	if tp == nil || !tp.movy4K || tp.movyLoading {
		return
	}
	pos := tp.currentPos()
	a.tvPlayEpisodeCore(tp, tp.routeIdx, tp.epIdx, pos, false)
	a.toast = "已切回站内源"
}

// tvPlayMovy opens res in place of the site's stream at the same position,
// with its qualities in 画质 and its subtitles in 字幕. It reports false when
// res has nothing playable.
func (a *app) tvPlayMovy(tp *tvPlayer, res *tvbox.MovyResult) bool {
	if res == nil {
		return false
	}
	var streams []tvbox.PlayStream
	var first tvbox.MovyStream
	for _, s := range res.Streams {
		if s.URL == "" {
			continue
		}
		if len(streams) == 0 {
			first = s
		}
		label := s.Quality
		if label == "" && s.Height > 0 {
			label = fmt.Sprintf("%dp", s.Height)
		}
		streams = append(streams, tvbox.PlayStream{Label: label, URL: s.URL})
	}
	if len(streams) == 0 {
		return false
	}
	pos := tp.currentPos()
	if tp.cancel != nil { // a resolve still in flight would replace this stream
		tp.cancel()
	}
	tp.loadGen++
	tp.res = &tvbox.PlayResult{URL: first.URL, Streams: streams, Headers: first.Headers, Subs: res.Subs}
	tp.streamIdx = 0
	tp.movy4K = true
	tp.movyNodeUsed = tvFirst(res.Provider, first.Provider)
	tp.resetContainerTracks()
	a.tvLoadSubtitle(tp, onOff(len(res.Subs) > 0, tvPickSubtitle(res.Subs), -1))
	a.tvOpenStream(tp, pos)
	a.toast = "已切换 4K 海外源（" + tvJoin(tvFirst(res.Provider, first.Provider), tvFirst(streams[0].Label, "原画")) + "）"
	return true
}

// tvSearchOnlineSubs looks up subtitles for the episode on the open web and
// adds the new ones to the 字幕 menu.
func (a *app) tvSearchOnlineSubs(tp *tvPlayer) {
	t := a.tv
	if t == nil || tp == nil || tp.live || tp.onlineSubLoading {
		return
	}
	extra := t.extra()
	if extra == nil {
		a.toast = "当前客户端不支持在线字幕"
		return
	}
	if tp.meta == nil {
		tp.meta = t.lookupTMDBHint(tp.title(), tp.year(), tp.series())
	}
	q := tvbox.OnlineSubQuery{
		Title:   tp.title(),
		Year:    tp.year(),
		IsTV:    tp.series(),
		TMDBKey: strings.TrimSpace(t.state.TMDBKey),
	}
	if q.IsTV {
		q.Season, q.Episode = tp.seasonEpisode()
	}
	if m := tp.meta; m != nil {
		q.TMDBID, q.IMDbID = m.TMDBID, m.IMDbID
	}
	tp.onlineSubLoading = true
	key := tp.stageKey()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvRequestTimeout)
		subs, err := extra.SearchOnlineSubtitles(ctx, q)
		cancel()
		a.post(func() {
			if a.tv != t || t.player != tp {
				return
			}
			tp.onlineSubLoading = false
			if tp.stageKey() != key {
				return
			}
			if err != nil {
				a.toast = "在线字幕搜索失败：" + tvErrorText(err)
				return
			}
			if tp.res == nil {
				tp.res = &tvbox.PlayResult{}
			}
			if tp.onlineSubs == nil {
				tp.onlineSubs = make(map[string]bool)
			}
			seen := make(map[string]bool, len(tp.res.Subs))
			for _, s := range tp.res.Subs {
				seen[s.URL] = true
			}
			added := 0
			for _, s := range subs {
				if s.URL == "" || seen[s.URL] {
					continue
				}
				seen[s.URL], tp.onlineSubs[s.URL] = true, true
				tp.res.Subs = append(tp.res.Subs, s)
				added++
			}
			a.toast = onOff(added > 0, fmt.Sprintf("找到 %d 条在线字幕，在字幕菜单里选择", added), "没有找到新的在线字幕")
		})
	}()
}

func (a *app) tvAfterPanLogin(tp *tvPlayer) {
	if tp != nil && tp.pendingRoute != "" {
		a.tvLoadDetail(tp)
	} else if tp.failed() {
		a.tvRetry(tp)
	}
}

func (a *app) tvRetry(tp *tvPlayer) {
	switch {
	case tp.live:
		tp.lineTries = 0
		a.tvOpenStream(tp, 0)
	case !tp.detailLoaded:
		a.tvLoadDetail(tp)
	default:
		a.tvPlayEpisode(tp.routeIdx, max(0, tp.epIdx), tp.resume)
	}
}

func (a *app) tvToggleFavorite(tp *tvPlayer) {
	t := a.tv
	if t == nil || t.store == nil || tp == nil || tp.live {
		return
	}
	on, err := t.store.ToggleFavorite(tvbox.FavoriteEntry{
		SiteKey:  tp.site.Key,
		SiteName: tp.site.Name,
		VodID:    tp.vod.ID,
		Title:    tp.title(),
		CoverURL: tp.vod.CoverURL,
		Remarks:  tp.vod.Remarks,
		AddedAt:  time.Now(),
	})
	if err != nil {
		a.toast = "收藏失败：" + err.Error()
		return
	}
	tp.favorite = on
	a.toast = onOff(on, "已加入收藏", "已取消收藏")
}

// --- Live ---

// tvOpenLive plays ch from its first line, on a 直播 page over the current one.
func (a *app) tvOpenLive(ch tvbox.LiveChannel) {
	a.ensureTV()
	if len(ch.URLs) == 0 {
		a.toast = "这个频道没有可用线路"
		return
	}
	tp := &tvPlayer{live: true, channel: ch, subIdx: -1}
	a.tvPushPlayer(&tvPage{kind: tvPageLive, title: ch.Name}, tp)
	a.tvOpenStream(tp, 0)
}

func (a *app) tvSelectLine(tp *tvPlayer, idx int) {
	if tp == nil || !tp.live || idx < 0 || idx >= len(tp.channel.URLs) || idx == tp.lineIdx {
		return
	}
	tp.lineIdx, tp.lineTries = idx, 0
	a.tvOpenStream(tp, 0)
}

// --- Subtitles ---

// tvPickSubtitle prefers a Chinese track, else the first.
func tvPickSubtitle(subs []tvbox.SubtitleTrack) int {
	for i, s := range subs {
		l := strings.ToLower(s.Lang + " " + s.Name)
		for _, k := range []string{"zh", "chi", "chs", "cht", "中", "简", "繁"} {
			if strings.Contains(l, k) {
				return i
			}
		}
	}
	return 0
}

func (a *app) tvLoadSubtitle(tp *tvPlayer, idx int) {
	t := a.tv
	tp.subGen++
	tp.cues, tp.subLoading = nil, false
	tp.cueIndex = tvbox.SubtitleIndex{}
	tp.embedSubNum = 0
	if t == nil || t.svc == nil || tp.res == nil || idx < 0 || idx >= len(tp.res.Subs) {
		tp.subIdx = -1
		return
	}
	tp.subIdx, tp.subLoading, tp.embedSubAuto = idx, true, true
	gen, svc, track, hdrs := tp.subGen, t.svc, tp.res.Subs[idx], tp.res.Headers
	if tp.onlineSubs[track.URL] { // the stream's cookies and tokens stay with its host
		hdrs = nil
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tvRequestTimeout)
		cues, err := svc.FetchSubtitle(ctx, track, hdrs)
		index := tvbox.IndexSubtitles(cues)
		cancel()
		a.post(func() {
			if a.tv != t || tp.subGen != gen {
				return
			}
			tp.subLoading = false
			if err != nil {
				a.toast = "字幕加载失败：" + err.Error()
				return
			}
			tp.cues, tp.cueIndex = cues, index
		})
	}()
}

func tvSubtitleLabel(s tvbox.SubtitleTrack, idx int) string {
	return tvFirst(s.Name, s.Lang, fmt.Sprintf("字幕 %d", idx+1))
}

var tvBreakDots = strings.NewReplacer(".", ".\u200b", "_", "_\u200b")

// tvSubChoice is subtitle i in the menu, named name, the nth of that name:
// its language and source, and under them the release it was made for,
// which tells one language's tracks apart. tvbox names an online track
// "语言 · release · source".
func tvSubChoice(c *ui.Context, i int, name string, nth int, on bool) ui.Element {
	parts := strings.Split(name, " · ")
	title, release := name, ""
	switch {
	case len(parts) >= 3:
		title, release = parts[0]+" · "+parts[len(parts)-1], strings.Join(parts[1:len(parts)-1], " · ")
	case len(parts) == 2:
		title, release = parts[0], parts[1]
	}
	if nth > 1 {
		title = fmt.Sprintf("%s (%d)", title, nth)
		name = fmt.Sprintf("%s (%d)", name, nth)
	}
	b := ui.ButtonBase(c.Key(fmt.Sprint("tv-sub:", i))).Role(ui.RoleMenuItemRadio).Checked(on).Label(tl(name)).
		Column().Gap(2).Padding(6, 10).Radius(7).FocusRing(false)
	if b.Hovered() || b.FocusVisible() {
		b.Background(vid.press)
	}
	return b.Children(func() {
		ui.Text(c, tl(title)).FontSize(13).FontWeight(onOff(on, 700, 500)).TextColor(onOff(on, vid.accent, vid.text)).SingleLine()
		if release != "" { // a release name breaks at its dots, having no spaces
			ui.Text(c, tl(tvBreakDots.Replace(release))).FontSize(11.5).TextColor(vid.text.Alpha(0.55)).TextAlign(ui.Center).MaxLines(2)
		}
	})
}

// --- External player handoff ---

func (a *app) tvHandoffLabel() string {
	if p, ok := a.extPlayer(); ok {
		return "用 " + p.Name + " 打开"
	}
	return "外部播放"
}

// tvHandoff opens tp's stream in the player 设置 → 通用 chose, through the
// loopback proxy when the stream needs headers. By hand it pauses the
// built-in player, and without an external one copies the address. When auto
// (默认使用外部播放器打开) the episode belongs to the external player: the
// built-in one stays closed, and a missing or failing external player falls
// back to it.
func (a *app) tvHandoff(tp *tvPlayer, auto bool) {
	t := a.tv
	if t == nil || tp == nil {
		return
	}
	src := tp.streamURL()
	if src == "" {
		a.toast = "还没有可交给外部播放器的地址"
		return
	}
	player, ok := a.extPlayer()
	if !ok {
		if auto {
			a.toast = "没有找到外部播放器，已改用内置播放器"
			a.tvUseBuiltIn(tp)
			return
		}
		_ = copyText(src)
		a.toast = "没有找到 IINA / mpv / PotPlayer / VLC，已复制播放地址"
		return
	}
	if auto {
		tp.releasePlayer()
		tp.loading, tp.errMsg, tp.status = true, "", "正在交给 "+player.Name+"…"
	}
	gen, res := tp.loadGen, tp.res
	headers := tp.headers()
	title := tp.title()
	if ep, ok := tp.episode(); ok && !tp.live {
		title = tvJoin(title, ep.Name)
	}
	vod := !tp.live
	filterAds := vod && t.state.AdsFiltered()
	client := onOff(tp.live, t.svc.LiveMediaClient(), t.svc.MediaClient())
	launch := a.launchExternalPlayer
	if launch == nil {
		launch = tvbox.LaunchExternalPlayer
	}
	t.releaseExtProxy()
	a.toast = "正在交给 " + player.Name + "…"
	go func() {
		target, release := src, func() {}
		if len(headers) > 0 && (strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://")) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			u, rel, err := media.ExposeProxy(ctx, src, media.StreamOptions{Headers: headers, Client: client, FilterAds: filterAds}, vod)
			cancel()
			if err == nil {
				target, release, headers = u, rel, nil
			}
		}
		err := launch(player, target, title, headers)
		a.post(func() {
			current := a.tv == t && t.player == tp && tp.loadGen == gen
			if err != nil {
				release()
				a.toast = "外部播放器启动失败：" + err.Error()
				if auto && current {
					a.toast += "，已改用内置播放器"
					a.tvUseBuiltIn(tp)
				}
				return
			}
			if a.tv != t {
				release()
				return
			}
			t.releaseExtProxy()
			t.extProxyRelease = release
			if !auto && current && tp.pl.vp != nil && !tp.paused {
				tp.paused = true
				a.tvCheckpoint(true)
				tp.pauseMedia()
			}
			a.toast = "已用 " + player.Name + " 打开"
			// Leaving MyTV mid-launch bumps loadGen, but the player did open this
			// address, so the episode is still marked handed and not relaunched.
			if auto && t.player == tp && tp.res == res && tp.ext != tvExtBuiltIn {
				if current {
					tp.loading, tp.status = false, ""
				}
				tp.ext, tp.extName = tvExtHanded, player.Name
				a.tvCheckpoint(true)
			}
		})
	}()
}

// tvUseBuiltIn plays the episode in the built-in player from where it was,
// overriding 默认使用外部播放器打开 until the next episode.
func (a *app) tvUseBuiltIn(tp *tvPlayer) {
	tp.ext, tp.extName = tvExtBuiltIn, ""
	a.tvOpenStream(tp, tp.resume)
}

// --- Tick ---

// tvRoutesFailed is what the player says when the episode failed with
// cause: that each route was tried, after a round of 自动换线路.
func (a *app) tvRoutesFailed(tp *tvPlayer, cause string) string {
	if !a.dramaAutoLine() || tp.live || len(tp.triedRoutes) == 0 {
		return cause
	}
	return allLinesTried(len(tp.triedRoutes)+1, cause)
}

func (a *app) tvTick(tp *tvPlayer, at, dur time.Duration) {
	t := a.tv
	if t == nil || tp.pl.vp == nil {
		return
	}
	// An episode's route that fails as it plays, or plays dramaLineWait with
	// no picture, gives way to the next (#1064).
	if !tp.live && !tp.loading && tp.cast == nil && tp.remoteLib == nil && !tp.movy4K && a.dramaAutoLine() {
		// A decoder Windows lacks is not the route's fault: its install
		// offer stays.
		verr := tp.pl.vp.Err()
		failed := verr != nil && !errors.Is(verr, io.EOF) && !hg.ClassifyError(verr).CanInstallCodec
		if stalled := tp.watch.stalled(a.clockNow(), tp.pl.vp, tp.paused); failed || stalled {
			if a.tvFallbackVOD(tp, tp.currentPos()) {
				return
			}
			if len(tp.triedRoutes) > 0 {
				cause := "都没有画面"
				if failed {
					cause = "播放失败：" + tvErrorText(verr)
				}
				tp.releasePlayer()
				tp.errMsg = a.tvRoutesFailed(tp, cause)
				return
			}
		}
	}
	if tp.seeking {
		if tp.isSeeking() {
			return
		}
		tp.seeking = false
		tp.lastAt = at
		return
	}
	if tp.live || a.tvApplyStart(tp, dur) {
		return
	}
	if tp.paused || tp.finished {
		return
	}
	skipOutro := tp.skip.inOutro(at, dur) && tp.epIdx+1 < len(tp.episodes())
	if skipOutro || tp.ended(at, dur) {
		if skipOutro {
			a.toast = "已跳过片尾，播放下一集"
		}
		a.tvFinish(tp)
		return
	}
	tp.lastAt, tp.resume = at, at
	a.tvCheckpoint(false)
}

// tvFinish ends the episode playing: the next one plays, or it stops at the
// end. Playback reaching the end calls it, and so does a seek that runs into
// the end (#739).
func (a *app) tvFinish(tp *tvPlayer) {
	t := a.tv
	tp.finished = true
	a.tvCheckpoint(true)
	if tp.epIdx+1 < len(tp.episodes()) {
		gen := tp.loadGen
		a.post(func() {
			if a.tv != t || t.player != tp || tp.loadGen != gen || !tp.finished {
				return
			}
			if next := tp.epIdx + 1; next < len(tp.episodes()) {
				a.tvPlayEpisode(tp.routeIdx, next, 0)
			} else {
				tp.paused = true
				tp.pauseMedia()
			}
		})
	} else {
		tp.paused = true
		tp.pauseMedia()
	}
}

// --- Views ---

func (a *app) tvPlayerView(c *ui.Context, t *tvApp) {
	tp := t.player
	if tp == nil {
		return
	}
	winW, _ := a.roomSize(c)
	if !tp.drawerInit {
		tp.drawerOpen = tp.drawerFull.start(a.theater, winW >= rrPlayerDrawerDefaultMinW)
		tp.drawerInit = true
	}
	tp.drawerFull.follow(a.theater, &tp.drawerOpen)
	if a.theater {
		ui.Row(c.Key("tv-player-row")).Grow(1).AlignItems(ui.Stretch).Children(func() {
			a.tvStage(c, t, tp)
			if tp.drawerOpen {
				a.theaterSide(c, "tv-theater-drawer", sideW(winW), func() { a.tvDrawer(c, t, tp, sideW(winW)) })
			}
		})
		return
	}
	inset := rrPageInset(winW)
	ui.Row(c.Key("tv-player-row")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Gap(18).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c.Key("tv-watch-main")).Grow(1).MinWidth(0).MinHeight(0).Gap(12).AlignItems(ui.Stretch).Children(func() {
			a.tvStage(c, t, tp)
			a.tvWatchHeader(c, tp)
		})
		if tp.drawerOpen {
			a.tvDrawer(c, t, tp, sideW(winW))
		}
	})
}

func (a *app) tvWatchHeader(c *ui.Context, tp *tvPlayer) {
	ui.Row(c.Key("tv-watch-head")).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, tl(tp.title())).FontSize(17).FontWeight(700).TextColor(pal.strong).SingleLine()
			var meta string
			if tp.live {
				meta = tvJoin(tp.channel.Group, fmt.Sprintf("线路 %d/%d", tp.lineIdx+1, len(tp.channel.URLs)))
			} else {
				ep, _ := tp.episode()
				route, _ := tp.route()
				meta = tvJoin(tp.site.Name, route.Flag, ep.Name, tp.vod.Year, tp.vod.Area)
			}
			ui.Text(c, tl(meta)).FontSize(12.5).TextColor(pal.muted).SingleLine()
		})
		if !tp.live {
			fav := ui.ButtonBase(c.Key("tv-fav")).Height(32).PaddingX(12).Gap(6).Radius(16).AlignItems(ui.Center).
				FocusRing(false).Label(tl(onOff(tp.favorite, "取消收藏", "收藏")))
			fav.Background(onOff(fav.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, onOff(tp.favorite, pal.accent.Alpha(0.5), pal.pillBorder)).Children(func() {
				ui.Icon(c, onOff(tp.favorite, iconHeartFill, iconHeart)).Size(14, 14).TextColor(onOff(tp.favorite, pal.accent, pal.text))
				ui.Text(c, tl(onOff(tp.favorite, "已收藏", "收藏"))).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
			})
			if fav.Clicked() {
				a.tvToggleFavorite(tp)
			}
		}
		ext := ui.ButtonBase(c.Key("tv-ext-head")).Height(32).PaddingX(12).Gap(6).Radius(16).AlignItems(ui.Center).
			FocusRing(false).Label(tl(a.tvHandoffLabel()))
		ext.Background(onOff(ext.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
			ui.Icon(c, iconShare).Size(14, 14).TextColor(pal.text)
			ui.Text(c, tl(a.tvHandoffLabel())).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
		})
		if ext.Clicked() {
			a.tvHandoff(tp, false)
		}
		if !tp.drawerOpen && iconButton(c.Key("tv-drawer-open"), iconLayers, 16, pal.muted, "展开侧栏").Clicked() {
			tp.drawerOpen = true
		}
	})
}

func (a *app) tvStage(c *ui.Context, t *tvApp, tp *tvPlayer) {
	if tp.pl.vp != nil && !tp.live && !tp.finished && !tp.loading && tp.errMsg == "" {
		if err := tp.pl.vp.Err(); err != nil && !errors.Is(err, io.EOF) {
			pos := tp.currentPos()
			if pos <= 0 {
				pos = max(tp.lastAt, tp.startAt)
			}
			a.tvTryTranscode(tp, pos)
		}
	}
	radius := onOff(a.theater && !tp.drawerOpen, float32(0), 10)
	box := ui.Box(c.Key("tv-stage")).Grow(1).MinHeight(240).Clip().Radius(radius).Background(ui.RGB(0, 0, 0))
	if nativePlayer(tp.pl.vp) {
		box.Background(ui.Color{})
	}
	box.Children(func() {
		picture := ui.Box(c.Key("tv-picture")).Absolute().Top(0).Left(0).Right(0).Bottom(0).HandleInput(a.videoInput(a.tvTogglePlay))
		bounds := box.Bounds()
		px, py, over := box.PointerPosition()
		overBar := over && bounds.H > 0 && py >= bounds.H-96
		pinned := tp.paused || tp.dragging || tp.errMsg != "" || tp.detailErr != "" ||
			tp.menuOpen() || overBar || tp.hud.overlayHovered
		wantControls, hideIn := tp.hud.want(c.Now(), px, py, over, pinned)
		a.clearStage = true
		if hideIn > 0 {
			c.After(hideIn)
		}
		alpha := box.AnimateTo("tv-controls-alpha", onOff(wantControls, float32(1), 0), ui.Animation{Duration: 200 * time.Millisecond})
		if !wantControls {
			box.Cursor(ui.CursorNone)
			picture.Cursor(ui.CursorNone)
		}
		picture.Children(func() {
			if tp.pl.vp != nil {
				a.mainVideo.video(c, tp.pl.vp, false, ui.Element{}, radius).Fill().Fit(ui.Contain)
			}
			if !videoPictureReady(tp.pl.vp) && !tp.live && t.img != nil && tp.vod.CoverURL != "" {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGB(0, 0, 0)).PassThrough().Children(func() {
					if bmp := t.img.get(tp.vod.CoverURL); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain).Opacity(0.5).PassThrough()
					}
				})
			}
			if tp.paused && tp.pl.vp != nil && tp.errMsg == "" {
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
					ui.Icon(c, iconPlay).Size(60, 60).TextColor(white).Opacity(0.85)
				})
			}
		})

		at, dur := tp.at(), tp.duration()
		a.tvTick(tp, at, dur)
		if tp.pl.vp != nil && !tp.paused {
			c.After(250 * time.Millisecond)
		}

		a.tvDanmakuLayer(c, tp, bounds, overBar || !wantControls) // a hidden cursor holds none (#889)
		subBottom := onOff(wantControls, float32(76), 28)
		hasNative := tp.subLoading || tp.hasSubtitleActive()
		if !a.syncAndDrawAISubtitle(c, "tv", tp.aiSubSource(), at, tp.paused, hasNative, subBottom, bounds.H) {
			a.tvSubtitleOverlay(c, tp, at, subBottom, bounds.H)
		}
		a.tvStageStatus(c, tp)
		a.boostBadge(c)
		a.stageIndicator(c)
		a.drawStageClock(c, a.fullScreen(), alpha)

		if a.theater && !a.fullScreen() {
			ui.Box(c.Key("tv-theater-drag")).Absolute().Top(0).Left(0).Right(0).Height(theaterDragH).DragWindow()
		}
		tp.hud.overlayHovered = a.tvStageTop(c, tp, alpha, wantControls)
		a.tvControls(c, tp, at, dur, bounds.W, alpha, wantControls)
		if !a.clear && tp.pl.vp != nil {
			a.miniProgress(c, "tv-mini-progress", tp.at, dur, !tp.paused, alpha, pal.accent)
		}
	})
}

// tvSubtitleOverlay draws the external or container-embedded subtitle cue at at.
func (a *app) tvSubtitleOverlay(c *ui.Context, tp *tvPlayer, at time.Duration, bottom, stageH float32) {
	if a.clear {
		return
	}
	text := tp.activeSubtitle(at)
	if text == "" {
		return
	}
	ui.Row(c.Key("tv-subtitle-layer")).Absolute().Left(48).Right(48).Bottom(bottom).
		Justify(ui.Center).AlignItems(ui.End).PassThrough().ZIndex(6).Children(func() {
		size := a.subtitleFont(stageH)
		ui.Box(c.Key("tv-subtitle-pill")).MaxWidth(size*44).Padding(size*0.36, size*0.82).Radius(10).
			Background(ui.RGBA(0, 0, 0, 0.62)).PassThrough().Children(func() {
			ui.Text(c, tl(text)).FontSize(size).FontWeight(600).TextColor(white).MaxLines(3).TextAlign(ui.Center).PassThrough()
		})
	})
}

// tvStageTop is the stage's top strip: title in 网页全屏, and the banner
// suggesting an external player for streams that need one.
func (a *app) tvStageTop(c *ui.Context, tp *tvPlayer, alpha float32, active bool) bool {
	hint := ""
	if tp.res != nil && !tp.hintDismissed && tp.errMsg == "" && tp.ext != tvExtHanded {
		hint = tp.res.NeedExternalHint
		if hint == "" && tp.res.Parse {
			hint = "这条线路来自解析接口，内置播放器可能无法播放；推荐用外部播放器打开"
		}
	}
	showTitle := !a.clear && (a.theater || a.fullScreen()) && (alpha > 0.01 || active)
	if hint == "" && !showTitle {
		return false
	}
	hovered := false
	padL, padR := a.windowButtonsInset(c, 16)
	// The column takes no pointer, which goes to tv-theater-drag under it
	// past its rows; the title row moves the window itself (#31).
	col := ui.Column(c.Key("tv-stage-top")).Absolute().Top(0).Left(0).Right(0).Padding(12, padR, 12, padL).Gap(8).ZIndex(12).PassThrough()
	col.Children(func() {
		if showTitle {
			row := ui.Row(c.Key("tv-stage-title")).Gap(10).AlignItems(ui.Center).Opacity(alpha)
			if !active {
				row.PassThrough()
			} else if a.theater && !a.fullScreen() {
				row.DragWindow()
			}
			row.Children(func() {
				if a.theater {
					back := iconButton(c.Key("tv-theater-back"), iconBack, 18, white, "退出网页全屏")
					hovered = hovered || back.Hovered()
					if back.Clicked() {
						a.setFullScreen(false)
					}
				}
				ui.Text(c, tl(tp.title())).FontSize(15).FontWeight(700).TextColor(white).SingleLine().Shrink(1).MinWidth(0)
				if ep, ok := tp.episode(); ok && !tp.live {
					ui.Row(c).Height(24).PaddingX(9).Radius(12).AlignItems(ui.Center).Background(ui.RGBA(255, 255, 255, 0.16)).Children(func() {
						ui.Text(c, tl(ep.Name)).FontSize(12).FontWeight(600).TextColor(white).SingleLine().MaxWidth(240)
					})
				}
			})
		}
		if hint != "" {
			banner := ui.Row(c.Key("tv-ext-hint")).AlignSelf(ui.Center).MaxWidth(640).Padding(8, 8, 8, 14).Gap(10).Radius(12).
				AlignItems(ui.Center).Background(ui.RGBA(20, 18, 32, 0.72)).Border(1, ui.RGBA(255, 255, 255, 0.14))
			hovered = hovered || banner.Hovered()
			banner.Children(func() {
				ui.Icon(c, iconInfo).Size(15, 15).TextColor(pal.accent)
				ui.Text(c, tl(hint)).FontSize(12.5).TextColor(white).MaxLines(2).Grow(1).Shrink(1).MinWidth(0)
				if tvPrimaryButton(c, "tv-ext-hint-go", a.tvHandoffLabel(), 28) {
					a.tvHandoff(tp, false)
				}
				if iconButton(c.Key("tv-ext-hint-close"), iconClose, 12, ui.RGBA(255, 255, 255, 0.7), "关闭提示").Clicked() {
					tp.hintDismissed = true
				}
			})
		}
	})
	return hovered
}

func (a *app) tvStageStatus(c *ui.Context, tp *tvPlayer) {
	errMsg := tp.errMsg
	var codecInfo hg.ErrorInfo
	if errMsg == "" && tp.pl.vp != nil && tp.pl.vp.Err() != nil && !errors.Is(tp.pl.vp.Err(), io.EOF) {
		errMsg = "播放失败：" + tp.pl.vp.Err().Error()
		if codecInfo = hg.ClassifyError(tp.pl.vp.Err()); codecInfo.CanInstallCodec {
			msg := "Windows 缺少这个视频的解码器，多半是 HEVC(H.265)。点「一键安装」装上微软官方免费的 HEVC 视频扩展，装好会自动重新播放"
			if codecInfo.CodecUnlicensed {
				msg = codecInfo.Message
			}
			errMsg = a.hevcFixMessage(msg, codecInfo.Code)
		}
	}
	if errMsg == "" && tp.detailErr != "" {
		errMsg = tp.detailErr
	}
	shown := errMsg
	if shown != "" && tp.pl.vp != nil && tp.pl.vp.Err() != nil { // the cause, which the HEVC offer's words replace
		shown = tp.pl.vp.Err().Error()
	}
	tp.pl.logShown("tvbox", tp.vod.Title, shown)
	if errMsg != "" {
		ui.Column(c.Key("tv-player-err")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Padding(24).Gap(14).
			Background(ui.RGBA(0, 0, 0, 0.7)).ZIndex(14).Children(func() {
			ui.Text(c, tl(errMsg)).FontSize(13.5).TextColor(white).MaxLines(4).TextAlign(ui.Center).MaxWidth(520)
			if tp.qrApp != "" {
				ui.Text(c, tl("这个片源要先登录网盘：点「重新扫码」，用"+tvScanApp(tp.qrApp)+" 扫一扫，登录后关掉弹窗就会重新播放")).
					FontSize(12.5).TextColor(white.Alpha(0.75)).MaxLines(3).TextAlign(ui.Center).MaxWidth(520)
			}
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if tp.qrApp != "" {
					// 饭太硬's spider shows its code once per engine run when playing; its
					// config center's login list gives a fresh one any time.
					busy := a.tv.netdiskBusy
					if tvPrimaryButton(c, "tv-err-rescan", onOff(busy, "打开中…", "重新扫码"), 32) && !busy {
						if _, ok := tvConfigCenterSite(a.tv); ok {
							a.tvOpenNetdiskLogin(tp.qrApp, tp)
						} else {
							a.tvRetry(tp)
						}
					}
				} else if a.tv != nil && a.tv.quarkAuth() != nil {
					prov := tvDetectPanProvider(errMsg)
					relogin := tvNeedsPanRelogin(errMsg)
					switch {
					case prov == "config":
						if tvPrimaryButton(c, "tv-err-pan-cfg", "打开内置配置中心", 32) {
							a.tvOpenPanConfigOrInteractive(tvDetectPanApp(errMsg), tp)
						}
					case prov != "" && relogin:
						p := tvPanProviderByID(prov)
						if tvPrimaryButton(c, "tv-err-pan-relogin", "切换"+p.name+"账号", 32) {
							a.tvResetAndOpenPanLogin(prov)
						}
					case prov != "":
						p := tvPanProviderByID(prov)
						if tvPrimaryButton(c, "tv-err-pan", "登录"+p.name, 32) {
							a.tvOpenPanLogin(prov)
						}
					case tvNeedsNetdiskLogin(errMsg):
						if tvPrimaryButton(c, "tv-err-pan-cfg", "打开内置配置中心", 32) {
							a.tvOpenPanConfigOrInteractive(tvDetectPanApp(errMsg), tp)
						}
					}
				}
				if codecInfo.CanInstallCodec {
					a.hevcFixButtons(c, "tv", codecInfo, func() { a.tvRetry(tp) })
				}
				if tp.streamURL() != "" && tvPrimaryButton(c, "tv-err-ext", a.tvHandoffLabel(), 32) {
					a.tvHandoff(tp, false)
				}
				if ui.Button(c.Key("tv-err-retry"), tl("重试")).Clicked() {
					a.tvRetry(tp)
				}
				if tp.detailLoaded && len(tp.detail.Routes) > 1 && ui.Button(c.Key("tv-err-route"), tl("换线路")).Clicked() {
					tp.drawerOpen, tp.drawerTab = true, tvDrawerEpisodes
				}
				if len(tp.altSources) > 1 && ui.Button(c.Key("tv-err-alt"), tl("换片源")).Clicked() {
					tp.drawerOpen, tp.drawerTab = true, tvDrawerEpisodes
				}
			})
		})
		return
	}
	if tp.ext == tvExtHanded && tp.pl.vp == nil && !tp.loading {
		ui.Column(c.Key("tv-ext-handed")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Padding(24).Gap(14).
			Background(ui.RGBA(0, 0, 0, 0.6)).ZIndex(14).Children(func() {
			ui.Text(c, tl("已交由 "+tp.extName+" 打开")).FontSize(15).FontWeight(600).TextColor(white)
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if tvPrimaryButton(c, "tv-ext-builtin", "改用内置播放器", 32) {
					a.tvUseBuiltIn(tp)
				}
				if ui.Button(c.Key("tv-ext-again"), tl("重新外部打开")).Clicked() {
					a.tvHandoff(tp, true)
				}
			})
		})
		return
	}
	if tp.seekWait.spinning(c, tp.pl.vp != nil && !tp.paused && !tp.finished, tp.currentPos()) {
		seekSpinner(c, "tv-seek-wait")
	}
	if tp.loading || tp.detailLoading {
		ui.Column(c.Key("tv-player-loading")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().ZIndex(13).Children(func() {
			ui.Row(c).Padding(10, 16).Radius(10).Background(ui.RGBA(0, 0, 0, 0.62)).PassThrough().Children(func() {
				ui.Text(c, tl(tvFirst(tp.status, "正在载入影片详情…"))).FontSize(13).TextColor(white).PassThrough()
			})
		})
	}
}

const (
	tvBarDrawer = iota
	tvBarNav
	tvBarStream
	tvBarAudio
	tvBarSub
	tvBarSpeed
	tvBarCast
	tvBarDanmaku
	tvBarSkip
	tvBarSplit // 分屏 (#166)
	tvBarExt
	tvBarRotate
)

const tvBarBase = 20 + 32 + 110 + 32 + 32 + 32 + 5*4 + 8

func (a *app) tvControls(c *ui.Context, tp *tvPlayer, at, dur time.Duration, w, alpha float32, active bool) {
	if alpha <= 0.01 && !active {
		return
	}
	multi := !tp.live && len(tp.episodes()) > 1
	streams := (tp.res != nil && len(tp.res.Streams) > 1) || (tp.live && len(tp.channel.URLs) > 1)
	hasMultiAudio := !tp.live && len(tp.audioTracks) >= 2
	subs := !tp.live || (tp.res != nil && len(tp.res.Subs) > 0) || len(tp.embedSubs) > 0 // VOD can always search online
	winW, _ := a.roomSize(c)
	fit := a.fitFor(c, tp.pl.vp, w, tvBarBase, sidePanel(&tp.drawerOpen, sideW(winW)))
	show := fitBar(w-fit.width(), tvBarBase, []float32{
		tvBarDrawer:  onOff(uiEnglish.Load(), float32(112), 61),
		tvBarNav:     onOff(multi, float32(70), 0),
		tvBarStream:  onOff(streams, float32(82), 0),
		tvBarAudio:   onOff(hasMultiAudio, float32(64), 0),
		tvBarSub:     onOff(subs, float32(64), 0),
		tvBarSplit:   36,
		tvBarSpeed:   onOff(!tp.live, float32(49), 0),
		tvBarCast:    onOff(tp.cast != nil, float32(62), 49),
		tvBarDanmaku: onOff(!tp.live, onOff(uiEnglish.Load(), float32(95), 52), 0),
		tvBarSkip:    onOff(!tp.live, dramaSkipWidth(), 0),
		tvBarExt:     110,
		tvBarRotate:  onOff(a.canShowRotateButton(), float32(rotationButtonSize+4), 0),
	})
	col := ui.Column(c.Key("tv-controls")).Absolute().Left(0).Right(0).Bottom(0).
		Opacity(alpha).Translate(0, (1-alpha)*8).Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.65), 180)
	if !active {
		col.PassThrough()
	}
	col.Children(func() {
		if !tp.live {
			a.tvProgress(c, tp, at, dur)
		}
		ui.Row(c).Height(44).PaddingX(10).Gap(4).AlignItems(ui.Center).Children(func() {
			icon, label := onOff(tp.paused, iconPlay, iconPause), onOff(tp.paused, "播放", "暂停")
			if iconButton(c.Key("tv-toggle"), icon, 16, white, label).Clicked() {
				a.tvTogglePlay()
			}
			if multi && show[tvBarNav] {
				n := len(tp.episodes())
				prev := iconButton(c.Key("tv-prev-ep"), iconBack, 15, onOff(tp.epIdx > 0, white, vid.faint), "上一集")
				if tp.epIdx <= 0 {
					prev.Disabled(true)
				} else if prev.Clicked() {
					a.tvStepEpisode(-1)
				}
				next := iconButton(c.Key("tv-next-ep"), iconNext, 15, onOff(tp.epIdx+1 < n, white, vid.faint), "下一集")
				if tp.epIdx+1 >= n {
					next.Disabled(true)
				} else if next.Clicked() {
					a.tvStepEpisode(1)
				}
			}
			if tp.live {
				ui.Row(c).Height(22).PaddingX(8).Gap(5).Radius(11).Margin(0, 6, 0, 4).AlignItems(ui.Center).Background(ui.RGBA(255, 59, 48, 0.85)).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(white)
					ui.Text(c, tl("直播")).FontSize(11.5).FontWeight(700).TextColor(white).SingleLine()
				})
			} else {
				shown := at
				if tp.dragging {
					shown = time.Duration(float64(dur) * float64(tp.dragAt))
				}
				playerClock(c, biliClock(shown), biliClock(dur)).Margin(0, 6, 0, 4)
			}
			ui.Box(c).Grow(1)
			if show[tvBarExt] && chip(c.Key("tv-ext"), a.tvHandoffLabel(), true).Clicked() {
				a.tvHandoff(tp, false)
			}
			if show[tvBarCast] {
				a.tvCastMenu(c, tp)
			}
			if streams && show[tvBarStream] {
				a.tvStreamMenu(c, tp)
			}
			if hasMultiAudio && show[tvBarAudio] {
				a.tvAudioMenu(c, tp)
			}
			if !tp.live {
				a.tvDanmakuMenu(c, tp, show[tvBarDanmaku])
			}
			if subs && show[tvBarSub] {
				a.tvSubMenu(c, tp)
			}
			if !tp.live && show[tvBarSpeed] {
				a.tvSpeedMenu(c, tp)
			}
			if !tp.live {
				a.dramaSkipMenu(c, show[tvBarSkip], "tv-skip", &tp.skip, at, dur, 0, func() { a.tvCloseMenus(tp) })
			}
			a.tvVolumeButton(c, tp)
			a.fitButton(c, "tv-fit", fit)
			if show[tvBarSplit] {
				a.splitButton(c)
			}
			if iconButton(c.Key("tv-theater"), onOff(a.theater && !a.fullScreen(), iconUnfill, iconFillWindow), 16, white, onOff(a.theater && !a.fullScreen(), "退出网页全屏", "网页全屏")).Clicked() {
				a.toggleTheater()
			}
			full := a.fullScreen()
			if show[tvBarRotate] {
				a.rotateVideoButton(c)
			}
			if iconButton(c.Key("tv-full"), onOff(full, iconShrink, iconExpand), 16, white, onOff(full, "退出全屏", "全屏")).Clicked() {
				a.toggleFullScreen()
			}
			if show[tvBarDrawer] && chip(c.Key("tv-drawer-toggle"), onOff(tp.drawerOpen, "收起栏", "展开栏"), tp.drawerOpen).Label(tl("切换侧栏")).Clicked() {
				tp.drawerOpen = !tp.drawerOpen
			}
		})
	})
}

func (a *app) tvProgress(c *ui.Context, tp *tvPlayer, at, dur time.Duration) {
	bar := ui.Box(c.Key("tv-progress")).Height(18).Margin(0, 12).Cursor(ui.CursorPointer).Label(tl("进度"))
	w := bar.Bounds().W
	frac := func(x float32) float32 {
		if w <= 0 {
			return 0
		}
		return max(0, min(1, x/w))
	}
	bar.HandleInput(func(ev ui.InputEvent) bool {
		switch {
		case ev.Kind == ui.InputPointerDown && ev.Button == 0 && dur > 0 && tp.pl.vp != nil:
			tp.dragging, tp.dragAt = true, frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerMove && tp.dragging:
			tp.dragAt = frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerUp && tp.dragging:
			tp.dragging = false
			if !ev.Canceled {
				a.tvSeek(tp, time.Duration(float64(dur)*float64(frac(ev.X))))
			}
			return true
		}
		return false
	})
	px, _, over := bar.PointerPosition()
	hot := over || tp.dragging
	pointer := onOff(tp.dragging, tp.dragAt, frac(px))
	accent := pal.accent
	bar.Draw(func(p *ui.Painter, rect ui.Rect) {
		f := float32(0)
		switch {
		case tp.dragging:
			f = tp.dragAt
		case dur > 0:
			f = min(1, float32(tp.at())/float32(dur))
			if !tp.paused && tp.pl.vp != nil {
				p.AnimationFrameRate(progressFPS)
			}
		}
		h := onOff(hot, float32(5), 3)
		y := rect.Y + rect.H/2 - h/2
		p.Fill(ui.Rect{X: rect.X - 1, Y: y - 1, W: rect.W + 2, H: h + 2}, ui.RGBA(0, 0, 0, 0.25), h/2+1)
		p.Fill(ui.Rect{X: rect.X, Y: y, W: rect.W, H: h}, ui.RGBA(255, 255, 255, 0.3), h/2)
		if hot && !tp.dragging && pointer > f {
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
			seekTip(c, nil, nil, w, pointer, hoverAt, biliClock(hoverAt)) // TVBox sources give no preview frames
		})
	}
}

func (tp *tvPlayer) menuOpen() bool {
	return tp.dm.open || tp.speedOpen || tp.volumeOpen || tp.streamOpen || tp.audioMenuOpen || tp.subMenuOpen || tp.skip.open || tp.castOpen
}

func (a *app) tvCloseMenus(tp *tvPlayer) {
	tp.speedOpen, tp.volumeOpen, tp.streamOpen, tp.audioMenuOpen, tp.subMenuOpen = false, false, false, false, false
	tp.skip.open, tp.castOpen, tp.dm.open = false, false, false
}

// --- DLNA 投屏 ---

// tvCastBackend is how MyTV reaches LAN renderers; tests swap it.
type tvCastBackend struct {
	discover func(context.Context) ([]tvbox.CastDevice, error)
	play     func(ctx context.Context, dev tvbox.CastDevice, mediaURL, title string) error
	stop     func(context.Context, tvbox.CastDevice) error
	expose   func(ctx context.Context, src string, opts media.StreamOptions, vod bool, host string) (string, func(), error)
}

var tvCastDefault = tvCastBackend{
	discover: tvbox.DiscoverCastDevices,
	play:     tvbox.CastPlay,
	stop:     tvbox.CastStop,
	expose:   media.ExposeLANProxy,
}

// tvCast is a player's DLNA session: the renderer, the stream it was sent
// (another one means sending again), and the LAN proxy serving it.
type tvCast struct {
	dev     tvbox.CastDevice
	src     string
	release func()
	pending bool // proxy + CastPlay in flight
	gen     int
}

func (c *tvCast) releaseProxy() {
	if c != nil && c.release != nil {
		c.release()
		c.release = nil
	}
}

// tvCastScan looks for renderers on the LAN, keeping the last list meanwhile.
func (a *app) tvCastScan() {
	t := a.tv
	if t == nil || t.castScanning {
		return
	}
	t.castScanGen++
	gen, discover := t.castScanGen, t.castBackend.discover
	t.castScanning, t.castErr = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		devs, err := discover(ctx)
		cancel()
		a.post(func() {
			if a.tv != t || t.castScanGen != gen {
				return
			}
			t.castScanning = false
			if err != nil && len(devs) == 0 {
				t.castErr = "扫描失败：" + err.Error()
				return
			}
			t.castDevices = devs
		})
	}()
}

// tvCastTo sends tp's stream to dev through a LAN proxy (headers, ad
// filtering) and pauses the built-in player.
func (a *app) tvCastTo(tp *tvPlayer, dev tvbox.CastDevice) {
	t := a.tv
	if t == nil || tp == nil {
		return
	}
	src := tp.streamURL()
	if src == "" {
		a.toast = "还没有可投屏的地址"
		return
	}
	gen := 1
	if prev := tp.cast; prev != nil {
		prev.releaseProxy()
		gen = prev.gen + 1
	}
	tp.cast = &tvCast{dev: dev, src: src, pending: true, gen: gen}
	if tp.pl.vp != nil && !tp.paused {
		tp.paused = true
		a.tvCheckpoint(true)
		tp.pauseMedia()
	}
	title := tp.title()
	if ep, ok := tp.episode(); ok && !tp.live {
		title = tvJoin(title, ep.Name)
	}
	vod := !tp.live
	opts := media.StreamOptions{Headers: tp.headers(), FilterAds: vod && t.state.AdsFiltered()}
	if t.svc != nil {
		opts.Client = onOff(tp.live, t.svc.LiveMediaClient(), t.svc.MediaClient())
	}
	be := t.castBackend
	a.toast = "正在投屏到 " + dev.Name + "…"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		target, release := src, func() {}
		if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
			if u, rel, err := be.expose(ctx, src, opts, vod, dev.Host); err == nil {
				target, release = u, rel
			}
		}
		err := be.play(ctx, dev, target, title)
		a.post(func() {
			if a.tv != t || t.player != tp || tp.cast == nil || tp.cast.gen != gen {
				release()
				return
			}
			tp.cast.pending = false
			if err != nil {
				release()
				tp.cast = nil
				a.toast = "投屏失败：" + err.Error()
				return
			}
			tp.cast.release = release
			a.toast = "已投屏到 " + dev.Name
		})
	}()
}

// tvCastStop ends tp's DLNA session: frees the LAN proxy and tells the
// renderer to stop.
func (a *app) tvCastStop(tp *tvPlayer) {
	if tp == nil || tp.cast == nil || a.tv == nil {
		return
	}
	c := tp.cast
	tp.cast = nil
	c.releaseProxy()
	stop := a.tv.castBackend.stop
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = stop(ctx, c.dev)
		cancel()
	}()
}

func (a *app) tvCastMenu(c *ui.Context, tp *tvPlayer) {
	t := a.tv
	btn := chip(c.Key("tv-cast"), onOff(tp.cast != nil, "投屏中", "投屏"), tp.cast != nil)
	if btn.Clicked() {
		open := !tp.castOpen
		a.tvCloseMenus(tp)
		tp.castOpen = open
		if open {
			a.tvCastScan()
		}
	}
	barMenu(c, "tv-cast-menu", btn, &tp.castOpen, 232, func() {
		ui.Row(c.Key("tv-cast-head")).Height(30).PaddingX(8).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("投屏到电视")).FontSize(12.5).FontWeight(700).TextColor(vid.text).Grow(1).SingleLine()
			re := ui.ButtonBase(c.Key("tv-cast-rescan")).Height(24).PaddingX(8).Radius(6).Center().FocusRing(false).Label(tl("重新扫描"))
			if re.Hovered() {
				re.Background(vid.press)
			}
			re.Children(func() {
				ui.Text(c, tl(onOff(t.castScanning, "扫描中…", "重新扫描"))).FontSize(12).TextColor(vid.accent).SingleLine()
			})
			if t.castScanning {
				re.Disabled(true)
			} else if re.Clicked() {
				a.tvCastScan()
			}
		})
		devs := t.castDevices
		if cur := tp.cast; cur != nil && !slices.ContainsFunc(devs, func(d tvbox.CastDevice) bool { return d.ID == cur.dev.ID }) {
			devs = append([]tvbox.CastDevice{cur.dev}, devs...)
		}
		for _, d := range devs {
			cur := tp.cast != nil && tp.cast.dev.ID == d.ID
			name := tvFirst(d.Name, d.Host, d.ID)
			if cur && tp.cast.pending {
				name += "（连接中…）"
			}
			if choice(c.Key("tv-cast-dev:"+d.ID), name, cur).Clicked() && !cur {
				tp.castOpen = false
				a.tvCastTo(tp, d)
			}
		}
		switch {
		case t.castErr != "":
			ui.Text(c, tl(t.castErr)).FontSize(12).TextColor(vid.faint).MaxLines(3).Padding(6, 8)
		case len(devs) == 0 && t.castScanning:
			ui.Text(c, tl("正在搜索局域网里的电视…")).FontSize(12).TextColor(vid.faint).Padding(6, 8)
		case len(devs) == 0:
			ui.Text(c, tl("没有发现可投屏的设备，确认电视和电脑在同一局域网")).FontSize(12).TextColor(vid.faint).MaxLines(3).Padding(6, 8)
		}
		if srv := a.comp.srv; srv != nil && srv.Online() > 0 && choice(c.Key("tv-handoff"), "发送到客厅 MyDouyin TV", false).Clicked() {
			tp.castOpen = false
			a.tvSendToLivingRoom(tp, srv.Handoff)
		}
		if tp.cast != nil && choice(c, "断开投屏", false).Clicked() {
			tp.castOpen = false
			name := tp.cast.dev.Name
			a.tvCastStop(tp)
			a.toast = "已断开「" + name + "」的投屏"
		}
	})
}

// streamLabels is tp's lines while live, else its definitions, and which
// plays; none where it has one or fewer.
func (tp *tvPlayer) streamLabels() (labels []string, cur int) {
	switch {
	case tp.live && len(tp.channel.URLs) > 1:
		for i := range tp.channel.URLs {
			labels = append(labels, fmt.Sprintf("线路 %d", i+1))
		}
		cur = tp.lineIdx
	case !tp.live && tp.res != nil && len(tp.res.Streams) > 1:
		for i, s := range tp.res.Streams {
			labels = append(labels, tvFirst(s.Label, fmt.Sprintf("画质 %d", i+1)))
		}
		cur = tp.streamIdx
	default:
		return nil, 0
	}
	if cur < 0 || cur >= len(labels) {
		cur = 0
	}
	return labels, cur
}

// tvPickStream plays line or definition i of tp, as streamLabels lists them.
func (a *app) tvPickStream(tp *tvPlayer, i int) {
	if tp.live {
		a.tvSelectLine(tp, i)
	} else {
		a.tvSelectStream(tp, i)
	}
}

// tvStreamMenu picks a quality of the episode, or a live line.
func (a *app) tvStreamMenu(c *ui.Context, tp *tvPlayer) {
	labels, cur := tp.streamLabels()
	if len(labels) == 0 {
		return
	}
	btn := chip(c.Key("tv-stream"), labels[cur], true)
	btn.Label(tl(onOff(tp.live, "线路：", "画质：") + labels[cur]))
	if btn.Clicked() {
		open := !tp.streamOpen
		a.tvCloseMenus(tp)
		tp.streamOpen = open
	}
	barMenu(c, "tv-stream-menu", btn, &tp.streamOpen, 150, func() {
		for i, l := range labels {
			if choice(c, l, i == cur).Clicked() {
				tp.streamOpen = false
				a.tvPickStream(tp, i)
			}
		}
	})
}

func (tp *tvPlayer) aiSubKey() string {
	if tp == nil {
		return ""
	}
	if tp.live {
		return "tvlive:" + tvFirst(tp.channel.Name, tp.streamURL())
	}
	return fmt.Sprintf("tv:%s:%d:%d", tvFirst(tp.vod.ID, tp.detail.Vod.ID, tp.title()), tp.routeIdx, tp.vodEpisodeIndex())
}

func (tp *tvPlayer) aiSubSource() aisub.StreamSource {
	if tp == nil {
		return aisub.StreamSource{}
	}
	return aisub.StreamSource{
		Key:      tp.aiSubKey(),
		URL:      tp.streamURL(),
		Headers:  tp.headers(),
		Live:     tp.live,
		Duration: tp.duration(),
		Media:    tp.pl.live,
	}
}

func (a *app) tvAudioMenu(c *ui.Context, tp *tvPlayer) {
	if len(tp.audioTracks) < 2 {
		return
	}
	curLabel := ""
	for _, tr := range tp.audioTracks {
		if tr.TrackNum == tp.audioTrackNum {
			curLabel = tr.Label
			break
		}
	}
	btn := chip(c.Key("tv-audio"), "音轨", tp.audioTrackNum != 0)
	if curLabel != "" {
		btn.Label(tl("音轨：" + curLabel))
	} else {
		btn.Label(tl("音轨"))
	}
	if btn.Clicked() {
		open := !tp.audioMenuOpen
		a.tvCloseMenus(tp)
		tp.audioMenuOpen = open
	}
	barMenu(c, "tv-audio-menu", btn, &tp.audioMenuOpen, 240, func() {
		seen := make(map[string]int, len(tp.audioTracks))
		for i, tr := range tp.audioTracks {
			label := tvFirst(tr.Label, fmt.Sprintf("音轨 %d", i+1))
			seen[label]++
			if seen[label] > 1 {
				label = fmt.Sprintf("%s (%d)", label, seen[label])
			}
			on := tr.TrackNum == tp.audioTrackNum
			if choice(c.Key(fmt.Sprintf("tv-audio:%d", tr.TrackNum)), label, on).Clicked() && !on {
				tp.audioMenuOpen = false
				a.tvSelectAudioTrack(tp, tr.TrackNum)
			}
		}
	})
}

func tvEmbedSubChoice(c *ui.Context, trackNum uint64, title string, nth int, on bool) ui.Element {
	if nth > 1 {
		title = fmt.Sprintf("%s (%d)", title, nth)
	}
	b := ui.ButtonBase(c.Key(fmt.Sprintf("tv-sub-embed:%d", trackNum))).Role(ui.RoleMenuItemRadio).Checked(on).
		Label(tl("内嵌 · "+title)).Row().Gap(6).Padding(6, 10).Radius(7).AlignItems(ui.Center).Justify(ui.Center).FocusRing(false)
	if b.Hovered() || b.FocusVisible() {
		b.Background(vid.press)
	}
	return b.Children(func() {
		ui.Row(c).Height(18).PaddingX(5).Radius(4).AlignItems(ui.Center).
			Background(onOff(on, vid.accent.Alpha(0.22), ui.RGBA(255, 255, 255, 0.12))).Children(func() {
			ui.Text(c, tl("内嵌")).FontSize(10.5).FontWeight(700).TextColor(onOff(on, vid.accent, vid.text.Alpha(0.75))).SingleLine()
		})
		ui.Text(c, tl(title)).FontSize(13).FontWeight(onOff(on, 700, 500)).TextColor(onOff(on, vid.accent, vid.text)).SingleLine().Shrink(1).MinWidth(0)
	})
}

func (a *app) tvSubMenu(c *ui.Context, tp *tvPlayer) {
	subOn := tp.subIdx >= 0 || tp.embedSubNum != 0
	label := onOff(a.aiSub.on, "AI 字幕", onOff(subOn, "字幕", "字幕关"))
	btn := chip(c.Key("tv-sub"), label, a.aiSub.on || subOn)
	btn.Label(tl("字幕：" + label))
	if btn.Clicked() {
		open := !tp.subMenuOpen
		a.tvCloseMenus(tp)
		tp.subMenuOpen = open
	}
	key := tp.aiSubKey()
	barMenu(c, "tv-sub-menu", btn, &tp.subMenuOpen, 300, func() {
		if choice(c, "关闭字幕", !a.aiSub.on && !subOn).Clicked() {
			tp.subMenuOpen = false
			a.setAISubEnabled(false)
			a.tvLoadSubtitle(tp, -1)
			tp.embedSubNum = 0
			tp.embedSubAuto = true
		}
		var subs []tvbox.SubtitleTrack
		if tp.res != nil {
			subs = tp.res.Subs
		}
		ui.Scroll(c.Key("tv-sub-list")).MaxHeight(360).Shrink(0).Gap(1).Children(func() {
			embedLabels := make(map[string]int, len(tp.embedSubs))
			for i, s := range tp.embedSubs {
				title := tvFirst(s.Label, fmt.Sprintf("字幕 %d", i+1))
				n := embedLabels[title] + 1
				embedLabels[title] = n
				on := !a.aiSub.on && tp.embedSubNum == s.TrackNum
				if tvEmbedSubChoice(c, s.TrackNum, title, n, on).Clicked() {
					tp.subMenuOpen = false
					a.preferNativeSubtitles(key)
					if tp.embedSubNum != s.TrackNum {
						a.tvSelectEmbeddedSubtitle(tp, s.TrackNum)
					}
				}
			}
			labels := make(map[string]int, len(subs))
			for i, s := range subs {
				label := tvSubtitleLabel(s, i)
				n := labels[label] + 1
				labels[label] = n
				if tvSubChoice(c, i, label, n, !a.aiSub.on && tp.embedSubNum == 0 && i == tp.subIdx).Clicked() {
					tp.subMenuOpen = false
					a.preferNativeSubtitles(key)
					if i != tp.subIdx || tp.embedSubNum != 0 {
						a.tvLoadSubtitle(tp, i)
					}
				}
			}
		})
		if !tp.live && a.tv != nil && a.tv.extra() != nil {
			if choice(c, onOff(tp.onlineSubLoading, "搜索中…", "在线搜索字幕"), false).Clicked() {
				a.tvSearchOnlineSubs(tp)
			}
		}
		a.aiSubMenuItems(c, "tv-sub", func() { tp.subMenuOpen = false }, func() { a.tvLoadSubtitle(tp, -1); tp.embedSubAuto = true })
		a.subtitleSizeRow(c, "tv-sub-size")
	})
}

func (a *app) tvSpeedMenu(c *ui.Context, tp *tvPlayer) {
	sp := a.speedOf(modeTVBox)
	label := "倍速"
	if math.Abs(sp-1) > 0.01 {
		label = strconv.FormatFloat(sp, 'f', -1, 64) + "x"
	}
	btn := chip(c.Key("tv-speed"), label, math.Abs(sp-1) > 0.01)
	btn.Label(tl("倍速：" + label))
	if btn.Clicked() {
		open := !tp.speedOpen
		a.tvCloseMenus(tp)
		tp.speedOpen = open
	}
	barMenu(c, "tv-speed-menu", btn, &tp.speedOpen, 84, func() {
		for _, s := range rrPlayerSpeeds {
			if choice(c, strconv.FormatFloat(s, 'f', -1, 64)+"x", math.Abs(s-sp) < 0.01).Clicked() {
				tp.speedOpen = false
				a.setSpeed(modeTVBox, s)
			}
		}
	})
}

func (a *app) tvVolumeButton(c *ui.Context, tp *tvPlayer) {
	btn := iconButton(c.Key("tv-volume"), onOff(a.muted || a.volume == 0, iconMuted, iconVolume), 17, white, "音量").HandleInput(a.volumeWheel(a.nudgeVolume))
	if btn.Clicked() {
		open := !tp.volumeOpen
		a.tvCloseMenus(tp)
		tp.volumeOpen = open
	}
	a.volumeMenu(c, "tv-volume-menu", btn, &tp.volumeOpen, a.nudgeVolume, func() {
		if v, ok := a.volumeControl(c, "tv-volume", "音量大小", a.loudness(), new(bool)); ok {
			a.setVolume(v, false)
		}
		m := iconButton(c.Key("tv-mute"), onOff(a.muted, iconMuted, iconVolume), 15, vid.text, onOff(a.muted, "取消静音", "静音")).AlignSelf(ui.Center)
		if m.Clicked() {
			if a.volume == 0 {
				a.volume = 0.5
			}
			a.setVolume(a.volume, !a.muted)
		}
	}, nil)
}

// --- Right drawer ---

func (a *app) tvDrawer(c *ui.Context, t *tvApp, tp *tvPlayer, width float32) {
	ui.Column(c.Key("tv-drawer")).Width(width).MinHeight(0).Radius(12).Clip().
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		ui.Row(c.Key("tv-drawer-head")).Padding(12, 12, 12, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			if !tp.live && tp.vod.CoverURL != "" {
				ui.Box(c).Size(44, 62).Radius(6).Clip().Background(pal.well).Shrink(0).Children(func() {
					if t.img != nil {
						if bmp := t.img.getSized(tp.vod.CoverURL, thumbEdge); bmp != nil {
							ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
						}
					}
				})
			}
			ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(onOff(tp.live, tvFirst(tp.channel.Group, "直播频道"), tp.title()))).FontSize(14).FontWeight(700).TextColor(pal.strong).SingleLine()
				sub := tp.sourceLabel()
				if tp.live {
					sub = fmt.Sprintf("%d 个频道", len(t.liveChannels()))
				}
				ui.Text(c, tl(sub)).FontSize(12).TextColor(pal.muted).SingleLine()
			})
			if iconButton(c.Key("tv-drawer-close"), iconClose, 14, pal.muted, "收起侧栏").Clicked() {
				tp.drawerOpen = false
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
		if tp.live {
			a.tvLiveDrawerBody(c, t, tp)
			return
		}
		panelTabKeys(a, c, []int{tvDrawerEpisodes, tvDrawerDetail}, tp.drawerTab, func(tab int) { tp.drawerTab = tab })
		ui.Row(c.Key("tv-drawer-tabs")).Height(42).PaddingX(14).Gap(16).AlignItems(ui.Center).Children(func() {
			epLbl := "选集"
			if n := len(tp.episodes()); n > 0 {
				epLbl = fmt.Sprintf("选集 %d", n)
			}
			if a.rrUnderlineTab(c, "tv-dtab:ep", epLbl, tp.drawerTab == tvDrawerEpisodes) {
				tp.drawerTab = tvDrawerEpisodes
			}
			if a.rrUnderlineTab(c, "tv-dtab:detail", "详情", tp.drawerTab == tvDrawerDetail) {
				tp.drawerTab = tvDrawerDetail
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
		if tp.drawerTab == tvDrawerDetail {
			a.tvDetailBody(c, t, tp)
		} else {
			a.tvEpisodesBody(c, tp)
		}
	})
}

// tvAltSources is the 片源 row: the same title elsewhere, one click away.
func (a *app) tvAltSources(c *ui.Context, tp *tvPlayer) {
	if len(tp.altSources) < 2 {
		return
	}
	siteCounts := make(map[string]int, len(tp.altSources))
	for _, v := range tp.altSources {
		siteCounts[v.SiteKey]++
	}
	siteSeen := make(map[string]int, len(tp.altSources))
	ui.Column(c.Key("tv-alts")).Padding(10, 14, 2, 14).Gap(6).Children(func() {
		ui.Text(c, tl(fmt.Sprintf("片源 (%d)", len(tp.altSources)))).FontSize(11.5).FontWeight(600).TextColor(pal.faint)
		ui.Row(c.Key("tv-alts-wrap")).Wrap().Gap(6).Children(func() {
			for i, v := range tp.altSources {
				label := tvFirst(v.SiteName, v.SiteKey)
				if siteCounts[v.SiteKey] > 1 {
					siteSeen[v.SiteKey]++
					suffix := strings.TrimSpace(v.Remarks)
					if suffix == "" || len([]rune(suffix)) > 8 {
						suffix = fmt.Sprintf("%d", siteSeen[v.SiteKey])
					}
					label += " · " + suffix
				}
				if a.rrPill(c, fmt.Sprintf("tv-alt:%d", i), label, i == tp.altIdx) {
					a.tvSwitchAltSource(tp, i)
				}
			}
		})
	})
}

// tvMovyRow is the 4K 海外源 switch above 片源 and 线路.
func (a *app) tvMovyRow(c *ui.Context, tp *tvPlayer) {
	if tp.live || a.tv == nil || a.tv.extra() == nil {
		return
	}
	ui.Row(c.Key("tv-movy")).Padding(10, 14, 0, 14).Gap(8).Children(func() {
		if !tp.movy4K {
			a.rrPill(c, "tv-movy-site", "站内源", true)
		} else if a.rrPill(c, "tv-movy-site", "站内源", false) {
			a.tvBackToSiteSource(tp)
		}
		switch {
		case tp.movyLoading:
			a.rrPill(c, "tv-movy-btn", "匹配 4K 中…", true)
		default:
			if a.rrPill(c, "tv-movy-btn", "4K 海外源", tp.movy4K) {
				a.tvSwitchMovy4K(tp)
			}
		}
		a.tvMovyNodePicker(c, tp)
	})
}

// tvMovyNodePicker chooses the upstream server: 自动 races the nodes in
// priority order, a pinned node is tried alone — the reference client's
// manual server pick. Repicking mid-4K reopens the stream where it was.
func (a *app) tvMovyNodePicker(c *ui.Context, tp *tvPlayer) {
	label := "自动"
	if tp.movyNode != "" {
		label = tp.movyNode
	}
	if tp.movy4K && tp.movyNode == "" && a.movyOf(tp) != "" {
		label = "自动·" + a.movyOf(tp)
	}
	btn := chip(c.Key("tv-movy-node"), label, tp.movyNode != "")
	btn.Label(tl("服务器：" + label)).Height(26)
	if btn.Clicked() {
		open := !tp.movyNodeOpen
		tp.movyNodeOpen = open
	}
	barMenu(c, "tv-movy-node-menu", btn, &tp.movyNodeOpen, 130, func() {
		pick := func(node string) {
			tp.movyNodeOpen = false
			if node == tp.movyNode {
				return
			}
			tp.movyNode = node
			if tp.movy4K {
				a.tvSwitchMovy4K(tp)
			}
		}
		if choice(c, "自动", tp.movyNode == "").Clicked() {
			pick("")
		}
		for _, p := range tvbox.MovyProviders() {
			if choice(c, p, tp.movyNode == p).Clicked() {
				pick(p)
			}
		}
	})
}

// movyOf names the node serving the current 4K picture, or "" off it.
func (a *app) movyOf(tp *tvPlayer) string {
	if tp == nil || !tp.movy4K {
		return ""
	}
	return tp.movyNodeUsed
}

// tvEpisodesBody scrolls 源类型, 片源, 线路 and 选集 as one column, so a long
// 片源 list in a short window pushes 线路 and the episodes down instead of
// squeezing them out of sight (#826).
func (a *app) tvEpisodesBody(c *ui.Context, tp *tvPlayer) {
	ui.Scroll(c.Key("tv-ep-scroll")).Grow(1).MinHeight(0).TrackScroll(&tp.epScroll).Padding(0, 0, 12, 0).Children(func() {
		a.tvMovyRow(c, tp)
		a.tvAltSources(c, tp)
		if len(tp.detail.Routes) > 1 || (tp.site.Type == tvbox.SiteSpider && len(tp.detail.Routes) == 1) {
			ui.Column(c.Key("tv-routes")).Padding(10, 14, 6, 14).Gap(6).Children(func() {
				ui.Text(c, tl("线路")).FontSize(11.5).FontWeight(600).TextColor(pal.faint)
				ui.Row(c.Key("tv-routes-wrap")).Wrap().Gap(6).Children(func() {
					for i, r := range tp.detail.Routes {
						label := tvFirst(r.Flag, fmt.Sprintf("线路 %d", i+1))
						if len(r.Episodes) == 0 {
							if a.rrPill(c, fmt.Sprintf("tv-route:%d", i), label+" · "+tl("网盘配置"), false) {
								tp.pendingRoute = r.Flag
								a.tvOpenPanConfigOrInteractive(tvDetectPanApp(r.Flag), tp)
							}
							continue
						}
						if a.rrPill(c, fmt.Sprintf("tv-route:%d", i), fmt.Sprintf("%s · %d", label, len(r.Episodes)), i == tp.routeIdx) && i != tp.routeIdx {
							ep := min(max(0, tp.epIdx), max(0, len(r.Episodes)-1))
							a.tvPlayEpisode(i, ep, tp.currentPos())
						}
					}
				})
			})
		}
		eps := tp.episodes()
		if len(eps) == 0 {
			ui.Column(c.Key("tv-ep-empty")).Center().Padding(20).Children(func() {
				switch {
				case tp.detailLoading:
					ui.Text(c, tl("正在载入选集…")).FontSize(12.5).TextColor(pal.faint)
				case tp.detailErr != "":
					a.rrErrorBanner(c, "tv-ep", tp.detailErr, func() { a.tvLoadDetail(tp) })
				default:
					ui.Text(c, tl("暂无选集")).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		if len(tp.remoteFiles) > 1 {
			ui.Row(c.Key("tv-ep-order")).Padding(4, 14, 6, 14).Justify(ui.End).Children(func() {
				if a.rrPill(c, "tv-ep-reverse", onOff(tp.remoteReverse, "倒序", "正序"), tp.remoteReverse) {
					slices.Reverse(eps)
					tp.remoteReverse = !tp.remoteReverse
					tp.epIdx = len(eps) - 1 - tp.epIdx
					tp.wantEp = tp.epIdx
					tp.epGroup = tp.epIdx / tvEpisodeGroupSize
				}
			})
		}
		grouped := len(eps) > tvEpisodeGroupMin
		nGroups := 1
		if grouped {
			nGroups = (len(eps) + tvEpisodeGroupSize - 1) / tvEpisodeGroupSize
			tp.epGroup = min(max(0, tp.epGroup), nGroups-1)
			ui.Row(c.Key("tv-ep-groups")).Wrap().Padding(4, 14, 6, 14).Gap(6).Children(func() {
				for g := range nGroups {
					from, to := g*tvEpisodeGroupSize+1, min((g+1)*tvEpisodeGroupSize, len(eps))
					if a.rrPill(c, fmt.Sprintf("tv-epg:%d", g), fmt.Sprintf("%d-%d", from, to), g == tp.epGroup) {
						tp.epGroup = g
					}
				}
			})
		}
		start, end := 0, len(eps)
		if grouped {
			start = tp.epGroup * tvEpisodeGroupSize
			end = min(start+tvEpisodeGroupSize, len(eps))
		}
		labels := tvEpisodeLabels(eps)
		cols := tvEpisodeCols(labels[start:end])
		rows := (end - start + cols - 1) / cols
		ui.Column(c.Key("tv-ep-grid")).PaddingTop(4).Children(func() {
			for row := range rows {
				ui.Row(c.Key(fmt.Sprintf("tv-ep-row:%d", row))).Padding(4, 14).Gap(8).AlignItems(ui.Center).Children(func() {
					for j := range cols {
						idx := start + row*cols + j
						if idx >= end {
							ui.Box(c).Grow(1).Basis(0)
							continue
						}
						active := idx == tp.epIdx
						label := labels[idx]
						btn := ui.ButtonBase(c.Key(fmt.Sprintf("tv-ep:%d", idx))).Height(34).PaddingX(6).Radius(8).Grow(1).Basis(0).MinWidth(0).
							Center().FocusRing(false).Label(tl(label))
						switch {
						case active:
							btn.Background(pal.accent.Alpha(0.16)).Border(1, pal.accent.Alpha(0.5))
						case btn.Hovered():
							btn.Background(pal.pillHoverBg).Border(1, pal.cardBorder)
						default:
							btn.Background(pal.pillBg).Border(1, pal.cardBorder)
						}
						btn.Children(func() {
							ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(active, 700, 500)).
								TextColor(onOff(active, pal.accent, pal.text)).SingleLine()
						})
						if btn.Clicked() && !active {
							a.tvPlayEpisode(tp.routeIdx, idx, 0)
						}
					}
				})
			}
		})
	})
}

var (
	tvEpSizePrefixRe = regexp.MustCompile(`^\s*[\[【]\s*\d+(?:\.\d+)?\s*(?:TB|GB|MB|KB|T|G|M|K)\s*[\]】]\s*`)
	tvEpTrailTagRe   = regexp.MustCompile(`\s*【[^】]*】\s*$`)
	tvEpExtRe        = regexp.MustCompile(`(?i)\.(?:mp4|mkv|avi|ts|mov|flv|wmv|rmvb|webm|m4v|iso|mp3|zip)$`)
	tvEpCopySuffixRe = regexp.MustCompile(`\s*[(（]\d+[)）]\s*$`)
	tvEpTechNoiseRe  = regexp.MustCompile(`(?i)(?:^|[.\s_\-])(?:2160p|1080p|720p|480p|4k|8k|uhd|hdr\d*|dv|dolby|web-?dl|webrip|bluray|bdrip|remux|hevc|h\.?26[45]|x26[45]|aac|ac3|eac3|dts|ddp[\d.]*|atmos|flac|10bit|60fps|hq)(?:$|[.\s_\-])`)
	tvEpSeasonEpRe   = regexp.MustCompile(`(?i)(?:^|[.\s_\-\[(])S(\d{1,2})E(\d{1,4})(?:$|[.\s_\-\])])`)
	tvEpShortEpRe    = regexp.MustCompile(`(?i)^(?:EP?|第)\s*(\d{1,4})(?:\s*集)?(?:$|[.\s_\-])`)
	tvEpLeadNumRe    = regexp.MustCompile(`^(\d{1,4})(?:$|[.\s_\-])`)
)

// tvEpisodeLabels builds concise episode button labels: strips netdisk size
// prefixes ("[247.2MB]"), trailing source tags ("【W-无上神帝】"), file
// extensions, and release-filename tech noise, extracts clean episode numbers
// (e.g. "S01E505" -> "E505"), strips shared show-title prefixes, and
// disambiguates duplicate episode labels while preserving real episode titles.
func tvEpisodeLabels(eps []tvbox.Episode) []string {
	out := make([]string, len(eps))
	for i, e := range eps {
		raw := tvFirst(strings.TrimSpace(e.Name), fmt.Sprintf("第%d集", i+1))
		out[i] = tvCleanEpisodeRaw(raw)
	}

	// If almost all episodes are release filenames with SxxEyy, extract clean
	// Eyy (single season) or SxxEyy (multi-season) labels.
	if len(out) >= 2 {
		seasons := map[string]bool{}
		seNums := make([][2]string, len(out))
		seHits := 0
		for i, s := range out {
			if m := tvEpSeasonEpRe.FindStringSubmatch(s); m != nil && tvEpTechNoiseRe.MatchString(s) {
				seasons[m[1]] = true
				seNums[i] = [2]string{m[1], m[2]}
				seHits++
			}
		}
		if seHits > 0 && seHits*2 >= len(out) {
			multiSeason := len(seasons) > 1
			for i, se := range seNums {
				if se[1] == "" {
					continue
				}
				if multiSeason {
					out[i] = "S" + se[0] + "E" + se[1]
				} else {
					out[i] = "E" + se[1]
				}
			}
			return tvDisambiguateLabels(out)
		}
	}

	// Strip tech-tag suffixes on release-style names like "01-4K" / "E01-2160p".
	for i, s := range out {
		if tvEpTechNoiseRe.MatchString(s) {
			if m := tvEpShortEpRe.FindStringSubmatch(s); m != nil {
				out[i] = "E" + m[1]
				continue
			}
			if m := tvEpLeadNumRe.FindStringSubmatch(s); m != nil {
				out[i] = m[1]
				continue
			}
		}
	}

	// Strip shared show-title prefix (e.g. "星空下的仁医(粤)01" -> "01").
	if len(out) >= 2 {
		prefix := []rune(out[0])
		for _, s := range out[1:] {
			r := []rune(s)
			n := min(len(prefix), len(r))
			k := 0
			for k < n && prefix[k] == r[k] {
				k++
			}
			prefix = prefix[:k]
			if len(prefix) == 0 {
				break
			}
		}
		for len(prefix) > 0 {
			last := prefix[len(prefix)-1]
			if (last >= '0' && last <= '9') || last == '第' || last == 'E' || last == 'e' {
				prefix = prefix[:len(prefix)-1]
				continue
			}
			break
		}
		if len(prefix) >= 3 {
			pstr := string(prefix)
			trimmed := make([]string, len(out))
			ok := true
			for i, s := range out {
				rest := strings.TrimLeft(strings.TrimPrefix(s, pstr), " -_·:：/.")
				if rest == "" {
					ok = false
					break
				}
				trimmed[i] = rest
			}
			if ok {
				out = trimmed
			}
		}
	}

	return tvDisambiguateLabels(out)
}

func tvCleanEpisodeRaw(raw string) string {
	s := strings.TrimSpace(raw)
	s = tvEpSizePrefixRe.ReplaceAllString(s, "")
	s = tvEpTrailTagRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	hadExt := tvEpExtRe.MatchString(s)
	s = tvEpExtRe.ReplaceAllString(s, "")
	if hadExt {
		s = tvEpCopySuffixRe.ReplaceAllString(s, "")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return raw
	}
	return s
}

func tvDisambiguateLabels(labels []string) []string {
	totals := make(map[string]int, len(labels))
	for _, s := range labels {
		totals[s]++
	}
	seen := make(map[string]int, len(labels))
	for i, s := range labels {
		if totals[s] <= 1 {
			continue
		}
		seen[s]++
		if seen[s] > 1 {
			labels[i] = fmt.Sprintf("%s·%d", s, seen[s])
		}
	}
	return labels
}

func tvEpisodeCols(labels []string) int {
	maxLen := 0
	for _, s := range labels {
		if n := len([]rune(s)); n > maxLen {
			maxLen = n
		}
	}
	switch {
	case maxLen <= 5:
		return 5
	case maxLen <= 10:
		return 3
	case maxLen <= 18:
		return 2
	default:
		return 1
	}
}

func tvShortEpisodeNames(eps []tvbox.Episode) bool {
	for _, e := range eps {
		if len([]rune(e.Name)) > 5 {
			return false
		}
	}
	return true
}

func (a *app) tvDetailBody(c *ui.Context, t *tvApp, tp *tvPlayer) {
	v := tp.vod
	ui.Scroll(c.Key("tv-detail-scroll")).Grow(1).TrackScroll(&tp.detailScroll).Padding(14, 16, 20, 16).Gap(12).Children(func() {
		ui.Row(c).Gap(14).AlignItems(ui.Start).Children(func() {
			ui.Box(c).Width(104).AspectRatio(2.0 / 3.0).Radius(8).Clip().Background(pal.well).Shrink(0).Children(func() {
				if t.img != nil && v.CoverURL != "" {
					if bmp := t.img.getSized(v.CoverURL, coverEdge); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
					}
				}
			})
			ui.Column(c).Gap(8).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(tp.title())).FontSize(16).FontWeight(700).TextColor(pal.strong).MaxLines(3)
				ui.Row(c).Wrap().Gap(6).Children(func() {
					for _, tag := range []string{v.Year, v.Area, v.TypeName, v.Lang, v.Remarks} {
						if s := strings.TrimSpace(tag); s != "" {
							tvTag(c, s, pal.muted)
						}
					}
					if rrHasScore(v.Score) {
						tvTag(c, "★ "+v.Score, ui.Hex("#f5b82e"))
					}
				})
			})
		})
		tvDetailLine(c, "导演", v.Director)
		tvDetailLine(c, "主演", v.Actor)
		if s := strings.TrimSpace(v.Content); s != "" {
			ui.Text(c, tl("简介")).FontSize(12).FontWeight(600).TextColor(pal.faint)
			ui.Text(c, tl(s)).FontSize(13).LineHeight(1.55).TextColor(pal.text)
		}
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
		info := tp.sourceLabel()
		if tp.res != nil {
			info = tvJoin(info, tp.res.Format, onOff(tp.res.Parse, "解析线路", ""), onOff(len(tp.res.Headers) > 0, "带请求头", ""))
		}
		tvDetailLine(c, "来源", info)
	})
}

func tvDetailLine(c *ui.Context, k, v string) {
	v = strings.TrimSpace(v)
	if v == "" {
		return
	}
	ui.Row(c).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Text(c, tl(k)).FontSize(12).FontWeight(600).TextColor(pal.faint).Width(34).Shrink(0)
		ui.Text(c, tl(v)).FontSize(12.5).TextColor(pal.text).MaxLines(4).Grow(1).Shrink(1).MinWidth(0)
	})
}

func tvTag(c *ui.Context, s string, color ui.Color) {
	ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(pal.pillBg).Border(1, pal.pillBorder).Children(func() {
		ui.Text(c, tl(s)).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine().MaxWidth(260)
	})
}

// tvLiveDrawerBody lists the live groups and channels beside the live player.
func (a *app) tvLiveDrawerBody(c *ui.Context, t *tvApp, tp *tvPlayer) {
	if len(t.liveGroups) > 1 {
		ui.ScrollHorizontal(c.Key("tv-live-dgroups")).Height(30+barGutter).Padding(10, 14, barGutter, 14).Gap(6).AlignItems(ui.Center).Children(func() {
			for i, g := range t.liveGroups {
				if a.rrPill(c, fmt.Sprintf("tv-ldg:%d", i), g.Name, i == t.liveGroupIdx && t.liveFilter == "") {
					t.liveGroupIdx, t.liveFilter = i, ""
					tp.liveList = ui.ListState{}
				}
			}
		})
	}
	chs := t.liveChannels()
	ui.List(c.Key(fmt.Sprintf("tv-live-dlist:%d", t.liveGroupIdx)), &tp.liveList, len(chs), func(i int) {
		ch := chs[i]
		active := ch.Name == tp.channel.Name && ch.Group == tp.channel.Group
		row := ui.ButtonBase(c.Key(fmt.Sprintf("tv-ldch:%d:%s", i, ch.Name))).Row().Height(40).Margin(2, 10).PaddingX(12).Gap(10).Radius(8).
			AlignItems(ui.Center).FocusRing(false).Label(tl(ch.Name))
		switch {
		case active:
			row.Background(pal.accent.Alpha(0.14))
		case row.Hovered():
			row.Background(pal.hover)
		}
		row.Children(func() {
			ui.Icon(c, iconLive).Size(14, 14).TextColor(onOff(active, pal.accent, pal.faint))
			ui.Text(c, tl(ch.Name)).FontSize(13).FontWeight(onOff(active, 700, 500)).TextColor(onOff(active, pal.accent, pal.text)).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			if len(ch.URLs) > 1 {
				ui.Text(c, tl(fmt.Sprintf("%d 线", len(ch.URLs)))).FontSize(11).TextColor(pal.faint).SingleLine()
			}
		})
		if row.Clicked() && !active {
			a.tvOpenLive(ch)
		}
	}).Grow(1).Padding(6, 0, 10, 0)
}

// tvPrimaryButton is a filled accent button.
func tvPrimaryButton(c *ui.Context, key, label string, h float32) bool {
	b := ui.ButtonBase(c.Key(key)).Height(h).PaddingX(14).Radius(h / 2).Center().FocusRing(false).Label(tl(label))
	b.Background(onOff(b.Hovered(), pal.accent.Alpha(0.86), pal.accent)).Children(func() {
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(600).TextColor(white).SingleLine()
	})
	return b.Clicked()
}
