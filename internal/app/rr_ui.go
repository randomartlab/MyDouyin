package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/rr"
)

const (
	rrPosterMinW   = 168
	rrPosterGap    = 18
	rrWideCardMinW = 480
)

func rrPageInset(winW float32) float32 {
	return biliPageInset(winW)
}

func (a *app) rrPosterCols(winW, inset float32) int {
	inner := max(360, winW-a.pageLeft()-inset*2-barGutter)
	return max(3, min(7, int((inner+rrPosterGap)/(rrPosterMinW+rrPosterGap))))
}

func (a *app) rrWideCols(winW, inset float32) int {
	if winW-a.pageLeft()-inset*2-barGutter >= 2*rrWideCardMinW+rrPosterGap {
		return 2
	}
	return 1
}

// rrView renders MyRenren with the app's floating glass left Dock, clean top
// bar, responsive 2:3 movie/drama poster shelves and grids, leaderboards, and
// native watch page.
func (a *app) rrView(c *ui.Context) {
	r := a.ensureRR()
	a.rrEnsureActiveLoaded()

	_, winH := a.roomSize(c)
	root := ui.Box(c.Key("rr-root")).Fill()
	if rp := r.player; rp != nil && a.rrPlaying() {
		a.coverMenu(root, r.img, rp.drama.CoverURL, "人人视频", rp.drama.Title, rp.drama.ID)
	}
	root.Children(func() {
		a.mainVideo.background(c, pal.bg)
		if a.theater && a.rrPlaying() {
			ui.Row(c.Key("rr-theater-row")).Fill().AlignItems(ui.Stretch).Children(func() {
				a.rrPlayerView(c, r, r.top())
			})
			a.rrDock(c, r, winH) // at the left edge (#890)
			return
		}
		a.rrDock(c, r, winH)
		a.topRight(c)
		ui.Column(c.Key("rr-shell")).Fill().Children(func() {
			a.rrTopBar(c, r)
			ui.Column(c.Key("rr-main-body")).Grow(1).MinHeight(0).PaddingStart(a.pageLeft()).Children(func() {
				if top := r.top(); top != nil {
					switch top.kind {
					case rrPageSearch:
						a.rrSearchView(c, r, top)
					case rrPagePlayer:
						a.rrPlayerView(c, r, top)
					}
					return
				}
				switch r.root {
				case rrRootFilter:
					a.rrFilterView(c, r)
				case rrRootRank:
					a.rrRankView(c, r)
				case rrRootMine:
					a.rrMineView(c, r)
				default:
					a.rrHomeView(c, r)
				}
			})
		})
		a.renderDockBackToTop(c)
	})
}

func (a *app) rrDock(c *ui.Context, r *rrApp, winH float32) {
	type rrDockItem struct {
		key   string
		icon  *ui.SVG
		label string
		root  rrRootKind
	}
	items := []rrDockItem{
		{key: "home", icon: iconCompass, label: "首页", root: rrRootHome},
		{key: "filter", icon: iconGrid, label: "分类", root: rrRootFilter},
		{key: "rank", icon: iconTrend, label: "榜单", root: rrRootRank},
		{key: "mine", icon: iconUser, label: "我的", root: rrRootMine},
	}

	dock, look := a.dockFrame(c, "rr-dock", winH, len(items)+1, 1) // 历史 and its divider
	dock.Children(func() {
		if dockRow(c, "rr-dock:hist", iconHistory, "历史", a.hubUI.open, pal.accent, look, "") {
			a.openHubHistory()
		}
		ui.Box(c.Key("rr-div-hist")).Height(1).Margin(2, 10).Background(pal.hairline)
		for _, it := range items {
			on := len(r.stack) == 0 && r.root == it.root
			if dockRow(c, "rr-dock:"+it.key, it.icon, it.label, on, pal.accent, look, "") {
				a.rrSelectRoot(it.root)
			}
		}
	})
}

func (a *app) rrTopBar(c *ui.Context, r *rrApp) {
	ui.Row(c.Key("rr-topbar")).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(4).AlignItems(ui.Center).DragWindow().Children(func() {
		a.topLeft(c, "rr-top-left", func() {
			if top := r.top(); top != nil {
				if iconButton(c.Key("rr-back"), iconBack, 18, pal.muted, "返回").Clicked() {
					a.rrPop()
				}
				if top.kind != rrPagePlayer && top.title != "" {
					ui.Text(c, tl(top.title)).FontSize(15).FontWeight(600).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(240)
				}
			} else {
				a.brandSwitcher(c)
			}
		})

		left, fieldW := a.searchField(c)
		focused := c.Focused(r.searchBox)
		field := ui.Row(c.Key("rr-search-field")).Absolute().Top(10).Left(left).Width(fieldW).Height(36).
			Radius(10).Padding(0, 4, 0, 14).Gap(6).AlignItems(ui.Center).
			Background(onOff(focused, pal.searchFocus, pal.searchTint)).
			Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).
			Shadow(0, 6, 18, -8, pal.searchShadow)
		r.searchFieldEl = field
		field.Children(func() {
			in := ui.TextInputBase(c.Key("rr-search"), &a.query).Bind(&r.searchBox).Grow(1).MinWidth(0).
				Placeholder(tl("搜索美剧、韩剧、日剧、电影、动漫…")).FontSize(13.5).Label(tl("搜索人人视频"))
			if in.Submitted() {
				a.rrSearch(a.query)
			} else if in.Changed() {
				a.rrSuggest()
			}
			if a.query != "" {
				if iconButton(c.Key("rr-search-clear"), iconClose, 12, pal.muted, "清空搜索").Clicked() {
					a.query = ""
					r.suggests, r.sugFor = nil, ""
					a.cancelSuggestions()
				}
			}
			ui.Box(c).Width(1).Height(16).Background(pal.hairline)
			goBtn := ui.ButtonBase(c.Key("rr-go")).Height(30).PaddingX(12).Gap(5).Radius(7).
				AlignItems(ui.Center).FocusRing(false).Label(tl("搜索按钮"))
			if goBtn.Hovered() {
				goBtn.Background(pal.hover)
			}
			goBtn.Children(func() {
				ui.Icon(c, iconSearch).Size(14, 14).TextColor(onOff(goBtn.Hovered(), pal.accent, pal.text))
				if fieldW >= searchIconW {
					ui.Text(c, tl("搜索")).FontSize(13).FontWeight(600).TextColor(onOff(goBtn.Hovered(), pal.accent, pal.text)).SingleLine()
				}
			})
			if goBtn.Clicked() {
				a.rrSearch(a.query)
			}
		})
	})
}

func (a *app) rrSearchList(c *ui.Context) {
	r := a.rr
	if r == nil {
		return
	}
	q := strings.TrimSpace(a.query)
	left, width := a.searchField(c)
	top := float32(topBarHeight - 4)
	if r.searchFieldEl.Valid() {
		if b := r.searchFieldEl.Bounds(); b.W > 100 {
			left, width, top = b.X, b.W, b.Y+b.H+4
		}
	}

	if q != "" {
		var words []string
		if q == r.sugFor {
			words = r.suggests[:min(10, len(r.suggests))]
		}
		if len(words) == 0 && a.hub == nil {
			return
		}
		ui.Column(c.Key("rr-sug-list")).Absolute().Top(top).Left(left).Width(width).Padding(8, 6).Radius(10).
			Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 30, -6, pal.cardShadow).ZIndex(60).Children(func() {
			for _, w := range words {
				row := ui.Row(c.Key("rrsug:" + w)).Height(34).PaddingX(10).Gap(10).Radius(6).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl(w))
				row.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						a.query = w
						a.rrSearch(w)
						return true
					}
					return false
				})
				if row.Hovered() {
					row.Background(pal.hover)
				}
				row.Children(func() {
					ui.Icon(c, iconSearch).Size(13, 13).TextColor(pal.faint)
					ui.Text(c, tl(w)).FontSize(13.5).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				})
			}
			a.hubEverywhereRow(c, q)
		})
		return
	}

	history := a.searchHistory(hub.Renren)
	hasRecent := len(history.Searches(1)) > 0
	if len(r.hotSearch) == 0 && !hasRecent {
		return
	}
	ui.Column(c.Key("rr-hot-list")).Absolute().Top(top).Left(left).Width(width).Padding(10, 8).Gap(4).Radius(10).
		Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 30, -6, pal.cardShadow).ZIndex(60).Children(func() {
		a.hubRecentRows(c, history, func(w string) {
			a.query = w
			a.rrSearch(w)
		})
		if len(r.hotSearch) > 0 {
			ui.Text(c, tl("人人视频热搜")).FontSize(12).FontWeight(600).TextColor(pal.faint).Margin(0, 8, 4, 8)
		}
		for i, it := range r.hotSearch[:min(10, len(r.hotSearch))] {
			row := ui.Row(c.Key(fmt.Sprintf("rrhot:%d:%s:%s", i, it.DramaID, it.Title))).Height(34).PaddingX(8).Gap(8).Radius(6).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl(it.Title))
			if row.Hovered() {
				row.Background(pal.hover)
			}
			row.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					if it.DramaID != "" {
						a.rrOpenDrama(rr.Drama{
							ID:         it.DramaID,
							Title:      it.Title,
							CoverURL:   it.CoverURL,
							Score:      it.Score,
							CornerMark: it.CornerMark,
							Year:       it.Year,
							Tags:       it.Tags,
						})
					} else {
						a.query = it.Title
						a.rrSearch(it.Title)
					}
					return true
				}
				return false
			})
			row.Children(func() {
				numCol := pal.faint
				switch i {
				case 0:
					numCol = pal.accent
				case 1:
					numCol = ui.Hex("#ff9f43")
				case 2:
					numCol = ui.Hex("#f5b82e")
				}
				ui.Text(c, tl(fmt.Sprint(i+1))).FontSize(12.5).FontWeight(700).TextColor(numCol).Width(18)
				ui.Text(c, tl(it.Title)).FontSize(13).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				if it.CornerMark != "" {
					ui.Row(c).Height(18).PaddingX(5).Radius(4).AlignItems(ui.Center).Background(pal.accent.Alpha(0.14)).Children(func() {
						ui.Text(c, tl(it.CornerMark)).FontSize(10).FontWeight(600).TextColor(pal.accent).SingleLine()
					})
				}
				if rrHasScore(it.Score) {
					ui.Text(c, tl(it.Score)).FontSize(11.5).FontWeight(700).TextColor(ui.Hex("#ffd166")).SingleLine()
				}
				if it.Heat != "" {
					ui.Text(c, tl(it.Heat)).FontSize(11).TextColor(pal.faint).SingleLine()
				}
			})
		}
	})
}

func (a *app) rrPill(c *ui.Context, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(28).PaddingX(12).Radius(14).Center().FocusRing(false).Label(tl(label))
	bg, tc := pal.pillBg, pal.muted
	switch {
	case active:
		bg, tc = pal.accent.Alpha(0.14), pal.accent
		btn.Border(1, pal.accent.Alpha(0.4))
	case btn.Hovered():
		bg, tc = pal.pillHoverBg, pal.text
		btn.Border(1, pal.pillBorder)
	default:
		btn.Border(1, pal.pillBorder)
	}
	btn.Background(bg).Children(func() {
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
	})
	return btn.Clicked()
}

func (a *app) rrUnderlineTab(c *ui.Context, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Column().Height(38).PaddingX(4).Justify(ui.Center).AlignItems(ui.Center).
		Gap(5).FocusRing(false).Label(tl(label))
	tc := pal.muted
	if active {
		tc = pal.accent
	} else if btn.Hovered() {
		tc = pal.text
	}
	btn.Children(func() {
		ui.Text(c, tl(label)).FontSize(14.5).FontWeight(onOff(active, 700, 500)).TextColor(tc).SingleLine()
		bar := ui.Box(c).Width(20).Height(2.5).Radius(2)
		if active {
			bar.Background(pal.accent)
		}
	})
	return btn.Clicked()
}

func (a *app) rrRefreshBtn(c *ui.Context, key string, loading bool, onClick func()) {
	rb := ui.ButtonBase(c.Key(key)).Height(30).PaddingX(12).Gap(5).Radius(8).
		AlignItems(ui.Center).FocusRing(false).Label(tl("刷新"))
	rb.Background(onOff(rb.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
	rb.Children(func() {
		spinningRefresh(c, rb, iconRefresh, 13).TextColor(onOff(rb.Hovered(), pal.accent, pal.text))
		ui.Text(c, tl(onOff(loading, "刷新中", "刷新"))).FontSize(12.5).FontWeight(500).
			TextColor(onOff(rb.Hovered(), pal.accent, pal.text)).SingleLine()
	})
	if rb.Clicked() && onClick != nil {
		onClick()
	}
}

func (a *app) rrErrorBanner(c *ui.Context, key, msg string, onRetry func()) {
	if msg == "" {
		return
	}
	ui.Row(c.Key("rr-err:"+key)).Padding(14, 16).Gap(12).Radius(12).AlignItems(ui.Center).
		Background(pal.raised).Border(1, pal.accent.Alpha(0.32)).Children(func() {
		ui.Text(c, tl(msg)).FontSize(13).TextColor(pal.text).MaxLines(3).Grow(1).Shrink(1).MinWidth(0)
		if ui.Button(c.Key("rr-retry:"+key), tl("重试")).Clicked() && onRetry != nil {
			onRetry()
		}
	})
}

func (a *app) rrNeedLoginCard(c *ui.Context, title, desc string) {
	ui.Column(c.Key("rr-need-login")).Grow(1).Center().Padding(32).Children(func() {
		ui.Column(c).Width(420).Padding(26, 28).Gap(12).Radius(16).AlignItems(ui.Center).
			Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
			if bmp := a.brandLogo(); bmp != nil {
				ui.Image(c, bmp).Size(40, 40).Radius(10)
			}
			ui.Text(c, tl(title)).FontSize(16.5).FontWeight(700).TextColor(pal.strong)
			ui.Text(c, tl(desc)).FontSize(13).TextColor(pal.muted).TextAlign(ui.Center)
			ui.Row(c).Gap(10).Margin(8, 0, 0, 0).Children(func() {
				btn := ui.ButtonBase(c.Key("rr-need-login-btn")).Height(36).PaddingX(22).Radius(18).
					Center().FocusRing(false).Label(tl("登录人人视频"))
				btn.Background(onOff(btn.Hovered(), pal.accent.Alpha(0.88), pal.accent)).Children(func() {
					ui.Text(c, tl("登录人人视频")).FontSize(13.5).FontWeight(600).TextColor(white)
				})
				if btn.Clicked() {
					a.rrOpenLogin()
				}
			})
		})
	})
}

func (a *app) rrAvatar(c *ui.Context, r *rrApp, url, name string, size float32) {
	ui.Box(c).Size(size, size).Radius(size / 2).Clip().Background(pal.press).Center().Shrink(0).Children(func() {
		if r != nil && r.img != nil && url != "" {
			if bmp := r.img.getSized(url, avatarEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
				return
			}
		}
		ch := "人"
		if runes := []rune(strings.TrimSpace(name)); len(runes) > 0 {
			ch = strings.ToUpper(string(runes[0]))
		}
		ui.Text(c, tl(ch)).FontSize(size * 0.42).FontWeight(600).TextColor(pal.muted)
	})
}

// --- Home view: channel tabs + hero banner strip + curated shelves ---

func (a *app) rrHomeView(c *ui.Context, r *rrApp) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())

	// Channel navigation bar
	ui.Column(c.Key("rr-home-head-wrap")).FillWidth().Children(func() {
		ui.Row(c.Key("rr-home-ch-bar")).Height(44).Padding(0, inset+barGutter, 0, inset).Gap(12).AlignItems(ui.Center).Children(func() {
			if len(r.channels) > 0 {
				ui.ScrollHorizontal(c.Key("rr-home-channels")).Grow(1).Height(42).Gap(22).AlignItems(ui.Center).Children(func() {
					for i, ch := range r.channels {
						lbl := rrFirstNonEmpty(ch.Name, ch.Position, fmt.Sprintf("频道 %d", i+1))
						if a.rrUnderlineTab(c, fmt.Sprintf("rrch:%d:%s", i, ch.ID), lbl, r.chanIdx == i) {
							a.rrSelectChannel(i)
						}
					}
				})
			} else {
				ui.Text(c, tl("精选发现")).FontSize(16).FontWeight(700).TextColor(pal.strong).Grow(1)
			}
			loading := r.chanLoading
			if ch, ok := r.activeChannel(); ok {
				f := r.homeFeed(rrChannelFeedKey(ch))
				loading = loading || (f.loading && len(f.sections) == 0 && len(f.banners) == 0)
			}
			a.rrRefreshBtn(c, "rr-home-refresh", loading, func() {
				if len(r.channels) == 0 {
					a.rrLoadChannels()
				} else if ch, ok := r.activeChannel(); ok {
					a.rrLoadHome(ch, true)
				}
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
	})

	if r.chanErr != "" && len(r.channels) == 0 {
		ui.Column(c.Key("rr-chan-err-wrap")).Grow(1).Padding(24, inset+barGutter, 24, inset).Children(func() {
			a.rrErrorBanner(c, "channels", r.chanErr, a.rrLoadChannels)
		})
		return
	}
	if r.chanLoading && len(r.channels) == 0 {
		ui.Column(c.Key("rr-chan-loading")).Grow(1).Center().Children(func() {
			ui.Text(c, tl("载入频道中…")).FontSize(13).TextColor(pal.faint)
		})
		return
	}
	ch, ok := r.activeChannel()
	if !ok {
		ui.Column(c.Key("rr-chan-empty")).Grow(1).Center().Gap(10).Children(func() {
			ui.Text(c, tl("暂无频道数据")).FontSize(13.5).TextColor(pal.muted)
			if ui.Button(c.Key("rr-chan-reload"), tl("重新加载")).Clicked() {
				a.rrLoadChannels()
			}
		})
		return
	}

	feedKey := rrChannelFeedKey(ch)
	feed := r.homeFeed(feedKey)
	shelves := feed.shelves()
	cols := a.rrPosterCols(winW, inset)

	type shelfRow struct{ section, start int } // start < 0 is the heading
	rows := make([]shelfRow, 0, len(shelves)*2)
	for si, sec := range shelves {
		if len(sec.Items) == 0 {
			continue
		}
		if sec.Name != "" {
			rows = append(rows, shelfRow{si, -1})
		}
		for start := 0; start < len(sec.Items); start += cols {
			rows = append(rows, shelfRow{si, start})
		}
	}
	head := onOff(len(feed.banners) > 0, 1, 0)
	end := head + len(rows)
	feed.list.KeepOffset = true
	feed.list.Key = func(row int) any {
		switch {
		case row < head:
			return "banners"
		case row == end:
			return "foot"
		default:
			return rows[row-head]
		}
	}
	feed.list.NearEnd = 2
	feed.list.EndReached = func(last int) {
		if end > 0 && feed.hasMore && !feed.loading && feed.err == "" {
			a.rrLoadHome(ch, false)
		}
	}
	a.registerBackToTopList(&feed.list)
	ui.List(c.Key("rr-home-scroll:"+feedKey), &feed.list, end+1, func(row int) {
		if row < head {
			ui.Column(c).Padding(14, inset+barGutter, 14, inset).Children(func() {
				a.rrBannerStrip(c, r, feedKey, feed.banners)
			})
			return
		}
		if row < end {
			line := rows[row-head]
			sec := shelves[line.section]
			if line.start < 0 {
				ui.Row(c).Padding(12, inset+barGutter, 14, inset).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Width(3.5).Height(16).Radius(2).Background(pal.accent)
					ui.Text(c, tl(sec.Name)).FontSize(16.5).FontWeight(700).TextColor(pal.strong).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				})
				return
			}
			ui.Row(c).Padding(0, inset+barGutter, 14, inset).Gap(rrPosterGap).AlignItems(ui.Start).Children(func() {
				for j := range cols {
					idx := line.start + j
					if idx < len(sec.Items) {
						d := sec.Items[idx]
						a.rrDramaCard(c.Key(idx), r, d, nil).Grow(1).Basis(0).MinWidth(0)
					} else {
						ui.Box(c).Grow(1).Basis(0).MinWidth(0)
					}
				}
			})
			return
		}
		// Feed footer: error / loading / load more / empty
		foot := ui.Column(c.Key("rr-home-foot:"+feedKey)).FillWidth().Padding(8, 0, 16, 0).AlignItems(ui.Center).Gap(10).Children(func() {
			if feed.err != "" {
				a.rrErrorBanner(c, "home:"+feedKey, feed.err, func() {
					a.rrLoadHome(ch, len(shelves) == 0 && len(feed.banners) == 0)
				})
				return
			}
			switch {
			case feed.loading:
				ui.Text(c, tl("载入推荐内容中…")).FontSize(12.5).TextColor(pal.faint)
			case feed.loaded && len(shelves) == 0 && len(feed.banners) == 0:
				ui.Text(c, tl("该频道暂无推荐内容")).FontSize(13).TextColor(pal.faint)
			case feed.hasMore && len(shelves) > 0:
				if ui.Button(c.Key("rr-home-more:"+feedKey), tl("加载更多")).Clicked() {
					a.rrLoadHome(ch, false)
				}
			case feed.loaded && !feed.hasMore:
				ui.Text(c, tl("已展示全部推荐内容")).FontSize(12.5).TextColor(pal.faint)
			}
		})
		feed.auto.load(c, foot, len(rows), len(shelves) > 0 && feed.hasMore && !feed.loading && feed.err == "", func() { a.rrLoadHome(ch, false) })
	}).Grow(1)
}

func (a *app) rrBannerStrip(c *ui.Context, r *rrApp, feedKey string, banners []rr.Banner) {
	ui.ScrollHorizontal(c.Key("rr-banners:"+feedKey)).FillWidth().Height(196+barGutter).
		Padding(2, 0, barGutter, 0).Gap(16).AlignItems(ui.Start).Children(func() {
		for i, bn := range banners {
			card := ui.ButtonBase(c.Key(fmt.Sprintf("rr-bn:%d:%s:%s", i, bn.ID, bn.DramaID))).
				Width(348).Height(192).Radius(12).Clip().FocusRing(false).Label(tl(rrFirstNonEmpty(bn.Title, "精选推荐")))
			a.coverMenu(card, r.img, bn.CoverURL, "人人视频", bn.Title, bn.DramaID)
			hovered := card.Hovered()
			card.Background(pal.well).
				Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder)).
				AnimatePose(ui.Pose{Y: onOff(hovered, float32(-2), 0)}, ui.Snappy)
			if hovered {
				card.Shadow(0, 12, 26, -10, pal.cardShadow)
			}
			card.Children(func() {
				if r.img != nil && bn.CoverURL != "" {
					if bmp := r.img.getSized(bn.CoverURL, coverEdge); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
					}
				}
				if hovered {
					ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGBA(255, 255, 255, 0.05))
				}
				// Bottom cinema caption bar
				ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(34, 14, 12, 14).Gap(10).AlignItems(ui.End).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.84), 180).Children(func() {
					ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						if bn.Title != "" {
							ui.Text(c, tl(bn.Title)).FontSize(15).FontWeight(700).TextColor(white).SingleLine()
						}
						if bn.Subtitle != "" {
							ui.Text(c, tl(bn.Subtitle)).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.78)).SingleLine()
						}
					})
					ui.Box(c).Size(30, 30).Radius(15).Center().Shrink(0).
						Background(onOff(hovered, pal.accent, ui.RGBA(255, 255, 255, 0.2))).Children(func() {
						ui.Icon(c, iconPlay).Size(12, 12).TextColor(white)
					})
				})
			})
			if card.Clicked() {
				if bn.DramaID != "" {
					a.rrOpenDrama(rr.Drama{
						ID:       bn.DramaID,
						Title:    bn.Title,
						Subtitle: bn.Subtitle,
						CoverURL: bn.CoverURL,
					})
				} else if bn.Title != "" {
					a.rrSearch(bn.Title)
				}
			}
		}
	})
}

// --- Category filter view (分类) ---

func (a *app) rrFilterView(c *ui.Context, r *rrApp) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())

	if r.filterErr != "" && len(r.filterRows) == 0 {
		ui.Column(c.Key("rr-filter-panel-err")).Padding(16, inset+barGutter, 12, inset).Children(func() {
			a.rrErrorBanner(c, "filter-panel", r.filterErr, a.rrLoadFilterPanel)
		})
	} else if len(r.filterRows) > 0 {
		ui.Column(c.Key("rr-filter-panel")).Padding(10, inset+barGutter, 8, inset).Gap(6).Children(func() {
			for ri, row := range r.filterRows {
				if len(row.Options) == 0 {
					continue
				}
				selectedVal := r.filterSel[row.Type]
				ui.Row(c.Key(fmt.Sprintf("rr-frow:%d:%s", ri, row.Type))).Gap(10).AlignItems(ui.Center).Children(func() {
					if row.Name != "" {
						ui.Text(c, tl(row.Name)).FontSize(12.5).FontWeight(600).TextColor(pal.faint).Width(48).SingleLine()
					}
					ui.ScrollHorizontal(c.Key(fmt.Sprintf("rr-fopts:%d:%s", ri, row.Type))).Grow(1).Height(30+barGutter).
						Padding(0, 0, barGutter, 0).Gap(6).AlignItems(ui.Center).Children(func() {
						for oi, opt := range row.Options {
							on := opt.Value == selectedVal
							if a.rrPill(c, fmt.Sprintf("rr-fopt:%s:%d:%s", row.Type, oi, opt.Value), opt.Name, on) {
								a.rrSelectFilterOption(row.Type, opt.Value)
							}
						}
					})
					if ri == 0 {
						if r.rrHasCustomFilter() {
							resetBtn := ui.ButtonBase(c.Key("rr-filter-reset")).Height(28).PaddingX(10).Radius(8).
								Center().FocusRing(false).Label(tl("重置筛选"))
							resetBtn.Background(onOff(resetBtn.Hovered(), pal.hover, ui.Transparent)).Border(1, pal.hairline)
							resetBtn.Children(func() {
								ui.Text(c, tl("重置")).FontSize(12).FontWeight(500).TextColor(pal.muted).SingleLine()
							})
							if resetBtn.Clicked() {
								a.rrResetFilters()
							}
						}
						a.rrRefreshBtn(c, "rr-filter-refresh", r.filterList != nil && r.filterList.loading && len(r.filterList.items) == 0, func() {
							a.rrLoadFilterResults(true)
						})
					}
				})
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
	} else if r.filterLoading {
		ui.Column(c.Key("rr-filter-loading")).Grow(1).Center().Children(func() {
			ui.Text(c, tl("载入筛选项中…")).FontSize(13).TextColor(pal.faint)
		})
		return
	}

	l := r.filterList
	a.rrDramaGrid(c, r, "filter", l, "当前筛选条件下暂无剧集", func() {
		a.rrLoadFilterResults(false)
	}, func() {
		a.rrLoadFilterResults(l == nil || len(l.items) == 0)
	}, nil)
}

// --- Two-level leaderboard view (榜单) ---

func (a *app) rrRankView(c *ui.Context, r *rrApp) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())

	if r.rankErr != "" && len(r.rankContainers) == 0 {
		ui.Column(c.Key("rr-rank-err-wrap")).Grow(1).Padding(24, inset+barGutter, 24, inset).Children(func() {
			a.rrErrorBanner(c, "rank-home", r.rankErr, a.rrLoadRankHome)
		})
		return
	}
	if r.rankLoading && len(r.rankContainers) == 0 {
		ui.Column(c.Key("rr-rank-loading")).Grow(1).Center().Children(func() {
			ui.Text(c, tl("载入榜单中…")).FontSize(13).TextColor(pal.faint)
		})
		return
	}

	rc, hasContainer := r.activeRankContainer()
	bd, hasBoard := r.activeRankBoard()

	ui.Column(c.Key("rr-rank-head")).FillWidth().Children(func() {
		if len(r.rankContainers) > 0 {
			ui.Row(c.Key("rr-rank-containers")).Height(44).Padding(0, inset+barGutter, 0, inset).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.ScrollHorizontal(c.Key("rr-rank-c-scroll")).Grow(1).Height(42).Gap(22).AlignItems(ui.Center).Children(func() {
					for i, item := range r.rankContainers {
						if a.rrUnderlineTab(c, fmt.Sprintf("rr-rc:%d:%d", i, item.ID), item.Name, r.rankContainerIdx == i) {
							a.rrSelectRankContainer(i)
						}
					}
				})
				loading := false
				if hasBoard {
					l := r.rankList(bd.ID)
					loading = l.loading && len(l.items) == 0
				}
				a.rrRefreshBtn(c, "rr-rank-refresh", loading, func() {
					if hasBoard {
						a.rrLoadRankList(bd.ID, true)
					} else {
						a.rrLoadRankHome()
					}
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
		}

		if hasContainer && len(rc.Boards) > 0 {
			ui.Row(c.Key("rr-rank-boards-bar")).Padding(8, inset+barGutter, 4, inset).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.ScrollHorizontal(c.Key("rr-rank-boards")).Grow(1).Height(32+barGutter).Padding(0, 0, barGutter, 0).Gap(8).AlignItems(ui.Center).Children(func() {
					for i, b := range rc.Boards {
						if a.rrPill(c, fmt.Sprintf("rr-rb:%d:%d", i, b.ID), b.Name, r.rankBoardIdx == i) {
							a.rrSelectRankBoard(i)
						}
					}
				})
				if hasBoard && bd.Rules != "" {
					ui.Text(c, tl(bd.Rules)).FontSize(11.5).TextColor(pal.faint).SingleLine().MaxWidth(260)
				}
			})
		}
	})

	if !hasBoard {
		ui.Column(c.Key("rr-rank-empty")).Grow(1).Center().Children(func() {
			ui.Text(c, tl("暂无排行榜数据")).FontSize(13).TextColor(pal.faint)
		})
		return
	}

	l := r.rankList(bd.ID)
	nItems := len(l.items)
	cols := a.rrWideCols(winW, inset)
	nRows := (nItems + cols - 1) / cols
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nRows {
			return "rr-rank-foot"
		}
		return fmt.Sprintf("%d:%d:%s", bd.ID, cols, l.items[row*cols].ID)
	}
	a.registerBackToTopList(&l.list)
	ui.List(c.Key(fmt.Sprintf("rr-rank-list:%d", bd.ID)), &l.list, nRows+1, func(row int) {
		if row >= nRows-2 && l.hasMore && !l.loading && l.err == "" {
			a.rrLoadRankList(bd.ID, false)
		}
		if row == nRows {
			ui.Column(c.Key("rr-rank-foot")).Padding(16, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if l.err != "" {
					a.rrErrorBanner(c, fmt.Sprintf("rank:%d", bd.ID), l.err, func() {
						a.rrLoadRankList(bd.ID, nItems == 0)
					})
					return
				}
				txt := ""
				switch {
				case l.loading:
					txt = "载入榜单中…"
				case l.loaded && nItems == 0:
					txt = "该榜单暂无上榜剧集"
				case l.loaded && !l.hasMore:
					txt = fmt.Sprintf("已展示全部 %d 部上榜作品", nItems)
				}
				if txt != "" {
					ui.Text(c, tl(txt)).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		ui.Row(c).Padding(0, inset+barGutter, 16, inset).Gap(rrPosterGap).AlignItems(ui.Stretch).Children(func() {
			for j := range cols {
				if idx := row*cols + j; idx < nItems {
					a.rrRankCard(c, r, idx, l.items[idx])
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(6, 0, 0, 0)
}

func rrRankMedalColor(idx int) ui.Color {
	switch idx {
	case 0:
		return pal.accent
	case 1:
		return ui.Hex("#ff9f43")
	case 2:
		return ui.Hex("#f5b82e")
	default:
		return ui.RGBA(0, 0, 0, 0.66)
	}
}

func (a *app) rrRankCard(c *ui.Context, r *rrApp, idx int, d rr.Drama) {
	btn := ui.ButtonBase(c.Key(fmt.Sprintf("rr-rank-card:%d:%s", idx, d.ID))).Row().
		Grow(1).Basis(0).MinWidth(0).Padding(12).Gap(14).Radius(14).
		AlignItems(ui.Stretch).Justify(ui.Start).FocusRing(false).Label(tl(d.Title))
	a.coverMenu(btn, r.img, d.CoverURL, "人人视频", d.Title, d.ID)
	hovered := btn.Hovered()
	btn.Background(onOff(hovered, pal.hover, pal.raised)).
		Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder))
	btn.Children(func() {
		// 2:3 vertical poster with top-left rank medal
		ui.Box(c).Size(84, 126).Shrink(0).Radius(8).Clip().Background(pal.well).Children(func() {
			if r.img != nil && d.CoverURL != "" {
				if bmp := r.img.getSized(d.CoverURL, thumbEdge); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
			}
			ui.Row(c).Absolute().Top(0).Left(0).MinWidth(26).Height(24).PaddingX(7).Radius(8, 0, 8, 0).Center().
				Background(rrRankMedalColor(idx)).Children(func() {
				ui.Text(c, tl(fmt.Sprint(idx+1))).FontSize(13).FontWeight(800).TextColor(white).SingleLine()
			})
			if rrHasScore(d.Score) {
				ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(16, 6, 4, 6).Justify(ui.End).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.78), 180).Children(func() {
					ui.Text(c, tl(d.Score)).FontSize(11).FontWeight(700).TextColor(ui.Hex("#ffd166")).SingleLine()
				})
			}
		})

		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Padding(2, 0).Gap(6).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl(d.Title)).FontSize(15).FontWeight(700).
						TextColor(onOff(hovered, pal.accent, pal.strong)).SingleLine().Shrink(1).MinWidth(0)
					if mark := rrDramaCornerBadge(d); mark != "" {
						ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).Shrink(0).
							Background(pal.accent.Alpha(0.14)).Children(func() {
							ui.Text(c, tl(mark)).FontSize(10).FontWeight(600).TextColor(pal.accent).SingleLine()
						})
					}
				})
				if d.EnName != "" && !strings.EqualFold(d.EnName, d.Title) {
					ui.Text(c, tl(d.EnName)).FontSize(12).TextColor(pal.faint).SingleLine()
				}
				if meta := rrDramaMeta(d); meta != "" {
					ui.Text(c, tl(meta)).FontSize(12).TextColor(pal.muted).SingleLine()
				}
				desc := rrFirstNonEmpty(d.Brief, d.Subtitle)
				if desc == "" && d.Actors != "" {
					desc = "主演：" + d.Actors
				}
				if desc != "" {
					ui.Text(c, tl(strings.Join(strings.Fields(desc), " "))).FontSize(12).TextColor(pal.faint).MaxLines(2)
				}
			})

			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if st := rrDramaStatusBadge(d); st != "" {
					ui.Row(c).Height(20).PaddingX(7).Radius(6).AlignItems(ui.Center).Background(pal.pillBg).Border(1, pal.pillBorder).Children(func() {
						ui.Text(c, tl(st)).FontSize(11).FontWeight(500).TextColor(pal.text).SingleLine()
					})
				}
				if lbl := d.DramaTypeLabel(); lbl != "" && lbl != rrDramaStatusBadge(d) {
					ui.Text(c, tl(lbl)).FontSize(11.5).TextColor(pal.faint).SingleLine()
				}
			})
		})
	})
	if btn.Clicked() {
		a.rrOpenDrama(d)
	}
}

// --- Search results view ---

func (a *app) rrSearchView(c *ui.Context, r *rrApp, p *rrPage) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	ui.Column(c.Key("rr-search-head-wrap")).FillWidth().Children(func() {
		ui.Row(c.Key("rr-search-head")).Height(44).Padding(0, inset+barGutter, 0, inset).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl(fmt.Sprintf("「%s」的搜索结果", p.query))).FontSize(15).FontWeight(700).TextColor(pal.strong).SingleLine()
			if p.search != nil && p.search.loaded {
				ui.Text(c, tl(fmt.Sprintf("已找到 %d 部", len(p.search.items)))).FontSize(12.5).TextColor(pal.faint).SingleLine()
			}
			ui.Spacer(c)
			a.rrRefreshBtn(c, "rr-search-refresh", p.search != nil && p.search.loading && len(p.search.items) == 0, func() {
				a.rrLoadSearch(p, true)
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
	})

	a.rrDramaGrid(c, r, "search:"+p.query, p.search, "没有找到相关影视作品", func() {
		a.rrLoadSearch(p, false)
	}, func() {
		a.rrLoadSearch(p, p.search == nil || len(p.search.items) == 0)
	}, nil)
}

// --- Mine view (观看历史 + 我的收藏) ---

func (a *app) rrMineView(c *ui.Context, r *rrApp) {
	if !r.signedIn {
		a.rrNeedLoginCard(c, "登录同步个人片库", "登录后可查看人人视频的云端观看历史与我的收藏，支持手机号验证码或安卓 App 扫码登录")
		return
	}

	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	tabs := []string{"观看历史", "我的收藏"}

	ui.Column(c.Key("rr-mine-head-wrap")).FillWidth().Children(func() {
		ui.Row(c.Key("rr-mine-head")).Height(46).Padding(0, inset+barGutter, 0, inset).Gap(22).AlignItems(ui.Center).Children(func() {
			for i, lbl := range tabs {
				if a.rrUnderlineTab(c, fmt.Sprintf("rr-mine-tab:%d", i), lbl, r.mineTab == i) && r.mineTab != i {
					r.mineTab = i
					a.rrEnsureMineLoaded()
				}
			}
			ui.Spacer(c)
			// Compact account badge button to open profile modal
			accBtn := ui.ButtonBase(c.Key("rr-mine-account")).Height(30).Padding(0, 10, 0, 5).Gap(6).Radius(15).
				AlignItems(ui.Center).FocusRing(false).Label(tl("账号信息"))
			accBtn.Background(onOff(accBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
			accBtn.Children(func() {
				a.rrAvatar(c, r, r.account.Avatar, r.account.Nickname, 20)
				ui.Text(c, tl(rrFirstNonEmpty(r.account.Nickname, "已登录"))).FontSize(12).FontWeight(500).TextColor(pal.text).SingleLine().MaxWidth(120)
				if r.account.IsVIP {
					ui.Row(c).Height(16).PaddingX(5).Radius(4).AlignItems(ui.Center).Background(pal.accent.Alpha(0.16)).Children(func() {
						ui.Text(c, "VIP").FontSize(9.5).FontWeight(700).TextColor(pal.accent).SingleLine()
					})
				}
			})
			if accBtn.Clicked() {
				r.accountOpen = true
			}

			loading := r.historyLoading && len(r.historyItems) == 0
			if r.mineTab == 1 {
				loading = r.favList != nil && r.favList.loading && len(r.favList.items) == 0
			}
			a.rrRefreshBtn(c, "rr-mine-refresh", loading, func() {
				if r.mineTab == 1 {
					a.rrLoadFavorites(true)
				} else {
					a.rrLoadHistory(true)
				}
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
	})

	if r.mineTab == 1 {
		a.rrDramaGrid(c, r, "mine-fav", r.favList, "还没有收藏任何剧集，在播放页点击「收藏」即可加入", func() {
			a.rrLoadFavorites(false)
		}, func() {
			a.rrLoadFavorites(r.favList == nil || len(r.favList.items) == 0)
		}, a.rrRemoveFavorite)
		return
	}

	a.rrHistoryListView(c, r, winW, inset)
}

func (a *app) rrHistoryListView(c *ui.Context, r *rrApp, winW, inset float32) {
	nItems := len(r.historyItems)
	cols := a.rrWideCols(winW, inset)
	nRows := (nItems + cols - 1) / cols
	r.historyList.KeepOffset = true
	r.historyList.Key = func(row int) any {
		if row == nRows {
			return "rr-hist-foot"
		}
		it := r.historyItems[row*cols]
		return fmt.Sprintf("%d:%s:%s", cols, it.DramaID, it.EpisodeSID)
	}

	a.registerBackToTopList(&r.historyList)
	ui.List(c.Key("rr-history-list"), &r.historyList, nRows+1, func(row int) {
		if row >= nRows-2 && r.historyHasMore && !r.historyLoading && r.historyErr == "" {
			a.rrLoadHistory(false)
		}
		if row == nRows {
			ui.Column(c.Key("rr-hist-foot")).Padding(18, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if r.historyErr != "" {
					a.rrErrorBanner(c, "history", r.historyErr, func() {
						a.rrLoadHistory(nItems == 0)
					})
					return
				}
				txt := ""
				switch {
				case r.historyLoading:
					txt = "载入观看历史中…"
				case r.historyLoaded && nItems == 0:
					txt = "暂无观看历史"
				case r.historyLoaded && !r.historyHasMore:
					txt = "已展示全部观看历史"
				}
				if txt != "" {
					ui.Text(c, tl(txt)).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		ui.Row(c).Padding(0, inset+barGutter, 14, inset).Gap(rrPosterGap).AlignItems(ui.Stretch).Children(func() {
			for j := range cols {
				if idx := row*cols + j; idx < nItems {
					a.rrHistoryCard(c, r, idx, r.historyItems[idx])
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(12, 0, 0, 0)
}

func (a *app) rrHistoryCard(c *ui.Context, r *rrApp, idx int, it rr.HistoryItem) {
	openDrama := func() {
		resume := it.Position
		if it.Finished {
			resume = 0
		}
		a.rrOpenDramaAt(rr.Drama{
			ID:        it.DramaID,
			Title:     it.Title,
			CoverURL:  it.CoverURL,
			DramaType: it.DramaType,
		}, it.EpisodeSID, it.EpisodeNo, resume)
	}

	btn := ui.ButtonBase(c.Key(fmt.Sprintf("rr-hist:%d:%s:%s", idx, it.DramaID, it.EpisodeSID))).Row().
		Grow(1).Basis(0).MinWidth(0).Padding(12, 14).Gap(14).Radius(14).
		AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(it.Title))
	a.coverMenu(btn, r.img, it.CoverURL, "人人视频", it.Title, it.DramaID)
	hovered := btn.Hovered()
	btn.Background(onOff(hovered, pal.hover, pal.raised)).
		Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder))

	var pct float32
	if it.Finished {
		pct = 1
	} else if it.Duration > 0 && it.Position > 0 {
		pct = float32(it.Position) / float32(it.Duration)
		pct = min(max(pct, 0), 1)
	}

	btn.Children(func() {
		ui.Box(c).Size(66, 98).Shrink(0).Radius(8).Clip().Background(pal.well).Children(func() {
			if r.img != nil && it.CoverURL != "" {
				if bmp := r.img.getSized(it.CoverURL, thumbEdge); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
			}
			if pct > 0 {
				ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(3.5).Background(ui.RGBA(0, 0, 0, 0.55)).Children(func() {
					ui.Box(c).FillHeight().Width(66 * pct).Background(pal.accent)
				})
			}
		})

		ui.Column(c).Gap(6).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, tl(rrFirstNonEmpty(it.Title, "未命名剧集"))).FontSize(14.5).FontWeight(600).
				TextColor(onOff(hovered, pal.accent, pal.strong)).MaxLines(2)

			ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				prog := rrHistoryProgressText(it)
				if prog != "" {
					ui.Row(c).Height(22).PaddingX(8).Radius(11).AlignItems(ui.Center).Background(pal.accent.Alpha(0.12)).Children(func() {
						ui.Text(c, tl(prog)).FontSize(11.5).FontWeight(600).TextColor(pal.accent).SingleLine()
					})
				}
				if it.Quality != "" {
					ui.Row(c).Height(20).PaddingX(6).Radius(5).AlignItems(ui.Center).Background(pal.pillBg).Border(1, pal.pillBorder).Children(func() {
						ui.Text(c, tl(it.Quality)).FontSize(10.5).FontWeight(600).TextColor(pal.muted).SingleLine()
					})
				}
			})

			if when := ago(it.UpdatedAt, time.Now()); when != "" {
				ui.Text(c, tl(when)).FontSize(11.5).TextColor(pal.faint).SingleLine()
			}
		})

		ui.Row(c).Height(30).PaddingX(12).Gap(4).Radius(15).AlignItems(ui.Center).Shrink(0).
			Background(onOff(hovered, pal.accent, pal.pillBg)).Border(1, onOff(hovered, pal.accent, pal.pillBorder)).Children(func() {
			ui.Icon(c, iconPlay).Size(10, 10).TextColor(onOff(hovered, white, pal.text))
			ui.Text(c, tl(onOff(it.Finished, "重看", "续播"))).FontSize(12).FontWeight(600).
				TextColor(onOff(hovered, white, pal.text)).SingleLine()
		})
	})

	if btn.Clicked() {
		openDrama()
	}
}

func rrHistoryProgressText(it rr.HistoryItem) string {
	ep := ""
	if it.EpisodeNo > 0 {
		ep = fmt.Sprintf("第 %d 集", it.EpisodeNo)
	}
	if it.Finished {
		if ep != "" {
			return ep + " · 已看完"
		}
		return "已看完"
	}
	pos := ""
	if it.Position > 0 {
		pos = clock(it.Position)
		if it.Duration > 0 {
			pos += " / " + clock(it.Duration)
		}
	}
	switch {
	case ep != "" && pos != "":
		return "看到" + ep + " · " + pos
	case ep != "":
		return "看到" + ep
	case pos != "":
		return "看到 " + pos
	default:
		return "继续观看"
	}
}

// --- Responsive 2:3 movie/drama poster grid & card ---

func (a *app) rrDramaGrid(c *ui.Context, r *rrApp, key string, l *rrDramaList, emptyText string, onMore, onRetry func(), onRemove func(rr.Drama)) {
	if l == nil {
		return
	}
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	cols := a.rrPosterCols(winW, inset)

	nCardRows := 0
	if len(l.items) > 0 {
		nCardRows = (len(l.items) + cols - 1) / cols
	}
	totalRows := nCardRows + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nCardRows {
			return "rr-grid-foot"
		}
		return fmt.Sprintf("%d:%d", cols, row)
	}

	a.registerBackToTopList(&l.list)
	ui.List(c.Key("rr-grid:"+key), &l.list, totalRows, func(row int) {
		if row >= nCardRows-2 && l.hasMore && !l.loading && l.err == "" && onMore != nil {
			onMore()
		}
		if row == nCardRows {
			ui.Column(c.Key("rr-grid-foot")).Padding(18, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if l.err != "" {
					a.rrErrorBanner(c, key, l.err, onRetry)
					return
				}
				txt := ""
				switch {
				case l.loading:
					txt = "载入中…"
				case l.loaded && len(l.items) == 0:
					txt = emptyText
				case l.loaded && !l.hasMore:
					txt = "没有更多了"
				}
				if txt != "" {
					ui.Text(c, tl(txt)).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		start := row * cols
		ui.Row(c).Padding(0, inset+barGutter, 24, inset).Gap(rrPosterGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(l.items) {
					d := l.items[idx]
					a.rrDramaCard(c.Key(fmt.Sprintf("%d:%s", idx, d.ID)), r, d, onRemove).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(12, 0, 0, 0)
}

func (a *app) rrDramaCard(c *ui.Context, r *rrApp, d rr.Drama, onRemove func(rr.Drama)) ui.Element {
	wrap := ui.Column(c).AlignItems(ui.Stretch).Gap(6)
	wrap.Children(func() {
		btn := ui.ButtonBase(c.Key("open")).Column().AlignItems(ui.Stretch).Justify(ui.Start).
			Gap(8).FocusRing(false).Label(tl(d.Title))
		a.coverMenu(btn, r.img, d.CoverURL, "人人视频", d.Title, d.ID)
		hovered := btn.Hovered()
		btn.Children(func() {
			// 2:3 vertical movie/drama poster with hover elevation & border highlight
			cover := ui.Box(c).AspectRatio(2.0/3.0).Radius(10).Clip().Background(pal.well).
				Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder)).
				AnimatePose(ui.Pose{Y: onOff(hovered, float32(-2), 0)}, ui.Snappy)
			if hovered {
				cover.Shadow(0, 10, 24, -8, pal.cardShadow)
			}
			cover.Children(func() {
				if r.img != nil && d.CoverURL != "" {
					if bmp := r.img.getSized(d.CoverURL, coverEdge); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
					}
				}
				if hovered {
					ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGBA(255, 255, 255, 0.06))
				}

				// Top-right cornerMark / VIP badge
				if mark := rrDramaCornerBadge(d); mark != "" {
					bg := ui.RGBA(0, 0, 0, 0.68)
					if rrIsAccentCornerMark(mark) {
						bg = pal.accent
					}
					ui.Box(c).Absolute().Top(6).Right(6).Padding(2, 6).Radius(5).Background(bg).Children(func() {
						ui.Text(c, tl(mark)).FontSize(10).FontWeight(700).TextColor(white).SingleLine()
					})
				}

				// Bottom gradient strip: status left + score right
				status := rrDramaStatusBadge(d)
				hasScore := rrHasScore(d.Score)
				if status != "" || hasScore {
					ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(24, 8, 7, 8).Gap(6).AlignItems(ui.Center).
						Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.78), 180).Children(func() {
						if status != "" {
							ui.Text(c, tl(status)).FontSize(11).FontWeight(600).TextColor(white).SingleLine().Grow(1).Shrink(1).MinWidth(0)
						} else {
							ui.Spacer(c)
						}
						if hasScore {
							ui.Text(c, tl(d.Score)).FontSize(12).FontWeight(700).TextColor(ui.Hex("#ffd166")).SingleLine()
						}
					})
				}
			})

			ui.Box(c).MinHeight(38).Children(func() {
				ui.Text(c, tl(d.Title)).FontSize(13.5).FontWeight(600).LineHeight(1.38).
					TextColor(onOff(hovered, pal.accent, pal.text)).MaxLines(2)
			})
			if meta := rrDramaMeta(d); meta != "" {
				ui.Text(c, tl(meta)).FontSize(11.5).TextColor(pal.faint).SingleLine()
			}
		})
		if btn.Clicked() {
			a.rrOpenDrama(d)
		}

		if onRemove != nil {
			rm := ui.ButtonBase(c.Key("rm")).Row().Height(24).PaddingX(8).Gap(4).Radius(6).
				AlignItems(ui.Center).Justify(ui.Center).FocusRing(false).Label(tl("取消收藏"))
			rm.Background(onOff(rm.Hovered(), pal.hover, ui.Transparent)).Border(1, pal.hairline)
			rm.Children(func() {
				ui.Icon(c, iconHeartFill).Size(11, 11).TextColor(onOff(rm.Hovered(), pal.accent, pal.muted))
				ui.Text(c, tl("取消收藏")).FontSize(11).FontWeight(500).TextColor(onOff(rm.Hovered(), pal.text, pal.muted)).SingleLine()
			})
			if rm.Clicked() {
				onRemove(d)
			}
		}
	})
	return wrap
}

func rrDramaCornerBadge(d rr.Drama) string {
	if s := strings.TrimSpace(d.CornerMark); s != "" {
		return s
	}
	if strings.EqualFold(strings.TrimSpace(d.FeeMode), "vip") {
		return "VIP"
	}
	return ""
}

func rrIsAccentCornerMark(mark string) bool {
	up := strings.ToUpper(strings.TrimSpace(mark))
	return strings.Contains(up, "VIP") || strings.Contains(up, "4K") || mark == "热播" || mark == "独播"
}

func rrHasScore(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && s != "0" && s != "0.0"
}

func rrDramaStatusBadge(d rr.Drama) string {
	if s := rrFirstNonEmpty(d.StatusText, d.SerialStatus); s != "" {
		return s
	}
	if d.EpisodeTotal > 0 {
		return fmt.Sprintf("全%d集", d.EpisodeTotal)
	}
	return strings.TrimSpace(d.DramaTypeLabel())
}

func rrDramaMeta(d rr.Drama) string {
	var parts []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		parts = append(parts, s)
	}
	add(d.Year)
	add(d.Area)
	add(d.PlotType)
	if len(parts) < 3 {
		for _, tag := range d.Tags {
			add(tag)
			if len(parts) >= 3 {
				break
			}
		}
	}
	if len(parts) == 0 {
		add(d.Subtitle)
		add(d.DramaTypeLabel())
	}
	return strings.Join(parts, " · ")
}
