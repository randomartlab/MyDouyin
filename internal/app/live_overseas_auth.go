package app

import (
	livepkg "douyin/internal/live"
	"github.com/egoist/mygo/ui"
)

// YouTube uses the same device OAuth account in MyLive and YouTube mode.
func (a *app) liveYouTubeAccountPane(c *ui.Context, l *liveApp) {
	y := a.ensureYT()
	logged := a.livePlatformLoggedIn(l, livepkg.PlatformYouTube)
	name := ""
	busy := y != nil && y.logoutBusy
	if y != nil && y.svc != nil {
		name = firstNonEmptyStr(y.svc.CurrentAccount().Name, y.account.Name)
	}
	ui.Column(c.Key("live-youtube-account")).Fill().Center().Padding(20).Gap(12).Children(func() {
		livePlatformBadge(c, livepkg.PlatformYouTube, 36)
		ui.Text(c, tl("YouTube 账号")).FontSize(16).FontWeight(600).TextColor(pal.strong)
		ui.Text(c, tl("与 YouTube 模式共用登录状态")).FontSize(12).TextColor(pal.muted).TextAlign(ui.Center)
		if logged {
			ui.Text(c, tl(firstNonEmptyStr(name, "已登录"))).FontSize(14).FontWeight(500).TextColor(pal.accent)
		} else {
			ui.Text(c, tl("未登录")).FontSize(13).TextColor(pal.muted)
		}
		if l.auth.errMsg != "" {
			ui.Text(c, tl(l.auth.errMsg)).FontSize(12).TextColor(livePlatformColor(livepkg.PlatformYouTube)).TextAlign(ui.Center).MaxLines(3)
		}
		ui.Row(c).Gap(8).Children(func() {
			if !logged && ui.Button(c.Key("live-youtube-login"), tl("登录 YouTube")).Disabled(busy).Clicked() {
				a.liveCloseAuthDialog()
				a.ytOpenLogin()
			}
			if logged && ui.Button(c.Key("live-youtube-logout"), tl("退出登录")).Disabled(busy).Clicked() {
				a.liveLogoutPlatform(livepkg.PlatformYouTube)
			}
		})
	})
}
