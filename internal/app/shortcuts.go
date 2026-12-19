package app

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/plugin"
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
	scopeSearch                     // the window outside the Fanqie reader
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
	return s == scopeSearch || o == scopeSearch || s == scopePlayer || o == scopePlayer ||
		s == scopeDouyin && o == scopeDouyinOnly || s == scopeDouyinOnly && o == scopeDouyin
}

type keyActionID int

const (
	actPlayPause keyActionID = iota
	actSeekBack
	actSeekForward
	actSeekStart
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
	actCommentFind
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
	actMirrorH
	actMirrorV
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
	actBiliAutoNext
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
	actFocusSearch
	actPrev
	actNext
	actAppMute
	actGlobalMute
	actVideoMute
	actBoostHold
	actPanelTabNext
	actPanelTabPrev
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
	actSeekBack:    {"seekBack", scopePlayer, "快退一个步进，按住连续快退", []keyCombo{{0, ui.KeyLeft}, {0, ui.KeyA}}, nil},
	actSeekForward: {"seekForward", scopePlayer, "快进一个步进，按住临时倍速播放或连续快进", []keyCombo{{0, ui.KeyRight}, {0, ui.KeyD}}, nil},
	// #1045: none by default, so that it takes no key from anyone.
	actBoostHold: {"boostHold", scopePlayer, "按住临时倍速播放", nil, nil},
	actSeekStart: {"seekStart", scopePlayer, "回到开头", key1(ui.Key0), nil},
	// stepKeys takes them: each mode steps its own way (#973).
	actPrev: {"prev", scopePlayer, "上一个视频 / 上一集", []keyCombo{{0, ui.KeyUp}, {0, ui.KeyW}}, nil},
	actNext: {"next", scopePlayer, "下一个视频 / 下一集", []keyCombo{{0, ui.KeyDown}, {0, ui.KeyS}}, nil},
	actClear: {"clear", scopePlayer, "清屏", key1(ui.KeyJ), func(a *app, _ *slot) {
		a.setClear(!a.clear)
		if a.clear {
			a.biliCloseChapters()
		}
	}},
	actFullscreen: {"fullscreen", scopePlayer, "全屏", key1(ui.KeyH), func(a *app, _ *slot) { a.toggleFullScreen() }},
	actTheater:    {"theater", scopePlayer, "网页全屏", key1(ui.KeyY), func(a *app, _ *slot) { a.toggleTheater() }},
	actVolumeUp:   {"volumeUp", scopePlayer, "增大音量", []keyCombo{{ui.Shift, ui.KeyEqual}}, func(a *app, _ *slot) { a.nudgeVolume(a.volumeKeyDelta()) }},
	actVolumeDown: {"volumeDown", scopePlayer, "减小音量", []keyCombo{{ui.Shift, ui.KeyMinus}}, func(a *app, _ *slot) { a.nudgeVolume(-a.volumeKeyDelta()) }},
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
		if s.v.Live != nil {
			a.toggleLiveChat()
			return
		}
		if a.isTikTok() && a.sheet != nil {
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
		if s == nil { // a plugin's player (pluginDanmakuKeyActive)
			a.pluginToggleDanmakuKey()
			return
		}
		if s.v.IsAlbum() {
			a.indicate("图文不支持弹幕", "")
			return
		}
		a.toggleStageDanmaku(a.shortMode())
		if s.v.Live != nil {
			s.clearDanmaku()
		}
		a.toast = onOff(a.dmShows(a.shortMode()), "已开启弹幕", "已关闭弹幕")
	}},
	// Shift+M as B 站's 静音, whose scope this one's leaves (#980).
	actVideoMute: {"videoMute", scopeDouyin, "临时单视频静音 / 取消静音", []keyCombo{{ui.Shift, ui.KeyM}}, func(a *app, s *slot) { a.toggleVideoMute(s) }},

	actRotateVideo: {"rotateVideo", scopePlayer, "顺时针旋转画面 90°", key1(ui.KeyR), func(a *app, _ *slot) {
		a.videoRotation.change(func(o *orientation) { o.turn(1) })
	}},
	actResetRotation: {"resetRotation", scopePlayer, "画面回正", []keyCombo{{ui.Shift, ui.KeyR}}, func(a *app, _ *slot) { a.videoRotation.change((*orientation).reset) }},
	// Unbound: R and Shift+R are rotation's, and single letters are taken (#923).
	actMirrorH: {"mirrorVideoH", scopePlayer, "水平镜像翻转", nil, func(a *app, _ *slot) {
		a.videoRotation.change(func(o *orientation) { o.mirror(true) })
	}},
	actMirrorV: {"mirrorVideoV", scopePlayer, "垂直镜像翻转", nil, func(a *app, _ *slot) {
		a.videoRotation.change(func(o *orientation) { o.mirror(false) })
	}},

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
	actBiliAutoNext: {"biliAutoNext", scopeBili, "自动连播（B 站）", []keyCombo{{ui.Shift, ui.KeyK}}, func(a *app, _ *slot) {
		a.biliAutoNext = !a.biliAutoNext
		a.toast = onOff(a.biliAutoNext, "已开启 B 站连播", "已关闭 B 站连播")
	}},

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

	actCommentFind: {"commentFind", scopeDouyinOnly, "评论区查找", []keyCombo{{ui.Alt, ui.KeyD}}, nil},
	actFocusSearch: {"focusSearch", scopeSearch, "聚焦搜索栏", []keyCombo{{ui.Cmd, ui.KeyF}}, nil},
	actCycleMode:   {"cycleMode", scopeWindow, "循环切换模式", key1(ui.KeyM), nil},
	actSplit:       {"split", scopeWindow, "分屏：打开；主栏在播长视频时固定到分屏，否则退出分屏", key1(ui.KeyT), nil},

	// None by default: a key taken system wide is taken from every app.
	actBoss:       {"boss", scopeGlobal, "老板键", nil, nil},
	actStealth:    {"stealth", scopeGlobal, "隐身模式", nil, nil},           // #370
	actGlobalPlay: {"globalPlay", scopeGlobal, "全局播放 / 暂停", nil, nil},   // #531
	actGlobalMute: {"globalMute", scopeGlobal, "全局静音 / 取消静音", nil, nil}, // #981
	// #981: the window's, wherever it is; none by default, so that it takes
	// no key from anyone.
	actAppMute: {"appMute", scopeWindow, "应用静音 / 取消静音", nil, nil},
	// #1047: panelTabKeys takes them, where a side panel shows its tabs.
	actPanelTabNext: {"panelTabNext", scopeWindow, "右侧面板切换下一标签页", []keyCombo{{ui.Ctrl, ui.KeyTab}}, nil},
	actPanelTabPrev: {"panelTabPrev", scopeWindow, "右侧面板切换上一标签页", []keyCombo{{ui.Ctrl | ui.Shift, ui.KeyTab}}, nil},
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
	refreshKeyName    = onOff(runtime.GOOS == "darwin", "F5 / ⌘R", "F5 / Ctrl + R")
)

// keyGroups are 快捷键's lists: the keys that cannot be bound, then the
// actions whose keys can.
var keyGroups = []struct {
	title string
	fixed []fixedKey
	acts  []keyActionID
}{
	{"播放", []fixedKey{
		{"?", "快捷键列表"},
		{onOff(runtime.GOOS == "darwin", "⌘ + 滚轮", "Ctrl + 滚轮"), "缩放画面（抖音与直播），放大后左键拖动画面"},
	}, []keyActionID{actPrev, actNext, actPlayPause, actSeekBack, actSeekForward, actBoostHold, actSeekStart, actClear, actFullscreen, actTheater, actVolumeUp, actVolumeDown, actSpeedUp, actSpeedDown, actSpeedReset, actRotateVideo, actResetRotation, actMirrorH, actMirrorV}},
	{"窗口", []fixedKey{
		{onOff(runtime.GOOS == "darwin", "⌘1 / ⌘2 / ⌘3 / ⌘4 / ⌘5 / ⌘6", "Ctrl + 1 / 2 / 3 / 4 / 5 / 6"), "切换短视频 / 红果短剧 / 视频社区 / 影视剧集 / 聚合直播 / 阅读听书（同组再按切换子频道）"},
		{pinKeyName, "窗口置顶"},
		{seeThroughKeyName, "置顶窗口和小窗更不透明 / 更透明（会先置顶）"},
		{zoomKeyName, "放大 / 缩小 / 还原界面"},
	}, []keyActionID{actCycleMode, actFocusSearch, actSplit, actPanelTabNext, actPanelTabPrev, actAppMute, actBoss, actStealth, actGlobalPlay, actGlobalMute}},
	{"抖音 / TikTok", []fixedKey{{refreshKeyName, "刷新推荐、精选、关注、直播等当前列表"}}, []keyActionID{actLike, actComments, actCommentFind, actCollect, actAuthor, actFollow, actLater, actDownload, actAutoNext, actDanmaku, actVideoMute, actNotInterested, actRecommend}},
	{"本地视频", nil, []keyActionID{actLocalCategory, actLocalTrash}},
	{"红果短剧", nil, []keyActionID{actHGComments, actHGNextDrama, actHGFavorite, actHGEpisodes, actHGSeason, actHGDownload}},
	{"哔哩哔哩", []fixedKey{{"F5", "刷新首页、动态等当前列表或搜索结果"}}, []keyActionID{
		actBiliDrawer, actBiliFullscreen, actBiliTheater,
		actBiliLike, actBiliTriple, actBiliCoin, actBiliFav,
		actBiliDanmaku, actBiliMute, actBiliLater, actBiliFollow,
		actBiliPrev, actBiliNext, actBiliAutoNext, actBiliBack,
	}},
	{"YouTube", []fixedKey{{refreshKeyName, "刷新首页、订阅、直播等当前列表或搜索结果"}}, nil},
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
		{ui.KeySpace, "Space", "空格"}, {ui.KeyEnter, "Enter", "回车"}, {ui.KeyTab, "Tab", "Tab"},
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
		actSeekStart, actNotInterested, actRecommend, actRotateVideo, actResetRotation,
		actHGNextDrama, actHGFavorite, actHGEpisodes, actHGSeason,
		actFocusSearch, actCommentFind, actCycleMode, actDownload, actLocalCategory, actLocalTrash, actSplit, actHGDownload,
		actBiliFullscreen, actBiliTheater, actBiliLike, actBiliTriple,
		actBiliCoin, actBiliFav, actBiliDanmaku, actBiliMute,
		actBiliLater, actBiliFollow, actBiliPrev, actBiliNext, actBiliBack,
		actFQPrevChapter, actFQNextChapter, actFQPrevPage, actFQNextPage,
		actFQTOC, actFQBookmark, actFQTTSToggle, actFQFind, actFQComments, actFQParaBubbles,
		actVideoMute,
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
		case actGlobalMute:
			r.note = "全局静音在别的程序里也生效，要带 " + modNames[0].label + "、" + modNames[1].label + " 或 " + modNames[3].label + "，或者用 F1～F12"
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

// keyPreset is a 「WASD 与方向键方案」 of 快捷键 (#1005): the keys of
// presetActs, set at once.
type keyPreset uint8

const (
	presetMerged keyPreset = iota // the defaults: WASD and the arrows alike step and seek
	presetSplit                   // WASD step and seek, the arrows turn the volume and the speed
	presetCustom                  // neither, as after one of their keys changed alone
)

var keyPresetLabels = [...]string{presetMerged: "默认（合并）", presetSplit: "分离", presetCustom: "自定义"}

// presetActs are the actions a keyPreset binds.
var presetActs = [...]keyActionID{actPrev, actNext, actSeekBack, actSeekForward, actVolumeUp, actVolumeDown, actSpeedDown, actSpeedUp}

// splitLeads are presetSplit's WASD and arrows, one to an action.
var splitLeads = map[keyActionID]ui.Key{
	actPrev: ui.KeyW, actNext: ui.KeyS, actSeekBack: ui.KeyA, actSeekForward: ui.KeyD,
	actVolumeUp: ui.KeyUp, actVolumeDown: ui.KeyDown, actSpeedDown: ui.KeyLeft, actSpeedUp: ui.KeyRight,
}

// presetKeys is the keys p binds each of presetActs to. presetSplit keeps
// the defaults that are neither WASD nor an arrow, as Shift + = and [ ].
func presetKeys(p keyPreset) map[keyActionID][]keyCombo {
	lead := func(k keyCombo) bool {
		for _, l := range splitLeads {
			if k == (keyCombo{0, l}) {
				return true
			}
		}
		return false
	}
	out := map[keyActionID][]keyCombo{}
	for _, id := range presetActs {
		defaults := keyActions[id].keys
		if p != presetSplit {
			out[id] = defaults
			continue
		}
		keys := []keyCombo{{0, splitLeads[id]}}
		for _, k := range defaults {
			if !lead(k) {
				keys = append(keys, k)
			}
		}
		out[id] = keys
	}
	return out
}

// keyPreset is the preset presetActs' keys are, presetCustom for neither.
func (a *app) keyPreset() keyPreset {
	for _, p := range []keyPreset{presetMerged, presetSplit} {
		keys := presetKeys(p)
		if !slices.ContainsFunc(presetActs[:], func(id keyActionID) bool { return !slices.Equal(a.bound(id).combos, keys[id]) }) {
			return p
		}
	}
	return presetCustom
}

// applyKeyPreset binds presetActs to p's keys, which every other action
// they would clash with yields. The keys save as any bound in 快捷键 do,
// each still free to change.
func (a *app) applyKeyPreset(p keyPreset) {
	b := a.snapshotBindings()
	keys := presetKeys(p)
	for _, id := range presetActs {
		b[id] = bind(keys[id])
	}
	for _, id := range presetActs {
		for _, k := range keys[id] {
			for _, other := range keyOwners(&b, id, actNone, k) {
				b[other] = bind(slices.DeleteFunc(slices.Clone(b[other].combos), func(c keyCombo) bool { return c == k }))
			}
		}
	}
	a.setKeyBindings(b)
	a.keyRec = nil
	a.toast = onOff(p == presetSplit, "已切换为分离方案：WASD 管播放，方向键管音量与倍速", "已切换为默认方案：WASD 与方向键同为切换与快退 / 快进")
}

func (a *app) searchKeys(c *ui.Context, textFocused bool) {
	zoomed := a.split.on && !a.split.detached && a.split.zoomed
	mode := a.mode
	if zoomed {
		mode = a.split.side
	}
	if mode == modeNone {
		return
	}
	if mode == modeFanqie {
		if top := a.fq.top(); top != nil && top.kind == fqPageReader {
			return // The reader owns actFQFind.
		}
	}
	if !zoomed && a.fqHosted() {
		return // so does MyFanqie's reader on a reader plugin's page
	}
	if !zoomed && mode == modeDouyin {
		a.commentFindKeys(c, textFocused)
	}
	for _, k := range a.bound(actFocusSearch).combos {
		if textFocused && k.mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 {
			continue
		}
		c.OnShortcut(k.mods, k.key, func() {
			if c.ShortcutRepeated() {
				return
			}
			if zoomed && mode != modeFanqie {
				p := &a.split.picker
				p.open, p.tvTab = true, splitTVVod
				p.searchBox.SelectAll(c)
				return
			}
			a.focusSearch(c, mode)
		})
	}
}

func (a *app) focusSearch(c *ui.Context, mode appMode) {
	var box *ui.Handle
	switch mode {
	case modeDouyin, modeTikTok:
		box = &a.searchBox
	case modeHongguo:
		box = &a.hg.searchBox
	case modeBili:
		box = &a.bili.searchBox
	case modeYouTube:
		box = &a.yt.searchBox
	case modeRenren:
		box = &a.rr.searchBox
	case modeTVBox:
		box = &a.tv.searchBox
	case modeFanqie:
		box = &a.fq.searchBox
	case modeLive:
		a.ml.sidebarCollapsed = false
		box = &a.ml.inputBox
	case modeXimalaya:
		box = &a.xm.searchBox
	default:
		p := a.activePlugin()
		if p == nil || !p.hasCap(plugin.CapSearch) && !p.hasCap(plugin.CapAISearch) {
			return
		}
		box = &p.searchBox
	}
	if a.theater || a.fullScreen() {
		if mode == modeLive {
			a.liveExitFullScreen()
		} else {
			a.setFullScreen(false)
		}
	}
	if mode == modeBili && a.biliImmersiveStage(nil) {
		a.bili.revealSearch = true
	}
	box.SelectAll(c)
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

// stepKeys runs step(-1) on 上一个's keys and step(1) on 下一个's: ↑ or W
// and ↓ or S by default, as Douyin's web player has them, though its list
// under ? leaves the letters out. Callers register it only while no text
// field, menu or dialog takes the keys (#973).
func (a *app) stepKeys(c *ui.Context, step func(d int)) {
	for _, s := range [...]struct {
		id keyActionID
		d  int
	}{{actPrev, -1}, {actNext, 1}} {
		for _, k := range a.bound(s.id).combos {
			c.OnShortcut(k.mods, k.key, func() { step(s.d) })
		}
	}
}

// defaultBoostRate is what a held → plays at when unconfigured, and boostRates
// are the selectable choices in 设置 → 播放 (#518): allBoostRates up to
// maxSpeed, no 4x on Windows (#1043).
const defaultBoostRate = 2

var (
	allBoostRates = []float64{1.5, 2, 2.5, 3, 4}
	boostRates    = slices.DeleteFunc(slices.Clone(allBoostRates), func(r float64) bool { return r > maxSpeed })
)

// normalizeBoostRate is r where it is a choice, a 4x saved on another
// platform at maxSpeed, and anything else defaultBoostRate.
func normalizeBoostRate(r float64) float64 {
	if slices.Contains(allBoostRates, r) {
		return min(r, maxSpeed)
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
// boostHoldDelay, the video goes on a seek step; held past it, it does what
// 长按前进键行为 says until let go of. 按住临时倍速播放's keys boost
// too, whatever that says (#1045).
type forward struct {
	held, boosted bool
	byKey         bool // boosted by 按住临时倍速播放's keys, not 前进's
	fromPip       bool // only the window that received the press knows when it is released
	downAt        time.Time
	stepAt        time.Time // → held under holdSeek: its last step, zero before one
	backAt        time.Time // ← held repeats a step back at most every backEvery
}

// holdForward is 长按前进键行为, what holding 前进's keys does (#1045).
type holdForward uint8

const (
	holdBoost holdForward = iota // play at 长按前进倍速 until let go of, as Douyin's
	holdSeek                     // jump a 快进 / 快退步进 every backEvery, as ← held does
)

var holdForwardLabels = [...]string{holdBoost: "临时倍速播放", holdSeek: "连续快进"}

// holdForwardSeekID is holdSeek as settings.json saves it; holdBoost saves as "".
const holdForwardSeekID = "seek"

const backEvery = 200 * time.Millisecond

// repeatEvery is how often a held key turns the volume or the speed one
// step more, slower than a fast OS repeat that would run it to the end at
// once (#1042). The other actions switch something and take a press once.
var repeatEvery = map[keyActionID]time.Duration{
	actVolumeUp: 100 * time.Millisecond, actVolumeDown: 100 * time.Millisecond,
	actSpeedUp: 140 * time.Millisecond, actSpeedDown: 140 * time.Millisecond,
}

type keyTimes [actCount]time.Time

// onKey runs fn on a press of id's keys, and while they are held again
// every repeatEvery[id], where id has one.
func (a *app) onKey(c *ui.Context, id keyActionID, fn func()) func() {
	every, repeats := repeatEvery[id]
	return func() {
		now := c.Now()
		if c.ShortcutRepeated() && (!repeats || now.Sub(a.keyAt[id]) < every) {
			return
		}
		a.keyAt[id] = now
		fn()
	}
}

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

// Capture playback state before seeking: a seek can finish a playing video
// or clear its finished flag. Finished videos still accept ← and Home.
func (a *app) seekBy() (seek func(time.Duration), canResume, finished bool) {
	switch a.mode {
	case modeDouyin, modeTikTok:
		if s := a.shownVideo(); s != nil && s.v.Live == nil && !s.v.IsAlbum() {
			return func(d time.Duration) { a.seek(s, s.at()+d) }, a.paused && (s.dec != nil || s.live != nil), false
		}
	case modeHongguo:
		if a.hgPlaying() && a.hg.player != nil {
			hp := a.hg.player
			return func(d time.Duration) { a.hgSeek(hp, hp.at()+d) }, hp.paused && hp.pl.vp != nil, hp.finished
		}
	case modeBili:
		if a.biliPlaying() && a.bili.player != nil {
			bp := a.bili.player
			return a.biliSeekRelative, bp.paused && bp.pl.vp != nil, bp.finished
		}
	case modeYouTube:
		if a.ytPlaying() && a.yt.player != nil {
			yp := a.yt.player
			return a.ytSeekRelative, yp.paused && yp.pl.vp != nil && !yp.isLive(), yp.finished
		}
	case modeRenren:
		if a.rrPlaying() && a.rr.player != nil {
			rp := a.rr.player
			return a.rrSeekRelative, rp.paused && rp.pl.vp != nil, rp.finished
		}
	case modeTVBox:
		if a.tvPlaying() && a.tv.player != nil {
			tp := a.tv.player
			return a.tvSeekRelative, tp.paused && tp.pl.vp != nil, tp.finished
		}
	case modeXimalaya:
		if a.xmPlaying() {
			xp := &a.xm.player
			return a.xmSeekRelative, xp.paused && xp.audio != nil, xp.ended
		}
	default:
		if a.mode.isPlugin() && a.pluginPlaying() {
			if p := a.activePlugin(); p != nil && p.player != nil {
				pl := p.player
				return a.pluginSeekRelative, pl.paused && pl.pl.vp != nil && !pl.isLive(), pl.finished
			}
		}
	}
	return nil, false, false
}

// seekStart runs only where seekBy enables the seek keys. Hold-to-boost can
// start before the stream loads, but a jump needs a player ready to seek.
func (a *app) seekStart(c *ui.Context, pip bool) {
	switch a.mode {
	case modeDouyin, modeTikTok:
		s := a.shownVideo()
		if s == nil || (s.dec == nil && s.live == nil) {
			return
		}
		a.seek(s, 0)
	case modeHongguo:
		if a.hg.player.pl.vp == nil {
			return
		}
		a.hgSeek(a.hg.player, 0)
	case modeBili:
		if a.bili.player == nil || a.bili.player.pl.vp == nil {
			return
		}
		a.biliSeek(a.bili.player, 0)
	case modeYouTube:
		yp := a.yt.player
		if yp.pl.vp == nil || yp.isLive() || yp.duration() <= 0 {
			return
		}
		yp.jump(0)
		a.ytCheckpoint()
	case modeRenren:
		if a.rr.player.pl.vp == nil {
			return
		}
		a.rrSeek(a.rr.player, 0)
	case modeTVBox:
		if a.tv.player.live || a.tv.player.pl.vp == nil {
			return
		}
		a.tvSeek(a.tv.player, 0)
	case modeXimalaya:
		a.xmSeek(0)
	default:
		p := a.activePlugin()
		if p == nil || p.player == nil || p.player.pl.vp == nil || p.player.isLive() {
			return
		}
		a.pluginSeek(p, p.player, 0)
	}
	a.indicate("回到开头", "00:00")
	if pip { // The minimized main stage cannot draw the indicator.
		a.indicatorElsewhere(c)
	}
}

// pipActs are the player's keys 小窗 takes as well as the seek keys (#371):
// those for what it plays and shows, not those opening a panel or going
// full screen in the main window, minimized behind it.
var pipActs = map[keyActionID]bool{
	actVolumeUp: true, actVolumeDown: true, actSpeedUp: true, actSpeedDown: true, actSpeedReset: true,
	actClear: true, actDanmaku: true, actAutoNext: true, actVideoMute: true, actHGNextDrama: true,
	actBiliDanmaku: true, actBiliMute: true, actBiliPrev: true, actBiliNext: true, actBiliAutoNext: true,
}

// liveOwnActs are the player keys MyLive leaves to liveKeys or has no use
// for: the sound is a cell's, R reloads a stream, a live stream has no speed.
var liveOwnActs = map[keyActionID]bool{
	actVolumeUp: true, actVolumeDown: true, actSpeedUp: true, actSpeedDown: true, actSpeedReset: true,
	actRotateVideo: true, actResetRotation: true, actMirrorH: true, actMirrorV: true,
}

var xmVideoOnlyActs = map[keyActionID]bool{
	actClear: true, actFullscreen: true, actTheater: true, actRotateVideo: true, actResetRotation: true, actMirrorH: true, actMirrorV: true,
}

// playerKeys registers the keys of the player showing unless blocked, as by
// a dialog or a text field, and ends a held → once it is let go of. In 小窗
// (pip) it registers pipActs alone.
func (a *app) playerKeys(c *ui.Context, blocked, pip bool) {
	seek, canResume, finished := a.seekBy()
	keysBlocked := blocked || (a.fqBeside() && !a.split.detached && a.split.zoomed)
	if a.fwd.held && (a.fwd.fromPip == pip || !a.pipOn) {
		var resume func()
		if canResume && !finished {
			resume = a.playPause(false, false)
		}
		if !anyKeyDown(c, a.bound(actSeekForward).combos) {
			switch {
			case a.fwd.boosted && !a.fwd.byKey:
				a.fwd.boosted = false
				a.applyRate()
				a.redraw()
			case !a.fwd.stepAt.IsZero(): // it stepped while held
			case seek != nil && !finished:
				// Seek while paused so a tap near the end won't trigger auto-next.
				seek(a.seekStep())
				if resume != nil {
					resume()
				}
				a.indicate("快进", a.seekLabel(1))
			}
			a.fwd.held = false
			a.fwd.downAt, a.fwd.stepAt = time.Time{}, time.Time{}
		} else if !a.fwd.boosted && !keysBlocked && seek != nil && !finished {
			now := c.Now()
			switch left := a.fwd.downAt.Add(boostHoldDelay).Sub(now); {
			case left > 0:
				c.After(left)
			case a.holdForward == holdSeek:
				if wait := a.fwd.stepAt.Add(backEvery).Sub(now); wait > 0 {
					c.After(wait)
					break
				}
				a.fwd.stepAt = now
				seek(a.seekStep())
				a.indicate("快进", a.seekLabel(1))
				c.After(backEvery)
			default:
				a.fwd.boosted = true
				a.applyRate()
				if resume != nil {
					resume()
				}
				a.redraw()
			}
		}
	}
	if a.fwd.byKey && (a.fwd.fromPip == pip || !a.pipOn) && !anyKeyDown(c, a.bound(actBoostHold).combos) {
		a.fwd.boosted, a.fwd.byKey = false, false
		a.applyRate()
		a.redraw()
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
	if !pip && !slices.Contains(a.keyHintTriggers(), questionKey) { // else keyHintKeys takes it (#1004)
		c.OnShortcut(questionKey.mods, questionKey.key, func() { a.openSettings(settingsKeys) })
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
		case actDanmaku:
			active = active || s == nil && a.pluginDanmakuKeyActive()
		case actRotateVideo, actResetRotation, actMirrorH, actMirrorV:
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
			c.OnShortcut(k.mods, k.key, a.onKey(c, id, func() { run(a, s) }))
		}
	}
	if seek == nil {
		return
	}
	for _, k := range a.bound(actSeekStart).combos {
		c.OnShortcut(k.mods, k.key, func() {
			if !c.ShortcutRepeated() {
				a.seekStart(c, pip)
			}
		})
	}
	back := func() {
		if now := time.Now(); !c.ShortcutRepeated() || now.Sub(a.fwd.backAt) >= backEvery {
			a.fwd.backAt = now
			seek(-a.seekStep())
			a.indicate("快退", a.seekLabel(-1))
		}
	}
	for _, k := range a.bound(actSeekBack).combos {
		c.OnShortcut(k.mods, k.key, back)
	}
	forward := func() {
		if !c.ShortcutRepeated() && !a.fwd.held {
			a.fwd.held = true
			a.fwd.fromPip = pip
			a.fwd.downAt = c.Now()
			c.After(boostHoldDelay)
		}
	}
	for _, k := range a.bound(actSeekForward).combos {
		c.OnShortcut(k.mods, k.key, forward)
	}
	boost := func() {
		if c.ShortcutRepeated() || a.fwd.boosted || finished {
			return
		}
		a.fwd.boosted, a.fwd.byKey, a.fwd.fromPip = true, true, pip
		a.applyRate()
		if resume := a.playPause(false, false); canResume && resume != nil {
			resume()
		}
		a.redraw()
	}
	for _, k := range a.bound(actBoostHold).combos {
		c.OnShortcut(k.mods, k.key, boost)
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
	var top, height, pad, font float32 = 18, 30, 14, 13
	if w, h := c.Size(); w < 300 || h < 250 {
		top, height, pad, font = 8, 24, 8, 11
	}
	ui.Row(c.Key("boost")).Absolute().Top(top).Left(0).Right(0).Justify(ui.Center).PassThrough().ZIndex(20).Children(func() {
		ui.Row(c).Height(height).PaddingX(pad).Radius(height / 2).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.55)).Children(func() {
			ui.Text(c, tl(fmt.Sprintf("%g 倍速播放中 ▸▸", a.boostRateValue()))).FontSize(font).FontWeight(600).TextColor(white)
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

const maxVolumeStep = 25

// volumeStepOf is a saved 音量步进 in percent within 1–25; 0 is the default 10.
func volumeStepOf(pct int) int {
	if pct == 0 {
		return 10
	}
	return min(maxVolumeStep, max(1, pct))
}

// volumeStep is how far the volume keys turn the sound.
func (a *app) volumeStep() int { return volumeStepOf(a.volumeStepPct) }

// wheelVolumeStep is how far a notch of the wheel turns the sound (#1000),
// apart from the keys' step.
func (a *app) wheelVolumeStep() int { return volumeStepOf(a.wheelStepPct) }

func (a *app) volumeKeyDelta() float64 { return float64(a.volumeStep()) / 100 }

// 快进 / 快退步进 (#1046): how many seconds the seek keys jump, 5 unless set.
const (
	defaultSeekStep = 5
	maxSeekStep     = 60
)

// seekStepOf is a saved 快进 / 快退步进 within 1–60 s; 0 is the default 5.
func seekStepOf(sec int) int {
	if sec == 0 {
		return defaultSeekStep
	}
	return min(maxSeekStep, max(1, sec))
}

// seekStep is how far a press of the seek keys jumps.
func (a *app) seekStep() time.Duration {
	return time.Duration(seekStepOf(a.seekStepSec)) * time.Second
}

// seekLabel is the indicator's value for a step forward (sign 1) or back
// (-1), as "+5秒".
func (a *app) seekLabel(sign int) string {
	if sign < 0 {
		return fmt.Sprintf("-%d秒", seekStepOf(a.seekStepSec))
	}
	return fmt.Sprintf("+%d秒", seekStepOf(a.seekStepSec))
}

// Detached players also use ↑/↓. In the grid and PiP the arrows navigate.
func (a *app) volumeKeys(c *ui.Context, arrows bool, nudge func(float64)) {
	up := a.onKey(c, actVolumeUp, func() { nudge(a.volumeKeyDelta()) })
	down := a.onKey(c, actVolumeDown, func() { nudge(-a.volumeKeyDelta()) })
	if arrows {
		c.OnShortcut(0, ui.KeyUp, up)
		c.OnShortcut(0, ui.KeyDown, down)
	}
	for _, k := range a.bound(actVolumeUp).combos {
		c.OnShortcut(k.mods, k.key, up)
	}
	for _, k := range a.bound(actVolumeDown).combos {
		c.OnShortcut(k.mods, k.key, down)
	}
}

// Remove floating point drift at whole percentages without rounding away
// the smaller deltas from a trackpad.
func nudgedVolume(base, delta float64) float64 {
	v := base + delta
	if rounded := math.Round(v*100) / 100; math.Abs(v-rounded) < 1e-9 {
		return rounded
	}
	return v
}

// nudgeVolume turns the sound up or down by d, unmuted. Under 全局静音 the
// volume changes for after it, and the indicator says the sound stays off.
func (a *app) nudgeVolume(d float64) {
	a.unmuteShownVideo() // #980: the video muted for itself has its sound back
	base := a.volume
	if a.muted {
		base = 0
	}
	a.setVolume(nudgedVolume(base, d), false)
	a.indicate(onOff(a.globalMute, "音量（已全局静音）", "音量"), fmt.Sprintf("%d%%", int(math.Round(a.volume*100))))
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
	ui.Row(c.Key("stage-indicator")).Absolute().Top(a.stageIndicatorTop()).Left(20).PassThrough().ZIndex(20).Children(func() {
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
		if a.win != nil {
			a.win.SetFullScreen(false)
		} else {
			a.winFS = false
		}
	}
	a.theater = !a.theater || a.fullScreen()
	if a.ytPlaying() {
		a.ytTheater = a.theater
	}
}
