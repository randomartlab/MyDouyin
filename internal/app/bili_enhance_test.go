package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/bili"
)

func TestBiliAppRecommendDefaultTogglePersistenceAndWebFallback(t *testing.T) {
	var (
		appCalls atomic.Int32
		webCalls atomic.Int32
		failApp  atomic.Bool
	)
	svc := &stubBiliService{
		appRecommendFn: func(_ context.Context, idx int, pull bool) ([]bili.Video, error) {
			appCalls.Add(1)
			if failApp.Load() {
				return nil, errors.New("app feed temporary 503")
			}
			return []bili.Video{{
				AID: 80433022, BVID: "BV1GJ411x7h7", CID: 101,
				Title:      "移动端个性化推荐视频",
				Duration:   180 * time.Second,
				Owner:      bili.Author{MID: 546195, Name: "老番茄"},
				Stat:       bili.Stat{View: 109000, Danmaku: 1200},
				TName:      "单机游戏",
				RcmdReason: "超5万人点赞",
			}}, nil
		},
		recommendFn: func(_ context.Context, freshIdx int) ([]bili.Video, error) {
			webCalls.Add(1)
			return []bili.Video{{
				AID: 2, BVID: "BV1xx411c7mD", CID: 202,
				Title:    "网页端回退推荐视频",
				Duration: 95 * time.Second,
				Owner:    bili.Author{MID: 777, Name: "网页UP"},
				Stat:     bili.Stat{View: 52000},
				TName:    "动画",
			}}, nil
		},
	}

	a, tt, _ := newBiliTestApp(t, svc)
	tt.SetSize(1600, 960)
	a.switchMode(modeBili)
	waitUntil(t, a, tt, "App recommend loaded by default", func() bool {
		return tt.HasText("移动端个性化推荐视频")
	})
	if appCalls.Load() == 0 || webCalls.Load() != 0 {
		t.Fatalf("expected default AppRecommend without Web fallback, got app=%d web=%d", appCalls.Load(), webCalls.Load())
	}

	// Switch to 网页推荐 via the homepage header toggle and verify persistence across restart.
	if err := tt.Click("网页推荐"); err != nil {
		t.Fatalf("click 网页推荐: %v", err)
	}
	waitUntil(t, a, tt, "Web recommend loaded after toggle", func() bool {
		return tt.HasText("网页端回退推荐视频")
	})
	prefsFile := a.biliPrefsPath(a.bili)
	if raw, err := os.ReadFile(prefsFile); err != nil || !strings.Contains(string(raw), `"web"`) {
		t.Fatalf("expected persisted web source in %s: err=%v raw=%s", prefsFile, err, string(raw))
	}

	// Fresh app instance sharing settingsFile / profileDir restores 网页推荐.
	prevApp := appCalls.Load()
	a2 := withRoots(&app{
		pages:          []*page{stub("推荐", 1)},
		posted:         make(chan func(), 64),
		settingsFile:   a.settingsFile,
		volume:         1,
		newBiliService: func(bili.Config) bili.Service { return svc },
	})
	tt2 := newTester(a2)
	t.Cleanup(a2.biliClose)
	tt2.SetSize(1600, 960)
	a2.switchMode(modeBili)
	waitUntil(t, a2, tt2, "restored web recommend on restart", func() bool {
		return tt2.HasText("网页端回退推荐视频")
	})
	if appCalls.Load() != prevApp {
		t.Fatalf("expected persisted web mode not to call AppRecommend on restart")
	}

	// Switch back to App 推荐 while App API fails -> automatically falls back to Web Recommend.
	failApp.Store(true)
	if err := tt2.Click("App 推荐"); err != nil {
		t.Fatalf("click App 推荐: %v", err)
	}
	waitUntil(t, a2, tt2, "AppRecommend failure falls back to Web Recommend", func() bool {
		return appCalls.Load() > prevApp && tt2.HasText("网页端回退推荐视频")
	})
}

func TestBiliCardDislikeMuteTopicBlockUPSyncPersistenceAndManageUI(t *testing.T) {
	var (
		mu         sync.Mutex
		blockCalls []struct {
			mid     int64
			blocked bool
		}
		failSync bool
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 10001, Name: "测试用户"},
		appRecommendFn: func(_ context.Context, idx int, _ bool) ([]bili.Video, error) {
			if idx <= 1 {
				return []bili.Video{
					{
						AID: 1, BVID: "BV1app000001", CID: 11,
						Title: "卡片甲_将被标记不感兴趣",
						Owner: bili.Author{MID: 201, Name: "作者甲"},
						TName: "日常",
						DislikeReasons: []bili.DislikeReason{
							{ID: 1, Name: "不感兴趣"},
							{ID: 3, Name: "频道:日常"},
							{ID: 4, Name: "UP主:作者甲"},
						},
					},
					{
						AID: 2, BVID: "BV1app000002", CID: 12,
						Title: "卡片乙_将被减少频道",
						Owner: bili.Author{MID: 202, Name: "作者乙"},
						TName: "单机游戏",
						DislikeReasons: []bili.DislikeReason{
							{ID: 3, Name: "频道:单机游戏"},
						},
					},
					{
						AID: 3, BVID: "BV1app000003", CID: 13,
						Title: "卡片丙_将被拉黑UP主",
						Owner: bili.Author{MID: 303, Name: "吵闹UP"},
						TName: "数码",
					},
					{
						AID: 4, BVID: "BV1app000004", CID: 14,
						Title: "卡片丁_同UP主第二条视频",
						Owner: bili.Author{MID: 303, Name: "吵闹UP"},
						TName: "科技",
					},
				}, nil
			}
			// Page 2 auto-fetched when page 1 becomes sparse after filtering:
			// includes filtered items (should stay hidden!) plus fresh unfiltered items.
			return []bili.Video{
				{AID: 5, BVID: "BV1app000005", CID: 15, Title: "应被隐藏的游戏视频", Owner: bili.Author{MID: 999, Name: "路人"}, TName: "单机游戏"},
				{AID: 6, BVID: "BV1app000006", CID: 16, Title: "应被隐藏的拉黑UP视频", Owner: bili.Author{MID: 303, Name: "吵闹UP"}, TName: "音乐"},
				{AID: 7, BVID: "BV1app000007", CID: 17, Title: "自动补齐的干净视频一", Owner: bili.Author{MID: 404, Name: "良心UP"}, TName: "知识"},
				{AID: 8, BVID: "BV1app000008", CID: 18, Title: "自动补齐的干净视频二", Owner: bili.Author{MID: 405, Name: "科普UP"}, TName: "科技"},
			}, nil
		},
		popularFn: func(_ context.Context, page int) ([]bili.Video, bool, error) {
			return []bili.Video{
				{AID: 9, BVID: "BV1pop000001", CID: 19, Title: "热门中被拉黑UP视频", Owner: bili.Author{MID: 303, Name: "吵闹UP"}, TName: "数码"},
				{AID: 10, BVID: "BV1pop000002", CID: 20, Title: "热门正常视频", Owner: bili.Author{MID: 505, Name: "热门UP"}, TName: "美食"},
			}, false, nil
		},
		blockAuthorFn: func(_ context.Context, mid int64, blocked bool) error {
			mu.Lock()
			defer mu.Unlock()
			blockCalls = append(blockCalls, struct {
				mid     int64
				blocked bool
			}{mid: mid, blocked: blocked})
			if failSync {
				return errors.New("csrf expired")
			}
			return nil
		},
	}

	a, tt, _ := newBiliTestApp(t, svc)
	tt.SetSize(1600, 960)
	a.switchMode(modeBili)
	waitUntil(t, a, tt, "initial cards loaded", func() bool {
		return tt.HasText("卡片甲_将被标记不感兴趣") && tt.HasText("卡片丙_将被拉黑UP主")
	})

	// 1. Hover card 1 -> click ⋯ ("更多操作") -> click "不感兴趣" without opening player.
	c1, ok := tt.Access("卡片甲_将被标记不感兴趣")
	if !ok {
		t.Fatal("card 1 not accessible")
	}
	tt.Move(c1.Bounds.X+c1.Bounds.W/2, c1.Bounds.Y+c1.Bounds.H/2)
	tt.Frame()
	if err := tt.Click("更多操作"); err != nil {
		t.Fatalf("click 更多操作 on card 1: %v", err)
	}
	tt.Frame()
	if a.bili.player != nil {
		t.Fatalf("opening card ⋯ menu must not open video player")
	}
	if err := tt.Click("不感兴趣"); err != nil {
		t.Fatalf("click 不感兴趣: %v", err)
	}
	tt.Frame()
	if tt.HasText("卡片甲_将被标记不感兴趣") || !tt.HasText("已标记不感兴趣") {
		t.Fatalf("card 1 should disappear and show toast 已标记不感兴趣, texts=%q", tt.Texts())
	}

	// 2. Hover card 2 -> click ⋯ -> click App DislikeReason "减少：频道:单机游戏".
	c2, ok := tt.Access("卡片乙_将被减少频道")
	if !ok {
		t.Fatal("card 2 not accessible")
	}
	tt.Move(c2.Bounds.X+c2.Bounds.W/2, c2.Bounds.Y+c2.Bounds.H/2)
	tt.Frame()
	if err := tt.Click("更多操作"); err != nil {
		t.Fatalf("click 更多操作 on card 2: %v", err)
	}
	tt.Frame()
	if err := tt.Click("减少：频道:单机游戏"); err != nil {
		t.Fatalf("click 减少：频道:单机游戏: %v", err)
	}
	tt.Frame()
	if tt.HasText("卡片乙_将被减少频道") {
		t.Fatalf("card 2 should disappear after muting topic")
	}

	// 3. Hover card 3 -> click ⋯ -> click "拉黑 UP 主：吵闹UP":
	// removes BOTH videos of 吵闹UP, syncs /x/relation/modify act=5, and auto-fetches page 2!
	c3, ok := tt.Access("卡片丙_将被拉黑UP主")
	if !ok {
		t.Fatal("card 3 not accessible")
	}
	tt.Move(c3.Bounds.X+c3.Bounds.W/2, c3.Bounds.Y+c3.Bounds.H/2)
	tt.Frame()
	if err := tt.Click("更多操作"); err != nil {
		t.Fatalf("click 更多操作 on card 3: %v", err)
	}
	tt.Frame()
	if err := tt.Click("拉黑 UP 主：吵闹UP"); err != nil {
		t.Fatalf("click 拉黑 UP 主：吵闹UP: %v", err)
	}
	waitUntil(t, a, tt, "blacklist synced and sparse feed auto-refilled", func() bool {
		mu.Lock()
		synced := len(blockCalls) == 1 && blockCalls[0].mid == 303 && blockCalls[0].blocked
		mu.Unlock()
		return synced && tt.HasText("自动补齐的干净视频一")
	})
	if tt.HasText("卡片丙_将被拉黑UP主") || tt.HasText("卡片丁_同UP主第二条视频") || tt.HasText("应被隐藏的游戏视频") || tt.HasText("应被隐藏的拉黑UP视频") {
		t.Fatalf("filtered videos leaked into refilled feed: %q", tt.Texts())
	}

	// 4. Switch to 热门 -> blocked UP video is automatically filtered out there too.
	a.biliSelectRoot(biliRootPopular)
	waitUntil(t, a, tt, "popular loaded with filter applied", func() bool {
		return tt.HasText("热门正常视频")
	})
	if tt.HasText("热门中被拉黑UP视频") {
		t.Fatalf("blocked UP leaked into 热门 feed")
	}

	// 5. Verify dislike-filter.json persisted on disk, and open 屏蔽管理 to unblock UP (act=6) & unmute topic.
	filterPath := a.biliFilterPath(a.bili)
	if raw, err := os.ReadFile(filterPath); err != nil || !strings.Contains(string(raw), "吵闹UP") || !strings.Contains(string(raw), "BV1app000001") {
		t.Fatalf("dislike-filter.json missing expected entries: err=%v raw=%s", err, string(raw))
	}

	if err := tt.Click("屏蔽管理 (2)"); err != nil {
		t.Fatalf("open 屏蔽管理: %v", err)
	}
	tt.Frame()
	if !tt.HasText("推荐与屏蔽管理") || !tt.HasText("吵闹UP") || !tt.HasText("频道:单机游戏") {
		t.Fatalf("management dialog missing entries: %q", tt.Texts())
	}
	if err := tt.Click("移出黑名单 吵闹UP"); err != nil {
		t.Fatalf("click 移出黑名单: %v", err)
	}
	waitUntil(t, a, tt, "unblock synced act=6", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(blockCalls) == 2 && blockCalls[1].mid == 303 && !blockCalls[1].blocked
	})
	if err := tt.Click("移除屏蔽标签 频道:单机游戏"); err != nil {
		t.Fatalf("click 移除屏蔽标签: %v", err)
	}
	tt.Frame()
	if len(a.bili.filter.BlockedAuthors) != 0 || len(a.bili.filter.MutedTopics) != 0 {
		t.Fatalf("expected empty blocked authors & muted topics after removal, got %+v", a.bili.filter)
	}
}

func TestBiliSinglePartAndMultiPartBatchDASHDownload(t *testing.T) {
	videoFile, audioFile, vInitR, vIdxR, aInitR, aIdxR := buildTestBiliDASHFixture()
	durlMP4 := []byte("FAKE_LEGACY_DURL_MP4_PAYLOAD_BYTES")

	var playURLCalls atomic.Int32
	deadCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "cdn down", http.StatusBadGateway)
	}))
	defer deadCDN.Close()

	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v.m4s":
			http.ServeContent(w, r, "v.m4s", time.Time{}, bytes.NewReader(videoFile))
		case "/a.m4s":
			http.ServeContent(w, r, "a.m4s", time.Time{}, bytes.NewReader(audioFile))
		case "/durl.mp4":
			w.Header().Set("Content-Length", fmt.Sprint(len(durlMP4)))
			_, _ = w.Write(durlMP4)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdn.Close()

	dlRoot := t.TempDir()
	origDownloadsDir := downloadsDir
	downloadsDir = func() (string, error) { return dlRoot, nil }
	t.Cleanup(func() { downloadsDir = origDownloadsDir })

	dashPlayback := func(bvid string, cid int64) bili.Playback {
		return bili.Playback{
			BVID:            bvid,
			CID:             cid,
			Quality:         120,
			QualityLabel:    "4K",
			Duration:        2 * time.Second,
			MediaHeaders:    map[string]string{"Referer": "https://www.bilibili.com/"},
			VIPProviderName: "大会员大号",
			DASH: &bili.DASHStream{
				Video: bili.DASHMedia{
					ID:         120,
					URLs:       []string{deadCDN.URL + "/v.m4s", cdn.URL + "/v.m4s"},
					Bandwidth:  2000000,
					Codecs:     "avc1.64001f",
					CodecID:    7,
					Width:      1280,
					Height:     720,
					InitRange:  vInitR,
					IndexRange: vIdxR,
				},
				Audio: &bili.DASHMedia{
					ID:         30280,
					URLs:       []string{deadCDN.URL + "/a.m4s", cdn.URL + "/a.m4s"},
					Bandwidth:  128000,
					Codecs:     "mp4a.40.2",
					InitRange:  aInitR,
					IndexRange: aIdxR,
				},
			},
		}
	}

	svc := &stubBiliService{
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			if bvid == "BV1multi0001" {
				return bili.VideoDetail{
					Video: bili.Video{
						AID: 200, BVID: "BV1multi0001", CID: 2001,
						Title: "Go语言实战/教程:全集?",
						Owner: bili.Author{MID: 88, Name: "讲师UP"},
					},
					Pages: []bili.Page{
						{CID: 2001, Index: 1, Part: "导言:环境搭建", Duration: 60 * time.Second},
						{CID: 2002, Index: 2, Part: "并发与通道", Duration: 120 * time.Second},
						{CID: 2003, Index: 3, Part: "实战项目*", Duration: 180 * time.Second},
					},
				}, nil
			}
			return bili.VideoDetail{
				Video: bili.Video{
					AID: 100, BVID: "BV1single001", CID: 1001,
					Title: "单P测试:4K样片?",
					Owner: bili.Author{MID: 66, Name: "画质UP"},
				},
				Pages: []bili.Page{{CID: 1001, Index: 1, Part: "P1", Duration: 2 * time.Second}},
			}, nil
		},
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			playURLCalls.Add(1)
			if cid == 2003 {
				// Exercise legacy single-URL durl MP4 fallback on P3.
				return bili.Playback{
					BVID:         bvid,
					CID:          cid,
					Quality:      64,
					QualityLabel: "720P",
					URL:          cdn.URL + "/durl.mp4",
					Duration:     180 * time.Second,
					MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
				}, nil
			}
			return dashPlayback(bvid, cid), nil
		},
	}

	a, tt, _ := newBiliTestApp(t, svc)
	a.loadDyDownloads()
	a.dl.gap = 5 * time.Millisecond
	tt.SetSize(1600, 960)
	a.switchMode(modeBili)

	// 1. Single-P video: clicking "下载" immediately muxes DASH fMP4 into Downloads/<净化标题>.mp4.
	a.biliOpenVideo(bili.Video{AID: 100, BVID: "BV1single001", CID: 1001, Title: "单P测试:4K样片?"})
	waitUntil(t, a, tt, "single-P detail loaded", func() bool {
		return a.bili.player != nil && a.bili.player.detailLoaded
	})
	tt.Frame()
	if err := tt.Click("下载"); err != nil {
		t.Fatalf("click single-P 下载: %v", err)
	}
	wantSingle := filepath.Join(dlRoot, "单P测试_4K样片_.mp4")
	waitUntil(t, a, tt, "single-P fMP4 saved", func() bool {
		j := a.dl.find(platformBili, "ugc:BV1single001:1001")
		info, err := os.Stat(wantSingle)
		return j != nil && j.Completed && err == nil && info.Size() > 100
	})
	rawSingle, err := os.ReadFile(wantSingle)
	if err != nil || len(rawSingle) < 16 || string(rawSingle[4:8]) != "ftyp" {
		t.Fatalf("expected valid muxed fMP4 at %s", wantSingle)
	}

	// Verify douyin-downloads.json persistence reloads platformBili jobs.
	reloaded := &app{settingsFile: a.settingsFile}
	reloaded.loadDyDownloads()
	if reloaded.dl.find(platformBili, "ugc:BV1single001:1001") == nil {
		t.Fatalf("expected platformBili job persisted and reloaded via loadDyDownloads")
	}

	// 2. Multi-P video: clicking "分 P 下载" opens picker; test 反选 -> 下载所选 (2) -> 下载全部.
	a.biliOpenVideo(bili.Video{AID: 200, BVID: "BV1multi0001", CID: 2001, Title: "Go语言实战/教程:全集?"})
	waitUntil(t, a, tt, "multi-P detail loaded", func() bool {
		bp := a.bili.player
		return bp != nil && bp.detailLoaded && len(bp.detail.Pages) == 3 && bp.comments != nil && bp.comments.loaded
	})
	tt.Frame()

	// Both the watch bar and 选集 drawer header expose "分 P 下载" / "下载全部".
	if !tt.HasText("分 P 下载") || !tt.HasText("下载全部") {
		t.Fatalf("expected 分 P 下载 and 下载全部 in watch page / 选集 drawer: %q", tt.Texts())
	}
	if err := tt.Click("分 P 下载"); err != nil {
		t.Fatalf("click 分 P 下载: %v", err)
	}
	tt.Frame()
	if !a.bili.dlPickerOpen || !tt.HasText("选择下载分 P / 剧集") || !tt.HasText("下载当前 P") || !tt.HasText("下载所选 (1)") {
		t.Fatalf("picker did not open with current P selected: %q", tt.Texts())
	}

	// Click "反选" -> P1 unchecked, P2 & P3 checked -> "下载所选 (2)".
	if err := tt.Click("反选"); err != nil {
		t.Fatalf("click 反选: %v", err)
	}
	tt.Frame()
	if !tt.HasText("下载所选 (2)") {
		t.Fatalf("expected 下载所选 (2) after 反选, got %q", tt.Texts())
	}
	beforeCalls := playURLCalls.Load()
	if err := tt.Click("下载所选 (2)"); err != nil {
		t.Fatalf("click 下载所选 (2): %v", err)
	}

	multiDir := filepath.Join(dlRoot, "Go语言实战_教程_全集_")
	wantP2 := filepath.Join(multiDir, "P02-并发与通道.mp4")
	wantP3 := filepath.Join(multiDir, "P03-实战项目_.mp4")
	waitUntil(t, a, tt, "selected multi-P P02 & P03 finished sequentially", func() bool {
		_, _, running := a.dl.biliBatch("bili-pages:BV1multi0001")
		_, err2 := os.Stat(wantP2)
		_, err3 := os.Stat(wantP3)
		return !running && err2 == nil && err3 == nil
	})
	tt.Frame()
	if gotP3, err := os.ReadFile(wantP3); err != nil || !bytes.Equal(gotP3, durlMP4) {
		t.Fatalf("expected P03 legacy durl payload to match")
	}
	if playURLCalls.Load()-beforeCalls < 2 {
		t.Fatalf("expected each batch job to resolve fresh PlayURL when starting")
	}

	// Clicking "下载全部" in the 选集 drawer header skips already-downloaded P02 & P03 and downloads remaining P01!
	if err := tt.Click("下载全部"); err != nil {
		t.Fatalf("click drawer 下载全部: %v", err)
	}
	wantP1 := filepath.Join(multiDir, "P01-导言_环境搭建.mp4")
	waitUntil(t, a, tt, "remaining P01 downloaded by 下载全部", func() bool {
		_, err1 := os.Stat(wantP1)
		return err1 == nil
	})

	// 3. PGC Bangumi episodes: downloads into Downloads/<番剧名>/第01集-<标题>.mp4.
	svc.pgcDetailFn = func(_ context.Context, seasonID, epID int64) (bili.PGCSeason, error) {
		return bili.PGCSeason{
			SeasonID: 9001,
			Title:    "凡人修仙传:年番",
			Episodes: []bili.PGCEpisode{
				{EPID: 7001, CID: 8001, Title: "1", LongTitle: "星海飞驰", Duration: 24 * time.Minute},
				{EPID: 7002, CID: 8002, Title: "2", LongTitle: "虚天殿开启", Duration: 24 * time.Minute},
			},
		}, nil
	}
	svc.pgcPlayURLFn = func(_ context.Context, epID, cid int64, _ int) (bili.Playback, error) {
		return dashPlayback(fmt.Sprintf("ep%d", epID), cid), nil
	}
	a.biliOpenPGC(9001, 7001, "凡人修仙传:年番", "")
	waitUntil(t, a, tt, "PGC season detail loaded", func() bool {
		return a.bili.player != nil && a.bili.player.pgc != nil && len(a.bili.player.pgc.Episodes) == 2
	})
	tt.Frame()
	if err := tt.Click("分 P 下载"); err != nil {
		t.Fatalf("click PGC 分 P 下载: %v", err)
	}
	tt.Frame()
	if err := tt.Click("下载当前 P"); err != nil {
		t.Fatalf("click PGC 下载当前 P: %v", err)
	}
	wantPGC1 := filepath.Join(dlRoot, "凡人修仙传_年番", "第01集-星海飞驰.mp4")
	waitUntil(t, a, tt, "PGC EP01 fMP4 saved", func() bool {
		info, err := os.Stat(wantPGC1)
		return err == nil && info.Size() > 100
	})
}

func TestBiliDownloadCoverDanmakuAndSubtitleSidecarsAndSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	videoFile, audioFile, vInitR, vIdxR, aInitR, aIdxR := buildTestBiliDASHFixture()
	singleCover := []byte("JPEG-BILI-SINGLE-COVER")
	pgcCover := []byte("JPEG-BILI-PGC-POSTER")

	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v.m4s":
			http.ServeContent(w, r, "v.m4s", time.Time{}, bytes.NewReader(videoFile))
		case "/a.m4s":
			http.ServeContent(w, r, "a.m4s", time.Time{}, bytes.NewReader(audioFile))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdn.Close()

	dlRoot := t.TempDir()
	origDownloadsDir := downloadsDir
	downloadsDir = func() (string, error) { return dlRoot, nil }
	t.Cleanup(func() { downloadsDir = origDownloadsDir })

	var failSidecars atomic.Bool
	dashPB := func(bvid string, cid int64) bili.Playback {
		return bili.Playback{
			BVID:         bvid,
			CID:          cid,
			Quality:      80,
			QualityLabel: "1080P",
			Duration:     2 * time.Second,
			MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
			DASH: &bili.DASHStream{
				Video: bili.DASHMedia{ID: 80, URLs: []string{cdn.URL + "/v.m4s"}, Bandwidth: 2000000, Codecs: "avc1.64001f", CodecID: 7, Width: 1280, Height: 720, InitRange: vInitR, IndexRange: vIdxR},
				Audio: &bili.DASHMedia{ID: 30280, URLs: []string{cdn.URL + "/a.m4s"}, Bandwidth: 128000, Codecs: "mp4a.40.2", InitRange: aInitR, IndexRange: aIdxR},
			},
		}
	}

	svc := &stubBiliService{
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			title := "单视频封面与字幕测试"
			if bvid == "BV1sideFail1" {
				title = "侧车失败不阻断测试"
			} else if bvid == "BV1sideOff01" {
				title = "关闭侧车测试"
			}
			return bili.VideoDetail{
				Video: bili.Video{
					AID: 300, BVID: bvid, CID: 3001,
					Title: title,
					Cover: "https://i0.hdslb.com/bfs/archive/single.jpg",
					Owner: bili.Author{MID: 9, Name: "测试UP"},
				},
				Pages: []bili.Page{{CID: 3001, Index: 1, Part: "P1", Duration: 2 * time.Second}},
			}, nil
		},
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			return dashPB(bvid, cid), nil
		},
		pgcDetailFn: func(_ context.Context, seasonID, epID int64) (bili.PGCSeason, error) {
			return bili.PGCSeason{
				SeasonID: 9901,
				Title:    "灵笼特别篇",
				Cover:    "https://i0.hdslb.com/bfs/bangumi/pgc.jpg",
				Episodes: []bili.PGCEpisode{
					{EPID: 7901, CID: 8901, BVID: "BV1pgcEp0001", Title: "1", LongTitle: "终章", Duration: 20 * time.Minute},
				},
			}, nil
		},
		pgcPlayURLFn: func(_ context.Context, epID, cid int64, _ int) (bili.Playback, error) {
			return dashPB("BV1pgcEp0001", cid), nil
		},
		fetchImageFn: func(u string) ([]byte, error) {
			if failSidecars.Load() {
				return nil, errors.New("cover cdn timeout")
			}
			if strings.Contains(u, "pgc.jpg") {
				return pgcCover, nil
			}
			return singleCover, nil
		},
		danmakuFn: func(_ context.Context, cid int64, _ time.Duration) ([]bili.Danmaku, error) {
			if failSidecars.Load() {
				return nil, errors.New("dm error")
			}
			return []bili.Danmaku{
				{ID: 501, At: 2500 * time.Millisecond, Mode: 1, Color: 0xFB7299, Text: "名场面打卡"},
			}, nil
		},
		playerInfoFn: func(_ context.Context, bvid string, cid int64) (bili.PlayerInfo, error) {
			if failSidecars.Load() {
				return bili.PlayerInfo{}, errors.New("sub info error")
			}
			return bili.PlayerInfo{
				Subtitles: []bili.SubtitleTrack{
					{ID: 1, Lang: "zh-CN", Label: "中文", URL: "https://aisubtitle.hdslb.com/zh.json"},
				},
			}, nil
		},
		fetchSubtitleFn: func(_ context.Context, rawURL string) ([]bili.SubtitleCue, error) {
			return []bili.SubtitleCue{
				{From: 1500 * time.Millisecond, To: 3250 * time.Millisecond, Text: "第一句字幕"},
			}, nil
		},
	}

	a, tt, _ := newBiliTestApp(t, svc)
	a.dl.gap = 5 * time.Millisecond
	tt.SetSize(1600, 960)

	// 1. Toggle both download sidecar settings via Settings search + UI and verify settings.json persistence.
	a.openSettings(settingsWatch)
	a.settingsQuery = "下载时保存"
	tt.Frame()
	if !tt.HasText("下载时保存封面") || !tt.HasText("下载时保存字幕与弹幕") {
		t.Fatalf("settings search missing download sidecar toggles: %q", tt.Texts())
	}
	if err := tt.Click("下载时保存封面开关"); err != nil {
		t.Fatalf("toggle DownloadCover: %v", err)
	}
	if err := tt.Click("下载时保存字幕与弹幕开关"); err != nil {
		t.Fatalf("toggle DownloadDanmakuSub: %v", err)
	}
	tt.Frame()
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings: %v", err)
	}
	reloaded := &app{}
	reloaded.loadSettings(a.settingsFile)
	if !reloaded.dl.saveCover || !reloaded.dl.saveDanmakuSub {
		t.Fatalf("download sidecar settings did not persist: cover=%v dmsub=%v", reloaded.dl.saveCover, reloaded.dl.saveDanmakuSub)
	}
	a.settingsOpen = false
	a.switchMode(modeBili)

	// 2. Single-P video with toggles ON writes .mp4 + .jpg + .xml + .zh-CN.srt.
	a.biliOpenVideo(bili.Video{AID: 300, BVID: "BV1sideOn001", CID: 3001, Title: "单视频封面与字幕测试"})
	waitUntil(t, a, tt, "single video detail loaded", func() bool {
		return a.bili.player != nil && a.bili.player.detailLoaded
	})
	a.biliDownloadCurrentPart(a.bili.player)
	singleMP4 := filepath.Join(dlRoot, "单视频封面与字幕测试.mp4")
	waitUntil(t, a, tt, "single video finished with sidecars", func() bool {
		j := a.dl.find(platformBili, "ugc:BV1sideOn001:3001")
		return j != nil && j.Completed && onDiskFile(singleMP4)
	})
	if got, err := os.ReadFile(filepath.Join(dlRoot, "单视频封面与字幕测试.jpg")); err != nil || !bytes.Equal(got, singleCover) {
		t.Fatalf("single video cover mismatch: err=%v got=%q", err, got)
	}
	if got, err := os.ReadFile(filepath.Join(dlRoot, "单视频封面与字幕测试.xml")); err != nil || !strings.Contains(string(got), "名场面打卡") {
		t.Fatalf("single video danmaku xml mismatch: err=%v got=%q", err, got)
	}
	if got, err := os.ReadFile(filepath.Join(dlRoot, "单视频封面与字幕测试.ass")); err != nil || !strings.Contains(string(got), "PlayResX: 1920") || !strings.Contains(string(got), "名场面打卡") {
		t.Fatalf("single video danmaku ass mismatch: err=%v got=%q", err, got)
	}
	if got, err := os.ReadFile(filepath.Join(dlRoot, "单视频封面与字幕测试.zh-CN.srt")); err != nil || !strings.Contains(string(got), "00:00:01,500 --> 00:00:03,250") || !strings.Contains(string(got), "第一句字幕") {
		t.Fatalf("single video subtitle srt mismatch: err=%v got=%q", err, got)
	}

	// 3. PGC Bangumi with toggles ON writes <番剧名>/poster.jpg + episode .mp4/.xml/.zh-CN.srt.
	a.biliOpenPGC(9901, 7901, "灵笼特别篇", "")
	waitUntil(t, a, tt, "pgc loaded", func() bool {
		return a.bili.player != nil && a.bili.player.pgc != nil && len(a.bili.player.pgc.Episodes) == 1
	})
	a.biliDownloadCurrentPart(a.bili.player)
	pgcDir := filepath.Join(dlRoot, "灵笼特别篇")
	pgcMP4 := filepath.Join(pgcDir, "第01集-终章.mp4")
	waitUntil(t, a, tt, "pgc ep finished with sidecars", func() bool {
		j := a.dl.find(platformBili, "pgc:7901:8901")
		return j != nil && j.Completed && onDiskFile(pgcMP4)
	})
	if got, err := os.ReadFile(filepath.Join(pgcDir, "poster.jpg")); err != nil || !bytes.Equal(got, pgcCover) {
		t.Fatalf("pgc poster.jpg mismatch: err=%v got=%q", err, got)
	}
	if !onDiskFile(filepath.Join(pgcDir, "第01集-终章.xml")) || !onDiskFile(filepath.Join(pgcDir, "第01集-终章.zh-CN.srt")) {
		t.Fatalf("pgc episode missing xml or srt sidecar")
	}

	// 4. Sidecar errors must never fail the video download itself.
	failSidecars.Store(true)
	a.biliOpenVideo(bili.Video{AID: 301, BVID: "BV1sideFail1", CID: 3001, Title: "侧车失败不阻断测试"})
	waitUntil(t, a, tt, "fail-sidecar video loaded", func() bool {
		return a.bili.player != nil && a.bili.player.detailLoaded && a.bili.player.video.BVID == "BV1sideFail1"
	})
	a.biliDownloadCurrentPart(a.bili.player)
	failMP4 := filepath.Join(dlRoot, "侧车失败不阻断测试.mp4")
	waitUntil(t, a, tt, "video succeeds despite sidecar errors", func() bool {
		j := a.dl.find(platformBili, "ugc:BV1sideFail1:3001")
		return j != nil && j.cancel == nil
	})
	if j := a.dl.find(platformBili, "ugc:BV1sideFail1:3001"); j == nil || !j.Completed || !onDiskFile(failMP4) {
		t.Fatalf("expected video download to succeed despite sidecar failure: %+v", j)
	}

	// 5. Turning both toggles OFF skips all sidecars cleanly.
	failSidecars.Store(false)
	a.dl.saveCover = false
	a.dl.saveDanmakuSub = false
	a.biliOpenVideo(bili.Video{AID: 302, BVID: "BV1sideOff01", CID: 3001, Title: "关闭侧车测试"})
	waitUntil(t, a, tt, "off-sidecar video loaded", func() bool {
		return a.bili.player != nil && a.bili.player.detailLoaded && a.bili.player.video.BVID == "BV1sideOff01"
	})
	a.biliDownloadCurrentPart(a.bili.player)
	waitUntil(t, a, tt, "off-sidecar video finished", func() bool {
		j := a.dl.find(platformBili, "ugc:BV1sideOff01:3001")
		return j != nil && j.Completed
	})
	for _, forbidden := range []string{
		filepath.Join(dlRoot, "关闭侧车测试.jpg"),
		filepath.Join(dlRoot, "关闭侧车测试.xml"),
		filepath.Join(dlRoot, "关闭侧车测试.ass"),
		filepath.Join(dlRoot, "关闭侧车测试.zh-CN.srt"),
	} {
		if onDiskFile(forbidden) {
			t.Fatalf("expected no sidecar when toggles off, found %s", forbidden)
		}
	}

	// 6. Verify WebVTT -> SRT conversion helper for TikTok/Douyin captions.
	vtt := []byte("WEBVTT\n\n00:00:01.200 --> 00:00:03.450 align:middle\nHello world\n")
	srt := string(formatSRT(parseWebVTTToSRT(vtt)))
	if !strings.Contains(srt, "00:00:01,200 --> 00:00:03,450\nHello world") {
		t.Fatalf("unexpected WebVTT->SRT output: %q", srt)
	}
}

// buildTestBiliDASHFixture constructs a minimal valid ISO-BMFF AVC video + AAC audio
// DASH pair (ftyp + moov + sidx + 1 moof/mdat fragment each) for app-layer download tests.
func buildTestBiliDASHFixture() (videoFile, audioFile []byte, vInitR, vIdxR, aInitR, aIdxR string) {
	box := func(typ string, body []byte) []byte {
		out := make([]byte, 8+len(body))
		binary.BigEndian.PutUint32(out[:4], uint32(8+len(body)))
		copy(out[4:8], typ)
		copy(out[8:], body)
		return out
	}
	fullBox := func(typ string, ver byte, flags uint32, body []byte) []byte {
		b := make([]byte, 4+len(body))
		b[0] = ver
		b[1] = byte(flags >> 16)
		b[2] = byte(flags >> 8)
		b[3] = byte(flags)
		copy(b[4:], body)
		return box(typ, b)
	}
	makeInit := func(trackID, timescale uint32, handler string, entry []byte) []byte {
		ftyp := box("ftyp", []byte("isom\x00\x00\x02\x00isomiso6dash"))
		mvhdBody := make([]byte, 96)
		binary.BigEndian.PutUint32(mvhdBody[8:12], timescale)
		binary.BigEndian.PutUint32(mvhdBody[92:96], trackID+1)
		tkhdBody := make([]byte, 80)
		binary.BigEndian.PutUint32(tkhdBody[8:12], trackID)
		if handler == "vide" {
			binary.BigEndian.PutUint32(tkhdBody[72:76], 1280<<16)
			binary.BigEndian.PutUint32(tkhdBody[76:80], 720<<16)
		}
		mdhdBody := make([]byte, 20)
		binary.BigEndian.PutUint32(mdhdBody[8:12], timescale)
		hdlrBody := make([]byte, 21)
		copy(hdlrBody[4:8], handler)
		stsdBody := make([]byte, 4+len(entry))
		binary.BigEndian.PutUint32(stsdBody[:4], 1)
		copy(stsdBody[4:], entry)
		stbl := box("stbl", bytes.Join([][]byte{
			fullBox("stsd", 0, 0, stsdBody),
			fullBox("stts", 0, 0, make([]byte, 4)),
			fullBox("stsc", 0, 0, make([]byte, 4)),
			fullBox("stsz", 0, 0, make([]byte, 8)),
			fullBox("stco", 0, 0, make([]byte, 4)),
		}, nil))
		minf := box("minf", stbl)
		mdia := box("mdia", bytes.Join([][]byte{
			fullBox("mdhd", 0, 0, mdhdBody),
			fullBox("hdlr", 0, 0, hdlrBody),
			minf,
		}, nil))
		trak := box("trak", append(fullBox("tkhd", 0, 3, tkhdBody), mdia...))
		trexBody := make([]byte, 20)
		binary.BigEndian.PutUint32(trexBody[0:4], trackID)
		binary.BigEndian.PutUint32(trexBody[4:8], 1)
		binary.BigEndian.PutUint32(trexBody[8:12], timescale)
		mvex := box("mvex", fullBox("trex", 0, 0, trexBody))
		moov := box("moov", bytes.Join([][]byte{fullBox("mvhd", 0, 0, mvhdBody), trak, mvex}, nil))
		return append(ftyp, moov...)
	}
	makeSIDX := func(timescale, dur, fragSize uint32) []byte {
		b := make([]byte, 20+12)
		binary.BigEndian.PutUint32(b[0:4], 1)          // reference_ID
		binary.BigEndian.PutUint32(b[4:8], timescale)  // timescale
		binary.BigEndian.PutUint32(b[8:12], 0)         // earliest_presentation_time
		binary.BigEndian.PutUint32(b[12:16], 0)        // first_offset
		binary.BigEndian.PutUint16(b[18:20], 1)        // reference_count = 1
		binary.BigEndian.PutUint32(b[20:24], fragSize) // reference_type=0 + referenced_size
		binary.BigEndian.PutUint32(b[24:28], dur)      // subsegment_duration
		binary.BigEndian.PutUint32(b[28:32], 0x90000000)
		return fullBox("sidx", 0, 0, b)
	}
	makeFrag := func(trackID, sampleDur uint32, payload []byte) []byte {
		mfhd := make([]byte, 4)
		binary.BigEndian.PutUint32(mfhd, 1)
		tfhd := make([]byte, 4)
		binary.BigEndian.PutUint32(tfhd, trackID)
		tfdt := make([]byte, 8)
		trun := make([]byte, 8+8)
		binary.BigEndian.PutUint32(trun[0:4], 1)
		// data_offset patched below once moof size is known
		binary.BigEndian.PutUint32(trun[8:12], sampleDur)
		binary.BigEndian.PutUint32(trun[12:16], uint32(len(payload)))
		buildMoof := func(dataOff int32) []byte {
			binary.BigEndian.PutUint32(trun[4:8], uint32(dataOff))
			traf := box("traf", bytes.Join([][]byte{
				fullBox("tfhd", 0, 0, tfhd),
				fullBox("tfdt", 1, 0, tfdt),
				fullBox("trun", 0, 0x000301, trun),
			}, nil))
			return box("moof", append(fullBox("mfhd", 0, 0, mfhd), traf...))
		}
		moof0 := buildMoof(0)
		moof := buildMoof(int32(len(moof0) + 8))
		return append(moof, box("mdat", payload)...)
	}

	// AVC1 visual sample entry (78-byte VisualSampleEntry header + avcC)
	sps := []byte{0x67, 0x64, 0x00, 0x1f, 0xac, 0xd9, 0x40, 0x50, 0x05, 0xbb, 0x01, 0x10, 0x00, 0x00, 0x03, 0x00, 0x10, 0x00, 0x00, 0x03, 0x03, 0xc0, 0xf1, 0x83, 0x19, 0x60}
	pps := []byte{0x68, 0xeb, 0xe3, 0xcb, 0x22, 0xc0}
	avcC := []byte{1, 0x64, 0x00, 0x1f, 0xff, 0xe1, byte(len(sps) >> 8), byte(len(sps))}
	avcC = append(avcC, sps...)
	avcC = append(avcC, 1, byte(len(pps)>>8), byte(len(pps)))
	avcC = append(avcC, pps...)
	vEntryBody := make([]byte, 78)
	binary.BigEndian.PutUint16(vEntryBody[6:8], 1)
	binary.BigEndian.PutUint16(vEntryBody[24:26], 1280)
	binary.BigEndian.PutUint16(vEntryBody[26:28], 720)
	vEntry := box("avc1", append(vEntryBody, box("avcC", avcC)...))

	vInit := makeInit(1, 90000, "vide", vEntry)
	idr := []byte{0x65, 0x88, 0x84, 0x00, 0x10}
	vSample := make([]byte, 4+len(idr))
	binary.BigEndian.PutUint32(vSample[:4], uint32(len(idr)))
	copy(vSample[4:], idr)
	vFrag := makeFrag(1, 180000, vSample)
	vSidx := makeSIDX(90000, 180000, uint32(len(vFrag)))
	videoFile = bytes.Join([][]byte{vInit, vSidx, vFrag}, nil)
	vInitR = fmt.Sprintf("0-%d", len(vInit)-1)
	vIdxR = fmt.Sprintf("%d-%d", len(vInit), len(vInit)+len(vSidx)-1)

	// MP4A audio sample entry (28-byte AudioSampleEntry header + esds for 48kHz stereo AAC-LC)
	esdsPayload := []byte{
		0x03, 0x19, 0x00, 0x01, 0x00,
		0x04, 0x11, 0x40, 0x15, 0x00, 0x00, 0x00, 0x00, 0x01, 0xf4, 0x00, 0x00, 0x01, 0xf4, 0x00,
		0x05, 0x02, 0x11, 0x90,
		0x06, 0x01, 0x02,
	}
	aEntryBody := make([]byte, 28)
	binary.BigEndian.PutUint16(aEntryBody[6:8], 1)
	binary.BigEndian.PutUint16(aEntryBody[16:18], 2)
	binary.BigEndian.PutUint16(aEntryBody[18:20], 16)
	binary.BigEndian.PutUint32(aEntryBody[24:28], 48000<<16)
	aEntry := box("mp4a", append(aEntryBody, fullBox("esds", 0, 0, esdsPayload)...))

	aInit := makeInit(2, 48000, "soun", aEntry)
	aFrag := makeFrag(2, 96000, []byte{0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c})
	aSidx := makeSIDX(48000, 96000, uint32(len(aFrag)))
	audioFile = bytes.Join([][]byte{aInit, aSidx, aFrag}, nil)
	aInitR = fmt.Sprintf("0-%d", len(aInit)-1)
	aIdxR = fmt.Sprintf("%d-%d", len(aInit), len(aInit)+len(aSidx)-1)
	return
}
