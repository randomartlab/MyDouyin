// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
	"douyin/internal/fq/tts"
)

func TestFQReaderDualPageSpreadNavigationSpinePersistenceAndChapterTurn(t *testing.T) {
	const bookID = "7200000000000090001"
	const ch1ID = "7200000000000090101"
	const ch2ID = "7200000000000090102"

	ch1Paras := makeFQParagraphs(42, "双页首章")
	ch2Paras := makeFQParagraphs(16, "双页次章")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "双页长卷", "墨生", "第一章 展开书页", "", ch2ID, ch1Paras, map[string]any{"order": 1}))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "双页长卷", "墨生", "第二章 翻过书脊", ch1ID, "", ch2Paras, map[string]any{"order": 2}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	a.settingsFile = settingsPath
	tt.SetSize(1280, 760)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()
	tt.Frame()

	if err := tt.Click("排版"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("双页书脊中缝") {
		t.Fatal("spine style row should stay hidden outside dual-page mode")
	}

	if err := tt.Click("双页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.fqPageModeValue() != fqPageModeDouble {
		t.Fatalf("pageMode = %q, want %q", a.fqPageModeValue(), fqPageModeDouble)
	}
	for _, lbl := range []string{"双页书脊中缝", "书脊", "细线", "无界"} {
		if !tt.HasText(lbl) {
			t.Fatalf("missing spine control %q in typography popover; texts=%q", lbl, tt.Texts())
		}
	}
	if a.fqSpineStyleValue() != fqSpineCrease {
		t.Fatalf("default spine style = %q, want %q", a.fqSpineStyleValue(), fqSpineCrease)
	}

	if err := tt.Click("细线"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.fqSpineStyleValue() != fqSpineLine {
		t.Fatalf("spine style = %q, want %q", a.fqSpineStyleValue(), fqSpineLine)
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	rawJSON, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawJSON), `"fqPageMode": "double"`) || !strings.Contains(string(rawJSON), `"fqSpineStyle": "line"`) {
		t.Fatalf("settings.json missing dual-page or spine fields:\n%s", rawJSON)
	}

	var reloaded app
	reloaded.loadSettings(settingsPath)
	if reloaded.fqPageModeValue() != fqPageModeDouble || reloaded.fqSpineStyleValue() != fqSpineLine {
		t.Fatalf("reloaded mode=%q spine=%q, want double/line", reloaded.fqPageModeValue(), reloaded.fqSpineStyleValue())
	}
	if normalizeFQPageMode("single") != fqPageModePaged {
		t.Fatalf("normalizeFQPageMode(single) = %q, want %q", normalizeFQPageMode("single"), fqPageModePaged)
	}

	if err := tt.Click("无界"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.fqSpineStyleValue() != fqSpineNone {
		t.Fatalf("spine style = %q, want %q", a.fqSpineStyleValue(), fqSpineNone)
	}
	if err := tt.Click("恢复默认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.fqSpineStyleValue() != fqSpineCrease || a.fqPageModeValue() != fqPageModeDouble {
		t.Fatalf("after reset: spine=%q mode=%q, want crease/double", a.fqSpineStyleValue(), a.fqPageModeValue())
	}

	a.fq.reader.typoOpen = false
	tt.Frame()
	tt.Frame()

	rd := &a.fq.reader
	total := rd.totalPages
	if total < 6 {
		t.Fatalf("expected at least 6 pages at 1280x760, got %d", total)
	}
	if !tt.HasText(fmt.Sprintf("第 1–2 / %d 页", total)) {
		t.Fatalf("missing spread indicator 第 1–2 / %d 页; texts=%q", total, tt.Texts())
	}
	if tt.HasText("窄窗自动单页") {
		t.Fatal("wide 1280x760 window must not show narrow fallback pill")
	}

	leftFtr, okL := tt.Find(fmt.Sprintf("1 / %d", total))
	rightFtr, okR := tt.Find(fmt.Sprintf("2 / %d", total))
	if !okL || !okR {
		t.Fatalf("missing running footers 1/%d (%v) or 2/%d (%v)", total, okL, total, okR)
	}
	if leftFtr.X >= 640 || rightFtr.X <= 640 {
		t.Fatalf("expected left/right footers on opposite halves of 1280px stage: left=%+v right=%+v", leftFtr, rightFtr)
	}

	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if rd.pageIdx != 2 || !tt.HasText(fmt.Sprintf("第 3–4 / %d 页", total)) {
		t.Fatalf("after KeyRight: pageIdx=%d texts=%q", rd.pageIdx, tt.Texts())
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if rd.pageIdx != 4 || !tt.HasText(fmt.Sprintf("第 5–6 / %d 页", total)) {
		t.Fatalf("after KeySpace: pageIdx=%d texts=%q", rd.pageIdx, tt.Texts())
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if rd.pageIdx != 2 || !tt.HasText(fmt.Sprintf("第 3–4 / %d 页", total)) {
		t.Fatalf("after KeyLeft: pageIdx=%d texts=%q", rd.pageIdx, tt.Texts())
	}

	if err := tt.Click("下一页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if rd.pageIdx != 4 {
		t.Fatalf("after edge 下一页: pageIdx=%d, want 4", rd.pageIdx)
	}
	if err := tt.Click("上一页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("after edge 上一页: pageIdx=%d, want 2", rd.pageIdx)
	}

	tt.Move(640, 380)
	tt.Wheel(640, 380, 0, 60)
	tt.Frame()
	if rd.pageIdx != 4 {
		t.Fatalf("after downward wheel: pageIdx=%d, want 4", rd.pageIdx)
	}
	tt.Wheel(640, 380, 0, 60)
	tt.Frame()
	if rd.pageIdx != 4 {
		t.Fatalf("wheel within 160ms cooldown should not double-step: pageIdx=%d", rd.pageIdx)
	}
	tt.Advance(200 * time.Millisecond)
	tt.Wheel(640, 380, 0, -60)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("upward wheel after cooldown: pageIdx=%d, want 2", rd.pageIdx)
	}

	if !rd.dirtyProgress {
		t.Fatal("expected dirtyProgress=true after turning spreads in dual-page mode")
	}
	tt.Advance(fqProgressDebounce + 100*time.Millisecond)
	tt.Frame()
	saved, ok := a.fq.svc.GetShelfItem(fq.BuiltinSourceID, bookID)
	if !ok || saved.ParagraphIndex <= 0 || saved.ScrollOffset <= 0 {
		t.Fatalf("dual-page progress not persisted: ok=%v para=%d offset=%v", ok, saved.ParagraphIndex, saved.ScrollOffset)
	}

	maxStart := ((rd.totalPages - 1) / 2) * 2
	rd.pageIdx = maxStart
	tt.Frame()
	tt.Key(0, ui.KeyRight)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil }, "advance to chapter 2")
	tt.Frame()
	tt.Frame()
	if rd.pageIdx != 0 {
		t.Fatalf("chapter 2 should open at pageIdx 0, got %d", rd.pageIdx)
	}
	tt.Key(0, ui.KeyLeft)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.itemID == ch1ID && a.fq.reader.chapter != nil }, "rewind to chapter 1")
}

func TestFQReaderDualPageCrossPageParagraphSplitNoContinuationIndentAndSingleBubble(t *testing.T) {
	const bookID = "7200000000000090002"
	const ch1ID = "7200000000000090201"

	var longBuilder strings.Builder
	const clauseCount = 95
	for i := 1; i <= clauseCount; i++ {
		fmt.Fprintf(&longBuilder, "长段第%03d句春江潮水连海平海上明月共潮生，", i)
	}
	longBuilder.WriteString("终章句号收尾。")
	longPara := longBuilder.String()

	paras := make([]string, 0, 14)
	for i := range 9 {
		paras = append(paras, fmt.Sprintf("引子第%d段：青山横北郭，白水绕东城，此地一为别，孤蓬万里征，浮云游子意，落日故人情。", i+1))
	}
	longParaIdx := len(paras)
	paras = append(paras, longPara)
	paras = append(paras, "尾声段落：两岸猿声啼不住，轻舟已过万重山。")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reader/"+ch1ID {
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "跨页排版录", "陆游", "第一章 长段跨页", "", "", paras, map[string]any{"order": 1}))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(1280, 720)
	a.fqPageMode = fqPageModeDouble
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter load")

	rd := &a.fq.reader
	rd.comments.summaryItemID = ch1ID
	rd.comments.summary = &fq.ChapterCommentSummary{
		TotalCount: 42,
		Paragraphs: map[int]fq.ParagraphCommentMeta{
			longParaIdx: {Count: 42},
		},
	}
	tt.Frame()
	tt.Frame()

	var renderedSlices []string
	var bubbleSpreads []int
	maxSpreads := (rd.totalPages + 1) / 2
	for sp := range maxSpreads {
		rd.pageIdx = sp * 2
		tt.Frame()

		if _, hasBubble := tt.Access("段评 42"); hasBubble {
			bubbleSpreads = append(bubbleSpreads, sp)
		}
		for _, txt := range tt.Texts() {
			clean := strings.TrimPrefix(txt, "\u3000\u3000")
			if strings.Contains(clean, "长段第") || strings.Contains(clean, "终章句号收尾。") {
				renderedSlices = append(renderedSlices, txt)
			}
		}
	}

	if len(renderedSlices) < 2 {
		t.Fatalf("expected long paragraph to split across at least 2 page slices, got %d slices", len(renderedSlices))
	}

	if !strings.HasPrefix(renderedSlices[0], "\u3000\u3000长段第001句") {
		t.Fatalf("first slice missing 2em indent: %q", renderedSlices[0])
	}
	var reconstructed strings.Builder
	for idx, sl := range renderedSlices {
		if idx == 0 {
			reconstructed.WriteString(strings.TrimPrefix(sl, "\u3000\u3000"))
			continue
		}
		if strings.HasPrefix(sl, "\u3000") {
			t.Fatalf("continuation slice %d falsely indented: %q", idx, sl)
		}
		firstRune, _ := utf8.DecodeRuneInString(sl)
		if fqIsClosingPunct(firstRune) {
			t.Fatalf("continuation slice %d started with closing punctuation %q: %q", idx, firstRune, sl)
		}
		reconstructed.WriteString(sl)
	}

	if got := reconstructed.String(); got != longPara {
		t.Fatalf("reconstructed split paragraph mismatch:\ngot (%d bytes):  %q\nwant (%d bytes): %q", len(got), got, len(longPara), longPara)
	}

	if len(bubbleSpreads) != 1 {
		t.Fatalf("expected paragraph comment bubble on exactly 1 spread (final slice), found on spreads %v", bubbleSpreads)
	}
}

func TestFQReaderDualPageFacingColophonOnRightLeaf(t *testing.T) {
	const bookID = "7200000000000090003"
	const ch1ID = "7200000000000090301"
	const ch2ID = "7200000000000090302"

	shortParas := []string{
		"短章第一段：春眠不觉晓，处处闻啼鸟。",
		"短章第二段：夜来风雨声，花落知多少。",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "对页尾注集", "孟浩然", "第一章 春晓", "", ch2ID, shortParas, map[string]any{"order": 1}))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "对页尾注集", "孟浩然", "第二章 宿建德江", ch1ID, "", shortParas, map[string]any{"order": 2}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(1280, 760)
	a.fqPageMode = fqPageModeDouble
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "short chapter load")
	tt.Frame()
	tt.Frame()

	if !tt.HasText("第 1–2 / 2 页") {
		t.Fatalf("expected 2-page spread with facing colophon (第 1–2 / 2 页); texts=%q", tt.Texts())
	}

	proseRect, okP := tt.Find("\u3000\u3000" + shortParas[0])
	endRect, okE := tt.Find("本章完")
	nextRect, okN := tt.Find("下一章")
	if !okP || !okE || !okN {
		t.Fatalf("missing prose (%v), 本章完 (%v), or 下一章 (%v); texts=%q", okP, okE, okN, tt.Texts())
	}
	if proseRect.X+proseRect.W > 640 {
		t.Fatalf("expected short prose on Left Page (<640), got %+v", proseRect)
	}
	if endRect.X < 640 || nextRect.X < 640 {
		t.Fatalf("expected facing colophon on Right Page (>640), got end=%+v next=%+v", endRect, nextRect)
	}
	if endRect.Y < 160 || endRect.Y > 520 {
		t.Fatalf("expected facing colophon vertically centered on right page, got Y=%v", endRect.Y)
	}

	if err := tt.Click("下一章"); err != nil {
		t.Fatal(err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil }, "click 下一章")
}

func TestFQReaderDualPageResponsiveFallbackSplitPaneAndAnchorPreservation(t *testing.T) {
	const bookID = "7200000000000090004"
	const ch1ID = "7200000000000090401"

	paras := make([]string, 55)
	for i := range paras {
		paras[i] = fmt.Sprintf("锚点测试第%02d段：风雪夜归人，柴门闻犬吠，苍山日暮远，天寒白屋贫。", i+1)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reader/"+ch1ID {
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "自适应书卷", "刘长卿", "第一章 逢雪宿芙蓉山主人", "", "", paras, map[string]any{"order": 1}))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(1280, 760)
	a.fqPageMode = fqPageModeDouble
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter load")
	tt.Frame()
	tt.Frame()

	for range 3 {
		tt.Key(0, ui.KeyRight)
		tt.Frame()
	}
	rd := &a.fq.reader
	anchorPara := rd.currentParagraphIndex()
	if anchorPara < 8 {
		t.Fatalf("expected anchorPara >= 8 after 3 spread steps, got %d", anchorPara)
	}
	anchorSnippet := fmt.Sprintf("锚点测试第%02d段", anchorPara+1)
	if !tt.HasText(anchorSnippet) {
		t.Fatalf("expected %q visible on active spread; texts=%q", anchorSnippet, tt.Texts())
	}

	tt.SetSize(520, 760)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("窄窗自动单页") {
		t.Fatalf("expected 窄窗自动单页 pill at 520x760; texts=%q", tt.Texts())
	}
	if !tt.HasText(fmt.Sprintf("第 %d / %d 页", rd.pageIdx+1, rd.totalPages)) {
		t.Fatalf("expected single-page indicator at 520x760; texts=%q", tt.Texts())
	}
	if !tt.HasText(anchorSnippet) || rd.currentParagraphIndex() != anchorPara {
		t.Fatalf("narrow fallback lost anchor paragraph: want %d (%q), got %d; texts=%q",
			anchorPara, anchorSnippet, rd.currentParagraphIndex(), tt.Texts())
	}

	tt.SetSize(1280, 760)
	tt.Frame()
	tt.Frame()
	if tt.HasText("窄窗自动单页") {
		t.Fatal("窄窗自动单页 pill should disappear after widening back to 1280x760")
	}
	if !tt.HasText(fmt.Sprintf("第 %d–%d / %d 页", rd.pageIdx+1, min(rd.totalPages, rd.pageIdx+2), rd.totalPages)) {
		t.Fatalf("expected 2-column spread indicator after widening; texts=%q", tt.Texts())
	}
	if !tt.HasText(anchorSnippet) || rd.currentParagraphIndex() != anchorPara {
		t.Fatalf("restoring 1280x760 drifted from anchor paragraph: want %d (%q), got %d",
			anchorPara, anchorSnippet, rd.currentParagraphIndex())
	}

	if err := tt.Click("排版"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("滚动"); err != nil {
		t.Fatal(err)
	}
	rd.typoOpen = false
	for range 4 {
		tt.Frame()
	}
	scrollPara := rd.currentParagraphIndex()
	if scrollPara < anchorPara-2 || scrollPara > anchorPara+2 {
		t.Fatalf("double -> scroll lost position: got para %d, want near %d (Y=%v MaxY=%v)",
			scrollPara, anchorPara, rd.scroll.Y, rd.scroll.MaxY)
	}

	rd.jumpToParagraph(36, false, false)
	for range 3 {
		tt.Frame()
	}
	target36Snippet := "锚点测试第37段"
	if err := tt.Click("排版"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("双页"); err != nil {
		t.Fatal(err)
	}
	rd.typoOpen = false
	tt.Frame()
	tt.Frame()
	if !tt.HasText(target36Snippet) {
		t.Fatalf("scroll -> double did not land on spread containing %q; pageIdx=%d texts=%q",
			target36Snippet, rd.pageIdx, tt.Texts())
	}

	if err := tt.Click("排版"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("翻页"); err != nil {
		t.Fatal(err)
	}
	rd.typoOpen = false
	for range 4 {
		tt.Frame()
	}
	p36Rect, ok36 := tt.Find("\u3000\u3000" + paras[36])
	if !ok36 || p36Rect.Y < topBarHeight || p36Rect.Y >= 760-fqStatusBarHeight {
		t.Fatalf("double -> paged did not place para 36 inside visible viewport: ok=%v rect=%+v scrollY=%v",
			ok36, p36Rect, rd.scroll.Y)
	}
	pagedTopPara := rd.currentParagraphIndex()
	pagedTopSnippet := fmt.Sprintf("锚点测试第%02d段", pagedTopPara+1)
	if err := tt.Click("排版"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("双页"); err != nil {
		t.Fatal(err)
	}
	rd.typoOpen = false
	tt.Frame()
	tt.Frame()
	if !tt.HasText(pagedTopSnippet) {
		t.Fatalf("paged -> double did not land on spread containing %q; texts=%q", pagedTopSnippet, tt.Texts())
	}

	tt.SetSize(1060, 760)
	tt.Frame()
	tt.Frame()
	if tt.HasText("窄窗自动单页") {
		t.Fatal("1060px wide window without docked comments should stay in 2-column spread")
	}
	dockedAnchor := rd.currentParagraphIndex()
	dockedSnippet := fmt.Sprintf("锚点测试第%02d段", dockedAnchor+1)
	a.fqSetCommentsLayout(fqCommentsLayoutDocked)
	rd.comments.open = true
	tt.Frame()
	tt.Frame()
	if !tt.HasText("窄窗自动单页") || !tt.HasText(dockedSnippet) {
		t.Fatalf("docked comments shrinking bodyW < 860 should show 窄窗自动单页 and preserve %q; texts=%q", dockedSnippet, tt.Texts())
	}
	rd.comments.open = false
	tt.Frame()
	tt.Frame()
	if tt.HasText("窄窗自动单页") || !tt.HasText(dockedSnippet) {
		t.Fatalf("closing docked comments at 1060px should restore 2-column spread on %q; texts=%q", dockedSnippet, tt.Texts())
	}

	tt.SetSize(1100, 760)
	a.switchMode(modeDouyin)
	a.dropMode(modeFanqie)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("窄窗自动单页") {
		t.Fatalf("expected beside split-pane reader in dual mode to auto-fallback to single column; texts=%q", tt.Texts())
	}
}

func TestFQReaderDualPageSearchBookmarksAutoReadAndEnglishI18n(t *testing.T) {
	const bookID = "7200000000000090005"
	const ch1ID = "7200000000000090501"
	const ch2ID = "7200000000000090502"

	ch1Paras := makeFQParagraphs(36, "综合测试")
	ch1Paras[30] = "在遥远的深空尽头，有一座孤悬星海的琥珀灯塔静静燃烧。"
	ch2Paras := makeFQParagraphs(10, "自动下一章")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "星海双页", "观潮人", "第一章 琥珀灯塔", "", ch2ID, ch1Paras, map[string]any{"order": 1}))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "星海双页", "观潮人", "第二章 彼岸星光", ch1ID, "", ch2Paras, map[string]any{"order": 2}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(1280, 760)
	a.fqPageMode = fqPageModeDouble
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()
	tt.Frame()

	rd := &a.fq.reader
	if rd.pageIdx != 0 {
		t.Fatalf("initial pageIdx = %d, want 0", rd.pageIdx)
	}

	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("琥珀灯塔")
	tt.Frame()
	if len(rd.matches) != 1 || rd.pageIdx == 0 || !tt.HasText(ch1Paras[30]) {
		t.Fatalf("search in dual-page mode did not jump to match spread: matches=%d pageIdx=%d texts=%q",
			len(rd.matches), rd.pageIdx, tt.Texts())
	}
	matchSpread := rd.pageIdx
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	if err := tt.Click("快速书签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	rd.pageIdx = 0
	rd.dualAnchorPara = -1
	tt.Frame()
	if tt.HasText(ch1Paras[30]) {
		t.Fatal("paragraph 30 should not be on spread 0")
	}
	if err := tt.Click("书签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	bms := a.fq.svc.ListBookmarks(fq.BuiltinSourceID, bookID)
	if len(bms) != 1 {
		t.Fatalf("expected 1 bookmark, got %d", len(bms))
	}
	if err := tt.Click(bms[0].Snippet); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if rd.pageIdx != matchSpread || !tt.HasText(ch1Paras[30]) {
		t.Fatalf("bookmark jump in dual-page mode landed on pageIdx=%d, want %d", rd.pageIdx, matchSpread)
	}

	var missed []string
	prevMissed := trMissed
	trMissed = func(zh, en string) {
		missed = append(missed, zh+" -> "+en)
	}
	defer func() {
		trMissed = prevMissed
		setUILang("")
	}()
	setUILang(langEnglish)
	rd.typoOpen = true
	tt.Frame()
	for _, enWant := range []string{"Dual page", "Dual-page spine", "Crease", "Line", "Seamless"} {
		if !tt.HasText(enWant) {
			t.Fatalf("missing English UI string %q; texts=%q", enWant, tt.Texts())
		}
	}
	if !tt.HasText(ch1Paras[30]) {
		t.Fatalf("Chinese novel prose missing/corrupted under English UI; texts=%q", tt.Texts())
	}
	rd.typoOpen = false
	tt.SetSize(520, 760)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Auto single-page") {
		t.Fatalf("missing English narrow fallback pill Auto single-page; texts=%q", tt.Texts())
	}
	if len(missed) > 0 {
		t.Fatalf("untranslated UI strings under English mode: %v", missed)
	}
	setUILang("")
	tt.SetSize(1280, 760)
	tt.Frame()
	tt.Frame()

	lastSpreadStart := ((rd.totalPages - 1) / 2) * 2
	rd.pageIdx = max(0, lastSpreadStart-2)
	tt.Frame()
	a.fqAutoReadStart()
	a.fqAutoReadSetWPM(fqAutoReadMaxWPM)
	rd.autoRead.panelOpen = false
	tt.Frame()
	dur := rd.autoRead.pageDuration
	if dur < fqAutoReadMinPageSecs {
		t.Fatalf("dual-page auto-read pageDuration = %v, want >= %v", dur, fqAutoReadMinPageSecs)
	}
	startPage := rd.pageIdx
	for elapsed := 0.0; elapsed < dur+2.0 && rd.pageIdx == startPage; elapsed += 1.0 {
		tt.Advance(1 * time.Second)
		tt.Frame()
	}
	if rd.pageIdx != startPage+2 {
		t.Fatalf("auto-read in dual-page mode stepped from %d to %d (dur=%.2fs), want +2 (%d)", startPage, rd.pageIdx, dur, startPage+2)
	}
	lastDur := rd.autoRead.pageDuration
	for elapsed := 0.0; elapsed < lastDur+2.0 && rd.itemID == ch1ID; elapsed += 1.0 {
		tt.Advance(1 * time.Second)
		tt.Frame()
	}
	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil
	}, "auto-read advances from final spread to chapter 2")
}

func TestFQReaderDualPageInlineBubblePlacementAndStableTTSSpeedControl(t *testing.T) {
	const bookID = "7200000000000090006"
	const ch1ID = "7200000000000090601"

	paras := []string{
		"装甲车内，柴油味刺鼻。",
		"靠在窗边，默数到第四次颠簸后，夜林转过头，忍不住找向身旁的黄粱。",
		"“喂，小寸头，你不会告诉我，真有粽子出现在市区吧？我事先声明，我就是一个盗墓的！真有粽子，我可对付不了。”",
		"“你身上那两把枪也给我一把，万一出了事，我好歹能给自己来一枪。”",
		"黄粱猛然扭头，右手下意识按向腰间。",
		"“你能看见外面？你怎么知道我身上有两把枪？！”",
		"“别紧张，看不见。”",
		"夜林撇了撇嘴，他闭着眼睛也能猜到，这个小寸头怕是在拿枪瞄他。",
		"“放松点，我们现在可是队友。”",
		"“我知道去市区，是因为车子过了四次减速带，左转三次，右转六次。以平均每小时七十五公里速度计算，这个走法只有一条，那就是临江市南城。”",
		"“考试！”",
		"“嘎吱！”",
		"光芒刺眼，摘下头套的瞬间，夜林极力睁眼。看清的刹那，身体陡然僵硬在原地。",
		"陪同士兵已全部撤离。",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reader/"+ch1ID {
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "罪名不朽", "夜行者", "第1章 刚下刑场，你让我去考试？", "", "", paras, map[string]any{"order": 1}))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	defer a.fqTTSStop()
	sys := &stubTTSProvider{id: tts.ProviderSystem}
	installStubTTS(a, sys, nil)

	tt.SetSize(1280, 760)
	a.fqPageMode = fqPageModeDouble
	a.fqPaperTheme = "paper"
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter load")

	counts := []int{16, 8, 163, 34, 1, 18, 8, 9, 5, 248, 321, 2, 5, 15}
	summary := &fq.ChapterCommentSummary{
		ItemID:     ch1ID,
		TotalCount: 853,
		Paragraphs: make(map[int]fq.ParagraphCommentMeta, len(counts)),
	}
	for i, cnt := range counts {
		summary.Paragraphs[i] = fq.ParagraphCommentMeta{Count: cnt}
	}
	rd := &a.fq.reader
	rd.comments.summaryItemID = ch1ID
	rd.comments.summary = summary
	tt.Frame()
	tt.Frame()

	shortShown := "\u3000\u3000" + paras[0]
	shortTextRect, okText := tt.Find(shortShown)
	shortBubble, okBub := tt.Access("段评 16")
	if !okText || !okBub {
		t.Fatalf("missing short paragraph (%v) or 段评 16 bubble (%v)", okText, okBub)
	}
	shapedLines := ui.ShapeText(shortShown, ui.Font{Size: float32(a.fqFontSizeValue()), LineHeight: a.fqLineHeightFloat()}, rd.bookLayout.textW).Lines()
	if len(shapedLines) != 1 {
		t.Fatalf("expected 1 shaped line for short paragraph, got %d", len(shapedLines))
	}
	glyphRightX := shortTextRect.X + shapedLines[0].Rect.X + shapedLines[0].Rect.W
	gapX := shortBubble.Bounds.X - glyphRightX
	if gapX < 4 || gapX > 20 || shortBubble.Bounds.X > shortTextRect.X+shortTextRect.W-120 {
		t.Fatalf("expected inline bubble directly after short paragraph glyphs (gap 4..20px), got gap=%.1fpx (glyphRight=%.1f text=%+v bubble=%+v)",
			gapX, glyphRightX, shortTextRect, shortBubble.Bounds)
	}

	a.fqTTSStartFromReader(2)
	waitFQ(t, a, tt, func() bool {
		return a.fq.tts.state.Playing && a.fq.tts.state.ParaIdx == 2
	}, "tts starts on paragraph 2")
	tt.Frame()

	if shotPath := os.Getenv("FQ_DUAL_SHOT_PATH"); shotPath != "" {
		if err := os.MkdirAll(filepath.Dir(shotPath), 0o755); err != nil {
			t.Fatalf("mkdir screenshot dir: %v", err)
		}
		f, err := os.Create(shotPath)
		if err != nil {
			t.Fatalf("create screenshot: %v", err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatalf("encode screenshot: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close screenshot: %v", err)
		}
	}

	// The read-aloud strip sits under the glyphs: the darkest ink of the
	// highlighted paragraph is as dark as a plain paragraph's.
	inkOf := func(shown string) uint32 {
		r, ok := tt.Find(shown)
		if !ok {
			t.Fatalf("missing paragraph %q", shown)
		}
		img := tt.Image()
		darkest := uint32(math.MaxUint32)
		for y := int(r.Y); y < int(r.Y+r.H); y++ {
			for x := int(r.X); x < int(r.X+r.W); x++ {
				cr, cg, cb, _ := img.At(x, y).RGBA()
				darkest = min(darkest, cr+cg+cb)
			}
		}
		return darkest
	}
	plainInk := inkOf("\u3000\u3000" + paras[1])
	readInk := inkOf("\u3000\u3000" + paras[2])
	if readInk > plainInk+3*0x0300 {
		t.Fatalf("highlight covers the text being read: darkest ink %#x, plain paragraph %#x", readInk, plainInk)
	}

	baseSpeedBtn, okSpd := tt.Access("切换语速")
	basePauseBtn, okPause := tt.Access("暂停朗读")
	baseStopBtn, okStop := tt.Access("停止听书")
	if !okSpd || !okPause || !okStop {
		t.Fatalf("missing TTS floating bar controls: speed=%v pause=%v stop=%v", okSpd, okPause, okStop)
	}
	for range len(tts.SpeedPresets) + 1 {
		if err := tt.Click("切换语速"); err != nil {
			t.Fatalf("click 切换语速: %v", err)
		}
		tt.Frame()
		curSpd, _ := tt.Access("切换语速")
		curPause, _ := tt.Access("暂停朗读")
		curStop, _ := tt.Access("停止听书")
		if math.Abs(float64(curSpd.Bounds.X-baseSpeedBtn.Bounds.X)) > 0.1 ||
			math.Abs(float64(curSpd.Bounds.W-baseSpeedBtn.Bounds.W)) > 0.1 ||
			math.Abs(float64(curPause.Bounds.X-basePauseBtn.Bounds.X)) > 0.1 ||
			math.Abs(float64(curStop.Bounds.X-baseStopBtn.Bounds.X)) > 0.1 {
			t.Fatalf("TTS bar swayed horizontally on speed %s: speed=%+v (base %+v) pause.X=%.1f (base %.1f)",
				fqTTSSpeedLabel(a.fqTTSSpeedValue()), curSpd.Bounds, baseSpeedBtn.Bounds, curPause.Bounds.X, basePauseBtn.Bounds.X)
		}
	}

	tt.SetSize(520, 760)
	tt.Frame()
	tt.Frame()
	narrowSpdBase, _ := tt.Access("切换语速")
	narrowPauseBase, _ := tt.Access("暂停朗读")
	if err := tt.Click("切换语速"); err != nil {
		t.Fatalf("narrow click 切换语速: %v", err)
	}
	tt.Frame()
	narrowSpdNext, _ := tt.Access("切换语速")
	narrowPauseNext, _ := tt.Access("暂停朗读")
	if math.Abs(float64(narrowSpdNext.Bounds.X-narrowSpdBase.Bounds.X)) > 0.1 ||
		math.Abs(float64(narrowPauseNext.Bounds.X-narrowPauseBase.Bounds.X)) > 0.1 {
		t.Fatalf("narrow stacked TTS bar swayed horizontally: speed %+v -> %+v", narrowSpdBase.Bounds, narrowSpdNext.Bounds)
	}
	if narrowShot := os.Getenv("FQ_DUAL_NARROW_SHOT_PATH"); narrowShot != "" {
		f, err := os.Create(narrowShot)
		if err != nil {
			t.Fatalf("create narrow screenshot: %v", err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatalf("encode narrow screenshot: %v", err)
		}
		_ = f.Close()
	}
}

func TestFQReaderDualPageTapTurnSwipeChromeHideAndAlwaysVisibleEdges(t *testing.T) {
	const bookID = "7200000000000096001"
	const ch1ID = "7200000000000096101"
	const ch2ID = "7200000000000096102"

	ch1Paras := makeFQParagraphs(42, "双页触控首章")
	ch2Paras := makeFQParagraphs(12, "双页触控次章")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "双页触控书", "长风", "第一章 双页开卷", "", ch2ID, ch1Paras, map[string]any{"order": 1}))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "双页触控书", "长风", "第二章 翻页如风", ch1ID, "", ch2Paras, map[string]any{"order": 2}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(1280, 760)
	a.fqPageMode = fqPageModeDouble
	a.fqPaperTheme = "paper"
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()
	tt.Frame()

	rd := &a.fq.reader
	if rd.totalPages < 6 {
		t.Fatalf("expected >= 6 pages in dual-page mode, got %d", rd.totalPages)
	}

	// Default 关闭: tapping body does not step spreads.
	tt.ClickAt(960, 380)
	tt.Frame()
	if rd.pageIdx != 0 {
		t.Fatalf("dual tap with tapTurn=off should not step, got %d", rd.pageIdx)
	}

	// Always-visible edge ‹ › pill renders visibly without hover in dual-page mode.
	tt.Move(640, 380)
	tt.Frame()
	nextEdge, okNext := tt.Access("下一页")
	if !okNext || nextEdge.Bounds.W < 44 {
		t.Fatalf("dual right edge button invalid: ok=%v bounds=%+v", okNext, nextEdge.Bounds)
	}
	paperBg := fqReaderPaletteFor("paper", lightPal).bg
	if !fqRectHasNonBgPixels(tt.Image(), nextEdge.Bounds, paperBg) {
		t.Fatalf("dual right edge pill should render visibly without hover (bounds=%+v)", nextEdge.Bounds)
	}

	// Dual wheel steps by spread (2 pages) and ignores momentum/sub-threshold ticks.
	tt.Wheel(640, 380, 0, 60)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("dual downward wheel: pageIdx=%d, want 2", rd.pageIdx)
	}
	tt.Advance(200 * time.Millisecond)
	tt.Scroll(640, 380, 0, 1)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("dual sub-threshold scroll should not step: pageIdx=%d", rd.pageIdx)
	}
	if !a.fqHandlePagedWheel(nil, rd, ui.InputEvent{Kind: ui.InputScroll, DY: 60, Momentum: true, Time: tt.Now()}) {
		t.Fatal("dual momentum scroll must be consumed")
	}
	if rd.pageIdx != 2 {
		t.Fatalf("dual momentum scroll should not step: pageIdx=%d", rd.pageIdx)
	}

	// Tap-to-turn 左右 in dual-page mode: right/left half taps & horizontal swipes step full spreads.
	a.fqSetTapTurn(fqTapTurnLR)
	tt.Frame()
	tt.ClickAt(960, 380)
	tt.Frame()
	if rd.pageIdx != 4 {
		t.Fatalf("dual lr right-half tap: pageIdx=%d, want 4", rd.pageIdx)
	}
	tt.ClickAt(320, 380)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("dual lr left-half tap: pageIdx=%d, want 2", rd.pageIdx)
	}
	tt.Press(800, 380)
	tt.Move(710, 385)
	tt.Release(710, 385)
	tt.Frame()
	if rd.pageIdx != 4 {
		t.Fatalf("dual swipe left: pageIdx=%d, want 4", rd.pageIdx)
	}
	tt.Press(400, 380)
	tt.Move(500, 376)
	tt.Release(500, 376)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("dual swipe right: pageIdx=%d, want 2", rd.pageIdx)
	}

	// Tap-to-turn 左中右 in dual-page mode: left/right thirds step spreads, middle third hides chrome & expands colH.
	a.fqSetTapTurn(fqTapTurnLCR)
	tt.Frame()
	beforeColH := rd.bookLayout.colH
	tt.ClickAt(640, 380)
	tt.Frame()
	tt.Frame()
	if !rd.chromeHidden || !a.fqReaderChromeHidden(rd) {
		t.Fatalf("dual middle-third tap should hide chrome")
	}
	if tt.HasText("排版") || tt.HasText("目录") {
		t.Fatalf("dual top bar should hide when chromeHidden=true; texts=%q", tt.Texts())
	}
	if rd.bookLayout.colH <= beforeColH+40 {
		t.Fatalf("dual colH should grow when chrome hidden: before=%.1f after=%.1f", beforeColH, rd.bookLayout.colH)
	}
	afterHidePage := rd.pageIdx
	// Right 1/3 tap steps spread even with chrome hidden.
	tt.ClickAt(1080, 380)
	tt.Frame()
	if rd.pageIdx != afterHidePage+2 {
		t.Fatalf("dual lcr right-third tap: pageIdx=%d, want %d", rd.pageIdx, afterHidePage+2)
	}
	// Left 1/3 tap steps spread back.
	tt.ClickAt(200, 380)
	tt.Frame()
	if rd.pageIdx != afterHidePage {
		t.Fatalf("dual lcr left-third tap: pageIdx=%d, want %d", rd.pageIdx, afterHidePage)
	}
	// Escape restores chrome without exiting dual reader.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if rd.chromeHidden || !tt.HasText("排版") {
		t.Fatalf("dual Escape should restore chrome: chromeHidden=%v texts=%q", rd.chromeHidden, tt.Texts())
	}
	if a.fq.top() == nil || a.fq.top().kind != fqPageReader {
		t.Fatal("dual Escape restoring chrome must keep reader open")
	}
}
