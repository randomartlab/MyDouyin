package webclient

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type upstreams struct {
	api, media *url.URL
	token      string
}

func (u upstreams) proxy(target *url.URL) http.Handler {
	return &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			h := p.Out.Header
			h.Del("Cookie")
			h.Del("Authorization")
			h.Del("Origin") // checked at the browser-facing boundary
			h.Set("Accept-Encoding", "identity")
			if target == u.api {
				h.Set("Authorization", "Bearer "+u.token)
			}
		},
		ModifyResponse: func(r *http.Response) error {
			return u.rewriteResponse(r, target)
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "核心服务响应异常", http.StatusBadGateway)
		},
	}
}

func (u upstreams) rewriteResponse(r *http.Response, target *url.URL) error {
	h := r.Header
	h.Del("Set-Cookie")
	h.Del("Access-Control-Allow-Origin")
	h.Del("Cache-Control")
	// Covers, plugin icons and media may originate on untrusted servers.
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if location := h.Get("Location"); location != "" {
		h.Set("Location", u.localURL(location, target))
	}
	if r.Request.Method == "HEAD" || r.StatusCode == http.StatusSwitchingProtocols {
		return nil
	}
	ct, _, _ := strings.Cut(strings.ToLower(h.Get("Content-Type")), ";")
	path := strings.ToLower(r.Request.URL.Path)
	playlist := strings.Contains(ct, "mpegurl") || strings.HasSuffix(path, ".m3u8")
	isJSON := target == u.api && ct == "application/json"
	if !isJSON && (!playlist || r.StatusCode != http.StatusOK) {
		return nil // Range responses and media streams pass through untouched.
	}
	const maxDocument = 32 << 20 // core's 4 MiB manifests grow when signed
	b, err := io.ReadAll(io.LimitReader(r.Body, maxDocument+1))
	if err != nil {
		return err
	}
	if len(b) > maxDocument {
		return errors.New("core document too large")
	}
	if isJSON {
		b, err = u.rewriteJSON(b)
		if err != nil {
			return err
		}
	} else {
		b = u.rewritePlaylist(b, target)
	}
	r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	h.Set("Content-Length", strconv.Itoa(len(b)))
	h.Del("ETag")
	return nil
}

// localURL only replaces exact core origins. Keep the media proxy's signed
// query intact and leave other sites' URLs (including their tokens) alone.
func (u upstreams) localURL(raw string, base *url.URL) string {
	if !strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "ws://") {
		return raw // relative HLS references already resolve under /media/
	}
	v, err := url.Parse(raw)
	if err != nil || v.User != nil {
		return raw
	}
	host := v.Host
	if host == "" && base != nil {
		host = base.Host
	}
	if host == "" && strings.HasPrefix(raw, "/api/v1/") && v.Query().Has("token") {
		host = u.api.Host
	}
	fragment := ""
	if v.Fragment != "" {
		fragment = "#" + v.EscapedFragment()
	}
	switch host {
	case u.media.Host:
		return "/media" + v.RequestURI() + fragment
	case u.api.Host:
		if strings.HasPrefix(v.EscapedPath(), "/api/v1/") {
			q := v.Query()
			q.Del("token")
			v.RawQuery = q.Encode()
			return v.RequestURI() + fragment
		}
	}
	return raw
}

// Walk JSON tokens so nested cards, arrays and future fields work without
// rounding 64-bit IDs or replacing URL substrings in titles and comments.
func (u upstreams) rewriteJSON(b []byte) ([]byte, error) {
	if !bytes.Contains(b, []byte(u.api.Host)) && !bytes.Contains(b, []byte(u.media.Host)) && !bytes.Contains(b, []byte(u.token)) {
		return b, nil
	}
	var out bytes.Buffer
	d := jsontext.NewDecoder(bytes.NewReader(b))
	e := jsontext.NewEncoder(&out)
	for {
		t, err := d.ReadToken()
		if err == io.EOF {
			return out.Bytes(), nil
		}
		if err != nil {
			return nil, err
		}
		if t.Kind() == jsontext.KindString {
			kind, n := d.StackIndex(d.StackDepth())
			if kind != jsontext.KindBeginObject || n%2 == 0 {
				v := u.localURL(t.String(), nil)
				if u.token != "" {
					v = strings.ReplaceAll(v, u.token, "")
				}
				t = jsontext.String(v)
			}
		}
		if err := e.WriteToken(t); err != nil {
			return nil, err
		}
	}
}

var uriAttribute = regexp.MustCompile(`\bURI="[^"]+"`)

func (u upstreams) rewritePlaylist(b []byte, target *url.URL) []byte {
	lines := strings.Split(string(b), "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			lines[i] = uriAttribute.ReplaceAllStringFunc(line, func(attr string) string {
				return `URI="` + u.localURL(attr[5:len(attr)-1], target) + `"`
			})
		} else {
			lines[i] = u.localURL(line, target)
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// The event stream is receive-only. Unlike live danmaku (a transparent
// upgrade), download.updated contains file URLs bearing the API token.
func (u upstreams) events(w http.ResponseWriter, r *http.Request) {
	client, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer client.CloseNow()
	ctx := client.CloseRead(r.Context())
	up, _, err := websocket.Dial(ctx, u.api.String()+"/api/v1/events", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + u.token}},
	})
	if err != nil {
		return
	}
	defer up.CloseNow()
	up.SetReadLimit(4 << 20)
	for {
		kind, b, err := up.Read(ctx)
		if err != nil {
			return
		}
		if kind == websocket.MessageText {
			b, err = u.rewriteJSON(b)
			if err != nil {
				return
			}
		}
		writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = client.Write(writeCtx, kind, b)
		cancel()
		if err != nil {
			return
		}
	}
}
