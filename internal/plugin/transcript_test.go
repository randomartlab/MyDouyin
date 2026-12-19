package plugin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlayerExtensionRequiresHostCompatibility(t *testing.T) {
	pluginsDir := t.TempDir()
	b, err := BundleFromPath("../../plugins/video-digest")
	if err != nil {
		t.Fatal(err)
	}

	oldReg, err := NewRegistry(RegistryOptions{PluginsDir: pluginsDir, HostVersion: "0.3.24"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oldReg.Install(b); err == nil || !strings.Contains(err.Error(), "0.3.25") {
		t.Fatalf("old host Install err = %v, want version requirement", err)
	}
	if _, err := os.Stat(filepath.Join(pluginsDir, "video-digest")); !os.IsNotExist(err) {
		t.Fatalf("failed install left plugin dir behind: %v", err)
	}
	oldReg.Close()

	reg, err := NewRegistry(RegistryOptions{PluginsDir: pluginsDir, HostVersion: "0.3.25"})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	m, err := reg.Install(b)
	if err != nil {
		t.Fatalf("compatible host Install: %v", err)
	}
	if m.MinAppVersion != "0.3.25" || m.Version != "0.1.1" {
		t.Fatalf("installed manifest = %+v", m)
	}
	inst, err := reg.Open("video-digest")
	if err != nil {
		t.Fatal(err)
	}
	rep := Verify(context.Background(), inst, false)
	if !rep.OK {
		t.Fatalf("Verify failed: %+v", rep)
	}
	if len(rep.Steps) != 2 || rep.Steps[0].Name != "manifest" || rep.Steps[1].Name != "transcriptPolicy" {
		t.Fatalf("player extension verify steps = %+v", rep.Steps)
	}
	policy, err := ReadTranscriptPolicy(context.Background(), inst, "douyin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(policy.Outline, "短视频") || len(policy.Formats) != 4 {
		t.Fatalf("douyin policy = %+v", policy)
	}
	if _, err := inst.Channels(context.Background()); err == nil || !strings.Contains(err.Error(), "需要带视频摘录功能的 MyDouyin") {
		t.Fatalf("old-host channels err = %v, want digest host prompt", err)
	}
	if _, err := inst.HomeFeed(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "需要带视频摘录功能的 MyDouyin") {
		t.Fatalf("old-host homeFeed err = %v, want digest host prompt", err)
	}
}

func TestInstallRejectsUnknownCapability(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{PluginsDir: t.TempDir(), HostVersion: "0.3.25"})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	_, err = reg.Install(Bundle{
		ID:           "future-plugin",
		ManifestJSON: []byte(`{"id":"future-plugin","name":"Future","label":"未来","entry":"plugin.ts","version":"1.0.0","capabilities":["future_cap"]}`),
		Files: map[string][]byte{
			"plugin.ts": []byte("export function channels() { return [] }\n"),
		},
	})
	if err == nil || !strings.Contains(err.Error(), "future_cap") || !strings.Contains(err.Error(), "不支持的能力") {
		t.Fatalf("unknown capability Install err = %v", err)
	}
}
