package app

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/media"
)

// #335: when the controls hide, a thin progress line stays at the foot of
// the video; it goes when the controls come back and in 清屏.
func TestBiliMiniProgressWhenControlsHide(t *testing.T) {
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	waitUntil(t, a, tt, "stream", func() bool { return a.bili.player.pl.vp != nil })
	bp := a.bili.player
	if fp, ok := bp.pl.vp.(*fakeHGVideoPlayer); ok {
		fp.mu.Lock()
		fp.pos, fp.dur = 30*time.Second, time.Minute
		fp.mu.Unlock()
	}
	tt.SetSize(1100, 760)
	tt.Frame()
	tt.Move(300, 300) // over the stage: the controls show
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("进度"); !ok {
		t.Fatal("controls not shown at first")
	}
	if _, ok := tt.Find("迷你进度条"); ok {
		t.Fatal("mini progress drawn under the full controls")
	}

	tt.Advance(controlsHideAfter + 500*time.Millisecond)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("进度"); ok {
		t.Fatal("controls did not hide")
	}
	if _, ok := tt.Find("迷你进度条"); !ok {
		t.Fatal("no mini progress with the controls hidden")
	}
	if dir := os.Getenv("DY_PAYWALL_SHOT"); dir != "" {
		shoot(t, tt, filepath.Join(dir, "bili-mini-progress.png"))
	}

	a.clear = true
	tt.Frame()
	if _, ok := tt.Find("迷你进度条"); ok {
		t.Fatal("mini progress drawn in 清屏")
	}
}

// Pointing at the progress bar asks bilibili.com for the part's preview frames,
// once, and shows the frame there above the time, as bilibili.com does.
func TestBiliSeekPreviewFrame(t *testing.T) {
	var shots atomic.Int32
	// Encoded once, up front: under -race the encode alone takes 2.6 s of
	// waitUntil's 5 s.
	sheet := pngBytes(4800, 2700)
	svc := &stubBiliService{
		videoShotFn: func(bvid string, cid int64) (*media.Frames, error) {
			shots.Add(1)
			if bvid != "BV1cm0000001" || cid != 3001 {
				return nil, errors.New("asked for another part's frames")
			}
			// HD, as bilibili.com gives newer videos (2026-12-11): 4800×2700 a sheet, past the
			// size a sheet is decoded to.
			return media.VideoshotFrames([]string{"https://bimp.hdslb.com/videoshotpvhdboss/3001-0001.jpg"}, 10, 10, 480, 270, []int64{0, 0, 10, 20, 30, 40, 50}), nil
		},
		fetchImageFn: func(string) ([]byte, error) { return sheet, nil },
	}
	a, tt := newBiliPlayingApp(t, svc)
	waitUntil(t, a, tt, "stream", func() bool { return a.bili.player.pl.vp != nil })
	tt.SetSize(1100, 760)
	tt.Move(300, 300)
	tt.Frame()
	bar, ok := tt.Find("进度")
	if !ok {
		t.Fatal("no progress bar")
	}
	if shots.Load() != 0 {
		t.Fatal("frames asked for before the pointer went over the bar")
	}

	tt.Move(bar.X+bar.W*0.5, bar.Y+bar.H/2)
	waitUntil(t, a, tt, "preview frame", func() bool { _, ok := tt.Find("预览画面"); return ok })
	tt.Move(bar.X+bar.W*0.8, bar.Y+bar.H/2)
	tt.Frame()
	if _, ok := tt.Find("预览画面"); !ok {
		t.Fatal("frame gone as the pointer moved along the bar")
	}
	if n := shots.Load(); n != 1 {
		t.Fatalf("videoshot asked %d times for one part, want once", n)
	}
	if dir := os.Getenv("DY_PAYWALL_SHOT"); dir != "" {
		shoot(t, tt, filepath.Join(dir, "bili-seek-preview.png"))
	}
}
