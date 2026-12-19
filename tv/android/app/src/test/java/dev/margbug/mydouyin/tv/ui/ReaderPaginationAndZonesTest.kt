package dev.margbug.mydouyin.tv.ui

import dev.margbug.mydouyin.tv.core.Episode
import dev.margbug.mydouyin.tv.remote.KeyInput
import dev.margbug.mydouyin.tv.remote.ReaderOverlay
import dev.margbug.mydouyin.tv.remote.RemoteKey
import dev.margbug.mydouyin.tv.remote.RemoteMachine
import dev.margbug.mydouyin.tv.remote.RemoteState
import dev.margbug.mydouyin.tv.remote.UiIntent
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Verifies #481 reader pagination invariants, anchor stability across typography changes,
 * L-shaped touch hotzones, TOC range mapping, and RemoteMachine TOC overlay transitions.
 */
class ReaderPaginationAndZonesTest {

    /** Deterministic line measurer simulating wrapping at [charsPerLine] with fixed [lineHeightPx]. */
    private fun fixedWidthMeasurer(charsPerLine: Int, lineHeightPx: Float): (String) -> List<MeasuredLine> = { text ->
        val out = mutableListOf<MeasuredLine>()
        var offset = 0
        while (offset < text.length) {
            val end = minOf(text.length, offset + charsPerLine)
            out += MeasuredLine(startChar = offset, endChar = end, heightPx = lineHeightPx)
            offset = end
        }
        out
    }

    private fun sampleHundredParagraphs(): List<String> = List(100) { idx ->
        val sentences = (idx % 5) + 2
        buildString {
            append("第${idx + 1}段：")
            repeat(sentences) { s ->
                append("山风穿过长街，灯火在青石板上拉出细长的影子，这是第${idx + 1}段第${s + 1}句。")
            }
        }
    }

    @Test
    fun paginationPreservesEveryCharacterWithZeroOverlapAndRespectsViewportHeight() {
        val paragraphs = sampleHundredParagraphs()
        val configs = listOf(
            Triple(18, 1.4f, 1800f),
            Triple(18, 1.8f, 1800f),
            Triple(22, 1.6f, 1800f),
            Triple(28, 2.0f, 1600f),
            Triple(14, 1.8f, 920f),
        )

        for ((fontSp, lineMult, viewportH) in configs) {
            val charsPerLine = (340 / fontSp).coerceAtLeast(8)
            val lineHeightPx = fontSp * lineMult * 2.5f
            val paraGapPx = fontSp * 0.5f * 2.5f
            val headerH = 140f
            val footerH = 72f

            val pages = paginateChapter(
                paragraphs = paragraphs,
                viewportHeightPx = viewportH,
                headerHeightPx = headerH,
                paraGapPx = paraGapPx,
                endFooterHeightPx = footerH,
                measureLines = fixedWidthMeasurer(charsPerLine, lineHeightPx),
            )

            assertTrue("expected multiple pages for 100 paragraphs", pages.size > 5)
            assertTrue("only page 0 shows chapter header", pages.first().showHeader)
            pages.drop(1).forEach { page ->
                assertFalse("non-first page ${page.pageIndex} must not repeat header", page.showHeader)
            }

            // Every page strictly fits within viewportHeightPx (never clips a line vertically).
            pages.forEachIndexed { idx, page ->
                assertEquals(idx, page.pageIndex)
                assertTrue(
                    "page $idx height ${page.usedHeightPx} exceeded viewport $viewportH (font=$fontSp, lh=$lineMult)",
                    page.usedHeightPx <= viewportH + 0.01f,
                )
            }

            // Reconstruct every paragraph by concatenating all slices across all pages:
            // 100% character fidelity, zero dropped characters, zero duplicated characters.
            val rebuilt = mutableMapOf<Int, StringBuilder>()
            var lastSeenPara = -1
            var lastSeenEnd = 0
            for (page in pages) {
                for (slice in page.slices) {
                    if (slice.paragraphIndex == lastSeenPara) {
                        assertEquals(
                            "adjacent slices of paragraph ${slice.paragraphIndex} must be strictly contiguous",
                            lastSeenEnd,
                            slice.startChar,
                        )
                    } else {
                        assertTrue(
                            "paragraphs must advance monotonically",
                            slice.paragraphIndex > lastSeenPara,
                        )
                    }
                    rebuilt.getOrPut(slice.paragraphIndex) { StringBuilder() }.append(slice.text)
                    lastSeenPara = slice.paragraphIndex
                    lastSeenEnd = slice.endChar
                }
            }

            assertEquals(paragraphs.size, rebuilt.size)
            paragraphs.forEachIndexed { idx, raw ->
                assertEquals(
                    "paragraph $idx text drifted under font=$fontSp, lh=$lineMult",
                    normalizeReaderParagraph(raw),
                    rebuilt[idx].toString(),
                )
            }
        }
    }

    @Test
    fun lastPageRemainsTopAlignedWithoutRepeatingPenultimateLines() {
        // 3 short paragraphs sized so page 0 fills completely and page 1 receives only the final 2 lines.
        val paragraphs = listOf(
            "甲".repeat(30), // normalized len 32 -> 4 lines @ 8 chars/line
            "乙".repeat(30), // normalized len 32 -> 4 lines @ 8 chars/line
            "丙".repeat(14), // normalized len 16 -> 2 lines @ 8 chars/line
        )
        // Header = 100, lineHeight = 50, paraGap = 20.
        // Page 0 fits: header(100) + para0(4*50=200) + gap(20) + para1(4*50=200) = 520 <= 540.
        // Page 1 gets ONLY para2(2*50=100) + endFooter(40) = 140 << 540.
        val pages = paginateChapter(
            paragraphs = paragraphs,
            viewportHeightPx = 540f,
            headerHeightPx = 100f,
            paraGapPx = 20f,
            endFooterHeightPx = 40f,
            measureLines = fixedWidthMeasurer(charsPerLine = 8, lineHeightPx = 50f),
        )

        assertEquals(2, pages.size)
        assertEquals(listOf(0, 1), pages[0].slices.map { it.paragraphIndex })
        assertEquals(listOf(2), pages[1].slices.map { it.paragraphIndex })
        assertEquals(normalizeReaderParagraph(paragraphs[2]), pages[1].slices.single().text)
        assertTrue("end footer fits below the 2 final lines", pages[1].showEndFooter)
        assertEquals(140f, pages[1].usedHeightPx, 0.01f)
    }

    @Test
    fun rePaginatingWithNewTypographyMapsAnchorBackToExactCharacter() {
        val paragraphs = sampleHundredParagraphs()
        val pagesBefore = paginateChapter(
            paragraphs = paragraphs,
            viewportHeightPx = 1600f,
            headerHeightPx = 140f,
            paraGapPx = 20f,
            endFooterHeightPx = 60f,
            measureLines = fixedWidthMeasurer(charsPerLine = 20, lineHeightPx = 64f),
        )

        // Pick a mid-chapter page and capture its top reading anchor (paragraphIndex, charOffset).
        val midPage = pagesBefore[pagesBefore.size / 2]
        val anchor = midPage.firstAnchor
        assertTrue(anchor.paragraphIndex > 10)

        // Re-paginate with larger font and looser line height (fewer chars/line, taller lines).
        val pagesAfterBigger = paginateChapter(
            paragraphs = paragraphs,
            viewportHeightPx = 1600f,
            headerHeightPx = 180f,
            paraGapPx = 30f,
            endFooterHeightPx = 70f,
            measureLines = fixedWidthMeasurer(charsPerLine = 13, lineHeightPx = 96f),
        )
        val newIndexBigger = findPageForAnchor(pagesAfterBigger, anchor)
        val landedBigger = pagesAfterBigger[newIndexBigger]
        assertTrue(
            "bigger-font page $newIndexBigger must contain anchor $anchor",
            landedBigger.slices.any {
                it.paragraphIndex == anchor.paragraphIndex && anchor.charOffset in it.startChar until it.endChar
            },
        )

        // Re-paginate with smaller font and tighter line height (more chars/line, shorter lines).
        val pagesAfterSmaller = paginateChapter(
            paragraphs = paragraphs,
            viewportHeightPx = 1600f,
            headerHeightPx = 110f,
            paraGapPx = 14f,
            endFooterHeightPx = 50f,
            measureLines = fixedWidthMeasurer(charsPerLine = 28, lineHeightPx = 46f),
        )
        val newIndexSmaller = findPageForAnchor(pagesAfterSmaller, anchor)
        val landedSmaller = pagesAfterSmaller[newIndexSmaller]
        assertTrue(
            "smaller-font page $newIndexSmaller must contain anchor $anchor",
            landedSmaller.slices.any {
                it.paragraphIndex == anchor.paragraphIndex && anchor.charOffset in it.startChar until it.endChar
            },
        )
    }

    @Test
    fun emptyAndBlankParagraphsPaginateSafely() {
        val emptyPages = paginateChapter(
            paragraphs = emptyList(),
            viewportHeightPx = 1000f,
            headerHeightPx = 120f,
            paraGapPx = 16f,
            endFooterHeightPx = 0f,
            measureLines = fixedWidthMeasurer(20, 48f),
        )
        assertEquals(1, emptyPages.size)
        assertTrue(emptyPages[0].showHeader)
        assertTrue(emptyPages[0].slices.isEmpty())
        assertEquals(0, findPageForAnchor(emptyPages, ReaderAnchor(0, 0)))

        val sparsePages = paginateChapter(
            paragraphs = listOf("   ", "第一段正文。", "", "   ", "第五段正文。"),
            viewportHeightPx = 1000f,
            headerHeightPx = 120f,
            paraGapPx = 16f,
            endFooterHeightPx = 40f,
            measureLines = fixedWidthMeasurer(20, 48f),
        )
        assertEquals(listOf(1, 4), sparsePages.single().slices.map { it.paragraphIndex })
        // Anchor pointing at skipped blank paragraph 2 advances cleanly to the page containing paragraph 4.
        assertEquals(0, findPageForAnchor(sparsePages, ReaderAnchor(2, 0)))
    }

    @Test
    fun phonePageTurnHasThreeColumnsAndResistanceOnlyAtTheBookEnds() {
        assertEquals(ReaderTapZone.PREV, classifyPhoneReaderTap(299f, 1000f))
        assertEquals(ReaderTapZone.MENU, classifyPhoneReaderTap(300f, 1000f))
        assertEquals(ReaderTapZone.MENU, classifyPhoneReaderTap(700f, 1000f))
        assertEquals(ReaderTapZone.NEXT, classifyPhoneReaderTap(701f, 1000f))
        assertEquals(-100f, readerDragOffset(-100f, true), 0.01f)
        assertEquals(-22f, readerDragOffset(-100f, false), 0.01f)
        assertEquals(22f, readerDragOffset(100f, false), 0.01f)
        assertEquals(false, commitReaderDrag(-100f, -350f, 400f, 350f))
        assertEquals(true, commitReaderDrag(-101f, 0f, 400f, 350f))
        assertEquals(true, commitReaderDrag(25f, 351f, 400f, 350f))
        assertEquals(false, commitReaderDrag(25f, -351f, 400f, 350f))
        assertEquals(4000L, autoTurnDelayMs(1, ReaderAutoScrollSpeed.FAST.charsPerMinute))
        assertEquals(30000L, autoTurnDelayMs(250, ReaderAutoScrollSpeed.MEDIUM.charsPerMinute))
    }

    @Test
    fun lShapedTapZonesPartitionAllNineRegionsInPortraitAndLandscape() {
        val viewports = listOf(
            1216f to 2640f, // Portrait ColorOS phone (#481)
            2640f to 1216f, // Landscape tablet/phone
        )

        for ((w, h) in viewports) {
            val left = w * 0.15f
            val centerX = w * 0.50f
            val right = w * 0.85f
            val top = h * 0.10f
            val midY = h * 0.50f
            val bottom = h * 0.90f

            // Top row (upper bar of upper-left L): all PREV.
            assertEquals(ReaderTapZone.PREV, classifyReaderTapZone(left, top, w, h))
            assertEquals(ReaderTapZone.PREV, classifyReaderTapZone(centerX, top, w, h))
            assertEquals(ReaderTapZone.PREV, classifyReaderTapZone(right, top, w, h))

            // Middle row: Left = PREV, Center = MENU, Right = NEXT.
            assertEquals(ReaderTapZone.PREV, classifyReaderTapZone(left, midY, w, h))
            assertEquals(ReaderTapZone.MENU, classifyReaderTapZone(centerX, midY, w, h))
            assertEquals(ReaderTapZone.NEXT, classifyReaderTapZone(right, midY, w, h))

            // Bottom row (lower bar of lower-right L): all NEXT.
            assertEquals(ReaderTapZone.NEXT, classifyReaderTapZone(left, bottom, w, h))
            assertEquals(ReaderTapZone.NEXT, classifyReaderTapZone(centerX, bottom, w, h))
            assertEquals(ReaderTapZone.NEXT, classifyReaderTapZone(right, bottom, w, h))

            // Exact center rectangle corners belong to MENU.
            assertEquals(ReaderTapZone.MENU, classifyReaderTapZone(w * READER_ZONE_LEFT_RATIO, h * READER_ZONE_TOP_RATIO, w, h))
            assertEquals(ReaderTapZone.MENU, classifyReaderTapZone(w * READER_ZONE_RIGHT_RATIO, h * READER_ZONE_BOTTOM_RATIO, w, h))

            // 1px outside center rectangle edges belong to PREV / NEXT.
            assertEquals(ReaderTapZone.PREV, classifyReaderTapZone(w * READER_ZONE_LEFT_RATIO - 1f, midY, w, h))
            assertEquals(ReaderTapZone.NEXT, classifyReaderTapZone(w * READER_ZONE_RIGHT_RATIO + 1f, midY, w, h))
            assertEquals(ReaderTapZone.PREV, classifyReaderTapZone(centerX, h * READER_ZONE_TOP_RATIO - 1f, w, h))
            assertEquals(ReaderTapZone.NEXT, classifyReaderTapZone(centerX, h * READER_ZONE_BOTTOM_RATIO + 1f, w, h))
        }
    }

    @Test
    fun tocRangesAndDisplayIndexWorkForLongNovelsInBothSortOrders() {
        val episodes = List(1050) { idx -> Episode(index = idx, id = "item_$idx", title = "第${idx + 1}章") }

        val ascRanges = buildTocRanges(episodes.size, reversed = false)
        assertEquals(11, ascRanges.size)
        assertEquals("1-100", ascRanges.first().label)
        assertEquals(0, ascRanges.first().listStartIndex)
        assertEquals("1001-1050", ascRanges.last().label)
        assertEquals(1000, ascRanges.last().listStartIndex)

        val descRanges = buildTocRanges(episodes.size, reversed = true)
        assertEquals(11, descRanges.size)
        assertEquals("1050-1001", descRanges.first().label)
        assertEquals(0, descRanges.first().listStartIndex)
        assertEquals("1000-901", descRanges[1].label)
        assertEquals(50, descRanges[1].listStartIndex)
        assertEquals("100-1", descRanges.last().label)
        assertEquals(950, descRanges.last().listStartIndex)

        // Verify reversed listStartIndex points at the exact chapter advertised by the chip.
        val reversedEpisodes = episodes.asReversed()
        assertEquals(1049, reversedEpisodes[descRanges[0].listStartIndex].index)
        assertEquals(999, reversedEpisodes[descRanges[1].listStartIndex].index)
        assertEquals(99, reversedEpisodes[descRanges.last().listStartIndex].index)

        // Verify active chapter index lookup and centering in both orders.
        assertEquals(520, findTocDisplayIndex(episodes, currentItemId = "item_520", currentChapterIndex = 520, reversed = false))
        assertEquals(529, findTocDisplayIndex(episodes, currentItemId = "item_520", currentChapterIndex = 520, reversed = true))
        assertEquals(516, centeredTocTargetIndex(520, episodes.size, visibleItemsEstimate = 9))
        assertEquals(0, centeredTocTargetIndex(2, episodes.size, visibleItemsEstimate = 9))
    }

    @Test
    fun remoteMachineTransitionsCleanlyBetweenReadingMenuAndInReaderToc() {
        var state: RemoteState = RemoteState.Reader(RemoteState.DetailSheet)

        // Open menu -> open TOC replaces menu (mutually exclusive).
        state = RemoteMachine.onIntent(state, UiIntent.OpenReaderMenu).state
        assertTrue((state as RemoteState.Reader).menu)
        assertFalse(state.toc)

        state = RemoteMachine.onIntent(state, UiIntent.OpenReaderToc).state
        assertEquals(ReaderOverlay.TOC, (state as RemoteState.Reader).overlay)
        assertTrue(state.toc)
        assertFalse(state.menu)

        // D-pad arrows pass through to Compose focus while TOC is open.
        val downInToc = RemoteMachine.onKey(state, KeyInput(RemoteKey.DOWN))
        assertFalse(downInToc.consumed)
        assertEquals(ReaderOverlay.TOC, (downInToc.state as RemoteState.Reader).overlay)

        // BACK closes TOC directly back to reading (does NOT exit the reader).
        val backFromToc = RemoteMachine.onKey(state, KeyInput(RemoteKey.BACK))
        assertTrue(backFromToc.consumed)
        assertEquals(emptyList<Any>(), backFromToc.effects)
        assertEquals(ReaderOverlay.NONE, (backFromToc.state as RemoteState.Reader).overlay)
    }
}
