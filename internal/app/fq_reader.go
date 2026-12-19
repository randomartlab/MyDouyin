// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

const (
	fqStatusBarHeight      = 30
	fqProgressDebounce     = 1500 * time.Millisecond
	fqBookmarkExcerptRunes = 60
	fqCachedSearchMaxHits  = 100
	fqFontStep             = 1
	fqLineHeightStepPct    = 5
	fqPageWidthStep        = 40
	fqMinPageStepPx        = 120
	fqParaBubbleGutter     = float32(64)
)

var (
	fqIconTOC = strokeIcon(`<path d="M4 6h16"/><path d="M4 12h12"/><path d="M4 18h16"/>`)
	fqIconBM  = strokeIcon(`<path d="m19 21-7-4-7 4V5a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2z"/>`)
	fqIconBMF = strokeIcon(`<path d="m19 21-7-4-7 4V5a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2z" fill="currentColor"/>`)
	fqIconAa  = strokeIcon(`<path d="M3 18 7.5 6 12 18"/><path d="M4.8 14h5.4"/><path d="M15 12.5c.6-1 1.7-1.5 3-1.5 1.9 0 3 1 3 2.8V18"/><path d="M21 15.2c-.8-.4-1.8-.6-2.8-.6-1.8 0-3 .7-3 1.8s1.1 1.7 2.5 1.7c1.6 0 2.7-.8 3.3-2"/>`)
	fqIconLoc = strokeIcon(`<circle cx="12" cy="12" r="7"/><circle cx="12" cy="12" r="2"/><path d="M12 2v3"/><path d="M12 19v3"/><path d="M2 12h3"/><path d="M19 12h3"/>`)
	fqIconMin = strokeIcon(`<path d="M5 12h14"/>`)

	fqRegisteredFontsMu sync.Mutex
	fqRegisteredFonts   = map[string]bool{}

	fqPercentLabels = func() [101]string {
		var out [101]string
		for i := range out {
			out[i] = fmt.Sprintf("%d%%", i)
		}
		return out
	}()
)

// fqReaderThemeMeta defines the 5 paper theme swatches shown inside the reader's
// typography popover. Values match normalizeFQPaperTheme in fq_state.go.
var fqReaderThemeSwatches = []struct {
	value  string
	label  string
	swatch ui.Color
	ink    ui.Color
}{
	{"follow", "跟随", ui.Hex("#E8ECF4"), ui.Hex("#1E2430")},
	{"paper", "素纸", ui.Hex("#FAF8F4"), ui.Hex("#24211E")},
	{"sepia", "羊皮", ui.Hex("#F3E9D2"), ui.Hex("#3B2E1E")},
	{"green", "护眼", ui.Hex("#E3EDCD"), ui.Hex("#203020")},
	{"night", "夜间", ui.Hex("#15171A"), ui.Hex("#C8CDD3")},
}

// fqReaderPalette holds reader-local colors so paper themes never mutate the
// global lightPal / darkPal / pal palettes.
type fqReaderPalette struct {
	dark     bool
	bg       ui.Color
	chrome   ui.Color
	popover  ui.Color
	text     ui.Color
	strong   ui.Color
	muted    ui.Color
	faint    ui.Color
	hairline ui.Color
	hover    ui.Color
	press    ui.Color
	accent   ui.Color
	matchBg  ui.Color
	activeBg ui.Color
	activeFg ui.Color
	shadow   ui.Color
	scrim    ui.Color
}

func fqReaderPaletteFor(theme string, base palette) fqReaderPalette {
	accent := base.accent
	if accent == (ui.Color{}) {
		accent = fanqieAccent
	}
	switch normalizeFQPaperTheme(theme) {
	case "paper":
		return fqReaderPalette{
			dark:     false,
			bg:       ui.Hex("#FAF8F4"),
			chrome:   ui.Hex("#F2EFE9"),
			popover:  ui.Hex("#FCFBF8"),
			text:     ui.Hex("#24211E"),
			strong:   ui.Hex("#161412"),
			muted:    ui.Hex("#6E6860"),
			faint:    ui.Hex("#968F86"),
			hairline: ui.RGBA(36, 33, 30, 0.09),
			hover:    ui.RGBA(36, 33, 30, 0.055),
			press:    ui.RGBA(36, 33, 30, 0.11),
			accent:   accent,
			matchBg:  ui.RGBA(245, 190, 50, 0.36),
			activeBg: accent,
			activeFg: white,
			shadow:   ui.RGBA(28, 24, 18, 0.16),
			scrim:    ui.RGBA(20, 18, 15, 0.24),
		}
	case "sepia":
		return fqReaderPalette{
			dark:     false,
			bg:       ui.Hex("#F3E9D2"),
			chrome:   ui.Hex("#EAE0C6"),
			popover:  ui.Hex("#F7EFE0"),
			text:     ui.Hex("#3B2E1E"),
			strong:   ui.Hex("#271D11"),
			muted:    ui.Hex("#78654E"),
			faint:    ui.Hex("#9B8870"),
			hairline: ui.RGBA(59, 46, 30, 0.11),
			hover:    ui.RGBA(59, 46, 30, 0.06),
			press:    ui.RGBA(59, 46, 30, 0.12),
			accent:   accent,
			matchBg:  ui.RGBA(230, 168, 35, 0.38),
			activeBg: accent,
			activeFg: white,
			shadow:   ui.RGBA(42, 30, 16, 0.18),
			scrim:    ui.RGBA(30, 22, 12, 0.26),
		}
	case "green":
		return fqReaderPalette{
			dark:     false,
			bg:       ui.Hex("#E3EDCD"),
			chrome:   ui.Hex("#D7E4BE"),
			popover:  ui.Hex("#EBF2DB"),
			text:     ui.Hex("#203020"),
			strong:   ui.Hex("#132013"),
			muted:    ui.Hex("#556855"),
			faint:    ui.Hex("#768B76"),
			hairline: ui.RGBA(32, 48, 32, 0.11),
			hover:    ui.RGBA(32, 48, 32, 0.06),
			press:    ui.RGBA(32, 48, 32, 0.12),
			accent:   accent,
			matchBg:  ui.RGBA(238, 194, 48, 0.40),
			activeBg: accent,
			activeFg: white,
			shadow:   ui.RGBA(18, 32, 18, 0.16),
			scrim:    ui.RGBA(15, 25, 15, 0.24),
		}
	case "night":
		return fqReaderPalette{
			dark:     true,
			bg:       ui.Hex("#15171A"),
			chrome:   ui.Hex("#1D2024"),
			popover:  ui.Hex("#23272D"),
			text:     ui.Hex("#C8CDD3"),
			strong:   ui.Hex("#E6E9EE"),
			muted:    ui.Hex("#7A828C"),
			faint:    ui.Hex("#565E68"),
			hairline: ui.RGBA(255, 255, 255, 0.08),
			hover:    ui.RGBA(255, 255, 255, 0.065),
			press:    ui.RGBA(255, 255, 255, 0.12),
			accent:   accent,
			matchBg:  ui.RGBA(245, 190, 60, 0.28),
			activeBg: accent,
			activeFg: white,
			shadow:   ui.RGBA(0, 0, 0, 0.48),
			scrim:    ui.RGBA(0, 0, 0, 0.48),
		}
	default: // "follow"
		scrim := ui.RGBA(15, 20, 30, 0.24)
		matchBg := ui.RGBA(245, 190, 50, 0.34)
		shadow := ui.RGBA(15, 20, 30, 0.16)
		if base.dark {
			scrim = ui.RGBA(0, 0, 0, 0.46)
			matchBg = ui.RGBA(245, 190, 60, 0.28)
			shadow = ui.RGBA(0, 0, 0, 0.45)
		}
		chrome := base.raised
		if chrome == (ui.Color{}) {
			chrome = base.bg
		}
		popover := base.popover
		if popover == (ui.Color{}) {
			popover = chrome
		}
		return fqReaderPalette{
			dark:     base.dark,
			bg:       base.bg,
			chrome:   chrome,
			popover:  popover,
			text:     base.text,
			strong:   base.strong,
			muted:    base.muted,
			faint:    base.faint,
			hairline: base.hairline,
			hover:    base.hover,
			press:    base.press,
			accent:   accent,
			matchBg:  matchBg,
			activeBg: accent,
			activeFg: white,
			shadow:   shadow,
			scrim:    scrim,
		}
	}
}

// rawRichText builds a ui.RichText directly without tl(), preserving external
// novel prose verbatim in English UI. Allowlisted in i18n_audit_test.go.
func rawRichText(c *ui.Context, spans ...ui.Span) ui.Element {
	return ui.RichText(c, spans...)
}

type fqByteSpan struct {
	start int
	end   int
}

type fqSearchMatch struct {
	paraIdx int
	start   int
	end     int
}

type fqMatchRange struct {
	lo int
	hi int // exclusive into matches
}

type fqPagedGesture struct {
	active bool
	startX float32
	startY float32
}

// fqShieldPointer leaves pointer presses to interactive child widgets inside a
// paged body while letting wheel events bubble to the enclosing handler.
func fqShieldPointer(ui.InputEvent) bool { return false }

// fqReaderState holds active chapter-reader state inside fqApp.
type fqReaderState struct {
	sourceID string
	bookID   string
	itemID   string
	order    int
	chapter  *fq.ChapterContent
	loading  bool
	err      string
	gen      int

	// Prepared chapter cache (computed once per loaded chapter)
	preparedItemID   string
	preparedParaLen  int
	trimmedParas     []string
	indentedParas    []string
	inlineAt         map[int][]int // byte offsets in trimmedParas[i] of the spaces standing for ch.InlineImages[i]
	scrollKey        string
	chapterWordCount int
	chapterWordLabel string

	// Cached chrome labels (avoid per-frame fmt.Sprintf allocations during scroll)
	cachedOrder      int
	cachedTotalChaps int
	cachedOrderLabel string
	cachedPageCur    int
	cachedPageTotal  int
	cachedPageLabel  string

	// Scroll & paged layout state
	scroll         ui.ScrollState
	prevScrollY    float32
	paraY          []float32
	paraMeasured   bool
	paraYMonotonic bool
	layoutDone     bool
	viewportH      float32
	pageIdx        int
	turnID         int
	turnDir        int
	totalPages     int
	pageStep       float32
	pageSnap       bool
	lastPageMode   string
	lastWinW       float32
	lastWinH       float32

	stageBox         ui.Handle
	bookLayout       *fqBookLayout
	dualAnchorPara   int
	lastDualWheelAt  time.Time
	lastObservedPage int
	pagedGesture     fqPagedGesture
	chromeHidden     bool
	lastChromeHidden bool

	// Typography local option (default false => indent CJK paragraphs with 2em)
	noIndent bool

	// Progress restore & debounced checkpointing
	pendingPara         int
	pendingRestoreRatio float64
	pendingJumpCenter   bool
	pendingMeasureTries int
	lastObservedY       float32
	lastMoveAt          time.Time
	dirtyProgress       bool
	lastSavedPara       int
	lastSavedRatio      float64

	// Slide-over TOC drawer (mirrors detailFor or auto-loads via svc.Directory)
	tocOpen      bool
	toc          *fqDetailState
	maxReadOrder int

	// Typography popover
	typoOpen bool

	// In-chapter & cached-book search bar
	searchOpen         bool
	searchBookMode     bool
	searchQuery        string
	searchBox          ui.Handle
	searchFocusPending bool
	matchQuery         string
	matchItemID        string
	matches            []fqSearchMatch
	paraMatchRange     []fqMatchRange
	matchIdx           int
	bookHitsQuery      string
	bookHitsBookKey    string
	bookHits           []fq.CachedSearchHit
	bookHitsErr        string
	bookHitsScroll     ui.ScrollState

	// Bookmarks drawer & quick-toggle index
	bookmarksOpen   bool
	bookmarks       []fq.Bookmark
	bookmarkedParas map[int]string // paragraphIndex -> bookmark ID for current itemID
	bmNote          string
	bmNoteBox       ui.Handle
	bmScroll        ui.ScrollState

	// Dynamic unmapped WOFF->TTF font fallback
	fontFamily    string
	fontLoadingID string
	fontLoaded    bool
	fontErr       string

	// Prefetch de-duplication ("sourceID:itemID" -> true)
	prefetched map[string]bool

	// Session-only auto-reading state (#388)
	autoRead fqAutoReadState

	// Fanqie App synced comments & paragraph bubbles (#430)
	comments fqReaderCommentsState
}

// fqOpenChapter opens itemID of (sourceID, bookID) in the chapter reader.
func (a *app) fqOpenChapter(sourceID, bookID, itemID string, order int) {
	a.fqOpenChapterAt(sourceID, bookID, itemID, order, -1, false, false)
}

func (a *app) fqOpenChapterAt(sourceID, bookID, itemID string, order, targetPara int, centerTarget, refresh bool) {
	f := a.ensureFQ()
	if f == nil || strings.TrimSpace(itemID) == "" {
		return
	}
	srcID := fqNormSource(sourceID)
	bookID = strings.TrimSpace(bookID)
	itemID = strings.TrimSpace(itemID)

	rd := &f.reader
	enteringReader := f.top() == nil || f.top().kind != fqPageReader
	sameBook := !enteringReader && rd.sourceID == srcID && rd.bookID == bookID && bookID != ""
	sameChapter := sameBook && rd.itemID == itemID

	// Flush progress of the outgoing chapter before replacing reader state,
	// unless we are replacing it with an explicit cloud-progress jump.
	if f.progressSync.suppressOutgoingCheckpoint {
		f.progressSync.suppressOutgoingCheckpoint = false
	} else if !enteringReader && rd.chapter != nil && rd.itemID != "" && !sameChapter {
		a.fqReaderCheckpoint()
	}
	if !sameBook {
		if rItem, rOrd, ok := a.fqProgressOnOpenBook(f, srcID, bookID, itemID, order); ok {
			itemID = rItem
			order = rOrd
		}
	} else if !sameChapter {
		f.progressSync.banner = fqCloudProgressBanner{}
		f.progressSync.openBaselineValid = false
		f.progressSync.openReopenedUnchanged = false
		f.progressSync.pendingAutoJump = false
		f.progressSync.idleDirty = false
	}
	if !sameChapter {
		a.fqTTSOnChapterChanging(srcID, bookID, itemID)
		if !sameBook {
			a.fqAutoReadStop()
		} else if rd.autoRead.active && !rd.autoRead.waitingChapter {
			rd.autoRead.scrollFrac = 0
			rd.autoRead.lastScrollY = 0
			rd.autoRead.pageElapsed = 0
			rd.autoRead.pageDuration = 0
			rd.autoRead.chapterEndHold = 0
			rd.autoRead.lastTickAt = time.Time{}
			rd.autoRead.pageTrackItem = itemID
			rd.autoRead.pageTrackIdx = 0
		}
	}
	rd.comments.onChapterChanging(sameBook, sameChapter)

	var refreshPara int
	var refreshRatio float64
	if refresh && sameChapter && rd.chapter != nil {
		refreshPara = rd.currentParagraphIndex()
		refreshRatio = rd.currentScrollRatio()
	}

	if top := f.top(); top == nil || top.kind != fqPageReader {
		f.push(&fqPage{kind: fqPageReader, title: "阅读"})
	}

	rd.gen++
	gen := rd.gen
	rd.sourceID = srcID
	rd.bookID = bookID
	rd.itemID = itemID
	rd.order = order
	rd.chapter = nil
	rd.err = ""
	rd.preparedItemID = ""
	rd.preparedParaLen = 0
	rd.trimmedParas = rd.trimmedParas[:0]
	rd.indentedParas = rd.indentedParas[:0]
	rd.scrollKey = ""
	rd.chapterWordCount = 0
	rd.chapterWordLabel = ""

	rd.scroll = ui.ScrollState{}
	rd.prevScrollY = 0
	rd.paraY = rd.paraY[:0]
	rd.paraMeasured = false
	rd.paraYMonotonic = false
	rd.layoutDone = false
	rd.pageIdx = 0
	rd.turnID, rd.turnDir = 0, 0
	rd.totalPages = 1
	rd.pageSnap = false
	rd.bookLayout = nil
	rd.dualAnchorPara = -1
	rd.lastDualWheelAt = time.Time{}
	rd.pagedGesture = fqPagedGesture{}
	if enteringReader || !sameBook {
		rd.chromeHidden = false
	}
	rd.dirtyProgress = false
	rd.lastObservedY = 0
	rd.lastObservedPage = 0
	rd.lastMoveAt = time.Time{}

	rd.fontFamily = ""
	rd.fontLoadingID = ""
	rd.fontLoaded = false
	rd.fontErr = ""

	rd.matches = nil
	rd.paraMatchRange = nil
	rd.matchQuery = ""
	rd.matchItemID = ""
	rd.matchIdx = 0

	if !sameBook {
		rd.toc = newFQDetailState(fq.BookSummary{SourceID: srcID, BookID: bookID})
		if d := f.detailFor(srcID, bookID); d != nil && (len(d.volumes) > 0 || len(d.chapters) > 0) {
			rd.toc.applyVolumes(d.volumes, d.chapters)
		}
		rd.maxReadOrder = 0
		rd.bookmarks = nil
		rd.bookmarkedParas = nil
		rd.bmNote = ""
		rd.bookHits = nil
		rd.bookHitsQuery = ""
		rd.bookHitsBookKey = ""
		rd.bookHitsErr = ""
		rd.prefetched = map[string]bool{}
	} else {
		if rd.toc == nil {
			rd.toc = newFQDetailState(fq.BookSummary{SourceID: srcID, BookID: bookID})
		}
		if len(rd.toc.chapters) == 0 {
			if d := f.detailFor(srcID, bookID); d != nil && (len(d.volumes) > 0 || len(d.chapters) > 0) {
				rd.toc.applyVolumes(d.volumes, d.chapters)
			}
		}
	}
	if order > rd.maxReadOrder {
		rd.maxReadOrder = order
	}

	// Capture restore target BEFORE loading/recording progress so reopening the
	// same chapter never resets its saved ParagraphIndex / ScrollOffset to 0.
	rd.pendingPara = -1
	rd.pendingRestoreRatio = -1
	rd.pendingJumpCenter = centerTarget
	rd.pendingMeasureTries = 0
	switch {
	case targetPara >= 0:
		rd.pendingPara = targetPara
	case refresh && sameChapter && (refreshPara > 0 || refreshRatio > 0):
		rd.pendingPara = refreshPara
		rd.pendingRestoreRatio = fqClampRatio(refreshRatio)
	case bookID != "":
		if saved, ok := f.shelfLookup(srcID, bookID); ok {
			if saved.LastOrder > rd.maxReadOrder {
				rd.maxReadOrder = saved.LastOrder
			}
			if saved.LastItemID == itemID && (saved.ParagraphIndex > 0 || saved.ScrollOffset > 0) {
				rd.pendingPara = max(0, saved.ParagraphIndex)
				if saved.ScrollOffset > 0 {
					rd.pendingRestoreRatio = fqClampRatio(saved.ScrollOffset)
				}
			}
		}
	}

	if f.svc == nil {
		rd.loading = false
		rd.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	rd.reloadBookmarks(f.svc)
	rd.loading = true
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		activeItemID := itemID
		activeOrder := order
		ch, err := svc.Chapter(ctx, srcID, bookID, activeItemID, refresh)
		var recoveredDir *fq.Directory
		recoveredFromStale := false
		bookStillExists := false
		if err != nil && fq.IsBookUnavailable(err) && bookID != "" {
			if fallback, fallbackOrd, dir, ok := fqResolveFallbackChapter(ctx, svc, srcID, bookID, activeItemID, activeOrder); ok {
				if rch, rerr := svc.Chapter(ctx, srcID, bookID, fallback.ItemID, refresh); rerr == nil {
					ch = rch
					err = nil
					recoveredDir = dir
					recoveredFromStale = true
					activeItemID = fallback.ItemID
					activeOrder = fallbackOrd
				} else {
					err = rerr
					bookStillExists = dir != nil && len(dir.Chapters) > 0
				}
			} else if dir != nil && len(dir.Chapters) > 0 {
				bookStillExists = true
			}
		}
		a.post(func() {
			if a.fq != f || f.reader.gen != gen {
				return
			}
			rd := &f.reader
			rd.loading = false
			if err != nil {
				rd.err = fqFormatChapterError(err, bookStillExists)
				a.fqTTSOnChapterLoadError()
				return
			}
			if recoveredFromStale {
				rd.itemID = activeItemID
				rd.order = activeOrder
				if targetPara < 0 {
					rd.pendingPara = -1
					rd.pendingRestoreRatio = -1
				}
				if f.fqTTSArmedFor(srcID, rd.bookID, itemID) {
					f.tts.autoStartItem = activeItemID
				}
				if recoveredDir != nil {
					if rd.toc != nil {
						rd.toc.dir = recoveredDir
						rd.toc.applyVolumes(recoveredDir.Volumes, recoveredDir.Chapters)
					}
					if d := f.detailFor(srcID, rd.bookID); d != nil {
						d.dir = recoveredDir
						d.applyVolumes(recoveredDir.Volumes, recoveredDir.Chapters)
					}
				}
				if saved, ok := f.shelfLookup(srcID, rd.bookID); ok && saved.CloudProgress != nil && saved.CloudProgress.ItemID == itemID {
					if f.progressSync.dismissed == nil {
						f.progressSync.dismissed = make(map[string]string)
					}
					f.progressSync.dismissed[rd.bookID] = fqCloudProgressSignature(*saved.CloudProgress)
				}
				if f.progressSync.banner.visible && f.progressSync.banner.bookID == rd.bookID && f.progressSync.banner.cloud.ItemID == itemID {
					f.progressSync.banner = fqCloudProgressBanner{}
				}
				a.toast = "原章节已更新，已定位至对应章节"
			}
			rd.chapter = ch
			rd.scroll = ui.ScrollState{}
			rd.prevScrollY = 0
			rd.layoutDone = false
			if rd.bookID == "" && ch.BookID != "" {
				rd.bookID = ch.BookID
				if rd.toc != nil && rd.toc.bookID == "" {
					rd.toc.bookID = ch.BookID
				}
				rd.reloadBookmarks(svc)
			}
			rd.prepareChapter(ch)
			effOrder := activeOrder
			if effOrder <= 0 {
				effOrder = fqChapterOrder(ch.Order, ch.RealOrder, 0)
			}
			if effOrder <= 0 {
				effOrder = fqLookupChapterOrder(f, rd, activeItemID)
			}
			rd.order = effOrder
			if effOrder > rd.maxReadOrder {
				rd.maxReadOrder = effOrder
			}

			initPara := 0
			initRatio := 0.0
			if rd.pendingPara >= 0 {
				initPara = min(rd.pendingPara, max(0, len(ch.Paragraphs)-1))
			}
			if rd.pendingRestoreRatio > 0 {
				initRatio = fqClampRatio(rd.pendingRestoreRatio)
			}
			if a.fqRecordHistoryEnabled() && rd.bookID != "" {
				if !(f.progressSync.banner.visible && f.progressSync.banner.bookID == rd.bookID) {
					a.fqRecordReadProgressOnOpen(srcID, rd.bookID, activeItemID, ch.Title, effOrder, initPara, initRatio, !sameBook)
					if recoveredFromStale {
						f.reloadLocal()
					}
				}
			}
			rd.lastSavedPara = initPara
			rd.lastSavedRatio = initRatio
			rd.dirtyProgress = false
			if sameBook && !sameChapter {
				a.fqProgressUploadCurrent(f, rd)
			}

			if f.svc != nil {
				f.cacheStats = f.svc.CacheStats()
			}
			if ch.FontUnmapped && ch.RawFontURL != "" {
				a.fqReaderLoadFont(f, gen, ch.FontID, ch.RawFontURL)
			}
			if rd.searchOpen && !rd.searchBookMode && strings.TrimSpace(rd.searchQuery) != "" {
				rd.ensureChapterMatches()
				if rd.pendingPara >= 0 {
					for i, m := range rd.matches {
						if m.paraIdx == rd.pendingPara {
							rd.matchIdx = i
							break
						}
					}
				}
			}
			if (rd.tocOpen || f.progressSync.pendingAutoJump) && (rd.toc == nil || len(rd.toc.chapters) == 0) {
				a.fqReaderEnsureTOC(false)
			}
			a.fqReaderPrefetchNext(f, ch)
			a.fqTTSOnChapterLoaded(f, rd)
			a.fqReaderOnChapterLoadedComments(f, rd)
		})
	}()
}

func fqContainsChapterItem(chapters []fq.ChapterMeta, itemID string) bool {
	if itemID == "" {
		return false
	}
	for _, ch := range chapters {
		if ch.ItemID == itemID {
			return true
		}
	}
	return false
}

func fqResolveChapterByOrder(chapters []fq.ChapterMeta, order int) (fq.ChapterMeta, int, bool) {
	if len(chapters) == 0 {
		return fq.ChapterMeta{}, 0, false
	}
	if order > 0 {
		for i, ch := range chapters {
			ord := fqChapterOrder(ch.Order, ch.RealOrder, i+1)
			if ord == order {
				return ch, ord, true
			}
		}
		idx := min(max(order-1, 0), len(chapters)-1)
		ch := chapters[idx]
		return ch, fqChapterOrder(ch.Order, ch.RealOrder, idx+1), true
	}
	ch := chapters[0]
	return ch, fqChapterOrder(ch.Order, ch.RealOrder, 1), true
}

func fqResolveFallbackChapter(ctx context.Context, svc *fq.Service, sourceID, bookID, staleItemID string, order int) (fq.ChapterMeta, int, *fq.Directory, bool) {
	if svc == nil || bookID == "" {
		return fq.ChapterMeta{}, 0, nil, false
	}
	dir, err := svc.Directory(ctx, sourceID, bookID, true)
	if err != nil || dir == nil || len(dir.Chapters) == 0 {
		return fq.ChapterMeta{}, 0, nil, false
	}
	if fqContainsChapterItem(dir.Chapters, staleItemID) {
		return fq.ChapterMeta{}, 0, dir, false
	}
	ch, ord, ok := fqResolveChapterByOrder(dir.Chapters, order)
	if !ok || ch.ItemID == "" || ch.ItemID == staleItemID {
		return fq.ChapterMeta{}, 0, dir, false
	}
	return ch, ord, dir, true
}

func fqFormatChapterError(err error, bookExists bool) string {
	if err == nil {
		return ""
	}
	if fq.IsBookUnavailable(err) {
		if bookExists {
			return tl("该章节在当前渠道暂不可用，请刷新目录或切换书源")
		}
		return tl("该书在当前渠道已下架或停止合作")
	}
	return err.Error()
}

func (f *fqApp) fqTTSArmedFor(sourceID, bookID, itemID string) bool {
	return f != nil && f.tts.autoStartItem != "" &&
		f.tts.autoStartSource == sourceID &&
		f.tts.autoStartBook == bookID &&
		f.tts.autoStartItem == itemID
}

func (rd *fqReaderState) prepareChapter(ch *fq.ChapterContent) {
	if ch == nil {
		rd.preparedItemID = ""
		rd.preparedParaLen = 0
		rd.trimmedParas = rd.trimmedParas[:0]
		rd.indentedParas = rd.indentedParas[:0]
		rd.scrollKey = ""
		rd.chapterWordCount = 0
		rd.chapterWordLabel = ""
		return
	}
	n := len(ch.Paragraphs)
	if cap(rd.trimmedParas) < n {
		rd.trimmedParas = make([]string, n)
	} else {
		rd.trimmedParas = rd.trimmedParas[:n]
	}
	if cap(rd.indentedParas) < n {
		rd.indentedParas = make([]string, n)
	} else {
		rd.indentedParas = rd.indentedParas[:n]
	}
	words := 0
	clear(rd.inlineAt)
	for i, raw := range ch.Paragraphs {
		t := strings.TrimSpace(raw)
		if strings.Contains(t, fqInlineMark) {
			// A picture in the text takes an ideographic space, one character
			// wide and the same three bytes, which fqReaderInlinePictures covers.
			if rd.inlineAt == nil {
				rd.inlineAt = map[int][]int{}
			}
			for off := 0; ; {
				at := strings.Index(t[off:], fqInlineMark)
				if at < 0 {
					break
				}
				rd.inlineAt[i] = append(rd.inlineAt[i], off+at)
				off += at + len(fqInlineMark)
			}
			t = strings.ReplaceAll(t, fqInlineMark, "\u3000")
		}
		rd.trimmedParas[i] = t
		if t != "" && fqNeedsIndent(t) {
			rd.indentedParas[i] = "\u3000\u3000" + t
		} else {
			rd.indentedParas[i] = t
		}
		for _, r := range t {
			if !unicode.IsSpace(r) {
				words++
			}
		}
	}
	if cap(rd.paraY) < n {
		rd.paraY = make([]float32, n)
	} else {
		rd.paraY = rd.paraY[:n]
	}
	for i := range rd.paraY {
		rd.paraY[i] = -1
	}
	rd.paraMeasured = false
	rd.paraYMonotonic = false
	rd.scrollKey = "fq-reader-scroll:" + ch.ItemID
	rd.chapterWordCount = words
	if words > 0 {
		rd.chapterWordLabel = fmt.Sprintf("%d 字", words)
	} else {
		rd.chapterWordLabel = ""
	}
	rd.preparedItemID = ch.ItemID
	rd.preparedParaLen = n
}

func (rd *fqReaderState) chapterOrderLabel(order, total int) string {
	if order <= 0 {
		return ""
	}
	if rd.cachedOrder == order && rd.cachedTotalChaps == total && rd.cachedOrderLabel != "" {
		return rd.cachedOrderLabel
	}
	rd.cachedOrder = order
	rd.cachedTotalChaps = total
	if total > 0 {
		rd.cachedOrderLabel = fmt.Sprintf("第 %d / %d 章", order, total)
	} else {
		rd.cachedOrderLabel = fmt.Sprintf("第 %d 章", order)
	}
	return rd.cachedOrderLabel
}

func (rd *fqReaderState) pageProgressLabel(cur, total int) string {
	if rd.cachedPageCur == cur && rd.cachedPageTotal == total && rd.cachedPageLabel != "" {
		return rd.cachedPageLabel
	}
	rd.cachedPageCur = cur
	rd.cachedPageTotal = total
	rd.cachedPageLabel = fmt.Sprintf("第 %d / %d 页", cur, total)
	return rd.cachedPageLabel
}

func (a *app) fqReaderEnsureTOC(refresh bool) {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	rd := &f.reader
	if rd.bookID == "" {
		return
	}
	if rd.toc == nil || rd.toc.sourceID != rd.sourceID || rd.toc.bookID != rd.bookID {
		rd.toc = newFQDetailState(fq.BookSummary{SourceID: rd.sourceID, BookID: rd.bookID})
	}
	toc := rd.toc
	if !refresh && len(toc.chapters) == 0 {
		if d := f.detailFor(rd.sourceID, rd.bookID); d != nil && (len(d.volumes) > 0 || len(d.chapters) > 0) {
			toc.applyVolumes(d.volumes, d.chapters)
			return
		}
	}
	if toc.dirLoading && !refresh {
		return
	}
	toc.gen++
	gen := toc.gen
	toc.dirLoading = true
	toc.dirErr = ""
	srcID, bookID := toc.sourceID, toc.bookID
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		dir, err := svc.Directory(ctx, srcID, bookID, refresh)
		a.post(func() {
			if a.fq != f || f.reader.toc != toc || toc.gen != gen {
				return
			}
			toc.dirLoading = false
			if err != nil {
				toc.dirErr = err.Error()
				return
			}
			toc.dir = dir
			toc.applyVolumes(dir.Volumes, dir.Chapters)
			if f.reader.order <= 0 {
				if ord := fqLookupChapterOrder(f, &f.reader, f.reader.itemID); ord > 0 {
					f.reader.order = ord
					if ord > f.reader.maxReadOrder {
						f.reader.maxReadOrder = ord
					}
				}
			}
			if f.svc != nil {
				f.reloadLocal()
				f.cacheStats = f.svc.CacheStats()
			}
			a.fqProgressEvaluateActive(f)
		})
	}()
}

func (a *app) fqReaderLoadFont(f *fqApp, gen int, fontID, rawURL string) {
	if f == nil || f.svc == nil || strings.TrimSpace(rawURL) == "" {
		return
	}
	rd := &f.reader
	cleanID := strings.ToLower(strings.TrimSpace(fontID))
	family := "fq-fallback"
	if cleanID != "" {
		family = "fq-" + cleanID
	}
	fqRegisteredFontsMu.Lock()
	already := fqRegisteredFonts[family]
	fqRegisteredFontsMu.Unlock()
	if already {
		rd.fontFamily = family
		rd.fontLoaded = true
		rd.fontLoadingID = ""
		rd.fontErr = ""
		return
	}
	if rd.fontLoadingID == family {
		return
	}
	rd.fontLoadingID = family
	rd.fontLoaded = false
	rd.fontErr = ""
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		ttf, err := svc.FetchFontTTF(ctx, cleanID, rawURL)
		a.post(func() {
			if a.fq != f || f.reader.gen != gen {
				return
			}
			f.reader.fontLoadingID = ""
			if err != nil {
				f.reader.fontErr = err.Error()
				return
			}
			if len(ttf) == 0 {
				f.reader.fontErr = "empty font"
				return
			}
			fqRegisteredFontsMu.Lock()
			reg := fqRegisteredFonts[family]
			if !reg {
				if rerr := ui.RegisterFont(ttf, family); rerr != nil {
					fqRegisteredFontsMu.Unlock()
					f.reader.fontErr = rerr.Error()
					return
				}
				fqRegisteredFonts[family] = true
			}
			fqRegisteredFontsMu.Unlock()
			f.reader.fontFamily = family
			f.reader.fontLoaded = true
			f.reader.fontErr = ""
		})
	}()
}

func (a *app) fqReaderPrefetchNext(f *fqApp, ch *fq.ChapterContent) {
	if f == nil || f.svc == nil || ch == nil || ch.Locked {
		return
	}
	rd := &f.reader
	nb := fqReaderNeighbors(f, rd)
	if nb.nextID == "" {
		return
	}
	srcID := fqNormSource(rd.sourceID)
	bookID := fqFirstNonEmpty(rd.bookID, ch.BookID)
	if bookID == "" {
		return
	}
	sidecarEnabled := strings.TrimSpace(f.svc.SidecarConfig().BaseURL) != ""
	// NEVER prefetch a chapter known to be locked on built-in Fanqie web without a sidecar.
	if srcID == fq.BuiltinSourceID && nb.nextKnownLocked && !sidecarEnabled {
		return
	}
	if rd.prefetched == nil {
		rd.prefetched = map[string]bool{}
	}
	key := fqBookKey(srcID, nb.nextID)
	if rd.prefetched[key] {
		return
	}
	rd.prefetched[key] = true
	svc := f.svc
	nextID := nb.nextID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		_, _ = svc.Chapter(ctx, srcID, bookID, nextID, false)
	}()
}

type fqNeighborInfo struct {
	prevID          string
	prevTitle       string
	prevOrder       int
	nextID          string
	nextTitle       string
	nextOrder       int
	nextKnownLocked bool
	totalChapters   int
}

func fqReaderActiveTOC(f *fqApp, rd *fqReaderState) *fqDetailState {
	if rd == nil {
		return nil
	}
	if rd.toc != nil && rd.toc.sourceID == rd.sourceID && rd.toc.bookID == rd.bookID {
		if len(rd.toc.chapters) == 0 && f != nil {
			if d := f.detailFor(rd.sourceID, rd.bookID); d != nil && (len(d.volumes) > 0 || len(d.chapters) > 0) {
				rd.toc.applyVolumes(d.volumes, d.chapters)
			}
		}
		return rd.toc
	}
	if f != nil {
		if d := f.detailFor(rd.sourceID, rd.bookID); d != nil {
			return d
		}
	}
	return nil
}

func fqLookupChapterOrder(f *fqApp, rd *fqReaderState, itemID string) int {
	if itemID == "" {
		return 0
	}
	if toc := fqReaderActiveTOC(f, rd); toc != nil {
		for i, c := range toc.chapters {
			if c.ItemID == itemID {
				return fqChapterOrder(c.Order, c.RealOrder, i+1)
			}
		}
	}
	return 0
}

func fqReaderNeighbors(f *fqApp, rd *fqReaderState) fqNeighborInfo {
	var out fqNeighborInfo
	if f != nil {
		out.prevID, out.prevOrder, out.nextID, out.nextOrder = f.fqNeighborChapters(rd.sourceID, rd.bookID, rd.itemID, rd.chapter)
	} else if rd.chapter != nil {
		out.prevID = strings.TrimSpace(rd.chapter.PrevItemID)
		out.nextID = strings.TrimSpace(rd.chapter.NextItemID)
	}
	toc := fqReaderActiveTOC(f, rd)
	if toc != nil && len(toc.chapters) > 0 {
		out.totalChapters = len(toc.chapters)
		for i, c := range toc.chapters {
			if c.ItemID == rd.itemID {
				if i > 0 {
					prev := toc.chapters[i-1]
					if out.prevID == "" || out.prevID == prev.ItemID {
						out.prevID = prev.ItemID
						out.prevTitle = prev.Title
						out.prevOrder = fqChapterOrder(prev.Order, prev.RealOrder, i)
					}
				}
				if i+1 < len(toc.chapters) {
					next := toc.chapters[i+1]
					if out.nextID == "" || out.nextID == next.ItemID {
						out.nextID = next.ItemID
						out.nextTitle = next.Title
						out.nextOrder = fqChapterOrder(next.Order, next.RealOrder, i+2)
						out.nextKnownLocked = next.Locked || next.NeedPay > 0
					}
				}
			}
			if out.prevID != "" && out.prevTitle == "" && c.ItemID == out.prevID {
				out.prevTitle = c.Title
				if out.prevOrder <= 0 {
					out.prevOrder = fqChapterOrder(c.Order, c.RealOrder, i+1)
				}
			}
			if out.nextID != "" && c.ItemID == out.nextID {
				if out.nextTitle == "" {
					out.nextTitle = c.Title
				}
				if out.nextOrder <= 0 {
					out.nextOrder = fqChapterOrder(c.Order, c.RealOrder, i+1)
				}
				if c.Locked || c.NeedPay > 0 {
					out.nextKnownLocked = true
				}
			}
		}
	}
	if out.totalChapters == 0 && f != nil {
		if d := f.detailFor(rd.sourceID, rd.bookID); d != nil {
			out.totalChapters = d.chapterTotal()
		}
		if out.totalChapters == 0 && rd.bookID != "" {
			if si, ok := f.shelfLookup(rd.sourceID, rd.bookID); ok {
				out.totalChapters = si.ChapterTotal
			}
		}
	}
	return out
}

// --- Scroll / paged / paragraph position helpers ---

func fqClampRatio(r float64) float64 {
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return 0
	}
	if r >= 1 {
		return 1
	}
	return r
}

func fqReaderPageStep(viewportH, fontSize, lineH float32) float32 {
	linePx := fontSize * lineH
	return max(float32(fqMinPageStepPx), viewportH-linePx*1.5)
}

func fqReaderTotalPages(maxY, step float32) int {
	if maxY <= 0.5 || step <= 0 {
		return 1
	}
	return int(math.Ceil(float64(maxY)/float64(step))) + 1
}

func (rd *fqReaderState) scrollRatio() float64 {
	if rd.scroll.MaxY <= 0.5 {
		return 0
	}
	return fqClampRatio(float64(rd.scroll.Y) / float64(rd.scroll.MaxY))
}

func (rd *fqReaderState) currentScrollRatio() float64 {
	if rd.dualActive() && rd.bookLayout != nil {
		return rd.bookLayout.ratioAtPage(rd.pageIdx, rd.dualEffectiveCols())
	}
	return rd.scrollRatio()
}

func (rd *fqReaderState) scrollParagraphIndex() int {
	if rd.chapter == nil || len(rd.chapter.Paragraphs) == 0 {
		return 0
	}
	n := len(rd.chapter.Paragraphs)
	if rd.paraMeasured && len(rd.paraY) == n {
		probe := rd.scroll.Y + 24
		if rd.paraYMonotonic {
			idx := sort.Search(n, func(i int) bool { return rd.paraY[i] > probe }) - 1
			if idx >= 0 {
				return idx
			}
		} else {
			best := -1
			for i, y := range rd.paraY {
				if y < 0 {
					continue
				}
				if y <= probe {
					best = i
				} else if best >= 0 {
					break
				}
			}
			if best >= 0 {
				return best
			}
		}
	}
	if rd.scroll.MaxY <= 0.5 {
		return 0
	}
	idx := int(math.Round(rd.scrollRatio() * float64(n-1)))
	return max(0, min(n-1, idx))
}

func (rd *fqReaderState) currentParagraphIndex() int {
	if rd.chapter == nil || len(rd.chapter.Paragraphs) == 0 {
		return 0
	}
	if rd.dualActive() && rd.bookLayout != nil {
		if rd.dualAnchorPara >= 0 && rd.bookLayout.paraOnSpread(rd.dualAnchorPara, rd.pageIdx) {
			return max(0, min(len(rd.chapter.Paragraphs)-1, rd.dualAnchorPara))
		}
		return max(0, min(len(rd.chapter.Paragraphs)-1, rd.bookLayout.paraAtPage(rd.pageIdx)))
	}
	return rd.scrollParagraphIndex()
}

func (rd *fqReaderState) jumpToParagraph(paraIdx int, center, paged bool) {
	if rd.chapter == nil || len(rd.chapter.Paragraphs) == 0 {
		return
	}
	paraIdx = max(0, min(len(rd.chapter.Paragraphs)-1, paraIdx))
	if rd.dualActive() {
		rd.dualAnchorPara = paraIdx
		if rd.bookLayout != nil {
			rd.pageIdx = rd.bookLayout.spreadStartForPara(paraIdx, rd.dualEffectiveCols())
			rd.pendingPara = -1
			rd.pendingRestoreRatio = -1
			return
		}
		rd.pendingPara = paraIdx
		rd.pendingRestoreRatio = -1
		rd.pendingJumpCenter = center
		return
	}
	if rd.paraMeasured && paraIdx < len(rd.paraY) && rd.paraY[paraIdx] >= 0 && rd.scroll.MaxY > 0 {
		targetY := rd.paraY[paraIdx] - 20
		if center && rd.viewportH > 0 {
			targetY = rd.paraY[paraIdx] - rd.viewportH*0.36
		}
		targetY = max(float32(0), min(rd.scroll.MaxY, targetY))
		if paged && rd.pageStep > 0 {
			rd.pageIdx = max(0, min(max(1, rd.totalPages)-1, int(targetY/rd.pageStep)))
			rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
			rd.pageSnap = true
		} else {
			rd.scroll.Y = targetY
		}
		rd.pendingPara = -1
		rd.pendingRestoreRatio = -1
		return
	}
	rd.pendingPara = paraIdx
	rd.pendingRestoreRatio = -1
	rd.pendingJumpCenter = center
}

func (a *app) fqReaderStepPage(delta int) {
	f := a.fq
	if f == nil || f.reader.chapter == nil {
		return
	}
	rd := &f.reader
	nb := fqReaderNeighbors(f, rd)
	total := max(1, rd.totalPages)
	if a.fqPageModeValue() == fqPageModeDouble {
		cols := max(1, rd.dualEffectiveCols())
		rd.dualAnchorPara = -1
		aligned := (max(0, rd.pageIdx) / cols) * cols
		next := aligned + delta*cols
		maxStart := ((total - 1) / cols) * cols
		if next < 0 {
			if nb.prevID != "" {
				a.fqOpenChapter(rd.sourceID, rd.bookID, nb.prevID, nb.prevOrder)
			} else {
				rd.pageIdx = 0
			}
			return
		}
		if next >= total {
			if nb.nextID != "" {
				a.fqOpenChapter(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder)
			} else {
				rd.pageIdx = maxStart
			}
			return
		}
		rd.turnPage(next)
		return
	}
	next := rd.pageIdx + delta
	if next < 0 {
		if nb.prevID != "" {
			a.fqOpenChapter(rd.sourceID, rd.bookID, nb.prevID, nb.prevOrder)
		} else {
			rd.pageIdx = 0
			rd.scroll.Y = 0
			rd.pageSnap = true
		}
		return
	}
	if next >= total {
		if nb.nextID != "" {
			a.fqOpenChapter(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder)
		} else {
			rd.pageIdx = total - 1
			rd.scroll.Y = rd.scroll.MaxY
			rd.pageSnap = true
		}
		return
	}
	rd.turnPage(next)
	if rd.pageStep > 0 {
		rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
	}
	rd.pageSnap = true
}

// Only a page turn gets a new view identity. Restoring progress, resizing
// and changing the font can also change pageIdx without turning a page.
func (rd *fqReaderState) turnPage(next int) {
	if next != rd.pageIdx {
		rd.turnID++
		rd.turnDir = onOff(next > rd.pageIdx, 1, -1)
		rd.pageIdx = next
	}
}

func (a *app) fqPageBody(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, body func()) {
	if a.fqPageAnimation == "" || !a.fqIsPagedMode() {
		body()
		return
	}
	var enter, exit ui.Motion
	// Fade the old text out before showing the new lines to avoid ghosting.
	duration := 90 * time.Millisecond
	if a.fqPageAnimation == "slide" {
		duration *= 2
		dx := 100 * float32(rd.turnDir)
		enter = ui.Motion{XPercent: dx, Opacity: 1}
		exit = ui.Motion{XPercent: -dx, Opacity: 1}
	}
	// mygo retains the outgoing frame without its input handlers. The live
	// page owns the scroll state even when the next key arrives mid-turn.
	ui.Box(c.Key("fq-turn:" + rd.itemID + ":" + rd.lastPageMode + ":" + a.fqPageAnimation)).Fill().Clip().ChildExit(exit).Children(func() {
		ui.Box(c.Key(rd.turnID)).Fill().Background(rp.bg).Transition(ui.ElementTransition{
			Duration: duration, Enter: &enter, Exit: &exit, AfterExits: a.fqPageAnimation == "fade",
		}).Children(body)
	})
}

func (rd *fqReaderState) applyPageModeTransition(prevMode, nextMode string, step float32) {
	if prevMode == "" || prevMode == nextMode {
		rd.lastPageMode = nextMode
		return
	}
	switch {
	case prevMode == fqPageModeDouble:
		if rd.chapter != nil && rd.pendingPara < 0 && rd.pendingRestoreRatio < 0 {
			anchor := 0
			if rd.bookLayout != nil {
				anchor = rd.bookLayout.paraAtPage(rd.pageIdx)
				if rd.dualAnchorPara >= 0 && rd.bookLayout.paraOnSpread(rd.dualAnchorPara, rd.pageIdx) {
					anchor = rd.dualAnchorPara
				}
			}
			rd.pendingPara = anchor
			rd.pendingRestoreRatio = -1
			rd.pendingJumpCenter = false
		}
		rd.paraMeasured = false
		rd.paraYMonotonic = false
		rd.pendingMeasureTries = 0
		rd.layoutDone = false
	case nextMode == fqPageModeDouble:
		if rd.chapter != nil && rd.pendingPara < 0 && rd.pendingRestoreRatio < 0 {
			rd.pendingPara = rd.scrollParagraphIndex()
			rd.pendingRestoreRatio = -1
			rd.pendingJumpCenter = false
		}
	case nextMode == fqPageModePaged && step > 0:
		total := fqReaderTotalPages(rd.scroll.MaxY, step)
		rd.totalPages = total
		rd.pageIdx = max(0, min(total-1, int(math.Round(float64(rd.scroll.Y)/float64(step)))))
		rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*step)
		rd.pageSnap = true
	}
	if !isFQPagedMode(nextMode) {
		rd.chromeHidden = false
		rd.pagedGesture = fqPagedGesture{}
	}
	rd.lastPageMode = nextMode
}

func (a *app) fqReaderSetPageMode(mode string) {
	mode = normalizeFQPageMode(mode)
	prevMode := a.fqPageModeValue()
	if prevMode == mode {
		if a.fq != nil && !isFQPagedMode(mode) {
			a.fq.reader.chromeHidden = false
			a.fq.reader.pagedGesture = fqPagedGesture{}
		}
		return
	}
	a.fqPageMode = mode
	if a.fq != nil {
		a.fq.reader.applyPageModeTransition(prevMode, mode, a.fq.reader.pageStep)
	}
	a.saveSettings()
}

func (a *app) fqReaderChromeHidden(rd *fqReaderState) bool {
	return rd != nil && rd.chromeHidden &&
		a.fqIsPagedMode() && a.fqTapTurnValue() == fqTapTurnLCR &&
		!rd.loading && rd.err == "" && rd.chapter != nil &&
		!a.fqReaderHasOverlay()
}

func (a *app) fqHandlePagedWheel(c *ui.Context, rd *fqReaderState, ev ui.InputEvent) bool {
	if ev.Kind != ui.InputScroll || ev.Mods&(ui.Shift|ui.Ctrl|ui.Alt|ui.Super) != 0 {
		return false
	}
	if ev.Momentum || rd == nil || rd.loading || rd.pendingPara >= 0 || rd.pendingRestoreRatio >= 0 {
		return true
	}
	dir := 0
	switch {
	case ev.DY > 2 || ev.DX > 2:
		dir = 1
	case ev.DY < -2 || ev.DX < -2:
		dir = -1
	default:
		return true
	}
	now := ev.Time
	if now.IsZero() && c != nil {
		now = c.Now()
	}
	if now.IsZero() {
		now = time.Now()
	}
	if !rd.lastDualWheelAt.IsZero() && now.Sub(rd.lastDualWheelAt) < fqDualWheelCooldown {
		return true
	}
	rd.lastDualWheelAt = now
	a.fqReaderStepPage(dir)
	return true
}

func (a *app) fqHandlePagedPointer(rd *fqReaderState, bounds ui.Rect, ev ui.InputEvent) bool {
	if rd == nil || !a.fqIsPagedMode() || a.fqTapTurnValue() == fqTapTurnOff {
		return false
	}
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button != 0 || ev.Mods != 0 {
			return false
		}
		rd.pagedGesture = fqPagedGesture{active: true, startX: ev.X, startY: ev.Y}
		return true
	case ui.InputPointerMove:
		return rd.pagedGesture.active
	case ui.InputPointerUp:
		if !rd.pagedGesture.active {
			return false
		}
		startX, startY := rd.pagedGesture.startX, rd.pagedGesture.startY
		rd.pagedGesture = fqPagedGesture{}
		if ev.Canceled {
			return true
		}
		dx, dy := ev.X-startX, ev.Y-startY
		absDX, absDY := math.Abs(float64(dx)), math.Abs(float64(dy))
		if absDX >= 40 && absDX > absDY*1.2 {
			if dx < 0 {
				a.fqReaderStepPage(1)
			} else {
				a.fqReaderStepPage(-1)
			}
			return true
		}
		if dx*dx+dy*dy <= 14*14 && bounds.W > 0 {
			switch a.fqTapTurnValue() {
			case fqTapTurnLR:
				if ev.X < bounds.W/2 {
					a.fqReaderStepPage(-1)
				} else {
					a.fqReaderStepPage(1)
				}
			case fqTapTurnLCR:
				switch {
				case ev.X < bounds.W/3:
					a.fqReaderStepPage(-1)
				case ev.X > bounds.W*2/3:
					a.fqReaderStepPage(1)
				default:
					if rd.autoRead.active {
						a.fqAutoReadTogglePause()
					} else if !a.fqReaderHasOverlay() {
						rd.chromeHidden = !rd.chromeHidden
					}
				}
			}
		}
		return true
	default:
		return false
	}
}

// --- Search helpers ---

func fqFindMatches(text, query string) []fqByteSpan {
	q := strings.TrimSpace(query)
	if q == "" || text == "" {
		return nil
	}
	needle := []rune(strings.ToLower(q))
	nLen := len(needle)
	if nLen == 0 {
		return nil
	}
	type rpos struct {
		lo    rune
		start int
		end   int
	}
	buf := make([]rpos, 0, utf8.RuneCountInString(text))
	for i, r := range text {
		buf = append(buf, rpos{lo: unicode.ToLower(r), start: i, end: i + utf8.RuneLen(r)})
	}
	if len(buf) < nLen {
		return nil
	}
	var out []fqByteSpan
	for i := 0; i <= len(buf)-nLen; {
		matched := true
		for j := range nLen {
			if buf[i+j].lo != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, fqByteSpan{start: buf[i].start, end: buf[i+nLen-1].end})
			i += nLen
		} else {
			i++
		}
	}
	return out
}

func (rd *fqReaderState) ensureChapterMatches() {
	q := strings.TrimSpace(rd.searchQuery)
	itemID := ""
	if rd.chapter != nil {
		itemID = rd.chapter.ItemID
	}
	if rd.matchQuery == q && rd.matchItemID == itemID {
		return
	}
	rd.matchQuery = q
	rd.matchItemID = itemID
	rd.matches = rd.matches[:0]
	rd.matchIdx = 0
	if rd.chapter == nil || rd.chapter.FontUnmapped || q == "" {
		rd.paraMatchRange = nil
		return
	}
	if rd.preparedItemID != rd.chapter.ItemID || rd.preparedParaLen != len(rd.chapter.Paragraphs) {
		rd.prepareChapter(rd.chapter)
	}
	n := len(rd.trimmedParas)
	if cap(rd.paraMatchRange) < n {
		rd.paraMatchRange = make([]fqMatchRange, n)
	} else {
		rd.paraMatchRange = rd.paraMatchRange[:n]
	}
	for i, p := range rd.trimmedParas {
		lo := len(rd.matches)
		if p != "" {
			for _, sp := range fqFindMatches(p, q) {
				rd.matches = append(rd.matches, fqSearchMatch{paraIdx: i, start: sp.start, end: sp.end})
			}
		}
		rd.paraMatchRange[i] = fqMatchRange{lo: lo, hi: len(rd.matches)}
	}
}

func (rd *fqReaderState) jumpToMatch(m fqSearchMatch, paged bool) {
	if rd.dualActive() && rd.bookLayout != nil {
		rd.dualAnchorPara = m.paraIdx
		rd.pageIdx = rd.bookLayout.spreadStartForParaByte(m.paraIdx, m.start, rd.dualEffectiveCols())
		rd.pendingPara = -1
		rd.pendingRestoreRatio = -1
		return
	}
	rd.jumpToParagraph(m.paraIdx, true, paged)
}

func (rd *fqReaderState) stepMatch(delta int, paged bool) {
	rd.ensureChapterMatches()
	n := len(rd.matches)
	if n == 0 {
		return
	}
	rd.matchIdx = (rd.matchIdx + delta%n + n) % n
	rd.jumpToMatch(rd.matches[rd.matchIdx], paged)
}

func (rd *fqReaderState) ensureCachedBookHits(svc *fq.Service) {
	q := strings.TrimSpace(rd.searchQuery)
	bk := fqBookKey(rd.sourceID, rd.bookID)
	if rd.bookHitsQuery == q && rd.bookHitsBookKey == bk {
		return
	}
	rd.bookHitsQuery = q
	rd.bookHitsBookKey = bk
	rd.bookHits = nil
	rd.bookHitsErr = ""
	rd.bookHitsScroll = ui.ScrollState{}
	if svc == nil || rd.bookID == "" || q == "" {
		return
	}
	hits, err := svc.SearchCachedBook(rd.sourceID, rd.bookID, q, fqCachedSearchMaxHits)
	if err != nil {
		rd.bookHitsErr = err.Error()
		return
	}
	rd.bookHits = hits
}

func (a *app) fqReaderJumpCachedHit(hit fq.CachedSearchHit) {
	f := a.fq
	if f == nil || hit.ItemID == "" {
		return
	}
	rd := &f.reader
	paged := a.fqIsPagedMode()
	rd.searchBookMode = false
	if hit.ItemID == rd.itemID && rd.chapter != nil {
		rd.ensureChapterMatches()
		matched := false
		for i, m := range rd.matches {
			if m.paraIdx == hit.ParagraphIndex {
				rd.matchIdx = i
				matched = true
				break
			}
		}
		if matched {
			rd.jumpToMatch(rd.matches[rd.matchIdx], paged)
		} else {
			rd.jumpToParagraph(hit.ParagraphIndex, true, paged)
		}
		return
	}
	a.fqOpenChapterAt(rd.sourceID, rd.bookID, hit.ItemID, hit.Order, hit.ParagraphIndex, true, false)
}

// --- Bookmark helpers ---

func fqTrimExcerpt(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if maxRunes <= 0 || s == "" {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

func (rd *fqReaderState) reloadBookmarks(svc *fq.Service) {
	if svc == nil || rd.bookID == "" {
		rd.bookmarks = nil
		rd.bookmarkedParas = nil
		return
	}
	rd.bookmarks = svc.ListBookmarks(rd.sourceID, rd.bookID)
	if rd.bookmarkedParas == nil {
		rd.bookmarkedParas = map[int]string{}
	} else {
		clear(rd.bookmarkedParas)
	}
	for _, bm := range rd.bookmarks {
		if bm.ItemID == rd.itemID {
			if _, exists := rd.bookmarkedParas[bm.ParagraphIndex]; !exists {
				rd.bookmarkedParas[bm.ParagraphIndex] = bm.ID
			}
		}
	}
}

func (rd *fqReaderState) paragraphExcerpt(paraIdx int) string {
	if rd.chapter == nil || len(rd.chapter.Paragraphs) == 0 {
		return ""
	}
	paraIdx = max(0, min(len(rd.chapter.Paragraphs)-1, paraIdx))
	if paraIdx < len(rd.trimmedParas) && rd.trimmedParas[paraIdx] != "" {
		return fqTrimExcerpt(rd.trimmedParas[paraIdx], fqBookmarkExcerptRunes)
	}
	return fqTrimExcerpt(rd.chapter.Paragraphs[paraIdx], fqBookmarkExcerptRunes)
}

func (a *app) fqReaderAddBookmark(paraIdx int, note string) bool {
	f := a.fq
	if f == nil || f.svc == nil || f.reader.chapter == nil || f.reader.bookID == "" {
		return false
	}
	rd := &f.reader
	if len(rd.chapter.Paragraphs) > 0 {
		paraIdx = max(0, min(len(rd.chapter.Paragraphs)-1, paraIdx))
	} else {
		paraIdx = 0
	}
	bm := fq.Bookmark{
		SourceID:       rd.sourceID,
		BookID:         rd.bookID,
		ItemID:         rd.itemID,
		ChapterTitle:   rd.chapter.Title,
		ParagraphIndex: paraIdx,
		Snippet:        fqFirstNonEmpty(rd.paragraphExcerpt(paraIdx), rd.chapter.Title),
		Note:           strings.TrimSpace(note),
	}
	if _, err := f.svc.AddBookmark(bm); err != nil {
		a.toast = "添加书签失败：" + err.Error()
		return false
	}
	rd.reloadBookmarks(f.svc)
	a.toast = "已添加书签"
	return true
}

func (a *app) fqReaderDeleteBookmark(id string) bool {
	f := a.fq
	if f == nil || f.svc == nil || id == "" {
		return false
	}
	if err := f.svc.DeleteBookmark(id); err != nil {
		a.toast = "删除书签失败：" + err.Error()
		return false
	}
	f.reader.reloadBookmarks(f.svc)
	a.toast = "已移除书签"
	return true
}

func (a *app) fqReaderToggleQuickBookmark() {
	f := a.fq
	if f == nil || f.svc == nil || f.reader.chapter == nil || f.reader.bookID == "" {
		return
	}
	rd := &f.reader
	cur := rd.currentParagraphIndex()
	if id, ok := rd.bookmarkedParas[cur]; ok && id != "" {
		a.fqReaderDeleteBookmark(id)
		return
	}
	a.fqReaderAddBookmark(cur, "")
}

func (a *app) fqReaderJumpBookmark(bm fq.Bookmark) {
	f := a.fq
	if f == nil || bm.ItemID == "" {
		return
	}
	rd := &f.reader
	rd.bookmarksOpen = false
	rd.bmNoteBox.CancelFocus()
	paged := a.fqIsPagedMode()
	if bm.ItemID == rd.itemID && rd.chapter != nil {
		rd.jumpToParagraph(bm.ParagraphIndex, false, paged)
		return
	}
	ord := fqLookupChapterOrder(f, rd, bm.ItemID)
	a.fqOpenChapterAt(rd.sourceID, rd.bookID, bm.ItemID, ord, bm.ParagraphIndex, false, false)
}

func (a *app) fqReaderOpenTOC() {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	rd.tocOpen = !rd.tocOpen
	if rd.tocOpen {
		rd.typoOpen = false
		rd.bookmarksOpen = false
		rd.autoRead.panelOpen = false
		if a.fqCommentsLayoutValue() == fqCommentsLayoutModal || (rd.lastWinW > 0 && rd.lastWinW < fqCommentsDockedMinW) {
			rd.comments.open = false
		}
		if toc := fqReaderActiveTOC(f, rd); toc == nil || len(toc.chapters) == 0 {
			a.fqReaderEnsureTOC(false)
		} else {
			rd.locateCurrentInTOC(toc)
		}
	}
}

func (rd *fqReaderState) locateCurrentInTOC(toc *fqDetailState) {
	if toc == nil || rd.itemID == "" || len(toc.volumes) == 0 {
		return
	}
	// Expand volume containing current chapter if collapsed.
	for vi, v := range toc.volumes {
		for _, ch := range v.Chapters {
			if ch.ItemID == rd.itemID {
				if toc.collapsed[vi] {
					toc.collapsed[vi] = false
					toc.rebuildTOCRows()
				}
				break
			}
		}
	}
	for i, r := range toc.tocRows {
		if !r.isVolume && r.chapter.ItemID == rd.itemID {
			toc.tocList.ScrollTo(i, ui.Center)
			return
		}
	}
}

func (a *app) fqReaderOpenBookmarks() {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	rd.bookmarksOpen = !rd.bookmarksOpen
	if rd.bookmarksOpen {
		rd.tocOpen = false
		rd.typoOpen = false
		rd.autoRead.panelOpen = false
		rd.comments.open = false
		rd.reloadBookmarks(f.svc)
	} else {
		rd.bmNoteBox.CancelFocus()
	}
}

func (a *app) fqReaderOpenTypo() {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	rd.typoOpen = !rd.typoOpen
	if rd.typoOpen {
		rd.tocOpen = false
		rd.bookmarksOpen = false
		rd.autoRead.panelOpen = false
		if a.fqCommentsLayoutValue() == fqCommentsLayoutModal || (rd.lastWinW > 0 && rd.lastWinW < fqCommentsDockedMinW) {
			rd.comments.open = false
		}
	}
}

func (a *app) fqReaderOpenSearch() {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	rd.searchOpen = true
	rd.searchFocusPending = true
	rd.typoOpen = false
	rd.autoRead.panelOpen = false
	if a.fqCommentsLayoutValue() == fqCommentsLayoutModal {
		rd.comments.open = false
	}
}

func fqNeedsIndent(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(trimmed)
	if unicode.IsSpace(r) {
		return false
	}
	if unicode.Is(unicode.Han, r) || (r >= 0xE000 && r <= 0xF8FF) {
		return true
	}
	switch r {
	case '“', '‘', '「', '『', '（', '《', '〈', '【', '〔', '—', '…':
		return true
	}
	return false
}

func fqSourceBadge(f *fqApp, rd *fqReaderState, ch *fq.ChapterContent) (label string, raw bool) {
	if ch == nil {
		return "", false
	}
	if ch.Cached || ch.SourceName == fq.SourceCache {
		return "缓存", false
	}
	if ch.SourceName == fq.SourceSidecar {
		return "Sidecar", true
	}
	if fq.IsExternalSource(rd.sourceID) && ch.SourceName != "" {
		return ch.SourceName, true // the reader plugin's name (微信读书)
	}
	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID {
		return f.sourceLabel(rd.sourceID), true
	}
	if ch.SourceName == fq.SourceApp {
		if ch.Locked {
			return "试读", false
		}
		return "番茄正文", false
	}
	if ch.Locked {
		return "网页试读", false
	}
	return "网页正文", false
}

func (a *app) fqReaderModalBlocked() bool {
	return a.settingsOpen || a.upd.dialogOpen || a.brandMenuOpen || a.fqModalOpen() || a.hubUI.open
}

// --- Main Reader View ---

// fqReaderView renders the active chapter inside a full-canvas pane respecting
// a.fqRoom(c): the main pane's beside a side video, or the side pane's (#341).
func (a *app) fqReaderView(c *ui.Context) {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	winW, winH := a.fqRoom(c)
	beside := a.fqBeside()
	rp := fqReaderPaletteFor(a.fqPaperThemeValue(), pal)

	fontSize := float32(a.fqFontSizeValue())
	lineH := a.fqLineHeightFloat()
	pageMode := a.fqPageModeValue()
	dual := pageMode == fqPageModeDouble
	singlePaged := pageMode == fqPageModePaged
	paged := isFQPagedMode(pageMode)
	commentsModal := a.fqCommentsLayoutValue() == fqCommentsLayoutModal
	drawerW, commentsDocked := fqReaderDrawerWidth(winW)
	if !rd.comments.open || commentsModal {
		commentsDocked = false
	}
	bodyW := winW
	if rd.comments.open && commentsDocked {
		bodyW = max(320, winW-drawerW)
	}
	pageW := min(float32(a.fqPageWidthValue()), max(280, bodyW-48))
	sidePad := max(20, (bodyW-pageW)/2)
	// Beside, the side pane's own bars hold the window's corners.
	leftInset := onOff(beside, float32(12), brandBarLeft())
	rightInset := float32(16)
	if !a.splitHorizontal() && !beside {
		rightInset += windowTitleBarRight(c)
	}

	if rd.chapter != nil && (rd.preparedItemID != rd.chapter.ItemID || rd.preparedParaLen != len(rd.chapter.Paragraphs)) {
		rd.prepareChapter(rd.chapter)
	}

	nb := fqReaderNeighbors(f, rd)
	chromeHidden := a.fqReaderChromeHidden(rd)
	chromeHiddenChanged := chromeHidden != rd.lastChromeHidden
	winHChanged := rd.lastWinH > 0 && math.Abs(float64(winH-rd.lastWinH)) > 0.5
	resized := rd.lastWinW > 0 && rd.lastWinH > 0 && (math.Abs(float64(winW-rd.lastWinW)) > 0.5 || winHChanged)

	if rd.lastPageMode != "" && rd.lastPageMode != pageMode {
		chromeReserve := onOff[float32](chromeHidden, 0, topBarHeight+fqStatusBarHeight)
		step := fqReaderPageStep(max(float32(120), winH-chromeReserve), fontSize, lineH)
		if sb := rd.scroll.Bounds(c); sb.H > 40 {
			step = fqReaderPageStep(sb.H, fontSize, lineH)
		}
		rd.applyPageModeTransition(rd.lastPageMode, pageMode, step)
	}
	rd.lastPageMode = pageMode

	var stageH float32
	if dual {
		stageH = a.fqReaderSyncDualLayout(c, f, rd, nb, bodyW, winH, winHChanged, chromeHidden, chromeHiddenChanged, fontSize, lineH)
	} else {
		chromeReserve := onOff[float32](chromeHidden, 0, topBarHeight+fqStatusBarHeight)
		prevViewportH := max(float32(120), winH-chromeReserve)
		scrollLaidOut := false
		if sb := rd.scroll.Bounds(c); sb.H > 40 {
			if !chromeHiddenChanged {
				prevViewportH = sb.H
			}
			scrollLaidOut = true
		}
		rd.viewportH = prevViewportH
		rd.pageStep = fqReaderPageStep(prevViewportH, fontSize, lineH)
		rd.totalPages = fqReaderTotalPages(rd.scroll.MaxY, rd.pageStep)

		if rd.chapter != nil && (rd.pendingPara >= 0 || rd.pendingRestoreRatio >= 0) {
			switch {
			case scrollLaidOut && rd.scroll.MaxY > 0.5 && rd.pendingRestoreRatio < 0 && rd.pendingPara > 0 && !rd.paraMeasured && rd.pendingMeasureTries < 2:
				rd.pendingMeasureTries++
				c.AnimationFrame()
			case scrollLaidOut && rd.scroll.MaxY > 0.5:
				var targetY float32
				if rd.pendingRestoreRatio > 0 {
					targetY = float32(rd.pendingRestoreRatio) * rd.scroll.MaxY
				} else if rd.pendingPara >= 0 && rd.paraMeasured && rd.pendingPara < len(rd.paraY) && rd.paraY[rd.pendingPara] >= 0 {
					targetY = rd.paraY[rd.pendingPara] - 20
					if rd.pendingJumpCenter {
						targetY = rd.paraY[rd.pendingPara] - rd.viewportH*0.36
					}
				} else if rd.pendingPara > 0 && len(rd.chapter.Paragraphs) > 1 {
					frac := float32(rd.pendingPara) / float32(len(rd.chapter.Paragraphs)-1)
					targetY = frac * rd.scroll.MaxY
				}
				targetY = max(float32(0), min(rd.scroll.MaxY, targetY))
				if singlePaged {
					rd.pageIdx = max(0, min(rd.totalPages-1, int(targetY/rd.pageStep)))
					rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
				} else {
					rd.scroll.Y = targetY
				}
				rd.lastObservedY = rd.scroll.Y
				rd.dirtyProgress = false
				rd.lastSavedPara = rd.currentParagraphIndex()
				rd.lastSavedRatio = rd.currentScrollRatio()
				rd.pendingPara = -1
				rd.pendingRestoreRatio = -1
				rd.pendingJumpCenter = false
				rd.pendingMeasureTries = 0
			case scrollLaidOut && rd.layoutDone:
				rd.pendingPara = -1
				rd.pendingRestoreRatio = -1
				rd.pendingJumpCenter = false
				rd.pendingMeasureTries = 0
			default:
				c.AnimationFrame()
			}
		}

		if singlePaged {
			if chromeHiddenChanged {
				rd.pageSnap = true
			}
			if rd.pageIdx >= rd.totalPages {
				rd.pageIdx = rd.totalPages - 1
				rd.pageSnap = true
			}
			if rd.pageIdx < 0 {
				rd.pageIdx = 0
				rd.pageSnap = true
			}
			if rd.pageSnap {
				rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
				rd.pageSnap = false
			} else if rd.scroll.MaxY > 0.5 && math.Abs(float64(rd.scroll.Y-rd.prevScrollY)) > 1 {
				rd.pageIdx = max(0, min(rd.totalPages-1, int(math.Round(float64(rd.scroll.Y)/float64(rd.pageStep)))))
			}
		}
	}

	rd.lastWinW, rd.lastWinH = winW, winH
	rd.lastChromeHidden = chromeHidden
	if (resized || chromeHiddenChanged) && paged {
		c.AnimationFrame()
	}

	// Keyboard shortcuts when global modals are closed and the reader owns the
	// window (main pane, or zoomed split side pane). Skip in unzoomed split
	// side pane so reader shortcuts never steal keys from the main pane.
	// Use OnWindowShortcut because fqReaderView renders inside fqView's Box
	// subtree while focus may sit elsewhere or nowhere.
	if !a.fqReaderModalBlocked() && (!a.fqBeside() || a.split.zoomed) {
		inputActive := f.inputFocused(c) || c.FocusTakesText()
		for _, k := range a.bound(actFQFind).combos {
			if !inputActive || k.mods&(ui.Ctrl|ui.Alt|ui.Super) != 0 {
				c.OnWindowShortcut(k.mods, k.key, func() {
					a.fqReaderOpenSearch()
				})
			}
		}
		bindFQ := func(id keyActionID, noRepeat bool, fn func()) {
			for _, k := range a.bound(id).combos {
				c.OnWindowShortcut(k.mods, k.key, func() {
					if !noRepeat || !c.ShortcutRepeated() {
						fn()
					}
				})
			}
		}
		if !inputActive && !rd.bookmarksOpen {
			bindFQ(actFQTOC, true, func() { a.fqReaderOpenTOC() })
		}
		if !inputActive {
			bindFQ(actFQComments, true, func() { a.fqReaderToggleComments() })
			bindFQ(actFQParaBubbles, true, func() { a.fqReaderToggleParaBubbles(true) })
		}
		drawerBlocking := rd.tocOpen || rd.bookmarksOpen || (rd.comments.open && !commentsDocked)
		if !inputActive && !drawerBlocking && rd.chapter != nil {
			prevChapter := func() {
				if nb.prevID != "" {
					a.fqOpenChapter(rd.sourceID, rd.bookID, nb.prevID, nb.prevOrder)
				}
			}
			nextChapter := func() {
				if nb.nextID != "" {
					a.fqOpenChapter(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder)
				}
			}
			if paged {
				if !a.fqShortcutBound(keyCombo{0, ui.KeyLeft}) {
					c.OnWindowShortcut(0, ui.KeyLeft, func() { a.fqReaderStepPage(-1) })
				}
				if !a.fqShortcutBound(keyCombo{0, ui.KeyRight}) {
					c.OnWindowShortcut(0, ui.KeyRight, func() { a.fqReaderStepPage(1) })
				}
				if !a.fqShortcutBound(keyCombo{0, ui.KeySpace}) {
					c.OnWindowShortcut(0, ui.KeySpace, func() { a.fqReaderStepPage(1) })
				}
				bindFQ(actFQPrevPage, false, func() { a.fqReaderStepPage(-1) })
				bindFQ(actFQNextPage, false, func() { a.fqReaderStepPage(1) })
			} else {
				if !a.fqShortcutBound(keyCombo{0, ui.KeyLeft}) {
					c.OnWindowShortcut(0, ui.KeyLeft, prevChapter)
				}
				if !a.fqShortcutBound(keyCombo{0, ui.KeyRight}) {
					c.OnWindowShortcut(0, ui.KeyRight, nextChapter)
				}
				bindFQ(actFQPrevPage, false, func() {
					rd.scroll.Y = max(float32(0), rd.scroll.Y-rd.pageStep)
				})
				bindFQ(actFQNextPage, false, func() {
					rd.scroll.Y = min(rd.scroll.MaxY, rd.scroll.Y+rd.pageStep)
				})
			}
			bindFQ(actFQPrevChapter, true, prevChapter)
			bindFQ(actFQNextChapter, true, nextChapter)
			bindFQ(actFQBookmark, true, func() { a.fqReaderToggleQuickBookmark() })
			bindFQ(actFQTTSToggle, true, func() { a.fqTTSToggle() })
			if a.fqTTSActiveForReader(f, rd) {
				nudge := a.nudgeVolume
				if a.fqBeside() {
					nudge = a.nudgeSideVolume
				}
				a.volumeKeys(c, false, nudge)
			}
		}
	}

	// Advance session auto-reading (scroll/paged) and keep mutual exclusion with TTS.
	a.fqAutoReadTick(c, f, rd, nb, paged)

	// Track scroll position for debounced local persistence and idle cloud checkpointing.
	if rd.chapter != nil && rd.pendingPara < 0 && rd.pendingRestoreRatio < 0 {
		now := c.Now()
		if now.IsZero() {
			now = time.Now()
		}
		moved := false
		if dual {
			if rd.bookLayout != nil && rd.pageIdx != rd.lastObservedPage {
				rd.lastObservedPage = rd.pageIdx
				moved = true
			}
		} else if math.Abs(float64(rd.scroll.Y-rd.lastObservedY)) > 1 {
			rd.lastObservedY = rd.scroll.Y
			moved = true
		}
		if moved {
			rd.lastMoveAt = now
			rd.dirtyProgress = true
			f.progressSync.idleDirty = true
			f.progressSync.idleMoveAt = now
			if f.progressSync.openBaselineBookID == rd.bookID {
				f.progressSync.openReopenedUnchanged = false
				if f.progressSync.openBaselineValid && !f.progressSync.banner.visible {
					f.progressSync.openBaselineValid = false
				}
			}
		}
		if rd.dirtyProgress {
			elapsed := now.Sub(rd.lastMoveAt)
			if elapsed >= fqProgressDebounce {
				a.fqReaderSaveLocalProgress()
			} else {
				c.After(fqProgressDebounce - elapsed)
			}
		}
		if f.progressSync.idleDirty {
			elapsed := now.Sub(f.progressSync.idleMoveAt)
			if elapsed >= fqCloudProgressIdleDebounce {
				a.fqProgressUploadCurrent(f, rd)
			} else {
				c.After(fqCloudProgressIdleDebounce - elapsed)
			}
		}
	}

	// Keep search match caches current when search bar is visible.
	if rd.searchOpen {
		if rd.searchBookMode {
			rd.ensureCachedBookHits(f.svc)
		} else {
			rd.ensureChapterMatches()
		}
	}

	ui.Box(c.Key("fq-reader-root")).Fill().Background(rp.bg).Children(func() {
		ui.Column(c.Key("fq-reader-frame")).Fill().Children(func() {
			if !chromeHidden {
				a.fqReaderTopBar(c, f, rd, rp, winW, leftInset, rightInset)
				ui.Box(c).Height(1).Background(rp.hairline)
				a.fqReaderCloudProgressBanner(c, f, rd, rp, leftInset, rightInset)
			}

			// Main chapter body region (splits side-by-side with comment drawer when winW >= 860).
			renderStageBody := func() {
				switch {
				case rd.loading:
					ui.Column(c.Key("fq-reader-loading")).Fill().Center().Gap(8).Children(func() {
						ui.Text(c, tl("正在加载章节…")).FontSize(13.5).TextColor(rp.muted)
					})
				case rd.err != "":
					ui.Column(c.Key("fq-reader-err")).Fill().Center().Gap(10).Padding(24).Children(func() {
						a.fqReaderErrorCard(c, rp, rd.err, func() {
							a.fqOpenChapterAt(rd.sourceID, rd.bookID, rd.itemID, rd.order, -1, false, true)
						})
					})
				case rd.chapter == nil:
					ui.Column(c.Key("fq-reader-empty")).Fill().Center().Children(func() {
						ui.Text(c, tl("暂无章节内容")).FontSize(13.5).TextColor(rp.muted)
					})
				default:
					a.fqPageBody(c, rd, rp, func() {
						if dual {
							a.fqReaderDualBody(c, f, rd, rp, nb, bodyW, stageH, fontSize, lineH)
						} else {
							a.fqReaderBody(c, f, rd, rp, nb, bodyW, sidePad, fontSize, lineH, singlePaged)
						}
					})
					if dual {
						a.fqReaderPageEdgeZones(c, rd, rp, nb, rd.dualEdgeZonePad(bodyW))
					} else if singlePaged {
						a.fqReaderPageEdgeZones(c, rd, rp, nb, sidePad)
					}
				}
				a.fqTTSFloatingBar(c, f, rd, rp, nb, bodyW)
			}
			if rd.comments.open && commentsDocked {
				ui.Row(c.Key("fq-reader-stage-row")).Grow(1).MinHeight(0).Clip().Children(func() {
					ui.Box(c.Key("fq-reader-stage")).Bind(&rd.stageBox).Grow(1).MinWidth(0).FillHeight().Clip().Children(renderStageBody)
					a.fqReaderCommentsDockedPane(c, f, rd, rp, drawerW)
				})
			} else {
				ui.Box(c.Key("fq-reader-stage")).Bind(&rd.stageBox).Grow(1).MinHeight(0).Clip().Children(renderStageBody)
			}

			if !chromeHidden {
				if paged && rd.autoRead.active && rd.autoRead.pageDuration > 0 {
					fqAutoReadPagedProgressBar(c, rd, rp, paged)
				} else {
					ui.Box(c).Height(1).Background(rp.hairline)
				}
				a.fqReaderStatusStrip(c, f, rd, rp, nb, paged, leftInset)
			}
		})

		// Overlays (scrims + drawers + popovers + search bar)
		if rd.tocOpen {
			a.fqReaderTOCDrawer(c, f, rd, rp, winW)
		}
		if rd.bookmarksOpen {
			a.fqReaderBookmarksDrawer(c, f, rd, rp, winW)
		}
		if rd.comments.open && !commentsDocked {
			if commentsModal {
				a.fqReaderCommentsModal(c, f, rd, rp, winW, winH)
			} else {
				a.fqReaderCommentsOverlay(c, f, rd, rp, winW)
			}
		}
		if rd.typoOpen {
			a.fqReaderTypoPopover(c, rd, rp, rightInset)
		}
		if rd.autoRead.active && rd.autoRead.panelOpen {
			a.fqReaderAutoReadPopover(c, rd, rp, winW, rightInset)
		}
		if rd.searchOpen {
			a.fqReaderSearchBar(c, f, rd, rp, winW, winH, rightInset, paged)
		}
	})
}

func (a *app) fqReaderTopBar(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW, leftInset, rightInset float32) {
	compact := winW < fqCommentsDockedMinW
	barGap := onOff[float32](winW < 580, 3, 6)
	showBook := winW >= 720 && rd.chapter != nil && strings.TrimSpace(rd.chapter.BookName) != ""
	curPara := rd.currentParagraphIndex()
	_, isBookmarked := rd.bookmarkedParas[curPara]

	ui.Row(c.Key("fq-reader-bar")).Height(topBarHeight).Padding(0, rightInset, 0, leftInset).Gap(barGap).
		AlignItems(ui.Center).Background(rp.chrome).DragWindow().Children(func() {
		back := fqReaderIconBtn(c.Key("fq-reader-back"), rp, iconBack, 17, false, "返回")
		if back.Clicked() {
			a.fqPop()
		}

		// Chapter title + book name
		ui.Row(c.Key("fq-reader-title-wrap")).Gap(8).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			if rd.chapter != nil && strings.TrimSpace(rd.chapter.Title) != "" {
				rawText(c, rd.chapter.Title).FontSize(14).FontWeight(600).TextColor(rp.strong).
					SingleLine().Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, tl("阅读")).FontSize(14).FontWeight(600).TextColor(rp.strong).SingleLine()
			}
			if showBook {
				ui.Text(c, "·").FontSize(12).TextColor(rp.faint).SingleLine().Shrink(0)
				rawText(c, rd.chapter.BookName).FontSize(12).TextColor(rp.muted).
					SingleLine().MaxWidth(180).Shrink(1).MinWidth(0)
			}
		})

		// Action pills: 听书, 自动阅读, 目录, 查找, 快速书签, 书签, 排版
		a.fqTTSBarButton(c, f, rd, rp, compact)
		a.fqAutoReadBarButton(c, f, rd, rp, compact)
		if fqReaderBarBtn(c.Key("fq-rd-btn-toc"), rp, fqIconTOC, "目录", rd.tocOpen, compact).Clicked() {
			a.fqReaderOpenTOC()
		}
		if fqReaderBarBtn(c.Key("fq-rd-btn-search"), rp, iconSearch, "查找", rd.searchOpen, compact).Clicked() {
			if rd.searchOpen {
				rd.searchOpen = false
				rd.searchBox.CancelFocus()
			} else {
				a.fqReaderOpenSearch()
			}
		}
		if rd.chapter != nil && rd.bookID != "" {
			qLabel := onOff(isBookmarked, "移除书签", "快速书签")
			qIcon := onOff(isBookmarked, fqIconBMF, fqIconBM)
			if fqReaderIconBtn(c.Key("fq-rd-btn-qbm"), rp, qIcon, 14.5, isBookmarked, qLabel).Clicked() {
				a.fqReaderToggleQuickBookmark()
			}
		}
		if fqReaderBarBtn(c.Key("fq-rd-btn-bm"), rp, fqIconBM, "书签", rd.bookmarksOpen, compact).Clicked() {
			a.fqReaderOpenBookmarks()
		}
		a.fqReaderCommentsBarButton(c, f, rd, rp, compact)
		if fqReaderBarBtn(c.Key("fq-rd-btn-typo"), rp, fqIconAa, "排版", rd.typoOpen, compact).Clicked() {
			a.fqReaderOpenTypo()
		}
	})
}

// fqShouldAutoAdvanceScroll reports whether a scroll input event in scroll
// reading mode should advance to the next chapter (#432). Only a fresh
// non-momentum downward scroll when the reader was already at the bottom
// advances, so kinetic coasting never skips chapter endings.
func fqShouldAutoAdvanceScroll(ev ui.InputEvent, rd *fqReaderState, nextID string) bool {
	if ev.Kind != ui.InputScroll || ev.Momentum || ev.DY <= 0 || ev.Mods&(ui.Shift|ui.Ctrl|ui.Alt|ui.Super) != 0 {
		return false
	}
	if rd == nil || rd.loading || nextID == "" || !rd.layoutDone || rd.pendingPara >= 0 || rd.pendingRestoreRatio >= 0 {
		return false
	}
	return rd.scroll.Y >= rd.scroll.MaxY-2
}

func (a *app) fqReaderBody(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, bodyW, sidePad, fontSize, lineH float32, paged bool) {
	ch := rd.chapter
	prevScrollY := rd.prevScrollY
	a.fqSyncParaBubbles(f)
	bubblesAllowed := !f.paraBubblesOff && fqNormSource(rd.sourceID) == fq.BuiltinSourceID && !ch.FontUnmapped
	// Reserve a fixed right gutter for paragraph comment bubbles from frame 0
	// whenever bubbles are enabled, so async ChapterCommentSummary arrival
	// never mutates paragraph text strings or wrap widths (#480).
	bubbleGutter := float32(0)
	if bubblesAllowed {
		bubbleGutter = fqParaBubbleGutter
	}
	extraRight := min(bubbleGutter, max(float32(0), sidePad-20))

	scrollKey := rd.scrollKey
	if scrollKey == "" {
		scrollKey = "fq-reader-scroll:" + ch.ItemID
	}
	sc := ui.Scroll(c.Key(scrollKey)).Fill().TrackScroll(&rd.scroll).
		AlignItems(ui.Stretch).Padding(0, sidePad-extraRight, 0, sidePad)
	bodyBounds := sc.Bounds()
	if bodyBounds.W <= 0 || math.Abs(float64(bodyBounds.W-bodyW)) > 1 {
		bodyBounds.W = bodyW
	}
	if paged {
		sc.Scrollbars(false)
		sc.HandleInput(func(ev ui.InputEvent) bool {
			if a.fqHandlePagedWheel(c, rd, ev) {
				return true
			}
			return a.fqHandlePagedPointer(rd, bodyBounds, ev)
		})
	} else {
		sc.HandleInput(func(ev ui.InputEvent) bool {
			if !fqShouldAutoAdvanceScroll(ev, rd, nb.nextID) {
				return false
			}
			a.fqOpenChapter(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder)
			return true
		})
	}
	tapTurnOn := paged && a.fqTapTurnValue() != fqTapTurnOff
	if rd.autoRead.active && !tapTurnOn {
		sc.OnClick(func() {
			a.fqAutoReadTogglePause()
		})
	}
	var prevScrollTop float32
	hasScrollTop := false
	if sb := sc.Bounds(); sb.H > 0 {
		prevScrollTop = sb.Y
		hasScrollTop = true
	}

	selColor := rp.accent.Alpha(0.28)
	highlightActive := rd.searchOpen && !rd.searchBookMode && len(rd.matches) > 0 && len(rd.paraMatchRange) == len(rd.trimmedParas)
	ttsPara, ttsHighlighted := a.fqTTSHighlightPara(f, rd)
	ttsBarOpen := a.fqTTSActiveForReader(f, rd)
	customFont := a.fqBodyFont(rd)
	selectable := !ch.FontUnmapped && !rd.autoRead.active && !tapTurnOn
	indentOn := !rd.noIndent
	paraGap := fontSize * 0.72
	bubbleMinY := rd.scroll.Y - rd.viewportH
	bubbleMaxY := rd.scroll.Y + 2*rd.viewportH
	measuredAny := false
	monotonic := len(rd.trimmedParas) > 0
	var lastY float32 = -1

	sc.Children(func() {
		// Editorial chapter header
		ui.Column(c.Key("fq-rd-hdr")).Padding(36, extraRight, 24, 0).Gap(10).Children(func() {
			if eyebrow := rd.chapterOrderLabel(rd.order, nb.totalChapters); eyebrow != "" {
				ui.Text(c, tl(eyebrow)).FontSize(11.5).FontWeight(600).TextColor(rp.accent).SingleLine()
			}
			if strings.TrimSpace(ch.Title) != "" {
				t := rawText(c, ch.Title).FontSize(fontSize + 7).FontWeight(700).TextColor(rp.strong).LineHeight(1.32)
				if customFont != "" {
					t.Font(customFont)
				}
				if selectable {
					t.Selectable().SelectionColor(selColor)
				}
			}
			if ch.BookName != "" || ch.Author != "" || rd.chapterWordLabel != "" {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					hasPrev := false
					if ch.BookName != "" {
						rawText(c, ch.BookName).FontSize(12).TextColor(rp.muted).SingleLine()
						hasPrev = true
					}
					if ch.Author != "" {
						if hasPrev {
							ui.Text(c, "·").FontSize(11).TextColor(rp.faint).SingleLine()
						}
						rawText(c, ch.Author).FontSize(12).TextColor(rp.muted).SingleLine()
						hasPrev = true
					}
					if rd.chapterWordLabel != "" {
						if hasPrev {
							ui.Text(c, "·").FontSize(11).TextColor(rp.faint).SingleLine()
						}
						ui.Text(c, tl(rd.chapterWordLabel)).FontSize(12).TextColor(rp.faint).SingleLine()
					}
				})
			}
			ui.Box(c).Width(42).Height(2).Radius(1).Margin(6, 0, 0, 0).Background(rp.accent.Alpha(0.45))
		})

		// Dynamic unmapped font fallback inline notice
		if ch.FontUnmapped {
			ui.Box(c).Padding(0, extraRight, 0, 0).Children(func() {
				a.fqReaderFontBanner(c, f, rd, rp, ch)
			})
		}

		// Chapter paragraphs
		for i, p := range rd.trimmedParas {
			row := ui.Box(c.Key(i)).Padding(0, bubbleGutter, paraGap, 0)
			if hasScrollTop {
				if pb := row.Bounds(); pb.H > 0 {
					y := pb.Y - prevScrollTop + prevScrollY
					rd.paraY[i] = y
					measuredAny = true
					if y < lastY {
						monotonic = false
					}
					lastY = y
				} else {
					monotonic = false
				}
			} else {
				monotonic = false
			}
			if p == "" {
				if im, ok := ch.Images[i]; ok {
					textW := bodyW - 2*sidePad + extraRight - bubbleGutter
					w, h := fqReaderImageSize(im, textW, max(rd.viewportH*0.85, 240))
					// Paged: a picture a little too tall for the rest of its page
					// shrinks to fit there rather than run onto the next one.
					// Its place is last frame's, which its own height never moves.
					if step := rd.pageStep; paged && step > 0 && i < len(rd.paraY) && rd.paraY[i] > 0 {
						top := rd.paraY[i] - float32(math.Floor(float64(rd.paraY[i]/step)))*step
						if left := rd.viewportH - top - paraGap; h > left && left >= h*0.6 {
							w, h = fqReaderImageSize(im, textW, left)
						}
					}
					row.Children(func() { a.fqReaderImage(c, f, rp, im, w, h) })
					continue
				}
				row.Height(fontSize * 0.5)
				continue
			}
			_, paraMarked := rd.bookmarkedParas[i]
			isTTSPara := ttsHighlighted && i == ttsPara
			isCommentPara := rd.comments.open && rd.comments.scope == fqCommentScopePara && rd.comments.paraIdx == i
			var paraMeta fq.ParagraphCommentMeta
			hasParaBubble := false
			if bubblesAllowed {
				paraMeta, hasParaBubble = rd.paragraphCommentMeta(i)
				if hasParaBubble && rd.paraMeasured && !isCommentPara && i < len(rd.paraY) && rd.paraY[i] >= 0 {
					y := rd.paraY[i]
					if y < bubbleMinY || y > bubbleMaxY {
						hasParaBubble = false
					}
				}
			}
			renderPara := func() {
				if paraMarked && !isTTSPara {
					ui.Box(c).Absolute().Left(-12).Top(fontSize * 0.28).Width(3).Height(fontSize * 1.05).
						Radius(1.5).Background(rp.accent.Alpha(0.75))
				}
				if highlightActive {
					mr := rd.paraMatchRange[i]
					if mr.hi > mr.lo {
						indented := indentOn && fqNeedsIndent(p)
						spans := fqBuildHighlightSpans(p, rd.matches[mr.lo:mr.hi], mr.lo, rd.matchIdx, indented, rp)
						el := rawRichText(c, spans...).FontSize(fontSize).LineHeight(lineH).TextColor(rp.text).Label(rawStr(p))
						if customFont != "" {
							el.Font(customFont)
						}
						if selectable {
							el.Selectable().SelectionColor(selColor)
						}
						return
					}
				}
				shown := p
				if indentOn && i < len(rd.indentedParas) {
					shown = rd.indentedParas[i]
				}
				el := rawText(c, shown).FontSize(fontSize).LineHeight(lineH).TextColor(rp.text)
				if customFont != "" {
					el.Font(customFont)
				}
				if selectable {
					el.Selectable().SelectionColor(selColor)
				}
			}
			if offs := rd.inlineAt[i]; len(offs) > 0 {
				// The text in a box of its own, whose last width is the one it wraps at.
				text := renderPara
				renderPara = func() {
					tb := ui.Box(c.Key("fq-para-inline"))
					w := tb.Bounds().W
					tb.Children(func() {
						shown := p
						if indentOn && i < len(rd.indentedParas) {
							shown = rd.indentedParas[i]
						}
						prefix := len(shown) - len(p)
						at := make([]int, len(offs))
						for k, off := range offs {
							at[k] = prefix + off
						}
						a.fqReaderInlinePictures(c, f, shown, at, ch.InlineImages[i], ui.Font{Family: customFont, Size: fontSize, LineHeight: lineH}, w)
						text()
					})
				}
			}
			// A paragraph's 段评 pill follows the last glyph of its last line, as
			// on the two-page spread (#1014), in the row's right gutter when that
			// line is full; the text sits inset in a TTS or comment highlight.
			var bubbleLeft, bubbleTop float32
			if hasParaBubble {
				var inX, inY float32
				switch {
				case isTTSPara:
					inX, inY = 10, 6
				case isCommentPara:
					inX, inY = 8, 4
				}
				textW := row.Bounds().W - bubbleGutter // last frame's; 0 or less before one
				if textW <= 0 {
					textW = bodyW - 2*sidePad + extraRight - bubbleGutter
				}
				shown := p
				if indentOn && i < len(rd.indentedParas) {
					shown = rd.indentedParas[i]
				}
				ll := rd.comments.paraLastLine(i, shown, ui.Font{Family: customFont, Size: fontSize, LineHeight: lineH}, textW-2*inX)
				pillW := rd.comments.paraBubbleText(i, paraMeta).width
				left, top, below := fqParaBubbleSpot(ll, pillW, textW+bubbleGutter-inX)
				bubbleLeft, bubbleTop = inX+left, inY+top
				if below > 0 {
					row.Padding(0, bubbleGutter, paraGap+below, 0)
				}
			}
			row.Children(func() {
				switch {
				case isTTSPara:
					ui.Box(c.Key("fq-tts-active-para")).Padding(6, 10, 6, 10).Radius(6).
						Background(rp.accent.Alpha(onOff[float32](rp.dark, 0.16, 0.10))).Children(func() {
						renderPara()
					})
				case isCommentPara:
					ui.Box(c.Key("fq-cm-active-para")).Padding(4, 8, 4, 8).Radius(6).
						Background(rp.accent.Alpha(onOff[float32](rp.dark, 0.11, 0.065))).Children(func() {
						renderPara()
					})
				default:
					renderPara()
				}
				if hasParaBubble {
					a.fqReaderParaBubbleInline(c, rd, rp, i, paraMeta, bubbleLeft, bubbleTop)
				}
			})
		}

		// Friendly locked-chapter card (never triggers toast error)
		if ch.Locked {
			ui.Box(c).Padding(0, extraRight, 0, 0).Children(func() {
				a.fqReaderLockedCard(c, rd, rp, ch)
			})
		}

		// Editorial end-of-chapter card
		ui.Box(c).Padding(0, extraRight, 0, 0).Children(func() {
			a.fqReaderEndCard(c, rd, rp, nb, ch)
		})
		if ttsBarOpen {
			ui.Box(c).Height(fqTTSBarBottomMargin)
		}
	})

	if measuredAny {
		rd.paraMeasured = true
		rd.paraYMonotonic = monotonic
	}
	rd.prevScrollY = rd.scroll.Y
	rd.layoutDone = true
}

func fqBuildHighlightSpans(p string, matches []fqSearchMatch, baseIdx, activeIdx int, indent bool, rp fqReaderPalette) []ui.Span {
	extra := 0
	if indent {
		extra = 1
	}
	spans := make([]ui.Span, 0, len(matches)*2+1+extra)
	if indent {
		spans = append(spans, ui.Span{Text: "\u3000\u3000"})
	}
	cursor := 0
	for j, m := range matches {
		if m.start < cursor || m.end > len(p) || m.start >= m.end {
			continue
		}
		if m.start > cursor {
			spans = append(spans, ui.Span{Text: p[cursor:m.start]})
		}
		isActive := baseIdx+j == activeIdx
		sp := ui.Span{
			Text:       p[m.start:m.end],
			Background: onOff(isActive, rp.activeBg, rp.matchBg),
			Radius:     3,
		}
		if isActive {
			sp.Color = rp.activeFg
		}
		spans = append(spans, sp)
		cursor = m.end
	}
	if cursor < len(p) {
		spans = append(spans, ui.Span{Text: p[cursor:]})
	}
	return spans
}

func (a *app) fqReaderFontBanner(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, ch *fq.ChapterContent) {
	msg := "检测到新字体（已自动加载字形显示），复制与书内查找暂不可用"
	switch {
	case rd.fontLoadingID != "":
		msg = "检测到新字体，正在加载字形显示…"
	case rd.fontErr != "":
		msg = "检测到新字体，字形加载失败"
	}
	ui.Row(c.Key("fq-rd-font-banner")).Margin(0, 0, 18, 0).Padding(9, 13).Gap(10).Radius(10).
		AlignItems(ui.Center).Background(rp.chrome).Border(1, rp.hairline).Children(func() {
		ui.Icon(c, iconInfo).Size(14, 14).TextColor(rp.accent).Shrink(0)
		ui.Text(c, tl(msg)).FontSize(12).TextColor(rp.muted).LineHeight(1.4).Grow(1).Shrink(1).MinWidth(0)
		if rd.fontErr != "" && ch.RawFontURL != "" {
			if fqReaderSmallBtn(c.Key("fq-rd-font-retry"), rp, "重试", false).HandleInput(fqShieldPointer).Clicked() {
				a.fqReaderLoadFont(f, rd.gen, ch.FontID, ch.RawFontURL)
			}
		}
	})
}

// fqLockedCopy is a locked chapter's heading and explanation; a reader
// plugin's book (MyWXRead) gives its own reason.
func (a *app) fqLockedCopy(rd *fqReaderState, ch *fq.ChapterContent) (title, body string, isPaid bool) {
	isPaid = ch.LockReason == fq.LockReasonPaid || ch.PaidPublication || ch.PaidStory
	title = "试读结束"
	if len(rd.trimmedParas) == 0 {
		title = "受限章节"
	}
	body = "默认阅读通道暂不可用，当前已回退网页试读；可点击重新加载，或登录 SVIP 网页账号 / 配置外部解析"
	if isPaid {
		title = "付费章节"
		body = "当前为付费章节，仅支持阅读已授权内容"
	}
	if a.pluginOfSource(rd.sourceID) != nil && strings.TrimSpace(ch.LockReason) != "" {
		body = ch.LockReason
	}
	return title, body, isPaid
}

// fqLockedActions are a locked chapter's buttons: sign in (to Fanqie, or to
// the reader plugin the book comes from), sources, reload.
func (a *app) fqLockedActions(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, isPaid bool) {
	plugin := a.pluginOfSource(rd.sourceID)
	if plugin != nil {
		if !plugin.authInfo.SignedIn && fqReaderPrimaryBtn(c.Key("fq-rd-lock-plogin"), rp, iconUser, "登录").HandleInput(fqShieldPointer).Clicked() {
			a.pluginOpenAuth(plugin)
		}
	} else if fqReaderPrimaryBtn(c.Key("fq-rd-lock-login"), rp, iconUser, "登录网页账号").HandleInput(fqShieldPointer).Clicked() {
		a.fqOpenAuthDialog()
	}
	if !isPaid && plugin == nil {
		if fqReaderOutlineBtn(c.Key("fq-rd-lock-src"), rp, iconLayers, "配置外部解析 / 书源").HandleInput(fqShieldPointer).Clicked() {
			a.fqOpenSourcesDialog()
		}
	}
	if fqReaderOutlineBtn(c.Key("fq-rd-lock-reload"), rp, nil, "重新加载").HandleInput(fqShieldPointer).Clicked() {
		a.fqOpenChapterAt(rd.sourceID, rd.bookID, rd.itemID, rd.order, -1, false, true)
	}
}

func (a *app) fqReaderLockedCard(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, ch *fq.ChapterContent) {
	title, body, isPaid := a.fqLockedCopy(rd, ch)
	ui.Column(c.Key("fq-rd-locked")).Margin(6, 0, 20, 0).AlignItems(ui.Stretch).Children(func() {
		if len(rd.trimmedParas) > 0 {
			ui.Box(c).Height(32).Margin(-32, 0, 0, 0).
				Gradient(rp.bg.Alpha(0), rp.bg, 180)
		}
		ui.Column(c).Padding(24, 24, 22, 24).Gap(12).Radius(14).AlignItems(ui.Center).
			Background(rp.chrome).Border(1, rp.accent.Alpha(0.28)).Children(func() {
			ui.Box(c).Size(40, 40).Radius(20).Center().Background(rp.accent.Alpha(0.12)).Children(func() {
				ui.Icon(c, fqIconLock).Size(18, 18).TextColor(rp.accent)
			})
			ui.Text(c, tl(title)).FontSize(15).FontWeight(700).TextColor(rp.strong)
			ui.Text(c, tl(body)).FontSize(13).LineHeight(1.55).TextColor(rp.muted).TextAlign(ui.Center).MaxWidth(440)
			ui.Row(c).Margin(4, 0, 0, 0).Gap(10).Justify(ui.Center).AlignItems(ui.Center).Wrap().Children(func() {
				a.fqLockedActions(c, rd, rp, isPaid)
			})
		})
	})
}

func (a *app) fqReaderEndCard(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, ch *fq.ChapterContent) {
	ui.Column(c.Key("fq-rd-end")).Padding(28, 0, 56, 0).Gap(16).AlignItems(ui.Stretch).Children(func() {
		// Editorial "本章完" divider
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Height(1).Grow(1).Background(rp.hairline)
			ui.Box(c).Size(4, 4).Radius(2).Background(rp.accent.Alpha(0.55))
			ui.Text(c, tl("本章完")).FontSize(12).FontWeight(600).TextColor(rp.muted).SingleLine()
			ui.Box(c).Size(4, 4).Radius(2).Background(rp.accent.Alpha(0.55))
			ui.Box(c).Height(1).Grow(1).Background(rp.hairline)
		})

		if ch.BookName != "" || ch.Title != "" {
			ui.Row(c).Gap(6).Justify(ui.Center).AlignItems(ui.Center).Wrap().Children(func() {
				if ch.BookName != "" {
					rawText(c, ch.BookName).FontSize(11.5).TextColor(rp.faint).SingleLine()
				}
				if ch.BookName != "" && ch.Title != "" {
					ui.Text(c, "·").FontSize(11).TextColor(rp.faint).SingleLine()
				}
				if ch.Title != "" {
					rawText(c, ch.Title).FontSize(11.5).TextColor(rp.faint).SingleLine().MaxWidth(320)
				}
			})
		}

		// Large primary "下一章" button showing next chapter title if known
		if nb.nextID != "" {
			nextBtn := ui.ButtonBase(c.Key("fq-next-ch")).Column().Padding(13, 22).Gap(3).Radius(12).
				Center().FocusRing(false).Background(rp.accent).Label(tl("下一章")).HandleInput(fqShieldPointer)
			if nextBtn.Hovered() {
				nextBtn.Opacity(0.92)
			}
			nextBtn.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl("下一章")).FontSize(14.5).FontWeight(700).TextColor(white).SingleLine()
					ui.Icon(c, iconNext).Size(14, 14).TextColor(white)
				})
				if strings.TrimSpace(nb.nextTitle) != "" {
					rawText(c, nb.nextTitle).FontSize(12).TextColor(white.Alpha(0.86)).SingleLine().MaxWidth(420)
				}
			})
			if nextBtn.Clicked() {
				a.fqOpenChapter(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder)
			}
		} else {
			ui.Box(c.Key("fq-next-ch-done")).Padding(12, 20).Radius(12).Center().
				Background(rp.chrome).Border(1, rp.hairline).Children(func() {
				ui.Text(c, tl("已是最新章节")).FontSize(13).TextColor(rp.muted).SingleLine()
			})
		}

		// Secondary row: 上一章 / 返回目录
		ui.Row(c).Gap(10).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			prevBtn := ui.ButtonBase(c.Key("fq-prev-ch")).Row().Height(36).PaddingX(18).Gap(6).Radius(10).
				Center().FocusRing(false).Border(1, rp.hairline).Disabled(nb.prevID == "").Label(tl("上一章")).HandleInput(fqShieldPointer)
			prevBtn.Background(onOff(prevBtn.Hovered() && nb.prevID != "", rp.hover, rp.chrome))
			prevBtn.Children(func() {
				ui.Icon(c, iconBack).Size(13.5, 13.5).TextColor(onOff(nb.prevID == "", rp.faint, rp.muted))
				ui.Text(c, tl("上一章")).FontSize(13).FontWeight(500).TextColor(onOff(nb.prevID == "", rp.faint, rp.text)).SingleLine()
			})
			if prevBtn.Clicked() && nb.prevID != "" {
				a.fqOpenChapter(rd.sourceID, rd.bookID, nb.prevID, nb.prevOrder)
			}

			tocBtn := ui.ButtonBase(c.Key("fq-toc-back")).Row().Height(36).PaddingX(18).Gap(6).Radius(10).
				Center().FocusRing(false).Border(1, rp.hairline).Label(tl("返回目录")).HandleInput(fqShieldPointer)
			tocBtn.Background(onOff(tocBtn.Hovered(), rp.hover, rp.chrome))
			tocBtn.Children(func() {
				ui.Icon(c, fqIconTOC).Size(13.5, 13.5).TextColor(rp.muted)
				ui.Text(c, tl("返回目录")).FontSize(13).FontWeight(500).TextColor(rp.text).SingleLine()
			})
			if tocBtn.Clicked() {
				a.fqReaderOpenTOC()
			}

			if fqNormSource(rd.sourceID) == fq.BuiltinSourceID {
				cmBtn := ui.ButtonBase(c.Key("fq-end-comments")).Row().Height(36).PaddingX(16).Gap(6).Radius(10).
					Center().FocusRing(false).Border(1, rp.hairline).Label(tl("查看本章评论")).HandleInput(fqShieldPointer)
				cmBtn.Background(onOff(cmBtn.Hovered(), rp.hover, rp.chrome))
				cmBtn.Children(func() {
					ui.Icon(c, fqIconComment).Size(13.5, 13.5).TextColor(rp.muted)
					ui.Text(c, tl("查看本章评论")).FontSize(13).FontWeight(500).TextColor(rp.text).SingleLine()
				})
				if cmBtn.Clicked() {
					rd.comments.open = true
					a.fqReaderSelectCommentScope(fqCommentScopeChapter)
				}
			}
		})
	})
}

func (a *app) fqReaderPageEdgeZones(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, sidePad float32) {
	zoneW := max(float32(44), min(sidePad, 72))
	stepCols := 1
	if a.fqPageModeValue() == fqPageModeDouble {
		stepCols = max(1, rd.dualEffectiveCols())
	}
	canPrev := rd.pageIdx > 0 || nb.prevID != ""
	canNext := rd.pageIdx+stepCols < max(1, rd.totalPages) || nb.nextID != ""
	chromeHidden := a.fqReaderChromeHidden(rd)
	tapTurnOn := a.fqTapTurnValue() != fqTapTurnOff

	renderEdge := func(key, label string, icon *ui.SVG, isLeft bool, delta int) {
		btn := ui.ButtonBase(c.Key(key)).Absolute().Top(0).Bottom(0).Width(zoneW).
			Center().FocusRing(false).Label(tl(label)).Tooltip(tl(label))
		if isLeft {
			btn.Left(0)
		} else {
			btn.Right(0)
		}
		btn.HandleInput(func(ev ui.InputEvent) bool {
			return a.fqHandlePagedWheel(c, rd, ev)
		})
		var bg, bd, fg ui.Color
		switch {
		case btn.Hovered() || btn.Pressed():
			bg = rp.chrome.Alpha(0.92)
			bd = rp.hairline
			fg = rp.strong
		case chromeHidden:
			bg = rp.chrome.Alpha(0.30)
			bd = rp.hairline.Alpha(0.45)
			fg = rp.muted.Alpha(0.48)
		case tapTurnOn:
			bg = rp.chrome.Alpha(0.62)
			bd = rp.hairline.Alpha(0.82)
			fg = rp.muted.Alpha(0.82)
		default:
			bg = rp.chrome.Alpha(0.45)
			bd = rp.hairline.Alpha(0.65)
			fg = rp.muted.Alpha(0.68)
		}
		anim := ui.Animation{Duration: 120 * time.Millisecond}
		bg = btn.AnimateColor("bg", bg, anim)
		bd = btn.AnimateColor("bd", bd, anim)
		fg = btn.AnimateColor("fg", fg, anim)
		btn.Children(func() {
			ui.Box(c.Key("pill")).Size(34, 52).Radius(17).Center().
				Background(bg).Border(1, bd).Children(func() {
				ui.Icon(c, icon).Size(15, 15).TextColor(fg)
			})
		})
		if btn.Clicked() {
			a.fqReaderStepPage(delta)
		}
	}

	if canPrev {
		renderEdge("fq-rd-page-prev", "上一页", iconBack, true, -1)
	}
	if canNext {
		renderEdge("fq-rd-page-next", "下一页", iconNext, false, 1)
	}
}

func (a *app) fqReaderStatusStrip(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, paged bool, leftInset float32) {
	ratio := rd.currentScrollRatio()
	leftProgress := rd.chapterOrderLabel(rd.order, nb.totalChapters)
	pct := max(0, min(100, int(math.Round(ratio*100))))
	if nb.totalChapters > 0 && rd.order > 0 {
		bookRatio := (float64(rd.order-1) + ratio) / float64(nb.totalChapters)
		pct = max(0, min(100, int(math.Round(bookRatio*100))))
	}

	ui.Row(c.Key("fq-reader-status")).Height(fqStatusBarHeight).Padding(0, 18, 0, max(18, leftInset*0.25)).
		Gap(12).AlignItems(ui.Center).Background(rp.chrome).Children(func() {
		// Left: chapter progress + percent
		ui.Row(c).Gap(6).AlignItems(ui.Center).Grow(1).Basis(0).MinWidth(0).Children(func() {
			if leftProgress != "" {
				ui.Text(c, tl(leftProgress)).FontSize(11).TextColor(rp.muted).SingleLine()
				ui.Text(c, "·").FontSize(10).TextColor(rp.faint).SingleLine()
			}
			rawText(c, fqPercentLabels[pct]).FontSize(11).TextColor(rp.faint).SingleLine()
		})

		dual := a.fqPageModeValue() == fqPageModeDouble
		ui.Row(c).Justify(ui.Center).AlignItems(ui.Center).Grow(1).Basis(0).MinWidth(0).Children(func() {
			if rd.chapter != nil {
				switch {
				case dual:
					total := max(1, rd.totalPages)
					cur := max(1, min(total, rd.pageIdx+1))
					if rd.dualEffectiveCols() == 2 && rd.pageIdx+1 < total {
						lbl := fmt.Sprintf("第 %d–%d / %d 页", cur, min(total, cur+1), total)
						ui.Text(c, tl(lbl)).FontSize(11).FontWeight(500).TextColor(rp.muted).SingleLine()
					} else {
						ui.Text(c, tl(rd.pageProgressLabel(cur, total))).FontSize(11).FontWeight(500).TextColor(rp.muted).SingleLine()
					}
				case paged:
					total := max(1, rd.totalPages)
					cur := max(1, min(total, rd.pageIdx+1))
					ui.Text(c, tl(rd.pageProgressLabel(cur, total))).FontSize(11).FontWeight(500).TextColor(rp.muted).SingleLine()
				case rd.chapterWordLabel != "":
					ui.Text(c, tl(rd.chapterWordLabel)).FontSize(11).TextColor(rp.faint).SingleLine()
				}
			}
		})

		ui.Row(c).Gap(6).Justify(ui.End).AlignItems(ui.Center).Grow(1).Basis(0).MinWidth(0).Children(func() {
			if dual && rd.chapter != nil && rd.dualAutoFallback() {
				ui.Row(c.Key("fq-rd-dual-fallback-pill")).Height(19).PaddingX(7).Radius(5).AlignItems(ui.Center).
					Background(rp.accent.Alpha(onOff[float32](rp.dark, 0.14, 0.09))).
					Border(1, rp.accent.Alpha(0.28)).Children(func() {
					ui.Text(c, tl("窄窗自动单页")).FontSize(10).FontWeight(500).TextColor(rp.accent).SingleLine()
				})
			}
			if badge, isRaw := fqSourceBadge(f, rd, rd.chapter); badge != "" {
				ui.Row(c).Height(19).PaddingX(7).Radius(5).AlignItems(ui.Center).
					Background(rp.hover).Border(1, rp.hairline).Children(func() {
					if isRaw {
						rawText(c, badge).FontSize(10).FontWeight(500).TextColor(rp.muted).SingleLine().MaxWidth(120)
					} else {
						ui.Text(c, tl(badge)).FontSize(10).FontWeight(500).TextColor(rp.muted).SingleLine()
					}
				})
			}
		})
	})
}

// --- Typography popover (排版) ---

func (a *app) fqReaderTypoPopover(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, rightInset float32) {
	scrim := ui.ButtonBase(c.Key("fq-rd-typo-scrim")).Absolute().Top(topBarHeight).Left(0).Right(0).Bottom(0).
		ZIndex(45).FocusRing(false).Label(tl("关闭排版"))
	if scrim.Clicked() {
		rd.typoOpen = false
	}

	fontSize := a.fqFontSizeValue()
	linePct := a.fqLineHeightPctValue()
	pageW := a.fqPageWidthValue()
	curTheme := a.fqPaperThemeValue()
	curMode := a.fqPageModeValue()

	_, winH := a.fqRoom(c)
	ui.Scroll(c.Key("fq-rd-typo-pop")).Absolute().Top(topBarHeight+6).Right(rightInset).Width(316).
		MaxHeight(max(120, winH-topBarHeight-16)).Padding(16).Gap(10).Radius(14).ZIndex(50).
		Background(rp.popover).Border(1, rp.hairline).Shadow(0, 14, 34, -8, rp.shadow).Children(func() {
		// Header
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("排版")).FontSize(14).FontWeight(700).TextColor(rp.strong)
			ui.Spacer(c)
			reset := ui.ButtonBase(c.Key("fq-rd-typo-reset")).Height(24).PaddingX(8).Radius(6).Center().
				FocusRing(false).Label(tl("恢复默认"))
			if reset.Hovered() {
				reset.Background(rp.hover)
			}
			reset.Children(func() {
				ui.Text(c, tl("恢复默认")).FontSize(11.5).TextColor(rp.muted).SingleLine()
			})
			if reset.Clicked() {
				a.fqReaderFont, a.fqPageAnimation = "", ""
				a.fqPaperTheme = fqDefaultPaperTheme
				a.fqFontSize = fqDefaultFontSize
				a.fqLineHeightPct = fqDefaultLineHeightPct
				a.fqPageWidth = fqDefaultPageWidth
				rd.noIndent = false
				a.fqSetParaBubblesOff(false)
				a.fqSetCommentsLayout(fqDefaultCommentsLayout)
				a.fqSetSpineStyle(fqDefaultSpineStyle)
			}
		})

		choose := func(key, title, current string, choices []fqChoice, pick func(string)) {
			ui.Row(c.Key("fq-rd-" + key)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(title)).FontSize(12.5).TextColor(rp.text)
				ui.Spacer(c)
				ui.Row(c).Padding(2).Gap(2).Radius(9).Background(rp.chrome).Border(1, rp.hairline).Children(func() {
					for _, option := range choices {
						active := current == option.value
						b := ui.ButtonBase(c.Key(key + ":" + option.value)).Height(26).PaddingX(onOff[float32](uiEnglish.Load(), 7, 9)).Radius(7).Center().
							FocusRing(false).AccessSelected(active).Label(tl(option.label))
						if active {
							b.Background(rp.accent)
						} else if b.Hovered() {
							b.Background(rp.hover)
						}
						b.Children(func() {
							ui.Text(c, tl(option.label)).FontSize(11.5).FontWeight(onOff(active, 600, 500)).
								TextColor(onOff(active, white, rp.muted)).SingleLine()
						})
						if b.Clicked() && !active {
							pick(option.value)
						}
					}
				})
			})
		}
		choose("font", "正文字体", a.fqReaderFont, fqReaderFonts, func(v string) { a.fqReaderFont = v })

		// Font size stepper (13..32)
		fqReaderStepperRow(c, rp, "font", "字号", fmt.Sprintf("%dpx", fontSize),
			fontSize <= fqMinFontSize, fontSize >= fqMaxFontSize,
			"缩小字号", "增大字号",
			func() { a.fqFontSize = clampFQFontSize(fontSize - fqFontStep) },
			func() { a.fqFontSize = clampFQFontSize(fontSize + fqFontStep) },
		)

		// Line height stepper (1.30..2.40)
		fqReaderStepperRow(c, rp, "line", "行距", fmt.Sprintf("%.2f", float64(linePct)/100),
			linePct <= fqMinLineHeightPct, linePct >= fqMaxLineHeightPct,
			"减小行距", "增大行距",
			func() { a.fqLineHeightPct = clampFQLineHeightPct(linePct - fqLineHeightStepPct) },
			func() { a.fqLineHeightPct = clampFQLineHeightPct(linePct + fqLineHeightStepPct) },
		)

		// Page width stepper (520..1800)
		fqReaderStepperRow(c, rp, "width", "版心宽度", fmt.Sprintf("%dpx", pageW),
			pageW <= fqMinPageWidth, pageW >= fqMaxPageWidth,
			"收窄版心", "加宽版心",
			func() { a.fqPageWidth = clampFQPageWidth(pageW - fqPageWidthStep) },
			func() { a.fqPageWidth = clampFQPageWidth(pageW + fqPageWidthStep) },
		)

		// First-line indent (2em)
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("首行缩进")).FontSize(12.5).TextColor(rp.text)
			ui.Spacer(c)
			indentOn := !rd.noIndent
			btn := ui.ButtonBase(c.Key("fq-rd-indent-toggle")).Row().Height(28).PaddingX(11).Gap(6).Radius(8).
				AlignItems(ui.Center).FocusRing(false).AccessSelected(indentOn).Label(tl("开关首行缩进"))
			if indentOn {
				btn.Background(rp.accent.Alpha(0.14)).Border(1, rp.accent.Alpha(0.45))
			} else {
				btn.Background(onOff(btn.Hovered(), rp.hover, rp.chrome)).Border(1, rp.hairline)
			}
			btn.Children(func() {
				ui.Text(c, tl(onOff(indentOn, "已开启", "已关闭"))).FontSize(11.5).FontWeight(onOff(indentOn, 600, 500)).
					TextColor(onOff(indentOn, rp.accent, rp.muted)).SingleLine()
			})
			if btn.Clicked() {
				rd.noIndent = !rd.noIndent
			}
		})

		a.fqReaderParaBubbleToggleRow(c, a.fq, rp)
		a.fqReaderCommentsLayoutRow(c, rp)

		ui.Box(c).Height(1).Background(rp.hairline)

		// 5 Paper theme swatches
		ui.Column(c).Gap(8).Children(func() {
			ui.Text(c, tl("纸张主题")).FontSize(12.5).TextColor(rp.text)
			ui.Row(c).Gap(8).Justify(ui.SpaceBetween).Children(func() {
				for _, sw := range fqReaderThemeSwatches {
					active := curTheme == sw.value
					fill := sw.swatch
					ink := sw.ink
					if sw.value == "follow" {
						fill = pal.bg
						ink = pal.strong
					}
					item := ui.ButtonBase(c.Key("fq-rd-theme:"+sw.value)).Column().Gap(4).Center().
						Grow(1).Basis(0).Padding(4, 0).Radius(8).FocusRing(false).AccessSelected(active).
						Label(tl(sw.label))
					if item.Hovered() && !active {
						item.Background(rp.hover)
					}
					item.Children(func() {
						ring := ui.Box(c).Size(34, 34).Radius(17).Center().Background(fill)
						if active {
							ring.Border(2, rp.accent)
						} else {
							ring.Border(1, rp.hairline)
						}
						ring.Children(func() {
							if active {
								ui.Icon(c, iconCheck).Size(14, 14).TextColor(rp.accent)
							} else {
								ui.Text(c, "Aa").FontSize(10).FontWeight(600).TextColor(ink.Alpha(0.75))
							}
						})
						ui.Text(c, tl(sw.label)).FontSize(10.5).FontWeight(onOff(active, 600, 400)).
							TextColor(onOff(active, rp.accent, rp.muted)).SingleLine()
					})
					if item.Clicked() {
						a.fqPaperTheme = sw.value
					}
				}
			})
		})

		choose("mode", "翻页模式", curMode, fqPageModes, a.fqReaderSetPageMode)
		if curMode == fqPageModeDouble {
			choose("spine", "双页书脊中缝", a.fqSpineStyleValue(), fqSpineStyles, a.fqSetSpineStyle)
		}
		if isFQPagedMode(curMode) {
			choose("animation", "翻页动画", a.fqPageAnimation, fqPageAnimations, func(v string) { a.fqPageAnimation = v })
			choose("tapturn", "点击翻页", a.fqTapTurnValue(), fqTapTurnModes, a.fqSetTapTurn)
		}
		a.fqReaderCloudAutoSyncRow(c, a.fq, rp)
	})
}

func fqReaderStepperRow(c *ui.Context, rp fqReaderPalette, id, title, value string, atMin, atMax bool, decLabel, incLabel string, onDec, onInc func()) {
	ui.Row(c.Key("fq-rd-step:" + id)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl(title)).FontSize(12.5).TextColor(rp.text)
		ui.Spacer(c)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			dec := ui.ButtonBase(c.Key("fq-rd-dec:"+id)).Size(30, 28).Radius(8).Center().
				FocusRing(false).Border(1, rp.hairline).Disabled(atMin).Label(tl(decLabel))
			dec.Background(onOff(dec.Hovered() && !atMin, rp.hover, rp.chrome))
			dec.Children(func() {
				ui.Icon(c, fqIconMin).Size(12, 12).TextColor(onOff(atMin, rp.faint, rp.text))
			})
			if dec.Clicked() && !atMin {
				onDec()
			}

			ui.Box(c).Width(56).Center().Children(func() {
				ui.Text(c, rawStr(value)).FontSize(12.5).FontWeight(600).TextColor(rp.strong).SingleLine()
			})

			inc := ui.ButtonBase(c.Key("fq-rd-inc:"+id)).Size(30, 28).Radius(8).Center().
				FocusRing(false).Border(1, rp.hairline).Disabled(atMax).Label(tl(incLabel))
			inc.Background(onOff(inc.Hovered() && !atMax, rp.hover, rp.chrome))
			inc.Children(func() {
				ui.Icon(c, fqIconPlus).Size(12, 12).TextColor(onOff(atMax, rp.faint, rp.text))
			})
			if inc.Clicked() && !atMax {
				onInc()
			}
		})
	})
}

// --- Slide-over TOC drawer (目录) ---

func (a *app) fqReaderTOCDrawer(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW float32) {
	scrim := ui.ButtonBase(c.Key("fq-rd-toc-scrim")).Absolute().Top(topBarHeight).Left(0).Right(0).Bottom(0).
		Background(rp.scrim).ZIndex(45).FocusRing(false).Label(tl("收起目录"))
	if scrim.Clicked() {
		rd.tocOpen = false
	}

	drawerW := min(float32(360), max(260, winW-48))
	toc := fqReaderActiveTOC(f, rd)
	maxRead := rd.maxReadOrder
	if rd.order > maxRead {
		maxRead = rd.order
	}
	if rd.bookID != "" {
		if si, ok := f.shelfLookup(rd.sourceID, rd.bookID); ok && si.LastOrder > maxRead {
			maxRead = si.LastOrder
		}
	}

	ui.Column(c.Key("fq-rd-toc-drawer")).Absolute().Top(topBarHeight).Bottom(0).Left(0).Width(drawerW).
		Background(rp.popover).Border(1, rp.hairline).Shadow(10, 0, 32, -8, rp.shadow).ZIndex(50).Children(func() {
		// Header
		ui.Row(c).Padding(14, 14, 10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("目录")).FontSize(15).FontWeight(700).TextColor(rp.strong)
			if toc != nil && len(toc.chapters) > 0 {
				cnt := fmt.Sprintf("共 %d 章", len(toc.chapters))
				if len(toc.volumes) > 1 {
					cnt = fmt.Sprintf("%d 卷 · %d 章", len(toc.volumes), len(toc.chapters))
				}
				ui.Text(c, tl(cnt)).FontSize(11.5).TextColor(rp.faint).SingleLine()
			}
			ui.Spacer(c)
			if fqReaderIconBtn(c.Key("fq-rd-toc-close"), rp, iconClose, 13, false, "关闭").Clicked() {
				rd.tocOpen = false
			}
		})

		// Sub-toolbar: 定位当前, 正序/倒序, 刷新目录
		ui.Row(c).Padding(0, 14, 10, 14).Gap(6).AlignItems(ui.Center).Children(func() {
			if toc != nil && len(toc.chapters) > 0 {
				loc := ui.ButtonBase(c.Key("fq-rd-toc-locate")).Row().Height(26).PaddingX(9).Gap(4).Radius(7).
					AlignItems(ui.Center).FocusRing(false).Border(1, rp.hairline).Label(tl("定位当前"))
				loc.Background(onOff(loc.Hovered(), rp.hover, rp.chrome))
				loc.Children(func() {
					ui.Icon(c, fqIconLoc).Size(11.5, 11.5).TextColor(rp.accent)
					ui.Text(c, tl("定位当前")).FontSize(11.5).FontWeight(500).TextColor(rp.text).SingleLine()
				})
				if loc.Clicked() {
					rd.locateCurrentInTOC(toc)
				}

				orderLbl := onOff(toc.reverse, "倒序", "正序")
				rev := ui.ButtonBase(c.Key("fq-rd-toc-rev")).Row().Height(26).PaddingX(9).Gap(4).Radius(7).
					AlignItems(ui.Center).FocusRing(false).Border(1, rp.hairline).Label(tl(orderLbl))
				rev.Background(onOff(rev.Hovered(), rp.hover, rp.chrome))
				rev.Children(func() {
					ui.Icon(c, fqIconSort).Size(11.5, 11.5).TextColor(onOff(toc.reverse, rp.accent, rp.muted))
					ui.Text(c, tl(orderLbl)).FontSize(11.5).FontWeight(500).TextColor(onOff(toc.reverse, rp.accent, rp.text)).SingleLine()
				})
				if rev.Clicked() {
					toc.toggleReverse()
				}
			}
			ui.Spacer(c)
			if refreshIconButton(c.Key("fq-rd-toc-ref"), 12.5, rp.muted, "刷新目录").Clicked() {
				a.fqReaderEnsureTOC(true)
			}
		})
		ui.Box(c).Height(1).Background(rp.hairline)

		switch {
		case toc == nil || (toc.dirLoading && len(toc.tocRows) == 0):
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, tl("正在加载目录…")).FontSize(12.5).TextColor(rp.muted)
			})
		case toc.dirErr != "" && len(toc.tocRows) == 0:
			ui.Column(c).Grow(1).Center().Padding(20).Gap(10).Children(func() {
				rawText(c, toc.dirErr).FontSize(12).TextColor(rp.muted).TextAlign(ui.Center).MaxLines(3)
				if fqReaderSmallBtn(c.Key("fq-rd-toc-retry"), rp, "重试", true).Clicked() {
					a.fqReaderEnsureTOC(true)
				}
			})
		case len(toc.tocRows) == 0:
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, tl("暂无目录信息")).FontSize(12.5).TextColor(rp.faint)
			})
		default:
			tocRows := toc.tocRows
			toc.tocList.KeepOffset = true
			toc.tocList.Key = func(i int) any {
				r := tocRows[i]
				if r.isVolume {
					return fmt.Sprintf("rvol:%d", r.volIdx)
				}
				return "rch:" + r.chapter.ItemID
			}
			ui.List(c.Key("fq-rd-toc-list:"+fqBookKey(rd.sourceID, rd.bookID)), &toc.tocList, len(tocRows), func(i int) {
				r := tocRows[i]
				if r.isVolume {
					ui.Box(c).Padding(4, 10, 2, 10).Children(func() {
						vb := ui.ButtonBase(c.Key(fmt.Sprintf("rv:%d", r.volIdx))).Row().Height(32).PaddingX(10).Gap(6).
							Radius(7).AlignItems(ui.Center).FocusRing(false)
						if r.volName != "" {
							vb.Label(rawStr(r.volName))
						} else {
							vb.Label(tl("正文"))
						}
						vb.Background(onOff(vb.Hovered(), rp.press, rp.chrome))
						vb.Children(func() {
							ui.Icon(c, onOff(r.volExpanded, iconChevronDown, iconNext)).Size(11.5, 11.5).TextColor(rp.muted)
							if r.volName != "" {
								rawText(c, r.volName).FontSize(12.5).FontWeight(600).TextColor(rp.strong).
									SingleLine().Grow(1).Shrink(1).MinWidth(0)
							} else {
								ui.Text(c, tl("正文")).FontSize(12.5).FontWeight(600).TextColor(rp.strong).
									SingleLine().Grow(1).Shrink(1).MinWidth(0)
							}
							ui.Text(c, tl(fmt.Sprintf("%d 章", r.volCount))).FontSize(10.5).TextColor(rp.faint).SingleLine()
						})
						if vb.Clicked() {
							toc.toggleVolume(r.volIdx)
						}
					})
					return
				}
				ch := r.chapter
				isCurrent := ch.ItemID == rd.itemID
				isRead := !isCurrent && maxRead > 0 && r.order > 0 && r.order < maxRead
				isLocked := ch.Locked || ch.NeedPay > 0
				ui.Box(c).Padding(1, 10, 1, 10).Children(func() {
					cb := ui.ButtonBase(c.Key("rc:"+ch.ItemID)).Row().Height(36).Padding(0, 10, 0, 14).Gap(8).
						Radius(7).AlignItems(ui.Center).FocusRing(false).Label(rawStr(fqFirstNonEmpty(ch.Title, ch.ItemID)))
					switch {
					case isCurrent:
						cb.Background(rp.accent.Alpha(onOff[float32](cb.Hovered(), 0.20, 0.13)))
					case cb.Hovered():
						cb.Background(rp.hover)
					}
					cb.Children(func() {
						if isCurrent {
							ui.Box(c).Size(5, 5).Radius(2.5).Background(rp.accent).Shrink(0)
						}
						titleColor := rp.text
						switch {
						case isCurrent:
							titleColor = rp.accent
						case isRead:
							titleColor = rp.muted
						}
						rawText(c, fqFirstNonEmpty(ch.Title, ch.ItemID)).FontSize(12.5).
							FontWeight(onOff(isCurrent, 600, 400)).TextColor(titleColor).
							SingleLine().Grow(1).Shrink(1).MinWidth(0)
						if isLocked {
							ui.Icon(c, fqIconLock).Size(11, 11).TextColor(rp.faint).Shrink(0)
						}
					})
					if cb.Clicked() {
						rd.tocOpen = false
						a.fqOpenChapter(rd.sourceID, rd.bookID, ch.ItemID, r.order)
					}
				})
			}).Grow(1)
		}
	})
}

// --- In-chapter & cached-book search floating bar (查找, ⌘F / Ctrl+F) ---

func (a *app) fqReaderSearchBar(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW, winH, rightInset float32, paged bool) {
	barW := min(float32(412), max(280, winW-24))

	ui.Column(c.Key("fq-rd-search-bar")).Absolute().Top(topBarHeight+8).Right(rightInset).Width(barW).
		Padding(10, 12).Gap(8).Radius(12).ZIndex(55).
		Background(rp.popover).Border(1, rp.hairline).Shadow(0, 12, 30, -6, rp.shadow).Children(func() {
		// Scope toggle row: 本章 / 已缓存全书 + close
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Padding(2).Gap(2).Radius(7).Background(rp.chrome).Border(1, rp.hairline).Children(func() {
				scopes := []struct {
					book  bool
					label string
				}{
					{false, "本章"},
					{true, "已缓存全书"},
				}
				for _, sc := range scopes {
					active := rd.searchBookMode == sc.book
					sb := ui.ButtonBase(c.Key(fmt.Sprintf("fq-rd-sc:%v", sc.book))).Height(22).PaddingX(10).Radius(5).
						Center().FocusRing(false).AccessSelected(active).Label(tl(sc.label))
					if active {
						sb.Background(rp.accent)
					} else if sb.Hovered() {
						sb.Background(rp.hover)
					}
					sb.Children(func() {
						ui.Text(c, tl(sc.label)).FontSize(11).FontWeight(onOff(active, 600, 500)).
							TextColor(onOff(active, white, rp.muted)).SingleLine()
					})
					if sb.Clicked() && rd.searchBookMode != sc.book {
						rd.searchBookMode = sc.book
						if sc.book {
							rd.ensureCachedBookHits(f.svc)
						} else {
							rd.ensureChapterMatches()
						}
					}
				}
			})
			ui.Spacer(c)
			qTrim := strings.TrimSpace(rd.searchQuery)
			if qTrim != "" {
				if rd.searchBookMode {
					ui.Text(c, tl(fmt.Sprintf("%d 条结果", len(rd.bookHits)))).FontSize(11).TextColor(rp.muted).SingleLine()
				} else if rd.chapter != nil && !rd.chapter.FontUnmapped {
					cnt := "0 / 0"
					if len(rd.matches) > 0 {
						cnt = fmt.Sprintf("%d / %d", rd.matchIdx+1, len(rd.matches))
					}
					ui.Text(c, rawStr(cnt)).FontSize(11).FontWeight(600).
						TextColor(onOff(len(rd.matches) > 0, rp.strong, rp.faint)).SingleLine()
				}
			}
			if fqReaderIconBtn(c.Key("fq-rd-search-x"), rp, iconClose, 12, false, "关闭查找").Clicked() {
				rd.searchOpen = false
				rd.searchBox.CancelFocus()
			}
		})

		// Input row + prev/next controls
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			focused := c.Focused(rd.searchBox)
			placeholder := onOff(rd.searchBookMode, "查找已缓存章节…", "查找正文…")
			ui.Row(c).Height(32).Padding(0, 6, 0, 10).Gap(6).Radius(8).AlignItems(ui.Center).
				Grow(1).MinWidth(0).Background(rp.chrome).
				Border(1, onOff(focused, rp.accent.Alpha(0.65), rp.hairline)).Children(func() {
				ui.Icon(c, iconSearch).Size(13, 13).TextColor(rp.faint).Shrink(0)
				in := ui.TextInputBase(c.Key("fq-rd-search-in"), &rd.searchQuery).Bind(&rd.searchBox).
					Grow(1).MinWidth(0).FontSize(12.5).TextColor(rp.text).PlaceholderColor(rp.faint).
					CaretColor(rp.accent).SelectionColor(rp.accent.Alpha(0.32)).
					Placeholder(tl(placeholder)).Label(tl("查找章节内容…")).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key != ui.KeyEnter {
							return false
						}
						rd.searchQuery = k.Text()
						if rd.searchBookMode {
							rd.ensureCachedBookHits(f.svc)
							if len(rd.bookHits) > 0 {
								a.fqReaderJumpCachedHit(rd.bookHits[0])
							}
							return true
						}
						if k.Mods&ui.Shift != 0 {
							rd.stepMatch(-1, paged)
						} else {
							rd.stepMatch(1, paged)
						}
						return true
					})
				if rd.searchFocusPending {
					rd.searchFocusPending = false
					rd.searchBox.RequestFocus(c)
					if rd.searchQuery != "" {
						rd.searchBox.SelectAll(c)
					}
				}
				if in.Changed() {
					if rd.searchBookMode {
						rd.ensureCachedBookHits(f.svc)
					} else {
						rd.ensureChapterMatches()
						if len(rd.matches) > 0 {
							rd.jumpToMatch(rd.matches[0], paged)
						}
					}
				}
				if rd.searchQuery != "" {
					clr := ui.ButtonBase(c.Key("fq-rd-search-clr")).Size(20, 20).Radius(10).Center().
						FocusRing(false).Label(tl("清空查找"))
					if clr.Hovered() {
						clr.Background(rp.hover)
					}
					clr.Children(func() {
						ui.Icon(c, iconClose).Size(10, 10).TextColor(rp.muted)
					})
					if clr.Clicked() {
						rd.searchQuery = ""
						rd.ensureChapterMatches()
						rd.ensureCachedBookHits(f.svc)
					}
				}
			})

			if !rd.searchBookMode {
				hasHits := len(rd.matches) > 0
				prev := ui.ButtonBase(c.Key("fq-rd-match-prev")).Size(30, 30).Radius(7).Center().
					FocusRing(false).Border(1, rp.hairline).Disabled(!hasHits).
					Label(tl("上一处匹配")).Tooltip(tl("上一处匹配"))
				prev.Background(onOff(prev.Hovered() && hasHits, rp.hover, rp.chrome))
				prev.Children(func() {
					ui.Icon(c, iconChevronDown).Size(12.5, 12.5).Rotate(180).TextColor(onOff(hasHits, rp.text, rp.faint))
				})
				if prev.Clicked() && hasHits {
					rd.stepMatch(-1, paged)
				}

				next := ui.ButtonBase(c.Key("fq-rd-match-next")).Size(30, 30).Radius(7).Center().
					FocusRing(false).Border(1, rp.hairline).Disabled(!hasHits).
					Label(tl("下一处匹配")).Tooltip(tl("下一处匹配"))
				next.Background(onOff(next.Hovered() && hasHits, rp.hover, rp.chrome))
				next.Children(func() {
					ui.Icon(c, iconChevronDown).Size(12.5, 12.5).TextColor(onOff(hasHits, rp.text, rp.faint))
				})
				if next.Clicked() && hasHits {
					rd.stepMatch(1, paged)
				}
			}
		})

		// Unmapped font note for in-chapter search
		if !rd.searchBookMode && rd.chapter != nil && rd.chapter.FontUnmapped {
			ui.Text(c, tl("当前字体未映射，本章查找暂不可用")).FontSize(11).TextColor(rp.muted)
		}

		// Cached-book search hit list
		if rd.searchBookMode && strings.TrimSpace(rd.searchQuery) != "" {
			switch {
			case rd.bookHitsErr != "":
				rawText(c, rd.bookHitsErr).FontSize(11.5).TextColor(rp.muted).MaxLines(2)
			case len(rd.bookHits) == 0:
				ui.Box(c).Padding(12, 0).Center().Children(func() {
					ui.Text(c, tl("无匹配结果")).FontSize(12).TextColor(rp.faint)
				})
			default:
				maxH := min(float32(320), max(120, winH-topBarHeight-140))
				ui.Box(c).Height(1).Background(rp.hairline)
				ui.Scroll(c.Key("fq-rd-bhits")).MaxHeight(maxH).TrackScroll(&rd.bookHitsScroll).Gap(4).Children(func() {
					for i, hit := range rd.bookHits {
						row := ui.ButtonBase(c.Key(fmt.Sprintf("bh:%d:%s:%d", i, hit.ItemID, hit.ParagraphIndex))).
							Column().AlignItems(ui.Stretch).Padding(7, 8).Gap(3).Radius(8).
							FocusRing(false).Label(rawStr(fqFirstNonEmpty(hit.ChapterTitle, hit.ItemID)))
						row.Background(onOff(row.Hovered(), rp.hover, ui.Transparent))
						row.Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								rawText(c, fqFirstNonEmpty(hit.ChapterTitle, hit.ItemID)).FontSize(11.5).FontWeight(600).
									TextColor(onOff(hit.ItemID == rd.itemID, rp.accent, rp.strong)).
									SingleLine().Grow(1).Shrink(1).MinWidth(0)
								ui.Text(c, tl(fmt.Sprintf("第 %d 段", hit.ParagraphIndex+1))).FontSize(10).TextColor(rp.faint).SingleLine()
							})
							snipSpans := fqSnippetHighlightSpans(hit.Snippet, rd.searchQuery, rp)
							if len(snipSpans) > 0 {
								rawRichText(c, snipSpans...).FontSize(11.5).LineHeight(1.4).TextColor(rp.muted).
									MaxLines(2).Label(rawStr(hit.Snippet))
							} else {
								rawText(c, hit.Snippet).FontSize(11.5).LineHeight(1.4).TextColor(rp.muted).MaxLines(2)
							}
						})
						if row.Clicked() {
							a.fqReaderJumpCachedHit(hit)
						}
					}
				})
			}
		}
	})
}

func fqSnippetHighlightSpans(snippet, query string, rp fqReaderPalette) []ui.Span {
	found := fqFindMatches(snippet, query)
	if len(found) == 0 {
		return nil
	}
	spans := make([]ui.Span, 0, len(found)*2+1)
	cursor := 0
	for _, sp := range found {
		if sp.start > cursor {
			spans = append(spans, ui.Span{Text: snippet[cursor:sp.start]})
		}
		spans = append(spans, ui.Span{Text: snippet[sp.start:sp.end], Background: rp.matchBg, Color: rp.strong, Radius: 2})
		cursor = sp.end
	}
	if cursor < len(snippet) {
		spans = append(spans, ui.Span{Text: snippet[cursor:]})
	}
	return spans
}

// --- Slide-over bookmarks drawer (书签) ---

func (a *app) fqReaderBookmarksDrawer(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW float32) {
	scrim := ui.ButtonBase(c.Key("fq-rd-bm-scrim")).Absolute().Top(topBarHeight).Left(0).Right(0).Bottom(0).
		Background(rp.scrim).ZIndex(45).FocusRing(false).Label(tl("收起书签"))
	if scrim.Clicked() {
		rd.bookmarksOpen = false
		rd.bmNoteBox.CancelFocus()
	}

	drawerW := min(float32(360), max(260, winW-48))
	curPara := rd.currentParagraphIndex()
	now := c.Now()
	if now.IsZero() {
		now = time.Now()
	}

	ui.Column(c.Key("fq-rd-bm-drawer")).Absolute().Top(topBarHeight).Bottom(0).Right(0).Width(drawerW).
		Background(rp.popover).Border(1, rp.hairline).Shadow(-10, 0, 32, -8, rp.shadow).ZIndex(50).Children(func() {
		// Header
		ui.Row(c).Padding(14, 14, 10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("书签")).FontSize(15).FontWeight(700).TextColor(rp.strong)
			if len(rd.bookmarks) > 0 {
				ui.Text(c, tl(fmt.Sprintf("共 %d 条", len(rd.bookmarks)))).FontSize(11.5).TextColor(rp.faint).SingleLine()
			}
			ui.Spacer(c)
			if fqReaderIconBtn(c.Key("fq-rd-bm-close"), rp, iconClose, 13, false, "关闭").Clicked() {
				rd.bookmarksOpen = false
				rd.bmNoteBox.CancelFocus()
			}
		})

		// Quick add composer card for current paragraph
		if rd.chapter != nil && rd.bookID != "" {
			excerpt := fqFirstNonEmpty(rd.paragraphExcerpt(curPara), rd.chapter.Title)
			ui.Column(c.Key("fq-rd-bm-add-card")).Margin(0, 12, 12, 12).Padding(12).Gap(8).Radius(10).
				Background(rp.chrome).Border(1, rp.hairline).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, fqIconBM).Size(12.5, 12.5).TextColor(rp.accent)
					ui.Text(c, tl(fmt.Sprintf("第 %d 段", curPara+1))).FontSize(11).FontWeight(600).TextColor(rp.accent).SingleLine()
					if rd.chapter.Title != "" {
						rawText(c, rd.chapter.Title).FontSize(11).TextColor(rp.muted).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					}
				})
				if excerpt != "" {
					rawText(c, excerpt).FontSize(12).LineHeight(1.42).TextColor(rp.text).MaxLines(2)
				}
				focused := c.Focused(rd.bmNoteBox)
				ui.Row(c).Height(30).PaddingX(9).Radius(7).AlignItems(ui.Center).
					Background(rp.popover).Border(1, onOff(focused, rp.accent.Alpha(0.6), rp.hairline)).Children(func() {
					noteIn := ui.TextInputBase(c.Key("fq-rd-bm-note"), &rd.bmNote).Bind(&rd.bmNoteBox).
						Grow(1).MinWidth(0).FontSize(12).TextColor(rp.text).PlaceholderColor(rp.faint).
						CaretColor(rp.accent).SelectionColor(rp.accent.Alpha(0.32)).
						Placeholder(tl("添加备注（可选）")).Label(tl("添加备注（可选）"))
					if noteIn.Submitted() && !noteIn.Composing() {
						if a.fqReaderAddBookmark(curPara, rd.bmNote) {
							rd.bmNote = ""
						}
					}
				})
				if fqReaderPrimaryBtn(c.Key("fq-rd-bm-add"), rp, fqIconPlus, "添加书签").Clicked() {
					if a.fqReaderAddBookmark(curPara, rd.bmNote) {
						rd.bmNote = ""
					}
				}
			})
		}

		ui.Box(c).Height(1).Background(rp.hairline)

		if len(rd.bookmarks) == 0 {
			ui.Column(c.Key("fq-rd-bm-empty")).Grow(1).Center().Gap(8).Padding(24).Children(func() {
				ui.Icon(c, fqIconBM).Size(24, 24).TextColor(rp.faint)
				ui.Text(c, tl("还没有书签")).FontSize(13.5).FontWeight(600).TextColor(rp.muted)
				ui.Text(c, tl("点击上方按钮保存当前段落")).FontSize(11.5).TextColor(rp.faint).TextAlign(ui.Center)
			})
			return
		}

		ui.Scroll(c.Key("fq-rd-bm-list")).Grow(1).TrackScroll(&rd.bmScroll).Padding(10, 12, 20, 12).Gap(8).Children(func() {
			for _, bm := range rd.bookmarks {
				bm := bm
				isHere := bm.ItemID == rd.itemID
				card := ui.Row(c.Key("fq-bm:"+bm.ID)).Padding(10, 10, 10, 12).Gap(8).Radius(10).
					AlignItems(ui.Start).Background(rp.chrome).
					Border(1, onOff(isHere, rp.accent.Alpha(0.32), rp.hairline))
				card.Children(func() {
					jump := ui.ButtonBase(c.Key("j")).Column().AlignItems(ui.Stretch).Gap(4).
						Grow(1).Shrink(1).MinWidth(0).FocusRing(false).
						Label(rawStr(fqFirstNonEmpty(bm.Snippet, bm.ChapterTitle, bm.ItemID)))
					jump.Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							rawText(c, fqFirstNonEmpty(bm.ChapterTitle, bm.ItemID)).FontSize(12).FontWeight(600).
								TextColor(onOff(isHere, rp.accent, rp.strong)).SingleLine().Grow(1).Shrink(1).MinWidth(0)
							ui.Text(c, tl(fmt.Sprintf("第 %d 段", bm.ParagraphIndex+1))).FontSize(10.5).TextColor(rp.faint).SingleLine()
						})
						if bm.Snippet != "" {
							rawText(c, bm.Snippet).FontSize(12).LineHeight(1.42).TextColor(rp.text).MaxLines(2)
						}
						if strings.TrimSpace(bm.Note) != "" {
							ui.Row(c).Gap(6).AlignItems(ui.Stretch).Children(func() {
								ui.Box(c).Width(2).Radius(1).Background(rp.accent.Alpha(0.6))
								rawText(c, bm.Note).FontSize(11.5).LineHeight(1.38).TextColor(rp.muted).
									MaxLines(2).Grow(1).Shrink(1).MinWidth(0)
							})
						}
						if !bm.CreatedAt.IsZero() {
							if when := ago(bm.CreatedAt, now); when != "" {
								ui.Text(c, tl(when)).FontSize(10).TextColor(rp.faint).SingleLine()
							}
						}
					})
					if jump.Clicked() {
						a.fqReaderJumpBookmark(bm)
					}

					del := ui.ButtonBase(c.Key("d")).Size(26, 26).Radius(7).Center().Shrink(0).
						FocusRing(false).Label(tl("删除书签")).Tooltip(tl("删除书签"))
					if del.Hovered() {
						del.Background(rp.hover)
					}
					del.Children(func() {
						ui.Icon(c, iconTrash).Size(12.5, 12.5).TextColor(onOff(del.Hovered(), rp.accent, rp.faint))
					})
					if del.Clicked() {
						a.fqReaderDeleteBookmark(bm.ID)
					}
				})
			}
		})
	})
}

func (a *app) fqReaderErrorCard(c *ui.Context, rp fqReaderPalette, msg string, onRetry func()) {
	ui.Row(c.Key("fq-rd-err-card")).Padding(12, 16).Gap(12).Radius(12).AlignItems(ui.Center).MaxWidth(520).
		Background(rp.chrome).Border(1, rp.hairline).Children(func() {
		rawText(c, msg).FontSize(12.5).TextColor(rp.muted).Grow(1).Shrink(1).MinWidth(0).MaxLines(3)
		if onRetry != nil {
			if fqReaderSmallBtn(c.Key("fq-rd-err-retry"), rp, "重试", true).Clicked() {
				onRetry()
			}
		}
	})
}

// --- Local themed button primitives ---

func fqReaderIconBtn(c *ui.Context, rp fqReaderPalette, icon *ui.SVG, size float32, active bool, label string) ui.Element {
	b := ui.ButtonBase(c).Size(30, 30).Radius(8).Center().FocusRing(false).
		AccessSelected(active).Label(tl(label)).Tooltip(tl(label))
	switch {
	case active:
		b.Background(rp.accent.Alpha(0.14))
	case b.Hovered():
		b.Background(rp.hover)
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(size, size).TextColor(onOff(active, rp.accent, onOff(b.Hovered(), rp.strong, rp.muted)))
	})
	return b
}

func fqReaderBarBtn(c *ui.Context, rp fqReaderPalette, icon *ui.SVG, label string, active, compact bool) ui.Element {
	b := ui.ButtonBase(c).Row().Height(30).Radius(8).Center().FocusRing(false).
		AccessSelected(active).Label(tl(label)).Tooltip(tl(label))
	if compact {
		b.Width(30)
	} else {
		b.PaddingX(10).Gap(5)
	}
	switch {
	case active:
		b.Background(rp.accent.Alpha(0.14)).Border(1, rp.accent.Alpha(0.36))
	case b.Hovered():
		b.Background(rp.hover).Border(1, rp.hairline)
	default:
		b.Border(1, ui.Transparent)
	}
	tc := onOff(active, rp.accent, onOff(b.Hovered(), rp.strong, rp.text))
	b.Children(func() {
		ui.Icon(c, icon).Size(13.5, 13.5).TextColor(tc)
		if !compact {
			ui.Text(c, tl(label)).FontSize(12).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
		}
	})
	return b
}

func fqReaderPrimaryBtn(c *ui.Context, rp fqReaderPalette, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c).Row().Height(32).PaddingX(14).Gap(6).Radius(9).Center().
		FocusRing(false).Background(rp.accent).Label(tl(label))
	if b.Hovered() {
		b.Opacity(0.92)
	}
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13).TextColor(white)
		}
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(600).TextColor(white).SingleLine()
	})
	return b
}

func fqReaderOutlineBtn(c *ui.Context, rp fqReaderPalette, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c).Row().Height(32).PaddingX(13).Gap(6).Radius(9).Center().
		FocusRing(false).Border(1, rp.hairline).Label(tl(label))
	b.Background(onOff(b.Hovered(), rp.hover, rp.popover))
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13).TextColor(rp.muted)
		}
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(500).TextColor(rp.text).SingleLine()
	})
	return b
}

func fqReaderSmallBtn(c *ui.Context, rp fqReaderPalette, label string, accent bool) ui.Element {
	b := ui.ButtonBase(c).Height(26).PaddingX(10).Radius(7).Center().FocusRing(false).Label(tl(label))
	if accent {
		b.Background(rp.accent)
		if b.Hovered() {
			b.Opacity(0.92)
		}
	} else {
		b.Background(onOff(b.Hovered(), rp.hover, rp.popover)).Border(1, rp.hairline)
	}
	b.Children(func() {
		ui.Text(c, tl(label)).FontSize(11.5).FontWeight(onOff(accent, 600, 500)).
			TextColor(onOff(accent, white, rp.text)).SingleLine()
	})
	return b
}

// --- Reader lifecycle & overlay seams called by fq_state.go / mode.go ---

// fqReaderEscape closes active reader overlays in order:
// search -> typography -> bookmarks -> TOC drawer.
func (a *app) fqReaderEscape() bool {
	if a.fq == nil {
		return false
	}
	rd := &a.fq.reader
	if rd.comments.open && a.fqCommentsLayoutValue() == fqCommentsLayoutModal {
		a.fqReaderCloseComments()
		return true
	}
	switch {
	case rd.searchOpen:
		rd.searchOpen = false
		rd.searchFocusPending = false
		rd.searchBox.CancelFocus()
		return true
	case rd.typoOpen:
		rd.typoOpen = false
		return true
	case rd.autoRead.panelOpen:
		rd.autoRead.panelOpen = false
		return true
	case rd.bookmarksOpen:
		rd.bookmarksOpen = false
		rd.bmNoteBox.CancelFocus()
		return true
	case rd.tocOpen:
		rd.tocOpen = false
		return true
	case rd.comments.open:
		a.fqReaderCloseComments()
		return true
	case a.fqReaderChromeHidden(rd):
		rd.chromeHidden = false
		return true
	default:
		return false
	}
}

// fqReaderSaveLocalProgress persists the active chapter's paragraph index and
// scroll ratio to the local bookshelf store when the position has moved.
func (a *app) fqReaderSaveLocalProgress() {
	f := a.fq
	if f == nil || f.svc == nil || !a.fqRecordHistoryEnabled() {
		return
	}
	rd := &f.reader
	if rd.chapter == nil || rd.bookID == "" || rd.itemID == "" {
		return
	}
	// Do not clobber a saved position before initial layout has restored it.
	if rd.pendingPara >= 0 || rd.pendingRestoreRatio >= 0 {
		return
	}
	paraIdx := rd.currentParagraphIndex()
	ratio := rd.currentScrollRatio()
	if !rd.dirtyProgress && f.progressSync.openBaselineBookID == rd.bookID && f.progressSync.openReopenedUnchanged {
		return
	}
	if !rd.dirtyProgress && paraIdx == rd.lastSavedPara && math.Abs(ratio-rd.lastSavedRatio) < 0.005 {
		return
	}
	a.fqRecordReadProgress(rd.sourceID, rd.bookID, rd.itemID, rd.chapter.Title, rd.order, paraIdx, ratio)
	rd.dirtyProgress = false
	rd.lastSavedPara = paraIdx
	rd.lastSavedRatio = ratio
}

// fqReaderCheckpoint persists the active chapter's local reading progress and
// flushes an incremental cloud progress upload on chapter switch, reader exit,
// mode suspend, or app close.
func (a *app) fqReaderCheckpoint() {
	a.fqReaderSaveLocalProgress()
	if f := a.fq; f != nil {
		a.fqProgressUploadCurrent(f, &f.reader)
	}
}

// fqReaderHasOverlay reports whether any reader drawer, popover, or search bar is open.
func (a *app) fqReaderHasOverlay() bool {
	if a.fq == nil {
		return false
	}
	rd := &a.fq.reader
	return rd.searchOpen || rd.typoOpen || rd.autoRead.panelOpen || rd.bookmarksOpen || rd.tocOpen || rd.comments.open
}

// fqReaderInputFocused reports whether a reader text input currently holds focus.
func (f *fqApp) fqReaderInputFocused(c *ui.Context) bool {
	if f == nil {
		return false
	}
	return (f.reader.searchOpen && c.Focused(f.reader.searchBox)) ||
		(f.reader.bookmarksOpen && c.Focused(f.reader.bmNoteBox))
}

// fqReaderImageSize is the box a chapter picture takes: the text width, or
// narrower so it is no taller than maxH. A picture whose shape the source
// does not say is laid out 4:3.
func fqReaderImageSize(im fq.ChapterImage, textW, maxH float32) (w, h float32) {
	ratio := float32(im.Ratio)
	if ratio <= 0 {
		ratio = 0.75
	}
	w = max(1, textW)
	h = w * ratio
	if maxH > 0 && h > maxH {
		h = maxH
		w = h / ratio
	}
	return w, h
}

// fqReaderImage draws a chapter picture, centred in its paragraph.
func (a *app) fqReaderImage(c *ui.Context, f *fqApp, rp fqReaderPalette, im fq.ChapterImage, w, h float32) {
	ui.Row(c).Justify(ui.Center).Children(func() {
		box := ui.Box(c).Width(w).Height(h).Radius(4).Clip()
		bmp := f.img.getSized(im.URL, photoEdge)
		if bmp == nil {
			box.Background(rp.hairline)
			return
		}
		box.Children(func() { ui.Image(c, bmp).Fill().Fit(ui.Contain) })
	})
}

// fqInlineMark stands for a picture inside a paragraph's text (U+FFFC,
// OBJECT REPLACEMENT CHARACTER): a rare character the book has no glyph for.
const fqInlineMark = "\uFFFC"

// fqReaderInlinePictures draws a paragraph's inline pictures, a character
// high, over the ideographic spaces standing for them at byte offsets at of
// shown, which is laid out in font at width w as the text drawn after it.
func (a *app) fqReaderInlinePictures(c *ui.Context, f *fqApp, shown string, at []int, pics []fq.ChapterImage, font ui.Font, w float32) {
	if w <= 0 {
		return
	}
	lt := ui.ShapeText(shown, font, w)
	for k, off := range at {
		if k >= len(pics) || off < 0 || off > len(shown) {
			break
		}
		r := lt.CaretAt(ui.TextCaretPosition{Index: len(utf16.Encode([]rune(shown[:off]))), Affinity: ui.TextDownstream})
		// A character wide; as tall as the picture's shape makes it there,
		// which for a glyph drawn taller than wide is a little over a character.
		h := font.Size * min(max(float32(pics[k].Ratio), 1), 1.3)
		box := ui.Box(c).Absolute().Left(r.X).Top(r.Y+(r.H-h)/2).Size(font.Size, h).PassThrough()
		if bmp := f.img.getSized(pics[k].URL, 160); bmp != nil {
			box.Children(func() { ui.Image(c, bmp).Fill().Fit(ui.Contain) })
		}
	}
}
