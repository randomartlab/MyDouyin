package app

import (
	"testing"
	"time"

	"douyin/internal/dy"
)

func TestDouyinBoostReleaseAfterPaintGap(t *testing.T) {
	a := &app{mode: modeDouyin}
	a.setBoostRate(3)
	a.fwd.boosted = true
	a.dmSprites.layerMoving = true
	a.dmSprites.layerNow = time.Now()
	s := &slot{danmaku: []dy.Danmaku{
		{At: 9 * time.Second, Text: "active"},
		{At: 12 * time.Second, Text: "new"},
	}}
	paint := func(at time.Duration) map[string]dmFlying {
		out, _ := flyDanmakuArea(a, &s.dm, s.danmaku, sameDanmaku, at, 1280, 720, dmPointer{})
		return indexFlyingByText(out)
	}
	before := paint(10 * time.Second)
	// One second elapsed at 3x. The key was released just before this paint.
	a.dmSprites.layerNow = a.dmSprites.layerNow.Add(time.Second)
	a.fwd.boosted = false
	after := paint(13 * time.Second)
	if len(after) != 2 || after["active"].x >= before["active"].x {
		t.Fatalf("release mistaken for a seek: %v", after)
	}
}

func TestDouyinBoostReleaseKeepsScrubFloor(t *testing.T) {
	a := &app{mode: modeDouyin}
	a.setBoostRate(3)
	a.fwd.boosted = true
	a.dmSprites.layerMoving = true
	a.dmSprites.layerNow = time.Now()
	s := &slot{v: dy.Video{Duration: time.Minute}, dec: &paced{}, danmaku: []dy.Danmaku{
		{At: 9 * time.Second, Text: "skipped"},
		{At: 12 * time.Second, Text: "new"},
	}}
	paint := func(at time.Duration) []dmFlying {
		out, _ := flyDanmakuArea(a, &s.dm, s.danmaku, sameDanmaku, at, 1280, 720, dmPointer{})
		return out
	}
	paint(time.Second)
	a.seek(s, 10*time.Second)
	if out := paint(10 * time.Second); len(out) != 0 {
		t.Fatalf("scrub replayed skipped comments: %v", out)
	}
	a.dmSprites.layerNow = a.dmSprites.layerNow.Add(time.Second)
	a.fwd.boosted = false
	if out := paint(13 * time.Second); len(out) != 1 || out[0].d.Text != "new" {
		t.Fatalf("release replayed skipped comments: %v", out)
	}
}

func TestDouyinBoostReleaseBeforePaint(t *testing.T) {
	for _, rate := range []float64{2, 3} {
		a := &app{mode: modeDouyin}
		a.setBoostRate(rate)
		s := &slot{danmaku: []dy.Danmaku{
			{At: time.Second, Text: "expired"},
			{At: 11 * time.Second, Text: "active"},
		}}
		paint := func(at time.Duration) dmFlying {
			// The stage loads and prunes before the canvas paints at the new rate.
			a.loadDanmaku(s, at)
			out, _ := flyDanmakuArea(a, &s.dm, s.danmaku, sameDanmaku, at, 1280, 720, dmPointer{})
			if len(out) != 1 || out[0].d.Text != "active" {
				t.Fatalf("%gx at %v, boosted=%t: expected only active, got %v", rate, at, a.fwd.boosted, out)
			}
			return out[0]
		}
		a.fwd.boosted = true
		before := paint(26 * time.Second)
		a.fwd.boosted = false
		after := paint(26 * time.Second)
		assertNearX(t, "release", after.x, before.x, 0.5)
		if after.y != before.y || paint(26100*time.Millisecond).x >= after.x {
			t.Fatal("active comment changed lane or stopped on release")
		}
	}
}
