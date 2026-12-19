package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/yt"
)

// The side pane's playback bar (#166) is docked under its picture, never
// over it or its subtitles: a seek bar across the pane, then play, the
// episodes and the time at the left, and the side's own menus, fit and sound
// at the right, as many as the pane's width holds.

// sideOption is an item of a side bar menu: what it says, whether it is the
// one playing, and what choosing it does.
type sideOption struct {
	label string
	on    bool
	pick  func()
}

// sideOptions is labels as menu items, cur the one playing, pick choosing
// one by its index.
func sideOptions(labels []string, cur int, pick func(int)) []sideOption {
	out := make([]sideOption, len(labels))
	for i, l := range labels {
		out[i] = sideOption{label: l, on: i == cur, pick: func() { pick(i) }}
	}
	return out
}

// sideMenuKind is which of the side bar's menus is open: one at a time.
// splitState.setSide closes it with what it was for.
type sideMenuKind uint8

const (
	sideMenuNone sideMenuKind = iota
	sideMenuSpeed
	sideMenuQuality
	sideMenuEpisodes
	sideMenuVolume
	sideMenuMode // the mode beside, from the bar's name at its top left
)

// toggleSideMenu opens k, closing the one open, or closes k.
func (a *app) toggleSideMenu(k sideMenuKind) {
	a.split.menu = onOff(a.split.menu == k, sideMenuNone, k)
	a.split.reveal = a.split.menu == sideMenuEpisodes
}

// sideSpeeds are the side bar's speeds, fastest first as the players list
// theirs.
var sideSpeeds = []float64{3, 2.5, 2, 1.5, 1.25, 1, 0.75, 0.5}

// The side bar's items that give way when the pane is too narrow for all of
// them, as hgBarItem: in this order, the first kept longest. Play, the time
// and the sound always show.
const (
	sideBarSpeed = iota
	sideBarQuality
	sideBarEpisodes
	sideBarDanmaku
	sideBarFit
	sideBarNav // 上一集 and 下一集; 选集 reaches them too
	sideBarItems
)

// The side bar's measures: the row's padding at each end and its gap, its
// icons (their buttons 16 wider), and its chips' text, padding and widest
// text.
const (
	sideBarPad      = 8
	sideBarGap      = 2
	sideBarIcon     = 15
	sideChipFont    = 12
	sideChipPadX    = 8
	sideChipTextMax = 84
)

// sideTextW is about how wide s shows at size: a CJK character an em, any
// other 0.6 of one, a little over most fonts' digits and Latin.
func sideTextW(s string, size float32) float32 {
	w := float32(0)
	for _, r := range s {
		w += onOff(r >= 0x2E80, size, size*0.6)
	}
	return w
}

// sideChipW is what a chip saying label takes of the row, the gap before it
// too.
func sideChipW(label string) float32 {
	return min(sideTextW(tl(label), sideChipFont), sideChipTextMax) + 2*sideChipPadX + sideBarGap
}

// sideClock is the side bar's time: where it plays, or where the seek bar is
// dragged to, of how long.
func (a *app) sideClock(sp sidePlay) string {
	at := sp.at
	if a.split.seeking && sp.dur > 0 {
		at = time.Duration(float64(sp.dur) * float64(a.split.seekAt))
	}
	return playerTime(clock(at), clock(sp.dur))
}

// speedLabel is speed s as a chip says it: 倍速 at 1x.
func speedLabel(s float64) string {
	if math.Abs(s-1) < 0.01 {
		return "倍速"
	}
	return strconv.FormatFloat(s, 'f', -1, 64) + "x"
}

// sideBarShows is which of the side bar's items show in a pane w wide.
func (a *app) sideBarShows(w float32, sp sidePlay) []bool {
	btn := float32(sideBarIcon + 16 + sideBarGap)
	clockW := sideTextW(a.sideClock(sp), 12) + 10 // its margins
	if sp.live {
		clockW = sideTextW(tl("直播"), 11.5) + 2*7 + 6 + 5 + 10 // padding, the dot and its gap, margins
	}
	base := 2*sideBarPad + 2*btn + clockW + 8 // play, the sound, the least room between the groups
	widths := make([]float32, sideBarItems)
	if !sp.live {
		widths[sideBarSpeed] = sideChipW(speedLabel(a.speedOf(a.split.side)))
	}
	if sp.qualities != nil && sp.quality != "" {
		widths[sideBarQuality] = sideChipW(sp.quality)
	}
	if sp.episodes != nil {
		widths[sideBarEpisodes] = sideChipW("选集")
	}
	if sp.dmFly != nil {
		widths[sideBarDanmaku] = sideChipW("弹")
	}
	widths[sideBarFit] = btn
	if sp.step != nil && (sp.canPrev || sp.canNext) {
		widths[sideBarNav] = 2 * btn
	}
	return fitBar(w, base, widths)
}

// sideControls is the side pane's playback bar, w wide: the seek bar across
// it, hidden for a live stream, over a row of what w holds.
func (a *app) sideControls(c *ui.Context, sp sidePlay, w float32) {
	show := a.sideBarShows(w, sp)
	button := func(key string, icon *ui.SVG, label string, color ui.Color) ui.Element {
		return iconButton(c.Key(key), icon, sideBarIcon, color, label).Tooltip(tl(label))
	}
	ui.Column(c.Key("split-side-controls")).Background(pal.raised).Children(func() {
		if !sp.live && sp.seek != nil {
			a.sideSeekBar(c, sp)
		} else {
			ui.Box(c).Height(1).Background(pal.hairline)
		}
		ui.Row(c.Key("split-side-buttons")).Height(40).PaddingX(sideBarPad).Gap(sideBarGap).AlignItems(ui.Center).Children(func() {
			if button("split-side-toggle", onOff(sp.paused, iconPlay, iconPause), onOff(sp.paused, "副栏播放", "副栏暂停"), pal.text).Clicked() && sp.toggle != nil {
				sp.toggle()
			}
			if show[sideBarNav] && sp.step != nil && (sp.canPrev || sp.canNext) {
				if button("split-side-prev", iconBack, "副栏上一集", onOff(sp.canPrev, pal.text, pal.faint)).Disabled(!sp.canPrev).Clicked() {
					sp.step(-1)
				}
				if button("split-side-next", iconNext, "副栏下一集", onOff(sp.canNext, pal.text, pal.faint)).Disabled(!sp.canNext).Clicked() {
					sp.step(1)
				}
			}
			if sp.live {
				ui.Row(c.Key("split-side-live")).Height(20).PaddingX(7).Gap(5).Radius(10).Margin(0, 4, 0, 6).AlignItems(ui.Center).
					Background(ui.RGB(242, 54, 69)).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(white)
					ui.Text(c, tl("直播")).FontSize(11.5).FontWeight(700).TextColor(white).SingleLine()
				})
			} else {
				ui.Text(c, tl(a.sideClock(sp))).FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(pal.muted).
					SingleLine().Margin(0, 4, 0, 6)
			}
			ui.Box(c).Grow(1)
			if show[sideBarDanmaku] && sp.dmFly != nil {
				if sideChip(c, "split-side-dm", "弹", onOff(a.dmHidden(a.split.side), "副栏开启弹幕", "副栏关闭弹幕"), !a.dmHidden(a.split.side), false).Clicked() {
					a.toggleDanmaku(a.split.side)
					if sp.dmLoad != nil {
						sp.dmLoad()
					}
				}
			}
			if show[sideBarEpisodes] && sp.episodes != nil {
				a.sideEpisodesMenu(c, sp, w)
			}
			if show[sideBarQuality] && sp.qualities != nil && sp.quality != "" {
				a.sideQualityMenu(c, sp, w)
			}
			if show[sideBarSpeed] && !sp.live {
				a.sideSpeedMenu(c)
			}
			if show[sideBarFit] {
				label := onOff(a.split.sideCover, "副栏恢复原比例", "副栏去黑边")
				if button("split-side-fit", iconFitVideo, label, onOff(a.split.sideCover, pal.accent, pal.text)).Clicked() {
					a.split.sideCover = !a.split.sideCover
				}
			}
			a.sideVolumeButton(c)
		})
	})
}

// sideChip is a text button of the side bar in the pane's colours: lit while
// on, pressed while its menu is open.
func sideChip(c *ui.Context, key, text, label string, on, open bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(sideChipPadX).Radius(7).Center().Shrink(0).FocusRing(false).Label(tl(label))
	switch {
	case on:
		b.Background(pal.accent.Alpha(onOff(b.Hovered() || open, float32(0.2), 0.12)))
	case b.Hovered() || open:
		b.Background(pal.press)
	}
	return b.Children(func() {
		ui.Text(c, tl(text)).FontSize(sideChipFont).FontWeight(600).TextColor(onOff(on, pal.accent, pal.text)).
			SingleLine().MaxWidth(sideChipTextMax)
	})
}

// sideBarMenu rises k's menu, width wide, from anchor while it is open; a
// click outside it closes it.
func (a *app) sideBarMenu(c *ui.Context, k sideMenuKind, anchor ui.Element, width float32, items func()) {
	open := a.split.menu == k
	barMenu(c, fmt.Sprintf("split-side-menu-%d", k), anchor, &open, width, items)
	if !open && a.split.menu == k {
		a.split.menu = sideMenuNone
	}
}

// sideSpeedMenu chooses the side mode's speed; the main pane's stays its own.
func (a *app) sideSpeedMenu(c *ui.Context) {
	side := a.split.side
	cur := a.speedOf(side)
	label := speedLabel(cur)
	b := sideChip(c, "split-side-speed", label, "副栏倍速："+label, math.Abs(cur-1) >= 0.01, a.split.menu == sideMenuSpeed)
	if b.Clicked() {
		a.toggleSideMenu(sideMenuSpeed)
	}
	a.sideBarMenu(c, sideMenuSpeed, b, 84, func() {
		for _, s := range sideSpeeds {
			if choice(c, strconv.FormatFloat(s, 'f', -1, 64)+"x", math.Abs(s-cur) < 0.01).Clicked() {
				a.split.menu = sideMenuNone
				a.setSpeed(side, s)
			}
		}
	})
}

// sideQualityMenu chooses the side's definition, or its line.
func (a *app) sideQualityMenu(c *ui.Context, sp sidePlay, w float32) {
	b := sideChip(c, "split-side-quality", sp.quality, "副栏清晰度："+sp.quality, false, a.split.menu == sideMenuQuality)
	if b.Clicked() {
		a.toggleSideMenu(sideMenuQuality)
	}
	a.sideBarMenu(c, sideMenuQuality, b, min(172, w-16), func() {
		for _, o := range sp.qualities() {
			if choice(c, o.label, o.on).Clicked() {
				a.split.menu = sideMenuNone
				o.pick()
			}
		}
	})
}

// sideEpisodesMenu, 选集, goes to any episode or part of what the side
// plays, the one playing marked and scrolled to as it opens.
func (a *app) sideEpisodesMenu(c *ui.Context, sp sidePlay, w float32) {
	open := a.split.menu == sideMenuEpisodes
	b := sideChip(c, "split-side-episodes", "选集", "副栏选集", false, open)
	if b.Clicked() {
		a.toggleSideMenu(sideMenuEpisodes)
	}
	a.sideBarMenu(c, sideMenuEpisodes, b, min(240, w-16), func() {
		opts := sp.episodes()
		ui.Text(c, tl(fmt.Sprintf("选集（%d）", len(opts)))).FontSize(11.5).FontWeight(600).TextColor(vid.muted).Margin(4, 10, 4, 10)
		ui.Scroll(c.Key("split-side-episode-list")).MaxHeight(300).Shrink(0).Gap(1).Children(func() {
			for i, o := range opts {
				item := sideEpisodeItem(c, i, o)
				if o.on && a.split.reveal {
					item.ScrollIntoView()
					a.split.reveal = false
				}
				if item.Clicked() {
					a.split.menu = sideMenuNone
					o.pick()
				}
			}
		})
	})
}

// sideEpisodeItem is episode i in 选集: its name from the left, cut short
// where the menu is too narrow, marked while it plays.
func sideEpisodeItem(c *ui.Context, i int, o sideOption) ui.Element {
	b := ui.ButtonBase(c.Key(fmt.Sprintf("split-side-ep:%d", i))).Role(ui.RoleMenuItemRadio).Checked(o.on).Label(tl(o.label)).
		Height(30).PaddingX(10).Radius(7).AlignItems(ui.Center).Justify(ui.Start).FocusRing(false)
	if b.Hovered() || b.FocusVisible() {
		b.Background(vid.press)
	}
	return b.Children(func() {
		ui.Text(c, tl(o.label)).FontSize(13).FontWeight(onOff(o.on, 700, 500)).TextColor(onOff(o.on, vid.accent, vid.text)).
			SingleLine().Shrink(1).MinWidth(0)
	})
}

// sideVolumeButton is the side pane's sound, apart from the main pane's:
// hovering the speaker opens its slider, a click mutes or unmutes, the wheel
// turns it up or down. The speaker and the slider hover as one, as
// volumeButton's.
func (a *app) sideVolumeButton(c *ui.Context) {
	silent := a.split.sideMuted || a.sideVolume() == 0
	label := onOff(silent, "副栏取消静音", "副栏静音")
	nudge := func(d float64) { a.setSideVolume(a.sideVolume()+d, false) }
	b := iconButton(c.Key("split-side-volume"), onOff(silent, iconMuted, iconVolume), sideBarIcon+1, pal.text, label).
		HandleInput(a.volumeWheel(nudge))
	if b.Clicked() {
		v := a.sideVolume()
		if silent && v == 0 {
			v = 0.5
		}
		a.setSideVolume(v, !silent)
	}

	hover := b.Hovered() || a.split.volumeHeld
	if bb := b.Bounds(); bb.W > 0 && a.split.volumeRect.W > 0 {
		px, py, _ := b.PointerPosition()
		hover = hover || nearby(a.split.volumeRect, bb.X+px, bb.Y+py, 12)
	}
	switch {
	case hover:
		a.split.menu = sideMenuVolume
	case a.split.menu == sideMenuVolume:
		a.split.menu = sideMenuNone
	}
	if !hover {
		a.split.volumeRect, a.split.volumeHeld = ui.Rect{}, false
	}
	open := a.split.menu == sideMenuVolume
	a.volumeMenu(c, "split-side-volume-menu", b, &open, nudge, func() {
		if v, ok := a.volumeControl(c, "split-side-volume", "副栏音量大小", onOff(a.split.sideMuted, 0, a.sideVolume()), &a.split.volumeHeld); ok {
			a.setSideVolume(v, false)
		}
	}, &a.split.volumeRect)
	if !open && a.split.menu == sideMenuVolume {
		a.split.menu = sideMenuNone
	}
}

// sideSeekBar is the side player's progress across the pane: a click or a
// drag seeks there, the time under the pointer above it, and the bar's clock
// follows the drag.
func (a *app) sideSeekBar(c *ui.Context, sp sidePlay) {
	bar := ui.Box(c.Key("split-side-seek")).Height(18).Margin(2, 12, 0, 12).Cursor(ui.CursorPointer).Label(tl("副栏进度"))
	w := bar.Bounds().W
	frac := func(x float32) float32 {
		if w <= 0 {
			return 0
		}
		return max(0, min(1, x/w))
	}
	bar.HandleInput(func(ev ui.InputEvent) bool {
		switch {
		case ev.Kind == ui.InputPointerDown && ev.Button == 0 && sp.dur > 0:
			a.split.seeking, a.split.seekAt = true, frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerMove && a.split.seeking:
			a.split.seekAt = frac(ev.X)
			return true
		case ev.Kind == ui.InputPointerUp && a.split.seeking:
			a.split.seeking = false
			if !ev.Canceled {
				sp.seek(time.Duration(float64(sp.dur) * float64(frac(ev.X))))
			}
			return true
		}
		return false
	})
	f := float32(0)
	if sp.dur > 0 {
		f = min(1, float32(sp.at)/float32(sp.dur))
	}
	px, _, over := bar.PointerPosition()
	pointer := frac(px)
	if a.split.seeking {
		f, pointer = a.split.seekAt, a.split.seekAt
	}
	hot := (over || a.split.seeking) && sp.dur > 0
	accent := pal.accent
	track := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.18), ui.RGBA(17, 20, 30, 0.12))
	ahead := onOff(pal.dark, ui.RGBA(255, 255, 255, 0.34), ui.RGBA(17, 20, 30, 0.22))
	knob := onOff(pal.dark, white, accent)
	seeking := a.split.seeking
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		h := onOff(hot, float32(5), 3)
		y := r.Y + r.H/2 - h/2
		p.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: h}, track, h/2)
		if hot && !seeking && pointer > f {
			p.Fill(ui.Rect{X: r.X, Y: y, W: r.W * pointer, H: h}, ahead, h/2)
		}
		p.Fill(ui.Rect{X: r.X, Y: y, W: r.W * f, H: h}, accent, h/2)
		if hot {
			const k = 12
			p.Fill(ui.Rect{X: r.X + r.W*f - k/2, Y: y + h/2 - k/2, W: k, H: k}, knob, k/2)
		}
	})
	if !hot || w <= 0 {
		return
	}
	bar.Children(func() {
		tip := clock(time.Duration(float64(sp.dur) * float64(pointer)))
		tipW := sideTextW(tip, 11.5) + 16
		x := max(0, min(w-tipW, w*pointer-tipW/2)) // within the bar, so within the pane
		ui.Box(c.Key("split-side-seek-tip")).Absolute().Bottom(22).Left(x).Width(tipW).Height(22).Radius(6).Center().
			Background(ui.Hex("#2b2b2e")).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).PassThrough().Children(func() {
			ui.Text(c, tl(tip)).FontSize(11.5).FontWeight(600).FontFeatures("tnum").TextColor(white).SingleLine()
		})
	})
}

// sideDanmaku flies the side mode's bullet comments over its picture in
// stage, while 弹 is on: in the band the picture takes when it shows whole.
// Its layer is its own, so the main pane's flies on beside it.
func (a *app) sideDanmaku(c *ui.Context, sp sidePlay, stage ui.Rect) {
	if sp.dmFly == nil || a.dmHidden(a.split.side) {
		return
	}
	top, height := float32(0), stage.H
	if !a.split.sideCover {
		top, height = a.danmakuBand(sp.vp, stage)
	}
	ui.Box(c.Key("split-side-dm-band")).Absolute().Top(top).Left(0).Right(0).Height(height).PassThrough().Children(func() {
		a.danmakuLayer(c, "split-side-dm", !sp.paused, sp.dmFly)
	})
}

// The side bar's menus of each mode, built while open.

func (a *app) hgSideQualities(hp *hgPlayer) func() []sideOption {
	return func() []sideOption {
		shown := hp.qualityShown()
		var out []sideOption
		for _, q := range hp.qualityOptions() {
			out = append(out, sideOption{label: q, on: strings.EqualFold(q, shown), pick: func() { a.hgSetQuality(q) }})
		}
		return out
	}
}

func (a *app) hgSideEpisodes(hp *hgPlayer) func() []sideOption {
	if len(hp.episodes) <= 1 {
		return nil
	}
	return func() []sideOption {
		labels := make([]string, len(hp.episodes))
		for i := range hp.episodes {
			labels[i] = fmt.Sprintf("第%d集", hp.episodeNumber(i))
		}
		return sideOptions(labels, hp.epIdx, a.hgPlayEpisode)
	}
}

func (a *app) biliSideQualities(bp *biliPlayer) func() []sideOption {
	return func() []sideOption {
		var out []sideOption
		for _, q := range bp.qualityOptions() {
			out = append(out, sideOption{label: biliQualityText(q), on: q.QN == bp.pb.Quality, pick: func() { a.biliPickQuality(q) }})
		}
		return out
	}
}

func (a *app) biliLiveSideQualities(lp *biliLivePlayer) func() []sideOption {
	if len(lp.pb.AcceptQualities) == 0 {
		return nil
	}
	return func() []sideOption {
		var out []sideOption
		for _, q := range lp.pb.AcceptQualities {
			out = append(out, sideOption{label: q.Label, on: q.QN == lp.pb.Quality, pick: func() { a.biliLiveSetQuality(lp, q) }})
		}
		return out
	}
}

// biliSideEpisodes is the 番剧's episodes, the video's parts, or its
// collection's videos, as 上一集 and 下一集 step through them.
func (a *app) biliSideEpisodes(bp *biliPlayer) func() []sideOption {
	switch {
	case bp.pgc != nil && len(bp.pgc.Episodes) > 1:
		return func() []sideOption {
			labels := make([]string, len(bp.pgc.Episodes))
			for i, ep := range bp.pgc.Episodes {
				labels[i] = pgcEpisodeLabel(ep)
			}
			return sideOptions(labels, bp.pgcEpIdx, a.biliPlayPGCEpisode)
		}
	case len(bp.detail.Pages) > 1:
		return func() []sideOption {
			labels := make([]string, len(bp.detail.Pages))
			for i, pg := range bp.detail.Pages {
				labels[i] = strings.TrimSpace(fmt.Sprintf("P%d %s", i+1, pg.Part))
			}
			return sideOptions(labels, bp.partIdx, a.biliPlayPart)
		}
	case bp.seasonEpIndex() >= 0:
		return func() []sideOption {
			eps := bp.detail.Season.Episodes
			labels := make([]string, len(eps))
			for i, ep := range eps {
				labels[i] = ep.Title
			}
			return sideOptions(labels, bp.seasonEpIndex(), func(i int) { a.biliPlaySeasonEpisode(eps[i]) })
		}
	}
	return nil
}

func (a *app) ytSideQualities(yp *ytPlayer) func() []sideOption {
	return func() []sideOption {
		out := []sideOption{{label: "自动", on: yp.wantHeight == 0, pick: func() { a.ytSetQuality(0) }}}
		for _, h := range yp.heights {
			out = append(out, sideOption{label: yt.QualityLabel(h, 0), on: yp.wantHeight == h, pick: func() { a.ytSetQuality(h) }})
		}
		return out
	}
}

func (a *app) rrSideQualities(rp *rrPlayer) func() []sideOption {
	if a.rr == nil || len(rp.qualityOptions()) == 0 {
		return nil
	}
	r := a.rr
	return func() []sideOption {
		var out []sideOption
		for _, q := range rp.qualityOptions() {
			out = append(out, sideOption{
				label: rrQualityText(r, q), on: q.Code != "" && strings.EqualFold(q.Code, rp.pb.Quality),
				pick: func() { a.rrSetQuality(rp, q) },
			})
		}
		return out
	}
}

func (a *app) rrSideEpisodes(rp *rrPlayer) func() []sideOption {
	return func() []sideOption {
		labels := make([]string, len(rp.detail.Episodes))
		for i, ep := range rp.detail.Episodes {
			labels[i] = rrPlayerEpisodeLabel(ep, i)
		}
		return sideOptions(labels, rp.epIdx, a.rrPlayEpisode)
	}
}

func (a *app) tvSideEpisodes(tp *tvPlayer) func() []sideOption {
	return func() []sideOption {
		return sideOptions(tvEpisodeLabels(tp.episodes()), tp.epIdx, func(i int) { a.tvPlayEpisode(tp.routeIdx, i, 0) })
	}
}
