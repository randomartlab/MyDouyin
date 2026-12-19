// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/fq"
	"douyin/internal/hg"
)

func TestFQComicShelfSubTabSyncHydrateAndOpen(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"data_list":[],"has_more":false}}`)
		case "/reading/bookapi/bookshelf/video/info/v1/":
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"has_more": false,
					"video_shelf_info": [
						{
							"series_id": "7300000000000001001",
							"series_title": "绝世漫剧",
							"series_cover_url": "https://img.example.com/c1.jpg",
							"content_type": 1004,
							"collect_time": 1764000100,
							"video_data": {
								"series_id": "7300000000000001001",
								"episode_cnt": 48
							}
						}
					]
				}
			}`)
		case "/reading/bookapi/bookshelf/video/list/v1/":
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"video_shelf_info": [
						{
							"series_id": "7300000000000001001",
							"book_type": 2,
							"content_type": 1004,
							"collect_time": 1764000100
						},
						{
							"series_id": "7300000000000001002",
							"book_type": 2,
							"content_type": 1004,
							"collect_time": 1764000200
						}
					]
				}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var batchMu sync.Mutex
	var batchRequests [][]string
	hgSvc := &stubHGService{
		batchFn: func(_ context.Context, ids []string) ([]hg.Series, error) {
			batchMu.Lock()
			batchRequests = append(batchRequests, slices.Clone(ids))
			batchMu.Unlock()
			var out []hg.Series
			for _, id := range ids {
				if id == "7300000000000001002" {
					out = append(out, hg.Series{
						ID:           id,
						Title:        "回填漫剧",
						CoverURL:     "https://img.example.com/c2.jpg",
						Abstract:     "漫剧简介",
						EpisodeCount: 36,
						ContentType:  hg.ContentTypeMotionComic,
					})
				}
			}
			return out, nil
		},
		getSeriesFn: func(_ context.Context, id string) (hg.Series, error) {
			return hg.Series{ID: id, Title: "回填漫剧", EpisodeCount: 36, ContentType: hg.ContentTypeMotionComic}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: id + "-ep1", Index: 1, Title: "第1集"}}, nil
		},
	}

	a, tt := newFQTestApp(t, srv)
	a.newHGService = func(hg.Config) (hg.Service, error) { return hgSvc, nil }
	a.switchMode(modeFanqie)
	tt.Frame()

	// Default tab stays 小说 (empty novel shelf).
	if !tt.HasText("书架还是空的") {
		t.Fatalf("default shelf tab should show novel empty state; texts=%q", tt.Texts())
	}

	// Switch to 漫剧 while logged out -> login prompt + CTA.
	if err := tt.Click("漫剧"); err != nil {
		t.Fatalf("click 漫剧: %v", err)
	}
	tt.Frame()
	if !tt.HasText("登录番茄小说账号后可同步云端漫剧收藏") || !tt.HasText("登录账号") {
		t.Fatalf("expected signed-out comic empty state; texts=%q", tt.Texts())
	}

	// Sign in and sync cloud shelf -> fetches video favorites & hydrates missing metadata.
	f := a.ensureFQ()
	if _, err := f.svc.SetAuthCookieString("sessionid=sess-comic"); err != nil {
		t.Fatal(err)
	}
	f.reloadLocal()
	tt.Frame()
	waitFQ(t, a, tt, func() bool {
		return !f.shelfSync.syncing && !f.shelfSync.lastSyncAt.IsZero() && !f.videoHydrating &&
			tt.HasText("绝世漫剧") && tt.HasText("回填漫剧")
	}, "video shelf sync and hydration")

	batchMu.Lock()
	gotBatches := slices.Clone(batchRequests)
	batchMu.Unlock()
	if len(gotBatches) != 1 || !slices.Equal(gotBatches[0], []string{"7300000000000001002"}) {
		t.Fatalf("GetSeriesBatch calls = %v, want [[7300000000000001002]]", gotBatches)
	}
	for _, want := range []string{"漫剧 (2)", "绝世漫剧", "回填漫剧", "共 48 集", "共 36 集", "去红果观看"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q on comic shelf; texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText("移出书架") || tt.HasText("取消追剧") {
		t.Fatalf("read-only comic shelf must not render delete actions; texts=%q", tt.Texts())
	}

	// Recording Hongguo progress updates card overlay + CTA to 继续观看.
	h := a.ensureHG()
	if err := h.hist.RecordProgress(hg.Series{ID: "7300000000000001001", Title: "绝世漫剧", EpisodeCount: 48}, hg.Episode{ID: "ep5", Index: 5}, 12*time.Second); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("看到第 5 集") || !tt.HasText("继续观看") {
		t.Fatalf("expected Hongguo watch progress on Fanqie comic card; texts=%q", tt.Texts())
	}

	// Clicking card title opens MyHongguo detail page.
	if err := tt.Click("回填漫剧"); err != nil {
		t.Fatalf("click 回填漫剧: %v", err)
	}
	tt.Frame()
	if a.mode != modeHongguo {
		t.Fatalf("mode = %v, want modeHongguo", a.mode)
	}
	top := a.hg.top()
	if top == nil || top.kind != hgPageDetail || top.seriesID != "7300000000000001002" {
		t.Fatalf("hg top page = %+v, want detail for 7300000000000001002", top)
	}
	if top.series.ContentType != hg.ContentTypeMotionComic {
		t.Fatalf("detail ContentType = %d, want %d", top.series.ContentType, hg.ContentTypeMotionComic)
	}

	// Switch back to MyFanqie and click 继续观看 -> opens MyHongguo player directly.
	a.switchMode(modeFanqie)
	tt.Frame()
	if err := tt.Click("继续观看"); err != nil {
		t.Fatalf("click 继续观看: %v", err)
	}
	tt.Frame()
	if a.mode != modeHongguo {
		t.Fatalf("mode after 继续观看 = %v, want modeHongguo", a.mode)
	}
	if top := a.hg.top(); top == nil || top.kind != hgPagePlayer || a.hg.player == nil || a.hg.player.series.ID != "7300000000000001001" {
		t.Fatalf("hg top after 继续观看 = %+v player=%+v, want player for 7300000000000001001", top, a.hg.player)
	}
	a.hgStopPlayer()

	// Switch back to MyFanqie and click 去红果看漫剧 -> jumps to Hongguo Discover 漫剧.
	a.switchMode(modeFanqie)
	tt.Frame()
	if err := tt.Click("去红果看漫剧"); err != nil {
		t.Fatalf("click 去红果看漫剧: %v", err)
	}
	tt.Frame()
	if a.mode != modeHongguo || a.hg.root != hgRootDiscover || a.hg.discChannel != "漫剧" {
		t.Fatalf("after 去红果看漫剧: mode=%v root=%v channel=%q", a.mode, a.hg.root, a.hg.discChannel)
	}
}

func TestFQComicHGTrackMergeBadgesFilterAddAndRefresh(t *testing.T) {
	var syncCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			syncCount.Add(1)
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"data_list":[],"has_more":false}}`)
		case "/reading/bookapi/bookshelf/video/info/v1/":
			if syncCount.Load() <= 1 {
				_, _ = io.WriteString(w, `{
					"code": 0,
					"message": "SUCCESS",
					"data": {
						"has_more": false,
						"video_shelf_info": [
							{
								"series_id": "7300000000000002002",
								"series_title": "两端共有漫剧",
								"series_cover_url": "https://img.example.com/shared.jpg",
								"content_type": 1004,
								"collect_time": 1764000200,
								"video_data": {"series_id": "7300000000000002002", "episode_cnt": 30}
							},
							{
								"series_id": "7300000000000002003",
								"series_title": "番茄独有漫剧",
								"series_cover_url": "https://img.example.com/fqonly.jpg",
								"content_type": 1004,
								"collect_time": 1764000300,
								"video_data": {"series_id": "7300000000000002003", "episode_cnt": 50}
							}
						]
					}
				}`)
				return
			}
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"has_more": false,
					"video_shelf_info": [
						{
							"series_id": "7300000000000002002",
							"series_title": "两端共有漫剧",
							"series_cover_url": "https://img.example.com/shared.jpg",
							"content_type": 1004,
							"collect_time": 1764000200,
							"video_data": {"series_id": "7300000000000002002", "episode_cnt": 30}
						},
						{
							"series_id": "7300000000000002003",
							"series_title": "番茄独有漫剧",
							"series_cover_url": "https://img.example.com/fqonly.jpg",
							"content_type": 1004,
							"collect_time": 1764000300,
							"video_data": {"series_id": "7300000000000002003", "episode_cnt": 50}
						},
						{
							"series_id": "7300000000000002004",
							"series_title": "刷新后新漫剧",
							"series_cover_url": "https://img.example.com/new.jpg",
							"content_type": 1004,
							"collect_time": 1764000400,
							"video_data": {"series_id": "7300000000000002004", "episode_cnt": 12}
						}
					]
				}
			}`)
		case "/reading/bookapi/bookshelf/video/list/v1/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"video_shelf_info":[]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	hgSvc := &stubHGService{}
	a, tt := newFQTestApp(t, srv)
	a.newHGService = func(hg.Config) (hg.Service, error) { return hgSvc, nil }

	// Sign in Fanqie and sync cloud video favorites.
	f := a.ensureFQ()
	clock := time.Date(2026, 12, 11, 10, 0, 0, 0, time.Local)
	f.shelfSync.now = func() time.Time { return clock }
	if _, err := f.svc.SetAuthCookieString("sessionid=sess-merge"); err != nil {
		t.Fatal(err)
	}
	f.reloadLocal()
	a.fqSyncCloudShelf(true)
	waitFQ(t, a, tt, func() bool { return !f.shelfSync.syncing && len(f.videoFavs) == 2 }, "initial Fanqie video sync")

	// Add Hongguo favorites: one HG-only, one overlapping with Fanqie (and finished).
	h := a.ensureHG()
	if _, err := h.hist.ToggleFavorite(hg.Series{ID: "7300000000000002001", Title: "红果独有剧", EpisodeCount: 20}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.hist.ToggleFavorite(hg.Series{ID: "7300000000000002002", Title: "两端共有漫剧", EpisodeCount: 30}); err != nil {
		t.Fatal(err)
	}
	if err := h.hist.RecordProgress(hg.Series{ID: "7300000000000002002", Title: "两端共有漫剧", EpisodeCount: 30}, hg.Episode{ID: "ep30", Index: 30}, time.Minute); err != nil {
		t.Fatal(err)
	}
	h.updates.byID = map[string]hgTrackSnapshot{
		"7300000000000002001": {SeenEpisodes: 19, LatestEpisodes: 20},
		"7300000000000002002": {NewSeasonID: "next"},
	}
	h.trackRev++

	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	for _, want := range []string{
		"我的追剧 (3)", "全部 (3)", "未看完 (2)", "已看完 (1)", "有更新 (2)",
		"红果 (2)", "番茄 (2)",
		"红果独有剧", "两端共有漫剧", "番茄独有漫剧",
		"红果", "两端", "番茄",
		"刷新",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in merged 我的追剧; texts=%q", want, tt.Texts())
		}
	}

	// Filter to 番茄 (2): hides 红果独有剧 and recalculates watch filter counts.
	if err := tt.Click("番茄 (2)"); err != nil {
		t.Fatalf("click 番茄 (2): %v", err)
	}
	tt.Frame()
	if tt.HasText("红果独有剧") {
		t.Fatalf("红果独有剧 should be filtered out under 番茄; texts=%q", tt.Texts())
	}
	for _, want := range []string{"两端共有漫剧", "番茄独有漫剧", "未看完 (1)", "已看完 (1)", "有更新 (1)"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q under 番茄 filter; texts=%q", want, tt.Texts())
		}
	}

	// Narrow to 未看完 (1) so only Fanqie-only 番茄独有漫剧 is shown.
	if err := tt.Click("未看完 (1)"); err != nil {
		t.Fatalf("click 未看完 (1): %v", err)
	}
	tt.Frame()
	if !tt.HasText("番茄独有漫剧") || tt.HasText("两端共有漫剧") {
		t.Fatalf("expected only 番茄独有漫剧; texts=%q", tt.Texts())
	}
	if !tt.HasText("加入红果追剧") {
		t.Fatalf("Fanqie-only card must offer 加入红果追剧; texts=%q", tt.Texts())
	}
	for _, forbidden := range []string{"取消追剧", "仅本机", "同步到账号"} {
		if tt.HasText(forbidden) {
			t.Fatalf("Fanqie-only card must hide %q; texts=%q", forbidden, tt.Texts())
		}
	}

	// Clicking 加入红果追剧 promotes it into Hongguo favorites -> badge turns 两端.
	if err := tt.Click("加入红果追剧"); err != nil {
		t.Fatalf("click 加入红果追剧: %v", err)
	}
	tt.Frame()
	if !h.hist.IsFavorited("7300000000000002003") {
		t.Fatal("7300000000000002003 should now be favorited in Hongguo")
	}
	if !tt.HasText("两端") || !tt.HasText("红果 (3)") || tt.HasText("加入红果追剧") || !tt.HasText("取消追剧") {
		t.Fatalf("expected 番茄独有漫剧 to become 两端 after 加入红果追剧; texts=%q", tt.Texts())
	}

	// Switch back to 全部 (3) source and 全部 watch filter, then click 刷新 -> triggers Fanqie sync!
	if err := tt.Click("全部 (3)"); err != nil {
		t.Fatalf("click 全部 (3): %v", err)
	}
	tt.Frame()
	if err := tt.Click("全部 (3)"); err != nil {
		t.Fatalf("click watch 全部 (3): %v", err)
	}
	tt.Frame()
	if err := tt.Click("刷新"); err != nil {
		t.Fatalf("click 刷新: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		return !f.shelfSync.syncing && syncCount.Load() >= 2 && tt.HasText("刷新后新漫剧")
	}, "manual refresh triggers Fanqie sync")
	if !tt.HasText("我的追剧 (4)") {
		t.Fatalf("expected updated merged total 我的追剧 (4); texts=%q", tt.Texts())
	}
}

func TestFQComicHGTrackWaterfallAndMultiSeasonRender(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"data_list":[],"has_more":false}}`)
		case "/reading/bookapi/bookshelf/video/info/v1/":
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"has_more": false,
					"video_shelf_info": [
						{
							"series_id": "7300000000000003002",
							"series_title": "星穹异闻第二季",
							"series_cover_url": "https://img.example.com/s2.jpg",
							"content_type": 1004,
							"collect_time": 1764000500,
							"video_data": {"series_id": "7300000000000003002", "episode_cnt": 24}
						},
						{
							"series_id": "7300000000000003003",
							"series_title": "单季番茄漫剧",
							"series_cover_url": "https://img.example.com/single.jpg",
							"content_type": 1004,
							"collect_time": 1764000400,
							"video_data": {"series_id": "7300000000000003003", "episode_cnt": 16}
						}
					]
				}
			}`)
		case "/reading/bookapi/bookshelf/video/list/v1/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"video_shelf_info":[]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	a.newHGService = func(hg.Config) (hg.Service, error) { return &stubHGService{}, nil }

	f := a.ensureFQ()
	if _, err := f.svc.SetAuthCookieString("sessionid=sess-wf"); err != nil {
		t.Fatal(err)
	}
	f.reloadLocal()
	a.fqSyncCloudShelf(true)
	waitFQ(t, a, tt, func() bool { return !f.shelfSync.syncing && len(f.videoFavs) == 2 }, "sync multi-season Fanqie favs")

	h := a.ensureHG()
	if _, err := h.hist.ToggleFavorite(hg.Series{ID: "7300000000000003001", Title: "星穹异闻第一季", EpisodeCount: 20}); err != nil {
		t.Fatal(err)
	}
	h.trackRev++

	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	// List view: multi-season group combines HG season 1 + FQ season 2 under 两端.
	if !tt.HasText("星穹异闻") || !tt.HasText("共 2 季") || !tt.HasText("两端") || !tt.HasText("单季番茄漫剧") {
		t.Fatalf("expected multi-season group and single card in list view; texts=%q", tt.Texts())
	}
	if err := tt.Click("展开 2 季"); err != nil {
		t.Fatalf("click 展开 2 季: %v", err)
	}
	tt.Frame()
	if !tt.HasText("星穹异闻第一季") || !tt.HasText("星穹异闻第二季") || !tt.HasText("加入红果追剧") {
		t.Fatalf("expected expanded multi-season sub-rows with 加入红果追剧; texts=%q", tt.Texts())
	}

	// Waterfall view renders both expanded multi-season card and single Fanqie card cleanly.
	a.setHGTrackWaterfall(true)
	tt.Frame()
	for _, want := range []string{"星穹异闻", "星穹异闻第一季", "星穹异闻第二季", "单季番茄漫剧", "两端", "番茄", "加入红果追剧"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in waterfall view; texts=%q", want, tt.Texts())
		}
	}

	// Clicking 加入红果追剧 on the single Fanqie card in waterfall view works.
	if err := tt.Click("加入红果追剧"); err != nil {
		t.Fatalf("click 加入红果追剧 in waterfall: %v", err)
	}
	tt.Frame()
	if !h.hist.IsFavorited("7300000000000003003") && !h.hist.IsFavorited("7300000000000003002") {
		t.Fatal("expected clicking 加入红果追剧 in waterfall view to add one Fanqie-only series to Hongguo")
	}
}

func TestFQComicHGTrackLazyDiscoverySkipsMissingFanqieDir(t *testing.T) {
	dir := t.TempDir()
	a := withRoots(&app{
		settingsFile: filepath.Join(dir, "settings.json"),
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 64),
		newHGService: func(hg.Config) (hg.Service, error) { return &stubHGService{}, nil },
		newFQService: func(fq.Config) (*fq.Service, error) {
			t.Fatal("newFQService must not be called when fanqie directory does not exist on disk")
			return nil, nil
		},
	})
	tt := newTester(a)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	if a.fq != nil {
		t.Fatal("a.fq should stay nil for pure-Hongguo session with no fanqie directory")
	}
}
