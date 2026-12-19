package app

import (
	"errors"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// commentShare is the panel a comment's 分享 opens (#1016). Douyin's own page
// shares a comment as a card of its own (a direct message of type 105), but
// the app has no way to press that comment's 分享 in the page, so it sends
// what it can deliver for real and says so: the video, as the rail's 分享
// sends it, then the 附言 quoting the comment as a text message in the same
// chat. 复制评论 copies the quote with the video's link.
type commentShare struct {
	v     dy.Video
	cm    dy.Comment
	note  string // the 附言, the comment quoted until the user edits it; empty sends the video alone
	query string
	state map[string]string // by Sharee ID: "sending", "done", "unconfirmed"
}

// commentGist is a comment's words, or [图片] for a comment of pictures only.
func commentGist(cm dy.Comment) string {
	if text := strings.TrimSpace(cm.Text); text != "" || len(cm.Pics) == 0 {
		return text
	}
	return "[图片]"
}

// commentQuote is how a shared comment reads in a message: who said what.
func commentQuote(cm dy.Comment) string {
	return "「" + cm.Author + "」的评论：" + commentGist(cm)
}

// openCommentShare opens the panel for cm on v, loading whom to share to and
// v's page as the rail's 分享 does.
func (a *app) openCommentShare(v dy.Video, cm dy.Comment) {
	a.cmShare = &commentShare{v: v, cm: cm, note: commentQuote(cm), state: map[string]string{}}
	a.openShare(v)
}

// copyComment puts the comment's quote and the video's link on the clipboard.
func (a *app) copyComment(p *commentShare) {
	if err := copyText(commentQuote(p.cm) + "\n" + a.videoURL(p.v)); err != nil {
		a.toast = "复制失败：" + err.Error()
		return
	}
	a.toast = "已复制评论和视频链接"
}

// shareCommentTo sends p's video to u, then the 附言 in the chat the share
// lands in, behind the other sends (#950). A video Douyin did not confirm may
// still have gone, so its 附言 goes too, and it stays unconfirmed (#993).
func (a *app) shareCommentTo(p *commentShare, u dy.Sharee) {
	if a.sendShare == nil || p.state[u.ID] != "" {
		return
	}
	sendDM, chats := a.sendDM, a.fetchDMs
	if sendDM == nil && a.c != nil {
		sendDM = a.c.SendDirectMessage
	}
	if chats == nil && a.c != nil {
		chats = a.c.Chats
	}
	note := strings.TrimSpace(p.note)
	p.state[u.ID] = "sending"
	send, v := a.sendShare, p.v
	a.outbox.add(func() {
		err := send(v, u)
		var noteErr error
		if note != "" && (err == nil || errors.Is(err, dy.ErrShareUnconfirmed)) {
			noteErr = sendNoteTo(chats, sendDM, u, note)
		}
		a.post(func() {
			switch {
			case errors.Is(err, dy.ErrShareUnconfirmed):
				p.state[u.ID] = "unconfirmed"
				a.toast = "分享给" + u.Name + "：" + err.Error()
			case err != nil:
				delete(p.state, u.ID)
				a.toast = "没分享给" + u.Name + "：" + err.Error()
			case noteErr != nil:
				p.state[u.ID] = "done"
				a.toast = "视频已分享给" + u.Name + "，附言没发出：" + noteErr.Error()
			default:
				p.state[u.ID] = "done"
				a.toast = "已把评论分享给" + u.Name
			}
		})
	})
}

// sendNoteTo sends text to u in the chat with them, which sharing to them has
// made if there was none.
func sendNoteTo(chats func() ([]dy.Chat, error), send func(dy.Chat, string) (dy.Message, error), u dy.Sharee, text string) error {
	if chats == nil || send == nil {
		return errors.New("私信还不能发")
	}
	list, err := chats()
	if err != nil {
		return err
	}
	for _, ch := range list {
		if chatIs(ch, u) {
			_, err := send(ch, text)
			return err
		}
	}
	return errors.New("私信里没找到和 " + u.Name + " 的会话")
}

// chatIs reports whether ch is the chat with u: a group by its short ID, an
// account by its sec_uid.
func chatIs(ch dy.Chat, u dy.Sharee) bool {
	if u.Group {
		return ch.Group && strconv.FormatUint(ch.ShortID, 10) == u.ID
	}
	return !ch.Group && ch.Peer.ID == u.ID
}

// commentShareDialog is the panel: the comment shared, the 附言, the friends
// Douyin's share panel offers with a search, and 复制评论.
func (a *app) commentShareDialog(c *ui.Context) {
	p := a.cmShare
	if p == nil {
		return
	}
	_, height := a.roomSize(c)
	open := true
	ui.DialogBase(c.Key("comment-share"), &open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(360).Padding(14, 0, 0, 0).Gap(8).Radius(14).Background(ui.Hex("#252632")).
			Border(0.5, ui.RGBA(255, 255, 255, 0.12)).Shadow(0, 10, 30, -6, ui.RGBA(0, 0, 0, 0.5)).Label(tl("分享评论"))
		ui.Row(c).PaddingX(16).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("分享评论")).FontSize(15).FontWeight(700).TextColor(vid.text).Grow(1)
			if iconButton(c.Key("comment-share-close"), iconClose, 16, vid.faint, "关闭分享评论").Clicked() {
				open = false
			}
		})
		ui.Column(c).Margin(0, 12, 0, 12).Padding(10, 12).Gap(4).Radius(10).Background(vid.hover).Children(func() {
			ui.Text(c, rawStr(p.cm.Author)).FontSize(12).TextColor(vid.faint).SingleLine()
			ui.Text(c, rawStr(commentGist(p.cm))).FontSize(13.5).TextColor(vid.text).MaxLines(3)
		})
		ui.Text(c, tl("附言（随视频一起私信发出，可修改或清空）")).FontSize(12).TextColor(vid.faint).Margin(2, 16, 0, 16)
		ui.Row(c).Margin(0, 12, 0, 12).PaddingX(12).Height(38).Radius(10).AlignItems(ui.Center).Background(vid.hover).Children(func() {
			ui.TextInputBase(c.Key("comment-share-note"), &p.note).Grow(1).Placeholder(tl("说点什么")).PlaceholderColor(vid.faint).
				TextColor(vid.text).FontSize(13).Label(tl("分享评论的附言"))
		})
		ui.Row(c).Height(36).Margin(4, 12, 0, 12).PaddingX(12).Gap(8).Radius(10).AlignItems(ui.Center).Background(vid.hover).Children(func() {
			ui.Icon(c, iconSearch).Size(15, 15).TextColor(vid.faint)
			ui.TextInputBase(c.Key("comment-share-search"), &p.query).Grow(1).Placeholder(tl("搜索")).PlaceholderColor(vid.faint).
				TextColor(vid.text).FontSize(13.5).Label(tl("搜索朋友"))
		})
		ui.Text(c, tl("分享给朋友")).FontSize(12).TextColor(vid.faint).Margin(2, 16, 0, 16)
		ui.Scroll(c.Key("comment-share-list")).Height(min(300, max(112, height-380))).Children(func() {
			shown := 0
			for _, u := range a.shareFriends {
				if !nameMatches(p.query, u.Name, u.Nickname) {
					continue
				}
				shown++
				state := p.state[u.ID]
				ui.Row(c.Key("cm-to:" + u.ID)).Height(56).PaddingX(16).Gap(12).AlignItems(ui.Center).Children(func() {
					a.avatar(c, vid, u.Avatar, u.Name, 40)
					ui.Row(c).Gap(6).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						ui.Text(c, tl(u.Name)).FontSize(14).TextColor(vid.text).SingleLine().Shrink(1).MinWidth(0)
						if u.Group {
							ui.Text(c, tl("群聊")).FontSize(11).TextColor(vid.faint).Padding(1, 5).Radius(4).Background(vid.hover)
						}
					})
					label := map[string]string{"": "分享", "sending": "发送中…", "done": "已分享", "unconfirmed": "待确认"}[state]
					b := ui.ButtonBase(c.Key("send")).Height(32).Width(72).Radius(8).Center().FocusRing(false).Label(tl("把评论分享给" + u.Name))
					bg := vid.accent
					switch {
					case state != "":
						bg = vid.press
					case b.Hovered():
						bg = ui.Hex("#ff4d6d")
					}
					b.Background(bg).Children(func() {
						ui.Text(c, tl(label)).FontSize(13).FontWeight(600).TextColor(white)
					})
					if state != "" {
						b.Disabled(true)
					} else if b.Clicked() {
						a.shareCommentTo(p, u)
					}
				})
			}
			if shown == 0 {
				text := "没有搜索到朋友"
				switch {
				case len(a.shareFriends) > 0:
				case !a.signedIn || a.sendShare == nil:
					text = "登录抖音后可以分享给朋友"
				case a.shareLoading:
					text = "载入中…"
				case a.shareMsg != "":
					text = a.shareMsg
				default:
					text = "抖音的分享列表里还没有人"
				}
				ui.Text(c, tl(text)).FontSize(12.5).TextColor(vid.faint).Margin(16, 16)
			}
		})
		ui.Row(c).Padding(10, 12, 12, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0.5, 0, 0, 0).BorderColor(vid.hairline).Children(func() {
			cp := ui.ButtonBase(c.Key("comment-share-copy")).Grow(1).Height(38).Radius(10).Gap(6).Center().FocusRing(false).Label(tl("复制评论"))
			cp.Background(onOff(cp.Hovered(), vid.press, vid.hover)).Children(func() {
				ui.Icon(c, iconLink).Size(15, 15).TextColor(vid.text)
				ui.Text(c, tl("复制评论")).FontSize(13.5).TextColor(vid.text)
			})
			if cp.Clicked() {
				a.copyComment(p)
			}
		})
	})
	if !open {
		a.cmShare = nil
	}
}
