package app

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"douyin/internal/hub"
	"douyin/internal/plugin"
)

func TestPluginWebSessionScope(t *testing.T) {
	key := pluginWebSessionName("profile", "notes", "example.org")
	if key != pluginWebSessionName("profile", "notes", "example.org") {
		t.Fatal("same plugin cannot restore its session")
	}
	for _, other := range []string{
		pluginWebSessionName("other", "notes", "example.org"),
		pluginWebSessionName("profile", "books", "example.org"),
		pluginWebSessionName("profile", "notes", "other.example.org"),
	} {
		if key == other {
			t.Fatal("web login session unexpectedly shared")
		}
	}
}

func webLoginTestPlugin(t *testing.T, source string) (*pluginTestEnv, *pluginApp) {
	t.Helper()
	env := newPluginTestEnv(t)
	a := env.a
	t.Cleanup(func() { hub.UnregisterSource("notes") })
	t.Cleanup(a.pluginsClose)
	_, err := a.applyInstalledBundle(plugin.Bundle{
		ID:           "notes",
		ManifestJSON: []byte(`{"id":"notes","version":"1.0.0","name":"Notes","label":"笔记","entry":"plugin.ts","capabilities":["web_login","search"],"network":{"baseUrl":"https://example.org","loginUrl":"https://example.org/login"}}`),
		Files:        map[string][]byte{"plugin.ts": []byte(source)},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.switchMode(pluginMode("notes"))
	p := a.activePlugin()
	if p == nil || p.webLogin != nil {
		t.Fatal("selecting a plugin opened a login window")
	}
	p.webSession = mygo.NewEphemeralSession()
	if !plugin.UseWebSession(p.inst, pluginWebsite{p.webSession}) {
		t.Fatal("could not bind session")
	}
	return env, p
}

func TestPluginWebRestoreKeepsSearch(t *testing.T) {
	env, p := webLoginTestPlugin(t, `
		export function authStatus() {
			host.kvSet("role", "member");
			return {signed_in:true, user_id:"42"};
		}
		export function browseCatalog(q) {
			return {cards:[{id:"post",title:q.query + "-" + (host.kvGet("role") || "guest")}]};
		}
	`)
	a := env.a
	a.pluginCheckWebLogin(p, nil, 0)
	a.pluginSearchFor(p, "旅行")
	env.wait(t, "restored account", func() bool { return a.activePlugin().authInfo.SignedIn })
	fresh := a.activePlugin()
	pg := fresh.top()
	if pg == nil || pg.kind != pluginPageSearch || fresh.searchQuery != "旅行" {
		t.Fatal("account restoration discarded the search")
	}
	env.wait(t, "member results", func() bool { return pg.search.loaded })
	if len(pg.search.items) != 1 || pg.search.items[0].Title != "旅行-member" {
		t.Fatalf("unexpected member results: %+v", pg.search.items)
	}
}

func TestPluginWebLogoutFailedClear(t *testing.T) {
	env, p := webLoginTestPlugin(t, `export function authStatus(){return {signed_in:true,user_id:"42"}}`)
	a := env.a
	p.webSession = &mygo.Session{}
	t.Cleanup(func() { pendingWebLogouts.Delete(p.webSession) })
	p.authInfo = plugin.AuthInfo{SignedIn: true, UserID: "42"}
	p.homeSections = []plugin.FeedSection{{ID: "private"}}
	a.pluginWebLogout(p)
	env.wait(t, "failed logout", func() bool { return !p.logoutBusy })
	fresh := a.activePlugin()
	if fresh.authInfo.SignedIn || len(fresh.homeSections) != 0 || fresh.webLogin != nil {
		t.Fatal("failed store clear left the previous account visible")
	}
	if _, err := os.Stat(a.pluginLogoutMarker(fresh)); err != nil {
		t.Fatalf("missing pending sign-out marker: %v", err)
	}
	pendingWebLogouts.Delete(fresh.webSession)
	if !a.pluginLogoutBlocked(fresh, fresh.webSession) {
		t.Fatal("restart would restore an uncleared login")
	}
	a.pluginShowLogin(fresh)
	if fresh.webLogin != nil || !fresh.logoutBusy {
		t.Fatal("login reopened the uncleared store instead of retrying logout")
	}
	env.wait(t, "logout retry", func() bool { return !fresh.logoutBusy })
}

func TestPluginWebLoginVerification(t *testing.T) {
	env, p := webLoginTestPlugin(t, `
		export function authStatus() {
			const n = Number(host.kvGet("attempt") || 0);
			host.kvSet("attempt", String(n + 1));
			if (n === 0) return {signed_in:true, is_guest:true, user_id:"guest"};
			if (n === 1) return {signed_in:true, user_id:" "};
			return {signed_in:true, user_id:"42", nickname:"读者"};
		}
	`)
	a := env.a
	a.pluginShowLogin(p)
	if !a.pluginModalOpen() {
		t.Fatal("login must block player shortcuts")
	}
	check := func(dismiss bool) {
		t.Helper()
		a.pluginCheckWebLogin(p, p.webLogin, 0)
		deadline := time.After(3 * time.Second)
		for {
			select {
			case fn := <-a.posted:
				if dismiss {
					p.closeWebLogin()
				}
				fn()
				if p.webLogin == nil || p.webLogin.check == nil {
					return
				}
			case <-deadline:
				t.Fatal("sign-in timed out")
			}
		}
	}
	for range 2 {
		check(false)
		if p.webLogin == nil || p.authInfo.SignedIn {
			t.Fatal("unverified user accepted")
		}
	}
	check(true)
	if a.activePlugin() != p || p.authInfo.SignedIn {
		t.Fatal("late result restored a dismissed session")
	}
	a.pluginShowLogin(p)
	check(false)
	fresh := a.activePlugin()
	if fresh == nil || a.pluginModalOpen() || !fresh.authInfo.SignedIn || fresh.authInfo.Nickname != "读者" {
		t.Fatal("verified sign-in did not dismiss the window and refresh the account")
	}
}
