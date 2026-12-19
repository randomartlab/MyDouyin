package app

import (
	"os"
	"path/filepath"
	"testing"

	"douyin/internal/companion"
	"douyin/internal/tvbox"
)

// A companion sync replaces the PC's TVBox sources but never the OpenList /
// WebDAV libraries the user added on the PC alone (#872).
func TestPCCompanionSyncKeepsLocalNetworkDrives(t *testing.T) {
	a, _ := newCompanionClientTestApp(t, `{"companionMode":"client"}`)
	local := tvbox.NewStore(a.tvDir())
	pikpak, _, err := local.AddLibrary(tvbox.RemoteLibrary{Name: "PikPak", Kind: tvbox.RemoteWebDAV,
		BaseURL: "https://dav.mypikpak.com", Username: "me", Password: "pc-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := local.SetCompanionConfig("/pc/engine", "/pc/java", ""); err != nil {
		t.Fatal(err)
	}

	nas := []companion.File{{Path: companionTVBoxStatePath, Data: []byte(`{
		"activeSubId":"nas","subscriptions":[{"id":"nas","url":"https://nas.example/config"}],
		"libraries":[{"id":"nas-ol","name":"NAS OpenList","kind":"openlist","baseUrl":"http://192.168.1.10:5244","token":"t"}],
		"companionDir":"/nas/engine"}`)}}
	if _, err := a.applyPCCompanionFiles("nas-peer", nas, pcCompanionSettings{}); err != nil {
		t.Fatal(err)
	}
	st := tvbox.NewStore(a.tvDir()).LoadState()
	if st.ActiveSubID != "nas" || st.CompanionDir != "/pc/engine" {
		t.Fatalf("synced state = %+v", st)
	}
	if len(st.Libraries) != 2 || st.Libraries[0].ID != "nas-ol" || st.Libraries[0].Token != "t" ||
		st.Libraries[1].ID != pikpak.ID || st.Libraries[1].Password != "pc-secret" {
		t.Fatalf("libraries after sync = %+v, want the NAS's OpenList then the PC's PikPak", st.Libraries)
	}

	// Switching to a companion that sends no TVBox state keeps the file.
	other := []companion.File{{Path: "Douyin/youtube-session.json", Data: []byte(`{"yt":"x"}`)}}
	if _, err := a.applyPCCompanionFiles("desk-peer", other, pcCompanionSettings{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.tvDir(), "tvbox-state.json")); err != nil {
		t.Fatalf("tvbox-state.json after switching companions: %v", err)
	}
	if libs := tvbox.NewStore(a.tvDir()).LoadState().Libraries; len(libs) != 2 || libs[1].ID != pikpak.ID {
		t.Fatalf("libraries after switching companions = %+v", libs)
	}
}
