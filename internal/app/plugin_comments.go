package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"douyin/internal/plugin"
)

// pluginComments is the comment pane state shared by the plugin player and
// the gallery reader. items are root comments; expanded[rootID] keeps the
// replies of a root comment the user unfolded, with reply pagination state.
type pluginComments struct {
	workID    string
	loaded    bool
	loading   bool
	err       string
	items     []plugin.CommentItem
	cursor    string
	hasMore   bool
	cancel    context.CancelFunc
	expanded  map[string]*pluginReplyState
	draft     string
	inputBox  ui.Handle
	replyTo   string // comment id being replied; "" posts a root comment
	replyName string
	wantFocus bool
	composing bool      // a note's comment box is open (plugin_note.go)
	auto      autoPager // a note's next page of comments loads as its end shows
	sending   bool
	postErr   string
}

type pluginReplyState struct {
	items     []plugin.CommentReplyItem
	cursor    string
	hasMore   bool
	loading   bool
	err       string
	remaining int64
}

func (p *pluginApp) commentsCapable() (plugin.Commenter, bool) {
	if p.inst == nil {
		return nil, false
	}
	cm, ok := p.inst.(plugin.Commenter)
	return cm, ok && p.hasCap(plugin.CapComments)
}

func (p *pluginApp) commentsPoster() (plugin.CommentPoster, bool) {
	if p.inst == nil {
		return nil, false
	}
	cp, ok := p.inst.(plugin.CommentPoster)
	return cp, ok && p.hasCap(plugin.CapCommentPost)
}

func newPluginComments(workID string) *pluginComments {
	return &pluginComments{workID: workID, expanded: map[string]*pluginReplyState{}}
}

func (a *app) pluginLoadComments(p *pluginApp, cm *pluginComments, reset bool) {
	cmer, ok := p.commentsCapable()
	if !ok || cm.loading {
		return
	}
	if cm.cancel != nil {
		cm.cancel()
	}
	cursor := ""
	if !reset {
		cursor = cm.cursor
	}
	ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
	cm.cancel = cancel
	cm.loading = true
	cm.err = ""
	go func() {
		defer cancel()
		page, err := cmer.Comments(ctx, cm.workID, cursor, "", "")
		a.post(func() {
			cm.loading = false
			cm.cancel = nil
			if err != nil {
				cm.err = err.Error()
				return
			}
			if reset {
				cm.items = nil
			}
			cm.items = append(cm.items, page.Comments...)
			cm.cursor = page.Cursor
			cm.hasMore = page.HasMore
			cm.loaded = true
		})
	}()
}

func (a *app) pluginLoadReplies(p *pluginApp, cm *pluginComments, root plugin.CommentItem) {
	cmer, ok := p.commentsCapable()
	if !ok {
		return
	}
	rs := cm.expanded[root.ID]
	if rs == nil {
		rs = &pluginReplyState{remaining: root.ReplyCount}
		cm.expanded[root.ID] = rs
	}
	if rs.loading {
		return
	}
	rs.loading = true
	rs.err = ""
	cursor := rs.cursor
	go func() {
		page, err := cmer.Comments(context.Background(), cm.workID, "", root.ID, cursor)
		a.post(func() {
			rs.loading = false
			if err != nil {
				rs.err = err.Error()
				return
			}
			rs.items = append(rs.items, page.Replies...)
			rs.cursor = page.ReplyCursor
			rs.hasMore = page.ReplyHasMore
		})
	}()
}

func (a *app) pluginPostComment(p *pluginApp, cm *pluginComments) {
	poster, ok := p.commentsPoster()
	if !ok || cm.sending {
		return
	}
	text := strings.TrimSpace(cm.draft)
	if text == "" {
		return
	}
	cm.sending = true
	cm.postErr = ""
	target := cm.replyTo
	go func() {
		item, err := poster.PostComment(context.Background(), plugin.CommentPostInput{
			WorkID:          cm.workID,
			Text:            text,
			TargetCommentID: target,
		})
		a.post(func() {
			cm.sending = false
			if err != nil {
				cm.postErr = err.Error()
				return
			}
			cm.draft = ""
			cm.replyTo = ""
			cm.replyName = ""
			if target == "" {
				cm.items = append([]plugin.CommentItem{item}, cm.items...)
			} else {
				// refresh that thread lazily: drop cached replies so expand refetches
				delete(cm.expanded, target)
			}
		})
	}()
}

// pluginCommentsSection renders the comment list with reply expansion, paging
// and (when the plugin allows) a composer, under title; with no title the
// pane it sits in names it. Used inside the gallery side panel, the player
// drawer and the reader's comment pane (a reader plugin's book).
func (a *app) pluginCommentsSection(c *ui.Context, p *pluginApp, cm *pluginComments, title string) {
	prefix := "pl-" + p.id + "-cm"
	if cm == nil {
		return
	}
	if !cm.loaded && !cm.loading && cm.err == "" {
		a.pluginLoadComments(p, cm, true)
	}
	ui.Column(c.Key(prefix)).Gap(10).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			if title != "" {
				ui.Text(c, tl(title)).FontSize(13).FontWeight(700).TextColor(pal.strong)
			}
			if cm.loading && len(cm.items) == 0 {
				ui.Text(c, tl("载入中…")).FontSize(12).TextColor(pal.muted)
			}
		})

		if cm.err != "" && len(cm.items) == 0 {
			a.pluginErrorBanner(c, prefix, cm.err, func() { a.pluginLoadComments(p, cm, true) })
			return
		}
		if cm.loaded && len(cm.items) == 0 && cm.err == "" {
			ui.Text(c, tl("还没有评论，来抢沙发")).FontSize(12.5).TextColor(pal.muted)
		}

		for _, it := range cm.items {
			item := it
			a.pluginCommentRow(c, p, cm, item)
		}
		if cm.hasMore {
			btnLbl := "加载更多评论"
			if cm.loading {
				btnLbl = "载入中…"
			}
			if ui.Button(c.Key(prefix+"-more"), tl(btnLbl)).Disabled(cm.loading).Clicked() {
				a.pluginLoadComments(p, cm, false)
			}
		} else if len(cm.items) > 0 {
			ui.Text(c, tl("没有更多评论了")).FontSize(11.5).TextColor(pal.faint)
		}

		if _, ok := p.commentsPoster(); ok {
			a.pluginComposer(c, p, cm)
		}
	})
}

func (a *app) pluginCommentRow(c *ui.Context, p *pluginApp, cm *pluginComments, it plugin.CommentItem) {
	prefix := "pl-" + p.id + "-cm"
	ui.Column(c.Key(prefix + ":" + it.ID)).Gap(6).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			a.pluginAvatar(c, p, it.Avatar, it.Author, 30)
			ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					rawText(c, it.Author).FontSize(12.5).FontWeight(600).TextColor(pal.muted).SingleLine()
					if it.IsAuthor {
						ui.Text(c, tl("作者")).FontSize(10.5).FontWeight(600).TextColor(pal.accent)
					}
					if it.Pinned {
						ui.Text(c, tl("置顶")).FontSize(10.5).FontWeight(600).TextColor(pal.accent)
					}
				})
				rawText(c, it.Text).FontSize(13.5).LineHeight(1.45).TextColor(pal.text)
				a.pluginCommentImages(c, p, it)
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					meta := it.TimeText
					if it.Location != "" {
						if meta != "" {
							meta += " · "
						}
						meta += it.Location
					}
					if meta != "" {
						rawText(c, meta).FontSize(11).TextColor(pal.faint)
					}
					if it.LikeCount > 0 {
						ui.Text(c, tl(fmt.Sprintf("赞 %d", it.LikeCount))).FontSize(11).TextColor(pal.faint)
					}
					if _, ok := p.commentsPoster(); ok {
						rep := ui.ButtonBase(c.Key(prefix + "-rep:" + it.ID)).FocusRing(false).Label(tl("回复"))
						rep.Children(func() {
							ui.Text(c, tl("回复")).FontSize(11).FontWeight(600).TextColor(onOff(rep.Hovered(), pal.accent, pal.faint))
						})
						if rep.Clicked() {
							cm.replyTo = it.ID
							cm.replyName = it.Author
							cm.wantFocus = true
						}
					}
				})
				if it.ReplyCount > 0 {
					rs := cm.expanded[it.ID]
					a.pluginReplyBlock(c, p, cm, it, rs)
				}
			})
		})
		ui.Box(c).Height(1).Background(pal.hairline).Margin(4, 0, 0, 38)
	})
}

func (a *app) pluginReplyBlock(c *ui.Context, p *pluginApp, cm *pluginComments, root plugin.CommentItem, rs *pluginReplyState) {
	prefix := "pl-" + p.id + "-cm"
	if rs == nil {
		lbl := fmt.Sprintf("展开 %d 条回复", root.ReplyCount)
		btn := ui.ButtonBase(c.Key(prefix + "-exp:" + root.ID)).FocusRing(false).Label(tl(lbl))
		btn.Children(func() {
			ui.Text(c, tl(lbl)).FontSize(11.5).FontWeight(600).TextColor(pal.accent)
		})
		if btn.Clicked() {
			a.pluginLoadReplies(p, cm, root)
		}
		return
	}
	ui.Column(c.Key(prefix+"-reps:"+root.ID)).Gap(8).Margin(6, 0, 0, 0).Children(func() {
		for _, r := range rs.items {
			rep := r
			ui.Row(c.Key(prefix + "-rr:" + rep.ID)).Gap(6).AlignItems(ui.Start).Children(func() {
				a.pluginAvatar(c, p, rep.Avatar, rep.Author, 22)
				ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					name := rep.Author
					if rep.ReplyTo != "" {
						name += " 回复 " + rep.ReplyTo
					}
					rawText(c, name).FontSize(11.5).FontWeight(600).TextColor(pal.muted).SingleLine()
					rawText(c, rep.Text).FontSize(12.5).LineHeight(1.4).TextColor(pal.text)
					ui.Row(c).Gap(8).Children(func() {
						if rep.TimeText != "" {
							rawText(c, rep.TimeText).FontSize(10.5).TextColor(pal.faint)
						}
						if rep.LikeCount > 0 {
							ui.Text(c, tl(fmt.Sprintf("赞 %d", rep.LikeCount))).FontSize(10.5).TextColor(pal.faint)
						}
					})
				})
			})
		}
		if rs.loading {
			ui.Text(c, tl("载入回复中…")).FontSize(11.5).TextColor(pal.muted)
		} else if rs.err != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl("回复加载失败")).FontSize(11.5).TextColor(pal.faint)
				if ui.Button(c.Key(prefix+"-repretry:"+root.ID), tl("重试")).Clicked() {
					a.pluginLoadReplies(p, cm, root)
				}
			})
		} else if rs.hasMore {
			btn := ui.ButtonBase(c.Key(prefix + "-expmore:" + root.ID)).FocusRing(false).Label(tl("继续展开回复"))
			btn.Children(func() {
				ui.Text(c, tl("继续展开回复")).FontSize(11.5).FontWeight(600).TextColor(pal.accent)
			})
			if btn.Clicked() {
				a.pluginLoadReplies(p, cm, root)
			}
		}
	})
}

func (a *app) pluginAvatar(c *ui.Context, p *pluginApp, avatarURL, author string, size float32) {
	key := "@cmav:" + avatarURL
	box := ui.Box(c.Key("cmav:"+avatarURL+":"+author)).Size(size, size).Radius(size / 2).Clip().Background(pal.pillBg).Center()
	box.Children(func() {
		if avatarURL != "" {
			if bmp := p.img.getKeyed(key, avatarURL, 96); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Bottom(0).Left(0).Right(0).Fit(ui.Cover).PassThrough()
				return
			}
		}
		r := []rune(author)
		initial := "?"
		if len(r) > 0 {
			initial = string(r[0])
		}
		rawText(c, initial).FontSize(size * 0.44).FontWeight(700).TextColor(pal.muted)
	})
}

func (a *app) pluginCommentImages(c *ui.Context, p *pluginApp, it plugin.CommentItem) {
	if len(it.Images) == 0 {
		return
	}
	ui.Row(c.Key("cmimg:" + it.ID)).Gap(6).Wrap().Children(func() {
		for i, u := range it.Images {
			key := fmt.Sprintf("@cmimg:%s:%d", it.ID, i)
			box := ui.Box(c.Key(key)).Size(72, 72).Radius(8).Clip().Background(pal.well).Center()
			box.Children(func() {
				if bmp := p.img.getKeyed(key, u, 200); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Bottom(0).Left(0).Right(0).Fit(ui.Cover).PassThrough()
				}
			})
		}
	})
}

func (a *app) pluginComposer(c *ui.Context, p *pluginApp, cm *pluginComments) {
	prefix := "pl-" + p.id + "-cm"
	ui.Column(c.Key(prefix+"-composer")).Gap(5).Margin(6, 0, 0, 0).Children(func() {
		ui.Box(c).Height(1).Background(pal.hairline)
		if cm.replyTo != "" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl("回复 @"+cm.replyName)).FontSize(11).FontWeight(600).TextColor(pal.accent).Grow(1)
				if iconButton(c.Key(prefix+"-rep-cancel"), iconClose, 11, pal.muted, "取消回复").Clicked() {
					cm.replyTo = ""
					cm.replyName = ""
				}
			})
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ph := "发一条友善的评论…"
			if cm.replyTo != "" {
				ph = "写下回复内容…"
			}
			in := ui.TextInput(c.Key(prefix+"-input"), &cm.draft).Bind(&cm.inputBox).Grow(1).Height(34).
				Placeholder(tl(ph)).FontSize(13).Label(tl("评论输入框"))
			if cm.wantFocus {
				in.Focus()
				cm.wantFocus = false
			}
			if in.Submitted() {
				a.pluginPostComment(p, cm)
			}
			if ui.Button(c.Key(prefix+"-send"), tl(onOff(cm.sending, "…", "发布"))).
				Disabled(cm.sending || strings.TrimSpace(cm.draft) == "").Clicked() {
				a.pluginPostComment(p, cm)
			}
		})
		if cm.postErr != "" {
			ui.Text(c, tl("发布失败："+cm.postErr)).FontSize(11.5).TextColor(pal.danger)
		}
	})
}
