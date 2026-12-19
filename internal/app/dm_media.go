package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"

	"douyin/internal/dy"
	"douyin/internal/media"
)

type dmItem struct {
	file    *dy.DMAttachment
	thumb   *ui.Bitmap
	sticker string
}
type dmStickerPage struct {
	accountGen              int
	items                   []dy.DMSticker
	loading, failed, loaded bool
	next                    int64
	auto                    autoPager
}

func (a *app) savedStickers() *dmStickerPage {
	if a.favoriteStickers == nil || a.favoriteStickers.accountGen != a.acctGen {
		a.favoriteStickers = &dmStickerPage{accountGen: a.acctGen}
	}
	return a.favoriteStickers
}

func (a *app) loadDMStickers(page *dmStickerPage, tab dy.StickerTab) {
	if page.loading {
		return
	}
	client, cursor := a.c, page.next
	if client == nil {
		page.failed = true
		return
	}
	page.loading, page.failed = true, false
	go func() {
		items, next, err := client.DMStickers(tab, cursor)
		a.post(func() {
			page.loading, page.failed = false, err != nil
			if err == nil {
				page.items = append(page.items, items...)
				page.loaded = true
				page.next = next
			}
		})
	}()
}

func (a *app) dmEmojiPicker(c *ui.Context, d *dms, id string, wrap, smile, input ui.Element) {
	ui.PopoverBase(c.Key("dm-emoji-panel"), smile, &d.emojiOpen, func(panel ui.Element) {
		panel.AttachTo(wrap, ui.AnchorTop, ui.AnchorBottom).Margin(8, 0, 8, 0).Width(336).Height(248).Padding(10).Radius(12).Gap(6).
			Background(pal.raised).Border(1, pal.hover).Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.16)).Label(tl("抖音表情"))
		ui.Row(c).Gap(4).Children(func() {
			for i, label := range []string{"表情", "互动表情", "收藏", "GIF"} {
				tab := dy.StickerTab(i)
				b := ui.ButtonBase(c.Key(i)).Grow(1).Height(28).Radius(7).Center().Label(tl(label))
				if d.tab == tab || b.Hovered() {
					b.Background(pal.hover)
				}
				b.Children(func() {
					ui.Text(c, tl(label)).FontSize(12.5).FontWeight(600).TextColor(onOff(d.tab == tab, pal.accent, pal.muted))
				})
				if b.Clicked() {
					d.tab = tab
				}
			}
		})
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			if d.tab == 0 {
				a.douyinEmojiGrid(c, func(name string) {
					text := []rune(d.draft)
					start, end := input.TextSelection()
					start, end = min(start, len(text)), min(end, len(text))
					d.draft = string(text[:start]) + name + string(text[end:])
					d.caret = start + utf8.RuneCountInString(name) + 1
					d.emojiOpen, d.sendError = false, ""
					c.Invalidate()
				})
				return
			}
			page := &d.stickers[d.tab]
			if d.tab == dy.Favorites {
				page = a.savedStickers()
			}
			a.stickerGrid(c, page, d.tab, func(item dy.DMSticker) {
				d.addDMItems(id, []dmItem{{file: item.Attachment(), sticker: item.Preview()}})
				d.emojiOpen = false
			})
		})
	})
}

func (a *app) stickerGrid(c *ui.Context, page *dmStickerPage, tab dy.StickerTab, pick func(dy.DMSticker)) {
	if !page.loaded && !page.failed {
		a.loadDMStickers(page, tab)
	}
	ui.Scroll(c.Key(tab)).Fill().Gap(4).Children(func() {
		for row := 0; row*5 < len(page.items); row++ {
			items := page.items[row*5 : min(row*5+5, len(page.items))]
			ui.Row(c.Key(row)).Gap(4).Children(func() {
				for i, item := range items {
					label := item.Name
					if label == "" {
						label = fmt.Sprintf("%s %d", tl("表情包"), row*5+i+1)
					}
					b := ui.ButtonBase(c.Key(i)).Size(59, 59).Radius(7).Center().Label(rawStr(label))
					if b.Hovered() {
						b.Background(pal.hover)
					}
					b.Children(func() {
						u := item.Preview()
						bmp := a.img.getSized(u, commentPicEdge)
						if bmp != nil {
							ui.Image(c, bmp).Size(52, 52).Fit(ui.Contain)
						} else {
							ui.Text(c, rawStr(label)).FontSize(11).TextColor(pal.muted).MaxLines(2)
						}
					})
					if b.Clicked() {
						pick(item)
						c.Invalidate()
					}
				}
			})
		}
		foot := ui.Row(c.Key("foot")).Justify(ui.Center).Gap(6).Padding(8).Children(func() {
			switch {
			case page.loading:
				ui.Spinner(c).TextColor(pal.accent)
			case page.failed:
				ui.Text(c, tl("暂时加载不到表情")).FontSize(12).TextColor(pal.muted)
				if ui.Button(c, tl("重试")).Clicked() {
					a.loadDMStickers(page, tab)
				}
			case page.next != 0:
				if ui.Button(c, tl("加载更多")).Clicked() {
					a.loadDMStickers(page, tab)
				}
			case len(page.items) == 0:
				ui.Text(c, tl("还没有收藏表情包")).FontSize(12).TextColor(pal.muted)
			}
		})
		page.auto.load(c, foot, len(page.items), page.next != 0 && !page.loading && !page.failed, func() { a.loadDMStickers(page, tab) })
	})
}

const dmBatchLimit = 9

func (d *dms) addDMItems(id string, items []dmItem) {
	if d.sending || d.open < 0 || d.chats[d.open].ID != id {
		return
	}
	if len(d.pending[id])+len(items) > dmBatchLimit {
		d.sendError = "一次最多发送 9 个附件"
		return
	}
	if d.pending == nil {
		d.pending = make(map[string][]dmItem)
	}
	d.pending[id] = append(d.pending[id], items...)
	d.sendError = ""
}

// The picker, a drop and a clipboard image all stage local previews. Only
// the Send action can hand a staged item to the uploader.
func (a *app) prepareDMFiles(d *dms, ch dy.Chat, paths []string, clipboard []byte) {
	if d.sending || d.preparing {
		return
	}
	if err := ch.FilePermission(); err != nil {
		d.sendError = err.Error()
		return
	}
	d.preparing = true
	d.sendError = ""
	win, remaining := a.win, dmBatchLimit-len(d.pending[ch.ID])
	go func() {
		var items []dmItem
		var err error
		if clipboard != nil {
			paths = []string{""}
		} else if paths == nil {
			paths, err = mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: tl("图片、视频和文件"), Multiple: true})
		}
		if len(paths) > remaining {
			err = errors.New("一次最多发送 9 个附件")
		}
		for _, path := range paths {
			if err != nil {
				break
			}
			var item dmItem
			item, err = prepareDMItem(path, clipboard)
			if err == nil {
				items = append(items, item)
			}
		}
		a.post(func() {
			d.preparing = false
			if a.dms != d || d.open < 0 || d.chats[d.open].ID != ch.ID {
				return
			}
			if err != nil {
				d.sendError = err.Error()
				return
			}
			if len(items) > 0 {
				d.addDMItems(ch.ID, items)
			}
		})
	}()
}

func prepareDMItem(path string, clipboard []byte) (dmItem, error) {
	f, err := dy.DMFile(path, clipboard)
	if err != nil {
		return dmItem{}, err
	}
	item := dmItem{file: f}
	switch {
	case f.IsImage():
		var src image.Image
		if path == "" {
			src, _, err = image.Decode(bytes.NewReader(clipboard))
		} else {
			rd, e := os.Open(path)
			if e != nil {
				return dmItem{}, errors.New("无法读取文件")
			}
			defer rd.Close()
			cfg, _, e := image.DecodeConfig(rd)
			if e != nil || cfg.Width > commentMaxImgEdge || cfg.Height > commentMaxImgEdge {
				return dmItem{}, errors.New("无法预览这张图片")
			}
			if _, err = rd.Seek(0, 0); err == nil {
				src, _, err = image.Decode(rd)
			}
		}
		if err != nil {
			return dmItem{}, errors.New("无法预览这张图片")
		}
		item.thumb = dmThumbnail(src)
	case f.IsVideo():
		if runtime.GOOS == "linux" {
			// Linux's streaming decoder has no offline frame reader.
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			poster, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-protocol_whitelist", "file", "-f", "mov", "-i", "file:"+path,
				"-frames:v", "1", "-vf", "scale=1280:1280:force_original_aspect_ratio=decrease", "-c:v", "mjpeg", "-f", "image2pipe", "pipe:1").Output()
			if errors.Is(err, exec.ErrNotFound) {
				return dmItem{}, errors.New("Linux 发送视频需要安装 FFmpeg")
			}
			img, decodeErr := jpeg.Decode(bytes.NewReader(poster))
			if err != nil || decodeErr != nil {
				return dmItem{}, errors.New("无法读取视频封面")
			}
			f.Preview, item.thumb = poster, dmThumbnail(img)
			return item, nil
		}
		file, e := media.Open(path)
		if e != nil {
			return dmItem{}, errors.New("无法读取视频封面")
		}
		defer file.Close()
		v, e := file.Video()
		if e != nil {
			return dmItem{}, errors.New("无法读取视频封面")
		}
		defer v.Close()
		frame, e := v.Next()
		if e != nil || frame.Image == nil {
			return dmItem{}, errors.New("无法读取视频封面")
		}
		var buf bytes.Buffer
		if err = jpeg.Encode(&buf, frame.Image, nil); err != nil {
			return dmItem{}, err
		}
		f.Preview = buf.Bytes()
		item.thumb = dmThumbnail(frame.Image)
	}
	return item, nil
}

func dmThumbnail(src image.Image) *ui.Bitmap {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	edge := max(w, h, commentPreviewEdge)
	dst := image.NewRGBA(image.Rect(0, 0, max(1, w*commentPreviewEdge/edge), max(1, h*commentPreviewEdge/edge)))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	return ui.NewBitmap(dst)
}

func (a *app) dmPending(c *ui.Context, d *dms, id string) {
	items := d.pending[id]
	if len(items) == 0 {
		return
	}
	ui.Scroll(c.Key("pending:" + id)).Height(float32(min(3, len(items)) * 48)).Children(func() {
		for i, item := range items {
			ui.Row(c.Key(item.file)).Height(48).AlignItems(ui.Center).PaddingX(6).Gap(8).Children(func() {
				ui.Box(c).Size(38, 38).Clip().Radius(6).Center().Background(pal.hover).Children(func() {
					if item.sticker != "" {
						bmp, player := a.img.getMotion(item.sticker, item.sticker, commentPicEdge)
						if player != nil {
							ui.Video(c, player).Size(36, 36)
						} else if bmp != nil {
							ui.Image(c, bmp).Size(36, 36).Fit(ui.Contain)
						} else {
							ui.Icon(c, iconSmile).Size(18, 18).TextColor(pal.muted)
						}
					} else if item.thumb != nil {
						ui.Image(c, item.thumb).Size(38, 38).Fit(ui.Contain)
					} else {
						ui.Icon(c, iconFolder).Size(18, 18).TextColor(pal.muted)
					}
				})
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, rawStr(item.file.Name)).SingleLine().FontSize(12.5).TextColor(pal.text)
					if item.file.Size > 0 {
						ui.Text(c, tl(tvHumanSize(item.file.Size))).FontSize(11).TextColor(pal.muted)
					}
				})
				if d.sending && d.sendChat == id && i == 0 {
					ui.Text(c, fmt.Sprintf("%d%%", d.progress)).FontSize(12).TextColor(pal.accent)
				} else if iconButton(c.Key("remove"), iconClose, 14, pal.muted, "移除附件").Disabled(d.sending).Clicked() {
					d.pending[id] = slices.Delete(slices.Clone(items), i, i+1)
					d.sendError = ""
					c.Invalidate()
				}
			})
		}
	})
}
