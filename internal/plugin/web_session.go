package plugin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// LoginOrigin returns the HTTPS host shared by the plugin's API and login page.
func LoginOrigin(m Manifest) string {
	if !m.HasCapability(CapWebLogin) {
		return ""
	}
	base, err := url.Parse(m.Network.BaseURL)
	if err != nil || base.Scheme != "https" || base.User != nil || base.Host != base.Hostname() {
		return ""
	}
	host := strings.ToLower(base.Host)
	if ascii, err := idna.Lookup.ToASCII(host); err != nil || ascii != host {
		return ""
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(host); err != nil {
		return ""
	}
	// A browser can interpret a numeric final label as a non-canonical IPv4 address.
	last := host[strings.LastIndexByte(host, '.')+1:]
	if last == "local" || last == "localhost" || last == "" || last[0] >= '0' && last[0] <= '9' {
		return ""
	}
	login, err := url.Parse(m.Network.LoginURL)
	if err != nil || login.Scheme != "https" || !strings.EqualFold(login.Host, host) || login.User != nil || strings.Contains(m.Network.LoginURL, "\\") {
		return ""
	}
	return host
}

// WebSession reads only the cookies applicable to the given request URL.
type WebSession interface {
	Cookies(*url.URL) ([]*http.Cookie, error)
}

type webBinding struct {
	WebSession
	origin string
	ctx    context.Context
	revoke func()
}

// UseWebSession binds an isolated browser store to a plugin. Passing nil
// revokes pending calls and drops account-specific data cached by the script.
func UseWebSession(inst Instance, session WebSession) bool {
	s, ok := inst.(*scriptInstance)
	if !ok || s == nil || !s.compiled.hooks.authStatus.ok {
		return false
	}
	origin := LoginOrigin(s.manifest)
	if origin == "" {
		return false
	}
	h := s.net
	h.mu.Lock()
	defer h.mu.Unlock()
	h.detachWebLocked()
	if session != nil {
		if h.baseURL != strings.TrimRight(s.manifest.Network.BaseURL, "/") {
			return false
		}
		ctx, cancel := context.WithCancel(context.Background())
		h.web = &webBinding{session, origin, ctx, func() {
			cancel()
			s.kvMu.Lock()
			clear(s.kv)
			s.cache = nil
			s.kvMu.Unlock()
		}}
	}
	return true
}

func (h *pluginNetHost) detachWebLocked() {
	if h.web != nil {
		h.web.revoke()
		h.web = nil
	}
}

func (h *pluginNetHost) webSession() *webBinding {
	if !h.webLogin {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.web
}

// The transport checks each hop, including redirects, before accessing
// the browser store. Do not carry script headers (including method overrides).
func (w *webBinding) request(req *http.Request) (*http.Request, error) {
	u := req.URL
	if u == nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
		!strings.EqualFold(u.Host, w.origin) || req.Host != "" && !strings.EqualFold(req.Host, w.origin) ||
		req.Method != http.MethodGet || req.Body != nil && req.Body != http.NoBody {
		return nil, errors.New("plugin: web login requires a same-origin HTTPS GET")
	}
	cookies, err := w.Cookies(u)
	if err != nil {
		return nil, errors.New("plugin: sign-in session unavailable")
	}
	if err := w.ctx.Err(); err != nil {
		return nil, err
	}
	out := req.Clone(req.Context())
	out.Header = make(http.Header)
	if accept := req.Header.Get("Accept"); accept != "" {
		out.Header.Set("Accept", accept)
	}
	for _, cookie := range cookies {
		out.AddCookie(cookie)
	}
	return out, nil
}
