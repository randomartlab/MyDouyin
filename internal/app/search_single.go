package app

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func (a *app) searchHeader(c *ui.Context, p *page) {
	ui.Row(c.Key("search-header")).Padding(4, 24, 12, 24).AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Text(c, tl(p.title)).FontSize(16).FontWeight(600).TextColor(pal.strong).SingleLine().Grow(1).Shrink(1).MinWidth(0)
		if !p.isLiveOnly() {
			segmented(c, "search-layout", "搜索结果布局", onOff(a.searchSingle, "单列", "多列"), []string{"多列", "单列"}, func(label string) {
				a.searchSingle = label == "单列"
			})
		}
		if !p.isLiveOnly() {
			a.searchFilterButton(c, p)
		}
		tab := a.searchTabLabel(p)
		if trSelect(c.Key("search-tab"), &tab, []string{"综合", "视频", "直播"}).Width(140).Label(tl("搜索分类")).Changed() {
			a.setSearchTab(p, tab)
		}
	})
	if p.filterOpen && !p.isLiveOnly() {
		a.searchFilterPanel(c, p)
	}
}

// searchFilterButton opens and closes 筛选, in the accent while it filters.
func (a *app) searchFilterButton(c *ui.Context, p *page) {
	on := p.searchFilter != dy.SearchFilter{}
	b := ui.ButtonBase(c.Key("search-filter")).Row().Gap(4).Height(30).PaddingX(8).Radius(6).AlignItems(ui.Center).
		FocusRing(false).AccessSelected(p.filterOpen).Label(tl("筛选"))
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Text(c, tl("筛选")).FontSize(13).FontWeight(onOff(on, 600, 500)).TextColor(onOff(on, pal.accent, pal.text)).SingleLine()
		ui.Icon(c, onOff(p.filterOpen, iconChevronUp, iconChevronDown)).Size(14, 14).TextColor(onOff(on, pal.accent, pal.muted))
	})
	if b.Clicked() {
		p.filterOpen = !p.filterOpen
	}
}

// searchFilterPanel is 筛选's rows under the search header, as Douyin's own
// search page has them: a pick searches again at once (#858). 视频 has no
// 内容形式.
func (a *app) searchFilterPanel(c *ui.Context, p *page) {
	ui.Column(c.Key("search-filter-panel")).Padding(0, 24, 12, 24).Gap(6).Children(func() {
		for i, r := range dy.SearchFilterRows {
			if r.GeneralOnly && a.searchVideos {
				continue
			}
			ui.Row(c.Key(r.Key)).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(r.Label)).FontSize(12).TextColor(pal.faint).Width(64).Shrink(0).SingleLine()
				for j, o := range r.Options {
					if tvFilterChip(c, fmt.Sprint(j), o[0], p.searchFilter[i] == j) && p.searchFilter[i] != j {
						p.searchFilter[i] = j
						a.refresh(p)
					}
				}
			})
		}
	})
}

// Switching layouts changes the virtual rows, not the results or their pager.
func (a *app) searchColumns(p *page, cols int) int {
	if a.searchSingle && !p.isLiveOnly() {
		cols = 1
	}
	first, last := p.gridList.Visible()
	if s := a.searchInline; s != nil && (cols != 1 || p.idx < first || p.idx > last) {
		a.release(s)
	}
	if p.searchCols != 0 && p.searchCols != cols {
		anchor := first * p.searchCols
		p.gridList = ui.ListState{}
		if anchor > 0 && len(p.list) > 0 {
			p.gridList.ScrollTo(min(anchor, len(p.list)-1)/cols, ui.Start)
		}
	}
	p.searchCols = cols
	return cols
}

func (a *app) searchCard(c *ui.Context, p *page, i int, viewport ui.Element) {
	s := p.list[i]
	v := s.v
	ui.Row(c).Padding(8, barGutter, 22, 24).Justify(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).MaxWidth(880).Gap(10).Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				a.avatar(c, pal, v.Avatar, v.Author, 34)
				a.cardByline(c, p, v, 13, 600, pal.text, pal.accent)
			})
			if v.Desc != "" {
				ui.Text(c, rawStr(v.Desc)).FontSize(15).TextColor(pal.strong)
			}
			a.searchPicture(c, p, i, viewport)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconHeart).Size(15, 15).TextColor(pal.muted)
				ui.Text(c, tl(count(v.Likes))).FontSize(13).TextColor(pal.muted)
				if v.Live == nil {
					comments := ui.ButtonBase(c.Key("comments")).Row().Gap(6).PaddingX(8).Height(28).Radius(6).AlignItems(ui.Center).Label(tl("查看评论"))
					if comments.Hovered() {
						comments.Background(pal.hover)
					}
					comments.Children(func() {
						ui.Icon(c, iconComment).Size(15, 15).TextColor(pal.muted)
						ui.Text(c, tl(count(v.Comments))).FontSize(13).TextColor(pal.muted)
					})
					if comments.Clicked() {
						a.play(p, i)
						a.comments(s)
					}
				}
				ui.Box(c).Grow(1)
				if ui.Button(c.Key("stage"), tl("打开播放器")).Clicked() {
					a.play(p, i)
				}
			})
			ui.Box(c).Height(1).Background(pal.hairline)
		})
	})
}

func (a *app) searchPicture(c *ui.Context, p *page, i int, viewport ui.Element) {
	s := p.list[i]
	v := s.v
	active := s == a.searchInline
	ready := active && videoPictureReady(s.vp)
	stage := ui.Box(c.Key("picture")).AspectRatio(16.0 / 9).Radius(12).Clip().Background(vid.bg)
	if ready && nativePlayer(s.vp) {
		stage.Background(ui.Transparent)
	}
	stage.Children(func() {
		if !ready {
			cover := v.Poster
			if cover == "" {
				cover = v.Cover
			}
			if bmp := a.img.getSized(cover, pictureEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain)
			}
		}
		if active && s.vp != nil {
			a.mainVideo.video(c, s.vp, false, viewport, 12).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain)
		}
		label := "在列表中播放"
		switch {
		case v.IsAlbum() || v.Live != nil:
			label = "打开播放器"
		case active && s.err != nil:
			label = "播放失败，点击重试"
		case active && !a.paused:
			label = "暂停列表播放"
		}
		button := ui.ButtonBase(c.Key("inline")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().FocusRing(false).Label(tl(label))
		a.dyCoverMenu(button, p, s, v.Cover)
		button.Children(func() {
			switch {
			case active && s.err != nil:
				ui.Text(c, tl("播放失败，点击重试")).FontSize(14).TextColor(white).Background(vid.bg).Padding(8).Radius(8)
			case active && !ready && !a.paused:
				ui.Text(c, tl("载入中…")).FontSize(14).TextColor(white)
			case !active || a.paused:
				ui.Box(c).Size(56, 56).Radius(28).Center().Background(ui.RGBA(0, 0, 0, 0.5)).Children(func() {
					ui.Icon(c, iconPlay).Size(28, 28).TextColor(white)
				})
			}
		})
		if button.Clicked() {
			switch {
			case v.IsAlbum() || v.Live != nil:
				a.play(p, i)
			case active && s.err == nil:
				a.toggle()
			default:
				if active {
					a.release(s) // retry the failed load
				}
				if a.held == s {
					a.held = nil
				}
				p.idx, a.searchInline, a.paused = i, s, false
				a.fill()
			}
		}
		if active && s.vp != nil {
			a.searchControls(c, s)
		} else if v.Live != nil {
			liveBadge(c)
		} else {
			ui.Text(c, tl(lengthLabel(v))).Absolute().Right(12).Bottom(10).Padding(3, 6).Radius(5).Background(ui.RGBA(0, 0, 0, 0.55)).TextColor(white).FontSize(12)
		}
	})
}

func (a *app) searchControls(c *ui.Context, s *slot) {
	ui.Column(c.Key("inline-controls")).Absolute().Left(0).Right(0).Bottom(0).Padding(18, 0, 4, 0).
		Gradient(ui.Transparent, ui.RGBA(0, 0, 0, 0.75), 180).Children(func() {
		at, of := s.at(), slotDuration(s)
		a.progress(c, s, at, of, false)
		ui.Row(c).PaddingX(8).Gap(6).AlignItems(ui.Center).Children(func() {
			if iconButton(c.Key("play"), onOff(a.paused, iconPlay, iconPause), 15, white, onOff(a.paused, "播放", "暂停")).Clicked() {
				a.toggle()
			}
			ui.Text(c, tl(playerTime(clock(at), clock(of)))).FontSize(12).FontFeatures("tnum").TextColor(white).Grow(1)
			a.speakerButton(c)
		})
		if !a.paused {
			c.After(time.Second)
		}
	})
}
