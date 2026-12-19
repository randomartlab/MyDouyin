package app

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/ui"

	"douyin/internal/plugin"
)

type pluginGallery struct {
	card     plugin.CatalogCard
	images   []plugin.GalleryImage
	index    int
	err      string
	cancel   context.CancelFunc
	comments *pluginComments
	detail   *plugin.WorkDetail // as loaded, for a waterfall plugin's note page
}

func (a *app) pluginLoadGallery(p *pluginApp, pg *pluginPage) {
	g := pg.gallery
	inst := p.inst
	if inst == nil {
		g.err = tl("图片没载入")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
	g.cancel = cancel
	g.err = ""
	go func() {
		defer cancel()
		detail, err := inst.Detail(ctx, g.card.ID)
		a.post(func() {
			if !a.pluginAlive(p) || p.top() != pg {
				return
			}
			g.cancel = nil
			if err != nil {
				g.err = err.Error()
				return
			}
			g.card.Title = pluginFirstNonEmpty(detail.Card.Title, g.card.Title)
			g.card.Remarks = pluginFirstNonEmpty(detail.Card.Remarks, g.card.Remarks)
			g.card.Description = pluginFirstNonEmpty(detail.Description, detail.Card.Description, g.card.Description)
			g.images = detail.Images
			g.detail = &detail
			if len(g.images) == 0 {
				g.err = tl("这个图文已经没有图片了")
			}
		})
	}()
}

func (a *app) pluginGalleryView(c *ui.Context, p *pluginApp, pg *pluginPage) {
	g := pg.gallery
	winW, winH := a.roomSize(c)
	inset := pluginPageInset(winW)
	width := winW - a.pageLeft() - 2*inset
	narrow := width < 710
	prefix := "pl-" + p.id + "-gallery"
	if pluginIsWaterfall(p) {
		var cm *pluginComments
		if _, ok := p.commentsCapable(); ok {
			if g.comments == nil {
				g.comments = newPluginComments(g.card.ID)
			}
			cm = g.comments
		}
		a.pluginNoteLayout(c, p, prefix+"-note", g.card, g.detail, cm, false, func() {
			switch {
			case g.err != "":
				a.pluginErrorBanner(c, prefix, g.err, func() { a.pluginLoadGallery(p, pg) })
			case len(g.images) == 0:
				ui.Text(c, tl("载入中…")).TextColor(pal.muted)
			default:
				g.picture(c, p, prefix)
			}
		})
		return
	}
	body := ui.Row(c.Key(prefix)).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Gap(18).AlignItems(ui.Stretch)
	if narrow {
		body.Column().Gap(12)
	}
	body.Children(func() {
		frame := ui.Box(c.Key(prefix + "-image")).Radius(12).Clip().Center().Background(pal.well).MinWidth(0).MinHeight(0)
		if narrow {
			frame.Height(max(100, (winH-topBarHeight-34)*0.64))
		} else {
			frame.Grow(1)
		}
		frame.Children(func() {
			if g.err != "" {
				a.pluginErrorBanner(c, prefix, g.err, func() { a.pluginLoadGallery(p, pg) })
				return
			}
			if len(g.images) == 0 {
				ui.Text(c, tl("载入中…")).TextColor(pal.muted)
				return
			}
			g.picture(c, p, prefix)
		})
		info := ui.Scroll(c.Key(prefix+"-text")).MinWidth(0).MinHeight(0).Gap(12).Padding(8, barGutter, 12, 0)
		if narrow {
			info.Grow(1)
		} else {
			info.Width(min(380, width*0.34))
		}
		info.Children(func() {
			rawText(c, g.card.Title).FontSize(19).FontWeight(700).TextColor(pal.strong)
			if g.card.Remarks != "" {
				rawText(c, g.card.Remarks).FontSize(13).TextColor(pal.muted)
			}
			if g.card.Description != "" && g.card.Description != g.card.Title {
				rawText(c, g.card.Description).FontSize(15).LineHeight(1.5).TextColor(pal.text)
			}
			if _, ok := p.commentsCapable(); ok && g.err == "" {
				if g.comments == nil {
					g.comments = newPluginComments(g.card.ID)
				}
				ui.Box(c).Height(1).Background(pal.hairline).Margin(4, 0, 0, 0)
				a.pluginCommentsSection(c, p, g.comments, "评论")
			}
		})
	})
}

func (g *pluginGallery) picture(c *ui.Context, p *pluginApp, prefix string) {
	n := len(g.images)
	if !p.inputFocused(c) && !p.authOpen {
		if c.Shortcut(0, ui.KeyLeft) && g.index > 0 {
			g.index--
		}
		if c.Shortcut(0, ui.KeyRight) && g.index < n-1 {
			g.index++
		}
	}
	url := g.images[g.index].URL
	// The grid may already have a smaller copy under the bare URL.
	key := "@gallery:" + url
	bmp := p.img.getKeyed(key, url, commentFullEdge)
	// The pictures a step away load ahead, the next two first: each takes
	// 70–220 ms to fetch and decode (MSI, 2026-12-18), shown as 图片载入中….
	for _, d := range []int{1, 2, -1} {
		if i := g.index + d; i >= 0 && i < n {
			u := g.images[i].URL
			p.img.warm("@gallery:"+u, u, commentFullEdge)
		}
	}
	if bmp != nil {
		ui.Image(c, bmp).Absolute().Top(0).Bottom(0).Left(0).Right(0).Fit(ui.Contain).PassThrough()
	} else if p.img.failedAt(key) {
		ui.Column(c).Center().Gap(10).Children(func() {
			ui.Text(c, tl("图片没载入")).TextColor(pal.muted)
			if ui.Button(c.Key(prefix+"-retry"), tl("重试")).Clicked() {
				delete(p.img.m, key)
			}
		})
	} else {
		ui.Text(c, tl("图片载入中…")).TextColor(pal.muted)
	}
	if n < 2 {
		return
	}
	ui.Box(c).Absolute().Bottom(12).Right(12).Radius(14).Padding(5, 11).Background(ui.RGBA(0, 0, 0, 0.58)).PassThrough().Children(func() {
		rawText(c, fmt.Sprintf("%d / %d", g.index+1, n)).FontSize(12).FontWeight(600).TextColor(white)
	})
	for _, nav := range []struct {
		delta int
		icon  *ui.SVG
		label string
	}{{-1, iconBack, "上一张"}, {1, iconNext, "下一张"}} {
		next := g.index + nav.delta
		if next < 0 || next >= n {
			continue
		}
		side := ui.Box(c).Absolute().Top(0).Bottom(0).Width(44).Center()
		if nav.delta < 0 {
			side.Left(12)
		} else {
			side.Right(12)
		}
		side.Children(func() {
			b := ui.ButtonBase(c.Key(prefix+nav.label)).Size(44, 44).Radius(22).Center().Label(tl(nav.label))
			b.Background(ui.RGBA(0, 0, 0, onOff(b.Hovered(), float32(0.65), 0.42)))
			b.Children(func() { ui.Icon(c, nav.icon).Size(20, 20).TextColor(white) })
			if b.Clicked() {
				g.index = next
			}
		})
	}
}
