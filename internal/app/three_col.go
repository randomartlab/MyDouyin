package app

import "github.com/egoist/mygo/ui"

// 竖屏宽屏三栏布局 (#982): turned on, 抖音 playing a portrait video in a
// window wide enough lays out three columns: 相关推荐 (or 合集) at the
// left, the video in the middle, and at the right the comments, which TA的作品
// takes the place of where the avatar or F opens it. A landscape video, a
// narrow window, 全屏, 清屏, 分屏, a grid or 互动面板位置 下方 fold the left
// column away and the page is as it was.

// threeColLeftWidth is how wide the left column is, wanting want, beside a
// portrait picture videoW wide in room, what it and the stage share; false
// where it would squeeze the picture.
func threeColLeftWidth(want, room, videoW float32) (float32, bool) {
	most := room - videoW
	if most < commentsMinW {
		return 0, false
	}
	return min(max(want, commentsMinW), most), true
}

// portrait reports whether s shows taller than wide: as its player decoded
// it, else as Douyin sized it. A picture of no known size yet is not, so that
// a landscape video does not open three columns before its first frame (#1039).
func (s *slot) portrait() bool {
	if s.vp != nil {
		if w, h := s.vp.Size(); w > 0 && h > 0 {
			return h > w
		}
	}
	return s.v.W > 0 && s.v.H > s.v.W
}

// threeColumns reports how wide the left column is beside p's video in a
// room winW×winH, the comments rightW wide at the right, and whether the
// three columns show. Showing, the comments are open, on 评论 or TA的作品,
// and the left column has 相关推荐 or 合集. Folding away, it closes the
// comments it opened itself, the user not having touched them since (#1039).
func (a *app) threeColumns(p *page, winW, winH, rightW float32) (float32, bool) {
	left, ok := a.threeColLayout(p, winW, winH, rightW)
	if a.sheet == nil {
		a.threeColOpened = false
	}
	if !ok {
		if a.threeColOpened {
			a.sheet, a.threeColOpened = nil, false
		}
		return 0, false
	}
	if a.sheet == nil {
		a.comments(p.list[p.idx])
		a.threeColOpened = true
	}
	if t := a.sheet.tab; t == sheetTabMix || t == sheetTabRelated {
		a.threeColLeft = t
		a.showSheetTab(a.sheet, sheetTabComments)
	}
	return left, true
}

// threeColLayout is threeColumns' answer, leaving the comments as they are.
func (a *app) threeColLayout(p *page, winW, winH, rightW float32) (float32, bool) {
	if !a.threeCol || a.mode != modeDouyin || !p.plays() || p.idx >= len(p.list) ||
		a.theater || a.clear || a.commentsBelow || a.split.on && !a.split.detached || a.notes != nil || a.dms != nil {
		return 0, false
	}
	s := p.list[p.idx]
	if s.v.Live != nil || s.v.IsReplay() || !s.portrait() {
		return 0, false
	}
	// The row's room, less its padding and its two gaps: what the left
	// column and the stage share, the picture filling the stage's height.
	room := winW - a.pageLeft() - 16 - 2*16 - rightW
	videoW := (winH - topBarHeight - 16) * 9 / 16
	return threeColLeftWidth(onOff(a.threeColLeftW > 0, a.threeColLeftW, sideW(winW)), room, videoW)
}

// threeColTab takes a press of 合集 or 相关推荐, which the left column shows
// while there are three columns, and reports whether it did.
func (a *app) threeColTab(t sheetTab) bool {
	if !a.threeColOn || t != sheetTabMix && t != sheetTabRelated {
		return false
	}
	a.threeColLeft = t
	return true
}

// threeColLeftMotion slides the left column in from the left, as
// videoSheetMotion slides the comments in from the right.
var threeColLeftMotion = ui.ElementTransition{
	Duration: videoSheetMotion.Duration,
	Ease:     smoothstep,
	Position: true,
	Enter:    &ui.Motion{X: -16, XPercent: -100},
	Exit:     &ui.Motion{X: -16, XPercent: -100},
}

// threeColPanel is the left column, w wide: 相关推荐 of the video playing, or
// its 合集 where it has one, loaded the first time each shows, and the strip
// along its right edge that sizes it.
func (a *app) threeColPanel(c *ui.Context, sh *sheet, w float32) {
	t := a.threeColLeft
	if t != sheetTabMix || !a.tabShows(sheetTabMix, sh.v) {
		t = sheetTabRelated
	}
	if f := sh.feed(t); len(f.items) == 0 && f.page == nil && !f.busy && !f.done && f.msg == "" {
		a.moreFeed(sh, t)
	}
	panel := ui.Column(c.Key("three-col-left")).Width(w).Radius(12).Clip().Background(pal.raised)
	resizing := false
	panel.Children(func() {
		ui.Row(c.Key("three-col-tabs")).Padding(10, 14, 6, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			for _, lt := range []sheetTab{sheetTabRelated, sheetTabMix} {
				if !a.tabShows(lt, sh.v) {
					continue
				}
				on := lt == t
				label := sheetTabs[lt].label
				b := ui.ButtonBase(c.Key(lt)).FocusRing(false).Label(tl(label)).Cursor(ui.CursorPointer)
				b.Children(func() {
					ui.Text(c, tl(label)).FontSize(13.5).FontWeight(onOff(on, 700, 500)).
						TextColor(onOff(on, pal.strong, onOff(b.Hovered(), pal.text, pal.muted))).SingleLine()
				})
				if b.Clicked() {
					a.threeColLeft = lt
				}
			}
		})
		if t == sheetTabMix {
			a.mixHead(c, sh)
		}
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			listFoot(c)
			a.sheetVideoList(c, sh, t, w)
		})
		resizing = sideResizer(c, "three-col-resizer", "左栏宽度分隔条", &a.threeColLeftW, &a.threeColDrag, w, true)
	})
	if !resizing {
		panel.Transition(threeColLeftMotion)
	}
}
