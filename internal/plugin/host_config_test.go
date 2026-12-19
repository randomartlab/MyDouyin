package plugin

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"douyin/internal/media"
)

func TestHostConfigAdvertisesCCTVH5EOnlyWithDecryptor(t *testing.T) {
	pdir := t.TempDir()
	manifest := `{"id": "h5eflag", "name": "H5EFlag", "label": "H5E", "entry": "plugin.ts",
		"network": {"baseUrl": "https://example.invalid", "proxyPolicy": "direct", "allowedHosts": ["example.invalid"]}}`
	script := `
declare const host: { config(): { cctvH5E?: boolean } };
export async function homeFeed(_cursor: string) {
	const flag = String(host.config().cctvH5E);
	return { sections: [{ id: "s", title: "s", cards: [{ id: flag, title: flag, playable: true }] }], has_more: false };
}
`
	if err := os.WriteFile(filepath.Join(pdir, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "plugin.ts"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	inst, err := LoadDir(pdir, RuntimeConfig{Direct: true})
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	defer inst.Close()
	flag := func() string {
		hf, err := inst.HomeFeed(context.Background(), "")
		if err != nil || len(hf.Sections) != 1 || len(hf.Sections[0].Cards) != 1 {
			t.Fatalf("HomeFeed = %+v, %v", hf, err)
		}
		return hf.Sections[0].Cards[0].ID
	}

	media.SetH5EDecryptNals(nil)
	if got := flag(); got != "false" {
		t.Fatalf("cctvH5E without a decryptor = %s, want false", got)
	}
	media.SetH5EDecryptNals(func(n [][]byte) ([][]byte, error) { return n, nil })
	t.Cleanup(func() { media.SetH5EDecryptNals(nil) })
	if got := flag(); got != "true" {
		t.Fatalf("cctvH5E with a decryptor = %s, want true", got)
	}
}
