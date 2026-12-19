// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
	"douyin/internal/hg"
	"douyin/internal/hub"
)

const (
	fqMaxContentW = 1480
	fqCardMinW    = 156
	fqCardGap     = 18
	fqWideMinW    = 460
)

var (
	fqIconBook     = strokeIcon(`<path d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H20v20H6.5a2.5 2.5 0 0 1 0-5H20"/>`)
	fqIconBookOpen = strokeIcon(`<path d="M2 4h7a4 4 0 0 1 4 4v13a3 3 0 0 0-3-3H2z"/><path d="M22 4h-7a4 4 0 0 0-4 4v13a3 3 0 0 1 3-3h8z"/>`)
	fqIconLock     = strokeIcon(`<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`)
	fqIconSort     = strokeIcon(`<path d="m3 8 4-4 4 4"/><path d="M7 4v16"/><path d="m21 16-4 4-4-4"/><path d="M17 20V4"/>`)
	fqIconPlus     = strokeIcon(`<path d="M12 5v14"/><path d="M5 12h14"/>`)
	fqIconExport   = strokeIcon(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m17 8-5-5-5 5"/><path d="M12 3v12"/>`)
	fqIconImport   = strokeIcon(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m7 10 5 5 5-5"/><path d="M12 15V3"/>`)
)

// rawText renders external untrusted/user prose (novel paragraphs, book titles,
// author names, abstracts, chapter titles, volume names, user bookmarks)
// directly without tl(). Running raw Chinese prose through tl() corrupts text
// that matches enText keys and churns the trSeen template cache in English UI.
// Allowlisted in i18n_audit_test.go (TestShownTextGoesThroughTl).
func rawText(c *ui.Context, s string) ui.Element {
	return ui.Text(c, s)
}

// rawStr marks a dynamic external string (e.g. a book title passed to .Label or
// .Tooltip) as intentionally bypassing tl() for the same reason as rawText.
// Allowlisted in i18n_audit_test.go (TestShownTextGoesThroughTl).
func rawStr(s string) string {
	return s
}

// fqPageInset is a page's side margin in listW, the width its pages lay out
// in (fqListW).
func fqPageInset(listW float32) float32 {
	if listW > fqMaxContentW+40 {
		return (listW - fqMaxContentW) / 2
	}
	return 16
}

func fqPosterCols(listW, inset float32) int {
	inner := max(340, listW-inset*2-barGutter)
	return max(2, min(7, int((inner+fqCardGap)/(fqCardMinW+fqCardGap))))
}

func fqWideCols(listW, inset float32) int {
	if listW-inset*2-barGutter >= 2*fqWideMinW+fqCardGap {
		return 2
	}
	return 1
}

// fqBeside reports whether MyFanqie shows in the side pane (#341).
func (a *app) fqBeside() bool {
	return a.split.on && a.split.side == modeFanqie
}

// fqRoom is the room MyFanqie lays out in: the side pane's while it is
// beside, else the main pane's.
func (a *app) fqRoom(c *ui.Context) (float32, float32) {
	if a.fqBeside() {
		return a.sideRoom(c)
	}
	return a.roomSize(c)
}

// fqListW is the width MyFanqie's pages lay out in: its room's, less the
// dock's beside them in the main pane. The side pane has no dock.
func (a *app) fqListW(c *ui.Context) float32 {
	w, _ := a.fqRoom(c)
	if a.fqBeside() {
		return w
	}
	return w - a.pageLeft()
}

// fqQuery is MyFanqie's search text: the side pane's own while it is beside,
// as a.query stays the main pane's mode's.
func (a *app) fqQuery() *string {
	if a.fqBeside() {
		return &a.split.picker.query
	}
	return &a.query
}

// fqRoots are MyFanqie's four home pages, in the dock's order.
var fqRoots = []struct {
	key   string
	icon  *ui.SVG
	label string
	root  fqRootKind
}{
	{key: "shelf", icon: fqIconBook, label: "书架", root: fqRootShelf},
	{key: "mall", icon: iconCompass, label: "书城", root: fqRootMall},
	{key: "rank", icon: iconTrend, label: "榜单", root: fqRootRank},
	{key: "recent", icon: iconHistory, label: "历史", root: fqRootRecent},
}

// fqView renders MyFanqie (番茄小说) with a floating glass left dock, unified top
// bar, bookshelf, bookmall, ranks, reading history, search, book detail with
// collapsible virtualized volume TOC, and full-canvas reader dispatch. In the
// side pane (#341) a row of chips and its own search box take the place of
// the dock and the window's top bar.
func (a *app) fqView(c *ui.Context) {
	f := a.ensureFQ()
	if f.svc == nil && f.err == "" {
		// Reentrant frame pumped while ensureFQ is still initializing svc.
		ui.Box(c.Key("fq-root")).Fill().Background(pal.bg)
		return
	}
	a.fqEnsureActiveLoaded()

	beside := a.fqBeside()
	_, winH := a.fqRoom(c)
	ui.Box(c.Key("fq-root")).Fill().Background(pal.bg).Children(func() {
		if top := f.top(); top != nil && top.kind == fqPageReader {
			a.fqReaderView(c)
			return
		}
		if !beside {
			a.fqDock(c, f, winH)
			a.topRight(c)
		}
		ui.Column(c.Key("fq-shell")).Fill().Children(func() {
			if beside {
				a.fqSideNav(c, f)
			} else {
				a.fqTopBar(c, f)
			}
			ui.Column(c.Key("fq-main-body")).Grow(1).MinHeight(0).PaddingStart(onOff(beside, 0, a.pageLeft())).Children(func() {
				if f.err != "" && f.svc == nil {
					ui.Column(c.Key("fq-init-err")).Fill().Center().Padding(24).Children(func() {
						a.fqErrorBanner(c, "init", f.err, func() {
							a.fq = nil
							a.ensureFQ()
						})
					})
					return
				}
				if top := f.top(); top != nil {
					switch top.kind {
					case fqPageSearch:
						a.fqSearchView(c, f, top.search)
					case fqPageDetail:
						a.fqDetailView(c, f, top.detail)
					}
					return
				}
				switch f.root {
				case fqRootMall:
					a.fqMallView(c, f)
				case fqRootRank:
					a.fqRankView(c, f)
				case fqRootRecent:
					a.fqRecentView(c, f)
				default:
					a.fqShelfView(c, f)
				}
			})
		})
		if top := f.top(); top != nil && top.kind == fqPageDetail && top.detail != nil && top.detail.reviewsOpen {
			a.fqDetailReviewsOverlay(c, f, top.detail)
		}
	})
}

func (a *app) fqDock(c *ui.Context, f *fqApp, winH float32) {
	dock, look := a.dockFrame(c, "fq-dock", winH, len(fqRoots), 0)
	dock.Children(func() {
		for _, it := range fqRoots {
			on := len(f.stack) == 0 && f.root == it.root
			if dockRow(c, "fq-dock:"+it.key, it.icon, it.label, on, pal.accent, look, "") {
				a.fqSelectRoot(it.root)
			}
		}
	})
}

func (a *app) fqTopBar(c *ui.Context, f *fqApp) {
	ui.Row(c.Key("fq-topbar")).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(4).
		AlignItems(ui.Center).DragWindow().Children(func() {
		a.topLeft(c, "fq-top-left", func() {
			if top := f.top(); top != nil {
				if iconButton(c.Key("fq-back"), iconBack, 18, pal.muted, "返回").Clicked() {
					a.fqPop()
				}
				if top.title != "" {
					switch top.kind {
					case fqPageDetail:
						if top.detail != nil && top.detail.currentSummary().Title != "" {
							rawText(c, top.detail.currentSummary().Title).FontSize(15).FontWeight(600).
								TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(240)
						} else {
							ui.Text(c, tl("书籍详情")).FontSize(15).FontWeight(600).
								TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(240)
						}
					default:
						ui.Text(c, tl(top.title)).FontSize(15).FontWeight(600).
							TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0).MaxWidth(240)
					}
				}
			} else {
				a.brandSwitcher(c)
			}
		})

		left, fieldW := a.searchField(c)
		a.fqSearchField(c, f, ui.Row(c.Key("fq-search-field")).Absolute().Top(10).Left(left).Width(fieldW), fieldW >= searchIconW)
	})
}

// fqSideNav heads MyFanqie in the side pane (#341), in place of the window's
// top bar and the dock: 返回 while a page is open, the search box, and the
// four home pages as chips.
func (a *app) fqSideNav(c *ui.Context, f *fqApp) {
	ui.Row(c.Key("fq-side-search")).Padding(8, 10, 4, 10).Gap(4).AlignItems(ui.Center).Children(func() {
		if f.top() != nil && iconButton(c.Key("fq-back"), iconBack, 18, pal.muted, "返回").Clicked() {
			a.fqPop()
		}
		a.fqSearchField(c, f, ui.Row(c.Key("fq-search-field")).Grow(1).MinWidth(0), false)
	})
	if f.top() != nil {
		return
	}
	ui.Row(c.Key("fq-side-tabs")).Padding(4, 10, 6, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		for _, it := range fqRoots {
			if fqFilterChip(c, "fq-side-tab:"+it.key, it.label, f.root == it.root, false).Clicked() {
				a.fqSelectRoot(it.root)
			}
		}
	})
}

// fqSearchField styles field as MyFanqie's search box and fills it, with 搜索
// beside its icon where label.
func (a *app) fqSearchField(c *ui.Context, f *fqApp, field ui.Element, label bool) {
	q := a.fqQuery()
	focused := c.Focused(f.searchBox)
	field.Height(36).Radius(10).Padding(0, 4, 0, 14).Gap(6).AlignItems(ui.Center).
		Background(onOff(focused, pal.searchFocus, pal.searchTint)).
		Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).
		Shadow(0, 6, 18, -8, pal.searchShadow)
	f.searchFieldEl = field
	field.Children(func() {
		in := ui.TextInputBase(c.Key("fq-search"), q).Bind(&f.searchBox).Grow(1).MinWidth(0).
			Placeholder(tl("搜索书名、作者、关键词…")).FontSize(13.5).Label(tl("搜索番茄小说"))
		if in.Submitted() && !in.Composing() {
			a.fqSearch(*q)
		}
		if *q != "" {
			if iconButton(c.Key("fq-search-clear"), iconClose, 12, pal.muted, "清空搜索").Clicked() {
				*q = ""
			}
		}
		ui.Box(c).Width(1).Height(16).Background(pal.hairline)
		goBtn := ui.ButtonBase(c.Key("fq-go")).Height(30).PaddingX(12).Gap(5).Radius(7).
			AlignItems(ui.Center).FocusRing(false).Label(tl("搜索按钮"))
		if goBtn.Hovered() {
			goBtn.Background(pal.hover)
		}
		goBtn.Children(func() {
			ui.Icon(c, iconSearch).Size(14, 14).TextColor(onOff(goBtn.Hovered(), pal.accent, pal.text))
			if label {
				ui.Text(c, tl("搜索")).FontSize(13).FontWeight(600).
					TextColor(onOff(goBtn.Hovered(), pal.accent, pal.text)).SingleLine()
			}
		})
		if goBtn.Clicked() {
			a.fqSearch(*q)
		}
	})
}

func (a *app) fqSearchList(c *ui.Context) {
	f := a.fq
	if f == nil || a.hub == nil {
		return
	}
	query := a.fqQuery()
	q := strings.TrimSpace(*query)
	history := a.searchHistory(hub.Fanqie)
	hasRecent := len(history.Searches(1)) > 0
	if q == "" && !hasRecent {
		return
	}
	left, width := a.searchField(c)
	top := float32(topBarHeight - 4)
	if f.searchFieldEl.Valid() {
		if b := f.searchFieldEl.Bounds(); b.W > 100 {
			left, width, top = b.X, b.W, b.Y+b.H+4
		}
	}
	ui.Column(c.Key("fq-sug-list")).Absolute().Top(top).Left(left).Width(width).Padding(8, 6).Radius(10).
		Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 10, 30, -6, pal.cardShadow).ZIndex(60).Children(func() {
		if q == "" {
			a.hubRecentRows(c, history, func(w string) {
				*query = w
				a.fqSearch(w)
			})
		}
		a.hubEverywhereRow(c, q)
	})
}

// --- 书架 (Shelf) ---

func (a *app) fqShelfView(c *ui.Context, f *fqApp) {
	winW := a.fqListW(c)
	inset := fqPageInset(winW)

	ui.Row(c.Key("fq-shelf-hdr")).Padding(10, inset+barGutter, 10, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("我的书架")).FontSize(20).FontWeight(700).TextColor(pal.strong).SingleLine()
		novelsLabel := "小说"
		if len(f.shelf) > 0 {
			novelsLabel = fmt.Sprintf("小说 (%d)", len(f.shelf))
		}
		comicsLabel := "漫剧"
		if len(f.videoFavs) > 0 {
			comicsLabel = fmt.Sprintf("漫剧 (%d)", len(f.videoFavs))
		}
		ui.Row(c.Key("fq-shelf-tabs")).Gap(6).AlignItems(ui.Center).Children(func() {
			if fqFilterChip(c, "fq-shelf-tab-novels", novelsLabel, f.shelfTab == fqShelfNovels, false).Clicked() {
				f.shelfTab = fqShelfNovels
			}
			if fqFilterChip(c, "fq-shelf-tab-comics", comicsLabel, f.shelfTab == fqShelfComics, false).Clicked() {
				f.shelfTab = fqShelfComics
				a.fqMaybeAutoSyncShelf(true)
				a.fqMaybeHydrateVideoFavorites(f)
			}
		})
		ui.Spacer(c)
		a.fqShelfSyncHeaderControls(c, f)
		if f.shelfTab == fqShelfComics {
			if fqActionPill(c, "fq-shelf-hg-comics", iconDrama, "去红果看漫剧", false).Clicked() {
				a.fqOpenHongguoComics()
			}
			return
		}
		if fqActionPill(c, "fq-shelf-import", fqIconImport, "导入", false).Tooltip(tl("导入书架备份")).Clicked() {
			a.fqImportShelfAction()
		}
		if fqActionPill(c, "fq-shelf-export", fqIconExport, "导出", false).Tooltip(tl("导出书架备份")).Clicked() {
			a.fqExportShelfAction()
		}
		if len(f.shelf) > 0 && fqActionPill(c, "fq-shelf-mall", iconCompass, "去书城", false).Clicked() {
			a.fqSelectRoot(fqRootMall)
		}
	})

	a.fqShelfSyncBanner(c, f, inset)

	if f.shelfTab == fqShelfComics {
		a.fqVideoShelfView(c, f, winW, inset)
		return
	}

	if len(f.shelf) == 0 {
		ui.Column(c.Key("fq-shelf-empty")).Grow(1).Center().Gap(12).Padding(32).Children(func() {
			ui.Box(c).Size(64, 64).Radius(20).Center().Background(pal.accent.Alpha(0.12)).Children(func() {
				ui.Icon(c, fqIconBookOpen).Size(28, 28).TextColor(pal.accent)
			})
			ui.Text(c, tl("书架还是空的")).FontSize(16.5).FontWeight(700).TextColor(pal.strong)
			ui.Text(c, tl("去书城发现好书，或使用顶部搜索框查找想看的小说")).FontSize(13).TextColor(pal.muted).TextAlign(ui.Center)
			cta := ui.ButtonBase(c.Key("fq-shelf-empty-cta")).Row().Height(36).PaddingX(18).Gap(7).Radius(18).
				AlignItems(ui.Center).FocusRing(false).Background(pal.accent).Label(tl("逛逛书城"))
			if cta.Hovered() {
				cta.Opacity(0.92)
			}
			cta.Children(func() {
				ui.Icon(c, iconCompass).Size(15, 15).TextColor(white)
				ui.Text(c, tl("逛逛书城")).FontSize(13.5).FontWeight(600).TextColor(white).SingleLine()
			})
			if cta.Clicked() {
				a.fqSelectRoot(fqRootMall)
			}
		})
		return
	}

	shelf := f.shelf
	cols := fqPosterCols(winW, inset)
	nRows := (len(shelf) + cols - 1) / cols
	f.shelfList.KeepOffset = true
	f.shelfList.Key = func(row int) any { return fmt.Sprintf("shelf:%d:%d", cols, row) }
	ui.List(c.Key("fq-shelf-grid"), &f.shelfList, nRows, func(row int) {
		start := row * cols
		ui.Row(c).Padding(4, inset+barGutter, 20, inset).Gap(fqCardGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(shelf) {
					it := shelf[idx]
					a.fqShelfCard(c.Key("sc:"+fqBookKey(it.SourceID, it.BookID)), f, it).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1)
}

func (a *app) fqShelfCard(c *ui.Context, f *fqApp, it fq.ShelfItem) ui.Element {
	wrap := ui.Column(c).AlignItems(ui.Stretch).Gap(6)
	wrap.Children(func() {
		open := ui.ButtonBase(c.Key("open")).Column().AlignItems(ui.Stretch).Justify(ui.Start).
			Gap(7).FocusRing(false).Label(rawStr(fqFirstNonEmpty(it.Title, it.BookID)))
		hovered := open.Hovered()
		open.Children(func() {
			cover := ui.Box(c).AspectRatio(2.0/3.0).Radius(10).Clip().Background(pal.well).
				Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder)).
				AnimatePose(ui.Pose{Y: onOff(hovered, float32(-2), 0)}, ui.Snappy)
			if hovered {
				cover.Shadow(0, 10, 24, -8, pal.cardShadow)
			}
			cover.Children(func() {
				a.fqCoverImage(c, f, it.CoverURL, it.Title, coverEdge)
				if fqNormSource(it.SourceID) != fq.BuiltinSourceID {
					ui.Box(c).Absolute().Top(6).Left(6).Padding(2, 6).Radius(5).Background(ui.RGBA(0, 0, 0, 0.68)).Children(func() {
						rawText(c, f.sourceLabel(it.SourceID)).FontSize(9.5).FontWeight(600).TextColor(white).SingleLine()
					})
				}
				badge := "未读"
				if it.LastOrder > 0 {
					badge = fmt.Sprintf("读到第 %d 章", it.LastOrder)
				} else if it.LastItemID != "" {
					badge = "阅读中"
				}
				ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(24, 8, 7, 8).Gap(4).AlignItems(ui.Center).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.80), 180).Children(func() {
					ui.Text(c, tl(badge)).FontSize(10.5).FontWeight(600).TextColor(white).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					if score := fq.NormalizeBookScore(it.Score); score != "" {
						ui.Text(c, fmt.Sprintf("★ %s", score)).FontSize(11).FontWeight(700).TextColor(ui.Hex("#ffd166")).SingleLine()
					}
				})
			})
			ui.Column(c).Gap(2).Children(func() {
				rawText(c, fqFirstNonEmpty(it.Title, it.BookID)).FontSize(13.5).FontWeight(600).LineHeight(1.32).
					TextColor(onOff(hovered, pal.accent, pal.text)).MaxLines(2)
				if it.Author != "" {
					rawText(c, it.Author).FontSize(11.5).TextColor(pal.muted).SingleLine()
				}
			})
		})
		if open.Clicked() {
			a.fqOpenBook(fq.BookSummary{
				BookID:       it.BookID,
				SourceID:     it.SourceID,
				Title:        it.Title,
				Author:       it.Author,
				CoverURL:     it.CoverURL,
				Category:     it.Category,
				Score:        it.Score,
				ChapterCount: it.ChapterTotal,
			})
		}

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ctaLabel := onOff(it.LastItemID != "" || it.LastOrder > 0, "继续阅读", "开始阅读")
			resume := ui.ButtonBase(c.Key("resume")).Row().Height(26).PaddingX(10).Radius(7).Grow(1).Center().
				FocusRing(false).Label(tl(ctaLabel))
			resume.Background(onOff(resume.Hovered(), pal.accent.Alpha(0.20), pal.accent.Alpha(0.11)))
			resume.Children(func() {
				ui.Text(c, tl(ctaLabel)).FontSize(11.5).FontWeight(600).TextColor(pal.accent).SingleLine()
			})
			if resume.Clicked() {
				a.fqResumeShelfItem(it)
			}

			rm := ui.ButtonBase(c.Key("rm")).Size(26, 26).Radius(7).Center().FocusRing(false).
				Label(tl("移出书架")).Tooltip(tl("移出书架"))
			if rm.Hovered() {
				rm.Background(pal.hover)
			}
			rm.Children(func() {
				ui.Icon(c, iconTrash).Size(12.5, 12.5).TextColor(onOff(rm.Hovered(), pal.accent, pal.faint))
			})
			if rm.Clicked() {
				a.fqRemoveFromShelf(it.SourceID, it.BookID)
			}
		})
	})
	return wrap
}

func (a *app) fqVideoShelfView(c *ui.Context, f *fqApp, winW, inset float32) {
	a.fqMaybeAutoSyncShelf(false)
	a.fqMaybeHydrateVideoFavorites(f)

	if len(f.videoFavs) == 0 {
		signedIn := f.authStatus.Authenticated && !f.authStatus.Expired
		ui.Column(c.Key("fq-video-shelf-empty")).Grow(1).Center().Gap(12).Padding(32).Children(func() {
			ui.Box(c).Size(64, 64).Radius(20).Center().Background(pal.accent.Alpha(0.12)).Children(func() {
				ui.Icon(c, iconDrama).Size(28, 28).TextColor(pal.accent)
			})
			switch {
			case !signedIn:
				ui.Text(c, tl("登录番茄小说账号后可同步云端漫剧收藏")).FontSize(15).FontWeight(600).TextColor(pal.strong).TextAlign(ui.Center)
				cta := ui.ButtonBase(c.Key("fq-video-shelf-login")).Row().Height(36).PaddingX(18).Gap(7).Radius(18).
					AlignItems(ui.Center).FocusRing(false).Background(pal.accent).Label(tl("登录账号"))
				if cta.Hovered() {
					cta.Opacity(0.92)
				}
				cta.Children(func() {
					ui.Text(c, tl("登录账号")).FontSize(13.5).FontWeight(600).TextColor(white).SingleLine()
				})
				if cta.Clicked() {
					a.fqOpenAuthDialog()
				}
			case f.shelfSync.syncing:
				ui.Text(c, tl("正在同步番茄漫剧收藏…")).FontSize(14).TextColor(pal.muted).TextAlign(ui.Center)
			default:
				ui.Text(c, tl("暂无番茄漫剧收藏")).FontSize(16).FontWeight(700).TextColor(pal.strong).TextAlign(ui.Center)
				cta := ui.ButtonBase(c.Key("fq-video-shelf-hg")).Row().Height(36).PaddingX(18).Gap(7).Radius(18).
					AlignItems(ui.Center).FocusRing(false).Background(pal.accent).Label(tl("去红果看漫剧"))
				if cta.Hovered() {
					cta.Opacity(0.92)
				}
				cta.Children(func() {
					ui.Icon(c, iconDrama).Size(15, 15).TextColor(white)
					ui.Text(c, tl("去红果看漫剧")).FontSize(13.5).FontWeight(600).TextColor(white).SingleLine()
				})
				if cta.Clicked() {
					a.fqOpenHongguoComics()
				}
			}
		})
		return
	}

	favs := f.videoFavs
	cols := fqPosterCols(winW, inset)
	nRows := (len(favs) + cols - 1) / cols
	f.videoShelfList.KeepOffset = true
	f.videoShelfList.Key = func(row int) any { return fmt.Sprintf("vshelf:%d:%d", cols, row) }
	ui.List(c.Key("fq-video-shelf-grid"), &f.videoShelfList, nRows, func(row int) {
		start := row * cols
		ui.Row(c).Padding(4, inset+barGutter, 20, inset).Gap(fqCardGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(favs) {
					vf := favs[idx]
					a.fqVideoShelfCard(c.Key("vsc:"+vf.SeriesID), f, vf).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1)
}

func (a *app) fqVideoShelfCard(c *ui.Context, f *fqApp, vf fq.CloudVideoFavorite) ui.Element {
	h := a.hg
	if h == nil && strings.TrimSpace(vf.CoverURL) != "" {
		h = a.ensureHG()
	}
	var progress hg.WatchEntry
	if h != nil {
		progress, _ = hgMergedProgress(h, vf.SeriesID)
	}
	title := fqFirstNonEmpty(vf.Title, vf.SeriesID)
	hasProgress := progress.EpisodeIndex > 0

	wrap := ui.Column(c).AlignItems(ui.Stretch).Gap(6)
	wrap.Children(func() {
		open := ui.ButtonBase(c.Key("open")).Column().AlignItems(ui.Stretch).Justify(ui.Start).
			Gap(7).FocusRing(false).Label(rawStr(title))
		hovered := open.Hovered()
		open.Children(func() {
			cover := ui.Box(c).AspectRatio(2.0/3.0).Radius(10).Clip().Background(pal.well).
				Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder)).
				AnimatePose(ui.Pose{Y: onOff(hovered, float32(-2), 0)}, ui.Snappy)
			if hovered {
				cover.Shadow(0, 10, 24, -8, pal.cardShadow)
			}
			cover.Children(func() {
				a.fqVideoCoverImage(c, f, h, vf.CoverURL, vf.Title, coverEdge)
				kindLabel := onOff(vf.IsComic(), "漫剧", "短剧")
				ui.Box(c).Absolute().Top(6).Left(6).Padding(2, 6).Radius(5).Background(ui.RGBA(0, 0, 0, 0.68)).Children(func() {
					ui.Text(c, tl(kindLabel)).FontSize(9.5).FontWeight(600).TextColor(white).SingleLine()
				})
				badge := "番茄收藏"
				switch {
				case hasProgress:
					badge = fmt.Sprintf("看到第 %d 集", progress.EpisodeIndex)
				case vf.EpisodeCount > 0:
					badge = fmt.Sprintf("共 %d 集", vf.EpisodeCount)
				}
				ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(24, 8, 7, 8).Gap(4).AlignItems(ui.Center).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.80), 180).Children(func() {
					ui.Text(c, tl(badge)).FontSize(10.5).FontWeight(600).TextColor(white).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				})
			})
			rawText(c, title).FontSize(13.5).FontWeight(600).LineHeight(1.32).
				TextColor(onOff(hovered, pal.accent, pal.text)).MaxLines(2)
		})
		if open.Clicked() {
			a.fqOpenVideoInHongguo(vf, false)
		}

		ctaLabel := onOff(hasProgress, "继续观看", "去红果观看")
		btn := ui.ButtonBase(c.Key("watch")).Row().Height(26).PaddingX(10).Radius(7).FillWidth().Center().
			FocusRing(false).Label(tl(ctaLabel))
		btn.Background(onOff(btn.Hovered(), pal.accent.Alpha(0.20), pal.accent.Alpha(0.11)))
		btn.Children(func() {
			ui.Text(c, tl(ctaLabel)).FontSize(11.5).FontWeight(600).TextColor(pal.accent).SingleLine()
		})
		if btn.Clicked() {
			a.fqOpenVideoInHongguo(vf, hasProgress)
		}
	})
	return wrap
}

func (a *app) fqVideoCoverImage(c *ui.Context, f *fqApp, h *hgApp, coverURL, title string, maxEdge int) {
	if strings.TrimSpace(coverURL) != "" {
		if h == nil {
			h = a.ensureHG()
		}
		if h != nil && h.img != nil {
			if bmp := h.img.getSized(coverURL, maxEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				return
			}
			fqCoverPlaceholder(c, title)
			return
		}
	}
	a.fqCoverImage(c, f, coverURL, title, maxEdge)
}

// --- 书城 (Bookmall) ---

func (a *app) fqMallView(c *ui.Context, f *fqApp) {
	winW := a.fqListW(c)
	inset := fqPageInset(winW)

	tabs := []struct {
		tab   fqMallTab
		label string
	}{
		{fqMallRecommend, "推荐"},
		{fqMallTop, "热门"},
		{fqMallPub, "出版"},
		{fqMallCategory, "分类"},
	}

	ui.Row(c.Key("fq-mall-tabs")).Padding(10, inset+barGutter, 8, inset).Gap(8).AlignItems(ui.Center).Children(func() {
		for _, t := range tabs {
			if fqFilterChip(c, fmt.Sprintf("fq-mt:%d", t.tab), t.label, f.mallTab == t.tab, false).Clicked() {
				a.fqSelectMallTab(t.tab)
			}
		}
		ui.Spacer(c)
		if refreshIconButton(c.Key("fq-mall-refresh"), 14, pal.muted, "刷新").Clicked() {
			a.fqReloadMallTab()
		}
	})

	switch f.mallTab {
	case fqMallTop:
		a.fqBookGrid(c, f, "mall-top", f.mallTop, "暂无热门小说",
			func() { a.fqLoadMallTop(false) },
			func() { a.fqLoadMallTop(len(f.mallTop.items) == 0) })
	case fqMallPub:
		a.fqBookGrid(c, f, "mall-pub", f.mallPub, "暂无出版图书",
			func() { a.fqLoadMallPub(false) },
			func() { a.fqLoadMallPub(len(f.mallPub.items) == 0) })
	case fqMallCategory:
		a.fqMallCategoryView(c, f, inset)
	default:
		a.fqBookGrid(c, f, "mall-rec", f.mallRec, "暂无推荐小说",
			func() { a.fqLoadMallRecommend(false) },
			func() { a.fqLoadMallRecommend(len(f.mallRec.items) == 0) })
	}
}

func (a *app) fqMallCategoryView(c *ui.Context, f *fqApp, inset float32) {
	cat := f.mallCat
	if cat.err != "" && cat.page == nil && len(cat.tabs) == 0 && len(cat.categories) == 0 {
		ui.Column(c.Key("fq-cat-err")).Padding(20, inset+barGutter, 16, inset).AlignItems(ui.Center).Children(func() {
			a.fqErrorBanner(c, "mall-cat", cat.err, func() { a.fqLoadMallCategory(true) })
		})
		return
	}
	var filters []fq.FilterGroup
	if cat.page != nil {
		filters = cat.page.Filters
	}
	if len(cat.tabs) > 0 || len(cat.categories) > 0 || len(filters) > 0 {
		ui.Column(c.Key("fq-cat-filters")).Padding(2, inset+barGutter, 6, inset).Gap(5).Children(func() {
			if len(cat.tabs) > 0 {
				ui.ScrollHorizontal(c.Key("fq-cat-tabs")).FillWidth().Height(32).Gap(6).AlignItems(ui.Center).Children(func() {
					for _, opt := range cat.tabs {
						if fqFilterChip(c, "fq-ct:"+opt.Value, opt.Name, cat.activeTab == opt.Value, true).Clicked() {
							a.fqSelectMallCategoryTab(opt.Value)
						}
					}
				})
			}
			if len(cat.categories) > 0 {
				ui.ScrollHorizontal(c.Key("fq-cat-main:" + cat.activeTab)).FillWidth().Height(32).Gap(6).AlignItems(ui.Center).Children(func() {
					for _, opt := range cat.categories {
						if fqFilterChip(c, "fq-cm:"+opt.Value, opt.Name, cat.catID == opt.Value, true).Clicked() {
							a.fqSelectMallCategory(opt.Value)
						}
					}
				})
			}
			for gi, grp := range filters {
				if len(grp.Options) == 0 {
					continue
				}
				sel := cat.filters[grp.Key]
				ui.ScrollHorizontal(c.Key(fmt.Sprintf("fq-cf:%d:%s", gi, grp.Key))).FillWidth().Height(30).Gap(6).AlignItems(ui.Center).Children(func() {
					for oi, opt := range grp.Options {
						on := sel == opt.Value || (sel == "" && oi == 0)
						if fqFilterChip(c, "fq-cfo:"+grp.Key+":"+opt.Value, opt.Name, on, true).Clicked() {
							a.fqSelectMallCategoryFilter(grp.Key, opt.Value, oi == 0)
						}
					}
				})
			}
		})
	}
	a.fqBookGrid(c, f, "mall-cat:"+cat.activeTab+":"+cat.catID, cat.list, "该分类暂无小说",
		func() { a.fqLoadMallCategory(false) },
		func() { a.fqLoadMallCategory(len(cat.list.items) == 0) })
}

// --- 榜单 (Ranks) ---

func (a *app) fqRankView(c *ui.Context, f *fqApp) {
	winW := a.fqListW(c)
	inset := fqPageInset(winW)
	rk := f.rank

	ui.Row(c.Key("fq-rank-bar")).Padding(10, inset+barGutter, 8, inset).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c.Key("fq-rank-chips")).Grow(1).MinWidth(0).Height(34).Gap(6).AlignItems(ui.Center).Children(func() {
			for i, bd := range rk.boards {
				name := fqFirstNonEmpty(bd.Name, fmt.Sprintf("榜单 %d", i+1))
				on := rk.activeBoard == i && rk.activeCatID == ""
				if fqFilterChip(c, fmt.Sprintf("fq-rb:%d", i), name, on, true).Clicked() {
					a.fqSelectRankBoard(i)
				}
			}
			for _, cat := range rk.categories {
				on := rk.activeBoard == -1 && rk.activeCatID == cat.ID
				if fqFilterChip(c, "fq-rc:"+cat.ID, cat.Name, on, true).Clicked() {
					a.fqSelectRankCategory(cat.ID)
				}
			}
		})
		if refreshIconButton(c.Key("fq-rank-refresh"), 14, pal.muted, "刷新").Clicked() {
			a.fqLoadRanks(true)
		}
	})

	if rk.loading && len(rk.boards) == 0 && len(rk.categories) == 0 {
		ui.Column(c.Key("fq-rank-loading")).Grow(1).Center().Children(func() {
			ui.Text(c, tl("载入榜单中…")).FontSize(13).TextColor(pal.faint)
		})
		return
	}
	if rk.err != "" && len(rk.boards) == 0 && len(rk.categories) == 0 {
		ui.Column(c.Key("fq-rank-err")).Grow(1).Center().Padding(24).Children(func() {
			a.fqErrorBanner(c, "rank", rk.err, func() { a.fqLoadRanks(true) })
		})
		return
	}

	// OpenHongguo category board mode
	if rk.activeBoard == -1 && rk.activeCatID != "" {
		catID := rk.activeCatID
		l := rk.ohgLists[catID]
		if l == nil {
			l = newFQBookList()
			rk.ohgLists[catID] = l
		}
		a.fqRankedBookList(c, f, "cat:"+catID, l.items, &l.list, l.loading, l.loaded, l.hasMore, l.err,
			func() { a.fqLoadRankCategoryRows(catID, false) },
			func() { a.fqLoadRankCategoryRows(catID, len(l.items) == 0) })
		return
	}

	var items []fq.BookSummary
	boardKey := "empty"
	if rk.activeBoard >= 0 && rk.activeBoard < len(rk.boards) {
		items = rk.boards[rk.activeBoard].Items
		boardKey = fmt.Sprintf("b:%d:%s", rk.activeBoard, rk.boards[rk.activeBoard].ID)
	}
	a.fqRankedBookList(c, f, boardKey, items, &rk.list, rk.loading, rk.loaded, false, "", nil, func() { a.fqLoadRanks(true) })
}

func (a *app) fqRankedBookList(
	c *ui.Context,
	f *fqApp,
	key string,
	items []fq.BookSummary,
	listState *ui.ListState,
	loading, loaded, hasMore bool,
	errMsg string,
	onMore, onRetry func(),
) {
	winW := a.fqListW(c)
	inset := fqPageInset(winW)
	cols := fqWideCols(winW, inset)
	nRows := 0
	if len(items) > 0 {
		nRows = (len(items) + cols - 1) / cols
	}
	total := nRows + 1
	listState.KeepOffset = true
	listState.Key = func(row int) any {
		if row == nRows {
			return "foot:" + key
		}
		return fmt.Sprintf("rk:%s:%d:%d", key, cols, row)
	}
	loadOnListEnd(listState, len(items) > 0 && hasMore && !loading && errMsg == "", onMore)
	ui.List(c.Key("fq-rank-list:"+key), listState, total, func(row int) {
		if row == nRows {
			a.fqListFooter(c, "rk:"+key, loading, loaded, len(items), hasMore, errMsg, "暂无榜单数据", onMore, onRetry)
			return
		}
		start := row * cols
		ui.Row(c).Padding(4, inset+barGutter, 12, inset).Gap(14).AlignItems(ui.Stretch).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(items) {
					a.fqWideBookCard(c.Key(fmt.Sprintf("rkc:%d:%s", idx, items[idx].BookID)), f, items[idx], idx+1, false).
						Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1)
}

// --- 历史 (Recent local reading history) ---

func (a *app) fqRecentView(c *ui.Context, f *fqApp) {
	winW := a.fqListW(c)
	inset := fqPageInset(winW)

	ui.Row(c.Key("fq-recent-hdr")).Padding(10, inset+barGutter, 10, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("阅读历史")).FontSize(20).FontWeight(700).TextColor(pal.strong).SingleLine()
		if len(f.recent) > 0 {
			ui.Row(c).Height(22).PaddingX(8).Radius(11).AlignItems(ui.Center).Background(pal.hover).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("%d 本", len(f.recent)))).FontSize(11.5).FontWeight(600).TextColor(pal.muted).SingleLine()
			})
		}
		ui.Spacer(c)
		if !a.fqRecordHistoryEnabled() {
			ui.Text(c, tl("已暂停记录阅读历史")).FontSize(12).TextColor(pal.faint).SingleLine()
		}
	})

	if len(f.recent) == 0 {
		ui.Column(c.Key("fq-recent-empty")).Grow(1).Center().Gap(12).Padding(32).Children(func() {
			ui.Box(c).Size(60, 60).Radius(18).Center().Background(pal.hover).Children(func() {
				ui.Icon(c, iconHistory).Size(26, 26).TextColor(pal.muted)
			})
			ui.Text(c, tl("还没有阅读记录")).FontSize(15.5).FontWeight(600).TextColor(pal.strong)
			ui.Text(c, tl("读过的小说与章节进度会保存在本地")).FontSize(12.5).TextColor(pal.muted)
			if ui.Button(c.Key("fq-recent-mall"), tl("逛逛书城")).Clicked() {
				a.fqSelectRoot(fqRootMall)
			}
		})
		return
	}

	now := time.Now()
	recent := f.recent
	f.recentList.KeepOffset = true
	f.recentList.Key = func(i int) any {
		it := recent[i]
		return "rec:" + fqBookKey(it.SourceID, it.BookID)
	}
	ui.List(c.Key("fq-recent-list"), &f.recentList, len(recent), func(i int) {
		it := recent[i]
		ui.Box(c).Padding(4, inset+barGutter, 8, inset).Children(func() {
			row := ui.ButtonBase(c.Key("rec-row")).Row().Padding(10, 14).Gap(14).Radius(12).AlignItems(ui.Center).
				FocusRing(false).Label(rawStr(fqFirstNonEmpty(it.Title, it.BookID)))
			row.Background(onOff(row.Hovered(), pal.hover, pal.raised)).
				Border(1, onOff(row.Hovered(), pal.cardHoverBd, pal.cardBorder))
			row.Children(func() {
				cov := ui.Box(c).Width(54).Height(72).Radius(7).Clip().Background(pal.well).Shrink(0)
				cov.Children(func() {
					a.fqCoverImage(c, f, it.CoverURL, it.Title, thumbEdge)
				})
				ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						rawText(c, fqFirstNonEmpty(it.Title, it.BookID)).FontSize(14.5).FontWeight(600).
							TextColor(onOff(row.Hovered(), pal.accent, pal.strong)).SingleLine().Shrink(1).MinWidth(0)
						if score := fq.NormalizeBookScore(it.Score); score != "" {
							ui.Row(c).Height(20).PaddingX(6).Radius(5).AlignItems(ui.Center).Background(ui.Hex("#e6a23c").Alpha(0.14)).Children(func() {
								ui.Text(c, tl(fmt.Sprintf("★ %s 分", score))).FontSize(11).FontWeight(700).TextColor(ui.Hex("#e6a23c")).SingleLine()
							})
						}
						if fqNormSource(it.SourceID) != fq.BuiltinSourceID {
							ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(pal.press).Children(func() {
								rawText(c, f.sourceLabel(it.SourceID)).FontSize(10).TextColor(pal.muted).SingleLine()
							})
						}
					})
					if it.Author != "" {
						rawText(c, it.Author).FontSize(12).TextColor(pal.muted).SingleLine()
					}
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						if it.LastOrder > 0 {
							ui.Text(c, tl(fmt.Sprintf("读到第 %d 章", it.LastOrder))).FontSize(12).FontWeight(500).TextColor(pal.accent).SingleLine()
						}
						if it.LastTitle != "" {
							rawText(c, it.LastTitle).FontSize(12).TextColor(pal.muted).SingleLine().Shrink(1).MinWidth(0)
						}
					})
				})
				ui.Column(c).Gap(6).AlignItems(ui.End).Shrink(0).Children(func() {
					if !it.LastReadAt.IsZero() {
						if when := ago(it.LastReadAt, now); when != "" {
							ui.Text(c, tl(when)).FontSize(11.5).TextColor(pal.faint).SingleLine()
						}
					}
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						if it.InShelf {
							ui.Text(c, tl("已在书架")).FontSize(11.5).TextColor(pal.muted).SingleLine()
						} else if ui.Button(c.Key("rec-add"), tl("加入书架")).Clicked() {
							a.fqToggleShelf(fq.BookSummary{
								BookID:       it.BookID,
								SourceID:     it.SourceID,
								Title:        it.Title,
								Author:       it.Author,
								CoverURL:     it.CoverURL,
								Category:     it.Category,
								Score:        it.Score,
								ChapterCount: it.ChapterTotal,
							}, it.ChapterTotal)
						}
						detBtn := ui.ButtonBase(c.Key("rec-det")).Height(26).PaddingX(10).Radius(7).Center().
							FocusRing(false).Border(1, pal.hairline).Label(tl("详情"))
						if detBtn.Hovered() {
							detBtn.Background(pal.press)
						}
						detBtn.Children(func() {
							ui.Text(c, tl("详情")).FontSize(11.5).TextColor(pal.text).SingleLine()
						})
						if detBtn.Clicked() {
							a.fqOpenBook(fq.BookSummary{
								BookID:       it.BookID,
								SourceID:     it.SourceID,
								Title:        it.Title,
								Author:       it.Author,
								CoverURL:     it.CoverURL,
								Category:     it.Category,
								Score:        it.Score,
								ChapterCount: it.ChapterTotal,
							})
						}
					})
				})
			})
			if row.Clicked() {
				a.fqResumeShelfItem(it)
			}
		})
	}).Grow(1)
}

// --- 搜索 (Search) ---

func (a *app) fqSearchView(c *ui.Context, f *fqApp, st *fqSearchState) {
	if st == nil {
		return
	}
	winW := a.fqListW(c)
	inset := fqPageInset(winW)
	customs := f.enabledCustomSources()

	ui.Row(c.Key("fq-search-bar-row")).Padding(10, inset+barGutter, 8, inset).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c.Key("fq-search-sources")).Grow(1).MinWidth(0).Height(32).Gap(6).AlignItems(ui.Center).Children(func() {
			if fqFilterChip(c, "fq-ss:all", "全部", st.sourceFilter == "", false).Clicked() {
				a.fqSetSearchSource(st, "")
			}
			if fqFilterChip(c, "fq-ss:fanqie", "番茄", st.sourceFilter == fq.BuiltinSourceID, false).Clicked() {
				a.fqSetSearchSource(st, fq.BuiltinSourceID)
			}
			for _, src := range customs {
				name := fqFirstNonEmpty(src.Name, src.ID)
				if fqFilterChip(c, "fq-ss:"+src.ID, name, st.sourceFilter == src.ID, true).Clicked() {
					a.fqSetSearchSource(st, src.ID)
				}
			}
		})
		if st.list.loaded {
			ui.Text(c, tl(fmt.Sprintf("%d 条结果", len(st.list.items)))).FontSize(12).TextColor(pal.faint).SingleLine()
		}
	})

	if len(st.perSourceErrs) > 0 {
		ui.Row(c.Key("fq-search-warn")).Padding(0, inset+barGutter, 6, inset).Children(func() {
			ui.Text(c, tl("部分书源查询失败：")).FontSize(11.5).TextColor(pal.muted).SingleLine()
			rawText(c, strings.Join(st.perSourceErrs, "；")).FontSize(11.5).TextColor(pal.faint).SingleLine().Shrink(1).MinWidth(0)
		})
	}

	l := st.list
	cols := fqWideCols(winW, inset)
	nRows := 0
	if len(l.items) > 0 {
		nRows = (len(l.items) + cols - 1) / cols
	}
	total := nRows + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nRows {
			return "search-foot"
		}
		return fmt.Sprintf("sr:%d:%d", cols, row)
	}
	showSourceBadge := len(customs) > 0
	onMore := func() { a.fqLoadSearch(st, false) }
	loadOnListEnd(&l.list, len(l.items) > 0 && l.hasMore && !l.loading && l.err == "", onMore)
	ui.List(c.Key("fq-search-list:"+st.sourceFilter), &l.list, total, func(row int) {
		if row == nRows {
			a.fqListFooter(c, "search", l.loading, l.loaded, len(l.items), l.hasMore, l.err, "没有找到相关小说",
				onMore,
				func() { a.fqLoadSearch(st, len(l.items) == 0) })
			return
		}
		start := row * cols
		ui.Row(c).Padding(4, inset+barGutter, 12, inset).Gap(14).AlignItems(ui.Stretch).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(l.items) {
					b := l.items[idx]
					a.fqWideBookCard(c.Key(fmt.Sprintf("src:%d:%s", idx, fqBookKey(b.SourceID, b.BookID))), f, b, 0, showSourceBadge).
						Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1)
}

// --- 书籍详情与可折叠虚拟化分卷目录 (Book Detail + TOC) ---

func (a *app) fqDetailView(c *ui.Context, f *fqApp, d *fqDetailState) {
	if d == nil {
		return
	}
	winW := a.fqListW(c)
	inset := fqPageInset(winW)
	sum := d.currentSummary()
	shelfItem, hasShelf := f.shelfLookup(d.sourceID, d.bookID)
	inShelf := hasShelf && shelfItem.InShelf

	const headRows = 2
	tocRows := d.tocRows
	tocEnd := headRows + len(tocRows)
	total := tocEnd + 1
	d.tocList.KeepOffset = true
	d.tocList.Key = func(row int) any {
		switch {
		case row == 0:
			return "hero"
		case row == 1:
			return "toc-bar"
		case row == tocEnd:
			return "toc-foot"
		default:
			r := tocRows[row-headRows]
			if r.isVolume {
				return fmt.Sprintf("vol:%d", r.volIdx)
			}
			return "ch:" + r.chapter.ItemID
		}
	}

	ui.List(c.Key("fq-detail:"+fqBookKey(d.sourceID, d.bookID)), &d.tocList, total, func(row int) {
		switch {
		case row == 0:
			a.fqDetailHero(c, f, d, sum, shelfItem, inShelf, inset, winW < 560)
		case row == 1:
			a.fqDetailTOCBar(c, d, inset)
		case row == tocEnd:
			ui.Column(c.Key("fq-toc-foot")).Padding(16, inset+barGutter, 36, inset).AlignItems(ui.Center).Gap(8).Children(func() {
				switch {
				case d.dirLoading:
					ui.Text(c, tl("正在加载目录…")).FontSize(12.5).TextColor(pal.faint)
				case d.dirErr != "":
					a.fqErrorBanner(c, "dir", d.dirErr, func() { a.fqLoadDetail(d, true) })
				case len(tocRows) == 0 && !d.loading:
					ui.Text(c, tl("暂无目录信息")).FontSize(13).TextColor(pal.faint)
				case len(d.chapters) > 0:
					ui.Text(c, tl(fmt.Sprintf("共 %d 章", len(d.chapters)))).FontSize(12).TextColor(pal.faint)
				}
			})
		default:
			r := tocRows[row-headRows]
			a.fqTOCRowView(c, d, r, shelfItem, inset)
		}
	}).Grow(1)
}

// fqDetailHero is a book's cover and what it is; narrow, as in a side pane,
// with a smaller cover that leaves its text room.
func (a *app) fqDetailHero(c *ui.Context, f *fqApp, d *fqDetailState, sum fq.BookSummary, shelfItem fq.ShelfItem, inShelf bool, inset float32, narrow bool) {
	status := ""
	if d.detail != nil {
		status = fqStatusLabel(d.detail.CreationStatus, d.detail.Status)
	} else {
		status = fqStatusLabel(sum.CreationStatus, "")
	}
	chTotal := d.chapterTotal()
	words := fqWordCountLabel(sum.WordCount)

	ui.Column(c.Key("fq-hero")).Padding(14, inset+barGutter, 16, inset).Gap(14).Children(func() {
		if d.err != "" && d.detail == nil {
			a.fqErrorBanner(c, "detail", d.err, func() { a.fqLoadDetail(d, false) })
		}
		ui.Row(c).Padding(onOff[float32](narrow, 14, 20)).Gap(onOff[float32](narrow, 14, 22)).Radius(16).AlignItems(ui.Start).
			Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
			cov := ui.Box(c).Width(onOff[float32](narrow, 90, 150)).Height(onOff[float32](narrow, 120, 200)).Radius(12).Clip().Background(pal.well).
				Border(1, pal.cardBorder).Shrink(0)
			cov.Children(func() {
				a.fqCoverImage(c, f, sum.CoverURL, sum.Title, coverEdge)
			})
			ui.Column(c).Gap(10).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				// Title + status pill
				ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
					rawText(c, fqFirstNonEmpty(sum.Title, d.bookID)).FontSize(22).FontWeight(700).
						TextColor(pal.strong).LineHeight(1.25).Shrink(1).MinWidth(0)
					if status != "" {
						isDone := status == "已完结"
						bg := onOff(isDone, tvOKColor.Alpha(0.14), pal.accent.Alpha(0.14))
						fg := onOff(isDone, tvOKColor, pal.accent)
						ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(bg).Children(func() {
							ui.Text(c, tl(status)).FontSize(11).FontWeight(600).TextColor(fg).SingleLine()
						})
					}
					if fqNormSource(d.sourceID) != fq.BuiltinSourceID {
						ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(pal.press).Children(func() {
							rawText(c, f.sourceLabel(d.sourceID)).FontSize(11).TextColor(pal.muted).SingleLine()
						})
					}
				})

				// Author · Category · Score
				ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
					if sum.Author != "" {
						rawText(c, sum.Author).FontSize(13.5).FontWeight(500).TextColor(pal.text).SingleLine()
					}
					if sum.Category != "" {
						ui.Row(c).Height(22).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(pal.hover).Children(func() {
							rawText(c, sum.Category).FontSize(11.5).TextColor(pal.muted).SingleLine()
						})
					}
					if score := fq.NormalizeBookScore(sum.Score); score != "" {
						ui.Row(c).Height(24).PaddingX(9).Radius(6).AlignItems(ui.Center).Background(ui.Hex("#e6a23c").Alpha(0.16)).Children(func() {
							ui.Text(c, tl(fmt.Sprintf("★ %s 分", score))).FontSize(12.5).FontWeight(700).TextColor(ui.Hex("#e6a23c")).SingleLine()
						})
						scoreCount := d.reviews.scoreCount
						if scoreCount <= 0 && d.detail != nil {
							scoreCount = d.detail.ScoreCount
						}
						if scoreCount > 0 {
							ui.Text(c, tl(fmt.Sprintf("%s 人评分", fqFormatCompactCount(scoreCount)))).FontSize(11.5).TextColor(pal.faint).SingleLine()
						}
					}
				})

				// Word count · Chapter count · Latest chapter
				ui.Row(c).Gap(14).AlignItems(ui.Center).Wrap().Children(func() {
					if words != "" {
						ui.Text(c, tl(words)).FontSize(12.5).TextColor(pal.muted).SingleLine()
					}
					if chTotal > 0 {
						ui.Text(c, tl(fmt.Sprintf("共 %d 章", chTotal))).FontSize(12.5).TextColor(pal.muted).SingleLine()
					}
					if d.detail != nil && d.detail.LastChapterTitle != "" {
						ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
							ui.Text(c, tl("最新：")).FontSize(12.5).TextColor(pal.faint).SingleLine()
							rawText(c, d.detail.LastChapterTitle).FontSize(12.5).TextColor(pal.muted).SingleLine().Shrink(1).MinWidth(0)
						})
					}
				})

				// Abstract
				if abs := strings.TrimSpace(sum.Abstract); abs != "" {
					txt := rawText(c, abs).FontSize(13).LineHeight(1.55).TextColor(pal.muted)
					if !d.abstractOpen {
						txt.MaxLines(3)
					}
					if utf8.RuneCountInString(abs) > 120 {
						toggleLbl := onOff(d.abstractOpen, "收起简介", "展开简介")
						ui.Row(c).Children(func() {
							tb := ui.ButtonBase(c.Key("fq-abs-toggle")).FocusRing(false).Label(tl(toggleLbl))
							tb.Children(func() {
								ui.Text(c, tl(toggleLbl)).FontSize(12).FontWeight(500).TextColor(pal.accent)
							})
							if tb.Clicked() {
								d.abstractOpen = !d.abstractOpen
							}
						})
					}
				} else if d.loading {
					ui.Text(c, tl("正在加载书籍信息…")).FontSize(12.5).TextColor(pal.faint)
				}

				// Action buttons
				ui.Row(c).Gap(10).Margin(4, 0, 0, 0).AlignItems(ui.Center).Wrap().Children(func() {
					readLabel := "开始阅读"
					if shelfItem.LastItemID != "" || shelfItem.LastOrder > 0 {
						if shelfItem.LastOrder > 0 {
							readLabel = fmt.Sprintf("继续阅读（第 %d 章）", shelfItem.LastOrder)
						} else {
							readLabel = "继续阅读"
						}
					}
					primary := ui.ButtonBase(c.Key("fq-detail-read")).Row().Height(36).PaddingX(18).Gap(7).Radius(10).
						AlignItems(ui.Center).FocusRing(false).Background(pal.accent).Label(tl(readLabel))
					if primary.Hovered() {
						primary.Opacity(0.92)
					}
					primary.Children(func() {
						ui.Icon(c, fqIconBookOpen).Size(15, 15).TextColor(white)
						ui.Text(c, tl(readLabel)).FontSize(13.5).FontWeight(600).TextColor(white).SingleLine()
					})
					if primary.Clicked() {
						a.fqStartOrResume(d)
					}

					shelfLabel := onOff(inShelf, "已在书架", "加入书架")
					shelfIcon := onOff(inShelf, iconCheck, fqIconPlus)
					if fqActionPill(c, "fq-detail-shelf", shelfIcon, shelfLabel, inShelf).Clicked() {
						a.fqToggleShelf(sum, chTotal)
					}

					if fqActionPill(c, "fq-detail-reviews", fqIconComment, "书评", d.reviewsOpen).Clicked() {
						a.fqOpenDetailReviews(d)
					}

					a.fqDetailBatchActions(c, f, d, sum)

					// Wave 3 Hongguo short-drama adaptation seam
					det := fq.BookDetail{BookSummary: sum}
					if d.detail != nil {
						det = *d.detail
					}
					a.fqDetailAdaptationActions(c, det)
				})
			})
		})
	})
}

func (a *app) fqDetailTOCBar(c *ui.Context, d *fqDetailState, inset float32) {
	ui.Row(c.Key("fq-toc-bar")).Padding(6, inset+barGutter, 10, inset).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Width(3.5).Height(16).Radius(2).Background(pal.accent)
		ui.Text(c, tl("目录")).FontSize(16.5).FontWeight(700).TextColor(pal.strong).SingleLine()
		if len(d.volumes) > 1 {
			ui.Text(c, tl(fmt.Sprintf("%d 卷 · %d 章", len(d.volumes), len(d.chapters)))).FontSize(12.5).TextColor(pal.muted).SingleLine()
		} else if len(d.chapters) > 0 {
			ui.Text(c, tl(fmt.Sprintf("共 %d 章", len(d.chapters)))).FontSize(12.5).TextColor(pal.muted).SingleLine()
		}
		ui.Spacer(c)
		if len(d.volumes) > 1 {
			allClosed := d.allCollapsed()
			lbl := onOff(allClosed, "展开全部", "收起全部")
			b := ui.ButtonBase(c.Key("fq-toc-expand-all")).Height(28).PaddingX(10).Radius(8).Center().
				FocusRing(false).Border(1, pal.hairline).Label(tl(lbl))
			b.Background(onOff(b.Hovered(), pal.hover, pal.pillBg))
			b.Children(func() {
				ui.Text(c, tl(lbl)).FontSize(12).TextColor(pal.text).SingleLine()
			})
			if b.Clicked() {
				d.setAllCollapsed(!allClosed)
			}
		}
		orderLbl := onOff(d.reverse, "倒序", "正序")
		ob := ui.ButtonBase(c.Key("fq-toc-order")).Row().Height(28).PaddingX(10).Gap(5).Radius(8).
			AlignItems(ui.Center).FocusRing(false).Border(1, pal.hairline).Label(tl(orderLbl))
		ob.Background(onOff(ob.Hovered(), pal.hover, pal.pillBg))
		ob.Children(func() {
			ui.Icon(c, fqIconSort).Size(12.5, 12.5).TextColor(onOff(d.reverse, pal.accent, pal.muted))
			ui.Text(c, tl(orderLbl)).FontSize(12).FontWeight(500).TextColor(onOff(d.reverse, pal.accent, pal.text)).SingleLine()
		})
		if ob.Clicked() {
			d.toggleReverse()
		}
		if refreshIconButton(c.Key("fq-toc-refresh"), 13.5, pal.muted, "刷新目录").Clicked() {
			a.fqLoadDetail(d, true)
		}
	})
}

func (a *app) fqTOCRowView(c *ui.Context, d *fqDetailState, r fqTOCRow, shelfItem fq.ShelfItem, inset float32) {
	if r.isVolume {
		ui.Box(c).Padding(4, inset+barGutter, 2, inset).Children(func() {
			b := ui.ButtonBase(c.Key(fmt.Sprintf("fq-vol:%d", r.volIdx))).Row().Height(38).PaddingX(12).Gap(8).
				Radius(9).AlignItems(ui.Center).FocusRing(false)
			if r.volName != "" {
				b.Label(rawStr(r.volName))
			} else {
				b.Label(tl("正文"))
			}
			b.Background(onOff(b.Hovered(), pal.press, pal.hover)).Border(1, pal.hairline)
			b.Children(func() {
				ui.Icon(c, onOff(r.volExpanded, iconChevronDown, iconNext)).Size(13, 13).TextColor(pal.muted)
				if r.volName != "" {
					rawText(c, r.volName).FontSize(13.5).FontWeight(600).TextColor(pal.strong).
						SingleLine().Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, tl("正文")).FontSize(13.5).FontWeight(600).TextColor(pal.strong).
						SingleLine().Grow(1).Shrink(1).MinWidth(0)
				}
				ui.Text(c, tl(fmt.Sprintf("%d 章", r.volCount))).FontSize(11.5).TextColor(pal.faint).SingleLine()
			})
			if b.Clicked() {
				d.toggleVolume(r.volIdx)
			}
		})
		return
	}

	ch := r.chapter
	isCurrent := shelfItem.LastItemID != "" && ch.ItemID == shelfItem.LastItemID
	isRead := !isCurrent && shelfItem.LastOrder > 0 && r.order > 0 && r.order < shelfItem.LastOrder
	isLocked := ch.Locked || ch.NeedPay > 0

	ui.Box(c).Padding(1, inset+barGutter, 1, inset).Children(func() {
		b := ui.ButtonBase(c.Key("fq-ch:"+ch.ItemID)).Row().Height(40).Padding(0, 12, 0, 26).Gap(10).
			Radius(8).AlignItems(ui.Center).FocusRing(false).Label(rawStr(fqFirstNonEmpty(ch.Title, ch.ItemID)))
		switch {
		case isCurrent:
			b.Background(pal.accent.Alpha(onOff[float32](b.Hovered(), 0.18, 0.11)))
		case b.Hovered():
			b.Background(pal.hover)
		}
		b.Children(func() {
			if isCurrent {
				ui.Box(c).Size(6, 6).Radius(3).Background(pal.accent).Shrink(0)
			}
			ui.Text(c, fmt.Sprintf("%d", r.order)).FontSize(11.5).
				TextColor(onOff(isCurrent, pal.accent, pal.faint)).Width(42).SingleLine()
			titleColor := pal.text
			switch {
			case isCurrent:
				titleColor = pal.accent
			case isRead:
				titleColor = pal.muted
			}
			rawText(c, fqFirstNonEmpty(ch.Title, ch.ItemID)).FontSize(13.5).
				FontWeight(onOff(isCurrent, 600, 400)).TextColor(titleColor).
				SingleLine().Grow(1).Shrink(1).MinWidth(0)
			if isCurrent {
				ui.Row(c).Height(20).PaddingX(7).Radius(5).AlignItems(ui.Center).Background(pal.accent.Alpha(0.16)).Children(func() {
					ui.Text(c, tl("上次读到")).FontSize(10.5).FontWeight(600).TextColor(pal.accent).SingleLine()
				})
			}
			if isLocked {
				lockLabel := "试读"
				if ch.LockReason == fq.LockReasonPaid || ch.PaidPublication || ch.PaidStory {
					lockLabel = "锁"
				}
				ui.Row(c).Height(20).PaddingX(6).Gap(3).Radius(5).AlignItems(ui.Center).Background(pal.hover).Children(func() {
					ui.Icon(c, fqIconLock).Size(10.5, 10.5).TextColor(pal.faint)
					ui.Text(c, tl(lockLabel)).FontSize(10.5).TextColor(pal.faint).SingleLine()
				})
			}
		})
		if b.Clicked() {
			a.fqOpenChapter(d.sourceID, d.bookID, ch.ItemID, r.order)
		}
	})
}

// --- Shared grids, cards, chips, banners ---

func (a *app) fqBookGrid(c *ui.Context, f *fqApp, key string, l *fqBookList, emptyText string, onMore, onRetry func()) {
	winW := a.fqListW(c)
	inset := fqPageInset(winW)
	cols := fqPosterCols(winW, inset)
	nCardRows := 0
	if len(l.items) > 0 {
		nCardRows = (len(l.items) + cols - 1) / cols
	}
	total := nCardRows + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nCardRows {
			return "foot:" + key
		}
		return fmt.Sprintf("bg:%s:%d:%d", key, cols, row)
	}
	loadOnListEnd(&l.list, len(l.items) > 0 && l.hasMore && !l.loading && l.err == "", onMore)
	ui.List(c.Key("fq-grid:"+key), &l.list, total, func(row int) {
		if row == nCardRows {
			a.fqListFooter(c, key, l.loading, l.loaded, len(l.items), l.hasMore, l.err, emptyText, onMore, onRetry)
			return
		}
		start := row * cols
		ui.Row(c).Padding(4, inset+barGutter, 20, inset).Gap(fqCardGap).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(l.items) {
					b := l.items[idx]
					a.fqPosterCard(c.Key(fmt.Sprintf("%d:%s", idx, fqBookKey(b.SourceID, b.BookID))), f, b).
						Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1)
}

func (a *app) fqPosterCard(c *ui.Context, f *fqApp, b fq.BookSummary) ui.Element {
	btn := ui.ButtonBase(c).Column().AlignItems(ui.Stretch).Justify(ui.Start).
		Gap(7).FocusRing(false).Label(rawStr(fqFirstNonEmpty(b.Title, b.BookID)))
	hovered := btn.Hovered()
	btn.Children(func() {
		cover := ui.Box(c).AspectRatio(2.0/3.0).Radius(10).Clip().Background(pal.well).
			Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder)).
			AnimatePose(ui.Pose{Y: onOff(hovered, float32(-2), 0)}, ui.Snappy)
		if hovered {
			cover.Shadow(0, 10, 24, -8, pal.cardShadow)
		}
		cover.Children(func() {
			a.fqCoverImage(c, f, b.CoverURL, b.Title, coverEdge)
			if hovered {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGBA(255, 255, 255, 0.05))
			}
			status := fqStatusLabel(b.CreationStatus, "")
			score := fq.NormalizeBookScore(b.Score)
			if status != "" || score != "" {
				ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(22, 8, 6, 8).Gap(4).AlignItems(ui.Center).
					Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.78), 180).Children(func() {
					if status != "" {
						ui.Text(c, tl(status)).FontSize(10.5).FontWeight(600).TextColor(white).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					} else {
						ui.Spacer(c)
					}
					if score != "" {
						ui.Text(c, fmt.Sprintf("★ %s", score)).FontSize(11.5).FontWeight(700).TextColor(ui.Hex("#ffd166")).SingleLine()
					}
				})
			}
		})
		ui.Column(c).Gap(2).Children(func() {
			rawText(c, fqFirstNonEmpty(b.Title, b.BookID)).FontSize(13.5).FontWeight(600).LineHeight(1.32).
				TextColor(onOff(hovered, pal.accent, pal.text)).MaxLines(2)
			meta := b.Author
			if meta == "" {
				meta = b.Category
			}
			if meta != "" {
				rawText(c, meta).FontSize(11.5).TextColor(pal.muted).SingleLine()
			}
			if words := fqWordCountLabel(b.WordCount); words != "" {
				ui.Text(c, tl(words)).FontSize(11).TextColor(pal.faint).SingleLine()
			}
		})
	})
	if btn.Clicked() {
		a.fqOpenBook(b)
	}
	return btn
}

func (a *app) fqWideBookCard(c *ui.Context, f *fqApp, b fq.BookSummary, rankNum int, showSource bool) ui.Element {
	card := ui.ButtonBase(c).Row().Padding(12).Gap(14).Radius(12).AlignItems(ui.Start).
		FocusRing(false).Label(rawStr(fqFirstNonEmpty(b.Title, b.BookID)))
	hovered := card.Hovered()
	card.Background(onOff(hovered, pal.hover, pal.raised)).
		Border(1, onOff(hovered, pal.cardHoverBd, pal.cardBorder))
	card.Children(func() {
		if rankNum > 0 {
			col := pal.faint
			switch rankNum {
			case 1:
				col = pal.accent
			case 2:
				col = ui.Hex("#ff8c42")
			case 3:
				col = ui.Hex("#e6a23c")
			}
			ui.Box(c).Width(28).Padding(4, 0, 0, 0).Center().Shrink(0).Children(func() {
				ui.Text(c, fmt.Sprintf("%d", rankNum)).FontSize(onOff[float32](rankNum <= 3, 18, 14.5)).
					FontWeight(700).TextColor(col).SingleLine()
			})
		}
		cov := ui.Box(c).Width(74).Height(99).Radius(8).Clip().Background(pal.well).
			Border(1, pal.cardBorder).Shrink(0)
		cov.Children(func() {
			a.fqCoverImage(c, f, b.CoverURL, b.Title, thumbEdge)
		})
		ui.Column(c).Gap(5).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				rawText(c, fqFirstNonEmpty(b.Title, b.BookID)).FontSize(15).FontWeight(700).
					TextColor(onOff(hovered, pal.accent, pal.strong)).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				if score := fq.NormalizeBookScore(b.Score); score != "" {
					ui.Row(c).Height(21).PaddingX(7).Radius(5).AlignItems(ui.Center).Background(ui.Hex("#e6a23c").Alpha(0.14)).Shrink(0).Children(func() {
						ui.Text(c, tl(fmt.Sprintf("★ %s 分", score))).FontSize(11.5).FontWeight(700).TextColor(ui.Hex("#e6a23c")).SingleLine()
					})
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				if b.Author != "" {
					rawText(c, b.Author).FontSize(12).TextColor(pal.muted).SingleLine()
				}
				if b.Category != "" {
					ui.Row(c).Height(19).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(pal.hover).Children(func() {
						rawText(c, b.Category).FontSize(11).TextColor(pal.muted).SingleLine()
					})
				}
				if st := fqStatusLabel(b.CreationStatus, ""); st != "" {
					ui.Text(c, tl(st)).FontSize(11).TextColor(pal.faint).SingleLine()
				}
				if words := fqWordCountLabel(b.WordCount); words != "" {
					ui.Text(c, tl(words)).FontSize(11).TextColor(pal.faint).SingleLine()
				}
				if showSource {
					ui.Row(c).Height(19).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(pal.press).Children(func() {
						if fqNormSource(b.SourceID) == fq.BuiltinSourceID {
							ui.Text(c, tl("番茄")).FontSize(10.5).TextColor(pal.muted).SingleLine()
						} else {
							rawText(c, f.sourceLabel(b.SourceID)).FontSize(10.5).TextColor(pal.muted).SingleLine()
						}
					})
				}
			})
			if abs := strings.TrimSpace(b.Abstract); abs != "" {
				rawText(c, abs).FontSize(12).LineHeight(1.42).TextColor(pal.muted).MaxLines(2)
			}
		})
	})
	if card.Clicked() {
		a.fqOpenBook(b)
	}
	return card
}

func (a *app) fqCoverImage(c *ui.Context, f *fqApp, coverURL, title string, maxEdge int) {
	if f != nil && f.img != nil && coverURL != "" {
		if bmp := f.img.getSized(coverURL, maxEdge); bmp != nil {
			ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
			return
		}
	}
	fqCoverPlaceholder(c, title)
}

func fqCoverPlaceholder(c *ui.Context, title string) {
	ui.Column(c).Fill().Center().Gap(4).Padding(8).Children(func() {
		ui.Icon(c, fqIconBook).Size(22, 22).TextColor(pal.faint)
		if t := strings.TrimSpace(title); t != "" {
			rawText(c, t).FontSize(10.5).TextColor(pal.faint).TextAlign(ui.Center).MaxLines(2)
		}
	})
}

func loadOnListEnd(list *ui.ListState, enabled bool, more func()) {
	list.NearEnd = 2
	list.EndReached = nil
	if enabled && more != nil {
		list.EndReached = func(int) { more() }
	}
}

func (a *app) fqListFooter(c *ui.Context, key string, loading, loaded bool, count int, hasMore bool, errMsg, emptyText string, onMore, onRetry func()) {
	foot := ui.Column(c.Key("fq-foot:"+key)).Padding(16, 16, 32, 16).AlignItems(ui.Center).Gap(8).Children(func() {
		if errMsg != "" {
			a.fqErrorBanner(c, key, errMsg, onRetry)
			return
		}
		switch {
		case loading:
			ui.Text(c, tl("载入中…")).FontSize(12.5).TextColor(pal.faint)
		case loaded && count == 0:
			ui.Text(c, tl(emptyText)).FontSize(13).TextColor(pal.faint)
		case hasMore && count > 0 && onMore != nil:
			if ui.Button(c.Key("fq-more:"+key), tl("加载更多")).Clicked() {
				onMore()
			}
		case loaded && !hasMore && count > 0:
			ui.Text(c, tl("没有更多了")).FontSize(12).TextColor(pal.faint)
		}
	})
	if onMore != nil {
		a.footPager("fq:"+key).load(c, foot, count, hasMore && !loading && errMsg == "", onMore)
	}
}

func (a *app) fqErrorBanner(c *ui.Context, key, msg string, onRetry func()) {
	ui.Row(c.Key("fq-err:"+key)).Padding(10, 14).Gap(12).Radius(10).AlignItems(ui.Center).MaxWidth(560).
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		rawText(c, msg).FontSize(12.5).TextColor(pal.muted).Grow(1).Shrink(1).MinWidth(0).MaxLines(3)
		if onRetry != nil {
			if ui.Button(c.Key("fq-retry:"+key), tl("重试")).Clicked() {
				onRetry()
			}
		}
	})
}

func fqFilterChip(c *ui.Context, key, label string, active, raw bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(28).PaddingX(12).Radius(14).Center().
		FocusRing(false).AccessSelected(active)
	if raw {
		b.Label(rawStr(label))
	} else {
		b.Label(tl(label))
	}
	switch {
	case active:
		b.Background(pal.accent.Alpha(0.14)).Border(1, pal.accent.Alpha(0.45))
	case b.Hovered():
		b.Background(pal.tabHoverBg).Border(1, pal.hairline)
	default:
		b.Background(pal.pillBg).Border(1, pal.pillBorder)
	}
	tc := onOff(active, pal.accent, onOff(b.Hovered(), pal.text, pal.muted))
	b.Children(func() {
		if raw {
			rawText(c, label).FontSize(12.5).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
		} else {
			ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
		}
	})
	return b
}

func fqActionPill(c *ui.Context, key string, icon *ui.SVG, label string, active bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Row().Height(32).PaddingX(12).Gap(6).Radius(10).
		AlignItems(ui.Center).FocusRing(false).Label(tl(label))
	switch {
	case active:
		b.Background(pal.accent.Alpha(0.12)).Border(1, pal.accent.Alpha(0.35))
	case b.Hovered():
		b.Background(pal.pillHoverBg).Border(1, pal.cardHoverBd)
	default:
		b.Background(pal.pillBg).Border(1, pal.pillBorder)
	}
	tc := onOff(active, pal.accent, pal.text)
	b.Children(func() {
		ui.Icon(c, icon).Size(13.5, 13.5).TextColor(tc)
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
	})
	return b
}

// --- Settings section (设置 → 频道与账号 → 番茄小说) ---

func (a *app) fqSettingsSection(
	c *ui.Context,
	group func(string, func()),
	row func(string, string, func()),
	seg func(string, string, string, []string, func(string)),
	disclosure func(key, title, note, pill string, pillOK bool, open *bool, body func()),
) {
	choose := func(key, label, current string, choices []fqChoice, pick func(string)) {
		labels := make([]string, len(choices))
		selected := choices[0].label
		for i, option := range choices {
			labels[i] = option.label
			if option.value == current {
				selected = option.label
			}
		}
		seg(key, label, selected, labels, func(picked string) {
			if i := slices.Index(labels, picked); i >= 0 {
				pick(choices[i].value)
			}
		})
	}
	group("番茄小说", func() {
		row("正文字体", "跟随界面或使用本机中文字体", func() {
			choose("fqReaderFont", "正文字体", a.fqReaderFont, fqReaderFonts, func(v string) { a.fqReaderFont = v })
		})
		row("默认字号", "小说正文阅读字号（13～32 px）", func() {
			v := float64(a.fqFontSizeValue())
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if ui.Slider(c.Key("fqFontSize"), &v, fqMinFontSize, fqMaxFontSize).Step(1).Width(140).Label(tl("番茄小说默认字号")).Changed() {
					a.fqFontSize = clampFQFontSize(int(math.Round(v)))
				}
				ui.Text(c, fmt.Sprintf("%dpx", a.fqFontSizeValue())).FontSize(12.5).TextColor(pal.muted).Width(40)
			})
		})
		row("默认行距", "小说正文行高倍数（1.30～2.40）", func() {
			v := float64(a.fqLineHeightPctValue())
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if ui.Slider(c.Key("fqLineHeight"), &v, fqMinLineHeightPct, fqMaxLineHeightPct).Step(5).Width(140).Label(tl("番茄小说默认行距")).Changed() {
					a.fqLineHeightPct = clampFQLineHeightPct(int(math.Round(v)))
				}
				ui.Text(c, fmt.Sprintf("%.2f", float64(a.fqLineHeightPctValue())/100)).FontSize(12.5).TextColor(pal.muted).Width(40)
			})
		})
		row("默认版心宽度", "正文栏最大宽度（520～1800 px）", func() {
			v := float64(a.fqPageWidthValue())
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if ui.Slider(c.Key("fqPageWidth"), &v, fqMinPageWidth, fqMaxPageWidth).Step(20).Width(140).Label(tl("番茄小说默认版心宽度")).Changed() {
					a.fqPageWidth = clampFQPageWidth(int(math.Round(v)))
				}
				ui.Text(c, fmt.Sprintf("%dpx", a.fqPageWidthValue())).FontSize(12.5).TextColor(pal.muted).Width(48)
			})
		})
		row("阅读纸张主题", "阅读器背景与配色方案", func() {
			choose("fqPaperTheme", "阅读纸张主题选择", a.fqPaperThemeValue(), fqPaperThemes, func(v string) { a.fqPaperTheme = v })
		})
		row("翻页模式", "正文阅读时的浏览方式", func() {
			choose("fqPageMode", "翻页模式选择", a.fqPageModeValue(), fqPageModes, a.fqReaderSetPageMode)
		})
		row("翻页动画", "单页翻页和双页阅读时生效", func() {
			choose("fqPageAnimation", "翻页动画", a.fqPageAnimation, fqPageAnimations, func(v string) { a.fqPageAnimation = v })
		})
		row("点击翻页", "翻页或双页模式下点击正文与左右滑动翻页（开启时停用正文划词）", func() {
			choose("fqTapTurn", "点击翻页选择", a.fqTapTurnValue(), fqTapTurnModes, a.fqSetTapTurn)
		})
		cacheNote := "目录与已解锁章节的本地 LRU 缓存上限，设为关闭则不写入磁盘"
		if a.fq != nil && a.fq.svc != nil {
			st := a.fq.cacheStats
			if !st.Enabled {
				cacheNote = "已关闭磁盘缓存"
			} else {
				cacheNote = fmt.Sprintf("已缓存 %s · %d 个文件", fqBytesLabel(st.Bytes), st.Files)
			}
		}
		row("离线缓存上限", cacheNote, func() {
			curMB := a.fqCacheLimitMBValue()
			vals := slices.Clone(fqCachePresetsMB)
			if !slices.Contains(vals, curMB) {
				vals = append(vals, curMB)
				slices.Sort(vals)
			}
			formatMB := func(mb int) string {
				if mb == 0 {
					return "关闭（0 MB）"
				}
				return fmt.Sprintf("%d MB", mb)
			}
			opts := make([]string, len(vals))
			selected := formatMB(curMB)
			for i, mb := range vals {
				opts[i] = formatMB(mb)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if trSelect(c.Key("fqCacheLimit"), &selected, opts).Width(124).Label(tl("离线缓存上限")).Changed() {
					if idx := slices.Index(opts, selected); idx >= 0 {
						a.fqSetCacheLimitMB(vals[idx])
					}
				}
				if ui.Button(c.Key("fq-cache-clear"), tl("清除缓存")).Clicked() {
					a.fqClearCache()
				}
			})
		})
		row("记录阅读历史", "自动保存最近阅读的小说与章节位置", func() {
			on := a.fqRecordHistoryEnabled()
			if ui.Switch(c.Key("fqRecordHistory"), &on).Label(tl("记录阅读历史开关")).Changed() {
				a.fqRecordHistoryOff = !on
			}
		})
		a.fqTTSSettingsDisclosure(c, row, disclosure)
	})
	a.fqSettingsExtra(c, group, row)
}
