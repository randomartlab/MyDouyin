package companiond

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"time"

	"douyin/internal/companion"
	"douyin/internal/netproxy"
	"douyin/internal/releasecheck"
)

const maxAdminBodyBytes = 1 << 20 // 1 MiB

type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func errBadInput(msg string) error {
	return &apiError{status: http.StatusBadRequest, msg: msg}
}

func errNotFoundInput(msg string) error {
	return &apiError{status: http.StatusNotFound, msg: msg}
}

// DeviceView represents one paired Android TV device in GET /admin/api/status.
type DeviceView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PairedAt string `json:"pairedAt"`
}

// LANAddrDetailView describes one local LAN address with interface metadata.
type LANAddrDetailView struct {
	Addr      string `json:"addr"`
	Interface string `json:"interface"`
	Virtual   bool   `json:"virtual,omitempty"`
	HostPort  string `json:"hostPort"`
}

// StatusView is the JSON payload returned by GET /admin/api/status.
type StatusView struct {
	ServerName     string              `json:"serverName"`
	Version        string              `json:"version"`
	CompanionPort  int                 `json:"companionPort"`
	LANAddrs       []string            `json:"lanAddrs"`
	LANAddrDetails []LANAddrDetailView `json:"lanAddrDetails"`
	Capabilities   []string            `json:"capabilities"`
	PairCode       string              `json:"pairCode"`
	PairExpiresAt  string              `json:"pairExpiresAt"`
	OnlineCount    int                 `json:"onlineCount"`
	HistoryCount   int                 `json:"historyCount"`
	Devices        []DeviceView        `json:"devices"`
}

// AdminHandler builds the HTTP handler for the Admin WebUI, /healthz, and /admin/api/*.
func (s *Server) AdminHandler() http.Handler {
	apiMux := http.NewServeMux()
	s.registerIPTV(apiMux)

	// Unauthenticated health probe & session check + login/logout.
	apiMux.HandleFunc("GET /healthz", s.handleHealthz)
	apiMux.HandleFunc("HEAD /healthz", s.handleHealthz)
	apiMux.HandleFunc("GET /admin/api/session", s.handleSession)
	apiMux.HandleFunc("POST /admin/api/login", s.csrfOnly(s.handleLogin))
	apiMux.HandleFunc("POST /admin/api/logout", s.csrfOnly(s.handleLogout))

	// Authenticated Admin REST API endpoints.
	apiMux.HandleFunc("GET /admin/api/update", s.requireAdmin(releasecheck.New(s.version, "companion-latest.json")))
	apiMux.HandleFunc("GET /admin/api/status", s.requireAdmin(s.handleStatus))
	apiMux.HandleFunc("POST /admin/api/pair/code", s.requireAdmin(s.handleNewPairCode))
	apiMux.HandleFunc("DELETE /admin/api/devices/{id}", s.requireAdmin(s.handleForgetDevice))

	apiMux.HandleFunc("GET /admin/api/settings", s.requireAdmin(s.handleGetSettings))
	apiMux.HandleFunc("PUT /admin/api/settings", s.requireAdmin(s.handlePutSettings))

	apiMux.HandleFunc("GET /admin/api/tvbox", s.requireAdmin(s.handleGetTVBox))
	apiMux.HandleFunc("POST /admin/api/tvbox/sources", s.requireAdmin(s.handleAddTVBoxSource))
	apiMux.HandleFunc("POST /admin/api/tvbox/sources/activate", s.requireAdmin(s.handleActivateTVBoxSource))
	apiMux.HandleFunc("DELETE /admin/api/tvbox/sources", s.requireAdmin(s.handleDeleteTVBoxSource))
	apiMux.HandleFunc("POST /admin/api/tvbox/libraries", s.requireAdmin(s.handleSaveTVBoxLibrary))
	apiMux.HandleFunc("DELETE /admin/api/tvbox/libraries", s.requireAdmin(s.handleDeleteTVBoxLibrary))
	apiMux.HandleFunc("PUT /admin/api/tvbox/tmdb", s.requireAdmin(s.handlePutTVBoxTMDB))
	apiMux.HandleFunc("POST /admin/api/tvbox/engine", s.requireAdmin(s.handleTVBoxEngine))
	apiMux.HandleFunc("POST /admin/api/tvbox/probe", s.requireAdmin(s.handleProbeTVBox))

	apiMux.HandleFunc("GET /admin/api/accounts", s.requireAdmin(s.handleListAccounts))
	apiMux.HandleFunc("POST /admin/api/accounts/{platform}/qr/start", s.requireAdmin(s.handleAccountQRStart))
	apiMux.HandleFunc("GET /admin/api/accounts/{platform}/qr/poll", s.requireAdmin(s.handleAccountQRPoll))
	apiMux.HandleFunc("POST /admin/api/accounts/{platform}/cookie", s.requireAdmin(s.handleAccountCookie))
	apiMux.HandleFunc("DELETE /admin/api/accounts/{platform}", s.requireAdmin(s.handleAccountLogout))

	apiMux.HandleFunc("GET /admin/api/plugins", s.requireAdmin(s.handleListPlugins))
	apiMux.HandleFunc("POST /admin/api/plugins", s.requireAdmin(s.handleInstallPlugin))
	apiMux.HandleFunc("DELETE /admin/api/plugins/{id}", s.requireAdmin(s.handleDeletePlugin))
	apiMux.HandleFunc("POST /admin/api/plugins/{id}/verify", s.requireAdmin(s.handleVerifyPlugin))

	apiMux.HandleFunc("GET /admin/api/backup/export", s.requireAdmin(s.handleBackupExport))
	apiMux.HandleFunc("POST /admin/api/backup/import", s.requireAdmin(s.handleBackupImport))

	apiMux.HandleFunc("GET /admin/api/webdav", s.requireAdmin(s.handleGetWebDAV))
	apiMux.HandleFunc("PUT /admin/api/webdav", s.requireAdmin(s.handlePutWebDAV))
	apiMux.HandleFunc("POST /admin/api/webdav/test", s.requireAdmin(s.handleWebDAVTest))
	apiMux.HandleFunc("POST /admin/api/webdav/push", s.requireAdmin(s.handleWebDAVPush))
	apiMux.HandleFunc("POST /admin/api/webdav/pull", s.requireAdmin(s.handleWebDAVPull))

	webHandler := s.cfg.WebUI
	if webHandler == nil {
		webHandler = http.HandlerFunc(s.serveFallbackHTML)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if xtreamPath(p) || strings.HasPrefix(p, "/iptv/") || p == "/healthz" || p == "/admin" || strings.HasPrefix(p, "/admin/") {
			if strings.HasPrefix(p, "/admin/") {
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("X-Content-Type-Options", "nosniff")
			}
			_, pattern := apiMux.Handler(r)
			if pattern == "" {
				writeAdminError(w, http.StatusNotFound, "接口不存在")
				return
			}
			apiMux.ServeHTTP(w, r)
			return
		}
		webHandler.ServeHTTP(w, r)
	})
}

func (s *Server) checkRequestAuth(r *http.Request) (authenticated, viaHeader bool) {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		tok := strings.TrimSpace(auth[7:])
		if s.matchToken(tok) {
			return true, true
		}
	}
	if tok := strings.TrimSpace(r.Header.Get("X-Admin-Token")); tok != "" {
		if s.matchToken(tok) {
			return true, true
		}
	}
	if ck, err := r.Cookie(AdminCookieName); err == nil && ck != nil {
		if s.matchToken(strings.TrimSpace(ck.Value)) {
			return true, false
		}
	}
	return false, false
}

func (s *Server) matchToken(candidate string) bool {
	if s.adminToken == "" || candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(s.adminToken)) == 1
}

func hasJSONContentType(r *http.Request) bool {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	return strings.HasPrefix(ct, "application/json")
}

func isStateChangingMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func (s *Server) csrfOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if isStateChangingMethod(r.Method) {
			_, viaHeader := s.checkRequestAuth(r)
			if !viaHeader && strings.TrimSpace(r.Header.Get("X-Admin-Token")) == "" && !hasJSONContentType(r) {
				writeAdminError(w, http.StatusForbidden, "拒绝跨站请求：请携带 Content-Type: application/json")
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		authed, viaHeader := s.checkRequestAuth(r)
		if !authed {
			writeAdminError(w, http.StatusUnauthorized, "未登录或管理口令已失效")
			return
		}
		if isStateChangingMethod(r.Method) && !viaHeader && !hasJSONContentType(r) {
			writeAdminError(w, http.StatusForbidden, "拒绝跨站请求：请使用 Bearer/X-Admin-Token 或 Content-Type: application/json")
			return
		}
		next(w, r)
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"version": s.version,
	})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	authed, _ := s.checkRequestAuth(r)
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"authenticated": authed,
		"version":       s.version,
		"serverName":    s.settings.ServerName(),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := decodeAdminJSON(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !s.matchToken(strings.TrimSpace(body.Token)) {
		writeAdminError(w, http.StatusUnauthorized, "管理口令错误")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     AdminCookieName,
		Value:    s.adminToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   30 * 24 * 3600,
		Secure:   isHTTPSRequest(r),
	})
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     AdminCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		Secure:   isHTTPSRequest(r),
	})
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	port := s.CompanionPort()
	details := companion.LocalLANAddrDetails()
	lanDetails := make([]LANAddrDetailView, 0, len(details))
	physicalAddrs := make([]string, 0, len(details))
	allAddrs := make([]string, 0, len(details))
	for _, d := range details {
		ip := strings.TrimSpace(d.Addr)
		if ip == "" {
			continue
		}
		hp := ip
		if port > 0 {
			hp = fmt.Sprintf("%s:%d", ip, port)
		}
		lanDetails = append(lanDetails, LANAddrDetailView{
			Addr:      ip,
			Interface: d.Interface,
			Virtual:   d.Virtual,
			HostPort:  hp,
		})
		if port > 0 {
			allAddrs = append(allAddrs, hp)
			if !d.Virtual {
				physicalAddrs = append(physicalAddrs, hp)
			}
		}
	}
	lanAddrs := physicalAddrs
	if len(lanAddrs) == 0 {
		lanAddrs = allAddrs
	}

	var devs []companion.Device
	online := 0
	if s.comp != nil {
		devs = s.comp.Devices()
		online = s.comp.Online()
	}
	devViews := make([]DeviceView, 0, len(devs))
	for _, d := range devs {
		pairedAt := ""
		if !d.PairedAt.IsZero() {
			pairedAt = d.PairedAt.UTC().Format(time.RFC3339)
		}
		devViews = append(devViews, DeviceView{
			ID:       d.ID,
			Name:     d.Name,
			PairedAt: pairedAt,
		})
	}

	histCount := 0
	if s.hubLog != nil {
		histCount = len(s.hubLog.Recent(0))
	}
	code, expAt := s.activePairCode()

	writeAdminJSON(w, http.StatusOK, StatusView{
		ServerName:     s.settings.ServerName(),
		Version:        s.version,
		CompanionPort:  port,
		LANAddrs:       lanAddrs,
		LANAddrDetails: lanDetails,
		Capabilities:   s.capabilities(),
		PairCode:       code,
		PairExpiresAt:  expAt,
		OnlineCount:    online,
		HistoryCount:   histCount,
		Devices:        devViews,
	})
}

func (s *Server) handleNewPairCode(w http.ResponseWriter, _ *http.Request) {
	code, exp := s.NewPairCode()
	if code == "" {
		writeAdminError(w, http.StatusServiceUnavailable, "伴侣同步服务尚未就绪")
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"code":      code,
		"expiresAt": exp.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleForgetDevice(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAdminError(w, http.StatusBadRequest, "缺少设备 ID")
		return
	}
	if s.comp != nil {
		if err := s.comp.Forget(id); err != nil {
			writeAdminErr(w, err)
			return
		}
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeAdminJSON(w, http.StatusOK, s.settings.View())
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var patch SettingsPatch
	if err := decodeAdminJSON(r, &patch); err != nil {
		writeAdminError(w, http.StatusBadRequest, "设置 JSON 格式错误："+err.Error())
		return
	}
	view, proxyURL, err := s.settings.Apply(patch)
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.proxy.Set(proxyURL)
	_ = netproxy.SetRuntimeSystemProxy(proxyURL)
	_ = s.tvbox.SetProxy(proxyURL)
	if s.plugins != nil {
		_ = s.plugins.SetProxy(proxyURL)
	}
	writeAdminJSON(w, http.StatusOK, view)
}

func (s *Server) handleGetTVBox(w http.ResponseWriter, r *http.Request) {
	writeAdminJSON(w, http.StatusOK, s.tvbox.View(r.Context()))
}

func (s *Server) handleAddTVBoxSource(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		Activate bool   `json:"activate"`
	}
	if err := decodeAdminJSON(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	view, err := s.tvbox.AddSource(r.Context(), body.Name, body.URL, body.Activate)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, view)
}

func (s *Server) handleActivateTVBoxSource(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if err := decodeAdminJSON(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	view, err := s.tvbox.ActivateSource(r.Context(), body.URL)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, view)
}

func (s *Server) handleDeleteTVBoxSource(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" && r.Body != nil {
		var body struct {
			URL string `json:"url"`
		}
		if err := decodeAdminJSONOptional(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, "请求格式错误")
			return
		}
		rawURL = strings.TrimSpace(body.URL)
	}
	view, err := s.tvbox.RemoveSource(r.Context(), rawURL)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, view)
}

func (s *Server) handleSaveTVBoxLibrary(w http.ResponseWriter, r *http.Request) {
	var body TVBoxLibraryInput
	if err := decodeAdminJSON(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	view, err := s.tvbox.SaveLibrary(r.Context(), body)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, view)
}

func (s *Server) handleDeleteTVBoxLibrary(w http.ResponseWriter, r *http.Request) {
	view, err := s.tvbox.RemoveLibrary(r.Context(), r.URL.Query().Get("id"))
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, view)
}

func (s *Server) handlePutTVBoxTMDB(w http.ResponseWriter, r *http.Request) {
	var body struct {
		APIKey string `json:"apiKey"`
	}
	if err := decodeAdminJSON(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := s.tvbox.SetTMDBKey(body.APIKey); err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTVBoxEngine(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
	}
	if err := decodeAdminJSON(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	eng, err := s.tvbox.EngineAction(r.Context(), body.Action)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			writeAdminError(w, ae.status, ae.msg)
			return
		}
		writeAdminJSON(w, http.StatusBadGateway, map[string]any{
			"error":  err.Error(),
			"engine": eng,
		})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"engine": eng})
}

func (s *Server) handleProbeTVBox(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL     string `json:"url"`
		Keyword string `json:"keyword"`
	}
	if err := decodeAdminJSONOptional(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.tvbox.Probe(r.Context(), body.URL, body.Keyword)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, res)
}

func (s *Server) handleListAccounts(w http.ResponseWriter, _ *http.Request) {
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"accounts": s.accounts.List(),
	})
}

func (s *Server) handleAccountQRStart(w http.ResponseWriter, r *http.Request) {
	res, err := s.accounts.StartQR(r.Context(), r.PathValue("platform"))
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, res)
}

func (s *Server) handleAccountQRPoll(w http.ResponseWriter, r *http.Request) {
	qrID := firstNonEmpty(r.URL.Query().Get("qrId"), r.URL.Query().Get("id"))
	res, err := s.accounts.PollQR(r.Context(), r.PathValue("platform"), qrID)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, res)
}

func (s *Server) handleAccountCookie(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cookie string `json:"cookie"`
	}
	if err := decodeAdminJSON(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	acct, err := s.accounts.ImportCookie(r.Context(), r.PathValue("platform"), body.Cookie)
	if err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"account": acct,
	})
}

func (s *Server) handleAccountLogout(w http.ResponseWriter, r *http.Request) {
	if err := s.accounts.Logout(r.Context(), r.PathValue("platform")); err != nil {
		writeAdminErr(w, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) serveFallbackHTML(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	name := html.EscapeString(s.settings.ServerName())
	ver := html.EscapeString(s.version)
	fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s · MyDouyin Companion</title><style>body{font-family:system-ui,-apple-system,sans-serif;background:#0f172a;color:#e2e8f0;margin:0;padding:2rem}main{max-width:36rem;margin:2rem auto;background:#1e293b;border:1px solid #334155;border-radius:12px;padding:1.5rem}code{background:#0f172a;padding:.2rem .4rem;border-radius:4px}</style></head><body><main><h1>%s</h1><p>MyDouyin 客厅伴侣服务运行中（版本 <code>%s</code>，同步端口 <code>%d</code>）。</p><p>管理接口已就绪：<code>/admin/api/status</code> · 健康检查：<code>/healthz</code></p></main></body></html>`,
		name, name, ver, s.CompanionPort())
}

func decodeAdminJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("empty request body")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxAdminBodyBytes))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return errors.New("empty request body")
	}
	return json.Unmarshal(raw, dst)
}

func decodeAdminJSONOptional(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxAdminBodyBytes))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeAdminJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAdminError(w http.ResponseWriter, status int, msg string) {
	writeAdminJSON(w, status, map[string]string{"error": msg})
}

func writeAdminErr(w http.ResponseWriter, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		writeAdminError(w, ae.status, ae.msg)
		return
	}
	writeAdminError(w, http.StatusBadGateway, err.Error())
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}
