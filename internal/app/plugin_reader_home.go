package app

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
	"douyin/internal/plugin"
)

// plugin_reader_home.go lays a reader plugin's home out like weread.qq.com:
// its logo over a centered search field with the hot searches beneath, then
// the plugin's sections, rankings as numbered panels two to a row.

// pluginReaderHero is the top of a reader plugin's home.
func (a *app) pluginReaderHero(c *ui.Context, p *pluginApp, innerW float32) {
	prefix := "pl-" + p.id
	var chips *plugin.FeedSection
	for i := range p.homeSections {
		if p.homeSections[i].Type == "chips" {
			chips = &p.homeSections[i]
			break
		}
	}
	ui.Column(c.Key(prefix+"-hero")).FillWidth().AlignItems(ui.Center).Gap(18).Padding(28, 0, 8, 0).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			if bmp := defaultPluginLogo(p.id); bmp != nil {
				ui.Image(c, bmp).Width(40).Height(40).Radius(10)
			}
			rawText(c, p.manifest.Label).FontSize(28).FontWeight(700).TextColor(pal.strong)
		})

		focused := c.Focused(p.heroBox)
		ui.Row(c.Key(prefix+"-hero-search")).Width(min(640, innerW)).Height(52).Radius(26).
			Padding(0, 8, 0, 22).Gap(10).AlignItems(ui.Center).
			Background(onOff(focused, pal.searchFocus, pal.searchTint)).
			Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).
			Shadow(0, 10, 28, -12, pal.searchShadow).Children(func() {
			ui.Icon(c, iconSearch).Size(18, 18).TextColor(pal.muted)
			in := ui.TextInputBase(c.Key(prefix+"-hero-input"), &p.heroQuery).Bind(&p.heroBox).Grow(1).MinWidth(0).
				Placeholder(tl(p.searchPlaceholder())).FontSize(15.5).Label(tl("搜索 " + p.displayLabel()))
			if in.Submitted() {
				a.pluginSearchFor(p, p.heroQuery)
			}
			if ui.Button(c.Key(prefix+"-hero-go"), tl("搜索")).Disabled(strings.TrimSpace(p.heroQuery) == "").Clicked() {
				a.pluginSearchFor(p, p.heroQuery)
			}
		})

		if chips != nil && len(chips.Cards) > 0 {
			// One line under the search field, as on weread.qq.com: the hot
			// searches that fit, each cut short, the rest left out.
			rowW := min(760, innerW)
			ui.Row(c.Key(prefix + "-hero-chips")).Justify(ui.Center).Gap(pluginChipGap).AlignItems(ui.Center).MaxWidth(rowW).Children(func() {
				rawText(c, chips.Title).FontSize(13).TextColor(pal.muted)
				a.pluginChips(c, p, prefix+"-hero-chip", pluginChipsThatFit(chips.Cards, rowW-pluginChipGap-60))
			})
		}
	})
}

const (
	pluginChipGap     = 10
	pluginChipTextMax = 150 // a chip's title is cut past this width
)

// pluginChipsThatFit keeps the leading cards whose chips fit in w, measured
// as the chip draws them (13 px type, a CJK character as wide as it is tall).
func pluginChipsThatFit(cards []plugin.CatalogCard, w float32) []plugin.CatalogCard {
	used := float32(0)
	for i, card := range cards {
		textW := float32(0)
		for _, r := range strings.TrimSpace(card.Title) {
			textW += onOff(r < 0x2E80, float32(7.5), 13)
		}
		chipW := min(textW, pluginChipTextMax) + 28 + pluginChipGap
		if used+chipW > w {
			return cards[:i]
		}
		used += chipW
	}
	return cards
}

// pluginChips are search shortcuts: each searches its card's title.
func (a *app) pluginChips(c *ui.Context, p *pluginApp, key string, cards []plugin.CatalogCard) {
	for i, card := range cards {
		title := strings.TrimSpace(card.Title)
		if title == "" {
			continue
		}
		chip := ui.ButtonBase(c.Key(key + ":" + strconv.Itoa(i))).Height(32).PaddingX(14).Radius(16).
			AlignItems(ui.Center).FocusRing(false).Label(rawStr(title))
		hovered := chip.Hovered()
		chip.Background(onOff(hovered, pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
			rawText(c, title).FontSize(13).TextColor(onOff(hovered, pal.accent, pal.text)).SingleLine().MaxWidth(pluginChipTextMax)
		})
		if chip.Clicked() {
			p.heroQuery = title
			a.pluginSearchFor(p, title)
		}
	}
}

// pluginChipRow is a chips section outside the reader hero.
func (a *app) pluginChipRow(c *ui.Context, p *pluginApp, key string, sec plugin.FeedSection) {
	ui.Row(c.Key(key)).Wrap().Gap(10).AlignItems(ui.Center).Children(func() {
		rawText(c, pluginFirstNonEmpty(sec.Title, sec.ID)).FontSize(13).TextColor(pal.muted)
		a.pluginChips(c, p, key+":chip", sec.Cards)
	})
}

// pluginSectionHead is a home section's title with its action on the right
// (我的书架, 换一批, 查看全部), as weread.qq.com heads them.
func (a *app) pluginSectionHead(c *ui.Context, key, title, action string) bool {
	clicked := false
	ui.Row(c.Key(key)).AlignItems(ui.Center).Padding(0, 4).Children(func() {
		rawText(c, title).FontSize(17).FontWeight(700).TextColor(pal.strong).Grow(1)
		if action == "" {
			return
		}
		b := ui.ButtonBase(c.Key(key + ":act")).Height(28).PaddingX(6).Radius(6).AlignItems(ui.Center).
			FocusRing(false).Label(tl(action))
		hovered := b.Hovered()
		b.Children(func() {
			ui.Text(c, tl(action)).FontSize(13).TextColor(onOff(hovered, pal.accent, pal.accent.Alpha(0.85))).SingleLine()
		})
		clicked = b.Clicked()
	})
	return clicked
}

// pluginOpenListFor opens a full list (a ranking's 查看全部, a category, the
// whole shelf) as a page of covers, loaded page by page from the plugin.
func (a *app) pluginOpenListFor(p *pluginApp, title, list string) {
	if p == nil || strings.TrimSpace(list) == "" {
		return
	}
	pg := &pluginPage{kind: pluginPageSearch, title: pluginFirstNonEmpty(title, list), list: list, search: newPluginCardList()}
	p.push(pg)
	a.pluginLoadSearchPage(p, pg, false)
}

const (
	pluginTileMinW = 230
	pluginTileRows = 2 // shelf tiles before 查看全部
	pluginListRows = 3 // category tiles before 查看全部 · N 个
)

// pluginTiles is a grid of small cover-and-two-lines cards, four to a row
// at full width: 继续阅读, 我的书架 and 分类.
func (a *app) pluginTiles(c *ui.Context, p *pluginApp, key string, sec plugin.FeedSection, innerW float32) {
	gap := float32(pluginPosterGap)
	cols := max(1, min(4, int((innerW+gap)/(pluginTileMinW+gap))))
	tileW := (innerW - gap*float32(cols-1)) / float32(cols)
	lists := len(sec.Cards) > 0 && sec.Cards[0].ContentKind == plugin.ContentKindList
	shown := cols * onOff(lists, pluginListRows, pluginTileRows)
	expanded := p.homeExpand[sec.ID]
	action := ""
	switch {
	case sec.More != "":
		action = "查看全部"
	case len(sec.Cards) > shown:
		action = onOff(expanded, "收起", fmt.Sprintf("查看全部 · %d 个", len(sec.Cards)))
	}
	ui.Column(c.Key(key)).Gap(12).Children(func() {
		if a.pluginSectionHead(c, key+":head", pluginFirstNonEmpty(sec.Title, sec.ID), action) {
			if sec.More != "" {
				a.pluginOpenListFor(p, sec.Title, sec.More)
			} else {
				if p.homeExpand == nil {
					p.homeExpand = map[string]bool{}
				}
				p.homeExpand[sec.ID] = !expanded
			}
		}
		cards := sec.Cards
		if !expanded || sec.More != "" {
			cards = cards[:min(shown, len(cards))]
		}
		for i := 0; i < len(cards); i += cols {
			ui.Row(c.Key(fmt.Sprintf("%s:row:%d", key, i))).Gap(gap).Children(func() {
				for j, card := range cards[i:min(len(cards), i+cols)] {
					a.pluginTile(c, p, fmt.Sprintf("%s:%d:%s", key, i+j, card.ID), card, tileW)
				}
			})
		}
	})
}

func (a *app) pluginTile(c *ui.Context, p *pluginApp, key string, card plugin.CatalogCard, w float32) {
	title := pluginFirstNonEmpty(card.Title, card.ID)
	tile := ui.ButtonBase(c.Key(key)).Width(w).Height(92).Padding(0, 16).Gap(14).Radius(12).
		AlignItems(ui.Center).FocusRing(false).Label(rawStr(title))
	if card.ContentKind != plugin.ContentKindList {
		a.coverMenu(tile, p.img, card.PosterURL, p.id, title, card.ID)
	}
	hovered := tile.Hovered()
	tile.Background(onOff(hovered, pal.hover, pal.raised)).Border(1, pal.cardBorder).Children(func() {
		a.pluginSmallCover(c, p, card.PosterURL, 42, 58)
		ui.Column(c).Gap(6).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			rawText(c, title).FontSize(14.5).FontWeight(600).TextColor(onOff(hovered, pal.accent, pal.strong)).SingleLine()
			if sub := pluginCardSubline(card); sub != "" {
				rawText(c, sub).FontSize(12.5).TextColor(pal.muted).SingleLine()
			}
		})
	})
	if tile.Clicked() {
		a.pluginOpenCardFor(p, card)
	}
}

// pluginReadingSection is a reader plugin's 继续阅读, latest first: the books
// read here, each with the chapter it was left at, and the cards the plugin
// says were read (ReadAt: on another device too), on its home and in its
// reading list (pluginSyncReading). Per book the later reading wins, this
// app's own upload counting as the reading here; a card from elsewhere keeps
// the title and cover kept here. Opening one resumes from the reader's
// record, not the card's.
func pluginReadingSection(entries []plugin.HistoryEntry, home []plugin.FeedSection, synced []plugin.CatalogCard) plugin.FeedSection {
	type read struct {
		card plugin.CatalogCard
		at   int64
	}
	byID := map[string]read{}
	for _, e := range entries {
		card := plugin.CatalogCard{ID: e.VariantID, Title: e.Title, PosterURL: e.PosterURL}
		if e.Remarks != "" {
			card.Actors = []string{e.Remarks}
		}
		if e.EpisodeTitle != "" {
			card.Remarks = tl(fmt.Sprintf("读到 %s", e.EpisodeTitle))
		}
		byID[e.VariantID] = read{card, e.UpdatedAt.UnixMilli()}
	}
	elsewhere := func(card plugin.CatalogCard) {
		r, ok := byID[card.ID]
		if card.ReadAt <= 0 || ok && card.ReadAt <= r.at+pluginProgressSlack.Milliseconds() {
			return
		}
		card.Title = pluginFirstNonEmpty(card.Title, r.card.Title)
		card.PosterURL = pluginFirstNonEmpty(card.PosterURL, r.card.PosterURL)
		if len(card.Actors) == 0 {
			card.Actors = r.card.Actors
		}
		if card.Title != "" {
			byID[card.ID] = read{card, card.ReadAt}
		}
	}
	for _, sec := range home {
		for _, card := range sec.Cards {
			elsewhere(card)
		}
	}
	for _, card := range synced {
		elsewhere(card)
	}
	reads := slices.SortedFunc(maps.Values(byID), func(x, y read) int {
		return cmp.Or(cmp.Compare(y.at, x.at), strings.Compare(x.card.ID, y.card.ID))
	})
	sec := plugin.FeedSection{ID: "reading", Type: "tiles", Title: "继续阅读"}
	for _, r := range reads {
		sec.Cards = append(sec.Cards, r.card)
	}
	return sec
}

// pluginReadSync is what a reader plugin last said of the reading done on
// any device, for 继续阅读 and the open book.
type pluginReadSync struct {
	cards    []plugin.CatalogCard // its "reading" list: every card with ReadAt
	at       time.Time            // when it was last asked for
	loading  bool
	bookAt   time.Time // when the open book was last checked
	bookBusy bool
}

// pluginReadingSyncEvery is how often at most the plugin is asked again
// unasked: coming back to the window or the plugin, or leaving a book.
const pluginReadingSyncEvery = 30 * time.Second

// pluginReadingBooks is how many of the books read here go along, latest
// first, for their reading elsewhere.
const pluginReadingBooks = 10

// pluginSyncReading asks a reader plugin again for the reading it knows of
// on any device (its "reading" list), so a book read on a phone shows in
// 继续阅读 and the shelf's 已读 notes follow. force asks even if it was just
// asked (the home loaded, F5).
func (a *app) pluginSyncReading(p *pluginApp, force bool) {
	if p == nil || p.inst == nil || !p.hasCap(plugin.CapReader) || p.readSync.loading || p.authChecked && !p.authInfo.SignedIn {
		return
	}
	now := a.clockNow()
	if !force && now.Sub(p.readSync.at) < pluginReadingSyncEvery {
		return
	}
	p.readSync.loading, p.readSync.at = true, now
	var books []string
	for _, e := range p.hist.List() {
		if len(books) == pluginReadingBooks {
			break
		}
		books = append(books, e.VariantID)
	}
	inst, gen := p.inst, p.homeGen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
		res, err := inst.BrowseCatalog(ctx, plugin.BrowseQuery{Page: 1, Filters: map[string]string{"list": "reading", "books": strings.Join(books, ",")}})
		cancel()
		a.post(func() {
			if !a.pluginAlive(p) || p.homeGen != gen {
				return
			}
			p.readSync.loading = false
			if err != nil {
				log.Printf("%s: reading on other devices: %v", p.id, err)
				return
			}
			p.readSync.cards = res.Cards
			synced := map[string]plugin.CatalogCard{}
			for _, c := range res.Cards {
				synced[c.ID] = c
			}
			for i := range p.homeSections {
				for j := range p.homeSections[i].Cards {
					card := &p.homeSections[i].Cards[j]
					if c, ok := synced[card.ID]; ok && card.ReadAt > 0 {
						card.Remarks, card.ReadAt = c.Remarks, c.ReadAt
					}
				}
			}
		})
	}()
}

// pluginReadingRefreshKey is F5 and ⌘R (Ctrl+R) on a reader plugin's home:
// it asks again for the reading done elsewhere. Nil anywhere else.
func (a *app) pluginReadingRefreshKey() func() {
	p := a.activePlugin()
	if !a.mode.isPlugin() || p == nil || !p.hasCap(plugin.CapReader) || p.top() != nil {
		return nil
	}
	return func() { a.pluginSyncReading(p, true) }
}

// pluginCameBack: a reader plugin shows again, its mode chosen or the window
// focused, and catches up with reading done elsewhere meanwhile: the book
// open moves on to where it was read, or 继续阅读 shows it.
func (a *app) pluginCameBack(p *pluginApp) {
	if p == nil || !p.hasCap(plugin.CapReader) || !p.homeLoaded {
		return
	}
	if a.pluginHostsReader(p) {
		a.pluginSyncOpenBook(p)
		return
	}
	a.pluginSyncReading(p, false)
}

// pluginReadingEntry is MyFanqie's record of a reader plugin's book as the
// plugin's 继续阅读 keeps it.
func pluginReadingEntry(it fq.ShelfItem) plugin.HistoryEntry {
	return plugin.HistoryEntry{
		VariantID:    strings.TrimSpace(it.BookID),
		Title:        strings.TrimSpace(it.Title),
		PosterURL:    strings.TrimSpace(it.CoverURL),
		Remarks:      strings.TrimSpace(it.Author),
		EpisodeID:    it.LastItemID,
		EpisodeNum:   max(0, it.LastOrder),
		EpisodeTitle: strings.TrimSpace(it.LastTitle),
		UpdatedAt:    fqFirstNonZeroTime(it.LastReadAt, it.UpdatedAt),
	}
}

// pluginFillReading completes a reader plugin's 继续阅读 once a session.
// Books read before the app kept that list (v0.3.21 saved only the
// reader's place, in MyFanqie's store) join it, and records without a
// title or cover, written from a card that had none, get the plugin's.
func (a *app) pluginFillReading(p *pluginApp) {
	if p == nil || p.inst == nil || p.readingFilled || !p.hasCap(plugin.CapReader) {
		return
	}
	p.readingFilled = true
	if f := a.ensureFQ(); f != nil && f.svc != nil {
		for _, it := range f.svc.ListReadOf(pluginBookSourceID(p.id)) {
			if _, ok := p.hist.Get(it.BookID); !ok {
				p.hist.Put(pluginReadingEntry(it))
			}
		}
	}
	var bare []string
	for _, e := range p.hist.List() {
		if e.Title == "" || e.PosterURL == "" {
			bare = append(bare, e.VariantID)
		}
	}
	if len(bare) == 0 {
		return
	}
	inst := p.inst
	go func() {
		for _, id := range bare {
			ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
			d, err := inst.Detail(ctx, id)
			cancel()
			if err != nil {
				continue
			}
			a.post(func() {
				e, ok := p.hist.Get(id)
				if !a.pluginAlive(p) || !ok {
					return
				}
				e.Title = pluginFirstNonEmpty(e.Title, d.Card.Title)
				e.PosterURL = pluginFirstNonEmpty(e.PosterURL, d.Card.PosterURL)
				if e.Remarks == "" && len(d.Card.Actors) > 0 {
					e.Remarks = d.Card.Actors[0]
				}
				p.hist.Put(e)
			})
		}
	}()
}

// pluginCardSubline is a book's author and its note, or a list's note.
func pluginCardSubline(card plugin.CatalogCard) string {
	var sub []string
	if len(card.Actors) > 0 && strings.TrimSpace(card.Actors[0]) != "" {
		sub = append(sub, strings.TrimSpace(card.Actors[0]))
	}
	if r := strings.TrimSpace(card.Remarks); r != "" {
		sub = append(sub, r)
	}
	return strings.Join(sub, " · ")
}

func (a *app) pluginSmallCover(c *ui.Context, p *pluginApp, url string, w, h float32) {
	ui.Box(c).Width(w).Height(h).Radius(4).Clip().Background(pal.well).Children(func() {
		if p.img != nil && url != "" {
			if bmp := p.img.getSized(url, coverEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
			}
		}
	})
}

// pluginBatch is one row of the section's covers; 换一批 shows the next.
func (a *app) pluginBatch(c *ui.Context, p *pluginApp, key string, sec plugin.FeedSection, cols int, cardW float32) {
	n := len(sec.Cards)
	if n == 0 {
		return
	}
	start := p.homeBatch[sec.ID] % n
	ui.Column(c.Key(key)).Gap(12).Children(func() {
		if a.pluginSectionHead(c, key+":head", pluginFirstNonEmpty(sec.Title, sec.ID), onOff(n > cols, "换一批", "")) {
			if p.homeBatch == nil {
				p.homeBatch = map[string]int{}
			}
			p.homeBatch[sec.ID] = (start + cols) % n
		}
		cards := make([]plugin.CatalogCard, 0, cols)
		for i := 0; i < min(cols, n); i++ {
			cards = append(cards, sec.Cards[(start+i)%n])
		}
		a.pluginCardGrid(c, p, fmt.Sprintf("%s:grid:%d", key, start), cards, cols, cardW)
	})
}

// pluginRankRow lays out the rankings under one 榜单 heading, two panels to a
// row (one when narrow), each its top books in two columns and 查看全部.
func (a *app) pluginRankRow(c *ui.Context, p *pluginApp, key string, secs []plugin.FeedSection, innerW float32) {
	gap := float32(pluginPosterGap)
	panelW := (innerW - gap) / 2
	if innerW < 760 {
		panelW = innerW
	}
	ui.Column(c.Key(key)).Gap(12).Children(func() {
		a.pluginSectionHead(c, key+":head", tl("榜单"), "")
		ui.Row(c.Key(key + ":panels")).Wrap().Gap(gap).AlignItems(ui.Start).Children(func() {
			for i, sec := range secs {
				a.pluginRankPanel(c, p, fmt.Sprintf("%s:%d:%s", key, i, sec.ID), sec, panelW)
			}
		})
	})
}

func (a *app) pluginRankPanel(c *ui.Context, p *pluginApp, key string, sec plugin.FeedSection, w float32) {
	const padX, colGap = 16, 16
	cols := onOff(w >= 520, 2, 1)
	itemW := (w - padX*2 - colGap*float32(cols-1)) / float32(cols)
	ui.Column(c.Key(key)).Width(w).Padding(18, padX, 10, padX).Gap(2).Radius(14).
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		ui.Column(c).Gap(4).Padding(0, 4, 10, 4).Children(func() {
			rawText(c, pluginFirstNonEmpty(sec.Title, sec.ID)).FontSize(17).FontWeight(700).TextColor(pal.accent)
			if s := strings.TrimSpace(sec.Subtitle); s != "" {
				rawText(c, s).FontSize(12).TextColor(pal.muted).SingleLine()
			}
		})
		for i := 0; i < len(sec.Cards); i += cols {
			ui.Row(c.Key(fmt.Sprintf("%s:row:%d", key, i))).Gap(colGap).Children(func() {
				for j, card := range sec.Cards[i:min(len(sec.Cards), i+cols)] {
					a.pluginRankItem(c, p, fmt.Sprintf("%s:%d:%s", key, i+j, card.ID), i+j+1, card, itemW)
				}
			})
		}
		if sec.More != "" {
			more := ui.ButtonBase(c.Key(key + ":more")).Height(36).PaddingX(4).Gap(4).Radius(6).AlignItems(ui.Center).
				FocusRing(false).Label(tl("查看全部"))
			hovered := more.Hovered()
			more.Children(func() {
				ui.Text(c, tl("查看全部")).FontSize(13).TextColor(onOff(hovered, pal.accent, pal.muted))
				rawText(c, "›").FontSize(14).TextColor(onOff(hovered, pal.accent, pal.muted))
			})
			if more.Clicked() {
				a.pluginOpenListFor(p, sec.Title, sec.More)
			}
		}
	})
}

func (a *app) pluginRankItem(c *ui.Context, p *pluginApp, key string, rank int, card plugin.CatalogCard, w float32) {
	title := pluginFirstNonEmpty(card.Title, card.ID)
	row := ui.ButtonBase(c.Key(key)).Width(w).Height(96).Padding(0, 6).Gap(12).Radius(10).
		AlignItems(ui.Center).FocusRing(false).Label(rawStr(title))
	a.coverMenu(row, p.img, card.PosterURL, p.id, title, card.ID)
	hovered := row.Hovered()
	row.Background(onOff(hovered, pal.hover, ui.Transparent)).Children(func() {
		a.pluginSmallCover(c, p, card.PosterURL, 52, 74)
		ui.Column(c).Gap(5).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			rawText(c, strconv.Itoa(rank)+"  "+title).FontSize(14).FontWeight(600).
				TextColor(onOff(hovered, pal.accent, pal.strong)).SingleLine()
			if len(card.Actors) > 0 && strings.TrimSpace(card.Actors[0]) != "" {
				rawText(c, card.Actors[0]).FontSize(12).TextColor(pal.muted).SingleLine()
			}
			if r := strings.TrimSpace(card.Remarks); r != "" {
				rawText(c, r).FontSize(12).TextColor(pal.muted).SingleLine()
			}
		})
	})
	if row.Clicked() {
		a.pluginOpenCardFor(p, card)
	}
}
