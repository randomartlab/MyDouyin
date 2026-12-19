package app

import (
	"cmp"
	"errors"
	"log"
	"slices"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// pickLayout is how 精选 lays out its first video (#906): the big card that
// plays silent, as Douyin's does; the big card only where the window is wide;
// or a card like the others, previewing on hover as they do. It is chosen in
// 抖音's settings only, 精选's top keeping just its categories (#1038).
type pickLayout string

const (
	pickFeatured pickLayout = ""
	pickAuto     pickLayout = "auto"
	pickUniform  pickLayout = "uniform"
)

var pickLayouts = []struct {
	value pickLayout
	label string
}{{pickFeatured, "放大突出"}, {pickAuto, "自动"}, {pickUniform, "统一等大"}}

// pickAutoHeroCols is the fewest columns 自动 shows the big card in: at three
// it takes two of them and leaves one for the cards beside it.
const pickAutoHeroCols = 4

// pickHero reports whether 精选's grid, cols columns wide, opens with the big card.
func (a *app) pickHero(cols int) bool {
	switch a.pickLayout {
	case pickUniform:
		return false
	case pickAuto:
		return cols >= pickAutoHeroCols
	}
	return cols >= 3
}

// setPickLayout lays 精选 out as l, a value of pickLayouts; any other is 放大突出.
// Without the big card nothing previews until the pointer rests on a card,
// so the big card's preview stops at once rather than after pickHoverDelay.
func (a *app) setPickLayout(l pickLayout) {
	switch l {
	case pickAuto, pickUniform:
	default:
		l = pickFeatured
	}
	a.pickLayout = l
	if l == pickFeatured {
		return
	}
	a.pickPrev.idx, a.pickPrev.hover = -1, -1
	if len(a.pages) > 0 && a.cur() == a.picks {
		a.fill()
	}
}

func pickLayoutLabel(l pickLayout) string {
	for _, o := range pickLayouts {
		if o.value == l {
			return o.label
		}
	}
	return pickLayouts[0].label
}

func pickLayoutOf(label string) pickLayout {
	for _, o := range pickLayouts {
		if o.label == label {
			return o.value
		}
	}
	return pickFeatured
}

func pickLayoutLabels() []string {
	labels := make([]string, len(pickLayouts))
	for i, o := range pickLayouts {
		labels[i] = o.label
	}
	return labels
}

// gridPreview is whether 精选's covers play silent previews (#913): as
// pickLayout has it, only under the resting pointer, or never, which leaves
// static covers and opens no stream at all.
type gridPreview string

const (
	gridPreviewOn    gridPreview = ""
	gridPreviewHover gridPreview = "hover"
	gridPreviewOff   gridPreview = "off"
)

var gridPreviews = []struct {
	value gridPreview
	label string
}{{gridPreviewOn, "开启"}, {gridPreviewHover, "仅悬停预览"}, {gridPreviewOff, "关闭预览"}}

// restPreview reports whether 精选's first card plays with no pointer on
// it, the grid having the big card (hasBig).
func (a *app) restPreview(hasBig bool) bool {
	return a.gridPreview == gridPreviewOn && (hasBig || a.pickLayout == pickFeatured)
}

// setGridPreview sets 精选's previews to m, a value of gridPreviews; any
// other is 开启. Leaving 开启 stops the preview playing at once.
func (a *app) setGridPreview(m gridPreview) {
	switch m {
	case gridPreviewHover, gridPreviewOff:
	default:
		m = gridPreviewOn
	}
	a.gridPreview = m
	if m == gridPreviewOn {
		return
	}
	a.pickPrev.idx, a.pickPrev.hover = -1, -1
	if len(a.pages) > 0 && a.cur() == a.picks {
		a.fill()
	}
}

func gridPreviewLabel(m gridPreview) string {
	for _, o := range gridPreviews {
		if o.value == m {
			return o.label
		}
	}
	return gridPreviews[0].label
}

func gridPreviewOf(label string) gridPreview {
	for _, o := range gridPreviews {
		if o.label == label {
			return o.value
		}
	}
	return gridPreviewOn
}

// 推荐's views (#907): one video at a time, or its videos as covers in the
// grid every other list has, which plays a cover's video and steps on from it.
const (
	feedStreamLabel = "单视频沉浸流"
	feedGridLabel   = "多视频网格"
)

// feedGrid reports whether 推荐 shows its videos as covers.
func (a *app) feedGrid() bool { return a.feed != nil && a.feed.grid }

// setFeedGrid shows 推荐 as covers or one video at a time. On screen, the
// video playing pauses as the covers come, as Escape leaves one of them,
// and the covers give way to the video they left off at, playing.
func (a *app) setFeedGrid(on bool) {
	p := a.feed
	if p == nil || p.grid == on {
		return
	}
	shown := len(a.pages) > 0 && a.cur() == p
	if on && shown && p.idx < len(p.list) {
		a.hold(p.list[p.idx])
	}
	p.grid, p.playing, p.covers = on, false, feedCardShape(a.feedRatio)
	if !shown {
		return
	}
	a.sheet = nil
	if on {
		a.exitTheaterIfNotPlaying()
	} else {
		a.paused = false
	}
	a.fill()
}

// feedCardRatios are 推荐网格卡片比例 (#964): 推荐's covers upright, as #907
// showed them, or wide, cropped from the middle, or laid out as 精选's
// (#1036); by the value settings.json keeps.
var feedCardRatios = []struct {
	value string
	shape coverShape
	label string
}{
	{"", portraitCovers, "竖屏 3:4"},
	{"16:9", liveCovers, "横屏 16:9"},
	{"4:3", landscapeCovers, "横屏 4:3"},
	{feedRatioPicks, landscapeCovers, "与精选一致"},
}

// feedRatioPicks is 与精选一致: 推荐's grid with 精选's cards, columns, gaps
// and first card, as 精选首卡布局 has it.
const feedRatioPicks = "picks"

// picksLayout reports whether p's grid is laid out as 精选's: 精选, and
// 推荐 与精选一致.
func (a *app) picksLayout(p *page) bool {
	return p == a.picks || p == a.feed && a.feedRatio == feedRatioPicks
}

func feedCardShape(value string) coverShape {
	for _, r := range feedCardRatios {
		if r.value == value {
			return r.shape
		}
	}
	return portraitCovers
}

// normalizeFeedCardRatio is value if 推荐网格卡片比例 offers it, else 竖屏 3:4's.
func normalizeFeedCardRatio(value string) string {
	for _, r := range feedCardRatios {
		if r.value == value {
			return value
		}
	}
	return ""
}

func feedCardRatioLabel(value string) string {
	for _, r := range feedCardRatios {
		if r.value == value {
			return r.label
		}
	}
	return feedCardRatios[0].label
}

func feedCardRatioOf(label string) string {
	for _, r := range feedCardRatios {
		if r.label == label {
			return r.value
		}
	}
	return ""
}

func feedCardRatioLabels() []string {
	labels := make([]string, len(feedCardRatios))
	for i, r := range feedCardRatios {
		labels[i] = r.label
	}
	return labels
}

// setFeedCardRatio shapes 推荐's cards as value, one of feedCardRatios; any
// other is 竖屏 3:4. Showing covers, the grid reflows at once.
func (a *app) setFeedCardRatio(value string) {
	a.feedRatio = normalizeFeedCardRatio(value)
	if p := a.feed; p != nil && p.grid {
		p.covers = feedCardShape(a.feedRatio)
	}
}

// cardCover is the picture p's card for v shows: the cover as its list crops
// it, or on 推荐's wide cards (#964) its 16:9 cover or its picture at the
// video's own proportions, which crop to a wide card better than an upright
// cover does.
func (a *app) cardCover(p *page, v dy.Video) string {
	if p == a.feed && p.covers != portraitCovers {
		return cmp.Or(v.WideCover, v.Poster, v.Cover)
	}
	return v.Cover
}

// feedViewToggle is 推荐's view in the top bar, beside its refresh: the
// grid's icon, lit while 推荐 shows covers. 卡片比例 is in settings only (#1036).
func (a *app) feedViewToggle(c *ui.Context) {
	grid := a.feedGrid()
	label := onOff(grid, "切换为单视频沉浸流", "切换为多视频网格")
	if iconButton(c.Key("feed-view"), iconGrid, 16, onOff(grid, pal.accent, pal.muted), label).Tooltip(tl(label)).Clicked() {
		a.setFeedGrid(!grid)
	}
}

// gridLayoutRows are 精选首卡布局, 精选视频自动预览, 右键视频弹出快捷预览,
// 推荐页视图 and 推荐网格卡片比例 in 抖音's settings.
func (a *app) gridLayoutRows(s *settingsUI) {
	s.row("精选首卡布局", "放大突出：首个视频占两行并静音预览；自动：窄窗口统一等大；统一等大：首个视频与其他视频一样大，悬停才预览", func() {
		s.seg("pickLayout", "精选首卡布局选择", pickLayoutLabel(a.pickLayout), pickLayoutLabels(), func(v string) {
			a.setPickLayout(pickLayoutOf(v))
		})
	})
	s.row("精选视频自动预览", "开启：按首卡布局静音预览，悬停其他视频也预览；仅悬停预览：只预览指针停留的视频；关闭预览：只显示封面，不加载任何预览视频", func() {
		labels := make([]string, len(gridPreviews))
		for i, o := range gridPreviews {
			labels[i] = o.label
		}
		s.seg("pickPreview", "精选视频自动预览选择", gridPreviewLabel(a.gridPreview), labels, func(v string) {
			a.setGridPreview(gridPreviewOf(v))
		})
	})
	s.row("右键视频弹出快捷预览", "右键视频封面打开大图预览浮层，可旋转、镜像、复制链接和下载封面；关闭时右键弹出原有菜单", func() {
		on := !a.dyPreview.off
		if ui.Switch(s.c.Key("dyCoverPreview"), &on).Label(tl("右键视频弹出快捷预览开关")).Changed() {
			a.dyPreview.off = !on
		}
	})
	s.row("推荐页视图", "单视频沉浸流逐条播放；多视频网格一屏浏览多条推荐，点开后上下切换，返回回到网格", func() {
		s.seg("feedView", "推荐页视图选择", onOff(a.feedGrid(), feedGridLabel, feedStreamLabel), []string{feedStreamLabel, feedGridLabel}, func(v string) {
			a.setFeedGrid(v == feedGridLabel)
		})
	})
	s.row("推荐网格卡片比例", "多视频网格里封面卡片的形状；横屏时封面居中裁切、不拉伸，每行卡片更少；与精选一致：卡片比例、列宽、间距和首卡布局都与精选页相同", func() {
		s.seg("feedRatio", "推荐网格卡片比例选择", feedCardRatioLabel(a.feedRatio), feedCardRatioLabels(), func(v string) {
			a.setFeedCardRatio(feedCardRatioOf(v))
		})
	})
}

// canDislikeCard reports whether p's card for s offers 不感兴趣: 推荐's
// covers', and 精选's in every category (#1035).
func (a *app) canDislikeCard(p *page, s *slot) bool {
	return (p == a.feed || p == a.picks) && !p.plays() && a.mode == modeDouyin && s.v.ID != "" && s.v.Live == nil && a.markNotInterested != nil
}

// dislikeButton is 不感兴趣 at the top right of a 推荐 or 精选 card the pointer is on.
func (a *app) dislikeButton(c *ui.Context, p *page, i int, hovered bool) {
	if !hovered || i >= len(p.list) || !a.canDislikeCard(p, p.list[i]) {
		return
	}
	b := ui.ButtonBase(c.Key("dislike")).Absolute().Top(8).Right(8).Height(24).PaddingX(8).Radius(6).Gap(4).
		Row().AlignItems(ui.Center).FocusRing(false).Label(tl("不感兴趣")).Cursor(ui.CursorPointer)
	b.Background(onOff(b.Hovered(), ui.RGBA(0, 0, 0, 0.75), ui.RGBA(0, 0, 0, 0.5))).Children(func() {
		ui.Icon(c, iconClose).Size(10, 10).TextColor(white)
		ui.Text(c, tl("不感兴趣")).FontSize(12).FontWeight(500).TextColor(white).SingleLine()
	})
	if b.Clicked() {
		a.dislikeCard(p, p.list[i])
	}
}

// dislikeCard tells Douyin 不感兴趣 for s and takes its card out of p at
// once; a toast tells what Douyin answered. 精选's preview starts over from
// the cards left, and a report Douyin refuses there leaves the card hidden
// with a plain note rather than its error.
func (a *app) dislikeCard(p *page, s *slot) {
	if !a.signedIn {
		a.openActiveLogin()
		return
	}
	i := slices.Index(p.list, s)
	if i < 0 {
		return
	}
	a.release(s)
	p.list = slices.Delete(p.list, i, i+1)
	if p.idx > i || p.idx >= len(p.list) {
		p.idx = max(0, p.idx-1)
	}
	if p == a.picks {
		a.pickPrev.idx, a.pickPrev.hover = -1, -1
	}
	picks, mark, id := p == a.picks, a.markNotInterested, s.v.ID
	go func() {
		err := mark(id)
		a.post(func() {
			if err == nil {
				a.toast = "已标记不感兴趣"
				return
			}
			log.Printf("dy: 不感兴趣 %s: %v", id, err)
			switch {
			case errors.Is(err, dy.ErrNeedLogin):
				a.toast = "不感兴趣没成功：" + err.Error()
				a.recheckLogin("不感兴趣")
			case picks:
				a.toast = "已从精选隐藏，抖音未记录这次不感兴趣"
			default:
				a.toast = "不感兴趣没成功：" + err.Error()
			}
		})
	}()
	if len(a.pages) > 0 && a.cur() == p {
		a.fill()
	}
}
