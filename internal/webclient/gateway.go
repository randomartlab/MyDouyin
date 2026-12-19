// Package webclient serves the embedded browser client and mediates access to
// a private core instance. Only the gateway knows the core's bearer token.
package webclient

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"douyin/internal/core"
	"douyin/internal/releasecheck"
)

// Version is stamped by the Web image build.
var Version = "dev"

//go:embed static
var assets embed.FS

const (
	cookieName = "mydouyin_web"
	lifetime   = 30 * 24 * time.Hour
)

type sessions struct {
	password string
	mu       sync.Mutex
	expires  map[string]time.Time
}

// New publishes the local HTTP and media servers returned by core.Start on
// one origin. An empty password is for use on a trusted network only, and
// then the companion routes stay closed: pairing would let anyone who
// reaches the port load a device of their choosing's accounts and settings
// into this service and send that device its watch history.
func New(info core.Info, password string) http.Handler {
	s := &sessions{password: password, expires: make(map[string]time.Time)}
	api, _ := url.Parse(info.APIBaseURL)
	media, _ := url.Parse(info.MediaBaseURL)
	up := upstreams{api: api, media: media, token: info.Token}
	transcode := newTranscoder(media)

	private := http.NewServeMux()
	private.HandleFunc("GET /api/v1/web-update", releasecheck.New(Version, "update-linux-amd64.json"))
	private.HandleFunc("GET /api/v1/events", up.events)
	private.Handle("/api/v1/", up.proxy(api))
	if password == "" {
		private.HandleFunc("/api/v1/companion/", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "未设置 MYDOUYIN_WEB_PASSWORD 时不能通过 Web 配对或同步伴侣", http.StatusForbidden)
		})
	}
	private.Handle("/media/", http.StripPrefix("/media", up.proxy(media)))
	private.Handle("GET /transcode", transcode)
	private.HandleFunc("POST /qr", qrImage)
	private.HandleFunc("POST /logout", s.logout)
	private.HandleFunc("GET /session", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"protected": password != "", "transcode": transcode.state})
	})
	private.HandleFunc("/", asset)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": Version})
	})
	mux.HandleFunc("POST /login", s.login)
	for _, name := range []string{"login.js", "style.css", "icon.svg"} {
		mux.HandleFunc("GET /"+name, asset)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !s.allowed(r) {
			if r.URL.Path == "/" && (r.Method == "GET" || r.Method == "HEAD") {
				serveAsset(w, r, "login.html")
				return
			}
			w.Header().Set("X-Web-Login", "required")
			http.Error(w, "请先登录", http.StatusUnauthorized)
			return
		}
		private.ServeHTTP(w, r)
	})
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		// GET upgrades bypass CrossOriginProtection's unsafe-method check.
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Host, r.Host) {
				http.Error(w, "禁止跨站访问", http.StatusForbidden)
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
}

func asset(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		http.Error(w, "不支持此方法", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	serveAsset(w, r, name)
}

func serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	b, err := assets.ReadFile("static/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; object-src 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob: https: http:; worker-src 'self' blob:")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
}

func (s *sessions) allowed(r *http.Request) bool {
	if s.password == "" {
		return true
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Now().Before(s.expires[cookie.Value])
}

func (s *sessions) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ Password string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body); err != nil {
		http.Error(w, "登录请求格式错误", http.StatusBadRequest)
		return
	}
	want, got := sha256.Sum256([]byte(s.password)), sha256.Sum256([]byte(body.Password))
	if subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
		http.Error(w, "访问口令错误", http.StatusUnauthorized)
		return
	}
	if s.password != "" {
		id, now := rand.Text(), time.Now()
		s.mu.Lock()
		maps.DeleteFunc(s.expires, func(_ string, expiry time.Time) bool { return !now.Before(expiry) })
		s.expires[id] = now.Add(lifetime)
		s.mu.Unlock()
		setSession(w, r, id, int(lifetime.Seconds()))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *sessions) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(cookieName); err == nil {
		s.mu.Lock()
		delete(s.expires, cookie.Value)
		s.mu.Unlock()
	}
	setSession(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func setSession(w http.ResponseWriter, r *http.Request, id string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: id, MaxAge: maxAge, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
}
