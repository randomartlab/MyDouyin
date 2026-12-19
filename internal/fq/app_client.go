// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	fqsign "douyin/internal/sign/fq"
)

// appClient reads chapters through Fanqie Novel's app API with an anonymous
// registered device — no login. It exists because fanqienovel.com locks free
// chapters behind a "scan the app QR" wall while the app's own API serves them
// to any registered device.
type appClient struct {
	http    *http.Client
	limiter *HostLimiter
	now     func() time.Time

	apiOrigin      string
	registerOrigin string
	device         appDevice
	profilePath    string
	userAgent      string

	mu             sync.Mutex
	profile        *appProfile
	contentKey     []byte // uppercase-hex-decoded anonymous content key bytes
	keyTried       map[int64]bool
	authKeyScope   string
	authContentKey []byte // uppercase-hex-decoded logged-in content key bytes
	authKeyTried   map[int64]bool
}

type appClientOptions struct {
	APIOrigin      string
	RegisterOrigin string
	ProfilePath    string // empty keeps the device in memory only
	Limiter        *HostLimiter
	HTTPClient     *http.Client
	Now            func() time.Time
}

func newAppClient(opts appClientOptions) *appClient {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	apiOrigin := strings.TrimSuffix(strings.TrimSpace(opts.APIOrigin), "/")
	if apiOrigin == "" {
		apiOrigin = "https://" + appAPIHost
	}
	registerOrigin := strings.TrimSuffix(strings.TrimSpace(opts.RegisterOrigin), "/")
	if registerOrigin == "" {
		registerOrigin = "https://" + appRegisterHost
	}
	device := defaultAppDevice()
	return &appClient{
		http:           opts.HTTPClient,
		limiter:        opts.Limiter,
		now:            now,
		apiOrigin:      apiOrigin,
		registerOrigin: registerOrigin,
		device:         device,
		profilePath:    opts.ProfilePath,
		userAgent:      appUserAgent(device),
		keyTried:       make(map[int64]bool),
		authKeyTried:   make(map[int64]bool),
	}
}

// --- profile persistence ---

func (c *appClient) loadProfileLocked() (*appProfile, error) {
	if c.profile != nil {
		return c.profile, nil
	}
	if c.profilePath != "" {
		raw, err := os.ReadFile(c.profilePath)
		if err == nil {
			var p appProfile
			if json.Unmarshal(raw, &p) == nil && p.CDID != "" {
				c.profile = &p
				return c.profile, nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	p, err := newAppProfile(c.now())
	if err != nil {
		return nil, err
	}
	c.profile = p
	return c.profile, nil
}

func (c *appClient) saveProfileLocked() error {
	if c.profilePath == "" || c.profile == nil {
		return nil
	}
	raw, err := json.MarshalIndent(c.profile, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.profilePath), 0o755); err != nil {
		return err
	}
	tmp := c.profilePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.profilePath)
}

// resetProfileLocked drops the device so the next call registers a fresh one:
// the server starts returning empty bodies for over-used anonymous devices.
func (c *appClient) resetProfileLocked() {
	c.profile = nil
	c.contentKey = nil
	c.keyTried = make(map[int64]bool)
	c.authKeyScope = ""
	c.authContentKey = nil
	c.authKeyTried = make(map[int64]bool)
	if c.profilePath != "" {
		_ = os.Remove(c.profilePath)
	}
}

// --- device query & headers ---

func (c *appClient) deviceQueryPairs(p *appProfile) [][2]string {
	d := c.device
	return [][2]string{
		{"iid", p.InstallID},
		{"device_id", p.DeviceID},
		{"ac", "wifi"},
		{"channel", d.Channel},
		{"aid", appAid},
		{"app_name", appName},
		{"cdid", p.CDID},
		{"version_code", appVersionCode},
		{"version_name", appVersionName},
		{"device_platform", appDevicePlat},
		{"os", "android"},
		{"ssmix", "a"},
		{"device_type", d.Model},
		{"device_brand", d.Brand},
		{"language", "zh"},
		{"os_api", strconv.Itoa(d.OSAPI)},
		{"os_version", d.OSVersion},
		{"manifest_version_code", appVersionCode},
		{"resolution", d.Resolution},
		{"dpi", strconv.Itoa(d.DPI)},
		{"update_version_code", appVersionCode},
		{"host_abi", "arm64-v8a"},
		{"dragon_device_type", "phone"},
		{"pv_player", appVersionCode},
		{"compliance_status", "0"},
		{"need_personal_recommend", "1"},
		{"player_so_load", "1"},
		{"is_android_pad_screen", "0"},
		{"openudid", p.OpenUDID},
	}
}

// mergeQueryPairs appends extra to base, an extra key already in base
// replacing its value in place: Fanqie reads the first of repeated keys.
func mergeQueryPairs(base, extra [][2]string) [][2]string {
	out := append([][2]string(nil), base...)
	for _, kv := range extra {
		replaced := false
		for i := range out {
			if out[i][0] == kv[0] {
				out[i][1] = kv[1]
				replaced = true
			}
		}
		if !replaced {
			out = append(out, kv)
		}
	}
	return out
}

func (c *appClient) guestCookie(p *appProfile) string {
	var parts []string
	if p.StoreRegion != "" {
		parts = append(parts, "store-region="+p.StoreRegion)
	}
	if p.StoreRegionSrc != "" {
		parts = append(parts, "store-region-src="+p.StoreRegionSrc)
	}
	if p.InstallID != "" {
		parts = append(parts, "install_id="+p.InstallID)
	}
	if p.TTReq != "" {
		parts = append(parts, "ttreq="+p.TTReq)
	}
	return strings.Join(parts, "; ")
}

// --- HTTP plumbing ---

func (c *appClient) do(ctx context.Context, req *http.Request) (*http.Response, []byte, error) {
	hc := c.http
	if hc == nil {
		return nil, nil, fmt.Errorf("fq: app client has no http client")
	}
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx, req.URL.Hostname()); err != nil {
			return nil, nil, err
		}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	// Accept-Encoding: gzip is set manually (mirroring the app), so Go's
	// transport does not transparently decompress.
	var reader io.Reader = io.LimitReader(resp.Body, maxOHGBodyBytes)
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		zr, zerr := gzip.NewReader(resp.Body)
		if zerr != nil {
			return resp, nil, zerr
		}
		defer zr.Close()
		reader = io.LimitReader(zr, maxOHGBodyBytes)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return resp, nil, err
	}
	return resp, body, nil
}

type appAPIError struct {
	Path    string
	Code    int64
	Status  int
	Message string
}

func (e *appAPIError) Error() string {
	msg := e.Message
	if e.Code == 102049 && (msg == "" || msg == "<UNSET>") {
		msg = "STREAM_TTS_ACCOUNT_GATE"
	}
	if msg != "" {
		return fmt.Sprintf("fq app api: %s (code=%d) @ %s", msg, e.Code, e.Path)
	}
	if e.Code != 0 {
		return fmt.Sprintf("fq app api: code=%d @ %s", e.Code, e.Path)
	}
	return fmt.Sprintf("fq app api: HTTP %d @ %s", e.Status, e.Path)
}

func (e *appAPIError) Unwrap() error {
	switch e.Code {
	case 101019, 102040: // NO_THIS_TONE, STREAM_TTS_TONE_NOT_AVALIABLE
		return ErrToneNotFound
	case 101048:
		return ErrNoAudioTimePoint
	case 101049:
		return ErrNoAudioProduct
	case 102049:
		return ErrStreamTTSAccountGate
	default:
		return nil
	}
}

// errEmptyResponse marks the server's empty-body throttle response.
var errEmptyResponse = errors.New("fq: app api returned empty response")

func isAppDeviceRejected(err error) bool {
	var apiErr *appAPIError
	return errors.As(err, &apiErr) && apiErr.Code == 110
}

// IsBookUnavailable reports whether err indicates the requested book or chapter
// does not exist or has been removed on the target channel (e.g. app code
// 101004 or web/source ErrNotFound).
func IsBookUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNotFound) {
		return true
	}
	var apiErr *appAPIError
	return errors.As(err, &apiErr) && apiErr.Code == 101004
}

func (c *appClient) parseResponse(path string, resp *http.Response, body []byte) (json.RawMessage, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &appAPIError{Path: path, Status: resp.StatusCode}
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, errEmptyResponse
	}
	var envelope struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Msg     string          `json:"msg"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("fq: app api response is not json @ %s", path)
	}
	var code int64
	var codeStr string
	if len(envelope.Code) > 0 {
		if err := json.Unmarshal(envelope.Code, &code); err != nil {
			_ = json.Unmarshal(envelope.Code, &codeStr)
		}
	}
	if code != 0 && codeStr != "0" {
		msg := envelope.Message
		if msg == "" {
			msg = envelope.Msg
		}
		return nil, &appAPIError{Path: path, Code: code, Message: msg}
	}
	if envelope.Data != nil {
		return envelope.Data, nil
	}
	return body, nil
}

// --- registration ---

// ensureGuest returns a snapshot copy: registration mutates the stored
// profile under the mutex and resetDevice may drop it concurrently, so
// callers must not hold the shared pointer.
func (c *appClient) ensureGuest(ctx context.Context) (*appProfile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, err := c.loadProfileLocked()
	if err != nil {
		return nil, err
	}
	if p.DeviceID == "" || p.DeviceID == "0" || p.InstallID == "" || p.InstallID == "0" {
		if p, err = c.registerLocked(ctx); err != nil {
			return nil, err
		}
	}
	snap := *p
	return &snap, nil
}

func (c *appClient) registerLocked(ctx context.Context) (*appProfile, error) {
	p := c.profile
	nowMillis := c.now().UnixMilli()
	body, err := buildRegisterBody(p, c.device, nowMillis)
	if err != nil {
		return nil, err
	}
	stub := md5.Sum(body)
	endpoint := c.registerOrigin + appRegisterPath + "?" + url.Values{
		"req_id":  {p.ReqID},
		"tt_data": {"a"},
	}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Content-Type", "application/octet-stream;tt-data=a")
	req.Header.Set("log-encode-type", "gzip")
	req.Header.Set("sdk-version", "2")
	req.Header.Set("passport-sdk-version", "5051452")
	req.Header.Set("x-vc-bdturing-sdk-version", "4.0.3.cn")
	req.Header.Set("x-ss-dp", appAid)
	req.Header.Set("X-SS-STUB", strings.ToUpper(hex.EncodeToString(stub[:])))
	resp, respBody, err := c.do(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &appAPIError{Path: appRegisterPath, Status: resp.StatusCode}
	}
	var parsed struct {
		DeviceIDStr  string `json:"device_id_str"`
		DeviceID     int64  `json:"device_id"`
		InstallIDStr string `json:"install_id_str"`
		InstallID    int64  `json:"install_id"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("fq: device_register response is not json")
	}
	rawID := parsed.DeviceIDStr
	if rawID == "" {
		rawID = strconv.FormatInt(parsed.DeviceID, 10)
	}
	rawInstall := parsed.InstallIDStr
	if rawInstall == "" {
		rawInstall = strconv.FormatInt(parsed.InstallID, 10)
	}
	if rawID == "" || rawID == "0" || rawInstall == "" || rawInstall == "0" {
		return nil, fmt.Errorf("fq: anonymous registration returned no device_id/install_id")
	}
	p.DeviceID = rawID
	p.InstallID = rawInstall
	for _, line := range resp.Cookies() {
		switch line.Name {
		case "ttreq":
			p.TTReq = line.Value
		case "store-region":
			p.StoreRegion = line.Value
		case "store-region-src":
			p.StoreRegionSrc = line.Value
		}
	}
	if err := c.saveProfileLocked(); err != nil {
		return nil, err
	}
	return p, nil
}

// --- signed requests ---

func (c *appClient) baseHeaders(p *appProfile, extra map[string]string) map[string]string {
	headers := map[string]string{
		"User-Agent":      c.userAgent,
		"x-ss-dp":         appAid,
		"lc":              "101",
		"Cookie":          c.guestCookie(p),
		"Accept-Encoding": "gzip",
	}
	for k, v := range extra {
		headers[k] = v
	}
	for k, v := range headers {
		if v == "" {
			delete(headers, k)
		}
	}
	return headers
}

func readingRequestID(ticketMillis int64) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	n := int(binaryLE32(b[:])) & 0x7fffffff
	return fmt.Sprint(ticketMillis) + "-" + strconv.Itoa(n)
}

func binaryLE32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func mergeAppCookies(guestCookie, userCookie string) string {
	seen := make(map[string]bool)
	var parts []string
	addRaw := func(raw string) {
		for _, seg := range strings.Split(raw, ";") {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			k, _, ok := strings.Cut(seg, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			parts = append(parts, seg)
		}
	}
	// User session cookies take precedence over anonymous guest cookies.
	addRaw(userCookie)
	addRaw(guestCookie)
	return strings.Join(parts, "; ")
}

func (c *appClient) getWithCookie(ctx context.Context, path string, extraPairs [][2]string, userCookie string) (*http.Response, json.RawMessage, error) {
	p, err := c.ensureGuest(ctx)
	if err != nil {
		return nil, nil, err
	}
	ticket := c.now().UnixMilli()
	pairs := mergeQueryPairs(c.deviceQueryPairs(p), extraPairs)
	signed := fqsign.SignGET(pairs, ticket, p.DeviceID, appVersionName, nil)
	endpoint := c.apiOrigin + path + "?" + signed.Query
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, err
	}
	headers := c.baseHeaders(p, signed.Headers)
	headers["x-reading-request"] = readingRequestID(ticket)
	if userCookie != "" {
		if merged := mergeAppCookies(headers["Cookie"], userCookie); merged != "" {
			headers["Cookie"] = merged
		}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, body, err := c.do(ctx, req)
	if err != nil {
		return resp, nil, err
	}
	data, err := c.parseResponse(path, resp, body)
	return resp, data, err
}

func (c *appClient) get(ctx context.Context, path string, extraPairs [][2]string) (json.RawMessage, error) {
	_, data, err := c.getWithCookie(ctx, path, extraPairs, "")
	return data, err
}

func (c *appClient) postWithCookie(ctx context.Context, path string, extraPairs [][2]string, bodyObject any, userCookie string) (*http.Response, json.RawMessage, error) {
	p, err := c.ensureGuest(ctx)
	if err != nil {
		return nil, nil, err
	}
	body, err := json.Marshal(bodyObject)
	if err != nil {
		return nil, nil, err
	}
	ticket := c.now().UnixMilli()
	pairs := mergeQueryPairs(c.deviceQueryPairs(p), extraPairs)
	signed := fqsign.SignPOST(path, pairs, ticket, p.DeviceID, appVersionName, body, nil)
	endpoint := c.apiOrigin + path + "?" + signed.Query
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	headers := c.baseHeaders(p, signed.Headers)
	headers["x-reading-request"] = readingRequestID(ticket)
	if userCookie != "" {
		if merged := mergeAppCookies(headers["Cookie"], userCookie); merged != "" {
			headers["Cookie"] = merged
		}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, respBody, err := c.do(ctx, req)
	if err != nil {
		return resp, nil, err
	}
	data, err := c.parseResponse(path, resp, respBody)
	return resp, data, err
}

func (c *appClient) post(ctx context.Context, path string, extraPairs [][2]string, bodyObject any) (json.RawMessage, error) {
	_, data, err := c.postWithCookie(ctx, path, extraPairs, bodyObject, "")
	return data, err
}

// resetDevice re-registers from scratch: used once after errEmptyResponse.
func (c *appClient) resetDevice() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resetProfileLocked()
}

// --- content key ---

func normalizeRegisterKeyUserID(userID string) string {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return "0"
	}
	if _, err := strconv.ParseInt(uid, 10, 64); err != nil {
		return "0"
	}
	return uid
}

func (c *appClient) registerContentKeyWithAuth(ctx context.Context, userID string, keyVersion int64, userCookie string) ([]byte, error) {
	p, err := c.ensureGuest(ctx)
	if err != nil {
		return nil, err
	}
	uid := normalizeRegisterKeyUserID(userID)
	var iv [16]byte
	if _, err := rand.Read(iv[:]); err != nil {
		return nil, err
	}
	content, err := buildRegisterKeyContentBase64(p.DeviceID, uid, iv)
	if err != nil {
		return nil, err
	}
	payload := struct {
		Content string `json:"content"`
		Keyver  int64  `json:"keyver"`
	}{Content: content, Keyver: keyVersion}
	_, data, err := c.postWithCookie(ctx, "/reading/crypt/registerkey", nil, payload, userCookie)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Key    string `json:"key"`
		Keyver int64  `json:"keyver"`
	}
	if err := json.Unmarshal(data, &resp); err != nil || resp.Key == "" {
		return nil, fmt.Errorf("fq: registerkey returned no key")
	}
	keyBytes, err := decryptRegisteredKey(resp.Key)
	if err != nil {
		return nil, err
	}
	// 服务端给的是密钥字节；客户端以大写 hex 形式持有它。
	hexUpper := strings.ToUpper(hex.EncodeToString(keyBytes))
	key, err := contentKeyBytes(hexUpper)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if userCookie == "" && uid == "0" {
		c.contentKey = key
	} else {
		scope := uid + "\x00" + userCookie
		if c.authKeyScope != scope {
			c.authKeyScope = scope
			c.authKeyTried = make(map[int64]bool)
		}
		c.authContentKey = key
	}
	c.mu.Unlock()
	return key, nil
}

func (c *appClient) registerContentKey(ctx context.Context, userID string, keyVersion int64) ([]byte, error) {
	return c.registerContentKeyWithAuth(ctx, userID, keyVersion, "")
}

func (c *appClient) ensureContentKeyWithAuth(ctx context.Context, userID string, version int64, userCookie string) ([]byte, error) {
	uid := normalizeRegisterKeyUserID(userID)
	isAnon := userCookie == "" && uid == "0"
	scope := uid + "\x00" + userCookie

	c.mu.Lock()
	var key []byte
	var tried bool
	if isAnon {
		key = c.contentKey
		tried = c.keyTried[version]
	} else {
		if c.authKeyScope != scope {
			c.authKeyScope = scope
			c.authContentKey = nil
			c.authKeyTried = make(map[int64]bool)
		}
		key = c.authContentKey
		tried = c.authKeyTried[version]
	}
	c.mu.Unlock()

	if key != nil && (version == 0 || tried) {
		return key, nil
	}

	c.mu.Lock()
	if isAnon {
		c.keyTried[version] = true
	} else if c.authKeyScope == scope {
		c.authKeyTried[version] = true
	}
	c.mu.Unlock()

	key, err := c.registerContentKeyWithAuth(ctx, uid, 0, userCookie)
	if err != nil && version != 0 {
		key, err = c.registerContentKeyWithAuth(ctx, uid, version, userCookie)
	}
	if err != nil {
		return nil, err
	}
	return key, nil
}

func (c *appClient) ensureContentKey(ctx context.Context, version int64) ([]byte, error) {
	return c.ensureContentKeyWithAuth(ctx, "0", version, "")
}
