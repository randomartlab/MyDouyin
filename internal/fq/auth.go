// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// AuthSecretKey is the SecretStore key holding the persisted Fanqie web session.
const AuthSecretKey = "fanqie-web-session"

const authSecretKey = AuthSecretKey

var allowedFanqieCookies = map[string]bool{
	"sessionid":               true,
	"sessionid_ss":            true,
	"sid_tt":                  true,
	"sid_guard":               true,
	"sid_ucp_v1":              true,
	"ssid_ucp_v1":             true,
	"tt_sessionid":            true,
	"uid_tt":                  true,
	"uid_tt_ss":               true,
	"ttwid":                   true,
	"passport_csrf_token":     true,
	"passport_auth_status":    true,
	"passport_auth_status_ss": true,
	// Fallback CSRF cookie read by Fanqie's Passport web SDK.
	"passport_csrf_token_default": true,
	// secsdk CSRF session cookie issued by HEAD /ttwid/check/.
	"csrf_session_id": true,
	// App/passport request token used alongside login cookies (e.g. streamtts).
	"ttreq": true,
}

var authSessionCookies = map[string]bool{
	"sessionid":    true,
	"sessionid_ss": true,
	"sid_tt":       true,
	"sid_guard":    true,
	"sid_ucp_v1":   true,
	"ssid_ucp_v1":  true,
	"tt_sessionid": true,
	"uid_tt":       true,
	"uid_tt_ss":    true,
}

func hasAuthSessionCookie(cookies map[string]string) bool {
	for k, v := range cookies {
		if authSessionCookies[k] && v != "" {
			return true
		}
	}
	return false
}

// SecretStore abstracts secure persistence (e.g. OS keychain) for web session cookies.
type SecretStore interface {
	Get(key string) (string, error)
	Set(key, val string) error
	Delete(key string) error
}

// MemorySecretStore is an in-memory SecretStore suitable for tests and ephemeral runs.
type MemorySecretStore struct {
	mu   sync.RWMutex
	data map[string]string
}

// NewMemorySecretStore returns an empty concurrency-safe MemorySecretStore.
func NewMemorySecretStore() *MemorySecretStore {
	return &MemorySecretStore{data: make(map[string]string)}
}

func (m *MemorySecretStore) Get(key string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data[key]
	if !ok {
		return "", ErrSecretNotFound
	}
	return v, nil
}

func (m *MemorySecretStore) Set(key, val string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = val
	return nil
}

func (m *MemorySecretStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

type persistedSession struct {
	Cookies    map[string]string `json:"cookies"`
	Expired    bool              `json:"expired,omitempty"`
	UserID     string            `json:"user_id,omitempty"`
	Nickname   string            `json:"nickname,omitempty"`
	AvatarURL  string            `json:"avatar_url,omitempty"`
	IsVIP      bool              `json:"is_vip,omitempty"`
	UpdatedAt  time.Time         `json:"updated_at,omitempty"`
	VerifiedAt time.Time         `json:"verified_at,omitempty"`
}

// ParseCookieString parses a browser Cookie header string, rejects CR/LF or
// non-printable ASCII characters, and retains only allowlisted Fanqie cookies.
func ParseCookieString(raw string) (map[string]string, error) {
	if !isPrintableASCIIHeader(raw) {
		return nil, fmt.Errorf("%w: contains control or non-ASCII characters", ErrInvalidCookie)
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "cookie:") {
		trimmed = strings.TrimSpace(trimmed[7:])
	}
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty cookie string", ErrInvalidCookie)
	}
	out := make(map[string]string)
	for _, part := range strings.Split(trimmed, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if !allowedFanqieCookies[k] {
			continue
		}
		if err := validateCookiePair(k, v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no allowlisted Fanqie session cookies found", ErrInvalidCookie)
	}
	return out, nil
}

func isPrintableASCIIHeader(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

func validateCookiePair(name, val string) error {
	if !allowedFanqieCookies[name] {
		return fmt.Errorf("%w: cookie %q not in allowlist", ErrInvalidCookie, name)
	}
	if val == "" || !isPrintableASCIIHeader(val) || strings.ContainsAny(val, "; \t") {
		return fmt.Errorf("%w: invalid value for cookie %q", ErrInvalidCookie, name)
	}
	return nil
}

// AuthManager manages allowlisted Fanqie web session cookies via a SecretStore.
type AuthManager struct {
	mu         sync.RWMutex
	store      SecretStore
	session    persistedSession
	gen        uint64
	httpClient *http.Client
	limiter    *HostLimiter
	webBaseURL string
	userAgent  string
	now        func() time.Time
}

// NewAuthManager constructs an AuthManager and loads any existing session from store.
func NewAuthManager(store SecretStore, httpClient *http.Client, limiter *HostLimiter, webBaseURL, userAgent string, now func() time.Time) (*AuthManager, error) {
	if store == nil {
		store = NewMemorySecretStore()
	}
	if webBaseURL == "" {
		webBaseURL = defaultWebBaseURL
	}
	if userAgent == "" {
		userAgent = defaultUserAgent
	}
	if now == nil {
		now = time.Now
	}
	a := &AuthManager{
		store:      store,
		httpClient: httpClient,
		limiter:    limiter,
		webBaseURL: strings.TrimRight(webBaseURL, "/"),
		userAgent:  userAgent,
		now:        now,
	}
	raw, err := store.Get(authSecretKey)
	if err != nil {
		if errors.Is(err, ErrSecretNotFound) {
			return a, nil
		}
		return nil, fmt.Errorf("fq: load web session: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		return a, nil
	}
	var st persistedSession
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return a, nil
	}
	clean := make(map[string]string, len(st.Cookies))
	for k, v := range st.Cookies {
		if validateCookiePair(k, v) == nil {
			clean[k] = v
		}
	}
	st.Cookies = clean
	a.session = st
	return a, nil
}

// SetCookieString parses a Cookie header string and persists allowlisted cookies.
func (a *AuthManager) SetCookieString(raw string) (AuthStatus, error) {
	parsed, err := ParseCookieString(raw)
	if err != nil {
		return AuthStatus{}, err
	}
	return a.SetCookies(parsed)
}

// SetCookies validates, filters to the Fanqie allowlist, and persists cookies.
func (a *AuthManager) SetCookies(cookies map[string]string) (AuthStatus, error) {
	clean := make(map[string]string, len(cookies))
	for k, v := range cookies {
		k = strings.TrimSpace(k)
		if !isPrintableASCIIHeader(k) || !isPrintableASCIIHeader(v) {
			return AuthStatus{}, fmt.Errorf("%w: contains control or non-ASCII characters", ErrInvalidCookie)
		}
		if !allowedFanqieCookies[k] {
			continue
		}
		v = strings.TrimSpace(v)
		if err := validateCookiePair(k, v); err != nil {
			return AuthStatus{}, err
		}
		clean[k] = v
	}
	if len(clean) == 0 {
		return AuthStatus{}, fmt.Errorf("%w: no allowlisted cookies provided", ErrInvalidCookie)
	}

	next := persistedSession{
		Cookies:   clean,
		Expired:   false,
		UpdatedAt: a.now().UTC(),
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.persistLocked(next); err != nil {
		return AuthStatus{}, err
	}
	a.session = next
	a.gen++
	return a.statusLocked(), nil
}

func (a *AuthManager) persistLocked(st persistedSession) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return a.store.Set(authSecretKey, string(raw))
}

// Status returns current session metadata without exposing raw cookie values.
func (a *AuthManager) Status() AuthStatus {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.statusLocked()
}

func (a *AuthManager) statusLocked() AuthStatus {
	names := make([]string, 0, len(a.session.Cookies))
	for k := range a.session.Cookies {
		names = append(names, k)
	}
	sort.Strings(names)
	hasAuth := hasAuthSessionCookie(a.session.Cookies)
	return AuthStatus{
		Authenticated: hasAuth && !a.session.Expired,
		Expired:       hasAuth && a.session.Expired,
		CookieCount:   len(names),
		CookieNames:   names,
		UserID:        a.session.UserID,
		Nickname:      a.session.Nickname,
		AvatarURL:     a.session.AvatarURL,
		IsVIP:         a.session.IsVIP,
		UpdatedAt:     a.session.UpdatedAt,
		VerifiedAt:    a.session.VerifiedAt,
	}
}

// CookieHeader returns a formatted Cookie header for active (non-expired) sessions.
func (a *AuthManager) CookieHeader() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if !hasAuthSessionCookie(a.session.Cookies) || a.session.Expired {
		return ""
	}
	return formatCookieHeader(a.session.Cookies)
}

func formatCookieHeader(cookies map[string]string) string {
	names := make([]string, 0, len(cookies))
	for k := range cookies {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, k := range names {
		parts = append(parts, k+"="+cookies[k])
	}
	return strings.Join(parts, "; ")
}

// Clear removes stored session cookies from memory and SecretStore.
func (a *AuthManager) Clear() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.store.Delete(authSecretKey); err != nil && !errors.Is(err, ErrSecretNotFound) {
		return err
	}
	a.session = persistedSession{}
	a.gen++
	return nil
}

// MarkExpired flags the stored session as expired so CookieHeader stops sending it.
func (a *AuthManager) MarkExpired() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.session.Cookies) == 0 {
		return nil
	}
	next := a.session
	next.Expired = true
	next.UpdatedAt = a.now().UTC()
	if err := a.persistLocked(next); err != nil {
		return err
	}
	a.session = next
	return nil
}

func (a *AuthManager) markExpiredIfGen(expectedGen uint64) AuthStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gen != expectedGen || len(a.session.Cookies) == 0 {
		return a.statusLocked()
	}
	next := a.session
	next.Expired = true
	next.UpdatedAt = a.now().UTC()
	if err := a.persistLocked(next); err == nil {
		a.session = next
	}
	return a.statusLocked()
}

// VerifyWebSession calls /api/reader/user/info with the stored cookies to check
// session validity and extract nickname/avatar/VIP status on a best-effort basis.
func (a *AuthManager) VerifyWebSession(ctx context.Context) (AuthStatus, error) {
	a.mu.RLock()
	gen := a.gen
	cookieHeader := formatCookieHeader(a.session.Cookies)
	hasAuth := hasAuthSessionCookie(a.session.Cookies)
	a.mu.RUnlock()
	if !hasAuth {
		return a.Status(), ErrSessionExpired
	}

	endpoint := a.webBaseURL + "/api/reader/user/info"
	resp, body, err := DoWithRetry(ctx, a.httpClient, a.limiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", a.userAgent)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Referer", a.webBaseURL+"/")
		req.Header.Set("Cookie", cookieHeader)
		return req, nil
	}, maxChapterBytes)
	if err != nil {
		return a.Status(), err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return a.markExpiredIfGen(gen), ErrSessionExpired
	}
	if resp.StatusCode != http.StatusOK {
		return a.Status(), fmt.Errorf("fq: user info status %d", resp.StatusCode)
	}

	var env struct {
		Code flexInt `json:"code"`
		Data struct {
			ID         flexString `json:"id"`
			UserID     flexString `json:"user_id"`
			UserIDCam  flexString `json:"userId"`
			UID        flexString `json:"uid"`
			Name       string     `json:"name"`
			Nickname   string     `json:"nickname"`
			NickName   string     `json:"nick_name"`
			ScreenName string     `json:"screen_name"`
			AvatarURL  string     `json:"avatar_url"`
			AvatarCam  string     `json:"avatarUrl"`
			Avatar     string     `json:"avatar"`
			IsVIP      flexBool   `json:"is_vip"`
			IsVIPCam   flexBool   `json:"isVip"`
			IsSVIP     flexBool   `json:"is_svip"`
			VIPStatus  flexInt    `json:"vip_status"`
			IsLogin    *flexBool  `json:"is_login"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return a.Status(), fmt.Errorf("fq: parse user info: %w", err)
	}
	uid := firstNonEmpty(env.Data.ID.String(), env.Data.UserID.String(), env.Data.UserIDCam.String(), env.Data.UID.String())
	nick := firstNonEmpty(env.Data.Nickname, env.Data.NickName, env.Data.Name, env.Data.ScreenName)
	avatar := firstNonEmpty(env.Data.AvatarURL, env.Data.AvatarCam, env.Data.Avatar)
	notLoggedIn := env.Code.Int() != 0 || (env.Data.IsLogin != nil && !env.Data.IsLogin.Bool()) || (uid == "" && nick == "")
	if notLoggedIn {
		return a.markExpiredIfGen(gen), ErrSessionExpired
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gen != gen {
		return a.statusLocked(), nil
	}
	next := a.session
	next.Expired = false
	next.UserID = uid
	next.Nickname = StripHTMLText(nick)
	next.AvatarURL = strings.TrimSpace(avatar)
	next.IsVIP = env.Data.IsVIP.Bool() || env.Data.IsVIPCam.Bool() || env.Data.IsSVIP.Bool() || env.Data.VIPStatus.Int() > 0
	next.VerifiedAt = a.now().UTC()
	next.UpdatedAt = next.VerifiedAt
	if err := a.persistLocked(next); err != nil {
		return a.statusLocked(), err
	}
	a.session = next
	return a.statusLocked(), nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
