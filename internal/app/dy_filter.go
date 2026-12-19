package app

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// How many videos in a row 推荐's filters may leave out before it stops
// fetching more on its own (#908): 连续过滤暂停上限, set within its bounds
// in 设置 (#1006).
const (
	dyDefaultSkipCap = 30
	dyMinSkipCap     = 10
	dyMaxSkipCap     = 100
)

// Why shouldFilterDouyinVideo leaves a video out.
const (
	dySkipLive     = "live"
	dySkipAd       = "ad"
	dySkipAuthor   = "author"
	dySkipKeyword  = "keyword"
	dySkipLikes    = "likes"
	dySkipDuration = "duration"
	dySkipOrient   = "orient"
	dySkipRelated  = "related" // 相关推荐's filter, on a page played from it (#1041)
)

// dyOrient is which shape of video a list leaves out (#1037): none, or
// landscape or portrait as the video's own width and height have it.
type dyOrient string

const (
	dyOrientAny         dyOrient = ""
	dyOrientNoLandscape dyOrient = "noLandscape" // 过滤横屏: W > H leaves
	dyOrientNoPortrait  dyOrient = "noPortrait"  // 过滤竖屏: H > W leaves
)

// rejects reports whether o leaves v out. A live room, a video of no known
// size and a square one are no shape to leave out.
func (o dyOrient) rejects(v dy.Video) bool {
	if v.Live != nil || v.W <= 0 || v.H <= 0 {
		return false
	}
	return o == dyOrientNoLandscape && v.W > v.H || o == dyOrientNoPortrait && v.H > v.W
}

// known is o, or dyOrientAny for a value settings.json was edited to.
func (o dyOrient) known() dyOrient {
	if o == dyOrientNoLandscape || o == dyOrientNoPortrait {
		return o
	}
	return dyOrientAny
}

var dyOrientLabels = map[dyOrient]string{
	dyOrientNoLandscape: "过滤横屏（仅看竖屏）",
	dyOrientNoPortrait:  "过滤竖屏（仅看横屏）",
}

// dyOrientSelect picks one of order for cur, dyOrientAny named anyLabel.
func dyOrientSelect(s *settingsUI, key, label, anyLabel string, order []dyOrient, cur dyOrient, set func(dyOrient)) {
	labels, at := make([]string, len(order)), ""
	for i, o := range order {
		labels[i] = cmp.Or(dyOrientLabels[o], anyLabel)
		if o == cur {
			at = labels[i]
		}
	}
	if trSelect(s.c.Key(key), &at, labels).Width(190).Label(tl(label)).Changed() {
		set(order[slices.Index(labels, at)])
	}
}

// dyFilter is how far 跳过广告带货 goes (#909) and 推荐流过滤与屏蔽's rules
// (#908), kept in settings.json as douyinFilter. The zero value filters
// nothing more than before.
type dyFilter struct {
	Commerce       bool              `json:"skipCommerce,omitempty"` // 增强过滤: also 挂车带货 and 商单, not only is_ads
	AdsInPicks     bool              `json:"adsInPicks,omitempty"`   // 跳过广告带货 in 精选 as well as 推荐
	MinLikes       int               `json:"minLikes,omitempty"`
	MinSeconds     int               `json:"minSeconds,omitempty"`
	MaxSeconds     int               `json:"maxSeconds,omitempty"`
	SkipCap        int               `json:"skipCap,omitempty"`  // 连续过滤暂停上限, 0 for dyDefaultSkipCap (#1006)
	Keywords       []string          `json:"keywords,omitempty"` // matched in the caption, its #话题 included, ignoring case
	BlockedAuthors []dyBlockedAuthor `json:"blockedAuthors,omitempty"`
	FeedOrient     dyOrient          `json:"feedOrient,omitempty"`  // 推荐, its stream and its grid (#1037)
	PicksOrient    dyOrient          `json:"picksOrient,omitempty"` // 精选 and its tabs (#1037)
	Related        dyRelatedFilter   `json:"related,omitzero"`      // 相关推荐's (#1041)
}

type dyBlockedAuthor struct {
	SecUID string `json:"secUid,omitempty"`
	UID    string `json:"uid,omitempty"`
	Name   string `json:"name,omitempty"`
}

// dyFilterState is the app's dyFilter and its settings controls. Every
// change makes new slices, so a saved copy never sees a later one.
type dyFilterState struct {
	rules dyFilter
	draft string // the keyword being written
	box   ui.Handle
	open  bool // 推荐流过滤与屏蔽 unfolded

	likes, minLen, maxLen, skipCap dyNumField // the numbers typed beside the presets (#1006)
}

func (f dyFilter) equal(o dyFilter) bool {
	return f.Commerce == o.Commerce && f.AdsInPicks == o.AdsInPicks && f.MinLikes == o.MinLikes &&
		f.MinSeconds == o.MinSeconds && f.MaxSeconds == o.MaxSeconds && f.SkipCap == o.SkipCap &&
		f.FeedOrient == o.FeedOrient && f.PicksOrient == o.PicksOrient && f.Related == o.Related &&
		slices.Equal(f.Keywords, o.Keywords) && slices.Equal(f.BlockedAuthors, o.BlockedAuthors)
}

// skipCap is 连续过滤暂停上限: how many videos in a row the rules may leave
// out of 推荐 before it stops fetching on its own.
func (f dyFilter) skipCap() int {
	if f.SkipCap == 0 {
		return dyDefaultSkipCap
	}
	return min(max(f.SkipCap, dyMinSkipCap), dyMaxSkipCap)
}

// cleared is f with 全部清空 pressed: no rule, the pause at its default,
// the ad filter as it was.
func (f dyFilter) cleared() dyFilter {
	return dyFilter{Commerce: f.Commerce, AdsInPicks: f.AdsInPicks}
}

// normalized is f as read from settings.json, edited by hand or not: no
// negative number, the pause within its bounds, and no shortest length
// past the longest, which would leave every video out and pause 推荐; the
// longest then goes.
func (f dyFilter) normalized() dyFilter {
	f.MinLikes, f.MinSeconds, f.MaxSeconds = max(f.MinLikes, 0), max(f.MinSeconds, 0), max(f.MaxSeconds, 0)
	if f.SkipCap != 0 {
		f.SkipCap = f.skipCap()
	}
	if f.MaxSeconds > 0 && f.MinSeconds > f.MaxSeconds {
		f.MaxSeconds = 0
	}
	f.FeedOrient, f.PicksOrient = f.FeedOrient.known(), f.PicksOrient.known()
	f.Related = f.Related.normalized()
	return f
}

// ruleCount is how many of 推荐流过滤与屏蔽's rules are on.
func (f dyFilter) ruleCount() int {
	n := len(f.Keywords) + len(f.BlockedAuthors) + f.Related.ruleCount()
	for _, on := range []bool{f.MinLikes > 0, f.MinSeconds > 0, f.MaxSeconds > 0, f.FeedOrient != dyOrientAny, f.PicksOrient != dyOrientAny} {
		if on {
			n++
		}
	}
	return n
}

func (b dyBlockedAuthor) matches(v dy.Video) bool {
	return b.SecUID != "" && b.SecUID == v.AuthorID || b.UID != "" && b.UID == v.AuthorUID
}

// reject is the rule v breaks, or "". A live room has no likes or length to
// judge, nor a 图文 post a length; Douyin gives 0 likes where it left the
// count out, which keeps the video.
func (f dyFilter) reject(v dy.Video) string {
	if slices.ContainsFunc(f.BlockedAuthors, func(b dyBlockedAuthor) bool { return b.matches(v) }) {
		return dySkipAuthor
	}
	desc := strings.ToLower(v.Desc)
	if slices.ContainsFunc(f.Keywords, func(k string) bool { return strings.Contains(desc, strings.ToLower(k)) }) {
		return dySkipKeyword
	}
	if v.Live != nil {
		return ""
	}
	if f.MinLikes > 0 && v.Likes > 0 && v.Likes < f.MinLikes {
		return dySkipLikes
	}
	if v.Duration > 0 && !v.IsAlbum() &&
		(f.MinSeconds > 0 && v.Duration < time.Duration(f.MinSeconds)*time.Second ||
			f.MaxSeconds > 0 && v.Duration > time.Duration(f.MaxSeconds)*time.Second) {
		return dySkipDuration
	}
	return ""
}

// inFeed reports whether p is 推荐 or plays over it.
func (a *app) inFeed(p *page) bool {
	return p != nil && a.feed != nil && (p == a.feed || p.from == a.feed)
}

// inPicks reports whether p is 精选, one of its tabs or 引力场's, or plays over one.
func (a *app) inPicks(p *page) bool {
	if p != nil && p.from != nil {
		p = p.from
	}
	return p != nil && (p == a.picks || p == a.orbitPicks || slices.Contains(slices.Collect(maps.Values(a.tabPages)), p))
}

// orientIn is the shape p's list leaves out: 推荐's or 精选's (#1037).
func (a *app) orientIn(p *page) dyOrient {
	switch {
	case a.inFeed(p):
		return a.dyf.rules.FeedOrient
	case a.inPicks(p):
		return a.dyf.rules.PicksOrient
	}
	return dyOrientAny
}

// shouldFilterDouyinVideo is the one rule of what p's list leaves out, and
// why: live rooms where 跳过直播 applies, ads where 跳过广告带货 does, the
// shape 推荐 or 精选 leaves out, and in 推荐 the rules of 推荐流过滤与屏蔽.
// A grid over 推荐 or 精选 asks the same; an author's works, a search, 喜欢,
// 收藏, history and shares keep theirs.
func (a *app) shouldFilterDouyinVideo(p *page, v dy.Video) (skip bool, reason string) {
	switch {
	case v.Live != nil && a.skipsLive(p):
		return true, dySkipLive
	case (v.Ad || v.Commerce && a.dyf.rules.Commerce) && a.skipsAds(p):
		return true, dySkipAd
	case a.orientIn(p).rejects(v):
		return true, dySkipOrient
	case p != nil && p.related != nil:
		if a.relatedRejects(*p.related, v) {
			return true, dySkipRelated
		}
		return false, ""
	case !a.inFeed(p):
		return false, ""
	}
	reason = a.dyf.rules.reject(v)
	return reason != "", reason
}

// setDyFilter takes f as the rules and drops what they now leave out of the
// lists loaded, stepping past the video playing if it is one.
func (a *app) setDyFilter(f dyFilter) {
	a.dyf.rules = f
	a.pruneSkipped()
}

// setDyLengths takes minS and maxS seconds as the shortest and longest
// lengths, 0 for no bound, unless the shortest is longer than the longest:
// no video would pass, and 推荐 would skip on to its pause. The rules then
// stay as they were and a toast says why.
func (a *app) setDyLengths(minS, maxS int) {
	if maxS > 0 && minS > maxS {
		a.toast = "最短时长不能长于最长时长"
		return
	}
	f := a.dyf.rules
	f.MinSeconds, f.MaxSeconds = minS, maxS
	a.setDyFilter(f)
}

// setDySkipCap takes n as 连续过滤暂停上限, 0 for its default; a number past
// its bounds takes the nearest one, which a toast names.
func (a *app) setDySkipCap(n int) {
	f := a.dyf.rules
	f.SkipCap = n
	if n != 0 {
		f.SkipCap = f.skipCap()
		if f.SkipCap != n {
			a.toast = fmt.Sprintf("连续过滤暂停上限为 10–100 条，已设为 %d 条", f.SkipCap)
		}
	}
	a.setDyFilter(f)
}

func (a *app) dyBlockAuthor(v dy.Video) {
	a.moreOpen = false
	if v.AuthorID == "" && v.AuthorUID == "" {
		return
	}
	f := a.dyf.rules
	b := dyBlockedAuthor{SecUID: v.AuthorID, UID: v.AuthorUID, Name: strings.TrimSpace(v.Author)}
	if !slices.ContainsFunc(f.BlockedAuthors, func(x dyBlockedAuthor) bool { return x.matches(v) }) {
		f.BlockedAuthors = append(slices.Clone(f.BlockedAuthors), b)
	}
	a.setDyFilter(f)
	a.toast = fmt.Sprintf("已屏蔽作者：%s", dyAuthorLabel(b))
}

func dyAuthorLabel(b dyBlockedAuthor) string {
	return firstNonEmptyStr(b.Name, b.UID, b.SecUID)
}

func (a *app) dyAddKeyword(k string) {
	k = strings.TrimSpace(k)
	f := a.dyf.rules
	if k == "" || slices.ContainsFunc(f.Keywords, func(o string) bool { return strings.EqualFold(o, k) }) {
		return
	}
	f.Keywords = append(slices.Clone(f.Keywords), k)
	a.setDyFilter(f)
}

// dyPreset is one choice of a segmented control over a number.
type dyPreset struct {
	label string
	n     int
}

var (
	dyLikesPresets  = []dyPreset{{"不限", 0}, {"100", 100}, {"1000", 1000}, {"1 万", 10000}, {"10 万", 100000}}
	dyMinLenPresets = []dyPreset{{"不限", 0}, {"5 秒", 5}, {"10 秒", 10}, {"30 秒", 30}}
	dyMaxLenPresets = []dyPreset{{"不限", 0}, {"1 分钟", 60}, {"3 分钟", 180}, {"10 分钟", 600}}
)

func dyPresetSeg(s *settingsUI, key, label string, presets []dyPreset, cur int, set func(int)) {
	labels, at := make([]string, len(presets)), ""
	for i, p := range presets {
		labels[i] = p.label
		if p.n == cur {
			at = p.label
		}
	}
	s.seg(key, label, at, labels, func(v string) { set(presets[slices.Index(labels, v)].n) })
}

// dyFilterSettings sits under 跳过广告带货 in 设置 → 抖音: how far it goes
// and where, then 推荐流过滤与屏蔽.
func (a *app) dyFilterSettings(s *settingsUI) {
	c, f := s.c, a.dyf.rules
	if a.skipAds {
		s.row("广告过滤强度", "仅硬广只跳过抖音标为广告的视频，增强过滤还跳过挂车带货与星图商单", func() {
			s.seg("skipAdsMode", "广告过滤强度选择", onOff(f.Commerce, "增强过滤", "仅硬广"), []string{"仅硬广", "增强过滤"}, func(v string) {
				f.Commerce = v == "增强过滤"
				a.setDyFilter(f)
			})
		})
		s.row("同时作用于精选页", "精选页也跳过广告带货", func() {
			on := f.AdsInPicks
			if ui.Switch(c.Key("skipAdsInPicks"), &on).Label(tl("广告过滤作用于精选开关")).Changed() {
				f.AdsInPicks = on
				a.setDyFilter(f)
			}
		})
	}
	pill := ""
	if n := f.ruleCount(); n > 0 {
		pill = fmt.Sprintf("已开启 %d 项", n)
	}
	s.disclosure("dyFilter", "推荐流过滤与屏蔽", "按画幅、点赞、时长、关键词与作者过滤推荐，仅保存在本机", pill, pill != "", &a.dyf.open, func() {
		likes := func(n int) { f.MinLikes = n; a.setDyFilter(f) }
		minLen := func(n int) { a.setDyLengths(n, f.MaxSeconds) }
		maxLen := func(n int) { a.setDyLengths(f.MinSeconds, n) }
		s.row("点赞数下限", "跳过点赞少于此数的视频，可直接输入任意数，0 或留空为不限", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				dyPresetSeg(s, "dyMinLikes", "点赞数下限选择", dyLikesPresets, f.MinLikes, likes)
				dyNumInput(c, "dyMinLikesN", "自定义点赞数下限", "不限", "赞", &a.dyf.likes, f.MinLikes, likes)
			})
		})
		s.row("最短时长", "跳过短于此长度的视频，图文不受影响；可直接输入秒数", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				dyPresetSeg(s, "dyMinLen", "最短时长选择", dyMinLenPresets, f.MinSeconds, minLen)
				dyNumInput(c, "dyMinLenN", "自定义最短时长（秒）", "不限", "秒", &a.dyf.minLen, f.MinSeconds, minLen)
			})
		})
		s.row("最长时长", "跳过长于此长度的视频；可直接输入秒数，不能短于最短时长", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				dyPresetSeg(s, "dyMaxLen", "最长时长选择", dyMaxLenPresets, f.MaxSeconds, maxLen)
				dyNumInput(c, "dyMaxLenN", "自定义最长时长（秒）", "不限", "秒", &a.dyf.maxLen, f.MaxSeconds, maxLen)
			})
		})
		s.row("连续过滤暂停上限", "连续过滤这么多条后暂停自动续拉，可设 10–100 条，默认 30", func() {
			dyNumInput(c, "dySkipCapN", "连续过滤暂停上限条数", "30", "条", &a.dyf.skipCap, f.skipCap(), a.setDySkipCap)
		})
		s.row("屏蔽关键词", "标题或 #话题 含这些词的视频不出现，不区分大小写", func() {
			ui.Row(c.Key("dyKeyword-wrap")).Width(210).Height(32).PaddingX(10).Radius(8).AlignItems(ui.Center).
				Background(pal.searchTint).Border(1, onOff(c.Focused(a.dyf.box), pal.focusBorder, pal.searchBorder)).Children(func() {
				in := ui.TextInputBase(c.Key("dyKeyword"), &a.dyf.draft).Bind(&a.dyf.box).Grow(1).Placeholder(tl("输入词，回车添加")).FontSize(12.5).Label(tl("添加推荐屏蔽词"))
				if in.Submitted() {
					a.dyAddKeyword(a.dyf.draft)
					a.dyf.draft = ""
				}
			})
		})
		dyChips(c, "dyKeyword", f.Keywords, func(k string) string { return k }, func(i int) {
			f.Keywords = slices.Delete(slices.Clone(f.Keywords), i, i+1)
			a.setDyFilter(f)
		})
		s.row(fmt.Sprintf("已屏蔽作者 (%d)", len(f.BlockedAuthors)), "在视频的「更多」里屏蔽作者，点名字移除", func() {
			if ui.Button(c.Key("dyClearAuthors"), tl("清空")).Disabled(len(f.BlockedAuthors) == 0).Clicked() {
				f.BlockedAuthors = nil
				a.setDyFilter(f)
			}
		})
		dyChips(c, "dyAuthor", f.BlockedAuthors, dyAuthorLabel, func(i int) {
			f.BlockedAuthors = slices.Delete(slices.Clone(f.BlockedAuthors), i, i+1)
			a.setDyFilter(f)
		})
		orients := []dyOrient{dyOrientAny, dyOrientNoLandscape, dyOrientNoPortrait}
		s.row("推荐画幅过滤", "推荐单列与多视频网格按视频实际宽高跳过横屏或竖屏，直播与尺寸未知的视频不受影响", func() {
			dyOrientSelect(s, "dyFeedOrient", "推荐画幅过滤选择", "全部（默认）", orients, f.FeedOrient, func(o dyOrient) {
				f.FeedOrient = o
				a.setDyFilter(f)
			})
		})
		s.row("精选画幅过滤", "精选及其各分类按视频实际宽高隐藏横屏或竖屏，直播与尺寸未知的视频不受影响", func() {
			dyOrientSelect(s, "dyPicksOrient", "精选画幅过滤选择", "全部（默认）", orients, f.PicksOrient, func(o dyOrient) {
				f.PicksOrient = o
				a.setDyFilter(f)
			})
		})
		a.relatedFilterSettings(s, f)
		s.row("清空推荐流过滤规则", "关闭以上全部规则并清空屏蔽词与作者", func() {
			if ui.Button(c.Key("dyClearFilter"), tl("全部清空")).Disabled(f.equal(f.cleared())).Clicked() {
				a.setDyFilter(f.cleared())
			}
		})
	})
}

// dyNumField is a number typed in 设置 beside its presets (#1006): its
// text follows the rule until something is typed, which Enter or leaving
// the field takes, so that a number half typed filters nothing.
type dyNumField struct {
	text  string
	box   ui.Handle
	typed bool
}

// dyNumInput is fld, showing cur (empty for 0, which placeholder names)
// with unit after it. A whole number typed goes to take, empty as 0; any
// other text goes back to cur.
func dyNumInput(c *ui.Context, key, label, placeholder, unit string, fld *dyNumField, cur int, take func(int)) {
	if !fld.typed {
		fld.text = ""
		if cur > 0 {
			fld.text = strconv.Itoa(cur)
		}
	}
	commit := func() {
		fld.typed = false
		text := strings.TrimSpace(fld.text)
		n, err := strconv.Atoi(cmp.Or(text, "0"))
		if err == nil && n >= 0 && n != cur {
			take(n)
		}
	}
	if fld.typed && !c.Focused(fld.box) { // left the field
		commit()
	}
	ui.Row(c.Key(key+"-wrap")).Width(96).Height(32).PaddingX(10).Gap(4).Radius(8).AlignItems(ui.Center).
		Background(pal.searchTint).Border(1, onOff(c.Focused(fld.box), pal.focusBorder, pal.searchBorder)).Children(func() {
		in := ui.TextInputBase(c.Key(key), &fld.text).Bind(&fld.box).Grow(1).MinWidth(0).Placeholder(tl(placeholder)).FontSize(12.5).Label(tl(label))
		if in.Changed() {
			fld.typed = true
		}
		if in.Submitted() {
			commit()
		}
		ui.Text(c, tl(unit)).FontSize(12).TextColor(pal.muted).SingleLine()
	})
}

// dyChips lists items as chips that remove one when clicked.
func dyChips[T any](c *ui.Context, key string, items []T, label func(T) string, remove func(int)) {
	if len(items) == 0 {
		return
	}
	ui.Row(c.Key(key+"-list")).Wrap().Gap(6).Padding(0, 16, 12, 16).Children(func() {
		for i, it := range items {
			name := label(it)
			b := ui.ButtonBase(c.Key(fmt.Sprintf("%s:%d:%s", key, i, name))).Row().Height(24).PaddingX(10).Gap(5).Radius(12).AlignItems(ui.Center).
				FocusRing(false).Label(tl("移除 "+name)).Border(1, pal.hairline)
			b.Background(onOff(b.Hovered() || b.FocusVisible(), pal.press, pal.pillBg))
			b.Children(func() {
				ui.Text(c, tl(name)).FontSize(12).TextColor(pal.text).SingleLine()
				ui.Icon(c, iconClose).Size(10, 10).TextColor(pal.muted)
			})
			if b.Clicked() {
				remove(i)
			}
		}
	})
}
