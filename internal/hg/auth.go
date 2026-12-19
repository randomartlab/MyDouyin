package hg

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
)

const (
	accountAPIBase   = "https://api5-normal-sinfonlinea.fqnovel.com"
	passportBase     = "https://hongguoduanju.com"
	passportAID      = "513755"
	sessionFileName  = "hongguo-session.json"
	maxQRImageBytes  = 512 << 10
	maxPassportBytes = 2 * maxQRImageBytes
	maxQRRedirects   = 5
	passportUA       = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36"
)

var (
	ErrNotLoggedIn           = errors.New("未登录红果账号")
	ErrAccountNotProvisioned = errors.New("该账号尚未在官方红果 App 初始化资料，请先在手机红果 App 登录一次")
	ErrNoProfileDir          = errors.New("红果账号需要可写的配置目录")
	ErrQRAttemptGone         = errors.New("扫码登录已失效，请刷新二维码")
	errQRRedirect            = errors.New("扫码登录的授权地址无效")
)

// passportTrustedHosts are the only hosts a confirmed QR login may redirect to.
var passportTrustedHosts = map[string]bool{
	"hongguoduanju.com":     true,
	"www.hongguoduanju.com": true,
	"security.snssdk.com":   true,
}

// authCookieNames are the cookies a confirmed web login may hand to the app
// API. Anything else the passport site sets stays in the attempt's jar.
var authCookieNames = map[string]bool{
	"sessionid": true, "sessionid_ss": true, "sid_tt": true, "sid_guard": true,
	"sid_ucp_v1": true, "ssid_ucp_v1": true, "tt_sessionid": true,
	"uid_tt": true, "uid_tt_ss": true, "passport_csrf_token": true,
	"passport_auth_status": true, "passport_auth_status_ss": true,
}

var sessionCookieNames = []string{"sessionid", "sessionid_ss", "sid_tt", "sid_guard", "sid_ucp_v1", "ssid_ucp_v1", "tt_sessionid"}

// IsSessionCookie reports whether name identifies a Hongguo login session.
func IsSessionCookie(name string) bool { return slices.Contains(sessionCookieNames, name) }

type Account struct {
	UserID    string `json:"user_id"`
	BizUserID string `json:"biz_user_id"`
	Name      string `json:"name,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
}

type QRStatus uint8

const (
	QRWaiting QRStatus = iota
	QRScanned
	QRRefreshed
	QRExpired
	QRCancelled
	QRConfirmed
)

type QRCode struct {
	AttemptID  string
	ImageBytes []byte
	ExpiresAt  time.Time
}

type QRPollResult struct {
	Status     QRStatus
	ImageBytes []byte // the replacement code, for QRRefreshed
}

// accountSession is what hongguo-session.json holds. Cookie and Token never
// leave this package except as headers of account API requests.
type accountSession struct {
	Cookie  string  `json:"cookie"`
	Token   string  `json:"token,omitempty"`
	Account Account `json:"account"`
	SavedAt int64   `json:"saved_at"`
}

type qrAttempt struct {
	token  string
	jar    *cookiejar.Jar
	client *http.Client
	gen    uint64
	cand   *accountSession // credentials of a confirmed scan, not yet verified
}

type deviceIdentity struct {
	DeviceID, InstallID, CDID, OpenUDID string
	Device                              model.Device
}

// AccountService is the signed-in side of MyHongguo: the official QR login,
// the session store and the cloud account APIs. It shares nothing with the
// anonymous catalog transport.
type AccountService struct {
	mu          sync.Mutex
	cfg         Config
	sessionPath string
	apiBase     string
	passport    string
	transport   http.RoundTripper // optional test override
	rpcClient   *http.Client
	device      func(ctx context.Context) (deviceIdentity, error)
	hydrate     func(ctx context.Context, ids []string) (map[string]Series, error)
	now         func() time.Time

	session        *accountSession
	gen            uint64
	attempts       map[string]*qrAttempt
	cooldownUntil  time.Time
	readbackDelays []time.Duration
}

// NewAccountService binds the account side to c's profile directory and
// anonymous device registration. Discover uses this service's current session.
func NewAccountService(c *Client) *AccountService {
	c.mu.RLock()
	cfg, profilePath := c.cfg, c.profilePath
	c.mu.RUnlock()
	s := &AccountService{
		cfg:            cfg,
		apiBase:        accountAPIBase,
		passport:       passportBase,
		now:            time.Now,
		attempts:       map[string]*qrAttempt{},
		readbackDelays: []time.Duration{0, time.Second, 2 * time.Second},
	}
	if profilePath != "" {
		s.sessionPath = filepath.Join(filepath.Dir(profilePath), sessionFileName)
	}
	var deviceMu sync.Mutex
	var cached deviceIdentity
	var cachedPath string
	var cachedFile os.FileInfo
	s.device = func(ctx context.Context) (deviceIdentity, error) {
		deviceMu.Lock()
		defer deviceMu.Unlock()
		if err := ctx.Err(); err != nil {
			return deviceIdentity{}, err
		}
		c.mu.RLock()
		path, store, client := c.profilePath, c.profiles, c.sdk
		c.mu.RUnlock()
		if path == "" {
			return deviceIdentity{}, ErrNoProfileDir
		}
		file, _ := os.Stat(path)
		if cachedPath == path && sameProfileFile(cachedFile, file) {
			return cached, nil
		}
		cachedFile = nil
		id, err := loadDeviceIdentity(ctx, store, func(ctx context.Context) {
			// Any anonymous read registers the guest device first.
			_, _ = client.SearchCues(ctx)
		})
		if err == nil && file != nil {
			after, _ := os.Stat(path)
			if sameProfileFile(file, after) {
				cached, cachedPath, cachedFile = id, path, after
			}
		}
		return id, err
	}
	s.hydrate = func(ctx context.Context, ids []string) (map[string]Series, error) {
		return hydrateSeries(ctx, c, ids)
	}
	s.loadSession()
	c.mu.Lock()
	c.account = s
	c.mu.Unlock()
	return s
}

func sameProfileFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func loadDeviceIdentity(ctx context.Context, store sdk.ProfileStore, register func(context.Context)) (deviceIdentity, error) {
	p, err := store.Load(ctx)
	if (p == nil || p.DeviceID == "") && register != nil {
		register(ctx)
		p, err = store.Load(ctx)
	}
	if err != nil {
		return deviceIdentity{}, err
	}
	if p == nil || p.DeviceID == "" || p.InstallID == "" {
		return deviceIdentity{}, errors.New("红果匿名设备尚未注册，请稍后重试")
	}
	id := deviceIdentity{DeviceID: p.DeviceID, InstallID: p.InstallID, CDID: p.CDID, OpenUDID: p.OpenUDID}
	if p.Device != nil {
		id.Device = *p.Device
	}
	id.Device = id.Device.OrDefault()
	return id, nil
}

// Reconfigure picks up a changed direct-connection setting.
func (s *AccountService) Reconfigure(cfg Config) {
	s.mu.Lock()
	var old *http.Client
	if s.cfg.Direct != cfg.Direct && s.transport == nil {
		old, s.rpcClient = s.rpcClient, nil
	}
	s.cfg = cfg
	s.mu.Unlock()
	if old != nil {
		old.CloseIdleConnections()
	}
}

func (s *AccountService) httpClient() *http.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rpcClient == nil {
		tr := s.transport
		if tr == nil {
			tr = newHTTPTransport(s.cfg.Direct)
		}
		s.rpcClient = &http.Client{
			Timeout:       20 * time.Second,
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return s.rpcClient
}

func (s *AccountService) LoggedIn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session != nil
}

func (s *AccountService) CurrentAccount() Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session == nil {
		return Account{}
	}
	return s.session.Account
}

func (s *AccountService) snapshot() (*accountSession, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session == nil {
		return nil, s.gen
	}
	cp := *s.session
	return &cp, s.gen
}

func (s *AccountService) loadSession() {
	if s.sessionPath == "" {
		return
	}
	raw, err := os.ReadFile(s.sessionPath)
	if err != nil {
		return
	}
	var sess accountSession
	if json.Unmarshal(raw, &sess) != nil || (sess.Cookie == "" && sess.Token == "") {
		return
	}
	s.mu.Lock()
	s.session = &sess
	s.mu.Unlock()
}

// Logout deletes the saved session and invalidates every request and QR
// attempt started under it.
func (s *AccountService) Logout() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session = nil
	s.gen++
	s.cooldownUntil = time.Time{}
	clear(s.attempts)
	if s.sessionPath == "" {
		return nil
	}
	if err := os.Remove(s.sessionPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeSessionFile(path string, sess *accountSession) error {
	data, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".hg-session-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// QRGenerate starts one official web QR login attempt. Its token and cookies
// stay inside the attempt; only the image and an opaque id leave.
func (s *AccountService) QRGenerate(ctx context.Context) (QRCode, error) {
	if s.sessionPath == "" {
		return QRCode{}, ErrNoProfileDir
	}
	jar, _ := cookiejar.New(nil)
	client := *s.httpClient()
	client.Jar = jar
	attempt := &qrAttempt{jar: jar, client: &client}
	data, err := s.passportGET(ctx, attempt, "/passport/web/get_qrcode/")
	if err != nil {
		return QRCode{}, err
	}
	token := stringField(data, "token")
	img, err := decodeQRImage(stringField(data, "qrcode"))
	if token == "" || err != nil {
		return QRCode{}, errors.New("扫码登录服务没有返回有效二维码，请刷新")
	}
	attempt.token = token
	var idb [16]byte
	_, _ = rand.Read(idb[:])
	id := hex.EncodeToString(idb[:])
	s.mu.Lock()
	attempt.gen = s.gen
	s.attempts[id] = attempt
	s.mu.Unlock()
	return QRCode{AttemptID: id, ImageBytes: img, ExpiresAt: s.qrExpiry(jsonInt(data, "expire_time"))}, nil
}

func (s *AccountService) qrExpiry(v int64) time.Time {
	now := s.now()
	switch {
	case v > 1_000_000_000:
		return time.Unix(v, 0)
	case v > 0:
		return now.Add(time.Duration(min(v, 600)) * time.Second)
	default:
		return now.Add(3 * time.Minute)
	}
}

// QRCancel forgets an attempt and its cookies.
func (s *AccountService) QRCancel(attemptID string) {
	s.mu.Lock()
	delete(s.attempts, attemptID)
	s.mu.Unlock()
}

// QRPoll checks one attempt. On QRConfirmed the attempt holds the scan's
// credentials; QRComplete verifies and saves them.
func (s *AccountService) QRPoll(ctx context.Context, attemptID string) (QRPollResult, error) {
	s.mu.Lock()
	attempt := s.attempts[attemptID]
	s.mu.Unlock()
	if attempt == nil {
		return QRPollResult{}, ErrQRAttemptGone
	}
	data, err := s.passportGET(ctx, attempt, "/passport/web/check_qrconnect/")
	if errors.Is(err, errQRExpired) {
		s.QRCancel(attemptID)
		return QRPollResult{Status: QRExpired}, nil
	}
	if err != nil {
		return QRPollResult{}, err
	}
	switch stringField(data, "status") {
	case "1", "new":
		return QRPollResult{Status: QRWaiting}, nil
	case "2", "scanned":
		return QRPollResult{Status: QRScanned}, nil
	case "4":
		token := stringField(data, "token")
		img, ierr := decodeQRImage(stringField(data, "qrcode"))
		if token == "" || ierr != nil {
			return QRPollResult{}, errors.New("扫码登录服务返回异常，请刷新二维码")
		}
		s.mu.Lock()
		attempt.token = token
		s.mu.Unlock()
		return QRPollResult{Status: QRRefreshed, ImageBytes: img}, nil
	case "5", "expired":
		s.QRCancel(attemptID)
		return QRPollResult{Status: QRExpired}, nil
	case "6", "cancelled", "rejected":
		s.QRCancel(attemptID)
		return QRPollResult{Status: QRCancelled}, nil
	case "3", "confirmed":
		cand, err := s.collectCredentials(ctx, attempt, stringField(data, "redirect_url"))
		if err != nil {
			s.QRCancel(attemptID)
			return QRPollResult{}, err
		}
		s.mu.Lock()
		attempt.cand = cand
		s.mu.Unlock()
		return QRPollResult{Status: QRConfirmed}, nil
	default:
		return QRPollResult{}, errors.New("扫码登录状态异常，请刷新二维码")
	}
}

// QRComplete checks a confirmed scan's credentials against the app API and
// only then saves them as the session. The attempt is consumed either way.
func (s *AccountService) QRComplete(ctx context.Context, attemptID string) (Account, error) {
	s.mu.Lock()
	attempt := s.attempts[attemptID]
	delete(s.attempts, attemptID)
	s.mu.Unlock()
	if attempt == nil || attempt.cand == nil {
		return Account{}, ErrQRAttemptGone
	}
	return s.verifyAndSaveLogin(ctx, attempt.cand, attempt.gen)
}

// CompleteCookieLogin verifies and saves a session from the official web login.
func (s *AccountService) CompleteCookieLogin(ctx context.Context, cookies map[string]string) (Account, error) {
	if s.sessionPath == "" {
		return Account{}, ErrNoProfileDir
	}
	s.mu.Lock()
	gen := s.gen
	s.mu.Unlock()
	cand, err := buildCookieSession(cookies, "")
	if err != nil {
		return Account{}, err
	}
	return s.verifyAndSaveLogin(ctx, cand, gen)
}

func (s *AccountService) verifyAndSaveLogin(ctx context.Context, cand *accountSession, gen uint64) (Account, error) {
	acc, err := s.fetchProfile(ctx, cand)
	if err != nil {
		return Account{}, err
	}
	cand.Account = acc
	cand.SavedAt = s.now().Unix()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != gen {
		return Account{}, errors.New("账号状态已变化，已取消这次登录")
	}
	if err := ctx.Err(); err != nil {
		return Account{}, err
	}
	if err := writeSessionFile(s.sessionPath, cand); err != nil {
		return Account{}, fmt.Errorf("保存红果登录状态失败：%w", err)
	}
	s.session = cand
	s.gen++
	s.cooldownUntil = time.Time{}
	return acc, nil
}

// collectCredentials follows the confirmation redirect inside the allowlist
// and keeps only the auth cookies and x-tt-token it hands out.
func (s *AccountService) collectCredentials(ctx context.Context, attempt *qrAttempt, redirect string) (*accountSession, error) {
	base, _ := url.Parse(s.passport + "/")
	token := ""
	if redirect != "" {
		target, err := s.trustedRedirect(base, redirect)
		if err != nil {
			return nil, err
		}
		for hops := 0; ; hops++ {
			if hops >= maxQRRedirects {
				return nil, errors.New("登录确认跳转次数过多")
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
			if err != nil {
				return nil, errQRRedirect
			}
			req.Header.Set("User-Agent", passportUA)
			req.Header.Set("Referer", s.passport+"/")
			resp, err := attempt.client.Do(req)
			if err != nil {
				return nil, errors.New("暂时无法连接红果扫码登录服务，请稍后重试")
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxPassportBytes))
			resp.Body.Close()
			if t := resp.Header.Get("x-tt-token"); validHeaderToken(t) {
				token = t
			}
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				if target, err = s.trustedRedirect(target, resp.Header.Get("Location")); err != nil {
					return nil, err
				}
				continue
			}
			if resp.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("登录确认失败（HTTP %d）", resp.StatusCode)
			}
			break
		}
	}
	cookies := map[string]string{}
	origins := []string{s.passport + "/"}
	for host := range passportTrustedHosts {
		origins = append(origins, "https://"+host+"/")
	}
	for _, origin := range origins {
		u, _ := url.Parse(origin)
		for _, ck := range attempt.jar.Cookies(u) {
			if cookies[ck.Name] == "" && validHeaderToken(ck.Value) {
				cookies[ck.Name] = ck.Value
			}
		}
	}
	return buildCookieSession(cookies, token)
}

func buildCookieSession(cookies map[string]string, token string) (*accountSession, error) {
	names := make([]string, 0, len(authCookieNames))
	hasSession := false
	for name, value := range cookies {
		if authCookieNames[name] && validHeaderToken(value) {
			names = append(names, name)
			hasSession = hasSession || IsSessionCookie(name)
		}
	}
	if token == "" && !hasSession {
		return nil, errors.New("官网尚未下发登录态，请重新登录")
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = n + "=" + cookies[n]
	}
	return &accountSession{Cookie: strings.Join(parts, "; "), Token: token}, nil
}

func (s *AccountService) trustedRedirect(from *url.URL, raw string) (*url.URL, error) {
	ref, err := url.Parse(strings.TrimSpace(raw))
	if raw == "" || err != nil {
		return nil, errQRRedirect
	}
	u := from.ResolveReference(ref)
	own, _ := url.Parse(s.passport)
	hostOK := (passportTrustedHosts[u.Hostname()] && (u.Port() == "" || u.Port() == "443")) || u.Host == own.Host
	pathOK := u.Path == "/" || strings.HasPrefix(u.Path, "/passport/")
	if u.Scheme != "https" || u.User != nil || !hostOK || !pathOK {
		return nil, errQRRedirect
	}
	return u, nil
}

var errQRExpired = errors.New("二维码已失效，请刷新二维码")

// passportGET calls one passport web endpoint with the attempt's cookies,
// returning its data object.
func (s *AccountService) passportGET(ctx context.Context, attempt *qrAttempt, path string) (map[string]any, error) {
	q := [][2]string{
		{"aid", passportAID},
		{"next", s.passport + "/"},
		{"language", "zh"},
		{"is_from_ttaccountsdk", "1"},
		{"passport_jssdk_version", "3.4.10"},
		{"passport_jssdk_type", "normal"},
		{"account_sdk_source", "web"},
	}
	if attempt.token != "" {
		q = append(q, [2]string{"token", attempt.token})
	}
	parts := make([]string, len(q))
	for i, kv := range q {
		parts[i] = url.QueryEscape(kv[0]) + "=" + url.QueryEscape(kv[1])
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.passport+path+"?"+strings.Join(parts, "&"), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", passportUA)
	req.Header.Set("Origin", s.passport)
	req.Header.Set("Referer", s.passport+"/")
	req.Header.Set("Accept", "application/json, text/javascript")
	if u, _ := url.Parse(s.passport + "/"); u != nil {
		for _, ck := range attempt.jar.Cookies(u) {
			if ck.Name == "passport_csrf_token" && ck.Value != "" {
				req.Header.Set("x-tt-passport-csrf-token", ck.Value)
			}
		}
	}
	resp, err := attempt.client.Do(req)
	if err != nil {
		// The error text would carry the polling token in its URL.
		return nil, errors.New("暂时无法连接红果扫码登录服务，请稍后重试")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPassportBytes+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(body) > maxPassportBytes {
		return nil, errors.New("暂时无法连接红果扫码登录服务，请稍后重试")
	}
	obj, err := decodeJSONObject(body)
	if err != nil {
		return nil, errors.New("扫码登录服务返回异常，请刷新二维码")
	}
	data, _ := obj["data"].(map[string]any)
	if data == nil {
		return nil, errors.New("扫码登录服务返回异常，请刷新二维码")
	}
	if c, ok := data["captcha"]; ok && c != nil && c != "" && c != false {
		return nil, errors.New("官网要求额外安全验证，请稍后刷新二维码")
	}
	code := jsonInt(data, "error_code")
	if code == 0 {
		code = jsonInt(obj, "code")
	}
	switch code {
	case 0:
		return data, nil
	case 2035:
		return nil, errQRExpired
	default:
		return nil, fmt.Errorf("官网暂时无法完成扫码登录（错误码 %d），请刷新二维码", code)
	}
}

func decodeQRImage(v string) ([]byte, error) {
	if v == "" || len(v) > maxQRImageBytes*2 {
		return nil, errors.New("invalid qr image")
	}
	if i := strings.Index(v, "base64,"); i >= 0 {
		v = v[i+len("base64,"):]
	}
	img, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, err
	}
	png := bytes.HasPrefix(img, []byte("\x89PNG\r\n\x1a\n"))
	jpeg := bytes.HasPrefix(img, []byte{0xff, 0xd8, 0xff})
	if (!png && !jpeg) || len(img) > maxQRImageBytes {
		return nil, errors.New("invalid qr image")
	}
	return img, nil
}

// validHeaderToken accepts printable ASCII without spaces or separators, so
// a credential can go into a header unchanged.
func validHeaderToken(v string) bool {
	if v == "" || len(v) > 8192 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if c := v[i]; c <= ' ' || c > '~' || c == ';' {
			return false
		}
	}
	return true
}
