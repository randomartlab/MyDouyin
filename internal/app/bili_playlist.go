package app

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

type biliPlaylistSource uint8

const (
	biliPlaylistWatchLater biliPlaylistSource = iota
	biliPlaylistFavFolder
	biliPlaylistCollection
)

type biliPlayOrder uint8

const (
	biliPlayOrderSeq biliPlayOrder = iota
	biliPlayOrderReverse
	biliPlayOrderShuffle
)

func (o biliPlayOrder) label() string {
	switch o {
	case biliPlayOrderReverse:
		return "倒序"
	case biliPlayOrderShuffle:
		return "随机"
	default:
		return "顺序"
	}
}

var biliPlaylistSeedSeq atomic.Uint64

func nextBiliPlaylistSeed() uint64 {
	return uint64(time.Now().UnixNano()) ^ (biliPlaylistSeedSeq.Add(1) * 0x9e3779b97f4a7c15)
}

// biliPlaylist holds the MyBili playback queue across sequential, reverse,
// and deterministic shuffle orders (#397).
type biliPlaylist struct {
	source      biliPlaylistSource
	folderID    int64
	folderTitle string // favorite folder or collection name
	items       []bili.Video
	seen        map[string]bool
	hasMore     bool
	loading     bool

	order biliPlayOrder
	queue []int // indices into items in current playback order
	pos   int   // active position in queue

	list ui.ListState
	seed uint64
}

func newBiliPlaylist(source biliPlaylistSource, folderID int64, folderTitle string, items []bili.Video, startIdx int, order biliPlayOrder, hasMore bool, seed uint64) *biliPlaylist {
	pl := &biliPlaylist{
		source:      source,
		folderID:    folderID,
		folderTitle: strings.TrimSpace(folderTitle),
		seen:        make(map[string]bool, len(items)),
		hasMore:     hasMore,
		order:       order,
		seed:        seed,
	}
	if pl.seed == 0 {
		pl.seed = nextBiliPlaylistSeed()
	}
	keepItemIdx := -1
	for i, v := range items {
		if v.Invalid {
			continue
		}
		bvid := strings.TrimSpace(v.BVID)
		if bvid == "" || pl.seen[bvid] {
			continue
		}
		v.BVID = bvid
		pl.seen[bvid] = true
		if i == startIdx {
			keepItemIdx = len(pl.items)
		}
		pl.items = append(pl.items, v)
	}
	if len(pl.items) == 0 {
		return nil
	}
	pl.rebuildQueue(keepItemIdx)
	return pl
}

func (pl *biliPlaylist) rebuildQueue(keepItemIdx int) {
	n := len(pl.items)
	if n == 0 {
		pl.queue = nil
		pl.pos = 0
		return
	}
	pl.queue = make([]int, n)
	switch pl.order {
	case biliPlayOrderReverse:
		for i := range n {
			pl.queue[i] = n - 1 - i
		}
		if keepItemIdx >= 0 && keepItemIdx < n {
			pl.pos = n - 1 - keepItemIdx
		} else {
			pl.pos = 0
		}
	case biliPlayOrderShuffle:
		for i := range n {
			pl.queue[i] = i
		}
		rng := rand.New(rand.NewPCG(pl.seed, pl.seed^0x9e3779b97f4a7c15))
		for i := n - 1; i > 0; i-- {
			j := rng.IntN(i + 1)
			pl.queue[i], pl.queue[j] = pl.queue[j], pl.queue[i]
		}
		if keepItemIdx >= 0 && keepItemIdx < n {
			for i, idx := range pl.queue {
				if idx == keepItemIdx {
					pl.queue[0], pl.queue[i] = pl.queue[i], pl.queue[0]
					break
				}
			}
		}
		pl.pos = 0
	default:
		for i := range n {
			pl.queue[i] = i
		}
		if keepItemIdx >= 0 && keepItemIdx < n {
			pl.pos = keepItemIdx
		} else {
			pl.pos = 0
		}
	}
}

func (pl *biliPlaylist) currentItemIndex() int {
	if pl == nil || pl.pos < 0 || pl.pos >= len(pl.queue) {
		return -1
	}
	return pl.queue[pl.pos]
}

func (pl *biliPlaylist) current() (bili.Video, bool) {
	idx := pl.currentItemIndex()
	if idx < 0 || idx >= len(pl.items) {
		return bili.Video{}, false
	}
	return pl.items[idx], true
}

func (pl *biliPlaylist) entryAt(qIdx int) (bili.Video, bool) {
	if pl == nil || qIdx < 0 || qIdx >= len(pl.queue) {
		return bili.Video{}, false
	}
	idx := pl.queue[qIdx]
	if idx < 0 || idx >= len(pl.items) {
		return bili.Video{}, false
	}
	return pl.items[idx], true
}

func (pl *biliPlaylist) hasPrev() bool {
	return pl != nil && pl.pos > 0
}

func (pl *biliPlaylist) hasNext() bool {
	return pl != nil && pl.pos+1 < len(pl.queue)
}

func (pl *biliPlaylist) jump(qIdx int) (bili.Video, bool) {
	if pl == nil || qIdx < 0 || qIdx >= len(pl.queue) {
		return bili.Video{}, false
	}
	pl.pos = qIdx
	return pl.current()
}

func (pl *biliPlaylist) setOrder(order biliPlayOrder) bool {
	if pl == nil || pl.order == order {
		return false
	}
	cur := pl.currentItemIndex()
	pl.order = order
	if order == biliPlayOrderShuffle {
		pl.seed++
		if pl.seed == 0 {
			pl.seed = nextBiliPlaylistSeed()
		}
	}
	pl.rebuildQueue(cur)
	pl.list = ui.ListState{}
	return true
}

func (pl *biliPlaylist) appendItems(more []bili.Video, hasMore bool) int {
	if pl == nil {
		return 0
	}
	if pl.seen == nil {
		pl.seen = map[string]bool{}
	}
	var added []int
	for _, v := range more {
		if v.Invalid {
			continue
		}
		bvid := strings.TrimSpace(v.BVID)
		if bvid == "" || pl.seen[bvid] {
			continue
		}
		v.BVID = bvid
		pl.seen[bvid] = true
		added = append(added, len(pl.items))
		pl.items = append(pl.items, v)
	}
	pl.hasMore = hasMore
	if len(added) == 0 {
		return 0
	}
	switch pl.order {
	case biliPlayOrderReverse:
		for i := len(added) - 1; i >= 0; i-- {
			pl.queue = append(pl.queue, added[i])
		}
	case biliPlayOrderShuffle:
		rng := rand.New(rand.NewPCG(pl.seed+uint64(len(pl.items)), pl.seed^0x517cc1b727220a95))
		for i := len(added) - 1; i > 0; i-- {
			j := rng.IntN(i + 1)
			added[i], added[j] = added[j], added[i]
		}
		pl.queue = append(pl.queue, added...)
	default:
		pl.queue = append(pl.queue, added...)
	}
	return len(added)
}

func (pl *biliPlaylist) headerTitle() string {
	if pl == nil {
		return ""
	}
	if pl.source == biliPlaylistCollection {
		return biliFirstNonEmpty(pl.folderTitle, tl("合集与订阅"))
	}
	if pl.source == biliPlaylistFavFolder {
		if pl.folderTitle != "" {
			return tl("收藏夹") + " · " + pl.folderTitle
		}
		return tl("收藏夹")
	}
	return tl("稍后再看")
}

func (pl *biliPlaylist) progressText() string {
	if pl == nil || len(pl.queue) == 0 {
		return "0 / 0"
	}
	if pl.hasMore {
		return fmt.Sprintf("%d / %d+", pl.pos+1, len(pl.queue))
	}
	return fmt.Sprintf("%d / %d", pl.pos+1, len(pl.queue))
}

func (a *app) biliOpenWatchLaterPlaylist(items []bili.Video, startIdx int, order biliPlayOrder) {
	pl := newBiliPlaylist(biliPlaylistWatchLater, 0, "", items, startIdx, order, false, 0)
	if pl == nil {
		return
	}
	a.biliOpenPlaylist(pl)
}

func (a *app) biliOpenCollectionPlaylist(col bili.Collection, items []bili.Video, startIdx int, order biliPlayOrder) {
	pl := newBiliPlaylist(biliPlaylistCollection, col.ID, col.Title, items, startIdx, order, false, 0)
	if pl == nil {
		a.toast = "没有可播放的有效视频"
		return
	}
	a.biliOpenPlaylist(pl)
}

func (a *app) biliOpenFavFolderPlaylist(folderID int64, folderTitle string, fl *biliVideoList, startIdx int, order biliPlayOrder) {
	if fl == nil {
		return
	}
	if startIdx >= 0 && startIdx < len(fl.items) {
		v := fl.items[startIdx]
		if v.Invalid || strings.TrimSpace(v.BVID) == "" {
			a.toast = "该视频已失效"
			return
		}
	}
	pl := newBiliPlaylist(biliPlaylistFavFolder, folderID, folderTitle, fl.items, startIdx, order, fl.hasMore, 0)
	if pl == nil {
		if len(fl.items) > 0 {
			a.toast = "没有可播放的有效视频"
		}
		return
	}
	a.biliOpenPlaylist(pl)
}

func (a *app) biliOpenPlaylist(pl *biliPlaylist) {
	v, ok := pl.current()
	if !ok {
		return
	}
	a.biliOpenVideoWithPlaylist(v, 0, pl, true)
	if pl.hasMore && len(pl.queue)-1-pl.pos <= 3 {
		a.biliLoadPlaylistMore(pl)
	}
}

func (a *app) biliPlayPlaylistAt(pl *biliPlaylist, qIdx int) bool {
	var bp *biliPlayer
	if a.bili != nil {
		bp = a.bili.player
	}
	return a.biliPlayPlaylistAtFor(bp, pl, qIdx)
}

func (a *app) biliPlayPlaylistAtFor(bp *biliPlayer, pl *biliPlaylist, qIdx int) bool {
	v, ok := pl.jump(qIdx)
	if !ok {
		return false
	}
	if bp != nil && bp.owner != nil {
		a.biliOpenVideoInWindow(bp.owner, v, 0, pl, false)
	} else {
		a.biliOpenVideoInMain(v, 0, pl, false)
	}
	if pl.hasMore && len(pl.queue)-1-pl.pos <= 3 {
		a.biliLoadPlaylistMore(pl)
	}
	return true
}

func (a *app) biliStepPlaylist(delta int) bool {
	if a.bili == nil {
		return false
	}
	return a.biliStepPlaylistFor(a.bili.player, delta)
}

func (a *app) biliStepPlaylistFor(bp *biliPlayer, delta int) bool {
	if bp == nil || bp.playlist == nil || delta == 0 {
		return false
	}
	pl := bp.playlist
	nextPos := pl.pos + delta
	if nextPos < 0 || nextPos >= len(pl.queue) {
		return false
	}
	return a.biliPlayPlaylistAtFor(bp, pl, nextPos)
}

func (a *app) biliLoadPlaylistMore(pl *biliPlaylist) {
	b := a.bili
	if b == nil || b.svc == nil || !b.signedIn || pl == nil || pl.source != biliPlaylistFavFolder || pl.folderID <= 0 || !pl.hasMore || pl.loading {
		return
	}
	if b.mine == nil {
		b.mine = newBiliMineState()
	}
	fl := b.mine.favList(pl.folderID)
	if len(fl.items) > len(pl.items) {
		pl.appendItems(fl.items, fl.hasMore)
		if !pl.hasMore {
			return
		}
	}
	if fl.loading {
		return
	}
	pl.loading = true
	fl.loading = true
	gen, reqPage, folderID, svc := fl.gen, max(1, fl.page), pl.folderID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, hasMore, err := svc.FavResources(ctx, folderID, reqPage)
		cancel()
		a.post(func() {
			if a.bili != b {
				return
			}
			pl.loading = false
			if fl.gen == gen {
				fl.loading = false
			}
			if err != nil {
				return
			}
			if fl.gen == gen {
				fl.loaded = true
				fl.err = ""
				fl.appendUnique(items)
				fl.page = reqPage + 1
				fl.hasMore = hasMore
			}
			pl.appendItems(items, hasMore)
		})
	}()
}

// biliPlaylistActionBar renders the "播放全部 / 倒序播放 / 随机播放" bar at the
// top of MyBili Watch Later and favorite folder views (#397).
func (a *app) biliPlaylistActionBar(c *ui.Context, key string, inset float32, total int, onPlay func(order biliPlayOrder)) {
	a.biliPlaylistActionBarWithExtra(c, key, inset, total, onPlay, nil)
}

func (a *app) biliPlaylistActionBarWithExtra(c *ui.Context, key string, inset float32, total int, onPlay func(order biliPlayOrder), extra func()) {
	ui.Row(c.Key("bili-pl-bar:"+key)).Padding(8, inset+barGutter, 4, inset).Gap(8).AlignItems(ui.Center).Children(func() {
		playAll := ui.ButtonBase(c.Key("bili-pl-all:" + key)).Row().Height(32).PaddingX(14).Gap(6).Radius(16).
			AlignItems(ui.Center).FocusRing(false).Label(tl("播放全部"))
		playAll.Background(onOff(playAll.Hovered(), pal.accent.Alpha(0.9), pal.accent))
		playAll.Children(func() {
			ui.Icon(c, iconPlay).Size(12, 12).TextColor(white)
			ui.Text(c, tl("播放全部")).FontSize(13).FontWeight(600).TextColor(white).SingleLine()
		})
		if playAll.Clicked() {
			onPlay(biliPlayOrderSeq)
		}

		rev := ui.ButtonBase(c.Key("bili-pl-rev:" + key)).Row().Height(30).PaddingX(12).Gap(5).Radius(15).
			AlignItems(ui.Center).FocusRing(false).Label(tl("倒序播放"))
		rev.Background(onOff(rev.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
		rev.Children(func() {
			ui.Text(c, tl("倒序播放")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
		})
		if rev.Clicked() {
			onPlay(biliPlayOrderReverse)
		}

		shuf := ui.ButtonBase(c.Key("bili-pl-shuf:" + key)).Row().Height(30).PaddingX(12).Gap(5).Radius(15).
			AlignItems(ui.Center).FocusRing(false).Label(tl("随机播放"))
		shuf.Background(onOff(shuf.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
		shuf.Children(func() {
			ui.Icon(c, iconShuffle).Size(13, 13).TextColor(pal.muted)
			ui.Text(c, tl("随机播放")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
		})
		if shuf.Clicked() {
			onPlay(biliPlayOrderShuffle)
		}

		ui.Spacer(c)
		if total > 0 {
			ui.Text(c, tl(fmt.Sprintf("共 %d 个视频", total))).FontSize(12).TextColor(pal.faint).SingleLine()
		}
		if extra != nil {
			extra()
		}
	})
}

// biliPlaylistDrawerBody renders the in-player playlist tab in MyBili's right
// drawer with source header, order selector (顺序/倒序/随机), prev/next controls,
// and virtualized video entries (#397).
func (a *app) biliPlaylistDrawerBody(c *ui.Context, b *biliApp, bp *biliPlayer) {
	pl := bp.playlist
	if pl == nil || len(pl.queue) == 0 {
		return
	}

	ui.Column(c.Key("bili-pl-drawer-head")).Padding(10, 14, 8, 14).Gap(8).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl(pl.headerTitle())).FontSize(13).FontWeight(600).TextColor(pal.strong).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			ui.Row(c).Height(20).PaddingX(7).Radius(10).AlignItems(ui.Center).Background(pal.pillBg).Children(func() {
				ui.Text(c, tl(pl.progressText())).FontSize(11).FontWeight(600).TextColor(pal.muted).FontFeatures("tnum").SingleLine()
			})
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			for _, ord := range []biliPlayOrder{biliPlayOrderSeq, biliPlayOrderReverse, biliPlayOrderShuffle} {
				active := pl.order == ord
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("bili-pl-ord:%d", ord))).Height(24).PaddingX(9).Radius(6).
					Center().FocusRing(false).Label(tl(ord.label()))
				if active {
					btn.Background(pal.accent)
				} else {
					btn.Background(onOff(btn.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.cardBorder)
				}
				btn.Children(func() {
					ui.Text(c, tl(ord.label())).FontSize(11.5).FontWeight(onOff(active, 600, 500)).
						TextColor(onOff(active, white, pal.text)).SingleLine()
				})
				if btn.Clicked() {
					if pl.setOrder(ord) {
						a.biliNotify(bp, "播放列表："+ord.label())
					}
				}
			}

			ui.Spacer(c)

			if pl.pos > 0 {
				loc := ui.ButtonBase(c.Key("bili-pl-locate")).Height(24).PaddingX(7).Radius(6).Center().FocusRing(false).Label(tl("定位当前视频"))
				loc.Background(onOff(loc.Hovered(), pal.pillHoverBg, pal.pillBg)).Children(func() {
					ui.Text(c, tl("定位")).FontSize(11).TextColor(pal.muted).SingleLine()
				})
				if loc.Clicked() {
					pl.list.ScrollTo(pl.pos, ui.Center)
				}
			}

			prevBtn := iconButton(c.Key("bili-pl-prev"), iconBack, 14, onOff(pl.hasPrev(), pal.text, pal.faint), "播放列表上一条")
			if !pl.hasPrev() {
				prevBtn.Disabled(true)
			} else if prevBtn.Clicked() {
				a.biliStepPlaylistFor(bp, -1)
			}

			nextBtn := iconButton(c.Key("bili-pl-next"), iconNext, 14, onOff(pl.hasNext(), pal.text, pal.faint), "播放列表下一条")
			if !pl.hasNext() {
				nextBtn.Disabled(true)
			} else if nextBtn.Clicked() {
				a.biliStepPlaylistFor(bp, 1)
			}
		})
	})

	ui.Box(c).FillWidth().Height(1).Background(pal.hairline)

	nRows := len(pl.queue)
	pl.list.KeepOffset = true
	pl.list.Key = func(row int) any {
		if row == nRows {
			return "bili-pl-foot"
		}
		v, _ := pl.entryAt(row)
		return fmt.Sprintf("%d:%s", row, v.BVID)
	}
	totalRows := nRows
	if pl.hasMore || pl.loading {
		totalRows++
	}
	ui.List(c.Key(fmt.Sprintf("bili-pl-list:%d:%d", pl.source, pl.folderID)), &pl.list, totalRows, func(row int) {
		if row >= nRows-3 && pl.hasMore && !pl.loading {
			a.biliLoadPlaylistMore(pl)
		}
		if row == nRows {
			ui.Row(c.Key("bili-pl-foot")).Padding(12, 14).Justify(ui.Center).Children(func() {
				if pl.loading {
					ui.Text(c, tl("载入更多视频中…")).FontSize(11.5).TextColor(pal.faint)
				}
			})
			return
		}
		v, ok := pl.entryAt(row)
		if !ok {
			return
		}
		active := row == pl.pos
		if a.biliSideRow(c, b, bp, fmt.Sprintf("bpl:%d:%s", row, v.BVID), biliFirstNonEmpty(v.Title, v.BVID), v.Cover, v.Duration, active, func() {
			if active {
				ui.Text(c, tl("正在播放")).FontSize(12).TextColor(pal.accent).SingleLine()
			} else if v.Owner.Name != "" {
				ui.Text(c, tl(v.Owner.Name)).FontSize(11.5).TextColor(pal.faint).SingleLine()
			} else if v.Duration > 0 && v.Cover == "" {
				ui.Text(c, tl(biliClock(v.Duration))).FontSize(11.5).TextColor(pal.faint).SingleLine()
			}
		}) && !active {
			a.biliPlayPlaylistAtFor(bp, pl, row)
		}
	}).Grow(1).Padding(2, 8, 12, 8)
}
