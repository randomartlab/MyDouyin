package app

import (
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"douyin/internal/dy"
	"douyin/internal/tiktok"
)

// The UI thread owns the session, including the first cookie import.
type overseasWeb struct {
	upstream      *url.URL
	bridge        *webProxy
	session       *mygo.Session
	active        bool
	proxyFallback bool
}

func (a *app) changeWebProxy(u *url.URL) {
	o := &a.overseas
	a.ttWeb.layout, a.ttWeb.login, a.ttWeb.importOpen = false, false, false
	a.ttWeb.title = ""
	a.ttWeb.destroy()
	a.ytCloseVerify()
	if a.ytWeb.v != nil {
		a.ytWeb.destroy()
	}
	o.upstream = u
	o.proxyFallback = false
	if o.bridge != nil {
		o.bridge.set(u)
	}
	if u == nil && o.active {
		o.active = false
		for _, site := range []string{"tiktok.com", "youtube.com"} {
			if err := copyWebCookies(o.session, mygo.DefaultSession(), site); err != nil {
				log.Printf("%s: restore default cookies: %v", site, err)
			}
		}
	}
}

var newOverseasSession = mygo.NewSessionWithOptions

func (o *overseasWeb) pageOptions() (mygo.PageOptions, error) {
	var opts mygo.PageOptions
	if runtime.GOOS == "darwin" {
		opts.UserAgentSuffix = safariUA
	}
	if o.upstream == nil || o.proxyFallback {
		return opts, nil
	}
	// Settings load before App.Run. Start the bridge and touch native cookie
	// stores only when a page or its sign-in cookies are requested.
	if o.session == nil {
		bridge, err := newWebProxy(o.upstream)
		if err != nil {
			return opts, err
		}
		s, err := newOverseasSession(mygo.SessionOptions{
			Name: "overseas", Proxy: &mygo.SessionProxyConfig{HTTPProxy: bridge.endpoint},
		})
		if err != nil {
			bridge.close()
			o.fallback(err)
			return opts, nil
		}
		o.session, o.bridge = s, bridge
	}
	if !o.active {
		for _, site := range []string{"tiktok.com", "youtube.com"} {
			if err := copyWebCookies(mygo.DefaultSession(), o.session, site); err != nil {
				// mygo opens the native store lazily on the first cookie read.
				if strings.Contains(err.Error(), `mygo: session "overseas":`) {
					o.fallback(err)
					return opts, nil
				}
				return opts, err
			}
		}
		o.active = true
	}
	opts.Session = o.session
	return opts, nil
}

func (o *overseasWeb) fallback(err error) {
	log.Printf("overseas web: proxy session unavailable, falling back to default session: %v", err)
	o.proxyFallback = true
	if o.bridge != nil {
		// The registered session needs this same endpoint on the next attempt.
		o.bridge.set(nil)
	}
}

// Restoring a TikTok account and retrying YouTube playback can both read
// cookies before the first visible login page opens.
func (a *app) overseasCookieSession() (*mygo.Session, error) {
	var opts mygo.PageOptions
	var err error
	selectSession := func() { opts, err = a.overseas.pageOptions() }
	if a.win != nil {
		a.call(selectSession)
	} else {
		selectSession()
	}
	if opts.Session == nil {
		return mygo.DefaultSession(), err
	}
	return opts.Session, err
}

var (
	overseasCookies      = sessionCookies
	setOverseasCookie    = mygo.CookiesModule.Set
	deleteOverseasCookie = mygo.CookiesModule.Delete
)

func tikTokWebCookies(cs []dy.Cookie) []mygo.Cookie {
	out := make([]mygo.Cookie, 0, len(cs))
	for _, ck := range cs {
		host := strings.TrimPrefix(strings.ToLower(ck.Domain), ".")
		if host != "tiktok.com" && !strings.HasSuffix(host, ".tiktok.com") {
			continue
		}
		var exp time.Time
		if ck.Expires > 0 {
			exp = time.Unix(ck.Expires, 0)
		}
		out = append(out, mygo.Cookie{Name: ck.Name, Value: ck.Value, Domain: ck.Domain, Path: ck.Path,
			Expires: exp, Secure: ck.Secure, HTTPOnly: ck.HTTPOnly})
	}
	return out
}

func writeWebCookies(s *mygo.Session, cs []mygo.Cookie) error {
	if s == nil {
		s = mygo.DefaultSession()
	}
	var first error
	for _, ck := range cs {
		if err := setOverseasCookie(s.Cookies, ck); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func copyWebCookies(src, dst *mygo.Session, site string) error {
	cs, err := overseasCookies(src, site)
	if err != nil {
		return err
	}
	if src == mygo.DefaultSession() {
		// A browser import can outlive WebKit. Read the protected TikTok
		// file in memory, with no migration or plaintext copy on disk.
		if site == "tiktok.com" {
			raw, err := tiktok.ExportPersistedCookiesJSON()
			var saved []dy.Cookie
			if err == nil && json.Unmarshal(raw, &saved) == nil && tiktok.LoggedIn(saved) {
				cs = tikTokWebCookies(saved)
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("tiktok: read saved cookies: %v", err)
			}
		}
		// A previous run may have logged out while the proxy was off.
		if err := clearWebCookies(dst, site); err != nil {
			return err
		}
	}
	return writeWebCookies(dst, cs)
}

func clearWebCookies(s *mygo.Session, site string) error {
	list, err := overseasCookies(s, site)
	if err != nil {
		return err
	}
	var first error
	for _, ck := range list {
		if err := deleteOverseasCookie(s.Cookies, ck); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func clearOverseasCookies(proxySession *mygo.Session, site string) {
	for _, s := range []*mygo.Session{proxySession, mygo.DefaultSession()} {
		if s != nil {
			if err := clearWebCookies(s, site); err != nil {
				log.Printf("%s: clear web cookies: %v", site, err)
			}
		}
	}
}
