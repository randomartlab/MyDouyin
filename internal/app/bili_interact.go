package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/bili"
	"douyin/internal/hub"
	"douyin/internal/media"
)

const biliProgressReportInterval = 15 * time.Second

func toMediaDASH(ds *bili.DASHStream) *media.DASHSource {
	if ds == nil || len(ds.Video.URLs) == 0 {
		return nil
	}
	src := &media.DASHSource{
		Video: media.DASHTrack{
			URLs:       append([]string(nil), ds.Video.URLs...),
			InitRange:  ds.Video.InitRange,
			IndexRange: ds.Video.IndexRange,
			Bandwidth:  ds.Video.Bandwidth,
			Codecs:     ds.Video.Codecs,
			Width:      ds.Video.Width,
			Height:     ds.Video.Height,
			FrameRate:  ds.Video.FrameRate,
		},
	}
	if ds.Audio != nil && len(ds.Audio.URLs) > 0 {
		src.Audio = &media.DASHTrack{
			URLs:       append([]string(nil), ds.Audio.URLs...),
			InitRange:  ds.Audio.InitRange,
			IndexRange: ds.Audio.IndexRange,
			Bandwidth:  ds.Audio.Bandwidth,
			Codecs:     ds.Audio.Codecs,
		}
	}
	return src
}

// --- Subtitles & Chapters (/x/player/wbi/v2) ---

func (a *app) biliLoadPlayerInfo(bp *biliPlayer, cid int64) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || bp.video.BVID == "" || cid <= 0 || bp.infoLoading {
		return
	}
	bp.infoLoading = true
	bp.infoGen++
	gen, bvid, svc := bp.infoGen, bp.video.BVID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		info, err := svc.PlayerInfo(ctx, bvid, cid)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || bp.infoGen != gen {
				return
			}
			bp.infoLoading = false
			bp.infoLoaded = true
			if err != nil {
				return
			}
			bp.subtitles = info.Subtitles
			bp.needLoginSubtitle = info.NeedLoginSubtitle
			bp.chapters = info.Chapters
			if bp.activeSubIdx >= len(bp.subtitles) {
				bp.activeSubIdx = -1
				bp.subCues = nil
			}
		})
	}()
}

// --- 正在看 (/x/player/online/total, #784) ---

// biliOnlineEvery is how often 正在看 is asked again while the video plays.
const biliOnlineEvery = 45 * time.Second

// biliOnline is 「N 人正在看」 for the part showing: B站's own words for the
// number ("" while unknown or hidden), the part they are for, when they
// were last asked for, and the ask in flight.
type biliOnline struct {
	total  string
	cid    int64
	at     time.Time
	gen    int
	cancel context.CancelFunc
}

// stop drops the ask in flight, to be asked again as the player shows.
func (o *biliOnline) stop() {
	if o.cancel != nil {
		o.cancel()
		o.cancel, o.at = nil, time.Time{}
	}
	o.gen++
}

// biliPollOnline runs as the player's stage is drawn, so a window
// minimized, in the tray or closed asks nothing: each part asks once as it
// shows, paused or not, then every biliOnlineEvery while it plays.
func (a *app) biliPollOnline(bp *biliPlayer) {
	b, o := a.bili, &bp.online
	cid, bvid := bp.currentCID(), bp.video.BVID
	if b == nil || b.svc == nil || cid <= 0 || !strings.HasPrefix(bvid, "BV") {
		return
	}
	now := a.clockNow()
	if cid == o.cid && (o.cancel != nil || !o.at.IsZero() && (bp.paused || bp.finished || now.Sub(o.at) < biliOnlineEvery)) {
		return
	}
	if cid != o.cid {
		o.stop()
		o.total = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
	o.gen++
	o.cid, o.at, o.cancel = cid, now, cancel
	gen, svc := o.gen, b.svc
	go func() {
		total, err := svc.OnlineTotal(ctx, bvid, cid)
		cancel()
		a.post(func() {
			if o.gen != gen {
				return
			}
			o.cancel = nil
			if err == nil { // a failed ask keeps the number shown
				o.total = total
			}
		})
	}()
}

func (a *app) biliSelectSubtitle(bp *biliPlayer, idx int) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil {
		return
	}
	if idx < 0 || idx >= len(bp.subtitles) {
		bp.activeSubIdx = -1
		bp.subCues = nil
		bp.subLoading = false
		bp.subGen++
		a.biliNotify(bp, "字幕已关闭")
		return
	}
	track := bp.subtitles[idx]
	bp.activeSubIdx = idx
	bp.subCues = nil
	bp.subLoading = true
	bp.subGen++
	gen, svc := bp.subGen, b.svc
	a.biliNotify(bp, "字幕："+track.Label)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		cues, err := svc.FetchSubtitle(ctx, track.URL)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || bp.subGen != gen {
				return
			}
			bp.subLoading = false
			if err != nil {
				a.biliNotify(bp, "加载字幕失败："+err.Error())
				return
			}
			bp.subCues = cues
		})
	}()
}

func (bp *biliPlayer) aiSubKey() string {
	if bp == nil || bp.video.BVID == "" {
		return ""
	}
	return fmt.Sprintf("bili:%s:%d", bp.video.BVID, bp.currentCID())
}

func (bp *biliPlayer) aiSubSource() aisub.StreamSource {
	if bp == nil || bp.video.BVID == "" {
		return aisub.StreamSource{}
	}
	rawURL := bp.pb.URL
	if rawURL == "" {
		rawURL = bp.pb.DurlURL
	}
	return aisub.StreamSource{
		Key:      bp.aiSubKey(),
		URL:      rawURL,
		Headers:  bp.pb.MediaHeaders,
		Duration: bp.duration(),
		Media:    bp.pl.live,
	}
}

func (a *app) biliSubtitleMenu(c *ui.Context, bp *biliPlayer) {
	allowAI := bp.owner == nil
	aiOn := allowAI && a.aiSub.on
	nativeActive := !aiOn && bp.activeSubIdx >= 0 && bp.activeSubIdx < len(bp.subtitles)
	active := aiOn || nativeActive
	label := "字幕"
	if aiOn {
		label = "AI 字幕"
	} else if nativeActive {
		label = "字幕 开"
	}
	btn := chip(c.Key("bili-subtitle"), label, active)
	btn.Label(tl("字幕"))
	if btn.Clicked() {
		bp.subtitleOpen = !bp.subtitleOpen
		if bp.subtitleOpen {
			bp.qualityOpen, bp.speedOpen, bp.volumeOpen, bp.dmSettingsOpen, bp.coinOpen = false, false, false, false, false
		}
	}
	key := bp.aiSubKey()
	barMenu(c, "bili-subtitle-menu", btn, &bp.subtitleOpen, 184, func() {
		if choice(c, "关闭字幕", !aiOn && bp.activeSubIdx < 0).Clicked() {
			bp.subtitleOpen = false
			if allowAI {
				a.setAISubEnabled(false)
			}
			a.biliSelectSubtitle(bp, -1)
		}
		if len(bp.subtitles) == 0 && bp.needLoginSubtitle {
			if choice(c, "扫码登录解锁 B 站字幕", false).Clicked() {
				bp.subtitleOpen = false
				a.biliFocusMainForBrowse()
				a.biliOpenLogin()
			}
		}
		for i, tr := range bp.subtitles {
			if choice(c, biliFirstNonEmpty(tr.Label, tr.Lang), !aiOn && bp.activeSubIdx == i).Clicked() {
				bp.subtitleOpen = false
				if allowAI {
					a.preferNativeSubtitles(key)
				}
				a.biliSelectSubtitle(bp, i)
			}
		}
		if allowAI {
			a.aiSubMenuItems(c, "bili-sub", func() { bp.subtitleOpen = false }, func() { a.biliSelectSubtitle(bp, -1) })
		}
		if a.mode == modeBili && bp.owner == nil && bp.pgc == nil && bp.currentCID() > 0 && bili.ExtractBVID(bp.video.BVID) == bp.video.BVID && strings.HasPrefix(bp.shareLink(), "https://www.bilibili.com/video/") {
			if id := a.transcriptMenu(c); id != "" {
				bp.subtitleOpen = false
				a.openBiliDigest(id, bp)
			}
		}
		a.subtitleSizeRow(c, "bili-sub-size")
	})
}

func (a *app) biliSubtitleOverlay(c *ui.Context, bp *biliPlayer, at time.Duration, controlsVisible bool, stageH float32) {
	if bp == nil || a.biliClear(bp.owner) || bp.activeSubIdx < 0 || len(bp.subCues) == 0 {
		return
	}
	text := bili.ActiveSubtitle(bp.subCues, at)
	if text == "" {
		return
	}
	bottomInset := float32(28)
	if controlsVisible {
		bottomInset = 78
	}
	ui.Row(c.Key("bili-sub-overlay")).Absolute().Left(32).Right(32).Bottom(bottomInset).
		Justify(ui.Center).AlignItems(ui.End).PassThrough().ZIndex(18).Children(func() {
		size := a.subtitleFont(stageH)
		ui.Box(c).Padding(size*0.38, size*0.85).Radius(8).Background(ui.RGBA(0, 0, 0, 0.64)).PassThrough().Children(func() {
			ui.Text(c, tl(text)).FontSize(size).FontWeight(600).TextColor(white).TextAlign(ui.Center).MaxLines(3).PassThrough()
		})
	})
}

// --- Video & Author Relations + Interactive Writes ---

func (a *app) biliRequireLogin(hint string) bool {
	b := a.bili
	if b == nil || !b.signedIn {
		if hint != "" {
			a.toast = hint
		}
		a.biliFocusMainForBrowse()
		a.biliOpenLogin()
		return false
	}
	return true
}

// biliLoadRelations loads the uploader's card (fans for everyone, follow
// state when signed in) and, when signed in, the like/coin/fav state.
func (a *app) biliLoadRelations(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || bp.video.BVID == "" {
		return
	}
	bp.relGen++
	gen, bvid, mid, svc, signedIn := bp.relGen, bp.video.BVID, bp.video.Owner.MID, b.svc, b.signedIn
	bp.relLoaded = true

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		defer cancel()
		var (
			wg   sync.WaitGroup
			rel  bili.VideoRelation
			rerr = errors.New("signed out")
			prof bili.SpaceProfile
			perr = errors.New("no uploader")
		)
		if signedIn {
			wg.Add(1)
			go func() { defer wg.Done(); rel, rerr = svc.VideoRelation(ctx, bvid) }()
		}
		if mid > 0 {
			wg.Add(1)
			go func() { defer wg.Done(); prof, perr = svc.SpaceProfile(ctx, mid) }()
		}
		wg.Wait()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || bp.relGen != gen {
				return
			}
			if rerr == nil {
				bp.rel = rel
			}
			if perr == nil {
				bp.ownerFans = prof.Fans
				bp.following = prof.IsFollowing
			}
		})
	}()
}

func (a *app) biliToggleLike(bp *biliPlayer) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.likeBusy {
		return
	}
	b := a.bili
	target := !bp.rel.Liked
	bp.likeBusy = true
	bvid, svc := bp.video.BVID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.LikeVideo(ctx, bvid, target)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) {
				return
			}
			bp.likeBusy = false
			if err != nil {
				a.biliNotify(bp, err.Error())
				return
			}
			bp.rel.Liked = target
			if target {
				bp.video.Stat.Like++
				a.biliNotify(bp, "已点赞")
			} else {
				if bp.video.Stat.Like > 0 {
					bp.video.Stat.Like--
				}
				a.biliNotify(bp, "已取消点赞")
			}
		})
	}()
}

func (a *app) biliCoinVideo(bp *biliPlayer, count int) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.coinBusy {
		return
	}
	b := a.bili
	bp.coinOpen = false
	bp.coinBusy = true
	bvid, svc := bp.video.BVID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.CoinVideo(ctx, bvid, count, false)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) {
				return
			}
			bp.coinBusy = false
			if err != nil {
				a.biliNotify(bp, err.Error())
				return
			}
			bp.rel.Coins = min(2, bp.rel.Coins+count)
			bp.video.Stat.Coin += int64(count)
			a.biliNotify(bp, fmt.Sprintf("已投 %d 枚硬币", count))
		})
	}()
}

func (a *app) biliTripleVideo(bp *biliPlayer) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.tripleBusy {
		return
	}
	b := a.bili
	bp.tripleBusy = true
	bvid, svc := bp.video.BVID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		rel, err := svc.TripleVideo(ctx, bvid)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) {
				return
			}
			bp.tripleBusy = false
			if err != nil {
				a.biliNotify(bp, err.Error())
				return
			}
			if !bp.rel.Liked && rel.Liked {
				bp.video.Stat.Like++
			}
			if rel.Coins > bp.rel.Coins {
				bp.video.Stat.Coin += int64(rel.Coins - bp.rel.Coins)
			}
			if !bp.rel.Favorited && rel.Favorited {
				bp.video.Stat.Favorite++
			}
			bp.rel = rel
			a.biliNotify(bp, "一键三连成功！")
		})
	}()
}

func (a *app) biliToggleFollow(bp *biliPlayer) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.followBusy || bp.video.Owner.MID <= 0 {
		return
	}
	b := a.bili
	target := !bp.following
	bp.followBusy = true
	mid, svc := bp.video.Owner.MID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.FollowAuthor(ctx, mid, target)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) {
				return
			}
			bp.followBusy = false
			if err != nil {
				a.biliNotify(bp, err.Error())
				return
			}
			bp.following = target
			if target {
				bp.ownerFans++
				a.biliNotify(bp, "已关注 "+bp.video.Owner.Name)
			} else {
				bp.ownerFans = max(0, bp.ownerFans-1)
				a.biliNotify(bp, "已取消关注")
			}
		})
	}()
}

func (a *app) biliOpenFavDialog(bp *biliPlayer) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.video.AID <= 0 {
		return
	}
	b := a.bili
	bp.favOpen = true
	bp.favLoading = true
	bp.favErr = ""
	bp.favFolders = nil
	bp.favSelected = map[int64]bool{}
	bp.favOrig = map[int64]bool{}
	aid, svc := bp.video.AID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		folders, err := svc.FavFolders(ctx, aid)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) || !bp.favOpen {
				return
			}
			bp.favLoading = false
			if err != nil {
				bp.favErr = err.Error()
				return
			}
			bp.favFolders = folders
			for _, f := range folders {
				if f.Contains {
					bp.favSelected[f.ID] = true
					bp.favOrig[f.ID] = true
				}
			}
		})
	}()
}

func (a *app) biliSaveFavFolders(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || bp.favSaving || bp.video.AID <= 0 {
		return
	}
	var addIDs, delIDs []int64
	for _, f := range bp.favFolders {
		nowSel := bp.favSelected[f.ID]
		wasSel := bp.favOrig[f.ID]
		if nowSel && !wasSel {
			addIDs = append(addIDs, f.ID)
		} else if !nowSel && wasSel {
			delIDs = append(delIDs, f.ID)
		}
	}
	if len(addIDs) == 0 && len(delIDs) == 0 {
		bp.favOpen = false
		return
	}
	bp.favSaving = true
	aid, svc := bp.video.AID, b.svc
	anySelected := false
	for _, v := range bp.favSelected {
		if v {
			anySelected = true
			break
		}
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.FavoriteVideo(ctx, aid, addIDs, delIDs)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) {
				return
			}
			bp.favSaving = false
			if err != nil {
				bp.favErr = err.Error()
				return
			}
			wasFav := bp.rel.Favorited
			bp.rel.Favorited = anySelected
			if b.mine != nil {
				b.mine.foldersLoaded = false
				for _, id := range addIDs {
					delete(b.mine.favLists, id)
				}
				for _, id := range delIDs {
					delete(b.mine.favLists, id)
				}
			}
			if !wasFav && anySelected {
				bp.video.Stat.Favorite++
				a.biliNotify(bp, "已添加到收藏夹")
			} else if wasFav && !anySelected {
				if bp.video.Stat.Favorite > 0 {
					bp.video.Stat.Favorite--
				}
				a.biliNotify(bp, "已取消收藏")
			} else {
				a.biliNotify(bp, "收藏夹已更新")
			}
			bp.favOpen = false
		})
	}()
}

func (a *app) biliFollowButton(c *ui.Context, bp *biliPlayer) {
	if bp == nil || bp.video.Owner.MID <= 0 {
		return
	}
	if followPill(c, "bili-follow-up", onOff(bp.following, "已关注", "+ 关注"), bp.following, bp.followBusy) {
		a.biliToggleFollow(bp)
	}
}

// followPill follows a video's maker, as 关注 on B 站 and 订阅 on YouTube:
// filled in the accent until done, then quiet.
func followPill(c *ui.Context, key, label string, done, busy bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(10).Radius(13).
		Center().FocusRing(false).Disabled(busy).Label(tl(label))
	if done {
		btn.Background(onOff(btn.Hovered(), pal.hover, pal.pillBg)).Border(1, pal.hairline)
	} else {
		btn.Background(onOff(btn.Hovered(), pal.accent.Alpha(0.9), pal.accent))
	}
	btn.Children(func() {
		ui.Text(c, tl(label)).FontSize(11.5).FontWeight(600).
			TextColor(onOff(done, pal.muted, white)).SingleLine()
	})
	return btn.Clicked()
}

var (
	iconThumb     = strokeIcon(`<path d="M7 10v11"/><path d="M15 5.9 14 10h5.8a2 2 0 0 1 1.9 2.6l-2.3 7.9a2 2 0 0 1-1.9 1.5H4a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2h2.8a2 2 0 0 0 1.8-1.1L12 2a3.1 3.1 0 0 1 3 3.9Z"/>`)
	iconThumbFill = fillIcon(`<path d="M2 12a2 2 0 0 1 2-2h2v12H4a2 2 0 0 1-2-2z"/><path d="M8 21.9V9.5L12 2a3.1 3.1 0 0 1 3 3.9L14 10h5.8a2 2 0 0 1 1.9 2.6l-2.3 7.9a2 2 0 0 1-1.9 1.5z"/>`)
	iconCoin      = strokeIcon(`<circle cx="12" cy="12" r="9.2"/><path d="M8.3 9h7.4"/><path d="M12 9v7.5"/><path d="M9 12.6h6"/>`)
	iconCoinFill  = fillIcon(`<path fill-rule="evenodd" d="M12 2.2a9.8 9.8 0 1 1 0 19.6 9.8 9.8 0 0 1 0-19.6ZM8.3 8.1a.9.9 0 0 0 0 1.8h2.8v1.8H9a.9.9 0 0 0 0 1.8h2.1v2.8a.9.9 0 0 0 1.8 0v-2.8H15a.9.9 0 0 0 0-1.8h-2.1V9.9h2.8a.9.9 0 0 0 0-1.8z"/>`)
)

// biliWatchActionBar is what a viewer gives the video, as on bilibili.com:
// like, coins and favorite as big icons with their counts, 一键三连 that does
// all three in Bilibili's pink, then 稍后再看 and 分享 quieter at the end;
// compact is the immersive side panel's smaller, wrapping version. An
// episode of 番剧 / 影视 with no video of its own (no BV) has only 分享.
func (a *app) biliWatchActionBar(c *ui.Context, bp *biliPlayer, compact bool) {
	row := ui.Row(c.Key("bili-action-bar")).Gap(onOff(compact, float32(6), 4)).AlignItems(ui.Center)
	if compact {
		row.Wrap().FillWidth()
	}
	row.Children(func() {
		if bp.pgc == nil || (bp.video.AID > 0 && strings.HasPrefix(bp.video.BVID, "BV")) {
			a.biliVideoActions(c, bp, compact)
		}
		a.biliShareButton(c, bp, compact)
		a.biliWatchDownloadButton(c, bp, compact)
		if cover := bp.downloadCoverURL(); cover != "" && watchQuiet(c, "bili-act-cover", iconImage, "下载封面").Clicked() {
			a.downloadCover(cover, platformBili, biliPipTitle(bp), bp.video.BVID, a.bili.img.fetch)
		}
	})
}

// biliVideoActions are the action bar's buttons for a video: 点赞, 投币,
// 收藏, 一键三连 and 稍后再看.
func (a *app) biliVideoActions(c *ui.Context, bp *biliPlayer, compact bool) {
	stat := func(key string, icon *ui.SVG, word string, n int64, active, busy bool) ui.Element {
		count := word
		if n > 0 {
			count = biliCount(n)
		}
		if compact {
			return watchStatCompact(c, key, icon, word, count, active, busy)
		}
		return watchStat(c, key, icon, word, count, active, busy)
	}

	likeBtn := stat("bili-act-like", onOff(bp.rel.Liked, iconThumbFill, iconThumb), "点赞", bp.video.Stat.Like, bp.rel.Liked, bp.likeBusy)
	if likeBtn.Clicked() {
		a.biliToggleLike(bp)
	}

	// Coins open the 1 or 2 coin picker, to those signed in with coins left to give.
	coinBtn := stat("bili-act-coin", onOff(bp.rel.Coins > 0, iconCoinFill, iconCoin), "投币", bp.video.Stat.Coin, bp.rel.Coins > 0, bp.coinBusy)
	if coinBtn.Clicked() {
		if !a.biliRequireLogin("请先扫码登录 B 站账号") {
			return
		}
		if bp.rel.Coins >= 2 {
			a.biliNotify(bp, "已达到本视频投币上限（2 币）")
		} else {
			bp.coinOpen = !bp.coinOpen
		}
	}
	barMenu(c, "bili-coin-menu", coinBtn, &bp.coinOpen, 112, func() {
		if choice(c, "投 1 枚硬币", false).Clicked() {
			a.biliCoinVideo(bp, 1)
		}
		if bp.rel.Coins == 0 {
			if choice(c, "投 2 枚硬币", false).Clicked() {
				a.biliCoinVideo(bp, 2)
			}
		}
	})

	favBtn := stat("bili-act-fav", iconStar, "收藏", bp.video.Stat.Favorite, bp.rel.Favorited, false)
	if favBtn.Clicked() {
		a.biliOpenFavDialog(bp)
	}

	if !compact {
		ui.Box(c).Width(1).Height(22).Margin(0, 8).Background(pal.hairline)
	}

	allDone := bp.rel.Liked && bp.rel.Coins >= 2 && bp.rel.Favorited
	label := onOff(allDone, "已三连", "一键三连")
	tripleH := onOff(compact, float32(28), 34)
	triplePad := onOff(compact, float32(10), 16)
	triple := ui.ButtonBase(c.Key("bili-act-triple")).Height(tripleH).PaddingX(triplePad).Gap(onOff(compact, float32(4), 6)).Radius(tripleH / 2).
		AlignItems(ui.Center).FocusRing(false).Disabled(bp.tripleBusy).Label(tl(label))
	if allDone {
		triple.Background(pal.accent.Alpha(0.14))
	} else {
		from, to := ui.Hex("#ff9ec0"), biliAccent
		if triple.Hovered() {
			from, to = ui.Hex("#ffb3cf"), ui.Hex("#ff85a9")
		}
		triple.Gradient(from, to, 90).Shadow(0, 6, 16, -6, biliAccent.Alpha(0.6))
	}
	triple.Children(func() {
		ui.Icon(c, onOff(allDone, iconCheck, iconSpark)).Size(onOff(compact, float32(13), 15), onOff(compact, float32(13), 15)).TextColor(onOff(allDone, pal.accent, white))
		ui.Text(c, tl(label)).FontSize(onOff(compact, float32(12), 13)).FontWeight(700).TextColor(onOff(allDone, pal.accent, white)).SingleLine()
	})
	if triple.Clicked() && !allDone {
		a.biliTripleVideo(bp)
	}

	if compact {
		laterBtn := ui.ButtonBase(c.Key("bili-act-later")).Height(28).PaddingX(8).Gap(4).Radius(14).
			AlignItems(ui.Center).FocusRing(false).Label(tl("稍后再看")).Tooltip(tl("添加到稍后再看"))
		if laterBtn.Hovered() {
			laterBtn.Background(pal.hover)
		} else {
			laterBtn.Background(pal.pillBg)
		}
		laterBtn.Children(func() {
			col := onOff(laterBtn.Hovered(), pal.accent, pal.muted)
			ui.Icon(c, iconLater).Size(14, 14).TextColor(col)
		})
		if laterBtn.Clicked() {
			a.biliAddWatchLaterFor(bp, bp.video.BVID)
		}
	} else if watchQuiet(c, "bili-act-later", iconLater, "稍后再看").Clicked() {
		a.biliAddWatchLaterFor(bp, bp.video.BVID)
	}
}

// biliShareButton is 分享: a click copies the link (#359, a menu before
// asked which to copy, #309); a right click copies the BV.
func (a *app) biliShareButton(c *ui.Context, bp *biliPlayer, compact bool) {
	link := bp.shareLink()
	if link == "" {
		return
	}
	bvid := onOff(strings.HasPrefix(bp.video.BVID, "BV"), bp.video.BVID, "")
	tip := onOff(bvid != "", "复制视频链接，右键复制 BV 号", "复制视频链接")
	var share ui.Element
	if compact {
		btn := ui.ButtonBase(c.Key("bili-act-share")).Height(28).PaddingX(8).Gap(4).Radius(14).
			AlignItems(ui.Center).FocusRing(false).Label(tl("分享")).Tooltip(tl(tip))
		btn.Background(onOff(btn.Hovered(), pal.hover, pal.pillBg))
		btn.Children(func() {
			ui.Icon(c, iconShare).Size(14, 14).TextColor(onOff(btn.Hovered(), pal.accent, pal.muted))
		})
		share = btn
	} else {
		share = watchQuiet(c, "bili-act-share", iconShare, "分享").Tooltip(tl(tip))
	}
	if share.Clicked() {
		a.biliCopyFor(bp, link, "已复制视频链接")
	}
	if bvid != "" && share.RightClicked() {
		a.biliCopyFor(bp, bvid, "已复制 BV 号")
	}
}

// shareLink is the bilibili.com link of what bp plays: the episode's for
// 番剧 / 影视, or its season's before the episode is known; else the video's,
// with ?p= on a part past the first.
func (bp *biliPlayer) shareLink() string {
	const pgcURL = "https://www.bilibili.com/bangumi/play/"
	ep, _ := bp.currentPGCEpisode()
	switch {
	case ep.EPID > 0:
		return fmt.Sprintf(pgcURL+"ep%d", ep.EPID)
	case bp.pgcWantEPID > 0:
		return fmt.Sprintf(pgcURL+"ep%d", bp.pgcWantEPID)
	case bp.pgc != nil && bp.pgc.SeasonID > 0:
		return fmt.Sprintf(pgcURL+"ss%d", bp.pgc.SeasonID)
	case bp.pgcSeasonID > 0:
		return fmt.Sprintf(pgcURL+"ss%d", bp.pgcSeasonID)
	case bp.pgc != nil || !strings.HasPrefix(bp.video.BVID, "BV"):
		return ""
	}
	link := "https://www.bilibili.com/video/" + bp.video.BVID
	if part, ok := bp.currentPart(); ok && len(bp.detail.Pages) > 1 && part.Index > 1 {
		link += fmt.Sprintf("?p=%d", part.Index)
	}
	return link
}

// biliCopy puts text on the clipboard and says so with done.
func (a *app) biliCopy(text, done string) {
	a.biliCopyFor(nil, text, done)
}

func (a *app) biliCopyFor(bp *biliPlayer, text, done string) {
	if err := copyText(text); err != nil {
		a.biliNotify(bp, "复制失败："+err.Error())
		return
	}
	a.biliNotify(bp, done)
}

func watchStatCompact(c *ui.Context, key string, icon *ui.SVG, word, count string, active, busy bool) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Height(28).PaddingX(7).Gap(5).Radius(8).
		AlignItems(ui.Center).FocusRing(false).Disabled(busy).Label(tl(word + " " + count)).Tooltip(tl(word))
	if btn.Hovered() {
		btn.Background(pal.hover)
	}
	hot := active || btn.Hovered()
	btn.Children(func() {
		ui.Icon(c, icon).Size(16, 16).TextColor(onOff(hot, pal.accent, pal.muted))
		ui.Text(c, tl(count)).FontSize(12.5).FontWeight(onOff(active, 700, 600)).
			TextColor(onOff(hot, pal.accent, pal.text)).SingleLine()
	})
	return btn
}

// watchQuiet is a quieter button under a video, as 稍后再看: a small icon
// and its word.
func watchQuiet(c *ui.Context, key string, icon *ui.SVG, label string) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Height(34).PaddingX(10).Gap(5).Radius(17).
		AlignItems(ui.Center).FocusRing(false).Label(tl(label))
	if btn.Hovered() {
		btn.Background(pal.hover)
	}
	btn.Children(func() {
		col := onOff(btn.Hovered(), pal.text, pal.muted)
		ui.Icon(c, icon).Size(15, 15).TextColor(col)
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(500).TextColor(col).SingleLine()
	})
	return btn
}

// watchStat is a button under a video, B 站's and YouTube's alike: a big
// icon and its count, or the word while there is none, in the accent once
// the viewer gave it.
func watchStat(c *ui.Context, key string, icon *ui.SVG, word, count string, active, busy bool) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Height(40).PaddingX(10).Gap(7).Radius(10).
		AlignItems(ui.Center).FocusRing(false).Disabled(busy).Label(tl(word + " " + count))
	if btn.Hovered() {
		btn.Background(pal.hover)
	}
	hot := active || btn.Hovered()
	btn.Children(func() {
		ui.Icon(c, icon).Size(24, 24).TextColor(onOff(hot, pal.accent, pal.muted))
		ui.Text(c, tl(count)).FontSize(14).FontWeight(onOff(active, 700, 600)).
			TextColor(onOff(hot, pal.accent, pal.text)).SingleLine()
	})
	return btn
}

func (a *app) biliFavDialog(c *ui.Context) {
	b := a.bili
	if a.mode != modeBili || b == nil {
		return
	}
	a.biliFavDialogFor(c, b.player)
}

func (a *app) biliFavDialogFor(c *ui.Context, bp *biliPlayer) {
	if bp == nil || !bp.favOpen {
		return
	}
	ui.DialogBase(c.Key("bili-fav"), &bp.favOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.5))
		panel.Width(340).MaxHeight(440).Padding(18, 20).Gap(12).Radius(16).
			AlignItems(ui.Stretch).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl("添加到收藏夹"))
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("添加到收藏夹")).FontSize(15).FontWeight(700).TextColor(pal.strong).Grow(1)
			if iconButton(c.Key("bili-fav-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				bp.favOpen = false
			}
		})
		ui.Box(c).Height(1).Background(pal.hairline)

		switch {
		case bp.favLoading:
			ui.Column(c).Height(120).Center().Children(func() {
				ui.Text(c, tl("正在加载收藏夹…")).FontSize(12.5).TextColor(pal.faint)
			})
		case bp.favErr != "":
			ui.Text(c, tl(bp.favErr)).FontSize(12.5).TextColor(pal.accent)
		case len(bp.favFolders) == 0:
			ui.Column(c).Height(100).Center().Children(func() {
				ui.Text(c, tl("暂无可用收藏夹")).FontSize(12.5).TextColor(pal.faint)
			})
		default:
			ui.Scroll(c.Key("bili-fav-list")).MaxHeight(260).Gap(6).Children(func() {
				for _, f := range bp.favFolders {
					sel := bp.favSelected[f.ID]
					row := ui.ButtonBase(c.Key(fmt.Sprintf("bfav:%d", f.ID))).Row().FillWidth().Padding(9, 10).Gap(10).Radius(8).
						AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(f.Title))
					if sel {
						row.Background(pal.accent.Alpha(0.12)).Border(1, pal.accent.Alpha(0.4))
					} else if row.Hovered() {
						row.Background(pal.hover).Border(1, pal.hairline)
					} else {
						row.Background(pal.pillBg).Border(1, pal.hairline)
					}
					row.Children(func() {
						ui.Box(c).Size(16, 16).Radius(4).Center().
							Background(onOff(sel, pal.accent, ui.Transparent)).
							Border(1, onOff(sel, pal.accent, pal.faint)).Children(func() {
							if sel {
								ui.Icon(c, iconCheck).Size(11, 11).TextColor(white)
							}
						})
						ui.Text(c, tl(f.Title)).FontSize(13).FontWeight(onOff(sel, 600, 400)).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
						ui.Text(c, fmt.Sprintf("%d", f.Count)).FontSize(11.5).TextColor(pal.faint).SingleLine()
					})
					if row.Clicked() {
						bp.favSelected[f.ID] = !sel
					}
				}
			})
		}

		ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("bili-fav-cancel"), tl("取消")).Clicked() {
				bp.favOpen = false
			}
			if ui.Button(c.Key("bili-fav-save"), tl(onOff(bp.favSaving, "保存中…", "确认"))).Disabled(bp.favLoading || bp.favSaving).Clicked() {
				a.biliSaveFavFolders(bp)
			}
		})
	})
}

// --- Danmaku & Comment Composers + Comment Like ---

func (a *app) biliSendDanmaku(bp *biliPlayer) {
	if !a.biliRequireLogin("登录后可发送弹幕") || bp == nil || bp.dmSending {
		return
	}
	text := strings.TrimSpace(bp.dmDraft)
	if text == "" {
		return
	}
	b := a.bili
	cid := bp.currentCID()
	if cid <= 0 {
		return
	}
	at := bp.currentPos()
	bp.dmSending = true
	aid, svc := bp.video.AID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		dmid, err := svc.SendDanmaku(ctx, aid, cid, at, text, 0xFFFFFF, 1)
		cancel()
		a.post(func() {
			if a.bili != b || !b.ownsPlayer(bp) {
				return
			}
			bp.dmSending = false
			if err != nil {
				a.biliNotify(bp, err.Error())
				return
			}
			bp.dmDraft = ""
			dm := bili.Danmaku{
				ID:    dmid,
				At:    at + 200*time.Millisecond,
				Mode:  1,
				Color: 0xFFFFFF,
				Text:  text,
			}
			idx := sort.Search(len(bp.danmaku), func(i int) bool { return bp.danmaku[i].At > dm.At })
			bp.danmaku = append(bp.danmaku, bili.Danmaku{})
			copy(bp.danmaku[idx+1:], bp.danmaku[idx:])
			bp.danmaku[idx] = dm
			a.biliNotify(bp, "弹幕已发送")
		})
	}()
}

func (a *app) biliPostComment(bp biliCommentPanel) {
	if !a.biliRequireLogin("登录后可发表评论") || bp.comments == nil || bp.comments.sending {
		return
	}
	msg := strings.TrimSpace(bp.cmDraft)
	if msg == "" || bp.comments.oid <= 0 {
		return
	}
	b := a.bili
	kind, oid := bp.comments.commentType, bp.comments.oid
	dyn, ok := b.svc.(bili.DynamicCommentInteractions)
	if kind != 1 && !ok {
		a.toast = "动态评论暂不可用"
		return
	}
	bp.comments.sending = true
	rootRPID, parentRPID := bp.cmReplyRoot, bp.cmReplyParent
	f, svc := bp.comments, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		var cm bili.Comment
		var err error
		if kind == 1 {
			cm, err = svc.PostComment(ctx, oid, rootRPID, parentRPID, msg)
		} else {
			cm, err = dyn.PostCommentByType(ctx, kind, oid, rootRPID, parentRPID, msg)
		}
		cancel()
		a.post(func() {
			if a.bili != b || !b.hasCommentPanel(bp) {
				return
			}
			bp.comments.sending = false
			if err != nil {
				a.biliNotify(bp.player, err.Error())
				return
			}
			bp.cmDraft = ""
			bp.cmReplyRoot = 0
			bp.cmReplyParent = 0
			bp.cmReplyToName = ""
			if rootRPID > 0 {
				th := f.threads[rootRPID]
				if th == nil {
					th = &biliReplyThread{seen: map[int64]bool{}, page: 1}
					f.threads[rootRPID] = th
				}
				th.open = true
				th.loaded = true
				th.appendUnique([]bili.Comment{cm})
				for i := range f.items {
					if f.items[i].RPID == rootRPID {
						f.items[i].ReplyCount++
						break
					}
				}
			} else {
				if cm.RPID > 0 {
					if f.seen == nil {
						f.seen = map[int64]bool{}
					}
					f.seen[cm.RPID] = true
				}
				f.items = append([]bili.Comment{cm}, f.items...)
				f.total++
			}
			a.biliNotify(bp.player, "评论已发布")
		})
	}()
}

func (a *app) biliToggleCommentLike(f *biliCommentFeed, rpid int64) {
	if !a.biliRequireLogin("登录后可点赞评论") || f == nil || f.oid <= 0 || rpid <= 0 {
		return
	}
	b := a.bili
	cm := f.find(rpid)
	if cm == nil {
		return
	}
	kind, oid, svc := f.commentType, f.oid, b.svc
	dyn, ok := svc.(bili.DynamicCommentInteractions)
	if kind != 1 && !ok {
		a.toast = "动态评论暂不可用"
		return
	}
	target := !cm.Liked
	biliSetLiked(cm, target)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		var err error
		if kind == 1 {
			err = svc.LikeComment(ctx, oid, rpid, target)
		} else {
			err = dyn.LikeCommentByType(ctx, kind, oid, rpid, target)
		}
		cancel()
		if err == nil {
			return
		}
		a.post(func() {
			if a.bili != b {
				return
			}
			// Roll back optimistic toggle on failure.
			if cm := f.find(rpid); cm != nil && cm.Liked == target {
				biliSetLiked(cm, !target)
			}
			a.toast = err.Error()
		})
	}()
}

func biliSetLiked(cm *bili.Comment, liked bool) {
	cm.Liked = liked
	if liked {
		cm.Likes++
	} else if cm.Likes > 0 {
		cm.Likes--
	}
}

// --- Cloud Watch Progress Sync (/x/v2/history/report) ---

func (a *app) biliReportProgress(bp *biliPlayer, pos time.Duration, force bool) {
	if bp == nil {
		return
	}
	now := time.Now()
	sec := int64(pos / time.Second)
	// The cross-mode timeline keeps it whether or not Bilibili was told,
	// throttled on per-frame ticks so playback doesn't lock or dirty the log 60x/s.
	if bp.video.BVID != "" && pos > 0 {
		it := hub.Item{
			Source: hub.Bili, ID: bp.video.BVID, Title: bp.video.Title,
			Author: bp.video.Owner.Name, Cover: bp.video.Cover,
			Duration: bp.duration(), Progress: pos,
			Ref: bp.currentCID(), // the part, which picks up where it was left (#360)
		}
		if season := bp.pgcSeasonID; bp.pgc != nil || season > 0 {
			// A Bangumi episode goes on as its season, as B站's own history has it.
			if bp.pgc != nil && bp.pgc.SeasonID > 0 {
				season = bp.pgc.SeasonID
			}
			it.ID, it.Author = "", "" // no season known yet: nothing to reopen
			if season > 0 {
				it.ID = biliSeasonID(season)
			}
			if ep, ok := bp.currentPGCEpisode(); ok {
				it.Ref, it.Episode = ep.EPID, bp.pgcEpIdx+1
			}
		}
		if it.ID != "" {
			hubKey := fmt.Sprintf("%s:%d:%d", it.ID, it.Ref, it.Episode)
			jump := sec - bp.lastHubSec
			if jump < 0 {
				jump = -jump
			}
			if force || bp.lastHubWall.IsZero() || bp.lastHubKey != hubKey ||
				now.Sub(bp.lastHubWall) >= biliProgressReportInterval ||
				jump >= int64(biliProgressReportInterval/time.Second) {
				bp.lastHubWall = now
				bp.lastHubKey = hubKey
				bp.lastHubSec = sec
				a.recordItem(it)
			}
		}
	}
	b := a.bili
	if b == nil || b.svc == nil || !b.signedIn {
		return
	}
	aid, cid := bp.video.AID, bp.currentCID()
	if aid <= 0 || cid <= 0 {
		return
	}
	if sec <= 0 {
		return
	}
	if !force {
		if !bp.lastReportWall.IsZero() && now.Sub(bp.lastReportWall) < biliProgressReportInterval {
			return
		}
		diff := sec - bp.lastReportSec
		if diff < 0 {
			diff = -diff
		}
		if bp.lastReportSec > 0 && diff < 5 {
			return
		}
	} else if bp.lastReportSec == sec {
		return
	}

	bp.lastReportWall = now
	bp.lastReportSec = sec
	w := bili.WatchProgress{AID: aid, CID: cid, Progress: pos, Duration: bp.duration()}
	if ep, ok := bp.currentPGCEpisode(); ok && bp.pgc.SeasonID > 0 {
		w.SeasonID, w.EPID, w.Kind = bp.pgc.SeasonID, ep.EPID, bp.pgc.Kind
	}
	svc := b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = svc.ReportProgress(ctx, w)
		cancel()
	}()
}
