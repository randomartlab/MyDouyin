package app

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/hg"
)

// Capture the recommendation at click time, even if playback advances while choosing a chat.
type hgShare struct {
	title, status, text string
	query, notice       string
	chats               []dy.Chat
	loading             bool
	state               map[string]string
}

func (a *app) hgOpenShare(s hg.Series, episode int) {
	h := a.hg
	p := &hgShare{title: hgFirstNonEmpty(s.Title, "红果短剧"), status: tl(s.DisplayStatus())}
	if episode > 0 {
		if p.status != "" {
			p.status += " · "
		}
		p.status += tl(fmt.Sprintf("第 %d 集", episode))
	}
	p.text = strings.TrimSpace("《"+p.title+"》 "+p.status) + "\nhttps://hongguoduanju.com/detail?series_id=" + url.QueryEscape(s.ID)
	h.share = p
	chats := h.shareChats
	if chats == nil && a.c != nil {
		chats = a.c.Chats
	}
	if !a.signedIn || chats == nil {
		return
	}
	p.loading = true
	p.state = make(map[string]string)
	go func() {
		list, err := chats()
		a.post(func() {
			p.loading = false
			if err != nil {
				p.notice = hgShareError(err, "加载抖音会话失败")
				return
			}
			for _, ch := range list {
				if ch.ID != "" && ch.ShortID != 0 {
					ch.Msgs = nil
					p.chats = append(p.chats, ch)
				}
			}
		})
	}()
}

func hgShareError(err error, fallback string) string {
	if errors.Is(err, dy.ErrNeedLogin) {
		return "在抖音模式登录账号后，可一键私信分享给抖音好友"
	}
	if errors.Is(err, dy.ErrVerify) || errors.Is(err, dy.ErrVerifyPassport) {
		return "请在抖音模式完成身份验证后重试"
	}
	return fallback
}

func (a *app) hgSendShare(p *hgShare, ch dy.Chat) {
	send := a.sendDM
	if send == nil && a.c != nil {
		send = a.c.SendDirectMessage
	}
	if !a.signedIn || send == nil || p.state[ch.ID] != "" {
		return
	}
	p.state[ch.ID], p.notice = "发送中…", ""
	go func() {
		_, err := send(ch, p.text)
		a.post(func() {
			if err != nil {
				delete(p.state, ch.ID)
				p.notice = hgShareError(err, "私信发送失败，请在抖音模式查看会话")
				return
			}
			p.state[ch.ID] = "已发送"
		})
	}()
}

func (a *app) hgShareButton(c *ui.Context, key string, s hg.Series, episode int) {
	compact := episode > 0
	btn := ui.ButtonBase(c.Key(key)).Height(onOff[float32](compact, 26, 38)).PaddingX(onOff[float32](compact, 9, 14)).Gap(4).Radius(12).
		AlignItems(ui.Center).FocusRing(false).Label(tl("分享"))
	btn.Background(onOff(btn.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
		ui.Icon(c, iconShare).Size(13, 13).TextColor(pal.text)
		ui.Text(c, tl("分享")).FontSize(onOff[float32](compact, 12, 13.5)).FontWeight(600).TextColor(pal.text).SingleLine()
	})
	if btn.Clicked() {
		a.hgOpenShare(s, episode)
	}
}

func (a *app) hgShareDialog(c *ui.Context, h *hgApp) {
	p := h.share
	if p == nil {
		return
	}
	w, height := a.roomSize(c)
	open := true
	ui.DialogBase(c.Key("hg-share-panel"), &open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(min(400, w-32)).Padding(20).Gap(14).Radius(16).AlignItems(ui.Stretch).
			Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl("分享"))
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, rawStr(p.title)).FontSize(17).FontWeight(700).TextColor(pal.strong).MaxLines(2)
				if p.status != "" {
					ui.Text(c, rawStr(p.status)).FontSize(13).TextColor(pal.muted)
				}
			})
			if iconButton(c.Key("hg-share-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				open = false
			}
		})
		copyBtn := ui.ButtonBase(c.Key("hg-share-copy")).Height(38).Radius(10).Center().Label(tl("复制分享文案"))
		copyBtn.Background(onOff(copyBtn.Hovered(), pal.accent.Alpha(0.9), pal.accent)).Children(func() {
			ui.Text(c, tl("复制分享文案")).FontSize(14).FontWeight(600).TextColor(white)
		})
		if copyBtn.Clicked() {
			if err := copyText(p.text); err != nil {
				a.toast = "复制失败：" + err.Error()
			} else {
				a.toast = "已复制分享内容"
			}
		}
		if p.state == nil || !a.signedIn {
			ui.Text(c, tl("在抖音模式登录账号后，可一键私信分享给抖音好友")).FontSize(13).TextColor(pal.muted)
			return
		}
		ui.Text(c, tl("私信分享给抖音好友")).FontSize(13).FontWeight(600).TextColor(pal.text)
		if p.notice != "" {
			ui.Text(c, tl(p.notice)).FontSize(13).TextColor(pal.accent)
		}
		if len(p.chats) == 0 {
			if p.notice == "" {
				ui.Text(c, tl(onOff(p.loading, "加载中…", "暂无可分享的抖音会话"))).FontSize(13).TextColor(pal.muted)
			}
			return
		}
		ui.Row(c).Height(34).PaddingX(10).Gap(8).Radius(9).AlignItems(ui.Center).Background(pal.well).Children(func() {
			ui.Icon(c, iconSearch).Size(14, 14).TextColor(pal.faint)
			ui.TextInputBase(c.Key("hg-share-search"), &p.query).Grow(1).Placeholder(tl("搜索朋友")).Label(tl("搜索朋友")).TextColor(pal.text).PlaceholderColor(pal.faint).FontSize(13)
		})
		ui.Scroll(c.Key("hg-share-chats")).Height(min(280, max(60, height-330), float32(len(p.chats))*52)).Children(func() {
			found := false
			for _, ch := range p.chats {
				name := hgFirstNonEmpty(ch.Peer.Name, ch.ID)
				if !nameMatches(p.query, name, ch.Peer.Nickname) {
					continue
				}
				found = true
				ui.Row(c.Key("hg-to:" + ch.ID)).Height(52).Gap(10).AlignItems(ui.Center).Children(func() {
					a.hgAvatar(c, h, ch.Peer.Avatar, name, 34)
					ui.Text(c, rawStr(name)).Grow(1).Shrink(1).MinWidth(0).SingleLine().FontSize(14).TextColor(pal.text)
					if ch.Group {
						ui.Text(c, tl("群聊")).FontSize(12).TextColor(pal.muted)
					}
					state := p.state[ch.ID]
					if ui.Button(c.Key("send"), tl(hgFirstNonEmpty(state, "发送"))).Disabled(state != "").Clicked() {
						a.hgSendShare(p, ch)
					}
				})
			}
			if !found {
				ui.Text(c, tl("没有搜索到朋友")).FontSize(13).TextColor(pal.muted)
			}
		})
	})
	if !open {
		h.share = nil
	}
}
