package app

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"sync"

	"douyin/internal/live/youtube"
	"douyin/internal/media"
	"douyin/internal/yt"
)

// Keep media failures separate from a provider that offered no playable source.
var errLiveNativePlayback = errors.New("直播原生播放器打开或播放失败，请重试或在浏览器中观看")

// liveYouTubeSABROptions prepares the desktop live source without changing the
// ordinary YouTube VOD path. TV OAuth sources must never mint WEB PO tokens.
func (a *app) liveYouTubeSABROptions(ctx context.Context, svc yt.Service, ws *yt.WatchSession, qualityID string) (media.StreamOptions, error) {
	if ws == nil || svc == nil || ws.ServerABRURL == "" {
		return media.StreamOptions{}, errors.New("缺少 SABR 流地址")
	}
	formats := youtube.AdaptiveFormats(ws)
	v, audio := yt.PickFormatsWithAudio(formats, 1080, "", true, false)
	if qualityID != "" && qualityID != "auto" {
		v = nil
		for _, f := range formats {
			if f.IsVideo && qualityID == "itag:"+strconv.Itoa(f.Itag) {
				selected := f
				v = &selected
				break
			}
		}
	}
	if v == nil || audio == nil {
		return media.StreamOptions{}, errors.New("直播缺少 H264 或 AAC 播放格式")
	}
	prep := func(pctx context.Context, ps yt.Service, session *yt.WatchSession) (string, []byte, error) {
		if err := pctx.Err(); err != nil {
			return "", nil, err
		}
		if session == nil || session.ServerABRURL == "" {
			return "", nil, errors.New("缺少 SABR 流地址")
		}
		if a.prepareYTSABR != nil {
			u, po, err := a.prepareYTSABR(pctx, ps, session)
			if session.LiveTV {
				po = nil
			}
			return u, po, err
		}
		if !session.LiveTV {
			return a.ytWeb.PrepareSABR(pctx, ps, session)
		}
		u, err := url.Parse(session.ServerABRURL)
		if err != nil {
			return "", nil, errors.New("无效的 SABR 流地址")
		}
		q := u.Query()
		if n := q.Get("n"); n != "" {
			if session.PlayerJSURL == "" {
				return "", nil, errors.New("直播缺少播放器签名脚本")
			}
			solved, err := a.ytWeb.SolveN(pctx, ps, session.PlayerJSURL, n)
			if err != nil {
				return "", nil, err
			}
			q.Set("n", solved)
			u.RawQuery = q.Encode()
		}
		return u.String(), nil, nil
	}
	u, po, err := prep(ctx, svc, ws)
	if err != nil {
		return media.StreamOptions{}, err
	}
	src := a.ytSABRSource(svc, ws, v, audio, u, po, prep, nil)
	if ws.LiveTV {
		src.ClientNameID = 7
		src.OnMintPo = nil
	}
	// LiveWatch preserves the live/TV request identity and avoids VOD fallback.
	var mu sync.Mutex
	jsURL := ws.PlayerJSURL
	src.OnSolveN = func(sctx context.Context, n string) (string, error) {
		mu.Lock()
		js := jsURL
		mu.Unlock()
		if js == "" {
			return "", errors.New("直播缺少播放器签名脚本")
		}
		return a.ytWeb.SolveN(sctx, svc, js, n)
	}
	src.OnReload = func(rctx context.Context, _ string) (media.SABRReloadResult, error) {
		liveSvc, ok := svc.(interface {
			LiveWatch(context.Context, string) (*yt.WatchSession, error)
		})
		if !ok {
			return media.SABRReloadResult{}, errors.New("直播服务不支持刷新播放流")
		}
		nws, err := liveSvc.LiveWatch(rctx, ws.VideoID)
		if err != nil {
			return media.SABRReloadResult{}, err
		}
		if nws == nil || nws.VideoID != ws.VideoID || nws.LiveTV != ws.LiveTV || nws.ClientVersion != ws.ClientVersion {
			return media.SABRReloadResult{}, errors.New("直播播放来源已变化，请重试")
		}
		// The existing media plan keeps the original tracks across reloads.
		var videoOK, audioOK bool
		for _, f := range youtube.AdaptiveFormats(nws) {
			videoOK = videoOK || f.IsVideo && f.Itag == v.Itag
			audioOK = audioOK || f.IsAudio && f.Itag == audio.Itag && f.AudioTrackID == audio.AudioTrackID
		}
		if !videoOK || !audioOK {
			return media.SABRReloadResult{}, errors.New("直播播放来源已变化，请重试")
		}
		nu, np, err := prep(rctx, svc, nws)
		if err != nil {
			return media.SABRReloadResult{}, err
		}
		mu.Lock()
		jsURL = nws.PlayerJSURL
		mu.Unlock()
		return media.SABRReloadResult{StreamingURL: nu, UstreamerConfig: nws.UstreamerConfig, PoToken: np}, nil
	}
	return media.StreamOptions{Headers: svc.MediaHeaders(), Client: svc.MediaClient(), SABR: src}, nil
}
