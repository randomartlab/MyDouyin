package app

import (
	"context"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/media"
)

// A playlist or UGC season can replace the entire player between entries.
func (bp *biliPlayer) continuesAudio(v bili.Video, pl *biliPlaylist) bool {
	if bp == nil || !bp.audioOnly {
		return false
	}
	if pl != nil {
		return bp.playlist == pl
	}
	if bp.detail.Season != nil {
		for _, ep := range bp.detail.Season.Episodes {
			if ep.BVID == v.BVID {
				return true
			}
		}
	}
	return false
}

func (a *app) biliAudioOpener(live bool) func(context.Context, string, media.StreamOptions, bool) (players, error) {
	if a.openBiliStream != nil {
		return a.openBiliStream
	}
	return func(ctx context.Context, source string, opts media.StreamOptions, _ bool) (players, error) {
		if live {
			opts.Client = bili.LiveAudioClient(opts.Client)
		}
		return openPluginAudioPlayers(ctx, source, live, opts)
	}
}

func biliListenButton(c *ui.Context, key, label string, active, loading bool) bool {
	btn := iconButton(c.Key(key), iconHeadphones, 16, onOff(active, vid.accent, white), onOff(active, "恢复画面", label))
	btn.Disabled(loading)
	return !loading && btn.Clicked()
}

func biliListeningStage(c *ui.Context, b *biliApp, cover, title, author string, paused bool, bounds ui.Rect) {
	var art *ui.Bitmap
	if b.img != nil && cover != "" {
		art = b.img.get(bili.ResizeImageURL(cover, 640, 360))
	}
	ui.Column(c.Key("bili-listening")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(8).Padding(24, 24, 48, 24).
		Gradient(ui.RGB(29, 33, 46), ui.RGB(10, 12, 18), 165).PassThrough().Children(func() {
		if art != nil {
			h := min(float32(200), bounds.W*0.4, max(float32(54), bounds.H-190))
			ui.Image(c, art).Size(h*16/9, h).Fit(ui.Cover).Radius(10)
		}
		ui.Text(c, tl(title)).FontSize(16).FontWeight(600).SingleLine().TextColor(white)
		if author != "" {
			ui.Text(c, tl(author)).FontSize(13).SingleLine().TextColor(ui.RGBA(255, 255, 255, 0.72))
		}
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, onOff(paused, iconPause, iconHeadphones)).Size(14, 14).TextColor(vid.accent)
			ui.Text(c, tl(onOff(paused, "已暂停", "仅音频"))).FontSize(12).TextColor(vid.accent)
		})
	})
}
