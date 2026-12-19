package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Turning 便携数据模式 on copies the data off the UI thread (#995): the
// click returns while the copy runs, the row says it is migrating and holds
// the switch, and the copy's message comes back to the window when done.
func TestPortableToggleMigratesOffUIThread995(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	exeDir := t.TempDir()
	fakeExe := filepath.Join(exeDir, "MyDouyin")
	if err := os.WriteFile(fakeExe, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	origExe, origState, origSet := portableExecutablePath, portableState.Load(), portableSetFlag
	t.Cleanup(func() {
		portableExecutablePath, portableSetFlag = origExe, origSet
		portableState.Store(origState)
	})
	portableExecutablePath = func() (string, error) { return fakeExe, nil }
	portableState.Store(nil)

	calls := make(chan bool, 4)
	release := make(chan struct{})
	portableSetFlag = func(enable bool) (string, error) {
		calls <- enable
		<-release // a data folder that takes long to copy
		return "已开启便携数据模式并迁移现有数据，重启 MyDouyin 后生效", nil
	}

	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 8)})
	var sub string
	tt := ui.NewTester(func(c *ui.Context) {
		a.portableModeRow(c, func(_, note string, control func()) {
			sub = note
			ui.Row(c).Children(control)
		})
	}, 900, 140)
	tt.Frame()

	clicked := make(chan error, 1)
	go func() { clicked <- tt.Click("便携数据模式开关") }()
	select {
	case err := <-clicked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("the switch waited for the copy on the UI thread")
	}
	tt.Frame()
	if sub != "正在迁移数据…" {
		t.Fatalf("while copying the row says %q, want 正在迁移数据…", sub)
	}
	if err := tt.Click("便携数据模式开关"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if on := <-calls; !on || len(calls) != 0 {
		t.Fatalf("switch wrote enable=%v, then %d more while copying, want one enable", on, len(calls))
	}

	close(release)
	drainPostedUntil(t, a, 2*time.Second, func() bool { return !a.portableSwitch.busy })
	tt.Frame()
	if a.toast != "已开启便携数据模式并迁移现有数据，重启 MyDouyin 后生效" || sub == "正在迁移数据…" {
		t.Fatalf("after the copy: toast %q, row %q", a.toast, sub)
	}
}
