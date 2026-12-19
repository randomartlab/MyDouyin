package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/hg"
	livepkg "douyin/internal/live"

	"github.com/egoist/mygo/ui"
)

// #963: 播放时鼠标右键切换全屏, off by default, has a right click on a
// playing video's picture go full screen and back; the bar's buttons keep
// their own right click.
func TestRightClickFullScreenOnPicture(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  time.Minute,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, time.Minute)
	a.switchMode(modeHongguo)
	tt.Frame()
	eps := []hg.Episode{{ID: "ep-1", Index: 1, Duration: time.Minute}, {ID: "ep-2", Index: 2, Duration: time.Minute}}
	a.hgOpenPlayer(hg.Series{ID: "ser-963", Title: "右键全屏剧", EpisodeCount: len(eps)}, eps, 0)
	waitUntil(t, a, tt, "ep-1 ready", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	tt.Move(400, 300)
	tt.Frame()
	full, ok := tt.Find("全屏")
	if !ok {
		t.Fatalf("no 全屏 button: %q", tt.Texts())
	}
	px, py := full.X-200, full.Y-150 // on the picture, above the bar

	tt.RightClickAt(px, py)
	tt.Frame()
	tt.CloseMenu()
	if a.fullScreen() {
		t.Fatal("a right click went full screen with the setting off")
	}

	a.rightClickFullScreen = true
	tt.RightClickAt(px, py)
	tt.Frame()
	if !a.fullScreen() || !a.theater || len(tt.Menu()) != 0 {
		t.Fatalf("right click on the picture: fullScreen %v theater %v menu %q", a.fullScreen(), a.theater, tt.Menu())
	}
	tt.Move(px, py)
	tt.Frame()
	if err := tt.RightClick("下一集"); err != nil {
		t.Fatalf("right click 下一集: %v", err)
	}
	tt.Frame()
	tt.CloseMenu()
	if !a.fullScreen() {
		t.Fatal("a right click on the bar's 下一集 left full screen")
	}
	tt.RightClickAt(px, py)
	tt.Frame()
	if a.fullScreen() || a.theater {
		t.Fatalf("second right click: fullScreen %v theater %v, want both off", a.fullScreen(), a.theater)
	}
}

// #963: on 抖音, the single-video picture goes full screen on a right
// click, while a cover card's right click still opens its preview (#917).
func TestRightClickFullScreenDouyin(t *testing.T) {
	t.Parallel()
	a, tt := coverFeed(t)
	a.rightClickFullScreen = true
	rightClickCard(t, tt, "推荐视频1")
	if a.fullScreen() || !a.dyPreview.open {
		t.Fatalf("cover card right click: fullScreen %v preview %v", a.fullScreen(), a.dyPreview.open)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	a.setFeedGrid(false)
	tt.Frame()
	if !tt.HasText("全屏") {
		t.Fatalf("no single-video player: %q", tt.Texts())
	}
	tt.RightClickAt(500, 300)
	tt.Frame()
	if !a.fullScreen() {
		t.Fatal("right click on the playing picture did not go full screen")
	}
	tt.RightClickAt(500, 300)
	tt.Frame()
	if a.fullScreen() {
		t.Fatal("second right click did not leave full screen")
	}
}

// #963: MyBili's own right-click action (#361) wins over the global one;
// with it at 无, the global right click goes full screen.
func TestRightClickFullScreenYieldsToBiliAction(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	tt.SetSize(1400, 860)
	tt.Frame()
	bp := a.bili.player
	full, ok := tt.Find("全屏")
	if !ok {
		t.Fatalf("no 全屏 button: %q", tt.Texts())
	}
	x, y := full.X-200, full.Y-150
	a.rightClickFullScreen = true

	bp.drawerOpen = false
	a.biliRight = [2]biliRightAction{biliRightComments, biliRightNone}
	tt.RightClickAt(x, y)
	tt.Frame()
	if a.fullScreen() || !bp.drawerOpen {
		t.Fatalf("B 站 action set: fullScreen %v comments %v", a.fullScreen(), bp.drawerOpen)
	}

	a.biliRight = [2]biliRightAction{}
	tt.Advance(time.Second)
	tt.RightClickAt(x, y)
	tt.Frame()
	if !a.fullScreen() {
		t.Fatal("B 站 at 无: the right click did not go full screen")
	}
}

// #963: the switch in 设置 → 播放与弹幕 is off on a first launch and its
// state survives a restart.
func TestRightClickFullScreenSettingPersists(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if a.rightClickFullScreen {
		t.Fatal("right-click full screen is on by default")
	}
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	tvClickScrolled(t, a, tt, "鼠标右键切换全屏开关")
	tt.Frame()
	if !a.rightClickFullScreen {
		t.Fatal("the switch did not turn it on")
	}
	flushTestSettings(t, a)

	next := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	next.loadSettings(file)
	if !next.rightClickFullScreen {
		t.Fatal("right-click full screen did not survive a restart")
	}
	flushTestSettings(t, next)
}

// #963: on 聚合直播, a right click on the room's picture goes full screen and
// back instead of opening the cell's menu; turned off, the menu opens.
func TestRightClickFullScreenLiveCell(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.a.liveSetLayout(liveLayout1x1)
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "660963", "", "右键全屏直播", "虎牙主播", "")
	env.settle()

	env.tt.RightClickAt(640, 360)
	env.tt.Frame()
	if env.a.fullScreen() || len(env.tt.Menu()) == 0 {
		t.Fatalf("setting off: fullScreen %v menu %q", env.a.fullScreen(), env.tt.Menu())
	}
	env.tt.CloseMenu()

	env.a.rightClickFullScreen = true
	env.tt.RightClickAt(640, 360)
	env.tt.Frame()
	if !env.a.fullScreen() || !env.a.theater || len(env.tt.Menu()) != 0 {
		t.Fatalf("right click: fullScreen %v theater %v menu %q", env.a.fullScreen(), env.a.theater, env.tt.Menu())
	}
	env.tt.RightClickAt(640, 360)
	env.tt.Frame()
	if env.a.fullScreen() || env.a.theater {
		t.Fatalf("second right click: fullScreen %v theater %v", env.a.fullScreen(), env.a.theater)
	}
}
