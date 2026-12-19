package core

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"douyin/internal/dy"
	"douyin/internal/tiktok"
)

// LiveContainer runs the iOS app with HOME unset (#953). dataDir, the app's
// Application Support, then decides HOME, so Douyin and TikTok find their
// cookie stores where the core keeps the profile.
func TestIOSDataDirWithoutHOME(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
		t.Skip("os.UserConfigDir() follows HOME only on darwin and ios")
	}
	container := t.TempDir()
	support := filepath.Join(container, "Library", "Application Support")
	if err := os.MkdirAll(support, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", "")
	if err := checkIOSDataDir(support); err != nil {
		t.Fatalf("Application Support rejected without HOME: %v", err)
	}
	got, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("os.UserConfigDir after start: %v", err)
	}
	if got != support {
		t.Fatalf("os.UserConfigDir = %q, want %q", got, support)
	}
	if _, err := dy.New(); err != nil {
		t.Fatalf("dy.New: %v", err)
	}
	if _, err := tiktok.New(); err != nil {
		t.Fatalf("tiktok.New: %v", err)
	}
}

func TestIOSDataDirWithoutHOMERejectsOtherDir(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
		t.Skip("os.UserConfigDir() follows HOME only on darwin and ios")
	}
	other := filepath.Join(t.TempDir(), "Documents")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", "")
	if err := checkIOSDataDir(other); err == nil {
		t.Fatal("dataDir outside Application Support accepted without HOME")
	}
}
