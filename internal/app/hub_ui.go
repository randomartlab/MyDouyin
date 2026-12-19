package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/hub"
	livepkg "douyin/internal/live"
	"douyin/internal/media"
	"douyin/internal/rr"
	"douyin/internal/yt"

	"github.com/egoist/mygo/ui"
)

// openHubLog opens hub.json beside the settings, or keeps it in memory when
// there is no settings file (tests, a settings-less run).
func (a *app) openHubLog() {
	path := ""
	if a.settingsFile != "" {
		path = filepath.Join(filepath.Dir(a.settingsFile), "hub.json")
	}
	l, err := hub.OpenLog(path)
	if err != nil {
		log.Printf("douyin: hub history: %v", err)
		l, _ = hub.OpenLog("")
	}
	a.hub = l
}

// recordItem puts one played video or series on the cross-mode timeline.
func (a *app) recordItem(it hub.Item) {
	if a.hub == nil || it.ID == "" {
		return
	}
	a.hub.Record(it)
	a.hubRev++
	a.hubLast = it
	a.companionClientHistoryChanged()
}

// currentHubSource is the hub source the active mode stands for.
func (a *app) currentHubSource() hub.Source { return a.modeHubSource(a.mode) }

// modeHubSource is the hub source m stands for.
func modeHubSource(m appMode) hub.Source {
	if m.isPlugin() {
		return hub.Source(m.String())
	}
	switch m {
	case modeHongguo:
		return hub.Hongguo
	case modeTikTok:
		return hub.TikTok
	case modeBili:
		return hub.Bili
	case modeYouTube:
		return hub.YouTube
	case modeRenren:
		return hub.Renren
	case modeTVBox:
		return hub.TVBox
	case modeFanqie:
		return hub.Fanqie
	case modeLive:
		return hub.Live
	case modeXimalaya:
		return hub.Ximalaya
	}
	return hub.Douyin
}

func (a *app) modeHubSource(m appMode) hub.Source {
	if m.isPlugin() {
		return hub.Source(a.resolvePluginID(m))
	}
	return modeHubSource(m)
}

var builtinHubSources = []hub.Source{
	hub.Douyin,
	hub.Hongguo,
	hub.TikTok,
	hub.Bili,
	hub.YouTube,
	hub.Renren,
	hub.TVBox,
	hub.Fanqie,
	hub.Live,
	hub.Ximalaya,
}

func (a *app) allHubSources() []hub.Source {
	pms := a.pluginManifests()
	out := make([]hub.Source, 0, len(builtinHubSources)+len(pms))
	out = append(out, builtinHubSources...)
	for _, m := range pms {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		src := hub.Source(id)
		if !slices.Contains(out, src) {
			out = append(out, src)
		}
	}
	return out
}

func (a *app) hubSourceLabel(src hub.Source) string {
	if m, ok := a.lookupPluginManifest(string(src)); ok {
		return pluginDisplayLabel(m)
	}
	return src.Label()
}

// shortVideoSource is whose feed the shared short-video surface is showing.
func (a *app) shortVideoSource() hub.Source {
	if a.isTikTok() {
		return hub.TikTok
	}
	return hub.Douyin
}

// hgRecordWatch puts a drama episode on the cross-mode timeline.
func (a *app) hgRecordWatch(series hg.Series, ep hg.Episode, pos, dur time.Duration) {
	if dur <= 0 {
		dur = ep.Duration
	}
	a.recordItem(hub.Item{
		Source: hub.Hongguo, ID: series.ID, Episode: ep.Index,
		Title: series.Title, Cover: series.CoverURL,
		Duration: dur, Progress: pos,
	})
}

// hubEverywhereRow is the dropdown row that searches every source for the
// typed text at once. Each mode's dropdown puts it under its own suggestions:
// first in the list, it was the row a quick press hit, and that turned a
// search meant for this mode into a slower one over every source (#172).
func (a *app) hubEverywhereRow(c *ui.Context, q string) {
	if a.hub == nil || q == "" {
		return
	}
	row := ui.Row(c.Key("hub-everywhere")).Height(34).PaddingX(10).Gap(8).Radius(8).
		AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl("在所有来源中搜索"))
	if row.Hovered() {
		row.Background(pal.hover)
	}
	row.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			a.openHubSearch(q)
			return true
		}
		return false
	})
	row.Children(func() {
		ui.Icon(c, iconGlobe).Size(13, 13).TextColor(pal.accent)
		ui.Text(c, tl("在所有来源中搜索「"+q+"」")).FontSize(13).TextColor(pal.accent).
			SingleLine().Grow(1).Shrink(1).MinWidth(0)
	})
}

const (
	hubRecentCollapsedLimit = 10
	hubRecentExpandedLimit  = 30
)

func hubRecentChipStyle(source hub.Source, src ui.Color, hovered bool) (bg, border ui.Color) {
	// Keep the brand dot, but separate sources with similar reds on the larger chip surface.
	switch source {
	case hub.Bili:
		src = ui.Hex("#00aeec")
	case hub.Douyin:
		src = ui.Hex("#b471ff")
	case hub.Hongguo:
		src = ui.Hex("#ed609e")
	case hub.Ximalaya:
		src = ui.Hex("#f59e0b")
	}
	base := onOff(pal.dark, ui.Hex("#242630"), ui.Hex("#f3f4f8"))
	tint := onOff(pal.dark, float32(0.21), 0.14)
	bdAlpha := onOff(pal.dark, float32(0.30), 0.28)
	if hovered {
		tint = onOff(pal.dark, float32(0.32), 0.24)
		bdAlpha = onOff(pal.dark, float32(0.58), 0.54)
	}
	return base.Mix(src, tint), src.Alpha(bdAlpha)
}

func (a *app) searchHistory(src hub.Source) hub.SearchHistory {
	return hub.SearchHistory{Log: a.hub, Source: src, Isolated: a.isolatedSearch}
}

func (a *app) toggleSearchIsolation(src hub.Source) {
	if a.isolatedSearch[src] {
		delete(a.isolatedSearch, src)
	} else {
		if a.isolatedSearch == nil {
			a.isolatedSearch = make(map[hub.Source]bool)
		}
		a.isolatedSearch[src] = true
	}
	a.hubUI.recentExpanded = false
	a.saveSettings()
}

// hubRecentRows shows recent searches as wrapping color-coded chips (#545).
func (a *app) hubRecentRows(c *ui.Context, history hub.SearchHistory, pick func(string)) {
	recent := history.Searches(hubRecentExpandedLimit)
	if len(recent) == 0 {
		a.hubUI.recentExpanded = false
		return
	}
	hasMore := len(recent) > hubRecentCollapsedLimit
	if !hasMore {
		a.hubUI.recentExpanded = false
	}
	shown := recent
	if hasMore && !a.hubUI.recentExpanded {
		shown = recent[:hubRecentCollapsedLimit]
	}

	ui.Row(c.Key("hub-recent-head")).Margin(2, 8, 2, 8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("搜索历史")).FontSize(12).FontWeight(600).TextColor(pal.faint).Grow(1)
		isolated := a.isolatedSearch[history.Source]
		hubPressText(c, "hub-recent-isolate", onOff(isolated, "本模式独立", "跨模式共享"), onOff(isolated, "关闭独立搜索历史", "开启独立搜索历史"), func() {
			a.toggleSearchIsolation(history.Source)
		})
		hubPressText(c, "hub-recent-clear", "清空", "清空搜索历史", func() {
			a.hubUI.recentExpanded = false
			history.ForgetSearch("")
		})
	})
	ui.Row(c.Key("hub-recent-chips")).Wrap().Gap(6).Padding(4, 8, 8, 8).AlignItems(ui.Center).Children(func() {
		for _, s := range shown {
			text := s.Text
			srcColor := a.hubSourceColor(s.Source)
			srcLabel := a.hubSourceLabel(s.Source)
			chip := ui.Row(c.Key("hub-recent:"+text)).Height(28).Padding(0, 5, 0, 9).Gap(5).Radius(8).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl(text)).Tooltip(tl(srcLabel))
			hovered := chip.Hovered()
			bg, bd := hubRecentChipStyle(s.Source, srcColor, hovered)
			chip.Background(bg).Border(1, bd)
			chip.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					pick(text)
					return true
				}
				return false
			})
			chip.Children(func() {
				ui.Box(c).Width(6).Height(6).Radius(3).Shrink(0).Background(srcColor)
				ui.Text(c, tl(text)).FontSize(12.5).TextColor(pal.text).SingleLine().MaxWidth(160)
				x := ui.Box(c.Key("hub-forget:" + text)).Width(16).Height(16).Radius(8).Center().Shrink(0).
					Cursor(ui.CursorPointer).Label(tl("删除 " + text)).KeepFocus()
				if x.Hovered() {
					x.Background(pal.tabHoverBg)
				}
				x.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						history.ForgetSearch(text)
						return true
					}
					return false
				})
				x.Children(func() {
					ui.Icon(c, iconClose).Size(9, 9).TextColor(onOff(hovered || x.Hovered(), pal.text, pal.faint))
				})
			})
		}
		if hasMore {
			toggleText := onOff(a.hubUI.recentExpanded, "收起", "展开更多")
			toggleLabel := onOff(a.hubUI.recentExpanded, "收起搜索历史", "展开更多搜索历史")
			toggle := ui.Row(c.Key("hub-recent-toggle")).Height(28).Padding(0, 9, 0, 9).Gap(3).Radius(8).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(tl(toggleLabel)).KeepFocus()
			thov := toggle.Hovered()
			toggle.Background(onOff(thov, pal.hover, ui.Transparent)).Border(1, pal.hairline)
			toggle.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					a.hubUI.recentExpanded = !a.hubUI.recentExpanded
					return true
				}
				return false
			})
			toggle.Children(func() {
				ui.Text(c, tl(toggleText)).FontSize(12).TextColor(onOff(thov, pal.text, pal.muted)).SingleLine()
				ui.Icon(c, iconChevronDown).Size(10, 10).TextColor(onOff(thov, pal.text, pal.faint)).
					Rotate(onOff(a.hubUI.recentExpanded, float32(180), 0))
			})
		}
	})
}

// hubPressText is a small text that acts on the press, as the dropdown's
// rows do, and leaves the search box the focus that keeps the dropdown open.
func hubPressText(c *ui.Context, key, text, label string, act func()) {
	t := ui.Box(c.Key(key)).PaddingX(4).Radius(4).Cursor(ui.CursorPointer).Label(tl(label)).KeepFocus()
	t.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			act()
			return true
		}
		return false
	})
	color := pal.faint
	if t.Hovered() {
		color = pal.text
	}
	t.Children(func() { ui.Text(c, tl(text)).FontSize(12).TextColor(color).SingleLine() })
}

// hubPanelMode is which of the hub's two lists the panel shows.
type hubPanelMode uint8

const (
	hubPanelHistory hubPanelMode = iota
	hubPanelSearch
)

// hubSearchPerSource is how many results each source contributes to the
// cross-source search panel.
const hubSearchPerSource = 6

// hubUIState is the 历史 and 全部来源搜索 panel that lies over any mode.
type hubUIState struct {
	open       bool
	mode       hubPanelMode
	filter     hub.Source // "" lists every source
	unfinished bool       // true shows only items with resumable progress

	historyQuery string
	items        []hub.Item // the merged timeline
	itemsRev     uint64
	counts       hubFilterCounts
	timeline     hubTimelineCache
	list         ui.ListState
	loading      bool
	gen          int
	loaded       time.Time
	loadedRev    int // a.hubRev as of that load
	// clearAsk shows the 清空 confirmation, for the chip clearFor.
	clearAsk bool
	clearFor hub.Source

	recentExpanded bool
	isolationOpen  bool

	query     string
	sections  []hub.Section       // one per source searched, in hub.Sources order
	pending   map[hub.Source]bool // sources whose answer has not come yet
	searchGen int
}

// hubCheckpointActive flushes the active mode's current playback progress into
// the cross-mode timeline without interrupting playback. Paused players were
// already checkpointed on pause, so skipping them avoids resurrecting an item
// the user just deleted from history while paused.
func (a *app) hubCheckpointActive() {
	switch a.mode {
	case modeHongguo:
		if a.hg != nil && a.hg.player != nil && !a.hg.player.paused {
			a.hgCheckpoint(true)
		}
	case modeBili:
		if a.bili != nil && a.bili.player != nil {
			bp := a.bili.player
			if bp.pl.vp != nil && !bp.finished && !bp.paused {
				a.biliReportProgress(bp, bp.currentPos(), true)
			}
		}
	case modeYouTube:
		if a.yt != nil && a.yt.player != nil && !a.yt.player.paused {
			a.ytCheckpoint()
		}
	case modeRenren:
		if a.rr != nil && a.rr.player != nil && !a.rr.player.paused {
			a.rrCheckpoint(true)
		}
	case modeTVBox:
		if a.tv != nil && a.tv.player != nil && !a.tv.player.paused {
			a.tvCheckpoint(true)
		}
	case modeFanqie:
		if top := a.fq.top(); top != nil && top.kind == fqPageReader {
			a.fqReaderCheckpoint()
		}
	case modeXimalaya:
		if a.xm != nil && a.xmActivelyPlaying() {
			a.xmCheckpoint(true)
		}
	default:
		if a.mode.isPlugin() {
			if p := a.activePlugin(); p != nil && p.player != nil && !p.player.paused {
				a.pluginCheckpointFor(p, true)
			}
		}
	}
}

// openHubHistory shows the merged timeline, reloading it when stale.
func (a *app) openHubHistory() {
	a.hubCheckpointActive()
	a.hubUI.open, a.hubUI.mode, a.hubUI.clearAsk = true, hubPanelHistory, false
	if a.hubUI.loading || (time.Since(a.hubUI.loaded) < time.Minute && a.hubUI.loadedRev == a.hubRev) {
		return
	}
	a.refreshHubHistory()
}

// forgetHubItem removes one watch history item locally and records a tombstone
// so older copies from site histories stay hidden.
func (a *app) forgetHubItem(it hub.Item) {
	if a.hub == nil || !a.hub.Forget(it.Source, it.ID) {
		return
	}
	a.hubRev++
	a.hubUI.items = a.hub.Visible(a.hubUI.items)
	a.hubUI.itemsRev++
	if a.hubUI.loading { // a load under way read the history before the delete
		a.refreshHubHistory()
	}
}

// Discard both cached rows and late results from the previous account.
func (a *app) hubHongguoAccountChanged() {
	a.hubRev++
	u := &a.hubUI
	u.gen++
	u.loading = false
	u.items = slices.DeleteFunc(u.items, func(it hub.Item) bool { return it.Source == hub.Hongguo })
	u.itemsRev++
	delete(a.split.picker.hist, hub.Hongguo)
	if u.open && u.mode == hubPanelHistory {
		a.refreshHubHistory()
	}
}

// refreshHubHistory merges the local log with every server history ready.
func (a *app) refreshHubHistory() {
	if a.hub == nil {
		return
	}
	a.hubEnsureWatched()
	a.hgRestoreAuth()
	a.hgRefreshHistory()
	providers := a.hubProviders()
	a.hubUI.gen++
	gen, rev := a.hubUI.gen, a.hubRev
	a.hubUI.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		items := a.hubHistoryNow(ctx, providers)
		a.post(func() {
			if gen != a.hubUI.gen {
				return
			}
			a.hubUI.items, a.hubUI.loading = items, false
			a.hubUI.itemsRev++
			a.hubUI.loaded, a.hubUI.loadedRev = time.Now(), rev
		})
	}()
}

// hubEnsureWatched sets up every mode the timeline has entries from, so its
// own history joins in and its covers load. A phone-only 红果 account can
// have a saved session or cache without a single local watch.
func (a *app) hubEnsureWatched() {
	seen := map[hub.Source]bool{}
	for _, it := range a.hub.Recent(0) {
		seen[it.Source] = true
	}
	if dir := a.hgDir(); dir != "" {
		for _, name := range []string{"hongguo-history.json", "hongguo-session.json", hgCloudHistoryCacheFile} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				seen[hub.Hongguo] = true
				break
			}
		}
		if hp := a.xmHistoryPath(); hp != "" {
			if _, err := os.Stat(hp); err == nil {
				seen[hub.Ximalaya] = true
			}
		}
		for _, m := range a.pluginManifests() {
			if hp := a.pluginHistoryPath(m.ID); hp != "" {
				if _, err := os.Stat(hp); err == nil {
					seen[hub.Source(m.ID)] = true
				}
			}
		}
	}
	for _, src := range a.allHubSources() {
		if seen[src] && src != hub.TikTok { // TikTok has no history of its own and shares the app's images
			a.hubEnsure(src)
		}
	}
}

// openHubSearch searches every source at once for q, in the panel.
func (a *app) openHubSearch(q string) {
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	a.hubUI.open, a.hubUI.mode, a.hubUI.query = true, hubPanelSearch, q
	if a.hub != nil {
		a.hub.RecordSearch(q, a.currentHubSource())
	}
	for _, src := range a.allHubSources() {
		a.hubEnsure(src)
	}
	a.hubUI.searchGen++
	a.hubUI.sections, a.hubUI.pending = nil, map[hub.Source]bool{}
	a.runHubSearch(a.hubProviders())
}

// runHubSearch asks ps for the panel's query; each section shows as its
// source answers. A retry runs again the one source that failed.
func (a *app) runHubSearch(ps []hub.Provider) {
	gen, q := a.hubUI.searchGen, a.hubUI.query
	for _, p := range ps {
		src := p.Source()
		a.hubUI.pending[src] = true
		a.hubSetSection(hub.Section{Source: src})
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		hub.SearchAll(ctx, ps, q, hubSearchPerSource, func(sec hub.Section) {
			a.post(func() {
				if gen != a.hubUI.searchGen {
					return
				}
				delete(a.hubUI.pending, sec.Source)
				a.hubSetSection(sec)
			})
		})
	}()
}

// hubSetSection puts sec in its source's place among the sections.
func (a *app) hubSetSection(sec hub.Section) {
	for i := range a.hubUI.sections {
		if a.hubUI.sections[i].Source == sec.Source {
			a.hubUI.sections[i] = sec
			return
		}
	}
	a.hubUI.sections = append(a.hubUI.sections, sec)
	order := map[hub.Source]int{}
	for i, src := range a.allHubSources() {
		order[src] = i
	}
	secs := a.hubUI.sections
	for i := len(secs) - 1; i > 0 && order[secs[i].Source] < order[secs[i-1].Source]; i-- {
		secs[i], secs[i-1] = secs[i-1], secs[i]
	}
}

// retryHubSearch searches src again for the panel's query.
func (a *app) retryHubSearch(src hub.Source) {
	for _, p := range a.hubProviders() {
		if p.Source() == src {
			a.runHubSearch([]hub.Provider{p})
			return
		}
	}
}

// hubImages is the cache that loads a source's covers: each site wants its own
// referer and client, so the hub borrows the mode's.
func (a *app) hubImages(src hub.Source) *images {
	switch src {
	case hub.Hongguo:
		if a.hg != nil {
			return a.hg.img
		}
	case hub.Bili:
		if a.bili != nil {
			return a.bili.img
		}
	case hub.YouTube:
		if a.yt != nil {
			return a.yt.img
		}
	case hub.Renren:
		if a.rr != nil {
			return a.rr.img
		}
	case hub.TVBox:
		if a.tv != nil {
			return a.tv.img
		}
	case hub.Fanqie:
		if a.fq != nil {
			return a.fq.img
		}
	case hub.Live:
		if a.ml != nil {
			return a.ml.img
		}
	case hub.Ximalaya:
		if a.xm != nil {
			return a.xm.img
		}
	default:
		if a.plugins != nil {
			if pa := a.plugins[string(src)]; pa != nil && pa.img != nil {
				return pa.img
			}
		}
	}
	return a.img
}

// Sweep shared mode caches once, after the overlay and the underlying mode.
func (a *app) sweepModeImages(hubWasOpen bool) {
	active := a.currentHubSource()
	if !hubWasOpen && !a.hubUI.open {
		if im := a.hubImages(active); im != a.img {
			im.sweep()
		}
		return
	}
	seen := map[*images]bool{a.img: true}
	for _, src := range a.allHubSources() {
		if im := a.hubImages(src); im != nil && !seen[im] {
			im.sweep()
			seen[im] = true
		}
	}
}

func (a *app) hubCover(src hub.Source, url string, edge int) *ui.Bitmap {
	if url == "" {
		return nil
	}
	if im := a.hubImages(src); im != nil {
		return im.getSized(url, edge)
	}
	return nil
}

// hubOpenItem closes the panel and resumes it in its own mode, at the position
// it stopped. A Douyin or TikTok video is read again by id first: the timeline
// keeps no play address, and one would have expired.
func (a *app) hubOpenItem(it hub.Item) {
	if it.ID == "" && !(it.Source == hub.Douyin && it.Live) {
		return
	}
	a.hubUI.open = false
	switch it.Source {
	case hub.TikTok:
		a.switchMainMode(modeTikTok)
		if tt := a.ensureTikTokClient(); tt != nil {
			a.hubOpenShort(it, tt.Video)
		}
	case hub.Hongguo:
		a.switchMainMode(modeHongguo)
	case hub.Bili:
		a.switchMainMode(modeBili)
	case hub.YouTube:
		a.switchMainMode(modeYouTube)
	case hub.Renren:
		a.switchMainMode(modeRenren)
	case hub.TVBox:
		a.switchMainMode(modeTVBox)
	case hub.Fanqie:
		a.switchMainMode(modeFanqie)
	case hub.Live:
		a.switchMainMode(modeLive)
	case hub.Ximalaya:
		a.switchMainMode(modeXimalaya)
	default:
		if m, ok := a.lookupPluginManifest(string(it.Source)); ok {
			a.switchMainMode(pluginMode(m.ID))
			break
		}
		a.switchMainMode(modeDouyin)
		if it.Live {
			a.hubOpenDouyinLive(it)
			return
		}
		if a.c == nil {
			return
		}
		a.hubOpenShort(it, a.c.Video)
	}
	a.hubResume(it)
}

func (a *app) hubOpenDouyinLive(it hub.Item) {
	rid := strings.TrimPrefix(strings.TrimSpace(it.ID), "live:")
	if !liveRoomCode.MatchString(rid) {
		a.toast = "缺少有效的直播间编号"
		return
	}
	fetch := a.fetchLiveRoom
	if fetch == nil && a.c != nil {
		fetch = a.c.LiveRoom
	}
	if fetch == nil {
		a.toast = "抖音尚未连接，请稍后重试"
		return
	}
	from := a.cur()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		v, err := fetch(ctx, rid)
		a.post(func() {
			if a.mode != modeDouyin || a.cur() != from || a.hubUI.open {
				return
			}
			switch {
			case errors.Is(err, dy.ErrLiveEnded) || v.Live != nil && v.Live.Ended:
				a.toast = "主播已下播"
			case err != nil || len(liveCandidates(v, a.liveQuality, media.PreferH264)) == 0:
				a.toast = "无法解析直播间，请稍后重试"
			default:
				s := &slot{v: normalizeLiveCardVideo(v), liveFreshAt: time.Now()}
				a.open(&page{title: it.Title, done: true, list: []*slot{s}})
			}
		})
	}()
}

func (a *app) hubOpenShort(it hub.Item, fetch func(string) (dy.Video, error)) {
	if a.hubUI.mode == hubPanelHistory {
		p := &page{title: "观看历史", watchHistory: it.Source == hub.Douyin, idx: -1, done: true}
		for _, row := range a.hubUI.items {
			if row.Source != it.Source || row.Live || row.ID == "" || a.hubUI.unfinished && !row.Unfinished() {
				continue
			}
			if row.ID == it.ID {
				p.idx = len(p.list)
			}
			v := dy.Video{ID: row.ID, Desc: row.Title, Author: row.Author, Cover: row.Cover, Duration: row.Duration}
			p.list = append(p.list, &slot{v: v, resolve: fetch, resume: row.ResumeAt()})
		}
		if p.idx >= 0 {
			a.open(p)
			return
		}
	}
	a.openVideoByID(it.ID, fetch)
}

// hubResume opens a long-video entry in its own mode's player, at the position
// it stopped, wherever that mode shows: the main pane, or the side of 分屏.
// It switches no mode; other sources it leaves alone.
func (a *app) hubResume(it hub.Item) {
	switch it.Source {
	case hub.Hongguo:
		a.hgOpenPlayer(hg.Series{ID: it.ID, Title: it.Title, CoverURL: it.Cover}, nil, 0)
	case hub.Bili:
		if season := biliSeasonOf(it.ID); season > 0 {
			a.biliOpenPGCAt(season, it.Ref, it.Title, it.Cover, it.Progress)
			return
		}
		a.biliOpenVideoAt(bili.Video{BVID: it.ID, CID: it.Ref, Title: it.Title, Cover: it.Cover, Duration: it.Duration}, it.Progress)
	case hub.YouTube:
		a.ytOpenVideoAt(yt.Video{ID: it.ID, Title: it.Title, Author: it.Author, Cover: it.Cover}, it.Progress)
	case hub.Renren:
		epSID := ""
		if it.Ref > 0 {
			epSID = strconv.FormatInt(it.Ref, 10)
		}
		a.rrOpenDramaAt(rr.Drama{ID: it.ID, Title: it.Title, CoverURL: it.Cover}, epSID, it.Episode, it.Progress)
	case hub.TVBox:
		a.tvHubOpen(it)
	case hub.Fanqie:
		a.fqHubOpen(it)
	case hub.Live:
		a.liveHubOpen(it)
	case hub.Ximalaya:
		a.xmHubOpen(it)
	default:
		if m, ok := a.lookupPluginManifest(string(it.Source)); ok {
			a.pluginHubOpen(m.ID, it)
		}
	}
}

func (a *app) liveHubOpen(it hub.Item) {
	room, ok := liveDecodeHubID(it.ID)
	if !ok {
		return
	}
	l := a.ensureLive()
	slotIdx := l.targetPlaySlot()
	if a.split.on && a.split.side == modeLive {
		slotIdx = l.focusedPlaySlot()
	}
	room.Title, room.Name, room.Cover = it.Title, it.Author, it.Cover
	a.liveOpenVideoInSlot(slotIdx, room)
}

func (a *app) liveHubSearchNative(q string) {
	l := a.ensureLive()
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	if parsed := livepkg.ParseInput(q, ""); parsed.OK || parsed.NeedsShortResolve {
		l.rawInput = q
		a.liveSubmitInput()
		return
	}
	l.searchQuery = q
}

// hubOpenNative runs q's search in src's own mode and page, which knows its
// tabs, filters and pagination better than the panel's first six.
func (a *app) hubOpenNative(src hub.Source, q string) {
	a.hubUI.open = false
	switch src {
	case hub.TikTok:
		a.switchMainMode(modeTikTok)
		a.query = q
		a.search(q)
	case hub.Hongguo:
		a.switchMainMode(modeHongguo)
		a.hgSearch(q)
	case hub.Bili:
		a.switchMainMode(modeBili)
		a.biliSearch(q)
	case hub.YouTube:
		a.switchMainMode(modeYouTube)
		a.ytSearch(q)
	case hub.Renren:
		a.switchMainMode(modeRenren)
		a.rrSearch(q)
	case hub.TVBox:
		a.switchMainMode(modeTVBox)
		a.tvSearch(q)
	case hub.Fanqie:
		a.switchMainMode(modeFanqie)
		a.fqSearch(q)
	case hub.Live:
		a.switchMainMode(modeLive)
		a.liveHubSearchNative(q)
	case hub.Ximalaya:
		a.switchMainMode(modeXimalaya)
		a.xmSearch(q)
	default:
		if m, ok := a.lookupPluginManifest(string(src)); ok {
			a.switchMainMode(pluginMode(m.ID))
			a.pluginSearch(m.ID, q)
			return
		}
		a.switchMainMode(modeDouyin)
		a.query = q
		a.search(q)
	}
}

// hubOverlay draws the 历史 / 全部来源搜索 panel over whatever the mode shows.
func (a *app) hubOverlay(c *ui.Context) {
	if !a.hubUI.open {
		return
	}
	w, _ := c.Size()
	marginX := float32(64)
	if w < 640 {
		marginX = 24
	}
	panelW, panelH, topPad := dialogSafeSize(c, hubPanelMaxW, 720, marginX, 56)
	cols := 1
	if panelW >= hubTwoColMinW {
		cols = 2
	}
	title := "观看历史"
	if a.hubUI.mode == hubPanelSearch {
		title = "在全部来源中搜索「" + a.hubUI.query + "」"
	}
	ui.DialogBase(c.Key("hub"), &a.hubUI.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.5))
		if topPad > 0 {
			back.Padding(topPad, 0, 16, 0)
		}
		panel.Width(panelW).Height(panelH).Radius(16).Clip().Background(pal.popover).
			Border(1, pal.popoverBd).Shadow(0, 24, 64, -12, pal.cardShadow).Label(tl(title))
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).Fill().Background(ui.Transparent).Children(func() {
			ui.Row(c.Key("hub-head")).Height(58).Padding(0, 16, 0, 22).Gap(10).AlignItems(ui.Center).Children(func() {
				head := iconHistory
				if a.hubUI.mode == hubPanelSearch {
					head = iconGlobe
				}
				ui.Icon(c, head).Size(18, 18).TextColor(pal.muted)
				ui.Text(c, tl(title)).FontSize(16).FontWeight(700).TextColor(pal.strong).Grow(1).Shrink(1).MinWidth(0).SingleLine()
				if a.hubUI.mode == hubPanelHistory {
					if a.hubUI.loading {
						ui.Text(c, tl("正在同步各站历史…")).FontSize(12).TextColor(pal.faint).SingleLine()
					}
					a.hubClearControl(c)
					if refreshIconButton(c.Key("hub-reload"), 15, pal.muted, "刷新历史").Clicked() {
						a.refreshHubHistory()
					}
				}
				if iconButton(c.Key("hub-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
					a.hubUI.open = false
				}
			})
			if a.hubUI.mode == hubPanelHistory {
				ui.Row(c.Key("hub-history-search")).Padding(0, 20, 6, 20).Children(func() {
					historySearchField(c, &a.hubUI.historyQuery, nil)
				})
				a.hubFilters(c)
				a.hubHistoryBody(c, panelW, cols)
				return
			}
			a.hubSearchBody(c, panelW, cols)
		})
	})
}

// hubClearControl is 清空 in the panel's head, which asks once: it clears
// the chip's source, or every source under 全部.
func (a *app) hubClearControl(c *ui.Context) {
	u := &a.hubUI
	if !u.clearAsk || u.clearFor != u.filter {
		if len(u.items) > 0 {
			hubPressText(c, "hub-clear", "清空", "清空观看历史", func() { u.clearAsk, u.clearFor = true, u.filter })
		}
		return
	}
	scope := "全部"
	if u.filter != "" {
		scope = a.hubSourceLabel(u.filter)
	}
	ui.Text(c, tl("清空"+scope+"观看记录？各网站账号里的历史不受影响")).FontSize(12).TextColor(pal.faint).SingleLine()
	hubPressText(c, "hub-clear-no", "取消", "取消", func() { u.clearAsk = false })
	b := ui.ButtonBase(c.Key("hub-clear-yes")).Height(26).PaddingX(10).Radius(7).Center().FocusRing(false).Label(tl("确认清空"))
	b.Background(onOff(b.Hovered(), pal.hover, ui.Transparent)).Border(1, pal.accent).Children(func() {
		ui.Text(c, tl("确认清空")).FontSize(12).FontWeight(600).TextColor(pal.accent).SingleLine()
	})
	if b.Clicked() {
		u.clearAsk = false
		a.hub.Clear(u.filter)
		u.items = a.hub.Visible(u.items)
		u.itemsRev++
		if u.loading { // a load under way read the history before the clear
			a.refreshHubHistory()
		}
	}
}

func historySearchField(c *ui.Context, query *string, handle *ui.Handle) {
	ui.Row(c.Key("history-field")).Width(300).Shrink(1).Height(32).Radius(8).Padding(0, 4, 0, 10).Gap(6).
		AlignItems(ui.Center).Background(pal.searchTint).Border(1, pal.searchBorder).Children(func() {
		ui.Icon(c, iconSearch).Size(13, 13).TextColor(pal.faint)
		in := ui.TextInputBase(c.Key("history-input"), query).Grow(1).MinWidth(0).
			Placeholder(tl("搜索标题或作者")).FontSize(13).Label(tl("搜索观看历史"))
		if handle != nil {
			in.Bind(handle)
		}
		if *query != "" && iconButton(c.Key("history-clear"), iconClose, 12, pal.muted, "清空搜索").Clicked() {
			*query = ""
			in.Focus()
		}
	})
}

func matchesHistory(words []string, title, author string) bool {
	text := strings.ToLower(title + "\n" + author)
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

type hubFilterCounts struct {
	rev             uint64
	query           string
	matches         []hub.Item
	all, unfinished map[hub.Source]int
}

// hubFilters is the source row: 全部 and one per mode, with how many each has,
// plus the 继续观看 toggle chip that narrows to unfinished items.
func (a *app) hubFilters(c *ui.Context) {
	u := &a.hubUI
	query := strings.TrimSpace(u.historyQuery)
	if u.counts.all == nil || u.counts.rev != u.itemsRev || u.counts.query != query {
		u.counts = hubFilterCounts{rev: u.itemsRev, query: query, all: map[hub.Source]int{}, unfinished: map[hub.Source]int{}}
		words := strings.Fields(strings.ToLower(query))
		if len(words) == 0 {
			u.counts.matches = u.items
		}
		for _, it := range u.items {
			if len(words) > 0 {
				if !matchesHistory(words, it.Title, it.Author) {
					continue
				}
				u.counts.matches = append(u.counts.matches, it)
			}
			u.counts.all[""]++
			if it.Source != "" {
				u.counts.all[it.Source]++
			}
			if it.Unfinished() {
				u.counts.unfinished[""]++
				if it.Source != "" {
					u.counts.unfinished[it.Source]++
				}
			}
		}
	}
	counts := onOff(u.unfinished, u.counts.unfinished, u.counts.all)
	allN, unfinishedN := counts[""], u.counts.unfinished[u.filter]
	ui.Row(c.Key("hub-filters")).Height(40).Padding(0, 16, 4, 20).Gap(6).AlignItems(ui.Center).Children(func() {
		chip := func(key, label string, on bool, n int, act func()) {
			b := ui.ButtonBase(c.Key("hub-filter:" + key)).Height(28).PaddingX(12).Radius(14).Center().
				FocusRing(false).Label(tl(label))
			bg, tc := ui.Transparent, pal.muted
			switch {
			case on:
				bg, tc = pal.tabActiveBg, pal.text
				b.Border(1, pal.tabActiveBd)
			case b.Hovered():
				bg, tc = pal.tabHoverBg, pal.text
			}
			b.Background(bg)
			b.Children(func() {
				text := label
				if n > 0 {
					text = fmt.Sprintf("%s %d", label, n)
				}
				ui.Text(c, tl(text)).FontSize(12.5).FontWeight(onOff(on, 600, 500)).TextColor(tc).SingleLine()
			})
			if b.Clicked() {
				act()
			}
		}
		chip("all", "全部", a.hubUI.filter == "", allN, func() { a.hubUI.filter = "" })
		for _, src := range a.allHubSources() {
			s := src
			if counts[s] > 0 || a.hubUI.filter == s {
				chip(string(s), a.hubSourceLabel(s), a.hubUI.filter == s, counts[s], func() { a.hubUI.filter = s })
			}
		}
		ui.Box(c).Grow(1)
		chip("unfinished", "继续观看", a.hubUI.unfinished, unfinishedN, func() {
			a.hubUI.unfinished = !a.hubUI.unfinished
		})
	})
}

// The panel shows its entries two to a line once it is wide enough for two
// entries' titles to read; narrower, one.
const (
	hubPanelMaxW  = float32(1080)
	hubTwoColMinW = float32(860)
	hubColGap     = float32(8)
)

// hubColW is one column's width in a panel panelW wide, inside the lines'
// 12 inset each side and the panel's border.
func hubColW(panelW float32, cols int) float32 {
	return (panelW - 2 - 24 - hubColGap*float32(cols-1)) / float32(cols)
}

// hubLine is one row of the history list: a day's heading, or up to cols
// entries of that day side by side.
type hubLine struct {
	day   string
	items []hub.Item
}

// hubTimeline lays the merged items out under their day headings, cols to a
// line, keeping only filter's source when one is chosen and only unfinished
// items when unfinished is true.
func hubTimeline(items []hub.Item, filter hub.Source, unfinished bool, now time.Time, cols int) []hubLine {
	var out []hubLine
	last := ""
	for _, it := range items {
		if filter != "" && it.Source != filter {
			continue
		}
		if unfinished && !it.Unfinished() {
			continue
		}
		if day := hubDay(it.WatchedAt, now); day != last {
			out = append(out, hubLine{day: day})
			last = day
		}
		if n := len(out); out[n-1].day == "" && len(out[n-1].items) < cols {
			out[n-1].items = append(out[n-1].items, it)
			continue
		}
		out = append(out, hubLine{items: []hub.Item{it}})
	}
	return out
}

// hubEntries draws one line of entries, each a column colW wide, so a line
// short of entries keeps them under the columns above.
func (a *app) hubEntries(c *ui.Context, key string, items []hub.Item, colW float32, when func(hub.Item) string, onForget func(hub.Item)) {
	ui.Row(c.Key(key)).PaddingX(12).Gap(hubColGap).AlignItems(ui.Start).Children(func() {
		for _, it := range items {
			ui.Column(c.Key("cell:" + it.Key())).Width(colW).Children(func() {
				a.hubRow(c, "hub-item:"+it.Key(), it, when(it), onForget)
			})
		}
	})
}

// hubDay is the heading a watch time falls under: 今天, 昨天, 本周 (since
// Monday), or 更早, where an entry with no time goes too.
func hubDay(t, now time.Time) string {
	if t.IsZero() {
		return "更早"
	}
	t = t.In(now.Location())
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	switch {
	case !t.Before(today):
		return "今天"
	case !t.Before(today.AddDate(0, 0, -1)):
		return "昨天"
	case !t.Before(monday):
		return "本周"
	}
	return "更早"
}

// hubWhen is the time an entry shows at its right: the clock within the two
// days its heading names, the weekday within the week, then the date.
func hubWhen(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.In(now.Location())
	switch hubDay(t, now) {
	case "今天", "昨天":
		return t.Format("15:04")
	case "本周":
		return [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}[t.Weekday()] + " " + t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return fmt.Sprintf("%d月%d日", t.Month(), t.Day())
	}
	return fmt.Sprintf("%d年%d月%d日", t.Year(), t.Month(), t.Day())
}

type hubTimelineKey struct {
	rev        uint64
	query      string
	filter     hub.Source
	unfinished bool
	cols       int
	day        time.Time
}

type hubTimelineCache struct {
	key   hubTimelineKey
	lines []hubLine
}

func (a *app) hubHistoryBody(c *ui.Context, panelW float32, cols int) {
	if a.hubUI.loading && len(a.hubUI.items) == 0 {
		ui.Text(c, tl("正在读取各模式的观看历史…")).FontSize(13).TextColor(pal.faint).Padding(12, 22)
		return
	}
	now := time.Now()
	u := &a.hubUI
	y, m, d := now.Date()
	key := hubTimelineKey{u.itemsRev, u.counts.query, u.filter, u.unfinished, cols, time.Date(y, m, d, 0, 0, 0, 0, now.Location())}
	if prev := u.timeline.key; prev != key {
		if prev.query != key.query || prev.filter != key.filter || prev.unfinished != key.unfinished {
			u.list = ui.ListState{}
		}
		u.timeline = hubTimelineCache{key: key, lines: hubTimeline(u.counts.matches, u.filter, u.unfinished, now, cols)}
	}
	lines := u.timeline.lines
	colW := hubColW(panelW, cols)
	when := func(it hub.Item) string { return hubWhen(it.WatchedAt, now) }
	if len(lines) == 0 {
		ui.Column(c).Gap(4).Padding(20, 22).Children(func() {
			if key.query != "" {
				ui.Text(c, tl("没有匹配的观看记录")).FontSize(14).FontWeight(600).TextColor(pal.muted)
			} else if a.hubUI.unfinished {
				ui.Text(c, tl("没有未看完的记录")).FontSize(14).FontWeight(600).TextColor(pal.muted)
				ui.Text(c, tl("播到一半的视频和剧集会出现在这里，方便接着上次的位置继续看。")).FontSize(12.5).TextColor(pal.faint)
			} else {
				ui.Text(c, tl("还没有观看记录")).FontSize(14).FontWeight(600).TextColor(pal.muted)
				ui.Text(c, tl("在任一模式里播放过的视频和剧集会出现在这里，登录后还会并进各站自己的历史。")).FontSize(12.5).TextColor(pal.faint)
			}
		})
		return
	}
	a.hubUI.list.Key = func(row int) any {
		if row >= len(lines) {
			return "hub-foot"
		}
		if l := lines[row]; l.day != "" {
			return "day:" + l.day
		}
		return fmt.Sprintf("%d:%s", cols, lines[row].items[0].Key())
	}
	ui.List(c.Key("hub-history"), &a.hubUI.list, len(lines)+1, func(row int) {
		if row == len(lines) {
			ui.Box(c.Key("hub-foot")).Height(14)
			return
		}
		l := lines[row]
		if l.day != "" {
			ui.Text(c, tl(l.day)).FontSize(13).FontWeight(700).TextColor(pal.strong).Padding(14, 22, 6, 22)
			return
		}
		a.hubEntries(c, "hub-line:"+l.items[0].Key(), l.items, colW, when, a.forgetHubItem)
	}).Grow(1)
}

func (a *app) hubSearchBody(c *ui.Context, panelW float32, cols int) {
	colW := hubColW(panelW, cols)
	noWhen := func(hub.Item) string { return "" }
	ui.Scroll(c.Key("hub-search")).Grow(1).Padding(0, 0, 14, 0).Children(func() {
		found := false
		for _, sec := range a.hubUI.sections {
			pending := a.hubUI.pending[sec.Source]
			found = found || len(sec.Items) > 0
			ui.Row(c.Key("hub-sec:"+string(sec.Source))).Height(40).Padding(8, 22, 0, 22).Gap(8).AlignItems(ui.Center).Children(func() {
				srcLabel := a.hubSourceLabel(sec.Source)
				a.hubSourceDot(c, sec.Source)
				ui.Text(c, tl(srcLabel)).FontSize(13.5).FontWeight(700).TextColor(pal.strong)
				switch {
				case pending:
					ui.Text(c, tl("搜索中…")).FontSize(12).TextColor(pal.faint)
				case sec.Err != "":
					ui.Text(c, tl("没搜到："+sec.Err)).FontSize(12).TextColor(pal.faint).Shrink(1).MinWidth(0).SingleLine()
				case len(sec.Items) == 0:
					ui.Text(c, tl("没有结果")).FontSize(12).TextColor(pal.faint)
				default:
					ui.Text(c, tl(fmt.Sprint(len(sec.Items)))).FontSize(12).TextColor(pal.faint)
				}
				ui.Box(c).Grow(1)
				src := sec.Source
				switch {
				case src == hub.Douyin && sec.Err == dy.ErrNeedLogin.Error():
					if hubTextButton(c, "hub-login:"+string(src), "登录抖音", "登录抖音") {
						a.hubUI.open = false
						a.openLogin()
					}
				case !pending && sec.Err != "":
					if hubTextButton(c, "hub-retry:"+string(src), "重试", "重试"+srcLabel) {
						a.retryHubSearch(src)
					}
				case len(sec.Items) > 0:
					if hubTextButton(c, "hub-more:"+string(src), "在"+srcLabel+"查看全部", "在"+srcLabel+"查看全部") {
						a.hubOpenNative(src, a.hubUI.query)
					}
				}
			})
			for i := 0; i < len(sec.Items); i += cols {
				line := sec.Items[i:min(i+cols, len(sec.Items))]
				a.hubEntries(c, "hub-hits:"+line[0].Key(), line, colW, noWhen, nil)
			}
		}
		if !found && len(a.hubUI.pending) == 0 && len(a.hubUI.sections) > 0 {
			ui.Column(c).Gap(4).Padding(16, 22).Children(func() {
				ui.Text(c, tl("没有找到相关内容")).FontSize(14).FontWeight(600).TextColor(pal.muted)
				ui.Text(c, tl("试试别的关键词，或者在某个模式里用它自己的搜索页。")).FontSize(12.5).TextColor(pal.faint)
			})
		}
	})
}

// hubTextButton is a small accent-colored text button, as a section's 查看全部.
func hubTextButton(c *ui.Context, key, text, label string) bool {
	b := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(10).Radius(13).FocusRing(false).Label(tl(label))
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Text(c, tl(text)).FontSize(12).TextColor(pal.accent).SingleLine()
	})
	return b.Clicked()
}

// Every entry's thumbnail is one 16:9 box, so rows line up whichever site they
// come from; a portrait cover shows whole in it, over a blur of itself.
const (
	hubThumbW = float32(144)
	hubThumbH = hubThumbW * 9 / 16
)

func hubPortrait(src hub.Source) bool {
	if _, ok := knownPluginManifest(string(src)); ok {
		return true
	}
	return src == hub.Douyin || src == hub.TikTok || src == hub.Hongguo || src == hub.Renren || src == hub.TVBox || src == hub.Dongpian || src == hub.Fanqie || src == hub.Ximalaya
}

func (a *app) hubPortrait(src hub.Source) bool {
	if _, ok := a.lookupPluginManifest(string(src)); ok {
		return true
	}
	return hubPortrait(src)
}

func hubSourceColor(src hub.Source) ui.Color {
	if m, ok := knownPluginManifest(string(src)); ok {
		return parsePluginAccent(m.EffectiveAccent())
	}
	switch src {
	case hub.Hongguo:
		return hongguoAccent
	case hub.TikTok:
		return ui.Hex("#00c4bd")
	case hub.Bili:
		return biliAccent
	case hub.YouTube:
		return youtubeAccent
	case hub.Renren:
		return renrenAccent
	case hub.TVBox:
		return tvboxAccent
	case hub.Fanqie:
		return fanqieAccent
	case hub.Live:
		return liveAccent
	case hub.Ximalaya:
		return ximalayaAccent
	case hub.Dongpian:
		return defaultPluginAccent
	}
	return douyinAccent
}

func (a *app) hubSourceColor(src hub.Source) ui.Color {
	if m, ok := a.lookupPluginManifest(string(src)); ok {
		return parsePluginAccent(m.EffectiveAccent())
	}
	return hubSourceColor(src)
}

func (a *app) hubSourceDot(c *ui.Context, src hub.Source) {
	ui.Box(c).Width(7).Height(7).Radius(3.5).Shrink(0).Background(a.hubSourceColor(src))
}

// hubRow is one entry: its thumbnail, title, site and author or episode, how
// far it was watched, and when at that line's end, leaving the title the
// column's whole width. When onForget is non-nil, hovering reveals a × button
// to remove the entry from watch history.
func (a *app) hubRow(c *ui.Context, key string, it hub.Item, when string, onForget func(hub.Item)) {
	if it.ID == "" {
		return
	}
	title := hubItemTitle(it)
	wrap := ui.Box(c.Key("wrap:" + key))
	hovered := wrap.Hovered()
	wrap.Children(func() {
		b := ui.ButtonBase(c.Key(key)).Row().Padding(8, 10).Gap(14).Radius(12).
			AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(title))
		if hovered || b.Hovered() {
			b.Background(pal.hover)
		}
		b.Children(func() {
			a.hubThumb(c, it)
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Stretch).Children(func() {
				t := ui.Text(c, tl(title)).FontSize(14).FontWeight(600).TextColor(pal.text).MaxLines(2)
				if onForget != nil {
					t.Padding(0, 22, 0, 0)
				}
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					a.hubSourceDot(c, it.Source)
					meta := a.hubSourceLabel(it.Source)
					if sub := hubItemSub(it); sub != "" {
						meta += " · " + sub
					}
					ui.Text(c, tl(meta)).FontSize(12).TextColor(pal.muted).SingleLine().Shrink(1).MinWidth(0)
				})
				p := hubProgressText(it)
				if p == "" && when == "" {
					return
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl(p)).FontSize(12).TextColor(a.hubSourceColor(it.Source)).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					if when != "" {
						ui.Text(c, tl(when)).FontSize(12).TextColor(pal.faint).SingleLine().Shrink(0)
					}
				})
			})
		})
		if b.Clicked() {
			a.hubOpenItem(it)
		}
		if onForget != nil {
			x := ui.Box(c.Key("hub-forget-item:" + it.Key())).Absolute().Top(6).Right(6).
				Width(20).Height(20).Radius(10).Center().Cursor(ui.CursorPointer).
				Label(tl("删除 " + title)).Opacity(onOff(hovered, float32(1), 0))
			if x.Hovered() {
				x.Background(pal.tabHoverBg)
			}
			x.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					onForget(it)
					return true
				}
				return false
			})
			x.Children(func() { ui.Icon(c, iconClose).Size(10, 10).TextColor(pal.muted) })
		}
	})
}

func (a *app) hubThumb(c *ui.Context, it hub.Item) {
	ui.Box(c.Key("thumb")).Width(hubThumbW).Height(hubThumbH).Shrink(0).Radius(8).Clip().Background(pal.well).Children(func() {
		if bmp := a.hubCover(it.Source, it.Cover, coverEdge); bmp != nil {
			if a.hubPortrait(it.Source) {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Blur(12).Opacity(0.6)
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain).Transition(coverFade)
			} else {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
			}
		}
		if it.Source != hub.Fanqie {
			if it.Live {
				liveBadge(c)
			} else if it.Duration > 0 {
				ui.Row(c).Absolute().Bottom(6).Right(6).Height(17).PaddingX(5).Radius(5).
					AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.6)).Children(func() {
					ui.Text(c, tl(clock(it.Duration))).FontSize(10.5).TextColor(ui.RGBA(255, 255, 255, 0.92))
				})
			}
			if it.Progress > 0 && it.Duration > 0 && !it.Live {
				frac := min(1, float32(it.Progress)/float32(it.Duration))
				ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(3).Background(ui.RGBA(255, 255, 255, 0.3)).Children(func() {
					ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(hubThumbW * frac).Background(a.hubSourceColor(it.Source))
				})
			}
		}
	})
}

func hubItemTitle(it hub.Item) string {
	title := strings.TrimSpace(it.Title)
	if title == "" && it.Author != "" {
		title = "@" + it.Author
	}
	if title == "" {
		title = it.ID
	}
	return title
}

// hubItemSub is the line under the title: the author, and the episode of a
// series.
func hubItemSub(it hub.Item) string {
	var parts []string
	if s := strings.TrimSpace(it.Author); s != "" && s != strings.TrimSpace(it.Title) {
		parts = append(parts, s)
	}
	if it.Episode > 0 {
		if it.Source == hub.Fanqie || it.Source == hub.Weread {
			parts = append(parts, fmt.Sprintf("第 %d 章", it.Episode))
		} else {
			parts = append(parts, fmt.Sprintf("第 %d 集", it.Episode))
		}
	}
	return strings.Join(parts, " · ")
}

// hubProgressText says how far an entry was watched, as B站's history does.
func hubProgressText(it hub.Item) string {
	if it.Source == hub.Fanqie {
		return ""
	}
	switch {
	case it.Live:
		return "直播"
	case it.Progress <= 0:
		return ""
	case it.Finished():
		return "已看完"
	case it.Duration > 0:
		return "看到 " + clock(it.Progress) + " / " + clock(it.Duration)
	}
	return "看到 " + clock(it.Progress)
}
