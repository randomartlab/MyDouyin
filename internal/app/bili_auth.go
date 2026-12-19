package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	qrcode "github.com/skip2/go-qrcode"

	"douyin/internal/bili"
)

const (
	biliQRPollInterval  = 2 * time.Second
	biliWebPollInterval = 1500 * time.Millisecond
	biliWebLoginURL     = "https://passport.bilibili.com/login"
	biliWebLoginDomain  = "bilibili.com"
)

var (
	biliWebViewAvailableFn = mygo.WebViewAvailable
	biliReadWebCookiesFn   = readBiliSessionCookies
	biliReadClipboardFn    = func() string { return mygo.Clipboard.ReadText() }
)

type biliAuthTab uint8

const (
	biliAuthTabQR biliAuthTab = iota
	biliAuthTabAppQR
	biliAuthTabWeb
	biliAuthTabCookie
)

type biliLoginState struct {
	tab biliAuthTab

	webView    *mygo.WebView
	webSession *mygo.Session
	webStatus  string
	webErr     string
	webBusy    bool
	webGen     int
	webCancel  context.CancelFunc

	cookieInput string
	cookieBox   ui.Handle
	cookieBusy  bool
	cookieErr   string
	cookieGen   int
}

var (
	biliLoginStatesMu      sync.Mutex
	biliLoginStates        = map[*biliApp]*biliLoginState{}
	biliAppAuthDismissedMu sync.Mutex
	biliAppAuthDismissed   = map[*biliApp]string{}
)

func biliAppAuthAccountKey(b *biliApp) string {
	if b == nil {
		return ""
	}
	if b.account.MID > 0 {
		return strconv.FormatInt(b.account.MID, 10)
	}
	return "signed-in"
}

func biliIsAppAuthDismissed(b *biliApp) bool {
	if b == nil {
		return false
	}
	key := biliAppAuthAccountKey(b)
	biliAppAuthDismissedMu.Lock()
	defer biliAppAuthDismissedMu.Unlock()
	return biliAppAuthDismissed[b] == key
}

func biliDismissAppAuthPrompt(b *biliApp) {
	if b == nil {
		return
	}
	key := biliAppAuthAccountKey(b)
	biliAppAuthDismissedMu.Lock()
	biliAppAuthDismissed[b] = key
	biliAppAuthDismissedMu.Unlock()
}

func biliClearAppAuthDismissed(b *biliApp) {
	if b == nil {
		return
	}
	biliAppAuthDismissedMu.Lock()
	delete(biliAppAuthDismissed, b)
	biliAppAuthDismissedMu.Unlock()
}

func biliLoginStateOf(b *biliApp) *biliLoginState {
	if b == nil {
		return nil
	}
	biliLoginStatesMu.Lock()
	defer biliLoginStatesMu.Unlock()
	st := biliLoginStates[b]
	if st == nil {
		st = &biliLoginState{tab: biliAuthTabQR}
		biliLoginStates[b] = st
	}
	return st
}

func biliLoginStatePeek(b *biliApp) *biliLoginState {
	if b == nil {
		return nil
	}
	biliLoginStatesMu.Lock()
	defer biliLoginStatesMu.Unlock()
	return biliLoginStates[b]
}

func biliDropLoginState(b *biliApp) {
	if b == nil {
		return
	}
	biliLoginStatesMu.Lock()
	delete(biliLoginStates, b)
	biliLoginStatesMu.Unlock()
}

func readBiliSessionCookies(sess *mygo.Session) ([]mygo.Cookie, error) {
	if sess == nil {
		sess = mygo.DefaultSession()
	}
	list, err := sessionCookies(sess, biliWebLoginDomain)
	if err == nil && biliCookiesHaveSessdata(list, time.Now()) {
		return list, nil
	}
	var merged []mygo.Cookie
	if err == nil {
		merged = append(merged, list...)
	}
	for _, rawURL := range []string{"https://www.bilibili.com", "https://passport.bilibili.com"} {
		if more, merr := sess.Cookies.List(mygo.CookieFilter{URL: rawURL}); merr == nil {
			merged = append(merged, more...)
		}
	}
	if len(merged) > 0 {
		return merged, nil
	}
	return list, err
}

func biliCookiesHaveSessdata(list []mygo.Cookie, now time.Time) bool {
	_, sessdata := biliExtractWebCookies(list, "", now)
	return sessdata != ""
}

func biliExtractWebCookies(list []mygo.Cookie, acTimeValue string, now time.Time) (cookieStr, sessdata string) {
	type entry struct {
		val    string
		isRoot bool
	}
	picked := make(map[string]entry, len(list))
	for _, ck := range list {
		host := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ck.Domain)), ".")
		if host != "" && host != biliWebLoginDomain && !strings.HasSuffix(host, "."+biliWebLoginDomain) {
			continue
		}
		if !ck.Expires.IsZero() && !ck.Expires.After(now) {
			continue
		}
		name := strings.TrimSpace(ck.Name)
		val := strings.TrimSpace(ck.Value)
		if name == "" || val == "" {
			continue
		}
		isRoot := host == biliWebLoginDomain
		if prev, exists := picked[name]; !exists || (isRoot && !prev.isRoot) {
			picked[name] = entry{val: val, isRoot: isRoot}
		}
	}
	sess := picked["SESSDATA"].val
	if sess == "" {
		return "", ""
	}
	if ac := strings.TrimSpace(acTimeValue); ac != "" {
		if _, exists := picked["ac_time_value"]; !exists {
			picked["ac_time_value"] = entry{val: ac, isRoot: true}
		}
	}
	names := make([]string, 0, len(picked))
	for name := range picked {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+"="+picked[name].val)
	}
	return strings.Join(parts, "; "), sess
}

func biliReadACTimeValue(ctx context.Context, p *mygo.Page) string {
	if p == nil {
		return ""
	}
	ectx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	val, err := p.EvalContext(ectx, `return (() => { try { return localStorage.getItem("ac_time_value") || ""; } catch (e) { return ""; } })()`)
	if err != nil {
		return ""
	}
	s, _ := val.(string)
	return strings.TrimSpace(s)
}

// Settings shows all accounts before their modes have been visited. Only
// open the local Bilibili profile here if a store exists. Verification waits
// for entry into MyBili.
func (a *app) restoreBiliProfile() {
	dir := a.biliDir()
	if dir == "" {
		return
	}
	for _, name := range []string{"bilibili-accounts.json", "bilibili-session.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
			continue
		}
		b := a.ensureBili()
		b.signedIn, b.account = b.svc.LoggedIn(), b.svc.CurrentAccount()
		if !b.signedIn {
			raw, err := os.ReadFile(filepath.Join(dir, name))
			log.Printf("bili: startup no active session store=%s readable=%t valid_json=%t saved_accounts=%d", name, err == nil, json.Valid(raw), len(b.savedAccounts()))
		}
		return
	}
	log.Print("bili: startup session stores missing")
}

// NavAccount clears persisted credentials on a negative result. Validate
// its response before that decision, using the same device and WBI cache.
// Supplying an API client to bili.New would also set a whole-stream timeout
// on videos, so keep the library's separate streaming client.
type desktopBili struct {
	*bili.Client
	media *http.Client
}

func (b *desktopBili) MediaClient() *http.Client { return b.media }

// Only account verification interprets a negative reply as logout. Other
// callers of /nav (e.g. anonymous WBI key refresh) need the original reply.
func (b *desktopBili) NavAccount(ctx context.Context) (bili.Account, bool, error) {
	return b.Client.NavAccount(context.WithValue(ctx, biliNavCheck{}, b.Client))
}

func newDesktopBili(cfg bili.Config) bili.Service {
	media := cfg.HTTPClient
	if media == nil {
		media = bili.New(bili.Config{Direct: cfg.Direct}).MediaClient()
		// Match bili.New's API timeouts and connection pool.
		tr := media.Transport.(*http.Transport).Clone()
		tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		tr.TLSHandshakeTimeout = 0
		tr.ResponseHeaderTimeout = 15 * time.Second
		cfg.HTTPClient = &http.Client{Transport: tr, Timeout: 20 * time.Second}
	}
	hc := *cfg.HTTPClient
	if hc.Transport == nil {
		hc.Transport = http.DefaultTransport
	}
	hc.Transport = biliNavTransport{hc.Transport}
	cfg.HTTPClient = &hc
	return &desktopBili{Client: bili.New(cfg), media: media}
}

type biliNavCheck struct{}

var errBiliNavIncomplete = errors.New("bili: inconclusive nav response")

type biliNavTransport struct{ http.RoundTripper }

func (tr biliNavTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := tr.RoundTripper.RoundTrip(req)
	svc, _ := req.Context().Value(biliNavCheck{}).(*bili.Client)
	if err != nil || svc == nil || req.URL.Path != "/x/web-interface/nav" {
		return resp, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("bili: nav HTTP %d", resp.StatusCode)
		return resp, nil
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	var nav struct {
		Code *int `json:"code"`
		Data struct {
			Login *bool           `json:"isLogin"`
			MID   json.RawMessage `json:"mid"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &nav) != nil || nav.Code == nil {
		return nil, errBiliNavIncomplete
	}
	mid, _ := strconv.ParseInt(strings.Trim(string(nav.Data.MID), `"`), 10, 64)
	if *nav.Code != -101 && (*nav.Code != 0 || nav.Data.Login == nil || *nav.Data.Login && mid <= 0) {
		log.Printf("bili: inconclusive nav code=%d", *nav.Code)
		return nil, errBiliNavIncomplete
	}
	// A switch while /nav was in flight must not invalidate the new account.
	cookie, _ := req.Cookie("SESSDATA")
	if cookie == nil || !svc.LoggedIn() {
		return nil, errBiliNavIncomplete
	}
	for _, saved := range svc.Accounts() {
		if saved.Active && (saved.Session.SESSDATA != cookie.Value || mid > 0 && saved.MID != strconv.FormatInt(mid, 10)) {
			log.Print("bili: nav account mismatch, ignoring reply")
			return nil, errBiliNavIncomplete
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return resp, nil
}

// biliCheckAuth validates any persisted Bilibili session on entry to MyBili
// and triggers RSA-OAEP cookie rotation in the background if needed.
func (a *app) biliCheckAuth() {
	b := a.bili
	if b == nil || b.svc == nil || b.authChecked {
		return
	}
	b.authChecked = true
	b.signedIn = b.svc.LoggedIn()
	b.account = b.svc.CurrentAccount()
	if b.signedIn {
		a.biliRefreshActiveAccountAsync(b)
	}
}

func (a *app) biliRefreshActiveAccountAsync(b *biliApp) {
	if b == nil || b.svc == nil {
		return
	}
	svc := b.svc
	gen := b.acctGen
	verify := func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		defer cancel()
		acc, ok, err := svc.NavAccount(ctx)
		a.post(func() {
			if a.bili != b || b.acctGen != gen {
				return
			}
			if err != nil {
				log.Printf("bili: nav verification inconclusive (%s), keeping local session", authFailure(err))
				return
			}
			if !ok {
				log.Print("bili: nav rejected login, signed out")
			}
			b.signedIn, b.account = ok, acc
		})
		return err == nil && ok
	}
	go func() {
		if !verify() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if refreshed, err := svc.CheckAndRefreshCookie(ctx); err != nil {
			log.Printf("bili: cookie refresh failed (%s)", authFailure(err))
		} else if refreshed {
			verify()
		}
	}()
}

func (b *biliApp) accountMgr() bili.AccountManager {
	if b == nil || b.svc == nil {
		return nil
	}
	am, _ := b.svc.(bili.AccountManager)
	return am
}

func (b *biliApp) appAuthMgr() bili.AppAuthManager {
	if b == nil || b.svc == nil {
		return nil
	}
	mgr, _ := b.svc.(bili.AppAuthManager)
	return mgr
}

func (b *biliApp) hasAppAuth() bool {
	mgr := b.appAuthMgr()
	return mgr != nil && mgr.HasAppAuth()
}

func (b *biliApp) savedAccounts() []bili.SavedAccount {
	if am := b.accountMgr(); am != nil {
		return am.Accounts()
	}
	if b == nil || !b.signedIn {
		return nil
	}
	mid := ""
	if b.account.MID > 0 {
		mid = strconv.FormatInt(b.account.MID, 10)
	}
	vipStatus := 0
	if b.account.IsVIP() {
		vipStatus = 1
	}
	return []bili.SavedAccount{{
		MID:       mid,
		Name:      b.account.Name,
		Avatar:    b.account.Avatar,
		Level:     b.account.Level,
		VIPType:   b.account.VIPType,
		VIPStatus: vipStatus,
		VIPLabel:  b.account.VIPLabel,
		Coins:     b.account.Coins,
		Active:    true,
	}}
}

func (b *biliApp) vipProvider() (bili.SavedAccount, bool) {
	if am := b.accountMgr(); am != nil {
		return am.ActiveVIPProvider()
	}
	return bili.SavedAccount{}, false
}

// biliOpenLogin opens the Bilibili login modal (QR / App Auth / WebView / Cookie) and starts on QR login.
func (a *app) biliOpenLogin() {
	b := a.ensureBili()
	if b == nil || b.svc == nil {
		return
	}
	b.accountOpen = false
	b.loginOpen = true
	a.biliCloseWebLogin()
	st := biliLoginStateOf(b)
	st.tab = biliAuthTabQR
	st.cookieInput = ""
	st.cookieErr = ""
	st.cookieBusy = false
	st.cookieGen++
	a.biliStartQR()
}

// biliOpenAppAuth opens the Bilibili login modal directly on the APP QR
// authorization tab so users can obtain an access_key for personalized App feeds.
func (a *app) biliOpenAppAuth() {
	b := a.ensureBili()
	if b == nil || b.svc == nil {
		return
	}
	b.accountOpen = false
	b.loginOpen = true
	a.biliCloseWebLogin()
	st := biliLoginStateOf(b)
	st.tab = biliAuthTabAppQR
	st.cookieInput = ""
	st.cookieErr = ""
	st.cookieBusy = false
	st.cookieGen++
	a.biliStartAppQR()
}

func (a *app) biliStopQR() {
	b := a.bili
	if b == nil {
		return
	}
	b.qrGen++
	if b.qrCancel != nil {
		b.qrCancel()
		b.qrCancel = nil
	}
	b.qrLoading = false
}

func (a *app) biliCloseLogin() {
	b := a.bili
	if b == nil {
		return
	}
	b.loginOpen = false
	a.biliStopQR()
	a.biliCloseWebLogin()
	if st := biliLoginStatePeek(b); st != nil {
		st.cookieGen++
		st.cookieInput = ""
		st.cookieErr = ""
		st.cookieBusy = false
	}
	biliDropLoginState(b)
}

func (a *app) biliSwitchAuthTab(tab biliAuthTab) {
	b := a.bili
	if b == nil {
		return
	}
	st := biliLoginStateOf(b)
	if st.tab == tab {
		return
	}
	st.tab = tab
	st.cookieErr = ""
	switch tab {
	case biliAuthTabQR:
		a.biliCloseWebLogin()
		a.biliStartQR()
	case biliAuthTabAppQR:
		a.biliCloseWebLogin()
		a.biliStartAppQR()
	case biliAuthTabWeb:
		a.biliStopQR()
		a.biliOpenWebLogin()
	case biliAuthTabCookie:
		a.biliStopQR()
		a.biliCloseWebLogin()
	}
}

func (a *app) biliStartQR() {
	a.biliStartQRFlow(false)
}

func (a *app) biliStartAppQR() {
	a.biliStartQRFlow(true)
}

func (a *app) biliStartQRFlow(appAuth bool) {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	a.biliStopQR()
	var appMgr bili.AppAuthManager
	if appAuth {
		appMgr = b.appAuthMgr()
		if appMgr == nil {
			b.qrErr = "当前环境暂不支持 APP 授权"
			b.qrMsg = ""
			b.qrKey = ""
			b.qrURL = ""
			b.qrBmp = nil
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.qrCancel = cancel
	gen := b.qrGen
	b.qrLoading = true
	b.qrErr = ""
	b.qrKey = ""
	b.qrURL = ""
	b.qrBmp = nil
	b.qrStatus = bili.QRWaiting
	if appAuth {
		b.qrMsg = "正在生成 APP 授权二维码…"
	} else {
		b.qrMsg = "正在生成登录二维码…"
	}
	svc := b.svc
	qrActive := func() bool {
		if a.bili != b || b.qrGen != gen {
			return false
		}
		if !appAuth && a.liveBiliQRActive() {
			return true
		}
		wantTab := biliAuthTabQR
		if appAuth {
			wantTab = biliAuthTabAppQR
		}
		return b.loginOpen && biliLoginStateOf(b).tab == wantTab
	}

	go func() {
		gctx, gcancel := context.WithTimeout(ctx, biliRequestTimeout)
		var (
			qr  bili.QRCode
			err error
		)
		if appAuth {
			qr, err = appMgr.AppQRGenerate(gctx)
		} else {
			qr, err = svc.QRGenerate(gctx)
		}
		gcancel()
		var bmp *ui.Bitmap
		if err == nil {
			if pngBytes, perr := qrcode.Encode(qr.URL, qrcode.Medium, 256); perr == nil {
				if decoded, derr := ui.DecodeBitmap(pngBytes); derr == nil {
					bmp = decoded
				}
			}
		}
		a.post(func() {
			if !qrActive() {
				return
			}
			b.qrLoading = false
			if err != nil {
				b.qrErr = err.Error()
				b.qrMsg = ""
				return
			}
			b.qrKey = qr.Key
			b.qrURL = qr.URL
			b.qrBmp = bmp
			b.qrStatus = bili.QRWaiting
			if appAuth {
				b.qrMsg = "请使用哔哩哔哩 App 扫码授权"
			} else {
				b.qrMsg = "请使用哔哩哔哩 App 扫码登录"
			}
		})
		if err != nil {
			return
		}

		// Poll passport.bilibili.com until confirmed, expired, or cancelled.
		pollInterval := b.qrPollInterval
		if pollInterval <= 0 {
			pollInterval = biliQRPollInterval
		}
		tk := time.NewTicker(pollInterval)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
			pctx, pcancel := context.WithTimeout(ctx, 12*time.Second)
			var (
				res  bili.QRPollResult
				perr error
			)
			if appAuth {
				res, perr = appMgr.AppQRPoll(pctx, qr.Key)
			} else {
				res, perr = svc.QRPoll(pctx, qr.Key)
			}
			pcancel()
			if ctx.Err() != nil {
				return
			}
			if perr != nil {
				if appAuth && strings.HasPrefix(perr.Error(), "bili:") {
					errText := perr.Error()
					a.post(func() {
						if !qrActive() {
							return
						}
						b.qrErr = errText
						b.qrMsg = ""
					})
					return
				}
				continue
			}
			done := res.Status == bili.QRExpired || res.Status == bili.QRSuccess
			a.post(func() {
				if !qrActive() {
					return
				}
				b.qrStatus = res.Status
				b.qrMsg = res.Message
				if res.Status == bili.QRSuccess {
					if appAuth {
						a.biliOnAppAuthSuccess(res.Account)
					} else {
						a.biliOnLoginSuccess(res.Account)
					}
				}
			})
			if done {
				return
			}
		}
	}()
}

func (a *app) biliCloseWebLogin() {
	b := a.bili
	if b == nil {
		return
	}
	st := biliLoginStatePeek(b)
	if st == nil {
		return
	}
	st.webGen++
	if st.webCancel != nil {
		st.webCancel()
		st.webCancel = nil
	}
	if st.webView != nil {
		st.webView.Destroy()
		st.webView = nil
	}
	st.webSession = nil
	st.webBusy = false
	st.webStatus = ""
	st.webErr = ""
}

func (a *app) biliOpenWebLogin() {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	a.biliCloseWebLogin()
	st := biliLoginStateOf(b)
	if !biliWebViewAvailableFn() {
		st.webStatus = "当前环境不支持内置网页登录，请切换至 Cookie 登录或扫码登录"
		return
	}
	if a.win == nil {
		st.webStatus = "需要桌面窗口才能打开内置网页登录，请切换至 Cookie 登录或扫码登录"
		return
	}

	st.webStatus = "正在打开 B 站网页登录…"
	webSess := mygo.NewEphemeralSession()
	v, err := a.win.NewWebView(mygo.WebViewOptions{
		URL: biliWebLoginURL,
		Page: mygo.PageOptions{
			Session:         webSess,
			UserAgentSuffix: safariUA,
		},
		BackgroundColor: onOff(pal.dark, "#1b1c23", "#ffffff"),
	})
	if err != nil {
		st.webStatus = "打开内置网页登录失败，请切换至 Cookie 登录或扫码登录"
		st.webErr = err.Error()
		return
	}
	st.webView = v
	st.webSession = webSess
	st.webStatus = "请在下方页面登录 B 站（支持密码、短信或国际版账号），成功后将自动导入"

	p := v.Page()
	p.SetAudioMuted(true)

	ctx, cancel := context.WithCancel(context.Background())
	st.webCancel = cancel
	gen := st.webGen
	live := func() bool {
		return ctx.Err() == nil && a.bili == b && st.webGen == gen && b.loginOpen && st.tab == biliAuthTabWeb
	}
	post := func(fn func()) {
		a.post(func() {
			if live() {
				fn()
			}
		})
	}
	p.OnDidFailLoad(func(e *mygo.LoadError) {
		if e == nil || e.URL == "about:blank" || e.Code == -999 {
			return
		}
		desc := e.Description
		post(func() {
			if !st.webBusy {
				st.webStatus = "网页登录加载失败，可稍后重试或切换至 Cookie 登录"
				st.webErr = desc
			}
		})
	})

	svc := b.svc
	readCookies := biliReadWebCookiesFn
	go func() {
		tk := time.NewTicker(biliWebPollInterval)
		defer tk.Stop()
		var lastFailedSess string
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
			list, err := readCookies(webSess)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				continue
			}
			_, sessdata := biliExtractWebCookies(list, "", time.Now())
			if sessdata == "" || sessdata == lastFailedSess {
				continue
			}
			acTime := biliReadACTimeValue(ctx, p)
			cookieStr, sessdata := biliExtractWebCookies(list, acTime, time.Now())
			if sessdata == "" || sessdata == lastFailedSess {
				continue
			}
			post(func() {
				st.webBusy = true
				st.webStatus = "检测到登录凭证，正在验证账号…"
				st.webErr = ""
			})
			ictx, icancel := context.WithTimeout(ctx, biliRequestTimeout)
			acc, ierr := svc.ImportCookie(ictx, cookieStr)
			icancel()
			if ctx.Err() != nil {
				return
			}
			if ierr == nil {
				post(func() {
					st.webBusy = false
					a.biliOnLoginSuccess(acc)
				})
				return
			}
			lastFailedSess = sessdata
			errStr := ierr.Error()
			post(func() {
				st.webBusy = false
				st.webStatus = "登录凭证验证未通过，请重新登录"
				st.webErr = errStr
			})
		}
	}()
}

func (a *app) biliImportWebViewCookiesNow() {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	st := biliLoginStateOf(b)
	if st.webBusy || st.webView == nil {
		return
	}
	st.webBusy = true
	st.webErr = ""
	st.webStatus = "正在读取网页 Cookie…"
	gen := st.webGen
	svc := b.svc
	webSess := st.webSession
	p := st.webView.Page()
	readCookies := biliReadWebCookiesFn
	go func() {
		list, err := readCookies(webSess)
		if err != nil {
			errStr := err.Error()
			a.post(func() {
				if a.bili != b || st.webGen != gen {
					return
				}
				st.webBusy = false
				st.webStatus = "读取网页 Cookie 失败"
				st.webErr = errStr
			})
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		defer cancel()
		acTime := biliReadACTimeValue(ctx, p)
		cookieStr, sessdata := biliExtractWebCookies(list, acTime, time.Now())
		if sessdata == "" {
			a.post(func() {
				if a.bili != b || st.webGen != gen {
					return
				}
				st.webBusy = false
				st.webStatus = "尚未检测到 SESSDATA，请先在网页中完成登录"
			})
			return
		}
		acc, ierr := svc.ImportCookie(ctx, cookieStr)
		a.post(func() {
			if a.bili != b || st.webGen != gen {
				return
			}
			st.webBusy = false
			if ierr != nil {
				st.webStatus = "导入网页凭证失败"
				st.webErr = ierr.Error()
				return
			}
			a.biliOnLoginSuccess(acc)
		})
	}()
}

func (a *app) biliSubmitCookieImport() {
	b := a.ensureBili()
	if b == nil || b.svc == nil {
		return
	}
	st := biliLoginStateOf(b)
	if st.cookieBusy {
		return
	}
	raw := strings.TrimSpace(st.cookieInput)
	if raw == "" {
		st.cookieErr = "请先粘贴包含 SESSDATA 的 B 站 Cookie"
		return
	}
	st.cookieBusy = true
	st.cookieErr = ""
	st.cookieGen++
	gen := st.cookieGen
	svc := b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		acc, err := svc.ImportCookie(ctx, raw)
		cancel()
		a.post(func() {
			if a.bili != b || st.cookieGen != gen {
				return
			}
			st.cookieBusy = false
			if err != nil {
				st.cookieErr = err.Error()
				return
			}
			st.cookieInput = ""
			a.biliOnLoginSuccess(acc)
		})
	}()
}

func (a *app) biliResetAccountViews(b *biliApp) {
	if b == nil {
		return
	}
	if b.dynamic != nil {
		b.dynamic.reset()
	}
	if b.liveFollowing != nil {
		b.liveFollowing.reset()
	}
	if b.mine != nil {
		b.mine.resetAll()
	}
	for _, l := range b.pgcFollows {
		if l != nil {
			l.reset()
		}
	}
	a.liveReloadPlatformCells("bilibili")

	for _, p := range b.stack {
		if p.post != nil {
			p.post.panel = newBiliPostPanel(p.video)
			a.biliLoadComments(p.post.panel.comments, false)
		}
		if p.space != nil && p.space.posts != nil {
			p.space.posts.resetFeed()
			a.biliLoadPosts(p.space.posts)
		}
	}

	// Immediately upgrade/refresh active player stream, subtitles, video relations,
	// and comments across the main player and any open child video windows.
	for _, bp := range b.allPlayers() {
		cid := bp.currentCID()
		if cid > 0 {
			pos := bp.currentPos()
			bp.wantQN = 0
			bp.releasePlayer()
			a.biliLoadStream(bp, cid, pos)
			bp.infoLoaded = false
			bp.infoLoading = false
			a.biliLoadPlayerInfo(bp, cid)
		}
		bp.relLoaded = false
		a.biliLoadRelations(bp)
		if bp.comments != nil && bp.comments.oid > 0 {
			a.biliLoadComments(bp.comments, true)
		}
	}
	if b.player == nil {
		if top := b.top(); top != nil && top.kind == biliPageSpace && top.space != nil {
			a.biliLoadSpaceProfile(top.space, top)
			a.biliLoadSpaceVideos(top.space, true)
		} else if len(b.stack) == 0 {
			switch b.root {
			case biliRootHome:
				if b.partitionID == 0 {
					a.biliRefreshHome(0)
				}
			case biliRootDynamic:
				a.biliLoadDynamic(true)
			case biliRootLiveFollowing:
				a.biliLoadLiveLobby(false)
			case biliRootPGC:
				if b.pgcType == biliPGCMine {
					a.biliLoadPGCActive(true)
				}
			case biliRootMine:
				a.biliEnsureMineLoaded()
			}
		}
	}
}

func (a *app) biliClearSignedOutViews(b *biliApp) {
	if b == nil {
		return
	}
	if b.dynamic != nil {
		b.dynamic.reset()
	}
	if b.liveFollowing != nil {
		b.liveFollowing.reset()
	}
	if b.mine != nil {
		b.mine.resetAll()
	}
	for _, l := range b.pgcFollows {
		if l != nil {
			l.reset()
		}
	}
	for _, bp := range b.allPlayers() {
		bp.rel = bili.VideoRelation{}
		bp.relLoaded = false
		bp.following = false
	}
}

func (a *app) biliOnLoginSuccess(acc bili.Account) {
	b := a.bili
	if b == nil {
		return
	}
	b.acctGen++
	b.signedIn = true
	b.account = acc
	biliClearAppAuthDismissed(b)
	a.biliCloseLogin()
	name := strings.TrimSpace(acc.Name)
	if name == "" {
		name = "B 站账号"
	}
	a.toast = "已登录 B 站：" + name
	a.biliResetAccountViews(b)
}

func (a *app) biliOnAppAuthSuccess(acc bili.Account) {
	b := a.bili
	if b == nil {
		return
	}
	b.acctGen++
	if b.svc != nil {
		b.signedIn = b.svc.LoggedIn()
		if acc.MID <= 0 {
			acc = b.svc.CurrentAccount()
		}
	} else {
		b.signedIn = true
	}
	b.account = acc
	biliClearAppAuthDismissed(b)
	a.biliCloseLogin()
	if name := strings.TrimSpace(acc.Name); name != "" {
		a.toast = "已开启个性化 App 推荐：" + name
	} else {
		a.toast = "已开启个性化 App 推荐"
	}
	if b.root != biliRootHome || b.partitionID != 0 || len(b.stack) > 0 {
		b.homeList(0).reset()
	}
	a.biliResetAccountViews(b)
}

func (a *app) biliSwitchAccount(mid string) {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	am := b.accountMgr()
	if am == nil {
		return
	}
	if err := am.SwitchAccount(mid); err != nil {
		a.toast = "切换账号失败：" + err.Error()
		return
	}
	b.acctGen++
	b.signedIn = b.svc.LoggedIn()
	b.account = b.svc.CurrentAccount()
	b.accountOpen = false
	name := biliFirstNonEmpty(b.account.Name, "UID "+mid)
	a.toast = "已切换 B 站账号：" + name
	a.biliResetAccountViews(b)
	a.biliRefreshActiveAccountAsync(b)
}

func (a *app) biliRemoveAccount(mid string) {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	am := b.accountMgr()
	if am == nil {
		return
	}
	removedMID, _ := strconv.ParseInt(strings.TrimSpace(mid), 10, 64)
	wasActive := b.account.MID > 0 && strconv.FormatInt(b.account.MID, 10) == strings.TrimSpace(mid)
	if err := am.RemoveAccount(mid); err != nil {
		a.toast = "移除账号失败：" + err.Error()
		return
	}
	if wasActive {
		b.acctGen++
		b.signedIn = b.svc.LoggedIn()
		b.account = b.svc.CurrentAccount()
		if b.signedIn {
			name := biliFirstNonEmpty(b.account.Name, "B 站账号")
			a.toast = "已移除账号，当前使用：" + name
			a.biliResetAccountViews(b)
			a.biliRefreshActiveAccountAsync(b)
		} else {
			b.accountOpen = false
			a.biliClearSignedOutViews(b)
			a.toast = "已移除 B 站账号"
		}
		return
	}
	a.toast = "已移除 B 站账号"
	// If the currently playing stream was borrowed from the removed VIP account,
	// re-resolve immediately so the player switches to another VIP or active account.
	for _, bp := range b.allPlayers() {
		if removedMID > 0 && bp.pb.VIPProviderMID == removedMID {
			if cid := bp.currentCID(); cid > 0 {
				pos := bp.currentPos()
				bp.wantQN = 0
				bp.releasePlayer()
				a.biliLoadStream(bp, cid, pos)
			}
		}
	}
}

func (a *app) biliLogout() {
	b := a.bili
	if b == nil || b.svc == nil || b.logoutBusy {
		return
	}
	b.logoutBusy = true
	svc := b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		_ = svc.Logout(ctx)
		cancel()
		stillIn := svc.LoggedIn()
		nextAcc := svc.CurrentAccount()
		a.post(func() {
			if a.bili != b {
				return
			}
			b.logoutBusy = false
			b.accountOpen = false
			b.acctGen++
			if stillIn {
				b.signedIn = true
				b.account = nextAcc
				name := biliFirstNonEmpty(nextAcc.Name, "B 站账号")
				a.toast = "已退出当前账号，已切换至：" + name
				a.biliResetAccountViews(b)
				a.biliRefreshActiveAccountAsync(b)
				return
			}
			b.signedIn = false
			b.account = bili.Account{}
			biliClearAppAuthDismissed(b)
			a.biliClearSignedOutViews(b)
			a.toast = "已退出 B 站账号"
		})
	}()
}

func (a *app) biliModalOpen() bool {
	if a.mode != modeBili || a.bili == nil {
		return false
	}
	if a.bili.loginOpen || a.bili.accountOpen {
		return true
	}
	if a.bili.player != nil && a.bili.player.favOpen {
		return true
	}
	return false
}

// biliLoginDialog renders the Bilibili login modal supporting QR scan,
// built-in WebView login, and Cookie paste import.
func (a *app) biliLoginDialog(c *ui.Context) {
	b := a.bili
	if a.mode != modeBili || b == nil || !b.loginOpen {
		return
	}
	st := biliLoginStateOf(b)
	_, winH := c.Size()
	isWeb := st.tab == biliAuthTabWeb
	panelW := onOff[float32](isWeb, 540, 448)

	dlg := ui.DialogBase(c.Key("bili-login"), &b.loginOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.56))
		panel.Width(panelW).Padding(20, 22).Gap(14).Radius(18).
			AlignItems(ui.Stretch).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 20, 48, -12, pal.cardShadow).Label(tl("登录 bilibili"))
		if isWeb {
			panel.Height(min(620, max(460, winH-56)))
		}

		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).Children(func() {
				if biliLogo != nil {
					ui.Image(c, biliLogo).Size(22, 22).Radius(6).Fit(ui.Cover)
				}
				ui.Text(c, tl("登录 bilibili")).FontSize(15.5).FontWeight(700).TextColor(pal.strong)
			})
			if iconButton(c.Key("bili-login-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				a.biliCloseLogin()
			}
		})

		type authTabItem struct {
			id    biliAuthTab
			key   string
			label string
		}
		tabs := []authTabItem{{biliAuthTabQR, "qr", "扫码登录"}}
		if b.appAuthMgr() != nil {
			tabs = append(tabs, authTabItem{biliAuthTabAppQR, "app-qr", "APP 授权"})
		}
		tabs = append(tabs,
			authTabItem{biliAuthTabWeb, "web", "网页登录"},
			authTabItem{biliAuthTabCookie, "cookie", "Cookie 登录"},
		)
		ui.Row(c.Key("bili-auth-tabs")).Padding(3).Gap(3).Radius(10).
			Background(onOff(pal.dark, ui.RGBA(0, 0, 0, 0.28), ui.RGBA(17, 20, 30, 0.06))).
			Border(1, pal.hairline).Children(func() {
			for _, tb := range tabs {
				tabID := tb.id
				on := st.tab == tabID
				btn := ui.ButtonBase(c.Key("bili-auth-tab:" + tb.key)).Height(28).Radius(7).Grow(1).Center().
					FocusRing(false).AccessSelected(on).Label(tl(tb.label))
				switch {
				case on:
					btn.Background(onOff(pal.dark, ui.Hex("#2c2e38"), ui.Hex("#ffffff")))
				case btn.Hovered():
					btn.Background(pal.hover)
				}
				btn.Children(func() {
					ui.Text(c, tl(tb.label)).FontSize(12.5).FontWeight(onOff(on, 600, 500)).
						TextColor(onOff(on, pal.strong, pal.muted)).SingleLine()
				})
				if btn.Clicked() {
					a.biliSwitchAuthTab(tabID)
				}
			}
		})

		switch st.tab {
		case biliAuthTabQR:
			a.biliLoginQRBody(c, b, false)
		case biliAuthTabAppQR:
			a.biliLoginQRBody(c, b, true)
		case biliAuthTabWeb:
			a.biliLoginWebBody(c, st)
		case biliAuthTabCookie:
			a.biliLoginCookieBody(c, st)
		}
	})
	if dlg.Dismissed() {
		a.biliCloseLogin()
	}
}

func (a *app) biliLoginQRBody(c *ui.Context, b *biliApp, appAuth bool) {
	restart := a.biliStartQR
	hint := "登录后解锁 1080P+/4K DASH 高清画质、AI 字幕、云端进度及完整互动"
	if appAuth {
		restart = a.biliStartAppQR
		hint = "使用哔哩哔哩 App 扫码完成客户端授权，开启个性化 App 推荐（同时支持直接登录）"
	}
	ui.Column(c.Key("bili-qr-body")).AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Text(c, tl(hint)).
			FontSize(12).TextColor(pal.muted).TextAlign(ui.Center)

		// Crisp QR code box with pure white quiet zone for instant mobile scanning.
		ui.Box(c.Key("bili-qr-frame")).Size(216, 216).Padding(12).Radius(14).
			Background(white).Border(1, pal.hairline).Center().Children(func() {
			switch {
			case b.qrLoading:
				ui.Text(c, tl("正在生成二维码…")).FontSize(12.5).TextColor(ui.Hex("#555a66"))
			case b.qrErr != "":
				ui.Column(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl(b.qrErr)).FontSize(12).TextColor(biliAccent).TextAlign(ui.Center).MaxLines(3)
					if ui.Button(c.Key("bili-qr-retry"), tl("重新获取")).Clicked() {
						restart()
					}
				})
			case b.qrBmp != nil:
				ui.Image(c, b.qrBmp).Size(192, 192).Fit(ui.Contain)
				if b.qrStatus == bili.QRExpired {
					ui.Column(c.Key("bili-qr-expired")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
						Background(ui.RGBA(0, 0, 0, 0.74)).Center().Gap(10).Children(func() {
						ui.Text(c, tl("二维码已过期")).FontSize(13).FontWeight(600).TextColor(white)
						if ui.Button(c.Key("bili-qr-refresh"), tl("点击刷新")).Clicked() {
							restart()
						}
					})
				}
			default:
				ui.Text(c, tl("二维码准备中…")).FontSize(12.5).TextColor(ui.Hex("#555a66"))
			}
		})

		if b.qrMsg != "" {
			col := pal.muted
			weight := 500
			switch b.qrStatus {
			case bili.QRScanned:
				col = pal.accent
				weight = 600
			case bili.QRExpired:
				col = ui.Hex("#ff9f43")
			}
			ui.Text(c, tl(b.qrMsg)).FontSize(13).FontWeight(weight).TextColor(col).TextAlign(ui.Center)
		}

		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("bili-qr-reload"), tl("刷新二维码")).Disabled(b.qrLoading).Clicked() {
				restart()
			}
			if ui.Button(c.Key("bili-qr-cancel"), tl("取消")).Clicked() {
				a.biliCloseLogin()
			}
		})
	})
}

func (a *app) biliShouldShowAppAuthPrompt(b *biliApp) bool {
	if b == nil || b.partitionID != 0 || !b.signedIn {
		return false
	}
	if a.biliRecSource(b) != biliRecSourceApp {
		return false
	}
	if b.appAuthMgr() == nil || b.hasAppAuth() {
		return false
	}
	return !biliIsAppAuthDismissed(b)
}

func (a *app) biliAppAuthPromptBanner(c *ui.Context, b *biliApp) {
	ui.Row(c.Key("bili-app-auth-prompt")).Padding(7, 12).Gap(10).Radius(10).AlignItems(ui.Center).
		Background(pal.accent.Alpha(0.08)).Border(1, pal.accent.Alpha(0.24)).Children(func() {
		ui.Text(c, tl("当前 App 推荐未完成客户端授权，可能仅展示游客推荐")).
			FontSize(12.5).TextColor(pal.text).Grow(1).Shrink(1).MinWidth(0).MaxLines(2)
		act := ui.ButtonBase(c.Key("bili-app-auth-go")).Height(26).PaddingX(10).Radius(6).
			Center().FocusRing(false).Cursor(ui.CursorPointer).Label(tl("扫码开启个性化推荐"))
		act.Background(onOff(act.Hovered(), pal.accent.Alpha(0.24), pal.accent.Alpha(0.16))).
			Border(1, pal.accent.Alpha(0.38)).Children(func() {
			ui.Text(c, tl("扫码开启个性化推荐")).FontSize(12).FontWeight(600).TextColor(pal.accent).SingleLine()
		})
		if act.Clicked() {
			a.biliOpenAppAuth()
		}
		if iconButton(c.Key("bili-app-auth-dismiss"), iconClose, 13, pal.muted, "暂不提示").Clicked() {
			biliDismissAppAuthPrompt(b)
		}
	})
}

func (a *app) biliLoginWebBody(c *ui.Context, st *biliLoginState) {
	ui.Column(c.Key("bili-web-body")).Grow(1).MinHeight(0).Gap(10).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if st.webStatus != "" {
				ui.Text(c, tl(st.webStatus)).FontSize(12).TextColor(pal.muted).Grow(1).Shrink(1).MinWidth(0).MaxLines(2)
			} else {
				ui.Spacer(c)
			}
			if ui.Button(c.Key("bili-web-import"), tl(onOff(st.webBusy, "验证中…", "已完成登录，导入凭证"))).
				Disabled(st.webBusy || st.webView == nil).Clicked() {
				a.biliImportWebViewCookiesNow()
			}
		})
		if st.webErr != "" {
			ui.Text(c, tl(st.webErr)).FontSize(11.5).TextColor(biliAccent).MaxLines(2)
		}
		if st.webView != nil {
			ui.WebView(c.Key("bili-web-login-view"), st.webView).FillWidth().Grow(1)
		} else {
			ui.Column(c.Key("bili-web-fallback")).FillWidth().Grow(1).Center().Gap(12).Padding(24).Radius(12).Background(pal.hover).Children(func() {
				ui.Text(c, tl(biliFirstNonEmpty(st.webStatus, "正在准备 B 站网页登录…"))).
					FontSize(13).TextColor(pal.muted).TextAlign(ui.Center).MaxLines(3)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if ui.Button(c.Key("bili-web-to-cookie"), tl("改用 Cookie 登录")).Clicked() {
						a.biliSwitchAuthTab(biliAuthTabCookie)
					}
					if ui.Button(c.Key("bili-web-to-qr"), tl("返回扫码登录")).Clicked() {
						a.biliSwitchAuthTab(biliAuthTabQR)
					}
				})
			})
		}
	})
}

func (a *app) biliLoginCookieBody(c *ui.Context, st *biliLoginState) {
	ui.Column(c.Key("bili-cookie-body")).Gap(12).Children(func() {
		ui.Text(c, tl("粘贴包含 SESSDATA 与 bili_jct 的 Cookie（支持 Header 或 JSON 格式）")).
			FontSize(12).LineHeight(1.45).TextColor(pal.muted)

		focused := c.Focused(st.cookieBox)
		ui.Row(c.Key("bili-cookie-wrap")).Height(38).PaddingX(12).Radius(10).AlignItems(ui.Center).
			Background(onOff(focused, pal.searchFocus, pal.searchTint)).
			Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
			in := ui.TextInputBase(c.Key("bili-cookie-input"), &st.cookieInput).Bind(&st.cookieBox).Grow(1).
				Placeholder(tl("SESSDATA=...; bili_jct=...; DedeUserID=...")).FontSize(13).Label(tl("B 站 Cookie 输入框"))
			if in.Submitted() && !in.Composing() {
				a.biliSubmitCookieImport()
			}
		})

		if st.cookieErr != "" {
			ui.Text(c, tl(st.cookieErr)).FontSize(12).TextColor(biliAccent).MaxLines(3)
		}

		ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("bili-cookie-paste"), tl("粘贴")).Disabled(st.cookieBusy).Clicked() {
				st.cookieInput = strings.TrimSpace(biliReadClipboardFn())
				st.cookieErr = ""
			}
			if ui.Button(c.Key("bili-cookie-submit"), tl(onOff(st.cookieBusy, "验证中…", "导入并验证"))).
				Disabled(st.cookieBusy).Clicked() {
				a.biliSubmitCookieImport()
			}
			if ui.Button(c.Key("bili-cookie-cancel"), tl("取消")).Clicked() {
				a.biliCloseLogin()
			}
		})
	})
}

// biliAccountDialog shows the signed-in Bilibili user profile, multi-account
// switcher, VIP HD borrowing notice, add-account login trigger, and logout action.
func (a *app) biliAccountDialog(c *ui.Context) {
	b := a.bili
	if a.mode != modeBili || b == nil || !b.accountOpen {
		return
	}
	acc := b.account
	accounts := b.savedAccounts()
	vipProv, hasVIPProv := b.vipProvider()
	ui.DialogBase(c.Key("bili-acc"), &b.accountOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(384).Padding(20, 22).Gap(12).Radius(16).
			AlignItems(ui.Stretch).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl("B 站账号"))
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			a.biliAvatar(c, b, acc.Avatar, acc.Name, 48)
			ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(biliFirstNonEmpty(acc.Name, "B 站用户"))).FontSize(15.5).FontWeight(700).TextColor(pal.strong).SingleLine()
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if acc.Level > 0 {
						ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(pal.hover).Children(func() {
							ui.Text(c, fmt.Sprintf("LV%d", acc.Level)).FontSize(10.5).FontWeight(700).TextColor(pal.text)
						})
					}
					if acc.IsVIP() {
						vipLabel := biliFirstNonEmpty(acc.VIPLabel, "大会员")
						ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(pal.accent.Alpha(0.16)).Children(func() {
							ui.Text(c, tl(vipLabel)).FontSize(10.5).FontWeight(600).TextColor(pal.accent)
						})
					}
					if b.hasAppAuth() {
						ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).Background(ui.Hex("#22c55e").Alpha(0.16)).Children(func() {
							ui.Text(c, tl("APP 已授权")).FontSize(10.5).FontWeight(600).TextColor(ui.Hex("#22c55e"))
						})
					}
				})
			})
			if iconButton(c.Key("bili-acc-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				b.accountOpen = false
			}
		})

		ui.Row(c).Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("UID %d", acc.MID)).FontSize(12).TextColor(pal.faint)
			ui.Spacer(c)
			ui.Text(c, tl(fmt.Sprintf("硬币 %.1f", acc.Coins))).FontSize(12.5).FontWeight(600).TextColor(pal.text)
		})

		if !acc.IsVIP() && hasVIPProv {
			ui.Row(c.Key("bili-acc-vip-hint")).Padding(8, 10).Radius(8).AlignItems(ui.Center).
				Background(pal.accent.Alpha(0.10)).Border(1, pal.accent.Alpha(0.24)).Children(func() {
				ui.Text(c, tl("高清视频流将自动优先使用大会员账号 "+vipProv.DisplayName())).
					FontSize(12).FontWeight(500).TextColor(pal.accent).MaxLines(2)
			})
		}

		if b.appAuthMgr() != nil && !b.hasAppAuth() {
			ui.Row(c.Key("bili-acc-app-auth")).Padding(8, 10).Gap(8).Radius(8).AlignItems(ui.Center).
				Background(pal.hover).Border(1, pal.hairline).Children(func() {
				ui.Text(c, tl("扫码授权后可开启个性化 App 推荐")).
					FontSize(12).TextColor(pal.muted).Grow(1).Shrink(1).MinWidth(0).MaxLines(2)
				if ui.Button(c.Key("bili-acc-app-auth-btn"), tl("APP 授权")).Clicked() {
					a.biliOpenAppAuth()
				}
			})
		}

		ui.Box(c).Height(1).Background(pal.hairline)

		if len(accounts) > 0 {
			ui.Text(c, tl("已保存账号")).FontSize(12).FontWeight(600).TextColor(pal.faint)
			ui.Column(c.Key("bili-acc-list")).Gap(6).Children(func() {
				for _, item := range accounts {
					dispName := item.DisplayName()
					rowKey := item.MID
					if rowKey == "" {
						rowKey = dispName
					}
					ui.Row(c.Key("bili-acc-row:"+rowKey)).Padding(6, 8).Gap(8).Radius(10).AlignItems(ui.Center).
						Background(onOff(item.Active, pal.hover, ui.Transparent)).Children(func() {
						a.biliAvatar(c, b, item.Avatar, dispName, 28)
						ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, tl(dispName)).FontSize(13).FontWeight(onOff(item.Active, 600, 500)).
									TextColor(pal.text).SingleLine().Shrink(1).MinWidth(0)
								if item.IsVIP() {
									badge := biliFirstNonEmpty(item.VIPLabel, "大会员")
									ui.Row(c).Height(17).PaddingX(5).Radius(4).AlignItems(ui.Center).Shrink(0).
										Background(pal.accent.Alpha(0.16)).Children(func() {
										ui.Text(c, tl(badge)).FontSize(10).FontWeight(600).TextColor(pal.accent).SingleLine()
									})
								}
							})
							if item.MID != "" {
								ui.Text(c, fmt.Sprintf("UID %s", item.MID)).FontSize(10.5).TextColor(pal.faint).SingleLine()
							}
						})
						if item.Active {
							ui.Row(c).Height(22).PaddingX(7).Radius(6).AlignItems(ui.Center).Shrink(0).
								Background(pal.accent.Alpha(0.12)).Children(func() {
								ui.Text(c, tl("当前使用")).FontSize(11).FontWeight(600).TextColor(pal.accent).SingleLine()
							})
						} else if item.MID != "" && b.accountMgr() != nil {
							sw := ui.ButtonBase(c.Key("bili-acc-sw:" + item.MID)).Height(24).PaddingX(8).Radius(6).
								Center().FocusRing(false).Cursor(ui.CursorPointer).Label(tl("切换 " + dispName))
							sw.Background(onOff(sw.Hovered(), pal.accent.Alpha(0.18), pal.hover)).Children(func() {
								ui.Text(c, tl("切换")).FontSize(11.5).FontWeight(600).TextColor(onOff(sw.Hovered(), pal.accent, pal.text)).SingleLine()
							})
							if sw.Clicked() {
								a.biliSwitchAccount(item.MID)
							}
							rm := ui.ButtonBase(c.Key("bili-acc-rm:" + item.MID)).Height(24).PaddingX(8).Radius(6).
								Center().FocusRing(false).Cursor(ui.CursorPointer).Label(tl("移除 " + dispName))
							if rm.Hovered() {
								rm.Background(pal.hover)
							}
							rm.Children(func() {
								ui.Text(c, tl("移除")).FontSize(11.5).FontWeight(500).TextColor(pal.muted).SingleLine()
							})
							if rm.Clicked() {
								a.biliRemoveAccount(item.MID)
							}
						}
					})
				}
			})
			ui.Box(c).Height(1).Background(pal.hairline)
		}

		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("bili-acc-add"), tl("+ 添加账号")).Clicked() {
				a.biliOpenLogin()
			}
			ui.Spacer(c)
			if ui.Button(c.Key("bili-acc-logout"), tl(onOff(b.logoutBusy, "退出中…", "退出当前账号"))).Disabled(b.logoutBusy).Clicked() {
				a.biliLogout()
			}
		})
	})
}
