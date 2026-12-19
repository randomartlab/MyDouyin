package app

import (
	"context"
	"testing"
	"time"

	livepkg "douyin/internal/live"
	"douyin/internal/live/livehub"
	"douyin/internal/yt"
)

type accountSyncLiveBackend struct {
	*stubLiveBackend
	hub *livehub.Hub
}

func (b *accountSyncLiveBackend) AccountFollows(ctx context.Context) []livepkg.AccountFollows {
	return b.hub.AccountFollows(ctx)
}

func TestMyLiveYouTubeAccountSubscriptionUsesSharedService(t *testing.T) {
	env := newMyLiveTestEnv(t)
	const channelID = "UC1234567890123456789012"
	svc := &stubYTService{hasSession: true, subsFn: func(context.Context, string) (yt.FeedPage, error) {
		return yt.FeedPage{Items: []yt.Video{{ID: "live0000001", ChannelID: channelID, Author: "Shared subscription", Title: "Live from account", IsLive: true}}}, nil
	}}
	env.a.newYTService = func(yt.Config) yt.Service { return svc }
	env.a.newLiveService = func(_ livehub.Config, hub *livehub.Hub) liveService {
		return &accountSyncLiveBackend{stubLiveBackend: env.backend, hub: hub}
	}
	t.Cleanup(env.a.ytClose)
	env.a.switchMode(modeLive)
	env.a.ml.platformFilter = livepkg.PlatformYouTube
	waitYTPost(t, env.a, env.tt, func() bool { return len(env.a.ml.account.channels) == 1 })
	if !env.tt.HasText("Shared subscription") || len(env.a.ml.follows.List()) != 0 {
		t.Fatal("shared account subscriptions did not reach MyLive through its registered provider")
	}
	svc.mu.Lock()
	svc.hasSession = false
	svc.mu.Unlock()
	env.a.liveReloadPlatformCells(livepkg.PlatformYouTube)
	env.settle()
	if len(env.a.ml.account.channels) != 0 || !env.tt.HasText(tl("登录 YouTube 后自动读取订阅")) {
		t.Fatal("signed-out account retained its live subscription rows")
	}
}

func TestMyLiveYouTubePartialSubscriptions(t *testing.T) {
	env := newLiveAccountEnv(t, &stubYTService{hasSession: true})
	env.backend.follows = []livepkg.AccountFollows{{Platform: livepkg.PlatformYouTube, Sync: livepkg.FollowSynced, Partial: true, Rooms: []livepkg.RoomStatus{{
		Platform: livepkg.PlatformYouTube, RoomID: "UC1234567890123456789012", RealRoomID: "live0000001", Anchor: "Partial channel", State: livepkg.StateLive,
	}}}}
	env.a.liveResyncAccounts()
	env.settle()
	if !env.tt.HasText("Partial channel") || !env.tt.HasText(tl("YouTube 订阅已达到本次读取上限，仅显示部分直播")) {
		t.Fatal("missing partial subscription row or notice")
	}
}

func TestMyLiveYouTubeAccountSubscriptionRows(t *testing.T) {
	env := newLiveAccountEnv(t, &stubYTService{hasSession: true})
	l := env.a.ml
	l.platformFilter = livepkg.PlatformYouTube
	const channelID = "UC1234567890123456789012"
	env.backend.follows = []livepkg.AccountFollows{{Platform: livepkg.PlatformYouTube, Sync: livepkg.FollowSynced, Rooms: []livepkg.RoomStatus{{
		Platform: livepkg.PlatformYouTube, RoomID: channelID, RealRoomID: "live0000001", Anchor: "Subscribed live channel", Title: "Live now", State: livepkg.StateLive,
	}}}}
	env.a.liveResyncAccounts()
	env.settle()
	rows := l.filteredChannels()
	if len(rows) != 1 || !rows[0].FromAccount || rows[0].RoomID != channelID || !env.tt.HasText("Subscribed live channel") {
		t.Fatalf("account subscription not shown: %+v", rows)
	}
	if len(l.follows.List()) != 0 {
		t.Fatal("account sync persisted a local subscription")
	}
	if drag := l.channelDrag(rows[0]); drag.VideoID != "live0000001" {
		t.Fatalf("account row drag lost its broadcast: %+v", drag)
	}
	if err := env.tt.Click("Subscribed live channel"); err != nil {
		t.Fatal(err)
	}
	env.settle()
	env.backend.mu.Lock()
	request := env.backend.lastRequest
	env.backend.mu.Unlock()
	if request.RoomID != channelID || request.VideoID != "live0000001" {
		t.Fatalf("account row opened a different broadcast: %+v", request)
	}
	if _, _, err := l.follows.Add(livepkg.Channel{Platform: livepkg.PlatformYouTube, RoomID: channelID, Name: "Local name", RemarkLocked: true}); err != nil {
		t.Fatal(err)
	}
	env.a.liveResyncAccounts()
	env.settle()
	rows = l.filteredChannels()
	if len(rows) != 1 || rows[0].FromAccount || rows[0].Name != "Local name" {
		t.Fatalf("account sync duplicated or renamed local follow: %+v", rows)
	}
	if drag := l.channelDrag(rows[0]); drag.VideoID != "" {
		t.Fatalf("account sync pinned a local follow to an old broadcast: %+v", drag)
	}
}

func TestMyLiveYouTubeAccountSubscriptionEmptyStates(t *testing.T) {
	env := newLiveAccountEnv(t, &stubYTService{hasSession: true})
	l := env.a.ml
	l.platformFilter = livepkg.PlatformYouTube
	for _, tc := range []struct {
		name   string
		result livepkg.AccountFollows
		want   string
	}{
		{"synced", livepkg.AccountFollows{Platform: livepkg.PlatformYouTube, Sync: livepkg.FollowSynced}, "YouTube 订阅列表暂无直播"},
		{"failed", livepkg.AccountFollows{Platform: livepkg.PlatformYouTube, Sync: livepkg.FollowFailed, Err: yt.ErrNeedLogin}, "没能读取 YouTube 订阅"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env.backend.follows = []livepkg.AccountFollows{tc.result}
			env.a.liveResyncAccounts()
			env.settle()
			if !env.tt.HasText(tl(tc.want)) || env.tt.HasText(tl("没有匹配的订阅直播间")) {
				t.Fatalf("filtered empty state is misleading: %v", env.tt.Texts())
			}
			if tc.name == "failed" && !env.tt.HasText(tl("登录已失效，请点「账号」重新登录")) {
				t.Fatal("expired OAuth did not offer sign-in recovery")
			}
		})
	}
	l.checking = true
	env.tt.Frame()
	if !env.tt.HasText(tl("正在读取 YouTube 订阅…")) {
		t.Fatal("missing subscription loading state")
	}
	l.checking = false
}

func TestMyLiveYouTubeAccountSubscriptionChangeCancelsAndDropsOldRows(t *testing.T) {
	env := newLiveAccountEnv(t, &stubYTService{hasSession: true})
	l := env.a.ml
	l.platformFilter = livepkg.PlatformYouTube
	old := []livepkg.AccountFollows{{Platform: livepkg.PlatformYouTube, Sync: livepkg.FollowSynced, Rooms: []livepkg.RoomStatus{{
		Platform: livepkg.PlatformYouTube, RoomID: "UC1234567890123456789012", Anchor: "Old account", State: livepkg.StateLive,
	}}}}
	l.account.update(old, l.follows.Groups(), l.statuses)
	started, canceled := make(chan struct{}), make(chan struct{})
	env.backend.followsFn = func(ctx context.Context) []livepkg.AccountFollows {
		close(started)
		<-ctx.Done()
		close(canceled)
		return old // A late response must not restore the old account's rows.
	}
	env.a.liveRefreshStatuses()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("subscription lookup did not start")
	}
	env.backend.mu.Lock()
	env.backend.followsFn = nil
	env.backend.follows = []livepkg.AccountFollows{{Platform: livepkg.PlatformYouTube, Sync: livepkg.FollowSynced}}
	env.backend.mu.Unlock()
	env.a.liveReloadPlatformCells(livepkg.PlatformYouTube)
	if len(l.account.channels) != 0 {
		t.Fatal("account change retained the previous account's rows")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("account change did not cancel the old request")
	}
	env.settle()
	if len(l.filteredChannels()) != 0 || !env.tt.HasText(tl("YouTube 订阅列表暂无直播")) {
		t.Fatal("late subscription response overwrote the new account")
	}
}
