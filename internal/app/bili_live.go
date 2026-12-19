package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/bili"
	"douyin/internal/media"
)

const biliLiveMaxMessages = 300

type biliLiveList struct {
	items   []bili.LiveRoom
	seen    map[int64]bool
	page    int
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	list    ui.ListState
}

func newBiliLiveList() *biliLiveList {
	return &biliLiveList{seen: map[int64]bool{}, page: 1, hasMore: true}
}

func (l *biliLiveList) reset() {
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

func (l *biliLiveList) appendUnique(items []bili.LiveRoom) {
	if l.seen == nil {
		l.seen = map[int64]bool{}
	}
	for _, r := range items {
		if r.RoomID > 0 {
			if l.seen[r.RoomID] {
				continue
			}
			l.seen[r.RoomID] = true
		}
		l.items = append(l.items, r)
	}
}

type biliLivePlayer struct {
	room      bili.LiveRoom
	pb        bili.LivePlayback
	wantQN    int
	pl        players
	loading   bool
	cancel    context.CancelFunc
	loadGen   int
	errMsg    string
	paused    bool
	audioOnly bool

	hud            hgStageHUD
	qualityOpen    bool
	volumeOpen     bool
	subtitleOpen   bool
	dmSettingsOpen bool
	drawerOpen     bool
	drawerInit     bool
	drawerFull     theaterDrawer

	following  bool
	followBusy bool

	// Real-time WebSocket danmaku & live chat
	startedAt   time.Time
	wsStop      func()
	wsGen       int
	wsOnline    bool
	msgSeq      int64
	messages    []liveChatItem
	bullets     []dmBullet     // live bullets with monotonic Seq, Color, and Mode fed to GPU danmakuLayer
	screenDMs   []bili.Danmaku // retained alongside bullets for legacy callers/tests
	dm          dmField
	chatList    ui.ListState
	chatDraft   string
	chatBox     ui.Handle
	chatSending bool
}

func (lp *biliLivePlayer) releaseStream() {
	if lp == nil {
		return
	}
	if lp.cancel != nil {
		lp.cancel()
		lp.cancel = nil
	}
	lp.loading = false
	lp.loadGen++
	lp.pl.close()
	lp.pl = players{}
}

func (lp *biliLivePlayer) closeAll() {
	if lp == nil {
		return
	}
	lp.releaseStream()
	lp.wsGen++
	if lp.wsStop != nil {
		lp.wsStop()
		lp.wsStop = nil
	}
	lp.wsOnline = false
}

func (lp *biliLivePlayer) applyVolume(gain float64, muted bool) {
	if lp == nil {
		return
	}
	if lp.pl.live != nil {
		lp.pl.live.SetLoudnessNorm(loudnessNormNow.Load())
		lp.pl.live.SetMuted(muted)
		lp.pl.live.SetVolume(gain)
	}
	if cp, ok := lp.pl.vp.(hgClockPlayer); ok {
		cp.SetMuted(muted)
		cp.SetVolume(gain)
	}
}

func (a *app) biliLivePlaying() bool {
	if a.mode != modeBili || a.bili == nil {
		return false
	}
	top := a.bili.top()
	return top != nil && top.kind == biliPageLive
}

// biliReleaseLive tears down the active live room without leaving full screen
// or theater, so opening another video/PGC/live keeps the current window state (#281).
func (a *app) biliReleaseLive() {
	if a.bili != nil && a.bili.live != nil {
		a.bili.live.closeAll()
		a.bili.live = nil
	}
	a.clearDanmakuCanvases()
	a.dropPicture(modeBili)
}

func (a *app) biliStopLive() {
	a.biliReleaseLive()
	a.setPip(false) // as biliStopPlayer (#297)
	if a.theater {
		a.setFullScreen(false)
	}
}

func (b *biliApp) activeLiveList() *biliLiveList {
	if b.root == biliRootLiveFollowing {
		return b.liveFollowing
	}
	return b.liveLobby
}

func (a *app) biliLoadLiveLobby(reset bool) {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	load := b.svc.LiveRecommend
	if b.root == biliRootLiveFollowing {
		if !b.signedIn {
			return
		}
		load = b.svc.LiveFollowing
	}
	l := b.activeLiveList()
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen, reqPage := l.gen, max(1, l.page)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, hasMore, err := load(ctx, reqPage)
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

// biliOpenLive enters a Bilibili live room, resolves its HLS-TS stream, and
// connects the real-time WebSocket danmaku feed.
func (a *app) biliOpenLive(room bili.LiveRoom) {
	if room.RoomID <= 0 {
		return
	}
	b := a.ensureBili()
	a.biliReleasePlayer()
	a.biliReleaseLive()

	lp := &biliLivePlayer{
		room:      room,
		startedAt: time.Now(),
	}
	p := &biliPage{
		kind:  biliPageLive,
		title: biliFirstNonEmpty(room.Title, fmt.Sprintf("直播间 %d", room.RoomID)),
		live:  room,
	}
	if top := b.top(); top != nil && top.kind == biliPageLive {
		b.stack[len(b.stack)-1] = p
	} else {
		b.stack = append(b.stack, p)
	}
	b.live = lp

	a.biliLoadLiveInfo(lp, p)
	a.biliLoadLiveStream(lp)
	a.biliConnectLiveWS(lp)
}

func (a *app) biliLoadLiveInfo(lp *biliLivePlayer, p *biliPage) {
	b := a.bili
	if b == nil || b.svc == nil || lp == nil {
		return
	}
	roomID, svc := lp.room.RoomID, b.svc
	signedIn := b.signedIn
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		info, err := svc.LiveRoomInfo(ctx, roomID)
		var (
			following bool
			prof      bili.SpaceProfile
			hasProf   bool
		)
		uid := lp.room.UID
		if err == nil && info.UID > 0 {
			uid = info.UID
		}
		if uid > 0 && lp.room.UName == "" {
			if sp, perr := svc.SpaceProfile(ctx, uid); perr == nil && sp.Name != "" {
				prof = sp
				hasProf = true
			}
		}
		if signedIn && uid > 0 {
			following, _ = svc.AuthorRelation(ctx, uid)
		}
		cancel()
		a.post(func() {
			if a.bili != b || b.live != lp {
				return
			}
			if err == nil {
				if info.Title != "" {
					lp.room.Title = info.Title
					if p != nil {
						p.title = info.Title
					}
				}
				if info.UID > 0 {
					lp.room.UID = info.UID
				}
				if info.Cover != "" {
					lp.room.Cover = info.Cover
				}
				if info.AreaName != "" {
					lp.room.AreaName = info.AreaName
				}
				if info.Online > 0 {
					lp.room.Online = info.Online
				}
				lp.room.LiveStatus = info.LiveStatus
			}
			if hasProf {
				lp.room.UName = prof.Name
				if lp.room.Face == "" {
					lp.room.Face = prof.Avatar
				}
			}
			lp.following = following
		})
	}()
}

func (a *app) openBiliLiveDefault(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error) {
	var pl players
	var err error
	opts.LoudnessNorm = loudnessNormNow.Load()
	if native {
		pl.live, err = media.OpenNativeWithOptions(ctx, rawURL, opts, false)
	} else {
		pl.live, err = media.OpenLiveWithOptions(ctx, rawURL, opts)
	}
	if err != nil {
		return players{}, err
	}
	stream := pl.live
	stop := context.AfterFunc(ctx, func() { stream.Close() })
	newPlayer := newStreamPlayer
	if native {
		newPlayer = newNativePlayer
	}
	vp, err := newPlayer(stream, false)
	stop()
	if err == nil {
		pl.vp = vp
		err = ctx.Err()
	} else if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		pl.close()
		return players{}, err
	}
	return pl, nil
}

func (a *app) biliLoadLiveStream(lp *biliLivePlayer) {
	if lp != nil {
		a.biliOpenLiveLine(lp, 0, lp.audioOnly)
	}
}

func (a *app) biliOpenLiveLine(lp *biliLivePlayer, first int, audioOnly bool) {
	b := a.bili
	if b == nil || b.svc == nil || lp.room.RoomID <= 0 {
		return
	}
	// Keep the active feed and chat running until the replacement is ready.
	switching := lp.audioOnly != audioOnly && lp.pl.vp != nil
	if switching {
		if lp.loading {
			return
		}
		lp.loadGen++
	} else {
		lp.releaseStream()
	}
	ctx, cancel := context.WithCancel(context.Background())
	lp.cancel = cancel
	lp.loading = true
	lp.errMsg = ""
	gen, roomID, qn, svc := lp.loadGen, lp.room.RoomID, lp.wantQN, b.svc
	pauseOnOpen := a.pauseOnOpen()
	native := a.win != nil && media.NativeAvailable
	openFn := a.openBiliStream
	if audioOnly {
		openFn = a.biliAudioOpener(true)
		native = false
	} else if openFn == nil {
		openFn = a.openBiliLiveDefault
	}

	pb := lp.pb
	go func() {
		var err error
		if first == 0 {
			rctx, rcancel := context.WithTimeout(ctx, biliRequestTimeout)
			if audioOnly {
				if provider, ok := svc.(interface {
					LiveAudioURL(context.Context, int64) (bili.LivePlayback, error)
				}); ok {
					pb, err = provider.LiveAudioURL(rctx, roomID)
				} else {
					err = errors.New("此直播间没有独立音轨")
				}
			} else {
				pb, err = svc.LivePlayURL(rctx, roomID, qn)
			}
			rcancel()
		}
		var pl players
		if err == nil && first >= len(pb.URLs) {
			err = errors.New("未获取到直播流地址")
		}
		if err == nil {
			opts := media.StreamOptions{
				Headers: pb.MediaHeaders,
				Client:  svc.MediaClient(),
			}
			var lastErr error
			for i := first; i < len(pb.URLs); i++ {
				u := pb.URLs[i]
				if ctx.Err() != nil {
					lastErr = ctx.Err()
					break
				}
				attemptCtx := ctx
				var attemptCancel context.CancelFunc
				if audioOnly || i < len(pb.URLs)-1 {
					attemptCtx, attemptCancel = context.WithTimeout(ctx, 12*time.Second)
				}
				p, perr := openFn(attemptCtx, u, opts, native)
				if attemptCancel != nil {
					attemptCancel()
				}
				if perr == nil {
					pl = p
					pl.stream = i // the address 外部播放 hands over
					lastErr = nil
					break
				}
				lastErr = perr
			}
			err = lastErr
		}

		a.post(func() {
			if a.bili != b || b.live != lp || lp.loadGen != gen || ctx.Err() != nil {
				pl.close()
				cancel()
				return
			}
			lp.loading = false
			lp.cancel = nil
			cancel()
			if switching && err != nil {
				pl.close()
				a.toast = onOff(audioOnly, "无法播放独立音轨，继续播放视频", "无法恢复视频，继续播放音频")
				return
			}
			if pb.Quality > 0 || len(pb.AcceptQualities) > 0 {
				lp.pb = pb
			}
			if err != nil {
				pl.close()
				lp.errMsg = err.Error()
				return
			}
			if switching {
				lp.pl.close()
			}
			lp.audioOnly = audioOnly
			lp.pb = pb
			lp.pl = pl
			lp.errMsg = ""
			if first == 0 {
				lp.paused = pauseOnOpen() || (switching && lp.paused)
			}
			if lp.paused {
				lp.pl.pause()
				return
			}
			volumeNow.Store(a.loudness())
			lp.pl.vp.Play()
			lp.applyVolume(a.sound(modeBili))
			if lp.pl.live != nil {
				lp.pl.live.Play()
			}
		})
	}()
}

func (a *app) biliConnectLiveWS(lp *biliLivePlayer) {
	b := a.bili
	if b == nil || b.svc == nil || lp == nil || lp.room.RoomID <= 0 {
		return
	}
	if lp.wsStop != nil {
		lp.wsStop()
		lp.wsStop = nil
	}
	lp.wsGen++
	gen, roomID, svc := lp.wsGen, lp.room.RoomID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		stopFn, err := svc.LiveConnect(ctx, roomID, func(ev bili.LiveEvent) {
			a.post(func() {
				if a.bili != b || b.live != lp || lp.wsGen != gen {
					return
				}
				a.biliHandleLiveEvent(lp, ev)
			})
		})
		cancel()
		a.post(func() {
			if a.bili != b || b.live != lp || lp.wsGen != gen {
				if stopFn != nil {
					stopFn()
				}
				return
			}
			if err != nil {
				return
			}
			lp.wsStop = stopFn
			lp.wsOnline = true
		})
	}()
}

func biliLiveBullet(d bili.Danmaku) dmBullet {
	mode := uint8(1)
	if d.Mode > 0 && d.Mode <= math.MaxUint8 {
		mode = uint8(d.Mode)
	}
	var seq uint64
	if d.ID > 0 {
		seq = uint64(d.ID)
	}
	return dmBullet{
		At:    d.At,
		Text:  d.Text,
		Color: d.Color,
		Mode:  mode,
		Seq:   seq,
	}
}

func (a *app) biliLiveApply(lp *biliLivePlayer, d bili.Danmaku) {
	if lp == nil || d.Text == "" {
		return
	}
	if d.ID <= 0 {
		lp.msgSeq++
		d.ID = lp.msgSeq
	}
	if d.Mode <= 0 {
		d.Mode = 1
	}
	b := biliLiveBullet(d)
	lp.bullets = append(lp.bullets, b)
	lp.screenDMs = append(lp.screenDMs, d)
	if drop := len(lp.bullets) - biliLiveMaxMessages; drop > 0 {
		for _, old := range lp.bullets[:drop] {
			lp.dm.drop(old)
		}
		lp.bullets = slices.Delete(lp.bullets, 0, drop)
		if dropSD := len(lp.screenDMs) - biliLiveMaxMessages; dropSD > 0 {
			lp.screenDMs = slices.Delete(lp.screenDMs, 0, dropSD)
		}
		flightDur := lp.dm.flight
		if flightDur <= 0 {
			flightDur = a.dmVideoFlight()
		}
		lp.dm.prune(d.At, flightDur)
	}
}

func (a *app) biliHandleLiveEvent(lp *biliLivePlayer, ev bili.LiveEvent) {
	if lp == nil {
		return
	}
	if ev.Kind == bili.LiveEventPopularity {
		if int64(ev.Popularity) > 0 {
			lp.room.Online = int64(ev.Popularity)
		}
		return
	}
	if ev.Kind == bili.LiveEventSuperChatDelete {
		return
	}
	lp.msgSeq++
	at := time.Since(lp.startedAt)
	chatKind := liveChatMessage
	switch ev.Kind {
	case bili.LiveEventSuperChat:
		chatKind = liveChatSuperChat
	case bili.LiveEventGift:
		chatKind = liveChatGift
	case bili.LiveEventStatus, bili.LiveEventInteract:
		chatKind = liveChatNotice
	}
	lp.messages = append(lp.messages, liveChatItem{
		Key:      lp.msgSeq,
		Kind:     chatKind,
		User:     ev.User,
		Text:     ev.Text,
		Color:    ev.Color,
		GiftName: ev.GiftName,
		GiftNum:  ev.GiftNum,
		Price:    ev.PriceCNY,
	})
	if len(lp.messages) > biliLiveMaxMessages {
		lp.messages = lp.messages[len(lp.messages)-biliLiveMaxMessages:]
	}
	if ev.Kind == bili.LiveEventDanmaku && ev.Text != "" {
		a.biliLiveApply(lp, bili.Danmaku{
			ID:    lp.msgSeq,
			At:    at,
			Mode:  1,
			Color: ev.Color,
			Text:  ev.Text,
		})
	}
}

func (a *app) biliSendLiveChat(lp *biliLivePlayer) {
	if !a.biliRequireLogin("登录后可发送直播弹幕") || lp == nil || lp.chatSending {
		return
	}
	text := strings.TrimSpace(lp.chatDraft)
	if text == "" {
		return
	}
	b := a.bili
	lp.chatSending = true
	roomID, svc := lp.room.RoomID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.SendLiveDanmaku(ctx, roomID, text)
		cancel()
		a.post(func() {
			if a.bili != b || b.live != lp {
				return
			}
			lp.chatSending = false
			if err != nil {
				a.toast = err.Error()
				return
			}
			lp.chatDraft = ""
			if lp.wsOnline {
				return // B 站回执没有消息 ID，在线时只显示房间推送。
			}
			a.biliHandleLiveEvent(lp, bili.LiveEvent{
				Kind:  bili.LiveEventDanmaku,
				User:  biliFirstNonEmpty(b.account.Name, "我"),
				Text:  text,
				Color: 0xFFFFFF,
			})
		})
	}()
}

func (a *app) biliToggleLivePlay() {
	if a.bili == nil || a.bili.live == nil {
		return
	}
	lp := a.bili.live
	if lp.pl.vp == nil {
		return
	}
	a.blurClick.cancelArmed()
	lp.paused = !lp.paused
	if lp.paused {
		lp.pl.vp.Pause()
		if lp.pl.live != nil {
			lp.pl.live.Pause()
		}
	} else {
		volumeNow.Store(a.loudness())
		lp.pl.vp.Play()
		lp.applyVolume(a.sound(modeBili))
		if lp.pl.live != nil {
			lp.pl.live.Play()
		}
	}
}

// biliLiveSetQuality plays the room in opt's definition.
func (a *app) biliLiveSetQuality(lp *biliLivePlayer, opt bili.LiveQuality) {
	lp.wantQN = opt.QN
	a.toast = "直播清晰度：" + opt.Label
	a.biliLoadLiveStream(lp)
}

// biliLiveFly is the bullet comments flying over the room's picture, w×h,
// for a frame late as danmakuLayer gives it.
func (a *app) biliLiveFly(lp *biliLivePlayer, w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
	t := time.Since(lp.startedAt) - late
	if len(lp.bullets) == 0 && len(lp.screenDMs) > 0 {
		return flyDanmakuBulletsBy(a, &lp.dm, lp.screenDMs, biliLiveBullet, t, w, h, a.dmVideoFlight(), pt)
	}
	return flyDanmakuBullets(a, &lp.dm, lp.bullets, t, w, h, pt)
}

// --- Live Lobby View ---

func (a *app) biliLiveLobbyView(c *ui.Context, b *biliApp) {
	title, subtitle, action := "bilibili 直播", "原生 HLS 直播流与实时弹幕互动", "换一换"
	key, empty := "live-lobby", "暂无正在直播的房间"
	if b.root == biliRootLiveFollowing {
		title, subtitle, action = "关注直播", "只显示你关注且正在直播的 UP 主", "刷新"
		key, empty = "live-following", "关注的 UP 主暂未开播"
		if !b.signedIn {
			a.biliLoginRequiredCard(c, key, "登录查看关注直播", subtitle)
			return
		}
	}
	l := b.activeLiveList()
	winW, _ := a.roomSize(c)
	inset := biliFeedMargin(winW - a.pageLeft())
	ui.Row(c.Key("bili-live-bar")).Height(48).Padding(4, inset+barGutter, 4, inset).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl(title)).FontSize(17).FontWeight(700).TextColor(pal.strong)
		ui.Text(c, tl(subtitle)).FontSize(12.5).TextColor(pal.faint).Grow(1).SingleLine()
		rb := ui.ButtonBase(c.Key("bili-live-refresh")).Height(30).PaddingX(12).Gap(5).Radius(6).
			AlignItems(ui.Center).FocusRing(false).Label(tl(action))
		rb.Background(onOff(rb.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
		rb.Children(func() {
			spinningRefresh(c, rb, iconRefresh, 13).TextColor(onOff(rb.Hovered(), pal.accent, pal.text))
			ui.Text(c, tl(action)).FontSize(12.5).FontWeight(500).TextColor(onOff(rb.Hovered(), pal.accent, pal.text)).SingleLine()
		})
		if rb.Clicked() {
			a.biliLoadLiveLobby(true)
		}
	})
	a.biliLiveRoomGrid(c, b, key, l, empty, func() {
		a.biliLoadLiveLobby(false)
	}, func() {
		a.biliLoadLiveLobby(len(l.items) == 0)
	})
}

func (a *app) biliLiveRoomGrid(c *ui.Context, b *biliApp, key string, l *biliLiveList, emptyText string, onMore, onRetry func()) {
	if l == nil {
		return
	}
	w, _ := a.roomSize(c)
	inset := biliFeedMargin(w - a.pageLeft())
	inner := max(480, w-a.pageLeft()-inset*2-barGutter)
	cols := max(3, min(5, int((inner+18)/(248+18))))
	nRows := 0
	if len(l.items) > 0 {
		nRows = (len(l.items) + cols - 1) / cols
	}
	totalRows := nRows + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nRows {
			return "live-foot"
		}
		return row
	}

	a.registerBackToTopList(&l.list)
	ui.List(c.Key("bili-live-grid:"+key), &l.list, totalRows, func(row int) {
		if row >= nRows-2 && l.hasMore && !l.loading && l.err == "" && onMore != nil {
			onMore()
		}
		if row == nRows {
			ui.Column(c.Key("blive-foot")).Padding(16, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if l.err != "" {
					a.biliErrorBanner(c, key, l.err, onRetry)
					return
				}
				txt := ""
				switch {
				case l.loading:
					txt = "载入直播间中…"
				case l.loaded && len(l.items) == 0:
					txt = emptyText
				case l.loaded && !l.hasMore:
					txt = "没有更多直播间了"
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
				if idx < len(l.items) {
					a.biliLiveCard(c.Key(fmt.Sprintf("blc:%d:%d", idx, l.items[idx].RoomID)), b, l.items[idx]).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(6, 0, 0, 0)
}

func (a *app) biliLiveCard(c *ui.Context, b *biliApp, r bili.LiveRoom) ui.Element {
	return ui.Column(c).AlignItems(ui.Stretch).Gap(6).Children(func() {
		mainBtn := ui.ButtonBase(c.Key("blive-main")).Column().AlignItems(ui.Stretch).Justify(ui.Start).Gap(8).FocusRing(false).Label(tl(r.Title))
		mainBtn.Children(func() {
			cover := ui.Box(c).AspectRatio(16.0/9.0).Radius(6).Clip().Background(pal.well).
				Border(1, onOff(mainBtn.Hovered(), pal.cardHoverBd, pal.cardBorder))
			cover.Children(func() {
				if bmp := b.img.getSized(bili.ResizeImageURL(r.Cover, 640, 360), coverEdge); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
				// Top-left LIVE pill
				ui.Row(c).Absolute().Top(6).Left(6).Padding(2, 6).Gap(4).Radius(4).AlignItems(ui.Center).Background(pal.accent).Children(func() {
					ui.Box(c).Size(5, 5).Radius(3).Background(white)
					ui.Text(c, "LIVE").FontSize(9.5).FontWeight(800).TextColor(white).SingleLine()
				})
				ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(22, 8, 6, 8).Gap(8).AlignItems(ui.Center).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.72), 180).Children(func() {
					if r.AreaName != "" {
						ui.Text(c, tl(r.AreaName)).FontSize(11).FontWeight(500).TextColor(white).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					} else {
						ui.Spacer(c)
					}
					if r.Online > 0 {
						ui.Text(c, tl("人气 "+biliCount(r.Online))).FontSize(11).FontWeight(600).TextColor(white).SingleLine()
					}
				})
			})
			ui.Box(c).Height(38).Children(func() {
				ui.Text(c, tl(r.Title)).FontSize(14).FontWeight(500).
					TextColor(onOff(mainBtn.Hovered(), pal.accent, pal.strong)).MaxLines(2)
			})
		})
		if mainBtn.Clicked() {
			a.biliOpenLive(r)
		}

		upBtn := ui.ButtonBase(c.Key("blive-up")).Row().Gap(6).AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(r.UName))
		upBtn.Children(func() {
			a.biliAvatar(c, b, r.Face, r.UName, 18)
			ui.Text(c, tl(r.UName)).FontSize(12).TextColor(onOff(upBtn.Hovered(), pal.accent, pal.faint)).SingleLine().Grow(1).Shrink(1).MinWidth(0)
		})
		if upBtn.Clicked() {
			if r.UID > 0 {
				a.biliOpenSpace(r.UID, r.UName, r.Face)
			} else {
				a.biliOpenLive(r)
			}
		}
	})
}

// --- Authentic live.bilibili.com Two-Column Live Room ---

func (a *app) biliLivePlayerView(c *ui.Context, b *biliApp, p *biliPage) {
	lp := b.live
	if lp == nil {
		lp = &biliLivePlayer{room: p.live, startedAt: time.Now()}
		b.live = lp
	}
	winW, _ := a.roomSize(c)
	if !lp.drawerInit {
		lp.drawerOpen = lp.drawerFull.start(a.theater, winW >= biliDrawerDefaultMinW)
		lp.drawerInit = true
	}
	lp.drawerFull.follow(a.theater, &lp.drawerOpen)

	below := a.commentsBelow && lp.drawerOpen // 互动面板位置 下方: the chat under the video (#325)
	if a.theater && below {
		a.theaterBelow(c, "bili-live-theater-below", func() { a.biliLiveStage(c, b, lp, false) }, func() { a.biliLiveDrawer(c, b, lp, true) })
		return
	}
	if a.theater {
		row := ui.Row(c.Key("bili-live-row")).Grow(1).AlignItems(ui.Stretch)
		row.Children(func() {
			a.biliLiveStage(c, b, lp, false)
			if lp.drawerOpen {
				a.theaterSide(c, "bili-live-theater-drawer", 332, func() { a.biliLiveDrawer(c, b, lp, true) })
			}
		})
		return
	}

	inset := pageMargin(winW - a.pageLeft())
	// Main Column: Anchor Header Card directly above 16:9 Live Video Stage
	liveMain := func() {
		ui.Column(c.Key("bili-live-main")).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.biliLiveHeaderBar(c, b, lp)
			a.biliLiveStage(c, b, lp, true)
		})
	}
	if below {
		ui.Column(c.Key("bili-live-below")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Children(func() {
			a.belowSplit(c, "bili-live-below", 320, liveMain, func() { a.biliLiveDrawer(c, b, lp, false) })
		})
		return
	}
	ui.Row(c.Key("bili-live-row")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Gap(16).AlignItems(ui.Stretch).Children(func() {
		liveMain()
		// Right Chat Sidebar: 直播互动
		if lp.drawerOpen {
			a.biliLiveDrawer(c, b, lp, false)
		}
	})
}

func (a *app) biliLiveFollowButton(c *ui.Context, b *biliApp, lp *biliLivePlayer) {
	if lp.room.UID <= 0 {
		return
	}
	lbl := onOff(lp.following, "已关注", "+ 关注")
	fb := ui.ButtonBase(c.Key("blive-follow")).Height(30).PaddingX(14).Radius(6).Center().FocusRing(false).Disabled(lp.followBusy).Label(tl(lbl))
	if lp.following {
		fb.Background(onOff(fb.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.hairline)
	} else {
		fb.Background(onOff(fb.Hovered(), pal.accent.Alpha(0.88), pal.accent))
	}
	fb.Children(func() {
		ui.Text(c, tl(lbl)).FontSize(12.5).FontWeight(600).TextColor(onOff(lp.following, pal.muted, white)).SingleLine()
	})
	if fb.Clicked() {
		a.biliToggleLiveFollow(lp)
	}
}

func (a *app) biliToggleLiveFollow(lp *biliLivePlayer) {
	b := a.bili
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || b == nil || b.svc == nil || lp == nil || lp.followBusy || lp.room.UID <= 0 {
		return
	}
	target := !lp.following
	lp.followBusy = true
	uid, svc := lp.room.UID, b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.FollowAuthor(ctx, uid, target)
		cancel()
		a.post(func() {
			if a.bili != b || b.live != lp {
				return
			}
			lp.followBusy = false
			if err != nil {
				a.toast = err.Error()
				return
			}
			lp.following = target
			if target {
				a.toast = "已关注 " + lp.room.UName
			} else {
				a.toast = "已取消关注"
			}
		})
	}()
}

func (a *app) biliLiveHeaderBar(c *ui.Context, b *biliApp, lp *biliLivePlayer) {
	ui.Row(c.Key("bili-live-head-bar")).Padding(12, 16).Gap(12).Radius(8, 8, 0, 0).AlignItems(ui.Center).
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		avBtn := ui.ButtonBase(c.Key("blive-head-avatar")).FocusRing(false).Label(tl(biliFirstNonEmpty(lp.room.UName, "主播")))
		avBtn.Children(func() {
			a.biliAvatar(c, b, lp.room.Face, lp.room.UName, 44)
		})
		if avBtn.Clicked() && lp.room.UID > 0 {
			a.biliOpenSpace(lp.room.UID, lp.room.UName, lp.room.Face)
		}

		ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Height(20).PaddingX(7).Gap(4).Radius(4).AlignItems(ui.Center).Background(pal.accent).Children(func() {
					ui.Box(c).Size(5, 5).Radius(3).Background(white)
					ui.Text(c, tl("直播中")).FontSize(10.5).FontWeight(700).TextColor(white).SingleLine()
				})
				ui.Text(c, tl(biliFirstNonEmpty(lp.room.Title, fmt.Sprintf("直播间 %d", lp.room.RoomID)))).FontSize(16.5).FontWeight(700).
					TextColor(pal.strong).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			})
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				upBtn := ui.ButtonBase(c.Key("blive-open-space")).Row().Gap(4).AlignItems(ui.Center).FocusRing(false).Label(tl(biliFirstNonEmpty(lp.room.UName, "主播")))
				upBtn.Children(func() {
					ui.Text(c, tl(biliFirstNonEmpty(lp.room.UName, fmt.Sprintf("房间 %d", lp.room.RoomID)))).FontSize(12.5).FontWeight(500).
						TextColor(onOff(upBtn.Hovered(), pal.accent, pal.text)).SingleLine()
				})
				if upBtn.Clicked() && lp.room.UID > 0 {
					a.biliOpenSpace(lp.room.UID, lp.room.UName, lp.room.Face)
				}
				if lp.room.AreaName != "" {
					ui.Row(c).Height(19).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(pal.pillBg).Children(func() {
						ui.Text(c, tl(lp.room.AreaName)).FontSize(11).TextColor(pal.muted).SingleLine()
					})
				}
				ui.Text(c, tl("人气 "+biliCount(lp.room.Online))).FontSize(12).TextColor(pal.faint).SingleLine()
			})
		})

		if iconButton(c.Key("blive-share"), iconShare, 16, pal.muted, "复制直播间链接").Clicked() { // #309
			a.biliCopy(fmt.Sprintf("https://live.bilibili.com/%d", lp.room.RoomID), "已复制直播间链接")
		}
		a.biliLiveFollowButton(c, b, lp)
		if !lp.drawerOpen {
			sb := ui.ButtonBase(c.Key("blive-open-chat")).Height(30).PaddingX(10).Radius(6).Center().FocusRing(false).Label(tl("展开互动"))
			sb.Background(onOff(sb.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
				ui.Text(c, tl("展开互动")).FontSize(12).FontWeight(500).TextColor(pal.text).SingleLine()
			})
			if sb.Clicked() {
				lp.drawerOpen = true
			}
		}
	})
}

func (a *app) biliLiveStage(c *ui.Context, b *biliApp, lp *biliLivePlayer, attachHeader bool) {
	// Media Foundation can reject a live stream after open has succeeded.
	if !lp.loading && lp.pl.vp != nil && lp.pl.stream+1 < len(lp.pb.URLs) {
		if err := lp.pl.vp.Err(); err != nil && !errors.Is(err, io.EOF) {
			a.biliOpenLiveLine(lp, lp.pl.stream+1, lp.audioOnly)
		}
	}
	radius := float32(8)
	if a.theater && !lp.drawerOpen {
		radius = 0
	}
	box := ui.Box(c.Key("bili-live-stage")).Grow(1).MinHeight(240).Clip().Background(ui.RGB(0, 0, 0))
	if attachHeader && !a.theater {
		box.Radius(0, 0, 8, 8)
	} else {
		box.Radius(radius)
	}
	if nativePlayer(lp.pl.vp) && !a.pipOn {
		box.Background(ui.Color{})
	}
	box.Children(func() {
		picture := ui.Box(c.Key("bili-live-pic")).Absolute().Top(0).Left(0).Right(0).Bottom(0)
		if !a.pipOn {
			picture.HandleInput(a.videoInput(a.biliToggleLivePlay))
		}

		bounds := box.Bounds()
		now := c.Now()
		px, py, over := box.PointerPosition()
		overBar := over && bounds.H > 0 && py >= bounds.H-64
		pinned := lp.paused || lp.errMsg != "" || lp.qualityOpen || lp.volumeOpen || lp.subtitleOpen || lp.dmSettingsOpen || overBar
		wantControls, hideIn := lp.hud.want(now, px, py, over, pinned)
		a.clearStage = true
		if hideIn > 0 {
			c.After(hideIn)
		}
		alpha := box.AnimateTo("bili-live-ctrl-alpha", onOff(wantControls, float32(1), float32(0)), ui.Animation{Duration: 200 * time.Millisecond})

		picture.Children(func() {
			if a.pipOn { // playing in 小窗 (#297)
				var cover *ui.Bitmap
				if b != nil && b.img != nil && lp.room.Cover != "" {
					cover = b.img.get(bili.ResizeImageURL(lp.room.Cover, 960, 540))
				}
				a.inPip(c, cover)
				return
			}
			if lp.audioOnly {
				biliListeningStage(c, b, biliFirstNonEmpty(lp.room.Cover, lp.room.Face), lp.room.Title, lp.room.UName, lp.paused, bounds)
				return
			}
			if lp.pl.vp != nil {
				a.mainVideo.video(c, lp.pl.vp, false, ui.Element{}, radius).Fill().Fit(ui.Contain)
			}
			if !videoPictureReady(lp.pl.vp) && b != nil && b.img != nil && lp.room.Cover != "" {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGB(0, 0, 0)).PassThrough().Children(func() {
					if bmp := b.img.get(bili.ResizeImageURL(lp.room.Cover, 960, 540)); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain).PassThrough()
					}
				})
			}
		})

		// Real-time GPU flying danmaku overlay from live WebSocket; 小窗 flies them meanwhile.
		if !a.clear && !a.pipOn && !a.dmHidden(modeBili) {
			a.danmakuLayer(c, "bili-live-dm-layer", !lp.paused, func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				if overBar {
					pt = dmPointer{}
				}
				return a.biliLiveFly(lp, w, h, late, pt)
			})
		}
		if lp.pl.vp != nil && !lp.paused {
			c.After(500 * time.Millisecond)
		}

		// Error / loading overlay
		errMsg := lp.errMsg
		if errMsg == "" && lp.pl.vp != nil && lp.pl.vp.Err() != nil && !errors.Is(lp.pl.vp.Err(), io.EOF) {
			errMsg = lp.pl.vp.Err().Error()
		}
		if errMsg != "" {
			ui.Column(c.Key("bili-live-err")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Padding(24).Children(func() {
				a.biliErrorBanner(c, "live-player", errMsg, func() { a.biliLoadLiveStream(lp) })
			})
		} else if lp.loading {
			ui.Column(c.Key("bili-live-loading")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
				ui.Row(c).Padding(10, 16).Radius(10).Background(ui.RGBA(0, 0, 0, 0.62)).PassThrough().Children(func() {
					ui.Text(c, tl("正在连接 B 站直播流…")).FontSize(13).TextColor(white).PassThrough()
				})
			})
		}

		// 网页全屏 draws no top bar: the stage's top edge moves the window,
		// over an error too, as the top HUD does when it shows (#31).
		if a.theater && !a.fullScreen() {
			ui.Box(c.Key("bili-live-theater-drag")).Absolute().Top(0).Left(0).Right(0).Height(theaterDragH).DragWindow()
		}

		// Top HUD (only in theater / fullscreen; normal mode shows Anchor Header Bar above video)
		if !a.clear && (a.theater || a.fullScreen()) && (alpha > 0.01 || wantControls) {
			padL, padR := a.windowButtonsInset(c, 16)
			topHUD := ui.Row(c.Key("bili-live-top")).Absolute().Top(0).Left(0).Right(0).Padding(14, padR, 28, padL).Gap(10).
				AlignItems(ui.Center).Opacity(alpha).Gradient(ui.RGBA(0, 0, 0, 0.56), ui.RGBA(0, 0, 0, 0), 180)
			if !wantControls {
				topHUD.PassThrough()
			} else if a.theater && !a.fullScreen() {
				topHUD.DragWindow()
			}
			topHUD.Children(func() {
				ui.Row(c).Height(22).PaddingX(7).Gap(5).Radius(11).AlignItems(ui.Center).Background(pal.accent).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(white)
					ui.Text(c, tl("直播中")).FontSize(11).FontWeight(700).TextColor(white).SingleLine()
				})
				ui.Text(c, tl(lp.room.Title)).FontSize(15).FontWeight(700).TextColor(white).SingleLine().Shrink(1).MinWidth(0)
				if lp.room.AreaName != "" {
					ui.Text(c, tl(lp.room.AreaName)).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.78)).SingleLine()
				}
			})
		}

		// Bottom live control bar
		if alpha > 0.01 || wantControls {
			bar := ui.Row(c.Key("bili-live-controls")).Absolute().Left(0).Right(0).Bottom(0).Height(48).PaddingX(12).Gap(6).
				AlignItems(ui.Center).Opacity(alpha).Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.68), 180)
			if !wantControls {
				bar.PassThrough()
			}
			fit := a.fitFor(c, lp.pl.vp, bounds.W, biliLiveBarBase, a.drawerPanel(&lp.drawerOpen, 332))
			// 收起栏 / 展开栏 only in 网页全屏 and 全屏, as the video's (#296): elsewhere the
			// chat's × closes it and 展开互动 over the video opens it again.
			show := fitBar(bounds.W-fit.width(), biliLiveBarBase, []float32{
				biliLiveBarDrawer: onOff(a.theater, float32(63), 0), biliLiveBarSplit: 38, biliLiveBarPip: onOff(lp.audioOnly, float32(0), 38), biliLiveBarExt: 38, biliLiveBarDanmaku: 38, biliLiveBarQuality: onOff(lp.audioOnly, float32(0), 82), biliLiveBarSubtitle: 49, biliLiveBarReload: 37, biliLiveBarDanmakuSet: 36, biliLiveBarClear: 75, biliLiveBarRotate: onOff(a.canShowRotateButton(), float32(rotationButtonSize+6), 0),
			})
			bar.Children(func() {
				if iconButton(c.Key("blive-toggle"), onOff(lp.paused, iconPlay, iconPause), 16, white, onOff(lp.paused, "继续", "暂停")).Clicked() {
					if !a.blurClick.consumeClick(a.clockNow()) {
						a.biliToggleLivePlay()
					}
				}
				if show[biliLiveBarReload] && refreshIconButton(c.Key("blive-reload"), 15, white, "刷新直播流").Clicked() {
					a.biliLoadLiveStream(lp)
				}
				if show[biliLiveBarDanmaku] && chip(c.Key("blive-dm"), "弹", !a.dmHidden(modeBili)).Clicked() {
					a.toggleDanmaku(modeBili)
				}
				if show[biliLiveBarDanmakuSet] {
					a.danmakuSettingsButton(c, "blive-dm-set", &lp.dmSettingsOpen, func() {
						lp.qualityOpen, lp.volumeOpen, lp.subtitleOpen = false, false, false
					})
				}
				ui.Box(c).Grow(1)
				if show[biliLiveBarClear] && toggleChip(c.Key("blive-clear"), "清屏", a.clear).Clicked() {
					a.setClear(!a.clear)
				}
				if show[biliLiveBarSubtitle] {
					a.biliLiveSubtitleMenu(c, lp)
				}
				if biliListenButton(c, "blive-listen", "听直播", lp.audioOnly, lp.loading) {
					lp.qualityOpen = false
					if a.pipOn {
						a.leavePip()
					}
					a.biliOpenLiveLine(lp, 0, !lp.audioOnly)
				}
				if !lp.audioOnly && show[biliLiveBarQuality] { // Live quality selector
					qLabel := biliFirstNonEmpty(lp.pb.QualityLabel, "画质")
					qBtn := chip(c.Key("blive-q"), qLabel, lp.pb.Quality > 0)
					if qBtn.Clicked() {
						lp.qualityOpen = !lp.qualityOpen
						if lp.qualityOpen {
							lp.volumeOpen, lp.subtitleOpen, lp.dmSettingsOpen = false, false, false
						}
					}
					barMenu(c, "blive-q-menu", qBtn, &lp.qualityOpen, 112, func() {
						for _, opt := range lp.pb.AcceptQualities {
							if choice(c, opt.Label, opt.QN == lp.pb.Quality).Clicked() {
								lp.qualityOpen = false
								a.biliLiveSetQuality(lp, opt)
							}
						}
					})
				}
				// Volume slider popover (consistent with VOD player)
				a.biliLiveVolumeButton(c, lp)
				a.fitButton(c, "blive-fit", fit)
				if !lp.audioOnly && show[biliLiveBarPip] && iconButton(c.Key("blive-pip"), iconPip, 16, onOff(a.pipOn, vid.accent, white), onOff(a.pipOn, "关闭小窗", "小窗")).Clicked() {
					a.setPip(!a.pipOn)
				}
				if show[biliLiveBarExt] {
					a.extPlayerButton(c, "blive-ext", a.biliLiveHandoff)
				}
				if show[biliLiveBarSplit] {
					a.splitButton(c)
				}
				if iconButton(c.Key("blive-theater"), onOff(a.theater && !a.fullScreen(), iconUnfill, iconFillWindow), 16, white, "网页全屏").Clicked() {
					a.toggleTheater()
				}
				full := a.fullScreen()
				if show[biliLiveBarRotate] {
					a.rotateVideoButton(c)
				}
				if iconButton(c.Key("blive-full"), onOff(full, iconShrink, iconExpand), 16, white, "全屏").Clicked() {
					a.toggleFullScreen()
				}
				if a.theater && show[biliLiveBarDrawer] && chip(c.Key("blive-drawer-toggle"), onOff(lp.drawerOpen, "收起栏", "展开栏"), lp.drawerOpen).Label(tl("切换侧栏")).Clicked() {
					lp.drawerOpen = !lp.drawerOpen
				}
			})
		}
		a.stageIndicator(c)
		a.drawStageClock(c, a.fullScreen(), alpha)
		subBottom := onOff(wantControls, float32(64), 24)
		subAt := time.Since(lp.startedAt)
		if lp.pl.live != nil {
			subAt = lp.pl.live.Position()
		}
		a.syncAndDrawAISubtitle(c, "blive", lp.aiSubSource(), subAt, lp.paused, false, subBottom, bounds.H)
	})
}

func (lp *biliLivePlayer) aiSubKey() string {
	if lp == nil || lp.room.RoomID == 0 {
		return ""
	}
	return fmt.Sprintf("blive:%d", lp.room.RoomID)
}

func (lp *biliLivePlayer) aiSubSource() aisub.StreamSource {
	if lp == nil || lp.room.RoomID == 0 {
		return aisub.StreamSource{}
	}
	rawURL := ""
	if len(lp.pb.URLs) > 0 {
		rawURL = lp.pb.URLs[0]
	}
	return aisub.StreamSource{
		Key:     lp.aiSubKey(),
		URL:     rawURL,
		Headers: lp.pb.MediaHeaders,
		Live:    true,
		Media:   lp.pl.live,
	}
}

func (a *app) biliLiveSubtitleMenu(c *ui.Context, lp *biliLivePlayer) {
	label := onOff(a.aiSub.on, "AI 字幕", "字幕")
	btn := chip(c.Key("blive-subtitle"), label, a.aiSub.on)
	btn.Label(tl("字幕：" + label))
	if btn.Clicked() {
		lp.subtitleOpen = !lp.subtitleOpen
		if lp.subtitleOpen {
			lp.qualityOpen, lp.volumeOpen, lp.dmSettingsOpen = false, false, false
		}
	}
	barMenu(c, "blive-subtitle-menu", btn, &lp.subtitleOpen, 184, func() {
		if choice(c, "关闭字幕", !a.aiSub.on).Clicked() {
			lp.subtitleOpen = false
			a.setAISubEnabled(false)
		}
		a.aiSubMenuItems(c, "blive-sub", func() { lp.subtitleOpen = false }, nil)
		a.subtitleSizeRow(c, "blive-sub-size")
	})
}

// The items of the live bar that give way when it is too narrow, as
// biliBarNav's: in this order, the first kept longest. Play, the volume,
// 网页全屏 and 全屏 always show.
const (
	biliLiveBarDrawer = iota
	biliLiveBarSplit  // 分屏 (#166)
	biliLiveBarPip    // 小窗 (#297)
	biliLiveBarExt    // 外部播放 (#201)
	biliLiveBarDanmaku
	biliLiveBarQuality
	biliLiveBarSubtitle
	biliLiveBarReload
	biliLiveBarDanmakuSet
	biliLiveBarClear
	biliLiveBarRotate
)

// biliLiveBarBase is what the live bar always shows: padding, play, listen, volume,
// the two fills, gaps, the least room between.
const biliLiveBarBase = 24 + 32 + 32 + 33 + 32 + 32 + 5*6 + 8

func (a *app) biliLiveVolumeButton(c *ui.Context, lp *biliLivePlayer) {
	icon := iconVolume
	if a.muted || a.volume == 0 {
		icon = iconMuted
	}
	btn := iconButton(c.Key("blive-volume"), icon, 17, white, "音量").HandleInput(a.volumeWheel(a.nudgeVolume))
	if btn.Clicked() {
		lp.volumeOpen = !lp.volumeOpen
		if lp.volumeOpen {
			lp.qualityOpen, lp.dmSettingsOpen = false, false
		}
	}
	a.volumeMenu(c, "blive-volume-menu", btn, &lp.volumeOpen, a.nudgeVolume, func() {
		if v, ok := a.volumeControl(c, "blive-volume", "音量大小", a.loudness(), new(bool)); ok {
			a.setVolume(v, false)
			lp.applyVolume(a.sound(modeBili))
		}
		m := iconButton(c.Key("blive-mute"), onOff(a.muted, iconMuted, iconVolume), 15, vid.text, onOff(a.muted, "取消静音", "静音")).AlignSelf(ui.Center)
		if m.Clicked() {
			if a.volume == 0 {
				a.volume = 0.5
			}
			a.setVolume(a.volume, !a.muted)
			lp.applyVolume(a.sound(modeBili))
		}
	}, nil)
}

func (a *app) biliLiveDrawer(c *ui.Context, b *biliApp, lp *biliLivePlayer, showAnchor bool) {
	var customHeader func()
	if showAnchor {
		customHeader = func() {
			ui.Row(c.Key("bili-live-head")).Padding(12, 14).Gap(10).AlignItems(ui.Center).Children(func() {
				upBtn := ui.ButtonBase(c.Key("blive-open-space")).Row().Grow(1).Shrink(1).MinWidth(0).Gap(10).
					AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(biliFirstNonEmpty(lp.room.UName, "主播")))
				upBtn.Children(func() {
					a.biliAvatar(c, b, lp.room.Face, lp.room.UName, 34)
					ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						ui.Text(c, tl(biliFirstNonEmpty(lp.room.UName, fmt.Sprintf("房间 %d", lp.room.RoomID)))).FontSize(13.5).FontWeight(700).TextColor(pal.strong).SingleLine()
						meta := fmt.Sprintf("人气 %s", biliCount(lp.room.Online))
						if lp.wsOnline {
							meta += " · 弹幕已连接"
						}
						ui.Text(c, tl(meta)).FontSize(11).TextColor(pal.faint).SingleLine()
					})
				})
				if upBtn.Clicked() && lp.room.UID > 0 {
					a.biliOpenSpace(lp.room.UID, lp.room.UName, lp.room.Face)
				}
				a.biliLiveFollowButton(c, b, lp)
			})
		}
	}
	a.liveChatDrawer(c, liveChatDrawerSpec{
		Key:       "bili-live-drawer",
		Width:     332,
		Header:    customHeader,
		Connected: lp.wsOnline,
		OnClose:   func() { lp.drawerOpen = false },
		List:      &lp.chatList,
		Items:     lp.messages,
		CanSend:   func() bool { return lp != nil },
		OnSend:    func() { a.biliSendLiveChat(lp) },
		Draft:     &lp.chatDraft,
		Input:     &lp.chatBox,
		Sending:   lp.chatSending,
	})
}
