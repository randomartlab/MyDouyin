package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	livepkg "douyin/internal/live"
)

const liveAISubKeyPrefix = "mylive:"

// liveSubtitleCell is the one grid cell AI subtitles follow (there is one
// session at a time): the focused room on the stage, nil while none shows.
func (a *app) liveSubtitleCell(l *liveApp) *liveCell {
	if l == nil || a.mode != modeLive {
		return nil
	}
	slot := l.focusedPlaySlot()
	if l.maximizedSlot >= 0 {
		slot = l.maximizedSlot
	}
	if slot >= l.layout.visibleCount() && slot != l.maximizedSlot {
		return nil
	}
	cell := l.gridCell(slot)
	if !cell.hasRoom() || cell.owner != nil {
		return nil
	}
	if pip, _ := a.livePipCell(); pip == slot {
		return nil
	}
	return cell
}

// liveSettleAISub ends a MyLive subtitle session no cell shows any more.
func (a *app) liveSettleAISub(l *liveApp) {
	if a.liveSubtitleCell(l) == nil && strings.HasPrefix(a.aiSub.activeKey, liveAISubKeyPrefix) {
		a.closeAISubSession()
	}
}

func (cell *liveCell) aiSubSource() aisub.StreamSource {
	if !cell.hasRoom() || cell.pl.live == nil {
		return aisub.StreamSource{}
	}
	headers := map[string]string{}
	for k, v := range cell.plan.Headers {
		headers[k] = v
	}
	if cell.plan.Referer != "" && headers["Referer"] == "" {
		headers["Referer"] = cell.plan.Referer
	}
	return aisub.StreamSource{
		Key:     liveAISubKeyPrefix + string(cell.platform) + ":" + cell.roomID,
		URL:     cell.activeURL,
		Headers: headers,
		Live:    true,
		Media:   cell.pl.live,
	}
}

// liveCellAISub draws the subtitle cell's AI subtitles over its stage.
func (a *app) liveCellAISub(c *ui.Context, l *liveApp, cell *liveCell, paneKey string, controls bool, stageH float32) {
	if a.liveSubtitleCell(l) != cell || cell.state == livepkg.StateOffline {
		return
	}
	at := time.Duration(0)
	if cell.pl.live != nil {
		at = cell.pl.live.Position()
	}
	bottom := onOff(controls, liveCellBarHeight+8, float32(20))
	a.syncAndDrawAISubtitle(c, paneKey+"-aisub", cell.aiSubSource(), at, cell.paused, false, bottom, stageH)
}

// liveCellSubtitleMenu is the bar's 字幕: AI real-time subtitles and their
// translation, shared with the other players.
func (a *app) liveCellSubtitleMenu(c *ui.Context, l *liveApp, cell *liveCell, paneKey string) {
	on := a.aiSub.on && a.liveSubtitleCell(l) == cell
	btn := chip(c.Key(paneKey+"-sub"), "字幕", on).Label(tl("AI 实时字幕")).Tooltip(tl("AI 实时字幕与翻译"))
	if btn.Clicked() {
		l.focusCell(cell)
		cell.menuOpen = onOff(cell.menuOpen == "sub", "", "sub")
	}
	open := cell.menuOpen == "sub"
	barMenu(c, paneKey+"-sub-menu", btn, &open, 184, func() {
		if choice(c.Key(paneKey+"-sub-off"), "关闭字幕", !a.aiSub.on).Clicked() {
			cell.menuOpen = ""
			a.setAISubEnabled(false)
		}
		a.aiSubMenuItems(c, paneKey+"-sub", func() { cell.menuOpen = "" }, nil)
		a.subtitleSizeRow(c, paneKey+"-sub-size")
	})
	if !open && cell.menuOpen == "sub" {
		cell.menuOpen = ""
	}
}
