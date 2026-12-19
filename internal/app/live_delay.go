package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	livepkg "douyin/internal/live"
	"douyin/internal/media"
)

const (
	liveMaxPlaybackDelaySec   = int(media.MaxLiveDelay / time.Second) // 30
	liveMaxDelayedDanmaku     = 1500
	liveDanmakuLateDropWindow = 1500 * time.Millisecond
)

var liveDelayPresets = []int{0, 3, 5, 10, 15, 30}

func clampLiveDelaySec(sec int) int {
	if sec < 0 {
		return 0
	}
	if sec > liveMaxPlaybackDelaySec {
		return liveMaxPlaybackDelaySec
	}
	return sec
}

func liveRoomDelayKey(p livepkg.Platform, roomID string) string {
	rid := strings.TrimSpace(roomID)
	if !livepkg.IsLivePlatform(p) || rid == "" {
		return ""
	}
	return livepkg.ChannelDedupKey(livepkg.Channel{Platform: p, RoomID: rid})
}

func normalizeLiveRoomDelays(in map[string]int) map[string]int {
	if len(in) == 0 {
		return nil
	}
	var out map[string]int
	for k, v := range in {
		cleanKey := strings.ToLower(strings.TrimSpace(k))
		if platform, roomID, ok := strings.Cut(strings.TrimSpace(k), ":"); ok && strings.EqualFold(platform, string(livepkg.PlatformYouTube)) {
			cleanKey = liveRoomDelayKey(livepkg.PlatformYouTube, roomID)
		}
		sec := clampLiveDelaySec(v)
		if cleanKey == "" || sec == 0 {
			continue
		}
		if out == nil {
			out = make(map[string]int, len(in))
		}
		out[cleanKey] = sec
	}
	return out
}

func (a *app) liveRoomDelaySec(p livepkg.Platform, roomID string) int {
	key := liveRoomDelayKey(p, roomID)
	if key == "" || len(a.settingsSave.liveRoomDelays) == 0 {
		return 0
	}
	return clampLiveDelaySec(a.settingsSave.liveRoomDelays[key])
}

func (a *app) liveSetRoomDelayForCell(cell *liveCell, sec int) {
	if cell == nil || !cell.hasRoom() {
		return
	}
	sec = clampLiveDelaySec(sec)
	key := liveRoomDelayKey(cell.platform, cell.roomID)
	prev := a.liveRoomDelaySec(cell.platform, cell.roomID)
	if cell.delaySec == sec && prev == sec {
		return
	}
	if key != "" && prev != sec {
		if sec == 0 {
			delete(a.settingsSave.liveRoomDelays, key)
			if len(a.settingsSave.liveRoomDelays) == 0 {
				a.settingsSave.liveRoomDelays = nil
			}
		} else {
			if a.settingsSave.liveRoomDelays == nil {
				a.settingsSave.liveRoomDelays = make(map[string]int, 4)
			}
			a.settingsSave.liveRoomDelays[key] = sec
		}
		a.saveSettings()
	}

	changed := cell.delaySec != sec
	cell.delaySec = sec
	if changed {
		cell.dmDelay.reset()
	}

	msg := "已恢复实时播放"
	if sec > 0 {
		msg = fmt.Sprintf("已设播放延迟 +%d 秒", sec)
	}
	if cell.owner != nil {
		cell.owner.toast = msg
	} else {
		a.toast = msg
	}
	if changed && cell.state != livepkg.StateOffline {
		a.liveLoadStreamForCell(cell, false)
	}
}

func (a *app) liveToggleDelayMenu(cell *liveCell) {
	if cell == nil || !cell.hasRoom() || cell.state == livepkg.StateOffline {
		return
	}
	if a.ml != nil {
		a.ml.focusCell(cell)
	}
	if cell.menuOpen == "delay" {
		cell.menuOpen = ""
	} else {
		cell.menuOpen = "delay"
	}
}

// --- Danmaku synchronization delay queue ---

type delayedLiveMsg struct {
	dueAt time.Time
	msg   livepkg.DanmakuMsg
}

type liveDanmakuDelayQueue struct {
	items       []delayedLiveMsg
	pausedSince time.Time
}

func (q *liveDanmakuDelayQueue) reset() {
	q.items = nil
	q.pausedSince = time.Time{}
}

func (q *liveDanmakuDelayQueue) enqueue(msg livepkg.DanmakuMsg, delay time.Duration, now time.Time) {
	if len(q.items) >= liveMaxDelayedDanmaku {
		// Use bounded admission (tail-drop) for normal danmaku so messages
		// approaching delivery are never starved under sustained room traffic.
		if !msg.SuperChat {
			return
		}
		// SuperChats bypass tail-drop by evicting the newest normal message.
		dropIdx := -1
		for i := len(q.items) - 1; i >= 0; i-- {
			if !q.items[i].msg.SuperChat {
				dropIdx = i
				break
			}
		}
		if dropIdx < 0 {
			dropIdx = 0
		}
		q.items = append(q.items[:dropIdx], q.items[dropIdx+1:]...)
	}
	if msg.SuperChat {
		// The SC panel counts down against the delayed picture, not the live edge.
		if !msg.At.IsZero() {
			msg.At = msg.At.Add(delay)
		}
		if !msg.ExpiresAt.IsZero() {
			msg.ExpiresAt = msg.ExpiresAt.Add(delay)
		}
	}
	q.items = append(q.items, delayedLiveMsg{dueAt: now.Add(delay), msg: msg})
}

// drainDue removes and returns messages whose dueAt <= now. While paused, no
// messages are released; resuming from a brief pause rebases queued deadlines
// so danmaku stays aligned with the resumed picture. Normal danmaku that remain
// stale beyond liveDanmakuLateDropWindow are skipped, whereas SuperChats are preserved.
func (q *liveDanmakuDelayQueue) drainDue(now time.Time, paused bool) (ready []livepkg.DanmakuMsg, nextWait time.Duration) {
	if paused {
		if q.pausedSince.IsZero() && len(q.items) > 0 {
			q.pausedSince = now
		}
		return nil, 0
	}
	if !q.pausedSince.IsZero() {
		if shift := now.Sub(q.pausedSince); shift > 0 && shift <= livePauseSuspendAfter {
			for i := range q.items {
				q.items[i].dueAt = q.items[i].dueAt.Add(shift)
			}
		}
		q.pausedSince = time.Time{}
	}
	if len(q.items) == 0 {
		return nil, 0
	}
	consumed := 0
	for consumed < len(q.items) && !q.items[consumed].dueAt.After(now) {
		it := q.items[consumed]
		consumed++
		if !it.msg.SuperChat && now.Sub(it.dueAt) > liveDanmakuLateDropWindow {
			continue
		}
		ready = append(ready, it.msg)
	}
	if consumed > 0 {
		q.items = append(q.items[:0], q.items[consumed:]...)
	}
	if len(q.items) > 0 {
		nextWait = max(time.Millisecond, q.items[0].dueAt.Sub(now))
	}
	return ready, nextWait
}

// --- UI: Delay chip popover and context submenu ---

func (a *app) liveCellDelayMenu(c *ui.Context, l *liveApp, cell *liveCell, paneKey string) {
	on := cell.delaySec > 0
	label := "延迟"
	if on {
		label = fmt.Sprintf("+%ds", cell.delaySec)
	}
	btn := chip(c.Key(paneKey+"-delay"), label, on).Label(tl("播放延迟")).
		Tooltip(tl("调节当前直播间播放与弹幕同步延迟 (D)"))
	if btn.Clicked() {
		l.focusCell(cell)
		cell.menuOpen = onOff(cell.menuOpen == "delay", "", "delay")
	}
	open := cell.menuOpen == "delay"
	barMenu(c, paneKey+"-delay-menu", btn, &open, 212, func() {
		ui.Row(c.Key(paneKey+"-delay-head")).Padding(2, 4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("播放延迟")).FontSize(12).FontWeight(700).TextColor(white).Grow(1)
			valTxt := "实时"
			if cell.delaySec > 0 {
				valTxt = fmt.Sprintf("+%d 秒", cell.delaySec)
			}
			ui.Text(c, tl(valTxt)).FontSize(11.5).FontWeight(600).TextColor(onOff(on, vid.accent, vid.muted))
		})

		// Fine +/- 1s stepper
		ui.Row(c.Key(paneKey+"-delay-step")).Padding(2, 4).Gap(6).AlignItems(ui.Center).Children(func() {
			minus := ui.ButtonBase(c.Key(paneKey + "-delay-minus")).Height(26).Grow(1).Radius(6).Center().
				FocusRing(false).Disabled(cell.delaySec <= 0).Background(ui.RGBA(255, 255, 255, 0.10)).Label(tl("减少 1 秒"))
			minus.Children(func() {
				ui.Text(c, "-1s").FontSize(11.5).FontWeight(600).TextColor(onOff(cell.delaySec > 0, white, vid.faint))
			})
			if minus.Clicked() {
				a.liveSetRoomDelayForCell(cell, cell.delaySec-1)
			}

			plus := ui.ButtonBase(c.Key(paneKey + "-delay-plus")).Height(26).Grow(1).Radius(6).Center().
				FocusRing(false).Disabled(cell.delaySec >= liveMaxPlaybackDelaySec).Background(ui.RGBA(255, 255, 255, 0.10)).Label(tl("增加 1 秒"))
			plus.Children(func() {
				ui.Text(c, "+1s").FontSize(11.5).FontWeight(600).TextColor(onOff(cell.delaySec < liveMaxPlaybackDelaySec, white, vid.faint))
			})
			if plus.Clicked() {
				a.liveSetRoomDelayForCell(cell, cell.delaySec+1)
			}
		})

		// Quick presets
		ui.Row(c.Key(paneKey+"-delay-presets")).Padding(2, 4).Gap(4).Wrap().Children(func() {
			for _, sec := range liveDelayPresets {
				s := sec
				active := cell.delaySec == s
				txt := "实时"
				if s > 0 {
					txt = fmt.Sprintf("+%ds", s)
				}
				pBtn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-delay-p-%d", paneKey, s))).Height(24).PaddingX(8).Radius(6).Center().
					FocusRing(false).Label(tl(txt)).
					Background(onOff(active, vid.accent, ui.RGBA(255, 255, 255, 0.08)))
				pBtn.Children(func() {
					ui.Text(c, tl(txt)).FontSize(11).FontWeight(onOff(active, 700, 500)).TextColor(white).SingleLine()
				})
				if pBtn.Clicked() {
					cell.menuOpen = ""
					a.liveSetRoomDelayForCell(cell, s)
				}
			}
		})
	})
	if !open && cell.menuOpen == "delay" {
		cell.menuOpen = ""
	}
}

func (a *app) liveDelaySubmenu(m *ui.Menu, cell *liveCell) {
	if cell == nil || !cell.hasRoom() {
		return
	}
	m.Submenu(tl("播放延迟"), func(m *ui.Menu) {
		for _, sec := range liveDelayPresets {
			s := sec
			lbl := "实时 (0s)"
			if s > 0 {
				lbl = fmt.Sprintf("+%d 秒", s)
			}
			if m.Item(tl(lbl)).Radio(cell.delaySec == s).Chosen() {
				a.liveSetRoomDelayForCell(cell, s)
			}
		}
	})
}
