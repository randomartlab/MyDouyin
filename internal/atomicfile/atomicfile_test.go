package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func swapRename(t *testing.T, f func(src, dst string) error) {
	t.Helper()
	prev, prevBackoff := rename, renameBackoff
	rename, renameBackoff = f, 0
	t.Cleanup(func() { rename, renameBackoff = prev, prevBackoff })
}

// leftovers is what is in dir besides want.
func leftovers(t *testing.T, dir, want string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if e.Name() != want {
			out = append(out, e.Name())
		}
	}
	return out
}

// #941: saves of one file at once each succeed and leave one of them whole,
// where a shared "accounts.json.tmp" made them fail one another.
func TestConcurrentWritesOfOneFileAllSucceed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "accounts.json")
	const n = 16
	wrote := map[string]bool{}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		data := fmt.Sprintf(`{"writer":%d,"pad":"%0512d"}`, i, i)
		wrote[data] = true
		wg.Go(func() { errs <- Write(path, []byte(data), 0o600) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("Write: %v", err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !wrote[string(got)] {
		t.Fatalf("file holds %q, none of the writes whole", got)
	}
	if rest := leftovers(t, dir, "accounts.json"); len(rest) > 0 {
		t.Fatalf("temp files left behind: %q", rest)
	}
}

// #941: a rename Windows refuses for a moment (Access is denied while a
// scanner holds the file) succeeds once it lets go.
func TestWriteRetriesRefusedRename(t *testing.T) {
	var calls atomic.Int32
	swapRename(t, func(src, dst string) error {
		if calls.Add(1) <= 2 {
			return &os.LinkError{Op: "rename", Old: src, New: dst, Err: fs.ErrPermission}
		}
		return os.Rename(src, dst)
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "feed-seen.json")
	if err := Write(path, []byte(`{"a":["1"]}`), 0o600); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != `{"a":["1"]}` {
		t.Fatalf("file = %q", got)
	}
	if calls.Load() != 3 {
		t.Fatalf("rename tried %d times, want 3", calls.Load())
	}
}

func TestWriteGivesUpAndCleansUp(t *testing.T) {
	refused := &os.LinkError{Op: "rename", Err: fs.ErrPermission}
	var calls atomic.Int32
	swapRename(t, func(string, string) error {
		calls.Add(1)
		return refused
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "feed-seen.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("new"), 0o600); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("Write err = %v, want the refusal", err)
	}
	if calls.Load() != renameAttempts {
		t.Fatalf("rename tried %d times, want %d", calls.Load(), renameAttempts)
	}
	if got, _ := os.ReadFile(path); string(got) != "old" {
		t.Fatalf("file = %q, want it untouched", got)
	}
	if rest := leftovers(t, dir, "feed-seen.json"); len(rest) > 0 {
		t.Fatalf("temp files left behind: %q", rest)
	}
}

func TestRenameOfMissingSourceFailsAtOnce(t *testing.T) {
	var calls atomic.Int32
	swapRename(t, func(src, dst string) error {
		calls.Add(1)
		return os.Rename(src, dst)
	})
	dir := t.TempDir()
	if err := Rename(filepath.Join(dir, "gone"), filepath.Join(dir, "x")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want not exist", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("rename tried %d times, want 1", calls.Load())
	}
}

// #941: a caller's Save never waits on a stalled disk; the latest data
// queued is what lands, and Flush waits for it.
func TestWriterSaveDoesNotWaitOnTheDisk(t *testing.T) {
	stall := make(chan struct{})
	var stalled sync.Once
	entered := make(chan struct{})
	swapRename(t, func(src, dst string) error {
		stalled.Do(func() {
			close(entered)
			<-stall
		})
		return os.Rename(src, dst)
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "notice-seen.json")
	var failed atomic.Value
	w := NewWriter(path, 0o600, func(err error) { failed.Store(err) })

	w.Save([]byte("1"))
	<-entered // the first write is stuck in its rename
	start := time.Now()
	w.Save([]byte("2"))
	w.Save([]byte("3"))
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("Save waited %v on a stalled write", d)
	}
	close(stall)
	w.Flush()
	if got, _ := os.ReadFile(path); string(got) != "3" {
		t.Fatalf("file = %q, want the latest save", got)
	}
	if err := failed.Load(); err != nil {
		t.Fatalf("write failed: %v", err)
	}
}
