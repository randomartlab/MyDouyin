package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

func hoverBiliCover(t *testing.T, tt *ui.Tester, title string, d time.Duration) {
	t.Helper()
	r, ok := tt.Find(title)
	if !ok {
		t.Fatalf("missing cover %s: %q", title, tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	tt.Advance(d)
	tt.Frame()
}

func TestBiliPreviewDynamic(t *testing.T) {
	videos := makeBiliTestVideos("dy", 2)
	videos[0].CID = 0
	var details atomic.Int32
	svc := newBiliPlaylistTestService(nil, nil, nil)
	svc.dynamicFn = func(context.Context, bili.DynamicQuery) (bili.DynamicPage, error) {
		return bili.DynamicPage{Items: videos}, nil
	}
	svc.detailFn = func(_ context.Context, id string) (bili.VideoDetail, error) {
		details.Add(1)
		return bili.VideoDetail{Video: bili.Video{BVID: id, CID: 55}}, nil
	}
	svc.playURLFn = func(_ context.Context, _ string, cid int64, qn int) (bili.Playback, error) {
		if qn != 16 {
			t.Errorf("preview requested quality %d, want 360P", qn)
		}
		const url = "https://cdn.example/preview.m4s"
		return bili.Playback{URL: url, CID: cid, Duration: time.Minute, DASH: &bili.DASHStream{
			Video: bili.DASHMedia{URLs: []string{url}},
			Audio: &bili.DASHMedia{URLs: []string{"https://cdn.example/audio.m4s"}},
		}}, nil
	}
	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	waitUntil(t, a, tt, "signed in", func() bool { return a.bili.signedIn })
	a.biliSelectRoot(biliRootDynamic)
	waitUntil(t, a, tt, "dynamic videos", func() bool { return tt.HasText(videos[1].Title) })
	hoverBiliCover(t, tt, videos[0].Title, 349*time.Millisecond)
	hoverBiliCover(t, tt, videos[1].Title, 200*time.Millisecond)
	hoverBiliCover(t, tt, videos[0].Title, 349*time.Millisecond)
	if details.Load() != 0 || opened.len() != 0 || tt.HasText("暂停预览") {
		t.Fatal("passing over covers started a request")
	}
	tt.Advance(time.Millisecond)
	waitUntil(t, a, tt, "muted preview", func() bool { return tt.HasText("预览打开声音") })
	if details.Load() != 1 || len(svc.playCalls) != 1 || svc.playCalls[0] != 55 {
		t.Fatalf("detail calls %d, play CIDs %v", details.Load(), svc.playCalls)
	}
	p := opened.at(0)
	if p.opts.DASH == nil || p.opts.DASH.Audio == nil || p.opts.DASH.Duration != time.Minute {
		t.Fatal("missing DASH audio or duration")
	}
	if !p.Playing() || !p.muted {
		t.Fatal("preview did not start muted")
	}
	click(t, tt, "暂停预览")
	if p.Playing() {
		t.Fatal("preview still playing after pause")
	}
	click(t, tt, "预览打开声音")
	click(t, tt, "播放预览")
	if !p.Playing() || p.muted || a.biliPlaying() {
		t.Fatal("preview controls did not resume with sound on the card")
	}
	click(t, tt, "预览静音")
	if !p.muted {
		t.Fatal("mute did not silence preview")
	}
	p.setPos(16 * time.Second)
	tt.Frame()
	if p.Position() != 0 {
		t.Fatal("preview did not loop")
	}
	tt.Move(1, 1)
	tt.Frame()
	if !p.closed || tt.HasText("暂停预览") {
		t.Fatal("preview survived pointer exit")
	}
	hoverBiliCover(t, tt, videos[1].Title, pickHoverDelay)
	waitUntil(t, a, tt, "card with CID", func() bool { return tt.HasText("暂停预览") })
	if details.Load() != 1 || svc.playCalls[1] != videos[1].CID {
		t.Fatal("did not reuse the CID supplied by the card")
	}
}

func TestBiliPreviewWatchLater(t *testing.T) {
	videos := makeBiliTestVideos("wl", 2)
	svc := newBiliPlaylistTestService(videos, nil, nil)
	started := make(chan context.Context, 1)
	svc.playURLFn = func(ctx context.Context, _ string, cid int64, _ int) (bili.Playback, error) {
		if cid == videos[0].CID {
			started <- ctx
			<-ctx.Done()
			return bili.Playback{}, ctx.Err()
		}
		return bili.Playback{URL: "https://cdn.example/preview.mp4"}, nil
	}
	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	waitUntil(t, a, tt, "signed in", func() bool { return a.bili.signedIn })
	a.biliOpenMineTab(biliMineTabWatchLater)
	waitUntil(t, a, tt, "watch later", func() bool { return tt.HasText(videos[1].Title) })
	hoverBiliCover(t, tt, videos[0].Title, pickHoverDelay)
	waitUntil(t, a, tt, "first request", func() bool { return len(started) > 0 })
	first := <-started
	hoverBiliCover(t, tt, videos[1].Title, 0)
	if first.Err() != context.Canceled {
		t.Fatal("switching covers did not cancel the old request immediately")
	}
	tt.Advance(pickHoverDelay)
	waitUntil(t, a, tt, "second preview", func() bool { return tt.HasText("暂停预览") })
	click(t, tt, videos[1].Title)
	if !opened.at(0).closed || !a.biliPlaying() {
		t.Fatal("opening the video did not replace the preview")
	}
}

func TestBiliPreviewOff(t *testing.T) {
	a, tt, _ := newBiliTestApp(t, &stubBiliService{})
	a.loadSettings(a.settingsFile)
	a.openModeSettings(modeBili)
	tt.Frame()
	clickScrolled(t, tt, "视频卡片悬停预览开关")
	tt.Frame()
	flushTestSettings(t, a)
	var requests atomic.Int32
	svc := &stubBiliService{recommendFn: func(context.Context, int) ([]bili.Video, error) {
		return makeBiliTestVideos("hm", 1), nil
	}, playURLFn: func(context.Context, string, int64, int) (bili.Playback, error) {
		requests.Add(1)
		return bili.Playback{}, nil
	}}
	next, view, opened := newBiliTestApp(t, svc)
	next.loadSettings(a.settingsFile)
	next.switchMode(modeBili)
	waitUntil(t, next, view, "home", func() bool { return view.HasText("测试视频 1") })
	hoverBiliCover(t, view, "测试视频 1", time.Second)
	if !next.current().BiliNoHoverPreview || requests.Load() != 0 || opened.len() != 0 || view.HasText("暂停预览") {
		t.Fatal("disabled preview did not persist")
	}
}

func TestBiliPreviewOnlyVideos(t *testing.T) {
	svc := newBiliPlaylistTestService(nil, nil, nil)
	svc.dynamicFn = func(context.Context, bili.DynamicQuery) (bili.DynamicPage, error) {
		return bili.DynamicPage{Items: []bili.Video{{Title: "文字消息", Dynamic: &bili.DynamicPost{ID: "123", Kind: "word", Text: "新动态"}}}}, nil
	}
	svc.liveRecFn = func(context.Context, int) ([]bili.LiveRoom, bool, error) {
		return []bili.LiveRoom{{RoomID: 888, Title: "直播间", LiveStatus: 1}}, false, nil
	}
	var requests atomic.Int32
	svc.detailFn = func(context.Context, string) (bili.VideoDetail, error) {
		requests.Add(1)
		return bili.VideoDetail{}, nil
	}
	svc.livePlayURLFn = func(context.Context, int64, int) (bili.LivePlayback, error) {
		requests.Add(1)
		return bili.LivePlayback{}, nil
	}
	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	waitUntil(t, a, tt, "signed in", func() bool { return a.bili.signedIn })
	for _, tc := range []struct {
		root  biliRootKind
		title string
	}{{biliRootDynamic, "文字消息"}, {biliRootLive, "直播间"}} {
		a.biliSelectRoot(tc.root)
		waitUntil(t, a, tt, tc.title, func() bool {
			_, ok := tt.Find(tc.title)
			return ok
		})
		hoverBiliCover(t, tt, tc.title, time.Second)
		if requests.Load() != 0 || opened.len() != 0 || tt.HasText("暂停预览") {
			t.Fatalf("unexpected preview for %s", tc.title)
		}
	}
}

func TestBiliPreviewCleanup(t *testing.T) {
	for _, action := range []string{"scroll", "page", "mode", "close"} {
		t.Run(action, func(t *testing.T) {
			svc := &stubBiliService{recommendFn: func(context.Context, int) ([]bili.Video, error) {
				return makeBiliTestVideos("hm", 36), nil
			}}
			a, tt, opened := newBiliTestApp(t, svc)
			a.switchMode(modeBili)
			waitUntil(t, a, tt, "home", func() bool { return tt.HasText("测试视频 1") })
			hoverBiliCover(t, tt, "测试视频 1", pickHoverDelay)
			waitUntil(t, a, tt, "preview", func() bool { return tt.HasText("暂停预览") })
			switch action {
			case "scroll":
				r, _ := tt.Find("测试视频 1")
				tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 1200)
				tt.Advance(200 * time.Millisecond)
				tt.Frame()
			case "page":
				a.biliSelectRoot(biliRootPopular)
				tt.Frame()
			case "mode":
				a.switchMode(modeDouyin)
			case "close":
				a.biliClose()
			}
			if !opened.at(0).closed {
				t.Fatal("preview still open")
			}
		})
	}
}
