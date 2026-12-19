package plugin

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed builtin/*
var builtinFS embed.FS

// ErrUnsupported indicates a capability not implemented by a plugin.
var ErrUnsupported = errors.New("plugin: capability not supported")

// DefaultPluginsDir returns <configDir>/Douyin/plugins, or "" when configDir is empty.
func DefaultPluginsDir(configDir string) string {
	configDir = strings.TrimSpace(configDir)
	if configDir == "" {
		return ""
	}
	return filepath.Join(configDir, "Douyin", "plugins")
}

// BaseInstance provides default no-op / ErrUnsupported methods so custom or
// test plugin implementations can embed it and override only what they need.
type BaseInstance struct {
	M    Manifest
	Hist *HistoryStore
}

func (b *BaseInstance) ID() string                      { return b.M.ID }
func (b *BaseInstance) Manifest() Manifest              { return b.M }
func (b *BaseInstance) History() *HistoryStore          { return b.Hist }
func (b *BaseInstance) Reconfigure(RuntimeConfig) error { return nil }
func (b *BaseInstance) Channels(context.Context) ([]ChannelSpec, error) {
	return slices.Clone(b.M.Channels), nil
}
func (b *BaseInstance) HomeFeed(context.Context, string) (HomeFeed, error) {
	return HomeFeed{}, ErrUnsupported
}
func (b *BaseInstance) BrowseCatalog(context.Context, BrowseQuery) (BrowsePage, error) {
	return BrowsePage{}, ErrUnsupported
}
func (b *BaseInstance) Suggest(context.Context, string) ([]Suggestion, error) {
	return nil, nil
}
func (b *BaseInstance) ShortDramaFeed(context.Context, string, string, int) (ShortDramaFeed, error) {
	return ShortDramaFeed{}, ErrUnsupported
}
func (b *BaseInstance) WatchCalendar(context.Context, string) ([]CalendarDay, error) {
	return nil, ErrUnsupported
}
func (b *BaseInstance) Detail(context.Context, string) (WorkDetail, error) {
	return WorkDetail{}, ErrUnsupported
}
func (b *BaseInstance) Episodes(context.Context, string, int, int) (EpisodePage, error) {
	return EpisodePage{}, ErrUnsupported
}
func (b *BaseInstance) AllEpisodes(context.Context, string) ([]EpisodeItem, error) {
	return nil, ErrUnsupported
}
func (b *BaseInstance) ResolveEpisode(context.Context, string) (EpisodeResolve, error) {
	return EpisodeResolve{}, ErrUnsupported
}
func (b *BaseInstance) ResolveLine(context.Context, string) (LineOption, error) {
	return LineOption{}, ErrUnsupported
}
func (b *BaseInstance) ResolvePlayable(context.Context, string, string) (ResolvedStream, error) {
	return ResolvedStream{}, ErrUnsupported
}
func (b *BaseInstance) Danmaku(context.Context, string) ([]DanmakuItem, error) {
	return nil, nil
}
func (b *BaseInstance) AISearch(context.Context, string, func(string)) (AISearchResult, error) {
	return AISearchResult{}, ErrUnsupported
}
func (b *BaseInstance) AuthStatus(context.Context) (AuthInfo, error) {
	return AuthInfo{}, nil
}
func (b *BaseInstance) ImportCookie(string) error    { return ErrUnsupported }
func (b *BaseInstance) Logout(context.Context) error { return nil }
func (b *BaseInstance) MediaClient() *http.Client    { return nil }
func (b *BaseInstance) Close() error {
	if b.Hist != nil {
		return b.Hist.Flush()
	}
	return nil
}

type builtinBundle struct {
	manifest Manifest
	compiled *compiledPlugin
}

var (
	builtinOnce    sync.Once
	builtinPlugins []builtinBundle
	builtinInitErr error
)

// preinstalledBuiltins names embedded plugins that mount automatically on first
// launch. Other directories under builtin/ (such as radio) serve as official
// Plugin Market seed bundles installed on demand via SeedMarketItems/BuiltinBundle.
var preinstalledBuiltins = map[string]bool{
	"dongpian": true,
	"weread":   true,
}

func loadBuiltinPlugins() ([]builtinBundle, error) {
	builtinOnce.Do(func() {
		entries, err := fs.ReadDir(builtinFS, "builtin")
		if err != nil {
			builtinInitErr = err
			return
		}
		for _, de := range entries {
			if !de.IsDir() || strings.HasPrefix(de.Name(), ".") || !preinstalledBuiltins[de.Name()] {
				continue
			}
			sub, err := fs.Sub(builtinFS, "builtin/"+de.Name())
			if err != nil {
				builtinInitErr = err
				return
			}
			m, err := readManifestFromFS(sub, true, "")
			if err != nil {
				builtinInitErr = fmt.Errorf("plugin builtin/%s: %w", de.Name(), err)
				return
			}
			cp, err := compilePluginFS(m, sub)
			if err != nil {
				builtinInitErr = fmt.Errorf("plugin builtin/%s: %w", de.Name(), err)
				return
			}
			builtinPlugins = append(builtinPlugins, builtinBundle{
				manifest: m,
				compiled: cp,
			})
		}
	})
	return builtinPlugins, builtinInitErr
}

func readManifestFromFS(fsys fs.FS, builtin bool, sourceDir string) (Manifest, error) {
	raw, err := fs.ReadFile(fsys, "manifest.json")
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("invalid manifest.json: %w", err)
	}
	m.ID = strings.TrimSpace(m.ID)
	if m.ID == "" {
		return Manifest{}, errors.New("manifest id is required")
	}
	m.Builtin = builtin
	m.SourceDir = sourceDir
	if iconPath := strings.TrimSpace(m.Icon); iconPath != "" {
		if clean, err := cleanPluginRelPath(iconPath); err == nil {
			m.IconBytes, _ = fs.ReadFile(fsys, clean)
		}
	}
	if pngPath := strings.TrimSpace(m.IconPNG); pngPath != "" {
		if clean, err := cleanPluginRelPath(pngPath); err == nil {
			m.PNGBytes, _ = fs.ReadFile(fsys, clean)
		}
	}
	return m, nil
}

func validatePluginID(id string) error {
	if id == "" {
		return errors.New("plugin: manifest id is required")
	}
	if strings.ContainsAny(id, `/\`) || id == "." || id == ".." || strings.HasPrefix(id, ".") {
		return fmt.Errorf("plugin: invalid plugin id %q", id)
	}
	return nil
}

type registeredEntry struct {
	manifest Manifest
	factory  Factory
}

// Registry discovers built-in and external plugins and lazily opens runtimes.
type Registry struct {
	mu      sync.Mutex
	opts    RegistryOptions
	order   []string
	entries map[string]registeredEntry
	custom  map[string]registeredEntry
	loaded  map[string]Instance
}

func NewRegistry(opts RegistryOptions) (*Registry, error) {
	r := &Registry{
		opts:    opts,
		entries: map[string]registeredEntry{},
		custom:  map[string]registeredEntry{},
		loaded:  map[string]Instance{},
	}
	if err := r.Reload(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Registry) RegisterCustom(m Manifest, f Factory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := strings.TrimSpace(m.ID)
	if id == "" {
		return
	}
	if prev, ok := r.loaded[id]; ok {
		_ = prev.Close()
		delete(r.loaded, id)
	}
	entry := registeredEntry{manifest: m, factory: f}
	r.custom[id] = entry
	r.entries[id] = entry
	if !slices.Contains(r.order, id) {
		r.order = append(r.order, id)
	}
}

func (r *Registry) Reload() error {
	var builtins []builtinBundle
	if !r.opts.DisableBuiltin {
		var err error
		builtins, err = loadBuiltinPlugins()
		if err != nil {
			return err
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	var nextOrder []string
	nextEntries := map[string]registeredEntry{}
	add := func(m Manifest, f Factory) {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			return
		}
		if !slices.Contains(nextOrder, id) {
			nextOrder = append(nextOrder, id)
		}
		nextEntries[id] = registeredEntry{manifest: m, factory: f}
	}

	uninstalled := readUninstalledBuiltins(r.opts.PluginsDir)
	builtinVersions := make(map[string]string, len(builtins))
	for _, b := range builtins {
		if uninstalled[b.manifest.ID] {
			continue
		}
		builtinVersions[b.manifest.ID] = strings.TrimSpace(b.manifest.Version)
		cp := b.compiled
		add(b.manifest, func(m Manifest, cfg RuntimeConfig, h *HistoryStore) (Instance, error) {
			return newScriptInstance(m, cfg, h, cp)
		})
	}

	if dir := strings.TrimSpace(r.opts.PluginsDir); dir != "" {
		if des, err := os.ReadDir(dir); err == nil {
			for _, de := range des {
				if !de.IsDir() || strings.HasPrefix(de.Name(), ".") {
					continue
				}
				pdir := filepath.Join(dir, de.Name())
				dirFS := os.DirFS(pdir)
				m, err := readManifestFromFS(dirFS, false, pdir)
				if err != nil {
					continue
				}
				if err := m.CheckHostCompatibility(r.opts.HostVersion); err != nil {
					continue
				}
				if bVer, isBuiltin := builtinVersions[m.ID]; isBuiltin && bVer != "" && strings.TrimSpace(m.Version) != "" && CompareVersions(bVer, m.Version) > 0 {
					continue
				}
				if seedM, seedFS, ok := embeddedSeedPlugin(m.ID, pdir); ok &&
					strings.TrimSpace(seedM.Version) != "" && strings.TrimSpace(m.Version) != "" &&
					CompareVersions(seedM.Version, m.Version) > 0 {
					add(seedM, func(m Manifest, cfg RuntimeConfig, h *HistoryStore) (Instance, error) {
						cp, err := compilePluginFS(m, seedFS)
						if err != nil {
							return nil, err
						}
						return newScriptInstance(m, cfg, h, cp)
					})
					continue
				}
				srcDir := pdir
				add(m, func(m Manifest, cfg RuntimeConfig, h *HistoryStore) (Instance, error) {
					cp, err := compilePluginFS(m, os.DirFS(srcDir))
					if err != nil {
						return nil, err
					}
					return newScriptInstance(m, cfg, h, cp)
				})
			}
		}
	}

	for _, id := range r.order {
		if ce, ok := r.custom[id]; ok {
			add(ce.manifest, ce.factory)
		}
	}
	for _, ce := range r.custom {
		add(ce.manifest, ce.factory)
	}

	r.order = nextOrder
	r.entries = nextEntries
	return nil
}

// CheckHostCompatibility rejects manifests that require a capability this
// host does not implement or a newer MyDouyin version. An empty hostVersion
// (development builds) skips the version comparison but still checks
// capabilities.
func (m Manifest) CheckHostCompatibility(hostVersion string) error {
	for _, c := range m.Capabilities {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !slices.Contains(knownCapabilities, c) {
			return fmt.Errorf("插件 %s 使用了当前 MyDouyin 不支持的能力 %q，请先更新 MyDouyin", m.ID, c)
		}
	}
	cur := strings.TrimPrefix(strings.TrimSpace(hostVersion), "v")
	min := strings.TrimPrefix(strings.TrimSpace(m.MinAppVersion), "v")
	if min != "" && cur != "" && CompareVersions(cur, min) < 0 {
		return fmt.Errorf("插件 %s 需要 MyDouyin v%s 或更高版本（当前 v%s），请先更新 MyDouyin", m.ID, min, cur)
	}
	return nil
}

func (r *Registry) ContentManifests() []Manifest {
	ms := r.Manifests()
	return slices.DeleteFunc(ms, Manifest.IsPlayerExtension)
}

func (r *Registry) Manifests() []Manifest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Manifest, 0, len(r.order))
	for _, id := range r.order {
		if e, ok := r.entries[id]; ok {
			out = append(out, e.manifest)
		}
	}
	return out
}

func (r *Registry) Manifest(id string) (Manifest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[strings.TrimSpace(id)]
	return e.manifest, ok
}

func (r *Registry) FindByAlias(raw string) (Manifest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range r.order {
		if e, ok := r.entries[id]; ok && !e.manifest.IsPlayerExtension() && e.manifest.MatchesAlias(raw) {
			return e.manifest, true
		}
	}
	return Manifest{}, false
}

func (r *Registry) MatchOpen(text string) (pluginID, itemID, rawURL, searchQuery string, ok bool) {
	r.mu.Lock()
	manifests := make([]Manifest, 0, len(r.order))
	for _, id := range r.order {
		if e, exists := r.entries[id]; exists {
			manifests = append(manifests, e.manifest)
		}
	}
	r.mu.Unlock()
	for _, m := range manifests {
		if m.IsPlayerExtension() {
			continue
		}
		if id, u, sq, matched := m.MatchOpen(text); matched {
			return m.ID, id, u, sq, true
		}
	}
	return "", "", "", "", false
}

func defaultDirectForManifest(m Manifest, proxyURL string) bool {
	if strings.EqualFold(strings.TrimSpace(m.Network.ProxyPolicy), "direct") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(m.Network.ProxyPolicy), "system") {
		return false
	}
	return strings.TrimSpace(proxyURL) == ""
}

func (r *Registry) defaultRuntimeConfig(m Manifest) RuntimeConfig {
	proxyURL := strings.TrimSpace(r.opts.ProxyURL)
	return RuntimeConfig{
		BaseURL:    m.Network.BaseURL,
		ProfileDir: r.opts.ProfileDir,
		ProxyURL:   proxyURL,
		Direct:     defaultDirectForManifest(m, proxyURL),
	}
}

func (r *Registry) newHistory(m Manifest, profileDir string) *HistoryStore {
	histPath := ""
	if strings.TrimSpace(profileDir) != "" {
		histPath = filepath.Join(profileDir, m.HistoryFileName())
	}
	h, err := NewHistoryStore(histPath)
	if err != nil {
		h, _ = NewHistoryStore("")
	}
	return h
}

func (r *Registry) Open(id string) (Instance, error) {
	id = strings.TrimSpace(id)
	r.mu.Lock()
	if inst, ok := r.loaded[id]; ok {
		r.mu.Unlock()
		return inst, nil
	}
	e, ok := r.entries[id]
	cfg := r.defaultRuntimeConfig(e.manifest)
	r.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("plugin %q not found", id)
	}
	hist := r.newHistory(e.manifest, cfg.ProfileDir)
	inst, err := e.factory(e.manifest, cfg, hist)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if existing, ok := r.loaded[id]; ok {
		r.mu.Unlock()
		_ = inst.Close()
		return existing, nil
	}
	r.loaded[id] = inst
	r.mu.Unlock()
	return inst, nil
}

func (r *Registry) Loaded(id string) Instance {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.loaded[strings.TrimSpace(id)]
}

func (r *Registry) NewInstance(id string, cfg RuntimeConfig) (Instance, error) {
	r.mu.Lock()
	e, ok := r.entries[strings.TrimSpace(id)]
	r.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("plugin %q not found", id)
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = e.manifest.Network.BaseURL
	}
	hist := r.newHistory(e.manifest, cfg.ProfileDir)
	return e.factory(e.manifest, cfg, hist)
}

func (r *Registry) Install(b Bundle) (Manifest, error) {
	if strings.TrimSpace(r.opts.PluginsDir) == "" {
		return Manifest{}, errors.New("plugin: pluginsDir not configured")
	}
	if len(b.ManifestJSON) == 0 {
		return Manifest{}, errors.New("plugin: manifest.json is required")
	}
	var m Manifest
	if err := json.Unmarshal(b.ManifestJSON, &m); err != nil {
		return Manifest{}, fmt.Errorf("plugin: invalid manifest.json: %w", err)
	}
	m.ID = strings.TrimSpace(m.ID)
	if err := validatePluginID(m.ID); err != nil {
		return Manifest{}, err
	}
	if err := m.CheckHostCompatibility(r.opts.HostVersion); err != nil {
		return Manifest{}, err
	}
	if bid := strings.TrimSpace(b.ID); bid != "" && bid != m.ID {
		return Manifest{}, fmt.Errorf("plugin: bundle id %q does not match manifest id %q", bid, m.ID)
	}

	// Validate file paths and compile/link the TypeScript or JavaScript module graph
	// in memory before touching PluginsDir/<id>/.
	memFS, err := newBundleMemFS(b)
	if err != nil {
		return Manifest{}, err
	}
	if _, err := compilePluginFS(m, memFS); err != nil {
		return Manifest{}, fmt.Errorf("plugin %s: compile check failed: %w", m.ID, err)
	}

	dst := filepath.Join(r.opts.PluginsDir, m.ID)
	_ = os.RemoveAll(dst)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return Manifest{}, err
	}
	if err := writeFileAtomic0600(filepath.Join(dst, "manifest.json"), b.ManifestJSON); err != nil {
		return Manifest{}, err
	}
	for name, content := range b.Files {
		clean, err := cleanPluginRelPath(name)
		if err != nil {
			return Manifest{}, err
		}
		if clean == "manifest.json" {
			continue
		}
		target := filepath.Join(dst, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return Manifest{}, err
		}
		if err := writeFileAtomic0600(target, content); err != nil {
			return Manifest{}, err
		}
	}

	_ = markBuiltinInstalled(r.opts.PluginsDir, m.ID)

	r.mu.Lock()
	if prev, ok := r.loaded[m.ID]; ok {
		_ = prev.Close()
		delete(r.loaded, m.ID)
	}
	r.mu.Unlock()

	if err := r.Reload(); err != nil {
		return Manifest{}, err
	}
	got, ok := r.Manifest(m.ID)
	if !ok {
		return Manifest{}, fmt.Errorf("plugin %s: failed to reload installed manifest", m.ID)
	}
	return got, nil
}

// Uninstall removes an external plugin directory AND marks any built-in seed
// plugin of the same ID as uninstalled under PluginsDir/.uninstalled.json so
// users can freely uninstall and re-pull official plugins in the Plugin Market.
func (r *Registry) Uninstall(id string) error {
	id = strings.TrimSpace(id)
	if err := validatePluginID(id); err != nil {
		return err
	}
	if strings.TrimSpace(r.opts.PluginsDir) == "" {
		return errors.New("plugin: invalid plugin id or pluginsDir")
	}
	r.mu.Lock()
	delete(r.custom, id)
	if prev, ok := r.loaded[id]; ok {
		_ = prev.Close()
		delete(r.loaded, id)
	}
	r.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(r.opts.PluginsDir, id)); err != nil {
		return err
	}
	if preinstalledBuiltins[id] {
		if err := markBuiltinUninstalled(r.opts.PluginsDir, id); err != nil {
			return err
		}
	}
	return r.Reload()
}

func uninstalledFilePath(pluginsDir string) string {
	pluginsDir = strings.TrimSpace(pluginsDir)
	if pluginsDir == "" {
		return ""
	}
	return filepath.Join(pluginsDir, ".uninstalled.json")
}

func readUninstalledBuiltins(pluginsDir string) map[string]bool {
	p := uninstalledFilePath(pluginsDir)
	if p == "" {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var ids []string
	if json.Unmarshal(raw, &ids) != nil {
		return nil
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			out[id] = true
		}
	}
	return out
}

func markBuiltinUninstalled(pluginsDir, id string) error {
	p := uninstalledFilePath(pluginsDir)
	if p == "" {
		return nil
	}
	cur := readUninstalledBuiltins(pluginsDir)
	if cur == nil {
		cur = map[string]bool{}
	}
	cur[strings.TrimSpace(id)] = true
	return writeUninstalledSet(p, cur)
}

func markBuiltinInstalled(pluginsDir, id string) error {
	p := uninstalledFilePath(pluginsDir)
	if p == "" {
		return nil
	}
	cur := readUninstalledBuiltins(pluginsDir)
	if len(cur) == 0 || !cur[strings.TrimSpace(id)] {
		return nil
	}
	delete(cur, strings.TrimSpace(id))
	return writeUninstalledSet(p, cur)
}

func writeUninstalledSet(path string, set map[string]bool) error {
	if len(set) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	raw, err := json.MarshalIndent(ids, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic0600(path, raw)
}

// embeddedSeedPlugin loads an embedded builtin/<id> manifest and FS for any
// official seed plugin (preinstalled or on-demand market seed).
func embeddedSeedPlugin(id, sourceDir string) (Manifest, fs.FS, bool) {
	id = strings.TrimSpace(id)
	if id == "" || validatePluginID(id) != nil {
		return Manifest{}, nil, false
	}
	sub, err := fs.Sub(builtinFS, "builtin/"+id)
	if err != nil {
		return Manifest{}, nil, false
	}
	m, err := readManifestFromFS(sub, false, sourceDir)
	if err != nil {
		return Manifest{}, nil, false
	}
	return m, sub, true
}

// BuiltinBundle exports an embedded seed plugin as an installable Bundle.
func BuiltinBundle(id string) (Bundle, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Bundle{}, false
	}
	sub, err := fs.Sub(builtinFS, "builtin/"+id)
	if err != nil {
		return Bundle{}, false
	}
	mraw, err := fs.ReadFile(sub, "manifest.json")
	if err != nil {
		return Bundle{}, false
	}
	files := map[string][]byte{}
	_ = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || p == "manifest.json" || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if b, rerr := fs.ReadFile(sub, p); rerr == nil {
			files[p] = b
		}
		return nil
	})
	return Bundle{ID: id, ManifestJSON: mraw, Files: files}, true
}

func (r *Registry) Remove(id string) error {
	id = strings.TrimSpace(id)
	if err := validatePluginID(id); err != nil {
		return err
	}
	if strings.TrimSpace(r.opts.PluginsDir) == "" {
		return errors.New("plugin: invalid plugin id or pluginsDir")
	}
	r.mu.Lock()
	delete(r.custom, id)
	if prev, ok := r.loaded[id]; ok {
		_ = prev.Close()
		delete(r.loaded, id)
	}
	r.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(r.opts.PluginsDir, id)); err != nil {
		return err
	}
	return r.Reload()
}

func (r *Registry) ExportExternal() ([]Bundle, error) {
	dir := strings.TrimSpace(r.opts.PluginsDir)
	if dir == "" {
		return nil, nil
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Bundle
	for _, de := range des {
		if !de.IsDir() || strings.HasPrefix(de.Name(), ".") {
			continue
		}
		pdir := filepath.Join(dir, de.Name())
		mraw, err := os.ReadFile(filepath.Join(pdir, "manifest.json"))
		if err != nil {
			continue
		}
		files := map[string][]byte{}
		_ = filepath.WalkDir(pdir, func(path string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return nil
			}
			if d.IsDir() {
				if path != pdir && strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			rel, err := filepath.Rel(pdir, path)
			if err != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if relSlash == "manifest.json" {
				return nil
			}
			if b, err := os.ReadFile(path); err == nil {
				files[relSlash] = b
			}
			return nil
		})
		out = append(out, Bundle{ID: de.Name(), ManifestJSON: mraw, Files: files})
	}
	return out, nil
}

func (r *Registry) SetProxy(proxyURL string) error {
	proxyURL = strings.TrimSpace(proxyURL)
	r.mu.Lock()
	r.opts.ProxyURL = proxyURL
	loaded := make([]Instance, 0, len(r.loaded))
	for _, inst := range r.loaded {
		loaded = append(loaded, inst)
	}
	r.mu.Unlock()
	var firstErr error
	for _, inst := range loaded {
		m := inst.Manifest()
		cfg := RuntimeConfig{
			BaseURL:    m.Network.BaseURL,
			ProfileDir: r.opts.ProfileDir,
			ProxyURL:   proxyURL,
			Direct:     defaultDirectForManifest(m, proxyURL),
		}
		if err := inst.Reconfigure(cfg); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (r *Registry) Close() error {
	r.mu.Lock()
	loaded := r.loaded
	r.loaded = map[string]Instance{}
	r.mu.Unlock()
	var firstErr error
	for _, inst := range loaded {
		if err := inst.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func LoadDir(dir string, cfg RuntimeConfig) (Instance, error) {
	dirFS := os.DirFS(dir)
	m, err := readManifestFromFS(dirFS, false, dir)
	if err != nil {
		return nil, err
	}
	cp, err := compilePluginFS(m, dirFS)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = m.Network.BaseURL
	}
	histPath := ""
	if strings.TrimSpace(cfg.ProfileDir) != "" && strings.TrimSpace(m.ID) != "" {
		histPath = filepath.Join(cfg.ProfileDir, m.HistoryFileName())
	}
	h, err := NewHistoryStore(histPath)
	if err != nil {
		h, _ = NewHistoryStore("")
	}
	return newScriptInstance(m, cfg, h, cp)
}

func Verify(ctx context.Context, inst Instance, probeNetwork bool) VerifyReport {
	rep := VerifyReport{PluginID: inst.ID(), OK: true}
	addStep := func(name string, fn func() (string, error)) {
		t0 := time.Now()
		detail, err := fn()
		st := VerifyStep{Name: name, OK: err == nil, DurationMs: time.Since(t0).Milliseconds(), Detail: detail}
		if err != nil {
			st.Error = err.Error()
			rep.OK = false
		}
		rep.Steps = append(rep.Steps, st)
	}
	m := inst.Manifest()
	addStep("manifest", func() (string, error) {
		if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Label) == "" {
			return "", errors.New("missing manifest id or label")
		}
		return m.ID + " (" + m.Label + ")", nil
	})
	if m.IsPlayerExtension() {
		addStep("transcriptPolicy", func() (string, error) {
			for _, platform := range []string{"douyin", "youtube", "bilibili"} {
				if _, err := ReadTranscriptPolicy(ctx, inst, platform); err != nil {
					return platform, err
				}
			}
			return "player_transcript_v1", nil
		})
		return rep
	}
	addStep("channels", func() (string, error) {
		chs, err := inst.Channels(ctx)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%d channels", len(chs)), nil
	})
	if probeNetwork {
		addStep("homeFeed", func() (string, error) {
			hf, err := inst.HomeFeed(ctx, "")
			if err != nil {
				if !m.HasCapability(CapHome) && errors.Is(err, ErrUnsupported) {
					return "unsupported (skipped)", nil
				}
				return "", err
			}
			return fmt.Sprintf("%d sections", len(hf.Sections)), nil
		})
		addStep("browseCatalog", func() (string, error) {
			bp, err := inst.BrowseCatalog(ctx, BrowseQuery{Page: 1, Limit: 6})
			if err != nil {
				if !m.HasCapability(CapCatalog) && errors.Is(err, ErrUnsupported) {
					return "unsupported (skipped)", nil
				}
				return "", err
			}
			return fmt.Sprintf("%d cards", len(bp.Cards)), nil
		})
	}
	return rep
}
