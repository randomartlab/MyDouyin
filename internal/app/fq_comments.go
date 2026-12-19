// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/fq"
)

const (
	// fqCommentsDockedMinW is the minimum reader width at which the comment
	// drawer docks side-by-side beside the novel text instead of overlaying it.
	fqCommentsDockedMinW = 860
	fqCommentTextFoldLen = 220
	fqHotParaPreviewMax  = 8
)

var (
	fqIconComment     = strokeIcon(`<path d="M21 11.5a8.38 8.38 0 0 1-.9 3.8 8.5 8.5 0 0 1-7.6 4.7 8.38 8.38 0 0 1-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 0 1-.9-3.8 8.5 8.5 0 0 1 4.7-7.6 8.38 8.38 0 0 1 3.8-.9h.5a8.48 8.48 0 0 1 8 8v.5z"/>`)
	fqIconThumbUp     = strokeIcon(`<path d="M7 10v12"/><path d="M15 5.88 14 10h5.83a2 2 0 0 1 1.92 2.56l-2.33 8A2 2 0 0 1 17.5 22H4a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2h2.76a2 2 0 0 0 1.79-1.11L12 2a3.13 3.13 0 0 1 3 3.88Z"/>`)
	fqIconThumbF      = strokeIcon(`<path d="M15 5.88 14 10h5.83a2 2 0 0 1 1.92 2.56l-2.33 8A2 2 0 0 1 17.5 22H7V10l3.55-6.89A2 2 0 0 1 12 2a3.13 3.13 0 0 1 3 3.88Z" fill="currentColor"/><rect x="2" y="10" width="4" height="12" rx="1" fill="currentColor"/>`)
	fqIconDockRight   = strokeIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><line x1="14" y1="4" x2="14" y2="20"/>`)
	fqIconModalCenter = strokeIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><rect x="7" y="7" width="10" height="10" rx="1.5"/>`)
)

type fqCommentScope uint8

const (
	fqCommentScopePara fqCommentScope = iota
	fqCommentScopeChapter
	fqCommentScopeBook
)

type fqReplyThread struct {
	open    bool
	items   []fq.Comment
	seen    map[string]bool
	total   int64
	cursor  string
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	auto    autoPager
}

// Unlike ui.List, a plain scroll container has no EndReached event.
// Only moving down can request a page, never a redraw after a response.
type commentScroll struct {
	ui.ScrollState
	lastY float32
}

func (s *commentScroll) reachedEnd() bool {
	down := s.Y > s.lastY
	s.lastY = s.Y
	return down && s.MaxY > 0 && s.MaxY-s.Y <= 160
}

type fqCommentThread struct {
	targetKey  string
	sort       int
	items      []fq.Comment
	seen       map[string]bool
	total      int64
	score      string
	scoreCount int64
	paraQuote  string
	cursor     string
	hasMore    bool
	loaded     bool
	loading    bool
	err        string
	authPrompt bool
	scroll     commentScroll
	expanded   map[string]bool
	replies    map[string]*fqReplyThread
	liking     map[string]bool
	gen        int
	auto       autoPager
}

func (th *fqCommentThread) effectiveSort() int {
	if th.sort == fq.CommentSortLatest {
		return fq.CommentSortLatest
	}
	return fq.CommentSortHot
}

func (th *fqCommentThread) reset(targetKey string, sort int) {
	th.gen++
	th.targetKey = targetKey
	if sort == fq.CommentSortLatest {
		th.sort = fq.CommentSortLatest
	} else {
		th.sort = fq.CommentSortHot
	}
	th.items = nil
	th.seen = map[string]bool{}
	th.total = 0
	th.score = ""
	th.scoreCount = 0
	th.paraQuote = ""
	th.cursor = ""
	th.hasMore = false
	th.loaded = false
	th.loading = false
	th.err = ""
	th.scroll = commentScroll{}
	th.expanded = map[string]bool{}
	th.replies = map[string]*fqReplyThread{}
	th.liking = map[string]bool{}
}

func (th *fqCommentThread) appendUnique(items []fq.Comment) int {
	if th.seen == nil {
		th.seen = map[string]bool{}
	}
	added := 0
	for _, it := range items {
		if it.ID != "" {
			if th.seen[it.ID] {
				continue
			}
			th.seen[it.ID] = true
		}
		th.items = append(th.items, it)
		added++
	}
	return added
}

type fqParaBubbleText struct {
	count     int
	author    bool
	countText string
	label     string
	tip       string
	width     float32 // the pill's, as fqReaderRenderParaBubble draws it
}

// fqParaLastLine is where the last line of a paragraph's text ends, the
// text shown laid out in font at width w.
type fqParaLastLine struct {
	shown string
	font  ui.Font
	w     float32

	startX, endX, midY, bottom float32
}

type fqReaderCommentsState struct {
	open      bool
	scope     fqCommentScope
	scopeSet  bool
	paraIdx   int // 0-based index into rd.trimmedParas
	allParas  bool
	authAlert bool

	summary        *fq.ChapterCommentSummary
	summaryItemID  string
	summaryLoading bool
	summaryErr     string
	summaryGen     int
	bubbleCache    map[int]fqParaBubbleText
	bubbleCacheEng bool
	lastLines      map[int]fqParaLastLine // by paragraph, for the pills of 滚动 and 单页

	paraThread fqCommentThread
	chapThread fqCommentThread
	bookThread fqCommentThread

	plugin *pluginComments // a reader plugin's book: the plugin's comments (微信读书的书评)
}

// fqReaderPluginComments is the comment pane of a reader plugin's book, or
// nil when the book is MyFanqie's or its plugin serves no comments.
func (a *app) fqReaderPluginComments(rd *fqReaderState) (*pluginApp, *pluginComments) {
	p := a.pluginOfSource(rd.sourceID)
	if p == nil {
		return nil, nil
	}
	if _, ok := p.commentsCapable(); !ok {
		return nil, nil
	}
	cs := &rd.comments
	if cs.plugin == nil || cs.plugin.workID != rd.bookID {
		cs.plugin = newPluginComments(rd.bookID)
	}
	return p, cs.plugin
}

func (cs *fqReaderCommentsState) onChapterChanging(sameBook, sameChapter bool) {
	if !sameBook {
		cs.open = false
		cs.scopeSet = false
		cs.scope = fqCommentScopeBook
		cs.bookThread.reset("", fq.CommentSortHot)
		cs.authAlert = false
	}
	if !sameChapter {
		cs.paraIdx = 0
		cs.allParas = false
		cs.summaryGen++
		cs.summary = nil
		cs.summaryItemID = ""
		cs.summaryLoading = false
		cs.summaryErr = ""
		clear(cs.bubbleCache)
		clear(cs.lastLines)
		cs.paraThread.reset("", cs.paraThread.effectiveSort())
		cs.chapThread.reset("", cs.chapThread.effectiveSort())
	}
}

// fanqieParaIndex maps a 0-based reader paragraph index into Fanqie's XHTML
// <p idx="N"> index (falling back 1:1 to paraIdx when ParagraphIndices is empty).
func (rd *fqReaderState) fanqieParaIndex(paraIdx int) int {
	if rd == nil || paraIdx < 0 {
		return 0
	}
	if rd.chapter != nil && paraIdx < len(rd.chapter.ParagraphIndices) {
		if mapped := rd.chapter.ParagraphIndices[paraIdx]; mapped >= 0 {
			return mapped
		}
	}
	return paraIdx
}

// readerParaForFanqieIndex maps a Fanqie <p idx="N"> back to the 0-based slice
// index in rd.trimmedParas, returning -1 if out of range.
func (rd *fqReaderState) readerParaForFanqieIndex(fqIdx int) int {
	if rd == nil || rd.chapter == nil || fqIdx < 0 || fqIdx == fq.TitleParaIndex {
		return -1
	}
	if len(rd.chapter.ParagraphIndices) > 0 {
		for i, mapped := range rd.chapter.ParagraphIndices {
			if mapped == fqIdx && i < len(rd.trimmedParas) {
				return i
			}
		}
	}
	if fqIdx < len(rd.trimmedParas) {
		return fqIdx
	}
	return -1
}

func (rd *fqReaderState) paragraphCommentMeta(paraIdx int) (fq.ParagraphCommentMeta, bool) {
	if rd == nil || rd.comments.summary == nil || paraIdx < 0 {
		return fq.ParagraphCommentMeta{}, false
	}
	fqIdx := rd.fanqieParaIndex(paraIdx)
	meta, ok := rd.comments.summary.Paragraphs[fqIdx]
	if !ok {
		if cnt, has := rd.comments.summary.Counts[fqIdx]; has && cnt > 0 {
			return fq.ParagraphCommentMeta{Count: cnt}, true
		}
		return fq.ParagraphCommentMeta{}, false
	}
	return meta, meta.Count > 0 || meta.IsAuthorComment
}

func fqFormatCompactCount(n int64) string {
	if n <= 0 {
		return "0"
	}
	if uiEnglish.Load() {
		return countEnglish(n)
	}
	if n >= 100_000_000 {
		s := strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1e8), ".0")
		return s + "亿"
	}
	if n >= 10_000 {
		s := strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1e4), ".0")
		return s + "万"
	}
	return strconv.FormatInt(n, 10)
}

func fqCommentScoreDisplay(raw string) (display string, stars int) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "0" || s == "0.0" || strings.HasPrefix(s, "-") {
		return "", 0
	}
	val, err := strconv.ParseFloat(s, 64)
	if err != nil || val <= 0 {
		return "", 0
	}
	// Fanqie comment scores are on a 10-point scale (e.g. "10" = 5 stars, "9.8" = 9.8 分).
	if val <= 5.0 && !strings.Contains(s, ".") {
		stars = max(1, min(5, int(math.Round(val))))
		display = fmt.Sprintf("%.1f", val*2)
		return display, stars
	}
	stars = max(1, min(5, int(math.Round(val/2.0))))
	if strings.Contains(s, ".") {
		display = s
	} else {
		display = fmt.Sprintf("%.1f", val)
	}
	return display, stars
}

func fqReaderDrawerWidth(winW float32) (drawerW float32, docked bool) {
	if winW >= fqCommentsDockedMinW {
		w := min(float32(384), max(float32(328), float32(math.Round(float64(winW*0.33)))))
		return w, true
	}
	return min(float32(360), max(float32(260), winW-44)), false
}

func fqReaderCommentsModalSize(winW, winH float32) (modalW, modalH float32) {
	modalW = min(float32(560), max(float32(320), winW-48))
	modalH = min(float32(640), max(float32(320), winH-72))
	if winW > 0 && modalW > winW-16 {
		modalW = max(float32(240), winW-16)
	}
	if winH > 0 && modalH > winH-24 {
		modalH = max(float32(240), winH-24)
	}
	return modalW, modalH
}

// --- Async loaders ---

func (a *app) fqReaderOnChapterLoadedComments(f *fqApp, rd *fqReaderState) {
	if a.fq != f || rd == nil || rd.chapter == nil {
		return
	}
	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID {
		return
	}
	a.fqSyncParaBubbles(f)
	if !f.paraBubblesOff || rd.comments.open {
		a.fqLoadChapterCommentSummary(false)
	}
	if rd.comments.open {
		a.fqEnsureReaderCommentScopeLoaded(false)
	}
}

func (a *app) fqLoadChapterCommentSummary(force bool) {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	rd := &f.reader
	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID || rd.bookID == "" || rd.itemID == "" {
		return
	}
	cs := &rd.comments
	if !force && (cs.summaryLoading || (cs.summary != nil && cs.summaryItemID == rd.itemID)) {
		return
	}
	cs.summaryGen++
	gen := cs.summaryGen
	bookID, itemID := rd.bookID, rd.itemID
	cs.summaryLoading = true
	cs.summaryErr = ""
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		sum, err := svc.ChapterCommentSummary(ctx, bookID, itemID)
		a.post(func() {
			if a.fq != f || f.reader.itemID != itemID || f.reader.comments.summaryGen != gen {
				return
			}
			rc := &f.reader.comments
			rc.summaryLoading = false
			if err != nil {
				rc.summaryErr = err.Error()
				return
			}
			rc.summary = sum
			rc.summaryItemID = itemID
			clear(rc.bubbleCache)
		})
	}()
}

func (a *app) fqReaderCloseComments() {
	if a.fq == nil {
		return
	}
	a.fq.reader.comments.open = false
}

func (a *app) fqReaderToggleParaBubbles(showToast bool) {
	f := a.fq
	if f == nil {
		return
	}
	nextOff := !a.fqParaBubblesOffValue()
	a.fqSetParaBubblesOff(nextOff)
	if !nextOff && f.reader.chapter != nil {
		a.fqLoadChapterCommentSummary(false)
	}
	if showToast {
		a.toast = onOff(!nextOff, "已开启段评气泡", "已关闭段评气泡")
	}
}

func (a *app) fqReaderToggleComments() {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	if p, _ := a.fqReaderPluginComments(rd); p == nil && fq.IsExternalSource(rd.sourceID) {
		return // a reader plugin's book has no Fanqie comments
	}
	cs := &rd.comments
	cs.open = !cs.open
	if !cs.open {
		return
	}
	rd.bookmarksOpen = false
	rd.bmNoteBox.CancelFocus()
	rd.typoOpen = false
	rd.autoRead.panelOpen = false
	if a.fqCommentsLayoutValue() == fqCommentsLayoutModal || (rd.lastWinW > 0 && rd.lastWinW < fqCommentsDockedMinW) {
		rd.tocOpen = false
	}

	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID {
		return
	}
	if cs.summary == nil && !cs.summaryLoading {
		a.fqLoadChapterCommentSummary(false)
	}
	if !cs.scopeSet {
		curPara := rd.currentParagraphIndex()
		if meta, ok := rd.paragraphCommentMeta(curPara); ok && meta.Count > 0 {
			cs.scope = fqCommentScopePara
			cs.paraIdx = curPara
		} else if cs.summary != nil && cs.summary.TitleCount > 0 {
			cs.scope = fqCommentScopeChapter
		} else {
			cs.scope = fqCommentScopeBook
		}
		cs.scopeSet = true
	}
	a.fqEnsureReaderCommentScopeLoaded(false)
}

func (a *app) fqReaderOpenParagraphComments(paraIdx int) {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	if rd.chapter != nil && len(rd.trimmedParas) > 0 {
		paraIdx = max(0, min(len(rd.trimmedParas)-1, paraIdx))
	} else {
		paraIdx = 0
	}
	cs := &rd.comments
	cs.open = true
	cs.scope = fqCommentScopePara
	cs.scopeSet = true
	cs.paraIdx = paraIdx
	rd.bookmarksOpen = false
	rd.bmNoteBox.CancelFocus()
	rd.typoOpen = false
	rd.autoRead.panelOpen = false
	if a.fqCommentsLayoutValue() == fqCommentsLayoutModal || (rd.lastWinW > 0 && rd.lastWinW < fqCommentsDockedMinW) {
		rd.tocOpen = false
	}
	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID {
		return
	}
	if cs.summary == nil && !cs.summaryLoading {
		a.fqLoadChapterCommentSummary(false)
	}
	a.fqLoadReaderParaComments(true)
}

func (a *app) fqReaderSelectCommentScope(scope fqCommentScope) {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	cs := &rd.comments
	cs.scope = scope
	cs.scopeSet = true
	if scope == fqCommentScopePara && rd.chapter != nil && len(rd.trimmedParas) > 0 {
		if cs.paraIdx < 0 || cs.paraIdx >= len(rd.trimmedParas) {
			cs.paraIdx = rd.currentParagraphIndex()
		}
	}
	a.fqEnsureReaderCommentScopeLoaded(false)
}

func (a *app) fqEnsureReaderCommentScopeLoaded(force bool) {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	rd := &f.reader
	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID {
		return
	}
	switch rd.comments.scope {
	case fqCommentScopePara:
		fqIdx := rd.fanqieParaIndex(rd.comments.paraIdx)
		wantKey := fmt.Sprintf("para:%s:%s:%d:%d", rd.bookID, rd.itemID, fqIdx, rd.comments.paraThread.effectiveSort())
		if force || rd.comments.paraThread.targetKey != wantKey || (!rd.comments.paraThread.loaded && !rd.comments.paraThread.loading && rd.comments.paraThread.err == "") {
			a.fqLoadReaderParaComments(true)
		}
	case fqCommentScopeChapter:
		if rd.comments.summary == nil && !rd.comments.summaryLoading {
			a.fqLoadChapterCommentSummary(false)
		}
		wantKey := fmt.Sprintf("chap:%s:%s:%d", rd.bookID, rd.itemID, rd.comments.chapThread.effectiveSort())
		if force || rd.comments.chapThread.targetKey != wantKey || (!rd.comments.chapThread.loaded && !rd.comments.chapThread.loading && rd.comments.chapThread.err == "") {
			a.fqLoadReaderChapterComments(true)
		}
	default:
		wantKey := fmt.Sprintf("book:%s:%d", rd.bookID, rd.comments.bookThread.effectiveSort())
		if force || rd.comments.bookThread.targetKey != wantKey || (!rd.comments.bookThread.loaded && !rd.comments.bookThread.loading && rd.comments.bookThread.err == "") {
			a.fqLoadReaderBookComments(true)
		}
	}
}

func (a *app) fqLoadReaderParaComments(reset bool) {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	rd := &f.reader
	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID || rd.bookID == "" || rd.itemID == "" {
		return
	}
	fqIdx := rd.fanqieParaIndex(rd.comments.paraIdx)
	sortVal := rd.comments.paraThread.effectiveSort()
	key := fmt.Sprintf("para:%s:%s:%d:%d", rd.bookID, rd.itemID, fqIdx, sortVal)
	bookID, itemID := rd.bookID, rd.itemID
	a.fqLoadCommentThread(f, &rd.comments.paraThread, key, sortVal, reset, func(ctx context.Context, cursor string, srt int) (fq.CommentPage, error) {
		return f.svc.ParagraphComments(ctx, bookID, itemID, fqIdx, cursor, srt)
	})
}

func (a *app) fqLoadReaderChapterComments(reset bool) {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	rd := &f.reader
	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID || rd.bookID == "" || rd.itemID == "" {
		return
	}
	sortVal := rd.comments.chapThread.effectiveSort()
	key := fmt.Sprintf("chap:%s:%s:%d", rd.bookID, rd.itemID, sortVal)
	bookID, itemID := rd.bookID, rd.itemID
	a.fqLoadCommentThread(f, &rd.comments.chapThread, key, sortVal, reset, func(ctx context.Context, cursor string, srt int) (fq.CommentPage, error) {
		return f.svc.ChapterComments(ctx, bookID, itemID, cursor, srt)
	})
}

func (a *app) fqLoadReaderBookComments(reset bool) {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	rd := &f.reader
	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID || rd.bookID == "" {
		return
	}
	sortVal := rd.comments.bookThread.effectiveSort()
	key := fmt.Sprintf("book:%s:%d", rd.bookID, sortVal)
	bookID := rd.bookID
	a.fqLoadCommentThread(f, &rd.comments.bookThread, key, sortVal, reset, func(ctx context.Context, cursor string, srt int) (fq.CommentPage, error) {
		return f.svc.BookComments(ctx, bookID, cursor, srt)
	})
}

func (a *app) fqOpenDetailReviews(d *fqDetailState) {
	f := a.fq
	if f == nil || d == nil {
		return
	}
	d.reviewsOpen = !d.reviewsOpen
	if !d.reviewsOpen || fqNormSource(d.sourceID) != fq.BuiltinSourceID || d.bookID == "" {
		return
	}
	sortVal := d.reviews.effectiveSort()
	wantKey := fmt.Sprintf("detail-book:%s:%d", d.bookID, sortVal)
	if d.reviews.targetKey != wantKey || (!d.reviews.loaded && !d.reviews.loading && d.reviews.err == "") {
		a.fqLoadDetailReviews(d, true)
	}
}

func (a *app) fqLoadDetailReviews(d *fqDetailState, reset bool) {
	f := a.fq
	if f == nil || f.svc == nil || d == nil {
		return
	}
	if fqNormSource(d.sourceID) != fq.BuiltinSourceID || d.bookID == "" {
		return
	}
	sortVal := d.reviews.effectiveSort()
	key := fmt.Sprintf("detail-book:%s:%d", d.bookID, sortVal)
	bookID := d.bookID
	a.fqLoadCommentThread(f, &d.reviews, key, sortVal, reset, func(ctx context.Context, cursor string, srt int) (fq.CommentPage, error) {
		return f.svc.BookComments(ctx, bookID, cursor, srt)
	})
}

func (a *app) fqLoadCommentThread(
	f *fqApp,
	th *fqCommentThread,
	targetKey string,
	sortVal int,
	reset bool,
	fetch func(ctx context.Context, cursor string, sort int) (fq.CommentPage, error),
) {
	if f == nil || f.svc == nil || th == nil {
		return
	}
	if reset {
		th.reset(targetKey, sortVal)
	} else if th.loading || !th.hasMore {
		return
	}
	th.loading = true
	th.err = ""
	gen := th.gen
	cursor := th.cursor
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		page, err := fetch(ctx, cursor, sortVal)
		a.post(func() {
			if a.fq != f || th.gen != gen {
				return
			}
			th.loading = false
			if err != nil {
				th.err = err.Error()
				return
			}
			added := th.appendUnique(page.Items)
			th.loaded = true
			if page.Total > 0 || th.total == 0 {
				th.total = page.Total
			}
			if int64(len(th.items)) > th.total {
				th.total = int64(len(th.items))
			}
			if page.Score != "" {
				if norm := fq.NormalizeBookScore(page.Score); norm != "" {
					th.score = norm
				} else {
					th.score = page.Score
				}
			}
			if page.ScoreCount > 0 {
				th.scoreCount = page.ScoreCount
			}
			if th.score != "" || th.scoreCount > 0 {
				if norm := fq.NormalizeBookScore(th.score); norm != "" {
					for _, pg := range f.stack {
						if pg != nil && pg.detail != nil && &pg.detail.reviews == th {
							if fq.NormalizeBookScore(pg.detail.summary.Score) == "" {
								pg.detail.summary.Score = norm
							}
							if pg.detail.detail != nil {
								if fq.NormalizeBookScore(pg.detail.detail.Score) == "" {
									pg.detail.detail.Score = norm
								}
								if th.scoreCount > 0 && pg.detail.detail.ScoreCount <= 0 {
									pg.detail.detail.ScoreCount = th.scoreCount
								}
							}
						}
					}
					f.reloadLocal()
				}
			}
			if page.ParaQuote != "" {
				th.paraQuote = page.ParaQuote
			}
			th.cursor = page.Cursor
			th.hasMore = page.HasMore && page.Cursor != "" && (added > 0 || len(page.Items) > 0)
		})
	}()
}

func (a *app) fqToggleCommentReplies(f *fqApp, th *fqCommentThread, cm fq.Comment) {
	if f == nil || th == nil || cm.ID == "" {
		return
	}
	if th.replies == nil {
		th.replies = map[string]*fqReplyThread{}
	}
	rt := th.replies[cm.ID]
	if rt == nil {
		rt = &fqReplyThread{seen: map[string]bool{}, total: cm.ReplyCount}
		th.replies[cm.ID] = rt
	}
	rt.open = !rt.open
	if rt.open && !rt.loaded && !rt.loading {
		a.fqLoadMoreReplies(f, th, cm, true)
	}
}

func (a *app) fqLoadMoreReplies(f *fqApp, th *fqCommentThread, cm fq.Comment, reset bool) {
	if f == nil || f.svc == nil || th == nil || cm.ID == "" {
		return
	}
	if th.replies == nil {
		th.replies = map[string]*fqReplyThread{}
	}
	rt := th.replies[cm.ID]
	if rt == nil {
		rt = &fqReplyThread{seen: map[string]bool{}, open: true, total: cm.ReplyCount}
		th.replies[cm.ID] = rt
	}
	if reset {
		rt.gen++
		rt.items = nil
		rt.seen = map[string]bool{}
		rt.cursor = ""
		rt.hasMore = false
		rt.loaded = false
		rt.err = ""
	} else if rt.loading || !rt.hasMore {
		return
	}
	rt.loading = true
	rt.err = ""
	gen := rt.gen
	thGen := th.gen
	cursor := rt.cursor
	bookID := cm.BookID
	groupID := fqFirstNonEmpty(cm.GroupID, cm.BookID)
	gt := cm.GroupType
	ct := cm.CommentType
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		page, err := svc.CommentReplies(ctx, bookID, groupID, cm.ID, cursor, gt, ct)
		a.post(func() {
			if a.fq != f || th.gen != thGen || rt.gen != gen {
				return
			}
			rt.loading = false
			if err != nil {
				rt.err = err.Error()
				return
			}
			rt.loaded = true
			if rt.seen == nil {
				rt.seen = map[string]bool{}
			}
			added := 0
			for _, rep := range page.Items {
				if rep.ID != "" {
					if rt.seen[rep.ID] {
						continue
					}
					rt.seen[rep.ID] = true
				}
				rt.items = append(rt.items, rep)
				added++
			}
			if page.Total > 0 {
				rt.total = page.Total
			} else if int64(len(rt.items)) > rt.total {
				rt.total = int64(len(rt.items))
			}
			rt.cursor = page.Cursor
			rt.hasMore = page.HasMore && page.Cursor != "" && added > 0
		})
	}()
}

func (a *app) fqToggleLikeComment(f *fqApp, th *fqCommentThread, commentID string) {
	if f == nil || f.svc == nil || th == nil || commentID == "" {
		return
	}
	if !f.svc.AuthStatus().Authenticated {
		th.authPrompt = true
		a.toast = "请先登录番茄账号后再点赞评论"
		return
	}
	if th.liking == nil {
		th.liking = map[string]bool{}
	}
	if th.liking[commentID] {
		return
	}
	idx := -1
	for i := range th.items {
		if th.items[i].ID == commentID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	prevDigg := th.items[idx].UserDigg
	prevLikes := th.items[idx].Likes
	nextDigg := !prevDigg
	nextLikes := prevLikes + 1
	if !nextDigg {
		nextLikes = max(0, prevLikes-1)
	}
	commentType := th.items[idx].CommentType
	th.items[idx].UserDigg = nextDigg
	th.items[idx].Likes = nextLikes
	th.liking[commentID] = true
	th.authPrompt = false
	thGen := th.gen
	svc := f.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		err := svc.LikeComment(ctx, commentID, commentType, nextDigg)
		a.post(func() {
			if a.fq != f || th.gen != thGen {
				return
			}
			delete(th.liking, commentID)
			if err == nil {
				return
			}
			for i := range th.items {
				if th.items[i].ID == commentID {
					th.items[i].UserDigg = prevDigg
					th.items[i].Likes = prevLikes
					break
				}
			}
			if errors.Is(err, fq.ErrAuthRequired) {
				th.authPrompt = true
				a.toast = "请先登录番茄账号后再点赞评论"
				return
			}
			a.toast = "点赞失败：" + err.Error()
		})
	}()
}

// --- Reader Top-Bar Button & Inline Paragraph Bubble ---

func (a *app) fqReaderCommentsBarButton(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, compact bool) {
	if p, _ := a.fqReaderPluginComments(rd); p == nil && fq.IsExternalSource(rd.sourceID) {
		return
	}
	active := rd.comments.open
	var count int64
	if fqNormSource(rd.sourceID) == fq.BuiltinSourceID {
		if rd.comments.summary != nil && rd.comments.summaryItemID == rd.itemID && rd.comments.summary.TotalCount > 0 {
			count = int64(rd.comments.summary.TotalCount)
		} else if rd.comments.bookThread.total > 0 {
			count = rd.comments.bookThread.total
		}
	}

	b := ui.ButtonBase(c.Key("fq-rd-btn-comments")).Row().Height(30).Radius(8).Center().FocusRing(false).
		AccessSelected(active).Label(tl("评论"))
	if bk := a.bound(actFQComments); len(bk.combos) > 0 {
		b.Tooltip(tl(fmt.Sprintf("评论（快捷键 %s）", bk.name)))
	} else {
		b.Tooltip(tl("评论"))
	}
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
		ui.Icon(c, fqIconComment).Size(13.5, 13.5).TextColor(tc)
		if compact {
			if count > 0 {
				ui.Box(c).Absolute().Top(5).Right(5).Size(5, 5).Radius(2.5).Background(rp.accent)
			}
			return
		}
		ui.Text(c, tl("评论")).FontSize(12).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
		if count > 0 {
			ui.Row(c).Height(16).PaddingX(5).Radius(8).AlignItems(ui.Center).
				Background(onOff(active, rp.accent.Alpha(0.22), rp.hover)).Children(func() {
				rawText(c, fqFormatCompactCount(count)).FontSize(10).FontWeight(600).
					TextColor(onOff(active, rp.accent, rp.muted)).SingleLine()
			})
		}
	})
	if b.Clicked() {
		a.fqReaderToggleComments()
	}
}

func (cs *fqReaderCommentsState) paraBubbleText(paraIdx int, meta fq.ParagraphCommentMeta) fqParaBubbleText {
	eng := uiEnglish.Load()
	if cs.bubbleCache == nil || cs.bubbleCacheEng != eng {
		cs.bubbleCache = make(map[int]fqParaBubbleText)
		cs.bubbleCacheEng = eng
	}
	count := meta.Count
	if cached, ok := cs.bubbleCache[paraIdx]; ok && cached.count == count && cached.author == meta.IsAuthorComment {
		return cached
	}
	cached := fqParaBubbleText{
		count:     count,
		author:    meta.IsAuthorComment,
		countText: fqFormatCompactCount(int64(count)),
		label:     tl(fmt.Sprintf("段评 %d", count)),
		tip:       tl(fmt.Sprintf("查看第 %d 段想法（%d 条）", paraIdx+1, count)),
	}
	// The pill's width: its border, padding and what it holds, as drawn below.
	w := float32(2*1 + 2*6)
	if meta.IsAuthorComment {
		aw, _ := ui.ShapeText(tl("作者"), ui.Font{Size: 9.5, Weight: 600}, 0).Size()
		w += aw
	}
	if count > 0 {
		cw, _ := ui.ShapeText(cached.countText, ui.Font{Size: 10, Weight: 600}, 0).Size()
		w += cw
		if meta.IsAuthorComment {
			w += 3
		}
	}
	cached.width = max(24, w)
	cs.bubbleCache[paraIdx] = cached
	return cached
}

// paraLastLine is where the last line of paragraph paraIdx ends, shown laid
// out in font at width w, kept while those stay the same.
func (cs *fqReaderCommentsState) paraLastLine(paraIdx int, shown string, font ui.Font, w float32) fqParaLastLine {
	if ll, ok := cs.lastLines[paraIdx]; ok && ll.w == w && ll.font == font && ll.shown == shown {
		return ll
	}
	ll := fqParaLastLine{shown: shown, font: font, w: w, midY: font.Size * font.LineHeight / 2}
	if lines := ui.ShapeText(shown, font, w).Lines(); len(lines) > 0 {
		last := lines[len(lines)-1]
		ll.startX, ll.endX = last.Rect.X, last.Rect.X+last.Rect.W
		ll.midY, ll.bottom = last.Rect.Y+last.Rect.H/2, last.Rect.Y+last.Rect.H
	}
	if cs.lastLines == nil {
		cs.lastLines = make(map[int]fqParaLastLine)
	}
	cs.lastLines[paraIdx] = ll
	return ll
}

// fqParaBubbleSpot is where a pill pillW wide goes by a paragraph whose
// last line ends at ll, in the text's own space: fqDualBubbleGapX past the
// last glyph, its middle on the line's, as the two-page spread puts it
// (#1014). Where that would run past right, the edge the pill must keep
// within, it goes under the last line at its start instead, and below is the
// height that adds under the text.
func fqParaBubbleSpot(ll fqParaLastLine, pillW, right float32) (left, top, below float32) {
	if ll.endX+fqDualBubbleGapX+pillW <= right {
		return ll.endX + fqDualBubbleGapX, max(0, ll.midY-fqDualBubbleHalfH), 0
	}
	return ll.startX, ll.bottom + fqParaBubbleWrapGap, 2*fqDualBubbleHalfH + fqParaBubbleWrapGap
}

// fqParaBubbleWrapGap is the space between a paragraph's last line and a
// pill that went under it.
const fqParaBubbleWrapGap = 2

func (a *app) fqReaderRenderParaBubble(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, paraIdx int, meta fq.ParagraphCommentMeta, place func(ui.Element)) {
	isSelected := rd.comments.open && rd.comments.scope == fqCommentScopePara && rd.comments.paraIdx == paraIdx
	bt := rd.comments.paraBubbleText(paraIdx, meta)

	pill := ui.ButtonBase(c.Key("fq-para-bubble")).
		Row().Height(18).MinWidth(24).PaddingX(6).Gap(3).Radius(9).Center().
		FocusRing(false).AccessSelected(isSelected).
		Label(rawStr(bt.label)).Tooltip(rawStr(bt.tip)).
		HandleInput(fqShieldPointer)
	place(pill)

	fg := rp.muted
	switch {
	case isSelected:
		pill.Background(rp.accent.Alpha(onOff[float32](rp.dark, 0.22, 0.14))).
			Border(1, rp.accent.Alpha(onOff[float32](rp.dark, 0.52, 0.42)))
		fg = rp.accent
	case pill.Hovered():
		pill.Background(rp.accent.Alpha(onOff[float32](rp.dark, 0.16, 0.09))).
			Border(1, rp.accent.Alpha(onOff[float32](rp.dark, 0.40, 0.30)))
		fg = rp.accent
	default:
		pill.Background(rp.chrome).Border(1, rp.hairline)
	}
	pill.Children(func() {
		if meta.IsAuthorComment {
			ui.Text(c, tl("作者")).FontSize(9.5).FontWeight(600).TextColor(fg).SingleLine()
		}
		if meta.Count > 0 {
			rawText(c, bt.countText).FontSize(10).FontWeight(600).TextColor(fg).SingleLine()
		}
	})
	if pill.Clicked() {
		a.fqReaderOpenParagraphComments(paraIdx)
	}
}

func (a *app) fqReaderParaBubbleInline(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, paraIdx int, meta fq.ParagraphCommentMeta, leftOffset, topOffset float32) {
	a.fqReaderRenderParaBubble(c, rd, rp, paraIdx, meta, func(pill ui.Element) {
		pill.Absolute().Left(leftOffset).Top(topOffset)
	})
}

// --- Reader Typography Toggle Row for Paragraph Comment Bubbles ---

func (a *app) fqReaderParaBubbleToggleRow(c *ui.Context, f *fqApp, rp fqReaderPalette) {
	if f == nil {
		return
	}
	bubblesOn := !a.fqParaBubblesOffValue()
	ui.Row(c).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("段评气泡")).FontSize(12.5).TextColor(rp.text)
		ui.Spacer(c)
		btn := ui.ButtonBase(c.Key("fq-rd-bubble-toggle")).Row().Height(28).PaddingX(11).Gap(6).Radius(8).
			AlignItems(ui.Center).FocusRing(false).AccessSelected(bubblesOn).Label(tl("开关段评气泡"))
		if bubblesOn {
			btn.Background(rp.accent.Alpha(0.14)).Border(1, rp.accent.Alpha(0.45))
		} else {
			btn.Background(onOff(btn.Hovered(), rp.hover, rp.chrome)).Border(1, rp.hairline)
		}
		btn.Children(func() {
			ui.Text(c, tl(onOff(bubblesOn, "已开启", "已关闭"))).FontSize(11.5).FontWeight(onOff(bubblesOn, 600, 500)).
				TextColor(onOff(bubblesOn, rp.accent, rp.muted)).SingleLine()
		})
		if btn.Clicked() {
			a.fqReaderToggleParaBubbles(false)
		}
	})
}

func (a *app) fqReaderCommentsLayoutRow(c *ui.Context, rp fqReaderPalette) {
	curLayout := a.fqCommentsLayoutValue()
	ui.Row(c.Key("fq-rd-cm-layout-row")).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("评论位置")).FontSize(12.5).TextColor(rp.text)
		ui.Spacer(c)
		ui.Row(c.Key("fq-rd-cm-layout-seg")).Padding(2).Gap(2).Radius(9).Background(rp.chrome).
			Border(1, rp.hairline).Children(func() {
			layouts := []struct{ val, lbl string }{
				{fqCommentsLayoutModal, "居中弹窗"},
				{fqCommentsLayoutDocked, "右侧栏"},
			}
			for _, l := range layouts {
				active := curLayout == l.val
				b := ui.ButtonBase(c.Key("fq-rd-cm-layout:" + l.val)).Height(26).PaddingX(11).Radius(7).Center().
					FocusRing(false).AccessSelected(active).Label(tl(l.lbl))
				if active {
					b.Background(rp.accent)
				} else if b.Hovered() {
					b.Background(rp.hover)
				}
				b.Children(func() {
					ui.Text(c, tl(l.lbl)).FontSize(11.5).FontWeight(onOff(active, 600, 500)).
						TextColor(onOff(active, white, rp.muted)).SingleLine()
				})
				if b.Clicked() {
					a.fqSetCommentsLayout(l.val)
				}
			}
		})
	})
}

// --- Reader Comments Centered Modal / Side / Overlay Drawer ---

func (a *app) fqReaderCommentsModal(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW, winH float32) {
	modalW, modalH := fqReaderCommentsModalSize(winW, winH)
	scrimColor := ui.RGBA(0, 0, 0, 0.36)
	if rp.dark {
		scrimColor = ui.RGBA(0, 0, 0, 0.52)
	}
	scrim := ui.Box(c.Key("fq-cm-modal-scrim")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
		Center().Background(scrimColor).ZIndex(60).Label(tl("收起评论")).
		OnClick(func() { a.fqReaderCloseComments() })
	scrim.Children(func() {
		card := ui.Column(c.Key("fq-rd-cm-modal")).Width(modalW).Height(modalH).Radius(14).Clip().
			Background(rp.popover).Border(1, rp.hairline).
			Shadow(0, 14, 36, -8, rp.shadow).
			Role(ui.RoleDialog).Label(tl("评论窗口")).
			OnClick(func() {})
		card.Children(func() {
			a.fqReaderCommentsDrawerContent(c, f, rd, rp)
		})
	})
}

func (a *app) fqReaderCommentsOverlay(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW float32) {
	drawerW, docked := fqReaderDrawerWidth(winW)
	if docked {
		return
	}
	scrim := ui.ButtonBase(c.Key("fq-rd-cm-scrim")).Absolute().Top(topBarHeight).Left(0).Right(0).Bottom(0).
		Background(rp.scrim).ZIndex(45).FocusRing(false).Label(tl("收起评论"))
	if scrim.Clicked() {
		a.fqReaderCloseComments()
	}
	panel := ui.Column(c.Key("fq-rd-cm-drawer")).Absolute().Top(topBarHeight).Bottom(0).Right(0).Width(drawerW).
		Background(rp.popover).Border(1, rp.hairline).Shadow(-10, 0, 32, -8, rp.shadow).ZIndex(50).
		OnClick(func() {})
	panel.Children(func() {
		a.fqReaderCommentsDrawerContent(c, f, rd, rp)
	})
}

func (a *app) fqReaderCommentsDockedPane(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, drawerW float32) {
	ui.Row(c.Key("fq-rd-cm-docked")).Width(drawerW).FillHeight().Shrink(0).Children(func() {
		ui.Box(c).Width(1).FillHeight().Background(rp.hairline)
		ui.Column(c.Key("fq-rd-cm-drawer")).Grow(1).MinWidth(0).FillHeight().Background(rp.popover).Children(func() {
			a.fqReaderCommentsDrawerContent(c, f, rd, rp)
		})
	})
}

func (a *app) fqReaderCommentsDrawerContent(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette) {
	cs := &rd.comments
	isBuiltin := fqNormSource(rd.sourceID) == fq.BuiltinSourceID
	isModal := a.fqCommentsLayoutValue() == fqCommentsLayoutModal

	// Drawer header: title + inline bubble toggle + layout toggle + close
	pluginBook := fq.IsExternalSource(rd.sourceID)
	ui.Row(c.Key("fq-rd-cm-hdr")).Padding(12, 12, 10, 16).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl(onOff(pluginBook, "书评", "评论"))).FontSize(15).FontWeight(700).TextColor(rp.strong).SingleLine()
		if isBuiltin && cs.summary != nil && cs.summaryItemID == rd.itemID && cs.summary.TotalCount > 0 {
			ui.Text(c, tl(fmt.Sprintf("本章 %s", fqFormatCompactCount(int64(cs.summary.TotalCount))))).
				FontSize(11.5).TextColor(rp.faint).SingleLine().Shrink(1).MinWidth(0)
		}
		ui.Spacer(c)
		if isBuiltin {
			bubblesOn := !a.fqParaBubblesOffValue()
			bub := ui.ButtonBase(c.Key("fq-cm-hdr-bubbles")).Row().Height(24).PaddingX(8).Gap(4).Radius(6).
				AlignItems(ui.Center).FocusRing(false).AccessSelected(bubblesOn).Shrink(0).
				Label(tl("段评气泡")).Tooltip(tl("显示或隐藏正文段尾评论数气泡"))
			if bubblesOn {
				bub.Background(rp.accent.Alpha(0.13)).Border(1, rp.accent.Alpha(0.38))
			} else {
				bub.Background(onOff(bub.Hovered(), rp.hover, rp.chrome)).Border(1, rp.hairline)
			}
			bub.Children(func() {
				ui.Text(c, tl(onOff(bubblesOn, "气泡开", "气泡关"))).FontSize(11).
					FontWeight(onOff(bubblesOn, 600, 500)).TextColor(onOff(bubblesOn, rp.accent, rp.muted)).SingleLine()
			})
			if bub.Clicked() {
				a.fqReaderToggleParaBubbles(false)
			}
		}
		layoutTip := onOff(isModal, "切换为右侧栏", "切换为居中弹窗")
		layoutLbl := onOff(isModal, "右侧栏", "居中弹窗")
		layoutIcon := onOff(isModal, fqIconDockRight, fqIconModalCenter)
		modeBtn := ui.ButtonBase(c.Key("fq-cm-hdr-layout")).Row().Height(24).PaddingX(8).Gap(4).Radius(6).
			AlignItems(ui.Center).FocusRing(false).Shrink(0).
			Label(tl(layoutTip)).Tooltip(tl(layoutTip))
		modeBtn.Background(onOff(modeBtn.Hovered(), rp.hover, rp.chrome)).Border(1, rp.hairline)
		modeBtn.Children(func() {
			ui.Icon(c, layoutIcon).Size(11.5, 11.5).TextColor(onOff(modeBtn.Hovered(), rp.strong, rp.muted))
			ui.Text(c, tl(layoutLbl)).FontSize(11).FontWeight(500).
				TextColor(onOff(modeBtn.Hovered(), rp.strong, rp.muted)).SingleLine()
		})
		if modeBtn.Clicked() {
			a.fqSetCommentsLayout(onOff(isModal, fqCommentsLayoutDocked, fqCommentsLayoutModal))
		}
		if fqReaderIconBtn(c.Key("fq-rd-cm-close"), rp, iconClose, 13, false, "关闭").Clicked() {
			a.fqReaderCloseComments()
		}
	})

	if p, cm := a.fqReaderPluginComments(rd); p != nil {
		ui.Box(c).Height(1).Background(rp.hairline)
		ui.Scroll(c.Key("fq-rd-cm-plugin")).Fill().Padding(12, 16, 16, 16).Children(func() {
			a.pluginCommentsSection(c, p, cm, "")
		})
		return
	}
	if !isBuiltin {
		ui.Box(c).Height(1).Background(rp.hairline)
		a.fqCustomSourceCommentsNotice(c, rp)
		return
	}

	// Scope segmented tabs: 段评 / 本章 / 书评
	ui.Row(c.Key("fq-rd-cm-scopes")).Padding(0, 14, 10, 14).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Grow(1).Padding(2).Gap(2).Radius(9).Background(rp.chrome).Border(1, rp.hairline).Children(func() {
			tabs := []struct {
				scope fqCommentScope
				key   string
				label string
			}{
				{fqCommentScopePara, "para", "段评"},
				{fqCommentScopeChapter, "chapter", "本章"},
				{fqCommentScopeBook, "book", "书评"},
			}
			for _, tb := range tabs {
				active := cs.scope == tb.scope
				btn := ui.ButtonBase(c.Key("fq-cm-tab:" + tb.key)).Grow(1).Basis(0).Height(26).Radius(7).
					Center().FocusRing(false).AccessSelected(active).Label(tl(tb.label))
				if active {
					btn.Background(rp.accent)
				} else if btn.Hovered() {
					btn.Background(rp.hover)
				}
				btn.Children(func() {
					ui.Text(c, tl(tb.label)).FontSize(12).FontWeight(onOff(active, 600, 500)).
						TextColor(onOff(active, white, rp.muted)).SingleLine()
				})
				if btn.Clicked() && cs.scope != tb.scope {
					a.fqReaderSelectCommentScope(tb.scope)
				}
			}
		})
	})
	ui.Box(c).Height(1).Background(rp.hairline)

	switch cs.scope {
	case fqCommentScopePara:
		a.fqReaderParaScopeView(c, f, rd, rp)
	case fqCommentScopeChapter:
		a.fqReaderChapterScopeView(c, f, rd, rp)
	default:
		bookScore := ""
		if d := f.detailFor(rd.sourceID, rd.bookID); d != nil {
			bookScore = d.currentSummary().Score
		}
		a.fqCommentThreadView(c, f, &cs.bookThread, rp, "rd-book", bookScore,
			func(srt int) {
				if cs.bookThread.effectiveSort() != srt {
					cs.bookThread.sort = srt
					a.fqLoadReaderBookComments(true)
				}
			},
			func() { a.fqLoadReaderBookComments(true) },
			func() { a.fqLoadReaderBookComments(false) },
			nil,
		)
	}
}

func (a *app) fqCustomSourceCommentsNotice(c *ui.Context, rp fqReaderPalette) {
	ui.Column(c.Key("fq-cm-custom-notice")).Grow(1).Center().Gap(10).Padding(28).Children(func() {
		ui.Box(c).Size(44, 44).Radius(22).Center().Background(rp.hover).Children(func() {
			ui.Icon(c, fqIconComment).Size(20, 20).TextColor(rp.faint)
		})
		ui.Text(c, tl("仅内置番茄小说书源支持同步 App 评论")).FontSize(13).FontWeight(600).
			TextColor(rp.muted).TextAlign(ui.Center).LineHeight(1.5)
	})
}

func (a *app) fqReaderCommentedParas(rd *fqReaderState) []int {
	if rd == nil || rd.chapter == nil || rd.comments.summary == nil {
		return nil
	}
	var out []int
	for i := range rd.trimmedParas {
		if meta, ok := rd.paragraphCommentMeta(i); ok && meta.Count > 0 {
			out = append(out, i)
		}
	}
	return out
}

func (a *app) fqReaderStepCommentedPara(delta int) {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	commented := a.fqReaderCommentedParas(rd)
	if len(commented) == 0 {
		return
	}
	cur := rd.comments.paraIdx
	target := commented[0]
	if delta > 0 {
		found := false
		for _, idx := range commented {
			if idx > cur {
				target = idx
				found = true
				break
			}
		}
		if !found {
			target = commented[0]
		}
	} else {
		found := false
		for i := len(commented) - 1; i >= 0; i-- {
			if commented[i] < cur {
				target = commented[i]
				found = true
				break
			}
		}
		if !found {
			target = commented[len(commented)-1]
		}
	}
	paged := a.fqIsPagedMode()
	rd.jumpToParagraph(target, true, paged)
	a.fqReaderOpenParagraphComments(target)
}

func (a *app) fqReaderParaScopeView(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette) {
	cs := &rd.comments
	paraIdx := cs.paraIdx
	if rd.chapter != nil && len(rd.trimmedParas) > 0 {
		paraIdx = max(0, min(len(rd.trimmedParas)-1, paraIdx))
	} else {
		paraIdx = 0
	}
	quote := strings.TrimSpace(cs.paraThread.paraQuote)
	if rd.chapter != nil && paraIdx < len(rd.trimmedParas) && strings.TrimSpace(rd.trimmedParas[paraIdx]) != "" {
		quote = rd.trimmedParas[paraIdx]
	}
	hasCommented := len(a.fqReaderCommentedParas(rd)) > 0

	header := func() {
		ui.Column(c.Key("fq-cm-para-quote")).Margin(0, 0, 8, 0).Padding(10, 12).Gap(6).Radius(10).
			Background(rp.chrome).Border(1, rp.hairline).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("第 %d 段", paraIdx+1))).FontSize(11.5).FontWeight(700).TextColor(rp.accent).SingleLine()
				loc := ui.ButtonBase(c.Key("fq-cm-para-loc")).Height(22).PaddingX(7).Radius(6).Center().
					FocusRing(false).Label(tl("定位段落"))
				if loc.Hovered() {
					loc.Background(rp.hover)
				}
				loc.Children(func() {
					ui.Text(c, tl("定位段落")).FontSize(10.5).TextColor(rp.muted).SingleLine()
				})
				if loc.Clicked() {
					rd.jumpToParagraph(paraIdx, true, a.fqIsPagedMode())
				}
				ui.Spacer(c)
				if hasCommented {
					prev := ui.ButtonBase(c.Key("fq-cm-para-prev")).Height(22).PaddingX(7).Radius(6).Center().
						FocusRing(false).Border(1, rp.hairline).Label(tl("上一段评"))
					prev.Background(onOff(prev.Hovered(), rp.hover, rp.popover))
					prev.Children(func() {
						ui.Text(c, tl("上一段")).FontSize(10.5).TextColor(rp.text).SingleLine()
					})
					if prev.Clicked() {
						a.fqReaderStepCommentedPara(-1)
					}
					next := ui.ButtonBase(c.Key("fq-cm-para-next")).Height(22).PaddingX(7).Radius(6).Center().
						FocusRing(false).Border(1, rp.hairline).Label(tl("下一段评"))
					next.Background(onOff(next.Hovered(), rp.hover, rp.popover))
					next.Children(func() {
						ui.Text(c, tl("下一段")).FontSize(10.5).TextColor(rp.text).SingleLine()
					})
					if next.Clicked() {
						a.fqReaderStepCommentedPara(1)
					}
				}
			})
			if quote != "" {
				ui.Row(c).Gap(8).AlignItems(ui.Stretch).Children(func() {
					ui.Box(c).Width(2.5).Radius(1.25).Background(rp.accent.Alpha(0.55))
					rawText(c, quote).FontSize(12).LineHeight(1.45).TextColor(rp.muted).MaxLines(3).
						Grow(1).Shrink(1).MinWidth(0)
				})
			}
		})
	}

	a.fqCommentThreadView(c, f, &cs.paraThread, rp, "rd-para", "",
		func(srt int) {
			if cs.paraThread.effectiveSort() != srt {
				cs.paraThread.sort = srt
				a.fqLoadReaderParaComments(true)
			}
		},
		func() { a.fqLoadReaderParaComments(true) },
		func() { a.fqLoadReaderParaComments(false) },
		header,
	)
}

func (a *app) fqReaderChapterScopeView(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette) {
	cs := &rd.comments
	type hotPara struct {
		paraIdx int
		meta    fq.ParagraphCommentMeta
	}
	var hotList []hotPara
	if rd.chapter != nil && cs.summary != nil && cs.summaryItemID == rd.itemID {
		for i := range rd.trimmedParas {
			if meta, ok := rd.paragraphCommentMeta(i); ok && meta.Count > 0 {
				hotList = append(hotList, hotPara{paraIdx: i, meta: meta})
			}
		}
		slices.SortFunc(hotList, func(x, y hotPara) int {
			if x.meta.Count != y.meta.Count {
				return y.meta.Count - x.meta.Count
			}
			return x.paraIdx - y.paraIdx
		})
	}

	header := func() {
		if len(hotList) == 0 {
			return
		}
		limit := len(hotList)
		if !cs.allParas && limit > fqHotParaPreviewMax {
			limit = fqHotParaPreviewMax
		}
		ui.Column(c.Key("fq-cm-hot-paras")).Margin(0, 0, 10, 0).Padding(10, 12).Gap(7).Radius(10).
			Background(rp.chrome).Border(1, rp.hairline).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl("本章热评段落")).FontSize(12).FontWeight(700).TextColor(rp.strong).SingleLine()
				ui.Spacer(c)
				ui.Text(c, tl(fmt.Sprintf("%d 段有评论", len(hotList)))).FontSize(11).TextColor(rp.faint).SingleLine()
			})
			for _, hp := range hotList[:limit] {
				idx := hp.paraIdx
				snippet := rd.paragraphExcerpt(idx)
				row := ui.ButtonBase(c.Key(fmt.Sprintf("fq-hot-para:%d", idx))).
					Row().Padding(6, 8).Gap(8).Radius(8).AlignItems(ui.Center).FocusRing(false).
					Label(rawStr(fqFirstNonEmpty(snippet, fmt.Sprintf("第 %d 段", idx+1))))
				row.Background(onOff(row.Hovered(), rp.hover, rp.popover)).Border(1, rp.hairline)
				row.Children(func() {
					ui.Text(c, tl(fmt.Sprintf("P%d", idx+1))).FontSize(10.5).FontWeight(700).TextColor(rp.accent).Shrink(0).SingleLine()
					rawText(c, fqFirstNonEmpty(snippet, "…")).FontSize(11.5).TextColor(rp.text).
						SingleLine().Grow(1).Shrink(1).MinWidth(0)
					if hp.meta.IsAuthorComment {
						ui.Row(c).Height(17).PaddingX(5).Radius(4).AlignItems(ui.Center).
							Background(rp.accent.Alpha(0.14)).Shrink(0).Children(func() {
							ui.Text(c, tl("作者")).FontSize(9.5).FontWeight(700).TextColor(rp.accent).SingleLine()
						})
					}
					rawText(c, fqFormatCompactCount(int64(hp.meta.Count))).FontSize(11).FontWeight(600).
						TextColor(rp.muted).Shrink(0).SingleLine()
				})
				if row.Clicked() {
					rd.jumpToParagraph(idx, true, a.fqIsPagedMode())
					a.fqReaderOpenParagraphComments(idx)
				}
			}
			if len(hotList) > fqHotParaPreviewMax {
				moreLbl := onOff(cs.allParas, "收起段落列表", "展开全部热评段落")
				toggle := ui.ButtonBase(c.Key("fq-hot-para-more")).Height(24).Radius(6).Center().
					FocusRing(false).Label(tl(moreLbl))
				if toggle.Hovered() {
					toggle.Background(rp.hover)
				}
				toggle.Children(func() {
					ui.Text(c, tl(moreLbl)).FontSize(11).FontWeight(500).TextColor(rp.accent).SingleLine()
				})
				if toggle.Clicked() {
					cs.allParas = !cs.allParas
				}
			}
		})
	}

	a.fqCommentThreadView(c, f, &cs.chapThread, rp, "rd-chap", "",
		func(srt int) {
			if cs.chapThread.effectiveSort() != srt {
				cs.chapThread.sort = srt
				a.fqLoadReaderChapterComments(true)
			}
		},
		func() { a.fqLoadReaderChapterComments(true) },
		func() { a.fqLoadReaderChapterComments(false) },
		header,
	)
}

// --- Book Detail Reviews Sheet (`fq_ui.go` entry) ---

func (a *app) fqDetailReviewsOverlay(c *ui.Context, f *fqApp, d *fqDetailState) {
	if d == nil || !d.reviewsOpen {
		return
	}
	winW, _ := a.fqRoom(c)
	rp := fqReaderPaletteFor("follow", pal)
	drawerW := min(float32(440), max(float32(300), winW-40))

	scrim := ui.ButtonBase(c.Key("fq-det-rev-scrim")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
		Background(rp.scrim).ZIndex(55).FocusRing(false).Label(tl("关闭书评"))
	if scrim.Clicked() {
		d.reviewsOpen = false
	}

	ui.Column(c.Key("fq-det-rev-drawer")).Absolute().Top(0).Bottom(0).Right(0).Width(drawerW).
		Background(rp.popover).Border(1, rp.hairline).Shadow(-12, 0, 36, -8, rp.shadow).ZIndex(60).Children(func() {
		sum := d.currentSummary()
		ui.Row(c.Key("fq-det-rev-hdr")).Padding(14, 14, 12, 18).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("书评")).FontSize(16).FontWeight(700).TextColor(rp.strong).SingleLine()
			if sum.Title != "" {
				rawText(c, sum.Title).FontSize(12).TextColor(rp.muted).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Spacer(c)
			}
			if fqReaderIconBtn(c.Key("fq-det-rev-close"), rp, iconClose, 13.5, false, "关闭").Clicked() {
				d.reviewsOpen = false
			}
		})
		ui.Box(c).Height(1).Background(rp.hairline)

		if fqNormSource(d.sourceID) != fq.BuiltinSourceID {
			a.fqCustomSourceCommentsNotice(c, rp)
			return
		}

		a.fqCommentThreadView(c, f, &d.reviews, rp, "det-book", sum.Score,
			func(srt int) {
				if d.reviews.effectiveSort() != srt {
					d.reviews.sort = srt
					a.fqLoadDetailReviews(d, true)
				}
			},
			func() { a.fqLoadDetailReviews(d, true) },
			func() { a.fqLoadDetailReviews(d, false) },
			nil,
		)
	})
}

// --- Shared Comment Thread View (Sort Bar, Score Header, Comment Cards, Replies, Likes) ---

func (a *app) fqCommentThreadView(
	c *ui.Context,
	f *fqApp,
	th *fqCommentThread,
	rp fqReaderPalette,
	idPrefix string,
	fallbackScore string,
	onSort func(int),
	onRefresh func(),
	onMore func(),
	topSlot func(),
) {
	curSort := th.effectiveSort()
	now := c.Now()
	if now.IsZero() {
		now = time.Now()
	}

	// Sub-toolbar: total / score + 最热/最新 sort pills + refresh
	ui.Row(c.Key("fq-cm-sortbar:"+idPrefix)).Padding(8, 14, 8, 16).Gap(8).AlignItems(ui.Center).Children(func() {
		scoreText, _ := fqCommentScoreDisplay(fqFirstNonEmpty(th.score, fallbackScore))
		if scoreText != "" {
			ui.Row(c).Height(22).PaddingX(7).Gap(3).Radius(6).AlignItems(ui.Center).
				Background(ui.Hex("#e6a23c").Alpha(0.15)).Children(func() {
				rawText(c, "★ "+scoreText).FontSize(11.5).FontWeight(700).TextColor(ui.Hex("#e6a23c")).SingleLine()
			})
		}
		if th.loaded && th.total > 0 {
			ui.Text(c, tl(fmt.Sprintf("共 %s 条", fqFormatCompactCount(th.total)))).
				FontSize(11.5).TextColor(rp.muted).SingleLine()
		}
		ui.Spacer(c)

		ui.Row(c.Key("fq-cm-sort-seg:"+idPrefix)).Padding(2).Gap(2).Radius(8).
			Background(rp.chrome).Border(1, rp.hairline).Children(func() {
			sorts := []struct {
				val   int
				key   string
				label string
			}{
				{fq.CommentSortHot, "hot", "最热"},
				{fq.CommentSortLatest, "latest", "最新"},
			}
			for _, s := range sorts {
				active := curSort == s.val
				sb := ui.ButtonBase(c.Key("fq-cm-sort:" + idPrefix + ":" + s.key)).Height(22).PaddingX(10).Radius(6).
					Center().FocusRing(false).AccessSelected(active).Label(tl(s.label))
				if active {
					sb.Background(rp.accent)
				} else if sb.Hovered() {
					sb.Background(rp.hover)
				}
				sb.Children(func() {
					ui.Text(c, tl(s.label)).FontSize(11).FontWeight(onOff(active, 600, 500)).
						TextColor(onOff(active, white, rp.muted)).SingleLine()
				})
				if sb.Clicked() && onSort != nil {
					onSort(s.val)
				}
			}
		})

		a.fqCommentScaleButtons(c, rp, idPrefix)
		if onRefresh != nil {
			if refreshIconButton(c.Key("fq-cm-ref:"+idPrefix), 12.5, rp.muted, "刷新评论").Clicked() {
				onRefresh()
			}
		}
	})

	// Signed-out actionable prompt when user clicks Like without a Fanqie session
	if th.authPrompt && (f == nil || f.svc == nil || !f.svc.AuthStatus().Authenticated) {
		ui.Row(c.Key("fq-cm-auth-bar:"+idPrefix)).Margin(0, 12, 8, 12).Padding(8, 10).Gap(8).Radius(9).
			AlignItems(ui.Center).Background(rp.accent.Alpha(0.10)).Border(1, rp.accent.Alpha(0.32)).Children(func() {
			ui.Text(c, tl("请先登录番茄账号后再点赞评论")).FontSize(11.5).TextColor(rp.text).
				Grow(1).Shrink(1).MinWidth(0)
			if fqReaderSmallBtn(c.Key("fq-cm-auth-login:"+idPrefix), rp, "登录账号", true).Clicked() {
				th.authPrompt = false
				a.fqOpenAuthDialog()
			}
			if fqReaderIconBtn(c.Key("fq-cm-auth-x:"+idPrefix), rp, iconClose, 11, false, "关闭").Clicked() {
				th.authPrompt = false
			}
		})
	}

	ui.Box(c).Height(1).Background(rp.hairline)

	if th.scroll.reachedEnd() && len(th.items) > 0 && th.hasMore && !th.loading && th.err == "" && onMore != nil {
		onMore()
	}

	// Scrollable body
	ui.Scroll(c.Key("fq-cm-list:"+idPrefix+":"+th.targetKey)).Grow(1).MinHeight(0).
		TrackScroll(&th.scroll.ScrollState).Padding(10, 12, 22, 12).Gap(8).Children(func() {
		if topSlot != nil {
			topSlot()
		}

		switch {
		case th.loading && len(th.items) == 0:
			ui.Column(c.Key("fq-cm-loading:"+idPrefix)).Padding(36, 16).Center().Gap(8).Children(func() {
				ui.Text(c, tl("正在加载评论…")).FontSize(12.5).TextColor(rp.muted)
			})
		case th.err != "" && len(th.items) == 0:
			ui.Column(c.Key("fq-cm-err:"+idPrefix)).Padding(24, 12).Center().Gap(10).Children(func() {
				rawText(c, th.err).FontSize(12).TextColor(rp.muted).TextAlign(ui.Center).MaxLines(3)
				if onRefresh != nil {
					if fqReaderSmallBtn(c.Key("fq-cm-retry:"+idPrefix), rp, "重试", true).Clicked() {
						onRefresh()
					}
				}
			})
		case th.loaded && len(th.items) == 0:
			ui.Column(c.Key("fq-cm-empty:"+idPrefix)).Padding(36, 16).Center().Gap(8).Children(func() {
				ui.Icon(c, fqIconComment).Size(24, 24).TextColor(rp.faint)
				ui.Text(c, tl("暂无评论")).FontSize(13).FontWeight(600).TextColor(rp.muted)
			})
		default:
			for _, cm := range th.items {
				a.fqCommentCard(c, f, th, rp, idPrefix, cm, now)
			}

			// Pagination footer
			foot := ui.Column(c.Key("fq-cm-foot:"+idPrefix)).Padding(10, 8, 8, 8).Center().Gap(8).Children(func() {
				switch {
				case th.loading:
					ui.Text(c, tl("正在加载更多评论…")).FontSize(11.5).TextColor(rp.faint)
				case th.err != "":
					rawText(c, th.err).FontSize(11.5).TextColor(rp.muted).TextAlign(ui.Center).MaxLines(2)
					if onMore != nil {
						if fqReaderSmallBtn(c.Key("fq-cm-more-retry:"+idPrefix), rp, "重试", false).Clicked() {
							onMore()
						}
					}
				case th.hasMore && onMore != nil:
					if fqReaderSmallBtn(c.Key("fq-cm-more:"+idPrefix), rp, "加载更多", false).Clicked() {
						onMore()
					}
				case th.loaded && len(th.items) > 0:
					ui.Text(c, tl("没有更多评论了")).FontSize(11).TextColor(rp.faint)
				}
			})
			if onMore != nil {
				th.auto.load(c, foot, len(th.items), th.hasMore && !th.loading && th.err == "", onMore)
			}
		}
	})
}

func (a *app) fqCommentAvatar(c *ui.Context, f *fqApp, rp fqReaderPalette, avatarURL, author string, size float32) {
	box := ui.Box(c).Size(size, size).Radius(size / 2).Clip().Center().
		Background(rp.accent.Alpha(0.14)).Shrink(0)
	box.Children(func() {
		if f != nil && f.img != nil && avatarURL != "" {
			if bmp := f.img.getSized(avatarURL, thumbEdge); bmp != nil {
				ui.Image(c, bmp).Fill().Fit(ui.Cover)
				return
			}
		}
		initial := "友"
		if r, w := utf8.DecodeRuneInString(strings.TrimSpace(author)); w > 0 {
			initial = string(r)
		}
		rawText(c, initial).FontSize(size * 0.44).FontWeight(700).TextColor(rp.accent).SingleLine()
	})
}

func (a *app) fqCommentCard(c *ui.Context, f *fqApp, th *fqCommentThread, rp fqReaderPalette, idPrefix string, cm fq.Comment, now time.Time) {
	fs := a.fqCommentSize
	ui.Column(c.Key("fq-cm-card:"+idPrefix+":"+cm.ID)).Padding(11, 12).Gap(7).Radius(11).
		Background(rp.chrome).Border(1, rp.hairline).Children(func() {
		// Author row: avatar + nickname + badges + star score
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			a.fqCommentAvatar(c, f, rp, cm.AvatarURL, cm.Author, fs(26))
			ui.Row(c).Gap(5).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).Wrap().Children(func() {
				rawText(c, cm.Author).FontSize(fs(12.5)).FontWeight(600).TextColor(rp.strong).
					SingleLine().Shrink(1).MinWidth(0)
				if cm.IsAuthor {
					ui.Row(c).Height(fs(17)).PaddingX(5).Radius(4).AlignItems(ui.Center).
						Background(rp.accent).Shrink(0).Children(func() {
						ui.Text(c, tl("作者")).FontSize(fs(9.5)).FontWeight(700).TextColor(white).SingleLine()
					})
				}
				if cm.AuthorPin {
					ui.Row(c).Height(fs(17)).PaddingX(5).Radius(4).AlignItems(ui.Center).
						Background(rp.accent.Alpha(0.14)).Shrink(0).Children(func() {
						ui.Text(c, tl("置顶")).FontSize(fs(9.5)).FontWeight(600).TextColor(rp.accent).SingleLine()
					})
				}
				if cm.UserBadge != "" {
					ui.Row(c).Height(fs(17)).PaddingX(5).Radius(4).AlignItems(ui.Center).
						Background(rp.hover).Shrink(0).Children(func() {
						rawText(c, cm.UserBadge).FontSize(fs(9.5)).TextColor(rp.muted).SingleLine()
					})
				}
			})
			if _, stars := fqCommentScoreDisplay(cm.Score); stars > 0 {
				rawText(c, strings.Repeat("★", stars)).FontSize(fs(10.5)).TextColor(ui.Hex("#e6a23c")).Shrink(0).SingleLine()
			}
		})

		if cm.ScoreSuffixText != "" {
			rawText(c, cm.ScoreSuffixText).FontSize(fs(10.5)).TextColor(rp.faint).SingleLine()
		}

		// Comment body text (foldable when long)
		if cm.Text != "" {
			isLong := utf8.RuneCountInString(cm.Text) > fqCommentTextFoldLen || strings.Count(cm.Text, "\n") > 6
			expanded := th.expanded[cm.ID]
			txt := rawText(c, cm.Text).FontSize(fs(12.5)).LineHeight(1.52).TextColor(rp.text).
				Selectable().SelectionColor(rp.accent.Alpha(0.28))
			if isLong && !expanded {
				txt.MaxLines(6)
			}
			if isLong {
				lbl := onOff(expanded, "收起", "展开全文")
				eb := ui.ButtonBase(c.Key("fq-cm-exp:" + cm.ID)).FocusRing(false).Label(tl(lbl))
				eb.Children(func() {
					ui.Text(c, tl(lbl)).FontSize(fs(11.5)).FontWeight(500).TextColor(rp.accent).SingleLine()
				})
				if eb.Clicked() {
					if th.expanded == nil {
						th.expanded = map[string]bool{}
					}
					th.expanded[cm.ID] = !expanded
				}
			}
		}

		// Attached comment images
		if len(cm.Images) > 0 {
			a.fqCommentImages(c, f, rp, "img", cm.Images, 76, rp.popover)
		}

		// Footer: timestamp, author-liked pill, reply toggle, like button
		rt := th.replies[cm.ID]
		replyTotal := cm.ReplyCount
		if rt != nil && rt.total > replyTotal {
			replyTotal = rt.total
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if !cm.CreatedAt.IsZero() {
				if when := ago(cm.CreatedAt, now); when != "" {
					ui.Text(c, tl(when)).FontSize(fs(10.5)).TextColor(rp.faint).SingleLine()
				}
			}
			if cm.AuthorDigg {
				ui.Row(c).Height(fs(17)).PaddingX(5).Radius(4).AlignItems(ui.Center).
					Background(rp.accent.Alpha(0.11)).Children(func() {
					ui.Text(c, tl("作者赞过")).FontSize(fs(9.5)).FontWeight(600).TextColor(rp.accent).SingleLine()
				})
			}
			ui.Spacer(c)

			if replyTotal > 0 || (rt != nil && len(rt.items) > 0) {
				repOpen := rt != nil && rt.open
				repLabel := fmt.Sprintf("展开 %d 条回复", replyTotal)
				if repOpen {
					repLabel = "收起回复"
				}
				rb := ui.ButtonBase(c.Key("fq-cm-rep-btn:" + cm.ID)).Row().Height(fs(24)).PaddingX(8).Gap(4).
					Radius(6).AlignItems(ui.Center).FocusRing(false).AccessSelected(repOpen).Label(tl(repLabel))
				if rb.Hovered() || repOpen {
					rb.Background(rp.hover)
				}
				rb.Children(func() {
					ui.Text(c, tl(repLabel)).FontSize(fs(11)).FontWeight(500).
						TextColor(onOff(repOpen, rp.accent, rp.muted)).SingleLine()
				})
				if rb.Clicked() {
					a.fqToggleCommentReplies(f, th, cm)
				}
			}

			likeBtn := ui.ButtonBase(c.Key("fq-cm-like:" + cm.ID)).Row().Height(fs(24)).PaddingX(8).Gap(4).
				Radius(6).AlignItems(ui.Center).FocusRing(false).AccessSelected(cm.UserDigg).
				Label(tl(onOff(cm.UserDigg, "取消点赞", "点赞")))
			if cm.UserDigg {
				likeBtn.Background(rp.accent.Alpha(0.14))
			} else if likeBtn.Hovered() {
				likeBtn.Background(rp.hover)
			}
			likeFg := onOff(cm.UserDigg, rp.accent, rp.muted)
			likeBtn.Children(func() {
				ui.Icon(c, onOff(cm.UserDigg, fqIconThumbF, fqIconThumbUp)).Size(fs(12), fs(12)).TextColor(likeFg)
				if cm.Likes > 0 {
					rawText(c, fqFormatCompactCount(cm.Likes)).FontSize(fs(11)).
						FontWeight(onOff(cm.UserDigg, 600, 500)).TextColor(likeFg).SingleLine()
				} else {
					ui.Text(c, tl("赞")).FontSize(fs(11)).TextColor(likeFg).SingleLine()
				}
			})
			if likeBtn.Clicked() {
				a.fqToggleLikeComment(f, th, cm.ID)
			}
		})

		// Expandable 楼中楼 floor replies
		if rt != nil && rt.open {
			a.fqCommentRepliesBlock(c, f, th, rp, cm, rt, now)
		}
	})
}

func (a *app) fqCommentRepliesBlock(c *ui.Context, f *fqApp, th *fqCommentThread, rp fqReaderPalette, parent fq.Comment, rt *fqReplyThread, now time.Time) {
	fs := a.fqCommentSize
	ui.Column(c.Key("fq-cm-replies:"+parent.ID)).Margin(2, 0, 0, 0).Padding(8, 10).Gap(7).Radius(8).
		Background(rp.popover).Border(1, rp.hairline).Children(func() {
		for _, rep := range rt.items {
			ui.Column(c.Key("rep:" + rep.ID)).Gap(3).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Wrap().Children(func() {
					a.fqCommentAvatar(c, f, rp, rep.AvatarURL, rep.Author, fs(18))
					rawText(c, rep.Author).FontSize(fs(11.5)).FontWeight(600).TextColor(rp.strong).SingleLine()
					if rep.IsAuthor {
						ui.Row(c).Height(fs(15)).PaddingX(4).Radius(3).AlignItems(ui.Center).
							Background(rp.accent).Children(func() {
							ui.Text(c, tl("作者")).FontSize(fs(9)).FontWeight(700).TextColor(white).SingleLine()
						})
					}
					if rep.ReplyTo != "" {
						ui.Text(c, tl("回复")).FontSize(fs(11)).TextColor(rp.faint).SingleLine()
						rawText(c, "@"+rep.ReplyTo).FontSize(fs(11)).FontWeight(500).TextColor(rp.muted).SingleLine()
					}
				})
				if rep.Text != "" {
					rawText(c, rep.Text).FontSize(fs(12)).LineHeight(1.46).TextColor(rp.text).
						Selectable().SelectionColor(rp.accent.Alpha(0.26))
				}
				if len(rep.Images) > 0 {
					a.fqCommentImages(c, f, rp, "rimg", rep.Images, 56, rp.chrome)
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if !rep.CreatedAt.IsZero() {
						if when := ago(rep.CreatedAt, now); when != "" {
							ui.Text(c, tl(when)).FontSize(fs(10)).TextColor(rp.faint).SingleLine()
						}
					}
					if rep.Likes > 0 {
						ui.Spacer(c)
						ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, fqIconThumbUp).Size(fs(10.5), fs(10.5)).TextColor(rp.faint)
							rawText(c, fqFormatCompactCount(rep.Likes)).FontSize(fs(10)).TextColor(rp.faint).SingleLine()
						})
					}
				})
			})
		}

		switch {
		case rt.loading:
			ui.Text(c, tl("正在加载回复…")).FontSize(fs(11)).TextColor(rp.faint)
		case rt.err != "":
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				rawText(c, rt.err).FontSize(fs(11)).TextColor(rp.muted).Grow(1).Shrink(1).MinWidth(0).SingleLine()
				if fqReaderSmallBtn(c.Key("fq-rep-retry:"+parent.ID), rp, "重试", false).Clicked() {
					a.fqLoadMoreReplies(f, th, parent, len(rt.items) == 0)
				}
			})
		case rt.hasMore:
			moreBtn := ui.ButtonBase(c.Key("fq-rep-more:" + parent.ID)).Height(fs(24)).PaddingX(8).Radius(6).
				Center().FocusRing(false).Label(tl("加载更多回复"))
			if moreBtn.Hovered() {
				moreBtn.Background(rp.hover)
			}
			moreBtn.Children(func() {
				ui.Text(c, tl("加载更多回复")).FontSize(fs(11)).FontWeight(500).TextColor(rp.accent).SingleLine()
			})
			if moreBtn.Clicked() {
				a.fqLoadMoreReplies(f, th, parent, false)
			}
			rt.auto.load(c, moreBtn, len(rt.items), !rt.loading && rt.err == "", func() { a.fqLoadMoreReplies(f, th, parent, false) })
		case rt.loaded && len(rt.items) == 0:
			ui.Text(c, tl("暂无回复")).FontSize(fs(11)).TextColor(rp.faint)
		}
	})
}

// fqCommentImages lays out a comment's or a reply's pictures as edge-point
// thumbnails; a click opens them all in the picture viewer at the one
// clicked, to page through, zoom and save (#946).
func (a *app) fqCommentImages(c *ui.Context, f *fqApp, rp fqReaderPalette, key string, imgs []fq.CommentImage, edge float32, bg ui.Color) {
	ui.Row(c).Gap(edge / 12).Wrap().Children(func() {
		for i, img := range imgs {
			thumb := fqFirstNonEmpty(img.ThumbURL, img.URL)
			b := ui.ButtonBase(c.Key(fmt.Sprintf("%s:%d", key, i))).Size(edge, edge).Radius(edge/9).Clip().
				Background(bg).Border(1, rp.hairline).FocusRing(false).Cursor(ui.CursorPointer).
				Label(tl(fmt.Sprintf("查看第 %d 张评论图片", i+1)))
			if b.Hovered() {
				b.Border(1, rp.accent.Alpha(0.5))
			}
			b.Children(func() {
				if f != nil && f.img != nil && thumb != "" {
					if bmp := f.img.getSized(thumb, thumbEdge); bmp != nil {
						ui.Image(c, bmp).Fill().Fit(ui.Cover)
						return
					}
				}
				ui.Box(c).Fill().Center().Children(func() {
					ui.Text(c, tl("图片")).FontSize(10.5).TextColor(rp.faint)
				})
			})
			if b.Clicked() && f != nil {
				pics := make([]dy.CommentPic, len(imgs))
				for j, im := range imgs {
					pics[j] = dy.CommentPic{Thumb: fqFirstNonEmpty(im.ThumbURL, im.URL), Origin: im.URL}
				}
				a.openPicViewer(f.img, pics, i)
			}
		}
	})
}

// fqCommentSize is a comment list's size v at 评论字号 (#946).
func (a *app) fqCommentSize(v float32) float32 { return v * a.fqCommentScale() }

// fqCommentScaleButtons are A− and A+, the 评论字号 a step smaller or larger
// for every comment list (#946); each is dimmed at its end of the steps.
func (a *app) fqCommentScaleButtons(c *ui.Context, rp fqReaderPalette, idPrefix string) {
	pct := normalizeFQCommentScale(a.fqCommentScalePct)
	ui.Row(c.Key("fq-cm-scale:" + idPrefix)).Gap(2).AlignItems(ui.Center).Children(func() {
		for _, s := range []struct {
			key, text, label string
			d                int
			can              bool
		}{
			{"smaller", "A−", "缩小评论字号", -1, pct > fqCommentScales[0]},
			{"larger", "A+", "放大评论字号", 1, pct < fqCommentScales[len(fqCommentScales)-1]},
		} {
			b := ui.ButtonBase(c.Key("fq-cm-scale:" + idPrefix + ":" + s.key)).Height(22).PaddingX(6).Radius(6).Center().
				FocusRing(false).Label(tl(s.label)).Tooltip(tl(fmt.Sprintf("评论字号 %d%%", pct)))
			if !s.can {
				b.Disabled(true)
			} else if b.Hovered() {
				b.Background(rp.hover)
			}
			b.Children(func() {
				rawText(c, s.text).FontSize(onOff[float32](s.d > 0, 12.5, 11)).FontWeight(600).
					TextColor(onOff(s.can, rp.muted, rp.faint)).SingleLine()
			})
			if s.can && b.Clicked() {
				a.fqStepCommentScale(s.d)
			}
		}
	})
}
