package app

import (
	"slices"
	"testing"
)

// #1043: Windows plays no faster than the speed menu's fastest, 3x, as
// IMFMediaEngine shows key frames alone above it; the others go to 4x.
func TestSpeed1043FastestPerPlatform(t *testing.T) {
	t.Parallel()
	menu := slices.Max(speeds)
	for goos, want := range map[string]float64{"windows": menu, "darwin": 4, "linux": 4} {
		if got := fastestSpeed(goos); got != want {
			t.Errorf("fastestSpeed(%s) = %g, want %g", goos, got, want)
		}
	}
	if menu != 3 {
		t.Fatalf("the speed menu tops out at %gx, want 3x", menu)
	}
}

// #1043: here, every way to a speed stops at maxSpeed: a speed set, a
// saved one, 长按前进's choices and a 4x saved on another platform.
func TestSpeed1043CeilingBoundsEverySpeed(t *testing.T) {
	t.Parallel()
	for _, s := range []float64{maxSpeed, maxSpeed + 0.01, 3.25, 4, 9} {
		if got := clampSpeed(s); got > maxSpeed || s >= maxSpeed && got != maxSpeed {
			t.Errorf("clampSpeed(%g) = %g, want at most %g", s, got, maxSpeed)
		}
	}
	if got := clampSpeed(maxSpeed - 0.25); got != maxSpeed-0.25 {
		t.Errorf("clampSpeed(%g) = %g, under the ceiling it stays", maxSpeed-0.25, got)
	}
	if top := slices.Max(boostRates); top != maxSpeed {
		t.Errorf("长按前进 offers up to %gx, want %gx", top, maxSpeed)
	}
	if got := normalizeBoostRate(4); got != maxSpeed {
		t.Errorf("a saved 4x 长按前进 plays at %gx, want %gx", got, maxSpeed)
	}
	a := &app{}
	a.setSpeed(modeDouyin, 4)
	if got := a.speedOf(modeDouyin); got != maxSpeed {
		t.Errorf("setSpeed 4x plays at %gx, want %gx", got, maxSpeed)
	}
}
