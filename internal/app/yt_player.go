package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/bili"
	"douyin/internal/hub"
	"douyin/internal/media"
	"douyin/internal/yt"
)

const (
	ytDrawerTabComments  = 0
	ytDrawerTabChapters  = 1
	ytDrawerTabRelated   = 2
	ytDrawerTabPlaylist  = 3
	ytHoverPrefetchDelay = 180 * time.Millisecond
	ytPrefetchTTL        = 60 * time.Second
	ytPrefetchMaxEntries = 4
	ytCheckpointInterval = 15 * time.Second
)

type ytPrefetchEntry struct {
	done    chan struct{}
	ws      *yt.WatchSession
	err     error
	readyAt time.Time
}

type ytWatchPrefetch struct {
	// UI-thread only.
	hoverID    string
	hoverSince time.Time
	lastSeenAt time.Time
	activeID   string
	activeStop context.CancelFunc

	mu      sync.Mutex
	entries map[string]*ytPrefetchEntry
	order   []string
}

func (p *ytWatchPrefetch) removeOrderLocked(videoID string) {
	for i, id := range p.order {
		if id == videoID {
			p.order = append(p.order[:i], p.order[i+1:]...)
			return
		}
	}
}

func (p *ytWatchPrefetch) close() {
	if p.activeStop != nil {
		p.activeStop()
		p.activeStop = nil
	}
	p.hoverID = ""
	p.activeID = ""
	p.mu.Lock()
	clear(p.entries)
	p.order = nil
	p.mu.Unlock()
}

func (p *ytWatchPrefetch) hasFresh(videoID string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.entries[videoID]
	if !ok {
		return false
	}
	select {
	case <-e.done:
		return e.err == nil && e.ws != nil && now.Sub(e.readyAt) < ytPrefetchTTL
	default:
		return true
	}
}

func (p *ytWatchPrefetch) putInFlight(videoID string) *ytPrefetchEntry {
	e := &ytPrefetchEntry{done: make(chan struct{})}
	p.mu.Lock()
	if p.entries == nil {
		p.entries = make(map[string]*ytPrefetchEntry, ytPrefetchMaxEntries)
	}
	if _, exists := p.entries[videoID]; !exists {
		if len(p.order) >= ytPrefetchMaxEntries {
			evict := p.order[0]
			p.order = p.order[1:]
			delete(p.entries, evict)
		}
		p.order = append(p.order, videoID)
	}
	p.entries[videoID] = e
	p.mu.Unlock()
	return e
}

func (p *ytWatchPrefetch) deleteIf(videoID string, target *ytPrefetchEntry) {
	p.mu.Lock()
	if p.entries[videoID] == target {
		delete(p.entries, videoID)
		p.removeOrderLocked(videoID)
	}
	p.mu.Unlock()
}

// Consumes the entry so retries always fetch fresh state.
func (p *ytWatchPrefetch) take(ctx context.Context, videoID string) (*yt.WatchSession, bool) {
	p.mu.Lock()
	e, ok := p.entries[videoID]
	if ok {
		delete(p.entries, videoID)
		p.removeOrderLocked(videoID)
	}
	p.mu.Unlock()
	if !ok || e == nil {
		return nil, false
	}
	select {
	case <-e.done:
	case <-ctx.Done():
		return nil, false
	}
	if e.err != nil || e.ws == nil || time.Since(e.readyAt) >= ytPrefetchTTL {
		return nil, false
	}
	return e.ws, true
}

func ytPreconnectMedia(ctx context.Context, svc yt.Service, rawURL string) {
	if svc == nil || rawURL == "" {
		return
	}
	client := svc.MediaClient()
	if client == nil {
		return
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, u.Scheme+"://"+u.Host+"/generate_204", nil)
	if err != nil {
		return
	}
	for k, v := range svc.MediaHeaders() {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
}

func (a *app) ytNoteCardHover(c *ui.Context, v yt.Video) {
	y := a.yt
	if y == nil || y.svc == nil || v.ID == "" || v.IsLive || !y.svc.FastWatchReady() {
		return
	}
	if y.player != nil && y.player.video.ID == v.ID {
		return
	}
	now := c.Now()
	p := &y.prefetch
	if p.hoverID != v.ID || now.Sub(p.lastSeenAt) > ytHoverPrefetchDelay+120*time.Millisecond {
		p.hoverID = v.ID
		p.hoverSince = now
	}
	p.lastSeenAt = now
	elapsed := now.Sub(p.hoverSince)
	if elapsed < ytHoverPrefetchDelay {
		c.After(ytHoverPrefetchDelay - elapsed)
		return
	}
	if p.hasFresh(v.ID, now) {
		return
	}
	if p.activeStop != nil && p.activeID != v.ID {
		p.activeStop()
		p.activeStop = nil
	}
	pctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	p.activeID = v.ID
	p.activeStop = cancel
	entry := p.putInFlight(v.ID)
	svc := y.svc
	vid := v.ID
	go func() {
		ws, err := svc.Watch(pctx, vid)
		if err != nil || ws == nil || ws.PlayabilityErr != "" {
			entry.err = err
			if err == nil {
				entry.err = errors.New("unplayable")
			}
			close(entry.done)
			p.deleteIf(vid, entry)
			cancel()
			return
		}
		entry.ws = ws
		entry.readyAt = time.Now()
		close(entry.done)
		if ws.ServerABRURL != "" {
			ytPreconnectMedia(pctx, svc, ws.ServerABRURL)
		}
		cancel()
	}()
}

type ytReplyThread struct {
	open    bool
	items   []yt.Comment
	seen    map[string]bool
	cont    string
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	auto    autoPager
}

type ytCommentFeed struct {
	token   string
	items   []yt.Comment
	seen    map[string]bool
	total   string
	cont    string
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	threads map[string]*ytReplyThread
	list    ui.ListState
}

func newYTCommentFeed() *ytCommentFeed {
	return &ytCommentFeed{
		seen:    map[string]bool{},
		threads: map[string]*ytReplyThread{},
	}
}

func (f *ytCommentFeed) appendUnique(items []yt.Comment) int {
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

type ytPlayer struct {
	video   yt.Video
	session *yt.WatchSession
	detail  yt.VideoDetail

	wantHeight int  // 0 = auto
	streamItag int  // eligible for an SDR retry if nonzero
	streamAV1  bool // what plays is AV1, played again in H.264 should it fail before a picture
	curHeight  int
	curFPS     int
	heights    []int
	av1Heights []int // the heights the video has that need AV1, which this system does not decode

	pl       players
	stream   extStream // what pl plays, as 外部播放 hands it over
	extShown bool      // 外部播放 fit in the controls row as last laid out
	loading  bool
	status   string
	cancel   context.CancelFunc
	loadGen  int
	errMsg   string
	errHint  string
	signIn   bool // the error is YouTube wanting a sign-in
	paused   bool
	resume   time.Duration
	lastAt   time.Duration
	seekTo   time.Duration
	seeking  bool
	seekWait seekWait
	finished bool
	dragging bool
	dragAt   float32

	// adWait is how long YouTube holds the video back for the declined
	// pre-roll ad, which the loading cover counts down from the frame
	// adWaitFrom it first shows (#129).
	adWait     time.Duration
	adWaitFrom time.Time

	hud          hgStageHUD
	qualityOpen  bool
	speedOpen    bool
	volumeOpen   bool
	subtitleOpen bool
	audioOpen    bool

	audioTracks      []yt.AudioTrack
	wantAudioTrackID string
	curAudioTrackID  string

	drawerOpen  bool
	drawerInit  bool
	drawerFull  theaterDrawer
	drawerTab   int
	descOpen    bool
	belowScroll ui.ScrollState

	// Subtitles (original + Chinese translation)
	subtitles    []yt.SubtitleTrack
	activeSubIdx int
	subCues      []yt.SubtitleCue
	subBilingual bool
	subLoading   bool
	subGen       int

	// Interactions
	likeBusy  bool
	subBusy   bool
	laterBusy bool

	// Comments & related
	comments    *ytCommentFeed
	relatedList ui.ListState
	playlist    yt.Playlist
	queueList   ui.ListState
	played      map[string]bool // videos in this chain of related recommendations
	chapList    ui.ListState

	// Local hub timeline reporting (throttled on per-frame ticks)
	lastHubWall time.Time

	sponsor biliSponsor // YouTube's 空降助手, by video ID (yt_sponsor.go)
}

func (yp *ytPlayer) isLive() bool {
	if yp == nil {
		return false
	}
	return yp.video.IsLive || yp.detail.IsLive || (yp.session != nil && yp.session.IsLive)
}

func (yp *ytPlayer) aiSubKey() string {
	if yp == nil || yp.video.ID == "" {
		return ""
	}
	return "yt:" + yp.video.ID
}

func (yp *ytPlayer) aiSubSource() aisub.StreamSource {
	if yp == nil || yp.video.ID == "" {
		return aisub.StreamSource{}
	}
	rawURL := ""
	if yp.session != nil {
		rawURL = yp.session.HLSManifestURL
	}
	return aisub.StreamSource{
		Key:      yp.aiSubKey(),
		URL:      rawURL,
		Live:     yp.isLive(),
		Duration: yp.duration(),
		Media:    yp.pl.live,
	}
}

func (yp *ytPlayer) duration() time.Duration {
	if yp == nil {
		return 0
	}
	if yp.pl.vp != nil {
		if sp, ok := yp.pl.vp.(*streamPlayer); ok && sp.engine != nil && sp.engine.Duration() > 0 {
			return sp.engine.Duration()
		}
		if cp, ok := yp.pl.vp.(hgClockPlayer); ok && cp.Duration() > 0 {
			return cp.Duration()
		}
	}
	if yp.detail.DurationSec > 0 {
		return time.Duration(yp.detail.DurationSec) * time.Second
	}
	if yp.video.DurationSec > 0 {
		return time.Duration(yp.video.DurationSec) * time.Second
	}
	return 0
}

func (yp *ytPlayer) resolveLivePos(pos time.Duration, liveSeeking bool) time.Duration {
	if yp.seeking {
		if !liveSeeking {
			yp.seeking = false
		} else {
			return yp.seekTo
		}
	}
	if pos > 0 {
		return pos
	}
	return yp.resume
}

func (yp *ytPlayer) at() time.Duration {
	if yp == nil {
		return 0
	}
	if yp.pl.vp != nil {
		if yp.pl.live != nil {
			if sp, ok := yp.pl.vp.(*streamPlayer); ok {
				sp.update()
			}
			return yp.resolveLivePos(yp.pl.live.Position(), yp.pl.live.Seeking())
		} else if cp, ok := yp.pl.vp.(hgClockPlayer); ok {
			return yp.resolveLivePos(cp.Position(), cp.Seeking())
		}
	}
	return yp.resume
}

func (yp *ytPlayer) releasePlayer() {
	if yp == nil {
		return
	}
	if yp.cancel != nil {
		yp.cancel()
		yp.cancel = nil
	}
	yp.pl.close()
	yp.pl = players{}
	yp.streamItag = 0
	yp.streamAV1 = false
	yp.loading = false
	yp.seeking = false
}

func (yp *ytPlayer) applyVolume(gain float64, muted bool) {
	if yp == nil {
		return
	}
	if yp.pl.live != nil {
		yp.pl.live.SetLoudnessNorm(loudnessNormNow.Load())
		yp.pl.live.SetMuted(muted)
		yp.pl.live.SetVolume(gain)
	}
	if cp, ok := yp.pl.vp.(hgClockPlayer); ok {
		cp.SetMuted(muted)
		cp.SetVolume(gain)
	}
}

func (yp *ytPlayer) applySpeed(speed float64) {
	if yp == nil || speed <= 0 {
		return
	}
	if yp.pl.live != nil {
		yp.pl.live.SetSpeed(speed)
	}
	if cp, ok := yp.pl.vp.(hgClockPlayer); ok {
		cp.SetSpeed(speed)
	}
}

func (yp *ytPlayer) playMedia(gain float64, muted bool) {
	if yp == nil || yp.pl.vp == nil {
		return
	}
	yp.pl.vp.Play()
	yp.applyVolume(gain, muted)
	if yp.pl.live != nil {
		yp.pl.live.Play()
	}
}

func (yp *ytPlayer) pauseMedia() {
	if yp == nil || yp.pl.vp == nil {
		return
	}
	yp.pl.vp.Pause()
	if yp.pl.live != nil {
		yp.pl.live.Pause()
	}
}

// jump is a seek the user asked for: the stage shows when it waits for data.
func (yp *ytPlayer) jump(t time.Duration) {
	yp.sponsor.seekedTo(t)
	yp.seekMedia(t)
	yp.seekWait.start()
}

func (yp *ytPlayer) seekMedia(t time.Duration) {
	if yp == nil {
		return
	}
	if yp.pl.live != nil {
		yp.pl.live.Seek(t)
	}
	if cp, ok := yp.pl.vp.(hgClockPlayer); ok {
		cp.Seek(t)
	}
	yp.seekTo = t
	yp.seeking = true
	yp.lastAt = t
	yp.resume = t
	yp.finished = false
}

func (a *app) ytPlaying() bool {
	if a.mode != modeYouTube || a.yt == nil {
		return false
	}
	top := a.yt.top()
	return top != nil && top.kind == ytPagePlayer
}

func (a *app) ytApplyVolume(gain float64, muted bool) {
	if a.yt != nil && a.yt.player != nil {
		a.yt.player.applyVolume(gain, muted)
	}
}

func (a *app) ytApplySpeed(speed float64) {
	if a.yt != nil && a.yt.player != nil {
		a.yt.player.applySpeed(speed)
	}
}

func (a *app) ytStopPlayer() {
	a.ytCheckpoint()
	if a.yt != nil && a.yt.player != nil {
		a.yt.player.releasePlayer()
		a.yt.player = nil
	}
	a.dropPicture(modeYouTube)
}

// ytCheckpoint puts the video playing, at where it is, on the cross-mode
// timeline. The stop paths, pause, seek, and completion call it.
func (a *app) ytCheckpoint() {
	y := a.yt
	if y == nil || y.player == nil {
		return
	}
	yp := y.player
	pos := yp.at()
	if yp.finished {
		if dur := yp.duration(); dur > 0 {
			pos = dur
		}
	}
	a.ytCheckpointAt(pos, true)
}

func (a *app) ytCheckpointAt(pos time.Duration, force bool) {
	y := a.yt
	if y == nil || y.player == nil {
		return
	}
	yp := y.player
	if yp.video.ID == "" || yp.pl.vp == nil {
		return
	}
	now := time.Now()
	if !force && !yp.lastHubWall.IsZero() && now.Sub(yp.lastHubWall) < ytCheckpointInterval {
		return
	}
	if yp.isLive() {
		yp.lastHubWall = now
		a.recordItem(hub.Item{
			Source: hub.YouTube, ID: yp.video.ID, Title: yp.video.Title,
			Author: yp.video.Author, Cover: yp.video.Cover,
			Live: true,
		})
		return
	}
	if pos <= 0 {
		return
	}
	yp.lastHubWall = now
	a.recordItem(hub.Item{
		Source: hub.YouTube, ID: yp.video.ID, Title: yp.video.Title,
		Author: yp.video.Author, Cover: yp.video.Cover,
		Duration: yp.duration(), Progress: pos,
	})
}

func (yp *ytPlayer) ended(at, dur time.Duration) bool {
	if yp.isLive() || yp.seeking || yp.dragging {
		return false
	}
	if errors.Is(yp.pl.vp.Err(), io.EOF) {
		return true
	}
	if yp.pl.live != nil {
		if reporter, ok := any(yp.pl.live).(hgEndReporter); ok && reporter.Ended() {
			return true
		}
	}
	if sp, ok := yp.pl.vp.(*streamPlayer); ok && sp.engine != nil && sp.engine.Ended() {
		return true
	}
	return dur > 0 && at >= dur-500*time.Millisecond
}

func (yp *ytPlayer) trackIndex() int {
	return slices.IndexFunc(yp.playlist.Items, func(v yt.Video) bool { return v.ID == yp.video.ID })
}

func (yp *ytPlayer) mergePlaylist(list yt.Playlist) {
	if len(list.Items) == 0 {
		return
	}
	first := len(yp.playlist.Items) == 0
	yp.playlist.Title = ytFirstNonEmpty(list.Title, yp.playlist.Title)
	seen := make(map[string]bool, len(yp.playlist.Items))
	for _, v := range yp.playlist.Items {
		seen[v.ID] = true
	}
	// A radio refresh can start at the current track. Keep previous tracks
	// available for back navigation and append only new suggestions.
	for _, v := range list.Items {
		if !seen[v.ID] {
			seen[v.ID] = true
			v.PlaylistID = yp.video.PlaylistID
			yp.playlist.Items = append(yp.playlist.Items, v)
		}
	}
	if first && yp.drawerTab == ytDrawerTabRelated {
		yp.drawerTab = ytDrawerTabPlaylist
		if i := yp.trackIndex(); i > 0 {
			yp.queueList.ScrollTo(i, ui.Center)
		}
	}
}

func (a *app) ytAutoAdvance(yp *ytPlayer) bool {
	if !a.autoNext || a.yt == nil || a.yt.player != yp {
		return false
	}
	items := yp.detail.Related
	if yp.video.PlaylistID != "" {
		i := yp.trackIndex()
		if i < 0 {
			return false
		}
		items = yp.playlist.Items[i+1:]
	}
	for _, v := range items {
		if v.ID != "" && !v.IsLive && v.PlaylistID == yp.video.PlaylistID && !yp.played[v.ID] {
			a.ytStartVideo(v, 0, yp)
			return true
		}
	}
	return false
}

func (a *app) ytUpdatePlayback(yp *ytPlayer, at, dur time.Duration) {
	if yp == nil || yp.pl.vp == nil || yp.paused {
		return
	}
	yp.lastAt = at
	yp.resume = at
	if a.ytSponsorTick(yp, at) {
		return
	}
	if yp.ended(at, dur) {
		yp.finished = true
		yp.paused = true
		if dur > 0 {
			yp.lastAt, yp.resume = dur, dur
		}
		yp.pauseMedia()
		if !a.ytAutoAdvance(yp) {
			a.ytCheckpointAt(yp.resume, true)
		}
		return
	}
	a.ytCheckpointAt(at, false)
}

func (a *app) ytTogglePlay() {
	if a.yt == nil || a.yt.player == nil || a.yt.player.pl.vp == nil {
		return
	}
	yp := a.yt.player
	if yp.paused {
		if yp.finished {
			yp.jump(0)
		}
		yp.paused = false
		yp.playMedia(a.sound(modeYouTube))
	} else {
		yp.paused = true
		yp.pauseMedia()
		a.ytCheckpoint()
	}
}

func (a *app) ytSeekRelative(delta time.Duration) {
	if a.yt == nil || a.yt.player == nil || a.yt.player.pl.vp == nil {
		return
	}
	yp := a.yt.player
	dur := yp.duration()
	target := max(0, yp.at()+delta)
	if dur > 0 && target > dur {
		target = dur
	}
	yp.jump(target)
	a.ytCheckpoint()
}

func (a *app) ytOpenVideo(v yt.Video) {
	a.ytOpenVideoAt(v, 0)
}

// ytOpenVideoAt opens v at resume, as the hub's history does.
func (a *app) ytOpenVideoAt(v yt.Video, resume time.Duration) {
	a.ytStartVideo(v, resume, nil)
}

func (a *app) ytStartVideo(v yt.Video, resume time.Duration, from *ytPlayer) {
	if strings.TrimSpace(v.ID) == "" {
		return
	}
	y := a.ensureYT()
	if y == nil {
		return
	}
	a.ytStopPlayer()

	if from == nil && a.ytTheater && a.mode == modeYouTube && !a.theater && !a.fullScreen() { // 网页全屏 is the main pane's, not 分屏's side
		a.theater = true
	}
	yp := &ytPlayer{
		video:        v,
		detail:       yt.VideoDetail{Video: v},
		wantHeight:   a.ytQuality,
		drawerTab:    ytDrawerTabRelated,
		activeSubIdx: -1,
		subBilingual: true,
		comments:     newYTCommentFeed(),
	}
	if from != nil {
		yp.drawerInit, yp.drawerOpen, yp.drawerFull = from.drawerInit, from.drawerOpen, from.drawerFull
		yp.played = from.played
		if v.PlaylistID != "" {
			yp.playlist = from.playlist
			yp.drawerTab = ytDrawerTabPlaylist
			yp.queueList.ScrollTo(yp.trackIndex(), ui.Center)
		}
	} else if v.PlaylistID != "" {
		yp.playlist.Title = v.Title
	}
	if v.PlaylistID == "" {
		if yp.played == nil {
			yp.played = make(map[string]bool)
		}
		yp.played[v.ID] = true
	}
	p := &ytPage{
		kind:  ytPagePlayer,
		title: ytFirstNonEmpty(v.Title, v.ID),
		video: v,
	}
	if top := y.top(); top != nil && top.kind == ytPagePlayer {
		y.stack[len(y.stack)-1] = p
	} else {
		y.stack = append(y.stack, p)
	}
	y.player = yp
	a.ytLoadWatchAndPlay(yp, resume)
}

func (a *app) ytLoadWatchAndPlay(yp *ytPlayer, resume time.Duration) {
	a.ytLoadPlayback(yp, resume, 0)
}

func (a *app) ytRetrySDR(yp *ytPlayer, rejectedItag int, resume time.Duration, err error) bool {
	if rejectedItag == 0 || yp.session == nil || !errors.Is(err, media.ErrNoCompatibleDisplayVideo) {
		return false
	}
	a.ytLoadPlayback(yp, resume, rejectedItag)
	return true
}

// ytRetryWithoutAV1 plays yp again in H.264 when its AV1 stream failed
// before a picture: the system said it decodes AV1 and did not, and 1080p
// beats a black screen (#1072). AV1 stays off until the next launch.
func (a *app) ytRetryWithoutAV1(yp *ytPlayer, failed bool, resume time.Duration) bool {
	y := a.yt
	if !failed || y == nil || !y.cfg.AllowAV1 {
		return false
	}
	log.Printf("youtube: AV1 failed before its first picture, H.264 from now on")
	y.cfg.AllowAV1 = false
	a.ytLoadPlayback(yp, resume, 0)
	yp.status = "AV1 解码失败，正在改用 H.264…"
	return true
}

func (a *app) ytLoadPlayback(yp *ytPlayer, resume time.Duration, rejectedItag int) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.video.ID == "" {
		return
	}
	keepPaused := yp.paused && (yp.pl.vp != nil || yp.loading || rejectedItag != 0)
	pauseOnOpen := a.pauseOnOpen()
	yp.releasePlayer()
	ctx, cancel := context.WithCancel(context.Background())
	yp.cancel = cancel
	yp.loading = true
	yp.adWait, yp.adWaitFrom = 0, time.Time{}
	yp.status = "正在获取视频信息…"
	var retrySession *yt.WatchSession
	if rejectedItag != 0 {
		retrySession = yp.session
		yp.status = "当前显示输出不支持此视频轨，正在切换到 SDR…"
	}
	yp.loadGen++
	yp.errMsg, yp.errHint = "", ""
	yp.signIn = false
	yp.resume = max(0, resume)

	gen := yp.loadGen
	videoID, playlistID := yp.video.ID, yp.video.PlaylistID
	wantH := yp.wantHeight
	wantAudio := yp.wantAudioTrackID
	svc := y.svc
	allowAV1 := y.cfg.AllowAV1
	preferH264 := y.cfg.PreferH264 || !allowAV1
	native := a.win != nil && media.NativeAvailable
	openFn := a.openYTStream
	if openFn == nil {
		if native && resume == 0 {
			openFn = a.openYTStreamNativeImmediate
		} else {
			openFn = a.openHGStreamDefault
		}
	}
	prepFn := a.prepareYTSABR
	if prepFn == nil {
		a.ytWeb.open() // robots.txt loads while the watch page downloads
		prepFn = func(c context.Context, s yt.Service, ws *yt.WatchSession) (string, []byte, error) {
			return a.ytWeb.PrepareSABR(c, s, ws)
		}
	}

	go func() {
		start := time.Now()
		var watched, signed time.Duration
		ws := retrySession
		var err error
		if ws == nil {
			if cached, ok := y.prefetch.take(ctx, videoID); ok {
				ws = cached
			} else {
				wctx, wcancel := context.WithTimeout(ctx, ytRequestTimeout)
				ws, err = svc.Watch(wctx, videoID)
				wcancel()
			}
		}
		watched = time.Since(start)
		if err != nil {
			a.post(func() {
				if a.yt != y || y.player != yp || yp.loadGen != gen {
					return
				}
				yp.loading = false
				yp.errMsg = "载入失败：" + err.Error()
			})
			return
		}

		// Publish detail, chapters, related videos, and subtitle list immediately while stream prepares.
		a.post(func() {
			if retrySession != nil || a.yt != y || y.player != yp || yp.loadGen != gen {
				return
			}
			yp.session = ws
			yp.detail = ws.Detail
			if ws.Detail.Title != "" {
				yp.video.Title = ws.Detail.Title
				if top := y.top(); top != nil && top.kind == ytPagePlayer {
					top.title = ws.Detail.Title
				}
			}
			if ws.Detail.Author != "" {
				yp.video.Author = ws.Detail.Author
				yp.video.ChannelID = ws.Detail.ChannelID
				yp.video.AuthorAvatar = ws.Detail.AuthorAvatar
			}
			if ws.Detail.DurationSec > 0 {
				yp.video.DurationSec = ws.Detail.DurationSec
				yp.video.DurationText = ws.Detail.DurationText
			}
			yp.heights = yt.AvailableHeights(ws.Formats, allowAV1)
			yp.av1Heights = nil
			if !allowAV1 {
				yp.av1Heights = yt.AV1OnlyHeights(ws.Formats)
			}
			yp.audioTracks = yt.AvailableAudioTracks(ws.Formats)
			yp.subtitles = ws.Subtitles
			yp.status = "正在准备原生播放流…"
			if ws.Detail.CommentsToken != "" {
				yp.comments.token = ws.Detail.CommentsToken
				a.ytLoadComments(yp, true)
			}
			if !a.subtitlesOff && len(ws.Subtitles) > 0 && yp.activeSubIdx < 0 {
				idx := pickYTSubtitleTrack(ws.Subtitles)
				if idx >= 0 {
					a.ytSelectSubtitle(yp, idx)
				}
			}
		})

		if (retrySession == nil && (ws.DetailPending || ws.AccountPending)) || playlistID != "" {
			needPage := ws.DetailPending || playlistID != ""
			needAccount := ws.AccountPending
			chID := ws.Detail.ChannelID
			go func() {
				dctx, dcancel := context.WithTimeout(ctx, ytRequestTimeout)
				var det yt.VideoDetail
				var derr error
				if lists, ok := svc.(yt.PlaylistDetailer); ok && playlistID != "" {
					det, derr = lists.WatchDetailInPlaylist(dctx, videoID, chID, playlistID)
				} else {
					det, derr = svc.WatchDetail(dctx, videoID, chID, needPage)
				}
				dcancel()
				if derr != nil {
					return
				}
				a.post(func() {
					if a.yt != y || y.player != yp || yp.loadGen != gen {
						return
					}
					mergeYTWatchDetail(yp, det, needAccount)
					if playlistID != "" {
						yp.mergePlaylist(det.Playlist)
					}
					if yp.finished && a.ytAutoAdvance(yp) {
						return
					}
					if yp.detail.CommentsToken != "" && yp.comments.token == "" {
						yp.comments.token = yp.detail.CommentsToken
						a.ytLoadComments(yp, true)
					}
				})
			}()
		}

		if ws.PlayabilityErr != "" {
			a.post(func() {
				if a.yt != y || y.player != yp || yp.loadGen != gen {
					return
				}
				yp.loading = false
				yp.errMsg = "YouTube 提示：" + ws.PlayabilityErr
				yp.signIn = ws.NeedSignIn
				if y.signedIn && ws.NeedSignIn {
					yp.errHint = ytProxyHint
				}
			})
			return
		}

		var (
			pl         players
			stream     extStream
			selH       int
			selFPS     int
			selItag    int
			selAV1     bool
			av1Failed  bool
			selAudioID string
		)
		if ws.PlaysHLS() {
			opts := media.StreamOptions{
				Headers:  svc.MediaHeaders(),
				Client:   svc.MediaClient(),
				Loudness: ws.Loudness,
			}
			stream = extStream{url: ws.HLSManifestURL, opts: opts, live: true}
			pl, err = openFn(ctx, ws.HLSManifestURL, opts, native)
		} else {
			if ws.ServerABRURL == "" || len(ws.UstreamerConfig) == 0 {
				err = fmt.Errorf("未获取到 SABR 播放流（可能是受 DRM 保护或受限视频，可点击「浏览器打开」）")
			} else {
				formats := ws.Formats
				if rejectedItag != 0 {
					formats = slices.DeleteFunc(slices.Clone(formats), func(f yt.Format) bool {
						return f.IsVideo && (f.IsHDR || f.Itag == rejectedItag)
					})
				}
				// Windows carries AV1 in one muxed fMP4 stream, which a broadcast cannot have.
				av1 := ytPickAV1(allowAV1, wantH) && !(ws.IsLive && runtime.GOOS == "windows")
				vFmt, aFmt := yt.PickFormatsWithAudio(formats, wantH, wantAudio, preferH264, av1)
				if vFmt == nil {
					if rejectedItag != 0 {
						err = errors.New("当前显示输出没有兼容的 SDR 视频轨")
					} else {
						err = errors.New("未找到可硬件解码的视频轨")
					}
				} else {
					selH, selFPS = vFmt.Res(), vFmt.FPS
					selAV1 = strings.HasPrefix(strings.ToLower(vFmt.Codecs), "av01")
					if rejectedItag == 0 {
						selItag = vFmt.Itag
					}
					if aFmt != nil {
						selAudioID = aFmt.AudioTrackID
					}
					if a.prepareYTSABR == nil && !a.ytWeb.isWarm(ws.PlayerJSURL) {
						go ytPreconnectMedia(ctx, svc, ws.ServerABRURL)
					}
					var solvedURL string
					var poToken []byte
					solvedURL, poToken, err = prepFn(ctx, svc, ws)
					signed = time.Since(start) - watched
					if err == nil {
						sabrSrc := a.ytSABRSource(svc, ws, vFmt, aFmt, solvedURL, poToken, prepFn, func(wait time.Duration) {
							a.post(func() {
								if a.yt != y || y.player != yp || yp.loadGen != gen {
									return
								}
								yp.adWait, yp.adWaitFrom = wait, time.Time{}
							})
						})
						opts := media.StreamOptions{
							Headers:  svc.MediaHeaders(),
							Client:   svc.MediaClient(),
							SABR:     sabrSrc,
							Loudness: ws.Loudness,
						}
						stream = extStream{opts: opts, live: ws.IsLive}
						pl, err = openFn(ctx, "", opts, native)
						av1Failed = err != nil && selAV1
						if errors.Is(err, media.ErrSABRLiveUnsupported) {
							err = errors.New("Windows 版暂不支持播放 YouTube 直播，可点击「浏览器打开」观看")
						}
					}
				}
			}
		}

		log.Printf("youtube: %s opened in %v: watch %v, sign %v, stream %v, err %v", videoID,
			time.Since(start).Round(time.Millisecond), watched.Round(time.Millisecond), signed.Round(time.Millisecond),
			(time.Since(start) - watched - signed).Round(time.Millisecond), err)
		a.post(func() {
			if a.yt != y || y.player != yp || yp.loadGen != gen || ctx.Err() != nil {
				pl.close()
				cancel()
				return
			}
			yp.loading = false
			yp.adWait, yp.adWaitFrom = 0, time.Time{}
			// /next can outlive stream startup. releasePlayer cancels it on a track change.
			if err != nil {
				yp.cancel = nil
				cancel()
				pl.close()
				if !a.ytRetrySDR(yp, selItag, resume, err) && !a.ytRetryWithoutAV1(yp, av1Failed, resume) {
					yp.errMsg = err.Error()
				}
				return
			}
			yp.pl, yp.stream = pl, stream
			yp.streamItag = selItag
			yp.streamAV1 = selAV1
			yp.curHeight = selH
			yp.curFPS = selFPS
			yp.curAudioTrackID = selAudioID
			yp.errMsg, yp.errHint = "", ""
			yp.finished = false
			speed := a.speedOf(modeYouTube)
			if speed <= 0 {
				speed = 1
			}
			yp.applySpeed(speed)
			if resume > 0 {
				yp.seekMedia(resume)
			}
			volumeNow.Store(a.loudness())
			yp.paused = keepPaused || pauseOnOpen()
			if yp.paused {
				yp.applyVolume(a.sound(modeYouTube))
				yp.pauseMedia()
			} else {
				yp.playMedia(a.sound(modeYouTube))
			}
		})
	}()
}

// ytSABRSource is the SABR stream of ws in the formats picked, solved and
// with its PO token as prep gives them: what plays it and what saves it
// (ytDownload) sign, mint and reload alike. onBackoff hears YouTube hold it
// back for the ad it would have shown.
func (a *app) ytSABRSource(svc yt.Service, ws *yt.WatchSession, vFmt, aFmt *yt.Format, solvedURL string, poToken []byte,
	prep func(context.Context, yt.Service, *yt.WatchSession) (string, []byte, error), onBackoff func(time.Duration)) *media.SABRSource {
	var jsMu sync.Mutex
	curJSURL := ws.PlayerJSURL
	src := &media.SABRSource{
		VideoID:         ws.VideoID,
		StreamingURL:    solvedURL,
		UstreamerConfig: ws.UstreamerConfig,
		PoToken:         poToken,
		ClientNameID:    1,
		ClientVersion:   ws.ClientVersion,
		Video:           ytFormatToSABR(*vFmt),
		Duration:        time.Duration(ws.Detail.DurationSec) * time.Second,
		Live:            ws.IsLive,
		OnMintPo: func(mctx context.Context) ([]byte, error) {
			return a.ytWeb.MintPoToken(mctx, svc, ws.VideoID)
		},
		OnBackoff: onBackoff,
		OnSolveN: func(sctx context.Context, origN string) (string, error) {
			jsMu.Lock()
			jsURL := curJSURL
			jsMu.Unlock()
			if jsURL == "" {
				return origN, nil
			}
			return a.ytWeb.SolveN(sctx, svc, jsURL, origN)
		},
		OnReload: func(rctx context.Context, _ string) (media.SABRReloadResult, error) {
			nws, rerr := svc.Watch(rctx, ws.VideoID)
			if rerr != nil {
				return media.SABRReloadResult{}, rerr
			}
			nu, np, perr := prep(rctx, svc, nws)
			if perr != nil {
				return media.SABRReloadResult{}, perr
			}
			if nws.PlayerJSURL != "" {
				jsMu.Lock()
				curJSURL = nws.PlayerJSURL
				jsMu.Unlock()
			}
			return media.SABRReloadResult{
				StreamingURL:    nu,
				UstreamerConfig: nws.UstreamerConfig,
				PoToken:         np,
			}, nil
		},
	}
	if aFmt != nil {
		at := ytFormatToSABR(*aFmt)
		src.Audio = &at
	}
	return src
}

func (a *app) openYTStreamNativeImmediate(ctx context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
	opts.LoudnessNorm = loudnessNormNow.Load()
	live, err := media.OpenNativeWithOptions(ctx, rawURL, opts, true)
	if err != nil {
		return players{}, err
	}
	if ctx.Err() != nil {
		live.Close()
		return players{}, ctx.Err()
	}
	var w, h int
	if opts.SABR != nil {
		w, h = opts.SABR.Video.Width, opts.SABR.Video.Height
	}
	return players{
		live: live,
		vp:   &streamPlayer{live: live, native: true, width: w, height: h},
	}, nil
}

func mergeYTWatchDetail(yp *ytPlayer, det yt.VideoDetail, applyAccount bool) {
	if det.Title != "" && yp.detail.Title == "" {
		yp.detail.Title = det.Title
		yp.video.Title = det.Title
	}
	if det.Author != "" {
		yp.detail.Author = det.Author
		yp.video.Author = det.Author
	}
	if det.ChannelID != "" {
		yp.detail.ChannelID = det.ChannelID
		yp.video.ChannelID = det.ChannelID
	}
	if det.AuthorAvatar != "" {
		yp.detail.AuthorAvatar = det.AuthorAvatar
		yp.video.AuthorAvatar = det.AuthorAvatar
	}
	if det.SubCountText != "" {
		yp.detail.SubCountText = det.SubCountText
	}
	if det.ViewText != "" {
		yp.detail.ViewText = det.ViewText
		yp.video.ViewText = det.ViewText
	}
	if det.PublishText != "" {
		yp.detail.PublishText = det.PublishText
		yp.video.PublishText = det.PublishText
	}
	if det.LikesText != "" {
		yp.detail.LikesText = det.LikesText
	}
	if det.FullDescription != "" {
		yp.detail.FullDescription = det.FullDescription
	}
	if len(det.Chapters) > 0 {
		yp.detail.Chapters = det.Chapters
	}
	if len(det.Related) > 0 {
		yp.detail.Related = det.Related
	}
	if det.CommentsToken != "" {
		yp.detail.CommentsToken = det.CommentsToken
	}
	if applyAccount {
		yp.detail.Liked = det.Liked
		yp.detail.Subscribed = det.Subscribed
	}
}

func ytFormatToSABR(f yt.Format) media.SABRTrack {
	return media.SABRTrack{
		Itag:          f.Itag,
		LastModified:  f.LastModified,
		Xtags:         f.Xtags,
		MimeType:      f.MimeType,
		Codecs:        f.Codecs,
		Width:         f.Width,
		Height:        f.Height,
		FPS:           f.FPS,
		Bitrate:       f.Bitrate,
		AudioChannels: f.AudioChannels,
		AudioTrackID:  f.AudioTrackID,
		IsHDR:         f.IsHDR,
		IsDRC:         f.IsDRC,
	}
}

func pickYTSubtitleTrack(tracks []yt.SubtitleTrack) int {
	if len(tracks) == 0 {
		return -1
	}
	// 1. Prefer official Chinese human captions.
	for i, tr := range tracks {
		if !tr.Auto && isChineseSubtitleLang(tr.Lang) {
			return i
		}
	}
	// 2. Prefer English human captions (cleanest to auto-translate).
	for i, tr := range tracks {
		if !tr.Auto && strings.HasPrefix(strings.ToLower(tr.Lang), "en") {
			return i
		}
	}
	// 3. Any human caption track.
	for i, tr := range tracks {
		if !tr.Auto {
			return i
		}
	}
	// 4. First auto-generated track.
	return 0
}

func (a *app) ytSelectSubtitle(yp *ytPlayer, idx int) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil {
		return
	}
	yp.subtitleOpen = false
	if idx < 0 || idx >= len(yp.subtitles) {
		yp.activeSubIdx = -1
		yp.subCues = nil
		yp.subLoading = false
		yp.subGen++
		return
	}
	yp.activeSubIdx = idx
	yp.subCues = nil
	yp.subLoading = true
	yp.subGen++
	gen := yp.subGen
	tr := yp.subtitles[idx]
	svc := y.svc
	wantTrans := !a.subTranslateOff && !isChineseSubtitleLang(tr.Lang)
	targetLang := a.subtitleTranslateTarget()
	custom, useCustom := a.customTranslation()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		cues, err := svc.FetchSubtitles(ctx, tr)
		cancel()
		a.post(func() {
			if a.yt != y || y.player != yp || yp.subGen != gen {
				return
			}
			yp.subLoading = false
			if err != nil {
				return
			}
			yp.subCues = cues
		})
		if err != nil || !wantTrans || len(cues) == 0 {
			return
		}
		var translated []yt.SubtitleCue
		if useCustom {
			translated = ytCustomTranslate(svc, custom, cues, targetLang)
		} else {
			tctx, tcancel := context.WithTimeout(context.Background(), 45*time.Second)
			var terr error
			translated, terr = svc.TranslateSubtitles(tctx, cues, targetLang)
			tcancel()
			if terr != nil {
				return
			}
		}
		a.post(func() {
			if a.yt != y || y.player != yp || yp.subGen != gen {
				return
			}
			yp.subCues = translated
		})
	}()
}

// ytCustomTranslate translates cues with the custom AI or local translator.
// Cues it couldn't translate go to the free chain, so a failing endpoint still
// leaves translated subtitles.
func ytCustomTranslate(svc yt.Service, cfg aisub.Config, cues []yt.SubtitleCue, target string) []yt.SubtitleCue {
	lines := make([]string, len(cues))
	for i, cue := range cues {
		lines[i] = cue.Text
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	values, err := aisub.TranslateLines(ctx, cfg, target, lines)
	cancel()
	out := slices.Clone(cues)
	for i, v := range values {
		out[i].Translated = v
	}
	if err == nil {
		return out
	}
	log.Printf("youtube: custom subtitle translation failed, using built-in translation: %v", err)
	var missing []int
	var rest []yt.SubtitleCue
	for i, cue := range out {
		if cue.Translated == "" {
			missing = append(missing, i)
			rest = append(rest, cue)
		}
	}
	ctx, cancel = context.WithTimeout(context.Background(), 45*time.Second)
	free, ferr := svc.TranslateSubtitles(ctx, rest, target)
	cancel()
	if ferr == nil && len(free) == len(rest) {
		for k, i := range missing {
			out[i] = free[k]
		}
	}
	return out
}

func (a *app) ytLoadComments(yp *ytPlayer, reset bool) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.comments == nil {
		return
	}
	cf := yp.comments
	tok := cf.cont
	if reset {
		tok = cf.token
		cf.gen++
		cf.items = nil
		cf.seen = map[string]bool{}
		cf.cont = ""
		cf.hasMore = true
		cf.err = ""
	}
	if tok == "" || cf.loading {
		return
	}
	cf.loading = true
	gen := cf.gen
	svc := y.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ytRequestTimeout)
		page, err := svc.Comments(ctx, tok)
		cancel()
		a.post(func() {
			if a.yt != y || y.player != yp || cf.gen != gen {
				return
			}
			cf.loading = false
			cf.loaded = true
			if err != nil {
				cf.err = err.Error()
				return
			}
			if page.TotalText != "" {
				cf.total = page.TotalText
			}
			added := cf.appendUnique(page.Items)
			cf.cont = page.Continuation
			cf.hasMore = page.HasMore && page.Continuation != "" && added > 0
		})
	}()
}

func (a *app) ytToggleReplies(yp *ytPlayer, cm yt.Comment) {
	if yp == nil || yp.comments == nil || cm.ReplyToken == "" {
		return
	}
	th := yp.comments.threads[cm.ID]
	if th == nil {
		th = &ytReplyThread{seen: map[string]bool{}, cont: cm.ReplyToken, hasMore: true}
		yp.comments.threads[cm.ID] = th
	}
	th.open = !th.open
	if th.open && !th.loaded {
		a.ytLoadReplies(yp, th)
	}
}

// ytLoadReplies loads th's next page of replies.
func (a *app) ytLoadReplies(yp *ytPlayer, th *ytReplyThread) {
	y := a.yt
	if y == nil || y.svc == nil || th.loading || th.cont == "" {
		return
	}
	th.loading = true
	th.err = ""
	th.gen++
	gen := th.gen
	tok := th.cont
	svc := y.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ytRequestTimeout)
		page, err := svc.Comments(ctx, tok)
		cancel()
		a.post(func() {
			if a.yt != y || y.player != yp || th.gen != gen {
				return
			}
			th.loading = false
			th.loaded = true
			if err != nil {
				th.err = err.Error()
				return
			}
			for _, it := range page.Items {
				if !th.seen[it.ID] {
					th.seen[it.ID] = true
					th.items = append(th.items, it)
				}
			}
			th.cont = page.Continuation
			th.hasMore = page.HasMore && page.Continuation != ""
		})
	}()
}

func (a *app) ytToggleLike(yp *ytPlayer) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.likeBusy {
		return
	}
	if !y.signedIn {
		a.ytOpenLogin()
		return
	}
	want := !yp.detail.Liked
	yp.likeBusy = true
	vid := yp.video.ID
	svc := y.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		err := svc.SetLiked(ctx, vid, want)
		cancel()
		a.post(func() {
			yp.likeBusy = false
			if err != nil {
				a.toast = "操作失败：" + err.Error()
				return
			}
			yp.detail.Liked = want
			a.toast = onOff(want, "已点赞", "已取消点赞")
		})
	}()
}

func (a *app) ytToggleSubscribe(yp *ytPlayer) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.subBusy || yp.detail.ChannelID == "" {
		return
	}
	if !y.signedIn {
		a.ytOpenLogin()
		return
	}
	want := !yp.detail.Subscribed
	yp.subBusy = true
	cid := yp.detail.ChannelID
	svc := y.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		err := svc.SetSubscribed(ctx, cid, want)
		cancel()
		a.post(func() {
			yp.subBusy = false
			if err != nil {
				a.toast = "订阅操作失败：" + err.Error()
				return
			}
			yp.detail.Subscribed = want
			a.toast = onOff(want, "已订阅频道", "已取消订阅")
		})
	}()
}

func (a *app) ytAddToWatchLater(yp *ytPlayer) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.laterBusy {
		return
	}
	if !y.signedIn {
		a.ytOpenLogin()
		return
	}
	yp.laterBusy = true
	vid := yp.video.ID
	svc := y.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		err := svc.AddToWatchLater(ctx, vid)
		cancel()
		a.post(func() {
			yp.laterBusy = false
			if err != nil {
				a.toast = "加入稍后观看失败：" + err.Error()
				return
			}
			a.toast = "已加入稍后观看"
		})
	}()
}

func ytActiveCue(cues []yt.SubtitleCue, at time.Duration) (yt.SubtitleCue, bool) {
	if len(cues) == 0 {
		return yt.SubtitleCue{}, false
	}
	lo, hi := 0, len(cues)-1
	for lo <= hi {
		mid := (lo + hi) / 2
		c := cues[mid]
		if at < c.Start {
			hi = mid - 1
		} else if at > c.End {
			lo = mid + 1
		} else {
			return c, true
		}
	}
	return yt.SubtitleCue{}, false
}

// --- 16:9 YouTube Watch Page UI ---

func (a *app) ytPlayerView(c *ui.Context, y *ytApp, p *ytPage) {
	yp := y.player
	if yp == nil {
		return
	}
	winW, winH := a.roomSize(c)
	// 剧场 gives the video the whole width: the side panel waits for 展开栏 (#130).
	if !yp.drawerInit {
		yp.drawerOpen = yp.drawerFull.start(a.theater, winW >= biliDrawerDefaultMinW)
		yp.drawerInit = true
	}
	yp.drawerFull.follow(a.theater, &yp.drawerOpen)

	below := a.commentsBelow && yp.drawerOpen // 互动面板位置 下方: the panel under the video (#325)
	if a.theater && below {
		a.theaterBelow(c, "yt-theater-below", func() { a.ytStage(c, y, yp) }, func() { a.ytDrawer(c, y, yp, winW-32) })
		return
	}
	if a.theater {
		ui.Row(c.Key("yt-player-row")).Grow(1).AlignItems(ui.Stretch).Children(func() {
			a.ytStage(c, y, yp)
			if yp.drawerOpen {
				a.theaterSide(c, "yt-theater-drawer", sideW(winW), func() { a.ytDrawer(c, y, yp, sideW(winW)) })
			}
		})
		return
	}

	inset := biliPageInset(winW)
	watchMain := func() {
		ui.Column(c.Key("yt-watch-main")).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.ytWatchHeader(c, yp)
			a.ytStage(c, y, yp)
			a.ytWatchFoot(c, yp, winH)
		})
	}
	if below {
		ui.Column(c.Key("yt-player-below")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Children(func() {
			a.belowSplit(c, "yt-below", 360, watchMain, func() { a.ytDrawer(c, y, yp, winW-2*inset) })
		})
		return
	}
	ui.Row(c.Key("yt-player-row")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Gap(18).AlignItems(ui.Stretch).Children(func() {
		watchMain()
		if yp.drawerOpen {
			a.ytDrawer(c, y, yp, sideW(winW))
		}
	})
}

func (a *app) ytStage(c *ui.Context, y *ytApp, yp *ytPlayer) {
	radius := float32(10)
	if a.theater && !yp.drawerOpen {
		radius = 0
	}
	box := ui.Box(c.Key("yt-stage")).Grow(1).MinHeight(280).Radius(radius).Clip().Background(ui.RGB(0, 0, 0))
	a.coverMenu(box, y.img, ytFirstNonEmpty(yp.detail.Cover, yp.video.Cover), "YouTube", yp.video.Title, yp.video.ID)
	if nativePlayer(yp.pl.vp) {
		box.Background(ui.Color{})
	}

	box.Children(func() {
		picture := ui.Box(c.Key("yt-picture")).Absolute().Top(0).Left(0).Right(0).Bottom(0).HandleInput(a.videoInput(a.ytTogglePlay))

		bounds := box.Bounds()
		now := c.Now()
		px, py, over := box.PointerPosition()
		overBar := over && bounds.H > 0 && py >= bounds.H-72
		overOverlay := over && !a.clear && yp.hud.overlayHovered
		pinned := yp.paused || yp.dragging || yp.errMsg != "" ||
			yp.qualityOpen || yp.speedOpen || yp.volumeOpen || yp.subtitleOpen || yp.audioOpen || overBar || overOverlay
		wantControls, hideIn := yp.hud.want(now, px, py, over, pinned)
		if hideIn > 0 {
			c.After(hideIn)
		}
		alpha := box.AnimateTo("yt-controls-alpha", onOff(wantControls, float32(1), float32(0)), ui.Animation{Duration: 200 * time.Millisecond})
		if !wantControls {
			box.Cursor(ui.CursorNone)
			picture.Cursor(ui.CursorNone)
		}

		picture.Children(func() {
			if yp.pl.vp != nil {
				a.mainVideo.video(c, yp.pl.vp, false, ui.Element{}, radius).Fill().Fit(ui.Contain)
			}
			if !videoPictureReady(yp.pl.vp) && y != nil && y.img != nil && yp.video.Cover != "" {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGB(0, 0, 0)).PassThrough().Children(func() {
					if bmp := y.img.get(yp.video.Cover); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain).PassThrough()
					}
				})
			}
			if yp.paused && yp.pl.vp != nil && yp.errMsg == "" {
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
					ui.Icon(c, iconPlay).Size(60, 60).TextColor(white).Opacity(0.85)
				})
			}
		})

		at := yp.at()
		dur := yp.duration()
		if yp.pl.vp != nil && yp.errMsg == "" {
			if err := yp.pl.vp.Err(); err != nil && !errors.Is(err, io.EOF) {
				if !a.ytRetrySDR(yp, yp.streamItag, at, err) &&
					!a.ytRetryWithoutAV1(yp, yp.streamAV1 && !videoPictureReady(yp.pl.vp), at) {
					yp.errMsg = err.Error()
					yp.releasePlayer()
				}
			}
		}
		a.ytUpdatePlayback(yp, at, dur)

		// Native bilingual / Chinese subtitle overlay or AI real-time subtitle above HUD.
		bottomOffset := float32(20)
		if alpha > 0.05 {
			bottomOffset = 74
		}
		hasNative := !a.subtitlesOff && yp.activeSubIdx >= 0 && (yp.subLoading || len(yp.subCues) > 0)
		if !a.syncAndDrawAISubtitle(c, "yt", yp.aiSubSource(), at, yp.paused, hasNative, bottomOffset, bounds.H) {
			if !a.clear && hasNative {
				if cue, ok := ytActiveCue(yp.subCues, at); ok {
					ui.Column(c.Key("yt-sub-overlay")).Absolute().Left(32).Right(32).Bottom(bottomOffset).
						AlignItems(ui.Center).PassThrough().ZIndex(12).Children(func() {
						size := a.subtitleFont(bounds.H)
						ui.Column(c).Padding(size*0.38, size*0.85).Gap(3).Radius(8).AlignItems(ui.Center).
							Background(ui.RGBA(0, 0, 0, 0.72)).PassThrough().Children(func() {
							if cue.Translated != "" && cue.Translated != cue.Text {
								ui.Text(c, tl(cue.Translated)).FontSize(size).FontWeight(600).TextColor(white)
								if yp.subBilingual { // the original, smaller under it
									ui.Text(c, tl(cue.Text)).FontSize(size * 0.78).TextColor(ui.RGBA(255, 255, 255, 0.78))
								}
							} else {
								ui.Text(c, tl(cue.Text)).FontSize(size).FontWeight(500).TextColor(white)
							}
						})
					})
				}
			}
		}

		// Loading / Error overlay.
		if yp.seekWait.spinning(c, yp.pl.vp != nil && !yp.paused && !yp.finished, at) {
			seekSpinner(c, "yt-seek-wait")
		}
		yp.pl.logShown("youtube", yp.video.ID, yp.errMsg)
		if yp.loading {
			ui.Column(c.Key("yt-loading")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(8).
				Background(ui.RGBA(0, 0, 0, 0.45)).ZIndex(14).Children(func() {
				if yp.adWait > 0 && yp.adWaitFrom.IsZero() {
					yp.adWaitFrom = now
				}
				left := yp.adWait - now.Sub(yp.adWaitFrom)
				if yp.adWait <= 0 || left <= 0 {
					ui.Text(c, tl(ytFirstNonEmpty(yp.status, "正在载入…"))).FontSize(13.5).FontWeight(500).TextColor(white)
					return
				}
				secs := int(math.Ceil(left.Seconds()))
				c.After(left - time.Duration(secs-1)*time.Second) // the next whole second
				ui.Text(c, tl(fmt.Sprintf("前贴片广告已跳过，YouTube 要求再等 %d 秒才给正片", secs))).FontSize(13.5).FontWeight(500).TextColor(white)
				const trackW = float32(220)
				done := float32(yp.adWait-left) / float32(yp.adWait)
				ui.Box(c.Key("yt-ad-wait")).Width(trackW).Height(4).Radius(2).Clip().Background(ui.RGBA(255, 255, 255, 0.22)).Children(func() {
					ui.Box(c).Width(trackW * min(1, max(0, done))).Height(4).Radius(2).Background(pal.accent)
				})
			})
		} else if yp.errMsg != "" {
			ui.Column(c.Key("yt-err")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(12).PaddingX(24).
				Background(ui.RGBA(0, 0, 0, 0.72)).ZIndex(14).Children(func() {
				ui.Text(c, tl(yp.errMsg)).FontSize(13.5).TextColor(white).MaxLines(4)
				if yp.errHint != "" {
					ui.Text(c, tl(yp.errHint)).FontSize(13.5).TextColor(white).MaxLines(4)
				}
				ui.Row(c).Gap(10).Children(func() {
					if yp.signIn && ui.Button(c.Key("yt-verify"), tl("登录验证")).Clicked() {
						a.ytOpenVerify(yp)
					}
					if ui.Button(c.Key("yt-retry"), tl("重试")).Clicked() {
						a.ytLoadWatchAndPlay(yp, yp.resume)
					}
					if ui.Button(c.Key("yt-open-ext"), tl("在浏览器打开")).Clicked() {
						u := "https://www.youtube.com/watch?v=" + yp.video.ID
						go func() { _ = openExternalBrowser(u) }()
					}
				})
			})
		}

		// 网页全屏 draws no top bar: the stage's top edge moves the window,
		// as the title row over it does when it shows (#31).
		drags := a.theater && !a.fullScreen()
		if drags {
			ui.Box(c.Key("yt-theater-drag")).Absolute().Top(0).Left(0).Right(0).Height(theaterDragH).DragWindow()
		}

		// Bottom playback HUD + Popovers. 清屏 hides the title, not the bar the
		// pointer brings back, as in the other players (#318).
		if alpha > 0.01 {
			if a.theater && !a.clear {
				padL, padR := a.windowButtonsInset(c, 12)
				top := ui.Row(c.Key("yt-theater-top")).Absolute().Top(12).Left(padL).Right(padR).Gap(8).AlignItems(ui.Center).
					Opacity(alpha).ZIndex(16)
				if drags {
					top.DragWindow()
				}
				top.Children(func() {
					if iconButton(c.Key("yt-theater-back"), iconBack, 18, white, "退出剧场模式").Clicked() {
						a.toggleTheater()
					}
					ui.Text(c, tl(ytFirstNonEmpty(yp.detail.Title, yp.video.Title))).FontSize(14).FontWeight(600).TextColor(white).SingleLine().MaxWidth(480).Shrink(1).MinWidth(0)
				})
			}
			a.ytControlsBar(c, yp, at, dur, alpha)
		}
		if !a.clear && yp.pl.vp != nil {
			a.miniProgress(c, "yt-mini-progress", yp.at, dur, !yp.paused, alpha, pal.accent)
		}
		yp.hud.overlayHovered = a.ytStagePopovers(c, yp)
		if !a.clear {
			a.ytSponsorOverlay(c, yp, at, alpha > 0.05)
		}
		a.boostBadge(c)
		a.stageIndicator(c)
		a.drawStageClock(c, a.fullScreen(), alpha)
	})
}

func (a *app) ytControlsBar(c *ui.Context, yp *ytPlayer, at, dur time.Duration, alpha float32) {
	ui.Column(c.Key("yt-hud")).Absolute().Left(0).Right(0).Bottom(0).Padding(22, 14, 10, 14).Gap(6).
		Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.82), 180).Opacity(alpha).ZIndex(16).Children(func() {
		if a.mode == modeYouTube && yp.session != nil && !yp.isLive() && yp.video.ID != "" && a.digestShortcut(c) {
			yp.subtitleOpen = false
			a.openYTDigest("video-digest", yp)
		}
		// Scrubber bar with chapter markers.
		frac := float32(0)
		if yp.dragging {
			frac = yp.dragAt
		} else if dur > 0 {
			frac = float32(min(1, max(0, float64(at)/float64(dur))))
		}
		bar := ui.Box(c.Key("yt-scrub")).FillWidth().Height(14).Cursor(ui.CursorPointer).Label(tl("进度"))
		w := bar.Bounds().W
		bar.HandleInput(func(ev ui.InputEvent) bool {
			if w <= 0 || dur <= 0 || yp.pl.vp == nil {
				return false
			}
			f := min(1, max(0, ev.X/w))
			switch ev.Kind {
			case ui.InputPointerDown:
				if ev.Button == 0 {
					yp.dragging = true
					yp.dragAt = f
					return true
				}
			case ui.InputPointerMove:
				if yp.dragging {
					yp.dragAt = f
					return true
				}
			case ui.InputPointerUp:
				if yp.dragging {
					yp.dragging = false
					if !ev.Canceled {
						yp.jump(time.Duration(float64(dur) * float64(f)))
						a.ytCheckpoint()
					}
					return true
				}
			}
			return false
		})
		marks := a.ytSponsorMarks(yp, dur)
		bar.Children(func() {
			ui.Box(c).Absolute().Left(0).Right(0).Top(5).Height(4).Radius(2).Background(ui.RGBA(255, 255, 255, 0.25))
			if w > 0 {
				ytDrawSponsorMarks(c, marks, w, 5, 4)
				fillW := w * frac
				ui.Box(c).Absolute().Left(0).Top(5).Width(fillW).Height(4).Radius(2).Background(pal.accent)
				// Chapter divider ticks.
				if dur > 0 && len(yp.detail.Chapters) > 1 {
					totalSec := dur.Seconds()
					for _, ch := range yp.detail.Chapters {
						if ch.StartSec <= 0 || float64(ch.StartSec) >= totalSec {
							continue
						}
						tx := float32(float64(ch.StartSec)/totalSec) * w
						ui.Box(c).Absolute().Left(tx).Top(4).Width(2).Height(6).Background(ui.RGBA(0, 0, 0, 0.65))
					}
				}
				ui.Box(c).Absolute().Left(max(0, fillW-6)).Top(1).Size(12, 12).Radius(6).Background(white)
			}
			if px, _, over := bar.PointerPosition(); (over || yp.dragging) && dur > 0 && w > 0 {
				pointer := min(1, max(0, px/w))
				if yp.dragging {
					pointer = yp.dragAt
				}
				hoverAt := time.Duration(float64(dur) * float64(pointer))
				text := formatClock(hoverAt)
				if name := sponsorMarkAt(marks, pointer, w); name != "" {
					text += " · " + tl(name)
				}
				if ch := ytCurrentChapter(yp.detail.Chapters, int(hoverAt.Seconds())); ch != "" {
					text += " · " + ch
				}
				var fr *media.Frames
				if yp.session != nil && !a.pipOn {
					fr = yp.session.Frames
				}
				seekTip(c, a.yt.img, fr, w, pointer, hoverAt, text)
			}
		})

		// Controls row.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			playIcon := onOff(yp.paused, iconPlay, iconPause)
			if iconButton(c.Key("yt-play-btn"), playIcon, 18, white, "播放/暂停").Clicked() {
				a.ytTogglePlay()
			}
			ui.Text(c, fmt.Sprintf("%s / %s", formatClock(at), formatClock(dur))).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.9)).SingleLine()
			if len(yp.detail.Chapters) > 0 {
				if curCh := ytCurrentChapter(yp.detail.Chapters, int(at.Seconds())); curCh != "" {
					ui.Text(c, tl("· "+curCh)).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.72)).SingleLine().MaxWidth(240)
				}
			}
			// 外部播放 shows only where the row has room for it beside all
			// the rest: what this took in the last layout, more the button's
			// own width then, with the least room bars keep between.
			room := ui.Box(c.Key("yt-bar-room")).Grow(1).Bounds().W
			yp.extShown = room+onOff(yp.extShown, float32(ytExtWidth), 0) >= ytExtWidth+8

			// Subtitles button (always shown so AI real-time subtitles are reachable even without CC tracks).
			subLbl := "字幕"
			subActive := a.aiSub.on || (yp.activeSubIdx >= 0 && !a.subtitlesOff)
			if a.aiSub.on {
				subLbl = "AI 字幕"
			} else if yp.activeSubIdx >= 0 && yp.activeSubIdx < len(yp.subtitles) {
				subLbl = "CC " + yp.subtitles[yp.activeSubIdx].Lang
			}
			if ytHudPill(c, "yt-sub-btn", subLbl, subActive) {
				yp.subtitleOpen = !yp.subtitleOpen
				yp.audioOpen, yp.qualityOpen, yp.speedOpen, yp.volumeOpen = false, false, false, false
			}

			// Audio track button (shown for multi-language non-live videos).
			if !yp.isLive() && len(yp.audioTracks) >= 2 {
				if ytHudPill(c, "yt-aud-btn", "音轨", yp.audioOpen) {
					yp.audioOpen = !yp.audioOpen
					yp.subtitleOpen, yp.qualityOpen, yp.speedOpen, yp.volumeOpen = false, false, false, false
				}
			}

			// Quality button.
			qLbl := yt.QualityLabel(yp.curHeight, yp.curFPS)
			if ytHudPill(c, "yt-q-btn", qLbl, yp.qualityOpen) {
				yp.qualityOpen = !yp.qualityOpen
				yp.audioOpen, yp.speedOpen, yp.volumeOpen, yp.subtitleOpen = false, false, false, false
			}

			// Speed button.
			sp := a.speedOf(modeYouTube)
			sLbl := "倍速"
			if math.Abs(sp-1) > 0.01 {
				sLbl = fmt.Sprintf("%gx", sp)
			}
			if ytHudPill(c, "yt-sp-btn", sLbl, yp.speedOpen) {
				yp.speedOpen = !yp.speedOpen
				yp.audioOpen, yp.qualityOpen, yp.volumeOpen, yp.subtitleOpen = false, false, false, false
			}

			// Volume button.
			volIcon := onOff(a.muted || a.volume <= 0.01, iconMuted, iconVolume)
			if iconButton(c.Key("yt-vol-btn"), volIcon, 17, white, "音量").HandleInput(a.volumeWheel(a.nudgeVolume)).Clicked() {
				yp.volumeOpen = !yp.volumeOpen
				yp.audioOpen, yp.qualityOpen, yp.speedOpen, yp.subtitleOpen = false, false, false, false
			}

			// Theater / Fullscreen buttons.
			if ytHudPill(c, "yt-theater-btn", onOff(a.theater, "退出剧场", "剧场"), a.theater) {
				a.toggleTheater()
			}
			if a.theater && ytHudPill(c, "yt-drawer-btn", onOff(yp.drawerOpen, "收起栏", "展开栏"), yp.drawerOpen) {
				yp.drawerOpen = !yp.drawerOpen
			}
			if yp.extShown {
				a.extPlayerButton(c, "yt-ext", a.ytHandoff)
			}
			a.splitButton(c)
			a.rotateVideoButton(c)
			if iconButton(c.Key("yt-fs-btn"), onOff(a.fullScreen(), iconShrink, iconExpand), 16, white, "全屏").Clicked() {
				a.toggleFullScreen()
			}
		})
	})
}

// ytExtWidth is what 外部播放 takes of the controls row: the button and the
// gap before it.
const ytExtWidth = 32 + 8

func ytHudPill(c *ui.Context, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(9).Radius(6).Center().FocusRing(false).Label(tl(label))
	bg := ui.RGBA(255, 255, 255, 0.12)
	if active {
		bg = pal.accent.Alpha(0.85)
	} else if btn.Hovered() {
		bg = ui.RGBA(255, 255, 255, 0.22)
	}
	btn.Background(bg).Children(func() {
		ui.Text(c, tl(label)).FontSize(12).FontWeight(600).TextColor(white).SingleLine()
	})
	return btn.Clicked()
}

func ytCurrentChapter(chaps []yt.Chapter, sec int) string {
	cur := ""
	for _, ch := range chaps {
		if ch.StartSec <= sec {
			cur = ch.Title
		} else {
			break
		}
	}
	return cur
}

func (a *app) ytStagePopovers(c *ui.Context, yp *ytPlayer) bool {
	hovered := false
	if yp.qualityOpen {
		pop := ui.Column(c.Key("yt-q-pop")).Absolute().Right(120).Bottom(62).Width(120).Padding(6).Gap(3).Radius(10).
			Background(ui.RGBA(20, 22, 28, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.12)).ZIndex(24)
		if pop.Hovered() {
			hovered = true
		}
		pop.Children(func() {
			addOpt := func(h int, lbl string) {
				on := (h == 0 && yp.wantHeight == 0) || (h > 0 && yp.wantHeight == h)
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("ytq:%d", h))).Height(28).PaddingX(10).Radius(6).
					Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(tl(lbl))
				if on {
					btn.Background(pal.accent.Alpha(0.25))
				} else if btn.Hovered() {
					btn.Background(ui.RGBA(255, 255, 255, 0.10))
				}
				btn.Children(func() {
					ui.Text(c, tl(lbl)).FontSize(12.5).FontWeight(onOff(on, 600, 400)).TextColor(onOff(on, pal.accent, white)).SingleLine()
				})
				if btn.Clicked() {
					yp.qualityOpen = false
					a.ytSetQuality(h)
				}
			}
			if yp.wantHeight > 0 && yp.curHeight > 0 && !slices.Contains(yp.heights, yp.wantHeight) {
				note := "本片没有 " + yt.QualityLabel(yp.wantHeight, 0) + "，已回退到 " + yt.QualityLabel(yp.curHeight, 0)
				if slices.Contains(yp.av1Heights, yp.wantHeight) {
					note = "本机不能硬解 AV1，" + yt.QualityLabel(yp.wantHeight, 0) + " 已回退到 " + yt.QualityLabel(yp.curHeight, 0)
				}
				ui.Text(c, tl(note)).FontSize(11).TextColor(ui.RGBA(255, 255, 255, 0.6)).Padding(4, 10, 4, 10)
			}
			addOpt(0, "自动")
			for _, h := range yp.heights {
				addOpt(h, yt.QualityLabel(h, 0))
			}
			if len(yp.av1Heights) > 0 {
				ui.Text(c, tl(yt.QualityLabel(yp.av1Heights[0], 0)+" 需要 AV1 硬解："+ytAV1Requirement())).
					FontSize(11).TextColor(ui.RGBA(255, 255, 255, 0.6)).Padding(4, 10, 4, 10)
				if runtime.GOOS == "windows" {
					btn := ui.ButtonBase(c.Key("ytq:av1-store")).Height(28).PaddingX(10).Radius(6).
						Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(tl("安装 AV1 扩展"))
					if btn.Hovered() {
						btn.Background(ui.RGBA(255, 255, 255, 0.10))
					}
					btn.Children(func() {
						ui.Text(c, tl("安装 AV1 扩展")).FontSize(12.5).TextColor(pal.accent).SingleLine()
					})
					if btn.Clicked() {
						yp.qualityOpen = false
						_ = openExternalBrowser(av1StoreURL)
					}
				}
			}
		})
	}
	if yp.speedOpen {
		pop := ui.Column(c.Key("yt-sp-pop")).Absolute().Right(80).Bottom(62).Width(92).Padding(6).Gap(3).Radius(10).
			Background(ui.RGBA(20, 22, 28, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.12)).ZIndex(24)
		if pop.Hovered() {
			hovered = true
		}
		pop.Children(func() {
			for _, sp := range speeds {
				on := math.Abs(a.speedOf(modeYouTube)-sp) < 0.01
				lbl := fmt.Sprintf("%gx", sp)
				btn := ui.ButtonBase(c.Key("ytsp:" + lbl)).Height(28).PaddingX(10).Radius(6).Center().FocusRing(false).Label(tl(lbl))
				if on {
					btn.Background(pal.accent.Alpha(0.25))
				} else if btn.Hovered() {
					btn.Background(ui.RGBA(255, 255, 255, 0.10))
				}
				btn.Children(func() {
					ui.Text(c, tl(lbl)).FontSize(12.5).FontWeight(onOff(on, 600, 400)).TextColor(onOff(on, pal.accent, white))
				})
				if btn.Clicked() {
					yp.speedOpen = false
					a.setSpeed(modeYouTube, sp)
				}
			}
		})
	}
	if yp.subtitleOpen {
		key := yp.aiSubKey()
		pop := ui.Column(c.Key("yt-sub-pop")).Absolute().Right(170).Bottom(62).Width(210).Padding(6).Gap(3).Radius(10).
			Background(ui.RGBA(20, 22, 28, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.12)).ZIndex(24)
		if pop.Hovered() {
			hovered = true
		}
		pop.Children(func() {
			// Off option + bilingual toggle
			offOn := !a.aiSub.on && yp.activeSubIdx < 0
			offBtn := ui.ButtonBase(c.Key("ytsub:off")).Height(28).PaddingX(10).Radius(6).Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(tl("关闭字幕"))
			if offOn {
				offBtn.Background(pal.accent.Alpha(0.25))
			} else if offBtn.Hovered() {
				offBtn.Background(ui.RGBA(255, 255, 255, 0.10))
			}
			offBtn.Children(func() {
				ui.Text(c, tl("关闭字幕")).FontSize(12.5).TextColor(onOff(offOn, pal.accent, white))
			})
			if offBtn.Clicked() {
				a.setAISubEnabled(false)
				a.ytSelectSubtitle(yp, -1)
			}

			if len(yp.subtitles) > 0 {
				biBtn := ui.ButtonBase(c.Key("ytsub:bi")).Height(28).PaddingX(10).Radius(6).Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(tl("双语显示"))
				if biBtn.Hovered() {
					biBtn.Background(ui.RGBA(255, 255, 255, 0.10))
				}
				biBtn.Children(func() {
					ui.Text(c, tl(onOff(yp.subBilingual, "✓ 中英双语字幕", "  仅显示译文"))).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.85))
				})
				if biBtn.Clicked() {
					yp.subBilingual = !yp.subBilingual
				}

				ui.Box(c).FillWidth().Height(1).Background(ui.RGBA(255, 255, 255, 0.12))
				for i, tr := range yp.subtitles[:min(10, len(yp.subtitles))] {
					on := !a.aiSub.on && yp.activeSubIdx == i
					lbl := tr.Name
					if tr.Auto {
						lbl += " (自动)"
					}
					btn := ui.ButtonBase(c.Key(fmt.Sprintf("ytsub:%d", i))).Height(28).PaddingX(10).Radius(6).Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(tl(lbl))
					if on {
						btn.Background(pal.accent.Alpha(0.25))
					} else if btn.Hovered() {
						btn.Background(ui.RGBA(255, 255, 255, 0.10))
					}
					btn.Children(func() {
						ui.Text(c, tl(lbl)).FontSize(12).TextColor(onOff(on, pal.accent, white)).SingleLine()
					})
					if btn.Clicked() {
						a.preferNativeSubtitles(key)
						a.ytSelectSubtitle(yp, i)
					}
				}
			}
			if a.mode == modeYouTube && a.yt != nil && a.yt.player == yp && yp.session != nil && !yp.isLive() {
				if id := a.transcriptMenu(c); id != "" {
					yp.subtitleOpen = false
					a.openYTDigest(id, yp)
				}
			}
			a.aiSubMenuItems(c, "yt-sub", func() { yp.subtitleOpen = false }, func() { a.ytSelectSubtitle(yp, -1) })
			a.subtitleSizeRow(c, "ytsub-size")
		})
	}
	if yp.audioOpen {
		pop := ui.Column(c.Key("yt-aud-pop")).Absolute().Right(145).Bottom(62).Width(220).Padding(6).Gap(3).Radius(10).
			Background(ui.RGBA(20, 22, 28, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.12)).ZIndex(24)
		if pop.Hovered() {
			hovered = true
		}
		activeID := yp.wantAudioTrackID
		if activeID == "" {
			activeID = yp.curAudioTrackID
		}
		pop.Children(func() {
			for _, tr := range yp.audioTracks {
				on := tr.ID != "" && tr.ID == activeID
				lbl := ytAudioTrackLabel(tr)
				btn := ui.ButtonBase(c.Key("ytaud:" + tr.ID)).Height(28).PaddingX(10).Radius(6).
					Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(tl(lbl))
				if on {
					btn.Background(pal.accent.Alpha(0.25))
				} else if btn.Hovered() {
					btn.Background(ui.RGBA(255, 255, 255, 0.10))
				}
				btn.Children(func() {
					ui.Text(c, tl(lbl)).FontSize(12.5).FontWeight(onOff(on, 600, 400)).TextColor(onOff(on, pal.accent, white)).SingleLine()
				})
				if btn.Clicked() {
					a.ytSetAudioTrack(tr.ID)
				}
			}
		})
	}
	if yp.volumeOpen {
		pop := ui.Column(c.Key("yt-vol-pop")).Absolute().Right(52).Bottom(62).Width(144).Padding(10).Gap(8).Radius(10).
			Background(ui.RGBA(20, 22, 28, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.12)).ZIndex(24).
			HandleInput(a.volumePanelWheel(a.nudgeVolume))
		if pop.Hovered() {
			hovered = true
		}
		pop.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("音量 %d%%", int(math.Round(a.loudness()*100))))).FontSize(12).TextColor(white).Grow(1)
				if ui.Button(c.Key("yt-mute-toggle"), tl(onOff(a.muted, "取消静音", "静音"))).Clicked() {
					if a.volume == 0 && a.muted {
						a.volume = 0.5
					}
					a.setVolume(a.volume, !a.muted)
				}
			})
			vol := a.volume
			if a.muted {
				vol = 0
			}
			const knob, track = 12, 4
			sl := ui.SliderBase(c.Key("yt-vol-slider"), &vol, 0, a.maxVolume()).FillWidth().Height(knob + 8).PaddingX(knob / 2).Step(0.01).
				FocusRing(false).Label(tl("音量大小"))
			if sl.Changed() {
				a.setVolume(vol, vol <= 0.001)
			}
			accent := pal.accent
			sl.Draw(func(p *ui.Painter, r ui.Rect) {
				left, right := r.X+knob/2, r.X+r.W-knob/2
				y := r.Y + (r.H-track)/2
				x := left + (right-left)*float32(vol/a.maxVolume())
				p.Fill(ui.Rect{X: left - track/2, Y: y, W: right - left + track, H: track}, ui.RGBA(255, 255, 255, 0.22), track/2)
				p.Fill(ui.Rect{X: left - track/2, Y: y, W: x - left + track/2, H: track}, accent, track/2)
				p.Fill(ui.Rect{X: x - knob/2, Y: r.Y + (r.H-knob)/2, W: knob, H: knob}, white, knob/2)
			})
		})
	}
	return hovered
}

// watchFootMaxHeight is how tall what reads under a player's stage, its
// description and buttons, grows in a window winH tall, B 站's and
// YouTube's: a long description, opened, scrolls there rather than crushing
// the stage.
func watchFootMaxHeight(winH float32, descOpen bool) float32 {
	if winH <= 0 {
		if descOpen {
			return 320
		}
		return 220
	}
	avail := max(float32(360), winH-76)
	if descOpen {
		return min(float32(400), max(float32(220), avail*0.45))
	}
	return min(float32(260), max(float32(170), avail*0.34))
}

// watchDesc is the description under a watch page's stage: two lines until
// 展开 opens the rest, its text selectable to copy (#215). text draws it at
// lines, 0 for all, and returns its paragraph; more, if not nil, draws what
// only the opened description shows. 展开 shows only while there is more.
func watchDesc(c *ui.Context, key string, open *bool, scroll *ui.ScrollState, text func(lines int) ui.Element, more func()) {
	ui.Column(c.Key(key)).FillWidth().AlignItems(ui.Stretch).Gap(2).Label(tl("简介")).Children(func() {
		cut := false
		if text != nil {
			cut = text(onOff(*open, 0, 2)).Truncated()
		}
		if *open && more != nil {
			more()
		}
		if (*open || cut || more != nil) && biliTextButton(c, key+":toggle", onOff(*open, "收起", "展开")) {
			*open = !*open
			scroll.Y = 0
		}
	})
}

// descRuns is a B 站 or YouTube description at lines: its links open where
// they point, as a comment's.
func (a *app) descRuns(c *ui.Context, desc string, lines int) ui.Element {
	if biliLinkPattern.MatchString(desc) {
		return a.biliCommentRuns(c, nil, bili.Comment{Content: desc}, 13, lines)
	}
	return ui.Text(c, tl(desc)).FontSize(13).TextColor(pal.muted).MaxLines(lines).Selectable()
}

// ytWatchHeader is the title over the stage and how the video has done, as
// B 站's (biliWatchHeader).
func (a *app) ytWatchHeader(c *ui.Context, yp *ytPlayer) {
	ui.Column(c.Key("yt-watch-head")).Padding(0, 2, 10, 2).Gap(5).Children(func() {
		ui.Text(c, tl(ytFirstNonEmpty(yp.detail.Title, yp.video.Title, yp.video.ID))).FontSize(18.5).FontWeight(700).
			TextColor(pal.strong).SingleLine()
		ui.Row(c).Gap(14).AlignItems(ui.Center).Children(func() {
			if v := ytFirstNonEmpty(yp.detail.ViewText, yp.video.ViewText); v != "" {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconPlay).Size(10, 10).TextColor(pal.faint)
					ui.Text(c, tl(v)).FontSize(12).TextColor(pal.faint).SingleLine()
				})
			}
			if p := ytFirstNonEmpty(yp.detail.PublishText, yp.video.PublishText); p != "" {
				ui.Text(c, tl(p)).FontSize(12).TextColor(pal.faint).SingleLine()
			}
		})
	})
}

// ytWatchFoot reads under the stage as B 站's does (biliWatchToolbarAndDesc):
// what the video is about, then what to do with it. A long description,
// opened, scrolls in the room watchFootMaxHeight leaves.
func (a *app) ytWatchFoot(c *ui.Context, yp *ytPlayer, winH float32) {
	shrink := onOff[float32](a.commentsBelow && yp.drawerOpen, 1, 0) // over the panel, it gives the video room and scrolls (#325)
	ui.Scroll(c.Key("yt-below-stage:"+yp.video.ID)).MaxHeight(watchFootMaxHeight(winH, yp.descOpen)).Shrink(shrink).MinHeight(0).FillWidth().
		AlignItems(ui.Stretch).Padding(16, 2, 0, 2).Gap(14).TrackScroll(&yp.belowScroll).Children(func() {
		if desc := strings.TrimSpace(yp.detail.FullDescription); desc != "" {
			watchDesc(c, "yt-desc", &yp.descOpen, &yp.belowScroll, func(lines int) ui.Element { return a.descRuns(c, desc, lines) }, nil)
		}
		ui.Row(c.Key("yt-watch-actions")).Gap(4).AlignItems(ui.Center).Children(func() {
			if watchStat(c, "yt-act-like", onOff(yp.detail.Liked, iconThumbFill, iconThumb), "点赞",
				ytFirstNonEmpty(yp.detail.LikesText, "点赞"), yp.detail.Liked, yp.likeBusy).Clicked() {
				a.ytToggleLike(yp)
			}
			ui.Box(c).Width(1).Height(22).Margin(0, 8).Background(pal.hairline)
			if watchQuiet(c, "yt-act-later", iconLater, "稍后观看").Clicked() {
				a.ytAddToWatchLater(yp)
			}
			if watchQuiet(c, "yt-act-download", iconDownload, onOff(a.yt.downloading(yp.video.ID), "下载中…", "下载")).Clicked() {
				a.ytChooseDownload(yp)
			}
			if cover := ytFirstNonEmpty(yp.detail.Cover, yp.video.Cover); cover != "" && watchQuiet(c, "yt-act-cover", iconImage, "下载封面").Clicked() {
				a.downloadCover(cover, "YouTube", yp.video.Title, yp.video.ID, a.yt.img.fetch)
			}
			if watchQuiet(c, "yt-act-browser", iconGlobe, "浏览器打开").Clicked() {
				u := "https://www.youtube.com/watch?v=" + yp.video.ID
				go func() { _ = openExternalBrowser(u) }()
			}
			ui.Spacer(c)
			if !yp.drawerOpen && openSideButton(c, "yt-open-drawer") {
				yp.drawerOpen = true
			}
		})
	})
}

func (a *app) ytActionPill(c *ui.Context, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(32).PaddingX(12).Radius(16).Center().FocusRing(false).Label(tl(label))
	if active {
		btn.Background(pal.accent.Alpha(0.16)).Border(1, pal.accent.Alpha(0.45))
	} else {
		btn.Background(onOff(btn.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
	}
	btn.Children(func() {
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(500).TextColor(onOff(active, pal.accent, pal.text)).SingleLine()
	})
	return btn.Clicked()
}

// ytDrawer is the side panel as B 站's (biliDrawer): the channel, then the
// chapters, comments and related videos under tabs, apart by hairlines.
func (a *app) ytDrawer(c *ui.Context, y *ytApp, yp *ytPlayer, width float32) {
	a.panelWidth(ui.Column(c.Key("yt-drawer")), width).MinHeight(0).Radius(12).Clip().
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		ui.Row(c.Key("yt-drawer-head")).Padding(12, 12, 12, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			name := ytFirstNonEmpty(yp.detail.Author, yp.video.Author, "YouTube 频道")
			ch := ui.ButtonBase(c.Key("yt-watch-ch")).Row().Grow(1).Shrink(1).MinWidth(0).Gap(10).
				AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl("频道主页"))
			ch.Children(func() {
				a.ytAvatar(c, y, yp.detail.AuthorAvatar, name, 34)
				ui.Column(c).Gap(2).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(name)).FontSize(14).FontWeight(600).
						TextColor(onOff(ch.Hovered(), pal.accent, pal.strong)).SingleLine()
					if yp.detail.SubCountText != "" {
						ui.Text(c, tl(yp.detail.SubCountText)).FontSize(12).TextColor(pal.muted).SingleLine()
					}
				})
			})
			if ch.Clicked() && yp.detail.ChannelID != "" {
				a.ytOpenChannel(yp.detail.ChannelID, yp.detail.Author, yp.detail.AuthorAvatar)
			}
			if yp.detail.ChannelID != "" && followPill(c, "yt-sub-action", onOff(yp.detail.Subscribed, "已订阅", "+ 订阅"), yp.detail.Subscribed, yp.subBusy) {
				a.ytToggleSubscribe(yp)
			}
			if iconButton(c.Key("yt-close-drawer"), iconClose, 14, pal.muted, "收起侧栏").Clicked() {
				yp.drawerOpen = false
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)

		type tabSpec struct {
			idx        int
			key, label string
		}
		var tabs []tabSpec
		hasQueue := len(yp.playlist.Items) > 0
		if hasQueue {
			tabs = append(tabs, tabSpec{ytDrawerTabPlaylist, "list", "合辑"})
		}
		compact := hasQueue && len(yp.detail.Chapters) > 0
		if n := len(yp.detail.Chapters); n > 0 {
			label := onOff(compact, "章节", fmt.Sprintf("章节 %d", n))
			tabs = append(tabs, tabSpec{ytDrawerTabChapters, "ch", label})
		} else if yp.drawerTab == ytDrawerTabChapters {
			yp.drawerTab = ytDrawerTabComments
		}
		cmLbl := "评论"
		if !compact && yp.comments != nil && yp.comments.total != "" {
			cmLbl = "评论 " + yp.comments.total
		}
		tabs = append(tabs, tabSpec{ytDrawerTabComments, "cm", cmLbl}, tabSpec{ytDrawerTabRelated, "rel", "相关推荐"})
		if a.subPanel.sidebar {
			tabs = append(tabs, tabSpec{subPanelTab, "subs", "字幕"})
		} else if yp.drawerTab == subPanelTab {
			yp.drawerTab = ytDrawerTabComments
		}
		pick := func(idx int) {
			yp.drawerTab = idx
			if idx == ytDrawerTabComments && yp.comments != nil && !yp.comments.loaded && !yp.comments.loading && yp.comments.token != "" {
				a.ytLoadComments(yp, true)
			}
		}
		ids := make([]int, len(tabs))
		for i, tb := range tabs {
			ids[i] = tb.idx
		}
		panelTabKeys(a, c, ids, yp.drawerTab, pick)
		ui.Row(c.Key("yt-drawer-tabs")).Height(42).PaddingX(14).Gap(onOff[float32](hasQueue || a.subPanel.sidebar, 10, 18)).AlignItems(ui.Center).Children(func() {
			for _, tb := range tabs {
				if a.biliUnderlineTab(c, "yt-dtab:"+tb.key, tb.label, yp.drawerTab == tb.idx) {
					pick(tb.idx)
				}
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)

		if yp.drawerTab == ytDrawerTabPlaylist || yp.drawerTab == ytDrawerTabRelated {
			ui.Row(c.Key("yt-queue-controls")).Padding(5, 14).Gap(6).AlignItems(ui.Center).Children(func() {
				if yp.drawerTab == ytDrawerTabPlaylist {
					i := yp.trackIndex()
					ui.Text(c, tl(yp.playlist.Title)).FontSize(13).FontWeight(600).TextColor(pal.strong).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					if iconButton(c.Key("yt-prev"), iconBack, 15, onOff(i > 0, pal.text, pal.faint), "上一首").Disabled(i <= 0).Clicked() {
						a.ytStartVideo(yp.playlist.Items[i-1], 0, yp)
					}
					hasNext := i >= 0 && i+1 < len(yp.playlist.Items)
					if iconButton(c.Key("yt-next"), iconNext, 15, onOff(hasNext, pal.text, pal.faint), "下一首").Disabled(!hasNext).Clicked() {
						a.ytStartVideo(yp.playlist.Items[i+1], 0, yp)
					}
				} else {
					ui.Spacer(c)
				}
				ui.Text(c, tl("自动连播")).FontSize(12.5).TextColor(pal.text).SingleLine()
				if ui.Switch(c.Key("yt-autonext"), &a.autoNext).Label(tl("自动连播开关")).Changed() {
					a.saveSettings()
				}
			})
		}
		switch yp.drawerTab {
		case ytDrawerTabComments:
			a.ytDrawerComments(c, y, yp)
		case ytDrawerTabChapters:
			a.ytDrawerChapters(c, yp, width)
		case subPanelTab:
			a.subtitlePanel(c, "yt-subs")
		default:
			a.ytDrawerVideos(c, y, yp, width)
		}
	})
}

func (a *app) ytDrawerVideos(c *ui.Context, y *ytApp, yp *ytPlayer, width float32) {
	queue := yp.drawerTab == ytDrawerTabPlaylist
	items, list, key := yp.detail.Related, &yp.relatedList, "yt-rel-list"
	if queue {
		items, list, key = yp.playlist.Items, &yp.queueList, "yt-queue-list"
	}
	if len(items) == 0 {
		ui.Column(c.Key("yt-rel-empty")).Grow(1).Center().Padding(20).Children(func() {
			ui.Text(c, tl("暂无相关推荐")).FontSize(12.5).TextColor(pal.faint)
		})
		return
	}
	list.KeepOffset = true
	a.scrollables.addList(list)
	ui.List(c.Key(key), list, len(items), func(i int) {
		v := items[i]
		var cover *ui.Bitmap
		if y.img != nil && v.Cover != "" {
			cover = y.img.getSized(v.Cover, thumbEdge)
		}
		active := queue && v.ID == yp.video.ID
		badge := onOff(!queue && v.PlaylistID != "", "合辑", v.DurationText)
		row := sideRow(c, key+":"+v.CardKey(), v.Title, true, cover, badge, width, active, func() {
			if active {
				ui.Text(c, tl("正在播放")).FontSize(12).TextColor(pal.accent).SingleLine()
			}
			ui.Text(c, tl(v.Author)).FontSize(12).TextColor(pal.faint).SingleLine()
			if v.ViewText != "" {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconPlay).Size(10, 10).TextColor(pal.faint)
					ui.Text(c, tl(v.ViewText)).FontSize(12).TextColor(pal.faint).SingleLine()
				})
			}
		})
		a.coverMenu(row, y.img, v.Cover, "YouTube", v.Title, v.ID)
		if row.Hovered() {
			a.ytNoteCardHover(c, v)
		}
		if row.Clicked() && !active {
			if queue {
				a.ytStartVideo(v, 0, yp)
			} else {
				a.ytOpenVideo(v)
			}
		}
	}).Grow(1).Padding(4, 8, 12, 8)
}

// ytDrawerChapters are the chapters as B 站's 选集 without covers: the title,
// and where it starts under it; the one playing tinted.
func (a *app) ytDrawerChapters(c *ui.Context, yp *ytPlayer, width float32) {
	chaps := yp.detail.Chapters
	curSec := int(yp.at().Seconds())
	yp.chapList.KeepOffset = true
	a.scrollables.addList(&yp.chapList)
	ui.List(c.Key("yt-chap-list"), &yp.chapList, len(chaps), func(i int) {
		ch := chaps[i]
		nextStart := math.MaxInt
		if i+1 < len(chaps) {
			nextStart = chaps[i+1].StartSec
		}
		active := curSec >= ch.StartSec && curSec < nextStart
		if sideRow(c, fmt.Sprintf("ytch:%d", i), ch.Title, false, nil, "", width, active, func() {
			ui.Text(c, tl(formatClock(time.Duration(ch.StartSec)*time.Second))).FontSize(12).
				TextColor(onOff(active, pal.accent, pal.faint)).SingleLine()
		}).Clicked() {
			yp.jump(time.Duration(ch.StartSec) * time.Second)
			a.ytCheckpoint()
		}
	}).Grow(1).Padding(4, 8, 12, 8)
}

func (a *app) ytDrawerComments(c *ui.Context, y *ytApp, yp *ytPlayer) {
	cf := yp.comments
	if cf == nil {
		return
	}
	n := len(cf.items)
	cf.list.KeepOffset = true
	a.scrollables.addList(&cf.list)
	ui.List(c.Key("yt-cm-list"), &cf.list, n+1, func(i int) {
		if i >= n-2 && cf.hasMore && !cf.loading && cf.err == "" && cf.cont != "" {
			a.ytLoadComments(yp, false)
		}
		if i == n {
			ui.Column(c.Key("yt-cm-foot")).Padding(12, 14, 20, 14).AlignItems(ui.Center).Gap(6).Children(func() {
				switch {
				case cf.err != "":
					ui.Text(c, tl(cf.err)).FontSize(12).TextColor(pal.faint).TextAlign(ui.Center)
				case cf.loading:
					ui.Text(c, tl("正在加载评论…")).FontSize(12).TextColor(pal.faint)
				case n == 0:
					ui.Text(c, tl("暂无评论")).FontSize(12).TextColor(pal.faint)
				case !cf.hasMore:
					ui.Text(c, tl("没有更多评论了")).FontSize(11.5).TextColor(pal.faint)
				}
			})
			return
		}
		a.ytCommentItem(c, y, yp, cf.items[i])
	}).Grow(1)
}

// ytCommentItem is a comment as B 站's (biliCommentItem), in the scale every
// comment list draws in: who wrote it, what, when and its likes, then its
// replies.
func (a *app) ytCommentItem(c *ui.Context, y *ytApp, yp *ytPlayer, cm yt.Comment) {
	ui.Column(c.Key("ytcm:"+cm.ID)).Padding(14, cmPadX, 0, cmPadX).Children(func() {
		ui.Row(c).Gap(cmGap).AlignItems(ui.Start).Children(func() {
			a.ytAvatar(c, y, cm.Avatar, cm.Author, cmAvatar)
			ui.Column(c).Gap(6).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ytCommenterLine(c, yp, cm, cmText-2)
				a.ytCommentText(c, cm.Text, cmText)
				ytCommentMeta(c, cm)
				a.ytCommentReplies(c, y, yp, cm)
			})
		})
		ui.Box(c).Height(1).Background(pal.hairline).Margin(14, 0, 0, cmAvatar+cmGap)
	})
}

// ytCommenterLine is who wrote cm, marked when it is the channel's own or
// pinned.
func ytCommenterLine(c *ui.Context, yp *ytPlayer, cm yt.Comment, size float32) {
	ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl(ytFirstNonEmpty(cm.Author, "YouTube 用户"))).FontSize(size).FontWeight(600).TextColor(pal.muted).SingleLine().Shrink(1).MinWidth(0)
		if cm.ChannelID != "" && cm.ChannelID == yp.detail.ChannelID {
			biliTag(c, "作者", white, pal.accent)
		}
		if cm.Pinned {
			biliTag(c, "置顶", pal.accent, pal.accent.Alpha(0.14))
		}
	})
}

func (a *app) ytCommentText(c *ui.Context, text string, size float32) {
	if biliLinkPattern.MatchString(text) {
		a.biliCommentRuns(c, nil, bili.Comment{Content: text}, size, 0)
		return
	}
	ui.Text(c, tl(text)).FontSize(size).LineHeight(cmLineHeight).TextColor(pal.text).Selectable()
}

// ytCommentMeta is when cm was written and its likes, as B 站's meta line.
func ytCommentMeta(c *ui.Context, cm yt.Comment) {
	ui.Row(c).Height(26).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl(cm.TimeText)).FontSize(cmSmall).TextColor(pal.faint).SingleLine().Grow(1).Shrink(1).MinWidth(0)
		if cm.Likes != "" && cm.Likes != "0" {
			ui.Row(c).Gap(4).PaddingX(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconThumb).Size(14, 14).TextColor(pal.faint)
				ui.Text(c, tl(cm.Likes)).FontSize(cmSmall).TextColor(pal.faint)
			})
		}
	})
}

// ytCommentReplies are the replies to cm once opened, in a tinted box as
// B 站's thread, a page at a time.
func (a *app) ytCommentReplies(c *ui.Context, y *ytApp, yp *ytPlayer, cm yt.Comment) {
	if cm.ReplyToken == "" {
		return
	}
	th := yp.comments.threads[cm.ID]
	if th == nil || !th.open {
		if biliTextButton(c, "ytrep:"+cm.ID, fmt.Sprintf("共 %d 条回复 ›", max(1, cm.ReplyCount))) {
			a.ytToggleReplies(yp, cm)
		}
		return
	}
	ui.Column(c.Key("ytth:"+cm.ID)).Margin(4, 0, 0, 0).Padding(12, 12, 8, 12).Gap(14).Radius(8).
		Background(pal.hover).Children(func() {
		for _, rep := range th.items {
			ui.Row(c.Key("ytri:" + rep.ID)).Gap(10).AlignItems(ui.Start).Children(func() {
				a.ytAvatar(c, y, rep.Avatar, rep.Author, cmReplyAvatar)
				ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ytCommenterLine(c, yp, rep, cmReplyText-2)
					a.ytCommentText(c, rep.Text, cmReplyText)
					ytCommentMeta(c, rep)
				})
			})
		}
		row := ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			switch {
			case th.loading:
				ui.Text(c, tl("正在加载回复…")).FontSize(cmLink).TextColor(pal.faint)
			case th.err != "":
				ui.Text(c, tl(th.err)).FontSize(cmLink).TextColor(pal.accent).Shrink(1)
				if th.cont != "" && biliTextButton(c, "ytretry:"+cm.ID, "重试") {
					a.ytLoadReplies(yp, th)
				}
			case th.hasMore && th.cont != "":
				if biliTextButton(c, "ytmore:"+cm.ID, "加载更多回复") {
					a.ytLoadReplies(yp, th)
				}
			}
			if biliTextButton(c, "ytrep:"+cm.ID, "收起回复") {
				a.ytToggleReplies(yp, cm)
			}
		})
		th.auto.load(c, row, len(th.items), th.hasMore && th.cont != "" && !th.loading && th.err == "", func() { a.ytLoadReplies(yp, th) })
	})
}

func formatClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// ytSupportsAV1Hardware lets SABR pick AV1, and above 1080p, where the system
// decodes AV1 in hardware: M3 and later Macs, and Windows with the AV1 Video
// Extension and a GPU that decodes it, through the muxed fMP4 bridge.
func ytSupportsAV1Hardware() bool { return media.SABRSupportsAV1() }

// av1StoreURL opens Microsoft's free "AV1 Video Extension" in the Store.
const av1StoreURL = "ms-windows-store://pdp/?ProductId=9MVZQVXJBQ9V&mode=mini"

// ytAV1Requirement is what this system needs to decode AV1, and so to play
// YouTube's 2K and 4K (#1072).
func ytAV1Requirement() string {
	switch runtime.GOOS {
	case "windows":
		return "显卡需能解码 AV1，并装有 AV1 视频扩展"
	case "darwin":
		return "需要 M3 或更新芯片的 Mac"
	}
	return "需要显卡能解码 AV1"
}

// ytQualities are the heights 固定画质 offers, 自动 first, as the quality
// menu names them.
var ytQualities = []int{0, 2160, 1440, 1080, 720, 480, 360, 240, 144}

// ytSetQuality makes h the height every video starts at, the one playing
// switching to it now (#128).
func (a *app) ytSetQuality(h int) {
	a.ytQuality = h
	if a.yt == nil || a.yt.player == nil || a.yt.player.wantHeight == h {
		return
	}
	yp := a.yt.player
	yp.wantHeight = h
	a.ytLoadWatchAndPlay(yp, yp.at())
}

// ytSetAudioTrack switches the active video's audio track and reloads playback
// at the current position, preserving pause state.
func (a *app) ytSetAudioTrack(trackID string) {
	if a.yt == nil || a.yt.player == nil {
		return
	}
	yp := a.yt.player
	yp.audioOpen = false
	if yp.wantAudioTrackID == trackID || (yp.wantAudioTrackID == "" && yp.curAudioTrackID == trackID) {
		return
	}
	yp.wantAudioTrackID = trackID
	a.ytLoadWatchAndPlay(yp, yp.at())
}

func ytAudioTrackLabel(tr yt.AudioTrack) string {
	if tr.IsOriginal && !ytAudioHasOriginalLabel(tr.Name) {
		return fmt.Sprintf("%s (原声)", tr.Name)
	}
	return tr.Name
}

func ytAudioHasOriginalLabel(name string) bool {
	low := strings.ToLower(name)
	return strings.Contains(low, "original") ||
		strings.Contains(name, "原声") ||
		strings.Contains(name, "原始")
}

// ytPickAV1 is whether a video picks among AV1 formats too: on Windows only
// for 2K and 4K, which need it, so that 自动 and 1080p and below stay on the
// H.264 path Windows has played YouTube on all along.
func ytPickAV1(allowAV1 bool, wantH int) bool {
	return allowAV1 && (runtime.GOOS != "windows" || wantH > 1080)
}
