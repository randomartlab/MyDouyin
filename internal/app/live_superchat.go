package app

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	livepkg "douyin/internal/live"
)

func rgbColor(rgb uint32) ui.Color {
	return ui.RGB(uint8((rgb>>16)&0xff), uint8((rgb>>8)&0xff), uint8(rgb&0xff))
}

func formatSCRemaining(expiresAt, now time.Time) string {
	rem := int(math.Ceil(expiresAt.Sub(now).Seconds()))
	if rem <= 0 {
		return "即将过期"
	}
	if rem >= 60 {
		m := rem / 60
		s := rem % 60
		if s > 0 {
			return fmt.Sprintf("剩 %d分%d秒", m, s)
		}
		return fmt.Sprintf("剩 %d分钟", m)
	}
	return fmt.Sprintf("剩 %d秒", rem)
}

func (a *app) liveCellSuperChatOverlay(c *ui.Context, l *liveApp, cell *liveCell, paneKey string, fullBarShown bool, stageW, stageH float32) {
	if cell == nil || !cell.hasRoom() || cell.state == livepkg.StateOffline {
		return
	}
	now := a.clockNow()
	items := cell.sc.Visible(now)
	if len(items) == 0 {
		cell.scOpen = false
		return
	}

	// Schedule refresh: 1s tick for live countdown while expanded; exact next expiry while collapsed.
	if cell.scOpen {
		c.After(time.Second)
	} else if next := cell.sc.NextExpiry(now); next > 0 {
		c.After(next)
	}

	top := onOff(fullBarShown, float32(72), 34)
	latest := items[0]
	headRGB, _, _ := livepkg.SuperChatColors(latest.PriceCNY, latest.HeaderColor, latest.BgColor)
	headCol := rgbColor(headRGB)

	if !cell.scOpen {
		preview := latest.Text
		if runed := []rune(preview); len(runed) > 16 {
			preview = string(runed[:16]) + "…"
		}
		badgeLbl := fmt.Sprintf("SC · %d", len(items))
		priceLbl := livepkg.FormatSuperChatPrice(latest.PriceCNY)
		maxW := max(120, min(stageW-16, float32(280)))

		pill := ui.ButtonBase(c.Key(paneKey+"-sc-pill")).Absolute().Top(top).Left(8).Height(26).MaxWidth(maxW).
			Row().PaddingX(9).Gap(6).Radius(13).AlignItems(ui.Center).FocusRing(false).
			Background(headCol.Alpha(0.88)).Border(1, ui.RGBA(255, 255, 255, 0.25)).
			Label(tl("展开醒目留言")).Tooltip(tl("点击查看当前生效的醒目留言 (SC)"))
		pill.Children(func() {
			rawText(c, badgeLbl).FontSize(11).FontWeight(700).TextColor(white).SingleLine().Shrink(0)
			if priceLbl != "SC" && stageW >= 240 {
				rawText(c, priceLbl).FontSize(11).FontWeight(700).TextColor(ui.Hex("#fef08a")).SingleLine().Shrink(0)
			}
			if stageW >= 300 && preview != "" {
				rawText(c, preview).FontSize(11).TextColor(ui.RGBA(255, 255, 255, 0.92)).SingleLine().Shrink(1).MinWidth(0)
			}
		})
		if pill.Clicked() {
			l.focusCell(cell)
			cell.scOpen = true
		}
		return
	}

	panelW := max(210, min(stageW-16, float32(308)))
	maxPanelH := max(130, min(stageH-top-liveCellBarHeight-12, float32(340)))

	ui.Column(c.Key(paneKey+"-sc-panel")).Absolute().Top(top).Left(8).Width(panelW).MaxHeight(maxPanelH).
		Radius(10).Clip().Background(ui.RGBA(14, 16, 24, 0.90)).
		Border(1, ui.RGBA(255, 255, 255, 0.16)).Shadow(0, 10, 24, -6, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
		ui.Row(c.Key(paneKey + "-sc-head")).Height(34).PaddingX(10).Gap(6).AlignItems(ui.Center).
			Background(ui.RGBA(255, 255, 255, 0.06)).Children(func() {
			ui.Text(c, tl(fmt.Sprintf("醒目留言 (%d)", len(items)))).FontSize(12).FontWeight(700).
				TextColor(white).SingleLine().Grow(1)

			clearBtn := ui.ButtonBase(c.Key(paneKey + "-sc-clear")).Height(22).PaddingX(7).Radius(5).Center().
				FocusRing(false).Background(ui.RGBA(255, 255, 255, 0.10)).Label(tl("清空醒目留言")).
				Tooltip(tl("清空当前显示的醒目留言（不影响后续新留言）"))
			clearBtn.Children(func() {
				ui.Text(c, tl("清空")).FontSize(11).TextColor(ui.RGBA(255, 255, 255, 0.85)).SingleLine()
			})
			if clearBtn.Clicked() {
				cell.sc.ClearLocal()
				cell.scOpen = false
				return
			}

			if iconButton(c.Key(paneKey+"-sc-close"), iconClose, 13, ui.RGBA(255, 255, 255, 0.85), "收起醒目留言").Clicked() {
				cell.scOpen = false
			}
		})

		ui.Box(c).Height(1).Background(ui.RGBA(255, 255, 255, 0.10))

		listH := max(80, min(maxPanelH-36, float32(len(items))*74+8))
		cell.scList.KeepOffset = true
		cell.scList.Key = func(row int) any {
			if row >= 0 && row < len(items) {
				return items[row].ID
			}
			return row
		}
		ui.List(c.Key(paneKey+"-sc-list"), &cell.scList, len(items), func(row int) {
			it := items[row]
			hRGB, bRGB, _ := livepkg.SuperChatColors(it.PriceCNY, it.HeaderColor, it.BgColor)
			hCol := rgbColor(hRGB)
			bCol := rgbColor(bRGB)
			user := strings.TrimSpace(it.User)
			if user == "" {
				user = livePlatformLabel(it.Platform)
			}
			ui.Column(c.Key(paneKey+"-sc-card-"+it.ID)).Margin(4, 8).Radius(8).Clip().
				Border(1, ui.RGBA(255, 255, 255, 0.14)).Children(func() {
				ui.Row(c).Padding(4, 8).Gap(6).AlignItems(ui.Center).Background(hCol).Children(func() {
					rawText(c, user).FontSize(11.5).FontWeight(700).TextColor(white).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					rawText(c, livepkg.FormatSuperChatPrice(it.PriceCNY)).FontSize(11).FontWeight(700).
						TextColor(ui.Hex("#fef08a")).SingleLine().Shrink(0)
					ui.Text(c, tl(formatSCRemaining(it.ExpiresAt, now))).FontSize(10.5).
						TextColor(ui.RGBA(255, 255, 255, 0.86)).SingleLine().Shrink(0)
				})
				ui.Box(c).Padding(6, 8).Background(bCol.Alpha(0.92)).Children(func() {
					rawText(c, it.Text).FontSize(12).TextColor(white).MaxLines(4)
				})
			})
		}).Height(listH)
	})
}
