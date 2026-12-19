package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/tvbox"
)

// MyTV keeps its existing store. Renren and plugins use one file per title
// so saving one player's rule can't overwrite another player's settings.
type dramaSkip struct {
	tvbox.SkipRule
	open         bool
	pendingIntro time.Duration
	save         func(tvbox.SkipRule) error
}

func (a *app) loadDramaSkip(source, id string) dramaSkip {
	var s dramaSkip
	if a.settingsFile == "" || id == "" {
		return s
	}
	key := sha256.Sum256([]byte(source + "\x00" + id))
	path := filepath.Join(filepath.Dir(a.settingsFile), "drama-skip", fmt.Sprintf("%x.json", key))
	if data, err := os.ReadFile(path); err == nil {
		var rule tvbox.SkipRule
		if json.Unmarshal(data, &rule) == nil {
			s.SkipRule = rule
		}
	}
	s.save = func(rule tvbox.SkipRule) error {
		if rule == (tvbox.SkipRule{}) {
			err := os.Remove(path)
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		data, err := json.Marshal(rule)
		if err != nil {
			return err
		}
		return writeFileAtomicSynced(path, data, 0o600)
	}
	return s
}

func tvSec(n int) time.Duration { return time.Duration(n) * time.Second }

func tvClock(d time.Duration) string {
	s := int(d / time.Second)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// Capture the intro only at episode open. AVPlayer may publish duration later.
func (a *app) dramaStart(s *dramaSkip, fresh bool, at, dur time.Duration) time.Duration {
	s.pendingIntro = 0
	if fresh {
		s.pendingIntro = tvSec(s.IntroSec)
	}
	return max(at, a.takeDramaIntro(s, at, dur))
}

func (a *app) takeDramaIntro(s *dramaSkip, at, dur time.Duration) time.Duration {
	if s.pendingIntro == 0 || dur <= 0 {
		return 0
	}
	intro := s.pendingIntro
	s.pendingIntro = 0
	if intro > at && dur > intro+15*time.Second {
		a.toast = "已跳过片头 " + tvClock(intro)
		return intro
	}
	return 0
}

func (s *dramaSkip) inOutro(at, dur time.Duration) bool {
	outro := tvSec(s.OutroSec)
	return outro > 0 && dur > outro+30*time.Second && at >= dur-outro
}

func (a *app) setDramaSkip(s *dramaSkip, rule tvbox.SkipRule) {
	if s.save != nil {
		if err := s.save(rule); err != nil {
			a.toast = "保存失败：" + err.Error()
			return
		}
	}
	s.SkipRule = rule
	s.pendingIntro = 0
	if rule == (tvbox.SkipRule{}) {
		a.toast = "已关闭跳过片头片尾"
		return
	}
	a.toast = tvJoin(onOff(rule.IntroSec > 0, "片头 "+tvClock(tvSec(rule.IntroSec)), ""), onOff(rule.OutroSec > 0, "片尾 "+tvClock(tvSec(rule.OutroSec)), "")) + "，整部影片生效"
}

func dramaSkipWidth() float32 { return onOff(uiEnglish.Load(), float32(108), 74) }

func (a *app) dramaSkipMenu(c *ui.Context, inline bool, key string, s *dramaSkip, at, dur, opening time.Duration, closeMenus func()) {
	btn := chip(c.Key(key), "片头片尾", s.IntroSec > 0 || s.OutroSec > 0)
	if !inline {
		btn.Absolute().Right(12).Bottom(66).Background(ui.RGBA(0, 0, 0, onOff(btn.Hovered(), float32(0.8), 0.55)))
	}
	if btn.Clicked() {
		open := !s.open
		closeMenus()
		s.open = open
	}
	panel := barMenu(c, key+"-menu", btn, &s.open, 284, func() {
		rule := s.SkipRule
		for _, row := range []struct {
			name string
			sec  *int
		}{
			{"片头", &rule.IntroSec}, {"片尾", &rule.OutroSec},
		} {
			ui.Row(c.Key(key + "-row:" + row.name)).Height(30).PaddingX(6).Gap(2).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(row.name+onOff(*row.sec > 0, " "+tvClock(tvSec(*row.sec)), ""))).FontSize(12.5).FontWeight(600).TextColor(vid.text).Width(80).SingleLine()
				for _, sec := range []int{0, 30, 60, 90, 120} {
					label := onOff(sec == 0, "关", strconv.Itoa(sec)+"s")
					b := ui.ButtonBase(c.Key(key + ":" + row.name + ":" + label)).Height(24).PaddingX(6).Radius(6).Center().
						FocusRing(false).Label(tl(row.name + " " + label))
					if b.Hovered() {
						b.Background(vid.press)
					}
					b.Children(func() {
						ui.Text(c, tl(label)).FontSize(12).FontWeight(onOff(sec == *row.sec, 700, 500)).TextColor(onOff(sec == *row.sec, vid.accent, vid.text)).SingleLine()
					})
					if b.Clicked() {
						*row.sec = sec
						a.setDramaSkip(s, rule)
					}
				}
			})
		}
		setAt := func(label string, d time.Duration, dst *int, enabled bool) {
			item := choice(c, label+onOff(enabled, "（"+tvClock(d)+"）", ""), false)
			if !enabled {
				item.Disabled(true)
			} else if item.Clicked() {
				*dst = int(d / time.Second)
				s.open = false
				a.setDramaSkip(s, rule)
			}
		}
		if opening >= time.Second {
			setAt("使用平台片头时长", opening, &rule.IntroSec, true)
		}
		known := dur > 0 && at >= 0 && at <= dur
		setAt("以当前进度设为片头", at, &rule.IntroSec, known)
		setAt("以剩余时间设为片尾", dur-at, &rule.OutroSec, known)
		if choice(c, "清除片头片尾设置", false).Clicked() {
			s.open = false
			a.setDramaSkip(s, tvbox.SkipRule{})
		}
	})
	if !inline && s.open {
		panel.AttachTo(btn, ui.AnchorTopRight, ui.AnchorBottomRight)
	}
}
