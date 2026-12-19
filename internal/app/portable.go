package app

import (
	"encoding/json"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	portableFlagFileName    = "portable.flag"
	portableDataDirName     = "data"
	portableMigrateFileName = ".portable-migrate.json"
	devProfileDirName       = "Douyin-dev"
)

type portableMigrateManifest struct {
	ConfigDir   string `json:"configDir,omitempty"`
	UserDataDir string `json:"userDataDir,omitempty"`
	WebViewDir  string `json:"webviewDir,omitempty"`
}

type portablePaths struct {
	active     bool
	anchorDir  string
	flagPath   string
	dataDir    string
	configRoot string
	cacheRoot  string
	webviewDir string
}

type devProfilePaths struct {
	active     bool
	configRoot string
	cacheRoot  string
	userData   string
	logsDir    string
	webviewDir string
}

var (
	portableState          atomic.Pointer[portablePaths]
	devProfileState        atomic.Pointer[devProfilePaths]
	portableExecutablePath = os.Executable
	portableSetMygoPath    = func(name mygo.PathName, path string) {
		mygo.App.SetPath(name, path)
	}
	portableGetMygoPath = func(name mygo.PathName) (string, error) {
		return mygo.App.Path(name)
	}
	portableOpenPath = func(path string) error {
		return mygo.Shell.OpenPath(path)
	}
	devBuildIsDev   = mygo.IsDev
	devBuildVersion = func() string {
		return mygo.App.Version()
	}
)

// portableAnchorDir resolves the directory next to the executable (or next to
// the .app bundle on macOS) where portable.flag and data/ live (#479).
func portableAnchorDir(exePath string) string {
	if exePath == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil && resolved != "" {
		exePath = resolved
	}
	dir := filepath.Clean(filepath.Dir(exePath))
	// On macOS, an app bundle runs from <parent>/MyDouyin.app/Contents/MacOS/MyDouyin.
	// Place portable.flag & data beside MyDouyin.app rather than inside the signed bundle.
	norm := strings.ReplaceAll(dir, `\`, "/")
	if strings.HasSuffix(norm, ".app/Contents/MacOS") {
		appBundle := filepath.Dir(filepath.Dir(dir))
		return filepath.Clean(filepath.Dir(appBundle))
	}
	return dir
}

// isReadOnlyInstallDir reports whether dir is a system-managed read-only
// installation directory where portable data must not be created (#479).
func isReadOnlyInstallDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return true
	}
	norm := strings.ToLower(strings.TrimRight(strings.ReplaceAll(filepath.Clean(dir), `\`, "/"), "/"))
	if norm == "" || norm == "/" {
		return true
	}
	prefixes := []string{
		"/applications",
		"/system",
		"/usr",
		"/library",
		"c:/program files",
		"c:/program files (x86)",
		"c:/windows",
	}
	for _, envKey := range []string{"ProgramFiles", "ProgramFiles(x86)", "SystemRoot"} {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			p := strings.ToLower(strings.TrimRight(strings.ReplaceAll(filepath.Clean(v), `\`, "/"), "/"))
			if p != "" {
				prefixes = append(prefixes, p)
			}
		}
	}
	for _, p := range prefixes {
		if norm == p || strings.HasPrefix(norm, p+"/") {
			return true
		}
	}
	return false
}

func portableDirWritable(dir string) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".mydouyin-portable-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// initPortablePaths runs at the very start of app.Run() before any config,
// cache, logger, or WebView initialization (#479). When portable.flag exists
// beside the executable in a writable non-system directory, all app config,
// cache, mygo paths, and Windows WebView2 data are redirected into <dir>/data.
func initPortablePaths() portablePaths {
	exe, err := portableExecutablePath()
	if err != nil || strings.TrimSpace(exe) == "" {
		st := portablePaths{}
		portableState.Store(&st)
		return st
	}
	anchor := portableAnchorDir(exe)
	st := portablePaths{
		anchorDir: anchor,
		flagPath:  filepath.Join(anchor, portableFlagFileName),
		dataDir:   filepath.Join(anchor, portableDataDirName),
	}
	if isReadOnlyInstallDir(anchor) || !onDiskFile(st.flagPath) {
		portableState.Store(&st)
		return st
	}
	if !portableDirWritable(st.dataDir) {
		log.Printf("portable: %s is not writable; falling back to default paths", st.dataDir)
		portableState.Store(&st)
		return st
	}

	st.active = true
	st.configRoot = filepath.Join(st.dataDir, "config")
	st.cacheRoot = filepath.Join(st.dataDir, "cache")
	userData := filepath.Join(st.dataDir, "userdata")
	logsDir := filepath.Join(st.dataDir, "logs")
	st.webviewDir = redirectedWebViewDir(st.cacheRoot)

	copyPortableWebViewDir(filepath.Join(st.dataDir, "WebView2"), st.webviewDir)
	runPendingPortableMigration(st, userData)

	applyRedirectedPaths(st.configRoot, st.cacheRoot, userData, logsDir)

	portableState.Store(&st)
	return st
}

// Match mygo's default WebView2 folder under the redirected LOCALAPPDATA.
func redirectedWebViewDir(cacheRoot string) string {
	name := strings.TrimSpace(mygo.App.Name())
	if name == "" {
		name = "MyDouyin"
	}
	name = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	return filepath.Join(cacheRoot, name, "WebView2")
}

func applyRedirectedPaths(configRoot, cacheRoot, userData, logsDir string) {
	for _, d := range []string{
		filepath.Join(configRoot, "Douyin"),
		filepath.Join(cacheRoot, "Douyin"),
		userData,
		logsDir,
	} {
		_ = os.MkdirAll(d, 0o755)
	}

	portableSetMygoPath(mygo.PathUserData, userData)
	portableSetMygoPath(mygo.PathCache, cacheRoot)
	portableSetMygoPath(mygo.PathLogs, logsDir)

	switch runtime.GOOS {
	case "windows":
		_ = os.Setenv("AppData", configRoot)
		_ = os.Setenv("LocalAppData", cacheRoot)
	case "linux":
		_ = os.Setenv("XDG_CONFIG_HOME", configRoot)
		_ = os.Setenv("XDG_CACHE_HOME", cacheRoot)
	}
	// A global folder overrides both the default and proxied WebView2 stores.
	_ = os.Unsetenv("WEBVIEW2_USER_DATA_FOLDER")
}

// isDevBuild reports whether the current binary is a debug/development build
// rather than a packaged production release (#504).
func isDevBuild() bool {
	if strings.TrimSpace(os.Getenv("MYGO_DEV")) != "" {
		return true
	}
	v := strings.TrimSpace(devBuildVersion())
	if v == "" || strings.Contains(strings.ToLower(v), "-dev") {
		return true
	}
	return devBuildIsDev()
}

// initDevProfilePaths isolates debug/development builds into their own profile
// directory (Douyin-dev) so running a debug build never modifies or resets the
// installed release build's configuration (#504).
func initDevProfilePaths() devProfilePaths {
	if cur := devProfileState.Load(); cur != nil && cur.active {
		return *cur
	}
	baseConfig, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(baseConfig) == "" {
		st := devProfilePaths{}
		devProfileState.Store(&st)
		return st
	}
	configRoot := filepath.Clean(baseConfig)
	if filepath.Base(configRoot) != devProfileDirName {
		configRoot = filepath.Join(configRoot, devProfileDirName)
	}
	var cacheRoot string
	if baseCache, err := os.UserCacheDir(); err == nil && strings.TrimSpace(baseCache) != "" {
		cacheRoot = filepath.Clean(baseCache)
		if filepath.Base(cacheRoot) != devProfileDirName {
			cacheRoot = filepath.Join(cacheRoot, devProfileDirName)
		}
	} else {
		cacheRoot = filepath.Join(configRoot, "cache")
	}
	st := devProfilePaths{
		active:     true,
		configRoot: configRoot,
		cacheRoot:  cacheRoot,
		userData:   filepath.Join(configRoot, "userdata"),
		logsDir:    filepath.Join(configRoot, "logs"),
		webviewDir: redirectedWebViewDir(cacheRoot),
	}
	copyPortableWebViewDir(filepath.Join(cacheRoot, "WebView2"), st.webviewDir)
	applyRedirectedPaths(st.configRoot, st.cacheRoot, st.userData, st.logsDir)
	devProfileState.Store(&st)
	return st
}

// stripTrailingDirSegment removes a trailing directory component matching seg
// (case-insensitively, for Windows paths) and returns its parent directory.
func stripTrailingDirSegment(p, seg string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" || seg == "" {
		return "", false
	}
	cleaned := filepath.Clean(p)
	if !strings.EqualFold(filepath.Base(cleaned), seg) {
		return "", false
	}
	parent := filepath.Dir(cleaned)
	if parent == "" || parent == "." || parent == cleaned {
		return "", false
	}
	return parent, true
}

func pathHasDirSegment(p, seg string) bool {
	p = strings.TrimSpace(p)
	if p == "" || seg == "" {
		return false
	}
	norm := strings.ReplaceAll(filepath.Clean(p), `\`, "/")
	for _, part := range strings.Split(norm, "/") {
		if strings.EqualFold(part, seg) {
			return true
		}
	}
	return false
}

// sanitizeInheritedDevProfileEnv strips dev-profile environment redirections
// (AppData/LocalAppData/XDG_*/WEBVIEW2_USER_DATA_FOLDER pointing into
// Douyin-dev) that a packaged release binary may inherit when launched from or
// upgraded after a debug/dev build session (#504).
func sanitizeInheritedDevProfileEnv() {
	for _, key := range []string{"AppData", "LocalAppData", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		if parent, ok := stripTrailingDirSegment(os.Getenv(key), devProfileDirName); ok {
			_ = os.Setenv(key, parent)
		}
	}
	if pathHasDirSegment(os.Getenv("WEBVIEW2_USER_DATA_FOLDER"), devProfileDirName) {
		_ = os.Unsetenv("WEBVIEW2_USER_DATA_FOLDER")
	}
}

func runtimeProfileMode() string {
	if portableConfigRoot() != "" {
		return "portable"
	}
	if devProfileConfigRoot() != "" {
		return "dev"
	}
	return "default"
}

// initRuntimePaths resolves portable mode first and falls back to dev profile
// isolation for debug/dev builds (#479, #504).
// InitRuntimePaths picks the profile (portable, Douyin-dev or the release
// one) and points the process at it. main runs it before the CLI, so a dev
// build's plugin install lands where its window reads plugins (#504); Run
// runs it again, which keeps what is set.
func InitRuntimePaths() { initRuntimePaths() }

func initRuntimePaths() {
	if st := initPortablePaths(); st.active {
		devProfileState.Store(nil)
		return
	}
	if isDevBuild() {
		initDevProfilePaths()
		return
	}
	devProfileState.Store(nil)
	sanitizeInheritedDevProfileEnv()
}

func currentPortablePaths() portablePaths {
	if p := portableState.Load(); p != nil {
		return *p
	}
	exe, err := portableExecutablePath()
	if err != nil || strings.TrimSpace(exe) == "" {
		return portablePaths{}
	}
	anchor := portableAnchorDir(exe)
	return portablePaths{
		anchorDir: anchor,
		flagPath:  filepath.Join(anchor, portableFlagFileName),
		dataDir:   filepath.Join(anchor, portableDataDirName),
	}
}

func portableConfigRoot() string {
	if p := portableState.Load(); p != nil && p.active {
		return p.configRoot
	}
	return ""
}

func portableCacheRoot() string {
	if p := portableState.Load(); p != nil && p.active {
		return p.cacheRoot
	}
	return ""
}

func devProfileConfigRoot() string {
	if p := devProfileState.Load(); p != nil && p.active {
		return p.configRoot
	}
	return ""
}

func devProfileCacheRoot() string {
	if p := devProfileState.Load(); p != nil && p.active {
		return p.cacheRoot
	}
	return ""
}

func activeConfigRoot() string {
	if dir := portableConfigRoot(); dir != "" {
		return dir
	}
	return devProfileConfigRoot()
}

func activeCacheRoot() string {
	if dir := portableCacheRoot(); dir != "" {
		return dir
	}
	return devProfileCacheRoot()
}

func appUserConfigDir() (string, error) {
	if dir := activeConfigRoot(); dir != "" {
		return dir, nil
	}
	return os.UserConfigDir()
}

func appUserCacheDir() (string, error) {
	if dir := activeCacheRoot(); dir != "" {
		return dir, nil
	}
	return os.UserCacheDir()
}

// electronConfigExcludeDirs lists top-level Electron/Chromium directories that
// may coexist inside %AppData%\douyin on Windows when ByteDance's official
// Douyin desktop client is installed (#520).
var electronConfigExcludeDirs = map[string]struct{}{
	"code cache":        {},
	"gpucache":          {},
	"dawncache":         {},
	"dawngraphitecache": {},
	"dawnwebgpucache":   {},
	"shadercache":       {},
	"grshadercache":     {},
	"crashpad":          {},
	"browsermetrics":    {},
	"local storage":     {},
	"session storage":   {},
	"indexeddb":         {},
	"service worker":    {},
	"network":           {},
	"blob_storage":      {},
	"videodecodestats":  {},
	"dictionaries":      {},
	"widevinecdm":       {},
	"partitions":        {},
}

func isDir(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func envAny(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func resolveWithAncestors(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != "" {
		return resolved
	}
	var tail []string
	cur := p
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil && resolved != "" {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved
		}
	}
}

func normalizeComparePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(resolveWithAncestors(p))
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		p = strings.ToLower(p)
	}
	return p
}

func sameOrOverlappingPath(a, b string) bool {
	na := normalizeComparePath(a)
	nb := normalizeComparePath(b)
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	sep := string(os.PathSeparator)
	return strings.HasPrefix(na, nb+sep) || strings.HasPrefix(nb, na+sep)
}

func isPortableTempName(name string) bool {
	return name == portableMigrateFileName ||
		strings.HasPrefix(name, ".portable-copy-") ||
		strings.HasPrefix(name, ".portable-tmp-")
}

func skipConfigEntry(rel, _ string, isDir bool) bool {
	slash := filepath.ToSlash(rel)
	top, _, hasSlash := strings.Cut(slash, "/")
	if isDir && !hasSlash {
		_, excluded := electronConfigExcludeDirs[strings.ToLower(top)]
		return excluded
	}
	if !isDir {
		base := filepath.Base(rel)
		if isPortableTempName(base) {
			return true
		}
		ext := strings.ToLower(filepath.Ext(base))
		if ext == ".exe" || ext == ".dll" {
			return true
		}
	}
	return false
}

func skipWebViewEntry(rel, _ string, isDir bool) bool {
	base := filepath.Base(rel)
	lowerBase := strings.ToLower(base)
	if isDir {
		switch lowerBase {
		case "code cache", "gpucache", "shadercache", "grshadercache", "crashpad", "browsermetrics":
			return true
		}
		if strings.HasPrefix(lowerBase, "dawn") {
			return true
		}
		norm := strings.ToLower(filepath.ToSlash(rel))
		if norm == "service worker/cachestorage" || strings.HasSuffix(norm, "/service worker/cachestorage") {
			return true
		}
		return false
	}
	return isPortableTempName(base)
}

func skipUserDataEntry(webviewDir string) func(rel, fullSrc string, isDir bool) bool {
	return func(rel, fullSrc string, isDir bool) bool {
		base := filepath.Base(rel)
		if isDir {
			if webviewDir != "" && sameOrOverlappingPath(fullSrc, webviewDir) {
				return true
			}
			return false
		}
		if isPortableTempName(base) {
			return true
		}
		ext := strings.ToLower(filepath.Ext(base))
		return ext == ".exe" || ext == ".dll"
	}
}

func shouldCopyPortableFile(srcInfo os.FileInfo, dstPath string) bool {
	dstInfo, err := os.Stat(dstPath)
	if err != nil {
		return os.IsNotExist(err)
	}
	if dstInfo.IsDir() {
		return false
	}
	return srcInfo.ModTime().After(dstInfo.ModTime())
}

func writePortableFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".portable-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmp, perm)
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func copyFileAtomic(src, dst string, info os.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	dstDir := filepath.Dir(dst)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	out, err := os.CreateTemp(dstDir, ".portable-copy-*")
	if err != nil {
		return err
	}
	tmp := out.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	_ = os.Chmod(tmp, perm)
	if mtime := info.ModTime(); !mtime.IsZero() {
		_ = os.Chtimes(tmp, mtime, mtime)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func copyDirNonDestructive(src, dst string, skip func(rel, fullSrc string, isDir bool) bool) int {
	if !isDir(src) || strings.TrimSpace(dst) == "" {
		return 0
	}
	if sameOrOverlappingPath(src, dst) {
		return 0
	}
	copied := 0
	_ = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == src {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return nil
		}
		if skip != nil && skip(rel, path, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		target := filepath.Join(dst, rel)
		if !shouldCopyPortableFile(info, target) {
			return nil
		}
		if err := copyFileAtomic(path, target, info); err != nil {
			log.Printf("portable migrate: skip %s: %v", rel, err)
			return nil
		}
		copied++
		return nil
	})
	return copied
}

func detectSourceWebViewDir(st portablePaths, userDataDir string) string {
	targetWV := redirectedWebViewDir(filepath.Join(st.dataDir, "cache"))
	var candidates []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		if !filepath.IsAbs(dir) && st.anchorDir != "" {
			dir = filepath.Join(st.anchorDir, dir)
		}
		candidates = append(candidates, filepath.Clean(dir))
	}

	add(os.Getenv("WEBVIEW2_USER_DATA_FOLDER"))
	if dev := devProfileState.Load(); dev != nil && dev.active {
		add(dev.webviewDir)
	}

	appNames := []string{}
	if name := strings.TrimSpace(mygo.App.Name()); name != "" {
		appNames = append(appNames, name)
	}
	if len(appNames) == 0 || !strings.EqualFold(appNames[0], "MyDouyin") {
		appNames = append(appNames, "MyDouyin")
	}
	localAppData := envAny("LOCALAPPDATA", "LocalAppData")
	appData := envAny("APPDATA", "AppData")
	for _, name := range appNames {
		if localAppData != "" {
			add(filepath.Join(localAppData, name, "WebView2"))
			add(filepath.Join(localAppData, name, "EBWebView"))
		}
		if appData != "" {
			add(filepath.Join(appData, name, "EBWebView"))
		}
	}
	if userDataDir != "" {
		add(filepath.Join(userDataDir, "EBWebView"))
		add(filepath.Join(userDataDir, "WebView2"))
	}

	for _, c := range candidates {
		if !isDir(c) {
			continue
		}
		if sameOrOverlappingPath(c, st.dataDir) || sameOrOverlappingPath(c, targetWV) {
			continue
		}
		return c
	}
	return ""
}

func detectPortableMigrateManifest(st portablePaths) portableMigrateManifest {
	var m portableMigrateManifest
	if cfgRoot, err := appUserConfigDir(); err == nil && strings.TrimSpace(cfgRoot) != "" {
		srcCfg := filepath.Join(cfgRoot, "Douyin")
		dstCfg := filepath.Join(st.dataDir, "config", "Douyin")
		if isDir(srcCfg) && !sameOrOverlappingPath(srcCfg, st.dataDir) && !sameOrOverlappingPath(srcCfg, dstCfg) {
			m.ConfigDir = srcCfg
		}
	}
	if ud, err := portableGetMygoPath(mygo.PathUserData); err == nil && strings.TrimSpace(ud) != "" {
		dstUD := filepath.Join(st.dataDir, "userdata")
		if isDir(ud) && !sameOrOverlappingPath(ud, st.dataDir) && !sameOrOverlappingPath(ud, dstUD) &&
			(m.ConfigDir == "" || !sameOrOverlappingPath(ud, m.ConfigDir)) {
			m.UserDataDir = ud
		}
	}
	m.WebViewDir = detectSourceWebViewDir(st, m.UserDataDir)
	return m
}

func (m portableMigrateManifest) empty() bool {
	return m.ConfigDir == "" && m.UserDataDir == "" && m.WebViewDir == ""
}

func copyPortableWebViewDir(src, dstWebViewRoot string) int {
	if src == "" || dstWebViewRoot == "" {
		return 0
	}
	dst := dstWebViewRoot
	if strings.EqualFold(filepath.Base(src), "EBWebView") {
		dst = filepath.Join(dstWebViewRoot, "EBWebView")
	}
	return copyDirNonDestructive(src, dst, skipWebViewEntry)
}

// runPendingPortableMigration finishes Phase 2 migration at startup before any
// window or WebView2 initializes, so locked WebView2 cookie/session files and
// any late settings edits are copied cleanly and idempotently (#520).
func runPendingPortableMigration(st portablePaths, dstUserData string) {
	markerPath := filepath.Join(st.dataDir, portableMigrateFileName)
	raw, err := os.ReadFile(markerPath)
	if err != nil {
		return
	}
	var m portableMigrateManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		log.Printf("portable migrate: invalid manifest %s: %v", markerPath, err)
		_ = os.Remove(markerPath)
		return
	}
	if m.ConfigDir != "" {
		copyDirNonDestructive(m.ConfigDir, filepath.Join(st.configRoot, "Douyin"), skipConfigEntry)
	}
	if m.UserDataDir != "" {
		copyDirNonDestructive(m.UserDataDir, dstUserData, skipUserDataEntry(m.WebViewDir))
	}
	if m.WebViewDir != "" {
		copyPortableWebViewDir(m.WebViewDir, st.webviewDir)
	}
	_ = os.Remove(markerPath)
}

func setPortableModeFlag(enable bool) (string, error) {
	st := currentPortablePaths()
	if st.anchorDir == "" || isReadOnlyInstallDir(st.anchorDir) || !portableDirWritable(st.anchorDir) {
		return "程序位于只读目录，请先将 MyDouyin 移至可写文件夹后再开启便携模式", os.ErrPermission
	}
	markerPath := filepath.Join(st.dataDir, portableMigrateFileName)
	if enable {
		if err := os.MkdirAll(st.dataDir, 0o755); err != nil {
			return "无法创建便携数据目录：" + err.Error(), err
		}
		m := detectPortableMigrateManifest(st)
		copied := 0
		if !m.empty() {
			if m.ConfigDir != "" {
				copied += copyDirNonDestructive(m.ConfigDir, filepath.Join(st.dataDir, "config", "Douyin"), skipConfigEntry)
			}
			if m.UserDataDir != "" {
				copied += copyDirNonDestructive(m.UserDataDir, filepath.Join(st.dataDir, "userdata"), skipUserDataEntry(m.WebViewDir))
			}
			if raw, err := json.MarshalIndent(m, "", "  "); err == nil {
				if err := writePortableFileAtomic(markerPath, raw, 0o644); err != nil {
					log.Printf("portable migrate: write manifest: %v", err)
				}
			}
		}
		if err := writePortableFileAtomic(st.flagPath, []byte("portable=1\n"), 0o644); err != nil {
			return "无法写入便携模式标记：" + err.Error(), err
		}
		if copied > 0 || !m.empty() {
			return "已开启便携数据模式并迁移现有数据，重启 MyDouyin 后生效", nil
		}
		return "已开启便携数据模式，重启 MyDouyin 后生效", nil
	}
	if err := os.Remove(st.flagPath); err != nil && !os.IsNotExist(err) {
		return "无法关闭便携模式：" + err.Error(), err
	}
	_ = os.Remove(markerPath)
	return "已关闭便携数据模式，重启 MyDouyin 后恢复默认数据目录", nil
}

func compactDisplayPath(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" || runtime.GOOS == "windows" {
		return dir
	}
	home := strings.TrimSpace(os.Getenv("HOME"))
	if home == "" {
		return dir
	}
	home = filepath.Clean(home)
	clean := filepath.Clean(dir)
	if clean == home {
		return "~"
	}
	sep := string(os.PathSeparator)
	if strings.HasPrefix(clean, home+sep) {
		return "~" + clean[len(home):]
	}
	return dir
}

func activePortableDisplayDir(st portablePaths, enabled bool) (displayDir, openDir string) {
	if st.active {
		return st.dataDir, st.dataDir
	}
	if enabled && st.dataDir != "" {
		return st.dataDir, st.dataDir
	}
	if f := settingsFile(); f != "" {
		dir := filepath.Dir(f)
		return compactDisplayPath(dir), dir
	}
	return "", ""
}

// portableSetFlag writes the 便携数据模式 switch's change; a test's may wait.
var portableSetFlag = setPortableModeFlag

// portableSwitch is the 便携数据模式 switch while its change, and the
// copy of the data it brings, runs off the UI thread (#995).
type portableSwitch struct {
	busy, on bool
}

// portableModeRow renders the 便携数据模式 row in 设置 (#479, #520).
func (a *app) portableModeRow(c *ui.Context, row func(string, string, func())) {
	st := currentPortablePaths()
	enabled := st.flagPath != "" && onDiskFile(st.flagPath)
	curDir, openDir := activePortableDisplayDir(st, enabled)
	sub := "开启后在程序目录创建 data 文件夹存放配置与缓存，重启生效"
	switch {
	case a.portableSwitch.busy:
		sub = "正在迁移数据…"
	case st.active && enabled:
		sub = "当前便携数据目录：" + st.dataDir
	case st.active && !enabled:
		sub = "当前数据目录：" + st.dataDir + "（重启后恢复默认数据目录）"
	case enabled && st.dataDir != "":
		sub = "已开启，重启后将使用：" + st.dataDir
	case curDir != "":
		sub = "当前默认数据目录：" + curDir + "（开启后自动迁移到程序目录 data 文件夹，重启生效）"
	}
	row("便携数据模式", sub, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if openDir != "" && ui.Button(c.Key("portableOpenDir"), tl("打开数据目录")).Clicked() {
				_ = os.MkdirAll(openDir, 0o755)
				if err := portableOpenPath(openDir); err != nil {
					a.toast = "无法打开数据目录：" + err.Error()
				}
			}
			on := enabled
			if a.portableSwitch.busy {
				on = a.portableSwitch.on
			}
			if ui.Switch(c.Key("portableMode"), &on).Label(tl("便携数据模式开关")).Disabled(a.portableSwitch.busy).Changed() {
				if on {
					_ = a.flushSettings()
				}
				a.portableSwitch = portableSwitch{busy: true, on: on}
				go func() {
					msg, _ := portableSetFlag(on)
					a.post(func() {
						a.portableSwitch = portableSwitch{}
						if msg != "" {
							a.toast = msg
						}
					})
				}()
			}
		})
	})
}
