package app

import (
	"cmp"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// dyCoverPreview is a Douyin card's cover opened large by a right click
// (#917): its whole caption, the cover turned and mirrored as the stage
// turns a video, and the card's actions below it.
type dyCoverPreview struct {
	open bool
	off  bool // 设置: a right click opens the card's menu instead
	page *page
	slot *slot
	orientation
	menu   bool      // 镜像与旋转's menu is open
	turned time.Time // when a held rotate key last turned it
}

// dyPreviewable reports whether a right click on v's card opens the preview.
func (a *app) dyPreviewable(v dy.Video) bool {
	return !a.dyPreview.off && v.Live == nil && dyPlayerCover(v) != ""
}

func (a *app) openDyPreview(p *page, s *slot) {
	a.dyPreview = dyCoverPreview{open: true, off: a.dyPreview.off, page: p, slot: s}
}

// dyPreviewKeys turn the cover by the keys that turn the stage's video:
// a press a quarter, a held key a quarter each rotationHoldDelay, the
// mirror keys flip it as it shows, and the reset key sets it back upright
// and unmirrored.
func (a *app) dyPreviewKeys(c *ui.Context, panel ui.Element) {
	d := &a.dyPreview
	for _, k := range a.bound(actRotateVideo).combos {
		if panel.OverlayShortcut(k.mods, k.key) {
			if now := c.Now(); !c.ShortcutRepeated() || now.Sub(d.turned) >= rotationHoldDelay {
				d.turn(1)
				d.turned = now
			}
		}
	}
	for _, k := range a.bound(actResetRotation).combos {
		if panel.OverlayShortcut(k.mods, k.key) {
			d.reset()
		}
	}
	for i, act := range [2]keyActionID{actMirrorH, actMirrorV} {
		for _, k := range a.bound(act).combos {
			if panel.OverlayShortcut(k.mods, k.key) {
				d.mirror(i == 0)
			}
		}
	}
}

// dyPreviewDialog fits the turned cover in the window, reserving room for
// up to four lines below it. The footer takes only the height it needs.
func (a *app) dyPreviewDialog(c *ui.Context) {
	d := &a.dyPreview
	if d.open && (d.slot == nil || !a.isShortVideo()) {
		d.open = false
	}
	if !d.open {
		d.menu = false
		return
	}
	p, s := d.page, d.slot
	v := s.v
	winW, winH := c.Size()
	url := dyPlayerCover(v)
	// The grid may already have decoded the same URL at thumbnail size.
	// Show its copy while the larger one loads or if that request fails.
	bmp := a.img.getKeyed("@full:"+douyinCoverKey(url), url, wideCoverEdge)
	if bmp == nil {
		bmp = a.img.getSized(v.Cover, coverEdge)
	}
	iw, ih := v.W, v.H
	if bmp != nil {
		iw, ih = bmp.Size()
	}
	if iw <= 0 || ih <= 0 {
		iw, ih = 4, 3
	}

	ui.DialogBase(c.Key("dy-cover-preview"), &d.open, func(back, panel ui.Element) {
		a.dyPreviewKeys(c, panel)
		back.Background(ui.RGBA(0, 0, 0, 0.7))
		const fontSize, lineH = 13.5, 18
		captionH := onOff[float32](winH < 480, 3*lineH, 4*lineH)
		maxW := min(winW*0.9, 1120)
		maxH := max(1, winH*0.92-captionH-16)
		tw, th := rotatedVideoSize(float32(iw), float32(ih), d.turns)
		fit := min(maxW/tw, maxH/th)
		// Leave room for the caption and four buttons in short windows.
		w, h := max(tw*fit, min(maxW, 144)), th*fit
		panel.Width(w).Radius(14).Clip().Background(ui.RGB(24, 26, 34)).Label(tl("视频快捷预览"))
		ui.Box(c.Key("stage")).Size(w, h).Clip().Children(func() {
			if bmp == nil {
				ui.Text(c, tl("载入中…")).FontSize(13).TextColor(vid.muted).Absolute().Top(h/2 - 9).Left(0).Right(0).TextAlign(ui.Center)
			} else {
				bw, bh := float32(iw)*fit, float32(ih)*fit
				d.orient(ui.Image(c, bmp).Absolute().Left((w-bw)/2).Top((h-bh)/2).Size(bw, bh).Fit(ui.Contain))
			}
			close := ui.ButtonBase(c.Key("close")).Absolute().Top(8).Right(8).Size(28, 28).Radius(14).Center().
				Label(tl("关闭快捷预览")).Tooltip(tl("关闭快捷预览")).Cursor(ui.CursorPointer)
			close.Background(ui.RGBA(0, 0, 0, onOff[float32](close.Hovered(), 0.72, 0.4))).Children(func() {
				ui.Icon(c, iconClose).Size(14, 14).TextColor(white)
			})
			if close.Clicked() {
				d.open = false
			}
		})
		size := min(float32(32), w/7)
		gap := onOff[float32](w < 224, 2, 4)
		ui.Row(c.Key("footer")).Width(w).Padding(8).Gap(gap).AlignItems(ui.Center).Children(func() {
			ui.Scroll(c.Key("caption")).Grow(1).MinWidth(0).MaxHeight(captionH).Children(func() {
				ui.Text(c, tl(cmp.Or(v.Desc, "无标题"))).FontSize(fontSize).LineHeight(lineH / fontSize).TextColor(vid.text).Shrink(0).Selectable()
			})
			action := func(key string, icon *ui.SVG, label string) ui.Element {
				b := ui.ButtonBase(c.Key(key)).Size(size, size).Radius(8).Center().
					Label(tl(label)).Tooltip(tl(label)).Cursor(ui.CursorPointer)
				return b.Background(onOff(b.Hovered() || key == "orient" && d.menu, vid.press, ui.Color{})).Children(func() {
					ui.Icon(c, icon).Size(16, 16).TextColor(vid.text)
				})
			}
			a.dyPreviewOrientMenu(c, action("orient", iconRotateVideo, "镜像与旋转"))
			if a.canDislikeCard(p, s) && action("dislike", iconEyeOff, "不感兴趣").Clicked() {
				d.open = false
				a.dislikeCard(p, s)
			}
			if action("copy-link", iconCopy, "复制链接").Clicked() {
				a.copyLink(v)
			}
			if action("download-cover", iconDownload, "下载封面").Clicked() {
				a.downloadDyCover(v, url)
			}
		})
	})
}

func (a *app) dyPreviewOrientMenu(c *ui.Context, btn ui.Element) {
	d := &a.dyPreview
	if btn.Clicked() {
		d.menu = !d.menu
	}
	ui.PopoverBase(c.Key("orient-menu"), btn, &d.menu, func(panel ui.Element) {
		panel.Padding(4).Radius(8).Background(ui.RGB(34, 37, 48)).Width(160)
		for _, o := range orientChoices {
			item := ui.ButtonBase(c.Key(o.label)).Height(28).PaddingX(10).Radius(6).Row().AlignItems(ui.Center).Justify(ui.Start).
				FocusRing(false).Label(tl(o.label))
			item.Background(onOff(item.Hovered(), ui.RGBA(255, 255, 255, 0.12), ui.Color{})).Children(func() {
				ui.Text(c, tl(o.label)).FontSize(12.5).TextColor(vid.text)
			})
			if item.Clicked() {
				o.do(&d.orientation)
				d.menu = false
			}
		}
	})
}
