package app

import (
	"strconv"
	"testing"
	"time"

	"douyin/internal/hub"
	"douyin/internal/plugin"
)

func homePreloadEnv(t *testing.T, count int, option, second string) (*pluginTestEnv, *pluginApp) {
	t.Helper()
	env := newPluginTestEnv(t)
	t.Cleanup(func() { hub.UnregisterSource("shelves") })
	t.Cleanup(env.a.pluginsClose)
	_, err := env.a.applyInstalledBundle(plugin.Bundle{
		ID: "shelves",
		ManifestJSON: []byte(`{"id":"shelves","version":"1.0.0","name":"Shelves","label":"书架",
			"group":"short_video","entry":"plugin.ts","capabilities":["home"],` + option + `
			"channels":[{"id":"home","title":"推荐","kind":"shelves"}]}`),
		Files: map[string][]byte{"plugin.ts": []byte(`
			function page(id, cards, next) {
				return {sections:[{id, title:id, cards}], next_cursor:next, has_more:!!next};
			}
			export function homeFeed(cursor) {
				if (!cursor) {
					const cards = Array.from({length:` + strconv.Itoa(count) + `}, (_, i) => ({id:"n"+i, title:"作品"+i}));
					if (cards.length) cards[0].work_id = "original";
					return page("首批", cards, "next");
				}
				if (!host.kvGet("tried")) {
					host.kvSet("tried", "1");
					` + second + `
				}
				return page("续页", [{id:"last", title:"来自"+cursor}], "");
			}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	env.a.toast = "" // The installation toast would cover the footer button.
	env.a.switchMode(pluginMode("shelves"))
	p := env.a.activePlugin()
	env.wait(t, "first page", func() bool { return p.homeLoaded })
	if count > 0 && p.homeScroll.MaxY <= 1000 {
		t.Fatalf("need a long feed, max scroll = %.0f", p.homeScroll.MaxY)
	}
	return env, p
}

func TestPluginHomePreloadOptIn(t *testing.T) {
	for _, tc := range []struct {
		name, option string
		early        bool
	}{
		{"omitted", "", false},
		{"disabled", `"homePreload":false,`, false},
		{"enabled", `"homePreload":true,`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, p := homePreloadEnv(t, 64, tc.option, "")
			tt := env.tt
			tt.Scroll(640, 400, 0, p.homeScroll.MaxY-1000)
			tt.Advance(time.Second)
			if p.homeLoading || !p.homeHasMore {
				t.Fatal("requested another page far from the end")
			}
			tt.Scroll(640, 400, 0, 600)
			tt.Frame()
			tt.Advance(time.Second)
			if p.homeLoading != tc.early {
				t.Fatalf("with %.0f DIP left, loading=%v, want %v", p.homeScroll.MaxY-p.homeScroll.Y, p.homeLoading, tc.early)
			}
			// The standard footer must still load for plugins without preloading.
			tt.Scroll(640, 400, 0, 500)
			tt.Advance(time.Second)
			env.wait(t, "next page", func() bool { return tt.HasText("来自next") })
		})
	}
}

func TestPluginHomePreloadStops(t *testing.T) {
	for _, tc := range []struct {
		name, second, button, cursor string
	}{
		{"same cursor", `return page("新分区", [{id:"new", title:"新作"}], "next");`, "加载更多", "next"},
		{"same work", `return page("新分区", [{id:"rotated", work_id:"original", title:"作品0"}], "third");`, "加载更多", "third"},
		{"empty", `return page("空分区", [], "third");`, "加载更多", "third"},
		{"failure via footer", `throw new Error("临时断网");`, "加载更多", "next"},
		{"failure", `throw new Error("临时断网");`, "重试", "next"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, p := homePreloadEnv(t, 64, `"homePreload":true,`, tc.second)
			tt := env.tt
			tt.Scroll(640, 400, 0, p.homeScroll.MaxY-400)
			tt.Frame()
			y := p.homeScroll.Y
			if !p.homeLoading {
				t.Fatal("expected a pending page")
			}
			env.wait(t, "page response", func() bool { return !p.homeLoading })
			if p.homeScroll.Y != y || !tt.HasText("作品1") {
				t.Fatalf("lost existing page or offset: %.1f -> %.1f", y, p.homeScroll.Y)
			}
			tt.Scroll(640, 400, 0, p.homeScroll.MaxY)
			tt.Advance(time.Second)
			if p.homeLoading || !p.homeHasMore {
				t.Fatal("expected a manual continuation")
			}
			if err := tt.Click(tc.button); err != nil {
				t.Fatal(err)
			}
			env.wait(t, "resume from cursor", func() bool { return tt.HasText("来自"+tc.cursor) && tt.HasText("作品1") })
		})
	}
}

func TestPluginHomePreloadContinuesSection(t *testing.T) {
	env, p := homePreloadEnv(t, 64, `"homePreload":true,`,
		`return page("首批", [{id:"n1",title:"重复作品"}, {id:"added",title:"新作品"}], "third");`)
	tt := env.tt
	tt.Scroll(640, 400, 0, p.homeScroll.MaxY-400)
	env.wait(t, "existing section extended", func() bool { return tt.HasText("新作品") })
	if tt.HasText("重复作品") || !tt.HasText("作品1") {
		t.Fatal("duplicate or missing work")
	}
	tt.Scroll(640, 400, 0, -30)
	tt.Advance(time.Second)
	if p.homeLoading || !p.homeHasMore {
		t.Fatal("scrolling up triggered another preload")
	}
	tt.Scroll(640, 400, 0, 30)
	env.wait(t, "next cursor after progress", func() bool { return tt.HasText("来自third") })
}

func TestPluginHomePreloadRefresh(t *testing.T) {
	env, p := homePreloadEnv(t, 64, `"homePreload":true,`, `return page("空分区", [], "other");`)
	tt := env.tt
	tt.Scroll(640, 400, 0, p.homeScroll.MaxY-400)
	env.wait(t, "stalled page", func() bool { return p.homeCursor == "other" })
	tt.Scroll(640, 400, 0, -p.homeScroll.MaxY)
	if err := tt.Click("刷新"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "fresh feed", func() bool { return p.homeCursor == "next" })
	tt.Scroll(640, 400, 0, p.homeScroll.MaxY-400)
	env.wait(t, "preload after refresh", func() bool { return tt.HasText("来自next") })
}

func TestPluginHomePreloadEmptyFirstPage(t *testing.T) {
	env, p := homePreloadEnv(t, 0, `"homePreload":true,`, "")
	env.tt.Advance(time.Second)
	if p.homeLoading || env.tt.HasText("来自next") {
		t.Fatal("empty page must wait for a click")
	}
	if err := env.tt.Click("加载更多"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "page after empty start", func() bool { return env.tt.HasText("来自next") })
}
