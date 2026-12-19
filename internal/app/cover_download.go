package app

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func (a *app) coverMenu(el ui.Element, im *images, cover, prefix, title, id string) {
	if im == nil || strings.TrimSpace(cover) == "" {
		return
	}
	el.ContextMenu(func(m *ui.Menu) {
		if m.Item(tl("下载封面")).Chosen() {
			a.downloadCover(cover, prefix, title, id, im.fetch)
		}
	})
}

func dyPlayerCover(v dy.Video) string {
	return cmp.Or(v.Poster, v.Cover, v.WideCover)
}

// dyCoverMenu is what a right click on p's card for s opens: the quick
// preview (#917), or with it turned off the menu of 下载封面.
func (a *app) dyCoverMenu(el ui.Element, p *page, s *slot, cover string) {
	v := s.v
	if a.dyPreviewable(v) {
		if el.RightClicked() {
			a.openDyPreview(p, s)
		}
		return
	}
	if cover = cmp.Or(cover, v.Poster, v.WideCover); strings.TrimSpace(cover) != "" {
		el.ContextMenu(func(m *ui.Menu) {
			if m.Item(tl("下载封面")).Chosen() {
				a.downloadDyCover(v, cover)
			}
		})
	}
}

func (a *app) downloadDyCover(v dy.Video, cover string) {
	platform := onOff(a.isTikTok(), platformTikTok, platformDouyin)
	client, err := a.dyClient(platform)
	if err != nil {
		a.toast = err.Error()
		return
	}
	a.downloadCover(cover, platform, v.Desc, v.ID, client.image)
}

func (bp *biliPlayer) downloadCoverURL() string {
	if bp.pgc != nil {
		ep, _ := bp.currentPGCEpisode()
		return biliFirstNonEmpty(ep.Cover, bp.video.Cover, bp.pgc.Cover)
	}
	return biliFirstNonEmpty(bp.detail.Cover, bp.video.Cover)
}

func (a *app) downloadCover(coverURL, prefix, title, id string, fetch func(string) ([]byte, error)) {
	coverURL = strings.TrimSpace(coverURL)
	if coverURL == "" || fetch == nil {
		a.toast = "封面不可用，请刷新后重试"
		return
	}
	go func() {
		data, err := fetch(coverURL)
		if err != nil {
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			a.post(func() { a.toast = "下载封面失败：" + err.Error() })
			return
		}
		name := prefix + "-" + strings.TrimSpace(title)
		if id != "" {
			name += "-" + id
		}
		path, err := saveCover(name, data)
		a.post(func() {
			if err != nil {
				a.toast = "保存封面失败：" + err.Error()
			} else {
				a.toast = "已保存封面：" + path
			}
		})
	}()
}

func saveCover(name string, data []byte) (string, error) {
	_, format, err := image.DecodeConfig(bytes.NewReader(webPPreview(data)))
	var ext string
	switch format {
	case "jpeg":
		ext = ".jpg"
	case "png", "webp", "gif":
		ext = "." + format
	default:
		// Hongguo also serves HEIF. Keep ordinary images byte-for-byte.
		img, decodeErr := decodeNativeImage(data, 8192)
		if decodeErr != nil {
			return "", errors.New("封面格式无效，请刷新后重试")
		}
		var buf bytes.Buffer
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95})
		data, ext = buf.Bytes(), ".jpg"
	}
	if err != nil {
		return "", err
	}
	dir, err := downloadsDir()
	if err != nil {
		return "", err
	}
	// Each sidecar writer needs its own .part path. Link publishes the complete
	// file only if the name is still free, even across simultaneous downloads.
	stage, err := os.MkdirTemp(dir, ".cover-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(stage)
	src := filepath.Join(stage, "cover")
	if err := writeSidecarAtomic(src, data); err != nil {
		return "", err
	}
	defer os.Remove(src)
	base := biliFileName(name, "cover")
	if len(base) > 220 {
		base = strings.ToValidUTF8(base[:220], "")
	}
	for i := 1; ; i++ {
		filename := base + ext
		if i > 1 {
			filename = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		dst := filepath.Join(dir, filename)
		if err := os.Link(src, dst); !errors.Is(err, os.ErrExist) {
			return dst, err
		}
	}
}
