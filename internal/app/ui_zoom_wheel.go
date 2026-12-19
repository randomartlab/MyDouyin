package app

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// 允许 Ctrl + 鼠标滚轮缩放界面 (#965): turned on, the wheel turned with Ctrl,
// or Ctrl or ⌘ on macOS, over any part of the main window steps 界面大小
// by wheelZoomSteps' choice, within wheelZoomMins and wheelZoomMaxes, in
// place of whatever the wheel does there: scrolling, stepping videos, the
// volume, or a picture's zoom (#484, #933). Ctrl/⌘ + 0 puts it back to 100%.

// wheelZoomSteps, wheelZoomMins and wheelZoomMaxes are its choices in
// percent, each with its default. Above 150% the window's least size,
// 960×620 zoomed, outgrows a laptop's screen.
var (
	wheelZoomSteps = []int{5, 10}
	wheelZoomMins  = []int{75, 80, 90}
	wheelZoomMaxes = []int{110, 125, 150}
)

const (
	wheelZoomStepDefault = 10
	wheelZoomMinDefault  = 80
	wheelZoomMaxDefault  = 150
)

// wheelZoomNotch is how far a trackpad's two fingers move, in its own
// units, for one step: about a wheel's notch.
const wheelZoomNotch = 40

// wheelZoomBadgeTime is how long the corner badge shows a zoom.
const wheelZoomBadgeTime = 1200 * time.Millisecond

// pickPct is v if choices has it, else def.
func pickPct(v int, choices []int, def int) int {
	if slices.Contains(choices, v) {
		return v
	}
	return def
}

func (a *app) wheelZoomStepPct() int {
	return pickPct(a.wheelZoomStep, wheelZoomSteps, wheelZoomStepDefault)
}

// wheelZoomBounds are the zoom the wheel goes no further than.
func (a *app) wheelZoomBounds() (lo, hi float32) {
	return float32(pickPct(a.wheelZoomMin, wheelZoomMins, wheelZoomMinDefault)) / 100,
		float32(pickPct(a.wheelZoomMax, wheelZoomMaxes, wheelZoomMaxDefault)) / 100
}

// validUIScale reports whether settings.json's 界面大小 is one the app
// shows: in 5% steps, no smaller than the wheel's least and no larger
// than its most.
func validUIScale(z float32) bool {
	pct := float64(z) * 100
	return pct >= float64(slices.Min(wheelZoomMins)) && pct <= float64(slices.Max(wheelZoomMaxes)) &&
		math.Abs(pct-5*math.Round(pct/5)) < 0.01 // a float32 percent is off its step by a hair
}

// wheelZoomTo is the zoom a step of step percent up (d > 0) or down from z
// lands on, on the 5% grid and within lo and hi; a zoom already past a
// bound stays where it is rather than jumping back to it.
func wheelZoomTo(z float32, d, step int, lo, hi float32) float32 {
	next := float32(math.Round(float64(z)*100/5)*5+float64(d*step)) / 100
	if d > 0 {
		return max(z, min(hi, next))
	}
	return min(z, max(lo, next))
}

// zoomWheel takes ev if it is a wheel turn that zooms the window, as set,
// and zooms it. Every handler that takes the wheel asks it first, so that
// it wins over what that handler does with the wheel.
func (a *app) zoomWheel(ev ui.InputEvent) bool {
	if !a.wheelZoom || ev.Kind != ui.InputScroll || ev.Mods&(ui.Ctrl|ui.Cmd) == 0 {
		return false
	}
	if ev.Momentum || ev.DY == 0 {
		return true
	}
	d := onOff(ev.DY < 0, 1, -1)
	if ev.Precise {
		a.wheelZoomAcc += ev.DY
		if math.Abs(float64(a.wheelZoomAcc)) < wheelZoomNotch {
			return true
		}
		d = onOff(a.wheelZoomAcc < 0, 1, -1)
		a.wheelZoomAcc = 0
	}
	lo, hi := a.wheelZoomBounds()
	a.setUIScale(wheelZoomTo(a.zoomScale(), d, a.wheelZoomStepPct(), lo, hi))
	return true
}

// setUIScale sets 界面大小 to z and shows it in the window's corner.
func (a *app) setUIScale(z float32) {
	a.uiScale = z
	a.zoomBadgeNew = true
}

// zoomBadge is 界面大小 in percent at the window's top right, under the top
// bar, a moment after it changed: small and out of the way of what is
// under it, which the pointer still reaches.
func (a *app) zoomBadge(c *ui.Context) {
	if a.zoomBadgeNew {
		a.zoomBadgeNew, a.zoomBadgeAt = false, c.Now()
	}
	if a.zoomBadgeAt.IsZero() {
		return
	}
	left := wheelZoomBadgeTime - c.Now().Sub(a.zoomBadgeAt)
	if left <= 0 {
		a.zoomBadgeAt = time.Time{}
		return
	}
	c.After(left)
	ui.Row(c.Key("zoom-badge")).Absolute().Top(topBarHeight + 8).Right(20).Height(28).PaddingX(12).Radius(14).
		AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.62)).ZIndex(90).PassThrough().Children(func() {
		ui.Text(c, fmt.Sprintf("%d%%", int(math.Round(float64(a.zoomScale())*100)))).
			FontSize(13).FontWeight(600).TextColor(white).PassThrough()
	})
}

// wheelZoomRows are the switch and, turned on, its step and range, under
// 界面缩放 in 设置 → 外观.
func (a *app) wheelZoomRows(s *settingsUI) {
	c := s.c
	s.row("允许 Ctrl + 鼠标滚轮缩放界面", "按住 Ctrl（macOS 上 Ctrl 或 ⌘）滚动滚轮放大或缩小界面，右上角短暂显示百分比，Ctrl + 0（macOS ⌘0）恢复 100%；开启后这个组合键不再翻页、切视频、调音量或缩放视频画面", func() {
		ui.Switch(c.Key("wheelZoom"), &a.wheelZoom).Label(tl("Ctrl + 鼠标滚轮缩放界面开关"))
	})
	if !a.wheelZoom {
		return
	}
	pcts := func(vs []int) []string {
		labels := make([]string, len(vs))
		for i, v := range vs {
			labels[i] = fmt.Sprintf("%d%%", v)
		}
		return labels
	}
	pctOf := func(label string) int {
		var v int
		fmt.Sscanf(label, "%d%%", &v)
		return v
	}
	s.row("滚轮缩放步进", "滚轮每转一格放大或缩小的幅度", func() {
		s.seg("wheelZoomStep", "滚轮缩放步进选择", fmt.Sprintf("%d%%", a.wheelZoomStepPct()), pcts(wheelZoomSteps), func(v string) {
			a.wheelZoomStep = pctOf(v)
		})
	})
	s.row("滚轮缩放范围", "滚轮最多缩小和放大到的比例", func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			low, high := a.wheelZoomBounds()
			lo := fmt.Sprintf("%d%%", int(math.Round(float64(low)*100)))
			if trSelect(c.Key("wheelZoomMin"), &lo, pcts(wheelZoomMins)).Width(88).Label(tl("滚轮最小缩放")).Changed() {
				a.wheelZoomMin = pctOf(lo)
			}
			ui.Text(c, "–").FontSize(13).TextColor(pal.muted)
			hi := fmt.Sprintf("%d%%", int(math.Round(float64(high)*100)))
			if trSelect(c.Key("wheelZoomMax"), &hi, pcts(wheelZoomMaxes)).Width(88).Label(tl("滚轮最大缩放")).Changed() {
				a.wheelZoomMax = pctOf(hi)
			}
		})
	})
}
