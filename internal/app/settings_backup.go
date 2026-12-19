package app

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mygonetproxy "github.com/egoist/mygo/netproxy"
	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/fq"
	livepkg "douyin/internal/live"
	"douyin/internal/plugin"
	"douyin/internal/tvbox"
	"douyin/internal/xm"
)

// A settings backup (#189) is settings.json in an envelope that says what it
// is, so 导入设置 and 从云端恢复 refuse any other file and a newer format.
// MyDouyin on Windows, macOS and Linux writes and reads the same one.
const (
	settingsBackupFormat   = "mydouyin-settings"
	settingsBackupVersion  = 1
	webdavBackupName       = "mydouyin-settings.json"
	webdavFQShelfName      = "mydouyin-fanqie-shelf.json"
	webdavFQSourcesName    = "mydouyin-fanqie-sources.json"
	webdavLiveFollowsName  = "mydouyin-live-follows.json"
	webdavXMSubsName       = "mydouyin-ximalaya-subs.json"
	webdavTVBoxStateName   = "mydouyin-tvbox-state.json"
	webdavPluginsIndexName = "mydouyin-plugins-index.json"
	webdavProbeName        = "mydouyin-test.json" // 测试连接 puts it and takes it away
	webdavTimeout          = 30 * time.Second
	liveMaxFollowsBytes    = 8 << 20
	xmMaxSubsBytes         = 8 << 20
	tvboxMaxStateBytes     = 8 << 20
	pluginMaxHistoryBytes  = 8 << 20
	pluginMaxSessionBytes  = 2 << 20
)

func webdavPluginHistoryName(id string) string {
	return "mydouyin-" + strings.TrimSpace(id) + "-history.json"
}

func webdavPluginSessionName(id string) string {
	return "mydouyin-" + strings.TrimSpace(id) + "-session.json"
}

type backupFile struct {
	Format     string          `json:"format"`
	Version    int             `json:"version"`
	ExportedAt time.Time       `json:"exportedAt"`
	Platform   string          `json:"platform"` // GOOS/GOARCH of the computer it came from
	AppVersion string          `json:"appVersion"`
	Settings   json.RawMessage `json:"settings"`
}

// keepLocal puts into s from's fields that belong to one computer: secrets,
// the mode it is in, and what fits only its network, GPU and LAN. A backup
// takes them from the zero settings, so it carries none of them; a restore
// takes them from this computer's, so it changes none of them.
func (s *settings) keepLocal(from settings) {
	s.Mode = from.Mode
	s.HGSignerToken = from.HGSignerToken
	s.HGSourceReader = from.HGSourceReader
	s.FQSidecarURL = from.FQSidecarURL
	s.FQSidecarAllowRemote = from.FQSidecarAllowRemote
	s.FQSidecarChapterPath = from.FQSidecarChapterPath
	s.ExtPlayerPath = from.ExtPlayerPath
	s.DownloadDir = from.DownloadDir
	s.ProxyURL = from.ProxyURL
	s.Companion = from.Companion
	s.CompanionMode = from.CompanionMode
	s.DigestModels = from.DigestModels
	var cfg, local aisub.Config
	if s.AISub != nil {
		cfg = *s.AISub
	}
	if from.AISub != nil {
		local = *from.AISub
	}
	cfg.APIKey, cfg.LLMAPIKey = local.APIKey, local.LLMAPIKey
	s.AISub = nil
	if !cfg.IsZero() {
		s.AISub = &cfg
	}
	var ttsCfg fqTTSSettingsJSON
	if s.FQTTS != nil {
		ttsCfg = *s.FQTTS
	}
	if from.FQTTS != nil {
		ttsCfg.CacheDir = from.FQTTS.CacheDir
	} else {
		ttsCfg.CacheDir = ""
	}
	if ttsCfg == (fqTTSSettingsJSON{}) {
		s.FQTTS = nil
	} else {
		s.FQTTS = &ttsCfg
	}
}

// settingsBackupJSON is the settings as they are now, as a backup.
func (a *app) settingsBackupJSON(now time.Time) ([]byte, error) {
	s := a.current()
	s.keepLocal(settings{})
	raw, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(backupFile{
		Format:     settingsBackupFormat,
		Version:    settingsBackupVersion,
		ExportedAt: now,
		Platform:   runtime.GOOS + "/" + runtime.GOARCH,
		AppVersion: appVersion(),
		Settings:   raw,
	}, "", "  ")
}

// parseSettingsBackup reads a backup: its settings over the defaults, so a
// setting newer than the backup starts as on a first launch.
func parseSettingsBackup(b []byte) (backupFile, settings, error) {
	var bk backupFile
	if err := json.Unmarshal(b, &bk); err != nil || bk.Format != settingsBackupFormat || bk.Version < 1 {
		return bk, settings{}, errors.New("这不是 MyDouyin 的设置备份")
	}
	if bk.Version > settingsBackupVersion {
		return bk, settings{}, errors.New("备份来自更新版本的 MyDouyin，请先更新再恢复")
	}
	s := defaultSettings
	if len(bk.Settings) == 0 || string(bk.Settings) == "null" || json.Unmarshal(bk.Settings, &s) != nil {
		return bk, settings{}, errors.New("备份里的设置读不出来，文件可能损坏了")
	}
	return bk, s, nil
}

// restoreSettings replaces the settings with backup b's, but for this
// computer's own (keepLocal), and puts them in place.
func (a *app) restoreSettings(b []byte) (backupFile, error) {
	bk, s, err := parseSettingsBackup(b)
	if err != nil {
		return bk, err
	}
	if a.settingsFile == "" {
		return bk, errors.New("找不到设置文件夹")
	}
	s.keepLocal(a.current())
	// A write queued for the settings before must not land over the restored.
	if err := a.flushSettings(); err != nil {
		return bk, err
	}
	if err := writeSettings(a.settingsFile, &s); err != nil {
		return bk, err
	}
	page := a.backup // the WebDAV fields as typed, not as last saved
	a.loadSettings(a.settingsFile)
	a.backup = page
	return bk, nil
}

// webdavConfig is the WebDAV folder 云备份 goes to and its account. It is
// kept in a file of its own, readable by this user only, and never in
// settings.json, so no backup carries it.
type webdavConfig struct {
	URL string `json:"url"` // the folder, as https://dav.jianguoyun.com/dav/MyDouyin/
	// Dir is a folder under URL, as home or mydouyin/office, so each
	// computer can keep its own backup (#292); "" backs up into URL itself.
	Dir           string `json:"dir,omitempty"`
	User          string `json:"user"`
	Password      string `json:"password"`
	SyncFanqieOff bool   `json:"syncFanqieOff,omitempty"` // default false: include MyFanqie shelf & sources siblings
}

// davDirSegments splits a typed folder into its levels: slashes either way,
// spare and leading or trailing ones dropped. It refuses .., which would
// climb out of the address.
func davDirSegments(dir string) ([]string, error) {
	var segs []string
	for _, s := range strings.FieldsFunc(strings.TrimSpace(dir), func(r rune) bool { return r == '/' || r == '\\' }) {
		switch s = strings.TrimSpace(s); s {
		case "", ".":
		case "..":
			return nil, errors.New("WebDAV 目录里不能有 ..")
		default:
			segs = append(segs, s)
		}
	}
	return segs, nil
}

func webdavFile(settingsFile string) string {
	if settingsFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settingsFile), "webdav.json")
}

func loadWebDAV(path string) webdavConfig {
	var cfg webdavConfig
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &cfg) // a damaged file leaves the fields empty
	}
	return cfg
}

func saveWebDAV(path string, cfg webdavConfig) error {
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil { // WriteFile keeps a leftover tmp's mode
		return err
	}
	return os.Rename(tmp, path)
}

// davClient talks to the WebDAV folder of cfg; http nil uses the system proxy.
type davClient struct {
	cfg  webdavConfig
	http *http.Client
}

// folder is the address's folder and the levels of Dir under it.
func (d davClient) folder() (*url.URL, []string, error) {
	raw := strings.TrimSpace(d.cfg.URL)
	if raw == "" {
		return nil, nil, errors.New("先填 WebDAV 地址")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, nil, errors.New("WebDAV 地址要以 http:// 或 https:// 开头")
	}
	segs, err := davDirSegments(d.cfg.Dir)
	if err != nil {
		return nil, nil, err
	}
	if !strings.HasSuffix(u.EscapedPath(), "/") {
		u.Path += "/"
		if u.RawPath != "" {
			u.RawPath += "/"
		}
	}
	// 坚果云's address is its account root, which lists folders but takes
	// no file: a PUT there is 404 ObjectNotFound (#214). A Dir names the
	// folder itself.
	if len(segs) == 0 && strings.EqualFold(u.Hostname(), "dav.jianguoyun.com") && u.EscapedPath() == "/dav/" {
		u.Path, u.RawPath = "/dav/MyDouyin/", ""
	}
	return u, segs, nil
}

func (d davClient) do(ctx context.Context, method string, u *url.URL, body []byte, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if d.cfg.User != "" || d.cfg.Password != "" {
		req.SetBasicAuth(d.cfg.User, d.cfg.Password)
	}
	client := d.http
	if client == nil {
		client = &http.Client{Transport: mygonetproxy.Transport().Clone()}
	}
	if method != http.MethodGet {
		dav := *client
		dav.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			from := via[0].URL
			if !strings.EqualFold(from.Host, next.URL.Host) || (from.Scheme != next.URL.Scheme && next.URL.Scheme != "https") {
				return errors.New("WebDAV 重定向到其他站点，请直接填写目标文件夹地址")
			}
			if len(via) >= 10 {
				return errors.New("WebDAV 重定向次数过多")
			}
			if next.Response.StatusCode == http.StatusSeeOther {
				return http.ErrUseLastResponse
			}
			// net/http changes DAV methods to GET on 301/302 and drops
			// the body for the rest of the redirect chain.
			next.Method = req.Method
			if next.Body == nil || next.Body == http.NoBody {
				next.Body, _ = req.GetBody()
				next.GetBody, next.ContentLength = req.GetBody, req.ContentLength
			}
			return nil
		}
		client = &dav
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连不上 WebDAV 服务器：%w", err)
	}
	return resp, nil
}

func davError(op string, code int) error {
	switch code {
	case http.StatusUnauthorized:
		return errors.New("WebDAV 用户名或密码不对")
	case http.StatusForbidden:
		return errors.New("WebDAV 拒绝访问，看看这个账号有没有这个文件夹的权限")
	case http.StatusConflict:
		return errors.New("WebDAV 上一级文件夹不存在，请先在网盘里建好")
	case http.StatusInsufficientStorage:
		return errors.New("WebDAV 空间不够了")
	}
	return fmt.Errorf("WebDAV %s失败（HTTP %d）", op, code)
}

const propfindBody = `<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`

var errNoCloudBackup = errors.New("云端还没有备份，先在一台电脑上「上传备份」")

// probeFolder returns the collection URL that actually answered PROPFIND.
func (d davClient) probeFolder(ctx context.Context, dir *url.URL) (*url.URL, bool, error) {
	resp, err := d.do(ctx, "PROPFIND", dir, []byte(propfindBody), http.Header{
		"Depth":        {"0"},
		"Content-Type": {"application/xml; charset=utf-8"},
	})
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusMultiStatus:
		return resp.Request.URL, true, nil
	case http.StatusNotFound:
		return resp.Request.URL, false, nil
	case http.StatusOK:
		var dav struct {
			XMLName xml.Name `xml:"DAV: multistatus"`
		}
		if xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&dav) == nil {
			return resp.Request.URL, true, nil
		}
		return nil, false, errors.New("服务器没有返回 WebDAV 目录，请填写网盘的 WebDAV 文件夹地址")
	default:
		return nil, false, davError("连接", resp.StatusCode)
	}
}

// collection is the folder backups go in: the address's, then each level of
// Dir under where the one above it answered, made when create and missing.
func (d davClient) collection(ctx context.Context, create bool) (*url.URL, error) {
	dir, segs, err := d.folder()
	if err != nil {
		return nil, err
	}
	if dir, err = d.level(ctx, dir, create); err != nil {
		return nil, err
	}
	for _, s := range segs {
		if dir, err = d.level(ctx, dir.JoinPath(s+"/"), create); err != nil {
			return nil, err
		}
	}
	return dir, nil
}

func (d davClient) level(ctx context.Context, dir *url.URL, create bool) (*url.URL, error) {
	dir, exists, err := d.probeFolder(ctx, dir)
	if err != nil || exists {
		return dir, err
	}
	if !create {
		return nil, errNoCloudBackup
	}
	resp, err := d.do(ctx, "MKCOL", dir, nil, nil)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusCreated:
		return resp.Request.URL, nil
	case http.StatusMethodNotAllowed: // Another client may have made it after the probe.
		dir, exists, err = d.probeFolder(ctx, dir)
		if err != nil || exists {
			return dir, err
		}
	}
	return nil, davError("建文件夹", resp.StatusCode)
}

func (d davClient) put(ctx context.Context, u *url.URL, data []byte) error {
	resp, err := d.do(ctx, http.MethodPut, u, data, http.Header{"Content-Type": {"application/json"}})
	if err != nil {
		return err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return nil
	case http.StatusNotFound: // the folder is there: it is one that takes no file
		return errors.New("WebDAV 这个文件夹放不进文件，请填它下面的子文件夹，如 …/MyDouyin/")
	}
	return davError("上传", resp.StatusCode)
}

// check is 测试连接: the folder answers as WebDAV and takes a file, so an
// upload goes where the test went.
func (d davClient) check(ctx context.Context) error {
	dir, err := d.collection(ctx, true)
	if err != nil {
		return err
	}
	probe := dir.JoinPath(webdavProbeName)
	if err := d.put(ctx, probe, []byte("{}")); err != nil {
		return err
	}
	if resp, err := d.do(ctx, http.MethodDelete, probe, nil, nil); err == nil {
		resp.Body.Close()
	}
	return nil
}

type davBackupBundle struct {
	settings        []byte
	fqShelf         []byte
	fqSources       []byte
	liveFollows     []byte
	xmSubs          []byte
	tvboxState      []byte
	pluginHistories map[string][]byte
	pluginSessions  map[string][]byte
}

func (d davClient) upload(ctx context.Context, data []byte) error {
	return d.uploadBundle(ctx, davBackupBundle{settings: data})
}

func (d davClient) uploadBundle(ctx context.Context, bundle davBackupBundle) error {
	dir, err := d.collection(ctx, true)
	if err != nil {
		return err
	}
	if err := d.put(ctx, dir.JoinPath(webdavBackupName), bundle.settings); err != nil {
		return err
	}
	if len(bundle.fqShelf) > 0 {
		if err := d.put(ctx, dir.JoinPath(webdavFQShelfName), bundle.fqShelf); err != nil {
			return err
		}
	}
	if len(bundle.fqSources) > 0 {
		if err := d.put(ctx, dir.JoinPath(webdavFQSourcesName), bundle.fqSources); err != nil {
			return err
		}
	}
	if len(bundle.liveFollows) > 0 {
		if err := d.put(ctx, dir.JoinPath(webdavLiveFollowsName), bundle.liveFollows); err != nil {
			return err
		}
	}
	if len(bundle.xmSubs) > 0 {
		if err := d.put(ctx, dir.JoinPath(webdavXMSubsName), bundle.xmSubs); err != nil {
			return err
		}
	}
	if len(bundle.tvboxState) > 0 {
		if err := d.put(ctx, dir.JoinPath(webdavTVBoxStateName), bundle.tvboxState); err != nil {
			return err
		}
	}
	var indexIDs []string
	addIndexID := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(indexIDs, id) {
			indexIDs = append(indexIDs, id)
		}
	}
	for id, data := range bundle.pluginHistories {
		if len(data) == 0 {
			continue
		}
		addIndexID(id)
	}
	for id, data := range bundle.pluginSessions {
		if len(data) == 0 {
			continue
		}
		addIndexID(id)
	}
	slices.Sort(indexIDs)
	for _, id := range indexIDs {
		if data := bundle.pluginHistories[id]; len(data) > 0 {
			if err := d.put(ctx, dir.JoinPath(webdavPluginHistoryName(id)), data); err != nil {
				return err
			}
		}
		if data := bundle.pluginSessions[id]; len(data) > 0 {
			if err := d.put(ctx, dir.JoinPath(webdavPluginSessionName(id)), data); err != nil {
				return err
			}
		}
	}
	if len(indexIDs) > 0 {
		if idxJSON, err := json.Marshal(indexIDs); err == nil {
			if err := d.put(ctx, dir.JoinPath(webdavPluginsIndexName), idxJSON); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d davClient) getOptional(ctx context.Context, u *url.URL, maxBytes int64) ([]byte, bool, error) {
	resp, err := d.do(ctx, http.MethodGet, u, nil, nil)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, false, nil
	default:
		return nil, false, davError("下载", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("下载备份没下完：%w", err)
	}
	if int64(len(b)) > maxBytes {
		return nil, false, fmt.Errorf("云端备份文件过大（超过 %d MiB）", maxBytes>>20)
	}
	return b, true, nil
}

func (d davClient) download(ctx context.Context) ([]byte, error) {
	bundle, err := d.downloadBundle(ctx, false)
	if err != nil {
		return nil, err
	}
	return bundle.settings, nil
}

func (d davClient) downloadBundle(ctx context.Context, includeFQ bool) (davBackupBundle, error) {
	dir, err := d.collection(ctx, false)
	if err != nil {
		return davBackupBundle{}, err
	}
	settingsData, ok, err := d.getOptional(ctx, dir.JoinPath(webdavBackupName), 1<<20)
	if err != nil {
		return davBackupBundle{}, err
	}
	if !ok {
		return davBackupBundle{}, errNoCloudBackup
	}
	bundle := davBackupBundle{settings: settingsData}
	if includeFQ {
		// Sibling files are optional: remote 404 is treated as absent for older backups.
		if shelf, exists, err := d.getOptional(ctx, dir.JoinPath(webdavFQShelfName), fqMaxShelfFileBytes); err != nil {
			return davBackupBundle{}, err
		} else if exists {
			bundle.fqShelf = shelf
		}
		if sources, exists, err := d.getOptional(ctx, dir.JoinPath(webdavFQSourcesName), fqMaxSourcesFileBytes); err != nil {
			return davBackupBundle{}, err
		} else if exists {
			bundle.fqSources = sources
		}
		if follows, exists, err := d.getOptional(ctx, dir.JoinPath(webdavLiveFollowsName), liveMaxFollowsBytes); err != nil {
			return davBackupBundle{}, err
		} else if exists {
			bundle.liveFollows = follows
		}
		if xmSubs, exists, err := d.getOptional(ctx, dir.JoinPath(webdavXMSubsName), xmMaxSubsBytes); err != nil {
			return davBackupBundle{}, err
		} else if exists {
			bundle.xmSubs = xmSubs
		}
		if tvState, exists, err := d.getOptional(ctx, dir.JoinPath(webdavTVBoxStateName), tvboxMaxStateBytes); err != nil {
			return davBackupBundle{}, err
		} else if exists {
			bundle.tvboxState = tvState
		}
		pluginIDs := slices.Clone(knownPluginIDs())
		if idxRaw, exists, err := d.getOptional(ctx, dir.JoinPath(webdavPluginsIndexName), 64<<10); err != nil {
			return davBackupBundle{}, err
		} else if exists {
			var remoteIDs []string
			if json.Unmarshal(idxRaw, &remoteIDs) == nil {
				for _, id := range remoteIDs {
					id = strings.TrimSpace(id)
					if id != "" && !slices.Contains(pluginIDs, id) {
						pluginIDs = append(pluginIDs, id)
					}
				}
			}
		}
		slices.Sort(pluginIDs)
		for _, id := range pluginIDs {
			if pHist, exists, err := d.getOptional(ctx, dir.JoinPath(webdavPluginHistoryName(id)), pluginMaxHistoryBytes); err != nil {
				return davBackupBundle{}, err
			} else if exists {
				if bundle.pluginHistories == nil {
					bundle.pluginHistories = map[string][]byte{}
				}
				bundle.pluginHistories[id] = pHist
			}
			if pSess, exists, err := d.getOptional(ctx, dir.JoinPath(webdavPluginSessionName(id)), pluginMaxSessionBytes); err != nil {
				return davBackupBundle{}, err
			} else if exists {
				if bundle.pluginSessions == nil {
					bundle.pluginSessions = map[string][]byte{}
				}
				bundle.pluginSessions[id] = pSess
			}
		}
	}
	return bundle, nil
}

func localFileExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// fqBackupPayloads exports optional MyFanqie shelf and custom sources JSON
// without calling ensureFQ, so WebDAV sync never touches OS Keychain passively.
func (a *app) fqBackupPayloads() (shelf, sources []byte, err error) {
	dir := a.fqDir()
	if a.fq != nil && a.fq.svc != nil {
		hasShelf := len(a.fq.svc.ListShelf()) > 0 || len(a.fq.svc.ListRecent(1)) > 0 || len(a.fq.svc.ListBookmarks("", "")) > 0
		if !hasShelf && dir != "" {
			hasShelf = localFileExists(filepath.Join(dir, "fanqie-shelf.json"))
		}
		if hasShelf {
			if shelf, err = a.fq.svc.ExportShelfJSON(); err != nil {
				return nil, nil, err
			}
		}
		hasSources := len(a.fq.svc.ListSources()) > 0
		if !hasSources && dir != "" {
			hasSources = localFileExists(filepath.Join(dir, "fanqie-sources.json"))
		}
		if hasSources {
			if sources, err = a.fq.svc.ExportSourcesJSON(); err != nil {
				return nil, nil, err
			}
		}
		return shelf, sources, nil
	}
	if dir == "" {
		return nil, nil, nil
	}
	if localFileExists(filepath.Join(dir, "fanqie-shelf.json")) {
		st, err := fq.NewStore(dir, nil)
		if err != nil {
			return nil, nil, err
		}
		if shelf, err = st.ExportJSON(); err != nil {
			return nil, nil, err
		}
	}
	if localFileExists(filepath.Join(dir, "fanqie-sources.json")) {
		ss, err := fq.NewSourceStore(dir)
		if err != nil {
			return nil, nil, err
		}
		if sources, err = ss.ExportJSON(); err != nil {
			return nil, nil, err
		}
	}
	return shelf, sources, nil
}

// restoreFQBackup merges optional MyFanqie shelf and custom source backups
// without wiping existing local records or lazily initializing ensureFQ.
func (a *app) restoreFQBackup(shelf, sources []byte) error {
	if len(shelf) == 0 && len(sources) == 0 {
		return nil
	}
	if a.fq != nil && a.fq.svc != nil {
		var firstErr error
		if len(shelf) > 0 {
			if _, _, err := a.fq.svc.ImportShelfJSON(shelf); err != nil {
				firstErr = err
			}
		}
		if firstErr == nil && len(sources) > 0 {
			if _, err := a.fq.svc.ImportSourcesJSON(sources); err != nil {
				firstErr = err
			}
		}
		a.fq.reloadLocal()
		return firstErr
	}
	dir := a.fqDir()
	if dir == "" {
		return errors.New("找不到设置文件夹")
	}
	if len(shelf) > 0 {
		st, err := fq.NewStore(dir, nil)
		if err != nil {
			return err
		}
		if _, _, err := st.ImportJSON(shelf); err != nil {
			return err
		}
	}
	if len(sources) > 0 {
		ss, err := fq.NewSourceStore(dir)
		if err != nil {
			return err
		}
		if _, err := ss.ImportJSON(sources); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) liveBackupPayload() ([]byte, error) {
	path := a.liveFollowsPath()
	if a.ml != nil && a.ml.follows != nil {
		hasData := len(a.ml.follows.List()) > 0 || len(a.ml.follows.CustomGroups()) > 0
		if !hasData && path != "" {
			hasData = localFileExists(path)
		}
		if !hasData {
			return nil, nil
		}
		return a.ml.follows.ExportBackup()
	}
	if path == "" || !localFileExists(path) {
		return nil, nil
	}
	st, err := livepkg.NewFollowStore(path)
	if err != nil {
		return nil, err
	}
	return st.ExportBackup()
}

func (a *app) restoreLiveBackup(payload []byte) error {
	if len(payload) == 0 {
		return nil
	}
	if a.ml != nil && a.ml.follows != nil {
		_, err := a.ml.follows.ImportBackup(payload)
		return err
	}
	path := a.liveFollowsPath()
	if path == "" {
		return errors.New("找不到设置文件夹")
	}
	st, err := livepkg.NewFollowStore(path)
	if err != nil {
		return err
	}
	_, err = st.ImportBackup(payload)
	return err
}

func (a *app) xmSubsPath() string {
	if dir := strings.TrimSpace(a.hgDir()); dir != "" {
		return filepath.Join(dir, "ximalaya-subs.json")
	}
	return ""
}

func (a *app) xmSessionPath() string {
	if dir := strings.TrimSpace(a.hgDir()); dir != "" {
		return filepath.Join(dir, "ximalaya-session.json")
	}
	return ""
}

func (a *app) xmHistoryPath() string {
	if dir := strings.TrimSpace(a.hgDir()); dir != "" {
		return filepath.Join(dir, "ximalaya-history.json")
	}
	return ""
}

func sanitizePluginFileID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return ""
	}
	return id
}

func (a *app) pluginSessionPath(id string) string {
	id = sanitizePluginFileID(id)
	if id == "" {
		return ""
	}
	if dir := strings.TrimSpace(a.pluginProfileDir()); dir != "" {
		if m, ok := a.lookupPluginManifest(id); ok {
			return filepath.Join(dir, m.SessionFileName())
		}
		return filepath.Join(dir, id+"-session.json")
	}
	return ""
}

func (a *app) pluginHistoryPath(id string) string {
	id = sanitizePluginFileID(id)
	if id == "" {
		return ""
	}
	if dir := strings.TrimSpace(a.pluginProfileDir()); dir != "" {
		if m, ok := a.lookupPluginManifest(id); ok {
			return filepath.Join(dir, m.HistoryFileName())
		}
		return filepath.Join(dir, id+"-history.json")
	}
	return ""
}

func (a *app) pluginHistoryBackupPayload(id string) ([]byte, error) {
	id = sanitizePluginFileID(id)
	if id == "" {
		return nil, nil
	}
	if a.plugins != nil {
		if pa := a.plugins[id]; pa != nil && pa.hist != nil {
			list := pa.hist.List()
			if len(list) == 0 {
				return nil, nil
			}
			return json.MarshalIndent(list, "", "  ")
		}
	}
	path := a.pluginHistoryPath(id)
	if path == "" || !localFileExists(path) {
		return nil, nil
	}
	st, err := plugin.NewHistoryStore(path)
	if err != nil {
		return nil, err
	}
	list := st.List()
	if len(list) == 0 {
		return nil, nil
	}
	return json.MarshalIndent(list, "", "  ")
}

func (a *app) restorePluginHistoryBackup(id string, payload []byte) error {
	id = sanitizePluginFileID(id)
	if id == "" || len(payload) == 0 {
		return nil
	}
	var incoming []plugin.HistoryEntry
	if err := json.Unmarshal(payload, &incoming); err != nil {
		return err
	}
	var st *plugin.HistoryStore
	if a.plugins != nil {
		if pa := a.plugins[id]; pa != nil && pa.hist != nil {
			st = pa.hist
		}
	}
	if st == nil {
		path := a.pluginHistoryPath(id)
		if path == "" {
			return errors.New("找不到设置文件夹")
		}
		var err error
		st, err = plugin.NewHistoryStore(path)
		if err != nil {
			return err
		}
	}
	for _, e := range incoming {
		vid := strings.TrimSpace(e.VariantID)
		if vid == "" {
			continue
		}
		if cur, ok := st.Get(vid); ok && cur.UpdatedAt.After(e.UpdatedAt) {
			continue
		}
		st.Put(e)
	}
	return st.Flush()
}

func (a *app) pluginSessionBackupPayload(id string) ([]byte, error) {
	path := a.pluginSessionPath(id)
	if path == "" || !localFileExists(path) {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "{}" || string(trimmed) == "null" {
		return nil, nil
	}
	return raw, nil
}

func (a *app) restorePluginSessionBackup(id string, payload []byte) error {
	if sanitizePluginFileID(id) == "" || len(bytes.TrimSpace(payload)) == 0 {
		return nil
	}
	path := a.pluginSessionPath(id)
	if path == "" {
		return errors.New("找不到设置文件夹")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if a.plugins != nil {
		if pa := a.plugins[id]; pa != nil {
			pa.authChecked = false
		}
	}
	return nil
}

func (a *app) xmBackupPayload() ([]byte, error) {
	path := a.xmSubsPath()
	if path == "" || !localFileExists(path) {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []xm.Album
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	return json.MarshalIndent(list, "", "  ")
}

func (a *app) restoreXMBackup(payload []byte) error {
	if len(payload) == 0 {
		return nil
	}
	var incoming []xm.Album
	if err := json.Unmarshal(payload, &incoming); err != nil {
		return err
	}
	if a.xm != nil && a.xm.svc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for i := len(incoming) - 1; i >= 0; i-- {
			al := incoming[i]
			if strings.TrimSpace(al.ID) == "" {
				continue
			}
			_ = a.xm.svc.SetSubscribed(ctx, al, true)
		}
		a.xm.subsLoaded = false
		return nil
	}
	path := a.xmSubsPath()
	if path == "" {
		return errors.New("找不到设置文件夹")
	}
	var existing []xm.Album
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &existing)
	}
	seen := make(map[string]int, len(existing)+len(incoming))
	merged := make([]xm.Album, 0, len(existing)+len(incoming))
	for _, al := range append(existing, incoming...) {
		id := strings.TrimSpace(al.ID)
		if id == "" {
			continue
		}
		al.ID = id
		al.CoverURL = xm.NormalizeImageURL(al.CoverURL)
		if idx, ok := seen[id]; ok {
			merged[idx] = xmMergeUIAlbum(merged[idx], al)
			continue
		}
		seen[id] = len(merged)
		merged = append(merged, al)
	}
	raw, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (a *app) tvboxStateBackupPayload() ([]byte, error) {
	var st tvbox.State
	if a.tv != nil && a.tv.store != nil {
		st = a.tv.store.LoadState()
	} else {
		dir := a.tvDir()
		path := filepath.Join(dir, "tvbox-state.json")
		if dir == "" || !localFileExists(path) {
			return nil, nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &st); err != nil {
			return nil, err
		}
	}
	if len(st.Subscriptions) == 0 && len(st.Libraries) == 0 && len(st.SkipRules) == 0 && st.ActiveSubID == "" {
		return nil, nil
	}
	// Strip machine-local paths and credentials before cloud backup.
	st.CustomPlayerPath = ""
	st.CompanionDir = ""
	st.CompanionJavaPath = ""
	st.CompanionURL = ""
	st.TMDBKey = ""
	st.PanCookies = nil
	return json.MarshalIndent(st, "", "  ")
}

func (a *app) restoreTVBoxStateBackup(payload []byte) error {
	if len(payload) == 0 {
		return nil
	}
	var incoming tvbox.State
	if err := json.Unmarshal(payload, &incoming); err != nil {
		return err
	}
	var store *tvbox.Store
	if a.tv != nil && a.tv.store != nil {
		store = a.tv.store
	} else {
		dir := a.tvDir()
		if dir == "" {
			return errors.New("找不到设置文件夹")
		}
		store = tvbox.NewStore(dir)
	}
	merged := mergeTVBoxStateBackup(store.LoadState(), incoming)
	if err := store.SaveState(merged); err != nil {
		return err
	}
	if a.tv != nil {
		a.tv.state = merged
		if a.tv.activeSubID != merged.ActiveSubID {
			a.tv.activeSubID = ""
			a.tv.loaded = nil
			a.tv.configErr = ""
		}
	}
	return nil
}

func mergeTVBoxStateBackup(local, incoming tvbox.State) tvbox.State {
	out := local
	out.Subscriptions = append([]tvbox.Subscription(nil), local.Subscriptions...)
	out.Libraries = append([]tvbox.RemoteLibrary(nil), local.Libraries...)
	out.SearchHistory = append([]string(nil), local.SearchHistory...)
	if local.SkipRules != nil {
		out.SkipRules = make(map[string]tvbox.SkipRule, len(local.SkipRules))
		for k, v := range local.SkipRules {
			out.SkipRules[k] = v
		}
	}
	idByURL := make(map[string]int, len(out.Subscriptions))
	for i, sub := range out.Subscriptions {
		if u := strings.TrimSpace(sub.URL); u != "" {
			idByURL[u] = i
		}
	}
	incomingActiveURL := ""
	for _, sub := range incoming.Subscriptions {
		u := strings.TrimSpace(sub.URL)
		if u == "" {
			continue
		}
		if sub.ID != "" && sub.ID == incoming.ActiveSubID {
			incomingActiveURL = u
		}
		if idx, ok := idByURL[u]; ok {
			if strings.TrimSpace(sub.Name) != "" {
				out.Subscriptions[idx].Name = strings.TrimSpace(sub.Name)
			}
			if strings.TrimSpace(sub.UserAgent) != "" {
				out.Subscriptions[idx].UserAgent = strings.TrimSpace(sub.UserAgent)
			}
			continue
		}
		sub.URL = u
		idByURL[u] = len(out.Subscriptions)
		out.Subscriptions = append(out.Subscriptions, sub)
	}
	if incomingActiveURL != "" {
		if idx, ok := idByURL[incomingActiveURL]; ok {
			out.ActiveSubID = out.Subscriptions[idx].ID
		}
	} else if out.ActiveSubID == "" && len(out.Subscriptions) > 0 {
		out.ActiveSubID = out.Subscriptions[0].ID
	}
	if strings.TrimSpace(incoming.ActiveDepotURL) != "" {
		out.ActiveDepotURL = strings.TrimSpace(incoming.ActiveDepotURL)
	}
	if strings.TrimSpace(incoming.ActiveSiteKey) != "" {
		out.ActiveSiteKey = strings.TrimSpace(incoming.ActiveSiteKey)
	}
	if strings.TrimSpace(incoming.ExternalPlayerID) != "" {
		out.ExternalPlayerID = strings.TrimSpace(incoming.ExternalPlayerID)
	}
	if incoming.FilterAds != nil {
		v := *incoming.FilterAds
		out.FilterAds = &v
	}
	if incoming.DefaultExternalPlayer {
		out.DefaultExternalPlayer = true
	}
	libSeen := make(map[string]bool, len(out.Libraries))
	libKey := func(l tvbox.RemoteLibrary) string {
		return string(l.Kind) + "\x00" + strings.TrimSpace(l.BaseURL) + "\x00" + strings.TrimSpace(l.RootPath)
	}
	for _, l := range out.Libraries {
		libSeen[libKey(l)] = true
	}
	for _, l := range incoming.Libraries {
		k := libKey(l)
		if strings.TrimSpace(l.BaseURL) == "" || libSeen[k] {
			continue
		}
		libSeen[k] = true
		out.Libraries = append(out.Libraries, l)
	}
	for k, rule := range incoming.SkipRules {
		if out.SkipRules == nil {
			out.SkipRules = map[string]tvbox.SkipRule{}
		}
		if _, exists := out.SkipRules[k]; !exists {
			out.SkipRules[k] = rule
		}
	}
	for _, q := range incoming.SearchHistory {
		q = strings.TrimSpace(q)
		if q == "" || slices.ContainsFunc(out.SearchHistory, func(s string) bool { return strings.EqualFold(s, q) }) {
			continue
		}
		if len(out.SearchHistory) < 30 {
			out.SearchHistory = append(out.SearchHistory, q)
		}
	}
	return out
}

func (a *app) webdavBackupBundle(now time.Time) (davBackupBundle, error) {
	data, err := a.settingsBackupJSON(now)
	if err != nil {
		return davBackupBundle{}, err
	}
	bundle := davBackupBundle{settings: data}
	if !a.backup.dav.SyncFanqieOff {
		shelf, sources, err := a.fqBackupPayloads()
		if err != nil {
			return davBackupBundle{}, err
		}
		bundle.fqShelf = shelf
		bundle.fqSources = sources
		liveFollows, err := a.liveBackupPayload()
		if err != nil {
			return davBackupBundle{}, err
		}
		bundle.liveFollows = liveFollows
		xmSubs, err := a.xmBackupPayload()
		if err != nil {
			return davBackupBundle{}, err
		}
		bundle.xmSubs = xmSubs
		tvState, err := a.tvboxStateBackupPayload()
		if err != nil {
			return davBackupBundle{}, err
		}
		bundle.tvboxState = tvState
		for _, m := range a.pluginManifests() {
			id := sanitizePluginFileID(m.ID)
			if id == "" {
				continue
			}
			pHist, err := a.pluginHistoryBackupPayload(id)
			if err != nil {
				return davBackupBundle{}, err
			}
			if len(pHist) > 0 {
				if bundle.pluginHistories == nil {
					bundle.pluginHistories = map[string][]byte{}
				}
				bundle.pluginHistories[id] = pHist
			}
			pSess, err := a.pluginSessionBackupPayload(id)
			if err != nil {
				return davBackupBundle{}, err
			}
			if len(pSess) > 0 {
				if bundle.pluginSessions == nil {
					bundle.pluginSessions = map[string][]byte{}
				}
				bundle.pluginSessions[id] = pSess
			}
		}
	}
	return bundle, nil
}

func (a *app) restoreWebDAVBundle(bundle davBackupBundle) (backupFile, bool, error) {
	bk, err := a.restoreSettings(bundle.settings)
	if err != nil {
		return bk, false, err
	}
	hasFQ := len(bundle.fqShelf) > 0 || len(bundle.fqSources) > 0
	if hasFQ {
		if err := a.restoreFQBackup(bundle.fqShelf, bundle.fqSources); err != nil {
			return bk, false, err
		}
	}
	hasLive := len(bundle.liveFollows) > 0
	if hasLive {
		if err := a.restoreLiveBackup(bundle.liveFollows); err != nil {
			return bk, false, err
		}
	}
	hasXM := len(bundle.xmSubs) > 0
	if hasXM {
		if err := a.restoreXMBackup(bundle.xmSubs); err != nil {
			return bk, false, err
		}
	}
	hasTVBox := len(bundle.tvboxState) > 0
	if hasTVBox {
		if err := a.restoreTVBoxStateBackup(bundle.tvboxState); err != nil {
			return bk, false, err
		}
	}
	hasPlugins := false
	for id, payload := range bundle.pluginHistories {
		if len(payload) == 0 {
			continue
		}
		hasPlugins = true
		if err := a.restorePluginHistoryBackup(id, payload); err != nil {
			return bk, false, err
		}
	}
	for id, payload := range bundle.pluginSessions {
		if len(payload) == 0 {
			continue
		}
		hasPlugins = true
		if err := a.restorePluginSessionBackup(id, payload); err != nil {
			return bk, false, err
		}
	}
	return bk, hasFQ || hasLive || hasXM || hasTVBox || hasPlugins, nil
}

// backupState is the settings' 备份 page: the WebDAV fields being edited,
// and the action running.
type backupState struct {
	dav, saved                       webdavConfig
	urlBox, dirBox, userBox, passBox ui.Handle
	busy                             string // the key of the action running; "" for none
}

// saveWebDAV keeps the WebDAV fields as typed, when they changed.
func (a *app) saveWebDAV() error {
	b := &a.backup
	path := webdavFile(a.settingsFile)
	if path == "" || b.dav == b.saved {
		return nil
	}
	if err := saveWebDAV(path, b.dav); err != nil {
		return fmt.Errorf("WebDAV 设置没存上：%w", err)
	}
	b.saved = b.dav
	return nil
}

func restoredNote(bk backupFile) string {
	return fmt.Sprintf("（备份于 %s，来自 %s）", bk.ExportedAt.Local().Format("2006-01-02 15:04"), bk.Platform)
}

var backupFilters = []mygo.FileFilter{{Name: "MyDouyin 设置备份", Extensions: []string{"json"}}}

func (a *app) exportSettings() {
	now := time.Now()
	data, err := a.settingsBackupJSON(now)
	if err != nil {
		a.backup.busy, a.toast = "", "导出失败："+err.Error()
		return
	}
	win := a.win
	go func() {
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       tl("导出设置"),
			DefaultPath: "MyDouyin-设置备份-" + now.Format("20060102-1504") + ".json",
			Filters:     backupFilters,
		})
		if err == nil && dest != "" {
			err = os.WriteFile(dest, data, 0o644)
		}
		a.post(func() {
			a.backup.busy = ""
			switch {
			case err != nil:
				a.toast = "导出失败：" + err.Error()
			case dest != "":
				a.toast = "已导出设置"
			}
		})
	}()
}

func (a *app) importSettings() {
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: tl("导入设置"), Filters: backupFilters})
		var data []byte
		if err == nil && len(paths) > 0 {
			data, err = os.ReadFile(paths[0])
		}
		a.post(func() {
			a.backup.busy = ""
			if err == nil && data != nil {
				var bk backupFile
				if bk, err = a.restoreSettings(data); err == nil {
					a.toast = "已导入设置" + restoredNote(bk)
				}
			}
			if err != nil {
				a.toast = "导入失败：" + err.Error()
			}
		})
	}()
}

// webdavRun saves the WebDAV fields and runs work on the folder off the UI
// goroutine, then done with its outcome on it.
func (a *app) webdavRun(work func(context.Context, davClient) (davBackupBundle, error), done func(davBackupBundle, error)) {
	if err := a.saveWebDAV(); err != nil {
		a.backup.busy, a.toast = "", err.Error()
		return
	}
	d := davClient{cfg: a.backup.dav}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), webdavTimeout)
		b, err := work(ctx, d)
		cancel()
		a.post(func() {
			a.backup.busy = ""
			done(b, err)
		})
	}()
}

func (a *app) webdavTest() {
	a.webdavRun(func(ctx context.Context, d davClient) (davBackupBundle, error) {
		return davBackupBundle{}, d.check(ctx)
	}, func(_ davBackupBundle, err error) {
		a.toast = "WebDAV 连接正常"
		if err != nil {
			a.toast = "连接失败：" + err.Error()
		}
	})
}

func (a *app) webdavUpload() {
	bundle, err := a.webdavBackupBundle(time.Now())
	if err != nil {
		a.backup.busy, a.toast = "", "上传失败："+err.Error()
		return
	}
	hasFQ := len(bundle.fqShelf) > 0 || len(bundle.fqSources) > 0
	a.webdavRun(func(ctx context.Context, d davClient) (davBackupBundle, error) {
		return davBackupBundle{}, d.uploadBundle(ctx, bundle)
	}, func(_ davBackupBundle, err error) {
		a.toast = onOff(hasFQ, "已上传设置与番茄数据备份到 WebDAV", "已上传设置备份到 WebDAV")
		if err != nil {
			a.toast = "上传失败：" + err.Error()
		}
	})
}

func (a *app) webdavRestore() {
	win := a.win
	includeFQ := !a.backup.dav.SyncFanqieOff
	detail := onOff(includeFQ,
		"登录信息、密钥、代理和这台电脑专属的设置不会变；番茄书架与自定义书源会按合并方式恢复，不会清空本地记录。",
		"登录信息、密钥、代理和这台电脑专属的设置不会变。")
	go func() {
		r, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:       win,
			Type:         mygo.MessageWarning,
			Message:      tl("用云端的备份替换现在的设置？"),
			Detail:       tl(detail),
			Buttons:      []string{"恢复", "取消"},
			CancelButton: 1,
		})
		a.post(func() {
			if err != nil || r.Button != 0 {
				a.backup.busy = ""
				return
			}
			a.webdavRun(func(ctx context.Context, d davClient) (davBackupBundle, error) {
				return d.downloadBundle(ctx, includeFQ)
			}, func(b davBackupBundle, err error) {
				var (
					bk    backupFile
					hasFQ bool
				)
				if err == nil {
					bk, hasFQ, err = a.restoreWebDAVBundle(b)
				}
				if err != nil {
					a.toast = "恢复失败：" + err.Error()
					return
				}
				if hasFQ {
					a.toast = "已从云端恢复设置并合并番茄数据" + restoredNote(bk)
				} else {
					a.toast = "已从云端恢复设置" + restoredNote(bk)
				}
			})
		})
	}()
}

// backupInlineRows renders the compact backup & WebDAV rows in 设置 → 通用 (#189).
func (a *app) backupInlineRows(c *ui.Context, row func(string, string, func()), disclosure func(string, string, string, string, bool, *bool, func())) {
	b := &a.backup
	button := func(key, label, doing string, run func()) {
		btn := ui.Button(c.Key(key), tl(onOff(b.busy == key, doing, label)))
		if b.busy != "" {
			btn.Disabled(true)
		} else if btn.Clicked() {
			b.busy = key
			run()
		}
	}
	input := func(key string, box *ui.Handle, text *string, placeholder, label string, password bool) {
		ui.Row(c.Key(key+"-wrap")).Width(220).Height(32).PaddingX(10).Radius(8).AlignItems(ui.Center).
			Background(pal.searchTint).Border(1, onOff(c.Focused(*box), pal.focusBorder, pal.searchBorder)).Children(func() {
			in := ui.TextInputBase(c.Key(key), text).Bind(box).Grow(1).Placeholder(tl(placeholder)).FontSize(12.5).Label(tl(label))
			if password {
				in.Password()
			}
		})
	}
	row("本地设置文件", "跨平台导出或导入配置（不含登录信息、密钥和代理）", func() {
		ui.Row(c).Gap(8).Children(func() {
			button("export", "导出", "导出中…", a.exportSettings)
			button("import", "导入", "导入中…", a.importSettings)
		})
	})
	davReady := strings.TrimSpace(b.dav.URL) != ""
	segs, _ := davDirSegments(b.dav.Dir)
	davPill := onOff(davReady, "已配置", "未配置")
	disclosure("webdav", "WebDAV 云同步", "通过坚果云等网盘在多台电脑间同步设置", davPill, davReady, &a.settingsDAVOpen, func() {
		row("地址", "网盘里的文件夹，如坚果云 https://dav.jianguoyun.com/dav/MyDouyin/", func() {
			input("davURL", &b.urlBox, &b.dav.URL, "https://...", "WebDAV 地址", false)
		})
		row("目录", "地址下的子文件夹，如 home、mydouyin/office，每台设备各存一份；留空就存在地址里", func() {
			input("davDir", &b.dirBox, &b.dav.Dir, "留空", "WebDAV 目录", false)
		})
		row("用户名", "", func() {
			input("davUser", &b.userBox, &b.dav.User, "用户名", "WebDAV 用户名", false)
		})
		row("密码", "坚果云填第三方应用密码；只存在这台电脑上，不进备份", func() {
			input("davPass", &b.passBox, &b.dav.Password, "密码", "WebDAV 密码", true)
		})
		syncFQ := !b.dav.SyncFanqieOff
		row("同步范围", "勾选后会附带同步 mydouyin-fanqie-shelf.json（合并恢复，不清空本地）与 mydouyin-fanqie-sources.json", func() {
			ui.Checkbox(c.Key("davSyncFQ"), &syncFQ, tl("包含番茄小说书架与自定义书源"))
			b.dav.SyncFanqieOff = !syncFQ
		})
		row("备份", strings.Join(append(segs, webdavBackupName), "/"), func() {
			ui.Row(c).Gap(8).Children(func() {
				button("davTest", "测试连接", "连接中…", a.webdavTest)
				button("davUpload", "上传备份", "上传中…", a.webdavUpload)
				button("davRestore", "从云端恢复", "恢复中…", a.webdavRestore)
			})
		})
	})
}
