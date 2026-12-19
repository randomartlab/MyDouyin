package app

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/plugin"
)

// plugin_people.go is people on a waterfall plugin (MyXHS), as on
// xiaohongshu.com: an author, a commenter or an @mention opens their page,
// its head (Profiler: who they are, their counts, 关注) over their notes
// (the BrowseCatalog list plugin.UserList); and texts, a note's or a
// comment's, show their emojis as pictures, their #topics searching and
// their @mentions opening those people's pages.

// pluginUserPage is the head of someone's page.
type pluginUserPage struct {
	who     plugin.NoteUser
	prof    *plugin.UserProfile
	loading bool
	err     string
}

// pluginOpenUser opens u's page over the page showing, so 返回 comes back
// to it.
func (a *app) pluginOpenUser(p *pluginApp, u plugin.NoteUser) {
	if p == nil || strings.TrimSpace(u.ID) == "" {
		return
	}
	if top := p.top(); top != nil && top.user != nil && top.user.who.ID == u.ID {
		return // already there
	}
	pg := &pluginPage{kind: pluginPageSearch, title: u.Name, list: plugin.UserList(u), search: newPluginCardList(), user: &pluginUserPage{who: u}}
	p.push(pg)
	a.pluginLoadSearchPage(p, pg, false)
	a.pluginLoadUserProfile(p, pg.user)
}

func (a *app) pluginLoadUserProfile(p *pluginApp, up *pluginUserPage) {
	pr, ok := p.inst.(plugin.Profiler)
	if !ok || up.loading {
		return
	}
	up.loading, up.err = true, ""
	id := up.who.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
		prof, err := pr.UserProfile(ctx, id)
		cancel()
		a.post(func() {
			if !a.pluginAlive(p) {
				return
			}
			up.loading = false
			if err != nil {
				up.err = err.Error()
				return
			}
			up.prof = &prof
		})
	}()
}

// pluginUserView is someone's page: their head, then their notes as the
// waterfall.
func (a *app) pluginUserView(c *ui.Context, p *pluginApp, pg *pluginPage) {
	up, l := pg.user, pg.search
	inset, innerW := a.pluginWaterfallInner(c, p)
	prefix := "pl-" + p.id + "-user:" + up.who.ID
	a.pluginEnsureEmojis(p)
	a.registerBackToTopScroll(&l.scroll)
	ui.Scroll(c.Key(prefix+"-scroll")).Grow(1).Padding(8, inset+barGutter, 28, inset).Gap(22).TrackScroll(&l.scroll).Children(func() {
		a.pluginUserHead(c, p, prefix, up)
		ui.Column(c).Gap(6).Children(func() {
			ui.Text(c, tl("笔记")).FontSize(16).FontWeight(600).TextColor(pal.strong)
			ui.Box(c).Width(28).Height(2).Radius(1).Background(pal.accent)
		})
		a.pluginErrorBanner(c, prefix+":notes", onOff(pluginGuestRefused(p, l), "", l.err), func() { a.pluginLoadSearchPage(p, pg, false) })
		switch {
		case len(l.items) == 0 && (l.loading || !l.loaded && l.err == ""):
			ui.Text(c, tl("正在加载笔记…")).FontSize(13.5).TextColor(pal.muted).Padding(20, 0)
		case len(l.items) == 0 && l.loaded && l.err == "":
			ui.Text(c, tl("这里还没有笔记")).FontSize(13.5).TextColor(pal.muted).Padding(20, 0)
		case len(l.items) > 0:
			a.pluginWaterfall(c, p, prefix+"-grid", l, innerW)
		}
		a.pluginWaterfallFoot(c, p, prefix+":foot", l, func() { a.pluginLoadSearchPage(p, pg, true) })
	})
}

// pluginUserHead is the site's head of a page: the avatar, the name with
// 关注, 小红书号 and the place, the bio, and the counts.
func (a *app) pluginUserHead(c *ui.Context, p *pluginApp, key string, up *pluginUserPage) {
	prof := up.prof
	name, avatar := up.who.Name, ""
	if prof != nil {
		name, avatar = pluginFirstNonEmpty(prof.Name, name), prof.Avatar
	}
	ui.Row(c.Key(key+"-head")).Gap(36).Padding(12, 24, 4, 24).AlignItems(ui.Center).Children(func() {
		a.pluginAvatar(c, p, avatar, name, 120)
		ui.Column(c).Gap(10).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(16).AlignItems(ui.Center).Children(func() {
				rawText(c, name).FontSize(24).FontWeight(600).TextColor(pal.strong).SingleLine().Shrink(1).MinWidth(0)
				if prof != nil && p.hasCap(plugin.CapInteract) && prof.ID != p.authInfo.UserID {
					target := plugin.UserList(up.who)
					st := p.noteState(target, &plugin.NoteSocial{Following: prof.Following})
					following := st.social.Following
					label := onOff(following, "已关注", "关注")
					b := ui.ButtonBase(c.Key(key + "-follow")).Height(36).PaddingX(24).Radius(18).Center().FocusRing(false).Label(tl(label))
					b.Background(onOff(following, onOff(b.Hovered(), pal.hover, pal.well), onOff(b.Hovered(), pal.accent.Alpha(0.88), pal.accent)))
					b.Children(func() {
						ui.Text(c, tl(label)).FontSize(15).FontWeight(600).TextColor(onOff(following, pal.muted, white))
					})
					if b.Clicked() {
						a.pluginInteract(p, st, target, plugin.InteractFollow)
					}
				}
			})
			switch {
			case prof == nil && up.err != "":
				a.pluginErrorBanner(c, key+":prof", up.err, func() { a.pluginLoadUserProfile(p, up) })
			case prof == nil:
				ui.Text(c, tl("载入中…")).FontSize(13).TextColor(pal.muted)
			default:
				var meta []string
				if prof.RedID != "" {
					meta = append(meta, tl("小红书号：")+prof.RedID)
				}
				if prof.Location != "" {
					meta = append(meta, tl("IP属地：")+prof.Location)
				}
				if len(meta) > 0 {
					rawText(c, strings.Join(meta, "    ")).FontSize(13).TextColor(pal.faint)
				}
				if prof.Desc != "" {
					rawText(c, prof.Desc).FontSize(14.5).LineHeight(1.55).TextColor(pal.text).Selectable()
				}
				ui.Row(c).Gap(22).AlignItems(ui.Center).Children(func() {
					for _, n := range []struct {
						n     int64
						label string
					}{{prof.Follows, "关注"}, {prof.Fans, "粉丝"}, {prof.Liked, "获赞与收藏"}} {
						ui.Row(c).Gap(5).AlignItems(ui.End).Children(func() {
							rawText(c, fqFormatCompactCount(n.n)).FontSize(15).FontWeight(600).TextColor(pal.strong)
							ui.Text(c, tl(n.label)).FontSize(13.5).TextColor(pal.muted)
						})
					}
				})
			}
		})
	})
}

// pluginPersonButton is u's avatar or name, which opens their page; draw
// lays it out inside.
func (a *app) pluginPersonButton(c *ui.Context, p *pluginApp, key string, u plugin.NoteUser, draw func(hovered bool)) {
	if strings.TrimSpace(u.ID) == "" {
		draw(false)
		return
	}
	b := ui.ButtonBase(c.Key(key)).Row().Gap(12).AlignItems(ui.Center).Justify(ui.Start).
		Shrink(1).MinWidth(0).FocusRing(false).Label(rawStr(u.Name))
	hovered := b.Hovered()
	b.Children(func() { draw(hovered) })
	if b.Clicked() {
		a.pluginOpenUser(p, u)
	}
}

// A noteSeg is a run of a note's or a comment's text: words, an emoji
// (its picture at url), a topic or an @mention.
type noteSeg struct {
	kind noteSegKind
	text string
	url  string
	user plugin.NoteUser
}

type noteSegKind uint8

const (
	noteSegText noteSegKind = iota
	noteSegEmoji
	noteSegTopic
	noteSegAt
)

// noteSegs splits text as the site marks it up: "#旅行[话题]#" a topic,
// "[微笑R]" an emoji the plugin has a picture of, "@name" one of at.
func (p *pluginApp) noteSegs(text string, at []plugin.NoteUser) []noteSeg {
	var out []noteSeg
	words := func(s string) {
		if s == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].kind == noteSegText {
			out[n-1].text += s
			return
		}
		out = append(out, noteSeg{kind: noteSegText, text: s})
	}
	emojis := func(s string) {
		last := 0
		for _, m := range pluginNoteEmojiRe.FindAllStringIndex(s, -1) {
			url := p.wf.emojis[s[m[0]:m[1]]]
			if url == "" {
				continue
			}
			words(s[last:m[0]])
			out = append(out, noteSeg{kind: noteSegEmoji, text: s[m[0]:m[1]], url: url})
			last = m[1]
		}
		words(s[last:])
	}
	mentions := func(s string) {
		for s != "" {
			i, who := -1, plugin.NoteUser{}
			for _, u := range at {
				if u.Name == "" {
					continue
				}
				if j := strings.Index(s, "@"+u.Name); j >= 0 && (i < 0 || j < i || j == i && len(u.Name) > len(who.Name)) {
					i, who = j, u
				}
			}
			if i < 0 {
				emojis(s)
				return
			}
			emojis(s[:i])
			out = append(out, noteSeg{kind: noteSegAt, text: "@" + who.Name, user: who})
			s = s[i+1+len(who.Name):]
		}
	}
	last := 0
	for _, m := range pluginNoteTopicRe.FindAllStringSubmatchIndex(text, -1) {
		mentions(text[last:m[0]])
		out = append(out, noteSeg{kind: noteSegTopic, text: "#" + text[m[2]:m[3]]})
		words(" ")
		last = m[1]
	}
	mentions(text[last:])
	return out
}

// noteText is how pluginNoteText lays a text out.
type noteText struct {
	size   float32
	weight int
	at     []plugin.NoteUser
	// links: topics and mentions are pressed (a title on a card is not,
	// the card is), and the text can be selected.
	links bool
}

// pluginNoteText is a note's or a comment's text as the site shows it: its
// emojis as pictures a little taller than the words, its topics and
// mentions in the link blue, a topic searching and a mention opening that
// person's page. Its label keeps the text as written.
func (a *app) pluginNoteText(c *ui.Context, p *pluginApp, key, text string, o noteText) ui.Element {
	segs := p.noteSegs(text, o.at)
	pics := emojiPics{}
	offset := 0
	var label strings.Builder
	for _, s := range segs {
		label.WriteString(s.text)
	}
	isLink := func(s noteSeg) bool { return o.links && (s.kind == noteSegTopic || s.kind == noteSegAt) }
	spans := func(run []noteSeg) []ui.Span {
		out := make([]ui.Span, 0, len(run))
		for _, s := range run {
			switch s.kind {
			case noteSegEmoji:
				if p.img != nil {
					pics[offset] = p.img.getSized(s.url, emojiEdge)
				}
				out = append(out, ui.Span{Text: "￼", ObjectWidth: o.size * 1.25, ObjectHeight: o.size * 1.25, ObjectDescent: o.size * 0.25})
				offset++
				continue
			case noteSegTopic, noteSegAt:
				out = append(out, ui.Span{Text: s.text, Size: o.size, Weight: o.weight, Color: pluginNoteLinkColor()})
			default:
				out = append(out, ui.Span{Text: s.text, Size: o.size, Weight: o.weight})
			}
			offset += utf8.RuneCountInString(s.text)
		}
		return out
	}
	head := 0
	for head < len(segs) && !isLink(segs[head]) {
		head++
	}
	el := ui.RichText(c, spans(segs[:head])...).FontSize(o.size).Label(rawStr(label.String())).DrawObjects(pics.draw)
	if o.links {
		el.Selectable()
	}
	if head == len(segs) {
		return el
	}
	el.Children(func() {
		for i := head; i < len(segs); {
			if s := segs[i]; isLink(s) {
				offset += utf8.RuneCountInString(s.text)
				link := ui.Link(c.Key(fmt.Sprintf("%s-link:%d", key, i)), rawStr(s.text), "").FontSize(o.size).DecorationColor(ui.Color{})
				if o.weight > 0 {
					link.FontWeight(o.weight)
				}
				link.TextColor(hoverLinkInk(pluginNoteLinkColor(), link.Hovered()))
				if link.Clicked() {
					if s.kind == noteSegAt {
						a.pluginOpenUser(p, s.user)
					} else {
						a.pluginSearchFor(p, strings.TrimPrefix(s.text, "#"))
					}
				}
				i++
				continue
			}
			j := i
			for j < len(segs) && !isLink(segs[j]) {
				j++
			}
			ui.RichText(c, spans(segs[i:j])...)
			i = j
		}
	})
	return el
}
