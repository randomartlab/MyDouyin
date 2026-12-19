package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

type stubBiliCollections struct {
	*stubBiliService
	cols       []bili.Collection
	season     []bili.Video
	folder     []bili.Video
	foldersErr error
	videosErr  error
}

func (s *stubBiliCollections) CollectedFolders(context.Context) ([]bili.Collection, error) {
	return s.cols, s.foldersErr
}

func (s *stubBiliCollections) CollectionVideos(_ context.Context, col bili.Collection) (bili.Collection, []bili.Video, error) {
	if col.Season {
		col.Title, col.Count = "剪辑入门", len(s.season)
		col.Owner = bili.Author{MID: 99, Name: "剪辑师"}
		return col, s.season, s.videosErr
	}
	return col, s.folder, s.videosErr
}

func newBiliCollectionsService() *stubBiliCollections {
	videos := makeBiliTestVideos("co", 4)
	videos[3].Title = "订阅夹里的视频"
	return &stubBiliCollections{
		stubBiliService: newBiliPlaylistTestService(videos, nil, nil),
		cols: []bili.Collection{
			{ID: 42, Season: true, Title: "剪辑"},
			{ID: 42, Title: "音乐"},
		},
		season: videos[:3],
		folder: videos[3:],
	}
}

func openBiliCollections(t *testing.T, svc bili.Service) (*app, *ui.Tester) {
	t.Helper()
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "signed in", func() bool { return a.bili.authChecked && a.bili.signedIn })
	click(t, tt, "我的")
	click(t, tt, "合集与订阅")
	return a, tt
}

func TestBiliCollectionsWithoutService(t *testing.T) {
	defer setUILang("")
	_, tt := openBiliCollections(t, newBiliPlaylistTestService(nil, nil, nil))
	setUILang(langEnglish)
	tt.SetSize(minWinW, minWinH)
	tt.Frame()
	if !tt.HasText("Collections & Subscriptions") || !tt.HasText("No saved collections or subscriptions yet") {
		t.Fatalf("missing empty state: %q", tt.Texts())
	}
	if btn, ok := tt.Access("Refresh"); !ok || btn.Bounds.X+btn.Bounds.W >= minWinW {
		t.Fatalf("missing or clipped refresh button: %+v", btn.Bounds)
	}
}

func TestBiliCollectionsSwitchAndRefresh(t *testing.T) {
	t.Parallel()
	svc := newBiliCollectionsService()
	a, tt := openBiliCollections(t, svc)
	waitUntil(t, a, tt, "first season", func() bool { return tt.HasText(svc.season[0].Title) })
	if !tt.HasText("合集 · 剪辑入门 (3)") || !tt.HasText("订阅夹 · 音乐") {
		t.Fatalf("missing collection labels: %q", tt.Texts())
	}
	click(t, tt, "UP 主 · 剪辑师")
	if p := a.bili.top(); p == nil || p.space == nil || p.space.mid != 99 {
		t.Fatalf("expected uploader 99, got %+v", p)
	}
	a.biliPop()
	tt.Frame()
	click(t, tt, "订阅夹 · 音乐")
	waitUntil(t, a, tt, "folder with same ID", func() bool { return tt.HasText("订阅夹里的视频") })
	if tt.HasText(svc.season[0].Title) || tt.HasText("UP 主 · 剪辑师") {
		t.Fatalf("season still visible after switch: %q", tt.Texts())
	}

	svc.cols[1].Title = "音乐更新"
	svc.folder = []bili.Video{{BVID: "BV1music", Title: "新曲"}}
	click(t, tt, "刷新")
	waitUntil(t, a, tt, "refreshed folder and videos", func() bool {
		return tt.HasText("订阅夹 · 音乐更新") && tt.HasText("新曲") && !tt.HasText("订阅夹里的视频")
	})
	svc.cols = svc.cols[:1]
	click(t, tt, "刷新")
	waitUntil(t, a, tt, "removed folder falls back to first season", func() bool {
		return tt.HasText(svc.season[0].Title) && !tt.HasText("订阅夹 · 音乐更新")
	})
}

func TestBiliCollectionPlaylist(t *testing.T) {
	t.Parallel()
	svc := newBiliCollectionsService()
	a, tt := openBiliCollections(t, svc)
	a.autoNext = true
	a.biliAutoNext = true // B 站 has its own 连播 (#949)
	waitUntil(t, a, tt, "season videos", func() bool { return tt.HasText(svc.season[1].Title) })
	for _, tc := range []struct {
		label string
		order biliPlayOrder
		queue []int
		pos   int
	}{
		{svc.season[1].Title, biliPlayOrderSeq, []int{0, 1, 2}, 1},
		{"播放全部", biliPlayOrderSeq, []int{0, 1, 2}, 0},
		{"倒序播放", biliPlayOrderReverse, []int{2, 1, 0}, 0},
		{"随机播放", biliPlayOrderShuffle, []int{0, 1, 2}, 0},
	} {
		click(t, tt, tc.label)
		click(t, tt, "播放列表")
		waitUntil(t, a, tt, tc.label, func() bool {
			return a.biliPlaying() && a.bili.player.pl.vp != nil && tt.HasText("剪辑入门")
		})
		bp := a.bili.player
		pl := bp.playlist
		if pl == nil || pl.order != tc.order || pl.pos != tc.pos || pl.hasMore {
			t.Fatalf("%s: unexpected playlist %+v", tc.label, pl)
		}
		queue := slices.Clone(pl.queue)
		if tc.order == biliPlayOrderShuffle {
			slices.Sort(queue)
		}
		if !slices.Equal(queue, tc.queue) || bp.video.BVID != svc.season[pl.queue[tc.pos]].BVID {
			t.Fatalf("%s: queue %v, playing %s", tc.label, pl.queue, bp.video.BVID)
		}
		next := svc.season[pl.queue[tc.pos+1]].BVID
		a.biliFinish(bp, time.Minute, time.Minute)
		waitUntil(t, a, tt, "auto-next after "+tc.label, func() bool {
			return a.bili.player != nil && a.bili.player.video.BVID == next
		})
		a.biliPop()
		tt.Frame()
	}
}

func TestBiliCollectionsRetryAndEmpty(t *testing.T) {
	t.Parallel()
	svc := newBiliCollectionsService()
	svc.foldersErr = errors.New("列表加载失败")
	a, tt := openBiliCollections(t, svc)
	waitUntil(t, a, tt, "list error", func() bool { return tt.HasText("列表加载失败") })
	svc.foldersErr = nil
	svc.videosErr = errors.New("视频加载失败")
	click(t, tt, "重试")
	waitUntil(t, a, tt, "videos error", func() bool { return tt.HasText("视频加载失败") })
	svc.videosErr = nil
	click(t, tt, "重试")
	waitUntil(t, a, tt, "videos after retry", func() bool { return tt.HasText(svc.season[0].Title) })
	svc.cols = nil
	click(t, tt, "刷新")
	waitUntil(t, a, tt, "empty collections", func() bool { return tt.HasText("暂无收藏的合集与订阅") })
}
