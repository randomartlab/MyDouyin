// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

const (
	fqDualMinStageW       = float32(860)
	fqDualPadTop          = float32(14)
	fqDualPadBottom       = float32(10)
	fqDualRunHeaderH      = float32(20)
	fqDualRunFooterH      = float32(20)
	fqDualRunGap          = float32(6)
	fqDualBubbleGutter    = float32(52)
	fqDualBubbleGapX      = float32(8)
	fqDualBubbleHalfH     = float32(9)
	fqDualHighlightPadX   = float32(3)
	fqDualTTSReserveH     = float32(72)
	fqDualEndCardInlineH  = float32(210)
	fqDualLeafBleedLeft   = float32(12)
	fqDualLeafBleedRight  = float32(16)
	fqDualBookmarkBarLeft = float32(-10)
	fqDualWheelCooldown   = 160 * time.Millisecond
)

func init() {
	add := func(zh, en string) {
		if _, exists := enText[zh]; !exists {
			enText[zh] = en
		}
	}
	add("双页", "Dual page")
	add("双页书脊中缝", "Dual-page spine")
	add("书脊", "Crease")
	add("细线", "Line")
	add("无界", "Seamless")
	add("第 %d–%d / %d 页", "Page %d–%d / %d")
	add("窄窗自动单页", "Auto single-page")
}

type fqBookBlockKind uint8

const (
	fqBookBlockHeader fqBookBlockKind = iota
	fqBookBlockFontBanner
	fqBookBlockParaSlice
	fqBookBlockLockedCard
	fqBookBlockEndCard
)

type fqBookBlock struct {
	kind         fqBookBlockKind
	paraIdx      int
	byteStart    int
	byteEnd      int
	firstSlice   bool
	lastSlice    bool
	wordCount    int
	lastLineEndX float32
	lastLineMidY float32
	imageH       float32 // the picture's height, for a picture's empty paragraph
}

type fqBookPage struct {
	blocks         []fqBookBlock
	firstPara      int
	wordCount      int
	isColophonOnly bool
}

type fqBookLayoutKey struct {
	itemID        string
	paraCount     int
	cols          int
	colWHalfPx    int
	colHHalfPx    int
	fontSize      int
	linePct       int
	noIndent      bool
	bubblesOn     bool
	locked        bool
	fontUnmapped  bool
	fontFamily    string
	fontLoading   bool
	fontHasErr    bool
	order         int
	totalChapters int
	ttsOpen       bool
	langEn        bool
}

type fqDualGeometry struct {
	cols         int
	autoFallback bool
	outerPadX    float32
	padBottom    float32
	spineGap     float32
	colW         float32
	colH         float32
	bubbleGutter float32
	textW        float32
}

type fqBookLayout struct {
	key          fqBookLayoutKey
	cols         int
	autoFallback bool
	outerPadX    float32
	padBottom    float32
	spineGap     float32
	colW         float32
	colH         float32
	bubbleGutter float32
	textW        float32

	pages         []fqBookPage
	paraFirstPage []int
	totalWords    int
}

func computeFQDualGeometry(bodyW, stageH float32, pageWidthSetting int, bubblesAllowed, ttsBarOpen bool) fqDualGeometry {
	autoFallback := bodyW < fqDualMinStageW
	cols := onOff(autoFallback, 1, 2)

	var outerPadX, spineGap, colW float32
	if cols == 2 {
		outerPadX = min(float32(52), max(float32(28), bodyW*0.04))
		spineGap = min(float32(64), max(float32(40), bodyW*0.045))
		colW = max(float32(220), (bodyW-2*outerPadX-spineGap)/2)
	} else {
		colW = min(float32(pageWidthSetting), max(float32(220), bodyW-40))
		outerPadX = max(float32(20), (bodyW-colW)/2)
		spineGap = 0
	}

	padBottom := fqDualPadBottom
	if ttsBarOpen {
		padBottom += fqDualTTSReserveH
	}
	colH := max(float32(120), stageH-fqDualPadTop-padBottom-fqDualRunHeaderH-fqDualRunFooterH-2*fqDualRunGap)

	bubbleGutter := float32(0)
	textW := colW
	if bubblesAllowed {
		bubbleGutter = min(fqDualBubbleGutter, max(float32(0), colW-120))
		textW = max(float32(120), colW-bubbleGutter)
	}

	return fqDualGeometry{
		cols:         cols,
		autoFallback: autoFallback,
		outerPadX:    outerPadX,
		padBottom:    padBottom,
		spineGap:     spineGap,
		colW:         colW,
		colH:         colH,
		bubbleGutter: bubbleGutter,
		textW:        textW,
	}
}

func fqUTF16OffsetToByte(s string, targetUnits int) int {
	if targetUnits <= 0 {
		return 0
	}
	units := 0
	for byteIdx, r := range s {
		if units >= targetUnits {
			return byteIdx
		}
		units += utf16.RuneLen(r)
	}
	return len(s)
}

func fqIsClosingPunct(r rune) bool {
	switch r {
	case '，', '。', '！', '？', '；', '：', '”', '’', '）', '》', '〉', '】', '』', '」', '〕', '、', '…',
		',', '.', '!', '?', ';', ':', ')', ']':
		return true
	default:
		return false
	}
}

func fqDualFontBannerMsg(rd *fqReaderState) string {
	switch {
	case rd.fontLoadingID != "":
		return "检测到新字体，正在加载字形显示…"
	case rd.fontErr != "":
		return "检测到新字体，字形加载失败"
	default:
		return "检测到新字体（已自动加载字形显示），复制与书内查找暂不可用"
	}
}

func fqDualMeasureHeaderHeight(ch *fq.ChapterContent, eyebrow, wordLabel, customFont string, fontSize, textW float32) float32 {
	const (
		padTop    = float32(6)
		padBottom = float32(16)
		gap       = float32(8)
	)
	var h float32
	items := 0
	addItem := func(ih float32) {
		if items > 0 {
			h += gap
		}
		h += ih
		items++
	}
	if eyebrow != "" {
		_, eh := ui.ShapeText(tl(eyebrow), ui.Font{Size: 11.5, Weight: 600}, textW).Size()
		addItem(max(15, eh))
	}
	if title := strings.TrimSpace(ch.Title); title != "" {
		_, th := ui.ShapeText(title, ui.Font{Family: customFont, Size: fontSize + 7, Weight: 700, LineHeight: 1.32}, textW).Size()
		addItem(max(fontSize+9, th))
	}
	var metaParts []string
	if ch.BookName != "" {
		metaParts = append(metaParts, ch.BookName)
	}
	if ch.Author != "" {
		metaParts = append(metaParts, ch.Author)
	}
	if wordLabel != "" {
		metaParts = append(metaParts, tl(wordLabel))
	}
	if len(metaParts) > 0 {
		_, mh := ui.ShapeText(strings.Join(metaParts, "  ·  "), ui.Font{Size: 12}, textW).Size()
		addItem(max(16, mh+2))
	}
	addItem(6)
	return padTop + h + padBottom + 4
}

func buildFQBookLayout(rd *fqReaderState, nb fqNeighborInfo, geom fqDualGeometry, key fqBookLayoutKey, fontSize, lineH float32) *fqBookLayout {
	ch := rd.chapter
	out := &fqBookLayout{
		key:           key,
		cols:          geom.cols,
		autoFallback:  geom.autoFallback,
		outerPadX:     geom.outerPadX,
		padBottom:     geom.padBottom,
		spineGap:      geom.spineGap,
		colW:          geom.colW,
		colH:          geom.colH,
		bubbleGutter:  geom.bubbleGutter,
		textW:         geom.textW,
		paraFirstPage: make([]int, len(rd.trimmedParas)),
	}
	for i := range out.paraFirstPage {
		out.paraFirstPage[i] = -1
	}
	if ch == nil {
		out.pages = []fqBookPage{{}}
		return out
	}

	colH := geom.colH
	textW := geom.textW
	shapeFont := key.fontFamily
	noIndent := rd.noIndent
	paraGap := fontSize * 0.72
	proseFont := ui.Font{Family: shapeFont, Size: fontSize, LineHeight: lineH}

	var pages []fqBookPage
	var curBlocks []fqBookBlock
	remH := colH
	lastPlacedPara := 0

	flushPage := func(colophonOnly bool) {
		if len(curBlocks) == 0 {
			return
		}
		firstStartPara := -1
		firstAnyPara := -1
		words := 0
		for _, b := range curBlocks {
			words += b.wordCount
			if b.kind == fqBookBlockParaSlice {
				if firstAnyPara < 0 {
					firstAnyPara = b.paraIdx
				}
				if b.firstSlice && firstStartPara < 0 {
					firstStartPara = b.paraIdx
				}
			}
		}
		fp := lastPlacedPara
		if firstStartPara >= 0 {
			fp = firstStartPara
		} else if firstAnyPara >= 0 {
			fp = firstAnyPara
		}
		pages = append(pages, fqBookPage{
			blocks:         curBlocks,
			firstPara:      fp,
			wordCount:      words,
			isColophonOnly: colophonOnly,
		})
		out.totalWords += words
		curBlocks = nil
		remH = colH
	}
	flushProsePage := func() { flushPage(false) }
	flushColophonPage := func() { flushPage(true) }

	eyebrow := rd.chapterOrderLabel(rd.order, nb.totalChapters)
	hdrH := fqDualMeasureHeaderHeight(ch, eyebrow, rd.chapterWordLabel, shapeFont, fontSize, textW)
	curBlocks = append(curBlocks, fqBookBlock{kind: fqBookBlockHeader})
	remH -= hdrH

	if ch.FontUnmapped {
		msg := tl(fqDualFontBannerMsg(rd))
		_, bh := ui.ShapeText(msg, ui.Font{Size: 12, LineHeight: 1.4}, max(80, textW-56)).Size()
		bannerH := max(float32(36), bh+18) + 14
		if remH < bannerH && len(curBlocks) > 0 {
			flushProsePage()
		}
		curBlocks = append(curBlocks, fqBookBlock{kind: fqBookBlockFontBanner})
		remH -= bannerH
	}

	for i, p := range rd.trimmedParas {
		if p == "" {
			emptyH := fontSize * 0.5
			var imgH float32
			if im, ok := ch.Images[i]; ok {
				_, imgH = fqReaderImageSize(im, textW, colH-paraGap)
				// A picture a little too tall for what is left of the page
				// shrinks to fit (a cover under its chapter title) rather
				// than leave the page empty.
				if left := remH - paraGap; imgH > left && left >= imgH*0.6 {
					_, imgH = fqReaderImageSize(im, textW, left)
				}
				emptyH = imgH + paraGap
			}
			if remH < emptyH && len(curBlocks) > 0 {
				flushProsePage()
			}
			if out.paraFirstPage[i] < 0 {
				out.paraFirstPage[i] = len(pages)
			}
			lastPlacedPara = i
			curBlocks = append(curBlocks, fqBookBlock{
				kind:       fqBookBlockParaSlice,
				paraIdx:    i,
				firstSlice: true,
				lastSlice:  true,
				imageH:     imgH,
			})
			remH -= emptyH
			continue
		}

		cursorByte := 0
		for cursorByte < len(p) {
			firstSlice := cursorByte == 0
			indent := firstSlice && !noIndent && fqNeedsIndent(p)
			rem := p[cursorByte:]
			shapedStr := rem
			prefixBytes := 0
			if indent {
				shapedStr = "\u3000\u3000" + rem
				prefixBytes = len("\u3000\u3000")
			}

			lt := ui.ShapeText(shapedStr, proseFont, textW)
			lines := lt.Lines()
			fit := 0
			for _, ln := range lines {
				if ln.Rect.Y+ln.Rect.H <= remH+0.5 {
					fit++
				} else {
					break
				}
			}

			if fit == 0 {
				if len(curBlocks) > 0 {
					flushProsePage()
					continue
				}
				fit = 1
			}

			if fit >= len(lines) {
				textH := float32(0)
				endX := float32(0)
				midY := fontSize * lineH * 0.5
				if len(lines) > 0 {
					last := lines[len(lines)-1]
					textH = last.Rect.Y + last.Rect.H
					endX = last.Rect.X + last.Rect.W
					midY = last.Rect.Y + last.Rect.H*0.5
				}
				if out.paraFirstPage[i] < 0 {
					out.paraFirstPage[i] = len(pages)
				}
				lastPlacedPara = i
				curBlocks = append(curBlocks, fqBookBlock{
					kind:         fqBookBlockParaSlice,
					paraIdx:      i,
					byteStart:    cursorByte,
					byteEnd:      len(p),
					firstSlice:   firstSlice,
					lastSlice:    true,
					wordCount:    fqRuneCountNoSpace(rem),
					lastLineEndX: endX,
					lastLineMidY: midY,
				})
				remH -= textH + paraGap
				break
			}

			splitByteInShaped := fqUTF16OffsetToByte(shapedStr, lines[fit].Start)
			relByte := splitByteInShaped - prefixBytes
			if relByte <= 0 {
				_, sz := utf8.DecodeRuneInString(rem)
				relByte = max(1, sz)
			} else if relByte < len(rem) {
				for relByte < len(rem) && !utf8.RuneStart(rem[relByte]) {
					relByte++
				}
			}
			if relByte < len(rem) {
				nextR, _ := utf8.DecodeRuneInString(rem[relByte:])
				if fqIsClosingPunct(nextR) {
					_, prevSz := utf8.DecodeLastRuneInString(rem[:relByte])
					if relByte-prevSz > 0 {
						relByte -= prevSz
					}
				}
			}

			nextByte := min(len(p), cursorByte+relByte)
			if nextByte >= len(p) {
				textH := float32(0)
				endX := float32(0)
				midY := fontSize * lineH * 0.5
				if len(lines) > 0 {
					last := lines[len(lines)-1]
					textH = last.Rect.Y + last.Rect.H
					endX = last.Rect.X + last.Rect.W
					midY = last.Rect.Y + last.Rect.H*0.5
				}
				if out.paraFirstPage[i] < 0 {
					out.paraFirstPage[i] = len(pages)
				}
				lastPlacedPara = i
				curBlocks = append(curBlocks, fqBookBlock{
					kind:         fqBookBlockParaSlice,
					paraIdx:      i,
					byteStart:    cursorByte,
					byteEnd:      len(p),
					firstSlice:   firstSlice,
					lastSlice:    true,
					wordCount:    fqRuneCountNoSpace(rem),
					lastLineEndX: endX,
					lastLineMidY: midY,
				})
				remH -= textH + paraGap
				break
			}

			if out.paraFirstPage[i] < 0 {
				out.paraFirstPage[i] = len(pages)
			}
			lastPlacedPara = i
			curBlocks = append(curBlocks, fqBookBlock{
				kind:       fqBookBlockParaSlice,
				paraIdx:    i,
				byteStart:  cursorByte,
				byteEnd:    nextByte,
				firstSlice: firstSlice,
				lastSlice:  false,
				wordCount:  fqRuneCountNoSpace(p[cursorByte:nextByte]),
			})
			cursorByte = nextByte
			flushProsePage()
		}
	}

	if ch.Locked {
		lockedH := onOff[float32](geom.colW < 420, 224, 190)
		if remH < lockedH && len(curBlocks) > 0 {
			flushProsePage()
		}
		curBlocks = append(curBlocks, fqBookBlock{kind: fqBookBlockLockedCard})
		remH -= lockedH
	}

	endCardH := fqDualEndCardInlineH
	if geom.colW < 380 {
		endCardH = 224
	}
	if geom.cols == 2 {
		onLeftLeaf := len(pages)%2 == 0
		switch {
		case len(curBlocks) > 0 && onLeftLeaf:
			flushProsePage()
			curBlocks = append(curBlocks, fqBookBlock{kind: fqBookBlockEndCard})
			flushColophonPage()
		case len(curBlocks) > 0 && remH >= endCardH:
			curBlocks = append(curBlocks, fqBookBlock{kind: fqBookBlockEndCard})
			flushProsePage()
		default:
			if len(curBlocks) > 0 {
				flushProsePage()
			}
			curBlocks = append(curBlocks, fqBookBlock{kind: fqBookBlockEndCard})
			flushColophonPage()
		}
	} else {
		if len(curBlocks) > 0 && remH >= endCardH {
			curBlocks = append(curBlocks, fqBookBlock{kind: fqBookBlockEndCard})
			flushProsePage()
		} else {
			if len(curBlocks) > 0 {
				flushProsePage()
			}
			curBlocks = append(curBlocks, fqBookBlock{kind: fqBookBlockEndCard})
			flushColophonPage()
		}
	}

	if len(pages) == 0 {
		pages = append(pages, fqBookPage{})
	}
	for i, pIdx := range out.paraFirstPage {
		if pIdx < 0 {
			out.paraFirstPage[i] = 0
		}
	}
	out.pages = pages
	return out
}

func (l *fqBookLayout) paraAtPage(pageIdx int) int {
	if l == nil || len(l.pages) == 0 {
		return 0
	}
	idx := max(0, min(len(l.pages)-1, pageIdx))
	return max(0, l.pages[idx].firstPara)
}

func (l *fqBookLayout) paraOnSpread(paraIdx, pageIdx int) bool {
	if l == nil || len(l.pages) == 0 || paraIdx < 0 {
		return false
	}
	cols := max(1, l.cols)
	start := max(0, min(len(l.pages)-1, (max(0, pageIdx)/cols)*cols))
	end := min(len(l.pages), start+cols)
	for p := start; p < end; p++ {
		for _, b := range l.pages[p].blocks {
			if b.kind == fqBookBlockParaSlice && b.paraIdx == paraIdx {
				return true
			}
		}
	}
	return false
}

func (l *fqBookLayout) spreadStartForPara(paraIdx, cols int) int {
	if l == nil || len(l.pages) == 0 {
		return 0
	}
	cols = max(1, cols)
	if len(l.paraFirstPage) == 0 {
		return 0
	}
	clamped := max(0, min(len(l.paraFirstPage)-1, paraIdx))
	pageIdx := max(0, min(len(l.pages)-1, l.paraFirstPage[clamped]))
	return (pageIdx / cols) * cols
}

func (l *fqBookLayout) spreadStartForParaByte(paraIdx, byteOffset, cols int) int {
	if l == nil || len(l.pages) == 0 {
		return 0
	}
	cols = max(1, cols)
	for p, pg := range l.pages {
		for _, b := range pg.blocks {
			if b.kind == fqBookBlockParaSlice && b.paraIdx == paraIdx && byteOffset >= b.byteStart && byteOffset < b.byteEnd {
				return (p / cols) * cols
			}
		}
	}
	return l.spreadStartForPara(paraIdx, cols)
}

func (l *fqBookLayout) ratioAtPage(pageIdx, cols int) float64 {
	if l == nil {
		return 0
	}
	cols = max(1, cols)
	n := len(l.pages)
	if n <= cols {
		return 0
	}
	maxStart := ((n - 1) / cols) * cols
	if maxStart <= 0 {
		return 0
	}
	aligned := max(0, min(maxStart, (max(0, pageIdx)/cols)*cols))
	return fqClampRatio(float64(aligned) / float64(maxStart))
}

func (l *fqBookLayout) spreadStartForRatio(ratio float64, cols int) int {
	if l == nil || len(l.pages) <= max(1, cols) || ratio <= 0 {
		return 0
	}
	cols = max(1, cols)
	maxStart := ((len(l.pages) - 1) / cols) * cols
	if maxStart <= 0 {
		return 0
	}
	numSpreads := maxStart / cols
	spreadIdx := int(math.Round(fqClampRatio(ratio) * float64(numSpreads)))
	return max(0, min(maxStart, spreadIdx*cols))
}

func (rd *fqReaderState) dualActive() bool {
	return rd != nil && rd.lastPageMode == fqPageModeDouble
}

func (rd *fqReaderState) dualEffectiveCols() int {
	if rd != nil && rd.bookLayout != nil && rd.bookLayout.cols > 0 {
		return rd.bookLayout.cols
	}
	if rd != nil && rd.lastWinW > 0 && rd.lastWinW < fqDualMinStageW {
		return 1
	}
	return 2
}

func (rd *fqReaderState) dualAutoFallback() bool {
	return rd != nil && rd.bookLayout != nil && rd.bookLayout.autoFallback
}

func (rd *fqReaderState) dualEdgeZonePad(bodyW float32) float32 {
	if rd != nil && rd.bookLayout != nil {
		return rd.bookLayout.outerPadX
	}
	return max(float32(24), bodyW*0.04)
}

func (a *app) fqReaderSyncDualLayout(c *ui.Context, f *fqApp, rd *fqReaderState, nb fqNeighborInfo, bodyW, winH float32, winHChanged, chromeHidden, chromeHiddenChanged bool, fontSize, lineH float32) float32 {
	chromeReserve := onOff[float32](chromeHidden, 0, topBarHeight+fqStatusBarHeight+2)
	stageH := max(float32(200), winH-chromeReserve)
	if !chromeHiddenChanged {
		if sb := rd.stageBox.Bounds(c); sb.H > 80 {
			if winHChanged && rd.lastWinH > 0 {
				stageH = max(float32(200), sb.H+(winH-rd.lastWinH))
			} else {
				stageH = sb.H
			}
		}
	}
	if rd.chapter == nil {
		return stageH
	}

	ch := rd.chapter
	a.fqSyncParaBubbles(f)
	bubblesAllowed := !f.paraBubblesOff && fqNormSource(rd.sourceID) == fq.BuiltinSourceID && !ch.FontUnmapped
	ttsBarOpen := a.fqTTSActiveForReader(f, rd)
	geom := computeFQDualGeometry(bodyW, stageH, a.fqPageWidthValue(), bubblesAllowed, ttsBarOpen)

	effectiveFont := a.fqBodyFont(rd)
	if effectiveFont == "" {
		if th := c.Theme(); th != nil {
			effectiveFont = th.Font
		}
	}

	key := fqBookLayoutKey{
		itemID:        ch.ItemID,
		paraCount:     len(rd.trimmedParas),
		cols:          geom.cols,
		colWHalfPx:    int(math.Round(float64(geom.colW * 2))),
		colHHalfPx:    int(math.Round(float64(geom.colH * 2))),
		fontSize:      a.fqFontSizeValue(),
		linePct:       a.fqLineHeightPctValue(),
		noIndent:      rd.noIndent,
		bubblesOn:     bubblesAllowed,
		locked:        ch.Locked,
		fontUnmapped:  ch.FontUnmapped,
		fontFamily:    effectiveFont,
		fontLoading:   rd.fontLoadingID != "",
		fontHasErr:    rd.fontErr != "",
		order:         rd.order,
		totalChapters: nb.totalChapters,
		ttsOpen:       ttsBarOpen,
		langEn:        uiEnglish.Load(),
	}

	if rd.bookLayout == nil || rd.bookLayout.key != key {
		preserveAnchor := -1
		if rd.bookLayout != nil && rd.bookLayout.key.itemID == ch.ItemID && rd.pendingPara < 0 && rd.pendingRestoreRatio < 0 {
			if rd.dualAnchorPara < 0 {
				rd.dualAnchorPara = rd.bookLayout.paraAtPage(rd.pageIdx)
			}
			preserveAnchor = rd.dualAnchorPara
		}
		rd.bookLayout = buildFQBookLayout(rd, nb, geom, key, fontSize, lineH)
		if preserveAnchor >= 0 {
			rd.pageIdx = rd.bookLayout.spreadStartForPara(preserveAnchor, rd.bookLayout.cols)
			rd.lastObservedPage = rd.pageIdx
		}
	}

	rd.viewportH = rd.bookLayout.colH
	rd.totalPages = max(1, len(rd.bookLayout.pages))

	if rd.pendingPara >= 0 || rd.pendingRestoreRatio >= 0 {
		switch {
		case rd.pendingRestoreRatio > 0 && rd.pendingPara <= 0:
			rd.pageIdx = rd.bookLayout.spreadStartForRatio(rd.pendingRestoreRatio, rd.bookLayout.cols)
			rd.dualAnchorPara = rd.bookLayout.paraAtPage(rd.pageIdx)
		case rd.pendingPara >= 0:
			target := 0
			if len(rd.trimmedParas) > 0 {
				target = max(0, min(len(rd.trimmedParas)-1, rd.pendingPara))
			}
			rd.pageIdx = rd.bookLayout.spreadStartForPara(target, rd.bookLayout.cols)
			rd.dualAnchorPara = target
		default:
			rd.pageIdx = 0
			rd.dualAnchorPara = 0
		}
		rd.lastObservedPage = rd.pageIdx
		rd.dirtyProgress = false
		rd.lastSavedPara = rd.currentParagraphIndex()
		rd.lastSavedRatio = rd.currentScrollRatio()
		rd.pendingPara = -1
		rd.pendingRestoreRatio = -1
		rd.pendingJumpCenter = false
		rd.pendingMeasureTries = 0
	}

	cols := max(1, rd.bookLayout.cols)
	maxStart := ((rd.totalPages - 1) / cols) * cols
	switch {
	case rd.pageIdx < 0:
		rd.pageIdx = 0
	case rd.pageIdx > maxStart:
		rd.pageIdx = maxStart
	default:
		rd.pageIdx = (rd.pageIdx / cols) * cols
	}
	rd.layoutDone = true
	return stageH
}

func fqBuildSliceHighlightSpans(p string, byteStart, byteEnd int, matches []fqSearchMatch, baseIdx, activeIdx int, indent bool, rp fqReaderPalette) []ui.Span {
	sliceText := p[byteStart:byteEnd]
	var spans []ui.Span
	cursor := 0
	hasMatch := false
	for j, m := range matches {
		ovStart := max(byteStart, m.start)
		ovEnd := min(byteEnd, m.end)
		if ovStart >= ovEnd {
			continue
		}
		relStart := ovStart - byteStart
		relEnd := ovEnd - byteStart
		if relStart < cursor || relEnd > len(sliceText) {
			continue
		}
		if !hasMatch {
			hasMatch = true
			if indent {
				spans = append(spans, ui.Span{Text: "\u3000\u3000"})
			}
		}
		if relStart > cursor {
			spans = append(spans, ui.Span{Text: sliceText[cursor:relStart]})
		}
		isActive := baseIdx+j == activeIdx
		sp := ui.Span{
			Text:       sliceText[relStart:relEnd],
			Background: onOff(isActive, rp.activeBg, rp.matchBg),
			Radius:     3,
		}
		if isActive {
			sp.Color = rp.activeFg
		}
		spans = append(spans, sp)
		cursor = relEnd
	}
	if !hasMatch {
		return nil
	}
	if cursor < len(sliceText) {
		spans = append(spans, ui.Span{Text: sliceText[cursor:]})
	}
	return spans
}

func (a *app) fqReaderDualBody(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, bodyW, stageH, fontSize, lineH float32) {
	ch := rd.chapter
	layout := rd.bookLayout
	if ch == nil || layout == nil || len(layout.pages) == 0 {
		return
	}

	spread := ui.Row(c.Key("fq-rd-dual-spread:"+ch.ItemID)).Fill().
		Padding(fqDualPadTop, layout.outerPadX, layout.padBottom, layout.outerPadX)
	spreadBounds := spread.Bounds()
	if spreadBounds.W <= 0 || math.Abs(float64(spreadBounds.W-bodyW)) > 1 {
		spreadBounds.W = bodyW
	}
	spread.HandleInput(func(ev ui.InputEvent) bool {
		if a.fqHandlePagedWheel(c, rd, ev) {
			return true
		}
		return a.fqHandlePagedPointer(rd, spreadBounds, ev)
	})
	tapTurnOn := a.fqTapTurnValue() != fqTapTurnOff
	if rd.autoRead.active && !tapTurnOn {
		spread.OnClick(func() {
			a.fqAutoReadTogglePause()
		})
	}

	totalPages := len(layout.pages)
	spread.Children(func() {
		if layout.cols == 2 {
			leftIdx := max(0, min(totalPages-1, (rd.pageIdx/2)*2))
			rightIdx := leftIdx + 1

			a.fqReaderDualLeaf(c, f, rd, rp, nb, layout, leftIdx, totalPages, false, fontSize, lineH)
			if rd.chapter != ch || rd.bookLayout != layout {
				return // a button on the left page (重新加载, 下一章) replaced the chapter; the next frame draws it
			}
			a.fqReaderDualSpine(c, rp, layout.spineGap)
			if rightIdx < totalPages {
				a.fqReaderDualLeaf(c, f, rd, rp, nb, layout, rightIdx, totalPages, true, fontSize, lineH)
			} else {
				ui.Column(c.Key("fq-rd-dual-page-blank")).Width(layout.colW).FillHeight()
			}
			return
		}

		curIdx := max(0, min(totalPages-1, rd.pageIdx))
		a.fqReaderDualLeaf(c, f, rd, rp, nb, layout, curIdx, totalPages, false, fontSize, lineH)
	})
}

func (a *app) fqReaderDualSpine(c *ui.Context, rp fqReaderPalette, spineGap float32) {
	if spineGap <= 0 {
		return
	}
	switch a.fqSpineStyleValue() {
	case fqSpineLine:
		ui.Box(c.Key("fq-rd-spine-line")).Width(spineGap).FillHeight().Center().Children(func() {
			ui.Box(c).Width(1).FillHeight().Background(rp.hairline)
		})
	case fqSpineNone:
		ui.Box(c.Key("fq-rd-spine-none")).Width(spineGap).FillHeight()
	default:
		shadeLeft := onOff(rp.dark, ui.RGBA(0, 0, 0, 0.26), rp.strong.Alpha(0.045))
		shadeRight := onOff(rp.dark, ui.RGBA(0, 0, 0, 0.16), rp.strong.Alpha(0.028))
		ui.Box(c.Key("fq-rd-spine-crease")).Width(spineGap).FillHeight().Center().Children(func() {
			ui.Row(c).Width(20).FillHeight().Children(func() {
				ui.Box(c).Width(10).FillHeight().Gradient(rp.bg.Alpha(0), shadeLeft, 90)
				ui.Box(c).Width(1).FillHeight().Background(rp.hairline)
				ui.Box(c).Width(9).FillHeight().Gradient(shadeRight, rp.bg.Alpha(0), 90)
			})
		})
	}
}

func (a *app) fqReaderDualLeaf(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, layout *fqBookLayout, pageIdx, totalPages int, rightLeaf bool, fontSize, lineH float32) {
	ch := rd.chapter
	pg := layout.pages[pageIdx]
	selColor := rp.accent.Alpha(0.28)
	highlightActive := rd.searchOpen && !rd.searchBookMode && len(rd.matches) > 0 && len(rd.paraMatchRange) == len(rd.trimmedParas)
	ttsPara, ttsHighlighted := a.fqTTSHighlightPara(f, rd)
	customFont := a.fqBodyFont(rd)
	shapeFont := fqFirstNonEmpty(customFont, layout.key.fontFamily)
	selectable := !ch.FontUnmapped && !rd.autoRead.active && a.fqTapTurnValue() == fqTapTurnOff
	indentOn := !rd.noIndent
	paraGap := fontSize * 0.72
	bubbleGutter := layout.bubbleGutter
	bubblesAllowed := bubbleGutter > 0

	headerText := ch.BookName
	if layout.cols == 1 {
		headerText = fqFirstNonEmpty(ch.BookName, ch.Title)
	} else if rightLeaf {
		headerText = ch.Title
	}
	footerText := fmt.Sprintf("%d / %d", pageIdx+1, totalPages)

	ui.Column(c.Key(fmt.Sprintf("fq-rd-dual-page:%d", pageIdx))).Width(layout.colW).FillHeight().Gap(fqDualRunGap).Children(func() {
		hdrRow := ui.Row(c.Key("run-hdr")).Height(fqDualRunHeaderH).AlignItems(ui.Center)
		if rightLeaf {
			hdrRow.Justify(ui.End)
		}
		hdrRow.Children(func() {
			if strings.TrimSpace(headerText) != "" {
				rawText(c, headerText).FontSize(11).TextColor(rp.faint).SingleLine().Shrink(1).MinWidth(0)
			}
		})

		ui.Box(c.Key("prose-clip")).Height(layout.colH).
			Margin(0, -fqDualLeafBleedRight, 0, -fqDualLeafBleedLeft).
			Padding(0, fqDualLeafBleedRight, 0, fqDualLeafBleedLeft).
			Clip().Children(func() {
			col := ui.Column(c.Key("prose-col")).Fill()
			if pg.isColophonOnly {
				col.Justify(ui.Center)
			}
			col.Children(func() {
				for bi, b := range pg.blocks {
					switch b.kind {
					case fqBookBlockHeader:
						a.fqReaderDualHeader(c, rd, rp, nb, ch, bubbleGutter, fontSize, selectable, selColor)
					case fqBookBlockFontBanner:
						ui.Box(c.Key("font-banner-wrap")).Padding(0, bubbleGutter, 0, 0).Children(func() {
							a.fqReaderFontBanner(c, f, rd, rp, ch)
						})
					case fqBookBlockParaSlice:
						if b.paraIdx < 0 || b.paraIdx >= len(rd.trimmedParas) {
							continue
						}
						p := rd.trimmedParas[b.paraIdx]
						bottomPad := float32(0)
						if b.lastSlice {
							bottomPad = paraGap
						}
						row := ui.Box(c.Key(fmt.Sprintf("ps:%d:%d:%d", b.paraIdx, b.byteStart, bi))).
							Padding(0, bubbleGutter, bottomPad, 0)
						if p == "" {
							if im, ok := ch.Images[b.paraIdx]; ok && b.imageH > 0 {
								w, h := fqReaderImageSize(im, layout.textW, b.imageH)
								row.Children(func() { a.fqReaderImage(c, f, rp, im, w, h) })
								continue
							}
							row.Height(fontSize * 0.5)
							continue
						}
						sliceStart := max(0, min(len(p), b.byteStart))
						sliceEnd := max(sliceStart, min(len(p), b.byteEnd))
						sliceText := p[sliceStart:sliceEnd]
						sliceIndent := b.firstSlice && indentOn && fqNeedsIndent(p)

						_, paraMarked := rd.bookmarkedParas[b.paraIdx]
						isTTSPara := ttsHighlighted && b.paraIdx == ttsPara
						isCommentPara := rd.comments.open && rd.comments.scope == fqCommentScopePara && rd.comments.paraIdx == b.paraIdx

						var paraMeta fq.ParagraphCommentMeta
						hasParaBubble := false
						if bubblesAllowed && b.lastSlice {
							paraMeta, hasParaBubble = rd.paragraphCommentMeta(b.paraIdx)
						}

						renderSliceText := func() {
							if paraMarked && b.firstSlice && !isTTSPara {
								ui.Box(c).Absolute().Left(fqDualBookmarkBarLeft).Top(fontSize * 0.28).Width(3).Height(fontSize * 1.05).
									Radius(1.5).Background(rp.accent.Alpha(0.75))
							}
							if highlightActive {
								mr := rd.paraMatchRange[b.paraIdx]
								if mr.hi > mr.lo {
									spans := fqBuildSliceHighlightSpans(p, sliceStart, sliceEnd, rd.matches[mr.lo:mr.hi], mr.lo, rd.matchIdx, sliceIndent, rp)
									if len(spans) > 0 {
										el := rawRichText(c, spans...).FontSize(fontSize).LineHeight(lineH).TextColor(rp.text).Label(rawStr(sliceText))
										if customFont != "" {
											el.Font(customFont)
										}
										if selectable {
											el.Selectable().SelectionColor(selColor)
										}
										return
									}
								}
							}
							shown := sliceText
							if sliceIndent {
								shown = "\u3000\u3000" + sliceText
							}
							el := rawText(c, shown).FontSize(fontSize).LineHeight(lineH).TextColor(rp.text)
							if customFont != "" {
								el.Font(customFont)
							}
							if selectable {
								el.Selectable().SelectionColor(selColor)
							}
						}

						row.Children(func() {
							if offs := rd.inlineAt[b.paraIdx]; len(offs) > 0 {
								shown, prefix := sliceText, 0
								if sliceIndent {
									shown, prefix = "\u3000\u3000"+sliceText, len("\u3000\u3000")
								}
								var at []int
								var pics []fq.ChapterImage
								for k, off := range offs {
									if off >= sliceStart && off < sliceEnd && k < len(ch.InlineImages[b.paraIdx]) {
										at = append(at, prefix+off-sliceStart)
										pics = append(pics, ch.InlineImages[b.paraIdx][k])
									}
								}
								a.fqReaderInlinePictures(c, f, shown, at, pics, ui.Font{Family: shapeFont, Size: fontSize, LineHeight: lineH}, layout.textW)
							}
							if isTTSPara || isCommentPara {
								shown := sliceText
								if sliceIndent {
									shown = "\u3000\u3000" + sliceText
								}
								hlAlpha := onOff[float32](isTTSPara,
									onOff[float32](rp.dark, 0.16, 0.10),
									onOff[float32](rp.dark, 0.12, 0.07),
								)
								hlColor := rp.accent.Alpha(hlAlpha)
								lt := ui.ShapeText(shown, ui.Font{Family: shapeFont, Size: fontSize, LineHeight: lineH}, layout.textW)
								for li, ln := range lt.Lines() {
									startX := ln.Rect.X
									if li == 0 && sliceIndent {
										startX = lt.Caret(2).X
									}
									endX := ln.Rect.X + ln.Rect.W
									if endX <= startX {
										continue
									}
									stripH := min(max(fontSize+4, ln.Rect.H-3), fontSize*1.40)
									stripTop := ln.Rect.Y + (ln.Rect.H-stripH)*0.5
									// Absolute children paint over the flow; -1 keeps the
									// strip under the glyphs and their selection hits.
									ui.Box(c).Absolute().ZIndex(-1).
										Left(startX - fqDualHighlightPadX).
										Top(stripTop).
										Width((endX - startX) + 2*fqDualHighlightPadX).
										Height(stripH).
										Radius(5).
										Background(hlColor)
								}
							}
							renderSliceText()
							if hasParaBubble {
								bubbleLeft := min(layout.colW-24, b.lastLineEndX+fqDualBubbleGapX)
								bubbleTop := max(float32(0), b.lastLineMidY-fqDualBubbleHalfH)
								a.fqReaderParaBubbleInline(c, rd, rp, b.paraIdx, paraMeta, bubbleLeft, bubbleTop)
							}
						})
					case fqBookBlockLockedCard:
						ui.Box(c.Key("locked-wrap")).Padding(0, bubbleGutter, 0, 0).Children(func() {
							a.fqReaderDualLockedCard(c, rd, rp, ch)
						})
					case fqBookBlockEndCard:
						padRight := bubbleGutter
						if pg.isColophonOnly {
							padRight = 0
						}
						ui.Box(c.Key("end-wrap")).Padding(0, padRight, 0, 0).Children(func() {
							a.fqReaderDualEndCard(c, rd, rp, nb, ch, pg.isColophonOnly)
						})
					}
				}
			})
		})

		ftrRow := ui.Row(c.Key("run-ftr")).Height(fqDualRunFooterH).AlignItems(ui.Center)
		if rightLeaf {
			ftrRow.Justify(ui.End)
		}
		ftrRow.Children(func() {
			rawText(c, footerText).FontSize(11).TextColor(rp.faint).SingleLine()
		})
	})
}

func (a *app) fqReaderDualHeader(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, ch *fq.ChapterContent, bubbleGutter, fontSize float32, selectable bool, selColor ui.Color) {
	ui.Column(c.Key("fq-rd-hdr")).Padding(6, bubbleGutter, 16, 0).Gap(8).Children(func() {
		if eyebrow := rd.chapterOrderLabel(rd.order, nb.totalChapters); eyebrow != "" {
			ui.Text(c, tl(eyebrow)).FontSize(11.5).FontWeight(600).TextColor(rp.accent).SingleLine()
		}
		if strings.TrimSpace(ch.Title) != "" {
			t := rawText(c, ch.Title).FontSize(fontSize + 7).FontWeight(700).TextColor(rp.strong).LineHeight(1.32)
			if family := a.fqBodyFont(rd); family != "" {
				t.Font(family)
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
		ui.Box(c).Width(42).Height(2).Radius(1).Margin(4, 0, 0, 0).Background(rp.accent.Alpha(0.45))
	})
}

func (a *app) fqReaderDualLockedCard(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, ch *fq.ChapterContent) {
	title, body, isPaid := a.fqLockedCopy(rd, ch)
	ui.Column(c.Key("fq-rd-locked")).Padding(14, 16).Gap(9).Radius(12).AlignItems(ui.Center).
		Background(rp.chrome).Border(1, rp.accent.Alpha(0.28)).Children(func() {
		ui.Box(c).Size(32, 32).Radius(16).Center().Background(rp.accent.Alpha(0.12)).Children(func() {
			ui.Icon(c, fqIconLock).Size(15, 15).TextColor(rp.accent)
		})
		ui.Text(c, tl(title)).FontSize(14).FontWeight(700).TextColor(rp.strong)
		ui.Text(c, tl(body)).FontSize(12).LineHeight(1.48).TextColor(rp.muted).TextAlign(ui.Center).MaxWidth(420)
		ui.Row(c).Gap(8).Justify(ui.Center).AlignItems(ui.Center).Wrap().Children(func() {
			a.fqLockedActions(c, rd, rp, isPaid)
		})
	})
}

func (a *app) fqReaderDualEndCard(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, ch *fq.ChapterContent, colophonOnly bool) {
	padTop := onOff[float32](colophonOnly, 12, 14)
	padBot := onOff[float32](colophonOnly, 12, 6)
	ui.Column(c.Key("fq-rd-end")).Padding(padTop, 0, padBot, 0).Gap(12).AlignItems(ui.Stretch).Children(func() {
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
					rawText(c, ch.Title).FontSize(11.5).TextColor(rp.faint).SingleLine().MaxWidth(300)
				}
			})
		}

		if nb.nextID != "" {
			nextBtn := ui.ButtonBase(c.Key("fq-next-ch")).Column().Padding(11, 20).Gap(3).Radius(12).
				Center().FocusRing(false).Background(rp.accent).Label(tl("下一章")).HandleInput(fqShieldPointer)
			if nextBtn.Hovered() {
				nextBtn.Opacity(0.92)
			}
			nextBtn.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl("下一章")).FontSize(14).FontWeight(700).TextColor(white).SingleLine()
					ui.Icon(c, iconNext).Size(14, 14).TextColor(white)
				})
				if strings.TrimSpace(nb.nextTitle) != "" {
					rawText(c, nb.nextTitle).FontSize(11.5).TextColor(white.Alpha(0.86)).SingleLine().MaxWidth(360)
				}
			})
			if nextBtn.Clicked() {
				a.fqOpenChapter(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder)
			}
		} else {
			ui.Box(c.Key("fq-next-ch-done")).Padding(10, 18).Radius(12).Center().
				Background(rp.chrome).Border(1, rp.hairline).Children(func() {
				ui.Text(c, tl("已是最新章节")).FontSize(12.5).TextColor(rp.muted).SingleLine()
			})
		}

		ui.Row(c).Gap(8).Justify(ui.Center).AlignItems(ui.Center).Wrap().Children(func() {
			prevBtn := ui.ButtonBase(c.Key("fq-prev-ch")).Row().Height(34).PaddingX(14).Gap(5).Radius(9).
				Center().FocusRing(false).Border(1, rp.hairline).Disabled(nb.prevID == "").Label(tl("上一章")).HandleInput(fqShieldPointer)
			prevBtn.Background(onOff(prevBtn.Hovered() && nb.prevID != "", rp.hover, rp.chrome))
			prevBtn.Children(func() {
				ui.Icon(c, iconBack).Size(13, 13).TextColor(onOff(nb.prevID == "", rp.faint, rp.muted))
				ui.Text(c, tl("上一章")).FontSize(12.5).FontWeight(500).TextColor(onOff(nb.prevID == "", rp.faint, rp.text)).SingleLine()
			})
			if prevBtn.Clicked() && nb.prevID != "" {
				a.fqOpenChapter(rd.sourceID, rd.bookID, nb.prevID, nb.prevOrder)
			}

			tocBtn := ui.ButtonBase(c.Key("fq-toc-back")).Row().Height(34).PaddingX(14).Gap(5).Radius(9).
				Center().FocusRing(false).Border(1, rp.hairline).Label(tl("返回目录")).HandleInput(fqShieldPointer)
			tocBtn.Background(onOff(tocBtn.Hovered(), rp.hover, rp.chrome))
			tocBtn.Children(func() {
				ui.Icon(c, fqIconTOC).Size(13, 13).TextColor(rp.muted)
				ui.Text(c, tl("返回目录")).FontSize(12.5).FontWeight(500).TextColor(rp.text).SingleLine()
			})
			if tocBtn.Clicked() {
				a.fqReaderOpenTOC()
			}

			if fqNormSource(rd.sourceID) == fq.BuiltinSourceID {
				cmBtn := ui.ButtonBase(c.Key("fq-end-comments")).Row().Height(34).PaddingX(14).Gap(5).Radius(9).
					Center().FocusRing(false).Border(1, rp.hairline).Label(tl("查看本章评论")).HandleInput(fqShieldPointer)
				cmBtn.Background(onOff(cmBtn.Hovered(), rp.hover, rp.chrome))
				cmBtn.Children(func() {
					ui.Icon(c, fqIconComment).Size(13, 13).TextColor(rp.muted)
					ui.Text(c, tl("查看本章评论")).FontSize(12.5).FontWeight(500).TextColor(rp.text).SingleLine()
				})
				if cmBtn.Clicked() {
					rd.comments.open = true
					a.fqReaderSelectCommentScope(fqCommentScopeChapter)
				}
			}
		})
	})
}
