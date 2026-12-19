package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/hg"
	livepkg "douyin/internal/live"

	"github.com/egoist/mygo/ui"
)

func middleClickAt(tt *ui.Tester, x, y float32) {
	tt.PressButton(2, x, y)
	tt.ReleaseButton(2, x, y)
}

// #963: the right button set to 切换网页全屏 and the middle button to
// 切换全屏 each do theirs on the picture, the bar's buttons keep their own
// clicks, and a button set to 无 is left alone.
func TestPictureRightTheaterMiddleFullScreen(t *testing.T) {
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
	a.hgOpenPlayer(hg.Series{ID: "ser-963b", Title: "中键全屏剧", EpisodeCount: len(eps)}, eps, 0)
	waitUntil(t, a, tt, "ep-1 ready", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	tt.Move(400, 300)
	tt.Frame()
	full, ok := tt.Find("全屏")
	if !ok {
		t.Fatalf("no 全屏 button: %q", tt.Texts())
	}
	px, py := full.X-200, full.Y-150

	middleClickAt(tt, px, py)
	tt.Frame()
	if a.fullScreen() || a.theater {
		t.Fatalf("middle click at 无: fullScreen %v theater %v", a.fullScreen(), a.theater)
	}

	a.setRightClick(pictureTheater)
	a.middleClick = pictureFullScreen
	tt.RightClickAt(px, py)
	tt.Frame()
	if !a.theater || a.fullScreen() || len(tt.Menu()) != 0 {
		t.Fatalf("right click: theater %v fullScreen %v menu %q, want 网页全屏 alone", a.theater, a.fullScreen(), tt.Menu())
	}
	tt.RightClickAt(px, py)
	tt.Frame()
	if a.theater || a.fullScreen() {
		t.Fatalf("second right click: theater %v fullScreen %v, want both off", a.theater, a.fullScreen())
	}

	middleClickAt(tt, px, py)
	tt.Frame()
	if !a.fullScreen() || a.autoScroll.on() {
		t.Fatalf("middle click: fullScreen %v autoscroll %v", a.fullScreen(), a.autoScroll.on())
	}
	tt.Move(px, py)
	tt.Frame()
	next, ok := tt.Find("下一集")
	if !ok {
		t.Fatalf("no 下一集 button: %q", tt.Texts())
	}
	middleClickAt(tt, next.X+next.W/2, next.Y+next.H/2)
	tt.Frame()
	if !a.fullScreen() {
		t.Fatal("a middle click on the bar's 下一集 left full screen")
	}
	middleClickAt(tt, px, py)
	tt.Frame()
	if a.fullScreen() {
		t.Fatal("second middle click did not leave full screen")
	}
}

// #963: on 抖音 the playing picture takes the right button's 网页全屏, while
// a cover card's right click still opens its preview (#917).
func TestPictureRightTheaterDouyin(t *testing.T) {
	t.Parallel()
	a, tt := coverFeed(t)
	a.setRightClick(pictureTheater)
	rightClickCard(t, tt, "推荐视频1")
	if a.theater || !a.dyPreview.open {
		t.Fatalf("cover card right click: theater %v preview %v", a.theater, a.dyPreview.open)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	a.setFeedGrid(false)
	tt.Frame()
	tt.RightClickAt(500, 300)
	tt.Frame()
	if !a.theater || a.fullScreen() {
		t.Fatalf("right click on the picture: theater %v fullScreen %v", a.theater, a.fullScreen())
	}
}

// #963: with MyBili's own right-click action (#361) set, the right button is
// MyBili's; the middle button still does the global choice.
func TestPictureMiddleClickWithBiliRightAction(t *testing.T) {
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
	a.setRightClick(pictureTheater)
	a.middleClick = pictureFullScreen
	bp.drawerOpen = false
	a.biliRight = [2]biliRightAction{biliRightComments, biliRightNone}

	tt.RightClickAt(x, y)
	tt.Frame()
	if a.theater || !bp.drawerOpen {
		t.Fatalf("right click with B 站's action: theater %v comments %v", a.theater, bp.drawerOpen)
	}
	middleClickAt(tt, x, y)
	tt.Frame()
	if !a.fullScreen() {
		t.Fatal("middle click on the B 站 picture did not go full screen")
	}
}

// #963: on 聚合直播 the right button's 网页全屏 fills the window with the
// room and back.
func TestPictureRightTheaterLiveCell(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.a.liveSetLayout(liveLayout1x1)
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "660964", "", "网页全屏直播", "虎牙主播", "")
	env.settle()

	env.a.setRightClick(pictureTheater)
	env.tt.RightClickAt(640, 360)
	env.tt.Frame()
	if !env.a.theater || env.a.fullScreen() || len(env.tt.Menu()) != 0 {
		t.Fatalf("right click: theater %v fullScreen %v menu %q", env.a.theater, env.a.fullScreen(), env.tt.Menu())
	}
	env.tt.RightClickAt(640, 360)
	env.tt.Frame()
	if env.a.theater {
		t.Fatal("second right click did not leave 网页全屏")
	}
}

// #963: a settings.json from before the choice, with rightClickFullScreen
// on, keeps the right button at 切换全屏, and a choice made since wins.
func TestPictureClickLegacySettingMigrates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, file string
		want       pictureAction
	}{
		{"old switch on", `{"rightClickFullScreen":true}`, pictureFullScreen},
		{"new choice", `{"rightClickFullScreen":true,"rightClickAction":"theater"}`, pictureTheater},
		{"nothing", `{}`, pictureNone},
	} {
		file := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(file, []byte(tc.file), 0o644); err != nil {
			t.Fatal(err)
		}
		a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
		a.loadSettings(file)
		if got := a.pictureButtonAction(1); got != tc.want {
			t.Fatalf("%s: right button %q, want %q", tc.name, got, tc.want)
		}
		if a.middleClick != pictureNone {
			t.Fatalf("%s: middle button %q, want 无", tc.name, a.middleClick)
		}
		flushTestSettings(t, a)
	}
}

// #963: both choices made in 设置 → 播放与弹幕 survive a restart, and the
// file still tells an older build the right button goes full screen.
func TestPictureClickSettingsPersist(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	tvClickScrolled(t, a, tt, "鼠标右键切换全屏开关") // brings the rows near
	tt.Frame()
	var right, middle ui.Rect
	for range 10 {
		var ok, ok2 bool
		right, ok = tt.Find("鼠标右键动作选择")
		middle, ok2 = tt.Find("鼠标中键动作选择")
		if !ok || !ok2 {
			t.Fatalf("no action choices: %q", tt.Texts())
		}
		if middle.H >= right.H {
			break
		}
		tt.Scroll(550, 200, 0, 80)
		tt.Advance(100 * time.Millisecond)
		tvFrames(a, tt, 1)
	}
	tt.ClickAt(right.X+right.W*0.8, right.Y+right.H/2) // 切换网页全屏, the last
	tt.Frame()
	tt.ClickAt(middle.X+middle.W/2, middle.Y+middle.H/2) // 切换全屏, the middle
	tt.Frame()
	if a.pictureButtonAction(1) != pictureTheater || a.middleClick != pictureFullScreen {
		t.Fatalf("picked: right %q middle %q, want theater and fullscreen", a.pictureButtonAction(1), a.middleClick)
	}
	flushTestSettings(t, a)

	next := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	next.loadSettings(file)
	if next.pictureButtonAction(1) != pictureTheater || next.middleClick != pictureFullScreen {
		t.Fatalf("after restart: right %q middle %q", next.pictureButtonAction(1), next.middleClick)
	}
	flushTestSettings(t, next)

	next.setRightClick(pictureFullScreen)
	next.saveSettings()
	flushTestSettings(t, next)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["rightClickFullScreen"] != true || saved["rightClickAction"] != "fullscreen" {
		t.Fatalf("saved %s, want rightClickFullScreen true beside rightClickAction fullscreen", raw)
	}
}
