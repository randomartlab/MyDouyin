package app

import (
	"net/url"
	"strings"

	"douyin/internal/media"
)

// pluginSplitOptions plays an on-demand plugin video's sound apart from its
// picture, as 抖音's, B 站's, 红果's and MyTV's do, so that holding → to play
// faster, and letting go, does not stall the picture (#26, #33): an MP4 by
// SplitMP4Audio, an HLS stream by SplitAudio. A live stream or a sound keeps
// its sound with it.
func pluginSplitOptions(opts media.StreamOptions, rawURL, urlKind string, live, audio bool) media.StreamOptions {
	hls := pluginHLS(rawURL, urlKind)
	opts.SplitAudio = !live && !audio && hls
	opts.SplitMP4Audio = !live && !audio && !hls
	return opts
}

// pluginHLS reports whether a plugin's stream is an HLS playlist, by the
// kind the plugin gives it or else by its address.
func pluginHLS(rawURL, urlKind string) bool {
	switch strings.ToLower(strings.TrimSpace(urlKind)) {
	case "m3u8", "hls", "live_hls":
		return true
	case "mp4":
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	return err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".m3u8")
}
