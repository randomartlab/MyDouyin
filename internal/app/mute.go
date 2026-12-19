package app

import (
	"slices"

	"github.com/egoist/mygo/ui"
)

// globalMuteKeyNote is what 快捷键 says of 全局静音 / 取消静音's key.
const globalMuteKeyNote = "静音或恢复全部模式与窗口的声音；在别的程序里也能按"

// appMuteKeyNote is what 快捷键 says of 应用静音 / 取消静音's key.
const appMuteKeyNote = "静音全部模式、小窗和独立播放窗口，切视频、切模式仍静音；再按恢复各自原来的音量"

// setGlobalMute silences every player the app has, in every mode, 小窗, 分屏
// and detached window, or gives each back its sound (#981). loudness, sound
// and the detached windows' gains read globalMute, so each player's own
// volume and mute stay as they were, and what opens meanwhile opens silent.
func (a *app) setGlobalMute(on bool) {
	a.globalMute = on
	a.setVolume(a.volume, a.muted) // the main window's players, 分屏's and B 站's windows
	for _, lw := range a.liveWindows() {
		lw.cell.applyVolume(lw.cell.volume, lw.cell.muted)
	}
	a.toast = onOff(on, "已全局静音", "已取消全局静音")
	a.redraw()
}

func (a *app) toggleGlobalMute() { a.setGlobalMute(!a.globalMute) }

// maxVideoMutes is how many videos 临时单视频静音 remembers (#980), the one
// muted longest ago forgotten first, so that settings.json stays small.
const maxVideoMutes = 500

// videoMutes are the short videos muted for themselves, by ID, oldest
// first as settings.json keeps them.
type videoMutes struct {
	ids []string
	set map[string]bool
}

func (m *videoMutes) has(id string) bool { return m.set[id] }

func (m *videoMutes) add(id string) {
	if id == "" || m.set[id] {
		return
	}
	if m.set == nil {
		m.set = map[string]bool{}
	}
	if len(m.ids) >= maxVideoMutes {
		delete(m.set, m.ids[0])
		m.ids = slices.Delete(m.ids, 0, 1)
	}
	m.ids = append(m.ids, id)
	m.set[id] = true
}

// remove forgets id, and reports whether it was muted.
func (m *videoMutes) remove(id string) bool {
	if !m.set[id] {
		return false
	}
	delete(m.set, id)
	m.ids = slices.DeleteFunc(m.ids, func(x string) bool { return x == id })
	return true
}

// load puts back the IDs settings.json kept, the newest maxVideoMutes.
func (m *videoMutes) load(ids []string) {
	*m = videoMutes{}
	for _, id := range ids[max(0, len(ids)-maxVideoMutes):] {
		m.add(id)
	}
}

// shownVideoMuted reports whether the short video showing is one muted for
// itself (#980).
func (a *app) shownVideoMuted() bool {
	s := a.shownVideo()
	return s != nil && a.videoMutes.has(s.v.ID)
}

// toggleVideoMute mutes s alone, remembered by its ID for when it shows
// again, or gives it its sound back (#980).
func (a *app) toggleVideoMute(s *slot) {
	if s == nil || s.v.ID == "" {
		return
	}
	on := !a.videoMutes.remove(s.v.ID)
	if on {
		a.videoMutes.add(s.v.ID)
	}
	a.setVolume(a.volume, a.muted)
	switch {
	case on:
		a.indicate("当前视频已临时静音", "")
	case a.globalMute:
		a.indicate("当前视频已取消临时静音，全局静音仍开着", "")
	default:
		a.indicate("当前视频已恢复声音", "")
	}
}

// unmuteShownVideo forgets that the video showing was muted for itself, as
// its sound is turned up or down or unmuted (#980).
func (a *app) unmuteShownVideo() {
	if s := a.shownVideo(); s != nil {
		a.videoMutes.remove(s.v.ID)
	}
}

// syncVideoMute gives the players the sound of the video showing once that
// changes between one muted for itself and one not, however it came to
// show: a key, the wheel, a click, 连播 or the way back (#980).
func (a *app) syncVideoMute() {
	if a.shownVideoMuted() != a.videoMuteOn {
		a.setVolume(a.volume, a.muted)
	}
}

// appMuteKeys registers 应用静音 / 取消静音's keys on the window c draws: the
// main window, 小窗 or a detached player's, after that window's own keys.
func (a *app) appMuteKeys(c *ui.Context) {
	for _, k := range a.bound(actAppMute).combos {
		c.OnShortcut(k.mods, k.key, func() {
			if !c.ShortcutRepeated() {
				a.toggleGlobalMute()
			}
		})
	}
}
