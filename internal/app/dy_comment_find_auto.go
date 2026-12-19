package app

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// commentFindPrefs are 设置 → 抖音's for the comments' find bar (#1048),
// each zero value its default.
type commentFindPrefs struct {
	ButtonsOff  bool `json:"buttonsOff,omitempty"`  // 常驻显示评论搜索加载按钮 off: shown only past the last match
	AutoOff     bool `json:"autoOff,omitempty"`     // 启用自动加载更多评论 off
	KeepOnMatch bool `json:"keepOnMatch,omitempty"` // 找到匹配后自动暂停 off
	Interval    int  `json:"interval,omitempty"`    // seconds a run rests between pages, 1 to 10; 0 for 2
	Pages       int  `json:"pages,omitempty"`       // pages a run loads at most, 1 to 30; 0 for 5
}

var (
	commentAutoIntervals = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	commentAutoPageCaps  = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 15, 20, 25, 30}
)

func (p commentFindPrefs) interval() time.Duration {
	return time.Duration(pickPct(p.Interval, commentAutoIntervals, 2)) * time.Second
}

func (p commentFindPrefs) pages() int { return pickPct(p.Pages, commentAutoPageCaps, 5) }

// normal is p with its numbers as they act, to compare.
func (p commentFindPrefs) normal() commentFindPrefs {
	p.Interval, p.Pages = int(p.interval()/time.Second), p.pages()
	return p
}

// commentAutoLoad is a run of 自动加载更多评论: a page at a time, each
// asked for once the last came and the rest after it passed, never two
// at once, until a stop. It lives in the find bar and moves only as the bar
// is built: closing the bar, another tab or another video drops it, and
// closed comments ask for nothing; every way to show them again opens them
// without the bar.
type commentAutoLoad struct {
	pages int       // pages it asked for
	items int       // comments when it started
	from  int       // the first comment of the page it asked for
	asked bool      // a page it asked for has not come
	next  time.Time // the next page waits for it
}

// commentAutoRest is the rest after a page: the interval and a little
// more, at random, so that pages don't come like a clock's.
func commentAutoRest(interval time.Duration) time.Duration {
	return interval + rand.N(interval/5+1)
}

// findActions tells whether the find bar offers to load more, and to load
// more by itself.
func (a *app) findActions(sh *sheet, f *commentFind) (more, auto bool) {
	p := a.commentFindPrefs
	left := sh.next != nil && !sh.done
	if p.ButtonsOff {
		more = left && f.query != "" && f.current+1 >= len(f.hits) && !sh.fetching && !sh.verifying
	} else {
		more = left
	}
	return more, !p.AutoOff && (more || f.auto != nil)
}

// loadBusy tells that 加载更多评论继续查找 waits, disabled: a page loads,
// a check is asked for, or a run goes.
func loadBusy(sh *sheet, f *commentFind) bool { return sh.fetching || sh.verifying || f.auto != nil }

func (f *commentFind) stopAuto(notice string) { f.auto, f.notice = nil, notice }

// stepAutoLoad moves f's run on, after f.update: it stops it as the
// comments end, fail or ask for a check, as it found a match or loaded its
// pages, and otherwise asks for the next page once the last came and
// rested.
func (a *app) stepAutoLoad(c *ui.Context, sh *sheet, f *commentFind) {
	r := f.auto
	if r == nil {
		return
	}
	p := a.commentFindPrefs
	switch {
	case p.AutoOff:
		f.stopAuto("")
		return
	case sh.verifying:
		f.stopAuto("抖音要求验证，已停止自动加载")
		return
	case sh.fetching:
		return
	}
	if r.asked {
		r.asked = false
		r.next = c.Now().Add(commentAutoRest(p.interval()))
		if !p.KeepOnMatch && slices.ContainsFunc(f.hits, func(h findHit) bool { return sh.rows[h.row].ci >= r.from }) {
			f.stopAuto("找到匹配，已暂停自动加载")
			return
		}
	}
	switch {
	case sh.msg != "":
		f.stopAuto("加载评论出错，已停止自动加载")
		return
	case sh.next == nil || sh.done:
		f.stopAuto("评论已全部加载")
		return
	case r.pages >= p.pages():
		f.stopAuto(fmt.Sprintf("已自动加载 %d 页，已暂停", r.pages))
		return
	}
	if wait := r.next.Sub(c.Now()); wait > 0 {
		c.After(wait)
		return
	}
	r.pages++
	r.from, r.asked = len(sh.items), true
	if !p.KeepOnMatch {
		f.pageStart = len(sh.items)
	}
	a.moreComments(sh)
	c.Invalidate()
}

// findActionRow is the find bar's 加载更多评论继续查找 and 自动加载更多评论,
// Tab and Shift+Tab going from the query to them and back, and why a run
// stopped.
func (a *app) findActionRow(c *ui.Context, sh *sheet, f *commentFind) {
	showMore, showAuto := a.findActions(sh, f)
	if !showMore && !showAuto && f.notice == "" {
		return
	}
	loadMore := func() {
		f.pageStart = len(sh.items)
		a.moreComments(sh)
		f.box.Focus(c)
	}
	toggleAuto := func() {
		if f.auto != nil {
			f.stopAuto("")
		} else {
			f.auto, f.notice = &commentAutoLoad{items: len(sh.items), next: c.Now()}, ""
			c.Invalidate()
		}
	}
	// The window's Space plays and pauses over a focused button: these take
	// their own.
	ui.Row(c.Key("find-actions")).Padding(0, 8, 6, 8).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		if showMore {
			busy := loadBusy(sh, f)
			b := ui.Button(c.Key("find-more"), tl("加载更多评论继续查找")).Height(26).Bind(&f.moreBtn).Disabled(busy).
				OnShortcut(ui.Shift, ui.KeyTab, func() { f.box.Focus(c) })
			if showAuto {
				b.OnShortcut(0, ui.KeyTab, func() { f.autoBtn.Focus(c) })
			}
			if !busy {
				b.OnShortcut(0, ui.KeySpace, loadMore)
			}
			if b.Clicked() {
				loadMore()
			}
		}
		if showAuto {
			label := "自动加载更多评论"
			if r := f.auto; r != nil {
				label = fmt.Sprintf("停止自动加载（已加载 %d 页 · %d 条）", r.pages, max(0, len(sh.items)-r.items))
			}
			b := ui.Button(c.Key("find-auto"), tl(label)).Height(26).Bind(&f.autoBtn).
				OnShortcut(0, ui.KeySpace, toggleAuto).
				OnShortcut(ui.Shift, ui.KeyTab, func() {
					if showMore && !loadBusy(sh, f) {
						f.moreBtn.Focus(c)
					} else {
						f.box.Focus(c)
					}
				})
			if b.Clicked() {
				toggleAuto()
			}
		}
		if f.notice != "" {
			ui.Text(c, tl(f.notice)).FontSize(12).TextColor(pal.muted)
		}
	})
}

// findTab takes Tab in the query to the first action the bar offers.
func (a *app) findTab(c *ui.Context, sh *sheet, f *commentFind, k ui.TextKey) bool {
	if k.Key != ui.KeyTab || k.Mods != 0 {
		return false
	}
	switch more, auto := a.findActions(sh, f); {
	case more && !loadBusy(sh, f):
		f.moreBtn.Focus(c)
	case auto:
		f.autoBtn.Focus(c)
	default:
		return false
	}
	return true
}

// commentFindSettings are 设置 → 抖音's rows for the comments' find bar.
func (a *app) commentFindSettings(s *settingsUI) {
	c, p := s.c, &a.commentFindPrefs
	s.row("常驻显示评论搜索加载按钮", "评论区查找栏打开且评论未加载完时，始终显示「加载更多评论继续查找」与「自动加载更多评论」；关闭后只在查到最后一个匹配时显示", func() {
		on := !p.ButtonsOff
		if ui.Switch(c.Key("commentFindButtons"), &on).Label(tl("常驻显示评论搜索加载按钮开关")).Changed() {
			p.ButtonsOff = !on
		}
	})
	s.row("自动加载更多评论", "评论区查找栏提供「自动加载更多评论」，一页加载完并等待间隔后才加载下一页，遇到验证或出错立即停止", func() {
		on := !p.AutoOff
		if ui.Switch(c.Key("commentAutoLoad"), &on).Label(tl("自动加载更多评论开关")).Changed() {
			p.AutoOff = !on
		}
	})
	if p.AutoOff {
		return
	}
	s.row("找到匹配后自动暂停", "自动加载到含关键词的新评论时暂停，并定位到第一个新匹配", func() {
		on := !p.KeepOnMatch
		if ui.Switch(c.Key("commentAutoPause"), &on).Label(tl("找到匹配后自动暂停开关")).Changed() {
			p.KeepOnMatch = !on
		}
	})
	pick := func(key, label string, format string, cur int, choices []int, set func(int)) {
		labels := make([]string, len(choices))
		for i, v := range choices {
			labels[i] = fmt.Sprintf(format, v)
		}
		sel := fmt.Sprintf(format, cur)
		if trSelect(c.Key(key), &sel, labels).Width(110).Label(tl(label)).Changed() {
			if i := slices.Index(labels, sel); i >= 0 {
				set(choices[i])
			}
		}
	}
	s.row("自动加载间隔", "每加载完一页后至少等待的时间，另加少量随机间隔，降低触发风控的可能", func() {
		pick("commentAutoInterval", "自动加载间隔选择", "%d 秒", int(p.interval()/time.Second), commentAutoIntervals, func(v int) { p.Interval = v })
	})
	s.row("单次最多自动加载页数", "一次自动加载达到此页数后暂停，再点「自动加载更多评论」可继续", func() {
		pick("commentAutoPages", "单次最多自动加载页数选择", "%d 页", p.pages(), commentAutoPageCaps, func(v int) { p.Pages = v })
	})
}
