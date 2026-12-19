package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/plugin"
)

type pluginWebLogin struct {
	view   *mygo.WebView
	check  context.CancelFunc
	stop   *time.Timer
	status string
}

type pluginWebsite struct{ session *mygo.Session }

// mygo.NewSession returns the same store by name even after a plugin reload.
var pendingWebLogouts sync.Map // *mygo.Session -> struct{}

func webLogoutPending(session *mygo.Session) bool {
	_, pending := pendingWebLogouts.Load(session)
	return pending
}

func (a *app) pluginLogoutMarker(p *pluginApp) string {
	dir := a.pluginProfileDir()
	name := pluginWebSessionName(dir, p.id, plugin.LoginOrigin(p.manifest))
	return filepath.Join(dir, name+".logout-pending")
}

// A failed WebKit clear can leave the site signed in across restarts.
func (a *app) pluginLogoutBlocked(p *pluginApp, session *mygo.Session) bool {
	if webLogoutPending(session) {
		return true
	}
	if _, err := os.Stat(a.pluginLogoutMarker(p)); os.IsNotExist(err) {
		return false
	}
	pendingWebLogouts.Store(session, struct{}{})
	return true
}

func (w pluginWebsite) Cookies(u *url.URL) ([]*http.Cookie, error) {
	items, err := w.session.Cookies.List(mygo.CookieFilter{URL: u.String()})
	if err != nil {
		return nil, err
	}
	out := make([]*http.Cookie, 0, len(items))
	for _, item := range items {
		if !item.Expires.IsZero() && !time.Now().Before(item.Expires) {
			continue
		}
		out = append(out, &http.Cookie{Name: item.Name, Value: item.Value})
	}
	return out, nil
}

func (p *pluginApp) closeWebLogin() {
	win := p.webLogin
	p.webLogin = nil
	if win == nil {
		return
	}
	if win.stop != nil {
		win.stop.Stop()
	}
	if win.check != nil {
		win.check()
	}
	if win.view != nil {
		win.view.Destroy()
	}
}

func pluginWebSessionName(profile, id, origin string) string {
	return fmt.Sprintf("market-login-%x", sha256.Sum256([]byte(profile+"\x00"+id+"\x00"+origin)))
}

func (a *app) pluginLoginSession(p *pluginApp) *mygo.Session {
	profile := a.pluginProfileDir()
	origin := plugin.LoginOrigin(p.manifest)
	if a.win == nil || profile == "" || origin == "" || !mygo.WebViewAvailable() {
		return nil
	}
	return mygo.NewSession(pluginWebSessionName(profile, p.id, origin))
}

func (a *app) pluginShowLogin(p *pluginApp) {
	if p.webLogin != nil || p.authLoading || p.logoutBusy || p.webSession == nil {
		return
	}
	if webLogoutPending(p.webSession) {
		a.pluginWebLogout(p)
		return
	}
	p.webLogin = &pluginWebLogin{status: "请在官网完成登录"}
	if pl := p.player; pl != nil && pl.pl.vp != nil && !pl.paused && !pl.finished {
		a.pluginTogglePlayFor(p)
	}
}

// A user can dismiss the window just after confirming on their phone.
func (a *app) pluginDismissLogin(p *pluginApp) {
	verify := p.webLogin.view != nil && !p.logoutBusy
	p.closeWebLogin()
	if verify {
		a.pluginCheckWebLogin(p, nil, 0)
	}
}

// A nil dialog verifies a restored session or a manually dismissed window once.
func (a *app) pluginCheckWebLogin(p *pluginApp, win *pluginWebLogin, retries int) {
	if !a.pluginAlive(p) || p.webLogin != win || p.authLoading || p.logoutBusy {
		return
	}
	inst := p.inst
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	if win == nil {
		p.authLoading = true
	} else {
		if win.check != nil || a.activePlugin() != p {
			cancel()
			return
		}
		if win.stop != nil {
			win.stop.Stop()
		}
		win.check = cancel
		win.status = "正在验证登录…"
	}
	go func() {
		info, err := inst.AuthStatus(ctx)
		cancel()
		a.post(func() {
			if !a.pluginAlive(p) || p.webLogin != win || p.inst != inst || p.logoutBusy {
				return
			}
			p.authLoading = false
			if err == nil && info.SignedIn && !info.IsGuest && strings.TrimSpace(info.UserID) != "" {
				a.pluginWebAccountChanged(p, info)
				return
			}
			if win == nil {
				if a.activePlugin() == p {
					a.pluginEnsureLoadedFor(p)
				}
				return
			}
			win.check = nil
			win.status = "请在官网完成登录"
			if err != nil {
				win.status = "登录状态暂时无法确认"
			}
			if retries > 0 {
				win.stop = time.AfterFunc(3*time.Second, func() {
					a.post(func() { a.pluginCheckWebLogin(p, win, retries-1) })
				})
			}
		})
	}()
}

func (a *app) pluginWebAccountChanged(p *pluginApp, info plugin.AuthInfo) {
	// Discard the previous account's lists and ignore its pending callbacks.
	a.pluginSuspend(p.id)
	delete(a.plugins, p.id)
	if fresh := a.ensurePlugin(p.id); fresh != nil && fresh.inst == p.inst {
		fresh.webSession = p.webSession
		fresh.authInfo = info
		fresh.authChecked = true
		if top := p.top(); info.SignedIn && top != nil && top.kind == pluginPageSearch {
			fresh.searchQuery = top.query
			fresh.push(&pluginPage{kind: pluginPageSearch, title: top.title, query: top.query, list: top.list, search: newPluginCardList()})
		}
		if a.activePlugin() == fresh {
			a.pluginEnsureLoadedFor(fresh)
		}
	}
}

func (a *app) pluginWebLogout(p *pluginApp) {
	inst, session := p.inst, p.webSession
	marker := a.pluginLogoutMarker(p)
	p.logoutBusy = true
	pendingWebLogouts.Store(session, struct{}{})
	plugin.UseWebSession(inst, nil)
	go func() {
		if f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err == nil {
			_ = f.Close()
		}
		err := session.ClearData(mygo.SiteDataAll)
		if err == nil {
			if removeErr := os.Remove(marker); removeErr != nil && !os.IsNotExist(removeErr) {
				err = removeErr
			}
		}
		a.post(func() {
			if !a.pluginAlive(p) || p.inst != inst {
				return
			}
			p.logoutBusy = false
			if err != nil {
				a.toast = tl("退出登录失败")
			} else {
				pendingWebLogouts.Delete(session)
				plugin.UseWebSession(inst, pluginWebsite{session})
			}
			a.pluginWebAccountChanged(p, plugin.AuthInfo{IsGuest: true})
		})
	}()
}

func (a *app) pluginWebDialog(c *ui.Context, p *pluginApp) {
	win := p.webLogin
	open := true
	w, h, pad := dialogSafeSize(c, 1140, 790, 20, 24)
	if p.authInfo.SignedIn {
		w = min(w, 400)
		h = min(h, 166)
	}
	key := "pl-" + p.id + "-web-login"
	ui.DialogBase(c.Key(key), &open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.52))
		if pad > 0 {
			back.Padding(pad, 0, 12, 0)
		}
		panel.Width(w).Height(h).Radius(15).Clip().Background(pal.popover).Border(1, pal.popoverBd)
		ui.Row(c).FillWidth().Height(50).PaddingX(14).Gap(10).AlignItems(ui.Center).Children(func() {
			rawText(c, plugin.LoginOrigin(p.manifest)).FontSize(14).FontWeight(600).TextColor(pal.strong).Grow(1).SingleLine()
			if !p.authInfo.SignedIn {
				if w > 580 {
					ui.Text(c, tl(win.status)).FontSize(13).TextColor(pal.muted)
				}
				if ui.Button(c.Key(key+"-check"), tl("检查登录")).Disabled(win.check != nil).Clicked() {
					a.pluginCheckWebLogin(p, win, 5)
				}
			}
			if iconButton(c.Key(key+"-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				open = false
			}
		})
		if !open {
			return
		}
		if p.authInfo.SignedIn {
			ui.Column(c).FillWidth().Gap(12).Center().Children(func() {
				rawText(c, p.authInfo.Nickname).FontSize(15).TextColor(pal.text)
				if ui.Button(c.Key(key+"-logout"), tl("退出登录")).Disabled(p.logoutBusy).Clicked() {
					a.pluginWebLogout(p)
				}
			})
			return
		}
		if win.view == nil {
			view, err := a.win.NewWebView(mygo.WebViewOptions{URL: p.manifest.Network.LoginURL, Page: mygo.PageOptions{Untrusted: true, Session: p.webSession, ZoomFactor: min(1, max(0.4, float64(w)/1100))}})
			if err != nil {
				a.toast = tl("无法打开登录页")
				open = false
				return
			}
			win.view = view
			win.stop = time.AfterFunc(3*time.Second, func() {
				a.post(func() { a.pluginCheckWebLogin(p, win, 20) })
			})
		}
		ui.WebView(c.Key(key+"-view"), win.view).FillWidth().Grow(1).MinHeight(0)
	})
	if !open && p.webLogin == win {
		a.pluginDismissLogin(p)
	}
}
