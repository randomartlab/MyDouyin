package app

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// Douyin's accounts kept side by side (#167). Each logs in its own WebView
// session (dy.Account), which the app's page opens in and the client takes
// the cookies of; a switch changes the client's login first, then drops
// what the account before showed, so that nothing loads for one account
// into the other's lists.

// douyinSession is the WebView session account session's page data is
// kept in: "" the default one, which the login before accounts is in.
func douyinSession(session string) *mygo.Session {
	if session == "" {
		return mygo.DefaultSession()
	}
	return mygo.NewSession(session)
}

// clearDouyinSession forgets the login session holds. The default session
// keeps other sites' logins, so only Douyin's cookies go there; another
// session is the account's alone, and all of it goes, its keys too.
func clearDouyinSession(session string) {
	if session != "" {
		_ = douyinSession(session).ClearData(mygo.SiteDataAll)
		return
	}
	if list, err := siteCookies("douyin.com"); err == nil {
		for _, k := range list {
			_ = mygo.Cookies.Delete(k)
		}
	}
}

// douyinAccountCookies reads the douyin.com cookies of an account's WebView
// session; tests swap it, as the real one needs the WebView's store.
var douyinAccountCookies = func(session string) ([]dy.Cookie, error) {
	cs, err := sessionCookies(douyinSession(session), "douyin.com")
	return dyCookies(cs), err
}

// douyinLoginsExport is every Douyin account kept under root (the config
// dir), each with its session's cookies, as dy.LoginsFile holds them: a
// phone or TV synced from here can switch between them (#787). Nil with
// no account logged in.
func douyinLoginsExport(root string) []byte {
	raw, err := os.ReadFile(filepath.Join(root, "Douyin", "accounts.json"))
	if err != nil {
		return nil
	}
	var accs dy.Accounts
	if json.Unmarshal(raw, &accs) != nil {
		return nil
	}
	var list []dy.SavedLogin
	for _, acc := range accs.List {
		cs, err := douyinAccountCookies(acc.Session)
		if err != nil || !dy.LoggedIn(cs) {
			continue
		}
		list = append(list, dy.SavedLogin{UID: acc.UID, SecUID: acc.SecUID, Name: acc.Name, Avatar: acc.Avatar, Cookies: cs})
	}
	if len(list) == 0 {
		return nil
	}
	b, _ := json.Marshal(list)
	return b
}

func (a *app) saveAccounts() {
	if err := a.c.SaveAccounts(a.accounts); err != nil {
		a.toast = "账号列表没保存：" + err.Error()
	}
}

// enterSession makes session the account in use, once the client has its
// login: the page goes, and the next opens in session's data.
func (a *app) enterSession(session string) {
	a.resetAccount()
	a.accounts.Current = session
	a.web.session.Store(douyinSession(session))
	a.saveAccounts()
}

// resetAccount drops what the account in use showed and kept: its profile,
// lists and follows, the state of its videos, and the lists loaded for it,
// which load anew for the next. The next account opens as a launch does, on
// the settings' 默认首页 (#836).
func (a *app) resetAccount() {
	a.acctGen++
	a.stopDMWatch()
	a.signedIn = false
	if !a.isTikTok() && len(a.pages) > 0 {
		r := a.launchRoot()
		if a.held != nil {
			a.release(a.held)
		}
		for _, p := range a.pages {
			for _, s := range p.list {
				a.release(s)
			}
		}
		a.pages, a.mineFrom, a.sheet, a.notes, a.dms = []*page{r}, nil, nil, nil, nil
		for _, p := range []*page{a.feed, a.follow, a.friends, a.live, a.drama} {
			if p != nil {
				a.empty(p)
			}
		}
		for _, p := range a.tabPages {
			a.empty(p)
		}
	}
	a.me, a.follows, a.followMsg, a.shareFriends, a.mine, a.mineTab, a.later, a.stacks = dy.User{}, nil, "", nil, nil, "", nil, nil
	a.followLive, a.followLiveSync = nil, syncGate{}
	a.followState, a.followBusy = nil, nil
	a.videoFeedback, a.feedbackNotice = nil, nil
	a.unread, a.rawUnread, a.notesOpened, a.notesReadSynced, a.dySync = 0, 0, false, false, accountSync{}
	a.watched = nil // the account's, not the next one's
	if a.watchTimer != nil {
		a.watchTimer.Stop()
		a.watchTimer = nil
	}
	a.web.destroy()
	if !a.isTikTok() && len(a.pages) > 0 {
		a.fill()
	}
}

// rememberAccount keeps me as the account of the session in use, the
// login from before accounts the first time it loads.
func (a *app) rememberAccount(me dy.User) {
	for _, s := range a.accounts.Remember(me) {
		go clearDouyinSession(s) // the same account, logged in again elsewhere
	}
	a.saveAccounts()
}

// accountBusy tells, and says, that the login is changing already.
func (a *app) accountBusy() bool {
	if a.acctBusy || a.loginOpen {
		a.toast = "账号正在切换，请稍候"
		return true
	}
	return false
}

// switchAccount goes on as the account kept in session. One whose login
// ended, as Douyin ends logins, shows the login to scan it again, and the
// account before comes back if that closes without one.
func (a *app) switchAccount(session string) {
	if session == a.accounts.Current || a.accountBusy() {
		return
	}
	a.acctBusy = true
	back := a.accounts.Current
	go func() {
		cs, err := sessionCookies(douyinSession(session), "douyin.com")
		if err == nil {
			err = a.c.UseLogin(dyCookies(cs))
		}
		a.post(func() {
			a.acctBusy = false
			if err != nil {
				// The client may hold either login now: the account before's, read again.
				a.toast = "账号没切换：" + err.Error()
				a.restoreLogin(back)
				return
			}
			a.enterSession(session)
			if !dy.LoggedIn(dyCookies(cs)) {
				a.acctBack = &back
				a.toast = "这个账号的登录已失效，请重新扫码"
				a.openLogin()
				return
			}
			a.signedIn = true
			a.syncDMWatch()
			a.toast = "已切换账号"
			a.loadAccount()
			go a.c.RefreshGuard()
		})
	}()
}

// restoreLogin makes the login of session, still the one in use, the
// client's again, after a switch failed half way.
func (a *app) restoreLogin(session string) {
	a.acctBusy = true
	go func() {
		cs, err := sessionCookies(douyinSession(session), "douyin.com")
		if err == nil {
			err = a.c.UseLogin(dyCookies(cs))
		}
		a.post(func() {
			a.acctBusy = false
			if err != nil {
				a.toast = "登录状态没读到：" + err.Error()
			} else {
				a.syncDMWatch()
			}
		})
	}()
}

// addAccount shows the login in a session of its own, which the accounts
// kept are not touched in; closed without a login, the account before
// comes back.
func (a *app) addAccount() {
	if a.accountBusy() {
		return
	}
	a.acctBusy = true
	back, session := a.accounts.Current, a.accounts.NewSession()
	go func() {
		err := a.c.UseLogin(nil)
		a.post(func() {
			a.acctBusy = false
			if err != nil {
				a.toast = "添加账号失败：" + err.Error()
				a.restoreLogin(back)
				return
			}
			a.enterSession(session)
			a.acctBack = &back
			a.openLogin()
		})
	}()
}

// settleAccountLogin follows the login shown for an add or a switch once it
// closes: logged in, the account stays; not, the one before comes back, and
// the session tried, holding no account, is cleared.
func (a *app) settleAccountLogin() {
	if a.acctBack == nil || a.loginOpen || a.acctBusy {
		return
	}
	back := *a.acctBack
	a.acctBack = nil
	if a.signedIn {
		return
	}
	if tried := a.accounts.Current; !a.accounts.Saved(tried) && tried != "" {
		defer func() { go clearDouyinSession(tried) }()
	}
	a.switchAccount(back)
}

// removeAccount forgets the account of session, and its login. The one in
// use logs out, and the first account left, if any, takes its place.
func (a *app) removeAccount(session string) {
	if session == a.accounts.Current {
		a.logout()
		return
	}
	if a.accountBusy() {
		return
	}
	a.accounts.Remove(session)
	a.saveAccounts()
	go clearDouyinSession(session)
}

// accountSwitcher lists the accounts kept, under the card of the one in
// use: a press goes on as one, its × forgets it, and 添加账号 logs another
// in beside them.
func (a *app) accountSwitcher(c *ui.Context) {
	if a.isTikTok() {
		return
	}
	ui.Box(c).Height(1).Background(pal.hairline).Margin(2, 0, 2, 0)
	for _, acc := range a.accounts.List {
		a.accountChoice(c, acc)
	}
	b := ui.ButtonBase(c.Key("acc:add")).Row().Height(32).PaddingX(8).Gap(8).Radius(8).
		AlignItems(ui.Center).FocusRing(false).Label(tl("添加账号")).Cursor(ui.CursorPointer)
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Icon(c, iconPlus).Size(15, 15).TextColor(pal.faint)
		ui.Text(c, tl("添加账号")).FontSize(13).TextColor(pal.muted).Grow(1)
	})
	if b.Clicked() {
		a.closeAccountCard()
		a.addAccount()
	}
}

func (a *app) accountChoice(c *ui.Context, acc dy.Account) {
	current := acc.Session == a.accounts.Current
	ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c.Key("acc:use:" + acc.Session)).Row().Height(34).PaddingX(8).Gap(9).Radius(8).
			AlignItems(ui.Center).FocusRing(false).Label(tl(onOff(current, "当前账号 ", "切换到 ") + acc.Name)).
			Grow(1).Shrink(1).MinWidth(0)
		if !current {
			b.Cursor(ui.CursorPointer)
			if b.Hovered() {
				b.Background(pal.hover)
			}
		}
		b.Children(func() {
			a.avatar(c, pal, acc.Avatar, acc.Name, 22)
			ui.Text(c, tl(acc.Name)).FontSize(13).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			if current {
				ui.Icon(c, iconCheck).Size(14, 14).TextColor(pal.accent)
			}
		})
		if b.Clicked() && !current {
			a.closeAccountCard()
			a.switchAccount(acc.Session)
		}
		x := ui.ButtonBase(c.Key("acc:rm:"+acc.Session)).Size(26, 26).Center().Radius(999).
			FocusRing(false).Label(tl("移除账号 " + acc.Name)).Cursor(ui.CursorPointer)
		if x.Hovered() {
			x.Background(pal.hover)
		}
		x.Children(func() { ui.Icon(c, iconClose).Size(12, 12).TextColor(pal.faint) }).
			Tooltip(tl(onOff(current, "退出并移除这个账号", "移除这个账号")))
		if x.Clicked() {
			a.closeAccountCard()
			a.removeAccount(acc.Session)
		}
	})
}
