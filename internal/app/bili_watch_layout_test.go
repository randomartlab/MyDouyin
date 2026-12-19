package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/bili"

	"github.com/egoist/mygo/ui"
)

func TestBiliWatchImmersiveToggleAndDockHide(t *testing.T) {
	t.Parallel()
	var (
		mu        sync.Mutex
		laterBVID string
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 1, Name: "测试号"},
		addWatchLaterFn: func(_ context.Context, bvid string) error {
			mu.Lock()
			laterBVID = bvid
			mu.Unlock()
			return nil
		},
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	a, tt := newBiliPlayingApp(t, svc)
	a.settingsFile = cfgPath
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{
			AID: 300, BVID: bvid, CID: 3001,
			Title:    "沉浸布局测试片",
			Desc:     "这是第一行简介\n这是第二行简介\n这是第三行简介\n这是第四行简介\n这是第五行简介",
			Duration: 10 * time.Minute,
			Owner:    bili.Author{MID: 9, Name: "央视新闻"},
			Stat:     bili.Stat{View: 202000, Danmaku: 947, Like: 10000, Coin: 573, Favorite: 1709},
		}
		return bili.VideoDetail{
			Video: v,
			Pages: []bili.Page{{CID: 3001, Index: 1, Duration: 10 * time.Minute}},
			Tags:  []string{"世界周刊", "国际观察"},
		}, nil
	}
	a.biliLoadDetail(a.bili.player)
	waitUntil(t, a, tt, "detail loaded", func() bool { return tt.HasText("沉浸布局测试片") && tt.HasText("世界周刊") })

	// Wide 1920x1080 in default classic mode keeps dock visible and uses wide watch inset
	// (no legacy 1500px centered wings), while leaving biliPageInset untouched.
	if got := biliPageInset(2560); got <= 400 {
		t.Fatalf("biliPageInset(2560) = %v, expected legacy cap preserved", got)
	}
	tt.SetSize(1920, 1080)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("首页"); !ok {
		t.Fatalf("expected left dock visible in classic watch mode")
	}
	classicDm, ok := tt.Access("弹幕输入框")
	if !ok {
		t.Fatalf("classic danmaku input missing")
	}
	if classicDm.Bounds.X > 320 {
		t.Fatalf("classic watch mode still overly inset at X=%v", classicDm.Bounds.X)
	}

	// Switch to immersive layout via top-bar segmented pill.
	if err := tt.Click("沉浸布局"); err != nil {
		t.Fatalf("click 沉浸布局: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if !a.biliImmersiveWatch() {
		t.Fatalf("biliWatchLayout = %q, want immersive", a.biliWatchLayout)
	}
	// Left dock is auto-hidden in immersive watch mode, letting the stage & danmaku bar
	// reclaim the left edge and stretch taller down to the bottom of the window.
	if _, ok := tt.Access("首页"); ok {
		t.Fatalf("left dock should hide in immersive watch mode")
	}
	immDm, ok := tt.Access("弹幕输入框")
	if !ok {
		t.Fatalf("immersive danmaku input missing")
	}
	if immDm.Bounds.X >= classicDm.Bounds.X {
		t.Fatalf("immersive mode should reclaim left dock space: immX=%v classicX=%v", immDm.Bounds.X, classicDm.Bounds.X)
	}
	if immDm.Bounds.Y <= classicDm.Bounds.Y+40 {
		t.Fatalf("immersive stage should sit taller above bottom danmaku bar: immY=%v classicY=%v", immDm.Bounds.Y, classicDm.Bounds.Y)
	}

	// #295: the side panel opens on 评论 with no meta block over it; the title
	// shows once, in the top bar. 详情 holds the actions, synopsis and tags.
	if a.bili.player.drawerTab != biliDrawerTabComments {
		t.Fatalf("immersive panel opens on tab %d, want 评论", a.bili.player.drawerTab)
	}
	if n := countText(tt, "沉浸布局测试片"); n != 1 {
		t.Fatalf("immersive title shown %d times, want 1 (the top bar): %q", n, tt.Texts())
	}
	if _, ok := tt.Access("稍后再看"); ok {
		t.Fatal("稍后再看 shows over the comments, want it in 详情")
	}
	if err := tt.Click("详情"); err != nil {
		t.Fatalf("click 详情: %v", err)
	}
	tt.Frame()
	if n := countText(tt, "沉浸布局测试片"); n != 2 {
		t.Fatalf("详情 with the top bar shows the title %d times, want 2", n)
	}
	if !tt.HasText("世界周刊") {
		t.Fatalf("详情 has no tags: %q", tt.Texts())
	}
	if err := tt.Click("稍后再看"); err != nil {
		t.Fatalf("immersive sidebar 稍后再看 click failed: %v", err)
	}
	waitUntil(t, a, tt, "watch later added from immersive sidebar", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return laterBVID != ""
	})
	if err := tt.Click("展开"); err != nil {
		t.Fatalf("immersive 展开 click failed: %v", err)
	}
	tt.Frame()
	if !a.bili.player.descOpen {
		t.Fatalf("expected immersive 简介 to expand on click")
	}

	// Portrait / commentsBelow (#207) hides the layout toggle and preserves the left dock.
	a.commentsBelow = true
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("沉浸布局"); ok {
		t.Fatalf("expected layout toggle hidden when commentsBelow is enabled")
	}
	if _, ok := tt.Access("首页"); !ok {
		t.Fatalf("expected left dock kept visible when commentsBelow is enabled")
	}
	a.commentsBelow = false
	tt.Frame()
	tt.Frame()

	// Closing the sidebar keeps the title accessible in the top bar and exposes 展开侧栏 in the danmaku bar.
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatalf("收起侧栏 failed: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if a.bili.player.drawerOpen {
		t.Fatalf("expected sidebar closed")
	}
	if !tt.HasText("沉浸布局测试片") {
		t.Fatalf("expected top bar fallback title when immersive sidebar is closed")
	}
	if err := tt.Click("展开侧栏"); err != nil {
		t.Fatalf("展开侧栏 from danmaku bar failed: %v", err)
	}
	tt.Frame()
	if !a.bili.player.drawerOpen {
		t.Fatalf("expected sidebar reopened")
	}

	// Layout choice persists through settings save/reload.
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings: %v", err)
	}
	reloaded := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	reloaded.loadSettings(cfgPath)
	if !reloaded.biliImmersiveWatch() {
		t.Fatalf("reloaded biliWatchLayout = %q, want immersive", reloaded.biliWatchLayout)
	}

	// Clicking 经典布局 restores classic mode and brings back the left dock.
	if err := tt.Click("经典布局"); err != nil {
		t.Fatalf("click 经典布局: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if a.biliImmersiveWatch() {
		t.Fatalf("expected classic layout restored")
	}
	if _, ok := tt.Access("首页"); !ok {
		t.Fatalf("expected left dock restored in classic mode")
	}
	// Classic has no 详情: the panel left on it falls back to 评论, under the UP card.
	if a.bili.player.drawerTab != biliDrawerTabComments {
		t.Fatalf("classic panel on tab %d, want 评论", a.bili.player.drawerTab)
	}
	if _, ok := tt.Access("详情"); ok {
		t.Fatal("classic panel shows 详情")
	}
	if _, ok := tt.Access("相关推荐"); !ok {
		t.Fatalf("classic panel lost 相关推荐: %q", tt.Texts())
	}
}

func countText(tt interface{ Texts() []string }, want string) int {
	n := 0
	for _, s := range tt.Texts() {
		if s == want {
			n++
		}
	}
	return n
}

// #295: in 沉浸 the panel's five tabs and its × sit on one line inside the
// narrowest panel, 选集 among them for a video in parts.
func TestBiliImmersiveTabsFitThePanel(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 300, BVID: bvid, CID: 3001, Title: "分P沉浸测试", Duration: time.Minute}
		return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 3001, Index: 1, Part: "上"}, {CID: 3002, Index: 2, Part: "下"}}}, nil
	}
	a.biliLoadDetail(a.bili.player)
	waitUntil(t, a, tt, "parts loaded", func() bool { return len(a.bili.player.detail.Pages) == 2 })
	a.bili.player.comments.total = 12345
	a.biliWatchLayout = "immersive"
	tt.SetSize(1100, 760) // sideW's narrowest panel, 340
	tt.Frame()
	tt.Frame()
	const winW = 1100
	left, right := float32(winW-14-sideW(winW)), float32(winW-14) // the row's right padding
	close, ok := tt.Access("收起侧栏")
	if !ok {
		t.Fatalf("no × on the immersive tabs: %q", tt.Texts())
	}
	lineY := close.Bounds.Y + close.Bounds.H/2
	for _, name := range []string{"详情", "选集 2", "评论 1.2万", "推荐", "弹幕", "收起侧栏"} {
		ai, ok := tt.Access(name)
		if !ok {
			t.Fatalf("%s missing from the immersive tabs: %q", name, tt.Texts())
		}
		b := ai.Bounds
		if b.X < left || b.X+b.W > right+0.5 || b.Y > lineY || b.Y+b.H < lineY {
			t.Fatalf("%s at %+v, off the panel's tab line (x %v..%v, y %v)", name, b, left, right, lineY)
		}
	}
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.bili.player.drawerOpen {
		t.Fatal("× left the panel open")
	}
}

// #296: out of 网页全屏 the bar under the video has no 收起栏 / 展开栏 (the
// panel's × and 展开侧栏 under the video do that); in it, the bar keeps it.
func TestBiliBarDrawerToggleOnlyInTheater(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	waitUntil(t, a, tt, "stream", func() bool { return a.bili.player.pl.vp != nil })
	a.bili.player.paused = true // the bar stays
	tt.SetSize(1400, 860)
	for _, immersive := range []string{"", "immersive"} {
		a.biliWatchLayout = immersive
		a.bili.player.drawerOpen = true
		tt.Frame()
		tt.Frame()
		if _, ok := tt.Access("切换侧栏"); ok {
			t.Fatalf("layout %q: the bar has 收起栏 beside the panel's ×", immersive)
		}
		if err := tt.Click("收起侧栏"); err != nil {
			t.Fatalf("layout %q: %v", immersive, err)
		}
		tt.Frame()
		if _, ok := tt.Access("切换侧栏"); ok {
			t.Fatalf("layout %q: the bar has 展开栏 with the panel closed", immersive)
		}
		openBtn, ok := tt.Access("展开侧栏")
		if !ok {
			t.Fatalf("layout %q: 展开侧栏 missing", immersive)
		}
		dmIn, ok := tt.Access("弹幕输入框")
		if !ok {
			t.Fatalf("layout %q: 弹幕输入框 missing", immersive)
		}
		openMid := openBtn.Bounds.Y + openBtn.Bounds.H/2
		dmMid := dmIn.Bounds.Y + dmIn.Bounds.H/2
		if dy := openMid - dmMid; dy < -4 || dy > 4 || openBtn.Bounds.X <= dmIn.Bounds.X {
			t.Fatalf("layout %q: 展开侧栏 (%+v) should sit beside 弹幕输入框 (%+v) in the danmaku bar", immersive, openBtn.Bounds, dmIn.Bounds)
		}
		if err := tt.Click("展开侧栏"); err != nil {
			t.Fatalf("layout %q: %v", immersive, err)
		}
		tt.Frame()
		if !a.bili.player.drawerOpen {
			t.Fatalf("layout %q: 展开侧栏 left the panel closed", immersive)
		}
	}
	a.theater = true
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("切换侧栏"); !ok {
		t.Fatal("网页全屏's bar lost 收起栏")
	}
}

// biliPipApp is a B 站 video in two parts playing at 10s, its bullet comments
// due then, as 小窗 is to take it.
func biliPipApp(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 300, BVID: bvid, CID: 3001, Title: "小窗测试片", Duration: 3 * time.Minute}
		return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 3001, Index: 1, Part: "上", Duration: 3 * time.Minute}, {CID: 3002, Index: 2, Part: "下", Duration: 3 * time.Minute}}}, nil
	}
	a.biliLoadDetail(a.bili.player)
	waitUntil(t, a, tt, "parts and stream", func() bool {
		bp := a.bili.player
		return len(bp.detail.Pages) == 2 && bp.pl.vp != nil && !bp.loading
	})
	biliAt(a.bili.player, 10*time.Second)
	return a, tt
}

func biliAt(bp *biliPlayer, at time.Duration) {
	fp := bp.pl.vp.(*fakeHGVideoPlayer)
	fp.mu.Lock()
	fp.pos, fp.playing = at, true
	fp.mu.Unlock()
	bp.paused, bp.dmLoading, bp.dmLoaded = false, false, true
	bp.danmaku = []bili.Danmaku{{At: 9500 * time.Millisecond, Text: "前方高能"}, {At: 9800 * time.Millisecond, Text: "好看"}}
	bp.dm = dmField{}
}

// #297: the bar's 小窗 takes the video there, with its progress, 上一集 and
// 下一集 for a video in parts, and its bullet comments, which the main
// window, showing 小窗播放中, flies no more; 下一集 keeps 小窗 open.
func TestBiliPipPlaysTheVideo(t *testing.T) {
	t.Parallel()
	a, tt := biliPipApp(t)
	bp := a.bili.player
	bp.paused = true // the bar stays
	tt.Frame()
	if err := tt.Click("小窗"); err != nil {
		t.Fatalf("小窗: %v", err)
	}
	if !a.pipOn {
		t.Fatal("小窗 did not open")
	}
	biliAt(bp, 10*time.Second)
	tt.Frame()
	if !tt.HasText("小窗播放中") {
		t.Fatalf("the main window shows no 小窗播放中: %q", tt.Texts())
	}
	if _, ok := tt.Access("旋转画面"); ok {
		t.Fatal("旋转画面 over 小窗播放中")
	}
	if n := len(bp.dm.lane); n != 0 {
		t.Fatalf("the main window flies %d comments with 小窗 on", n)
	}

	pt := newPipTester(a, 480, 270)
	pt.Move(240, 100)
	pt.Frame()
	if n := len(bp.dm.lane); n != 2 {
		t.Fatalf("小窗 flies %d comments, want 2", n)
	}
	if !pt.HasText("小窗测试片 · P1") {
		t.Fatalf("小窗's title: %q", pt.Texts())
	}
	if _, ok := pt.Find("进度"); !ok {
		t.Fatalf("no progress in 小窗: %q", pt.Texts())
	}
	if ai, ok := pt.Access("上一集"); !ok || !ai.Disabled {
		t.Fatalf("上一集 on P1: %+v, found %v", ai, ok)
	}
	if err := pt.Click("暂停"); err != nil {
		t.Fatal(err)
	}
	if !bp.paused {
		t.Fatal("小窗's 暂停 left the video playing")
	}
	if err := pt.Click("下一集"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if a.bili.player.partIdx != 1 || !a.pipOn {
		t.Fatalf("下一集: part %d, 小窗 %v", a.bili.player.partIdx, a.pipOn)
	}
	if a.bili.player.pl.vp == nil && !pt.HasText("正在解析 B 站播放流…") {
		t.Fatalf("小窗 loading P2: %q", pt.Texts())
	}
	waitUntil(t, a, tt, "P2 streams", func() bool { return a.bili.player.pl.vp != nil && !a.bili.player.loading })
	pt.Frame()
	if !pt.HasText("小窗测试片 · P2") || pt.HasText("在主窗口里选一个视频播放") {
		t.Fatalf("小窗 on P2: %q", pt.Texts())
	}

	if err := tt.Click("回到这里播放"); err != nil {
		t.Fatal(err)
	}
	if a.pipOn {
		t.Fatal("回到这里播放 left 小窗 open")
	}
}

// #297: with the main window minimized under 小窗, the video moves on to its
// next part as one ends, as its stage would.
func TestBiliPipFollowsWhileMinimized(t *testing.T) {
	t.Parallel()
	a, tt := biliPipApp(t)
	a.autoNext = true
	a.biliAutoNext = true // B 站 has its own 连播 (#949)
	a.setPip(true)
	bp := a.bili.player
	biliAt(bp, bp.duration())
	a.followVideo()
	if !bp.finished {
		t.Fatal("followVideo did not see P1 end")
	}
	waitUntil(t, a, tt, "P2 under 小窗", func() bool { return a.bili.player.partIdx == 1 && a.pipOn })
}

// #297: 小窗 closes as the player goes (back, another mode), and 自动小窗播放
// takes a B 站 video there as the user leaves the app.
func TestBiliPipLeavesWithThePlayer(t *testing.T) {
	t.Parallel()
	a, tt := biliPipApp(t)
	a.blurAction = blurPip
	a.leftApp()
	if !a.pipOn {
		t.Fatal("left the app with 自动小窗播放, 小窗 did not open")
	}
	a.cameBack()
	if a.pipOn {
		t.Fatal("came back, 小窗 stays")
	}

	a.setPip(true)
	if err := tt.Click("返回"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.pipOn {
		t.Fatal("back from the player, 小窗 stays")
	}

	a.biliOpenVideo(bili.Video{AID: 301, BVID: "BV1cm0000002", CID: 3011, Title: "第二个", Duration: time.Minute})
	tt.Frame()
	a.setPip(true)
	a.switchMode(modeDouyin)
	if a.pipOn {
		t.Fatal("left B 站, 小窗 stays")
	}
}

func TestBiliLiveTriesNextURLAfterAsyncFailure(t *testing.T) {
	svc := &stubBiliService{livePlayURLFn: func(context.Context, int64, int) (bili.LivePlayback, error) {
		return bili.LivePlayback{RoomID: 7, LiveStatus: 1, URLs: []string{"https://a/live.m3u8", "https://b/live.flv"}}, nil
	}}
	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliOpenLive(bili.LiveRoom{RoomID: 7, Title: "音乐直播"})
	lp := a.bili.live
	waitUntil(t, a, tt, "first line opened", func() bool { return lp.pl.vp != nil })
	opened.at(0).setErr(fmt.Errorf("decoder rejected stream"))
	tt.Frame()
	if !lp.loading && lp.pl.stream == 0 {
		t.Fatal("stayed on failed line")
	}
	waitUntil(t, a, tt, "second line playing", func() bool { return lp.pl.vp != nil && lp.pl.vp.Playing() })
	if lp.pl.stream != 1 || opened.at(1).url != "https://b/live.flv" {
		t.Fatalf("wrong fallback line %d", lp.pl.stream)
	}
}

// #297: a live room plays in 小窗 too, with its bullet comments and no
// progress or episodes; leaving the room closes it.
func TestBiliLivePip(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.livePlayURLFn = func(_ context.Context, roomID int64, _ int) (bili.LivePlayback, error) {
		return bili.LivePlayback{RoomID: roomID, LiveStatus: 1, Quality: 10000, QualityLabel: "原画", URLs: []string{"https://live.example/a.flv"}}, nil
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliOpenLive(bili.LiveRoom{RoomID: 7, Title: "深夜电台", UName: "主播"})
	waitUntil(t, a, tt, "live playing", func() bool { return a.bili.live != nil && a.bili.live.pl.vp != nil && !a.bili.live.loading })
	lp := a.bili.live
	lp.paused = true // the bar stays
	tt.SetSize(1400, 860)
	tt.Frame()
	if _, ok := tt.Access("切换侧栏"); ok {
		t.Fatal("#296: the live bar has 收起栏 out of 网页全屏")
	}
	if err := tt.Click("小窗"); err != nil {
		t.Fatalf("live 小窗: %v", err)
	}
	if !a.pipOn {
		t.Fatal("live 小窗 did not open")
	}
	lp.paused = false
	lp.startedAt = time.Now().Add(-10 * time.Second)
	lp.screenDMs = []bili.Danmaku{{At: 9500 * time.Millisecond, Text: "晚上好"}}
	lp.dm = dmField{}
	tt.Frame()
	if !tt.HasText("小窗播放中") || len(lp.dm.lane) != 0 {
		t.Fatalf("main window under live 小窗: %d comments, %q", len(lp.dm.lane), tt.Texts())
	}
	pt := newPipTester(a, 480, 270)
	pt.Move(240, 100)
	pt.Frame()
	if len(lp.dm.lane) != 1 || !pt.HasText("深夜电台") {
		t.Fatalf("live 小窗: %d comments, %q", len(lp.dm.lane), pt.Texts())
	}
	for _, gone := range []string{"进度", "上一集", "下一集"} {
		if _, ok := pt.Access(gone); ok {
			t.Fatalf("live 小窗 has %s", gone)
		}
	}
	if err := pt.Click("暂停"); err != nil {
		t.Fatal(err)
	}
	if !lp.paused {
		t.Fatal("live 小窗's 暂停 left it playing")
	}
	a.biliPop()
	if a.pipOn {
		t.Fatal("left the live room, 小窗 stays")
	}
}

func TestBiliWindowsImmersiveDrawerClearsCaptionButtons(t *testing.T) {
	t.Parallel()
	newSeasonPlayingApp := func(t *testing.T) (*app, *ui.Tester) {
		t.Helper()
		svc := &stubBiliService{}
		a, tt := newBiliPlayingApp(t, svc)
		svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			v := bili.Video{AID: 300, BVID: bvid, CID: 3001, Title: "Windows标题栏避让测试", Duration: 2 * time.Minute}
			return bili.VideoDetail{
				Video: v,
				Pages: []bili.Page{{CID: 3001, Index: 1, Part: "正片", Duration: 2 * time.Minute}},
				Season: &bili.Season{
					ID:    1,
					Title: "测试合集",
					Episodes: []bili.SeasonEpisode{
						{AID: 300, BVID: bvid, CID: 3001, Title: "第一集", Duration: 2 * time.Minute},
						{AID: 301, BVID: "BV1cm0000002", CID: 3002, Title: "第二集", Duration: 2 * time.Minute},
					},
				},
			}, nil
		}
		a.biliLoadDetail(a.bili.player)
		waitUntil(t, a, tt, "season loaded", func() bool { return a.bili.player.detail.Season != nil })
		return a, tt
	}

	bars := []struct {
		name string
		bar  ui.TitleBar
	}{
		{"win56", ui.TitleBar{Height: 56, Right: 138, Bottom: 56}},
		{"win36", ui.TitleBar{Height: 36, Right: 144, Bottom: 36}},
	}
	sizes := []struct {
		w, h float32
	}{
		{960, 620},
		{1100, 760},
		{1280, 800},
		{1920, 1080},
	}

	for _, b := range bars {
		for _, sz := range sizes {
			t.Run(fmt.Sprintf("%s_%dx%d", b.name, int(sz.w), int(sz.h)), func(t *testing.T) {
				a, tt := newSeasonPlayingApp(t)
				bp := a.bili.player
				tt.SetSize(int(sz.w), int(sz.h))
				tt.SetTitleBar(b.bar)

				capW := max(b.bar.Right, float32(144))
				capH := max(b.bar.Bottom, b.bar.Height, float32(36))
				capX := sz.w - capW

				a.biliWatchLayout = ""
				bp.drawerInit = true
				bp.drawerOpen = true
				tt.Frame()
				tt.Frame()
				for _, label := range []string{"选集", "评论", "相关推荐", "弹幕"} {
					r, ok := tt.Find(label)
					if !ok {
						t.Fatalf("classic tab %q not found at %vx%v", label, sz.w, sz.h)
					}
					if r.Y < topBarHeight {
						t.Fatalf("classic tab %q at %+v sits above topBarHeight=%v", label, r, topBarHeight)
					}
					if rectsOverlap(r.X, r.Y, r.W, r.H, capX, 0, capW, capH) {
						t.Fatalf("classic tab %q %+v overlaps Windows caption zone [%v..%v, 0..%v]", label, r, capX, sz.w, capH)
					}
				}

				classicSet, ok := tt.Find("设置")
				if !ok {
					t.Fatalf("classic 设置 not found at %vx%v", sz.w, sz.h)
				}

				a.biliWatchLayout = "immersive"
				bp.drawerOpen = true
				bp.drawerTab = biliDrawerTabComments
				tt.Frame()
				tt.Frame()

				closeRect, ok := tt.Find("收起侧栏")
				if !ok {
					t.Fatalf("immersive 收起侧栏 not found at %vx%v", sz.w, sz.h)
				}
				lineY := closeRect.Y + closeRect.H/2
				for _, label := range []string{"详情", "选集", "评论", "推荐", "弹幕", "收起侧栏"} {
					r, ok := tt.Find(label)
					if !ok {
						t.Fatalf("immersive control %q not found at %vx%v: %q", label, sz.w, sz.h, tt.Texts())
					}
					if r.X < 0 || r.Y < topBarHeight || r.X+r.W > sz.w+0.5 || r.Y+r.H > sz.h+0.5 {
						t.Fatalf("immersive control %q %+v outside content below topBarHeight=%v in %vx%v", label, r, topBarHeight, sz.w, sz.h)
					}
					if r.Y > lineY || r.Y+r.H < lineY {
						t.Fatalf("immersive control %q %+v wrapped off tab line y=%v", label, r, lineY)
					}
					if rectsOverlap(r.X, r.Y, r.W, r.H, capX, 0, capW, capH) {
						t.Fatalf("immersive control %q %+v overlaps Windows caption zone [%v..%v, 0..%v]", label, r, capX, sz.w, capH)
					}
				}

				if err := tt.Click("弹幕"); err != nil {
					t.Fatalf("click 弹幕: %v", err)
				}
				tt.Frame()
				if bp.drawerTab != biliDrawerTabDanmaku {
					t.Fatalf("drawerTab = %d after clicking 弹幕, want %d", bp.drawerTab, biliDrawerTabDanmaku)
				}

				// Immersive top-right controls stay aligned with classic mode across the full window top bar.
				setOpen, ok := tt.Find("设置")
				if !ok {
					t.Fatalf("immersive 设置 not found with drawer open at %vx%v", sz.w, sz.h)
				}
				if setOpen != classicSet {
					t.Fatalf("immersive 设置 %+v != classic 设置 %+v at %vx%v", setOpen, classicSet, sz.w, sz.h)
				}
				if rectsOverlap(setOpen.X, setOpen.Y, setOpen.W, setOpen.H, sz.w-b.bar.Right, 0, b.bar.Right, capH) {
					t.Fatalf("immersive 设置 %+v overlaps Windows caption zone with drawer open", setOpen)
				}

				if err := tt.Click("收起侧栏"); err != nil {
					t.Fatalf("click 收起侧栏: %v", err)
				}
				tt.Frame()
				if bp.drawerOpen {
					t.Fatal("drawer remained open after clicking 收起侧栏")
				}
				setClosed, ok := tt.Find("设置")
				if !ok {
					t.Fatalf("immersive 设置 not found with drawer closed at %vx%v", sz.w, sz.h)
				}
				if setClosed != classicSet {
					t.Fatalf("immersive 设置 %+v != classic 设置 %+v when drawer closed at %vx%v", setClosed, classicSet, sz.w, sz.h)
				}
				if rectsOverlap(setClosed.X, setClosed.Y, setClosed.W, setClosed.H, sz.w-b.bar.Right, 0, b.bar.Right, capH) {
					t.Fatalf("immersive 设置 %+v overlaps Windows caption zone when drawer closed", setClosed)
				}

				// Even after the floating top bar auto-hides during active playback (#564),
				// drawer controls stay below topBarHeight and clear of Windows caption buttons,
				// and hovering the top edge restores 设置 aligned with classicSet (no double inset).
				waitUntil(t, a, tt, "stream ready for topbar auto-hide", func() bool { return bp.pl.vp != nil && !bp.loading })
				bp.drawerOpen = true
				bp.paused = false
				tt.Frame()
				tt.Move(sz.w/2, sz.h/2)
				tt.Advance(biliImmTopBarHideDelay + 300*time.Millisecond)
				tt.Frame()
				if _, ok := tt.Access("设置"); ok {
					t.Fatalf("expected floating top bar hidden during playback at %vx%v", sz.w, sz.h)
				}
				for _, label := range []string{"详情", "选集", "评论", "推荐", "弹幕", "收起侧栏"} {
					r, ok := tt.Find(label)
					if !ok {
						t.Fatalf("immersive control %q missing while floating top bar hidden at %vx%v", label, sz.w, sz.h)
					}
					if r.Y < topBarHeight || rectsOverlap(r.X, r.Y, r.W, r.H, capX, 0, capW, capH) {
						t.Fatalf("immersive control %q %+v rose into Windows caption zone while top bar hidden at %vx%v", label, r, sz.w, sz.h)
					}
				}
				tt.Move(sz.w/2, 20)
				tt.Advance(300 * time.Millisecond)
				tt.Frame()
				setHovered, ok := tt.Find("设置")
				if !ok {
					t.Fatalf("immersive 设置 missing after hovering top edge at %vx%v", sz.w, sz.h)
				}
				if setHovered != classicSet {
					t.Fatalf("hovered immersive 设置 %+v != classic 设置 %+v at %vx%v", setHovered, classicSet, sz.w, sz.h)
				}
			})
		}
	}

	t.Run("macOS_preserves_geometry", func(t *testing.T) {
		a, tt := newSeasonPlayingApp(t)
		a.biliWatchLayout = "immersive"
		a.bili.player.drawerOpen = true
		tt.SetSize(1280, 800)
		tt.SetTitleBar(ui.TitleBar{})
		tt.Frame()
		tt.Frame()

		controls := []string{"详情", "选集", "评论", "推荐", "弹幕", "收起侧栏"}
		want := make(map[string]ui.Rect, len(controls))
		for _, label := range controls {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("control %q missing with zero TitleBar", label)
			}
			want[label] = r
		}

		tt.SetTitleBar(ui.TitleBar{Height: 56, Left: 80, Bottom: 34})
		tt.Frame()
		tt.Frame()
		for _, label := range controls {
			got, ok := tt.Find(label)
			if !ok {
				t.Fatalf("control %q missing on macOS TitleBar", label)
			}
			if got != want[label] {
				t.Fatalf("macOS TitleBar moved %q from %+v to %+v", label, want[label], got)
			}
		}
	})
}

// #547: In immersive watch layout, the danmaku composer moves into the
// floating bottom control bar (returning 46px height to the rounded stage and
// auto-hiding when idle while pinning open on focus/hover), whereas classic
// and comments-below layouts keep the standalone bili-dm-footer unchanged.
func TestBiliImmersiveMergesDanmakuIntoFloatingBar(t *testing.T) {
	t.Parallel()
	var (
		mu   sync.Mutex
		sent []string
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 42, Name: "测试号"},
		sendDanmakuFn: func(_ context.Context, aid, cid int64, _ time.Duration, msg string, _ uint32, _ int) (int64, error) {
			mu.Lock()
			sent = append(sent, msg)
			id := int64(len(sent))
			mu.Unlock()
			return id, nil
		},
	}

	a, tt := newBiliPlayingApp(t, svc)
	waitUntil(t, a, tt, "stream ready", func() bool { return a.bili.player != nil && a.bili.player.pl.vp != nil })
	a.orbit.theme = "light"
	bp := a.bili.player
	bp.paused = true
	bp.drawerOpen = true
	tt.SetSize(1440, 900)

	// 1. Classic layout keeps the standalone 46px bili-dm-footer below the stage.
	a.biliWatchLayout = ""
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("弹幕开关"); !ok {
		t.Fatalf("classic layout missing standalone bili-dm-footer toggle 弹幕开关: %q", tt.Texts())
	}
	hasLoadedText := func() bool {
		for _, s := range tt.Texts() {
			if strings.HasPrefix(s, "已装填 ") {
				return true
			}
		}
		return false
	}
	waitUntil(t, a, tt, "classic layout 已装填 danmaku counter in footer", hasLoadedText)
	classicPlay, okP := tt.Access("播放")
	classicProg, okPr := tt.Access("进度")
	classicDm, okDm := tt.Access("弹幕输入框")
	if !okP || !okPr || !okDm {
		t.Fatalf("classic controls missing: play=%v prog=%v dm=%v", okP, okPr, okDm)
	}
	if classicDm.Bounds.Y <= classicPlay.Bounds.Y+20 {
		t.Fatalf("classic 弹幕输入框 (%+v) should sit in footer below player bar 播放 (%+v)", classicDm.Bounds, classicPlay.Bounds)
	}

	// 2. Comments-below layout also keeps the standalone bili-dm-footer even when immersive is selected.
	a.biliWatchLayout = "immersive"
	a.commentsBelow = true
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("弹幕开关"); !ok {
		t.Fatalf("comments-below layout should keep standalone bili-dm-footer")
	}
	a.commentsBelow = false
	tt.Frame()
	tt.Frame()

	// 3. Immersive layout removes bili-dm-footer, returns 46px to stage height,
	// rounds all 4 stage corners, and places danmaku input + send inside bili-controls.
	if _, ok := tt.Access("弹幕开关"); ok {
		t.Fatalf("immersive layout should remove standalone bili-dm-footer")
	}
	if hasLoadedText() {
		t.Fatalf("immersive layout should not render standalone footer 已装填 counter: %q", tt.Texts())
	}
	immPlay, okP := tt.Access("播放")
	immProg, okPr := tt.Access("进度")
	immDm, okDm := tt.Access("弹幕输入框")
	immSend, okSend := tt.Access("发送弹幕")
	immDmSet, okSet := tt.Access("弹幕设置")
	if !okP || !okPr || !okDm || !okSend || !okSet {
		t.Fatalf("immersive floating controls missing: play=%v prog=%v dm=%v send=%v set=%v", okP, okPr, okDm, okSend, okSet)
	}
	// bili-player-row has bottom padding 12; bili-controls is 18 (progress) + 44 (row) = 62px tall.
	// Without the 46px footer, stage bottom reaches 900 - 12 = 888 instead of 842.
	stageBottom := immProg.Bounds.Y + 62
	if stageBottom < 884 || stageBottom > 892 {
		t.Fatalf("immersive stage bottom = %v (prog=%+v), want ~888 (+46px reclaimed from footer)", stageBottom, immProg.Bounds)
	}
	if immProg.Bounds.Y <= classicProg.Bounds.Y+100 {
		t.Fatalf("immersive stage should grow taller than classic: immProgY=%v classicProgY=%v", immProg.Bounds.Y, classicProg.Bounds.Y)
	}
	playMidY := immPlay.Bounds.Y + immPlay.Bounds.H/2
	dmMidY := immDm.Bounds.Y + immDm.Bounds.H/2
	sendMidY := immSend.Bounds.Y + immSend.Bounds.H/2
	if dy := dmMidY - playMidY; dy < -4 || dy > 4 {
		t.Fatalf("immersive 弹幕输入框 (%+v) should sit on the floating control bar row with 播放 (%+v)", immDm.Bounds, immPlay.Bounds)
	}
	if dy := sendMidY - playMidY; dy < -4 || dy > 4 {
		t.Fatalf("immersive 发送弹幕 (%+v) should sit on the floating control bar row with 播放 (%+v)", immSend.Bounds, immPlay.Bounds)
	}
	if immDm.Bounds.X <= immDmSet.Bounds.X {
		t.Fatalf("immersive 弹幕输入框 (%+v) should sit after 弹幕设置 (%+v)", immDm.Bounds, immDmSet.Bounds)
	}
	if !immSend.Disabled {
		t.Fatalf("发送弹幕 should be disabled while draft is empty")
	}

	// Verify bottom-left corner of bili-stage is rounded in light mode (corner pixel is light bg, inward pixel is dark stage).
	img := tt.Image()
	if img == nil {
		t.Fatal("expected rendered image")
	}
	cornerPx := img.RGBAAt(14, 887)
	innerPx := img.RGBAAt(28, 882)
	if cornerPx.R < 200 || cornerPx.G < 200 || cornerPx.B < 200 {
		t.Fatalf("expected rounded bottom-left stage corner to show light bg at (14,887), got rgba(%d,%d,%d,%d)", cornerPx.R, cornerPx.G, cornerPx.B, cornerPx.A)
	}
	if innerPx.R > 120 || innerPx.G > 120 || innerPx.B > 120 {
		t.Fatalf("expected dark stage/control-bar interior at (28,882), got rgba(%d,%d,%d,%d)", innerPx.R, innerPx.G, innerPx.B, innerPx.A)
	}

	// 4. Typing and sending danmaku from the floating control bar works via both button click and Enter.
	if err := tt.Click("弹幕输入框"); err != nil {
		t.Fatalf("click 弹幕输入框: %v", err)
	}
	tt.Type("沉浸弹幕测试")
	tt.Frame()
	if sendNode, ok := tt.Access("发送弹幕"); !ok || sendNode.Disabled {
		t.Fatalf("发送弹幕 should enable once text is entered: ok=%v node=%+v", ok, sendNode)
	}
	if err := tt.Click("发送弹幕"); err != nil {
		t.Fatalf("click 发送弹幕: %v", err)
	}
	waitUntil(t, a, tt, "first danmaku sent", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sent) == 1 && !bp.dmSending && bp.dmDraft == ""
	})
	if err := tt.Click("弹幕输入框"); err != nil {
		t.Fatalf("refocus 弹幕输入框: %v", err)
	}
	tt.Type("回车发送")
	tt.Key(0, ui.KeyEnter)
	waitUntil(t, a, tt, "second danmaku sent via Enter", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sent) == 2 && !bp.dmSending && bp.dmDraft == ""
	})
	mu.Lock()
	gotSent := append([]string(nil), sent...)
	mu.Unlock()
	if len(gotSent) != 2 || gotSent[0] != "沉浸弹幕测试" || gotSent[1] != "回车发送" {
		t.Fatalf("sent danmaku = %q, want [沉浸弹幕测试 回车发送]", gotSent)
	}

	// 5. While playing, hovering or focusing the danmaku input pins the floating bar open;
	// once blurred and pointer moves away/idles, the bar auto-hides completely.
	bp.paused = false
	tt.Frame()
	// Focus is on 弹幕输入框; move pointer out of the stage onto the right drawer and advance well past hide timeout.
	tt.Move(1300, 300)
	tt.Frame()
	tt.Advance(controlsHideAfter + 2*time.Second)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Access("弹幕输入框"); !ok {
		t.Fatalf("focused 弹幕输入框 failed to pin floating control bar open after idle")
	}

	// Reveal the auto-hidden floating top bar via top hover, then blur 弹幕输入框 by focusing 搜索.
	tt.Move(720, 20)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if err := tt.Click("搜索"); err != nil {
		t.Fatalf("blur danmaku input via 搜索: %v", err)
	}
	tt.Frame()
	tt.Advance(controlsHideAfter + 500*time.Millisecond)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Access("弹幕输入框"); ok {
		t.Fatalf("floating danmaku input did not auto-hide after blur and idle")
	}
	if _, ok := tt.Access("暂停"); ok {
		t.Fatalf("floating control bar did not auto-hide after blur and idle")
	}

	// Moving pointer onto the stage wakes up the floating bar again, and hovering over the danmaku bar pins it open.
	tt.Move(400, 400)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	wokenDm, ok := tt.Access("弹幕输入框")
	if !ok {
		t.Fatalf("pointer move over stage did not wake floating danmaku input")
	}
	tt.Move(wokenDm.Bounds.X+wokenDm.Bounds.W/2, wokenDm.Bounds.Y+wokenDm.Bounds.H/2)
	tt.Frame()
	tt.Advance(controlsHideAfter + 2*time.Second)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Access("弹幕输入框"); !ok {
		t.Fatalf("hovering over 弹幕输入框 failed to keep floating bar pinned open")
	}
}

// #547: Collapsing the right drawer in immersive mode leaves a working 展开侧栏
// trigger in the floating control bar (waking on pointer move after auto-hide),
// and biliBarFit shrinks or hides the inline danmaku input on narrow windows so
// essential controls never overflow or clip.
func TestBiliImmersiveCollapsedDrawerReopenAndNarrowFit(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	waitUntil(t, a, tt, "stream ready", func() bool { return a.bili.player != nil && a.bili.player.pl.vp != nil })
	bp := a.bili.player
	a.biliWatchLayout = "immersive"
	bp.drawerOpen = true
	bp.paused = false
	tt.SetSize(1280, 800)
	tt.Frame()
	tt.Frame()

	// Collapse drawer via its × button.
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatalf("click 收起侧栏: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if bp.drawerOpen {
		t.Fatal("expected drawer closed after 收起侧栏")
	}

	// Let the floating bar auto-hide while playing, then wake it via pointer motion
	// and reopen the drawer with 展开侧栏.
	tt.Move(640, 24) // top bar, outside stage
	tt.Frame()
	tt.Advance(controlsHideAfter + 500*time.Millisecond)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Access("展开侧栏"); ok {
		t.Fatal("展开侧栏 should auto-hide with floating controls while idle")
	}
	tt.Move(640, 400)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if err := tt.Click("展开侧栏"); err != nil {
		t.Fatalf("reopen sidebar via 展开侧栏: %v", err)
	}
	tt.Frame()
	if !bp.drawerOpen {
		t.Fatal("展开侧栏 did not reopen immersive sidebar")
	}
	if _, ok := tt.Access("收起侧栏"); !ok {
		t.Fatal("reopened sidebar missing 收起侧栏")
	}

	// Measure inline danmaku shrinking and hiding across window widths without clipping essential controls.
	bp.paused = true
	assertInsideStage := func(stageRight float32, labels ...string) {
		t.Helper()
		for _, label := range labels {
			ai, ok := tt.Access(label)
			if !ok {
				t.Fatalf("control %q missing (stageRight=%v): %q", label, stageRight, tt.Texts())
			}
			if ai.Bounds.X+ai.Bounds.W > stageRight+0.5 {
				t.Fatalf("control %q at %+v overflows stageRight=%v", label, ai.Bounds, stageRight)
			}
		}
	}

	// Wide (1920x900, drawer open): full danmaku input + all essential controls fit.
	tt.SetSize(1920, 900)
	tt.Frame()
	tt.Frame()
	wideDm, ok := tt.Access("弹幕输入框")
	if !ok {
		t.Fatal("弹幕输入框 missing at 1920x900")
	}
	assertInsideStage(1920-14-sideW(1920)-14, "播放", "清晰度：720P", "音量", "网页全屏", "全屏", "发送弹幕")

	// Medium (1280x800, drawer open): danmaku input shrinks cleanly while staying usable and within stage.
	tt.SetSize(1280, 800)
	tt.Frame()
	tt.Frame()
	medDm, ok := tt.Access("弹幕输入框")
	if !ok {
		t.Fatal("弹幕输入框 missing at 1280x800")
	}
	if medDm.Bounds.W >= wideDm.Bounds.W {
		t.Fatalf("expected 弹幕输入框 to shrink at 1280x800: medW=%v wideW=%v", medDm.Bounds.W, wideDm.Bounds.W)
	}
	assertInsideStage(1280-14-sideW(1280)-14, "播放", "清晰度：720P", "音量", "网页全屏", "全屏", "发送弹幕")

	// Narrow (960x620, drawer open -> ~578px stage): danmaku input hides cleanly while essential controls stay inside stage.
	tt.SetSize(960, 620)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("弹幕输入框"); ok {
		t.Fatal("弹幕输入框 should hide cleanly when stage width (~578px) cannot fit it alongside essential controls")
	}
	assertInsideStage(960-14-sideW(960)-14, "播放", "清晰度：720P", "音量", "网页全屏", "全屏")

	// Narrow (960x620, drawer closed -> ~932px stage): full stage reclaims room for both 弹幕输入框 and 展开侧栏.
	bp.drawerOpen = false
	tt.Frame()
	tt.Frame()
	assertInsideStage(960-14, "播放", "弹幕输入框", "发送弹幕", "清晰度：720P", "音量", "网页全屏", "全屏", "展开侧栏")

	// Ultra-narrow non-theater (460x620, leaving auto-theater by hand): 弹幕输入框 hides cleanly
	// while 展开侧栏 and core controls stay inside the stage and still reopen the sidebar.
	tt.SetSize(460, 620)
	tt.Frame()
	if a.theater {
		a.toggleTheater()
	}
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("弹幕输入框"); ok {
		t.Fatal("弹幕输入框 should stay hidden at 460px width")
	}
	assertInsideStage(460-14, "播放", "音量", "网页全屏", "全屏", "展开侧栏")
	if err := tt.Click("展开侧栏"); err != nil {
		t.Fatalf("narrow 展开侧栏 click: %v", err)
	}
	tt.Frame()
	if !bp.drawerOpen {
		t.Fatal("narrow 展开侧栏 did not reopen sidebar")
	}
}

// fullScreenDetail is a video whose title, plays, synopsis and tags only the
// info under the video and 详情 show.
func fullScreenDetail(_ context.Context, bvid string) (bili.VideoDetail, error) {
	v := bili.Video{
		AID: 300, BVID: bvid, CID: 3001, Title: "评论区测试片", Duration: time.Minute,
		Desc:  "全屏也要看得到的简介",
		Owner: bili.Author{MID: 9, Name: "讲师甲"},
		Stat:  bili.Stat{View: 202000},
	}
	return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 3001, Index: 1, Duration: time.Minute}}, Tags: []string{"全屏标签"}}, nil
}

// assertFullScreenDetail opens the panel in full screen and reads 详情 there:
// its tabs sit inside the panel, and 详情 shows what the hidden info would.
func assertFullScreenDetail(t *testing.T, tt *ui.Tester, bp *biliPlayer) {
	t.Helper()
	if !bp.drawerOpen {
		tt.Key(0, ui.KeyX)
		tt.Frame()
	}
	if tt.HasText("全屏也要看得到的简介") {
		t.Fatal("full screen shows the synopsis before 详情 is chosen")
	}
	close, ok := tt.Access("收起侧栏")
	if !ok {
		t.Fatalf("full screen panel did not open: %q", tt.Texts())
	}
	right := close.Bounds.X + close.Bounds.W
	left := right - bp.drawerW
	for _, name := range []string{"详情", "评论", "推荐", "弹幕"} {
		if name == "评论" && bp.comments.total > 0 {
			name = "评论 " + biliCount(bp.comments.total)
		}
		ai, ok := tt.Access(name)
		if !ok {
			t.Fatalf("full screen panel has no %s tab: %q", name, tt.Texts())
		}
		if b := ai.Bounds; b.X < left || b.X+b.W > right+0.5 {
			t.Fatalf("%s at %+v, off the panel (x %v..%v)", name, b, left, right)
		}
	}
	if err := tt.Click("详情"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if bp.drawerTab != biliDrawerTabDetail {
		t.Fatalf("full screen panel on tab %d after 详情, want 详情", bp.drawerTab)
	}
	for _, want := range []string{"全屏也要看得到的简介", "全屏标签", "20.2万"} {
		if !tt.HasText(want) {
			t.Fatalf("full screen 详情 lacks %q: %q", want, tt.Texts())
		}
	}
}

// #775: full screen hides the title, plays and synopsis under the video, so
// the classic panel offers 详情 there, and leaving full screen takes it away
// again, the info being back under the video.
func TestBiliFullScreenPanelHasDetail(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	svc.detailFn = fullScreenDetail
	a.biliLoadDetail(a.bili.player)
	a.bili.player.comments.total = 12345
	tt.SetSize(1100, 760) // the narrowest panel
	waitUntil(t, a, tt, "detail loaded", func() bool { return tt.HasText("全屏也要看得到的简介") })
	if _, ok := tt.Access("详情"); ok {
		t.Fatal("classic panel beside the info shows 详情")
	}

	a.biliToggleFullScreen(nil)
	tt.Frame()
	tt.Frame()
	assertFullScreenDetail(t, tt, a.bili.player)

	a.biliSetFullScreen(nil, false)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("详情"); ok {
		t.Fatal("classic panel kept 详情 after full screen")
	}
	if a.bili.player.drawerTab != biliDrawerTabComments {
		t.Fatalf("classic panel on tab %d after full screen, want 评论", a.bili.player.drawerTab)
	}
	if !tt.HasText("全屏也要看得到的简介") {
		t.Fatal("synopsis did not come back under the video")
	}
}

// #775: a B 站 window in full screen has 详情 in its panel too.
func TestBiliWindowFullScreenPanelHasDetail(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{detailFn: fullScreenDetail}
	a, main, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.setBiliWindowMode(biliWindowModeMulti)
	a.biliOpenVideo(bili.Video{AID: 300, BVID: "BV1fs0000001", CID: 3001, Title: "评论区测试片"})
	bw := a.bili.windows[0]
	child := newBiliWinTester(bw, 1400, 860)
	waitMultiWin(t, a, []*ui.Tester{main, child}, "detail in the window", func() bool {
		return bw.player != nil && bw.player.detailLoaded && child.HasText("全屏也要看得到的简介")
	})
	bw.toggleFullScreen()
	child.Frame()
	child.Frame()
	if !bw.theater {
		t.Fatal("window full screen is not theater")
	}
	assertFullScreenDetail(t, child, bw.player)
}
