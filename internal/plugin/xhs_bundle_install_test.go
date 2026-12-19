package plugin

import (
	"path/filepath"
	"testing"
)

func TestXHSBundleInstallAndOpen(t *testing.T) {
	b, ok := BuiltinBundle("xhs")
	if !ok {
		t.Fatal("BuiltinBundle(xhs) not found")
	}
	if len(b.Files) == 0 {
		t.Fatal("empty bundle files")
	}
	for _, want := range []string{"plugin.ts", "crypto.ts", "sign.ts", "api.ts", "icon.svg", "icon.png"} {
		if _, ok := b.Files[want]; !ok {
			t.Fatalf("bundle missing %s", want)
		}
	}
	pluginsDir := filepath.Join(t.TempDir(), "plugins")
	profileDir := filepath.Join(t.TempDir(), "profile")
	reg, err := NewRegistry(RegistryOptions{PluginsDir: pluginsDir, ProfileDir: profileDir})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.Close()
	m, err := reg.Install(b)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if m.ID != "xhs" {
		t.Fatalf("id=%q", m.ID)
	}
	inst, err := reg.Open("xhs")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if qa, ok := inst.(QRAuthenticator); !ok {
		t.Fatal("instance does not implement QRAuthenticator")
	} else {
		// qrStart will hit network; just check method exists
		_ = qa
	}
}
