package app

import (
	"fmt"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/tvbox"
)

const tvFilterRowsFolded = 2

// tvView renders MyTV: the floating glass dock, the top bar with the brand,
// site selector and search, and the active root or pushed page.
func (a *app) tvView(c *ui.Context) {
	t := a.ensureTV()
	a.tvEnsureActiveLoaded()
	if t.loaded != nil {
		a.tvStartCompanionUI()
	}

	_, winH := a.roomSize(c)
	playing := a.tvPlaying() || a.tvLivePlaying()
	root := ui.Box(c.Key("tv-root")).Fill()
	if tp := t.player; tp != nil && a.tvPlaying() {
		a.coverMenu(root, t.img, tp.vod.CoverURL, "MyTV", tp.vod.Title, tp.vod.ID)
	}
	root.Children(func() {
		a.mainVideo.background(c, pal.bg)
		if a.theater && playing {
			ui.Row(c.Key("tv-theater-row")).Fill().AlignItems(ui.Stretch).Children(func() {
				a.tvPlayerView(c, t)
			})
			a.tvDock(c, t, winH) // at the left edge (#890)
			a.tvCompanionDialogOverlay(c, t)
			a.tvPanLoginOverlay(c, t)
			return
		}
		a.tvDock(c, t, winH)
		a.topRight(c)
		ui.Column(c.Key("tv-shell")).Fill().Children(func() {
			a.tvTopBar(c, t)
			ui.Column(c.Key("tv-main-body")).Grow(1).MinHeight(0).PaddingStart(a.pageLeft()).Children(func() {
				if top := t.top(); top != nil {
					if top.kind == tvPageSearch {
						a.tvSearchView(c, t, top.search)
					} else {
						a.tvPlayerView(c, t)
					}
					return
				}
				if t.root.needsConfig() {
					if t.loaded == nil {
						a.tvConfigState(c, t)
						return
					}
					a.tvDiagBanner(c, t)
				}
				switch t.root {
				case tvRootDiscover:
					a.tvDiscoverView(c, t)
				case tvRootRemote:
					a.tvRemoteView(c, t)
				case tvRootLive:
					a.tvLiveView(c, t)
				case tvRootMine:
					a.tvMineView(c, t)
				default:
					a.tvVodView(c, t)
				}
			})
		})
		a.renderDockBackToTop(c)
		a.tvCompanionDialogOverlay(c, t)
		a.tvPanLoginOverlay(c, t)
	})
}

// tvCompanionDialogOverlay renders the top Android dialog pushed by T3
// spiders over /ui/events (e.g. netdisk QR-code login pickers and scannable
// QR codes); closing it uncovers the one it opened over.
func (a *app) tvCompanionDialogOverlay(c *ui.Context, t *tvApp) {
	if t == nil || t.topDialog() == nil {
		return
	}
	dlg := t.topDialog()
	d := dlg.d
	dlgID := d.ID
	_, winH := a.roomSize(c)
	open := true
	ui.DialogBase(c.Key("tv-comp-dlg"), &open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.48))
		panel.Width(420).MaxHeight(winH-80).Padding(20, 22).Gap(12).Radius(18).AlignItems(ui.Stretch).
			Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl("网盘扫码登录"))
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).FillWidth().Shrink(1).MinHeight(0).AlignItems(ui.Stretch).Gap(12).Background(ui.Transparent).Children(func() {
			title := strings.TrimSpace(d.Title)
			if title == "" {
				title = onOff(dlg.qr(), "扫码登录网盘", "网盘登录")
			}
			ui.Row(c.Key("tv-comp-dlg-hdr")).Justify(ui.SpaceBetween).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, tl(title)).FontSize(15).FontWeight(600).TextColor(pal.text)
				if iconButton(c.Key("tv-comp-dlg-x"), iconClose, 14, pal.muted, "关闭").Clicked() {
					a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "cancel"})
				}
			})
			if msg := strings.TrimSpace(d.Message); msg != "" {
				ui.Text(c, tl(msg)).FontSize(12.5).TextColor(pal.muted).LineHeight(1.4)
			}
			ui.Scroll(c.Key(fmt.Sprintf("tv-comp-dlg-scroll-%d", dlgID))).Shrink(1).MinHeight(0).TrackScroll(&dlg.scroll).Gap(10).Children(func() {
				if d.List != nil && len(d.List.Items) > 0 {
					ui.Column(c.Key("tv-comp-dlg-list")).Gap(8).AlignItems(ui.Stretch).Children(func() {
						for i, item := range d.List.Items {
							idx := i
							row := ui.ButtonBase(c.Key(fmt.Sprintf("tv-comp-item-%d", idx))).Row().
								Padding(10, 14).Radius(10).Background(pal.well).Border(1, pal.cardBorder).
								AlignItems(ui.Center).Justify(ui.SpaceBetween).Label(tl(item))
							row.Children(func() {
								ui.Text(c, tl(item)).FontSize(13).FontWeight(500).TextColor(pal.text).Shrink(1)
								switch d.List.Mode {
								case "multi":
									checked := idx < len(d.List.CheckedMulti) && d.List.CheckedMulti[idx]
									ui.Text(c, tl(onOff(checked, "☑", "☐"))).FontSize(13).TextColor(onOff(checked, pal.accent, pal.muted))
								case "single":
									checked := d.List.Checked == idx
									ui.Text(c, tl(onOff(checked, "●", "○"))).FontSize(13).TextColor(onOff(checked, pal.accent, pal.muted))
								default:
									ui.Text(c, tl("选择 →")).FontSize(12).TextColor(pal.accent)
								}
							})
							if row.Clicked() {
								a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "item", "index": idx})
							}
						}
					})
				}
				if d.Content != nil {
					bodyAlign := ui.Stretch
					if tvNodeHasImage(d.Content) {
						bodyAlign = ui.Center
					}
					ui.Column(c.Key("tv-comp-dlg-body")).FillWidth().Gap(8).AlignItems(bodyAlign).Children(func() {
						a.tvCompanionDialogNode(c, dlg, d.Content)
					})
					if dlg.qr() && t.compHint != "" {
						ui.Text(c, tl("打开"+tvScanApp(t.compHint)+"，扫一扫上面的二维码，在手机上确认登录")).
							FontSize(12.5).TextColor(pal.muted).LineHeight(1.4).TextAlign(ui.Center)
					}
					if tvDialogMentionsWebConfig(d.Content) {
						ui.Column(c.Key("tv-comp-webcfg-tip")).Gap(8).AlignItems(ui.Center).Padding(4, 0, 0, 0).Children(func() {
							ui.Text(c, tl("手机扫码无法直连本机 9978 端口，推荐直接使用内置网盘登录（自动同步 Cookie）。")).
								FontSize(12).TextColor(pal.muted).LineHeight(1.4).TextAlign(ui.Center)
							ui.Row(c.Key("tv-comp-webcfg-acts")).Gap(8).AlignItems(ui.Center).Children(func() {
								if tvPrimaryButton(c, "tv-comp-inapp-pan", "内置配置中心", 30) {
									a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "cancel"})
									a.tvOpenPanLogin("config")
								}
								if a.rrPill(c, "tv-comp-open-webcfg", "本机浏览器配置", false) {
									openExternalBrowser(a.tvPanConfigURL())
								}
							})
						})
					}
				}
			})
			if len(d.Buttons) > 0 {
				ui.Row(c.Key("tv-comp-dlg-btns")).Justify(ui.End).Gap(8).Shrink(0).Children(func() {
					for i, b := range d.Buttons {
						txt := strings.TrimSpace(b.Text)
						if txt == "" {
							continue
						}
						primary := b.Which == -1
						if a.rrPill(c, fmt.Sprintf("tv-comp-btn-%d", i), txt, primary) {
							a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "button", "which": b.Which})
						}
					}
				})
			}
		})
	})
	if !open {
		a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "cancel"})
	}
}

func tvNodeHasImage(n *tvbox.CompanionUINode) bool {
	if n == nil {
		return false
	}
	if n.Kind == "image" && n.PNG != "" {
		return true
	}
	for _, ch := range n.Children {
		if tvNodeHasImage(ch) {
			return true
		}
	}
	return false
}

func tvDialogMentionsWebConfig(n *tvbox.CompanionUINode) bool {
	if n == nil {
		return false
	}
	if strings.Contains(n.Text, "网页版配置中心") {
		return true
	}
	for _, ch := range n.Children {
		if tvDialogMentionsWebConfig(ch) {
			return true
		}
	}
	return false
}

func (a *app) tvCompanionDialogNode(c *ui.Context, dlg *tvCompDialog, n *tvbox.CompanionUINode) {
	if n == nil {
		return
	}
	dlgID := dlg.d.ID
	key := fmt.Sprintf("tv-comp-node-%d", n.ID)
	switch n.Kind {
	case "group":
		if n.Clickable {
			label := tvFirst(tvNodeText(n), "操作")
			btn := ui.ButtonBase(c.Key(key)).Padding(10, 14).Radius(10).Background(pal.well).
				Border(1, pal.cardBorder).FillWidth().Gap(6).AlignItems(ui.Center).Label(tl(label))
			if n.Axis == "h" {
				btn = btn.Row().Justify(ui.SpaceBetween)
			} else {
				btn = btn.Column().AlignItems(ui.Stretch)
			}
			btn.Children(func() {
				for _, ch := range n.Children {
					a.tvCompanionDialogNode(c, dlg, ch)
				}
			})
			if btn.Clicked() {
				a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "click", "view": n.ID})
			}
			return
		}
		if n.Axis == "h" {
			ui.Row(c.Key(key)).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				for _, ch := range n.Children {
					a.tvCompanionDialogNode(c, dlg, ch)
				}
			})
		} else {
			align := ui.Stretch
			if tvNodeHasImage(n) {
				align = ui.Center
			}
			ui.Column(c.Key(key)).FillWidth().Gap(6).AlignItems(align).Children(func() {
				for _, ch := range n.Children {
					a.tvCompanionDialogNode(c, dlg, ch)
				}
			})
		}
	case "grid":
		ui.Row(c.Key(key)).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			for _, ch := range n.Children {
				a.tvCompanionDialogNode(c, dlg, ch)
			}
		})
	case "image":
		if bmp := dlg.imgs[n.ID]; bmp != nil {
			renderImg := func() {
				ui.Box(c.Key(key + "-bg")).Padding(10).Radius(12).Background(ui.RGB(255, 255, 255)).Children(func() {
					ui.Image(c, bmp).Width(200).Height(200).Fit(ui.Contain)
				})
			}
			if n.Clickable {
				btn := ui.ButtonBase(c.Key(key)).Center().FocusRing(false).Label(tl("二维码"))
				btn.Children(renderImg)
				if btn.Clicked() {
					a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "click", "view": n.ID})
				}
			} else {
				renderImg()
			}
		}
	case "input":
		if dlg.inputs == nil {
			dlg.inputs = map[int]string{}
		}
		if dlg.handles == nil {
			dlg.handles = map[int]*ui.Handle{}
		}
		h := dlg.handles[n.ID]
		if h == nil {
			h = &ui.Handle{}
			dlg.handles[n.ID] = h
		}
		val := dlg.inputs[n.ID]
		_, in := tvFieldOpts(c, key, &val, h, tvFirst(strings.TrimSpace(n.Hint), "请输入内容"), n.Password)
		dlg.inputs[n.ID] = val
		if in.Submitted() {
			a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "submit", "view": n.ID})
		}
	case "select":
		if len(n.Options) > 0 {
			ui.Row(c.Key(key)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				for i, opt := range n.Options {
					idx := i
					if a.rrPill(c, fmt.Sprintf("%s-opt-%d", key, idx), opt, idx == n.Selected) {
						a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "select", "view": n.ID, "index": idx})
					}
				}
			})
		}
	case "button":
		txt := strings.TrimSpace(n.Text)
		if txt != "" && a.rrPill(c, key, txt, true) {
			a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "click", "view": n.ID})
		}
	case "check", "radio", "switch":
		txt := strings.TrimSpace(n.Text)
		if txt == "" {
			txt = "开关"
		}
		prefix := "☐ "
		if n.Kind == "radio" {
			prefix = onOff(n.Checked, "● ", "○ ")
		} else if n.Checked {
			prefix = "☑ "
		}
		if a.rrPill(c, key, prefix+txt, n.Checked) {
			a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "check", "view": n.ID, "checked": !n.Checked})
		}
	case "progress":
		label := "加载中…"
		if !n.Indeterminate && n.Max > 0 {
			label = fmt.Sprintf("%d / %d", n.Value, n.Max)
		}
		ui.Text(c, tl(label)).FontSize(12).TextColor(pal.muted).TextAlign(ui.Center)
	case "text":
		if txt := strings.TrimSpace(n.Text); txt != "" {
			if n.Clickable {
				if a.rrPill(c, key, txt, false) {
					a.tvSendCompanionInput(map[string]any{"dialog": dlgID, "type": "click", "view": n.ID})
				}
			} else if txt == "›" || txt == ">" {
				ui.Text(c, tl(txt)).FontSize(14).TextColor(pal.faint)
			} else if n.Bold {
				ui.Text(c, tl(txt)).FontSize(13.5).FontWeight(600).TextColor(pal.strong).LineHeight(1.35)
			} else if strings.HasPrefix(n.Text, "  ") {
				ui.Text(c, tl(txt)).FontSize(12).TextColor(pal.muted).LineHeight(1.35).Shrink(1)
			} else {
				ui.Text(c, tl(txt)).FontSize(13).TextColor(pal.text).LineHeight(1.4)
			}
		}
	default:
		for _, ch := range n.Children {
			a.tvCompanionDialogNode(c, dlg, ch)
		}
	}
}

func (a *app) tvDock(c *ui.Context, t *tvApp, winH float32) {
	items := []struct {
		key   string
		icon  *ui.SVG
		label string
		root  tvRootKind
	}{
		{"discover", iconCompass, "发现", tvRootDiscover},
		{"vod", iconGrid, "片库", tvRootVod},
		{"remote", iconFolder, "网盘", tvRootRemote},
		{"live", iconLive, "直播", tvRootLive},
		{"mine", iconUser, "我的", tvRootMine},
	}
	dock, look := a.dockFrame(c, "tv-dock", winH, len(items)+2, 2) // 历史, 片源 and their dividers
	dock.Children(func() {
		if dockRow(c, "tv-dock:hist", iconHistory, "历史", a.hubUI.open, pal.accent, look, "") {
			a.openHubHistory()
		}
		ui.Box(c.Key("tv-div-hist")).Height(1).Margin(2, 10).Background(pal.hairline)
		for _, it := range items {
			on := len(t.stack) == 0 && t.root == it.root
			if dockRow(c, "tv-dock:"+it.key, it.icon, it.label, on, pal.accent, look, "") {
				a.tvSelectRoot(it.root)
			}
		}
		ui.Box(c.Key("tv-div-subs")).Height(1).Margin(2, 10).Background(pal.hairline)
		if dockRow(c, "tv-dock:subs", iconLayers, "片源", t.subDialogOpen, pal.accent, look, "") {
			a.tvOpenSubDialog()
		}
	})
}

func (a *app) tvTopBar(c *ui.Context, t *tvApp) {
	ui.Row(c.Key("tv-topbar")).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(4).AlignItems(ui.Center).DragWindow().Children(func() {
		a.topLeft(c, "tv-top-left", func() {
			if top := t.top(); top != nil {
				if iconButton(c.Key("tv-back"), iconBack, 18, pal.muted, "返回").Clicked() {
					a.tvPop()
				}
				if top.title != "" {
					ui.Text(c, tl(top.title)).FontSize(15).FontWeight(600).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(240)
				}
				return
			}
			a.brandSwitcher(c)
			a.tvSitePill(c, t)
		})

		left, fieldW := a.searchField(c)
		focused := c.Focused(t.searchBox)
		field := ui.Row(c.Key("tv-search-field")).Absolute().Top(10).Left(left).Width(fieldW).Height(36).
			Radius(10).Padding(0, 4, 0, 14).Gap(6).AlignItems(ui.Center).
			Background(onOff(focused, pal.searchFocus, pal.searchTint)).
			Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).
			Shadow(0, 6, 18, -8, pal.searchShadow)
		t.searchFieldEl = field
		field.Children(func() {
			in := ui.TextInputBase(c.Key("tv-search"), &a.query).Bind(&t.searchBox).Grow(1).MinWidth(0).
				Placeholder(tl("搜索全站影视…")).FontSize(13.5).Label(tl("搜索影视"))
			if in.Submitted() {
				a.tvSearch(a.query)
			}
			if a.query != "" && iconButton(c.Key("tv-search-clear"), iconClose, 12, pal.muted, "清空搜索").Clicked() {
				a.query = ""
			}
			ui.Box(c).Width(1).Height(16).Background(pal.hairline)
			goBtn := ui.ButtonBase(c.Key("tv-go")).Height(30).PaddingX(12).Gap(5).Radius(7).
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
				a.tvSearch(a.query)
			}
		})
	})
}

// tvSitePill opens the site popover; it names the active site.
func (a *app) tvSitePill(c *ui.Context, t *tvApp) {
	sites := t.sites()
	if len(sites) == 0 {
		return
	}
	name := "选择站点"
	var badge string
	if s, ok := t.activeSite(); ok {
		name, badge = s.Name, s.Type.Label()
	}
	b := ui.ButtonBase(c.Key("tv-site-pill")).Row().Height(30).Padding(0, 8, 0, 11).Gap(6).Radius(15).
		AlignItems(ui.Center).FocusRing(false).Shrink(1).MinWidth(0).Label(tl("切换站点：" + name))
	b.Background(onOff(t.siteMenuOpen || b.Hovered(), pal.pillHoverBg, pal.pillBg)).
		Border(1, onOff(t.siteMenuOpen, pal.accent.Alpha(0.5), pal.pillBorder))
	if bd := b.Bounds(); bd.W > 0 {
		t.siteMenuX = bd.X
	}
	b.Children(func() {
		ui.Text(c, tl(name)).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(140)
		if badge != "" {
			tvProtoBadge(c, badge)
		}
		ui.Icon(c, iconChevronDown).Size(12, 12).TextColor(pal.muted)
	})
	if b.Clicked() {
		t.siteMenuOpen = !t.siteMenuOpen
	}
}

var (
	tvGreen = ui.Hex("#2fb36b")
	tvAmber = ui.Hex("#e0a21b")
	tvRed   = ui.Hex("#d9534f")
)

// tvLatencyLabel is a probed site's badge text and color: green under 200 ms,
// amber above, muted red when it did not answer.
func tvLatencyLabel(p tvbox.SiteProbe) (string, ui.Color) {
	switch {
	case !p.OK:
		return "超时", tvRed.Alpha(0.8)
	case p.LatencyMs < 200:
		return fmt.Sprintf("%d ms", p.LatencyMs), tvGreen
	}
	return fmt.Sprintf("%d ms", p.LatencyMs), tvAmber
}

func tvLatencyBadge(c *ui.Context, t *tvApp, siteKey string) {
	p, ok := t.probes[siteKey]
	if !ok {
		if t.probing {
			ui.Text(c, tl("测速中")).FontSize(10.5).TextColor(pal.faint).SingleLine()
		}
		return
	}
	label, col := tvLatencyLabel(p)
	ui.Row(c).Height(16).PaddingX(6).Radius(8).AlignItems(ui.Center).Background(col.Alpha(0.14)).Shrink(0).Children(func() {
		ui.Text(c, tl(label)).FontSize(10).FontWeight(700).TextColor(col).SingleLine()
	})
}

// tvProbeButton starts 一键测速 over the subscription's sites.
func (a *app) tvProbeButton(c *ui.Context, t *tvApp, key string) {
	if t.cine() == nil || len(t.sites()) == 0 {
		return
	}
	label := onOff(t.probing, fmt.Sprintf("测速中 %d/%d", len(t.probes), len(t.sites())), "一键测速")
	b := ui.ButtonBase(c.Key(key)).Row().Height(24).PaddingX(9).Gap(5).Radius(12).AlignItems(ui.Center).FocusRing(false).Label(tl("一键测速"))
	b.Background(onOff(b.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
		ui.Icon(c, iconSpark).Size(12, 12).TextColor(pal.accent)
		ui.Text(c, tl(label)).FontSize(11.5).FontWeight(600).TextColor(pal.text).SingleLine()
	})
	if b.Clicked() {
		a.tvProbeSites()
	}
}

func tvProtoBadge(c *ui.Context, label string) {
	ui.Row(c).Height(16).PaddingX(5).Radius(4).AlignItems(ui.Center).Background(pal.accent.Alpha(0.14)).Shrink(0).Children(func() {
		ui.Text(c, tl(label)).FontSize(9.5).FontWeight(700).TextColor(pal.accent).SingleLine()
	})
}

// tvSiteMenu is the site switcher popover, with the multi-repo depot picker.
func (a *app) tvSiteMenu(c *ui.Context) {
	t := a.tv
	if a.mode != modeTVBox || t == nil || !t.siteMenuOpen || t.loaded == nil {
		return
	}
	ui.Box(c.Key("tv-site-backdrop")).Absolute().Top(0).Left(0).Right(0).Bottom(0).ZIndex(70).
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown {
				t.siteMenuOpen = false
				return true
			}
			return false
		})
	_, winH := a.roomSize(c)
	ui.Column(c.Key("tv-site-menu")).Absolute().Top(50).Left(max(t.siteMenuX, 12)).Width(300).MaxHeight(winH-80).
		Padding(6).Gap(4).Radius(14).Background(pal.popover).Border(1, pal.popoverBd).
		Shadow(0, 14, 34, -6, pal.cardShadow).ZIndex(75).Children(func() {
		// tvSelectDepot drops t.loaded; the pills after the clicked one still
		// draw from this snapshot.
		if cfg := t.loaded; len(cfg.Depots) > 1 {
			ui.Text(c, tl("仓库")).FontSize(11.5).FontWeight(600).TextColor(pal.faint).Margin(6, 10, 2, 10)
			ui.Row(c).Wrap().Gap(6).Padding(2, 8, 6, 8).Children(func() {
				for i, d := range cfg.Depots {
					if a.rrPill(c, fmt.Sprintf("tv-depot-m:%d", i), tvFirst(d.Name, fmt.Sprintf("仓库 %d", i+1)), d.URL == cfg.ActiveDepot) {
						t.siteMenuOpen = false
						a.tvSelectDepot(d.URL)
					}
				}
			})
			ui.Box(c).Height(1).Margin(0, 8).Background(pal.hairline)
		}
		ui.Row(c.Key("tv-site-head")).Margin(4, 6, 0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl(fmt.Sprintf("站点 · %d", len(t.sites())))).FontSize(11.5).FontWeight(600).TextColor(pal.faint).Grow(1)
			a.tvProbeButton(c, t, "tv-site-probe")
		})
		ui.Scroll(c.Key("tv-site-scroll")).Shrink(1).MinHeight(0).TrackScroll(&t.siteScroll).Gap(2).Children(func() {
			for _, s := range t.sites() {
				active := s.Key == t.activeSiteKey
				b := ui.ButtonBase(c.Key("tv-site:" + s.Key)).Row().Height(36).PaddingX(10).Gap(8).Radius(9).
					AlignItems(ui.Center).FocusRing(false).Label(tl(s.Name))
				switch {
				case b.Hovered():
					b.Background(pal.hover)
				case active:
					b.Background(pal.press)
				}
				b.Children(func() {
					ui.Text(c, tl(s.Name)).FontSize(13).FontWeight(onOff(active, 700, 500)).
						TextColor(onOff(active, pal.strong, pal.text)).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					if !s.CanSearch() {
						ui.Text(c, tl("不可搜")).FontSize(10.5).TextColor(pal.faint).SingleLine()
					}
					tvLatencyBadge(c, t, s.Key)
					tvProtoBadge(c, s.Type.Label())
					ui.Box(c).Size(14, 14).Center().Children(func() {
						if active {
							ui.Icon(c, iconCheck).Size(14, 14).TextColor(pal.accent)
						}
					})
				})
				if b.Clicked() {
					a.tvSelectSite(s.Key)
				}
			}
		})
	})
}

// tvConfigState is what 片库 and 直播 show before a config is loaded: the
// onboarding card, the loading line, or the error.
func (a *app) tvConfigState(c *ui.Context, t *tvApp) {
	ui.Column(c.Key("tv-config-state")).Grow(1).Center().Padding(32).Children(func() {
		switch {
		case t.configLoading:
			ui.Text(c, tl("正在载入订阅「"+tvFirst(t.activeSub.Name, t.activeSub.URL)+"」…")).FontSize(13).TextColor(pal.faint)
		case t.configErr != "":
			ui.Column(c).Width(460).Padding(24, 26).Gap(12).Radius(16).AlignItems(ui.Center).
				Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
				ui.Text(c, tl("订阅载入失败")).FontSize(16).FontWeight(700).TextColor(pal.strong)
				ui.Text(c, tl(t.configErr)).FontSize(13).TextColor(pal.muted).TextAlign(ui.Center).MaxLines(4)
				ui.Row(c).Gap(10).Children(func() {
					if tvPrimaryButton(c, "tv-cfg-retry", "重试", 34) {
						a.tvRefreshConfig()
					}
					if ui.Button(c.Key("tv-cfg-manage"), tl("管理片源")).Clicked() {
						a.tvOpenSubDialog()
					}
				})
			})
		default:
			a.tvOnboarding(c, t)
		}
	})
}

// tvFormats is 支持哪些格式？: what a subscription address can be and
// what the desktop cannot run, folded until asked, as only someone holding an
// address from elsewhere needs it.
func (a *app) tvFormats(c *ui.Context, t *tvApp, key string) {
	ui.Column(c.Key(key)).Gap(8).AlignItems(ui.Stretch).Children(func() {
		b := ui.ButtonBase(c.Key(key + "-toggle")).Row().Gap(4).AlignSelf(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(tl("支持哪些格式？"))
		b.Children(func() {
			ui.Text(c, tl("支持哪些格式？")).FontSize(12).TextColor(onOff(b.Hovered(), pal.accent, pal.muted))
			ui.Icon(c, iconChevronDown).Size(11, 11).TextColor(pal.muted).Rotate(onOff(t.formatsOpen, float32(180), 0))
		})
		if b.Clicked() {
			t.formatsOpen = !t.formatsOpen
		}
		if !t.formatsOpen {
			return
		}
		ui.Row(c).Wrap().Gap(6).Children(func() {
			for _, s := range []string{"TVBox 订阅链接（JSON）", "alist-tvbox 的 /t4/{token} 地址", "CMS 接口（JSON / XML）", "M3U / TXT 直播源", "名称|接口地址，一行一个"} {
				tvTag(c, s, pal.text)
			}
		})
		for _, s := range []string{
			"安卓 JAR / 脚本站点（type 3）要先在「设置 → MyTV」装好安卓源引擎",
			"PG 订阅（/sub/pg）大多是安卓站点，装好安卓源引擎就能用；alist-tvbox 用户也可以用后台「系统配置 → T4 接口」里的 /t4/{token} 地址，不用装引擎",
		} {
			ui.Text(c, tl("· "+s)).FontSize(11.5).LineHeight(1.5).TextColor(pal.faint)
		}
	})
}

// tvOrDivider is a hairline with label in its middle, between two ways in.
func tvOrDivider(c *ui.Context, label string) {
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Height(1).Grow(1).Background(pal.hairline)
		ui.Text(c, tl(label)).FontSize(11.5).TextColor(pal.faint).SingleLine()
		ui.Box(c).Height(1).Grow(1).Background(pal.hairline)
	})
}

func (a *app) tvOnboarding(c *ui.Context, t *tvApp) {
	ui.Column(c.Key("tv-onboard")).Width(540).Padding(28, 30).Gap(14).Radius(20).AlignItems(ui.Stretch).
		Background(pal.raised).Border(1, pal.cardBorder).Shadow(0, 18, 44, -14, pal.cardShadow).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Image(c, tvboxLogo).Size(44, 44).Radius(11)
			ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl("先添加一个片源")).FontSize(18).FontWeight(700).TextColor(pal.strong)
				ui.Text(c, tl("MyTV 自己不带影片，添加片源后就能看片、搜索和看直播")).FontSize(12.5).TextColor(pal.muted)
			})
		})
		ui.Column(c.Key("tv-onboard-builtin")).Gap(10).Padding(16, 18).Radius(14).AlignItems(ui.Stretch).
			Background(pal.accent.Alpha(0.08)).Border(1, pal.accent.Alpha(0.28)).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl("第一次用？一键就好")).FontSize(14).FontWeight(700).TextColor(pal.strong)
				tvProtoBadge(c, "推荐")
			})
			ui.Text(c, tl("内置 11 个影视站（电影天堂、非凡、360、无尽、爱奇艺、猫眼等），不用找订阅地址")).FontSize(12).LineHeight(1.45).TextColor(pal.muted)
			if tvPrimaryButton(c, "tv-onboard-cineflow", onOff(t.subSubmitting, "接入中…", "一键接入内置片源"), 38) && !t.subSubmitting {
				a.tvUseBuiltinCineFlow()
			}
		})
		tvOrDivider(c, "或者，我有订阅地址")
		a.tvSubForm(c, t, "tv-onboard", "添加", &t.onboardBoxes)
		a.tvFormats(c, t, "tv-onboard-formats")
	})
}

// tvSubForm is the name + URL inputs and submit button of the onboarding card
// and of 片源管理, each with its own boxes: they share the typed draft, and
// both show when the dialog opens over an empty 片库.
func (a *app) tvSubForm(c *ui.Context, t *tvApp, key, submit string, boxes *tvSubBoxes) {
	ui.Column(c.Key(key + "-form")).Gap(8).AlignItems(ui.Stretch).Children(func() {
		tvField(c, key+"-name", &t.subName, &boxes.name, "名称（可选）")
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			focused := c.Focused(boxes.url)
			ui.Row(c.Key(key+"-url-box")).Grow(1).MinWidth(0).MinHeight(36).Radius(10).Padding(9, 12).
				Background(onOff(focused, pal.searchFocus, pal.searchTint)).
				Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
				const ph = "粘贴订阅链接（http:// 或 https:// 开头），也可以粘贴整段配置"
				ui.TextAreaBase(c.Key(key+"-url"), &t.subURL).Bind(&boxes.url).Grow(1).MinWidth(0).MaxHeight(110).
					Placeholder(tl(ph)).FontSize(13).Label(tl(ph))
			})
			label := onOff(t.subSubmitting, "导入中…", submit)
			if tvPrimaryButton(c, key+"-submit", label, 36) && !t.subSubmitting {
				a.tvAddSubscriptionOrTextWithUA(t.subName, t.subURL, t.subUA)
			}
		})
		tvField(c, key+"-ua", &t.subUA, &boxes.ua, "自定义 User-Agent（可选，直播源需要时填写）")
		if t.subErr != "" {
			ui.Text(c, tl(t.subErr)).FontSize(12).TextColor(tvErrColor).MaxLines(3)
		}
	})
}

func tvField(c *ui.Context, key string, value *string, h *ui.Handle, placeholder string) ui.Element {
	row, _ := tvFieldOpts(c, key, value, h, placeholder, false)
	return row
}

// tvFieldOpts is tvField, masked when secret, also giving the input itself.
func tvFieldOpts(c *ui.Context, key string, value *string, h *ui.Handle, placeholder string, secret bool) (row, in ui.Element) {
	focused := c.Focused(*h)
	row = ui.Row(c.Key(key+"-box")).Height(36).Radius(10).PaddingX(12).AlignItems(ui.Center).MinWidth(0).
		Background(onOff(focused, pal.searchFocus, pal.searchTint)).
		Border(1, onOff(focused, pal.focusBorder, pal.searchBorder))
	row.Children(func() {
		in = ui.TextInputBase(c.Key(key), value).Bind(h).Grow(1).MinWidth(0).Placeholder(tl(placeholder)).FontSize(13).Label(tl(placeholder))
		if secret {
			in.Password()
		}
	})
	return row, in
}

var iconInfo = strokeIcon(`<circle cx="12" cy="12" r="9"/><path d="M12 16v-4"/><circle cx="12" cy="8.2" r=".6" fill="currentColor"/>`)

func (a *app) tvDiagBanner(c *ui.Context, t *tvApp) {
	d := t.loaded.Diag
	if t.diagDismissed || (d.SkippedType3 == 0 && d.Hint == "") {
		return
	}
	msg := d.Hint
	if msg == "" {
		msg = fmt.Sprintf("有 %d 个安卓站点（JAR / 脚本，type 3）暂时用不了，装好安卓源引擎就能用", d.SkippedType3)
	}
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	ui.Row(c.Key("tv-diag")).Margin(8, inset+barGutter, 0, inset).Padding(8, 8, 8, 14).Gap(10).Radius(12).AlignItems(ui.Center).
		Background(pal.accent.Alpha(0.08)).Border(1, pal.accent.Alpha(0.24)).Children(func() {
		ui.Icon(c, iconInfo).Size(15, 15).TextColor(pal.accent)
		ui.Text(c, tl(msg)).FontSize(12.5).TextColor(pal.text).MaxLines(3).Grow(1).Shrink(1).MinWidth(0)
		if cs := t.companion(); d.SkippedType3 > 0 && cs != nil && a.rrPill(c, "tv-diag-t3", "安装安卓源引擎", false) {
			if !compReady(cs.CompanionStatus()) {
				a.tvInstallCompanion("")
			}
			a.openTVEngineSettings()
		}
		if iconButton(c.Key("tv-diag-close"), iconClose, 12, pal.muted, "不再提示").Clicked() {
			t.diagDismissed = true
		}
	})
}

// --- 片库 ---

func (a *app) tvVodView(c *ui.Context, t *tvApp) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	if len(t.sites()) == 0 {
		a.tvEmpty(c, "这个订阅没有桌面端可用的点播站点", "可以去「直播」看看，或在片源管理里换一个仓库")
		return
	}
	if t.homeErr != "" && !t.homeLoaded {
		ui.Column(c.Key("tv-home-err")).Padding(16, inset+barGutter, 12, inset).Children(func() {
			a.rrErrorBanner(c, "tv-home", t.homeErr, a.tvLoadHome)
		})
		return
	}
	if !t.homeLoaded {
		a.tvEmpty(c, "正在载入站点首页…", "")
		return
	}
	ui.ScrollHorizontal(c.Key("tv-cats")).Height(34+barGutter).Padding(10, inset+barGutter, barGutter, inset).Gap(6).AlignItems(ui.Center).Children(func() {
		if len(t.homeItems) > 0 && a.rrPill(c, "tv-cat:", "推荐", t.catID == "") {
			a.tvSelectCategory("")
		}
		for _, cat := range t.categories {
			if a.rrPill(c, "tv-cat:"+cat.ID, cat.Name, cat.ID == t.catID) {
				a.tvSelectCategory(cat.ID)
			}
		}
	})
	if len(t.folders) > 0 {
		a.tvFolderCrumbs(c, t, inset)
		a.tvVodGrid(c, t, "folder:"+t.listTID(), t.vodList, &t.vodList.list, "这个文件夹是空的", func() { a.tvLoadCategory(false) }, func() { a.tvLoadCategory(len(t.vodList.items) == 0) })
		return
	}
	if cat, ok := t.activeCategory(); ok && len(cat.Filters) > 0 {
		a.tvFilterRows(c, t, cat, inset)
	}
	if t.catID == "" {
		a.tvVodGrid(c, t, "home", &tvVodList{items: t.homeItems, loaded: true}, &t.vodList.list, "站点首页没有推荐内容", nil, nil)
		return
	}
	a.tvVodGrid(c, t, "cat:"+t.catID, t.vodList, &t.vodList.list, "这个分类下暂无影片", func() { a.tvLoadCategory(false) }, func() { a.tvLoadCategory(len(t.vodList.items) == 0) })
}

// tvFolderCrumbs is the path of the folders opened in 片库: 上一级, then the
// category and each folder, every one but the last going back to it.
func (a *app) tvFolderCrumbs(c *ui.Context, t *tvApp, inset float32) {
	ui.ScrollHorizontal(c.Key("tv-folder-crumbs")).Height(30+barGutter).Padding(2, inset+barGutter, barGutter, inset).Gap(2).AlignItems(ui.Center).Children(func() {
		if a.rrPill(c, "tv-folder-up", "‹ 上一级", false) {
			a.tvFolderUp(len(t.folders) - 1)
		}
		ui.Box(c).Width(6)
		crumb := func(key, label string, n int, last bool) {
			b := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(8).Radius(7).Center().FocusRing(false).Label(tl(label))
			b.Background(onOff(b.Hovered() && !last, pal.hover, ui.Transparent)).Children(func() {
				ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(last, 700, 500)).TextColor(onOff(last, pal.strong, pal.muted)).SingleLine().MaxWidth(220)
			})
			if b.Clicked() && !last {
				a.tvFolderUp(n)
			}
		}
		root := "推荐"
		if cat, ok := t.activeCategory(); ok {
			root = cat.Name
		}
		crumb("tv-folder:root", root, 0, false)
		for i, f := range t.folders {
			ui.Text(c, "›").FontSize(13).TextColor(pal.faint)
			crumb(fmt.Sprintf("tv-folder:%d", i), tvFirst(f.Title, f.ID), i+1, i == len(t.folders)-1)
		}
	})
}

func (a *app) tvFilterRows(c *ui.Context, t *tvApp, cat tvbox.Category, inset float32) {
	rows := cat.Filters
	folded := len(rows) > tvFilterRowsFolded && !t.filtersOpen
	if folded {
		rows = rows[:tvFilterRowsFolded]
	}
	ui.Column(c.Key("tv-filters")).Padding(4, inset+barGutter, 6, inset).Gap(4).Children(func() {
		for ri, f := range rows {
			sel, chosen := t.filterSel[f.Key]
			ui.Row(c.Key(fmt.Sprintf("tv-frow:%d:%s", ri, f.Key))).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(f.Name)).FontSize(12).FontWeight(600).TextColor(pal.faint).Width(44).SingleLine()
				ui.ScrollHorizontal(c.Key("tv-fopts:"+f.Key)).Grow(1).Height(28+barGutter).Padding(0, 0, barGutter, 0).Gap(4).AlignItems(ui.Center).Children(func() {
					for oi, o := range f.Options {
						on := (chosen && o.Value == sel) || (!chosen && oi == 0)
						if tvFilterChip(c, fmt.Sprintf("tv-fopt:%s:%d", f.Key, oi), o.Name, on) {
							a.tvSelectFilter(f.Key, o.Value)
						}
					}
				})
			})
		}
		if len(cat.Filters) > tvFilterRowsFolded {
			b := ui.ButtonBase(c.Key("tv-filters-more")).Height(24).PaddingX(8).Gap(4).Radius(6).AlignSelf(ui.Start).
				AlignItems(ui.Center).FocusRing(false).Label(tl(onOff(t.filtersOpen, "收起筛选", "更多筛选")))
			b.Background(onOff(b.Hovered(), pal.hover, ui.Transparent)).Children(func() {
				ui.Text(c, tl(onOff(t.filtersOpen, "收起筛选", fmt.Sprintf("更多筛选 (%d)", len(cat.Filters)-tvFilterRowsFolded)))).FontSize(11.5).TextColor(pal.muted)
				ui.Icon(c, iconChevronDown).Size(11, 11).TextColor(pal.muted).Rotate(onOff(t.filtersOpen, float32(180), 0))
			})
			if b.Clicked() {
				t.filtersOpen = !t.filtersOpen
			}
		}
	})
}

func tvFilterChip(c *ui.Context, key, label string, on bool) bool {
	b := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(10).Radius(7).Center().FocusRing(false).Label(tl(label))
	switch {
	case on:
		b.Background(pal.accent.Alpha(0.14))
	case b.Hovered():
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(on, 600, 400)).TextColor(onOff(on, pal.accent, pal.muted)).SingleLine()
	})
	return b.Clicked()
}

func (a *app) tvEmpty(c *ui.Context, title, desc string) {
	ui.Column(c.Key("tv-empty")).Grow(1).Center().Padding(32).Gap(8).Children(func() {
		ui.Text(c, tl(title)).FontSize(14).FontWeight(600).TextColor(pal.muted).TextAlign(ui.Center)
		if desc != "" {
			ui.Text(c, tl(desc)).FontSize(12.5).TextColor(pal.faint).TextAlign(ui.Center)
		}
	})
}

// tvVodGrid is the responsive 2:3 poster grid, loading more near its end.
// list is the grid's scroll state, kept where it outlives the frame: the
// wheel moves it between frames.
func (a *app) tvVodGrid(c *ui.Context, t *tvApp, key string, l *tvVodList, list *ui.ListState, emptyText string, onMore, onRetry func()) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	if l.err != "" && len(l.items) == 0 {
		ui.Column(c.Key("tv-grid-err:"+key)).Padding(18, inset+barGutter, 32, inset).Gap(10).AlignItems(ui.Center).Children(func() {
			a.rrErrorBanner(c, "tv-"+key, l.err, onRetry)
			if t != nil && t.quarkAuth() != nil {
				prov := tvDetectPanProvider(l.err)
				switch {
				case prov == "config":
					if tvPrimaryButton(c, "tv-grid-pan-cfg:"+key, "打开内置配置中心", 32) {
						a.tvOpenPanConfigOrInteractive(tvDetectPanApp(l.err), nil)
					}
				case prov != "":
					p := tvPanProviderByID(prov)
					if tvPrimaryButton(c, "tv-grid-pan:"+key, "登录"+p.name, 32) {
						a.tvOpenPanLogin(prov)
					}
				case tvNeedsNetdiskLogin(l.err):
					if tvPrimaryButton(c, "tv-grid-pan-cfg:"+key, "打开内置配置中心", 32) {
						a.tvOpenPanConfigOrInteractive(tvDetectPanApp(l.err), nil)
					}
				}
			}
		})
		return
	}
	cols := a.rrPosterCols(winW, inset)
	nRows := (len(l.items) + cols - 1) / cols
	list.KeepOffset = true
	list.Key = func(row int) any {
		if row == nRows {
			return "tv-grid-foot"
		}
		return fmt.Sprintf("%d:%d", cols, row)
	}
	a.registerBackToTopList(list)
	ui.List(c.Key("tv-grid:"+key), list, nRows+1, func(row int) {
		if row >= nRows-2 && l.hasMore && !l.loading && l.err == "" && onMore != nil {
			onMore()
		}
		if row == nRows {
			ui.Column(c.Key("tv-grid-foot")).Padding(18, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if l.err != "" {
					var deferred func()
					if onRetry != nil {
						deferred = func() { a.post(onRetry) }
					}
					a.rrErrorBanner(c, "tv-"+key, l.err, deferred)
					return
				}
				txt := ""
				switch {
				case l.loading:
					txt = "载入中…"
				case l.loaded && len(l.items) == 0:
					txt = emptyText
				case l.loaded && !l.hasMore && len(l.items) > 0:
					txt = "没有更多了"
				}
				if txt != "" {
					ui.Text(c, tl(txt)).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		ui.Row(c).Padding(0, inset+barGutter, 24, inset).Gap(rrPosterGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				if idx := row*cols + j; idx < len(l.items) {
					v := l.items[idx]
					a.tvVodCard(c.Key(fmt.Sprintf("%d:%s", idx, tvVodKey(v))), t, v, false).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(12, 0, 0, 0)
}

// tvVodCard is one 2:3 poster with its remarks badge, title and meta; with
// siteBadge it names the site, as search mixes them.
func (a *app) tvVodCard(c *ui.Context, t *tvApp, v tvbox.Vod, siteBadge bool) ui.Element {
	wrap := ui.Column(c).AlignItems(ui.Stretch)
	wrap.Children(func() { a.tvVodCardBody(c, t, v, siteBadge) })
	return wrap
}

func (a *app) tvVodCardBody(c *ui.Context, t *tvApp, v tvbox.Vod, siteBadge bool) {
	a.tvPosterButton(c, t, tvPoster{
		title: v.Title, cover: v.CoverURL, badge: onOff(siteBadge, v.SiteName, ""),
		remarks: v.Remarks, score: v.Score, meta: tvJoin(v.Year, v.Area, v.TypeName, onOff(siteBadge, "", v.SiteName)),
	}, func() { a.tvOpenVod(v) })
}

// --- 聚合搜索 ---

func (a *app) tvSearchView(c *ui.Context, t *tvApp, s *tvSearchState) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	hits := s.allHits()
	n := 0
	for _, h := range hits {
		n += len(h.Items)
	}
	ui.Row(c.Key("tv-search-head")).Padding(10, inset+barGutter, 4, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Row(c.Key("tv-search-mode")).Height(30).Padding(3).Gap(2).Radius(15).AlignItems(ui.Center).Background(pal.pillBg).Border(1, pal.pillBorder).Shrink(0).Children(func() {
			for _, m := range []struct {
				label  string
				merged bool
			}{{"同片归并", true}, {"按站查看", false}} {
				on := s.mergedMode == m.merged
				b := ui.ButtonBase(c.Key("tv-smode:" + m.label)).Height(24).PaddingX(11).Radius(12).Center().FocusRing(false).Label(tl(m.label))
				b.Background(onOff(on, pal.accent, onOff(b.Hovered(), pal.hover, ui.Transparent))).Children(func() {
					ui.Text(c, tl(m.label)).FontSize(12).FontWeight(onOff(on, 700, 500)).TextColor(onOff(on, white, pal.muted)).SingleLine()
				})
				if b.Clicked() && !on {
					s.mergedMode, s.list = m.merged, ui.ListState{}
				}
			}
		})
		if s.mergedMode {
			ui.Text(c, tl(fmt.Sprintf("%d 部影片 · %d 个片源结果", len(s.merged()), n))).FontSize(12.5).TextColor(pal.muted).SingleLine().Grow(1)
		} else {
			ui.ScrollHorizontal(c.Key("tv-search-sites")).Grow(1).Height(32+barGutter).Padding(0, 0, barGutter, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				if a.rrPill(c, "tv-ss:", fmt.Sprintf("全部 %d", n), s.site == "") {
					s.site, s.list = "", ui.ListState{}
				}
				for _, h := range hits {
					if a.rrPill(c, "tv-ss:"+h.SiteKey, fmt.Sprintf("%s %d", tvFirst(h.SiteName, h.SiteKey), len(h.Items)), s.site == h.SiteKey) {
						s.site, s.list = h.SiteKey, ui.ListState{}
					}
				}
			})
		}
		if s.running {
			ui.Text(c, tl(fmt.Sprintf("正在搜索 %d 个片源… %d/%d", s.total, s.done, s.total))).FontSize(12).TextColor(pal.faint).SingleLine()
		}
	})
	if s.total == 0 {
		a.tvNoSources(c, "还没有可搜索的片源", "导入 TVBox 订阅或连接 OpenList / WebDAV 网盘后，就能在这里全网搜片")
		return
	}
	if s.mergedMode {
		a.tvMergedGrid(c, t, s)
		return
	}
	items := s.items()
	a.tvVodGridMixed(c, t, &tvVodList{items: items, loaded: !s.running, loading: s.running && len(items) == 0}, &s.list)
}

// tvNoSources is the empty state pointing at the two ways to add a source.
func (a *app) tvNoSources(c *ui.Context, title, desc string) {
	t := a.ensureTV()
	ui.Column(c.Key("tv-no-sources")).Grow(1).Center().Padding(32).Gap(10).Children(func() {
		ui.Text(c, tl(title)).FontSize(14).FontWeight(600).TextColor(pal.muted).TextAlign(ui.Center)
		ui.Text(c, tl(desc)).FontSize(12.5).TextColor(pal.faint).TextAlign(ui.Center).MaxWidth(460)
		ui.Row(c).Gap(10).Margin(4, 0, 0, 0).Children(func() {
			if tvPrimaryButton(c, "tv-ns-cineflow", onOff(t.subSubmitting, "接入中…", "一键接入内置片源"), 32) && !t.subSubmitting {
				a.tvUseBuiltinCineFlow()
			}
			if a.rrPill(c, "tv-ns-sub", "添加订阅", false) {
				a.tvOpenSubDialog()
			}
			if a.rrPill(c, "tv-ns-remote", "连接网盘", false) {
				a.tvOpenRemoteDialog()
			}
		})
	})
}

// tvMergedGrid is 同片归并: one poster per title, badged with its source count.
func (a *app) tvMergedGrid(c *ui.Context, t *tvApp, s *tvSearchState) {
	ms := s.merged()
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	cols := a.rrPosterCols(winW, inset)
	nRows := (len(ms) + cols - 1) / cols
	s.list.KeepOffset = true
	a.registerBackToTopList(&s.list)
	ui.List(c.Key("tv-merged-grid"), &s.list, nRows+1, func(row int) {
		if row == nRows {
			ui.Column(c.Key("tv-merged-foot")).Padding(18, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				switch {
				case s.running && len(ms) == 0:
					ui.Text(c, tl("搜索中…")).FontSize(12.5).TextColor(pal.faint)
				case !s.running && len(ms) == 0:
					ui.Text(c, tl("没有找到相关影片")).FontSize(12.5).TextColor(pal.faint)
					a.tvSearchHistory(c, t, s.query)
				}
			})
			return
		}
		ui.Row(c).Padding(0, inset+barGutter, 24, inset).Gap(rrPosterGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				if idx := row*cols + j; idx < len(ms) {
					a.tvMergedCard(c.Key(fmt.Sprintf("m%d:%s", idx, ms[idx].Key)), t, ms[idx]).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(8, 0, 0, 0)
}

func (a *app) tvMergedCard(c *ui.Context, t *tvApp, m tvbox.MergedVod) ui.Element {
	badge := fmt.Sprintf("%d 个片源", len(m.Hits))
	if len(m.Hits) == 1 {
		badge = m.Hits[0].SiteName
	}
	wrap := ui.Column(c).AlignItems(ui.Stretch)
	wrap.Children(func() {
		a.tvPosterButton(c, t, tvPoster{
			title: m.Title, cover: m.CoverURL, badge: badge, multi: len(m.Hits) > 1,
			remarks: m.Remarks, score: m.Score, meta: tvJoin(m.Year, m.Area),
		}, func() { a.tvOpenMergedVod(m) })
	})
	return wrap
}

// tvPoster is what one 2:3 poster card shows.
type tvPoster struct {
	title, cover   string
	badge          string // top-left: the site, or N 个片源
	multi          bool   // badge counts sources: violet
	remarks, score string
	meta           string
}

// tvPosterButton is the 2:3 poster card of search, 发现 and merged results.
func (a *app) tvPosterButton(c *ui.Context, t *tvApp, p tvPoster, onClick func()) {
	btn := ui.ButtonBase(c.Key("open")).Column().AlignItems(ui.Stretch).Justify(ui.Start).Gap(8).FocusRing(false).Label(tl(p.title))
	hovered := btn.Hovered()
	btn.Children(func() {
		cover := ui.Box(c).AspectRatio(2.0/3.0).Radius(10).Clip().Background(pal.well).
			Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder)).
			AnimatePose(ui.Pose{Y: onOff(hovered, float32(-2), 0)}, ui.Snappy)
		if hovered {
			cover.Shadow(0, 10, 24, -8, pal.cardShadow)
		}
		cover.Children(func() {
			if t.img != nil && p.cover != "" {
				if bmp := t.img.getSized(p.cover, coverEdge); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
			} else {
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Children(func() {
					ui.Icon(c, iconDrama).Size(26, 26).TextColor(pal.faint)
				})
			}
			if p.badge != "" {
				bg := onOff(p.multi, tvViolet, pal.accent.Alpha(0.9))
				ui.Box(c).Absolute().Top(6).Left(6).Padding(2, 7).Radius(5).Background(bg).Children(func() {
					ui.Text(c, tl(p.badge)).FontSize(10).FontWeight(700).TextColor(white).SingleLine().MaxWidth(110)
				})
			}
			if rrHasScore(p.score) && strings.TrimSpace(p.remarks) == "" {
				ui.Box(c).Absolute().Top(6).Right(6).Padding(2, 6).Radius(5).Background(ui.RGBA(0, 0, 0, 0.62)).Children(func() {
					ui.Text(c, tl("★ "+p.score)).FontSize(10.5).FontWeight(700).TextColor(ui.Hex("#ffd166")).SingleLine()
				})
			}
			if r := strings.TrimSpace(p.remarks); r != "" {
				ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(24, 8, 7, 8).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.78), 180).Children(func() {
					ui.Text(c, tl(r)).FontSize(11).FontWeight(600).TextColor(white).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					if rrHasScore(p.score) {
						ui.Text(c, tl(p.score)).FontSize(12).FontWeight(700).TextColor(ui.Hex("#ffd166")).SingleLine()
					}
				})
			}
		})
		ui.Box(c).MinHeight(38).Children(func() {
			ui.Text(c, tl(p.title)).FontSize(13.5).FontWeight(600).LineHeight(1.38).TextColor(onOff(hovered, pal.accent, pal.text)).MaxLines(2)
		})
		if p.meta != "" {
			ui.Text(c, tl(p.meta)).FontSize(11.5).TextColor(pal.faint).SingleLine()
		}
	})
	// A long press searches every source for the title; the
	// click that ends a long press opens nothing.
	clicked := btn.Clicked()
	id := p.title + "\x00" + p.cover
	if lp := &t.posterPress; btn.Pressed() {
		if lp.id != id {
			*lp = tvLongPress{id: id, since: c.Now()}
		}
		if !lp.fired {
			remaining := tvLongPressDelay - c.Now().Sub(lp.since)
			if remaining <= 0 {
				lp.fired = true
				a.tvSearch(p.title)
			} else {
				c.After(remaining)
			}
		}
	} else if lp.id == id {
		if lp.fired {
			clicked = false
		}
		*lp = tvLongPress{}
	}
	if clicked {
		onClick()
	}
	if strings.TrimSpace(p.cover) != "" {
		btn.ContextMenu(func(m *ui.Menu) {
			if m.Item(tl("搜索同名影片")).Chosen() {
				a.tvSearch(p.title)
			}
			if m.Item(tl("下载封面")).Chosen() {
				a.downloadCover(p.cover, "MyTV", p.title, "", t.img.fetch)
			}
		})
	} else if btn.RightClicked() {
		a.tvSearch(p.title)
	}
}

// tvLongPress tracks the one poster the mouse holds down.
type tvLongPress struct {
	id    string
	since time.Time
	fired bool
}

const tvLongPressDelay = 500 * time.Millisecond

var tvViolet = ui.Hex("#7c5cff")

// tvVodGridMixed is tvVodGrid for search, its cards tagged with their site.
func (a *app) tvVodGridMixed(c *ui.Context, t *tvApp, l *tvVodList, list *ui.ListState) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	cols := a.rrPosterCols(winW, inset)
	nRows := (len(l.items) + cols - 1) / cols
	list.KeepOffset = true
	a.registerBackToTopList(list)
	ui.List(c.Key("tv-search-grid"), list, nRows+1, func(row int) {
		if row == nRows {
			ui.Column(c.Key("tv-search-foot")).Padding(18, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				switch {
				case l.loading:
					ui.Text(c, tl("搜索中…")).FontSize(12.5).TextColor(pal.faint)
				case l.loaded && len(l.items) == 0:
					ui.Text(c, tl("没有找到相关影片")).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		ui.Row(c).Padding(0, inset+barGutter, 24, inset).Gap(rrPosterGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				if idx := row*cols + j; idx < len(l.items) {
					v := l.items[idx]
					a.tvVodCard(c.Key(fmt.Sprintf("s%d:%s", idx, tvVodKey(v))), t, v, true).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(8, 0, 0, 0)
}

// --- 发现 ---

var (
	iconFolder = strokeIcon(`<path d="M3 7.5A2.5 2.5 0 0 1 5.5 5H9l2 2.5h7.5A2.5 2.5 0 0 1 21 10v7.5a2.5 2.5 0 0 1-2.5 2.5h-13A2.5 2.5 0 0 1 3 17.5z"/>`)
	iconFilm   = strokeIcon(`<rect x="3" y="5" width="18" height="14" rx="2.5"/><path d="M10 9.5v5l4.5-2.5z"/>`)
)

func tvDiscoverSource(src string) string {
	if strings.EqualFold(src, "tmdb") {
		return "TMDB"
	}
	return "豆瓣"
}

func (a *app) tvDiscoverView(c *ui.Context, t *tvApp) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	if !t.hasSources() && !t.discHintGone {
		ui.Row(c.Key("tv-disc-hint")).Margin(8, inset+barGutter, 0, inset).Padding(7, 8, 7, 14).Gap(10).Radius(12).AlignItems(ui.Center).
			Background(pal.accent.Alpha(0.08)).Border(1, pal.accent.Alpha(0.24)).Children(func() {
			ui.Icon(c, iconInfo).Size(15, 15).TextColor(pal.accent)
			ui.Text(c, tl("还没有片源，现在只能浏览片单。添加片源后，点海报就能直接播放")).FontSize(12.5).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			if tvPrimaryButton(c, "tv-disc-hint-sub", onOff(t.subSubmitting, "接入中…", "一键接入内置片源"), 28) && !t.subSubmitting {
				a.tvUseBuiltinCineFlow()
			}
			if a.rrPill(c, "tv-disc-hint-more", "其他方式", false) {
				a.tvOpenSubDialog()
			}
			if iconButton(c.Key("tv-disc-hint-close"), iconClose, 12, pal.muted, "关闭提示").Clicked() {
				t.discHintGone = true
			}
		})
	}
	if cats := tvbox.DiscoverCategories(); len(cats) > 0 {
		ui.ScrollHorizontal(c.Key("tv-disc-cats")).Height(34+barGutter).Padding(10, inset+barGutter, barGutter, inset).Gap(6).AlignItems(ui.Center).Children(func() {
			for _, cat := range cats {
				if a.rrPill(c, "tv-dcat:"+cat.ID, cat.Name, t.discMood == "" && cat.ID == t.discCatID) {
					a.tvSelectDiscoverCat(cat.ID)
				}
			}
		})
	}
	if moods := tvbox.MoodPresets(); len(moods) > 0 {
		ui.Row(c.Key("tv-disc-moods")).Padding(2, inset+barGutter, 4, inset).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("心情 / 场景")).FontSize(12).FontWeight(600).TextColor(pal.faint).SingleLine().Shrink(0)
			ui.ScrollHorizontal(c.Key("tv-disc-mood-row")).Grow(1).Height(28+barGutter).Padding(0, 0, barGutter, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				for i, m := range moods {
					if tvFilterChip(c, fmt.Sprintf("tv-mood:%d", i), m.Label, t.discMood == m.Label) {
						a.tvPickMood(m)
					}
				}
			})
		})
	}
	if len(t.state.SearchHistory) > 0 {
		ui.Row(c.Key("tv-disc-history")).Padding(2, inset+barGutter, 4, inset).Children(func() {
			a.tvSearchHistory(c, t, "")
		})
	}
	items := t.discItems
	cols := a.rrPosterCols(winW, inset)
	nRows := (len(items) + cols - 1) / cols
	t.discList.KeepOffset = true
	a.registerBackToTopList(&t.discList)
	ui.List(c.Key("tv-disc-grid:"+t.discCatID+":"+t.discMood), &t.discList, nRows+1, func(row int) {
		if row >= nRows-2 && t.discHasMore && t.discLoaded && !t.discLoading && t.discErr == "" {
			a.tvLoadDiscover(false)
		}
		if row == nRows {
			ui.Column(c.Key("tv-disc-foot")).Padding(18, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				switch {
				case t.discErr != "":
					a.rrErrorBanner(c, "tv-disc", t.discErr, func() { a.tvLoadDiscover(len(t.discItems) == 0) })
				case t.discLoading:
					ui.Text(c, tl("载入片单中…")).FontSize(12.5).TextColor(pal.faint)
				case t.discLoaded && len(items) == 0:
					ui.Text(c, tl("这个片单暂时没有内容")).FontSize(12.5).TextColor(pal.faint)
				case t.discLoaded && !t.discHasMore:
					ui.Text(c, tl("没有更多了")).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		ui.Row(c).Padding(0, inset+barGutter, 24, inset).Gap(rrPosterGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := row*cols + j
				if idx >= len(items) {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
					continue
				}
				it := items[idx]
				genres := it.Genres[:min(len(it.Genres), 2)]
				ui.Column(c.Key(fmt.Sprintf("d%d:%s", idx, tvDiscoverKey(it)))).AlignItems(ui.Stretch).Grow(1).Basis(0).MinWidth(0).Children(func() {
					a.tvPosterButton(c, t, tvPoster{
						title: it.Title, cover: it.CoverURL, badge: tvJoin(tvDiscoverSource(it.Source), onOff(it.IsTV, "剧集", "")),
						score: it.Score, meta: tvJoin(append([]string{it.Year, it.Area}, genres...)...),
					}, func() { a.tvOpenDiscoverItem(it) })
				})
			}
		})
	}).Grow(1).Padding(10, 0, 0, 0)
}

const tvSearchHistoryShown = 12

// tvSearchHistory is the latest searches as a tag cloud, but skip: a tag
// searches again, its × forgets it, 清空 forgets them all.
func (a *app) tvSearchHistory(c *ui.Context, t *tvApp, skip string) {
	var qs []string
	for _, q := range t.state.SearchHistory {
		if q != skip && len(qs) < tvSearchHistoryShown {
			qs = append(qs, q)
		}
	}
	if len(qs) == 0 {
		return
	}
	ui.Row(c.Key("tv-search-history")).Grow(1).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("搜索历史")).FontSize(12).FontWeight(600).TextColor(pal.faint).SingleLine().Margin(0, 4, 0, 0)
		for _, q := range qs {
			tag := ui.Row(c.Key("tv-sh:"+q)).Height(26).Padding(0, 4, 0, 10).Gap(2).Radius(13).AlignItems(ui.Center).
				Background(pal.pillBg).Border(1, pal.pillBorder)
			hot := tag.Hovered()
			if hot {
				tag.Background(pal.pillHoverBg)
			}
			tag.Children(func() {
				b := ui.ButtonBase(c.Key("tv-sh-go:" + q)).Height(24).Center().FocusRing(false).Label(tl(q))
				b.Children(func() {
					ui.Text(c, tl(q)).FontSize(12.5).TextColor(pal.text).SingleLine().MaxWidth(180)
				})
				if b.Clicked() {
					a.tvSearch(q)
				}
				x := iconButton(c.Key("tv-sh-x:"+q), iconClose, 10, onOff(hot, pal.muted, pal.faint), "删除搜索记录 "+q)
				if x.Clicked() {
					a.tvForgetSearch(q)
				}
			})
		}
		clr := ui.ButtonBase(c.Key("tv-sh-clear")).Height(26).PaddingX(8).Radius(13).Center().FocusRing(false).Label(tl("清空搜索历史"))
		if clr.Hovered() {
			clr.Background(pal.hover)
		}
		clr.Children(func() {
			ui.Text(c, tl("清空")).FontSize(12).TextColor(pal.muted).SingleLine()
		})
		if clr.Clicked() {
			a.tvForgetSearch("")
		}
	})
}

// --- 网盘 ---

func (a *app) tvRemoteView(c *ui.Context, t *tvApp) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	lib, ok := t.remoteLib()
	if !ok {
		ui.Column(c.Key("tv-remote-empty")).Grow(1).Center().Padding(32).Children(func() {
			ui.Column(c).Width(520).Padding(28, 30).Gap(14).Radius(20).AlignItems(ui.Stretch).
				Background(pal.raised).Border(1, pal.cardBorder).Shadow(0, 18, 44, -14, pal.cardShadow).Children(func() {
				ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(44, 44).Radius(11).Center().Background(pal.accent.Alpha(0.14)).Children(func() {
						ui.Icon(c, iconFolder).Size(22, 22).TextColor(pal.accent)
					})
					ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						ui.Text(c, tl("连接你的网盘影库")).FontSize(18).FontWeight(700).TextColor(pal.strong)
						ui.Text(c, tl("直接浏览、搜索并播放网盘里的视频，自动加载同名字幕")).FontSize(12.5).TextColor(pal.muted)
					})
				})
				ui.Row(c).Wrap().Gap(6).Children(func() {
					for _, s := range []string{"OpenList (AList) 账号或 Token", "WebDAV（群晖、坚果云、Alist 等）", "MKV / MP4 直链播放", "同名 SRT / ASS 字幕"} {
						tvTag(c, s, pal.text)
					}
				})
				if tvPrimaryButton(c, "tv-remote-add-first", "添加 OpenList / WebDAV", 36) {
					a.tvOpenRemoteDialog()
				}
			})
		})
		return
	}
	ui.Row(c.Key("tv-remote-bar")).Padding(10, inset+barGutter, 4, inset).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c.Key("tv-remote-libs")).Grow(1).Height(32+barGutter).Padding(0, 0, barGutter, 0).Gap(6).AlignItems(ui.Center).Children(func() {
			for _, l := range t.state.Libraries {
				if a.rrPill(c, "tv-rlib:"+l.ID, l.Name+" · "+l.Kind.Label(), l.ID == lib.ID) && l.ID != lib.ID {
					a.tvSelectRemoteLib(l.ID)
				}
			}
			if a.rrPill(c, "tv-rlib-add", "+ 添加网盘", false) {
				a.tvOpenRemoteDialog()
			}
		})
		box, in := tvFieldOpts(c, "tv-remote-search", &t.remoteSearchQuery, &t.remoteSearchBox, "搜索网盘文件名", false)
		box.Width(220).Shrink(0)
		if in.Submitted() {
			a.tvSearchRemote(t.remoteSearchQuery)
		}
		if iconButton(c.Key("tv-remote-search-go"), iconSearch, 15, pal.muted, "搜索网盘").Clicked() {
			a.tvSearchRemote(t.remoteSearchQuery)
		}
		if iconButton(c.Key("tv-remote-del"), iconClose, 13, pal.muted, "移除网盘「"+lib.Name+"」").Clicked() {
			a.tvRemoveRemoteLib(lib.ID)
		}
	})
	a.tvBreadcrumb(c, t, lib, inset)
	switch {
	case t.remoteErr != "":
		ui.Column(c.Key("tv-remote-err")).Padding(16, inset+barGutter, 12, inset).Children(func() {
			a.rrErrorBanner(c, "tv-remote", t.remoteErr, func() { a.tvBrowseRemote(t.remotePath) })
		})
		return
	case t.remoteLoading:
		a.tvEmpty(c, "正在读取网盘…", "")
		return
	case t.remoteLoaded && len(t.remoteEntries) == 0:
		a.tvEmpty(c, onOff(t.remoteSearchActive, "没有找到匹配的视频", "这个文件夹里没有视频"), "")
		return
	}
	entries := t.remoteEntries
	t.remoteList.KeepOffset = true
	a.registerBackToTopList(&t.remoteList)
	ui.List(c.Key("tv-remote-list:"+lib.ID+":"+t.remotePath), &t.remoteList, len(entries), func(i int) {
		e := entries[i]
		row := ui.ButtonBase(c.Key(fmt.Sprintf("tv-rent:%d:%s", i, e.Path))).Row().Height(50).Margin(0, inset+barGutter, 6, inset).
			PaddingX(14).Gap(12).Radius(12).AlignItems(ui.Center).FocusRing(false).Label(tl(e.Name))
		row.Background(onOff(row.Hovered(), pal.pillHoverBg, pal.raised)).Border(1, onOff(row.Hovered(), pal.cardHoverBd, pal.cardBorder))
		row.Children(func() {
			ui.Box(c).Size(30, 30).Radius(8).Center().Shrink(0).Background(onOff(e.IsDir, tvAmber.Alpha(0.16), pal.accent.Alpha(0.12))).Children(func() {
				ui.Icon(c, onOff(e.IsDir, iconFolder, iconFilm)).Size(16, 16).TextColor(onOff(e.IsDir, tvAmber, pal.accent))
			})
			ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(e.Name)).FontSize(13.5).FontWeight(600).TextColor(onOff(row.Hovered(), pal.accent, pal.text)).SingleLine()
				if t.remoteSearchActive {
					ui.Text(c, tl(path.Dir(e.Path))).FontSize(11).TextColor(pal.faint).SingleLine()
				}
			})
			if e.IsDir {
				ui.Icon(c, iconChevronDown).Size(12, 12).TextColor(pal.faint).Rotate(-90)
				return
			}
			if ext := tvFileExt(e.Name); ext != "" {
				tvProtoBadge(c, ext)
			}
			if sz := tvHumanSize(e.Size); sz != "" {
				ui.Text(c, tl(sz)).FontSize(12).TextColor(pal.muted).SingleLine().Width(64).TextAlign(ui.End)
			}
		})
		if row.Clicked() {
			if e.IsDir {
				a.tvBrowseRemote(e.Path)
			} else {
				a.tvOpenRemoteFile(lib, e)
			}
		}
	}).Grow(1).Padding(6, 0, 16, 0)
}

// tvBreadcrumb is the folder path of 网盘 below the library's root, each
// segment jumping up to it.
func (a *app) tvBreadcrumb(c *ui.Context, t *tvApp, lib tvbox.RemoteLibrary, inset float32) {
	root := path.Clean("/" + lib.RootPath)
	rel := strings.TrimPrefix(t.remotePath, root)
	ui.ScrollHorizontal(c.Key("tv-crumbs")).Height(30+barGutter).Padding(0, inset+barGutter, barGutter, inset).Gap(2).AlignItems(ui.Center).Children(func() {
		crumb := func(key, label, dir string, last bool) {
			b := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(8).Radius(7).Center().FocusRing(false).Label(tl(label))
			b.Background(onOff(b.Hovered() && !last, pal.hover, ui.Transparent)).Children(func() {
				ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(last, 700, 500)).TextColor(onOff(last, pal.strong, pal.muted)).SingleLine()
			})
			if b.Clicked() && (!last || t.remoteSearchActive) {
				t.remoteSearchQuery = ""
				a.tvBrowseRemote(dir)
			}
		}
		parts := strings.FieldsFunc(rel, func(r rune) bool { return r == '/' })
		crumb("tv-crumb:/", "根目录", root, len(parts) == 0 && !t.remoteSearchActive)
		for i, p := range parts {
			ui.Text(c, "›").FontSize(13).TextColor(pal.faint)
			crumb(fmt.Sprintf("tv-crumb:%d", i), p, path.Join(append([]string{root}, parts[:i+1]...)...), i == len(parts)-1 && !t.remoteSearchActive)
		}
		if t.remoteSearchActive {
			ui.Text(c, "›").FontSize(13).TextColor(pal.faint)
			ui.Text(c, tl("搜索结果")).FontSize(12.5).FontWeight(700).TextColor(pal.strong).Margin(0, 8).SingleLine()
		}
	})
}

// tvRemoteDialog is 添加网盘: OpenList (AList) or WebDAV, its address and login.
func (a *app) tvRemoteDialog(c *ui.Context, t *tvApp) {
	_, winH := a.roomSize(c)
	ui.DialogBase(c.Key("tv-remote-dlg"), &t.remoteDialogOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(480).MaxHeight(winH-80).Padding(20, 22).Gap(12).Radius(18).AlignItems(ui.Stretch).
			Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl("添加网盘"))
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).FillWidth().Shrink(1).MinHeight(0).AlignItems(ui.Stretch).Gap(12).Background(ui.Transparent).Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(30, 30).Radius(8).Center().Background(pal.accent.Alpha(0.14)).Children(func() {
					ui.Icon(c, iconFolder).Size(16, 16).TextColor(pal.accent)
				})
				ui.Text(c, tl("添加网盘")).FontSize(16).FontWeight(700).TextColor(pal.strong).Grow(1)
				if iconButton(c.Key("tv-remote-dlg-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
					t.remoteDialogOpen = false
				}
			})
			ui.Row(c.Key("tv-rem-kind")).Height(32).Padding(3).Gap(2).Radius(16).AlignSelf(ui.Start).AlignItems(ui.Center).
				Background(pal.pillBg).Border(1, pal.pillBorder).Children(func() {
				for _, k := range []struct {
					kind  tvbox.RemoteKind
					label string
				}{{tvbox.RemoteOpenList, "OpenList (AList)"}, {tvbox.RemoteWebDAV, "WebDAV"}} {
					on := t.remKind == k.kind
					b := ui.ButtonBase(c.Key("tv-rem-kind:" + string(k.kind))).Height(26).PaddingX(12).Radius(13).Center().FocusRing(false).Label(tl(k.label))
					b.Background(onOff(on, pal.accent, onOff(b.Hovered(), pal.hover, ui.Transparent))).Children(func() {
						ui.Text(c, tl(k.label)).FontSize(12.5).FontWeight(onOff(on, 700, 500)).TextColor(onOff(on, white, pal.muted)).SingleLine()
					})
					if b.Clicked() {
						t.remKind = k.kind
					}
				}
			})
			webdav := t.remKind == tvbox.RemoteWebDAV
			ui.Text(c, tl(onOff(webdav, "填 WebDAV 地址和账号，群晖、坚果云、AList 等都支持", "填 OpenList（AList）的网址，用账号密码或 Token 登录"))).FontSize(12).TextColor(pal.faint)
			tvField(c, "tv-rem-name", &t.remName, &t.remNameBox, "名称（可选）")
			tvField(c, "tv-rem-url", &t.remURL, &t.remURLBox, onOff(webdav, "WebDAV 地址，如 https://dav.example.com/dav", "OpenList 地址，如 http://192.168.1.2:5244"))
			ui.Row(c).Gap(8).Children(func() {
				tvField(c, "tv-rem-user", &t.remUser, &t.remUserBox, "用户名").Grow(1).Basis(0)
				pass, _ := tvFieldOpts(c, "tv-rem-pass", &t.remPass, &t.remPassBox, "密码", true)
				pass.Grow(1).Basis(0)
			})
			if !webdav {
				tvFieldOpts(c, "tv-rem-token", &t.remToken, &t.remTokenBox, "Token（可选，填写后无需账号密码）", true)
			}
			tvField(c, "tv-rem-root", &t.remRoot, &t.remRootBox, "根目录，默认 /")
			if t.remErr != "" {
				ui.Text(c, tl(t.remErr)).FontSize(12).TextColor(tvErrColor).MaxLines(3)
			}
			ui.Row(c).Gap(10).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("tv-rem-cancel"), tl("取消")).Clicked() {
					t.remoteDialogOpen = false
				}
				if tvPrimaryButton(c, "tv-rem-save", onOff(t.remSubmitting, "连接中…", "保存"), 34) && !t.remSubmitting {
					a.tvAddRemoteLib()
				}
			})
		})
	})
}

// tvTMDBKeyURL is where TMDB hands out API keys.
const tvTMDBKeyURL = "https://www.themoviedb.org/settings/api"

// tvSettings is MyTV's page of 设置, in the cards of rows the other pages
// tvChannelRows renders MyTV's source management & ad-filter rows in 设置 → 频道与账号.
func (a *app) tvChannelRows(c *ui.Context, row func(string, string, func())) {
	t := a.tv
	if t == nil && a.mode == modeTVBox {
		t = a.ensureTV()
	}
	if t == nil {
		row("MyTV 片源", "管理订阅源与网盘片库", func() {
			if ui.Button(c.Key("tv-set-subs"), tl("管理片源")).Clicked() {
				a.settingsOpen = false
				a.ensureTV()
				a.tvOpenSubDialog()
			}
		})
		return
	}
	row("MyTV 片源", fmt.Sprintf("已添加 %d 个订阅 · %d 个网盘", len(t.state.Subscriptions), len(t.state.Libraries)), func() {
		if ui.Button(c.Key("tv-set-subs"), tl("管理片源")).Clicked() {
			a.settingsOpen = false
			a.tvOpenSubDialog()
		}
	})
	row("自定义弹幕源", "弹弹play 兼容服务地址或 XML / JSON 直链，留空清除", func() {
		if !t.dmSourceEdited {
			t.dmSourceDraft = t.state.DanmakuSource
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			field, in := tvFieldOpts(c, "tv-dm-source", &t.dmSourceDraft, &t.dmSourceBox, "弹幕源地址", false)
			field.Width(186)
			if in.Changed() {
				t.dmSourceEdited = true
			}
			if ui.Button(c.Key("tv-dm-save"), tl("保存弹幕源")).Clicked() || in.Submitted() {
				a.tvSaveDanmakuSource(t)
			}
		})
	})
	row("MyTV 去除插播广告", "跳过点播视频里插入的几秒广告，下一集起生效", func() {
		on := t.state.AdsFiltered()
		if ui.Switch(c.Key("tv-set-ads"), &on).Label(tl("去除插播广告开关")).Changed() {
			a.tvToggleFilterAds()
		}
	})
}

// tvAdvancedSettings renders MyTV's TMDB key & Android engine inside the
// collapsible 高级 · 红果签名与 MyTV 引擎 panel.
func (a *app) tvAdvancedSettings(c *ui.Context, rows *int) {
	t := a.tv
	if t == nil && a.mode == modeTVBox {
		t = a.ensureTV()
	}
	if t == nil {
		return
	}
	if *rows > 0 {
		ui.Box(c).Height(1).Margin(0, 16, 0, 16).Background(pal.hairline)
	}
	*rows++
	a.tvTMDBSetting(c, t)
	if t.companion() != nil {
		ui.Box(c).Height(1).Margin(0, 16, 0, 16).Background(pal.hairline)
		*rows++
		a.tvEngineSetting(c, t)
	}
}

// tvTMDBSetting is the TMDB key for 发现: typed masked, tested without
// saving, saved.
func (a *app) tvTMDBSetting(c *ui.Context, t *tvApp) {
	if c.Focused(t.tmdbBox) {
		t.tmdbEdited = true
	} else if !t.tmdbEdited {
		t.tmdbDraft = t.state.TMDBKey
	}
	ui.Column(c.Key("tv-set-tmdb")).Gap(8).Padding(12, 16, 14, 16).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Gap(3).Children(func() {
			ui.Text(c, tl("TMDB 密钥")).FontSize(14).TextColor(pal.text)
			ui.Text(c, tl("留空时发现页用豆瓣片单；填写后改用 TMDB 片单和高清海报")).FontSize(12).TextColor(pal.faint)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			field, _ := tvFieldOpts(c, "tv-set-tmdb-key", &t.tmdbDraft, &t.tmdbBox, "v3 API Key 或 v4 Token", true)
			field.Grow(1)
			if t.extra() != nil && a.rrPill(c, "tv-set-tmdb-test", onOff(t.tmdbTesting, "测试中…", "测试"), t.tmdbTesting) && !t.tmdbTesting {
				a.tvTestTMDBKey(t.tmdbDraft)
			}
			if tvPrimaryButton(c, "tv-set-tmdb-save", "保存", 34) {
				a.tvSaveTMDBKey(t.tmdbDraft)
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			switch {
			case t.tmdbTesting:
				ui.Text(c, tl("正在连接 TMDB…")).FontSize(12).TextColor(pal.faint)
			case t.tmdbTestMsg != "" && t.tmdbTestKey == strings.TrimSpace(t.tmdbDraft):
				ui.Text(c, tl(t.tmdbTestMsg)).FontSize(12).FontWeight(600).TextColor(onOff(t.tmdbTestOK, tvOKColor, tvErrColor))
			default:
				ui.Text(c, tl("还没有密钥？")).FontSize(12).TextColor(pal.faint)
				link := ui.ButtonBase(c.Key("tv-set-tmdb-get")).FocusRing(false).Label(tl("免费申请"))
				link.Children(func() {
					ui.Text(c, tl("免费申请")).FontSize(12).FontWeight(600).TextColor(onOff(link.Hovered(), pal.strong, pal.accent))
				})
				if link.Clicked() {
					go func() { _ = openExternalBrowser(tvTMDBKeyURL) }()
				}
			}
		})
	})
}

var (
	tvOKColor   = ui.Hex("#34c759")
	tvWarnColor = ui.Hex("#ff9f0a")
	tvErrColor  = ui.Hex("#ff453a")
)

// tvCompanionLine is the 安卓源引擎 status: dot color, one line, capability tags.
func tvCompanionLine(t *tvApp) (ui.Color, string, []string) {
	st := t.compStatus
	var tags []string
	if st.PackageVersion != "" {
		tags = append(tags, "v"+st.PackageVersion)
	}
	if st.HasUnidbg {
		tags = append(tags, "加固解密")
	}
	if st.HasPyShell {
		tags = append(tags, "Python")
	}
	switch {
	case st.Running:
		addr := fmt.Sprintf("127.0.0.1:%d", st.Port)
		if t.state.CompanionURL != "" || st.Port == 0 {
			addr = st.BaseURL
		}
		if st.JavaVersion != "" {
			tags = append([]string{"Java " + st.JavaVersion}, tags...)
		}
		return tvOKColor, "运行中 · " + addr, tags
	case compReady(st):
		return pal.accent, "已就绪（打开 T3 源自动启动）", tags
	case st.Installed:
		return tvWarnColor, "已找到引擎包，缺少 Java 17+ 运行时", nil
	default:
		return pal.faint, "未安装", nil
	}
}

// tvEngineSetting shows Android engine status, download and install actions,
// and optional custom engine paths.
func (a *app) tvEngineSetting(c *ui.Context, t *tvApp) {
	cs := t.companion()
	// The engine starts itself when a T3 site is first opened; poll the cheap
	// status snapshot so the line does not stay at 已就绪 once it runs.
	if !t.compBusy && !t.compInstallBusy && time.Since(t.compPolled) > 2*time.Second {
		t.compStatus, t.compPolled = cs.CompanionStatus(), time.Now()
	}
	if c.Focused(t.compDirBox) || c.Focused(t.compJavaBox) || c.Focused(t.compURLBox) {
		t.compEdited = true
	} else if !t.compEdited {
		t.compDirDraft, t.compJavaDraft, t.compURLDraft = t.state.CompanionDir, t.state.CompanionJavaPath, t.state.CompanionURL
	}
	st := t.compStatus
	if compReady(st) && st.EngineDir != "" && st.PackageVersion != "" {
		a.tvCheckCompanionUpdate(t)
	}
	dot, line, tags := tvCompanionLine(t)
	revealDownload := false
	ui.Column(c.Key("tv-set-engine")).Gap(10).Padding(12, 16, 14, 16).AlignItems(ui.Stretch).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(4).Background(dot).Shrink(0)
					ui.Text(c, tl(line)).FontSize(14).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0)
					for _, tag := range tags {
						tvProtoBadge(c, tag)
					}
				})
				ui.Text(c, tl(onOff(compReady(st), "只有订阅里的安卓 JAR / 脚本站点（type 3）需要它，普通订阅和网盘用不到",
					"只有订阅里的安卓 JAR / 脚本站点（type 3）需要它，普通订阅和网盘用不到。安装包自带 Java，不用另装"))).FontSize(12).TextColor(pal.faint)
			})
			switch {
			case st.Running:
				if a.rrPill(c, "tv-set-engine-reset", "重载爬虫", false) {
					a.tvResetCompanion()
				}
				if a.rrPill(c, "tv-set-engine-stop", "停止", false) {
					a.tvStopCompanion()
				}
			case compReady(st):
				if tvPrimaryButton(c, "tv-set-engine-start", onOff(t.compBusy, "启动中…", "启动引擎"), 30) {
					a.tvStartCompanion()
				}
			default:
				if tvPrimaryButton(c, "tv-set-engine-oneclick", tvFirst(t.compInstallProg, "一键安装"), 30) {
					a.tvInstallCompanion("")
				}
			}
		})
		ui.Row(c).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			if a.rrPill(c, "tv-set-engine-download", "下载链接", t.compDownloadOpen) {
				t.compDownloadOpen = !t.compDownloadOpen
				revealDownload = t.compDownloadOpen
				if t.compDownloadOpen && t.compDownloadURL == "" {
					a.tvLoadCompanionDownload(t)
				}
			}
			if a.rrPill(c, "tv-set-engine-import", "从文件安装", false) {
				a.tvPickCompanionPackage()
			}
			if a.rrPill(c, "tv-set-engine-cfg", "手动配置", t.compConfigOpen) {
				t.compConfigOpen = !t.compConfigOpen
			}
			if compReady(st) && st.EngineDir != "" {
				if a.rrPill(c, "tv-set-engine-update", tvFirst(t.compInstallProg, "更新引擎"), false) {
					a.tvInstallCompanion("")
				}
			}
			if t.compBusy && st.Running {
				ui.Text(c, tl("处理中…")).FontSize(11.5).TextColor(pal.faint)
			}
		})
		if t.compDownloadOpen {
			panel := a.tvEngineDownload(c, t)
			if revealDownload {
				panel.ScrollIntoView()
			}
		}
		if t.compConfigOpen {
			labeled := func(label string, field func()) {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl(label)).FontSize(12.5).TextColor(pal.muted).Width(56).Shrink(0)
					field()
				})
			}
			labeled("引擎包", func() {
				tvField(c, "tv-set-engine-pkg", &t.compPkgDraft, &t.compPkgBox, "本地 .zip 路径或下载地址，留空安装官方包").Grow(1)
				if tvPrimaryButton(c, "tv-set-engine-install", tvFirst(t.compInstallProg, "安装"), 34) {
					a.tvInstallCompanion(t.compPkgDraft)
				}
			})
			labeled("引擎目录", func() {
				tvField(c, "tv-set-engine-dir", &t.compDirDraft, &t.compDirBox, "留空使用默认位置").Grow(1)
			})
			labeled("Java", func() {
				tvField(c, "tv-set-engine-java", &t.compJavaDraft, &t.compJavaBox, "需要 Java 17+，留空自动查找").Grow(1)
			})
			labeled("已有服务", func() {
				tvField(c, "tv-set-engine-url", &t.compURLDraft, &t.compURLBox, "可选，如 http://127.0.0.1:18080").Grow(1)
			})
			ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if a.rrPill(c, "tv-set-engine-detect", "重新探测", false) {
					a.tvRefreshCompanion()
				}
				if tvPrimaryButton(c, "tv-set-engine-save", "保存配置", 34) {
					a.tvSaveCompanionConfig(t.compDirDraft, t.compJavaDraft, t.compURLDraft)
				}
			})
		}
		if compReady(st) && st.EngineDir != "" && st.PackageVersion != "" &&
			t.compLatestVer != "" && tvbox.CompareEngineVersion(t.compLatestVer, st.PackageVersion) > 0 {
			ui.Text(c, tl(fmt.Sprintf("发现新版安卓源引擎（v%s），请点击「更新引擎」升级", t.compLatestVer))).
				FontSize(12).FontWeight(600).TextColor(tvWarnColor).MaxLines(2)
		}
		msg, ok := t.compMsg, t.compOK
		if msg == "" && st.Err != "" {
			msg, ok = st.Err, false
		}
		if msg != "" {
			ui.Text(c, tl(msg)).FontSize(12).FontWeight(600).TextColor(onOff(ok, tvOKColor, tvErrColor)).MaxLines(2)
		}
	})
}

func (a *app) tvEngineDownload(c *ui.Context, t *tvApp) ui.Element {
	const mirrorURL = "https://github.com/margbug01/xiugou-tv/releases"
	u := t.compDownloadURL
	return ui.Column(c.Key("tv-engine-download")).Gap(6).Padding(10, 12).Radius(8).Background(pal.well).Children(func() {
		ui.Text(c, tl("本机安装包 · "+runtime.GOOS+"-"+runtime.GOARCH)).FontSize(12.5).FontWeight(600).TextColor(pal.text)
		switch {
		case t.compDownloadLoading:
			ui.Text(c, tl("正在读取下载链接…")).FontSize(12).TextColor(pal.faint)
		case t.compDownloadErr != "":
			ui.Text(c, tl(t.compDownloadErr)).FontSize(12).TextColor(tvErrColor).MaxLines(2)
		case u != "":
			ui.Text(c, tl(u)).FontSize(12).TextColor(pal.muted).MaxLines(2)
		}
		ui.Row(c).Wrap().Gap(8).Children(func() {
			if u != "" {
				if a.rrPill(c, "tv-engine-copy", "复制链接", false) {
					if err := copyText(u); err != nil {
						a.toast = "复制失败：" + err.Error()
					} else {
						a.toast = "已复制引擎下载链接"
					}
				}
				if a.rrPill(c, "tv-engine-open", "浏览器下载", false) {
					c.OpenURL(u)
				}
			} else if t.compDownloadErr != "" && a.rrPill(c, "tv-engine-link-retry", "重试", false) {
				a.tvLoadCompanionDownload(t)
			}
			if a.rrPill(c, "tv-engine-mirror", "GitHub 备用下载", false) {
				c.OpenURL(mirrorURL)
			}
		})
	})
}

// --- 直播 ---

func (a *app) tvLiveView(c *ui.Context, t *tvApp) {
	if len(t.loaded.Lives) == 0 {
		a.tvEmpty(c, "这个订阅没有直播源", "在片源管理里添加一个 M3U / TXT 直播地址即可")
		return
	}
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	if len(t.loaded.Lives) > 1 {
		ui.ScrollHorizontal(c.Key("tv-live-srcs")).Height(38+barGutter).Padding(6, inset+barGutter, barGutter, inset).Gap(16).AlignItems(ui.Center).Children(func() {
			for i, src := range t.loaded.Lives {
				if a.rrUnderlineTab(c, fmt.Sprintf("tv-lsrc:%d", i), tvFirst(src.Name, fmt.Sprintf("直播源 %d", i+1)), i == t.liveSrc) && i != t.liveSrc {
					a.tvLoadLive(i)
				}
			}
		})
	}
	switch {
	case t.liveErr != "":
		ui.Column(c.Key("tv-live-err")).Padding(16, inset+barGutter, 12, inset).Children(func() {
			a.rrErrorBanner(c, "tv-live", t.liveErr, func() { a.tvLoadLive(t.liveSrc) })
		})
		return
	case !t.liveLoaded:
		a.tvEmpty(c, "正在载入频道…", "")
		return
	case len(t.liveGroups) == 0:
		a.tvEmpty(c, "直播源里没有频道", "")
		return
	}
	ui.Row(c.Key("tv-live-bar")).Padding(8, inset+barGutter, 4, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c.Key("tv-live-groups")).Grow(1).Height(30+barGutter).Padding(0, 0, barGutter, 0).Gap(6).AlignItems(ui.Center).Children(func() {
			for i, g := range t.liveGroups {
				if a.rrPill(c, fmt.Sprintf("tv-lg:%d", i), fmt.Sprintf("%s %d", g.Name, len(g.Channels)), i == t.liveGroupIdx && t.liveFilter == "") {
					t.liveGroupIdx, t.liveFilter = i, ""
					t.liveList = ui.ListState{}
				}
			}
		})
		tvField(c, "tv-live-filter", &t.liveFilter, &t.liveFilterBx, "筛选频道").Width(180).Shrink(0)
	})
	chs := t.liveChannels()
	cols := max(2, min(6, int((winW-a.pageLeft()-inset*2-barGutter+12)/(220+12))))
	nRows := (len(chs) + cols - 1) / cols
	t.liveList.KeepOffset = true
	a.registerBackToTopList(&t.liveList)
	ui.List(c.Key(fmt.Sprintf("tv-live-grid:%d:%d", t.liveSrc, t.liveGroupIdx)), &t.liveList, nRows, func(row int) {
		ui.Row(c).Padding(0, inset+barGutter, 12, inset).Gap(12).AlignItems(ui.Stretch).Children(func() {
			for j := range cols {
				idx := row*cols + j
				if idx >= len(chs) {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
					continue
				}
				ch := chs[idx]
				b := ui.ButtonBase(c.Key(fmt.Sprintf("tv-ch:%d:%s", idx, ch.Name))).Row().Height(56).PaddingX(14).Gap(10).Radius(12).
					Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Center).FocusRing(false).Label(tl(ch.Name))
				b.Background(onOff(b.Hovered(), pal.pillHoverBg, pal.raised)).Border(1, onOff(b.Hovered(), pal.cardHoverBd, pal.cardBorder))
				b.Children(func() {
					ui.Box(c).Size(32, 32).Radius(8).Clip().Background(pal.accent.Alpha(0.12)).Center().Shrink(0).Children(func() {
						if ch.Logo != "" && t.img != nil {
							if bmp := t.img.getSized(ch.Logo, thumbEdge); bmp != nil {
								ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain)
								return
							}
						}
						ui.Icon(c, iconLive).Size(15, 15).TextColor(pal.accent)
					})
					ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						ui.Text(c, tl(ch.Name)).FontSize(13.5).FontWeight(600).TextColor(onOff(b.Hovered(), pal.accent, pal.text)).SingleLine()
						if t.liveFilter != "" && ch.Group != "" {
							ui.Text(c, tl(ch.Group)).FontSize(11).TextColor(pal.faint).SingleLine()
						}
					})
					if len(ch.URLs) > 1 {
						ui.Row(c).Height(18).PaddingX(6).Radius(9).AlignItems(ui.Center).Background(pal.pillBg).Shrink(0).Children(func() {
							ui.Text(c, tl(fmt.Sprintf("%d 线", len(ch.URLs)))).FontSize(10.5).FontWeight(600).TextColor(pal.muted).SingleLine()
						})
					}
				})
				if b.Clicked() {
					a.tvOpenLive(ch)
				}
			}
		})
	}).Grow(1).Padding(8, 0, 16, 0)
}

// --- 我的 ---

func (a *app) tvMineView(c *ui.Context, t *tvApp) {
	winW, _ := a.roomSize(c)
	inset := pageMargin(winW - a.pageLeft())
	cols := a.rrPosterCols(winW, inset)
	var hist []tvbox.HistoryEntry
	var favs []tvbox.FavoriteEntry
	if t.store != nil {
		hist, favs = t.store.History(), t.store.Favorites()
	}
	a.registerBackToTopScroll(&t.mineScroll)
	ui.Scroll(c.Key("tv-mine")).Grow(1).TrackScroll(&t.mineScroll).Padding(14, inset+barGutter, 32, inset).Gap(26).Children(func() {
		a.tvShelfHead(c, "继续观看", len(hist), func() {
			if t.store != nil {
				_ = t.store.ClearHistory()
			}
		})
		if len(hist) == 0 {
			ui.Text(c, tl("看过的影片会出现在这里")).FontSize(12.5).TextColor(pal.faint)
		} else {
			a.tvCardRows(c, "hist", len(hist), cols, func(i int) {
				h := hist[i]
				a.tvHistoryCard(c.Key("h:"+h.SiteKey+":"+h.VodID), t, h).Grow(1).Basis(0).MinWidth(0)
			})
		}
		a.tvShelfHead(c, "我的收藏", len(favs), nil)
		if len(favs) == 0 {
			ui.Text(c, tl("在播放页点「收藏」，影片会留在这里")).FontSize(12.5).TextColor(pal.faint)
		} else {
			a.tvCardRows(c, "fav", len(favs), cols, func(i int) {
				f := favs[i]
				v := tvbox.Vod{SiteKey: f.SiteKey, SiteName: f.SiteName, ID: f.VodID, Title: f.Title, CoverURL: f.CoverURL, Remarks: f.Remarks}
				a.tvVodCard(c.Key("f:"+f.SiteKey+":"+f.VodID), t, v, false).Grow(1).Basis(0).MinWidth(0)
			})
		}
		a.tvShelfHead(c, "设置", 0, nil)
		ui.Row(c.Key("tv-mine-settings")).Gap(8).Children(func() {
			if a.rrPill(c, "tv-mine-subs", "管理片源", false) {
				a.tvOpenSubDialog()
			}
			if a.rrPill(c, "tv-mine-prefs", "播放与高级设置", false) {
				a.openModeSettings(modeTVBox)
			}
		})
	})
}

func (a *app) tvShelfHead(c *ui.Context, title string, n int, onClear func()) {
	ui.Row(c.Key("tv-shelf:"+title)).Gap(8).AlignItems(ui.Center).Margin(0, 0, -12, 0).Children(func() {
		ui.Text(c, tl(title)).FontSize(16).FontWeight(700).TextColor(pal.strong)
		if n > 0 {
			ui.Text(c, tl(fmt.Sprint(n))).FontSize(12).TextColor(pal.faint)
		}
		ui.Spacer(c)
		if onClear != nil && n > 0 {
			b := ui.ButtonBase(c.Key("tv-clear:" + title)).Height(26).PaddingX(10).Radius(7).Center().FocusRing(false).Label(tl("清空" + title))
			b.Background(onOff(b.Hovered(), pal.hover, ui.Transparent)).Border(1, pal.hairline).Children(func() {
				ui.Text(c, tl("清空")).FontSize(12).TextColor(pal.muted)
			})
			if b.Clicked() {
				onClear()
			}
		}
	})
}

func (a *app) tvCardRows(c *ui.Context, key string, n, cols int, card func(int)) {
	ui.Column(c.Key("tv-rows:" + key)).Gap(22).Children(func() {
		for start := 0; start < n; start += cols {
			ui.Row(c).Gap(rrPosterGap).AlignItems(ui.Start).Children(func() {
				for j := range cols {
					if i := start + j; i < n {
						card(i)
					} else {
						ui.Box(c).Grow(1).Basis(0).MinWidth(0)
					}
				}
			})
		}
	})
}

func (a *app) tvHistoryCard(c *ui.Context, t *tvApp, h tvbox.HistoryEntry) ui.Element {
	wrap := ui.Column(c).AlignItems(ui.Stretch).Gap(6)
	wrap.Children(func() {
		btn := ui.ButtonBase(c.Key("open")).Column().AlignItems(ui.Stretch).Gap(8).FocusRing(false).Label(tl("继续观看 " + h.Title))
		a.coverMenu(btn, t.img, h.CoverURL, "MyTV", h.Title, "")
		hovered := btn.Hovered()
		btn.Children(func() {
			ui.Box(c).AspectRatio(2.0/3.0).Radius(10).Clip().Background(pal.well).
				Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder)).Children(func() {
				if t.img != nil && h.CoverURL != "" {
					if bmp := t.img.getSized(h.CoverURL, coverEdge); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
					}
				}
				ui.Column(c).Absolute().Left(0).Right(0).Bottom(0).Padding(24, 8, 8, 8).Gap(6).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.8), 180).Children(func() {
					ui.Text(c, tl(tvFirst(h.EpisodeName, fmt.Sprintf("第%d集", h.EpisodeIdx+1)))).FontSize(11).FontWeight(600).TextColor(white).SingleLine()
					if h.Duration > 0 {
						f := min(1, float32(h.Position)/float32(h.Duration))
						ui.Box(c).Height(3).Radius(2).Background(ui.RGBA(255, 255, 255, 0.3)).Children(func() {
							ui.Box(c).Absolute().Top(0).Left(0).Bottom(0).WidthPercent(f * 100).Radius(2).Background(pal.accent)
						})
					}
				})
				if hovered {
					ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Background(ui.RGBA(0, 0, 0, 0.18)).PassThrough().Children(func() {
						ui.Icon(c, iconPlay).Size(36, 36).TextColor(white)
					})
				}
			})
			ui.Text(c, tl(h.Title)).FontSize(13.5).FontWeight(600).TextColor(onOff(hovered, pal.accent, pal.text)).MaxLines(2)
			ui.Text(c, tl(tvJoin(h.SiteName, biliClock(h.Position)))).FontSize(11.5).TextColor(pal.faint).SingleLine()
		})
		if btn.Clicked() {
			a.tvOpenVodAt(h.SiteKey, tvbox.Vod{SiteKey: h.SiteKey, SiteName: h.SiteName, ID: h.VodID, Title: h.Title, CoverURL: h.CoverURL}, h.EpisodeIdx, h.RouteFlag, h.Position)
		}
		rm := ui.ButtonBase(c.Key("rm")).Row().Height(24).PaddingX(8).Gap(4).Radius(6).AlignItems(ui.Center).Justify(ui.Center).
			FocusRing(false).Label(tl("移除记录"))
		rm.Background(onOff(rm.Hovered(), pal.hover, ui.Transparent)).Border(1, pal.hairline).Children(func() {
			ui.Icon(c, iconClose).Size(10, 10).TextColor(pal.muted)
			ui.Text(c, tl("移除")).FontSize(11).TextColor(pal.muted).SingleLine()
		})
		if rm.Clicked() && t.store != nil {
			_ = t.store.RemoveHistory(h.SiteKey, h.VodID)
		}
	})
	return wrap
}

// --- 片源管理 dialog ---

// tvSubDialog draws MyTV's dialogs: 片源管理 and, over it, 添加网盘.
func (a *app) tvSubDialog(c *ui.Context) {
	t := a.tv
	if a.mode != modeTVBox || t == nil {
		return
	}
	wasOpen := t.subDialogOpen || t.remoteDialogOpen
	if t.subDialogOpen {
		a.tvSubsPanel(c, t)
	}
	if t.remoteDialogOpen {
		a.tvRemoteDialog(c, t)
	}
	if wasOpen && !t.subDialogOpen && !t.remoteDialogOpen && !t.subSubmitting && !t.configLoading {
		t.pendingSearch = ""
	}
}

func (a *app) tvSubsPanel(c *ui.Context, t *tvApp) {
	_, winH := a.roomSize(c)
	ui.DialogBase(c.Key("tv-subs"), &t.subDialogOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(560).MaxHeight(winH-80).Padding(20, 22).Gap(14).Radius(18).AlignItems(ui.Stretch).
			Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl("片源管理"))
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).FillWidth().Shrink(1).MinHeight(0).AlignItems(ui.Stretch).Gap(14).Background(ui.Transparent).Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Image(c, tvboxLogo).Size(30, 30).Radius(8)
				ui.Text(c, tl("片源管理")).FontSize(16).FontWeight(700).TextColor(pal.strong).Grow(1)
				if iconButton(c.Key("tv-subs-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
					t.subDialogOpen = false
				}
			})
			ui.Scroll(c.Key("tv-subs-body")).Shrink(1).MinHeight(0).TrackScroll(&t.subScroll).Gap(12).Children(func() {
				if len(t.state.Subscriptions) > 0 {
					tvSectionLabel(c, "我的订阅")
					ui.Column(c.Key("tv-subs-list")).Gap(6).Children(func() {
						for _, s := range t.state.Subscriptions {
							a.tvSubRow(c, t, s)
						}
					})
				}
				if t.loaded != nil {
					d := t.loaded.Diag
					summary := fmt.Sprintf("支持 %d 个站源 · %d 个直播源", len(t.sites()), len(t.loaded.Lives))
					if d.EnabledType3 > 0 {
						summary += fmt.Sprintf(" · 已启用 %d 个 T3 源", d.EnabledType3)
					}
					if d.SkippedType3 > 0 {
						summary += fmt.Sprintf(" · 已跳过 %d 个 T3 站点", d.SkippedType3)
					}
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tl(summary)).FontSize(12.5).TextColor(pal.muted).Grow(1).Shrink(1).MinWidth(0)
						a.tvProbeButton(c, t, "tv-subs-probe")
					})
					if _, ok := tvConfigCenterSite(t); ok && t.companionUI() != nil {
						ui.Row(c.Key("tv-subs-netdisk-login")).Gap(10).Padding(10, 12).Radius(12).AlignItems(ui.Center).
							Background(pal.accent.Alpha(0.08)).Border(1, pal.accent.Alpha(0.28)).Children(func() {
							ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
								ui.Text(c, tl("网盘扫码登录")).FontSize(13).FontWeight(600).TextColor(pal.strong)
								ui.Text(c, tl("这个订阅的网盘片源（夸克、UC、百度、阿里等）要先扫码登录才能播")).FontSize(11.5).TextColor(pal.muted)
							})
							if tvPrimaryButton(c, "tv-subs-netdisk-go", onOff(t.netdiskBusy, "打开中…", "扫码登录"), 30) && !t.netdiskBusy {
								a.tvOpenNetdiskLogin("", nil)
							}
						})
					}
					if len(t.probes) > 0 || t.probing {
						ui.Row(c.Key("tv-subs-probes")).Wrap().Gap(6).Children(func() {
							for _, s := range t.sites() {
								ui.Row(c.Key("tv-probe:"+s.Key)).Height(24).Padding(0, 4, 0, 9).Gap(6).Radius(12).AlignItems(ui.Center).
									Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
									ui.Text(c, tl(s.Name)).FontSize(11.5).TextColor(pal.text).SingleLine().MaxWidth(120)
									tvLatencyBadge(c, t, s.Key)
								})
							}
						})
					}
					if cfg := t.loaded; len(cfg.Depots) > 1 { // snapshot: tvSelectDepot drops t.loaded
						ui.Column(c).Gap(6).Children(func() {
							ui.Text(c, tl("多仓库")).FontSize(11.5).FontWeight(600).TextColor(pal.faint)
							ui.Row(c).Wrap().Gap(6).Children(func() {
								for i, d := range cfg.Depots {
									if a.rrPill(c, fmt.Sprintf("tv-depot:%d", i), tvFirst(d.Name, fmt.Sprintf("仓库 %d", i+1)), d.URL == cfg.ActiveDepot) {
										a.tvSelectDepot(d.URL)
									}
								}
							})
						})
					}
				} else if t.configLoading {
					ui.Text(c, tl("正在载入订阅…")).FontSize(12.5).TextColor(pal.faint)
				}
				tvSectionLabel(c, "添加片源")
				if !t.hasBuiltinCineFlow() {
					tvAddCard(c, "tv-subs-builtin", "内置片源（推荐）", "11 个影视站（电影天堂、非凡、360、无尽、爱奇艺、猫眼等），不用找订阅地址", func() {
						if tvPrimaryButton(c, "tv-subs-cineflow", onOff(t.subSubmitting, "接入中…", "一键接入"), 30) && !t.subSubmitting {
							a.tvUseBuiltinCineFlow()
						}
					}, nil)
				}
				tvAddCard(c, "tv-subs-addr", "订阅地址", "别人分享的 TVBox 订阅链接，也可以粘贴整段配置", nil, func() {
					a.tvSubForm(c, t, "tv-subs", "添加", &t.dialogBoxes)
					a.tvFormats(c, t, "tv-subs-formats")
				})
				tvAddCard(c, "tv-subs-netdisk", "网盘", fmt.Sprintf("播放 OpenList（AList）或 WebDAV 里的视频，自动加载同名字幕 · 已添加 %d 个", len(t.state.Libraries)), func() {
					if a.rrPill(c, "tv-subs-remote", "连接网盘", false) {
						a.tvOpenRemoteDialog()
					}
				}, nil)
				ui.Row(c.Key("tv-subs-prefs")).Gap(8).AlignItems(ui.Center).Margin(4, 0, 0, 0).Children(func() {
					ui.Icon(c, iconSettings).Size(14, 14).TextColor(pal.faint)
					ui.Text(c, tl("去广告、TMDB 和安卓源引擎都在「设置 → 各模式专属 → 影视剧集」")).FontSize(12).TextColor(pal.faint).Grow(1).Shrink(1).MinWidth(0)
					if a.rrPill(c, "tv-subs-open-prefs", "打开设置", false) {
						t.subDialogOpen = false
						a.openModeSettings(modeTVBox)
					}
				})
			})
		})
	})
}

// tvSectionLabel heads a part of 片源管理.
func tvSectionLabel(c *ui.Context, s string) {
	ui.Text(c, tl(s)).FontSize(12).FontWeight(600).TextColor(pal.faint).Margin(6, 2, 0, 2)
}

// tvAddCard is one way of adding a source in 片源管理: its name and what
// it takes, an action beside them and a body under them, either of which may
// be nil.
func tvAddCard(c *ui.Context, key, title, desc string, action, body func()) {
	ui.Column(c.Key(key)).Gap(10).Padding(14, 16).Radius(14).AlignItems(ui.Stretch).
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(title)).FontSize(13.5).FontWeight(700).TextColor(pal.strong)
				ui.Text(c, tl(desc)).FontSize(11.5).LineHeight(1.4).TextColor(pal.muted)
			})
			if action != nil {
				action()
			}
		})
		if body != nil {
			body()
		}
	})
}

func (a *app) tvSubRow(c *ui.Context, t *tvApp, s tvbox.Subscription) {
	active := s.ID == t.activeSubID
	editing := t.editUASubID == s.ID
	ui.Column(c.Key("tv-sub-wrap:" + s.ID)).Gap(6).AlignItems(ui.Stretch).Children(func() {
		row := ui.Row(c.Key("tv-sub:"+s.ID)).Padding(10, 8, 10, 12).Gap(10).Radius(10).AlignItems(ui.Center).
			Background(onOff(active, pal.accent.Alpha(0.08), pal.raised)).Border(1, onOff(active, pal.accent.Alpha(0.35), pal.cardBorder))
		row.Children(func() {
			ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
				if active {
					ui.Icon(c, iconCheck).Size(15, 15).TextColor(pal.accent)
				}
			})
			ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Text(c, tl(tvFirst(s.Name, "未命名订阅"))).FontSize(13.5).FontWeight(600).TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0)
					if s.UserAgent != "" {
						tvProtoBadge(c, "UA")
					}
				})
				ui.Text(c, tl(s.URL)).FontSize(11.5).TextColor(pal.faint).SingleLine()
			})
			if a.rrPill(c, "tv-sub-ua:"+s.ID, onOff(s.UserAgent != "", "编辑 UA", "设置 UA"), editing) {
				if editing {
					t.editUASubID, t.editUA = "", ""
				} else {
					t.editUASubID, t.editUA = s.ID, s.UserAgent
				}
			}
			if !active {
				if ui.Button(c.Key("tv-sub-use:"+s.ID), tl("使用")).Clicked() {
					a.tvActivateSub(s)
				}
			} else if refreshIconButton(c.Key("tv-sub-refresh:"+s.ID), 14, pal.muted, "刷新订阅").Clicked() {
				a.tvRefreshConfig()
			}
			if iconButton(c.Key("tv-sub-del:"+s.ID), iconClose, 13, pal.muted, "删除订阅").Clicked() {
				if editing {
					t.editUASubID, t.editUA = "", ""
				}
				a.tvRemoveSubscription(s.ID)
			}
		})
		if editing {
			ui.Row(c.Key("tv-sub-ua-editor:"+s.ID)).Gap(6).Padding(8, 10).Radius(10).AlignItems(ui.Center).
				Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
				tvField(c, "tv-sub-ua-input-"+s.ID, &t.editUA, &t.editUABox, "自定义 User-Agent（留空使用默认）").Grow(1)
				if tvPrimaryButton(c, "tv-sub-ua-save:"+s.ID, "保存", 32) {
					a.tvUpdateSubscriptionUA(s.ID, t.editUA)
				}
				if s.UserAgent != "" && a.rrPill(c, "tv-sub-ua-clear:"+s.ID, "清除", false) {
					a.tvUpdateSubscriptionUA(s.ID, "")
				}
				if a.rrPill(c, "tv-sub-ua-cancel:"+s.ID, "取消", false) {
					t.editUASubID, t.editUA = "", ""
				}
			})
		}
	})
}
