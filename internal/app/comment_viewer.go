package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// picViewer shows a comment's pictures in the app, in any mode: img is the
// cache of the mode they came from, which loads, copies and saves them.
type picViewer struct {
	open       bool
	img        *images
	pics       []dy.CommentPic
	idx        int
	zoom       float32
	panX, panY float32
	saving     bool
	collecting bool
	label      string // dialog label; defaults to "查看评论图片"
	saveTitle  string // OS save dialog title; defaults to "保存评论图片"
	saveBase   string // default save filename stem; defaults to "comment"
	fullEdge   int    // decode edge for full image; defaults to commentFullEdge
	readable   bool   // the full image as getReadable decodes it, for posts read at full width
	// topped: a long picture (picLong) was put with its top showing, as it
	// opens; the wheel scrolls it from there.
	topped bool
}

// picReadWidth is the widest a long picture opens, in points: a column
// read down, as a long post's on Bilibili's own viewer.
const picReadWidth = 900

// picLong reports whether a bw×bh picture is long for a stageW×stageH
// stage: fitted whole, it would be under 40% of the width it reads at.
func picLong(bw, bh, stageW, stageH float32) bool {
	return bw > 0 && bh > 0 && bw*stageH/bh < 0.4*min(stageW, picReadWidth)
}

func (a *app) openPicViewer(img *images, pics []dy.CommentPic, idx int) {
	a.picViewer.show(img, pics, idx)
}

func (v *picViewer) show(img *images, pics []dy.CommentPic, idx int) {
	if len(pics) == 0 || img == nil {
		return
	}
	if idx < 0 || idx >= len(pics) {
		idx = 0
	}
	*v = picViewer{open: true, img: img, pics: pics, idx: idx, zoom: 1, saving: v.saving}
}

func (a *app) collectCommentSticker(v *picViewer, pic dy.CommentPic) {
	if !a.signedIn {
		a.openActiveLogin()
		return
	}
	client, gen := a.c, a.acctGen
	if client == nil {
		a.toast = "无法添加此表情"
		return
	}
	v.collecting = true
	go func() {
		err := client.CollectCommentSticker(pic)
		a.post(func() {
			v.collecting = false
			if gen != a.acctGen {
				return
			}
			if err != nil {
				a.toast = err.Error()
				if errors.Is(err, dy.ErrNeedLogin) && a.mode == modeDouyin {
					a.openLogin()
				}
				return
			}
			a.favoriteStickers = nil
			a.toast = "已添加到表情"
		})
	}()
}

func (v *picViewer) step(delta int) {
	if len(v.pics) <= 1 {
		return
	}
	next := (v.idx + delta) % len(v.pics)
	if next < 0 {
		next += len(v.pics)
	}
	v.idx = next
	v.zoom, v.panX, v.panY, v.topped = 1, 0, 0, false
}

func (v *picViewer) setZoom(z float32) {
	if z < 0.5 {
		z = 0.5
	}
	if z > 3 {
		z = 3
	}
	v.zoom = z
}

func (a *app) picViewerDialog(c *ui.Context) {
	a.picViewerDialogFor(c, &a.picViewer, a.win, func(msg string) { a.toast = msg })
}

func (a *app) picViewerDialogFor(c *ui.Context, v *picViewer, parent *mygo.Window, setToast func(string)) {
	if !v.open || len(v.pics) == 0 || v.img == nil {
		v.open = false
		return
	}
	if v.idx < 0 || v.idx >= len(v.pics) {
		v.idx = 0
	}
	if v.zoom <= 0 {
		v.zoom = 1
	}
	pic := v.pics[v.idx]
	fullURL := pic.Full()
	var bmp *ui.Bitmap
	var player *ui.VideoPlayer // a GIF's or an animated WebP's frames, playing (#230)
	switch {
	case v.readable && fullURL != "":
		bmp = v.img.getReadable(fullURL)
	case v.fullEdge > 0 && fullURL != "":
		bmp = v.img.getKeyed("@full:"+fullURL, fullURL, v.fullEdge)
	default:
		bmp, player = v.img.getFull(fullURL)
	}
	if bmp == nil && pic.Thumb != "" {
		bmp, player = v.img.getMotion(pic.Thumb, pic.Thumb, commentPicEdge) // the list's, while the whole one loads
	}

	winW, winH := c.Size()
	if winW <= 0 {
		winW = 960
	}
	if winH <= 0 {
		winH = 680
	}
	stageW := max(float32(320), winW-140)
	stageH := max(float32(260), winH-150)

	ui.DialogBase(c.Key("comment-pic-viewer"), &v.open, func(back, panel ui.Element) {
		if panel.OverlayShortcut(0, ui.KeyLeft) {
			v.step(-1)
		}
		if panel.OverlayShortcut(0, ui.KeyRight) {
			v.step(1)
		}
		if panel.OverlayShortcut(0, ui.KeyEqual) {
			v.setZoom(v.zoom + 0.25)
		}
		if panel.OverlayShortcut(0, ui.KeyMinus) {
			v.setZoom(v.zoom - 0.25)
		}
		if panel.OverlayShortcut(0, ui.Key0) {
			v.zoom = 1
		}
		back.Background(ui.RGBA(0, 0, 0, 0.78))
		dialogLabel := v.label
		if dialogLabel == "" {
			dialogLabel = "查看评论图片"
		}
		panel.Gap(10).Padding(12, 16, 16, 16).Radius(14).Background(ui.RGBA(18, 20, 28, 0.94)).Label(tl(dialogLabel))

		ui.Row(c.Key("bar")).Gap(8).AlignItems(ui.Center).Children(func() {
			title := "图片预览"
			if len(v.pics) > 1 {
				title = fmt.Sprintf("%d / %d", v.idx+1, len(v.pics))
			}
			ui.Text(c, tl(title)).FontSize(13).FontWeight(600).TextColor(vid.text).Grow(1)

			toolBtn := func(key string, icon *ui.SVG, label string) bool {
				b := ui.ButtonBase(c.Key(key)).Size(28, 28).Radius(7).Center().FocusRing(false).Label(tl(label))
				if b.Hovered() {
					b.Background(ui.RGBA(255, 255, 255, 0.12))
				}
				b.Children(func() {
					ui.Icon(c, icon).Size(15, 15).TextColor(vid.text)
				})
				return b.Clicked()
			}
			if toolBtn("zoom-out", iconZoomOut, "缩小") {
				v.setZoom(v.zoom - 0.25)
			}
			pct := ui.ButtonBase(c.Key("zoom-reset")).Padding(4, 6).Radius(6).FocusRing(false).Label(tl("重置缩放"))
			if pct.Hovered() {
				pct.Background(ui.RGBA(255, 255, 255, 0.12))
			}
			pct.Children(func() {
				ui.Text(c, fmt.Sprintf("%d%%", int(v.zoom*100+0.5))).FontSize(12).TextColor(vid.muted)
			})
			if pct.Clicked() {
				v.zoom = 1
			}
			if toolBtn("zoom-in", iconZoomIn, "放大") {
				v.setZoom(v.zoom + 0.25)
			}
			if a.mode == modeDouyin && v == &a.picViewer && v.img == a.img && pic.CanCollectSticker() && toolBtn("collect-sticker", iconStar, "添加到表情") && !v.collecting {
				a.collectCommentSticker(v, pic)
			}
			if toolBtn("copy-pic", iconCopy, "复制图片") {
				a.copyCommentPic(v.img, fullURL, setToast)
			}
			if toolBtn("save-pic", iconDownload, "保存图片") {
				a.saveCommentPic(v, fullURL, parent, setToast)
			}
			if toolBtn("close-pic", iconClose, "关闭图片预览") {
				v.open = false
			}
		})

		ui.Row(c.Key("stage-row")).Gap(10).AlignItems(ui.Center).Children(func() {
			if len(v.pics) > 1 {
				nav := ui.ButtonBase(c.Key("prev-pic")).Size(34, 34).Radius(17).Center().FocusRing(false).Label(tl("上一张"))
				nav.Background(onOff(nav.Hovered(), ui.RGBA(255, 255, 255, 0.22), ui.RGBA(255, 255, 255, 0.1)))
				nav.Children(func() { ui.Icon(c, iconBack).Size(16, 16).TextColor(white) })
				if nav.Clicked() {
					v.step(-1)
				}
			}

			drawW, drawH := float32(320), float32(320)
			long := false
			if bmp != nil {
				bw, bh := float32(0), float32(0)
				iw, ih := bmp.Size()
				bw, bh = float32(iw), float32(ih)
				if bw > 0 && bh > 0 {
					fit := min(stageW/bw, stageH/bh)
					// A long picture opens at a width to read it by, its top
					// first, rather than squeezed to the stage's height (#740).
					if long = picLong(bw, bh, stageW, stageH); long {
						fit = min(stageW, picReadWidth) / bw
					}
					if fit > 1 && !pic.Sticker {
						fit = min(fit, 2)
					}
					drawW, drawH = bw*fit*v.zoom, bh*fit*v.zoom
				}
			}
			boxW := min(stageW, max(float32(240), drawW))
			boxH := min(stageH, max(float32(200), drawH))

			canvas := ui.ButtonBase(c.Key("pic-canvas")).Size(boxW, boxH).Padding(0).Radius(8).Clip().Center().FocusRing(false).Label(tl("切换图片缩放"))
			canvas.HandleInput(func(ev ui.InputEvent) bool {
				oldZoom := v.zoom
				switch ev.Kind {
				case ui.InputScroll:
					// The wheel scrolls a long picture; with Cmd held, or a
					// pinch, it zooms, as it zooms any other.
					if long && ev.Mods&ui.Cmd == 0 {
						v.panX -= ev.DX
						v.panY -= ev.DY
						return true
					}
					if ev.DY == 0 || ev.Momentum {
						return true
					}
					if ev.Precise {
						v.setZoom(v.zoom - ev.DY/160)
					} else {
						v.setZoom(v.zoom + onOff(ev.DY < 0, float32(0.25), -0.25))
					}
				case ui.InputZoom:
					v.setZoom(v.zoom * ev.Scale)
				default:
					return false
				}
				ratio := v.zoom / oldZoom
				v.panX = ratio*v.panX + (1-ratio)*(ev.X-boxW/2)
				v.panY = ratio*v.panY + (1-ratio)*(ev.Y-boxH/2)
				return true
			})
			if dx, dy, dragging := canvas.Dragged(); dragging {
				v.panX += dx
				v.panY += dy
			}
			limitX, limitY := max(0, (drawW-boxW)/2), max(0, (drawH-boxH)/2)
			if long && !v.topped {
				v.panY, v.topped = limitY, true
			}
			v.panX = max(-limitX, min(v.panX, limitX))
			v.panY = max(-limitY, min(v.panY, limitY))
			canvas.Children(func() {
				if bmp == nil {
					ui.Text(c, tl("图片载入中…")).FontSize(13).TextColor(vid.muted)
					return
				}
				if player != nil {
					ui.Video(c, player).Absolute().Size(drawW, drawH).Left((boxW-drawW)/2 + v.panX).Top((boxH-drawH)/2 + v.panY).PassThrough()
				} else {
					ui.Image(c, bmp).Absolute().Size(drawW, drawH).Left((boxW-drawW)/2 + v.panX).Top((boxH-drawH)/2 + v.panY).PassThrough()
				}
			})
			_, _, dragged := canvas.DragEnded()
			if canvas.Clicked() && !dragged && bmp != nil {
				v.zoom = onOff(v.zoom > 1.05, float32(1), 1.75)
			}

			if len(v.pics) > 1 {
				nav := ui.ButtonBase(c.Key("next-pic")).Size(34, 34).Radius(17).Center().FocusRing(false).Label(tl("下一张"))
				nav.Background(onOff(nav.Hovered(), ui.RGBA(255, 255, 255, 0.22), ui.RGBA(255, 255, 255, 0.1)))
				nav.Children(func() { ui.Icon(c, iconNext).Size(16, 16).TextColor(white) })
				if nav.Clicked() {
					v.step(1)
				}
			}
		})
	})
}

// copyCommentPic puts the picture on the clipboard as its own file and as a
// PNG of its picture: the file keeps an animated GIF or WebP whole, where
// the PNG, the only form the clipboard took before, showed one frame.
func (a *app) copyCommentPic(im *images, rawURL string, setToast func(string)) {
	if im == nil || rawURL == "" {
		return
	}
	go func() {
		data, err := im.fetch(rawURL)
		if err == nil {
			moved := a.pictureData(rawURL, data)
			if len(moved.Formats()) == 0 {
				err = errors.New(tl("图片无法转换"))
			} else {
				err = mygo.Clipboard.Write(moved)
			}
		}
		a.post(func() {
			if err != nil {
				setToast("复制图片失败：" + err.Error())
			} else {
				setToast("图片已复制")
			}
		})
	}()
}

// pictureData is data as the clipboard carries it: one item that is its own
// file, so an animated GIF or WebP keeps its frames, and its picture as PNG,
// for the applications that take a picture and not a file. One item: on
// macOS two pasteboard items are two things pasted, like two copied files.
func (a *app) pictureData(rawURL string, data []byte) transfer.Data {
	if len(data) == 0 {
		return transfer.Data{}
	}
	var reps []transfer.Representation
	if path := a.pictureFile(rawURL, data, guessImageExt(rawURL, data)); path != "" {
		if files, err := transfer.FileData(path); err == nil {
			uri, _ := files.Read(transfer.FileList)
			reps = append(reps, transfer.Bytes(transfer.FileList, uri), transfer.Bytes(transfer.URIList, uri))
		}
	}
	if pngData, err := picturePNG(data); err == nil {
		reps = append(reps, transfer.Bytes(transfer.PNG, pngData))
	}
	if len(reps) == 0 {
		return transfer.Data{}
	}
	return transfer.New(transfer.NewItem(reps...))
}

// pictureFile writes data once to a scratch file named after rawURL and
// returns its path, or "" when it cannot be written. The clipboard offers it
// as a file, which keeps an animation's frames. Its files are in the
// temporary directory, where ones a day old are removed as new ones come.
func (a *app) pictureFile(rawURL string, data []byte, ext string) string {
	dir := filepath.Join(os.TempDir(), "MyDouyin-copy")
	sum := sha256.Sum256([]byte(rawURL))
	path := filepath.Join(dir, hex.EncodeToString(sum[:8])+ext)
	if fi, err := os.Stat(path); err == nil && fi.Size() == int64(len(data)) {
		now := time.Now()
		os.Chtimes(path, now, now) // keep it out of the next prune while it is used
		return path
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	pruneOlder(dir, 24*time.Hour)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return ""
	}
	return path
}

// pruneOlder removes files in dir last changed before age.
func pruneOlder(dir string, age time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cut := time.Now().Add(-age)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.ModTime().Before(cut) {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// picturePNG decodes picture data as the PNG the clipboard also holds, an
// animated GIF's or WebP's first frame among it. Data already a PNG is kept
// as it is.
func picturePNG(data []byte) ([]byte, error) {
	if len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n" {
		return data, nil
	}
	img, _, err := image.Decode(bytes.NewReader(webPPreview(data)))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (a *app) saveCommentPic(v *picViewer, rawURL string, parent *mygo.Window, setToast func(string)) {
	im := v.img
	if im == nil || rawURL == "" || v.saving {
		return
	}
	v.saving = true
	if parent == nil {
		parent = a.win
	}
	saveTitle := v.saveTitle
	if saveTitle == "" {
		saveTitle = "保存评论图片"
	}
	saveBase := v.saveBase
	if saveBase == "" {
		saveBase = "comment"
	}
	go func() {
		defer a.post(func() { v.saving = false })
		data, err := im.fetch(rawURL)
		if err != nil {
			a.post(func() { setToast("下载图片失败：" + err.Error()) })
			return
		}
		ext := guessImageExt(rawURL, data)
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       tl(saveTitle),
			DefaultPath: saveBase + ext,
		})
		if err != nil || dest == "" {
			return
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			a.post(func() { setToast("保存失败：" + err.Error()) })
			return
		}
		a.post(func() { setToast("已保存图片") })
	}()
}

func guessImageExt(rawURL string, data []byte) string {
	if u, err := url.Parse(rawURL); err == nil {
		if ext := strings.ToLower(path.Ext(u.Path)); ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp" || ext == ".gif" {
			return ext
		}
	}
	if len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n" {
		return ".png"
	}
	if len(data) >= 4 && string(data[:4]) == "GIF8" {
		return ".gif"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return ".webp"
	}
	return ".jpg"
}
