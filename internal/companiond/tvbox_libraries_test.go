package companiond

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"douyin/internal/companion"
	"douyin/internal/tvbox"
)

// The admin page adds, edits and deletes OpenList / WebDAV libraries, never
// shows their secrets, and paired devices receive them with tvbox-state.json
// (#872).
func TestTVBoxLibrariesAdminAndExport(t *testing.T) {
	srv := startTestDaemon(t, nil)
	auth := map[string]string{"Authorization": "Bearer " + srv.AdminToken(), "Content-Type": "application/json"}
	librariesURL := srv.AdminURL() + "/admin/api/tvbox/libraries"
	save := func(body map[string]any, want int) TVBoxView {
		t.Helper()
		resp, raw := doAdminReq(t, nil, http.MethodPost, librariesURL, auth, body)
		if resp.StatusCode != want {
			t.Fatalf("save %v: %d %s", body, resp.StatusCode, raw)
		}
		for _, secret := range []string{"ol-pass", "ol-token", "dav-pass"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("response shows secret %q: %s", secret, raw)
			}
		}
		var v TVBoxView
		_ = json.Unmarshal(raw, &v)
		return v
	}
	exported := func() []tvbox.RemoteLibrary {
		t.Helper()
		exp, err := srv.exportCompanionFiles(context.Background(), []string{companion.PartConfig})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range exp.Files {
			if f.Path == "Douyin/tvbox/tvbox-state.json" {
				var st tvbox.State
				if err := json.Unmarshal(f.Data, &st); err != nil {
					t.Fatal(err)
				}
				return st.Libraries
			}
		}
		t.Fatal("export has no tvbox-state.json")
		return nil
	}

	save(map[string]any{"kind": "openlist", "name": "家里 OpenList", "baseUrl": "http://192.168.1.10:5244",
		"username": "admin", "password": "ol-pass", "token": "ol-token"}, http.StatusOK)
	v := save(map[string]any{"kind": "webdav", "name": "PikPak", "baseUrl": "https://dav.mypikpak.com",
		"username": "me", "password": "dav-pass", "token": "ignored"}, http.StatusOK)
	if len(v.Libraries) != 2 {
		t.Fatalf("libraries = %+v", v.Libraries)
	}
	ol, dav := v.Libraries[0], v.Libraries[1]
	if ol.Kind != "openlist" || !ol.PasswordSet || !ol.TokenSet || dav.Kind != "webdav" || !dav.PasswordSet || dav.TokenSet {
		t.Fatalf("library views = %+v", v.Libraries)
	}
	save(map[string]any{"kind": "smb", "baseUrl": "http://nas"}, http.StatusBadRequest)
	save(map[string]any{"kind": "webdav", "baseUrl": "ftp://nas"}, http.StatusBadRequest)
	save(map[string]any{"id": "missing", "kind": "webdav", "baseUrl": "http://nas"}, http.StatusNotFound)

	// An edit with an empty password keeps it; the clear sentinel drops the token.
	v = save(map[string]any{"id": ol.ID, "kind": "openlist", "name": "客厅 OpenList", "baseUrl": "http://192.168.1.10:5244",
		"username": "admin", "password": "", "token": "__clear__", "rootPath": "/电影"}, http.StatusOK)
	if got := v.Libraries[0]; got.ID != ol.ID || got.Name != "客厅 OpenList" || !got.PasswordSet || got.TokenSet || got.RootPath != "/电影" {
		t.Fatalf("edited library = %+v", got)
	}
	libs := exported()
	if len(libs) != 2 || libs[0].ID != ol.ID || libs[0].Password != "ol-pass" || libs[0].Token != "" ||
		libs[1].Kind != tvbox.RemoteWebDAV || libs[1].Password != "dav-pass" || libs[1].Token != "" {
		t.Fatalf("exported libraries = %+v", libs)
	}

	resp, raw := doAdminReq(t, nil, http.MethodDelete, librariesURL+"?id="+dav.ID, auth, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: %d %s", resp.StatusCode, raw)
	}
	if resp, _ := doAdminReq(t, nil, http.MethodDelete, librariesURL+"?id="+dav.ID, auth, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second delete: %d", resp.StatusCode)
	}
	if libs := exported(); len(libs) != 1 || libs[0].ID != ol.ID {
		t.Fatalf("exported after delete = %+v", libs)
	}
	if resp, _ := doAdminReq(t, nil, http.MethodPost, librariesURL, nil, map[string]any{"baseUrl": "http://x"}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated save: %d", resp.StatusCode)
	}
}
