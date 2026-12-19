package app

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/dy"

	"github.com/egoist/mygo/ui"
)

// stageWheelEnv is 推荐 playing three videos at half volume, the picture's
// left and right quarter points to turn the wheel at.
type stageWheelEnv struct {
	a           *app
	tt          *ui.Tester
	left, right float32
	y           float32
}

func newStageWheelEnv(t *testing.T, w stageWheel) *stageWheelEnv {
	t.Helper()
	a, tt := wheelFeedApp(t)
	a.stageWheel = w
	a.setVolume(0.5, false)
	pb := a.pictureBounds
	if pb.W <= 0 {
		t.Fatal("no picture drawn")
	}
	return &stageWheelEnv{a: a, tt: tt, left: pb.X + pb.W*0.25, right: pb.X + pb.W*0.75, y: pb.Y + pb.H/2}
}

// turn turns the wheel one notch at x with mods held and reports whether it
// went to another video and whether it changed the volume. It turns toward
// a video there is: down from the first, else up.
func (e *stageWheelEnv) turn(x float32, mods ui.Modifiers) (stepped, turnedVolume bool) {
	p := e.a.cur()
	idx, vol := p.idx, e.a.volume
	e.a.lastNav = time.Time{} // step's 400 ms between steps, on the wall clock
	e.tt.HoldModifiers(mods)
	e.tt.Wheel(x, e.y, 0, onOff(idx == 0, float32(120), -120))
	e.tt.HoldModifiers(0)
	e.tt.Frame()
	return p.idx != idx, e.a.volume != vol
}

func (e *stageWheelEnv) want(t *testing.T, where string, x float32, mods ui.Modifiers, step, volume bool) {
	t.Helper()
	stepped, turned := e.turn(x, mods)
	if stepped != step || turned != volume {
		t.Fatalf("%s: stepped %v, volume turned %v; want %v and %v", where, stepped, turned, step, volume)
	}
}

// #972: each 播放画面鼠标滚轮 choice steps videos or turns the sound on
// each half of the picture, and Alt does the other there.
func TestStageWheel972Modes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		wheel                   stageWheel
		leftVolume, rightVolume bool
	}{
		{stageWheelVideo, false, false},
		{stageWheelVolume, true, true},
		{stageWheelLeftVideo, false, true},
		{stageWheelLeftVolume, true, false},
	} {
		t.Run(cmp.Or(string(tc.wheel), "video"), func(t *testing.T) {
			t.Parallel()
			e := newStageWheelEnv(t, tc.wheel)
			e.want(t, "left half", e.left, 0, !tc.leftVolume, tc.leftVolume)
			e.want(t, "right half", e.right, 0, !tc.rightVolume, tc.rightVolume)
			e.want(t, "left half with Alt", e.left, ui.Alt, tc.leftVolume, !tc.leftVolume)
			e.want(t, "right half with Alt", e.right, ui.Alt, tc.rightVolume, !tc.rightVolume)
		})
	}
}

// #972: turning the sound with the wheel shows the new volume over the
// picture, as the volume keys do, and gives a video muted for itself its
// sound back (#980).
func TestStageWheel972VolumeShowsAndUnmutesTheVideo(t *testing.T) {
	t.Parallel()
	e := newStageWheelEnv(t, stageWheelVolume)
	e.a.shownVideo().v.ID = "v972"
	e.a.toggleVideoMute(e.a.shownVideo())
	e.tt.Frame()
	if !e.a.shownVideoMuted() {
		t.Fatal("the video did not mute for itself")
	}
	e.tt.Wheel(e.left, e.y, 0, -120)
	e.tt.Frame()
	if e.a.shownVideoMuted() || e.a.muted || !zoomIs(float32(e.a.volume), 0.6) {
		t.Fatalf("wheel up: video muted %v, muted %v, volume %v; want its sound back at 60%%", e.a.shownVideoMuted(), e.a.muted, e.a.volume)
	}
	if !e.tt.HasText("60%") {
		t.Fatalf("no 60%% shown over the picture: %q", e.tt.Texts())
	}
	e.tt.Wheel(e.right, e.y, 0, 120)
	e.tt.Frame()
	if !zoomIs(float32(e.a.volume), 0.5) || e.a.cur().idx != 0 {
		t.Fatalf("wheel down: volume %v, video %d; want 50%% on the same video", e.a.volume, e.a.cur().idx)
	}
}

// #972: Ctrl/⌘ + wheel still zooms, the window with 允许 Ctrl + 鼠标滚轮缩放界面
// on (#965) and the picture without (#484), on either half: it neither steps
// nor turns the sound.
func TestStageWheel972CtrlStillZooms(t *testing.T) {
	t.Parallel()
	for _, w := range []stageWheel{stageWheelVolume, stageWheelLeftVideo, stageWheelLeftVolume} {
		t.Run(string(w), func(t *testing.T) {
			t.Parallel()
			e := newStageWheelEnv(t, w)
			e.a.wheelZoom = true
			for _, x := range []float32{e.left, e.right} {
				e.want(t, fmt.Sprintf("Ctrl at x=%v", x), x, ui.Ctrl, false, false)
			}
			if !zoomIs(e.a.zoomScale(), 0.8) {
				t.Fatalf("window zoom %v after two Ctrl + wheel downs, want 80%%", e.a.zoomScale())
			}
			e.a.wheelZoom = false
			e.tt.HoldModifiers(ui.Cmd)
			e.tt.Wheel(e.right, e.y, 0, -120)
			e.tt.HoldModifiers(0)
			e.tt.Frame()
			if e.a.effectiveVideoZoom() < 1.09 || !zoomIs(float32(e.a.volume), 0.5) || e.a.cur().idx != 0 {
				t.Fatalf("⌘ + wheel up: picture zoom %v, volume %v, video %d", e.a.effectiveVideoZoom(), e.a.volume, e.a.cur().idx)
			}
		})
	}
}

// #972: the wheel over the comments beside the picture scrolls them, in any
// choice: no step, no sound.
func TestStageWheel972CommentsScroll(t *testing.T) {
	t.Parallel()
	e := newStageWheelEnv(t, stageWheelLeftVideo)
	sh := e.a.videoSheet(e.a.shownVideo())
	for i := range 40 {
		sh.items = append(sh.items, dy.Comment{ID: fmt.Sprint(i), Text: fmt.Sprintf("滚轮评论第 %d 条", i)})
	}
	sh.done = true
	e.a.comments(e.a.shownVideo())
	for range 3 {
		e.tt.Advance(videoSheetMotion.Duration)
		e.tt.Frame()
	}
	first, ok := e.tt.Find("滚轮评论第 0 条")
	if !ok {
		t.Fatalf("no comments beside the picture: %q", e.tt.Texts())
	}
	pb := e.a.pictureBounds
	if first.X < pb.X+pb.W {
		t.Fatalf("comment at x=%v sits over the picture %+v", first.X, pb)
	}
	e.y = first.Y + 4
	e.want(t, "over the comments", first.X+20, 0, false, false)
	e.tt.Advance(time.Second)
	e.tt.Frame()
	if after, ok := e.tt.Find("滚轮评论第 0 条"); ok && after.Y >= first.Y {
		t.Fatalf("the comments did not scroll: first at %v, was %v", after.Y, first.Y)
	}
}

// #972: 设置 → 播放与弹幕 → 画面与交互 picks the choice, which settings.json
// keeps, the default saving nothing.
func TestStageWheel972SettingsPersist(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"volume":0.5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if a.stageWheel != stageWheelVideo {
		t.Fatalf("default %q, want 切换视频", a.stageWheel)
	}
	tt := newTester(a)
	a.openSettings(settingsWatch)
	tt.Frame()
	for _, step := range stageWheels[1:] {
		tvClickScrolled(t, a, tt, "播放画面鼠标滚轮选择")
		tt.Frame()
		if err := tt.Click(step.label); err != nil {
			t.Fatalf("pick %s: %v", step.label, err)
		}
		tt.Frame()
		flushTestSettings(t, a)
		raw, err := os.ReadFile(file)
		var saved settings
		if err != nil || json.Unmarshal(raw, &saved) != nil || saved.StageWheel != string(step.wheel) {
			t.Fatalf("%s saved as %q, read error %v", step.label, saved.StageWheel, err)
		}
		next := &app{}
		next.loadSettings(file)
		if next.stageWheel != step.wheel {
			t.Fatalf("%s came back as %q", step.label, next.stageWheel)
		}
	}
}
