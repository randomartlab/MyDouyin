package app

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hg"
	"douyin/internal/hub"
	livepkg "douyin/internal/live"
)

type splitWinTestLiveService struct {
	searchRooms []livepkg.SearchRoom
}

func (s *splitWinTestLiveService) ResolveInput(_ context.Context, raw string, fallback livepkg.Platform) (livepkg.ParsedInput, error) {
	return livepkg.ParseInput(raw, fallback), nil
}

func (s *splitWinTestLiveService) CheckStatus(_ context.Context, platform livepkg.Platform, roomID string) (livepkg.RoomStatus, error) {
	return livepkg.RoomStatus{
		Platform: platform,
		RoomID:   roomID,
		Title:    "LPL 总决赛 BLG vs T1",
		Anchor:   "英雄联盟赛事",
		Category: "英雄联盟",
		State:    livepkg.StateLive,
	}, nil
}

func (s *splitWinTestLiveService) CheckStatuses(ctx context.Context, channels []livepkg.Channel) map[string]livepkg.RoomStatus {
	out := make(map[string]livepkg.RoomStatus, len(channels))
	for _, ch := range channels {
		st, _ := s.CheckStatus(ctx, ch.Platform, ch.RoomID)
		out[ch.ID] = st
	}
	return out
}

func (s *splitWinTestLiveService) ResolveStream(_ context.Context, req livepkg.StreamRequest) (livepkg.StreamPlan, error) {
	return livepkg.StreamPlan{
		Platform: req.Platform,
		RoomID:   req.RoomID,
		Title:    "LPL 总决赛 BLG vs T1",
		Anchor:   "英雄联盟赛事",
		Category: "英雄联盟",
		State:    livepkg.StateLive,
		FlvURL:   "https://live.example/" + string(req.Platform) + "/" + req.RoomID + ".flv",
	}, nil
}

func (s *splitWinTestLiveService) Search(_ context.Context, _ string, _ livepkg.Platform) ([]livepkg.SearchRoom, error) {
	return s.searchRooms, nil
}

func (s *splitWinTestLiveService) ConnectDanmaku(ctx context.Context, _ livepkg.Platform, _ string, _ func(livepkg.DanmakuMsg)) error {
	<-ctx.Done()
	return ctx.Err()
}

func (s *splitWinTestLiveService) CanSendDanmaku(livepkg.Platform) bool { return false }

func (s *splitWinTestLiveService) SendDanmaku(context.Context, livepkg.Platform, string, string) (livepkg.DanmakuMsg, error) {
	return livepkg.DanmakuMsg{}, nil
}

func (s *splitWinTestLiveService) AccountFollows(context.Context) []livepkg.AccountFollows { return nil }

func measureMainRoomSize(a *app, mainT *ui.Tester) (gotW, gotH float32) {
	probe := ui.NewTester(func(c *ui.Context) {
		gotW, gotH = a.roomSize(c)
		a.view(c)
	}, 1280, 820)
	probe.Frame()
	mainT.Frame()
	return gotW, gotH
}

func TestSplitCloseMainKeepsLivePlayer(t *testing.T) {
	for _, detached := range []bool{false, true} {
		t.Run(onOff(detached, "detached", "docked"), func(t *testing.T) {
			env := newMyLiveTestEnv(t)
			a, tt := env.a, env.tt
			a.switchMode(modeLive)
			a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "660000", "", "", "", "")
			env.settle()
			live := env.lastPlayer()
			a.splitOpen()
			a.setSideVolume(0.37, true)
			var main *fakeLiveVideoPlayer
			if detached {
				main = &fakeLiveVideoPlayer{playing: true}
				a.cur().list[0].vp = main
				a.detachSplitWindow()
				tt = ui.NewTester(a.splitWindowView, 1024, 640)
			} else {
				a.newHGService = func(hg.Config) (hg.Service, error) { return newCLIHongguoService(nil, nil), nil }
				a.openHGStream = a.openLiveStream
				a.hgDirect = true
				a.switchMode(modeHongguo)
				a.hgOpenPlayer(hg.Series{ID: "s", Title: "短剧"}, []hg.Episode{{ID: "ep", Index: 1}}, 0)
				env.settle()
				main = a.hg.player.pl.vp.(*fakeLiveVideoPlayer)
			}
			tt.Frame()
			shot(t, tt, onOff(detached, "detached.png", "docked.png"))
			if err := tt.Click("关闭主栏"); err != nil {
				t.Fatal(err)
			}
			env.settle()
			if a.split.on || a.split.detached || a.split.side != modeNone || a.mode != modeLive || !main.isClosed() {
				t.Fatalf("mode=%v split=%v detached=%v side=%v main closed=%v", a.mode, a.split.on, a.split.detached, a.split.side, main.isClosed())
			}
			if a.ml.cells[0].pl.vp != live || !live.Playing() || !a.muted || a.volume != 0.37 || env.backend.resolveCount(livepkg.PlatformHuya, "660000") != 1 {
				t.Fatal("promoting the side lost playback or changed its audio")
			}
		})
	}
}

func TestSplitWindowPopOutMyLiveAndBrowseDouyinOrBiliFullWidth(t *testing.T) {
	series := []hg.Series{{ID: "s-1", Title: "测试短剧", EpisodeCount: 2}}
	episodes := []hg.Episode{{ID: "ep-1", Index: 1, Title: "第1集"}, {ID: "ep-2", Index: 2, Title: "第2集"}}
	hgSvc := newCLIHongguoService(series, episodes)
	a, _, opened, mu := newHGPlayerTestEnv(t, hgSvc, 2*time.Minute)
	openStream := a.openHGStream
	a.openLiveStream = openStream
	a.openBiliStream = openStream
	a.newBiliService = func(bili.Config) bili.Service { return &stubBiliService{} }
	liveSvc := &splitWinTestLiveService{
		searchRooms: []livepkg.SearchRoom{
			{Platform: livepkg.PlatformHuya, RoomID: "660000", Title: "虎牙二路解说", Anchor: "姿态", State: livepkg.StateLive},
		},
	}

	// Start on MyDouyin, switch to MyLive, and open a live stream (Huya/Bili live).
	a.switchMode(modeLive)
	l := a.ensureLive()
	l.svc = liveSvc
	a.livePlayChannelInSlot(0, livepkg.Channel{
		Platform: livepkg.PlatformBili,
		RoomID:   "7734200",
		Name:     "英雄联盟赛事",
		Group:    "游戏",
		URL:      "https://live.bilibili.com/7734200",
	})
	waitCLI(t, a, 2*time.Second, func() bool {
		mu.Lock()
		n := len(*opened)
		mu.Unlock()
		return a.livePlaying() && n >= 1
	})

	mainT := ui.NewTester(a.view, 1280, 820)
	secT := ui.NewTester(a.splitWindowView, 1024, 640)
	mainT.Frame()

	// Click "弹出副窗" in MyLive's UI (#431).
	if err := mainT.Click("弹出副窗"); err != nil {
		t.Fatalf("Click(弹出副窗): %v", err)
	}
	mainT.Frame()
	secT.Frame()

	if !a.split.on || !a.split.detached || a.split.side != modeLive {
		t.Fatalf("detached split state = (on=%v detached=%v side=%v), want (true, true, modeLive)", a.split.on, a.split.detached, a.split.side)
	}
	if a.mode != modeDouyin {
		t.Fatalf("main window mode = %v, want modeDouyin after popping MyLive out", a.mode)
	}
	if a.splitHorizontal() {
		t.Fatal("splitHorizontal() = true while detached, want false")
	}
	if rw, rh := measureMainRoomSize(a, mainT); rw != 1280 || rh != 820 {
		t.Fatalf("main window roomSize = (%v, %v), want 100%% (1280, 820)", rw, rh)
	}
	if _, ok := mainT.Access("分屏分隔条"); ok {
		t.Fatal("main window rendered split divider while detached")
	}
	if _, ok := mainT.Access("副栏画面"); ok {
		t.Fatal("main window rendered sidePane video stage while detached")
	}
	if _, ok := mainT.Access("副屏窗口"); !ok {
		t.Fatal("main window missing 副屏窗口 top-bar management badge")
	}

	// Monitor 2 secondary window renders the live stream, live badge, and secondary window controls.
	if !secT.HasText("直播") {
		t.Fatalf("secondary window missing 直播 badge; texts=%v", secT.Texts())
	}
	for _, ctrl := range []string{"切换内容", "与主屏互换", "收回分屏", "置顶", "全屏"} {
		if _, ok := secT.Access(ctrl); !ok {
			t.Fatalf("secondary window missing control %q", ctrl)
		}
	}
	if a.splitVideo.off {
		t.Fatal("splitVideo.off = true in secondary window while playing live stream")
	}

	// Monitor 1 can switch to MyBili at 100% full width while Monitor 2 keeps streaming MyLive uninterrupted.
	a.switchMode(modeBili)
	mainT.Frame()
	secT.Frame()
	if a.mode != modeBili || !a.split.on || !a.split.detached || a.split.side != modeLive {
		t.Fatalf("state after switching main to Bili: main=%v side=%v detached=%v", a.mode, a.split.side, a.split.detached)
	}
	if rw, rh := measureMainRoomSize(a, mainT); rw != 1280 || rh != 820 {
		t.Fatalf("MyBili main window roomSize = (%v, %v), want (1280, 820)", rw, rh)
	}
	mu.Lock()
	liveClosed := (*opened)[0].player.closed
	mu.Unlock()
	if liveClosed {
		t.Fatal("live stream closed when main window switched from Douyin to Bili")
	}
}

func TestSplitWindowControlsShortcutsIndependentAudioSwapDockModalIsolationAndClose(t *testing.T) {
	series := []hg.Series{{ID: "s-dragon", Title: "龙王赘婿", EpisodeCount: 3}}
	episodes := []hg.Episode{
		{ID: "ep-1", Index: 1, Title: "第1集"},
		{ID: "ep-2", Index: 2, Title: "第2集"},
		{ID: "ep-3", Index: 3, Title: "第3集"},
	}
	svc := newCLIHongguoService(series, episodes)
	a, _, opened, mu := newHGPlayerTestEnv(t, svc, 2*time.Minute)
	openStream := a.openHGStream
	a.openBiliStream = openStream
	a.newBiliService = func(bili.Config) bili.Service { return &stubBiliService{} }
	a.volume, a.muted = 0.8, false

	// Start playing Hongguo episode 1, then open in-window split so Hongguo moves to the side pane.
	a.applyLaunchCLI([]string{"hg", "龙王赘婿"})
	waitCLI(t, a, 2*time.Second, func() bool {
		mu.Lock()
		n := len(*opened)
		mu.Unlock()
		return a.hgPlaying() && n >= 1
	})
	a.splitOpen()

	mainT := ui.NewTester(a.view, 1280, 820)
	secT := ui.NewTester(a.splitWindowView, 1024, 640)
	mainT.Frame()

	// In-window split takes 50% width (640) and shows the "弹出独立窗口" button in the split header.
	if rw, _ := measureMainRoomSize(a, mainT); rw != 640 {
		t.Fatalf("in-window split roomSize width = %v, want 640", rw)
	}
	if err := mainT.Click("弹出独立窗口"); err != nil {
		t.Fatalf("Click(弹出独立窗口): %v", err)
	}
	mainT.Frame()
	secT.Frame()

	if !a.split.on || !a.split.detached || a.split.side != modeHongguo {
		t.Fatalf("after detach: on=%v detached=%v side=%v", a.split.on, a.split.detached, a.split.side)
	}
	if rw, rh := measureMainRoomSize(a, mainT); rw != 1280 || rh != 820 {
		t.Fatalf("detached main window roomSize = (%v, %v), want (1280, 820)", rw, rh)
	}
	if _, ok := mainT.Access("副栏画面"); ok {
		t.Fatal("main window still rendered sidePane after detaching")
	}

	// Space in secondary window toggles play/pause on the side mode's player without touching main window state.
	if a.hg.player.paused {
		t.Fatal("expected side Hongguo player to start unpaused")
	}
	secT.Key(0, ui.KeySpace)
	secT.Frame()
	if !a.hg.player.paused {
		t.Fatal("Space in secondary window did not pause side player")
	}
	secT.Key(0, ui.KeySpace)
	secT.Frame()
	if a.hg.player.paused {
		t.Fatal("second Space in secondary window did not resume side player")
	}

	// Independent mute (M) and volume (Up/Down + mouse wheel) in secondary window.
	secT.Key(0, ui.KeyM)
	secT.Frame()
	if !a.split.sideMuted || a.muted {
		t.Fatalf("after M in secondary window: sideMuted=%v mainMuted=%v, want (true, false)", a.split.sideMuted, a.muted)
	}
	if sideGain, sideMuted := a.sound(modeHongguo); sideGain != 0 || !sideMuted {
		t.Fatalf("side sound = (%v, %v), want (0, true)", sideGain, sideMuted)
	}
	if mainGain, mainMuted := a.sound(a.mode); math.Abs(mainGain-0.8) > 1e-6 || mainMuted {
		t.Fatalf("main sound = (%v, %v), want (0.8, false)", mainGain, mainMuted)
	}

	// Down arrow adjusts sideVolume and unmutes side without changing main volume (0.8).
	secT.Key(0, ui.KeyDown)
	secT.Frame()
	if a.split.sideMuted || math.Abs(a.sideVolume()-0.7) > 1e-6 {
		t.Fatalf("after KeyDown: sideMuted=%v sideVolume=%v, want (false, 0.7)", a.split.sideMuted, a.sideVolume())
	}
	if math.Abs(a.volume-0.8) > 1e-6 {
		t.Fatalf("main volume changed to %v, want 0.8", a.volume)
	}

	// Mouse wheel over the video stage adjusts sideVolume independently.
	stageRect, ok := secT.Find("副栏画面")
	if !ok {
		t.Fatal("secondary window missing 副栏画面 stage")
	}
	secT.Wheel(stageRect.X+stageRect.W/2, stageRect.Y+stageRect.H/2, 0, 120)
	secT.Frame()
	if math.Abs(a.sideVolume()-0.6) > 1e-6 || math.Abs(a.volume-0.8) > 1e-6 {
		t.Fatalf("after wheel: sideVolume=%v mainVolume=%v, want (0.6, 0.8)", a.sideVolume(), a.volume)
	}

	a.volumeStepPct = 3
	secT.Key(ui.Shift, ui.KeyEqual)
	if a.sideVolume() != .63 || a.volume != .8 {
		t.Fatalf("3%% step: side=%g main=%g", a.sideVolume(), a.volume)
	}

	// Pin (置顶) and Fullscreen (F / H / double-click / Escape) in secondary window.
	if err := secT.Click("置顶"); err != nil {
		t.Fatalf("Click(置顶): %v", err)
	}
	secT.Frame()
	if !a.split.winPinned {
		t.Fatal("clicking 置顶 did not set winPinned=true")
	}
	secT.Key(0, ui.KeyF)
	secT.Frame()
	if !a.splitWinFullScreen() {
		t.Fatal("KeyF did not enter secondary window fullscreen")
	}
	secT.Key(0, ui.KeyEscape)
	secT.Frame()
	if a.splitWinFullScreen() {
		t.Fatal("KeyEscape did not exit secondary window fullscreen")
	}

	// Double-clicking the video stage toggles fullscreen without leaving the video paused.
	if err := secT.Click("副栏画面"); err != nil {
		t.Fatalf("first click on 副栏画面: %v", err)
	}
	if err := secT.Click("副栏画面"); err != nil {
		t.Fatalf("second click on 副栏画面: %v", err)
	}
	secT.Frame()
	if !a.splitWinFullScreen() {
		t.Fatal("double-clicking 副栏画面 did not enter fullscreen")
	}
	if a.hg.player.paused {
		t.Fatal("double-clicking 副栏画面 left the video paused")
	}
	secT.Key(0, ui.KeyH)
	secT.Frame()
	if a.splitWinFullScreen() {
		t.Fatal("KeyH did not exit secondary window fullscreen")
	}

	// "切换内容" opens splitPicker inside the secondary window, and Escape returns to playback.
	if err := secT.Click("切换内容"); err != nil {
		t.Fatalf("Click(切换内容): %v", err)
	}
	secT.Frame()
	if !a.split.picker.open {
		t.Fatal("Click(切换内容) did not open splitPicker in secondary window")
	}
	secT.Key(0, ui.KeyEscape)
	secT.Frame()
	if a.split.picker.open {
		t.Fatal("Escape did not close splitPicker over active playback")
	}

	// Main-window modal dialogs (settingsOpen, loginOpen) MUST NOT blank a.splitVideo.off while detached!
	a.settingsOpen = true
	a.loginOpen = true
	mainT.Frame()
	secT.Frame()
	if a.splitVideo.off {
		t.Fatal("main-window modal dialogs blanked a.splitVideo.off while detached in secondary window")
	}
	a.settingsOpen = false
	a.loginOpen = false

	// Switch main window to MyBili (0.8 unmuted) while secondary window has MyHongguo (0.6, let's mute it),
	// then click "与主屏互换" to swap main and secondary modes, titles, and audio settings.
	a.switchMode(modeBili)
	a.setSideVolume(0.35, true)
	mainT.Frame()
	secT.Frame()
	if err := secT.Click("与主屏互换"); err != nil {
		t.Fatalf("Click(与主屏互换): %v", err)
	}
	mainT.Frame()
	secT.Frame()
	if a.mode != modeHongguo || a.split.side != modeBili {
		t.Fatalf("after swap: main=%v side=%v, want (modeHongguo, modeBili)", a.mode, a.split.side)
	}
	if !a.muted || math.Abs(a.volume-0.35) > 1e-6 {
		t.Fatalf("main audio after swap = (vol=%v muted=%v), want (0.35, true)", a.volume, a.muted)
	}
	if a.split.sideMuted || math.Abs(a.sideVolume()-0.8) > 1e-6 {
		t.Fatalf("side audio after swap = (vol=%v muted=%v), want (0.8, false)", a.sideVolume(), a.split.sideMuted)
	}
	if a.windowTitle() != "MyHongguo" || a.splitWindowTitle() != "MyBili 副屏窗口" {
		t.Fatalf("titles after swap = (%q, %q)", a.windowTitle(), a.splitWindowTitle())
	}

	// Swap back so Hongguo is in the secondary window playing, then test "收回分屏" (dock back without stopping playback).
	if err := secT.Click("与主屏互换"); err != nil {
		t.Fatalf("second Click(与主屏互换): %v", err)
	}
	secT.Frame()
	if a.split.side != modeHongguo {
		t.Fatalf("expected modeHongguo back in secondary window, got %v", a.split.side)
	}
	if err := secT.Click("收回分屏"); err != nil {
		t.Fatalf("Click(收回分屏): %v", err)
	}
	mainT.Frame()
	if !a.split.on || a.split.detached {
		t.Fatalf("after 收回分屏: on=%v detached=%v, want (true, false)", a.split.on, a.split.detached)
	}
	if rw, _ := measureMainRoomSize(a, mainT); rw != 640 {
		t.Fatalf("docked main window roomSize width = %v, want 640", rw)
	}
	if _, ok := mainT.Access("分屏分隔条"); !ok {
		t.Fatal("docked main window missing 分屏分隔条")
	}
	mu.Lock()
	streamStoppedOnDock := (*opened)[0].player.closed
	mu.Unlock()
	if streamStoppedOnDock {
		t.Fatal("收回分屏 stopped side playback instead of docking seamlessly")
	}

	// When docked back inside a.win, main-window dialogs DO hide a.splitVideo.off (#339).
	a.settingsOpen = true
	mainT.Frame()
	if !a.splitVideo.off {
		t.Fatal("expected docked in-window splitVideo.off=true under settings dialog")
	}
	a.settingsOpen = false

	// Detach again, then close secondary window -> side playback stops cleanly.
	a.detachSplitWindow()
	mainT.Frame()
	secT.Frame()
	a.splitClose()
	mainT.Frame()
	if a.split.on || a.split.detached || a.split.side != modeNone {
		t.Fatalf("after splitClose: on=%v detached=%v side=%v", a.split.on, a.split.detached, a.split.side)
	}
	mu.Lock()
	streamStoppedOnClose := (*opened)[0].player.closed
	mu.Unlock()
	if !streamStoppedOnClose {
		t.Fatal("closing secondary window did not stop side playback stream")
	}
}

func TestSplitWindowBrandMenuDirectOpenAndFanqieNarrowMainWindow(t *testing.T) {
	a := withRoots(&app{
		pages:  []*page{stub("推荐", 1)},
		posted: make(chan func(), 64),
		volume: 0.8,
	})
	mainT := ui.NewTester(a.view, 1280, 820)
	secT := ui.NewTester(a.splitWindowView, 1024, 640)
	mainT.Frame()

	// Open Brand Menu on MyDouyin: per-mode popout icons are omitted so only the
	// dedicated bottom action opens the secondary window.
	if err := mainT.Click("切换模式"); err != nil {
		t.Fatalf("Click(切换模式): %v", err)
	}
	mainT.Frame()
	shot(t, mainT, "brand-menu-clean.png")
	for _, gone := range []string{"在副屏窗口打开 MyLive", "在副屏窗口打开 MyHongguo", "在副屏窗口打开 MyBili"} {
		if _, ok := mainT.Access(gone); ok {
			t.Fatalf("brand menu should not render per-mode popout button %q", gone)
		}
	}
	if err := mainT.Click("副屏独立窗口"); err != nil {
		t.Fatalf("Click(副屏独立窗口): %v", err)
	}
	mainT.Frame()
	secT.Frame()

	if a.mode != modeDouyin || !a.split.on || !a.split.detached || a.split.side == modeNone {
		t.Fatalf("after brand menu 副屏独立窗口: main=%v on=%v detached=%v side=%v", a.mode, a.split.on, a.split.detached, a.split.side)
	}

	// Pop out MyBili video from main window into secondary window -> main returns to MyDouyin at 100% width.
	a.newBiliService = func(bili.Config) bili.Service { return &stubBiliService{} }
	a.applyLaunchCLI([]string{"bili", "BV1xx411c7mD"})
	a.openSplitWindow(modeBili)
	mainT.Frame()
	secT.Frame()
	if a.mode != modeDouyin || a.split.side != modeBili || !a.split.detached {
		t.Fatalf("after popping MyBili to secondary window: main=%v side=%v detached=%v", a.mode, a.split.side, a.split.detached)
	}
	if rw, _ := measureMainRoomSize(a, mainT); rw != 1280 {
		t.Fatalf("main roomSize width = %v, want 1280", rw)
	}

	// #433: When main window is MyFanqie and split is detached into secondary window,
	// main window is NOT split side-by-side so modeMinSize() still shrinks to fqMinWinW!
	a.switchMode(modeFanqie)
	if minW, _ := a.modeMinSize(); minW != fqMinWinW {
		t.Fatalf("MyFanqie modeMinSize with detached secondary window = %d, want fqMinWinW (%d)", minW, fqMinWinW)
	}
	a.dockSplitWindow()
	if minW, _ := a.modeMinSize(); minW != minWinW {
		t.Fatalf("MyFanqie modeMinSize with docked side-by-side split = %d, want minWinW (%d)", minW, minWinW)
	}

	// Main-window top-bar "副屏窗口" badge opens management actions ("收回分屏" / "关闭副窗").
	a.switchMode(modeDouyin)
	a.detachSplitWindow()
	mainT.Frame()
	if err := mainT.Click("副屏窗口"); err != nil {
		t.Fatalf("Click(副屏窗口): %v", err)
	}
	mainT.Frame()
	if err := mainT.Click("收回分屏"); err != nil {
		t.Fatalf("Click(收回分屏 in badge menu): %v", err)
	}
	mainT.Frame()
	if !a.split.on || a.split.detached {
		t.Fatalf("after badge 收回分屏: on=%v detached=%v, want (true, false)", a.split.on, a.split.detached)
	}

	a.detachSplitWindow()
	mainT.Frame()
	if err := mainT.Click("副屏窗口"); err != nil {
		t.Fatalf("second Click(副屏窗口): %v", err)
	}
	mainT.Frame()
	if err := mainT.Click("关闭副窗"); err != nil {
		t.Fatalf("Click(关闭副窗 in badge menu): %v", err)
	}
	mainT.Frame()
	if a.split.on || a.split.detached {
		t.Fatalf("after badge 关闭副窗: on=%v detached=%v, want (false, false)", a.split.on, a.split.detached)
	}
}

func TestSplitWindowPickerMatchesMainScreenScaleAndAlignment(t *testing.T) {
	var feed []hg.Series
	for i := range 10 {
		feed = append(feed, hg.Series{
			ID:       "hg-feed-" + string(rune('a'+i)),
			Title:    "测试短剧标题 " + string(rune('A'+i)) + "：对齐主屏展示尺寸",
			Category: "古装 · 逆袭",
			CoverURL: "poster:" + coverHues[i%len(coverHues)],
		})
	}
	svc := &playerStubHGService{stubHGService: stubHGService{
		discoverFn: func(context.Context, string, string) (hg.Page[hg.Series], error) {
			return hg.Page[hg.Series]{Items: feed}, nil
		},
	}}
	a, _, _, _ := newHGPlayerTestEnv(t, svc, time.Minute)
	a.openHubLog()
	for i := range 6 {
		a.recordItem(hub.Item{
			Source:    hub.Hongguo,
			ID:        "hg-seen-" + string(rune('a'+i)),
			Title:     "最近观看短剧 " + string(rune('1'+i)),
			Cover:     "poster:" + coverHues[(i+3)%len(coverHues)],
			Episode:   2 + i,
			Duration:  2 * time.Minute,
			Progress:  45 * time.Second,
			WatchedAt: time.Now().Add(time.Duration(i) * time.Minute),
		})
	}
	a.ensureHG().img.fetch = fakeCover
	a.openSplitWindow(modeHongguo)

	secT := ui.NewTester(a.splitWindowView, 1024, 640)
	waitUntil(t, a, secT, "detached hongguo picker", func() bool { return secT.HasText(feed[0].Title) })
	waitUntil(t, a, secT, "detached hongguo covers", func() bool { return coversIn(a.hg.img) })
	shotThemes(t, a, secT, "split-window-hongguo", nil)

	recent0, ok := secT.Find("最近观看短剧 6")
	if !ok {
		t.Fatalf("missing recent shelf item: %v", secT.Texts())
	}
	feed0, ok := secT.Find(feed[0].Title)
	if !ok {
		t.Fatalf("missing feed grid item: %v", secT.Texts())
	}
	if feed0.W < 170 {
		t.Fatalf("detached portrait tile width = %.1f, want >= 170 (main-screen scale)", feed0.W)
	}
	if math.Abs(float64(recent0.W-feed0.W)) > 1 || math.Abs(float64(recent0.X-feed0.X)) > 1 {
		t.Fatalf("recent shelf tile (X=%.1f W=%.1f) does not align with feed grid tile (X=%.1f W=%.1f)", recent0.X, recent0.W, feed0.X, feed0.W)
	}

	// Verify 16:9 wide cards (MyBili) in the detached 1024px secondary window also match main-screen scale.
	var vids []bili.Video
	for i := range 6 {
		v := bili.Video{
			BVID:     "BV100" + string(rune('0'+i)),
			Title:    "宽屏视频 " + string(rune('A'+i)) + "：副屏对齐主屏展示测试",
			Cover:    "wide:" + coverHues[i%len(coverHues)],
			Duration: time.Duration(180+i*45) * time.Second,
		}
		v.Owner.Name = "测试UP主"
		vids = append(vids, v)
	}
	a.newBiliService = func(bili.Config) bili.Service {
		return &stubBiliService{recommendFn: func(context.Context, int) ([]bili.Video, error) { return vids, nil }}
	}
	a.splitSetSide(modeBili)
	a.ensureBili().img.fetch = fakeCover
	secT.Frame()
	waitUntil(t, a, secT, "detached bili picker", func() bool { return secT.HasText(vids[0].Title) })
	waitUntil(t, a, secT, "detached bili covers", func() bool { return coversIn(a.bili.img) })
	shotThemes(t, a, secT, "split-window-bili", nil)

	bili0, ok := secT.Find(vids[0].Title)
	if !ok {
		t.Fatalf("missing bili feed item: %v", secT.Texts())
	}
	if bili0.W < 260 {
		t.Fatalf("detached 16:9 tile width = %.1f, want >= 260 (main-screen scale)", bili0.W)
	}
}
