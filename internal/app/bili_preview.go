package app

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/media"
)

type biliPreview struct {
	cover  uint64
	since  time.Time
	player *biliPlayer
	sound  bool
}

func (b *biliApp) stopPreview() {
	if b.preview != nil {
		b.preview.player.releasePlayer()
		b.preview.player = nil
		b.preview = nil
	}
}

func (a *app) biliCardPreview(c *ui.Context, b *biliApp, cover ui.Element, v bili.Video) {
	pv := b.preview
	if a.settingsSave.biliNoHoverPreview || v.BVID == "" || v.Invalid || v.Link != "" || !cover.Hovered() {
		if pv != nil && pv.cover == cover.ID() {
			b.stopPreview()
		}
		return
	}
	if pv == nil || pv.cover != cover.ID() {
		b.stopPreview()
		pv = &biliPreview{cover: cover.ID(), since: c.Now()}
		b.preview = pv
		cover.OnUnmount(func() {
			if b.preview == pv {
				b.stopPreview()
			}
		})
	}
	if wait := pickHoverDelay - c.Now().Sub(pv.since); wait > 0 {
		c.After(wait)
		return
	}
	if pv.player == nil {
		pv.player = &biliPlayer{video: v}
		a.biliLoadPreview(b.svc, pv.player)
	}
	bp := pv.player
	if bp.pl.vp == nil {
		return
	}
	gain, muted := a.sound(modeBili)
	at := bp.currentPos()
	if !bp.paused && (at >= 15*time.Second || bp.ended(at, bp.duration())) {
		bp.seekMedia(0)
		bp.playMedia(gain, muted || !pv.sound)
	}
	video(c, bp.pl.vp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).PassThrough()
	previewControls(c, &bp.paused, &pv.sound, func() {
		if bp.paused {
			bp.pauseMedia()
		} else {
			bp.playMedia(gain, muted || !pv.sound)
		}
	})
}

func (a *app) biliLoadPreview(svc bili.Service, bp *biliPlayer) {
	ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
	bp.cancel = cancel
	v := bp.video
	open := a.biliStreamOpener(v.BVID)
	go func() {
		if v.CID == 0 {
			detail, err := svc.VideoDetail(ctx, v.BVID)
			if err != nil || detail.CID <= 0 || ctx.Err() != nil {
				cancel()
				return
			}
			v.CID = detail.CID
		}
		pb, err := svc.PlayURL(ctx, v.BVID, v.CID, 16)
		if err != nil || ctx.Err() != nil {
			cancel()
			return
		}
		pb = pb.WithAudio(0, bili.AudioTier64K)
		opts := media.StreamOptions{
			Headers:       pb.MediaHeaders,
			Client:        svc.MediaClient(),
			Loudness:      pb.Loudness,
			DASH:          toMediaDASH(pb.DASH),
			SplitAudio:    pb.DASH != nil,
			SplitMP4Audio: pb.DASH == nil,
		}
		if opts.DASH != nil {
			opts.DASH.Duration = pb.Duration
		}
		pl, err := open(ctx, pb.URL, opts, false)
		if err != nil {
			cancel()
			return
		}
		// A closed window may never run the queued callback.
		drop := context.AfterFunc(ctx, pl.close)
		a.post(func() {
			if !drop() {
				return
			}
			cancel()
			bp.pb, bp.pl = pb, pl
			bp.playMedia(0, true)
		})
	}()
}
