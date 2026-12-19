package plugin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
)

type resolvedHook struct {
	hook moejs.Hook
	ok   bool
}

type pluginHooks struct {
	transcriptPolicy resolvedHook
	channels         resolvedHook
	homeFeed         resolvedHook
	browseCatalog    resolvedHook
	suggest          resolvedHook
	shortDramaFeed   resolvedHook
	watchCalendar    resolvedHook
	detail           resolvedHook
	episodes         resolvedHook
	allEpisodes      resolvedHook
	resolveEpisode   resolvedHook
	resolveLine      resolvedHook
	resolvePlayable  resolvedHook
	danmaku          resolvedHook
	aiSearch         resolvedHook
	authStatus       resolvedHook
	importCookie     resolvedHook
	logout           resolvedHook
	qrStart          resolvedHook
	qrPoll           resolvedHook
	readChapter      resolvedHook
	saveProgress     resolvedHook
	comments         resolvedHook
	postComment      resolvedHook
	interact         resolvedHook
	emojis           resolvedHook
	userProfile      resolvedHook
}

type compiledPlugin struct {
	fsys     fs.FS
	entry    *moejs.Module
	importer *moejs.Importer
	hooks    pluginHooks

	mu      sync.Mutex
	modules map[string]*moejs.Module
}

var defaultEntryCandidates = []string{
	"plugin.ts",
	"plugin.js",
	"index.ts",
	"index.js",
}

func compilePluginFS(m Manifest, fsys fs.FS) (*compiledPlugin, error) {
	if fsys == nil {
		return nil, errors.New("plugin: nil plugin filesystem")
	}
	cp := &compiledPlugin{
		fsys:    fsys,
		modules: map[string]*moejs.Module{},
	}

	entryPath, err := cp.findEntryPath(m.Entry)
	if err != nil {
		return nil, err
	}
	rawEntry, err := cp.compileFile(entryPath)
	if err != nil {
		return nil, err
	}
	linked, err := moejs.Link(rawEntry, cp.resolveModule)
	if err != nil {
		return nil, err
	}
	cp.entry = linked
	cp.importer = &moejs.Importer{
		Resolve: cp.resolveModule,
	}
	cp.hooks = resolveAllHooks(linked)
	if m.IsPlayerExtension() && !cp.hooks.transcriptPolicy.ok {
		return nil, errors.New("player_transcript_v1 requires transcriptPolicy")
	}
	return cp, nil
}

func resolveOneHook(mod *moejs.Module, name string) resolvedHook {
	if h, err := mod.Hook(name); err == nil {
		return resolvedHook{hook: h, ok: true}
	}
	if h, err := mod.Hook("default", name); err == nil {
		return resolvedHook{hook: h, ok: true}
	}
	return resolvedHook{}
}

func resolveAllHooks(mod *moejs.Module) pluginHooks {
	return pluginHooks{
		transcriptPolicy: resolveOneHook(mod, "transcriptPolicy"),
		channels:         resolveOneHook(mod, "channels"),
		homeFeed:         resolveOneHook(mod, "homeFeed"),
		browseCatalog:    resolveOneHook(mod, "browseCatalog"),
		suggest:          resolveOneHook(mod, "suggest"),
		shortDramaFeed:   resolveOneHook(mod, "shortDramaFeed"),
		watchCalendar:    resolveOneHook(mod, "watchCalendar"),
		detail:           resolveOneHook(mod, "detail"),
		episodes:         resolveOneHook(mod, "episodes"),
		allEpisodes:      resolveOneHook(mod, "allEpisodes"),
		resolveEpisode:   resolveOneHook(mod, "resolveEpisode"),
		resolveLine:      resolveOneHook(mod, "resolveLine"),
		resolvePlayable:  resolveOneHook(mod, "resolvePlayable"),
		danmaku:          resolveOneHook(mod, "danmaku"),
		aiSearch:         resolveOneHook(mod, "aiSearch"),
		authStatus:       resolveOneHook(mod, "authStatus"),
		importCookie:     resolveOneHook(mod, "importCookie"),
		logout:           resolveOneHook(mod, "logout"),
		qrStart:          resolveOneHook(mod, "qrStart"),
		qrPoll:           resolveOneHook(mod, "qrPoll"),
		readChapter:      resolveOneHook(mod, "readChapter"),
		saveProgress:     resolveOneHook(mod, "saveChapterProgress"),
		comments:         resolveOneHook(mod, "comments"),
		postComment:      resolveOneHook(mod, "postComment"),
		interact:         resolveOneHook(mod, "interact"),
		emojis:           resolveOneHook(mod, "emojis"),
		userProfile:      resolveOneHook(mod, "userProfile"),
	}
}

func (cp *compiledPlugin) findEntryPath(manifestEntry string) (string, error) {
	if raw := strings.TrimSpace(manifestEntry); raw != "" {
		clean, err := cleanPluginRelPath(raw)
		if err != nil {
			return "", err
		}
		if _, err := fs.Stat(cp.fsys, clean); err != nil {
			return "", fmt.Errorf("plugin: entry %q not found: %w", raw, err)
		}
		return clean, nil
	}
	for _, cand := range defaultEntryCandidates {
		if _, err := fs.Stat(cp.fsys, cand); err == nil {
			return cand, nil
		}
	}
	return "", errors.New("plugin: no entry script found (expected plugin.ts or plugin.js)")
}

func cleanPluginRelPath(p string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	s = strings.TrimPrefix(s, "./")
	clean := path.Clean(s)
	if clean == "." || clean == "" || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("plugin: illegal module path %q", p)
	}
	return clean, nil
}

func (cp *compiledPlugin) resolveModule(referrer moejs.Referrer, specifier string) (*moejs.Module, error) {
	spec := strings.TrimSpace(specifier)
	if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
		return nil, fmt.Errorf("plugin: unsupported non-relative module import %q", specifier)
	}
	baseDir := "."
	if referrer != nil && referrer.Name() != "" {
		baseDir = path.Dir(referrer.Name())
	}
	joined := path.Clean(path.Join(baseDir, spec))
	if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") || strings.HasPrefix(joined, "/") {
		return nil, fmt.Errorf("plugin: import %q escapes plugin directory", specifier)
	}

	resolved, err := cp.resolveFileCandidate(joined)
	if err != nil {
		return nil, err
	}
	return cp.compileFile(resolved)
}

func (cp *compiledPlugin) resolveFileCandidate(clean string) (string, error) {
	candidates := []string{clean}
	switch {
	case strings.HasSuffix(clean, ".js"):
		candidates = append(candidates, strings.TrimSuffix(clean, ".js")+".ts")
	case !strings.HasSuffix(clean, ".ts") && !strings.HasSuffix(clean, ".mts") && !strings.HasSuffix(clean, ".mjs"):
		candidates = append(candidates, clean+".ts", clean+".js", path.Join(clean, "index.ts"), path.Join(clean, "index.js"))
	}
	for _, c := range candidates {
		info, err := fs.Stat(cp.fsys, c)
		if err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("plugin: module %q not found", clean)
}

func (cp *compiledPlugin) compileFile(relPath string) (*moejs.Module, error) {
	cp.mu.Lock()
	if existing, ok := cp.modules[relPath]; ok {
		cp.mu.Unlock()
		return existing, nil
	}
	cp.mu.Unlock()

	srcBytes, err := fs.ReadFile(cp.fsys, relPath)
	if err != nil {
		return nil, err
	}
	var mod *moejs.Module
	lower := strings.ToLower(relPath)
	if strings.HasSuffix(lower, ".ts") || strings.HasSuffix(lower, ".mts") {
		mod, err = moejs.CompileTS(relPath, string(srcBytes))
	} else {
		mod, err = moejs.Compile(relPath, string(srcBytes))
	}
	if err != nil {
		return nil, err
	}

	cp.mu.Lock()
	if existing, ok := cp.modules[relPath]; ok {
		cp.mu.Unlock()
		return existing, nil
	}
	cp.modules[relPath] = mod
	cp.mu.Unlock()
	return mod, nil
}

// bundleMemFS adapts Bundle.Files into an in-memory fs.FS so Registry.Install
// compiles and links all plugin scripts before touching disk.
type bundleMemFS struct {
	files map[string][]byte
}

func newBundleMemFS(b Bundle) (*bundleMemFS, error) {
	m := make(map[string][]byte, len(b.Files)+1)
	if len(b.ManifestJSON) > 0 {
		m["manifest.json"] = b.ManifestJSON
	}
	for name, content := range b.Files {
		clean, err := cleanPluginRelPath(name)
		if err != nil {
			return nil, err
		}
		m[clean] = content
	}
	return &bundleMemFS{files: m}, nil
}

func (b *bundleMemFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if data, ok := b.files[name]; ok {
		return &memFile{name: path.Base(name), Reader: bytes.NewReader(data), size: int64(len(data))}, nil
	}
	prefix := name + "/"
	if name == "." {
		prefix = ""
	}
	for k := range b.files {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			return &memDir{name: path.Base(name)}, nil
		}
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

type memFile struct {
	name string
	*bytes.Reader
	size int64
}

func (f *memFile) Stat() (fs.FileInfo, error) { return memFileInfo{name: f.name, size: f.size}, nil }
func (f *memFile) Close() error               { return nil }

type memDir struct {
	name string
}

func (d *memDir) Stat() (fs.FileInfo, error) { return memFileInfo{name: d.name, dir: true}, nil }
func (d *memDir) Read([]byte) (int, error)   { return 0, io.EOF }
func (d *memDir) Close() error               { return nil }

type memFileInfo struct {
	name string
	size int64
	dir  bool
}

func (fi memFileInfo) Name() string { return fi.name }
func (fi memFileInfo) Size() int64  { return fi.size }
func (fi memFileInfo) Mode() fs.FileMode {
	if fi.dir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}
func (fi memFileInfo) ModTime() time.Time { return time.Time{} }
func (fi memFileInfo) IsDir() bool        { return fi.dir }
func (fi memFileInfo) Sys() any           { return nil }
