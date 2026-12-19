package app

import (
	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func (a *app) creatorTabs(c *ui.Context, p *page) {
	if p.user.UID == "" || a.c == nil {
		a.authorWorksHeader(c, p)
		return
	}
	ui.Row(c.Key("creator-tabs")).Padding(0, 24, 0, 24).Children(func() {
		ui.Box(c).Padding(0, 0, 10, 0).Children(func() {
			(&settingsUI{c: c}).seg("creator-content", "主页内容", onOff(p.replays, "直播回放", "作品"), []string{"作品", "直播回放"}, func(tab string) {
				if tab == "作品" {
					a.back()
					return
				}
				u := *p.user
				client := a.c
				restart := func() dy.Pager[dy.Video] { return client.LiveReplays(u) }
				a.open(&page{title: p.title, authorID: p.authorID, user: p.user, grid: true, replays: true, next: restart(), restart: restart})
			})
		})
		if !p.replays {
			a.authorWorksHeader(c, p)
		}
	})
}

func replayDate(v dy.Video) string {
	if v.Created.IsZero() {
		return "日期未知"
	}
	return v.Created.Format("2006-01-02")
}

func (a *app) replayList(c *ui.Context, p *page) {
	a.registerBackToTopList(&p.gridList)
	p.gridList.KeepOffset = true
	ui.List(c.Key("creator-replays"), &p.gridList, len(p.list)+1, func(i int) {
		if i >= len(p.list)-2 && p.msg == "" {
			a.more(p)
		}
		if i == len(p.list) {
			ui.Row(c).Padding(20).Justify(ui.Center).Gap(10).AlignItems(ui.Center).Children(func() {
				text := "载入中…"
				switch {
				case p.msg != "":
					text = p.msg
					if ui.Button(c.Key("retry-replays"), tl("重试")).Clicked() {
						p.msg = ""
						a.more(p)
					}
				case p.done && i == 0:
					text = "暂无可播放的直播回放"
				case p.done:
					text = "没有更多了"
				}
				ui.Text(c, tl(text)).FontSize(13).TextColor(pal.muted)
			})
			return
		}
		v := p.list[i].v
		ui.Column(c.Key(v.ID)).Padding(0, barGutter, 8, 24).Children(func() {
			if i == 0 || replayDate(p.list[i-1].v) != replayDate(v) {
				ui.Text(c, tl(replayDate(v))).FontSize(15).FontWeight(700).TextColor(pal.strong).Margin(10, 0, 8, 0)
			}
			b := ui.ButtonBase(c.Key("play")).Row().Label(rawStr(v.Desc)).AlignItems(ui.Center).Justify(ui.Start).Gap(14).Padding(8).Radius(12)
			if b.Hovered() {
				b.Background(pal.hover)
			}
			b.Children(func() {
				ui.Box(c).Size(160, 90).Radius(8).Clip().Background(pal.well).Children(func() {
					if bmp := a.img.getSized(v.Cover, coverEdge); bmp != nil {
						ui.Image(c, bmp).Fill().Fit(ui.Cover)
					}
					ui.Box(c).Absolute().Right(5).Bottom(5).Radius(4).Padding(2, 5).Background(ui.RGBA(0, 0, 0, 0.65)).Children(func() {
						ui.Text(c, tl(lengthLabel(v))).FontSize(12).TextColor(white)
					})
				})
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(8).Children(func() {
					ui.Text(c, rawStr(v.Desc)).FontSize(14).FontWeight(600).TextColor(pal.strong).MaxLines(2)
					if !v.Created.IsZero() {
						ui.Text(c, rawStr(v.Created.Format("15:04"))).FontSize(12).TextColor(pal.muted)
					}
				})
			})
			if b.Clicked() {
				a.play(p, i)
			}
		})
	}).Grow(1)
}
