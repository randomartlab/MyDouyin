package app

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// The players' keys are Douyin's web player's, as its list under ? has them
// (2026-11). Each can be bound to other keys in 设置 → 快捷键: keyActions is
// both what the players register and what 快捷键 lists.

// keyCombo is a key with the modifiers held with it.
type keyCombo struct {
	mods ui.Modifiers
	key  ui.Key
}

// keyScope is where an action's keys work. Two actions can share a key only
// where their scopes do not overlap, as 抖音's X and 红果's.
type keyScope uint8

const (
	scopePlayer     keyScope = iota // every player
	scopeDouyin                     // 抖音 and TikTok's short videos
	scopeDouyinOnly                 // 抖音 only
	scopeHG                         // 红果短剧's episodes
	scopeBili                       // MyBili's videos and live rooms
	scopeFanqie                     // 番茄小说阅读
	scopeWindow                     // the window, whatever it shows: 循环切换模式
	scopeGlobal                     // system wide, the app focused or not: 老板键
)

func (s keyScope) overlaps(o keyScope) bool {
	if s == o || s == scopeGlobal || o == scopeGlobal || s == scopeWindow || o == scopeWindow {
		return true
	}
	if s == scopeFanqie || o == scopeFanqie {
		return false
	}
	return s == scopePlayer || o == scopePlayer ||
		s == scopeDouyin && o == scopeDouyinOnly || s == scopeDouyinOnly && o == scopeDouyin
}

type keyActionID int

const (
	actPlayPause keyActionID = iota
	actSeekBack
	actSeekForward
	actClear
	actFullscreen
	actTheater
	actVolumeUp
	actVolumeDown
	actSpeedUp
	actSpeedDown
	actSpeedReset
	actLike
	actComments
	actCollect
	actAuthor
	actFollow
	actLater
	actAutoNext
	actDanmaku
	actHGComments
	actBoss
	actNotInterested
	actRecommend
	actRotateVideo
	actResetRotation
	actHGNextDrama
	actHGFavorite
	actHGEpisodes
	actHGSeason
	actCycleMode
	actDownload
	actLocalCategory
	actLocalTrash
	actSplit
	actHGDownload
	actBiliDrawer
	actBiliFullscreen
	actBiliTheater
	actBiliLike
	actBiliTriple
	actBiliCoin
	actBiliFav
	actBiliDanmaku
	actBiliMute
	actBiliLater
	actBiliFollow
	actBiliPrev
	actBiliNext
	actBiliBack
	actFQPrevChapter
	actFQNextChapter
	actFQPrevPage
	actFQNextPage
	actFQTOC
	actFQBookmark
	actFQTTSToggle
	actFQFind
	actFQComments
	actFQParaBubbles
	actStealth
	actGlobalPlay
	actCount
	actNone keyActionID = -1
)

// keyAction is what a key does, and the keys that do it by default. run is
// nil for the keys playerKeys and view handle themselves: play/pause, the
// seeks and 循环切换模式; and for 老板键, which the system takes (applyBossKey).
type keyAction struct {
	id    string // as settings.KeyBindings saves it
	scope keyScope
	what  string
	keys  []keyCombo
	run   func(a *app, s *slot) // s is the short video showing, nil elsewhere
}

func key1(k ui.Key) []keyCombo { return []keyCombo{{0, k}} }

func biliDefaultBackKeys() []keyCombo {
	if runtime.GOOS == "darwin" {
		return []keyCombo{{ui.Cmd, ui.KeyBracketLeft}, {ui.Alt, ui.KeyLeft}, {0, ui.KeyBackspace}}
	}
	return []keyCombo{{ui.Alt, ui.KeyLeft}, {0, ui.KeyBackspace}}
}

var keyActions = [actCount]keyAction{
	actPlayPause:   {"playPause", scopePlayer, "播放/暂停", key1(ui.KeySpace), nil},
	actSeekBack:    {"seekBack", scopePlayer, "后退 5 秒，按住连续后退", []keyCombo{{0, ui.KeyLeft}, {0, ui.KeyA}}, nil},
	actSeekForward: {"seekForward", scopePlayer, "前进 5 秒，按住 2 倍速播放", []keyCombo{{0, ui.KeyRight}, {0, ui.KeyD}}, nil},
	actClear: {"clear", scopePlayer, "清屏", key1(ui.KeyJ), func(a *app, _ *slot) {
		a.setClear(!a.clear)
		if a.clear {
			a.biliCloseChapters()
		}
	}},
	actFullscreen: {"fullscreen", scopePlayer, "全屏", key1(ui.KeyH), func(a *app, _ *slot) { a.toggleFullScreen() }},
	actTheater:    {"theater", scopePlayer, "网页全屏", key1(ui.KeyY), func(a *app, _ *slot) { a.toggleTheater() }},
	actVolumeUp:   {"volumeUp", scopePlayer, "增大音量", []keyCombo{{ui.Shift, ui.KeyEqual}}, func(a *app, _ *slot) { a.nudgeVolume(0.1) }},
	actVolumeDown: {"volumeDown", scopePlayer, "减小音量", []keyCombo{{ui.Shift, ui.KeyMinus}}, func(a *app, _ *slot) { a.nudgeVolume(-0.1) }},
	actSpeedUp:    {"speedUp", scopePlayer, "加速", key1(ui.KeyBracketRight), nil},
	actSpeedDown:  {"speedDown", scopePlayer, "减速", key1(ui.KeyBracketLeft), nil},
	actSpeedReset: {"speedReset", scopePlayer, "恢复 1 倍速", key1(ui.KeyBackslash), nil},

	actLike: {"like", scopeDouyin, "点赞", key1(ui.KeyZ), func(a *app, s *slot) {
		if s.v.Live == nil {
			a.like(s)
		}
	}},
	actNotInterested: {"notInterested", scopeDouyinOnly, "不感兴趣（抖音推荐）", []keyCombo{{ui.Alt, ui.KeyR}}, func(a *app, s *slot) {
		a.sendVideoFeedback(s, feedbackNotInterested)
	}},
	actRecommend: {"recommend", scopeDouyinOnly, "推荐给朋友 / 取消推荐（抖音）", key1(ui.KeyP), func(a *app, s *slot) {
		a.sendVideoFeedback(s, feedbackRecommend)
	}},
	actComments: {"comments", scopeDouyin, "打开/关闭评论", key1(ui.KeyX), func(a *app, s *slot) {
		if a.isTikTok() && s.v.Live == nil && a.sheet != nil {
			a.sheet = nil
			return
		}
		a.toggleVideoSheet(s, sheetTabComments)
	}},
	actCollect: {"collect", scopeDouyin, "收藏", key1(ui.KeyC), func(a *app, s *slot) {
		if s.v.Live == nil && !s.saving {
			a.collect(s)
		}
	}},
	actAuthor: {"author", scopeDouyin, "打开/关闭 TA的作品（TikTok：进入作者主页）", key1(ui.KeyF), func(a *app, s *slot) {
		if a.isTikTok() || s.v.Live != nil {
			a.openAuthorHandle(a.cur(), s.v.Author, s.v.AuthorID, s.v.AuthorHandle)
			return
		}
		a.toggleVideoSheet(s, sheetTabAuthor)
	}},
	actFollow: {"follow", scopeDouyin, "关注/取消关注", key1(ui.KeyG), func(a *app, s *slot) {
		a.toggleFollow(s.v.AuthorID, s.v.AuthorUID, s.v.Author, s.v.AuthorFollow)
	}},
	actLater:    {"later", scopeDouyin, "稍后再看", key1(ui.KeyL), func(a *app, s *slot) { a.toggleLater(s.v) }},
	actDownload: {"download", scopeDouyin, "下载当前视频/图文到「下载」", key1(ui.KeyV), func(a *app, s *slot) { a.downloadKey(s) }},
	actLocalCategory: {"localCategory", scopeDouyin, "本地视频：打开/关闭分类菜单，打开时按 1～9 勾选分类", key1(ui.KeyE), func(a *app, _ *slot) {
		if a.clear { // the menu is beside the rail
			a.setClear(false)
		}
		a.lv.catOpen = !a.lv.catOpen
	}},
	actLocalTrash: {"localTrash", scopeDouyin, "本地视频：移入废纸篓/回收站（再按一次确认）", []keyCombo{{0, ui.KeyDelete}, {ui.Cmd, ui.KeyBackspace}}, func(a *app, s *slot) { a.askTrashLocal(s) }},
	actAutoNext: {"autoNext", scopeDouyin, "自动连播", key1(ui.KeyK), func(a *app, _ *slot) {
		a.autoNext = !a.autoNext
		a.toast = onOff(a.autoNext, "已开启连播", "已关闭连播")
	}},
	actDanmaku: {"danmaku", scopeDouyin, "开启/关闭弹幕", key1(ui.KeyB), func(a *app, s *slot) {
		if s.v.IsAlbum() {
			a.indicate("图文不支持弹幕", "")
			return
		}
		a.dmOff = !a.dmOff
		if s.v.Live != nil {
			s.clearDanmaku()
		}
		a.toast = onOff(a.dmOff, "已关闭弹幕", "已开启弹幕")
	}},

	actRotateVideo:   {"rotateVideo", scopePlayer, "顺时针旋转画面 90°", key1(ui.KeyR), func(a *app, _ *slot) { a.videoRotation.rotate(false) }},
	actResetRotation: {"resetRotation", scopePlayer, "画面回正", []keyCombo{{ui.Shift, ui.KeyR}}, func(a *app, _ *slot) { a.videoRotation.rotate(true) }},

	actHGComments:  {"hgComments", scopeHG, "打开/关闭评论", key1(ui.KeyX), func(a *app, _ *slot) { a.hgToggleComments(a.hg.player) }},
	actHGNextDrama: {"hgNextDrama", scopeHG, "换一部（刷剧里的下一部，别处进入刷剧）", key1(ui.KeyN), func(a *app, _ *slot) { a.hgNextDrama() }},
	actHGFavorite: {"hgFavorite", scopeHG, "追剧/取消追剧", key1(ui.KeyC), func(a *app, _ *slot) {
		if s := a.hg.player.series; s.ID != "" {
			a.hgToggleFavorite(s)
		}
	}},
	actHGEpisodes: {"hgEpisodes", scopeHG, "选集：方向键挑、回车播放、Esc 关闭", key1(ui.KeyE), func(a *app, _ *slot) { a.hg.player.togglePicker() }},
	actHGSeason:   {"hgSeason", scopeHG, "选季：换到下一季", []keyCombo{{ui.Shift, ui.KeyE}}, func(a *app, _ *slot) { a.hgNextSeason(a.hg.player) }},
	actHGDownload: {"hgDownload", scopeHG, "下载这一集到「下载」", key1(ui.KeyV), func(a *app, _ *slot) { a.hgDownload(a.hg.player, a.hg.player.epIdx) }},

	actBiliDrawer:     {"biliDrawer", scopeBili, "打开/收起侧栏（评论、选集等）", key1(ui.KeyX), func(a *app, _ *slot) { a.biliToggleDrawer() }},
	actBiliFullscreen: {"biliFullscreen", scopeBili, "全屏（B 站）", key1(ui.KeyF), func(a *app, _ *slot) { a.toggleFullScreen() }},
	actBiliTheater:    {"biliTheater", scopeBili, "网页全屏 / 宽屏（B 站）", []keyCombo{{ui.Shift, ui.KeyT}}, func(a *app, _ *slot) { a.toggleTheater() }},
	actBiliLike:       {"biliLike", scopeBili, "点赞 / 取消点赞", key1(ui.KeyQ), func(a *app, _ *slot) { a.biliShortcutLike() }},
	actBiliTriple:     {"biliTriple", scopeBili, "一键三连", []keyCombo{{ui.Shift, ui.KeyQ}}, func(a *app, _ *slot) { a.biliShortcutTriple() }},
	actBiliCoin:       {"biliCoin", scopeBili, "投币", key1(ui.KeyC), func(a *app, _ *slot) { a.biliShortcutCoin() }},
	actBiliFav:        {"biliFav", scopeBili, "收藏", key1(ui.KeyE), func(a *app, _ *slot) { a.biliShortcutFav() }},
	actBiliDanmaku:    {"biliDanmaku", scopeBili, "开启/关闭弹幕", key1(ui.KeyB), func(a *app, _ *slot) { a.biliShortcutDanmaku() }},
	actBiliMute:       {"biliMute", scopeBili, "静音 / 取消静音（B 站）", []keyCombo{{ui.Shift, ui.KeyM}}, func(a *app, _ *slot) { a.biliShortcutMute() }},
	actBiliLater:      {"biliLater", scopeBili, "添加到稍后再看", key1(ui.KeyL), func(a *app, _ *slot) { a.biliShortcutLater() }},
	actBiliFollow:     {"biliFollow", scopeBili, "关注 / 取消关注 UP 主", key1(ui.KeyG), func(a *app, _ *slot) { a.biliShortcutFollow() }},
	actBiliPrev:       {"biliPrev", scopeBili, "上一集 / 播放列表上一条", []keyCombo{{0, ui.KeyP}, {0, ui.KeyPageUp}}, func(a *app, _ *slot) { a.biliStepPart(-1) }},
	actBiliNext:       {"biliNext", scopeBili, "下一集 / 播放列表下一条", []keyCombo{{0, ui.KeyN}, {0, ui.KeyPageDown}}, func(a *app, _ *slot) { a.biliStepPart(1) }},
	actBiliBack:       {"biliBack", scopeBili, "返回上一页", biliDefaultBackKeys(), nil},

	actFQPrevChapter: {"fq_prev_chapter", scopeFanqie, "上一章", key1(ui.KeyBracketLeft), nil},
	actFQNextChapter: {"fq_next_chapter", scopeFanqie, "下一章", key1(ui.KeyBracketRight), nil},
	actFQPrevPage:    {"fq_prev_page", scopeFanqie, "上一页", key1(ui.KeyPageUp), nil},
	actFQNextPage:    {"fq_next_page", scopeFanqie, "下一页", key1(ui.KeyPageDown), nil},
	actFQTOC:         {"fq_toc", scopeFanqie, "打开/收起目录", key1(ui.KeyG), nil},
	actFQBookmark:    {"fq_bookmark", scopeFanqie, "添加/移除快速书签", key1(ui.KeyB), nil},
	actFQTTSToggle:   {"fq_tts_toggle", scopeFanqie, "听书播放/暂停", key1(ui.KeyR), nil},
	actFQFind:        {"fq_find", scopeFanqie, "书内查找", []keyCombo{{ui.Cmd, ui.KeyF}}, nil},
	actFQComments:    {"fq_comments", scopeFanqie, "打开/收起评论面板", key1(ui.KeyC), nil},
	actFQParaBubbles: {"fq_para_bubbles", scopeFanqie, "开启/关闭段评气泡", []keyCombo{{ui.Shift, ui.KeyC}}, nil},

	actCycleMode: {"cycleMode", scopeWindow, "循环切换模式", key1(ui.KeyM), nil},
	actSplit:     {"split", scopeWindow, "分屏：打开；主栏在播长视频时固定到分屏，否则退出分屏", key1(ui.KeyT), nil},

	// None by default: a key taken system wide is taken from every app.
	actBoss:       {"boss", scopeGlobal, "老板键", nil, nil},
	actStealth:    {"stealth", scopeGlobal, "隐身模式", nil, nil},         // #370
	actGlobalPlay: {"globalPlay", scopeGlobal, "全局播放 / 暂停", nil, nil}, // #531
}

// fixedKey is a key 快捷键 lists that cannot be bound elsewhere: one view
// takes itself, or the window's.
type fixedKey struct{ name, what string }

// windowKeys are the keys view registers on the window, with ⌘ (Ctrl off
// macOS): 切换模式, 置顶, 透明度 and 缩放.
var windowKeys = []keyCombo{
	{ui.Cmd, ui.Key1}, {ui.Cmd, ui.Key2}, {ui.Cmd, ui.Key3}, {ui.Cmd, ui.Key4}, {ui.Cmd, ui.Key5}, {ui.Cmd, ui.Key6}, {ui.Cmd, ui.Key7}, {ui.Cmd, ui.Key8}, {ui.Cmd, ui.Key9},
	{ui.Cmd | ui.Shift, ui.KeyT}, {ui.Cmd | ui.Shift, ui.KeyBracketLeft}, {ui.Cmd | ui.Shift, ui.KeyBracketRight},
	{ui.Cmd, ui.KeyEqual}, {ui.Cmd | ui.Shift, ui.KeyEqual}, {ui.Cmd, ui.KeyMinus}, {ui.Cmd, ui.Key0},
}

// systemKeys are the keys the system and text editing keep: quit, close,
// hide and minimize the window; select all, copy, cut, paste and undo.
var systemKeys = []keyCombo{
	{ui.Cmd, ui.KeyQ}, {ui.Cmd, ui.KeyW}, {ui.Cmd, ui.KeyH}, {ui.Cmd, ui.KeyM},
	{ui.Cmd, ui.KeyA}, {ui.Cmd, ui.KeyC}, {ui.Cmd, ui.KeyX}, {ui.Cmd, ui.KeyV}, {ui.Cmd, ui.KeyZ}, {ui.Cmd | ui.Shift, ui.KeyZ},
	{ui.Alt, ui.KeyF4},
}

// reservedKey names what keeps k, which no action can be bound to. Other
// keys with ⌘ or Ctrl can be bound (#48).
func reservedKey(k keyCombo) (string, bool) {
	switch {
	case slices.Contains(windowKeys, k):
		return "窗口快捷键", true
	case slices.Contains(systemKeys, k):
		return "系统快捷键", true
	case k.mods == 0 && (k.key == ui.KeyUp || k.key == ui.KeyDown || k.key == ui.KeyW || k.key == ui.KeyS):
		return "上一个/下一个", true
	case k.mods == ui.Shift && k.key == ui.KeySlash:
		return "快捷键列表", true
	}
	return "", false
}

// The window's own keys, which view registers, named as this OS has them.
var (
	pinKeyName        = onOff(runtime.GOOS == "darwin", "⌘⇧T", "Ctrl + Shift + T")
	seeThroughKeyName = onOff(runtime.GOOS == "darwin", "⌘⇧[ / ⌘⇧]", "Ctrl + Shift + [ / ]")
	zoomKeyName       = onOff(runtime.GOOS == "darwin", "⌘= / ⌘- / ⌘0", "Ctrl + = / - / 0")
)

// keyGroups are 快捷键's lists: the keys that cannot be bound, then the
// actions whose keys can.
var keyGroups = []struct {
	title string
	fixed []fixedKey
	acts  []keyActionID
}{
	{"播放", []fixedKey{
		{"↑ / ↓  或  W / S", "上一个/下一个（红果：上一集/下一集，刷剧里换一部或换一集）"},
		{"?", "快捷键列表"},
	}, []keyActionID{actPlayPause, actSeekBack, actSeekForward, actClear, actFullscreen, actTheater, actVolumeUp, actVolumeDown, actSpeedUp, actSpeedDown, actSpeedReset, actRotateVideo, actResetRotation}},
	{"窗口", []fixedKey{
		{onOff(runtime.GOOS == "darwin", "⌘1 / ⌘2 / ⌘3 / ⌘4 / ⌘5 / ⌘6", "Ctrl + 1 / 2 / 3 / 4 / 5 / 6"), "切换短视频 / 红果短剧 / 视频社区 / 影视剧集 / 聚合直播 / 阅读听书（同组再按切换子频道）"},
		{pinKeyName, "窗口置顶"},
		{seeThroughKeyName, "置顶窗口和小窗更不透明 / 更透明（会先置顶）"},
		{zoomKeyName, "放大 / 缩小 / 还原界面"},
	}, []keyActionID{actCycleMode, actSplit, actBoss, actStealth, actGlobalPlay}},
	{"抖音 / TikTok", nil, []keyActionID{actLike, actComments, actCollect, actAuthor, actFollow, actLater, actDownload, actAutoNext, actDanmaku, actNotInterested, actRecommend}},
	{"本地视频", nil, []keyActionID{actLocalCategory, actLocalTrash}},
	{"红果短剧", nil, []keyActionID{actHGComments, actHGNextDrama, actHGFavorite, actHGEpisodes, actHGSeason, actHGDownload}},
	{"哔哩哔哩", []fixedKey{{"F5", "刷新首页、动态等当前列表或搜索结果"}}, []keyActionID{
		actBiliDrawer, actBiliFullscreen, actBiliTheater,
		actBiliLike, actBiliTriple, actBiliCoin, actBiliFav,
		actBiliDanmaku, actBiliMute, actBiliLater, actBiliFollow,
		actBiliPrev, actBiliNext, actBiliBack,
	}},
	{"番茄小说阅读", nil, []keyActionID{actFQPrevChapter, actFQNextChapter, actFQPrevPage, actFQNextPage, actFQTOC, actFQBookmark, actFQTTSToggle, actFQFind, actFQComments, actFQParaBubbles}},
	{"聚合直播", []fixedKey{
		{"1 / 2 / 3 / 4", "独听对应画面（其他画面静音，再按恢复）"},
		{"M", "当前选中画面静音 / 恢复声音"},
		{"R", "重新连接当前选中画面直播流"},
		{"Tab", "依次切换当前选中的多屏画面"},
		{"F5", "立即刷新全部关注主播开播状态"},
	}, nil},
}

// globalKeyOK reports whether k can be taken system wide: with Ctrl, Alt
// (Option) or ⌘ (Win) held, or an F key, so that typing in other apps keeps
// its letters.
func globalKeyOK(k keyCombo) bool {
	return k.mods&(ui.Ctrl|ui.Alt|ui.Super) != 0 || k.key >= ui.KeyF1 && k.key <= ui.KeyF12
}

// accelerator is k as mygo.GlobalShortcut takes it, as "Ctrl+Alt+B".
func (k keyCombo) accelerator() string {
	var b strings.Builder
	for _, m := range modNames {
		if k.mods&m.mod != 0 {
			b.WriteString(m.id + "+")
		}
	}
	n, _ := lookupKey(k.key)
	if len(n.label) == 1 { // a letter, a digit or a sign, as "="
		return b.String() + n.label
	}
	return b.String() + n.id // a named key, as "Space" or "F2"
}

// keyName is a key a shortcut can be bound to: id as settings save it,
// label as 快捷键 shows it.
type keyName struct {
	key       ui.Key
	id, label string
}

var keyNames = func() []keyName {
	ns := []keyName{
		{ui.KeySpace, "Space", "空格"}, {ui.KeyEnter, "Enter", "回车"},
		{ui.KeyLeft, "Left", "←"}, {ui.KeyRight, "Right", "→"}, {ui.KeyUp, "Up", "↑"}, {ui.KeyDown, "Down", "↓"},
		{ui.KeyHome, "Home", "Home"}, {ui.KeyEnd, "End", "End"}, {ui.KeyPageUp, "PageUp", "PageUp"}, {ui.KeyPageDown, "PageDown", "PageDown"},
		{ui.KeyDelete, "Delete", "Delete"}, {ui.KeyInsert, "Insert", "Insert"}, {ui.KeyBackspace, "Backspace", onOff(runtime.GOOS == "darwin", "⌫", "Backspace")},
		{ui.KeyMinus, "Minus", "-"}, {ui.KeyEqual, "Equal", "="}, {ui.KeyComma, "Comma", ","}, {ui.KeyPeriod, "Period", "."},
		{ui.KeySlash, "Slash", "/"}, {ui.KeySemicolon, "Semicolon", ";"}, {ui.KeyQuote, "Quote", "'"},
		{ui.KeyBracketLeft, "BracketLeft", "["}, {ui.KeyBracketRight, "BracketRight", "]"},
		{ui.KeyBackslash, "Backslash", "\\"}, {ui.KeyBackquote, "Backquote", "`"},
		// A mouse's side buttons, which mygo sends as Back and Forward (#331).
		{ui.KeyBack, "MouseBack", "鼠标侧键（后退）"}, {ui.KeyForward, "MouseForward", "鼠标侧键（前进）"},
	}
	for k := ui.KeyA; k <= ui.KeyZ; k++ {
		s := string(rune('A' + k - ui.KeyA))
		ns = append(ns, keyName{k, s, s})
	}
	for k := ui.Key0; k <= ui.Key9; k++ {
		s := string(rune('0' + k - ui.Key0))
		ns = append(ns, keyName{k, s, s})
	}
	for k := ui.KeyF1; k <= ui.KeyF12; k++ {
		s := fmt.Sprintf("F%d", k-ui.KeyF1+1)
		ns = append(ns, keyName{k, s, s})
	}
	return ns
}()

type modName struct {
	mod       ui.Modifiers
	id, label string
}

// modNames are the modifiers in the order a combo names them.
var modNames = []modName{
	{ui.Ctrl, "Ctrl", "Ctrl"},
	{ui.Alt, "Alt", onOff(runtime.GOOS == "darwin", "Option", "Alt")},
	{ui.Shift, "Shift", "Shift"},
	{ui.Super, "Super", onOff(runtime.GOOS == "darwin", "⌘", "Win")},
}

func lookupKey(k ui.Key) (keyName, bool) {
	i := slices.IndexFunc(keyNames, func(n keyName) bool { return n.key == k })
	if i < 0 {
		return keyName{}, false
	}
	return keyNames[i], true
}

// String is k as settings save it, as "Shift+Equal".
func (k keyCombo) String() string {
	var b strings.Builder
	for _, m := range modNames {
		if k.mods&m.mod != 0 {
			b.WriteString(m.id + "+")
		}
	}
	n, _ := lookupKey(k.key)
	return b.String() + n.id
}

// label is k as 快捷键 shows it, as "Shift + =".
func (k keyCombo) label() string {
	var parts []string
	for _, m := range modNames {
		if k.mods&m.mod != 0 {
			parts = append(parts, m.label)
		}
	}
	n, _ := lookupKey(k.key)
	return strings.Join(append(parts, n.label), " + ")
}

// parseCombos reads keys as formatCombos writes them; "" is no key.
func parseCombos(s string) ([]keyCombo, bool) {
	combos := []keyCombo{}
	if s == "" {
		return combos, true
	}
	for one := range strings.SplitSeq(s, ",") {
		var k keyCombo
		parts := strings.Split(one, "+")
		for _, p := range parts[:len(parts)-1] {
			i := slices.IndexFunc(modNames, func(m modName) bool { return m.id == p })
			if i < 0 {
				return nil, false
			}
			k.mods |= modNames[i].mod
		}
		i := slices.IndexFunc(keyNames, func(n keyName) bool { return n.id == parts[len(parts)-1] })
		if i < 0 {
			return nil, false
		}
		k.key = keyNames[i].key
		combos = append(combos, k)
	}
	return combos, true
}

func formatCombos(combos []keyCombo) string {
	ids := make([]string, len(combos))
	for i, k := range combos {
		ids[i] = k.String()
	}
	return strings.Join(ids, ",")
}

// boundKeys are an action's keys as bound, and their name as 快捷键 shows it.
type boundKeys struct {
	combos []keyCombo // nil until resolved
	name   string
}

// keyBindings are every action's keys, resolved as the settings load and
// as a key is bound, so that frames only read them.
type keyBindings [actCount]boundKeys

func bind(combos []keyCombo) boundKeys {
	names := make([]string, len(combos))
	for i, k := range combos {
		names[i] = k.label()
	}
	return boundKeys{combos: combos, name: onOff(len(combos) == 0, "未设置", strings.Join(names, "  或  "))}
}

// resolveKeys binds each action to its keys in overrides, or to its default
// ones where overrides has none or none that parse.
func resolveKeys(overrides map[string]string) (b keyBindings) {
	for id, act := range keyActions {
		combos := act.keys
		if s, ok := overrides[act.id]; ok {
			if cs, ok := parseCombos(s); ok {
				combos = cs
			}
		}
		b[id] = bind(combos)
	}
	// Existing custom bindings take precedence over defaults added later.
	for _, id := range []keyActionID{
		actNotInterested, actRecommend, actRotateVideo, actResetRotation,
		actHGNextDrama, actHGFavorite, actHGEpisodes, actHGSeason,
		actCycleMode, actDownload, actLocalCategory, actLocalTrash, actSplit, actHGDownload,
		actBiliFullscreen, actBiliTheater, actBiliLike, actBiliTriple,
		actBiliCoin, actBiliFav, actBiliDanmaku, actBiliMute,
		actBiliLater, actBiliFollow, actBiliPrev, actBiliNext, actBiliBack,
		actFQPrevChapter, actFQNextChapter, actFQPrevPage, actFQNextPage,
		actFQTOC, actFQBookmark, actFQTTSToggle, actFQFind, actFQComments, actFQParaBubbles,
	} {
		act := keyActions[id]
		if _, configured := overrides[act.id]; !configured {
			for _, k := range act.keys {
				if len(keyOwners(&b, id, actNone, k)) > 0 {
					b[id] = bind([]keyCombo{})
					break
				}
			}
		}
	}
	return b
}

var defaultBindings = resolveKeys(nil)

// bound is the keys of action id, the defaults before any settings load.
func (a *app) bound(id keyActionID) *boundKeys {
	if a.keys[id].combos == nil {
		return &defaultBindings[id]
	}
	return &a.keys[id]
}

var fqKeyActionIDs = []keyActionID{
	actFQPrevChapter, actFQNextChapter, actFQPrevPage, actFQNextPage,
	actFQTOC, actFQBookmark, actFQTTSToggle, actFQFind, actFQComments, actFQParaBubbles,
}

func (a *app) fqShortcutBound(k keyCombo) bool {
	for _, id := range fqKeyActionIDs {
		if slices.Contains(a.bound(id).combos, k) {
			return true
		}
	}
	return false
}

// setKeyBindings puts b in place, and keeps the keys that are not the
// defaults for the settings to save.
func (a *app) setKeyBindings(b keyBindings) {
	overrides := map[string]string{}
	for id, act := range keyActions {
		if !slices.Equal(b[id].combos, act.keys) {
			overrides[act.id] = formatCombos(b[id].combos)
		}
	}
	if len(overrides) == 0 {
		overrides = nil
	}
	a.keys, a.keyOverrides = b, overrides
	a.applyBossKey()
	a.applyStealthKey()
}

// keyOwners returns every action other than id (and skip) that k triggers
// where id's keys work.
func keyOwners(b *keyBindings, id, skip keyActionID, k keyCombo) []keyActionID {
	var out []keyActionID
	for other := range actCount {
		if other != id && other != skip && keyActions[other].scope.overlaps(keyActions[id].scope) && slices.Contains(b[other].combos, k) {
			out = append(out, other)
		}
	}
	return out
}

func (a *app) snapshotBindings() (b keyBindings) {
	for i := range actCount {
		b[i] = *a.bound(i)
	}
	return b
}

// bindKey binds action id to k alone. Every overlapping action k triggered
// yields k and takes id's old keys that do not clash in its scope: 交换.
func (a *app) bindKey(id keyActionID, k keyCombo) {
	b := a.snapshotBindings()
	oldKeys := b[id].combos
	b[id] = bind([]keyCombo{k})
	for _, other := range keyOwners(&b, id, actNone, k) {
		rest := slices.DeleteFunc(slices.Clone(b[other].combos), func(c keyCombo) bool { return c == k })
		for _, old := range oldKeys {
			if keyActions[other].scope == scopeGlobal && !globalKeyOK(old) {
				continue
			}
			if len(keyOwners(&b, other, id, old)) == 0 && !slices.Contains(rest, old) {
				rest = append(rest, old)
			}
		}
		b[other] = bind(rest)
	}
	a.setKeyBindings(b)
	a.toast = "「" + keyActions[id].what + "」改用 " + k.label()
}

// keyRecording is 快捷键 waiting for the key of action id, or, once a key
// another action has came, for 交换 or 取消.
type keyRecording struct {
	id    keyActionID
	focus bool // the recorder takes the keyboard focus as it shows
	combo keyCombo
	other keyActionID // first conflicting action, actNone before one came
	note  string
}

// recordKey takes the key pressed while 快捷键 records: a key no other action
// has binds; one another has asks to 交换; Backspace leaves the action
// without a key. A modifier alone, Escape and the keys the app keeps do not.
func (a *app) recordKey(ev ui.InputEvent) {
	r := a.keyRec
	if r == nil || ev.Kind != ui.InputKeyDown || ev.Repeat || r.other != actNone {
		return
	}
	k := keyCombo{ev.Mods, ev.Key}
	if k == (keyCombo{0, ui.KeyBackspace}) {
		b := a.snapshotBindings()
		b[r.id] = bind([]keyCombo{})
		a.setKeyBindings(b)
		a.toast = "「" + keyActions[r.id].what + "」不再有快捷键"
		a.keyRec = nil
		return
	}
	if _, ok := lookupKey(k.key); !ok {
		return
	}
	if what, ok := reservedKey(k); ok {
		r.note = k.label() + " 留给了「" + what + "」，换一个键"
		return
	}
	if keyActions[r.id].scope == scopeGlobal && !globalKeyOK(k) {
		r.note = "老板键在别的程序里也生效，要带 " + modNames[0].label + "、" + modNames[1].label + " 或 " + modNames[3].label + "，或者用 F1～F12"
		switch r.id {
		case actStealth:
			r.note = "隐身模式在别的程序里也生效，要带 " + modNames[0].label + "、" + modNames[1].label + " 或 " + modNames[3].label + "，或者用 F1～F12"
		case actGlobalPlay:
			r.note = "全局播放 / 暂停在别的程序里也生效，要带 " + modNames[0].label + "、" + modNames[1].label + " 或 " + modNames[3].label + "，或者用 F1～F12"
		}
		return
	}
	b := a.snapshotBindings()
	if owners := keyOwners(&b, r.id, actNone, k); len(owners) > 0 {
		r.combo, r.other = k, owners[0]
		if len(owners) == 1 {
			r.note = k.label() + " 已用于「" + keyActions[owners[0]].what + "」，交换后它改用 " + a.bound(r.id).name
		} else {
			r.note = fmt.Sprintf("%s 已用于「%s」等 %d 项，交换后它们改用 %s", k.label(), keyActions[owners[0]].what, len(owners), a.bound(r.id).name)
		}
		return
	}
	a.bindKey(r.id, k)
	a.keyRec = nil
}

// resetKeys binds every action to its default keys again.
func (a *app) resetKeys() {
	a.setKeyBindings(defaultBindings)
	a.keyRec = nil
	a.toast = "已恢复默认快捷键"
}

// anyKeyDown reports whether a key of combos is held.
func anyKeyDown(c *ui.Context, combos []keyCombo) bool {
	for _, k := range combos {
		if c.KeyDown(k.key) {
			return true
		}
	}
	return false
}

// wasd are the letters Douyin's web player takes as ↑ and ↓, though its list
// under ? leaves them out.
var wasd = map[ui.Key]ui.Key{ui.KeyUp: ui.KeyW, ui.KeyDown: ui.KeyS}

// onArrow runs f on arrow, and on its letter in wasd too when typing cannot
// take the letter.
func onArrow(c *ui.Context, arrow ui.Key, letters bool, f func()) {
	c.OnShortcut(0, arrow, f)
	if letters {
		c.OnShortcut(0, wasd[arrow], f)
	}
}

// defaultBoostRate is what a held → plays at when unconfigured, and boostRates
// are the selectable choices in 设置 → 播放 (#518).
const defaultBoostRate = 2

var boostRates = []float64{1.5, 2, 2.5, 3, 4}

func normalizeBoostRate(r float64) float64 {
	if slices.Contains(boostRates, r) {
		return r
	}
	return defaultBoostRate
}

// boostRateValue returns the configured hold-forward playback speed, falling
// back to defaultBoostRate when unset or outside boostRates.
func (a *app) boostRateValue() float64 {
	return normalizeBoostRate(a.settingsSave.boostRate)
}

func (a *app) setBoostRate(r float64) {
	a.settingsSave.boostRate = normalizeBoostRate(r)
	if a.fwd.boosted {
		a.applyRate()
	}
}

// boostHoldDelay is how long → must be held before entering boost playback,
// independent of the OS keyboard repeat delay (#475).
const boostHoldDelay = 300 * time.Millisecond

// forward is a key of 前进 (→ or D by default) held: let go of before
// boostHoldDelay, the video goes on 5 s; held past it, it plays at the
// configured boost rate until let go of, as Douyin's.
type forward struct {
	held, boosted bool
	downAt        time.Time
	backAt        time.Time // ← held repeats a step back at most every backEvery
}

const backEvery = 200 * time.Millisecond

// rate is what the mode showing plays at.
func (a *app) rate() float64 {
	return a.rateOf(a.mode)
}

// rateOf is what m's videos play at: its speed, or the configured boost rate
// while → is held over the mode showing, which the keys go to.
func (a *app) rateOf(m appMode) float64 {
	if a.fwd.boosted && m == a.mode {
		return a.boostRateValue()
	}
	return a.speedOf(m)
}

// shownVideo is the short video the player shows, nil over covers.
func (a *app) shownVideo() *slot {
	if a.mode != modeDouyin && a.mode != modeTikTok || len(a.pages) == 0 {
		return nil
	}
	p := a.cur()
	if !p.plays() || p.idx >= len(p.list) {
		return nil
	}
	return p.list[p.idx]
}

// seekBy moves the video showing d on; nil without one that seeks.
func (a *app) seekBy() func(d time.Duration) {
	switch a.mode {
	case modeDouyin, modeTikTok:
		if s := a.shownVideo(); s != nil && s.v.Live == nil && !s.v.IsAlbum() {
			return func(d time.Duration) { a.seek(s, s.at()+d) }
		}
	case modeHongguo:
		if a.hgPlaying() && a.hg.player != nil {
			hp := a.hg.player
			return func(d time.Duration) { a.hgSeek(hp, hp.at()+d) }
		}
	case modeBili:
		if a.biliPlaying() {
			return a.biliSeekRelative
		}
	case modeYouTube:
		if a.ytPlaying() && a.yt.player != nil {
			return func(d time.Duration) { a.ytSeekRelative(d) }
		}
	case modeRenren:
		if a.rrPlaying() && a.rr.player != nil {
			return func(d time.Duration) { a.rrSeekRelative(d) }
		}
	case modeTVBox:
		if a.tvPlaying() && a.tv.player != nil {
			return func(d time.Duration) { a.tvSeekRelative(d) }
		}
	case modeXimalaya:
		if a.xmPlaying() {
			return a.xmSeekRelative
		}
	default:
		if a.mode.isPlugin() && a.pluginPlaying() {
			if p := a.activePlugin(); p != nil && p.player != nil {
				return func(d time.Duration) { a.pluginSeekRelative(d) }
			}
		}
	}
	return nil
}

// pipActs are the player's keys 小窗 takes as well as the seek keys (#371):
// those for what it plays and shows, not those opening a panel or going
// full screen in the main window, minimized behind it.
var pipActs = map[keyActionID]bool{
	actVolumeUp: true, actVolumeDown: true, actSpeedUp: true, actSpeedDown: true, actSpeedReset: true,
	actClear: true, actDanmaku: true, actAutoNext: true, actHGNextDrama: true,
	actBiliDanmaku: true, actBiliMute: true, actBiliPrev: true, actBiliNext: true,
}

// liveOwnActs are the player keys MyLive leaves to liveKeys or has no use
// for: the sound is a cell's, R reloads a stream, a live stream has no speed.
var liveOwnActs = map[keyActionID]bool{
	actVolumeUp: true, actVolumeDown: true, actSpeedUp: true, actSpeedDown: true, actSpeedReset: true,
	actRotateVideo: true, actResetRotation: true,
}

var xmVideoOnlyActs = map[keyActionID]bool{
	actClear: true, actFullscreen: true, actTheater: true, actRotateVideo: true, actResetRotation: true,
}

// playerKeys registers the keys of the player showing unless blocked, as by
// a dialog or a text field, and ends a held → once it is let go of. In 小窗
// (pip) it registers pipActs alone.
func (a *app) playerKeys(c *ui.Context, blocked, pip bool) {
	seek := a.seekBy()
	keysBlocked := blocked || (a.fqBeside() && !a.split.detached && a.split.zoomed)
	if a.fwd.held {
		if !anyKeyDown(c, a.bound(actSeekForward).combos) {
			switch {
			case a.fwd.boosted:
				a.fwd.boosted = false
				a.applyRate()
			case seek != nil:
				seek(5 * time.Second)
				a.indicate("快进", "+5秒")
			}
			a.fwd.held = false
			a.fwd.downAt = time.Time{}
		} else if !a.fwd.boosted && !keysBlocked && seek != nil {
			if left := a.fwd.downAt.Add(boostHoldDelay).Sub(c.Now()); left <= 0 {
				a.fwd.boosted = true
				a.applyRate()
			} else {
				c.After(left)
			}
		}
	}
	if keysBlocked {
		return
	}
	if a.mode == modeBili && !pip && a.bili != nil && a.bili.top() != nil {
		for _, k := range a.bound(actBiliBack).combos {
			c.OnShortcut(k.mods, k.key, func() {
				if !c.ShortcutRepeated() {
					a.biliNavigateBack()
				}
			})
		}
	}
	scope := scopePlayer // the players without keys of their own
	s := a.shownVideo()
	live := false // MyLive: its cells' sound and R (刷新) are its own keys'
	xmAudio := false
	switch {
	case a.hgPlaying() && a.hg.player != nil:
		scope = scopeHG
	case a.ytPlaying() && a.yt.player != nil:
	case a.rrPlaying() && a.rr.player != nil:
	case (a.tvPlaying() || a.tvLivePlaying()) && a.tv.player != nil:
	case a.pluginPlaying() && a.activePlugin() != nil && a.activePlugin().player != nil:
	case a.biliPlaying() || a.biliLivePlaying():
		scope = scopeBili
	case s != nil:
		scope = scopeDouyin
	case a.mode == modeLive && a.livePlaying():
		live = true
	case a.mode == modeXimalaya && a.xmPlaying():
		xmAudio = true
	default:
		return
	}
	if !pip {
		c.OnShortcut(ui.Shift, ui.KeySlash, func() { a.openSettings(settingsKeys) })
	}
	if s != nil && len(s.photos()) > 1 { // the seek keys go through a 图文 post's pictures
		for id, d := range map[keyActionID]int{actSeekBack: -1, actSeekForward: 1} {
			for _, k := range a.bound(id).combos {
				c.OnShortcut(k.mods, k.key, func() { a.stepPhoto(s, d) })
			}
		}
	}
	for id := range actCount {
		run, in := keyActions[id].run, keyActions[id].scope
		active := in == scopePlayer || in == scope
		switch id {
		case actSpeedUp:
			run = func(a *app, _ *slot) { a.nudgeSpeed(1, c.Now()) }
		case actSpeedDown:
			run = func(a *app, _ *slot) { a.nudgeSpeed(-1, c.Now()) }
		case actSpeedReset:
			run = func(a *app, _ *slot) { a.resetSpeed(c.Now()) }
		case actNotInterested:
			active = a.canMarkNotInterested(s)
		case actRecommend:
			active = a.canRecommend(s)
		case actRotateVideo, actResetRotation:
			active = a.videoRotation.player != nil
		case actLocalCategory, actLocalTrash:
			active = false // over a local video alone, below
		}
		if s != nil && isLocalVideo(s.v) && (in == scopeDouyin || in == scopeDouyinOnly) {
			active = localKeys[id]
		}
		if run == nil || !active || pip && !pipActs[id] || live && liveOwnActs[id] || xmAudio && xmVideoOnlyActs[id] {
			continue
		}
		for _, k := range a.bound(id).combos {
			c.OnShortcut(k.mods, k.key, func() {
				if !c.ShortcutRepeated() {
					run(a, s)
				}
			})
		}
	}
	if seek == nil {
		return
	}
	back := func() {
		if now := time.Now(); !c.ShortcutRepeated() || now.Sub(a.fwd.backAt) >= backEvery {
			a.fwd.backAt = now
			seek(-5 * time.Second)
			a.indicate("快退", "-5秒")
		}
	}
	for _, k := range a.bound(actSeekBack).combos {
		c.OnShortcut(k.mods, k.key, back)
	}
	forward := func() {
		if !c.ShortcutRepeated() && !a.fwd.held {
			if a.mode == modeBili && a.bili.player != nil && a.bili.player.paused {
				seek(5 * time.Second)
				a.indicate("快进", "+5秒")
				return
			}
			a.fwd.held = true
			a.fwd.downAt = c.Now()
			c.After(boostHoldDelay)
		}
	}
	for _, k := range a.bound(actSeekForward).combos {
		c.OnShortcut(k.mods, k.key, forward)
	}
}

// playPause is what the 播放/暂停 keys do in the player showing, nil without
// one that takes them now.
func (a *app) playPause(blocked, shortVideoBlocked bool) func() {
	if a.fqBeside() && !a.split.detached && a.split.zoomed {
		return nil
	}
	switch {
	case a.isShortVideo():
		if !shortVideoBlocked {
			return a.toggle
		}
	case blocked:
	case a.hgPlaying():
		return a.hgTogglePlay
	case a.biliPlaying():
		return a.biliTogglePlay
	case a.biliLivePlaying():
		return a.biliToggleLivePlay
	case a.ytPlaying():
		return a.ytTogglePlay
	case a.rrPlaying():
		return a.rrTogglePlay
	case a.tvPlaying() || a.tvLivePlaying():
		return a.tvTogglePlay
	case a.pluginPlaying():
		return a.pluginTogglePlay
	case a.mode == modeLive && a.livePlaying():
		return a.liveToggleFocusedPlay
	case a.mode == modeXimalaya && a.xmPlaying():
		return a.xmTogglePlay
	}
	return nil
}

// boostBadge shows over the video while a held → plays it at the configured boost rate.
func (a *app) boostBadge(c *ui.Context) {
	if !a.fwd.boosted {
		return
	}
	ui.Row(c.Key("boost")).Absolute().Top(18).Left(0).Right(0).Justify(ui.Center).PassThrough().ZIndex(20).Children(func() {
		ui.Row(c).Height(30).PaddingX(14).Radius(15).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.55)).Children(func() {
			ui.Text(c, tl(fmt.Sprintf("%g 倍速播放中 ▸▸", a.boostRateValue()))).FontSize(13).FontWeight(600).TextColor(white)
		})
	})
}

// speedSteps are the choices of 调速步进; the first launch's is 0.25.
var speedSteps = []float64{0.1, 0.25, 0.5}

// playSpeedStep is how much the speed keys change the speed.
func (a *app) playSpeedStep() float64 {
	if slices.Contains(speedSteps, a.speedStep) {
		return a.speedStep
	}
	return 0.25
}

// liveShowing reports whether the player showing plays a live stream, which
// keeps to 1x whatever the speed.
func (a *app) liveShowing() bool {
	if s := a.shownVideo(); s != nil && s.v.Live != nil {
		return true
	}
	return a.biliLivePlaying() || a.tvLivePlaying() || (a.mode == modeLive && a.livePlaying())
}

// albumShowing reports whether the player showing shows a 图文 post,
// which has no speed.
func (a *app) albumShowing() bool {
	s := a.shownVideo()
	return s != nil && s.v.IsAlbum()
}

// noSpeed says why the speed keys do nothing here, if they do nothing.
func (a *app) noSpeed() bool {
	switch {
	case a.liveShowing():
		a.indicate("直播不能调倍速", "")
	case a.albumShowing():
		a.indicate("图文不能调倍速", "")
	default:
		return false
	}
	return true
}

// nudgeSpeed plays a 调速步进 faster (sign 1) or slower (-1).
func (a *app) nudgeSpeed(sign int, now time.Time) {
	if a.noSpeed() {
		return
	}
	a.keySpeed(max(minSpeed, a.playSpeed()+float64(sign)*a.playSpeedStep()), now)
	a.indicate("倍速", fmt.Sprintf("%gx", a.playSpeed()))
}

// resetSpeed plays at 1x again.
func (a *app) resetSpeed(now time.Time) {
	if a.noSpeed() {
		return
	}
	a.keySpeed(1, now)
	a.indicate("倍速", "1x")
}

// nudgeVolume turns the sound up or down by d, unmuted.
func (a *app) nudgeVolume(d float64) {
	a.setVolume(a.loudness()+d, false)
	a.indicate("音量", fmt.Sprintf("%d%%", int(math.Round(a.loudness()*100))))
}

// indicatorFade is how long the stage's indicator takes to fade out.
const indicatorFade = time.Second

// indicator is a value a key just set, shown at the stage's top left as
// Global Speed shows a page's video speed, fading out as it grows a little
// (#26). Pressing again shows the new value from the start.
type indicator struct {
	label, value string    // as "倍速" "1.25x"; a message has no value
	at           time.Time // when a stage first drew it; zero before
	fresh        bool      // set since the last frame
	drawn        bool      // a stage drew it this frame
}

func (a *app) indicate(label, value string) {
	a.indicator = indicator{label: label, value: value, fresh: true}
}

// stageIndicator draws the indicator at the top left of the stage it is
// called in, below the stage's top bar and the window's buttons, where it
// keeps off the subject of the picture.
func (a *app) stageIndicator(c *ui.Context) {
	in := &a.indicator
	if in.label == "" {
		return
	}
	in.drawn = true
	if in.at.IsZero() {
		in.at = c.Now()
	}
	p := float32(c.Now().Sub(in.at)) / float32(indicatorFade)
	if p >= 1 {
		*in = indicator{}
		return
	}
	c.AnimationFrame()
	p *= p // ease in: slow to start fading, as Global Speed's
	ui.Row(c.Key("stage-indicator")).Absolute().Top(56).Left(20).PassThrough().ZIndex(20).Children(func() {
		// About the size of boostBadge's pill, so it says the value without
		// taking the eye from the video.
		ui.Row(c).AlignItems(ui.Baseline).Gap(6).PaddingY(6).PaddingX(14).Radius(100).
			Background(ui.RGBA(0, 0, 0, 0.65)).Border(1, white.Alpha(0.2)). // over a white picture, 4.8:1 for the label
			Opacity(1-p).Scale(0.97+0.06*p, 0.97+0.06*p).TransformOrigin(0, 0.5).Children(func() {
			if in.value == "" {
				ui.Text(c, tl(in.label)).FontSize(13).FontWeight(600).TextColor(white)
				return
			}
			ui.Text(c, tl(in.label)).FontSize(12).TextColor(white.Alpha(0.75))
			ui.Text(c, tl(in.value)).FontSize(16).FontWeight(600).FontFeatures("tnum").TextColor(white)
		})
	})
}

// indicatorElsewhere says a value a key set this frame in a toast where no
// stage shows it, as over the covers of a grid. Run after the stages.
func (a *app) indicatorElsewhere(c *ui.Context) {
	in := &a.indicator
	if in.fresh && !in.drawn {
		c.AddToast(ui.Toast{ID: "indicator", Title: tl(strings.TrimSpace(in.label + " " + in.value))})
		*in = indicator{}
	}
	in.fresh, in.drawn = false, false
}

// toggleTheater fills the window with the video (网页全屏), or not; out of
// full screen either way. MyYouTube opens its next video as this left it
// (#130); Escape only leaves it.
func (a *app) toggleTheater() {
	if a.fullScreen() {
		a.win.SetFullScreen(false)
	}
	a.theater = !a.theater || a.fullScreen()
	if a.ytPlaying() {
		a.ytTheater = a.theater
	}
}
