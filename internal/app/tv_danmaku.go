package app

import (
	"context"
	"strings"
	"time"
	"unicode"

	"douyin/internal/tvbox"
	"github.com/egoist/mygo/ui"
)

type tvDanmakuService interface {
	SearchDanmaku(context.Context, string, string) ([]tvbox.DanmakuEpisode, error)
	LoadDanmaku(context.Context, string, string) ([]tvbox.Danmaku, error)
}

type tvDanmaku struct {
	open    bool
	query   string
	input   ui.Handle
	matches []tvbox.DanmakuEpisode
	rows    []tvDanmakuRow
	list    ui.ListState
	style   bool // 弹幕设置 shows in place of the source list
	// glideRow is the row under the pointer, since glideAt: its label, when
	// too long for the menu, glides to show its end (#824).
	glideRow int
	glideAt  time.Time
	msg      string
	cancel   context.CancelFunc
	selected tvbox.DanmakuEpisode
	bullets  []dmBullet
	field    dmField
}

func (d *tvDanmaku) stop() {
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
		d.msg = ""
	}
}

func (t *tvApp) resetDanmakuSource() {
	t.dmSourceEdited = false
	if tp := t.player; tp != nil {
		tp.dm.stop()
		tp.dm = tvDanmaku{}
	}
}

func (a *app) tvSaveDanmakuSource(t *tvApp) {
	if t.store == nil {
		return
	}
	st, err := t.store.SetDanmakuSource(t.dmSourceDraft)
	if err != nil {
		a.toast = err.Error()
		return
	}
	if st.DanmakuSource != t.state.DanmakuSource {
		t.resetDanmakuSource()
	}
	t.state = st
	t.dmSourceEdited = false
	a.toast = "弹幕源已保存"
}

// A nil episode searches. A selection with no ID loads the URL itself.
func (a *app) tvRequestDanmaku(tp *tvPlayer, source string, episode *tvbox.DanmakuEpisode) {
	svc, ok := a.tv.svc.(tvDanmakuService)
	d := &tp.dm
	d.stop()
	if !ok {
		d.msg = "弹幕源不可用"
		return
	}
	query := strings.TrimSpace(d.query)
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.msg = "正在加载弹幕…"
	if episode == nil {
		d.matches, d.rows = nil, nil
		d.msg = "正在搜索弹幕…"
	}
	go func() {
		var matches []tvbox.DanmakuEpisode
		var bullets []dmBullet
		var err error
		if episode == nil {
			matches, err = svc.SearchDanmaku(ctx, source, query)
		} else {
			var items []tvbox.Danmaku
			items, err = svc.LoadDanmaku(ctx, source, episode.ID)
			bullets = make([]dmBullet, len(items))
			for i, v := range items {
				bullets[i] = dmBullet{At: v.At, Text: v.Text, Mode: v.Mode, Color: v.Color}
			}
		}
		a.post(func() {
			defer cancel()
			if ctx.Err() != nil || a.tv == nil || a.tv.player != tp {
				return
			}
			d.cancel = nil
			d.msg = ""
			if err != nil {
				d.msg = err.Error()
				return
			}
			if episode == nil {
				d.matches, d.rows = matches, tvDanmakuRows(matches)
				d.list = ui.ListState{}
				if len(matches) == 0 {
					d.msg = "没有匹配的剧集"
				}
				return
			}
			d.bullets, d.field, d.selected = bullets, dmField{}, *episode
			a.setDanmakuHidden(modeTVBox, false)
			d.open = false
		})
	}()
}

func (a *app) tvDanmakuMenu(c *ui.Context, tp *tvPlayer, inline bool) {
	d := &tp.dm
	btn := chip(c.Key("tv-danmaku"), "弹幕", len(d.bullets) > 0 && !a.dmHidden(modeTVBox)).Label(tl("选择弹幕"))
	if !inline {
		// Mirror the skip control above the timeline when the bar is full.
		btn.Absolute().Left(12).Bottom(66).Background(ui.RGBA(0, 0, 0, onOff(btn.Hovered(), float32(0.8), 0.55)))
	}
	if btn.Clicked() {
		open := !d.open
		a.tvCloseMenus(tp)
		d.open = open
		d.style = false
		if open && d.query == "" {
			d.query = tp.title()
		}
	}
	barMenu(c, "tv-danmaku-picker", btn, &d.open, 360, func() {
		source := a.tv.state.DanmakuSource
		ui.Row(c).Gap(6).Padding(4).AlignItems(ui.Center).Children(func() {
			if chip(c.Key("toggle"), onOff(a.dmHidden(modeTVBox), "开启弹幕", "关闭弹幕"), true).Clicked() {
				a.toggleDanmaku(modeTVBox)
				d.field = dmField{}
			}
			if toggleChip(c.Key("style"), "弹幕设置", d.style).Clicked() {
				d.style = !d.style
			}
			ui.Box(c).Grow(1)
			if chip(c.Key("clear"), "清除弹幕", true).Clicked() {
				d.stop()
				d.bullets = nil
				d.selected = tvbox.DanmakuEpisode{}
				d.field = dmField{}
				d.msg = ""
			}
		})
		if d.style {
			a.danmakuSettingsPanel(c, "tv-dm-style", &d.open)
			return
		}
		if len(d.bullets) > 0 {
			ui.Text(c, rawStr(tvJoin(tvDanmakuEpisodeLabel(d.selected), d.selected.Work))).FontSize(12).TextColor(vid.accent).PaddingX(10).SingleLine()
		}
		if source != "" {
			ui.Row(c).Gap(5).Padding(5).AlignItems(ui.Center).Children(func() {
				in := ui.TextInputBase(c.Key("tv-dm-title"), &d.query).Bind(&d.input).Grow(1).MinWidth(0).
					Height(32).PaddingX(8).Radius(6).Background(vid.press).TextColor(white).FontSize(13).
					Label(tl("弹幕片名")).Placeholder(tl("请输入片名"))
				if in.Changed() {
					d.stop()
					d.matches, d.rows = nil, nil
					d.msg = ""
				}
				if chip(c.Key("search"), "搜索弹幕", true).Clicked() || in.Submitted() {
					a.tvRequestDanmaku(tp, source, nil)
				}
			})
			if choice(c, "加载弹幕直链", false).Clicked() {
				a.tvRequestDanmaku(tp, source, &tvbox.DanmakuEpisode{Title: tl("弹幕直链")})
			}
		} else {
			ui.Text(c, tl("请在设置 → MyTV 中填写自定义弹幕源")).Padding(10).FontSize(12).TextColor(vid.muted)
		}
		if tp.res != nil && tvbox.ValidDanmakuSource(tp.res.DanmakuURL) && choice(c, "加载片源弹幕", false).Clicked() {
			a.tvRequestDanmaku(tp, tp.res.DanmakuURL, &tvbox.DanmakuEpisode{Title: tl("片源弹幕")})
		}
		if d.msg != "" {
			ui.Text(c, tl(d.msg)).Padding(8).FontSize(12).TextColor(vid.muted).MaxLines(2)
		}
		if len(d.rows) > 0 {
			_, h := c.Size()
			hot := -1
			ui.List(c.Key("tv-dm-matches"), &d.list, len(d.rows), func(i int) {
				r := d.rows[i]
				if r.match < 0 {
					w := ui.Text(c.Key(i), rawStr(r.label)).FontSize(11.5).FontWeight(600).TextColor(vid.muted).Padding(8, 10, 2, 10).SingleLine()
					if w.Truncated() {
						w.Tooltip(rawStr(r.label))
					}
					return
				}
				ep := d.matches[r.match]
				b, over := tvDanmakuChoice(c, d, i, r.label, d.selected.ID == ep.ID)
				if over {
					hot = i
				}
				if b.Clicked() {
					a.tvRequestDanmaku(tp, source, &ep)
				}
			}).Height(min(290, max(80, h-275), float32(len(d.rows))*30))
			if hot != d.glideRow {
				d.glideRow, d.glideAt = hot, c.Now()
			}
		}
	})
}

// tvDanmakuRow is a line of the danmaku search results: a work's name over
// its episodes (match -1), or an episode, matches[match], by its label.
type tvDanmakuRow struct {
	match int
	label string
}

// tvDanmakuRows names each work once, above its episodes, so that an
// episode's line has room for what tells it apart from the next (#824):
// 「余红旧事(2026)【电视剧】from iqiyi」 over 「第1集」, 「第2集」…
func tvDanmakuRows(matches []tvbox.DanmakuEpisode) []tvDanmakuRow {
	var rows []tvDanmakuRow
	for i, ep := range matches {
		if ep.Work != "" && (i == 0 || matches[i-1].Work != ep.Work) {
			rows = append(rows, tvDanmakuRow{match: -1, label: ep.Work})
		}
		rows = append(rows, tvDanmakuRow{match: i, label: tvDanmakuEpisodeLabel(ep)})
	}
	return rows
}

// tvDanmakuEpisodeLabel is an episode's title without what its work's line
// already says: dandanplay titles one 「【qiyi】余红旧事 第1集」 under the work
// 「余红旧事(2026)【电视剧】from iqiyi」, which leaves 「第1集」.
func tvDanmakuEpisodeLabel(ep tvbox.DanmakuEpisode) string {
	title := strings.TrimSpace(ep.Title)
	s := title
	if strings.HasPrefix(s, "【") {
		if end := strings.Index(s, "】"); end > 0 {
			s = strings.TrimSpace(s[end+len("】"):])
		}
	}
	name := ep.Work
	if cut := strings.IndexAny(name, "(（【["); cut >= 0 {
		name = name[:cut]
	}
	if name = strings.TrimSpace(name); name != "" {
		if rest, ok := strings.CutPrefix(s, name); ok {
			s = strings.TrimLeftFunc(rest, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("-_·:：/.", r) })
		}
	}
	if s == "" {
		return title
	}
	return s
}

// tvDanmakuChoice is an episode's line of the results, a menu choice whose
// label, under the pointer and too long for the line, glides left to show
// its end and back. Only that line repaints, and only while it moves: the
// view is not built again for it.
func tvDanmakuChoice(c *ui.Context, d *tvDanmaku, row int, label string, on bool) (b ui.Element, over bool) {
	const padX, size = 10, 13
	b = ui.ButtonBase(c.Key(row)).Role(ui.RoleMenuItemRadio).Checked(on).Label(rawStr(label)).Height(30).PaddingX(padX).Radius(7).Justify(ui.Start).
		AlignItems(ui.Center).FocusRing(false)
	over = b.Hovered() || b.FocusVisible()
	if over {
		b.Background(vid.press)
	}
	span := ui.Span{Text: label, Size: size, Weight: onOff(on, 700, 500), Color: onOff(on, vid.accent, vid.text)}
	tw, th := c.MeasureText(0, span)
	room := b.Bounds().W - 2*padX
	glide := over && room > 0 && tw > room
	b.Children(func() {
		if !glide {
			ui.Text(c, rawStr(label)).FontSize(size).FontWeight(span.Weight).TextColor(span.Color).SingleLine().Shrink(1).MinWidth(0)
			return
		}
		reduce := c.Preferences().ReduceMotion
		ui.Box(c).Grow(1).MinWidth(0).Height(th).Draw(func(p *ui.Painter, r ui.Rect) {
			since := d.glideAt
			if d.glideRow != row {
				since = p.Now()
			}
			x, next := marqueeOffset(p.Now().Sub(since), tw-r.W, reduce)
			p.Clip(r, 0, func() { p.RichText(r.X+x, r.Y, 0, span) })
			switch {
			case next == 0:
				p.AnimationFrame()
			case next > 0:
				p.After(next)
			}
		})
	})
	return b, over
}

const (
	marqueeHold    = 900 * time.Millisecond  // at the start, before it glides
	marqueeEndHold = 1500 * time.Millisecond // at the end, before it starts over
	marqueeSpeed   = 40                      // DIPs a second
)

// marqueeOffset is how far left a label over DIPs too long shows from,
// elapsed since it began: it holds at its start, glides at marqueeSpeed
// until its end shows, holds there and starts over. next is how long the
// offset stays put, 0 while it glides; under reduced motion it rests at the
// end, next -1.
func marqueeOffset(elapsed time.Duration, over float32, reduce bool) (x float32, next time.Duration) {
	if over <= 0 {
		return 0, -1
	}
	if reduce {
		return -over, -1
	}
	glide := time.Duration(float64(over) / marqueeSpeed * float64(time.Second))
	t := elapsed % (marqueeHold + glide + marqueeEndHold)
	switch {
	case t < marqueeHold:
		return 0, marqueeHold - t
	case t < marqueeHold+glide:
		return -over * float32(t-marqueeHold) / float32(glide), 0
	default:
		return -over, marqueeHold + glide + marqueeEndHold - t
	}
}

func (a *app) tvDanmakuLayer(c *ui.Context, tp *tvPlayer, bounds ui.Rect, pointerOff bool) {
	if tp.live || tp.pl.vp == nil || len(tp.dm.bullets) == 0 || a.clear || a.dmHidden(modeTVBox) {
		return
	}
	top, h := a.danmakuBand(tp.pl.vp, bounds)
	ui.Box(c.Key("tv-dm-band")).Absolute().Top(top).Left(0).Right(0).Height(h).PassThrough().Children(func() {
		a.danmakuLayer(c, "tv-dm-layer", !tp.paused, func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
			if pointerOff || tp.hud.overlayHovered || tp.menuOpen() {
				pt = dmPointer{}
			}
			rate := a.rateOf(modeTVBox)
			at := tp.currentPos()
			if !tp.seeking {
				at -= time.Duration(float64(late) * rate)
			}
			flying, next := flyDanmakuBullets(a, &tp.dm.field, tp.dm.bullets, at, w, h, pt)
			if tp.seeking {
				return flying, seekPollEvery
			}
			if next > 0 {
				next = time.Duration(float64(next) / rate)
			}
			return flying, next
		})
	})
}
