package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hub"
)

const (
	biliMaxContentW  = 1500
	biliFeedMaxW     = 2400
	biliCardMinW     = 280 // a home grid card's least width
	biliCardGap      = 24
	biliFramePadding = 10
	biliPostPadding  = 12
)

func biliPageInset(winW float32) float32 {
	return pageMargin(winW - contentLeft)
}

func pageMargin(avail float32) float32 {
	if avail > biliMaxContentW+40 {
		return (avail - biliMaxContentW) / 2
	}
	return 16
}

// biliFeedInset lets MyBili browse feeds and the classic watch page breathe
// across wide desktop monitors (inspired by BewlyCat's full-width grid),
// capping only on super-ultrawide screens.
func biliFeedInset(winW float32) float32 {
	return biliFeedMargin(winW - contentLeft)
}

func biliFeedMargin(avail float32) float32 {
	if avail > biliFeedMaxW+48 {
		return (avail - biliFeedMaxW) / 2
	}
	return 20
}

type biliGridSpec struct {
	key         string
	label       string
	tooltip     string
	icon        *ui.SVG
	cardMinW    float32
	gap         float32
	rowGap      float32
	maxCols     int
	coverRadius float32
	titleSize   float32
	avatarSize  float32
	wide        bool
	framed      bool // 动态's cards (#280): each in a bordered box, its stats in pills
	canDislike  bool // 首页 / 热门 cards (#428): hover ⋯ menu for dislike / mute / block UP
	batchMode   bool // 收藏夹批量管理：点击勾选而非播放
	selected    bool // 当前卡片是否已被选中
}

var (
	iconGridLarge   = strokeIcon(`<rect x="3" y="3" width="8" height="8" rx="1.5"/><rect x="13" y="3" width="8" height="8" rx="1.5"/><rect x="3" y="13" width="8" height="8" rx="1.5"/><rect x="13" y="13" width="8" height="8" rx="1.5"/>`)
	iconGridMedium  = strokeIcon(`<rect x="2.5" y="4" width="5" height="6.5" rx="1"/><rect x="9.5" y="4" width="5" height="6.5" rx="1"/><rect x="16.5" y="4" width="5" height="6.5" rx="1"/><rect x="2.5" y="13.5" width="5" height="6.5" rx="1"/><rect x="9.5" y="13.5" width="5" height="6.5" rx="1"/><rect x="16.5" y="13.5" width="5" height="6.5" rx="1"/>`)
	iconGridCompact = strokeIcon(`<rect x="2.5" y="2.5" width="4.5" height="4.5" rx="0.8"/><rect x="9.75" y="2.5" width="4.5" height="4.5" rx="0.8"/><rect x="17" y="2.5" width="4.5" height="4.5" rx="0.8"/><rect x="2.5" y="9.75" width="4.5" height="4.5" rx="0.8"/><rect x="9.75" y="9.75" width="4.5" height="4.5" rx="0.8"/><rect x="17" y="9.75" width="4.5" height="4.5" rx="0.8"/><rect x="2.5" y="17" width="4.5" height="4.5" rx="0.8"/><rect x="9.75" y="17" width="4.5" height="4.5" rx="0.8"/><rect x="17" y="17" width="4.5" height="4.5" rx="0.8"/>`)
)

var biliGridSpecs = []biliGridSpec{
	{
		key: "", label: "大卡视图", tooltip: "宽屏大卡（默认 3 列）", icon: iconGridLarge,
		cardMinW: 360, gap: 20, rowGap: 28, maxCols: 3,
		coverRadius: 12, titleSize: 15.5, avatarSize: 34, wide: true,
	},
	{
		key: "medium", label: "标准视图", tooltip: "标准网格（4 列）", icon: iconGridMedium,
		cardMinW: 280, gap: 20, rowGap: 26, maxCols: 4,
		coverRadius: 10, titleSize: 14.5, avatarSize: 30, wide: false,
	},
	{
		key: "compact", label: "紧凑视图", tooltip: "紧凑网格（5 列）", icon: iconGridCompact,
		cardMinW: 230, gap: 18, rowGap: 24, maxCols: 5,
		coverRadius: 9, titleSize: 14, avatarSize: 26, wide: false,
	},
}

func normalizeBiliGridDensity(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "medium":
		return "medium"
	case "compact":
		return "compact"
	default:
		return ""
	}
}

func normalizeBiliDynamicGridDensity(raw string) string {
	switch raw {
	case "large", "compact":
		return raw
	default:
		return "medium"
	}
}

func (a *app) biliDensity(scope string) string {
	if scope == "dynamic" {
		return normalizeBiliDynamicGridDensity(a.biliDynamicGridDensity)
	}
	return a.biliGridDensity
}

func (a *app) setBiliDensity(scope, key string) {
	if scope == "dynamic" {
		// The shared large-card spec has an empty key, which means Standard on 动态.
		a.biliDynamicGridDensity = onOff(key == "", "large", key)
	} else {
		a.biliGridDensity = key
	}
}

func biliGridLayout(winW float32, density string) (int, biliGridSpec) {
	return biliGridLayoutAt(winW, contentLeft, density)
}

func biliGridLayoutAt(winW, left float32, density string) (int, biliGridSpec) {
	return biliGridForWidth(winW-left, density, 0)
}

func biliGridForWidth(avail float32, density string, padding float32) (int, biliGridSpec) {
	norm := normalizeBiliGridDensity(density)
	spec := biliGridSpecs[0]
	for _, s := range biliGridSpecs {
		if s.key == norm {
			spec = s
			break
		}
	}
	inner := avail - 2*biliFeedMargin(avail) - barGutter
	cols := max(1, min(spec.maxCols, int((inner+spec.gap)/(spec.cardMinW+2*padding+spec.gap))))
	return cols, spec
}

func (a *app) biliGridDensityBar(c *ui.Context, scope string) {
	cur := normalizeBiliGridDensity(a.biliDensity(scope))
	ui.Row(c.Key("bili-density:"+scope)).Height(32).Padding(3, 4).Gap(2).Radius(16).AlignItems(ui.Center).
		Background(pal.pillBg).Border(1, pal.pillBorder).Shrink(0).Children(func() {
		for _, spec := range biliGridSpecs {
			active := cur == spec.key
			tooltip := spec.tooltip
			if scope == "dynamic" && spec.key == "" {
				tooltip = "宽屏大卡（3 列）"
			}
			btn := ui.ButtonBase(c.Key("bdens:"+scope+":"+spec.label)).Size(30, 26).Radius(13).
				Center().FocusRing(false).AccessSelected(active).Label(tl(spec.label)).Tooltip(tl(tooltip))
			switch {
			case active:
				btn.Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.4))
			case btn.Hovered():
				btn.Background(pal.pillHoverBg)
			}
			btn.Children(func() {
				ui.Icon(c, spec.icon).Size(14, 14).TextColor(onOff(active, pal.accent, onOff(btn.Hovered(), pal.text, pal.muted)))
			})
			if btn.Clicked() {
				a.setBiliDensity(scope, spec.key)
			}
		}
	})
}

// biliView renders MyBili with the app's floating glass left Dock + clean top
// bar, paired with authentic bilibili.com Web content layouts inside the main
// canvas (2-row channel grid homepage, classic two-column watch page, and
// live.bilibili.com live room).
func (a *app) biliView(c *ui.Context) {
	b := a.ensureBili()
	a.biliEnsureActiveLoaded()

	_, winH := a.roomSize(c)
	root := ui.Box(c.Key("bili-root")).Fill()
	root.Children(func() {
		a.mainVideo.background(c, pal.bg)
		if a.theater && (a.biliPlaying() || a.biliLivePlaying()) {
			ui.Row(c.Key("bili-theater-row")).Fill().AlignItems(ui.Stretch).Children(func() {
				if a.biliLivePlaying() {
					a.biliLivePlayerView(c, b, b.top())
				} else {
					a.biliPlayerView(c, b, b.top())
				}
			})
			a.biliDock(c, b, winH) // at the left edge (#890)
			a.biliDownloadPickerDialog(c)
			return
		}
		hideDock := a.biliImmersiveStage(nil)
		renderMainBody := func() {
			if top := b.top(); top != nil {
				switch top.kind {
				case biliPageSearch:
					a.biliSearchView(c, b, top)
				case biliPagePlayer:
					a.biliPlayerView(c, b, top)
				case biliPageSpace:
					a.biliSpaceView(c, b, top)
				case biliPageDynamic:
					a.biliDynamicPostView(c, b, top)
				case biliPageLive:
					a.biliLivePlayerView(c, b, top)
				}
				return
			}
			switch b.root {
			case biliRootDynamic:
				a.biliDynamicView(c, b)
			case biliRootPopular:
				a.biliPopularView(c, b)
			case biliRootRank:
				a.biliRankView(c, b)
			case biliRootPGC:
				a.biliPGCView(c, b)
			case biliRootLive, biliRootLiveFollowing:
				a.biliLiveLobbyView(c, b)
			case biliRootMine:
				if b.signedIn && b.mine != nil && b.mine.tab == biliMineTabHistory {
					a.biliHistoryView(c, b)
				} else {
					a.biliMineView(c, b)
				}
			default:
				a.biliHomeView(c, b)
			}
		}
		if hideDock {
			// Immersive stage mode (#516, #564): let the video stage reach window
			// y=0 so dmOverBars danmaku flies from the very top edge while a
			// full-width top bar floats above and auto-hides during playback.
			ui.Column(c.Key("bili-main-body")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Children(renderMainBody)

			wantTopBar := b.revealSearch || a.biliWantImmTopBar(c, root, b)
			b.revealSearch = false
			topWrap := ui.Column(c.Key("bili-imm-topbar")).Absolute().Top(0).Left(0).Right(0).
				Height(topBarHeight).ZIndex(30)
			alpha := topWrap.AnimateTo("bili-imm-topbar-alpha", onOff(wantTopBar, float32(1), float32(0)), ui.Animation{Duration: 200 * time.Millisecond})
			if !wantTopBar && alpha <= 0.02 {
				topWrap.Opacity(0).IgnoreInput(true)
				b.searchFieldEl = ui.Element{}
			} else {
				topWrap.Opacity(alpha).Background(pal.bg)
				topWrap.Children(func() {
					a.biliTopBar(c, b)
					a.topRight(c)
				})
			}
		} else {
			if b.player != nil {
				b.player.immTopAt = time.Time{}
			}
			a.topRight(c)
			ui.Column(c.Key("bili-shell")).Fill().Children(func() {
				a.biliTopBar(c, b)
				ui.Column(c.Key("bili-main-body")).Grow(1).MinHeight(0).PaddingStart(a.pageLeft()).Children(renderMainBody)
			})
			a.biliDock(c, b, winH)
			a.renderDockBackToTop(c)
			if a.biliMultiWindow() && a.biliHasWindows() && !a.biliPlaying() && !a.biliLivePlaying() {
				a.biliWindowManager(c, b.windows)
			}
		}
		a.biliFilterDialog(c)
		a.biliDownloadPickerDialog(c)
	})
}

const biliImmTopBarHideDelay = 1200 * time.Millisecond

func (a *app) biliWantImmTopBar(c *ui.Context, root ui.Element, b *biliApp) bool {
	bp := b.player
	if bp == nil {
		return true
	}
	now := c.Now()
	_, py, over := root.PointerPosition()
	nearTop := over && py <= topBarHeight+16
	playing := !bp.paused && bp.pl.vp != nil && !bp.loading && bp.errMsg == ""
	pinned := c.Focused(b.searchBox) || (b.searchFieldEl.Valid() && b.searchFieldEl.Hovered()) ||
		b.accountOpen || b.loginOpen || a.settingsOpen || a.dl.open || a.upd.dialogOpen || a.brandMenuOpen
	if pinned || nearTop {
		bp.immTopAt = now
		return true
	}
	if a.clear {
		return false
	}
	if !playing {
		bp.immTopAt = now
		return true
	}
	if bp.immTopAt.IsZero() {
		bp.immTopAt = now
	}
	if rem := biliImmTopBarHideDelay - now.Sub(bp.immTopAt); rem > 0 {
		c.After(rem)
		return true
	}
	return false
}

var biliDockCatalog = newDockCatalog([]dockSpec{
	{id: "hist", icon: iconHistory, label: "历史"},
	{id: "watchlater", icon: iconLater, label: "稍后再看"},
	{id: "downloads", icon: iconDownload, label: "下载列表"},
	{id: "home", icon: iconCompass, label: "首页", isPage: true, root: biliRootHome},
	{id: "dynamic", icon: iconFollow, label: "动态", isPage: true, root: biliRootDynamic},
	{id: "popular", icon: iconSpark, label: "热门", isPage: true, root: biliRootPopular},
	{id: "rank", icon: iconTrend, label: "排行榜", isPage: true, root: biliRootRank},
	{id: "pgc", icon: iconDrama, label: "番剧", isPage: true, root: biliRootPGC},
	{id: "live", icon: iconLive, label: "直播", isPage: true, root: biliRootLive},
	{id: "live-following", icon: iconHeart, label: "关注直播", isPage: true, root: biliRootLiveFollowing},
	{id: "mine", icon: iconUser, label: "我的", isPage: true, root: biliRootMine},
})

func (a *app) biliLayout() *dockLayout {
	a.biliSidebar.catalog = biliDockCatalog
	return &a.biliSidebar
}

func (a *app) firstBiliRoot() biliRootKind {
	for _, id := range a.biliLayout().ordered() {
		if sp := biliDockCatalog.byID[id]; sp.isPage && !a.biliSidebar.hidden[id] {
			return sp.root
		}
	}
	return biliRootHome
}

func (a *app) leaveHiddenBiliPage(id string) {
	b := a.bili
	if b == nil {
		return
	}
	active := biliDockCatalog.byID[id].isPage && b.root == biliDockCatalog.byID[id].root
	if b.root == biliRootMine && b.mine != nil && b.mine.tab == biliMineTabWatchLater {
		active = id == "watchlater"
	}
	if active {
		a.openBiliDockRoot(b, a.firstBiliRoot())
	}
}

func (a *app) openBiliDockRoot(b *biliApp, root biliRootKind) {
	if root == biliRootMine && b.mine != nil && b.mine.tab == biliMineTabWatchLater {
		a.biliOpenMineTab(biliMineTabHistory)
	} else {
		a.biliSelectRoot(root)
	}
}

func (a *app) biliDock(c *ui.Context, b *biliApp, winH float32) {
	var items []dockSpec
	divs := 0
	for _, id := range a.biliLayout().ordered() {
		if a.biliSidebar.hidden[id] {
			continue
		}
		sp := biliDockCatalog.byID[id]
		if len(items) > 0 && items[len(items)-1].isPage != sp.isPage {
			divs++
		}
		items = append(items, sp)
	}

	watchLaterActive := len(b.stack) == 0 && b.root == biliRootMine && b.mine != nil && b.mine.tab == biliMineTabWatchLater
	dock, look := a.dockFrame(c, "bili-dock", winH, len(items), divs)
	dock.Children(func() {
		for i, it := range items {
			if i > 0 && items[i-1].isPage != it.isPage {
				ui.Box(c.Key("bili-div-"+it.id)).Height(1).Margin(2, 10).Background(pal.hairline)
			}
			on := len(b.stack) == 0 && b.root == it.root && !watchLaterActive
			click := func() { a.openBiliDockRoot(b, it.root) }
			switch it.id {
			case "hist":
				on, click = a.hubUI.open, a.openHubHistory
			case "watchlater":
				on, click = watchLaterActive, func() { a.biliOpenMineTab(biliMineTabWatchLater) }
			case "downloads":
				on, click = a.dl.open, func() { a.dl.open = true }
			}
			if dockRow(c, "bili-dock:"+it.id, it.icon, it.label, on, pal.accent, look, "") {
				click()
			}
		}
	})
}

// biliTopBar matches MyDouyin / MyHongguo's clean top bar geometry: brand
// switcher or back+title on the left, centered Bilibili search bar in the
// middle, DragWindow on empty space, and shared topRight controls on the right.
func (a *app) biliTopBar(c *ui.Context, b *biliApp) {
	ui.Row(c.Key("bili-topbar")).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(4).AlignItems(ui.Center).DragWindow().Children(func() {
		a.topLeft(c, "bili-top-left", func() {
			if top := b.top(); top != nil {
				if iconButton(c.Key("bili-back"), iconBack, 18, pal.muted, "返回").Clicked() {
					a.biliPop()
				}
				if top.kind == biliPagePlayer {
					if !a.commentsBelow {
						a.biliWatchLayoutToggle(c)
					}
					// The title stays up here in 沉浸, the side panel open on any tab (#295).
					if a.biliImmersiveWatch() && !a.commentsBelow && b.player != nil {
						ui.Text(c, tl(biliFirstNonEmpty(b.player.video.Title, b.player.video.BVID))).FontSize(14).FontWeight(600).
							TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(260)
					}
				} else { // non-player sub-pages show their title in the top bar
					ui.Text(c, tl(top.title)).FontSize(15).FontWeight(600).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(240)
				}
			} else {
				a.brandSwitcher(c)
			}
		})

		left, fieldW := a.searchField(c)
		focused := c.Focused(b.searchBox)
		field := ui.Row(c.Key("bili-search-field")).Absolute().Top(10).Left(left).Width(fieldW).Height(36).
			Radius(10).Padding(0, 4, 0, 14).Gap(6).AlignItems(ui.Center).
			Background(onOff(focused, pal.searchFocus, pal.searchTint)).
			Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).
			Shadow(0, 6, 18, -8, pal.searchShadow)
		b.searchFieldEl = field
		field.Children(func() {
			in := ui.TextInputBase(c.Key("bili-search"), &a.query).Bind(&b.searchBox).Grow(1).MinWidth(0).
				Placeholder(tl("搜索视频、番剧、UP主或粘贴 BV 号")).FontSize(13.5).Label(tl("搜索"))
			if in.Submitted() {
				a.biliSearch(a.query)
			} else if in.Changed() {
				a.biliSuggest()
			}
			if a.query != "" {
				if iconButton(c.Key("bili-search-clear"), iconClose, 12, pal.muted, "清空搜索").Clicked() {
					a.query = ""
					a.cancelSuggestions()
					b.sugs, b.sugFor = nil, ""
				}
			}
			ui.Box(c).Width(1).Height(16).Background(pal.hairline)
			goBtn := ui.ButtonBase(c.Key("bili-go")).Height(30).PaddingX(12).Gap(5).Radius(7).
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
				a.biliSearch(a.query)
			}
		})
	})
}

func (a *app) biliWindowManager(c *ui.Context, windows []*biliWindow) {
	label := fmt.Sprintf("播放窗口 · %d", len(windows))
	w, h := a.roomSize(c)
	row := ui.Row(c.Key("bili-windows")).Absolute().Right(20).Bottom(20).ZIndex(35).Gap(6).AlignItems(ui.Center)
	open := ui.Local(row, "open", func() bool { return false })
	var badge ui.Element
	row.Children(func() {
		space := (w-a.pageLeft()-210)/float32(max(1, len(windows))) - 6
		if !*open && len(windows) <= 7 && space >= 94 {
			for _, bw := range windows {
				title := bw.title()
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("quick:%d", bw.id))).Height(32).MaxWidth(min(space, 152)).PaddingX(10).Radius(10).
					Center().Label(tl(title)).Tooltip(tl(title)).Border(1, pal.popoverBd)
				btn.Background(onOff(btn.Hovered() || btn.FocusVisible(), pal.popoverHover.Over(pal.popover), pal.popover)).Children(func() {
					ui.Text(c, tl(title)).FontSize(12).TextColor(pal.text).SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)
				})
				if btn.Clicked() {
					bw.focus()
				}
			}
		}
		badge = ui.ButtonBase(c.Key("manage")).Row().Height(36).PaddingX(14).Gap(7).Radius(18).AlignItems(ui.Center).Label(tl(label)).
			Border(1, pal.popoverBd).Shadow(0, 6, 18, -4, pal.cardShadow)
		if badge.Clicked() {
			*open = !*open
		}
		badge.Background(onOff(*open || badge.Hovered(), pal.popoverHover.Over(pal.popover), pal.popover)).Children(func() {
			ui.Icon(c, iconExternalWindow).Size(15, 15).TextColor(pal.accent)
			ui.Text(c, tl(label)).FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
		})
	})
	ui.PopoverBase(c.Key("bili-window-list"), badge, open, func(panel ui.Element) {
		panel.AttachTo(badge, ui.AnchorTopRight, ui.AnchorBottomRight).MarginBottom(8).
			Width(min(360, max(200, w-40))).Padding(8).Gap(6).Radius(12).Background(pal.popover).
			Border(1, pal.popoverBd).Shadow(0, 12, 28, -6, pal.cardShadow)
		ui.Row(c.Key("header")).PaddingStart(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("已打开的窗口")).FontSize(13).FontWeight(600).TextColor(pal.text).Grow(1)
			if a.biliPill(c, "close-all", "全部关闭", false) {
				*open = false
				a.biliCloseAllWindows()
			}
		})
		if !*open {
			return
		}
		var closing *biliWindow
		const rowH = 38
		listH := min(float32(min(8, len(windows))*rowH), max(rowH, h-140))
		ui.Scroll(c.Key("windows")).Height(listH).Children(func() {
			for _, bw := range windows {
				title := bw.title()
				ui.Row(c.Key(fmt.Sprintf("bili-window:%d", bw.id))).Height(rowH).AlignItems(ui.Center).Children(func() {
					focus := ui.ButtonBase(c.Key("focus")).Grow(1).MinWidth(0).Height(36).PaddingX(10).Radius(7).
						Row().Gap(8).AlignItems(ui.Center).Label(tl(title)).Tooltip(tl(title))
					if focus.Hovered() || focus.FocusVisible() {
						focus.Background(pal.popoverHover)
					}
					focus.Children(func() {
						icon := iconExternalWindow
						if bp := bw.player; bp != nil && bp.pl.vp != nil && !bp.finished {
							icon = onOff(bp.paused, iconPause, iconPlay)
						}
						ui.Icon(c, icon).Size(13, 13).TextColor(pal.accent)
						ui.Text(c, tl(title)).FontSize(13).TextColor(pal.text).SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)
					})
					if focus.Clicked() {
						*open = false
						bw.focus()
					}
					closeLabel := fmt.Sprintf("关闭窗口 %s", title)
					if iconButton(c.Key("close"), iconClose, 13, pal.muted, closeLabel).Tooltip(tl("关闭窗口")).Clicked() {
						closing = bw
					}
				})
			}
		})
		if closing != nil {
			closing.close()
		}
	})
}

func (a *app) biliSearchList(c *ui.Context) {
	b := a.bili
	if b == nil {
		return
	}
	q := strings.TrimSpace(a.query)
	left, width := a.searchField(c)
	top := float32(topBarHeight - 4)
	if b.searchFieldEl.Valid() {
		if r := b.searchFieldEl.Bounds(); r.W > 100 {
			left, width, top = r.X, r.W, r.Y+r.H+4
		}
	}

	if q != "" {
		var words []string
		if q == b.sugFor {
			words = b.sugs[:min(10, len(b.sugs))]
		}
		if len(words) == 0 && a.hub == nil {
			return
		}
		ui.Column(c.Key("bili-sug-list")).Absolute().Top(top).Left(left).Width(width).Padding(8, 6).Radius(10).
			Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 30, -6, pal.cardShadow).ZIndex(60).Children(func() {
			for _, w := range words {
				row := ui.Row(c.Key("bsug:" + w)).Height(34).PaddingX(10).Gap(10).Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl(w))
				row.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						a.query = w
						a.biliSearch(w)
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

	history := a.searchHistory(hub.Bili)
	hasRecent := len(history.Searches(1)) > 0
	if len(b.hot) == 0 && !hasRecent {
		return
	}
	ui.Column(c.Key("bili-hot-list")).Absolute().Top(top).Left(left).Width(width).Padding(10, 8).Gap(4).Radius(10).
		Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 30, -6, pal.cardShadow).ZIndex(60).Children(func() {
		a.hubRecentRows(c, history, func(w string) {
			a.query = w
			a.biliSearch(w)
		})
		if len(b.hot) > 0 {
			ui.Text(c, tl("bilibili 热搜")).FontSize(12).FontWeight(600).TextColor(pal.faint).Margin(0, 8, 4, 8)
		}
		for i, hw := range b.hot[:min(10, len(b.hot))] {
			row := ui.Row(c.Key(fmt.Sprintf("bhot:%d:%s", i, hw.Keyword))).Height(32).PaddingX(8).Gap(10).Radius(6).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl(hw.ShowName))
			if row.Hovered() {
				row.Background(pal.hover)
			}
			row.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					a.query = hw.Keyword
					a.biliSearch(hw.Keyword)
					return true
				}
				return false
			})
			row.Children(func() {
				color := pal.faint
				switch i {
				case 0:
					color = pal.accent
				case 1, 2:
					color = ui.Hex("#ff9f43")
				}
				ui.Text(c, tl(fmt.Sprint(i+1))).FontSize(12.5).FontWeight(700).TextColor(color).Width(18)
				ui.Text(c, tl(hw.ShowName)).FontSize(13).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			})
		}
	})
}

func (a *app) biliPill(c *ui.Context, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(30).PaddingX(12).Radius(6).Center().FocusRing(false).Label(tl(label))
	bg, tc := pal.pillBg, pal.muted
	switch {
	case active:
		bg, tc = pal.accent.Alpha(0.14), pal.accent
		btn.Border(1, pal.accent.Alpha(0.38))
	case btn.Hovered():
		bg, tc = pal.pillHoverBg, pal.text
	}
	btn.Background(bg).Children(func() {
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
	})
	return btn.Clicked()
}

// biliUnderlineTab renders a classic bilibili.com underline tab button.
func (a *app) biliUnderlineTab(c *ui.Context, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Column().Height(38).PaddingX(4).Justify(ui.Center).AlignItems(ui.Center).
		Gap(5).FocusRing(false).Label(tl(label))
	tc := pal.muted
	if active {
		tc = pal.accent
	} else if btn.Hovered() {
		tc = pal.text
	}
	btn.Children(func() {
		ui.Text(c, tl(label)).FontSize(14).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
		bar := ui.Box(c).Width(20).Height(2.5).Radius(2)
		if active {
			bar.Background(pal.accent)
		}
	})
	return btn.Clicked()
}

func (a *app) biliErrorBanner(c *ui.Context, key, msg string, onRetry func()) {
	if msg == "" {
		return
	}
	ui.Row(c.Key("bili-err:"+key)).Padding(14, 16).Gap(12).Radius(10).AlignItems(ui.Center).
		Background(pal.raised).Border(1, pal.accent.Alpha(0.32)).Children(func() {
		ui.Text(c, tl(msg)).FontSize(13).TextColor(pal.text).MaxLines(2).Grow(1).Shrink(1).MinWidth(0)
		if ui.Button(c.Key("bili-retry:"+key), tl("重试")).Clicked() && onRetry != nil {
			onRetry()
		}
	})
}

// biliHomeView renders a clean single-row BewlyCat-inspired toolbar (primary
// partition pills + expandable partition drawer on the left, grid density
// switcher + compact 换一换 on the right) above the full-width 16:9 card feed.
func (a *app) biliHomeView(c *ui.Context, b *biliApp) {
	l := b.homeList(b.partitionID)
	winW, _ := a.roomSize(c)
	inset := biliFeedMargin(winW - a.pageLeft())
	inner := max(480, winW-a.pageLeft()-inset*2-barGutter)

	parts := bili.HomePartitions
	// Reserve room on the right for the rec-source switcher, filter button, density switcher, 换一换, and 更多 toggle.
	rightReserve := float32(390)
	if b.partitionID == 0 {
		rightReserve = 560
	}
	availForPills := max(360, inner-rightReserve)
	primaryCount := max(6, min(len(parts), int(availForPills/72)))
	visible := make([]bili.Partition, 0, primaryCount+1)
	visible = append(visible, parts[:primaryCount]...)
	activeInOverflow := false
	if b.partitionID != 0 {
		found := false
		for _, pt := range visible {
			if pt.ID == b.partitionID {
				found = true
				break
			}
		}
		if !found {
			for _, pt := range parts[primaryCount:] {
				if pt.ID == b.partitionID {
					// Pin active overflow partition right after 推荐 so the user sees it when collapsed.
					visible = append([]bili.Partition{visible[0], pt}, visible[1:primaryCount-1]...)
					activeInOverflow = true
					break
				}
			}
		}
	}
	hasMore := primaryCount < len(parts)

	renderChip := func(key string, pt bili.Partition, collapseOnPick bool) {
		active := b.partitionID == pt.ID
		btn := ui.ButtonBase(c.Key(key)).Height(32).PaddingX(13).Radius(16).
			Center().FocusRing(false).Label(tl(pt.Name)).Shrink(0)
		switch {
		case active:
			btn.Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.45))
		case btn.Hovered():
			btn.Background(pal.pillHoverBg)
		default:
			btn.Background(pal.pillBg)
		}
		btn.Children(func() {
			ui.Text(c, tl(pt.Name)).FontSize(13).FontWeight(onOff(active, 600, 500)).
				TextColor(onOff(active, pal.accent, pal.text)).SingleLine()
		})
		if btn.Clicked() {
			a.biliSelectPartition(pt.ID)
			if collapseOnPick {
				b.channelsExpanded = false
			}
		}
	}

	ui.Column(c.Key("bili-home-bar-wrap")).Padding(6, inset+barGutter, 10, inset).Gap(10).Children(func() {
		ui.Row(c.Key("bili-channel-bar")).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Row(c.Key("bili-channel-pills")).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				for _, pt := range visible {
					renderChip(fmt.Sprintf("bpt:%d", pt.ID), pt, false)
				}
				if hasMore {
					lbl := onOff(b.channelsExpanded, "收起 ▴", "更多 ▾")
					more := ui.ButtonBase(c.Key("bpt:more")).Height(32).PaddingX(12).Radius(16).
						Center().FocusRing(false).Label(tl(lbl)).Shrink(0)
					if b.channelsExpanded || activeInOverflow {
						more.Background(pal.accent.Alpha(0.12)).Border(1, pal.accent.Alpha(0.32))
					} else {
						more.Background(onOff(more.Hovered(), pal.pillHoverBg, pal.pillBg))
					}
					more.Children(func() {
						ui.Text(c, tl(lbl)).FontSize(12.5).FontWeight(500).TextColor(onOff(b.channelsExpanded, pal.accent, pal.muted)).SingleLine()
					})
					if more.Clicked() {
						b.channelsExpanded = !b.channelsExpanded
					}
				}
			})

			if b.partitionID == 0 {
				a.biliRecSourceToggle(c, b, "home")
			}
			a.biliFilterManageButton(c, b, "home")
			a.biliGridDensityBar(c, "home")

			refreshLabel := onOff(l.loading && len(l.items) == 0, "刷新中", "换一换")
			rb := ui.ButtonBase(c.Key("bili-home-refresh")).Row().Height(32).PaddingX(12).Gap(5).Radius(16).
				AlignItems(ui.Center).FocusRing(false).Label(tl("换一换")).Shrink(0)
			rb.Background(onOff(rb.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
			rb.Children(func() {
				spinningRefresh(c, rb, iconRefresh, 14).TextColor(onOff(rb.Hovered(), pal.accent, pal.text))
				ui.Text(c, tl(refreshLabel)).FontSize(12.5).FontWeight(500).TextColor(onOff(rb.Hovered(), pal.accent, pal.text)).SingleLine()
			})
			if rb.Clicked() {
				a.biliRefreshHome(b.partitionID)
			}
		})

		if hasMore && b.channelsExpanded {
			ui.Row(c.Key("bili-channel-drawer")).Wrap().Padding(10, 12).Gap(8).Radius(12).
				Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
				for _, pt := range parts {
					renderChip(fmt.Sprintf("bpt-all:%d", pt.ID), pt, true)
				}
			})
		}

		if a.biliShouldShowAppAuthPrompt(b) {
			a.biliAppAuthPromptBanner(c, b)
		}
	})

	a.biliVideoGrid(c, b, fmt.Sprintf("home:%d", b.partitionID), l, "暂无推荐视频", func() {
		a.biliLoadHome(b.partitionID, false)
	}, func() {
		a.biliLoadHome(b.partitionID, len(l.items) == 0)
	})
}

func (a *app) biliPopularView(c *ui.Context, b *biliApp) {
	winW, _ := a.roomSize(c)
	inset := biliFeedMargin(winW - a.pageLeft())
	ui.Row(c.Key("bili-popular-bar")).Height(48).Padding(4, inset+barGutter, 4, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("综合热门")).FontSize(17).FontWeight(700).TextColor(pal.strong)
		ui.Text(c, tl("当前全站热度飙升视频")).FontSize(12.5).TextColor(pal.faint).Grow(1).SingleLine()
		a.biliFilterManageButton(c, b, "popular")
		a.biliGridDensityBar(c, "popular")
		rb := ui.ButtonBase(c.Key("bili-popular-refresh")).Height(32).PaddingX(12).Gap(5).Radius(16).
			AlignItems(ui.Center).FocusRing(false).Label(tl("刷新热门"))
		rb.Background(onOff(rb.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
		rb.Children(func() {
			spinningRefresh(c, rb, iconRefresh, 13).TextColor(pal.text)
			ui.Text(c, tl("刷新")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
		})
		if rb.Clicked() {
			a.biliLoadPopular(true)
		}
	})

	l := b.popular
	a.biliVideoGrid(c, b, "popular", l, "暂无热门视频", func() {
		a.biliLoadPopular(false)
	}, func() {
		a.biliLoadPopular(len(l.items) == 0)
	})
}

func (a *app) biliRankView(c *ui.Context, b *biliApp) {
	winW, _ := a.roomSize(c)
	inset := biliFeedMargin(winW - a.pageLeft())
	ui.Row(c.Key("bili-rank-bar")).Padding(6, inset+barGutter, barGutter, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c.Key("bili-rank-cats")).Grow(1).MinWidth(0).Height(42).Gap(8).AlignItems(ui.Center).Children(func() {
			for _, rc := range bili.RankCategories {
				if a.biliPill(c, fmt.Sprintf("brk:%d", rc.ID), rc.Name, b.rankRID == rc.ID) {
					a.biliSelectRank(rc.ID)
				}
			}
		})
		a.biliGridDensityBar(c, "rank")
	})

	l := b.rankList(b.rankRID)
	nItems := len(l.items)
	cols, spec := biliGridLayoutAt(winW, a.pageLeft(), a.biliGridDensity)
	nRows := (nItems + cols - 1) / cols
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nRows {
			return "rank-foot"
		}
		return fmt.Sprintf("%d:%s", cols, l.items[row*cols].BVID)
	}
	a.registerBackToTopList(&l.list)
	ui.List(c.Key(fmt.Sprintf("bili-rank-list:%d", b.rankRID)), &l.list, nRows+1, func(row int) {
		if row == nRows {
			ui.Column(c.Key("bili-rank-foot")).Padding(16, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if l.err != "" {
					a.biliErrorBanner(c, fmt.Sprintf("rank:%d", b.rankRID), l.err, func() {
						a.biliLoadRank(b.rankRID)
					})
					return
				}
				text := ""
				switch {
				case l.loading:
					text = "载入榜单中…"
				case l.loaded && nItems == 0:
					text = "暂无排行榜数据"
				case l.loaded:
					text = fmt.Sprintf("已展示前 %d 名", nItems)
				}
				if text != "" {
					ui.Text(c, tl(text)).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		biliWideRow(c, inset, cols, spec, row, nItems, func(i int) { a.biliRankCard(c, b, i, l.items[i], spec) })
	}).Grow(1).Padding(4, 0, 0, 0)
}

// biliWideRow lays out a row of 排行榜, 观看历史, or 稍后再看 using the shared
// 3/4/5 biliGridSpec (#565); a short last row keeps its cards their width.
func biliWideRow(c *ui.Context, inset float32, cols int, spec biliGridSpec, row, n int, card func(i int)) {
	ui.Row(c).Padding(0, inset+barGutter, spec.rowGap, inset).Gap(spec.gap).AlignItems(ui.Start).Children(func() {
		for j := range cols {
			if i := row*cols + j; i < n {
				card(i)
			} else {
				ui.Box(c).Grow(1).Basis(0).MinWidth(0)
			}
		}
	})
}

func (b *biliApp) gridCover(url string) *ui.Bitmap {
	return b.img.getSized(bili.ResizeImageURL(url, 672, 378), coverEdge)
}

// biliWideCard is a video in 排行榜, 观看历史, or 稍后再看: its 16:9 cover with
// duration and optional overlay badges/progress, title, compact footer lines,
// and an optional top-right cover action (such as 稍后再看's remove button).
type biliWideCard struct {
	key   string
	video bili.Video
	spec  biliGridSpec
	mark  func() // over the cover
	foot  func() // under the title
	aside func() // top-right cover action overlay
}

// biliWideCardView draws wc as a vertical 16:9 grid card matching the active
// biliGridSpec and reports whether it was clicked to open.
func (a *app) biliWideCardView(c *ui.Context, b *biliApp, wc biliWideCard) bool {
	coverRadius := wc.spec.coverRadius
	if coverRadius <= 0 {
		coverRadius = 8
	}
	titleSize := wc.spec.titleSize
	if titleSize <= 0 {
		titleSize = 14
	}
	card := ui.Column(c.Key(wc.key)).Grow(1).Basis(0).MinWidth(0).Gap(8).AlignItems(ui.Stretch)
	a.coverMenu(card, b.img, wc.video.Cover, platformBili, wc.video.Title, "")
	hov := card.Hovered()
	open := false
	card.Children(func() {
		cover := ui.Box(c.Key("cover")).AspectRatio(16.0 / 9.0).Radius(coverRadius).Clip().Background(pal.press)
		if hov {
			cover.Border(1, pal.accent.Alpha(0.32))
		}
		cover.Children(func() {
			coverBtn := ui.ButtonBase(c.Key("open")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
				FocusRing(false).Label(tl(wc.video.Title))
			coverBtn.Children(func() {
				if bmp := b.gridCover(wc.video.Cover); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
				if hov {
					ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGBA(255, 255, 255, 0.05)).PassThrough()
				}
				if wc.video.Duration > 0 {
					ui.Box(c).Absolute().Right(6).Bottom(6).Padding(2, 6).Radius(4).Background(ui.RGBA(0, 0, 0, 0.72)).PassThrough().Children(func() {
						ui.Text(c, tl(biliClock(wc.video.Duration))).FontSize(11).FontWeight(600).TextColor(white).SingleLine()
					})
				}
				if wc.mark != nil {
					wc.mark()
				}
			})
			if coverBtn.Clicked() {
				open = true
			} else {
				a.biliCardPreview(c, b, cover, wc.video)
			}
			// Render aside as an overlay sibling after coverBtn so clicking it
			// (e.g. 稍后再看's 移除 button) does not also open the video.
			if wc.aside != nil {
				ui.Box(c.Key("aside")).Absolute().Top(6).Right(6).Radius(6).
					Background(pal.raised.Alpha(0.86)).Border(1, pal.cardBorder).Children(wc.aside)
			}
		})

		titleBtn := ui.ButtonBase(c.Key("title")).FillWidth().AlignItems(ui.Start).Justify(ui.Start).FocusRing(false)
		titleBtn.Children(func() {
			ui.Box(c).MinHeight(38).Children(func() {
				ui.Text(c, tl(wc.video.Title)).FontSize(titleSize).FontWeight(500).LineHeight(1.4).
					TextColor(onOff(hov || titleBtn.Hovered(), pal.accent, pal.strong)).MaxLines(2)
			})
		})
		if titleBtn.Clicked() {
			open = true
		}

		if wc.foot != nil {
			ui.Column(c).Gap(3).Children(wc.foot)
		}
	})
	if open {
		b.stopPreview()
	}
	return open
}

// biliUPLine is who made a video, as the lists' cards name them, with what
// follows them in a fainter tone. With open set, the badge and name are a
// button to the uploader's space; it sits under the card's cover and title
// buttons, not inside them, so a click there never also opens the video.
func biliUPLine(c *ui.Context, name, after string, open func()) {
	if name == "" && after == "" {
		return
	}
	ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
		if name != "" && open != nil {
			up := ui.ButtonBase(c.Key("up")).Row().Gap(5).AlignItems(ui.Center).Shrink(1).MinWidth(0).Radius(3).
				Cursor(ui.CursorPointer).Label(tl("查看 " + name + " 的主页"))
			up.Children(func() {
				biliUPBadge(c)
				ui.Text(c, tl(name)).FontSize(12).TextColor(onOff(up.Hovered(), pal.accent, pal.muted)).SingleLine().Shrink(1).MinWidth(0)
			})
			if up.Clicked() {
				open()
			}
		} else if name != "" {
			biliUPBadge(c)
			ui.Text(c, tl(name)).FontSize(12).TextColor(pal.muted).SingleLine().Shrink(1).MinWidth(0)
		}
		if after != "" {
			ui.Text(c, tl(onOff(name != "", "· ", "")+after)).FontSize(12).TextColor(pal.faint).SingleLine().Shrink(1).MinWidth(0)
		}
	})
}

// biliStatLine is a subtle compact count row; omitted completely when all counts are zero.
func biliStatLine(c *ui.Context, view, danmaku, like int64) {
	if view <= 0 && danmaku <= 0 && like <= 0 {
		return
	}
	tint := pal.faint.Alpha(0.78)
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		stat := func(icon *ui.SVG, mark string, n int64) {
			if n <= 0 {
				return
			}
			ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
				if icon != nil {
					ui.Icon(c, icon).Size(10, 10).TextColor(tint)
				} else {
					ui.Text(c, tl(mark)).FontSize(10).FontWeight(600).TextColor(tint).SingleLine()
				}
				ui.Text(c, tl(biliCount(n))).FontSize(11).TextColor(tint).SingleLine()
			})
		}
		stat(iconPlay, "", view)
		stat(nil, "弹", danmaku)
		stat(iconHeart, "", like)
	})
}

// biliRankMedal is the color of the 排行榜 corner badge for idx: the top
// three in Bilibili's pink, orange and gold, the rest dark glass.
func biliRankMedal(idx int) ui.Color {
	switch idx {
	case 0:
		return pal.accent
	case 1:
		return ui.Hex("#ff9f43")
	case 2:
		return ui.Hex("#f5b82e")
	}
	return ui.RGBA(0, 0, 0, 0.62)
}

// biliRankCard is the video at place idx of 排行榜, the place on its cover's
// corner.
func (a *app) biliRankCard(c *ui.Context, b *biliApp, idx int, v bili.Video, spec biliGridSpec) {
	if a.biliWideCardView(c, b, biliWideCard{
		key: fmt.Sprintf("brank:%d:%s", idx, v.BVID), video: v, spec: spec,
		mark: func() {
			ui.Row(c).Absolute().Top(0).Left(0).MinWidth(26).Height(22).PaddingX(6).Radius(spec.coverRadius, 0, 8, 0).Center().
				Background(biliRankMedal(idx)).PassThrough().Children(func() {
				ui.Text(c, tl(fmt.Sprint(idx+1))).FontSize(12.5).FontWeight(800).TextColor(white).SingleLine()
			})
			if v.PayBadge != "" {
				ui.Box(c).Absolute().Bottom(6).Left(6).PassThrough().Children(func() { biliPayBadge(c, v.PayBadge) })
			}
		},
		foot: func() {
			biliUPLine(c, v.Owner.Name, v.TName, a.biliSpaceOpener(v.Owner))
			biliStatLine(c, v.Stat.View, v.Stat.Danmaku, v.Stat.Like)
		},
	}) {
		a.biliOpenVideo(v)
	}
}

func (a *app) biliHistoryView(c *ui.Context, b *biliApp) {
	winW, _ := a.roomSize(c)
	inset := biliFeedMargin(winW - a.pageLeft())
	s := &b.historySearch
	ui.Row(c.Key("bili-history-search")).Padding(8, inset+barGutter, 0, inset).Gap(12).AlignItems(ui.Center).Children(func() {
		// The short-video input is absent in MyBili. Its shared focus handle
		// blocks plain keys without opening the Bilibili suggestions dropdown.
		historySearchField(c, &s.query, &a.searchBox)
	})
	if strings.TrimSpace(s.query) == "" {
		*s = biliHistorySearch{query: s.query}
		a.biliMineView(c, b)
		return
	}
	h := b.mine.history
	s.filter(h, c.Now())
	v := &s.view
	ui.Row(c.Key("history-results")).Height(50).Padding(8, inset+barGutter, 0, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		if iconButton(c.Key("history-back"), iconBack, 16, pal.muted, "返回").Clicked() {
			s.query = ""
			c.Invalidate()
		}
		ui.Text(c, tl("历史记录")).FontSize(14).FontWeight(600).TextColor(pal.text)
		ui.Text(c, tl(fmt.Sprintf("已匹配 %d 条，共搜索 %d 条", len(v.items), s.scanned))).FontSize(12.5).TextColor(pal.muted).SingleLine()
		ui.Spacer(c)
		a.biliGridDensityBar(c, "mine")
		if refreshIconButton(c.Key("history-refresh"), 15, pal.muted, "刷新历史").Clicked() {
			a.biliLoadHistory(true)
			c.Invalidate()
		}
	})
	ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
	// Pace requests for older pages while typing or scanning sparse results.
	if wait := s.nextPage.Sub(c.Now()); wait > 0 && v.hasMore && !v.loading && v.err == "" {
		v.loading = true
		c.After(wait)
	}
	if len(v.items) > 0 {
		a.biliMineHistoryBody(c, b, v)
		return
	}
	if v.err != "" {
		a.biliErrorBanner(c, "history", v.err, func() { a.biliLoadHistory(false) })
		return
	}
	if v.hasMore && !v.loading {
		a.biliLoadHistory(false)
	}
	msg := onOff(v.loading || v.hasMore, "载入历史记录中…", "没有匹配的观看记录")
	ui.Text(c, tl(msg)).FontSize(13).TextColor(pal.muted).Padding(20, inset)
}

func (a *app) biliSearchView(c *ui.Context, b *biliApp, p *biliPage) {
	winW, _ := a.roomSize(c)
	inset := biliFeedMargin(winW - a.pageLeft())
	ui.Column(c.Key("bili-search-head-wrap")).FillWidth().Children(func() {
		ui.Row(c.Key("bili-search-head")).Height(44).Padding(0, inset+barGutter, 0, inset).Gap(22).AlignItems(ui.Center).Children(func() {
			tabs := []struct {
				idx   int
				key   string
				label string
			}{
				{biliSearchTabVideo, "video", "视频"},
				{biliSearchTabPGC, "pgc", "番剧/影视"},
				{biliSearchTabLive, "live", "直播"},
				{biliSearchTabUser, "user", "UP 主"},
			}
			for _, tb := range tabs {
				if a.biliUnderlineTab(c, "bsrch-tab:"+tb.key, tb.label, p.searchTab == tb.idx) && p.searchTab != tb.idx {
					p.searchTab = tb.idx
					a.biliLoadActiveSearchTab(p, false)
				}
			}
			ui.Spacer(c)
			ui.Text(c, tl(fmt.Sprintf("「%s」的搜索结果", p.query))).FontSize(12.5).TextColor(pal.faint).SingleLine()
			if p.searchTab == biliSearchTabVideo {
				a.biliGridDensityBar(c, "search")
			}
		})
		if p.searchTab == biliSearchTabVideo {
			ui.Row(c.Key("bsrch-order")).Padding(2, inset, 8, inset).Gap(8).Children(func() {
				for _, opt := range []struct {
					order bili.SearchOrder
					label string
				}{
					{bili.SearchDefault, "综合排序"},
					{bili.SearchViews, "最多播放"},
					{bili.SearchNewest, "最新发布"},
					{bili.SearchDanmaku, "最多弹幕"},
					{bili.SearchFavorites, "最多收藏"},
				} {
					active := opt.order == p.searchOrder
					if a.biliPill(c, "bsrch-order:"+string(opt.order), opt.label, active) && !active {
						p.searchOrder = opt.order
						a.biliLoadSearch(p, true)
					}
				}
			})
		}
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
	})

	switch p.searchTab {
	case biliSearchTabPGC:
		a.biliPGCGrid(c, b, "search-pgc:"+p.query, p.pgcResults, "没有找到相关番剧或影视", func() {
			a.biliLoadSearchPGC(p, false)
		}, func() {
			a.biliLoadSearchPGC(p, len(p.pgcResults.items) == 0)
		})
	case biliSearchTabLive:
		a.biliLiveRoomGrid(c, b, "search-live:"+p.query, p.liveResults, "没有找到相关直播间", func() {
			a.biliLoadSearchLive(p, false)
		}, func() {
			a.biliLoadSearchLive(p, len(p.liveResults.items) == 0)
		})
	case biliSearchTabUser:
		a.biliSearchUsersList(c, b, p)
	default:
		a.biliVideoGrid(c, b, "search:"+p.query, p.results, "没有找到相关 B 站视频", func() {
			a.biliLoadSearch(p, false)
		}, func() {
			a.biliLoadSearch(p, len(p.results.items) == 0)
		})
	}
}

func (a *app) biliSearchUsersList(c *ui.Context, b *biliApp, p *biliPage) {
	l := p.userResults
	if l == nil {
		return
	}
	winW, _ := a.roomSize(c)
	inset := biliFeedMargin(winW - a.pageLeft())
	nItems := len(l.items)
	totalRows := nItems + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nItems {
			return "buser-foot"
		}
		return l.items[row].MID
	}
	a.registerBackToTopList(&l.list)
	ui.List(c.Key("bili-user-search:"+p.query), &l.list, totalRows, func(row int) {
		if row >= nItems-3 && l.hasMore && !l.loading && l.err == "" {
			a.biliLoadSearchUsers(p, false)
		}
		if row == nItems {
			ui.Column(c.Key("buser-foot")).Padding(16, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if l.err != "" {
					a.biliErrorBanner(c, "search-user", l.err, func() { a.biliLoadSearchUsers(p, nItems == 0) })
					return
				}
				txt := ""
				switch {
				case l.loading:
					txt = "搜索 UP 主中…"
				case l.loaded && nItems == 0:
					txt = "没有找到相关 UP 主"
				case l.loaded && !l.hasMore:
					txt = "没有更多 UP 主了"
				}
				if txt != "" {
					ui.Text(c, tl(txt)).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		u := l.items[row]
		ui.Box(c).Padding(4, inset+barGutter, 4, inset).Children(func() {
			btn := ui.ButtonBase(c.Key(fmt.Sprintf("buser:%d", u.MID))).Row().FillWidth().Padding(12, 16).Gap(14).Radius(10).
				AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(u.Name))
			if btn.Hovered() {
				btn.Background(pal.hover).Border(1, pal.cardHoverBd)
			} else {
				btn.Background(pal.raised).Border(1, pal.cardBorder)
			}
			btn.Children(func() {
				a.biliAvatar(c, b, u.Avatar, u.Name, 48)
				ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tl(u.Name)).FontSize(15).FontWeight(600).TextColor(onOff(btn.Hovered(), pal.accent, pal.text)).SingleLine()
						if u.Level > 0 {
							ui.Row(c).Height(18).PaddingX(5).Radius(4).AlignItems(ui.Center).Background(pal.pillBg).Children(func() {
								ui.Text(c, fmt.Sprintf("LV%d", u.Level)).FontSize(10).FontWeight(700).TextColor(pal.muted)
							})
						}
					})
					if u.Sign != "" {
						ui.Text(c, tl(u.Sign)).FontSize(12.5).TextColor(pal.muted).SingleLine()
					}
					ui.Text(c, tl(fmt.Sprintf("粉丝 %s · 投稿 %d", biliCount(u.Fans), u.Videos))).FontSize(12).TextColor(pal.faint).SingleLine()
				})
			})
			if btn.Clicked() {
				a.biliOpenSpace(u.MID, u.Name, u.Avatar)
			}
		})
	}).Grow(1).Padding(8, 0, 0, 0)
}

// biliVideoGrid lays out the cards in the space left by the dock and any UP panel.
func (a *app) biliVideoGrid(c *ui.Context, b *biliApp, key string, l *biliVideoList, emptyText string, onMore, onRetry func()) {
	if l == nil {
		return
	}
	w, _ := a.roomSize(c)
	avail := w - l.side - a.pageLeft()
	inset := biliFeedMargin(avail)
	var padding float32
	if key == "dynamic" && b.dynamic.all {
		// 综合 includes text previews. Keep the minimum readable width inside both insets.
		padding = biliFramePadding + biliPostPadding
	}
	cols, spec := biliGridForWidth(avail, a.biliDensity(key), padding)
	spec.framed = l.framed
	spec.canDislike = l.allowDislike
	spec.batchMode = l.isSelected != nil
	if spec.framed {
		spec.coverRadius = 6
	}
	items := l.items
	nCardRows := 0
	if len(items) > 0 {
		nCardRows = (len(items) + cols - 1) / cols
	}
	totalRows := nCardRows + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nCardRows {
			return "bili-foot"
		}
		return fmt.Sprintf("%d:%d", cols, row)
	}

	a.registerBackToTopList(&l.list)
	ui.List(c.Key("bili-grid:"+key), &l.list, totalRows, func(row int) {
		if row >= nCardRows-2 && l.hasMore && !l.loading && l.err == "" && onMore != nil {
			onMore()
		}
		if row == nCardRows {
			ui.Column(c.Key("bili-grid-foot")).Padding(16, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if l.err != "" {
					a.biliErrorBanner(c, key, l.err, onRetry)
					return
				}
				text := ""
				switch {
				case l.loading:
					text = "载入中…"
				case l.loaded && len(items) == 0:
					text = emptyText
				case l.loaded && !l.hasMore:
					text = "没有更多了"
				}
				if text != "" {
					ui.Text(c, tl(text)).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		start := row * cols
		// A row of framed cards is one height, so their borders line up.
		ui.Row(c).Padding(0, inset+barGutter, spec.rowGap, inset).Gap(spec.gap).AlignItems(onOff(spec.framed, ui.Stretch, ui.Start)).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(items) {
					v := items[idx]
					var openFn func()
					if l.onOpen != nil && v.Link == "" {
						cardIdx, cardVideo := idx, v
						openFn = func() { l.onOpen(cardIdx, cardVideo) }
					}
					spec.selected = l.isSelected != nil && l.isSelected(v)
					a.biliVideoCardWithOpen(c.Key(fmt.Sprintf("%d:%s", idx, biliFirstNonEmpty(v.BVID, v.Link, fmt.Sprintf("aid:%d", v.AID)))), b, v, spec, openFn).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(4, 0, 0, 0)
}

// biliVideoCard renders a BewlyCat-inspired 16:9 card: large rounded cover with
// play/danmaku/like stats and hover quick 稍后再看, crisp title, and UP avatar
// paired with a two-line author/date/tag footer.
func (a *app) biliVideoCard(c *ui.Context, b *biliApp, v bili.Video, spec biliGridSpec) ui.Element {
	return a.biliVideoCardWithOpen(c, b, v, spec, nil)
}

func (a *app) biliVideoCardWithOpen(c *ui.Context, b *biliApp, v bili.Video, spec biliGridSpec, customOpen func()) ui.Element {
	wrap := ui.Column(c).AlignItems(ui.Stretch).Gap(onOff(spec.wide, float32(10), 8))
	a.coverMenu(wrap, b.img, v.Cover, platformBili, v.Title, v.BVID)
	cardHov := wrap.Hovered()
	if spec.framed {
		wrap.Padding(biliFramePadding).Radius(8).Background(pal.raised).Border(1, onOff(cardHov, pal.cardHoverBd, pal.cardBorder))
	}
	open := func() {
		b.stopPreview()
		if v.Dynamic != nil && v.BVID == "" && v.EPID == 0 {
			a.biliOpenDynamicPost(v)
		} else if v.Link != "" {
			c.OpenURL(v.Link)
		} else if customOpen != nil {
			customOpen()
		} else {
			a.biliOpenVideo(v)
		}
	}
	wrap.Children(func() {
		displayTitle := biliFirstNonEmpty(v.Title, onOff(v.Invalid, "已失效视频", ""))
		textPost := v.Dynamic != nil && v.Cover == "" && v.BVID == "" && v.EPID == 0
		coverWrap := ui.Box(c.Key("cover")).AspectRatio(16.0 / 9.0).Radius(spec.coverRadius).Clip().Background(pal.well)
		if spec.batchMode && spec.selected {
			coverWrap.Border(2, pal.accent)
		} else if cardHov && !spec.framed {
			coverWrap.Border(1, pal.accent.Alpha(0.32))
		}
		coverWrap.Children(func() {
			coverBtn := ui.ButtonBase(c.Key("open")).Absolute().Top(0).Left(0).Right(0).Bottom(0).FocusRing(false).Label(tl(displayTitle))
			coverBtn.Children(func() {
				if textPost {
					ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Padding(biliPostPadding).Justify(ui.Center).Children(func() {
						if biliDynamicHasEmote(v.Dynamic.TextSegments) {
							a.biliDynamicEmoteText(c, b, v.Dynamic.TextSegments, 14, 4).LineHeight(1.48).TextColor(pal.text)
						} else {
							ui.Text(c, rawStr(biliFirstNonEmpty(v.Dynamic.ForwardText, v.Dynamic.Text, displayTitle))).FontSize(14).LineHeight(1.48).TextColor(pal.text).MaxLines(4)
						}
					})
					return
				}
				if bmp := b.gridCover(v.Cover); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
				if v.Invalid {
					ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGBA(0, 0, 0, 0.38)).PassThrough()
					ui.Row(c).Absolute().Top(6).Left(6).Height(20).PaddingX(7).Radius(4).AlignItems(ui.Center).
						Background(ui.RGBA(0, 0, 0, 0.78)).Border(1, ui.RGBA(255, 255, 255, 0.18)).PassThrough().Children(func() {
						ui.Text(c, tl("已失效")).FontSize(11).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.92)).SingleLine()
					})
				}
				if spec.batchMode && spec.selected {
					ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(pal.accent.Alpha(0.16)).PassThrough()
				} else if cardHov {
					ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGBA(255, 255, 255, 0.05)).PassThrough()
				}
				if !v.Invalid && v.PayBadge != "" {
					ui.Box(c).Absolute().Top(6).Left(6).PassThrough().Children(func() { biliPayBadge(c, v.PayBadge) })
				}
				statFont := onOff(spec.wide, float32(12), 11.5)
				if spec.framed {
					biliCoverPills(c, v, statFont)
					return
				}
				ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(28, 10, 8, 10).Gap(10).AlignItems(ui.Center).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.78), 180).PassThrough().Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).PassThrough().Children(func() {
						ui.Icon(c, iconPlay).Size(10, 10).TextColor(white)
						ui.Text(c, tl(biliCount(v.Stat.View))).FontSize(statFont).FontWeight(500).TextColor(white).SingleLine()
					})
					if v.Stat.Danmaku > 0 {
						ui.Row(c).Gap(3).AlignItems(ui.Center).PassThrough().Children(func() {
							ui.Text(c, tl("弹")).FontSize(10).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.85)).SingleLine()
							ui.Text(c, tl(biliCount(v.Stat.Danmaku))).FontSize(statFont).FontWeight(500).TextColor(white).SingleLine()
						})
					}
					if v.Stat.Like > 0 {
						ui.Row(c).Gap(3).AlignItems(ui.Center).PassThrough().Children(func() {
							ui.Icon(c, iconHeart).Size(11, 11).TextColor(ui.RGBA(255, 255, 255, 0.9))
							ui.Text(c, tl(biliCount(v.Stat.Like))).FontSize(statFont).FontWeight(500).TextColor(white).SingleLine()
						})
					}
					ui.Spacer(c)
					if v.Duration > 0 {
						ui.Text(c, tl(biliClock(v.Duration))).FontSize(statFont).FontWeight(600).TextColor(white).SingleLine()
					}
				})
			})
			if coverBtn.Clicked() {
				open()
			} else if !spec.batchMode {
				a.biliCardPreview(c, b, coverWrap, v)
			}
			if spec.batchMode {
				boxBg := onOff(spec.selected, pal.accent, ui.RGBA(0, 0, 0, 0.52))
				boxBd := onOff(spec.selected, pal.accent, ui.RGBA(255, 255, 255, 0.78))
				ui.Box(c).Absolute().Top(8).Right(8).Size(22, 22).Radius(6).Center().
					Background(boxBg).Border(1.5, boxBd).PassThrough().Children(func() {
					if spec.selected {
						ui.Icon(c, iconCheck).Size(13, 13).TextColor(white)
					}
				})
			}

			// Hover quick action sits as an overlay sibling after coverBtn so clicking
			// 稍后再看 does not also open the video.
			if cardHov && v.BVID != "" && !spec.batchMode && !v.Invalid {
				laterBtn := ui.ButtonBase(c.Key("later")).Absolute().Top(8).Right(8).Height(28).PaddingX(8).Gap(4).Radius(8).
					Row().AlignItems(ui.Center).FocusRing(false).Label(tl("稍后再看")).Tooltip(tl("添加到稍后再看"))
				laterBtn.Background(onOff(laterBtn.Hovered(), pal.accent.Alpha(0.9), ui.RGBA(0, 0, 0, 0.68))).
					Border(1, ui.RGBA(255, 255, 255, 0.16)).Children(func() {
					ui.Icon(c, iconLater).Size(13, 13).TextColor(white)
					if spec.wide || laterBtn.Hovered() {
						ui.Text(c, tl("稍后再看")).FontSize(11.5).FontWeight(600).TextColor(white).SingleLine()
					}
				})
				if laterBtn.Clicked() {
					a.biliAddWatchLater(v.BVID)
				}
			}
		})

		if textPost && v.Dynamic.Title == "" {
			displayTitle = onOff(v.Dynamic.Kind == "forward", "转发动态", "文字动态")
		}
		titleBtn := ui.ButtonBase(c.Key("title")).FillWidth().AlignItems(ui.Start).Justify(ui.Start).FocusRing(false)
		titleColor := pal.strong
		if v.Invalid {
			titleColor = pal.muted
		}
		if spec.batchMode && spec.selected {
			titleColor = pal.accent
		} else if !v.Invalid && (titleBtn.Hovered() || cardHov) {
			titleColor = pal.accent
		}
		titleBtn.Children(func() {
			ui.Box(c).MinHeight(onOff(spec.wide, float32(44), 40)).Children(func() {
				if !textPost && v.Dynamic != nil && v.Dynamic.Title == "" && biliDynamicHasEmote(v.Dynamic.TextSegments) {
					a.biliDynamicEmoteText(c, b, v.Dynamic.TextSegments, spec.titleSize, 2).FontWeight(600).LineHeight(1.42).TextColor(titleColor)
				} else {
					ui.Text(c, tl(displayTitle)).FontSize(spec.titleSize).FontWeight(600).LineHeight(1.42).TextColor(titleColor).MaxLines(2)
				}
			})
		})
		if titleBtn.Clicked() {
			open()
		}

		// Two-line UP avatar + author/date/tag footer (clicking jumps to UP Space),
		// paired with the card's subtle ⋯ dislike / block menu on homepage feeds (#428).
		cardKey := biliFirstNonEmpty(v.BVID, v.Title)
		menuOpen := spec.canDislike && b != nil && b.cardMenuKey != "" && b.cardMenuKey == cardKey
		ui.Row(c.Key("foot")).Gap(4).AlignItems(ui.Center).Children(func() {
			upRow := ui.ButtonBase(c.Key("up")).Row().Grow(1).Shrink(1).MinWidth(0).Gap(10).AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(biliFirstNonEmpty(v.Owner.Name, "UP主")))
			upNameColor := pal.text
			if upRow.Hovered() && v.Owner.MID > 0 {
				upNameColor = pal.accent
			}
			when := ago(v.PubDate, time.Now())
			if when == "" {
				when = strings.TrimSpace(v.PubText)
			}
			upRow.Children(func() {
				a.biliAvatar(c, b, v.Owner.Avatar, v.Owner.Name, spec.avatarSize)
				ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(biliFirstNonEmpty(v.Owner.Name, "UP主"))).FontSize(onOff(spec.wide, float32(13.5), 12.5)).FontWeight(500).
						TextColor(upNameColor).SingleLine()
					if when != "" || v.RcmdReason != "" || v.TName != "" {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							if when != "" {
								ui.Text(c, tl(when)).FontSize(12).TextColor(pal.faint).SingleLine().Shrink(0)
							}
							if v.RcmdReason != "" {
								ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(ui.Hex("#ff6600").Alpha(0.14)).Children(func() {
									ui.Text(c, tl(v.RcmdReason)).FontSize(10.5).FontWeight(600).TextColor(ui.Hex("#ff7f24")).SingleLine().MaxWidth(140)
								})
							} else if v.TName != "" {
								tagCol := onOff(pal.dark, ui.Hex("#38bdf8"), pal.accent)
								ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(tagCol.Alpha(0.14)).Children(func() {
									ui.Text(c, tl(v.TName)).FontSize(10.5).FontWeight(500).TextColor(tagCol).SingleLine().MaxWidth(120)
								})
							}
						})
					}
				})
			})
			if upRow.Clicked() {
				if spec.batchMode {
					open()
				} else if v.Owner.MID > 0 {
					a.biliOpenSpace(v.Owner.MID, v.Owner.Name, v.Owner.Avatar)
				}
			}

			if spec.canDislike && v.BVID != "" && (cardHov || menuOpen) {
				moreBtn := ui.ButtonBase(c.Key("card-more")).Size(28, 28).Radius(7).Center().Shrink(0).
					FocusRing(false).Label(tl("更多操作")).Tooltip(tl("不感兴趣 / 屏蔽"))
				if menuOpen {
					moreBtn.Background(pal.accent.Alpha(0.16))
				} else if moreBtn.Hovered() {
					moreBtn.Background(pal.hover)
				}
				moreBtn.Children(func() {
					ui.Icon(c, iconMore).Size(15, 15).TextColor(onOff(menuOpen || moreBtn.Hovered(), pal.accent, pal.muted))
				})
				if moreBtn.Clicked() && b != nil {
					if menuOpen {
						b.cardMenuKey = ""
					} else {
						b.cardMenuKey = cardKey
					}
				}
				if menuOpen {
					openFlag := true
					ui.PopoverBase(c, moreBtn, &openFlag, func(panel ui.Element) {
						panel.Width(228).MarginTop(4).Padding(6).Gap(2).Radius(10).
							Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 28, -6, pal.cardShadow)
						for i, act := range biliBuildCardMenuActions(v) {
							action := act
							item := ui.ButtonBase(c.Key(fmt.Sprintf("bact:%d:%s", i, action.label))).Row().FillWidth().MinHeight(32).
								Padding(6, 10).Gap(6).Radius(7).AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(action.label))
							if item.Hovered() {
								item.Background(pal.hover)
							}
							isDanger := action.kind == biliCardMenuBlockAuthor
							item.Children(func() {
								tc := pal.text
								if isDanger {
									tc = onOff(item.Hovered(), pal.accent, pal.strong)
								}
								ui.Text(c, tl(action.label)).FontSize(12.5).FontWeight(onOff(isDanger, 600, 500)).
									TextColor(tc).SingleLine().Grow(1).Shrink(1).MinWidth(0)
								if action.badge != "" {
									ui.Text(c, tl(action.badge)).FontSize(11).TextColor(pal.faint).SingleLine().MaxWidth(84)
								}
							})
							if item.Clicked() {
								switch action.kind {
								case biliCardMenuDislike:
									a.biliDislikeVideo(v)
								case biliCardMenuMuteTopic:
									a.biliMuteTopic(action.topic, v.BVID)
								case biliCardMenuHideAuthor:
									a.biliBlockAuthor(action.mid, action.name, false)
								case biliCardMenuBlockAuthor:
									a.biliBlockAuthor(action.mid, action.name, true)
								}
							}
						}
						ui.Box(c).FillWidth().Height(1).Margin(3, 4).Background(pal.hairline)
						mgr := ui.ButtonBase(c.Key("bact:manage")).Row().FillWidth().Height(30).PaddingX(10).Radius(7).
							AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl("屏蔽管理…"))
						if mgr.Hovered() {
							mgr.Background(pal.hover)
						}
						mgr.Children(func() {
							ui.Text(c, tl("屏蔽管理…")).FontSize(12).TextColor(pal.muted).SingleLine()
						})
						if mgr.Clicked() && b != nil {
							b.cardMenuKey = ""
							b.filterOpen = true
						}
					})
					if !openFlag && b != nil && b.cardMenuKey == cardKey {
						b.cardMenuKey = ""
					}
				}
			}
		})
	})
	return wrap
}

// biliPayBadge is bilibili.com's pink 充电专属 / 付费 label, on a card's
// cover or by a related video's name, so a video that stops after its
// preview is known before it is opened (#317); nothing for a free video.
func biliPayBadge(c *ui.Context, badge string) {
	if badge == "" {
		return
	}
	ui.Row(c).Height(20).PaddingX(6).Radius(4).AlignItems(ui.Center).
		Background(ui.Hex("#fb7299")).PassThrough().Children(func() {
		ui.Text(c, tl(badge)).FontSize(11).FontWeight(700).TextColor(white).SingleLine()
	})
}

// biliCoverPills puts a framed card's stats on its cover, each on a dark
// pill of its own so a bright cover cannot wash it out: plays, bullet
// comments and likes at the left foot, the duration at the right.
func biliCoverPills(c *ui.Context, v bili.Video, font float32) {
	pill := func(children func()) {
		ui.Row(c).Height(font + 8).PaddingX(6).Gap(3).Radius(4).AlignItems(ui.Center).
			Background(ui.RGBA(0, 0, 0, 0.6)).PassThrough().Children(children)
	}
	ui.Row(c).Absolute().Left(6).Right(6).Bottom(6).Gap(4).AlignItems(ui.Center).PassThrough().Children(func() {
		if v.Stat.View > 0 {
			pill(func() {
				ui.Icon(c, iconPlay).Size(9, 9).TextColor(white)
				ui.Text(c, tl(biliCount(v.Stat.View))).FontSize(font).FontWeight(500).TextColor(white).SingleLine()
			})
		}
		if v.Stat.Danmaku > 0 {
			pill(func() {
				ui.Text(c, tl("弹")).FontSize(font - 1.5).FontWeight(600).TextColor(ui.RGBA(255, 255, 255, 0.85)).SingleLine()
				ui.Text(c, tl(biliCount(v.Stat.Danmaku))).FontSize(font).FontWeight(500).TextColor(white).SingleLine()
			})
		}
		if v.Stat.Like > 0 {
			pill(func() {
				ui.Icon(c, iconHeart).Size(10, 10).TextColor(ui.RGBA(255, 255, 255, 0.9))
				ui.Text(c, tl(biliCount(v.Stat.Like))).FontSize(font).FontWeight(500).TextColor(white).SingleLine()
			})
		}
		ui.Spacer(c)
		if v.Duration > 0 {
			pill(func() {
				ui.Text(c, tl(biliClock(v.Duration))).FontSize(font).FontWeight(600).TextColor(white).SingleLine()
			})
		}
	})
}

func biliUPBadge(c *ui.Context) {
	ui.Box(c).Padding(1, 4).Radius(3).Border(1, pal.faint.Alpha(0.45)).Center().Children(func() {
		ui.Text(c, "UP").FontSize(9).FontWeight(700).TextColor(pal.faint).SingleLine()
	})
}

func (a *app) biliAvatar(c *ui.Context, b *biliApp, url, name string, size float32) {
	ui.Box(c).Size(size, size).Shrink(0).Radius(size / 2).Clip().Background(pal.press).Center().Children(func() {
		if b != nil && b.img != nil && url != "" {
			if bmp := b.img.getSized(bili.ResizeImageURL(url, 160, 160), avatarEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
				return
			}
		}
		ch := "?"
		if r := []rune(strings.TrimSpace(name)); len(r) > 0 {
			ch = strings.ToUpper(string(r[0]))
		}
		ui.Text(c, tl(ch)).FontSize(size * 0.42).FontWeight(600).TextColor(pal.muted)
	})
}

func biliCount(n int64) string {
	if n < 0 {
		n = 0
	}
	if uiEnglish.Load() {
		return countEnglish(n)
	}
	if n >= 100000000 {
		return fmt.Sprintf("%.1f亿", float64(n)/1e8)
	}
	if n >= 10000 {
		return fmt.Sprintf("%.1f万", float64(n)/1e4)
	}
	return fmt.Sprint(n)
}

func biliClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d / time.Second)
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, (sec%3600)/60, sec%60)
	}
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}
