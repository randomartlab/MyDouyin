// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
	"douyin/internal/hg"
	"douyin/internal/hub"
)

const fqHubCustomPrefix = "src:"

// fqHGLinkState holds Hongguo short-drama adaptation lookup state inside fqApp.
type fqHGLinkState struct{}

// fqHubEncodeID keeps built-in Fanqie book IDs plain on the hub timeline and
// prefixes custom book sources as "src:<sourceID>:<bookID>".
func fqHubEncodeID(sourceID, bookID string) string {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return ""
	}
	srcID := fqNormSource(sourceID)
	if srcID == fq.BuiltinSourceID {
		return bookID
	}
	return fqHubCustomPrefix + srcID + ":" + bookID
}

// fqHubDecodeID reverses fqHubEncodeID. Plain IDs resolve to fq.BuiltinSourceID.
func fqHubDecodeID(id string) (sourceID, bookID string) {
	id = strings.TrimSpace(id)
	if rest, ok := strings.CutPrefix(id, fqHubCustomPrefix); ok {
		if src, bid, ok := strings.Cut(rest, ":"); ok && src != "" && bid != "" {
			return src, bid
		}
	}
	return fq.BuiltinSourceID, id
}

func (a *app) fqRecordHubProgress(entry fq.ShelfItem) {
	if fq.IsExternalSource(entry.SourceID) {
		// A reader plugin's book: its history is the plugin's, and opening
		// it goes back through the plugin (pluginHubOpen).
		if p := a.pluginOfSource(entry.SourceID); p != nil {
			at := fqFirstNonZeroTime(entry.LastReadAt, entry.UpdatedAt)
			a.recordItem(hub.Item{
				Source:    p.hubSource(),
				ID:        strings.TrimSpace(entry.BookID),
				Episode:   max(0, entry.LastOrder),
				Title:     strings.TrimSpace(entry.Title),
				Author:    strings.TrimSpace(entry.Author),
				Cover:     strings.TrimSpace(entry.CoverURL),
				WatchedAt: at,
			})
			// The plugin's own record: its home's 继续阅读 (pluginReadingSection).
			p.hist.Put(pluginReadingEntry(entry))
		}
		return
	}
	if !a.fqRecordHistoryEnabled() {
		return
	}
	id := fqHubEncodeID(entry.SourceID, entry.BookID)
	if id == "" {
		return
	}
	var ref int64
	if raw := strings.TrimSpace(entry.LastItemID); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			ref = parsed
		}
	}
	at := fqFirstNonZeroTime(entry.LastReadAt, entry.UpdatedAt)
	// Never pack scroll/paragraph offsets into Duration or Progress; exact reading
	// position lives in fanqie-shelf.json so hub never renders video clocks.
	a.recordItem(hub.Item{
		Source:    hub.Fanqie,
		ID:        id,
		Episode:   max(0, entry.LastOrder),
		Ref:       ref,
		Title:     strings.TrimSpace(entry.Title),
		Author:    strings.TrimSpace(entry.Author),
		Cover:     strings.TrimSpace(entry.CoverURL),
		WatchedAt: at,
	})
}

func fqFirstNonZeroTime(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	return a
}

func (a *app) fqRecordHubSearch(query string) {
	q := strings.TrimSpace(query)
	if a.hub == nil || q == "" {
		return
	}
	a.hub.RecordSearch(q, hub.Fanqie)
}

// fqHubOpen opens a Fanqie entry from the hub timeline or search panel,
// pushing the book detail page and jumping straight into the chapter reader
// when local shelf progress or a numeric chapter ref is available.
func (a *app) fqHubOpen(it hub.Item) {
	sourceID, bookID := fqHubDecodeID(it.ID)
	if bookID == "" {
		return
	}
	f := a.ensureFQ()
	a.fqOpenBook(fq.BookSummary{
		SourceID: sourceID,
		BookID:   bookID,
		Title:    strings.TrimSpace(it.Title),
		Author:   strings.TrimSpace(it.Author),
		CoverURL: strings.TrimSpace(it.Cover),
	})
	var itemID string
	order := it.Episode
	saved, hasSaved := f.shelfLookup(sourceID, bookID)
	switch {
	case hasSaved && saved.LastItemID != "" && !(it.Ref > 0 && it.Episode > saved.LastOrder):
		itemID = saved.LastItemID
		if saved.LastOrder > 0 {
			order = saved.LastOrder
		}
	case it.Ref > 0:
		itemID = strconv.FormatInt(it.Ref, 10)
	}
	if itemID != "" {
		a.fqOpenChapter(sourceID, bookID, itemID, order)
	}
}

func (a *app) fqDetailAdaptationActions(c *ui.Context, d fq.BookDetail) {
	title := strings.TrimSpace(d.Title)
	if title == "" {
		return
	}
	if fqActionPill(c, "fq-detail-hg-short", iconDrama, "搜改编短剧", false).Clicked() {
		a.switchMainMode(modeHongguo)
		a.hgSearchFiltered(title, hg.SearchShortPlay)
	}
	if fqActionPill(c, "fq-detail-hg-comic", iconSpark, "搜改编漫剧", false).Clicked() {
		a.switchMainMode(modeHongguo)
		a.hgSearchFiltered(title, hg.SearchComic)
	}
}

// fqOpenVideoInHongguo jumps from a synced Fanqie motion-comic/drama favorite
// into MyHongguo's detail page (or directly into playback when play is true).
func (a *app) fqOpenVideoInHongguo(vf fq.CloudVideoFavorite, play bool) {
	id := strings.TrimSpace(vf.SeriesID)
	if id == "" {
		return
	}
	series := hg.Series{
		ID:           id,
		Title:        vf.Title,
		CoverURL:     vf.CoverURL,
		Abstract:     vf.Abstract,
		EpisodeCount: vf.EpisodeCount,
		ContentType:  vf.ContentType,
	}
	a.switchMainMode(modeHongguo)
	if play {
		a.hgOpenPlayer(series, nil, 0)
		return
	}
	a.hgOpenDetail(series)
}

// fqOpenHongguoComics switches to MyHongguo and opens the 漫剧 discover channel.
func (a *app) fqOpenHongguoComics() {
	a.switchMainMode(modeHongguo)
	h := a.ensureHG()
	a.hgCheckAuth()
	h.discardStack()
	h.root = hgRootDiscover
	a.hgSelectDiscoverChannel("漫剧")
}

// fqSweepImages is a no-op now that hubImages(hub.Fanqie) returns a.fq.img and
// sweepModeImages sweeps it once per frame (sweeping twice would advance frame
// twice and drop live covers when the cache exceeds budget).
func (a *app) fqSweepImages() {}
