package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestModeShortcutInSearch(t *testing.T) {
	a, tt, _ := newBiliTestApp(t, &stubBiliService{})
	tt.Frame()
	for _, step := range []struct {
		key   ui.Key
		want  appMode
		query string
	}{{ui.Key3, modeBili, "m123"}, {ui.Key1, modeDouyin, "b456"}} {
		if err := tt.Click("搜索"); err != nil {
			t.Fatal(err)
		}
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type(step.query)
		tt.Frame()
		if a.query != step.query || a.mode == step.want {
			t.Fatalf("typing in search: mode=%v query=%q", a.mode, a.query)
		}
		tt.Key(ui.Cmd, step.key)
		tt.Frame()
		if a.mode != step.want || a.query != step.query {
			t.Fatalf("mode shortcut: mode=%v want=%v query=%q", a.mode, step.want, a.query)
		}
	}
	a.settingsOpen = true
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	if a.mode != modeDouyin || !a.settingsOpen {
		t.Fatal("mode shortcut escaped settings")
	}
}
