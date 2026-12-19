package app

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
)

type biliPostState struct {
	scroll  ui.ScrollState
	panel   biliCommentPanel
	article ui.ListState
	body    bili.PostBody
}

func newBiliPostPanel(v bili.Video) biliCommentPanel {
	f := newBiliCommentFeed(v.Dynamic.CommentOID)
	f.commentType = v.Dynamic.CommentType
	return biliCommentPanel{biliCommentComposer: &biliCommentComposer{}, comments: f, ownerMID: v.Owner.MID}
}

func (b *biliApp) hasCommentPanel(panel biliCommentPanel) bool {
	if panel.player != nil {
		return b.ownsPlayer(panel.player) && panel.player.comments == panel.comments
	}
	for _, page := range b.stack {
		if page.post != nil && page.post.panel.comments == panel.comments {
			return true
		}
	}
	return false
}

func (a *app) biliOpenDynamicPost(v bili.Video) {
	b := a.bili
	post := &biliPostState{panel: newBiliPostPanel(v)}
	b.stack = append(b.stack, &biliPage{kind: biliPageDynamic, title: "动态详情", video: v, post: post})
	a.biliLoadComments(post.panel.comments, false)
	svc, ok := b.svc.(bili.PostBodyService)
	ref := v.Dynamic.BodyRef
	if !ok || ref == (bili.PostRef{}) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		defer cancel()
		body, err := svc.PostBody(ctx, ref)
		if err != nil {
			return
		}
		a.post(func() {
			if a.bili == b && b.hasCommentPanel(post.panel) {
				post.body = body
			}
		})
	}()
}

func (a *app) biliDynamicPostView(c *ui.Context, b *biliApp, page *biliPage) {
	v, state := page.video, page.post
	p := v.Dynamic
	winW, _ := a.roomSize(c)
	inset, pad := biliPageInset(winW), float32(20)
	if winW < 900 {
		inset, pad = 8, 12
	}
	avail := winW - a.pageLeft() - 2*inset
	right := min(float32(440), max(float32(298), avail*0.37), avail*0.52)
	ui.Row(c.Key("bili-post:"+p.ID)).Grow(1).MinHeight(0).Padding(10, inset, 14, inset).Gap(12).AlignItems(ui.Stretch).Children(func() {
		header := func() {
			when := v.PubText
			if !v.PubDate.IsZero() {
				when = v.PubDate.Local().Format("2006-01-02 15:04")
			}
			a.biliPostAuthor(c, b, v.Owner, when)
			if topic := strings.Trim(p.Topic, "# "); topic != "" {
				ui.Text(c, rawStr("#"+topic+"#")).FontSize(14).FontWeight(600).TextColor(pal.accent).Selectable()
			}
		}
		if len(state.body.Blocks) > 0 {
			ui.Column(c.Key("post-article")).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Radius(10).Background(pal.raised).Children(func() {
				ui.List(c.Key("article"), &state.article, 1+len(state.body.Blocks), func(row int) {
					ui.Column(c.Key(row)).Padding(7, pad).AlignItems(ui.Stretch).Gap(12).Children(func() {
						if row == 0 {
							header()
							title := p.Title
							if p.Kind == "forward" {
								a.biliPostText(c, b, "", p.ForwardText, nil)
								ui.Column(c.Key("original")).Children(func() { a.biliPostAuthor(c, b, p.OrigAuthor, "") })
								title = p.OrigTitle
							}
							a.biliPostText(c, b, biliFirstNonEmpty(state.body.Title, title), "", nil)
							return
						}
						a.biliArticleBlock(c, b, state.body, row-1)
					})
				}).Grow(1)
			})
		} else {
			ui.Scroll(c.Key("post-body")).Grow(1).Basis(0).MinWidth(0).TrackScroll(&state.scroll).AlignItems(ui.Stretch).
				Padding(pad).Gap(14).Radius(10).Background(pal.raised).Children(func() {
				header()
				caption := biliFirstNonEmpty(p.ForwardText, p.Text)
				var segs []bili.CommentSegment
				if p.Kind != "forward" {
					segs = p.TextSegments
				}
				a.biliPostText(c, b, p.Title, caption, segs)
				a.biliPostPictures(c, b, p.Pictures)
				if p.Kind == "forward" && (p.OrigBVID != "" || p.OrigText != "" || p.OrigTitle != "" || len(p.OrigPictures) > 0) {
					ui.Column(c.Key("post-original")).Padding(12).Gap(10).Radius(8).Background(pal.well).Children(func() {
						a.biliPostAuthor(c, b, p.OrigAuthor, "")
						if p.OrigBVID != "" {
							a.biliPostVideo(c, b, p)
						} else {
							a.biliPostText(c, b, p.OrigTitle, p.OrigText, nil)
							a.biliPostPictures(c, b, p.OrigPictures)
						}
					})
				}
			})
		}
		ui.Column(c.Key("post-comments")).Width(right).MinHeight(0).Radius(10).Background(pal.raised).Children(func() {
			ui.Row(c).Height(42).PaddingX(16).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl("评论")).FontSize(16).FontWeight(600).TextColor(pal.strong)
				ui.Spacer(c)
				if v.Link != "" {
					btn := ui.ButtonBase(c.Key("post-browser")).Height(28).Center().FocusRing(false).Label(tl("浏览器打开"))
					btn.Children(func() {
						ui.Text(c, tl("浏览器打开")).FontSize(12).TextColor(onOff(btn.Hovered(), pal.accent, pal.muted)).SingleLine()
					})
					if btn.Clicked() {
						c.OpenURL(v.Link)
					}
				}
			})
			if f := state.panel.comments; f.oid <= 0 || f.commentType <= 0 {
				ui.Text(c, tl("动态评论暂不可用")).Margin(10, 16).FontSize(13).TextColor(pal.muted)
				return
			}
			a.biliCommentsDrawerBody(c, b, state.panel)
		})
	})
}

func (a *app) biliArticleBlock(c *ui.Context, b *biliApp, body bili.PostBody, index int) {
	block := body.Blocks[index]
	if block.Kind == "image" {
		i := block.ImageIndex
		bmp := b.img.getReadable(body.Images[i])
		ratio := block.Ratio
		if ratio <= 0 && bmp != nil {
			w, h := bmp.Size()
			if h > 0 {
				ratio = float32(w) / float32(h)
			}
		}
		if ratio <= 0 {
			ratio = 1
		}
		btn := ui.ButtonBase(c.Key("inline")).AspectRatio(ratio).Radius(6).Clip().Background(pal.well).Label(fmt.Sprintf("%s %d", tl("查看原图"), i+1))
		btn.Children(func() {
			if bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain)
			}
		})
		if btn.Clicked() {
			a.biliViewPostImage(b, body.Images, i)
		}
		return
	}
	var text strings.Builder
	segments := make([]bili.CommentSegment, 0, len(block.Runs))
	for _, run := range block.Runs {
		text.WriteString(run.Text)
		kind := bili.SegmentText
		if run.EmoteURL != "" {
			kind = bili.SegmentEmote
		} else if run.URL != "" {
			kind = bili.SegmentURL
		}
		segments = append(segments, bili.CommentSegment{Kind: kind, Text: run.Text, URL: biliFirstNonEmpty(run.EmoteURL, run.URL)})
	}
	paragraph := a.biliCommentRuns(c, b, bili.Comment{RPID: int64(index), Content: text.String(), Segments: segments}, onOff(block.Kind == "heading", float32(18), float32(15)), 0).LineHeight(1.65)
	switch block.Kind {
	case "heading":
		paragraph.FontWeight(700).TextColor(pal.strong)
	case "quote":
		paragraph.Padding(12).Radius(6).Background(pal.well).TextColor(pal.muted)
	}
}

func (a *app) biliPostVideo(c *ui.Context, b *biliApp, p *bili.DynamicPost) {
	title := biliFirstNonEmpty(p.OrigTitle, p.OrigBVID)
	btn := ui.ButtonBase(c.Key("post-video")).Column().AlignItems(ui.Stretch).Justify(ui.Start).Gap(8).FocusRing(false).Label(rawStr(title))
	btn.Children(func() {
		ui.Box(c).AspectRatio(16.0 / 9).Radius(6).Clip().Background(pal.bg).Center().Children(func() {
			if bmp := b.img.getSized(bili.ResizeImageURL(p.OrigCover, 960, 540), 960); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
			}
			ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
				ui.Box(c).Size(42, 42).Radius(21).Center().Background(ui.RGBA(0, 0, 0, 0.5)).Children(func() {
					ui.Icon(c, iconPlay).Size(18, 18).TextColor(white)
				})
			})
		})
		ui.Text(c, rawStr(title)).FontSize(15).FontWeight(600).TextColor(onOff(btn.Hovered(), pal.accent, pal.strong))
	})
	if btn.Clicked() {
		a.biliOpenVideo(bili.Video{BVID: p.OrigBVID, Title: title, Cover: p.OrigCover, Owner: p.OrigAuthor})
	}
}

func (a *app) biliPostAuthor(c *ui.Context, b *biliApp, author bili.Author, when string) {
	name := biliFirstNonEmpty(author.Name, tl("UP主"))
	btn := ui.ButtonBase(c.Key("post-author")).Row().Gap(10).AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(rawStr(name))
	btn.Children(func() {
		a.biliAvatar(c, b, author.Avatar, name, 38)
		ui.Column(c).Gap(3).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, rawStr(name)).FontSize(15).FontWeight(600).TextColor(onOff(btn.Hovered(), pal.accent, pal.strong)).SingleLine()
			if when != "" {
				ui.Text(c, tl(when)).FontSize(12).TextColor(pal.muted).SingleLine()
			}
		})
	})
	if btn.Clicked() {
		a.biliOpenSpace(author.MID, author.Name, author.Avatar)
	}
}

func (a *app) biliPostText(c *ui.Context, b *biliApp, title, text string, segs []bili.CommentSegment) {
	if title != "" {
		ui.Text(c, rawStr(title)).FontSize(19).FontWeight(700).LineHeight(1.4).TextColor(pal.strong).Selectable()
	}
	if text == "" || text == title {
		return
	}
	if biliDynamicHasEmote(segs) {
		spans, pics := biliEmoteSpans(b, segs, 15)
		ui.RichText(c, spans...).FontSize(15).LineHeight(1.65).TextColor(pal.text).Label(rawStr(text)).DrawObjects(pics.draw).Selectable()
		return
	}
	ui.Text(c, rawStr(text)).FontSize(15).LineHeight(1.65).TextColor(pal.text).Selectable()
}

func biliDynamicHasEmote(segs []bili.CommentSegment) bool {
	for _, s := range segs {
		if s.Kind == bili.SegmentEmote {
			return true
		}
	}
	return false
}

func biliEmoteSpans(b *biliApp, segs []bili.CommentSegment, size float32) ([]ui.Span, emojiPics) {
	pics := emojiPics{}
	offset := 0
	spans := make([]ui.Span, 0, len(segs))
	for _, s := range segs {
		if s.Kind == bili.SegmentEmote {
			if b != nil && b.img != nil {
				pics[offset] = b.img.getSizedSoft(s.URL, emojiEdge)
			}
			spans = append(spans, ui.Span{Text: "\uFFFC", ObjectWidth: size * 1.4, ObjectHeight: size * 1.4, ObjectDescent: size * 0.3})
			offset++
			continue
		}
		spans = append(spans, ui.Span{Text: s.Text, Size: size})
		offset += utf8.RuneCountInString(s.Text)
	}
	return spans, pics
}

func (a *app) biliDynamicEmoteText(c *ui.Context, b *biliApp, segs []bili.CommentSegment, size float32, lines int) ui.Element {
	spans, pics := biliEmoteSpans(b, segs, size)
	var label strings.Builder
	for _, s := range segs {
		label.WriteString(s.Text)
	}
	// Not Selectable: this is drawn inside a card's cover button, and a
	// selectable text would swallow the click that opens the post.
	rt := ui.RichText(c, spans...).FontSize(size).Label(rawStr(label.String())).DrawObjects(pics.draw).PassThrough()
	if lines > 0 {
		rt.MaxLines(lines)
	}
	return rt
}

func (a *app) biliViewPostImage(b *biliApp, urls []string, i int) {
	pics := make([]dy.CommentPic, len(urls))
	for j, url := range urls {
		pics[j].Origin = url
	}
	a.openPicViewer(b.img, pics, i)
	a.picViewer.label = "查看原图"
	a.picViewer.saveTitle = "保存图片"
	a.picViewer.saveBase = "photo"
	a.picViewer.readable = true
}

// biliPostThumbEdge is how many pixels a side of a post's square picture
// asks the CDN for in a row of cols: the cell's width in a post about 1000
// points wide, on a 2x display.
func biliPostThumbEdge(cols int) int {
	return onOff(cols <= 2, 1000, 720)
}

func (a *app) biliPostPictures(c *ui.Context, b *biliApp, urls []string) {
	if len(urls) == 0 {
		return
	}
	cols := min(len(urls), 3)
	if len(urls) == 4 {
		cols = 2
	}
	ui.Column(c.Key("post-pics")).Gap(6).Children(func() {
		for start := 0; start < len(urls); start += cols {
			ui.Row(c.Key(start)).Gap(6).Children(func() {
				for i := start; i < start+cols; i++ {
					if i >= len(urls) {
						ui.Box(c).Grow(1).Basis(0)
						continue
					}
					u := urls[i]
					ratio := float32(1)
					var bmp *ui.Bitmap
					if cols == 1 {
						bmp = b.img.getReadable(u)
						if bmp != nil {
							w, h := bmp.Size()
							if w > 0 && h > 0 {
								ratio = float32(w) / float32(h)
							}
						}
					} else {
						edge := biliPostThumbEdge(cols)
						bmp = b.img.getSized(bili.ResizeImageURL(u, edge, edge), edge)
					}
					btn := ui.ButtonBase(c.Key(i)).Grow(1).Basis(0).MinWidth(0).AspectRatio(ratio).Radius(7).Clip().Background(pal.well).FocusRing(false).Label(fmt.Sprintf("%s %d", tl("查看原图"), i+1))
					btn.Children(func() {
						if bmp != nil {
							ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
						}
					})
					if btn.Clicked() {
						a.biliViewPostImage(b, urls, i)
					}
				}
			})
		}
	})
}
