package app

import (
	"os"
	"testing"
)

// Some launch/settings tests intentionally use the default configuration path.
// Give the whole test process a private Windows profile, including the cases
// which construct an app without an explicit settingsFile.
func TestMain(m *testing.M) {
	// Diagnostic tests relaunch this test binary and must share the parent's
	// isolated directory so their crash log can be collected afterwards.
	if os.Getenv("MYDOUYIN_APP_TEST_PROFILE") != "" {
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "mydouyin-app-test-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("APPDATA", dir); err != nil {
		panic(err)
	}
	if err := os.Setenv("MYDOUYIN_APP_TEST_PROFILE", dir); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
