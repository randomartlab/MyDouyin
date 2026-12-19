package app

import (
	"errors"
	"net/url"
	"testing"

	livepkg "douyin/internal/live"
)

func liveChannelIDs(chs []livepkg.Channel) (subscribed, followed []string) {
	for _, ch := range chs {
		if ch.FromAccount {
			followed = append(followed, string(ch.Platform)+":"+ch.RoomID)
		} else {
			subscribed = append(subscribed, string(ch.Platform)+":"+ch.RoomID)
		}
	}
	return subscribed, followed
}

// #767: with accounts signed in, the rooms they follow that are on air show
// beside the subscriptions, once each, and syncing never rewrites the
// subscriptions the user added or removed.
func TestMyLiveListsSignedInAccountsFollowedRooms(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()
	l := env.a.ml

	env.backend.follows = []livepkg.AccountFollows{
		{Platform: livepkg.PlatformHuya, Sync: livepkg.FollowUnsupported},
		{Platform: livepkg.PlatformDouyu, Sync: livepkg.FollowFailed, Err: &url.Error{Op: "Get", URL: "https://www.douyu.com/wgapi/livenc/liveweb/follow/list",
			Err: errors.New("proxyconnect tcp: dial tcp 127.0.0.1:7890: connect: connection refused")}},
		{Platform: livepkg.PlatformBili, Sync: livepkg.FollowSynced, Rooms: []livepkg.RoomStatus{
			{Platform: livepkg.PlatformBili, RoomID: "5566", RealRoomID: "5566", Anchor: "英雄联盟赛事", Title: "LPL 总决赛", Category: "英雄联盟", State: livepkg.StateLive},
			{Platform: livepkg.PlatformBili, RoomID: "1001", RealRoomID: "1001", Anchor: "已订阅的主播", Title: "已订阅", State: livepkg.StateLive},
		}},
	}
	if _, _, err := l.follows.Add(livepkg.Channel{Platform: livepkg.PlatformBili, RoomID: "1001", Name: "本地备注", RemarkLocked: true}); err != nil {
		t.Fatal(err)
	}
	env.a.liveRefreshStatuses()
	env.settle()

	subscribed, followed := liveChannelIDs(l.filteredChannels())
	if len(subscribed) != 1 || subscribed[0] != "bilibili:1001" || len(followed) != 1 || followed[0] != "bilibili:5566" {
		t.Fatalf("subscribed=%v followed=%v", subscribed, followed)
	}
	if live, total := l.liveCounts(); live != 2 || total != 2 {
		t.Fatalf("counts = %d/%d, want 2/2", live, total)
	}
	for _, want := range []string{"英雄联盟赛事", "账号关注", "开播 2/2",
		"斗鱼关注读取失败：网络请求失败，如开着系统代理，请检查代理是否可用后点刷新",
		"虎牙账号的关注暂不能自动读取，请搜索主播或粘贴直播间链接添加订阅"} {
		if !env.tt.HasText(want) {
			t.Fatalf("sidebar lacks %q", want)
		}
	}
	if acct := l.filteredChannels()[1]; acct.Group != "LOL" {
		t.Fatalf("followed room filed under %q, want LOL by its category", acct.Group)
	}

	// Subscribing a followed room moves it into the subscriptions, once.
	env.a.liveSubscribeSearchRoom(livepkg.SearchRoom{Platform: livepkg.PlatformBili, RoomID: "5566", Anchor: "英雄联盟赛事", State: livepkg.StateLive})
	env.settle()
	if subscribed, followed = liveChannelIDs(l.filteredChannels()); len(subscribed) != 2 || len(followed) != 0 {
		t.Fatalf("after subscribing: subscribed=%v followed=%v", subscribed, followed)
	}

	// Removing a subscription stays removed through the next sync; the room
	// is still listed while the account follows it and it is on air.
	local, _ := l.isChannelSubscribed(livepkg.PlatformBili, "1001")
	if _, err := l.follows.Remove(local.ID); err != nil {
		t.Fatal(err)
	}
	env.a.liveRefreshStatuses()
	env.settle()
	if _, still := l.isChannelSubscribed(livepkg.PlatformBili, "1001"); still {
		t.Fatal("a sync put back a removed subscription")
	}
	if _, followed = liveChannelIDs(l.filteredChannels()); len(followed) != 1 || followed[0] != "bilibili:1001" {
		t.Fatalf("followed after removal = %v", followed)
	}
}

// #767: an empty list says what the signed-in accounts answered instead of
// "no followed streamers", which read as if the login did nothing.
func TestMyLiveEmptyListExplainsAccountFollows(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()
	l := env.a.ml
	if !env.tt.HasText("还没有关注主播") || !env.tt.HasText("登录平台账号后，账号里关注的开播主播会自动显示在这里；也可以在上方输入主播/游戏名搜索全网直播，或粘贴直播间链接") {
		t.Fatal("signed out: missing how-to hint")
	}

	l.cookieMu.Lock()
	l.douyuLoggedIn = true
	l.cookieMu.Unlock()
	env.backend.follows = []livepkg.AccountFollows{{Platform: livepkg.PlatformDouyu, Sync: livepkg.FollowFailed, Err: errors.New("douyu: follow list: 用户未登陆或token已过期")}}
	env.a.liveResyncAccounts()
	env.settle()
	if env.tt.HasText("还没有关注主播") || !env.tt.HasText("没能读取账号关注的主播") ||
		!env.tt.HasText("斗鱼关注读取失败：登录已失效，请点「账号」重新登录") {
		t.Fatal("failed sync passes for an empty follow list")
	}

	env.backend.follows = []livepkg.AccountFollows{{Platform: livepkg.PlatformDouyu, Sync: livepkg.FollowSynced}}
	env.a.liveResyncAccounts()
	env.settle()
	if !env.tt.HasText("账号关注的主播都还没开播") || env.tt.HasText("没能读取账号关注的主播") {
		t.Fatal("synced account with nobody live: wrong empty text")
	}
}
