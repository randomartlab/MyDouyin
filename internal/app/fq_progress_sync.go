// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

const (
	fqCloudProgressOpenSyncCooldown = 60 * time.Second
	fqCloudProgressIdleDebounce     = 25 * time.Second
	fqCloudProgressUploadTimeout    = 8 * time.Second
	fqCloudProgressMinRateDelta     = 0.03
	fqCloudProgressMinParaDelta     = 2
)

type fqUploadedProgress struct {
	itemID  string
	order   int
	paraIdx int
	ratio   float64
}

type fqCloudProgressBanner struct {
	visible       bool
	bookID        string
	cloud         fq.CloudProgress
	resolvedOrder int
	resolvedTitle string
}

// fqProgressSyncState coordinates cross-device reading progress comparison,
// reader prompt banners, and throttled incremental uploads inside fqApp.
type fqProgressSyncState struct {
	banner                     fqCloudProgressBanner
	dismissed                  map[string]string
	lastUploaded               map[string]fqUploadedProgress
	openBaselineBookID         string
	openBaseline               fq.LocalProgressSnapshot
	openBaselineValid          bool
	openReopenedUnchanged      bool
	pendingAutoJump            bool
	suppressOutgoingCheckpoint bool
	fetching                   bool
	fetchGen                   uint64
	fetchBook                  string
	lastFetchAt                map[string]time.Time
	lastAuthKey                string
	idleDirty                  bool
	idleMoveAt                 time.Time
	now                        func() time.Time
}

func fqProgressNow(f *fqApp) time.Time {
	if f != nil {
		if f.progressSync.now != nil {
			return f.progressSync.now()
		}
		if f.shelfSync.now != nil {
			return f.shelfSync.now()
		}
		if f.cfg.Now != nil {
			return f.cfg.Now()
		}
	}
	return time.Now()
}

func fqCloudProgressSignature(cp fq.CloudProgress) string {
	return fmt.Sprintf("%d|%s|%d|%.3f|%d",
		cp.UpdatedAt.UTC().UnixMilli(),
		strings.TrimSpace(cp.ItemID),
		cp.ChapterOrder,
		cp.ProgressRate,
		cp.ParagraphIndex,
	)
}

func fqProgressChangedEnough(prev, cur fqUploadedProgress) bool {
	if prev.itemID != cur.itemID || prev.order != cur.order {
		return true
	}
	if math.Abs(cur.ratio-prev.ratio) >= fqCloudProgressMinRateDelta {
		return true
	}
	deltaPara := cur.paraIdx - prev.paraIdx
	if deltaPara < 0 {
		deltaPara = -deltaPara
	}
	return deltaPara >= fqCloudProgressMinParaDelta
}

func (a *app) fqProgressSyncAuth(f *fqApp) {
	if f == nil || f.authUI.authBusy {
		return
	}
	st := &f.progressSync
	key := fqAuthSessionKey(f.authStatus)
	if key == st.lastAuthKey {
		return
	}
	st.lastAuthKey = key
	st.banner = fqCloudProgressBanner{}
	st.dismissed = nil
	st.lastUploaded = nil
	st.openBaselineBookID = ""
	st.openBaselineValid = false
	st.openReopenedUnchanged = false
	st.pendingAutoJump = false
	st.fetching = false
	st.fetchGen++
	st.lastFetchAt = nil
	st.idleDirty = false
}

func (a *app) fqCanSyncCloudProgress(f *fqApp, sourceID string) bool {
	return f != nil && f.svc != nil && fqNormSource(sourceID) == fq.BuiltinSourceID &&
		!f.authUI.authBusy && f.authStatus.Authenticated && !f.authStatus.Expired
}

func fqLookupChapterByOrder(f *fqApp, rd *fqReaderState, order int) (itemID, title string) {
	if order <= 0 {
		return "", ""
	}
	toc := fqReaderActiveTOC(f, rd)
	if toc == nil || len(toc.chapters) == 0 {
		return "", ""
	}
	for i, c := range toc.chapters {
		ord := fqChapterOrder(c.Order, c.RealOrder, i+1)
		if ord == order {
			return c.ItemID, c.Title
		}
	}
	if order >= 1 && order <= len(toc.chapters) {
		c := toc.chapters[order-1]
		return c.ItemID, c.Title
	}
	return "", ""
}

func fqLookupChapterTitle(f *fqApp, rd *fqReaderState, itemID string) string {
	if itemID == "" {
		return ""
	}
	if toc := fqReaderActiveTOC(f, rd); toc != nil {
		for _, c := range toc.chapters {
			if c.ItemID == itemID {
				return c.Title
			}
		}
	}
	return ""
}

// fqProgressOnOpenBook captures the pre-open local baseline before
// fqOpenChapterAt touches LocalReadAt, evaluates any cached cloud progress
// (potentially auto-redirecting when AutoSyncCloudProgress is enabled), and
// kicks off a quiet background refresh if the last cloud sync is stale.
func (a *app) fqProgressOnOpenBook(f *fqApp, srcID, bookID, itemID string, order int) (redirectItemID string, redirectOrder int, redirected bool) {
	if f == nil {
		return "", 0, false
	}
	a.fqProgressSyncAuth(f)
	st := &f.progressSync
	st.banner = fqCloudProgressBanner{}
	st.openBaselineBookID = ""
	st.openBaselineValid = false
	st.openReopenedUnchanged = false
	st.pendingAutoJump = false
	st.idleDirty = false

	if !a.fqCanSyncCloudProgress(f, srcID) || bookID == "" {
		return "", 0, false
	}

	saved, hasSaved := f.shelfLookup(fq.BuiltinSourceID, bookID)
	baseline := fq.LocalProgressSnapshot{
		ItemID:       itemID,
		ChapterOrder: order,
	}
	if hasSaved {
		baseline.ReadAt = fq.LocalReadTime(saved)
		if saved.LastItemID == itemID || saved.LastItemID == "" {
			if saved.LastOrder > 0 && baseline.ChapterOrder <= 0 {
				baseline.ChapterOrder = saved.LastOrder
			}
			baseline.ParagraphIndex = saved.ParagraphIndex
			baseline.ScrollRatio = saved.ScrollOffset
		}
	}
	st.openBaselineBookID = bookID
	st.openBaseline = baseline
	st.openBaselineValid = true
	st.openReopenedUnchanged = hasSaved && saved.LastItemID != "" && saved.LastItemID == itemID

	// Evaluate cached CloudProgress before opening the local chapter so
	// auto-sync can jump directly without fetching the stale chapter first.
	if hasSaved && saved.CloudProgress != nil {
		cmp, cp, ord, title := a.fqCompareBookCloudProgress(f, bookID, baseline, *saved.CloudProgress)
		if cmp.ShouldPrompt && !st.isDismissed(bookID, cp) {
			if f.svc.AutoSyncCloudProgress() {
				targetItem := cp.ItemID
				if targetItem == "" && ord > 0 {
					targetItem, _ = fqLookupChapterByOrder(f, &f.reader, ord)
				}
				if targetItem != "" {
					cp.ItemID = targetItem
					if ord > 0 {
						cp.ChapterOrder = ord
					}
					if title != "" {
						cp.ChapterTitle = title
					}
					if _, err := f.svc.ApplyCloudProgress(bookID, cp); err == nil {
						f.reloadLocal()
						st.openBaselineValid = false
						st.openReopenedUnchanged = false
						st.recordUploaded(bookID, fqUploadedProgress{
							itemID:  cp.ItemID,
							order:   cp.ChapterOrder,
							paraIdx: cp.ParagraphIndex,
							ratio:   fqClampRatio(cp.ProgressRate),
						})
						a.toast = fqAutoJumpToast(ord, title)
						redirectItemID = cp.ItemID
						redirectOrder = ord
						redirected = true
					}
				} else {
					st.pendingAutoJump = true
				}
			} else {
				st.banner = fqCloudProgressBanner{
					visible:       true,
					bookID:        bookID,
					cloud:         cp,
					resolvedOrder: ord,
					resolvedTitle: title,
				}
			}
		}
	}

	a.fqRefreshBookProgress(f, bookID, false)
	return redirectItemID, redirectOrder, redirected
}

func (a *app) fqRefreshBookProgress(f *fqApp, bookID string, manual bool) {
	if !a.fqCanSyncCloudProgress(f, fq.BuiltinSourceID) || bookID == "" {
		return
	}
	st := &f.progressSync
	if st.fetching && st.fetchBook == bookID {
		return
	}
	now := fqProgressNow(f)
	if last := st.lastFetchAt[bookID]; !manual && !last.IsZero() && now.Sub(last) < fqCloudProgressOpenSyncCooldown {
		return
	}
	if st.lastFetchAt == nil {
		st.lastFetchAt = make(map[string]time.Time)
	}
	refreshHistory := manual || (!f.shelfSync.syncing && now.Sub(f.shelfSync.lastSyncAt) >= fqCloudProgressOpenSyncCooldown)
	st.fetching, st.fetchBook = true, bookID
	st.fetchGen++
	gen := st.fetchGen
	st.lastFetchAt[bookID] = now
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		err := svc.SyncBookProgress(ctx, bookID, refreshHistory)
		a.post(func() {
			if a.fq != f || st.fetchGen != gen {
				return
			}
			st.fetching = false
			top := f.top()
			active := top != nil && top.kind == fqPageReader && f.reader.bookID == bookID && fqNormSource(f.reader.sourceID) == fq.BuiltinSourceID
			if errors.Is(err, fq.ErrSessionExpired) {
				f.authStatus = svc.AuthStatus()
			}
			if err != nil {
				if manual && active {
					a.toast = "同步进度失败，请稍后重试"
				}
				return
			}
			f.reloadLocal()
			if active {
				if manual {
					delete(st.dismissed, bookID)
					a.toast = "已刷新阅读进度"
				}
				a.fqProgressEvaluateActive(f)
			}
		})
	}()
}

func (st *fqProgressSyncState) isDismissed(bookID string, cp fq.CloudProgress) bool {
	if st.dismissed == nil {
		return false
	}
	return st.dismissed[bookID] == fqCloudProgressSignature(cp)
}

func (st *fqProgressSyncState) recordUploaded(bookID string, snap fqUploadedProgress) {
	if st.lastUploaded == nil {
		st.lastUploaded = make(map[string]fqUploadedProgress)
	}
	st.lastUploaded[bookID] = snap
}

func (a *app) fqCompareBookCloudProgress(f *fqApp, bookID string, local fq.LocalProgressSnapshot, cp fq.CloudProgress) (fq.CloudProgressComparison, fq.CloudProgress, int, string) {
	rd := &f.reader
	resolveOrder := func(itemID string) int {
		return fqLookupChapterOrder(f, rd, itemID)
	}
	cmp := fq.CompareCloudProgress(local, cp, resolveOrder)
	ord := cmp.ResolvedCloudOrder
	if ord <= 0 {
		ord = cp.ChapterOrder
	}
	title := strings.TrimSpace(cp.ChapterTitle)
	if title == "" && cp.ItemID != "" {
		title = fqLookupChapterTitle(f, rd, cp.ItemID)
	}
	if title == "" && ord > 0 {
		_, title = fqLookupChapterByOrder(f, rd, ord)
	}
	return cmp, cp, ord, title
}

// fqProgressEvaluateActive re-evaluates cloud progress for the active reader
// chapter (called after background SyncCloudProgress or TOC load completes).
func (a *app) fqProgressEvaluateActive(f *fqApp) {
	if f == nil || f.svc == nil {
		return
	}
	rd := &f.reader
	if rd.bookID == "" || !a.fqCanSyncCloudProgress(f, rd.sourceID) {
		return
	}
	saved, ok := f.shelfLookup(fq.BuiltinSourceID, rd.bookID)
	if !ok || saved.CloudProgress == nil {
		return
	}
	st := &f.progressSync

	var local fq.LocalProgressSnapshot
	if st.openBaselineValid && st.openBaselineBookID == rd.bookID {
		local = st.openBaseline
		if local.ChapterOrder <= 0 && rd.order > 0 && local.ItemID == rd.itemID {
			local.ChapterOrder = rd.order
		}
	} else {
		local = fq.LocalProgressSnapshot{
			ItemID:         rd.itemID,
			ChapterOrder:   rd.order,
			ParagraphIndex: rd.currentParagraphIndex(),
			ScrollRatio:    rd.currentScrollRatio(),
			ReadAt:         fq.LocalReadTime(saved),
		}
	}

	cmp, cp, ord, title := a.fqCompareBookCloudProgress(f, rd.bookID, local, *saved.CloudProgress)
	autoSync := f.svc.AutoSyncCloudProgress()
	if !cmp.ShouldPrompt && autoSync &&
		saved.LastItemID != "" && saved.LastItemID != rd.itemID &&
		saved.LastItemID == cp.ItemID && !st.isDismissed(rd.bookID, cp) {
		// MergeCloudProgress already promoted a newer cloud chapter into the
		// store while the reader was still displaying the previous chapter.
		cmp.CloudNewer = true
		cmp.Differs = true
		cmp.ShouldPrompt = true
	}
	if !cmp.ShouldPrompt || st.isDismissed(rd.bookID, cp) {
		if st.banner.visible && st.banner.bookID == rd.bookID {
			st.banner = fqCloudProgressBanner{}
		}
		st.pendingAutoJump = false
		return
	}

	st.banner = fqCloudProgressBanner{
		visible:       true,
		bookID:        rd.bookID,
		cloud:         cp,
		resolvedOrder: ord,
		resolvedTitle: title,
	}
	if autoSync || st.pendingAutoJump {
		a.fqProgressJumpToCloud(true)
	}
}

func fqAutoJumpToast(order int, title string) string {
	switch {
	case order > 0:
		return fmt.Sprintf("已自动续读至第 %d 章", order)
	case title != "":
		return fmt.Sprintf("已自动续读至《%s》", title)
	default:
		return "已自动续读至云端最新进度"
	}
}

func fqCloudProgressPromptText(order int, title string) string {
	switch {
	case order > 0 && title != "":
		return fmt.Sprintf("检测到其他设备读到第 %d 章（%s），是否跳转？", order, title)
	case order > 0:
		return fmt.Sprintf("检测到其他设备读到第 %d 章，是否跳转？", order)
	case title != "":
		return fmt.Sprintf("检测到其他设备读到《%s》，是否跳转？", title)
	default:
		return "检测到其他设备有更新的阅读进度，是否跳转？"
	}
}

func (a *app) fqProgressDismissBanner() {
	f := a.fq
	if f == nil {
		return
	}
	st := &f.progressSync
	if st.banner.visible && st.banner.bookID != "" {
		if st.dismissed == nil {
			st.dismissed = make(map[string]string)
		}
		st.dismissed[st.banner.bookID] = fqCloudProgressSignature(st.banner.cloud)
	}
	st.banner = fqCloudProgressBanner{}
	st.openBaselineValid = false
	st.pendingAutoJump = false
}

func (a *app) fqProgressJumpToCloud(auto bool) {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	rd := &f.reader
	st := &f.progressSync
	if !st.banner.visible || st.banner.bookID != rd.bookID {
		return
	}

	cp := st.banner.cloud
	ord := st.banner.resolvedOrder
	title := st.banner.resolvedTitle
	targetItem := strings.TrimSpace(cp.ItemID)
	if targetItem == "" && ord > 0 {
		var tocTitle string
		targetItem, tocTitle = fqLookupChapterByOrder(f, rd, ord)
		if title == "" {
			title = tocTitle
		}
	}
	if targetItem == "" {
		st.pendingAutoJump = true
		a.fqReaderEnsureTOC(false)
		if !auto {
			a.toast = "正在加载目录以定位章节…"
		}
		return
	}

	cp.BookID = rd.bookID
	cp.ItemID = targetItem
	if ord > 0 {
		cp.ChapterOrder = ord
	}
	if title != "" {
		cp.ChapterTitle = title
	}
	rate := fqClampRatio(cp.ProgressRate)

	st.banner = fqCloudProgressBanner{}
	st.openBaselineValid = false
	st.openReopenedUnchanged = false
	st.pendingAutoJump = false
	st.idleDirty = false

	_, _ = f.svc.ApplyCloudProgress(rd.bookID, cp)
	f.reloadLocal()
	st.recordUploaded(rd.bookID, fqUploadedProgress{
		itemID:  targetItem,
		order:   cp.ChapterOrder,
		paraIdx: cp.ParagraphIndex,
		ratio:   rate,
	})

	if targetItem == rd.itemID && rd.chapter != nil {
		paged := a.fqIsPagedMode()
		if rate > 0 {
			rd.pendingRestoreRatio = rate
			rd.pendingPara = -1
			rd.pendingJumpCenter = false
			rd.pendingMeasureTries = 0
			if a.fqPageModeValue() == fqPageModeDouble && rd.bookLayout != nil {
				rd.pageIdx = rd.bookLayout.spreadStartForRatio(rate, rd.dualEffectiveCols())
				rd.dualAnchorPara = rd.bookLayout.paraAtPage(rd.pageIdx)
				rd.lastObservedPage = rd.pageIdx
				rd.pendingRestoreRatio = -1
			} else if a.fqPageModeValue() != fqPageModeDouble && rd.scroll.MaxY > 0.5 {
				targetY := float32(rate) * rd.scroll.MaxY
				if paged && rd.pageStep > 0 {
					rd.pageIdx = max(0, min(max(1, rd.totalPages)-1, int(targetY/rd.pageStep)))
					rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
					rd.pageSnap = true
				} else {
					rd.scroll.Y = targetY
				}
				rd.lastObservedY = rd.scroll.Y
				rd.pendingRestoreRatio = -1
			}
		} else if cp.ParagraphIndex >= 0 {
			rd.jumpToParagraph(cp.ParagraphIndex, false, paged)
		}
		rd.lastSavedPara = max(0, cp.ParagraphIndex)
		rd.lastSavedRatio = rate
		rd.dirtyProgress = false
	} else {
		st.suppressOutgoingCheckpoint = true
		a.fqOpenChapter(fq.BuiltinSourceID, rd.bookID, targetItem, cp.ChapterOrder)
	}

	if auto {
		a.toast = fqAutoJumpToast(ord, title)
	}
}

// fqProgressUploadCurrent sends an incremental deduplicated cloud progress
// upload for the currently open built-in Fanqie chapter.
func (a *app) fqProgressUploadCurrent(f *fqApp, rd *fqReaderState) {
	if f == nil || rd == nil || !a.fqRecordHistoryEnabled() {
		return
	}
	if fq.IsExternalSource(rd.sourceID) {
		// A reader plugin's book goes up to the plugin (weread.qq.com's
		// progress), but not before layout restored the saved position,
		// which it would clobber.
		if rd.chapter != nil && !rd.chapter.Locked && rd.pendingPara < 0 && rd.pendingRestoreRatio < 0 {
			a.pluginUploadReadProgress(rd.sourceID, rd.bookID, rd.itemID, rd.currentParagraphIndex())
			f.progressSync.idleDirty = false
		}
		return
	}
	if !a.fqCanSyncCloudProgress(f, rd.sourceID) {
		return
	}
	if rd.chapter == nil || rd.bookID == "" || rd.itemID == "" {
		return
	}
	st := &f.progressSync
	// Never overwrite a newer unresolved cloud position with a stale local one,
	// and never re-upload an unchanged reopened chapter or race an in-flight sync.
	if st.banner.visible && st.banner.bookID == rd.bookID {
		return
	}
	if st.openReopenedUnchanged && st.openBaselineBookID == rd.bookID {
		return
	}
	if (st.fetching || f.shelfSync.syncing) && st.openBaselineValid && st.openBaselineBookID == rd.bookID {
		return
	}

	paraIdx := rd.currentParagraphIndex()
	ratio := rd.currentScrollRatio()
	if rd.pendingPara >= 0 {
		paraIdx = max(0, rd.pendingPara)
	}
	if rd.pendingRestoreRatio >= 0 {
		ratio = fqClampRatio(rd.pendingRestoreRatio)
	}
	cur := fqUploadedProgress{
		itemID:  rd.itemID,
		order:   rd.order,
		paraIdx: paraIdx,
		ratio:   ratio,
	}
	if prev, ok := st.lastUploaded[rd.bookID]; ok && !fqProgressChangedEnough(prev, cur) {
		st.idleDirty = false
		return
	}

	req := fq.CloudProgressUpload{
		SourceID:       rd.sourceID,
		BookID:         rd.bookID,
		BookTitle:      rd.chapter.BookName,
		ItemID:         rd.itemID,
		ChapterTitle:   rd.chapter.Title,
		ChapterOrder:   rd.order,
		ProgressRate:   ratio,
		ParagraphIndex: paraIdx,
		ReadAt:         fqProgressNow(f),
	}
	if saved, ok := f.shelfLookup(rd.sourceID, rd.bookID); ok {
		req.BookTitle = fqFirstNonEmpty(saved.Title, req.BookTitle)
		req.CoverURL = saved.CoverURL
		req.ChapterTotal = saved.ChapterTotal
	}

	prevSnap, hadPrev := st.lastUploaded[rd.bookID]
	st.recordUploaded(rd.bookID, cur)
	st.idleDirty = false

	svc := f.svc
	bookID := rd.bookID
	svc.UploadCloudProgressAsync(req, fqCloudProgressUploadTimeout, func(err error) {
		if err == nil {
			return
		}
		a.post(func() {
			if a.fq != f {
				return
			}
			if errors.Is(err, fq.ErrSessionExpired) {
				f.authStatus = svc.AuthStatus()
			}
			// Roll back lastUploaded if unchanged so the next checkpoint retries
			// (including after a code-100 cooldown window expires).
			if st.lastUploaded != nil && st.lastUploaded[bookID] == cur {
				if hadPrev {
					st.lastUploaded[bookID] = prevSnap
				} else {
					delete(st.lastUploaded, bookID)
				}
			}
		})
	})
}

func (a *app) fqReaderCloudProgressBanner(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, leftInset, rightInset float32) {
	if f == nil || rd == nil {
		return
	}
	st := &f.progressSync
	if !st.banner.visible || st.banner.bookID != rd.bookID || fqNormSource(rd.sourceID) != fq.BuiltinSourceID {
		return
	}
	prompt := fqCloudProgressPromptText(st.banner.resolvedOrder, st.banner.resolvedTitle)
	ui.Row(c.Key("fq-rd-cloud-banner")).Padding(7, rightInset, 7, leftInset).Gap(10).AlignItems(ui.Center).
		Background(rp.accent.Alpha(0.09)).Children(func() {
		ui.Icon(c, iconRefresh).Size(13.5, 13.5).TextColor(rp.accent).Shrink(0)
		ui.Text(c, tl(prompt)).FontSize(12.5).FontWeight(500).TextColor(rp.strong).
			MaxLines(2).Grow(1).Shrink(1).MinWidth(0)
		if fqReaderSmallBtn(c.Key("fq-rd-cloud-jump"), rp, "跳转", true).Clicked() {
			a.fqProgressJumpToCloud(false)
		}
		if fqReaderSmallBtn(c.Key("fq-rd-cloud-ignore"), rp, "忽略", false).Clicked() {
			a.fqProgressDismissBanner()
		}
	})
	ui.Box(c).Height(1).Background(rp.hairline)
}

func (a *app) fqReaderCloudAutoSyncRow(c *ui.Context, f *fqApp, rp fqReaderPalette) {
	if f == nil || f.svc == nil {
		return
	}
	ui.Box(c).Height(1).Background(rp.hairline)
	ui.Row(c).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("自动对齐云端进度")).FontSize(12.5).TextColor(rp.text)
		ui.Spacer(c)
		if a.fqCanSyncCloudProgress(f, f.reader.sourceID) {
			busy := f.progressSync.fetching && f.progressSync.fetchBook == f.reader.bookID
			if fqReaderSmallBtn(c.Key("fq-rd-sync-now"), rp, onOff(busy, "同步中…", "同步进度"), false).Clicked() && !busy {
				a.fqRefreshBookProgress(f, f.reader.bookID, true)
			}
			ui.Box(c).Width(6)
		}
		autoOn := f.svc.AutoSyncCloudProgress()
		btn := ui.ButtonBase(c.Key("fq-rd-cloud-auto-toggle")).Row().Height(28).PaddingX(11).Gap(6).Radius(8).
			AlignItems(ui.Center).FocusRing(false).AccessSelected(autoOn).
			Label(tl("开关自动对齐云端进度")).Tooltip(tl("打开书籍时自动跳转到云端最新阅读进度"))
		if autoOn {
			btn.Background(rp.accent.Alpha(0.14)).Border(1, rp.accent.Alpha(0.45))
		} else {
			btn.Background(onOff(btn.Hovered(), rp.hover, rp.chrome)).Border(1, rp.hairline)
		}
		btn.Children(func() {
			ui.Text(c, tl(onOff(autoOn, "已开启", "已关闭"))).FontSize(11.5).FontWeight(onOff(autoOn, 600, 500)).
				TextColor(onOff(autoOn, rp.accent, rp.muted)).SingleLine()
		})
		if btn.Clicked() {
			_ = f.svc.SetAutoSyncCloudProgress(!autoOn)
		}
	})
}
