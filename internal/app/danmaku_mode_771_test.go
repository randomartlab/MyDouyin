package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Each mode keeps its own 弹 (#771): a settings file from before keeps its
// one switch for every mode until that mode's own is toggled, and Douyin's
// bar and B, and Bilibili's B, leave the other modes' as they were.
func TestDanmakuSwitchPerMode(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"danmaku": false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p := stub("推荐", 2)
	ready(t, p.list[0])
	a := withRoots(&app{pages: []*page{p}})
	a.loadSettings(file)
	for _, m := range []appMode{modeDouyin, modeHongguo, modeBili} {
		if !a.dmHidden(m) {
			t.Fatalf("%v: the old file's 弹 off should hold for every mode", m)
		}
	}

	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("弹幕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dmHidden(modeDouyin) || !a.dmHidden(modeHongguo) || !a.dmHidden(modeBili) {
		t.Fatalf("Douyin's bar: douyin %v hongguo %v bili %v", a.dmHidden(modeDouyin), a.dmHidden(modeHongguo), a.dmHidden(modeBili))
	}
	a.biliShortcutDanmaku() // Bilibili's B
	tt.Key(0, ui.KeyB)      // Douyin's B
	tt.Frame()
	if !a.dmHidden(modeDouyin) || !a.dmHidden(modeHongguo) || a.dmHidden(modeBili) {
		t.Fatalf("after both B: douyin %v hongguo %v bili %v", a.dmHidden(modeDouyin), a.dmHidden(modeHongguo), a.dmHidden(modeBili))
	}

	flushTestSettings(t, a)
	b, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(b), `"danmaku": false`) || !strings.Contains(string(b), `"bilibili": true`) || !strings.Contains(string(b), `"douyin": false`) {
		t.Fatalf("written: %s, %v", b, err)
	}
	next := &app{}
	next.loadSettings(file)
	if !next.dmHidden(modeDouyin) || !next.dmHidden(modeHongguo) || next.dmHidden(modeBili) {
		t.Fatalf("read back: douyin %v hongguo %v bili %v", next.dmHidden(modeDouyin), next.dmHidden(modeHongguo), next.dmHidden(modeBili))
	}
}
