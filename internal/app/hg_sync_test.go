package app

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/hg"
)

func TestHGProgressUploadKeepsPUGCAsSingleVideo(t *testing.T) {
	t.Parallel()
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}}
	a, _ := newHGAuthTestApp(t, acct)
	waitForUploads := func(n int) []hg.CloudProgress {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			if ups, _, _ := acct.snapshot(); len(ups) >= n {
				return ups
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %d uploads", n)
			}
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(5 * time.Millisecond):
			}
		}
	}

	// Opened from search: absent from the cloud history, typed by its detail.
	a.hgSyncProgress(hg.Series{ID: "7300000000000000101", ContentType: hg.ContentTypePUGC}, hg.Episode{ID: "7300000000000000101", Index: 1}, 10*time.Second, time.Minute, true)
	waitForUploads(1)
	// Typed only by its episode listing.
	a.hgSyncProgress(hg.Series{ID: "7300000000000000102"}, hg.Episode{ID: "7300000000000000102", Index: 1, ContentType: hg.ContentTypePUGC}, 10*time.Second, time.Minute, true)
	// A drama stays a series.
	a.hgSyncProgress(hg.Series{ID: "7300000000000000103"}, hg.Episode{ID: "7400000000000000103", Index: 2}, 10*time.Second, time.Minute, true)
	ups := waitForUploads(3)
	for i, want := range []int{hg.BookTypeSingle, hg.BookTypeSingle, 0} {
		if ups[i].BookType != want {
			t.Fatalf("upload %d BookType = %d, want %d", i, ups[i].BookType, want)
		}
	}
}

func TestHGProgressUploadQueuesDistinctSeriesAndCoalescesPerSeries(t *testing.T) {
	t.Parallel()
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, uploadGo: make(chan struct{})}
	a, _ := newHGAuthTestApp(t, acct)
	waitForUploads := func(n int) []hg.CloudProgress {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			if ups, _, _ := acct.snapshot(); len(ups) >= n {
				return ups
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %d uploads", n)
			}
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(5 * time.Millisecond):
			}
		}
	}

	sA := hg.Series{ID: "7300000000000000201", EpisodeCount: 20}
	sB := hg.Series{ID: "7300000000000000202", EpisodeCount: 30}
	sC := hg.Series{ID: "7300000000000000203", EpisodeCount: 40}

	// Upload #1 for series A stays in flight while B (updated twice) and C are queued.
	a.hgSyncProgress(sA, hg.Episode{ID: "epA1", Index: 1}, 10*time.Second, time.Minute, true)
	waitForUploads(1)
	a.hgSyncProgress(sB, hg.Episode{ID: "epB1", Index: 2}, 15*time.Second, time.Minute, true)
	a.hgSyncProgress(sB, hg.Episode{ID: "epB1", Index: 2}, 25*time.Second, time.Minute, true)
	a.hgSyncProgress(sC, hg.Episode{ID: "epC1", Index: 3}, 30*time.Second, time.Minute, true)

	acct.uploadGo <- struct{}{}
	waitForUploads(2)
	acct.uploadGo <- struct{}{}
	waitForUploads(3)
	acct.uploadGo <- struct{}{}

	ups, _, _ := acct.snapshot()
	if len(ups) != 3 {
		t.Fatalf("len(uploads) = %d, want 3: %+v", len(ups), ups)
	}
	if ups[0].Series.ID != sA.ID || ups[0].Position != 10*time.Second {
		t.Fatalf("upload[0] = %+v, want %s @ 10s", ups[0], sA.ID)
	}
	if ups[1].Series.ID != sB.ID || ups[1].Position != 25*time.Second {
		t.Fatalf("upload[1] = %+v, want %s @ 25s", ups[1], sB.ID)
	}
	if ups[2].Series.ID != sC.ID || ups[2].Position != 30*time.Second {
		t.Fatalf("upload[2] = %+v, want %s @ 30s", ups[2], sC.ID)
	}
}

// #343: 全部 / 未看完 / 已看完 over 我的追剧 and 最近观看. A series of several
// episodes is 已看完 once its record, here or in the account, is at the last
// episode, however far into it; replaying that episode from its start keeps
// it there and going back to an earlier one makes it 未看完 again (#346). A
// single episode is 已看完 only once played to its end. Added but not
// started, part way, and an unknown episode count are 未看完.
func TestHGTrackFiltersByWatchedToTheEnd(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  60 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	earlier := time.Now().Add(-time.Hour)
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, hist: []hg.CloudProgress{
		{Series: hg.Series{ID: "9006", Title: "手机看完"}, EpisodeID: "c60", EpisodeIndex: 60, EpisodeCount: 60,
			Position: 118 * time.Second, Duration: 2 * time.Minute, UpdatedAt: earlier},
		{Series: hg.Series{ID: "9007", Title: "单集刚看"}, EpisodeIndex: 1, EpisodeCount: 1,
			Position: 5 * time.Second, BookType: hg.BookTypeSingle, UpdatedAt: earlier},
	}}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 60*time.Second)
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "cloud history", func() bool { return a.hg.auth.histLoaded })

	hist := a.hg.hist
	for _, s := range []hg.Series{{ID: "9001", Title: "刚追", EpisodeCount: 80}, {ID: "9002", Title: "看到第五集", EpisodeCount: 80}} {
		if _, err := hist.ToggleFavorite(s); err != nil {
			t.Fatal(err)
		}
	}
	_ = hist.RecordProgress(hg.Series{ID: "9002", EpisodeCount: 80}, hg.Episode{ID: "e5", Index: 5}, 30*time.Second)
	_ = hist.RecordProgress(hg.Series{ID: "9004", Title: "集数未知"}, hg.Episode{ID: "x3", Index: 3}, 10*time.Second)
	_ = hist.RecordProgress(hg.Series{ID: "9005", Title: "最后一集刚开始", EpisodeCount: 80}, hg.Episode{ID: "e80", Index: 80, Duration: 2 * time.Minute}, 40*time.Second)
	a.hg.trackRev++

	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatalf("%v; texts=%q", err, tt.Texts())
		}
		tt.Frame()
	}
	shows := func(want, not []string) {
		t.Helper()
		for _, s := range want {
			if !tt.HasText(s) {
				t.Fatalf("lacks %q: %q", s, tt.Texts())
			}
		}
		for _, s := range not {
			if tt.HasText(s) {
				t.Fatalf("shows %q: %q", s, tt.Texts())
			}
		}
	}
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	click("我的追剧 (2)")
	shows([]string{"全部 (2)", "未看完 (2)", "已看完 (0)"}, nil)
	click("已看完 (0)")
	shows([]string{"还没有看完的剧集", "未看完 (2)"}, []string{"刚追"})

	// Watch both episodes of 看完了 to the end, and follow it.
	done := hg.Series{ID: "9003", Title: "看完了", EpisodeCount: 2}
	a.hgOpenPlayer(done, []hg.Episode{{ID: "d1", Index: 1, Duration: time.Minute}, {ID: "d2", Index: 2, Duration: time.Minute}}, 0)
	tt.Frame()
	waitUntil(t, a, tt, "d1 playing", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil })
	last := func() *fakeHGVideoPlayer {
		mu.Lock()
		defer mu.Unlock()
		return (*opened)[len(*opened)-1].player
	}
	last().setErr(io.EOF)
	tt.Frame()
	waitUntil(t, a, tt, "d2 playing", func() bool {
		return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	last().setPos(20 * time.Second)
	a.hgCheckpoint(true)
	if e, _ := hist.Get("9003"); e.Finished || !hgSeriesDone(e) {
		t.Fatalf("part way into the last episode is not done: %+v", e)
	}
	last().setErr(io.EOF)
	tt.Frame()
	if !a.hg.player.finished {
		t.Fatal("last episode did not finish")
	}
	waitUntil(t, a, tt, "end reported to the account", func() bool {
		acct.mu.Lock()
		defer acct.mu.Unlock()
		n := len(acct.uploads)
		return n > 0 && acct.uploads[n-1].EpisodeIndex == 2 && acct.uploads[n-1].Position == time.Minute
	})
	a.hgStopPlayer()
	if _, err := hist.ToggleFavorite(done); err != nil {
		t.Fatal(err)
	}
	a.hg.trackRev++
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	shows([]string{"全部 (3)", "未看完 (2)", "已看完 (1)", "看完了"}, []string{"刚追", "看到第五集"})
	click("未看完 (2)")
	shows([]string{"刚追", "看到第五集"}, []string{"看完了"})

	click("最近观看 (6)")
	shows([]string{"全部 (6)", "未看完 (3)", "已看完 (3)", "看到第五集", "集数未知", "单集刚看"}, []string{"看完了", "手机看完", "最后一集刚开始"})
	click("已看完 (3)")
	shows([]string{"看完了", "手机看完", "最后一集刚开始"}, []string{"集数未知", "单集刚看"})

	// #346: 继续播放 replays the last episode of 手机看完, finished on the
	// phone, from its start; the series stays 已看完. Playing an earlier
	// episode makes it 未看完.
	phone := hg.Series{ID: "9006", Title: "手机看完", EpisodeCount: 60}
	a.hgOpenPlayer(phone, []hg.Episode{{ID: "c59", Index: 59, Duration: time.Minute}, {ID: "c60", Index: 60, Duration: time.Minute}}, 1)
	tt.Frame()
	waitUntil(t, a, tt, "c60 replaying", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading })
	last().setPos(3 * time.Second)
	a.hgCheckpoint(true)
	waitUntil(t, a, tt, "replay reported to the account", func() bool { return a.hg.auth.histBy["9006"].Position == 3*time.Second })
	a.hgStopPlayer()
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	shows([]string{"已看完 (3)", "手机看完"}, nil)

	// Picked by hand: going back from the account's further record (#1026).
	_ = hist.Rewind(phone, hg.Episode{ID: "c59", Index: 59, Duration: time.Minute}, 2*time.Second)
	a.hg.trackRev++
	tt.Frame()
	shows([]string{"已看完 (2)"}, []string{"手机看完"})
}

// #348: a 最近观看 card the account keeps too (its progress synced, so no
// 仅本机) can be removed as well. It stays out after a restart, the series
// stays in 我的追剧, and playing it again brings the card back.
func TestHGRemoveHistoryTheAccountKeeps(t *testing.T) {
	t.Parallel()
	earlier := time.Now().Add(-time.Hour)
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, hist: []hg.CloudProgress{
		{Series: hg.Series{ID: "9101", Title: "误点刷剧"}, EpisodeID: "m2", EpisodeIndex: 2, EpisodeCount: 40, Position: 9 * time.Second, UpdatedAt: earlier},
		{Series: hg.Series{ID: "9102", Title: "追着的剧"}, EpisodeID: "f3", EpisodeIndex: 3, EpisodeCount: 40, Position: 9 * time.Second, UpdatedAt: earlier.Add(-time.Minute)},
	}}
	a, tt, _, _ := newHGPlayerTestEnv(t, &playerStubHGService{}, time.Minute)
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "cloud history", func() bool { return a.hg.auth.histLoaded })
	if _, err := a.hg.hist.ToggleFavorite(hg.Series{ID: "9102", Title: "追着的剧", EpisodeCount: 40}); err != nil {
		t.Fatal(err)
	}
	a.hg.trackRev++
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	remove := func(title string) {
		t.Helper()
		if err := tt.Click("最近观看 (2)"); err != nil {
			t.Fatalf("%v; texts=%q", err, tt.Texts())
		}
		tt.Frame()
		if tt.HasText("仅本机") {
			t.Fatalf("an account record shows 仅本机: %q", tt.Texts())
		}
		if r, ok := tt.Find(title); !ok || tt.Click("删除记录") != nil {
			t.Fatalf("no 删除记录 for %q (%v): %q", title, r, tt.Texts())
		}
		tt.Frame()
	}
	remove("误点刷剧")
	if !tt.HasText("最近观看 (1)") || tt.HasText("误点刷剧") {
		t.Fatalf("removed card still listed: %q", tt.Texts())
	}

	reopened, err := hg.NewHistoryStore(filepath.Join(a.hgDir(), "hongguo-history.json"))
	if err != nil {
		t.Fatal(err)
	}
	a.hg.hist = reopened
	a.hgRefreshCloud()
	waitUntil(t, a, tt, "account reread", func() bool { au := &a.hg.auth; return !au.histLoading && !au.favLoading && !au.resvLoading })
	a.hg.trackRev++
	tt.Frame()
	if tt.HasText("误点刷剧") {
		t.Fatalf("removed card back after a restart: %q", tt.Texts())
	}

	// 删除记录 on a followed series leaves it followed.
	if err := tt.Click("删除记录"); err != nil {
		t.Fatalf("%v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("暂无观看历史") || !reopened.IsFavorited("9102") || !tt.HasText("我的追剧 (1)") {
		t.Fatalf("removing a followed series' card: fav=%v texts=%q", reopened.IsFavorited("9102"), tt.Texts())
	}

	_ = reopened.RecordProgress(hg.Series{ID: "9101", Title: "误点刷剧", EpisodeCount: 40}, hg.Episode{ID: "m3", Index: 3}, 4*time.Second)
	a.hg.trackRev++
	tt.Frame()
	if !tt.HasText("误点刷剧") {
		t.Fatalf("played again but not listed: %q", tt.Texts())
	}
}

type desktopRetryAccount struct {
	fakeHGAccount
	histReads   atomic.Int32
	histErr     atomic.Bool
	failCooling atomic.Bool
	cooldownRem time.Duration
}

func (d *desktopRetryAccount) CloudHistory(ctx context.Context, bookType, offset, limit int) (hg.CloudHistoryPage, error) {
	if bookType == hg.BookTypeSeries && offset == 0 {
		d.histReads.Add(1)
	}
	if d.histErr.Load() {
		return hg.CloudHistoryPage{}, errors.New("network timeout")
	}
	return d.fakeHGAccount.CloudHistory(ctx, bookType, offset, limit)
}

func (d *desktopRetryAccount) UploadCloudProgress(ctx context.Context, p hg.CloudProgress) error {
	if d.failCooling.Load() {
		return hg.ErrReportCooling
	}
	return d.fakeHGAccount.UploadCloudProgress(ctx, p)
}

func (d *desktopRetryAccount) ReportCooldownRemaining() time.Duration {
	if d.failCooling.Load() {
		return d.cooldownRem
	}
	return 0
}

// #506 C-D1, C-D2, C-D3: cold-start mounts pull cloud once and persist merged
// records to hongguo-history.json on disk; periodic timer and debounced
// window-refocus refresh pick up remote device progress automatically.
func TestHGDesktopAutoSyncColdStartPeriodicRefocusAndPersist(t *testing.T) {
	t.Parallel()
	now := time.Now()
	acct := &desktopRetryAccount{
		fakeHGAccount: fakeHGAccount{
			loggedIn: true,
			account:  hg.Account{BizUserID: "1", Name: "桌面同步号"},
			hist: []hg.CloudProgress{{
				Series:       hg.Series{ID: "9201", Title: "手机同步剧", EpisodeCount: 60},
				EpisodeID:    "ep-10",
				EpisodeIndex: 10,
				Position:     33 * time.Second,
				Duration:     90 * time.Second,
				UpdatedAt:    now.Add(-2 * time.Minute),
				EpisodeCount: 60,
			}},
		},
	}

	focused := true
	a, tt := newHGTestApp(t, &stubHGService{})
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "cold-start cloud history loaded", func() bool {
		return a.hg.auth.histLoaded && !a.hg.auth.histLoading
	})
	if got := acct.histReads.Load(); got != 1 {
		t.Fatalf("cold-start histReads = %d, want 1", got)
	}

	// C-D3: cloud history persisted on disk survives app restart even when the
	// next cloud refresh fails offline.
	acct.histErr.Store(true)
	a2 := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: a.settingsFile,
		hgDirect:     true,
		newHGService: func(hg.Config) (hg.Service, error) { return &stubHGService{}, nil },
		newHGAccount: func(hg.Service) hgAccountAPI { return acct },
	})
	tt2 := newTester(a2)
	a2.switchMode(modeHongguo)
	tt2.Frame()
	waitUntil(t, a2, tt2, "offline restart refresh settled", func() bool {
		return !a2.hg.auth.histLoading
	})
	if e, ok := hgMergedProgress(a2.hg, "9201"); !ok || e.EpisodeIndex != 10 || e.Position != 33*time.Second {
		t.Fatalf("offline restart merged progress = %+v, ok=%v; want ep 10 @ 33s from disk cache", e, ok)
	}
	acct.histErr.Store(false)
	acct.histReads.Store(1)

	// Hook focus state for C-D1 refocus check.
	a.hg.auth.windowFocused = func() bool { return focused }
	tt.Frame() // records initial focused=true

	// Short blur (10s < 45s) then refocus -> must NOT trigger refresh.
	focused = false
	tt.Frame()
	tt.Advance(10 * time.Second)
	focused = true
	tt.Frame()
	if got := acct.histReads.Load(); got != 1 {
		t.Fatalf("short refocus triggered refresh unexpectedly: histReads=%d", got)
	}

	// Update remote cloud progress to ep 25, then blur for >= 45s and refocus -> triggers refresh.
	acct.mu.Lock()
	acct.hist = []hg.CloudProgress{{
		Series:       hg.Series{ID: "9201", Title: "手机同步剧", EpisodeCount: 60},
		EpisodeID:    "ep-25",
		EpisodeIndex: 25,
		Position:     51 * time.Second,
		Duration:     90 * time.Second,
		UpdatedAt:    now.Add(5 * time.Minute),
		EpisodeCount: 60,
	}}
	acct.mu.Unlock()

	focused = false
	tt.Frame()
	tt.Advance(hgCloudRefocusMinIdle)
	focused = true
	tt.Frame()
	waitUntil(t, a, tt, "refocus cloud refresh", func() bool {
		return acct.histReads.Load() >= 2 && !a.hg.auth.histLoading
	})
	if e, ok := hgMergedProgress(a.hg, "9201"); !ok || e.EpisodeIndex != 25 || e.Position != 51*time.Second {
		t.Fatalf("progress after refocus sync = %+v, ok=%v; want ep 25 @ 51s", e, ok)
	}

	// Periodic refresh after hgCloudRefreshInterval while focused triggers another pull.
	tt.Advance(hgCloudRefreshInterval)
	tt.Frame()
	waitUntil(t, a, tt, "periodic cloud refresh", func() bool {
		return acct.histReads.Load() >= 3 && !a.hg.auth.histLoading
	})
}

// #506 C-U1 & C-U2: throttled progress inside hgCloudUploadInterval and
// uploads rejected by ErrReportCooling are retained and flushed by retry timer.
func TestHGDesktopProgressUploadRetriesAcrossThrottleAndCooldown(t *testing.T) {
	origInterval := hgCloudUploadInterval
	origRetry := hgCloudUploadRetryWait
	hgCloudUploadInterval = 40 * time.Millisecond
	hgCloudUploadRetryWait = 25 * time.Millisecond
	t.Cleanup(func() {
		hgCloudUploadInterval = origInterval
		hgCloudUploadRetryWait = origRetry
	})

	acct := &desktopRetryAccount{
		fakeHGAccount: fakeHGAccount{
			loggedIn: true,
			account:  hg.Account{BizUserID: "1"},
		},
		cooldownRem: 20 * time.Millisecond,
	}
	a, tt := newHGTestApp(t, &stubHGService{})
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "initial cloud load", func() bool { return a.hg.auth.histLoaded })

	series := hg.Series{ID: "9202", Title: "桌面补传剧", EpisodeCount: 40}
	ep := hg.Episode{ID: "ep-1", Index: 1, Duration: 90 * time.Second}

	// 1. First forced upload succeeds at 10s; a non-forced update at 22s inside
	// the throttle window is retained and flushed once the interval elapses.
	a.hgSyncProgress(series, ep, 10*time.Second, 90*time.Second, true)
	waitUntil(t, a, tt, "first upload sent", func() bool {
		ups, _, _ := acct.snapshot()
		return len(ups) == 1 && ups[0].Position == 10*time.Second
	})

	a.hgSyncProgress(series, ep, 22*time.Second, 90*time.Second, false)
	waitUntil(t, a, tt, "trailing throttled upload flushed", func() bool {
		ups, _, _ := acct.snapshot()
		return len(ups) >= 2 && ups[len(ups)-1].Position == 22*time.Second
	})

	// 2. Next forced upload hits ErrReportCooling, is retained in upDeferred,
	// and succeeds automatically after cooldown clears.
	acct.failCooling.Store(true)
	a.hgSyncProgress(series, ep, 55*time.Second, 90*time.Second, true)
	waitUntil(t, a, tt, "cooling upload deferred", func() bool {
		return !a.hg.auth.upBusy && a.hg.auth.upDeferred[series.ID].Position == 55*time.Second
	})

	acct.failCooling.Store(false)
	waitUntil(t, a, tt, "cooling upload retried and succeeded", func() bool {
		ups, _, _ := acct.snapshot()
		return len(ups) >= 3 && ups[len(ups)-1].Position == 55*time.Second
	})
	if len(a.hg.auth.upDeferred) != 0 {
		t.Fatalf("expected upDeferred cleared after retry, got %+v", a.hg.auth.upDeferred)
	}
}

func TestHGLocalHistoryManualSyncAndCloseFlush(t *testing.T) {
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1", Name: "同步测试号"}}
	a, tt := newHGAuthTestApp(t, acct)
	waitUntil(t, a, tt, "cloud lists loaded", func() bool { return a.hg.auth.histLoaded })

	// 1. Local-only watch history entry shows 同步到账号 and uploads on click.
	localSeries := hg.Series{ID: "9301", Title: "本机先看的剧", CoverURL: "https://p.example/9301.jpg", EpisodeCount: 50}
	if err := a.hg.hist.RecordProgress(localSeries, hg.Episode{ID: "ep-8", Index: 8, Duration: 90 * time.Second}, 42*time.Second); err != nil {
		t.Fatal(err)
	}
	a.hg.trackRev++
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	if err := tt.Click("最近观看 (1)"); err != nil {
		t.Fatalf("%v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("仅本机") || !tt.HasText("同步到账号") {
		t.Fatalf("local-only 最近观看 lacks manual sync action: %q", tt.Texts())
	}
	if err := tt.Click("同步到账号"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "local history synced to cloud", func() bool {
		return !tt.HasText("仅本机") && tt.HasText("已同步观看进度到红果账号")
	})
	ups, _, _ := acct.snapshot()
	if len(ups) != 1 || ups[0].Series.ID != "9301" || ups[0].EpisodeIndex != 8 || ups[0].Position != 42*time.Second || ups[0].Series.Title != "本机先看的剧" {
		t.Fatalf("uploaded local history = %+v", ups)
	}

	// 2. Deferred progress inside throttle window is flushed synchronously on hgClose().
	deferredSeries := hg.Series{ID: "9302", Title: "关窗前补传剧", CoverURL: "https://p.example/9302.jpg", EpisodeCount: 30}
	ep := hg.Episode{ID: "ep-3", Index: 3, Duration: 60 * time.Second}
	a.hg.auth.upLastAt = time.Now()
	a.hgSyncProgress(deferredSeries, ep, 35*time.Second, 60*time.Second, false)
	if _, ok := a.hg.auth.upDeferred["9302"]; !ok {
		t.Fatalf("expected 9302 deferred inside throttle window, got %+v", a.hg.auth.upDeferred)
	}
	a.hgClose()
	ups, _, _ = acct.snapshot()
	found := false
	for _, u := range ups {
		if u.Series.ID == "9302" && u.Position == 35*time.Second && u.EpisodeIndex == 3 {
			found = true
		}
	}
	if !found {
		t.Fatalf("hgClose did not flush deferred upload for 9302: %+v", ups)
	}
}

// #562: a multi-season series watched locally to ep 281 (and reopened without
// advancing or toggled in favorites) must update to cloud ep 319 in 我的追剧,
// 最近观看, and 轨道首页 when clicking 刷新 / 刷新云端数据, without uploading
// stale ep 281 back to the account.
func TestHGMultiSeasonTrackAndOrbitRefreshFrom281To319(t *testing.T) {
	t.Parallel()
	const s4ID = "7703120312447028248"
	s3 := hg.Series{ID: "7695990851964521534", Title: "天道余途：苍途问道3", EpisodeCount: 1000}
	s4 := hg.Series{ID: s4ID, Title: "天道余途：苍途问道4", EpisodeCount: 999}
	ep281 := hg.Episode{ID: "ep-281", Index: 281, Duration: 90 * time.Second}

	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}

	acct := &fakeHGAccount{
		loggedIn: true,
		account:  hg.Account{BizUserID: "1", Name: "追剧账号"},
		favs: []hg.CloudFavorite{
			{Series: s4, CollectedAt: time.Now().Add(-3 * time.Hour)},
			{Series: s3, CollectedAt: time.Now().Add(-4 * time.Hour)},
		},
		hist: []hg.CloudProgress{
			{
				Series:       s4,
				EpisodeID:    ep281.ID,
				EpisodeIndex: 281,
				Position:     37 * time.Second,
				Duration:     90 * time.Second,
				UpdatedAt:    time.Now().Add(-2 * time.Hour),
				EpisodeCount: 999,
			},
			{
				Series:       s3,
				EpisodeID:    "s3-ep-1000",
				EpisodeIndex: 1000,
				Position:     90 * time.Second,
				Duration:     90 * time.Second,
				UpdatedAt:    time.Now().Add(-3 * time.Hour),
				EpisodeCount: 1000,
			},
		},
	}

	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "initial cloud load", func() bool {
		return a.hg.auth.histLoaded && a.hg.auth.favLoaded && !a.hg.auth.histLoading && !a.hg.auth.favLoading
	})

	// Seed local history matching an earlier desktop session at ep 281 @ 37s
	// two hours ago (strictly older than the phone's ep 319 watch one hour ago).
	localAt := time.Now().Add(-2 * time.Hour)
	phoneAt := localAt.Add(time.Hour)
	if err := a.hg.hist.RecordProgress(s3, hg.Episode{ID: "s3-ep-1000", Index: 1000, Duration: 90 * time.Second}, 90*time.Second); err != nil {
		t.Fatal(err)
	}
	a.hg.hist.FinishSeriesAsync(s3.ID, hg.Episode{ID: "s3-ep-1000", Index: 1000})
	if n := a.hg.hist.MergeCloudHistory([]hg.CloudProgress{{
		Series:       s4,
		EpisodeID:    ep281.ID,
		EpisodeIndex: 281,
		Position:     37 * time.Second,
		Duration:     90 * time.Second,
		UpdatedAt:    localAt,
		EpisodeCount: 999,
	}}); n != 1 {
		t.Fatalf("seed s4 local progress changed = %d, want 1", n)
	}
	if _, err := a.hg.hist.ToggleFavorite(s4); err != nil {
		t.Fatal(err)
	}
	if err := a.hg.hist.Flush(); err != nil {
		t.Fatal(err)
	}
	beforeOpen, _ := a.hg.hist.Get(s4ID)
	if !beforeOpen.UpdatedAt.Equal(localAt) {
		t.Fatalf("ToggleFavorite overwrote seeded localAt: got %v, want %v", beforeOpen.UpdatedAt, localAt)
	}

	// Reopen s4 at unchanged ep 281 @ 37s and close immediately (at time.Now()
	// > phoneAt): must neither bump local UpdatedAt nor upload stale ep 281.
	a.hgOpenPlayer(s4, []hg.Episode{ep281}, 0)
	tt.Frame()
	waitUntil(t, a, tt, "ep 281 opened", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	a.hgStopPlayer()
	tt.Frame()
	afterClose, _ := a.hg.hist.Get(s4ID)
	if !afterClose.UpdatedAt.Equal(localAt) {
		t.Fatalf("unchanged reopen/close bumped local UpdatedAt: before=%v after=%v", localAt, afterClose.UpdatedAt)
	}
	if ups, _, _ := acct.snapshot(); len(ups) != 0 {
		t.Fatalf("unchanged reopen/close uploaded stale progress: %+v", ups)
	}

	// Phone advanced s4 to ep 319 at phoneAt (1h ago, strictly before desktop's
	// reopen/favorite toggles), and cloud returns both ep 319 and an older ep 281
	// duplicate row.
	acct.mu.Lock()
	acct.hist = []hg.CloudProgress{
		{
			Series:       s4,
			EpisodeID:    "ep-319",
			EpisodeIndex: 319,
			Position:     15 * time.Second,
			Duration:     90 * time.Second,
			UpdatedAt:    phoneAt,
			EpisodeCount: 999,
		},
		{
			Series:       s4,
			EpisodeID:    ep281.ID,
			EpisodeIndex: 281,
			Position:     37 * time.Second,
			Duration:     90 * time.Second,
			UpdatedAt:    localAt,
			EpisodeCount: 999,
		},
		{
			Series:       s3,
			EpisodeID:    "s3-ep-1000",
			EpisodeIndex: 1000,
			Position:     90 * time.Second,
			Duration:     90 * time.Second,
			UpdatedAt:    localAt.Add(-time.Hour),
			EpisodeCount: 1000,
		},
	}
	acct.mu.Unlock()

	// Toggle favorite off and back on locally at time.Now() (> phoneAt): must
	// not mask ep 319.
	if _, err := a.hg.hist.ToggleFavorite(s4); err != nil {
		t.Fatal(err)
	}
	if _, err := a.hg.hist.ToggleFavorite(s4); err != nil {
		t.Fatal(err)
	}

	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	if err := tt.Click("刷新"); err != nil {
		t.Fatalf("click 刷新: %v (texts=%q)", err, tt.Texts())
	}
	waitUntil(t, a, tt, "我的追剧 updated to ep 319", func() bool {
		return !a.hg.auth.histLoading && tt.HasText("看到第 319 集")
	})
	if tt.HasText("看到第 281 集") {
		t.Fatalf("我的追剧 still stuck at ep 281: %q", tt.Texts())
	}

	if err := tt.Click("最近观看 (2)"); err != nil {
		t.Fatalf("click 最近观看: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("看到第 319 集") || tt.HasText("看到第 281 集") {
		t.Fatalf("最近观看 did not update to ep 319: %q", tt.Texts())
	}

	// Orbital Home 追剧 must also reflect merged cloud ep 319.
	var orbitProg string
	for _, card := range a.hg.trackOrbitCards() {
		if card.series.ID == s4ID {
			orbitProg = card.progress
		}
	}
	if orbitProg != "看到第 319 集" {
		t.Fatalf("trackOrbitCards s4 progress = %q, want 看到第 319 集", orbitProg)
	}

	// Advance cloud to ep 325 with missing timestamp and trigger 刷新云端数据
	// from the account modal: both views advance while keeping UpdatedAt.
	acct.mu.Lock()
	acct.hist = []hg.CloudProgress{
		{
			Series:       s4,
			EpisodeID:    "ep-325",
			EpisodeIndex: 325,
			Position:     20 * time.Second,
			Duration:     90 * time.Second,
			EpisodeCount: 999,
		},
	}
	acct.mu.Unlock()
	a.hg.auth.accountOpen = true
	tt.Frame()
	waitUntil(t, a, tt, "refresh button ready", func() bool {
		au := &a.hg.auth
		return !au.histLoading && !au.favLoading && !au.resvLoading && !au.profileLoading && tt.HasText("刷新云端数据")
	})
	if err := tt.Click("刷新云端数据"); err != nil {
		t.Fatalf("click 刷新云端数据: %v (texts=%q)", err, tt.Texts())
	}
	waitUntil(t, a, tt, "刷新云端数据 updated to ep 325", func() bool {
		return !a.hg.auth.histLoading && a.hg.auth.histBy[s4ID].EpisodeIndex == 325
	})
	a.hg.auth.accountOpen = false
	tt.Frame()
	if !tt.HasText("看到第 325 集") {
		t.Fatalf("最近观看 did not update to ep 325 after 刷新云端数据: %q", tt.Texts())
	}
	if err := tt.Click("我的追剧 (2)"); err != nil {
		t.Fatalf("click 我的追剧 after 刷新云端数据: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("看到第 325 集") {
		t.Fatalf("我的追剧 did not update to ep 325 after 刷新云端数据: %q", tt.Texts())
	}
	if merged, ok := hgMergedProgress(a.hg, s4ID); !ok || merged.EpisodeIndex != 325 || merged.UpdatedAt.IsZero() {
		t.Fatalf("hgMergedProgress after zero-timestamp ep 325 = %+v, ok=%v", merged, ok)
	}
}
