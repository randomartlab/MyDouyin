package app

import (
	"fmt"
	"time"
)

// 影视剧集自动换线路 (#1064): in the 影视 players (plugins such as 动片, 人人视频
// and MyTV's 点播), a line that fails to resolve, fails to play, or plays
// dramaLineWait with no picture gives way to the next line not tried since
// the user last picked a line or an episode, in the lines' order after it,
// until one plays or each was tried once. Settings turns it off.

// dramaLineWait is how long a line may play with no picture.
const dramaLineWait = 5 * time.Second

// dramaAutoLine reports whether 影视剧集自动换线路 is on.
func (a *app) dramaAutoLine() bool { return !a.dramaAutoLineOff }

// pictureWatch times the wait of the line playing for its first picture,
// only while it plays: a pause stops the wait, and playing again starts it
// over. The zero value waits for a stream just opened.
type pictureWatch struct {
	since time.Time
	done  bool // the picture came, or the wait ran out once
}

// stalled reports, once, that vp has played dramaLineWait by now without
// its first picture.
func (w *pictureWatch) stalled(now time.Time, vp videoPlayer, paused bool) bool {
	switch {
	case w.done || vp == nil:
		return false
	case videoPictureReady(vp):
		w.done = true
		return false
	case paused:
		w.since = time.Time{}
		return false
	case w.since.IsZero():
		w.since = now
		return false
	case now.Sub(w.since) < dramaLineWait:
		return false
	}
	w.done = true
	return true
}

// nextLine is the first of n lines after cur, going round, that skip does
// not hold: -1 when there is none. A cur of -1 starts from the first.
func nextLine(n, cur int, skip func(int) bool) int {
	for off := 1; off <= n; off++ {
		if i := (cur + off) % n; i != cur && !skip(i) {
			return i
		}
	}
	return -1
}

// autoLineStatus is what a player says while it moves on to the line label.
func autoLineStatus(label string) string {
	return fmt.Sprintf("当前线路不可用，正在自动切换至「%s」…", label)
}

// allLinesTried is what a player says when each of its n lines failed.
func allLinesTried(n int, cause string) string {
	msg := fmt.Sprintf("%d 条线路都试过了，暂时都无法播放，请稍后重试或手动选择线路", n)
	if cause != "" {
		msg += "（" + cause + "）"
	}
	return msg
}
