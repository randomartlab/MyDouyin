package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/plugin"
)

// plugin_waterfall.go is the desktop for a plugin whose manifest says
// "layout": "waterfall" (MyXHS), laid out as xiaohongshu.com: the plugin's
// channels in the sidebar (发现, 视频, and 我 once signed in), a row of tabs
// over each channel (its first filter's options), and the notes as a
// masonry of covers that keep their shape, each with its title, author and
// likes. A channel's notes come from BrowseCatalog with Kind set to the
// channel's id and the tab as that filter's value.

// A waterfall keeps more pictures than the other modes' default (keepPictures,
// pictureBudget, 48 and 12 MiB): a screen of it is some 20 covers of about
// 480x640, 1.2 MB each, and as many avatars, and an open note adds its
// picture at up to 1600 (some 8 MB), its comments' avatars and emojis. Under
// the default a note's page sent the covers away, to load again one after
// another on the way back, as MyBili's watch page did (#349).
const (
	pluginWaterfallPictureKeep   = 240
	pluginWaterfallPictureBudget = 64 << 20
)

const (
	pluginWaterfallMinW   = 250 // 5 columns at a full-width window, as the site has
	pluginWaterfallMaxCol = 5
	pluginWaterfallGap    = 20
	pluginWaterfallFooter = 64 // title and author line under a cover, for balancing the columns
)

// pluginWaterfall holds a waterfall plugin's channels and their lists.
type pluginWaterfall struct {
	chans       []plugin.ChannelSpec
	chansAuth   int8 // the sign-in state chans were read for: 1 signed out, 2 signed in
	chansBusy   bool
	chanID      string
	tab         map[string]string
	lists       map[string]*pluginCardList
	scroll      ui.ScrollState
	scrollOwner string
	notes       map[string]*pluginNoteState // by work id (plugin_note.go)
	// seq is the list a note was opened from, which ↑/↓ and the wheel
	// step through (plugin_note.go); its pages loaded later count too.
	seq *pluginCardList
	// emojis are the plugin's emoji pictures by name (plugin_note.go).
	emojis      map[string]string
	emojisAsked bool
	wheelAcc    float32
	wheelAt     time.Time
}

func pluginIsWaterfall(p *pluginApp) bool {
	return p != nil && p.manifest.Layout == plugin.LayoutWaterfall
}

func pluginAuthState(p *pluginApp) int8 {
	return onOff(p.authInfo.SignedIn, int8(2), 1)
}

// waterfallChannels are the channels as last read from the plugin,
// or its manifest's before that.
func (p *pluginApp) waterfallChannels() []plugin.ChannelSpec {
	if len(p.wf.chans) > 0 {
		return p.wf.chans
	}
	return p.manifest.Channels
}

func (p *pluginApp) waterfallChannel() (plugin.ChannelSpec, bool) {
	chans := p.waterfallChannels()
	for _, ch := range chans {
		if ch.ID == p.wf.chanID {
			return ch, true
		}
	}
	if len(chans) > 0 {
		return chans[0], true
	}
	return plugin.ChannelSpec{}, false
}

// waterfallTabs is the channel's row of tabs: its first filter's key and options.
func waterfallTabs(ch plugin.ChannelSpec) (string, []plugin.FilterOption) {
	if len(ch.Filters) == 0 {
		return "", nil
	}
	return ch.Filters[0].Key, ch.Filters[0].Options
}

func (p *pluginApp) waterfallTab(ch plugin.ChannelSpec) string {
	if v, ok := p.wf.tab[ch.ID]; ok {
		return v
	}
	if _, opts := waterfallTabs(ch); len(opts) > 0 {
		return opts[0].Value
	}
	return ""
}

func (p *pluginApp) waterfallList(ch plugin.ChannelSpec) *pluginCardList {
	key := ch.ID + "\x00" + p.waterfallTab(ch)
	if p.wf.lists == nil {
		p.wf.lists = map[string]*pluginCardList{}
	}
	l := p.wf.lists[key]
	if l == nil {
		l = newPluginCardList()
		p.wf.lists[key] = l
	}
	return l
}

// pluginWaterfallEnsure reads the channels again when signing in or out
// changed them, and loads the shown list's first page.
func (a *app) pluginWaterfallEnsure(p *pluginApp) {
	if p.hasCap(plugin.CapCookieAuth) && !p.authChecked {
		return // the channels depend on it: 我 is there only signed in
	}
	if st := pluginAuthState(p); p.wf.chansAuth != st && !p.wf.chansBusy {
		a.pluginWaterfallLoadChannels(p, st)
	}
	ch, ok := p.waterfallChannel()
	if !ok {
		return
	}
	if l := p.waterfallList(ch); !l.loaded && !l.loading && l.err == "" {
		a.pluginWaterfallLoad(p, ch, false)
	}
}

func (a *app) pluginWaterfallLoadChannels(p *pluginApp, st int8) {
	p.wf.chansBusy = true
	inst := p.inst
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		specs, err := inst.Channels(ctx)
		cancel()
		a.post(func() {
			if !a.pluginAlive(p) {
				return
			}
			p.wf.chansBusy = false
			p.wf.chansAuth = st
			if err == nil && len(specs) > 0 {
				p.wf.chans = specs
			}
		})
	}()
}

func (a *app) pluginWaterfallLoad(p *pluginApp, ch plugin.ChannelSpec, more bool) {
	l := p.waterfallList(ch)
	if l.loading || p.inst == nil {
		return
	}
	reqPage := 1
	if more {
		if !l.hasMore {
			return
		}
		reqPage = max(1, l.page)
	} else {
		l.reset()
	}
	l.loading = true
	l.err = ""
	gen := l.gen
	q := plugin.BrowseQuery{Kind: ch.ID, Page: reqPage, Limit: pluginCatalogPageLimit}
	if key, _ := waterfallTabs(ch); key != "" {
		q.Filters = map[string]string{key: p.waterfallTab(ch)}
	}
	inst := p.inst
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
		res, err := inst.BrowseCatalog(ctx, q)
		cancel()
		a.post(func() {
			if !a.pluginAlive(p) || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			added := l.appendUnique(res.Cards)
			l.page = reqPage + 1
			l.hasMore = res.HasMore && added > 0
		})
	}()
}

// pluginWaterfallSelect shows a channel, from the sidebar.
// Pressed again on the channel showing, it is refreshed, as the other modes'
// docks are.
func (a *app) pluginWaterfallSelect(p *pluginApp, id string) {
	if len(p.stack) == 0 && p.root == pluginRootWaterfall {
		if cur, ok := p.waterfallChannel(); ok && cur.ID == id {
			a.pluginWaterfallRefresh(p, cur)
			return
		}
	}
	for len(p.stack) > 0 {
		a.pluginPopFor(p)
	}
	p.root = pluginRootWaterfall
	p.wf.chanID = id
	a.pluginEnsureLoadedFor(p)
}

// pluginWaterfallRefresh loads the channel's tab showing afresh from its
// first page, a new batch on a feed like 推荐, back at the top.
func (a *app) pluginWaterfallRefresh(p *pluginApp, ch plugin.ChannelSpec) {
	p.wf.scrollOwner = "" // the view starts its scroll over
	a.pluginWaterfallLoad(p, ch, false)
}

// pluginWaterfallDockIcon picks a sidebar icon for a channel by its id.
func pluginWaterfallDockIcon(id string) *ui.SVG {
	switch id {
	case "explore", "home":
		return iconCompass
	case "video":
		return iconFilm
	case "me":
		return iconUser
	}
	return iconGrid
}

func (a *app) pluginWaterfallView(c *ui.Context, p *pluginApp) {
	ch, ok := p.waterfallChannel()
	if !ok {
		return
	}
	inset, innerW := a.pluginWaterfallInner(c, p)
	a.pluginEnsureEmojis(p) // for the titles
	prefix := "pl-" + p.id + "-wf"
	l := p.waterfallList(ch)
	_, tabs := waterfallTabs(ch)
	cur := p.waterfallTab(ch)
	owner := ch.ID + "\x00" + cur
	if p.wf.scrollOwner != owner {
		p.wf.scrollOwner = owner
		p.wf.scroll = ui.ScrollState{}
	}

	a.registerBackToTopScroll(&p.wf.scroll)
	ui.Scroll(c.Key(prefix+"-scroll:"+owner)).Grow(1).Padding(8, inset+barGutter, 28, inset).Gap(18).
		TrackScroll(&p.wf.scroll).Children(func() {
		if len(tabs) > 0 {
			ui.Row(c.Key(prefix + "-tabs")).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
				for _, opt := range tabs {
					on := opt.Value == cur
					label := pluginFirstNonEmpty(opt.Label, opt.Value)
					b := ui.ButtonBase(c.Key(prefix + "-tab:" + ch.ID + ":" + opt.Value)).Height(36).PaddingX(16).Radius(18).
						AlignItems(ui.Center).FocusRing(false).Label(rawStr(label))
					hovered := b.Hovered()
					b.Background(onOff(on, pal.well, onOff(hovered, pal.hover, ui.Transparent))).Children(func() {
						rawText(c, label).FontSize(15).FontWeight(onOff(on, 600, 400)).
							TextColor(onOff(on, pal.strong, pal.muted)).SingleLine()
					})
					switch {
					case b.Clicked() && on: // the tab showing, pressed again: refreshed
						a.pluginWaterfallRefresh(p, ch)
					case b.Clicked():
						if p.wf.tab == nil {
							p.wf.tab = map[string]string{}
						}
						p.wf.tab[ch.ID] = opt.Value
						a.pluginEnsureLoadedFor(p)
					}
				}
			})
		}

		if len(l.items) == 0 {
			if pluginGuestRefused(p, l) {
				a.pluginWaterfallFoot(c, p, prefix+":"+owner, l, nil)
				return
			}
			a.pluginErrorBanner(c, prefix+":"+owner, l.err, func() { a.pluginWaterfallLoad(p, ch, false) })
			switch {
			case l.loading || !l.loaded && l.err == "":
				ui.Text(c, tl("正在加载笔记…")).FontSize(13.5).TextColor(pal.muted).Padding(20, 0)
			case l.loaded:
				ui.Text(c, tl("这里还没有笔记")).FontSize(13.5).TextColor(pal.muted).Padding(20, 0)
			}
			return
		}
		a.pluginWaterfall(c, p, prefix+"-grid:"+owner, l, innerW)
		a.pluginWaterfallFoot(c, p, prefix+":"+owner, l, func() { a.pluginWaterfallLoad(p, ch, true) })
	})
}

// pluginWaterfallFoot ends a waterfall: the next page loads as it shows. A
// page the site refuses to a guest (its captcha after the first page) asks
// to sign in instead of showing the error.
func (a *app) pluginWaterfallFoot(c *ui.Context, p *pluginApp, key string, l *pluginCardList, onMore func()) {
	if pluginGuestRefused(p, l) {
		ui.Row(c.Key(key+":login")).Justify(ui.Center).Gap(12).AlignItems(ui.Center).Padding(12, 0).Children(func() {
			ui.Text(c, tl("登录后继续浏览更多笔记")).FontSize(13).TextColor(pal.muted)
			if ui.Button(c.Key(key+":login-btn"), tl("登录")).Clicked() {
				a.pluginOpenAuth(p)
			}
		})
		return
	}
	a.pluginErrorBanner(c, key+":more", l.err, onMore)
	a.pluginLoadMoreBtn(c, key, &l.auto, len(l.items), l.loading, l.hasMore, l.err, onMore)
}

// pluginGuestRefused: the list failed for a guest of a plugin one can sign
// in to, which on xiaohongshu.com is its captcha; signing in is the way on.
func pluginGuestRefused(p *pluginApp, l *pluginCardList) bool {
	return l.err != "" && !p.authInfo.SignedIn && (pluginQRCapable(p) || p.hasCap(plugin.CapCookieAuth))
}

// pluginWaterfallAspect is a cover's width over height as the waterfall
// draws it: the card's own shape, no taller than 3:4 nor wider than 4:3
// (as on the site), 3:4 when unknown.
func pluginWaterfallAspect(card plugin.CatalogCard) float32 {
	r := float32(card.PosterAspect)
	if r <= 0 {
		return 0.75
	}
	return max(0.75, min(4.0/3, r))
}

// pluginWaterfall lays cards out in columns, each card going to the column
// that is shortest so far, so the columns end about level.
func (a *app) pluginWaterfall(c *ui.Context, p *pluginApp, key string, l *pluginCardList, innerW float32) {
	cards := l.items
	gap := float32(pluginWaterfallGap)
	cols := max(2, min(pluginWaterfallMaxCol, int((innerW+gap)/(pluginWaterfallMinW+gap))))
	colW := (innerW - gap*float32(cols-1)) / float32(cols)
	columns := make([][]int, cols)
	heights := make([]float32, cols)
	for i, card := range cards {
		shortest := 0
		for j := range heights {
			if heights[j] < heights[shortest] {
				shortest = j
			}
		}
		columns[shortest] = append(columns[shortest], i)
		heights[shortest] += colW/pluginWaterfallAspect(card) + pluginWaterfallFooter + gap
	}
	ui.Row(c.Key(key)).Gap(gap).AlignItems(ui.Start).Children(func() {
		for j, idx := range columns {
			ui.Column(c.Key(fmt.Sprintf("%s:col:%d", key, j))).Width(colW).Gap(gap + 4).Children(func() {
				for _, i := range idx {
					a.pluginNoteCard(c, p, fmt.Sprintf("%s:%d:%s", key, i, cards[i].ID), cards[i], colW, l)
				}
			})
		}
	})
}

// pluginNoteCard is one note in the waterfall: its cover (▶ on a video), a
// title of up to two lines, the author's avatar and name, and the likes.
func (a *app) pluginNoteCard(c *ui.Context, p *pluginApp, key string, card plugin.CatalogCard, w float32, from *pluginCardList) {
	title := pluginFirstNonEmpty(card.Title, card.ID)
	btn := ui.ButtonBase(c.Key(key)).Column().Width(w).Gap(8).AlignItems(ui.Stretch).FocusRing(false).Label(rawStr(title))
	a.coverMenu(btn, p.img, card.PosterURL, p.id, title, card.ID)
	hovered := btn.Hovered()
	btn.Children(func() {
		cover := ui.Box(c.Key(key + ":cover")).Width(w).Height(w / pluginWaterfallAspect(card)).Radius(14).Clip().Background(pal.well)
		if hovered {
			cover.Shadow(0, 10, 24, -8, pal.cardShadow)
		}
		cover.Children(func() {
			if p.img != nil && card.PosterURL != "" {
				if bmp := p.img.getSized(card.PosterURL, coverEdge); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
			}
			if card.ContentKind != plugin.ContentKindGallery {
				ui.Box(c).Absolute().Top(10).Right(10).Size(24, 24).Radius(12).Center().Background(ui.RGBA(0, 0, 0, 0.42)).Children(func() {
					ui.Icon(c, iconPlay).Size(11, 11).TextColor(white)
				})
			}
		})
		a.pluginNoteText(c, p, key+":title", title, noteText{size: 14, weight: 500}).LineHeight(1.4).MaxLines(2).Padding(0, 4).
			TextColor(onOff(hovered, pal.accent, pal.strong))
		author := ""
		if len(card.Actors) > 0 {
			author = strings.TrimSpace(card.Actors[0])
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(0, 4).Children(func() {
			// The author opens their page, as on the site; the rest of the card the note.
			a.pluginPersonButton(c, p, key+":who", plugin.NoteUser{ID: card.AuthorID, Name: author, Token: card.AuthorToken}, func(over bool) {
				a.pluginNoteCardAuthor(c, p, card, author, over)
			})
			ui.Box(c).Grow(1)
			ui.Icon(c, iconHeart).Size(14, 14).TextColor(pal.muted)
			rawText(c, fqFormatCompactCount(int64(card.HeatValue))).FontSize(12.5).TextColor(pal.muted).SingleLine()
		})
	})
	if btn.Clicked() {
		p.wf.seq = from
		a.pluginOpenCardFor(p, card)
	}
}

// pluginNoteCardAuthor is a card's author: their avatar and name.
func (a *app) pluginNoteCardAuthor(c *ui.Context, p *pluginApp, card plugin.CatalogCard, author string, hovered bool) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
		ui.Box(c).Size(20, 20).Radius(10).Clip().Background(pal.well).Children(func() {
			if p.img != nil && card.AvatarURL != "" {
				// the key and size pluginAvatar loads it at, for one copy across the note's page
				if bmp := p.img.getKeyed("@cmav:"+card.AvatarURL, card.AvatarURL, 96); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
				}
			}
		})
		rawText(c, author).FontSize(12.5).TextColor(onOff(hovered, pal.text, pal.muted)).SingleLine().Shrink(1).MinWidth(0)
	})
}

// pluginWaterfallInner is the width a waterfall's columns share, and the
// side margin around them.
func (a *app) pluginWaterfallInner(c *ui.Context, p *pluginApp) (inset, inner float32) {
	w, _ := a.roomSize(c)
	inset = 24
	return inset, max(360, w-a.pageLeft()-2*inset-barGutter)
}

// pluginWaterfallSearchField centers the site's wider search pill over the
// notes, between the top bar's left and right groups.
func (a *app) pluginWaterfallSearchField(c *ui.Context, p *pluginApp) (left, width float32) {
	w, _ := a.roomSize(c)
	l, r := a.topLeftEnd, a.topRightX
	if l <= 0 {
		l = brandBarLeft() + 150
	}
	if r <= 0 {
		r = w - 330
	}
	l, r = l+topGap, r-topGap
	mid := (w + a.pageLeft()) / 2
	width = min(600, 2*min(mid-l, r-mid))
	if width >= 260 {
		return mid - width/2, width
	}
	width = max(0, min(600, r-l))
	return r - width, width
}
