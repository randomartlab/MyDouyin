package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"douyin/internal/media"
	"douyin/internal/yt"
)

// ytFormats4K is what YouTube gives a 4K upload (dQw4w9WgXcQ, 2026-12-19):
// 2K and 4K as AV1 in MP4 and VP9 in WebM, H.264 up to 1080p.
var ytFormats4K = []yt.Format{
	{Itag: 313, IsVideo: true, MimeType: `video/webm; codecs="vp9"`, Codecs: "vp9", Height: 2160, Width: 3840},
	{Itag: 401, IsVideo: true, MimeType: `video/mp4; codecs="av01.0.12M.08"`, Codecs: "av01.0.12M.08", Height: 2160, Width: 3840},
	{Itag: 271, IsVideo: true, MimeType: `video/webm; codecs="vp9"`, Codecs: "vp9", Height: 1440, Width: 2560},
	{Itag: 400, IsVideo: true, MimeType: `video/mp4; codecs="av01.0.12M.08"`, Codecs: "av01.0.12M.08", Height: 1440, Width: 2560},
	{Itag: 137, IsVideo: true, MimeType: `video/mp4; codecs="avc1.640028"`, Codecs: "avc1.640028", Height: 1080, Width: 1920},
	{Itag: 136, IsVideo: true, MimeType: `video/mp4; codecs="avc1.4D401F"`, Codecs: "avc1.4D401F", Height: 720, Width: 1280},
	{Itag: 140, IsAudio: true, MimeType: `audio/mp4; codecs="mp4a.40.2"`, Codecs: "mp4a.40.2"},
}

// noPicturePlayer is a fake player that has shown no picture yet.
type noPicturePlayer struct{ *fakeHGVideoPlayer }

func (noPicturePlayer) PictureReady() bool { return false }

// ytAV1App is a MyYouTube app at 固定 4K whose system says it decodes AV1
// when allowAV1, playing every video in ytFormats4K; open decides what
// opening a stream gives.
func ytAV1App(t *testing.T, allowAV1 bool, open func(*fakeHGVideoPlayer) (players, error)) (*app, *biliOpenedPlayers) {
	t.Helper()
	opened := &biliOpenedPlayers{}
	svc := &stubYTService{watchFn: func(_ context.Context, id string) (*yt.WatchSession, error) {
		return &yt.WatchSession{VideoID: id, ServerABRURL: "https://example.test/sabr", UstreamerConfig: []byte("cfg"), Formats: ytFormats4K}, nil
	}}
	a := withRoots(&app{
		pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 128),
		settingsFile: filepath.Join(t.TempDir(), "settings.json"), volume: 1,
		newYTService: func(yt.Config) yt.Service { return svc },
		prepareYTSABR: func(_ context.Context, _ yt.Service, ws *yt.WatchSession) (string, []byte, error) {
			return ws.ServerABRURL, nil, nil
		},
		openYTStream: func(_ context.Context, _ string, opts media.StreamOptions, _ bool) (players, error) {
			fp := &fakeHGVideoPlayer{opts: opts, dur: time.Minute}
			opened.add(fp)
			return open(fp)
		},
	})
	t.Cleanup(a.ytClose)
	a.switchMode(modeYouTube)
	a.yt.cfg.AllowAV1, a.yt.cfg.PreferH264 = allowAV1, !allowAV1
	a.ytQuality = 2160
	return a, opened
}

// TestYT4KWithoutAV1SaysWhy is #1072: a system without AV1 decoding plays
// a 4K upload at 1080p H.264, and its quality menu says that is the system,
// not the video, and what it would take.
func TestYT4KWithoutAV1SaysWhy(t *testing.T) {
	a, opened := ytAV1App(t, false, func(fp *fakeHGVideoPlayer) (players, error) { return players{vp: fp}, nil })
	tt := newTester(a)
	a.ytOpenVideo(yt.Video{ID: "dQw4w9WgXcQ", Title: "4K"})
	waitYTPost(t, a, tt, func() bool { yp := a.yt.player; return yp.pl.vp != nil && !yp.loading })

	yp := a.yt.player
	if got := opened.at(0).opts.SABR.Video.Itag; got != 137 || yp.curHeight != 1080 {
		t.Fatalf("played itag %d at %dp, want 1080p H.264 (137)", got, yp.curHeight)
	}
	yp.qualityOpen = true
	tt.Frame()
	for _, want := range []string{"本机不能硬解 AV1，4K 已回退到 1080P", "4K 需要 AV1 硬解：" + ytAV1Requirement()} {
		if !tt.HasText(want) {
			t.Fatalf("menu lacks %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("本片没有 4K，已回退到 1080P") || tt.HasText("2K") {
		t.Fatalf("menu offers or denies what the video has: %q", tt.Texts())
	}
}

// TestYTAV1FailureFallsBackToH264: a system that said it decodes AV1 and
// then failed the stream before its first picture plays H.264 instead of a
// black screen, and stays off AV1.
func TestYTAV1FailureFallsBackToH264(t *testing.T) {
	codecErr := errors.New("video: Media Foundation could not play the video (error 4, 0xc00d5212)")
	for _, tc := range []struct {
		name   string
		atOpen bool
	}{
		{"at open", true},
		{"before the first picture", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, opened := ytAV1App(t, true, func(fp *fakeHGVideoPlayer) (players, error) {
				if tc.atOpen && fp.opts.SABR.Video.Itag == 401 {
					return players{vp: fp}, codecErr
				}
				return players{vp: noPicturePlayer{fp}}, nil
			})
			tt := newTester(a)
			a.ytOpenVideo(yt.Video{ID: "dQw4w9WgXcQ", Title: "4K"})
			if !tc.atOpen {
				waitYTPost(t, a, tt, func() bool { return a.yt.player.curHeight == 2160 && !a.yt.player.loading })
				opened.at(0).setErr(codecErr)
			}
			waitYTPost(t, a, tt, func() bool { return a.yt.player.curHeight == 1080 && !a.yt.player.loading })

			yp := a.yt.player
			if opened.len() != 2 || opened.at(0).opts.SABR.Video.Itag != 401 || opened.at(1).opts.SABR.Video.Itag != 137 {
				t.Fatalf("opened %d streams, want AV1 4K then H.264 1080p", opened.len())
			}
			if yp.errMsg != "" || a.yt.cfg.AllowAV1 || !slices.Equal(yp.av1Heights, []int{2160, 1440}) {
				t.Fatalf("err %q, AllowAV1 %v, av1Heights %v", yp.errMsg, a.yt.cfg.AllowAV1, yp.av1Heights)
			}
		})
	}
}

// TestYTAV1FailureAfterPictureIsAnError: once AV1 has shown pictures it
// decodes, so a later failure is not the codec's and shows as an error.
func TestYTAV1FailureAfterPictureIsAnError(t *testing.T) {
	a, opened := ytAV1App(t, true, func(fp *fakeHGVideoPlayer) (players, error) { return players{vp: fp}, nil })
	tt := newTester(a)
	a.ytOpenVideo(yt.Video{ID: "dQw4w9WgXcQ", Title: "4K"})
	waitYTPost(t, a, tt, func() bool { return a.yt.player.curHeight == 2160 && !a.yt.player.loading })
	opened.at(0).setErr(errors.New("network went away"))
	tt.Frame()
	if yp := a.yt.player; yp.errMsg == "" || opened.len() != 1 || !a.yt.cfg.AllowAV1 {
		t.Fatalf("err %q after %d opens, AllowAV1 %v", yp.errMsg, opened.len(), a.yt.cfg.AllowAV1)
	}
}
