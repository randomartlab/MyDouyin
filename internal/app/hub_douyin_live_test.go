package app

import (
	"context"
	"testing"

	"douyin/internal/dy"
	"douyin/internal/hub"

	"github.com/egoist/mygo/ui"
)

func TestHubDouyinLiveHistoryMissingID(t *testing.T) {
	a := newHubApp(t)
	a.hubOpenItem(hub.Item{Source: hub.Douyin, Live: true})
	if a.toast != "缺少有效的直播间编号" {
		t.Fatalf("toast = %q", a.toast)
	}
}

func TestHubDouyinLiveHistory(t *testing.T) {
	for _, tc := range []struct {
		name, toast string
		err         error
	}{
		{"playing", "", nil},
		{"ended", "主播已下播", dy.ErrLiveEnded},
		{"failed", "无法解析直播间，请稍后重试", context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newHubApp(t)
			a.hubUI = hubUIState{open: true, items: dyHubItems([]dy.Video{{Desc: "历史直播", Live: &dy.Live{RoomID: "123", WebRID: "9001"}}}, hub.Douyin)}
			a.fetchLiveRoom = func(_ context.Context, rid string) (dy.Video, error) {
				if rid != "9001" {
					t.Errorf("room = %q", rid)
				}
				return dy.Video{Author: "主播", Live: &dy.Live{WebRID: rid, HLS: "https://live.test/current.m3u8"}}, tc.err
			}
			a.openLive = func(_ context.Context, url string, _ bool) (players, error) {
				if url != "https://live.test/current.m3u8" {
					t.Errorf("stream = %q", url)
				}
				vp, err := ui.NewVideoPlayer(still{})
				return players{vp: vp}, err
			}
			tt := newTester(a)
			tt.Frame()
			if err := tt.Click("历史直播"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			drain(t, a, func() bool { return a.toast != "" || len(a.pages) > 1 && !a.cur().list[0].loading })
			if a.toast != tc.toast {
				t.Fatalf("toast = %q, want %q", a.toast, tc.toast)
			}
			if tc.toast == "" {
				defer a.back()
				s := a.cur().list[0]
				if s.v.Live == nil || s.v.Live.WebRID != "9001" || s.vp == nil {
					t.Fatalf("live playback failed: %v", s.err)
				}
			} else if len(a.pages) != 1 {
				t.Fatal("opened unplayable room")
			}
		})
	}
}
