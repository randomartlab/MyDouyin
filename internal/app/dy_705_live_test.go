package app

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/media"
	"github.com/egoist/mygo"
)

// Supply a public creator with at least two available replays.
func TestDyReplayPlayback(t *testing.T) {
	uid := os.Getenv("DY_REPLAY_UID")
	if testing.Short() || uid == "" {
		t.Skip("set DY_REPLAY_UID to exercise the public replay service")
	}
	c, err := dy.NewAt(t.TempDir(), &http.Transport{})
	if err != nil {
		t.Fatal(err)
	}
	next := c.LiveReplays(dy.User{UID: uid})
	for page := range 2 {
		items, err := next()
		if err != nil || len(items) == 0 {
			t.Fatalf("page %d count=%d error=%v", page, len(items), err)
		}
		v := items[0]
		t.Logf("page %d count=%d time=%v duration=%v qualities=%d cover=%t", page, len(items), v.Created, v.Duration, len(v.Qualities), v.Cover != "")
		if v.Created.IsZero() || v.Duration <= 0 || v.PlayURL == "" || v.Cover == "" {
			t.Fatal("incomplete replay metadata")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		a := &app{c: c, mode: modeDouyin}
		if page == 1 && media.NativeAvailable {
			a.win = &mygo.Window{} // select native playback without presenting a window
		}
		pl, err := a.build(ctx, v, a.vodOptionsFunc(), onOff(page == 1, "720P", ""), 0, 0, nil)
		if err != nil {
			cancel()
			t.Errorf("replay open failed: %v", err)
			continue
		}
		w, h := pl.vp.Size()
		if a.win != nil {
			pl.live.SetMuted(true)
			pl.live.Seek(v.Duration / 2)
			pl.live.Play()
			for end := time.Now().Add(10 * time.Second); pl.live.Seeking() && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				_, _ = pl.live.Frame()
			}
			img, err := pl.live.Snapshot()
			if err != nil || img == nil || pl.live.Position() < v.Duration/2-time.Second {
				t.Errorf("native replay seek position=%v err=%v", pl.live.Position(), err)
			} else {
				t.Logf("native seek position=%v picture=%v", pl.live.Position(), img.Bounds())
			}
		}
		pl.close()
		cancel()
		t.Logf("decoded %dx%d", w, h)
		if w*h == 0 {
			t.Fatal("no replay picture")
		}
	}
}
