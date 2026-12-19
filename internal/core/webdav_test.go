package core

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"douyin/internal/davsync/davtest"
)

// A phone uploads its logins to the WebDAV folder; another device restores
// them with one tap (#779). GET never answers the password or passphrase.
func TestWebDAVLoginsBetweenDevices(t *testing.T) {
	srv := httptest.NewServer(davtest.New("/dav/"))
	defer srv.Close()
	cfg := map[string]string{"url": srv.URL + "/dav/", "dir": "home", "user": davtest.User, "password": davtest.Password, "passphrase": "correct horse"}

	phone := startCore(t, Config{})
	root := filepath.Dir(phone.env.profileDir)
	for rel, data := range map[string]string{
		"Douyin/bilibili-session.json":      "bili-phone",
		"Douyin/fanqie/fanqie-session.json": `{"fanqie-auth":"x"}`,
		"Douyin/settings.json":              `{"proxyUrl":"socks5://phone"}`,
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var view WebDAVView
	if code := call(t, phone, "PUT", "/api/v1/webdav", cfg, &view); code != http.StatusOK || !view.PasswordSet || !view.PassphraseSet || view.URL != cfg["url"] {
		t.Fatalf("PUT webdav: %d %+v", code, view)
	}
	raw := map[string]any{}
	call(t, phone, "GET", "/api/v1/webdav", nil, &raw)
	if raw["password"] != nil || raw["passphrase"] != nil || raw["passphraseSet"] != true {
		t.Fatalf("GET webdav told a secret: %v", raw)
	}
	if code := call(t, phone, "POST", "/api/v1/webdav/test", map[string]string{}, nil); code != http.StatusOK {
		t.Fatalf("test: %d", code)
	}
	var res WebDAVResult
	if code := call(t, phone, "POST", "/api/v1/webdav/upload", map[string]string{}, &res); code != http.StatusOK || res.Logins != 2 {
		t.Fatalf("upload: %d %+v", code, res)
	}

	tv := startCore(t, Config{})
	tvRoot := filepath.Dir(tv.env.profileDir)
	wrong := map[string]string{"url": cfg["url"], "dir": "home", "user": davtest.User, "password": davtest.Password, "passphrase": "wrong horse"}
	call(t, tv, "PUT", "/api/v1/webdav", wrong, nil)
	if code := call(t, tv, "POST", "/api/v1/webdav/restore", map[string]string{}, nil); code == http.StatusOK {
		t.Fatal("a wrong passphrase restored")
	}
	call(t, tv, "PUT", "/api/v1/webdav", map[string]string{"passphrase": "correct horse"}, nil)
	if code := call(t, tv, "POST", "/api/v1/webdav/restore", map[string]string{}, &res); code != http.StatusOK || res.Logins != 2 {
		t.Fatalf("restore: %d %+v", code, res)
	}
	if b, _ := os.ReadFile(filepath.Join(tvRoot, "Douyin", "bilibili-session.json")); string(b) != "bili-phone" {
		t.Fatalf("bilibili session %q", b)
	}
	if _, err := os.Stat(filepath.Join(tvRoot, "Douyin", "settings.json")); err == nil {
		if b, _ := os.ReadFile(filepath.Join(tvRoot, "Douyin", "settings.json")); strings.Contains(string(b), "socks5://phone") {
			t.Fatal("the phone's settings came along with its logins")
		}
	}
}
