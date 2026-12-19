package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"douyin/internal/plugin"
)

// marketSources are Plugin Market indexes merged over the official one.
// Tests point it at a local index.
var marketSources []string

// Market states of GET /api/v1/plugins/market.
const (
	MarketNotInstalled    = "not_installed"
	MarketInstalled       = "installed"
	MarketUpdateAvailable = "update_available"
)

// MarketPlugin is one card of GET /api/v1/plugins/market: the market's
// version and what this core has installed of it.
type MarketPlugin struct {
	ID               string   `json:"id"`
	Label            string   `json:"label"`
	Description      string   `json:"description"`
	Author           string   `json:"author,omitempty"`
	Version          string   `json:"version"`
	InstalledVersion string   `json:"installedVersion,omitempty"`
	State            string   `json:"state"`
	Group            string   `json:"group,omitempty"`
	AccentColor      string   `json:"accentColor,omitempty"`
	Capabilities     []string `json:"capabilities"`
	Tags             []string `json:"tags"`
	Official         bool     `json:"official,omitempty"`
	IconURL          string   `json:"iconUrl,omitempty"`
}

func (c *Core) marketClient() *http.Client {
	return plugin.NewMarketHTTPClient(c.env.settings.Get().ProxyURL)
}

func (c *Core) fetchMarket(ctx context.Context) []plugin.MarketItem {
	items, _ := plugin.FetchMarket(ctx, c.marketClient(), marketSources)
	c.marketMu.Lock()
	c.market = items
	c.marketMu.Unlock()
	return items
}

func (c *Core) marketItem(ctx context.Context, id string) (plugin.MarketItem, bool) {
	c.marketMu.Lock()
	cached := c.market
	c.marketMu.Unlock()
	if it, ok := findMarketItem(cached, id); ok {
		return it, true
	}
	return findMarketItem(c.fetchMarket(ctx), id)
}

func findMarketItem(items []plugin.MarketItem, id string) (plugin.MarketItem, bool) {
	i := slices.IndexFunc(items, func(it plugin.MarketItem) bool { return it.ID == id })
	if i < 0 {
		return plugin.MarketItem{}, false
	}
	return items[i], true
}

// listPluginMarket serves GET /api/v1/plugins/market.
func (c *Core) listPluginMarket(r *http.Request) (any, error) {
	return map[string]any{"plugins": marketPlugins(c.fetchMarket(r.Context()), c.plugins.Manifests())}, nil
}

// marketPlugins lists the market's plugins, then installed plugins the market does not carry.
func marketPlugins(items []plugin.MarketItem, installed []plugin.Manifest) []MarketPlugin {
	byID := make(map[string]plugin.Manifest, len(installed))
	for _, m := range installed {
		byID[m.ID] = m
	}
	out := make([]MarketPlugin, 0, len(items)+len(installed))
	listed := make(map[string]bool, len(items))
	for _, it := range items {
		listed[it.ID] = true
		m, ok := byID[it.ID]
		out = append(out, toMarketPlugin(it, m, ok))
	}
	for _, m := range installed {
		if listed[m.ID] {
			continue
		}
		out = append(out, toMarketPlugin(plugin.MarketItem{
			ID:           m.ID,
			Name:         m.Name,
			Label:        m.Label,
			Version:      m.Version,
			Group:        m.EffectiveGroup(),
			AccentColor:  m.EffectiveAccent(),
			Capabilities: m.Capabilities,
		}, m, true))
	}
	return out
}

func toMarketPlugin(it plugin.MarketItem, inst plugin.Manifest, installed bool) MarketPlugin {
	p := MarketPlugin{
		ID:           it.ID,
		Label:        adaptFirst(strings.TrimSpace(it.Label), strings.TrimSpace(it.Name), it.ID),
		Description:  it.Description,
		Author:       it.Author,
		Version:      it.Version,
		State:        MarketNotInstalled,
		Group:        it.Group,
		AccentColor:  it.AccentColor,
		Capabilities: append([]string{}, it.Capabilities...),
		Tags:         append([]string{}, it.Tags...),
		Official:     it.Official,
		IconURL:      it.IconURL,
	}
	if !installed {
		return p
	}
	p.InstalledVersion = inst.Version
	p.State = MarketInstalled
	if it.Version != "" && inst.Version != "" && plugin.CompareVersions(it.Version, inst.Version) > 0 {
		p.State = MarketUpdateAvailable
	}
	if len(inst.PNGBytes) > 0 || len(inst.IconBytes) > 0 {
		p.IconURL = "/api/v1/modes/" + inst.ID + "/icon"
	}
	return p
}

// installMarketPlugin serves POST /api/v1/plugins/market/{id}/install: it
// downloads the market's bundle and installs it, an update included.
func (c *Core) installMarketPlugin(r *http.Request) (any, error) {
	id := strings.TrimSpace(r.PathValue("id"))
	item, ok := c.marketItem(r.Context(), id)
	if !ok {
		return nil, errNotFound("插件市场里没有：" + id)
	}
	bundle, err := plugin.PullMarketItem(r.Context(), c.marketClient(), item)
	if err != nil {
		return nil, ErrUpstream(fmt.Errorf("下载插件 %s 失败：%w", id, err))
	}
	var manifest struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(bundle.ManifestJSON, &manifest) != nil || strings.TrimSpace(manifest.ID) != id {
		return nil, errBadRequest(fmt.Sprintf("市场里的 %s 下载到的插件包是 %q", id, manifest.ID))
	}
	info, err := c.installBundle(bundle)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "plugin": info}, nil
}
