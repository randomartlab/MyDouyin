package companiond

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"douyin/internal/companion"
	"douyin/internal/hub"
	"douyin/internal/plugin"
)

func TestAdminPluginsCRUDVerifyAccountsAndCompanionSync(t *testing.T) {
	t.Cleanup(func() { hub.UnregisterSource("novavod") })

	dataDir := t.TempDir()
	srv, err := New(Config{
		DataDir:       dataDir,
		ServerName:    "测试伴侣插件主机",
		EphemeralPort: true,
		AdminAddr:     "127.0.0.1:0",
		AdminToken:    "plugin-admin-token",
		Logger:        log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	authHdr := map[string]string{
		"Authorization": "Bearer plugin-admin-token",
		"Content-Type":  "application/json",
	}

	// 1. GET /admin/api/plugins lists built-in dongpian.
	resp, raw := doAdminReq(t, nil, http.MethodGet, srv.AdminURL()+"/admin/api/plugins", authHdr, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/api/plugins status=%d body=%s", resp.StatusCode, raw)
	}
	var listResp struct {
		Plugins []PluginView `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil || len(listResp.Plugins) != 2 {
		t.Fatalf("initial plugins = %+v, err=%v", listResp.Plugins, err)
	}
	if got := listResp.Plugins[0]; got.ID != "dongpian" || !got.Builtin || got.Group != plugin.GroupVODDrama || got.AccentColor != "#6366F1" {
		t.Fatalf("unexpected builtin dongpian view: %+v", got)
	}
	if got := listResp.Plugins[1]; got.ID != "weread" || !got.Builtin || !slices.Contains(got.Capabilities, "reader") {
		t.Fatalf("unexpected builtin weread view: %+v", got)
	}

	// 2. POST /admin/api/plugins installs an external CapCookieAuth plugin (novavod).
	novaManifest := plugin.Manifest{
		ID:          "novavod",
		Version:     "1.2.0",
		Name:        "NovaVOD",
		Label:       "新影视",
		Group:       plugin.GroupVODDrama,
		AccentColor: "#8B5CF6",
		Entry:       "index.js",
		Icon:        "icon.svg",
		Capabilities: []string{
			plugin.CapHome,
			plugin.CapDetail,
			plugin.CapSearch,
			plugin.CapCookieAuth,
		},
		Channels: []plugin.ChannelSpec{
			{ID: "home", Title: "首页", Kind: "shelves"},
		},
	}
	manifestBytes, err := json.Marshal(novaManifest)
	if err != nil {
		t.Fatal(err)
	}
	bundle := plugin.Bundle{
		ID:           "novavod",
		ManifestJSON: manifestBytes,
		Files: map[string][]byte{
			"index.js": []byte(`module.exports = {};`),
			"icon.svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"/>`),
		},
	}
	var installResp struct {
		OK     bool       `json:"ok"`
		Plugin PluginView `json:"plugin"`
	}
	resp, raw = doAdminReq(t, nil, http.MethodPost, srv.AdminURL()+"/admin/api/plugins", authHdr, bundle)
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &installResp) != nil || !installResp.OK {
		t.Fatalf("POST /admin/api/plugins status=%d body=%s", resp.StatusCode, raw)
	}
	if installResp.Plugin.ID != "novavod" || installResp.Plugin.Builtin || installResp.Plugin.Label != "新影视" || installResp.Plugin.Version != "1.2.0" {
		t.Fatalf("installed plugin view = %+v", installResp.Plugin)
	}

	// 3. POST /admin/api/plugins/{id}/verify returns VerifyReport.
	var verifyRep plugin.VerifyReport
	resp, raw = doAdminReq(t, nil, http.MethodPost, srv.AdminURL()+"/admin/api/plugins/novavod/verify", authHdr, map[string]bool{"probeNetwork": false})
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &verifyRep) != nil || !verifyRep.OK || verifyRep.PluginID != "novavod" {
		t.Fatalf("verify novavod status=%d body=%s rep=%+v", resp.StatusCode, raw, verifyRep)
	}

	// 4. CapCookieAuth plugins (dongpian + novavod) appear in GET /admin/api/accounts,
	// accept Cookie import, export <id>-session.json in companion sync, and support logout.
	var acctList struct {
		Accounts []AccountView `json:"accounts"`
	}
	resp, raw = doAdminReq(t, nil, http.MethodGet, srv.AdminURL()+"/admin/api/accounts", authHdr, nil)
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &acctList) != nil {
		t.Fatalf("GET accounts status=%d body=%s", resp.StatusCode, raw)
	}
	findAcct := func(id string) (AccountView, bool) {
		for _, a := range acctList.Accounts {
			if a.Platform == id {
				return a, true
			}
		}
		return AccountView{}, false
	}
	if dp, ok := findAcct("dongpian"); !ok || !dp.SupportsCookie || dp.SupportsQR || dp.LoggedIn {
		t.Fatalf("dongpian account card = %+v (ok=%v)", dp, ok)
	}
	if nv, ok := findAcct("novavod"); !ok || !nv.SupportsCookie || nv.SupportsQR || nv.LoggedIn || nv.Label != "新影视" {
		t.Fatalf("novavod account card = %+v (ok=%v)", nv, ok)
	}

	// Import cookies for both dongpian and novavod.
	for _, tc := range []struct {
		platform string
		cookie   string
		file     string
	}{
		{platform: "dongpian", cookie: `[{"name":"ai_movie_session","value":"dp_sess_abc"}]`, file: "dongpian-session.json"},
		{platform: "novavod", cookie: "nova_token=nv_sess_xyz; nova_uid=10086", file: "novavod-session.json"},
	} {
		var impResp struct {
			OK      bool        `json:"ok"`
			Account AccountView `json:"account"`
		}
		resp, raw = doAdminReq(t, nil, http.MethodPost, srv.AdminURL()+"/admin/api/accounts/"+tc.platform+"/cookie", authHdr, map[string]string{"cookie": tc.cookie})
		if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &impResp) != nil || !impResp.OK || !impResp.Account.LoggedIn {
			t.Fatalf("import %s cookie status=%d body=%s", tc.platform, resp.StatusCode, raw)
		}
		if _, err := os.Stat(filepath.Join(dataDir, "Douyin", tc.file)); err != nil {
			t.Fatalf("expected persisted %s: %v", tc.file, err)
		}
	}

	// Verify companion credential + config export includes both <id>-session.json files and external plugin files.
	exp, err := srv.exportCompanionFiles(context.Background(), []string{companion.PartConfig, companion.PartSessions})
	if err != nil {
		t.Fatalf("exportCompanionFiles: %v", err)
	}
	exportedPaths := make([]string, 0, len(exp.Files))
	for _, f := range exp.Files {
		exportedPaths = append(exportedPaths, f.Path)
	}
	for _, wantPath := range []string{
		"Douyin/dongpian-session.json",
		"Douyin/novavod-session.json",
		"Douyin/plugins/novavod/manifest.json",
		"Douyin/plugins/novavod/index.js",
	} {
		if !slices.Contains(exportedPaths, wantPath) {
			t.Fatalf("companion export missing %q; got %v", wantPath, exportedPaths)
		}
	}

	// Logout novavod account and verify session file is removed and no longer exported.
	resp, raw = doAdminReq(t, nil, http.MethodDelete, srv.AdminURL()+"/admin/api/accounts/novavod", authHdr, "{}")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /admin/api/accounts/novavod status=%d body=%s", resp.StatusCode, raw)
	}
	expAfterLogout, err := srv.exportCompanionFiles(context.Background(), []string{companion.PartSessions})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range expAfterLogout.Files {
		if strings.Contains(f.Path, "novavod-session.json") {
			t.Fatalf("logged-out novavod session still exported: %+v", f)
		}
	}

	// 5. Builtin dongpian cannot be deleted; external novavod deletes cleanly.
	resp, _ = doAdminReq(t, nil, http.MethodDelete, srv.AdminURL()+"/admin/api/plugins/dongpian", authHdr, "{}")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("DELETE builtin dongpian status=%d, want 400", resp.StatusCode)
	}
	resp, raw = doAdminReq(t, nil, http.MethodDelete, srv.AdminURL()+"/admin/api/plugins/novavod", authHdr, "{}")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE novavod status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = doAdminReq(t, nil, http.MethodGet, srv.AdminURL()+"/admin/api/plugins", authHdr, nil)
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &listResp) != nil || len(listResp.Plugins) != 2 {
		t.Fatalf("plugins after delete = %+v", listResp.Plugins)
	}
}
