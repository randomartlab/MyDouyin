package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"douyin/internal/davsync"
)

// The phone and TV trade their logins with the desktop through a WebDAV
// folder (#779): sealed with the account passphrase into
// davsync.AccountsName, beside the desktop's settings backup.

const webdavTimeout = 40 * time.Second // PBKDF2 twice on a slow TV box and the server, inside the app's 45 s read timeout

// webdavHTTP goes direct: WebDAV folders are 坚果云 or a NAS on the LAN,
// not what the overseas proxy is for.
var webdavHTTP = &http.Client{}

// webdavConfig is the folder and its account, in <profileDir>/webdav.json
// as on the desktop, readable by this app only. The password and the
// passphrase go nowhere but to the server and the sealing.
type webdavConfig struct {
	URL        string `json:"url"`
	Dir        string `json:"dir,omitempty"`
	User       string `json:"user"`
	Password   string `json:"password"`
	Passphrase string `json:"passphrase,omitempty"`
}

// WebDAVView is GET and PUT /api/v1/webdav: the config, its secrets told
// only as set or not.
type WebDAVView struct {
	URL           string `json:"url"`
	Dir           string `json:"dir"`
	User          string `json:"user"`
	PasswordSet   bool   `json:"passwordSet"`
	PassphraseSet bool   `json:"passphraseSet"`
}

// WebDAVPatch is PUT /api/v1/webdav's body: the fields to change, a secret
// sent empty clearing it.
type WebDAVPatch struct {
	URL        *string `json:"url,omitempty"`
	Dir        *string `json:"dir,omitempty"`
	User       *string `json:"user,omitempty"`
	Password   *string `json:"password,omitempty"`
	Passphrase *string `json:"passphrase,omitempty"`
}

// WebDAVResult is POST /api/v1/webdav/upload and /restore: how many login
// files the folder holds after the upload, or this device took in.
type WebDAVResult struct {
	Logins int `json:"logins"`
}

func (c *Core) webdavPath() string { return filepath.Join(c.env.profileDir, "webdav.json") }

func (c *Core) loadWebDAV() webdavConfig {
	var cfg webdavConfig
	if b, err := os.ReadFile(c.webdavPath()); err == nil {
		_ = json.Unmarshal(b, &cfg) // a damaged file leaves the fields empty
	}
	return cfg
}

func (cfg webdavConfig) view() WebDAVView {
	return WebDAVView{URL: cfg.URL, Dir: cfg.Dir, User: cfg.User, PasswordSet: cfg.Password != "", PassphraseSet: cfg.Passphrase != ""}
}

func (cfg webdavConfig) client() davsync.Client {
	return davsync.Client{Config: davsync.Config{URL: cfg.URL, Dir: cfg.Dir, User: cfg.User, Password: cfg.Password}, HTTP: webdavHTTP}
}

func (c *Core) getWebDAV(*http.Request) (any, error) { return c.loadWebDAV().view(), nil }

func (c *Core) putWebDAV(r *http.Request) (any, error) {
	var p WebDAVPatch
	if err := decodeBody(r, &p); err != nil {
		return nil, err
	}
	cfg := c.loadWebDAV()
	for _, f := range []struct{ to, from *string }{{&cfg.URL, p.URL}, {&cfg.Dir, p.Dir}, {&cfg.User, p.User}, {&cfg.Password, p.Password}, {&cfg.Passphrase, p.Passphrase}} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	if cfg.Passphrase != "" && len([]rune(cfg.Passphrase)) < davsync.MinPassphrase {
		return nil, errBadRequest("账号口令至少 8 个字符")
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(c.webdavPath(), b); err != nil {
		return nil, err
	}
	return cfg.view(), nil
}

func (c *Core) webdavTest(r *http.Request) (any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), webdavTimeout)
	defer cancel()
	return map[string]bool{"ok": true}, c.loadWebDAV().client().Check(ctx)
}

// webdavUpload seals this device's logins into the folder, over those the
// desktop or another device put there.
func (c *Core) webdavUpload(r *http.Request) (any, error) {
	cfg := c.loadWebDAV()
	if cfg.Passphrase == "" {
		return nil, errBadRequest("先填账号口令")
	}
	ctx, cancel := context.WithTimeout(r.Context(), webdavTimeout)
	defer cancel()
	n, err := cfg.client().UploadAccounts(ctx, c.accountFiles(), "android", cfg.Passphrase, time.Now())
	if err == nil && n == 0 {
		err = errBadRequest("这台设备还没有登录任何账号")
	}
	return WebDAVResult{Logins: n}, err
}

// webdavRestore signs this device in as the folder's logins say, platform
// by platform; a platform they lack keeps its own.
func (c *Core) webdavRestore(r *http.Request) (any, error) {
	cfg := c.loadWebDAV()
	if cfg.Passphrase == "" {
		return nil, errBadRequest("先填账号口令")
	}
	ctx, cancel := context.WithTimeout(r.Context(), webdavTimeout)
	defer cancel()
	acc, ok, err := cfg.client().DownloadAccounts(ctx, cfg.Passphrase)
	if err != nil {
		return nil, err
	}
	if !ok || len(acc.Files) == 0 {
		return nil, errors.New("云端还没有登录账号备份，先在电脑或另一台设备上传")
	}
	n, err := c.importFiles(acc.Files)
	return WebDAVResult{Logins: n}, err
}

// accountFiles are this device's logins, by their paths on the desktop.
func (c *Core) accountFiles() []davsync.File {
	root := filepath.Dir(c.env.profileDir)
	rels := []string{"Douyin/fanqie/fanqie-session.json", "TikTok/cookies.json"}
	if entries, err := os.ReadDir(c.env.profileDir); err == nil {
		for _, e := range entries {
			rels = append(rels, "Douyin/"+e.Name())
		}
	}
	var out []davsync.File
	for _, rel := range rels {
		if !davsync.IsAccountPath(rel) {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); err == nil && len(b) > 0 {
			out = append(out, davsync.File{Path: rel, Data: b})
		}
	}
	return out
}
