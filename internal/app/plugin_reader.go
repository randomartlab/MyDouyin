package app

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
	"douyin/internal/plugin"
)

// plugin_reader.go opens the books of reader plugins (manifest capability
// "reader", such as MyWXRead) in MyFanqie's reader: the plugin is plugged in
// as an fq external source ("plugin-<id>"), so paging, fonts, themes,
// auto-reading, bookmarks, in-book search and local progress are the ones
// MyFanqie readers already have. The reader draws full-canvas on the plugin's
// page, and progress also goes up to the plugin (the service's own record).

// pluginReaderOf answers the plugin instance as a chapter reader when the
// plugin both declares the reader capability and implements the contract.
func pluginReaderOf(p *pluginApp) plugin.ChapterReader {
	if p == nil || p.inst == nil || !p.hasCap(plugin.CapReader) {
		return nil
	}
	cr, _ := p.inst.(plugin.ChapterReader)
	return cr
}

func pluginBookSourceID(id string) string {
	return fq.ExternalSourcePrefix + id
}

// pluginOfSource is the loaded reader plugin behind an fq source, if any.
func (a *app) pluginOfSource(sourceID string) *pluginApp {
	if !fq.IsExternalSource(sourceID) || a.plugins == nil {
		return nil
	}
	return a.plugins[strings.TrimPrefix(sourceID, fq.ExternalSourcePrefix)]
}

// pluginBookSource serves a reader plugin's books to fq.Service.
type pluginBookSource struct {
	inst plugin.Instance
	cr   plugin.ChapterReader

	mu    sync.Mutex
	last  plugin.ChapterContent     // the chapter just resolved on open, served once to the reader
	books map[string]fq.BookSummary // title, author and cover of the books opened, by book id
}

// remember keeps what a card says about a book: the reader opens straight
// into a chapter, so no detail page is there to name the book for the
// chapter header, the shelf record and the history.
func (s *pluginBookSource) remember(card plugin.CatalogCard) {
	id := strings.TrimSpace(card.ID)
	if id == "" {
		return
	}
	author := ""
	if len(card.Actors) > 0 {
		author = card.Actors[0]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.books == nil {
		s.books = map[string]fq.BookSummary{}
	}
	old := s.books[id]
	s.books[id] = fq.BookSummary{
		BookID: id, SourceID: pluginBookSourceID(s.inst.ID()),
		Title:    pluginFirstNonEmpty(card.Title, old.Title),
		Author:   pluginFirstNonEmpty(author, old.Author),
		CoverURL: pluginFirstNonEmpty(card.PosterURL, old.CoverURL),
	}
}

func (s *pluginBookSource) summary(bookID string) (fq.BookSummary, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.books[bookID]
	return b, ok
}

func (s *pluginBookSource) BookDetail(ctx context.Context, bookID string) (*fq.BookDetail, error) {
	d, err := s.inst.Detail(ctx, bookID)
	if err != nil {
		return nil, err
	}
	card := d.Card
	card.ID = bookID
	s.remember(card)
	b, _ := s.summary(bookID)
	b.Abstract = d.Description
	return &fq.BookDetail{BookSummary: b}, nil
}

func (s *pluginBookSource) Directory(ctx context.Context, bookID string) (*fq.Directory, error) {
	eps, err := s.inst.AllEpisodes(ctx, bookID)
	if err != nil {
		return nil, err
	}
	src := pluginBookSourceID(s.inst.ID())
	dir := &fq.Directory{BookID: bookID, SourceID: src}
	for i, ep := range eps {
		id := pluginFirstNonEmpty(ep.ID, ep.Token)
		if id == "" {
			continue
		}
		dir.AllItemIDs = append(dir.AllItemIDs, id)
		dir.Chapters = append(dir.Chapters, fq.ChapterMeta{
			ItemID: id, BookID: bookID, SourceID: src, Title: pluginEpisodeLabel(ep, i), Order: i + 1,
		})
	}
	return dir, nil
}

func (s *pluginBookSource) Chapter(ctx context.Context, bookID, itemID string) (*fq.ChapterContent, error) {
	s.mu.Lock()
	ch := s.last
	s.last = plugin.ChapterContent{}
	s.mu.Unlock()
	if ch.BookID != bookID || ch.ItemID != itemID {
		var err error
		if ch, err = s.cr.ReadChapter(ctx, bookID, itemID); err != nil {
			return nil, err
		}
	}
	book, _ := s.summary(bookID)
	var images map[int]fq.ChapterImage
	var inline map[int][]fq.ChapterImage
	for _, im := range ch.Images {
		if im.Index < 0 || im.Index >= len(ch.Paragraphs) || im.URL == "" {
			continue
		}
		pic := fq.ChapterImage{URL: im.URL, Ratio: im.Ratio}
		if im.Inline {
			if inline == nil {
				inline = map[int][]fq.ChapterImage{}
			}
			inline[im.Index] = append(inline[im.Index], pic)
			continue
		}
		if images == nil {
			images = map[int]fq.ChapterImage{}
		}
		images[im.Index] = pic
	}
	return &fq.ChapterContent{
		BookID: bookID, ItemID: ch.ItemID, SourceID: pluginBookSourceID(s.inst.ID()),
		Title: ch.Title, BookName: book.Title, Author: book.Author,
		Order: ch.Index + 1, PrevItemID: ch.PrevID, NextItemID: ch.NextID,
		Paragraphs: ch.Paragraphs, Images: images, InlineImages: inline, Locked: ch.Locked, LockReason: ch.Notice,
		SourceName: s.inst.Manifest().Label,
	}, nil
}

// pluginRegisterBookSource plugs the plugin's current instance into the
// reader's service, keeping the books it already knows while the instance
// stays the same.
func (a *app) pluginRegisterBookSource(f *fqApp, p *pluginApp, cr plugin.ChapterReader) *pluginBookSource {
	if p.bookSource == nil || p.bookSource.inst != p.inst {
		p.bookSource = &pluginBookSource{inst: p.inst, cr: cr}
	}
	f.svc.SetExternalSource(pluginBookSourceID(p.id), p.bookSource)
	return p.bookSource
}

// pluginBookSummary is what the reader plugin behind sourceID knows of a book
// it opened.
func (a *app) pluginBookSummary(sourceID, bookID string) (fq.BookSummary, bool) {
	p := a.pluginOfSource(sourceID)
	if p == nil || p.bookSource == nil {
		return fq.BookSummary{}, false
	}
	return p.bookSource.summary(bookID)
}

// pluginOpenReaderWork opens card as a book in MyFanqie's reader on the
// plugin's page, at the plugin's record of it (weread.qq.com's progress from
// any device) or, where that names the chapter read here last, the finer
// local position MyFanqie keeps. Chapters are picked inside the reader (目录).
func (a *app) pluginOpenReaderWork(p *pluginApp, card plugin.CatalogCard) {
	cr := pluginReaderOf(p)
	bookID := strings.TrimSpace(card.ID)
	if cr == nil || bookID == "" {
		return
	}
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "阅读器还没准备好，请稍后重试"
		return
	}
	src := pluginBookSourceID(p.id)
	bs := a.pluginRegisterBookSource(f, p, cr)
	bs.remember(card)

	if top := p.top(); top != nil && top.kind == pluginPagePlayer && a.pluginPlayingFor(p) {
		a.pluginCheckpointFor(p, true)
		a.pluginStopPlayerFor(p)
	}
	pg := &pluginPage{kind: pluginPageReader, title: pluginFirstNonEmpty(card.Title, bookID), readerOpening: true, readerCard: card}
	if top := p.top(); top != nil && top.kind == pluginPageReader {
		p.stack[len(p.stack)-1] = pg // another book from inside the reader
	} else {
		p.push(pg)
	}

	saved, hasSaved := f.shelfLookup(src, bookID)
	hasSaved = hasSaved && saved.LastItemID != ""
	go func() {
		if card.Title == "" || card.PosterURL == "" {
			// The reading record takes the book's title and cover from here:
			// a card without them (a record that never had one) is completed.
			ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
			_, _ = bs.BookDetail(ctx, bookID)
			cancel()
		}
		ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
		ch, err := cr.ReadChapter(ctx, bookID, "")
		cancel()
		if err == nil {
			bs.mu.Lock()
			bs.last = ch
			bs.mu.Unlock()
		}
		a.post(func() {
			if !a.pluginAlive(p) || p.top() != pg {
				return
			}
			switch {
			case hasSaved && (err != nil || !pluginRecordNewer(ch, saved)):
				pg.readerOpening = false
				a.fqOpenChapter(src, bookID, saved.LastItemID, saved.LastOrder)
			case err != nil:
				pg.readerErr = err.Error()
			default:
				pg.readerOpening = false
				// Its paragraph even at 0: -1 would restore this app's older place in the chapter.
				a.fqOpenChapterAt(src, bookID, ch.ItemID, ch.Index+1, max(0, ch.Paragraph), false, false)
			}
		})
	}()
}

// pluginSyncOpenBook moves the book open in the reader on to where it was
// read since on another device, as opening it would: the plugin's record
// is newer than the place saved here.
func (a *app) pluginSyncOpenBook(p *pluginApp) {
	f, cr := a.fq, pluginReaderOf(p)
	if f == nil || cr == nil || p.readSync.bookBusy {
		return
	}
	now := a.clockNow()
	if now.Sub(p.readSync.bookAt) < pluginReadingSyncEvery {
		return
	}
	src, bookID := f.reader.sourceID, f.reader.bookID
	if bookID == "" {
		return
	}
	p.readSync.bookBusy, p.readSync.bookAt = true, now
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
		ch, err := cr.ReadChapter(ctx, bookID, "")
		cancel()
		a.post(func() {
			p.readSync.bookBusy = false
			if err != nil || !a.pluginAlive(p) || !a.pluginHostsReader(p) || f.reader.bookID != bookID {
				return
			}
			saved, ok := f.shelfLookup(src, bookID)
			if !ok || ch.ProgressAt <= 0 || !pluginRecordNewer(ch, saved) {
				return
			}
			a.fqOpenChapterAt(src, bookID, ch.ItemID, ch.Index+1, max(0, ch.Paragraph), false, false)
			a.toast = tl("已跳到其他设备读到的位置：") + ch.Title
		})
	}()
}

// pluginReopenFailedBook opens again the book whose opening failed, once
// signing in from its 登录 button has finished: the failure was most likely
// the missing sign-in, and the page would otherwise keep showing it.
func (a *app) pluginReopenFailedBook(p *pluginApp) {
	if top := p.top(); top != nil && top.kind == pluginPageReader && top.readerErr != "" {
		a.pluginOpenReaderWork(p, top.readerCard)
	}
}

// pluginProgressSlack: this app's own upload reaches the plugin a few
// seconds after the local save, and must not count as newer reading.
const pluginProgressSlack = time.Minute

// pluginRecordNewer: the plugin's record of a book (its reading on any
// device) is newer than the one kept here, so the book opens there. A
// record without a time wins only where it names another chapter.
func pluginRecordNewer(ch plugin.ChapterContent, saved fq.ShelfItem) bool {
	if ch.ProgressAt > 0 {
		return time.UnixMilli(ch.ProgressAt).After(fq.LocalReadTime(saved).Add(pluginProgressSlack))
	}
	return (ch.Index > 0 || ch.Paragraph > 0) && saved.LastItemID != ch.ItemID
}

// pluginHostsReader: MyFanqie's reader shows this plugin's book.
func (a *app) pluginHostsReader(p *pluginApp) bool {
	f := a.fq
	if p == nil || f == nil {
		return false
	}
	top := f.top()
	return top != nil && top.kind == fqPageReader && f.reader.sourceID == pluginBookSourceID(p.id)
}

// fqHosted: the active mode is a reader plugin showing MyFanqie's reader,
// which then owns the keyboard, edge and focus rules MyFanqie's mode has.
func (a *app) fqHosted() bool {
	if !a.mode.isPlugin() {
		return false
	}
	p := a.activePlugin()
	if p == nil {
		return false
	}
	top := p.top()
	return top != nil && top.kind == pluginPageReader && !top.readerOpening && a.pluginHostsReader(p)
}

// pluginReaderView draws the plugin's reader page: MyFanqie's reader, the
// wait for the resume position, or its failure.
func (a *app) pluginReaderView(c *ui.Context, p *pluginApp, pg *pluginPage) {
	if pg.readerOpening {
		ui.Column(c.Key("pl-" + p.id + "-tr-open")).Fill().Center().Gap(12).Padding(24).Children(func() {
			if pg.readerErr == "" {
				ui.Text(c, tl("正在打开…")).FontSize(13.5).TextColor(pal.muted)
				return
			}
			rawText(c, pg.readerErr).FontSize(13).TextColor(pal.text).MaxLines(3)
			ui.Row(c).Gap(10).Children(func() {
				if ui.Button(c.Key("pl-"+p.id+"-tr-back"), tl("返回")).Clicked() {
					a.pluginPopFor(p)
				}
				if p.authInfo.SignedIn == false && (pluginQRCapable(p) || p.hasCap(plugin.CapCookieAuth)) {
					if ui.Button(c.Key("pl-"+p.id+"-tr-login"), tl("登录")).Clicked() {
						a.pluginOpenAuth(p)
					}
				}
			})
		})
		return
	}
	if book := pg.readerBook; book != "" && !a.pluginHostsReader(p) {
		// Back from another mode: reopen the book where it was left.
		pg.readerBook = ""
		src := pluginBookSourceID(p.id)
		f, cr := a.fq, pluginReaderOf(p)
		if saved, ok := f.shelfLookup(src, book); ok && saved.LastItemID != "" && cr != nil && f.svc != nil {
			a.pluginRegisterBookSource(f, p, cr)
			a.fqOpenChapter(src, book, saved.LastItemID, saved.LastOrder)
			a.pluginSyncOpenBook(p) // and on to where the phone read meanwhile
		}
	}
	if !a.pluginHostsReader(p) {
		// The reader was closed from inside (its back button): leave with it.
		a.post(func() {
			if p.top() == pg {
				a.pluginPopFor(p)
			}
		})
		return
	}
	a.fqReaderView(c)
}

// pluginCloseReader leaves MyFanqie's reader when the plugin's reader page
// goes; fqPop saves the position.
func (a *app) pluginCloseReader(p *pluginApp) {
	if a.pluginHostsReader(p) {
		a.fqPop()
	}
}

// pluginUploadReadProgress sends the reader's position in a plugin's book to
// the plugin (weread.qq.com's reading progress), on chapter switch and exit.
func (a *app) pluginUploadReadProgress(sourceID, bookID, itemID string, paragraph int) {
	id := strings.TrimPrefix(sourceID, fq.ExternalSourcePrefix)
	var p *pluginApp
	if a.plugins != nil {
		p = a.plugins[id]
	}
	cr := pluginReaderOf(p)
	if cr == nil || bookID == "" || itemID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := cr.SaveChapterProgress(ctx, plugin.ChapterProgress{BookID: bookID, ItemID: itemID, Paragraph: max(0, paragraph)})
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("%s: reading progress upload: %v", id, err)
		}
	}()
}

// pluginOpenAuth surfaces the mode's sign-in surface: the top-right account
// button, the login guidance on a failed chapter or a signed-out home.
func (a *app) pluginOpenAuth(p *pluginApp) {
	if p == nil {
		return
	}
	if p.hasCap(plugin.CapWebLogin) {
		a.pluginShowLogin(p)
		return
	}
	if pluginQRCapable(p) {
		p.authOpen = true
		if !p.authInfo.SignedIn {
			a.pluginStartQR(p)
		}
		a.pluginRefreshAuthFor(p)
		return
	}
	if p.hasCap(plugin.CapCookieAuth) {
		p.authOpen = true
		p.authErr = ""
		a.pluginRefreshAuthFor(p)
		return
	}
	a.toast = "请在浏览器登录 " + p.displayLabel() + " 后重试"
}
