package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"douyin/internal/media"
	"douyin/internal/yt"
)

// A broadcast whose watch page gives both an HLS manifest and a SABR stream
// plays over SABR, signed as a video is: the web HLS manifest's segments
// answer 403 (CoreMediaErrorDomain -12660) whatever they are fetched with.
func TestYTLivePlaysOverSABR(t *testing.T) {
	t.Parallel()
	const hls = "https://manifest.googlevideo.com/api/manifest/hls_variant/id/live.5/file/index.m3u8"
	opened := &biliOpenedPlayers{}
	svc := &stubYTService{
		watchFn: func(_ context.Context, videoID string) (*yt.WatchSession, error) {
			return &yt.WatchSession{
				VideoID:         videoID,
				IsLive:          true,
				HLSManifestURL:  hls,
				ServerABRURL:    "https://rr1.googlevideo.com/videoplayback?n=rawN",
				UstreamerConfig: []byte("cfg"),
				Formats: []yt.Format{
					{Itag: 298, MimeType: "video/mp4", Codecs: "avc1.4D4020", Height: 720, Width: 1280, FPS: 60, Bitrate: 2500000, IsVideo: true},
					{Itag: 140, MimeType: "audio/mp4", Codecs: "mp4a.40.2", Bitrate: 128000, AudioChannels: 2, IsAudio: true},
				},
				Detail: yt.VideoDetail{Video: yt.Video{ID: videoID, Title: "Fireplace LIVE", IsLive: true}},
			}, nil
		},
	}
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
		volume:       1,
		newYTService: func(yt.Config) yt.Service { return svc },
		prepareYTSABR: func(_ context.Context, _ yt.Service, ws *yt.WatchSession) (string, []byte, error) {
			return strings.Replace(ws.ServerABRURL, "rawN", "solvedN", 1), []byte("po"), nil
		},
		openYTStream: func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
			fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, volume: 1, speed: 1}
			opened.add(fp)
			return players{vp: fp}, nil
		},
	})
	tt := newTester(a)
	t.Cleanup(func() { a.ytClose() })
	a.switchMode(modeYouTube)
	a.ytOpenVideo(yt.Video{ID: "mKCieTImjvU", Title: "Fireplace LIVE", IsLive: true})
	waitYTPost(t, a, tt, func() bool { return opened.len() == 1 })

	fp := opened.at(0)
	if fp.url == hls || fp.opts.SABR == nil {
		t.Fatalf("the broadcast opened %q with SABR %v, want its SABR stream", fp.url, fp.opts.SABR)
	}
	if !fp.opts.SABR.Live || !strings.Contains(fp.opts.SABR.StreamingURL, "n=solvedN") || string(fp.opts.SABR.PoToken) != "po" {
		t.Fatalf("SABR source = %+v, want a signed live one", fp.opts.SABR)
	}
}
