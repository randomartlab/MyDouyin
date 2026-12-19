package tvbox

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// A local-file subscription synced to another machine loads there (#855).
func TestPortableStateLocalSubscriptionLoadsElsewhere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	srcDir, pcDir := t.TempDir(), t.TempDir()
	box := filepath.Join(srcDir, "box.json")
	if err := os.WriteFile(box, []byte(`{"sites":[{"key":"a","name":"A","type":1,"api":"https://cms.example/api.php/provide/vod"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	st := State{
		Subscriptions: []Subscription{
			{ID: "1", Name: "本地", URL: box},
			{ID: "2", Name: "网络", URL: "https://example.com/box.json"},
		},
		ActiveSubID: "1",
	}
	raw, _ := json.Marshal(st)

	out, files, err := PortableState(pcDir, raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("files = %d, want 1", len(files))
	}

	// The TV writes what it gets under its own profile dir.
	tvDir := t.TempDir()
	for _, f := range files {
		p := filepath.Join(tvDir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, f.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tvDir, stateFile), out, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(box); err != nil { // the PC's file is not on the TV
		t.Fatal(err)
	}

	got := NewStore(tvDir).LoadState()
	if got.Subscriptions[1].URL != "https://example.com/box.json" {
		t.Fatalf("http subscription rewritten to %q", got.Subscriptions[1].URL)
	}
	c := New(Config{ProfileDir: tvDir})
	cfg, err := c.LoadSubscription(ctx, got.Subscriptions[0], "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sites) != 1 || cfg.Sites[0].Key != "a" {
		t.Fatalf("sites = %+v", cfg.Sites)
	}

	// Syncing on from the TV sends the same file again.
	again, files2, err := PortableState(tvDir, out)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(out) || len(files2) != 1 || files2[0].Path != files[0].Path {
		t.Fatalf("re-export changed: %s %+v", again, files2)
	}
}

func TestPortableStateNoLocalSubscriptionUnchanged(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"subscriptions":[{"id":"1","url":"https://example.com/a.json"}],"unknown":1}`)
	out, files, err := PortableState(t.TempDir(), raw)
	if err != nil || len(files) != 0 || string(out) != string(raw) {
		t.Fatalf("out=%s files=%v err=%v", out, files, err)
	}
}

func TestSyncedSubPathStaysInProfileDir(t *testing.T) {
	t.Parallel()
	if isSyncedSub("synced-subs/../../etc/passwd") || isSyncedSub("synced-subs/a/b.json") {
		t.Fatal("escaping path accepted as synced subscription")
	}
}
