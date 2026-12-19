package app

import (
	"context"
	"fmt"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/media"
)

const (
	biliWindowModeSingle = ""      // 默认单窗口模式：点击视频在主窗口打开/替换播放页
	biliWindowModeMulti  = "multi" // 多窗口模式：每个 B 站视频在独立 OS 窗口打开 (#541)
)

func normalizeBiliWindowMode(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), biliWindowModeMulti) {
		return biliWindowModeMulti
	}
	return biliWindowModeSingle
}

func (a *app) biliWindowModeValue() string {
	return normalizeBiliWindowMode(a.settingsSave.biliWindowMode)
}

func (a *app) biliMultiWindow() bool {
	return a.biliWindowModeValue() == biliWindowModeMulti
}

func (a *app) biliShouldOpenInWindow() bool {
	return a.biliMultiWindow() && !(a.split.on && a.split.side == modeBili)
}

func (a *app) setBiliWindowMode(mode string) {
	a.settingsSave.biliWindowMode = normalizeBiliWindowMode(mode)
}

// biliWindow hosts an independent OS window dedicated to a single Bilibili
// video or PGC season in multi-window mode (#541). Each window owns its own
// native video surface, player controller, fullscreen/theater/clear state,
// volume/mute/speed, OSD indicator, hold-forward boost, and download picker so
// multiple videos can play side by side without interfering with one another
// or with the main browse window.
type biliWindow struct {
	id        uint64
	lastFocus uint64
	app       *app
	win       *mygo.Window // nil in headless tests; driven directly via bw.view

	player *biliPlayer
	video  nativeSurface
	rot    videoRotation

	theater     bool
	theaterPrev bool
	winFS       bool
	pinned      bool
	clear       bool
	winBg       string
	toast       string
	picViewer   picViewer
	indicator   indicator
	fwd         forward
	blurClick   blurResumeClick

	volume float64
	muted  bool
	speed  float64

	awayMin bool
	awayOff bool

	dlPickerOpen     bool
	dlPickerSource   biliDownloadSourceKind
	dlPickerSelected map[string]bool

	closed bool
}

// ownsPlayer reports whether bp is currently owned by b, either as the main
// window player or as the active player of an open child video window.
func (b *biliApp) ownsPlayer(bp *biliPlayer) bool {
	if b == nil || bp == nil {
		return false
	}
	if bp.owner == nil {
		return b.player == bp
	}
	return !bp.owner.closed && bp.owner.player == bp && slices.Contains(b.windows, bp.owner)
}

// allPlayers returns every active Bilibili player owned by b (the main window
// player plus every open child video window's player).
func (b *biliApp) allPlayers() []*biliPlayer {
	if b == nil {
		return nil
	}
	out := make([]*biliPlayer, 0, 1+len(b.windows))
	if b.player != nil {
		out = append(out, b.player)
	}
	for _, w := range b.windows {
		if w != nil && !w.closed && w.player != nil {
			out = append(out, w.player)
		}
	}
	return out
}

func (b *biliApp) findVideoWindow(bvid string) *biliWindow {
	if b == nil || strings.TrimSpace(bvid) == "" {
		return nil
	}
	for _, w := range b.windows {
		if w != nil && !w.closed && w.player != nil && w.player.pgc == nil && w.player.video.BVID == bvid {
			return w
		}
	}
	return nil
}

func (b *biliApp) findPGCWindow(seasonID, epID int64) *biliWindow {
	if b == nil || (seasonID <= 0 && epID <= 0) {
		return nil
	}
	for _, w := range b.windows {
		if w == nil || w.closed || w.player == nil {
			continue
		}
		bp := w.player
		if seasonID > 0 && (bp.pgcSeasonID == seasonID || (bp.pgc != nil && bp.pgc.SeasonID == seasonID)) {
			return w
		}
		if epID > 0 {
			if bp.pgcWantEPID == epID {
				return w
			}
			if ep, ok := bp.currentPGCEpisode(); ok && ep.EPID == epID {
				return w
			}
		}
	}
	return nil
}

// --- Host-scoped helpers shared by main window (bw == nil) and child windows ---

func (a *app) biliSurface(bw *biliWindow) *nativeSurface {
	if bw != nil {
		return &bw.video
	}
	return &a.mainVideo
}

func (a *app) biliTheater(bw *biliWindow) bool {
	if bw != nil {
		return bw.theater
	}
	return a.theater
}

func (a *app) biliFullScreen(bw *biliWindow) bool {
	if bw != nil {
		return bw.fullScreen()
	}
	return a.fullScreen()
}

func (a *app) biliToggleTheater(bw *biliWindow) {
	if bw != nil {
		bw.toggleTheater()
		return
	}
	a.toggleTheater()
}

func (a *app) biliToggleFullScreen(bw *biliWindow) {
	if bw != nil {
		bw.toggleFullScreen()
		return
	}
	a.toggleFullScreen()
}

func (a *app) biliSetFullScreen(bw *biliWindow, on bool) {
	if bw != nil {
		bw.setFullScreen(on)
		return
	}
	a.setFullScreen(on)
}

func (a *app) biliClear(bw *biliWindow) bool {
	if bw != nil {
		return bw.clear
	}
	return a.clear
}

func (a *app) biliSetClear(bw *biliWindow, on bool) {
	if bw != nil {
		bw.setClear(on)
		return
	}
	a.setClear(on)
}

func (a *app) biliRoomSize(c *ui.Context, bw *biliWindow) (float32, float32) {
	if bw != nil {
		return c.Size()
	}
	return a.roomSize(c)
}

func (a *app) biliWatchInset(winW float32, bw *biliWindow) float32 {
	if bw != nil {
		if winW > biliFeedMaxW+48 {
			return (winW - biliFeedMaxW) / 2
		}
		return 16
	}
	return biliFeedInset(winW)
}

func (a *app) biliDanmakuLayerKey(bw *biliWindow) string {
	if bw != nil {
		return fmt.Sprintf("bili-win-%d-danmaku-layer", bw.id)
	}
	return "bili-danmaku-layer"
}

func (a *app) biliSoundFor(bp *biliPlayer) (float64, bool) {
	if bp != nil && bp.owner != nil {
		return bp.owner.sound()
	}
	return a.sound(modeBili)
}

func (a *app) biliVolumeFor(bp *biliPlayer) (float64, bool) {
	if bp != nil && bp.owner != nil {
		return bp.owner.volume, bp.owner.muted
	}
	return a.volume, a.muted
}

func (a *app) biliSetVolumeFor(bp *biliPlayer, v float64, muted bool) {
	if bp != nil && bp.owner != nil {
		bp.owner.setVolume(v, muted)
		return
	}
	a.setVolume(v, muted)
}

func (a *app) biliSpeedFor(bp *biliPlayer) float64 {
	if bp != nil && bp.owner != nil {
		if bp.owner.speed <= 0 {
			return 1
		}
		return bp.owner.speed
	}
	return a.speedOf(modeBili)
}

func (a *app) biliRateFor(bp *biliPlayer) float64 {
	if bp != nil && bp.owner != nil {
		return bp.owner.rate()
	}
	return a.rateOf(modeBili)
}

func (a *app) biliSetSpeedFor(bp *biliPlayer, sp float64) {
	if bp != nil && bp.owner != nil {
		bp.owner.setSpeed(sp)
		return
	}
	a.setSpeed(modeBili, sp)
}

// biliResetSpeedToDefault restores the main Bili player or child window to
// B站's configured global default speed whenever a new video, part, or episode
// starts playing (#576). No-op while set to "记住上次" (0).
func (a *app) biliResetSpeedToDefault(bp *biliPlayer) {
	def := a.defaultSpeedOf(modeBili)
	if def <= 0 {
		return
	}
	if bp != nil && bp.owner != nil {
		bp.owner.setSpeed(def)
		return
	}
	a.setSpeed(modeBili, def)
}

func (a *app) biliNotify(bp *biliPlayer, msg string) {
	if bp != nil && bp.owner != nil {
		bp.owner.toast = msg
		bp.owner.invalidate()
		return
	}
	a.toast = msg
}

func (a *app) biliIndicate(bw *biliWindow, label, value string) {
	if bw != nil {
		bw.indicate(label, value)
		return
	}
	a.indicate(label, value)
}

// Wired in init() to break static package-var init cycles between keyActions,
// bili player helpers, switchMode, and biliWindow.view.
var (
	newBiliOSWindow   func(*biliWindow)
	focusBiliOSWindow = (*biliWindow).focus
	biliSwitchToBili  func(*app)
)

func init() {
	newBiliOSWindow = (*biliWindow).ensureOSWindow
	biliSwitchToBili = func(a *app) { a.switchMainMode(modeBili) }
}

// biliFocusMainForBrowse brings the main window to the foreground on MyBili
// when a browse/login/download-queue action is triggered from a child video
// window.
func (a *app) biliFocusMainForBrowse() {
	if a.win == nil || a.win.IsFocused() {
		return
	}
	if a.mode != modeBili && biliSwitchToBili != nil {
		biliSwitchToBili(a)
	}
	a.showMain()
}

// biliTheaterSide / biliTheaterBelow / biliBelowSplit mirror theaterSide,
// theaterBelow, and belowSplit while sizing against the child window's full
// c.Size() instead of the main window's split roomSize.
func (a *app) biliTheaterSide(c *ui.Context, bw *biliWindow, key string, w float32, panel func()) ui.Element {
	if bw == nil {
		return a.theaterSide(c, key, w, panel)
	}
	winW, _ := c.Size()
	box := ui.Row(c.Key(key)).Padding(16).AlignItems(ui.Stretch)
	if !panelBeside(winW, w) {
		box.Absolute().Top(0).Right(0).Bottom(0).ZIndex(40)
	}
	return box.Children(panel)
}

func (a *app) biliTheaterBelow(c *ui.Context, bw *biliWindow, key string, stage, panel func()) {
	if bw == nil {
		a.theaterBelow(c, key, stage, panel)
		return
	}
	ui.Column(c.Key(key)).Grow(1).MinHeight(0).Children(func() {
		a.biliBelowSplit(c, bw, key+"-split", 220, stage, func() {
			ui.Row(c.Key(key+"-pad")).Fill().Padding(0, 16, 16, 16).AlignItems(ui.Stretch).Children(panel)
		})
	})
}

func (a *app) biliBelowSplit(c *ui.Context, bw *biliWindow, key string, stageMin float32, stage func(), panel func()) {
	if bw == nil {
		a.belowSplit(c, key, stageMin, stage, panel)
		return
	}
	_, roomH := c.Size()
	def := max(commentsMinH, float32(math.Round(float64(roomH*0.42))))
	if a.commentsH <= 0 {
		a.commentsH = def
	}
	ui.SplitVertical(c, &a.commentsH, func() {
		ui.Row(c.Key(key + "-stage")).Fill().MinWidth(0).AlignItems(ui.Stretch).Children(stage)
	}, func() {
		ui.Row(c.Key(key + "-pane")).Fill().MinWidth(0).AlignItems(ui.Stretch).Children(panel)
	}).SplitSecond().SplitReset(def).SplitLimits(ui.SplitLimits{FirstMin: stageMin, SecondMin: commentsMinH}).
		SplitGap(12).Label(tl("互动面板分隔条")).Grow(1).AlignSelf(ui.Stretch).MinWidth(0).MinHeight(0)
}

// biliHandoffFor hands bp's active stream over to the configured external
// player, pausing bp and posting notifications to bp's host window.
func (a *app) biliHandoffFor(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil {
		return
	}
	if bp.owner == nil && bp == b.player {
		a.biliHandoff()
		return
	}
	if bp.pl.vp == nil {
		a.biliNotify(bp, "视频还没开始播放，等它开始播放后再试")
		return
	}
	pb, client := bp.pb, b.svc.MediaClient()
	s := extStream{title: bp.video.Title, at: bp.at()}
	s.url, s.opts = biliExtSource(pb, client)
	var epID int64
	if ep, ok := bp.currentPGCEpisode(); ok {
		epID = ep.EPID
		s.title = strings.TrimSpace(biliFirstNonEmpty(bp.pgc.Title, bp.video.Title) + " " + biliFirstNonEmpty(ep.LongTitle, ep.Title))
	} else if pg, ok := bp.currentPart(); ok && len(bp.detail.Pages) > 1 {
		s.title += " " + pg.Part
	}
	src, ok := b.svc.(biliHDRSource)
	if ok && src.SDROnly() && b.svc.LoggedIn() && b.svc.CurrentAccount().IsVIP() &&
		(bp.wantQN == 0 || bp.wantQN == 120) && pb.Quality != 125 && pb.Quality != 126 {
		bvid, cid := bp.video.BVID, pb.CID
		s.upgrade = func(ctx context.Context) (string, media.StreamOptions, bool) {
			ctx, cancel := context.WithTimeout(ctx, biliHDRTimeout)
			defer cancel()
			hdr, err := src.HDRPlayURL(ctx, bvid, epID, cid)
			if err != nil {
				log.Printf("bilibili: %s hands over qn=%d, no HDR: %v", bvid, pb.Quality, err)
				return "", media.StreamOptions{}, false
			}
			log.Printf("bilibili: %s hands over qn=%d %s", bvid, hdr.Quality, hdr.DASH.Video.Codecs)
			u, opts := biliExtSource(hdr, client)
			return u, opts, true
		}
	}
	a.extHandoff(s, func() {
		if !bp.paused {
			a.biliTogglePlayFor(bp)
		}
	})
}

// --- App-level multi-window lifecycle hooks ---

func (a *app) biliHasWindows() bool {
	return a.bili != nil && len(a.bili.windows) > 0
}

func (a *app) biliInvalidateWindows() {
	if a.bili == nil {
		return
	}
	for _, w := range a.bili.windows {
		if w != nil && !w.closed {
			w.invalidate()
		}
	}
}

func (a *app) biliCloseAllWindows() {
	if a.bili == nil || len(a.bili.windows) == 0 {
		return
	}
	wins := append([]*biliWindow(nil), a.bili.windows...)
	for _, w := range wins {
		if w != nil {
			w.close()
		}
	}
	a.bili.windows = nil
}

func (a *app) biliAnyWindowPlaying() bool {
	if a.bili == nil {
		return false
	}
	for _, w := range a.bili.windows {
		if w != nil && !w.closed && w.player != nil && w.player.pl.vp != nil && w.player.pl.vp.Playing() {
			return true
		}
	}
	return false
}

func (a *app) biliAnyWindowAway() bool {
	if a.bili == nil {
		return false
	}
	for _, w := range a.bili.windows {
		if w == nil || w.closed {
			continue
		}
		if w.awayMin || w.awayOff || (w.win != nil && w.win.IsMinimized()) {
			return true
		}
	}
	return false
}

func (a *app) biliAnyWindowPlaybackActive() bool {
	if a.bili == nil {
		return false
	}
	for _, w := range a.bili.windows {
		if w != nil && !w.closed && w.player != nil && !w.player.paused && !w.player.finished {
			return true
		}
	}
	return false
}

func (a *app) biliFollowWindows(follow func(videoPlayer)) {
	if a.bili == nil {
		return
	}
	wins := append([]*biliWindow(nil), a.bili.windows...)
	for _, w := range wins {
		if w == nil || w.closed || w.player == nil || w.player.paused {
			continue
		}
		bp := w.player
		follow(bp.pl.vp)
		a.biliTick(bp, bp.at(), bp.duration())
	}
}

// --- Opening videos & PGC seasons in child windows ---

func (a *app) biliNewWindow() *biliWindow {
	b := a.ensureBili()
	b.nextWinID++
	sp := a.defaultSpeedOf(modeBili)
	if sp <= 0 {
		sp = a.speedOf(modeBili)
	}
	if sp <= 0 {
		sp = 1
	}
	vol := a.volume
	if vol <= 0 && !a.muted {
		vol = 1
	}
	bw := &biliWindow{
		id:     b.nextWinID,
		app:    a,
		volume: vol,
		muted:  a.muted,
		speed:  sp,
	}
	b.windows = append(b.windows, bw)
	if newBiliOSWindow != nil {
		newBiliOSWindow(bw)
	}
	return bw
}

// biliOpenVideoInWindow opens v in bw (when replacing inside an existing child
// window, such as clicking a related video or playlist item), or spawns a new
// independent child window when bw == nil. If bw == nil and pl == nil and a
// child window already has v.BVID open, that window is focused instead of
// creating a duplicate.
func (a *app) biliOpenVideoInWindow(bw *biliWindow, v bili.Video, resume time.Duration, pl *biliPlaylist, initialPlaylist bool) *biliWindow {
	if strings.TrimSpace(v.BVID) == "" {
		return nil
	}
	b := a.ensureBili()
	if bw == nil {
		if pl == nil {
			if existing := b.findVideoWindow(v.BVID); existing != nil {
				if v.CID > 0 && existing.player != nil && existing.player.currentCID() != v.CID {
					for i, pg := range existing.player.detail.Pages {
						if pg.CID == v.CID {
							a.biliPlayPartFor(existing.player, i)
							break
						}
					}
				}
				existing.focus()
				return existing
			}
		}
		bw = a.biliNewWindow()
	}
	if bw.closed {
		return nil
	}
	var keepDrawerFrom *biliPlayer
	if !initialPlaylist && pl != nil && bw.player != nil && bw.player.playlist == pl {
		keepDrawerFrom = bw.player
	}
	audioOnly := bw.player.continuesAudio(v, pl)
	bw.teardownPlayer()
	bp := a.biliNewVideoPlayer(b, bw, v, resume, pl, keepDrawerFrom)
	bp.audioOnly = audioOnly
	bw.player = bp
	a.biliResetSpeedToDefault(bp)
	bw.syncTitle()
	a.biliStartVideoLoads(bp)
	bw.invalidate()
	return bw
}

// biliOpenPGCInWindow opens a Bangumi / PGC season in bw, or spawns a new
// independent child window when bw == nil. If a child window already has the
// same season open, that window is focused (and switched to epID if requested).
func (a *app) biliOpenPGCInWindow(bw *biliWindow, seasonID, epID int64, title, cover string, resume time.Duration) *biliWindow {
	if seasonID <= 0 && epID <= 0 {
		return nil
	}
	b := a.ensureBili()
	if bw == nil {
		if existing := b.findPGCWindow(seasonID, epID); existing != nil {
			if epID > 0 && existing.player != nil && existing.player.pgc != nil {
				curEP, hasCur := existing.player.currentPGCEpisode()
				if !hasCur || curEP.EPID != epID {
					for i, ep := range existing.player.pgc.Episodes {
						if ep.EPID == epID {
							a.biliPlayPGCEpisodeFor(existing.player, i, max(0, resume))
							break
						}
					}
				}
			}
			existing.focus()
			return existing
		}
		bw = a.biliNewWindow()
	}
	if bw.closed {
		return nil
	}
	bw.teardownPlayer()
	bp := a.biliNewPGCPlayer(bw, seasonID, epID, title, cover, resume)
	bw.player = bp
	a.biliResetSpeedToDefault(bp)
	bw.syncTitle()
	a.biliLoadPGCDetail(bp)
	bw.invalidate()
	return bw
}

// --- biliWindow methods ---

func (bw *biliWindow) title() string {
	if bw == nil || bw.player == nil {
		return "MyBili"
	}
	return biliPipTitle(bw.player)
}

func (bw *biliWindow) syncTitle() {
	if bw != nil && bw.win != nil {
		bw.win.SetTitle(tl(bw.title()))
		if bw.app.win != nil {
			bw.app.win.Invalidate() // Update the browse window's list on part and episode changes.
		}
	}
}

func (bw *biliWindow) invalidate() {
	if bw != nil && bw.win != nil {
		bw.win.Invalidate()
	}
}

func (bw *biliWindow) recordFocus() {
	if b := bw.app.bili; b != nil && !bw.closed {
		b.focusSeq++
		bw.lastFocus = b.focusSeq
	}
}

// Keep the window manager in creation order. Closing a window removes it
// from this list, so the previous focus target becomes eligible again.
func (b *biliApp) recentWindow() *biliWindow {
	var recent *biliWindow
	for _, bw := range b.windows {
		if !bw.closed && bw.player != nil && (recent == nil || bw.lastFocus >= recent.lastFocus) {
			recent = bw
		}
	}
	return recent
}

func (bw *biliWindow) focus() {
	if bw == nil || bw.win == nil {
		return
	}
	if bw.win.IsMinimized() {
		bw.win.Restore()
	}
	bw.win.Show()
	bw.win.Focus()
	bw.win.Invalidate()
}

func (bw *biliWindow) fullScreen() bool {
	if bw.win != nil {
		return bw.win.IsFullScreen()
	}
	return bw.winFS
}

func (bw *biliWindow) setFullScreen(on bool) {
	if bw.win != nil {
		bw.win.SetFullScreen(on)
	} else {
		bw.winFS = on
	}
	bw.theater = on
	bw.invalidate()
}

func (bw *biliWindow) toggleFullScreen() {
	on := !bw.fullScreen()
	if on {
		bw.theaterPrev = bw.theater
	}
	if bw.win != nil {
		bw.win.SetFullScreen(on)
	} else {
		bw.winFS = on
	}
	bw.theater = on || bw.theaterPrev
	bw.invalidate()
}

func (bw *biliWindow) toggleTheater() {
	if bw.fullScreen() {
		if bw.win != nil {
			bw.win.SetFullScreen(false)
		} else {
			bw.winFS = false
		}
	}
	bw.theater = !bw.theater || bw.fullScreen()
	bw.invalidate()
}

func (bw *biliWindow) setPin(on bool) {
	bw.pinned = on
	if bw.win != nil {
		bw.win.SetAlwaysOnTop(on)
	}
	bw.toast = onOff(on, "播放窗口已置顶", "已取消播放窗口置顶")
	bw.invalidate()
}

func (bw *biliWindow) togglePin() {
	bw.setPin(!bw.pinned)
}

func (bw *biliWindow) setClear(on bool) {
	bw.clear = on
	if on && bw.player != nil {
		bw.player.chaptersOpen = false
	}
}

func (bw *biliWindow) sound() (float64, bool) {
	if bw.muted || bw.volume <= 0 || bw.app.globalMute {
		return 0, true
	}
	return bw.volume, false
}

func (bw *biliWindow) setVolume(v float64, muted bool) {
	bw.volume = max(0, min(bw.app.maxVolume(), v))
	bw.muted = muted
	if bw.player != nil {
		bw.player.applyVolume(bw.sound())
	}
	bw.invalidate()
}

func (bw *biliWindow) nudgeVolume(delta float64) {
	base := bw.volume
	if bw.muted {
		base = 0
	}
	bw.setVolume(nudgedVolume(base, delta), false)
	bw.indicate("音量", fmt.Sprintf("%d%%", int(math.Round(bw.volume*100))))
}

func (bw *biliWindow) toggleMute() {
	silent := bw.muted || bw.volume == 0
	v := bw.volume
	if silent && v == 0 {
		v = 0.5
	}
	bw.setVolume(v, !silent)
	bw.indicate(onOff(bw.muted, "已静音", "取消静音"), "")
}

func (bw *biliWindow) rate() float64 {
	if bw.fwd.boosted {
		return bw.app.boostRateValue()
	}
	if bw.speed <= 0 {
		return 1
	}
	return bw.speed
}

func (bw *biliWindow) applyRate() {
	bp := bw.player
	if bp == nil {
		return
	}
	r := bw.rate()
	bp.applySpeed(r)
	if hlsRateCap && r > 2 && !bp.audioOnly && !bp.fastRates && bp.pb.DASH != nil && bp.pl.vp != nil && !bp.loading {
		pos := bp.currentPos()
		bp.releasePlayer()
		bw.app.biliLoadStream(bp, bp.currentCID(), pos)
	}
}

func (bw *biliWindow) setSpeed(sp float64) {
	bw.speed = clampSpeed(sp)
	bw.applyRate()
	bw.invalidate()
}

func (bw *biliWindow) nudgeSpeed(dir int) {
	step := bw.app.playSpeedStep()
	next := clampSpeed(math.Round((bw.speed+float64(dir)*step)*100) / 100)
	bw.setSpeed(next)
	bw.indicate("倍速", strconv.FormatFloat(bw.speed, 'f', -1, 64)+"x")
}

func (bw *biliWindow) resetSpeed() {
	bw.setSpeed(1)
	bw.indicate("倍速", "1x")
}

func (bw *biliWindow) indicate(label, value string) {
	bw.indicator = indicator{label: label, value: value, fresh: true}
}

// teardownPlayer hides the window's native surface, flushes watch progress,
// and releases the player's media stream and in-flight async callbacks.
// Idempotent: safe to call from OnClose, OnClosed, or close().
func (bw *biliWindow) teardownPlayer() {
	if bw == nil {
		return
	}
	bw.video.hide()
	bw.video.player = nil
	if bp := bw.player; bp != nil {
		bw.app.biliReportProgress(bp, bp.currentPos(), true)
		bp.releasePlayer()
		bp.detailGen++
		bp.dmGen++
		bp.infoGen++
		bp.subGen++
		bp.relGen++
		bp.relatedGen++
		bp.sponsor.gen++
		bw.player = nil
	}
	bw.dlPickerOpen = false
	bw.picViewer = picViewer{}
	bw.fwd = forward{}
}

// close tears down this video window alone, leaving the main window and every
// sibling video window untouched. Idempotent.
func (bw *biliWindow) close() {
	if bw == nil {
		return
	}
	bw.teardownPlayer()
	bw.awayMin, bw.awayOff = false, false
	bw.closed = true
	if b := bw.app.bili; b != nil {
		if idx := slices.Index(b.windows, bw); idx >= 0 {
			b.windows = slices.Delete(b.windows, idx, idx+1)
		}
	}
	if bw.win != nil {
		w := bw.win
		bw.win = nil
		w.Close()
	}
	bw.app.syncAwake()
	bw.app.syncFollowAway()
	bw.app.redraw()
}

const biliMinWidth, biliMinHeight = 520, 320

// Share only the normal size. A shared StateKey would also reopen every
// sibling at the same position and in the same full-screen state.
func (a *app) biliWindowBounds(work mygo.Rectangle) mygo.Rectangle {
	size := a.settingsSave.biliWindowSize
	if size[0] < biliMinWidth || size[1] < biliMinHeight {
		size = [2]int{1180, 720}
	}
	w := max(biliMinWidth, min(size[0], work.Width))
	h := max(biliMinHeight, min(size[1], work.Height))
	x, y := max(0, work.Width-w)/2, max(0, work.Height-h)/2
	r := mygo.Rectangle{X: work.X + x, Y: work.Y + y, Width: w, Height: h}
	if a.bili == nil {
		return r
	}
	var taken []mygo.Rectangle
	for _, sibling := range a.bili.windows {
		if sibling.win != nil && !sibling.win.IsMinimized() {
			taken = append(taken, sibling.win.Bounds())
		}
	}
	// Alternate down-right and up-left so closing a middle window frees its slot.
	for i := 0; i <= len(taken); i++ {
		d := ((i + 1) / 2) * 28
		if i%2 == 0 {
			d = -d
		}
		r.X = work.X + x + min(x, max(-x, d))
		r.Y = work.Y + y + min(y, max(-y, d))
		if !slices.ContainsFunc(taken, func(b mygo.Rectangle) bool {
			return math.Abs(float64(b.X-r.X)) < 2 && math.Abs(float64(b.Y-r.Y)) < 2
		}) {
			break
		}
	}
	return r
}

func (bw *biliWindow) ensureOSWindow() {
	a := bw.app
	if a.win == nil || bw.win != nil {
		return
	}
	p := a.paletteFor(a.orbitIsDark(), modeBili)
	bw.winBg = p.bgHex
	r := a.biliWindowBounds(mygo.Screen.DisplayMatching(a.win.Bounds()).WorkArea)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           tl(bw.title()),
		Position:        &mygo.Point{X: r.X, Y: r.Y},
		Width:           r.Width,
		Height:          r.Height,
		MinWidth:        biliMinWidth,
		MinHeight:       biliMinHeight,
		BackgroundColor: p.bgHex,
		Content:         ui.View(bw.view),
	})
	bw.win = w
	last := [2]int{r.Width, r.Height}
	w.OnResize(func() {
		if bw.win != w || w.IsFullScreen() || w.IsMaximized() || w.IsMinimized() {
			return
		}
		width, height := w.Size()
		size := [2]int{width, height}
		if width >= biliMinWidth && height >= biliMinHeight && size != last {
			last = size
			a.settingsSave.biliWindowSize = size
			a.saveSettings()
		}
	})
	w.SetAlwaysOnTop(bw.pinned)
	w.OnMinimize(func() {
		bw.awayMin = true
		a.syncFollowAway()
	})
	w.OnRestore(func() {
		bw.awayMin = false
		a.syncFollowAway()
	})
	w.OnBlur(func() {
		bw.awayOff = true
		a.syncFollowAway()
	})
	w.OnFocus(func() {
		bw.recordFocus()
		bw.awayOff = false
		a.cameBack()
		a.syncFollowAway()
	})
	w.OnLeaveFullScreen(func() {
		if bw.win == w {
			bw.theater = false
			w.SetAlwaysOnTop(bw.pinned)
			bw.invalidate()
		}
	})
	// Detach AVPlayerLayer before the native NSWindow is destroyed (macOS).
	w.OnClose(func(*mygo.CloseEvent) {
		if bw.win == w {
			bw.teardownPlayer()
		}
	})
	w.OnClosed(func() {
		if bw.win == w {
			bw.win = nil
			bw.close()
		}
	})
}

func (bw *biliWindow) pictureInput(bp *biliPlayer) func(ui.InputEvent) bool {
	a := bw.app
	return func(ev ui.InputEvent) bool {
		if a.pictureClickInput(ev, bw.toggleFullScreen, bw.toggleTheater) {
			return true
		}
		switch {
		case ev.Kind == ui.InputPointerDown && ev.Button == 0:
			bw.blurClick.onPointerDown(a.clockNow(), ev.Clicks, a.blurResume != nil)
			return true
		case ev.Kind == ui.InputPointerUp && ev.Button == 0:
			suppressed := bw.blurClick.onPointerUp(a.clockNow(), ev.Clicks, ev.Canceled, true)
			if !ev.Canceled {
				if !suppressed {
					a.biliTogglePlayFor(bp)
				}
				if ev.Clicks == 2 {
					bw.toggleFullScreen()
				}
			}
			return true
		}
		if d, ok := bw.app.wheelVolume(ev); ok {
			bw.nudgeVolume(d)
			return true
		}
		return false
	}
}

func (bw *biliWindow) escape() {
	if bw.picViewer.open {
		bw.picViewer.open = false
		return
	}
	if bw.dlPickerOpen {
		bw.dlPickerOpen = false
		return
	}
	if bp := bw.player; bp != nil {
		if bp.favOpen {
			bp.favOpen = false
			return
		}
		if bp.chaptersOpen {
			bp.chaptersOpen = false
			return
		}
		if bp.audioOpen || bp.qualityOpen || bp.speedOpen || bp.volumeOpen || bp.dmSettingsOpen || bp.subtitleOpen || bp.coinOpen || bp.sponsor.menuOpen || bp.accel.menuOpen {
			bp.audioOpen, bp.qualityOpen, bp.speedOpen, bp.volumeOpen, bp.dmSettingsOpen, bp.subtitleOpen, bp.coinOpen = false, false, false, false, false, false, false
			bp.sponsor.menuOpen, bp.accel.menuOpen = false, false
			return
		}
	}
	if bw.theater || bw.fullScreen() {
		bw.setFullScreen(false)
	}
}

func (bw *biliWindow) drawBoostBadge(c *ui.Context) {
	if !bw.fwd.boosted {
		return
	}
	ui.Row(c.Key("boost")).Absolute().Top(18).Left(0).Right(0).Justify(ui.Center).PassThrough().ZIndex(20).Children(func() {
		ui.Row(c).Height(30).PaddingX(14).Radius(15).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.55)).Children(func() {
			ui.Text(c, tl(fmt.Sprintf("%g 倍速播放中 ▸▸", bw.app.boostRateValue()))).FontSize(13).FontWeight(600).TextColor(white)
		})
	})
}

func (bw *biliWindow) drawStageIndicator(c *ui.Context) {
	in := &bw.indicator
	if in.label == "" {
		return
	}
	in.drawn = true
	if in.at.IsZero() {
		in.at = c.Now()
	}
	p := float32(c.Now().Sub(in.at)) / float32(indicatorFade)
	if p >= 1 {
		*in = indicator{}
		return
	}
	c.AnimationFrame()
	p *= p
	ui.Row(c.Key("stage-indicator")).Absolute().Top(bw.app.stageIndicatorTop()).Left(20).PassThrough().ZIndex(20).Children(func() {
		ui.Row(c).AlignItems(ui.Baseline).Gap(6).PaddingY(6).PaddingX(14).Radius(100).
			Background(ui.RGBA(0, 0, 0, 0.65)).Border(1, white.Alpha(0.2)).
			Opacity(1-p).Scale(0.97+0.06*p, 0.97+0.06*p).TransformOrigin(0, 0.5).Children(func() {
			if in.value == "" {
				ui.Text(c, tl(in.label)).FontSize(13).FontWeight(600).TextColor(white)
				return
			}
			ui.Text(c, tl(in.label)).FontSize(12).TextColor(white.Alpha(0.75))
			ui.Text(c, tl(in.value)).FontSize(16).FontWeight(600).FontFeatures("tnum").TextColor(white)
		})
	})
}

func (bw *biliWindow) registerShortcuts(c *ui.Context, root ui.Element, blocked bool) {
	a := bw.app
	bp := bw.player

	if bw.fwd.held {
		if !anyKeyDown(c, a.bound(actSeekForward).combos) {
			switch {
			case bw.fwd.boosted && !bw.fwd.byKey:
				bw.fwd.boosted = false
				bw.applyRate()
			case !bw.fwd.stepAt.IsZero(): // it stepped while held
			case bp != nil && bp.pl.vp != nil && !bp.finished:
				paused := bp.paused
				a.biliSeek(bp, bp.currentPos()+a.seekStep())
				if paused {
					a.biliTogglePlayFor(bp)
				}
				bw.indicate("快进", a.seekLabel(1))
			}
			bw.fwd.held = false
			bw.fwd.downAt, bw.fwd.stepAt = time.Time{}, time.Time{}
		} else if !bw.fwd.boosted && !blocked && bp != nil && bp.pl.vp != nil && !bp.finished {
			now := c.Now()
			switch left := bw.fwd.downAt.Add(boostHoldDelay).Sub(now); {
			case left > 0:
				c.After(left)
			case a.holdForward == holdSeek:
				if wait := bw.fwd.stepAt.Add(backEvery).Sub(now); wait > 0 {
					c.After(wait)
					break
				}
				bw.fwd.stepAt = now
				a.biliSeek(bp, bp.currentPos()+a.seekStep())
				bw.indicate("快进", a.seekLabel(1))
				c.After(backEvery)
			default:
				bw.fwd.boosted = true
				bw.applyRate()
				if bp.paused {
					a.biliTogglePlayFor(bp)
				}
			}
		}
	}
	if bw.fwd.byKey && !anyKeyDown(c, a.bound(actBoostHold).combos) {
		bw.fwd.boosted, bw.fwd.byKey = false, false
		bw.applyRate()
	}

	c.OnShortcut(0, ui.KeyEscape, bw.escape)
	c.OnWindowShortcut(ui.Cmd, ui.KeyW, func() {
		if !c.ShortcutRepeated() {
			bw.close()
		}
	})
	c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyT, func() {
		if !c.ShortcutRepeated() {
			bw.togglePin()
		}
	})
	c.OnWindowShortcut(ui.Cmd, ui.KeyEqual, func() { a.stepZoom(1); a.redraw() })
	c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyEqual, func() { a.stepZoom(1); a.redraw() })
	c.OnWindowShortcut(ui.Cmd, ui.KeyMinus, func() { a.stepZoom(-1); a.redraw() })
	c.OnWindowShortcut(ui.Cmd, ui.Key0, func() { a.stepZoom(0); a.redraw() })

	if blocked || bp == nil {
		return
	}

	toggle := func() {
		if !c.ShortcutRepeated() {
			a.biliTogglePlayFor(bp)
		}
	}
	for _, k := range a.bound(actPlayPause).combos {
		root.OnShortcut(k.mods, k.key, toggle)
		c.OnShortcut(k.mods, k.key, toggle)
	}

	bind := func(id keyActionID, fn func()) {
		for _, k := range a.bound(id).combos {
			c.OnShortcut(k.mods, k.key, a.onKey(c, id, fn))
		}
	}

	bind(actFullscreen, bw.toggleFullScreen)
	bind(actBiliFullscreen, bw.toggleFullScreen)
	bind(actTheater, bw.toggleTheater)
	bind(actBiliTheater, bw.toggleTheater)
	bind(actClear, func() { bw.setClear(!bw.clear) })
	bind(actBiliDrawer, func() { bp.drawerOpen = !bp.drawerOpen })
	bind(actBiliDanmaku, func() {
		a.toggleDanmaku(modeBili)
		a.biliEnsureDanmaku(bp)
		bw.indicate(onOff(a.dmHidden(modeBili), "已关闭弹幕", "已开启弹幕"), "")
	})
	bind(actBiliMute, bw.toggleMute)
	c.OnShortcut(0, ui.KeyM, func() {
		if !c.ShortcutRepeated() {
			bw.toggleMute()
		}
	})

	a.volumeKeys(c, true, bw.nudgeVolume)
	a.appMuteKeys(c)

	bind(actSpeedUp, func() { bw.nudgeSpeed(1) })
	bind(actSpeedDown, func() { bw.nudgeSpeed(-1) })
	bind(actSpeedReset, bw.resetSpeed)
	bind(actBiliPrev, func() { a.biliStepPartFor(bp, -1) })
	bind(actBiliNext, func() { a.biliStepPartFor(bp, 1) })

	interactable := bp.pgc == nil || (bp.video.AID > 0 && strings.HasPrefix(bp.video.BVID, "BV"))
	if interactable {
		bind(actBiliLike, func() { a.biliToggleLike(bp) })
		bind(actBiliTriple, func() {
			if bp.rel.Liked && bp.rel.Coins >= 2 && bp.rel.Favorited {
				bw.toast = "已三连"
				return
			}
			a.biliTripleVideo(bp)
		})
		bind(actBiliCoin, func() {
			if !a.biliRequireLogin("请先扫码登录 B 站账号") {
				return
			}
			if bp.rel.Coins >= 2 {
				bw.toast = "已达到本视频投币上限（2 币）"
				return
			}
			a.biliCoinVideo(bp, 1)
		})
		bind(actBiliFav, func() { a.biliOpenFavDialog(bp) })
		bind(actBiliLater, func() { a.biliAddWatchLaterFor(bp, bp.video.BVID) })
	}
	bind(actBiliFollow, func() { a.biliToggleFollow(bp) })

	if len(bp.chapters) > 0 {
		c.OnShortcut(0, ui.KeyO, func() {
			if !c.ShortcutRepeated() {
				a.biliToggleChaptersMenu(bp)
			}
		})
	}

	if bp.pl.vp != nil {
		bind(actSeekStart, func() {
			a.biliSeek(bp, 0)
			bw.indicate("回到开头", "00:00")
		})
		back := func() {
			if now := time.Now(); !c.ShortcutRepeated() || now.Sub(bw.fwd.backAt) >= backEvery {
				bw.fwd.backAt = now
				a.biliSeek(bp, bp.currentPos()-a.seekStep())
				bw.indicate("快退", a.seekLabel(-1))
			}
		}
		for _, k := range a.bound(actSeekBack).combos {
			c.OnShortcut(k.mods, k.key, back)
		}
		forward := func() {
			if !c.ShortcutRepeated() && !bw.fwd.held {
				bw.fwd.held = true
				bw.fwd.downAt = c.Now()
				c.After(boostHoldDelay)
			}
		}
		for _, k := range a.bound(actSeekForward).combos {
			c.OnShortcut(k.mods, k.key, forward)
		}
		boost := func() {
			if c.ShortcutRepeated() || bw.fwd.boosted || bp.finished {
				return
			}
			bw.fwd.boosted, bw.fwd.byKey = true, true
			bw.applyRate()
			if bp.paused {
				a.biliTogglePlayFor(bp)
			}
		}
		for _, k := range a.bound(actBoostHold).combos {
			c.OnShortcut(k.mods, k.key, boost)
		}
	}
}

func (bw *biliWindow) topBar(c *ui.Context) {
	a := bw.app
	ui.Row(c.Key("bili-win-topbar")).Height(44).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).DragWindow().Children(func() {
		if !a.commentsBelow {
			a.biliWatchLayoutToggle(c)
		}
		ui.Spacer(c)
		pinLabel := onOff(bw.pinned, "取消置顶", "置顶")
		if iconButton(c.Key("bili-win-pin"), onOff(bw.pinned, iconPinFilled, iconPin), 15, onOff(bw.pinned, pal.accent, pal.text), pinLabel).
			Tooltip(tl(onOff(bw.pinned, "取消置顶播放窗口", "置顶播放窗口"))).Clicked() {
			bw.togglePin()
		}
	})
}

func (bw *biliWindow) view(c *ui.Context) {
	a := bw.app
	b := a.bili
	prevPal := pal
	defer func() { pal = prevPal }()

	pal = a.paletteFor(a.orbitIsDark(), modeBili)
	t := onOff(pal.dark, baseDark, baseLight)
	t.Background, t.Text, t.TextMuted = ui.Color{}, pal.text, pal.muted
	t.Accent, t.AccentText = pal.accent, white
	t.Inverse, t.InverseText = onOff(pal.dark, white, ui.Hex("#11141e")), onOff(pal.dark, ui.Hex("#11141e"), white)
	t.Selection = pal.accent.Alpha(0.35)
	t.Font = a.effectiveUIFont()
	if bw.win != nil && bw.winBg != pal.bgHex {
		bw.winBg = pal.bgHex
		_ = bw.win.SetBackgroundColor(pal.bgHex)
	}
	c.SetZoom(a.fitZoom())
	c.SetTheme(&t)

	a.syncAwake()

	bp := bw.player
	if bp != nil && len(bp.chapters) == 0 {
		bp.chaptersOpen = false
	}

	bw.video.begin(bw.win)
	if bp != nil {
		part := bp.partIdx
		if bp.pgc != nil {
			part = bp.pgcEpIdx
		}
		bw.rot.show(rotationTarget{bp, part}, bp.pl.vp)
	} else {
		bw.rot.show(rotationTarget{}, nil)
	}
	bw.video.rotation = &bw.rot
	defer bw.video.end()
	modalOpen := (bp != nil && bp.favOpen) || bw.dlPickerOpen || bw.picViewer.open
	bw.video.off = bp == nil || modalOpen

	inputFocused := bp != nil && (c.Focused(bp.dmInputBox) || c.Focused(bp.cmInputBox))

	root := ui.Box(c.Key(fmt.Sprintf("bili-win-root-%d", bw.id))).Fill().Font(t.Font)
	bw.registerShortcuts(c, root, modalOpen || inputFocused)
	if bw.closed {
		return
	}
	bp = bw.player

	root.Children(func() {
		bw.video.background(c, pal.bg)
		if bw.closed || bp == nil || b == nil {
			return
		}
		if bw.theater {
			ui.Row(c.Key("bili-theater-row")).Fill().AlignItems(ui.Stretch).Children(func() {
				a.biliRenderPlayer(c, b, bp)
			})
		} else {
			ui.Column(c.Key("bili-win-shell")).Fill().Children(func() {
				bw.topBar(c)
				if bw.closed || bw.player == nil {
					return
				}
				ui.Column(c.Key("bili-win-body")).Grow(1).MinHeight(0).Children(func() {
					a.biliRenderPlayer(c, b, bw.player)
				})
			})
		}
		if bw.closed || bw.player == nil {
			return
		}
		a.biliFavDialogFor(c, bw.player)
		a.biliDownloadPickerDialogFor(c, b, bw.player)
	})

	a.picViewerDialogFor(c, &bw.picViewer, bw.win, func(msg string) { a.biliNotify(bp, msg) })
	if bw.indicator.fresh && !bw.indicator.drawn {
		c.AddToast(ui.Toast{ID: "indicator", Title: tl(strings.TrimSpace(bw.indicator.label + " " + bw.indicator.value))})
		bw.indicator = indicator{}
	}
	bw.indicator.fresh, bw.indicator.drawn = false, false

	if bw.toast != "" {
		log.Printf("biliWin(%d) toast: %s", bw.id, bw.toast)
		c.Toast(tl(bw.toast))
		bw.toast = ""
	}
}
