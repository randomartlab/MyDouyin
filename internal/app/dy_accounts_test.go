package app

import (
	"testing"

	"douyin/internal/dy"
)

// A switch leaves nothing of the account before: its profile, its lists,
// and what its 关注 and 推荐 loaded, which load anew for the next (#167).
func TestAccountSwitchDropsTheAccountBefore(t *testing.T) {
	none := func() ([]dy.Video, error) { return nil, nil }
	a := withRoots(&app{pages: []*page{stub("推荐", 2)}, launchPage: "feed"})
	a.feed.next, a.picks.next = none, none
	a.follow = stub("关注", 3)
	a.follow.restart = func() dy.Pager[dy.Video] { return none }
	a.tabPages = map[int]*page{0: a.picks}
	mine := stub("作品", 1)
	a.mine = map[string]*page{"作品": mine}
	a.pages = []*page{mine, stub("@某人", 1)}
	a.mineFrom = []*page{a.feed}
	a.me, a.follows, a.unread, a.signedIn = dy.User{ID: "secA", Name: "大号"}, []dy.User{{ID: "x"}}, 3, true
	a.followState = map[string]int{"x": 1}
	a.notes = &notes{}

	a.resetAccount()

	if a.me.ID != "" || a.follows != nil || a.mine != nil || a.mineFrom != nil || a.followState != nil || a.unread != 0 || a.signedIn || a.notes != nil {
		t.Fatalf("account state kept: me %+v follows %v mine %v mineFrom %v followState %v unread %d signedIn %v", a.me, a.follows, a.mine, a.mineFrom, a.followState, a.unread, a.signedIn)
	}
	if len(a.pages) != 1 || a.pages[0] != a.feed {
		t.Fatalf("pages after the switch: %d, first %q; want 推荐, the 默认首页, alone in place of 我的", len(a.pages), a.pages[0].title)
	}
	if len(a.follow.list) != 0 || len(a.feed.list) != 0 {
		t.Fatalf("关注 kept %d videos, 推荐 %d, of the account before", len(a.follow.list), len(a.feed.list))
	}
	if a.acctGen != 1 {
		t.Fatalf("acctGen %d: answers asked for the account before would land", a.acctGen)
	}
}

// Whatever root was open, the next account opens on the 默认首页 chosen in
// the settings, and asks for its first screen, not on 精选 (#836).
func TestAccountChangeOpensOnTheDefaultHome(t *testing.T) {
	none := func() ([]dy.Video, error) { return nil, nil }
	fresh := func(title string, grid bool) *page {
		return &page{title: title, grid: grid, next: none, restart: func() dy.Pager[dy.Video] { return none }}
	}
	for _, launch := range launchPages {
		for _, from := range []string{"我的", "精选", "推荐", "关注", "引力场"} {
			a := &app{launchPage: launch.value}
			a.feed, a.picks, a.follow = fresh("推荐", false), fresh("精选", true), fresh("关注", true)
			a.home, a.orbitPicks = &page{title: "引力场", grid: true}, fresh("引力场·精选", true)
			a.tabPages = map[int]*page{0: a.picks}
			mine := stub("作品", 1)
			a.mine = map[string]*page{"作品": mine}
			a.pages = []*page{map[string]*page{"我的": mine, "精选": a.picks, "推荐": a.feed, "关注": a.follow, "引力场": a.home}[from], stub("@某人", 1)}

			a.resetAccount()

			want := a.launchRoot()
			if len(a.pages) != 1 || a.pages[0] != want {
				t.Fatalf("默认首页 %s, switched from %s: opens on %q (%d pages)", launch.label, from, a.pages[0].title, len(a.pages))
			}
			first := want
			if want == a.home {
				first = a.orbitPicks
			}
			if !first.fetching {
				t.Fatalf("默认首页 %s, switched from %s: %q does not ask for its first screen", launch.label, from, first.title)
			}
		}
	}
}

// Back from TikTok with no Douyin state kept, 抖音 opens on its 默认首页 too.
func TestDouyinBackFromTikTokOpensOnTheDefaultHome(t *testing.T) {
	for _, launch := range launchPages {
		a := &app{launchPage: launch.value, feed: stub("推荐", 1), picks: stub("精选", 1), home: stub("引力场", 0)}
		a.pages = []*page{stub("TikTok", 1)}
		a.swapVideoState(false)
		if len(a.pages) != 1 || a.pages[0] != a.launchRoot() {
			t.Fatalf("默认首页 %s: back from TikTok opens on %q", launch.label, a.pages[0].title)
		}
	}
}
