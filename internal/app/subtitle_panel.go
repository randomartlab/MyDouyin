package app

import (
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
)

// subPanelTab is 字幕 among a long-video player's drawer tabs (#920).
const subPanelTab = 9

// subPanel is 字幕 beside the video (#920), and the switches in 设置 that it,
// downloads and AI subtitles go by (#921). All three start off.
type subPanel struct {
	sidebar  bool // 启用侧栏字幕列表
	dlSubs   bool // 下载视频时同步下载可用字幕
	aiCache  bool // AI 字幕识别完成后自动缓存为本地 .srt
	unfollow bool // 自动跟随 off: the list stays where it was scrolled
	lang     subLang
	query    string
	box      ui.Handle
	list     ui.ListState
	shown    int    // the cue the list last scrolled to
	kept     string // aiSubStamp of the AI subtitles last cached
}

// subSource is the title, subtitles and playhead of the player on screen:
// its AI subtitles while they are on, else the track it shows.
func (a *app) subSource() (title string, cues []subCue, at time.Duration) {
	switch a.mode {
	case modeDouyin, modeTikTok:
		if s := a.shownVideo(); s != nil {
			title, at = s.v.Desc, s.at()
			for i, c := range s.subRawCues {
				cue := subCue{Start: c.Start, End: c.End, Text: c.Text}
				if i < len(s.subTransCues) && s.subTransCues[i].Start == c.Start {
					cue.Trans = s.subTransCues[i].Text
				}
				cues = append(cues, cue)
			}
		}
	case modeBili:
		if a.biliPlaying() && a.bili.player != nil {
			bp := a.bili.player
			title, at = bp.video.Title, bp.at()
			for _, c := range bp.subCues {
				cues = append(cues, subCue{Start: c.From, End: c.To, Text: c.Text})
			}
		}
	case modeYouTube:
		if a.ytPlaying() && a.yt.player != nil {
			yp := a.yt.player
			title, at = yp.video.Title, yp.at()
			for _, c := range yp.subCues {
				cues = append(cues, subCue{Start: c.Start, End: c.End, Text: c.Text, Trans: c.Translated})
			}
		}
	case modeTVBox:
		if a.tvPlaying() && a.tv.player != nil {
			tp := a.tv.player
			title, at = tp.title(), tp.at()
			for _, c := range tp.cues {
				cues = append(cues, subCue{Start: c.Start, End: c.End, Text: c.Text})
			}
		}
	case modeHongguo:
		if a.hgPlaying() && a.hg.player != nil {
			title, at = a.hg.player.series.Title, a.hg.player.at()
		}
	case modeRenren:
		if a.rrPlaying() && a.rr.player != nil {
			title, at = a.rr.player.drama.Title, a.rr.player.at()
		}
	}
	if ss := a.aiSub.session; a.aiSub.on && ss != nil {
		cues = fromAICues(ss.Cues())
	}
	return title, cues, at
}

// activeCue is the last cue begun by at, -1 before the first.
func activeCue(cues []subCue, at time.Duration) int {
	return sort.Search(len(cues), func(i int) bool { return cues[i].Start > at }) - 1
}

// matchCues is the cues holding q in either text, all of them for no q.
func matchCues(cues []subCue, q string) []int {
	q = strings.ToLower(strings.TrimSpace(q))
	rows := make([]int, 0, len(cues))
	for i, c := range cues {
		if q == "" || strings.Contains(strings.ToLower(c.Text+"\n"+c.Trans), q) {
			rows = append(rows, i)
		}
	}
	return rows
}

// subtitlePanel is 字幕: every line of the subtitles on screen, the one
// playing marked and followed, each a click from its time, found by a word.
func (a *app) subtitlePanel(c *ui.Context, key string) {
	p := &a.subPanel
	title, cues, at := a.subSource()
	ui.Row(c.Key(key+"-head")).Padding(8, 12, 2, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Row(c.Key(key+"-find")).Grow(1).MinWidth(0).Height(30).PaddingX(10).Radius(8).AlignItems(ui.Center).
			Background(pal.searchTint).Border(1, onOff(c.Focused(p.box), pal.focusBorder, pal.searchBorder)).Children(func() {
			ui.TextInputBase(c.Key(key+"-q"), &p.query).Bind(&p.box).Grow(1).Placeholder(tl("搜索字幕")).FontSize(12.5).Label(tl("搜索字幕"))
		})
		follow := !p.unfollow
		ui.Text(c, tl("自动跟随")).FontSize(12).TextColor(pal.muted).SingleLine()
		if ui.Switch(c.Key(key+"-follow"), &follow).Label(tl("自动跟随开关")).Changed() {
			p.unfollow = !follow
		}
	})
	a.subExportRow(c, key+"-export", false, title, cues)
	rows := matchCues(cues, p.query)
	if strings.TrimSpace(p.query) != "" {
		ui.Text(c, tl(fmt.Sprintf("%d 条匹配", len(rows)))).FontSize(12).TextColor(pal.faint).Padding(2, 14, 2, 14)
	}
	if len(rows) == 0 {
		ui.Text(c, tl(onOff(len(cues) == 0, "开启字幕或 AI 实时字幕后，这里会列出全部字幕", "没有匹配的字幕"))).
			FontSize(12.5).TextColor(pal.faint).Padding(24, 16, 24, 16)
		return
	}
	cur := activeCue(cues, at)
	if len(rows) == len(cues) && !p.unfollow && cur >= 0 && cur != p.shown {
		p.list.ScrollTo(cur, ui.Center)
	}
	p.shown = cur
	a.scrollables.addList(&p.list)
	ui.List(c.Key(key+"-list"), &p.list, len(rows), func(row int) {
		i := rows[row]
		cue, on := cues[i], i == cur
		b := ui.ButtonBase(c.Key(fmt.Sprintf("%s-cue:%d", key, i))).Row().Gap(10).Padding(6, 10, 6, 10).Radius(8).
			FocusRing(false).Cursor(ui.CursorPointer).Label(rawStr(cue.Text))
		if on || b.Hovered() || b.FocusVisible() {
			b.Background(onOff(on, pal.press, pal.hover))
		}
		b.Children(func() {
			ui.Text(c, tl(clock(cue.Start))).FontSize(12).TextColor(onOff(on, pal.accent, pal.faint)).Shrink(0)
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, rawStr(cue.Text)).FontSize(13).FontWeight(onOff(on, 600, 400)).TextColor(onOff(on, pal.strong, pal.text))
				if t := strings.TrimSpace(cue.Trans); t != "" && t != cue.Text {
					ui.Text(c, rawStr(t)).FontSize(12).TextColor(pal.muted)
				}
			})
		})
		if b.Clicked() {
			if seek, _, _ := a.seekBy(); seek != nil {
				seek(cue.Start - at)
			}
		}
	}).Grow(1).Padding(4, 8, 12, 8)
}

// subExportRow is 下载字幕 as .srt, .vtt or .txt and 复制全文, then
// 原文 / 译文 / 双语 for translated cues: in a subtitle menu, or atop 字幕.
func (a *app) subExportRow(c *ui.Context, key string, menu bool, title string, cues []subCue) {
	if len(cues) == 0 {
		return
	}
	pill := func(k, label, name string, on bool) bool {
		b := ui.ButtonBase(c.Key(key + ":" + k)).Label(tl(name)).Height(24).PaddingX(7).Radius(6).Center().FocusRing(false)
		hot := on || b.Hovered() || b.FocusVisible()
		if menu && hot {
			b.Background(vid.press)
		} else if !menu {
			b.Background(onOff(hot, pal.pillHoverBg, pal.pillBg))
		}
		b.Children(func() {
			color := onOff(on, onOff(menu, vid.accent, pal.accent), onOff(menu, vid.text, pal.muted))
			ui.Text(c, tl(label)).FontSize(11.5).FontWeight(onOff(on, 700, 500)).TextColor(color).SingleLine()
		})
		return b.Clicked()
	}
	if menu {
		ui.Box(c).FillWidth().Height(1).Margin(3, 0, 3, 0).Background(ui.RGBA(255, 255, 255, 0.12))
	}
	row := func(k string, items func()) {
		ui.Row(c.Key(key+k)).Gap(3).Wrap().Justify(ui.Center).Padding(2, 8, 2, 8).Children(items)
	}
	row("-files", func() {
		for _, ext := range []string{"srt", "vtt", "txt"} {
			if pill(ext, strings.ToUpper(ext), "下载字幕 ."+ext, false) {
				a.saveSubs(title, cues, ext)
			}
		}
		if pill("copy", "复制全文", "复制字幕全文", false) {
			a.copySubs(cues, false)
		}
		if pill("copy-at", "带时间复制", "复制带时间戳的字幕全文", false) {
			a.copySubs(cues, true)
		}
	})
	if hasTrans(cues) {
		row("-lang", func() {
			for l, label := range subLangLabels {
				if pill(label, label, "导出字幕："+label, a.subPanel.lang == subLang(l)) {
					a.subPanel.lang = subLang(l)
				}
			}
		})
	}
}

// aiSubStamp tells one state of AI subtitles from another: their stream,
// how many lines, and how many of them translated.
func aiSubStamp(key string, cues []subCue) string {
	n := 0
	for _, c := range cues {
		if c.Trans != "" {
			n++
		}
	}
	return fmt.Sprint(key, "|", len(cues), "|", n)
}

// keptAISubs is src's AI subtitles cached on disk, as a finished session,
// for AI 字幕自动缓存: nil when off, live, or none were kept.
func (a *app) keptAISubs(src aisub.StreamSource) aisub.Session {
	if !a.subPanel.aiCache || src.Live {
		return nil
	}
	cues := loadAISubCache(src.Key)
	if len(cues) == 0 {
		return nil
	}
	store := aisub.NewCueStore()
	store.Append(cues...)
	a.subPanel.kept = aiSubStamp(src.Key, fromAICues(store.Cues()))
	return cachedAISubs{store}
}

// keepAISubs caches src's AI subtitles once they cover the video, and again
// as more lines or translations come.
func (a *app) keepAISubs(src aisub.StreamSource, at time.Duration) {
	ss := a.aiSub.session
	if !a.subPanel.aiCache || src.Live || ss == nil || src.Duration <= 0 || at < src.Duration-3*time.Second {
		return
	}
	cues := fromAICues(ss.Cues())
	stamp := aiSubStamp(src.Key, cues)
	if stamp == a.subPanel.kept || !aiSubsDone(cues, at, src.Duration) {
		return
	}
	a.subPanel.kept = stamp
	path, data := aiSubCachePath(src.Key), formatSubs(cues, "srt", subLangBoth, false)
	if path == "" || len(data) == 0 {
		return
	}
	go func() {
		if err := writeSidecarAtomic(path, data); err != nil {
			log.Printf("aisub: cache %s: %v", path, err)
		}
	}()
}
