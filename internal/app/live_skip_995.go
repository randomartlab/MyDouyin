package app

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

// liveSkipWait is how long 连播 waits over a live room met in a short-video
// feed before going on (#995): a stream has no end to go on from. 10
// seconds leave time to decide to stay (#1020).
const liveSkipWait = 10 * time.Second

// liveSkip is 连播's wait over the live room shown, counted from the move
// that showed it. kept is the viewer taking to the room: pausing, entering
// it, writing in its chat or leaving for another page, after which it stays.
type liveSkip struct {
	slot *slot
	nav  time.Time
	due  time.Time
	kept bool
}

// tickLiveSkip counts down over s, a live room on p, and steps to the next
// item once the wait is up. It reports the time left, and false when 连播
// does not skip this room: 连播 off, set to stay on rooms (#1020), a 直播
// tab, or the viewer kept it.
func (a *app) tickLiveSkip(p *page, s *slot, now time.Time) (time.Duration, bool) {
	if !a.autoNext || a.liveStay || p.isLiveOnly() || s.v.Live == nil {
		return 0, false
	}
	ls := &a.liveSkip
	if ls.slot != s || ls.nav != a.lastNav {
		*ls = liveSkip{slot: s, nav: a.lastNav, due: now.Add(liveSkipWait)}
	}
	if a.paused {
		ls.kept = true
	}
	if ls.kept {
		return 0, false
	}
	left := ls.due.Sub(now)
	if left > 0 {
		return left, true
	}
	ls.due = now.Add(liveSkipWait) // with nothing after it yet, it waits again
	a.advanceAfterFrame(p, s)
	return 0, false
}

// liveStayLabels are 连播刷到直播间's choices, by app.liveStay.
var liveStayLabels = map[bool]string{false: "10 秒后自动跳过", true: "停在直播间不跳过"}

// keepLiveRoom stops 连播 skipping the live room counting down.
func (a *app) keepLiveRoom() {
	a.liveSkip.kept = true
}

// liveSkipHint shows the seconds left over the room, with the way to stay,
// and wakes the window for the next second.
func (a *app) liveSkipHint(c *ui.Context, left time.Duration) {
	secs := (left + time.Second - 1) / time.Second
	c.After(left - (secs-1)*time.Second)
	ui.Column(c.Key("live-skip")).Absolute().Top(56).Left(0).Right(0).AlignItems(ui.Center).PassThrough().Children(func() {
		ui.Row(c).Height(34).PaddingX(14).Gap(10).Radius(17).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.62)).Children(func() {
			ui.Text(c, tl(fmt.Sprintf("%d 秒后跳过直播间…", secs))).FontSize(13).FontWeight(600).TextColor(white)
			if chip(c.Key("live-skip-enter"), "进入直播间", false).Clicked() {
				a.keepLiveRoom()
			}
		})
	})
}
