package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/hub"
	"douyin/internal/live/livehub"
	"douyin/internal/rr"
	"douyin/internal/tiktok"
	"douyin/internal/tvbox"
	"douyin/internal/xm"
	"douyin/internal/yt"

	"github.com/egoist/mygo/ui"
)

// stubOfflineServices fills nil mode-service factories with offline test fakes
// so tests switching modes or running Hub search do not hit live servers.
func stubOfflineServices(a *app) {
	if a.newHGService == nil {
		a.newHGService = func(hg.Config) (hg.Service, error) { return &fakeHGService{}, nil }
	}
	if a.newBiliService == nil {
		a.newBiliService = func(bili.Config) bili.Service { return &stubBiliService{} }
	}
	if a.newYTService == nil {
		a.newYTService = func(yt.Config) yt.Service { return &stubYTService{} }
	}
	if a.newRRService == nil {
		a.newRRService = func(rr.Config) rr.Service { return &stubRRService{} }
	}
	if a.newTVService == nil {
		a.newTVService = func(tvbox.Config) tvbox.Service { return &fakeTVService{} }
	}
	if a.newFQService == nil {
		a.newFQService = newOfflineFQService
	}
	if a.newXMService == nil {
		a.newXMService = func(xm.Config) xm.Service { return newFakeXMService() }
	}
	if a.newLiveService == nil {
		a.newLiveService = func(livehub.Config, *livehub.Hub) liveService { return newStubLiveBackend() }
	}
}

func newHubApp(t *testing.T) *app {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	a.openHubLog()
	a.posted = make(chan func(), 64)
	stubOfflineServices(a)
	registerFakeDPPlugin(a)
	tt, err := tiktok.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetProxy("http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	a.tt = tt
	t.Cleanup(func() {
		a.settingsSave.cancel()
		if a.hub != nil {
			_ = a.hub.Flush()
		}
	})
	return a
}

// drainPost runs what a worker posted, so a test sees what the window would.
func drainPost(t *testing.T, a *app) {
	t.Helper()
	select {
	case fn := <-a.posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("nothing posted back")
	}
}

// The dock's 历史 opens the merged timeline: the local log first, then what
// the ready modes' own histories answer.
func TestHubHistoryPanel(t *testing.T) {
	a := newHubApp(t)
	a.hub.Record(hub.Item{Source: hub.Douyin, ID: "v1", Title: "抖音看过的视频", Author: "阿三"})
	a.hub.Record(hub.Item{Source: hub.Hongguo, ID: "s1", Title: "红果看过的短剧", Episode: 3, Progress: 10 * time.Second})
	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.hubUI.open || a.hubUI.mode != hubPanelHistory {
		t.Fatal("历史 did not open the panel")
	}
	drainPost(t, a)
	tt.Frame()
	if got := a.hubUI.items; len(got) != 2 {
		t.Fatalf("timeline = %+v", got)
	}
	if !tt.HasText("抖音看过的视频") || !tt.HasText("红果看过的短剧") {
		t.Fatalf("panel texts = %q", tt.Texts())
	}
	// The 红果 chip narrows the timeline to that source alone.
	if err := tt.Click("红果"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.hubUI.filter != hub.Hongguo {
		t.Fatalf("filter = %q", a.hubUI.filter)
	}
	if tt.HasText("抖音看过的视频") || !tt.HasText("红果看过的短剧") {
		t.Fatalf("filtered texts = %q", tt.Texts())
	}
}

func TestHubHongguoMobileHistoryResumesFromAnotherMode(t *testing.T) {
	p := hg.CloudProgress{
		Series:    hg.Series{ID: "7201", Title: "手机追剧", CoverURL: "https://img.example/7201"},
		EpisodeID: "ep-2", EpisodeIndex: 2, Position: 27 * time.Second,
		Duration: 90 * time.Second, UpdatedAt: time.Now().Add(-time.Hour),
	}
	acct := &desktopRetryAccount{fakeHGAccount: fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, hist: []hg.CloudProgress{p}}}
	svc := &playerStubHGService{resolveFn: func(_ context.Context, id string) (hg.Playback, error) {
		return hg.Playback{EpisodeID: id, Duration: p.Duration, ExpiresAt: time.Now().Add(time.Hour),
			Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + id + ".mp4", Height: 720}}}, nil
	}}
	svc.episodesFn = func(context.Context, string) ([]hg.Episode, error) {
		return []hg.Episode{{ID: "ep-1", Index: 1}, {ID: "ep-2", Index: 2}}, nil
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, p.Duration)
	a.openHubLog()
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	if err := os.WriteFile(filepath.Join(a.hgDir(), "hongguo-session.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "global history", func() bool { return !a.hubUI.loading })
	rows := a.hubUI.items
	if len(rows) != 1 || rows[0].Source != hub.Hongguo || rows[0].ID != p.Series.ID || rows[0].Title != p.Series.Title || rows[0].Cover != p.Series.CoverURL || rows[0].Episode != 2 || rows[0].Progress != p.Position || rows[0].Duration != p.Duration || !rows[0].WatchedAt.Equal(p.UpdatedAt) {
		t.Fatalf("mobile history = %+v", rows)
	}
	if !tt.HasText("手机追剧") || !tt.HasText("红果 · 第 2 集") || !tt.HasText("看到 00:27 / 01:30") {
		t.Fatalf("rendered timeline = %q", tt.Texts())
	}
	if acct.histReads.Load() != 1 || len(a.hub.Recent(0)) != 0 || len(a.hg.hist.Recent()) != 0 {
		t.Fatal("expected one account read and no local watch records")
	}
	if err := tt.Click("手机追剧"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "Hongguo playback", func() bool { return a.hgPlaying() && a.hg.player.pl.vp != nil })
	hp := a.hg.player
	pos := hp.pl.vp.(*fakeHGVideoPlayer).Position()
	if hp.series.ID != p.Series.ID || hp.epIdx != 1 || pos != p.Position {
		t.Fatalf("resumed %s episode %d at %v", hp.series.ID, hp.epIdx+1, pos)
	}
}

func TestHubHongguoCachedHistoryAndRefresh(t *testing.T) {
	a := newHubApp(t)
	acct := &desktopRetryAccount{fakeHGAccount: fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}}}
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	p := hg.CloudProgress{Series: hg.Series{ID: "7202", Title: "离线缓存"}, EpisodeIndex: 3, UpdatedAt: time.Now().Add(-time.Hour)}
	a.hgSaveCloudHistoryCache("1", []hg.CloudProgress{p})
	acct.histErr.Store(true)
	a.openHubHistory()
	drain(t, a, func() bool { return !a.hubUI.loading })
	if got := a.hubUI.items; len(got) != 1 || got[0].ID != p.Series.ID {
		t.Fatalf("offline history = %+v", got)
	}
	acct.histErr.Store(false)
	p.Position, p.UpdatedAt = 10*time.Second, time.Now().Add(-time.Minute)
	acct.hist = []hg.CloudProgress{p}
	a.refreshHubHistory()
	drain(t, a, func() bool { return !a.hubUI.loading })
	if got := a.hubUI.items; len(got) != 1 || got[0].Progress != p.Position || a.hg.auth.histBy[p.Series.ID].Position != p.Position {
		t.Fatalf("refreshed history = %+v", got)
	}
	a.forgetHubItem(a.hubUI.items[0])
	a.refreshHubHistory()
	drain(t, a, func() bool { return !a.hubUI.loading })
	if len(a.hubUI.items) != 0 {
		t.Fatalf("deleted item returned: %+v", a.hubUI.items)
	}
}

func TestHubHongguoNewerPhoneProgressAndRemoval(t *testing.T) {
	a := newHubApp(t)
	local := hg.CloudProgress{Series: hg.Series{ID: "7203", Title: "跨端续看"}, EpisodeID: "e4", EpisodeIndex: 4,
		Position: 55 * time.Second, Duration: 90 * time.Second, UpdatedAt: time.Now().Add(-time.Hour)}
	phone := local
	phone.Series.CoverURL = "https://img.example/7203"
	// Watched there last but not as far: it does not take the series back (#1026).
	phone.Position, phone.UpdatedAt = 15*time.Second, time.Now().Add(-time.Minute)
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, hist: []hg.CloudProgress{phone}}
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	h := a.ensureHG()
	h.hist.MergeCloudHistory([]hg.CloudProgress{local})
	t.Cleanup(func() { _ = h.hist.Flush() })
	a.hub.Record(hgHubItem(h.hist.Recent()[0]))
	a.openHubHistory()
	drain(t, a, func() bool { return !a.hubUI.loading })
	if got := a.hubUI.items; len(got) != 1 || got[0].Progress != local.Position || !got[0].WatchedAt.Equal(phone.UpdatedAt) || got[0].Cover != phone.Series.CoverURL {
		t.Fatalf("phone's newer, earlier record took the desktop back: %+v", got)
	}
	a.hgRemoveHistory(local.Series.ID, true)
	if len(a.hubUI.items) != 0 {
		t.Fatal("removed series still visible in the open panel")
	}
	a.refreshHubHistory()
	drain(t, a, func() bool { return !a.hubUI.loading })
	if len(a.hubUI.items) != 0 {
		t.Fatalf("hidden phone record resurfaced: %+v", a.hubUI.items)
	}
	acct.hist[0].UpdatedAt = time.Now().Add(time.Minute)
	acct.hist[0].EpisodeIndex = 5
	a.refreshHubHistory()
	drain(t, a, func() bool { return !a.hubUI.loading })
	if got := a.hubUI.items; len(got) != 1 || got[0].Episode != 5 {
		t.Fatalf("new phone watch stayed hidden: %+v", got)
	}
}

func TestHubHongguoAccountChangeDiscardsLateHistory(t *testing.T) {
	a := newHubApp(t)
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, hist: []hg.CloudProgress{
		{Series: hg.Series{ID: "old"}, EpisodeIndex: 1, UpdatedAt: time.Now()},
	}}
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.ensureHG()
	a.openHubHistory()
	drain(t, a, func() bool { return !a.hubUI.loading })
	if got := a.hubUI.items; len(got) != 1 || got[0].ID != "old" {
		t.Fatalf("initial history = %+v", got)
	}
	// Hold the old panel's completed result until after the account changes.
	a.refreshHubHistory()
	drainPost(t, a)
	var late func()
	select {
	case late = <-a.posted:
	case <-time.After(5 * time.Second):
		t.Fatal("no history result")
	}
	rev := a.hubRev
	acct.account = hg.Account{BizUserID: "2"}
	acct.hist[0].Series.ID = "new"
	a.hgOnLoginSuccess(acct.account)
	late()
	if a.hubRev == rev || len(a.hubUI.items) != 0 {
		t.Fatalf("old account leaked on switch: %+v", a.hubUI.items)
	}
	drain(t, a, func() bool { return !a.hubUI.loading })
	if got := a.hubUI.items; len(got) != 1 || got[0].ID != "new" {
		t.Fatalf("switched history = %+v", got)
	}
	rev = a.hubRev
	a.refreshHubHistory()
	a.hgLogout()
	drain(t, a, func() bool { return !a.hubUI.loading })
	if a.hubRev == rev || len(a.hubUI.items) != 0 || len(a.hg.auth.hist) != 0 {
		t.Fatalf("history leaked after logout: %+v", a.hubUI.items)
	}
}

// 清空 in the panel's head asks once, then empties the timeline: only the
// chosen chip's source while one is chosen.
func TestHubHistoryClear(t *testing.T) {
	a := newHubApp(t)
	a.hub.Record(hub.Item{Source: hub.Douyin, ID: "v1", Title: "抖音看过的视频"})
	a.hub.Record(hub.Item{Source: hub.Hongguo, ID: "s1", Title: "红果看过的短剧"})
	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	drainPost(t, a)
	tt.Frame()
	clear := func(label string) {
		t.Helper()
		if err := tt.Click("清空观看历史"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v; texts = %q", err, tt.Texts())
		}
		tt.Frame()
	}
	if err := tt.Click("红果"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	clear("确认清空")
	if tt.HasText("红果看过的短剧") || len(a.hub.Recent(0)) != 1 {
		t.Fatalf("after clearing 红果: texts = %q", tt.Texts())
	}
	if err := tt.Click("全部"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("抖音看过的视频") {
		t.Fatalf("抖音 went with 红果: %q", tt.Texts())
	}
	clear("确认清空")
	if tt.HasText("抖音看过的视频") || len(a.hub.Recent(0)) != 0 {
		t.Fatalf("after clearing all: texts = %q", tt.Texts())
	}
}

func TestHubDouyinHistoryAutoNext(t *testing.T) {
	a := newHubApp(t)
	a.autoNext = true
	a.c, _ = fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("aweme_id")
		fmt.Fprintf(w, `{"status_code":0,"aweme_detail":{"aweme_id":%q,"desc":%q,"video":{"play_addr":{"url_list":["https://127.0.0.1:1/aweme/v1/play/?id=%s"]}}}}`, id, "视频"+id, id)
	})
	a.hubUI = hubUIState{open: true, items: []hub.Item{
		{Source: hub.Douyin, ID: "3", Title: "第三集"},
		{Source: hub.Bili, ID: "bv"},
		{Source: hub.Douyin, ID: "live:3", Live: true},
		{Source: hub.Douyin, ID: "2", Title: "从这里开始"},
		{Source: hub.Douyin, ID: "1", Title: "第一集"},
	}}
	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("从这里开始"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	drain(t, a, func() bool {
		return a.toast != "" || len(a.pages) > 1 && a.cur().list[a.cur().idx].v.Desc == "视频2"
	})
	if a.toast != "" {
		t.Fatal(a.toast)
	}
	p := a.cur()
	s := p.list[p.idx]
	a.release(s)
	ready(t, s)
	defer a.back()
	s.lastAt = 30 * time.Second
	tt.Frame()
	drain(t, a, func() bool { return p.list[p.idx] != s && p.list[p.idx].resolve == nil })
	if got := p.list[p.idx].v.ID; got != "3" || a.hasAutoNext(p) {
		t.Fatalf("after first loop playing %q, want newest Douyin video 3 and no further autoplay", got)
	}
	a.stepVideo(p, 1, time.Now())
	if got := p.list[p.idx].v.ID; got != "2" {
		t.Fatalf("manual down moved to %q, want 2", got)
	}
}

// A short video on the timeline is read again by id before it plays: the
// timeline keeps no play address, so the page opened carries the one the site
// gives now, not the bare record.
func TestHubOpenItemFetchesPlayAddress(t *testing.T) {
	a := newHubApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/item/detail/" && r.URL.Query().Get("itemId") == "v9" {
			_, _ = w.Write([]byte(`{"statusCode":0,"itemInfo":{"itemStruct":{"id":"v9","desc":"看过","author":{"nickname":"阿四","secUid":"MS4w_a"},"video":{"playAddr":"https://v16.tiktokcdn.com/v9.mp4","duration":10}}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	tt, err := tiktok.New() // without newHubApp's dead proxy, which this server is behind too
	if err != nil {
		t.Fatal(err)
	}
	tt.SetBaseURLForTest(srv.URL)
	a.tt = tt
	a.mode = modeTikTok // this test app has no TikTok pages to switch to
	a.hubUI.open = true
	a.hubOpenItem(hub.Item{Source: hub.TikTok, ID: "v9", Title: "看过", Author: "阿四"})
	if a.hubUI.open {
		t.Fatal("panel stayed open")
	}
	drainPost(t, a)
	top := a.cur()
	if top == nil || len(top.list) != 1 || top.list[0].v.ID != "v9" || top.list[0].v.PlayURL == "" {
		t.Fatalf("page = %+v", top)
	}
}

// Watching keeps being told to the site when signed in, and lands on the
// cross-mode timeline either way.
func TestMarkWatchedRecordsWithoutLogin(t *testing.T) {
	a := newHubApp(t)
	a.markWatched(dy.Video{ID: "x1", Desc: "带字", Author: "作者", AuthorUID: "9", Cover: "c"})
	got := a.hub.Recent(0)
	if len(got) != 1 {
		t.Fatalf("timeline = %+v", got)
	}
	it := got[0]
	if it.Source != hub.Douyin || it.ID != "x1" || it.Title != "带字" || it.UID != "9" || it.Cover != "c" {
		t.Fatalf("recorded = %+v", it)
	}
	if len(a.watched) != 0 {
		t.Fatalf("signed out, queued to tell: %+v", a.watched)
	}
}

// The search box's dropdown carries the searches every mode shares, and the
// search itself puts its word in that list.
func TestSearchRecordsAndShowsRecent(t *testing.T) {
	a := newHubApp(t)
	a.hub.RecordSearch("短剧", hub.Hongguo)
	tt := newTester(a)
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("短剧")
	tt.Frame()
	// With the box focused and a word typed, the dropdown offers all sources.
	if err := tt.Click("在所有来源中搜索"); err != nil {
		t.Fatalf("dropdown: %v, texts %q", err, tt.Texts())
	}
	tt.Frame()
	if !a.hubUI.open || a.hubUI.mode != hubPanelSearch || a.hubUI.query != "短剧" {
		t.Fatalf("panel = %+v", a.hubUI)
	}
}

func TestHubSearchReachesModesNeverEntered(t *testing.T) {
	a := newHubApp(t)
	a.newBiliService = func(bili.Config) bili.Service {
		return &stubBiliService{searchFn: func(context.Context, string, int) ([]bili.Video, bool, error) {
			return []bili.Video{{BVID: "BV1cat", Title: "B站的猫"}}, false, nil
		}}
	}
	a.newYTService = func(yt.Config) yt.Service {
		return &stubYTService{searchFn: func(context.Context, string, string) (yt.FeedPage, error) {
			return yt.FeedPage{Items: []yt.Video{{ID: "ytcat", Title: "YouTube 的猫"}}}, nil
		}}
	}
	a.newRRService = func(rr.Config) rr.Service {
		return &stubRRService{searchFn: func(context.Context, string, string, int) (rr.Page[rr.Drama], error) {
			return rr.Page[rr.Drama]{Items: []rr.Drama{{ID: "rrcat", Title: "人人视频的猫"}}}, nil
		}}
	}
	tt := newTester(a)
	a.openHubSearch("猫")
	for deadline := time.Now().Add(10 * time.Second); len(a.hubUI.pending) > 0; {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting on %v", a.hubUI.pending)
		}
		drainPost(t, a)
	}
	tt.Frame()
	if !tt.HasText("B站的猫") || !tt.HasText("YouTube 的猫") || !tt.HasText("人人视频的猫") {
		t.Fatalf("texts = %q", tt.Texts())
	}
	if !tt.HasText("红果") || !tt.HasText("TikTok") || !tt.HasText("人人视频") {
		t.Fatalf("a source went missing: %q", tt.Texts())
	}
}

// With nothing typed the dropdown lists the recent searches instead of hot
// words, and picking one searches it.
func TestRecentSearchRowsAppearWhenEmpty(t *testing.T) {
	a := newHubApp(t)
	a.hub.RecordSearch("猫猫", hub.Douyin)
	tt := newTester(a)
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("搜索历史") || !tt.HasText("猫猫") {
		t.Fatalf("texts = %q", tt.Texts())
	}
}

// The search box is one text across the modes: what was typed in Douyin is
// what B站's box searches after switching.
func TestSearchTextFollowsModeSwitch(t *testing.T) {
	a := newHubApp(t)
	tt := newTester(a)
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("猫猫")
	tt.Frame()
	a.switchMode(modeBili)
	tt.Frame()
	if err := tt.Click("搜索"); err != nil {
		t.Fatalf("B站 box: %v", err)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := a.hub.Searches(1); len(got) != 1 || got[0].Text != "猫猫" || got[0].Source != hub.Bili {
		t.Fatalf("B站 searched %+v", got)
	}
}

// A recent search can be forgotten one by one, or all at once, and the
// dropdown stays open while doing so.
func TestForgetRecentSearches(t *testing.T) {
	a := newHubApp(t)
	a.hub.RecordSearch("猫猫", hub.Douyin)
	a.hub.RecordSearch("狗狗", hub.Bili)
	tt := newTester(a)
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除 猫猫"); err != nil {
		t.Fatalf("×: %v, texts %q", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("猫猫") || !tt.HasText("狗狗") {
		t.Fatalf("after ×: %q", tt.Texts())
	}
	if err := tt.Click("清空搜索历史"); err != nil {
		t.Fatalf("清空: %v", err)
	}
	tt.Frame()
	if len(a.hub.Searches(0)) != 0 || tt.HasText("搜索历史") {
		t.Fatalf("after 清空: %+v %q", a.hub.Searches(0), tt.Texts())
	}
}

// Every mode's dock carries the same 历史 entry: MyBili's opens the shared
// panel over Bilibili's own pages, and Escape puts it away.
func TestBiliDockOpensHubHistory(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{recommendFn: func(context.Context, int) ([]bili.Video, error) {
		return []bili.Video{{AID: 1, BVID: "BV1aa411c7m1", CID: 11, Title: "B站推荐视频"}}, nil
	}}
	a, tt, _ := newBiliTestApp(t, svc)
	a.openHubLog()
	a.switchMode(modeBili)
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("dock 历史: %v, texts %q", err, tt.Texts())
	}
	tt.Frame()
	if !a.hubUI.open || a.mode != modeBili {
		t.Fatalf("panel = %+v in mode %v", a.hubUI, a.mode)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.hubUI.open {
		t.Fatal("Escape left the panel open")
	}
}

// 继续观看 filters the history timeline to items with resumable mid-playback
// progress, and combines cleanly with the per-source chips.
func TestHubContinueWatchingFilter(t *testing.T) {
	a := newHubApp(t)
	a.hub.Record(hub.Item{Source: hub.Douyin, ID: "d1", Title: "抖音无进度"})
	a.hub.Record(hub.Item{Source: hub.Hongguo, ID: "h1", Title: "红果未看完", Episode: 2, Progress: 12 * time.Second})
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "b1", Title: "B站看一半", Progress: 45 * time.Second, Duration: 5 * time.Minute})
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "b2", Title: "B站已看完", Progress: 4*time.Minute + 58*time.Second, Duration: 5 * time.Minute})
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "b3", Title: "B站直播", Live: true, Progress: 30 * time.Second})

	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	drainPost(t, a)
	tt.Frame()

	// Toggle 继续观看 on: only unfinished items appear.
	if err := tt.Click("继续观看"); err != nil {
		t.Fatalf("click 继续观看: %v, texts = %q", err, tt.Texts())
	}
	tt.Frame()
	if !a.hubUI.unfinished {
		t.Fatal("unfinished filter not enabled")
	}
	if !tt.HasText("红果未看完") || !tt.HasText("B站看一半") {
		t.Fatalf("unfinished items missing: %q", tt.Texts())
	}
	if tt.HasText("抖音无进度") || tt.HasText("B站已看完") || tt.HasText("B站直播") {
		t.Fatalf("finished/non-resumable items leaked: %q", tt.Texts())
	}

	// Combine with B站 chip: only B站看一半 remains.
	if err := tt.Click("B站"); err != nil {
		t.Fatalf("click B站: %v, texts = %q", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("B站看一半") || tt.HasText("红果未看完") {
		t.Fatalf("B站 + 继续观看 = %q", tt.Texts())
	}

	// Switching to a source with no unfinished items shows the unfinished empty state.
	a.hubUI.filter = hub.Douyin
	tt.Frame()
	if !tt.HasText("没有未看完的记录") {
		t.Fatalf("expected unfinished empty state, got %q", tt.Texts())
	}

	// Toggle 继续观看 back off: 抖音无进度 reappears.
	if err := tt.Click("继续观看"); err != nil {
		t.Fatalf("toggle off 继续观看: %v", err)
	}
	tt.Frame()
	if a.hubUI.unfinished || !tt.HasText("抖音无进度") {
		t.Fatalf("after toggle off: unfinished=%v texts=%q", a.hubUI.unfinished, tt.Texts())
	}
}

// Each watch history row can be deleted individually without opening it or
// affecting other entries.
func TestHubForgetSingleItem(t *testing.T) {
	a := newHubApp(t)
	a.hub.Record(hub.Item{Source: hub.Douyin, ID: "v1", Title: "要删除的视频"})
	a.hub.Record(hub.Item{Source: hub.Hongguo, ID: "s1", Title: "保留的短剧", Progress: 15 * time.Second})

	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	drainPost(t, a)
	tt.Frame()

	if err := tt.Click("删除 要删除的视频"); err != nil {
		t.Fatalf("click row ×: %v, texts = %q", err, tt.Texts())
	}
	tt.Frame()

	if !a.hubUI.open {
		t.Fatal("deleting an item should not close the panel or open the video")
	}
	if tt.HasText("要删除的视频") || !tt.HasText("保留的短剧") {
		t.Fatalf("after single delete: texts = %q", tt.Texts())
	}
	if got := a.hub.Recent(0); len(got) != 1 || got[0].ID != "s1" {
		t.Fatalf("local log after single delete = %+v", got)
	}
	// Server copy of the forgotten item is hidden by the tombstone.
	if vis := a.hub.Visible([]hub.Item{{Source: hub.Douyin, ID: "v1"}}); len(vis) != 0 {
		t.Fatalf("server copy not hidden: %+v", vis)
	}
}

// Deleting a paused YouTube video from Hub history, closing the panel, and
// reopening it must not resurrect the deleted item; resuming playback and
// advancing progress brings it back.
func TestHubForgetPausedYouTubeDoesNotResurrectOnReopen(t *testing.T) {
	a := newHubApp(t)
	a.switchMode(modeYouTube)
	fp := &fakeHGVideoPlayer{playing: true, pos: 30 * time.Second, dur: 5 * time.Minute}
	a.yt.player = &ytPlayer{
		video: yt.Video{ID: "yt1", Title: "暂停中的视频", Author: "作者", DurationSec: 300},
		pl:    players{vp: fp},
	}

	// Pause playback: this checkpoints the video at 30s.
	a.ytTogglePlay()
	if !a.yt.player.paused {
		t.Fatal("expected YouTube player to be paused")
	}

	tt := newTester(a)
	tt.Frame()
	waitHubLoaded := func() {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); a.hubUI.loading; {
			if time.Now().After(deadline) {
				t.Fatal("hub history did not finish loading")
			}
			drainPost(t, a)
		}
	}

	// Open Hub history and verify the paused video is listed.
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("open hub history: %v", err)
	}
	waitHubLoaded()
	tt.Frame()
	if !tt.HasText("暂停中的视频") {
		t.Fatalf("paused video missing before delete: %q", tt.Texts())
	}

	// Delete the item from Hub history.
	if err := tt.Click("删除 暂停中的视频"); err != nil {
		t.Fatalf("delete paused video: %v, texts = %q", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("暂停中的视频") || len(a.hub.Recent(0)) != 0 {
		t.Fatalf("item still present after delete: texts = %q, recent = %+v", tt.Texts(), a.hub.Recent(0))
	}

	// Close Hub history and reopen it without resuming playback.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.hubUI.open {
		t.Fatal("Escape did not close Hub panel")
	}
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("reopen hub history: %v", err)
	}
	waitHubLoaded()
	tt.Frame()
	if tt.HasText("暂停中的视频") || len(a.hub.Recent(0)) != 0 {
		t.Fatalf("deleted paused video resurrected on reopen: texts = %q, recent = %+v", tt.Texts(), a.hub.Recent(0))
	}

	// Even an explicit checkpoint at the unchanged paused position (e.g. mode
	// switch or stop) must not resurrect the forgotten item.
	a.ytCheckpoint()
	if len(a.hub.Recent(0)) != 0 {
		t.Fatalf("unchanged ytCheckpoint resurrected item: %+v", a.hub.Recent(0))
	}

	// Close Hub, resume playback, advance progress, and reopen Hub: item reappears.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	a.ytTogglePlay()
	if a.yt.player.paused {
		t.Fatal("expected YouTube player to resume")
	}
	fp.Seek(35 * time.Second)
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("reopen hub history after resume: %v", err)
	}
	waitHubLoaded()
	tt.Frame()
	if !tt.HasText("暂停中的视频") {
		t.Fatalf("resumed video did not reappear: texts = %q", tt.Texts())
	}
	got := a.hub.Recent(0)
	if len(got) != 1 || got[0].ID != "yt1" || got[0].Progress != 35*time.Second {
		t.Fatalf("resumed local log = %+v", got)
	}
}

func TestHubFanqieFormattingAndNoClock(t *testing.T) {
	if !hubPortrait(hub.Fanqie) {
		t.Fatal("hubPortrait(hub.Fanqie) = false, want true")
	}
	if got := hubSourceColor(hub.Fanqie); got != fanqieAccent {
		t.Fatalf("hubSourceColor(hub.Fanqie) = %v, want fanqieAccent", got)
	}
	if got := modeHubSource(modeFanqie); got != hub.Fanqie {
		t.Fatalf("modeHubSource(modeFanqie) = %v, want hub.Fanqie", got)
	}

	it := hub.Item{
		Source:   hub.Fanqie,
		ID:       "7143038691944959011",
		Title:    "十日终焉",
		Author:   "杀虫队队员",
		Episode:  5,
		Ref:      7143038691944959005,
		Duration: 90 * time.Second, // even if malformed data carried clocks, Fanqie must never render them
		Progress: 90 * time.Second,
	}
	if got := hubItemSub(it); got != "杀虫队队员 · 第 5 章" {
		t.Fatalf("hubItemSub = %q, want %q", got, "杀虫队队员 · 第 5 章")
	}
	if got := hubItemSub(hub.Item{Source: hub.Fanqie, ID: "1", Episode: 5}); got != "第 5 章" {
		t.Fatalf("hubItemSub without author = %q, want %q", got, "第 5 章")
	}
	if got := hubProgressText(it); got != "" {
		t.Fatalf("hubProgressText(Fanqie) = %q, want empty", got)
	}

	a := newHubApp(t)
	a.hub.Record(it)
	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	drainPost(t, a)
	tt.Frame()
	texts := tt.Texts()
	panelIdx := slices.Index(texts, "观看历史")
	if panelIdx < 0 {
		t.Fatalf("hub panel header missing: %q", texts)
	}
	panelTexts := texts[panelIdx:]
	if !slices.Contains(panelTexts, "十日终焉") || !slices.Contains(panelTexts, "番茄 · 杀虫队队员 · 第 5 章") {
		t.Fatalf("missing Fanqie chapter text: %q", panelTexts)
	}
	for _, s := range panelTexts {
		for _, bad := range []string{"第 5 集", "00:00", "01:30", "已看完"} {
			if strings.Contains(s, bad) {
				t.Fatalf("unexpected video-clock/episode text %q in panel texts %q", bad, panelTexts)
			}
		}
	}
	if a.hubImages(hub.Fanqie) == nil || a.hubImages(hub.Fanqie) != a.fq.img {
		t.Fatalf("hubImages(hub.Fanqie) did not return a.fq.img after hubEnsureWatched")
	}
}
