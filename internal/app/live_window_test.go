package app

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	livepkg "douyin/internal/live"
)

func TestLiveWindowPopOutAndDock(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	a.liveSetLayout(liveLayout2x2)
	for i, p := range []livepkg.Platform{livepkg.PlatformHuya, livepkg.PlatformDouyu, livepkg.PlatformBili, livepkg.PlatformDouyin} {
		a.liveOpenRoomInSlot(i, p, "669", "", "", "", "")
	}
	env.settle()
	l := a.ml
	cell := l.cells[1]
	vp := cell.pl.vp.(*fakeLiveVideoPlayer)
	gen := cell.wsGen
	if !vp.isMuted() {
		t.Fatal("second pane did not start muted")
	}
	var btn ui.Rect
	for _, n := range env.tt.AccessAll() {
		if n.Name == "独立窗口播放" && n.Bounds.Y < 160 && n.Bounds.X > btn.X {
			btn = n.Bounds
		}
	}
	if btn.W == 0 {
		t.Fatal("no pop-out button in top right pane")
	}
	env.tt.ClickAt(btn.X+btn.W/2, btn.Y+btn.H/2)
	env.settle()
	if len(l.windows) != 1 || l.layout != liveLayout1Plus2 || l.cells[1].platform != livepkg.PlatformBili || l.cells[3].hasRoom() {
		t.Fatalf("after pop-out: windows=%d layout=%s second=%s", len(l.windows), l.layout, l.cells[1].platform)
	}
	lw := l.windows[0]
	if lw.cell != cell || cell.idx != -1 || cell.owner != lw || vp.isMuted() {
		t.Fatal("pop-out lost cell or kept pane muted")
	}
	check := func() {
		t.Helper()
		if cell.pl.vp != vp || vp.isClosed() || !vp.Playing() || cell.wsGen != gen || env.backend.activeDanmakuCount(cell.platform, cell.roomID) != 1 || env.backend.resolveCount(cell.platform, cell.roomID) != 1 {
			t.Fatal("moving a playing room restarted playback or chat")
		}
	}
	check()
	if got := a.liveOpenRoomInWindow(cell.platform, cell.roomID, "", "", "", ""); got != lw {
		t.Fatal("duplicate room opened a second window")
	}
	tt := ui.NewTester(lw.view, 1080, 680)
	tt.Frame()
	if err := tt.Click("收回主窗口"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	env.settle()
	if !lw.closed || len(l.windows) != 0 || l.layout != liveLayout2x2 || l.cells[3] != cell || cell.owner != nil || l.focusedSlot != 3 {
		t.Fatal("dock did not expand and focus the first free pane")
	}
	lw.close()
	check()
}

func TestLiveWindowIndependentPlaybackAndChat(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a, b := env.a, env.backend
	a.now = nil // Use the tester's time base for flying messages.
	b.canSend[livepkg.PlatformBili] = true
	b.dmFeeds["bilibili:6"] = []livepkg.DanmakuMsg{{Text: "干杯", User: "观众", SuperChat: true, Price: 50, Color: 0xff00ff}}
	a.switchMode(modeLive)
	a.liveOpenRoomInSlot(0, livepkg.PlatformBili, "6", "", "", "", "")
	// Move before dispatching the resolve and chat callbacks.
	lw := a.liveOpenRoomInWindow(livepkg.PlatformBili, "6", "", "", "", "")
	second := a.liveOpenRoomInWindow(livepkg.PlatformHuya, "7", "", "", "", "")
	third := a.liveOpenRoomInWindow(livepkg.PlatformDouyu, "8", "", "", "", "")
	env.settle()
	if len(a.ml.windows) != 3 || a.ml.cells[0].hasRoom() || !a.liveAnyWindowPlaying() {
		t.Fatal("rooms did not open in three independent windows")
	}
	a.ml.globalMuted = true
	a.liveSetAllDanmaku(false)
	a.liveApplyVolume()
	a.switchMode(modeDouyin)
	env.settle()
	for _, w := range a.ml.windows {
		cell := w.cell
		if !cell.pl.vp.Playing() || cell.pl.vp.(*fakeLiveVideoPlayer).isMuted() || b.activeDanmakuCount(cell.platform, cell.roomID) != 1 {
			t.Fatalf("switching mode interrupted room %s", cell.roomID)
		}
	}
	cell := lw.cell
	if !cell.wsOnline || len(cell.bullets) != 1 || cell.bullets[0].Color != 0xff00ff {
		t.Fatal("in-flight SC did not follow the room")
	}
	tt := ui.NewTester(lw.view, 1080, 680)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	pixels := tt.Image().Pix
	colored := 0
	for i := 0; i < len(pixels); i += 4 {
		if pixels[i] > 180 && pixels[i+1] < 90 && pixels[i+2] > 180 {
			colored++
		}
	}
	if colored < 20 {
		t.Fatalf("no magenta SC rendered over the video: %d pixels", colored)
	}
	key := func(k ui.Key) { t.Helper(); tt.Key(0, k); tt.Frame() }
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatalf("click %s: %v", name, err)
		}
		tt.Frame()
	}
	key(ui.KeyM)
	if !cell.pl.vp.(*fakeLiveVideoPlayer).isMuted() || second.cell.pl.vp.(*fakeLiveVideoPlayer).isMuted() {
		t.Fatal("mute leaked across windows")
	}
	key(ui.KeyDown)
	if cell.volume != .9 || cell.muted || second.cell.volume != 1 || !a.ml.globalMuted {
		t.Fatal("volume was not local to the window")
	}
	key(ui.KeyUp)
	a.volumeStepPct = 1
	key(ui.KeyDown)
	if cell.volume != .99 || second.cell.volume != 1 {
		t.Fatalf("1%% step: first=%g second=%g", cell.volume, second.cell.volume)
	}
	tt.Key(ui.Shift, ui.KeyEqual)
	if cell.volume != 1 {
		t.Fatalf("volume up in detached live room = %g", cell.volume)
	}
	key(ui.KeySpace)
	if cell.pl.vp.Playing() || !third.cell.pl.vp.Playing() {
		t.Fatal("pause affected wrong window")
	}
	key(ui.KeySpace)
	key(ui.KeyB)
	if cell.danmakuOn || !second.cell.danmakuOn || !cell.wsOnline {
		t.Fatal("danmaku toggle interrupted chat or sibling")
	}
	key(ui.KeyX)
	if !tt.HasText("SC ¥50") || !tt.HasText("干杯") {
		t.Fatal("missing super chat in the window drawer")
	}
	cell.chatDraft = "来自独立窗口"
	tt.Frame()
	click("发送")
	env.settle()
	b.mu.Lock()
	sent := len(b.sentDanmaku) == 1 && b.sentDanmaku[0] == "6:来自独立窗口"
	b.mu.Unlock()
	if !sent {
		t.Fatal("chat was not sent to the window's room")
	}
	key(ui.KeyX)
	click("切换画质")
	click("超清")
	env.settle()
	tt.Frame()
	click("切换线路")
	click("备用线路 ALI")
	env.settle()
	tt.Frame()
	if cell.qualityID != "2000" || cell.lineID != "ali" || b.resolveCount(cell.platform, "6") != 3 || b.resolveCount(second.cell.platform, "7") != 1 {
		t.Fatalf("quality or line selection went to wrong room: %q %q", cell.qualityID, cell.lineID)
	}
	key(ui.KeyF)
	click("切换画质")
	key(ui.KeyEscape)
	if cell.menuOpen != "" || !lw.fullScreen() {
		t.Fatal("Escape should dismiss menu first")
	}
	key(ui.KeyEscape)
	if lw.fullScreen() {
		t.Fatal("Escape did not exit fullscreen")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	if !lw.pinned || second.pinned {
		t.Fatal("pin shortcut was not local")
	}
	tt.RightClickAt(400, 300)
	tt.Frame()
	if err := tt.ChooseMenuItem("置顶窗口"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if lw.pinned {
		t.Fatal("could not unpin from context menu")
	}
	key(ui.KeyR)
	env.settle()
	if b.resolveCount(cell.platform, "6") != 4 {
		t.Fatal("refresh did not re-resolve stream")
	}
	second.awayMin = true
	if !a.liveAnyWindowAway() || !a.liveAnyWindowPlaybackActive() {
		t.Fatal("missing background playback")
	}
	old := second.cell.pl.vp.(*fakeLiveVideoPlayer)
	old.setErr(errors.New("decoder failed"))
	a.followVideo()
	env.settle()
	if !old.isClosed() || second.cell.fallbackStage != 1 || !second.cell.pl.vp.Playing() {
		t.Fatal("minimized window did not retry the H.264 candidate")
	}
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if !lw.closed || len(a.ml.windows) != 2 || !third.cell.pl.vp.Playing() {
		t.Fatal("close affected sibling playback")
	}
	vp, gen := third.cell.pl.vp, third.cell.wsGen
	third.dockToMain()
	env.settle()
	if a.mode != modeLive || a.ml.cells[0].pl.vp != vp || !vp.Playing() || a.ml.cells[0].wsGen != gen {
		t.Fatal("docking from another mode interrupted the stream or chat")
	}
	a.liveClose()
	if !second.closed || vp.Playing() || len(a.liveWindows()) != 0 {
		t.Fatal("shutdown left windows playing")
	}
}

func TestLiveWindowFullGridAndDuplicateRoom(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	lw := a.liveOpenRoomInWindow(livepkg.PlatformHuya, "9", "", "", "", "")
	a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "9", "", "", "", "")
	env.settle()
	duplicate := a.ml.cells[0].pl.vp.(*fakeLiveVideoPlayer)
	if a.livePopOutCell(0) != lw || !duplicate.isClosed() || a.livePlaying() {
		t.Fatal("duplicate grid stream was not released")
	}
	for i, id := range []string{"1", "2", "3", "4"} {
		a.liveOpenRoomInSlot(i, livepkg.PlatformDouyu, id, "", "", "", "")
	}
	env.settle()
	l := a.ml
	l.focusedSlot = 2
	replaced := l.cells[2].pl.vp.(*fakeLiveVideoPlayer)
	vp := lw.cell.pl.vp
	lw.dockToMain()
	if !replaced.isClosed() || l.cells[2].pl.vp != vp || !vp.Playing() || l.cells[3].roomID != "4" {
		t.Fatal("full grid did not replace only focused pane")
	}
}

func TestLiveWindowRoomMenusAndMinimumSize(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "10", "", "", "", "")
	env.settle()
	original := a.ml.cells[0].pl.vp
	room := livepkg.SearchRoom{Platform: livepkg.PlatformDouyu, RoomID: "11", Anchor: "发现主播"}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			a.liveDiscoverRow(c, a.ml, room)
			a.liveChannelRow(c, a.ml, livepkg.Channel{ID: "sub", Platform: room.Platform, RoomID: room.RoomID, Name: "频道十一"})
		})
	}, 360, 160)
	tt.Frame()
	for _, label := range []string{"发现主播", "频道十一"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s", label)
		}
		tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		if err := tt.ChooseMenuItem("独立窗口打开"); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		tt.Frame()
		env.settle()
		if len(a.ml.windows) != 1 || a.ml.windows[0].cell.roomID != "11" || a.ml.cells[0].pl.vp != original || !original.Playing() {
			t.Fatal("room menu interrupted the grid or duplicated a window")
		}
	}
	child := ui.NewTester(a.ml.windows[0].view, liveMinWidth, liveMinHeight)
	child.Frame()
	child.Frame()
	for _, label := range []string{"收回主窗口", "关闭窗口", "互动", "全屏播放", "切换画质", "切换线路"} {
		if r, ok := child.Find(label); !ok || r.W <= 0 || r.X < 0 || r.X+r.W > liveMinWidth || r.Y+r.H > liveMinHeight {
			t.Errorf("minimum size clips %s: %v", label, r)
		}
	}
	env.tt.RightClickAt(760, 360)
	env.tt.Frame()
	if err := env.tt.ChooseMenuItem("独立窗口播放"); err != nil {
		t.Fatal(err)
	}
	env.settle()
	if len(a.ml.windows) != 2 || a.ml.windows[1].cell.pl.vp != original {
		t.Fatal("grid context menu lost the player")
	}
}

func TestLiveWindowSizeAndCascade(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	work := mygo.Rectangle{X: -1600, Y: 80, Width: 1600, Height: 900}
	if r := a.liveWindowBounds(work); r.Width != 1080 || r.Height != 680 {
		t.Fatalf("default bounds %v", r)
	}
	a.settingsSave.liveWindowSize = [2]int{920, 630}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	other := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	other.loadSettings(a.settingsFile)
	r := other.liveWindowBounds(work)
	if r.Width != 920 || r.Height != 630 || r.X != -1260 || r.Y != 215 {
		t.Fatalf("restored bounds %v", r)
	}
	next := liveCascadeBounds(work, other.settingsSave.liveWindowSize, []mygo.Rectangle{r})
	third := liveCascadeBounds(work, other.settingsSave.liveWindowSize, []mygo.Rectangle{r, next})
	if next.X != r.X+28 || next.Y != r.Y+28 || third.X != r.X-28 || third.Y != r.Y-28 {
		t.Fatalf("cascade %v %v %v", r, next, third)
	}
}
