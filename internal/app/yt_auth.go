package app

import (
	"context"
	"log"
	"net/url"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	qrcode "github.com/skip2/go-qrcode"

	livepkg "douyin/internal/live"
	"douyin/internal/yt"
)

const ytDefaultPollInterval = 5 * time.Second

// openExternalBrowser opens rawURL in the user's default browser. On macOS it
// invokes /usr/bin/open so LaunchServices launch errors (such as a disabled
// default Safari in a sandboxed session) are detected and automatically fall
// back to installed Chromium/Firefox browsers instead of failing silently.
func openExternalBrowser(rawURL string) error {
	if runtime.GOOS != "darwin" {
		return mygo.Shell.OpenExternal(rawURL)
	}
	if _, err := exec.Command("/usr/bin/open", rawURL).CombinedOutput(); err == nil {
		return nil
	}
	for _, appName := range []string{"Google Chrome", "Arc", "Microsoft Edge", "Brave Browser", "Firefox", "ego lite"} {
		if _, err := exec.Command("/usr/bin/open", "-a", appName, rawURL).CombinedOutput(); err == nil {
			return nil
		}
	}
	return mygo.Shell.OpenExternal(rawURL)
}

// ytOpenLogin opens the zero-friction YouTube OAuth2 login modal (one-click
// browser activation + phone QR code) and requests a fresh device code.
func (a *app) ytOpenLogin() {
	y := a.ensureYT()
	if y == nil || y.svc == nil {
		return
	}
	y.accountOpen = false
	y.loginOpen = true
	a.ytStartDeviceAuth()
}

func (a *app) ytCloseLogin() {
	y := a.yt
	if y == nil {
		return
	}
	y.loginOpen = false
	y.authGen++
	if y.authCancel != nil {
		y.authCancel()
		y.authCancel = nil
	}
	y.authLoading = false
}

func (a *app) ytStartDeviceAuth() {
	y := a.yt
	if y == nil || y.svc == nil {
		return
	}
	if y.authCancel != nil {
		y.authCancel()
		y.authCancel = nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	y.authCancel = cancel
	y.authGen++
	gen := y.authGen
	y.authLoading = true
	y.authErr = ""
	y.authDeviceCode = ""
	y.authUserCode = ""
	y.authActivateURL = ""
	y.authQRBmp = nil
	y.authStatus = yt.DeviceAuthWaiting
	y.authMsg = "正在向 Google 请求安全登录授权…"
	y.authBrowserOpened = false
	svc := y.svc
	overrideInterval := y.authPollInterval

	go func() {
		gctx, gcancel := context.WithTimeout(ctx, ytRequestTimeout)
		code, err := svc.StartDeviceLogin(gctx)
		gcancel()
		var bmp *ui.Bitmap
		if err == nil && code.ActivateURL != "" {
			if pngBytes, perr := qrcode.Encode(code.ActivateURL, qrcode.Medium, 256); perr == nil {
				if decoded, derr := ui.DecodeBitmap(pngBytes); derr == nil {
					bmp = decoded
				}
			}
		}
		a.post(func() {
			if a.yt != y || y.authGen != gen || !y.loginOpen {
				return
			}
			y.authLoading = false
			if err != nil {
				y.authErr = err.Error()
				y.authMsg = ""
				return
			}
			y.authDeviceCode = code.DeviceCode
			y.authUserCode = code.UserCode
			y.authActivateURL = code.ActivateURL
			y.authQRBmp = bmp
			y.authStatus = yt.DeviceAuthWaiting
			y.authMsg = "点击上方按钮在浏览器一键确认，或用手机扫码授权"
		})
		if err != nil {
			return
		}

		interval := time.Duration(code.Interval) * time.Second
		if interval <= 0 {
			interval = ytDefaultPollInterval
		}
		if overrideInterval > 0 {
			interval = overrideInterval
		}
		a.ytPollDeviceAuth(ctx, y, gen, code.DeviceCode, interval)
	}()
}

func (a *app) ytPollDeviceAuth(ctx context.Context, y *ytApp, gen int, deviceCode string, interval time.Duration) {
	svc := y.svc
	if svc == nil {
		return
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()

	// stop is set on the UI thread, which runs a poll's answer after the
	// poll has moved on: a later round reads it.
	var stop atomic.Bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		pctx, pcancel := context.WithTimeout(ctx, 15*time.Second)
		res, err := svc.PollDeviceLogin(pctx, deviceCode)
		pcancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			// Transient network glitch: keep polling until user cancels or expires.
			timer.Reset(interval)
			continue
		}

		if stop.Load() {
			return
		}
		a.post(func() {
			if a.yt != y || y.authGen != gen || !y.loginOpen {
				stop.Store(true)
				return
			}
			y.authStatus = res.Status
			switch res.Status {
			case yt.DeviceAuthWaiting, yt.DeviceAuthSlowDown:
				if y.authBrowserOpened {
					y.authMsg = "已在浏览器打开授权页，点击「继续 → 允许」后自动登录…"
				} else if res.Message != "" {
					y.authMsg = res.Message
				}
			case yt.DeviceAuthExpired, yt.DeviceAuthDenied:
				y.authMsg = res.Message
				stop.Store(true)
			case yt.DeviceAuthSuccess:
				y.accountGen++
				y.signedIn = true
				y.account = res.Account
				a.ytCloseLogin()
				a.toast = "YouTube 已登录：" + ytFirstNonEmpty(res.Account.Name, "已就绪")
				a.liveReloadPlatformCells(livepkg.PlatformYouTube)
				a.ytLoadHome(true)
				if y.root == ytRootSubs {
					a.ytLoadSubs(true)
				} else if y.root == ytRootMine {
					a.ytLoadMine(y.mineTab, true)
				}
				stop.Store(true)
			}
		})
		if res.Status == yt.DeviceAuthSuccess || res.Status == yt.DeviceAuthExpired || res.Status == yt.DeviceAuthDenied {
			return
		}
		if res.Status == yt.DeviceAuthSlowDown {
			interval += 5 * time.Second
		}
		timer.Reset(interval)
	}
}

// ytLoginDialog renders the zero-friction YouTube OAuth2 login modal:
// one-click system browser activation (with pre-filled user_code) + phone QR scan.
func (a *app) ytLoginDialog(c *ui.Context) {
	y := a.yt
	if (a.mode != modeYouTube && a.mode != modeLive) || y == nil || !y.loginOpen {
		return
	}
	open := y.loginOpen
	ui.DialogBase(c.Key("yt-login-dlg"), &open, func(back, card ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.56))
		card.Width(388).Padding(22, 24).Gap(14).Radius(18).
			AlignItems(ui.Center).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 20, 48, -12, pal.cardShadow).Label(tl("登录 YouTube"))
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).FillWidth().AlignItems(ui.Center).Gap(14).Background(ui.Transparent).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).Children(func() {
					if youtubeLogo != nil {
						ui.Image(c, youtubeLogo).Size(24, 24).Radius(6).Fit(ui.Cover)
					}
					ui.Text(c, tl("登录 YouTube")).FontSize(15.5).FontWeight(700).TextColor(pal.strong)
				})
				if iconButton(c.Key("yt-login-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
					open = false
				}
			})

			ui.Text(c, tl("登录后自动同步个性化首页、频道订阅、观看历史、稍后观看与点赞互动")).
				FontSize(12).TextColor(pal.muted).TextAlign(ui.Center)

			// Primary one-click browser login button (opens pre-filled youtube.com/activate)
			ready := !y.authLoading && y.authErr == "" && y.authActivateURL != "" &&
				y.authStatus != yt.DeviceAuthExpired && y.authStatus != yt.DeviceAuthDenied
			openBtn := ui.ButtonBase(c.Key("yt-auth-open-browser")).FillWidth().Height(40).Radius(20).
				Center().Gap(8).FocusRing(false).Disabled(!ready).Label(tl("一键前往浏览器登录"))
			if !ready {
				openBtn.Background(pal.pillBg)
			} else {
				openBtn.Background(onOff(openBtn.Hovered(), pal.accent.Alpha(0.88), pal.accent))
			}
			openBtn.Children(func() {
				ui.Icon(c, iconGlobe).Size(15, 15).TextColor(onOff(ready, white, pal.faint))
				ui.Text(c, tl(onOff(y.authBrowserOpened, "再次打开浏览器授权页", "一键前往浏览器登录"))).
					FontSize(13.5).FontWeight(600).TextColor(onOff(ready, white, pal.faint))
			})
			if openBtn.Clicked() && ready {
				urlToOpen := y.authActivateURL
				userCode := y.authUserCode
				if userCode != "" && a.win != nil {
					mygo.Clipboard.WriteText(userCode)
				}
				y.authBrowserOpened = true
				y.authMsg = "正在打开系统浏览器，请在页面中点击「继续 → 允许」…"
				openFn := a.openExternalURL
				if openFn == nil {
					openFn = openExternalBrowser
				}
				go func() {
					err := openFn(urlToOpen)
					a.post(func() {
						if a.yt != y || !y.loginOpen {
							return
						}
						if err != nil {
							if a.win != nil {
								mygo.Clipboard.WriteText(urlToOpen)
							}
							y.authBrowserOpened = false
							y.authMsg = "未能自动拉起浏览器，已复制授权链接到剪贴板，请直接粘贴到浏览器打开或手机扫码"
							a.toast = "已复制授权链接到剪贴板"
							return
						}
						y.authMsg = "已在浏览器打开授权页，点击「继续 → 允许」后自动登录…"
					})
				}()
			}

			// Crisp QR code with pure white quiet zone (scans straight to pre-filled activation URL)
			ui.Box(c.Key("yt-qr-frame")).Size(196, 196).Padding(12).Radius(14).
				Background(white).Border(1, pal.hairline).Center().Children(func() {
				switch {
				case y.authLoading:
					ui.Text(c, tl("正在生成授权码…")).FontSize(12.5).TextColor(ui.Hex("#555a66"))
				case y.authErr != "":
					ui.Column(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tl(y.authErr)).FontSize(12).TextColor(youtubeAccent).TextAlign(ui.Center).MaxLines(3)
						if ui.Button(c.Key("yt-auth-retry"), tl("重新获取")).Clicked() {
							a.ytStartDeviceAuth()
						}
					})
				case y.authQRBmp != nil:
					ui.Image(c, y.authQRBmp).Size(172, 172).Fit(ui.Contain)
					if y.authStatus == yt.DeviceAuthExpired || y.authStatus == yt.DeviceAuthDenied {
						ui.Column(c.Key("yt-qr-expired")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
							Background(ui.RGBA(0, 0, 0, 0.76)).Center().Gap(10).Children(func() {
							lbl := onOff(y.authStatus == yt.DeviceAuthDenied, "授权已取消", "授权码已过期")
							ui.Text(c, tl(lbl)).FontSize(13).FontWeight(600).TextColor(white)
							if ui.Button(c.Key("yt-qr-refresh"), tl("点击刷新")).Clicked() {
								a.ytStartDeviceAuth()
							}
						})
					}
				default:
					ui.Text(c, tl("授权码准备中…")).FontSize(12.5).TextColor(ui.Hex("#555a66"))
				}
			})

			// Clean verification code badge with one-click copy (auto-filled by link, shown for reassurance)
			if y.authUserCode != "" && y.authErr == "" {
				ui.Row(c.Key("yt-code-pill")).Padding(6, 12).Gap(10).Radius(10).AlignItems(ui.Center).
					Background(pal.hover).Border(1, pal.hairline).Children(func() {
					ui.Text(c, tl("授权码")).FontSize(11.5).TextColor(pal.faint)
					ui.Text(c, tl(strings.TrimSpace(y.authUserCode))).FontSize(14).FontWeight(700).TextColor(pal.strong)
					if iconButton(c.Key("yt-code-copy"), iconCopy, 13, pal.muted, "复制授权码").Clicked() {
						if a.win != nil {
							mygo.Clipboard.WriteText(y.authUserCode)
						}
						a.toast = "已复制授权码 " + y.authUserCode
					}
				})
			}

			if y.authMsg != "" {
				col := pal.muted
				weight := 500
				if y.authBrowserOpened {
					col = pal.accent
					weight = 600
				} else if y.authStatus == yt.DeviceAuthExpired || y.authStatus == yt.DeviceAuthDenied {
					col = ui.Hex("#ff9f43")
				}
				ui.Text(c, tl(y.authMsg)).FontSize(12.5).FontWeight(weight).TextColor(col).TextAlign(ui.Center)
			}

			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("yt-auth-reload"), tl("刷新授权码")).Disabled(y.authLoading).Clicked() {
					a.ytStartDeviceAuth()
				}
				if ui.Button(c.Key("yt-auth-proxy"), tl("代理设置")).Clicked() {
					open = false
					a.openSettings(settingsNetwork)
				}
				if ui.Button(c.Key("yt-auth-cancel"), tl("取消")).Clicked() {
					open = false
				}
			})
		})
	})
	if !open {
		a.ytCloseLogin()
	}
}

func (a *app) ytAccountDialog(c *ui.Context) {
	y := a.yt
	if (a.mode != modeYouTube && a.mode != modeLive) || y == nil || !y.accountOpen {
		return
	}
	acc := y.account
	ui.DialogBase(c.Key("yt-acc-dlg"), &y.accountOpen, func(back, card ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		card.Width(320).Padding(20, 22).Gap(14).Radius(16).
			AlignItems(ui.Stretch).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl("YouTube 账号"))
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).FillWidth().AlignItems(ui.Stretch).Gap(14).Background(ui.Transparent).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				a.ytAvatar(c, y, acc.Avatar, acc.Name, 48)
				ui.Column(c).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, tl(ytFirstNonEmpty(acc.Name, "YouTube 账号"))).FontSize(15.5).FontWeight(700).TextColor(pal.strong).SingleLine()
					if acc.Handle != "" {
						ui.Text(c, tl(acc.Handle)).FontSize(12).TextColor(pal.muted).SingleLine()
					}
				})
				if iconButton(c.Key("yt-acc-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
					y.accountOpen = false
				}
			})

			ui.Box(c).Height(1).Background(pal.hairline)

			ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("yt-acc-proxy"), tl("海外代理设置")).Clicked() {
					y.accountOpen = false
					a.openSettings(settingsNetwork)
				}
				if ui.Button(c.Key("yt-acc-logout"), tl(onOff(y.logoutBusy, "退出中…", "退出登录"))).Disabled(y.logoutBusy).Clicked() {
					a.ytLogout()
				}
			})
		})
	})
}

// ytWebSignIn is the Cookie header of the YouTube sign-in made in the verify
// page, "" without one. The TV login cannot pass YouTube's bot check of a
// flagged proxy exit: its token is refused by the web player (2026-11-30).
func (a *app) ytWebSignIn() string {
	s, err := a.overseasCookieSession()
	if err != nil {
		return ""
	}
	cs, err := overseasCookies(s, "youtube.com")
	if err != nil || !slices.ContainsFunc(cs, func(k mygo.Cookie) bool {
		return k.Name == "SAPISID" || k.Name == "__Secure-3PSID"
	}) {
		return ""
	}
	parts := make([]string, len(cs))
	for i, k := range cs {
		parts[i] = k.Name + "=" + k.Value
	}
	return strings.Join(parts, "; ")
}

// ytVerifyFirefoxUA is the user agent of Google's sign-in in WebView2.
// Google refuses its sign-in in embedded Edge WebView2, whose own user
// agent and client hints name it (MicrosoftEdge/WebView2Feedback#1647):
// the page loads and takes the email, and 下一步 then goes nowhere (#956).
// An overridden user agent also drops WebView2's client hints. Firefox ESR
// 153's: Google also turns away browsers it finds out of date.
const ytVerifyFirefoxUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:153.0) Gecko/20100101 Firefox/153.0"

// ytVerifyPageOptions are the page options of Google's sign-in on goos.
// WKWebView already reads as Safari (safariUA), which Google accepts.
func ytVerifyPageOptions(opts mygo.PageOptions, goos string) mygo.PageOptions {
	if goos == "windows" {
		opts.UserAgent = ytVerifyFirefoxUA
	}
	return opts
}

// ytOpenVerify shows Google's sign-in for YouTube in a page over the app,
// and plays yp again once the page is back on YouTube signed in.
func (a *app) ytOpenVerify(yp *ytPlayer) {
	y := a.yt
	if y == nil || yp == nil || y.verify != nil || a.win == nil {
		return
	}
	watch := "https://www.youtube.com/watch?v=" + yp.video.ID
	pageOpts, err := a.overseas.pageOptions()
	if err != nil {
		a.toast = "验证页打不开：" + err.Error()
		return
	}
	pageOpts = ytVerifyPageOptions(pageOpts, runtime.GOOS)
	v, err := a.win.NewWebView(mygo.WebViewOptions{
		URL:  "https://accounts.google.com/ServiceLogin?service=youtube&hl=zh-CN&continue=" + url.QueryEscape(watch),
		Page: pageOpts,
	})
	if err != nil {
		a.toast = "验证页打不开：" + err.Error()
		return
	}
	v.Page().SetAudioMuted(true)
	y.verify = v
	go func() {
		for {
			time.Sleep(1500 * time.Millisecond)
			var open bool
			var at string
			a.call(func() {
				open = a.yt == y && y.verify == v
				if open {
					at = v.Page().URL()
				}
			})
			if !open {
				return
			}
			if !strings.HasPrefix(at, "https://www.youtube.com/") || a.ytWebSignIn() == "" {
				continue
			}
			a.post(func() {
				if a.yt != y || y.verify != v {
					return
				}
				if s := pageOpts.Session; s != nil {
					if err := copyWebCookies(s, mygo.DefaultSession(), "youtube.com"); err != nil {
						log.Printf("youtube: persist verification cookies: %v", err)
					}
				}
				a.ytCloseVerify()
				a.toast = "已登录 YouTube，正在重新载入"
				if y.player == yp {
					a.ytLoadWatchAndPlay(yp, yp.resume)
				}
			})
			return
		}
	}()
}

func (a *app) ytCloseVerify() {
	if y := a.yt; y != nil && y.verify != nil {
		y.verify.Destroy()
		y.verify = nil
	}
}

func (a *app) ytVerifyDialog(c *ui.Context) {
	y := a.yt
	if a.mode != modeYouTube || y == nil || y.verify == nil {
		return
	}
	open := true
	ui.DialogBase(c.Key("yt-verify-dlg"), &open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.55))
		w, h := c.Size()
		panel.Width(min(560, w-48)).Height(min(720, h-48)).Radius(16).Clip().
			Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 10, 30, -6, pal.cardShadow).Label(tl("登录 YouTube 完成验证"))
		ui.Row(c).Height(52).PaddingX(18).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("登录 YouTube 账号完成验证，登录后自动继续播放")).FontSize(14).FontWeight(600).TextColor(pal.strong).Grow(1)
			if ui.Button(c.Key("yt-verify-close"), tl("以后再说")).Clicked() {
				open = false
			}
		})
		ui.WebView(c, y.verify).Grow(1)
	})
	if !open {
		a.ytCloseVerify()
	}
}
