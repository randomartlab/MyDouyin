// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"douyin/internal/fq"
	"douyin/internal/hg"
	"douyin/internal/hub"
)

func TestFQHubEncodeDecodeID(t *testing.T) {
	if got := fqHubEncodeID("", "7143038691944959011"); got != "7143038691944959011" {
		t.Fatalf("builtin empty source = %q", got)
	}
	if got := fqHubEncodeID(fq.BuiltinSourceID, "7143038691944959011"); got != "7143038691944959011" {
		t.Fatalf("builtin fanqie source = %q", got)
	}
	src, bid := fqHubDecodeID("7143038691944959011")
	if src != fq.BuiltinSourceID || bid != "7143038691944959011" {
		t.Fatalf("decode builtin = (%q, %q)", src, bid)
	}

	enc := fqHubEncodeID("custom-1", "https://example.com/book/42")
	if enc != "src:custom-1:https://example.com/book/42" {
		t.Fatalf("encode custom = %q", enc)
	}
	src, bid = fqHubDecodeID(enc)
	if src != "custom-1" || bid != "https://example.com/book/42" {
		t.Fatalf("decode custom = (%q, %q)", src, bid)
	}
}

func TestFQRecordHubProgressAndSearch(t *testing.T) {
	a := newHubApp(t)
	ts := time.Date(2026, 12, 7, 8, 30, 0, 0, time.UTC)

	a.fqRecordHubProgress(fq.ShelfItem{
		SourceID:       fq.BuiltinSourceID,
		BookID:         "7143038691944959011",
		Title:          "十日终焉",
		Author:         "杀虫队队员",
		CoverURL:       "https://example.com/cover.jpg",
		LastItemID:     "7143038691944959005",
		LastOrder:      5,
		ParagraphIndex: 42,
		ScrollOffset:   0.63,
		LastReadAt:     ts,
	})
	got := a.hub.Recent(0)
	if len(got) != 1 {
		t.Fatalf("recent len = %d, want 1: %+v", len(got), got)
	}
	it := got[0]
	if it.Source != hub.Fanqie || it.ID != "7143038691944959011" || it.Episode != 5 || it.Ref != 7143038691944959005 {
		t.Fatalf("recorded item = %+v", it)
	}
	if it.Duration != 0 || it.Progress != 0 {
		t.Fatalf("scroll offset leaked into video clock: dur=%v pos=%v", it.Duration, it.Progress)
	}
	if it.Title != "十日终焉" || it.Author != "杀虫队队员" || it.Cover != "https://example.com/cover.jpg" || !it.WatchedAt.Equal(ts) {
		t.Fatalf("metadata mismatch: %+v", it)
	}

	// Custom source encodes its source prefix and leaves non-numeric item ID ref as 0.
	a.fqRecordHubProgress(fq.ShelfItem{
		SourceID:   "ext-src",
		BookID:     "book-9",
		Title:      "自定义小说",
		LastItemID: "chapter-slug-2",
		LastOrder:  2,
		LastReadAt: ts.Add(time.Minute),
	})
	custom, ok := a.hub.Get(hub.Fanqie, "src:ext-src:book-9")
	if !ok || custom.Episode != 2 || custom.Ref != 0 || custom.Duration != 0 || custom.Progress != 0 {
		t.Fatalf("custom item = %+v, ok=%v", custom, ok)
	}

	// Respects FQRecordHistory == false (fqRecordHistoryOff == true).
	a.fqRecordHistoryOff = true
	a.fqRecordHubProgress(fq.ShelfItem{
		SourceID:   fq.BuiltinSourceID,
		BookID:     "7999999",
		Title:      "不应记录",
		LastItemID: "7999999001",
		LastOrder:  1,
	})
	if _, ok := a.hub.Get(hub.Fanqie, "7999999"); ok {
		t.Fatal("fqRecordHubProgress recorded item while FQRecordHistory is disabled")
	}

	// Search history records under hub.Fanqie.
	a.fqRecordHubSearch("  十日终焉  ")
	searches := a.hub.Searches(5)
	if len(searches) != 1 || searches[0].Text != "十日终焉" || searches[0].Source != hub.Fanqie {
		t.Fatalf("searches = %+v", searches)
	}
}

func TestFQHubOpenResumesChapterOrDetail(t *testing.T) {
	a := newHubApp(t)
	dir := t.TempDir()
	a.newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.Dir = dir
		cfg.DisableOHG = true
		cfg.HTTPClient = &http.Client{Transport: fqOfflineRoundTripper{}}
		cfg.QPS = 100
		cfg.Burst = 100
		return fq.NewService(cfg)
	}

	// Unread search result opens book detail.
	a.hubUI.open = true
	a.hubOpenItem(hub.Item{Source: hub.Fanqie, ID: "7143038691944959011", Title: "十日终焉", Author: "杀虫队队员"})
	if a.hubUI.open || a.mode != modeFanqie {
		t.Fatalf("after hubOpenItem: open=%v mode=%v", a.hubUI.open, a.mode)
	}
	if top := a.fq.top(); top == nil || top.kind != fqPageDetail || top.detail.bookID != "7143038691944959011" {
		t.Fatalf("unread top page = %+v", top)
	}

	// History entry with numeric chapter Ref opens reader over detail.
	a.switchMode(modeDouyin)
	a.hubOpenItem(hub.Item{
		Source:  hub.Fanqie,
		ID:      "7143038691944959011",
		Title:   "十日终焉",
		Episode: 5,
		Ref:     7143038691944959005,
	})
	if a.mode != modeFanqie {
		t.Fatalf("mode = %v, want modeFanqie", a.mode)
	}
	if top := a.fq.top(); top == nil || top.kind != fqPageReader {
		t.Fatalf("expected reader page on top, got %+v", top)
	}
	if a.fq.reader.bookID != "7143038691944959011" || a.fq.reader.itemID != "7143038691944959005" || a.fq.reader.order != 5 {
		t.Fatalf("reader state = %+v", a.fq.reader)
	}

	// Custom source with non-numeric chapter ID restores from local shelf store.
	if _, err := a.fq.svc.SetProgress(fq.ShelfItem{
		SourceID:   "ext-src",
		BookID:     "book-9",
		Title:      "自定义小说",
		LastItemID: "ch-slug-7",
		LastOrder:  7,
	}); err != nil {
		t.Fatal(err)
	}
	a.hubOpenItem(hub.Item{
		Source:  hub.Fanqie,
		ID:      fqHubEncodeID("ext-src", "book-9"),
		Title:   "自定义小说",
		Episode: 7,
	})
	if a.fq.reader.sourceID != "ext-src" || a.fq.reader.bookID != "book-9" || a.fq.reader.itemID != "ch-slug-7" || a.fq.reader.order != 7 {
		t.Fatalf("custom reader state = %+v", a.fq.reader)
	}
}

func TestMergeHGSeriesPreservesRelatedNovel(t *testing.T) {
	tags := []string{"悬疑", "脑洞"}
	detail := hg.Series{
		ID:    "s1",
		Title: "十日终焉",
		RelatedNovel: &hg.RelatedNovel{
			BookID:     "7143038691944959011",
			Title:      "十日终焉",
			ShortTitle: "十日",
			Status:     0,
			Tags:       tags,
			Reads:      123456,
			CoverURL:   "https://example.com/novel.jpg",
		},
	}
	merged := mergeHGSeries(hg.Series{ID: "s1", CoverURL: "https://example.com/drama.jpg"}, detail)
	if merged.RelatedNovel == nil || merged.RelatedNovel.BookID != "7143038691944959011" || merged.RelatedNovel.ShortTitle != "十日" {
		t.Fatalf("RelatedNovel not copied: %+v", merged.RelatedNovel)
	}
	// Mutating source slice does not affect merged copy.
	tags[0] = "changed"
	if !slices.Equal(merged.RelatedNovel.Tags, []string{"悬疑", "脑洞"}) {
		t.Fatalf("RelatedNovel.Tags aliased: %v", merged.RelatedNovel.Tags)
	}

	// Partial update without RelatedNovel keeps the existing one.
	kept := mergeHGSeries(merged, hg.Series{ID: "s1", Score: "9.5"})
	if kept.RelatedNovel == nil || kept.RelatedNovel.BookID != "7143038691944959011" || kept.Score != "9.5" {
		t.Fatalf("existing RelatedNovel dropped: %+v", kept)
	}
}

func TestHGSearchFilteredDispatchesSingleRequest(t *testing.T) {
	type call struct {
		query  string
		cursor string
		filter hg.SearchFilter
	}
	var (
		mu    sync.Mutex
		calls []call
	)
	svc := &stubHGService{
		searchFn: func(_ context.Context, q, cursor string, filter hg.SearchFilter) (hg.Page[hg.Series], error) {
			mu.Lock()
			calls = append(calls, call{q, cursor, filter})
			mu.Unlock()
			return hg.Page[hg.Series]{
				Items: []hg.Series{{ID: "s-" + string(filter), Title: q}},
			}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	tt.Frame()

	a.hgSearchFiltered("十日终焉", hg.SearchShortPlay)
	waitFQ(t, a, tt, func() bool {
		top := a.hg.top()
		return top != nil && top.search != nil && top.search.filter == hg.SearchShortPlay && top.search.active().loaded
	}, "short play filtered search")

	mu.Lock()
	if len(calls) != 1 || calls[0] != (call{"十日终焉", "", hg.SearchShortPlay}) {
		t.Fatalf("unexpected search calls after short play: %+v", calls)
	}
	mu.Unlock()

	// Searching the same query with a different filter switches directly without SearchAll.
	a.hgSearchFiltered("十日终焉", hg.SearchComic)
	waitFQ(t, a, tt, func() bool {
		top := a.hg.top()
		return top != nil && top.search != nil && top.search.filter == hg.SearchComic && top.search.active().loaded
	}, "comic filtered search")

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 || calls[1] != (call{"十日终焉", "", hg.SearchComic}) {
		t.Fatalf("unexpected search calls after comic: %+v", calls)
	}
}

func TestHGDetailReadOriginalNovelClick(t *testing.T) {
	a, tt := newHGTestApp(t, &stubHGService{})
	a.newFQService = newOfflineFQService
	a.switchMode(modeHongguo)
	h := a.ensureHG()

	// Without RelatedNovel, button is hidden.
	h.stack = []*hgPage{{
		kind:     hgPageDetail,
		seriesID: "s-none",
		series:   hg.Series{ID: "s-none", Title: "无原著短剧"},
	}}
	tt.Frame()
	if tt.HasText("阅读原著") {
		t.Fatalf("unexpected 阅读原著 button without RelatedNovel: %q", tt.Texts())
	}

	// With RelatedNovel populated, button displays title and jumps to modeFanqie.
	h.stack = []*hgPage{{
		kind:     hgPageDetail,
		seriesID: "s-novel",
		series: hg.Series{
			ID:    "s-novel",
			Title: "改编短剧",
			RelatedNovel: &hg.RelatedNovel{
				BookID:   "7143038691944959011",
				Title:    "设置", // exact enText key to verify rawText leaves it untranslated in English UI
				CoverURL: "https://example.com/novel.jpg",
			},
		},
	}}
	defer setUILang("")
	setUILang(langEnglish)
	tt.Frame()
	if !tt.HasText("Read original") || !tt.HasText("设置") {
		t.Fatalf("English UI should translate button but keep raw novel title; texts=%q", tt.Texts())
	}
	setUILang("")
	tt.Frame()

	if err := tt.Click("阅读原著"); err != nil {
		t.Fatalf("click 阅读原著: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if a.mode != modeFanqie {
		t.Fatalf("mode = %v, want modeFanqie", a.mode)
	}
	top := a.fq.top()
	if top == nil || top.kind != fqPageDetail || top.detail == nil {
		t.Fatalf("expected fqPageDetail, got %+v", top)
	}
	if top.detail.sourceID != fq.BuiltinSourceID || top.detail.bookID != "7143038691944959011" || top.detail.summary.Title != "设置" {
		t.Fatalf("opened detail = %+v", top.detail)
	}
}

func TestFQDetailAdaptationActionClicks(t *testing.T) {
	type call struct {
		query  string
		filter hg.SearchFilter
	}
	var (
		mu    sync.Mutex
		calls []call
	)
	a, tt := newFQTestApp(t, nil)
	a.newHGService = func(hg.Config) (hg.Service, error) {
		return &stubHGService{
			searchFn: func(_ context.Context, q, _ string, filter hg.SearchFilter) (hg.Page[hg.Series], error) {
				mu.Lock()
				calls = append(calls, call{q, filter})
				mu.Unlock()
				return hg.Page[hg.Series]{Items: []hg.Series{{ID: "s1", Title: q}}}, nil
			},
		}, nil
	}
	a.openHubLog()
	a.switchMode(modeFanqie)
	f := a.ensureFQ()
	det := newFQDetailState(fq.BookSummary{
		SourceID: fq.BuiltinSourceID,
		BookID:   "7143038691944959011",
		Title:    "十日终焉",
		Author:   "杀虫队队员",
	})
	f.stack = []*fqPage{{kind: fqPageDetail, title: "十日终焉", detail: det}}
	tt.Frame()

	if err := tt.Click("搜改编短剧"); err != nil {
		t.Fatalf("click 搜改编短剧: %v; texts=%q", err, tt.Texts())
	}
	waitFQ(t, a, tt, func() bool {
		top := a.hg.top()
		return a.mode == modeHongguo && top != nil && top.kind == hgPageSearch && top.search.filter == hg.SearchShortPlay && top.search.active().loaded
	}, "hg short play search from fq detail")

	a.switchMode(modeFanqie)
	tt.Frame()
	if err := tt.Click("搜改编漫剧"); err != nil {
		t.Fatalf("click 搜改编漫剧: %v; texts=%q", err, tt.Texts())
	}
	waitFQ(t, a, tt, func() bool {
		top := a.hg.top()
		return a.mode == modeHongguo && top != nil && top.kind == hgPageSearch && top.search.filter == hg.SearchComic && top.search.active().loaded
	}, "hg comic search from fq detail")

	mu.Lock()
	defer mu.Unlock()
	want := []call{
		{query: "十日终焉", filter: hg.SearchShortPlay},
		{query: "十日终焉", filter: hg.SearchComic},
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("hg search calls = %+v, want %+v", calls, want)
	}
}

func TestHubSearchIncludesFanqieResultsAndOpenNative(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/novel/channel/homepage/search/search/v1/" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"has_more": false,
					"ret_data": []map[string]any{
						{"book_id": "7143038691944959011", "title": "十日终焉", "author": "杀虫队队员", "genre": "0"},
					},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	a := newHubApp(t)
	dir := filepath.Join(t.TempDir(), "fq")
	a.newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.Dir = dir
		cfg.DisableOHG = true
		cfg.DisableAppChannel = true
		cfg.WebBaseURL = srv.URL
		cfg.SearchBaseURL = srv.URL
		cfg.HTTPClient = srv.Client()
		cfg.QPS = 100
		cfg.Burst = 100
		return fq.NewService(cfg)
	}
	t.Cleanup(func() { a.fqClose() })

	tt := newTester(a)
	a.openHubSearch("十日")
	for deadline := time.Now().Add(5 * time.Second); len(a.hubUI.pending) > 0; {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting on %v", a.hubUI.pending)
		}
		drainPost(t, a)
	}
	tt.Frame()

	var fqSec *hub.Section
	for i := range a.hubUI.sections {
		if a.hubUI.sections[i].Source == hub.Fanqie {
			fqSec = &a.hubUI.sections[i]
			break
		}
	}
	if fqSec == nil || len(fqSec.Items) != 1 || fqSec.Items[0].ID != "7143038691944959011" || fqSec.Items[0].Title != "十日终焉" {
		t.Fatalf("fanqie section = %+v", fqSec)
	}

	a.hubOpenNative(hub.Fanqie, "十日")
	if a.hubUI.open || a.mode != modeFanqie {
		t.Fatalf("after hubOpenNative: open=%v mode=%v", a.hubUI.open, a.mode)
	}
	if top := a.fq.top(); top == nil || top.kind != fqPageSearch || top.search.query != "十日" {
		t.Fatalf("fq top after hubOpenNative = %+v", top)
	}
}
