package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hub"
	"douyin/internal/media"
)

const (
	biliDrawerWidth       = 360
	biliDrawerDefaultMinW = 1060

	biliDrawerTabParts    = 0
	biliDrawerTabComments = 1
	biliDrawerTabDanmaku  = 2
	biliDrawerTabRelated  = 3
	biliDrawerTabDetail   = 4 // 详情, the immersive side panel's alone (#295)
	biliDrawerTabPlaylist = 5 // 播放列表, Watch Later / Fav folder queue (#397)
)

// biliDASHAttemptTimeout gives low-bandwidth links enough headroom to fetch
// DASH init+sidx before degrading to a lower-bitrate rendition (#408).
var biliDASHAttemptTimeout = 20 * time.Second

// biliPreferredQNStore remembers the user's explicit Bilibili quality choice
// (e.g. 360P/480P/720P) across videos within a biliApp session (#408).
var (
	biliPreferredQNMu    sync.Mutex
	biliPreferredQNStore = map[*biliApp]int{}
)

func biliPreferredQN(b *biliApp) int {
	if b == nil {
		return 0
	}
	biliPreferredQNMu.Lock()
	qn := biliPreferredQNStore[b]
	biliPreferredQNMu.Unlock()
	return qn
}

func setBiliPreferredQN(b *biliApp, qn int) {
	if b == nil {
		return
	}
	biliPreferredQNMu.Lock()
	if qn <= 0 {
		delete(biliPreferredQNStore, b)
	} else {
		biliPreferredQNStore[b] = qn
	}
	biliPreferredQNMu.Unlock()
}

// biliNextLowerQN returns the highest accessible quality strictly below
// belowQN advertised in accept, or 0 if none is available (#408).
func biliNextLowerQN(accept []bili.QualityOption, belowQN int) int {
	if belowQN <= 0 {
		return 0
	}
	best := 0
	for _, opt := range accept {
		if opt.QN <= 0 || opt.QN >= belowQN || opt.NeedLogin || opt.NeedVIP {
			continue
		}
		if opt.QN > best {
			best = opt.QN
		}
	}
	return best
}

type biliReplyThread struct {
	open    bool
	items   []bili.Comment
	seen    map[int64]bool
	page    int
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	auto    autoPager
}

func (th *biliReplyThread) appendUnique(items []bili.Comment) {
	if th.seen == nil {
		th.seen = map[int64]bool{}
	}
	for _, it := range items {
		if it.RPID > 0 {
			if th.seen[it.RPID] {
				continue
			}
			th.seen[it.RPID] = true
		}
		th.items = append(th.items, it)
	}
}

type biliCommentFeed struct {
	oid          int64
	commentType  int
	sending      bool
	sortMode     int // 3 = hot, 2 = latest
	items        []bili.Comment
	seen         map[int64]bool
	total        int64
	offset       string
	hasMore      bool
	guestLimited bool
	loaded       bool
	loading      bool
	err          string
	gen          int
	threads      map[int64]*biliReplyThread
	unfolded     map[int64]bool // long comments shown whole
	list         ui.ListState
}

func newBiliCommentFeed(oid int64) *biliCommentFeed {
	return &biliCommentFeed{
		oid:         oid,
		commentType: 1,
		sortMode:    3,
		seen:        map[int64]bool{},
		threads:     map[int64]*biliReplyThread{},
	}
}

func (f *biliCommentFeed) reset() {
	f.gen++
	f.items = nil
	f.seen = map[int64]bool{}
	f.total = 0
	f.offset = ""
	f.hasMore = false
	f.guestLimited = false
	f.loaded = false
	f.loading = false
	f.err = ""
	f.threads = map[int64]*biliReplyThread{}
	f.unfolded = nil
	f.list = ui.ListState{}
}

func (f *biliCommentFeed) appendUnique(items []bili.Comment) {
	if f.seen == nil {
		f.seen = map[int64]bool{}
	}
	for _, it := range items {
		if it.RPID > 0 {
			if f.seen[it.RPID] {
				continue
			}
			f.seen[it.RPID] = true
		}
		f.items = append(f.items, it)
	}
}

// find is the comment or reply rpid wherever the feed shows it: a top-level
// comment, a reply previewed under one, or a reply in an opened thread.
func (f *biliCommentFeed) find(rpid int64) *bili.Comment {
	for i := range f.items {
		cm := &f.items[i]
		if cm.RPID == rpid {
			return cm
		}
		for j := range cm.PreviewReplies {
			if cm.PreviewReplies[j].RPID == rpid {
				return &cm.PreviewReplies[j]
			}
		}
	}
	for _, th := range f.threads {
		for i := range th.items {
			if th.items[i].RPID == rpid {
				return &th.items[i]
			}
		}
	}
	return nil
}

// biliPlayer manages active 16:9 video playback, multi-P / UGC season
// switching, protobuf danmaku, read-only comments, and related videos.
type biliPlayer struct {
	owner     *biliWindow // non-nil when hosted in an independent multi-window video window (#541)
	video     bili.Video
	localPath string
	frames    *media.Frames // the seek preview's frames of part framesCID (videoshot), nil until they came
	framesCID int64         // the part frames are for, or are being asked for
	detail    bili.VideoDetail
	partIdx   int
	playlist  *biliPlaylist

	// Optional Bangumi / PGC season state when playing PGC episodes.
	pgc         *bili.PGCSeason
	pgcSeasonID int64
	pgcWantEPID int64
	pgcEpIdx    int
	partsList   ui.ListState
	// A season opened by itself, from a card or a search (#302), picks up
	// where it was left, once its detail and B站's word on it (pgcStatus,
	// when signed in) are both in.
	pgcAuto     bool
	pgcStatus   bili.PGCUserStatus
	pgcStatusIn bool
	pgcStarted  bool
	resumeHint  biliResumeHint
	// 追番 / 追剧 sent and not yet answered (#301); pgcStatus.Follow is
	// what the button shows.
	pgcFollowBusy bool

	detailLoading bool
	detailLoaded  bool
	detailErr     string
	detailGen     int

	pb          bili.Playback
	wantQN      int // 0 = auto (highest available durl in Phase 1)
	wantAudioQN int
	audioOnly   bool
	pl          players
	loading     bool
	cancel      context.CancelFunc
	loadGen     int
	errMsg      string
	paused      bool
	resume      time.Duration
	lastAt      time.Duration
	seekTo      time.Duration
	seeking     bool
	seekWait    seekWait
	finished    bool
	dragging    bool
	dragAt      float32

	hud            hgStageHUD
	immTopAt       time.Time
	qualityOpen    bool
	audioOpen      bool
	speedOpen      bool
	volumeOpen     bool
	dmSettingsOpen bool
	subtitleOpen   bool
	chaptersOpen   bool
	chaptersReveal bool
	clearWas       bool
	coinOpen       bool

	drawerOpen bool
	drawerW    float32 // the side panel's width as last drawn, which sizes its covers
	drawerInit bool
	drawerFull theaterDrawer
	drawerTab  int
	autoTab    bool
	descOpen   bool
	footScroll ui.ScrollState // under the stage, where a long 简介 opened scrolls
	epGridMode bool
	epGridInit bool

	// Segmented protobuf danmaku state
	danmaku    []bili.Danmaku
	dm         dmField
	dmLoaded   bool
	dmLoading  bool
	dmGen      int
	dmList     ui.ListState
	dmDraft    string
	dmInputBox ui.Handle
	dmSending  bool

	// AI/CC Subtitles & video chapters (/x/player/wbi/v2)
	infoLoaded        bool
	infoLoading       bool
	infoGen           int
	subtitles         []bili.SubtitleTrack
	needLoginSubtitle bool
	activeSubIdx      int
	subCues           []bili.SubtitleCue
	subLoading        bool
	subGen            int
	chapters          []bili.Chapter

	online biliOnline // 正在看 (#784)

	// Authenticated video & author relations + fav folder modal
	rel         bili.VideoRelation
	relLoaded   bool
	relGen      int
	following   bool
	ownerFans   int64
	followBusy  bool
	likeBusy    bool
	coinBusy    bool
	tripleBusy  bool
	favOpen     bool
	favLoading  bool
	favSaving   bool
	favErr      string
	favFolders  []bili.FavFolder
	favSelected map[int64]bool
	favOrig     map[int64]bool

	// Comments & composer + related videos
	comments *biliCommentFeed
	biliCommentComposer
	related        []bili.Video
	relatedLoaded  bool
	relatedLoading bool
	relatedGen     int
	relatedList    ui.ListState

	// Local hub timeline reporting (throttled independently of cloud sign-in)
	lastHubWall time.Time
	lastHubKey  string
	lastHubSec  int64

	// Cloud watch history reporting
	lastReportWall time.Time
	lastReportSec  int64

	sponsor biliSponsor // 空降助手 (#278)
	accel   biliAccel   // 加速 (#453)

	// fastRates is whether the stream was opened to play above 2×, which on
	// macOS waits for each DASH track to be read whole (#303).
	fastRates bool
}

// hlsRateCap is that the player plays a DASH stream as HLS, no faster than
// 2×, unless it is opened with media.StreamOptions.FastRates (#284, #303).
const hlsRateCap = runtime.GOOS == "darwin"

func (bp *biliPlayer) hasCollection() bool {
	if bp == nil {
		return false
	}
	if bp.pgc != nil || bp.pgcSeasonID > 0 || bp.pgcWantEPID > 0 {
		return true
	}
	return len(bp.detail.Pages) > 1 || (bp.detail.Season != nil && len(bp.detail.Season.Episodes) > 1)
}

func (bp *biliPlayer) hasPlaylist() bool {
	return bp != nil && bp.playlist != nil && len(bp.playlist.queue) > 0
}

// seasonEpIndex returns the active episode's index in bp.detail.Season.Episodes,
// or -1 when there is no multi-episode UGC season (including 0- or 1-episode
// seasons) or the current video is not found in it (#283).
func (bp *biliPlayer) seasonEpIndex() int {
	if bp == nil || bp.detail.Season == nil || len(bp.detail.Season.Episodes) <= 1 {
		return -1
	}
	cid := bp.currentCID()
	bvidMatch := -1
	for i, ep := range bp.detail.Season.Episodes {
		if ep.BVID == "" || ep.BVID != bp.video.BVID {
			continue
		}
		if cid > 0 && ep.CID == cid {
			return i
		}
		if bvidMatch < 0 {
			bvidMatch = i
		}
	}
	return bvidMatch
}

// episodeNav reports whether prev/next episode navigation should be shown and
// enabled across PGC seasons, multi-P pages, and UGC seasons (#283).
func (bp *biliPlayer) episodeNav() (hasPrev, hasNext, hasMulti bool) {
	if bp == nil {
		return false, false, false
	}
	if bp.pgc != nil && len(bp.pgc.Episodes) > 1 {
		return bp.pgcEpIdx > 0, bp.pgcEpIdx+1 < len(bp.pgc.Episodes), true
	}
	if len(bp.detail.Pages) > 1 {
		hasMulti = true
		hasPrev = bp.partIdx > 0
		hasNext = bp.partIdx+1 < len(bp.detail.Pages)
	}
	if idx := bp.seasonEpIndex(); idx >= 0 {
		hasMulti = true
		if idx > 0 {
			hasPrev = true
		}
		if idx+1 < len(bp.detail.Season.Episodes) {
			hasNext = true
		}
	}
	if bp.hasPlaylist() {
		hasMulti = true
		if bp.playlist.hasPrev() {
			hasPrev = true
		}
		if bp.playlist.hasNext() {
			hasNext = true
		}
	}
	return hasPrev, hasNext, hasMulti
}

func (bp *biliPlayer) currentPart() (bili.Page, bool) {
	if bp == nil || bp.partIdx < 0 || bp.partIdx >= len(bp.detail.Pages) {
		return bili.Page{}, false
	}
	return bp.detail.Pages[bp.partIdx], true
}

func (bp *biliPlayer) currentPGCEpisode() (bili.PGCEpisode, bool) {
	if bp == nil || bp.pgc == nil || bp.pgcEpIdx < 0 || bp.pgcEpIdx >= len(bp.pgc.Episodes) {
		return bili.PGCEpisode{}, false
	}
	return bp.pgc.Episodes[bp.pgcEpIdx], true
}

func (bp *biliPlayer) currentCID() int64 {
	if ep, ok := bp.currentPGCEpisode(); ok && ep.CID > 0 {
		return ep.CID
	}
	if bp.pgcWantEPID > 0 {
		return 0 // A retry must resolve the episode before using any archive CID.
	}
	if pg, ok := bp.currentPart(); ok && pg.CID > 0 {
		return pg.CID
	}
	if bp.detail.CID > 0 {
		return bp.detail.CID
	}
	return bp.video.CID
}

func (bp *biliPlayer) stageKey() string {
	return fmt.Sprintf("%s:%d", bp.video.BVID, bp.currentCID())
}

func (bp *biliPlayer) releasePlayer() {
	if bp == nil {
		return
	}
	if bp.cancel != nil {
		bp.cancel()
		bp.cancel = nil
	}
	bp.loading = false
	bp.loadGen++
	bp.audioOpen = false
	bp.pl.close()
	bp.pl = players{}
	bp.accel.stop()
	bp.online.stop()
	bp.seeking = false
}

func (bp *biliPlayer) isSeeking() bool {
	if bp == nil {
		return false
	}
	if bp.pl.live != nil {
		return bp.pl.live.Seeking()
	}
	if cp, ok := bp.pl.vp.(hgClockPlayer); ok {
		return cp.Seeking()
	}
	return false
}

func (bp *biliPlayer) at() time.Duration {
	if bp == nil {
		return 0
	}
	switch {
	case bp.pl.live != nil:
		if p, ok := bp.pl.vp.(*streamPlayer); ok {
			p.update()
		}
		return bp.pl.live.Position()
	case bp.pl.vp != nil:
		if cp, ok := bp.pl.vp.(hgClockPlayer); ok {
			return cp.Position()
		}
	case bp.pl.dec != nil:
		return time.Duration(bp.pl.dec.done.Load())
	}
	return bp.resume
}

func (bp *biliPlayer) currentPos() time.Duration {
	if bp == nil {
		return 0
	}
	if bp.seeking && bp.isSeeking() {
		return bp.seekTo
	}
	return bp.at()
}

func (bp *biliPlayer) duration() time.Duration {
	if bp == nil {
		return 0
	}
	if bp.pl.vp != nil {
		if sp, ok := bp.pl.vp.(*streamPlayer); ok && sp.engine != nil && sp.engine.Duration() > 0 {
			return sp.engine.Duration()
		}
		if cp, ok := bp.pl.vp.(hgClockPlayer); ok && cp.Duration() > 0 {
			return cp.Duration()
		}
	}
	if bp.pb.Duration > 0 {
		return bp.pb.Duration
	}
	if ep, ok := bp.currentPGCEpisode(); ok && ep.Duration > 0 {
		return ep.Duration
	}
	if pg, ok := bp.currentPart(); ok && pg.Duration > 0 {
		return pg.Duration
	}
	if bp.detail.Duration > 0 {
		return bp.detail.Duration
	}
	return bp.video.Duration
}

func (bp *biliPlayer) ended(at, dur time.Duration) bool {
	if bp == nil || bp.pl.vp == nil || bp.paused || bp.finished {
		return false
	}
	if bp.seeking && bp.isSeeking() {
		return false
	}
	if errors.Is(bp.pl.vp.Err(), io.EOF) {
		return true
	}
	if p, ok := bp.pl.vp.(hgEndReporter); ok && p.Ended() {
		return true
	}
	if sp, ok := bp.pl.vp.(*streamPlayer); ok && sp.engine != nil && sp.engine.Ended() {
		return true
	}
	if dur > 2*time.Second && at >= dur-300*time.Millisecond {
		return true
	}
	if dur > 5*time.Second && at+time.Second < bp.lastAt && bp.lastAt > dur-5*time.Second {
		return true
	}
	return false
}

func (bp *biliPlayer) applyVolume(gain float64, muted bool) {
	if bp == nil {
		return
	}
	muted = muted || bp.sponsor.muted // a jumpscare's, never the user's own
	if bp.pl.live != nil {
		bp.pl.live.SetLoudnessNorm(loudnessNormNow.Load())
		bp.pl.live.SetMuted(muted)
		bp.pl.live.SetVolume(gain)
	}
	if cp, ok := bp.pl.vp.(hgClockPlayer); ok {
		cp.SetMuted(muted)
		cp.SetVolume(gain)
	}
}

func (bp *biliPlayer) applySpeed(speed float64) {
	if bp == nil || speed <= 0 {
		return
	}
	if bp.pl.live != nil {
		bp.pl.live.SetSpeed(speed)
	}
	if cp, ok := bp.pl.vp.(hgClockPlayer); ok {
		cp.SetSpeed(speed)
	}
}

func (bp *biliPlayer) playMedia(gain float64, muted bool) {
	if bp == nil || bp.pl.vp == nil {
		return
	}
	bp.pl.vp.Play()
	bp.applyVolume(gain, muted)
	if bp.pl.live != nil {
		bp.pl.live.Play()
	}
}

func (bp *biliPlayer) pauseMedia() {
	if bp == nil || bp.pl.vp == nil {
		return
	}
	bp.pl.vp.Pause()
	if bp.pl.live != nil {
		bp.pl.live.Pause()
	}
}

// jump is a seek the user asked for: the stage shows when it waits for data.
func (bp *biliPlayer) jump(t time.Duration) {
	bp.seekMedia(t)
	bp.seekWait.start()
}

func (bp *biliPlayer) seekMedia(t time.Duration) {
	if bp == nil {
		return
	}
	if bp.pl.live != nil {
		bp.pl.live.Seek(t)
	}
	if cp, ok := bp.pl.vp.(hgClockPlayer); ok {
		cp.Seek(t)
	}
	bp.seekTo = t
	bp.seeking = true
	bp.lastAt = t
	bp.resume = t
	bp.finished = false
}

func (a *app) biliPlaying() bool {
	if a.mode != modeBili || a.bili == nil {
		return false
	}
	top := a.bili.top()
	return top != nil && top.kind == biliPagePlayer
}

func (a *app) biliApplyVolume(gain float64, muted bool) {
	if a.bili == nil {
		return
	}
	if a.bili.player != nil {
		a.bili.player.applyVolume(gain, muted)
	}
	if pv := a.bili.preview; pv != nil {
		pv.player.applyVolume(gain, muted || !pv.sound)
	}
	for _, w := range a.bili.windows {
		if w != nil && w.player != nil {
			w.player.applyVolume(w.sound())
		}
	}
	if a.bili.live != nil {
		a.bili.live.applyVolume(gain, muted)
	}
}

func (a *app) biliApplySpeed(speed float64) {
	if a.bili == nil || a.bili.player == nil {
		return
	}
	bp := a.bili.player
	bp.applySpeed(speed)
	// Above 2× a DASH stream opened as HLS opens again, where it is.
	if hlsRateCap && speed > 2 && !bp.audioOnly && !bp.fastRates && bp.pb.DASH != nil && bp.pl.vp != nil && !bp.loading {
		pos := bp.currentPos()
		bp.releasePlayer()
		a.biliLoadStream(bp, bp.currentCID(), pos)
	}
}

// biliOrderedMediaURLs deduplicates primary and backup CDN URLs and prefers
// official bilivideo mirrors ahead of slower/stricter PCDN / MCDN edges.
func biliOrderedMediaURLs(primary string, backups []string) []string {
	var official, other []string
	seen := map[string]bool{}
	add := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		low := strings.ToLower(u)
		isPCDN := strings.Contains(low, "mcdn.bilivideo") ||
			strings.Contains(low, "szbdyd.com") ||
			strings.Contains(low, "mountaintoys.cn") ||
			!strings.Contains(low, "bilivideo.com")
		if !isPCDN {
			official = append(official, u)
		} else {
			other = append(other, u)
		}
	}
	add(primary)
	for _, b := range backups {
		add(b)
	}
	return append(official, other...)
}

// biliOpenVideo pushes or replaces the MyBili player page for v, loads its
// full detail (pages, UGC season, stats), starts playback, and preloads
// danmaku, comments, and related recommendations.
func (a *app) biliOpenVideo(v bili.Video) {
	if v.EPID > 0 {
		a.biliOpenPGC(0, v.EPID, v.Title, v.Cover)
		return
	}
	a.biliOpenVideoAt(v, 0)
}

// biliOpenVideoAt opens v at resume; at 0, where this machine last left it
// (#360), with 已为您定位到上次播放 over the picture.
func (a *app) biliOpenVideoAt(v bili.Video, resume time.Duration) {
	a.biliOpenVideoWithPlaylist(v, resume, nil, false)
}

func (a *app) biliNewVideoPlayer(b *biliApp, owner *biliWindow, v bili.Video, resume time.Duration, pl *biliPlaylist, keepDrawerFrom *biliPlayer) *biliPlayer {
	var hint biliResumeHint
	if resume <= 0 {
		if it, ok := a.hub.Get(hub.Bili, v.BVID); ok {
			if cid, at, ok := biliVideoResume(it); ok {
				v.CID = cmp.Or(cid, v.CID)
				resume, hint = at, biliResumeHint{cid: v.CID, at: at, pending: true}
			}
		}
	}

	bp := &biliPlayer{
		owner:        owner,
		video:        v,
		detail:       bili.VideoDetail{Video: v},
		playlist:     pl,
		wantQN:       biliPreferredQN(b),
		drawerTab:    biliDrawerTabComments,
		autoTab:      keepDrawerFrom == nil,
		activeSubIdx: -1,
		resume:       max(0, resume),
		resumeHint:   hint,
		comments:     newBiliCommentFeed(v.AID),
	}
	if keepDrawerFrom != nil {
		bp.drawerInit = keepDrawerFrom.drawerInit
		bp.drawerOpen = keepDrawerFrom.drawerOpen
		bp.drawerTab = keepDrawerFrom.drawerTab
		bp.drawerFull = keepDrawerFrom.drawerFull
	}
	return bp
}

func (a *app) biliStartVideoLoads(bp *biliPlayer) {
	if bp == nil {
		return
	}
	a.biliLoadDetail(bp)
	a.biliLoadRelated(bp)
	a.biliLoadRelations(bp)
	if bp.video.CID > 0 {
		a.biliLoadStream(bp, bp.video.CID, max(0, bp.resume))
		a.biliLoadDanmaku(bp, bp.video.CID, bp.video.Duration)
		a.biliLoadPlayerInfo(bp, bp.video.CID)
	}
	if bp.video.AID > 0 {
		a.biliLoadComments(bp.comments, false)
	}
}

func (a *app) biliOpenVideoWithPlaylist(v bili.Video, resume time.Duration, pl *biliPlaylist, initialPlaylist bool) {
	if strings.TrimSpace(v.BVID) == "" {
		return
	}
	if a.biliShouldOpenInWindow() {
		a.biliOpenVideoInWindow(nil, v, resume, pl, initialPlaylist)
		return
	}
	a.biliOpenVideoInMain(v, resume, pl, initialPlaylist)
}

func (a *app) biliOpenVideoInMain(v bili.Video, resume time.Duration, pl *biliPlaylist, initialPlaylist bool) {
	if strings.TrimSpace(v.BVID) == "" {
		return
	}
	b := a.ensureBili()
	var keepDrawerFrom *biliPlayer
	if !initialPlaylist && pl != nil && b.player != nil && b.player.playlist == pl {
		keepDrawerFrom = b.player
	}
	audioOnly := b.player.continuesAudio(v, pl)
	a.biliReleasePlayer() // records where the video playing stopped, which may be v
	a.biliReleaseLive()

	bp := a.biliNewVideoPlayer(b, nil, v, resume, pl, keepDrawerFrom)
	bp.audioOnly = audioOnly
	p := &biliPage{
		kind:  biliPagePlayer,
		title: biliFirstNonEmpty(bp.video.Title, bp.video.BVID),
		video: bp.video,
	}
	if top := b.top(); top != nil && top.kind == biliPagePlayer {
		b.stack[len(b.stack)-1] = p
	} else {
		b.stack = append(b.stack, p)
	}
	b.player = bp
	a.biliResetSpeedToDefault(nil)
	a.biliStartVideoLoads(bp)
}

// biliResumeMin is how far into a video it has to have been played for
// opening it again to pick up there: a glance at its start does not count.
const biliResumeMin = 10 * time.Second

// biliVideoResume is where a video picks up from its record on this
// machine's timeline: its part (cid, 0 when the record predates parts) and
// the place. ok is false when it starts over: played less than
// biliResumeMin, or to within pgcWatchedMargin of its end.
func biliVideoResume(it hub.Item) (cid int64, at time.Duration, ok bool) {
	if it.Live || it.Progress < biliResumeMin || it.Duration > 0 && it.Progress >= it.Duration-pgcWatchedMargin {
		return 0, 0, false
	}
	return it.Ref, it.Progress, true
}

func (a *app) biliLoadDetail(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || bp.video.BVID == "" {
		return
	}
	bp.detailGen++
	bp.detailLoading = true
	bp.detailErr = ""
	gen, bvid, svc := bp.detailGen, bp.video.BVID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		detail, err := svc.VideoDetail(ctx, bvid)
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
			if detail.EPID > 0 {
				// A card with a CID may already have started a regular stream.
				bp.releasePlayer()
				bp.errMsg = ""
				bp.pgcWantEPID = detail.EPID
				a.biliLoadPGCDetail(bp)
				return
			}
			bp.detailLoaded = true
			bp.detail = detail
			// The header carries the notice too, but theater and immersive
			// layouts have no header: say it once on the video as well.
			if note := biliPaywallNotice(detail); note != "" {
				a.biliNotify(bp, note)
			}
			if bp.video.CID > 0 {
				for i, pg := range detail.Pages {
					if pg.CID == bp.video.CID {
						bp.partIdx = i
						break
					}
				}
			}
			if detail.Title != "" {
				bp.video.Title = detail.Title
				if bp.owner == nil {
					if top := b.top(); top != nil && top.kind == biliPagePlayer {
						top.title = detail.Title
					}
				}
			}
			if bp.owner != nil {
				bp.owner.syncTitle()
			}
			if detail.Cover != "" {
				bp.video.Cover = detail.Cover
			}
			if detail.AID > 0 {
				bp.video.AID = detail.AID
			}
			if detail.CID > 0 && bp.video.CID == 0 {
				bp.video.CID = detail.CID
			}
			if detail.Duration > 0 {
				bp.video.Duration = detail.Duration
			}
			if detail.Owner.Name != "" {
				bp.video.Owner = detail.Owner
			}
			bp.video.Stat = detail.Stat
			bp.video.Desc = detail.Desc
			cid := bp.currentCID()
			if cid > 0 && bp.pl.vp == nil && !bp.loading && bp.errMsg == "" {
				a.biliLoadStream(bp, cid, bp.resume)
			}
			if cid > 0 && !bp.dmLoaded && !bp.dmLoading {
				a.biliLoadDanmaku(bp, cid, bp.duration())
			}
			if cid > 0 && !bp.infoLoaded && !bp.infoLoading {
				a.biliLoadPlayerInfo(bp, cid)
			}
			if detail.Owner.MID > 0 {
				a.biliLoadRelations(bp)
			}
			if bp.video.AID > 0 && (bp.comments == nil || bp.comments.oid != bp.video.AID) {
				bp.comments = newBiliCommentFeed(bp.video.AID)
				a.biliLoadComments(bp.comments, false)
			}
		})
	}()
}

func (a *app) biliPlayPart(idx int) {
	if a.bili == nil {
		return
	}
	a.biliPlayPartFor(a.bili.player, idx)
}

func (a *app) biliPlayPartFor(bp *biliPlayer, idx int) {
	if a.bili == nil || bp == nil {
		return
	}
	if idx < 0 || idx >= len(bp.detail.Pages) {
		return
	}
	a.biliReportProgress(bp, bp.currentPos(), true)
	bp.releasePlayer()
	bp.partIdx = idx
	if bp.owner != nil {
		bp.owner.syncTitle()
	}
	bp.errMsg = ""
	bp.finished = false
	bp.paused = false
	bp.dragging = false
	bp.resume = 0
	bp.lastAt = 0
	bp.lastHubWall = time.Time{}
	bp.lastHubKey = ""
	bp.lastHubSec = 0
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
	bp.chaptersOpen = false
	bp.cmReplyRoot = 0
	bp.cmReplyParent = 0
	bp.cmReplyToName = ""

	a.biliResetSpeedToDefault(bp)
	pg := bp.detail.Pages[idx]
	a.biliLoadStream(bp, pg.CID, 0)
	a.biliLoadDanmaku(bp, pg.CID, pg.Duration)
	a.biliLoadPlayerInfo(bp, pg.CID)
}

func (a *app) biliPlaySeasonEpisode(ep bili.SeasonEpisode) {
	if a.bili == nil {
		return
	}
	a.biliPlaySeasonEpisodeFor(a.bili.player, ep)
}

func (a *app) biliPlaySeasonEpisodeFor(bp *biliPlayer, ep bili.SeasonEpisode) {
	if a.bili == nil || bp == nil || strings.TrimSpace(ep.BVID) == "" {
		return
	}
	if ep.BVID == bp.video.BVID {
		if ep.CID > 0 {
			for i, pg := range bp.detail.Pages {
				if pg.CID == ep.CID {
					if i != bp.partIdx {
						a.biliPlayPartFor(bp, i)
					}
					return
				}
			}
		}
		return
	}
	v := bili.Video{
		AID:      ep.AID,
		BVID:     ep.BVID,
		CID:      ep.CID,
		Title:    ep.Title,
		Cover:    ep.Cover,
		Duration: ep.Duration,
		Owner:    bp.video.Owner,
	}
	if bp.owner != nil {
		a.biliOpenVideoInWindow(bp.owner, v, 0, nil, false)
		return
	}
	a.biliOpenVideoInMain(v, 0, nil, false)
}

func (a *app) biliStepPart(delta int) {
	if a.bili == nil {
		return
	}
	a.biliStepPartFor(a.bili.player, delta)
}

func (a *app) biliStepPartFor(bp *biliPlayer, delta int) {
	if a.bili == nil || bp == nil || delta == 0 {
		return
	}
	if bp.pgc != nil && len(bp.pgc.Episodes) > 1 {
		next := bp.pgcEpIdx + delta
		if next >= 0 && next < len(bp.pgc.Episodes) {
			a.biliPlayPGCEpisodeFor(bp, next, 0)
		}
		return
	}
	if len(bp.detail.Pages) > 1 {
		next := bp.partIdx + delta
		if next >= 0 && next < len(bp.detail.Pages) {
			a.biliPlayPartFor(bp, next)
			return
		}
	}
	if bp.hasPlaylist() {
		a.biliStepPlaylistFor(bp, delta)
		return
	}
	if idx := bp.seasonEpIndex(); idx >= 0 {
		next := idx + delta
		if next >= 0 && next < len(bp.detail.Season.Episodes) {
			a.biliPlaySeasonEpisodeFor(bp, bp.detail.Season.Episodes[next])
		}
	}
}

func (a *app) biliLoadStream(bp *biliPlayer, cid int64, resume time.Duration) {
	if bp != nil {
		a.biliLoadStreamMode(bp, cid, resume, bp.audioOnly)
	}
}

func (a *app) biliLoadStreamMode(bp *biliPlayer, cid int64, resume time.Duration, audioOnly bool) {
	b := a.bili
	if b == nil || b.svc == nil || cid <= 0 {
		return
	}
	var pgcEPID int64
	if ep, ok := bp.currentPGCEpisode(); ok {
		pgcEPID = ep.EPID
	} else if bp.video.BVID == "" {
		return
	}
	a.biliLoadSponsor(bp)
	if bp.cancel != nil {
		bp.cancel()
		bp.cancel = nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	bp.cancel = cancel
	bp.loading = true
	bp.loadGen++
	bp.errMsg = ""

	gen := bp.loadGen
	pauseOnOpen := a.pauseOnOpen()
	switching := bp.pl.vp != nil && bp.audioOnly != audioOnly
	bp.fastRates = !audioOnly && hlsRateCap && a.biliRateFor(bp) > 2
	fastRates := bp.fastRates
	bvid := bp.video.BVID
	if bp.wantQN == 0 {
		bp.wantQN = biliPreferredQN(b)
	}
	qn := bp.wantQN
	wantAudioQN, audioTier := bp.wantAudioQN, a.biliAudioQuality
	if runtime.GOOS == "windows" && (audioTier == bili.AudioTierHighest || audioTier == bili.AudioTierFLAC) {
		// The native Windows muxer rejects non-AAC tracks.
		audioTier = bili.AudioTier192K
	}
	svc := b.svc
	native := a.win != nil && media.NativeAvailable
	openFn := a.biliStreamOpener(bvid)
	var accelize func(*media.DASHSource)
	if audioOnly {
		openFn = a.biliAudioOpener(false)
	} else {
		accelize = a.biliAccelStart(bp)
	}

	go func() {
		fetchPlayURL := func(reqQN int) (bili.Playback, error) {
			rctx, rcancel := context.WithTimeout(ctx, biliRequestTimeout)
			defer rcancel()
			var pb bili.Playback
			var err error
			if pgcEPID > 0 {
				pb, err = svc.PGCPlayURL(rctx, pgcEPID, cid, reqQN)
			} else {
				pb, err = svc.PlayURL(rctx, bvid, cid, reqQN)
			}
			if runtime.GOOS == "windows" {
				var playable []bili.QualityOption
				for _, o := range pb.AcceptAudioQualities {
					if o.QN != 30250 && o.QN != 30251 {
						playable = append(playable, o)
					}
				}
				pb.AcceptAudioQualities = playable
			}
			return pb.WithAudio(wantAudioQN, audioTier), err
		}
		pb, err := fetchPlayURL(qn)

		var pl players
		if err == nil && audioOnly {
			err = errors.New("此视频没有独立音轨")
			if pb.DASH != nil && pb.DASH.Audio != nil {
				opts := media.StreamOptions{Headers: pb.MediaHeaders, Client: svc.MediaClient(), Loudness: pb.Loudness}
				for _, u := range pb.DASH.Audio.URLs {
					if u == "" || ctx.Err() != nil {
						continue
					}
					attempt, stop := context.WithTimeout(ctx, biliDASHAttemptTimeout)
					pl, err = openFn(attempt, u, opts, false)
					stop()
					if err == nil {
						pb.URL = u
						break
					}
				}
			}
		} else if err == nil {
			if pb.DASH != nil {
				tryDASH := func(cur *bili.Playback, allowLowerRetry bool) (players, error, int) {
					dashCandidates := make([]*bili.DASHStream, 0, 1+len(cur.FallbackDASH))
					dashCandidates = append(dashCandidates, cur.DASH)
					dashCandidates = append(dashCandidates, cur.FallbackDASH...)

					var (
						lastErr       error
						timedOutMaxQN int
						minTriedQN    int
					)
					for i, cand := range dashCandidates {
						if ctx.Err() != nil {
							lastErr = ctx.Err()
							break
						}
						if cand == nil || len(cand.Video.URLs) == 0 {
							continue
						}
						// After a high-bitrate DASH timeout, skip same-or-higher QN
						// alternate codecs and drop straight to a lower bitrate (#408).
						if timedOutMaxQN > 0 && cand.Video.ID >= timedOutMaxQN {
							continue
						}
						dashSrc := toMediaDASH(cand)
						if dashSrc == nil {
							continue
						}
						accelize(dashSrc)
						if minTriedQN == 0 || (cand.Video.ID > 0 && cand.Video.ID < minTriedQN) {
							minTriedQN = cand.Video.ID
						}
						dashSrc.Duration = cur.Duration
						// SplitAudio: on Windows, play DASH audio via mygo/audio so
						// hold-boost speed changes and +5s seeks do not stall Media Foundation (#475).
						opts := media.StreamOptions{
							Headers:    cur.MediaHeaders,
							Client:     svc.MediaClient(),
							DASH:       dashSrc,
							Loudness:   cur.Loudness,
							SplitAudio: true,
							FastRates:  fastRates,
						}
						attemptCtx := ctx
						var attemptCancel context.CancelFunc
						hasMore := i < len(dashCandidates)-1 || cur.DurlURL != "" || (allowLowerRetry && biliNextLowerQN(cur.AcceptQualities, cand.Video.ID) > 0)
						if hasMore {
							// Reading whole tracks for FastRates takes longer than
							// a stream that will not open.
							attemptCtx, attemptCancel = context.WithTimeout(ctx, onOff(fastRates, 90*time.Second, biliDASHAttemptTimeout))
						}
						p, perr := openFn(attemptCtx, cand.Video.URLs[0], opts, native)
						if attemptCancel != nil {
							attemptCancel()
						}
						if perr == nil {
							cur.DASH = cand
							cur.FallbackDASH = append([]*bili.DASHStream(nil), dashCandidates[i+1:]...)
							cur.Quality = cand.Video.ID
							cur.QualityLabel = bili.QualityLabel(cand.Video.ID)
							cur.URL = cand.Video.URLs[0]
							// With the "dash: video … transfer=" line before it, app.log
							// tells whether a dark picture was an HDR (PQ) tier.
							log.Printf("bilibili: %s plays qn=%d %s", bvid, cand.Video.ID, cand.Video.Codecs)
							return p, nil, minTriedQN
						}
						lastErr = perr
						if errors.Is(perr, context.DeadlineExceeded) && cand.Video.ID > 0 && (timedOutMaxQN == 0 || cand.Video.ID < timedOutMaxQN) {
							timedOutMaxQN = cand.Video.ID
						}
					}
					return players{}, lastErr, minTriedQN
				}

				var (
					lastErr    error
					minTriedQN int
				)
				pl, lastErr, minTriedQN = tryDASH(&pb, true)
				// If every high-bitrate DASH candidate timed out and the video
				// advertises a lower quality not present in FallbackDASH,
				// re-request PlayURL at that lower quality once (#408).
				if lastErr != nil && errors.Is(lastErr, context.DeadlineExceeded) && ctx.Err() == nil {
					if lowerQN := biliNextLowerQN(pb.AcceptQualities, minTriedQN); lowerQN > 0 {
						if pb2, err2 := fetchPlayURL(lowerQN); err2 == nil && pb2.DASH != nil && pb2.DASH.Video.ID < minTriedQN {
							if len(pb2.AcceptQualities) == 0 {
								pb2.AcceptQualities = pb.AcceptQualities
							}
							if p2, errOpen, _ := tryDASH(&pb2, false); errOpen == nil {
								pl = p2
								pb = pb2
								lastErr = nil
							} else {
								lastErr = errOpen
							}
						}
					}
				}
				// Last-resort fallback to single-file durl when DASH fails on all tracks.
				if lastErr != nil && pb.DurlURL != "" && ctx.Err() == nil {
					opts := media.StreamOptions{
						Headers:       pb.MediaHeaders,
						Client:        svc.MediaClient(),
						Loudness:      pb.Loudness,
						SplitMP4Audio: true,
					}
					for i, u := range biliOrderedMediaURLs(pb.DurlURL, pb.DurlBackupURLs) {
						if ctx.Err() != nil {
							break
						}
						attemptCtx := ctx
						var attemptCancel context.CancelFunc
						if i == 0 && len(pb.DurlBackupURLs) > 0 {
							attemptCtx, attemptCancel = context.WithTimeout(ctx, biliDASHAttemptTimeout)
						}
						p, perr := openFn(attemptCtx, u, opts, native)
						if attemptCancel != nil {
							attemptCancel()
						}
						if perr == nil {
							pl = p
							pb.DASH = nil
							pb.URL = u
							lastErr = nil
							break
						}
					}
				}
				err = lastErr
			} else {
				candidates := biliOrderedMediaURLs(pb.URL, pb.BackupURLs)
				opts := media.StreamOptions{
					Headers:       pb.MediaHeaders,
					Client:        svc.MediaClient(),
					Loudness:      pb.Loudness,
					SplitMP4Audio: true,
				}
				var lastErr error
				for i, u := range candidates {
					if ctx.Err() != nil {
						lastErr = ctx.Err()
						break
					}
					attemptCtx := ctx
					var attemptCancel context.CancelFunc
					if i < len(candidates)-1 {
						attemptCtx, attemptCancel = context.WithTimeout(ctx, biliDASHAttemptTimeout)
					}
					p, perr := openFn(attemptCtx, u, opts, native)
					if attemptCancel != nil {
						attemptCancel()
					}
					if perr == nil {
						pl = p
						lastErr = nil
						break
					}
					lastErr = perr
				}
				err = lastErr
			}
		}

		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || bp.loadGen != gen || ctx.Err() != nil {
				pl.close()
				cancel()
				return
			}
			bp.loading = false
			bp.cancel = nil
			cancel()
			if switching && err != nil {
				pl.close()
				a.biliNotify(bp, onOff(audioOnly, "无法播放独立音轨，继续播放视频", "无法恢复视频，继续播放音频"))
				return
			}
			if switching {
				resume = bp.currentPos()
				bp.pl.close()
				if audioOnly {
					bp.accel.stop()
				}
			}
			// Always preserve resolved Playback metadata (AcceptQualities, Quality)
			// even if stream opening fails, so the user can manually switch quality.
			if pb.Quality > 0 || len(pb.AcceptQualities) > 0 {
				bp.pb = pb
			}
			if err != nil {
				pl.close()
				bp.errMsg = err.Error()
				return
			}
			bp.pb = pb
			if pb.DASH != nil {
				a.biliCDN.remember(pb.DASH.Video.URLs)
			}
			bp.pl = pl
			bp.errMsg = ""
			bp.finished = false

			bp.audioOnly = audioOnly
			startPos := resume
			if dur := bp.duration(); !switching && dur > 2*time.Second && startPos >= dur-time.Second {
				startPos = 0
			}
			speed := a.biliRateFor(bp)
			if speed <= 0 {
				speed = 1
			}
			bp.applySpeed(speed)
			if startPos > 0 {
				bp.seekMedia(startPos)
			} else {
				bp.lastAt = 0
				bp.resume = 0
			}
			if bp.owner == nil {
				volumeNow.Store(a.loudness())
			}
			bp.paused = pauseOnOpen() || (switching && bp.paused)
			if bp.paused {
				bp.pauseMedia()
			} else {
				bp.playMedia(a.biliSoundFor(bp))
			}
		})
	}()
}

// biliStreamOpener opens bvid's streams and logs each address that fails,
// with its host and how long it took, for 复制诊断信息 to show which CDN
// host held the video back (#271).
func (a *app) biliStreamOpener(bvid string) func(context.Context, string, media.StreamOptions, bool) (players, error) {
	open := a.openBiliStream
	if open == nil {
		open = a.openHGStreamDefault
	}
	return func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error) {
		start := time.Now()
		pl, err := open(ctx, rawURL, opts, native)
		if err != nil && !errors.Is(err, context.Canceled) {
			host := rawURL
			if u, perr := url.Parse(rawURL); perr == nil {
				host = u.Host
			}
			log.Printf("bilibili: open %s at %s failed after %.1fs: %v", bvid, host, time.Since(start).Seconds(), err)
		}
		return pl, err
	}
}

func (a *app) biliEnsurePlayerResumed() {
	b := a.bili
	if b == nil || b.player == nil {
		return
	}
	bp := b.player
	if bp.pl.vp != nil || bp.loading || bp.detailLoading || bp.errMsg != "" || bp.finished || (bp.pgc != nil && !bp.pgcStarted) {
		return
	}
	if bp.localPath != "" {
		a.biliOpenLocalStream(b, bp)
	} else if cid := bp.currentCID(); cid > 0 {
		a.biliLoadStream(bp, cid, bp.resume)
	}
}

// biliHidePlayer stops the player's media while a page opens over it and
// keeps the rest (its video, comments and where it was) for the way back,
// where biliEnsurePlayerResumed picks the stream up again.
func (a *app) biliHidePlayer() {
	if a.bili == nil || a.bili.player == nil {
		return
	}
	bp := a.bili.player
	if bp.pl.vp != nil && !bp.finished {
		bp.resume = bp.currentPos()
		a.biliReportProgress(bp, bp.resume, true)
	}
	bp.releasePlayer()
	a.dropPicture(modeBili)
	a.setPip(false) // nothing plays for 小窗 meanwhile (#297)
	if a.theater {
		a.setFullScreen(false)
	}
}

// biliReleasePlayer tears down the active player without leaving full screen
// or theater, so opening another video/PGC/live keeps the current window state
// (matching hgReleasePlayer, #62, #281).
func (a *app) biliReleasePlayer() {
	if a.bili != nil && a.bili.player != nil {
		bp := a.bili.player
		a.biliReportProgress(bp, bp.currentPos(), true)
		bp.releasePlayer()
		bp.detailGen++
		bp.dmGen++
		bp.infoGen++
		bp.subGen++
		bp.relGen++
		bp.relatedGen++
		a.bili.player = nil
	}
	a.clearDanmakuCanvases()
	a.dropPicture(modeBili)
}

// biliStopPlayer leaves the player: 小窗 closes with it, which
// biliReleasePlayer, as one video gives way to the next, leaves open (#297).
func (a *app) biliStopPlayer() {
	a.biliReleasePlayer()
	a.setPip(false)
	if a.theater {
		a.setFullScreen(false)
	}
}

func (a *app) biliTogglePlay() {
	if a.bili == nil {
		return
	}
	a.biliTogglePlayFor(a.bili.player)
}

func (a *app) biliTogglePlayFor(bp *biliPlayer) {
	if bp == nil || bp.pl.vp == nil {
		return
	}
	if bp.finished {
		bp.finished = false
		a.biliSeek(bp, 0)
		bp.paused = false
		bp.playMedia(a.biliSoundFor(bp))
		return
	}
	bp.paused = !bp.paused
	if bp.paused {
		a.biliReportProgress(bp, bp.currentPos(), true)
		bp.pauseMedia()
	} else {
		if bp.owner == nil {
			volumeNow.Store(a.loudness())
		}
		bp.playMedia(a.biliSoundFor(bp))
	}
}

func (a *app) biliSeek(bp *biliPlayer, target time.Duration) {
	if bp == nil || bp.pl.vp == nil {
		return
	}
	dur := bp.duration()
	if at := bp.currentPos(); a.bili != nil && seekRunsOut(bp.paused, at, target, dur) {
		if !bp.finished {
			a.biliFinish(bp, at, dur)
		}
		return
	}
	if dur > time.Second {
		target = max(0, min(target, dur-time.Second))
	} else {
		target = max(0, target)
	}
	bp.jump(target)
	bp.dm.seek(target)
	bp.sponsor.seekedTo(target)
}

func (a *app) biliSeekRelative(delta time.Duration) {
	if a.bili == nil || a.bili.player == nil {
		return
	}
	bp := a.bili.player
	if bp.pl.vp == nil {
		return
	}
	a.biliSeek(bp, bp.currentPos()+delta)
}

func (a *app) biliSetQuality(qn int, label string) {
	if a.bili == nil {
		return
	}
	a.biliSetQualityFor(a.bili.player, qn, label)
}

func (a *app) biliSetQualityFor(bp *biliPlayer, qn int, label string) {
	if a.bili == nil || bp == nil {
		return
	}
	if bp.wantQN == qn && bp.pb.Quality == qn {
		setBiliPreferredQN(a.bili, qn)
		return
	}
	bp.wantQN = qn
	setBiliPreferredQN(a.bili, qn)
	pos := bp.currentPos()
	bp.releasePlayer()
	a.biliNotify(bp, "清晰度："+label)
	a.biliLoadStream(bp, bp.currentCID(), pos)
}

func (a *app) biliLoadDanmaku(bp *biliPlayer, cid int64, dur time.Duration) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || cid <= 0 || bp.dmLoading {
		return
	}
	bp.dmLoading = true
	bp.dmGen++
	gen, svc := bp.dmGen, b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, err := svc.Danmaku(ctx, cid, dur)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || bp.dmGen != gen {
				return
			}
			bp.dmLoading = false
			bp.dmLoaded = true
			if err == nil {
				bp.danmaku = items
			}
		})
	}()
}

func (a *app) biliLoadComments(f *biliCommentFeed, reset bool) {
	b := a.bili
	if b == nil || b.svc == nil || f == nil || f.oid <= 0 || f.commentType <= 0 {
		return
	}
	if reset {
		f.reset()
	}
	if f.loading || (!reset && f.loaded && !f.hasMore) {
		return
	}
	f.loading = true
	f.err = ""
	gen, oid, offset, sortMode, svc := f.gen, f.oid, f.offset, f.sortMode, b.svc
	kind := f.commentType

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		var page bili.CommentPage
		var err error
		if kind == 1 {
			page, err = svc.Comments(ctx, oid, offset, sortMode)
		} else if dyn, ok := svc.(bili.DynamicCommentService); ok {
			page, err = dyn.CommentsByType(ctx, kind, oid, offset, sortMode)
		} else {
			err = errors.New("动态评论暂不可用")
		}
		cancel()
		a.post(func() {
			if a.bili != b || f.gen != gen {
				return
			}
			f.loading = false
			if err != nil {
				f.err = err.Error()
				return
			}
			f.loaded = true
			f.err = ""
			f.appendUnique(page.Items)
			f.offset = page.NextOffset
			f.hasMore = page.HasMore
			f.guestLimited = page.GuestLimited
			if page.Total > f.total {
				f.total = page.Total
			}
		})
	}()
}

func (a *app) biliToggleReplyThread(f *biliCommentFeed, rootRPID int64) {
	if f == nil || rootRPID <= 0 {
		return
	}
	th := f.threads[rootRPID]
	if th == nil {
		th = &biliReplyThread{seen: map[int64]bool{}, page: 1, hasMore: true}
		f.threads[rootRPID] = th
	}
	th.open = !th.open
	if th.open && !th.loaded && !th.loading {
		a.biliLoadReplies(f, rootRPID, th)
	}
}

func (a *app) biliLoadReplies(f *biliCommentFeed, rootRPID int64, th *biliReplyThread) {
	b := a.bili
	if b == nil || b.svc == nil || f == nil || th == nil || th.loading || (th.loaded && !th.hasMore) {
		return
	}
	th.loading = true
	th.err = ""
	gen, oid, reqPage, svc := th.gen, f.oid, max(1, th.page), b.svc
	kind := f.commentType
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		var page bili.CommentPage
		var err error
		if kind == 1 {
			page, err = svc.Replies(ctx, oid, rootRPID, reqPage)
		} else if dyn, ok := svc.(bili.DynamicCommentService); ok {
			page, err = dyn.RepliesByType(ctx, kind, oid, rootRPID, reqPage)
		} else {
			err = errors.New("动态评论暂不可用")
		}
		cancel()
		a.post(func() {
			if a.bili != b || th.gen != gen {
				return
			}
			th.loading = false
			if err != nil {
				th.err = err.Error()
				return
			}
			th.loaded = true
			th.appendUnique(page.Items)
			th.page = reqPage + 1
			th.hasMore = page.HasMore
		})
	}()
}

func (a *app) biliLoadRelated(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || bp.video.BVID == "" || bp.relatedLoading {
		return
	}
	bp.relatedLoading = true
	bp.relatedGen++
	gen, bvid, svc := bp.relatedGen, bp.video.BVID, b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, err := svc.Related(ctx, bvid)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || bp.relatedGen != gen {
				return
			}
			bp.relatedLoading = false
			bp.relatedLoaded = true
			if err == nil {
				bp.related = items
			}
		})
	}()
}

func (a *app) biliTick(bp *biliPlayer, at, dur time.Duration) {
	b := a.bili
	if b == nil || bp == nil || bp.pl.vp == nil {
		return
	}
	// Share measurements with other windows during long playbacks.
	if x := &bp.accel; x.handle != nil && x.record != nil && time.Now().After(x.nextRecord) {
		x.record(x.handle.Stats().Nodes)
		x.nextRecord = time.Now().Add(time.Minute)
	}
	// Automatic mid-stream fallback if AVPlayer/Media Foundation rejects the
	// active DASH track (e.g. CoreMedia -12927 after WaitReady) while a safer
	// fallback track or durl remains available.
	if verr := bp.pl.vp.Err(); verr != nil && !errors.Is(verr, io.EOF) && !bp.loading && !bp.audioOnly {
		if len(bp.pb.FallbackDASH) > 0 || (bp.pb.DASH != nil && bp.pb.DurlURL != "") {
			a.biliTryFallbackDASH(bp)
			return
		}
	}
	if bp.seeking {
		if bp.isSeeking() {
			return
		}
		bp.seeking = false
		bp.lastAt = at
		return
	}
	if bp.paused || bp.finished {
		return
	}
	if a.biliSponsorTick(bp, at, dur) {
		return
	}
	if bp.ended(at, dur) {
		a.biliFinish(bp, at, dur)
		return
	}
	bp.lastAt = at
	bp.resume = at
	a.biliReportProgress(bp, at, false)
}

// biliFinish records completion before deciding whether to advance.
func (a *app) biliFinish(bp *biliPlayer, at, dur time.Duration) {
	b := a.bili
	bp.finished = true
	if biliPreviewCut(bp, at, dur) {
		a.biliNotify(bp, "试看结束："+biliPaywallNotice(bp.detail))
	}
	donePos := dur
	if donePos <= 0 {
		donePos = at
	}
	bp.lastAt = donePos
	bp.resume = donePos
	a.biliReportProgress(bp, donePos, true)
	if !a.biliAutoNext {
		bp.paused = true
		bp.pauseMedia()
	} else if bp.pgc != nil && bp.pgcEpIdx+1 < len(bp.pgc.Episodes) {
		nextIdx := bp.pgcEpIdx + 1
		a.post(func() {
			if a.bili == b && b.ownsPlayer(bp) && bp.pgcEpIdx+1 == nextIdx {
				a.biliPlayPGCEpisodeFor(bp, nextIdx, 0)
			}
		})
	} else if bp.partIdx+1 < len(bp.detail.Pages) {
		nextIdx := bp.partIdx + 1
		a.post(func() {
			if a.bili == b && b.ownsPlayer(bp) && bp.partIdx+1 == nextIdx {
				a.biliPlayPartFor(bp, nextIdx)
			}
		})
	} else if bp.hasPlaylist() && bp.playlist.hasNext() {
		pl := bp.playlist
		nextPos := pl.pos + 1
		a.post(func() {
			if a.bili == b && b.ownsPlayer(bp) && bp.playlist == pl && pl.pos+1 == nextPos {
				a.biliPlayPlaylistAtFor(bp, pl, nextPos)
			}
		})
	} else if idx := bp.seasonEpIndex(); idx >= 0 && idx+1 < len(bp.detail.Season.Episodes) {
		nextEp := bp.detail.Season.Episodes[idx+1]
		a.post(func() {
			if a.bili == b && b.ownsPlayer(bp) && bp.seasonEpIndex() == idx {
				a.biliPlaySeasonEpisodeFor(bp, nextEp)
			}
		})
	} else {
		bp.paused = true
		bp.pauseMedia()
	}
}

func (a *app) biliTryFallbackDASH(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || bp.loading {
		return
	}
	nextPB := bp.pb
	var (
		cand    *bili.DASHStream
		useDurl bool
	)
	if len(nextPB.FallbackDASH) > 0 {
		cand = nextPB.FallbackDASH[0]
		nextPB.FallbackDASH = append([]*bili.DASHStream(nil), nextPB.FallbackDASH[1:]...)
		nextPB.DASH = cand
		nextPB.Quality = cand.Video.ID
		nextPB.QualityLabel = bili.QualityLabel(cand.Video.ID)
		if len(cand.Video.URLs) > 0 {
			nextPB.URL = cand.Video.URLs[0]
		}
	} else if nextPB.DurlURL != "" {
		useDurl = true
		nextPB.DASH = nil
		nextPB.URL = nextPB.DurlURL
		nextPB.BackupURLs = append([]string(nil), nextPB.DurlBackupURLs...)
		nextPB.DurlURL = ""
	} else {
		return
	}

	resume := bp.resume
	pauseOnOpen := a.pauseOnOpen()
	bp.releasePlayer()
	ctx, cancel := context.WithCancel(context.Background())
	bp.cancel = cancel
	bp.loading = true
	bp.errMsg = ""
	bp.pb = nextPB
	gen := bp.loadGen
	svc := b.svc
	native := a.win != nil && media.NativeAvailable
	openFn := a.biliStreamOpener(bp.video.BVID)
	accelize := a.biliAccelStart(bp)

	fastRates := bp.fastRates
	go func() {
		opts := media.StreamOptions{
			Headers:       nextPB.MediaHeaders,
			Client:        svc.MediaClient(),
			Loudness:      nextPB.Loudness,
			SplitAudio:    !useDurl,
			SplitMP4Audio: useDurl,
			FastRates:     fastRates,
		}
		targetURL := nextPB.URL
		if !useDurl {
			if ds := toMediaDASH(cand); ds != nil {
				ds.Duration = nextPB.Duration
				accelize(ds)
				opts.DASH = ds
			}
		}
		pl, err := openFn(ctx, targetURL, opts, native)
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || bp.loadGen != gen || ctx.Err() != nil {
				pl.close()
				cancel()
				return
			}
			bp.loading = false
			bp.cancel = nil
			cancel()
			if err != nil {
				pl.close()
				if len(bp.pb.FallbackDASH) > 0 || (bp.pb.DASH != nil && bp.pb.DurlURL != "") {
					a.biliTryFallbackDASH(bp)
					return
				}
				bp.errMsg = err.Error()
				return
			}
			bp.pl = pl
			bp.errMsg = ""
			bp.finished = false
			speed := a.biliRateFor(bp)
			if speed <= 0 {
				speed = 1
			}
			bp.applySpeed(speed)
			if resume > 0 {
				bp.seekMedia(resume)
			}
			if bp.owner == nil {
				volumeNow.Store(a.loudness())
			}
			bp.paused = pauseOnOpen()
			if bp.paused {
				bp.pauseMedia()
			} else {
				bp.playMedia(a.biliSoundFor(bp))
			}
		})
	}()
}

// --- Classic & Immersive Watch Page Layouts ---

func normalizeBiliWatchLayout(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "immersive") {
		return "immersive"
	}
	return ""
}

func (a *app) biliImmersiveWatch() bool {
	return normalizeBiliWatchLayout(a.biliWatchLayout) == "immersive"
}

// biliImmersiveStage reports whether the main window renders the full-height
// immersive layout: stage reaching window y=0 under an auto-hiding full-width
// floating top bar, left dock hidden, and right drawer kept clear below
// topBarHeight / Windows caption buttons (#516, #530, #540, #564).
func (a *app) biliImmersiveStage(bw *biliWindow) bool {
	return bw == nil && !a.theater && a.biliPlaying() && a.biliImmersiveWatch() && !a.commentsBelow
}

// biliWatchLayoutToggle renders the compact segmented pill next to the back
// button in the top bar so users can switch between Classic Wide and BewlyCat
// Immersive watch layouts in one click.
func (a *app) biliWatchLayoutToggle(c *ui.Context) {
	immersive := a.biliImmersiveWatch()
	ui.Row(c.Key("bili-watch-layout-toggle")).Height(28).Padding(2, 3).Gap(2).Radius(14).AlignItems(ui.Center).
		Background(pal.pillBg).Border(1, pal.pillBorder).Shrink(0).Children(func() {
		opt := func(key, text, label, tip string, active bool, val string) {
			btn := ui.ButtonBase(c.Key(key)).Height(22).PaddingX(9).Radius(11).
				Center().FocusRing(false).Label(tl(label)).Tooltip(tl(tip))
			switch {
			case active:
				btn.Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.42))
			case btn.Hovered():
				btn.Background(pal.pillHoverBg)
			}
			btn.Children(func() {
				ui.Text(c, tl(text)).FontSize(11.5).FontWeight(onOff(active, 600, 500)).
					TextColor(onOff(active, pal.accent, onOff(btn.Hovered(), pal.text, pal.muted))).SingleLine()
			})
			if btn.Clicked() {
				a.biliWatchLayout = val
			}
		}
		opt("bwl:classic", "经典", "经典布局", "经典两栏宽屏布局（简介与三连在视频下方）", !immersive, "")
		opt("bwl:immersive", "沉浸", "沉浸布局", "沉浸布局（左侧全高视频与弹幕栏，右侧信息与评论）", immersive, "immersive")
	})
}

func (a *app) biliPlayerView(c *ui.Context, b *biliApp, p *biliPage) {
	bp := b.player
	if bp == nil {
		bp = &biliPlayer{
			video:        p.video,
			detail:       bili.VideoDetail{Video: p.video},
			wantQN:       biliPreferredQN(b),
			drawerTab:    biliDrawerTabComments,
			activeSubIdx: -1,
			comments:     newBiliCommentFeed(p.video.AID),
		}
		b.player = bp
	}
	a.biliRenderPlayer(c, b, bp)
}

func (a *app) biliRenderPlayer(c *ui.Context, b *biliApp, bp *biliPlayer) {
	if bp == nil {
		return
	}
	bw := bp.owner
	theater := a.biliTheater(bw)
	winW, winH := a.biliRoomSize(c, bw)
	if !bp.drawerInit {
		bp.drawerOpen = bp.drawerFull.start(theater, winW >= biliDrawerDefaultMinW)
		bp.drawerInit = true
	}
	bp.drawerFull.follow(theater, &bp.drawerOpen)

	below := a.commentsBelow && bp.drawerOpen // 互动面板位置 下方: the panel under the video (#207)
	if theater && below {
		a.biliTheaterBelow(c, bw, "bili-theater-below", func() { a.biliStage(c, b, bp, false) }, func() { a.biliDrawer(c, b, bp, winW-32, false) })
		return
	}
	if theater {
		row := ui.Row(c.Key("bili-player-row")).Grow(1).AlignItems(ui.Stretch)
		row.Children(func() {
			a.biliStage(c, b, bp, false)
			if bp.drawerOpen {
				a.biliTheaterSide(c, bw, "bili-theater-drawer", a.biliDrawerSideW(winW), func() { a.biliDrawer(c, b, bp, a.biliDrawerSideW(winW), false) })
			}
		})
		return
	}

	if !below && a.biliImmersiveWatch() {
		topPad := onOff(a.biliImmersiveStage(bw), float32(0), 4)
		ui.Row(c.Key("bili-player-row")).Grow(1).MinHeight(0).Padding(topPad, 14, 12, 14).Gap(14).AlignItems(ui.Stretch).Children(func() {
			// Full-height stage with rounded corners; danmaku composer lives in the auto-hiding bottom bar (#547).
			ui.Column(c.Key("bili-watch-main")).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				a.biliStage(c, b, bp, false)
			})
			// Right sidebar: 详情 / 选集 / 评论 / 推荐 / 弹幕 on one tab line (#295).
			if bp.drawerOpen {
				a.biliDrawer(c, b, bp, a.biliDrawerSideW(winW), true)
			}
		})
		return
	}

	inset := a.biliWatchInset(winW, bw)
	// Main Watch Column: Title+Stats -> 16:9 Stage -> Danmaku Bar -> Action Bar + Synopsis
	watchMain := func() {
		ui.Column(c.Key("bili-watch-main")).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.biliWatchHeader(c, bp)
			a.biliStage(c, b, bp, true)
			a.biliDanmakuSendBar(c, bp)
			a.biliWatchToolbarAndDesc(c, bp, winH)
		})
	}
	if below {
		ui.Column(c.Key("bili-player-below")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Children(func() {
			a.biliBelowSplit(c, bw, "bili-below", 360, watchMain, func() { a.biliDrawer(c, b, bp, winW-2*inset, false) })
		})
		return
	}

	ui.Row(c.Key("bili-player-row")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Gap(18).AlignItems(ui.Stretch).Children(func() {
		watchMain()

		// Right Sidebar Column: UP Card / Bangumi Card -> 选集 / 评论 / 相关推荐 / 弹幕
		if bp.drawerOpen {
			a.biliDrawer(c, b, bp, a.biliDrawerSideW(winW), false)
		}
	})
}

// biliPaywallNotice is what the watch page says about a video this account
// may watch only in part (#317), "" when it may watch all of it.
func biliPaywallNotice(d bili.VideoDetail) string {
	switch d.PayBadge {
	case "":
		return ""
	case "充电专属":
		switch {
		case d.UpowerPlay:
			return ""
		case d.UpowerPreview:
			return "充电专属视频：未给 UP 主充电只能试看前一部分，试看完会停止播放"
		}
		return "充电专属视频：给 UP 主充电后才能观看"
	case "付费合集":
		return "付费合集：未购买可能只能试看一部分"
	}
	return "付费视频：未购买可能只能试看一部分"
}

// biliPreviewCut reports a paid video's stream ending well before the
// length its page gives the part: the preview is over, not the video.
func biliPreviewCut(bp *biliPlayer, at, dur time.Duration) bool {
	if biliPaywallNotice(bp.detail) == "" {
		return false
	}
	want := bp.detail.Duration
	if pg, ok := bp.currentPart(); ok && pg.Duration > 0 {
		want = pg.Duration
	}
	end := max(at, dur)
	return want > 0 && end > 0 && end < want-10*time.Second
}

func (a *app) biliWatchHeader(c *ui.Context, bp *biliPlayer) {
	ui.Column(c.Key("bili-watch-head")).Padding(0, 2, 10, 2).Gap(5).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if bp.owner == nil {
				ui.Text(c, tl(biliFirstNonEmpty(bp.video.Title, bp.video.BVID))).FontSize(18.5).FontWeight(700).
					TextColor(pal.strong).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			}
			if ep, ok := bp.currentPGCEpisode(); ok {
				ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(pal.accent.Alpha(0.14)).Children(func() {
					ui.Text(c, tl(pgcEpisodeLabel(ep))).FontSize(11.5).FontWeight(600).TextColor(pal.accent).SingleLine().MaxWidth(240)
				})
			} else if pg, ok := bp.currentPart(); ok && len(bp.detail.Pages) > 1 {
				ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(pal.pillBg).Children(func() {
					ui.Text(c, fmt.Sprintf("P%d %s", pg.Index, pg.Part)).FontSize(11.5).FontWeight(500).TextColor(pal.muted).SingleLine().MaxWidth(220)
				})
			}
			a.biliSponsorBadges(c, bp)
			biliPayBadge(c, bp.detail.PayBadge)
		})
		if note := biliPaywallNotice(bp.detail); note != "" {
			ui.Text(c, tl(note)).FontSize(12.5).FontWeight(500).TextColor(ui.Hex("#fb7299")).MaxLines(2)
		}
		ui.Row(c).Gap(14).AlignItems(ui.Center).Children(func() {
			if bp.pgc != nil {
				if bp.pgc.Score != "" {
					ui.Text(c, tl("★ "+bp.pgc.Score+"分")).FontSize(12).FontWeight(600).TextColor(ui.Hex("#ff9f43")).SingleLine()
				}
				if bp.pgc.IndexShow != "" {
					ui.Text(c, tl(bp.pgc.IndexShow)).FontSize(12).TextColor(pal.faint).SingleLine()
				}
				if bp.pgc.Areas != "" {
					ui.Text(c, tl(bp.pgc.Areas)).FontSize(12).TextColor(pal.faint).SingleLine()
				}
				biliOnlineText(c, bp, 12)
				if len(bp.danmaku) > 0 {
					ui.Text(c, tl(fmt.Sprintf("弹幕 %d", len(bp.danmaku)))).FontSize(12).TextColor(pal.faint).SingleLine()
				}
			} else {
				if bp.video.Stat.View > 0 {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconPlay).Size(10, 10).TextColor(pal.faint)
						ui.Text(c, tl(biliCount(bp.video.Stat.View))).FontSize(12).TextColor(pal.faint).SingleLine()
					})
				}
				biliOnlineText(c, bp, 12)
				if bp.video.Stat.Danmaku > 0 || len(bp.danmaku) > 0 {
					dmN := bp.video.Stat.Danmaku
					if dmN == 0 {
						dmN = int64(len(bp.danmaku))
					}
					ui.Text(c, tl("弹幕 "+biliCount(dmN))).FontSize(12).TextColor(pal.faint).SingleLine()
				}
				if !bp.video.PubDate.IsZero() {
					ui.Text(c, tl(bp.video.PubDate.Format("2006-01-02 15:04"))).FontSize(12).TextColor(pal.faint).SingleLine()
				}
				if bp.video.TName != "" {
					ui.Row(c).Height(19).PaddingX(7).Radius(4).AlignItems(ui.Center).Background(pal.pillBg).Children(func() {
						ui.Text(c, tl(bp.video.TName)).FontSize(11).TextColor(pal.muted).SingleLine()
					})
				}
			}
		})
	})
}

// biliOnlineText is 「N 人正在看」 in a meta row, where B站 shows it (#784).
func biliOnlineText(c *ui.Context, bp *biliPlayer, size float32) {
	if o := bp.online; o.total != "" && o.cid == bp.currentCID() {
		ui.Text(c, tl(biliCountWords(o.total)+" 人正在看")).FontSize(size).TextColor(pal.faint).SingleLine()
	}
}

// biliCountWords is a count as B站 words it, "38" or "1.2万+", in the
// interface's language: English has "12K+".
func biliCountWords(s string) string {
	num, plus := strings.CutSuffix(s, "+")
	n := bili.ParseCount(num)
	if !uiEnglish.Load() || n == 0 {
		return s
	}
	return countEnglish(n) + onOff(plus, "+", "")
}

// biliDanmakuSendBar renders bilibili.com's iconic player footer bar glued
// directly below the 16:9 video player (loaded count, toggle, settings, input).
func (a *app) biliDanmakuSendBar(c *ui.Context, bp *biliPlayer) {
	ui.Row(c.Key("bili-dm-footer")).Height(46).Padding(0, 12, 0, 14).Gap(10).AlignItems(ui.Center).
		Radius(0, 0, 8, 8).Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		dmStat := fmt.Sprintf("已装填 %d 条弹幕", len(bp.danmaku))
		if bp.dmLoading {
			dmStat = "正在装填弹幕…"
		}
		ui.Text(c, tl(dmStat)).FontSize(12).TextColor(pal.muted).SingleLine().Shrink(0)

		ui.Box(c).Width(1).Height(16).Background(pal.hairline)

		// Danmaku on/off toggle
		on := !a.dmHidden(modeBili)
		dmToggle := ui.ButtonBase(c.Key("bili-bar-dm-toggle")).Height(26).PaddingX(8).Radius(6).Center().FocusRing(false).Label(tl("弹幕开关"))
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
			a.toggleDanmaku(modeBili)
			if !a.dmHidden(modeBili) && !bp.dmLoaded && !bp.dmLoading {
				a.biliLoadDanmaku(bp, bp.currentCID(), bp.duration())
			}
		}

		// Pill danmaku input + Bilibili pink send button
		ui.Row(c.Key("bili-bar-dm-input-wrap")).Grow(1).MinWidth(140).Height(32).Radius(6).Clip().
			Background(pal.searchTint).Border(1, pal.searchBorder).AlignItems(ui.Center).Children(func() {
			in := ui.TextInputBase(c.Key("bili-dm-input"), &bp.dmDraft).Bind(&bp.dmInputBox).Grow(1).MinWidth(0).
				Padding(0, 8, 0, 10).Placeholder(tl("发一条友善的弹幕见证当下…")).FontSize(12.5).Label(tl("弹幕输入框"))
			if in.Submitted() {
				a.biliSendDanmaku(bp)
			}
			disabled := bp.dmSending || strings.TrimSpace(bp.dmDraft) == ""
			sendBtn := ui.ButtonBase(c.Key("bili-dm-send")).Height(32).PaddingX(16).Center().
				FocusRing(false).Disabled(disabled).Label(tl("发送弹幕"))
			if disabled {
				sendBtn.Background(pal.accent.Alpha(0.45))
			} else {
				sendBtn.Background(onOff(sendBtn.Hovered(), pal.accent.Alpha(0.88), pal.accent))
			}
			sendBtn.Children(func() {
				ui.Text(c, tl(onOff(bp.dmSending, "…", "发送"))).FontSize(12.5).FontWeight(600).TextColor(white).SingleLine()
			})
			if sendBtn.Clicked() {
				a.biliSendDanmaku(bp)
			}
		})

		if !bp.drawerOpen && openSideButton(c, "bili-open-sidebar") {
			bp.drawerOpen = true
		}
	})
}

func (a *app) biliTagPills(c *ui.Context, bp *biliPlayer, compact bool) {
	if len(bp.detail.Tags) == 0 {
		return
	}
	h := onOff(compact, float32(22), 24)
	padX := onOff(compact, float32(8), 10)
	gap := onOff(compact, float32(6), 8)
	fontSize := onOff(compact, float32(11.5), 12)
	ui.Row(c.Key("bili-watch-tags")).Wrap().Gap(gap).Children(func() {
		for _, tag := range bp.detail.Tags {
			pill := ui.ButtonBase(c.Key("bili-tag:" + tag)).Height(h).PaddingX(padX).Radius(h / 2).Center().
				FocusRing(false).Label(tl("标签 " + tag))
			hov := pill.Hovered()
			pill.Background(onOff(hov, pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
				ui.Text(c, tl(tag)).FontSize(fontSize).TextColor(onOff(hov, pal.accent, pal.muted)).SingleLine().MaxWidth(240)
			})
			if pill.Clicked() {
				a.biliSearchWord(tag)
			}
		}
	})
}

// biliWatchToolbarAndDesc reads under the danmaku bar: what the video is
// about first, then what to do with it. A long description, opened, scrolls
// in the room watchFootMaxHeight leaves.
func (a *app) biliWatchToolbarAndDesc(c *ui.Context, bp *biliPlayer, winH float32) {
	shrink := onOff[float32](a.commentsBelow && bp.drawerOpen, 1, 0) // over the comments, it gives the video room and scrolls (#207)
	ui.Scroll(c.Key("bili-watch-foot:"+bp.video.BVID)).MaxHeight(watchFootMaxHeight(winH, bp.descOpen)).Shrink(shrink).MinHeight(0).FillWidth().
		AlignItems(ui.Stretch).Padding(16, 2, 0, 2).Gap(14).TrackScroll(&bp.footScroll).Children(func() {
		if desc := strings.TrimSpace(bp.video.Desc); desc != "" {
			watchDesc(c, "bili-desc", &bp.descOpen, &bp.footScroll, func(lines int) ui.Element { return a.descRuns(c, desc, lines) }, nil)
		}
		ui.Row(c.Key("bili-watch-actions")).Gap(10).AlignItems(ui.Center).Children(func() {
			a.biliWatchActionBar(c, bp, false)
		})
		// The tags close the foot, as on bilibili.com: each searches for itself
		// over the video, as a search word in a comment does.
		a.biliTagPills(c, bp, false)
	})
}

// openSideButton opens a player's side panel once closed, at the end of the
// buttons under the video.
func openSideButton(c *ui.Context, key string) bool {
	sb := ui.ButtonBase(c.Key(key)).Height(30).PaddingX(10).Radius(6).Center().FocusRing(false).Label(tl("展开侧栏"))
	sb.Background(onOff(sb.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
		ui.Text(c, tl("展开侧栏")).FontSize(12).FontWeight(500).TextColor(pal.text).SingleLine()
	})
	return sb.Clicked()
}

func (a *app) biliStage(c *ui.Context, b *biliApp, bp *biliPlayer, attachFooter bool) {
	bw := bp.owner
	theater := a.biliTheater(bw)
	full := a.biliFullScreen(bw)
	clear := a.biliClear(bw)
	pipActive := bw == nil && a.pipOn
	surface := a.biliSurface(bw)

	radius := onOff(theater, float32(0), 8)
	box := ui.Box(c.Key("bili-stage")).Grow(1).MinHeight(240).Clip().Background(ui.RGB(0, 0, 0))
	if a.biliRight[0] == biliRightNone && a.biliRight[1] == biliRightNone {
		a.coverMenu(box, b.img, bp.downloadCoverURL(), platformBili, biliPipTitle(bp), bp.video.BVID)
	}
	if attachFooter && !theater {
		box.Radius(8, 8, 0, 0)
	} else {
		box.Radius(radius)
	}
	if nativePlayer(bp.pl.vp) && !pipActive {
		box.Background(ui.Color{})
	}

	box.Children(func() {
		picture := ui.Box(c.Key("bili-picture")).Absolute().Top(0).Left(0).Right(0).Bottom(0)
		if !pipActive {
			picture.HandleInput(a.biliPictureInput(bp))
		}

		bounds := box.Bounds()
		now := c.Now()
		px, py, over := box.PointerPosition()
		overBar := over && bounds.H > 0 && py >= bounds.H-72
		overOverlay := over && !clear && bp.hud.overlayHovered
		if clear && !bp.clearWas {
			bp.audioOpen = false
			bp.chaptersOpen = false
		}
		bp.clearWas = clear
		inlineDM := !attachFooter
		pinned := bp.paused || bp.dragging || bp.errMsg != "" ||
			bp.audioOpen || bp.qualityOpen || bp.speedOpen || bp.volumeOpen || bp.dmSettingsOpen || bp.subtitleOpen || bp.chaptersOpen || bp.coinOpen || bp.favOpen ||
			(inlineDM && (c.Focused(bp.dmInputBox) || bp.dmSending)) ||
			overBar || overOverlay ||
			bp.sponsor.menuOpen || bp.sponsor.hovered || bp.accel.menuOpen
		wantControls, hideIn := bp.hud.want(now, px, py, over, pinned)
		if bw == nil {
			a.clearStage = true
		}
		if hideIn > 0 {
			c.After(hideIn)
		}
		alpha := box.AnimateTo("bili-controls-alpha", onOff(wantControls, float32(1), float32(0)), ui.Animation{Duration: 200 * time.Millisecond})
		if !wantControls {
			box.Cursor(ui.CursorNone)
			picture.Cursor(ui.CursorNone)
		}

		picture.Children(func() {
			if pipActive { // playing in 小窗 (#297): a player shows in one place at a time
				var cover *ui.Bitmap
				if b != nil && b.img != nil && bp.video.Cover != "" {
					cover = b.img.get(bili.ResizeImageURL(bp.video.Cover, 960, 540))
				}
				a.inPip(c, cover)
				return
			}
			if bp.audioOnly {
				biliListeningStage(c, b, bp.video.Cover, biliPipTitle(bp), bp.video.Owner.Name, bp.paused, bounds)
				return
			}
			if bp.pl.vp != nil {
				surface.video(c, bp.pl.vp, false, ui.Element{}, radius).Fill().Fit(ui.Contain)
			}
			if !videoPictureReady(bp.pl.vp) && b != nil && b.img != nil && bp.video.Cover != "" {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGB(0, 0, 0)).PassThrough().Children(func() {
					if bmp := b.img.get(bili.ResizeImageURL(bp.video.Cover, 960, 540)); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain).PassThrough()
					}
				})
			}
			if bp.paused && bp.pl.vp != nil && bp.errMsg == "" {
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
					ui.Icon(c, iconPlay).Size(60, 60).TextColor(white).Opacity(0.85)
				})
			}
		})

		at := bp.at()
		dur := bp.duration()
		a.biliTick(bp, at, dur)
		a.biliPollOnline(bp)
		if bp.paused && bp.seeking {
			at = bp.seekTo
			c.AnimationFrame()
		}

		if !clear && !pipActive && !a.dmHidden(modeBili) { // 小窗 flies them meanwhile
			top, height := a.danmakuBand(bp.pl.vp, bounds)
			ui.Box(c.Key("bili-danmaku-band")).Absolute().Top(top).Left(0).Right(0).Height(height).PassThrough().Children(func() {
				a.danmakuLayer(c, a.biliDanmakuLayerKey(bw), !bp.paused, func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
					if overBar || bp.hud.overlayHovered || !wantControls { // a hidden cursor holds none (#889)
						pt = dmPointer{}
					}
					return a.biliFly(bp, w, h, late, pt)
				})
			})
		}
		if bp.pl.vp != nil && !bp.paused {
			c.After(500 * time.Millisecond)
		}

		a.biliStageStatusOverlay(c, bp)
		if bw != nil {
			bw.drawBoostBadge(c)
			bw.drawStageIndicator(c)
		} else {
			a.boostBadge(c)
			a.stageIndicator(c)
		}
		a.drawStageClock(c, full, alpha)
		a.biliSponsorOverlay(c, bp, at, wantControls)
		a.biliResumeHintOverlay(c, bp, wantControls)
		subBottom := onOff(wantControls, float32(78), 28)
		hasNative := bp.activeSubIdx >= 0 && (bp.subLoading || len(bp.subCues) > 0)
		if bw != nil || !a.syncAndDrawAISubtitle(c, "bili", bp.aiSubSource(), at, bp.paused, hasNative, subBottom, bounds.H) {
			a.biliSubtitleOverlay(c, bp, at, wantControls, bounds.H)
		}

		// 网页全屏 draws no top bar: the stage's top edge moves the window,
		// as the title strip over it does when it shows.
		if theater && !full {
			ui.Box(c.Key("bili-theater-drag")).Absolute().Top(0).Left(0).Right(0).Height(theaterDragH).DragWindow()
		}
		overlayHovered := false
		if !clear && (theater || full) {
			overlayHovered = a.biliStageTopOverlay(c, bp, alpha, wantControls)
		}
		bp.hud.overlayHovered = overlayHovered
		if overOverlay && !overlayHovered {
			c.After(controlsHideAfter)
		}

		a.biliControls(c, bp, at, dur, bounds.W, alpha, wantControls, inlineDM)
		if !clear && bp.pl.vp != nil { // 清屏 shows no bars (#330)
			a.miniProgress(c, "bili-mini-progress", bp.currentPos, dur, !bp.paused, alpha, pal.accent)
		}
	})
}

// biliEnsureFrames asks for the seek preview's frames of the part playing,
// once a part: the first time the pointer goes over the progress bar.
func (a *app) biliEnsureFrames(bp *biliPlayer) {
	b := a.bili
	cid := bp.currentCID()
	if b == nil || b.svc == nil || cid <= 0 || bp.framesCID == cid {
		return
	}
	bvid := bp.video.BVID
	if ep, ok := bp.currentPGCEpisode(); ok && ep.BVID != "" {
		bvid = ep.BVID
	}
	bp.framesCID, bp.frames = cid, nil
	svc := b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		fr, err := svc.VideoShot(ctx, bvid, cid)
		cancel()
		a.post(func() {
			if err == nil && a.bili == b && b.ownsPlayer(bp) && bp.framesCID == cid {
				bp.frames = fr
			}
		})
	}()
}

// danmakuBand is the rows of a stage bullet comments fly in: the picture's
// (biliPictureBand), or with 占上方黑边 (#349) from the stage's top edge to
// the picture's foot, so that the bar above the picture takes them first.
func (a *app) danmakuBand(vp videoPlayer, stage ui.Rect) (top, height float32) {
	top, height = biliPictureBand(vp, stage)
	if a.dmOverBars {
		return 0, top + height
	}
	return top, height
}

// biliPictureBand is the rows of a stage the video's picture takes, fitted
// whole: a stage taller than the video, as in 网页全屏, has black bars above
// and below it, which bullet comments stay out of. They keep the stage's
// width, so a portrait video's comments still cross it.
func biliPictureBand(vp videoPlayer, stage ui.Rect) (top, height float32) {
	if vp == nil {
		return 0, stage.H
	}
	vw, vh := vp.Size()
	if vw <= 0 || vh <= 0 || stage.W <= 0 || stage.H <= 0 {
		return 0, stage.H
	}
	h := stage.W * float32(vh) / float32(vw)
	if h >= stage.H {
		return 0, stage.H
	}
	return (stage.H - h) / 2, h
}

func (a *app) biliStageTopOverlay(c *ui.Context, bp *biliPlayer, alpha float32, active bool) bool {
	if alpha <= 0.01 && !active {
		return false
	}
	bw := bp.owner
	theater := a.biliTheater(bw)
	full := a.biliFullScreen(bw)
	padL, padR := float32(16), float32(16)
	if bw == nil {
		padL, padR = a.windowButtonsInset(c, 16)
	}
	row := ui.Row(c.Key("bili-stage-top")).Absolute().Top(0).Left(0).Right(0).Padding(14, padR, 28, padL).Gap(10).
		AlignItems(ui.Center).Opacity(alpha).
		Gradient(ui.RGBA(0, 0, 0, 0.56), ui.RGBA(0, 0, 0, 0), 180)
	if !active {
		row.PassThrough()
	} else if theater && !full {
		row.DragWindow()
	}
	hovered := false
	row.Children(func() {
		if theater {
			back := iconButton(c.Key("bili-theater-back"), iconBack, 18, white, "退出网页全屏")
			if back.Hovered() {
				hovered = true
			}
			if back.Clicked() {
				a.biliSetFullScreen(bw, false)
			}
		}
		ui.Text(c, tl(biliFirstNonEmpty(bp.video.Title, bp.video.BVID))).FontSize(15).FontWeight(700).TextColor(white).SingleLine().Shrink(1).MinWidth(0)
		if ep, ok := bp.currentPGCEpisode(); ok {
			ui.Row(c).Height(24).PaddingX(9).Radius(12).AlignItems(ui.Center).Background(ui.RGBA(255, 255, 255, 0.16)).Children(func() {
				ui.Text(c, tl(pgcEpisodeLabel(ep))).FontSize(12).FontWeight(600).TextColor(white).SingleLine().MaxWidth(240)
			})
		} else if pg, ok := bp.currentPart(); ok && len(bp.detail.Pages) > 1 {
			label := fmt.Sprintf("P%d %s", pg.Index, pg.Part)
			ui.Row(c).Height(24).PaddingX(9).Radius(12).AlignItems(ui.Center).Background(ui.RGBA(255, 255, 255, 0.16)).Children(func() {
				ui.Text(c, tl(label)).FontSize(12).FontWeight(600).TextColor(white).SingleLine().MaxWidth(220)
			})
		}
	})
	return hovered
}

// biliPipTitle is what 小窗's bar names bp by (#297): its title, and the
// episode or part playing where it has more than one.
func biliPipTitle(bp *biliPlayer) string {
	title := biliFirstNonEmpty(bp.video.Title, bp.video.BVID)
	if ep, ok := bp.currentPGCEpisode(); ok {
		return title + " · " + pgcEpisodeLabel(ep)
	}
	if pg, ok := bp.currentPart(); ok && len(bp.detail.Pages) > 1 {
		return fmt.Sprintf("%s · P%d", title, pg.Index)
	}
	return title
}

// biliPipWaiting is 小窗 while its B 站 picture is yet to show, the next part
// loading: the cover, dimmed, and msg over it.
func (a *app) biliPipWaiting(c *ui.Context, cover, msg string) {
	ui.Box(c.Key("bili-pip-wait")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGB(0, 0, 0)).PassThrough().Children(func() {
		if a.bili != nil && a.bili.img != nil && cover != "" {
			if bmp := a.bili.img.get(bili.ResizeImageURL(cover, 960, 540)); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain).Opacity(0.45).PassThrough()
			}
		}
		ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
			ui.Text(c, tl(msg)).FontSize(12.5).TextColor(white).PassThrough()
		})
	})
}

func (a *app) biliStageStatusOverlay(c *ui.Context, bp *biliPlayer) {
	errMsg := bp.errMsg
	if errMsg == "" && bp.pl.vp != nil && bp.pl.vp.Err() != nil && !errors.Is(bp.pl.vp.Err(), io.EOF) {
		errMsg = bp.pl.vp.Err().Error()
	}
	if errMsg == "" && bp.detailErr != "" && bp.pl.vp == nil && !bp.loading {
		errMsg = bp.detailErr
	}
	bp.pl.logShown("bilibili", bp.video.BVID, errMsg)
	if errMsg != "" {
		ui.Column(c.Key("bili-player-err")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Padding(24).Children(func() {
			a.biliErrorBanner(c, "player", errMsg, func() {
				bp.errMsg = ""
				if cid := bp.currentCID(); cid > 0 {
					a.biliLoadStream(bp, cid, bp.resume)
				} else if bp.pgcSeasonID > 0 || bp.pgcWantEPID > 0 {
					a.biliLoadPGCDetail(bp)
				} else {
					a.biliLoadDetail(bp)
				}
			})
		})
		return
	}
	if bp.seekWait.spinning(c, bp.pl.vp != nil && !bp.paused && !bp.finished, bp.currentPos()) {
		seekSpinner(c, "bili-seek-wait")
	}
	if bp.loading || (bp.detailLoading && bp.pl.vp == nil) {
		ui.Column(c.Key("bili-player-loading")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
			ui.Row(c).Padding(10, 16).Radius(10).Background(ui.RGBA(0, 0, 0, 0.62)).PassThrough().Children(func() {
				ui.Text(c, tl(onOff(bp.fastRates && bp.pb.DASH != nil, "正在准备 2 倍以上倍速…", "正在解析 B 站播放流…"))).FontSize(13).TextColor(white).PassThrough()
			})
		})
	}
}

func (a *app) biliControls(c *ui.Context, bp *biliPlayer, at, dur time.Duration, w, alpha float32, active, inlineDM bool) {
	if alpha <= 0.01 && !active {
		return
	}
	bw := bp.owner
	theater := a.biliTheater(bw)
	full := a.biliFullScreen(bw)
	clear := a.biliClear(bw)
	inMain := bw == nil

	hasPrev, hasNext, hasMulti := bp.episodeNav()
	hasChapters := len(bp.chapters) > 0
	winW, _ := a.biliRoomSize(c, bw)
	// A short clock omits both hour fields. Tighten the gaps on narrow
	// stages so listening fits alongside acceleration and external playback.
	gap := onOff(w < 720, float32(2), 4)
	clockW := onOff(dur < time.Hour && at < time.Hour, float32(86), 110)
	base := 20 + 32 + clockW + 32 + 33 + 32 + 32 + 6*gap + 8
	var fit *fitAction
	if inMain {
		fit = a.fitFor(c, bp.pl.vp, w, base, a.drawerPanel(&bp.drawerOpen, a.biliDrawerSideW(winW)))
	}
	// 收起栏 / 展开栏 in 网页全屏 and 全屏 (#296); without a footer below the
	// stage (#547), show 展开侧栏 once the right panel is closed.
	var drawerW float32
	switch {
	case theater:
		drawerW = 61
	case inlineDM && !bp.drawerOpen:
		drawerW = 76
	}
	hasAudio := bp.pb.DASH != nil && bp.pb.DASH.Audio != nil && len(bp.pb.AcceptAudioQualities) > 1
	show, dmInputW := biliBarFit(w-fit.width(), base, [biliBarItems]float32{
		biliBarNav: onOff(hasMulti, float32(70), 0), biliBarAutoNext: onOff(hasMulti, float32(73), 0), biliBarDrawer: drawerW,
		biliBarChapters: onOff(hasChapters, chapterBarNeed(w), 0),
		biliBarDanmaku:  36, biliBarQuality: onOff(bp.audioOnly, float32(0), 82), biliBarAudio: onOff(hasAudio, float32(116), 0),
		biliBarSplit: onOff(inMain, float32(36), 0), biliBarPip: onOff(inMain && !bp.audioOnly, float32(36), 0), biliBarDownload: 36, biliBarStealth: onOff(inMain, float32(36), 0), biliBarExt: 36, biliBarSpeed: 49, biliBarSubtitle: 49, biliBarDanmakuSet: 34,
		biliBarDanmakuInput: onOff(inlineDM, float32(biliDMInputMinW+4), 0),
		biliBarClear:        73,
		biliBarSponsor:      onOff(strings.TrimSpace(a.sponsor.server) != "", float32(49), 0),
		biliBarAccel:        onOff(!bp.audioOnly && bp.pb.DASH != nil, float32(49), 0),
		biliBarRotate:       onOff(inMain && a.canShowRotateButton(), float32(rotationButtonSize+4), 0),
	}, inlineDM)
	if !hasAudio || !show[biliBarAudio] {
		bp.audioOpen = false
	}
	col := ui.Column(c.Key("bili-controls")).Absolute().Left(0).Right(0).Bottom(0).
		Opacity(alpha).Translate(0, (1-alpha)*8).
		Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.65), 180)
	if !active {
		col.PassThrough()
	}
	col.Children(func() {
		if inMain && a.mode == modeBili && bp.currentCID() > 0 && bp.video.BVID != "" && a.digestShortcut(c) {
			bp.subtitleOpen = false
			a.openBiliDigest("video-digest", bp)
		}
		a.biliProgress(c, bp, at, dur)
		ui.Row(c).Height(44).PaddingX(10).Gap(gap).AlignItems(ui.Center).Children(func() {
			icon, label := iconPause, "暂停"
			if bp.paused {
				icon, label = iconPlay, "播放"
			}
			if iconButton(c.Key("bili-toggle"), icon, 16, white, label).Clicked() {
				a.biliTogglePlayFor(bp)
			}
			if hasMulti && show[biliBarNav] {
				prevLabel, nextLabel := "上一集", "下一集"
				if !bp.hasCollection() && bp.hasPlaylist() {
					prevLabel, nextLabel = "上一条", "下一条"
				}
				prev := iconButton(c.Key("bili-prev-p"), iconBack, 15, onOff(hasPrev, white, vid.faint), prevLabel)
				if !hasPrev {
					prev.Disabled(true)
				} else if prev.Clicked() {
					a.biliStepPartFor(bp, -1)
				}
				next := iconButton(c.Key("bili-next-p"), iconNext, 15, onOff(hasNext, white, vid.faint), nextLabel)
				if !hasNext {
					next.Disabled(true)
				} else if next.Clicked() {
					a.biliStepPartFor(bp, 1)
				}
			}

			shown := at
			if bp.dragging {
				shown = time.Duration(float64(dur) * float64(bp.dragAt))
			}
			playerClock(c, biliClock(shown), biliClock(dur)).Margin(0, 6, 0, 4)

			if show[biliBarDanmaku] && chip(c.Key("bili-dm"), "弹", !a.dmHidden(modeBili)).Label(tl(onOff(a.dmHidden(modeBili), "开启弹幕", "关闭弹幕"))).Clicked() {
				a.toggleDanmaku(modeBili)
				a.biliEnsureDanmaku(bp)
			}
			if show[biliBarDanmakuSet] {
				a.danmakuSettingsButton(c, "bili-dm-set", &bp.dmSettingsOpen, func() {
					bp.qualityOpen, bp.speedOpen, bp.volumeOpen, bp.subtitleOpen, bp.chaptersOpen, bp.coinOpen = false, false, false, false, false, false
				})
			}
			if show[biliBarDanmakuInput] {
				a.biliInlineDanmakuInput(c, bp, dmInputW)
			}
			if hasChapters && show[biliBarChapters] {
				a.biliChaptersMenu(c, bp, shown, w)
			}

			ui.Box(c).Grow(1)

			if hasMulti && show[biliBarAutoNext] && toggleChip(c.Key("bili-next"), "连播", a.biliAutoNext).Clicked() {
				a.biliAutoNext = !a.biliAutoNext
			}
			if show[biliBarClear] && toggleChip(c.Key("bili-clear"), "清屏", clear).Clicked() {
				a.biliSetClear(bw, !clear)
				if a.biliClear(bw) {
					bp.chaptersOpen = false
				}
			}
			if show[biliBarSponsor] && strings.TrimSpace(a.sponsor.server) != "" {
				spWas := bp.sponsor.menuOpen
				a.biliSponsorMenu(c, bp)
				if !spWas && bp.sponsor.menuOpen {
					bp.chaptersOpen = false
				}
			}
			if show[biliBarSubtitle] {
				subWas := bp.subtitleOpen
				a.biliSubtitleMenu(c, bp)
				if !subWas && bp.subtitleOpen {
					bp.chaptersOpen = false
				}
			}
			if !bp.audioOnly && show[biliBarAccel] && bp.pb.DASH != nil {
				accWas := bp.accel.menuOpen
				a.biliAccelMenu(c, bp)
				if !accWas && bp.accel.menuOpen {
					bp.chaptersOpen = false
				}
			}
			if bp.currentCID() > 0 && biliListenButton(c, "bili-listen", "听视频", bp.audioOnly, bp.loading) {
				if inMain && a.pipOn {
					a.leavePip()
				}
				bp.qualityOpen, bp.audioOpen, bp.accel.menuOpen = false, false, false
				a.biliLoadStreamMode(bp, bp.currentCID(), bp.currentPos(), !bp.audioOnly)
			}
			if !bp.audioOnly && show[biliBarQuality] {
				a.biliQualityMenu(c, bp)
			}
			if hasAudio && show[biliBarAudio] {
				a.biliAudioMenu(c, bp)
			}
			if show[biliBarSpeed] {
				a.biliSpeedMenu(c, bp)
			}
			a.biliVolumeButton(c, bp)
			if bp.speedOpen || bp.volumeOpen {
				bp.audioOpen = false
			}
			a.fitButton(c, "bili-fit", fit)
			if inMain && !bp.audioOnly && show[biliBarPip] && iconButton(c.Key("bili-pip"), iconPip, 16, onOff(a.pipOn, vid.accent, white), onOff(a.pipOn, "关闭小窗", "小窗")).Clicked() {
				a.setPip(!a.pipOn)
			}
			if show[biliBarDownload] {
				a.biliControlDownloadButton(c, bp)
			}
			if inMain && show[biliBarStealth] && iconButton(c.Key("bili-stealth"), iconEyeOff, 16, onOff(a.stealth.on, vid.accent, white), onOff(a.stealth.on, "关闭隐身模式", "隐身模式")).Clicked() {
				a.toggleStealth()
			}

			if show[biliBarExt] {
				a.extPlayerButton(c, "bili-ext", func() { a.biliHandoffFor(bp) })
			}
			if inMain && show[biliBarSplit] {
				a.splitButton(c)
			}
			if iconButton(c.Key("bili-theater"), onOff(theater && !full, iconUnfill, iconFillWindow), 16, white, onOff(theater && !full, "退出网页全屏", "网页全屏")).Clicked() {
				a.biliToggleTheater(bw)
			}
			if inMain && show[biliBarRotate] {
				a.rotateVideoButton(c)
			}
			if iconButton(c.Key("bili-full"), onOff(full, iconShrink, iconExpand), 16, white, onOff(full, "退出全屏", "全屏")).Clicked() {
				a.biliToggleFullScreen(bw)
			}
			if theater && show[biliBarDrawer] && chip(c.Key("bili-drawer-toggle"), onOff(bp.drawerOpen, "收起栏", "展开栏"), bp.drawerOpen).Label(tl("切换侧栏")).Clicked() {
				bp.drawerOpen = !bp.drawerOpen
			} else if inlineDM && !theater && !bp.drawerOpen && show[biliBarDrawer] && chip(c.Key("bili-open-sidebar"), "展开侧栏", true).Label(tl("展开侧栏")).Clicked() {
				bp.drawerOpen = true
			}
		})
	})
}

// biliInlineDanmakuInput renders a compact dark-translucent danmaku composer
// directly inside the floating bottom control bar when no standalone footer
// sits below the stage (#547).
func (a *app) biliInlineDanmakuInput(c *ui.Context, bp *biliPlayer, width float32) {
	focused := c.Focused(bp.dmInputBox)
	bg := onOff(focused, ui.RGBA(20, 22, 30, 0.72), ui.RGBA(255, 255, 255, 0.14))
	bd := onOff(focused, pal.accent.Alpha(0.75), ui.RGBA(255, 255, 255, 0.16))
	ui.Row(c.Key("bili-bar-dm-input-wrap")).Width(width).Height(30).Radius(8).Clip().
		Background(bg).Border(1, bd).AlignItems(ui.Center).Children(func() {
		in := ui.TextInputBase(c.Key("bili-dm-input"), &bp.dmDraft).Bind(&bp.dmInputBox).Grow(1).Shrink(1).MinWidth(0).
			Padding(0, 8, 0, 10).Placeholder(tl("发一条友好的弹幕吧")).
			PlaceholderColor(ui.RGBA(255, 255, 255, 0.52)).TextColor(white).CaretColor(pal.accent).
			FontSize(12).Label(tl("弹幕输入框"))
		if in.Submitted() {
			a.biliSendDanmaku(bp)
		}
		disabled := bp.dmSending || strings.TrimSpace(bp.dmDraft) == ""
		sendBtn := ui.ButtonBase(c.Key("bili-dm-send")).Height(30).PaddingX(10).Shrink(0).Center().
			FocusRing(false).Disabled(disabled).Label(tl("发送弹幕"))
		if disabled {
			sendBtn.Background(ui.RGBA(255, 255, 255, 0.10))
		} else {
			sendBtn.Background(onOff(sendBtn.Hovered(), pal.accent.Alpha(0.88), pal.accent))
		}
		sendBtn.Children(func() {
			ui.Text(c, tl(onOff(bp.dmSending, "…", "发送"))).FontSize(12).FontWeight(600).
				TextColor(onOff(disabled, ui.RGBA(255, 255, 255, 0.5), white)).SingleLine()
		})
		if sendBtn.Clicked() {
			a.biliSendDanmaku(bp)
		}
	})
}

// The items of the B 站 player's bar that give way when it is too narrow for
// all of them, as hgBarItem: in this order, the first kept longest. Play, the
// time, listen, volume, 网页全屏 and 全屏 always show.
const (
	biliBarDrawer   = iota // the comments and the parts beside, or over, the video
	biliBarNav             // 上一集 and 下一集
	biliBarAutoNext        // 连播 (#949), where there is a next to go on to
	biliBarChapters        // 章节要点 (#513)
	biliBarQuality
	biliBarAudio
	biliBarSplit    // 分屏 (#166)
	biliBarPip      // 小窗 (#297)
	biliBarDownload // 下载 (#349)
	biliBarExt      // 外部播放 (#201)
	biliBarDanmaku
	biliBarAccel // 加速 (#453), for a DASH stream
	biliBarSpeed
	biliBarSubtitle
	biliBarDanmakuSet
	biliBarDanmakuInput // inline danmaku composer when no footer sits below the stage (#547)
	biliBarClear
	biliBarSponsor // 空降 (#278), once a server is set
	biliBarStealth // 隐身模式 (#370)
	biliBarRotate
	biliBarItems
)

const (
	biliDMInputMinW = 120
	biliDMInputMaxW = 240
)

// biliBarFit picks which Bilibili control-bar items fit in w and how wide the
// inline danmaku composer can expand into leftover space. When width is tight
// the input shrinks down to biliDMInputMinW before hiding cleanly so narrower
// trailing items can still fit.
func biliBarFit(w, base float32, widths [biliBarItems]float32, inlineDM bool) (show [biliBarItems]bool, dmW float32) {
	room := w - base
	for i, iw := range widths {
		if i == biliBarDanmakuInput && !inlineDM {
			continue
		}
		if w > 0 && room < iw {
			if i == biliBarDanmakuInput {
				continue
			}
			break
		}
		room -= iw
		show[i] = true
	}
	if show[biliBarDanmakuInput] {
		if w <= 0 {
			dmW = biliDMInputMaxW
		} else {
			dmW = min(float32(biliDMInputMaxW), float32(biliDMInputMinW)+max(0, room))
		}
	}
	return show, dmW
}

func (a *app) biliProgress(c *ui.Context, bp *biliPlayer, at, dur time.Duration) {
	bar := ui.Box(c.Key("bili-progress")).Height(18).Margin(0, 12).Cursor(ui.CursorPointer).Label(tl("进度"))
	w := bar.Bounds().W
	frac := func(x float32) float32 {
		if w <= 0 {
			return 0
		}
		return max(0, min(1, x/w))
	}
	bar.HandleInput(func(ev ui.InputEvent) bool {
		switch {
		case ev.Kind == ui.InputPointerDown && ev.Button == 0 && dur > 0 && bp.pl.vp != nil:
			bp.dragging, bp.dragAt = true, frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerMove && bp.dragging:
			bp.dragAt = frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerUp && bp.dragging:
			bp.dragging = false
			if !ev.Canceled {
				a.biliSeek(bp, time.Duration(float64(dur)*float64(frac(ev.X))))
			}
			return true
		}
		return false
	})

	f := float32(0)
	if dur > 0 {
		f = min(1, float32(at)/float32(dur))
	}
	if bp.dragging {
		f = bp.dragAt
	}
	px, _, over := bar.PointerPosition()
	hot := over || bp.dragging
	pointer := frac(px)
	if bp.dragging {
		pointer = bp.dragAt
	}
	accent := pal.accent
	marks := a.biliSponsorMarks(bp, dur)
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		f := f
		if bp.pl.vp != nil && !bp.dragging && dur > 0 {
			f = min(1, float32(bp.at())/float32(dur))
			if !bp.paused {
				p.AnimationFrameRate(progressFPS)
			}
		}
		h := float32(3)
		if hot {
			h = 5
		}
		y := r.Y + r.H/2 - h/2
		p.Fill(ui.Rect{X: r.X - 1, Y: y - 1, W: r.W + 2, H: h + 2}, ui.RGBA(0, 0, 0, 0.25), h/2+1)
		p.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: h}, ui.RGBA(255, 255, 255, 0.3), h/2)
		if hot && !bp.dragging && pointer > f {
			p.Fill(ui.Rect{X: r.X, Y: y, W: r.W * pointer, H: h}, ui.RGBA(255, 255, 255, 0.5), h/2)
		}
		p.Fill(ui.Rect{X: r.X, Y: y, W: r.W * f, H: h}, accent, h/2)
		drawSponsorMarks(p, r, y, h, marks)
		if dur > 0 && len(bp.chapters) > 0 {
			for _, ch := range bp.chapters {
				if ch.From <= 0 || ch.From >= dur {
					continue
				}
				cf := float32(ch.From) / float32(dur)
				p.Fill(ui.Rect{X: r.X + r.W*cf - 1, Y: y - 1, W: 2, H: h + 2}, ui.RGBA(255, 255, 255, 0.85), 1)
			}
		}
		if hot {
			const k = 13
			p.Fill(ui.Rect{X: r.X + r.W*f - k/2, Y: y + h/2 - k/2, W: k, H: k}, white, k/2)
		}
	})
	if hot && dur > 0 && w > 0 {
		a.biliEnsureFrames(bp)
		bar.Children(func() {
			hoverAt := time.Duration(float64(dur) * float64(pointer))
			tipText := biliClock(hoverAt)
			if ch, ok := bili.ActiveChapter(bp.chapters, hoverAt); ok && ch.Title != "" {
				tipText = tipText + " · " + ch.Title
			}
			if name := sponsorMarkAt(marks, pointer, w); name != "" {
				tipText = tipText + " · " + tl(name)
			}
			var fr *media.Frames
			if bp.framesCID == bp.currentCID() && (bp.owner != nil || !a.pipOn) {
				fr = bp.frames
			}
			seekTip(c, a.bili.img, fr, w, pointer, hoverAt, tipText)
		})
	}
}

// biliFly is the bullet comments flying over bp's picture, w×h, for a
// frame late as danmakuLayer gives it.
func (a *app) biliFly(bp *biliPlayer, w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
	rate := a.biliRateFor(bp)
	if rate <= 0 {
		rate = 1
	}
	if bp.seeking && bp.isSeeking() {
		flying, _ := flyDanmakuAreaForRate(a, &bp.dm, bp.danmaku, func(d bili.Danmaku) dy.Danmaku {
			return dy.Danmaku{At: d.At, Text: d.Text}
		}, bp.seekTo, w, h, rate, dmPointer{})
		return flying, seekPollEvery
	}
	t := bp.at() - time.Duration(float64(late)*rate)
	flying, next := flyDanmakuAreaForRate(a, &bp.dm, bp.danmaku, func(d bili.Danmaku) dy.Danmaku {
		return dy.Danmaku{At: d.At, Text: d.Text}
	}, t, w, h, rate, pt)
	if next > 0 {
		next = time.Duration(float64(next) / rate)
	}
	return flying, next
}

// biliEnsureDanmaku loads bp's bullet comments once they are on and not
// loaded yet.
func (a *app) biliEnsureDanmaku(bp *biliPlayer) {
	if !a.dmHidden(modeBili) && !bp.dmLoaded && !bp.dmLoading {
		a.biliLoadDanmaku(bp, bp.currentCID(), bp.duration())
	}
}

// qualityLabel is the definition bp plays in, as its bar's chip says it.
func (bp *biliPlayer) qualityLabel() string {
	return biliFirstNonEmpty(bp.pb.QualityLabel, "720P")
}

// qualityOptions is what bp's definition menu offers.
func (bp *biliPlayer) qualityOptions() []bili.QualityOption {
	if len(bp.pb.AcceptQualities) == 0 {
		return []bili.QualityOption{{QN: 64, Label: "高清 720P"}, {QN: 16, Label: "流畅 360P"}}
	}
	return bp.pb.AcceptQualities
}

// biliQualityText is opt as the menu lists it, marked where it asks for a
// login or 大会员.
func biliQualityText(opt bili.QualityOption) string {
	disp := opt.Label
	if opt.NeedVIP && !strings.Contains(disp, "大会员") {
		disp += " · 大会员"
	} else if opt.NeedLogin && !strings.Contains(disp, "登录") {
		disp += " · 登录"
	}
	return disp
}

// biliPickQuality plays the video in opt, or says what it asks for first.
func (a *app) biliPickQuality(opt bili.QualityOption) {
	var bp *biliPlayer
	if a.bili != nil {
		bp = a.bili.player
	}
	a.biliPickQualityFor(bp, opt)
}

func (a *app) biliPickQualityFor(bp *biliPlayer, opt bili.QualityOption) {
	if opt.NeedLogin && (a.bili == nil || !a.bili.signedIn) {
		a.biliNotify(bp, "扫码登录后解锁 1080P 高清画质")
		a.biliFocusMainForBrowse()
		a.biliOpenLogin()
		return
	}
	hasVIP := a.bili != nil && (a.bili.account.IsVIP() || (bp != nil && bp.pb.VIPProviderName != ""))
	if opt.NeedVIP && !hasVIP {
		a.biliNotify(bp, "该清晰度需 B 站大会员账号")
		return
	}
	a.biliSetQualityFor(bp, opt.QN, opt.Label)
}

func (a *app) biliQualityMenu(c *ui.Context, bp *biliPlayer) {
	label := bp.qualityLabel()
	btn := chip(c.Key("bili-quality"), label, bp.pb.Quality > 0)
	btn.Label(tl("清晰度：" + label))
	if btn.Clicked() {
		bp.qualityOpen = !bp.qualityOpen
		if bp.qualityOpen {
			bp.speedOpen, bp.volumeOpen, bp.dmSettingsOpen, bp.subtitleOpen, bp.chaptersOpen, bp.coinOpen = false, false, false, false, false, false
		}
	}
	menuW := float32(154)
	if bp.pb.VIPProviderName != "" {
		menuW = 248
	}
	barMenu(c, "bili-quality-menu", btn, &bp.qualityOpen, menuW, func() {
		if bp.pb.VIPProviderName != "" {
			ui.Column(c.Key("bili-quality-vip-hint")).FillWidth().Padding(6, 10, 8, 10).Gap(6).Children(func() {
				ui.Text(c, tl("正在使用大会员账号 "+bp.pb.VIPProviderName+" 的清晰度")).
					FontSize(11.5).FontWeight(600).TextColor(pal.accent).MaxLines(2)
				ui.Box(c).Height(1).Background(pal.hairline)
			})
		}
		for _, opt := range bp.qualityOptions() {
			if choice(c, biliQualityText(opt), opt.QN == bp.pb.Quality).Clicked() {
				bp.qualityOpen = false
				a.biliPickQualityFor(bp, opt)
			}
		}
	})
}

func (a *app) biliAudioMenu(c *ui.Context, bp *biliPlayer) {
	if bp.qualityOpen || bp.dmSettingsOpen || bp.subtitleOpen || bp.chaptersOpen || bp.coinOpen || bp.favOpen || bp.sponsor.menuOpen || bp.accel.menuOpen {
		bp.audioOpen = false
	}
	btn := chip(c.Key("bili-audio"), bp.pb.AudioQualityLabel, true)
	btn.Label(tl("音质：" + bp.pb.AudioQualityLabel))
	if btn.Clicked() {
		bp.audioOpen = !bp.audioOpen
		if bp.audioOpen {
			bp.qualityOpen, bp.speedOpen, bp.volumeOpen, bp.dmSettingsOpen = false, false, false, false
			bp.subtitleOpen, bp.chaptersOpen, bp.coinOpen, bp.favOpen = false, false, false, false
			bp.sponsor.menuOpen, bp.accel.menuOpen = false, false
		}
	}
	barMenu(c, "bili-audio-menu", btn, &bp.audioOpen, 154, func() {
		for _, opt := range bp.pb.AcceptAudioQualities {
			if choice(c, opt.Label, opt.QN == bp.pb.AudioQuality).Clicked() {
				bp.audioOpen = false
				bp.wantAudioQN = opt.QN
				if opt.QN != bp.pb.AudioQuality {
					pos := bp.currentPos()
					bp.releasePlayer()
					a.biliLoadStream(bp, bp.currentCID(), pos)
				}
			}
		}
	})
}

func (a *app) biliSpeedMenu(c *ui.Context, bp *biliPlayer) {
	curSpeed := a.biliSpeedFor(bp)
	label := "倍速"
	if curSpeed != 1 {
		label = strconv.FormatFloat(curSpeed, 'f', -1, 64) + "x"
	}
	btn := chip(c.Key("bili-speed"), label, curSpeed != 1)
	btn.Label(tl("倍速：" + label))
	if btn.Clicked() {
		bp.speedOpen = !bp.speedOpen
		if bp.speedOpen {
			bp.qualityOpen, bp.volumeOpen, bp.dmSettingsOpen, bp.subtitleOpen, bp.chaptersOpen, bp.coinOpen = false, false, false, false, false, false
		}
	}
	barMenu(c, "bili-speed-menu", btn, &bp.speedOpen, 84, func() {
		for _, sp := range speeds {
			name := strconv.FormatFloat(sp, 'f', -1, 64) + "x"
			if choice(c, name, sp == curSpeed).Clicked() {
				bp.speedOpen = false
				a.biliSetSpeedFor(bp, sp)
			}
		}
	})
}

func (a *app) biliVolumeButton(c *ui.Context, bp *biliPlayer) {
	vol, muted := a.biliVolumeFor(bp)
	icon := iconVolume
	if muted || vol == 0 {
		icon = iconMuted
	}
	nudge := a.nudgeVolume
	if bp.owner != nil {
		nudge = bp.owner.nudgeVolume
	}
	btn := iconButton(c.Key("bili-volume"), icon, 17, white, "音量").HandleInput(a.volumeWheel(nudge))
	if btn.Clicked() {
		bp.volumeOpen = !bp.volumeOpen
		if bp.volumeOpen {
			bp.qualityOpen, bp.speedOpen, bp.dmSettingsOpen, bp.subtitleOpen, bp.chaptersOpen, bp.coinOpen = false, false, false, false, false, false
		}
	}
	a.volumeMenu(c, "bili-volume-menu", btn, &bp.volumeOpen, nudge, func() {
		if v, ok := a.volumeControl(c, "bili-volume", "音量大小", onOff(muted, 0, vol), new(bool)); ok {
			a.biliSetVolumeFor(bp, v, false)
		}
		m := iconButton(c.Key("bili-mute"), onOff(muted, iconMuted, iconVolume), 15, vid.text, onOff(muted, "取消静音", "静音")).AlignSelf(ui.Center)
		if m.Clicked() {
			nextVol := vol
			if nextVol == 0 {
				nextVol = 0.5
			}
			a.biliSetVolumeFor(bp, nextVol, !muted)
		}
	}, nil)
}

// --- Right Sidebar (Classic UP/Bangumi Card or Immersive Integrated Meta + Tabs) ---

func (a *app) biliClassicDrawerHead(c *ui.Context, b *biliApp, bp *biliPlayer) {
	ui.Row(c.Key("bili-drawer-head")).Padding(12, 12, 12, 16).Gap(10).AlignItems(ui.Center).Children(func() {
		if bp.pgc != nil {
			if bp.pgc.Cover != "" {
				ui.Box(c).Size(44, 58).Radius(6).Clip().Background(pal.well).Children(func() {
					if bmp := b.img.getSized(bili.ResizeImageURL(bp.pgc.Cover, 160, 220), thumbEdge); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
					}
				})
			}
			ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(biliFirstNonEmpty(bp.pgc.Title, bp.video.Title))).FontSize(14).FontWeight(700).TextColor(pal.strong).SingleLine()
				meta := biliFirstNonEmpty(bp.pgc.IndexShow, bp.pgc.Areas)
				if bp.pgc.Score != "" {
					meta = fmt.Sprintf("★ %s · %s", bp.pgc.Score, meta)
				}
				if meta != "" {
					ui.Text(c, tl(meta)).FontSize(12).TextColor(pal.muted).SingleLine()
				}
			})
			a.biliPGCFollowButton(c, bp)
			if iconButton(c.Key("bili-drawer-close"), iconClose, 14, pal.muted, "收起侧栏").Clicked() {
				bp.drawerOpen = false
			}
			return
		}
		upBtn := ui.ButtonBase(c.Key("bili-open-up-space")).Row().Grow(1).Shrink(1).MinWidth(0).Gap(10).
			AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(biliFirstNonEmpty(bp.video.Owner.Name, "UP主")))
		upBtn.Children(func() {
			a.biliAvatar(c, b, bp.video.Owner.Avatar, bp.video.Owner.Name, 34)
			ui.Column(c).Gap(2).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(biliFirstNonEmpty(bp.video.Owner.Name, "UP主"))).FontSize(14).FontWeight(600).
					TextColor(onOff(upBtn.Hovered(), pal.accent, pal.strong)).SingleLine()
				if bp.ownerFans > 0 {
					ui.Text(c, tl("粉丝 "+biliCount(bp.ownerFans))).FontSize(12).TextColor(pal.muted).SingleLine()
				}
			})
		})
		if upBtn.Clicked() && bp.video.Owner.MID > 0 {
			a.biliOpenSpace(bp.video.Owner.MID, bp.video.Owner.Name, bp.video.Owner.Avatar)
		}
		a.biliFollowButton(c, bp)
		if iconButton(c.Key("bili-drawer-close"), iconClose, 14, pal.muted, "收起侧栏").Clicked() {
			bp.drawerOpen = false
		}
	})
}

// biliDetailDrawerBody is 详情, the side panel's first tab wherever the info
// under the video is not on screen (#295, #775): the whole title, how the
// video has done, its UP unless the panel's head shows them, the actions,
// the whole synopsis and the tags, one page scrolling as a whole, so that
// the comments beside it keep the panel's full height.
func (a *app) biliDetailDrawerBody(c *ui.Context, b *biliApp, bp *biliPlayer, ownerInHead bool) {
	ui.Scroll(c.Key("bili-detail:"+bp.video.BVID)).Grow(1).MinHeight(0).FillWidth().
		AlignItems(ui.Stretch).Padding(12, 14, 16, 14).Gap(12).TrackScroll(&bp.footScroll).Children(func() {
		ui.Column(c.Key("bili-imm-title-block")).Gap(6).AlignItems(ui.Stretch).Children(func() {
			title := biliFirstNonEmpty(bp.video.Title, bp.video.BVID)
			if bp.pgc != nil && bp.pgc.Title != "" {
				title = bp.pgc.Title
			}
			ui.Text(c, tl(title)).FontSize(15.5).FontWeight(700).LineHeight(1.38).TextColor(pal.strong).Selectable()

			ui.Row(c).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				if bp.pgc != nil {
					if ep, ok := bp.currentPGCEpisode(); ok {
						ui.Row(c).Height(19).PaddingX(7).Radius(4).AlignItems(ui.Center).Background(pal.accent.Alpha(0.14)).Children(func() {
							ui.Text(c, tl(pgcEpisodeLabel(ep))).FontSize(11).FontWeight(600).TextColor(pal.accent).SingleLine().MaxWidth(180)
						})
					}
					if bp.pgc.Score != "" {
						ui.Text(c, tl("★ "+bp.pgc.Score+"分")).FontSize(11.5).FontWeight(600).TextColor(ui.Hex("#ff9f43")).SingleLine()
					}
					if bp.pgc.IndexShow != "" {
						ui.Text(c, tl(bp.pgc.IndexShow)).FontSize(11.5).TextColor(pal.faint).SingleLine()
					}
					biliOnlineText(c, bp, 11.5)
					if len(bp.danmaku) > 0 {
						ui.Text(c, tl(fmt.Sprintf("弹幕 %d", len(bp.danmaku)))).FontSize(11.5).TextColor(pal.faint).SingleLine()
					}
				} else {
					if bp.video.Stat.View > 0 {
						ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, iconPlay).Size(10, 10).TextColor(pal.faint)
							ui.Text(c, tl(biliCount(bp.video.Stat.View))).FontSize(11.5).TextColor(pal.faint).SingleLine()
						})
					}
					biliOnlineText(c, bp, 11.5)
					if bp.video.Stat.Danmaku > 0 || len(bp.danmaku) > 0 {
						dmN := bp.video.Stat.Danmaku
						if dmN == 0 {
							dmN = int64(len(bp.danmaku))
						}
						ui.Text(c, tl("弹幕 "+biliCount(dmN))).FontSize(11.5).TextColor(pal.faint).SingleLine()
					}
					if !bp.video.PubDate.IsZero() {
						ui.Text(c, tl(bp.video.PubDate.Format("2006-01-02 15:04"))).FontSize(11.5).TextColor(pal.faint).SingleLine()
					}
					if pg, ok := bp.currentPart(); ok && len(bp.detail.Pages) > 1 {
						ui.Row(c).Height(19).PaddingX(7).Radius(4).AlignItems(ui.Center).Background(pal.pillBg).Children(func() {
							ui.Text(c, fmt.Sprintf("P%d %s", pg.Index, pg.Part)).FontSize(11).FontWeight(500).TextColor(pal.muted).SingleLine().MaxWidth(160)
						})
					}
				}
			})
		})

		switch {
		case ownerInHead:
		case bp.pgc != nil:
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if bp.pgc.Cover != "" {
					ui.Box(c).Size(36, 48).Shrink(0).Radius(6).Clip().Background(pal.well).Children(func() {
						if bmp := b.img.getSized(bili.ResizeImageURL(bp.pgc.Cover, 160, 220), thumbEdge); bmp != nil {
							ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
						}
					})
				}
				if meta := biliFirstNonEmpty(bp.pgc.Areas, bp.pgc.IndexShow); meta != "" {
					ui.Text(c, tl(meta)).FontSize(12).TextColor(pal.muted).MaxLines(2).Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Spacer(c)
				}
				a.biliPGCFollowButton(c, bp)
			})
		default:
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				upBtn := ui.ButtonBase(c.Key("bili-open-up-space")).Row().Grow(1).Shrink(1).MinWidth(0).Gap(10).
					AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(biliFirstNonEmpty(bp.video.Owner.Name, "UP主")))
				upBtn.Children(func() {
					a.biliAvatar(c, b, bp.video.Owner.Avatar, bp.video.Owner.Name, 34)
					ui.Column(c).Gap(2).Shrink(1).MinWidth(0).Children(func() {
						ui.Text(c, tl(biliFirstNonEmpty(bp.video.Owner.Name, "UP主"))).FontSize(13.5).FontWeight(600).
							TextColor(onOff(upBtn.Hovered(), pal.accent, pal.strong)).SingleLine()
						if bp.ownerFans > 0 {
							ui.Text(c, tl("粉丝 "+biliCount(bp.ownerFans))).FontSize(11.5).TextColor(pal.muted).SingleLine()
						}
					})
				})
				if upBtn.Clicked() && bp.video.Owner.MID > 0 {
					a.biliOpenSpace(bp.video.Owner.MID, bp.video.Owner.Name, bp.video.Owner.Avatar)
				}
				a.biliFollowButton(c, bp)
			})
		}

		a.biliWatchActionBar(c, bp, true)

		if desc := strings.TrimSpace(bp.video.Desc); desc != "" {
			watchDesc(c, "bili-desc", &bp.descOpen, &bp.footScroll, func(lines int) ui.Element { return a.descRuns(c, desc, lines) }, nil)
		}

		a.biliTagPills(c, bp, true)
	})
}

// biliDrawer is the side panel: classic, who made it over the episodes,
// comments, related videos and bullet comments; immersive, those tabs after
// 详情 on one line with its close button, the title in the top bar (#295).
// 网页全屏 and full screen hide the info under the video, so the classic
// panel there has 详情 too (#775).
func (a *app) biliDrawer(c *ui.Context, b *biliApp, bp *biliPlayer, sideW float32, immersive bool) {
	detail := immersive || a.biliTheater(bp.owner)
	bp.drawerW = sideW
	// Detail and comments can arrive in either order. Only a confirmed empty feed defaults to episodes.
	if f := bp.comments; bp.autoTab && bp.detailLoaded && f != nil && (f.loaded || f.err != "") {
		bp.autoTab = false
		empty := f.loaded && !f.guestLimited && !f.hasMore && f.total == 0 && len(f.items) == 0
		if empty && bp.video.Stat.Reply == 0 && bp.drawerTab == biliDrawerTabComments && bp.hasCollection() {
			bp.drawerTab = biliDrawerTabParts
		}
	}
	if !detail && bp.drawerTab == biliDrawerTabDetail {
		bp.drawerTab = biliDrawerTabComments
	}
	var drawerTop float32
	if immersive && a.biliImmersiveStage(bp.owner) {
		drawerTop = topBarHeight + 4
		if !a.splitHorizontal() {
			if tb := c.TitleBar(); tb.Right > 0 {
				drawerTop = max(drawerTop, max(tb.Bottom, tb.Height, 36)+4)
			}
		}
		ui.Box(c.Key("bili-drawer-caption")).Absolute().Top(0).Right(0).Width(sideW + 28).Height(drawerTop).DragWindow()
	}
	drawer := a.panelWidth(ui.Column(c.Key("bili-drawer")).MinHeight(0).Radius(12).Clip(), sideW)
	if drawerTop > 0 {
		drawer.MarginTop(drawerTop)
	}
	drawer.Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		if !a.commentsBelow {
			sideResizer(c, "bili-drawer-resizer", "侧栏宽度分隔条", &a.biliDrawerW, &a.biliDrawerDrag, sideW, false)
		}
		if !immersive {
			a.biliClassicDrawerHead(c, b, bp)
			ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
		}
		ui.Column(c.Key("bili-drawer-main")).Grow(1).MinHeight(0).Children(func() {
			type tabSpec struct {
				idx   int
				key   string
				label string
			}
			var tabs []tabSpec
			if detail {
				tabs = append(tabs, tabSpec{idx: biliDrawerTabDetail, key: "detail", label: "详情"})
			}
			if bp.hasPlaylist() {
				tabs = append(tabs, tabSpec{idx: biliDrawerTabPlaylist, key: "playlist", label: "播放列表"})
			} else if bp.drawerTab == biliDrawerTabPlaylist {
				bp.drawerTab = biliDrawerTabComments
			}
			if bp.hasCollection() {
				partsLbl := "选集"
				if bp.pgc != nil && len(bp.pgc.Episodes) > 0 {
					partsLbl = fmt.Sprintf("选集 %d", len(bp.pgc.Episodes))
				} else if len(bp.detail.Pages) > 1 {
					partsLbl = fmt.Sprintf("选集 %d", len(bp.detail.Pages))
				}
				tabs = append(tabs, tabSpec{idx: biliDrawerTabParts, key: "parts", label: partsLbl})
			} else if bp.drawerTab == biliDrawerTabParts {
				bp.drawerTab = biliDrawerTabComments
			}
			cmLabel := "评论"
			if bp.comments != nil && bp.comments.total > 0 {
				cmLabel = "评论 " + biliCount(bp.comments.total)
			}
			tabs = append(tabs, tabSpec{idx: biliDrawerTabComments, key: "comments", label: cmLabel})
			if bp.pgc == nil || strings.HasPrefix(bp.video.BVID, "BV") {
				// 推荐 beside 详情: five tabs (and immersive's close button) on one line of the panel
				tabs = append(tabs, tabSpec{idx: biliDrawerTabRelated, key: "related", label: onOff(detail, "推荐", "相关推荐")})
			} else if bp.drawerTab == biliDrawerTabRelated {
				bp.drawerTab = biliDrawerTabParts
			}
			tabs = append(tabs, tabSpec{idx: biliDrawerTabDanmaku, key: "danmaku", label: "弹幕"})
			if a.subPanel.sidebar {
				tabs = append(tabs, tabSpec{idx: subPanelTab, key: "subs", label: "字幕"})
			} else if bp.drawerTab == subPanelTab {
				bp.drawerTab = biliDrawerTabComments
			}

			pick := func(idx int) {
				bp.autoTab = false
				bp.drawerTab = idx
				switch idx {
				case biliDrawerTabComments:
					if bp.comments != nil && !bp.comments.loaded && !bp.comments.loading {
						a.biliLoadComments(bp.comments, false)
					}
				case biliDrawerTabRelated:
					if !bp.relatedLoaded && !bp.relatedLoading {
						a.biliLoadRelated(bp)
					}
				case biliDrawerTabDanmaku:
					if !bp.dmLoaded && !bp.dmLoading {
						a.biliLoadDanmaku(bp, bp.currentCID(), bp.duration())
					}
				}
			}
			ids := make([]int, len(tabs))
			for i, tb := range tabs {
				ids[i] = tb.idx
			}
			panelTabKeys(a, c, ids, bp.drawerTab, pick)
			ui.Row(c.Key("bili-drawer-tabs")).Height(42).PaddingX(onOff[float32](immersive, 12, 14)).Gap(onOff[float32](immersive || a.subPanel.sidebar, 12, 18)).AlignItems(ui.Center).Children(func() {
				for _, tb := range tabs {
					if a.biliUnderlineTab(c, "bili-dtab:"+tb.key, tb.label, bp.drawerTab == tb.idx) {
						pick(tb.idx)
					}
				}
				if immersive {
					ui.Spacer(c)
					if iconButton(c.Key("bili-drawer-close"), iconClose, 14, pal.muted, "收起侧栏").Clicked() {
						bp.drawerOpen = false
					}
				}
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.hairline)

			switch bp.drawerTab {
			case biliDrawerTabDetail:
				a.biliDetailDrawerBody(c, b, bp, !immersive)
			case biliDrawerTabPlaylist:
				a.biliPlaylistDrawerBody(c, b, bp)
			case biliDrawerTabParts:
				a.biliPartsDrawerBody(c, b, bp)
			case biliDrawerTabRelated:
				a.biliRelatedDrawerBody(c, b, bp)
			case biliDrawerTabDanmaku:
				a.biliDanmakuDrawerBody(c, bp)
			case subPanelTab:
				a.subtitlePanel(c, "bili-subs")
			default:
				a.biliCommentsDrawerBody(c, b, bp.commentPanel())
			}
		})
	})
}

// biliEpisodeRow is one row of 选集, read as 相关推荐's are: the cover with
// its length on it where the episode has one, else the length under the
// title; the one playing tinted, its title in the accent.
func (a *app) biliEpisodeRow(c *ui.Context, b *biliApp, bp *biliPlayer, key, title, cover string, dur time.Duration, active bool) bool {
	return a.biliSideRow(c, b, bp, key, title, cover, dur, active, func() {
		switch {
		case active:
			ui.Text(c, tl("正在播放")).FontSize(12).TextColor(pal.accent).SingleLine()
		case cover == "" && dur > 0:
			ui.Text(c, tl(biliClock(dur))).FontSize(12).TextColor(pal.faint).SingleLine()
		}
	}) && !active
}

// biliSideRow is a video in the side panel, 选集's or 相关推荐's (sideRow).
func (a *app) biliSideRow(c *ui.Context, b *biliApp, bp *biliPlayer, key, title, cover string, dur time.Duration, active bool, sub func()) bool {
	var bmp *ui.Bitmap
	if cover != "" && b != nil && b.img != nil {
		bmp = b.img.getSized(bili.ResizeImageURL(cover, 384, 216), thumbEdge)
	}
	length := ""
	if dur > 0 {
		length = biliClock(dur)
	}
	row := sideRow(c, key, title, cover != "", bmp, length, bp.drawerW, active, sub)
	if b != nil {
		a.coverMenu(row, b.img, cover, platformBili, title, "")
	}
	return row.Clicked()
}

func (a *app) biliPartsDrawerBody(c *ui.Context, b *biliApp, bp *biliPlayer) {
	if bp.pgc != nil && len(bp.pgc.Episodes) > 0 {
		eps := bp.pgc.Episodes
		if !bp.epGridInit {
			bp.epGridMode = len(eps) > 12
			bp.epGridInit = true
		}
		ui.Row(c.Key("bili-pgc-parts-head")).Padding(10, 14, 6, 14).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl(fmt.Sprintf("正片选集（%d/%d）", bp.pgcEpIdx+1, len(eps)))).FontSize(12).FontWeight(600).TextColor(pal.faint).Grow(1).SingleLine().MinWidth(0)
			a.biliDrawerDownloadPills(c, bp, biliDLSourcePGC)
			if bp.pgcEpIdx > 0 {
				loc := ui.ButtonBase(c.Key("bili-pgc-locate")).Height(22).PaddingX(7).Radius(5).Center().FocusRing(false).Label(tl("定位当前集"))
				loc.Background(onOff(loc.Hovered(), pal.pillHoverBg, pal.pillBg)).Children(func() {
					ui.Text(c, tl("定位")).FontSize(11).TextColor(pal.muted).SingleLine()
				})
				if loc.Clicked() {
					row := bp.pgcEpIdx
					if bp.epGridMode {
						row = bp.pgcEpIdx / 5
					}
					bp.partsList.ScrollTo(row, ui.Center)
				}
			}
			// Classic bilibili.com Grid / List switcher
			modeBtn := ui.ButtonBase(c.Key("bili-pgc-mode")).Height(22).PaddingX(8).Radius(5).Center().FocusRing(false).Label(tl("切换视图"))
			modeBtn.Background(onOff(modeBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).Children(func() {
				ui.Text(c, tl(onOff(bp.epGridMode, "列表", "网格"))).FontSize(11).FontWeight(500).TextColor(pal.muted).SingleLine()
			})
			if modeBtn.Clicked() {
				bp.epGridMode = !bp.epGridMode
				bp.partsList = ui.ListState{}
			}
		})

		if bp.epGridMode {
			const cols = 5
			nRows := (len(eps) + cols - 1) / cols
			bp.partsList.KeepOffset = true
			bp.partsList.Key = func(row int) any { return row }
			a.scrollables.addList(&bp.partsList)
			ui.List(c.Key(fmt.Sprintf("bili-pgc-ep-grid:%d", bp.pgc.SeasonID)), &bp.partsList, nRows, func(row int) {
				start := row * cols
				ui.Row(c).Padding(4, 14).Gap(8).AlignItems(ui.Center).Children(func() {
					for j := range cols {
						idx := start + j
						if idx >= len(eps) {
							ui.Box(c).Grow(1).Basis(0).MinWidth(0)
							continue
						}
						ep := eps[idx]
						active := idx == bp.pgcEpIdx
						shortNum := strings.TrimSpace(ep.Title)
						if shortNum == "" {
							shortNum = fmt.Sprint(idx + 1)
						}
						cell := ui.ButtonBase(c.Key(fmt.Sprintf("bpgcg:%d:%d", idx, ep.EPID))).Height(42).Radius(6).Clip().
							Grow(1).Basis(0).MinWidth(0).Center().FocusRing(false).Label(tl(pgcEpisodeLabel(ep)))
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
							if ep.Badge != "" {
								num.Padding(6, 0, 0, 0)
							}
							if ep.Badge != "" {
								ui.Box(c).Absolute().Top(0).Right(0).Padding(1, 3).Radius(0, 6, 0, 4).
									Background(onOff(active, ui.RGBA(0, 0, 0, 0.28), pal.accent)).Children(func() {
									ui.Text(c, tl(ep.Badge)).FontSize(8).FontWeight(700).TextColor(white).SingleLine()
								})
							}
						})
						if cell.Clicked() && !active {
							a.biliPlayPGCEpisodeFor(bp, idx, 0)
						}
					}
				})
			}).Grow(1).Padding(2, 0, 12, 0)
			return
		}

		bp.partsList.KeepOffset = true
		bp.partsList.Key = func(row int) any { return eps[row].EPID }
		a.scrollables.addList(&bp.partsList)
		ui.List(c.Key(fmt.Sprintf("bili-pgc-ep-list:%d", bp.pgc.SeasonID)), &bp.partsList, len(eps), func(row int) {
			ep := eps[row]
			active := row == bp.pgcEpIdx
			title := pgcEpisodeLabel(ep)
			if ep.Badge != "" {
				title = ep.Badge + " · " + title
			}
			if a.biliEpisodeRow(c, b, bp, fmt.Sprintf("bpgcep:%d:%d", row, ep.EPID), title, ep.Cover, ep.Duration, active) {
				a.biliPlayPGCEpisodeFor(bp, row, 0)
			}
		}).Grow(1).Padding(2, 8, 12, 8)
		return
	}

	// Build unified virtualized rows for multi-P pages and/or UGC season episodes.
	type partRow struct {
		isHeader  bool
		header    string
		dlSource  biliDownloadSourceKind
		pageIdx   int
		seasonIdx int
		seasonEp  *bili.SeasonEpisode
	}
	var rows []partRow
	if len(bp.detail.Pages) > 1 {
		rows = append(rows, partRow{isHeader: true, header: fmt.Sprintf("视频选集（%d/%d）", bp.partIdx+1, len(bp.detail.Pages)), dlSource: biliDLSourcePages})
		for i := range bp.detail.Pages {
			rows = append(rows, partRow{pageIdx: i})
		}
	}
	if sn := bp.detail.Season; sn != nil && len(sn.Episodes) > 1 {
		rows = append(rows, partRow{isHeader: true, header: "合集 · " + biliFirstNonEmpty(sn.Title, "视频合集"), dlSource: biliDLSourceSeason})
		for i := range sn.Episodes {
			ep := sn.Episodes[i]
			rows = append(rows, partRow{pageIdx: -1, seasonIdx: i, seasonEp: &ep})
		}
	}
	if len(rows) == 0 {
		return
	}
	activeSeasonIdx := bp.seasonEpIndex()
	bp.partsList.KeepOffset = true
	bp.partsList.Key = func(row int) any {
		r := rows[row]
		if r.isHeader {
			return "hdr:" + r.header
		}
		if r.seasonEp != nil {
			return fmt.Sprintf("sn:%d:%s:%d", r.seasonIdx, r.seasonEp.BVID, r.seasonEp.CID)
		}
		return fmt.Sprintf("pg:%d", bp.detail.Pages[r.pageIdx].CID)
	}
	a.scrollables.addList(&bp.partsList)
	ui.List(c.Key("bili-parts-list:"+bp.video.BVID), &bp.partsList, len(rows), func(row int) {
		r := rows[row]
		if r.isHeader {
			ui.Row(c).Padding(8, 10, 4, 12).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(r.header)).FontSize(12).FontWeight(600).TextColor(pal.faint).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				a.biliDrawerDownloadPills(c, bp, r.dlSource)
			})
			return
		}
		if r.seasonEp != nil {
			ep := *r.seasonEp
			active := r.seasonIdx == activeSeasonIdx
			if a.biliEpisodeRow(c, b, bp, fmt.Sprintf("bseason:%d:%s", row, ep.BVID), biliFirstNonEmpty(ep.Title, ep.BVID), ep.Cover, ep.Duration, active) {
				a.biliPlaySeasonEpisodeFor(bp, ep)
			}
			return
		}
		pg := bp.detail.Pages[r.pageIdx]
		active := r.pageIdx == bp.partIdx
		title := fmt.Sprintf("P%d  %s", pg.Index, biliFirstNonEmpty(pg.Part, fmt.Sprintf("第%d部分", pg.Index)))
		if a.biliEpisodeRow(c, b, bp, fmt.Sprintf("bpart:%d:%d", r.pageIdx, pg.CID), title, "", pg.Duration, active) {
			a.biliPlayPartFor(bp, r.pageIdx)
		}
	}).Grow(1).Padding(4, 8, 12, 8)
}

func (a *app) biliCommentsDrawerBody(c *ui.Context, b *biliApp, bp biliCommentPanel) {
	f := bp.comments
	if f == nil {
		return
	}
	// Hot / Latest: two quiet words heading the list.
	ui.Row(c.Key("bili-cm-sort")).Height(36).PaddingX(16).Gap(14).AlignItems(ui.Center).Children(func() {
		for _, s := range []struct {
			mode       int
			key, label string
		}{{3, "bcm-hot", "最热"}, {2, "bcm-new", "最新"}} {
			on := f.sortMode == s.mode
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
				f.sortMode = s.mode
				a.biliLoadComments(f, true)
			}
		}
	})

	// Comment / Reply composer, kept at the panel's foot under the list.
	composer := func() {
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
		ui.Column(c.Key("bili-cm-composer")).Padding(10, 14, 12, 14).Gap(5).Children(func() {
			if bp.cmReplyRoot > 0 {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl("回复 @"+biliFirstNonEmpty(bp.cmReplyToName, "用户"))).FontSize(11).FontWeight(600).TextColor(pal.accent).SingleLine().Grow(1)
					if iconButton(c.Key("bili-cm-reply-cancel"), iconClose, 11, pal.muted, "取消回复").Clicked() {
						bp.cmReplyRoot = 0
						bp.cmReplyParent = 0
						bp.cmReplyToName = ""
					}
				})
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ph := "发一条友善的评论…"
				if bp.cmReplyRoot > 0 {
					ph = "写下回复内容…"
				}
				in := ui.TextInput(c.Key("bili-cm-input"), &bp.cmDraft).Bind(&bp.cmInputBox).Grow(1).Height(36).
					Placeholder(tl(ph)).FontSize(13.5).Label(tl("评论输入框"))
				if bp.cmWantFocus {
					in.Focus()
					bp.cmWantFocus = false
				}
				if in.Submitted() {
					a.biliPostComment(bp)
				}
				if ui.Button(c.Key("bili-cm-send"), tl(onOff(f.sending, "…", "发布"))).Disabled(f.sending || strings.TrimSpace(bp.cmDraft) == "").Clicked() {
					a.biliPostComment(bp)
				}
			})
		})
	}

	if f.err != "" && len(f.items) == 0 {
		ui.Column(c.Key("bili-cm-err")).Grow(1).Padding(12, 14).Children(func() {
			a.biliErrorBanner(c, "comments", f.err, func() {
				a.biliLoadComments(f, true)
			})
		})
		composer()
		return
	}

	nItems := len(f.items)
	totalRows := nItems + 1
	f.list.KeepOffset = true
	f.list.Key = func(row int) any {
		if row == nItems {
			return "bcm-foot"
		}
		return f.items[row].RPID
	}

	a.scrollables.addList(&f.list)
	ui.List(c.Key(fmt.Sprintf("bili-cm-list:%d:%d:%d", f.commentType, f.oid, f.sortMode)), &f.list, totalRows, func(row int) {
		if row >= nItems-2 && f.hasMore && !f.loading && f.err == "" {
			a.biliLoadComments(f, false)
		}
		if row == nItems {
			ui.Column(c.Key("bcm-foot")).Padding(12, 14, 20, 14).AlignItems(ui.Center).Gap(6).Children(func() {
				switch {
				case f.loading:
					ui.Text(c, tl("正在加载评论…")).FontSize(12).TextColor(pal.faint)
				case f.err != "":
					a.biliErrorBanner(c, "comments-more", f.err, func() { a.biliLoadComments(f, false) })
				case f.guestLimited && !b.signedIn:
					ui.Text(c, tl("当前为游客模式，仅展示部分热门评论")).FontSize(11.5).TextColor(pal.faint).TextAlign(ui.Center)
					if ui.Button(c.Key("bili-cm-login"), tl("扫码登录解锁全部评论")).Clicked() {
						a.biliOpenLogin()
					}
				case f.loaded && nItems == 0:
					ui.Text(c, tl("暂无评论")).FontSize(12).TextColor(pal.faint)
				case f.loaded && !f.hasMore:
					ui.Text(c, tl("没有更多评论了")).FontSize(11.5).TextColor(pal.faint)
				}
			})
			return
		}
		a.biliCommentItem(c, b, bp, f.items[row])
	}).Grow(1)
	composer()
}

func (a *app) biliDanmakuDrawerBody(c *ui.Context, bp *biliPlayer) {
	at := bp.currentPos()
	if len(bp.danmaku) == 0 {
		ui.Column(c.Key("bili-dm-empty")).Grow(1).Center().Padding(20).Children(func() {
			msg := "本视频暂无弹幕"
			if bp.dmLoading {
				msg = "正在加载分段弹幕…"
			}
			ui.Text(c, tl(msg)).FontSize(12.5).TextColor(pal.faint)
		})
		return
	}

	nItems := len(bp.danmaku)
	bp.dmList.KeepOffset = true
	bp.dmList.Key = func(row int) any {
		d := bp.danmaku[row]
		if d.ID > 0 {
			return d.ID
		}
		return fmt.Sprintf("%d:%d", row, d.At.Milliseconds())
	}
	a.scrollables.addList(&bp.dmList)
	ui.List(c.Key("bili-dm-list"), &bp.dmList, nItems, func(row int) {
		d := bp.danmaku[row]
		near := at > 0 && d.At >= at-2*time.Second && d.At <= at+3*time.Second
		itemBtn := ui.ButtonBase(c.Key(fmt.Sprintf("bdm:%d", row))).Row().Padding(6, 12).Gap(10).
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
			a.biliSeek(bp, d.At)
		}
	}).Grow(1).Padding(4, 8, 8, 8)
}

func (a *app) biliRelatedDrawerBody(c *ui.Context, b *biliApp, bp *biliPlayer) {
	if len(bp.related) == 0 {
		ui.Column(c.Key("bili-rel-empty")).Grow(1).Center().Padding(20).Children(func() {
			msg := "暂无相关推荐"
			if bp.relatedLoading {
				msg = "正在加载相关推荐…"
			}
			ui.Text(c, tl(msg)).FontSize(12.5).TextColor(pal.faint)
		})
		return
	}
	bp.relatedList.KeepOffset = true
	bp.relatedList.Key = func(row int) any { return bp.related[row].BVID }
	a.scrollables.addList(&bp.relatedList)
	ui.List(c.Key("bili-rel-list"), &bp.relatedList, len(bp.related), func(row int) {
		v := bp.related[row]
		if a.biliSideRow(c, b, bp, "brel:"+v.BVID, v.Title, v.Cover, v.Duration, false, func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				biliPayBadge(c, v.PayBadge)
				biliUPBadge(c)
				ui.Text(c, tl(v.Owner.Name)).FontSize(12).TextColor(pal.faint).SingleLine().Shrink(1).MinWidth(0)
			})
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconPlay).Size(10, 10).TextColor(pal.faint)
					ui.Text(c, tl(biliCount(v.Stat.View))).FontSize(12).TextColor(pal.faint).SingleLine()
				})
				if v.Stat.Danmaku > 0 {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tl("弹")).FontSize(10.5).FontWeight(600).TextColor(pal.faint).SingleLine()
						ui.Text(c, tl(biliCount(v.Stat.Danmaku))).FontSize(12).TextColor(pal.faint).SingleLine()
					})
				}
			})
		}) {
			if bp.owner != nil {
				a.biliOpenVideoInWindow(bp.owner, v, 0, nil, false)
			} else {
				a.biliOpenVideo(v)
			}
		}
	}).Grow(1).Padding(4, 8, 12, 8)
}

// biliRightAction is what a right click on MyBili's picture does (#361).
type biliRightAction string

const (
	biliRightNone     biliRightAction = ""
	biliRightComments biliRightAction = "comments"
	biliRightBack     biliRightAction = "back"
	biliRightHome     biliRightAction = "home"
)

// biliRightActions are the actions 设置 offers, in its order.
var biliRightActions = []struct {
	value biliRightAction
	label string
}{
	{biliRightNone, "无"},
	{biliRightComments, "开关评论区"},
	{biliRightBack, "返回上一页"},
	{biliRightHome, "回到首页"},
}

func parseBiliRightAction(s string) biliRightAction {
	for _, r := range biliRightActions {
		if string(r.value) == s {
			return r.value
		}
	}
	return biliRightNone
}

// biliRightDoubleWait is how long a right click waits for a second one when
// a double click does something else: the systems' double-click time.
const biliRightDoubleWait = 500 * time.Millisecond

// biliPictureInput is the picture's: a click plays or pauses and a double
// click goes full screen, as on every player; a right click and a right
// double click do what 设置 chose (#361). Without a double-click action a
// right click acts at once; with none at all it is 播放画面鼠标右键单击's
// (#963), as the middle button always is.
func (a *app) biliPictureInput(bp *biliPlayer) func(ui.InputEvent) bool {
	left := a.videoInput(func() { a.biliTogglePlayFor(bp) })
	if bw := bp.owner; bw != nil {
		left = bw.pictureInput(bp)
	}
	return func(ev ui.InputEvent) bool {
		if ev.Button != 1 || ev.Kind != ui.InputPointerDown && ev.Kind != ui.InputPointerUp {
			return left(ev)
		}
		single, double := a.biliRight[0], a.biliRight[1]
		if single == biliRightNone && double == biliRightNone {
			return left(ev)
		}
		if ev.Kind == ui.InputPointerUp && !ev.Canceled {
			a.biliRightGen++
			switch {
			case ev.Clicks == 2 && double != biliRightNone:
				a.biliRightDo(bp, double)
			case ev.Clicks > 1 && double != biliRightNone: // a third click
			case double == biliRightNone:
				a.biliRightDo(bp, single)
			default:
				gen := a.biliRightGen
				time.AfterFunc(biliRightDoubleWait, func() {
					a.post(func() {
						if a.biliRightGen == gen {
							a.biliRightDo(bp, single)
						}
					})
				})
			}
		}
		return true
	}
}

// biliRightDo does act over bp, if bp still plays.
func (a *app) biliRightDo(bp *biliPlayer, act biliRightAction) {
	if a.bili == nil || !a.bili.ownsPlayer(bp) {
		return
	}
	if bw := bp.owner; bw != nil {
		switch act {
		case biliRightComments:
			bp.toggleComments()
		case biliRightBack, biliRightHome:
			if bw.theater || bw.fullScreen() {
				bw.setFullScreen(false)
				return
			}
			bw.close()
		}
		return
	}
	if !a.biliPlaying() || a.bili.player != bp {
		return
	}
	switch act {
	case biliRightComments:
		bp.toggleComments()
	case biliRightBack, biliRightHome:
		if a.theater || a.fullScreen() {
			a.setFullScreen(false)
		}
		if act == biliRightBack {
			a.biliPop()
			return
		}
		b := a.bili
		a.biliStopPlayer()
		a.biliStopLive()
		b.stack, b.root = nil, biliRootHome
		a.biliEnsureActiveLoaded()
	}
}

// biliDrawerSideW is how wide a video's side panel is in a window winW
// wide: as its edge was dragged (#349), short of taking the video's
// theaterVideoW, else sideW's, which follows the window.
func (a *app) biliDrawerSideW(winW float32) float32 {
	if a.biliDrawerW <= 0 {
		return sideW(winW)
	}
	return max(commentsMinW, min(a.biliDrawerW, commentsMaxW, winW-48-theaterVideoW))
}

// biliToggleDrawer opens or closes the side panel of the video or live room
// playing, as 展开栏 / 收起栏 does (#349).
func (a *app) biliToggleDrawer() {
	switch {
	case a.biliPlaying() && a.bili.player != nil:
		a.bili.player.drawerOpen = !a.bili.player.drawerOpen
	case a.biliLivePlaying() && a.bili.live != nil:
		a.bili.live.drawerOpen = !a.bili.live.drawerOpen
	}
}

func (a *app) biliVideoInteractPlayer() *biliPlayer {
	if !a.biliPlaying() || a.bili == nil || a.bili.player == nil {
		return nil
	}
	bp := a.bili.player
	if bp.pgc != nil && (bp.video.AID <= 0 || !strings.HasPrefix(bp.video.BVID, "BV")) {
		return nil
	}
	return bp
}

func (a *app) biliShortcutLike() {
	if bp := a.biliVideoInteractPlayer(); bp != nil {
		a.biliToggleLike(bp)
	}
}

func (a *app) biliShortcutTriple() {
	bp := a.biliVideoInteractPlayer()
	if bp == nil {
		return
	}
	if bp.rel.Liked && bp.rel.Coins >= 2 && bp.rel.Favorited {
		a.toast = "已三连"
		return
	}
	a.biliTripleVideo(bp)
}

func (a *app) biliShortcutCoin() {
	bp := a.biliVideoInteractPlayer()
	if bp == nil {
		return
	}
	if !a.biliRequireLogin("请先扫码登录 B 站账号") {
		return
	}
	if bp.rel.Coins >= 2 {
		a.toast = "已达到本视频投币上限（2 币）"
		return
	}
	a.biliCoinVideo(bp, 1)
}

func (a *app) biliShortcutFav() {
	if bp := a.biliVideoInteractPlayer(); bp != nil {
		a.biliOpenFavDialog(bp)
	}
}

func (a *app) biliShortcutLater() {
	if bp := a.biliVideoInteractPlayer(); bp != nil {
		a.biliAddWatchLater(bp.video.BVID)
	}
}

func (a *app) biliShortcutFollow() {
	switch {
	case a.biliPlaying() && a.bili != nil && a.bili.player != nil:
		a.biliToggleFollow(a.bili.player)
	case a.biliLivePlaying() && a.bili != nil && a.bili.live != nil:
		a.biliToggleLiveFollow(a.bili.live)
	}
}

func (a *app) biliShortcutDanmaku() {
	a.toggleDanmaku(modeBili)
	if a.biliPlaying() && a.bili != nil && a.bili.player != nil {
		a.biliEnsureDanmaku(a.bili.player)
	}
	a.indicate(onOff(a.dmHidden(modeBili), "已关闭弹幕", "已开启弹幕"), "")
}

func (a *app) biliShortcutMute() {
	if !a.muted && a.volume == 0 {
		a.volume = 0.5
	}
	a.setVolume(a.volume, !a.muted)
	a.indicate(onOff(a.muted, "已静音", "取消静音"), "")
}

func (a *app) biliNavigateBack() {
	if a.mode != modeBili || a.bili == nil || a.bili.top() == nil {
		return
	}
	if a.theater || a.fullScreen() {
		a.setFullScreen(false)
	}
	a.biliPop()
}

// toggleComments opens the side panel on 评论, or closes it showing them.
func (bp *biliPlayer) toggleComments() {
	bp.autoTab = false
	if bp.drawerOpen && bp.drawerTab == biliDrawerTabComments {
		bp.drawerOpen = false
		return
	}
	bp.drawerOpen, bp.drawerTab = true, biliDrawerTabComments
}
