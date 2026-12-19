package app

import (
	"context"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/fq"
	"douyin/internal/tvbox"
)

// fakeDAV is a WebDAV server with one account: folders and files in memory.
type fakeDAV struct {
	mu      sync.Mutex
	dirs    map[string]bool
	files   map[string][]byte
	methods []string
}

func (f *fakeDAV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, p, ok := r.BasicAuth(); !ok || u != "me" || p != "dav-pass" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.methods = append(f.methods, r.Method+" "+r.URL.Path)
	switch r.Method {
	case "PROPFIND":
		if !f.dirs[r.URL.Path] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
	case "MKCOL":
		if f.dirs[r.URL.Path] {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		f.dirs[r.URL.Path] = true
		w.WriteHeader(http.StatusCreated)
	case http.MethodPut:
		if !f.dirs[path.Dir(r.URL.Path)+"/"] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.files[r.URL.Path], _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet:
		b, ok := f.files[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write(b)
	case http.MethodDelete:
		delete(f.files, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func TestWebDAVBackupUsesCanonicalCollection(t *testing.T) {
	t.Parallel()
	dav := &fakeDAV{dirs: map[string]bool{"/dav/备份/": true}, files: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/alias/" {
			http.Redirect(w, r, "/dav/%E5%A4%87%E4%BB%BD/", http.StatusMovedPermanently)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/alias/") {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/dav/备份/" && r.Method == http.MethodGet {
			io.WriteString(w, "<html>Folder index</html>")
			return
		}
		if r.Method == http.MethodPut && r.URL.RawQuery == "" {
			http.Redirect(w, r, r.URL.EscapedPath()+"?write=1", http.StatusFound)
			return
		}
		dav.ServeHTTP(w, r)
	}))
	defer srv.Close()
	d := davClient{cfg: webdavConfig{URL: srv.URL + "/alias", User: "me", Password: "dav-pass"}, http: srv.Client()}
	data := []byte(`{"settings":{}}`)
	if err := d.upload(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	got, err := d.download(t.Context())
	if err != nil || string(got) != string(data) {
		t.Fatalf("restore from the canonical folder: %q, %v", got, err)
	}
}

func TestWebDAVConnectionRejectsOrdinaryWebPage(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<html>Web login</html>")
	}))
	defer srv.Close()
	a := settingsApp(t, "{}")
	a.posted = make(chan func(), 1)
	a.backup.dav.URL = srv.URL
	a.webdavTest()
	drain(t, a, func() bool { return a.toast != "" })
	if !strings.Contains(a.toast, "请填写网盘的 WebDAV 文件夹地址") {
		t.Fatalf("ordinary website was reported as WebDAV: %s", a.toast)
	}
}

// jianguoyunRoot answers as 坚果云 does: its account root /dav/ lists, but a
// file put there is 404 ObjectNotFound; only folders go in it (#214).
func jianguoyunRoot(dav *fakeDAV) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && path.Dir(r.URL.Path) == "/dav" {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `<d:error xmlns:d="DAV:" xmlns:s="http://ns.jianguoyun.com"><s:exception>ObjectNotFound</s:exception></d:error>`)
			return
		}
		dav.ServeHTTP(w, r)
	})
}

// 坚果云's own address, its account root, backs up into a folder of it.
func TestWebDAVJianguoyunRootBacksUpIntoAFolder(t *testing.T) {
	t.Parallel()
	dav := &fakeDAV{dirs: map[string]bool{"/dav/": true}, files: map[string][]byte{}}
	srv := httptest.NewServer(jianguoyunRoot(dav))
	defer srv.Close()
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	d := davClient{cfg: webdavConfig{URL: "http://dav.jianguoyun.com/dav/", User: "me", Password: "dav-pass"}, http: &http.Client{Transport: tr}}
	if err := d.dav().Check(t.Context()); err != nil {
		t.Fatalf("测试连接: %v", err)
	}
	data := []byte(`{"settings":{}}`)
	if err := d.upload(t.Context(), data); err != nil {
		t.Fatalf("上传: %v", err)
	}
	got, err := d.download(t.Context())
	if err != nil || string(got) != string(data) {
		t.Fatalf("恢复: %q, %v", got, err)
	}
	dav.mu.Lock()
	defer dav.mu.Unlock()
	if _, ok := dav.files["/dav/MyDouyin/"+webdavBackupName]; !ok || len(dav.files) != 1 {
		t.Fatalf("files on the server: %v", slices.Collect(maps.Keys(dav.files)))
	}
}

// Each device can back up into its own folder under the address, typed
// loosely; the levels missing are made one by one (#292).
func TestWebDAVBackupIntoACustomFolder(t *testing.T) {
	t.Parallel()
	dav := &fakeDAV{dirs: map[string]bool{"/dav/": true}, files: map[string][]byte{}}
	srv := httptest.NewServer(jianguoyunRoot(dav))
	defer srv.Close()
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	client := &http.Client{Transport: tr}
	cfg := webdavConfig{URL: "http://dav.jianguoyun.com/dav/", User: "me", Password: "dav-pass"}
	for dir, want := range map[string]string{
		` /mydouyin//home/ `: "/dav/mydouyin/home/",
		`mydouyin\win64`:     "/dav/mydouyin/win64/",
		"./小米 平板":            "/dav/小米 平板/",
	} {
		cfg.Dir = dir
		d := davClient{cfg: cfg, http: client}
		data := []byte(`{"settings":{"dir":"` + want + `"}}`)
		if err := d.upload(t.Context(), data); err != nil {
			t.Fatalf("上传到 %q: %v", dir, err)
		}
		got, err := d.download(t.Context())
		if err != nil || string(got) != string(data) {
			t.Fatalf("从 %q 恢复: %q, %v", dir, got, err)
		}
		dav.mu.Lock()
		_, ok := dav.files[want+webdavBackupName]
		dav.mu.Unlock()
		if !ok {
			t.Fatalf("%q did not back up into %s: %v", dir, want, slices.Collect(maps.Keys(dav.files)))
		}
	}
	dav.mu.Lock()
	defer dav.mu.Unlock()
	if !slices.Contains(dav.methods, "MKCOL /dav/mydouyin/") || !dav.dirs["/dav/mydouyin/home/"] || dav.dirs["/dav/MyDouyin/"] {
		t.Fatalf("folders made: %v", dav.methods)
	}

	cfg.Dir = "mydouyin/../../etc"
	if err := (davClient{cfg: cfg, http: client}).upload(t.Context(), []byte("{}")); err == nil || !strings.Contains(err.Error(), "..") {
		t.Fatalf("a folder climbing out of the address: %v", err)
	}
}

// 测试连接 writes, so a folder that takes no file fails the test, not the
// upload after it.
func TestWebDAVConnectionTestFindsAReadOnlyFolder(t *testing.T) {
	t.Parallel()
	dav := &fakeDAV{dirs: map[string]bool{"/dav/": true}, files: map[string][]byte{}}
	srv := httptest.NewServer(jianguoyunRoot(dav))
	defer srv.Close()
	a := settingsApp(t, "{}")
	a.posted = make(chan func(), 1)
	a.backup.dav = webdavConfig{URL: srv.URL + "/dav/", User: "me", Password: "dav-pass"}
	a.webdavTest()
	drain(t, a, func() bool { return a.toast != "" })
	if !strings.Contains(a.toast, "放不进文件") {
		t.Fatalf("a folder that takes no file passed the test: %s", a.toast)
	}
}

func settingsApp(t *testing.T, json string) *app {
	t.Helper()
	file := filepath.Join(t.TempDir(), "Douyin", "settings.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	return a
}

// One computer uploads its settings to a WebDAV folder it makes; another
// restores them, but keeps its own secrets, proxy and machine settings, and
// neither the backup nor settings.json carries the WebDAV password (#189).
func TestSettingsBackupThroughWebDAV(t *testing.T) {
	t.Parallel()
	dav := &fakeDAV{dirs: map[string]bool{"/dav/": true}, files: map[string][]byte{}}
	srv := httptest.NewServer(dav)
	defer srv.Close()
	ctx := context.Background()

	from := settingsApp(t, `{"autoNext":true,"danmaku":false,"danmakuBlock":["剧透"],"volume":0.5,
		"hgSignerToken":"from-token","proxyUrl":"http://127.0.0.1:7890","companion":true,
		"extPlayer":"custom","extPlayerPath":"/Users/from/mpv","extPlayerArgs":"--fs",
		"aiSub":{"baseUrl":"https://asr.example","apiKey":"sk-from","model":"whisper"}}`)
	from.backup.dav = webdavConfig{URL: srv.URL + "/dav/MyDouyin", User: "me", Password: "dav-pass"}
	if err := from.saveWebDAV(); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(webdavFile(from.settingsFile)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("webdav.json: %v, mode %v", err, st.Mode())
	}
	d := davClient{cfg: from.backup.dav, http: srv.Client()}
	if _, err := d.download(ctx); err == nil || !strings.Contains(err.Error(), "云端还没有备份") {
		t.Fatalf("download before any upload: %v", err)
	}
	data, err := from.settingsBackupJSON(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.upload(ctx, data); err != nil {
		t.Fatal(err)
	}
	dav.mu.Lock()
	made := slices.Contains(dav.methods, "MKCOL /dav/MyDouyin/")
	uploaded := string(dav.files["/dav/MyDouyin/"+webdavBackupName])
	dav.mu.Unlock()
	if !made || uploaded == "" {
		t.Fatalf("the folder was not made or the backup not put: %v", dav.methods)
	}
	saved, _ := os.ReadFile(from.settingsFile)
	for _, secret := range []string{"from-token", "sk-from", "127.0.0.1:7890", "dav-pass", "/Users/from/mpv"} {
		if strings.Contains(uploaded, secret) {
			t.Fatalf("the backup carries %q:\n%s", secret, uploaded)
		}
		if secret == "dav-pass" && strings.Contains(string(saved), secret) {
			t.Fatal("settings.json carries the WebDAV password")
		}
	}

	to := settingsApp(t, `{"autoNext":false,"danmaku":true,"volume":1,"hgSignerToken":"to-token",
		"proxyUrl":"socks5://10.0.0.1:1080","extPlayerPath":"D:\\mpv\\mpv.exe","aiSub":{"apiKey":"sk-to"}}`)
	got, err := davClient{cfg: from.backup.dav, http: srv.Client()}.download(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := to.restoreSettings(got); err != nil {
		t.Fatal(err)
	}
	again := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	again.loadSettings(to.settingsFile) // as after a restart
	for _, b := range []*app{to, again} {
		s := b.current()
		if !s.AutoNext || s.Danmaku || s.Volume != 0.5 || !slices.Equal(s.DanmakuBlock, []string{"剧透"}) {
			t.Fatalf("restored settings: %+v", s)
		}
		if s.HGSignerToken != "to-token" || s.ProxyURL != "socks5://10.0.0.1:1080" || s.Companion {
			t.Fatalf("this computer's own settings changed: token=%q proxy=%q companion=%v", s.HGSignerToken, s.ProxyURL, s.Companion)
		}
		// 外部播放器 (#201): which and its options come along; where it is on
		// disk is this computer's.
		if s.ExtPlayer != "custom" || s.ExtPlayerArgs != "--fs" || s.ExtPlayerPath != `D:\mpv\mpv.exe` {
			t.Fatalf("外部播放器: %q %q at %q", s.ExtPlayer, s.ExtPlayerArgs, s.ExtPlayerPath)
		}
		if s.AISub == nil || s.AISub.BaseURL != "https://asr.example" || s.AISub.Model != "whisper" || s.AISub.APIKey != "sk-to" {
			t.Fatalf("AI 字幕: %+v", s.AISub)
		}
	}

	wrong := davClient{cfg: webdavConfig{URL: srv.URL + "/dav/MyDouyin/", User: "me", Password: "nope"}, http: srv.Client()}
	if err := wrong.upload(ctx, data); err == nil || !strings.Contains(err.Error(), "用户名或密码不对") {
		t.Fatalf("wrong password: %v", err)
	}
}

// A restore refuses what is not a backup, a damaged one and a newer format,
// and leaves the settings as they were; a setting the backup is older than
// starts at its default.
func TestSettingsRestoreRefusesAndFillsDefaults(t *testing.T) {
	t.Parallel()
	a := settingsApp(t, `{"autoNext":true,"volume":0.3}`)
	before, _ := os.ReadFile(a.settingsFile)
	for name, b := range map[string]string{
		"not json":   `{"format":"mydouyin-settings",`,
		"other json": `{"autoNext":false}`,
		"damaged":    `{"format":"mydouyin-settings","version":1,"settings":"oops"}`,
		"newer":      `{"format":"mydouyin-settings","version":2,"settings":{"autoNext":false}}`,
	} {
		if _, err := a.restoreSettings([]byte(b)); err == nil {
			t.Fatalf("%s: restored", name)
		}
		if now, _ := os.ReadFile(a.settingsFile); string(now) != string(before) || !a.autoNext {
			t.Fatalf("%s: the settings changed", name)
		}
	}

	if _, err := a.restoreSettings([]byte(`{"format":"mydouyin-settings","version":1,"settings":{"autoNext":false}}`)); err != nil {
		t.Fatal(err)
	}
	if s := a.current(); s.AutoNext || s.Volume != 1 || !s.Danmaku || s.HGNextSeason != nil {
		t.Fatalf("an older backup's missing settings: %+v", s)
	}
}

func TestWebDAVFanqieBackupRestoreMergeAnd404Compat(t *testing.T) {
	t.Parallel()
	dav := &fakeDAV{dirs: map[string]bool{"/dav/": true}, files: map[string][]byte{}}
	srv := httptest.NewServer(dav)
	defer srv.Close()
	ctx := context.Background()

	// 1. Machine without MyFanqie files uploads only settings and never initializes ensureFQ.
	plain := settingsApp(t, `{"autoNext":true}`)
	initCalls := 0
	plain.newFQService = func(cfg fq.Config) (*fq.Service, error) {
		initCalls++
		return newOfflineFQService(cfg)
	}
	plain.backup.dav = webdavConfig{URL: srv.URL + "/dav/MyDouyin", User: "me", Password: "dav-pass"}
	d := davClient{cfg: plain.backup.dav, http: srv.Client()}

	plainBundle, err := plain.webdavBackupBundle(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(plainBundle.fqShelf) != 0 || len(plainBundle.fqSources) != 0 || plain.fq != nil || initCalls != 0 {
		t.Fatalf("expected no MyFanqie payloads or ensureFQ call: shelf=%d sources=%d fq=%v calls=%d",
			len(plainBundle.fqShelf), len(plainBundle.fqSources), plain.fq != nil, initCalls)
	}
	if err := d.uploadBundle(ctx, plainBundle); err != nil {
		t.Fatal(err)
	}
	dav.mu.Lock()
	if len(dav.files) != 1 {
		t.Fatalf("expected only settings file uploaded, got %v", slices.Collect(maps.Keys(dav.files)))
	}
	dav.mu.Unlock()

	// 2. Older settings-only backup (404 on sibling files) restores cleanly with sync enabled.
	compat := settingsApp(t, `{"autoNext":false}`)
	compat.newFQService = func(cfg fq.Config) (*fq.Service, error) {
		t.Fatal("restore must not call ensureFQ passively")
		return nil, nil
	}
	gotOld, err := d.downloadBundle(ctx, true)
	if err != nil {
		t.Fatalf("download old settings-only backup: %v", err)
	}
	if len(gotOld.fqShelf) != 0 || len(gotOld.fqSources) != 0 {
		t.Fatalf("expected nil siblings on 404, got shelf=%d sources=%d", len(gotOld.fqShelf), len(gotOld.fqSources))
	}
	if _, hasFQ, err := compat.restoreWebDAVBundle(gotOld); err != nil || hasFQ || !compat.autoNext {
		t.Fatalf("restore old backup: hasFQ=%v autoNext=%v err=%v", hasFQ, compat.autoNext, err)
	}

	// 3. Machine with fanqie-shelf.json and fanqie-sources.json on disk uploads siblings without ensureFQ.
	tOld := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tNew := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	from := settingsApp(t, `{"autoNext":true,"volume":0.6}`)
	from.newFQService = func(cfg fq.Config) (*fq.Service, error) {
		t.Fatal("upload must not call ensureFQ passively")
		return nil, nil
	}
	from.backup.dav = plain.backup.dav
	fromStore, err := fq.NewStore(from.fqDir(), func() time.Time { return tNew })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fromStore.AddToShelf(fq.ShelfItem{BookID: "1001", Title: "云端书A", LastItemID: "ch20", LastOrder: 20, LastReadAt: tNew}); err != nil {
		t.Fatal(err)
	}
	if _, err := fromStore.AddBookmark(fq.Bookmark{ID: "bm_cloud", BookID: "1001", ItemID: "ch20", ParagraphIndex: 3, Snippet: "云端书签"}); err != nil {
		t.Fatal(err)
	}
	fromSources, err := fq.NewSourceStore(from.fqDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := fromSources.Upsert(fq.BookSource{ID: "src_cloud", Name: "云端源", BaseURL: "https://cloud.example.com", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	// Opt-out checkbox skips sibling files.
	from.backup.dav.SyncFanqieOff = true
	offBundle, err := from.webdavBackupBundle(tNew)
	if err != nil {
		t.Fatal(err)
	}
	if len(offBundle.fqShelf) != 0 || len(offBundle.fqSources) != 0 {
		t.Fatalf("SyncFanqieOff should omit sibling payloads")
	}

	from.backup.dav.SyncFanqieOff = false
	fullBundle, err := from.webdavBackupBundle(tNew)
	if err != nil {
		t.Fatal(err)
	}
	if len(fullBundle.fqShelf) == 0 || len(fullBundle.fqSources) == 0 || from.fq != nil {
		t.Fatalf("expected both sibling payloads without ensureFQ: shelf=%d sources=%d fq=%v",
			len(fullBundle.fqShelf), len(fullBundle.fqSources), from.fq != nil)
	}
	if err := d.uploadBundle(ctx, fullBundle); err != nil {
		t.Fatal(err)
	}
	dav.mu.Lock()
	for _, name := range []string{webdavBackupName, webdavFQShelfName, webdavFQSourcesName} {
		if _, ok := dav.files["/dav/MyDouyin/"+name]; !ok {
			t.Fatalf("missing uploaded file %s: %v", name, slices.Collect(maps.Keys(dav.files)))
		}
	}
	dav.mu.Unlock()

	// 4. Restore merges with existing local books, bookmarks, and sources (never wipes), keeping a.fq nil.
	to := settingsApp(t, `{"autoNext":false,"volume":1}`)
	to.newFQService = func(cfg fq.Config) (*fq.Service, error) {
		t.Fatal("restore must not call ensureFQ passively")
		return nil, nil
	}
	toStore, err := fq.NewStore(to.fqDir(), func() time.Time { return tOld })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := toStore.AddToShelf(fq.ShelfItem{BookID: "1001", Title: "云端书A", LastItemID: "ch5", LastOrder: 5, LastReadAt: tOld}); err != nil {
		t.Fatal(err)
	}
	if _, err := toStore.AddToShelf(fq.ShelfItem{BookID: "2002", Title: "本地书B"}); err != nil {
		t.Fatal(err)
	}
	if _, err := toStore.AddBookmark(fq.Bookmark{ID: "bm_local", BookID: "2002", ItemID: "ch1", ParagraphIndex: 1, Snippet: "本地书签"}); err != nil {
		t.Fatal(err)
	}
	toSources, err := fq.NewSourceStore(to.fqDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := toSources.Upsert(fq.BookSource{ID: "src_local", Name: "本地源", BaseURL: "https://local.example.com", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	dl, err := d.downloadBundle(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasFQ, err := to.restoreWebDAVBundle(dl); err != nil || !hasFQ || to.fq != nil {
		t.Fatalf("restore merge: hasFQ=%v fq=%v err=%v", hasFQ, to.fq != nil, err)
	}
	reloadedStore, err := fq.NewStore(to.fqDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if itA, ok := reloadedStore.GetShelfItem("", "1001"); !ok || itA.LastItemID != "ch20" {
		t.Fatalf("book 1001 should advance to newer cloud progress: ok=%v got=%+v", ok, itA)
	}
	if _, ok := reloadedStore.GetShelfItem("", "2002"); !ok {
		t.Fatal("existing local book 2002 was wiped during restore")
	}
	if bms := reloadedStore.ListBookmarks("", ""); len(bms) != 2 {
		t.Fatalf("expected 2 merged bookmarks, got %+v", bms)
	}
	reloadedSources, err := fq.NewSourceStore(to.fqDir())
	if err != nil {
		t.Fatal(err)
	}
	if srcs := reloadedSources.List(); len(srcs) != 2 {
		t.Fatalf("expected 2 merged sources, got %+v", srcs)
	}

	// 5. When a.fq is already initialized, restore updates svc and reloads local UI slices.
	live := settingsApp(t, `{"autoNext":false}`)
	live.newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.DisableOHG = true
		cfg.DisableAppChannel = true
		return fq.NewService(cfg)
	}
	f := live.ensureFQ()
	t.Cleanup(func() { _ = f.svc.Close() })
	if _, err := f.svc.AddToShelf(fq.ShelfItem{BookID: "3003", Title: "在线本地书"}); err != nil {
		t.Fatal(err)
	}
	f.reloadLocal()
	if _, hasFQ, err := live.restoreWebDAVBundle(dl); err != nil || !hasFQ {
		t.Fatalf("live restore: hasFQ=%v err=%v", hasFQ, err)
	}
	if len(f.shelf) != 2 || len(f.sources) != 1 || f.sources[0].ID != "src_cloud" {
		t.Fatalf("live reloadLocal mismatch: shelf=%+v sources=%+v", f.shelf, f.sources)
	}
}

func TestWebDAVTVBoxStateBackupAndRestore(t *testing.T) {
	t.Parallel()
	dav := &fakeDAV{dirs: map[string]bool{"/dav/": true}, files: map[string][]byte{}}
	srv := httptest.NewServer(dav)
	defer srv.Close()
	ctx := context.Background()

	from := settingsApp(t, `{"autoNext":true}`)
	from.backup.dav = webdavConfig{URL: srv.URL + "/dav/MyDouyin", User: "me", Password: "dav-pass"}
	fromStore := tvbox.NewStore(from.tvDir())
	subCloud, _, err := fromStore.AddSubscriptionWithUA("云端影视源", "https://cloud.example/tvbox.json", "CloudUA/1.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fromStore.SetCompanionConfig("/opt/from-engine", "/opt/from-java", "http://127.0.0.1:18080"); err != nil {
		t.Fatal(err)
	}
	if _, err := fromStore.SetTMDBKey("secret-tmdb-key"); err != nil {
		t.Fatal(err)
	}

	bundle, err := from.webdavBackupBundle(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.tvboxState) == 0 {
		t.Fatal("expected mydouyin-tvbox-state.json payload in WebDAV bundle")
	}
	for _, secret := range []string{"/opt/from-engine", "/opt/from-java", "secret-tmdb-key"} {
		if strings.Contains(string(bundle.tvboxState), secret) {
			t.Fatalf("tvbox-state backup leaked machine-local/secret value %q:\n%s", secret, bundle.tvboxState)
		}
	}

	d := davClient{cfg: from.backup.dav, http: srv.Client()}
	if err := d.uploadBundle(ctx, bundle); err != nil {
		t.Fatal(err)
	}
	dav.mu.Lock()
	_, uploaded := dav.files["/dav/MyDouyin/"+webdavTVBoxStateName]
	dav.mu.Unlock()
	if !uploaded {
		t.Fatalf("WebDAV server missing %s", webdavTVBoxStateName)
	}

	to := settingsApp(t, `{"autoNext":false}`)
	toStore := tvbox.NewStore(to.tvDir())
	if _, _, err := toStore.AddSubscription("本地影视源", "https://local.example/tvbox.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := toStore.SetCompanionConfig("/local/engine", "/local/java", "http://127.0.0.1:19090"); err != nil {
		t.Fatal(err)
	}
	if _, err := toStore.SetTMDBKey("local-tmdb-key"); err != nil {
		t.Fatal(err)
	}

	dl, err := d.downloadBundle(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(dl.tvboxState) == 0 {
		t.Fatal("downloadBundle missing tvboxState")
	}
	if _, hasExtras, err := to.restoreWebDAVBundle(dl); err != nil || !hasExtras {
		t.Fatalf("restoreWebDAVBundle: hasExtras=%v err=%v", hasExtras, err)
	}
	got := tvbox.NewStore(to.tvDir()).LoadState()
	if len(got.Subscriptions) != 2 {
		t.Fatalf("expected 2 merged TVBox subscriptions, got %+v", got.Subscriptions)
	}
	if got.ActiveSubID != subCloud.ID {
		t.Fatalf("activeSubId = %q, want cloud active %q", got.ActiveSubID, subCloud.ID)
	}
	if got.CompanionDir != "/local/engine" || got.CompanionJavaPath != "/local/java" || got.CompanionURL != "http://127.0.0.1:19090" || got.TMDBKey != "local-tmdb-key" {
		t.Fatalf("local TVBox machine config clobbered on WebDAV restore: %+v", got)
	}
}
