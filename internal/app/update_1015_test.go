package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// updateHarness is a window whose update feed serves 9.9.9 with an install
// that counts its runs and finishes when told to.
type updateHarness struct {
	t        *testing.T
	a        *app
	tt       *ui.Tester
	installs atomic.Int32
	finish   chan error
	toasts   []string
}

func newUpdateHarness(t *testing.T) *updateHarness {
	h := &updateHarness{t: t, finish: make(chan error, 4)}
	h.a = withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 32)})
	h.tt = newTester(h.a)
	h.a.upd.check = func(context.Context) (*release, error) {
		return &release{Version: "9.9.9", Notes: "- 自动下载", install: func(_ context.Context, progress func(done, total int64)) error {
			h.installs.Add(1)
			progress(50, 100)
			return <-h.finish
		}}, nil
	}
	return h
}

// drain runs what the background posts until cond holds.
func (h *updateHarness) drain(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.After(2 * time.Second)
	for !cond() {
		select {
		case fn := <-h.a.posted:
			fn()
			if h.a.toast != "" { // the frame takes it to the screen
				h.toasts = append(h.toasts, h.a.toast)
			}
			h.tt.Frame()
		case <-deadline:
			h.t.Fatalf("timed out waiting for %s: %q", what, h.tt.Texts())
		}
	}
}

// quiet asserts nothing more comes back from the background for a while.
func (h *updateHarness) quiet(what string) {
	h.t.Helper()
	select {
	case fn := <-h.a.posted:
		fn()
		h.tt.Frame()
		h.t.Fatalf("%s: the background kept working, installs %d busy %v", what, h.installs.Load(), h.a.upd.busy)
	case <-time.After(150 * time.Millisecond):
	}
}

// With 自动下载更新 off, which it is by default, a newer version only shows
// in the pill and waits to be clicked (#1015).
func TestAutoDownloadUpdateOffOnlyNotifies1015(t *testing.T) {
	t.Parallel()
	h := newUpdateHarness(t)
	h.a.loadSettings(filepath.Join(t.TempDir(), "settings.json"))
	if h.a.upd.autoDownload {
		t.Fatal("自动下载更新 should be off by default")
	}
	h.a.checkUpdate(false)
	h.drain("the check", func() bool { return h.a.upd.found != nil })
	h.quiet("a found version with 自动下载更新 off")
	if h.installs.Load() != 0 || h.a.upd.busy || h.a.upd.ready {
		t.Fatalf("downloaded without being asked: installs %d busy %v ready %v", h.installs.Load(), h.a.upd.busy, h.a.upd.ready)
	}
	if !h.tt.HasText("新版本 v9.9.9") || h.a.upd.dialogOpen {
		t.Fatalf("the pill should offer v9.9.9 without opening the dialog: open %v texts %q", h.a.upd.dialogOpen, h.tt.Texts())
	}
}

// With 自动下载更新 on, the check that finds a version downloads it behind
// the video once, without a dialog, and ends at 重启更新, which relaunches
// only when clicked (#1015).
func TestAutoDownloadUpdateDownloadsOnceToRestart1015(t *testing.T) {
	h := newUpdateHarness(t)
	a, tt := h.a, h.tt
	origRelaunch := relaunchApp
	t.Cleanup(func() { relaunchApp = origRelaunch })
	var relaunched atomic.Int32
	relaunchApp = func(...string) { relaunched.Add(1) }

	a.upd.autoDownload = true
	a.checkUpdate(false)
	h.drain("the background download's progress", func() bool { return tt.HasText("下载 50%") })
	if a.upd.dialogOpen {
		t.Fatal("the background download opened the dialog over the video")
	}
	a.checkUpdate(false) // the next check while it downloads starts nothing
	if a.upd.checking {
		t.Fatal("a check ran while downloading")
	}
	a.openUpdateDialog() // looking in on it must not turn it into a relaunch
	tt.Frame()
	if !tt.HasText("正在下载 v9.9.9") {
		t.Fatalf("the dialog should show the background download: %q", tt.Texts())
	}

	h.finish <- nil
	h.drain("the download to finish", func() bool { return a.upd.ready })
	if relaunched.Load() != 0 {
		t.Fatal("a download nobody clicked for relaunched the app")
	}
	if !slices.Contains(h.toasts, "v9.9.9 已下载好，点右上角「重启更新」完成更新") {
		t.Fatalf("toasts = %q", h.toasts)
	}
	if !tt.HasText("v9.9.9 已下载好") || !tt.HasText("立即重启") {
		t.Fatalf("the open dialog should offer the relaunch: %q", tt.Texts())
	}
	a.upd.dialogOpen = false
	tt.Frame()
	if !tt.HasText("重启更新") {
		t.Fatalf("the pill should read 重启更新: %q", tt.Texts())
	}

	a.checkUpdate(false) // the same version again does not download again
	h.drain("the next check", func() bool { return !a.upd.checking })
	h.quiet("a check after the download")
	if h.installs.Load() != 1 || !a.upd.ready {
		t.Fatalf("installs %d ready %v, want one download and ready", h.installs.Load(), a.upd.ready)
	}

	if err := tt.Click("有新版本 v9.9.9"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("立即重启"); err != nil {
		t.Fatal(err)
	}
	if relaunched.Load() != 1 {
		t.Fatalf("立即重启 relaunched %d times, want 1", relaunched.Load())
	}
}

// A background download that fails waits in the pill as 更新失败 instead of
// trying again by itself; 重试更新 in the dialog retries (#1015).
func TestAutoDownloadUpdateFailureWaitsForRetry1015(t *testing.T) {
	t.Parallel()
	h := newUpdateHarness(t)
	a, tt := h.a, h.tt
	a.upd.autoDownload = true
	a.checkUpdate(false)
	h.drain("the background download", func() bool { return a.upd.busy })
	h.finish <- errors.New("断网")
	h.drain("the failure", func() bool { return !a.upd.busy })
	if a.upd.err != "更新没装上：断网" || !tt.HasText("更新失败") {
		t.Fatalf("failure state: err %q texts %q", a.upd.err, tt.Texts())
	}

	a.checkUpdate(false) // the periodic check finds the same version
	h.drain("the next check", func() bool { return !a.upd.checking })
	h.quiet("a check after a failed background download")
	if h.installs.Load() != 1 {
		t.Fatalf("installs %d, want the failed version tried once by itself", h.installs.Load())
	}

	a.openUpdateDialog()
	tt.Frame()
	if err := tt.Click("更新并重启"); err != nil {
		t.Fatal(err)
	}
	h.drain("the retry", func() bool { return h.installs.Load() == 2 })
	h.finish <- errors.New("again")
	h.drain("the retry's end", func() bool { return !a.upd.busy })
}

// 自动下载更新 sits under 自动检查更新 in 备份与关于, saves to settings.json as
// autoDownloadUpdate, and comes back on the next launch (#1015).
func TestAutoDownloadUpdateSettingPersists1015(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 8)})
	a.loadSettings(file)
	a.upd.check = func(context.Context) (*release, error) { return nil, nil }
	tt := newTester(a)
	a.openSettings(settingsAbout)
	tt.Frame()
	check, ok := tt.Find("自动检查更新")
	dl, ok2 := tt.Find("自动下载更新")
	if !ok || !ok2 || dl.Y <= check.Y {
		t.Fatalf("自动下载更新 should sit under 自动检查更新: %+v %+v %q", check, dl, tt.Texts())
	}
	if !tt.HasText("发现新版本就在后台下载好，只需点「重启更新」") {
		t.Fatalf("missing the row's note: %q", tt.Texts())
	}
	if err := tt.Click("自动下载更新开关"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.upd.autoDownload {
		t.Fatal("the switch did not turn 自动下载更新 on")
	}
	flushTestSettings(t, a)
	raw, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(raw), `"autoDownloadUpdate": true`) {
		t.Fatalf("settings.json should keep autoDownloadUpdate: %s %v", raw, err)
	}
	back := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	back.loadSettings(file)
	if !back.upd.autoDownload {
		t.Fatal("autoDownloadUpdate did not come back from settings.json")
	}

	a.upd.auto = false
	tt.Frame()
	if !tt.HasText("自动检查已关，只在手动检查到新版本时下载") {
		t.Fatalf("with 自动检查更新 off the row should say when it downloads: %q", tt.Texts())
	}
}
