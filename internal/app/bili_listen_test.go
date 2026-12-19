package app

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"io"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

func TestBiliListenPlaylist(t *testing.T) {
	videos := makeBiliTestVideos("au", 2)
	svc := newBiliPlaylistTestService(videos, nil, map[string][]bili.Page{
		videos[0].BVID: {{CID: videos[0].CID, Index: 1}, {CID: 3001, Index: 2}},
	})
	svc.playURLFn = func(_ context.Context, _ string, cid int64, _ int) (bili.Playback, error) {
		return bili.Playback{CID: cid, DurlURL: "https://cdn/combined.mp4", DASH: &bili.DASHStream{
			Video: bili.DASHMedia{ID: 80, URLs: []string{fmt.Sprintf("https://cdn/%d-video.m4s", cid)}},
			Audio: &bili.DASHMedia{URLs: []string{fmt.Sprintf("https://cdn/%d-audio.m4s", cid)}},
		}}, nil
	}
	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.autoNext = true
	a.biliAutoNext = true // B 站 has its own 连播 (#949)
	a.biliOpenPlaylist(newBiliPlaylist(biliPlaylistWatchLater, 0, "", videos, 0, biliPlayOrderSeq, false, 1))
	tt.SetSize(1400, 860)
	waitUntil(t, a, tt, "video", func() bool { return a.bili.player.detailLoaded && a.bili.player.pl.vp != nil })
	click := func(label string) {
		t.Helper()
		tt.Move(300, 300)
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	check := func(i int, source string, audio bool, pos time.Duration) {
		t.Helper()
		waitUntil(t, a, tt, source, func() bool { return opened.len() > i && a.bili.player.pl.vp == opened.at(i) })
		fp := opened.at(i)
		if opened.len() != i+1 || fp.url != "https://cdn/"+source || (fp.opts.DASH == nil) != audio || fp.Position() != pos || !opened.at(i-1).closed {
			t.Fatalf("open #%d: %s DASH=%v at %v, previous closed=%t", i, fp.url, fp.opts.DASH, fp.Position(), opened.at(i-1).closed)
		}
	}
	cover := image.NewRGBA(image.Rect(0, 0, 1, 1))
	cover.SetRGBA(0, 0, color.RGBA{G: 255, A: 255})
	a.bili.player.video.Cover = "https://i0.hdslb.com/cover.jpg"
	a.bili.img.m[bili.ResizeImageURL(a.bili.player.video.Cover, 640, 360)] = &picture{bmp: ui.NewBitmap(cover)}
	opened.at(0).setPos(37 * time.Second)
	click("暂停")
	click("听视频")
	check(1, "2001-audio.m4s", true, 37*time.Second)
	if opened.at(1).Playing() {
		t.Fatal("switching resumed a paused video")
	}
	click("播放")
	tt.Frame()
	if !tt.HasText("仅音频") || !tt.HasText("测试UP") || !opened.at(1).Playing() {
		t.Fatalf("listening stage: %v", tt.Texts())
	}
	title, found := tt.Find("测试视频 1 · P1")
	if !found || tt.Image().RGBAAt(int(title.X+title.W/2), int(title.Y-32)).G < 240 {
		t.Fatalf("listening cover missing above title at %v", title)
	}
	opened.at(1).setErr(io.EOF)
	tt.Frame()
	check(2, "3001-audio.m4s", true, 0)
	opened.at(2).setErr(io.EOF)
	tt.Frame()
	check(3, "2002-audio.m4s", true, 0)
	opened.at(3).setPos(21 * time.Second)
	click("恢复画面")
	check(4, "2002-video.m4s", false, 21*time.Second)
}

type listenService struct {
	*stubBiliService
	audio bili.LivePlayback
}

func (s *listenService) LiveAudioURL(context.Context, int64) (bili.LivePlayback, error) {
	return s.audio, nil
}

func TestBiliListenLive(t *testing.T) {
	for _, available := range []bool{true, false} {
		t.Run(fmt.Sprintf("audio=%t", available), func(t *testing.T) {
			svc := &listenService{stubBiliService: &stubBiliService{}}
			if available {
				svc.audio.URLs = []string{"https://cdn/audio.flv?ptype=1"}
			}
			a, tt, opened := newBiliTestApp(t, svc)
			a.switchMode(modeBili)
			a.biliOpenLive(bili.LiveRoom{RoomID: 7, Title: "深夜电台", UName: "主播"})
			lp := a.bili.live
			tt.SetSize(1400, 860)
			waitUntil(t, a, tt, "live", func() bool { return lp.pl.vp != nil })
			a.biliHandleLiveEvent(lp, bili.LiveEvent{Kind: bili.LiveEventDanmaku, Text: "你好"})
			tt.Move(300, 300)
			tt.Frame()
			if err := tt.Click("听直播"); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, a, tt, "live switch", func() bool { return !lp.loading })
			if !available {
				if opened.len() != 1 || !opened.at(0).Playing() || lp.audioOnly || lp.errMsg != "" || !toasted(a, tt, "无法播放独立音轨，继续播放视频") {
					t.Fatal("unsupported room interrupted playback or gave no notice")
				}
				return
			}
			if opened.len() != 2 || opened.at(1).url != svc.audio.URLs[0] || !opened.at(0).closed || !tt.HasText("仅音频") || len(lp.messages) != 1 || len(lp.bullets) != 1 {
				t.Fatalf("live listening stage: %v, chat %v", tt.Texts(), lp.messages)
			}
			if err := tt.Click("恢复画面"); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, a, tt, "live video restored", func() bool { return !lp.loading && !lp.audioOnly })
			if opened.at(2).url != opened.at(0).url || !opened.at(1).closed || !opened.at(2).Playing() {
				t.Fatal("live video was not restored")
			}
		})
	}
}
