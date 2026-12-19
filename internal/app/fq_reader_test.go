// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

func fqReaderHTMLChapter(bookID, itemID, bookName, author, title, prevID, nextID string, paragraphs []string, extra map[string]any) string {
	var body strings.Builder
	for _, p := range paragraphs {
		body.WriteString("<p>")
		body.WriteString(p)
		body.WriteString("</p>")
	}
	ch := map[string]any{
		"bookId":     bookID,
		"itemId":     itemID,
		"bookName":   bookName,
		"author":     author,
		"title":      title,
		"preItemId":  prevID,
		"nextItemId": nextID,
		"content":    body.String(),
	}
	for k, v := range extra {
		ch[k] = v
	}
	raw, _ := json.Marshal(map[string]any{
		"reader": map[string]any{
			"chapterData": ch,
		},
	})
	return fmt.Sprintf(`<html><script>window.__INITIAL_STATE__=%s;</script></html>`, raw)
}

func makeFQParagraphs(n int, prefix string) []string {
	out := make([]string, n)
	for i := range n {
		out[i] = fmt.Sprintf("%s第%d段：夜风拂过长街，灯火在青石板上拉出细长的倒影，远处的钟声缓缓回荡在沉睡的城池上空，行人脚步匆匆却不愿惊扰这份宁静。", prefix, i+1)
	}
	return out
}

func TestFQReaderProgressSaveCheckpointAndRestore(t *testing.T) {
	const bookID = "7200000000000000001"
	const ch1ID = "7200000000000000101"
	paras := makeFQParagraphs(50, "正文")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "长夜行", "墨客", "第一章 夜风", "", "", paras, nil))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(960, 640)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()
	tt.Frame()

	rd := &a.fq.reader
	if rd.scroll.MaxY <= 200 {
		t.Fatalf("expected scrollable chapter, got MaxY=%v", rd.scroll.MaxY)
	}
	// Initial progress saved on chapter open.
	saved, ok := a.fq.svc.GetShelfItem(fq.BuiltinSourceID, bookID)
	if !ok || saved.LastItemID != ch1ID || saved.LastOrder != 1 {
		t.Fatalf("initial progress not saved: ok=%v item=%+v", ok, saved)
	}

	// Scroll to ~45% and let the 1.5s debounce timer checkpoint progress.
	wantY := rd.scroll.MaxY * 0.45
	rd.scroll.Y = wantY
	tt.Frame()
	if !rd.dirtyProgress {
		t.Fatal("expected dirtyProgress after scroll change")
	}
	tt.Advance(fqProgressDebounce + 100*time.Millisecond)
	tt.Frame()

	saved, ok = a.fq.svc.GetShelfItem(fq.BuiltinSourceID, bookID)
	if !ok || saved.ParagraphIndex <= 0 || saved.ScrollOffset < 0.35 || saved.ScrollOffset > 0.55 {
		t.Fatalf("debounced progress mismatch: ok=%v para=%d offset=%v", ok, saved.ParagraphIndex, saved.ScrollOffset)
	}
	savedPara := saved.ParagraphIndex
	savedOffset := saved.ScrollOffset

	// Pop reader and reopen the exact same chapter: must restore saved position, NOT reset to 0.
	a.fqPop()
	tt.Frame()
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 reopen")
	for range 4 {
		tt.Frame()
	}

	after, _ := a.fq.svc.GetShelfItem(fq.BuiltinSourceID, bookID)
	if after.ParagraphIndex != savedPara || after.ScrollOffset < 0.35 {
		t.Fatalf("reopening same chapter clobbered progress: got para=%d off=%v, want para=%d off=%v",
			after.ParagraphIndex, after.ScrollOffset, savedPara, savedOffset)
	}
	gotRatio := a.fq.reader.currentScrollRatio()
	if gotRatio < savedOffset-0.08 || gotRatio > savedOffset+0.08 {
		t.Fatalf("scroll position not restored: got ratio=%.3f (Y=%.1f MaxY=%.1f), want ~%.3f",
			gotRatio, a.fq.reader.scroll.Y, a.fq.reader.scroll.MaxY, savedOffset)
	}
}

func TestFQReaderLockedChaptersNoToastError(t *testing.T) {
	const bookID = "7200000000000000002"
	const svipID = "7200000000000000201"
	const paidID = "7200000000000000202"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + svipID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, svipID, "试读书", "作者甲", "第十章 试读章", "", paidID,
				[]string{"这是网页端可见的试读第一段。"},
				map[string]any{"isChapterLock": true, "needPay": 0}))
		case "/reader/" + paidID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, paidID, "付费书", "作者乙", "第十一章 付费章", svipID, "",
				[]string{"这是付费试读片段。"},
				map[string]any{"needPay": 1, "isPaidStory": true}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	a.switchMode(modeFanqie)
	a.toast = ""

	// 1. web_svip_required
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, svipID, 10)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "svip chapter")
	if a.toast != "" {
		t.Fatalf("locked svip chapter triggered unexpected toast: %q", a.toast)
	}
	if !a.fq.reader.chapter.Locked || a.fq.reader.chapter.LockReason != fq.LockReasonWebSVIP {
		t.Fatalf("expected locked web_svip_required, got locked=%v reason=%q",
			a.fq.reader.chapter.Locked, a.fq.reader.chapter.LockReason)
	}
	for _, want := range []string{
		"这是网页端可见的试读第一段。",
		"默认阅读通道暂不可用，当前已回退网页试读；可点击重新加载，或登录 SVIP 网页账号 / 配置外部解析",
		"登录网页账号",
		"配置外部解析 / 书源",
		"重新加载",
		"网页试读",
	} {
		if !tt.HasText(want) {
			t.Fatalf("svip locked card missing %q; texts=%q", want, tt.Texts())
		}
	}

	// 2. paid
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, paidID, 11)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil && a.fq.reader.itemID == paidID }, "paid chapter")
	if a.toast != "" {
		t.Fatalf("locked paid chapter triggered unexpected toast: %q", a.toast)
	}
	if !a.fq.reader.chapter.Locked || a.fq.reader.chapter.LockReason != fq.LockReasonPaid {
		t.Fatalf("expected locked paid, got locked=%v reason=%q",
			a.fq.reader.chapter.Locked, a.fq.reader.chapter.LockReason)
	}
	for _, want := range []string{
		"这是付费试读片段。",
		"当前为付费章节，仅支持阅读已授权内容",
		"登录网页账号",
		"重新加载",
	} {
		if !tt.HasText(want) {
			t.Fatalf("paid locked card missing %q; texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText("配置外部解析 / 书源") {
		t.Fatalf("paid chapter card should not display sidecar/sources button: %q", tt.Texts())
	}

	// Clicking 登录网页账号 opens the Fanqie web account login modal.
	if err := tt.Click("登录网页账号"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.fqModalOpen() || !a.fq.authUI.authOpen {
		t.Fatalf("expected 登录网页账号 to open Fanqie auth modal, got modal=%v authOpen=%v", a.fqModalOpen(), a.fq.authUI.authOpen)
	}
}

func TestFQReaderEnglishUIProseIntegrity(t *testing.T) {
	const bookID = "7200000000000000003"
	const ch1ID = "7200000000000000301"
	// Exact enText keys embedded as standalone paragraphs and inside prose.
	paras := []string{
		"设置",
		"返回",
		"上一章",
		"他在设置好机关后转身返回，仿佛回到上一章的起点。",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reader/"+ch1ID {
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "设置", "返回", "上一章", "", "", paras, nil))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter load")

	// Add a bookmark whose snippet/note also match exact enText keys.
	a.fqReaderAddBookmark(0, "返回")
	a.toast = ""

	setUILang(langEnglish)
	defer setUILang("")
	tt.Frame()

	// UI chrome must be translated.
	for _, enChrome := range []string{"Find", "Bookmarks", "Typography", "End of chapter"} {
		if !tt.HasText(enChrome) {
			t.Fatalf("expected English UI chrome %q; texts=%q", enChrome, tt.Texts())
		}
	}
	// Raw Chinese prose must remain completely untranslated.
	for _, zhProse := range paras {
		if !tt.HasText(zhProse) {
			t.Fatalf("Chinese prose %q was corrupted under English UI; texts=%q", zhProse, tt.Texts())
		}
	}

	// Highlighted inline rawRichText search must ALSO preserve Chinese prose untranslated.
	a.fq.reader.searchOpen = true
	a.fq.reader.searchQuery = "返回"
	tt.Frame()
	if !tt.HasText("他在设置好机关后转身返回，仿佛回到上一章的起点。") {
		t.Fatalf("highlighted rawRichText prose corrupted under English UI; texts=%q", tt.Texts())
	}
	if _, ok := tt.Access("返回"); !ok {
		t.Fatalf("standalone rawRichText label %q was translated under English UI", "返回")
	}

	// Bookmark drawer snippet & note must stay untranslated.
	a.fq.reader.searchOpen = false
	a.fqReaderOpenBookmarks()
	tt.Frame()
	if !tt.HasText("设置") || !tt.HasText("返回") {
		t.Fatalf("bookmark snippet/note corrupted under English UI; texts=%q", tt.Texts())
	}
}

func TestFQReaderSearchInChapterAndCachedBookJump(t *testing.T) {
	const bookID = "7200000000000000004"
	const ch1ID = "7200000000000000401"
	const ch2ID = "7200000000000000402"

	ch1Paras := makeFQParagraphs(20, "一")
	ch1Paras[1] = "抬头望去，星辰点缀着墨色天幕，一颗星辰悄然坠落。"
	ch1Paras[8] = "他轻声念出星辰的名字。"
	ch1Paras[17] = "远方的星辰再次闪烁。"

	ch2Paras := makeFQParagraphs(40, "二")
	ch2Paras[28] = "众人终于抵达传说中的深海遗迹入口，石门缓缓开启。"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "星海录", "观星者", "第一章 观星", "", ch2ID, ch1Paras, map[string]any{"order": 1}))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "星海录", "观星者", "第二章 遗迹", ch1ID, "", ch2Paras, map[string]any{"order": 2}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(1024, 680)
	a.switchMode(modeFanqie)

	// Pre-populate chapter 2 into local disk cache via Service.Chapter.
	if _, err := a.fq.svc.Chapter(context.Background(), fq.BuiltinSourceID, bookID, ch2ID, false); err != nil {
		t.Fatal(err)
	}

	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()

	// Cmd+F opens search bar and focuses input.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	rd := &a.fq.reader
	if !rd.searchOpen {
		t.Fatal("expected Cmd+F to open reader search bar")
	}
	if !tt.Focused("查找章节内容…") {
		t.Fatal("expected search input to receive focus after Cmd+F")
	}

	// Search for "星辰" -> 4 matches (2 in para 1, 1 in para 8, 1 in para 17).
	tt.Type("星辰")
	tt.Frame()
	if len(rd.matches) != 4 || rd.matchIdx != 0 || !tt.HasText("1 / 4") {
		t.Fatalf("unexpected match state: len=%d idx=%d texts=%q", len(rd.matches), rd.matchIdx, tt.Texts())
	}

	// Enter advances and wraps 1 -> 2 -> 3 -> 4 -> 1.
	for _, want := range []struct {
		idx int
		lbl string
	}{
		{1, "2 / 4"},
		{2, "3 / 4"},
		{3, "4 / 4"},
		{0, "1 / 4"},
	} {
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if rd.matchIdx != want.idx || !tt.HasText(want.lbl) {
			t.Fatalf("after Enter got idx=%d want %d (%s)", rd.matchIdx, want.idx, want.lbl)
		}
	}

	// Shift+Enter wraps backwards 1 -> 4.
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	if rd.matchIdx != 3 || !tt.HasText("4 / 4") {
		t.Fatalf("after Shift+Enter wrap got idx=%d want 3", rd.matchIdx)
	}

	// Switch to cached-book search and jump to chapter 2 paragraph 28.
	if err := tt.Click("已缓存全书"); err != nil {
		t.Fatal(err)
	}
	rd.searchQuery = "深海遗迹"
	tt.Frame()
	if len(rd.bookHits) != 1 || rd.bookHits[0].ItemID != ch2ID || rd.bookHits[0].ParagraphIndex != 28 {
		t.Fatalf("unexpected cached book hits: %+v", rd.bookHits)
	}
	if err := tt.Click("第二章 遗迹"); err != nil {
		t.Fatal(err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil && a.fq.reader.itemID == ch2ID }, "chapter 2 jump")
	for range 4 {
		tt.Frame()
	}
	if rd.itemID != ch2ID || rd.searchBookMode {
		t.Fatalf("expected jump into chapter 2 in-chapter highlight mode, got item=%q bookMode=%v", rd.itemID, rd.searchBookMode)
	}
	if len(rd.matches) != 1 || rd.matches[0].paraIdx != 28 || rd.matchIdx != 0 {
		t.Fatalf("expected match highlighted at para 28, got matches=%+v idx=%d", rd.matches, rd.matchIdx)
	}
	if rd.scroll.Y <= 100 {
		t.Fatalf("expected reader to scroll down to para 28, got Y=%v (MaxY=%v)", rd.scroll.Y, rd.scroll.MaxY)
	}
}

func TestFQReaderBookmarksRoundTrip(t *testing.T) {
	const bookID = "7200000000000000005"
	const ch1ID = "7200000000000000501"
	const ch2ID = "7200000000000000502"

	ch1Paras := makeFQParagraphs(45, "书签测试")
	ch1Paras[22] = strings.Repeat("繁星闪烁照亮归途", 12) // 96 runes -> must trim to ~60 runes + ellipsis
	ch2Paras := makeFQParagraphs(10, "次章")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "归途", "旅人", "第一章 启程", "", ch2ID, ch1Paras, nil))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "归途", "旅人", "第二章 远行", ch1ID, "", ch2Paras, nil))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(1024, 680)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()
	tt.Frame()

	rd := &a.fq.reader
	rd.jumpToParagraph(22, false, false)
	tt.Frame()

	// Open bookmarks drawer, type optional note, and click 添加书签.
	if err := tt.Click("书签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	rd.bmNote = "关键伏笔"
	if err := tt.Click("添加书签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	bms := a.fq.svc.ListBookmarks(fq.BuiltinSourceID, bookID)
	if len(bms) != 1 {
		t.Fatalf("expected 1 bookmark, got %d", len(bms))
	}
	if bms[0].ItemID != ch1ID || bms[0].Note != "关键伏笔" {
		t.Fatalf("unexpected bookmark: %+v", bms[0])
	}
	if n := utf8.RuneCountInString(bms[0].Snippet); n > fqBookmarkExcerptRunes+1 {
		t.Fatalf("bookmark excerpt not trimmed: %d runes (%q)", n, bms[0].Snippet)
	}
	savedPara := bms[0].ParagraphIndex

	// Navigate to chapter 2, then jump back via bookmark drawer.
	rd.bookmarksOpen = false
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch2ID, 2)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil }, "chapter 2 load")
	tt.Frame()

	if err := tt.Click("书签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(bms[0].Snippet); err != nil {
		t.Fatal(err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.reader.itemID == ch1ID && a.fq.reader.chapter != nil }, "bookmark jump back to ch1")
	for range 4 {
		tt.Frame()
	}
	if rd.bookmarksOpen {
		t.Fatal("expected bookmarks drawer to close after jump")
	}
	if got := rd.currentParagraphIndex(); got < savedPara-2 || got > savedPara+2 {
		t.Fatalf("bookmark jump landed at para %d, want near %d (Y=%v MaxY=%v)", got, savedPara, rd.scroll.Y, rd.scroll.MaxY)
	}

	// Delete bookmark via drawer trash button.
	if err := tt.Click("书签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除书签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.fq.svc.ListBookmarks(fq.BuiltinSourceID, bookID); len(got) != 0 {
		t.Fatalf("expected 0 bookmarks after delete, got %d", len(got))
	}
	if !tt.HasText("还没有书签") {
		t.Fatalf("expected empty bookmark state after delete; texts=%q", tt.Texts())
	}

	// Quick-toggle bookmark button in top bar adds then removes.
	rd.bookmarksOpen = false
	tt.Frame()
	if err := tt.Click("快速书签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.fq.svc.ListBookmarks(fq.BuiltinSourceID, bookID)) != 1 {
		t.Fatal("quick bookmark add failed")
	}
	if err := tt.Click("移除书签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.fq.svc.ListBookmarks(fq.BuiltinSourceID, bookID)) != 0 {
		t.Fatal("quick bookmark remove failed")
	}
}

func newFQPageTurnReader(t *testing.T, mode string) (*app, *ui.Tester) {
	t.Helper()
	const book, item = "7200000000000000001", "7200000000000000101"
	chapter := fqReaderHTMLChapter(book, item, "夜行", "作者", "月光", "", "", makeFQParagraphs(100, "正文"), nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, chapter)
	}))
	t.Cleanup(srv.Close)
	a, tt := newFQTestApp(t, srv)
	tt.SetSize(1280, 760)
	a.switchMode(modeFanqie)
	a.fqPageMode = mode
	a.fqOpenChapter(fq.BuiltinSourceID, book, item, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter load")
	tt.Frame()
	tt.Frame()
	return a, tt
}

func TestFQReaderFontAndPageAnimationSettings(t *testing.T) {
	a, tt := newFQPageTurnReader(t, fqPageModeDouble)
	a.settingsFile = filepath.Join(t.TempDir(), "settings.json")
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	a.openModeSettings(modeFanqie)
	tt.Frame()
	tt.Frame()
	click("宋体")
	click("淡入淡出")
	if a.fqReaderFont != "song" || a.fqPageAnimation != "fade" {
		t.Fatalf("settings selected %q/%q", a.fqReaderFont, a.fqPageAnimation)
	}
	a.settingsOpen = false
	tt.Frame()
	click("排版")
	click("楷体")
	click("滑动")
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	var restored app
	restored.loadSettings(a.settingsFile)
	if restored.fqReaderFont != "kai" || restored.fqPageAnimation != "slide" || restored.fqBodyFont(&a.fq.reader) == "" {
		t.Fatalf("restored %q/%q", restored.fqReaderFont, restored.fqPageAnimation)
	}
	if restored.fqBodyFont(&fqReaderState{fontFamily: "chapter"}) != "chapter" {
		t.Fatal("lost the chapter's glyph mapping")
	}
	click("恢复默认")
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	restored.loadSettings(a.settingsFile)
	if restored.fqReaderFont != "" || restored.fqPageAnimation != "" {
		t.Fatal("reset kept the reader font or animation")
	}
}

func TestFQReaderPageAnimationFramesAndRapidTurns(t *testing.T) {
	for _, mode := range []string{fqPageModePaged, fqPageModeDouble} {
		t.Run(mode, func(t *testing.T) {
			a, tt := newFQPageTurnReader(t, mode)
			rd := &a.fq.reader
			step := onOff(mode == fqPageModeDouble, 2, 1)
			// Compare the actual body within a run, excluding the progress bars.
			body := func() uint32 {
				im := tt.Image()
				return crc32.ChecksumIEEE(im.Pix[im.PixOffset(0, 120):im.PixOffset(0, 650)])
			}
			for _, effect := range []string{"", "fade", "slide"} {
				a.fqPageAnimation = effect
				tt.Frame()
				tt.Advance(300 * time.Millisecond)
				start, page := body(), rd.pageIdx
				tt.Key(0, ui.KeyRight)
				tt.Advance(50 * time.Millisecond)
				mid := body()
				tt.Advance(300 * time.Millisecond)
				end := body()
				if rd.pageIdx != page+step || mid == start || (mid == end) != (effect == "") {
					t.Fatalf("%q page %d → %d, frames %x/%x/%x", effect, page, rd.pageIdx, start, mid, end)
				}
				tt.Key(0, ui.KeyRight)
				tt.Key(0, ui.KeyRight)
				tt.Key(0, ui.KeyLeft)
				tt.Key(0, ui.KeyLeft)
				if rd.pageIdx != page+step || rd.turnDir != -1 {
					t.Fatalf("%q rapid turns ended at %d, dir %d", effect, rd.pageIdx, rd.turnDir)
				}
				tt.Advance(400 * time.Millisecond)
				if body() != end {
					t.Fatalf("%q did not settle back on the same page", effect)
				}
			}
		})
	}
}

func TestFQReaderPagedModeNavigationAndResizeClamp(t *testing.T) {
	const bookID = "7200000000000000006"
	const ch1ID = "7200000000000000601"
	const ch2ID = "7200000000000000602"

	ch1Paras := makeFQParagraphs(40, "分页一")
	ch2Paras := makeFQParagraphs(6, "分页二")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "分页书", "作者", "第一章", "", ch2ID, ch1Paras, nil))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "分页书", "作者", "第二章", ch1ID, "", ch2Paras, nil))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(820, 520)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()

	// Switch to paged mode via typography popover.
	if err := tt.Click("排版"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("翻页"); err != nil {
		t.Fatal(err)
	}
	a.fq.reader.typoOpen = false
	tt.Frame()
	tt.Frame()

	rd := &a.fq.reader
	if a.fqPageModeValue() != "paged" {
		t.Fatalf("expected paged mode, got %q", a.fqPageModeValue())
	}
	origTotal := rd.totalPages
	if origTotal < 4 {
		t.Fatalf("expected at least 4 pages at 820x520, got %d (MaxY=%v step=%v)", origTotal, rd.scroll.MaxY, rd.pageStep)
	}
	if !tt.HasText(fmt.Sprintf("第 1 / %d 页", origTotal)) {
		t.Fatalf("missing page indicator 第 1 / %d 页; texts=%q", origTotal, tt.Texts())
	}

	// Step forward via Right, Space, PageDown and back via Left, PageUp.
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if rd.pageIdx != 1 {
		t.Fatalf("KeyRight pageIdx = %d, want 1", rd.pageIdx)
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("KeySpace pageIdx = %d, want 2", rd.pageIdx)
	}
	tt.Key(0, ui.KeyPageDown)
	tt.Frame()
	if rd.pageIdx != 3 {
		t.Fatalf("KeyPageDown pageIdx = %d, want 3", rd.pageIdx)
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("KeyLeft pageIdx = %d, want 2", rd.pageIdx)
	}
	tt.Key(0, ui.KeyPageUp)
	tt.Frame()
	if rd.pageIdx != 1 {
		t.Fatalf("KeyPageUp pageIdx = %d, want 1", rd.pageIdx)
	}

	// Jump to last page and resize window much larger -> pageIdx must clamp cleanly.
	rd.pageIdx = origTotal - 1
	rd.pageSnap = true
	tt.Frame()

	tt.SetSize(1400, 1400)
	tt.Frame()
	tt.Frame()
	if rd.totalPages >= origTotal {
		t.Fatalf("expected fewer pages after enlarging window: before=%d after=%d", origTotal, rd.totalPages)
	}
	if rd.pageIdx < 0 || rd.pageIdx >= rd.totalPages {
		t.Fatalf("pageIdx not clamped after resize: pageIdx=%d totalPages=%d", rd.pageIdx, rd.totalPages)
	}
	if rd.scroll.Y > rd.scroll.MaxY+0.5 {
		t.Fatalf("scroll.Y exceeded MaxY after resize: Y=%v MaxY=%v", rd.scroll.Y, rd.scroll.MaxY)
	}

	// Pressing Right on the last page turns to chapter 2; pressing Left on page 1 turns back to chapter 1.
	rd.pageIdx = rd.totalPages - 1
	tt.Key(0, ui.KeyRight)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil }, "turn to chapter 2")
	tt.Frame()
	if rd.pageIdx != 0 {
		t.Fatalf("new chapter should start at page 0, got %d", rd.pageIdx)
	}
	tt.Key(0, ui.KeyLeft)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.itemID == ch1ID && a.fq.reader.chapter != nil }, "turn back to chapter 1")
}

func TestFQReaderPaperThemesAndTypographyClamping(t *testing.T) {
	origLight := lightPal
	origDark := darkPal

	wantColors := map[string]struct{ bg, text, muted, chrome ui.Color }{
		"paper": {ui.Hex("#FAF8F4"), ui.Hex("#24211E"), ui.Hex("#6E6860"), ui.Hex("#F2EFE9")},
		"sepia": {ui.Hex("#F3E9D2"), ui.Hex("#3B2E1E"), ui.Hex("#78654E"), ui.Hex("#EAE0C6")},
		"green": {ui.Hex("#E3EDCD"), ui.Hex("#203020"), ui.Hex("#556855"), ui.Hex("#D7E4BE")},
		"night": {ui.Hex("#15171A"), ui.Hex("#C8CDD3"), ui.Hex("#7A828C"), ui.Hex("#1D2024")},
	}
	for name, want := range wantColors {
		got := fqReaderPaletteFor(name, lightPal)
		if got.bg != want.bg || got.text != want.text || got.muted != want.muted || got.chrome != want.chrome {
			t.Fatalf("theme %q colors mismatch: got bg=%v text=%v muted=%v chrome=%v", name, got.bg, got.text, got.muted, got.chrome)
		}
	}
	follow := fqReaderPaletteFor("follow", darkPal)
	if follow.bg != darkPal.bg || follow.text != darkPal.text || follow.strong != darkPal.strong || follow.muted != darkPal.muted || follow.hairline != darkPal.hairline {
		t.Fatal("follow theme did not mirror active global palette")
	}

	const bookID = "7200000000000000007"
	const ch1ID = "7200000000000000701"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "排版测试", "作者", "第一章", "", "", []string{"第一段中文正文。"}, nil))
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter load")

	// Default CJK first-line indent applies 2em full-width space.
	if !tt.HasText("\u3000\u3000第一段中文正文。") {
		t.Fatalf("expected default 2em CJK indent; texts=%q", tt.Texts())
	}

	// Open typography popover and cycle all 5 swatches.
	if err := tt.Click("排版"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, sw := range fqReaderThemeSwatches {
		if err := tt.Click(sw.label); err != nil {
			t.Fatalf("click theme %q: %v", sw.label, err)
		}
		tt.Frame()
		if a.fqPaperThemeValue() != sw.value {
			t.Fatalf("after click %q got theme %q, want %q", sw.label, a.fqPaperThemeValue(), sw.value)
		}
	}
	if lightPal.bg != origLight.bg || lightPal.text != origLight.text || darkPal.bg != origDark.bg || darkPal.text != origDark.text {
		t.Fatal("paper theme switching mutated global lightPal/darkPal")
	}

	// Toggle first-line indent off.
	if err := tt.Click("开关首行缩进"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("\u3000\u3000第一段中文正文。") || !tt.HasText("第一段中文正文。") {
		t.Fatalf("expected indent disabled; texts=%q", tt.Texts())
	}

	// Verify stepper clamping at min & max bounds.
	a.fqFontSize = fqMaxFontSize
	a.fqLineHeightPct = fqMaxLineHeightPct
	a.fqPageWidth = fqMaxPageWidth
	tt.Frame()
	_ = tt.Click("增大字号")
	_ = tt.Click("增大行距")
	_ = tt.Click("加宽版心")
	tt.Frame()
	if a.fqFontSizeValue() != fqMaxFontSize || a.fqLineHeightPctValue() != fqMaxLineHeightPct || a.fqPageWidthValue() != fqMaxPageWidth {
		t.Fatalf("upper clamp failed: font=%d line=%d width=%d", a.fqFontSizeValue(), a.fqLineHeightPctValue(), a.fqPageWidthValue())
	}

	a.fqFontSize = fqMinFontSize
	a.fqLineHeightPct = fqMinLineHeightPct
	a.fqPageWidth = fqMinPageWidth
	tt.Frame()
	_ = tt.Click("缩小字号")
	_ = tt.Click("减小行距")
	_ = tt.Click("收窄版心")
	tt.Frame()
	if a.fqFontSizeValue() != fqMinFontSize || a.fqLineHeightPctValue() != fqMinLineHeightPct || a.fqPageWidthValue() != fqMinPageWidth {
		t.Fatalf("lower clamp failed: font=%d line=%d width=%d", a.fqFontSizeValue(), a.fqLineHeightPctValue(), a.fqPageWidthValue())
	}

	// Step up once from min and then reset to defaults.
	if err := tt.Click("增大字号"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("增大行距"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("加宽版心"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.fqFontSizeValue() != fqMinFontSize+fqFontStep || a.fqLineHeightPctValue() != fqMinLineHeightPct+fqLineHeightStepPct || a.fqPageWidthValue() != fqMinPageWidth+fqPageWidthStep {
		t.Fatalf("stepper increment failed: font=%d line=%d width=%d", a.fqFontSizeValue(), a.fqLineHeightPctValue(), a.fqPageWidthValue())
	}
	if err := tt.Click("恢复默认"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.fqFontSizeValue() != fqDefaultFontSize || a.fqLineHeightPctValue() != fqDefaultLineHeightPct || a.fqPageWidthValue() != fqDefaultPageWidth || a.fq.reader.noIndent {
		t.Fatalf("reset failed: font=%d line=%d width=%d noIndent=%v", a.fqFontSizeValue(), a.fqLineHeightPctValue(), a.fqPageWidthValue(), a.fq.reader.noIndent)
	}
}

func TestFQReaderEscapeLayeringAndTOCDrawerAutoLoad(t *testing.T) {
	const bookID = "7200000000000000008"
	const ch1ID = "7200000000000000801"
	const ch2ID = "7200000000000000802"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/reader/directory/detail":
			json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"chapterListWithVolume": [][]map[string]any{
						{
							{"itemId": ch1ID, "title": "第一章 起风", "volume_name": "第一卷 初章", "needPay": 0},
							{"itemId": ch2ID, "title": "第二章 落雪", "volume_name": "第一卷 初章", "needPay": 0},
						},
					},
				},
			})
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "四季", "作者", "第一章 起风", "", ch2ID, []string{"起风了。"}, nil))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "四季", "作者", "第二章 落雪", ch1ID, "", []string{"落雪了。"}, nil))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	a.switchMode(modeFanqie)

	// Open chapter directly without visiting detail page first.
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")

	// Open TOC drawer -> auto-loads Directory via svc.Directory.
	if err := tt.Click("目录"); err != nil {
		t.Fatal(err)
	}
	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.toc != nil && len(a.fq.reader.toc.chapters) == 2
	}, "reader TOC auto-load")
	if !tt.HasText("第一卷 初章") || !tt.HasText("第二章 落雪") {
		t.Fatalf("TOC drawer missing auto-loaded chapters; texts=%q", tt.Texts())
	}

	// Reverse order toggle.
	if err := tt.Click("正序"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.fq.reader.toc.reverse || !tt.HasText("倒序") {
		t.Fatal("TOC drawer reverse toggle failed")
	}

	// Layer all overlays simultaneously and verify strict Escape peel order:
	// search -> typography -> bookmarks -> TOC -> pop reader.
	rd := &a.fq.reader
	rd.tocOpen = true
	rd.bookmarksOpen = true
	rd.typoOpen = true
	rd.searchOpen = true
	if !a.fqReaderHasOverlay() {
		t.Fatal("expected fqReaderHasOverlay == true")
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if rd.searchOpen || !rd.typoOpen || !rd.bookmarksOpen || !rd.tocOpen {
		t.Fatalf("1st Escape should close search only: %v %v %v %v", rd.searchOpen, rd.typoOpen, rd.bookmarksOpen, rd.tocOpen)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if rd.typoOpen || !rd.bookmarksOpen || !rd.tocOpen {
		t.Fatalf("2nd Escape should close typo only: %v %v %v", rd.typoOpen, rd.bookmarksOpen, rd.tocOpen)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if rd.bookmarksOpen || !rd.tocOpen {
		t.Fatalf("3rd Escape should close bookmarks only: %v %v", rd.bookmarksOpen, rd.tocOpen)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if rd.tocOpen || a.fqReaderHasOverlay() {
		t.Fatalf("4th Escape should close TOC and clear hasOverlay: toc=%v has=%v", rd.tocOpen, a.fqReaderHasOverlay())
	}
	if top := a.fq.top(); top == nil || top.kind != fqPageReader {
		t.Fatalf("reader popped prematurely on 4th Escape: %+v", top)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if top := a.fq.top(); top != nil {
		t.Fatalf("5th Escape should pop reader, got %+v", top)
	}
}

func TestFQReaderPrefetchSkipsLockedAndPrefetchesUnlocked(t *testing.T) {
	const bookID = "7200000000000000009"
	const ch1ID = "7200000000000000901"
	const ch2ID = "7200000000000000902"
	const ch3ID = "7200000000000000903"

	var hitsMu sync.Mutex
	hits := map[string]int{}
	var ch2Fetched atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsMu.Lock()
		hits[r.URL.Path]++
		hitsMu.Unlock()
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "预取书", "作者", "第一章", "", ch2ID, []string{"第一章正文"}, nil))
		case "/reader/" + ch2ID:
			ch2Fetched.Add(1)
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "预取书", "作者", "第二章", ch1ID, ch3ID, []string{"第二章正文"}, nil))
		case "/reader/" + ch3ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch3ID, "预取书", "作者", "第三章", ch2ID, "", []string{"试读"}, map[string]any{"needPay": 1, "isChapterLock": true}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	a.switchMode(modeFanqie)

	// Seed detail TOC with ch1 (free), ch2 (free), ch3 (locked).
	d := newFQDetailState(fq.BookSummary{SourceID: fq.BuiltinSourceID, BookID: bookID, Title: "预取书"})
	d.applyVolumes([]fq.Volume{{
		Name: "正文",
		Chapters: []fq.ChapterMeta{
			{ItemID: ch1ID, Title: "第一章", Order: 1},
			{ItemID: ch2ID, Title: "第二章", Order: 2},
			{ItemID: ch3ID, Title: "第三章", Order: 3, Locked: true, NeedPay: 1},
		},
	}}, nil)
	a.fq.push(&fqPage{kind: fqPageDetail, title: "预取书", detail: d})

	// Opening ch1 must prefetch unlocked ch2 once.
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "ch1 load")
	deadline := time.Now().Add(2 * time.Second)
	for ch2Fetched.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := ch2Fetched.Load(); got != 1 {
		t.Fatalf("expected unlocked ch2 to be prefetched once, got %d", got)
	}

	// Opening ch2 must NOT prefetch known locked ch3 on web without sidecar.
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch2ID, 2)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil }, "ch2 load")
	time.Sleep(80 * time.Millisecond)
	hitsMu.Lock()
	ch3Hits := hits["/reader/"+ch3ID]
	hitsMu.Unlock()
	if ch3Hits != 0 {
		t.Fatalf("expected 0 prefetch requests for locked ch3 without sidecar, got %d", ch3Hits)
	}
}

func TestFQReaderUnmappedFontBannerDisablesInChapterSearch(t *testing.T) {
	a, tt := newFQTestApp(t, nil)
	a.switchMode(modeFanqie)
	a.fq.push(&fqPage{kind: fqPageReader, title: "阅读"})
	a.fq.reader.sourceID = fq.BuiltinSourceID
	a.fq.reader.bookID = "7200000000000000010"
	a.fq.reader.itemID = "7200000000000001001"
	a.fq.reader.chapter = &fq.ChapterContent{
		BookID:       "7200000000000000010",
		ItemID:       "7200000000000001001",
		Title:        "新字体测试章",
		Paragraphs:   []string{"包含未映射字形的段落"},
		FontID:       "abcdef012345678",
		FontUnmapped: true,
	}
	a.fq.reader.fontLoaded = true
	a.fq.reader.fontFamily = "fq-abcdef012345678"
	a.fq.reader.searchOpen = true
	a.fq.reader.searchQuery = "段落"
	tt.Frame()

	if !tt.HasText("检测到新字体（已自动加载字形显示），复制与书内查找暂不可用") {
		t.Fatalf("missing unmapped font banner; texts=%q", tt.Texts())
	}
	if !tt.HasText("当前字体未映射，本章查找暂不可用") {
		t.Fatalf("missing search-disabled note for unmapped font; texts=%q", tt.Texts())
	}
	if len(a.fq.reader.matches) != 0 {
		t.Fatalf("expected 0 matches for unmapped font chapter, got %d", len(a.fq.reader.matches))
	}
}

func BenchmarkFQReaderChapterRender(b *testing.B) {
	dir := b.TempDir()
	a := withRoots(&app{
		pages:  []*page{stub("推荐", 1)},
		posted: make(chan func(), 64),
		newFQService: func(cfg fq.Config) (*fq.Service, error) {
			cfg.Dir = dir
			cfg.DisableOHG = true
			cfg.HTTPClient = &http.Client{Transport: fqOfflineRoundTripper{}}
			return fq.NewService(cfg)
		},
	})
	tt := newTester(a)
	tt.SetSize(1280, 800)
	a.switchMode(modeFanqie)

	// 100 paragraphs (~10 KiB UTF-8 Chinese prose).
	const unit = "晨雾渐渐散去，远山在淡金色的曦光中显露出连绵的轮廓，溪水沿着鹅卵石蜿蜒流淌，林间传来清脆的鸟鸣。"
	paras := make([]string, 100)
	totalBytes := 0
	for i := range paras {
		paras[i] = fmt.Sprintf("第%03d段，%s", i+1, unit)
		totalBytes += len(paras[i])
	}
	if totalBytes < 9500 {
		b.Fatalf("benchmark chapter too small: %d bytes", totalBytes)
	}

	a.fq.push(&fqPage{kind: fqPageReader, title: "阅读"})
	rd := &a.fq.reader
	rd.sourceID = fq.BuiltinSourceID
	rd.bookID = "7200000000000009999"
	rd.itemID = "7200000000000099901"
	rd.order = 12
	rd.pendingPara = -1
	rd.pendingRestoreRatio = -1
	rd.chapter = &fq.ChapterContent{
		BookID:     rd.bookID,
		ItemID:     rd.itemID,
		BookName:   "山河行记",
		Author:     "基准测试",
		Title:      "第十二章 晨雾散尽",
		Order:      12,
		PrevItemID: "7200000000000099900",
		NextItemID: "7200000000000099902",
		Paragraphs: paras,
		SourceName: fq.SourceWeb,
	}
	rd.prepareChapter(rd.chapter)
	// Warm up initial layout and paragraph bounds measurement.
	tt.Frame()
	tt.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tt.Frame()
	}
}

func TestFQSourceBadge(t *testing.T) {
	rd := &fqReaderState{sourceID: fq.BuiltinSourceID}
	cases := []struct {
		name string
		ch   *fq.ChapterContent
		want string
		raw  bool
	}{
		{"cached", &fq.ChapterContent{Cached: true, SourceName: fq.SourceApp}, "缓存", false},
		{"sidecar", &fq.ChapterContent{SourceName: fq.SourceSidecar}, "Sidecar", true},
		{"app-full", &fq.ChapterContent{SourceName: fq.SourceApp}, "番茄正文", false},
		{"app-locked", &fq.ChapterContent{SourceName: fq.SourceApp, Locked: true}, "试读", false},
		{"web-full", &fq.ChapterContent{SourceName: fq.SourceWeb}, "网页正文", false},
		{"web-locked", &fq.ChapterContent{SourceName: fq.SourceWeb, Locked: true}, "网页试读", false},
	}
	for _, tc := range cases {
		got, raw := fqSourceBadge(nil, rd, tc.ch)
		if got != tc.want || raw != tc.raw {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", tc.name, got, raw, tc.want, tc.raw)
		}
	}
}

func TestFQReaderRecoversFromStaleShelfItemIDAndFormatsDelistedBook(t *testing.T) {
	const bookID = "7200000000000000888"
	const staleItemID = "7200000000000088899"
	const ch1ID = "7200000000000088801"
	const ch2ID = "7200000000000088802"
	const delistedBookID = "7200000000000000999"
	const delistedItemID = "7200000000000099901"

	var staleReqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reading/reader/full/v":
			item := r.URL.Query().Get("item_id")
			if item == staleItemID || item == delistedItemID {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"code":101004,"message":"该书不存在或已停止合作，请去书城阅读新书"}`)
				return
			}
			http.NotFound(w, r)
		case "/api/reader/directory/detail":
			if r.URL.Query().Get("bookId") == bookID {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"code":0,"data":{"chapterListWithVolume":[[{"itemId":%q,"title":"第一章 新起点","needPay":0,"realChapterOrder":1},{"itemId":%q,"title":"第二章 修订版","needPay":0,"realChapterOrder":2}]]}}`, ch1ID, ch2ID)
				return
			}
			http.NotFound(w, r)
		case "/reader/" + staleItemID, "/reader/" + delistedItemID:
			staleReqCount.Add(1)
			http.NotFound(w, r)
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "连载测试书", "测试作者", "第二章 修订版", ch1ID, "",
				[]string{"这是修订后的第二章正文内容。"}, nil))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	a.switchMode(modeFanqie)

	// 1. Resuming a shelf item with a stale/deleted LastItemID recovers via fresh
	// Directory matching LastOrder and updates shelf progress.
	if _, err := a.fq.svc.AddToShelf(fq.ShelfItem{
		BookID:     bookID,
		SourceID:   fq.BuiltinSourceID,
		Title:      "连载测试书",
		LastItemID: staleItemID,
		LastOrder:  2,
		InShelf:    true,
	}); err != nil {
		t.Fatal(err)
	}
	a.fq.reloadLocal()

	a.fqResumeShelfItem(fq.ShelfItem{
		BookID:     bookID,
		SourceID:   fq.BuiltinSourceID,
		Title:      "连载测试书",
		LastItemID: staleItemID,
		LastOrder:  2,
		InShelf:    true,
	})
	waitFQ(t, a, tt, func() bool {
		return !a.fq.reader.loading && a.fq.reader.chapter != nil
	}, "stale chapter recovery")

	if a.fq.reader.err != "" {
		t.Fatalf("unexpected reader error after recovery: %q", a.fq.reader.err)
	}
	if a.fq.reader.itemID != ch2ID || a.fq.reader.order != 2 {
		t.Fatalf("recovered reader = (%s, %d), want (%s, 2)", a.fq.reader.itemID, a.fq.reader.order, ch2ID)
	}
	if a.toast != "原章节已更新，已定位至对应章节" && !tt.HasText("原章节已更新，已定位至对应章节") {
		t.Fatalf("missing recovery toast, a.toast=%q texts=%q", a.toast, tt.Texts())
	}
	saved, ok := a.fq.svc.GetShelfItem(fq.BuiltinSourceID, bookID)
	if !ok || saved.LastItemID != ch2ID || saved.LastOrder != 2 {
		t.Fatalf("shelf progress not updated after recovery: ok=%v %+v", ok, saved)
	}

	// 2. When Book Detail already has chapters loaded, fqStartOrResume skips a
	// stale LastItemID not present in d.chapters without hitting the dead ID.
	if _, err := a.fq.svc.SetProgress(fq.ShelfItem{
		BookID:     bookID,
		SourceID:   fq.BuiltinSourceID,
		LastItemID: staleItemID,
		LastOrder:  2,
	}); err != nil {
		t.Fatal(err)
	}
	a.fq.reloadLocal()
	prevStaleReqs := staleReqCount.Load()
	d := newFQDetailState(fq.BookSummary{SourceID: fq.BuiltinSourceID, BookID: bookID, Title: "连载测试书"})
	d.chapters = []fq.ChapterMeta{
		{ItemID: ch1ID, BookID: bookID, Title: "第一章 新起点", Order: 1, RealOrder: 1},
		{ItemID: ch2ID, BookID: bookID, Title: "第二章 修订版", Order: 2, RealOrder: 2},
	}
	a.fqStartOrResume(d)
	waitFQ(t, a, tt, func() bool {
		return !a.fq.reader.loading && a.fq.reader.chapter != nil
	}, "detail start/resume skips stale id")
	if staleReqCount.Load() != prevStaleReqs {
		t.Fatalf("fqStartOrResume should not request stale itemID when directory is loaded (reqs=%d->%d)", prevStaleReqs, staleReqCount.Load())
	}
	if a.fq.reader.itemID != ch2ID {
		t.Fatalf("fqStartOrResume opened %q, want %q", a.fq.reader.itemID, ch2ID)
	}

	// 3. Truly delisted book shows clean localized error instead of raw app+web error.
	a.fqOpenChapter(fq.BuiltinSourceID, delistedBookID, delistedItemID, 1)
	waitFQ(t, a, tt, func() bool {
		return !a.fq.reader.loading && a.fq.reader.err != ""
	}, "delisted book error")
	if a.fq.reader.err != "该书在当前渠道已下架或停止合作" {
		t.Fatalf("delisted reader err = %q, want clean localized message", a.fq.reader.err)
	}
}

func TestFQReaderCurrentParagraphIndexBinarySearch(t *testing.T) {
	paras := make([]string, 200)
	paraY := make([]float32, 200)
	for i := range paras {
		paras[i] = "正文段落"
		paraY[i] = float32(100 + i*48)
	}
	rd := &fqReaderState{
		chapter:        &fq.ChapterContent{Paragraphs: paras},
		paraY:          paraY,
		paraMeasured:   true,
		paraYMonotonic: true,
	}
	rd.scroll.MaxY = float32(100 + 199*48)

	cases := []struct {
		scrollY float32
		want    int
	}{
		{0, 0},   // probe 24 < paraY[0]=100 -> falls back to ratio 0
		{76, 0},  // probe 100 == paraY[0]
		{123, 0}, // probe 147 < paraY[1]=148
		{124, 1}, // probe 148 == paraY[1]
		{100 + 99*48, 99},
		{rd.scroll.MaxY, 199},
	}
	for _, tc := range cases {
		rd.scroll.Y = tc.scrollY
		if got := rd.currentParagraphIndex(); got != tc.want {
			t.Errorf("scrollY=%.1f: currentParagraphIndex() = %d, want %d", tc.scrollY, got, tc.want)
		}
	}
}

func fqRectHasNonBgPixels(img *image.RGBA, r ui.Rect, bg ui.Color) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	x0 := max(b.Min.X, int(math.Floor(float64(r.X))))
	y0 := max(b.Min.Y, int(math.Floor(float64(r.Y))))
	x1 := min(b.Max.X, int(math.Ceil(float64(r.X+r.W))))
	y1 := min(b.Max.Y, int(math.Ceil(float64(r.Y+r.H))))
	br, bgc, bb := int(bg.R), int(bg.G), int(bg.B)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			dr := int(c.R) - br
			dg := int(c.G) - bgc
			db := int(c.B) - bb
			if dr < 0 {
				dr = -dr
			}
			if dg < 0 {
				dg = -dg
			}
			if db < 0 {
				db = -db
			}
			if dr+dg+db >= 12 {
				return true
			}
		}
	}
	return false
}

func TestFQReaderPagedWheelTapTurnSwipeChromeHideAndEdgeButtons(t *testing.T) {
	const bookID = "7200000000000095001"
	const ch1ID = "7200000000000095101"
	const ch2ID = "7200000000000095102"

	ch1Paras := makeFQParagraphs(42, "翻页交互首章")
	ch2Paras := makeFQParagraphs(12, "翻页交互次章")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "触控翻页录", "青岚", "第一章 春水生", "", ch2ID, ch1Paras, map[string]any{"order": 1}))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "触控翻页录", "青岚", "第二章 归舟", ch1ID, "", ch2Paras, map[string]any{"order": 2}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	a.settingsFile = settingsPath
	a.fqPaperTheme = "paper"
	tt.SetSize(960, 640)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()
	tt.Frame()

	// In scroll mode, typography popover must hide 点击翻页.
	if err := tt.Click("排版"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("点击翻页") {
		t.Fatal("点击翻页 row should stay hidden in scroll mode")
	}

	// Switch to single-page 翻页 mode -> 点击翻页 row appears and defaults to 关闭.
	if err := tt.Click("翻页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, lbl := range []string{"点击翻页", "关闭", "左右", "左中右"} {
		if !tt.HasText(lbl) {
			t.Fatalf("missing tap-turn control %q in typography popover; texts=%q", lbl, tt.Texts())
		}
	}
	if a.fqTapTurnValue() != fqTapTurnOff {
		t.Fatalf("default tapTurn = %q, want %q", a.fqTapTurnValue(), fqTapTurnOff)
	}
	a.fq.reader.typoOpen = false
	tt.Frame()
	tt.Frame()

	rd := &a.fq.reader
	if rd.totalPages < 4 {
		t.Fatalf("expected >= 4 pages in paged mode, got %d", rd.totalPages)
	}

	// 1. Default 关闭: tapping body does not turn pages.
	tt.ClickAt(760, 320)
	tt.Frame()
	if rd.pageIdx != 0 {
		t.Fatalf("tap with tapTurn=off should not turn page, got pageIdx=%d", rd.pageIdx)
	}

	// 2. Always-visible edge ‹ › buttons render visibly without hover and step pages when clicked.
	tt.Move(480, 320)
	tt.Frame()
	nextEdge, okNext := tt.Access("下一页")
	if !okNext {
		t.Fatal("missing right edge button 下一页 in paged mode")
	}
	if nextEdge.Bounds.W < 44 {
		t.Fatalf("right edge zone width = %.1f, want >= 44", nextEdge.Bounds.W)
	}
	paperBg := fqReaderPaletteFor("paper", lightPal).bg
	if !fqRectHasNonBgPixels(tt.Image(), nextEdge.Bounds, paperBg) {
		t.Fatalf("right edge pill should render visibly even without hover (bounds=%+v)", nextEdge.Bounds)
	}
	if err := tt.Click("下一页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if rd.pageIdx != 1 {
		t.Fatalf("after clicking edge 下一页: pageIdx=%d, want 1", rd.pageIdx)
	}
	tt.Move(480, 320)
	tt.Frame()
	prevEdge, okPrev := tt.Access("上一页")
	if !okPrev {
		t.Fatal("missing left edge button 上一页 on page 1")
	}
	if prevEdge.Bounds.W < 44 {
		t.Fatalf("left edge zone width = %.1f, want >= 44", prevEdge.Bounds.W)
	}
	if !fqRectHasNonBgPixels(tt.Image(), prevEdge.Bounds, paperBg) {
		t.Fatalf("left edge pill should render visibly even without hover (bounds=%+v)", prevEdge.Bounds)
	}
	if err := tt.Click("上一页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if rd.pageIdx != 0 {
		t.Fatalf("after clicking edge 上一页: pageIdx=%d, want 0", rd.pageIdx)
	}

	// 3. Single-page 翻页 mode wheel: whole-page step, cooldown, and zero scroll.Y drift on tiny/momentum scroll.
	tt.Move(480, 320)
	tt.Wheel(480, 320, 0, 60)
	tt.Frame()
	if rd.pageIdx != 1 {
		t.Fatalf("downward wheel in paged mode: pageIdx=%d, want 1", rd.pageIdx)
	}
	wantY := rd.scroll.Y
	// Sub-threshold tick must be consumed without stepping or drifting rd.scroll.Y.
	tt.Advance(200 * time.Millisecond)
	tt.Scroll(480, 320, 0, 1)
	tt.Frame()
	if rd.pageIdx != 1 || math.Abs(float64(rd.scroll.Y-wantY)) > 0.5 {
		t.Fatalf("sub-threshold scroll drifted paged state: pageIdx=%d scrollY=%.2f (want 1, %.2f)", rd.pageIdx, rd.scroll.Y, wantY)
	}
	// Momentum scroll must be consumed without stepping or drifting rd.scroll.Y.
	tt.Advance(200 * time.Millisecond)
	if !a.fqHandlePagedWheel(nil, rd, ui.InputEvent{Kind: ui.InputScroll, DY: 60, Momentum: true, Time: tt.Now()}) {
		t.Fatal("momentum scroll must be consumed in paged mode")
	}
	tt.Frame()
	if rd.pageIdx != 1 || math.Abs(float64(rd.scroll.Y-wantY)) > 0.5 {
		t.Fatalf("momentum scroll drifted paged state: pageIdx=%d scrollY=%.2f (want 1, %.2f)", rd.pageIdx, rd.scroll.Y, wantY)
	}
	// Finger swipe & fling over paged scroll container steps once and momentum never drifts rd.scroll.Y.
	tt.Advance(200 * time.Millisecond)
	tt.FingerDown(480, 420)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(480, 405)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(480, 340)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(480, 260)
	tt.Advance(16 * time.Millisecond)
	tt.FingerUp(480, 260)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("finger swipe up in paged mode: pageIdx=%d, want 2", rd.pageIdx)
	}
	expectedPage2Y := min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
	if math.Abs(float64(rd.scroll.Y-expectedPage2Y)) > 0.5 {
		t.Fatalf("finger fling momentum drifted scroll.Y=%.2f off page boundary %.2f", rd.scroll.Y, expectedPage2Y)
	}
	// Upward wheel after cooldown steps back one page.
	tt.Advance(200 * time.Millisecond)
	tt.Wheel(480, 320, 0, -60)
	tt.Frame()
	if rd.pageIdx != 1 {
		t.Fatalf("upward wheel in paged mode: pageIdx=%d, want 1", rd.pageIdx)
	}

	// 4. Tap-to-turn 左右 mode: left half prev, right half next, horizontal swipe left/right, canceled press ignored.
	a.fqSetTapTurn(fqTapTurnLR)
	tt.Frame()
	// Right half tap -> next page (1 -> 2).
	tt.ClickAt(700, 320)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("lr right-half tap: pageIdx=%d, want 2", rd.pageIdx)
	}
	// Left half tap -> prev page (2 -> 1).
	tt.ClickAt(260, 320)
	tt.Frame()
	if rd.pageIdx != 1 {
		t.Fatalf("lr left-half tap: pageIdx=%d, want 1", rd.pageIdx)
	}
	// Horizontal swipe left -> next page (1 -> 2).
	tt.Press(600, 320)
	tt.Move(520, 324)
	tt.Release(520, 324)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("horizontal swipe left: pageIdx=%d, want 2", rd.pageIdx)
	}
	// Horizontal swipe right -> prev page (2 -> 1).
	tt.Press(340, 320)
	tt.Move(430, 316)
	tt.Release(430, 316)
	tt.Frame()
	if rd.pageIdx != 1 {
		t.Fatalf("horizontal swipe right: pageIdx=%d, want 1", rd.pageIdx)
	}
	// Canceled press must not step.
	tt.Press(700, 320)
	tt.CancelPress()
	tt.Frame()
	if rd.pageIdx != 1 {
		t.Fatalf("canceled press should not step page, got %d", rd.pageIdx)
	}
	// Interactive child button (end-of-chapter 返回目录) must remain clickable with tap-to-turn active.
	rd.pageIdx = rd.totalPages - 1
	rd.pageSnap = true
	tt.Frame()
	tt.Frame()
	if err := tt.Click("返回目录"); err != nil {
		t.Fatalf("child button 返回目录 not clickable under tapTurn=lr: %v", err)
	}
	tt.Frame()
	if !rd.tocOpen {
		t.Fatal("clicking 返回目录 inside paged body should open TOC instead of turning page")
	}
	rd.tocOpen = false
	rd.pageIdx = 1
	rd.pageSnap = true
	tt.Frame()

	// 5. Tap-to-turn 左中右 mode: left 1/3 prev, right 1/3 next, middle 1/3 toggles chromeHidden, Escape restores chrome.
	a.fqSetTapTurn(fqTapTurnLCR)
	tt.Frame()
	// Right 1/3 tap (> 640 on 960px stage) -> next page (1 -> 2).
	tt.ClickAt(800, 320)
	tt.Frame()
	if rd.pageIdx != 2 {
		t.Fatalf("lcr right-third tap: pageIdx=%d, want 2", rd.pageIdx)
	}
	// Left 1/3 tap (< 320 on 960px stage) -> prev page (2 -> 1).
	tt.ClickAt(160, 320)
	tt.Frame()
	if rd.pageIdx != 1 {
		t.Fatalf("lcr left-third tap: pageIdx=%d, want 1", rd.pageIdx)
	}
	// Middle 1/3 tap (480 on 960px stage) -> hides top bar & status strip, grows viewport height.
	visibleViewportH := rd.viewportH
	tt.ClickAt(480, 320)
	tt.Frame()
	tt.Frame()
	if !rd.chromeHidden || !a.fqReaderChromeHidden(rd) {
		t.Fatalf("middle-third tap should hide chrome: chromeHidden=%v", rd.chromeHidden)
	}
	if _, ok := tt.Find("排版"); ok {
		t.Fatalf("top bar 排版 should be hidden when chromeHidden=true; texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("目录"); ok {
		t.Fatalf("top bar 目录 should be hidden when chromeHidden=true; texts=%q", tt.Texts())
	}
	if tt.HasText(fmt.Sprintf("第 %d / %d 页", rd.pageIdx+1, rd.totalPages)) {
		t.Fatalf("status strip should be hidden when chromeHidden=true; texts=%q", tt.Texts())
	}
	if rd.viewportH <= visibleViewportH+40 {
		t.Fatalf("hiding chrome should expand viewportH: before=%.1f after=%.1f", visibleViewportH, rd.viewportH)
	}
	// Escape restores chrome instead of popping the reader.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if rd.chromeHidden {
		t.Fatal("Escape should restore chromeHidden=false")
	}
	if a.fq.top() == nil || a.fq.top().kind != fqPageReader {
		t.Fatal("Escape with chromeHidden=true must not exit the reader")
	}
	if !tt.HasText("排版") || !tt.HasText("目录") {
		t.Fatalf("top bar should be visible after Escape restores chrome; texts=%q", tt.Texts())
	}

	// Middle 1/3 tap again hides chrome; tapping middle 1/3 a second time restores it.
	tt.ClickAt(480, 320)
	tt.Frame()
	if !rd.chromeHidden {
		t.Fatal("second middle tap should hide chrome")
	}
	tt.ClickAt(480, 320)
	tt.Frame()
	if rd.chromeHidden {
		t.Fatal("third middle tap should show chrome again")
	}

	// With auto-read active in 左中右 mode, middle 1/3 toggles pause instead of chromeHidden and does not double-fire.
	a.fqAutoReadStart()
	rd.autoRead.panelOpen = false
	tt.Frame()
	if rd.autoRead.paused {
		t.Fatal("auto-read should start unpaused")
	}
	tt.ClickAt(480, 320)
	tt.Frame()
	if !rd.autoRead.paused || rd.chromeHidden {
		t.Fatalf("middle tap during auto-read should pause without hiding chrome: paused=%v chromeHidden=%v", rd.autoRead.paused, rd.chromeHidden)
	}
	tt.ClickAt(480, 320)
	tt.Frame()
	if rd.autoRead.paused {
		t.Fatal("second middle tap during auto-read should resume")
	}
	a.fqAutoReadStop()
	tt.Frame()

	// Switching mode to scroll resets chromeHidden; leaving reader resets chromeHidden.
	tt.ClickAt(480, 320)
	tt.Frame()
	if !rd.chromeHidden {
		t.Fatal("expected chromeHidden=true before mode switch")
	}
	a.fqReaderSetPageMode(fqPageModeScroll)
	tt.Frame()
	if rd.chromeHidden {
		t.Fatal("switching to scroll mode must reset chromeHidden")
	}
	a.fqReaderSetPageMode(fqPageModePaged)
	tt.Frame()
	tt.ClickAt(480, 320)
	tt.Frame()
	a.fqPop()
	if rd.chromeHidden {
		t.Fatal("leaving reader via fqPop must reset chromeHidden")
	}

	// 6. Settings persistence round-trip for fqTapTurn (and invalid fallback).
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	rawJSON, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawJSON), `"fqTapTurn": "lcr"`) {
		t.Fatalf("settings.json missing fqTapTurn lcr:\n%s", rawJSON)
	}
	var reloaded app
	reloaded.loadSettings(settingsPath)
	if reloaded.fqTapTurnValue() != fqTapTurnLCR {
		t.Fatalf("reloaded fqTapTurn = %q, want %q", reloaded.fqTapTurnValue(), fqTapTurnLCR)
	}

	// Settings UI row & English translations check.
	var missed []string
	prevMissed := trMissed
	trMissed = func(zh, en string) {
		missed = append(missed, zh+" -> "+en)
	}
	defer func() {
		trMissed = prevMissed
		setUILang("")
	}()
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "reopen chapter for i18n check")
	setUILang(langEnglish)
	a.fq.reader.typoOpen = true
	tt.Frame()
	for _, enWant := range []string{"Tap to turn", "L / R", "L / C / R"} {
		if !tt.HasText(enWant) {
			t.Fatalf("missing English tap-turn label %q; texts=%q", enWant, tt.Texts())
		}
	}
	a.fq.reader.typoOpen = false
	if len(missed) > 0 {
		t.Fatalf("untranslated strings in English tap-turn UI: %v", missed)
	}
}
