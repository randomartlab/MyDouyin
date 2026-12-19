package plugin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFetchMarketNeverDowngradesOfficialSeed(t *testing.T) {
	t.Parallel()
	seedM, _, ok := embeddedSeedPlugin("xhs", "")
	if !ok || seedM.Version == "" {
		t.Fatal("embedded xhs seed missing")
	}

	staleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(MarketIndex{
			Plugins: []MarketItem{{
				ID:          "xhs",
				Name:        "MyXHS",
				Label:       "小红书",
				Version:     "0.1.0",
				DownloadURL: "https://example.invalid/xhs-0.1.0.mdp",
				Official:    true,
			}},
		})
	}))
	defer staleSrv.Close()

	items, err := FetchMarket(context.Background(), staleSrv.Client(), []string{staleSrv.URL})
	if err != nil {
		t.Fatalf("FetchMarket(stale): %v", err)
	}
	var got MarketItem
	for _, it := range items {
		if it.ID == "xhs" {
			got = it
			break
		}
	}
	if CompareVersions(got.Version, seedM.Version) < 0 {
		t.Fatalf("stale remote downgraded xhs from %s to %s", seedM.Version, got.Version)
	}

	newerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(MarketIndex{
			Plugins: []MarketItem{{
				ID:          "xhs",
				Name:        "MyXHS",
				Label:       "小红书",
				Version:     "9.9.0",
				DownloadURL: "https://example.invalid/xhs-9.9.0.mdp",
				Official:    true,
			}},
		})
	}))
	defer newerSrv.Close()

	items, err = FetchMarket(context.Background(), newerSrv.Client(), []string{newerSrv.URL})
	if err != nil {
		t.Fatalf("FetchMarket(newer): %v", err)
	}
	for _, it := range items {
		if it.ID == "xhs" {
			got = it
			break
		}
	}
	if got.Version != "9.9.0" {
		t.Fatalf("newer remote xhs version = %q, want 9.9.0", got.Version)
	}
}

func TestPullMarketItemPrefersNewerEmbeddedOfficialBundle(t *testing.T) {
	t.Parallel()
	seedM, _, ok := embeddedSeedPlugin("xhs", "")
	if !ok {
		t.Fatal("embedded xhs seed missing")
	}
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "stale package should not be fetched", http.StatusTeapot)
	}))
	defer srv.Close()

	bundle, err := PullMarketItem(context.Background(), srv.Client(), MarketItem{
		ID:          "xhs",
		Version:     "0.1.0",
		DownloadURL: srv.URL + "/xhs-0.1.0.mdp",
		Official:    true,
	})
	if err != nil {
		t.Fatalf("PullMarketItem: %v", err)
	}
	if hits != 0 {
		t.Fatalf("expected embedded newer seed without fetching stale remote, got %d HTTP hits", hits)
	}
	var m Manifest
	if err := json.Unmarshal(bundle.ManifestJSON, &m); err != nil {
		t.Fatalf("unmarshal bundle manifest: %v", err)
	}
	if m.Version != seedM.Version {
		t.Fatalf("pulled version = %q, want %q", m.Version, seedM.Version)
	}
}

func TestRegistryReloadUpgradesInstalledOldSeedAndAllowsUninstall(t *testing.T) {
	t.Parallel()
	seedM, _, ok := embeddedSeedPlugin("xhs", "")
	if !ok {
		t.Fatal("embedded xhs seed missing")
	}
	pluginsDir := t.TempDir()
	oldDir := filepath.Join(pluginsDir, "xhs")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "manifest.json"), []byte(`{
		"id": "xhs",
		"version": "0.1.1",
		"name": "MyXHS",
		"label": "小红书",
		"entry": "plugin.ts"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "plugin.ts"), []byte(`export default {};`), 0o600); err != nil {
		t.Fatal(err)
	}

	reg, err := NewRegistry(RegistryOptions{PluginsDir: pluginsDir})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.Close()

	m, ok := reg.Manifest("xhs")
	if !ok {
		t.Fatal("expected installed xhs to load")
	}
	if m.Version != seedM.Version || m.Layout != seedM.Layout {
		t.Fatalf("xhs manifest = version %q layout %q, want %q / %q", m.Version, m.Layout, seedM.Version, seedM.Layout)
	}

	if err := reg.Uninstall("xhs"); err != nil {
		t.Fatalf("Uninstall(xhs): %v", err)
	}
	if _, still := reg.Manifest("xhs"); still {
		t.Fatal("uninstalled on-demand seed xhs should not remain mounted")
	}
}
