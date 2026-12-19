package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

type hgNewKindFilter uint8

const (
	hgNewKindAll   hgNewKindFilter = iota // 全部
	hgNewKindDrama                        // 真人剧
	hgNewKindComic                        // 漫剧
)

const (
	hgNewFilterMinVisible   = 12
	hgNewFilterMaxAutoPages = 8
	hgNewHydrateBatchSize   = 10
)

var hgNewKindOptions = []struct {
	kind  hgNewKindFilter
	key   string
	label string
}{
	{hgNewKindAll, "all", "全部"},
	{hgNewKindDrama, "drama", "真人剧"},
	{hgNewKindComic, "comic", "漫剧"},
}

func (k hgNewKindFilter) emptyText() string {
	switch k {
	case hgNewKindDrama:
		return "该日期暂无真人剧上新"
	case hgNewKindComic:
		return "该日期暂无漫剧上新"
	default:
		return "该日期暂无上新剧集"
	}
}

// hgNewFilterState holds the cross-date kind filter (全部 / 真人剧 / 漫剧) and
// its derived filtered list for Hongguo's 上新 calendar (#402).
type hgNewFilterState struct {
	kind       hgNewKindFilter
	filtered   *hgSeriesList
	autoPages  int
	kindCache  map[string]int // seriesID -> resolved ContentType, or -1 if checked & unknown
	hydrating  bool
	hydrateGen int
}

func (f *hgNewFilterState) ensureInit() {
	if f.filtered == nil {
		f.filtered = newHGSeriesList()
	}
	if f.kindCache == nil {
		f.kindCache = map[string]int{}
	}
}

func (f *hgNewFilterState) onReset() {
	f.autoPages = 0
	f.hydrating = false
	f.hydrateGen++
	if f.filtered != nil {
		f.filtered.list = ui.ListState{}
	}
}

func (f *hgNewFilterState) resetScroll() {
	if f.filtered != nil {
		f.filtered.list = ui.ListState{}
	}
}

func (f *hgNewFilterState) noteItems(items []hg.Series) {
	f.ensureInit()
	for i := range items {
		s := &items[i]
		if s.ID == "" {
			continue
		}
		if s.ContentType != 0 {
			f.kindCache[s.ID] = s.ContentType
		} else if ct := f.kindCache[s.ID]; ct > 0 {
			s.ContentType = ct
		}
	}
}

// hgClassifyNewSeries classifies a Hongguo new-release entry as 真人剧 or 漫剧.
// ContentType (1004 = motion comic) is authoritative; when ContentType is 0,
// explicit comic category/tag labels are checked, returning hgNewKindAll when
// the entry still needs batch hydration.
func hgClassifyNewSeries(s hg.Series) hgNewKindFilter {
	switch {
	case s.ContentType == hg.ContentTypeMotionComic:
		return hgNewKindComic
	case s.ContentType != 0:
		return hgNewKindDrama
	}
	for _, raw := range append([]string{s.Category}, s.Tags...) {
		if hgTagLooksComic(raw) {
			return hgNewKindComic
		}
	}
	return hgNewKindAll
}

func hgTagLooksComic(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	for _, kw := range []string{"漫剧", "动态漫", "动漫", "动画", "二次元"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func (a *app) hgSelectNewKindFilter(kind hgNewKindFilter) {
	h := a.hg
	if h == nil || h.newFilter.kind == kind {
		return
	}
	h.newFilter.ensureInit()
	h.newFilter.kind = kind
	a.settingsSave.hgNewKind = kind
	a.hgSaveCategories()
	h.newFilter.autoPages = 0
	h.newFilter.resetScroll()
	if kind != hgNewKindAll {
		a.hgOnNewReleasesUpdated()
	}
}

func (a *app) hgOnNewReleasesUpdated() {
	h := a.hg
	if h == nil || h.newResult == nil {
		return
	}
	h.newFilter.noteItems(h.newResult.items)
	if h.newFilter.kind == hgNewKindAll {
		return
	}
	if a.hgHydrateUnknownNewKinds() {
		return
	}
	a.hgMaybeBackfillNewReleases()
}

func (a *app) hgHydrateUnknownNewKinds() bool {
	h := a.hg
	if h == nil || h.svc == nil || h.newResult == nil {
		return false
	}
	f := &h.newFilter
	f.ensureInit()
	if f.hydrating {
		return true
	}
	var missing []string
	for _, s := range h.newResult.items {
		if s.ID == "" || hgClassifyNewSeries(s) != hgNewKindAll {
			continue
		}
		if f.kindCache[s.ID] != 0 {
			continue
		}
		missing = append(missing, s.ID)
	}
	if len(missing) == 0 {
		return false
	}

	f.hydrating = true
	f.hydrateGen++
	gen, listGen, svc := f.hydrateGen, h.newResult.gen, h.svc
	go func() {
		resolved := make(map[string]int, len(missing))
		for chunk := range slices.Chunk(missing, hgNewHydrateBatchSize) {
			ctx, cancel := context.WithTimeout(context.Background(), hgDiscoverHydrateTimeout)
			got, err := svc.GetSeriesBatch(ctx, chunk)
			cancel()
			if err != nil {
				continue
			}
			for _, d := range got {
				if d.ID != "" && d.ContentType != 0 {
					resolved[d.ID] = d.ContentType
				}
			}
		}
		a.post(func() {
			if a.hg != h || h.newFilter.hydrateGen != gen || h.newResult == nil || h.newResult.gen != listGen {
				return
			}
			h.newFilter.hydrating = false
			for _, id := range missing {
				if ct := resolved[id]; ct != 0 {
					h.newFilter.kindCache[id] = ct
				} else {
					h.newFilter.kindCache[id] = -1
				}
			}
			for i := range h.newResult.items {
				if ct := resolved[h.newResult.items[i].ID]; ct != 0 && h.newResult.items[i].ContentType == 0 {
					h.newResult.items[i].ContentType = ct
				}
			}
			a.hgMaybeBackfillNewReleases()
		})
	}()
	return true
}

func (a *app) hgBuildFilteredNewList(h *hgApp) *hgSeriesList {
	if h == nil || h.newResult == nil {
		return nil
	}
	if h.newFilter.kind == hgNewKindAll {
		return h.newResult
	}
	f := &h.newFilter
	f.ensureInit()
	src := h.newResult
	dst := f.filtered
	dst.items = dst.items[:0]
	for _, s := range src.items {
		kind := hgClassifyNewSeries(s)
		if kind == hgNewKindAll {
			if f.kindCache[s.ID] == -1 || !f.hydrating {
				kind = hgNewKindDrama
			} else {
				continue
			}
		}
		if kind == f.kind {
			dst.items = append(dst.items, s)
		}
	}
	dst.loaded = src.loaded
	dst.loading = src.loading || f.hydrating
	dst.hasMore = src.hasMore
	dst.err = src.err
	dst.gen = src.gen
	return dst
}

func (a *app) hgMaybeBackfillNewReleases() {
	h := a.hg
	if h == nil || h.newResult == nil || h.newFilter.kind == hgNewKindAll {
		return
	}
	src := h.newResult
	if !src.loaded || src.loading || src.err.Message != "" || !src.hasMore || h.newFilter.hydrating {
		return
	}
	if h.newFilter.autoPages >= hgNewFilterMaxAutoPages {
		return
	}
	filtered := a.hgBuildFilteredNewList(h)
	if filtered == nil || len(filtered.items) >= hgNewFilterMinVisible {
		return
	}
	h.newFilter.autoPages++
	a.hgLoadNewReleases(false)
}

func (a *app) hgNewKindFilterBar(c *ui.Context, h *hgApp) {
	ui.Row(c.Key("hg-new-kind-filters")).Height(38).Padding(2, 24+barGutter, 2, 24).Gap(8).AlignItems(ui.Center).Children(func() {
		for _, opt := range hgNewKindOptions {
			if a.hgPill(c, "new-kind:"+opt.key, opt.label, h.newFilter.kind == opt.kind) {
				a.hgSelectNewKindFilter(opt.kind)
			}
		}
	})
}

func (a *app) hgNewGridKey(h *hgApp) string {
	if h == nil {
		return "new"
	}
	return fmt.Sprintf("new:%s:%d", h.newDate, h.newFilter.kind)
}
