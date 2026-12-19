package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/plugin"
)

var pluginMarketFilterOpts = []struct {
	code  string
	label string
}{
	{"all", "全部"},
	{"installed", "已安装"},
	{plugin.GroupVODDrama, "影视剧集"},
	{plugin.GroupShortVideo, "短视频"},
	{"other", "其他"},
}

func (a *app) updatablePluginItems() []plugin.MarketItem {
	if a == nil || len(a.pluginMarketItems) == 0 {
		return nil
	}
	reg := a.ensurePluginRegistry()
	if reg == nil {
		return nil
	}
	var out []plugin.MarketItem
	for _, it := range a.pluginMarketItems {
		id := strings.TrimSpace(it.ID)
		if id == "" || strings.TrimSpace(it.Version) == "" {
			continue
		}
		inst, ok := reg.Manifest(id)
		if !ok || strings.TrimSpace(inst.Version) == "" {
			continue
		}
		if plugin.CompareVersions(it.Version, inst.Version) > 0 {
			out = append(out, it)
		}
	}
	return out
}

func (a *app) pluginUpdateCount() int {
	return len(a.updatablePluginItems())
}

func (a *app) watchPluginUpdates() {
	if a == nil || testing.Testing() {
		return
	}
	go func() {
		for {
			a.post(func() {
				a.checkPluginUpdates()
			})
			time.Sleep(updateEvery)
		}
	}()
}

func (a *app) checkPluginUpdates() {
	if a == nil {
		return
	}
	a.ensurePluginRegistry()
	a.refreshPluginMarket(false)
}

func (a *app) ensurePluginMarketLoaded() {
	if a.pluginMarketSeeded {
		return
	}
	a.pluginMarketSeeded = true
	if len(a.pluginMarketItems) == 0 {
		a.pluginMarketItems = plugin.SeedMarketItems()
	}
	a.refreshPluginMarket(false)
}

// digestMarketSourceURL serves video-digest package updates independently of
// MyDouyin releases.
const digestMarketSourceURL = "https://raw.githubusercontent.com/randomartlab/mydouyin-video-digest/main/index.json"

func (a *app) refreshPluginMarket(showToast bool) {
	if a.pluginMarketLoading {
		return
	}
	a.pluginMarketLoading = true
	sources := slices.Clone(a.pluginMarketURLs)
	if !testing.Testing() && !slices.Contains(sources, digestMarketSourceURL) {
		sources = append(sources, digestMarketSourceURL)
	}
	proxyURL := strings.TrimSpace(a.proxyURL)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		hc := plugin.NewMarketHTTPClient(proxyURL)
		items, err := plugin.FetchMarket(ctx, hc, sources)
		a.post(func() {
			a.pluginMarketLoading = false
			if len(items) > 0 {
				a.pluginMarketItems = items
				a.pluginMarketSeeded = true
			}
			if a.pluginAutoUpdate {
				a.autoInstallUpdatablePlugins()
			}
			if showToast {
				if err != nil {
					a.toast = "刷新市场源部分失败：" + err.Error()
				} else {
					a.toast = fmt.Sprintf("插件市场已刷新（共 %d 款插件）", len(a.pluginMarketItems))
				}
			}
		})
	}()
}

func marketItemLabel(it plugin.MarketItem) string {
	if uiEnglish.Load() {
		if s := strings.TrimSpace(it.LabelEn); s != "" {
			return s
		}
		if s := strings.TrimSpace(it.Name); s != "" && !hasHan(s) {
			return s
		}
		return it.ID
	}
	return pluginFirstNonEmpty(it.Label, it.Name, it.ID)
}

func marketItemDesc(it plugin.MarketItem) string {
	if uiEnglish.Load() {
		if s := strings.TrimSpace(it.DescriptionEn); s != "" {
			return s
		}
		if !hasHan(it.Description) && strings.TrimSpace(it.Description) != "" {
			return it.Description
		}
		return "One-click moejs streaming platform plugin"
	}
	if s := strings.TrimSpace(it.Description); s != "" {
		return s
	}
	return "基于 moejs 运行时的流媒体平台扩展插件"
}

func marketItemTags(it plugin.MarketItem) []string {
	if uiEnglish.Load() {
		if len(it.TagsEn) > 0 {
			return it.TagsEn
		}
		var out []string
		for _, t := range it.Tags {
			tr := tl(t)
			if !hasHan(tr) {
				out = append(out, tr)
			}
		}
		return out
	}
	if len(it.Tags) > 0 {
		return it.Tags
	}
	var out []string
	for _, capName := range it.Capabilities {
		switch capName {
		case plugin.CapAISearch:
			out = append(out, "AI 找片")
		case plugin.CapShortDrama:
			out = append(out, "竖屏短剧")
		case plugin.CapCalendar:
			out = append(out, "追剧周表")
		case plugin.CapDanmaku:
			out = append(out, "弹幕")
		}
	}
	return out
}

func marketMatchesGroupFilter(group, filterCode string, installed bool) bool {
	switch filterCode {
	case "", "all":
		return true
	case "installed":
		return installed
	case plugin.GroupVODDrama:
		return group == "" || group == plugin.GroupVODDrama
	case plugin.GroupShortVideo:
		return group == plugin.GroupShortVideo || group == plugin.GroupHongguo
	case "other":
		return group != "" && group != plugin.GroupVODDrama && group != plugin.GroupShortVideo && group != plugin.GroupHongguo
	default:
		return group == filterCode
	}
}

func (a *app) settingsPluginsBody(s *settingsUI) {
	c := s.c
	a.ensurePluginMarketLoaded()

	installedMap := map[string]plugin.Manifest{}
	for _, m := range a.ensurePluginRegistry().Manifests() {
		installedMap[m.ID] = m
	}

	if s.searching() {
		s.group("插件市场", func() {
			s.row("自动静默更新", "后台检测到新版插件时自动下载并热更新，不打断正在播放的视频", func() {
				if ui.Switch(c.Key("plg-auto-upd-srch"), &a.pluginAutoUpdate).Label(tl("自动静默更新开关")).Changed() && a.pluginAutoUpdate {
					a.autoInstallUpdatablePlugins()
				}
			})
			for _, it := range a.mergedMarketItems(installedMap) {
				it := it
				inst, isInstalled := installedMap[it.ID]
				a.renderMarketSearchRow(s, it, inst, isInstalled)
			}
		})
		return
	}

	updatable := a.updatablePluginItems()
	updCount := len(updatable)
	updatingAny := false
	for _, it := range updatable {
		if a.pluginInstalling != nil && a.pluginInstalling[strings.TrimSpace(it.ID)] {
			updatingAny = true
			break
		}
	}

	// 1. Direct URL / GitHub / Market index pull bar
	ui.Column(c.Key("plg-mkt-pull-card")).Padding(14, 16, 14, 16).Gap(10).Radius(12).
		Background(pal.hover).Border(1, pal.hairline).Children(func() {
		ui.Row(c.Key("plg-mkt-title-row")).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, tl("直链拉取与市场源")).FontSize(13).FontWeight(600).TextColor(pal.strong).Grow(1).SingleLine()
			if updCount > 0 {
				marketPill(c, fmt.Sprintf("有 %d 款可更新", updCount), pal.accent.Alpha(0.18), pal.accent)
				updAllKey := onOff(updatingAny, "更新中…", "全部更新")
				updAllBtn := ui.ButtonBase(c.Key("plg-mkt-upd-all")).Height(24).PaddingX(10).Radius(6).Center().
					FocusRing(false).Disabled(updatingAny).Label(tl(updAllKey))
				if !updatingAny {
					updAllBtn.Background(onOff(updAllBtn.Hovered() || updAllBtn.FocusVisible(), pal.accent.Alpha(0.88), pal.accent))
				} else {
					updAllBtn.Background(pal.press).Border(1, pal.hairline)
				}
				updAllBtn.Children(func() {
					ui.Text(c, tl(updAllKey)).FontSize(11.5).FontWeight(600).
						TextColor(onOff(updatingAny, pal.muted, ui.Hex("#ffffff"))).SingleLine()
				})
				if updAllBtn.Clicked() && !updatingAny {
					a.updateAllPlugins(false)
				}
			}
			ui.Text(c, tl(fmt.Sprintf("已安装 %d 款", len(installedMap)))).FontSize(11.5).TextColor(pal.muted).SingleLine()
		})

		ui.Row(c.Key("plg-mkt-url-row")).Gap(8).AlignItems(ui.Center).Children(func() {
			focused := c.Focused(a.pluginMarketURLBox)
			ui.Row(c.Key("plg-mkt-url-wrap")).Grow(1).MinWidth(0).Height(34).PaddingX(10).Gap(6).Radius(8).AlignItems(ui.Center).
				Background(pal.searchTint).Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
				ui.Icon(c, iconSettingsNetwork).Size(14, 14).TextColor(pal.muted)
				in := ui.TextInputBase(c.Key("plg-mkt-url-in"), &a.pluginMarketDraft).Bind(&a.pluginMarketURLBox).
					Grow(1).MinWidth(0).Placeholder(tl("输入插件链接、GitHub 仓库地址或市场源 JSON…")).
					FontSize(12.5).Label(tl("插件链接或市场源地址"))
				if a.pluginMarketDraft != "" {
					if iconButton(c.Key("plg-mkt-url-clear"), iconClose, 11, pal.muted, "清空输入").Clicked() {
						a.pluginMarketDraft = ""
					}
				}
				if in.Submitted() && strings.TrimSpace(a.pluginMarketDraft) != "" && !a.pluginURLPulling {
					a.pullFromURLInput(a.pluginMarketDraft)
				}
			})

			canPull := strings.TrimSpace(a.pluginMarketDraft) != "" && !a.pluginURLPulling
			pullLabel := onOff(a.pluginURLPulling, "拉取中…", "拉取安装")
			pullBtn := ui.ButtonBase(c.Key("plg-mkt-url-btn")).Height(34).PaddingX(14).Radius(8).Center().FocusRing(false).
				Disabled(!canPull).Label(tl(pullLabel))
			if canPull {
				pullBtn.Background(onOff(pullBtn.Hovered() || pullBtn.FocusVisible(), pal.accent.Alpha(0.88), pal.accent))
			} else {
				pullBtn.Background(pal.press).Border(1, pal.hairline)
			}
			pullBtn.Children(func() {
				ui.Text(c, tl(pullLabel)).FontSize(12.5).FontWeight(600).
					TextColor(onOff(canPull, ui.Hex("#ffffff"), pal.muted)).SingleLine()
			})
			if pullBtn.Clicked() && canPull {
				a.pullFromURLInput(a.pluginMarketDraft)
			}
		})

		// Filter bar
		curFilter := a.pluginMarketFilter
		if curFilter == "" {
			curFilter = "all"
		}
		var filterLabels []string
		var curLabel string
		for _, f := range pluginMarketFilterOpts {
			filterLabels = append(filterLabels, f.label)
			if f.code == curFilter {
				curLabel = f.label
			}
		}
		if curLabel == "" {
			curLabel = pluginMarketFilterOpts[0].label
		}
		ui.Row(c.Key("plg-mkt-filter-row")).AlignItems(ui.Center).Gap(8).Children(func() {
			s.seg("plg-mkt-filter", "插件分类筛选", curLabel, filterLabels, func(picked string) {
				for _, f := range pluginMarketFilterOpts {
					if f.label == picked {
						a.pluginMarketFilter = f.code
						break
					}
				}
			})
		})

		ui.Box(c).Height(1).Background(pal.hairline)
		ui.Row(c.Key("plg-mkt-auto-upd-row")).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl("自动静默更新")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
				ui.Text(c, tl("后台检测到新版插件时自动下载并热更新，不打断正在播放的视频")).FontSize(11.5).TextColor(pal.muted)
			})
			if ui.Switch(c.Key("plg-auto-upd"), &a.pluginAutoUpdate).Label(tl("自动静默更新开关")).Changed() && a.pluginAutoUpdate {
				a.autoInstallUpdatablePlugins()
			}
		})
	})

	// 2. Custom subscribed market URLs (if any added by user)
	if len(a.pluginMarketURLs) > 0 {
		ui.Text(c, tl("自定义市场订阅源")).FontSize(12).FontWeight(600).TextColor(pal.muted).Margin(16, 4, 8, 4)
		ui.Column(c.Key("plg-mkt-sources")).Radius(12).Background(pal.hover).Border(1, pal.hairline).Clip().Children(func() {
			for i, srcURL := range a.pluginMarketURLs {
				srcURL := srcURL
				if i > 0 {
					ui.Box(c).Height(1).Background(pal.hairline)
				}
				ui.Row(c.Key("plg-mkt-src-"+srcURL)).Padding(10, 14, 10, 14).Gap(10).AlignItems(ui.Center).Children(func() {
					rawText(c, srcURL).FontSize(12).TextColor(pal.text).Grow(1).Shrink(1).MinWidth(0).SingleLine()
					if ui.Button(c.Key("plg-mkt-src-rm-"+srcURL), tl("移除源")).Clicked() {
						a.pluginMarketURLs = slices.DeleteFunc(slices.Clone(a.pluginMarketURLs), func(u string) bool { return u == srcURL })
						a.refreshPluginMarket(true)
					}
				})
			}
		})
	}

	// 3. Market plugin cards
	ui.Text(c, tl("插件列表")).FontSize(12).FontWeight(600).TextColor(pal.muted).Margin(16, 4, 8, 4)
	allItems := a.mergedMarketItems(installedMap)
	var visible []plugin.MarketItem
	for _, it := range allItems {
		_, isInstalled := installedMap[it.ID]
		if marketMatchesGroupFilter(it.Group, a.pluginMarketFilter, isInstalled) {
			visible = append(visible, it)
		}
	}

	if len(visible) == 0 {
		ui.Column(c.Key("plg-mkt-empty")).Padding(28, 16, 28, 16).Radius(12).AlignItems(ui.Center).
			Background(pal.hover).Border(1, pal.hairline).Children(func() {
			ui.Text(c, tl("暂无匹配的插件")).FontSize(13).TextColor(pal.muted)
		})
		return
	}

	ui.Column(c.Key("plg-mkt-list")).Gap(10).Children(func() {
		for _, it := range visible {
			it := it
			inst, isInstalled := installedMap[it.ID]
			a.renderMarketCard(c, it, inst, isInstalled)
		}
	})
}

func (a *app) mergedMarketItems(installedMap map[string]plugin.Manifest) []plugin.MarketItem {
	items := slices.Clone(a.pluginMarketItems)
	if len(items) == 0 {
		items = plugin.SeedMarketItems()
	}
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		seen[it.ID] = true
	}
	// Append any locally or URL-installed plugins not present in market index.
	for _, m := range a.ensurePluginRegistry().Manifests() {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		items = append(items, plugin.MarketItem{
			ID:           m.ID,
			Name:         m.Name,
			Label:        m.Label,
			Version:      pluginFirstNonEmpty(m.Version, "1.0.0"),
			Group:        m.EffectiveGroup(),
			AccentColor:  m.EffectiveAccent(),
			Capabilities: slices.Clone(m.Capabilities),
			IconPNG:      m.PNGBytes,
		})
	}
	return items
}

func (a *app) renderMarketSearchRow(s *settingsUI, it plugin.MarketItem, inst plugin.Manifest, isInstalled bool) {
	c := s.c
	label := marketItemLabel(it)
	desc := marketItemDesc(it)
	pulling := a.pluginInstalling != nil && a.pluginInstalling[it.ID]
	hasUpdate := isInstalled && it.Version != "" && inst.Version != "" && plugin.CompareVersions(it.Version, inst.Version) > 0
	s.row(label, desc, func() {
		ui.Row(c.Key("plg-srch-act-" + it.ID)).Gap(8).AlignItems(ui.Center).Children(func() {
			if !isInstalled {
				btnLbl := onOff(pulling, "安装中…", "一键安装")
				if ui.Button(c.Key("plg-srch-inst-"+it.ID), tl(btnLbl)).Disabled(pulling).Clicked() {
					a.pullAndInstallMarketItem(it)
				}
			} else {
				if hasUpdate {
					updLbl := onOff(pulling, "安装中…", "更新")
					if ui.Button(c.Key("plg-srch-upd-"+it.ID), tl(updLbl)).Disabled(pulling).Clicked() {
						a.pullAndInstallMarketItem(it)
					}
				}
				a.marketOpenButton(c, "plg-srch-open-", inst)
				if ui.Button(c.Key("plg-srch-rm-"+it.ID), tl("卸载")).Disabled(pulling).Clicked() {
					a.uninstallPlugin(it.ID)
				}
			}
		})
	})
}

func (a *app) marketOpenButton(c *ui.Context, prefix string, inst plugin.Manifest) {
	if inst.IsPlayerExtension() {
		if ui.Button(c.Key(prefix+inst.ID), tl("配置模型")).Clicked() {
			a.openSettings(settingsDigest)
		}
		return
	}
	if ui.Button(c.Key(prefix+inst.ID), tl("打开")).Clicked() {
		a.settingsOpen = false
		a.switchMode(pluginMode(inst.ID))
	}
}

func (a *app) renderMarketCard(c *ui.Context, it plugin.MarketItem, inst plugin.Manifest, isInstalled bool) {
	accentHex := strings.TrimSpace(it.AccentColor)
	if accentHex == "" {
		accentHex = "#6366F1"
	}
	accent := parsePluginAccent(accentHex)
	label := marketItemLabel(it)
	desc := marketItemDesc(it)
	tags := marketItemTags(it)
	pulling := a.pluginInstalling != nil && a.pluginInstalling[it.ID]
	verifying := a.pluginVerifying != nil && a.pluginVerifying[it.ID]

	verText := strings.TrimSpace(it.Version)
	if isInstalled && strings.TrimSpace(inst.Version) != "" {
		verText = strings.TrimSpace(inst.Version)
	}
	if verText != "" && !strings.HasPrefix(verText, "v") {
		verText = "v" + verText
	}
	hasUpdate := isInstalled && it.Version != "" && inst.Version != "" && plugin.CompareVersions(it.Version, inst.Version) > 0

	ui.Row(c.Key("plg-card-"+it.ID)).Padding(14, 16, 14, 14).Gap(14).Radius(12).AlignItems(ui.Center).
		Background(pal.hover).Border(1, onOff(isInstalled, accent.Alpha(0.32), pal.hairline)).Children(func() {
		// Signature brand accent strip
		ui.Box(c).Width(3).Height(38).Radius(2).Background(accent)

		// 38x38 Platform Icon or Brand Monogram Tile
		var iconBytes []byte
		if isInstalled && len(inst.PNGBytes) > 0 {
			iconBytes = inst.PNGBytes
		} else if len(it.IconPNG) > 0 {
			iconBytes = it.IconPNG
		}
		if len(iconBytes) > 0 {
			if bmp := decodePluginLogoBitmap(iconBytes); bmp != nil {
				ui.Image(c, bmp).Size(38, 38).Radius(10)
			}
		} else {
			firstCh := "P"
			if r, _ := utf8.DecodeRuneInString(label); r != utf8.RuneError {
				firstCh = strings.ToUpper(string(r))
			}
			ui.Box(c).Size(38, 38).Radius(10).Center().Background(accent.Alpha(0.18)).Border(1, accent.Alpha(0.4)).Children(func() {
				rawText(c, firstCh).FontSize(16).FontWeight(700).TextColor(accent)
			})
		}

		// Middle info column
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(5).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
				rawText(c, label).FontSize(14).FontWeight(650).TextColor(pal.strong).SingleLine()
				if verText != "" {
					rawText(c, verText).FontSize(11.5).TextColor(pal.muted).SingleLine()
				}
				if it.Official {
					marketPill(c, "官方精选", accent.Alpha(0.15), accent)
				}
				if hasUpdate {
					marketPill(c, "有更新", pal.accent.Alpha(0.18), pal.accent)
				} else if isInstalled {
					okCol := ui.Hex("#10B981")
					marketPill(c, "已安装", okCol.Alpha(0.16), okCol)
				}
			})

			rawText(c, desc).FontSize(12).TextColor(pal.muted).MaxLines(2)

			if len(tags) > 0 {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					for _, tag := range tags {
						if strings.EqualFold(tag, "官方精选") || strings.EqualFold(tag, "Official") {
							continue
						}
						ui.Box(c).Height(19).PaddingX(7).Radius(5).Center().
							Background(onOff(pal.dark, ui.RGBA(255, 255, 255, 0.05), ui.RGBA(17, 20, 30, 0.05))).
							Border(1, pal.hairline).Children(func() {
							rawText(c, tag).FontSize(10.5).TextColor(pal.muted).SingleLine()
						})
					}
				})
			}
		})

		// Right action buttons
		ui.Row(c.Key("plg-act-" + it.ID)).Gap(7).AlignItems(ui.Center).Children(func() {
			if !isInstalled {
				btnKey := onOff(pulling, "安装中…", "一键安装")
				btn := ui.ButtonBase(c.Key("plg-install-" + it.ID)).Height(32).PaddingX(14).Radius(8).Center().
					FocusRing(false).Disabled(pulling).Label(tl(btnKey))
				if !pulling {
					btn.Background(onOff(btn.Hovered() || btn.FocusVisible(), accent.Alpha(0.88), accent))
				} else {
					btn.Background(pal.press).Border(1, pal.hairline)
				}
				btn.Children(func() {
					ui.Text(c, tl(btnKey)).FontSize(12.5).FontWeight(600).
						TextColor(onOff(pulling, pal.muted, ui.Hex("#ffffff"))).SingleLine()
				})
				if btn.Clicked() && !pulling {
					a.pullAndInstallMarketItem(it)
				}
				return
			}

			if hasUpdate {
				updKey := onOff(pulling, "安装中…", "更新")
				updBtn := ui.ButtonBase(c.Key("plg-upd-" + it.ID)).Height(30).PaddingX(12).Radius(8).Center().
					FocusRing(false).Disabled(pulling).Label(tl(updKey))
				updBtn.Background(onOff(pulling, pal.press, accent))
				updBtn.Children(func() {
					ui.Text(c, tl(updKey)).FontSize(12).FontWeight(600).
						TextColor(onOff(pulling, pal.muted, ui.Hex("#ffffff"))).SingleLine()
				})
				if updBtn.Clicked() && !pulling {
					a.pullAndInstallMarketItem(it)
				}
			}

			a.marketOpenButton(c, "plg-open-", inst)
			verifyLbl := onOff(verifying, "校验中…", "自检")
			if ui.Button(c.Key("plg-verify-"+it.ID), tl(verifyLbl)).Disabled(verifying).Clicked() {
				a.verifyPluginAsync(it.ID)
			}
			if ui.Button(c.Key("plg-rm-"+it.ID), tl("卸载")).Disabled(pulling).Clicked() {
				a.uninstallPlugin(it.ID)
			}
		})
	})
}

func marketPill(c *ui.Context, key string, bg, fg ui.Color) {
	ui.Box(c).Height(18).PaddingX(6).Radius(5).Center().Background(bg).Children(func() {
		ui.Text(c, tl(key)).FontSize(10.5).FontWeight(600).TextColor(fg).SingleLine()
	})
}

func (a *app) pullAndInstallMarketItem(it plugin.MarketItem) {
	id := strings.TrimSpace(it.ID)
	if id == "" {
		return
	}
	if a.pluginInstalling == nil {
		a.pluginInstalling = map[string]bool{}
	}
	if a.pluginInstalling[id] {
		return
	}
	a.pluginInstalling[id] = true
	proxyURL := strings.TrimSpace(a.proxyURL)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		hc := plugin.NewMarketHTTPClient(proxyURL)
		bundle, err := plugin.PullMarketItem(ctx, hc, it)
		a.post(func() {
			if a.pluginInstalling != nil {
				delete(a.pluginInstalling, id)
			}
			if err != nil {
				a.toast = "拉取插件失败：" + err.Error()
				return
			}
			if _, ierr := a.applyInstalledBundle(bundle); ierr != nil {
				a.toast = "安装插件失败：" + ierr.Error()
			}
		})
	}()
}

func (a *app) pullFromURLInput(rawInput string) {
	target := strings.TrimSpace(rawInput)
	if target == "" || a.pluginURLPulling {
		return
	}
	a.pluginURLPulling = true
	proxyURL := strings.TrimSpace(a.proxyURL)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		hc := plugin.NewMarketHTTPClient(proxyURL)

		// 1. Check if URL is a MarketIndex subscription JSON (contains "plugins": [...]).
		if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
			if idx, merr := plugin.FetchMarketIndex(ctx, hc, target); merr == nil && len(idx.Plugins) > 0 {
				a.post(func() {
					a.pluginURLPulling = false
					a.pluginMarketDraft = ""
					if !slices.Contains(a.pluginMarketURLs, target) {
						a.pluginMarketURLs = append(a.pluginMarketURLs, target)
					}
					a.refreshPluginMarket(false)
					a.toast = fmt.Sprintf("已添加插件市场源（发现 %d 款插件）", len(idx.Plugins))
				})
				return
			}
		}

		// 2. Otherwise pull as a direct plugin URL (GitHub repo/tree, .zip/.mdp, or manifest.json) or local path.
		var (
			bundle plugin.Bundle
			err    error
		)
		if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
			bundle, err = plugin.PullBundleFromURL(ctx, hc, target)
		} else {
			bundle, err = plugin.BundleFromPath(target)
		}
		a.post(func() {
			a.pluginURLPulling = false
			if err != nil {
				a.toast = "拉取安装失败：" + err.Error()
				return
			}
			m, ierr := a.applyInstalledBundle(bundle)
			if ierr != nil {
				a.toast = "安装插件失败：" + ierr.Error()
				return
			}
			a.pluginMarketDraft = ""
			a.toast = fmt.Sprintf("已拉取并安装：%s", pluginDisplayLabel(m))
		})
	}()
}

func (a *app) autoInstallUpdatablePlugins() {
	a.updateAllPlugins(true)
}

func (a *app) updateAllPlugins(silent bool) {
	items := a.updatablePluginItems()
	if len(items) == 0 {
		return
	}
	if a.pluginInstalling == nil {
		a.pluginInstalling = map[string]bool{}
	}
	proxyURL := strings.TrimSpace(a.proxyURL)
	for _, it := range items {
		it := it
		id := strings.TrimSpace(it.ID)
		if id == "" || a.pluginInstalling[id] {
			continue
		}
		a.pluginInstalling[id] = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			hc := plugin.NewMarketHTTPClient(proxyURL)
			bundle, err := plugin.PullMarketItem(ctx, hc, it)
			a.post(func() {
				if a.pluginInstalling != nil {
					delete(a.pluginInstalling, id)
				}
				if err != nil {
					if !silent {
						a.toast = "拉取插件失败：" + err.Error()
					}
					return
				}
				if reg := a.ensurePluginRegistry(); reg != nil {
					if cur, ok := reg.Manifest(id); ok && cur.Version != "" {
						if it.Version != "" && plugin.CompareVersions(it.Version, cur.Version) <= 0 {
							return
						}
						var bm plugin.Manifest
						if json.Unmarshal(bundle.ManifestJSON, &bm) == nil && bm.Version != "" && plugin.CompareVersions(bm.Version, cur.Version) <= 0 {
							return
						}
					}
				}
				if _, ierr := a.applyInstalledBundleOpts(bundle, silent); ierr != nil && !silent {
					a.toast = "安装插件失败：" + ierr.Error()
				}
			})
		}()
	}
}

func (a *app) applyInstalledBundle(bundle plugin.Bundle) (plugin.Manifest, error) {
	return a.applyInstalledBundleOpts(bundle, false)
}

func (a *app) applyInstalledBundleOpts(bundle plugin.Bundle, silent bool) (plugin.Manifest, error) {
	reg := a.ensurePluginRegistry()
	if reg == nil {
		return plugin.Manifest{}, fmt.Errorf("插件注册表未就绪")
	}
	if silent && a.plugins != nil {
		if prev := a.plugins[strings.TrimSpace(bundle.ID)]; prev != nil && prev.hist != nil {
			_ = prev.hist.Flush()
		}
	}
	m, err := reg.Install(bundle)
	if err != nil {
		return plugin.Manifest{}, err
	}
	if a.digest.extensionID == m.ID {
		a.closeVideoDigest()
	}
	if !m.IsPlayerExtension() {
		internPluginManifest(m)
		hub.RegisterSource(hub.Source(m.ID), pluginDisplayLabel(m))
	}
	if a.plugins != nil {
		if prev := a.plugins[m.ID]; prev != nil {
			if silent && prev.player != nil {
				if prev.hist != nil {
					_ = prev.hist.Flush()
				}
				a.ensurePlugin(m.ID)
			} else {
				a.pluginSuspend(m.ID)
				if prev.hist != nil {
					_ = prev.hist.Flush()
				}
				delete(a.plugins, m.ID)
			}
		}
	}
	if a.pluginLogos != nil {
		delete(a.pluginLogos, m.ID)
	}
	a.modes.reg = reg
	if !silent {
		a.toast = fmt.Sprintf("已安装插件：%s", pluginDisplayLabel(m))
	}
	return m, nil
}

func (a *app) verifyPluginAsync(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	if a.pluginVerifying == nil {
		a.pluginVerifying = map[string]bool{}
	}
	if a.pluginVerifying[id] {
		return
	}
	a.pluginVerifying[id] = true
	reg := a.ensurePluginRegistry()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var msg string
		inst, err := reg.Open(id)
		if err != nil {
			msg = fmt.Sprintf("校验 %s 失败：%v", id, err)
		} else {
			rep := plugin.Verify(ctx, inst, true)
			if rep.OK {
				msg = fmt.Sprintf("校验通过：%s（%d 项检查通过）", pluginDisplayLabel(inst.Manifest()), len(rep.Steps))
			} else {
				var reason string
				for _, st := range rep.Steps {
					if !st.OK {
						reason = st.Name + ": " + st.Error
						break
					}
				}
				msg = fmt.Sprintf("校验未通过：%s（%s）", id, reason)
			}
		}
		a.post(func() {
			if a.pluginVerifying != nil {
				delete(a.pluginVerifying, id)
			}
			a.toast = msg
		})
	}()
}

func (a *app) uninstallPlugin(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	reg := a.ensurePluginRegistry()
	if reg == nil {
		return
	}
	prevManifest, _ := reg.Manifest(id)
	if err := reg.Uninstall(id); err != nil {
		a.toast = "卸载插件失败：" + err.Error()
		return
	}
	if a.plugins != nil {
		if p := a.plugins[id]; p != nil {
			a.pluginSuspend(id)
			if p.hist != nil {
				_ = p.hist.Flush()
			}
		}
		delete(a.plugins, id)
	}
	if a.pluginLogos != nil {
		delete(a.pluginLogos, id)
	}
	if a.digest.extensionID == id {
		a.closeVideoDigest()
	}
	if prevManifest.IsPlayerExtension() {
		a.toast = fmt.Sprintf("已卸载插件：%s", pluginDisplayLabel(prevManifest))
		return
	}
	hub.UnregisterSource(hub.Source(id))
	if a.mode == pluginMode(id) {
		a.switchMode(modeDouyin)
	}
	if a.split.side == pluginMode(id) {
		a.splitClose()
	}
	a.toast = fmt.Sprintf("已卸载插件：%s", pluginDisplayLabel(prevManifest))
}
