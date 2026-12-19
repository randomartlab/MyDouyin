package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
	livepkg "douyin/internal/live"
	"douyin/internal/live/huya"
	"douyin/internal/tiktok"
)

const (
	huyaLoginURL  = "https://i.huya.com/"
	douyuLoginURL = "https://passport.douyu.com/index/login?passport_reg_callback=PASSPORT_REG_SUCCESS_CALLBACK&passport_login_callback=PASSPORT_LOGIN_SUCCESS_CALLBACK&passport_close_callback=PASSPORT_CLOSE_CALLBACK&passport_dp_callback=PASSPORT_DP_CALLBACK&type=login&client_id=1&state=https%3A%2F%2Fwww.douyu.com%2F"
)

// liveAuthQRPreloadJS runs in top-level pages and cross-origin UDB login iframes
// (PreloadAllFrames: true), extracting square QR canvases or images and posting
// base64 PNG data URLs to window.top so MyLive renders a pure native QR card.
const liveAuthQRPreloadJS = `(function() {
  if (window === window.top) {
    window.__myliveQRState = { src: "", scanned: false, expired: false };
    window.addEventListener("message", function(ev) {
      if (ev && ev.data && ev.data.__myliveQR === true) {
        if (ev.data.src || ev.data.scanned || ev.data.expired) {
          window.__myliveQRState = {
            src: ev.data.src || (window.__myliveQRState && window.__myliveQRState.src) || "",
            scanned: !!ev.data.scanned,
            expired: !!ev.data.expired
          };
        }
      }
    });
  }

  function isVis(el) {
    if (!el || !el.getBoundingClientRect) return false;
    var st = window.getComputedStyle(el);
    if (!st || st.display === "none" || st.visibility === "hidden" || parseFloat(st.opacity) < 0.05) return false;
    var r = el.getBoundingClientRect();
    return r.width >= 80 && r.height >= 80;
  }

  var clickedTab = false;
  function scanOnce() {
    try {
      if (window === window.top && window.login && typeof window.login.login === "function" && !window.__myliveOpenedHuya) {
        if (!document.querySelector("iframe[src*='udb'], .udb-login, #UDBSdkLgn")) {
          window.__myliveOpenedHuya = true;
          try { window.login.login(); } catch (_) {}
        }
      }
      if (!clickedTab) {
        var qrTab = document.querySelector(".scanTab, .js-qrcode-switch, [data-type='scan']");
        if (qrTab && isVis(qrTab)) {
          clickedTab = true;
          try { qrTab.click(); } catch (_) {}
        }
      }

      var src = "";
      var anchor = null;

      var canvases = document.querySelectorAll("canvas");
      for (var i = 0; i < canvases.length; i++) {
        var cv = canvases[i];
        if (!isVis(cv)) continue;
        var cr = cv.getBoundingClientRect();
        if (cr.width >= 88 && cr.width <= 380 && Math.abs(cr.width - cr.height) <= 24) {
          try {
            var d = cv.toDataURL("image/png");
            if (d && d.indexOf("data:image/") === 0 && d.length > 400) {
              src = d;
              anchor = cv;
              break;
            }
          } catch (_) {}
        }
      }

      if (!src) {
        var imgs = document.querySelectorAll("img");
        for (var j = 0; j < imgs.length; j++) {
          var im = imgs[j];
          if (!isVis(im) || !im.src) continue;
          var ir = im.getBoundingClientRect();
          if (ir.width < 88 || ir.width > 380 || Math.abs(ir.width - ir.height) > 24) continue;
          var hint = ((im.src || "") + " " + (im.className || "") + " " + (im.id || "") + " " + ((im.parentElement && im.parentElement.className) || "")).toLowerCase();
          var looksQR = im.src.indexOf("data:image/") === 0 || hint.indexOf("qr") >= 0 || hint.indexOf("scan") >= 0 || hint.indexOf("code") >= 0;
          if (!looksQR) continue;
          if (im.src.indexOf("data:image/") === 0) {
            src = im.src;
            anchor = im;
            break;
          }
          if (im.complete && im.naturalWidth >= 80) {
            try {
              var off = document.createElement("canvas");
              off.width = im.naturalWidth;
              off.height = im.naturalHeight;
              off.getContext("2d").drawImage(im, 0, 0);
              var url = off.toDataURL("image/png");
              if (url && url.length > 400) {
                src = url;
                anchor = im;
                break;
              }
            } catch (_) {}
          }
        }
      }

      var scope = anchor;
      for (var k = 0; k < 4 && scope && scope.parentElement; k++) scope = scope.parentElement;
      var txt = (scope && scope.innerText) ? scope.innerText : ((document.body && document.body.innerText) || "");
      var expired = /二维码已失效|二维码失效|已过期|点击刷新/.test(txt);
      var scanned = !expired && /扫码成功|已扫码|已扫描|请在手机上确认|手机上确认登录/.test(txt);

      if (src || scanned || expired) {
        window.top.postMessage({ __myliveQR: true, src: src, scanned: scanned, expired: expired }, "*");
      }
    } catch (_) {}
  }

  setInterval(scanOnce, 450);
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", scanOnce);
  } else {
    setTimeout(scanOnce, 120);
  }
})();`

type liveAuthUI struct {
	open        bool
	platform    livepkg.Platform
	wv          *mygo.WebView
	wvPlatform  livepkg.Platform
	showFullWeb bool
	qrSrc       string
	qrBmp       *ui.Bitmap
	qrScanned   bool
	qrExpired   bool
	qrSlow      bool
	pollGen     int
	pasteOpen   bool
	cookieDraft string
	cookieBox   ui.Handle
	errMsg      string
	dyStarted   bool
	huya        liveHuyaQR
	// direct: opened for one platform (a locked quality, 去登录, the
	// focused cell's), so it closes once that platform signs in.
	direct bool
}

// liveHuyaQR is 虎牙's own 扫码登录 (huya.QRLogin), apart from the WebView
// that 斗鱼's code and 网页密码登录 use.
type liveHuyaQR struct {
	gen     int
	cancel  context.CancelFunc
	bmp     *ui.Bitmap
	loading bool
	scanned bool
	expired bool
	err     string
}

// liveHuyaQRPoll is how often a shown 虎牙 code is asked after, and
// liveHuyaQRLife how long it is shown before it counts as expired.
const (
	liveHuyaQRPoll = 1500 * time.Millisecond
	liveHuyaQRLife = 3 * time.Minute
)

// liveStartHuyaQR shows a new 虎牙 code and asks after it until it is
// confirmed, expires, or the dialog moves on.
func (a *app) liveStartHuyaQR() {
	l := a.ensureLive()
	a.liveStopHuyaQR()
	ctx, cancel := context.WithCancel(context.Background())
	q := &l.auth.huya
	q.gen++
	gen := q.gen
	q.cancel = cancel
	q.bmp, q.loading, q.scanned, q.expired, q.err = nil, true, false, false, ""
	login := huya.NewQRLogin("")
	current := func() bool { return a.ml == l && l.auth.open && q.gen == gen }
	go func() {
		defer cancel()
		png, err := login.Start(ctx)
		var bmp *ui.Bitmap
		if err == nil {
			bmp, err = ui.DecodeBitmap(png)
		}
		ok := true
		a.call(func() {
			if ok = current(); !ok {
				return
			}
			q.loading = false
			if err != nil {
				q.err = "没拿到虎牙二维码：" + err.Error()
				return
			}
			q.bmp = bmp
		})
		if !ok || err != nil {
			return
		}
		deadline := time.Now().Add(liveHuyaQRLife)
		tk := time.NewTicker(liveHuyaQRPoll)
		defer tk.Stop()
		last := huya.QRStage(-1)
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
			stage, cookies, err := login.Poll(ctx)
			if ctx.Err() != nil {
				return
			}
			if stage != last || err != nil {
				last = stage
				log.Printf("huya qr: stage %d, %d cookies, err %v", stage, len(cookies), err)
			}
			expired := errors.Is(err, huya.ErrQRExpired) || err == nil && stage != huya.QRConfirmed && time.Now().After(deadline)
			done := expired || stage == huya.QRConfirmed
			a.post(func() {
				if !current() {
					return
				}
				q.scanned = stage == huya.QRScanned
				q.expired = expired
				if stage == huya.QRConfirmed {
					a.liveFinishHuyaQR(cookies)
				}
			})
			if done {
				return
			}
		}
	}()
}

// liveFinishHuyaQR keeps a confirmed 虎牙 login's cookies as 粘贴 Cookie
// and the WebView login do.
func (a *app) liveFinishHuyaQR(cookies []*http.Cookie) {
	l := a.ensureLive()
	list := make([]dy.Cookie, 0, len(cookies))
	for _, ck := range cookies {
		d := dy.Cookie{Name: ck.Name, Value: ck.Value, Domain: firstNonEmptyStr(ck.Domain, ".huya.com"), Path: firstNonEmptyStr(ck.Path, "/"),
			Secure: ck.Secure, HTTPOnly: ck.HttpOnly}
		if !ck.Expires.IsZero() {
			d.Expires = ck.Expires.Unix()
		}
		list = append(list, d)
	}
	if !hasLiveAuthCookies(livepkg.PlatformHuya, list) {
		l.auth.huya.err = "已在手机上确认，但没拿到登录 Cookie，请改用网页密码登录或粘贴 Cookie"
		return
	}
	if err := a.liveSaveCookies(livepkg.PlatformHuya, list); err != nil {
		l.auth.huya.err = "保存 Cookie 失败：" + err.Error()
		return
	}
	a.liveStopHuyaQR()
	a.toast = livePlatformLabel(livepkg.PlatformHuya) + " 登录成功，已解锁高码率原画"
	a.liveReloadPlatformCells(livepkg.PlatformHuya)
	a.liveSignedIn(livepkg.PlatformHuya)
}

// liveStopHuyaQR stops asking after the 虎牙 code shown, if one is.
func (a *app) liveStopHuyaQR() {
	if a.ml == nil {
		return
	}
	q := &a.ml.auth.huya
	q.gen++
	if q.cancel != nil {
		q.cancel()
		q.cancel = nil
	}
	q.loading = false
}

// liveSignedIn closes the dialog opened for platform p once p signs in.
func (a *app) liveSignedIn(p livepkg.Platform) {
	if l := a.ml; l != nil && l.auth.open && l.auth.direct && l.auth.platform == p {
		a.liveCloseAuthDialog()
	}
}

func (a *app) liveBiliQRActive() bool {
	return a.ml != nil && a.ml.auth.open && a.ml.auth.platform == livepkg.PlatformBili
}

func (a *app) liveStopInlineDouyinLogin() {
	if a.ml != nil && a.ml.auth.dyStarted {
		a.ml.auth.dyStarted = false
		if a.loginOpen {
			a.loginOpen, a.web.layout, a.login = false, false, login{}
			a.loginGen++
			a.web.touch()
		}
	}
}

func (a *app) liveSelectAuthPlatform(p livepkg.Platform) {
	l := a.ensureLive()
	if !liveHasAccount(p) {
		p = livepkg.PlatformHuya
	}
	if l.auth.platform != p {
		l.auth.cookieDraft = ""
		if l.auth.platform == livepkg.PlatformDouyin {
			a.liveStopInlineDouyinLogin()
		}
		if l.auth.platform == livepkg.PlatformHuya {
			a.liveStopHuyaQR()
		}
		if l.auth.wvPlatform != "" && l.auth.wvPlatform != p {
			a.liveDestroyAuthWebView()
		}
	}
	l.auth.platform = p
	l.auth.pasteOpen = false
	l.auth.showFullWeb = false
	l.auth.errMsg = ""

	if a.livePlatformLoggedIn(l, p) {
		return
	}
	switch p {
	case livepkg.PlatformHuya:
		if q := l.auth.huya; !q.loading && (q.bmp == nil || q.expired) {
			a.liveStartHuyaQR()
		}
	case livepkg.PlatformDouyu:
		if l.auth.wv == nil || l.auth.wvPlatform != p {
			a.liveStartWebLogin(p)
		}
	case livepkg.PlatformBili:
		b := a.ensureBili()
		if !b.qrLoading && (b.qrBmp == nil || b.qrStatus == bili.QRExpired) {
			a.biliStartQR()
		}
	case livepkg.PlatformDouyin:
		if a.win != nil && !a.loginOpen {
			l.auth.dyStarted = true
			a.openLogin()
		}
	case livepkg.PlatformYouTube:
		a.ensureYT()
	}
}

func (a *app) liveOpenAuthDialog(p livepkg.Platform) {
	l := a.ensureLive()
	l.auth.direct = liveHasAccount(p)
	if !liveHasAccount(p) {
		// Default to the first unauthenticated platform so the user immediately gets a scannable QR code.
		p = livepkg.PlatformHuya
		for _, cand := range liveAccountPlatforms {
			if !a.livePlatformLoggedIn(l, cand) {
				p = cand
				break
			}
		}
	}
	l.auth.open = true
	a.liveSelectAuthPlatform(p)
}

func (a *app) liveCloseAuthDialog() {
	if a.ml == nil {
		return
	}
	a.liveDestroyAuthWebView()
	a.liveStopInlineDouyinLogin()
	a.liveStopHuyaQR()
	if a.bili != nil && !a.bili.loginOpen && a.bili.qrCancel != nil {
		a.bili.qrCancel()
		a.bili.qrCancel = nil
		a.bili.qrLoading = false
	}
	a.ml.auth.open = false
	a.ml.auth.pasteOpen = false
	a.ml.auth.cookieDraft = ""
	a.ml.auth.showFullWeb = false
	a.ml.auth.errMsg = ""
	if a.ml.discoverOpen && a.ml.discoverNeedLogin && a.ml.discoverKeyword != "" && a.livePlatformLoggedIn(a.ml, livepkg.PlatformDouyin) {
		a.liveRunSearch(a.ml.discoverKeyword)
	}
}

func (a *app) liveDestroyAuthWebView() {
	if a.ml == nil {
		return
	}
	a.ml.auth.pollGen++
	if a.ml.auth.wv != nil {
		a.ml.auth.wv.Destroy()
		a.ml.auth.wv = nil
	}
	a.ml.auth.wvPlatform = ""
	a.ml.auth.qrSrc = ""
	a.ml.auth.qrBmp = nil
	a.ml.auth.qrScanned = false
	a.ml.auth.qrExpired = false
	a.ml.auth.qrSlow = false
	a.ml.auth.showFullWeb = false
}

func liveAuthURLAndSite(p livepkg.Platform) (loginURL, domain string) {
	switch p {
	case livepkg.PlatformHuya:
		return huyaLoginURL, "huya.com"
	case livepkg.PlatformDouyu:
		return douyuLoginURL, "douyu.com"
	default:
		return "", ""
	}
}

func hasLiveAuthCookies(p livepkg.Platform, cs []dy.Cookie) bool {
	for _, ck := range cs {
		name := strings.ToLower(strings.TrimSpace(ck.Name))
		val := strings.TrimSpace(ck.Value)
		if val == "" {
			continue
		}
		switch p {
		case livepkg.PlatformHuya:
			if (name == "yyuid" && val != "0") || name == "udb_biztoken" || name == "udb_l" || name == "udb_n" {
				return true
			}
		case livepkg.PlatformDouyu:
			if name == "acf_auth" || (name == "acf_uid" && val != "0") || name == "wan_auth37wan" {
				return true
			}
		}
	}
	return false
}

func (a *app) liveStartWebLogin(p livepkg.Platform) {
	l := a.ensureLive()
	loginURL, domain := liveAuthURLAndSite(p)
	if loginURL == "" {
		return
	}
	l.auth.platform = p
	l.auth.pasteOpen = false
	l.auth.errMsg = ""
	l.auth.qrSrc = ""
	l.auth.qrBmp = nil
	l.auth.qrScanned = false
	l.auth.qrExpired = false
	l.auth.qrSlow = false
	if a.win == nil {
		l.auth.errMsg = "当前无窗口环境，可使用下方粘贴 Cookie 登录"
		return
	}
	if l.auth.wv != nil && l.auth.wvPlatform == p {
		_ = l.auth.wv.Page().LoadURL(loginURL)
		return
	}
	a.liveDestroyAuthWebView()
	opts := mygo.PageOptions{
		PreloadScript:    liveAuthQRPreloadJS,
		PreloadAllFrames: true,
	}
	if runtime.GOOS == "darwin" {
		opts.UserAgentSuffix = safariUA
	}
	wv, err := a.win.NewWebView(mygo.WebViewOptions{
		URL:  loginURL,
		Page: opts,
	})
	if err != nil {
		l.auth.errMsg = "打开登录组件失败：" + err.Error()
		l.auth.pasteOpen = true
		return
	}
	wv.Page().SetAudioMuted(true)
	l.auth.wv = wv
	l.auth.wvPlatform = p
	l.auth.pollGen++
	gen := l.auth.pollGen
	startedAt := time.Now()

	go func() {
		ticker := time.NewTicker(650 * time.Millisecond)
		defer ticker.Stop()
		for range ticker.C {
			stop := false
			var list []mygo.Cookie
			var page *mygo.Page
			a.call(func() {
				if a.ml != l || !l.auth.open || l.auth.pollGen != gen || l.auth.wv == nil {
					stop = true
					return
				}
				page = l.auth.wv.Page()
				cs, cerr := sessionCookies(mygo.DefaultSession(), domain)
				if cerr == nil {
					list = cs
				}
			})
			if stop || page == nil {
				return
			}
			parsed := dyCookies(list)
			if hasLiveAuthCookies(p, parsed) {
				a.post(func() {
					if a.ml != l || l.auth.pollGen != gen {
						return
					}
					if err := a.liveSaveCookies(p, parsed); err == nil {
						a.liveDestroyAuthWebView()
						a.toast = livePlatformLabel(p) + " 登录成功，已解锁高码率原画"
						a.liveReloadPlatformCells(p)
						a.liveSignedIn(p)
					}
				})
				return
			}

			// Extract QR bitmap from background WebView state.
			ectx, ecancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			val, eerr := page.EvalContext(ectx, `return JSON.stringify(window.__myliveQRState || null)`)
			ecancel()
			var st struct {
				Src     string `json:"src"`
				Scanned bool   `json:"scanned"`
				Expired bool   `json:"expired"`
			}
			if rawStr, ok := val.(string); eerr == nil && ok && rawStr != "" && rawStr != "null" {
				_ = json.Unmarshal([]byte(rawStr), &st)
			}
			slow := time.Since(startedAt) > 8*time.Second
			a.post(func() {
				if a.ml != l || l.auth.pollGen != gen {
					return
				}
				if st.Src != "" && st.Src != l.auth.qrSrc {
					if comma := strings.IndexByte(st.Src, ','); comma > 0 {
						if pngData, derr := base64.StdEncoding.DecodeString(st.Src[comma+1:]); derr == nil {
							if bmp, berr := ui.DecodeBitmap(pngData); berr == nil {
								l.auth.qrSrc = st.Src
								l.auth.qrBmp = bmp
								l.auth.qrSlow = false
							}
						}
					}
				}
				l.auth.qrScanned = st.Scanned
				l.auth.qrExpired = st.Expired
				if l.auth.qrBmp == nil && slow {
					l.auth.qrSlow = true
				}
			})
		}
	}()
}

func (a *app) liveFinishWebLoginNow(p livepkg.Platform) {
	l := a.ensureLive()
	_, domain := liveAuthURLAndSite(p)
	if domain == "" {
		return
	}
	list, err := sessionCookies(mygo.DefaultSession(), domain)
	if err != nil {
		l.auth.errMsg = "读取网页 Cookie 失败：" + err.Error()
		return
	}
	parsed := dyCookies(list)
	if len(parsed) == 0 {
		l.auth.errMsg = "尚未检测到登录 Cookie，请先完成扫码或登录"
		return
	}
	if err := a.liveSaveCookies(p, parsed); err != nil {
		l.auth.errMsg = "保存 Cookie 失败：" + err.Error()
		return
	}
	a.liveDestroyAuthWebView()
	l.auth.errMsg = ""
	a.toast = "已保存 " + livePlatformLabel(p) + " 登录状态"
	a.liveReloadPlatformCells(p)
}

func (a *app) liveImportCookieText(p livepkg.Platform, raw string) {
	l := a.ensureLive()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		l.auth.errMsg = "请先粘贴 Cookie 内容"
		return
	}
	_, domain := liveAuthURLAndSite(p)
	var list []dy.Cookie
	if json.Unmarshal([]byte(trimmed), &list) != nil || len(list) == 0 {
		if parsed, err := tiktok.ParseImportedCookies(trimmed); err == nil && len(parsed) > 0 {
			list = parsed
		} else {
			for _, part := range strings.Split(trimmed, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
				k, v = strings.TrimSpace(k), strings.TrimSpace(v)
				if ok && k != "" && v != "" {
					list = append(list, dy.Cookie{Name: k, Value: v, Domain: "." + domain, Path: "/"})
				}
			}
		}
	}
	if len(list) == 0 {
		l.auth.errMsg = "无法识别粘贴的 Cookie 格式"
		return
	}
	if err := a.liveSaveCookies(p, list); err != nil {
		l.auth.errMsg = "保存 Cookie 失败：" + err.Error()
		return
	}
	l.auth.cookieDraft = ""
	l.auth.pasteOpen = false
	l.auth.errMsg = ""
	a.toast = "已导入 " + livePlatformLabel(p) + " Cookie"
	a.liveReloadPlatformCells(p)
}

func (a *app) liveSaveCookies(p livepkg.Platform, list []dy.Cookie) error {
	l := a.ensureLive()
	header, ok := formatCookiePairs(list)
	if !ok {
		return errors.New("空 Cookie")
	}
	path := a.liveCookiePath(p)
	if path != "" {
		data, err := json.MarshalIndent(list, "", "  ")
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	l.cookieMu.Lock()
	switch p {
	case livepkg.PlatformHuya:
		l.huyaCookieStr, l.huyaLoggedIn = header, true
	case livepkg.PlatformDouyu:
		l.douyuCookieStr, l.douyuLoggedIn = header, true
	}
	l.cookieMu.Unlock()
	return nil
}

func (a *app) liveLogoutPlatform(p livepkg.Platform) {
	l := a.ensureLive()
	switch p {
	case livepkg.PlatformYouTube:
		a.ytLogout()
		return
	case livepkg.PlatformBili:
		a.biliLogout()
		a.liveReloadPlatformCells(p)
		return
	case livepkg.PlatformDouyin:
		a.logout()
		a.liveReloadPlatformCells(p)
		return
	}
	a.liveDestroyAuthWebView()
	if path := a.liveCookiePath(p); path != "" {
		_ = os.Remove(path)
	}
	if a.win != nil {
		_, domain := liveAuthURLAndSite(p)
		if domain != "" {
			if sess := mygo.DefaultSession(); sess != nil {
				if cs, err := sessionCookies(sess, domain); err == nil {
					for _, ck := range cs {
						_ = mygo.Cookies.Delete(ck)
					}
				}
			}
		}
	}
	l.cookieMu.Lock()
	switch p {
	case livepkg.PlatformHuya:
		l.huyaCookieStr, l.huyaLoggedIn = "", false
	case livepkg.PlatformDouyu:
		l.douyuCookieStr, l.douyuLoggedIn = "", false
	}
	l.cookieMu.Unlock()
	a.toast = "已退出 " + livePlatformLabel(p) + " 账号"
	a.liveReloadPlatformCells(p)
}

// liveReloadPlatformCells reopens platform p's rooms after its account signs
// in or out, and asks the accounts again which followed rooms are on air.
func (a *app) liveReloadPlatformCells(p livepkg.Platform) {
	l := a.ml
	if l == nil {
		return
	}
	// Account rows belong to the old login. Remove them immediately; the
	// generation check in liveRefreshStatuses rejects its pending response.
	results := slices.DeleteFunc(slices.Clone(l.account.results), func(f livepkg.AccountFollows) bool { return f.Platform == p })
	var groups []string
	if l.follows != nil {
		groups = l.follows.Groups()
	}
	l.account.update(results, groups, l.statuses)
	a.liveResyncAccounts()
	// A failed link can remain in the sidebar without ever creating a cell.
	// Discard the previous account's result without subscribing on login.
	if p == livepkg.PlatformYouTube && (l.resolving || l.inputBrowserURL != "") {
		fallback := l.inputPlatform
		if fallback == "" {
			fallback = l.platformFilter
		}
		if parsed := livepkg.ParseInput(strings.TrimSpace(l.rawInput), fallback); parsed.Platform == p {
			l.cancelResolve()
			l.inputHint = "账号状态已更新，请重新解析直播链接"
			l.inputBrowserURL = livepkg.CanonicalURL(p, parsed.RoomID)
		}
	}
	if p == livepkg.PlatformYouTube {
		l.cancelYTEnrichment()
		reload := func(cell *liveCell) {
			if !cell.hasRoom() || cell.platform != p {
				return
			}
			// Signed playback plans belong to the account that resolved them.
			// Drop them even when a paused or hidden cell cannot restart yet.
			cell.releaseStreamOnly()
			cell.stopDanmaku()
			cell.plan = livepkg.StreamPlan{}
			cell.hasPlan = false
			cell.activeURL, cell.activeProto = "", ""
			if cell.paused || cell.occludedSuspended || cell.owner == nil && l.modeSuspended {
				return
			}
			a.liveLoadStreamForCell(cell, true)
			a.liveConnectDanmakuForCell(cell)
		}
		for _, cell := range l.cells {
			reload(cell)
		}
		for _, lw := range l.windows {
			if !lw.closed {
				reload(lw.cell)
			}
		}
		return
	}
	for i := range l.cells {
		if l.cells[i].hasRoom() && l.cells[i].platform == p && !l.cells[i].paused && !l.cells[i].occludedSuspended {
			a.liveLoadCellStream(i, true)
			a.liveConnectCellDanmaku(i)
		}
	}
	for _, lw := range l.windows {
		if !lw.closed && lw.cell != nil && lw.cell.hasRoom() && lw.cell.platform == p && !lw.cell.paused {
			a.liveLoadStreamForCell(lw.cell, true)
			a.liveConnectDanmakuForCell(lw.cell)
		}
	}
}

func (a *app) liveAuthUsesDouyinWeb() bool {
	return a.mode == modeLive && a.ml != nil && a.ml.auth.open && a.ml.auth.platform == livepkg.PlatformDouyin
}

func (a *app) liveAuthShowsWebView() bool {
	if a.mode != modeLive || a.ml == nil {
		return false
	}
	if a.loginOpen && a.login.verify && a.web.v != nil {
		return true
	}
	if !a.ml.auth.open {
		return false
	}
	l := a.ml
	plat := l.auth.platform
	fullWeb := (plat == livepkg.PlatformHuya || plat == livepkg.PlatformDouyu) && l.auth.showFullWeb && l.auth.wv != nil
	return fullWeb
}

func (a *app) liveDialogs(c *ui.Context) {
	l := a.ml
	if l == nil || !l.auth.open {
		return
	}
	if !liveHasAccount(l.auth.platform) {
		l.auth.platform = livepkg.PlatformHuya
	}

	plat := l.auth.platform
	dyVerify := plat == livepkg.PlatformDouyin && a.loginOpen && a.login.verify && a.web.v != nil
	fullWeb := (plat == livepkg.PlatformHuya || plat == livepkg.PlatformDouyu) && l.auth.showFullWeb && l.auth.wv != nil

	w, h := c.Size()
	panelW := min(float32(onOff(fullWeb || dyVerify, 780, 620)), w-40)
	panelH := min(float32(onOff(fullWeb || dyVerify, 600, 470)), h-40)

	open := l.auth.open
	ui.DialogBase(c.Key("live-auth-dlg"), &open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.52))
		panel.Width(panelW).Height(panelH).Radius(14).Clip().Background(pal.popover).
			Border(1, pal.popoverBd).Shadow(0, 20, 52, -10, pal.cardShadow).Label(tl("直播平台账号管理"))
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).Fill().Background(ui.Transparent).Children(func() {
			// Offscreen WebViews mounted at 4x4 while extracting QR bitmaps in background
			if l.auth.wv != nil && !fullWeb {
				ui.WebView(c.Key("live-auth-wv-bg"), l.auth.wv).Absolute().Top(0).Left(0).Size(360, 360).Opacity(0).ZIndex(-3)
			}
			if plat == livepkg.PlatformDouyin && a.web.v != nil && !dyVerify {
				ui.WebView(c.Key("live-auth-dy-bg"), a.web.v).Absolute().Top(0).Left(0).Size(360, 360).Opacity(0).ZIndex(-3)
			}

			ui.Column(c).Fill().Children(func() {
				// Top dialog header
				ui.Row(c.Key("live-auth-head")).Height(46).PaddingX(16).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl("直播平台账号")).FontSize(14.5).FontWeight(600).TextColor(pal.strong)
					ui.Text(c, tl("管理直播平台登录状态")).FontSize(12).TextColor(pal.muted).Grow(1).SingleLine()
					if iconButton(c.Key("live-auth-close"), iconClose, 15, pal.muted, "关闭").Clicked() {
						a.liveCloseAuthDialog()
					}
				})
				ui.Box(c).Height(1).Background(pal.hairline)

				// Two-Column Body: Left Platform Rail + Right QR / Account Pane
				ui.Row(c.Key("live-auth-split")).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
					// Platform selector includes the desktop YouTube account.
					ui.Scroll(c.Key("live-auth-rail")).Width(184).MinHeight(0).Shrink(0).Padding(10).Gap(6).
						Background(pal.raised).Children(func() {
						for _, p := range liveAccountPlatforms {
							itemPlat := p
							selected := l.auth.platform == itemPlat
							logged := a.livePlatformLoggedIn(l, itemPlat)

							btn := ui.ButtonBase(c.Key("auth-nav:" + string(itemPlat))).Row().Height(46).Shrink(0).PaddingX(10).Gap(10).
								Radius(9).AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).
								Label(tl(livePlatformLabel(itemPlat)))
							switch {
							case selected:
								btn.Background(pal.popover).Border(1, pal.cardBorder)
							case btn.Hovered():
								btn.Background(pal.hover)
							}
							btn.Children(func() {
								livePlatformBadge(c, itemPlat, 26)
								ui.Text(c, tl(livePlatformLabel(itemPlat))).FontSize(13).FontWeight(onOff(selected, 600, 500)).
									TextColor(onOff(selected, pal.strong, pal.text)).Grow(1).SingleLine()
								ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).
									Background(onOff(logged, ui.Hex("#10b981"), pal.faint.Alpha(0.45)))
							})
							if btn.Clicked() {
								a.liveSelectAuthPlatform(itemPlat)
							}
						}

						ui.Spacer(c)
						loggedCnt := a.liveLoggedInCount(l)
						ui.Row(c).Padding(4, 6).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, tl(fmt.Sprintf("已登录 %d/%d 平台", loggedCnt, len(liveAccountPlatforms)))).
								FontSize(11.5).TextColor(pal.faint).SingleLine()
						})
					})

					ui.Box(c).Width(1).Background(pal.hairline)

					// 2. Right Column: Direct QR Card / Account Status / Optional Fallback
					ui.Column(c.Key("live-auth-pane")).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
						a.liveAuthRightPane(c, l, plat, fullWeb, dyVerify)
					})
				})
			})
		})
	})
	if !open && l.auth.open {
		a.liveCloseAuthDialog()
	}
}

func (a *app) liveAuthRightPane(c *ui.Context, l *liveApp, plat livepkg.Platform, fullWeb, dyVerify bool) {
	if plat == livepkg.PlatformYouTube {
		a.liveYouTubeAccountPane(c, l)
		return
	}
	logged := a.livePlatformLoggedIn(l, plat)
	pCol := livePlatformColor(plat)

	// 1. Logged-in state card
	if logged && !l.auth.pasteOpen {
		ui.Column(c.Key("auth-logged:" + string(plat))).Fill().Center().Padding(24).Gap(12).Children(func() {
			livePlatformBadge(c, plat, 48)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(ui.Hex("#10b981"))
				ui.Text(c, tl(livePlatformLabel(plat)+" 已登录")).FontSize(15).FontWeight(600).TextColor(pal.strong)
			})
			desc := "已自动解锁该平台高码率原画直播流"
			if plat == livepkg.PlatformBili {
				desc = "已解锁原画蓝光直播流与互动弹幕发送"
			} else if plat == livepkg.PlatformDouyin {
				desc = "已解锁高码率直播流与纯净实时弹幕"
			}
			ui.Text(c, tl(desc)).FontSize(12.5).TextColor(pal.muted).TextAlign(ui.Center)

			ui.Row(c).Gap(8).Padding(6, 0, 0, 0).Children(func() {
				if plat == livepkg.PlatformHuya || plat == livepkg.PlatformDouyu {
					if ui.Button(c.Key("auth-upd-cookie:"+string(plat)), tl("更新 Cookie")).Clicked() {
						l.auth.pasteOpen = true
						l.auth.errMsg = ""
					}
				}
				if ui.Button(c.Key("auth-logout:"+string(plat)), tl("退出登录")).Clicked() {
					a.liveLogoutPlatform(plat)
				}
			})
		})
		return
	}

	// 2. Manual Cookie Paste Subview (Huya / Douyu secondary option)
	if l.auth.pasteOpen && (plat == livepkg.PlatformHuya || plat == livepkg.PlatformDouyu) {
		ui.Column(c.Key("live-auth-paste-panel")).Fill().Center().Padding(24).Gap(12).Children(func() {
			ui.Text(c, tl("粘贴 "+livePlatformLabel(plat)+" Cookie")).FontSize(14.5).FontWeight(600).TextColor(pal.strong)
			ui.Text(c, tl("支持浏览器 Cookie 键值对、Copy as cURL 或 Cookie-Editor JSON")).
				FontSize(12).TextColor(pal.muted).TextAlign(ui.Center)
			ui.Row(c).FillWidth().Height(34).PaddingX(10).Radius(8).AlignItems(ui.Center).
				Background(pal.searchTint).Border(1, pal.searchBorder).Children(func() {
				in := ui.TextInputBase(c.Key("live-auth-cookie-in"), &l.auth.cookieDraft).Bind(&l.auth.cookieBox).
					Grow(1).MinWidth(0).Placeholder(tl("name=value; ...")).FontSize(12).Label(tl("Cookie 输入框"))
				if in.Submitted() {
					a.liveImportCookieText(plat, l.auth.cookieDraft)
				}
			})
			if l.auth.errMsg != "" {
				ui.Text(c, tl(l.auth.errMsg)).FontSize(12).TextColor(pal.accent).TextAlign(ui.Center)
			}
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c.Key("live-auth-clip"), tl("从剪贴板导入")).Clicked() {
					clip := mygo.Clipboard.ReadText()
					l.auth.cookieDraft = clip
					a.liveImportCookieText(plat, clip)
				}
				if ui.Button(c.Key("live-auth-save-paste"), tl("确认保存")).Clicked() {
					a.liveImportCookieText(plat, l.auth.cookieDraft)
				}
				if ui.Button(c.Key("live-auth-back-qr"), tl("返回扫码")).Clicked() {
					l.auth.pasteOpen = false
					l.auth.errMsg = ""
					a.liveSelectAuthPlatform(plat)
				}
			})
		})
		return
	}

	// 3. Inline Full WebView Fallback (only when user clicks "网页密码登录" or Douyin asks for slide captcha)
	if fullWeb {
		ui.Row(c.Key("live-auth-wv-bar")).Height(38).PaddingX(14).Gap(8).AlignItems(ui.Center).Background(pal.raised).Children(func() {
			ui.Text(c, tl("登录后将自动保存状态")).FontSize(12).TextColor(pal.muted).Grow(1).SingleLine()
			if ui.Button(c.Key("live-auth-wv-done"), tl("完成并保存")).Clicked() {
				a.liveFinishWebLoginNow(plat)
			}
			if ui.Button(c.Key("live-auth-wv-qr"), tl("返回二维码")).Clicked() {
				l.auth.showFullWeb = false
			}
		})
		ui.Box(c).Height(1).Background(pal.hairline)
		ui.WebView(c.Key("live-auth-wv"), l.auth.wv).Grow(1)
		return
	}
	if dyVerify {
		ui.Row(c.Key("live-auth-dy-vbar")).Height(38).PaddingX(14).Gap(8).AlignItems(ui.Center).Background(pal.raised).Children(func() {
			ui.Text(c, tl("请完成抖音安全验证")).FontSize(12).TextColor(pal.muted).Grow(1).SingleLine()
			if ui.Button(c.Key("live-auth-dy-retry"), tl("重新扫码")).Clicked() {
				a.reloadLogin()
			}
		})
		ui.Box(c).Height(1).Background(pal.hairline)
		ui.WebView(c.Key("live-auth-dy-wv"), a.web.v).Grow(1)
		return
	}

	// 4. Direct Scannable QR Card (Default for ALL 4 Platforms!)
	var (
		qrBmp     *ui.Bitmap
		loading   bool
		expired   bool
		scanned   bool
		statusTxt string
		onRefresh func()
	)
	switch plat {
	case livepkg.PlatformBili:
		b := a.ensureBili()
		qrBmp = b.qrBmp
		loading = b.qrLoading
		expired = b.qrStatus == bili.QRExpired
		scanned = b.qrStatus == bili.QRScanned
		statusTxt = firstNonEmptyStr(b.qrErr, b.qrMsg, "打开 哔哩哔哩 App 扫码登录")
		onRefresh = func() { a.biliStartQR() }

	case livepkg.PlatformDouyin:
		qrBmp = a.login.qr
		loading = qrBmp == nil && !a.login.qrSlow
		scanned = strings.HasPrefix(a.login.status, "已扫码")
		expired = strings.Contains(a.login.status, "过期")
		statusTxt = firstNonEmptyStr(a.login.status, "打开 抖音 App 扫码登录")
		onRefresh = func() {
			if a.win == nil {
				return
			}
			if a.loginOpen {
				a.reloadLogin()
			} else {
				l.auth.dyStarted = true
				a.openLogin()
			}
		}

	case livepkg.PlatformHuya:
		q := l.auth.huya
		qrBmp, loading, expired, scanned = q.bmp, q.loading, q.expired, q.scanned
		switch {
		case q.err != "":
			statusTxt = q.err
		case scanned:
			statusTxt = "已扫码，请在虎牙 App 上确认登录"
		case expired:
			statusTxt = "二维码已过期，请点击刷新"
		case qrBmp != nil:
			statusTxt = "打开 虎牙直播 App 扫码登录"
		default:
			statusTxt = "正在获取虎牙登录二维码…"
		}
		onRefresh = a.liveStartHuyaQR

	case livepkg.PlatformDouyu:
		qrBmp = l.auth.qrBmp
		loading = qrBmp == nil && !l.auth.qrSlow && l.auth.errMsg == ""
		expired = l.auth.qrExpired
		scanned = l.auth.qrScanned
		switch {
		case l.auth.errMsg != "":
			statusTxt = l.auth.errMsg
		case scanned:
			statusTxt = "已扫码，请在斗鱼 App 上确认登录"
		case expired:
			statusTxt = "二维码已过期，请点击刷新"
		case qrBmp != nil:
			statusTxt = "打开 斗鱼 App 扫码登录"
		case l.auth.qrSlow:
			statusTxt = "二维码加载较慢，可刷新或切换网页登录"
		default:
			statusTxt = "正在获取斗鱼登录二维码…"
		}
		onRefresh = func() { a.liveStartWebLogin(livepkg.PlatformDouyu) }
	}

	ui.Column(c.Key("auth-qr-card:" + string(plat))).Fill().Center().Padding(20).Gap(12).Children(func() {
		// Header pill with official platform icon
		ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
			livePlatformBadge(c, plat, 19)
			ui.Text(c, tl(livePlatformLabel(plat)+" 扫码登录")).FontSize(14).FontWeight(600).TextColor(pal.strong)
		})

		// Pure white 212x212 QR container
		ui.Box(c.Key("auth-qr-frame:"+string(plat))).Size(212, 212).Padding(12).Radius(14).Center().
			Background(white).Border(1, pal.cardBorder).Children(func() {
			switch {
			case qrBmp != nil:
				ui.Image(c, qrBmp).Size(188, 188).Fit(ui.Contain).Opacity(onOff(scanned || expired, float32(0.24), 1))
				if expired {
					ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(8).
						Background(ui.RGBA(255, 255, 255, 0.86)).Children(func() {
						ui.Text(c, tl("二维码已过期")).FontSize(12.5).FontWeight(600).TextColor(ui.Hex("#111827"))
						if ui.Button(c.Key("auth-qr-exp-btn:"+string(plat)), tl("刷新二维码")).Clicked() && onRefresh != nil {
							onRefresh()
						}
					})
				} else if scanned {
					ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(6).
						Background(ui.RGBA(255, 255, 255, 0.86)).Children(func() {
						ui.Text(c, tl("扫码成功")).FontSize(13.5).FontWeight(600).TextColor(ui.Hex("#059669"))
						ui.Text(c, tl("请在手机上点击确认")).FontSize(11.5).TextColor(ui.Hex("#374151"))
					})
				}
			case loading:
				ui.Spinner(c).Size(24, 24).TextColor(pCol).Label(tl("正在加载二维码"))
			default:
				ui.Column(c).Center().Gap(8).Padding(12).Children(func() {
					livePlatformBadge(c, plat, 34)
					if ui.Button(c.Key("auth-qr-retry:"+string(plat)), tl("重新获取")).Clicked() && onRefresh != nil {
						onRefresh()
					}
				})
			}
		})

		ui.Text(c, tl(statusTxt)).FontSize(12.5).FontWeight(onOff(scanned, 600, 400)).
			TextColor(onOff(scanned, ui.Hex("#10b981"), pal.muted)).TextAlign(ui.Center).MaxLines(2)

		// Quiet secondary action row
		ui.Row(c.Key("auth-qr-actions:" + string(plat))).Gap(8).AlignItems(ui.Center).Children(func() {
			if onRefresh != nil {
				if ui.Button(c.Key("auth-qr-refresh:"+string(plat)), tl("刷新二维码")).Clicked() {
					onRefresh()
				}
			}
			if plat == livepkg.PlatformHuya || plat == livepkg.PlatformDouyu {
				// 虎牙's code is its own: its web page opens as this is clicked.
				if l.auth.wv != nil || plat == livepkg.PlatformHuya {
					if ui.Button(c.Key("auth-show-web:"+string(plat)), tl("网页密码登录")).Clicked() {
						if l.auth.wv == nil || l.auth.wvPlatform != plat {
							a.liveStartWebLogin(plat)
						}
						l.auth.showFullWeb = l.auth.wv != nil
					}
				}
				if ui.Button(c.Key("auth-open-paste:"+string(plat)), tl("粘贴 Cookie")).Clicked() {
					l.auth.pasteOpen = true
					l.auth.errMsg = ""
				}
			}
		})
	})
}
