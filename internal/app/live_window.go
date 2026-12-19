package app

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	livepkg "douyin/internal/live"
)

// A cell owns the stream and chat. Only its presentation changes on a move.
type liveWindow struct {
	id                      uint64
	app                     *app
	win                     *mygo.Window
	cell                    *liveCell
	pinned, winFS, chatOpen bool
	awayMin, awayOff        bool
	winBg, toast            string
	indicator               indicator
	blurClick               blurResumeClick
	closed                  bool
}

var newLiveOSWindow func(*liveWindow)

func init() { newLiveOSWindow = (*liveWindow).ensureOSWindow }

func (l *liveApp) findRoomWindow(platform livepkg.Platform, roomID string) *liveWindow {
	for _, lw := range l.windows {
		if lw.cell.platform == platform && livepkg.SameRoomID(platform, lw.cell.roomID, roomID) {
			return lw
		}
	}
	return nil
}

func (l *liveApp) findBroadcastWindow(room liveChanDrag) *liveWindow {
	for _, lw := range l.windows {
		if lw.cell.matchesBroadcast(room) {
			return lw
		}
	}
	return nil
}

func (cell *liveCell) detachSurface() {
	cell.surface.hide()
	cell.surface = nativeSurface{}
	cell.menuOpen, cell.hud = "", hgStageHUD{}
	cell.volumeRect, cell.volumeHeld = ui.Rect{}, false
	cell.chatBox = ui.Handle{}
	cell.occludedSince = time.Time{}
}

func (a *app) liveNewWindow(cell *liveCell) *liveWindow {
	l := a.ml
	l.nextWinID++
	lw := &liveWindow{id: l.nextWinID, app: a, cell: cell}
	cell.owner, cell.idx = lw, -1
	l.windows = append(l.windows, lw)
	return lw
}

func (a *app) livePopOutCell(slotIdx int) *liveWindow {
	l := a.ml
	cell := l.gridCell(slotIdx)
	if !cell.hasRoom() {
		return nil
	}
	if lw := l.findBroadcastWindow(liveChanDrag{Platform: cell.platform, RoomID: cell.roomID, VideoID: cell.videoID}); lw != nil {
		a.liveCloseCell(slotIdx)
		lw.focus()
		return lw
	}
	if l.pipSlot == slotIdx {
		a.liveClosePip()
	}
	cell.detachSurface()
	l.cells[slotIdx] = newLiveCell(slotIdx)
	lw := a.liveNewWindow(cell)
	if cell.muted && cell.volume > 0 {
		cell.muted = false
	}
	cell.applyVolume(cell.volume, cell.muted)
	if cell.occludedSuspended {
		a.liveResumeOccludedCell(cell)
	}
	a.liveSlotEmptied(slotIdx)
	newLiveOSWindow(lw)
	return lw
}

func (a *app) liveOpenRoomInWindow(platform livepkg.Platform, roomID, title, anchor, cover, channelID string) *liveWindow {
	return a.liveOpenVideoInWindow(liveChanDrag{Platform: platform, RoomID: roomID, Title: title, Name: anchor, Cover: cover, ChanID: channelID})
}

func (a *app) liveOpenVideoInWindow(room liveChanDrag) *liveWindow {
	room.RoomID = strings.TrimSpace(room.RoomID)
	if !livepkg.IsLivePlatform(room.Platform) || room.RoomID == "" {
		return nil
	}
	l := a.ensureLive()
	if lw := l.findBroadcastWindow(room); lw != nil {
		lw.focus()
		return lw
	}
	for i, cell := range l.cells {
		if cell.matchesBroadcast(room) {
			return a.livePopOutCell(i)
		}
	}
	lw := a.liveNewWindow(newLiveCell(-1))
	a.liveOpenBroadcastForCell(lw.cell, room)
	newLiveOSWindow(lw)
	return lw
}

func (lw *liveWindow) dockToMain() {
	if lw.closed {
		return
	}
	a, cell := lw.app, lw.cell
	l := a.ml
	i := slices.IndexFunc(l.cells[:], func(c *liveCell) bool { return !c.hasRoom() })
	if i < 0 {
		i = l.focusedSlot
	}
	if l.pipSlot == i {
		a.liveClosePip()
	}
	l.cells[i].clearRoom()
	if a.mode != modeLive {
		a.switchMainMode(modeLive)
	}
	cell.detachSurface()
	lw.cell = nil
	cell.owner, cell.idx = nil, i
	l.cells[i] = cell
	l.maximizedSlot, l.fullscreenRestoresGrid = -1, false
	l.revealSlot(i)
	a.liveApplyVolume()
	lw.close()
	a.showMain()
}

func (lw *liveWindow) close() {
	if lw.closed {
		return
	}
	lw.closed = true
	a := lw.app
	if l := a.ml; l != nil {
		if i := slices.Index(l.windows, lw); i >= 0 {
			l.windows = slices.Delete(l.windows, i, i+1)
		}
	}
	if cell := lw.cell; cell != nil {
		cell.detachSurface()
		cell.clearRoom()
		cell.owner = nil
		lw.cell = nil
	}
	if w := lw.win; w != nil {
		lw.win = nil
		w.Close()
	}
	a.syncAwake()
	a.syncFollowAway()
	a.redraw()
}

func (a *app) liveWindows() []*liveWindow {
	if a.ml == nil {
		return nil
	}
	return a.ml.windows
}

func (a *app) liveInvalidateWindows() {
	for _, lw := range a.liveWindows() {
		if lw.win != nil {
			lw.win.Invalidate()
		}
	}
}

func (a *app) liveCloseAllWindows() {
	for _, lw := range slices.Clone(a.liveWindows()) {
		lw.close()
	}
}

func (a *app) liveAnyWindowPlaying() bool {
	for _, lw := range a.liveWindows() {
		if vp := lw.cell.pl.vp; vp != nil && vp.Playing() {
			return true
		}
	}
	return false
}

func (a *app) liveAnyWindowAway() bool {
	for _, lw := range a.liveWindows() {
		if lw.awayMin || lw.awayOff || lw.win != nil && lw.win.IsMinimized() {
			return true
		}
	}
	return false
}

func (a *app) liveAnyWindowPlaybackActive() bool {
	for _, lw := range a.liveWindows() {
		cell := lw.cell
		retrying := cell.autoReconnects > 0 && cell.autoReconnects < liveMaxReconnects && cell.state != livepkg.StateOffline
		if !cell.paused && (cell.pl.vp != nil || cell.loading || retrying) {
			return true
		}
	}
	return false
}

func (a *app) liveFollowWindows(follow func(videoPlayer)) {
	for _, lw := range a.liveWindows() {
		cell := lw.cell
		if !cell.paused && cell.pl.vp != nil {
			follow(cell.pl.vp)
		}
		a.liveCheckCell(nil, cell, a.clockNow())
	}
}

const liveMinWidth, liveMinHeight = 480, 300

func (a *app) liveWindowBounds(work mygo.Rectangle) mygo.Rectangle {
	var taken []mygo.Rectangle
	for _, lw := range a.liveWindows() {
		if lw.win != nil && !lw.win.IsMinimized() {
			taken = append(taken, lw.win.Bounds())
		}
	}
	return liveCascadeBounds(work, a.settingsSave.liveWindowSize, taken)
}

func liveCascadeBounds(work mygo.Rectangle, size [2]int, taken []mygo.Rectangle) mygo.Rectangle {
	if size[0] < liveMinWidth || size[1] < liveMinHeight {
		size = [2]int{1080, 680}
	}
	r := mygo.Rectangle{Width: max(liveMinWidth, min(size[0], work.Width)), Height: max(liveMinHeight, min(size[1], work.Height))}
	x, y := max(0, work.Width-r.Width)/2, max(0, work.Height-r.Height)/2
	for i := 0; i <= len(taken); i++ {
		d := ((i + 1) / 2) * 28
		if i%2 == 0 {
			d = -d
		}
		r.X = work.X + x + min(x, max(-x, d))
		r.Y = work.Y + y + min(y, max(-y, d))
		if !slices.ContainsFunc(taken, func(b mygo.Rectangle) bool { return math.Abs(float64(b.X-r.X)) < 2 && math.Abs(float64(b.Y-r.Y)) < 2 }) {
			break
		}
	}
	return r
}

func (lw *liveWindow) ensureOSWindow() {
	a := lw.app
	if a.win == nil || lw.win != nil || lw.closed {
		return
	}
	lw.winBg = a.paletteFor(a.orbitIsDark(), modeLive).bgHex
	r := a.liveWindowBounds(mygo.Screen.DisplayMatching(a.win.Bounds()).WorkArea)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:    rawStr(lw.cell.displayTitle()),
		Position: &mygo.Point{X: r.X, Y: r.Y},
		Width:    r.Width, Height: r.Height,
		MinWidth: liveMinWidth, MinHeight: liveMinHeight,
		BackgroundColor: lw.winBg,
		Content:         ui.View(lw.view),
	})
	lw.win = w
	last := [2]int{r.Width, r.Height}
	w.OnResize(func() {
		if lw.win != w || w.IsFullScreen() || w.IsMaximized() || w.IsMinimized() {
			return
		}
		width, height := w.Size()
		size := [2]int{width, height}
		if width >= liveMinWidth && height >= liveMinHeight && size != last {
			last = size
			a.settingsSave.liveWindowSize = size
			a.saveSettings()
		}
	})
	w.OnMinimize(func() { lw.awayMin = true; a.syncFollowAway() })
	w.OnRestore(func() { lw.awayMin = false; a.syncFollowAway() })
	w.OnBlur(func() { lw.awayOff = true; a.syncFollowAway() })
	w.OnFocus(func() { lw.awayOff = false; a.cameBack(); a.syncFollowAway() })
	w.OnLeaveFullScreen(func() {
		if lw.win == w {
			w.SetAlwaysOnTop(lw.pinned)
			w.Invalidate()
		}
	})
	w.OnClose(func(*mygo.CloseEvent) {
		if lw.win == w && lw.cell != nil {
			lw.cell.detachSurface()
		}
	})
	w.OnClosed(func() {
		if lw.win == w {
			lw.win = nil
			lw.close()
		}
	})
}

func (lw *liveWindow) focus() {
	if w := lw.win; w != nil {
		if w.IsMinimized() {
			w.Restore()
		}
		w.Show()
		w.Focus()
		w.Invalidate()
	}
}

func (lw *liveWindow) fullScreen() bool {
	if lw.win != nil {
		return lw.win.IsFullScreen()
	}
	return lw.winFS
}

func (lw *liveWindow) toggleFullScreen() {
	lw.winFS = !lw.fullScreen()
	if lw.win != nil {
		lw.win.SetFullScreen(lw.winFS)
	}
}

func (lw *liveWindow) togglePin() {
	lw.pinned = !lw.pinned
	if lw.win != nil {
		lw.win.SetAlwaysOnTop(lw.pinned)
	}
	lw.toast = onOff(lw.pinned, "直播窗口已置顶", "已取消直播窗口置顶")
}

func (lw *liveWindow) nudge(d float64) {
	lw.app.liveSetVolumeForCell(lw.cell, lw.cell.volume+d)
	lw.indicator = indicator{label: tl("音量"), value: fmt.Sprintf("%.0f%%", lw.cell.volume*100), fresh: true}
}

func (lw *liveWindow) menu(m *ui.Menu) {
	a, cell := lw.app, lw.cell
	if lw.closed {
		return
	}
	if m.Item(tl(onOff(cell.paused, "继续播放", "暂停播放"))).Shortcut(0, ui.KeySpace).Chosen() {
		a.liveTogglePlayForCell(cell)
	}
	if m.Item(tl("刷新画面")).Shortcut(0, ui.KeyR).Chosen() {
		a.liveReloadForCell(cell)
	}
	if m.Item(tl("本窗弹幕")).Checked(cell.danmakuOn).Shortcut(0, ui.KeyB).Chosen() {
		a.liveToggleDanmakuForCell(cell)
	}
	if m.Item(tl("互动")).Checked(lw.chatOpen).Shortcut(0, ui.KeyX).Chosen() {
		lw.chatOpen = !lw.chatOpen
	}
	a.liveStreamMenu(m, cell)
	a.liveDelaySubmenu(m, cell)
	m.Separator()
	if m.Item(tl("置顶窗口")).Checked(lw.pinned).Shortcut(ui.Cmd|ui.Shift, ui.KeyT).Chosen() {
		lw.togglePin()
	}
	if m.Item(tl(onOff(lw.fullScreen(), "退出全屏", "全屏播放"))).Shortcut(0, ui.KeyF).Chosen() {
		lw.toggleFullScreen()
	}
	if m.Item(tl("收回主窗口")).Chosen() {
		lw.dockToMain()
		return
	}
	if m.Item(tl("复制直播间链接")).Chosen() {
		lw.toast = "已复制直播间链接"
		if err := copyText(cell.liveWatchURL()); err != nil {
			lw.toast = "复制失败：" + err.Error()
		}
	}
	if m.Item(tl("关闭窗口")).Shortcut(ui.Cmd, ui.KeyW).Danger().Chosen() {
		lw.close()
	}
}

func (lw *liveWindow) shortcuts(c *ui.Context, root ui.Element) {
	a, cell := lw.app, lw.cell
	once := func(fn func()) func() {
		return func() {
			if !lw.closed && !c.ShortcutRepeated() {
				fn()
			}
		}
	}
	c.OnWindowShortcut(ui.Cmd, ui.KeyW, once(lw.close))
	c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyT, once(lw.togglePin))
	c.OnShortcut(0, ui.KeyEscape, once(func() {
		if cell.menuOpen != "" {
			cell.menuOpen = ""
		} else if cell.scOpen {
			cell.scOpen = false
		} else if lw.fullScreen() {
			lw.toggleFullScreen()
		}
	}))
	if lw.chatOpen && c.Focused(cell.chatBox) {
		return
	}
	play := once(func() { a.liveTogglePlayForCell(cell) })
	root.OnShortcut(0, ui.KeySpace, play)
	c.OnShortcut(0, ui.KeySpace, play)
	c.OnShortcut(0, ui.KeyF, once(lw.toggleFullScreen))
	c.OnShortcut(0, ui.KeyR, once(func() { a.liveReloadForCell(cell) }))
	c.OnShortcut(0, ui.KeyB, once(func() { a.liveToggleDanmakuForCell(cell) }))
	c.OnShortcut(0, ui.KeyD, once(func() { a.liveToggleDelayMenu(cell) }))
	c.OnShortcut(0, ui.KeyX, once(func() { lw.chatOpen = !lw.chatOpen }))
	c.OnShortcut(0, ui.KeyM, once(func() { a.liveToggleMuteForCell(cell) }))
	a.volumeKeys(c, true, lw.nudge)
	a.appMuteKeys(c)
}

func (lw *liveWindow) topBar(c *ui.Context) {
	ui.Row(c.Key("live-win-title")).Height(42).PaddingX(12).Gap(8).AlignItems(ui.Center).DragWindow().Background(pal.raised).Children(func() {
		livePlatformBadge(c, lw.cell.platform, 18).Tooltip(tl(livePlatformLabel(lw.cell.platform)))
		rawText(c, lw.cell.displayTitle()).FontSize(13).FontWeight(600).TextColor(pal.strong).SingleLine().Grow(1).Shrink(1).MinWidth(0)
		if livepkg.IsDesktopOnly(lw.cell.platform) && iconButton(c.Key("live-win-browser"), iconLink, 14, pal.text, "在浏览器中观看").Tooltip(tl("在浏览器中观看")).Clicked() {
			lw.app.liveOpenBrowser(lw.cell)
		}
		if chip(c.Key("live-win-dock"), "收回主窗口", false).Label(tl("收回主窗口")).Clicked() {
			lw.dockToMain()
			return
		}
		label := onOff(lw.pinned, "取消置顶", "置顶")
		if iconButton(c.Key("live-win-pin"), onOff(lw.pinned, iconPinFilled, iconPin), 15, onOff(lw.pinned, pal.accent, pal.text), label).Tooltip(tl(label)).Clicked() {
			lw.togglePin()
		}
		if iconButton(c.Key("live-win-close"), iconClose, 15, pal.muted, "关闭窗口").Tooltip(tl("关闭窗口")).Clicked() {
			lw.close()
		}
	})
}

func (lw *liveWindow) view(c *ui.Context) {
	if lw.closed {
		return
	}
	a, cell := lw.app, lw.cell
	prev := pal
	defer func() { pal = prev }()
	pal = a.paletteFor(a.orbitIsDark(), modeLive)
	t := onOff(pal.dark, baseDark, baseLight)
	t.Background, t.Text, t.TextMuted = ui.Color{}, pal.text, pal.muted
	t.Accent, t.AccentText = pal.accent, white
	t.Inverse, t.InverseText = onOff(pal.dark, white, ui.Hex("#11141e")), onOff(pal.dark, ui.Hex("#11141e"), white)
	t.Selection = pal.accent.Alpha(.35)
	t.Font = a.effectiveUIFont()
	if lw.win != nil && lw.winBg != pal.bgHex {
		lw.winBg = pal.bgHex
		_ = lw.win.SetBackgroundColor(pal.bgHex)
	}
	c.SetZoom(a.fitZoom())
	c.SetTheme(&t)
	key := fmt.Sprintf("live-win-%d", lw.id)
	root := ui.Column(c.Key(key)).Fill().Font(t.Font)
	lw.shortcuts(c, root)
	if lw.closed {
		return
	}
	a.liveTickCell(c, cell, a.clockNow())
	a.syncAwake()
	cell.surface.begin(lw.win)
	defer cell.surface.end()
	root.Children(func() {
		if !lw.fullScreen() {
			lw.topBar(c)
		}
		if lw.closed {
			return
		}
		ui.Row(c.Key(key + "-body")).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c.Key(key + "-picture")).Grow(1).MinWidth(0).Children(func() { a.liveCellStage(c, a.ml, cell, key) })
			if lw.chatOpen && !lw.closed {
				chat := ui.Row(c.Key(key + "-chat")).Width(304).AlignItems(ui.Stretch)
				if root.Bounds().W < 640 {
					chat.Absolute().Top(0).Bottom(0).Right(0)
				}
				chat.Children(func() { a.liveCellChat(c, a.ml, cell, func() { lw.chatOpen = false }) })
			}
		})
	})
	if lw.indicator.fresh {
		c.AddToast(ui.Toast{ID: "indicator", Title: fmt.Sprintf("%s %s", lw.indicator.label, lw.indicator.value)})
		lw.indicator = indicator{}
	}
	if lw.toast != "" {
		c.Toast(tl(lw.toast))
		lw.toast = ""
	}
}
