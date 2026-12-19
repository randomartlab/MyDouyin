package app

import (
	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// dyRelatedFilter is how 相关推荐 is filtered (#1041), in 三栏's left
// column and in the panel beside the player each on its own: whether 推荐's
// rules apply there, and which shape it leaves out. The panel's shape
// follows the video playing: one choice while a landscape video plays,
// another while a portrait one does. The zero value filters nothing.
type dyRelatedFilter struct {
	ThreeColRules    bool     `json:"threeColRules,omitempty"`
	ThreeColOrient   dyOrient `json:"threeColOrient,omitempty"`
	SheetRules       bool     `json:"sheetRules,omitempty"`
	SheetOnLandscape dyOrient `json:"sheetOnLandscape,omitempty"`
	SheetOnPortrait  dyOrient `json:"sheetOnPortrait,omitempty"`
}

func (r dyRelatedFilter) normalized() dyRelatedFilter {
	r.ThreeColOrient, r.SheetOnLandscape, r.SheetOnPortrait = r.ThreeColOrient.known(), r.SheetOnLandscape.known(), r.SheetOnPortrait.known()
	return r
}

func (r dyRelatedFilter) ruleCount() int {
	n := 0
	for _, on := range []bool{r.ThreeColRules, r.ThreeColOrient != dyOrientAny, r.SheetRules, r.SheetOnLandscape != dyOrientAny, r.SheetOnPortrait != dyOrientAny} {
		if on {
			n++
		}
	}
	return n
}

// relatedSpot is where a 相关推荐 list shows: 三栏's left column, or the
// panel beside a video w×h, 0×0 for a live room or one of no known size.
type relatedSpot struct {
	left bool
	w, h int
}

// orient is the shape r leaves out of 相关推荐 at at.
func (r dyRelatedFilter) orient(at relatedSpot) dyOrient {
	switch {
	case at.left:
		return r.ThreeColOrient
	case at.w <= 0 || at.h <= 0:
		return dyOrientAny
	case at.w > at.h:
		return r.SheetOnLandscape
	case at.h > at.w:
		return r.SheetOnPortrait
	}
	return dyOrientAny
}

// relatedSpotOf is where sh's 相关推荐 shows this frame: the left column
// while there are three, else the panel beside sh's video, sized as its
// player decoded it or else as Douyin gave it.
func (a *app) relatedSpotOf(sh *sheet) relatedSpot {
	if a.threeColOn {
		return relatedSpot{left: true}
	}
	if sh.v.Live != nil {
		return relatedSpot{}
	}
	if len(a.pages) > 0 {
		if p := a.cur(); p.idx >= 0 && p.idx < len(p.list) && p.list[p.idx].v.ID == sh.v.ID && p.list[p.idx].vp != nil {
			if w, h := p.list[p.idx].vp.Size(); w > 0 && h > 0 {
				return relatedSpot{w: w, h: h}
			}
		}
	}
	return relatedSpot{w: sh.v.W, h: sh.v.H}
}

// relatedRejects reports whether 相关推荐 at at leaves v out: by the shape
// it leaves out there, and where 推荐's rules apply, by ads as 跳过广告带货
// has them and by 推荐流过滤与屏蔽's rules.
func (a *app) relatedRejects(at relatedSpot, v dy.Video) bool {
	f := a.dyf.rules
	if f.Related.orient(at).rejects(v) {
		return true
	}
	if !onOff(at.left, f.Related.ThreeColRules, f.Related.SheetRules) {
		return false
	}
	return a.skipAds && (v.Ad || v.Commerce && f.Commerce) || f.reject(v) != ""
}

// relatedShown is raw, sh's 相关推荐 as loaded, less what its spot leaves
// out, and how many videos in a row at its end were left out. raw stays
// as it came, so that a filter changed shows at once and takes nothing away.
func (a *app) relatedShown(sh *sheet, raw []dy.Video) (vs []dy.Video, run int) {
	if a.dyf.rules.Related == (dyRelatedFilter{}) {
		return raw, 0
	}
	at := a.relatedSpotOf(sh)
	for _, v := range raw {
		if a.relatedRejects(at, v) {
			run++
			continue
		}
		vs = append(vs, v)
		run = 0
	}
	return vs, run
}

const relatedPaused = "连续过滤条数过多，已暂停自动加载，请检查相关推荐过滤规则"

// relatedFilterSettings are 推荐流过滤与屏蔽's rows for 相关推荐, f's.
func (a *app) relatedFilterSettings(s *settingsUI, f dyFilter) {
	set := func(r dyRelatedFilter) {
		f.Related = r
		a.setDyFilter(f)
	}
	r := f.Related
	rulesRow := func(key, title, note, label string, on bool, take func(bool)) {
		s.row(title, note, func() {
			if ui.Switch(s.c.Key(key), &on).Label(tl(label)).Changed() {
				take(on)
			}
		})
	}
	rulesRow("dyThreeColRules", "三栏左侧相关推荐沿用推荐过滤", "三栏左栏的相关推荐也跳过广告带货、低赞、时长不符、屏蔽词与屏蔽作者", "三栏左侧相关推荐沿用推荐过滤开关", r.ThreeColRules, func(on bool) {
		r.ThreeColRules = on
		set(r)
	})
	s.row("三栏左侧相关推荐画幅", "三栏左栏的相关推荐按视频实际宽高隐藏横屏或竖屏，直播与尺寸未知的视频不受影响", func() {
		dyOrientSelect(s, "dyThreeColOrient", "三栏左侧相关推荐画幅选择", "不过滤（默认）",
			[]dyOrient{dyOrientAny, dyOrientNoLandscape, dyOrientNoPortrait}, r.ThreeColOrient, func(o dyOrient) {
				r.ThreeColOrient = o
				set(r)
			})
	})
	rulesRow("dySheetRules", "播放页相关推荐沿用推荐过滤", "播放页右侧的相关推荐也跳过广告带货、低赞、时长不符、屏蔽词与屏蔽作者", "播放页相关推荐沿用推荐过滤开关", r.SheetRules, func(on bool) {
		r.SheetRules = on
		set(r)
	})
	s.row("播放横屏视频时相关推荐画幅", "播放横屏视频时，播放页相关推荐按视频实际宽高隐藏竖屏或横屏", func() {
		dyOrientSelect(s, "dySheetOnLandscape", "播放横屏视频时相关推荐画幅选择", "不过滤（默认）",
			[]dyOrient{dyOrientAny, dyOrientNoPortrait, dyOrientNoLandscape}, r.SheetOnLandscape, func(o dyOrient) {
				r.SheetOnLandscape = o
				set(r)
			})
	})
	s.row("播放竖屏视频时相关推荐画幅", "播放竖屏视频时，播放页相关推荐按视频实际宽高隐藏横屏或竖屏", func() {
		dyOrientSelect(s, "dySheetOnPortrait", "播放竖屏视频时相关推荐画幅选择", "不过滤（默认）",
			[]dyOrient{dyOrientAny, dyOrientNoLandscape, dyOrientNoPortrait}, r.SheetOnPortrait, func(o dyOrient) {
				r.SheetOnPortrait = o
				set(r)
			})
	})
}
