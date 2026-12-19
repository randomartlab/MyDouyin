package livehub

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/live"
)

// #767: each signed-in account reports the followed rooms on air, and a
// platform that fails says so without hiding the others' rooms.
func TestHubAccountFollows(t *testing.T) {
	douyuBody := `{"error":0,"data":{"list":[
		{"room_id":"5526219","room_name":"冲王者","nickname":"南波儿","avatar_small":"https://a/1.png","room_src":"https://c/1.jpg","game_name":"英雄联盟","show_status":1,"videoLoop":0},
		{"room_id":"88","room_name":"休息","nickname":"下播的","show_status":2,"videoLoop":0},
		{"room_id":"99","room_name":"录播","nickname":"轮播的","show_status":1,"videoLoop":1}
	]}}`
	var douyuCookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wgapi/livenc/liveweb/follow/list" {
			http.NotFound(w, r)
			return
		}
		douyuCookie = r.Header.Get("Cookie")
		_, _ = w.Write([]byte(douyuBody))
	}))
	defer srv.Close()

	dyc, err := dy.NewAt(t.TempDir(), &http.Transport{})
	if err != nil {
		t.Fatal(err)
	}
	sb := &stubBiliService{loggedIn: true, following: []bili.LiveRoom{
		{RoomID: 5566, UName: "英雄联盟赛事", Title: "LPL", AreaName: "英雄联盟", Cover: "https://b/c.jpg", LiveStatus: 1},
	}}
	cookies := map[live.Platform]string{live.PlatformHuya: "udb_uid=1", live.PlatformDouyu: "acf_auth=x"}
	h, err := New(Config{
		HTTPClient:   srv.Client(),
		Bili:         sb,
		Douyin:       dyc,
		HuyaCookies:  func() string { return cookies[live.PlatformHuya] },
		DouyuCookies: func() string { return cookies[live.PlatformDouyu] },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Douyu().WebBaseURL = srv.URL

	got := byPlatform(h.AccountFollows(context.Background()))
	if f := got[live.PlatformHuya]; f.Sync != live.FollowUnsupported || len(f.Rooms) != 0 {
		t.Fatalf("huya = %+v", f)
	}
	if f := got[live.PlatformDouyu]; f.Sync != live.FollowSynced || len(f.Rooms) != 1 || douyuCookie != "acf_auth=x" {
		t.Fatalf("douyu = %+v cookie=%q", f, douyuCookie)
	} else if r := f.Rooms[0]; r.RoomID != "5526219" || r.Anchor != "南波儿" || r.Title != "冲王者" || r.Category != "英雄联盟" || r.State != live.StateLive {
		t.Fatalf("douyu room = %+v", r)
	}
	if f := got[live.PlatformBili]; f.Sync != live.FollowSynced || len(f.Rooms) != 1 || f.Rooms[0].RoomID != "5566" || f.Rooms[0].Anchor != "英雄联盟赛事" {
		t.Fatalf("bili = %+v", f)
	}
	if f := got[live.PlatformDouyin]; f.Sync != live.FollowSignedOut {
		t.Fatalf("signed-out douyin = %+v", f)
	}

	// Douyu's login expired and Bilibili's request died: both say why, and
	// neither passes for an account that follows nobody.
	douyuBody = `{"code":-1,"error":-1,"msg":"用户未登陆或token已过期"}`
	sb.followErr = errors.New("proxyconnect tcp: dial tcp 127.0.0.1:7890: connect: connection refused")
	got = byPlatform(h.AccountFollows(context.Background()))
	if f := got[live.PlatformDouyu]; f.Sync != live.FollowFailed || f.Err == nil || len(f.Rooms) != 0 {
		t.Fatalf("expired douyu = %+v", f)
	}
	if f := got[live.PlatformBili]; f.Sync != live.FollowFailed || f.Err != sb.followErr {
		t.Fatalf("unreachable bili = %+v", f)
	}
	if f := got[live.PlatformHuya]; f.Sync != live.FollowUnsupported {
		t.Fatalf("huya after others failed = %+v", f)
	}

	// Signed out everywhere: nothing is asked.
	cookies = nil
	sb.loggedIn = false
	for _, f := range h.AccountFollows(context.Background()) {
		if f.Sync != live.FollowSignedOut {
			t.Fatalf("signed out: %+v", f)
		}
	}
}

func byPlatform(fs []live.AccountFollows) map[live.Platform]live.AccountFollows {
	m := make(map[live.Platform]live.AccountFollows, len(fs))
	for _, f := range fs {
		m[f.Platform] = f
	}
	return m
}

type desktopFollowProvider struct {
	*desktopTestProvider
	result live.AccountFollows
	calls  int
}

func (p *desktopFollowProvider) AccountFollows(ctx context.Context) live.AccountFollows {
	p.calls++
	if ctx.Err() != nil {
		return live.AccountFollows{Err: ctx.Err()}
	}
	return p.result
}

func TestHubAccountFollowsDesktopOptIn(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	bare, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	got := bare.AccountFollows(t.Context())
	want := []live.Platform{live.PlatformHuya, live.PlatformDouyu, live.PlatformBili, live.PlatformDouyin}
	if len(got) != len(want) {
		t.Fatalf("default answers=%+v", got)
	}
	for i, p := range want {
		if got[i].Platform != p {
			t.Fatalf("default order=%+v", got)
		}
	}
	yt := &desktopFollowProvider{desktopTestProvider: &desktopTestProvider{platform: live.PlatformYouTube}, result: live.AccountFollows{
		Platform: live.PlatformHuya, Sync: live.FollowSynced, Rooms: []live.RoomStatus{{RoomID: "UC1234567890123456789012", RealRoomID: "live0000001", State: live.StateLive}},
	}}
	rogue := &desktopFollowProvider{desktopTestProvider: &desktopTestProvider{platform: live.PlatformHuya}}
	h, err := New(Config{DesktopProviders: []live.Provider{yt, rogue}})
	if err != nil {
		t.Fatal(err)
	}
	got = h.AccountFollows(t.Context())
	if len(got) != 5 || got[4].Platform != live.PlatformYouTube || got[4].Sync != live.FollowSynced || len(got[4].Rooms) != 1 || yt.calls != 1 || rogue.calls != 0 {
		t.Fatalf("desktop answers=%+v calls=%d rogue=%d", got, yt.calls, rogue.calls)
	}
	yt.result.Err = errors.New("request failed")
	got = h.AccountFollows(t.Context())
	if got[4].Sync != live.FollowFailed || got[4].Err != yt.result.Err || len(got[4].Rooms) != 0 {
		t.Fatalf("failed desktop=%+v", got[4])
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := h.AccountFollows(ctx); got[4].Sync != live.FollowFailed || !errors.Is(got[4].Err, context.Canceled) {
		t.Fatalf("canceled desktop=%+v", got[4])
	}
	withoutOptional, err := New(Config{DesktopProviders: []live.Provider{&desktopTestProvider{platform: live.PlatformYouTube}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := withoutOptional.AccountFollows(t.Context()); len(got) != 4 {
		t.Fatalf("provider without optional method=%+v", got)
	}
}
