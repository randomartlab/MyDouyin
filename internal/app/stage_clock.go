package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// stageClock is 设置 → 播放与弹幕 → 画面与交互's 播放画面时间显示 (#1077):
// whether the picture shows the time of day, and when.
type stageClock string

const (
	stageClockOff    stageClock = "" // the default
	stageClockFull   stageClock = "fullScreen"
	stageClockAlways stageClock = "always"
)

// stageClocks are the choices in 设置, in their order.
var stageClocks = []struct {
	clock stageClock
	label string
}{
	{stageClockOff, "关闭"},
	{stageClockFull, "仅全屏显示"},
	{stageClockAlways, "始终显示"},
}

// parseStageClock reads a saved choice; anything else is off.
func parseStageClock(s string) stageClock {
	for _, c := range stageClocks {
		if string(c.clock) == s {
			return c.clock
		}
	}
	return stageClockOff
}

func (k stageClock) label() string {
	for _, c := range stageClocks {
		if c.clock == k {
			return c.label
		}
	}
	return stageClocks[0].label
}

// shows reports whether the clock is over a picture full is whether it
// fills the screen.
func (k stageClock) shows(full bool) bool {
	return k == stageClockAlways || k == stageClockFull && full
}

// Where the clock sits: stageClockInset from the picture's side, and
// stageClockTop down, or stageClockTopUnder while the player's controls show,
// clear of the back button and the title strip at the top.
const (
	stageClockInset    = 16
	stageClockTop      = 14
	stageClockTopUnder = 60
)

// drawStageClock puts the time over a player's stage, full telling whether
// it fills the screen and controls how far its controls show, 0 to 1. The
// pill passes every click to the picture and wakes the view once a minute.
func (a *app) drawStageClock(c *ui.Context, full bool, controls float32) {
	if !a.stageClock.shows(full) {
		return
	}
	now := c.Now().Local()
	c.After(now.Truncate(time.Minute).Add(time.Minute).Sub(now))
	pill := ui.Row(c.Key("stage-clock")).Absolute().Top(stageClockTop+(stageClockTopUnder-stageClockTop)*min(max(controls, 0), 1)).
		PaddingY(4).PaddingX(10).Radius(100).Background(ui.RGBA(0, 0, 0, 0.42)).Border(1, white.Alpha(0.12)).
		PassThrough().AccessHidden(true).ZIndex(19)
	if a.stageClockLeft {
		pill.Left(stageClockInset)
	} else {
		pill.Right(stageClockInset)
	}
	pill.Children(func() {
		ui.Text(c, tl(now.Format("15:04"))).FontSize(15).FontWeight(600).FontFeatures("tnum").TextColor(white.Alpha(0.92)).SingleLine().PassThrough()
	})
}

// stageIndicatorTop is how far down the stage the value a key set shows
// (stageIndicator), under the clock where that sits at the top left.
func (a *app) stageIndicatorTop() float32 {
	if a.stageClock != stageClockOff && a.stageClockLeft {
		return stageClockTopUnder + 40
	}
	return 56
}

// stageClockRows are 播放画面时间显示 and, while it shows, 时间显示位置.
func (a *app) stageClockRows(s *settingsUI) {
	s.row("播放画面时间显示", "在播放画面上角显示当前时间（时:分），不挡画面点击；全屏时看时间无需退出全屏", func() {
		labels := make([]string, len(stageClocks))
		for i, k := range stageClocks {
			labels[i] = k.label
		}
		s.seg("stageClock", "播放画面时间显示选择", a.stageClock.label(), labels, func(v string) {
			for _, k := range stageClocks {
				if k.label == v {
					a.stageClock = k.clock
				}
			}
		})
	})
	if a.stageClock == stageClockOff {
		return
	}
	s.row("时间显示位置", "控制栏显示时自动下移，避开返回键与窗口按钮", func() {
		s.seg("stageClockLeft", "时间显示位置选择", onOff(a.stageClockLeft, "左上角", "右上角"), []string{"右上角", "左上角"}, func(v string) {
			a.stageClockLeft = v == "左上角"
		})
	})
}
