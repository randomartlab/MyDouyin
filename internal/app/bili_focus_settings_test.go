package app

import (
	"os"
	"strings"
	"testing"
)

func TestBiliFocusOnReturnSettings(t *testing.T) {
	t.Parallel()
	a, tt, _ := newBiliTestApp(t, &stubBiliService{})
	a.switchMode(modeBili)
	tt.Frame()
	a.openModeSettings(modeBili)
	tt.Frame()
	if tt.HasText("自动聚焦播放窗口") {
		t.Fatal("player focus setting should only appear in multi-window mode")
	}
	for _, choice := range []string{"多窗口", "关", "开"} {
		if err := tt.Click(choice); err != nil {
			t.Fatalf("click %s: %v", choice, err)
		}
		tt.Frame()
		if !tt.HasText("自动聚焦播放窗口") {
			t.Fatal("missing player focus setting")
		}
		if err := a.flushSettings(); err != nil {
			t.Fatal(err)
		}
		reloaded := withRoots(&app{volume: 1, pages: []*page{stub("推荐", 1)}})
		reloaded.loadSettings(a.settingsFile)
		wantMain := choice == "关"
		if reloaded.settingsSave.biliFocusMainOnReturn != wantMain {
			t.Fatalf("after %s, expected focus main on return = %t", choice, wantMain)
		}
	}
	raw, err := os.ReadFile(a.settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "biliFocusMainOnReturn") {
		t.Fatal("default focus setting should be omitted from JSON")
	}
}
