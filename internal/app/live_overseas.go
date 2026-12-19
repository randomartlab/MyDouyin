package app

import (
	"context"
	"errors"
	"strings"

	livepkg "douyin/internal/live"
)

func liveOverseasImage(host string) bool {
	host = strings.ToLower(host)
	for _, suffix := range []string{"ytimg.com", "ggpht.com", "googleusercontent.com", "youtube.com"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func liveSearchKey(r livepkg.SearchRoom) string {
	key := livepkg.ChannelDedupKey(livepkg.Channel{Platform: r.Platform, RoomID: r.RoomID})
	if r.Platform == livepkg.PlatformYouTube {
		key += ":" + r.VideoID
	}
	return key
}

func (cell *liveCell) matchesBroadcast(r liveChanDrag) bool {
	return cell != nil && cell.platform == r.Platform && livepkg.SameRoomID(r.Platform, cell.roomID, r.RoomID) &&
		(r.Platform != livepkg.PlatformYouTube || cell.videoID == r.VideoID)
}

func (cell *liveCell) liveWatchURL() string {
	if cell.platform == livepkg.PlatformYouTube {
		for _, id := range []string{cell.videoID, cell.realRoomID} {
			if livepkg.IsYouTubeVideoID(id) {
				return livepkg.CanonicalURL(cell.platform, id)
			}
		}
	}
	return livepkg.CanonicalURL(cell.platform, cell.roomID)
}

func (a *app) liveOpenBrowser(cell *liveCell) {
	if cell == nil || !cell.hasRoom() {
		return
	}
	if err := openExternalBrowser(cell.liveWatchURL()); err != nil {
		a.toast = "无法打开浏览器"
	}
}

func liveYouTubeError(err error) string {
	switch {
	case errors.Is(err, errLiveNativePlayback):
		return tl(errLiveNativePlayback.Error())
	case err == livepkg.ErrExternalPlayback:
		return tl("此直播暂无可用的原生播放流，请在浏览器中观看")
	case errors.Is(err, context.DeadlineExceeded):
		return tl("YouTube 直播连接超时，请检查海外代理或在浏览器中观看")
	case errors.Is(err, context.Canceled):
		return tl("YouTube 直播连接已取消")
	default:
		if err != nil {
			switch err.Error() {
			case "无法读取 YouTube 直播信息", "无法识别 YouTube 频道", "此视频不属于该 YouTube 频道", "这不是正在直播的 YouTube 视频",
				"YouTube 要求网页登录验证，请在浏览器中观看", "YouTube 账号已授权，但此直播未通过播放验证，请在浏览器中观看",
				"YouTube 播放验证请求失败，请重试或在浏览器中观看", "YouTube 限制了此视频的播放，请在浏览器中查看":
				return tl(err.Error())
			}
		}
		return tl("无法读取 YouTube 直播信息")
	}
}
